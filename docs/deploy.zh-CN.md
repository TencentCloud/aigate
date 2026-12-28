# 部署

[English](deploy.md) | [简体中文](deploy.zh-CN.md)

本文档说明如何运行 Tencent Cloud AIGate、完整的配置项参考、密钥加密、Docker 镜像、上游
SSRF 策略以及日常运维要点。项目概览见 [README](../README.zh-CN.md)。

网关是单二进制（内置 `/ui/` 管理台）。它需要一个数据库（本地用 SQLite，生产用 MySQL），以及到
其转发目标模型端点的网络连通性（如配置了 webhook，还需要到投递接收端的连通性）。

## 本地：SQLite

SQLite 用于本地开发与体验。它是单写数据库，无法以多副本方式部署。

```bash
make run
```

`make run` 会构建 `bin/aigate`，并以开发模式（`-dev`）基于 SQLite 文件启动：

```bash
bin/aigate -db-type sqlite -db-dsn aigate.db -init-admin-token dev-admin-token -dev
```

`-dev` 仅用于本地体验：它只放宽两项默认值——允许缺主密钥（明文存储 + 启动告警），且
`-allow-private-upstreams` 默认 `true`。`dev-admin-token` 是 `make run` 传入的本地开发
token，不是生产默认凭据；不传 `-init-admin-token` 时网关会自动生成管理员 token 并打印一次。

走 SQLite 时，网关在启动阶段自动建表，无需任何 schema 步骤。`make build` 单独产出
二进制，`make test` 运行单测。执行 `bin/aigate -version` 会在不触碰数据库的情况下
打印版本号、commit、构建时间与 Go 版本。

## 生产：MySQL

本地体验之外的场景一律使用 MySQL。Schema 由外部显式管理：网关**不会**对 MySQL
做自动迁移，因此必须先导入 `sql/init.sql`。

```bash
# 1) 建库
mysql -h 127.0.0.1 -P 3306 -u root \
  -e "CREATE DATABASE aigate DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;"

# 2) 导入 schema
mysql -h 127.0.0.1 -P 3306 -u root aigate < sql/init.sql
```

`sql/init.sql` 会创建全部表（共 49 张：`users`、`user_sessions`、`ai_model`、`api_keys`、
`llm_usage_logs`、`quota_buckets`、`quota_reservations`、`quota_reservation_items`、
`usage_outbox`、`daily_usage_summaries`、`daily_usage_models`、`daily_usage_keys`、
`daily_usage_users`、`daily_usage_groups`、`daily_usage_agents`、`daily_usage_errors`、`user_groups`、`user_group_admins`、
`user_project_admins`、`settings`、`credentials`、`webhooks`、`webhook_deliveries`、`response_states`、`ai_model_prices`、
`ai_model_price_rates`、`ai_model_price_corrections`、`billing_calendar`、`currency_rates`、`ai_model_targets`、
`api_key_service_models`、`api_key_model_rate_limits`、`mcp_servers`、`api_key_mcp_servers`、`mcp_tool_calls`、
`agents`、`api_key_agents`、`agent_calls`、`guardrails`、`guardrail_bindings`、`guardrail_runs`、`agent_context_policies`、
`admin_audit_logs`、`quota_soft_alerts`、`quota_requests`、`notifications`、`agent_ua_samples`、`finops_alert_overrides`、`finops_alert_states`），
并写入单例 `settings` 行，作为全局默认值的承载。
`ai_model` 一张表同时承载上下游模型行，由 `model_type` 区分（`up` 上游部署、`down` 公开下游名），
协议列为 `protocol_type`（`up` 行存 JSON 字符串数组，`down` 行为空串）；`ai_model_targets` 是路由关联边（`router_id` 必须是
`down` 行，`upstream_id` 可以是 `up` 或 `down` 行），`api_key_service_models` 是密钥可见性（列
`model_id`）；`api_key_model_rate_limits` 是密钥 × 下游模型的限流配置；
`ai_model_price_rates` 是价目扩展费率行、`ai_model_price_corrections` 是价目纠错审计。三张 `mcp_*` 是 MCP 网关的服务器注册表、密钥级授权与
工具调用审计（见 [docs/mcp.zh-CN.md](mcp.zh-CN.md)）；三张 Agent 网关表（`agents`、`api_key_agents`、
`agent_calls`）分别是其登记表、密钥级授权与调用审计；三张 `guardrail*` 是护栏引擎的配置、
绑定与运行审计（见 [docs/guardrail.zh-CN.md](guardrail.zh-CN.md)）。
`quota_buckets`、`quota_reservations`、`quota_reservation_items` 与 `usage_outbox` 是持久配额
预占账本与用量派生投影 outbox（见「用量必须入账与配额硬上限」）；`llm_usage_logs.usage_id`
是记账幂等键。`quota_requests` / `quota_soft_alerts` 承载配额提额申请与软预算去重，
`notifications` 承载通知/SMTP，`agent_ua_samples` 为观察到的 User-Agent 样本，`user_sessions`
为 WebUI 登录会话，`user_project_admins` 为项目管理员 RBAC，`finops_alert_overrides` /
`finops_alert_states` 为 FinOps 告警覆盖与去重状态。

然后用 DSN 启动网关。DSN 采用 `go-sql-driver/mysql` 格式，且必须保留
`parseTime=True`：

```bash
bin/aigate \
  -db-type mysql \
  -db-dsn 'user:password@tcp(127.0.0.1:3306)/aigate?charset=utf8mb4&parseTime=True&loc=Local' \
  -timezone Asia/Shanghai \
  -init-admin-token '<引导管理员 token>' \
  -master-key '<64 hex 或 base64 主密钥>'
```

DSN 结构为 `user:password@tcp(host:port)/database?params`。请保留 `parseTime=True`
以保证时间列正确扫描，并设置 `charset=utf8mb4`。

schema 变更需在 GORM 模型与 `sql/init.sql` 两处同步（`init.sql` 是全新安装的单一
事实源）：直接修改 `sql/init.sql`。**0.3.0 不提供从 0.2.x 的就地升级**：既有
MySQL 实例（0.2.x 及更早）请先备份，再按新的 `sql/init.sql` 重新初始化并重新创建业务数据
（模型、路由、密钥、价格等）；旧库无法原地推导合并后的 `ai_model` 表、软删除列、限流表与纳元化列。
SQLite 开发库由启动时 AutoMigrate 重建（删除旧数据库文件）。0.3.0 相对 0.2.x 仅支持全新安装：截至
0.3.0 的增量脚本（含仅适用于 pre-0.3.0 实例的 `sql/20261216-rate-limit.sql`）不得对 0.3.0
schema 执行。增量升级脚本见 `CHANGELOG.md` 的 0.3.0 → Database migration 段；用更新后的
`sql/init.sql` 全新安装的实例已包含所有列与表。
0.4.0 变更的增量脚本记录在 `CHANGELOG.md`（0.4.0 → Breaking 与 0.4.0 → Database migration）：
例如 `sql/20261226-quota-accounting.sql` 增加 `llm_usage_logs.usage_id` 与四张配额/outbox 表，
`sql/20261227-finops.sql` 增加 FinOps 设置列与表。用更新后的 `sql/init.sql` 全新安装的实例
已包含这些结构，不得再执行这些脚本。

## 配置项

每项配置都同时提供命令行 flag 与 `AIGATE_*` 环境变量，优先级为：
**flag > 环境变量 > 默认值**。配置在启动阶段校验；非法取值（未知 `db-type`、非法
`timezone`、`usage-buffer < 1`、`webhook-buffer < 1`、保留天数超出 `0`..`36500`
（`webhook-delivery-retention-days`、`response-retention-days`、`mcp-call-retention-days`、
`agent-call-retention-days`、`guardrail-run-retention-days` 或 `notification-retention-days`）、
`max-request-body-mb` 超出 `1`..`1024`、`response-background-timeout` 非正数、`redis-url` 非法、`quota-exceeded-status` 非
429/403、`quota-fail-open` 非布尔值、`addr`/`db-dsn` 为空、`request-log`/`callback` 为空或其配置对象/路径非法（含 `-alert-config`）、主密钥格式错误、未传 `-dev` 时缺主密钥、只配 `-previous-master-key` 而无 `-master-key`、`-migrate-encrypt` 未配主密钥）会让进程直接退出，而不是静默兜底。

