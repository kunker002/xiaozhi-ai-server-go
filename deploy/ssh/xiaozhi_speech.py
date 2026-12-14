"""Runs the xiaozhi speech service (ASR + TTS) on your own GPU server and exposes it through ngrok.

The xiaozhi console uploads this file, speech_server.py and config.json into one directory over
SSH and starts it in the background:

    setsid nohup python3 xiaozhi_speech.py > launcher.log 2>&1 < /dev/null &

It can also be run by hand: copy the three files to the server, edit config.json and run
`python3 xiaozhi_speech.py`. config.json looks like:

    {"ngrok_token": "...", "ngrok_domain": "", "api_key": "a long random string",
     "config": {"ASR_ENGINE": "sensevoice", "TTS_ENGINE": "cosyvoice", ...}}

Everything (virtualenvs, models, logs) stays in this directory. Touch the file `shutdown` here
(or POST /admin/shutdown with the API key) to stop it.

Stage 1 only needs the standard library: it creates venv-gateway (for the gateway, ngrok and
the Hugging Face downloader) and re-runs this script with it. Stage 2 then does what the Kaggle
notebook does: start the gateway and the tunnel first, install a virtualenv per engine, download
the models, start the ASR / TTS workers and keep running.
"""
import json
import os
import shutil
import signal
import subprocess
import sys
import threading
import time

HERE = os.path.dirname(os.path.abspath(__file__))
WORK = HERE
AUTO = json.load(open(os.path.join(HERE, "config.json"), encoding="utf-8"))

# ===== defaults; config.json "config" overrides them =====
ASR_ENGINE = "sensevoice"  # sensevoice | qwen3 | firered | whisper
ASR_MODEL = ""
TTS_ENGINE = "cosyvoice"   # cosyvoice | qwen3
TTS_MODEL = ""
MODEL_DTYPE = "float16"    # Qwen3 models; use bfloat16 on Ampere or newer (A10, 3090, 4090, A100 ...)
VOICE_DIR = ""
DEFAULT_VOICE = ""
TTS_LANGUAGE = "Auto"
MAX_HOURS = 0              # 0 = run until stopped
PORT = 18000               # gateway; ASR worker PORT+1, TTS worker PORT+2 (all on 127.0.0.1)
GPUS = ""                  # e.g. "0" or "0,1"; empty = all GPUs
HF_ENDPOINT = ""           # e.g. https://hf-mirror.com where huggingface.co is unreachable
PIP_INDEX_URL = ""         # e.g. https://pypi.tuna.tsinghua.edu.cn/simple
METRICS_INTERVAL = 10      # seconds between resource samples written to metrics.jsonl; 0 = off
globals().update(AUTO.get("config", {}))

NGROK_AUTHTOKEN = AUTO.get("ngrok_token", "")
NGROK_DOMAIN = AUTO.get("ngrok_domain", "")
API_KEY = AUTO.get("api_key", "")
BASE_PY = os.environ.get("XZ_BASE_PY") or sys.executable  # the python whose torch the venvs reuse
SHUTDOWN = os.path.join(WORK, "shutdown")


def say(*a):
    print(time.strftime("%H:%M:%S"), *a, flush=True)


def sh(cmd, env=None):
    say("$", cmd[:200])
    r = subprocess.run(["bash", "-c", cmd], capture_output=True, text=True, env=env)
    out = "\n".join(l for l in (r.stdout + r.stderr).splitlines()
                    if "dependency resolver" not in l and "which is incompatible" not in l)
    if r.returncode != 0:
        print(out[-4000:], flush=True)
        raise RuntimeError(f"命令失败: {cmd[:160]}")
    return out


def pip_env():
    env = dict(os.environ, PIP_DISABLE_PIP_VERSION_CHECK="1")
    if PIP_INDEX_URL:
        env["PIP_INDEX_URL"] = PIP_INDEX_URL
        env["UV_INDEX_URL"] = PIP_INDEX_URL
    return env


def find_uv():
    for p in (shutil.which("uv"), os.path.join(WORK, "bin", "uv"), os.path.expanduser("~/.local/bin/uv"),
              os.path.expanduser("~/.cargo/bin/uv")):
        if p and os.path.exists(p):
            return p
    return ""


def download(url, dest):
    import urllib.request
    say("下载", url)
    with urllib.request.urlopen(url, timeout=120) as r, open(dest, "wb") as f:
        shutil.copyfileobj(r, f)


