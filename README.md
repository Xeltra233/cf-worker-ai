# cf-worker-ai

一个用 Go 编写的 Cloudflare Workers AI 多协议网关。它可以同时运行在普通服务器和 Cloudflare Workers 上，对外提供 OpenAI、Anthropic、Gemini 兼容端点；Cloudflare Account ID 与 API Token 只保存在服务端，下游客户端只需要网关地址、`GATEWAY_API_KEY` 和纯模型短名。

网关不会给模型名添加渠道前缀，也不会向下游返回 `@cf/厂商/...`。例如 Cloudflare 上游模型 `@cf/openai/gpt-oss-20b` 对外显示并使用为 `gpt-oss-20b`。

## 功能

- 实时读取 Cloudflare Text Generation 模型目录。
- OpenAI `Models`、legacy `Completions`、`Chat Completions` 和 `Responses`。
- Anthropic `Messages`，包括标准命名 SSE 与客户端函数工具。
- Gemini `generateContent` 和 `streamGenerateContent`。
- 函数工具声明、调用、参数流式拼装、结果回传和继续生成。
- OpenAI、Anthropic、Gemini 各自的错误格式、usage 和停止原因。
- 普通 Go HTTP 服务器与标准 Go/Wasm Cloudflare Worker 共用同一网关核心。
- 无第三方 Go 运行时依赖；Worker 只使用官方 `wasm_exec.js` 和项目内的最小 JavaScript 桥。

## 请求路径

```text
OpenAI / Anthropic / Gemini 客户端
                 |
                 | GATEWAY_API_KEY
                 v
          cf-worker-ai 网关
                 |
                 | CF_ACCOUNT_ID + CF_API_TOKEN
                 v
       Cloudflare Workers AI REST API
```

下游客户端不需要 Cloudflare Account ID，也不能拿到 Cloudflare API Token。项目直接调用 Workers AI，不要求 Cloudflare AI Gateway 的 `gateway_id`。

## 安全提醒

如果 API Token 曾经出现在聊天记录、终端共享、截图或公开日志中，请先在 Cloudflare 控制台撤销并重新创建 Token，再进行部署。不要把真实值提交到 `.env.example`、`.dev.vars.example`、Wrangler `vars` 或 Git。

建议：

- `CF_API_TOKEN` 使用单独创建的最小权限 Token。
- `GATEWAY_API_KEY` 使用独立、足够长的随机值，不要与 Cloudflare Token 相同。
- 公网服务器必须放在 HTTPS 反向代理之后。
- Gemini 优先用 `x-goog-api-key`，避免 query key 被外部代理访问日志记录。
- 定期轮换两个 Key，并检查 Cloudflare 与网关访问日志。

## 环境要求

- Go 1.24 或更高版本。
- Node.js 20 或更高版本。
- npm。
- 部署 Worker 时需要一个 Cloudflare 账号和 Wrangler 登录权限。

Cloudflare API Token 至少需要当前账号的：

- `Workers AI - Read`
- `Workers AI - Edit`

官方 Token 模板可以预填这些权限。Account ID 是 32 位十六进制字符串。

## 必需配置

| 名称 | 用途 |
|---|---|
| `CF_ACCOUNT_ID` | Cloudflare Account ID，用于拼接 Workers AI 与模型目录 URL |
| `CF_API_TOKEN` | 调用 Cloudflare Workers AI 的 Bearer Token |
| `GATEWAY_API_KEY` | 网关向下游公开的访问 Key |

普通服务器还支持：

| 名称 | 用途 | 默认值 |
|---|---|---|
| `LISTEN_ADDR` | 完整监听地址，例如 `127.0.0.1:8080` | 空 |
| `PORT` | 仅指定端口 | `8080` |

`LISTEN_ADDR` 的优先级高于 `PORT`。

## 普通服务器部署

### 容器部署

仓库根目录提供了 `Dockerfile`，托管服务器可以直接按容器项目构建，不需要自动识别嵌套的 Go 模块：

```bash
docker build -t cf-worker-ai .
docker run --rm -p 8080:8080 \
  -e CF_ACCOUNT_ID="replace-with-cloudflare-account-id" \
  -e CF_API_TOKEN="replace-with-new-cloudflare-api-token" \
  -e GATEWAY_API_KEY="replace-with-random-gateway-key" \
  cf-worker-ai
```

