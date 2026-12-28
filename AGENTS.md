本文件为 AI 在本仓库工作时的指引。仓库自述见 `README.md`（英文）与 `README.zh-CN.md`（中文）。

对话语言：除非用户明确要求用其他语言，默认使用简体中文回复。

## 项目概况

**Tencent Cloud AIGate** 是自托管、单二进制的 LLM 网关。Go 1.27，模块名 `aigate`，无 Web 框架（标准库 `net/http` + Go 1.22 路由模式），存储用 GORM（SQLite 本地 / MySQL 生产）。

五个 API 面，同一进程（Go 1.27）：

- 数据面 `internal/proxy`：`POST /v1/chat/completions`、`POST /v1/messages`（Anthropic 入口）、`POST /v1/responses`（及 `GET/DELETE /v1/responses/{id}`、`POST /v1/responses/{id}/cancel`）、`POST /v1/embeddings`、`POST /v1/rerank`、`POST /v1/images/generations`、`POST /v1/decisions` / `POST /v1/systemone`（及无版本别名 `/decisions`、`/systemone`）、`GET /v1/models`，`sk-ag-` 密钥鉴权。模型路由支持递归下钻下游模型（深度/环检测）；限流与路由运行态可通过 `-redis-url` 共享。
- 管理面 `internal/admin`：`/admin/*`，上游模型（`/admin/provider-models`）、模型组（`/admin/provider-model-groups`）、供应商目录（`/admin/provider-catalog`）、下游服务模型与候选边（`/admin/service-models`）、凭据、密钥、用户、分组、项目与配额申请、用量（summary/dashboard/logs/turns/budgets/export/reconciliation/outbox retry）、价目与纠错、计息日历、汇率、FinOps showback（`/admin/finops/showback`）、请求日志（`/admin/request-logs`）、审计日志（`/admin/audit-logs`）、护栏（`/admin/guardrails*`、`/admin/guardrail-runs*`）、MCP 服务器（`/admin/mcp/servers*`）、Agent（`/admin/agents*`）、Agent 上下文策略（`/admin/agent-context/*`）、设置、webhook、导入。全局路由经 `auth.RequireAdmin`，部门作用域路由经 `auth.RequireAdminOrGroupAdmin`。
- 用户面 `internal/userapi`：`/api/user/*`，本人信息、配额与提额申请、用量、本人密钥的增删改查/rotate/用量（`/api/user/keys`）、可访问模型与项目、改密、访问 token 状态与重签、站内通知；`/api/auth/login`、`/api/auth/logout` 会话登录。
- MCP 面 `internal/mcp`：`/mcp`、`/mcp/{name}`、`/mcp/sse`、`/mcp/enabled`，始终注册；`sk-ag-` 密钥鉴权 + 密钥级服务器/工具授权 + 工具调用审计。管理面路由 `/admin/mcp/servers*` 在 `internal/admin` 内。
- A2A 面 `internal/agentgw`：`GET /a2a/{name}/.well-known/agent-card.json`（及旧版 `/.well-known/agent.json`）、`POST /a2a/{name}`，始终注册；`sk-ag-` 密钥鉴权 + 密钥级 Agent 授权 + 调用审计。管理面 `/admin/agents*` 在 `internal/admin` 内。
- `GET /healthz` 健康检查、`GET /version` 构建信息、`GET /metrics` 指标端点（默认 admin 鉴权，`-metrics-public` 免鉴权）；根路径 `/` 跳转 `/ui/`，WebUI 挂在 `/ui/`。
- CLI `cmd/aigatectl`（`internal/cli`）：把 `docs/openapi.yaml` 的全部控制面操作（管理面 + 用户面 + `/healthz`、`/version`、`/metrics`）一一封装为 `aigatectl` 命令；`internal/cli/openapi_test.go` 逐条断言覆盖，新增路由必须同步补命令与 `docs/CLI*.md`。

## 常用命令