def get_uv():
    """uv makes virtualenvs without python3-venv or pip; fetch it if it is missing."""
    uv = find_uv()
    if uv:
        return uv
    os.makedirs(os.path.join(WORK, "bin"), exist_ok=True)
    # 1. pip, if this python has it (honours the pip mirror)
    try:
        sh(f'"{BASE_PY}" -m pip --version')
        sh(f'"{BASE_PY}" -m pip install -q --target "{WORK}/bin/uv-pkg" uv', env=pip_env())
        for cand in (f"{WORK}/bin/uv-pkg/bin/uv",):
            if os.path.exists(cand):
                return cand
    except RuntimeError:
        pass
    # 2. the uv wheel straight from the package index (the pip mirror when set): it holds the binary
    try:
        return uv_from_index()
    except Exception as e:
        say("从软件源下载 uv 失败:", e)
    # 3. the official standalone installer, into WORK/bin
    try:
        download("https://astral.sh/uv/install.sh", f"{WORK}/bin/uv-install.sh")
        sh(f'UV_UNMANAGED_INSTALL="{WORK}/bin" sh "{WORK}/bin/uv-install.sh" -q')
        if os.path.exists(f"{WORK}/bin/uv"):
            return f"{WORK}/bin/uv"
    except Exception as e:
        say("下载 uv 安装脚本失败:", e)
    # 4. bootstrap pip with get-pip.py, then install uv with it
    download("https://bootstrap.pypa.io/get-pip.py", f"{WORK}/bin/get-pip.py")
    sh(f'"{BASE_PY}" "{WORK}/bin/get-pip.py" -q --target "{WORK}/bin/pip-pkg"', env=pip_env())
    sh(f'PYTHONPATH="{WORK}/bin/pip-pkg" "{BASE_PY}" -m pip install -q --target "{WORK}/bin/uv-pkg" uv', env=pip_env())
    return f"{WORK}/bin/uv-pkg/bin/uv"


def uv_from_index():
    import platform, re, urllib.parse, urllib.request, zipfile
    index = (PIP_INDEX_URL or "https://pypi.org/simple").rstrip("/") + "/uv/"
    say("查找 uv:", index)
    html = urllib.request.urlopen(index, timeout=60).read().decode("utf-8", "replace")
    machine = platform.machine()  # x86_64 | aarch64
    links = [urllib.parse.urljoin(index, h) for h in re.findall(r'href="([^"]+)"', html)]
    wheels = [l for l in links if re.search(r"/uv-[^/]*manylinux[^/]*" + re.escape(machine) + r"[^/]*\.whl", l)]
    if not wheels:
        raise RuntimeError(f"没有 {machine} 的 uv 安装包")
    dest = os.path.join(WORK, "bin", "uv.whl")
    url = wheels[-1]  # the index lists files oldest first
    download(url, dest)
    want = urllib.parse.urldefrag(url)[1].partition("sha256=")[2]
    if want:
        import hashlib
        if hashlib.sha256(open(dest, "rb").read()).hexdigest() != want:
            raise RuntimeError("uv 安装包校验失败")
    with zipfile.ZipFile(dest) as z:
        name = next(n for n in z.namelist() if n.endswith(".data/scripts/uv"))
        with z.open(name) as src, open(os.path.join(WORK, "bin", "uv"), "wb") as out:
            shutil.copyfileobj(src, out)
    os.chmod(os.path.join(WORK, "bin", "uv"), 0o755)
    os.remove(dest)
    return os.path.join(WORK, "bin", "uv")


def apt_install(pkgs):
    """As root on Debian / Ubuntu, install system packages; False when that is not possible."""
    if os.geteuid() != 0 or not shutil.which("apt-get"):
        return False
    env = dict(os.environ, DEBIAN_FRONTEND="noninteractive")
    p = " ".join(pkgs)
    try:
        sh(f"apt-get install -y -q {p} || (apt-get update -q && apt-get install -y -q {p})", env=env)
        return True
    except RuntimeError:
        return False


def apt_install_venv():
    """As root on Debian / Ubuntu, install the missing venv module (python3.X-venv)."""
    if os.geteuid() != 0 or not shutil.which("apt-get"):
        return False
    ver = f"{sys.version_info.major}.{sys.version_info.minor}"
    if BASE_PY != sys.executable:  # stage 2 runs from venv-gateway; ask the base python
        ver = subprocess.run([BASE_PY, "-c", "import sys; print('%d.%d' % sys.version_info[:2])"],
                             capture_output=True, text=True).stdout.strip() or ver
    return apt_install([f"python{ver}-venv", "python3-pip"])


