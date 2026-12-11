# 在 Kaggle 免费 GPU 上部署语音识别和语音合成

[`xiaozhi-speech-kaggle.ipynb`](xiaozhi-speech-kaggle.ipynb) 在 Kaggle 的免费 GPU 上运行开源模型，并通过 ngrok 暴露成 OpenAI 兼容接口，小智服务端直接用现有的 `openai` 类型 ASR / TTS 对接，不需要改代码。

每次运行在 notebook 开头选一个语音识别引擎和一个语音合成引擎：

| 类型 | `ENGINE` | 默认模型 | 特点 |
| --- | --- | --- | --- |
| 语音识别 | `sensevoice`（默认） | [SenseVoiceSmall](https://huggingface.co/FunAudioLLM/SenseVoiceSmall) | 最快，中/粤/英/日/韩 |
| 语音识别 | `qwen3` | [Qwen3-ASR-1.7B](https://github.com/QwenLM/Qwen3-ASR)（可换 0.6B） | 30 种语言、22 种中文方言 |
| 语音识别 | `firered` | [FireRedASR2-AED](https://huggingface.co/FireRedTeam/FireRedASR2-AED) + FireRedPunc | 普通话准确率最高，自动加标点 |
| 语音识别 | `whisper` | faster-whisper `large-v3-turbo` | 多语言，中文不如上面几个 |
| 语音合成 | `cosyvoice`（默认） | [CosyVoice2-0.5B](https://huggingface.co/FunAudioLLM/CosyVoice2-0.5B)（可换 [Fun-CosyVoice3](https://huggingface.co/FunAudioLLM/Fun-CosyVoice3-0.5B-2512)） | 真流式，首包快，可克隆音色 |
| 语音合成 | `qwen3` | [Qwen3-TTS-12Hz-1.7B-CustomVoice](https://github.com/QwenLM/Qwen3-TTS)（可换 0.6B 或 Base） | 自带 9 个音色，支持语气/方言指令；Base 用于克隆 |

接口：`POST /v1/audio/transcriptions`、`POST /v1/audio/speech`（`pcm` 边合成边返回，也支持 `wav`）。

这些模型要求的 transformers 版本互相冲突（CosyVoice 和 FireRedASR2 要 4.51，Qwen3-ASR 要 4.57.6，Qwen3-TTS 要 4.57.3），所以 notebook 给选中的 ASR 和 TTS 各建一个虚拟环境（共用 Kaggle 自带的 PyTorch），分别跑在两张 T4 上，前面再由一个网关统一对外提供接口和 API Key 校验。

另有 `GET /v1/voices`（列出音色）和 `GET /health`。

## 在管理平台一键启动（推荐）

管理控制台的「Kaggle 语音」页面可以代替下面的手动步骤：

1. 准备 Kaggle 账号（已验证手机号）和 ngrok 账号。
2. 在 Kaggle → Settings → API 点 **Create New Token**，得到 API Key（新版是 `KGAT_` 开头的令牌，旧版 kaggle.json 里的 key 也可以）。
3. 在控制台填写 Kaggle 用户名、API Key、ngrok Authtoken（可选填 ngrok 固定域名），选好语音识别和语音合成引擎，点「测试 Kaggle 连接」确认能看到本周 GPU 额度，然后保存。
4. 点「启动」。服务端会通过 Kaggle API 把 notebook 以**私有**方式上传并用 GPU T4 x2 运行，从运行日志里读到 ngrok 地址，确认 `/health` 可访问后自动创建或更新「Kaggle 语音识别」「Kaggle 语音合成」两个模型配置；勾选了对应开关时，还会把默认智能体切换过去。
5. 点「停止」会让 notebook 退出并释放 GPU；运行到设定的小时数也会自动停止。

说明：

- Kaggle 的 Secrets 不能通过 API 设置，所以平台推送的 notebook 里会带上 ngrok Authtoken 和平台自动生成的服务密钥（notebook 始终为私有，只有你自己能看到）。不要在 Kaggle 上把这个 notebook 改成公开；如果担心泄露，可以随时在 ngrok 后台重置 Authtoken。
- Kaggle API Key、ngrok Authtoken 保存在服务端数据库里，控制台只显示掩码。
- notebook 一开始运行就会先连上 ngrok，之后在安装依赖、加载模型期间也可以点「停止」。还在排队等 GPU、或刚开始运行不到 1 分钟时，平台没法远程停止，请点「在 Kaggle 上停止」到 Kaggle 页面点 Cancel run。
- 填写 ngrok 固定域名后，平台不依赖读取 Kaggle 日志就能知道服务地址，更稳。

下面是不经过管理平台、手动在 Kaggle 网页上运行的方法。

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

首次运行大约 5 到 15 分钟，取决于选的模型（安装依赖 3 到 8 分钟，下载并加载模型 1 到 5 分钟）。

第一个配置单元可以修改：

- `ASR_ENGINE` / `ASR_MODEL`：引擎和模型，模型留空用上表的默认值
- `TTS_ENGINE` / `TTS_MODEL`：同上，例如 `FunAudioLLM/Fun-CosyVoice3-0.5B-2512`、`Qwen/Qwen3-TTS-12Hz-0.6B-CustomVoice`
- `MODEL_DTYPE`：Qwen3 模型的精度，默认 `float16`。T4 不支持 `bfloat16`，如果自测单元里合成出来是噪音、或识别结果和原文差很多，改成 `float32`（更慢但稳）
- `VOICE_DIR` / `DEFAULT_VOICE`：自定义音色，见下文
- `TTS_LANGUAGE`：仅 Qwen3-TTS，默认 `Auto`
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

`model` 字段只用于显示，服务端实际使用 notebook 里加载的模型。换引擎后要同步改 `voice`：

| TTS 引擎 | `voice` 可填 |
| --- | --- |
| CosyVoice | `default`，或 `VOICE_DIR` 里的音色名 |
| Qwen3-TTS CustomVoice | `Vivian`、`Serena`（中文女声）、`Uncle_Fu`（中文男声）、`Dylan`（北京话）、`Eric`（四川话）、`Ryan`、`Aiden`（英文）、`Ono_Anna`（日文）、`Sohee`（韩文） |
| Qwen3-TTS Base | `VOICE_DIR` 里的音色名 |

notebook 的自测单元会打印当前可用的音色，也可以访问 `GET /v1/voices` 查看。

## 4. 自定义音色

CosyVoice 和 Qwen3-TTS Base 都支持零样本克隆：给一段 3 到 10 秒的清晰人声和它的文字，就能用这个声音说话。

1. 准备 `小美.wav`（16 kHz 以上，单人、无背景音乐）和 `小美.txt`（wav 里说的原话）。
2. 把这两个文件上传为一个 Kaggle Dataset，在 notebook 里 Add Input 加上它。
3. 把 `VOICE_DIR` 设为数据集路径（例如 `/kaggle/input/my-voices`），重新运行。
4. 服务端 TTS 的 `voice` 填 `小美`。

`voice` 填不存在的名字时会使用 `DEFAULT_VOICE`。服务端传来的 `instructions`（例如「用四川话说」「语气开心一点」）会转给 CosyVoice 或 Qwen3-TTS CustomVoice 做指令合成。

## 5. 限制和注意事项

- **Kaggle 额度**：GPU 每周约 30 小时（每周重置），单次会话最长 12 小时，交互模式下长时间无操作会被断开。会话结束后 ngrok 地址就失效，小智会因为 ASR / TTS 请求失败而无法对话，需要重新运行 notebook。所以这套方案适合自己测试和日常轻量使用，不适合需要 24 小时在线的场景。
- **Kaggle 规则**：Kaggle notebook 面向数据科学和机器学习用途。我没有找到明确禁止 ngrok 隧道的条款，但 Kaggle 保留终止会话、限制账号的权利。请只给自己的设备使用，不要把地址公开给别人，不要用来跑与 AI 无关的服务，并以 Kaggle 当前的服务条款为准。
- **ngrok 免费版**：每月 1 GB 出站流量、2 万次请求。TTS 返回 24 kHz PCM 约每秒 48 KB，1 GB 大约能合成 5.8 小时语音；`sample_rate` 改成 16000 大约 8.7 小时。超出后需要等下个月或升级。ngrok 的浏览器警告页只拦截浏览器访问，不影响小智服务端调用。
- **延迟**：请求要经过 ngrok 转发到 Kaggle 的海外机房，国内网络下每次请求通常会多出几百毫秒。CosyVoice 是真流式，首包最快。Qwen3-TTS 的 Python 包按整句返回，要等一句话合成完才开始播放，句子长时等待更明显；想要更快可以换 0.6B。Qwen3-ASR 和 FireRedASR2 比 SenseVoice 慢，但准确率更高。
- **GPU 型号**：如果分到的是 P100，新版 PyTorch 可能已不支持，请换 T4 x2。
- **精度**：T4 不支持 `bfloat16`，Qwen3 模型默认用 `float16`。官方示例都是 `bfloat16`，`float16` 偶尔会数值溢出，出现问题就改 `MODEL_DTYPE = "float32"`。
- **依赖版本**：notebook 直接使用 Kaggle 自带的 PyTorch，每个引擎的虚拟环境只覆盖它需要的库版本。如果 Kaggle 镜像升级后安装或加载失败，请根据报错调整安装单元里的版本，或带上日志提 issue。
