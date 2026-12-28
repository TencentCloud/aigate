# AIGate 数据库 ER 图

> 事实源：`sql/init.sql`（49 张表，与 `internal/model` 的 GORM 模型一一对应）。
> 说明：表间仅通过逻辑外键（`*_id` 列）关联，**未建立物理 FOREIGN KEY 约束**；下表用中文注释标注字段含义。
> 软删除：16 张配置实体表带 `deleted_at` 列，零值哨兵 `1970-01-01 00:00:00.000` 表示「未删除」；其中带唯一键的表多数把 `deleted_at` 纳入唯一键，使软删后可同名重建（`user_groups`、`credentials`、`webhooks` 没有唯一键）。`users.active_username_key` 与 `ai_model.active_name_key` 为生成列唯一键，仅活跃普通用户（用户名非空）/ 活跃 down 行分别取小写用户名 / 归一化模型名，其余行为 `NULL`，同样不阻塞软删后重建。

## 用户与密钥

```mermaid
erDiagram
    user_groups ||--o{ users : "分组归属"
    user_groups ||--o{ api_keys : "分组归属"
    user_groups ||--o{ user_group_admins : "部门管理员绑定"
    users ||--o{ user_group_admins : "部门管理员绑定"
    users ||--o{ user_project_admins : "项目管理员绑定"
    users ||--o{ user_project_admins : "被管理项目"
    users ||--o{ api_keys : "创建"
    users ||--o{ user_sessions : "登录会话"
    users ||--o{ response_states : "归属"
    users ||--o{ notifications : "站内通知"
    api_keys ||--o{ response_states : "归属"
    api_keys ||--o{ api_key_service_models : "授权下游模型"
    api_keys ||--o{ api_key_mcp_servers : "授权MCP服务器"
    api_keys ||--o{ api_key_agents : "授权Agent"
    api_keys ||--o{ api_key_model_rate_limits : "模型级限流"

    user_groups {
        bigint id "主键"
        varchar name "分组名称"
        bigint parent_group_id "父分组ID(0=根分组，邻接表)"
        text token_quota_rules "分组配额规则(JSON)"
        text global_token_quota_rules "分组共享配额规则(JSON，沿组树继承)"
        int rpm_limit "每分钟请求数限制"
        int tpm_limit "每分钟Token数限制"
        int max_parallel_requests "最大并发请求数"
        text allowed_model_ids "组允许模型ID列表(JSON，空=不额外限制)"
        text allowed_model_ids_cap "系统管理员允许模型上限(JSON，空=无上限)"
        text member_token_quota_cap "成员预算硬上限规则(JSON，空=无上限)"
        text shared_token_quota_cap "组共享预算硬上限规则(JSON，空=无上限)"
        int rpm_limit_cap "系统管理员RPM上限(0=无上限)"
        int tpm_limit_cap "系统管理员TPM上限(0=无上限)"
        int max_parallel_requests_cap "系统管理员并发上限(0=无上限)"
        datetime deleted_at "软删除时间(哨兵=未删除)"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }

    users {
        bigint id "主键"
        varchar username "用户名"
        varchar display_name "显示名"
        varchar type "用户类型(user/project)"
        varchar role "角色(admin/group_admin/project_admin/user)"
        bigint group_id "所属分组ID"
        text token_quota_rules "用户级配额规则(JSON)"
        int rpm_limit "每分钟请求数限制"
        int tpm_limit "每分钟Token数限制"
        int max_parallel_requests "最大并发请求数"
        text allowed_model_ids "成员允许模型ID列表(JSON，空=不额外限制)"
        varchar api_token_hash "API令牌哈希"
        varchar email "登录邮箱(小写，可空)"
        varchar password_hash "密码哈希(空=未设置)"
        varchar active_username_key "生成列:活跃普通用户的小写username,否则NULL(唯一)"
        boolean enabled "是否启用"
        datetime deleted_at "软删除时间(哨兵=未删除)"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }

    user_group_admins {
        bigint id "主键"
        bigint user_id "部门管理员用户ID"
        bigint group_id "被管理分组ID"
        datetime created_at "创建时间"
    }

    user_project_admins {
        bigint id "主键"
        bigint user_id "项目管理员用户ID"
        bigint project_id "被管理项目ID"
        datetime created_at "创建时间"
    }

    user_sessions {
        bigint id "主键"
        bigint user_id "所属用户ID"
        char token_hash "会话令牌SHA-256哈希"
        varchar csrf_token "CSRF校验令牌"
        datetime expires_at "过期时间"
        datetime created_at "创建时间"
    }

    notifications {
        bigint id "主键"
        bigint user_id "收件用户ID"
        varchar type "通知类型"
        varchar title "标题"
        text body "正文(纯文本，≤32KiB)"
        varchar link "站内跳转链接"
        datetime read_at "已读时间(空=未读)"
        varchar email_status "邮件状态(pending/sent/failed/skipped)"
        varchar email_error "最近邮件错误(≤500字符)"
        int email_attempts "邮件尝试次数"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }

    api_keys {
        bigint id "主键"
        varchar name "密钥名称"
        bigint user_id "所属用户ID"
        bigint group_id "所属分组ID"
        varchar proxy_token_hash "代理令牌哈希"
        varchar proxy_token_prefix "代理令牌前缀"
        bigint max_tokens "最大输出Token上限"
        text token_quota_rules "密钥级配额规则(JSON)"
        boolean enabled "是否启用"
        datetime expires_at "过期时间"
        datetime expired_at "实际失效时间"
        int rpm_limit "每分钟请求数限制"
        int tpm_limit "每分钟Token数限制"
        int max_parallel_requests "最大并发请求数"
        datetime deleted_at "软删除时间(哨兵=未删除)"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }

    response_states {
        varchar id "响应ID(主键)"
        varchar conversation_id "会话ID"
        bigint owner_user_id "归属用户ID"
        bigint owner_api_key_id "归属密钥ID"
        varchar request_model "请求模型名"
        varchar previous_response_id "上一响应ID"
        varchar status "状态"
        longtext items "会话条目快照"
        longtext response_body "响应完整JSON"
        int input_tokens "输入Token数"
        int output_tokens "输出Token数"
        int total_tokens "总Token数"
        int reasoning_tokens "推理Token数"
        text error "错误信息"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }

    api_key_service_models {
        bigint id "主键"
        bigint api_key_id "密钥ID"
        bigint model_id "下游服务模型ID"
        datetime deleted_at "软删除时间(哨兵=未删除)"
        datetime created_at "创建时间"
    }

    api_key_model_rate_limits {
        bigint id "主键"
        bigint api_key_id "密钥ID"
        bigint model_id "下游服务模型ID"
        int rpm_limit "每分钟请求数限制"
        int tpm_limit "每分钟Token数限制"
        datetime deleted_at "软删除时间(哨兵=未删除)"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }
```