def _create_venv(path):
    """A virtualenv on top of BASE_PY that sees its packages (above all a CUDA build of torch)."""
    if os.path.exists(f"{path}/bin/python"):
        if subprocess.run([f"{path}/bin/python", "-m", "pip", "--version"], capture_output=True).returncode == 0:
            return
        shutil.rmtree(path, ignore_errors=True)  # left half-made by an earlier failed run
    uv = find_uv()
    if uv:
        sh(f'"{uv}" venv -q --seed --system-site-packages -p "{BASE_PY}" "{path}"')
        return
    try:
        sh(f'"{BASE_PY}" -m venv --system-site-packages "{path}"')
        return
    except RuntimeError:
        shutil.rmtree(path, ignore_errors=True)
    say("python 自带的 venv 不可用（Ubuntu 上通常是缺 python3-venv）")
    if apt_install_venv():
        try:
            sh(f'"{BASE_PY}" -m venv --system-site-packages "{path}"')
            return
        except RuntimeError:
            shutil.rmtree(path, ignore_errors=True)
    say("改用 uv 创建虚拟环境")
    uv = get_uv()
    sh(f'"{uv}" venv -q --seed --system-site-packages -p "{BASE_PY}" "{path}"')


def make_venv(path):
    """_create_venv, then a current pip: Ubuntu's venv seeds pip 22, whose resolver backtracks into
    ancient releases (requests 2.0 ...) that no longer build."""
    _create_venv(path)
    mark = f"{path}/.pip-upgraded"
    if not os.path.exists(mark):
        sh(f'"{path}/bin/python" -m pip install -q -U "pip>=24" setuptools wheel', env=pip_env())
        open(mark, "w").close()


def stage1():
    say("小智语音服务启动，目录", WORK)
    say("python", sys.version.split()[0], BASE_PY)
    if sys.version_info < (3, 9):
        raise SystemExit("需要 Python 3.9 或更高版本，请在平台里把 Python 路径改成更新的解释器")
    if not NGROK_AUTHTOKEN:
        raise SystemExit("config.json 里缺少 ngrok_token")
    gw = os.path.join(WORK, "venv-gateway")
    make_venv(gw)
    sh(f'"{gw}/bin/python" -m pip install -q httpx fastapi uvicorn python-multipart numpy huggingface_hub pyngrok requests',
       env=pip_env())
    os.execve(f"{gw}/bin/python", [f"{gw}/bin/python", os.path.abspath(__file__)],
              dict(os.environ, XZ_STAGE="2", XZ_BASE_PY=BASE_PY))


# ---------------------------------------------------------------- stage 2

procs = {}
meta = {}  # role -> {"engine", "model", "gpu"} for the resource samples
SETUP_DONE = False


def gpu_ids():
    if GPUS:
        return [g.strip() for g in str(GPUS).split(",") if g.strip()]
    try:
        out = subprocess.run(["nvidia-smi", "-L"], capture_output=True, text=True).stdout
    except FileNotFoundError:
        return []
    return [str(i) for i, l in enumerate(out.splitlines()) if l.startswith("GPU ")]


def start(role, py, port, env, engine="", model=""):
    log = f"{WORK}/{role}.log"
    meta[role] = {"engine": engine, "model": model, "gpu": env.get("CUDA_VISIBLE_DEVICES", "")}
    procs[role] = (subprocess.Popen([py, "-m", "uvicorn", "speech_server:app", "--host", "127.0.0.1", "--port", str(port)],
                                    cwd=WORK, env=dict(env, ROLE=role), stdout=open(log, "w"),
                                    stderr=subprocess.STDOUT), log)


def tail(role, n=3000):
    return open(procs[role][1], encoding="utf-8", errors="replace").read()[-n:]


def wait(role, port, minutes=20):
    import requests
    for _ in range(minutes * 30):
        if procs[role][0].poll() is not None:
            print(tail(role, 6000), flush=True)
            raise RuntimeError(f"{role} 启动失败，见上面的日志")
        try:
            if requests.get(f"http://127.0.0.1:{port}/health", timeout=2).status_code == 200:
                say(f"✓ {role} ready")
                return
        except Exception:
            pass
        time.sleep(2)
    raise RuntimeError(f"{role} 启动超时")


