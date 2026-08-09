# 任务清单

### Task 1: 核对官方文档并冻结兼容契约
- 状态：已完成
- 验收条件：记录 Cloudflare Workers AI OpenAI-compatible 端点、实时模型搜索、鉴权、模型格式、流式行为、Worker secrets、Workers Free 用量及速率配置的最新官方来源；形成公开路由、请求、响应、鉴权和错误契约；定义不带渠道前缀和厂商路径的纯短名动态目录与反向解析/冲突规则；建立各上游端点/模型的工具调用与原生协议支持矩阵，明确哪些字段可透传、哪些必须转换；消除实现所需的关键歧义。
- 影响范围：`goal-1/input.md`、`goal-1/research.md`、`goal-1/plan.md`、`goal-1/tasks.md`
- 实际修改：新增 `research.md` 冻结 8 个公开路由、三类下游鉴权、Cloudflare 上游 URL/模型搜索/secret 契约、请求响应与 SSE 转换、工具调用原生/适配边界、错误映射；将模型契约明确为实时拉取 `result[].name`、只输出最后一段纯短名、绝不添加 `[cf-worker-ai渠道] `、请求时反向解析且冲突返回 409；补充 Workers Free 10,000 Neurons/日、Text Generation 默认 300 RPM、按模型输入/输出 token 换算公式和算例；同步更新 `input.md` 与 `plan.md`。
- 垂直验证：2026-08-09 对研究文件引用的 19 个 Cloudflare/OpenAI/Anthropic/Gemini 官方 URL 执行 `curl.exe -L ... --write-out %{http_code}` -> 全部 HTTP 200；FastCtx 定向检查 -> 公开端点关键词 21 处、纯短名/反向解析/冲突关键词 16 处、Free 用量/速率/429 证据 7 处；Cloudflare live Model Search -> 成功读取 `result[].name`，确认 `result[].id` 不是推理 ID；`gpt-oss-20b` Chat 强制工具调用及 tool result 回传 live probe -> 标准 `tool_calls` 与继续生成均成功；Responses 基本文本 live probe -> 成功，Responses 函数工具 live probe -> `gpt-oss-20b/120b` 均未形成可靠原生闭环；`goal-1` 通用 32 位十六进制 Account ID/`cfut_` Token 模式扫描 -> 0 处。
- 失败与修复：直接回放 Cloudflare Chat 响应中的额外 `null`/只读字段会触发 5006，契约改为按角色规范化消息；Responses 原生函数工具最小请求出现 `invalid_prompt`/400，契约改为经已验证的 Chat tool path 转换；用户澄清渠道名不应拼进模型 ID，已同步修正为所有下游 JSON/SSE 只返回纯短名。
- 剩余风险：Cloudflare 模型目录、模型级工具能力、Neurons 费率和例外速率会继续变化；运行时目录不缓存，Task 9 将按模型做最终 live 工具矩阵，Task 10 只引用官方动态用量表。模型不支持的能力仍由上游决定并规范化为明确错误。
- 后续 task：Task 2
- 阶段检查（仅触发时填写）：用户新增纯短名与用量解释要求改变当前验收条件，并影响 Task 4/5/9/10 的共享契约；已定向复核这些 task，Task 4/5/9 均覆盖实时目录、纯短名、冲突和泄露检查，Task 10 补充 Neurons/token 说明；无需回滚。
- 100% 信心：是。Task 1 的全部验收条件均有官方文档、live probe 或定向静态检查证据；已知上游差异已写成实现边界，剩余动态风险已分配给 Task 9/10。

