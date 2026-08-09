# Cloudflare Workers AI 多协议兼容网关

## 需求分析

目标是在 Cloudflare Worker 上实现一个公开网关：调用方只使用一把外部 API Key，即可通过 OpenAI、Anthropic、Gemini 常用 SDK 的原生路径和请求格式访问 Cloudflare Workers AI。Worker 从环境变量读取 Cloudflare Account ID、Cloudflare API Token 和对外 API Key，不把上游凭据返回给客户端或写入仓库。

由于原始输入中的 `complete responese` 存在拼写歧义，按兼容面最完整且不缩减需求的方式处理：同时支持 OpenAI legacy Completions、Chat Completions 和 Responses API。

## 范围

- OpenAI：`POST /v1/completions`、`POST /v1/chat/completions`、`POST /v1/responses`，并提供实时 `GET /v1/models`。
- Anthropic：`POST /v1/messages`，兼容 `x-api-key`、`anthropic-version` 和 Anthropic SSE 事件。
- Gemini：`POST /v1beta/models/{model}:generateContent`、`POST /v1beta/models/{model}:streamGenerateContent`，兼容 `x-goog-api-key`、Bearer 和 `?key=`。
- 上游：Cloudflare Workers AI 的 OpenAI-compatible API；模型目录实时调用 Cloudflare `ai/models/search`，只取当前 Text Generation 模型。
- 模型别名：下游只暴露纯短名字，取上游 ID 最后一个 `/` 后的部分（例如 `gpt-oss-120b`），不添加渠道前缀，也不返回 `@cf/厂商/...`；推理时动态解析回完整上游 ID。
- 安全：所有推理端点校验对外 Key；上游 Token 只从 Worker secret 获取；错误响应不泄露凭据；限制方法、路径、正文大小和 CORS 行为。
- 流式：把上游 SSE 正确转换成 OpenAI、Anthropic、Gemini 各自预期的事件/数据格式，并处理客户端中断。
- 工具调用：核对上游原生能力；协议与上游一致时优先原生透传，协议不一致时仅做必要转换，并验证工具定义、tool choice、并行调用、参数流式增量及 tool result 回传闭环。
- 工程交付：TypeScript Worker、Wrangler 配置、自动化测试、README、环境变量示例和部署/调用说明。
- 用量说明：记录 Workers Free 的 Neurons 日额度、Text Generation 默认请求速率与按模型换算 token 的方法；网关不把 Neurons 误写成固定 token 总量，也不自行施加与 Cloudflare 可能不一致的静态模型配额。
- 交付：全部 task 完成并通过最终审计后，将仅包含本项目安全内容的提交推送到用户指定的 GitHub 仓库 `https://github.com/Xeltra233/cf-worker-ai`；推送前核对远端、分支、提交范围和 secret 扫描，不强制覆盖远端历史。

## 不在范围内

- 不托管用户自己的 OpenAI、Anthropic 或 Google API Key；推理统一由 Cloudflare Workers AI 执行。
- 不实现计费、租户管理、持久化用量统计、Web 管理后台或生产域名配置。
- 不把真实 Account ID、API Token 或外部 Key 写进代码、测试、Wrangler 明文变量或示例文件。
- 不承诺 Cloudflare Workers AI 本身不支持的模型能力；协议字段会尽量兼容，无法映射的能力返回明确错误。

## 默认假设

- `CF_ACCOUNT_ID` 是 Cloudflare Account ID。
- `CF_API_TOKEN` 是具有 Workers AI 调用权限的 Cloudflare API Token，作为 Wrangler secret 配置。
- `GATEWAY_API_KEY` 是调用者访问本 Worker 的外部 Key，作为 Wrangler secret 配置。
- Worker 运行时使用当前稳定兼容日期；确切字段和端点必须在 Task 1 通过 Cloudflare 最新官方文档确认。
- API Key 比较采用常量时间思路，且兼容不同厂商 SDK 的标准鉴权头；健康检查不暴露配置值。
- 默认模型只作为可选环境变量提供，不擅自绑定到某个可能变化的具体型号；客户端显式短名优先。
- 模型目录不使用仓库内静态白名单作为事实来源；当前 `model_ids.txt` 与 `model_redirects.txt` 仅是前期人工核对产物，不参与网关运行时。