```bash
make build          # 先构建 WebUI（需 Node 22 + pnpm），再编译 bin/aigate
make build-cli      # go build -o bin/aigatectl ./cmd/aigatectl
make run            # 本地 SQLite 启动（-dev 开发模式，dev-admin-token）
make test           # go test ./...
make test-webui     # WebUI 单测（Vitest）
make vet            # go vet ./...
make fmt            # gofmt -l -w .
make test-e2e       # 默认 SQLite：临时库 + 网关 AutoMigrate 建表，无外部依赖；构建二进制后跑 go test -tags e2e
make test-e2e-mysql # MySQL 方言回归：默认起 mysql:8.0 容器（需 Docker），重置 aigate_e2e 库、导入 sql/init.sql 后跑同一套用例
make test-e2e-webui # 浏览器 e2e（Playwright chromium + 临时 SQLite + mock 上游）
./demo/quickstart.sh  # 需要 Docker + curl + python3：容器 + mock 上游端到端演示
```

提交前必须满足 CI 口径（`.ci/test.yml`、`.github/workflows/ci.yml`）：
`gofmt -l cmd internal test` 输出为空、`go build ./...`、`go vet ./...`、`go test -race ./... -count=1`。

## 包结构与边界

| 包 | 职责 |
| --- | --- |
| `cmd/aigate` | 单二进制入口：配置加载、加密/SSRF 策略装配、DB 打开与迁移、bootstrap 管理员、路由注册、优雅停机 |
| `internal/proxy` | 数据面管道：承载 Chat/Messages/Responses/Embeddings/Images/Rerank/决策入口；鉴权 → 模型解析 → 参数强制 → 上游转发（含流式）→ 用量记账；Anthropic 与 Responses 转换、SSE 事件映射 |
| `internal/mcp` | MCP 网关：上游注册表与连接、工具目录与前缀、下游服务端与会话绑定、凭据注入、审计写入器与保留期清理；不 import `internal/proxy` / `internal/admin` |
| `internal/agentgw` | A2A Agent 网关：上游卡片发现与改写、注册表快照、卡片端点与 JSON-RPC 转发 |
| `internal/agentcontext` | Agent 上下文提示词策略引擎：按 Agent 身份改写请求上下文，请求路径只读快照 |
| `internal/agentua` | 按可配置规则把 User-Agent 归一化为 Agent 标识，供用量与日志聚合使用 |
| `internal/provider` | 上游协议适配（Chat Completions / Responses / Anthropic Messages / Gemini / Embeddings / Images / Rerank / 决策协议）、出站 HTTP、SSRF 防护 |
| `internal/providercatalog` | 内置供应商与模型目录：嵌入只读目录快照，提供供应商元数据、默认协议与模型参考价；不访问数据库、不发起外部请求 |
| `internal/quota` | 多窗口配额引擎：规则解析/校验/规范化、窗口计算、逐级检查（Org → 模型日配额 → Group → 用户/项目 → Key）与预算预占 |
| `internal/model` | 唯一的数据访问层：GORM 模型与 Store 方法、AutoMigrate（仅 SQLite） |
| `internal/admin` `internal/userapi` | HTTP 层：仅做协议编解码、鉴权编排、参数校验；生产代码**不直接访问数据库、不 import gorm** |
| `internal/auth` | Bearer token / 会话 Cookie 鉴权中间件：`RequireAdmin` / `RequireAdminOrGroupAdmin` / `RequireUser`、`UserFromContext`；登录会话与密码哈希 |
| `internal/dto` | 管理面与用户面共用的对外 JSON 结构与组装，保证契约单一来源 |
| `internal/httpx` | 统一 JSON 响应、错误体 `{"error":{...}}`、1 MiB body 上限、路径 ID 解析 |
| `internal/event` | webhook 事件出口：信封 + HMAC 签名 + 进程内异步投递（队列满即丢弃，绝不阻塞数据面） |
| `internal/metrics` | 指标采集、Prometheus 文本端点与内置阈值告警评估 |
| `internal/notify` | 通知收件人解析、站内通知落库与 SMTP 邮件异步投递 |
| `internal/crypto` | 密钥类字段 AES-256-GCM 加解密 |
| `internal/protocol` | 上游协议类型常量（`ai_model.protocol_type` 的单一事实源） |
| `internal/queryparams` | 列表接口查询参数解析、用量明细行视图 |
| `internal/config` | flag + `AIGATE_*` 环境变量（flag > env > 默认），非法配置直接拒绝启动 |
| `internal/cli` `cmd/aigatectl` | `aigatectl` 管理 CLI：注册表分发、全局 flag、退出码编排；资源文件与 openapi 端点一一对应 |
| `internal/guardrail` | 护栏引擎：策略契约与注册表、内置数据集/模板、表面扫描、裁决与运行记录契约 |
| `internal/ratelimit` | 固定窗口限流引擎（进程内 / Redis+Lua），按密钥、密钥 × 下游模型与上游模型限流 |
| `internal/routemetrics` | 路由运行态指标（inflight、延迟、TTFT、健康冷却），进程内 / Redis（fail-open） |
| `internal/routecache` | 路由决策缓存（按会话复用上次选中的候选），进程内 / Redis |
| `internal/billing` | 纳元计费纯函数：计价、峰谷时段、汇率与金额结算 |
| `internal/accounting` | 同步用量记账入口（Recorder）与 outbox 派生投影 worker |
| `internal/finops` | FinOps 成本告警（燃烧率、日突增）评估与月度项目/分组 showback 聚合 |
| `internal/callback` | LLM 调用日志回调插件契约、注册表与异步投递（Langfuse / OTLP） |
| `internal/requestlog` | 数据面请求日志插件契约（SQLite / Elasticsearch / CLS） |
| `internal/piimask` | 日志与回调中的 PII 掩码；可逆令牌化辅助 |
| `internal/tokenvault` | 可逆令牌化的「令牌 → 原文」映射存储 |
| `internal/imagex` | 发送上游前的内联图片兼容性规整 |
| `internal/jsonx` | JSON 字段区间级改写工具 |
| `internal/client` | `aigatectl` 使用的统一 HTTP 客户端 |
| `internal/version` | 构建期版本信息（版本号、commit、构建时间），供 `-version`、`/version` 与 aigatectl 使用 |
| `internal/webui` | 托管嵌入的 WebUI 静态资源与 `/ui/` SPA 回退 |

