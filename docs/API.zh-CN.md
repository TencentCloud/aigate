# API 参考

[English](API.md) | [简体中文](API.zh-CN.md)

Tencent Cloud AIGate 是自托管的 LLM API 网关。对外提供六个层面——数据面、管理面、用户面、MCP 面、A2A 面，以及一个免鉴权的健康检查；同一个二进制内还内置了 `/ui/` 管理控制台。

下文所有示例使用基础地址 `http://127.0.0.1:8080`。

## 1. 概览

### 层面与认证方式

| 层面 | 路径前缀 | 认证方式 | 凭据 |
|------|----------|----------|------|
| 数据面 | `/v1/*` | `Authorization: Bearer <token>`；`/v1/messages` 另接受 `x-api-key` | 数据面密钥（`sk-ag-…`） |
| 管理面 | `/admin/*` | `Authorization: Bearer <token>`；也接受 `aigate_session` Cookie（写操作需带 `X-CSRF-Token`） | `role=admin` 用户（全部路由）或 `role=group_admin` 用户（仅部门范围路由）的访问 token（`gk-…`） |
| 用户面 | `/api/user/*` | `Authorization: Bearer <token>`；也接受 `aigate_session` Cookie（写操作需带 `X-CSRF-Token`） | 任意启用用户的访问 token（`gk-…`） |
| 网页登录 | `/api/auth/*` | 登录无需鉴权；退出需会话 Cookie 与 `X-CSRF-Token` | 用户名或邮箱与密码 |
| MCP 面 | `/mcp/*` | `x-api-key`（优先）或 `Authorization: Bearer <token>` | 数据面密钥（`sk-ag-…`） |
| A2A 面 | `/a2a/*` | `x-api-key`（优先）或 `Authorization: Bearer <token>` | 数据面密钥（`sk-ag-…`） |
| 健康检查 | `/healthz` | 无 | — |
| 构建信息 | `/version` | 无 | — |
| Prometheus 指标 | `/metrics` | 默认 `Authorization: Bearer <token>`；`-metrics-public=true` 时为无 | `role=admin` 用户的访问 token（`gk-…`） |

`Authorization` 头的值必须以 `Bearer ` 开头（管理面对 scheme 大小写不敏感；数据面要求精确的 `Bearer ` 前缀）。token 两端的空白会被去除。不接受来自查询串或其他头的 token。`/v1/messages`、MCP 面与 A2A 面上若同时携带 `x-api-key` 与 `Authorization`，以 `x-api-key` 为准。

用户面上，`user`、`group_admin` 与 `project_admin` 角色 token 被强制作用于本人数据；`admin` 角色 token 可用 `?user_id=` 指定其他用户。`project_admin` token 还可通过 `?project_id=` 选择其已绑定的项目（见 §4.9）。

控制面路由（`/admin/*` 与 `/api/user/*`）同时接受 `POST /api/auth/login` 下发的 HttpOnly Cookie
`aigate_session`。请求同时携带 `Authorization` 头时只按 Bearer 认证，绝不回落 Cookie。Cookie 认证下的
`POST`/`PUT`/`PATCH`/`DELETE` 请求须在 `X-CSRF-Token` 头携带会话绑定的 token，缺失或不匹配返回
`403 invalid csrf token`。数据面、MCP 与 A2A 路由不接受该 Cookie。会话 24 小时过期；禁用或删除用户、
重置其密码会使已有会话失效（用户自助改密保留发起改密的那个会话）。

### 错误响应格式

除 Responses 端点外，各平面的错误响应形状一致，`code` 等于 HTTP 状态码：

```json
{
  "error": {
    "message": "invalid API key",
    "type": "error",
    "code": 401
  }
}
```

数据面的 Responses 端点（`/v1/responses` 及其三个生命周期端点）使用官方 OpenAI Error
结构：`message` 与 `type` 为字符串，`param` 与 `code` 恒存在且为 `string | null`
（不会输出数字状态码）。网关自身产生的错误按状态码回退 `type`（401 为
`authentication_error`、403 为 `permission_error`、429 为 `rate_limit_error`、5xx 为
`server_error`，其余为 `invalid_request_error`）；`param` / `code` 缺省为 `null`
（护栏错误保留自己的 `type` 与扩展元数据）：

```json
{
  "error": {
    "message": "invalid input",
    "type": "invalid_request_error",
    "param": null,
    "code": null
  }
}
```

`/v1/messages` 使用 Anthropic 错误信封（见该端点）。

错误体可选的还会在 `error` 内必填键之外带补充键：`/v1/responses` 的护栏拒绝额外给出
`guardrail_name`、`guardrail_kind`、`stage`、`categories`；配额拒绝额外给出 `unit`
（`token` 或 `cost`），金额口径再给出 `currency` —— 见 §3.10。

### 管理员 token 引导

启动时网关确保至少存在一个 `role=admin` 用户：

| 情形 | 行为 |
|------|------|
| 已存在任一管理员 | 不创建任何用户。若指定了 `-init-admin-token`，该参数被忽略并输出一条日志。 |
| 无管理员，且指定 `-init-admin-token <TOKEN>` | 以该 token 创建用户 `admin`。 |
| 无管理员，且未指定 token | 自动生成一个 token，并**向 stdout 打印一次**：`initial admin token (shown once): gk-…` |

### token 与密钥安全语义

| 规则 | 说明 |
|------|------|
| 存储 | 明文永不落库：用户访问 token 只持久化 SHA-256 哈希；数据面密钥另保留展示前缀。 |
| 一次性展示 | 用户访问 token 仅由 `POST /api/user/token` 返回一次；数据面密钥仅在创建与 rotate 时返回一次。任何列表/详情接口都不会回显。 |
| 上游凭据 | 只存于 `credentials.secrets_json`，`ai_model.credential_id`（上游行，`model_type='up'`）引用它；明文在任何响应中都不出现（见 §3.2）。模型行本身不带密钥。 |
| 凭据密钥 | 凭据中的密钥值在每次读取时都以掩码返回（见 §3.2），明文绝不回显。 |
| webhook secret | webhook 的 secret 只写不读回：读侧恒返回掩码（见 §3.8）。 |
| rotate | `POST /api/user/token` 替换用户访问 token 的哈希；密钥 rotate 替换密钥哈希与展示前缀。旧凭据立即失效。 |
| 回显控制 | 除创建/重新生成响应外，`token` 字段经 `omitempty` 省略。 |

### 请求体限制

- 数据面（`/v1/*`）请求体默认上限为 **200 MiB**，可用 `-max-request-body-mb`（`AIGATE_MAX_REQUEST_BODY_MB`，1–1024）调整；管理面与用户面仍为 1 MiB。超限**直接拒绝、不做截断**：数据面返回 `413`，管理面与用户面返回 `400`，文案均为 `request body too large`。
- 写接口要求 JSON 对象请求体；空请求体返回 `400`：数据面文案为 `invalid json body`，管理面与用户面附带解析器原因（如 `invalid json body: EOF`）。
- MCP 面（`/mcp*`）单独由 MCP SDK 限 **8 MiB**（`MaxRequestBodyBytes`），不受 `httpx` 的 1 MiB 约束；`tools/call` 的 arguments 可能是大段文本。
- A2A 面（`POST /a2a/{name}`）单独将 JSON-RPC 请求体限为 **8 MiB**。

## 2. 数据面

### POST /v1/chat/completions

把 OpenAI 风格的对话补全请求转发给密钥绑定命中的上游模型。流式与非流式均支持。转发协议
按入口从上游模型的 `protocol_types` 中选择：包含 `openai-completions` 时直接透传，否则按
`openai-responses` > `anthropic-messages` > `openai-completions` 选择一个目标协议并转换
（例如 `anthropic-messages` 上游会与 Anthropic Messages API 互相转换）。

**认证：** `Authorization: Bearer sk-ag-…`

**请求字段**

请求体是一个 OpenAI Chat Completions 对象。网关只读取并改写下列字段，其余字段原样转发。

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `model` | string | **是** | 目标模型。必须非空，且解析到该密钥绑定的下游服务模型（`model_type='down'` 行的 `ai_model.name_key` 或全局别名）（见解析规则）。 |
| `stream` | bool | 否 | 为 `true` 时走 SSE 流式。 |
| `max_tokens` | integer | 否 | 当密钥 `max_tokens` 上限 `> 0` 时被截断至该上限。 |
| `max_completion_tokens` | integer | 否 | 同样受上限截断。 |
| 其他任意字段 | — | 否 | 原样转发。 |

**网关改写（转发前）**

| 改写 | 规则 |
|------|------|
| 模型名替换 | body 中的 `model` 被替换为解析命中的上游 `model_id`（保留原始大小写）。客户端原值绝不原样转发。 |
| `max_tokens` 上限 | 仅在密钥 `max_tokens > 0` 时生效。若存在 `max_tokens` 与 `max_completion_tokens` 则一并封顶；若**两者都不存在**，则按上限注入 `max_tokens`。上限 `<= 0` 时 body 不做改动。模型级 `max_output_tokens` 是能力声明，从不压制请求。 |
| 参数归一化 | 对 OpenAI 类型上游，GPT-5+ 与 o 系列模型使用 `max_completion_tokens` 而非 `max_tokens`（其余模型相反）。 |
| 流式 | `stream: true` 时，OpenAI 类型上游还会收到 `stream: true` 与 `stream_options.include_usage: true`。 |
| 自定义请求头 | 见下文「自定义请求头透传」。 |

**模型解析规则**

请求给出的是**下游服务模型**名（`model_type='down'` 的 `ai_model` 行），不是上游行。解析先按下游名的
`name_key`（`name` 小写、去空白、`/` `:` 归一为 `-`）精确匹配；未命中时再按同一归一化口径匹配
某条未软删下游模型的全局别名（`aliases`，见 §3.11）。大小写与 `/`/`:`/`-` 差异都被归一吸收，
规范名优先，命中别名与直接使用规范名完全等价，**没有** `provider/model_id` 前缀消歧。

| 客户端 `model` | 结果 |
|----------------|------|
| 缺失或空串 | `400 model is required`。没有默认（primary）模型。 |
| 命中一个**已绑定**且启用的下游服务模型，且其候选集非空 | 由该下游名的路由策略（`routing_strategy` / `routing_strategy_args`）选出候选上游并转发。实际选中的上游见 `X-AIGate-Routed-Model`。 |
| 没有该 `name_key` 或归一化别名的下游服务模型（未知或已停用） | `400 unknown model`。 |
| 下游名存在，但该密钥未绑定它 | `400 model not allowed for this key`。 |
| 已绑定，但候选集为空（全部上游停用/不可用） | `400 no available upstream model for this model`。 |

密钥绑定之后还有白名单校验：目标服务模型必须属于该密钥的有效成员白名单，即密钥属主的
`users.allowed_model_ids` 与有效分组白名单（沿活跃祖先链从根到叶取
`user_groups.allowed_model_ids_cap` ∩ `user_groups.allowed_model_ids`）的交集。任一层为空
表示不限制；所有层都为空时允许全部启用的服务模型。属主与分组取自密钥的
`api_keys.user_id` 与 `api_keys.group_id` 快照。白名单外的模型同样返回
`400 model not allowed for this key`；`GET /v1/models` 也会省略白名单外的模型。

下游服务模型从 `ai_model_targets` 关联边取**候选集**：取该下游名的全部启用候选边；由下游名的 `routing_strategy` /
`routing_strategy_args` 选出候选（内置策略：`decision`、`llm`、`keyword`、`simple-shuffle`、
`least-busy`、`latency-based`、`usage-based`、`cost-based`，见 §3.11）。并列与策略出错时按
`(priority, upstream_id)` 排序取首个候选。优先级只是排序提示，不是硬性分组，
多个上游可以同优先级。候选集同时就是 fallback 链：上游重试用尽失败且选中上游的
`compat_options.fallback` 为 `on` 时，按 `(priority, upstream_id)` 尝试下一个候选；递归链上则先按最深一层的其余候选顺延，再逐层向外。

一条候选边可以指向 `up` 行（直接转发目标），**也可以指向另一条 `down` 行**（递归路由）：该
`down` 候选按它自己的路由策略与候选边再解析一次；所有入口族（chat / decision / embedding / image / rerank）都允许 down 候选，仅叶子 `up` 行按入口协议族过滤。递归口径：当前路径上重复出现某个 router 时
返回 `400 routing loop detected`；相对请求的下游名嵌套**超过 4 层**（more than 4 nested
levels）时返回 `400 routing depth limit exceeded`。递归跳转同样使用该 `down` 候选的全部启用候选边；
密钥仍必须绑定**请求的**
服务模型（否则 `model not allowed for this key`）。fallback 链走到 `down` 候选时同样递归解析。
响应体与 `Resolved` 身份字段保留**最外层**请求的下游名，`X-AIGate-Routed-Model` 报最终选中的
`up` 行的 `model_id`。

候选受三层开关约束：下游服务模型行的 `enabled`、关联边 `ai_model_targets.enabled`、目标
`ai_model` 行的 `enabled` 全为真。停用下游名表现为 `unknown model`；候选边中的上游停用表现为
`no available upstream model for this model`。

上游凭据从选中候选的 `credential_id` 实时解析（取首条 header 密钥）。凭据缺失/禁用/解密失败
**不是**终态错误：记一条 warn，跳过该候选尝试下一个；只有所有候选都不可用时才返回
`500 internal server error`。

同一套解析、配额与 `max_tokens` 逻辑同样作用于 `/v1/chat/completions`、`/v1/messages` 与 `/v1/responses`。

**响应头**

| 响应头 | 含义 |
|--------|------|
| `X-AIGate-Routed-Model` | 实际服务的上游 `model_id`。 |
| `X-AIGate-Fallback-Model` | 仅在 fallback 到另一候选成功时出现，携带该候选的上游 `model_id`；`X-AIGate-Routed-Model` 同步更新为最终目标。 |

响应体**回显解析到的下游服务模型规范名**（`down` 行的 `ai_model.name`）：用别名请求时仍回显规范名，
绝不携带上游 `model_id`。`response_states.request_model`、用量/计费、密钥绑定、限流与 webhook 事件
同样按规范名记账；`GET /v1/models` 列出规范名及其别名条目（见 §2 `/v1/models`）。

**自定义请求头透传**

模型可声明 `custom_http_headers`（字符串值的 JSON 对象）。透传是全有或全无：

| 条件 | 行为 |
|------|------|
| 配置的每个头都在入站请求中**完全相等**地出现 | 这些头被转发到上游（头名做规范化）。 |
| 任一配置头缺失或值不同 | **不转发任何**自定义头，并记录一条告警。 |
| 模型未配置 `custom_http_headers` | 不做任何自定义头处理。 |

**请求示例**

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer <SK_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "glm-5.1",
    "messages": [{"role": "user", "content": "hello"}],
    "stream": false
  }'
```

**响应 —— 非流式**

上游状态码与响应体**原样透传**（不重新包装）。因此 `200` 的内容就是上游返回的内容，例如：

```json
{
  "id": "chatcmpl-…",
  "object": "chat.completion",
  "created": 1730000000,
  "model": "glm-5.1",
  "choices": [
    {
      "index": 0,
      "message": {"role": "assistant", "content": "hi"},
      "finish_reason": "stop"
    }
  ],
  "usage": {"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7}
}
```

上游错误状态码（如 `400`、`429`）连同上游响应体同样原样透传。

**响应 —— 流式（`stream: true`）**

响应使用 `Content-Type: text/event-stream`，带 `Cache-Control: no-cache` 与
`X-Accel-Buffering: no`，并增量 flush。对 `anthropic-messages` 上游，Anthropic SSE
事件会被转成 OpenAI `chat.completion.chunk` 帧并以 `data: [DONE]` 收尾。若上游在流开始
前返回非 `200`，该状态码与响应体按 JSON 原样透传。用量在流结束后记录。

**错误**

| 状态码 | `message` | 原因 |
|--------|-----------|------|
| 401 | `missing API key` / `invalid API key` | 无 `Authorization` 头（missing）vs 格式错误、未知或已禁用（invalid）。 |
| 400 | `failed to read request body` | 请求体读取失败。 |
| 413 | `request body too large` | 请求体超过数据面上限（默认 200 MiB，`-max-request-body-mb`）；直接拒绝，不截断。 |
| 400 | `invalid json body` | 请求体不是 JSON 对象。 |
| 400 | `model is required` | 缺少 `model` 字段或为空。 |
| 400 | `unknown model` | 没有该 `name_key` 或归一化别名的启用下游服务模型（未知或已停用）。 |
| 400 | `model not allowed for this key` | 下游名存在且启用，但该密钥未绑定它。 |
| 400 | `no available upstream model for this model` | 无可用候选（如全部上游停用）。 |
| 400 | `routing strategy is not available` | 下游名的 `routing_strategy` 未注册（配置错误）。 |
| 400 | `routing loop detected` | `down` 候选重新进入当前解析路径上的 router。 |
| 400 | `routing depth limit exceeded` | 相对请求的下游名递归嵌套超过 4 层。 |
| 429 / 403 | `Global token quota exceeded` / `Group token quota exceeded` / `Model daily token quota exceeded` / `User token quota exceeded` / `Key token quota exceeded` | 配额校验拒绝请求。状态码取 `-quota-exceeded-status`（默认 `429`），并带 `Retry-After` 头。响应体还标出计量口径：`unit`（`token` / `cost`），金额规则另带 `currency` —— 见 §3.10。 |
| 429 | `Org rate limit exceeded (rpm\|tpm)` / `User rate limit exceeded (rpm\|tpm)` / `Key rate limit exceeded (rpm\|tpm)` / `Key model rate limit exceeded (rpm\|tpm)` / `Upstream model rate limit exceeded` / `Max parallel requests exceeded` | 限流或并发限制已满。恒为 `429` 并带 `Retry-After`（秒，≥ 1；并发拒绝为 `1`），与 `-quota-exceeded-status` 无关；见下文「429 限流」。 |
| 500 | `internal server error` | 模型解析失败（数据库错误），或所有候选的凭据都缺失/禁用/解密失败。 |
| 500 | `streaming not supported by server` | `stream: true` 但服务端无法 flush 响应。 |
| 502 | `failed to connect to LLM backend` | 非流式：到上游的 DNS/连接/TLS/超时失败。细节（含上游地址）只记服务端日志，不回显给调用方。 |

#### 429 限流（Rate Limiting）

本入口（与 `/v1/messages`、`/v1/responses` 一样）由多组互不混用的固定 **60 秒**窗口
RPM/TPM 桶限流（由 TTL 驱动，Redis key 前缀 `aigate:rl:`，窗口边界可能出现瞬时突发）：
Org 档（`settings.global_rpm_limit` / `global_tpm_limit`）、有效用户/项目层
（`users.rpm_limit` / `tpm_limit`）、密钥（`api_keys.rpm_limit` / `tpm_limit`），以及
密钥 × 下游服务模型（`model_rpm_limit` / `model_tpm_limit`）与选中的上游供应商模型
（选中的 `up` 行的 `ai_model.rpm_limit` / `tpm_limit`）。`0` = 不限。分组的
`rpm_limit` / `tpm_limit` / `max_parallel_requests` 是成员默认上限：沿活跃组树祖先链（含
自身）取非零最小值，成为该密钥所属用户桶的有效上限；密钥没有所属用户记录时兜底并入密钥桶。
并发在 Org（`settings.global_max_parallel_requests`）、有效用户/项目和密钥三层分别由
`max_parallel_requests` 控制：槽位在准入时占用，请求结束（含流结束；`/v1/responses` 的
`background: true` 请求由后台任务结束结算时释放）才释放，租约 60 秒 TTL 并随请求存活续期。
RPM 每请求只记一次、不退桶；TPM 在准入时预留「输入估算 + 输出预留」
（缺省 1024），请求结束时按真实用量结算（多退少补）。改上限即时生效；Redis 命令出错按
fail-open 处理并记 `slog.Warn`（**不**回退到进程内计数），见 `docs/deploy.zh-CN.md` 的「限流」。

被限流的请求**恒返回** `429` 并带 `Retry-After`（秒，≥ 1），与 `-quota-exceeded-status` 无关
（该 flag 只作用于用量配额拒绝）。本入口使用 OpenAI 风格错误体；`/v1/responses` 使用官方
Responses 错误体（见 §2）；
`/v1/messages` 使用 Anthropic `rate_limit_error` 信封，同样带 `Retry-After`。文案为
`Org rate limit exceeded (rpm|tpm)`、`User rate limit exceeded (rpm|tpm)`、
`Key rate limit exceeded (rpm|tpm)`、
`Key model rate limit exceeded (rpm|tpm)`、`Upstream model rate limit exceeded` 与
`Max parallel requests exceeded`。不回 `X-RateLimit-*` 响应头，也不新增 webhook 事件。
并发拒绝（`Max parallel requests exceeded`）同样恒为 `429` 并带 `Retry-After: 1`。

上游桶满时跳到候选链的下一个候选；全部已满且未发起任何尝试时返回 `429`（仅熔断跳过仍为
`502`；一旦发起过尝试，既有失败语义不变）。`background: true` 的 Responses 在创建 queued 行
之前先预留主上游（满 → `429`，不建行）。`/v1/decisions`、`/v1/systemone`、`decision` / `llm`
策略发起的内部调用、MCP 面与 `GET /v1/models` **不接入**限流；`/v1/embeddings`、`/v1/images/generations`、`/v1/rerank` 接入同一套桶。

#### 层级预算与限流

用量配额按配额链（Org → 模型日配额 → 分组祖先链 → 用户/项目 → 密钥）依次检查，首个超限
层级拒绝请求（状态码取 `-quota-exceeded-status`，默认 `429`，并带 `Retry-After`）：

1. **Org** — `settings.global_token_quota_rules`，按全站用量统计。
2. **模型日配额** — 本次路由到的上游模型 `ai_model.quota_day`。
3. **分组祖先链** — `user_groups.global_token_quota_rules` 沿密钥所属分组
   （`api_keys.group_id` 快照）的活跃祖先链从根到叶逐层判定，每层按该分组的整棵子树
   （含自身与全部后代，含已软删除后代）的用量统计；未配置或 `"[]"` 的层跳过。分组规则与 Org
   规则**叠加生效**，不再覆盖 Org 规则。每层还追加管理员设置的上限规则 `shared_token_quota_cap`；
   `rpm_limit_cap` / `tpm_limit_cap` / `max_parallel_requests_cap` 与分配值一起参与
   作用于用户桶的非零最小值上限。
4. **用户/项目** — `users.token_quota_rules`，按该用户名下全部密钥汇总的用量统计。规则
   解析按个人规则 → 沿分组祖先链向上取第一个已配置的成员默认策略
   （`user_groups.token_quota_rules`）→ `settings.default_token_quota_rules` 依次回退；
   `"[]"` 表示显式不限并终止回退。各活跃祖先 `member_token_quota_cap` 解析出的规则
   追加在基础规则之后。
5. **密钥** — `api_keys.token_quota_rules`。

所有预算规则统一使用站点级计量单位 `settings.quota_unit`（`token` = Token 数量，实际缺省；
`cost` = 平台结算币种金额）。所有规则写入口（设置、分组含上限、用户、项目、密钥与导入）都必须
与当前单位一致，否则返回 400 —— token 规则保存时不写 `unit`，cost 规则写 `"unit":"cost"`。
（cost 规则必须显式携带 `"unit":"cost"`，省略按 token 处理并返回 400。）
模型日配额 `ai_model.quota_day` 不纳入该设置，始终按 Token 数量。启动解析与切换守卫见 §3.7。

每条规则支持可选整数 `soft_limit`（`>= 0`；`limit >= 0` 时须严格小于 `limit`；`unit=cost`
时同样上限为 `9,223,372,036`）。当生效规则的窗口用量达到 `soft_limit` 且请求通过所有硬配额
检查时，网关发送 `quota.soft_exceeded` webhook 事件（按 `scope` + `scope_id` + `rule_index` +
`window_start` 去重），请求仍继续转发。事件包含 `scope`（Org 为 `global`，或 `group`、
`user`、`key`）、`scope_id`、`rule_index`、`mode`、`unit`、`used`、`soft_limit`、`limit`、
`window_start`、可选 `window_end` 与 `api_key_id`；token 规则的 `used` 为 token 数，cost
规则为平台结算币种纳元。被任一硬配额拒绝的请求只发送 `quota.exceeded`，不发送软告警。
`settings.global_quota_scope` 仅为兼容保留，不再影响配额检查。

### POST /v1/messages

Anthropic Messages 入站。把 Anthropic 格式的请求转发给密钥绑定命中的上游模型：对
Anthropic 上游保留 Anthropic 语义，对 OpenAI 兼容上游做转换。支持流式与非流式、文本、
图片与工具调用。

**认证：** `x-api-key: sk-ag-…`（优先）或 `Authorization: Bearer sk-ag-…`。鉴权失败一律使用
Anthropic 错误信封。

**请求字段**

请求体是一个 Anthropic Messages 对象。网关只校验并改写下列字段。

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `model` | string | **是** | 必须非空。解析规则与 `/v1/chat/completions` 完全一致（下游服务模型 `name_key`；`model is required` / `unknown model` / `model not allowed for this key` / `no available upstream model for this model`）。 |
| `max_tokens` | integer | **是** | 必须为整数且 `> 0`。当密钥 `max_tokens` 上限 `> 0` 时被截断至该上限。 |
| `stream` | bool | 否 | 为 `true` 时走 Anthropic SSE 流式。 |
| `messages` / `system` / `tools` / `tool_choice` / `thinking` / `stop_sequences` | — | 否 | 见下方两条上游路径。 |
| 其他任意字段 | — | 否 | 直通路径保留；转换路径按可映射范围转发。 |

校验顺序：`model` 缺失 → `400 model is required`；`max_tokens` 缺失或 `<= 0` → `400 max_tokens is required`。

**上游路径**

网关从命中上游模型的 `protocol_types` 中选择转发协议：包含 `anthropic-messages` 时直通，
否则按 `openai-responses` > `anthropic-messages` > `openai-completions` 选择并转换。下表按
选中的协议描述行为：

| 上游 | 行为 |
|------|------|
| `anthropic-messages` | **原生直通。** 入站 body 原样转发，仅两处修改：`model` 替换为解析命中的上游 ID，`max_tokens` 施加密钥上限。因此 `cache_control` 等 Anthropic 专有字段端到端保留。上游响应（JSON 或 SSE）原样回传。 |
| `openai-completions`（及其它类型） | **转换。** Anthropic 请求转换为 OpenAI 请求（`system` → system 消息、图片 → data URI、`tool_use`/`tool_result` → `tool_calls`/`role=tool`，`tools`/`tool_choice`/`stop_sequences` 映射），OpenAI 响应或 SSE 流再回译为 Anthropic 格式。 |

直通请求头：`x-api-key`（解析出的上游密钥）、`anthropic-version`（入站值，缺省
`2023-06-01`）、`anthropic-beta`（存在时转发），以及命中的 `custom_http_headers`。

上游超时：非流式 5 分钟，流式 30 分钟。

**流式事件序列**

转换路径的 SSE 流是一条合法的 Anthropic 事件序列：

```text
message_start → content_block_start → content_block_delta* → content_block_stop
             → （后续 block）→ message_delta → message_stop
```

直通路径原样转发上游自身的 Anthropic 事件流。两条路径都在流结束后记录用量（输入/cache
计数取自 `message_start.message.usage`，输出取自 `message_delta.usage`）。

**响应 —— 非流式**

`200` 返回 Anthropic Messages 响应对象（直通路径原样，转换路径由 OpenAI 响应回译）。

**错误**

所有错误使用 Anthropic 信封：

```json
{
  "type": "error",
  "error": {"type": "invalid_request_error", "message": "max_tokens is required"}
}
```

| 状态码 | `error.type` | 原因 |
|--------|--------------|------|
| 401 | `authentication_error` | 密钥缺失或无效/已禁用。 |
| 400 | `invalid_request_error` | 请求体不可读、JSON 非法、`model` 缺失，或 `max_tokens` 缺失/为 0；解析失败的 `unknown model` / `model not allowed for this key` / `no available upstream model for this model`；也包括转换失败。 |
| 413 | `invalid_request_error` | 请求体超过数据面上限（默认 200 MiB，`-max-request-body-mb`）；直接拒绝，不截断。 |
| 429 / 403 | `rate_limit_error` | 配额超限（状态码同 `-quota-exceeded-status` 配置）；带 `Retry-After` 头。 |
| 429 | `rate_limit_error` | 限流或并发超限；**恒为** `429`（与 `-quota-exceeded-status` 无关），带 `Retry-After`（秒，≥ 1）。见下文「429 限流」。 |
| 500 | `api_error` | 内部错误，或服务端不支持流式。 |
| 502 | `api_error` | 无法连接上游，或上游响应无法转换。 |

#### 429 限流（Rate Limiting）

与 `/v1/chat/completions` 使用同一套 60 秒固定窗口限流（见其「429 限流」）：多组互不混用的桶——
Org、有效用户/项目、密钥三层桶（分组限流与并发上限是沿活跃组树继承的成员默认上限），
密钥 × 下游服务模型、选中的上游供应商模型——`0` = 不限，以及各层 `max_parallel_requests`
并发上限。限流与并发超限**恒为** `429` 并带
`Retry-After`（秒，≥ 1；并发拒绝为 `1`），与 `-quota-exceeded-status` 无关；本入口错误体是 Anthropic
`{"type": "error", "error": {"type": "rate_limit_error", "message": "…"}}` 信封，chat
沿用 OpenAI 风格错误体，`/v1/responses` 使用官方 Responses 错误体。文案包含
`Org rate limit exceeded (rpm|tpm)`、
`User rate limit exceeded (rpm|tpm)`、
`Key rate limit exceeded (rpm|tpm)`、`Key model rate limit exceeded (rpm|tpm)`、
`Upstream model rate limit exceeded` 与 `Max parallel requests exceeded`。不回
`X-RateLimit-*` 响应头，也不新增 webhook 事件。

上游桶满时跳到下一个候选；全部已满且未发起任何尝试 → `429`（仅熔断跳过仍为 `502`）。
`/v1/decisions`、`/v1/systemone`、`decision` / `llm` 策略发起的内部调用、MCP 面与 `GET /v1/models`
**不接入**限流；`/v1/embeddings`、`/v1/images/generations`、`/v1/rerank` 接入同一套桶（层级桶、密钥 × 服务模型、上游桶与并发上限）。

**已知限制**

- 转换路径（OpenAI 兼容上游）对 OpenAI 无对应概念的字段是**有损**的——`cache_control`
  尤其会被丢弃。需要 cache 断点时请使用 `anthropic-messages` 上游。
- 未知请求字段被忽略而非拒绝（前向兼容）。

```bash
curl http://127.0.0.1:8080/v1/messages \
  -H "x-api-key: <SK_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "claude-sonnet-4",
    "max_tokens": 256,
    "messages": [{"role": "user", "content": "hello"}]
  }'
```

### GET /v1/models

以 OpenAI list 格式列出该密钥可用的模型。

**认证：** `Authorization: Bearer sk-ag-…`

**响应**

| 字段 | 类型 | 说明 |
|------|------|------|
| `object` | string | 恒为 `"list"`。 |
| `data[].id` | string | **下游服务模型规范名 `name`**，或该模型的一个全局别名（别名各自作为独立条目，`id` 为别名原文）。`id` 可直接作为请求 `model` 使用。 |
| `data[].object` | string | 恒为 `"model"`。 |
| `data[].created` | integer | 请求时刻的 Unix 秒（非存储时间戳）。 |
| `data[].owned_by` | string | 恒为 `"aigate"`。 |
| `data[].context_window` | integer \| null | 上下文窗口 token 数，供下游 Agent 估算提示预算；未配置时为 `null`。 |
| `data[].max_output_tokens` | integer \| null | 模型单次最多能产出的 token 数；未配置时为 `null`。不要与密钥级 `max_tokens`（网关侧上限）混淆。 |
| `data[].supports_image` | bool | 是否支持图片输入；未配置时为 `false`。 |
| `data[].effort_levels` | string[] \| null | 支持的 `reasoning_effort` 取值，升序（`none`、`minimal`、`low`、`medium`、`high`、`xhigh`、`max`）；未配置时为 `null`。 |
| `data[].name` | string | 显示名（`model_name`），为空时回退 `id`。 |
| `data[].display_name` | string | 与 `name` 同值；Claude Code 网关发现读取的别名。 |
| `data[].context_length` | integer | 与 `context_window` 同值；未配置时省略。 |
| `data[].max_input_tokens` | integer | 派生的输入上限：`context_window - max_output_tokens`，未配输出上限时取 `context_window`；减法结果 `<= 0` 或未配置时省略。这是**派生值**，不是上游数字的透传。 |
| `data[].input` / `data[].input_modalities` | string[] | `supports_image` 为 true 时 `["text","image"]`，否则 `["text"]`。 |
| `data[].output_modalities` | string[] | 恒为 `["text"]`。 |
| `data[].mode` | string | 由该下游模型的候选上游协议族按写死优先级 image > embedding > rerank > decisions > chat 推导：任一候选为生图族（`openai-images`）→ `"image"`；否则任一候选为嵌入族（`openai-embeddings`）→ `"embedding"`；否则任一候选为重排族（`cohere-rerank`）→ `"rerank"`；否则任一候选为决策族（`openai-decisions` / `systemone`）→ `"decisions"`；其余（含没有候选边）→ `"chat"`。下游行本身不保存上游协议，`mode` 每次请求按 `ai_model_targets` 边的候选上游计算。混合族候选本期不承诺（建议一个下游服务模型只挂同一协议族候选）。 |
| `data[].effort.supported_levels` | string[] | `effort_levels` 去掉 `none`；未配置、或只配了 `none`（过滤后无可下发档位）时省略。 |
| `data[].supported_reasoning_levels` / `data[].reasoning.supported_efforts` | string[] | `effort_levels` 去掉 `minimal`（保留 `none` 作为关闭开关）；未配置或过滤后无档位时省略。 |

只返回该密钥绑定的**启用**下游服务模型，每个以其规范名 `name` 出现一次，并为其每个全局别名再追加一个
独立条目（`id` 为别名，能力字段与 `mode` 和规范名条目一致）；不再注入合成的 `auto` 项。
持有通配绑定（`service_model_id: 0`）的密钥列出全部已启用下游服务模型（含以后新增的）。

**从 `max_input_tokens` 是真实输入上限的上游拉取时**，该数字会被当作上下文窗口，
因此下游 `max_input_tokens` 等于它减去模型的输出上限。`POST /admin/provider-models/discover` 返回的是上游
声明的原值，若上游那两个数字是输入上限而非总容量，保存前请先核对 `model_info`。

上述别名都是同一组能力真值的投影。由身份或网关行为即可推出的字段（`name`、`display_name`、
`input`、`input_modalities`、`output_modalities`、`mode`）每行都发；能力派生字段
（`context_length`、`max_input_tokens`、`effort`、`supported_reasoning_levels`、`reasoning`）
在真值未配置、或过滤后已无可下发档位时**省略**，不会下发 `null`/空数组/空对象。`context_window` 的语义是
**输入与输出 token 合计**（[DeepSeek 官方定义](https://api-docs.deepseek.com/zh-cn/api/list-models.md)），
`context_length` 与它同值。`auto` 伪模型仍只发四个骨架字段。网关没有默认档位的真值，
因此不下发 `default_level` / `default_effort`。

这四个能力字段是**纯声明**：在管理面配置，原样下发，供下游 Agent 自行决定请求规模。
网关不据此做任何强制——不会因提示过长、含图片或 `reasoning_effort` 不在列表里而拒绝请求；
输出长度仍只由密钥级 `max_tokens` 限制。

`output_modalities` 恒为 `["text"]`，本期不按 `mode: image` 派生为图片模态：`mode` 承担
区分生图模型的职责，`output_modalities` 仍是下游别名的对外承诺（与最终路由到的上游无关）。

```bash
curl http://127.0.0.1:8080/v1/models \
  -H "Authorization: Bearer <SK_TOKEN>"
```

```json
{
  "object": "list",
  "data": [
    {
      "id": "glm-5.1",
      "object": "model",
      "created": 1730000000,
      "owned_by": "zhipu",
      "context_window": 200000,
      "max_output_tokens": 128000,
      "supports_image": true,
      "effort_levels": ["low", "medium", "high"]
    }
  ]
}
```

**错误**

| 状态码 | `message` |
|--------|-----------|
| 401 | `missing API key` / `invalid API key` |
| 500 | `internal server error` |

### POST /v1/responses

OpenAI Responses API 入站。把 Responses 请求转发给密钥绑定命中的上游模型：对
`openai-responses` 上游直通，对 `openai-completions` / `anthropic-messages` 上游经 chat
completions 转换。支持流式与非流式、文本、图片与函数工具调用，以及 `store` /
`previous_response_id` / `conversation` / `background` 四项有状态能力。

**认证：** `Authorization: Bearer sk-ag-…`。网关自身产生的错误使用官方 OpenAI Error 结构
（`message`、`type`、`param`、`code`，其中 `param` / `code` 为可为 null 的字符串）——**不是**
Anthropic 信封。上游的非 2xx 错误体原样透传。

> ⚠️ **隐私警示一：`store` 缺省为 `true`——不传 `store` 也会落库。**
>
> OpenAI 语义下 `store` 的默认值是 `true`。因此**客户端完全不带 `store` 字段时，网关同样会把
> 本轮对话正文写入数据库**，默认保留 7 天（`-response-retention-days`）。这与「只有显式要求
> 才保存」的直觉相反。
>
> | 需求 | 做法 |
> |------|------|
> | 本轮不落库 | 请求里**显式**传 `"store": false`。 |
> | 站点整体禁止落库 | 以 `-allow-response-storage=false`（或 `AIGATE_ALLOW_RESPONSE_STORAGE=false`）启动：所有请求按 `store:false` 处理，有状态能力整体不可用。 |
> | 缩短保留期 | `-response-retention-days`（默认 `7`，`0` = 永不清理）。 |
>
> 站点关闭存储后，**显式**传 `"store": true` 会返回 `400 response storage is disabled on this
> gateway`——网关明确拒绝，而不是静默改写为 `store:false` 让你以为数据存下了、实际没有。

> ⚠️ **隐私警示二：`store: false` ≠ 不读库。**
>
> 只要请求带了 `previous_response_id` 或 `conversation`，网关**仍会读取**父行的历史内容，
> 并把它前置拼进本次 `input` 发给上游。`store: false` 只表示「**本轮结果不再写入存储**」，
> 它**不是**隐私开关：上一轮的正文依然会作为上下文被读出、发往上游。
>
> 要完全不碰历史，就既不要传 `previous_response_id` / `conversation`，又显式传
> `"store": false`。

**请求字段**

请求体是一个 OpenAI Responses 对象。网关只读取并改写下列字段，其余字段在直通路径上原样转发。

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `model` | string | 否 | 目标模型，解析规则与 `/v1/chat/completions` 完全一致（下游服务模型；`model is required` / `unknown model` / `model not allowed for this key` / `no available upstream model for this model`）。 |
| `input` | string \| array | **是** | 字符串，或 input item 数组。转换路径上若无法产出任何 chat 消息则 `400 invalid input`。 |
| `instructions` | string | 否 | 系统提示。转换路径映射为 system 消息；**不写入**会话历史快照（避免续接时重复注入）。 |
| `stream` | bool | 否 | 为 `true` 时走 SSE 流式。 |
| `max_output_tokens` | integer | 否 | 当密钥 `max_tokens` 上限 `> 0` 时被截断至该上限。 |
| `tools` | array | 否 | Responses 扁平工具数组；非数组返回 `400 invalid tools`。 |
| `tool_choice` / `text` / 其他任意字段 | — | 否 | 直通路径原样转发；转换路径按可映射范围转发。 |
| `reasoning` | object | 否 | 接受该字段；网关自身不实现推理摘要或加密推理。`reasoning.effort` 仍会被使用（`compat_options.default_reasoning_effort` 补值及 `messages` 路线的 thinking 映射），直通路径下原样转发。 |
| `include` | array | 否 | 接受并忽略；直通路径下原样转发。 |
| `store` | bool | 否 | **缺省 `true`**（即缺省落库，见上方警示一）。非布尔值返回 `400 invalid store`。 |
| `previous_response_id` | string | 否 | 以前一轮为前缀续接（见上方警示二）。 |
| `conversation` | string \| `{"id": "…"}` | 否 | 以会话中最新完成的一行为前缀续接（见上方警示二）。 |
| `background` | bool | 否 | 为 `true` 时异步执行（见下文「后台执行」）。 |

**有状态规则**

| 情形 | 行为 |
|------|------|
| `previous_response_id` 与 `conversation` 同时出现 | `400 previous_response_id and conversation are mutually exclusive`。 |
| `previous_response_id` 指向的行不存在、**不属于本用户**，或已被保留期清理 | `404 previous response not found`。三种情形**同码同文**，不给枚举他人响应 ID 留缝隙。 |
| `conversation` 指定的会话尚无可用行 | 按新会话处理（不报错）。 |
| 会话中最新一行被 `DELETE` 删除 | 该 `conversation` 回退到上一行；若无更早的行，则按新会话处理。 |
| 父行 `items` 快照损坏 | 降级为「无历史」（不让整条请求失败）。 |
| 站点 `-allow-response-storage=false` + 任何有状态字段 | `400`：`previous_response_id`/`conversation` 报 `response storage is disabled on this gateway, previous_response_id and conversation are unavailable`；`background:true` 报 `response storage is disabled on this gateway, background is unavailable`。 |

续接用的历史是**累积快照**：每行的快照 = 上一次的历史 + 本轮 `input` + 本轮输出 items，**不含**
`instructions`。同一用户的另一把数据面密钥可以续接本人的行（归属只按用户校验，不按密钥）。

> ⚠️ **同一用户下的所有数据面密钥共享同一个会话空间。**
> 归属校验的粒度是**用户**，不是密钥——这样设计是为了让密钥轮换（`rotate`）后既有会话不断掉。
> 代价是：若你用同一用户建了多把密钥分别给**不同的下游应用**，应用 A 生成的
> `previous_response_id`，应用 B 若拿到这个 ID 就能读到 A 的完整对话历史。
> `conversation` 尤其要注意：它的 ID 由**客户端任意指定**，同名 `conversation` 在本用户下
> 指向同一片历史。
> **需要按应用隔离时，请为每个应用开独立用户**，不要用同一用户的多把密钥区分应用。

**上游路径**

网关从命中上游模型的 `protocol_types` 中选择转发协议：包含 `openai-responses` 时直通，
否则按 `openai-responses` > `anthropic-messages` > `openai-completions` 选择并转换。下表按
选中的协议描述行为：

| 上游 | 行为 |
|------|------|
| `openai-responses` | **直通。** 请求体原样转发（仅把 `model` 替换为上游 ID，并**强制** `store:false`）到 `<url>/responses`。上游响应与每个官方 SSE 事件都会归一化为本网关视角（见下文「直通归一化」）；未知扩展事件帧逐字节透传。 |
| `openai-completions` / `anthropic-messages` | **转换。** Responses 请求转换为 OpenAI chat 请求（`instructions`/system → system 消息、input items → messages、`max_output_tokens` → `max_tokens`、`text.format` → `response_format`（`json_schema` 格式包进 `response_format.json_schema`）、扁平 `tools` → 嵌套 `tools`），chat 响应或 SSE 事件再回译为 Responses 响应 / 事件序列。 |

两条路径都**强制上游 `store: false`**——网关不会把数据同时写进上游厂商的存储。
两条路径的上游超时一致：非流式 5 分钟，流式 30 分钟。

**响应 —— 非流式**

`200` 返回 Responses 响应对象。`id` 恒为网关生成的 `resp_` + 32 位十六进制，不直接透传上游
ID；上游 ID 既不记录也不对外暴露。

```json
{
  "id": "resp_0f3a6c1d8b2e4a7c9d5f1b3e6a8c0d2e",
  "object": "response",
  "access_programs": null,
  "created_at": 1766659200,
  "error": null,
  "incomplete_details": null,
  "instructions": null,
  "model": "glm-5.1",
  "status": "completed",
  "store": true,
  "output": [
    {
      "id": "resp_0f3a6c1d8b2e4a7c9d5f1b3e6a8c0d2e_msg",
      "type": "message",
      "role": "assistant",
      "status": "completed",
      "content": [{"type": "output_text", "text": "hi", "annotations": [], "logprobs": []}]
    }
  ],
  "tools": [],
  "tool_choice": "auto",
  "temperature": 1,
  "top_p": 1,
  "parallel_tool_calls": true,
  "previous_response_id": null,
  "usage": {
    "input_tokens": 5,
    "output_tokens": 2,
    "total_tokens": 7,
    "input_tokens_details": {"cached_tokens": 0, "cache_write_tokens": 0},
    "output_tokens_details": {"reasoning_tokens": 0}
  }
}
```

响应始终携带 `Response` 的必填字段；`usage` 在终态之前为 `null`。请求回显字段
（`instructions`、`tools`、`tool_choice`、`temperature`、`top_p`、`parallel_tool_calls`、
`metadata`、`previous_response_id`）取自 HTTP 请求，缺省时采用官方默认值
（`null`、`[]`、`"auto"`、`1`、`1`、`true`、`{}`、`null`）。`usage` 的 details 始终包含
`cached_tokens`、`cache_write_tokens` 与 `reasoning_tokens`；缺失或无效的计数按 0 上报。
message item 的 ID 由响应 ID 派生（`<response id>_msg`），文本 part 始终带 `annotations`
与 `logprobs` 数组。

`status` 取值：`queued`、`in_progress`、`completed`、`incomplete`、`failed`、`cancelled`。
上游 `finish_reason=length`（或内容过滤 / 拒绝停止）时状态为 `incomplete`，并带
`incomplete_details.reason`——截断显式告知，不静默当作成功。
`failed` 时带 `error` 对象（`message`、`type`，以及可为 null 的 `code`、`param`）；
后台任务失败时 `type` 为 `"background_error"`；常见 `message` 有
`failed to connect to LLM backend`、`upstream returned status <code>`、`invalid upstream response`、
`internal server error`。

**响应 —— 流式（`stream: true`）**

`Content-Type: text/event-stream`，带 `Cache-Control: no-cache` 与 `X-Accel-Buffering: no`。
转换路径的事件顺序为：

```text
response.created → response.in_progress
  → response.output_item.added → response.content_part.added
  → response.output_text.delta* → response.output_text.done
  → response.content_part.done → response.output_item.done
  → response.completed（或 response.incomplete / response.failed）
```

当 chat 上游流式返回工具调用时，每个调用成为独立的 `function_call` item：

```text
response.output_item.added
  → response.function_call_arguments.delta* → response.function_call_arguments.done
  → response.output_item.done
```

`message` 与 `function_call` item 不共用 `output_index`。上游中途失败时，网关先发出
`event: error` 再发出终态事件——被截断的流永远不会报告为 `status: "completed"`。

每个发出的官方 SSE 事件都带 `sequence_number`，从 0 开始每个事件递增 1；直通扩展帧按原字节
透传（见下文）。`response.output_text.delta` 与 `response.output_text.done` 带 `logprobs`
（数组；上游未提供时为空数组）。转换路径上的终态事件语义：

- `response.completed`——流正常结束。
- `response.incomplete`——上游提前停止：长度停止（`finish_reason=length`，或 `messages` 路线的
  `max_tokens` / `model_context_window_exceeded`）对应 `incomplete_details.reason: "max_output_tokens"`；
  内容过滤或 `messages` 路线的 `refusal` 对应 `"content_filter"`。
- `response.failed`——上游返回 `error` 事件或流被中断。`error` 事件不是终态；网关随后发出
  `response.failed`，其 `response.error` 携带失败原因（可用时含 `code`，例如 `messages` 路线
  上游上下文超限 `400` 的 `context_length_exceeded`）。

**直通归一化**

在 `openai-responses` 路径上，同步 JSON 响应与 SSE 流中的每个官方事件（`type` 为 `error`
或以 `response.` 开头的载荷）都会归一化：

- 网关身份字段 `id`、`model`、`store`、`created_at` 始终取本次请求的值（`response.created` 亦然），
  不暴露上游 ID。
- 请求回显字段 `instructions`、`tools`、`tool_choice`、`temperature`、`top_p`、
  `parallel_tool_calls`、`metadata` 与 `previous_response_id` 始终取网关收到的请求值；缺失字段
  补默认值，上游冲突值被覆盖。
- 上游业务结果（`status`、`usage`、`output` 等）保留；缺失的必填字段补齐，已有值不改写，
  未知扩展字段保留。
- `sequence_number` 由网关从 0 重新编号，上游序号被忽略。非 JSON 帧、注释帧和非官方扩展事件
  （`type` 不是 `response.*` 也不是 `error`）逐字节透传，不占用网关序号。
- 上游终态事件在归一化后原样转发；直通流中网关不会凭空合成终态事件。用量在流结束后记录。

**模型兼容选项（`compat_options`）**

模型的 `compat_options`（见 §3.1 `POST /admin/provider-models`）用于让 `/v1/responses` 流量适配其上游。所有字段均可选；空对象表示「不做适配」，行为与上文一致。

| 字段 | 类型 | 作用 |
|------|------|------|
| `default_max_output_tokens` | integer | 客户端未给 `max_output_tokens` 时补上的默认值（否则 Anthropic 默认 4096，Agent 长任务会以 `incomplete` 结束）。 |
| `max_output_tokens_limit` | integer | `max_output_tokens` 的模型级封顶；密钥 `max_tokens` 仍生效，取更严者。 |
| `default_reasoning_effort` | string | 客户端未给 `reasoning.effort` 时补上的默认值（`none`、`minimal`、`low`、`medium`、`high`、`xhigh`、`max`）。 |
| `upstream_headers` | object | 每次上游调用都附带的固定头（如 `anthropic-beta`），优先于透传的 `custom_http_headers`；鉴权与传输层头会被拒绝；最多 32 项。 |
| `responses_route` | string | 仅 `anthropic-messages` 模型：`chat`（默认）经 chat completions 转换；`messages` 直接做 Responses ⇄ Anthropic Messages 转换，见下文。 |
| `anthropic_thinking` | object | `messages` 路线：原样下发的 `thinking` 对象（如 `{"type":"adaptive"}`）。`type: adaptive` 时 `reasoning.effort` 映射为 `output_config.effort`；未配置时按 `reasoning.effort` 生成 `{"type":"enabled","budget_tokens":N}`。 |
| `reasoning_history` | string | `openai-responses` 模型：转发哪些历史 `reasoning` 项——`keep`（默认）、`openai_only`（丢弃明文推理与非 OpenAI 密文，用于会话中途从其他模型切入）或 `drop`。 |
| `strip_images` | bool | 把输入图片替换为一句文字说明（上游拒绝或静默忽略图片时使用）。 |
| `repair_history` | bool | `openai-responses` 模型：直通前修复历史——去掉其他上游格式或前缀与类型不符的 item id（会话中途切换模型后严格上游会拒绝）、修复或丢弃非法工具参数、重命名重复 `call_id`、丢弃 `__unknown_tool__` 占位调用、展开被序列化为 `[{type=text, text=…}]` 的助手文本。`messages` 路线恒做这些修复，并额外丢弃未配对的调用/结果。 |
| `max_retries` | integer | 全部数据面路线：**向客户端写出任何字节之前**，对连接失败、`429`、`5xx`、`529` 的重试次数（0–5，退避 1 秒、3 秒）。请求体可重放；被放弃的响应体会读空并关闭。`4xx` 永不重试。 |
| `stream_idle_timeout_seconds` | integer | `messages` 路线：两次上游 SSE 事件之间允许的最长静默（0–3600，`0` 不限）；超时以 `response.failed` 结束。 |
| `fallback` | string | `off`（默认）或 `on`。为 `on` 时，重试用尽仍失败的请求会在**同一下游服务模型的候选集内**按 `(priority, upstream_id)` 切到下一个候选（排除已试过的），候选集即该下游服务模型的启用关联边。只在**首字节写出之前**生效；`4xx` 永不换模型；`context_window` 放不下同一份历史的目标会被跳过。实际使用的上游经 `X-AIGate-Fallback-Model` 响应头告知，`X-AIGate-Routed-Model` 同步更新为它。 |
| `breaker_threshold` | integer | **60 秒窗口内**连续多少次可用性失败后打开该模型的熔断（0–100，`0` 表示不熔断）。熔断打开期间该模型完全不参与转发（含 fallback 候选）。一次成功、距上次失败超过 60 秒的失败、以及冷却期结束都会清零计数（因此每天失败两次的模型不会被熔断，持续挂掉的上游在冷却后仍能得到探测）。 |
| `breaker_cooldown_seconds` | integer | 熔断打开后的冷却时长（0–3600；配置了 `breaker_threshold` 时默认 30）。必须与 `breaker_threshold` 同时配置。 |
| `drop_tool_fields` | object | `openai-responses` 模型：直通前按工具 `type` 删除工具定义上的字段（`namespace` 内的子工具同样处理），键为工具类型，值为字段名数组（各 1–32 项，最多 32 种类型，不得删除 `type`）。客户端常给托管工具带上新版协议字段，按旧 schema 严格校验的上游会以 `unknown field` 拒绝整次请求，例如 HaiHub DeepSeek 对 Codex 的 `web_search.search_content_types`：`{"web_search":["search_content_types"]}`。 |

`messages` 路线保留了 chat 转换会丢失的信息：`instructions` 与开头的 `system` / `developer` 消息合并为 `system`；思考块以 `reasoning` 项返回，其 `encrypted_content`（前缀 `aigate-anthropic-thinking-v1:`）在下一轮回放带签名的原始块；`custom` 工具（如 Codex 的 `apply_patch`）投影为只有一个 `input` 字符串参数的函数，并以 `custom_tool_call` 返回；`namespace` 工具被展平；托管工具被丢弃；工具结果中的图片挪到独立的 user 消息。转换前会修复历史（非对象参数、重复 `call_id`、未配对的调用/结果）。上游以 `400` 拒绝回放的思考签名时，去掉历史思考块重试一次。流式请求遇到上下文超限的 `400` 时以 `response.failed`（`code: context_length_exceeded`）结束，Codex 据此压缩历史后重试。任何路线下，`messages` 路线产生的推理项在 `openai-responses` 直通前都会被丢弃。发往 Anthropic 上游的内联（base64）图片会先做规整：WebP 重新编码为 PNG（Anthropic 对部分大尺寸、无损或带 ICC 的 WebP 会不稳定地返回 `400 Could not process image`，图片留在历史里后会让之后每一轮都失败），超过 8000 像素或 5 MB 的图片等比缩小。无法解码的图片和 GIF 原样转发。


**后台执行（`background: true`）**

1. 网关先完成鉴权、模型解析与配额校验——**被拒的请求不会在库里留下行**；随后建一行
   `status: queued`，**立即返回该对象**（HTTP `200`）。
2. 后台任务把状态推进为 `in_progress`，最终落到 `completed` / `failed`（或取消后的 `cancelled`）。
3. 客户端用 `GET /v1/responses/{id}` 轮询。`POST` 的回包与后台写回之前的 `GET` 是**同一行、
   逐字相同**的内容。
4. 任务总时长受 `-response-background-timeout` 限制（默认 `30m`）。

`background: true` 要求落库（结果要有地方存放）：`store` 恒为 `true`，显式 `store: false` 返回
`400 background requires store to be true`（这是参数自身的矛盾，先于站点开关判定）。

进程重启会留下无人推进的在途行：启动后网关每分钟把「老过后台超时」的 `queued` / `in_progress`
行标记为 `failed`，`error.message` 为 `interrupted by restart`。多实例部署下，后台任务由**接收
请求的那个实例**执行，不迁移；状态在数据库中，因此轮询打到别的实例也能读到正确状态。

**错误**

| 状态码 | `message` | 原因 |
|--------|-----------|------|
| 401 | `missing API key` / `invalid API key` | 无 `Authorization` 头 vs 格式错误、未知或已禁用。 |
| 400 | `failed to read request body` | 请求体读取失败。 |
| 413 | `request body too large` | 请求体超过数据面上限（默认 200 MiB，`-max-request-body-mb`）；直接拒绝，不截断。 |
| 400 | `invalid json body` | 请求体不是 JSON 对象。 |
| 400 | `invalid input` / `invalid tools` | `input` 无法产出任何消息 / `tools` 不是数组（转换路径）。 |
| 400 | `invalid store` / `invalid background` | 字段不是布尔值。 |
| 400 | `previous_response_id and conversation are mutually exclusive` | 两个续接字段同时出现。 |
| 404 | `previous response not found` | 父行不存在、不属于本用户或已被清理。 |
| 400 | `background requires store to be true` | `background:true` 与显式 `store:false` 冲突。 |
| 400 | `response storage is disabled on this gateway` | 站点关闭存储，但客户端显式要求 `store:true`。 |
| 400 | `response storage is disabled on this gateway, previous_response_id and conversation are unavailable` | 站点关闭存储，但带续接字段。 |
| 400 | `response storage is disabled on this gateway, background is unavailable` | 站点关闭存储，但请求 `background:true`。 |
| 400 | `model is required` / `unknown model` / `model not allowed for this key` / `no available upstream model for this model` | 模型解析失败（规则同 `/v1/chat/completions`）。 |
| 429 / 403 | 同 `/v1/chat/completions` 的配额文案 | 配额校验拒绝；状态码取 `-quota-exceeded-status`，带 `Retry-After`。 |
| 429 | `Org rate limit exceeded (rpm\|tpm)` / `User rate limit exceeded (rpm\|tpm)` / `Key rate limit exceeded (rpm\|tpm)` / `Key model rate limit exceeded (rpm\|tpm)` / `Upstream model rate limit exceeded` / `Max parallel requests exceeded` | 限流或并发超限；**恒为** `429`（与 `-quota-exceeded-status` 无关），带 `Retry-After`（秒，≥ 1）。见下文「429 限流」。 |
| 500 | `internal server error` | 内部错误（含无法生成 `resp_` ID 的熵源故障）。 |
| 502 | `failed to connect to LLM backend` / `invalid upstream response` | 无法连接上游 / 上游响应无法解析。 |

#### 429 限流（Rate Limiting）

与 `/v1/chat/completions` 使用同一套 60 秒固定窗口限流（见其「429 限流」）：多组互不混用的桶——
Org、有效用户/项目、密钥三层桶（分组限流与并发上限是沿活跃组树继承的成员默认上限），
密钥 × 下游服务模型、选中的上游供应商模型——`0` = 不限，以及各层 `max_parallel_requests`
并发上限。限流与并发超限**恒为** `429` 并带
`Retry-After`（秒，≥ 1；并发拒绝为 `1`），与 `-quota-exceeded-status` 无关；本入口使用官方
Responses 错误体，chat 沿用 OpenAI 风格错误体，`/v1/messages` 则用 Anthropic `rate_limit_error`
信封。文案包含
`Org rate limit exceeded (rpm|tpm)`、
`User rate limit exceeded (rpm|tpm)`、`Key rate limit exceeded (rpm|tpm)`、
`Key model rate limit exceeded (rpm|tpm)`、`Upstream model rate limit exceeded` 与
`Max parallel requests exceeded`。不回 `X-RateLimit-*` 响应头，也不新增 webhook 事件。

上游桶满时跳到下一个候选；全部已满且未发起任何尝试 → `429`（仅熔断跳过仍为 `502`）。
`background: true` 在创建 queued 行之前先预留主上游（满 → `429`，不建行），其并发槽位在后台任务结束时释放。`/v1/decisions`、
`/v1/systemone`、`decision` / `llm` 策略发起的内部调用、MCP 面与 `GET /v1/models` **不接入**限流；`/v1/embeddings`、`/v1/images/generations`、`/v1/rerank` 接入同一套桶（层级桶、密钥 × 服务模型、上游桶与并发上限）。

**不支持的能力**

- **内置工具**（`web_search`、`file_search`、`code_interpreter` 等）：转换路径没有对应物，
  **被丢弃**。`function` 工具原样映射；`namespace` 工具（如 Codex 的 MCP server）展平为
  `namespace__name`；`custom` 工具（如 Codex 的 `apply_patch`）投影为只有一个 `input` 字符串参数的函数。
  工具调用以 `function_call`（原工具有 namespace 时带 `namespace` 字段）或 `custom_tool_call` 返回，
  历史中两类调用都按同样的展平名回放。会话中途通过 `additional_tools` 输入项追加的工具同样会声明。
- **Responses 专有结构**：`reasoning` item、`encrypted_content`、内置工具输出、`annotations`
  等在转换路径上**有损**（被丢弃）。需要端到端保留这些结构时请使用 `openai-responses` 上游。
- **非函数工具、上游侧 `store`**：上游 `store` 恒被强制为 `false`，网关不接受让上游代存。
- 未知请求字段在直通路径原样转发，在转换路径被忽略而非拒绝（前向兼容）。

**请求示例 —— 无状态（显式不落库）**

```bash
curl http://127.0.0.1:8080/v1/responses \
  -H "Authorization: Bearer <SK_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "glm-5.1",
    "input": "hello",
    "store": false
  }'
```

**请求示例 —— 有状态续接**

```bash
# 第一轮：缺省 store=true，本轮会被保存
curl http://127.0.0.1:8080/v1/responses \
  -H "Authorization: Bearer <SK_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"model": "glm-5.1", "input": "你好"}'
# → {"id": "resp_0f3a…", "status": "completed", …}

# 第二轮：以上一轮为前缀续接
curl http://127.0.0.1:8080/v1/responses \
  -H "Authorization: Bearer <SK_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "glm-5.1",
    "input": "再说一遍",
    "previous_response_id": "resp_0f3a…"
  }'
```

### GET /v1/responses/{id}

读取一行已存储的响应。返回的响应对象与 `POST /v1/responses` 同一形状。

**认证：** `Authorization: Bearer sk-ag-…`

**响应**：`200` 返回该行的响应对象——后台任务尚未写回时是 `status: queued` 的对象，写回后是
终态对象（`completed` / `incomplete` / `failed` / `cancelled`）。

```bash
curl http://127.0.0.1:8080/v1/responses/resp_0f3a… \
  -H "Authorization: Bearer <SK_TOKEN>"
```

**错误**

| 状态码 | `message` |
|--------|-----------|
| 401 | `missing API key` / `invalid API key` |
| 404 | `previous response not found`（不存在 / 不属于本用户 / 已过期清理，三者同文同码） |
| 500 | `internal server error` |

### DELETE /v1/responses/{id}

删除已完成的响应。**仅终态**（`completed` / `failed` / `incomplete` / `cancelled`）可删除；
在途的行必须先 `cancel`。

**认证：** `Authorization: Bearer sk-ag-…`

**响应**：`200`

```json
{"id": "resp_0f3a…", "object": "response.deleted", "deleted": true}
```

删除会话中最新一行会使该 `conversation` 回退到上一行；若无更早的行，按新会话处理。删除后该
ID 不能再作为 `previous_response_id` 使用（返回 404）。

**错误**

| 状态码 | `message` | 原因 |
|--------|-----------|------|
| 401 | `missing API key` / `invalid API key` | — |
| 404 | `previous response not found` | 不存在 / 不属于本用户 / 已过期清理。 |
| 400 | `response is still running, cancel it before deleting` | 行仍在 `queued` / `in_progress`。 |
| 500 | `internal server error` | — |

### POST /v1/responses/{id}/cancel

取消一个在途（`queued` / `in_progress`）的响应：状态置为 `cancelled`，**并中断其正在进行的上游
请求**（避免算力与配额白烧到后台超时）。

**认证：** `Authorization: Bearer sk-ag-…`

**响应**：`200` 返回取消后的响应对象（`status: "cancelled"`）。

**已终态的行不可取消**，返回 `400`，响应体是错误信封**加上当前响应对象**——客户端不必再发一次
GET 就能拿到结果或失败原因：

```json
{
  "error": {
    "message": "response already finished and cannot be cancelled",
    "type": "invalid_request_error",
    "param": null,
    "code": null
  },
  "response": {
    "id": "resp_0f3a…",
    "object": "response",
    "status": "completed",
    "output": []
  }
}
```

取消与完成竞争时**以先到者为准**：若终态已被写入，取消只会返回该终态。

**错误**

| 状态码 | `message` | 原因 |
|--------|-----------|------|
| 401 | `missing API key` / `invalid API key` | — |
| 404 | `previous response not found` | 不存在 / 不属于本用户 / 已过期清理。 |
| 400 | `response already finished and cannot be cancelled` | 行已终态（响应体另含 `response` 字段）。 |
| 500 | `internal server error` | — |

### POST /v1/embeddings（嵌入模型）

把 OpenAI 兼容的嵌入请求（`input` 字符串或数组，可选 `dimensions` / `encoding_format`）转发到 `protocol_types` 包含 `openai-embeddings` 的上游。入口与 `/v1/chat/completions` 使用同一条模型解析链（密钥绑定、配额、路由策略、候选集），再转发到 `<url>/embeddings`，请求体只把 `model` 替换为解析出的上游 `model_id`。

- **协议守卫**：只接受 `openai-embeddings` 模型；chat 或决策模型在该入口的候选集里被协议族过滤，返回 `400 no available upstream model for this model`，不会到达上游。
- **响应**：`Content-Type: application/json`，状态码透传；只有 2xx 响应体的顶层 `model` 会回显为下游服务模型名，非 2xx 的上游错误体逐字原样透传。不支持流式。
- **限流、熔断与降级**：与 `/v1/chat/completions` 同一套 60 秒窗口桶（Org、有效用户/项目、密钥层级桶——分组限流与并发上限沿活跃组树继承——密钥 × 下游服务模型、选中的上游模型与并发上限）。嵌入请求没有输出 token，TPM 预留只按估算输入（不叠加默认输出预留）；fallback 候选只保留同一协议族（嵌入）。
- **计费**：嵌入模型默认 `billing_mode: input_only`；200 响应的用量行记 `completion_tokens = 0`、`total_tokens = prompt_tokens`，响应体里的 `usage` 仍保持上游原值。上游未返回 `usage` 时，provider 按输入文本估算兜底。

```bash
curl http://127.0.0.1:8080/v1/embeddings \
  -H "Authorization: Bearer sk-ag-your-data-plane-key" \
  -H "Content-Type: application/json" \
  -d '{"model":"text-embedding-3-small","input":"hello world"}'
```

### POST /v1/images/generations（生图模型）

把 OpenAI 兼容的文生图请求（`prompt` 必填；`size` / `quality` / `n` / `response_format` 等按上游原生语义填写）转发到 `protocol_types` 包含 `openai-images` 的上游。入口与 `/v1/chat/completions` 使用同一条模型解析链（密钥绑定、配额、路由策略、候选集），再请求 `<url>/images/generations`，请求体只把顶层 `model` 替换为解析出的上游 `model_id`。

- **验收基线**：只保证 `POST {base}/images/generations` 路径、鉴权头/自定义头与响应字节透传，不承诺上游属于 gpt-image 系还是 dall-e-2/3 系。不做形态归一：`size` / `quality` / `output_format` / `response_format` 不做枚举校验，不做 `url` ↔ `b64_json` 转换，参数按上游原生语义填写。上游 `url` 按**含 `/v1`** 登记（与 `openai-embeddings` 同口径，见 §9「上游 URL 拼接规则」）。
- **协议守卫**：只接受 `openai-images` 模型；chat / 决策 / 嵌入模型在该入口的候选集里被协议族过滤，返回 `400 no available upstream model for this model`，不会到达上游。`strategy_decision.go` 既有的 non-chat 短路（请求没有 `messages`）同样对生图请求生效，不会发起决策调用。
- **响应**：`Content-Type: application/json`，状态码透传，**响应体逐字节原样写回**（不回显 `model`、不重编码 `data[].b64_json`、不 `sanitizeUsage`）；非 2xx 的上游错误体原样透传。不支持流式；不暴露 `/v1/images/edits` 与 `/v1/images/variations`；不加无版本别名。
- **限流、熔断与降级**：与 `/v1/chat/completions` 同一套 60 秒窗口桶（Org、有效用户/项目、密钥层级桶——分组限流与并发上限沿活跃组树继承——密钥 × 下游模型、选中的上游模型与并发上限）；生图请求没有输出 token，TPM 预留只按 `prompt` 估算输入（UTF-8 字符数 / 4，向上取整，至少 1；不叠加默认输出预留）。fallback 候选只保留 `openai-images` 协议族。
- **计费**：生图模型默认 `billing_mode: input_only`；仅 2xx 时用量行记 `completion_tokens = 0`、`total_tokens = prompt_tokens`。上游 `usage.input_tokens` 映射 `prompt_tokens`，`output_tokens` / `total_tokens` 丢弃，`usage.cost` 存在时仍优先（上游自报成本）；上游未回 `usage`（含只回非 token 字段）时按 `prompt` 估算兜底。
- **大响应**：上游响应经 `ReadUpstreamBody`，**64 MiB** 上限；超限返回明确错误而非静默截断（多图 base64 可能触达）。`url` 与 `b64_json` 由上游决定：网关不做 URL 代理、不落盘、不续期、不做格式转换；上游返回签名 URL 时有效期由上游决定，并把 URL 当作秘密对待。
- **请求体**：默认 200 MiB（`-max-request-body-mb`）；超限返回 `413 request body too large`（不截断）。
- **不采集**：请求日志与 callback 不采集 `/v1/images/generations`（与 `/v1/embeddings` 同口径）。

```bash
curl http://127.0.0.1:8080/v1/images/generations \
  -H "Authorization: Bearer sk-ag-your-data-plane-key" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-image-1","prompt":"雪地里的红狐狸"}'
```

### POST /v1/rerank（重排模型）

把 Cohere 兼容的重排请求（`query` + `documents`，可选 `top_n` / `return_documents` / `rank_fields` 等）转发到 `protocol_types` 包含 `cohere-rerank` 的上游。入口与 `/v1/chat/completions` 使用同一条模型解析链（密钥绑定、配额、路由策略、候选集），再请求 `<url>/rerank`，请求体只把顶层 `model` 替换为解析出的上游 `model_id`。

- **协议守卫**：只接受 `cohere-rerank` 模型；chat / 决策 / 嵌入 / 生图模型在该入口的候选集里被协议族过滤，返回 `400 no available upstream model for this model`，不会到达上游。`strategy_decision.go` 既有的 non-chat 短路（请求没有 `messages`）同样生效，不会发起决策调用。
- **请求与响应**：原始请求字节直传，只替换顶层 `model` 字符串区间，`query` / `documents` / `top_n` 与未知字段（含大整数）保持原样。2xx 响应只把顶层 `model` 回显为下游服务模型名，`results`、`usage`、`provider` 等其余字节原样透传；2xx 但 `results` 为空或缺失也照常透传（该判定只属于连通性探测）；非 2xx 的上游错误体逐字透传。不支持流式；不提供 `/v2/rerank`、无版本别名；不接护栏。
- **限流、熔断与降级**：与 `/v1/chat/completions` 同一套 60 秒窗口桶（Org、有效用户/项目、密钥层级桶——分组限流与并发上限沿活跃组树继承——密钥 × 下游模型、选中的上游模型与并发上限）；重排请求没有输出 token，TPM 预留只按 `query` + `documents` 文本估算（字符串文档取自身、对象文档只取 `text`，忽略 `image`；UTF-8 字符数 / 4，向上取整，至少 1；不叠加默认输出预留）。fallback 候选只保留 `cohere-rerank` 协议族。
- **计费**：重排模型默认 `billing_mode: input_only`；仅 2xx 时用量行记 `completion_tokens = 0`、`total_tokens = prompt_tokens`。上游 `usage.input_tokens`（优先）/ `prompt_tokens` / `total_tokens` 映射输入 token；`usage.cost > 0` 作为上游自报成本；`search_units` 不落库、不参与计价；上游未回 token 字段时按 `query` 与文档文本估算兜底。响应体 `usage` 保持上游原值。
- **大请求/大响应**：请求体默认 200 MiB（`-max-request-body-mb`），超限返回 `413 request body too large`（不截断）；上游响应经 `ReadUpstreamBody`，上限 64 MiB，超限返回明确错误。
- **不采集**：请求日志与 callback 不采集 `/v1/rerank`（与 `/v1/embeddings` 同口径）。
- **手动添加模型**：上游登记 `protocol_types: ["cohere-rerank"]`、`url` 含 `/v1`，再挂到服务模型；控制台中需手动选择 `cohere-rerank`，因为上游发现的 `mode` 不含 `rerank`。

```bash
curl http://127.0.0.1:8080/v1/rerank \
  -H "Authorization: Bearer sk-ag-your-data-plane-key" \
  -H "Content-Type: application/json" \
  -d '{"model":"rerank-v3","query":"什么是网关？","documents":["一个代理","一个 LLM 网关"],"top_n":2}'
```

### POST /v1/decisions 与 POST /v1/systemone（决策模型）

决策模型不生成文本，只回答「有类型的问题」并返回概率。网关同时开放两种协议入口，
任一入口都能落到任一上游格式（跨协议由网关翻译）：

| 入口 | 协议 | 上游 `protocol_types` 取值 | 说明 |
|------|------|-------------------|------|
| `POST /v1/decisions`（别名 `POST /decisions`） | OpenAI Decisions | `openai-decisions` 或 `systemone` | `input` + `questions` 数组 |
| `POST /v1/systemone`（别名 `POST /systemone`） | TypeSafe System One | `systemone` 或 `openai-decisions` | `state` + `questions` 对象 |

两条入口都**不支持流式**：请求体出现 `stream: true` 直接返回 `400`。

这两条入口（以及 `decision` / `llm` 策略发起的内部调用）**不接入**限流；只有
`/v1/chat/completions`、`/v1/messages`、`/v1/responses`、`/v1/embeddings`、`/v1/images/generations` 与 `/v1/rerank` 接入。

#### 请求：OpenAI Decisions 形态

```bash
curl -X POST http://127.0.0.1:8080/v1/decisions \
  -H "Authorization: Bearer sk-ag-xxx" -H "Content-Type: application/json" \
  -d '{"model":"luna","input":"Customer wrote: I was charged twice.",
       "questions":[{"type":"predicate","name":"is_refund","instructions":"Refund request?"},
                    {"type":"choice","name":"dept","instructions":"Team?",
                     "choices":[{"value":"billing"},{"value":"technical"}]},
                    {"type":"score","name":"frustration","instructions":"How angry?",
                     "levels":[{"label":"calm"},{"label":"angry"}]}]}'
```

| 字段 | 规则 |
|------|------|
| `model` | 必填，必须是该密钥绑定的模型名 |
| `input` | 必填；字符串，或 `{role, content}` 消息数组（content 为字符串或 `input_text` / `input_image` part） |
| `questions` | 1..128 项；`type` 为 `predicate` / `choice` / `score` / `box`；`name` 缺省按序号 |
| `questions[].choices` | 2..255 项，`value` 为字符串或布尔，且互不重复 |
| `questions[].levels` | 2..10 项，`label` 必填 |
| `safety_identifier` | 可选；仅在 `openai-decisions` 上游生效，落到 `systemone` 上游返回 400 |

#### 请求：System One 形态

```bash
curl -X POST http://127.0.0.1:8080/v1/systemone \
  -H "Authorization: Bearer sk-ag-xxx" -H "Content-Type: application/json" \
  -d '{"model":"jev","state":"Customer wrote: I was charged twice.",
       "questions":{"is_refund":{"type":"noul","instructions":"Refund request?"},
                    "dept":{"type":"choice","instructions":"Team?","criteria":{"billing":"","technical":""}},
                    "frustration":{"type":"score","instructions":"How angry?","criteria":["calm","angry"]}}}'
```

| 字段 | 规则 |
|------|------|
| `state` | 必填；字符串、对象或数组 |
| `questions` | 对象，1..128 个 key（**key 的顺序即答案顺序**）；`type` 为 `noul` / `choice` / `score` / `box` |
| `questions[].criteria` | choice：1..255 个 key；score：1..10 个字符串 |
| `images` / `assets` | 可选；`assets` 无法翻译到 `openai-decisions` 上游，跨协议时返回 400 |

两种入口的 `type` 互不通用：在 `/v1/decisions` 上写 `noul`、在 `/v1/systemone` 上写
`predicate` 都会返回 400，并提示应使用的等价类型。

#### 响应

响应永远与**入口**协议一致：

- `/v1/decisions`：`answers` 为数组，顺序与请求 `questions` 一致，每项带 `name` 与 `type`；
- `/v1/systemone`：`answers` 为对象，key 与请求 `questions` 一致。

两边都保留上游 `usage`（`input_tokens` / `output_tokens` / `total_tokens`）。上游拒答时：
OpenAI 入口返回 `{"type":"refusal","name":...}`；System One 上游的 422 `decision_refused`
原样透传到客户端。

#### 跨协议映射

| 概念 | OpenAI Decisions | System One |
|------|------------------|------------|
| 上下文 | `input`（字符串或消息数组） | `state`；消息数组按 `\n\n` 拍平成字符串 |
| 二元判断 | `predicate` → `probability` | `noul` → `noul` |
| 多选 | `choices[{value,description}]`（value 可为布尔） | `criteria{key: description}`（key 恒为字符串） |
| 打分 | `levels[{label,description}]` | `criteria: [label, ...]` |
| 框选 | `box` | `box` |

有损字段一律 400，不静默丢弃：`assets`（→ OpenAI）、`safety_identifier`（→ System One）、
`input` 里非 `user` / `system` / `developer` 角色的消息。

#### 用量计费

决策模型的 `ai_model.billing_mode` 默认 `input_only`：用量表记
`completion_tokens = 0`、`total_tokens = prompt_tokens`，响应体里的 `usage` 仍是上游原值。
显式设成 `per_token` 时按上游返回值如实记账。

### A2A Agent 数据面

管理面登记的 Agent（见 §3.16）通过 `/a2a/{name}` 对外提供。路由始终注册；数据面只会
访问已启用的 Agent。

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/a2a/{name}/.well-known/agent-card.json` | 改写后的 Agent 卡片（新版发现路径） |
| GET | `/a2a/{name}/.well-known/agent.json` | 同一张卡片，旧版发现别名 |
| POST | `/a2a/{name}` | A2A JSON-RPC 2.0 转发；请求体上限 8 MiB |

- 以数据面密钥（`sk-ag-…`）鉴权：`x-api-key` 优先，其次 `Authorization: Bearer`。
  缺少 token 返回 `401 missing API key`；密钥不存在、已禁用或已过期，或其属主用户不存在、已禁用，
  返回 `401 invalid API key`（过期时另发一次 `key.expired` 事件）。401 响应带 `WWW-Authenticate: Bearer` 认证挑战。
- 密钥必须通过 `api_key_agents` 被授予该 Agent（通过 §3.3 密钥的 `agents` 字段写入），
  否则返回 `403 agent is not available to this key`。未登记或已停用的 Agent 返回
  `404 agent not found`。`POST /a2a/{name}` 的 401 / 403 / 404 与 500 使用 JSON-RPC 2.0
  错误对象（`error.code = -32010`，`id = null`），卡片发现端点仍用统一错误结构。
  `-32010` 位于 A2A 0.3 §8.2 / 1.0 §9.5 为实现自定义保留的 `-32000`~`-32099` 区段，
  表示「网关在转发前拒绝请求」。
- 卡片按每次请求改写，形状由登记时得到的协议版本决定（主版本 ≥ 1 为 A2A 1.0，否则为 0.3）：
  接口一律指向 `{scheme}://{host}/a2a/{name}`，安全方案换成 `AIGateApiKey` bearer，移除上游
  `signatures`。0.3 卡片输出 `url` / `preferredTransport` / `protocolVersion` / `security` 与
  OpenAPI 3.0 形状的 `securitySchemes`，并移除 `supportedInterfaces`；1.0 卡片输出
  `supportedInterfaces` / `securityRequirements` 与判别联合形状的 `securitySchemes`，并移除
  0.3 专属字段。`protocolVersion` 与接口版本统一规范化为 `Major.Minor`（不带 patch 段），
  `supportsAuthenticatedExtendedCard` 在 0.3 卡片中强制为 `false`。网关以 `r.TLS`/`r.Host`
  推导 scheme/host，不信任 `X-Forwarded-*`。
- 卡片端点返回 `ETag`（卡片内容哈希）与 `Cache-Control: private, max-age=300`；用
  `If-None-Match` 命中时返回 `304 Not Modified`。
- `POST /a2a/{name}` 把 JSON-RPC 信封转发到发现时选定的上游 JSON-RPC 地址。上游状态码与响应体
  （含 SSE）原样透传；响应带 `X-AIGate-Request-Id`，与 `agent_calls.request_id` 一致。
  非法 JSON-RPC 信封或超限请求体由网关返回 JSON-RPC 错误体，而非统一错误结构。
- 版本协商：空的 `A2A-Version` 按 `0.3` 解释；与接口声明版本（`Major.Minor`）不匹配时返回
  `400 Bad Request` 与 `error.code = -32009`（`VersionNotSupportedError`），不转发到上游。
  patch 段不参与协商。全部 `A2A-*` service parameter 头（如 `A2A-Extensions`）原样透传，
  `A2A-Version` 规范化为 `Major.Minor` 后转发。
  调用异步写入 `agent_calls` 审计；保留期由 `-agent-call-retention-days` 控制
  （默认 30，`0` = 永久保留）。

## 3. 管理面

所有 `/admin/*` 路由都要求 `Authorization: Bearer <ADMIN_TOKEN>`，且该 token 属于
`role=admin` 或 `role=group_admin` 用户。全局路由（设置、模型、凭据、webhook、护栏、
MCP 服务器、Agent、全局用量/审计、分组的创建与删除、分组与项目管理员任命）仅允许 `admin`，
`group_admin` 访问会得到 `403 insufficient role`。部门范围路由还接受 `group_admin`，
并把目标限制在其绑定的分组及其全部子分组内：`GET/PUT /admin/user-groups`、
`GET /admin/user-groups/{id}`、`GET /admin/user-groups/{id}/quota`、分组成员增删、
`GET /admin/users`、`PUT /admin/users/{id}`、
`GET /admin/service-models`（只读）、`/admin/projects*`、`/admin/quota-requests*`（仅按路由分组精确匹配，见 §3.18）
以及密钥相关路由（仅属主为范围内的项目）。范围外目标按不存在响应。`project_admin` token 不具备任何管理面访问权限，访问任意
`/admin/*` 路由都返回 `403 insufficient role`。路径 `{id}` 必须为正整数；非数字或 0 返回
`400 invalid <model|credential|key|user|group|project|webhook|service model|target|quota request> id`。目标不存在返回
`404 <model|credential|key|user|group|project|webhook|service model|target> not found`。

`401` 与 `403` 的语义见附录「鉴权失败语义」。

上游模型（§3.1）与下游服务模型（§3.11）是同一张 `ai_model` 表的两类行，由 `model_type`
（`up` | `down`）区分，并经由两条按它过滤的资源路径提供。上游行的 `ai_model.protocol_type`
列保存协议集合（JSON 字符串数组；`down` 行为空串），管理面模型响应把它输出为数组字段
`protocol_types`，并带只读的 `kind`。
同时还会返回由协议族派生的只读 `mode`：上游模型响应与服务模型列表返回它，单资源服务模型响应省略。

### 3.1 上游模型

**上游供应商模型**是一行可直连的上游部署：供应商 + 单凭据 + 单上游 `model_id`；它与下游服务模型
（§3.11）共用同一张 `ai_model` 表，由 `model_type` 区分（上游行 `up`，下游行 `down`），一行
只能是其一。管理面保留两条资源路径（`/admin/provider-models` 与 `/admin/service-models`），各自
按 `model_type` 过滤同一张表。模型对象的字段（`/admin/provider-models*` 路由返回 `kind: "up"` 的行）：

> **软删除**：本节资源的删除接口均为逻辑删除——行保留在库中（`deleted_at` 记删除时间），不是物理删除，可由运维恢复。

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | integer | 服务端分配。 |
| `kind` | string | 只读资源种类：本资源为 `up`（§3.11 的下游服务模型响应返回 `down`）。两者共用 `ai_model`。 |
| `provider` | string | 自由标签。 |
| `model_id` | string | 发给上游的模型标识。 |
| `model_name` | string | 展示名。 |
| `url` | string | 上游基础地址。 |
| `credential_id` | integer | 引用的凭据 ID；`0` 表示未引用。 |
| `protocol_types` | string[] | 上游协议集合（落库为 `ai_model.protocol_type` 的 JSON 字符串数组）：取值 `openai-completions`、`anthropic-messages`、`openai-responses`、`openai-decisions`、`systemone`、`gemini-generate-content`、`openai-embeddings`、`openai-images`、`cohere-rerank`。仅三种对话协议（`openai-responses`、`anthropic-messages`、`openai-completions`）允许多值，服务端去重并按该优先级排序；其它协议为单元素集合。转发时按下游入口协议从集合中选择：命中入口协议则直通，否则按同一优先级选一个转换目标。同时决定 `url` 的拼接方式（见 §9「运行须知」）。 |
| `mode` | string | 只读模型类型，由 `protocol_types` 的协议族派生：`chat`、`embedding`、`decisions`、`image` 或 `rerank`（`openai-decisions` / `systemone` → `decisions`；`openai-images` → `image`；`cohere-rerank` → `rerank`）。与 `GET /v1/models` 的 `mode` 同源同值。 |
| `billing_mode` | string | 计费口径：`per_token`（默认，如实记账）或 `input_only`（completion 记 0）。决策类协议（`openai-decisions` / `systemone`）、`openai-embeddings`、`openai-images` 与 `cohere-rerank` 创建时缺省为 `input_only`。 |
| `custom_http_headers` | object \| null | 允许透传的头（字符串值）。 |
| `compat_options` | object | `/v1/responses` 的模型兼容选项（见 §2 `POST /v1/responses`「模型兼容选项」）；未配置时为 `{}`。 |
| `quota_day` | integer | 模型级日 token 配额；`-1` 表示不限。 |
| `rpm_limit` | integer | 该上游模型的每分钟请求数；`0` = 不限。计入独立的一组 60 秒桶（见 §2「429 限流」）。 |
| `tpm_limit` | integer | 该上游模型的每分钟 token 数；`0` = 不限。准入时预留、请求结束时按真实用量结算。 |
| `enabled` | bool | 禁用后立即不可路由。 |
| `currency` | string | 计价币种（ISO 4217）。`""` 表示未配置，该模型不参与金额记账（见 §3.10「计费与金额」）。 |
| `enable_peak_pricing` | bool | 峰谷定价开关（默认 `false`）。关闭时时段维度固定为 `""`，只使用基础价与 `period=""` 的通配费率行（忽略 `peak` / `offpeak` 行）。 |
| `use_upstream_cost` | bool | 是否优先采信上游自报的 `usage.cost`（默认 `true`）。开启且上游自报 `cost > 0` 时直接采用，不再按价目自算。 |
| `context_window` | integer | 上下文窗口 token 数；`0` 表示未配置。纯能力声明，经 `GET /v1/models` 下发。 |
| `max_output_tokens` | integer | 模型单次最多能产出的 token 数；`0` 表示未配置。纯能力声明，经 `GET /v1/models` 下发，**不参与任何强制逻辑**（输出上限只由密钥级 `max_tokens` 决定）。 |
| `supports_image` | bool | 是否支持图片输入。纯能力声明，不拦截含图请求。 |
| `effort_levels` | string[] | 支持的 `reasoning_effort` 等级，按阶梯升序归一化（`none`、`minimal`、`low`、`medium`、`high`、`xhigh`、`max`）；`[]` 表示未配置。纯能力声明，不按等级校验请求。 |
| `current_price` | object \| null | 当前生效的价目快照（`effective_at` 不晚于当前时刻的最新一条）；无价目时为 `null`。形状同价目行（含 `base` 与 `rates`，见 §3.10）。单模型读取、列表与模型组接口均会填充，包括 `GET /admin/provider-models`。 |
| `created_at` / `updated_at` | string | RFC 3339 时间戳。 |

`api_key` **绝不**出现在任何响应中：上游模型行不保存密钥。上游密钥从 `credential_id`
的凭据首条 header 密钥实时解析（§3.2）；凭据缺失、禁用或解密失败使该候选在数据面不可用
（`slog.Warn`，顺延下一个候选）。

创建上游模型时会为它的 `(provider, model_id)` 模型组确保一个**自动创建的服务模型**，并把
组内变体作为 `auto_created=true` 的关联边挂到它下面（见 §3.11「自动创建的服务模型」）。
创建模型组、新增变体时同样会执行该 ensure。通过 `PUT /admin/provider-models/{id}` 修改
`provider` / `model_id` 按 §3.11 的重命名规则维护自动归属（旧身份仍有其他行时旧组保留自动
实例、只把该行改挂目的地实例；最后一行重命名迁移归属键；目的地 key 冲突时改挂既有目的地
实例并保留旧实例、记录 warning）。删除模型行或变体行时，先清理它自己的
`auto_created=true` 关联边；剩余手工边仍以 `409` 拒绝删除，此情形下自动服务模型保留。
否则若自动服务模型（`auto_key` 非空）的候选边归零且无其他路由以其为候选目标，则在同一事务内
级联删除该自动服务模型及其附属数据（详见 §3.11）。

#### POST /admin/provider-models

| 字段 | 类型 | 必填 | 默认值 | 说明 |
|------|------|------|--------|------|
| `provider` | string | 否 | `""` | |
| `model_id` | string | **是** | — | 去空白后必须非空。 |
| `model_name` | string | 否 | `""` | |
| `url` | string | **是** | — | 去空白后必须非空。 |
| `credential_id` | integer | 否 | `0` | 必须引用存在的凭据，否则 `400 credential <id> not found`。 |
| `protocol_types` | string[] | **是** | — | 新上游行的协议集合（写入 `ai_model.protocol_type` 列；**响应**字段同名 `protocol_types`）。单协议传单元素数组；仅 `openai-responses`、`anthropic-messages`、`openai-completions` 三种对话协议允许多元素，混合协议族或未知取值返回 `400`。服务端去重并按 Responses > Messages > Completions 排序。合法取值：`openai-completions`、`anthropic-messages`、`openai-responses`、`openai-decisions`、`systemone`、`gemini-generate-content`、`openai-embeddings`、`openai-images`、`cohere-rerank`。 |
| `billing_mode` | string | 否 | 按 `protocol_types` 推 | `per_token` 或 `input_only`；决策、嵌入、生图与重排模型缺省为 `input_only`。 |
| `custom_http_headers` | object | 否 | 无 | 字符串值的 JSON 对象；`null` 存为空值。 |
| `compat_options` | object | 否 | `{}` | 严格校验：未知字段或越界取值返回 `400`，文案指明字段（如 `compat_options.responses_route must be one of: chat, messages`）。 |
| `quota_day` | integer | 否 | `-1` | |
| `rpm_limit` | integer | 否 | `0` | 该上游模型的每分钟请求数；`0` = 不限。负值 → `400 rpm_limit must not be negative`。 |
| `tpm_limit` | integer | 否 | `0` | 该上游模型的每分钟 token 数；`0` = 不限。负值 → `400 tpm_limit must not be negative`。 |
| `enabled` | bool | 否 | `true` | |
| `currency` | string | 否 | `""` | 计价币种，ISO 4217 三位字母（大小写不敏感，归一为大写）。否则返回 `400 currency must be a 3-letter ISO 4217 code`。 |
| `enable_peak_pricing` | bool | 否 | `false` | |
| `use_upstream_cost` | bool | 否 | `true` | |
| `context_window` | integer | 否 | `0` | 必须 `>= 0`，否则 `400 context_window must not be negative`。 |
| `max_output_tokens` | integer | 否 | `0` | 必须 `>= 0`，否则 `400 max_output_tokens must not be negative`。 |
| `supports_image` | bool | 否 | `false` | |
| `effort_levels` | string[] | 否 | `[]` | 未知取值或重复取值返回 `400`。大小写不敏感，按阶梯升序落库。 |

```bash
curl -X POST http://127.0.0.1:8080/admin/provider-models \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{
    "provider": "zhipu",
    "model_id": "glm-5.1",
    "model_name": "GLM-5.1",
    "url": "https://open.bigmodel.cn/api/paas/v4",
    "credential_id": 1,
    "protocol_types": ["openai-completions"],
    "quota_day": -1,
    "enabled": true
  }'
```

响应 `201 Created` —— 上述模型对象。自动服务模型及 `auto_created=true` 关联边在同一事务内
写入；若默认名与既有服务模型冲突，创建仍成功，自动 ensure 跳过并记录 warning（见 §3.11）。

| 状态码 | 条件 |
|--------|------|
| 201 | 已创建。 |
| 400 | JSON 非法；`model_id` 为空；`url` 为空；`protocol_types` 非法（空、未知或混合协议族）；`custom_http_headers` 格式错误；`credential_id` 不存在；`rpm_limit` / `tpm_limit` 为负（`... must not be negative`）。 |
| 401 / 403 | 鉴权 / 授权失败。 |
| 500 | 数据库错误。 |

#### GET /admin/provider-models

响应 `200 OK`：

```json
{"models": [ /* 模型对象 */ ]}
```

无模型时数组为 `[]`。每个模型对象的 `current_price` 都会填充（当前生效的快照，或 `null`），与单模型读取一致。

#### GET /admin/provider-models/{id}

响应 `200 OK` —— 单个模型对象；不存在时 `404 model not found`。

#### PUT /admin/provider-models/{id}

局部更新：只修改请求体中出现的字段（未出现的不动）。
修改 `provider` 和/或 `model_id` 按 §3.11 的自动归属规则处理：旧身份仍有其他行时旧组保留
自动实例、只把该行改挂目的地实例；最后一行重命名迁移归属键（保留实例名与已有边）；目的地
key 已被占用时由既有目的地实例接管该行并保留旧实例、记录 warning。

| 字段 | 类型 | 说明 |
|------|------|------|
| `provider` | string | |
| `model_id` | string | 为空返回 `400`。 |
| `model_name` | string | |
| `url` | string | 为空返回 `400`。 |
| `credential_id` | integer | `> 0` 必须引用存在的凭据；`0` 解除引用。 |
| `protocol_types` | string[] | 协议集合（落库到 `ai_model.protocol_type`）。必须是合法枚举；单元素可为任意协议，多元素仅限三种对话协议；服务端去重并按 Responses > Messages > Completions 排序。 |
| `billing_mode` | string | `per_token` 或 `input_only`；校验同创建。 |
| `custom_http_headers` | object \| null | 对象则替换；`null` 清空。 |
| `compat_options` | object \| null | 对象则整体替换；`null` 或 `{}` 清空；校验同创建。 |
| `quota_day` | integer | |
| `rpm_limit` | integer | `>= 0`；`0` = 不限。负值 → `400 rpm_limit must not be negative`。 |
| `tpm_limit` | integer | `>= 0`；`0` = 不限。负值 → `400 tpm_limit must not be negative`。 |
| `enabled` | bool | |
| `currency` | string | ISO 4217 三位字母；`""` 清除计价币种。改动后立即失效该模型的计价缓存，且不改写已记账的历史行。 |
| `context_window` | integer | `>= 0`。 |
| `max_output_tokens` | integer | `>= 0`；`0` 清除模型级上限（密钥级上限仍生效）。 |
| `supports_image` | bool | |
| `effort_levels` | string[] | 整体替换；`[]` 清除。校验同创建。 |
| `enable_peak_pricing` | bool | |
| `use_upstream_cost` | bool | |

```bash
curl -X PUT http://127.0.0.1:8080/admin/provider-models/1 \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"enabled": false}'
```

响应 `200 OK` —— 更新后的模型对象。

| 状态码 | 条件 |
|--------|------|
| 200 | 已更新。 |
| 400 | JSON 非法；`model_id`/`url` 为空；`protocol_types` 非法（空、未知或混合协议族）；`custom_http_headers` 格式错误；`credential_id` 不存在；`rpm_limit` / `tpm_limit` 为负（`... must not be negative`）；id 非法；跨协议族（chat / embedding / rerank / decisions / image）改 `protocol_types`（协议）而该模型仍被下游服务模型的**手工**关联边（`auto_created=false`）引用（`upstream model is a target of N service model(s); detach it before changing protocol_types family`）。自动创建边不阻塞。 |
| 404 | 模型不存在。 |

#### DELETE /admin/provider-models/{id}

删除上游模型。同一事务内先清理由自动创建流程产生的关联边（`auto_created=true`）；若仍有
**手工**关联边引用该行，则什么都不删并返回 `409`，需先解除这些手工边。若删边后某个自动创建的
服务模型（`auto_key` 非空）的候选边归零、且没有其他路由以其为候选目标，则在同一事务内**级联
删除**该自动服务模型及其附属数据（密钥绑定、密钥级模型限流、`scope=model` 护栏绑定）；手工创建的
服务模型（`auto_key` 为空）不在此列。

删除会在同一事务内**级联**清理该模型的价目快照与费率行，即使历史 `llm_usage_logs.price_id`
引用了这些快照；用量明细行与 `ai_model_price_corrections` 纠错审计行保留。直接调用
`DELETE /admin/model-prices/{id}` 仍保留 `409` 已计费用量保护。

响应 `200 OK`：

```json
{"ok": true}
```

| 状态码 | 条件 |
|--------|------|
| 200 | 已删除；价目快照与费率行在同一事务内级联删除（即使有历史用量引用；用量与纠错审计行保留）。 |
| 400 | id 非法。 |
| 404 | 模型不存在。 |
| 409 | `provider model is referenced by N service model target(s); detach them before deleting`（自动边已排除后统计的剩余手工边）。 |

#### POST /admin/provider-models/{id}/connectivity

以最小请求（单条 user 消息，要求模型只回一个 `hello`，`max_tokens=8`）探测上游，验证地址可达、凭据有效且模型可调用。

按模型的协议族分派：生图模型（`openai-images`）退化为一次 `/v1/models` **可达性检查**，不发送真实生图请求、不产生真实计费；成功时 `reply` 为固定文案
`reachability check only: /v1/models responded, this does not guarantee image generation will succeed`
——**生图模型的连通性 = 可达性检查，不代表模型可成功出图**。其余协议族的探测口径不变。

重排模型（`cohere-rerank`）发送一次最小 `/rerank` 请求（`query: "hello"`、`documents: ["world"]`、`top_n: 1`），响应须为合法 JSON 且 `results` 非空才算成功（`reply` 为 `rerank ok`）；这是真实上游调用，**可能产生上游费用**。

**探测完成时以 HTTP `200` 返回**，成功/失败体现在 body 的 `ok`：

| Body | 含义 |
|------|------|
| `{"ok": true, "latency_ms": N, "reply": "hello", "upstream_id": "…", "upstream_model": "…"}` | 成功。`latency_ms` 是完整往返毫秒数（读完响应体才计时，不是收到响应头就停），取整且至少为 `1`；`reply` 为上游真实返回的助手文本；`upstream_id`/`upstream_model` 是上游自报的请求 id 与模型名，便于和上游日志对齐。 |
| `{"ok": false, "error_kind": "…", "message": "…"}` | 失败。`error_kind` 为封闭枚举，`message` 为人类可读原因。 |

`error_kind` 取值：

| 取值 | 原因 |
|------|------|
| `network_unreachable` | DNS/连接/TLS/超时，或被 SSRF 拦截（默认兜底项）。 |
| `invalid_api_key` | 上游拒绝凭据。 |
| `forbidden` | 上游禁止该请求。 |
| `rate_limited` | 上游对探测限流。 |
| `upstream_server` | 上游返回 5xx。 |
| `upstream_client` | 上游返回其它 4xx。 |

模型没有 `credential_id` 引用时，探测不会发送 `Authorization` 头；上游若因此回 401，
`error_kind` 仍是 `invalid_api_key`，但 `message` 末尾会补一句
`no upstream API key is configured for this model ...`，提示这是本地未配置密钥而非密钥填错。
空密钥本身不判失败（本地 Ollama / vLLM 等常无需鉴权）。

出站请求复用数据面一致的 SSRF 防护：私网/回环上游默认被拒绝，显式
`-allow-private-upstreams=true`（或 `-dev`）才放行；被拦截时归类为
`network_unreachable`。上游密钥从凭据首条 header 密钥实时解析；解析失败属服务端配置问题，
按 `500` 返回而非探测结果。

路径 id 非法（`400`）、模型不存在（`404`）与凭据/密钥解析失败（`500`）走统一错误体。

| 状态码 | 条件 |
|--------|------|
| 200 | 探测完成（无论 `ok` 真假）。 |
| 400 | id 非法。 |
| 404 | 模型不存在。 |
| 500 | 凭据/密钥解析失败。 |

#### POST /admin/provider-models/discover

用一把密钥向上游查询可用模型 ID，供管理界面列出候选模型，避免手工抄写 `model_id`。

请求体：

| 字段 | 类型 | 说明 |
|------|------|------|
| `model_type` | string，必填 | `openai-completions`、`anthropic-messages`、`openai-responses`、`openai-decisions`、`systemone`、`gemini-generate-content`、`openai-embeddings`、`openai-images` 或 `cohere-rerank`。 |
| `url` | string，必填 | 与 `model.url` 语义一致；三种对话协议共用 BaseUrl（去掉末尾 `/`；路径以 `/v1`、`/v4` 等版本段结尾时保留该段并直接拼协议尾路径，否则先补 `/v1`），`gemini-generate-content` 是带 `/v1beta` 的 base。 |
| `api_key` | string，可选 | 直接使用（适用于尚未落库的新密钥）；保留兼容。 |
| `credential_id` | number，可选 | 改用已保存凭据的第一个 header 密钥；`0` 表示不使用凭据。 |

两种密钥来源都是可选的；同时给时以 `api_key` 为准。当 `api_key` 为空且 `credential_id` 为 `0`（或未传）时，以匿名请求上游 `/models`，不发送 `Authorization` 头。

返回沿用连通性探测的口径：探测完成时返回 HTTP `200`，成功/失败体现在 body：

| Body | 含义 |
|------|------|
| `{"ok": true, "models": ["gpt-4o", …]}` | 上游 `/models` 返回的模型 ID 列表。 |
| `{"ok": false, "error_kind": "…", "message": "…"}` | `error_kind` 与连通性探测同一枚举。 |

成功时还会返回 `model_info`：解析后的能力真值形状数组（`id`，以及可选的 `name`、
`context_window`、`max_output_tokens`、`supports_image`、`effort_levels`、`mode`），与 `models` 一一对应、
顺序一致；只包含上游确实声明过的字段，上游只给 id 时每项也只有 `id`。`models` 仍是
`string[]`，失败响应不变。解析器同时接受 DeepSeek 标准格式、能力字段格式以及
OpenAI / Anthropic / Gemini 的老形状，把各路别名归一到这一套字段。

`mode` 取自上游模型项的 `mode`（别名优先级 `mode` > `model_info.mode` > `architecture.mode`），
只保留 `chat` / `embedding` / `decisions` 三种；上游的 `evaluation` 归一为 `decisions`，
缺失或未知值省略该字段（如上游未返回 `mode` 的模型）。**discover 的 `mode` 不会返回
`image` 或 `rerank`**（上游声明的 `mode` 归一化只有这三种，与 `/v1/models` 的 `mode` 枚举不同）；
生图模型需在控制台手动选择 `openai-images` 协议，重排模型需手动选择 `cohere-rerank` 协议。新建供应商时，控制台按此字段自动
选择模型协议：`embedding` → `openai-embeddings`，`decisions` → `openai-decisions`，其余沿用
表单选择的协议。

出站请求复用数据面 SSRF 防护：私网/回环地址默认被拒绝，显式 `-allow-private-upstreams=true`（或 `-dev`）才放行；被拦截时归类为 `network_unreachable`。

| 状态码 | 条件 |
|--------|------|
| 200 | 探测完成（无论 `ok` 真假）。 |
| 400 | `model_type`/`url` 非法，或正数 `credential_id` 对应的凭据没有 header 密钥。 |
| 404 | 正数 `credential_id` 不存在。 |

#### POST /admin/provider-models/probe-protocols

用 BaseUrl 与凭据探测供应商实际支持哪些对话协议端点，供控制台在添加或编辑供应商时预选协议。
只对 `openai-completions`、`anthropic-messages`、`openai-responses` 三个对话协议端点各发一次
空对象 `POST {}`，不消耗推理 token。探测结果仅作预填建议，用户可手动调整后再保存。

请求体：

| 字段 | 类型 | 说明 |
|------|------|------|
| `url` | string，必填 | 上游 BaseUrl。三种对话协议共用同一 BaseUrl；会去掉末尾 `/`，保留 `/v1`、`/v4` 等版本段，没有版本段时补 `/v1`。 |
| `api_key` | string，可选 | 尚未落库的临时明文密钥；与 `credential_id` 同时给出时以它为准。 |
| `credential_id` | number，可选 | 改用已保存凭据的第一个 header 密钥；`0` 表示不使用凭据。 |

端点判定口径：

| 上游响应 | `supported` | `error` | 说明 |
|----------|-------------|---------|------|
| `404` / `405` / `501` | `false` | 空 | 端点不存在，不算探测错误 |
| `5xx`、网络错误、超时或 SSRF 拦截 | `false` | 非空英文原因 | 该端点探测失败 |
| 其它状态码（如 `400`、`401`、`429`） | `true` | 空 | 端点存在；鉴权或参数不影响支持判定 |

探测完成后返回 HTTP `200`（入参非法返回 `400`，凭据不存在返回 `404`），body：

```json
{
  "protocols": ["openai-responses", "anthropic-messages", "openai-completions"],
  "results": [
    {"protocol": "openai-responses", "supported": true, "status": 401},
    {"protocol": "anthropic-messages", "supported": false, "status": 500, "error": "upstream returned status 500"},
    {"protocol": "openai-completions", "supported": false}
  ]
}
```

`protocols` 只含确认支持的协议，按 Responses > Messages > Completions 排序，全部不支持时为空数组 `[]`；
`results` 固定包含三个端点且顺序相同。部分端点失败不影响其余端点结果。

出站请求复用数据面 SSRF 防护：私网/回环上游默认被拒绝，显式 `-allow-private-upstreams=true`（或 `-dev`）才放行。

| 状态码 | 条件 |
|--------|------|
| 200 | 探测完成（无论是否支持、是否有个别端点失败）。 |
| 400 | JSON 非法、缺少 `url`，或正数 `credential_id` 对应的凭据没有 header 密钥。 |
| 404 | 正数 `credential_id` 不存在。 |

#### GET /admin/provider-catalog

返回编译进二进制的内置供应商与模型目录：从嵌入数据加载的只读快照，不访问数据库、
不发起外部请求。控制台与 `aigatectl provider-catalog list` 用它预填供应商与模型表单。
鉴权与权限口径与其它 `/admin/provider-*` 接口一致（admin token 或管理员会话 cookie）。

响应字段：

| 字段 | 类型 | 说明 |
|------|------|------|
| `version` | string | 目录快照版本号。 |
| `providers` | object[] | 内置供应商列表。 |
| `providers[].key` | string | 供应商唯一键（小写标识，如 `openai`）。 |
| `providers[].name` | string | 供应商展示名。 |
| `providers[].default_url` | string | 默认上游 BaseUrl。 |
| `providers[].protocols` | string[] | 供应商默认协议列表（用于预填）。 |
| `providers[].models` | object[] | 该供应商的内置模型清单。 |
| `models[].id` | string | 发往上游的模型 id。 |
| `models[].name` | string | 模型展示名。 |
| `models[].protocols` | string[] | 该模型支持的协议。 |
| `models[].context_window` | integer | 上下文窗口（token 数；未知为 `0`）。 |
| `models[].max_output_tokens` | integer | 最大输出 token 数（未知为 `0`）。 |
| `models[].supports_image` | boolean | 是否支持图片输入。 |
| `models[].effort_levels` | string[] | 支持的推理强度档位。 |
| `models[].pricing` | object，可选 | 每百万 token 的参考价，基础字段是 `pricing.currency` 币种的十进制字符串（缺失字段为空串）；模型没有参考价时省略整个对象。 |
| `models[].pricing.currency` | string | 币种代码：`USD`，7 家国产供应商为 `CNY`。 |
| `models[].pricing.{input,output,cache_read,cache_write}_per_million` | string | 平时价（无峰谷时的常规价、有峰谷时的波谷价）与首档价；有 `rates` 时作为上下文分档的兜底。 |
| `models[].pricing.peak_hours` | object，可选 | 高峰时段配置（`timezone` 与 `windows[]`，窗口含 `workdays` 或 `days` 及 `start`/`end`）；有 `period="peak"` 费率时出现。 |
| `models[].pricing.rates` | object[]，可选 | 扩展费率：`component`（`input`/`output`/`cache_read`/`cache_write`）、`period`（空串为上下文分档，`peak` 为峰值价）、`context_min_tokens`、`amount_per_million`。 |

响应示例：

```json
{
  "version": "2026-12-25",
  "providers": [
    {
      "key": "openai",
      "name": "OpenAI",
      "default_url": "https://api.openai.com/v1",
      "protocols": ["openai-completions"],
      "models": [
        {
          "id": "chat-latest",
          "name": "chat-latest",
          "protocols": ["openai-completions"],
          "context_window": 272000,
          "max_output_tokens": 128000,
          "supports_image": true,
          "effort_levels": [],
          "pricing": {
            "currency": "USD",
            "input_per_million": "5",
            "output_per_million": "30",
            "cache_read_per_million": "0.5",
            "cache_write_per_million": ""
          }
        }
      ]
    }
  ]
}
```

模型带峰值价或上下文分档时，`pricing` 还会携带如下可选字段（示意）：

```json
{
  "currency": "CNY",
  "input_per_million": "4.5",
  "output_per_million": "13.5",
  "cache_read_per_million": "0.15",
  "cache_write_per_million": "",
  "peak_hours": {
    "timezone": "Asia/Shanghai",
    "windows": [
      { "workdays": true, "start": "09:00", "end": "12:00" },
      { "workdays": true, "start": "14:00", "end": "18:00" }
    ]
  },
  "rates": [
    { "component": "input", "period": "peak", "context_min_tokens": 0, "amount_per_million": "9" },
    { "component": "output", "period": "peak", "context_min_tokens": 0, "amount_per_million": "27" },
    { "component": "input", "period": "", "context_min_tokens": 128000, "amount_per_million": "10" }
  ]
}
```

`peak_hours` 与 `period="peak"` 费率总是同时出现。四个基础字段是平时价（或波谷价）与首档价；
`period=""` 的费率在达到 `context_min_tokens` 后覆盖基础字段。

| 状态码 | 条件 |
|--------|------|
| 200 | 返回目录快照。 |
| 401 | 缺少或无效凭据。 |
| 403 | 已鉴权但不是管理员。 |

#### 模型组

**模型组**是共享 `(provider, model_id)` 的一组上游 `ai_model` 行（`model_type='up'`）：一个逻辑上游模型可带一个或多个凭据/URL 变体。每个变体仍是一行普通的上游模型；下文 `{id}` 可以是组内任意一行的 ID，服务端按该行的 `(provider, model_id)` 解析整组。

**字段归属：**

- **模型级（组共享）字段** —— `model_name`、`protocol_types`、`billing_mode`、`custom_http_headers`、`compat_options`、`quota_day`、`rpm_limit`、`tpm_limit`、`currency`、`enable_peak_pricing`、`use_upstream_cost`、`context_window`、`max_output_tokens`、`supports_image`、`effort_levels` —— 每组只配置一次，并在同一事务内写入全部变体行。
- **变体级字段** —— `credential_id`、`url`、`enabled` —— 属于各自行；通过新增变体或 `PUT /admin/provider-models/{id}` 维护，组更新接口不会修改它们；`enabled` 也可在创建模型组时设置（作用于全部新建变体）。
- `provider` 与 `model_id` 是组身份，组更新接口不接收也不修改它们。

模型组的所有写操作都在单个事务内完成：要么全部变体成功，要么全部不生效。删除组会在同一事务内删除全部变体及其价目快照；只要有变体仍被下游服务模型的关联边引用，就整体拒绝。组价目的新增/删除/纠错同样事务性作用到每个变体；新增变体时对组加锁，串行化同组并发写，避免重复凭据校验被绕过。

##### POST /admin/provider-model-groups

按去重后的 `credential_ids` 每条创建一个变体。请求体字段与 `POST /admin/provider-models` 相同，只是用 `credential_ids` 取代 `credential_id`，其余字段应用到每个创建行。`model_id`、`url`、`protocol_types` 与 `credential_ids` 必填；`provider` 可选，缺省为空串 `""`。

`credential_ids` 必须是非空数组；重复 ID 去重并保留首次出现顺序；`0`（无凭据）不能与正数 ID 混用；每个正数 ID 必须引用存在的凭据（否则 `400 credential <id> not found`）。

响应 `201 Created`：

```json
{"models": [ /* 每个去重后的 credential_id 对应一个模型对象，顺序一致 */ ]}
```

该模型组的自动服务模型以及每个新建变体对应的 `auto_created=true` 关联边在同一事务内
ensure；名称冲突只跳过并告警（见 §3.11）。

| 状态码 | 条件 |
|--------|------|
| 201 | 已创建。 |
| 400 | JSON 非法；必填字段缺失/非法；`credential_ids` 为空；`0` 与真实凭据混用；凭据不存在。 |
| 401 / 403 | 鉴权 / 授权失败。 |
| 409 | 相同 `provider` 与 `model_id` 的模型组已存在。 |
| 500 | 数据库错误。 |

##### PUT /admin/provider-model-groups/{id}

在一个事务内把请求体里的模型级字段应用到组内全部变体，并返回更新后的整组。请求体接受与 `PUT /admin/provider-models/{id}` 相同的字段，但去掉 `provider`、`model_id`、`url`、`credential_id` 与 `enabled`（身份字段和变体级字段不在请求体中，也不会被修改）。当任一变体仍被下游服务模型的**手工**关联边（`auto_created=false`）引用时，跨协议族修改 `protocol_types` 返回 `400`；自动创建边不阻塞。

响应 `200 OK`：

```json
{"models": [ /* 更新后的模型对象，均带 current_price */ ]}
```

| 状态码 | 条件 |
|--------|------|
| 200 | 已更新。 |
| 400 | JSON 非法；id 非法；字段取值非法；`custom_http_headers`/`compat_options` 格式错误；某变体仍被手工关联边引用时跨族改 `protocol_types`。 |
| 401 / 403 | 鉴权 / 授权失败。 |
| 404 | 模型/模型组不存在。 |
| 500 | 数据库错误。 |

##### DELETE /admin/provider-model-groups/{id}

在一个事务内删除组内全部变体及其全部价目快照与费率行。删除会**级联**清理，即使历史 `llm_usage_logs.price_id` 引用了这些快照；用量明细行与 `ai_model_price_corrections` 纠错审计行保留（直接调用 `DELETE /admin/provider-model-groups/{id}/prices/{price_id}` 与 `DELETE /admin/model-prices/{id}` 仍保留 `409` 已计费用量保护）。自动创建流程产生的关联边（`auto_created=true`）先被清理；只要任一变体仍被**手工**关联边引用，就不删除任何行并返回 `409 provider model is referenced by N service model target(s); detach them before deleting`。组删除后若某自动创建的服务模型（`auto_key` 非空）的候选边归零且没有其他路由以其为候选目标，则在同一事务内**级联删除**该自动服务模型及其附属数据。

响应 `200 OK`：

```json
{"ok": true}
```

| 状态码 | 条件 |
|--------|------|
| 200 | 已删除；全部变体、价目快照与费率行级联删除（用量与纠错审计行保留）。 |
| 400 | id 非法。 |
| 401 / 403 | 鉴权 / 授权失败。 |
| 404 | 模型/模型组不存在。 |
| 409 | 仍被一个或多个下游服务模型的关联边引用。 |
| 500 | 数据库错误。 |

##### POST /admin/provider-model-groups/{id}/prices

在一个事务内为组内每个变体追加同一条价目快照。请求体与 `POST /admin/provider-models/{id}/prices` 完全相同：`base` 四个 `*_nanos` 纳元十进制字符串必填，`rates[]` 可省略且每行 `amount_nanos` 必填，`peak_hours` 为 JSON 字符串，`effective_at` 必填（见 §3.10）。任一变体在该 `effective_at` 已有价目时返回 `409 a price for model <id> already exists at <RFC3339>`。

响应 `201 Created`：

```json
{"models": [ /* 整组模型对象，均带 current_price */ ]}
```

| 状态码 | 条件 |
|--------|------|
| 201 | 已为全部变体追加。 |
| 400 | JSON 非法；id 非法；价目字段非法。 |
| 401 / 403 | 鉴权 / 授权失败。 |
| 404 | 模型/模型组不存在。 |
| 409 | 该 `effective_at` 已有价目。 |
| 500 | 数据库错误。 |

##### DELETE /admin/provider-model-groups/{id}/prices/{price_id}

在一个事务内删除组内每个变体在 `price_id` 对应 `effective_at` 的价目快照及其费率行。`price_id` 必须属于组内某一行，否则返回 `404 price not found`。若任何 `llm_usage_logs` 行引用被删除的任一份快照，则不删除任何行并返回 `409 price snapshot has billed usage; correct it instead of deleting`。与这种直接删价不同，删除整个上游模型或模型组会级联删除价目快照/费率行而不再因引用拒绝，同时保留用量与纠错审计行。

响应 `200 OK`：

```json
{"ok": true}
```

| 状态码 | 条件 |
|--------|------|
| 200 | 整组已删除。 |
| 400 | id 或 `price_id` 非法。 |
| 401 / 403 | 鉴权 / 授权失败。 |
| 404 | 模型/模型组不存在，或价目不属于该组。 |
| 409 | 该 `effective_at` 的任一变体快照已被用量引用（`price snapshot has billed usage; correct it instead of deleting`）。 |
| 500 | 数据库错误。 |

##### POST /admin/provider-model-groups/{id}/prices/{price_id}/correct

在一个事务内纠错组内每个变体在 `price_id` 对应 `effective_at` 的价目快照，并重算引用任一快照的历史自算用量。请求体与 `POST /admin/model-prices/{id}/correct` 相同：必须显式给出 `peak_hours`、`base`（四个 `*_nanos` 字段全必填）与 `rates`（每行 `amount_nanos` 必填），且出现 `provider_model_id`、`currency` 或 `effective_at` 任一字段时返回 `400`。`price_id` 必须属于组内某一行，否则返回 `404 price not found`。重算语义与单快照纠错一致（见 §3.10），作用于组内全部变体快照；任一失败整体回滚，提交后失效各模型的计价缓存。

响应 `200 OK`：

```json
{"models": [ /* 整组模型对象，均带 current_price */ ], "affected_usage_count": 0, "skipped_upstream_count": 0, "resynced_usage_count": 0}
```

| 状态码 | 条件 |
|--------|------|
| 200 | 已整组纠错并重算。 |
| 400 | JSON 非法；id 或 `price_id` 非法；价目字段非法/缺失；带了不可变字段。 |
| 401 / 403 | 鉴权 / 授权失败。 |
| 404 | 模型/模型组不存在，或价目不属于该组。 |
| 500 | 数据库错误。 |

##### POST /admin/provider-model-groups/{id}/variants

在一个事务内为模型组新增一个凭据变体。新行复制目标行的全部模型级字段，复制代表行当前生效的价目快照（如有），`url` 省略/为空时缺省用代表行的 `url`。
新增变体同时会 ensure 该模型组的自动服务模型，并把新行挂为 `auto_created=true` 关联边（名称冲突跳过并告警，见 §3.11）。

| 字段 | 类型 | 必填 | 默认值 | 说明 |
|------|------|------|--------|------|
| `credential_id` | integer | **是** | — | 必须引用存在的凭据；`0` 表示无凭据；不能与组内其它变体的 `credential_id` 重复。 |
| `url` | string | 否 | 代表行的 `url` | 空白时复制代表行的 `url`。 |
| `enabled` | bool | 否 | `true` | |

响应 `201 Created`：

```json
{"model": { /* 新建的变体，带 current_price */ }}
```

| 状态码 | 条件 |
|--------|------|
| 201 | 变体已创建。 |
| 400 | JSON 非法；id 非法；缺少 `credential_id`；凭据不存在。 |
| 401 / 403 | 鉴权 / 授权失败。 |
| 404 | 模型/模型组不存在。 |
| 409 | `a variant with this credential already exists in the model group`。 |
| 500 | 数据库错误。 |

### 3.2 凭据

> **软删除**：本节资源的删除接口均为逻辑删除——行保留在库中（`deleted_at` 记删除时间），不是物理删除，可由运维恢复。

上游凭据把一条或多条密钥组织在一起，由模型的 `credential_id` 引用。上游密钥只取凭据的首条
`location=header` 密钥，并在转发时实时解析（不使用快照）；模型行不保存 `api_key`。凭据缺失、
已禁用、解密失败或无 header 密钥时该候选不可用：网关会在候选之间绕过它尝试下一个，只有全部
候选都不可用时才返回 `500 internal server error`。

凭据对象的字段：

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | integer | 服务端分配。 |
| `name` | string | 去空白并忽略大小写后唯一。 |
| `description` | string | |
| `secrets` | array | 密钥项；`value` 恒为掩码。 |
| `enabled` | bool | 禁用后引用该凭据的候选在转发时不可用，网关会在候选间尝试下一个。 |
| `model_refs` | integer | 只读。引用该凭据的上游 `ai_model` 行（`model_type='up'`）数。 |
| `mcp_refs` | integer | 只读。引用该凭据的 `mcp_servers` 行数。 |
| `agent_refs` | integer | 只读。引用该凭据的 `agents` 行数。 |
| `created_at` / `updated_at` | string | RFC 3339 时间戳。 |

密钥项对象：

| 字段 | 类型 | 说明 |
|------|------|------|
| `key` | string | 头名。 |
| `value` | string | 读取时掩码：长度 > 4 时保留首 2 + `*`*(n-4) + 末 2；更短时整体为 `*`。 |
| `location` | string | 仅支持 `header`；省略/空串会归一化为 `header`。 |

#### POST /admin/credentials

| 字段 | 类型 | 必填 | 默认值 | 说明 |
|------|------|------|--------|------|
| `name` | string | **是** | — | 去空白后必须非空；去空白并忽略大小写后必须唯一，重名返回 `400 credential name already exists`。 |
| `description` | string | 否 | `""` | |
| `secrets` | array | 否 | 无 | 每项 `key` 必填；`location` 必须为 `header`。 |
| `enabled` | bool | 否 | `true` | |

```bash
curl -X POST http://127.0.0.1:8080/admin/credentials \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "zhipu-prod",
    "description": "生产上游密钥",
    "secrets": [{"key": "Authorization", "value": "Bearer <上游密钥>", "location": "header"}]
  }'
```

响应 `201 Created` —— 带掩码 `secrets` 的凭据对象。

| 状态码 | 条件 |
|--------|------|
| 201 | 已创建。 |
| 400 | JSON 非法；`name` 为空；`name` 重名（`credential name already exists`）；某条密钥 `key` 为空或 `location` 非 `header`。 |
| 500 | 数据库错误。 |

#### GET /admin/credentials

```json
{"credentials": [ /* 凭据对象，secrets 已掩码 */ ]}
```

#### GET /admin/credentials/{id}

响应 `200 OK` —— 单个凭据对象（secrets 掩码）；不存在时 `404 credential not found`。

#### PUT /admin/credentials/{id}

局部更新。

| 字段 | 类型 | 说明 |
|------|------|------|
| `name` | string | 为空返回 `400`。去空白后与当前名称不同时才校验唯一性（去空白并忽略大小写，排除自身），重名返回 `400 credential name already exists`。 |
| `description` | string | |
| `secrets` | array | 出现时**整体替换**；不传则该字段不动。 |
| `enabled` | bool | |

响应 `200 OK` —— 更新后的凭据对象。

#### DELETE /admin/credentials/{id}

删除凭据。若仍有模型、MCP 服务器或 Agent 引用它，请求被拒绝并返回 `409`，message 含引用数量（`credential is referenced by N model(s); detach them before deleting`、`credential is referenced by N mcp server(s); detach them before deleting` 或 `credential is referenced by N agent(s); detach them before deleting`）：

```json
{
  "error": {
    "message": "credential is referenced by 2 model(s); detach them before deleting",
    "type": "error",
    "code": 409
  }
}
```

请先解除引用（把模型的 `credential_id` 置 `0` 或改指其它凭据，并解除 MCP 服务器与 Agent 的引用）。

| 状态码 | 条件 |
|--------|------|
| 200 | 已删除（`{"ok": true}`）。 |
| 404 | 凭据不存在。 |
| 409 | 仍被一个或多个模型、MCP 服务器或 Agent 引用。 |

### 3.3 密钥

> **软删除**：本节资源的删除接口均为逻辑删除——行保留在库中（`deleted_at` 记删除时间），不是物理删除，可由运维恢复。

数据面密钥（`sk-ag-…`）归属于某个用户，并可绑定一组下游服务模型。

`group_admin` 在本节只能访问属主位于其授权分组内的项目密钥：列表/查询/更新/删除/rotate
遇到普通用户密钥或范围外项目密钥时返回 `404 key not found`。`POST /admin/keys` 要求属主
是范围内的项目，且 `group_id` 必须等于该项目的 `group_id`（否则分别返回
`403 insufficient permission` / `400 group_id must match the project's group_id`）。
`PUT /admin/keys/{id}` 还拒绝 `group_admin` 提交 `mcp_servers` 或 `agents`（即使为 `[]`），
返回 `403 group_admin cannot update mcp_servers or agents`。

密钥对象的字段：

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | integer | 服务端分配。 |
| `name` | string | |
| `user_id` | integer | 属主用户 ID。 |
| `group_id` | integer | 可选分组，未设置时为 `0`。 |
| `proxy_token_prefix` | string | 展示前缀，形如 `sk-ag-abcd1234…wxyz`。 |
| `max_tokens` | integer | 请求侧上限；`<= 0` 表示不限。 |
| `rpm_limit` | integer | 密钥整体的每分钟请求数；`0` = 不限。 |
| `tpm_limit` | integer | 密钥整体的每分钟 token 数；`0` = 不限。 |
| `max_parallel_requests` | integer | 密钥最大并发请求数；`0` = 不限。 |
| `model_rpm_limit` | object | 按下游模型的每分钟请求数，键为下游 `down` 行的 `ai_model.name`；只含非零项，未配置时为 `{}`。 |
| `model_tpm_limit` | object | 按下游模型的每分钟 token 数，键为下游 `down` 行的 `ai_model.name`；只含非零项，未配置时为 `{}`。 |
| `token_quota_rules` | string | 密钥级周期配额（规范化后的规则 JSON）；`""` = 无密钥级限制。用户面只读。规则可包含可选 `soft_limit`（见 §2「层级预算与限流」）。 |
| `enabled` | bool | 禁用后数据面鉴权返回 `401`。 |
| `expires_at` | string / null | 可选有效期（RFC 3339，UTC）；`null` = 永不过期。 |
| `expired_at` | string / null | 首次因过期被拒绝的观测时间；`null` = 未发生。 |
| `created_at` / `updated_at` | string | RFC 3339 时间戳。 |
| `bindings` | array | 绑定视图（无绑定时为 `[]`）。 |
| `mcp_servers` | array | MCP 服务器授权视图（无授权时为 `[]`）；见下。 |
| `agents` | array | Agent 授权视图（无授权时为 `[]`）；见下。 |
| `token` | string | **仅**在创建与 rotate 响应中出现。 |

绑定视图对象 —— 绑定只表达**可见性**（该密钥可调用哪些下游服务模型）；路由到哪个上游属于下游模型，
不属于绑定：

| 字段 | 类型 | 说明 |
|------|------|------|
| `service_model_id` | integer | 引用的下游服务模型 ID；`0` 为通配项。 |
| `name` | string | 下游服务模型 `name`；通配项为 `"*"`。 |
| `name_key` | string | 归一化匹配键。 |
| `display_name` | string | 展示名。 |
| `description` | string | 描述。 |
| `enabled` | bool | 下游服务模型是否启用。 |
| `context_window` | integer | 能力声明。 |
| `max_output_tokens` | integer | 能力声明。 |
| `supports_image` | bool | 能力声明。 |
| `effort_levels` | string | 能力声明（逗号分隔的升序等级）。 |

持有通配绑定的密钥，其 `bindings` 视图首位补出一个
`{service_model_id: 0, name: "*", enabled: true}` 项（其余字段为零值）；详情与列表响应一致。

MCP 授权视图对象（`mcp_servers[]`）：

| 字段 | 类型 | 说明 |
|------|------|------|
| `server_id` | integer | 引用的 MCP 服务器 ID。 |
| `name` | string | 服务器名；由服务器配置补出，请求侧只读。 |
| `prefix` | string | 工具名前缀；由服务器配置补出，请求侧只读。 |
| `allowed_tools` | array | 该服务器下允许的工具（上游原始名）；`[]` = 全部工具，仍受服务器级白/黑名单约束。 |

Agent 授权视图对象（`agents[]`）：

| 字段 | 类型 | 说明 |
|------|------|------|
| `agent_id` | integer | 引用的 Agent ID。 |
| `name` | string | Agent 名；由 Agent 配置补出，请求侧只读。 |

#### POST /admin/keys

| 字段 | 类型 | 必填 | 默认值 | 说明 |
|------|------|------|--------|------|
| `name` | string | 否 | `""` | |
| `user_id` | integer | **是** | — | 必须引用存在的用户，否则 `400 user_id does not exist`。 |
| `group_id` | integer | 否 | `0` | |
| `max_tokens` | integer | 否 | `0` | `<= 0` 表示不封顶。 |
| `rpm_limit` | integer | 否 | `0` | 密钥整体的每分钟请求数；`0` = 不限。负值 → `400 rpm_limit must not be negative`。 |
| `tpm_limit` | integer | 否 | `0` | 密钥整体的每分钟 token 数；`0` = 不限。负值 → `400 tpm_limit must not be negative`。 |
| `max_parallel_requests` | integer | 否 | `0` | 密钥最大并发请求数；`0` = 不限。负值 → `400 max_parallel_requests must not be negative`。 |
| `model_rpm_limit` | object | 否 | `{}` | 下游模型名（`down` 行的 `ai_model.name`）→ 每分钟请求数的映射；该模型的 `0` = 不限。负值、空键、未知下游名均返回 `400`。 |
| `model_tpm_limit` | object | 否 | `{}` | 下游模型名（`down` 行的 `ai_model.name`）→ 每分钟 token 数的映射；该模型的 `0` = 不限。负值、空键、未知下游名均返回 `400`。 |
| `token_quota_rules` | string | 否 | `""` | 密钥级周期配额（规则数组 JSON，会做校验与规范化）。`""` = 无密钥级限制；`"[]"` = 显式不限。 |
| `expires_at` | string | 否 | `null` | RFC 3339 时间戳；缺省/`null` = 永不过期。无法解析时报 `400 expires_at must be an RFC3339 timestamp`。 |
| `bindings` | array | 否 | 无 | 见下。 |

每个绑定对象：

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `service_model_id` | integer | **是** | `> 0` 且引用存在的下游服务模型，或为 `0` 表示所有已启用下游模型（含以后新增的）；`0` 必须独占。 |

`bindings` 是下游服务模型 ID 的**集合**：`[]` 表示不可调用任何模型；`0` 是独占的通配哨兵，
表示所有已启用下游模型（含以后新增的），运行时按通配解析，不能与其它 ID 混用或重复。
重复 ID 返回 `duplicate service model binding: service_model_id N`（含 `N=0`），`0` 与正 ID
混用返回 `service_model_id 0 must be exclusive`。
没有 `role`、`sort_order` 或绑定级 `api_key`。

注意：每用户 `settings.user_key_limit` 只作用于自助接口（§4.4），**不**约束管理面创建的密钥。

```bash
curl -X POST http://127.0.0.1:8080/admin/keys \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "team-a default",
    "user_id": 2,
    "group_id": 0,
    "max_tokens": 8192,
    "bindings": [
      {"service_model_id": 1},
      {"service_model_id": 2}
    ]
  }'
```

响应 `201 Created` —— 密钥对象，其 `token` 字段为一次性明文（`sk-ag-…`）。除 rotate 外这是唯一一次返回。

| 状态码 | 条件 |
|--------|------|
| 201 | 已创建。 |
| 400 | JSON 非法；`user_id` 不存在；`service_model_id` 不存在；绑定重复（`duplicate service model binding: service_model_id N`）；`0` 与正 ID 混用（`service_model_id 0 must be exclusive`）；限流/并发值为负（`rpm_limit must not be negative` / `tpm_limit must not be negative` / `max_parallel_requests must not be negative` / `model_rpm_limit must not be negative` / `model_tpm_limit must not be negative`）；映射键为空（`model_rpm_limit key must not be empty`）；未知下游名（`unknown service model "…"`）。 |
| 401 / 403 | 鉴权 / 授权失败。 |
| 500 | 数据库错误。 |

#### GET /admin/keys

响应 `200 OK`：

```json
{"keys": [ /* 密钥对象，不含 token */ ]}
```

#### GET /admin/keys/{id}

响应 `200 OK` —— 单个密钥对象（无 `token`）；不存在时 `404 key not found`。

#### PUT /admin/keys/{id}

局部更新。

| 字段 | 类型 | 说明 |
|------|------|------|
| `name` | string | |
| `max_tokens` | integer | |
| `rpm_limit` | integer | `>= 0`；`0` = 不限。负值 → `400 rpm_limit must not be negative`。 |
| `tpm_limit` | integer | `>= 0`；`0` = 不限。负值 → `400 tpm_limit must not be negative`。 |
| `max_parallel_requests` | integer | `>= 0`；`0` = 不限。负值 → `400 max_parallel_requests must not be negative`。 |
| `model_rpm_limit` | object | 出现时**按指标整体替换**所有下游模型的 RPM 上限；`{}` 清空。映射键为下游模型名（`down` 行的 `ai_model.name`），值 `>= 0`（`0` = 不限）；不传则不变。 |
| `model_tpm_limit` | object | 出现时**按指标整体替换**所有下游模型的 TPM 上限；`{}` 清空。映射键为下游模型名（`down` 行的 `ai_model.name`），值 `>= 0`（`0` = 不限）；不传则不变。 |
| `token_quota_rules` | string | `""` 清除密钥级配额；否则必须是合法规则数组（会做校验与规范化）。 |
| `enabled` | bool | |
| `expires_at` | string / null | RFC 3339 值 = 设置新有效期（并清空 `expired_at`）；显式 `null` = 两者都清除；其余非法值为 `400`。 |
| `bindings` | array | 出现时**整体替换**；`[]` 清空（不可调用任何模型）。`[{service_model_id: 0}]` 设为通配（所有已启用下游模型，含以后新增的），且 `0` 必须独占；重复或混用同样返回 `400`。不传则保持原绑定。 |
| `mcp_servers` | array | 出现时**整体替换**该密钥的 MCP 服务器授权；`[]` 清空。不传则不改动。各项只需 `server_id` 与 `allowed_tools`，`name` / `prefix` 被忽略。引用不存在的服务器返回 `400 mcp server not found`。 |
| `agents` | array | 出现时**整体替换**该密钥的 Agent 授权；`[]` 清空。不传则不改动。各项只需 `agent_id`，`name` 被忽略；引用不存在的 Agent 返回 `400 agent not found`。 |

`user_id` 与 `group_id` 不可更新。

`group_admin` 不能提交 `mcp_servers` 或 `agents`（即使为 `[]`），否则返回
`403 group_admin cannot update mcp_servers or agents`。

```bash
curl -X PUT http://127.0.0.1:8080/admin/keys/1 \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"enabled": false, "bindings": []}'
```

响应 `200 OK` —— 更新后的密钥对象（无 `token`）。

| 状态码 | 条件 |
|--------|------|
| 200 | 已更新。 |
| 400 | JSON 非法；绑定集合非法；MCP 授权集合非法或引用不存在的服务器；限流/并发值为负（`rpm_limit must not be negative` / `tpm_limit must not be negative` / `max_parallel_requests must not be negative`）；`model_rpm_limit` / `model_tpm_limit` 含负值、空键或未知下游名（`... must not be negative`、`model_..._limit key must not be empty`、`unknown service model "…"`）；id 非法。 |
| 403 | `group_admin` 提交了 `mcp_servers` 或 `agents`（即使为 `[]`）—— `group_admin cannot update mcp_servers or agents`。 |
| 404 | 密钥不存在。 |

#### DELETE /admin/keys/{id}

删除密钥及其绑定。响应 `200 OK`：

```json
{"ok": true}
```

#### POST /admin/keys/{id}/rotate

换发新的 `sk-ag-` 凭据，旧凭据立即失效。密钥的绑定与设置保留。

响应 `200 OK` —— 带一次性 `token` 的密钥对象。

| 状态码 | 条件 |
|--------|------|
| 200 | 已 rotate。 |
| 400 | id 非法。 |
| 404 | 密钥不存在。 |

### 3.4 用户

> **软删除**：本节资源的删除接口均为逻辑删除——行保留在库中（`deleted_at` 记删除时间），不是物理删除，可由运维恢复。

用户持有访问 token（`gk-…`），用于管理面（`role=admin`，或在部门范围路由上 `role=group_admin`）与用户面鉴权。访问 token 由本人在用户面通过 `POST /api/user/token` 生成与 rotate（§4.7），创建用户不会签发 token。项目主体（`type=project`）与用户共用同一张 `users` 表，但只能通过下文的 `/admin/projects` 端点维护；本节的用户接口只列出和写入普通用户。
`role=project_admin` 的账号是普通用户（`type=user`），由系统管理员通过 `/admin/projects/{id}/admins` 绑定到项目（见下文「项目」）；它只能访问用户面，不能访问 `/admin/*`。

用户对象的字段：

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | integer | 服务端分配。 |
| `username` | string | 登录用户名（活跃普通用户范围内唯一，不区分大小写）。 |
| `display_name` | string | 显示名；未设置时为空串。 |
| `type` | string | 用户接口恒为 `user`；项目行由 `/admin/projects` 返回（见下文「项目」）。 |
| `role` | string | `admin`、`group_admin`、`project_admin` 或 `user`。 |
| `group_id` | integer | 未设置时为 `0`。 |
| `email` | string | 登录邮箱（trim 后小写）；未设置时为空串。 |
| `has_password` | bool | 是否已设置登录密码；密码与哈希不会返回。 |
| `enabled` | bool | 禁用后鉴权返回 `401`，禁用期间名下数据面密钥返回 `401 invalid API key`。 |
| `token_quota_rules` | string | 个人预算规则 JSON；`""` 表示未配置（回退组默认成员策略 → `settings.default_token_quota_rules`）。 |
| `rpm_limit` | integer | 用户整体每分钟请求数上限（`0` = 不限）。 |
| `tpm_limit` | integer | 用户整体每分钟 token 上限（`0` = 不限）。 |
| `max_parallel_requests` | integer | 用户最大并发请求数（`0` = 不限）。 |
| `allowed_model_ids` | integer[] | 成员可使用的下游服务模型 ID，`[]` = 不额外限制；有效集合为成员列表与分组白名单（祖先链上的 cap ∩ 分配）的交集。 |
| `created_at` / `updated_at` | string | RFC 3339 时间戳。 |

#### POST /admin/users

| 字段 | 类型 | 必填 | 默认值 | 说明 |
|------|------|------|--------|------|
| `username` | string | 否 | `""` | 登录用户名；活跃普通用户范围内唯一（不区分大小写），重复 → `409 username already exists`。 |
| `display_name` | string | 否 | `""` | 显示名。 |
| `type` | string | 否 | `user` | 只能为 `user`；其它值（含 `project`）→ `400 type must be user`。项目请用 `POST /admin/projects` 创建。 |
| `role` | string | 否 | `user` | 必须为 `admin`、`group_admin`、`project_admin` 或 `user`。 |
| `group_id` | integer | 否 | `0` | |
| `enabled` | bool | 否 | `true` | |
| `token_quota_rules` | string | 否 | `""` | 省略/空串 = 未配置；否则必须是合法规则 JSON 数组（会做校验与规范化）。 |
| `rpm_limit` | integer | 否 | `0` | 用户整体每分钟请求数；负值 → `400 rpm_limit must not be negative`。 |
| `tpm_limit` | integer | 否 | `0` | 用户整体每分钟 token 数；负值 → `400 tpm_limit must not be negative`。 |
| `max_parallel_requests` | integer | 否 | `0` | 用户最大并发请求数；负值 → `400 max_parallel_requests must not be negative`。 |
| `allowed_model_ids` | integer[] | 否 | 无 | 成员模型白名单；省略/空 = 不限制，不存在的下游模型返回 `400`。 |
| `email` | string | 是 | — | 登录邮箱（trim 后小写，≤254 字节），必填。非法 → `400 invalid email`；重复 → `409 email already exists`。 |
| `password` | string | 是 | — | 登录密码（8–128 字节），必填；仅写入，响应与日志中不回显。 |

```bash
curl -X POST http://127.0.0.1:8080/admin/users \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"username": "alice", "role": "user", "email": "alice@example.com", "password": "your-password"}'
```

响应 `201 Created` —— 创建出的用户对象；不签发访问 token（本人通过 `POST /api/user/token` 自行生成）。

| 状态码 | 条件 |
|--------|------|
| 201 | 已创建。 |
| 400 | JSON 非法；`role` 非法；`type` 非空且不是 `user`（`type must be user`）；负值限额；缺失或非法邮箱；缺失密码或密码长度不在 8–128 字节。 |
| 409 | 该邮箱或用户名已被其他用户占用。 |
| 500 | 数据库错误。 |

#### GET /admin/users

响应 `200 OK`；只返回普通用户（`type=user`），项目行不包含在内：

```json
{"users": [ /* 用户对象，不含 token */ ]}
```

`admin` 返回全部普通用户；`group_admin` 只返回其绑定分组及子分组内的普通用户（`role=user`）。
可选查询参数（仅对 `group_admin` 生效）：

| 参数 | 类型 | 说明 |
|---|---|---|
| `q` | string | 用户名片段，大小写不敏感。 |
| `unassigned` | `1` | 只返回 `group_id=0` 的未分组用户；与 `q` 同时给出时叠加过滤。 |

没有单用户 `GET /admin/users/{id}` 端点。

#### PUT /admin/users/{id}

局部更新。

| 字段 | 类型 | 说明 |
|------|------|------|
| `username` | string | 登录用户名；活跃普通用户范围内唯一（不区分大小写）。省略视为不变；重复 → `409 username already exists`。 |
| `display_name` | string | 显示名；省略视为不变。 |
| `role` | string | 必须为 `admin`、`group_admin`、`project_admin` 或 `user`。 |
| `group_id` | integer | |
| `enabled` | bool | |
| `token_quota_rules` | string | `""` 清除个人规则（回退组默认成员策略 → 站点默认规则）。 |
| `rpm_limit` | integer | `>= 0`；`0` = 不限。负值 → `400 rpm_limit must not be negative`。 |
| `tpm_limit` | integer | `>= 0`；`0` = 不限。负值 → `400 tpm_limit must not be negative`。 |
| `max_parallel_requests` | integer | `>= 0`；`0` = 不限。负值 → `400 max_parallel_requests must not be negative`。 |
| `allowed_model_ids` | integer[] | 成员模型白名单；显式 `[]` 清除限制。 |
| `email` | string | 登录邮箱；省略或空串视为不变。尚无密码的账号首次设置密码时必须与 `password` 同时提供。非法 → `400 invalid email`，重复 → `409 email already exists`。 |
| `password` | string | 新登录密码（8–128 字节）；提供后吊销该用户的全部会话。 |

`type` 在更新时不可修改（请求中的 `type` 被忽略）。本节接口只操作普通用户：id 命中项目行时
返回 `404 user not found`（id 不存在时同样）。

`group_admin` 只能对授权分组及子分组内的普通成员（`role=user`）执行更新；其余目标返回
`403 insufficient permission`。`group_admin` 不能改 `role`（`403 group_admin cannot change role`），
也不能把成员移出授权范围（`403 group must be within your scope`）。新建与删除用户仍仅限 `admin`。
设置 `enabled: false` 同样会吊销该用户全部会话，并使该用户名下全部数据面密钥在用户重新启用前返回 `401 invalid API key`。

响应 `200 OK` —— 更新后的用户对象（无 `token`）；不存在时 `404 user not found`。

#### DELETE /admin/users/{id}

删除用户，并级联删除其密钥及绑定。历史用量日志保留。id 命中项目行时返回
`404 user not found`；项目请用 `DELETE /admin/projects/{id}` 删除。

响应 `200 OK`：

```json
{"ok": true}
```

#### 项目

项目是配额、限流与并发的归属主体，存放在同一张 `users` 表中：`type='project'`、`role='user'`，
不签发可用 token。数据面密钥通过 `api_keys.user_id` = 项目 `id` 归属项目，行为与归属
用户一致。以下端点才是项目的唯一管理入口：`/admin/users` 既不列出也不接受项目。删除项目会级联
删除其名下密钥及绑定，历史用量日志保留。

`group_admin` 只能看到并管理 `group_id` 位于其授权分组内的项目：创建时必须把 `group_id`
设为范围内的分组（缺省返回 `400 group_id is required`，越界返回 `403 group must be within your scope`），
更新时不能把项目移出范围；范围外项目按 `404 project not found` 响应。

`role=project_admin` 的账号可以由系统管理员通过下列端点绑定到一个或多个项目，之后可在用户面
携带 `?project_id=`（§4.9）读取已绑定项目的信息、配额与用量，并管理项目名下的密钥。项目自身
配置与绑定关系仍只有系统管理员可修改，`group_admin` 无权访问该配置。项目或绑定账号删除时
绑定会自动清理。

项目对象的字段（不返回 `token`、`role`、`type`）：

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | integer | 服务端分配；即其名下密钥的 `user_id`。 |
| `name` | string | 对应 `users.username`。 |
| `group_id` | integer | 未设置时为 `0`。 |
| `enabled` | bool | 项目是否启用（存于 `users.enabled`）；禁用期间其名下数据面密钥返回 `401 invalid API key`。 |
| `token_quota_rules` | string | 项目级预算规则 JSON；`""` 表示未配置（回退组默认成员策略 → `settings.default_token_quota_rules`）。 |
| `rpm_limit` | integer | 项目整体每分钟请求数上限（`0` = 不限）。 |
| `tpm_limit` | integer | 项目整体每分钟 token 数上限（`0` = 不限）。 |
| `max_parallel_requests` | integer | 项目最大并发请求数（`0` = 不限）。 |
| `allowed_model_ids` | integer[] | 项目名下密钥可使用的下游模型白名单；`[]` = 不额外限制。 |
| `cost_spike_multiplier` | number \| null | 项目级成本突增倍率覆盖；`null` = 继承 `settings.cost_spike_multiplier`。响应中始终返回。 |
| `cost_spike_min_amount` | integer \| null | 项目级成本突增最小金额覆盖（结算币种整单位）；`null` = 继承 `settings.cost_spike_min_amount`。响应中始终返回。 |
| `created_at` / `updated_at` | string | RFC 3339 时间戳。 |

##### GET /admin/projects

响应 `200 OK`；只含 `type=project` 行，按 `id` 升序：

```json
{"projects": [ /* 项目对象 */ ]}
```

没有单项目读取端点。

##### POST /admin/projects

| 字段 | 类型 | 必填 | 默认值 | 说明 |
|------|------|------|--------|------|
| `name` | string | 是 | — | 去除首尾空白后不得为空，否则 `400 name is required`。 |
| `group_id` | integer | 否 | `0` | |
| `enabled` | bool | 否 | `true` | |
| `token_quota_rules` | string | 否 | `""` | 省略/空串 = 未配置；否则必须是合法规则 JSON 数组（会做校验与规范化）。 |
| `rpm_limit` | integer | 否 | `0` | 负值 → `400 rpm_limit must not be negative`。 |
| `tpm_limit` | integer | 否 | `0` | 负值 → `400 tpm_limit must not be negative`。 |
| `max_parallel_requests` | integer | 否 | `0` | 负值 → `400 max_parallel_requests must not be negative`。 |
| `allowed_model_ids` | integer[] | 否 | 无 | 项目模型白名单；省略/空 = 不限制。 |

请求体中的 `type` / `role` 会被忽略：项目行恒为 `type='project'`、`role='user'`，且不签发可用 token。

响应 `201 Created` —— 创建出的项目对象。

##### PUT /admin/projects/{id}

局部更新，可修改 `name`、`group_id`、`enabled`、`token_quota_rules`（`""` 清空）、`rpm_limit`、
`tpm_limit`、`max_parallel_requests` 与 `allowed_model_ids`，校验规则同创建。

响应 `200 OK` —— 更新后的项目对象。id 非数字或为 0 返回 `400 invalid project id`；id 不存在
**或是普通用户**时返回 `404 project not found`（两个接口互不越界）。

`PUT` 还接受两个成本告警覆盖字段 `cost_spike_multiplier`（number，1..1000）与
`cost_spike_min_amount`（integer，`>= 0`）：省略保持原覆盖；显式 `null` 清除覆盖（两字段均为
`null` 时删除该覆盖行）；数值则写入覆盖。仅系统管理员可提交任一字段——`group_admin` 携带任一
字段（即使为 `null`）返回 `403 only admin can update cost alert overrides`；非法值返回 `400`
（`cost_spike_multiplier must be a number`、`cost_spike_multiplier must be between 1 and 1000`、
`cost_spike_min_amount must be an integer`、`cost_spike_min_amount must not be negative`）。
`POST /admin/projects` 忽略覆盖字段；请先创建项目，再用 `PUT` 设置。覆盖字段如何生效见 §3.19。

##### DELETE /admin/projects/{id}

删除项目，级联删除其名下密钥及绑定，历史用量日志保留。

响应 `200 OK`：

```json
{"ok": true}
```

id 非数字或为 0 返回 `400 invalid project id`；id 不存在或是普通用户时返回 `404 project not found`。

##### GET /admin/projects/{id}/admins

仅限 `admin`。返回项目的项目管理员绑定列表（按用户 id 升序），账号已不存在的脏绑定会被跳过：

```json
{"admins": [{"id": 5, "username": "proj-admin", "role": "project_admin"}]}
```

id 非数字或为 0 返回 `400 invalid project id`；id 不存在或不是 `type=project` 行时返回
`404 project not found`。

##### PUT /admin/projects/{id}/admins

仅限 `admin`，全量替换。请求体：`{"user_ids": [5, 6]}` —— `user_ids` 必填（缺失或 `null`
返回 `400 user_ids is required`），`[]` 清空全部绑定。每个用户必须存在（`400 user N not found`）、
为普通用户（`type=user`）且当前角色为 `project_admin`（否则 `400 user N must have role project_admin`）。
替换在事务内完成，并审计 `project` 资源的 `admins` 前后值；响应为替换后的 `admins` 列表，
结构同 `GET`。

### 3.5 分组

> **软删除**：本节资源的删除接口均为逻辑删除——行保留在库中（`deleted_at` 记删除时间），不是物理删除，可由运维恢复。

分组可组成树状层级（`parent_group_id`，`0` 表示根分组）。分组承载可选的组共享预算
（`global_token_quota_rules`）与组内成员默认预算规则（`token_quota_rules`），用户通过
`user.group_id` 归属。数据面配额判定时，组共享预算沿密钥所属分组的活跃祖先链从根到叶逐层
按各祖先的整棵子树用量叠加生效（不再覆盖站点规则），用户个人规则的解析链为个人 → 沿组链
向上第一个已配置的组默认成员策略 → 站点默认（见 §2「层级预算与限流」）。分组还可配置
`rpm_limit` / `tpm_limit` / `max_parallel_requests`，它们作为成员默认上限沿活跃祖先链继承
（取非零最小值），作用于以该分组或其子孙分组 ID 创建的密钥。

分组还承载部门管理员（`group_admin`）的权限字段：`allowed_model_ids` 与系统管理员上限
（`allowed_model_ids_cap`、`member_token_quota_cap`、`shared_token_quota_cap`、
`rpm_limit_cap`、`tpm_limit_cap`、`max_parallel_requests_cap`）。上限只有 `admin` 可写；
`group_admin` 可编辑其作用域内分组的分配值（`name`、`token_quota_rules`、
`global_token_quota_rules`、`rpm_limit`、`tpm_limit`、`max_parallel_requests`、
`allowed_model_ids`）。有效值均在运行时计算：配额上限作为额外规则层追加，限流/并发上限取
活跃祖先链上分配值与上限的非零最小值，分组白名单为沿该链的
`allowed_model_ids_cap ∩ allowed_model_ids`。`group_admin` 的列表/查询/配额视图只含其绑定分组
及子孙；分组创建/删除与管理员绑定仍仅限 `admin`。

分组对象的字段：

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | integer | 服务端分配。 |
| `name` | string | |
| `parent_group_id` | integer | 父分组 ID；`0` 表示根分组。分组树为邻接表，写入时保证无环。 |
| `token_quota_rules` | string | 组内成员默认预算规则 JSON **文本**。`""` 或非法 JSON 表示**未配置**（回退站点默认规则）；`"[]"` 表示显式不限并终止回退；其余为规范化后的规则 JSON。 |
| `global_token_quota_rules` | string | 组共享预算规则 JSON 文本：`""` 或非法 JSON = 未配置；`"[]"` = 显式不限；否则沿密钥分组快照的活跃祖先链逐层按该祖先的子树用量计量。与 Org 规则叠加生效，不再覆盖站点规则。 |
| `rpm_limit` | integer | 成员默认每分钟请求数上限（沿活跃祖先链取非零最小值）；`0` = 不限。 |
| `tpm_limit` | integer | 成员默认每分钟 token 上限（继承规则同上）；`0` = 不限。 |
| `max_parallel_requests` | integer | 成员默认最大并发请求数（继承规则同上）；`0` = 不限。 |
| `allowed_model_ids` | integer[] | 组内成员允许使用的下游服务模型 ID，`[]` = 不额外限制。 |
| `allowed_model_ids_cap` | integer[] | 仅 admin 可写的白名单上限，`[]` = 无上限。 |
| `member_token_quota_cap` | string | 仅 admin 可写的成员预算硬上限规则 JSON，`""` = 无上限。 |
| `shared_token_quota_cap` | string | 仅 admin 可写的组共享预算硬上限规则 JSON，`""` = 无上限。 |
| `rpm_limit_cap` | integer | 仅 admin 可写的 RPM 上限，`0` = 无上限。 |
| `tpm_limit_cap` | integer | 仅 admin 可写的 TPM 上限，`0` = 无上限。 |
| `max_parallel_requests_cap` | integer | 仅 admin 可写的并发上限，`0` = 无上限。 |
| `cost_spike_multiplier` | number \| null | 分组级成本突增倍率覆盖；`null` = 继承 `settings.cost_spike_multiplier`。响应中始终返回。 |
| `cost_spike_min_amount` | integer \| null | 分组级成本突增最小金额覆盖（结算币种整单位）；`null` = 继承 `settings.cost_spike_min_amount`。响应中始终返回。 |
| `created_at` / `updated_at` | string | RFC 3339 时间戳。 |

#### POST /admin/user-groups

| 字段 | 类型 | 必填 | 默认值 | 说明 |
|------|------|------|--------|------|
| `name` | string | 否 | `""` | |
| `parent_group_id` | integer | 否 | `0` | 父分组 ID；父分组不存在或已软删除 → `400 parent group not found`。 |
| `token_quota_rules` | string | 否 | `""` | 省略/空串 = 未配置；否则必须是合法 JSON 数组（会做规则校验与规范化）。 |
| `global_token_quota_rules` | string | 否 | `""` | 可选的组共享预算；校验同上。配置后（含 `"[]"`）沿活跃祖先链从根到叶逐层按各祖先子树用量判定。 |
| `rpm_limit` | integer | 否 | `0` | 成员默认每分钟请求数上限；`0` = 不限。负值 → `400 rpm_limit must not be negative`。 |
| `tpm_limit` | integer | 否 | `0` | 成员默认每分钟 token 上限；`0` = 不限。负值 → `400 tpm_limit must not be negative`。 |
| `max_parallel_requests` | integer | 否 | `0` | 成员默认最大并发请求数；`0` = 不限。负值 → `400 max_parallel_requests must not be negative`。 |
| `allowed_model_ids` | integer[] | 否 | 无 | 分组模型白名单；不存在的下游模型返回 `400`。 |
| `allowed_model_ids_cap` | integer[] | 否 | 无 | 仅 admin 可写的白名单上限。 |
| `member_token_quota_cap` | string | 否 | `""` | 仅 admin 可写的成员预算上限规则 JSON。 |
| `shared_token_quota_cap` | string | 否 | `""` | 仅 admin 可写的组共享预算上限规则 JSON。 |
| `rpm_limit_cap` | integer | 否 | `0` | 仅 admin 可写的 RPM 上限。 |
| `tpm_limit_cap` | integer | 否 | `0` | 仅 admin 可写的 TPM 上限。 |
| `max_parallel_requests_cap` | integer | 否 | `0` | 仅 admin 可写的并发上限。 |

```bash
curl -X POST http://127.0.0.1:8080/admin/user-groups \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"name": "team-a", "token_quota_rules": "[{\"mode\":\"day\",\"limit\":1000000}]"}'
```

响应 `201 Created` —— 分组对象。

| 状态码 | 条件 |
|--------|------|
| 201 | 已创建。 |
| 400 | JSON 非法；`token_quota_rules` / `global_token_quota_rules` 不是 JSON 数组或规则校验失败；负值限流/并发/上限值；未知的下游模型 ID；`parent_group_id` 指向不存在的分组。 |
| 500 | 数据库错误。 |

#### GET /admin/user-groups

```json
{"user_groups": [ /* 分组对象 */ ]}
```

`admin` 返回全部分组；`group_admin` 只返回其绑定分组及子分组。

#### GET /admin/user-groups/{id}

响应 `200 OK` —— 单个分组对象；不存在或超出 `group_admin` 作用域时 `404 group not found`。

#### GET /admin/user-groups/{id}/quota

按该分组自身 `global_token_quota_rules` 逐条返回实时规则窗口：`usages[]` 的用量取自该分组
整棵子树（含自身与全部子代分组）在 `llm_usage_logs` 中的实时聚合，字段口径与 §4.2 的规则视图
一致。本视图只覆盖组共享预算，不含成员默认规则（`token_quota_rules`）及其它档位。未配置共享
预算或规则为空数组时返回 `usages: []`。id 非法返回 `400 invalid group id`；分组不存在、已
删除或超出 `group_admin` 作用域时返回 `404 group not found`。

```json
{
  "group_id": 1,
  "usages": [
    {"rule_index": 0, "mode": "day", "limit": 100, "unit": "token", "used": "30",
     "active": true, "period_start": 1775088000, "period_end": 1775174400}
  ]
}
```

#### PUT /admin/user-groups/{id}

局部更新。

| 字段 | 类型 | 说明 |
|------|------|------|
| `name` | string | |
| `parent_group_id` | integer | 省略保持原值；显式 `0` 升为根分组；父分组不存在、为自身或为自身后代 → `400`。 |
| `token_quota_rules` | string | 校验同创建。 |
| `global_token_quota_rules` | string | 校验同创建；`""` 清除组共享预算。 |
| `rpm_limit` | integer | `>= 0`；`0` = 不限；负值 → `400 rpm_limit must not be negative`。 |
| `tpm_limit` | integer | `>= 0`；`0` = 不限；负值 → `400 tpm_limit must not be negative`。 |
| `max_parallel_requests` | integer | `>= 0`；`0` = 不限；负值 → `400 max_parallel_requests must not be negative`。 |
| `allowed_model_ids` | integer[] | 分组白名单；显式 `[]` 清空。 |
| `allowed_model_ids_cap` | integer[] | 仅 admin 可写的白名单上限；显式 `[]` 清空。 |
| `member_token_quota_cap` | string | 仅 admin 可写的成员预算上限规则；`""` 清空。 |
| `shared_token_quota_cap` | string | 仅 admin 可写的组共享预算上限规则；`""` 清空。 |
| `rpm_limit_cap` | integer | 仅 admin 可写的 RPM 上限。 |
| `tpm_limit_cap` | integer | 仅 admin 可写的 TPM 上限。 |
| `max_parallel_requests_cap` | integer | 仅 admin 可写的并发上限。 |

响应 `200 OK` —— 更新后的分组对象。

对 `group_admin`，上表仅允许提交 `name`、`token_quota_rules`、`global_token_quota_rules`、
`rpm_limit`、`tpm_limit`、`max_parallel_requests` 与 `allowed_model_ids`；提交
`parent_group_id` 或任一上限字段会返回 `403 only admin can update parent_group_id or quota and rate caps`。
分配值超过上限不会在写入时被拒绝，而是在运行时按上限生效。

`PUT` 还接受 `cost_spike_multiplier`（number，1..1000）与 `cost_spike_min_amount`（integer，
`>= 0`），省略 / `null` / 数值语义同项目（§3.4）。两字段均仅系统管理员可写：`group_admin`
携带任一字段（即使为 `null`）返回 `403 only admin can update cost alert overrides`，该判定先于
其他仅管理员字段。`POST /admin/user-groups` 忽略覆盖字段；请先创建分组，再用 `PUT` 设置。

#### POST /admin/user-groups/{id}/members

把已有普通用户加入分组：将 `users.group_id` 设为 `id`。请求体：`{"user_id": N}`（必填）。
`admin` 与 `group_admin` 均可调用；`group_admin` 的目标分组与用户必须在其作用域内。

| 状态码 | 条件 |
|--------|------|
| 200 | 更新后的用户对象。 |
| 400 | `invalid group id`、`user_id is required`，或目标不是普通用户（`type=user`、`role=user`）。 |
| 403 | 目标用户当前分组在调用者作用域之外。 |
| 404 | 分组或用户不存在。 |

#### DELETE /admin/user-groups/{id}/members/{user_id}

把普通用户移出分组：将 `users.group_id` 设为 `0`，返回 `{"ok": true}`。目标不是普通用户
或当前不属于该分组返回 `400`；作用域外分组返回 `404`。

#### GET /admin/user-groups/{id}/admins

仅限 `admin`。返回分组绑定的部门管理员：

```json
{"admins": [{"id": 2, "username": "dept-admin", "role": "group_admin"}]}
```

分组不存在时返回 `404 group not found`。

#### PUT /admin/user-groups/{id}/admins

仅限 `admin`，全量替换。请求体：`{"user_ids": [2, 3]}` —— `user_ids` 必填，`[]` 清空全部绑定。
每个用户必须存在且当前角色为 `group_admin`（否则 `400`）。响应为替换后的 `admins` 列表，
结构同 `GET`。

#### DELETE /admin/user-groups/{id}

分组仍有活跃子分组时返回 `400 group has child groups`；否则只删除分组本身，**不**级联
用户/密钥。`group_id` 变为悬空的用户回退全局默认规则。

响应 `200 OK`：

```json
{"ok": true}
```

### 3.6 用量查询

#### GET /admin/usage/summary

聚合 token 用量。查询参数：

| 参数 | 类型 | 说明 |
|------|------|------|
| `group_by` | string | `date`（默认）、`model`、`key`、`user` 或 `group`。 |
| `start` / `end` | string | `YYYY-MM-DD`，按业务时区解释；`end` 含当日整天。 |
| `user_id` / `group_id` / `api_key_id` / `provider_model_id` / `service_model_id` | integer | 可选过滤。`provider_model_id` 是实际转发到的上游模型；`service_model_id` 是请求命中的下游服务模型。 |
| `include_descendants` | boolean | 仅对 `group_id` 有意义：为 `true` 时 `group_id` 匹配该分组的整棵子树（含自身与全部后代），缺省 `false` 维持仅匹配单个分组。为真却缺少 `group_id` 返回 `400 include_descendants requires group_id`；非布尔值返回 `400 invalid include_descendants`。 |

```json
{
  "group_by": "date",
  "rows": [
    {
      "date": "2026-09-01T16:00:00Z",
      "prompt_tokens": 120,
      "completion_tokens": 40,
      "total_tokens": 160,
      "prompt_cache_read_tokens": 0,
      "prompt_cache_write_tokens": 0,
      "request_count": 3,
      "currency": "",
      "cost_vendor_nanos": "0",
      "cost_platform_nanos": "500000000"
    }
  ],
  "total_cost_platform_nanos": "500000000",
  "platform_currency": "CNY"
}
```

`date` 字段仅在 `group_by=date` 时出现。当 `group_by=date`、显式提供合法 `start`/`end` 区间（`start` <= `end`）且跨度不超过 366 天（含首尾）时，区间内缺失日期以零值行补齐并按日期升序返回；其他情况只返回存在数据的日期。无数据时 `rows` 为 `[]`。

金额字段（口径详见 §3.10；金额字段都是十进制字符串，单位为纳元）：

| 字段 | 说明 |
|------|------|
| `cost_platform_nanos` | 结算币种金额（纳元，十进制字符串）。记账时刻已统一到 `platform_currency`，任何聚合维度都可相加。 |
| `cost_vendor_nanos` | 模型币种金额（纳元，十进制字符串）。**仅 `group_by=model` 时有意义**；其余维度可能跨币种、不可相加，恒为 `"0"`。 |
| `currency` | 本行金额的币种。仅 `group_by=model` 时唯一；其余维度取 `MAX(currency)`。 |
| `mixed_currency` | 本行跨越多个计价币种时出现且为 `true`；此时金额要按模型分别看。 |
| `total_cost_platform_nanos` / `platform_currency` | 信封级合计：当前返回各行结算金额之和（纳元，十进制字符串）及其币种。 |

#### GET /admin/usage/logs

逐请求用量明细，按时间倒序。接受与 `summary` 相同的时间区间与 id 过滤，外加 `page`
（默认 1）与 `page_size`（默认 50，上限 500）。

```json
{
  "logs": [
    {
      "id": 1,
      "api_key_id": 3,
      "user_id": 2,
      "group_id": 1,
      "provider_model_id": 1,
      "service_model_id": 2,
      "model": "glm-5.1",
      "provider": "zhipu",
      "agent": "dsh",
      "prompt_tokens": 120,
      "completion_tokens": 40,
      "total_tokens": 160,
      "prompt_cache_read_tokens": 0,
      "prompt_cache_write_tokens": 0,
      "status_code": 200,
      "latency": 512,
      "currency": "CNY",
      "cost_vendor_nanos": "500000000",
      "cost_platform_nanos": "500000000",
      "count_toward_quota": true,
      "created_at": "2026-09-01T16:00:00Z"
    }
  ],
  "total": 42,
  "page": 1,
  "page_size": 50
}
```

`agent` 是按当前 `settings.agent_ua_rules` 规则解析请求完整 `User-Agent` 得到的规范名（例如 `codex`、`dsh`，或 `curl` 这类产品 token）：规则按配置顺序匹配，首条产生非空名字的规则生效；捕获模式取唯一捕获组的捕获文本（按规范名口径：ASCII 小写、仅保留 RFC 9110 产品 token 字符、最多 64 字节），固定名模式取固定名（保存时已校验为规范名）。全部未命中、`User-Agent` 缺失或规则为空时取空串 `""`。规则变更不回溯改写历史行；该字段出现前的历史行取值为空串 `""`。

两者的错误：日期 / `group_by` / id 过滤非法返回 `400`；数据库错误返回 `500`。

#### GET /admin/usage/turns

按轮聚合的用量查询：一轮 = 一次用户提问触发的全部 LLM 调用。按轮内最新调用时间倒序分页，
每轮的 `calls` 按时间升序。

| 参数 | 类型 | 说明 |
|------|------|------|
| `start` / `end` / `user_id` / `group_id` / `api_key_id` / `provider_model_id` / `service_model_id` | — | 参数名与含义同 `/admin/usage/logs`。`user_id` / `group_id` / `api_key_id` 是轮级归属：命中轮次后返回该轮全部调用（含内部路由调用，其归属字段为 0、`count_toward_quota=false`）；`provider_model_id` / `service_model_id` 与 `start` / `end` 作用在调用上，只返回匹配调用并据此重算轮次汇总。 |
| `page` / `page_size` | integer | `page` 默认 1；`page_size` 默认 50（上限 500）。非法值返回 `400`（`invalid page` / `invalid page_size`）。 |

排序与分页：轮次按 `MAX(created_at)` 倒序（同一时间按轮次键倒序），先分页取当前页轮次再取调用；
`calls` 按 `created_at` 升序，同一时间按行 id 升序。

汇总口径：`call_count = len(calls)`；`success_count` 为 2xx 调用数，`failure_count` 为其余调用数；
五个 token 字段与 `cost_platform_nanos` 为组内调用求和（`cost_platform_nanos` 为十进制字符串）；
`started_at` 取最早调用的 `created_at - latency`，`ended_at` 取最晚 `created_at`，
`duration_ms = ended_at - started_at`（毫秒，非负）；轮级 `api_key_id` / `user_id` / `group_id`
取最早一条 `api_key_id != 0` 的调用，全部为 0 时回到最早调用。

`source` 取值：`header`（请求头 `X-Conversation-Request-ID` 显式指定，`turn_id` 为该头原始值）、
`inferred`（无轮次请求头，由 dsh 会话与最新用户提问推断）、`single`（单条轮；包括 `turn_key`
为空的历史行，接口把空的存储 `source` 映射为 `single`）。历史行 `key` 为 `r:<用量行 id>`、
`turn_id` 为空串。`currency` 取 `settings.platform_currency`，轮与调用金额均以该币种计。
DSH 请求的会话标识取 `X-Conversation-ID` / `x-deepseek-harness-session-id`，其次
`session-id` / `session_id` / `x-client-request-id` / `x-session-id`，最后请求体
`prompt_cache_key`；推断时忽略 DSH 注入的上下文与通知消息，以会话内最新开轮消息（真人提问，
或模型最终回复之后的 DSH 通知 / 代理消息）分组；DSH 的会话标题、摘要修复、压缩摘要等辅助请求
按 `single` 处理。

每条调用另带 `endpoint`（命中的数据面端点，无法归类或内部调用时为空串）与 `request_id`
（对应请求日志行 ID / `X-AIGate-Request-Id`，可用于在 `/admin/request-logs` 中定位该次调用；
未启用 requestlog 或历史行为空串）。调用内其余字段与 `/admin/usage/logs` 的行对象一致。

```json
{
  "turns": [
    {
      "key": "8f3c2a0b9d4e5f60718293a4b5c6d7e8f9a0b1c2d3e4f5a6b7c8d9e0f1a2b3c4",
      "source": "header",
      "turn_id": "conv-123",
      "started_at": "2026-09-01T15:59:59.488Z",
      "ended_at": "2026-09-01T16:00:00.512Z",
      "duration_ms": 1024,
      "api_key_id": 3,
      "user_id": 2,
      "group_id": 1,
      "call_count": 2,
      "success_count": 2,
      "failure_count": 0,
      "prompt_tokens": 240,
      "completion_tokens": 80,
      "total_tokens": 320,
      "prompt_cache_read_tokens": 0,
      "prompt_cache_write_tokens": 0,
      "cost_platform_nanos": "1000000000",
      "calls": [
        {
          "id": 10,
          "api_key_id": 3,
          "user_id": 2,
          "group_id": 1,
          "provider_model_id": 1,
          "service_model_id": 2,
          "model": "glm-5.1",
          "provider": "zhipu",
          "agent": "dsh",
          "endpoint": "/v1/chat/completions",
          "prompt_tokens": 120,
          "completion_tokens": 40,
          "total_tokens": 160,
          "prompt_cache_read_tokens": 0,
          "prompt_cache_write_tokens": 0,
          "status_code": 200,
          "latency": 512,
          "currency": "CNY",
          "cost_vendor_nanos": "500000000",
          "cost_platform_nanos": "500000000",
          "count_toward_quota": true,
          "created_at": "2026-09-01T16:00:00Z",
          "request_id": "req-abc"
        },
        {
          "id": 11,
          "api_key_id": 3,
          "user_id": 2,
          "group_id": 1,
          "provider_model_id": 1,
          "service_model_id": 2,
          "model": "glm-5.1",
          "provider": "zhipu",
          "agent": "dsh",
          "endpoint": "/v1/messages",
          "prompt_tokens": 120,
          "completion_tokens": 40,
          "total_tokens": 160,
          "prompt_cache_read_tokens": 0,
          "prompt_cache_write_tokens": 0,
          "status_code": 200,
          "latency": 256,
          "currency": "CNY",
          "cost_vendor_nanos": "500000000",
          "cost_platform_nanos": "500000000",
          "count_toward_quota": true,
          "created_at": "2026-09-01T16:00:00.512Z",
          "request_id": "req-def"
        }
      ]
    }
  ],
  "total": 12,
  "page": 1,
  "page_size": 50,
  "currency": "CNY"
}
```

错误：日期 / id 过滤 / 分页非法返回 `400`；数据库错误返回 `500`。旧的
`/admin/usage/logs` 与 `/admin/usage/export` 的字段与语义保持不变；`/api/user/usage/logs`
保留其分页与隔离语义，字段改为 §4.3 所述的服务端模型安全字段。

#### GET /admin/usage/export

以文件流导出用量明细（字段与 `/admin/usage/logs` 一致）；过滤参数与 `logs` 同源；导出按批流式写出（不会整表载入内存）。

| 参数 | 类型 | 说明 |
|------|------|------|
| `format` | string | `csv`（默认）或 `json`；其余取值返回 `400 format must be csv or json`。 |
| `start` / `end` / `user_id` / `group_id` / `api_key_id` / `provider_model_id` / `service_model_id` | — | 语义同 `/admin/usage/logs`。 |

- `format=csv` → `text/csv` 附件，首行为表头（`id,api_key_id,user_id,group_id,provider_model_id,service_model_id,model,provider,agent,prompt_tokens,completion_tokens,total_tokens,prompt_cache_read_tokens,prompt_cache_write_tokens,status_code,latency,cost_vendor_nanos,cost_platform_nanos,created_at`）。
- `format=json` → `{"logs": [ … ]}` 流式输出，行对象与 `logs` 一致（含 `agent`、`cost_vendor_nanos`、`cost_platform_nanos` 与 `currency`）。

两种格式里的金额都是**整数纳元**的十进制数字串（CSV 列与 JSON 字段同名），单位与两列含义见 §3.10。

```bash
curl -OJ "http://127.0.0.1:8080/admin/usage/export?format=csv&start=2026-09-01" \
  -H "Authorization: Bearer <ADMIN_TOKEN>"
```

#### GET /admin/usage/dashboard

按维度查询用量 Dashboard。仅统计已记账且计入配额的请求（含失败）；旧 `summary`/`logs`/`export` 的字段与语义保持不变。

| 参数 | 类型 | 说明 |
|------|------|------|
| `group_by` | string | `date`（默认）、`model`、`key`、`user`、`group`、`endpoint`、`agent` 或 `status_code`。 |
| `start` / `end` | string | `YYYY-MM-DD`，按业务时区解释；`end` 含当日整天；都不传则不限日期；非法日期或 `start > end` 返回 `400`。 |
| `provider_model_id` / `service_model_id` / `api_key_id` / `user_id` / `group_id` | integer | 可选精确过滤；参数出现即过滤，所以显式 `0` 也生效（`group_id=0` 表示未分组，`service_model_id=0` 表示未解析下游模型的流量）；出现但非合法非负整数返回 `400`。 |
| `endpoint` | string | 可选精确过滤；参数出现即过滤，`endpoint=` 匹配空串（无法归类的流量）。 |
| `agent` | string | 可选精确过滤，值为按当前 `settings.agent_ua_rules` 规则解析请求完整 `User-Agent` 得到的规范名（与 `/admin/usage/logs` 的 `agent` 字段同一口径）。仅允许与 `group_by=agent` 或 `group_by=date` 组合（两者均可再带 `endpoint`），且不能与模型 / 密钥 / 用户 / 分组的 id 过滤同时使用，其他组合返回 `400`。参数出现即过滤，`agent=` 匹配未知智能体（空串）；与 `group_by=date` 组合时得到该智能体的按日走势。 |
| `sort` | string | `cost`（默认）、`requests`、`tokens`、`success_rate` 或 `dimension`；`date` 与 `status_code` 固定升序。 |
| `order` | string | `asc` 或 `desc`（默认）。 |
| `limit` / `offset` | integer | `limit` 默认 50（上限 500），`offset` 默认 0；两者只影响 `rows`。 |

表选择（单表回答，不支持跨类过滤；如 `group_by=key` 同时带 `group_id` 等组合返回 `400`）：`date` 单独或仅带 `endpoint` 读 `daily_usage_keys`；`date` 带 `agent`（可再带 `endpoint`）读 `daily_usage_agents`；`date` 带一类实体过滤读该实体日表；`model`/`key`/`user`/`group` 各读其日表；`endpoint` 聚合 `daily_usage_keys`；`status_code` 读 `daily_usage_errors`（仅失败请求）。`totals` 与 `row_count` 始终覆盖完整过滤集合。按 `success_rate` 排序时无请求的行按 `0` 计。

```json
{
  "group_by": "model",
  "platform_currency": "CNY",
  "row_count": 123,
  "coverage_start": "2026-09-01",
  "rows": [
    {
      "provider_model_id": 1,
      "service_model_id": 2,
      "request_count": 3,
      "success_count": 2,
      "failure_count": 1,
      "prompt_tokens": 120,
      "completion_tokens": 40,
      "total_tokens": 160,
      "prompt_cache_read_tokens": 0,
      "prompt_cache_write_tokens": 0,
      "latency_sum_ms": 900,
      "timed_requests": 3,
      "cost_platform_nanos": "500000000"
    }
  ],
  "totals": {
    "request_count": 3,
    "success_count": 2,
    "failure_count": 1,
    "prompt_tokens": 120,
    "completion_tokens": 40,
    "total_tokens": 160,
    "prompt_cache_read_tokens": 0,
    "prompt_cache_write_tokens": 0,
    "latency_sum_ms": 900,
    "timed_requests": 3,
    "cost_platform_nanos": "500000000"
  }
}
```

每行只包含 `group_by` 选中的维度字段：按日期为 `date`；按模型为 `provider_model_id` 与 `service_model_id`；按密钥为 `api_key_id`；按用户为 `user_id`；按分组为 `group_id`；按智能体为 `agent`；按端点为 `endpoint`；按状态码为 `date`、`endpoint` 与 `status_code`。未选中的维度字段省略；选中的维度即使值为 `0` 或 `""` 也显式序列化，不省略。`status_code` 的行只有 `date`、`endpoint`、`status_code` 与 `request_count`，其 `totals` 只有 `request_count`。`coverage_start` 是所查数据表的最早日期，无数据时为 `null`。`cost_platform_nanos` 是结算币种纳元的十进制字符串；本接口不返回模型币种。

`GET /admin/usage/dashboard?group_by=agent` 返回形如 `{"agent": "dsh", …指标}` 的行（未知智能体为 `agent: ""`）；`GET /admin/usage/dashboard?group_by=date&agent=dsh` 返回该智能体的按日走势（行内不带 `agent` 字段）。

#### GET /admin/usage/group-tree

分组树用量报表：返回全部活跃分组（按 id 升序、零值补齐）及各自的自身用量（`direct`）与子树用量
（`subtree`，含自身与全部后代，包含已软删除后代的用量）。未分组流量（`group_id=0`）不进入结果。
数据取自 `daily_usage_groups` 异步日汇总，口径与用量看板一致。

| 参数 | 类型 | 说明 |
|------|------|------|
| `start` / `end` | string | `YYYY-MM-DD`，按业务时区解释；`end` 含当日整天；都不传则不限日期；非法日期或 `start > end` 返回 `400`。 |

```json
{
  "platform_currency": "CNY",
  "coverage_start": "2026-09-01",
  "groups": [
    {
      "id": 1,
      "name": "root",
      "parent_group_id": 0,
      "direct": { "request_count": 1, "total_tokens": 120 },
      "subtree": { "request_count": 1, "total_tokens": 120 }
    }
  ]
}
```

`direct` 与 `subtree` 的字段与 `/admin/usage/dashboard` 的 `totals` 一致：`request_count`、
`success_count`、`failure_count`、`prompt_tokens`、`completion_tokens`、`total_tokens`、
`prompt_cache_read_tokens`、`prompt_cache_write_tokens`、`latency_sum_ms`、`timed_requests`、
`cost_platform_nanos`。`coverage_start` 是过滤区间内日汇总表的最早日期，无数据时为 `null`。

错误：日期非法返回 `400`；数据库错误返回 `500`。

#### GET /admin/usage/budgets

管理端预算页的批量实时视图：一次返回全局、分组、普通用户、密钥四层预算规则的窗口与已用量。
需管理面 token（`Authorization: Bearer <ADMIN_TOKEN>`，见 §3 管理面）。

| 数组 | 规则来源 | 用量口径 |
|------|----------|----------|
| `global` | `settings.global_token_quota_rules` | 全站 |
| `groups[].usages` | `user_groups.global_token_quota_rules` | 该分组整棵子树（含自身与全部后代） |
| `users[].usages` | 普通用户的显式 `token_quota_rules` | 该用户本人的全部用量 |
| `keys[].usages` | `api_keys.token_quota_rules` | 该单个密钥 |

`users` 只列出普通用户（不含项目主体），且只反映本人显式配置的规则——从组默认成员规则或
`settings.default_token_quota_rules` 继承的策略不会出现在这里。规则为空、非法或 `[]` 的实体
仍会返回条目，其 `usages` 为 `[]`。`groups`、`users`、`keys` 三个数组均按实体 id 升序。

响应 `200 OK`：

```json
{
  "global": [
    {"rule_index": 0, "mode": "day", "limit": 100, "unit": "token", "used": "13",
     "active": true, "period_start": 1775088000, "period_end": 1775174400}
  ],
  "groups": [
    {"group_id": 1, "usages": [
      {"rule_index": 0, "mode": "day", "limit": 100, "unit": "token", "used": "10",
       "active": true, "period_start": 1775088000, "period_end": 1775174400}
    ]},
    {"group_id": 2, "usages": []}
  ],
  "users": [
    {"user_id": 2, "usages": [
      {"rule_index": 0, "mode": "month", "limit": 500, "unit": "token", "used": "6",
       "active": true, "period_start": 1775001600, "period_end": 1777676800}
    ]}
  ],
  "keys": [
    {"api_key_id": 3, "usages": [
      {"rule_index": 0, "mode": "day", "limit": 100, "unit": "token", "used": "6",
       "active": true, "period_start": 1775088000, "period_end": 1775174400}
    ]}
  ]
}
```

每条 `usages[]` 与 §4.2 的规则视图同形（`RuleUsage`）。错误：数据库错误返回 `500`。

#### GET /admin/usage/reconciliation

对账报表：汇总持久账本（`llm_usage_logs`）、配额预占（`quota_reservations` /
`quota_reservation_items`）与派生投影队列（`usage_outbox`）。需管理员访问 token。

| 参数 | 类型 | 说明 |
|------|------|------|
| `start` / `end` | string | 可选，半开 UTC 区间 `[start, end)`：`YYYY-MM-DD` 按业务时区解释（日期形式的 `end` 含当日整天），或 RFC 3339 时刻。非法值返回 `400 invalid start` / `invalid end`；倒置区间返回 `400 invalid time range`。**时间区间只过滤 `ledger`**（按 `llm_usage_logs.created_at`）；`reservations` 与 `outbox` 反映查询时刻的当前状态，不随时间范围变化。 |

响应 `200 OK`：

```json
{
  "ledger": {
    "rows": 3,
    "count_toward_quota_rows": 2,
    "non_quota_rows": 1,
    "total_tokens": 150,
    "total_cost_platform_nanos": "750",
    "unpriced_rows": 1
  },
  "reservations": {
    "status_counts": {"active": 2, "settled": 4, "released": 1, "expired": 1},
    "active_reserved_amount": 30,
    "overshoot_count": 1,
    "overshoot_total": 5,
    "settled_missing_usage_id": 0,
    "settled_missing_usage_row": 0,
    "released_with_usage_row": 0,
    "expired_with_usage_row": 0,
    "active_overdue": 1
  },
  "outbox": {
    "pending": 2,
    "dead": 1,
    "dead_samples": [
      {"usage_id": "…", "attempts": 10, "last_error": "…", "updated_at": "2026-12-27T04:00:00Z"}
    ]
  }
}
```

- `ledger.rows` 是区间内 `llm_usage_logs` 行数；`count_toward_quota_rows` / `non_quota_rows` 按 `count_toward_quota` 拆分；`total_tokens` 是 `total_tokens` 合计；`total_cost_platform_nanos` 是 `cost_platform_nanos` 合计（平台结算币种纳元，十进制字符串）；`unpriced_rows` 统计 `price_id = 0`（未选中价目/计价失败）的行数。
- `reservations.status_counts` 按状态统计预占条数（`active` / `settled` / `released` / `expired`）。`active_reserved_amount` 汇总整单 `active` 且未过期预占（`expires_at > now`）的明细 `reserved_amount`，是跨明细的原始诊断合计：不同桶/作用域（`global` / 分组 / 用户或项目 / 密钥 / `model`）以及 `token` 与 `cost` 两种单位的数值都按原值相加，因此它不是单一单位或单一作用域的总量，不能直接与某条配额上限比较。`overshoot_count` / `overshoot_total` 统计 `settled` 预占明细中 `actual_amount > reserved_amount` 的项数与 `actual_amount - reserved_amount` 合计，同样是跨作用域、跨单位的原始相加（属估算偏差，不是并发超卖）。
- `reservations` 一致性异常：`settled_missing_usage_id`（`settled` 缺 `usage_id`）、`settled_missing_usage_row`（`settled` 的 `usage_id` 关联不到账本行）、`released_with_usage_row` / `expired_with_usage_row`（`released` / `expired` 仍关联存在账本行）、`active_overdue`（`active` 且 `expires_at` 已过但尚未被清理改写成 `expired`，不计入 `active_reserved_amount`）。
- `outbox.pending` / `outbox.dead` 分别统计该状态的 outbox 条数。`outbox.dead_samples` 按 `updated_at` 倒序最多列出 20 条死信，每条含 `usage_id`、`attempts`、`last_error`、`updated_at`；无死信时为 `[]`。

错误：时间非法 `400`、无凭据 `401`、非管理员 `403`、数据库错误 `500`。

#### POST /admin/usage/outbox/retry

重驱动 outbox 死信：命中的 `status='dead'` 行置回 `pending`、`attempts` 清零、`next_attempt_at` 设为当前时刻，供 worker 重新投递。请求体可选（省略或为空等价于 `{}`）：

```json
{"usage_ids": ["0123…cdef"]}
```

`usage_ids` 省略、为空数组或 `null` 时重驱动全部死信，否则只匹配列出的 `usage_id`。返回 `200 OK` 与 `{"retried": n}`（本次置回 `pending` 的行数）。非法 JSON 返回 `400 invalid json body: ...`；无凭据 `401`、非管理员 `403`、数据库错误 `500`。

### 3.7 全局设置

全局设置以单行存储。

| 字段 | 类型 | 说明 |
|------|------|------|
| `default_token_quota_rules` | string | 规则数组的 JSON 文本，作用于既无个人规则也无组默认成员规则的用户。 |
| `global_token_quota_rules` | string | Org 档规则数组的 JSON 文本；始终生效，不再被组规则覆盖。 |
| `quota_unit` | string | 全局预算计量单位：`token` = Token 数量，`cost` = 平台结算币种金额（`platform_currency`）；实际缺省 `token`。所有预算规则必须使用该单位，详见下文「全局预算计量单位」。 |
| `global_quota_scope` | string | 兼容字段（`site` 或 `group`）：仍校验与存储，但不再影响配额判定。 |
| `global_rpm_limit` | integer | 全站（Org）整体每分钟请求数上限；默认 `0` = 不限。 |
| `global_tpm_limit` | integer | 全站（Org）整体每分钟 token 数上限；默认 `0` = 不限。 |
| `global_max_parallel_requests` | integer | 全站（Org）最大并发请求数；默认 `0` = 不限。 |
| `user_key_limit` | integer | 每用户自助密钥数量上限，默认 `5`；`0` = 不限（见 §4.4）。 |
| `platform_currency` | string | 平台结算币种（ISO 4217 大写），默认 `CNY`。每笔请求的 `cost_platform_nanos` 按记账时刻汇率折算到该币种并定死。 |
| `agent_ua_rules` | array | User-Agent 规范化规则数组，元素为 `{pattern, name?}`：`pattern` 为正则；`name` 省略或为空时须恰好包含一个捕获组，用其捕获文本作为规范名；`name` 非空时为固定名，且 `pattern` 不得含捕获组；规范名须为 ASCII 小写、仅 RFC 9110 产品 token 字符、不超过 64 字节。数组顺序即匹配优先级。服务启动时若尚未初始化会写入 9 条初始规则（旧内置识别规则），默认行为与旧内置规则一致；`[]` 表示显式清空（重启不会重新写入初始规则）。 |
| `smtp_host` | string | SMTP 主机；`""` = 邮件通道关闭（站内通知照常工作）。 |
| `smtp_port` | integer | SMTP 端口；配置 `smtp_host` 时必填且在 1..65535。 |
| `smtp_username` | string | SMTP 用户名；`""` = 不认证；`smtp_host` 非空且用户名非空时必须有已保存密码。 |
| `smtp_password_set` | bool | **只读输出**：是否已保存 SMTP 密码；密码、密文与掩码永不返回。 |
| `smtp_from` | string | 发件人地址（`a@b` 或 `显示名 <a@b>`）；配置 `smtp_host` 时必填。 |
| `smtp_security` | string | 连接加密方式：`none`、`starttls`（默认）或 `tls`；始终校验证书，不提供跳过证书校验的开关。 |
| `public_base_url` | string | 站点访问地址前缀（邮件里拼绝对链接用，如 `https://aigate.example.com/ui`）；可为 `""`。 |
| `cost_alert_enabled` | bool | 成本告警总开关；默认 `true`。为 `false` 时跳过燃烧率与成本突增评估（覆盖配置与 showback 不受影响，见 §3.19）。 |
| `cost_burn_threshold_percent` | integer | 燃烧率阈值百分比，1..100，默认 `90`；触发规则见 §3.19。 |
| `cost_spike_multiplier` | number | 成本突增倍率，1..1000，默认 `2`。 |
| `cost_spike_min_amount` | integer | 成本突增最小金额（结算币种整单位，`>= 0`），默认 `1`；`0` = 无门槛。 |

#### GET /admin/settings

服务启动时创建默认行；若 `agent_ua_rules` 尚未初始化，此时写入 9 条初始规则（旧内置识别规则）。
除 `agent_ua_rules` 外默认为 `"[]"`、`"[]"`、`token`、`site`、`0`、`0`、`0`、`5`、`CNY`；SMTP 字段默认
`smtp_security = "starttls"`，其余为空/`0`（因此 `smtp_password_set` 为 `false`）；成本告警字段默认
`cost_alert_enabled = true`、`cost_burn_threshold_percent = 90`、`cost_spike_multiplier = 2`、
`cost_spike_min_amount = 1`。因此 `GET` 总是返回已存储的 `agent_ua_rules`；仅当管理员显式清空后才是 `[]`。

```json
{
  "default_token_quota_rules": "[]",
  "global_token_quota_rules": "[]",
  "quota_unit": "token",
  "global_quota_scope": "site",
  "global_rpm_limit": 0,
  "global_tpm_limit": 0,
  "global_max_parallel_requests": 0,
  "user_key_limit": 5,
  "platform_currency": "CNY",
  "agent_ua_rules": [
    {"pattern": "(?i)^(codex)(?:[-_]|[/;(\\s]|$)"},
    {"pattern": "(?i)^deepseek-harness(?:[-_]|[/;(\\s]|$)", "name": "dsh"}
  ],
  "smtp_host": "",
  "smtp_port": 0,
  "smtp_username": "",
  "smtp_password_set": false,
  "smtp_from": "",
  "smtp_security": "starttls",
  "public_base_url": "",
  "cost_alert_enabled": true,
  "cost_burn_threshold_percent": 90,
  "cost_spike_multiplier": 2,
  "cost_spike_min_amount": 1
}
```

#### PUT /admin/settings

局部更新。

| 字段 | 类型 | 说明 |
|------|------|------|
| `default_token_quota_rules` | string | 必须是合法 JSON **数组**（空串或 `null` 被拒绝）。 |
| `global_token_quota_rules` | string | 必须是合法 JSON 数组。 |
| `quota_unit` | string | 可选。只能是 `token` 或 `cost`，否则返回 `400 quota_unit must be token or cost`。切换受守卫约束（见下文「全局预算计量单位」）；不会做 Token 与金额的换算。 |
| `global_quota_scope` | string | 必须为 `site` 或 `group`；仅为兼容接受，不再影响配额判定。 |
| `global_rpm_limit` | integer | 必须 `>= 0`；`0` = 不限。负值 → `400 global_rpm_limit must be >= 0`。 |
| `global_tpm_limit` | integer | 必须 `>= 0`；`0` = 不限。负值 → `400 global_tpm_limit must be >= 0`。 |
| `global_max_parallel_requests` | integer | 必须 `>= 0`；`0` = 不限。负值 → `400 global_max_parallel_requests must be >= 0`。 |
| `user_key_limit` | integer | 必须 `>= 0`；`0` 表示不限。 |
| `platform_currency` | string | 必须是 ISO 4217 三位字母；空串被拒绝（结算币种没有「未配置」态）。大小写不敏感，落库为大写。改动只影响此后记账的请求。 |
| `agent_ua_rules` | array | 可选。省略保持不变；`[]` 清空；数组整体替换并保留顺序。元素校验同 `GET` 的字段说明：非数组、未知字段、空/非法正则、捕获组数量不符、固定名不合法均返回 `400` 且不落库。保存后本实例立即生效，其他实例在 30 秒内收敛。 |
| `smtp_host` | string | `""` 表示停用邮件通道；保存时先去首尾空白，内部含空白或控制字符则拒绝。 |
| `smtp_port` | integer | `smtp_host` 非空时必填且在 1..65535。 |
| `smtp_username` | string | `smtp_host` 非空时，非空用户名必须有已保存或本次设置的密码，否则 `400 smtp password is required when smtp_username is set`；`smtp_host` 为空时不校验该项。 |
| `smtp_password` | string | **只写**：出现且非空时更新密码（落库加密）；省略或空串保持原密码（不能用空值清除）。明文最长 256 字节（`400 smtp_password must be at most 256 bytes`）。 |
| `smtp_from` | string | `smtp_host` 非空时必填，且必须能被 `net/mail.ParseAddress` 解析出非空地址。 |
| `smtp_security` | string | 必须为 `none`、`starttls` 或 `tls`；`smtp_host` 为空时也校验。 |
| `public_base_url` | string | `""` 允许；非空必须是带主机名的绝对 `http`/`https` URL，不含查询/片段，尾部 `/` 保存时去掉。 |
| `cost_alert_enabled` | bool | 可选；省略保持原值。 |
| `cost_burn_threshold_percent` | integer | 可选；须在 1..100，否则返回 `400 cost_burn_threshold_percent must be between 1 and 100`。 |
| `cost_spike_multiplier` | number | 可选；须在 1..1000，否则返回 `400 cost_spike_multiplier must be between 1 and 1000`。 |
| `cost_spike_min_amount` | integer | 可选；须 `>= 0`，负值返回 `400 cost_spike_min_amount must not be negative`。 |

`agent_ua_rules` 校验失败返回 `400`，文案以 `agent_ua_rules` 开头；元素错误带规则下标（如 `agent_ua_rules[0].pattern is not a valid regular expression: …`）。

SMTP 字段按「当前已保存配置 + 本次提交字段」合并后的生效配置整体校验；任一项非法则整个请求
返回 `400` 且不写库。`smtp_password_set` 只读，请求中出现会被忽略。审计逐字段记录变更，
`smtp_password` 只记 `***`/`***`。

成本告警字段非法时整个请求在写库前被拒绝；四个成本告警字段的变更与其他设置字段一样记录在
`settings` 资源的审计中。

依赖 `smtp_host` 的校验（端口、发件人、用户名必须有密码）只在 `smtp_host` 非空时生效；
`smtp_host` 为空时只校验 `smtp_security`、`smtp_password` 长度上限与 `public_base_url`。

```bash
curl -X PUT http://127.0.0.1:8080/admin/settings \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"global_rpm_limit": 600, "user_key_limit": 10}'
```

响应 `200 OK` —— 完整的设置对象。

| 状态码 | 条件 |
|--------|------|
| 200 | 已更新。 |
| 400 | JSON 非法；配额规则不是 JSON 数组；scope 非法；`user_key_limit < 0`；负值限流/并发上限；`platform_currency` 非法；`agent_ua_rules` 非数组、含未知字段、正则非法、捕获组数量不符或固定名不合法；SMTP 配置非法（security 取值、host/port、发件人、密码长度、`smtp_host` 非空时的用户名密码要求、`public_base_url`）；成本告警字段非法（`cost_burn_threshold_percent`、`cost_spike_multiplier`、`cost_spike_min_amount`）；`quota_unit` 非法或被切换守卫阻止。 |
| 500 | 数据库错误；或设置已保存但当前实例重载 User-Agent 规则失败（`settings saved, but this instance failed to reload user-agent rules: …`）。 |

##### 全局预算计量单位

`quota_unit` 固定全站所有预算规则的计量单位：`token` 比较 `SUM(total_tokens)`；`cost` 以
`limit × 1_000_000_000` 纳元比较 `SUM(cost_platform_nanos)`（`limit` 为结算币种整单位金额）。
不存在 Token 与金额的换算，切换不会改写任何限额。

- **规则写入**：设置（`default_token_quota_rules`、`global_token_quota_rules`）、分组
  （`token_quota_rules`、`global_token_quota_rules`、`member_token_quota_cap`、
  `shared_token_quota_cap`）、用户、项目、密钥与导入路径都按当前单位校验每条规则；单位不一致
  返回 400（错误前缀为被校验的字段名，如设置的
  `default_token_quota_rules: rule unit "cost" does not match quota_unit "token"`、
  分组/用户/项目/密钥写入的 `token_quota_rules: rule unit "cost" does not match quota_unit "token"`），
  不会被改写。`token` 单位下规则不写 `unit`，`cost` 单位下规则必须显式携带 `"unit":"cost"`
  （省略按 token 处理并返回 400）。`""` 与 `[]` 不含规则，始终允许。
- **切换守卫**：`PUT` 请求的 `quota_unit` 与当前值不同时，除同一请求中显式提供的两条 settings
  规则字段外，任何预算作用域仍有规则都会阻止切换，返回
  `400 quota_unit cannot be changed while quota rules exist in <字段列表>`。`limit=-1` 的规则也算；
  空串或 `[]` 不算。字段名形如 `users.token_quota_rules`、`user_groups.member_token_quota_cap`、
  `api_keys.token_quota_rules` 等。
- **同请求替换 settings 规则**：请求可以同时切换单位并替换两条 settings 规则字段，它们按新单位
  校验；原样回提交旧单位规则会因校验失败被 400 拒绝，而不是被静默改写——请提交 `"[]"` 或先改成
  新单位规则。未提供 settings 规则字段且库里已有规则时，按已有规则阻止切换。
- **启动解析**：`settings.quota_unit` 是新增列（MySQL 升级脚本
  `sql/20261225-quota-unit.sql`；全新安装使用 `sql/init.sql`）。升级后的存量行初始为空串；
  服务对外前启动会扫描全部预算作用域：无规则 → `token`；全部规则单位唯一 → 该单位；混合单位，
  或规则与已设值冲突，则拒绝启动并列出冲突字段（形如 `字段(单位)`，例如
  `quota rules use mixed units: api_keys.token_quota_rules(cost), users.token_quota_rules(token)`）。
  启动不会改写任何限额。
- **模型日配额**：`ai_model.quota_day` 没有 `unit` 字段，不纳入本设置，始终按 Token 数量。
- **审计**：设置更新记录在 `settings` 资源上；`quota_unit` 变化会产生 `quota_unit` 的
  before/after 审计项。
#### POST /admin/settings/test-email

用**当前已保存**的 SMTP 配置同步发送一封测试邮件（标题 `[AIGate] 测试邮件`，超时 10 秒）。
不写 `notifications` 行、不发 webhook、不改设置。仅系统管理员可用（权限同其他全局设置路由）。

请求体：

```json
{"to": "ops@example.com"}
```

| 状态码 | 条件 |
|--------|------|
| 200 | 已发送：`{"ok": true}`。 |
| 400 | JSON 非法（`invalid json body: ...`）；`to` 无法解析（`invalid email address`）；SMTP 未配置或不完整（`smtp is not configured`）。 |
| 401 | 未认证。 |
| 403 | 角色不足，或 Cookie 会话认证调用缺少 `X-CSRF-Token`（`invalid csrf token`）。 |
| 500 | 数据库错误。 |
| 502 | 发送失败：`failed to send test email`（详细错误只记服务端日志）。 |

#### GET /admin/settings/agent-ua-samples

返回数据面累计观察到的原始 `User-Agent` 字符串（按字节精确、大小写敏感去重），并按**当前**
`agent_ua_rules` 规则快照逐行实时分类。仅系统管理员可用（权限同其他全局设置路由）；无请求体、
无 query 参数。

```json
{
  "samples": [
    {
      "user_agent": "codex/1.0",
      "request_count": 12,
      "first_seen_at": "2026-12-25T10:00:00Z",
      "last_seen_at": "2026-12-25T12:30:00Z",
      "agent": "codex",
      "matched_rule_index": 0,
      "match_kind": "rule"
    }
  ],
  "rule_count": 9,
  "limit": 2000
}
```

| 字段 | 类型 | 说明 |
|------|------|------|
| `samples` | array | **恒为数组**；空列表为 `[]`，不会是 `null`。按 `request_count` 降序、`last_seen_at` 降序、`id` 升序排列。 |
| `samples[].user_agent` | string | 未经改写的原始 `User-Agent` 头。 |
| `samples[].request_count` | integer | 携带该原文的请求次数。 |
| `samples[].first_seen_at` / `last_seen_at` | string | 首次与最近一次观察到的时间，RFC 3339。 |
| `samples[].agent` | string | 当前规则给出的规范名；未命中规则时为空串。 |
| `samples[].matched_rule_index` | integer | 命中的 `agent_ua_rules` 下标，**从 0 开始**；未命中任何规则时为 `-1`。 |
| `samples[].match_kind` | string | `rule` = 命中普通规则；`prefix` = 命中默认兜底规则 `^([^/;(\s]+)`，`agent` 取首个产品 token；`none` = 未命中任何规则（`agent` 为空串、`matched_rule_index` 为 `-1`）。 |
| `rule_count` | integer | 本次响应所用规则快照的条数；规则未初始化时为 `0`。 |
| `limit` | integer | 观察列表容量上限（`2000`），达到上限后不再接纳新的 `User-Agent`。 |

分类在每次读取时按当前规则快照现场计算、不落库：保存新规则后下一次读取立即变化，既不会改写已存
样本，也不回溯重算历史；启用该功能之前的请求不做回填。空列表也会返回 `samples`、`rule_count`
与 `limit`。

| 状态码 | 条件 |
|--------|------|
| 200 | 返回列表。 |
| 401 | 未认证。 |
| 403 | 角色不足，或 Cookie 会话认证调用缺少 `X-CSRF-Token`（`invalid csrf token`）。 |
| 500 | 数据库错误。 |

### 3.8 webhook

> **软删除**：本节资源的删除接口均为逻辑删除——行保留在库中（`deleted_at` 记删除时间），不是物理删除，可由运维恢复。

webhook 订阅用于接收出站事件。投递是异步且带签名的；确切语义见附录。

webhook 对象的字段：

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | integer | 服务端分配。 |
| `name` | string | |
| `url` | string | 接收端地址；必须为 `http` 或 `https`。 |
| `secret` | string | **恒为掩码**（只写不读回）。 |
| `event_types` | array | 订阅的事件类型；`[]` 表示订阅全部。 |
| `enabled` | bool | 禁用后不接收任何投递。 |
| `created_at` / `updated_at` | string | RFC 3339 时间戳。 |

#### POST /admin/webhooks

| 字段 | 类型 | 必填 | 默认值 | 说明 |
|------|------|------|--------|------|
| `name` | string | 否 | `""` | |
| `url` | string | **是** | — | 必须能解析为带 host 的 `http`/`https` URL。 |
| `secret` | string | 否 | `""` | 用于签名投递（至多 256 字节）；绝不回读。 |
| `event_types` | array | 否 | `[]` | 非空字符串；`[]`（或省略）表示订阅全部。 |
| `enabled` | bool | 否 | `true` | |

```bash
curl -X POST http://127.0.0.1:8080/admin/webhooks \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"name": "siem", "url": "https://example.com/hooks/llm",
       "secret": "<HMAC_SECRET>", "event_types": ["quota.exceeded"]}'
```

响应 `201 Created` —— webhook 对象；`secret` 为掩码。

| 状态码 | 条件 |
|--------|------|
| 201 | 已创建。 |
| 400 | JSON 非法；URL 非法；`event_types` 含空串。 |
| 500 | 数据库错误。 |

#### GET /admin/webhooks

```json
{"webhooks": [ /* webhook 对象，secret 已掩码 */ ]}
```

#### GET /admin/webhooks/{id}

响应 `200 OK` —— 单个 webhook 对象（secret 掩码）；不存在时 `404 webhook not found`。

#### PUT /admin/webhooks/{id}

局部更新。

| 字段 | 类型 | 说明 |
|------|------|------|
| `name` | string | |
| `url` | string | 必须是合法 `http(s)` URL。 |
| `secret` | string | **空串表示保持不变**——该字段不可读回，因此也无法用空值清空。 |
| `event_types` | array | 整体替换订阅集合；`[]` 表示订阅全部。 |
| `enabled` | bool | |

响应 `200 OK` —— 更新后的 webhook 对象。

#### DELETE /admin/webhooks/{id}

响应 `200 OK`：

```json
{"ok": true}
```

#### GET /admin/webhooks/{id}/deliveries

该订阅的投递记录，按时间倒序分页（`page` 默认 1，`page_size` 默认 50，上限 500）。

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | integer | 投递 ID。 |
| `webhook_id` | integer | 所属订阅。 |
| `event_type` | string | 投递的事件类型。 |
| `status` | string | `pending`、`success` 或 `failed`。 |
| `attempts` | integer | 已尝试次数。 |
| `last_status` | integer | 最后一次尝试的 HTTP 状态码（网络错误为 `0`）。 |
| `last_error` | string | 最后一次尝试的错误文本。 |
| `created_at` / `updated_at` | string | RFC 3339 时间戳。 |

```json
{
  "deliveries": [
    {"id": 11, "webhook_id": 1, "event_type": "quota.exceeded", "status": "success",
     "attempts": 2, "last_status": 200, "last_error": "",
     "created_at": "2026-09-01T16:00:00Z", "updated_at": "2026-09-01T16:00:06Z"}
  ],
  "total": 1,
  "page": 1,
  "page_size": 50
}
```

### 3.9 导入

一次性导入存量数据（分组、用户、凭据、上游模型、下游模型、路由边与密钥）。这是唯一的**批量**写入入口——
每个实体另有各自的 `POST` 端点，`GET /admin/usage/export` 是用量明细导出，与本接口无关。

**处理顺序**固定为
`user_groups → users → credentials → provider_models → service_models → targets → auto service models → keys`：
后者可引用同一请求中先前创建的实体（上游模型按名字引用凭据、路由边引用下游名与上游模型、
密钥引用下游名）。`dry_run=true` 只做校验与计划，不写库。`auto service models` 步骤位于
显式 `service_models` 与 `targets` 之后：本次新建的每个 `(provider, model_id)` 模型组都会
ensure 其自动服务模型与 `auto_created=true` 关联边（见 §3.11），因此显式导入的同名服务模型
优先，自动 ensure 按 skipped 告警。

payload 的分节名（`provider_models[]`、`service_models[]`、`targets[]`、`keys[]`）是**导入契约**，
保持不变；合并后的 schema 下它们分别创建 `model_type='up'` / `model_type='down'` 的 `ai_model`
行与 `ai_model_targets` 边。

分组导入保持扁平：`user_groups[]` 不接受 `parent_group_id` 字段，导入的分组一律为根节点
（`parent_group_id = 0`）；payload 中未知的 `parent_group_id` 会被忽略。如需父子关系，
请在导入后通过 `PUT /admin/user-groups/{id}` 设置。

**幂等键** —— 已存在的实体记为 `skipped`，因此重跑同一份 payload 不会产生重复数据：

| 种类 | 幂等键 |
|------|--------|
| `user_groups` | `name` |
| `users` | `name` |
| `credentials` | `name` |
| `provider_models` | `(provider, model_id)`（up 行内） |
| `service_models` | `name_key`（由 `name` 归一化生成，down 行内） |
| `targets` | `(下游名 name_key, (provider, model_id))` —— 按上游**身份** `(provider, model_id)` 而不是数值 ID 做键，因此 `dry_run` 下新建行也能一致解析 |
| `keys` | `token`（哈希后比较） |

**同一份 payload 内**重复出现的条目按同一口径处理（第二条记为 `skipped`），因此 payload 里
出现重复是合法的。

自动服务模型及其 `auto_created` 关联边按本次新建的上游模型组维护，并在 `details` 中以
`service_model` / `target` 记录。名称键冲突时记一条 `service_model` 的 `skipped` 告警，
`message` 为 `auto service model skipped: name key already taken`（计入 `skipped`，不计入
`errors`）。`dry_run=true` 同样报告计划中的自动 `created` / `skipped` 明细，但不写库。

**请求体**

| 字段 | 类型 | 说明 |
|------|------|------|
| `dry_run` | bool | 只做计划，不写库。 |
| `user_groups[].name` | string | 必填。 |
| `user_groups[].token_quota_rules` | string | 可选；校验同 `/admin/user-groups`。 |
| `users[].username` | string | 必填。导入的用户不设置邮箱、密码与访问 token；需管理员通过 `PUT /admin/users/{id}` 设置凭据。 |
| `users[].display_name` | string | 可选，显示名。 |
| `users[].role` | string | `admin`、`group_admin`、`project_admin` 或 `user`；默认 `user`。 |
| `users[].group` | string | 分组**名**；空 = 不指定。必须能解析到库中/本次计划的分组。 |
| `credentials[].name` | string | 必填。 |
| `credentials[].description` | string | 可选。 |
| `credentials[].enabled` | bool | 可选；默认 `true`。 |
| `credentials[].secrets` | array | 与 `POST /admin/credentials` 同一形态与校验：`[{key, value, location}]`；`key` 必填，`location` 只支持 `header`（省略即 `header`）。value 加密落库、绝不回显。 |
| `provider_models[].provider` / `model_id` | string | `model_id` 必填；`(provider, model_id)` 为幂等键。 |
| `provider_models[].url` | string | 必填。 |
| `provider_models[].credential` | string | 凭据**名**；空 = 不引用凭据。必须能解析到库中/本次计划的凭据。 |
| `provider_models[].protocol_types` | string[] | 协议集合（写入 `ai_model.protocol_type` 列）：`openai-completions`、`anthropic-messages`、`openai-responses`、`openai-decisions`、`systemone`、`gemini-generate-content`、`openai-embeddings`、`openai-images` 或 `cohere-rerank`。 |
| `provider_models[].model_name` | string | 可选展示名。 |
| `provider_models[].quota_day` / `enabled` | integer / bool | 可选；默认 `-1` / `true`。 |
| `provider_models[].context_window` | integer | 可选能力声明；须 `>= 0`（校验同 `POST /admin/provider-models`），并复制到自动创建的服务模型。 |
| `provider_models[].max_output_tokens` | integer | 可选能力声明；须 `>= 0`，并复制到自动创建的服务模型。 |
| `provider_models[].supports_image` | bool | 可选能力声明；复制到自动创建的服务模型。 |
| `provider_models[].effort_levels` | array | 可选；校验与归一化同 `POST /admin/provider-models`，并复制到自动创建的服务模型。 |
| `provider_models[].compat_options` | object | 可选；校验同 `POST /admin/provider-models`。 |
| `service_models[].name` | string | 必填。对外下游名；`name_key` 由它派生。 |
| `service_models[].display_name` / `description` | string | 可选。 |
| `service_models[].enabled` | bool | 可选；默认 `true`。 |
| `service_models[].routing_strategy` | string | 必填；必须是已注册策略（见 `GET /admin/service-models/strategies`）。 |
| `service_models[].routing_strategy_args` | string | 策略私有配置 JSON；校验与规范化同 `POST /admin/service-models`。 |
| `service_models[].classification_frequency` | string | 可选；`every_request`（默认）、`per_message` 或 `per_session`，校验同 `POST /admin/service-models`。 |
| `service_models[].aliases` | array | 可选全局别名；校验同 `POST /admin/service-models`（见 §3.11）。导入引用键仍是规范名 `name`。 |
| `service_models[].context_window` / `max_output_tokens` / `supports_image` / `effort_levels` | integer / integer / bool / array | 可选能力声明；仅供 `/v1/models` 展示，不参与网关强制。 |
| `targets[].service_model` | string | 下游**名**；必填且必须能解析。 |
| `targets[].provider` / `model_id` | string | 上游模型引用；必填且必须解析到库中/本次计划的上游行（`model_type='up'` 的 `ai_model`）。 |
| `targets[].priority` | integer | 可选；默认 `0`。越小越先尝试。 |
| `targets[].enabled` | bool | 可选；默认 `true`。 |
| `targets[].tier` | string | 可选层级标签；去首尾空白且最多 64 个字符（超长时该条目记 `error`，文案 `tier must not exceed 64 characters`）。`service_models` 条目配置了 `tiers` 时，保存该服务模型会按本次导入声明的目标集合校验层级引用与 `default_model_id`；不通过则记为该服务模型的 `error` 明细且不写库，`dry_run` 走同一套校验。 |
| `keys[].token` | string | **明文**，必填。导入时哈希，明文不落库、不回显。 |
| `keys[].user` | string | 属主**名**，必填且必须可解析。 |
| `keys[].group` | string | 分组名；空 = 不指定。 |
| `keys[].name` / `max_tokens` | string / integer | 可选。 |
| `keys[].service_models` | array | 该密钥可调用的下游**名**；空 = 该密钥不能调用任何模型。同一条目内重复会被拒绝。 |

上游密钥**不**在模型行里：写进 `credentials[].secrets`，再由 `provider_models[].credential`
按名引用。

导入的关联边**没有 weight 字段**，也不能设置 `auto_created`；路由权重只存在于所属服务模型的
`routing_strategy_args`（见 §3.11），导入的手工边一律落为 `auto_created=false`。
导入条目中旧版的 `scope` / `scope_id` 字段会被忽略。
`routing_strategy` 为 `keyword` 的服务模型由规则派生候选边（见 §3.11「派生候选边」）：新建时按
规则写入，`targets` 中显式指向它的条目会被跳过（`details` 记 `skipped`，`message` 为
`candidate targets are derived from keyword rules`）。

**响应**

```json
{
  "dry_run": false,
  "summary": {"created": 7, "skipped": 1, "errors": 1},
  "details": [
    {"kind": "group", "ref": "team-a", "action": "created"},
    {"kind": "provider_model", "ref": "zhipu/glm-5.1", "action": "created"},
    {"kind": "target", "ref": "glm-5.1→zhipu/glm-5.1", "action": "created"},
    {"kind": "key", "ref": "[REDACTED]…wxyz", "action": "error", "message": "user not found: bob"}
  ]
}
```

- `details[].kind` 取值 `group` / `user` / `credential` / `provider_model` / `service_model` /
  `target` / `key`。
- `details[].action` 取值 `created` / `skipped` / `error`；错误时给出 `message`。
  自动创建同名冲突表现为 `service_model` 条目、`action=skipped`，并带 `message`
  （`auto service model skipped: name key already taken`）。
- `details[].ref` 只承载非敏感标识——名字、`provider/model_id`、
  `下游名→provider/model_id`、或 token 展示前缀，
  绝不含 token 明文，也绝不含密钥值。

单条失败会被记录且不中断其余条目；请求本身返回 `200`。导入的用户**不返回**访问 token，且创建时不设置邮箱与登录密码，因此管理员需先通过 `PUT /admin/users/{id}` 设置凭据，之后用户才能登录并通过 `POST /api/user/token` 自行生成或 rotate token。

```bash
curl -X POST http://127.0.0.1:8080/admin/import \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{
    "dry_run": true,
    "user_groups": [{"name": "team-a", "token_quota_rules": "[{\"mode\":\"day\",\"limit\":1000000}]"}],
    "users": [{"username": "bob", "role": "user", "group": "team-a"}],
    "credentials": [{"name": "zhipu", "secrets": [{"key": "Authorization", "value": "Bearer <上游密钥>"}]}],
    "provider_models": [{"provider": "zhipu", "model_id": "glm-5.1", "url": "https://open.bigmodel.cn/api/paas/v4",
                         "credential": "zhipu", "protocol_types": ["openai-completions"]}],
    "service_models": [{"name": "glm-5.1", "routing_strategy": "decision",
                        "routing_strategy_args": "{\"decision_model_id\": 1, \"tiers\": [{\"id\": \"simple\", \"name\": \"SIMPLE\"}, {\"id\": \"complex\", \"name\": \"COMPLEX\"}], \"fallback_tier\": \"complex\"}"}],
    "targets": [{"service_model": "glm-5.1", "provider": "zhipu", "model_id": "glm-5.1", "tier": "simple"}],
    "keys": [{"name": "bob-default", "user": "bob", "group": "team-a", "token": "sk-legacy-…",
              "service_models": ["glm-5.1"]}]
  }'
```

### 3.10 计费与金额

网关可以在 token 之外**按钱**计量：每个模型可配价目，每笔请求记录花了多少，配额可以按
金额限额，用量报表也能给出金额。这些都默认关闭——模型不配 `currency` 时一切照旧记 `0`。

#### 金额一律是纳元（JSON 字符串）

API 里所有金额都是**整数纳元**（字段后缀 `_nanos`），1 纳元 = `1e-9` 个币种单位，
1 个币种单位 = `1000000000` 纳元。因此 0.075 元/百万 token 记作单价 `"75000000"`，
1 token 的成本是 `75` 纳元，不再像微元那样被截断为 0。

跨 JSON API 的 `*_nanos` 字段——价目的 `base.*_nanos` 与 `rates[].amount_nanos`、
用量的 `cost_vendor_nanos` / `cost_platform_nanos`、汇总的
`total_cost_platform_nanos`——一律用**十进制字符串**（`"75000000"`，匹配
`^[0-9]+$`）传输；服务端内部为 int64。原因是 JS `Number` 的安全整数上限约 `9e15`，
纳元下约 900 万币种单位就会越界。请求中 `*_nanos` 使用 JSON 数字、负数、非数字字符串
或超过 int64 的值都返回 400。CSV 导出使用同名的 `cost_vendor_nanos` /
`cost_platform_nanos` 列，值是十进制数字串。`/api/user/quota` 的 `used` 也统一为
字符串（token 与 cost 一致），`limit` 保持 JSON 数字。

单价单位仍是**每百万 token 的金额单位数**，现在刻度是纳元：「1 元/百万 token」记作
`"1000000000"`，「0.075 元/百万」记作 `"75000000"`。成本公式为
`Σ(组件 token 数 × 组件单价_nanos) / 1_000_000`，128 位乘加、结果饱和到 int64 上界。
**`currency_rates.rate_micros` 不变**：汇率仍是微元比率（JSON 数字），折算公式仍是
`amount × rate_micros / 1e6`，只是 `amount` 现在以纳元计。

#### 两个金额列、两种币种

每行用量带两个金额，都在记账时刻定死（字段为纳元十进制字符串）：

| 字段 | 币种 | 含义 |
|------|------|------|
| `cost_vendor_nanos` | 记账时选中上游行的 `ai_model.currency` | 这笔请求在厂商币种下花了多少。 |
| `cost_platform_nanos` | `settings.platform_currency`（默认 `CNY`） | 同一笔花费按记账时刻生效的汇率折算到结算币种的结果。 |

两列只在请求记账时写一次。此后追加价目、改模型币种、改汇率或改 `platform_currency`
**都不会改写历史**（显式价目纠错重算除外，见下）：老行保持当时记账的金额。模型币种与
结算币种相同时无需汇率（`platform = vendor`）。两者不同且记账时刻没有可用汇率时，
模型币种金额照常落库，平台金额记 `"0"`。

用量行不冗余币种：`cost_vendor_nanos` 的币种要去 `ai_model.currency`（上游行）取。这也是为什么
汇总行的 `currency` 只描述 `cost_platform_nanos`（以及 `group_by=model` 时的模型币种金额），
以及为什么 `cost_vendor_nanos` 在 `group_by=model` 之外恒为 `"0"`。

#### 价目快照：base + rates 扩展费率

价目以**追加式快照**保存。每份快照由规则头、四个**基础价** `base` 与若干**扩展费率行**
`rates` 组成，不再有固定的峰谷六列：

| 字段 | 说明 |
|------|------|
| `base.input_nanos` / `base.output_nanos` / `base.cache_read_nanos` / `base.cache_write_nanos` | 基础输入 / 输出 / 缓存读 / 缓存写价（纳元/百万 token，十进制字符串）。任何组件找不到扩展行时的最终回退值；`0` 是合法价格。 |
| `rates[].component` | `input` / `output` / `cache_read` / `cache_write`。 |
| `rates[].period` | `peak` / `offpeak` / `""`（空串 = 不分时段的通配行）。 |
| `rates[].context_min_tokens` | 该行生效的最小 prompt token 数（整数，`>= 0`，`0` = 基础档）。 |
| `rates[].amount_nanos` | 该行单价（纳元/百万 token，十进制字符串）。 |

扩展费率行按 `(component, period, context_min_tokens)` 唯一。计价过程：

1. **Token 拆分**：`prompt = max(0, prompt_tokens)`；
   `cache_read = min(max(0, prompt_cache_read_tokens), prompt)`；
   `cache_write = min(max(0, prompt_cache_write_tokens), prompt - cache_read)`；
   `input = prompt - cache_read - cache_write`；`output = max(0, completion_tokens)`。
   四个分量都非负且 `input + cache_read + cache_write == prompt`。
2. **每个组件独立选价**：候选行必须 component 匹配、`context_min_tokens <= prompt_tokens`、
   `period` 等于当前时段或为空串（当前时段为 `""` 时只匹配空串行）。先取
   `context_min_tokens` 最大的档位（**档位优先于时段精确度**）；同档内精确 `period`
   优先于空串通配；没有候选时回退 `base.<component>_nanos`。支持只有部分组件/档位配置了
   扩展价。
3. **金额**：`Σ(组件 token 数 × 组件单价_nanos) / 1_000_000` 得纳元（128 位乘加，超界
   饱和到 int64 上界）。
4. **`cache_write` 独立计价**：缓存写入 token 不再并入输入未命中档，而是按
   `cache_write` 组件计价；未配置匹配行时使用 `base.cache_write_nanos`，其默认 `0`
   即**免费**，**不会**自动回退输入价。
5. **上游自报优先**：`use_upstream_cost` 为 `true`（默认）且上游响应带 `usage.cost > 0`
   时，直接采信该值（四舍五入到纳元；NaN/Inf/非正值按 0）作为 `cost_vendor_nanos`，
   不再查价目。
6. **否则网关自算**，`enable_peak_pricing` 决定时段维度：
   - `enable_peak_pricing = false`（默认）→ 时段固定为 `""`，**只使用基础价与
     `period=""` 的扩展行**，忽略所有 `peak` / `offpeak` 行。这是破坏性变化：旧实现
     关闭峰谷时恒取空闲价三列；若只配置了 `peak` / `offpeak` 行而基础价为 `0`，现在
     会按 `0` 计费。
   - `enable_peak_pricing = true` → 按下面的峰谷规则判定；时段**无法评估**（没配
     `peak_hours`、时区非法、窗口格式错、`days` 全越界）时按**高峰价**计价——fail-closed，
     绝不静默打折。只有显式开启峰谷的模型会走到这条路径。

**调价 ≠ 纠错**：调整正式价格请 `POST /admin/provider-models/{id}/prices` **追加新快照**
（从 `effective_at` 起影响新请求，不回溯历史）。若某份已有快照是录入错误，必须用
`POST /admin/model-prices/{id}/correct` 修正并重算引用它的历史用量。

#### 峰谷时段与计费日历

`peak_hours` 按价目快照配置，以 JSON **字符串**传递：

```json
{
  "timezone": "Asia/Shanghai",
  "windows": [
    {"days": [1, 2, 3, 4, 5], "start": "09:00", "end": "12:00"},
    {"days": [1, 2, 3, 4, 5], "start": "14:00", "end": "18:00"}
  ]
}
```

- `timezone` 为 IANA 名称；配了时区就必须有非空 `windows`。
- 窗口按以下两种方式之一匹配日期：
  - `days` 用 Go `time.Weekday` 编号（`0` = 周日 … `6` = 周六），指窗口**开始**的那一天；
    非 `workdays` 窗口至少需含一个 `0..6` 的合法值。
  - `workdays: true` 表示按计费日历匹配工作日（未登记的日期回落到周一至周五）；此时
    `days` 必须为空/省略。
- `start`/`end` 为 `HH:MM`（`24:00` 合法）。区间半开 `[start, end)`；`end <= start`
  表示跨午夜，此时次日 `[00:00, end)` 也算。跨午夜窗口的匹配日仍是窗口**开始**的那一天
  （即前一日）。
- `{}`、空串与字面量字符串 `"null"` 均表示无时段配置；JSON `null` 在纠错请求中作为缺失必填字段返回 `400`（创建时解码为空串，同样表示无时段）。
- **计费日历**修正星期规则：登记 `is_workday: false` 的日期（节假日）整日判为非高峰，
  登记 `true` 的（调休上班）照常按工作日判定。未登记的日期回落到「周一至周五为工作日」。
  `workdays` 窗口遵循同一日历：登记的节假日不匹配，登记的调休上班日匹配。
- 管理面写入时会拒绝无法评估的 `peak_hours`（时区非法、时钟串格式错、`days` 不可用），
  以及同时给出 `days` 与 `workdays: true` 的窗口，因为这样的配置会让该模型一直按高峰价计费。

#### 路由与校验

| 路由 | 用途 |
|------|------|
| `GET /admin/provider-models/{id}/prices` | 列价目快照，新版本在前：`{"prices": [...]}`。每份快照含 `base`、`rates` 与 `usage_count`。 |
| `POST /admin/provider-models/{id}/prices` | **追加**一份快照（调价，不影响历史）；成功返回 `201` 与价目行。`effective_at`（RFC 3339）必填；`currency` 缺省取模型币种；同模型同 `effective_at` 重复追加返回 `409`。 |
| `DELETE /admin/model-prices/{id}` | 按**价目行** id 删除：`{"ok": true}`。若任何 `llm_usage_logs.price_id = id` 的用量行引用该快照，返回 `409`（`price snapshot has billed usage; correct it instead of deleting`）；未被引用的快照仍可删除，已有纠错审计行不删除。删除上游模型或模型组则改为级联删除其全部快照/费率行（即使有用量引用），并保留用量与审计行。 |
| `POST /admin/model-prices/{id}/correct` | **纠错**已有快照并回溯重算历史自算用量；请求体必须显式给出 `peak_hours`、`base`、`rates`（见下），成功返回 `200` 与 `{"price", "affected_usage_count", "skipped_upstream_count", "resynced_usage_count"}`；价目不存在返回 `404`。 |
| `POST /admin/provider-model-groups/{id}/prices` | 为组内每个变体追加同一份 `base + rates` 快照；成功返回 `201` 与 `{"models": [...]}`。任一变体该 `effective_at` 已有价目返回 `409`。 |
| `DELETE /admin/provider-model-groups/{id}/prices/{price_id}` | 删除组内该 `effective_at` 的全部变体快照及其费率行；任一快照被用量引用返回 `409`。 |
| `POST /admin/provider-model-groups/{id}/prices/{price_id}/correct` | 纠错组内该 `effective_at` 的全部变体快照并回溯重算历史自算用量；请求体同单快照纠错的必填 `peak_hours` + `base` + `rates`；成功返回 `200` 与 `{"models": [...], "affected_usage_count", "skipped_upstream_count", "resynced_usage_count"}`。 |
| `GET /admin/billing-calendar?year=2026[&month=10]` | 该年（或该月）已登记的日期：`{"year": 2026, "days": [...]}`。`year` 缺省取业务时区当年。 |
| `PUT /admin/billing-calendar` | 按日期 upsert：`{"days": [{"date": "2026-10-01", "is_workday": false, "note": "国庆"}]}`。数组不可为空、`date` 不可重复、`is_workday` 每条必填；响应用同一形状。 |
| `DELETE /admin/billing-calendar/{date}` | 删除某天（`YYYY-MM-DD`）的登记：`{"ok": true}`。 |
| `GET /admin/currency-rates?from=USD&to=CNY` | 列该币种对的汇率快照（两个参数均必填）：`{"from_currency": "USD", "to_currency": "CNY", "rates": [...]}`。 |
| `POST /admin/currency-rates` | 追加一条汇率：`{"from_currency", "to_currency", "effective_at", "rate_micros"}` → `201`。同币种返回 `400`；同 `effective_at` 重复返回 `409`。 |
| `DELETE /admin/currency-rates/{id}` | 按 id 删除汇率行：`{"ok": true}`。 |

创建与纠错共用的校验规则（错误文案英文，一律 `400`）：

- `currency`：ISO 4217 三位字母（大小写不敏感，落库大写）；创建时缺省取模型当前币种，
  两处都没有或非法 → `400`；纠错不可修改。
- `effective_at`：RFC 3339 时间戳必填；同一模型同一 `effective_at` 重复返回 `409`；纠错不可修改。
- `peak_hours`：JSON 字符串；空串、字面量字符串 `"null"` 与 `{}` 表示无时段，其余须
  可评估（上述规则）。JSON `null` 在纠错请求中作为缺失必填字段返回 `400`；创建时解码为
  空串（同样表示无时段）。
- `base`：创建与纠错均必填；必须是 JSON 对象且 `input_nanos` / `output_nanos` /
  `cache_read_nanos` / `cache_write_nanos` 四个字段全部存在且非 null（省略、`null`、
  `{}` 或任一字段缺失/null 均返回 `400`）。每个值必须是合法非负十进制整数字符串
  （`^[0-9]+$` 且不超过 int64）；JSON 数字、负数、非法字符串均 `400`。不再有隐式零默认值。
- `rates`：创建时可省略或为空数组（纠错时必须提供）；每行要求 `component` ∈
  `input|output|cache_read|cache_write`，`period` ∈ `""|peak|offpeak`，
  `context_min_tokens` 为整数且 `>= 0`，`amount_nanos` 为非 null 的非负十进制整数字符串
  （缺失或 null 的 `amount_nanos` 返回 `400`）；同一快照内
  `(component, period, context_min_tokens)` 重复 `400`。
- 纠错额外要求：`peak_hours`、`base`、`rates` 三项都必须显式提供（省略或 `null` 返回
  `400`，整份替换，不会静默按零值落库）；`base` 四个字段必须全部提供且非 null（部分
  字段或 `{}` 返回 `400`）；请求中若出现 `provider_model_id`、`currency` 或
  `effective_at` 任一字段（无论取值）返回 `400`。
- 旧六列峰谷价目请求字段不再被读取：未知 JSON 字段会被忽略；沿用旧请求体因缺少 `base`
  会返回 `400`，请改用 `base + rates`。

价目对象字段：`id`、`provider_model_id`、`currency`、`effective_at`、`peak_hours`、
`base`、`rates`（每行含 `id`）、`usage_count`（引用该快照的用量明细条数；列表与纠错
响应给出实际值，创建响应与模型 `current_price` 中为 `0`）、`created_at`。`rates` 按
`(component, period, context_min_tokens)` 排序。`DELETE` 只对 `usage_count == 0` 的快照
成功；被引用的快照只能纠错。

**纠错重算语义**（`POST /admin/model-prices/{id}/correct`）：在单个事务内完成，任一步
失败整体回滚；提交后立即失效该模型的计价缓存。

- 只更新 `peak_hours`、`base` 并整体替换该快照的 `rates`；`provider_model_id`、
  `currency`、`effective_at` 保持不变。
- 扫描 `llm_usage_logs WHERE price_id = id`：`pricing_source='computed'` 的行重算
  成本并更新，`pricing_source='upstream'` 的行金额不变并计入 `skipped_upstream_count`。
- 重算沿用行上记录的 `pricing_period`；若 `peak_hours` 变化且原 `pricing_period` 非空，
  按新调度与**当前** `billing_calendar` 在该行 `created_at` 重新判定峰谷并写回；原
  `pricing_period` 为 `""`（关闭峰谷计价）时保持 `""`。
- 平台金额按行上记录的 `fx_rate_micros` 折算（`0` 保持 `0`；同币种 `1e6` 等价于不折算）。
- 若用量的 outbox 投影尚未执行（`usage_outbox.status` 为 `pending` 或 `dead`），同一
  事务会把新成本与时段改写进 outbox payload，并跳过日聚合与派生日表差额；后续 worker
  按修正后的金额投影一次。对已投影（`done`）或无 outbox 行的历史用量，日聚合按每条
  重算行的新旧差额增量更新已有 `daily_usage_summaries` 行（仅 `count_toward_quota=true`
  且 `total_tokens > 0` 的行；不新增聚合行）；同一平台金额差额也会增量更新已有五张派生
  日报表 `daily_usage_models`、`daily_usage_keys`、`daily_usage_users`、
  `daily_usage_groups`、`daily_usage_agents` 的行（缺失的历史派生行跳过，不补插）。
- 写入 `ai_model_price_corrections` 审计行：规范化前后快照 JSON、`affected_usage_count`、
  `skipped_upstream_count`、`corrected_at`；审计只追加，不随价目/模型删除而删除。
- 纠错事务提交后，handler 先失效该模型缓存，再在独立事务中执行提交后重同步：重新读取
  修正后的快照并再次扫描自算行（兜住纠错事务期间并发落库的行），按记录的
  `pricing_period` 重算（`peak_hours` 变化时重判峰谷），仅更新金额或时段实际变化的行，
  并按同一规则处理未投影 outbox 与已投影日聚合（不写审计行）；`resynced_usage_count`
  给出该轮更新的行数。
  重同步失败只记服务端警告，因纠错已提交仍返回 `200`；提交后的快照/用量条数回读失败同样
  记警告并以请求值兜底构造响应，不返回 `500`。
- 无任何用量引用该快照时仍可纠错，计数为 `0`。

`rate_micros` 的含义是「1 单位 `from_currency` = `rate_micros/1e6` 单位 `to_currency`」
（FX 报价惯例，折算直接相乘），取值 `1` 到 `1000000000`：这是**汇率比率**，仍以微元
计并保持 JSON 数字，不变更为 `rate_nanos`。

每个写操作成功后都会失效数据面进程内的对应缓存，下一个请求就能看到新价目、新日历或新
汇率——无需重启。

**创建示例**（`POST /admin/provider-models/1/prices`）：

```json
{
  "currency": "CNY",
  "effective_at": "2026-12-16T00:00:00Z",
  "peak_hours": "{}",
  "base": {
    "input_nanos": "75000000",
    "output_nanos": "300000000",
    "cache_read_nanos": "15000000",
    "cache_write_nanos": "93750000"
  },
  "rates": [
    {"component": "input", "period": "peak", "context_min_tokens": 0, "amount_nanos": "150000000"},
    {"component": "output", "period": "offpeak", "context_min_tokens": 128000, "amount_nanos": "600000000"}
  ]
}
```

`201` 响应（其中 `id` 与 `created_at` 为示例值）：

```json
{
  "id": 7,
  "provider_model_id": 1,
  "currency": "CNY",
  "effective_at": "2026-12-16T00:00:00Z",
  "peak_hours": "{}",
  "base": {
    "input_nanos": "75000000",
    "output_nanos": "300000000",
    "cache_read_nanos": "15000000",
    "cache_write_nanos": "93750000"
  },
  "rates": [
    {"id": 11, "component": "input", "period": "peak", "context_min_tokens": 0, "amount_nanos": "150000000"},
    {"id": 12, "component": "output", "period": "offpeak", "context_min_tokens": 128000, "amount_nanos": "600000000"}
  ],
  "usage_count": 0,
  "created_at": "2026-12-16T01:02:03Z"
}
```

**纠错示例**（`POST /admin/model-prices/7/correct`，全部三个可变字段必填）：

```json
{
  "peak_hours": "{}",
  "base": {
    "input_nanos": "75000000",
    "output_nanos": "200000000",
    "cache_read_nanos": "15000000",
    "cache_write_nanos": "93750000"
  },
  "rates": []
}
```

`200` 响应：

```json
{
  "price": {
    "id": 7,
    "provider_model_id": 1,
    "currency": "CNY",
    "effective_at": "2026-12-16T00:00:00Z",
    "peak_hours": "{}",
    "base": {
      "input_nanos": "75000000",
      "output_nanos": "200000000",
      "cache_read_nanos": "15000000",
      "cache_write_nanos": "93750000"
    },
    "rates": [],
    "usage_count": 12,
    "created_at": "2026-12-16T01:02:03Z"
  },
  "affected_usage_count": 10,
  "skipped_upstream_count": 2,
  "resynced_usage_count": 0
}
```

```bash
# 上游按美元计价、平台按人民币结算时，配一条汇率（rate_micros 仍为微元比率）
curl -X POST http://127.0.0.1:8080/admin/currency-rates \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"from_currency": "USD", "to_currency": "CNY", "effective_at": "2026-11-01T00:00:00Z", "rate_micros": 7100000}'
```

#### 按金额限额的配额规则

每条规则带可选的 `unit`，但站点级 `settings.quota_unit`（§3.7）决定所有规则必须使用的单位：
提交与当前单位不一致的规则返回 400（错误前缀为被校验的字段名，如
`token_quota_rules: rule unit "cost" does not match quota_unit "token"`），不改写限额。
逐条规则的 `unit` 语义：

| `unit` | 窗口用量与 `limit` 的比较 |
|--------|---------------------------|
| `""` / `"token"`（缺省） | `SUM(total_tokens)` —— 存量规则行为完全不变。 |
| `"cost"` | `SUM(cost_platform_nanos)` 与 `limit × 1_000_000_000` 比较；`limit` 是结算币种的**整单位**金额，上限 `9,223,372,036`（`MaxCostLimit`；超过返回 `400 cost limit must be <= 9223372036`）。 |

其余取值写入时被拒绝。写入时按全局单位规范化：`quota_unit=token` 时 `unit=token`（含空串）
会被规范化掉，故存量规则文本逐字节不变；`quota_unit=cost` 时每条规则必须显式携带
`"unit":"cost"` 并原样保存。逐条规则的视图里怎么体现见 `/api/user/quota`（§4.2）。
`/api/user/quota` 的 `used` 是
十进制字符串；cost 规则下为平台结算币种纳元。配额拒绝触发的 `quota.exceeded` webhook 中，
`used` 同样在 cost 规则下为纳元、token 规则下为 token 数（`limit` 仍为规则配置值）。

#### 配额拒绝带 `unit` 与 `currency`

配额拒绝的文案与状态码不变（仍为 `… token quota exceeded`、`-quota-exceeded-status`
默认 `429`、带 `Retry-After`），但错误体现在会标出计量口径：

```json
{
  "error": {
    "message": "User token quota exceeded",
    "type": "error",
    "code": 429,
    "unit": "cost",
    "currency": "CNY"
  }
}
```

`unit` 恒出现（`token` 或 `cost`；没写 `unit` 的规则报 `token`）。`currency` 只在金额
规则下出现，为平台结算币种。`/v1/messages` 仍是 Anthropic 信封，不带这两个键。

### 3.11 服务模型（下游模型名与路由）

> **软删除**：本节资源的删除接口均为逻辑删除——行保留在库中（`deleted_at` 记删除时间），不是物理删除，可由运维恢复。

**服务模型**是客户端作为 `model` 发送的公开稳定模型名；它是 `model_type='down'` 的 `ai_model`
行（上游行是 `model_type='up'`，§3.1）。两者共用一张 `ai_model` 表，但保留两条资源路径——
`/admin/service-models` 按 `model_type='down'` 过滤。服务模型承载路由配置
（一种策略加它的私有 JSON 配置），以及通过**关联边**（`ai_model_targets`）挂上来的候选上游。
没有单独的路由规则表，也没有 `auto` 伪模型：每个请求都指名一个服务模型，每个服务模型与它的
路由配置 1:1。候选边可以指向 `up` 行或另一条 `down` 行（递归路由，见 §2）。

**配置建议：一个服务模型仍以同一协议族候选为主**（chat / embedding / rerank / decisions / image）。
允许挂 `down` 行：入口按协议族过滤候选（生图入口只保留可达的 image 族叶子候选），递归下钻后由
叶子 `up` 行决定协议族；`/v1/models` 与预览的 `mode` 按递归后的可见叶子协议族推导，混合族回退
chat。管理面不做强制校验。

**服务模型对象**

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | integer | 服务端分配。 |
| `kind` | string | 只读。本资源恒为 `"down"`（上游模型响应返回 `"up"`）。 |
| `protocol_type` | string | `down` 行恒为空串（协议值只出现在 `up` 行）。 |
| `mode` | string | 只读模型类型，由沿候选边递归收集到的叶子 `up` 行协议族派生，取值与口径同 `GET /v1/models` 的 `mode`（优先级 image > embedding > rerank > decisions > chat；不过滤 disabled）。**仅 `GET /admin/service-models` 列表响应返回**，单资源响应省略。 |
| `name` | string | 公开名；回显给客户端。`name_key` 由它派生。 |
| `name_key` | string | 只读归一化匹配键（`name` 小写、去空白、`/` `:` → `-`），全局唯一。数据面先按它精确匹配，未命中再按归一化别名匹配（见下文「全局别名」）。 |
| `display_name` / `description` | string | 可选。 |
| `aliases` | string[] | 全局别名（`down` 行专用，库内为 JSON 字符串数组）；未配置时返回空数组。解析与校验见下文「全局别名」。 |
| `enabled` | bool | 停用的服务模型解析为 `unknown model`。 |
| `routing_strategy` | string | 已注册策略名：`decision`、`llm`、`keyword`、`simple-shuffle`、`least-busy`、`latency-based`、`usage-based` 或 `cost-based`。 |
| `routing_strategy_args` | string | 策略私有配置 JSON 字符串。写入时由策略解析、校验并规范化；未知字段会被拒绝。各策略接受的字段见下文「策略」。 |
| `classification_frequency` | string | 同一会话内策略的判定频率：`every_request`（默认）、`per_message` 或 `per_session`，见下文「路由决策频率」。空值/未知值按 `every_request`。 |
| `context_window` / `max_output_tokens` / `supports_image` / `effort_levels` | int / int / bool / string[] | 能力声明，仅由 `/v1/models` 展示，不参与强制。 |
| `created_at` / `updated_at` | string | RFC 3339 时间戳。 |

**全局别名。** `aliases` 是该下游模型的全局备用可调用名。数据面解析请求 `model` 时先按规范名
`name_key` 精确匹配，未命中再按同一归一化口径（小写、trim、`/` `:` → `-`）匹配某条未软删下游模型的
别名；命中后与直接使用规范名完全等价：路由候选、密钥绑定与密钥级模型限流、配额按规范名
`name` 生效，用量/计费也按规范名 `name` 记账，响应体 `model` 回写规范名；请求日志 `model`
记录客户端发送的原始名字（别名或规范名），故 `GET /admin/request-logs?model=<规范名>` 无法命中别名请求。
停用的模型命中别名仍按 `unknown model` 处理。
规范名与别名共用命名空间：空别名、超过 191 rune、归一化后重复，或与任何未软删下游模型
（含停用模型）的规范名/别名冲突，均返回 `400`（英文错误文案）；`POST` / `PUT` / 导入同口径，
`PUT` 省略 `aliases` 表示不变，`[]` 清空。`GET /v1/models` 除规范名外，为对密钥可见且已启用的模型
把每个别名作为独立条目下发（`id` 为别名，能力字段与 `mode` 同规范名条目）。别名不作为引用键：
导入关联边、密钥级模型限流映射仍按规范名 `name` 引用下游模型。

**关联边对象**

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | integer | 服务端分配。 |
| `service_model_id` | integer | 所属服务模型（`ai_model_targets.router_id`；必须是 `down` 行）。 |
| `provider_model_id` | integer | 目标 `ai_model.id`（`ai_model_targets.upstream_id`）；可以是 `up` 行或另一条 `down` 行（递归路由）；不能等于本条边所属服务模型自身的 id（`400 upstream model cannot be the router itself`）。 |
| `priority` | integer | 排序提示；多个边可同优先级。 |
| `tier` | string | 可选层级标签，去首尾空白且最多 64 个字符（`400 tier must not exceed 64 characters`）；空串表示未标注层级。所属服务模型的 `routing_strategy_args` 配置了 `tiers`（`decision` 策略）时，每条启用边都必须标注已定义的层级 `id`（否则保存返回 `400 invalid config: tier of target <边 id> (provider_model_id <upstream id>, tier <tier label>) is not defined`），且非 0 的 `default_model_id` 必须等于某条边的 `provider_model_id`（否则返回 `400 invalid config: default_model_id must be a target of this route`）。禁用边不参与层级校验。 |
| `enabled` | bool | 边级开关。 |
| `auto_created` | bool | 只读。由自动创建流程产生/维护的边为 `true`；手工创建的边与 `keyword` 路由由规则派生的边为 `false`（按手工边保护）。创建/更新请求体不接受该字段（未知 JSON 字段会被忽略）。 |
| `created_at` / `updated_at` | string | RFC 3339 时间戳。 |

关联边唯一约束为 `(service_model_id, provider_model_id)`（落在 `ai_model_targets(router_id, upstream_id, deleted_at)` 上，
软删除行不参与）：同一上游不能对同一下游名重复。
关联边**没有 weight 字段**；路由权重只存在于所属服务模型的 `routing_strategy_args`
（见下文 `simple-shuffle`）。
创建/更新请求中的旧版 `scope` / `scope_id` 字段会被忽略；响应也不再返回这两个字段。

自动创建的服务模型内部归属键 `auto_key` **不对外暴露**；它在接口响应中与普通服务模型无差别。

**路由**

| 路由 | 说明 |
|------|------|
| `GET /admin/service-models` | 列出服务模型：`{"service_models": [...]}`。 |
| `POST /admin/service-models` | 新建：`{"name", "display_name", "description", "enabled", "routing_strategy", "routing_strategy_args", "classification_frequency", "context_window", "max_output_tokens", "supports_image", "effort_levels", "aliases"}` → `201`。`aliases` 可选（`string[]`，缺省为空数组）；`enabled` 缺省为 `true`，`classification_frequency` 缺省为 `every_request`。`name_key` 重复 → `409 a service model with the same name already exists`；别名非法或冲突 → `400`（见上文「全局别名」）。`keyword` 策略保存时按规则派生候选边（见下文「派生候选边」）。 |
| `GET /admin/service-models/{id}` | 读取单个服务模型。 |
| `PUT /admin/service-models/{id}` | 局部更新；未出现字段不变。`aliases` 省略不变、`[]` 清空，非法或冲突返回 `400`（见上文「全局别名」）。策略配置重新校验，规范化结果写回；派生策略（`keyword`）保存时重算并替换候选边（见下文「派生候选边」）。 |
| `DELETE /admin/service-models/{id}` | 删除：`204`。同一事务内清掉它的关联边、密钥绑定与 `guardrail_bindings.scope=model` 绑定。 |
| `GET /admin/service-models/strategies` | 可用策略及其配置字段：`{"strategies": [...]}`。数据面未装配时返回 `503`。 |
| `POST /admin/service-models/{id}/preview` | 用一个真实密钥跑一次该服务模型的策略判断，不发出转发请求：`{"api_key_id", "request": {...}}` → `{"service_model_id", "strategy", "provider_model_id", "model_id", "model_name", "cause", "detail"}`。`cause` 为 `single_candidate` / `llm_classifier` / `tier_fallback` / `default_model` / `llm_route` / `keyword_match` / `keyword_no_match` / `non-chat request` / `simple_shuffle` / `least_busy` / `latency_based` / `usage_based` / `cost_based` / `first_candidate` 之一（`first_candidate`：策略未给出可用结论时按 `(priority, upstream_id)` 取首个候选；`llm_classifier`：`decision` 判定命中某个层级并在该层级池中选出候选；`tier_fallback`：`decision` 判定命中未知层级或该层级池为空，改用回退层级池；`default_model`：`decision` 判定调用失败或回退层级池也为空，改用配置的默认模型；`detail.tier` 在 `llm_classifier` 与 `tier_fallback` 时给出所选层级 `id`（`default_model` 不带该字段）；`llm_route`：`llm` 策略的 chat 模型选出了候选；`keyword_match`：`keyword` 策略命中规则，`detail.keyword` 为规则原始大小写关键字；`keyword_no_match`：`keyword` 策略无命中，回退候选序首个；`non-chat request`：非 chat 且无 `LatestAsk` 的请求（如嵌入/生图/重排），`decision` / `llm` 策略跳过判定模型、直接返回首个已定价候选，`keyword` 走无命中路径）。`decision` / `llm` 策略会真实调用对应判定模型（`decision` 调决策模型，`llm` 调配置的 chat 模型）。注意：Responses 入口（原生 `instructions` + `input`，无 `messages` 但 `LatestAsk` 非空）不再因无 messages 被跳过，`decision` / `llm` / `keyword` 都按最新人类输入正常判定。 |
| `GET /admin/service-models/{id}/targets` | 列出关联边：`{"targets": [...]}`。 |
| `POST /admin/service-models/{id}/targets` | 新建关联边：`{"provider_model_id", "priority", "tier", "enabled"}` → `201`。`provider_model_id` 可以是 `up` 行或另一条 `down` 行（`ai_model.id`），但不能等于 `{id}` 自身（`400 upstream model cannot be the router itself`）。`tier` 去首尾空白且最多 64 个字符。重复 → `409 this upstream model is already a target`；`provider_model_id` 不存在 → `400 upstream model N not found`。此接口不校验 `tier` 是否在已定义层级内，该检查在保存所属服务模型时执行。旧请求中的 `scope` / `scope_id` 字段被忽略。 |
| `PUT /admin/service-models/{id}/targets/{target_id}` | 局部更新属于服务模型 `{id}` 的边；属于别的服务模型的边返回 `404 target not found`；把 `provider_model_id` 改成自身同样返回 `400 upstream model cannot be the router itself`。`tier` 去首尾空白且最多 64 个字符，空串表示清除标注；已定义层级校验在保存所属服务模型时执行。 |
| `DELETE /admin/service-models/{id}/targets/{target_id}` | 删除关联边：`204`。若 `{id}` 是自动创建的服务模型（`auto_key` 非空）且删边后候选边归零、没有其他路由以其为候选目标，则在同一事务内级联删除该自动服务模型及其附属数据。 |

**策略是可插拔的。** `GET /admin/service-models/strategies` 下发每种策略的配置字段，
客户端据此渲染表单，不需要硬编码任何策略。字段含 `key`、`type`
（`string` | `int` | `bool` | `enum` | `model` | `json` | `keyword_rules`）、`title`、`description`、
`default`、`enum`、`min`、`max`、`required` 与 `model_mode`（仅 `type=model` 的字段有意义，取值
`chat` / `decisions`）。策略级含 `name`、`category`（`simple` 简单路由 / `auto` 自动路由）、`title`、
`description` 与 `fields`；`keyword_rules` 是「关键字 → 候选」规则数组字段（见下文 `keyword`）。
策略级另含 `candidate_source`：`manual`（默认，字段可省略）表示候选边由人工维护，`derived` 表示
候选集由策略配置派生（当前仅 `keyword`，见下文「派生候选边」）。

**校验。** 管理面做结构性校验——名称必填、策略必填且已注册（`400 unknown routing strategy: <名>`）、
`classification_frequency` 为 `every_request` / `per_message` / `per_session` 之一
（`400 classification_frequency must be one of every_request, per_message, per_session`）、
能力取值非负，以及 `aliases` 的合法性与命名空间冲突（见上文「全局别名」）——再加上策略自身的校验器
（必填、未知与越界字段）；两者都在写库前执行，
因此配错的服务模型是 `400`，而不是运行期意外。`routing_strategy_args` 由策略在写入时规范化。
`decision` 配置还会交叉校验该服务模型的关联边：每条启用边都必须标注已定义层级 `id`，且非 0 的
`default_model_id` 必须匹配某条边的上游 ID（见上文「关联边对象」）；导入路径执行同一套校验。

**派生候选边。** 部分策略的候选集由策略配置直接派生，而不是由候选边接口维护。当前仅
`keyword`：保存（`POST /admin/service-models` / `PUT /admin/service-models/{id}`）时按 `rules` 中
`provider_model_id` 的首次出现顺序去重，写入该路由的候选边（`priority` 为 0 起始的首次出现下标、
`enabled=true`、`tier` 为空、`auto_created=false`），并替换原有候选边（不再出现在规则中的旧边被删除）。
规则中的目标必须存在（软删除视为不存在）且不能等于路由自身，否则保存返回 `400`
（`invalid config: rule target upstream model <id> not found` /
`invalid config: rule target cannot be the router itself`）。把策略从 `keyword` 切到其它策略不会删除
已派生的候选边，它们此后作为普通候选边保留。`POST /admin/import` 新建的 `keyword` 路由同样按规则
派生候选边；显式为 `keyword` 路由列出的 `targets` 条目会被跳过（`details` 记 `skipped`，
`message` 为 `candidate targets are derived from keyword rules`）。

**路由决策频率。** `classification_frequency` 决定同一会话内路由策略多久跑一次。数据面用
`X-Conversation-ID` 头识别会话，缺失时退到 `x-deepseek-harness-session-id`；两个头都没有的
请求按 `every_request` 处理。`every_request` 每次请求都跑策略；`per_session` 每个会话只跑一次，
后续请求复用缓存的候选；`per_message` 在同一轮次内复用缓存——轮次由
`X-Conversation-Request-ID` 识别，该头缺失时看请求体最新一条非 system 消息是否新的真人提问
（新一轮会重判并覆盖缓存）。复用的候选必须仍在当前候选集内，且对运行态策略
（`least-busy`、`latency-based`、`usage-based`、`cost-based`、`simple-shuffle`）必须不在冷却中、
并通过与策略路径同一口径的上游 RPM/TPM 限额预过滤，否则重新跑策略并刷新缓存。
决策缓存是进程内的；配置 `-redis-url` 时使用共享 Redis，空闲 TTL 一小时；读写一律 fail-open。
只有数据面读取缓存：命中时日志记 `cause = cache_replay`。预览接口
（`POST /admin/service-models/{id}/preview`）总是跑策略、不读缓存。

已知限制：`per_message` 在无 `X-Conversation-Request-ID` 时，轮次判定只识别 `messages` 形状
（最新一条非 system 消息是否新的真人提问）；Responses 原生请求（`instructions` + `input`，无
`messages`）请携带该请求头，否则轮次判定不生效。

**策略。** 内置八种策略（按 `category` 分为简单路由 `simple` 与自动路由 `auto`；策略目录
`GET /admin/service-models/strategies` 原样下发 `category`）。简单路由：
`simple-shuffle`、`least-busy`、`latency-based`、`usage-based`、`cost-based`；自动路由：
`decision`、`llm`、`keyword`。策略名与 `routing_strategy_args` 字段名是 AIGate 自己的命名；
选择语义沿用常见路由策略，配置自成体系：没有 `ttl` / `ttft_percentile` 参数，
`priority` 只是排序提示，权重也不设置在关联边上——权重只存在于路由实例的
`routing_strategy_args`。所有策略都会拒绝未知字段（`400`），并在写入时规范化配置。

- `decision`：用一个决策协议模型判断请求所属层级，再在该层级的模型池内选出最便宜的候选。配置项：
  `decision_model_id`（必填，`ai_model.id`，可为启用的、`protocol_types` 含决策协议
  ——`openai-decisions` 或 `systemone`——的 `up` 行，或启用的 `down` 服务模型；`down` 行运行时
  按其自身的路由策略递归解析到决策协议族的叶子 `up` 行，沿用既有的环与深度守卫；解析不需要
  用户密钥（不执行用户/密钥准入限流、不读写路由决策缓存），判定调用本身照常记账且
  `count_toward_quota = 0`，`timeout_ms` 覆盖整个解析加协议调用；停用的 `up`/`down` 行报
  `decision model is disabled`，启用的 `up` 行协议族不含决策协议时决策调用报
  `decision model is not a decision-protocol model`；`down` 行解析失败则原样透传内层解析错误
  （例如 `no available upstream model for this model`、内层策略不可用或凭据缺失），不存在的 ID
  返回 NotFound 错误。它是一个站点级 ID，本身不进候选集）、`tiers`（必填，1–32 项
  `{"id","name","description"}`，按从简单到困难排序：`id`、`name` 去首尾空白后非空且不超过
  64 个字符，`id` 与 `name` 均忽略大小写唯一，`description` 去首尾空白后不超过 500 个字符且为空时省略）、
  `fallback_tier`（必填，必须是已定义层级的 `id`）、`default_model_id`（可选，`0` 或省略表示未设置，
  非 0 时必须匹配该服务模型某条关联边的 `provider_model_id`）、`max_chars`（默认 `8000`）、
  `timeout_ms`（默认 `2000`，覆盖整个判定调用（含 `down` 判定模型的递归解析））、
  `cooldown_seconds`（默认 `30`）。已下线的
  `max_candidates` 字段按未知字段拒绝（`400 invalid config: unknown field "max_candidates"`），
  缺少 `tiers` / `fallback_tier` 会校验失败（`invalid config: tiers is required` /
  `fallback_tier is required`）。选择顺序：候选仅一个时返回 `single_candidate`；
  非 chat 请求跳过判定模型、返回首个已定价候选（`non-chat request`）；
  其余情况判定模型收到每个层级一个选项
  （`value` 为层级 `id`，描述为 `name`，有 `description` 时为 `name — description`），
  回答去首尾空白后忽略大小写地先按 `id`、再按 `name` 匹配层级。匹配层级池非空时在其中选最便宜候选，
  `cause = llm_classifier`、`detail.tier = <层级 id>`；回答未知或该层级池为空时改用
  `fallback_tier` 的池，`cause = tier_fallback`、`detail.tier = <回退层级 id>`，回退路径不调用额外模型。
  判定调用失败（含空回答）或回退层级池也为空时，若配置了 `default_model_id` 且它仍在当前候选中，
  以 `cause = default_model` 选中它；否则策略报错并按 `(priority, upstream_id)` 取首个候选
  （`cause = first_candidate`）。
  Responses 入口（原生 `instructions` + `input`，无 `messages` 但 `LatestAsk` 非空）不再按非
  chat 跳过：按 chat 处理、调用决策模型，题面用 `SystemPrompt + "\n\n" + LatestAsk`；嵌入/生图/
  重排入口仍为 `non-chat request`。
- `llm`：用一个配置的上游 chat 模型，在当前候选里直接选一个目标候选；题面以 chat 消息发送、
  要求返回 JSON `{"choice":"<候选键>"}`，判定调用真实记账但不占用户配额。配置项：
  `llm_model_id`（必填，`ai_model.id`，可为启用的、`protocol_types` 含 chat 协议（`openai-completions` / `anthropic-messages` / `openai-responses`）的 `up` 行，
  或启用的 `down` 服务模型；`down` 行运行时按其自身路由策略递归解析到 chat 协议族的叶子
  `up` 行，沿用既有的环与深度守卫；解析不需要用户密钥（不执行用户/密钥准入限流、不读写路由
  决策缓存），判定调用本身照常记账且 `count_toward_quota = 0`，`timeout_ms` 覆盖整个解析加协议
  调用；停用的 `up`/`down` 行报 `routing chat model is disabled`，启用的 `up` 行协议族不含 chat
  协议时判定调用报 `routing model is not a chat-protocol model`；`down` 行解析失败则原样透传内层
  解析错误（例如 `no available upstream model for this model`、内层策略不可用或凭据缺失），不存在的
  ID 返回 NotFound 错误）、`max_candidates`（候选超过此数按价格升序
  截断，默认 8）、`max_chars`（发给判定模型的对话文本上限，按 rune 截断，默认 8000）、`timeout_ms`
  （整个判定调用（含 `down` 判定模型的递归解析）的硬超时，默认 3000）、`cooldown_seconds`（判定失败后的熔断冷却时长，默认 30）。
  行为：候选仅一个返回 `single_candidate`；无可判定文本（`LatestAsk` 为空，即嵌入/生图/重排入口）
  返回首个已定价候选、`cause = non-chat request`；判定成功返回 `llm_route`；判定失败、超时或
  非法回答时回退按 `(priority, upstream_id)` 的首个候选、`cause = first_candidate`。`llm` 预览会
  真实调用配置的 chat 模型；Responses 入口可用（按最新人类输入判定）。
- `keyword`：按「关键字 → 候选」规则匹配最新人类输入（`LatestAsk`），纯本地计算、不调用模型。
  配置项：`rules` 必填、至少一条规则；每条形如
  `{"keywords":["python","代码"],"provider_model_id":12}`，`keywords` 至少一个非空字符串，
  `provider_model_id` 为候选目标 `ai_model.id`（可指 `up` 或 `down` 行），该策略的候选边由规则派生
  （见上文「派生候选边」）；关键字去首尾空白、
  丢弃空串、大小写不敏感去重（保留首见大小写）。匹配大小写不敏感：关键字含空白或含任何
  非 ASCII 字符时按子串匹配（覆盖中文、日文、韩文、俄文等），否则（纯 ASCII 且无空白）按
  Unicode 词边界匹配（避免 `api` 命中 `capital`、`error` 命中 `terrorism`；词字符按 Unicode
  字母/数字/下划线判定；首/尾为词字符的一侧才要求边界，`c++`、`.net` 等标点起止关键字也能
  匹配）。多条规则命中不同候选时，按候选顺序取首个有规则命中的候选；候选顺序为
  `(priority, upstream_id)`。管理面保存的 keyword 路由中，`priority` 为目标在规则里首次出现的
  0 起始下标（因此规则中越早出现的目标越优先）；遗留/手工边保留其手工 `priority`，同 priority
  时按 `upstream_id` 排序；命中的候选不在当前候选集时忽略该规则。候选仅一个返回 `single_candidate`；
  命中返回 `keyword_match`，`Detail = {"keyword": <规则里配置的原始大小写关键字>}`；无命中
  （或 `LatestAsk` 为空）返回候选序首个、`cause = keyword_no_match`（正常结果，不报错、不打
  warning）。
- `simple-shuffle`：按配置在本路由实例上的权重对候选加权随机。配置项：`weights`（JSON 对象，
  键为规范的十进制正整数 `provider_model_id` 字符串——如 `"12"`，不接受 `"0"`、`"+1"`、
  `"01"` 或带空白——值为 1..10000 的整数）与 `default_weight`（1..10000 的整数，默认 `1`，
  `weights` 未列出的候选使用它）。空输入会被接受并规范化为
  `{"weights":{},"default_weight":1}`。权重键引用候选的 `ai_model` ID（上游行，或递归路由时
  的 `down` 行）。自动创建的路由实例默认使用本策略。`cause`：`simple_shuffle`。
- `least-busy`：取在途请求数最少的候选，并列随机。配置只能是 `{}`。`cause`：`least_busy`。
- `latency-based`：在平均延迟处于最低均值 `buffer_percent`% 范围内的候选里随机选择；
  流式取 TTFT、非流式取总延迟，对应序列为空回退另一序列，仍无样本按 `0` ms（新候选预热语义）。
  配置项：`max_samples`（1..50 的整数，默认 `10`，每次取最近 N 个样本平均）与
  `buffer_percent`（0..100 的整数，默认 `0`）。`cause`：`latency_based`。
- `usage-based`：取当前 1 分钟窗口 TPM 用量最低的候选（与上游限流使用同一计数器），
  并列随机。配置只能是 `{}`。`cause`：`usage_based`。
- `cost-based`：取当前生效价目最低的候选；无价目的候选排在有价目候选之后，同价保持候选顺序。
  配置只能是 `{}`。`cause`：`cost_based`。

除 `decision`、`llm`、`keyword` 外，这些策略会先过滤掉已达到上游 `rpm_limit` / `tpm_limit` 的候选（与产生
`429` 的是同一份 1 分钟计数器）；`cost-based` 仅在候选多于一个时做此过滤。TPM 判定与强制使用
同一预留量：输入估算 + 输出预留（取请求中
首个为正的 `max_tokens` / `max_completion_tokens` / `max_output_tokens`，否则 1024），并以密钥
整体、密钥 × 下游模型限流行与全部候选上游的最小正 TPM 上限封顶（至少 1）。`decision`、`llm`、
`keyword` 与 `cost-based` 在候选集恰好只有一个候选时、在任何上游限额过滤之前直接短路为 `single_candidate`
（因此唯一的候选即使已超限也会被返回；`cost-based` 在初始候选多于一个时，即使过滤后只剩一个
有效候选也仍返回 `cost_based`）。`simple-shuffle`、`least-busy`、`latency-based`、`usage-based`
这四个过滤策略先做上游限额过滤，仅在过滤后恰好只剩一个有效候选时返回 `single_candidate`；
唯一候选若已超上游限额会被过滤掉并回退到 `first_candidate`。策略无法给出可用结论时（包括所有
候选都超上游限额、决策模型失败等），网关按 `(priority, upstream_id)` 排序回退到首个候选，
`cause` 为 `first_candidate`。

**运行态指标与冷却。** 运行态感知策略还会读取每个上游的在途尝试数、最近的 TTFT/总延迟样本与健康
冷却，并与上面同一份当前窗口上游 RPM/TPM 用量合并。上游 RPM/TPM 桶在每次尝试上都计数，即使其
上限为 `0`（`0` 只关闭拒绝，不关闭计数），因此 `usage-based` 与限额预过滤能看到真实用量。每次
尝试以 10 分钟租约增加在途数；每个模型最多保留最近 50 条 TTFT 与总延迟样本（保留 1 小时，每次
写入刷新）；延迟样本只在成功尝试上记录。可用性失败——连接/传输错误、可重试 5xx 响应、流式已
开始后中断——计入失败；非可重试 4xx、429 与客户端取消记中性。60 秒窗口内累计 3 次失败会为该
上游打开 30 秒冷却；一次成功会清除失败计数与冷却。策略运行前会统一剔除处于冷却的候选；若全部
候选都在冷却，则保留全部候选（fail-open）。配置 `-redis-url` 后，在途、延迟与健康状态经 Redis
在副本间共享（key 前缀 `aigate:route:`），与限流共用同一 client；指标读写有超时上限（快照
200 ms、结束 500 ms），任何 Redis 命令错误均 fail-open（返回空/零值指标，绝不让请求失败）并触发
5 秒命令冷却。`-redis-url` 为空时，在途、延迟、健康与限流计数均只在单实例内生效。

**自动创建的服务模型。** 为了让每个已配置的上游模型都能立即以公开名调用，网关为每个
`(provider, model_id)` 模型组维护一个自动创建的路由实例。归属记录在内部 `auto_key`
（`sha256(provider + "\x00" + model_id)` 的十六进制）中，不对外暴露；手工创建的服务模型没有
`auto_key`，也不会被该流程认领。

- **触发入口。** 创建上游模型（`POST /admin/provider-models`）、创建模型组、新增模型组变体、
  导入上游模型（在显式 `service_models` / `targets` 导入分节之后），以及启动时的一次性回填。
- **默认名。** `<provider>/<model_id>`，按普通服务模型规则归一化出 `name_key`。若名字或归一化后的
  `name_key` 超过 191 个 rune，则截断并追加 `-` 加 `auto_key` 前 12 位十六进制作为后缀。
- **默认值。** `display_name` = `<provider>/<model_name>`（上游 `model_name` 为空则用 `model_id`，超过 191 rune 则截断）、`enabled=true`、
  `routing_strategy=simple-shuffle`、`routing_strategy_args="{}"`；能力字段
  （`context_window`、`max_output_tokens`、`supports_image`、`effort_levels`）复制自上游模型。
  组内变体挂为 `priority=0` / `enabled=true` /
  `auto_created=true` 的关联边。
- **手工实例优先。** 若算出的 `name_key` 已被手工服务模型（或另一实例）占用，ensure 步骤
  **不会**接管、改名、修改或往它下面挂边：直接跳过并记录 warning。上游模型/模型组/变体的写
  接口仍然成功；导入时记一条 `skipped` 明细，`message` 为
  `auto service model skipped: name key already taken`。
- **非破坏性维护。** 自动实例存在后，ensure 只补挂缺失的 `auto_created` 关联边，绝不覆盖管理员
  改过的名称、策略、策略参数、能力或 `enabled`，也不会在手工边已占用同一
  `(service_model_id, provider_model_id)` 组合时重复建边。
- **生命周期。** 通过单行 `PUT /admin/provider-models/{id}` 重命名上游 `provider` / `model_id`
  （模型组更新禁止改这两个字段）时，自动归属按如下规则更新：旧身份仍有其他行时，**不**移动旧
  实例的 `auto_key`，先删除被重命名行的 `auto_created` 关联边，再 ensure 目的地模型组（新身份
  的全部行），使该行挂到目的地自动实例（不存在则创建，名称冲突按既有跳过规则处理）；旧组保留
  其自动实例与剩余行。被重命名行是旧身份最后一行且旧自动实例存在时，把旧实例的 `auto_key` 迁
  到新身份（保留实例、名称与已有边），再 ensure 目的地组以给既有目的地行补挂自动边。若新
  `auto_key` 已被其他自动实例占用，则不覆盖：删除该行的 `auto_created` 关联边，由目的地实例
  接管该行，旧实例保留（成为孤儿）并记录 warning。若旧身份没有自动实例，则只 ensure 目的地组。
  重命名不会修改手工边、实例名、策略、策略参数与能力声明；除上述情形删除被重命名行的
  `auto_created` 边外，不把自动边从一个服务模型搬到另一个服务模型。删除上游模型、变体行或模型
  组时，先清理其 `auto_created=true` 关联边；仍有手工边时返回 `409` 且该上游的自动服务模型保留；
  否则（无手工边）在同一事务内，若某自动服务模型（`auto_key` 非空）的候选边归零且没有其他路由以其为
  候选目标，则级联删除该自动服务模型及其附属数据（密钥绑定、密钥级模型限流、`scope=model` 护栏绑定）。
  手工创建的服务模型（`auto_key` 为空）不在此列。
  删掉自动服务模型会移除其归属；之后新增上游/变体/模型组（或重新导入）可能按默认值重建它，但
  一次性回填标记置位后不会复活它。
- **一次性启动回填。** 启动时检查内部标记 `settings.auto_service_model_backfill_v1`
  （`/admin/settings` 不暴露）。为 false 时，对所有既有 `(provider, model_id)` 模型组执行
  ensure，名称冲突跳过并记录 warning，然后置为 true。失败只记录 warning 并保持 false，
  下次启动重试。

**计费与可观测性。** 路由判定模型调用（`decision` 与 `llm`）以 `count_toward_quota = 0`
记入用量明细：成本可见，但不消耗用户配额。用量行同时记录 `provider_model_id`（实际服务的上游）与 `service_model_id`
（请求命中的下游名）。实际选中的上游 `model_id` 经 `X-AIGate-Routed-Model` 响应头告知
（fallback 生效时 `X-AIGate-Fallback-Model` 给出最终目标，`X-AIGate-Routed-Model` 更新为它）；
响应体回显客户端所问的下游 `name`。没有路由标识响应头，也没有 `router_id` 用量列。

### 3.12 请求日志

请求日志记录固定推理入口（POST `/v1/chat/completions`、`/v1/messages`、`/v1/responses`、
`/v1/decisions`、`/decisions`、`/v1/systemone`、`/systemone`；`/v1/embeddings`、
`/v1/images/generations` 与 `/v1/rerank` 不采集）在客户端侧发来与看到的请求/响应对；
keyword 护栏命中的片段在入库前替换为掩码。
该能力**默认关闭**（`-request-log=none`）：只有启用插件时才会注册下面两个路由，否则返回 `404`。仅管理员
可读（挂在既有 `/admin/` 鉴权子树下）。每个被采集的请求都会带一个
`X-AIGate-Request-Id` 响应头，取值与日志行的 `id` 一致。插件契约、各实现的配置、
保留期与「如何新增实现」见 [docs/request-log.zh-CN.md](request-log.zh-CN.md)。

#### GET /admin/request-logs

请求日志分页列表，按时间倒序。**列表行只含元数据**——不含请求/响应正文，也不含头列；
完整字段需调 `GET /admin/request-logs/{id}`。14 个筛选参数全部可选、可组合；`0` / 空串
表示「不过滤」。

| 参数 | 类型 | 说明 |
|------|------|------|
| `start` / `end` | string | 时间范围。`YYYY-MM-DD`（业务时区整天，`end` 含当日）或 RFC3339（`2026-11-25T10:30:00+08:00` / `...Z`）。两侧统一归一为半开 UTC 区间 `[start, end)`：日期形式的 `end` 靠 +1 天变成排他上界，RFC3339 形式的 `end` 本身即排他。取值含 `T` 时按 RFC3339 解析。`start > end` → `400 invalid time range`。 |
| `api_key_id` | integer | 按密钥过滤。管理面取出该密钥当前的 `proxy_token_hash` 后据此过滤；密钥不存在 → `404 api key not found`。与 `api_key_hash` 同时给出时以 `api_key_id` 为准。 |
| `api_key_hash` | string | 直接按凭据 sha256 hex 过滤。**密钥 rotate 之后，旧日志只能用本参数查到**，不能用 `api_key_id`。 |
| `model` | string | 精确匹配从请求体解析出的模型名。 |
| `provider_model_id` | integer | 按请求实际使用或最后尝试的上游部署行过滤（`ai_model.id`）；转发前被拒绝的请求没有上游尝试，记录为 `0`。与 `model`（从请求体解析出的模型名）不同，它匹配路由选中的具体上游行。 |
| `path` | string | 精确匹配入口路径，如 `/v1/messages`。 |
| `status_code` | integer | 精确匹配 HTTP 状态码。 |
| `stream` | bool | `true` / `false`，只取流式或非流式行。 |
| `min_latency_ms` / `max_latency_ms` | integer | 延迟区间（毫秒，含端点）。`min > max` → `400 invalid latency range`。 |
| `q` | string | 全文，尽力而为：sqlite 用 `LIKE`、ES 用 `multi_match`、CLS 用 CQL 字面检索，不承诺打分一致。 |
| `page` / `page_size` | integer | 默认 `1` / `50`，`page_size` 上限 `500`。`(page-1)*page_size + page_size` 不得超过共享的 `10000` 结果窗口，否则 `400 page out of range`。 |

```json
{
  "logs": [
    {
      "id": "0123456789abcdef0123456789abcdef",
      "created_at": "2026-11-25T08:12:34.512Z",
      "method": "POST",
      "path": "/v1/chat/completions",
      "model": "glm-5.1",
      "provider_model_id": 1,
      "api_key_hash": "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
      "username": "alice",
      "key_name": "prod-key",
      "prompt_tokens": 128,
      "completion_tokens": 64,
      "prompt_cache_read_tokens": 0,
      "cost_platform_nanos": "123000000",
      "provider": "hai",
      "ttft_ms": 180,
      "status_code": 200,
      "latency_ms": 512,
      "stream": false,
      "error": "",
      "truncated": false
    }
  ],
  "total": 42,
  "page": 1,
  "page_size": 50
}
```

无匹配时 `logs` 为 `[]`（不会是 `null`）。`model` 是从请求体解析出的模型名，
`provider_model_id` 是请求实际使用或最后尝试的上游 `ai_model.id`；未发起任何上游尝试时为 `0`，
包括在转发前被拒绝的请求。所有内置实现返回同一套字段、同一套筛选与分页
语义。`created_at` 为 UTC；`error` 仅在 `status_code >= 400` 时填状态归类；
`truncated` 表示正文被采集上限截断：请求体上限跟随 `-max-request-body-mb`
（默认 200 MiB），响应体上限 1 MiB。`username` / `key_name` 由管理面按
`api_key_hash` 关联当前密钥与用户补齐；`prompt_tokens` / `completion_tokens` /
`prompt_cache_read_tokens` / `cost_platform_nanos` / `provider` 由管理面按完成时间与耗时
关联对应的用量日志补齐，无法匹配时为空串或 0；`ttft_ms` 是流式请求的首字耗时（毫秒），
非流式或历史行为 0。

错误码：`400`（参数非法、时间/延迟区间非法或页码超出结果窗口）、`401`（凭据缺失或无效）、
`403`（非管理员）、`404`（`api_key_id` 指向的密钥不存在时返回 `api key not found`）、
`500`（存储错误）。

#### GET /admin/request-logs/{id}

返回单条请求的完整记录：列表行字段之外，补出 `request_body`、`response_body`、
`request_headers`、`response_headers`。`request_body` 是客户端发来的请求体文本；
`response_body` 是响应体文本（流式响应为原始 SSE 字节）；keyword 护栏命中片段入库前
替换为掩码，未命中内容按原样存储。头字段是白名单头的
JSON 对象。凭据类头一律不入库。

路径参数 `id` —— 取自 `X-AIGate-Request-Id` 的 32 位十六进制请求 ID。

```json
{
  "id": "0123456789abcdef0123456789abcdef",
  "created_at": "2026-11-25T08:12:34.512Z",
  "method": "POST",
  "path": "/v1/chat/completions",
      "model": "glm-5.1",
      "provider_model_id": 1,
      "api_key_hash": "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
      "username": "",
      "key_name": "",
      "prompt_tokens": 0,
      "completion_tokens": 0,
      "prompt_cache_read_tokens": 0,
      "cost_platform_nanos": "",
      "provider": "",
      "ttft_ms": 0,
      "status_code": 200,
      "latency_ms": 512,
      "stream": false,
      "error": "",
      "truncated": false,
      "request_body": "{\"model\":\"glm-5.1\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}]}",
  "response_body": "{\"id\":\"chatcmpl-1\",\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":\"hello\"}}]}",
  "request_headers": "{\"Content-Type\":[\"application/json\"],\"User-Agent\":[\"openai-python/1.0\"]}",
  "response_headers": "{\"Content-Type\":[\"application/json\"],\"X-AIGate-Request-Id\":[\"0123456789abcdef0123456789abcdef\"]}"
}
```

错误码：`400`（id 为空）、`401`（凭据缺失或无效）、`403`（非管理员）、
`404`（`request log not found`）、`500`（存储错误）。

### 3.13 MCP 服务器

> **软删除**：本节资源的删除接口均为逻辑删除——行保留在库中（`deleted_at` 记删除时间），不是物理删除，可由运维恢复。

管理面登记上游 MCP 服务器、探测连通性并读取工具目录。全部挂在既有 `/admin/` 子树下，
始终注册。管理面仍用 `role=admin` 的 `gk-…` token，与下游 MCP 面的 `sk-ag-…` 密钥鉴权互不相干。

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/admin/mcp/servers` | 列表（含停用）；可选 `enabled=true|false`、`keyword`（名称/别名/前缀/描述子串，大小写不敏感） |
| POST | `/admin/mcp/servers` | 创建，201 |
| POST | `/admin/mcp/servers/test` | 对未保存表单做连通性测试 |
| GET | `/admin/mcp/servers/{id}` | 详情 |
| PUT | `/admin/mcp/servers/{id}` | 局部更新 |
| DELETE | `/admin/mcp/servers/{id}` | 删除，同事务清理引用它的密钥授权行 |
| POST | `/admin/mcp/servers/{id}/test` | 对已保存服务器做连通性测试 |
| GET | `/admin/mcp/servers/{id}/tools` | 完整工具目录（含被过滤掉的，逐项标 `allowed`） |
| GET | `/admin/mcp/servers/{id}/summary` | 只读汇总：最近一次探测健康、区间调用汇总与当前密钥授权；可选 `start` / `end`（`YYYY-MM-DD` 业务时区日期或 RFC 3339） |

服务器对象：

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | integer | 服务端分配。 |
| `name` | string | 唯一名称，也是 `/mcp/{name}` 的路径名。 |
| `alias` | string | 可选别名；非空时用作工具名前缀。 |
| `prefix` | string | 工具名前缀，写入时由 `alias`（空则 `name`）算出并唯一；不接受入参。 |
| `description` | string | 描述。 |
| `transport` | string | `http`（Streamable HTTP）或 `sse`；默认 `http`。 |
| `url` | string | 上游 MCP 服务器地址。 |
| `auth_mode` | string | `none`（默认）、`credential` 或 `bearer`。`credential` 按凭据项的 `key` 注入请求头；`bearer` 取凭据首条 header 密钥值发 `Authorization: Bearer <值>`（已带 `Bearer ` 前缀时不重复）。 |
| `credential_id` | integer | `auth_mode=credential` 或 `bearer` 时必填且 `> 0`，其它模式必须为 `0`。响应只回 ID，绝不回显凭据明文。 |
| `custom_headers` | object | 自定义头的 JSON 对象；value 必须是字符串，且禁止设置 `Authorization` / `x-api-key`；空对象为 `{}`。 |
| `tool_allowlist` / `tool_denylist` | array | 服务器级工具白/黑名单，黑名单优先；空数组 = 不启用该名单。 |
| `timeout_seconds` | integer | 单次 RPC 的 context 超时（秒，默认 60）；不设 client 级超时，SSE 长连接不会被截断。 |
| `enabled` | bool | 默认 `true`；停用后不出现在注册表与工具目录里。 |
| `created_at` / `updated_at` | string | RFC 3339 时间戳。 |

`name` 与 `alias` 必须匹配 `^[A-Za-z0-9][A-Za-z0-9_.]{0,63}$`（不允许 `-`，它是工具名分隔符），
且不能是路由保留字 `enabled` / `sse` / `toolsets`；违规报
`400 prefix must match ^[A-Za-z0-9][A-Za-z0-9_.]{0,63}$ (hyphen is the tool-name separator)` 或
`400 prefix "<name>" is a reserved route word`。`custom_headers` 的 value 非字符串报
`400 custom headers value for "<key>" must be a string`；凭据头冲突报
`400 custom headers must not set credential header "<key>"`。名称或前缀重复报
`409 mcp server name or prefix already exists`。路径 `id` 非法报 `400 invalid mcp server id`。
非法 `transport` 或 `auth_mode` 报 `400 transport must be "http" or "sse"` 或
`400 auth mode must be "none", "credential" or "bearer"`。

创建、局部更新与「未保存表单探测」共用一份入参对象（字段同上，除 `id` / `prefix` /
`created_at` / `updated_at` 外全部可选）：创建时未传字段按列默认值补齐，更新时只改出现的字段，
改 `name` / `alias` 会重算 `prefix`。写操作后立即重载进程内注册表并失效工具目录缓存。
进程内注册表还会每 30 秒从数据库刷新一次；内容未变化时不重建快照，变化时失效工具目录缓存。

`GET /admin/mcp/servers` 响应 `200 OK`：

```json
{"mcp_servers": [ /* 服务器对象 */ ]}
```

无记录、过滤无结果时 `mcp_servers` 为 `[]`（不是 `null`）。`enabled` 非 `true`/`false` 报
`400 enabled must be true or false`。

`POST /admin/mcp/servers/test` 与 `POST /admin/mcp/servers/{id}/test` 连接上游、完成
`initialize` 并拉取 `tools/list`，沿用 §3.1「连通性测试」的口径：成功/失败**一律 200**，
体现在 `ok` 字段，只有「服务器不存在」(404)、「id 非法」(400)、已保存配置无法解析 (500)、
凭据解析失败 (500) 走统一错误体：

| 字段 | 类型 | 说明 |
|------|------|------|
| `ok` | bool | 是否成功。 |
| `latency_ms` | integer | 往返耗时（毫秒）。 |
| `server_name` / `server_version` | string | 上游 `initialize` 返回的服务器信息。 |
| `tool_count` | integer | 完整上游工具目录数量。 |
| `tools_preview` | array | `[{name, description}]`，最多 10 项；失败时为 `[]`。 |
| `error_kind` | string | 失败归类（如 `timeout` / `unauthorized` / `unreachable`）；成功为 `""`。 |
| `message` | string | 失败提示；不回显原始上游错误链（可能含 URL 与凭据明文）。 |

上游返回 HTTP 401/403 时 `error_kind` 为 `unauthorized`，`message` 为 `upstream rejected credential`。

`GET /admin/mcp/servers/{id}/tools` 响应 `200 OK`，含被服务器级白/黑名单过滤掉的工具；
配置/凭据解析失败或上游目录获取失败返回统一 `500 internal server error`：

```json
{"tools": [{"name": "echo", "description": "Echo the input", "allowed": true}]}
```

**最近探测健康缓存**：只有已保存服务器的连通性探测（`POST /admin/mcp/servers/{id}/test`）会在写出响应前
记录最近一次探测结果（`mcp_servers` 的 `last_probe_at` / `last_probe_ok` / `last_probe_latency_ms` /
`last_probe_tool_count` / `last_probe_error_kind`）。写入是尽力而为：写库失败只记日志，不改变探测接口的
响应与状态码；不修改 `updated_at`，不写管理审计；探测期间连接字段被改或行被删除时丢弃本次写缓存。
未保存表单探测（`POST /admin/mcp/servers/test`）、拉取工具目录与数据面工具调用都不写缓存。
`PUT /admin/mcp/servers/{id}` 在连接相关字段（`transport` / `url` / `auth_mode` / `credential_id` /
`custom_headers` / `timeout_seconds`）**实际发生变化**时，在同一更新里把缓存清回「未探测」；仅
`name` / `alias` / `description` / `enabled` / `tool_allowlist` / `tool_denylist` 变化时保留缓存。

`GET /admin/mcp/servers/{id}/summary` 只读：不触发上游探测、不修改缓存。`start` 与 `end` 都可选
（`YYYY-MM-DD` 按业务时区解释，或 RFC 3339）；同时缺省表示不设时间边界（仍受调用记录保留期影响），
日期形式的 `end` 含当日，区间为半开 `[start, end)`。处理顺序：解析路径 `id`（非法 400 `invalid mcp server id`）
→ 解析日期（格式非法 400 `invalid start` / `invalid end`，倒序 400 `invalid time range`）→ 读取服务器
（不存在或已删除 404 `mcp server not found`）→ 查询汇总；数据库错误统一 500 通用错误体。

响应 `200 OK`：

```json
{
  "health": {
    "probed_at": "2026-12-26T10:20:00Z",
    "ok": true,
    "latency_ms": 120,
    "tool_count": 48,
    "error_kind": ""
  },
  "calls": {
    "total_calls": 1203,
    "error_calls": 4,
    "avg_latency_ms": 210,
    "by_tool": [
      { "tool_name": "create_issue", "calls": 1000, "errors": 3, "avg_latency_ms": 190 }
    ],
    "by_error_kind": [
      { "error_kind": "upstream_timeout", "calls": 2 },
      { "error_kind": "", "calls": 1 }
    ],
    "recent_failures": [
      {
        "created_at": "2026-12-26T10:19:00Z",
        "tool_name": "create_issue",
        "namespaced_tool_name": "GitHub-create_issue",
        "error_kind": "upstream_timeout",
        "api_key_id": 5,
        "api_key_name": "ci",
        "user_id": 3,
        "user_name": "alice",
        "user_type": "user",
        "latency_ms": 1200,
        "request_id": "0123456789abcdef0123456789abcdef"
      }
    ]
  },
  "authorizations": [
    {
      "api_key_id": 5,
      "api_key_name": "ci",
      "api_key_prefix": "sk-a1",
      "api_key_enabled": true,
      "user_id": 3,
      "user_name": "alice",
      "user_type": "user",
      "allowed_tools": []
    }
  ]
}
```

| 字段 | 类型 | 说明 |
|------|------|------|
| `health` | object \| null | 从未探测（`last_probe_at IS NULL`）时为 `null`；否则 `{probed_at, ok, latency_ms, tool_count, error_kind}`。`ok=false` 时 `error_kind` 为封闭集合 `timeout` / `unauthorized` / `unreachable` / `invalid_config` 之一且 `tool_count` 为 `0`；成功时 `error_kind` 为 `""`。 |
| `calls.total_calls` | integer | 区间内该服务器的调用总数。 |
| `calls.error_calls` | integer | 区间内失败调用数；失败行口径为 `is_error = true OR error_kind <> ''`。 |
| `calls.avg_latency_ms` | integer | 区间内全部调用的平均耗时，四舍五入到整数毫秒；无调用为 `0`。 |
| `calls.by_tool` | array | 按 `tool_name` 分组（早期失败可能为空串）；每项 `{tool_name, calls, errors, avg_latency_ms}`，排序 `calls DESC, tool_name ASC`。 |
| `calls.by_error_kind` | array | 只统计失败行，按 `error_kind` 分组（空串 = 上游工具返回错误）；每项 `{error_kind, calls}`，排序 `calls DESC, error_kind ASC`。 |
| `calls.recent_failures` | array | 区间内失败行按 `created_at DESC, id DESC` 取前 50 条：`{created_at, tool_name, namespaced_tool_name, error_kind, api_key_id, api_key_name, user_id, user_name, user_type, latency_ms, request_id}`。 |
| `authorizations` | array | 该服务器当前有效（未软删除）的密钥授权，不受 `start` / `end` 过滤，按 `api_key_id` 升序：`{api_key_id, api_key_name, api_key_prefix, api_key_enabled, user_id, user_name, user_type, allowed_tools}`。被禁用的密钥仍出现并标 `api_key_enabled=false`；`allowed_tools: []` 表示该服务器全部工具（仍受服务器级白/黑名单约束）。 |

所有数组在空结果时返回 `[]`（不是 `null`）。失败率不由服务端返回，由调用方用 `error_calls / total_calls` 计算。
`recent_failures` 不返回参数/结果原文或错误正文；`api_key_name` / `user_name` 的名称关联**不施加**
`deleted_at` 过滤——已软删除的密钥/用户仍显示最后的名称，只有物理行确实缺失时才为空串。

`DELETE /admin/mcp/servers/{id}` 与其余 `DELETE` 一样返回 `200 OK` 的 `{"ok": true}`。

删除仍被 MCP 服务器引用的凭据时，`DELETE /admin/credentials/{id}` 返回
`409 credential is referenced by %d mcp server(s); detach them before deleting`
（模型引用则是 `... %d model(s) ...`、Agent 引用则是 `... %d agent(s) ...`；
三者依次检查，顺序为 MCP、模型、Agent）。

### 3.14 护栏 Guardrails

> **软删除**：本节资源的删除接口均为逻辑删除——行保留在库中（`deleted_at` 记删除时间），不是物理删除，可由运维恢复。

护栏在 `pre_call`、`post_call` 与 `logging_only` 三个阶段扫描请求与响应文本。配置落在三张
MySQL 表（`guardrails`、`guardrail_bindings`、`guardrail_runs`）；部署与运维说明见
[docs/guardrail.zh-CN.md](guardrail.zh-CN.md)。以下路由统一经 `auth.RequireAdmin`，写操作
「先落库、再由当前实例同步 Reload 引擎快照」，其余实例在 30 秒快照 TTL 内收敛。

四个已注册类型：`keyword`（本地关键词/正则）、`llm_judge`（LLM 裁判）、
`decision_model`（决策模型）、`http`（通用远程 HTTP 护栏）。

`keyword` 的规则动作接受 `block` / `mask` / `log` / `tokenize`。`tokenize` 把命中片段替换为可逆令牌
（`[[AIGATE_PII:<TYPE>:<16 hex>]]`）后再转发上游，并在响应里还原；映射存在内存或 Redis
（`-redis-url`），经主密钥加密。作用域 = 虚拟密钥 + 可选会话标识（`X-AIGate-Session-Id` 头优先，
`metadata.session_id` 次之并在转发前剥离）。未配主密钥或存储失败时 `tokenize` 降级为不可逆的
`mask_tag`。请求/响应日志与回调记录掩码片段（如 `ab****om`），不落原文。

**护栏对象**（列表、详情、创建与更新的响应）：

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | integer | 服务端分配。 |
| `name` | string | 唯一，1–128 字符。 |
| `kind` | string | 已注册的类型之一。 |
| `enabled` | bool | 只有管理员能停用护栏。 |
| `event_hooks` | array | `pre_call` / `post_call` / `logging_only` 的非空子集。 |
| `action` | string | 默认处置（省略为 `block`）；`action_effective=false` 表示该类型只用其作展示。 |
| `action_effective` | bool | 仅 `llm_judge` 的顶层 action 才是动作来源。 |
| `failure_mode` | string | `fail_open` / `fail_closed`，由管理面显式落值；`keyword` 恒 `fail_closed`，`llm_judge` 恒 `fail_open`。 |
| `stream_mode` | string | `off` / `observe` / `buffer`（存储态）。 |
| `timeout_ms` | integer | 100–60000，默认 5000。 |
| `config` | object | 类型专属 JSON，经 `DisallowUnknownFields` 校验；读接口对密钥类值脱敏，**读回的 `config` 不是可直接回写的 payload**。 |
| `bindings` | array | 绑定对象；未绑定时为 `[]`。 |
| `runtime` | object | **本实例**运行态：`invalid`、`last_error`（可选）、`effective_stream_mode`、`downgrade_reason`（可选）。不是数据库字段。 |
| `created_at` / `updated_at` | string | RFC 3339 时间戳。 |

**绑定对象**：`id`、`guardrail_id`、`scope`（`site` / `model` / `key`）、`target_id`
（`site` 时为 `0`）、`enabled`、`created_at`。`scope=model` 指向**下游服务模型**（`down` 行的 `ai_model.id`），
绑定公开名不随其路由候选变化而漂移。删除服务模型或密钥时在同一事务内清理其绑定。

**运行记录对象**（`guardrail_runs`）：`id`、`request_id`、`api_key_id`、`user_id`、
`group_id`、`model`、`guardrail_id`、`guardrail_name`、`kind`、`stage`、`action`、
`latency_ms`、`score`（可空）、`detail`（结构化 JSON，**绝不含原文**）、`created_at`。

#### GET /admin/guardrails

```json
{"items": [ /* 带 bindings 与 runtime 的护栏对象 */ ]}
```

`items` 恒为 `[]`（不是 `null`）。`runtime` 是进程内状态，多实例部署下此处看到的降级
不是全集群事实。

#### POST /admin/guardrails

| 字段 | 类型 | 必填 | 默认 | 说明 |
|------|------|------|------|------|
| `name` | string | **是** | — | 唯一，1–128 字符。 |
| `kind` | string | **是** | — | 必须是已注册类型。 |
| `enabled` | bool | 否 | `true` | |
| `event_hooks` | array | **是** | — | 非空，只含三个阶段，重复项被拒。 |
| `action` | string | 否 | `block` | `llm_judge` / `decision_model` 只接受 `block` / `log`；`keyword` / `decision_model` 拒绝 `mask`；`http` **写了即拒绝**。 |
| `failure_mode` | string | 否 | 按类型默认值 | `keyword` 只接受 `fail_closed`；`decision_model` / `http` 接受 `fail_open` / `fail_closed`；`llm_judge` **写了即拒绝**（恒 fail-open）。 |
| `stream_mode` | string | 否 | `observe` | `off` / `observe` / `buffer`。 |
| `timeout_ms` | integer | 否 | `5000` | 100–60000；类型自带的 `config.timeout` 优先。 |
| `config` | object | **是** | — | 由对应 Kind 校验，未知键被拒。`http` 额外拒绝指向 `/v1/*` 的 `url` 与不存在的 `credential_id`。`llm_judge` / `decision_model` 的 `config.model_id` 必须是 `up` 行且协议族匹配：`llm_judge` 必须是 chat 族模型（image / embedding / 重排 / 决策模型作为 chat 模型一律被拒），`decision_model` 必须是决策协议模型。 |
| `bindings` | array | 否 | — | 整体替换绑定；每项 `{scope, target_id, enabled}`。 |

```bash
curl -X POST http://127.0.0.1:8080/admin/guardrails \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"name": "prompt-injection-filter", "kind": "keyword",
       "event_hooks": ["pre_call"], "failure_mode": "fail_closed",
       "config": {"words": [{"value": "ignore previous instructions", "action": "block"}]},
       "bindings": [{"scope": "site", "target_id": 0, "enabled": true}]}'
```

响应 `201 Created` —— 护栏对象。状态码：`400`（JSON 非法、未知字段、校验失败、重名、
绑定非法）、`401`、`403`、`500`（存储错误或 `guardrail_reload_failed`）。

#### GET /admin/guardrails/{id}

响应 `200 OK` —— 单个护栏对象，含完整（脱敏后）配置与绑定。
`400`（路径 id 非法）、`401`、`403`、`404`（`guardrail not found`）、`500`。

#### PUT /admin/guardrails/{id}

局部更新；创建请求体的任一字段都可出现。指针字段区分「未传」与「显式零值」，因此
`enabled: false`、`config: {}`、`bindings: []` 都会生效。出现 `bindings` 时整体替换；
若护栏行已落库、绑定替换失败，则先 Reload 再返回 `400`/`500`，文案为
`guardrail saved, but bindings were not replaced: …`。响应 `200 OK` —— 更新后的护栏对象。

**不要把 `GET` 读到的 `config` 原样 PUT 回去**：读接口对密钥类值脱敏（例如
`header_secrets.Authorization: "api_key"` 返回 `"ap***ey"`），回写掩码会把真实凭据键名替换掉，
运行期随即报 `has no usable header secret`（`fail_closed` 下放大成 503）。含掩码的 `config`
会被明确拒绝为 `400`；要么重填原始键名，要么省略 `config` 沿用库中原值（`POST` 同理）。

#### DELETE /admin/guardrails/{id}

删除护栏及其绑定，返回 `200 OK` `{"ok": true}`；错误码同上。

#### GET /admin/guardrails/kinds

```json
{"items": [{"name": "keyword", "actions": ["allow", "flag", "mask", "block"],
            "supports_mask": true,
            "events": ["pre_call", "post_call", "logging_only"],
            "failure_modes": ["fail_closed"], "default_failure_mode": "fail_closed",
            "buffer_ok": false}]}
```

每个已注册类型一项（有序）：支持的 `actions`、`supports_mask`、支持的 `events`、
允许的 `failure_modes`、`default_failure_mode`，以及能否用于 `stream_mode=buffer`
（`buffer_ok`）。

#### GET /admin/guardrails/presets

```json
{"items": [{"name": "credit_card", "category": "Payment Card Patterns", "description": "…",
            "embedded": true, "contextual": false, "default_action": ""}]}
```

内嵌预置模式库；`embedded` 表示网关内嵌实现，`contextual` 表示带邻近关键词约束，
`default_action` 是预置自带的默认动作（共 15 条均不带）。

#### GET /admin/guardrails/templates

```json
{"items": [ /* 模板摘要：id、title、description、complexity、tags、定义条数、参数、是否可用 */ ]}
```

列出 3 个内嵌策略模板。可选查询参数 `lang` 选择模板卡片展示字段（`title`、`description`、
`complexity`、`tags` 与参数 `label`/`placeholder`）的语言：`zh-CN` 返回内嵌中文覆盖后的值；
`en`、缺省或未知值返回英文；缺译字段回退英文。状态码：`401`、`403`、`503`（内嵌模板数据加载失败）。

#### POST /admin/guardrails/templates/{id}/instantiate

单事务实例化一个模板。请求体字段均可省略：`parameters`（字符串 map）、`model_id`
（`llm_enrichment` 使用的 chat 模型，必须是 chat 族模型——image / embedding / 重排 / 决策模型一律被拒）、`name_prefix`。

```json
{"created": [ /* 新建护栏的名字列表 */ ],
 "skipped": [{"name": "…", "reason": "name already exists"}],
 "note": "created guardrails are disabled and unbound; review and enable them individually; …"}
```

产出的护栏**恒 `enabled=false` 且不绑定**。`llm_enrichment` 模板会发起两次真实上游调用，
失败即整次实例化回滚。状态码：`400`（请求体/参数非法）、`401`、`403`、
`404`（未知模板）、`500`、`502`（`llm_enrichment` 失败）、`503`（依赖不可用）。

#### GET /admin/guardrails/{id}/bindings

```json
{"bindings": [ /* 绑定对象 */ ]}
```

`400`、`401`、`403`、`404`（`guardrail not found`）、`500`。

#### PUT /admin/guardrails/{id}/bindings

整体替换；`bindings` 必填，传 `[]` 即清空。`scope` ∈ `site|model|key`；
`scope=site` 要求 `target_id=0`，`model`（`down` 行的 `ai_model.id`）/`key`（`api_keys.id`）的目标必须存在，同一护栏内
`(scope,target_id)` 不可重复。响应 `200 OK` —— `{"bindings": [...]}`（落库后的行）。

#### POST /admin/guardrails/{id}/test

```json
{"texts": ["用户提示词"], "metadata": {"model": "gpt-4o", "stage": "pre_call"}}
```

`texts` 必填且非空；`metadata` 可带 `model`、`stage`（默认 `pre_call`）、`route`、
`input_type`、`request_id`、`stream`。测试使用护栏**当前**配置，即使 `enabled=false`
也可测试，且不受 `event_hooks` 限制；**不写 `guardrail_runs`、不发 webhook**，但
`llm_judge`、`decision_model`、`http` 三类**会真实调用并消耗上游**。

```json
{"action": "block",
 "results": [{"guardrail_name": "pii", "kind": "keyword", "action": "block",
              "event": "pre_call", "reason": "…", "categories": ["secret"],
              "score": null, "latency_ms": 2}],
 "note": "test is not restricted by event_hooks; …"}
```

状态码：`400`（请求体非法、未知护栏或非法配置）、`401`、`403`、`500`、
`429`（按管理员维度的限流：每分钟 20 次）、`503`（护栏不可用 / 未装配引擎）。

#### GET /admin/guardrail-runs

运行记录分页查询，按时间倒序。可选参数：`request_id`、`guardrail_id`、`action`、
`start` / `end`（`YYYY-MM-DD` 或 RFC3339，归一为半开 UTC 区间 `[start, end)`）、
`page`（默认 `1`）、`page_size`（默认 `50`，上限 `500`）。

```json
{"runs": [ /* 运行记录；detail 为结构化 JSON，绝不含原文 */ ],
 "total": 42, "page": 1, "page_size": 50}
```

状态码：`400`（过滤参数非法）、`401`、`403`、`500`。

#### GET /admin/guardrail-runs/{id}

响应 `200 OK` —— 单条运行记录（含 `detail`）。`400`、`401`、`403`、
`404`（`guardrail run not found`）、`500`。

**数据面契约。** 护栏新增三个增量响应头：`X-AIGate-Request-Id`（32 位十六进制，与
`guardrail_runs.request_id` 及请求日志一致）、`X-AIGate-Guardrails`（本次 `pre_call`
执行过的护栏名，逗号分隔、按 ID 序）、`X-AIGate-Guardrail-Outcome`（结论确定时为
`allow` / `flag` / `mask` / `block` / `error`）。错误仍用 `{"error": {...}}` 信封，
`type` 可为 `guardrail_violation`（命中 block，`400`）、`guardrail_unavailable`
（`fail_closed` 下护栏失败，`503`）、`unknown_guardrail`（`400`）；管理面快照 Reload
失败用 `guardrail_reload_failed`（`500`）。错误详情可补 `guardrail_name`、
`guardrail_kind`、`stage`、`categories`。请求体 `metadata.guardrails` 只能**点名启用**
护栏，不提供任何关闭键，且转发前会被剥离。

### 3.15 审计日志

管理面的写操作会追加写入审计日志（`admin_audit_logs`）：既有请求级兜底行，也有 handler
补充的动作、资源与字段级变更前后值。敏感字段（密钥、token、请求头映射、带凭据的 URL）
在落库前统一脱敏。API 不提供审计记录的写入或删除接口，审计日志仅可读。

#### GET /admin/audit-logs

按时间倒序分页返回审计记录（`created_at DESC, id DESC`）。全部查询参数可选、可组合；
`0` / 空串表示「不过滤」。

| 参数 | 类型 | 说明 |
|------|------|------|
| `actor_id` | integer | 按操作者用户 ID 过滤。 |
| `action` | string | 精确匹配审计动作，如 `create`、`update`、`delete`、`rotate`。 |
| `resource_type` | string | 精确匹配资源类型，如 `user`、`api_key`、`settings`。 |
| `resource_id` | integer | 按受影响资源 ID 过滤。 |
| `start` / `end` | string | 时间范围。支持 `YYYY-MM-DD`（业务时区整天，日期形式的 `end` 含当日）或 RFC3339。两侧统一归一为半开 UTC 区间 `[start, end)`；含 `T` 的值按 RFC3339 解析。`start > end` → `400 invalid time range`。 |
| `page` / `page_size` | integer | 默认 `1` / `50`，`page_size` 上限 `500`。与请求日志不同，这里没有结果窗口上限。 |

```json
{
  "logs": [
    {
      "id": 12,
      "created_at": "2026-12-22T07:30:00Z",
      "actor_id": 1,
      "actor_username": "root",
      "action": "update",
      "resource_type": "user",
      "resource_id": 5,
      "resource_name": "alice",
      "changes": [
        {"field": "role", "before": "user", "after": "admin"}
      ],
      "method": "PUT",
      "path": "/admin/users/5",
      "status_code": 200,
      "client_ip": "127.0.0.1"
    }
  ],
  "total": 1,
  "page": 1,
  "page_size": 50
}
```

无匹配时 `logs` 恒为 `[]`（不会是 `null`）。某行没有字段级明细或存储的 JSON 无法解码时，
`changes` 为 `[]`。请求级兜底行的 `action` 为空串；handler 未描述资源时
`resource_type` / `resource_id` / `resource_name` 为空串或 0。`path` 不含查询串，
`client_ip` 只取连接地址；`actor_username` 与 `resource_name` 是动作发生时的名称快照。

错误码：`400`（参数或时间范围非法）、`401`（凭据缺失或无效）、`403`（非管理员）、
`500`（存储错误）。

#### GET /admin/audit-logs/export

以 CSV 附件流式导出符合筛选条件的全部审计记录（`Content-Type: text/csv; charset=utf-8`，
`Content-Disposition: attachment; filename="audit-logs.csv"`）。查询参数与
`GET /admin/audit-logs` 的筛选一致（`actor_id`、`action`、`resource_type`、`resource_id`、
`start`、`end`），校验规则与 `400` 报错文案也一致；不接受分页参数（`page` / `page_size`
被忽略）。记录按 `id` 升序写出，无行数上限。CSV 表头为 `id, created_at, actor_id,
actor_username, action, resource_type, resource_id, resource_name, changes, method, path,
status_code, client_ip`；`created_at` 为 RFC 3339 UTC，`changes` 为紧凑 JSON 数组文本
（为空或无法解码时为 `[]`）。错误码：`400`（参数或时间范围非法）、`401`、`403`、`500`。
开始流式写出之后的失败只会中止响应。

### 3.16 Agent 登记

> **软删除**：删除 Agent 为逻辑删除——行保留在数据库中并记录 `deleted_at`。

管理面登记上游 A2A Agent、探测其 Agent 卡片并刷新已保存的卡片快照。数据面路由见
§2「A2A Agent 数据面」。进程内 Agent 注册表每 30 秒从数据库刷新一次；内容未变化时不重建快照。

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/admin/agents` | 列表（含停用）；可选 `enabled=true|false` |
| POST | `/admin/agents` | 先发现 Agent 卡片，成功后再创建（201） |
| POST | `/admin/agents/discover` | 探测未保存的表单；不落库、不写审计 |
| GET | `/admin/agents/{id}` | 详情 |
| PUT | `/admin/agents/{id}` | 局部更新；`name` 不可修改 |
| DELETE | `/admin/agents/{id}` | 删除；同事务清理引用它的密钥授权记录 |
| POST | `/admin/agents/{id}/refresh` | 用已存配置重拉卡片；失败保留旧快照并返回 502 |
| GET | `/admin/agents/{id}/summary` | 只读汇总：最近一次探测健康、区间调用汇总与当前密钥授权；可选 `start` / `end`（`YYYY-MM-DD` 业务时区日期或 RFC 3339） |

Agent 对象：

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | integer | 服务端分配。 |
| `name` | string | 唯一名，同时是 `/a2a/{name}` 的路径段；须匹配 `^[a-z0-9][a-z0-9-]{0,63}$`。 |
| `description` | string | 描述；为空串时回落到卡片内的 `description`。 |
| `card_url` | string | 上游 Agent 卡片地址（绝对 `http(s)`，不允许 userinfo）。 |
| `jsonrpc_url` | string | 最近一次发现/刷新从卡片选定的上游 JSON-RPC 地址。 |
| `protocol_version` | string | 最近一次发现/刷新算出的对外声明 A2A 协议版本，规范化为 `Major.Minor`（0.3 取卡片顶层声明，1.0 取选定接口条目的版本）；决定下游卡片形状与版本协商。 |
| `card` | object | 保存的上游原始卡片快照。 |
| `auth_mode` | string | `none`（默认）或 `credential`；`credential` 要求 `credential_id > 0`，其它模式要求为 `0`。 |
| `credential_id` | integer | 引用的凭据 ID；响应只返回 ID。 |
| `enabled` | boolean | 默认 `true`；停用的 Agent 不注册到数据面（`/a2a/{name}` 返回 404），但仍出现在管理面列表。 |
| `timeout_seconds` | integer | 发现与转发的超时秒数，`1..3600`（默认 60）。 |
| `created_at` / `updated_at` | string | RFC 3339 时间戳。 |

发现规则：`card_url` 只有主机（无路径）时依次尝试 `/.well-known/agent-card.json` 与
`/.well-known/agent.json`；带路径时按原地址请求一次。响应必须是携带 JSON-RPC 接口的
JSON 对象。所有鉴权方式下重定向都须与 `card_url` 同源；`auth_mode=credential` 时选定的
JSON-RPC 接口还须与 `card_url` 同源。
名称重复返回 `409 agent name already exists`；路径 id 非法返回 `400 invalid agent id`，
不存在的 Agent 返回 `404 agent not found`；卡片发现失败返回 `502`。

**最近探测健康缓存**：创建 Agent（`POST /admin/agents`）时把本次成功发现结果作为最近一次探测健康
（`agents` 的 `last_probe_at` / `last_probe_ok` / `last_probe_latency_ms` / `last_probe_skill_count` /
`last_probe_error_kind`）与登记同一次 INSERT 落库；创建失败不落库、不写缓存。
`PUT /admin/agents/{id}` 在连接字段（`card_url` / `auth_mode` / `credential_id` / `timeout_seconds`）
**实际发生变化**时，在同一更新里把缓存清回「未探测」；重拉卡片失败返回 502、不落库且保留旧健康。
连接字段更新成功后再按更新后的连接字段条件写回本次成功探测；并发局部更新导致合并配置未被任一探测
完整覆盖时，条件写回被丢弃、健康保持「未探测」。仅 `description` / `enabled` 变化时保留缓存。
`POST /admin/agents/{id}/refresh` 成功时随卡片快照更新写入成功健康（`probed_at` 与 `card_fetched_at`
取同一时间戳）；失败（请求未取消时）先写入失败健康再照旧返回 502 并保留旧快照。健康写入本身不改变
`updated_at`、不写管理审计（刷新成功时 `updated_at` 仍由既有快照更新改变）；条件写回在探测期间连接
字段被改或 Agent 被删除时丢弃，写库失败只记日志、不改变响应与状态码；刷新失败且请求已取消/断开
（`r.Context().Err() != nil`）视为探测未完成、不写健康。
本功能上线前已存在的旧行（迁移）`last_probe_at` 为 `NULL`，直到下次写入前其汇总 `health` 为 `null`。

`GET /admin/agents/{id}/summary` 只读：不触发上游探测、不修改缓存。`start` 与 `end` 都可选
（`YYYY-MM-DD` 按业务时区解释，或 RFC 3339）；同时缺省表示不设时间边界（仍受调用记录保留期影响），
日期形式的 `end` 含当日，区间为半开 `[start, end)`。处理顺序：解析路径 `id`（非法 400
`invalid agent id`）→ 解析日期（非法 400 `invalid start` / `invalid end`，倒序 400
`invalid time range`）→ 读取 Agent（不存在或已删除 404 `agent not found`）→ 查询汇总；数据库错误
统一 500 通用错误体。

响应 `200 OK`：

```json
{
  "health": {
    "probed_at": "2026-12-26T10:20:00Z",
    "ok": true,
    "latency_ms": 120,
    "skill_count": 3,
    "error_kind": ""
  },
  "calls": {
    "total_calls": 1203,
    "error_calls": 4,
    "avg_latency_ms": 210,
    "by_method": [
      { "method": "message/send", "calls": 1000, "errors": 3, "avg_latency_ms": 190 }
    ],
    "by_error_kind": [
      { "error_kind": "upstream_timeout", "calls": 2 },
      { "error_kind": "client_canceled", "calls": 1 }
    ],
    "recent_failures": [
      {
        "created_at": "2026-12-26T10:19:00Z",
        "method": "message/send",
        "error_kind": "upstream_timeout",
        "status_code": 504,
        "api_key_id": 5,
        "api_key_name": "ci",
        "user_id": 3,
        "user_name": "alice",
        "user_type": "user",
        "latency_ms": 1200,
        "request_id": "00000000000000000000000000000001"
      }
    ]
  },
  "authorizations": [
    {
      "api_key_id": 5,
      "api_key_name": "ci",
      "api_key_prefix": "sk-a1",
      "api_key_enabled": true,
      "user_id": 3,
      "user_name": "alice",
      "user_type": "user"
    }
  ]
}
```

| 字段 | 类型 | 说明 |
|------|------|------|
| `health` | object \| null | 从未探测（`last_probe_at IS NULL`）时为 `null`；否则 `{probed_at, ok, latency_ms, skill_count, error_kind}`。`ok=false` 时 `error_kind` 为封闭集合 `timeout` / `unauthorized` / `unreachable` / `invalid_card` / `invalid_config` 之一且 `skill_count` 为 `0`；成功时 `error_kind` 为 `""`、`skill_count` 为探测到的卡片技能数。健康错误类型与调用错误类型是两套独立封闭集合。 |
| `calls.total_calls` | integer | 区间内该 Agent 的调用总数。 |
| `calls.error_calls` | integer | 区间内失败调用数；失败行口径为 `is_error = true OR error_kind <> ''`。 |
| `calls.avg_latency_ms` | integer | 区间内全部调用的平均耗时，四舍五入到整数毫秒；无调用为 `0`。 |
| `calls.by_method` | array | 按 `method` 分组（早期失败可能为空串）；每项 `{method, calls, errors, avg_latency_ms}`，排序 `calls DESC, method ASC`。 |
| `calls.by_error_kind` | array | 只统计失败行，按 `error_kind` 分组（空串分组只作兼容）；每项 `{error_kind, calls}`，排序 `calls DESC, error_kind ASC`。调用错误类型沿用既有枚举 `upstream_timeout` / `upstream_unreachable` / `upstream_error` / `invalid_request` / `client_canceled`。 |
| `calls.recent_failures` | array | 区间内失败行按 `created_at DESC, id DESC` 取前 50 条：`{created_at, method, error_kind, status_code, api_key_id, api_key_name, user_id, user_name, user_type, latency_ms, request_id}`。 |
| `authorizations` | array | 该 Agent 当前有效（未软删除）的密钥授权，不受 `start` / `end` 过滤，按 `api_key_id` 升序：`{api_key_id, api_key_name, api_key_prefix, api_key_enabled, user_id, user_name, user_type}`。授权粒度为整台 Agent（没有 `allowed_tools`）；被禁用的密钥仍出现并标 `api_key_enabled=false`。 |

所有数组在空结果时返回 `[]`（不是 `null`）。失败率不由服务端返回，由调用方用 `error_calls / total_calls`
计算。`recent_failures` 不返回请求/响应正文或错误正文；`api_key_name` / `user_name` 的名称关联**不施加**
`deleted_at` 过滤——已软删除的密钥/用户仍显示最后的名称，只有物理行确实缺失时才为空串。`authorizations`
的所有者名称关联同样遵循该规则。

### 3.17 Agent 上下文提示词策略

Agent 上下文策略按入口用当前 `settings.agent_ua_rules` 规则从请求 `User-Agent` 解析出的规范名
（例如 `codex`、`dsh`、`codebuddy-code`）改写发往上游的提示词上下文。`agent` 须为空串（全局
默认策略）或规范名（小写、仅 RFC 9110 产品 token 字符、不超过 64 字节），不要求能被某条规则
解析。策略在数据面对 `POST /v1/chat/completions`、`POST /v1/messages` 与
`POST /v1/responses` 生效，每个请求只改写一次，且发生在模型路由、token 预算估算、TPM
预留与护栏 `pre_call` 阶段之前——因此注入的文本对护栏可见。以下路由均要求管理面 token
（`auth.RequireAdmin`）。写操作先落库，再同步 Reload 当前实例的引擎快照；其它实例在 30 s
快照 TTL 内收敛。

匹配优先级：存在 Agent 专属行时只使用该行，其 `enabled=false` 表示完全不改写（不回落
到全局默认）；否则使用已启用的全局默认行。未命中任何规则、缺失或规则为空的 `User-Agent`
解析为空串，只匹配全局默认。

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/admin/agent-context/policies` | 列表，按 `id` 升序，包裹为 `{"items": [...]}` |
| POST | `/admin/agent-context/policies` | 创建（201） |
| GET | `/admin/agent-context/policies/{id}` | 详情 |
| PUT | `/admin/agent-context/policies/{id}` | 局部更新；省略字段保持不变 |
| DELETE | `/admin/agent-context/policies/{id}` | 逻辑删除；返回 `{"ok": true}` |

**策略对象**（列表、详情、创建与更新响应共用）：

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | integer | 服务端分配。 |
| `agent` | string | 规范名（小写、仅 RFC 9110 产品 token 字符、不超过 64 字节）；`""` 表示全局默认策略。 |
| `enabled` | bool | 创建时默认 `true`。 |
| `config` | object | 规范化后的策略配置（见下）。存储态非法时读接口退化为 `{}`。 |
| `created_at` / `updated_at` | string | RFC 3339 时间戳。 |

**`config.prompt.system`**：

| 字段 | 类型 | 说明 |
|------|------|------|
| `mode` | string | `keep`（默认）、`append`、`replace` 或 `clear`。 |
| `text` | string | `append` / `replace` 时必填且非空；`keep` / `clear` 时必须为空或省略。 |

**`config.prompt.user_message_suffix`**：追加到最后一条 `role=user` 消息的后缀（字符串内容
以 `\n\n` 拼接；内容分片数组追加一个 text 块）。省略或空串表示不追加。配置里的未知键一律
拒绝（`DisallowUnknownFields`）；`{}` 可接受并归一化为 `keep`。

以下三个可选名单同样严格校验：未知段与段内未知键返回 400，任一空字符串或纯空白项返回
400；重复项在落库前去除并保持首次出现顺序，省略的段不会出现在响应中。它们只裁剪发往
上游的上下文——网关不拦截、检查或审计模型调用，模型若在响应中伪造对已禁用工具的调用，
网关不会拒绝。

**`config.tools.disabled`**：要从上游上下文移除的工具规范名列表。精确匹配 Chat 的
`tools[].function.name` 与旧式 `functions[].name`、Anthropic 的 `tools[].name`、Responses
的 `function` / `custom` 工具名（带 `namespace` 的 Responses 工具按 `namespace + "__" + name`
匹配）。命中的工具定义及历史中成对的调用/结果一并移除，指向被禁用工具的 `tool_choice` /
`function_call` 也会被删除。

**`config.mcp.disabled_servers`**：要从上游上下文移除的 MCP 服务器名列表。精确匹配扁平工具名
`mcp__<server>__*`、Responses 的 namespace `mcp__<server>`，以及 `type: "mcp"` 工具的
`server_label`；命中的工具定义与历史项一并移除。

**`config.skills.disabled`**：要清理的 skill 名列表。只清理可安全定位的标记：
`<available_skills>` 内的目录行（``- `name`: description``）或 `<skill>...<name>name</name>...</skill>`
元素，以及完整的 `<skill_content name="name">...</skill_content>` 块；普通文字提及或格式不
完整的标记原样保留。清理后变空的文本块、消息或工具结果连同配对调用一起移除。

#### GET /admin/agent-context/policies

```json
{"items": [ /* 策略对象，按 id 升序 */ ]}
```

`items` 为 `[]`（不会是 `null`）。错误码：`401`、`403`、`500`。

#### POST /admin/agent-context/policies

| 字段 | 类型 | 必填 | 默认 | 说明 |
|------|------|------|------|------|
| `agent` | string | 否 | `""` | 规范名（ASCII 小写、仅 RFC 9110 产品 token 字符、不超过 64 字节），不要求能被某条规则解析；`""` 为全局默认。不合规返回 400。 |
| `enabled` | bool | 否 | `true` | |
| `config` | object | 是 | — | 落库前校验并归一化。 |

```bash
curl -X POST http://127.0.0.1:8080/admin/agent-context/policies \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"agent":"codex","enabled":true,"config":{"prompt":{"system":{"mode":"append","text":"Follow the repository conventions."},"user_message_suffix":"Answer concisely."}}}'
```

响应 `201 Created`——策略对象。错误码：`400`（非法 JSON、未知字段、不支持的 mode 或
mode/text 不匹配、非法或过长的 agent，或该 agent 已存在策略：
`agent context policy already exists for this agent`）、`401`、`403`、`500`（存储错误，
或策略已落库但当前实例 Reload 失败：
`agent context policy saved, but this instance failed to reload: …`）。

#### GET /admin/agent-context/policies/{id}

响应 `200 OK`——单个策略对象。`400`（路径 id 非法）、`401`、`403`、`404`
（`agent context policy not found`）、`500`。

#### PUT /admin/agent-context/policies/{id}

局部更新；创建请求体的任一字段都可出现。省略字段保持当前值，显式零值（`enabled: false`）
照常生效。出现 `config` 时整体替换配置（传 `{}` 会归一化回 `keep`）；`agent` 也可修改，
只要仍然合法且唯一。响应 `200 OK`——更新后的策略对象。错误码同上。

#### DELETE /admin/agent-context/policies/{id}

逻辑删除——行保留并设置 `deleted_at`，因此之后可重新创建同一 `agent`。返回 `200 OK`
`{"ok": true}`。错误码同上。

### 3.18 提额申请

成员可申请追加当月额度，由管理员或申请路由到的分组管理员审批。申请单以用户行或项目行为目标，
记录提交时月度规则的 `unit`，并归属提交时所在的业务月（`YYYY-MM`）；上个月仍为 `pending` 的
申请单在读取时报告为 `expired`，不重写库内状态。

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/admin/quota-requests` | 列出当前账号可见范围内的申请单；可选 `status` 过滤 |
| POST | `/admin/quota-requests/{id}/approve` | 全额同意；请求体可选，携带审批备注 |
| POST | `/admin/quota-requests/{id}/reject` | 拒绝；请求体可选，携带审批备注 |

可见性：`admin` 可见全部申请单；`group_admin` 仅可见 `routed_group_id` 精确等于其当前绑定分组的
申请单（不展开子树）；范围外申请单与不存在同样响应。列表返回
`{"requests": [...], "platform_currency": "CNY"}`，`requests` 恒为数组。`status` 按派生状态过滤，
合法值为 `pending`、`approved`、`rejected`、`withdrawn`、`expired`；其他非空取值返回
`400 invalid status`。

`QuotaRequest` 对象（与用户面 §4.10 共用）：

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | integer | 申请单 ID。 |
| `target_user_id` / `target_type` / `target_name` | integer / string / string | 目标用户行或项目行（`user` \| `project`）及其名称（项目取项目名称）；目标行已删除时 `target_type` 与 `target_name` 均为空串（ID 保留），其他被引用对象已删除时名称回退为空串并保留 ID。 |
| `requester_user_id` / `requester_name` | integer / string | 提交申请的成员。 |
| `month` | string | 所属业务月（`YYYY-MM`）。 |
| `unit` | string | `token` 或 `cost`，取提交时的月度规则。 |
| `amount` | integer | 申请追加的额度（`unit=cost` 时为结算币种整单位）。 |
| `reason` | string | 申请原因（去首尾空白后最多 500 rune）。 |
| `status` | string | 派生状态：`pending`、`approved`、`rejected`、`withdrawn` 或 `expired`。 |
| `routed_group_id` / `routed_group_name` | integer / string | 路由到的审批分组（`0` 表示没有可用的分组管理员绑定，由站点管理员审批）。 |
| `approver_user_id` / `approver_name` | integer / string | 审批人；未决定时为 `0` / `""`。 |
| `approver_note` | string | 去首尾空白后的审批备注（最多 500 rune）；未决定或未填写时为空串。 |
| `created_at` | string | RFC 3339 时间戳。 |
| `decided_at` | string \| null | RFC 3339 决定时间；未决定时为 `null`。 |

approve 与 reject 接受可选 JSON 请求体 `{"note": "string"}`：空请求体或全空白等价无备注，备注
先去掉首尾空白再判长度。只有本月仍为 `pending` 的申请单可决定。approve 额外重查目标当前月度
规则：规则必须仍存在、有限额且 `unit` 与申请单一致，且 `limit + approved_amount + amount` 不超过
该单位上限。成功后写入 `approved` 或 `rejected`、审批人、去空白后的备注与决定时间，并写一条审计
（`action=update`、`resource_type=quota_request`，字段 `status` 与 `approver_note`）。已通过额度
此后由配额引擎计入该业务月（见 §2 的配额层级说明），不改写存储的规则本身。

错误：

| 状态码 | 文案 | 触发条件 |
|--------|------|----------|
| 400 | `invalid quota request id` | 路径 `id` 不是正整数。 |
| 400 | `invalid status` | 列表 `status` 不是上述五种派生状态之一。 |
| 400 | `invalid json body: ...` | 审批请求体不是合法 JSON。 |
| 400 | `note is too long` | 去首尾空白后的备注超过 500 rune。 |
| 403 | `insufficient role` | 调用者既不是 `admin` 也不是 `group_admin`。 |
| 403 | `cannot decide own quota request` | 审批人就是申请人本人。 |
| 404 | `quota request not found` | 申请单不存在或不在可见范围内。 |
| 409 | `quota request is no longer pending` | 库内状态已非 pending，或并发下已被他人决定。 |
| 409 | `quota request expired` | 申请单属于上一个月。 |
| 409 | `monthly quota rule changed` | 仅 approve：目标用户不存在，或月度规则被删除、改为不限或单位变化。 |
| 409 | `amount exceeds maximum allowed limit` | 仅 approve：申请额度已超出当前限额。 |

### 3.19 FinOps 成本告警与月度 Showback

本节所有自然日/自然月按业务时区计算（`-timezone`，默认 `Asia/Shanghai`；与配额窗口及计费一致）；
`_nanos` 字段为结算币种（`platform_currency`）的整数纳元（1 单位 = 1,000,000,000 纳元）。

#### 告警评估

网关启动时启动成本告警评估器：启动后立即评估一次，此后每 **5 分钟**评估一次（固定，不可配置）。
评估不在请求路径上发生：绝不阻塞数据面；任何读写失败只记 warning 并跳过该次评估，不发事件。
两类告警 `cost_burn_rate` 与 `cost_spike` 共用 §3.7 的全局设置，复用同样的
`alert.triggered` / `alert.resolved` 事件名（§8、§9「webhook 事件交付」）及与阈值告警相同的
站内通知/邮件通道。

**成本燃烧率告警（`cost_burn_rate`）**仅评估两个作用域的 cost 预算规则：

- 分组规则：`user_groups.global_token_quota_rules`，用量按整棵子树（本组及全部子孙）统计；
- 项目规则：`users.token_quota_rules`，按项目自身用量统计。

站点全局/默认规则（`settings.global_token_quota_rules`、`settings.default_token_quota_rules`）、
普通用户规则、分组 `token_quota_rules` 成员默认规则与密钥规则不参与评估。

只有单位为 `cost` 且 `limit > 0` 的规则参与，且仅在其窗口当前生效并带有结束时间时参与。项目
月度规则若存在已批准且符合条件的月度提额，使用提额后的 limit。已花金额为规则当前窗口
`[window_start, window_end)` 内 `count_toward_quota = true` 的用量行 `cost_platform_nanos` 之和。

窗口已过至少 **10%** 时才评估。命中条件为
`spent / budget >= (elapsed / total) × threshold_percent / 100`（整数比较），等价于
*预计期末花费 ≥ `budget × threshold_percent / 100`*，其中预计期末花费为 `spent × total / elapsed`
按整纳元截断。默认 90% 时，已花金额达到预算的「已过时间比例 × 90%」即触发。

状态按 `alert_key = cost_burn:<scope_type>:<scope_id>:<rule_index>`（下标为该作用域规则数组的
0-based 下标）按窗口保存：

- 首次命中写入 `active` 并发出 `alert.triggered`；同一窗口内条件持续满足不会重复通知。
- 后续评估不再命中时转为 `resolved` 并发出 `alert.resolved`；该窗口内保持 resolved，不再触发。
- 窗口切换时，旧窗口的 `active` 先按旧快照补发 `alert.resolved` 并删除旧状态行；新窗口重新开始。
- 规则或其作用域消失时，`active` 告警先补发 resolved 再删除状态行。

`alert.triggered` 与 `alert.resolved` 的载荷字段：

| 字段 | 类型 | 含义 |
|------|------|------|
| `kind` | string | `cost_burn_rate`。 |
| `rule` | string | `cost_burn:<scope_type>:<scope_id>:<rule_index>`。 |
| `scope_type` | string | `group` 或 `project`。 |
| `scope_id` | integer | 分组或项目 id。 |
| `scope_name` | string | 触发时的分组名或项目名。 |
| `currency` | string | 结算币种。 |
| `window` | string | 规则窗口模式（`day`、`month`、`year`、`custom`）。 |
| `window_start` / `window_end` | string | RFC3339 UTC 窗口边界。 |
| `triggered_at` | string | 首次触发的 RFC3339 UTC 时间。 |
| `value` | number | 预计期末花费（结算币种单位）。 |
| `threshold` | number | `budget × threshold_percent / 100`（结算币种单位）。 |
| `spent` | number | 当前已花金额（结算币种单位）。 |
| `threshold_percent` | integer | 触发时的阈值百分比。 |
| `spent_nanos` | string | 已花金额的整数纳元字符串。 |
| `projected_nanos` | string | 预计期末花费的整数纳元字符串。 |
| `budget_nanos` | string | 规则 limit × 1,000,000,000。 |

`alert.resolved` 保留触发快照的身份字段（同样的 `rule`、`scope_type`、`scope_id`、`scope_name`、
`window`、`window_start`、`window_end` 与原 `triggered_at`），增加 `resolved_at`（RFC3339 UTC）；
在因条件不再命中而 resolved 的路径下同时覆写当前数值字段（`value`、`threshold`、`spent`、
`threshold_percent`、`spent_nanos`、`projected_nanos`、`budget_nanos`）。因窗口切换或
规则/作用域消失产生的 resolved 没有当前数值，保留触发快照的数值字段，仅增加 `resolved_at`。

**单日成本突增告警（`cost_spike`）**覆盖所有活跃分组与项目（不论是否有预算）。目标日为业务时区
最近一个**已结束**的自然日；基线为目标日前连续 7 个完整自然日花费之和除以 **7**（分母固定）。
分组花费为子树汇总（本组及全部子孙），项目花费为自身用量；两者都只统计
`count_toward_quota = true` 的行。阈值优先取项目/分组的覆盖值（`cost_spike_multiplier`、
`cost_spike_min_amount`，见 §3.4/§3.5），未覆盖时继承全局设置。命中需同时满足：基线 `> 0`、
目标日花费**严格大于** `基线 × 倍率`、且目标日花费至少 `min_amount` 整货币单位
（`min_amount = 0` 表示无门槛）。基线为 0 永不触发。

状态按 `alert_key = cost_spike:<scope_type>:<scope_id>` 保存：

- 无状态行且命中：写入 `active` 并发出 `alert.triggered`。
- 连续命中：保持 `active` 不重复通知（只前移记录的指标日期）。
- 后续目标日不再命中：转为 `resolved` 并发出 `alert.resolved`。
- 已 resolved：同一或更早目标日不处理；仅在更晚目标日再次命中时重新触发。
- 实体消失：`active` 告警补发 resolved，然后删除状态行。

两类事件的载荷字段：

| 字段 | 类型 | 含义 |
|------|------|------|
| `kind` | string | `cost_spike`。 |
| `rule` | string | `cost_spike:<scope_type>:<scope_id>`。 |
| `scope_type` / `scope_id` / `scope_name` | string / integer / string | 同上。 |
| `currency` | string | 结算币种。 |
| `window` | string | 恒为 `day`。 |
| `window_start` / `window_end` | string | 目标日的 RFC3339 UTC 边界。 |
| `metric_date` | string | 目标日（业务时区 `YYYY-MM-DD`）。 |
| `triggered_at` | string | 首次触发的 RFC3339 UTC 时间。 |
| `value` | number | 目标日花费（结算币种单位）。 |
| `threshold` | number | `基线 × 倍率`（结算币种单位）。 |
| `baseline` | number | 7 天日均（结算币种单位）。 |
| `cost_nanos` | string | 目标日花费的整数纳元字符串。 |
| `baseline_nanos` | string | 7 天日均的整数纳元字符串（截断）。 |
| `multiplier` | number | 生效倍率。 |
| `min_amount` | integer | 生效最小金额（结算币种整单位）。 |

`alert.resolved` 保留触发快照的身份字段、`metric_date`、窗口与原 `triggered_at`，增加
`resolved_at`，并覆写当前数值字段（`value`、`threshold`、`baseline`、`cost_nanos`、
`baseline_nanos`、`multiplier`、`min_amount`）。因实体删除产生的 resolved 没有当前数值，只在
快照上增加 `resolved_at`。

**投递与通知。** 每次成功完成状态迁移后，评估器用上述载荷在带签名的 webhook 通道发出
`alert.triggered` / `alert.resolved`，并把同一载荷转成管理员的站内通知（配置 SMTP 时同时镜像
邮件）。成本告警通知使用独立标题：燃烧率为 `成本燃烧率告警：<项目|分组> <名称>` 与
`成本燃烧率告警恢复：<项目|分组> <名称>`，突增为 `成本突增告警：<项目|分组> <名称>` 与
`成本突增告警恢复：<项目|分组> <名称>`。燃烧率触发正文展示规则、预计期末花费、阈值（含阈值
百分比）、当前已花金额、窗口模式与窗口边界（结算币种）；突增触发正文展示规则、指标日期、目标日
花费、7 天基线、倍率与最小金额（不含计算得到的阈值）。恢复通知不含金额：只重复作用域、规则与
原 `triggered_at`，以及窗口（燃烧率为窗口模式与边界，突增为指标日期）。通知失败只记日志，
不影响状态迁移。

**关闭与停机。** `settings.cost_alert_enabled = false` 时两类评估都被整体跳过：不做状态迁移、
不发事件、不通知。已有状态行（含 `active`）保持不变，因此关闭不会补发 `alert.resolved`；重新
开启后从已存状态继续评估。showback 与覆盖配置不受影响。优雅停机时评估器先于 webhook 与通知
出口被停止；停止会在停机预算内等待评估循环退出，超时只记警告。

#### GET /admin/finops/showback

仅系统管理员可用的月度成本分摊（showback）报告。`group_admin` 及更低角色返回
`403 insufficient role`；缺少或无效凭据返回 401。

查询参数（按下列顺序校验；所有校验都在写出任何响应头之前完成）：

| 参数 | 类型 | 必填 | 默认值 | 说明 |
|------|------|------|--------|------|
| `scope` | string | 是 | — | `project` 或 `group`；其他值 → `400 scope must be project or group`。 |
| `period` | string | 否 | 当前业务月 | 业务时区 `YYYY-MM`；格式非法 → `400 period must be YYYY-MM`。默认账期与 `generated_at` 使用同一 `now`，因此二者总是一致。 |
| `format` | string | 否 | `json` | `json` 或 `csv`；其他值 → `400 format must be json or csv`。 |

数据库错误（500）在任何下载响应头写出前以 JSON 返回。

**JSON**（`application/json`，`format=json` 或省略）：`200 OK`

```json
{
  "scope": "project",
  "period": "2026-12",
  "period_start": "2026-11-30T16:00:00Z",
  "period_end": "2026-12-31T16:00:00Z",
  "generated_at": "2026-12-27T03:00:00Z",
  "currency": "CNY",
  "rows": [
    {"project_id": 7, "project_name": "team-a", "cost": "12.345678000"}
  ]
}
```

| 字段 | 类型 | 说明 |
|------|------|------|
| `scope` | string | `project` 或 `group`。 |
| `period` | string | 解析后的 `YYYY-MM` 账期。 |
| `period_start` / `period_end` | string | 业务时区自然月转 UTC 的 RFC3339 时刻；区间为半开 `[period_start, period_end)`。默认 `Asia/Shanghai` 下月初对应前一天 16:00 UTC（如示例）。 |
| `generated_at` | string | 报告生成时间（UTC，RFC3339）。 |
| `currency` | string | `settings.platform_currency`。 |
| `rows` | array | 按 `scope` 为项目行或分组行；无数据时为 `[]`，不为 `null`。 |

行结构：

- `scope=project`：`{"project_id": uint, "project_name": string, "cost": string}` —— 成本非零的
  当前 `type=project` 项目，按 `project_id` 升序；`project_name` 为项目名。普通用户不出现。
- `scope=group`：`{"group_id": uint, "group_name": string, "parent_group_id": uint, "direct_cost":
  string, "subtree_cost": string}` —— 活跃分组按先序输出（根与同级按 `group_id` 升序；悬空父
  视为根，成环时按 `group_id` 顺序兜底）。仅当直属成本或子树成本非零时输出行；`direct_cost` 为
  本组直属用量，`subtree_cost` 含全部活跃子孙。`group_id = 0`、已删除分组及不在活跃树中的
  分组成本汇总为最后一行 `group_id = 0`、`group_name = "未归属"`、`parent_group_id = 0`、
  `direct_cost = subtree_cost =` 该汇总值，仅当汇总非零时追加。

金额为**固定 9 位小数的字符串**（结算币种，如 `"3.456789000"`），不是 JSON 数字。汇总覆盖窗口内
全部用量行（含 `count_toward_quota = false` 的行，即完整账本）。

**CSV**（`text/csv; charset=utf-8`，`format=csv`）：`Content-Disposition: attachment;
filename="showback-projects-<period>.csv"`（或 `showback-groups-<period>.csv`）。每行数据重复账期、
账期起止、生成时间与币种。

- 项目表头：`period,period_start,period_end,generated_at,project_id,project_name,currency,cost`
- 分组表头：`period,period_start,period_end,generated_at,group_id,group_name,parent_group_id,currency,direct_cost,subtree_cost`

| 状态码 | 条件 |
|--------|------|
| 200 | 报告（JSON）或 CSV 附件。 |
| 400 | `scope`、`period` 或 `format` 非法（文案见上；JSON 错误体，不写 CSV 响应头）。 |
| 401 | 未认证。 |
| 403 | 角色不足（`insufficient role`）：仅系统管理员可调用本端点。 |
| 500 | 数据库错误。 |

同一报告也可通过 `aigatectl finops showback`（`--scope`、`--period`、`--format`，见
[docs/CLI.zh-CN.md](CLI.zh-CN.md)）及 WebUI 的 `/ui/finops` 访问
（见 [docs/WEBUI.zh-CN.md](WEBUI.zh-CN.md)）。

## 4. 用户面

前缀 `/api/user/*`。任意启用用户 token（`user`、`group_admin`、`project_admin` 或 `admin`）均可访问；这些路由也接受
`POST /api/auth/login` 下发的 `aigate_session` Cookie（§4.8）。`user`、`group_admin` 与 `project_admin`
角色 token 被强制作用于本人数据（其中的 `user_id` 被忽略）；`admin` 角色 token 可用
`?user_id=` 指定其他用户。

**项目工作区**：`project_admin` token 可在接受该参数的端点上附加 `?project_id=<id>`——`GET /api/user/quota`、
四个 `/api/user/usage/*` 端点（`summary`、`dashboard`、`logs`、`by-model`）、`GET/POST /api/user/keys`、`/api/user/keys/{id}` 的全部方法（含 `/rotate` 与
`/usage`）、`GET/POST /api/user/quota-requests` 以及 `GET /api/user/models`——把目标属主从调用者切换为已绑定的项目。非数字或 0 返回
`400 invalid project_id`（空值视作未提供）；调用者角色不是 `project_admin` 返回 `403 insufficient role`；
未绑定、不存在或非项目目标返回 `404 project not found`。`?project_id=` 优先于 `?user_id=`；缺省时行为不变。
`GET /api/user/me` 与 `PUT /api/user/password` 不接受该参数，始终作用于调用者。`GET /api/user/projects`（§4.9）
列出已绑定项目。

### 4.1 GET /api/user/me

返回调用者身份，含显示名、分组名（未分组或分组已删除时为空串）与邮箱（未设置时为空串）。
Cookie 认证调用还会返回 `csrf_token` 供后续写请求使用；Bearer 调用省略该字段。
只读字段 `quota_unit` 返回全局预算计量单位（`token` 或 `cost`；存量空值按 `token` 返回），
供前端规则编辑器跟随 `settings.quota_unit`。

```json
{"id": 2, "username": "alice", "display_name": "Alice", "email": "alice@example.com", "role": "user", "group_id": 1, "group_name": "team-a", "quota_unit": "token"}
```

### 4.2 GET /api/user/quota

目标用户生效规则的逐条视图（经由个人规则 → 组默认成员规则 → 全局默认规则链解析；
组默认成员规则沿活跃祖先组链向根方向取第一个已配置组，`"[]"` 表示显式不限并终止回退）；
组/成员的配额上限（`member_token_quota_cap`）解析出的规则也追加在基础规则之后。
Org 档与组共享预算不在此视图内。

目标属主默认是调用者；`admin` 可用 `?user_id=` 指定其他用户，`project_admin` 可用带绑定校验的
`?project_id=` 指定项目（§4「项目工作区」）。响应的 `user_id` 是解析后的属主（项目工作区即项目 id）。

| 字段 | 类型 | 说明 |
|------|------|------|
| `user_id` | integer | 解析后的目标用户。 |
| `usages[]` | array | 每条生效规则一项。 |
| `usages[].rule_index` | integer | 规则在解析集合中的序号。 |
| `usages[].mode` | string | `day`、`month`、`year` 或 `custom`。 |
| `usages[].limit` | integer | `-1` 表示参与窗口计算但不限用量。`unit=cost` 时是结算币种的整单位金额（上限 `9,223,372,036`，见 §3.10）。 |
| `usages[].unit` | string | `token` 或 `cost`，恒为字面量：没写 `unit` 的规则报 `token`。 |
| `usages[].used` | string | 当前窗口用量，十进制字符串（token 与 cost 统一为字符串）：`unit=token` 时为 token 数，`unit=cost` 时为平台结算币种**纳元**（1 单位 = `1e9` 纳元）。 |
| `usages[].active` | bool | 规则当前是否生效。 |
| `usages[].period_start` / `period_end` | integer \| null | 窗口起止（Unix 秒）；`end` 为 `null` 表示无终止。 |

```json
{
  "user_id": 2,
  "usages": [
    {"rule_index": 0, "mode": "day", "limit": 1000000, "unit": "token", "used": "25310",
     "active": true, "period_start": 1758038400, "period_end": 1758124800}
  ]
}
```

### 4.3 用量查询

`GET /api/user/usage/summary` 与
`GET /api/user/usage/by-model` 与管理面对应端点同源，但行级隔离：`user` / `group_admin` / `project_admin` 角色 token
无论带什么 `user_id` 过滤都只能看到自己的用量。`GET /api/user/usage/logs` 保留分页与同样的行级隔离，
但返回下方所述的服务端模型安全视图。`GET /api/user/usage/dashboard` 提供个人看板维度聚合，
采用相同的行级隔离。`admin` token 可用 `?user_id=` 指定其他用户（缺省为本人）。

`project_admin` token 可在上述四个端点附加 `?project_id=`，把用量限定到已绑定的项目（请求中的
`user_id` 被忽略）；其他角色按 §4 的 `project_id` 错误处理。

| 端点 | 说明 |
|------|------|
| `GET /api/user/usage/summary` | 参数、响应及 `group_by=date` 缺失日期补齐语义均同 `/admin/usage/summary`（`group_by`、`start`/`end`、id 过滤）。 |
| `GET /api/user/usage/dashboard` | 个人看板维度聚合，按 `agent`（缺省）/ `key` / `service_model` 分组；详见下文。 |
| `GET /api/user/usage/logs` | 只含计入配额记录的服务端模型安全视图，带 `page` / `page_size` 分页（时间倒序）；详见下文。 |
| `GET /api/user/usage/by-model` | 同 `summary`，但固定按 `model` 聚合；`group_by` 参数被忽略。 |

**个人看板（`GET /api/user/usage/dashboard`）** `group_by` 缺省 `agent`，只接受 `agent`、`key`、
`service_model`，其他值返回 `400`。过滤参数为 `start` / `end`、`user_id`、`project_id`、
`group_id`、`api_key_id` 与 `service_model_id`。`provider_model_id` 不属于本端点契约，不参与看板
过滤（非法值仍由公共用量查询解析器返回 `400`）。只统计 `count_toward_quota = true` 的明细，口径与
额度合计及用量明细一致。响应含 `group_by`、`platform_currency`、`rows` 与 `totals`；金额均为平台结算
币种纳元，以十进制字符串（`cost_platform_nanos`）序列化。每行只携带选中的维度（`agent`，或
`api_key_id`，或 `service_model_id` 与 `service_model_name`；选中的维度即使为空串或 0 也显式序列化），
以及 `request_count`、`prompt_tokens`、`completion_tokens`、`total_tokens`、`cost_platform_nanos`。
`service_model_name` 按服务端模型表解析，查不到为空串。行按 `cost_platform_nanos` 降序、同费用按
维度值升序。无匹配数据时 `rows` 为 `[]`、`totals` 全为 0。响应中绝不出现供应商模型 ID、供应商名称
或模型币种金额。

```json
{
  "group_by": "service_model",
  "platform_currency": "CNY",
  "rows": [
    {"service_model_id": 12, "service_model_name": "gpt-5", "request_count": 3,
     "prompt_tokens": 1200, "completion_tokens": 350, "total_tokens": 1550,
     "cost_platform_nanos": "1250000000"}
  ],
  "totals": {"request_count": 3, "prompt_tokens": 1200, "completion_tokens": 350,
             "total_tokens": 1550, "cost_platform_nanos": "1250000000"}
}
```

**个人用量明细（`GET /api/user/usage/logs`）** 只返回 `count_toward_quota = true` 的记录，每行恰为
17 个用户安全字段 `id`、`user_id`、`group_id`、`api_key_id`、`service_model_id`、
`service_model_name`、`agent`、`prompt_tokens`、`completion_tokens`、`total_tokens`、
`prompt_cache_read_tokens`、`prompt_cache_write_tokens`、`status_code`、`latency`、`currency`、
`cost_platform_nanos` 与 `created_at`。不再包含供应商侧字段 `provider_model_id`、`provider`、`model`、
`cost_vendor_nanos` 与 `count_toward_quota`。`service_model_name` 由 `service_model_id` 经服务端模型表
解析（查不到为空串），`agent` 按已配置的 `agent_ua_rules` 规则解析，`currency` 为当前平台结算币种。
既有过滤参数（含作为过滤参数的 `provider_model_id`）、`page` / `page_size` 分页、时间倒序与行级隔离
保持不变。`/admin/usage/logs`、`summary` 与 `by-model` 契约不变。

### 4.4 自助密钥

> **软删除**：本节资源的删除接口均为逻辑删除——行保留在库中（`deleted_at` 记删除时间），不是物理删除，可由运维恢复。

`/api/user/keys` 让用户自行签发与管理数据面密钥。四条护栏：

- **数量上限** —— `settings.user_key_limit`（默认 `5`；`0` = 不限）。超限返回
  `400 key limit reached (limit N)`。
- **模型范围** —— 新建或更新的密钥只能绑定成员有效白名单内的下游服务模型：属主的
  `users.allowed_model_ids` 与有效分组白名单（沿活跃祖先链取
  `user_groups.allowed_model_ids_cap ∩ user_groups.allowed_model_ids`）的交集。任一层为空
  表示不限制；所有层都为空时可绑定任意未删除的下游服务模型（无论是否启用）。新建密钥使用用户当前分组，
  更新密钥使用密钥自身的 `group_id` 快照。超出范围返回 `400 model not available for this user`；
  白名单存在但交集为空时返回 `400 no available models, please contact an administrator`。
  通配绑定（`service_model_id: 0`）在用户面被拒绝（`403 model not available for this user`），也不扩大范围。
- **MCP 授权范围** —— 用户面可读 `mcp_servers`（§3.3），新建或更新时也只能选「该用户名下
  已有密钥已授予的服务器与工具并集」（用户级并集，不是全站级）。超出返回
  `403 mcp server not available for this user` 或 `403 mcp tool not available for this user`；
  请求在落库前整体校验，不会留下半更新。
- **Agent 授权范围** —— `agents`（§3.3）在新建或更新时也只能选「该用户名下已有密钥已授予的
  Agent 并集」（用户级并集，不是全站级）。超出返回 `403 agent not available for this user`；
  请求在落库前整体校验，不会留下半更新。

`project_admin` 可在全部密钥端点附加 `?project_id=`，操作已绑定项目名下的密钥。此时上述每条规则都以
项目为属主：数量上限按项目名下密钥计数，模型白名单按项目所在分组与 `allowed_model_ids` 计算，新建密钥
写入项目的 `user_id` / `group_id`；其他属主的密钥仍返回 `404 key not found`。项目的 `enabled` 标志
不影响该访问。

隔离：密钥不存在**或**不属于本人一律返回 `404 key not found`，避免通过 id 探测。

方法：`POST /api/user/keys`、`GET /api/user/keys`、`GET /api/user/keys/{id}`、
`PUT /api/user/keys/{id}`、`DELETE /api/user/keys/{id}`、
`POST /api/user/keys/{id}/rotate`。

密钥对象形状与管理面一致（§3.3）。`token` 仅在创建与 rotate 时返回。

#### POST /api/user/keys

| 字段 | 类型 | 必填 | 默认值 | 说明 |
|------|------|------|--------|------|
| `name` | string | 否 | `""` | |
| `max_tokens` | integer | 否 | `0` | `<= 0` 表示不封顶。 |
| `bindings` | array | 否 | 无 | `[{service_model_id}]`；每一项都必须在成员有效白名单内（成员白名单 ∩ 分组白名单）。不接受通配 `service_model_id: 0`，返回 `403 model not available for this user`。 |
| `mcp_servers` | array | 否 | 无 | `[{server_id, allowed_tools}]`；必须在已有密钥的授权并集内，`allowed_tools` 为空表示「该服务器全部工具」，但不得绕开已收窄的工具上限。 |
| `agents` | array | 否 | 无 | `[{agent_id}]`；必须在已有密钥已授予的 Agent 并集内。 |

`token_quota_rules`（密钥级配额）在用户面**只读**：接口会返回该字段，但用户面的写入会被忽略（仅管理员可配置密钥级配额）。

```bash
curl -X POST http://127.0.0.1:8080/api/user/keys \
  -H "Authorization: Bearer <USER_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"name": "my-key", "max_tokens": 4096,
       "bindings": [{"service_model_id": 1}]}'
```

响应 `201 Created` —— 带一次性 `token` 的密钥对象。

| 状态码 | 条件 |
|--------|------|
| 201 | 已创建。 |
| 400 | JSON 非法；已达数量上限；模型超出允许范围；无可绑定模型；绑定集合非法。 |
| 403 | `mcp_servers` / `agents` 超出用户级授权并集；`bindings` 含 `service_model_id: 0`（`model not available for this user`）。 |
| 404 | 目标用户不存在。 |

#### GET /api/user/keys

```json
{"keys": [ /* 密钥对象，不含 token */ ]}
```

#### GET /api/user/keys/{id}

响应 `200 OK` —— 单个密钥对象（无 `token`）；不存在或非本人时 `404 key not found`。

#### PUT /api/user/keys/{id}

局部更新。

| 字段 | 类型 | 说明 |
|------|------|------|
| `name` | string | |
| `max_tokens` | integer | |
| `enabled` | bool | |
| `bindings` | array | 出现时整体替换绑定，并重新按模型范围校验；不接受通配 `service_model_id: 0`（`403 model not available for this user`）。 |
| `mcp_servers` | array | 出现时整体替换 MCP 服务器授权，并重新按用户级并集校验；`[]` 清空。 |
| `agents` | array | 出现时整体替换 Agent 授权，并重新按用户级并集校验；`[]` 清空。 |

#### DELETE /api/user/keys/{id}

响应 `200 OK`：

```json
{"ok": true}
```

#### POST /api/user/keys/{id}/rotate

换发新的 `sk-ag-` 凭据，旧凭据立即失效。响应 `200 OK` —— 带一次性 `token` 的密钥对象。

#### GET /api/user/keys/{id}/usage

单个密钥的按日用量趋势（与 `/api/user/usage/summary` 同一套日聚合）。`user` / `group_admin` / `project_admin` 角色 token 只能查询自己名下的密钥（其余返回 `404 key not found`）；`project_admin` 携带 `?project_id=` 时可查询已绑定项目名下的密钥；`admin` 可用 `?user_id=` 查询任意密钥。

| 参数 | 类型 | 说明 |
|------|------|------|
| `start` / `end` | string | `YYYY-MM-DD`（业务时区，含首含尾）；两者都不传时默认**最近 30 天**。 |

```json
{
  "key_id": 3,
  "group_by": "date",
  "start": "2026-09-03",
  "end": "2026-10-02",
  "rows": [
    {"date": "2026-10-02T00:00:00Z", "prompt_tokens": 120, "completion_tokens": 40,
     "total_tokens": 160, "prompt_cache_read_tokens": 0, "prompt_cache_write_tokens": 0,
     "request_count": 1}
  ]
}
```

### 4.5 GET /api/user/models

返回当前用户可绑定的已启用下游服务模型：所在分组的有效白名单与成员 `allowed_model_ids`
的交集；两者均未配置白名单时返回全部已启用的下游服务模型。`project_admin` token 可附加
`?project_id=`，改为按已绑定项目（其分组与 `allowed_model_ids`）计算候选；其他角色按 §4 的
`project_id` 错误处理。除该参数外始终以当前身份为准（没有 `user_id` 参数）。

```json
{"service_models": [{"id": 1, "name": "gpt-4o"}]}
```

无可绑定模型时返回空数组；未认证返回 `401`。

### 4.6 PUT /api/user/password

修改当前用户密码。请求体：`{"current_password": "...", "new_password": "..."}`。新密码须为
8–128 字节且与当前密码不同。响应 `200 {"ok": true}`。

Cookie 认证调用保留当前会话并吊销该用户其它会话；Bearer 调用吊销该用户全部会话。密码与哈希
不会出现在响应中。Cookie 认证调用须携带 `X-CSRF-Token`。

| 状态码 | 条件 |
|--------|------|
| 400 | 当前密码缺失或不匹配（`invalid current password`）；新密码长度不合规（`password must be 8-128 bytes`）；新旧密码相同（`new password must differ from current password`）。 |
| 401 | 未认证。 |
| 403 | Cookie 认证请求缺少或不匹配 `X-CSRF-Token`（`invalid csrf token`）。 |

### 4.7 访问 token

用户访问 token（`gk-…`）用于管理面与用户面鉴权（§1）。token 属于本人，由本人在用户面管理；管理员无法读取或 rotate 其他用户的 token。

方法：`GET /api/user/token`、`POST /api/user/token`。

#### GET /api/user/token

返回当前用户是否已生成访问 token，响应 `200 OK`：

```json
{"has_token": true}
```

始终不返回明文或前缀。未认证返回 `401`；内部错误返回 `500`（`internal server error`）。

#### POST /api/user/token

为当前用户生成新的访问 token 并立即失效旧 token；重复调用等价于 rotate。明文只在本次响应中出现：

```json
{"token": "gk-…"}
```

Cookie 认证调用须携带 `X-CSRF-Token`。未认证返回 `401`；CSRF token 缺失或错误返回 `403`（`invalid csrf token`）；rotate 时数据库出错返回 `500`（`internal server error`）。

### 4.8 网页登录与会话

浏览器客户端使用会话 Cookie 而非 Bearer token 认证。`POST /api/auth/login` 为公开接口；
下发的 `aigate_session` Cookie 为 HttpOnly，`Path=/`、`SameSite=Lax`，有效期 24 小时，请求为
TLS 或携带 `X-Forwarded-Proto: https` 时附加 `Secure`。该 Cookie 仅被 `/api/user/*` 与
`/admin/*` 接受；数据面、MCP 与 A2A 路由仍只接受 API key。请求携带 `Authorization` 头时只按
Bearer 认证。

#### POST /api/auth/login

请求体 `{"identifier": "alice", "password": "..."}`，`identifier` 可为用户名或邮箱；兼容字段
`username`、`email` 在 `identifier` 为空时依次生效。邮箱先 trim 再小写后匹配，用户名不区分大小写。
账号不存在、未设密码、密码错误、账号被禁用统一返回 `401 invalid username or password`。登录按
IP（60 次/分钟）与 IP + 登录标识（10 次/分钟）限流，超限返回 `429 too many login attempts` 并带
`Retry-After` 头。成功后：

- `200` 响应体：`{"user": {"id": 2, "username": "alice", "display_name": "Alice", "email": "alice@example.com", "role": "user"}, "csrf_token": "..."}`。
- 响应头：`Set-Cookie: aigate_session=…`。

#### POST /api/auth/logout

吊销 `aigate_session` Cookie 对应的会话并清除 Cookie。该接口幂等：Cookie 缺失或已失效仍返回
`200 {"ok": true}`。合法会话须携带匹配的 `X-CSRF-Token`，否则返回 `403 invalid csrf token`。

### 4.9 GET /api/user/projects

调用者角色为 `project_admin` 时返回其被绑定的项目列表（按项目 id 升序），其他角色返回空列表。
调用者只能看到自己的绑定；项目行已删除或不是 `type=project` 行的悬空绑定会被跳过。没有查询参数。
每个元素是项目的只读字段（字段含义同 §3.4 的项目对象，另有 `group_name`）：

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | integer | 项目 id（即项目名下密钥的 `user_id`）。 |
| `name` | string | 项目名称。 |
| `group_id` | integer | 未分组时为 `0`。 |
| `group_name` | string | 分组名；未分组或分组已删除时为空串。 |
| `enabled` | bool | 项目是否启用。 |
| `token_quota_rules` | string | 项目级预算规则 JSON；`""` 表示未配置。 |
| `rpm_limit` / `tpm_limit` | integer | 项目整体速率上限（`0` = 不限）。 |
| `max_parallel_requests` | integer | 项目整体并发上限（`0` = 不限）。 |
| `allowed_model_ids` | integer[] | 下游服务模型白名单；`[]` = 不额外限制。 |
| `created_at` / `updated_at` | string | RFC 3339 时间戳。 |

```json
{"projects": [{"id": 7, "name": "team-a", "group_id": 2, "group_name": "dept-a", "enabled": true,
  "token_quota_rules": "", "rpm_limit": 0, "tpm_limit": 0, "max_parallel_requests": 0,
  "allowed_model_ids": [1], "created_at": "2026-12-25T00:00:00Z", "updated_at": "2026-12-25T00:00:00Z"}]}
```

### 4.10 提额申请

成员可为自己或已绑定 `?project_id=` 的项目（`project_admin`）申请追加当月配额、查看申请列表，
并撤回本人仍为 pending 的申请。申请按月生效：只有所属业务月为当前月且仍为 pending 的申请可被同意、拒绝或撤回；
跨月仍为 pending 的申请报告为 `expired`（对象与审批规则见 §3.18）。

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/user/quota-requests` | 列出目标全部申请单及当月可提额资格 |
| POST | `/api/user/quota-requests` | 提交本月提额申请（201） |
| POST | `/api/user/quota-requests/{id}/withdraw` | 撤回本人的 pending 申请 |

GET 的目标解析同 §4.2（`admin` 可传 `?user_id=`，`project_admin` 可传已绑定的 `?project_id=`，
其他角色作用于本人）。创建只接受 `?project_id=` 并忽略 `user_id`：成员不能代他人提交。

GET 响应示例：

```json
{"requests": [{"id": 1, "target_user_id": 2, "target_type": "user", "target_name": "alice",
  "requester_user_id": 2, "requester_name": "alice", "month": "2026-12", "unit": "cost",
  "amount": 50, "reason": "Launch week traffic", "status": "pending",
  "routed_group_id": 3, "routed_group_name": "dept-a", "approver_user_id": 0,
  "approver_name": "", "approver_note": "", "created_at": "2026-12-25T00:00:00Z",
  "decided_at": null}],
 "monthly_increase": {"eligible": true, "unit": "cost", "limit": 150, "approved_amount": 50},
 "platform_currency": "CNY"}
```

`requests` 恒为数组。`monthly_increase` 描述目标当前业务月的资格且始终存在；`eligible` 为 `false`
时返回 `unit: ""`、`limit: 0`、`approved_amount: 0`：

| 字段 | 类型 | 说明 |
|------|------|------|
| `eligible` | bool | 月度规则是否存在且不为不限（无月度规则或规则为 `-1` 时为 `false`）。 |
| `unit` | string | 月度规则的 `token` 或 `cost`；`eligible=false` 时为空串。 |
| `limit` | integer | 基础月度上限加上 `approved_amount`（当前有效上限）；不可提额时为 `0`。 |
| `approved_amount` | integer | 该目标本月同单位已通过的提额额度合计；不可提额时为 `0`。 |

创建请求体：`{"amount": 50, "reason": "Launch week traffic"}`。

| 字段 | 类型 | 说明 |
|------|------|------|
| `amount` | integer（仅接受 JSON 整数） | 必填；正整数，且不超过当前可追加上限。 |
| `reason` | string | 去首尾空白后必填；最多 500 rune。 |

创建校验顺序：目标 → 请求体 → 月度规则（`target has no monthly quota rule` /
`monthly quota is unlimited`）→ `amount`（`amount must be positive` /
`amount exceeds maximum allowed limit`）→ `reason`（`reason is required` /
`reason is too long`）→ 同目标同月唯一 pending。成功返回 `201` 与新建的 `QuotaRequest`；其
`routed_group_id` 取目标分组链上最近的、绑定了申请人以外可用分组管理员的分组（没有则为 `0`）。

撤回仅允许申请人本人：申请不存在或非本人提交都返回 `404 quota request not found`；调用者当前
不再能访问目标（例如项目管理员已失绑）仍可撤回。只有本月 pending 的申请可撤回；成功返回 `200`
与状态为 `withdrawn` 的 `QuotaRequest`。

错误：

| 状态码 | 文案 | 触发条件 |
|--------|------|----------|
| 400 | `invalid project_id` / `403 insufficient role` / `404 project not found` | 项目选择器错误（见上文「项目工作区」）。 |
| 400 | `invalid json body: ...` | 创建请求体非法 JSON，或 `amount` 不是整数。 |
| 400 | `target has no monthly quota rule` | 创建：目标基础规则链没有月度规则。 |
| 400 | `monthly quota is unlimited` | 创建：月度规则限额为 `-1`。 |
| 400 | `amount must be positive` | 创建：`amount <= 0`。 |
| 400 | `amount exceeds maximum allowed limit` | 创建：`amount` 不满足当前限额与单位上限。 |
| 400 | `reason is required` / `reason is too long` | 创建：去空白后的原因为空或超过 500 rune。 |
| 409 | `a pending quota request already exists for this target this month` | 创建：该目标本月已有 pending 申请。 |
| 400 | `invalid quota request id` | 撤回：路径 `id` 不是正整数。 |
| 404 | `quota request not found` | 撤回：不存在或由他人提交。 |
| 409 | `quota request is no longer pending` | 撤回：库内状态已非 pending（或并发下已被决定）。 |
| 409 | `quota request expired` | 撤回：pending 申请属于上一个月。 |

### 4.11 通知

每个用户只能读取自己的通知；不提供管理员读取或管理他人通知的接口。调用者身份始终生效——
任何通知端点都不接受 `user_id` 或 `project_id` 选择器；标记已读以 `(id, user_id)` 联合约束：他人的通知与
不存在的通知统一返回 `404 notification not found`，不泄露存在性。Cookie 会话认证的写操作需要
`X-CSRF-Token`。

通知行独立于邮件存在。配置了 SMTP（见 §3.7）且收件人有有效账号邮箱时，同一条通知会同时镜像
发邮件：投递异步且带重试，发送失败不会删除或阻塞站内通知。未配置完整 SMTP，或收件人无有效
邮箱时，站内通知照常创建与使用，只是不发邮件。邮件状态仅内部记录，不经这些端点暴露。

通知对象：

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | integer | 通知 ID。 |
| `type` | string | 与事件类型同形的类型，如 `alert.triggered`、`alert.resolved`、`quota_request.submitted`。 |
| `title` | string | 标题。 |
| `body` | string | 纯文本正文（服务端生成的文案按原样展示）。 |
| `link` | string | 站内相对跳转路径（以单个 `/` 开头，不允许 `//`）；`""` 表示无链接。 |
| `read_at` | string 或 `null` | 已读时间（RFC 3339）；未读为 `null`。 |
| `created_at` | string | 创建时间（RFC 3339，UTC）。 |

#### GET /api/user/notifications

查询参数：`status` —— `all`（默认）或 `unread`；其他值返回 `400 invalid status`。分页沿用
统一约定：`page`（默认 1）与 `page_size`（默认 50，上限 500），非法值返回 `400`。结果按
`created_at` 倒序、`id` 倒序（新在前）。`total` 按 `status` 过滤后计数，`unread_count` 始终为本人未读总数
（与 `status` 无关，供页面与角标使用）。空列表时 `notifications` 为 `[]`（非 `null`）。
`400`、`401`、`500`。

```json
{
  "notifications": [
    {
      "id": 12,
      "type": "alert.triggered",
      "title": "告警触发：5xx 错误率",
      "body": "规则 5xx 错误率（error_rate）命中：当前值 3.50%，阈值 2.00%，窗口 5m，模型：全部模型",
      "link": "",
      "read_at": null,
      "created_at": "2026-12-25T02:00:00Z"
    }
  ],
  "total": 23,
  "unread_count": 3,
  "page": 1,
  "page_size": 50
}
```

#### POST /api/user/notifications/{id}/read

把本人的一条通知标记为已读并返回该通知；对已读通知重复调用幂等，返回同一对象。路径 id 非法
→ `400 invalid notification id`；不存在或非本人 → `404 notification not found`。Cookie 会话
认证调用需要 `X-CSRF-Token`（`403 invalid csrf token`）。

#### POST /api/user/notifications/read-all

把本人全部未读通知标记为已读并返回受影响数量：

```json
{"updated": 3}
```

没有未读时返回 `{"updated": 0}`。不写审计。Cookie 会话认证调用需要 `X-CSRF-Token`
（`403 invalid csrf token`）。

## 5. MCP 面

MCP 面把管理面登记的上游 MCP 服务器聚合成带鉴权、密钥级授权与工具调用审计的下游
MCP 端点。路由始终注册；未登记任何上游服务器时列表为空。接入方式、三张表与保留期见
[docs/deploy.zh-CN.md](deploy.zh-CN.md)，能力说明、客户端接入示例与授权语义见
[docs/mcp.zh-CN.md](mcp.zh-CN.md)。

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/mcp` | 聚合端点，Streamable HTTP JSON-RPC |
| GET | `/mcp` | 聚合端点的 SSE 流 |
| DELETE | `/mcp` | 结束会话 |
| GET | `/mcp/enabled` | 开关探测，免鉴权，只回 `{"enabled": true}` |
| POST | `/mcp/{name}` | 单服务器端点（Streamable HTTP JSON-RPC） |
| GET | `/mcp/{name}` | 单服务器端点的 SSE 流 |
| DELETE | `/mcp/{name}` | 结束会话 |
| GET | `/mcp/sse` | 旧版 SSE：建流 |
| POST | `/mcp/sse` | 旧版 SSE：消息回传（带 `?sessionid=`） |

静态路由比 `/mcp/{name}` 优先：`/mcp/enabled`、`/mcp/sse` 都命中自己的 handler；
`/mcp/a/b` 为 404。`GET /mcp/enabled` 只能返回布尔开关，不返回目录或授权信息。
`/mcp/sse/messages` **不注册**：旧版 SSE 的 `endpoint` 事件直接给出带 `?sessionid=` 的
回传 URL，客户端按该 URL POST 即可。

### 鉴权与授权

- 每个 MCP HTTP 请求（含带 session id 的 GET/POST/DELETE）都重新鉴权一次。取 token 时
  `x-api-key` 优先，回落 `Authorization: Bearer`；两者都是数据面密钥 `sk-ag-…`。
  缺失返回 `401 missing API key`，密钥不存在/禁用/过期，或其属主用户不存在/禁用返回
  `401 invalid API key`（不可区分），过期密钥同样发出一次 `key.expired` 事件。
- 准入后按 `api_key_mcp_servers` 计算本次可访问的服务器集合；停用/删除的服务器不在注册表内，
  不会被凭空造出来。聚合端点可用 `?servers=a,b` 或 `x-mcp-servers: a,b`（查询参数优先）
  **收窄**范围，绝不能扩大；`/mcp/{name}` 要求该 name 在授权集合内，否则
  `403 MCP server is not available to this key`。
  该收窄在每个走 `sk-ag-` 鉴权的 Streamable HTTP 请求上逐次重算（含带会话 id 的 GET/DELETE）。
  旧版 `/mcp/sse` 是例外：服务器集合在建流 GET 时确定，之后逐请求与当前授权求交，SSE POST
  不接受这两个参数；收窄也不作用于单服务器端点 `/mcp/{name}`。
- 密钥级 `allowed_tools` 再收窄工具：`[]` 表示该服务器全部工具。服务器级
  `tool_denylist` 优先于 `tool_allowlist`，两者对所有密钥生效，不能被密钥授权绕过。
- 会话与建连时的密钥绑定：旧版 SSE 用别人 `sessionid` POST 返回 `401`；Streamable HTTP
  复用别人的 `Mcp-Session-Id` 返回 `403 session does not belong to this key`，都不得复用
  别人的工具范围。

工具名 = `{prefix}-{tool}`，`prefix` 取服务器 `alias`（空则 `name`），工具目录默认缓存 60 秒（上游 TTL 提示更短时取更短者）并在
管理面写操作后失效。`tools/list` 只列该密钥可见的工具；`tools/call` 传未授权工具名返回
JSON-RPC `-32602`，上游不可用/超时/凭据停用返回 `-32603`（不回落到其他凭据）。工具目录总数
超过 2000 时截断并在 `_meta["aigate/truncated"]` 标记。

每个请求生成一个 32 位十六进制 `X-AIGate-Request-Id` 响应头，与 `mcp_tool_calls.request_id`
对账。审计表只记元数据（会话 id、密钥/用户/分组 id、服务器、工具名、请求/响应字节数、
`is_error`、`error_kind`、`latency_ms`），**不记工具调用正文，也不记任何凭据明文**；
`error_kind` 是封闭枚举：`""`、`upstream_timeout`、`upstream_unreachable`、`upstream_error`、
`invalid_arguments`、`tool_not_found`、`forbidden`。写入异步、队列满即丢弃计数，绝不阻塞
MCP 请求；保留期由 `-mcp-call-retention-days`（默认 30，`0` = 永久保留）控制。

## 6. 健康检查

### GET /healthz

无需鉴权。

响应 `200 OK`：

```json
{"status": "ok"}
```

## 7. 构建信息

### GET /version

无需鉴权。返回当前运行二进制的构建与启动身份，以及本实例开启的可选功能开关，供运维核对一次部署实际服务的是哪份代码、哪个 commit，并供 WebUI 隐藏未启用的功能入口。
响应不含任何配置值、依赖或内部端点清单信息。

响应 `200 OK`：

```json
{
  "version": "v0.1.0",
  "commit": "b5744933e2f316b6d50f780ed7f7c7fb1cb87dcc",
  "build_time": "2026-11-23T03:49:23Z",
  "dirty": true,
  "go_version": "go1.27.5",
  "started_at": "2026-11-23T05:56:29Z",
  "features": {
    "request_logs": true
  }
}
```

未启用请求日志插件时，`features` 为 `{"request_logs": false}`。

| 字段 | 含义 |
|------|------|
| `version` | 构建期注入的字符串（`-ldflags`），未注入时回落到编译内置默认值。`make build` 注入的是 `git describe --tags --always --dirty`（例如 `v0.1.0-59-g6d75021-dirty`），**不是**严格 SemVer，不要按 SemVer 解析。 |
| `commit` | 完整 git commit；优先取注入值，其次取 Go 工具链写入的 VCS 元数据，都没有时为 `unknown`。 |
| `build_time` | 构建（即 commit）时间，RFC3339 UTC；不可得时为 `unknown`。 |
| `dirty` | 构建时工作区是否有未提交改动；为 `true` 说明该二进制不对应任何 git commit。只对直接在工作区构建出的二进制有意义：Docker 与 CI 构建复制的是干净树，恒为 `false`。 |
| `go_version` | 编译所用的 Go 工具链版本。 |
| `started_at` | 进程启动时间，RFC3339 UTC；未记录时为 `unknown`。 |
| `features` | 本实例可选功能开关对象。 |
| `features.request_logs` | 请求日志插件是否启用（`-request-log` 非 `none`、`/admin/request-logs` 路由已注册时为 `true`，否则为 `false`）。WebUI 据此隐藏请求日志入口，直接打开 `/ui/request-logs` 时显示未启用提示。 |

## 8. Prometheus 指标

### GET /metrics

**鉴权。** 默认经 `auth.RequireAdmin` 要求 admin 访问 token
（`Authorization: Bearer <gk-…>`），缺失或非法时返回 401 与统一的 `ErrorResponse`。
`-metrics-public=true` / `AIGATE_METRICS_PUBLIC=true` 显式放开为免鉴权，供内网 scrape；
此时应只监听内网地址或由 ingress 限制来源（见 `deploy.md`）。`aigatectl metrics`
携带 admin token 请求该端点，并把响应体原样写到 stdout。

**Content-Type。** Prometheus 文本格式（`text/plain; version=0.0.4; charset=utf-8`），
同时注册 Go runtime 与 process collector；未开启 OpenMetrics 变体，不按 `Accept` 协商，
没有 JSON 响应体。

**口径。** 只暴露**本实例**的指标，集群级聚合由 Prometheus 侧按实例求和完成
（示例见 `prometheus-alert-rules.yaml`）。标签只保留低基数维度（`endpoint`、`model`、
`provider_model`、`status_code`、`outcome`、`kind`、`rule`），不含凭据、token、请求 ID、
用户标识与上游地址；标签值由 exposition 库转义，按标签维度取值上限 1000，
超限归入 `overflow` 序列。

| 指标 | 类型 | 标签 | 含义 |
|------|------|------|------|
| `aigate_requests_total` | counter | `endpoint`、`status_code` | 推理入口请求数，按客户端可见状态码分类。 |
| `aigate_request_duration_seconds` | histogram | `endpoint` | 请求墙钟耗时；流式即整条 SSE 生命周期。 |
| `aigate_inflight_requests` | gauge | `endpoint` | 当前在途请求数。 |
| `aigate_tokens_total` | counter | `endpoint`、`model`、`kind` | token 计数；`kind` 为 `input` 或 `output`。 |
| `aigate_cost_nanos_total` | counter | `endpoint`、`model` | 站点唯一结算币种的纳元金额计数（不带币种标签）。 |
| `aigate_upstream_requests_total` | counter | `provider_model`、`outcome` | 上游尝试数；`outcome` 为 `success`、`failure` 或 `neutral`。 |
| `aigate_upstream_duration_seconds` | histogram | `provider_model`、`kind` | 上游尝试延迟；`kind` 为 `ttft` 或 `total`。 |
| `aigate_alert_state` | gauge | `rule` | 内置阈值规则处于告警态为 1，恢复后为 0。 |
| `aigate_alerts_triggered_total` | counter | `rule` | 内置告警触发次数的单调计数。 |

`endpoint` 是推理入口的有限枚举（`/v1/chat/completions`、`/v1/messages`、
`/v1/responses`、`/v1/embeddings`、`/v1/rerank`、`/v1/images/generations`、
`/v1/decisions`、`/v1/systemone`），不含 `/v1/models` 与 Responses 生命周期路由。
`model` 为下游对外服务模型名（与 `request.completed` 的 `model` 同口径），
`provider_model` 为上游展示名。重试/回退会产生多次 `aigate_upstream_requests_total`
增长，但 `aigate_requests_total` 只增长一次。

响应示例（节选）：

```text
# HELP aigate_requests_total 按客户端可见状态码统计的推理入口请求数。
# TYPE aigate_requests_total counter
aigate_requests_total{endpoint="/v1/chat/completions",status_code="200"} 42
# HELP aigate_alert_state 内置阈值规则状态（0/1）。
# TYPE aigate_alert_state gauge
aigate_alert_state{rule="error_rate"} 0
```

### 告警事件

内置阈值评估（`-alert-config` / `-alert-config-file` 配置）复用既有带签名的 webhook
事件出口，新增两种事件类型：`alert.triggered`（规则条件命中、状态机进入 active）与
`alert.resolved`（条件恢复）。`data` 载荷只含结构化字段。告警只按全站 5m 窗口评估，
带 `model` / `provider_model` 的规则在启动期被拒绝，因此 `model` 字段本期恒为空：

| 字段 | 含义 |
|------|------|
| `rule` | 告警配置里的规则名。 |
| `kind` | `error_rate`、`slow_request`、`latency` 或 `upstream_failure_rate`。 |
| `value` | 与阈值比较的实测值。 |
| `threshold` | 规则配置的阈值。 |
| `window` | 评估窗口（`slow_request` 按单次请求即时判定，无窗口）。 |
| `model` | 本期恒为空，不支持按模型过滤。 |
| `instance` | 发出事件的进程稳定标识。 |
| `triggered_at` | 触发时间，RFC3339。 |

载荷不含请求内容、凭据、token、客户数据与上游地址。可用 `/admin/webhooks` 的
`event_types` 精确订阅，并在 `/admin/webhooks/{id}/deliveries` 查投递记录；签名与
「至少一次」投递语义同 §9「webhook 事件交付」。触发时 `aigate_alert_state{rule}`
翻转为 1，`aigate_alerts_triggered_total{rule}` 递增。

成本告警（§3.19）复用这两种事件类型，`kind` 为 `cost_burn_rate` 或 `cost_spike`，载荷字段
（作用域、金额、窗口）不同，逐字段见该节；上述指标只针对内置阈值规则生效。

## 9. 附录

### 状态码汇总

| 状态码 | 出现位置 | 含义 |
|--------|----------|------|
| 200 | 全部层面 | 成功；`DELETE` 返回 `{"ok": true}`。 |
| 201 | 管理面写接口（models、credentials、keys、users、groups、webhooks、mcp servers、Agents）与用户面密钥创建 | 资源已创建。 |
| 400 | 全部层面 | 请求体格式错误、路径 id 非法，或字段/业务校验失败。 |
| 401 | 全部层面 | 凭据缺失、格式错误、不存在或已禁用。 |
| 403 | 管理面 / 用户面 / MCP 面 / A2A 面 | 管理面：凭据有效但角色不是 `admin`；用户面：`mcp_servers` / `agents` 超出用户级授权并集；MCP 面：服务器未授权或会话不属于该密钥；A2A 面：密钥未被授予该 Agent。 |
| 404 | 管理面 / 用户面 | 目标资源不存在（或不属于本人）。 |
| 409 | 管理面 | 凭据仍被模型、MCP 服务器或 Agent 引用，无法删除；MCP 服务器名称/前缀重复；Agent 名称重复；同一 `effective_at` 的价目或汇率已存在。 |
| 429 / 403 | 数据面 | 配额超限；确切状态码由 `-quota-exceeded-status` 决定（默认 `429`），并带 `Retry-After` 头。响应体带 `unit`（`token` / `cost`），金额规则另带 `currency`（§3.10）。 |
| 429 | 数据面 | 限流或并发超限（`/v1/chat/completions`、`/v1/messages`、`/v1/responses`、`/v1/embeddings`、`/v1/images/generations`、`/v1/rerank` 六个入口）；**恒为** `429`，与 `-quota-exceeded-status` 无关，带 `Retry-After`（秒，≥ 1；并发拒绝为 1）。`/v1/responses` 用官方 Responses 错误体，chat 用 OpenAI 风格错误体，`/v1/messages` 用 Anthropic `rate_limit_error` 信封（§2「429 限流」）。 |
| 500 | 全部层面 | 内部错误。 |
| 503 | 数据面 / 护栏测试接口 | `fail_closed` 护栏失败（`guardrail_unavailable`），或护栏引擎不可用。 |
| 502 | 数据面 / 管理面 | 数据面：上游连接失败，或上游响应无法转换。管理面：Agent 卡片的发现或刷新失败。 |

### 鉴权失败语义：401 vs 403

| 条件 | 状态码 | `message` |
|------|--------|-----------|
| 头缺失、非 `Bearer …`，或 token 不存在 | 401 | `missing or invalid bearer token` |
| token 有效但用户被禁用 | 401 | `user is disabled` |
| token 有效、用户启用，但角色不允许 | 403 | `insufficient role` |

数据面上，未携带凭据返回 `401 missing API key`；「密钥不存在」「密钥被禁用」与
「密钥所属用户被禁用或不存在」不可区分，均返回 `401 invalid API key`。在 `/v1/messages`
上，同类情形返回 `401` 且 `error.type = authentication_error`。

MCP 面沿用 `401 missing API key` / `401 invalid API key`，并增加
`403 MCP server is not available to this key` 与 `403 session does not belong to this key`；
用户面越权自授 MCP 服务器/工具返回 `403 mcp server not available for this user` /
`403 mcp tool not available for this user`。MCP 会话内发生的工具错误走 JSON-RPC 错误码
（`-32602` / `-32603`），不是 HTTP 状态码。

A2A 面沿用 `401 missing API key` / `401 invalid API key`（401 带 `WWW-Authenticate: Bearer`）；
Agent 未登记或已停用返回 `404 agent not found`，密钥未被授予该 Agent 返回
`403 agent is not available to this key`；用户面越权自授 Agent 返回
`403 agent not available for this user`。`POST /a2a/{name}` 的这些错误用 JSON-RPC 错误对象
承载（`error.code = -32010`），卡片发现端点仍用统一错误结构；`A2A-Version` 与接口声明不符
返回 `400` 与 `error.code = -32009`（`VersionNotSupportedError`）。

### webhook 事件交付

**信封。** 每次投递向订阅 URL `POST` 一个 JSON body：

```json
{
  "id": "11",
  "type": "quota.exceeded",
  "created_at": "2026-09-01T16:00:00Z",
  "data": { }
}
```

`id` 即投递 ID（与 `/admin/webhooks/{id}/deliveries` 的行 id 一致）；`created_at` 为 UTC。

**请求头。**

| 头 | 值 |
|----|----|
| `Content-Type` | `application/json` |
| `X-Gateway-Event` | 事件类型（如 `request.completed`） |
| `X-Gateway-Delivery` | 投递 ID |
| `X-Gateway-Signature` | `sha256=<hex(hmac-sha256(secret, 原始 body))>` |

校验签名：用订阅 secret 对**原始请求 body** 计算 HMAC-SHA256 并 hex 编码，与 `sha256=`
之后的值比较。

**投递语义。**

- 投递异步、由单 consumer 串行处理，绝不阻塞数据面。
- 单次尝试超时 **10 秒**；非 2xx 响应或网络错误都会触发重试。
- **至多 3 次尝试**；第 2、3 次尝试前分别等待 **1s** 与 **5s**。
- 每次尝试都更新投递记录（`attempts`、`last_status`、`last_error`），最终落终态
  `success` 或 `failed`。
- 事件队列（`-webhook-buffer`，默认 `256`）有界：队满时新事件被丢弃并计数
  （`webhook_dropped`），而非阻塞调用方。
- 重试复用同一投递 ID，因此接收端可能多次收到同一事件。请按**至少一次**语义处理，并用
  `X-Gateway-Delivery` 去重。最后一次尝试失败后事件不再重发。

**事件类型与 `data` 字段。**

| `type` | 触发时机 | `data` 字段 |
|--------|----------|-------------|
| `request.completed` | 一次数据面转发（含流式）完成。 | `api_key_id`、`user_id`、`group_id`、`model`、`provider`、`status_code`、`latency_ms`、`usage`（`prompt_tokens`、`completion_tokens`、`total_tokens`、`prompt_cache_read_tokens`、`prompt_cache_write_tokens`） |
| `quota.exceeded` | 请求因配额校验被拒绝。 | `api_key_id`、`user_id`、`group_id`、`model`、`kind`（`global` / `group` / `model` / `user` / `key`）、`limit`、`used`（`unit=cost` 的规则为平台结算币种纳元，token 规则为 token 数；`limit` 为规则配置值） |
| `quota.soft_exceeded` | 请求通过所有硬配额校验，但某条生效规则的窗口用量达到其 `soft_limit`；同一规则同一窗口至多发送一次。 | `api_key_id`、`scope`（`global` / `group` / `user` / `key`）、`scope_id`、`rule_index`、`mode`、`unit`、`used`、`soft_limit`、`limit`、`window_start`、`window_end`（开放窗口时省略） |
| `key.disabled` | 管理员禁用或删除密钥。 | `key_id`、`name`、`user_id`、`reason`（`disabled` / `deleted`） |
| `key.expired` | 密钥在 `expires_at` 之后被使用（首次拒绝时发出，同一有效期内只发一次）。 | `key_id`、`name`、`user_id` |
| `guardrail.blocked` | `pre_call` 或 `post_call` 护栏拒绝内容。 | `request_id`、`guardrail`、`kind`、`stage`、`model`、`categories` |
| `guardrail.flagged` | 护栏命中但只记录（`log` / `flag`）。 | `request_id`、`guardrail`、`kind`、`stage`、`model`、`categories` |
| `guardrail.error` | 护栏自身失败（含 `fail_closed` 不可用）。 | `request_id`、`guardrail`、`kind`、`stage`、`model`、`categories`、`error_type` |
| `alert.triggered` | 内置阈值规则条件命中（§8），或成本燃烧率/突增告警触发（§3.19）。 | 阈值规则：`rule`、`kind`、`value`、`threshold`、`window`、`model`、`instance`、`triggered_at`；成本告警：§3.19 的载荷。 |
| `alert.resolved` | 已触发的内置阈值规则条件恢复（§8），或成本燃烧率/突增告警恢复（§3.19）。 | 阈值规则：`rule`、`kind`、`value`、`threshold`、`window`、`model`、`instance`、`triggered_at`；成本告警：§3.19 的载荷。 |

只有 `enabled=true` 且 `event_types` 为空或包含该类型的订阅才会收到。

### 密钥加密

网关可用 AES-256-GCM 对密钥类列做静态加密：

| 事项 | 说明 |
|------|------|
| 覆盖列 | `credentials.secrets_json`、`webhooks.secret`、`settings.smtp_password`。模型行不再自带密钥，上游密钥只存在于凭据库。 |
| 密文格式 | `enc:v2:<key-id>:<base64(nonce ‖ ciphertext)>`，`key-id` 为主密钥原始 32 字节 SHA-256 前 8 字节的 16 位小写 hex；历史 `enc:v1:` + base64(nonce ‖ ciphertext) 继续可读（不带 key id，依次按当前密钥、旧密钥尝试）；两种前缀都不带的值按明文。 |
| 主密钥 | 64 位 hex 或 base64（解码后 32 字节），经 `-master-key` / `AIGATE_MASTER_KEY` 注入。**未传 `-dev` 时必填**；缺失时拒绝启动（`master key is required unless -dev is set...`）。 |
| 未配置 | 仅 `-dev` 下允许：明文存储并在启动时输出告警；读取照常可用。 |
| 已配置 | 新增/更新值用当前密钥加密；存量明文行在迁移前保持原样。 |
| 轮换 | 配置 `-previous-master-key` / `AIGATE_PREVIOUS_MASTER_KEY`（需同时有当前主密钥且必须不同）。后台轮换把三列从 `enc:v1:` / 旧密钥 `enc:v2:` 改写为当前密钥 `enc:v2:`，输出 `migrated` / `skipped` / `unrecoverable` / `failed`（`unrecoverable` 为终态；`failed` 每分钟重试）。移除旧密钥前先清理旧 tokenvault 条目（Redis `aigate:pii:` 前缀）。 |
| 迁移 | `-migrate-encrypt` 就地加密存量明文行后退出，输出 `migrated`/`skipped`/`failed`；幂等且需主密钥。 |
| 启动自检 | 启动时输出 `security self-check` 报告（运行模式、加密与 key id、SSRF 生效值与来源、管理员引导结果、逐列 `plaintext`/`current_key`/`legacy_v1`/`unknown_key` 计数、`metrics_public`），以 `security self-check complete` 结束；明文行只告警、不阻断启动。 |

完整操作手册（含「务必备份主密钥」的告诫——主密钥丢失将使所有密文不可读，以及升级/换钥
步骤）见 [docs/deploy.zh-CN.md](deploy.zh-CN.md)。0.3.0 与 0.4.0 副本不得混跑（0.3.0 会把
`enc:v2:` 当明文）。

### 运行须知

| 事项 | 说明 |
|------|------|
| 请求日志采集 | 请求日志中间件覆盖固定 POST 路径 `/v1/chat/completions`、`/v1/messages`、`/v1/responses`、`/v1/decisions`、`/decisions`、`/v1/systemone` 与 `/systemone`；本次 `/v1/embeddings`、`/v1/images/generations` 与 `/v1/rerank` **不采集**。 |
| 回调采集 | callback 中间件只采集三个对话路径 `/v1/chat/completions`、`/v1/messages` 与 `/v1/responses`；不采集 decisions/systemone 入口，也不采集 embeddings/images/rerank。 |
| 上游 URL 拼接 | 见下方「上游 URL 拼接规则」。`url` 末尾的斜杠会被去除。 |
| SSRF 策略 | 出站请求（上游与 webhook 接收端）始终经 URL、拨号与重定向校验。私网/回环地址**默认拒绝**；以 `-allow-private-upstreams=true`（或 `AIGATE_ALLOW_PRIVATE_UPSTREAMS=true`）显式放行，或 `-dev` 下默认放行。永久拒绝集（云元数据、link-local、未指定、多播、TEST-NET）在任何配置下都拦截。 |
| 请求体大小 | 数据面默认每请求 200 MiB（可用 `-max-request-body-mb` 调整）、管理面与用户面 1 MiB；超限直接拒绝（数据面 413、管理面/用户面 400），不截断。 |
| 业务时区 | 仅影响配额窗口与用量/日期记账口径，不改变 API 响应。 |
| 用量写入 | 用量账本行在成功终态响应之前同步提交；记账失败时请求失败而不是返回成功。派生日聚合经 usage outbox 异步投影。算不出的金额仍会按零值或部分结果入账：无生效价目或计价失败时两个金额都为 0 且 `price_id = 0`（计入 `GET /admin/usage/reconciliation` 的 `ledger.unpriced_rows`）；只缺汇率时保留模型币种金额、仅平台金额为 0（该类行仍可能保留非零 `price_id`）。网关仍不承担上游账单真源职责。 |
| 投递保留 | `webhook_deliveries` 记录按 `-webhook-delivery-retention-days`（默认 `7`，`0` = 永久保留）清理：投递器启动时清理一次，此后每小时一次；没有表容量上限。 |

#### 上游 URL 拼接规则

`ai_model.protocol_type`（`up` 行的协议集合，管理 API 字段为 `protocol_types`）里的值决定 `url` 如何拼接。
三种对话协议（`openai-completions`、`openai-responses`、`anthropic-messages`）共用同一个 BaseUrl：
会先去掉 `url` 末尾的 `/`；若路径以版本段 `/v<数字>`（如 `/v1`、`/v4`）结尾，则保留该段并直接追加协议尾路径，否则先补 `/v1` 再追加。
其它协议族的拼接方式保持不变：

| `protocol_types` 中的值 | `url` 应写成 | 网关实际请求的地址 |
|--------------|--------------|--------------------|
| `openai-completions` | `<host>` 或 `<host>/v<数字>` | `<host>/v1/chat/completions` 或 `<host>/v<数字>/chat/completions` |
| `openai-responses` | `<host>` 或 `<host>/v<数字>` | `<host>/v1/responses` 或 `<host>/v<数字>/responses` |
| `anthropic-messages` | `<host>` 或 `<host>/v<数字>` | `<host>/v1/messages` 或 `<host>/v<数字>/messages` |
| `openai-decisions` | `<host>/v1` | `<url>/decisions` |
| `systemone` | `<host>/v1` | `<url>/systemone` |
| `gemini-generate-content` | `https://generativelanguage.googleapis.com/v1beta` | `<url>/models/{model}:generateContent`（流式 `<url>/models/{model}:streamGenerateContent?alt=sse`） |
| `openai-embeddings` | `<host>/v1` | `<url>/embeddings` |
| `openai-images` | `<host>/v1` | `<url>/images/generations` |
| `cohere-rerank` | `<host>/v1` | `<url>/rerank` |

三种对话协议都会去掉 `url` 末尾斜杠；路径以版本段 `/v<数字>` 结尾时直接追加协议尾路径（`/chat/completions`、`/responses`、`/messages`），否则先补 `/v1`。因此
`https://api.openai.com/v1` 与 `https://api.openai.com` 配 `openai-responses` 都请求
`https://api.openai.com/v1/responses`，`https://open.bigmodel.cn/api/paas/v4` 配 `openai-completions` 请求
`https://open.bigmodel.cn/api/paas/v4/chat/completions`。`protocol_types` 为空、含未知取值或格式非法时协议集合为空，
该行不会成为任何请求的候选；新建模型建议显式填写。

#### Gemini 上游（`gemini-generate-content`）的限制

- **只支持单候选**：`n > 1` 返回 400。
- **图片**：`image_url` 只能是 `https://` 且带文件扩展名（`.png`/`.jpg`/`.jpeg`/`.webp`/`.gif`/`.heic`/`.heif`），
  或 base64 data URI。网关**不会下载**图片，`https` URL 由 Google 抓取；
  扩展名缺失或 `http://` 直接 400。
- **思考签名**：Gemini 3.x / 2.5 的多轮工具调用依赖 `thoughtSignature`，网关把它编进
  返回的 `tool_calls[].id`（形如 `call_xxx_ts_<签名>`）。客户端回传时需原样带回 `id`。
  经 `/v1/responses` 入口时签名会降级为 Gemini 的跳过哨兵（该入口不保留 reasoning）。
- **不支持**：音频、视频、PDF 输入；`googleSearch` / `codeExecution` 等 Google 侧工具；
  Vertex AI 端点；`cachedContents` 显式缓存管理。

#### Responses 有状态能力与保留期

| 事项 | 说明 |
|------|------|
| 存储开关 | `-allow-response-storage`（`AIGATE_ALLOW_RESPONSE_STORAGE`，默认 `true`）。置 `false` 后全部请求按 `store:false` 处理，`store:true` / `previous_response_id` / `conversation` / `background` 一律 `400`。 |
| 保留期 | `-response-retention-days`（`AIGATE_RESPONSE_RETENTION_DAYS`，默认 `7`）：`response_states` 行的保留天数；`0` = 永不清理；取值须在 `0`–`36500` 之间。网关启动时清理一次，此后每小时清理一次。 |
| 后台超时 | `-response-background-timeout`（`AIGATE_RESPONSE_BACKGROUND_TIMEOUT`，默认 `30m`）：`background:true` 任务的总时长上限；须为正数。 |
| 落库内容 | 每行保存请求体改写后的 `items` 累积快照（不含 `instructions`）与响应体。**对话正文属于用户数据**，请据保留期与合规要求配置开关。 |
| 过期 | 行被清理后，其 ID 不能再作为 `previous_response_id`（`404`）；以它为最新行的 `conversation` 回退到上一行。 |

### 请求日志配置

请求日志是可替换实现的能力，**默认关闭**。核心只保留下面三项「如何把配置交给插件」
的设置；JSON 内容归实现所有（见
[docs/request-log.zh-CN.md](request-log.zh-CN.md)）。

| Flag | 环境变量 | 默认值 | 说明 |
|------|----------|--------|------|
| `-request-log` | `AIGATE_REQUEST_LOG` | `none` | 实现名：`none` / `sqlite` / `es` / `cls`；未知名字在启动阶段拒绝。 |
| `-request-log-config` | `AIGATE_REQUEST_LOG_CONFIG` | （空） | 内联 JSON 对象，原样交给实现；非空时必须是合法 JSON 对象。 |
| `-request-log-config-file` | `AIGATE_REQUEST_LOG_CONFIG_FILE` | （空） | JSON 配置文件路径，优先于 `-request-log-config`；ES/CLS 凭据建议放这里，避免出现在命令行。 |

核心存储 schema 未变，**不需要 SQL 迁移**。
