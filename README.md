# xiaozhi-ai-server-go

用 Go 编写的 [小智 AI（xiaozhi-esp32）](https://github.com/78/xiaozhi-esp32) 后端服务，参考 [xinnan-tech/xiaozhi-esp32-server](https://github.com/xinnan-tech/xiaozhi-esp32-server) 的协议与功能实现，管理控制台使用 Meta 开源的 [Astryx](https://github.com/meta/astryx) 设计系统构建，并直接打包进 Go 二进制。

- 单个二进制：设备 WebSocket、OTA 接口、管理 API 与 Web 控制台都在同一个端口
- 兼容官方固件：WebSocket 协议（hello / listen / abort / mcp / tts / stt / llm 表情）、二进制协议 v1/v2/v3、OTA 接口与设备 Token 格式
- 语音管线：Opus 解码 → VAD 断句 → 语音识别 → 大模型流式输出 → 按句合成 → Opus 编码实时下发
- 设备 MCP：自动握手并读取设备工具（音量、亮度、拍照等），交给大模型以 function calling 调用
- 外部 MCP：在控制台接入任意 MCP 服务（stdio / SSE / Streamable HTTP），工具与设备工具一起交给大模型
- 模型接入：ASR / LLM / TTS 全部使用 OpenAI 兼容接口，可对接 DeepSeek、通义千问、智谱、豆包、Ollama、硅基流动（SenseVoice / CosyVoice2）、OpenAI 等
- 控制台：概览、智能体（角色与模型组合）、模型配置（含连通性测试）、MCP 服务、设备管理（绑定智能体）、聊天记录、浏览器在线语音测试

## 快速开始

### Docker

```bash
mkdir -p data && cp config.example.yaml data/config.yaml   # 按需填写 api_key、修改管理员密码
docker compose up -d --build
```

打开 `http://<服务器IP>:8000/`，用 `config.yaml` 中的管理员账号登录（默认 `admin` / `admin123`，请务必修改）。

### 本地编译

依赖 Go 1.26+、Node.js 20+ 和 libopus（Debian/Ubuntu：`apt install libopus-dev`，macOS：`brew install opus`）。

```bash
cp config.example.yaml config.yaml
make web      # 构建控制台到 web/dist（会被嵌入二进制）
make build    # 输出 bin/xiaozhi-server
./bin/xiaozhi-server -config config.yaml
```

开发控制台时运行 `make dev-web`，Vite 会把 `/api` 与 `/xiaozhi` 代理到本地 8000 端口。

## 设备接入

在固件的 OTA 地址中填写 `http://<服务器IP>:8000/xiaozhi/ota/`。设备启动时请求 OTA，服务端返回 WebSocket 地址 `ws://<服务器IP>:8000/xiaozhi/v1/`（也可在 `server.websocket_url` 中固定，例如经过反向代理的 `wss://` 地址）。

| 接口 | 说明 |
| --- | --- |
| `GET/POST /xiaozhi/ota/` | OTA：下发服务器时间、WebSocket 地址/Token、固件更新 |
| `GET /xiaozhi/ota/download/{file}` | 固件下载（把 `<板型>_<版本>.bin` 放进 `server.firmware_dir`） |
| `WS /xiaozhi/v1/` | 设备会话，Header 或 Query 携带 `Device-Id`、`Client-Id`、`Authorization`、`Protocol-Version` |
| `/api/*` | 管理 API（需登录） |
| `/` | 管理控制台 |

开启 `server.auth.enabled` 后，设备必须携带 OTA 下发的 Token（HMAC-SHA256，与 Python 版格式一致）；`allowed_devices` 中的设备可免 Token。

## 手机语音对讲（无需小智硬件）

管理员在控制台「用户管理」中创建账号（可为每个用户指定智能体），用户用手机浏览器打开 `http://<服务器地址>:8000/talk` 登录后即可直接对话：

- **按住说话**：按住按钮说话，松开后识别并回答（类似对讲机）
- **免提对话**：连续聆听，说完停顿约一秒自动识别
- **打字**：直接输入文字

每个用户对应一台虚拟设备 `user-<用户ID>`，会出现在设备列表中，聊天记录可在控制台和手机端查看。用户可在手机端修改密码、清空记录；停用或删除用户会立即断开其对话。`user-` 开头的设备 ID 为保留前缀，只能用登录后下发的 Token 连接，OTA 接口不会为它签发 Token。

> 手机浏览器只允许在 **HTTPS**（或 localhost）页面使用麦克风。公网或局域网使用时，请在前面加一层 HTTPS 反向代理（如 Caddy、Nginx），然后访问 `https://<域名>/talk`。

| 接口 | 说明 |
| --- | --- |
| `POST /api/user/login` | 用户登录 |
| `GET /api/user/me`、`POST /api/user/password` | 个人信息、修改密码 |
| `GET /api/user/voice-client` | 获取本用户虚拟设备的 WebSocket 凭证 |
| `GET/DELETE /api/user/messages` | 查看 / 清空自己的聊天记录 |
| `GET/POST /api/users`、`PUT/DELETE /api/users/{id}` | 管理员管理用户 |

## 配置说明

`config.yaml` 只放静态配置（端口、管理员、VAD 参数、唤醒词等）。智能体、模型和设备绑定保存在 SQLite 中，在控制台修改后对新连接立即生效。`seed` 段只在数据库为空时写入一次，用来在首次启动时预置模型与默认智能体。

模型配置字段：

| 类型 | 字段 |
| --- | --- |
| 大语言模型 | `base_url`、`api_key`、`model`、`temperature`、`max_tokens` |
| 语音识别 | `base_url`、`api_key`、`model`、`language`（调用 `/audio/transcriptions`） |
| 语音合成 | `base_url`、`api_key`、`model`、`voice`、`response_format`（`pcm` 流式或 `wav`）、`sample_rate`、`speed`（调用 `/audio/speech`） |

想用免费 GPU 自己跑开源的 SenseVoice、Qwen3-ASR、FireRedASR2、CosyVoice 或 Qwen3-TTS，可以在控制台的「Kaggle 语音」页面填好 Kaggle 和 ngrok 密钥后一键启动，详见 [deploy/kaggle](deploy/kaggle/README.md)。有自己的 GPU 服务器的话，用「自有服务器语音」页面填 SSH 登录信息和 ngrok 密钥，平台会登录服务器安装并启动同样的服务，详见 [deploy/ssh](deploy/ssh/README.md)。

## 外部 MCP 服务

在控制台「MCP 服务」页面可以接入外部 MCP 服务（高德地图、搜索、Home Assistant、数据库、自己写的工具等）。服务端作为 MCP 客户端保持连接，把这些服务的工具和设备工具一起交给大模型调用，对所有智能体生效。

- 接入方式：
  - **Streamable HTTP**：填 URL（如 `https://example.com/mcp`），可加请求头（如 `Authorization: Bearer xxx`）
  - **SSE**：旧版 HTTP+SSE 协议，填 SSE 地址（如 `https://mcp.amap.com/sse?key=...`）
  - **stdio**：在服务端机器上启动本地进程，如 `npx -y @modelcontextprotocol/server-filesystem /data` 或 `uvx mcp-server-fetch`
- 「导入 JSON」支持 Claude Desktop、Cursor、xiaozhi-esp32-server 通用的格式：

  ```json
  {
    "mcpServers": {
      "amap": {"url": "https://mcp.amap.com/sse?key=你的高德Key"},
      "fetch": {"command": "uvx", "args": ["mcp-server-fetch"]},
      "search": {"type": "streamable-http", "url": "https://example.com/mcp", "headers": {"Authorization": "Bearer xxx"}}
    }
  }
  ```

  `type` 可省略：有 `command` 视为 stdio，URL 以 `/sse` 结尾视为 SSE，其余按 Streamable HTTP；`"disabled": true` 导入为停用状态。
- 「测试连接」会连一次并列出工具；「开放的工具」可只开放部分工具（留空全部开放），工具太多会占用大模型上下文、拖慢回复。
- 连接断开会自动重连（指数退避，最长 5 分钟），服务端发来工具列表变更通知时会自动刷新。
- 工具名会转成大模型可用的格式（`.` 等字符替换为 `_`）；与内置工具或设备工具重名时以后者为准，多个 MCP 服务之间重名时自动加 `_s<编号>` 后缀。
- 请求头和环境变量中名字含 key / secret / token / auth 的值在控制台中只显示为 `••••••`。
- stdio 方式会在服务端执行控制台里填写的命令，请保管好管理员密码。官方 Docker 镜像不含 Node.js / Python，需要 `npx` / `uvx` 时请自行在镜像中安装，或改用 HTTP 方式接入。

### 对话中的工具卡片（无人机直播、仪表盘、航拍图片）

在手机对讲页 `/talk`、控制台「在线测试」和「聊天记录」里，如果大模型调用的 MCP 工具返回了可以展示的内容，对话里会多出一张卡片，点按钮弹出窗口查看，随时可以关闭。配合 [dji-dock-mcp](https://github.com/kunker002/dji-dock-mcp)（大疆机场 MCP）：

| 你说 | 调用的工具 | 卡片里能看 |
| --- | --- | --- |
| 「打开无人机直播」 | `start_live` / `get_live_streams` / `list_cameras` | **实时视频**（默认 HTTP-FLV，用 mpegts.js；没有 FLV 地址或浏览器不支持时用 HLS），旁边是同一机场的实时仪表盘 |
| 「看看机场 / 飞机状态」 | `get_flight_status` / `get_device` / `list_devices` | **仪表盘**：电量、相对高度、水平/垂直速度、距返航点、剩余飞行时间、风速、航向罗盘、舱盖、温湿度、降雨、起飞前检查，以及高度/速度曲线 |
| 「看看刚才拍的照片」 | `list_media` | **图片与视频**：缩略图网格，点开大图可缩放、左右滑动、播放视频；**全景图**（文件名含 PANO 或 2:1 的照片）用 360° 查看器拖动环视 |

- 判断规则是通用的：结果 JSON 里有 `play_urls`、带 `summary` 的设备、或图片/视频/m3u8/flv 链接就会出卡片，其他 MCP 服务按这个格式返回也能用。
- 弹窗打开期间，仪表盘每 2 秒重新调用一次工具刷新数据。只有 MCP 服务标记为只读（`readOnlyHint`）的工具才允许这样刷新（`POST /api/user/tool-refresh`、`POST /api/tool-refresh`），控制类工具不会被重复执行。
- 卡片会以 `card` 角色保存在聊天记录里，刷新页面后仍可再打开；它不会进入大模型的上下文。
- **http 地址自动走代理**：卡片里 `http://` 开头的图片、视频、直播（FLV / HLS）地址，会换成本服务的代理地址 `/api/media-proxy?...` 加载，所以对讲页用 HTTPS 也能播放，手机不在机场局域网也能看，全景图也不再受跨域限制。代理链接带签名、24 小时有效，且只签发在本人聊天记录卡片里出现过的地址（`POST /api/user/media-sign`、`POST /api/media-sign`），不是开放代理；HLS 播放列表会被改写，分片也经代理；视频支持拖动进度（Range）。`https://` 地址仍由浏览器直接加载。
- **本机地址自动纠正**：机场平台的播放地址模板常写成 `http://127.0.0.1:8088/...`（流媒体服务和机场平台在同一台机器）。这个地址只在机场平台那台机器上有效，所以卡片里 `127.0.0.1` / `localhost` 的地址会自动换成「MCP 服务」里填写的那台服务器的地址（端口和路径不变），HLS 列表里写成本机地址的分片同样会被换掉并走代理。如果 MCP 服务也填的是 `127.0.0.1`（两者在同一台机器上），地址保持不变。
- 注意事项：
  - 图片要有链接，机场平台需配置「媒体访问地址前缀」；本服务所在机器需要能访问这些 http 地址。
  - `https://` 的图片若要用 360° 查看，对象存储需允许跨域（CORS），否则退回为可左右滑动的平面图。
  - 只有带 `features.tool_cards` 的网页客户端会收到卡片，小智硬件不受影响。

## 会话流程

1. 设备发送 `hello`（可声明 `features.mcp`），服务端回复 `hello` 与下行音频参数（默认 opus 24kHz / 60ms）
2. 设备 `listen start`（auto / manual / realtime）后上传 Opus 音频；auto 模式由服务端 VAD 判断一句话结束，manual 模式在 `listen stop` 时识别
3. 识别结果以 `stt` 下发，随后 `tts start` → 每句 `sentence_start`（带文本）+ Opus 音频帧 → `tts stop`
4. 大模型可调用内置工具（`get_current_time`、`end_conversation`）、设备 MCP 工具和外部 MCP 工具，最多 `chat.max_tool_rounds` 轮
5. `listen detect` 携带文本时：唤醒词直接回复问候语，其他文本直接进入对话；`abort` 立即打断播报
6. 说出退出词或空闲超过 `chat.idle_timeout_seconds` 秒后断开

控制台的「在线测试」以 `audio_params.format = "pcm"` 连接同一个 WebSocket 接口，浏览器直接收发 PCM，无需 Opus。

## 目录结构

```
cmd/xiaozhi-server      入口
internal/config         配置加载
internal/store          SQLite 存储（模型、智能体、设备、用户、MCP 服务、聊天记录）
internal/auth           设备 Token、控制台与用户登录 Token、密码哈希
internal/audio          PCM / WAV / Opus / 二进制协议
internal/vad            能量 VAD
internal/providers      asr / llm / tts（OpenAI 兼容）
internal/session        设备会话：协议处理、对话管线、设备 MCP
internal/mcphub         外部 MCP 服务连接（stdio / SSE / Streamable HTTP）
internal/server         HTTP 路由、OTA、管理 API
web/                    Astryx + React 控制台（构建产物嵌入二进制）
```

## 测试

```bash
make test
```

`internal/mcphub/hub_test.go` 分别用 Streamable HTTP、SSE 和 stdio 三种方式连接测试 MCP 服务，验证工具过滤、重名处理、调用与停用；`internal/server/mcp_test.go` 覆盖导入、密钥遮盖、测试连接与删除接口。

`internal/server/e2e_test.go` 用模拟的 OpenAI 兼容服务走完整链路：OTA → WebSocket hello → 设备 MCP 握手 → Opus 语音上行 → VAD → ASR → LLM 调用设备工具（同时检查外部 MCP 工具已提供给大模型）→ TTS → Opus 下行 → 聊天记录入库。

## 与 Python 版的差异

- 目前只内置 OpenAI 兼容的 ASR / LLM / TTS，未包含各厂商私有协议（如火山双流式 TTS、阿里云实时 ASR）、Edge TTS、本地 FunASR 模型；可在 `internal/providers` 中按接口扩展
- VAD 使用轻量的能量检测，而不是 Silero 模型；嘈杂环境可调高 `vad.threshold`
- 暂未实现 MQTT 网关、视觉（拍照识图）接口、声纹识别和意图识别插件