容器默认监听环境变量 `PORT` 指定的端口，未设置时为 `8080`。部署环境仍需以 Secret 方式注入三个必需配置，不要写进镜像或仓库。

### 1. 安装并构建

```bash
npm install
npm run build:server
```

产物位于：

- Windows：`build/cf-worker-ai.exe`
- Linux/macOS：`build/cf-worker-ai`

也可以直接开发运行：

```bash
npm run server
```

### 2. 配置环境变量

复制 `.env.example`，写入已经轮换过的真实值。Go 程序不会自动读取 `.env`，需要由 shell、systemd、容器平台或进程管理器注入。

Linux/macOS 示例：

```bash
export CF_ACCOUNT_ID="replace-with-cloudflare-account-id"
export CF_API_TOKEN="replace-with-new-cloudflare-api-token"
export GATEWAY_API_KEY="replace-with-random-gateway-key"
export LISTEN_ADDR="127.0.0.1:8080"
./build/cf-worker-ai
```

Windows PowerShell 示例：

```powershell
$env:CF_ACCOUNT_ID = "replace-with-cloudflare-account-id"
$env:CF_API_TOKEN = "replace-with-new-cloudflare-api-token"
$env:GATEWAY_API_KEY = "replace-with-random-gateway-key"
$env:LISTEN_ADDR = "127.0.0.1:8080"
.\build\cf-worker-ai.exe
```

生产环境建议使用 systemd、Docker、Kubernetes 或其他进程管理器，并由 Caddy、Nginx、Traefik 等提供 HTTPS。健康检查路径为 `GET /health`，它不读取或显示 secret。

## Cloudflare Worker 部署

### 1. 安装并登录

```bash
npm install
npx wrangler login
npx wrangler whoami
```

### 2. 写入三个 Secret

```bash
npx wrangler secret put CF_ACCOUNT_ID
npx wrangler secret put CF_API_TOKEN
npx wrangler secret put GATEWAY_API_KEY
```

不要改成 Wrangler `vars`。项目已在 `wrangler.jsonc` 的 `secrets.required` 中声明三个必需值。

### 3. 部署

```bash
npm run deploy
```

Wrangler 会先编译 Go/Wasm，再上传 Worker。当前完整构建的 gzip 上传体积约为 2.8 MiB，低于 Workers Free 的 3 MiB gzip 上传限制，但升级 Go 或依赖后仍应重新执行 `npm run dry-run` 检查。

### 本地 Worker

```bash
copy .dev.vars.example .dev.vars
npm run dev
```

在 Linux/macOS 上可使用：

```bash
cp .dev.vars.example .dev.vars
npm run dev
```

`.dev.vars` 已被 Git 忽略。只能放测试或本地 secret，不能提交。

## 客户端基础配置

假设网关域名是 `https://gateway.example`。

### OpenAI 兼容软件

| 设置 | 值 |
|---|---|
| API 类型 | OpenAI compatible |
| Base URL | `https://gateway.example/v1` |
| API Key | `GATEWAY_API_KEY` 的值 |
| Model | `/v1/models` 返回的纯短名，例如 `gpt-oss-20b` |

不需要填写 Cloudflare Account ID，也不要把客户端 Base URL 设成 Cloudflare 的直连地址。

### Anthropic SDK/软件

- Base URL：`https://gateway.example`
- API Key：`GATEWAY_API_KEY`
- `anthropic-version`：`2023-06-01`

### Gemini SDK/软件

- Base URL：`https://gateway.example`
- API version：`v1beta`
- API Key：`GATEWAY_API_KEY`
- Model：纯短名

如果某个 Gemini SDK 版本不允许自定义 `baseUrl`，请使用下面的 REST 示例。

## 公开端点

| 方法与路径 | 协议 | 鉴权 |
|---|---|---|
| `GET /health` | 通用健康检查 | 无 |
| `GET /v1/models` | OpenAI Models | Bearer |
| `POST /v1/completions` | OpenAI legacy Completions | Bearer |
| `POST /v1/chat/completions` | OpenAI Chat Completions | Bearer |
| `POST /v1/responses` | OpenAI Responses | Bearer |
| `POST /v1/messages` | Anthropic Messages | `x-api-key` 或 Bearer |
| `POST /v1beta/models/{model}:generateContent` | Gemini GenerateContent | `x-goog-api-key`、Bearer 或 `?key=` |
| `POST /v1beta/models/{model}:streamGenerateContent` | Gemini 流式 GenerateContent | `x-goog-api-key`、Bearer 或 `?key=` |