### Task 2: 初始化 Worker 工程和质量门
- 状态：已完成
- 验收条件：建立最小 TypeScript Cloudflare Worker、Wrangler 配置、测试框架、类型检查、lint/format/build 脚本；本地健康检查测试和 Wrangler dry-run 通过。
- 影响范围：`package.json`、`package-lock.json`、`wrangler.jsonc`、`src/index.ts`、`test/health.test.ts`、`test/tsconfig.json`、`tsconfig.json`、`vitest.config.ts`、`eslint.config.mjs`、`.gitignore`、`.editorconfig`、`worker-configuration.d.ts`
- 实际修改：建立 ES module Worker 骨架，暂只提供无 secret 依赖的 `GET /health` 和最小 404；按官方 Vitest 4 `cloudflareTest()` 插件与 `cloudflare:workers` integration test 建立健康检查；加入 Wrangler typegen、TypeScript strict 类型检查、ESLint flat config、Prettier、Vitest、Wrangler dry-run 和统一 `verify` 脚本；锁定 `@cloudflare/vitest-pool-workers`、Workers types、Wrangler、Vitest 4、TypeScript 5.9、ESLint 与 Prettier 的 lockfile；将 Wrangler 日志定向到被忽略的 `.wrangler/logs`。
- 垂直验证：`npm install` -> 173 packages audited、0 vulnerabilities；`npm run format:check` -> 全部文件格式通过；`npm run lint` -> 通过；`npm run typecheck`（含 `wrangler types --include-runtime false` 和 root/test 两套 `tsc`）-> 通过；`npm test` -> 1 个 Worker 测试文件、1 个测试通过；`npm run build` -> Wrangler 4.120.0 dry-run 通过，上传包 0.38 KiB gzip 0.26 KiB、无 bindings；`npm run verify` -> 上述全部检查再次通过。
- 失败与修复：首次安装最新版 TypeScript 7.0.2 与 `typescript-eslint` peer `<6.1.0` 冲突，改锁 TypeScript 5.9.3；`typescript@6.0.0` 在当前 registry 不存在，未使用 force/legacy-peer-deps；本机 workerd 尚支持到 `2026-08-08`，将兼容日期设为该最新可测试日期；默认 Wrangler 日志目录 EPERM，使用 `cross-env WRANGLER_LOG_PATH=.wrangler/logs` 定向到工作区忽略目录。
- 剩余风险：业务鉴权、CORS、上游调用、动态模型目录和协议路由尚未实现，留给 Task 3 及后续任务；兼容日期需在本机 Wrangler/workerd 更新后再评估是否提升到当前日期；尚未执行真实 Cloudflare 部署或 GitHub 推送。
- 后续 task：Task 3
- 阶段检查（仅触发时填写）：Task 2 修改了构建/部署链路和共享类型入口，定向复核 Task 3 的 secrets.required 入口、Task 4 的上游客户端类型依赖、Task 10 的部署命令与 GitHub 交付要求；当前骨架未提前实现这些行为，无需回滚。
- 100% 信心：是。Task 2 验收条件均由 `npm run verify` 的实际输出覆盖，已知环境差异和未实现边界已记录。