def cleanup():
    try:
        from pyngrok import ngrok
        ngrok.kill()
    except Exception:
        pass
    for p, _ in procs.values():
        if p.poll() is None:
            p.terminate()


def watch_stop():
    # while installing / loading, a stop request ends everything at once (pip included)
    while not SETUP_DONE:
        if os.path.exists(SHUTDOWN):
            say("收到停止请求，正在退出")
            cleanup()
            time.sleep(1)
            os.killpg(os.getpgid(0), signal.SIGTERM)
            os._exit(0)
        time.sleep(2)


def reachable(url):
    import urllib.request
    try:
        urllib.request.urlopen(url, timeout=10).close()
        return True
    except Exception:
        return False


def pick_hf_endpoint():
    """Use hf-mirror.com when huggingface.co is unreachable (as from mainland China)."""
    if reachable("https://huggingface.co/api/models/FunAudioLLM/SenseVoiceSmall"):
        return ""
    if reachable("https://hf-mirror.com/api/models/FunAudioLLM/SenseVoiceSmall"):
        say("连不上 huggingface.co，改用镜像 https://hf-mirror.com 下载模型")
        return "https://hf-mirror.com"
    say("⚠️ 连不上 huggingface.co 和 hf-mirror.com，模型可能下载失败；可以在平台里填可用的 Hugging Face 镜像")
    return ""


