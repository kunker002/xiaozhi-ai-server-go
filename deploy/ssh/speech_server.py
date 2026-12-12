"""OpenAI-compatible ASR + TTS server for xiaozhi-ai-server-go, built for Kaggle GPU notebooks.

The models need conflicting library versions (CosyVoice / FireRedASR2 want transformers 4.51,
Qwen3-ASR 4.57.6, Qwen3-TTS 4.57.3), so each model runs in its own process and virtualenv:

  ROLE=asr      ASR worker   (ASR_ENGINE: sensevoice | qwen3 | firered | whisper)
  ROLE=tts      TTS worker   (TTS_ENGINE: cosyvoice | qwen3)
  ROLE=gateway  the public entry point: checks the API key and forwards to the workers

Routes (on every role; the gateway forwards them):
  POST /v1/audio/transcriptions   multipart file -> {"text": ...}
  POST /v1/audio/speech           {"input", "voice", "response_format": pcm|wav, "sample_rate", "speed", "instructions"}
  GET  /v1/voices, /v1/models, /health
  POST /admin/shutdown            (gateway only) ask the notebook to stop and free the GPU
"""
import io
import logging
import os
import sys
import tempfile
import threading
import time
from contextlib import asynccontextmanager
from pathlib import Path

import numpy as np
from fastapi import Depends, FastAPI, File, Form, HTTPException, Request, UploadFile
from fastapi.responses import JSONResponse, PlainTextResponse, Response, StreamingResponse
from pydantic import BaseModel

E = os.environ.get
ROLE = E("ROLE", "all")  # all = ASR and TTS in one process (only when their dependencies agree)
MOCK = E("MOCK", "") == "1"  # fake models, for testing without a GPU
API_KEY = E("API_KEY", "")
WORK = E("WORK", "/tmp/xz")

ASR_DEFAULTS = {
    "sensevoice": "FunAudioLLM/SenseVoiceSmall",
    "qwen3": "Qwen/Qwen3-ASR-1.7B",
    "firered": "FireRedTeam/FireRedASR2-AED",
    "whisper": "large-v3-turbo",
}
TTS_DEFAULTS = {
    "cosyvoice": "FunAudioLLM/CosyVoice2-0.5B",
    "qwen3": "Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice",
}
ASR_ENGINE = E("ASR_ENGINE", "sensevoice")
TTS_ENGINE = E("TTS_ENGINE", "cosyvoice")
ASR_MODEL = E("ASR_MODEL") or ASR_DEFAULTS.get(ASR_ENGINE, "")
TTS_MODEL = E("TTS_MODEL") or TTS_DEFAULTS.get(TTS_ENGINE, "")
ASR_DEVICE = E("ASR_DEVICE", "cuda:0")
TTS_DEVICE = E("TTS_DEVICE", "cuda:0")
DTYPE = E("MODEL_DTYPE", "float16")  # Qwen3 models; T4 has no bfloat16, use float32 if output is garbled
VOICE_DIR = E("VOICE_DIR", "")  # extra voices: <name>.wav + <name>.txt (transcript of the wav)
DEFAULT_VOICE = E("DEFAULT_VOICE", "")
ASR_URL = E("ASR_URL", "http://127.0.0.1:8001")
TTS_URL = E("TTS_URL", "http://127.0.0.1:8002")

log = logging.getLogger("speech")
logging.basicConfig(level=logging.INFO, format=f"%(asctime)s [{ROLE}] %(levelname)s %(message)s")


def model_dir(repo: str) -> str:
    """Local directory a Hugging Face repo was downloaded to by the notebook."""
    return os.path.join(WORK, "models", repo.split("/")[-1])


def torch_dtype():
    import torch
    return {"float16": torch.float16, "bfloat16": torch.bfloat16, "float32": torch.float32}[DTYPE]


# ---------------------------------------------------------------- audio utils

def decode_audio(data: bytes, target_sr: int = 16000) -> np.ndarray:
    """Any audio bytes -> mono float32 at target_sr."""
    import soundfile as sf
    try:
        wav, sr = sf.read(io.BytesIO(data), dtype="float32", always_2d=True)
        wav = wav.mean(axis=1)
    except Exception:
        import librosa  # mp3/m4a/webm etc. via ffmpeg / audioread
        with tempfile.NamedTemporaryFile(suffix=".audio") as f:
            f.write(data)
            f.flush()
            wav, sr = librosa.load(f.name, sr=None, mono=True)
    return np.ascontiguousarray(resample(wav, sr, target_sr), dtype=np.float32)


