# 任务清单

### Task 1: 核对官方文档并冻结兼容契约
- 状态：已完成
- 验收条件：记录 Cloudflare Workers AI OpenAI-compatible 端点、实时模型搜索、鉴权、模型格式、流式行为、Worker secrets、Workers Free 用量及速率配置的最新官方来源；形成公开路由、请求、响应、鉴权和错误契约；定义不带渠道前缀和厂商路径的纯短名动态目录与反向解析/冲突规则；建立各上游端点/模型的工具调用与原生协议支持矩阵，明确哪些字段可透传、哪些必须转换；消除实现所需的关键歧义。
- 影响范围：`goal-1/input.md`、`goal-1/research.md`、`goal-1/plan.md`、`goal-1/tasks.md`
- 实际修改：新增 `research.md` 冻结 8 个公开路由、三类下游鉴权、Cloudflare 上游 URL/模型搜索/secret 契约、请求响应与 SSE 转换、工具调用原生/适配边界、错误映射；将模型契约明确为实时拉取 `result[].name`、只输出最后一段纯短名、绝不添加 `[cf-worker-ai渠道] `、请求时反向解析且冲突返回 409；补充 Workers Free 10,000 Neurons/日、Text Generation 默认 300 RPM、按模型输入/输出 token 换算公式和算例；同步更新 `input.md` 与 `plan.md`。
- 垂直验证：2026-08-09 对研究文件引用的 19 个 Cloudflare/OpenAI/Anthropic/Gemini 官方 URL 执行 `curl.exe -L ... --write-out %{http_code}` -> 全部 HTTP 200；FastCtx 定向检查 -> 公开端点关键词 21 处、纯短名/反向解析/冲突关键词 16 处、Free 用量/速率/429 证据 7 处；Cloudflare live Model Search -> 成功读取 `result[].name`，确认 `result[].id` 不是推理 ID；`gpt-oss-20b` Chat 强制工具调用及 tool result 回传 live probe -> 标准 `tool_calls` 与继续生成均成功；Responses 基本文本 live probe -> 成功，Responses 函数工具 live probe -> `gpt-oss-20b/120b` 均未形成可靠原生闭环；`goal-1` 通用 32 位十六进制 Account ID/`cfut_` Token 模式扫描 -> 0 处。
- 失败与修复：直接回放 Cloudflare Chat 响应中的额外 `null`/只读字段会触发 5006，契约改为按角色规范化消息；Responses 原生函数工具最小请求出现 `invalid_prompt`/400，契约改为经已验证的 Chat tool path 转换；用户澄清渠道名不应拼进模型 ID，已同步修正为所有下游 JSON/SSE 只返回纯短名。
- 剩余风险：Cloudflare 模型目录、模型级工具能力、Neurons 费率和例外速率会继续变化；运行时目录不缓存，Task 10 将按模型做最终 live 工具矩阵，Task 11 只引用官方动态用量表。模型不支持的能力仍由上游决定并规范化为明确错误。
- 后续 task：Task 2
- 阶段检查（仅触发时填写）：用户新增纯短名与用量解释要求改变当前验收条件，并影响 Task 5/6/10/11 的共享契约；已定向复核这些 task，Task 5/6/10 均覆盖实时目录、纯短名、冲突和泄露检查，Task 11 补充 Neurons/token 说明；无需回滚。
- 100% 信心：是。Task 1 的全部验收条件均有官方文档、live probe 或定向静态检查证据；已知上游差异已写成实现边界，剩余动态风险已分配给 Task 10/11。

### Task 2: 初始化 Worker 工程和质量门
- 状态：已完成
- 验收条件：建立最小 TypeScript Cloudflare Worker、Wrangler 配置、测试框架、类型检查、lint/format/build 脚本；本地健康检查测试和 Wrangler dry-run 通过。
- 影响范围：`package.json`、`package-lock.json`、`wrangler.jsonc`、`src/index.ts`、`test/health.test.ts`、`test/tsconfig.json`、`tsconfig.json`、`vitest.config.ts`、`eslint.config.mjs`、`.gitignore`、`.editorconfig`、`worker-configuration.d.ts`
- 实际修改：建立 ES module Worker 骨架，暂只提供无 secret 依赖的 `GET /health` 和最小 404；按官方 Vitest 4 `cloudflareTest()` 插件与 `cloudflare:workers` integration test 建立健康检查；加入 Wrangler typegen、TypeScript strict 类型检查、ESLint flat config、Prettier、Vitest、Wrangler dry-run 和统一 `verify` 脚本；锁定 `@cloudflare/vitest-pool-workers`、Workers types、Wrangler、Vitest 4、TypeScript 5.9、ESLint 与 Prettier 的 lockfile；将 Wrangler 日志定向到被忽略的 `.wrangler/logs`。
- 垂直验证：`npm install` -> 173 packages audited、0 vulnerabilities；`npm run format:check` -> 全部文件格式通过；`npm run lint` -> 通过；`npm run typecheck`（含 `wrangler types --include-runtime false` 和 root/test 两套 `tsc`）-> 通过；`npm test` -> 1 个 Worker 测试文件、1 个测试通过；`npm run build` -> Wrangler 4.120.0 dry-run 通过，上传包 0.38 KiB gzip 0.26 KiB、无 bindings；`npm run verify` -> 上述全部检查再次通过。
- 失败与修复：首次安装最新版 TypeScript 7.0.2 与 `typescript-eslint` peer `<6.1.0` 冲突，改锁 TypeScript 5.9.3；`typescript@6.0.0` 在当前 registry 不存在，未使用 force/legacy-peer-deps；本机 workerd 尚支持到 `2026-08-08`，将兼容日期设为该最新可测试日期；默认 Wrangler 日志目录 EPERM，使用 `cross-env WRANGLER_LOG_PATH=.wrangler/logs` 定向到工作区忽略目录。
- 剩余风险：用户后来明确要求实现语言为 Go，当前 TypeScript 骨架将由 Task 4 的 Go/Wasm 迁移提交完整替换；兼容日期需在本机 Wrangler/workerd 更新后再评估是否提升到当前日期；尚未执行真实 Cloudflare 部署或 GitHub 推送。
- 后续 task：Task 3
- 阶段检查（仅触发时填写）：Task 2 修改了构建/部署链路和共享类型入口，定向复核 Task 3 的 secrets.required 入口、Task 4 的 Go 迁移、Task 5 的上游客户端依赖、Task 11 的部署命令与 GitHub 交付要求；语言要求改变后不回滚历史提交，由 Task 4 以可回滚的新提交替换运行时。
- 100% 信心：是。Task 2 验收条件均由 `npm run verify` 的实际输出覆盖，已知环境差异和未实现边界已记录。