## 执行方案

1. 检索并冻结 Cloudflare 官方文档事实与各协议兼容契约。
2. 初始化 TypeScript/Wrangler 工程、静态质量门和测试框架。
3. 建立环境变量校验、外部 Key 鉴权、CORS、路由和统一错误边界。
4. 建立 Cloudflare Workers AI 上游客户端、模型解析、SSE/JSON 公共设施。
5. 逐协议实现 OpenAI Chat/Completions、Responses、Anthropic Messages、Gemini Content API。
6. 增加跨协议集成测试、安全负向测试和流式分片测试。
7. 编写部署/配置/调用文档并进行最终完整审计。

## 风险

- Cloudflare API 路径、鉴权或流式格式可能变化：以执行时官方文档为准，并把来源 URL、检索日期和关键事实记录到仓库。
- 不同协议的工具调用、图片输入、usage 和 finish reason 语义不完全等价：建立显式转换层，测试已支持字段，对无法保真转换的输入返回 4xx 而不是静默丢弃。
- Cloudflare 可能只对部分模型/接口原生支持工具调用：建立按模型与端点区分的能力矩阵；不得用 mock 测试替代上游能力结论，具备凭据时增加最小 live smoke test，缺少凭据时明确记录未验证项。
- 不同厂商未来可能出现相同短名字：动态目录构建时检测冲突；冲突别名不得静默选择任一上游，模型列表中省略冲突项并在请求该别名时返回明确的 409 冲突错误。
- SSE 数据可能跨网络分片：使用增量解析器，不按单次 `read()` 假设完整事件。
- Gemini 的流式响应既可能由 SDK 期待 JSON 数组，也可能使用 SSE `alt=sse`：根据官方 SDK 请求形态确定并测试两种常见模式。
- 上游错误体可能含敏感调试信息：对响应头和错误字段做白名单透传/规范化。
- 外部 Key 出现在 Gemini 查询参数时可能被日志记录：支持该兼容方式，但文档优先推荐 Header，并避免应用日志记录完整 URL。
- Workers AI 用量按模型的输入/输出 Neurons 费率计算，无法给出跨模型统一的每日 token 数；上游额度或速率耗尽时按目标协议规范化为 429，不在网关内维护可能过期的静态额度表。

## 验证方案

- 文档契约：每个 Cloudflare 端点、鉴权方式、模型格式都有官方来源与访问日期。
- 静态检查：TypeScript 类型检查、lint、格式检查、构建通过。
- 单元测试：鉴权、路由、请求/响应转换、错误映射、SSE 分片解析和中断。
- 集成测试：mock Cloudflare 上游，覆盖每个公开路径的非流式、流式、鉴权失败、上游错误和畸形输入。
- 模型目录测试：断言每次 `/v1/models` 都请求 Cloudflare 当前 Text Generation 目录、响应只含不带渠道前缀和厂商路径的纯短名，并覆盖目录失败、空目录、重复短名和请求时反向解析。
- 工具调用验证：每种公开协议至少覆盖工具声明、模型发起调用、参数拼装、客户端返回结果、模型继续回答的双请求闭环；原生透传与转换路径分别断言线上请求形态。
- 部署配置检查：`wrangler deploy --dry-run` 或当前 Wrangler 等价命令通过，产物中不含占位密钥。
- 最终验收：按原始需求逐项建立证据矩阵，确认文档示例可执行且全量测试通过。

## 回滚方案

- 每个 Task 独立提交，可使用普通 `git revert <commit>` 按任务回滚。
- 配置与代码分离，回滚 Worker 版本不会修改 Cloudflare secrets。
- 部署后如出现协议回归，可通过 Cloudflare Workers 版本回滚恢复上一部署；仓库内保留对应提交和验证证据。
- GitHub 交付回滚：只使用普通新提交或 `git revert`，不执行强制推送；若远端分支历史与本地不一致，先停止并记录阻塞，不覆盖远端提交。