def resample(wav: np.ndarray, src: int, dst: int) -> np.ndarray:
    if src == dst:
        return wav
    import librosa
    return librosa.resample(wav, orig_sr=src, target_sr=dst)


def to_pcm16(wav: np.ndarray) -> bytes:
    return (np.clip(wav, -1.0, 1.0) * 32767.0).astype("<i2").tobytes()


def wav_bytes(pcm: bytes, sr: int) -> bytes:
    import struct
    return (b"RIFF" + struct.pack("<I", 36 + len(pcm)) + b"WAVEfmt "
            + struct.pack("<IHHIIHH", 16, 1, 1, sr, sr * 2, 2, 16) + b"data" + struct.pack("<I", len(pcm)) + pcm)


def scan_voice_dir():
    """[(name, wav_path, transcript)] from VOICE_DIR."""
    out = []
    if VOICE_DIR and os.path.isdir(VOICE_DIR):
        for wav in sorted(Path(VOICE_DIR).rglob("*.wav")):
            txt = wav.with_suffix(".txt")
            if txt.exists():
                out.append((wav.stem, str(wav), txt.read_text(encoding="utf-8").strip()))
            else:
                log.warning("voice %s skipped: missing %s", wav.name, txt.name)
    return out


# ---------------------------------------------------------------- ASR engines

QWEN_LANG = {"zh": "Chinese", "en": "English", "yue": "Cantonese", "ja": "Japanese", "ko": "Korean",
             "de": "German", "fr": "French", "es": "Spanish", "ru": "Russian", "it": "Italian", "pt": "Portuguese"}


class ASR:
    def __init__(self):
        self.lock = threading.Lock()
        self.engine = "mock" if MOCK else ASR_ENGINE
        getattr(self, f"_load_{self.engine}")()

    def _load_mock(self):
        pass

    def _load_sensevoice(self):
        from funasr import AutoModel
        from funasr.utils.postprocess_utils import rich_transcription_postprocess
        self.post = rich_transcription_postprocess
        self.model = AutoModel(model=ASR_MODEL, hub="hf", device=ASR_DEVICE, disable_update=True, disable_pbar=True)

    def _load_whisper(self):
        from faster_whisper import WhisperModel
        idx = int(ASR_DEVICE.split(":")[1]) if ":" in ASR_DEVICE else 0
        self.model = WhisperModel(ASR_MODEL, device="cuda", device_index=idx, compute_type="float16")

    def _load_qwen3(self):
        from qwen_asr import Qwen3ASRModel
        self.model = Qwen3ASRModel.from_pretrained(ASR_MODEL, dtype=torch_dtype(), device_map=ASR_DEVICE,
                                                   max_inference_batch_size=1, max_new_tokens=512)

    def _load_firered(self):
        repo = os.path.join(WORK, "FireRedASR2S")
        sys.path.insert(0, repo)
        import torch
        torch.cuda.set_device(ASR_DEVICE)
        from fireredasr2s.fireredasr2 import FireRedAsr2, FireRedAsr2Config
        cfg = FireRedAsr2Config(use_gpu=True, use_half=False, beam_size=3, nbest=1, decode_max_len=0,
                                softmax_smoothing=1.25, aed_length_penalty=0.6, eos_penalty=1.0, return_timestamp=False)
        kind = "llm" if "LLM" in ASR_MODEL else "aed"
        self.model = FireRedAsr2.from_pretrained(kind, model_dir(ASR_MODEL), cfg)
        self.punc = None
        punc_dir = model_dir("FireRedTeam/FireRedPunc")
        if os.path.isdir(punc_dir):
            from fireredasr2s.fireredpunc.punc import FireRedPunc, FireRedPuncConfig
            self.punc = FireRedPunc.from_pretrained(punc_dir, FireRedPuncConfig(use_gpu=True))

    def transcribe(self, wav: np.ndarray, language: str) -> str:
        lang = (language or "auto").lower()
        with self.lock:
            return getattr(self, f"_run_{self.engine}")(wav, lang)

    def _run_mock(self, wav, lang):
        return f"<|zh|><|NEUTRAL|>mock {len(wav) / 16000:.2f}s"

    def _run_sensevoice(self, wav, lang):
        if lang not in ("auto", "zh", "en", "yue", "ja", "ko"):
            lang = "auto"
        res = self.model.generate(input=wav, cache={}, language=lang, use_itn=True, batch_size_s=60)
        return self.post(res[0]["text"]) if res else ""

    def _run_whisper(self, wav, lang):
        segs, _ = self.model.transcribe(wav, language=None if lang == "auto" else lang, beam_size=5, vad_filter=True)
        return "".join(s.text for s in segs).strip()

    def _run_qwen3(self, wav, lang):
        res = self.model.transcribe(audio=(wav, 16000), language=QWEN_LANG.get(lang))
        return res[0].text.strip() if res else ""

    def _run_firered(self, wav, lang):
        import soundfile as sf
        with tempfile.NamedTemporaryFile(suffix=".wav") as f:
            sf.write(f.name, wav, 16000, subtype="PCM_16")
            res = self.model.transcribe(["utt"], [f.name])
        text = res[0]["text"] if res else ""
        if text and self.punc:
            text = self.punc.process([text])[0]["punc_text"]
        return text