### Task 3: 实现配置校验、外部鉴权和路由边界
- 状态：已完成
- 验收条件：严格读取 `CF_ACCOUNT_ID`、`CF_API_TOKEN`、`GATEWAY_API_KEY`；支持 OpenAI/Anthropic/Gemini 标准鉴权载体；健康检查、CORS、方法限制、正文上限、404/405 和安全错误格式均有测试；任何响应不泄露 secret。
- 影响范围：配置、鉴权、中间件、路由、错误处理及其测试
- 实际修改：新增 `config.ts` 严格校验 32 位十六进制 Account ID 与三个必需 secret，新增常量工作量 Key 比较及 OpenAI Bearer、Anthropic `x-api-key`/Bearer、Gemini `x-goog-api-key`/Bearer/`?key=` 鉴权，多个凭据不一致或格式错误时统一拒绝；新增 1 MiB `Content-Length` 与流式正文双重限制；新增完整路由表、404/405/501 区分、协议化安全错误、请求 ID、`no-store` 与全响应 CORS；`/health`、全局 `OPTIONS` 免配置和鉴权；Wrangler 配置声明三个 `secrets.required` 并生成强类型 Env；新增安全和路由测试，后续协议 task 可在该边界内替换当前 501 占位响应。
- 垂直验证：`npm test -- health.test.ts security.test.ts router.test.ts` -> 3 个测试文件、32 项测试全部通过，覆盖全部 8 条规划路由、三协议所有标准鉴权载体、冲突/错误凭据、免密健康检查与预检、404/405、配置错误、1 MiB 实际正文上限、CORS 和 secret 不回显；`npm run lint` -> 通过；`npm run typecheck` -> Wrangler 正确生成三个必需 secret 的 `Env` 字段且两套 TypeScript 检查通过；`npm run verify` -> format、lint、typecheck、32 项测试、Wrangler dry-run 全部通过，产物 13.42 KiB/gzip 3.68 KiB；FastCtx 对仓库扫描用户曾暴露的 Account ID 与 `cfut_` Token 模式 -> 0 处；FastCtx 共享消费者检查 -> 新公共设施当前仅由入口与对应测试消费，未发现遗漏消费者。
- 失败与修复：首次类型检查发现 Vitest `it.each` 对异构 Header 对象推断出含 `undefined` 的联合类型，改为显式 `HeadersInit[]` 与 tuple 测试表后重新执行 typecheck 和完整 verify 均通过；`secrets.required` 在未创建本地 secret 文件时由 Wrangler 输出预期警告，但不阻断测试或 dry-run，仓库未写入任何真实 secret。
- 剩余风险：本 task 的 TypeScript 实现因用户追加 Go 语言要求而成为迁移基线；Task 4 必须用 Go 逐项复刻并重新验证，业务端点在 Task 5-9 接入真实上游前仍返回安全 501；当前 CORS 按公开 API 网关需求允许任意 Origin，但仍强制 API Key。
- 后续 task：Task 4
- 阶段检查（仅触发时填写）：本 task 新增 `secrets.required`、共享路由和错误/正文接口，已定向检查当前入口及全部测试消费者，并通过完整 typecheck/test/build；用户随后要求 Go，Task 4 将以 Go 等价契约替换这些接口，后续 Task 5-9 只能消费 Go 实现。
- 100% 信心：是。Task 3 的每项验收条件均有定向测试、类型生成、完整质量门或 secret 扫描证据；唯一未实现部分是明确属于后续 task 的真实业务转发，并以受鉴权保护的 501 安全占位隔离。

### Task 4: 迁移为共享 Go 核心并支持服务器与 Workers
- 状态：已完成
- 验收条件：运行时和业务代码全部迁移为 Go，并同时提供普通服务器与 Cloudflare Workers 两种运行方式；两者共享标准库 `net/http` 网关核心，服务器直接编译为原生二进制，Workers 使用标准 Go WebAssembly、官方 `wasm_exec.js` 与手写最小 JavaScript 请求桥，且不依赖 `syumai/workers` 或其他第三方 Worker 运行时库；移除 TypeScript 业务源码、Vitest/ESLint/TypeScript 工具链；Go 实现逐项复刻 Task 3 的三个 secret 校验、OpenAI/Anthropic/Gemini 鉴权载体、免密 `/health`/`OPTIONS`、CORS、路由、404/405/501、安全错误和 1 MiB 正文限制；handler 不保存请求级共享可变状态，并通过并发请求测试及本机 race detector；`gofmt`、`go vet`、`go test`、原生服务器构建、Go Wasm 构建和 Wrangler dry-run 全部通过，两种运行模式均完成本地 smoke test，Worker 产物满足 Workers Free 上传大小；不提交真实 secret。
- 影响范围：Go module、原生服务器入口、Worker/Wasm 入口、手写 JavaScript 请求桥、HTTP 网关、安全中间件、测试、npm/Wrangler 构建配置，以及旧 TypeScript 工程文件
- 实际修改：删除 TypeScript 业务源码、Vitest/ESLint/TypeScript 配置和依赖，建立无第三方 Go module；用标准库实现配置校验、三协议鉴权、路由、CORS、安全错误、请求 ID 和 1 MiB 正文限制，并保留 192 路并发 handler 测试；新增原生 `net/http.Server` 入口，支持 `LISTEN_ADDR`、`PORT` 和默认 `:8080`；新增标准 Go `syscall/js` Worker 入口与手写 `worker.mjs`，只显式传递三个 secret，在请求上下文惰性启动 Go/Wasm，将 Fetch Request/Response 与 Go HTTP 接口双向转换，并在桥层最多读取 1 MiB + 1 字节；构建工具自动复制与当前编译器匹配的官方 `wasm_exec.js`，分别生成原生二进制和 Worker Wasm；移除 `github.com/syumai/workers`、`workers-assets-gen` 与 `go.sum`，Wrangler 构建改为纯手写 Worker 链路。
- 垂直验证：`npm run verify` -> Go 格式检查、Worker JavaScript 语法检查、全部 Go 测试、gateway race detector、`go vet`、原生服务器构建和 Wrangler dry-run 全部通过；dry-run 上传 5712.27 KiB、gzip 1621.78 KiB，低于 2026-08-09 Cloudflare Workers Free 官方 3 MB gzip 上限；原生服务器实跑 192 路混合并发 -> 200/204/401/501 均符合预期、192 个请求 ID 全部唯一、0 泄密；本地 Wrangler 实跑 64 路混合并发 -> 200/204/401/501 均符合预期、64 个请求 ID 全部唯一、0 泄密；Worker 正文边界实跑 -> 1,048,576 字节通过到 501 占位处理，1,048,577 字节返回 413；最终 Worker 日志定向扫描 -> 无 runtime/bridge/null-body 错误；`go mod verify; go list -m all` -> 仅项目自身 module、无第三方依赖；用户已暴露 Account ID 与 `cfut_` Token 精确扫描 -> 0 处；`git diff --check -- .` -> 无空白错误。
- 失败与修复：首次直接在模块全局作用域启动 Go runtime，被 workerd 以“global scope 禁止 timer/random”拒绝并使请求返回 500；改为在首个 `fetch` 请求上下文中惰性启动并保持 isolate 内复用后，健康检查和并发 smoke 全部通过。初版 204 响应携带零长度 `Uint8Array`，workerd 给出 null-body 警告；桥按 101/204/205/304 显式使用 `null` 后警告消失。初版 Worker 先用 `arrayBuffer()` 读取完整正文；安全复核后改为流式读取至 1 MiB + 1 字节即取消剩余正文，并用实际边界请求验证 501/413。默认系统 Go build cache 在沙箱外不可写；所有脚本统一使用仓库内 `.gocache` 后完整质量门通过。
- 剩余风险：当前 Task 4 的占位响应可安全缓冲；真正的上游 SSE 和下游流式输出仍需在 Task 5 建立可取消的流式桥后再由 Task 6-9 使用。标准 Go Wasm 在单 isolate 内依靠事件循环与 goroutine 交错处理等待型请求，不等于多线程 CPU 并行；生产吞吐仍受 isolate 资源、Workers AI 账号/模型 RPM 和模型延迟限制。
- 后续 task：Task 5
- 阶段检查（仅触发时填写）：实现语言、公共 HTTP 接口和构建/部署链路整体变更，且用户新增双运行模式要求；已定向复核 Task 3 的全部安全契约并由 Go 测试、两种实跑模式和 race detector 重新证明，Task 5 可直接复用同一 `net/http` 核心与按请求配置注入，Task 10/11 已要求双目标回归和双部署文档；无需回滚。
- 100% 信心：是。Task 4 的安全边界、无第三方运行时依赖、双目标构建、Workers Free 产物大小、两种本地运行方式、正文上限和并发安全均有实际命令或实跑证据；尚未实现的上游与流式行为明确属于 Task 5 及后续任务。

