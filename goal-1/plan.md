# Cloudflare Workers AI 多协议兼容网关

## 需求分析

目标是用 Go 实现一个可同时运行在普通服务器和 Cloudflare Workers 上的公开网关：调用方只使用一把外部 API Key，即可通过 OpenAI、Anthropic、Gemini 常用 SDK 的原生路径和请求格式访问 Cloudflare Workers AI。两种运行方式共享标准库 `net/http` 网关核心；服务器直接运行原生 Go 二进制，Cloudflare Workers 版本把同一核心编译为 WebAssembly，并由手写的最小 JavaScript 桥加载。业务逻辑、协议转换、鉴权和测试均使用 Go，不依赖第三方 Worker 运行时库。程序从环境变量或 Worker secrets 读取 Cloudflare Account ID、Cloudflare API Token 和对外 API Key，不把上游凭据返回给客户端或写入仓库。

由于原始输入中的 `complete responese` 存在拼写歧义，按兼容面最完整且不缩减需求的方式处理：同时支持 OpenAI legacy Completions、Chat Completions 和 Responses API。

## 范围

- OpenAI：`POST /v1/completions`、`POST /v1/chat/completions`、`POST /v1/responses`，并提供实时 `GET /v1/models`。
- Anthropic：`POST /v1/messages`，兼容 `x-api-key`、`anthropic-version` 和 Anthropic SSE 事件。
- Gemini：`POST /v1beta/models/{model}:generateContent`、`POST /v1beta/models/{model}:streamGenerateContent`，兼容 `x-goog-api-key`、Bearer 和 `?key=`。
- 上游：Cloudflare Workers AI 的 OpenAI-compatible API；模型目录实时调用 Cloudflare `ai/models/search`，只取当前 Text Generation 模型。
- 模型别名：下游只暴露纯短名字，取上游 ID 最后一个 `/` 后的部分（例如 `gpt-oss-120b`），不添加渠道前缀，也不返回 `@cf/厂商/...`；推理时动态解析回完整上游 ID。
- 安全：所有推理端点校验对外 Key；服务器从进程环境变量读取上游 Token，Workers 从 secret 读取；错误响应不泄露凭据；限制方法、路径、正文大小和 CORS 行为。
- 流式：把上游 SSE 正确转换成 OpenAI、Anthropic、Gemini 各自预期的事件/数据格式，并处理客户端中断。
- 工具调用：核对上游原生能力；协议与上游一致时优先原生透传，协议不一致时仅做必要转换，并验证工具定义、tool choice、并行调用、参数流式增量及 tool result 回传闭环。
- 工程交付：普通 Go 服务器二进制入口、Go/Wasm Worker、Wrangler 配置、Go 自动化测试、README、环境变量示例和两种部署/调用说明；JavaScript 仅限官方 Go Wasm 运行时与手写的最小请求桥，不承载业务逻辑。
- 用量说明：记录 Workers Free 的 Neurons 日额度、Text Generation 默认请求速率与按模型换算 token 的方法；网关不把 Neurons 误写成固定 token 总量，也不自行施加与 Cloudflare 可能不一致的静态模型配额。
- 交付：全部 task 完成并通过最终审计后，将仅包含本项目安全内容的提交推送到用户指定的 GitHub 仓库 `https://github.com/Xeltra233/cf-worker-ai`；推送前核对远端、分支、提交范围和 secret 扫描，不强制覆盖远端历史。
- 并发：网关不得用全局锁串行化请求，不在请求之间共享可变的模型目录或流状态；服务器由 Go HTTP 运行时并发处理请求，Cloudflare Workers 由 isolate 横向扩展，并明确区分网关自身并发能力与 Workers AI 每账号/每模型 RPM 上限。
- 生产部署跟进：普通服务器提供根目录 `Dockerfile` 和最小构建上下文，避免托管环境误判根目录 Node 工程与嵌套 Go module；部署说明保持平台无关。上游 403 必须保留为各目标协议的 JSON 403，而不是统一改写为 502 后被外层代理替换成 HTML。不得据此加入任何模型分类、静态过滤或资格名单。
- Free Plan 调查跟进：以 Cloudflare 当前模型元数据、模型页、定价/限制、变更记录和可验证的请求记录为依据，区分“模型出现在目录”“Free Workers AI 日额度可用”“模型要求 Workers Paid”“请求经 AI Gateway credits”等不同概念；调查同日下午成功与当前 403 是否源于规则/执行时点变化、不同请求路径、账号或 credits，而不把静态模型名单写进网关。

## 不在范围内

- 不托管用户自己的 OpenAI、Anthropic 或 Google API Key；推理统一由 Cloudflare Workers AI 执行。
- 不实现计费、租户管理、持久化用量统计、Web 管理后台或生产域名配置。
- 不把真实 Account ID、API Token 或外部 Key 写进代码、测试、Wrangler 明文变量或示例文件。
- 不承诺 Cloudflare Workers AI 本身不支持的模型能力；协议字段会尽量兼容，无法映射的能力返回明确错误。

## 默认假设