# ---------------------------------------------------------------- TTS engines

class TTS:
    """stream() yields float32 numpy chunks at self.sample_rate."""

    def __init__(self):
        self.lock = threading.Lock()
        self.voices = {}
        self.default = ""
        self.engine = "mock" if MOCK else TTS_ENGINE
        getattr(self, f"_load_{self.engine}")()
        if DEFAULT_VOICE and self.find(DEFAULT_VOICE):
            self.default = self.find(DEFAULT_VOICE)
        log.info("TTS %s %s, %d Hz, voices=%s, default=%s", self.engine, TTS_MODEL, self.sample_rate,
                 list(self.voices), self.default)

    def find(self, voice: str) -> str:
        if not voice:
            return ""
        low = {k.lower(): k for k in self.voices}
        for v in (voice, voice.split(":")[-1]):  # also accept "Model:voice" names (SiliconFlow style)
            if v.lower() in low:
                return low[v.lower()]
        return ""

    def pick(self, voice: str) -> str:
        return self.find(voice) or self.default

    # mock
    def _load_mock(self):
        self.sample_rate = 24000
        self.voices = {"default": None}
        self.default = "default"

    def _stream_mock(self, text, spk, speed, instructions):
        for _ in range(3):  # 0.3 s of 440 Hz per chunk
            t = np.arange(int(0.3 * self.sample_rate)) / self.sample_rate
            yield (0.2 * np.sin(2 * np.pi * 440 * t)).astype(np.float32)

    # CosyVoice2 / Fun-CosyVoice3: zero-shot voices, real streaming
    def _load_cosyvoice(self):
        repo = os.path.join(WORK, "CosyVoice")
        sys.path[:0] = [repo, os.path.join(repo, "third_party/Matcha-TTS")]
        import torch
        torch.cuda.set_device(TTS_DEVICE)
        from cosyvoice.cli.cosyvoice import AutoModel
        self.model = AutoModel(model_dir=model_dir(TTS_MODEL), fp16=True)
        self.sample_rate = self.model.sample_rate
        self.v3 = "cosyvoice3" in TTS_MODEL.lower()
        voices = [("default", os.path.join(repo, "asset/zero_shot_prompt.wav"), "希望你以后能够做的比我还好呦。")]
        for name, wav, text in voices + scan_voice_dir():
            prompt = f"You are a helpful assistant.<|endofprompt|>{text}" if self.v3 else text
            try:
                self.model.add_zero_shot_spk(prompt, wav, name)
                self.voices[name] = wav
            except Exception as e:  # a bad prompt file should not stop the server
                log.error("voice %s failed: %s", name, e)
        self.default = "default"

    def _stream_cosyvoice(self, text, spk, speed, instructions):
        if instructions:
            instr = (f"You are a helpful assistant. {instructions}<|endofprompt|>" if self.v3
                     else f"{instructions}<|endofprompt|>")
            gen = self.model.inference_instruct2(text, instr, self.voices[spk], zero_shot_spk_id=spk,
                                                 stream=True, speed=speed)
        else:
            gen = self.model.inference_zero_shot(text, "", "", zero_shot_spk_id=spk, stream=True, speed=speed)
        for out in gen:
            yield out["tts_speech"].squeeze(0).float().cpu().numpy()

    # Qwen3-TTS: CustomVoice = built-in speakers (+ instructions), Base = voice clone from VOICE_DIR
    def _load_qwen3(self):
        from qwen_tts import Qwen3TTSModel
        self.model = Qwen3TTSModel.from_pretrained(TTS_MODEL, device_map=TTS_DEVICE, dtype=torch_dtype(),
                                                   attn_implementation="sdpa")
        self.lang = E("TTS_LANGUAGE", "Auto")
        self.clone = "base" in TTS_MODEL.lower()
        if self.clone:
            for name, wav, text in scan_voice_dir():
                self.voices[name] = self.model.create_voice_clone_prompt(ref_audio=wav, ref_text=text)
            if not self.voices:
                raise RuntimeError("Qwen3-TTS Base 模型需要在 VOICE_DIR 里放 名字.wav + 名字.txt 作为克隆音色，"
                                   "或者改用 CustomVoice 模型")
        else:
            for s in self.model.get_supported_speakers():
                self.voices[s] = s
        self.default = "Vivian" if "Vivian" in self.voices else next(iter(self.voices))
        _, self.sample_rate = self._qwen3_generate("你好。", self.default, "")

    def _qwen3_generate(self, text, spk, instructions):
        if self.clone:
            return self.model.generate_voice_clone(text=text, language=self.lang, voice_clone_prompt=self.voices[spk])
        kw = {"instruct": instructions} if instructions else {}
        return self.model.generate_custom_voice(text=text, language=self.lang, speaker=spk, **kw)

    def _stream_qwen3(self, text, spk, speed, instructions):
        # the qwen-tts package returns whole sentences; xiaozhi sends one sentence per request anyway
        wavs, _ = self._qwen3_generate(text, spk, instructions)
        wav = np.asarray(wavs[0], dtype=np.float32)
        if speed and abs(speed - 1.0) > 0.01:
            import librosa
            wav = librosa.effects.time_stretch(wav, rate=speed)
        yield wav

    def stream(self, text: str, voice: str, speed: float, instructions: str):
        spk = self.pick(voice)
        with self.lock:
            yield from getattr(self, f"_stream_{self.engine}")(text, spk, speed, instructions)