### Task 3: 实现配置校验、外部鉴权和路由边界
- 状态：已完成
- 验收条件：严格读取 `CF_ACCOUNT_ID`、`CF_API_TOKEN`、`GATEWAY_API_KEY`；支持 OpenAI/Anthropic/Gemini 标准鉴权载体；健康检查、CORS、方法限制、正文上限、404/405 和安全错误格式均有测试；任何响应不泄露 secret。
- 影响范围：配置、鉴权、中间件、路由、错误处理及其测试
- 实际修改：新增 `config.ts` 严格校验 32 位十六进制 Account ID 与三个必需 secret，新增常量工作量 Key 比较及 OpenAI Bearer、Anthropic `x-api-key`/Bearer、Gemini `x-goog-api-key`/Bearer/`?key=` 鉴权，多个凭据不一致或格式错误时统一拒绝；新增 1 MiB `Content-Length` 与流式正文双重限制；新增完整路由表、404/405/501 区分、协议化安全错误、请求 ID、`no-store` 与全响应 CORS；`/health`、全局 `OPTIONS` 免配置和鉴权；Wrangler 配置声明三个 `secrets.required` 并生成强类型 Env；新增安全和路由测试，后续协议 task 可在该边界内替换当前 501 占位响应。
- 垂直验证：`npm test -- health.test.ts security.test.ts router.test.ts` -> 3 个测试文件、32 项测试全部通过，覆盖全部 8 条规划路由、三协议所有标准鉴权载体、冲突/错误凭据、免密健康检查与预检、404/405、配置错误、1 MiB 实际正文上限、CORS 和 secret 不回显；`npm run lint` -> 通过；`npm run typecheck` -> Wrangler 正确生成三个必需 secret 的 `Env` 字段且两套 TypeScript 检查通过；`npm run verify` -> format、lint、typecheck、32 项测试、Wrangler dry-run 全部通过，产物 13.42 KiB/gzip 3.68 KiB；FastCtx 对仓库扫描用户曾暴露的 Account ID 与 `cfut_` Token 模式 -> 0 处；FastCtx 共享消费者检查 -> 新公共设施当前仅由入口与对应测试消费，未发现遗漏消费者。
- 失败与修复：首次类型检查发现 Vitest `it.each` 对异构 Header 对象推断出含 `undefined` 的联合类型，改为显式 `HeadersInit[]` 与 tuple 测试表后重新执行 typecheck 和完整 verify 均通过；`secrets.required` 在未创建本地 secret 文件时由 Wrangler 输出预期警告，但不阻断测试或 dry-run，仓库未写入任何真实 secret。
- 剩余风险：业务端点在 Task 4-8 接入真实上游前会在成功鉴权和正文校验后返回安全 501；当前 CORS 按公开 API 网关需求允许任意 Origin，但仍强制 API Key；后续 handler 必须复用已读取正文或调整入口以避免二次消费，并继续通过统一响应工具保证错误不泄密。
- 后续 task：Task 4
- 阶段检查（仅触发时填写）：本 task 新增 `secrets.required`、共享路由和错误/正文接口，已定向检查当前入口及全部测试消费者，并通过完整 typecheck/test/build；后续 Task 4-8 的协议 handler 尚不存在，无需回滚，接入时必须沿用 `RouteDefinition`、`GatewayConfig`、限流正文和安全响应契约。
- 100% 信心：是。Task 3 的每项验收条件均有定向测试、类型生成、完整质量门或 secret 扫描证据；唯一未实现部分是明确属于后续 task 的真实业务转发，并以受鉴权保护的 501 安全占位隔离。

### Task 4: 实现 Cloudflare 上游客户端和流式基础设施
- 状态：待处理
- 验收条件：构造经文档确认的 Workers AI 请求；实时读取 Text Generation 模型目录并建立短名到完整 ID 的请求级解析表，检测重复短名；可原生支持的请求/响应保持字段透传，不支持的协议走显式适配器；安全转发、超时/中断、模型解析、JSON/SSE 增量解析、usage/finish reason/tool call/error 规范化均有单元测试；不缓存或输出上游凭据。
- 影响范围：上游客户端、公共类型、模型与流式工具、测试
- 实际修改：
- 垂直验证：
- 失败与修复：
- 剩余风险：
- 后续 task：Task 5
- 阶段检查（仅触发时填写）：公共接口新增，完成后检查各协议适配器契约。

### Task 5: 实现 OpenAI Completions 与 Chat Completions
- 状态：待处理
- 验收条件：`/v1/completions`、`/v1/chat/completions` 的非流式/流式响应兼容常用 OpenAI SDK；`/v1/models` 每次从 Cloudflare 拉取当前 Text Generation 模型，只返回不带渠道前缀和厂商路径的纯短名且不泄露完整上游 ID；文本、多轮消息、工具调用、usage、finish reason、动态短名解析/冲突和错误路径具备测试。
- 影响范围：OpenAI 路由、转换器、响应流和集成测试
- 实际修改：
- 垂直验证：
- 失败与修复：
- 剩余风险：
- 后续 task：Task 6
- 阶段检查（仅触发时填写）：