- `CF_ACCOUNT_ID` 是 Cloudflare Account ID。
- `CF_API_TOKEN` 是具有 Workers AI 调用权限的 Cloudflare API Token，作为 Wrangler secret 配置。
- `GATEWAY_API_KEY` 是调用者访问本 Worker 的外部 Key，作为 Wrangler secret 配置。
- Worker 运行时使用当前稳定兼容日期；服务器监听地址默认 `:8080` 并允许用环境变量覆盖；确切字段和端点必须在 Task 1 通过 Cloudflare 最新官方文档确认。
- API Key 比较采用常量时间思路，且兼容不同厂商 SDK 的标准鉴权头；健康检查不暴露配置值。
- 默认模型只作为可选环境变量提供，不擅自绑定到某个可能变化的具体型号；客户端显式短名优先。
- 模型目录不使用仓库内静态白名单作为事实来源；当前 `model_ids.txt` 与 `model_redirects.txt` 仅是前期人工核对产物，不参与网关运行时。
- 不引用 `github.com/syumai/workers` 或其他 Worker 运行时库；普通服务器直接使用 `net/http.Server`，Workers 入口使用标准 Go `syscall/js`、与当前 Go 编译器匹配的官方 `wasm_exec.js` 和手写最小 JavaScript 请求桥。若标准 Go Wasm 压缩产物超过 Workers Free 上传限制，再评估 TinyGo，但保持同一 Go API 与测试契约。

## 执行方案

1. 检索并冻结 Cloudflare 官方文档事实与各协议兼容契约。
2. 建立基础工程和安全边界后，根据用户追加要求迁移为共享 Go 核心、原生服务器入口和 Go/Wasm Worker 入口，并用 Go 测试重新证明健康检查、鉴权、CORS、路由和正文限制。
3. 建立 Go 版 Cloudflare Workers AI 上游客户端、模型解析、SSE/JSON 公共设施。
4. 逐协议实现 OpenAI Chat/Completions、Responses、Anthropic Messages、Gemini Content API。
5. 增加跨协议集成测试、安全负向测试和流式分片测试。
6. 编写部署/配置/调用文档并进行最终完整审计。
7. 对真实服务器部署执行 `/health`、模型目录与最小推理 live probe；发现代理层错误时，用 Cloudflare 官方端点直连区分网关、回源和上游状态，并只修复通用传输/协议问题。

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
- 标准 Go Wasm 可能因运行时体积超过 Workers Free 上传限制：构建时使用 `-trimpath` 和去符号参数并检查 Wrangler 实际 gzip 大小；若仍超限，改用 TinyGo，而不是降低网关功能。
- 手写 Go/Wasm 桥必须正确处理 Request、Headers、正文、状态码和多值响应头，并且只向 Go 传递三个明确的 secret，禁止枚举或回显完整 Worker `env`；核心网关保持标准库接口和依赖注入，使绝大多数逻辑可由本机 `go test` 验证，并用本地 Wrangler 验证最终运行时资产。
- Go 标准 `net/http.Handler` 必须保持无请求级全局可变状态；共享对象只允许不可变配置或并发安全的客户端。高并发的实际吞吐还受单 isolate CPU、Wasm 内存、上游模型 300 RPM 默认限制及个别模型 20 RPM 限制约束，不能把本地并发测试误写成无限吞吐承诺。
- 外层代理可能替换源站 502/504 的响应体，使下游看到 HTML 而不是网关 JSON：对可明确分类的上游 4xx 保留对应 4xx 和安全协议错误体；不回显 Cloudflare 原始错误正文，也不把具体模型名称写入静态策略。

## 验证方案

- 文档契约：每个 Cloudflare 端点、鉴权方式、模型格式都有官方来源与访问日期。
- 静态检查：`gofmt`、`go vet`、`go test`、原生服务器构建、Go Wasm 构建与 Wrangler dry-run 通过。
- 单元测试：用 Go 覆盖鉴权、路由、请求/响应转换、错误映射、SSE 分片解析和中断。
- 集成测试：mock Cloudflare 上游，覆盖每个公开路径的非流式、流式、鉴权失败、上游错误和畸形输入。
- 并发验证：对健康检查、鉴权失败、模型解析和 mock 推理执行并发请求及取消测试，使用 Go race detector 检查本机可执行代码；分别对原生服务器和本地 Wrangler Worker 执行并发 smoke test，并记录 Cloudflare isolate 的运行模型和上游 RPM 约束。
- 模型目录测试：断言每次 `/v1/models` 都请求 Cloudflare 当前 Text Generation 目录、响应只含不带渠道前缀和厂商路径的纯短名，并覆盖目录失败、空目录、重复短名和请求时反向解析。
- 工具调用验证：每种公开协议至少覆盖工具声明、模型发起调用、参数拼装、客户端返回结果、模型继续回答的双请求闭环；原生透传与转换路径分别断言线上请求形态。
- 部署配置检查：原生服务器可执行文件构建通过，`wrangler deploy --dry-run` 或当前 Wrangler 等价命令通过，两种产物中均不含真实密钥。
- 最终验收：按原始需求逐项建立证据矩阵，确认文档示例可执行且全量测试通过。
- 生产错误验收：使用真实域名验证 `/health`、`/v1/models` 和推理错误均到达 Go 网关；上游 403 在 OpenAI、Anthropic、Gemini 映射中分别保持 JSON 403/permission error/PERMISSION_DENIED，并确认目录仍为实时纯短名、无模型过滤。

## 回滚方案

- 每个 Task 独立提交，可使用普通 `git revert <commit>` 按任务回滚。
- 配置与代码分离，回滚 Worker 版本不会修改 Cloudflare secrets。
- 部署后如出现协议回归，可通过 Cloudflare Workers 版本回滚恢复上一部署；仓库内保留对应提交和验证证据。
- GitHub 交付回滚：只使用普通新提交或 `git revert`，不执行强制推送；若远端分支历史与本地不一致，先停止并记录阻塞，不覆盖远端提交。