## 模型与路由

```mermaid
erDiagram
    credentials ||--o{ ai_model : "上游凭据引用"
    ai_model ||--o{ ai_model_targets : "路由源(下游)"
    ai_model ||--o{ ai_model_targets : "路由候选(上游或下游)"
    ai_model ||--o{ api_key_service_models : "下游模型授权"
    ai_model ||--o{ api_key_model_rate_limits : "下游模型限流"
    ai_model ||--o{ llm_usage_logs : "上游模型用量"
    ai_model ||--o{ daily_usage_summaries : "上游模型汇总"
    ai_model ||--o{ ai_model_prices : "上游模型价目快照"

    credentials {
        bigint id "主键"
        varchar name "凭据名称"
        varchar description "描述"
        text secrets_json "密钥项(加密JSON)"
        boolean enabled "是否启用"
        datetime deleted_at "软删除时间(哨兵=未删除)"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }

    ai_model {
        bigint id "主键"
        varchar model_type "行类型(up上游/down下游)"
        varchar model_id "模型ID"
        varchar model_name "模型名称"
        varchar provider "供应商"
        varchar url "上游地址"
        bigint credential_id "凭据ID"
        text protocol_type "上游协议集合(JSON数组，down行为空串)"
        varchar billing_mode "计费模式"
        text custom_http_headers "自定义HTTP头(JSON)"
        bigint quota_day "每日配额"
        int rpm_limit "每分钟请求数限制"
        int tpm_limit "每分钟Token数限制"
        boolean enabled "是否启用"
        varchar currency "计价币种"
        boolean enable_peak_pricing "启用峰谷计价"
        boolean use_upstream_cost "采信上游上报费用"
        bigint context_window "上下文窗口Token数"
        bigint max_output_tokens "最大输出Token数"
        boolean supports_image "支持图片输入"
        varchar effort_levels "支持的推理强度等级"
        text compat_options "上游兼容选项(JSON)"
        varchar name "下游模型名"
        varchar name_key "下游模型归一化匹配键"
        varchar active_name_key "生成列:活跃down行的name_key,否则NULL(唯一)"
        varchar display_name "下游展示名"
        varchar description "描述"
        text aliases "下游模型全局别名(JSON数组)"
        varchar routing_strategy "路由策略"
        text routing_strategy_args "路由策略参数(JSON)"
        varchar classification_frequency "路由判定频率(every_request/per_message/per_session)"
        char auto_key "自动路由实例归属键"
        datetime deleted_at "软删除时间(哨兵=未删除)"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }

    ai_model_targets {
        bigint id "主键"
        bigint router_id "下游路由节点ID"
        bigint upstream_id "路由候选节点ID(上游或下游)"
        int priority "优先级"
        varchar tier "层级标签(空串=未标注)"
        boolean enabled "是否启用"
        boolean auto_created "是否自动创建"
        datetime deleted_at "软删除时间(哨兵=未删除)"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }

    ai_model_prices {
        bigint id "主键"
        bigint provider_model_id "上游模型ID"
        varchar currency "币种快照"
        datetime effective_at "生效时间"
        text peak_hours "峰时时段(JSON)"
        bigint base_input_nanos "基础输入单价(钠元/百万Token)"
        bigint base_output_nanos "基础输出单价(钠元/百万Token)"
        bigint base_cache_read_nanos "基础缓存读单价(钠元/百万Token)"
        bigint base_cache_write_nanos "基础缓存写单价(钠元/百万Token)"
        datetime created_at "创建时间"
    }
```