### Task 5: 实现 Go 版 Cloudflare 上游客户端和流式基础设施
- 状态：已完成
- 验收条件：用 Go 构造经文档确认的 Workers AI 请求，并确保同一上游客户端接口可由原生服务器和 Go/Wasm Worker 调用；实时读取 Text Generation 模型目录并建立短名到完整 ID 的请求级解析表，检测重复短名；可原生支持的请求/响应保持字段透传，不支持的协议走显式适配器；安全转发、超时/中断、模型解析、JSON/SSE 增量解析、usage/finish reason/tool call/error 规范化均有 Go 单元测试；将 Task 4 的 Worker 缓冲响应桥扩展为支持背压、客户端取消和逐块输出的 `ReadableStream`，不得把 SSE 整段缓冲后再返回；上游客户端允许独立请求并发执行，不以全局模型缓存或互斥锁串行化；不缓存或输出上游凭据。
- 影响范围：Go 上游客户端、公共类型、模型与流式工具、Worker 流式响应桥、测试
- 实际修改：新增无第三方依赖的 `internal/cloudflareai`，固定只允许 Cloudflare `/ai/v1/chat/completions` 与 `/ai/v1/responses` 两个上游入口，独立设置目录/推理超时，响应体 EOF/Close 释放上下文，禁止重定向携带 Bearer Token；实时分页调用 `/ai/models/search?task=Text+Generation&include_deprecated=false&page=n&per_page=100`，只解析字符串型 `result[].name`，按最后一段生成纯短名，重复 full ID 去重、不同 full ID 短名冲突省略并返回 `ErrModelConflict`，每次解析重新请求且无全局缓存。新增有限大小且只接受单一值的 `jsonx`、支持任意分片/LF/CRLF/多行 data/comment/event/id/retry/`[DONE]`/EOF 尾事件的 `sse`，以及 usage、finish reason、tool-call delta 组装和不回显原始上游内容的错误规范化。新增可测试的 Go `workerbridge.ResponseWriter`；Worker JS 改用 `TransformStream`/`ReadableStream`，每次 Go `Write` 等待 `writer.write()` 实现背压，响应体取消与入站 `Request.signal` 都取消 Go request context 并打断待写流，构建配置显式启用 `enable_request_signal`。Wasm 构建会额外交叉编译全部共享运行时包并复制 `bridge.mjs`，race 门扩展至全部 `internal/...`。
- 垂直验证：`npm run verify` -> Go 格式、两个 Worker JS 语法、全部 Go 测试、6 项 Node 流桥测试、全部 internal 包 race detector、`go vet`、原生服务器构建、共享包 Go/Wasm 交叉编译、Worker Wasm 构建和 Wrangler dry-run 全部通过；最终上传 5787.76 KiB/gzip 1638.05 KiB，低于 Free 3 MB gzip 限制。`go test -count=10 ./internal/cloudflareai ./internal/jsonx ./internal/normalize ./internal/sse ./internal/workerbridge` -> 10 轮全部通过。上游客户端测试 96 路并发推理与 48 路并发实时目录请求全部成功，目录调用数等于请求数，证明无静态缓存或全局串行锁；覆盖分页、空目录、重复、冲突、非字符串 name、异常分页、超时、取消、401/403、429/5xx 安全分类及跨域重定向不携带 Token。最终本地 Wrangler 实跑 160 路 GET/OPTIONS 混合并发 -> 0 失败、160 个 request ID 全部唯一，stdout/stderr 无 runtime/bridge 错误；Node 测试实际证明分块可读、写背压、响应 body cancel、入站 AbortSignal、1 MiB+1 正文边界与 null body。仓库 `cfut_` Token 模式扫描 -> 0 处；`git diff --check -- .` -> 通过。
- 失败与修复：安全复核发现默认 `http.Client` 可能跟随重定向，改为隔离客户端并固定 `ErrUseLastResponse`，测试确认跨域目标收到 0 次请求；取消路径复核发现仅通知 Go context 仍可能让待写 Promise 等待运行时联动，改为入站 AbortSignal 同时 abort TransformStream writer，测试确认 pending write 立即拒绝；模型目录健壮性复核发现类型错误的单个 `name` 不应污染其他合法条目，改用 `json.RawMessage` 逐条只接受字符串。上述修正后重新执行完整质量门与最终 Wrangler 并发 smoke 均通过。
- 剩余风险：Task 5 只建立公共基础设施，8 个公开业务路由仍按计划由 Task 6-9 从 501 占位逐个接入；本 task 未使用用户曾在对话暴露的真实凭据做新 live 调用，Cloudflare 当前 Model Search/Chat live 契约已有 Task 1 证据，完整协议与长时间 SSE 的线上行为留给 Task 10 最小 live smoke。标准 Go Wasm 在单 isolate 内仍是协作式 goroutine，并发安全不等于突破 Workers AI 账号/模型 RPM 或 isolate 资源限制。
- 后续 task：Task 6
- 阶段检查（仅触发时填写）：本 task 新增协议共享上游接口、错误/usage/tool/SSE 数据模型并修改 Worker 构建与响应链路；已定向核对 Task 6-9 的消费者契约，原生 Chat/Responses 可使用 raw JSON 请求与响应，Anthropic/Gemini 可复用显式规范化设施，动态短名冲突保持 404/409 边界；Task 4 的健康检查、安全路由、正文上限和双运行时并发通过最终 Wrangler smoke 与完整回归重新证明，无需回滚。
- 100% 信心：是。Task 5 的每项验收条件均由定向单测、重复测试、race、Go/Wasm 双目标编译、Wrangler dry-run 或最终本地 Worker 实跑证据覆盖；已知动态上游与后续协议风险明确留在 Task 6-10，没有把未实现端点误报为完成。