# ---------------------------------------------------------------- app

asr = None
tts = None
http = None  # gateway client


def load_models():
    global asr, tts
    if ROLE in ("asr", "all"):
        t = time.time()
        asr = ASR()
        log.info("ASR %s %s loaded in %.1fs", asr.engine, ASR_MODEL, time.time() - t)
    if ROLE in ("tts", "all"):
        t = time.time()
        tts = TTS()
        for _ in tts.stream("你好。", "", 1.0, ""):  # warm up so the first real request is fast
            pass
        log.info("TTS loaded in %.1fs", time.time() - t)


@asynccontextmanager
async def lifespan(_app):
    global http
    if ROLE == "gateway":
        import httpx
        http = httpx.AsyncClient(timeout=httpx.Timeout(180.0, connect=5.0))
    else:
        load_models()
    yield
    if http:
        await http.aclose()


app = FastAPI(title="xiaozhi speech server", lifespan=lifespan)


def check_key(request: Request):
    if API_KEY and request.headers.get("authorization", "") != f"Bearer {API_KEY}":
        raise HTTPException(status_code=401, detail="invalid api key")


@app.exception_handler(Exception)
def on_error(request: Request, exc: Exception):
    log.exception("unhandled error")
    return JSONResponse({"error": {"message": str(exc)}}, status_code=500)