## 用量、计费与价目纠错

```mermaid
erDiagram
    ai_model_prices ||--o{ ai_model_price_rates : "扩展费率行"
    ai_model_prices ||--o{ ai_model_price_corrections : "纠错审计"
    ai_model_prices ||--o{ llm_usage_logs : "计价引用快照"
    users ||--o{ llm_usage_logs : "用量归属"
    api_keys ||--o{ llm_usage_logs : "用量归属"
    user_groups ||--o{ daily_usage_summaries : "汇总归属"

    llm_usage_logs {
        bigint id "主键"
        varchar usage_id "记账幂等键(64位十六进制，历史行NULL)"
        bigint api_key_id "密钥ID"
        bigint user_id "用户ID"
        bigint group_id "分组ID"
        bigint provider_model_id "上游模型ID"
        bigint service_model_id "下游服务模型ID"
        varchar model "模型名"
        varchar provider "供应商"
        varchar endpoint "数据面接口(如 /v1/chat/completions)"
        varchar agent "客户端Agent(如 codex/dsh)"
        varchar turn_key "轮次分组键(64位十六进制)"
        varchar turn_source "轮次来源(header/inferred)"
        varchar turn_id "请求头X-Conversation-Request-ID原始标识"
        varchar request_id "请求日志行ID"
        bigint prompt_tokens "输入Token数"
        bigint completion_tokens "输出Token数"
        bigint total_tokens "总Token数"
        bigint prompt_cache_read_tokens "缓存读取Token数"
        bigint prompt_cache_write_tokens "缓存写入Token数"
        bigint status_code "响应状态码"
        bigint latency "延迟(毫秒)"
        bigint cost_vendor_nanos "供应商币种费用(钠元)"
        bigint cost_platform_nanos "平台结算币种费用(钠元)"
        bigint price_id "命中的价目ID"
        varchar pricing_period "计价时段(peak/offpeak)"
        varchar pricing_source "计价来源"
        bigint fx_rate_micros "记账汇率(微率)"
        boolean count_toward_quota "是否计入配额"
        datetime created_at "创建时间"
    }

    daily_usage_summaries {
        bigint id "主键"
        datetime date "统计日期"
        bigint user_id "用户ID"
        bigint api_key_id "密钥ID"
        bigint provider_model_id "上游模型ID"
        bigint service_model_id "下游服务模型ID"
        bigint group_id "分组ID"
        bigint prompt_tokens "输入Token数"
        bigint completion_tokens "输出Token数"
        bigint total_tokens "总Token数"
        bigint prompt_cache_read_tokens "缓存读取Token数"
        bigint prompt_cache_write_tokens "缓存写入Token数"
        bigint request_count "请求次数"
        bigint cost_vendor_nanos "供应商币种费用(钠元)"
        bigint cost_platform_nanos "平台结算币种费用(钠元)"
        varchar currency "计价币种"
    }

    ai_model_price_rates {
        bigint id "主键"
        bigint price_id "价目ID"
        varchar component "计费组件"
        varchar period "时段(空=通配)"
        bigint context_min_tokens "上下文档位起始Token数"
        bigint amount_nanos "单价(钠元/百万Token)"
    }

    ai_model_price_corrections {
        bigint id "主键"
        bigint price_id "被纠错价目ID"
        bigint provider_model_id "上游模型ID"
        text before_json "纠错前快照(JSON)"
        text after_json "纠错后快照(JSON)"
        bigint affected_usage_count "重算用量行数"
        bigint skipped_upstream_count "跳过行数"
        datetime corrected_at "纠错时间"
    }

    billing_calendar {
        date date "日期(主键)"
        boolean is_workday "是否工作日(节假日0/调休1)"
        varchar note "备注"
        datetime updated_at "更新时间"
    }

    currency_rates {
        bigint id "主键"
        varchar from_currency "源币种"
        varchar to_currency "目标币种"
        datetime effective_at "生效时间"
        bigint rate_micros "汇率(微率)"
        datetime created_at "创建时间"
    }
```