### Task 6: 实现 OpenAI Completions 与 Chat Completions
- 状态：已完成
- 验收条件：`/v1/completions`、`/v1/chat/completions` 的非流式/流式响应兼容常用 OpenAI SDK；`/v1/models` 每次从 Cloudflare 拉取当前 Text Generation 模型，只返回不带渠道前缀和厂商路径的纯短名且不泄露完整上游 ID；文本、多轮消息、工具调用、usage、finish reason、动态短名解析/冲突和错误路径具备 Go 测试。
- 影响范围：Go OpenAI 路由、转换器、响应流和集成测试
- 实际修改：在共享 Go handler 中加入可测试的 Cloudflare 客户端工厂并仅分派本 task 的 Models、Chat Completions 与 legacy Completions，Responses/Anthropic/Gemini 保持安全 501。`GET /v1/models` 每次实时读取目录、稳定排序纯短名并省略冲突项；Chat 请求按角色重建消息，移除未知/null/只读字段，支持文本、多轮、常用采样、stop、JSON response format、函数 tools/tool choice、assistant tool call 与 tool result，动态把短名解析成完整上游 ID；非流式响应重建标准 OpenAI shape，流式增量解析任意 SSE 分片、校验工具参数闭合、逐 chunk 改写短名并保留单个 `[DONE]`，客户端取消沿 request context 中止上游。legacy Completions 支持字符串/字符串数组 prompt、echo、并发多 prompt、稳定 choice index、usage 汇总和 `text_completion` SSE；token ID prompt、工具字段及无法保真的 legacy 字段返回 400 `unsupported_feature`。上游 401/403、429、timeout、5xx、畸形 JSON/SSE 均转换为不含原始错误体的安全 OpenAI 错误。为给 Workers Free 上传限制留出余量，Worker Wasm 构建加入禁内联体积优化，gzip 从约 3057.56 KiB 降至 2711.65 KiB，原生服务器构建不受该参数影响。
- 垂直验证：`go test -count=10 ./internal/gateway` -> 10 轮全部通过；定向测试覆盖两次 `/v1/models` 得到不同实时目录、稳定短名排序、冲突省略/409、缺失 404、完整 ID 不泄露、Chat 多轮与工具声明/调用/result 回传、usage/finish reason、SSE 半事件分片、工具参数增量、畸形流安全事件、取消、legacy 字符串与字符串数组、echo、多 prompt 并发、稳定 index、usage 汇总、token prompt/工具字段拒绝、403/429/5xx/timeout/畸形 JSON 及 64 路并发实时目录+推理；`go test -race -count=1 ./internal/gateway` 与统一 `npm run verify` -> 全部 Go/Node 测试、全部 internal race、gofmt、JavaScript 语法、go vet、原生服务器构建、共享包 Go/Wasm 编译、Worker Wasm 构建和 Wrangler dry-run 全通过；最终 Wrangler 上传 11960.34 KiB/gzip 2711.65 KiB。使用仅含假凭据的本地 Wrangler 实跑 -> `/health` 200、Chat 本地校验 400、Responses 501；96 路 Worker Chat 校验并发 0 失败、96 个 request ID 全部唯一，停止进程后日志定向扫描无 runtime/bridge/panic/error。仓库 `cfut_` Token 模式扫描 -> 0 处；临时 `.dev.vars` 和 smoke 脚本已删除，用户未跟踪的 `model_ids.txt`、`model_redirects.txt` 未修改也不纳入提交。
- 失败与修复：首次完整 dry-run 的 gzip 约 3057.56 KiB，距离 3 MiB 上传线余量过小；仅对 Worker Wasm 构建启用 `-gcflags=all=-l` 后降至 2711.65 KiB，并重新执行 96 路本地 Worker 并发和完整质量门。timeout 测试中的 mock handler 在 Windows `httptest.Server.Close` 上等待连接，给 mock 增加有界退出后重新验证真实 20 ms 客户端 timeout 仍映射 504。流生命周期复核还补上了 finish 后额外 choice、未闭合工具调用、重复 usage 和 tool result 多余 `name` 的拒绝/清理，回归与 race 均通过。
- 剩余风险：本 task 未使用用户曾暴露的真实凭据重复执行 Cloudflare live 推理；Model Search、Chat 工具闭环的线上契约已有 Task 1 live 证据，完整模型能力矩阵和双运行时 live smoke 留给 Task 10。函数工具、采样和 response format 的实际可用性仍由所选动态模型决定；网关并发安全不突破 Cloudflare 账号/模型 RPM、单 isolate CPU/内存或 Neurons 配额。Responses、Anthropic、Gemini 按 task 边界仍返回 501。
- 后续 task：Task 7
- 阶段检查（仅触发时填写）：本 task 修改公共 handler 分派、共享错误体和 Worker 构建链路；已定向复核原生 server 与 Go/Wasm Worker 两个入口、Task 5 客户端/SSE/桥消费者、Task 7-9 的占位路由以及认证/正文/CORS 边界。完整 verify、race、Wrangler dry-run 和本地 Worker 实跑证明相邻链路无回归；后续协议可复用 OpenAI Chat 适配设施，无需回滚。
- 100% 信心：是。Task 6 的每项验收条件均由 mock Cloudflare 集成测试、重复测试、race、双目标构建、Wrangler dry-run 或本地 Worker 实跑证据覆盖；已知 live 模型差异和未实现协议明确分配给后续 task，没有把 501 端点误报为完成。