| Flag | 环境变量 | 默认值 | 校验 / 说明 |
|------|----------|--------|-------------|
| `-addr` | `AIGATE_ADDR` | `:8080` | 监听地址，不能为空。 |
| `-db-type` | `AIGATE_DB_TYPE` | `sqlite` | 取值 `sqlite` 或 `mysql`。 |
| `-db-dsn` | `AIGATE_DB_DSN` | `aigate.db` | SQLite 文件路径或 MySQL DSN，不能为空。 |
| `-dev` | `AIGATE_DEV` | `false` | 开发模式。只放宽两项默认值：允许缺主密钥（明文存储 + 启动告警），`-allow-private-upstreams` 默认 `true`；其余一律严格，显式 flag/环境变量仍优先。不要用于生产。 |
| `-timezone` | `AIGATE_TIMEZONE` | `Asia/Shanghai` | IANA 名称，用于配额窗口与日聚合标签；必须可加载。 |
| `-usage-buffer` | `AIGATE_USAGE_BUFFER` | `256` | 已废弃（no-op），仅为向后兼容保留。仍会解析并校验 >= 1；用量已改为同步记账，不再使用该队列。 |
| `-webhook-buffer` | `AIGATE_WEBHOOK_BUFFER` | `256` | webhook 事件投递队列容量，须 >= 1；非法取值在启动阶段直接拒绝，不做静默归一。 |
| `-webhook-delivery-retention-days` | `AIGATE_WEBHOOK_DELIVERY_RETENTION_DAYS` | `7` | `webhook_deliveries` 记录的保留天数（`0` = 永久保留）；投递器启动时清理一次、此后每小时清理过期记录；须 >= 0 且 <= 36500。 |
| `-allow-response-storage` | `AIGATE_ALLOW_RESPONSE_STORAGE` | `true` | 站点级 Responses 存储开关。为 `false` 时全部请求按 `store:false` 处理，`store` / `previous_response_id` / `conversation` / `background` 一律返回 `400`（显式 `store:true` 明确拒绝，不静默改写）。 |
| `-response-retention-days` | `AIGATE_RESPONSE_RETENTION_DAYS` | `7` | `response_states` 记录的保留天数（`0` = 永久保留）；网关启动时清理一次、此后每小时清理过期记录；须 >= 0 且 <= 36500。 |
| `-response-background-timeout` | `AIGATE_RESPONSE_BACKGROUND_TIMEOUT` | `30m` | `background:true` 任务的总时长上限；超时或进程重启遗留的行被置为 `failed`；须为正数。 |
| `-max-request-body-mb` | `AIGATE_MAX_REQUEST_BODY_MB` | `200` | 数据面（`/v1/*`）请求体上限（MiB，1–1024）。默认 200 MiB 已覆盖 Codex 等每轮携带完整历史与截图的 Agent 客户端；管理面与用户面固定 1 MiB。 |
| `-quota-exceeded-status` | `AIGATE_QUOTA_EXCEEDED_STATUS` | `429` | 仅支持 `429` 或 `403`；配额校验拒绝请求时使用的状态码。 |
| `-quota-fail-open` | `AIGATE_QUOTA_FAIL_OPEN` | `false` | 配额预占基础设施失败（如数据库错误）时默认 fail-closed 返回 `503`；置 `true` 时仅告警并放行请求（不保留预占）。配额超限仍照常拒绝。须为布尔值。 |
| `-redis-url` | `AIGATE_REDIS_URL` | （空） | 限流与路由运行态（在途、延迟、健康冷却）共用的 Redis 连接串：`redis://` 或 `rediss://`（如 `redis://user:pass@host:6379/0`）。为空则用进程内限流器且路由指标仅在单实例生效，**只对单实例有效**；生产多副本**必须**配置 Redis，否则各副本各算各的、各自按本实例状态路由。非法 URL 拒绝启动（`invalid redis-url: ...`）；启动时 Ping 失败只告警。见「限流」与「路由运行态指标」。 |
| `-init-admin-token` | `AIGATE_INIT_ADMIN_TOKEN` | （空） | 引导管理员 token；为空表示「自动生成并打印一次」。 |
| `-allow-private-upstreams` | `AIGATE_ALLOW_PRIVATE_UPSTREAMS` | `false`（`-dev` 下 `true`） | 是否放行私网/回环上游。未传 `-dev` 时默认 `false`（拒绝）；显式写 `true` 或使用 `-dev` 才放行。显式 flag/环境变量始终优先于模式默认。见「上游 SSRF 策略」。 |
| `-master-key` | `AIGATE_MASTER_KEY` | （空） | AES-256-GCM 主密钥：64 位 hex 或 base64（解码后 32 字节）。**未传 `-dev` 时为必填**：两者皆无时进程拒绝启动。`-dev` 下为空则禁用加密（明文存储 + 启动告警）。见「密钥加密」。 |
| `-previous-master-key` | `AIGATE_PREVIOUS_MASTER_KEY` | （空） | 轮换窗口期的旧主密钥。需同时配置 `-master-key` 且必须与之不同。配置后启动即后台轮换三列密文为当前密钥；清完旧 tokenvault 条目后才能移除。见「密钥加密」。 |
| `-migrate-encrypt` | — | `false` | 一次性启动开关：加密存量明文密钥行后退出（不起服务）。需同时配置 `-master-key`。见「密钥加密」。 |
| `-request-log` | `AIGATE_REQUEST_LOG` | `none` | 请求日志实现：`none`（默认，关闭）、`sqlite`、`es` 或 `cls`；未知名字在启动阶段拒绝。启用后注册 `GET /admin/request-logs` 与 `GET /admin/request-logs/{id}`。 |
| `-request-log-config` | `AIGATE_REQUEST_LOG_CONFIG` | （空） | 内联 JSON 对象，原样交给请求日志插件；非空时必须是合法 JSON 对象。 |
| `-request-log-config-file` | `AIGATE_REQUEST_LOG_CONFIG_FILE` | （空） | JSON 配置文件路径，优先于 `-request-log-config`；**后端凭据（ES 或 CLS）请放这里**，不要放内联 flag 或命令行。 |
| `-callback` | `AIGATE_CALLBACK` | `none` | 日志回调实现：`none`（默认，关闭）、`langfuse` 或 `langfuse_otel`；未知名字在启动阶段拒绝。 |
| `-callback-config` | `AIGATE_CALLBACK_CONFIG` | （空） | 内联 JSON 对象，原样交给回调插件；非空时必须是合法 JSON 对象。 |
| `-callback-config-file` | `AIGATE_CALLBACK_CONFIG_FILE` | （空） | JSON 配置文件路径，优先于 `-callback-config`；**Langfuse 凭据请放这里**。 |
| `-mcp-call-retention-days` | `AIGATE_MCP_CALL_RETENTION_DAYS` | `30` | `mcp_tool_calls` 审计行的保留天数（`0` = 永久保留）；启动时清理一次、此后每小时清理；须 >= 0 且 <= 36500。 |
| `-agent-call-retention-days` | `AIGATE_AGENT_CALL_RETENTION_DAYS` | `30` | `agent_calls` 审计行的保留天数（`0` = 永久保留）；启动时清理一次、此后每小时清理；须 >= 0 且 <= 36500。 |
| `-guardrail-run-retention-days` | `AIGATE_GUARDRAIL_RUN_RETENTION_DAYS` | `0` | `guardrail_runs` 运行记录的保留天数（`0` = 永久保留）；启动时清理一次、此后每小时清理；须 >= 0 且 <= 36500。 |
| `-notification-retention-days` | `AIGATE_NOTIFICATION_RETENTION_DAYS` | `90` | `notifications` 记录的保留天数（`0` = 永久保留）；通知服务启动时清理一次、此后每小时清理；须 >= 0 且 <= 36500。 |

请求日志插件**默认关闭**；核心存储 schema 未变，启用**不需要 SQL 迁移**。实现专属配置
（含 ES/CLS 凭据）放在 `-request-log-config-file` 指向的 JSON 里，避免凭据出现在进程命令行，
见 [docs/request-log.zh-CN.md](request-log.zh-CN.md)。

启用 `-request-log=es`（`timeout` 默认 `5s`）或 `-request-log=cls`（`timeout` 默认 `10s`）时，
**网关启动之前**对应后端必须可达、索引必须可用或可创建：`Init` 在启动时探测/创建索引，
失败即拒绝启动。而运行期故障只产生告警，绝不阻塞数据面。

日志回调同样**默认关闭**（`-callback=none`），启用 `-callback=langfuse` 时按请求向 Langfuse
异步投递 trace/generation，配置说明（含凭据文件、覆盖范围与限制）见
[docs/log-callback.zh-CN.md](log-callback.zh-CN.md)。自建的 Langfuse v4 `events_only` 部署
（如 docker-compose 部署）请改用 `-callback=langfuse_otel`（OTLP 端点）：旧摄取端点在此类部署
下只接受 score，返回 207 且每条事件 400，trace/generation 全被拒；两个实现配置键相同，凭据
文件同一份即可。

`-init-admin-token` 只在尚不存在管理员时生效。若管理员已存在，该 flag 被忽略并记
一条日志。token 以哈希入库，明文不落库。

`-version`（或 `--version`）会在任何配置/数据库动作之前打印多行构建信息
（`Tencent Cloud AIGate <版本号>`、`commit`、`dirty`、`build time`、`go version`）并退出；
它不接受其它 flag。同样的数据在运行时由 `GET /version` 提供（见 `API.zh-CN.md`），
额外包含 `started_at` 与 `features`（例如 `features.request_logs`，表示可选能力是否启用）。

各字段的取值方式：

- `version` 由构建期注入。`make build` 使用 `git describe --tags --always --dirty`，
  因此本地构建可能是 `v0.1.0-59-g6d75021-dirty` 而不是裸的 `v0.1.0`；Docker 镜像取
  `--build-arg VERSION=...`（CI 传 tag 名）。两种形式都不是严格 SemVer，不要按
  SemVer 解析 `version`；判断工作区是否有未提交改动请看独立的 `dirty` 字段。
- `commit` / `build_time` 未注入时取自 Go 工具链写入的 VCS 元数据。
- `dirty` 只对直接在工作区构建出的二进制有意义。Docker 与 CI 构建复制的是干净树，
  恒为 `false`。

## 限流

限流只覆盖三个推理入口：`POST /v1/chat/completions`、`POST /v1/messages` 与
`POST /v1/responses`。`/v1/decisions`、`/v1/systemone`、路由策略的内部决策调用、MCP 面与
`GET /v1/models` **不接入**限流。

**窗口与桶。** 每个桶都是固定 **60 秒**窗口，由 TTL 驱动；走 Redis 时桶 key 以
`aigate:rl:` 为前缀。窗口起点是该桶在本窗口的**首次写入**：首次 `INCRBY` 时用 `PEXPIRE`
设置 60 秒 TTL，`PTTL` 给出剩余窗口（用于 `Retry-After`），key 过期即开启下一个窗口。
Lua 脚本刻意**不调用** Redis `TIME`，因此不存在多实例时钟漂移，也便于用 miniredis
`FastForward` 推进 TTL 驱动窗口。固定窗口允许边界处的瞬时突发（相邻两个窗口合计最多约为
上限的两倍），这是固定窗口的固有行为，属预期。三组桶互不混用、各自独立检查：

1. 密钥整体 —— `api_keys.rpm_limit` / `tpm_limit`。
2. 密钥 × 下游服务模型 —— `api_key_model_rate_limits`，管理面密钥接口以 `model_rpm_limit` /
   `model_tpm_limit` 映射暴露，键为下游 `down` 行的 `ai_model.name`。
3. 上游供应商模型 —— 选中 `up` 行的 `ai_model.rpm_limit` / `tpm_limit`，按实际选中的
   `provider_model_id` 计数。