## 用量衍生日汇总表（看板报表）

```mermaid
erDiagram
    ai_model ||--o{ daily_usage_models : "上游模型维度"
    ai_model ||--o{ daily_usage_models : "下游模型维度"
    api_keys ||--o{ daily_usage_keys : "密钥维度"
    users ||--o{ daily_usage_users : "用户维度"
    user_groups ||--o{ daily_usage_groups : "分组维度"

    daily_usage_models {
        bigint id "主键"
        datetime date "统计日期"
        bigint provider_model_id "上游模型ID"
        bigint service_model_id "下游服务模型ID"
        varchar endpoint "数据面接口"
        bigint request_count "请求次数"
        bigint success_count "成功次数"
        bigint failure_count "失败次数"
        bigint prompt_tokens "输入Token数"
        bigint completion_tokens "输出Token数"
        bigint total_tokens "总Token数"
        bigint prompt_cache_read_tokens "缓存读取Token数"
        bigint prompt_cache_write_tokens "缓存写入Token数"
        bigint latency_sum_ms "延迟总和(毫秒)"
        bigint timed_requests "计时请求数"
        bigint cost_platform_nanos "平台结算币种费用(钠元)"
    }

    daily_usage_keys {
        bigint id "主键"
        datetime date "统计日期"
        bigint api_key_id "密钥ID"
        varchar endpoint "数据面接口"
        bigint request_count "请求次数"
        bigint success_count "成功次数"
        bigint failure_count "失败次数"
        bigint prompt_tokens "输入Token数"
        bigint completion_tokens "输出Token数"
        bigint total_tokens "总Token数"
        bigint prompt_cache_read_tokens "缓存读取Token数"
        bigint prompt_cache_write_tokens "缓存写入Token数"
        bigint latency_sum_ms "延迟总和(毫秒)"
        bigint timed_requests "计时请求数"
        bigint cost_platform_nanos "平台结算币种费用(钠元)"
    }

    daily_usage_users {
        bigint id "主键"
        datetime date "统计日期"
        bigint user_id "用户ID"
        varchar endpoint "数据面接口"
        bigint request_count "请求次数"
        bigint success_count "成功次数"
        bigint failure_count "失败次数"
        bigint prompt_tokens "输入Token数"
        bigint completion_tokens "输出Token数"
        bigint total_tokens "总Token数"
        bigint prompt_cache_read_tokens "缓存读取Token数"
        bigint prompt_cache_write_tokens "缓存写入Token数"
        bigint latency_sum_ms "延迟总和(毫秒)"
        bigint timed_requests "计时请求数"
        bigint cost_platform_nanos "平台结算币种费用(钠元)"
    }

    daily_usage_groups {
        bigint id "主键"
        datetime date "统计日期"
        bigint group_id "分组ID"
        varchar endpoint "数据面接口"
        bigint request_count "请求次数"
        bigint success_count "成功次数"
        bigint failure_count "失败次数"
        bigint prompt_tokens "输入Token数"
        bigint completion_tokens "输出Token数"
        bigint total_tokens "总Token数"
        bigint prompt_cache_read_tokens "缓存读取Token数"
        bigint prompt_cache_write_tokens "缓存写入Token数"
        bigint latency_sum_ms "延迟总和(毫秒)"
        bigint timed_requests "计时请求数"
        bigint cost_platform_nanos "平台结算币种费用(钠元)"
    }

    daily_usage_agents {
        bigint id "主键"
        datetime date "统计日期"
        varchar agent "客户端Agent标识"
        varchar endpoint "数据面接口"
        bigint request_count "请求次数"
        bigint success_count "成功次数"
        bigint failure_count "失败次数"
        bigint prompt_tokens "输入Token数"
        bigint completion_tokens "输出Token数"
        bigint total_tokens "总Token数"
        bigint prompt_cache_read_tokens "缓存读取Token数"
        bigint prompt_cache_write_tokens "缓存写入Token数"
        bigint latency_sum_ms "延迟总和(毫秒)"
        bigint timed_requests "计时请求数"
        bigint cost_platform_nanos "平台结算币种费用(钠元)"
    }

    daily_usage_errors {
        bigint id "主键"
        datetime date "统计日期"
        varchar endpoint "数据面接口"
        bigint status_code "响应状态码"
        bigint request_count "请求次数"
    }
```