所有 `OPTIONS` 预检请求免鉴权。模型、目录与推理请求都需要 `GATEWAY_API_KEY`。

## curl 示例

以下示例使用占位域名和占位 Key。

### 健康检查

```bash
curl "https://gateway.example/health"
```

### 实时模型目录

```bash
curl "https://gateway.example/v1/models" \
  -H "Authorization: Bearer replace-with-gateway-key"
```

### OpenAI legacy Completions

```bash
curl "https://gateway.example/v1/completions" \
  -H "Authorization: Bearer replace-with-gateway-key" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-oss-20b","prompt":"用一句话解释 Neurons。","max_tokens":128}'
```

### OpenAI Chat Completions

```bash
curl "https://gateway.example/v1/chat/completions" \
  -H "Authorization: Bearer replace-with-gateway-key" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-oss-20b","messages":[{"role":"user","content":"你好"}]}'
```

流式：

```bash
curl -N "https://gateway.example/v1/chat/completions" \
  -H "Authorization: Bearer replace-with-gateway-key" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-oss-20b","messages":[{"role":"user","content":"逐字输出 hello"}],"stream":true}'
```

### OpenAI Responses

```bash
curl "https://gateway.example/v1/responses" \
  -H "Authorization: Bearer replace-with-gateway-key" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-oss-20b","instructions":"回答简短","input":"什么是 Workers AI？"}'
```

### Anthropic Messages

```bash
curl "https://gateway.example/v1/messages" \
  -H "x-api-key: replace-with-gateway-key" \
  -H "anthropic-version: 2023-06-01" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-oss-20b","max_tokens":256,"messages":[{"role":"user","content":"你好"}]}'
```

流式时在请求 JSON 中加入 `"stream":true`，并使用 `curl -N`。

### Gemini generateContent

```bash
curl "https://gateway.example/v1beta/models/gpt-oss-20b:generateContent" \
  -H "x-goog-api-key: replace-with-gateway-key" \
  -H "Content-Type: application/json" \
  -d '{"contents":[{"role":"user","parts":[{"text":"你好"}]}]}'
```

### Gemini streamGenerateContent

```bash
curl -N "https://gateway.example/v1beta/models/gpt-oss-20b:streamGenerateContent?alt=sse" \
  -H "x-goog-api-key: replace-with-gateway-key" \
  -H "Content-Type: application/json" \
  -d '{"contents":[{"role":"user","parts":[{"text":"逐字输出 hello"}]}]}'
```

### 函数工具

工具能力取决于模型。需要函数调用时，优先从 Cloudflare 模型页面确认 `Function calling`，可先用 `gpt-oss-20b` 测试：

```bash
curl "https://gateway.example/v1/chat/completions" \
  -H "Authorization: Bearer replace-with-gateway-key" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-oss-20b","messages":[{"role":"user","content":"巴黎天气如何？"}],"tools":[{"type":"function","function":{"name":"weather","description":"查询天气","parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}}]}'
```

模型返回 `tool_calls` 后，由客户端执行函数，再把 assistant tool call 和对应的 `role:"tool"` 结果一起放入下一次请求。网关不在服务端替你执行工具。

## JavaScript SDK 示例

### OpenAI

```javascript
import OpenAI from "openai";

const gatewayURL = process.env.GATEWAY_URL ?? "https://gateway.example";
const client = new OpenAI({
  apiKey: process.env.GATEWAY_API_KEY,
  baseURL: `${gatewayURL}/v1`,
});

const models = await client.models.list();
const completion = await client.chat.completions.create({
  model: "gpt-oss-20b",
  messages: [{ role: "user", content: "你好" }],
});

console.log(models.data.map((model) => model.id));
console.log(completion.choices[0].message);
```

Responses：

```javascript
const response = await client.responses.create({
  model: "gpt-oss-20b",
  input: "用一句话介绍 Cloudflare Workers AI。",
});

console.log(response.output_text);
```

### Anthropic