`0` = 不限（所有字段缺省为 0）。RPM 每请求只记一次、不退桶；TPM 在准入时预留「输入估算 +
输出预留」（缺省 `1024` token，且不超过最小生效 TPM 上限），请求结束时按真实用量结算
（多退少补）。占用后提前返回的路径全额退回预留。上游供应商模型桶在每次尝试上都会累加，即使
其配置的上限为 `0`（`0` 只关闭拒绝，不关闭计数），因此 `usage-based` 与策略限额预过滤能读到
真实用量。

**Redis 与 fail-open。** `-redis-url` 为空时使用进程内限流器，并记告警
`redis is not configured; rate limits are enforced per instance only`；多副本部署必须配置
`redis://` / `rediss://` 才能共享计数与路由运行态。非法 URL 拒绝启动（`invalid redis-url: ...`），启动时
Ping 失败只产生告警。运行期 Redis 命令出错按 fail-open 处理：记 `slog.Warn` 并放行本次请求，
**不会**自动切换到进程内计数（避免多副本下计数口径漂移）。桶 key 不含配置、上限实时查库，
因此改上限即时生效；删除或停用密钥/模型无需清理桶，靠 60 秒 TTL 自然过期。

**拒绝与路由。** 限流**恒为** `429` 并带 `Retry-After`（秒，≥ 1），与
`-quota-exceeded-status` 无关（后者只作用于用量配额）。chat/responses 用 OpenAI 风格错误体，
`/v1/messages` 用 Anthropic `rate_limit_error` 信封；文案为
`Key rate limit exceeded (rpm|tpm)`、`Key model rate limit exceeded (rpm|tpm)` 与
`Upstream model rate limit exceeded`。不回 `X-RateLimit-*` 响应头，也不新增 webhook 事件。
上游桶满时跳到候选链的下一个候选；全部已满且未发起任何尝试 → `429`（仅熔断跳过仍为 `502`，
一旦发起过尝试则既有失败语义不变）。`background: true` 的 Responses 在创建 queued 行之前
先预留主上游（满 → `429`，不建行）。

## 用量必须入账与配额硬上限

用量记账与硬预算走同步数据库账本：

- **成功终态之前必先入账。** 请求的 `llm_usage_logs` 行（含计价结果）及其配额预占的结算
  在同一个数据库事务内提交，之后才向客户端发出成功终态。流式响应由尾帧门缓存最后一个
  SSE 事件直到记账事务成功；非流式响应在提交后才写成功响应体；后台 Responses 在提交后
  才置 `completed`。记账失败时非流式返回 `503`、流式绝不发出成功终态、后台任务标记为
  失败。没有本地落盘兜底：数据库不可用期间在途请求以错误终态结束，预占由租约到期回收。
- **硬预算在准入时预占。** 每条硬规则（Org `global`、模型日配额、分组祖先链、
  用户/项目、密钥；token 与 cost 两种计量）按
  `已入账 + 在途预占 + 本次估算 <= 上限` 判定，判定与写入在锁住对应 `quota_buckets`
  行的事务内完成。桶行不存计数：已入账用量由 `llm_usage_logs` 求和，在途预占只算
  `active` 且 `expires_at > now` 的预占（过期租约自动不再计入）。对话类入口
  （`/v1/chat/completions`、`/v1/messages`、`/v1/responses`、`/v1/decisions`、
  `/v1/systemone`）的估算为输入估算加上按请求 `max_tokens`（缺省 `1024`）的输出预留；
  embeddings、images、rerank 只预留输入。估算**不按限额封顶**。实际用量超过估算时，
  结算差额会把已入账用量一次性推过上限——这是估算偏差，不是并发超卖。cost 规则按本地
  价目估算平台纳元；缺价目/币种/汇率的任何情形都 fail-closed。
- **默认 fail-closed。** 解析配额规则或汇总已入账用量时的数据库读取失败、cost 估算拿不到
  可用平台金额（缺价目/币种/汇率）、桶事务失败、死锁重试耗尽、预占/结算/记账事务失败都会
  拒绝请求（基础设施失败 `503`；配额超限仍沿用 `-quota-exceeded-status` 与既有文案/
  Retry-After）。`-quota-fail-open`（默认 `false`）显式打开后，配额基础设施失败退回旧行为：
  仅告警并放行且不预占；此时不保证不超卖。软预算告警与读取/展示接口不受开关影响。历史
  遗留或外部直接写入的畸形配额规则 JSON 沿用既有「视为未配置（跳过）」语义，不按
  fail-closed 报错；API 写入会校验规则 JSON，正常不会产生这类数据。
- **派生投影异步。** 记账事务同时插入一条 `usage_outbox`；后台 worker 在同一事务内完成
  派生投影（User-Agent 样本、维度日表、旧日汇总）并把该行置 `done`。失败按指数退避重试，
  达最大次数后置 `dead` 并保留 `last_error`，可经 `POST /admin/usage/outbox/retry` 重驱动。
  投影失败绝不回滚账本行。`-usage-buffer` 已废弃为 no-op：仍解析且须 `>= 1`，用量不再走
  队列。若价目纠错命中记账行的 outbox 仍为 `pending` / `dead`，同一事务改写该 outbox 载荷中的
  成本与计费时段，不再直接改日汇总与派生日表，由 worker 据此投影修正后的金额一次；outbox 为
  `done`（或没有 outbox 行）的行则仍由纠错直接更新日汇总与派生日表。
- **对账。** `GET /admin/usage/reconciliation` 返回账本计数/合计、未定价（`price_id = 0`）
  行数、预占状态计数与一致性异常、在途金额与估算超出、outbox 的 pending/dead 计数与死信
  样本（CLI：`aigatectl usage reconciliation` / `aigatectl usage outbox-retry`）。算不出的
  金额仍会入账、绝不丢行：无生效价目或计价失败时两个金额都为 0 且 `price_id = 0`（计入
  未定价行数）；只缺汇率时保留模型币种金额、仅平台金额为 0（该类行仍可能保留非零
  `price_id`）。网关仍不等同于上游账单。
- **记账时间取准入时刻。** `llm_usage_logs.created_at` 固定为请求准入时刻（不是完成
  时刻），配额窗口归属、峰谷计费时段与日聚合归属都以它为准；跨零点请求归属准入那一日。
  窗口键在准入时定下并随预占明细保存，结算不重新计算。

租约、重试与清理常量默认值（代码内常量，不提供 flag）：

- 预占租约 TTL `2m`，在途请求由心跳按 TTL/3（约 `40s`）续租；准入/退回/结算事务对
  死锁、锁等待、序列化冲突最多重试 `3` 次（含初次），仍失败按 fail-closed 处理；
- outbox worker：轮询 `1s`、批大小 `50`、抢占租约 `1m`、退避基准 `5s`、指数封顶 `5m`
  （`min(5s * 2^(attempts-1), 5m)`）、最大尝试 `10` 次、维护周期 `1m`；`quota_buckets`、
  终态预占（`settled`/`released`/`expired`）与 `done` outbox 行保留 `7d`；`dead` 行保留
  到被重驱动。

行为边界：

- 规则与限额每次准入都从账本重新解析。窗口内启用规则或调低限额后，已入账的历史用量立即
  计入，新的准入立即按新限额判定。
- **规则变更不追溯在途请求。** 启用/调低瞬间仍在途、准入时没有该桶预占的请求，结算时
  仍会把用量写入账本，可能让该桶在变更瞬间一次性超出上限，随后新准入被拦下；对账报表
  会体现「已入账超过限额」。若需零偏差，请在无在途请求的窗口边界变更规则。
- 估算偏差（实际用量高于估算）同样只进入对账报表（`overshoot_count` /
  `overshoot_total`），不做事后拒绝。
- 租约到期极端情形：数据库长时间不可用可能让在途请求租约过期且心跳续租失败，而请求仍在
  继续；恢复后其结算照常入账，同窗口其他准入可能一次性超卖。对账报表可观察到超期的
  active 预占（`active_overdue`），后台维护会把它改写为 `expired`。
- **多实例部署必须共享同一 MySQL 并保持主机时钟同步。** 跨实例正确性依赖 MySQL 在
  `quota_buckets` 上的行锁与共享账本表；Redis 不参与记账与配额准入。时间戳与窗口键来自
  各实例本地时钟，时钟不同步会破坏跨实例预期。SQLite 仅支持单实例。

## 路由运行态指标

运行态感知的路由策略除了限流桶之外，还会读取每个上游的路由状态：在途尝试、最近的 TTFT/总延迟
样本与健康冷却。每次上游尝试运行期间都会增加在途数（10 分钟租约；Redis key TTL 20 分钟），每个
模型最多保留最近 50 条 TTFT 与总延迟样本（样本 key 保留 1 小时，每次写入刷新）；延迟只在成功
尝试上记录。可用性失败——连接/传输错误、可重试 5xx 响应、流式已开始后中断——计入失败；非可重试
4xx、429 与客户端取消记中性。60 秒窗口内 3 次失败会为该上游打开 30 秒冷却；一次成功会清除失败
计数与冷却。策略运行前统一剔除处于冷却的候选；若全部候选都在冷却，则保留全部（fail-open）。策略
的 RPM/TPM 预过滤把每个候选当前窗口的用量加上与强制阶段相同的 TPM 预留量（输入估算 + 输出预留，
按最小生效 TPM 上限封顶）与候选上限比较，因此预过滤与 `429` 的判定口径一致。

配置 `-redis-url` 后，在途、延迟与健康状态存放在 Redis 的 `aigate:route:` key 前缀下，由所有
副本共享，并与限流使用同一 client。指标读写有超时上限（快照 200 ms、结束 500 ms）；任何 Redis
命令错误均 fail-open——指标返回空/零值，绝不让请求失败——并触发 5 秒命令冷却，期间指标命令跳过
Redis（错误告警限频为每 10 秒一次）。`-redis-url` 为空时，在途、延迟与健康状态只在单实例内
生效，与进程内限流器一致。

## 指标与告警

`GET /metrics` 以 Prometheus 文本格式暴露 9 个 `aigate_` 指标（请求、耗时、在途、token、成本、
上游尝试/延迟、告警状态与触发次数），外加 Go 运行时与进程采集器。指标与标签清单见
[API.zh-CN.md](API.zh-CN.md) 第 8 节，两个集群级规则示例见
[prometheus-alert-rules.yaml](prometheus-alert-rules.yaml)。