## 编码约定

- **每个 `.go` 文件都以 13 行 Tencent Apache-2.0 头注释开头**（新建文件必须照抄，885/885 现有文件均如此）：

```go
//
//
// Tencent is pleased to support the open source community by making Tencent Cloud AIGate available.
//
// Copyright (C) 2026 Tencent.
// All rights reserved.
//
// If you have downloaded a copy of the Tencent Cloud AIGate source code from Tencent,
// please note that Tencent Cloud AIGate source code is licensed under the Apache 2.0 License,
// A copy of the Apache 2.0 License is included in this file.
//
//
```

- **注释与文档用中文**（包注释、行内注释、`docs/*.zh-CN.md`）；**对外 API 的错误文案用英文**（`httpx.WriteError` 的内容）。
- 每个 internal 包有 `// Package xxx ...` 包注释说明职责与边界；`cmd/aigate` 用 Go 惯例的 `// Command aigate ...`。
- 错误判定用 `errors.Is` / `errors.As`，包装用 `fmt.Errorf("...: %w", err)`；`errors.New` 用于哨兵值。
- 日志用 `log/slog` + `key, value` 结构化字段，不拼字符串。
- 导入路径统一 `aigate/internal/...`（模块名 `aigate`）。
- 公开 API / 配置变化要同步 `docs/API.md`、`docs/API.zh-CN.md`、`docs/openapi.yaml`（已覆盖全部路由）、对应 `docs/deploy.md` / `docs/deploy.zh-CN.md` 配置项与 `CHANGELOG.md`。
- **新功能或 API 调整时，必须同步更新 `aigatectl`（`internal/cli`）以支持对应 API**：控制面新增/改动的路由要在 `internal/cli` 补上对应命令（或调整既有命令的方法、路径、参数），并同步 `docs/CLI.md` / `docs/CLI.zh-CN.md` 的命令总表；`internal/cli/openapi_test.go` 会以 `docs/openapi.yaml` 为准逐条断言 1:1 覆盖，漏改会失败。