## 配额预占、账本桶与派生投递

```mermaid
erDiagram
    quota_reservations ||--o{ quota_reservation_items : "预占明细"
    quota_buckets ||--o{ quota_reservation_items : "桶键"
    llm_usage_logs ||--o| quota_reservations : "结算关联(usage_id)"
    llm_usage_logs ||--o| usage_outbox : "派生投递(usage_id)"

    quota_buckets {
        bigint id "主键"
        varchar scope "维度(global/group/user/key/model)"
        bigint scope_id "维度对象ID"
        varchar unit "计量单位(token/cost)"
        bigint window_start "窗口起点(Unix秒)"
        bigint window_end "窗口终点(Unix秒，0=无上界)"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }

    quota_reservations {
        bigint id "主键"
        varchar status "状态(active/settled/released/expired)"
        datetime admitted_at "准入时间"
        datetime expires_at "预占过期时间"
        datetime settled_at "结算时间(NULL=未结算)"
        varchar usage_id "结算关联的记账幂等键"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }

    quota_reservation_items {
        bigint id "主键"
        bigint reservation_id "预占ID"
        varchar scope "维度(global/group/user/key/model)"
        bigint scope_id "维度对象ID"
        varchar unit "计量单位(token/cost)"
        bigint window_start "窗口起点(Unix秒)"
        bigint window_end "窗口终点(Unix秒，0=无上界)"
        bigint reserved_amount "准入时预占额度"
        bigint actual_amount "结算时实际额度"
    }

    usage_outbox {
        bigint id "主键"
        varchar usage_id "记账幂等键(唯一)"
        varchar status "状态(pending/done/dead)"
        int attempts "已尝试次数"
        datetime next_attempt_at "下次尝试时间"
        text last_error "最近失败信息"
        text payload "账本行JSON快照"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }
```

