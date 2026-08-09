# Task 1：官方文档与兼容契约

- 核验日期：2026-08-09（Asia/Shanghai）
- 范围：Cloudflare Workers AI REST/OpenAI-compatible API、实时模型目录、Worker secrets，以及 OpenAI、Anthropic、Gemini 的公开协议边界。
- 本文件冻结后续实现契约；若实现时官方文档发生变化，必须先更新本文件和 `tasks.md`。

## 1. 官方来源

### Cloudflare

1. [OpenAI compatible API endpoints](https://developers.cloudflare.com/workers-ai/configuration/open-ai-compatibility/)
   - 页面标注最后更新 2026-04-21。
   - 上游 base URL 为 `https://api.cloudflare.com/client/v4/accounts/{account_id}/ai/v1`。
   - 使用 `Authorization: Bearer {api_token}`，请求体中的模型为 Workers AI 完整 ID（例如 `@cf/openai/gpt-oss-20b`）。
   - 文档明确展示 `/v1/chat/completions`、`/v1/embeddings`，并通过 OpenAI SDK 示例展示 `/v1/responses`。
   - 文档未声明 `/v1/completions` 或 `/v1/models` 为兼容端点，不能假设它们原生存在。
2. [Workers AI REST API](https://developers.cloudflare.com/workers-ai/get-started/rest-api/)
   - 页面标注最后更新 2026-04-21。
   - Account ID 必须放入 URL；API Token 放入 Bearer header。
   - 自定义 Token 需要 `Workers AI - Read` 与 `Workers AI - Edit`；官方模板会预填权限。
3. [Model Search API](https://developers.cloudflare.com/api/resources/ai/subresources/models/methods/list/)
   - `GET /accounts/{account_id}/ai/models/search`。
   - 支持 `task`、`page`、`per_page`、`include_deprecated`、`hide_experimental`、`search` 等过滤参数。
   - 返回 Cloudflare envelope：`success`、`result`、`errors`、`messages`；可调用模型名在 `result[].name`，`result[].id` 是内部 UUID，不能作为推理模型 ID。
4. [Traditional function calling](https://developers.cloudflare.com/workers-ai/features/function-calling/traditional/)
   - 页面标注最后更新 2026-04-21。
   - 工具定义、模型发起调用、客户端执行、工具结果回传是多步流程；支持能力取决于具体模型。
5. [`gpt-oss-20b`](https://developers.cloudflare.com/workers-ai/models/gpt-oss-20b/) 与 [`gpt-oss-120b`](https://developers.cloudflare.com/workers-ai/models/gpt-oss-120b/)
   - 两个当前模型页均标记 `Function calling` 和 `Reasoning`。
   - 模型页声明支持流式 SSE，并列出 `tool_calls` 输出。
6. [Workers secrets](https://developers.cloudflare.com/workers/configuration/secrets/)
   - 页面标注最后更新 2026-07-03。
   - Secret 通过 Worker `env` 读取；生产使用 `wrangler secret put`，本地使用不提交的 `.dev.vars` 或 `.env`。
   - 不应把敏感值写入 Wrangler `vars` 或 Git；可用 `secrets.required` 声明必需 secret。
7. [AI Gateway - Workers AI](https://developers.cloudflare.com/ai-gateway/usage/providers/workersai/)
   - 页面标注最后更新 2026-08-07。
   - `cf-aig-gateway-id` 是把 Workers AI 请求接入 Cloudflare AI Gateway 时使用的可选 header。
   - 本项目直接调用 Workers AI REST API，不要求额外的 Cloudflare `gateway_id`。
8. [Workers AI pricing](https://developers.cloudflare.com/workers-ai/platform/pricing/)
   - 页面标注最后更新 2026-08-07。
   - Workers Free 每个账号每天免费分配 10,000 Neurons，00:00 UTC 重置；Neurons 是跨模型衡量 GPU 计算用量的计费单位，不是 token。
   - 每个文本模型分别公布每百万输入 token 和输出 token 的 Neurons 费率，因此不存在跨模型统一的每日 token 总量。
9. [Workers AI limits](https://developers.cloudflare.com/workers-ai/platform/limits/)
   - 页面标注最后更新 2026-08-07。
   - Text Generation 默认限制为每分钟 300 次请求；个别模型使用独立限制，不能把默认值宣称为所有模型的固定速率。
   - `@cf/moonshotai/kimi-k2.6`、`@cf/moonshotai/kimi-k2.7-code`、`@cf/zai-org/glm-5.2` 的标准 Workers AI 计费限制为每账号、每模型每分钟 20 次，并要求付费计费方式或预付 AI Gateway credits。
10. [Select models now require the Workers Paid plan](https://developers.cloudflare.com/changelog/post/2026-07-28-models-require-workers-paid/)
   - Cloudflare 于 2026-07-28 明确宣布 `kimi-k2.6`、`kimi-k2.7-code`、`glm-5.2` 不再属于 Workers Free 可调用范围。
   - Workers Free 调用这三个模型会返回 HTTP 403、内部错误码 `5035`；该错误与日 Neurons 用尽时的 429 不同。
   - 官方 docs 仓库记录显示该公告于 2026-07-29 合入，`glm-5.2` 的 `require_workers_paid=true` 模型属性于 2026-07-31 合入，因此本限制不是 2026-08-09 当日下午才写入文档的新变化。
11. [Workers AI and AI Gateway unify model access and billing](https://developers.cloudflare.com/changelog/post/2026-08-07-workers-ai-unified-billing/)
   - 自 2026-08-07 起，预付 AI Gateway credits 可访问上述三个 frontier 模型，不要求账号本身订阅 Workers Paid。
   - REST 请求需要携带 `cf-aig-gateway-id`，且对应 gateway 的 Workers AI Billing 设置为 Unified billing；标准 Workers AI 计费路径仍按 Workers Free/Workers Paid 资格判断。
12. 当前 Text Generation Free 范围快照
   - 2026-08-09 的实时 Model Search 快照共 26 个 Text Generation 模型；逐一与 Cloudflare 官方模型 JSON 元数据核对，只有上述三个带 `require_workers_paid=true`，其余 23 个属于标准 Workers Free 可调用范围并共同消耗账号每日 10,000 Neurons。
   - 23 个纯短名为：`gemma-sea-lion-v4-27b-it`、`deepseek-r1-distill-qwen-32b`、`gemma-2b-it-lora`、`gemma-4-26b-a4b-it`、`gemma-7b-it-lora`、`granite-4.0-h-micro`、`llama-3.1-8b-instruct-fp8`、`llama-3.2-11b-vision-instruct`、`llama-3.2-1b-instruct`、`llama-3.2-3b-instruct`、`llama-3.3-70b-instruct-fp8-fast`、`llama-4-scout-17b-16e-instruct`、`llama-guard-3-8b`、`llama-2-7b-chat-hf-lora`、`mistral-7b-instruct-v0.2-lora`、`mistral-small-3.1-24b-instruct`、`nemotron-3-120b-a12b`、`gpt-oss-120b`、`gpt-oss-20b`、`qwen2.5-coder-32b-instruct`、`qwen3-30b-a3b-fp8`、`qwq-32b`、`glm-4.7-flash`。
   - Pricing 表是费率表，不等同于当前可调用目录；其中可能保留已弃用或不在实时 Text Generation 搜索结果中的条目。网关仍应实时返回目录，不把本快照变成运行时白名单。
13. 同日下午成功与当前 403 的证据边界
   - 当前官方直连返回的 `403/5035` 精确对应“模型要求 Workers Paid”，并非 Neurons 日额度耗尽；日额度耗尽对应 `429/4006`。
   - 官方限制从 2026-07-28 已存在，Cloudflare 状态页在 2026-08-09 没有记录 Workers AI 资格判断事故，因此“当日下午成功”不支持把 `glm-5.2` 归入标准 Free 范围。
   - 与成功现象相符的请求差异包括：请求曾携带 `cf-aig-gateway-id` 并走 Unified billing credits、实际发送的模型 ID 与界面显示不同、客户端命中 gateway 缓存，或 Cloudflare 边缘短时资格执行不一致。缺少当日下午原始请求头、最终模型 ID、响应头与 AI Gateway/Workers AI 日志时，只能保留这些候选解释，不能把任一项写成已证实原因。

### OpenAI

1. [OpenAI Docs - Function calling](https://developers.openai.com/api/docs/guides/function-calling)
   - 工具闭环为：声明工具、收到调用、客户端执行、用调用 ID 回传结果、继续生成。
   - Responses 使用 `function_call` / `function_call_output` 和 `call_id`；可产生零个、一个或多个并行调用。
   - `tool_choice` 支持 auto、required、特定函数与 none；流式参数通过 `response.function_call_arguments.delta` 增量发送。
2. [OpenAI Docs - Streaming Responses](https://developers.openai.com/api/docs/guides/streaming-responses)
   - Responses 使用语义事件；基础序列包含 `response.created`、内容/工具增量、完成事件以及 `response.completed`，错误使用 `error`。

### Anthropic

1. [API overview](https://platform.claude.com/docs/en/api/overview)
   - 标准 headers 为 `x-api-key`（或受支持的 Bearer token）、`anthropic-version`、`content-type: application/json`。
2. [Messages API](https://platform.claude.com/docs/en/api/messages)
   - `POST /v1/messages`，支持 `system`、`messages`、`tools`、`tool_choice`、`stream`、`stop_sequences`、usage 与 stop reason。
3. [Streaming Messages](https://platform.claude.com/docs/en/build-with-claude/streaming)
   - SSE 顺序为 `message_start`，每个 block 的 `content_block_start` / `content_block_delta` / `content_block_stop`，随后 `message_delta` 与 `message_stop`。
   - 工具参数使用 `input_json_delta.partial_json`；流中也可能出现 `ping` 和 `error`。
4. [Errors](https://platform.claude.com/docs/en/api/errors)
   - 典型类型包括 `invalid_request_error`、`authentication_error`、`not_found_error`、`conflict_error`、`rate_limit_error`、`api_error`、`overloaded_error`；响应有 `request-id`。

### Gemini

1. [Gemini API Discovery document](https://generativelanguage.googleapis.com/$discovery/rest?version=v1beta)
   - 2026-08-09 读取到 revision `20260806`。
   - `POST v1beta/{+model}:generateContent` 与 `POST v1beta/{+model}:streamGenerateContent` 均使用 `GenerateContentRequest` / `GenerateContentResponse`。
   - 请求核心字段包括 `contents`、`systemInstruction`、`tools`、`toolConfig`、`generationConfig`；响应包括 `candidates`、`usageMetadata`、`promptFeedback`、`modelVersion`。
   - `Part` 支持 `text`、`inlineData`、`fileData`、`functionCall`、`functionResponse` 等；函数调用模式包括 `AUTO`、`ANY`、`NONE`、`VALIDATED`。
2. [GenerateContent API](https://ai.google.dev/api/generate-content)
   - `streamGenerateContent` 官方 REST 示例使用 `?alt=sse`，事件数据为 `GenerateContentResponse`。
   - `functionDeclarations` 由客户端声明；模型返回 `FunctionCall`，下一轮可用 `FunctionResponse` 回传结果。
3. [Gemini API keys](https://ai.google.dev/gemini-api/docs/api-key)
   - REST 示例使用 `x-goog-api-key`；官方要求把 Key 当作密码，不能放进客户端或源码。

上述页面在核验时均返回 HTTP 200。Cloudflare 文档是上游能力的最高优先级；厂商文档只定义本 Worker 对外应模拟的协议。

## 2. 架构结论

本项目是一个独立 Cloudflare Worker，不是 Cloudflare 控制台中的 AI Gateway 实例：

```text
OpenAI / Anthropic / Gemini 客户端
              |
              | GATEWAY_API_KEY
              v
      本项目 Cloudflare Worker
              |
              | CF_ACCOUNT_ID 写入 URL
              | CF_API_TOKEN 写入 Bearer header
              v
https://api.cloudflare.com/client/v4/accounts/{id}/ai/v1
```

必需运行时变量：

| 名称 | 用途 | 存储 |
|---|---|---|
| `CF_ACCOUNT_ID` | 拼接 Workers AI 与模型目录 URL | Worker secret（避免把用户实际值提交到仓库） |
| `CF_API_TOKEN` | 调用 Cloudflare 上游 | Worker secret |
| `GATEWAY_API_KEY` | 保护本 Worker 的公开端点 | Worker secret |

不得把对话中出现过的实际 Account ID 或 Token 写入源码、配置、测试快照、日志或文档。部署前应轮换已经在聊天中暴露过的 Token。

### 2.1 Free 用量与速率语义

- Free 每日额度是账号级 `10,000 Neurons`，不是每个模型各 10,000，也不是固定 token 包；北京时间每日 08:00（00:00 UTC）重置。
- 对按 token 计量的文本模型，日用量按下式累计：`输入 token 数 x 输入 Neurons/百万 + 输出 token 数 x 输出 Neurons/百万`，两项均除以 1,000,000。
- 例如 `gpt-oss-20b` 的官方费率为每百万输入 18,182 Neurons、每百万输出 27,273 Neurons；反过来约为每 1 Neuron 可处理 55 个输入 token 或生成 36.7 个输出 token。只消耗一种方向时，10,000 Neurons 分别约等于 55 万输入 token 或 36.7 万输出 token，实际对话必须同时扣除输入与输出。
- 示例：一次请求输入 1,000 token、输出 500 token，约消耗 `1000 x 18182 / 1000000 + 500 x 27273 / 1000000 = 31.82 Neurons`，10,000 Neurons 理论上约可承载 314 次这种请求。多轮对话重发的历史消息也计入输入 token，因此实际次数会随上下文增长而下降。
- 网关不实现静态 token 配额或本地 RPM 限流，因为模型费率、例外限制和账号计费状态会变化；Cloudflare 返回的额度/限速错误由网关净化后映射为目标协议的 429。

## 3. 实时模型目录与纯短名契约

### 3.1 上游读取

每次 `/v1/models` 请求都实时分页调用：

```text
GET https://api.cloudflare.com/client/v4/accounts/{CF_ACCOUNT_ID}/ai/models/search
    ?task=Text%20Generation
    &include_deprecated=false
    &page={n}
    &per_page=100
Authorization: Bearer {CF_API_TOKEN}
```

- 不使用 Cache API、KV、静态列表或仓库中的 `model_ids.txt` / `model_redirects.txt` 作为运行时事实来源。
- 上游失败、返回非 JSON、`success=false` 或分页异常时返回 502；不得用过期静态列表兜底。
- 只接受 `result[].name` 为非空字符串的条目；内部 UUID `result[].id` 永远不下发。

### 3.2 短名算法

```text
full = "@cf/openai/gpt-oss-20b"
short = full 在最后一个 "/" 之后的部分
      = "gpt-oss-20b"
```

- 下游只看到纯短名，例如 `gpt-oss-20b`。
- 不添加 `[cf-worker-ai渠道] ` 或任何其他前缀。
- 不返回 `@cf/`、厂商段或完整上游 ID。
- 所有推理响应和 SSE 事件中的 `model` 字段也改写为客户端请求的纯短名。

### 3.3 冲突与反向解析

- 每次模型目录读取后建立请求级 `short -> full` 表。
- 两个不同 full ID 产生同一 short 时，该 short 标记为冲突：从 `/v1/models` 省略，直接请求该 short 返回 409；不能按顺序静默选择。
- 未找到的 short 返回 404 model-not-found。
- 每个推理请求同样实时读取目录后解析 short，保证新上架/下架立即生效。

### 3.4 `/v1/models` 输出

该端点要求外部鉴权，返回 OpenAI list shape：

```json
{
  "object": "list",
  "data": [
    {
      "id": "gpt-oss-20b",
      "object": "model",
      "created": 0,
      "owned_by": "cf-worker-ai"
    }
  ]
}
```

结果按短名稳定排序。响应体、headers 与错误均不得包含完整上游模型名。

## 4. 公开路由契约

| 公开路由 | 上游/实现策略 | 非流式 | 流式 |
|---|---|---|---|
| `GET /health` | 本地健康状态，不读取或显示 secret | JSON | 不适用 |
| `GET /v1/models` | 实时 Model Search，转换成纯短名 | OpenAI list | 不适用 |
| `POST /v1/chat/completions` | 规范化后调用原生 `/ai/v1/chat/completions` | 原生 OpenAI shape，改写 model | 解析上游 SSE、改写 model、保留 `[DONE]` |
| `POST /v1/completions` | prompt 转 Chat，再合成 legacy Completions | OpenAI completion | 合成 `text_completion` chunks 与 `[DONE]` |
| `POST /v1/responses` | 基本文本请求可走原生 Responses；函数工具或需转换的输入走 Chat adapter | OpenAI Response object | Responses 语义事件 |
| `POST /v1/messages` | Anthropic Messages <-> OpenAI Chat adapter | Anthropic Message | Anthropic named SSE events |
| `POST /v1beta/models/{model}:generateContent` | Gemini Content <-> OpenAI Chat adapter | GenerateContentResponse | 不适用 |
| `POST /v1beta/models/{model}:streamGenerateContent` | Gemini Content <-> OpenAI Chat adapter | 不适用 | SSE `data: GenerateContentResponse`；接受/默认 `alt=sse` |

`{model}` 是 URL 编码后的纯短名，不是完整 Workers AI ID。

## 5. 外部鉴权契约

所有模型、目录与推理端点都验证 `GATEWAY_API_KEY`；仅 `/health` 与 CORS `OPTIONS` 不需要。

| 客户端协议 | 接受的载体 |
|---|---|
| OpenAI | `Authorization: Bearer {GATEWAY_API_KEY}` |
| Anthropic | `x-api-key: {GATEWAY_API_KEY}`；兼容 Bearer |
| Gemini | `x-goog-api-key: {GATEWAY_API_KEY}`；兼容 Bearer 与仅限 Gemini 路由的 `?key=` |

- 同一请求出现多个非空且值不一致的凭据时返回 401。
- 比较不采用普通早退字符串比较；实现固定长度/固定工作量比较。
- 不把任一外部 credential 转发给 Cloudflare；上游只使用 `CF_API_TOKEN`。
- Gemini query key 仅为 SDK/REST 兼容保留，日志不得记录原始查询串。
- Anthropic 缺少 `anthropic-version` 时按 `2023-06-01` 解释；该版本被支持。显式未知版本返回 400，不静默猜测新语义。

## 6. 请求/响应转换契约

### 6.1 OpenAI Chat Completions

- 解析纯短名并把上游 `model` 替换成完整 ID。
- 保留常用文本、采样、stop、JSON response format、函数 tools 与 tool choice 字段；模型不支持的能力由上游错误规范化返回。
- 输入 message 只发送角色实际需要的字段，移除响应只读字段、额外 `null` 字段和未知扩展。
- assistant tool call 保留 `id`、`type=function`、`function.name`、`function.arguments`；tool result 保留 `tool_call_id` 和字符串 content。
- 输出中的完整上游 `model` 改回请求短名；不透传上游鉴权、Cloudflare内部错误 ID 或 hop-by-hop headers。

### 6.2 Legacy Completions

- 支持字符串 prompt 与字符串数组；token ID 数组因无兼容 tokenizer 返回 400 `unsupported_feature`。
- 每个 prompt 转换成单条 user message；非流式可并发调用 Chat 并保持 choice index。
- `choices[].message.content` 转为 `choices[].text`；usage 汇总；finish reason 保留 stop/length/content_filter。
- 多 prompt 流式容易产生次序歧义：每个 chunk 必须带稳定 index；不允许 tool 字段。

### 6.3 Responses

- 支持字符串 input、文本 input items、instructions、函数 tools、tool choice、parallel tool calls 与 stream。
- 基本文本且不含需转换字段时可原生调用 Cloudflare `/responses`，但仍解析流以改写 model 并净化错误。
- 函数工具路径转换到 Chat Completions，再合成 `function_call` / `function_call_output`、`call_id` 与 Responses 事件。
- 流式至少实现 `response.created`、`response.in_progress`、`response.output_item.added`、文本或函数参数 delta/done、`response.output_item.done`、`response.completed` 与 `error`。
- translated tool path 不支持依赖上游存储的 `previous_response_id`；客户端必须回传完整 input。遇到该组合返回 400，不伪造有状态语义。
- OpenAI 内建 tools（web search、file search、code interpreter、MCP 等）不是 Workers AI 函数工具，返回 400 `unsupported_feature`。

### 6.4 Anthropic Messages

- `system` 文本/文本 blocks 转 system message。
- user/assistant text blocks 转 Chat 文本；assistant `tool_use` 转 `tool_calls`；user `tool_result` 转 tool messages并按 ID 对应。
- `tools[].input_schema` 转 OpenAI function `parameters`；Anthropic auto/any/tool/none 映射到 OpenAI auto/required/forced/none。
- Chat text 输出转 `text` block；tool call 转 `tool_use` block，并把 JSON arguments 解析为 `input`。
- stop reason：tool calls -> `tool_use`，stop -> `end_turn`，length -> `max_tokens`，命中 stop -> `stop_sequence`。
- usage 映射 input/output tokens；model 始终是纯短名。
- 流式严格产生 `message_start` -> block start/delta/stop -> `message_delta` -> `message_stop`；工具参数用 `input_json_delta.partial_json`。
- 仅支持客户端函数工具。Anthropic server tools、thinking/signature、container 等不能保真映射，返回 400 而不是静默丢弃。

### 6.5 Gemini GenerateContent

- path model 经过 URL 解码后作为纯短名解析。
- `systemInstruction.parts[].text` 转 system；`contents[].role=user/model` 转 user/assistant；文本 parts 转文本。
- `tools[].functionDeclarations` 转 OpenAI functions；`functionCall` / `functionResponse` 转 assistant tool calls / tool result。
- `toolConfig.functionCallingConfig.mode` 映射 AUTO/ANY/NONE；allowedFunctionNames 只允许可表示的单一强制工具或受限集合，否则明确报错。
- `generationConfig.maxOutputTokens`、temperature、topP、stopSequences、presencePenalty、frequencyPenalty 映射到上游对应字段；无法表示的 topK、候选数或媒体配置不得无声忽略。
- 输出 Chat text/tool calls 转 `candidates[].content.parts[].text/functionCall`；usage 转 `usageMetadata`；modelVersion 不暴露完整上游 ID，使用纯短名。
- finish reason：stop/tool output -> STOP，length -> MAX_TOKENS，content filter -> SAFETY，其他 -> OTHER。
- `streamGenerateContent` 输出 SSE，每个 `data:` 是独立 GenerateContentResponse；工具参数分片先增量组装成合法 JSON 后再发 functionCall。
- 仅支持函数 declarations。Google Search、code execution、file search、URL context、MCP 等 provider tools 无法由 Workers AI 等价执行，返回 400。

## 7. 工具调用能力矩阵

| 路径 | 上游能力 | 网关决策 |
|---|---|---|
| Chat tools 声明/强制调用 | `gpt-oss-20b` live probe 成功返回标准 `tool_calls` | 使用原生 Chat，规范化请求 |
| Chat tool result 回传 | 标准 assistant tool_calls + tool result 经字段清理后 live probe 成功继续生成 | 支持完整闭环；不得把上游响应对象含 null/只读字段原样回放 |
| Chat 并行工具 | OpenAI 协议允许；具体 Workers AI 模型能力不统一 | 保留多个 calls 和 ID；最终 live matrix 在 Task 9 验证，不声称所有模型支持 |
| Responses 基本文本 | live probe 接受 `/responses` 请求；低 max token 时可只产生 reasoning 并以 incomplete 结束 | 原生路径可用，保留完整状态/事件语义 |
| Responses 函数工具 | 2026-08-09 对 `gpt-oss-20b/120b` 的最小请求分别出现 `invalid_prompt`/400，官方兼容页也未承诺工具字段 | 不原生透传；转换到已验证的 Chat tool 路径 |
| Anthropic client tools | 上游不是 Anthropic schema | 转 Chat tools，并重建 tool_use/tool_result blocks 与 SSE |
| Gemini functionDeclarations | 上游不是 Gemini schema | 转 Chat tools，并重建 functionCall/functionResponse 与 SSE |
| 各厂商 server/built-in tools | Workers AI 无等价能力或需要额外 provider 服务 | 400 `unsupported_feature` |

工具能力是模型相关属性，动态 `/v1/models` 不能暗示每个模型都有工具能力。README 最终必须建议工具场景选择模型目录中明确标记 Function calling 的模型，并以 `gpt-oss-20b` 作为示例而非硬编码默认。

## 8. 错误与流边界

- 请求 JSON、模型短名和协议字段先本地校验；客户端错误为 400/401/404/409/413/415/429，不伪装成 500。
- Cloudflare 鉴权/权限错误 -> 502（避免向调用方声称其外部 Key 无效）；上游 rate limit -> 429；上游超时 -> 504；其他上游故障 -> 502。
- 每个响应生成网关 request ID；Anthropic 使用 `request-id`，其他协议也提供 `x-request-id`。
- 错误体遵守调用协议：OpenAI `{error:{message,type,param,code}}`；Anthropic `{type:"error",error:{type,message},request_id}`；Gemini `{error:{code,message,status}}`。
- 对上游错误消息做白名单重建，不直接透传可能包含 Account ID、完整模型 ID、内部请求 UUID 或 Token 的字符串。
- SSE 使用增量 event parser，不能假设一个网络 chunk 等于一个事件；支持 CRLF/LF、多行 data、注释、`[DONE]`、尾部残片与客户端取消。
- 客户端取消时中止上游 fetch；流中错误用目标协议事件表示并关闭 writer，不挂起 Worker。

## 9. Task 1 验收结论

- Cloudflare 上游 URL、Account ID 位置、Bearer Token、模型格式、流式与 secret 配置均有当前官方来源。
- 实时 Model Search 路径及 `result[].name` 已由官方 API 文档和一次成功的只读 live 请求验证；运行时只返回纯短名。
- OpenAI Chat/Responses、Anthropic Messages、Gemini GenerateContent 的路由、鉴权、流式、工具与错误契约已冻结。
- 原生/转换边界由官方资料和 live tool probe 共同决定，没有把“模型支持函数调用”误当作所有协议原生支持。
- Workers Free 的 Neurons 日额度、Text Generation 默认速率、模型相关 token 换算和 429 行为已有最新官方来源与算例。
- Task 1 不写 Worker 业务代码；工程初始化留给 Task 2。