def stage2():
    global SETUP_DONE, ASR_MODEL, TTS_MODEL
    import requests
    assert ASR_ENGINE in ("sensevoice", "qwen3", "firered", "whisper"), ASR_ENGINE
    assert TTS_ENGINE in ("cosyvoice", "qwen3"), TTS_ENGINE
    hf = HF_ENDPOINT or pick_hf_endpoint()
    if hf:
        os.environ["HF_ENDPOINT"] = hf
    os.environ.setdefault("HF_HOME", os.path.join(WORK, "hf-cache"))

    gpus = gpu_ids()
    if not gpus:
        raise SystemExit("没有找到 NVIDIA GPU（nvidia-smi 不可用），这台服务器跑不了语音模型")
    say("GPU:", gpus)
    # ASR and TTS each get their own card when there are two
    asr_gpu, tts_gpu = (gpus[1], gpus[0]) if len(gpus) > 1 else (gpus[0], gpus[0])

    base_env = dict(os.environ, WORK=WORK, ASR_ENGINE=ASR_ENGINE, ASR_MODEL=ASR_MODEL, TTS_ENGINE=TTS_ENGINE,
                    TTS_MODEL=TTS_MODEL, MODEL_DTYPE=MODEL_DTYPE, VOICE_DIR=VOICE_DIR, DEFAULT_VOICE=DEFAULT_VOICE,
                    TTS_LANGUAGE=TTS_LANGUAGE, PYTHONUNBUFFERED="1", ASR_DEVICE="cuda:0", TTS_DEVICE="cuda:0",
                    ASR_URL=f"http://127.0.0.1:{PORT + 1}", TTS_URL=f"http://127.0.0.1:{PORT + 2}")

    # gateway and tunnel first, so the console gets the URL and can stop us while we install
    start("gateway", sys.executable, PORT, dict(base_env, API_KEY=API_KEY), "gateway", "网关")
    wait("gateway", PORT, minutes=2)
    from pyngrok import ngrok, conf
    conf.get_default().auth_token = NGROK_AUTHTOKEN
    conf.get_default().monitor_thread = False
    os.makedirs(os.path.join(WORK, "bin"), exist_ok=True)
    conf.get_default().ngrok_path = os.path.join(WORK, "bin", "ngrok")
    opts = {"domain": NGROK_DOMAIN} if NGROK_DOMAIN else {}
    tunnel = ngrok.connect(PORT, "http", **opts)
    base_url = tunnel.public_url.replace("http://", "https://") + "/v1"
    print(f"XIAOZHI_PUBLIC_URL={base_url}", flush=True)  # the console reads this line
    threading.Thread(target=watch_stop, daemon=True).start()

    # one virtualenv per engine; torch comes from BASE_PY when it has a CUDA build
    # A bare server python has no torch: install one CUDA build of torch into venv-torch and let
    # every engine venv see it through a .pth file, instead of downloading ~3 GB per engine.
    has_torch = subprocess.run([BASE_PY, "-c", "import torch, torchaudio; assert torch.cuda.is_available()"],
                               capture_output=True).returncode == 0
    torch_site = ""
    if has_torch:
        say("复用", BASE_PY, "里的 PyTorch")
    else:
        say(BASE_PY, "没有可用的 CUDA PyTorch，安装到", f"{WORK}/venv-torch（约 3 GB，只装一次）")
        tv = f"{WORK}/venv-torch"
        make_venv(tv)
        if not os.path.exists(f"{tv}/.xiaozhi-installed"):
            # torchaudio 2.9+ moved audio loading to torchcodec, which CosyVoice does not use yet
            sh(f'"{tv}/bin/python" -m pip install -q "torch==2.6.0" "torchaudio==2.6.0" numpy', env=pip_env())
            open(f"{tv}/.xiaozhi-installed", "w").close()
        torch_site = subprocess.run([f"{tv}/bin/python", "-c", "import torch, os; print(os.path.dirname(os.path.dirname(torch.__file__)))"],
                                    capture_output=True, text=True, check=True).stdout.strip()
        say(sh(f'"{tv}/bin/python" -c "import torch; print(\'torch\', torch.__version__, \'cuda\', torch.cuda.is_available())"').strip())

    # system packages a bare image may lack: git for the CosyVoice / FireRedASR2 code, ffmpeg to decode
    # non-wav audio
    need = []
    if (ASR_ENGINE == "firered" or TTS_ENGINE == "cosyvoice") and not shutil.which("git"):
        need.append("git")
    if not shutil.which("ffmpeg"):
        need.append("ffmpeg")
    if TTS_ENGINE == "cosyvoice":  # pyworld has no wheels: it is compiled against the python headers
        ver, inc = subprocess.run([BASE_PY, "-c", "import sys, sysconfig; print('%d.%d' % sys.version_info[:2]); "
                                   "print(sysconfig.get_paths()['include'])"],
                                  capture_output=True, text=True).stdout.split()[:2]
        if not shutil.which("g++"):
            need.append("build-essential")
        if not os.path.exists(os.path.join(inc, "Python.h")):
            need.append(f"python{ver}-dev")
    if need and not apt_install(need) and "git" in need:
        raise SystemExit("需要 git（apt install git），用来下载 CosyVoice / FireRedASR2 的代码")

    common = "fastapi uvicorn python-multipart numpy soundfile librosa huggingface_hub"
    # CosyVoice's requirements.txt without torch / tensorrt / deepspeed / the web UI; versions pinned
    # as it pins them so pip does not have to search, except where its pins have no wheels for newer
    # pythons or CUDA 12 (onnxruntime-gpu, pyworld, numpy, pyarrow, matplotlib, protobuf)
    cosy = ('"transformers==4.51.3" "conformer==0.3.2" "diffusers==0.29.0" "gdown==5.1.0" "hydra-core==1.3.2" '
            '"HyperPyYAML==1.2.3" "inflect==7.3.1" "lightning==2.2.4" "modelscope==1.20.0" "omegaconf==2.3.0" '
            '"openai-whisper>=20250625" "wetext==0.0.4" "x-transformers==2.11.24" "wget==3.2" "rich==13.7.1" '
            '"networkx==3.1" "onnx==1.16.0" "requests>=2.31" "protobuf>=4.25,<6" "onnxruntime-gpu>=1.19" '
            'pyworld pyarrow matplotlib')
    install = {
        "asr-sensevoice": "funasr",
        "asr-whisper": "faster-whisper",
        "asr-qwen3": "qwen-asr",
        "asr-firered": '"transformers==4.51.3" cn2an kaldiio kaldi_native_fbank sentencepiece textgrid peft',
        "tts-cosyvoice": cosy,
        "tts-qwen3": "qwen-tts",
    }
    check = {
        "asr-sensevoice": "import funasr",
        "asr-whisper": "import faster_whisper",
        "asr-qwen3": "import qwen_asr",
        "asr-firered": f"import sys; sys.path.insert(0, '{WORK}/FireRedASR2S'); import fireredasr2s.fireredasr2",
        "tts-cosyvoice": f"import sys; sys.path[:0] = ['{WORK}/CosyVoice', '{WORK}/CosyVoice/third_party/Matcha-TTS']; "
                         "from cosyvoice.cli.cosyvoice import AutoModel",
        "tts-qwen3": "import qwen_tts",
    }
    if ASR_ENGINE == "firered" and not os.path.isdir(f"{WORK}/FireRedASR2S"):
        sh(f"git clone -q --depth 1 https://github.com/FireRedTeam/FireRedASR2S.git {WORK}/FireRedASR2S")
    if TTS_ENGINE == "cosyvoice" and not os.path.isdir(f"{WORK}/CosyVoice"):
        sh(f"git clone -q --depth 1 --recursive https://github.com/FunAudioLLM/CosyVoice.git {WORK}/CosyVoice")

    py, lib_path = {}, {}
    for env in (f"asr-{ASR_ENGINE}", f"tts-{TTS_ENGINE}"):
        venv = f"{WORK}/venv-{env}"
        make_venv(venv)
        vpy = f"{venv}/bin/python"
        if torch_site:
            site = subprocess.run([vpy, "-c", "import sysconfig; print(sysconfig.get_paths()['purelib'])"],
                                  capture_output=True, text=True, check=True).stdout.strip()
            with open(os.path.join(site, "xiaozhi_torch.pth"), "w") as f:
                f.write(torch_site + "\n")
        stamp = f"{venv}/.xiaozhi-installed"
        if not os.path.exists(stamp):  # installing again on every start takes minutes
            extra = f'"{vpy}" -m pip uninstall -y -q onnxruntime 2>/dev/null; ' if env == "tts-cosyvoice" else ""
            sh(f'{extra}"{vpy}" -m pip install -q {common} {install[env]}', env=pip_env())
        line = sh(f'"{vpy}" -c "{check[env]}; import torch; '
                  f'print(\'{env} OK, torch\', torch.__version__, \'cuda\', torch.cuda.is_available())"').strip().splitlines()[-1]
        say(line)
        open(stamp, "w").close()
        py[env.split("-")[0]] = vpy
        # CUDA libraries that pip wheels ship (cuDNN, cuBLAS ...): ctranslate2 (faster-whisper) and
        # onnxruntime-gpu look for them on the library path
        import glob
        sites = [l for l in sh(f'"{vpy}" -c "import sys; print(chr(10).join(sys.path))"').splitlines() if l.endswith("-packages")]
        libs = sorted({d for site in sites for d in glob.glob(f"{site}/nvidia/*/lib")})
        lib_path[env.split("-")[0]] = ":".join(libs + [p for p in [os.environ.get("LD_LIBRARY_PATH", "")] if p])

    # models that must sit in a local directory; the others download when the worker starts
    from huggingface_hub import snapshot_download
    asr_defaults = {"sensevoice": "FunAudioLLM/SenseVoiceSmall", "qwen3": "Qwen/Qwen3-ASR-1.7B",
                    "firered": "FireRedTeam/FireRedASR2-AED", "whisper": "large-v3-turbo"}
    tts_defaults = {"cosyvoice": "FunAudioLLM/CosyVoice2-0.5B", "qwen3": "Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice"}
    ASR_MODEL = ASR_MODEL or asr_defaults[ASR_ENGINE]
    TTS_MODEL = TTS_MODEL or tts_defaults[TTS_ENGINE]

    def fetch(repo):
        d = f"{WORK}/models/{repo.split('/')[-1]}"
        snapshot_download(repo, local_dir=d)
        say("✓", repo, "->", d)
    if ASR_ENGINE == "firered":
        fetch(ASR_MODEL)
        fetch("FireRedTeam/FireRedPunc")
    if TTS_ENGINE == "cosyvoice":
        fetch(TTS_MODEL)
    say("ASR:", ASR_MODEL, "GPU", asr_gpu, "| TTS:", TTS_MODEL, "GPU", tts_gpu)

    base_env.update(ASR_MODEL=ASR_MODEL, TTS_MODEL=TTS_MODEL)
    start("asr", py["asr"], PORT + 1, dict(base_env, CUDA_VISIBLE_DEVICES=asr_gpu, LD_LIBRARY_PATH=lib_path["asr"]),
          ASR_ENGINE, ASR_MODEL)
    start("tts", py["tts"], PORT + 2, dict(base_env, CUDA_VISIBLE_DEVICES=tts_gpu, LD_LIBRARY_PATH=lib_path["tts"]),
          TTS_ENGINE, TTS_MODEL)
    for role, port in (("asr", PORT + 1), ("tts", PORT + 2)):
        wait(role, port)
    say(requests.get(f"http://127.0.0.1:{PORT}/health").json())
    say("服务已就绪:", base_url)

    SETUP_DONE = True  # from here the loop below handles stop requests
    start_t = last = time.time()
    while not MAX_HOURS or time.time() - start_t < float(MAX_HOURS) * 3600:
        if os.path.exists(SHUTDOWN):
            say("收到停止请求")
            break
        dead = [r for r, (p, _) in procs.items() if p.poll() is not None]
        if dead:
            for r in dead:
                print(f"{r} 意外退出：\n", tail(r, 5000), flush=True)
            raise SystemExit(1)
        time.sleep(5)
        if time.time() - last > 600:
            last = time.time()
            say(f"已运行 {(time.time() - start_t) / 3600:.1f} 小时 | {base_url}")
            for r in ("asr", "tts"):
                print("".join(open(procs[r][1], errors="replace").readlines()[-3:]), flush=True)

