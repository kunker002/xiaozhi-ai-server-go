# 在自己的 GPU 服务器上运行语音服务（SSH + ngrok）

和 Kaggle 版用的是同一个语音服务（`speech_server.py`），只是跑在你自己的服务器上，不受每周 30 小时和单次 12 小时的限制。

## 在控制台一键部署

1. 打开控制台「自有服务器语音」页面。
2. 填服务器地址、SSH 端口、用户名，以及密码或私钥，点「测试 SSH 连接」。成功后会显示 Python 版本、GPU 和磁盘空间，并记录服务器指纹（以后指纹变了会拒绝连接，防止被冒充；重装系统后点「信任新指纹」）。
3. 填 ngrok Authtoken（可选固定域名），选语音识别和语音合成模型，保存后点「启动」。

平台会登录服务器，把 `xiaozhi_speech.py`、`speech_server.py` 和 `config.json`（含 ngrok token 和服务密钥，权限 600）上传到工作目录（默认 `~/xiaozhi-speech`），然后在后台启动。它会：

- 先启动网关和 ngrok 隧道，平台拿到公网地址后就可以随时停止；
- 每个引擎建一个虚拟环境（`--system-site-packages`，复用解释器里已装的 CUDA 版 PyTorch，没有就在虚拟环境里安装）；
- 下载模型，启动识别和合成两个进程（两张卡时各用一张），全部就绪后平台自动创建「自有服务器语音识别」「自有服务器语音合成」模型配置，并可切换默认智能体。

页面上能看到 `launcher.log` 的最后 200 行。点「停止」会登录服务器结束整个进程组，释放显存。第二次启动会复用已装好的依赖和模型，几分钟就能就绪。

## 服务器要求

- NVIDIA 显卡和驱动（`nvidia-smi` 能用），显存 8 GB 以上，磁盘留 20 GB 左右。
- Python 3.9 以上；如果有 conda 或镜像自带的 PyTorch，把「Python」填成那个解释器（例如 `/root/miniconda3/bin/python`），可以省去下载 PyTorch。
- git（CosyVoice 和 FireRedASR2 需要从 GitHub 拉代码）。
- 能访问 PyPI、Hugging Face、GitHub 和 ngrok。国内服务器可以填 Hugging Face 镜像 `https://hf-mirror.com` 和 pip 镜像；GitHub 访问不了时，CosyVoice 和 FireRedASR2 装不上，可先选 SenseVoice 加 Qwen3-TTS。
- 不需要 root，也不需要开放端口：服务只监听 127.0.0.1，经 ngrok 对外。

## 手动运行

把本目录的 `xiaozhi_speech.py`、`speech_server.py` 复制到服务器同一个目录，新建 `config.json`：

```json
{"ngrok_token": "你的 ngrok token", "ngrok_domain": "", "api_key": "自己生成的一长串随机字符",
 "config": {"ASR_ENGINE": "sensevoice", "TTS_ENGINE": "cosyvoice", "PORT": 18000}}
```

然后运行 `python3 xiaozhi_speech.py`，日志里的 `XIAOZHI_PUBLIC_URL=` 就是要填到 ASR / TTS 配置里的 base_url，api_key 填同一个。在这个目录 `touch shutdown` 即可停止。
