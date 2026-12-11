# 在 Kaggle 免费 GPU 上部署语音识别和语音合成

[`xiaozhi-speech-kaggle.ipynb`](xiaozhi-speech-kaggle.ipynb) 在 Kaggle 的免费 GPU 上运行开源模型，并通过 ngrok 暴露成 OpenAI 兼容接口，小智服务端直接用现有的 `openai` 类型 ASR / TTS 对接，不需要改代码。

| 能力 | 模型 | 接口 |
| --- | --- | --- |
| 语音识别 | [SenseVoiceSmall](https://huggingface.co/FunAudioLLM/SenseVoiceSmall)（默认，中/粤/英/日/韩），可换 faster-whisper `large-v3-turbo` | `POST /v1/audio/transcriptions` |
| 语音合成 | [CosyVoice2-0.5B](https://huggingface.co/FunAudioLLM/CosyVoice2-0.5B)（默认）或 [Fun-CosyVoice3-0.5B-2512](https://huggingface.co/FunAudioLLM/Fun-CosyVoice3-0.5B-2512) | `POST /v1/audio/speech`，`pcm` 边合成边返回，也支持 `wav` |

另有 `GET /v1/voices`（列出音色）和 `GET /health`。

## 1. 准备

1. **Kaggle 账号**：在 Settings 里验证手机号，否则 notebook 不能联网、也不能用 GPU。
2. **ngrok 账号**：注册后在后台复制 Authtoken；在 Domains 页面可以看到账号自带的免费固定域名（例如 `xxx.ngrok-free.app`），每次启动地址都不变，服务端配置只需填一次。
3. **自己生成一个 API Key**，用来保护公网地址，例如在终端运行 `openssl rand -hex 24`。

## 2. 在 Kaggle 上运行

1. Kaggle → Create → New Notebook → File → Import Notebook，上传 `xiaozhi-speech-kaggle.ipynb`。
2. 右侧 Settings：Accelerator 选 **GPU T4 x2**，Internet 打开。
3. Add-ons → Secrets 添加以下密钥，并勾选给这个 notebook 使用（密钥只保存在 Kaggle，不要写进 notebook 或发给别人）：

   | 名称 | 必填 | 内容 |
   | --- | --- | --- |
   | `NGROK_AUTHTOKEN` | 是 | ngrok Authtoken |
   | `XIAOZHI_API_KEY` | 建议 | 上一步生成的 API Key |
   | `NGROK_DOMAIN` | 否 | ngrok 固定域名，不填时 ngrok 会用账号默认的域名 |

4. 调试：直接 Run All。倒数第二个单元会经过公网地址合成一句话再识别回来，能听到声音、看到识别结果就说明通了。
5. 日常使用：Save Version → **Save & Run All (Commit)**。这样在后台运行，关掉浏览器也不会断，到 `MAX_HOURS`（默认 11.5 小时）自动退出。不用的时候在 Kaggle 的 Your Work 里停止运行，以节省额度。

首次运行大约 5 到 8 分钟（安装依赖约 3 到 5 分钟，下载并加载模型 1 到 3 分钟）。

第一个配置单元可以修改：

- `TTS_MODEL`：`CosyVoice2-0.5B` 或 `Fun-CosyVoice3-0.5B-2512`
- `ASR_ENGINE` / `ASR_MODEL`：`sensevoice` + `FunAudioLLM/SenseVoiceSmall`，或 `whisper` + `large-v3-turbo`
- `VOICE_DIR`：自定义音色目录，见下文
- `MAX_HOURS`：运行多少小时后自动退出

## 3. 配置小智服务端

在管理控制台的「模型」页面新增 ASR 和 TTS（类型都选 `openai`），再在智能体里选用它们。也可以在首次启动前写进 `config.yaml` 的 `seed`：

```yaml
seed:
  providers:
    - kind: asr
      name: Kaggle SenseVoice
      type: openai
      config:
        base_url: https://你的域名.ngrok-free.app/v1
        api_key: "你的 XIAOZHI_API_KEY"
        model: SenseVoiceSmall
        language: auto        # auto / zh / en / yue / ja / ko
    - kind: tts
      name: Kaggle CosyVoice2
      type: openai
      config:
        base_url: https://你的域名.ngrok-free.app/v1
        api_key: "你的 XIAOZHI_API_KEY"
        model: CosyVoice2-0.5B
        voice: default        # 或 VOICE_DIR 里的音色名
        response_format: pcm  # 流式返回，首包更快
        sample_rate: 24000    # 想省 ngrok 流量可改成 16000
  agent:
    asr: Kaggle SenseVoice
    tts: Kaggle CosyVoice2
```

`model` 字段只用于显示，服务端实际使用 notebook 里加载的模型。

## 4. 自定义音色

CosyVoice 是零样本克隆：给一段 3 到 10 秒的清晰人声和它的文字，就能用这个声音说话。

1. 准备 `小美.wav`（16 kHz 以上，单人、无背景音乐）和 `小美.txt`（wav 里说的原话）。
2. 把这两个文件上传为一个 Kaggle Dataset，在 notebook 里 Add Input 加上它。
3. 把 `VOICE_DIR` 设为数据集路径（例如 `/kaggle/input/my-voices`），重新运行。
4. 服务端 TTS 的 `voice` 填 `小美`。

`voice` 填不存在的名字时会使用 `DEFAULT_VOICE`。服务端传来的 `instructions`（例如「用四川话说」「语气开心一点」）会转成 CosyVoice 的指令合成。

## 5. 限制和注意事项

- **Kaggle 额度**：GPU 每周约 30 小时（每周重置），单次会话最长 12 小时，交互模式下长时间无操作会被断开。会话结束后 ngrok 地址就失效，小智会因为 ASR / TTS 请求失败而无法对话，需要重新运行 notebook。所以这套方案适合自己测试和日常轻量使用，不适合需要 24 小时在线的场景。
- **Kaggle 规则**：Kaggle notebook 面向数据科学和机器学习用途。我没有找到明确禁止 ngrok 隧道的条款，但 Kaggle 保留终止会话、限制账号的权利。请只给自己的设备使用，不要把地址公开给别人，不要用来跑与 AI 无关的服务，并以 Kaggle 当前的服务条款为准。
- **ngrok 免费版**：每月 1 GB 出站流量、2 万次请求。TTS 返回 24 kHz PCM 约每秒 48 KB，1 GB 大约能合成 5.8 小时语音；`sample_rate` 改成 16000 大约 8.7 小时。超出后需要等下个月或升级。ngrok 的浏览器警告页只拦截浏览器访问，不影响小智服务端调用。
- **延迟**：请求要经过 ngrok 转发到 Kaggle 的海外机房，国内网络下每次请求通常会多出几百毫秒。CosyVoice2 在 T4 上首包大约 1 秒左右，CosyVoice3 更慢一些。
- **GPU 型号**：如果分到的是 P100，新版 PyTorch 可能已不支持，请换 T4 x2。
- **依赖版本**：notebook 直接使用 Kaggle 自带的 PyTorch，只额外固定了 `transformers==4.51.3`（CosyVoice 需要）。如果 Kaggle 镜像升级后安装或加载失败，请根据报错调整安装单元里的版本，或带上日志提 issue。