```javascript
import Anthropic from "@anthropic-ai/sdk";

const client = new Anthropic({
  apiKey: process.env.GATEWAY_API_KEY,
  baseURL: process.env.GATEWAY_URL ?? "https://gateway.example",
});

const message = await client.messages.create({
  model: "gpt-oss-20b",
  max_tokens: 256,
  messages: [{ role: "user", content: "你好" }],
});

console.log(message.content);
```

### Gemini

```javascript
import { GoogleGenAI } from "@google/genai";

const ai = new GoogleGenAI({
  apiKey: process.env.GATEWAY_API_KEY,
  httpOptions: {
    baseUrl: process.env.GATEWAY_URL ?? "https://gateway.example",
    apiVersion: "v1beta",
  },
});

const result = await ai.models.generateContent({
  model: "gpt-oss-20b",
  contents: "你好",
});

console.log(result.text);
```

不同版本的 Gemini SDK 对自定义 `baseUrl` 支持可能不同；REST 端点是稳定兼容边界。

## 模型目录与短名

`GET /v1/models` 每次都会实时调用：

```text
GET /accounts/{CF_ACCOUNT_ID}/ai/models/search
```

网关只读取当前 Text Generation 模型，并将上游完整 ID 的最后一段作为短名：

```text
@cf/openai/gpt-oss-20b -> gpt-oss-20b
```

规则：

- 下游响应和错误不会返回完整 `@cf/...` 名称。
- 推理请求必须使用短名。
- 每次推理都会实时把短名反向解析为当前上游完整 ID，不维护静态模型缓存。
- 两个不同上游模型出现相同短名时，该短名会从 `/v1/models` 中省略；请求它会返回 409，而不是随机选择。
- `/v1/models` 只表示模型当前可见，不表示所有模型都支持工具、视觉或相同速率。

## 流式差异

| 协议 | 终止方式 |
|---|---|
| OpenAI Chat/Completions | SSE `data:`，最后发送 `[DONE]` |
| OpenAI Responses | Responses 语义事件，例如 `response.output_text.delta`、`response.completed` |
| Anthropic | 命名 SSE，例如 `message_start`、`content_block_delta`、`message_stop` |
| Gemini | 每个 SSE `data:` 是一个 GenerateContentResponse；不会暴露 OpenAI `[DONE]` |

客户端取消下游请求时，网关会取消上游请求。Worker 桥按块传输并处理背压，不会等待整个 SSE 完成后一次性返回。

## Workers Free、Neurons 与速率

以下信息按 2026-08-09 的 Cloudflare 官方文档核验：

- Workers Free 每个账号每天提供 `10,000 Neurons`。
- 额度在 `00:00 UTC` 重置，即北京时间每日 `08:00`。
- Neurons 是跨模型表示 GPU 计算量的计费单位，不是 token。
- Text Generation 默认限制为每分钟 300 次请求，但这不是所有模型的统一固定限制。
- `kimi-k2.6`、`kimi-k2.7-code`、`glm-5.2` 的标准 Workers AI 限制为每账号、每模型每分钟 20 次，并需要付费计费方式或预付 AI Gateway credits。

按 token 计费的文本模型使用各自的输入/输出费率：

```text
消耗 Neurons =
  输入 token × 输入 Neurons/百万 ÷ 1,000,000
  + 输出 token × 输出 Neurons/百万 ÷ 1,000,000
```

以 `gpt-oss-20b` 的官方费率为例：

- 每百万输入 token：18,182 Neurons
- 每百万输出 token：27,273 Neurons

如果一次请求输入 1,000 token、输出 500 token：

```text
1,000 × 18,182 / 1,000,000
+ 500 × 27,273 / 1,000,000
= 31.82 Neurons
```

理论上 `10,000 / 31.82 ≈ 314` 次。只计算单一方向时，10,000 Neurons 约等于 55 万输入 token，或约 36.7 万输出 token；真实对话会同时计算输入与输出，多轮历史也会重复计入输入，因此不存在统一的“每天固定多少 token”答案。

网关不自行硬编码 token 日额度或 RPM 限流。Cloudflare 返回的配额/限速错误会按目标协议净化并映射为 HTTP 429。

## 已知限制