## MCP 网关

```mermaid
erDiagram
    credentials ||--o{ mcp_servers : "MCP凭据引用"
    mcp_servers ||--o{ api_key_mcp_servers : "密钥授权"
    mcp_servers ||--o{ mcp_tool_calls : "调用审计"
    api_keys ||--o{ mcp_tool_calls : "调用归属"

    mcp_servers {
        bigint id "主键"
        varchar name "服务器名称"
        varchar alias "展示别名"
        varchar prefix "工具名前缀"
        varchar description "描述"
        varchar transport "传输方式(http/sse)"
        varchar url "服务地址"
        varchar auth_mode "鉴权方式(none/credential/bearer)"
        bigint credential_id "凭据ID"
        text custom_headers "自定义请求头(JSON)"
        text tool_allowlist "工具白名单(JSON)"
        text tool_denylist "工具黑名单(JSON)"
        int timeout_seconds "请求超时秒数"
        boolean enabled "是否启用"
        datetime last_probe_at "最近一次探测完成时间(UTC，NULL=从未探测)"
        boolean last_probe_ok "最近一次探测是否成功"
        bigint last_probe_latency_ms "最近一次探测耗时(毫秒)"
        int last_probe_tool_count "最近一次成功探测的工具数量"
        varchar last_probe_error_kind "最近一次探测失败的错误类型"
        datetime deleted_at "软删除时间(哨兵=未删除)"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }

    api_key_mcp_servers {
        bigint id "主键"
        bigint api_key_id "密钥ID"
        bigint mcp_server_id "MCP服务器ID"
        text allowed_tools "允许的工具(JSON)"
        datetime deleted_at "软删除时间(哨兵=未删除)"
        datetime created_at "创建时间"
    }

    mcp_tool_calls {
        bigint id "主键"
        varchar request_id "请求ID"
        varchar session_id "MCP会话ID"
        bigint api_key_id "密钥ID"
        bigint user_id "用户ID"
        bigint group_id "分组ID"
        bigint mcp_server_id "MCP服务器ID"
        varchar mcp_server_name "MCP服务器名称"
        varchar tool_name "工具原名"
        varchar namespaced_tool_name "带前缀工具名"
        int arguments_bytes "参数字节数"
        int result_bytes "结果字节数"
        boolean is_error "是否出错"
        varchar error_kind "错误类型"
        int latency_ms "耗时(毫秒)"
        bigint cost_nanos "费用(钠元)"
        datetime created_at "创建时间"
    }
```

## Agent 网关

```mermaid
erDiagram
    credentials ||--o{ agents : "Agent凭据引用"
    agents ||--o{ api_key_agents : "密钥授权"
    agents ||--o{ agent_calls : "调用审计"
    api_keys ||--o{ agent_calls : "调用归属"

    agents {
        bigint id "主键"
        varchar name "Agent名称(网关URL段)"
        varchar description "描述(覆盖卡片描述)"
        varchar card_url "上游卡片地址"
        mediumtext card_json "上游卡片快照(原始JSON)"
        datetime card_fetched_at "卡片快照时间"
        varchar jsonrpc_url "上游JSON-RPC接口地址"
        varchar protocol_version "A2A协议版本"
        varchar auth_mode "鉴权方式(none/credential)"
        bigint credential_id "凭据ID"
        int timeout_seconds "请求超时秒数"
        boolean enabled "是否启用"
        datetime last_probe_at "最近一次探测完成时间(UTC，NULL=从未探测)"
        boolean last_probe_ok "最近一次探测是否成功"
        bigint last_probe_latency_ms "最近一次探测耗时(毫秒)"
        int last_probe_skill_count "最近一次成功探测的技能数量"
        varchar last_probe_error_kind "最近一次探测失败的错误类型"
        datetime deleted_at "软删除时间(哨兵=未删除)"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }

    api_key_agents {
        bigint id "主键"
        bigint api_key_id "密钥ID"
        bigint agent_id "Agent ID"
        datetime deleted_at "软删除时间(哨兵=未删除)"
        datetime created_at "创建时间"
    }

    agent_calls {
        bigint id "主键"
        varchar request_id "请求ID"
        bigint api_key_id "密钥ID"
        bigint user_id "用户ID"
        bigint group_id "分组ID"
        bigint agent_id "Agent ID"
        varchar agent_name "Agent名称"
        varchar method "JSON-RPC方法原文"
        boolean is_error "是否出错"
        int status_code "响应状态码"
        varchar error_kind "错误类型"
        int latency_ms "耗时(毫秒)"
        datetime created_at "创建时间"
    }

    agent_context_policies {
        bigint id "主键"
        varchar agent "Agent名称(User-Agent归一化后，空串=全局默认策略)"
        boolean enabled "是否启用(false=不重写提示词)"
        text config "提示词策略配置(JSON)"
        datetime deleted_at "软删除时间(哨兵=未删除)"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }
```