if ROLE == "gateway":
    from starlette.background import BackgroundTask

    async def forward(request: Request, base: str):
        req = http.build_request(request.method, base + request.url.path, content=await request.body(),
                                 headers={k: v for k, v in request.headers.items()
                                          if k.lower() in ("content-type", "accept")})
        try:
            resp = await http.send(req, stream=True)
        except Exception as e:
            raise HTTPException(503, f"worker unavailable: {e}")
        hdrs = {k: v for k, v in resp.headers.items() if k.lower() in ("content-type", "x-sample-rate")}
        return StreamingResponse(resp.aiter_raw(), status_code=resp.status_code, headers=hdrs,
                                 background=BackgroundTask(resp.aclose))

    @app.get("/")
    @app.get("/health")
    async def health():
        out = {"ok": True}
        for name, base in (("asr", ASR_URL), ("tts", TTS_URL)):
            try:
                out[name] = (await http.get(base + "/health", timeout=3)).json()
            except Exception:
                out[name] = None
                out["ok"] = False
        return out

    @app.post("/v1/audio/transcriptions", dependencies=[Depends(check_key)])
    async def g_asr(request: Request):
        return await forward(request, ASR_URL)

    @app.post("/v1/audio/speech", dependencies=[Depends(check_key)])
    async def g_tts(request: Request):
        return await forward(request, TTS_URL)

    @app.get("/v1/voices", dependencies=[Depends(check_key)])
    async def g_voices(request: Request):
        return await forward(request, TTS_URL)

    @app.post("/admin/shutdown", dependencies=[Depends(check_key)])
    async def g_shutdown():
        """Asks the notebook to stop (its keep-alive loop watches this file), freeing the GPU."""
        Path(WORK, "shutdown").touch()
        log.info("shutdown requested")
        return {"ok": True}

    @app.get("/v1/models", dependencies=[Depends(check_key)])
    async def g_models():
        data = []
        for base in (ASR_URL, TTS_URL):
            try:
                data += (await http.get(base + "/v1/models", timeout=3)).json()["data"]
            except Exception:
                pass
        return {"object": "list", "data": data}

else:
    @app.get("/")
    @app.get("/health")
    def health():
        return {"ok": True, "asr": asr and f"{asr.engine}:{ASR_MODEL}", "tts": tts and f"{tts.engine}:{TTS_MODEL}"}

    @app.get("/v1/models", dependencies=[Depends(check_key)])
    def models():
        ids = ([ASR_MODEL] if asr else []) + ([TTS_MODEL] if tts else [])
        return {"object": "list", "data": [{"id": i, "object": "model", "owned_by": "local"} for i in ids]}

    @app.get("/v1/voices", dependencies=[Depends(check_key)])
    def voices():
        return {"voices": list(tts.voices) if tts else [], "default": tts.default if tts else ""}

    @app.post("/v1/audio/transcriptions", dependencies=[Depends(check_key)])
    def transcriptions(file: UploadFile = File(...), model: str = Form(""), language: str = Form(""),
                       response_format: str = Form("json")):
        if asr is None:
            raise HTTPException(503, "ASR not loaded")
        t = time.time()
        try:
            wav = decode_audio(file.file.read())
        except Exception as e:
            raise HTTPException(400, f"cannot decode audio: {e}")
        text = asr.transcribe(wav, language) if len(wav) else ""
        log.info("ASR %.2fs audio in %.2fs: %s", len(wav) / 16000, time.time() - t, text)
        if response_format == "text":
            return PlainTextResponse(text)
        if response_format == "verbose_json":
            return {"text": text, "duration": len(wav) / 16000, "language": language or "auto"}
        return {"text": text}

    class SpeechRequest(BaseModel):
        input: str
        model: str = ""
        voice: str = ""
        response_format: str = "pcm"
        speed: float = 1.0
        sample_rate: int = 0
        instructions: str = ""

    @app.post("/v1/audio/speech", dependencies=[Depends(check_key)])
    def speech(req: SpeechRequest):
        if tts is None:
            raise HTTPException(503, "TTS not loaded")
        text = req.input.strip()
        if not text:
            raise HTTPException(400, "input is empty")
        fmt = req.response_format.lower()
        if fmt not in ("pcm", "wav"):
            raise HTTPException(400, "response_format must be pcm or wav")
        out_sr = req.sample_rate or 24000  # OpenAI pcm is 24 kHz
        speed = req.speed if req.speed and req.speed > 0 else 1.0
        t0 = time.time()

        def pcm_chunks():
            n = 0
            for chunk in tts.stream(text, req.voice, speed, req.instructions):
                if n == 0:
                    log.info("TTS first chunk after %.2fs", time.time() - t0)
                pcm = to_pcm16(resample(chunk, tts.sample_rate, out_sr))
                n += len(pcm)
                yield pcm
            log.info("TTS %.2fs audio in %.2fs: %s", n / 2 / out_sr, time.time() - t0, text[:40])

        if fmt == "pcm":
            return StreamingResponse(pcm_chunks(), media_type="audio/pcm", headers={"X-Sample-Rate": str(out_sr)})
        return Response(wav_bytes(b"".join(pcm_chunks()), out_sr), media_type="audio/wav")