- 请求正文最大 1 MiB。
- 只支持文本与客户端函数工具。
- 图片、音频、文件、代码执行、Google Search、Web Search、MCP、Anthropic server tools 等无法等价映射的能力返回 400，不会静默丢弃。
- legacy Completions 不支持 token ID prompt 或函数工具。
- Responses 函数工具通过 Chat adapter 实现；该路径不能依赖上游保存的 `previous_response_id`，客户端需要回传完整 input。
- `safetySettings` 自定义阈值无法映射到 Workers AI Chat，Gemini 请求会明确返回 400。
- 标准 Go/Wasm 在单个 isolate 内依靠协作式 goroutine；Cloudflare 可以横向扩展，但实际吞吐仍受 isolate 资源、模型延迟、账号 RPM 和模型 RPM 限制。
- `/v1/models` 实时访问 Cloudflare，目录延迟和失败会反映到当前请求。

## 错误与排查

| 状态 | 常见原因 |
|---|---|
| 400 | JSON、协议字段或不支持功能无效 |
| 401 | `GATEWAY_API_KEY` 缺失、错误，或多个鉴权载体互相冲突 |
| 403 | 上游拒绝当前请求 |
| 404 | 短模型名不存在 |
| 409 | 多个上游模型拥有相同短名 |
| 413 | 请求正文超过 1 MiB |
| 429 | Cloudflare 账号/模型速率或额度限制 |
| 502 | Cloudflare Token/权限、上游故障或无效上游响应 |
| 504 | 上游请求超时 |

排查顺序：

1. 请求 `GET /health`，确认网关运行。
2. 请求 `GET /v1/models`，确认 Cloudflare Account ID、Token 权限和模型目录可用。
3. 确认客户端使用纯短模型名，不是 `@cf/...`。
4. 确认下游 Key 是 `GATEWAY_API_KEY`，不是 `CF_API_TOKEN`。
5. 检查 Cloudflare Dashboard 的 Workers AI 用量、模型限制和 Token 权限。
6. 查看响应的 `x-request-id`；Anthropic 同时返回 `request-id`。

上游错误正文不会原样转发，因此需要结合 Cloudflare Dashboard 和服务端日志排查权限或配额问题。

## Key 轮换

### Cloudflare Token

1. 在 Cloudflare 创建新的最小权限 Token。
2. 服务器更新 `CF_API_TOKEN` 并重启；Worker 重新执行 `npx wrangler secret put CF_API_TOKEN`。
3. 完成 `/v1/models` 与一次最小推理 smoke test。
4. 撤销旧 Token。

### 网关 Key

1. 生成新的随机 `GATEWAY_API_KEY`。
2. 更新服务器环境变量或执行 `npx wrangler secret put GATEWAY_API_KEY`。
3. 更新所有下游客户端。
4. 确认旧 Key 返回 401。

当前实现只接受一个外部 Key，因此需要安排短暂切换窗口。

## 验证

```bash
npm run verify
```

该命令执行：

- 文档与示例检查
- Go 格式检查
- Worker JavaScript 语法检查
- 全部 Go 和 Worker 桥测试
- Go race detector
- `go vet`
- 原生服务器构建
- Go/Wasm Worker 构建
- Wrangler dry-run 与实际 gzip 上传体积检查

部署后还应执行最小 live smoke：

1. `/health`
2. `/v1/models`
3. 一个非流式文本请求
4. 一个短流式请求
5. 如使用工具，再执行一次完整工具闭环

## 官方资料

- [Cloudflare Workers AI OpenAI compatibility](https://developers.cloudflare.com/workers-ai/configuration/open-ai-compatibility/)
- [Cloudflare Workers AI REST API](https://developers.cloudflare.com/workers-ai/get-started/rest-api/)
- [Cloudflare Model Search API](https://developers.cloudflare.com/api/resources/ai/subresources/models/methods/list/)
- [Cloudflare Workers secrets](https://developers.cloudflare.com/workers/configuration/secrets/)
- [Cloudflare Workers AI pricing](https://developers.cloudflare.com/workers-ai/platform/pricing/)
- [Cloudflare Workers AI limits](https://developers.cloudflare.com/workers-ai/platform/limits/)
- [Cloudflare traditional function calling](https://developers.cloudflare.com/workers-ai/features/function-calling/traditional/)
- [OpenAI function calling](https://developers.openai.com/api/docs/guides/function-calling)
- [Anthropic Messages](https://platform.claude.com/docs/en/api/messages)
- [Gemini GenerateContent](https://ai.google.dev/api/generate-content)