## 管理审计与配额告警

```mermaid
erDiagram
    users ||--o{ admin_audit_logs : "操作者"
    users ||--o{ quota_requests : "目标用户"
    users ||--o{ quota_requests : "申请人"

    admin_audit_logs {
        bigint id "主键"
        datetime created_at "发生时间"
        bigint actor_id "操作者用户ID"
        varchar actor_username "操作者用户名快照"
        varchar action "动作(create/update/delete等)"
        varchar resource_type "资源类型"
        bigint resource_id "资源ID"
        varchar resource_name "资源名称快照"
        text changes_json "字段变更(JSON)"
        varchar method "HTTP方法"
        varchar path "请求路径"
        int status_code "响应状态码"
        varchar client_ip "客户端IP"
    }

    quota_soft_alerts {
        bigint id "主键"
        varchar scope "规则维度(global/group/user/key)"
        bigint scope_id "维度对象ID"
        int rule_index "规则下标"
        bigint window_start "窗口起点(Unix秒)"
        datetime created_at "记录时间"
    }

    quota_requests {
        bigint id "主键"
        bigint target_user_id "目标用户/项目ID"
        bigint requester_user_id "申请人用户ID"
        varchar month "业务月(YYYY-MM)"
        varchar unit "追加单位(token/cost)"
        bigint amount "追加额度"
        varchar reason "申请原因"
        varchar status "状态(pending/approved/rejected/withdrawn；expired为读取派生)"
        varchar pending_key "待审批键(pending时为month，否则NULL)"
        bigint routed_group_id "路由审批分组ID(0=仅系统管理员)"
        bigint approver_user_id "审批人用户ID(0=未审批)"
        varchar approver_note "审批备注"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
        datetime decided_at "决定时间(撤回不填)"
    }
```

## FinOps 成本告警

```mermaid
erDiagram
    user_groups ||--o{ finops_alert_overrides : "分组级阈值覆盖"
    users ||--o{ finops_alert_overrides : "项目级阈值覆盖"
    user_groups ||--o{ finops_alert_states : "分组级告警状态"
    users ||--o{ finops_alert_states : "项目级告警状态"

    finops_alert_overrides {
        bigint id "主键"
        varchar scope_type "作用域类型(group/project)"
        bigint scope_id "作用域对象ID(分组/项目)"
        double spike_multiplier "成本突增倍率覆盖(NULL=继承全局)"
        bigint spike_min_amount "成本突增最小金额覆盖(整货币单位，NULL=继承全局)"
        datetime updated_at "更新时间"
    }

    finops_alert_states {
        bigint id "主键"
        varchar alert_key "告警去重键"
        varchar alert_type "告警类型(cost_burn_rate/cost_spike)"
        varchar scope_type "作用域类型(group/project)"
        bigint scope_id "作用域对象ID"
        varchar state "状态(active/resolved)"
        datetime window_start "窗口起点"
        datetime window_end "窗口终点"
        datetime metric_date "指标日期(突增告警)"
        datetime triggered_at "触发时间"
        datetime resolved_at "恢复时间"
        text trigger_payload "触发载荷(JSON)"
        datetime updated_at "更新时间"
    }
```

## 护栏与通用