### Task 6: 实现 OpenAI Responses API
- 状态：待处理
- 验收条件：`/v1/responses` 支持常见 `input` 形式、instructions、工具调用、非流式输出对象和 Responses SSE 事件；ID、状态、usage、错误语义与取消行为有测试。
- 影响范围：Responses 路由、双向转换器、事件流和集成测试
- 实际修改：
- 垂直验证：
- 失败与修复：
- 剩余风险：
- 后续 task：Task 7
- 阶段检查（仅触发时填写）：

### Task 7: 实现 Anthropic Messages API
- 状态：待处理
- 验收条件：`/v1/messages` 支持 system/messages/content blocks、tool use/result、stop reasons、usage，以及完整 Anthropic SSE 事件顺序；常用 Anthropic SDK 鉴权和版本头可用；异常路径有测试。
- 影响范围：Anthropic 路由、双向转换器、事件流和集成测试
- 实际修改：
- 垂直验证：
- 失败与修复：
- 剩余风险：
- 后续 task：Task 8
- 阶段检查（仅触发时填写）：

### Task 8: 实现 Gemini GenerateContent API
- 状态：待处理
- 验收条件：Gemini `generateContent` 与 `streamGenerateContent` 支持 contents/systemInstruction、parts、function declarations/calls/responses、generationConfig、safety/finish reason/usage 映射；Header/Bearer/query Key 均有测试；JSON 与 SDK 常见流式模式可用。
- 影响范围：Gemini 路由、双向转换器、流式输出和集成测试
- 实际修改：
- 垂直验证：
- 失败与修复：
- 剩余风险：
- 后续 task：Task 9
- 阶段检查（仅触发时填写）：

### Task 9: 完成跨协议回归、安全和部署验证
- 状态：待处理
- 验收条件：跨协议集成矩阵覆盖全部公开端点；每种协议完成工具声明、工具调用、参数流式拼装、tool result 回传和继续生成的闭环测试；原生透传路径与转换路径分别验证；动态模型目录覆盖实时拉取、短名输出、完整 ID 不泄露、反向解析、重复冲突与上游失败；SSE 任意分片、客户端取消、上游超时/4xx/5xx、畸形 JSON、超限正文、错误 Key、secret 泄露扫描和 CORS 均通过；类型检查、lint、测试、构建和 Wrangler dry-run 全部通过；具备 Cloudflare 凭据时执行最小 live smoke test，否则记录为部署后验证项。
- 影响范围：测试夹具、集成/安全测试、必要的缺陷修复、验证记录
- 实际修改：
- 垂直验证：
- 失败与修复：
- 剩余风险：
- 后续 task：Task 10
- 阶段检查（仅触发时填写）：部署链路和共享行为变更，执行定向跨协议检查。

### Task 10: 编写部署与使用文档
- 状态：待处理
- 验收条件：README 说明 Cloudflare 权限、`wrangler secret put` 配置、部署、全部端点的 curl 与主流 SDK 示例、模型命名、流式差异、Workers Free Neurons 日额度与按模型 token 换算、限制、故障排查和密钥轮换；示例经自动检查且不含真实 secret；最终交付提交可安全推送到用户指定的 GitHub 仓库。
- 影响范围：`README.md`、`.dev.vars.example`、部署与调用示例、文档验证测试
- 实际修改：
- 垂直验证：
- 失败与修复：
- 剩余风险：
- 后续 task：最终 review
- 阶段检查（仅触发时填写）：

### 最终 Review: 需求到交付的完整审计
- 状态：待处理
- 验收条件：按原始目标逐项检查代码、安全、配置、协议保真、错误处理、测试、构建、部署文档和回滚；确认远端为 `https://github.com/Xeltra233/cf-worker-ai`、推送分支和提交范围正确且无真实 secret；所有已知高风险问题完成修缮；形成最终证据矩阵后才允许标记 goal 完成。
- 影响范围：全项目及 `goal-1/tasks.md`
- 实际修改：
- 垂直验证：
- 失败与修复：
- 剩余风险：
- 后续 task：无
- 阶段检查（仅触发时填写）：全项目唯一必做总检查。