### Task 7: 实现 OpenAI Responses API
- 状态：已完成
- 验收条件：`/v1/responses` 支持常见 `input` 形式、instructions、工具调用、非流式输出对象和 Responses SSE 事件；ID、状态、usage、错误语义与取消行为有 Go 测试。
- 影响范围：Go Responses 路由、双向转换器、事件流和集成测试
- 实际修改：新增 `openai_responses.go`，把共享 handler 的 `/v1/responses` 从 501 接入 Cloudflare 客户端。字符串 input、纯文本 message items、instructions、`previous_response_id` 的无工具请求经请求级短名解析后原生调用 `/ai/v1/responses`；响应对象和任意分片 SSE 均解析后重写纯短名、规范化 Responses usage、过滤 Cloudflare/provider/debug 字段并以 64 层递归上限防御异常嵌套。函数 tools、扁平 Responses tool choice、parallel tool calls、历史 `function_call`/`function_call_output` 与 `call_id` 转换到已验证的 Chat Completions 路径，重建非流式 message/function_call output 和流式 lifecycle、content part、文本 delta/done、函数参数 delta/done、output item done、completed/incomplete/error 事件；客户端取消继续沿 request context 中断上游。translated tool path 明确拒绝 `previous_response_id`、store=true、内建工具、图片/文件输入和无法保真的 text/truncation/obfuscation；Anthropic/Gemini 仍保持 501。新增独立 Responses 集成测试，覆盖两次工具闭环、并行双工具、原生与转换流、短名/供应商字段隐藏、状态/ID/usage、取消、模型冲突、错误和并发。
- 垂直验证：2026-08-09 实际抓取 OpenAI 官方 `responses/methods/create.md`、Responses streaming events、function calling、streaming responses，以及 Cloudflare OpenAI-compatible 当前文档 -> 核对扁平函数工具、`function_call_output`/`call_id`、语义事件和 Cloudflare Responses base URL；`go test -count=10 ./internal/gateway` -> 10 轮全部通过；定向测试覆盖字符串/文本 items/instructions、原生 `previous_response_id`、原生非流式与任意分片 SSE、两次 function call/output 继续回答、双并行调用、tool choice、translated 文本与函数流、completed/incomplete、usage、401/403 类鉴权、429、timeout、5xx、畸形 JSON/SSE、取消、模型 404/409、内建工具拒绝及 64 路原生/转换并发；`npm run verify` -> gofmt、Worker JS 语法、全部 Go/Node 测试、全部 internal race、go vet、原生服务器构建、共享 Go/Wasm 编译、Worker Wasm 构建和 Wrangler dry-run 全部通过，上传 12161.19 KiB/gzip 2753.15 KiB；最终本地 Wrangler Worker 使用仅含假凭据的临时配置实跑 96 路 health/Responses/Anthropic 混合并发 -> 96 个请求全部符合 200/400/501、96 个 request ID 全唯一、响应无 `@cf/`/token，日志无 panic/runtime/bridge/error；临时配置、脚本、日志和官方文档缓存已删除；新 Responses 文件 `cfut_`/明文 Token 形态扫描 0 处，`git diff --check -- .` 通过。
- 失败与修复：首次错误泄露测试把单字符 `{` 当成需禁止回显的完整上游错误体，导致测试误报；限制该断言只比较有辨识度的错误体后重新通过。安全复核发现通用原生响应净化递归没有显式深度边界，补上 64 层上限并重跑重复测试、race 和完整质量门。官方 streaming Response 示例包含 `input` 字段，最终白名单补入该标准字段后再次执行完整构建与 Worker 并发 smoke。Windows 无权限调用 `Get-NetTCPConnection` 只影响本地进程清理检查，改用只读 `netstat` 精确确认监听 PID/父进程链并安全停止本轮 Wrangler 进程，未影响产品代码或验证结果。
- 剩余风险：本 task 没有再次使用用户曾暴露的真实 Cloudflare 凭据；Cloudflare 原生 Responses 基本文本契约已有 Task 1 live 证据，本轮以官方当前文档和 mock 上游完成协议验证，真实模型的长流、reasoning 事件及模型级工具能力留到 Task 10 最小 live smoke。函数工具经 Chat 转换，因此仍受所选动态模型的 Chat function-calling 能力约束；未来 OpenAI 新增的 Response 顶层字段会被安全省略而不是未经审查透传。
- 后续 task：Task 8
- 阶段检查（仅触发时填写）：本 task 修改公共 handler 分派和共享 Go/Wasm 业务路径；已定向复核 Models/Chat/Completions 邻接消费者、服务器与 Worker 构建链、Worker 流桥以及 Anthropic/Gemini 占位路由。完整 verify、全 internal race、Wrangler dry-run 和最终 96 路本地 Worker 实跑证明相邻链路无回归；无需回滚。
- 100% 信心：是。Task 7 的验收条件均由官方契约、mock Cloudflare 双路径集成测试、重复测试、race、错误/取消/并发验证、双目标构建和最终本地 Worker 实跑覆盖；未执行的真实 Cloudflare 长流与模型能力矩阵已明确保留给 Task 10，没有把动态上游差异误报为完成。