# ---------------------------------------------------------------- resource samples
# A background thread appends one JSON line per METRICS_INTERVAL to metrics.jsonl: the whole
# server (CPU, memory, disk, network, every GPU) and each worker process tree (gateway, ASR,
# TTS) with its model. The console reads new lines over SSH and keeps the history.

METRICS = os.path.join(WORK, "metrics.jsonl")
METRICS_MAX = 20 << 20  # rotate to metrics.jsonl.1 past 20 MB


def _read(path):
    try:
        with open(path, encoding="utf-8", errors="replace") as f:
            return f.read()
    except OSError:
        return ""


def _cpu_ticks():
    v = [int(x) for x in _read("/proc/stat").split("\n", 1)[0].split()[1:9]]
    return (sum(v), v[3] + v[4]) if len(v) >= 5 else (0, 0)


def _proc_table():
    """pid -> (ppid, cpu ticks, rss KB) for every process we can see."""
    page_kb = os.sysconf("SC_PAGE_SIZE") // 1024
    out = {}
    for d in os.listdir("/proc"):
        if not d.isdigit():
            continue
        s = _read(f"/proc/{d}/stat")
        r = s[s.rfind(")") + 2:].split()
        if len(r) > 21:
            out[int(d)] = (int(r[1]), int(r[11]) + int(r[12]), int(r[21]) * page_kb)
    return out