**抓取与访问。** 默认 `GET /metrics` 需要管理员访问令牌（`auth.RequireAdmin`）；`aigatectl metrics`
使用该令牌并原样打印响应体。仅当抓取来源可信时才设置 `-metrics-public=true` /
`AIGATE_METRICS_PUBLIC=true`：把网关绑定到私网接口，或在入口 / 网络策略上限制 `/metrics` 的源地址。
**不要把免鉴权的 `/metrics` 暴露到公网**——模型名与流量模式会在这里可见。该端点始终只报告
**本实例**的计数器；集群级汇总交给 Prometheus。

**单实例（`-redis-url` 为空）。** 阈值评估器只使用进程内滑动窗口；不发送任何 Redis 命令，
启动日志会记录单实例模式。`error_rate`、`latency`、`slow_request` 与 `upstream_failure_rate`
都在本地评估，每条规则各有冷却状态机。`/metrics` 无需额外配置。

**多 Pod（配置了 `-redis-url`）。** 数据面观测仍保留在进程内（原子计数，请求路径无 I/O）。
每个评估 tick，各实例把自己的窗口增量发布到 `aigate:alert:` 前缀下（带短 TTL），读取所有实例的
增量并累加为**集群级窗口**，因此分散在多个 Pod 的 5% 错误率仍会触发，而单个 Pod 的抖动不会被
报成全站故障。规则级可重入锁（Lua：`GET == instance` 则续期，否则 `SET NX EX`；TTL 为该规则的
`cooldown`）选出一个实例执行状态机、翻转 `aigate_alert_state`、递增 `aigate_alerts_triggered_total`
并发出告警事件；持锁者每次评估都可重入并续期 TTL，因此恢复与后续事故不会被冻结整个冷却周期，
而其它实例在 TTL 到期前仍被排除。其它实例只记 `slog.Debug`。Publish、Fleet 或选主失败时
fail-open，回落到本地窗口评估并记 `slog.Warn`（Publish 失败会完全跳过 Fleet 读取）；数据面不会
接触 Redis 状态。使用与限流、路由运行态相同的 `redis://` / `rediss://` URL。

**规则与事件。** `-alert-config` 接收内联 JSON 对象，`-alert-config-file` 接收文件路径（文件优先，
与 request-log 配置的优先级一致）；两者都为空时使用默认规则集。负数或零阈值、过短/过长或为零的
窗口、未知 `kind`、重复规则名与非法时长都会拒绝启动。触发或恢复经现有签名 webhook 通道投递
`alert.triggered` / `alert.resolved`，载荷只含结构化的 `rule`、`kind`、`value`、`threshold`、
`window`、`model`、`instance`、`triggered_at` 字段——不含凭据、请求体或用户标识。通过
`/admin/webhooks` 的 `event_types` 订阅，并在 `/admin/webhooks/{id}/deliveries` 查看投递记录。

包含全部字段与四条默认规则的可复制文件是 [alert-rules.example.json](alert-rules.example.json)
（严格 JSON，因此字段说明放在这里而不是文件注释里）。同一内容的 `-alert-config` 内联值如下：

```json
{
  "rules": [
    {"name": "error_rate", "kind": "error_rate", "threshold": 0.05, "window": "5m", "min_samples": 20, "cooldown": "10m", "model": "", "provider_model": ""},
    {"name": "latency", "kind": "latency", "threshold": 10, "window": "5m", "min_samples": 20, "cooldown": "10m", "model": "", "provider_model": ""},
    {"name": "upstream_failure_rate", "kind": "upstream_failure_rate", "threshold": 0.10, "window": "5m", "min_samples": 20, "cooldown": "10m", "model": "", "provider_model": ""},
    {"name": "slow_request", "kind": "slow_request", "threshold": 30, "cooldown": "5m", "model": "", "provider_model": ""}
  ]
}
```

| 字段 | 类型 | 含义 |
|-------|------|---------|
| `name` | string | 唯一且非空的规则名；同时作为 `rule` 标签与事件字段。 |
| `kind` | string | `error_rate`、`latency`、`upstream_failure_rate` 或 `slow_request`。 |
| `threshold` | number | 必填且为正。`error_rate` / `upstream_failure_rate` 是**比例**（如 `0.05` = 5%）；`latency`（P99）/ `slow_request`（单请求）是**秒**。 |
| `window` | string | 窗口类规则固定为 `5m`（更短或更长会在启动阶段被拒绝，绝不会静默按 5m 数据评估）；`slow_request` **不允许**设置。 |
| `min_samples` | integer | 可选，`>= 0`；窗口规则触发所需的最小样本数；`slow_request` **不允许**设置。 |
| `cooldown` | string | 必填且为正的时长（`time.ParseDuration`，如 `10m`）；同时作为选主锁 TTL。 |
| `model` / `provider_model` | string | 必须为空：本版本不支持按模型过滤，非空值会以 `model filter is not supported` 拒绝启动。 |

四条默认规则（两个 flag 都为空时使用）：`error_rate` 阈值 `0.05`（5%）、`latency` 阈值 `10`
（秒，P99）、`upstream_failure_rate` 阈值 `0.10`（10%），均为 `window: 5m`、
`cooldown: 10m`、`min_samples: 20`；另有 `slow_request` 阈值 `30`（秒），`cooldown: 5m`，
无 `window` / `min_samples`。

要完全关闭内置告警，可显式传入空数组（空的 `-alert-config` 字符串会回退到默认值）：

```bash
aigate -alert-config '{"rules":[]}'
aigate -alert-config-file empty-rules.json   # {"rules":[]}
```

告警只按全站 5m 窗口评估；按模型过滤的规则字段（`model` / `provider_model`）不受支持，这样的
配置会在启动时以 `model filter is not supported` 被拒绝。`slow_request` 在请求路径上用原子标志
检测，但事件由 10s 评估 tick 在同样的选主之后发出：单实例/正常情况下投递最多滞后一个 tick；
集群模式下若该规则的选主锁仍被持有，命中会本地保留，并在锁释放后的第一个 tick 被发出——不会
丢失，但延迟可能更长。

## 邮件通知（SMTP）

通知（阈值告警与 FinOps 成本告警的触发/恢复事件）按收件人逐行存入 `notifications` 表。
配置了 SMTP 时，同一条通知还会镜像发到收件人的账号邮箱；邮件投递异步且带重试，发送失败
不影响站内通知。未配置 SMTP 时站内通知照常工作，只是不发邮件。

SMTP 在管理后台 **设置 → 邮件通知** 中配置（或通过 `PUT /admin/settings`，见
`docs/API.zh-CN.md` §3.7）。配置存于数据库 settings 行，所以修改**无需重启**即对后续邮件
生效——每次发送都会读取最新配置。`POST /admin/settings/test-email` 会用当前已保存配置立即
发送一封测试邮件。

- 字段：`smtp_host`、`smtp_port`、`smtp_username`、`smtp_password`（只写，落库加密）、
  `smtp_from`、`smtp_security`（`none` / `starttls` / `tls`，默认 `starttls`，始终校验证书）、
  `public_base_url`（邮件里拼绝对链接的站点地址前缀）。
- 保存时对「当前配置 + 本次字段」合并后的生效配置整体校验；非法值返回 `400` 且不写库。
  `smtp_host` 为空表示停用邮件通道。
- **SMTP 同样受 SSRF 策略约束。** SMTP 连接与其他出站请求一致走 SSRF 防护拨号。私网/回环
  SMTP 中继默认被拒绝；显式 `-allow-private-upstreams=true`（或 `-dev` 下的默认 `true`）才
  放行。未放开时私网/回环 SMTP 主机在拨号时被拒绝：邮件记录为失败，站内通知不受影响。
  请使用可达的公网 SMTP 中继，或对内网中继显式放开本开关。

## 密钥加密

有三列存放密钥：`credentials.secrets_json`（上游凭据，每个上游 `ai_model` 行以
`credential_id` 引用一个）、`webhooks.secret` 与 `settings.smtp_password`（SMTP 密码，只写，
接口永不回显）。模型行本身不带密钥。三列适用同一策略。

| 状态 | 行为 |
|------|------|
| 未配置主密钥、未传 `-dev` | 进程拒绝启动：`master key is required unless -dev is set: pass -master-key or AIGATE_MASTER_KEY, or use -dev`。 |
| 未配置主密钥、已传 `-dev` | 明文存储。启动时输出告警：`AIGATE_MASTER_KEY is not configured: credential secrets and upstream api keys will be stored in plaintext...`。 |
| 已配置主密钥 | 新写入以 AES-256-GCM 加密，落库形态为 `enc:v2:<key-id>:<base64(nonce‖ciphertext)>`；读取与转发时透明解密为明文发给上游。 |
| 主密钥非法 | 进程拒绝启动并给出原因。 |

**密文格式。** `key-id` 为主密钥原始 32 字节做 SHA-256 后取前 8 字节的 16 位小写 hex。
`v2` 密文按 `key-id` 匹配密钥解密——当前密钥，或轮换窗口内的旧密钥。历史
`enc:v1:<base64(nonce‖ciphertext)>` 继续可读：它不带 key id，网关依次用当前密钥、旧密钥尝试。
两种前缀都不带的值按明文处理。

**主密钥格式。** 必须解码为恰好 32 字节，形态为 64 位 hex 或 base64（标准或 URL-safe、
带或不带填充均可）。可用如下方式生成：

```bash
openssl rand -hex 32
```

**「配置后新写入加密」。** 开启 `-master-key` 只改变*新增与更新*值的写入方式，**不会**
改写已明文落库的存量行。过渡期转发不受影响：读取端把不带 `enc:v1:`/`enc:v2:` 前缀的值
一律按明文处理（带前缀的则解密）。要把存量行就地加密，执行一次性迁移：

```bash
# 加密存量明文密钥行后退出（不会启动服务）
bin/aigate -db-type mysql \
  -db-dsn '<DSN>' \
  -master-key '<主密钥>' \
  -migrate-encrypt
```

迁移会输出一行汇总：