### Task 8: 实现 Anthropic Messages API
- 状态：已完成
- 验收条件：`/v1/messages` 支持 system/messages/content blocks、tool use/result、stop reasons、usage，以及完整 Anthropic SSE 事件顺序；常用 Anthropic SDK 鉴权和版本头可用；异常路径有 Go 测试。
- 影响范围：Go Anthropic 路由、双向转换器、事件流和集成测试
- 范围确认：本 task 仅把 `/v1/messages` 接入现有 Cloudflare OpenAI-compatible Chat 上游；支持字符串/文本 blocks、system、客户端自定义函数工具、tool choice、并行工具开关、tool_use/tool_result 闭环、采样/停止字段、usage、停止原因、非流式 Message 和 Anthropic 命名 SSE，并核对 `x-api-key`/Bearer、`anthropic-version`、`request-id` 与安全错误。服务端工具、thinking/签名、图片/PDF、容器、MCP 等无法保真能力明确返回 400；Gemini 路由保持 501，不在本轮实现。
- 实际修改：新增 `anthropic_messages.go`，把 `/v1/messages` 从 501 接入请求级实时短名解析和 Cloudflare `/ai/v1/chat/completions`。请求侧支持缺省/显式 `2023-06-01` 版本、system 字符串或文本 blocks、user/assistant 文本、多轮消息、客户端 `custom` 函数工具、auto/any/tool/none tool choice、并行工具开关、历史 `tool_use`/`tool_result` ID 闭环、tool error 标记、max tokens、temperature/top-p/top-k、stop sequences 与 metadata user ID；按角色重建 Chat messages/tools，拒绝服务端工具、thinking、图片/文档、beta、缓存/MCP/容器和未知非空字段。响应侧重建纯短模型名的 Anthropic Message、text/tool_use blocks、usage、end_turn/max_tokens/tool_use/refusal/显式 stop_sequence，并过滤上游 ID 与 provider 字段。SSE 生成 `message_start`、严格 content block start/delta/stop、文本增量、并行函数参数 `input_json_delta`、`message_delta`、`message_stop` 和安全 `error` 事件，客户端取消继续中断上游。共享响应增加 `request-id` 头/CORS 暴露和 Anthropic 标准错误类型；Gemini 保持 501。
- 垂直验证：2026-08-09 实际请求 Anthropic `messages/create.md`、streaming、errors 及 Cloudflare OpenAI-compatible Markdown -> 全部 HTTP 200，并核对 `custom` tools、none/tool choice、`input_json_delta`、事件顺序、错误类型、Bearer 上游与 `/ai/v1/chat/completions`。`go test -count=10 ./internal/gateway` -> 10 轮通过；11 个 Anthropic 顶层测试覆盖请求字段净化、非流式 text/tool/usage、两请求工具闭环、并行双工具参数分片、文本流 end_turn/max_tokens/stop_sequence、版本缺省/显式、错误 Key 之外的本地校验、服务端工具/thinking/图片拒绝、404/409、403/429/5xx/timeout、畸形 JSON/SSE、取消和 64 路并发实时目录+推理。`go test -race -count=1 ./internal/gateway` 与最终 `npm run verify` -> 全部 Go/Node 测试、全 internal race、gofmt、JavaScript 语法、go vet、原生服务器、共享 Go/Wasm 编译、Worker Wasm 和 Wrangler dry-run 全通过；最终上传 12295.94 KiB/gzip 2779.01 KiB，低于 Workers Free 3 MiB gzip 限制。最终本地 Wrangler Worker 使用仅含假凭据的临时配置执行 96 路 health/Anthropic 本地校验/Gemini 占位混合并发 -> 96 个请求符合 200/400/501、`request-id` 与 `x-request-id` 一致、96 个 ID 全唯一、无完整上游模型/Token 泄露，日志无 panic/runtime/bridge/error；临时配置和日志已删除。
- 失败与修复：首次接入后旧 handler 测试仍预期 Anthropic 501，按新边界改为对空请求返回协议化 400；协议复核发现显式空版本、tool choice 中无效 name/parallel 组合不能静默忽略，补充严格校验与负向测试；停止语义复核发现上游若显式提供命中的 `stop_sequence` 应保留，扩展共享 Chat choice/stream 解析并新增流式验证。每次修正后均重跑重复测试、race 和完整质量门。
- 剩余风险：本 task 未使用用户曾暴露的真实 Cloudflare 凭据；Cloudflare Chat 函数工具线上基本闭环已有 Task 1 证据，本轮以当前官方文档和 mock 上游验证 Anthropic 适配，真实模型的长流、模型级并行工具能力及 Cloudflare 是否始终返回命中 stop sequence 留给 Task 10 最小 live smoke。为保持 Anthropic block 生命周期合法，并行工具参数会按 block 顺序输出；第一个文本 block 实时流式，工具参数碎片保留但可能在上游完成工具调用后集中发送。服务端工具、thinking/签名和多模态仍明确 400，不伪造支持。
- 后续 task：Task 9
- 阶段检查（仅触发时填写）：本 task 修改公共 handler 分派、共享 Chat choice/stream 解析和全协议响应头；已定向复核 OpenAI Chat/Completions/Responses 消费者、Gemini 占位、服务器与 Worker 构建和流桥。完整 verify、全 internal race、Wrangler dry-run、OpenAI 全量既有测试和最终 Worker 96 路混合并发均通过，无需回滚。
- 100% 信心：是。Task 8 的验收条件均有当前官方契约、mock Cloudflare 非流式/流式集成测试、两请求工具闭环、重复测试、race、错误/取消/并发验证、双目标构建和最终本地 Worker 实跑证据；未做的真实模型长流与模型能力矩阵已明确留给 Task 10，没有把动态上游差异或不支持能力误报为完成。

### Task 9: 实现 Gemini GenerateContent API
- 状态：已完成
- 验收条件：Gemini `generateContent` 与 `streamGenerateContent` 支持 contents/systemInstruction、parts、function declarations/calls/responses、generationConfig、safety/finish reason/usage 映射；Header/Bearer/query Key 均有 Go 测试；JSON 与 SDK 常见流式模式可用。
- 影响范围：Go Gemini 路由、双向转换器、流式输出和集成测试
- 实际修改：新增 `gemini_generate.go`，把两个 Gemini 路由接入请求级实时短名解析和 Cloudflare `/ai/v1/chat/completions`。支持 `systemInstruction`、user/model 文本 parts、函数声明、函数调用与函数结果的完整历史转换；缺失 FunctionCall ID 时生成仅限当前请求的稳定 ID，并允许常见的按函数名回传结果。将 Gemini Schema 的 `OBJECT`/`STRING` 等类型递归规范为 JSON Schema 小写类型；映射 AUTO/ANY/NONE、允许函数集合、常用采样参数、候选数、停止序列、JSON MIME 和 token 上限；图片、文件、代码执行、搜索、缓存内容、自定义安全阈值、VALIDATED 及无法保真的响应 Schema 等明确返回 400。非流式重建纯短名 `modelVersion`、candidates、text/functionCall parts、STOP/MAX_TOKENS/SAFETY/OTHER 和 `usageMetadata`；流式以 Gemini SSE 输出独立 GenerateContentResponse，隐藏 OpenAI `[DONE]`，文本即时转发，函数参数完整组装为合法对象后才发出，并传播取消和安全错误。
- 垂直验证：`go test -count=10 ./internal/gateway` -> 10 轮通过；定向测试覆盖 system/contents、大小写 Gemini Schema、工具筛选、无 ID 与显式 ID 两种函数闭环、generationConfig、非流式 response、Gemini SSE 文本与参数分片组装、Header/Bearer/query Key、模型缺失/冲突、429/上游鉴权/5xx、安全拒绝、取消以及 64 路实时目录+推理并发。`npm.cmd run verify` -> 全部 Go/Node 测试、全 internal race、gofmt、JavaScript 语法、go vet、原生服务器构建、共享 Go/Wasm 构建和 Wrangler dry-run 全通过；最终上传 12435.85 KiB/gzip 2804.58 KiB，低于 Workers Free 3 MiB gzip 限制。仅使用假凭据的本地 Worker 混合请求 96 路并发 -> 0 失败、96 个 request ID 全部唯一；日志无 panic/runtime/bridge 异常，临时进程和日志已清理。
- 失败与修复：首个流式工具测试夹具对 JSON 参数片段进行了过度转义，导致网关按设计返回安全 502；改为由 `json.Marshal` 生成上游 SSE 数据后测试通过。首次 Worker 并发探针在旧 Windows PowerShell 中未加载 `System.Net.Http`，该次结果判为无效并改用 Node 原生 `fetch` 重新执行，得到 96/96 成功。协议复核发现 Gemini `parameters.type` 常用大写枚举不能直接作为 OpenAI JSON Schema，补充递归类型规范化和回归测试后重新运行完整质量门。
- 剩余风险：本 task 未再次使用用户曾暴露的真实 Cloudflare 凭据；Cloudflare Chat 函数工具的基本线上闭环已有 Task 1 证据，但具体模型的并行工具、长流和安全拦截细节仍由模型决定，留给 Task 10 的最小 live matrix。标准 Go Wasm 仍是 isolate 内协作式 goroutine，并发安全不代表突破账号/模型 RPM 或 Neurons 配额。
- 后续 task：Task 10
- 阶段检查（仅触发时填写）：本 task 修改公共 handler 分派、Gemini 错误状态和共享 Chat/SSE 消费路径；已定向复核 OpenAI、Anthropic、服务器与 Worker 构建链。完整 verify、全 internal race、重复测试及最终 Worker 96 路混合并发均通过，无需回滚。
- 100% 信心：是。Task 9 的全部验收条件均有当前冻结官方契约、mock Cloudflare 双向集成测试、两请求函数闭环、重复测试、race、双目标构建、Wrangler dry-run 和本地 Worker 并发实跑证据；真实模型差异明确留给 Task 10。