def _tree(table, root):
    kids = {}
    for pid, (ppid, _, _) in table.items():
        kids.setdefault(ppid, []).append(pid)
    seen, todo = [], [root]
    while todo:
        p = todo.pop()
        if p in table and p not in seen:
            seen.append(p)
            todo.extend(kids.get(p, []))
    return seen


def _net_bytes():
    rx = tx = 0
    for line in _read("/proc/net/dev").splitlines()[2:]:
        name, _, rest = line.partition(":")
        f = rest.split()
        if name.strip() != "lo" and len(f) >= 9:
            rx, tx = rx + int(f[0]), tx + int(f[8])
    return rx, tx


def _smi(args, timeout=8):
    try:
        r = subprocess.run(["nvidia-smi", *args], capture_output=True, text=True, timeout=timeout)
        return r.stdout if r.returncode == 0 else ""
    except Exception:
        return ""


def _num(x):
    try:
        return float(x)
    except (TypeError, ValueError):
        return None


def _gpus():
    out = []
    for line in _smi(["--query-gpu=index,name,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw",
                      "--format=csv,noheader,nounits"]).splitlines():
        f = [x.strip() for x in line.split(",")]
        if len(f) >= 7:
            out.append({"index": f[0], "name": f[1], "util": _num(f[2]), "mem_used": _num(f[3]),
                        "mem_total": _num(f[4]), "temp": _num(f[5]), "power": _num(f[6])})
    return out


def _gpu_by_pid():
    """pid -> [GPU MB, SM %]; empty when the driver hides processes (e.g. inside a container)."""
    res = {}
    for line in _smi(["--query-compute-apps=pid,used_memory", "--format=csv,noheader,nounits"]).splitlines():
        f = [x.strip() for x in line.split(",")]
        if len(f) >= 2 and f[0].isdigit():
            res.setdefault(int(f[0]), [0.0, None])[0] += _num(f[1]) or 0
    if res:
        for line in _smi(["pmon", "-c", "1", "-s", "u"]).splitlines():
            f = line.split()
            if line.startswith("#") or len(f) < 4 or not f[1].isdigit():
                continue
            sm = _num(f[3])
            if sm is not None and int(f[1]) in res:
                cur = res[int(f[1])]
                cur[1] = (cur[1] or 0) + sm
    return res