```text
encryption migration finished: migrated=<n> skipped=<n> failed=<n>
```

- `migrated` —— 本次被加密的明文行数。
- `skipped` —— 已是密文（任意密钥的 `enc:v1:` 或 `enc:v2:`）或为空而被跳过的行数。该迁移
  不做换钥；换钥请用下方轮换流程。
- `failed` —— 加密失败的行数；迁移不会因单行失败而中断，请查看日志。

迁移是**幂等**的：重复执行会跳过已加密行，不会二次加密。它要求已配置主密钥；未配置
时会报错退出：`-migrate-encrypt requires a master key`。

**在线换钥。** 把新密钥配为 `-master-key`，旧密钥配为 `-previous-master-key`（或
`AIGATE_MASTER_KEY` / `AIGATE_PREVIOUS_MASTER_KEY`）。旧密钥要求同时有当前密钥且必须与
当前密钥不同（格式相同）；非法或相同的一对会拒绝启动。两者都配置后，启动即在后台对
`credentials.secrets_json`、`webhooks.secret` 与 `settings.smtp_password` 执行轮换；每个
副本都会跑。行从 `enc:v1:` 或旧密钥 `enc:v2:` 通过条件更新改写为当前密钥 `enc:v2:`，不会
覆盖并发写入，多副本并发安全。结果计数：

- `migrated` —— 已改写为当前密钥 `enc:v2:` 的行。
- `skipped` —— 已是当前密钥密文、明文，或因并发改写而条件更新未命中的行。空行不会被
  轮换扫描。
- `unrecoverable` —— 已封存但用当前或旧密钥都解不开的行（未知 `key-id` 或密文损坏）。
  逐行记日志（含表名与行 ID，绝不记录值）后永久跳过、不重试；处置方式是找回能解密该行的
  密钥，或重新录入该条凭据 / webhook 密钥 / SMTP 密码。移除 `-previous-master-key` 前必须
  处理这些行。
- `failed` —— 单行更新失败或扫描失败，按每分钟重试，直到成功或进程停机。

轮换完成会输出日志
`master key rotation finished: remove -previous-master-key only after clearing old tokenvault entries (see docs/deploy)`，
带 `migrated`、`skipped`、`unrecoverable` 计数；`unrecoverable > 0` 时追加 `WARN`。未配置
旧密钥时不启动后台轮换（`enc:v1:` 仍可读）。

**移除旧密钥前先清理 tokenvault 旧条目。** Guardrail `tokenize` 的映射由主密钥加密，**不在**
DB 轮换范围内。使用 Redis 时位于 `aigate:pii:` 前缀下；未使用 Redis 时在进程内，重启即清空。
双密钥窗口内这些旧条目仍可读；在旧条目仍在时移除 `-previous-master-key` 会使它们无法解密：
只要某个 scope 内有一条条目无法解密，该 scope 的 `Snapshot` 就会失败，整个 scope 的还原都
降级为掩码（包括该 scope 内新写入的当前密钥令牌），直到旧条目被清理；新写入仍然成功。请在
维护窗口清理 `aigate:pii:*` key（或确认已过期）后再移除旧密钥。

> **务必备份并妥善保管主密钥。** 没有密钥托管或找回路径：主密钥一旦丢失，所有密文都
> 无法解密、上游调用会失败。请放入密钥管理服务，不要写进仓库或数据库。换钥需按上述方式
> 同时配置新旧密钥；步骤见「升级到 0.4.0 与主密钥轮换」。

## Docker

仓库提供多阶段 `Dockerfile`：先构建静态二进制（关闭 CGO；SQLite 使用纯 Go 驱动），
再拷贝到极简的 `alpine` 运行镜像，以非 root 用户（UID/GID 65532）运行。

```bash
docker build -t aigate .
```

发布镜像打 `0.4.0` 标签（`ghcr.io/tencentcloud/aigate:0.4.0`）。

用 SQLite（默认）运行。默认 DSN 为 `/data/aigate.db`，镜像已为非 root 用户预建可写的
`/data`，因此把宿主目录挂载到该处以持久化数据：

```bash
docker run -d --name aigate \
  -p 8080:8080 \
  -v "$PWD/gateway-data:/data" \
  -e AIGATE_MASTER_KEY='<64 hex 或 base64 主密钥>' \
  aigate
```

`AIGATE_MASTER_KEY` 是必填项：不传时容器启动即退出（`master key is required unless -dev is set...`），
不要在生产的容器上加 `-dev`。首次启动且尚无管理员时，网关会自动生成管理员 token 并在 stdout
**只打印一次**——用 `docker logs aigate` 查看；也可用 `AIGATE_INIT_ADMIN_TOKEN` 指定自己的 token。

说明：

- **端口** —— 镜像暴露 `8080`，按需发布（`-p 8080:8080`）。
- **数据目录** —— SQLite 默认落在容器工作目录下的 `/data/aigate.db`。把 volume 挂到
  `/data` 才能跨重启保留数据库；不挂载则容器重启即丢失全部数据。
- **主密钥** —— 必须传 `-e AIGATE_MASTER_KEY=…`；见「密钥加密」。
- **管理员 token** —— `AIGATE_INIT_ADMIN_TOKEN` 可选。为空时首次启动自动生成并打印一次
  （见上）；服务端只存哈希。
- **健康检查** —— 镜像声明了 `HEALTHCHECK`，每 30s 通过 `wget` 调用 `GET /healthz`，
  超时 3s、启动期 5s。`docker ps` 会显示 `healthy`/`unhealthy`；健康响应为
  `{"status":"ok"}`。
- **MySQL** —— 覆盖启动命令以指向外部数据库：
  `docker run ... aigate -db-type mysql -db-dsn '<DSN>' -master-key '<主密钥>'`。

**Docker Compose。** 仓库的 `docker-compose.yml` 使用
`ghcr.io/tencentcloud/aigate:0.4.0`，并从环境读取 `AIGATE_MASTER_KEY`；未设置时
`docker compose up` 会直接报错。compose 不传 `-dev`，且 `AIGATE_INIT_ADMIN_TOKEN` 没有默认值：
为空时首次启动自动生成管理员 token 并打印一次到容器日志（`docker compose logs aigate`）。

## 上游 SSRF 策略

发往上游模型端点与 webhook 接收端的出站请求都会经过 SSRF 防护，覆盖三个点位：
请求前的 URL 校验、拨号时的地址校验（会重新解析 DNS）、以及每一个重定向目标的校验。

日志回调的 Langfuse 出口不在此策略内：目标由运维配置的 `host` 决定，使用标准库
HTTP 客户端、不经过 SSRF 拨号器，也不受 `-allow-private-upstreams` 约束。

被拒绝的地址分两档：

1. **永久拒绝** —— 与配置无关、始终拒绝，因为放行它们不存在合法用途。包含云元数据
   地址（`169.254.169.254`、`100.100.100.200`、`fd00:ec2::254`）、link-local
   （`169.254.0.0/16`、`fe80::/10`）、未指定地址（`0.0.0.0`、`::`）、多播/广播、
   `0.0.0.0/8`、`192.0.0.0/24`、`240.0.0.0/4`，以及 TEST-NET 网段
   （`192.0.2.0/24`、`198.51.100.0/24`、`203.0.113.0/24`）。
2. **私网/回环档** —— 默认拒绝。仅显式设置 `-allow-private-upstreams=true`（或
   `AIGATE_ALLOW_PRIVATE_UPSTREAMS=true`）才放行，或使用 `-dev`（该模式下本开关默认
   `true`）。包含回环（`127.0.0.0/8`、`::1`）、RFC1918（`10/8`、`172.16/12`、`192.168/16`）、
   CGNAT（`100.64.0.0/10`）、`198.18.0.0/15`、ULA（`fc00::/7`）与
   `2001:db8::/32`。

生产（未传 `-dev`）下，私网与回环上游默认被拒绝，需要显式放开。启动安全自检会报告本开关
的生效值及其来源（显式 flag / 环境变量 / 模式默认）。要放行本机的 Ollama/vLLM、内网自建的
模型服务或本地 API 代理：

```bash
bin/aigate ... -allow-private-upstreams=true
# 或
AIGATE_ALLOW_PRIVATE_UPSTREAMS=true bin/aigate ...
```

本地开发可整体使用 `-dev` 同时放宽本开关与主密钥要求。未放开时，解析到私网或回环地址的
上游会被拒绝，报 `target address not allowed`。该开关只控制这一档；永久拒绝集（含云元数据
地址）在任何配置下都保持拦截。同一策略也作用于 webhook 投递（以及 SMTP）——内网接收端受
同一开关控制。

上游请求**不使用环境变量代理**（`HTTP_PROXY` / `HTTPS_PROXY`）：一旦走代理，拨号层
校验的将是代理地址而非真实目标，与「SSRF 全链硬化」冲突。需要代理出口时请使用透明
代理或专用 NAT。

## 运维要点

### 启动与优雅停机

收到 `SIGINT`/`SIGTERM` 后，网关先停止接受新请求，最多等待 10 秒让在途请求完成，随后
按 `srv.Shutdown` → MCP 网关 → Agent 审计写入器 → 请求日志 writer → 回调 Dispatcher
→ 告警与 FinOps 评估循环 → 通知服务 → 护栏 → 用量派生投影 worker → webhook 队列的顺序
排空；各阶段共用同一 10 秒预算，预算耗尽时未排空事件会丢失。`stopped` 日志给出四个
计数：`webhook_dropped` / `request_log_dropped` / `callback_dropped` / `mcp_dropped`
（回调计数只统计 `Submit` 侧丢弃）。没有用量丢弃计数：用量记账是同步的，要么在成功
终态前提交、要么让请求失败（见「用量必须入账与配额硬上限」）。派生日聚合经 outbox 异步
投影；webhook 投递仍是「尽力而为 + 重试」语义。

### 启动安全自检

初始管理员就绪后、HTTP 开始监听前，网关会输出一次结构化启动安全自检报告。它不阻断启动，
也绝不打印密钥材料或令牌。每项结论是一条 `security self-check` 结构化日志，带 `check`、
`warn` 与下表字段；末尾一条 `security self-check complete` 给出 `warnings` 条数。