### Task 10: 完成跨协议回归、安全和部署验证
- 状态：已完成
- 验收条件：跨协议集成矩阵覆盖全部公开端点；每种协议完成工具声明、工具调用、参数流式拼装、tool result 回传和继续生成的闭环测试；原生透传路径与转换路径分别验证；动态模型目录覆盖实时拉取、短名输出、完整 ID 不泄露、反向解析、重复冲突与上游失败；SSE 任意分片、客户端取消、上游超时/4xx/5xx、畸形 JSON、超限正文、错误 Key、secret 泄露扫描和 CORS 均通过；执行并发批量请求、并发流、取消和 race detector 验证，区分网关并发安全与 Cloudflare 模型 RPM 限制；`gofmt`、`go vet`、`go test`、原生服务器构建、Go Wasm 构建和 Wrangler dry-run 全部通过；两种运行模式均执行 smoke test；具备 Cloudflare 凭据时执行最小 live smoke test，否则记录为部署后验证项。
- 影响范围：Go 测试夹具、集成/安全测试、必要的缺陷修复、验证记录
- 实际修改：新增 `cross_protocol_test.go`，建立覆盖 `/health`、Models、legacy Completions、Chat Completions、Responses、Anthropic Messages 和两个 Gemini 路由的统一公开端点矩阵，并用上游调用计数证明基本 Responses 请求走 Cloudflare 原生 `/responses`，Chat/Completions/Anthropic/Gemini 走明确的 Chat 转换路径。补充 OpenAI Chat 两请求函数调用/结果/继续生成闭环；把既有 Responses、Anthropic、Gemini 工具闭环与四协议参数分片测试纳入总审计。新增 32 路 OpenAI Chat、转换 Responses、Anthropic、Gemini 混合并发流测试，上游 SSE 每个事件拆成三段写入并验证目标协议事件、纯短名、唯一 request ID 和真实并行；补充 Gemini timeout、畸形 JSON 与畸形 SSE 的协议化安全错误测试。生产代码无需修改。
- 垂直验证：`go test -count=10 ./internal/gateway` -> 10 轮全部通过；`go test -race -count=1 ./internal/gateway` -> 通过，混合流测试观测到多个上游流同时活动。完整 `npm.cmd run verify` -> gofmt、Worker JS 语法、全部 Go/Node 测试、全 internal race、go vet、原生服务器构建、共享 Go/Wasm 构建和 Wrangler dry-run 全通过；上传 12435.85 KiB/gzip 2804.57 KiB，低于 Workers Free 3 MiB gzip 限制。当前原生二进制使用假凭据实跑 192 路 health/OPTIONS/OpenAI/Anthropic/Gemini/错误 Key 混合并发 -> 0 失败、192 个 request ID 全唯一，正文 1,048,576 字节进入协议校验返回 400、1,048,577 字节返回 413；本地 Worker 对同一矩阵实跑也为 192/192 成功和 ID 全唯一，正文边界同样为 400/413。两种日志均无 panic/runtime/bridge/secret，Worker 日志中的 Gemini query Key 未被记录。完整项目对用户曾暴露的 Account ID 和长 `cfut_` Token 模式扫描 -> 0 处；`go mod verify; go list -m all` -> 仅项目自身 module。
- 失败与修复：统一矩阵首版把 Responses 输出项的公开 `msg_*` ID 当成必须隐藏的内部 ID，复核协议后修正测试断言，继续保留对完整模型 ID、Token 和上游 Chat 私有 ID 的禁止泄露检查。Gemini timeout mock 首版只等待请求 context，在 Windows `httptest.Server.Close` 上可能长期等待；按既有安全模式加入 250 ms 有界退出后，真实 20 ms 客户端超时仍稳定映射 504。两项均为测试夹具问题，未发现需要修改生产代码的跨协议缺陷。
- 剩余风险：工作区和进程环境均没有可安全使用的 Cloudflare 凭据，因此本 task 没有执行真实上游 live smoke；该项明确作为部署后最小验证，不能用 mock 结果替代具体模型能力结论。网关自身已证明并发安全，但生产吞吐仍受 Workers isolate、账号/模型 RPM、Neurons 日额度和模型延迟约束；尚未执行真实 Cloudflare 部署。
- 后续 task：Task 11
- 阶段检查（仅触发时填写）：本 task 新增共享全路由与并发流消费者，未修改业务实现；通过完整 verify、全 internal race、原生服务器和 Worker 各 192 路实跑重新证明配置、鉴权、CORS、正文边界、协议路由及流桥无回归。Task 11 可在该已验证接口矩阵上编写部署与调用文档，无需回滚。
- 100% 信心：是。Task 10 的每项本地可验证验收条件均有当前代码、既有协议定向测试、新增跨协议矩阵、重复测试、race、双目标构建或两种运行模式实跑证据；唯一未执行项是验收条件已明确允许在无凭据时记录为部署后验证的真实 Cloudflare live smoke。