def sample_loop():
    every = float(METRICS_INTERVAL or 0)
    if every <= 0:
        return
    every = max(every, 2)
    ncpu = os.cpu_count() or 1
    tck = os.sysconf("SC_CLK_TCK")
    prev_t, prev_cpu, prev_net, prev_proc = time.time(), _cpu_ticks(), _net_bytes(), {}
    time.sleep(every)
    while True:
        try:
            t = time.time()
            dt = max(t - prev_t, 0.001)
            cpu, net = _cpu_ticks(), _net_bytes()
            busy = (cpu[0] - prev_cpu[0]) - (cpu[1] - prev_cpu[1])
            total = cpu[0] - prev_cpu[0]
            mi = {}
            for line in _read("/proc/meminfo").splitlines():
                k, _, v = line.partition(":")
                if v.split():
                    mi[k] = int(v.split()[0]) / 1024
            du = shutil.disk_usage(WORK)
            host = {
                "cpu": round(100 * busy / total, 1) if total > 0 else None, "ncpu": ncpu,
                "load1": round(os.getloadavg()[0], 2),
                "mem_used": round(mi.get("MemTotal", 0) - mi.get("MemAvailable", 0)),
                "mem_total": round(mi.get("MemTotal", 0)),
                "swap_used": round(mi.get("SwapTotal", 0) - mi.get("SwapFree", 0)),
                "disk_used": round(du.used / 2 ** 30, 1), "disk_total": round(du.total / 2 ** 30, 1),
                "net_rx": round((net[0] - prev_net[0]) / 1024 / dt, 1), "net_tx": round((net[1] - prev_net[1]) / 1024 / dt, 1),
            }
            gpus = _gpus()
            table = _proc_table()
            by_pid = _gpu_by_pid() if gpus else {}
            roles = {}
            for role, (p, _) in list(procs.items()):
                if p.poll() is not None:
                    continue
                pids = _tree(table, p.pid)
                ticks = sum(table[x][1] for x in pids)
                last = prev_proc.get(role)
                m = meta.get(role, {})
                r = {"engine": m.get("engine", ""), "model": m.get("model", ""), "gpu": m.get("gpu", ""),
                     "pid": p.pid, "n": len(pids), "rss": round(sum(table[x][2] for x in pids) / 1024),
                     "cpu": round(100 * (ticks - last[1]) / tck / (t - last[0]), 1) if last and last[2] == p.pid else None,
                     "gpu_mem": None, "gpu_util": None, "gpu_src": ""}
                prev_proc[role] = (t, ticks, p.pid)
                mine = [by_pid[x] for x in pids if x in by_pid]
                if mine:
                    r["gpu_mem"] = round(sum(x[0] for x in mine))
                    sms = [x[1] for x in mine if x[1] is not None]
                    r["gpu_util"] = min(sum(sms), 100) if sms else None
                    r["gpu_src"] = "process"
                elif r["gpu"] and role != "gateway":
                    # processes hidden from nvidia-smi: use the card when no other worker shares it
                    shared = [x for x, mm in meta.items() if x != role and x != "gateway" and mm.get("gpu") == r["gpu"]
                              and x in procs and procs[x][0].poll() is None]
                    card = next((g for g in gpus if g["index"] == r["gpu"]), None)
                    if card and not shared:
                        r["gpu_mem"], r["gpu_util"], r["gpu_src"] = card["mem_used"], card["util"], "card"
                roles[role] = r
            rec = {"t": round(t, 1), "run": os.environ.get("XZ_RUN", ""),
                   "stage": "running" if SETUP_DONE else "setup", "host": host, "gpus": gpus, "procs": roles}
            if os.path.exists(METRICS) and os.path.getsize(METRICS) > METRICS_MAX:
                os.replace(METRICS, METRICS + ".1")
            with open(METRICS, "a", encoding="utf-8") as f:
                f.write(json.dumps(rec, ensure_ascii=False) + "\n")
            prev_t, prev_cpu, prev_net = t, cpu, net
        except Exception as e:  # never let monitoring take the service down
            say("资源采样出错：", e)
            prev_t = time.time()
        time.sleep(max(every - (time.time() - prev_t), 1))


def start_sampler():
    threading.Thread(target=sample_loop, daemon=True).start()


def main():
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
    os.environ.setdefault("XZ_RUN", str(int(time.time())))  # one id for both stages of this run
    start_sampler()
    if os.environ.get("XZ_STAGE") != "2":
        if os.path.exists(SHUTDOWN):
            os.remove(SHUTDOWN)
        stage1()
        return
    try:
        stage2()
    finally:
        cleanup()
        say("已停止")


if __name__ == "__main__":
    main()