| `check` | 字段 | 告警条件 |
|---------|------|----------|
| `mode` | `dev` | —（报告是否启用 `-dev`） |
| `encryption` | `enabled`、`key_id`、`previous_key_id`（配置了旧密钥时另有 `rotation`: `on-startup`） | 未启用加密（未配置时 `key_id` / `previous_key_id` 为空） |
| `ssrf` | `allow_private_upstreams`、`source`（`flag` / `env` / `default`） | 私网/回环上游被放行 |
| `admin_bootstrap` | `outcome`（`existing` / `configured` / `generated`；`generated` 时另有 `token`: `printed once`） | —（`generated` 表示 token 已在前述位置打印一次） |
| `secret_rows` | `table`、`column`、`plaintext`、`current_key`、`legacy_v1`、`unknown_key`（逐列一条；存在明文行时另有 `action`: `run -migrate-encrypt`） | 存在明文、历史 `enc:v1:` 或 `unknown_key` 行（任何非当前密钥封存的 `enc:v2:`，含轮换窗口内的旧密钥行）；或加密未启用却存在密文；扫描失败则输出一条带 `error` 的告警 |
| `risky_flags` | `metrics_public` | `-metrics-public=true` |

扫描的三列是 `credentials.secrets_json`、`webhooks.secret` 与 `settings.smtp_password`。生产中的
明文行只告警、不阻断启动：执行 `-migrate-encrypt` 或重新保存相关配置即可加密。`legacy_v1` 行在
封存它的密钥（当前或旧密钥）仍配置时可读，双密钥轮换会将其改写为当前密钥 `enc:v2:`。`unknown_key`
统计所有非当前密钥封存的 `enc:v2:` 行：轮换窗口内的旧密钥行包含在内，会由后台轮换改写；
只有真正未知 key-id 或损坏的密文无法解密，需要找回封存它的密钥或重新录入该配置。自检在
后台轮换启动之前执行，因此这些行会在该次启动告警。扫描失败只记一条告警，不阻断启动。

### 日志

日志为结构化输出，经 `log/slog` 写到 stderr。启动日志包含监听地址、DB 类型、时区，以及
启动安全自检报告（其中包含 SSRF 设置与未启用加密的告警）；`stopped` 日志包含上述四个丢弃
计数。请求链路中的失败（模型解析、上游错误、记账写入失败）与 webhook 投递失败都会连同
相关标识一起记录。

### 首次启动的管理员 token

当不存在管理员且 `-init-admin-token` 为空时，网关会生成一个 token 并**只打印一次**
到 stdout，前缀为 `initial admin token (shown once):`。服务端只存哈希，因此 token
丢失无法找回——请改为通过管理面 API 重新签发。重启网关不会重建或重新打印管理员。

### 请求限制

管理面与用户面请求体上限为 1 MiB；数据面 `/v1/*` 默认 200 MiB（`-max-request-body-mb`，1–1024）。
HTTP 服务使用 10 秒的请求头读取超时；上游调用使用 5 分钟超时；决策模型调用为 2 分钟，
流式 `/v1/messages` 与 `/v1/responses` 请求（以及 Gemini 流式）最长可运行 30 分钟。

### 健康检查

`GET /healthz` 返回 `{"status":"ok"}`，免鉴权，可用于存活探针。Docker 镜像即用它作为
`HEALTHCHECK`。

### webhook 投递

webhook 订阅位于 `/admin/webhooks`；每条投递最多尝试 **3 次**（两次尝试之间分别等待
1s 与 5s），单次超时 10 秒，最终记录为 `success` 或 `failed`。信封、请求头与签名口径
见 API 参考的「webhook 事件交付」附录。

排查投递请使用可查询的投递记录：

```bash
# 查看某订阅的近期投递（分页、按时间倒序）
curl -sS "http://127.0.0.1:8080/admin/webhooks/1/deliveries?page=1&page_size=50" \
  -H "Authorization: Bearer <ADMIN_TOKEN>"
```

每条记录带 `status`、`attempts`、`last_status` 与 `last_error`：接收端不可达时 `last_status`
为 0 且 `last_error` 为传输错误，接收端返回错误时 `last_status` 为 5xx。
由于投递是异步的，接收端缓慢或不可用不会影响数据面：事件队列（`-webhook-buffer`）满时
事件被丢弃并计数，而非阻塞调用方。

> **投递记录保留策略。** `webhook_deliveries` 行按 `-webhook-delivery-retention-days`
> （默认 `7`；`0` = 永久保留）清理：投递器启动时清理一次、此后每小时清理过期记录。
> 设为 `0` 可无限保留历史，请自行归档或删除旧的 `webhook_deliveries` 行。

## 构建与测试

```bash
make build      # 构建 bin/aigate
make test       # 单测
make vet        # go vet
make test-e2e       # 端到端冒烟（SQLite，无外部依赖）
make test-e2e-mysql # 同一套用例跑 MySQL（起 mysql:8.0 容器；需 Docker）
```

从源码构建需要 **Go 1.27+**（`go.mod` 声明 `go 1.27.0`）。`make build` 还会先构建内置 WebUI，
因此还需要 Node.js 与 pnpm（Dockerfile 使用 `node:22-alpine` 并固定 `pnpm@10.4.1`）。

`make test-e2e` 构建两个二进制，用 mock 上游驱动，后端是临时 SQLite 库（由网关启动时
AutoMigrate 建表，跑完删除）。`make test-e2e-mysql` 默认启动一次性 `mysql:8.0` 容器（需
Docker；宿主机没有 `mysql` 客户端时会自动 `docker exec` 进容器执行 SQL），重置专用
`aigate_e2e` 库、导入 `sql/init.sql` 后跑同一套用例；设置 `AIGATE_E2E_MYSQL_USE_EXISTING=1`
可改为复用已有 MySQL 实例。前置条件与环境变量覆盖见 `test/e2e/README.md`。

## 升级到 0.4.0 与主密钥轮换

本节只覆盖 0.4.0 的默认值、密文格式与主密钥切换，不替代 schema 升级工作：0.4.0 的 MySQL
schema 迁移仍以 `CHANGELOG.md` 的 0.4.0 Breaking 段与下方「仅 MySQL」各升级节为准（含
`protocol_type` 的 JSON 数组化变更——它不兼容旧的裸字符串行，升级时需按更新后的
`sql/init.sql` 重建）。SQLite 在启动时由 AutoMigrate 补齐 schema。

**0.3.0 与 0.4.0 副本不得混跑**：0.3.0 只识别 `enc:v1:`，会把 `enc:v2:` 当作明文，从而把
密文本身当凭据发给上游。必须一次性替换全部副本。

现有部署升级到 0.4.0 时，必须满足其一：

- 配置主密钥（`-master-key` 或 `AIGATE_MASTER_KEY`；0.3.0 当时配了主密钥就沿用那把，
  否则现在配置一把）；或
- 传 `-dev`（仅开发用途，绝不能用于生产部署）。

依赖私网/回环上游的部署还必须显式设置 `-allow-private-upstreams=true`（或
`AIGATE_ALLOW_PRIVATE_UPSTREAMS=true`），因为生产默认值已是 `false`。

### 从 0.3.0 升级到 0.4.0（沿用主密钥）

1. 停掉所有 0.3.0 副本。
2. 在 MySQL 上执行 0.4.0 所需的 schema 迁移——特别是
   `sql/20261223-remove-routing-scope.sql`、`sql/20261225-user-access-token.sql`、
   `sql/20261225-quota-unit.sql`、`sql/20261226-quota-accounting.sql` 与
   `sql/20261227-finops.sql`，以及 `CHANGELOG.md` 0.4.0 说明与下方「仅 MySQL」各节要求的
   其它脚本——并按更新后的 `sql/init.sql` 重建以处理 `protocol_type` 的 JSON 数组化变更。
   SQLite 在启动时由 AutoMigrate 补齐。
3. 所有副本用 0.3.0 当时的同一把主密钥启动 0.4.0，若它当时未配主密钥则现在配置一把（这一步
   不需要旧密钥）。
4. 确认启动自检报告显示加密已启用、`key_id` 符合预期，且告警符合你的意图；随后验证请求正常。

存量 `enc:v1:` 行仍可读（该行被更新时会重新加密为 `enc:v2:`，其余由双密钥轮换改写）。明文行
只告警；需要加密请执行 `-migrate-encrypt`。

### 主密钥在线轮换

所有副本都必须运行 0.4.0，且密钥环必须在所有副本上一起切换。

1. 在每个副本上把新密钥配为 `-master-key`、旧密钥配为 `-previous-master-key`（或
   `AIGATE_MASTER_KEY` / `AIGATE_PREVIOUS_MASTER_KEY`），然后所有副本一起重启。**密钥环必须
   在所有副本上一起切换**：仍停留在旧密钥环（`current=A` 且无旧密钥）的副本无法解密已被新
   密钥 B 重新封存的行。必须先让全部旧环副本退出服务，再让新环副本开始提供服务；不得逐个
   滚动切换密钥环。不要只给部分副本配旧密钥。
2. 网关会在后台轮换 `credentials.secrets_json`、`webhooks.secret` 与
   `settings.smtp_password`；更新是条件更新，多副本并发安全。在每个副本上等待
   `master key rotation finished: remove -previous-master-key only after clearing old tokenvault entries (see docs/deploy)`。
   `migrated` 与 `skipped` 属正常。若 `unrecoverable > 0`，这些行会记日志并永久跳过：找回
   能解密它们的密钥，或重新录入该条凭据 / webhook 密钥 / SMTP 密码，然后重启副本让轮换重跑
   （幂等）。`failed` 行与扫描错误会每分钟自动重试。
3. 在维护窗口清理旧密钥封存的 tokenvault 条目（Redis 的 `aigate:pii:` 前缀下），或确认已过期。
   未使用 Redis 时条目在进程内，重启网关即可清空。
4. 完成上述步骤后，才从所有副本移除 `-previous-master-key` 并重启。