### Task 11: 编写部署与使用文档
- 状态：已完成
- 验收条件：README 分别说明原生 Go 服务器与 Go/Wasm Worker 的构建和部署要求、Cloudflare 权限、服务器环境变量、`wrangler secret put` 配置、全部端点的 curl 与主流 SDK 示例、模型命名、流式差异、Workers Free Neurons 日额度与按模型 token 换算、限制、故障排查和密钥轮换；示例经自动检查且不含真实 secret；最终交付提交可安全推送到用户指定的 GitHub 仓库。
- 影响范围：`README.md`、`.env.example`、`.dev.vars.example`、`scripts/check-docs.mjs`、`package.json`、`goal-1/tasks.md`
- 实际修改：新增完整中文 README，分别覆盖原生 Go 服务器和标准 Go/Wasm Worker 的安装、三个 secret、Cloudflare 权限、构建、部署、本地运行与 HTTPS 要求；列出全部公开端点、curl 示例以及 OpenAI、Anthropic、Gemini JavaScript SDK 示例；说明实时纯短名目录、冲突规则、各协议 SSE 差异、工具调用闭环、1 MiB 正文限制、错误排查、密钥轮换和部署后 live smoke。新增服务器与 Worker 的安全占位环境文件；新增无第三方依赖的文档检查器，验证必需章节/端点、围栏、8 个 curl JSON、4 个 JavaScript 代码块、占位配置和凭据形态；将文档检查接入统一 `verify`。
- 垂直验证：`npm.cmd run check:docs` -> 8 个 curl JSON 与 4 个 JavaScript SDK 代码块全部通过语法和结构检查；`npm.cmd run verify` -> 文档检查、gofmt、Worker JavaScript 语法、全部 Go/桥测试、全部 internal race、go vet、原生服务器构建、Go/Wasm 构建和 Wrangler dry-run 全部通过，上传 12435.85 KiB/gzip 2804.58 KiB；FastCtx 对完整项目扫描用户曾暴露的 Account ID 与长 `cfut_` Token 形态 -> 均 0 处；`git diff --check -- .` -> 通过。
- 失败与修复：文档检查器首版把 JavaScript 围栏正则的换行与字符类多转义一层，导致真实存在的 SDK 示例被误判为缺失；修正 RegExp 构造后重新执行定向检查和完整质量门均通过。提交前 `git diff --cached --check` 发现 README 尾部多余空行，移除后复查通过。
- 剩余风险：当前环境没有可安全使用的 Cloudflare 凭据，因此没有执行真实部署或部署后 live smoke；README 已明确列出部署后的最小验证步骤。Cloudflare 的模型、Neurons 费率和 RPM 例外会变化，文档标注了核验日期并链接官方动态页面。
- 后续 task：最终 review
- 阶段检查（仅触发时填写）：本 task 修改统一 `verify` 质量门并形成两种运行时的公开部署契约；已通过完整 verify 定向复核全部既有代码、测试和双目标构建链，未发现文档接入造成的回归，无需回滚。
- 100% 信心：是。Task 11 的全部验收条件均由文档自动检查、完整质量门、Worker 上传体积和全项目凭据扫描提供实际证据；唯一未执行的真实部署已按环境限制明确记录为最终 review/部署后事项，没有误报为已验证。

### 最终 Review: 需求到交付的完整审计
- 状态：已完成
- 验收条件：按原始目标逐项检查代码、安全、配置、协议保真、错误处理、测试、构建、部署文档和回滚；确认远端为 `https://github.com/Xeltra233/cf-worker-ai`、推送分支和提交范围正确且无真实 secret；所有已知高风险问题完成修缮；形成最终证据矩阵后才允许标记 goal 完成。
- 影响范围：全项目及 `goal-1/tasks.md`
- 实际修改：按原始输入建立最终证据矩阵并逐项复核当前源码：共享 Go `net/http` 核心同时提供原生服务器与标准 Go/Wasm Worker；三个运行时配置严格读取且不回显；Models、legacy Completions、Chat Completions、Responses、Anthropic Messages、Gemini GenerateContent/StreamGenerateContent 八条公开路由均已接入；推理前实时读取 Text Generation 目录并只向下游暴露纯短名；Chat 原生工具路径以及 Responses/Anthropic/Gemini 转换路径均有两请求工具闭环、流式参数拼装、取消、错误净化与并发测试。重新核对 Cloudflare 当前 OpenAI-compatible、secrets、Workers AI pricing/limits 和 Workers size 官方 Markdown，确认上游 base URL/Bearer、`secrets.required`、10,000 Neurons/日、00:00 UTC 重置、文本默认 300 RPM、例外模型 20 RPM 与 Workers Free gzip 3 MB 说明仍有效。生产实现无需修改；仅补全本最终 Review 记录。由于本地 Git 根目录还包含其他项目，未直接推送父仓库 `master`，而是用 `git format-patch` + 隔离临时仓库 `git am -p2` 保留本项目 11 个独立提交并移除 `cf-worker-ai/` 路径前缀，再推送目标仓库 `main`。
- 垂直验证：源码/测试矩阵检查 -> 八个公开端点、三协议鉴权、原生/转换上游路径、动态目录、短名冲突、工具闭环、SSE、取消、错误和 CORS 均有当前生产代码与对应测试；`go test -count=10 ./internal/gateway` -> 10 轮通过；`go test -race -count=1 ./internal/...` -> 全部 internal 包 fresh race 通过；`npm.cmd run verify` -> 文档示例、gofmt、Worker JavaScript、全部 Go/桥测试、race、go vet、原生服务器构建、Go/Wasm 构建和 Wrangler dry-run 全通过，上传 12435.85 KiB/gzip 2804.58 KiB；`npm.cmd audit --audit-level=high` -> 0 vulnerabilities；`go mod verify; go list -m all` -> 仅项目自身 module；FastCtx 当前工作树及 `git log -p --all -- cf-worker-ai` 历史扫描用户曾暴露的 Account ID 与长 `cfut_` Token -> 均 0；导出仓库 `HEAD^{tree}` 与父仓库 `HEAD:cf-worker-ai` tree hash 均为 `fa2bf574aaff6d1e4c67471fff41f771d348173a`，证明首轮交付内容逐字一致且未包含未跟踪文件；`git push -u origin main` -> 成功；`git ls-remote` 与 GitHub Contents/Commits API -> `main` 可读、项目文件位于仓库根目录、无父仓库其他目录、无 `model_ids.txt`/`model_redirects.txt`，最终 Review 提交继续以 fast-forward 推送并复核远端。
- 失败与修复：本机 Git 未安装可用的 `git subtree`，且沙箱禁止在父仓库 `.git` 新建临时分支；改用 `git format-patch` 导出本项目 11 个提交，在系统临时目录初始化隔离仓库并以 `git am -p2` 去掉父目录前缀，提交顺序与消息全部保留。临时仓库因沙箱文件所有者不同触发 Git dubious ownership，使用仅限该命令的 `safe.directory` 配置解决，未修改全局 Git 配置。首次 push 被网络沙箱拒绝，按授权在网络沙箱外重试后成功。未发现需要修复的生产代码缺陷。
- 剩余风险：没有使用聊天中已暴露的 Cloudflare Token，也没有替用户部署生产 Worker；该 Token 应先在 Cloudflare 撤销并重建，然后按 README 设置三个 secret 并执行部署后 live smoke。具体模型的工具能力、Neurons 费率和 RPM 会随 Cloudflare 变化，运行时模型目录保持实时，README 链接官方动态页面且不承诺所有模型能力一致。
- 后续 task：无
- 阶段检查（仅触发时填写）：全项目唯一必做总检查。范围覆盖需求、源码、安全、配置、协议、错误、并发、双运行时、依赖、构建、文档、凭据历史和 GitHub 交付；所有本地可验证项通过，唯一外部运行风险是需要用户轮换凭据后的真实 Cloudflare 部署，不需要回滚。
- 100% 信心：是。原始需求中的 Go 实现、服务器与 Worker 双运行时、全部兼容端点、实时纯短名、工具闭环、高并发安全、三个环境 secret、Neurons/token 说明、文档和 GitHub 交付均有当前源码、fresh 测试、race、构建、官方资料、secret 历史扫描与远端 API 证据；没有已知高风险问题或未交付的必需代码。