```mermaid
erDiagram
    guardrails ||--o{ guardrail_bindings : "策略绑定"
    guardrails ||--o{ guardrail_runs : "执行记录"
    webhooks ||--o{ webhook_deliveries : "投递记录"

    guardrails {
        bigint id "主键"
        varchar name "策略名称"
        varchar kind "策略类型"
        boolean enabled "是否启用"
        varchar event_hooks "事件钩子列表(JSON)"
        varchar action "处置动作(block等)"
        varchar failure_mode "失败模式"
        varchar stream_mode "流式处理模式"
        int timeout_ms "超时毫秒"
        text config "策略配置(JSON)"
        datetime deleted_at "软删除时间(哨兵=未删除)"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }

    guardrail_bindings {
        bigint id "主键"
        bigint guardrail_id "护栏策略ID"
        varchar scope "作用域(site/model/key)"
        bigint target_id "作用域对象ID"
        boolean enabled "是否启用"
        datetime deleted_at "软删除时间(哨兵=未删除)"
        datetime created_at "创建时间"
    }

    guardrail_runs {
        bigint id "主键"
        varchar request_id "请求ID"
        bigint api_key_id "密钥ID"
        bigint user_id "用户ID"
        bigint group_id "分组ID"
        varchar model "模型名"
        bigint guardrail_id "护栏策略ID"
        varchar guardrail_name "护栏策略名称"
        varchar kind "策略类型"
        varchar stage "执行阶段"
        varchar action "实际动作"
        int latency_ms "耗时(毫秒)"
        double score "评分"
        text detail "规则/分类明细"
        datetime created_at "创建时间"
    }

    webhooks {
        bigint id "主键"
        varchar name "名称"
        varchar url "回调地址"
        varchar secret "签名密钥(只写)"
        text event_types "订阅事件类型(JSON)"
        boolean enabled "是否启用"
        datetime deleted_at "软删除时间(哨兵=未删除)"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }

    webhook_deliveries {
        bigint id "主键"
        bigint webhook_id "Webhook ID"
        varchar event_type "事件类型"
        text payload "投递内容"
        varchar status "投递状态"
        int attempts "尝试次数"
        int last_status "最近响应码"
        varchar last_error "最近错误信息"
        datetime created_at "创建时间"
        datetime updated_at "更新时间"
    }

    settings {
        bigint id "主键"
        text default_token_quota_rules "默认配额规则(JSON)"
        text global_token_quota_rules "全局配额规则(JSON)"
        varchar quota_unit "全局预算计量单位(token/cost)"
        varchar global_quota_scope "全局配额作用域(兼容字段，仅校验存储，不再影响配额判定)"
        int global_rpm_limit "全站每分钟请求数限制"
        int global_tpm_limit "全站每分钟Token数限制"
        int global_max_parallel_requests "全站最大并发请求数"
        int user_key_limit "单用户密钥数上限"
        varchar platform_currency "平台结算币种"
        text agent_ua_rules "User-Agent 规范化规则(JSON；空串=未初始化，[]=显式清空)"
        boolean auto_service_model_backfill_v1 "服务模型回填开关"
        varchar smtp_host "SMTP主机(空=未配置)"
        int smtp_port "SMTP端口"
        varchar smtp_username "SMTP用户名"
        varchar smtp_password "SMTP密码(密文，只写)"
        varchar smtp_from "发件人地址"
        varchar smtp_security "SMTP加密方式(none/starttls/tls)"
        varchar public_base_url "站点访问地址(邮件链接前缀)"
        boolean cost_alert_enabled "成本告警开关"
        int cost_burn_threshold_percent "成本燃烧率阈值百分比"
        double cost_spike_multiplier "成本突增倍率"
        bigint cost_spike_min_amount "成本突增最小触发金额(整货币单位)"
        datetime updated_at "更新时间"
    }

    agent_ua_samples {
        bigint id "主键"
        varchar user_agent "原始User-Agent(utf8mb4_bin，按字节精确、大小写敏感去重)"
        bigint request_count "请求次数"
        datetime first_seen_at "首次观察时间"
        datetime last_seen_at "最近观察时间"
    }
```