旧 tokenvault 条目仍在时移除旧密钥会使这些条目无法解密：只要某个 scope 内有一条条目无法
解密，该 scope 的 `Snapshot` 就会失败，整个 scope 的还原都降级为掩码（包括该 scope 内新写入
的当前密钥令牌），直到旧条目被清理；新写入仍然成功。`-previous-master-key` 需要同时配置
`-master-key`，格式相同且必须不同；非法或相同的密钥会拒绝启动。再次换钥按同一流程执行。

## 历史版本：从 0.1.0 升级到 0.2.0（仅适用于 0.2.x；0.3.0 仅支持全新安装）

MySQL 部署**不会**自动迁移；SQLite 部署由 AutoMigrate 在启动时补齐。MySQL 请在启动新版本前
按下面顺序执行六个增量脚本。全新安装只导入 `sql/init.sql` 就够了；前四个脚本不可重复执行，
第二次会以 `Duplicate column name` 报错，这是刻意为之，避免静默漏建。**最后两个是例外**：
`sql/20261214-guardrails.sql` 与 `sql/20261214-mcp-gateway.sql` 只含
`CREATE TABLE IF NOT EXISTS`，可以重复执行。

```bash
mysql -u... -p dbname < sql/20261123-cost-billing.sql         # billing_mode 与价格/汇率表
mysql -u... -p dbname < sql/20261124-auto-routing.sql         # 路由规则与 auto 伪模型
mysql -u... -p dbname < sql/20261124-model-capabilities.sql   # context_window、max_output_tokens、supports_image、effort_levels
mysql -u... -p dbname < sql/20261130-model-compat-options.sql # compat_options（存量行回填为 '{}'）
mysql -u... -p dbname < sql/20261214-guardrails.sql          # 护栏三张表：guardrails / guardrail_bindings / guardrail_runs
mysql -u... -p dbname < sql/20261214-mcp-gateway.sql         # MCP 三张表：mcp_servers / api_key_mcp_servers / mcp_tool_calls
```

六个脚本都只加列/建表并回填新增列（其中 `sql/20261124-auto-routing.sql` 在旧自动路由配置启用时
会迁移出一条 `model_routers` 行）；它们不删除既有数据，可在线执行，但加列可能短暂锁表。
存量模型行为保持到有人在管理面配置新字段。Responses 有状态调用所需的 `response_states` 表在 SQLite 由
AutoMigrate 创建，MySQL 侧已包含在 `sql/init.sql` 中——比它更早的实例请先补导入该脚本。
MCP 面路由始终注册，没有单独开关；未登记任何上游服务器时列表为空。

**升级必须先执行 `sql/20261214-mcp-gateway.sql`。** 本版本的既有密钥管理
接口会读 `api_key_mcp_servers`：`dto.BuildKeyResponse` / `ListKeyResponses` 调
`ListMCPServers`，凭据删除调 `CountMCPCredentialRefs`。存量 MySQL 未执行
`sql/20261214-mcp-gateway.sql` 时，既有密钥 CRUD/列表与凭据删除接口会直接 500。
启动新二进制前请按顺序执行完六个脚本。

数据面请求体上限是启动参数而非表结构：`-max-request-body-mb` 默认 200，只作用于 `/v1/*`。

### 限流相关的 schema 升级（仅 pre-0.3.0）

> 历史说明：执行当时模型表还是 `provider_models` / `service_models`。在当前（合并为 `ai_model` 的）
> 版本上，唯一受支持的安装路径是全新导入 `sql/init.sql`（0.3.0 起的全新安装口径）；本脚本仅保留其
> 历史升级窗口。

`api_key_model_rate_limits` 与限流列随 **0.3.0** 发布（`sql/init.sql` 共 26 张表并已包含）。
`sql/20261216-rate-limit.sql` 仅适用于 0.3.0 之前创建
（pre-0.3.0 / 20261216 前）的 MySQL 实例，不得对 0.3.0 schema 执行；
**0.3.0 相对 0.2.x 仅支持全新安装**，请直接导入 `sql/init.sql`。

```bash
mysql -u... -p dbname < sql/20261216-rate-limit.sql     # （历史，仅 pre-0.3.0）api_keys / provider_models 的 rpm_limit + tpm_limit，以及 api_key_model_rate_limits 表
```

该脚本**仅用于升级、不可重复执行**（`ALTER TABLE ... ADD COLUMN` + `CREATE TABLE`），第二次执行
会以 `Duplicate column name` 报错，这是刻意为之。SQLite 由 AutoMigrate 补齐列与新表。
脚本只加列/建表、不改写已有行，因此未配置上限时（全部为 0 = 不限）数据面行为与之前一致。

### 自动服务模型 schema 升级（仅 MySQL；pre-0.3.0 模型 schema）

> 历史说明：本脚本面向 pre-0.3.0 模型 schema，当时的模型表是 `provider_models` 与 `service_models` /
> `service_model_targets`。0.3.0 版本已将它们合并为 `ai_model` + `ai_model_targets`；请在新库上全新
> 导入当前 `sql/init.sql`，不要执行这些增量脚本。

自动创建服务模型能力新增 `service_models.auto_key`（`CHAR(64) NULL`，唯一键
`uk_service_models_auto_key`）、`service_model_targets.auto_created`（`TINYINT(1) NOT NULL
DEFAULT 0`）与 `settings.auto_service_model_backfill_v1`（`TINYINT(1) NOT NULL DEFAULT 0`）。
MySQL 请在启动新二进制前执行一次新增的增量脚本：

```bash
mysql -u... -p dbname < sql/20261216-auto-service-model.sql # auto_key + uk_service_models_auto_key、目标边 auto_created、回填标记
```

这是适用于**尚未包含这些列的 pre-0.3.0 `sql/init.sql` 安装实例**的升级脚本。用更新后的
`sql/init.sql` 全新安装的实例已包含这三项，**不得**再执行该脚本。脚本仅用于升级、不可重复
执行（`ALTER TABLE ... ADD COLUMN` 与新增唯一索引）；第二次执行会以
`Duplicate column name` 报错，这是刻意为之。SQLite 由启动时 AutoMigrate 补齐列。脚本只加
列/索引、不改写已有行，因此升级前路由行为不变；新二进制首次启动时的一次性回填
（`settings.auto_service_model_backfill_v1`）会为每个既有 `(provider, model_id)` 模型组
创建一个服务模型、挂上 `auto_created=true` 关联边、名称冲突跳过并告警，然后置位回填标记。

### 用量 Dashboard 与 Agent schema 升级（仅 MySQL）

用量页 Dashboard 能力为 `llm_usage_logs` 增加 `endpoint` 列，并新增五张派生日聚合表
（`daily_usage_models`、`daily_usage_keys`、`daily_usage_users`、`daily_usage_groups`、
`daily_usage_errors`）及其索引。**MySQL 升级前请先执行 `sql/20261222-usage-dashboard.sql`**：

```bash
mysql -u... -p dbname < sql/20261222-usage-dashboard.sql # endpoint 列 + 五张日聚合表
```

Agent 维度为 `llm_usage_logs` 增加 `agent` 列并新增 `daily_usage_agents` 派生日聚合表。
**MySQL 升级前请在 Dashboard 脚本之后执行 `sql/20261222-usage-agent.sql`**（该脚本把
`agent` 列放在 `endpoint` 之后）：

```bash
mysql -u... -p dbname < sql/20261222-usage-agent.sql # agent 列 + daily_usage_agents 表
```

两份脚本的 `ALTER TABLE` 部分均仅用于升级且不可重复执行（第二次执行会以
`Duplicate column name` 报错，这是刻意的）；`CREATE TABLE IF NOT EXISTS` 部分可安全
重复执行。SQLite 由 AutoMigrate 在启动时补齐新列与新表。旧二进制兼容新增列（带默认值）。
历史用量不会回填到新表；跨升级日期的查询用 `coverage_start` 提示部分覆盖。

### 管理操作审计日志 schema 升级（仅 MySQL）

管理操作审计日志能力新增 `admin_audit_logs` 表（记录 `/admin/*` 写请求的仅追加审计行）。
**MySQL 升级前请先执行 `sql/20261222-admin-audit-log.sql`**：

```bash
mysql -u... -p dbname < sql/20261222-admin-audit-log.sql # admin_audit_logs 表
```

该脚本仅包含 `CREATE TABLE IF NOT EXISTS`，可安全重复执行，不改写任何存量行。SQLite 由
AutoMigrate 在启动时自动建表。

### Agent 网关 schema 升级（仅 MySQL）

A2A Agent 网关新增 `agents`、`api_key_agents` 与 `agent_calls` 三张表。
**MySQL 升级前请先执行 `sql/20261223-agent-gateway.sql`**：

```bash
mysql -u... -p dbname < sql/20261223-agent-gateway.sql # agents、api_key_agents、agent_calls 表
```

该脚本仅包含 `CREATE TABLE IF NOT EXISTS`，可安全重复执行，不改写任何存量行。SQLite 由
AutoMigrate 在启动时自动建表，旧二进制不会读写这些表。

### 分组层级 schema 升级（仅 MySQL）

分组层级新增 `user_groups.parent_group_id`（`0` = 根分组）及该列的普通索引
`idx_user_groups_parent_group_id`。**MySQL 升级前请先执行
`sql/20261224-group-hierarchy.sql`**：

```bash
mysql -u... -p dbname < sql/20261224-group-hierarchy.sql # parent_group_id 列 + idx_user_groups_parent_group_id 索引
```

该脚本仅包含 `ALTER TABLE ... ADD COLUMN` / `ADD KEY`，不可重复执行（第二次执行会报
`Duplicate column name` / `Duplicate key name`，这是刻意的）。SQLite 由 AutoMigrate 在
启动时补齐列与索引，旧二进制会忽略它们。

### 活跃下游服务模型 name_key 唯一约束 schema 升级（仅 MySQL）

活跃下游服务模型（`model_type='down'` 且未软删）的 `name_key` 新增数据库级唯一约束：
`ai_model` 增加生成列 `active_name_key`（仅活跃 down 行取 `name_key`，其余与已软删行为 `NULL`）
及唯一索引 `uk_ai_model_active_name_key`。**MySQL 升级前请先执行
`sql/20261224-service-model-name-key.sql`**：