## 测试约定

- 黑盒测试放在独立包 `xxx_test`，HTTP 层经该包 `Register` + `httptest` 走真实 HTTP，只依赖导出接口；需要断内部实现时才用同包白盒测试，通常以 `_internal_test.go` 命名（如 `errors_internal_test.go`；例外：`internal/provider/ssrf_test.go` 与 `internal/event/*_test.go` 是同包白盒）。
- 共享夹具通常放 `testing_test.go`（`admin`/`auth`/`model`/`proxy`/`quota`/`userapi`：`newTestStore` / `newTestServer`，临时 SQLite 文件库 + `t.TempDir()` + `t.Cleanup`）。
- 端到端冒烟放 `test/e2e`：以外部黑盒方式驱动构建出的二进制，进程内起 httptest mock 上游并直连数据库断言落库；带 `e2e` build tag，`make test` 不会执行，通过 `test/e2e/run.sh` 驱动。`make test-e2e` 默认走 SQLite（临时库，网关启动时 AutoMigrate，跑完删除）；`make test-e2e-mysql` 走 MySQL（默认起一次性 `mysql:8.0` 容器，重置 `aigate_e2e` 库并导入 `sql/init.sql`；需已安装 Docker，宿主机没有 `mysql` 客户端时自动 `docker exec` 进容器执行 SQL；设置 `AIGATE_E2E_MYSQL_USE_EXISTING=1` 可复用已有实例）。
- 行为变更应带测试；配额、SSRF、密钥生命周期、Anthropic 转换等安全相关路径改动尤其需要。

## 数据库 schema

- SQLite：启动时 `store.AutoMigrate()` 自动建表（仅本地开发）。
- MySQL：**不自动迁移**，生产与 MySQL e2e（`make test-e2e-mysql`）都导入 `sql/init.sql`；SQLite e2e 走 AutoMigrate。改 GORM 模型时必须同步改 `sql/init.sql`——它是全新安装的单一事实源。
- 数据库 schema 更新时，必须同步更新 `docs/er-diagram.md`。

## 安全红线

- 不提交真实 API key、token、客户数据或内部端点（见 `CONTRIBUTING.md`、`SECURITY.md`）。
- 密钥类字段只在写入时加密（`internal/crypto`）、读接口只返回掩码或 `prefix`，明文 token 仅在创建/rotate 的响应中返回一次。
- 出站请求必须经 SSRF 防护（URL 校验、拨号时重解析、重定向校验）；私网/回环默认拒绝，显式 `-allow-private-upstreams=true` 才放行（`-dev` 下默认放行）；永久拒绝集（云元数据、link-local、未指定、多播、TEST-NET 等）在任何配置下都拦截。
- 非开发模式（未传 `-dev`）必须配置 `AIGATE_MASTER_KEY`/`-master-key`，否则拒绝启动（`-dev` 仅放宽开发默认：缺主密钥时明文落库并告警）；密文为 `enc:v2:<key-id>:<base64(nonce‖ciphertext)>`（旧 `enc:v1:` 继续可读），换钥用 `-previous-master-key` 双密钥窗口，移除旧密钥前须清理 tokenvault 旧条目。

## 版本发布

`internal/version/version.go` 的 `Version` 与 `CHANGELOG.md` 同步递增；CHANGELOG 遵循 Keep a Changelog + SemVer，v0.x 内保持 API/配置向后兼容。