```bash
mysql -u... -p dbname < sql/20261224-service-model-name-key.sql # active_name_key 生成列 + 唯一索引
```

执行前建议先跑脚本头部注释中的预检 SQL，确认不存在同名活跃 down 行；若存在重复，需先人工保留
一条并改名/软删其余行（同时迁移其路由边、密钥绑定、密钥级限流与 scope=model 护栏绑定），再执行
脚本。存在重复时单条 `ALTER TABLE` 会整体失败回滚，不会留下半迁移 schema。该脚本不可重复执行
（第二次会报 `Duplicate column name` / `Duplicate key name`，这是刻意的）。SQLite 由 AutoMigrate
在启动时补齐生成列与索引。

### 路由作用域、服务模型别名与分层路由 schema 升级（仅 MySQL）

本版本移除 `ai_model_targets.scope` / `scope_id`（唯一键收窄为
`router_id, upstream_id, deleted_at`），为下游模型全局别名新增 `ai_model.aliases`，并为分层
`decision` 路由新增 `ai_model_targets.tier`。**MySQL 请先停旧版本二进制，按以下顺序执行三个
脚本，再启动新版本**：

```bash
mysql -u... -p dbname < sql/20261223-remove-routing-scope.sql # 去重候选边、删 scope 列、重建唯一键
mysql -u... -p dbname < sql/20261223-service-model-alias.sql  # ai_model.aliases
mysql -u... -p dbname < sql/20261223-tiered-auto-routing.sql  # ai_model_targets.tier
```

`20261223-remove-routing-scope.sql` 会先按 `(router_id, upstream_id, deleted_at)` 分组去重
（每组保留 `priority` 最小、同值保留 `id` 最小的行），再按路由重排活跃边的 `priority`，避免
存量跨作用域重复边导致唯一键创建失败。数据清洗在事务内提交，schema 变更由单条
`ALTER TABLE` 原子完成，因此重跑失败不会留下半迁移 schema。三个脚本均不可重复执行（第二次
会因列/索引/键已缺失或已存在而失败，这是刻意的）。

### Agent 上下文提示词策略 schema 升级（仅 MySQL）

Agent 上下文提示词策略功能新增 `agent_context_policies` 表（每行一个规范化后的 agent 名，
`''` = 全局默认）。**MySQL 升级前请先执行 `sql/20261224-agent-context-prompts.sql`**：

```bash
mysql -u... -p dbname < sql/20261224-agent-context-prompts.sql # agent_context_policies 表
```

该脚本仅包含 `CREATE TABLE IF NOT EXISTS`，可安全重复执行；不会改写存量行。SQLite 由 AutoMigrate
在启动时补齐该表，旧二进制会忽略它。

### 部门管理员 RBAC schema 升级（仅 MySQL）

部门管理员 RBAC 新增 `user_group_admins` 表，并为 `users` 增加 `allowed_model_ids` 列，
为 `user_groups` 增加 `allowed_model_ids`、`allowed_model_ids_cap`、`member_token_quota_cap`、
`shared_token_quota_cap`、`rpm_limit_cap`、`tpm_limit_cap`、`max_parallel_requests_cap` 列。
**MySQL 升级前请先执行 `sql/20261224-group-admin-rbac.sql`**：

```bash
mysql -u... -p dbname < sql/20261224-group-admin-rbac.sql # user_group_admins 表 + 允许模型/上限列
```

`ALTER TABLE` 部分仅用于升级且不可重复执行（第二次执行会以 `Duplicate column name` 失败，
这是刻意的）；`CREATE TABLE IF NOT EXISTS` 部分可安全重复执行。存量行的新增文本列按类型
隐式默认值填充为空串，整型上限列填充为 `0`。SQLite 由 AutoMigrate 在启动时补齐列与表，
旧二进制会忽略它们。

### 项目管理员 RBAC schema 升级（仅 MySQL）

项目管理员 RBAC 新增 `user_project_admins` 表（每行一条项目管理员绑定）。**MySQL 升级前
请先执行 `sql/20261225-project-admin-rbac.sql`**：

```bash
mysql -u... -p dbname < sql/20261225-project-admin-rbac.sql # user_project_admins 表
```

脚本仅包含 `CREATE TABLE IF NOT EXISTS`，可安全重复执行；不会改写存量行。SQLite 由
AutoMigrate 在启动时补齐该表，旧二进制会忽略它。
### 用户访问 token 自助管理 schema 升级（仅 MySQL）

访问 token 自助管理移除 `users.api_token_prefix` 列，并把 `api_token_hash` 上的唯一索引
`uk_users_api_token_hash` 替换为普通索引 `idx_users_api_token_hash`（未生成 token 的用户
哈希为空串，唯一索引会让多个这样的用户冲突）。**MySQL 请先停旧版本二进制，执行
`sql/20261225-user-access-token.sql`，再启动新版本**：

```bash
mysql -u... -p dbname < sql/20261225-user-access-token.sql # 删除 api_token_prefix 列，唯一索引改为普通索引
```

`ALTER TABLE` 仅用于升级且不可重复执行（第二次执行会以 `Can't DROP ... check that
column/key exists` 失败，这是刻意的）。存量 `api_token_hash` 保留，已签发的 token 继续有效。
旧二进制依赖被删除的列与唯一索引，不能运行在迁移后的 schema 上。SQLite 由 AutoMigrate 在
启动时补齐；用更新后的 `sql/init.sql` 全新安装的实例已包含新 schema，不得执行该脚本。

### User-Agent 规范化规则 schema 升级（仅 MySQL）

User-Agent 规范化改为可配置：`settings` 新增 `agent_ua_rules` 列（`TEXT NOT NULL DEFAULT ('')`；
空串表示「尚未初始化」，`[]` 表示管理员显式清空规则）。**MySQL 启动新版本二进制前请先执行
`sql/20261225-agent-ua-rules.sql`**：

```bash
mysql -u... -p dbname < sql/20261225-agent-ua-rules.sql # settings.agent_ua_rules 列
```

`ALTER TABLE` 仅用于升级且不可重复执行（第二次会以 `Duplicate column name` 失败，这是刻意的）。
用更新后的 `sql/init.sql` 全新安装的实例已包含该列，不得执行该脚本。升级后首次启动时，引擎向
空列写入 9 条初始规则（旧内置识别规则）；存 `[]` 的行不会被重新写入。SQLite 由 AutoMigrate
在启动时补齐该列，旧二进制会忽略它。

### User-Agent 观察列表 schema 升级（仅 MySQL）

原始 User-Agent 观察列表新增 `agent_ua_samples` 表（原始 `User-Agent` 文本、请求次数、首次与
最近观察时间），最多保留 2000 个不同原文。**MySQL 启动新版本二进制前请先执行
`sql/20261225-agent-ua-samples.sql`**：

```bash
mysql -u... -p dbname < sql/20261225-agent-ua-samples.sql # agent_ua_samples 表
```

脚本仅包含 `CREATE TABLE IF NOT EXISTS`，可安全重复执行，不会改写存量行；`user_agent` 使用
`utf8mb4_bin` 排序规则，保证按字节精确、大小写敏感去重。用更新后的 `sql/init.sql` 全新安装的
实例已包含该表，不得执行该脚本；SQLite 由 AutoMigrate 在启动时补齐。样本只从新版本二进制启动
后的请求开始采集，历史请求不回填。

### 通知与 SMTP schema 升级（仅 MySQL）

通知与 SMTP 设置新增 `notifications` 表，并为 `settings` 增加 7 列（`smtp_host`、`smtp_port`、
`smtp_username`、`smtp_password`、`smtp_from`、`smtp_security`、`public_base_url`）。
**MySQL 升级前请先执行 `sql/20261225-notifications.sql`**：

```bash
mysql -u... -p dbname < sql/20261225-notifications.sql # notifications 表 + settings SMTP 列
```

脚本的 `CREATE TABLE IF NOT EXISTS` 可安全重复执行，但 `ALTER TABLE ... ADD COLUMN` 不可重复
执行（第二次会以 `Duplicate column name` 失败，这是刻意的）。SQLite 由 AutoMigrate 在启动时
补齐表与列；用更新后的 `sql/init.sql` 全新安装的实例已包含它们，不得执行该脚本。通过管理后台
配置的 SMTP 设置无需重启即生效（见「邮件通知（SMTP）」）。

### 其它 0.4.0 schema 升级脚本（仅 MySQL）

以下其余 0.4.0 schema 变更同样需要在 schema 早于它们的 MySQL 实例上执行对应脚本（详见
`CHANGELOG.md`）。请在启动新二进制前执行对应脚本。用更新后的 `sql/init.sql` 全新安装的实例
已包含全部结构，不得执行这些脚本；SQLite 在启动时由 AutoMigrate 补齐。仅含
`CREATE TABLE IF NOT EXISTS` 的脚本（`sql/20261225-quota-increase-request.sql`）可安全重复执行；
含 `ALTER TABLE` 的脚本仅用于升级，第二次执行会以 `Duplicate column name` / `Duplicate key name`
失败，这是刻意的。

```bash
mysql -u... -p dbname < sql/20261222-tenant-hierarchy-quota.sql # 用户/分组/全站限制 + quota_soft_alerts
mysql -u... -p dbname < sql/20261224-user-login.sql            # users email/password_hash + user_sessions
mysql -u... -p dbname < sql/20261225-quota-unit.sql            # settings.quota_unit
mysql -u... -p dbname < sql/20261225-user-profile.sql          # users display_name + active_username_key
mysql -u... -p dbname < sql/20261225-quota-increase-request.sql # quota_requests 表
mysql -u... -p dbname < sql/20261225-usage-turns.sql           # turn_key/turn_source/turn_id/request_id 列 + 索引
mysql -u... -p dbname < sql/20261226-agent-summary.sql         # agents 探测健康列 + agent_calls 索引
mysql -u... -p dbname < sql/20261226-mcp-summary.sql           # mcp_servers 探测健康列 + mcp_tool_calls 索引
mysql -u... -p dbname < sql/20261226-quota-accounting.sql      # usage_id + 配额/outbox 表
mysql -u... -p dbname < sql/20261227-finops.sql                # FinOps 设置列 + 告警覆盖/状态表
```
