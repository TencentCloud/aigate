// 手写类型，对齐 docs/openapi.yaml 与 internal/admin 的请求/响应结构。

export type ID = number;

/** ConsoleRole 是允许登录 Web 控制台的角色。 */
export type ConsoleRole = "admin" | "group_admin";

/** Me 是 GET /api/user/me 返回的当前登录身份。 */
export interface Me {
  id: ID;
  username: string;
  display_name?: string;
  role: ConsoleRole | "project_admin" | "user";
  group_id: ID;
  group_name: string;
  /** 全局预算计量单位；缺失时前端按 token 处理。 */
  quota_unit?: QuotaUnit;
}

/**
 * ProviderModel 是 ai_model 表的上游行（kind=up）：一行 = 供应商 + 凭据 + 单上游模型。
 * kind 区分上下游，协议集合以 protocol_types 输出（请求体同样用 protocol_types）。
 * 密钥只经 credential_id 关联凭据（凭据表保持多密钥项，裁决 36），模型行上没有 api_key。
 */
export interface ProviderModel {
  id: ID;
  /** 资源种类：up / down（合并后的 ai_model 行）。 */
  kind?: string;
  provider: string;
  model_id: string;
  model_name: string;
  url: string;
  credential_id: ID;
  /** 协议集合（对话协议可多值）；响应字段名 protocol_types。 */
  protocol_types: string[];
  /** 只读模型类型（chat / embedding / decisions / rerank），由 protocol_types 派生。 */
  mode?: "chat" | "embedding" | "decisions" | "rerank";
  billing_mode: string;
  custom_http_headers: Record<string, string> | null;
  compat_options?: Record<string, unknown>;
  quota_day: number;
  enabled: boolean;
  /** 模型计价币种（ISO 4217 三位大写）；空串表示未配置，不参与金额记账。 */
  currency: string;
  /** 是否启用峰谷定价；时段随价目快照保存在 peak_hours。 */
  enable_peak_pricing: boolean;
  /** 是否优先采信上游自报的 usage.cost。 */
  use_upstream_cost: boolean;
  /** 上下文窗口 token 数；0 表示未配置（仅展示）。 */
  context_window: number;
  /** 模型级输出上限；0 表示未配置，>0 时与密钥级上限取较小者。 */
  max_output_tokens: number;
  /** 每分钟请求数上限；0 表示不限（60 秒窗口）。 */
  rpm_limit: number;
  /** 每分钟 token 数上限；0 表示不限（60 秒窗口）。 */
  tpm_limit: number;
  /** 是否支持图片输入（能力声明，当前不拦截）。 */
  supports_image: boolean;
  /** 支持的 reasoning_effort 等级（升序）；未配置时为空数组。 */
  effort_levels: string[];
  /** 当前生效的价目快照；无价目时为 null。 */
  current_price: ProviderModelPrice | null;
  created_at: string;
  updated_at: string;
}

export interface ProviderModelInput {
  provider: string;
  model_id: string;
  model_name: string;
  url: string;
  credential_id?: ID;
  protocol_types?: string[];
  billing_mode?: string;
  custom_http_headers?: Record<string, string>;
  quota_day?: number;
  enabled?: boolean;
  currency?: string;
  enable_peak_pricing?: boolean;
  use_upstream_cost?: boolean;
  context_window?: number;
  max_output_tokens?: number;
  rpm_limit?: number;
  tpm_limit?: number;
  supports_image?: boolean;
  effort_levels?: string[];
}

/** ProviderCatalogPricingRate 是目录价目中的峰时或上下文档位费率。 */
export interface ProviderCatalogPricingRate {
  component: PriceComponent;
  period: "" | "peak";
  context_min_tokens: number;
  amount_per_million: string;
}

/**
 * ProviderCatalogPricing 是内置供应商目录中单个模型的每百万 token 参考价（十进制字符串）。
 * 四个基础字段表示平时价/首档价；peak_hours 与 period="peak" 的 rates 表示峰值价及高峰时段。
 */
export interface ProviderCatalogPricing {
  currency: string;
  input_per_million: string;
  output_per_million: string;
  cache_read_per_million: string;
  cache_write_per_million: string;
  peak_hours?: PeakSchedule;
  rates?: ProviderCatalogPricingRate[];
}

/** ProviderCatalogModel 是内置供应商目录中的一个模型条目。 */
export interface ProviderCatalogModel {
  id: string;
  name: string;
  protocols: string[];
  context_window: number;
  max_output_tokens: number;
  supports_image: boolean;
  effort_levels: string[];
  pricing?: ProviderCatalogPricing;
}

/** ProviderCatalogProvider 是内置供应商目录中的一个供应商条目。 */
export interface ProviderCatalogProvider {
  key: string;
  name: string;
  default_url: string;
  protocols: string[];
  models: ProviderCatalogModel[];
}

/** ProviderCatalogResponse 是 GET /admin/provider-catalog 的响应。 */
export interface ProviderCatalogResponse {
  version: string;
  providers: ProviderCatalogProvider[];
}

export interface ProviderModelGroupInput extends Omit<ProviderModelInput, "credential_id"> {
  credential_ids: ID[];
}

export interface ProviderModelGroupUpdate {
  model_name?: string;
  protocol_types?: string[];
  billing_mode?: string;
  custom_http_headers?: Record<string, string>;
  compat_options?: Record<string, unknown>;
  quota_day?: number;
  rpm_limit?: number;
  tpm_limit?: number;
  currency?: string;
  enable_peak_pricing?: boolean;
  use_upstream_cost?: boolean;
  context_window?: number;
  max_output_tokens?: number;
  supports_image?: boolean;
  effort_levels?: string[];
}

/** ProtocolProbe 是单个对话协议端点的探测结果。 */
export interface ProtocolProbe {
  protocol: string;
  supported: boolean;
  status?: number;
  error?: string;
}

/** ProbeProtocolsResult 是 POST /admin/provider-models/probe-protocols 的响应。 */
export interface ProbeProtocolsResult {
  protocols: string[];
  results: ProtocolProbe[];
}

/**
 * PeakWindow 是一个高峰时段窗口。
 * 普通窗口用 days 指定星期（Go time.Weekday 编号，0=周日 … 6=周六）；
 * 工作日窗口用 workdays=true 表示周一至周五，不写 days。
 */
export interface PeakWindow {
  /** 指窗口开始的那一天；工作日窗口不写该字段。 */
  days?: number[];
  /** true 表示周一至周五，与 days 互斥。 */
  workdays?: boolean;
  /** "HH:MM"；end <= start 表示跨午夜，"24:00" 合法。 */
  start: string;
  end: string;
}

/** PeakSchedule 是模型级的峰谷时段配置，时区为 IANA 名称。 */
export interface PeakSchedule {
  timezone: string;
  windows: PeakWindow[];
}

export type PriceComponent = "input" | "output" | "cache_read" | "cache_write";
export type PricePeriod = "" | "peak" | "offpeak";

export interface PriceBase {
  input_nanos: string;
  output_nanos: string;
  cache_read_nanos: string;
  cache_write_nanos: string;
}

export interface PriceRate {
  id?: ID;
  component: PriceComponent;
  period: PricePeriod;
  context_min_tokens: number;
  amount_nanos: string;
}

/**
 * ProviderModelPrice 是一份价目快照。金额字段均为「每百万 token 的纳元十进制字符串」，
 * 展示时除以 1e9 换成币种单位（禁止用 Number 承载，避免 >2^53 精度丢失）。
 */
export interface ProviderModelPrice {
  id: ID;
  provider_model_id: ID;
  currency: string;
  /** RFC3339 时间戳。 */
  effective_at: string;
  /** 服务端原样回显的 JSON 文本，便于直接核对厂商价目页；无时段时为 "{}"。 */
  peak_hours: string;
  base: PriceBase;
  rates: PriceRate[];
  usage_count: number;
  created_at: string;
}

export interface PriceInput {
  /** 缺省取模型当前币种。 */
  currency?: string;
  effective_at: string;
  peak_hours: string;
  base: PriceBase;
  rates: PriceRate[];
}

export interface PriceCorrectionInput {
  peak_hours: string;
  base: PriceBase;
  rates: PriceRate[];
}

export interface PriceCorrectionResp {
  models: ProviderModel[];
  affected_usage_count: number;
  skipped_upstream_count: number;
  resynced_usage_count: number;
}

/** BillingCalendarDay 是计费日历的一天：is_workday 为 false 强制判为非高峰。 */
export interface BillingCalendarDay {
  /** YYYY-MM-DD（业务时区日期）。 */
  date: string;
  is_workday: boolean;
  note: string;
}

export interface BillingCalendarInput {
  date: string;
  is_workday: boolean;
  note?: string;
}

/** CurrencyRate：1 单位 from_currency = rate_micros/1e6 单位 to_currency。 */
export interface CurrencyRate {
  id: ID;
  from_currency: string;
  to_currency: string;
  /** RFC3339 时间戳。 */
  effective_at: string;
  rate_micros: number;
  created_at: string;
}

export interface CurrencyRateInput {
  from_currency: string;
  to_currency: string;
  effective_at: string;
  rate_micros: number;
}

export interface SecretItem {
  key: string;
  value: string;
  location: string;
}

export interface Credential {
  id: ID;
  name: string;
  description: string;
  secrets: SecretItem[];
  model_refs: number;
  mcp_refs: number;
  enabled: boolean;
  created_at: string;
  updated_at: string;
}

export interface CredentialInput {
  name: string;
  description: string;
  secrets: SecretItem[];
  enabled?: boolean;
}

/**
 * KeyServiceModelBinding 是密钥绑定的下游模型展示视图：只表达可见性。
 * 能力声明取自下游名（`service_models`），与实际路由到哪个上游无关。
 */
export interface KeyServiceModelBinding {
  service_model_id: ID;
  name: string;
  name_key: string;
  display_name: string;
  description: string;
  enabled: boolean;
  context_window: number;
  max_output_tokens: number;
  supports_image: boolean;
  /** 逗号分隔的 effort 等级（服务端原样回显）。 */
  effort_levels: string;
}

export interface ApiKey {
  id: ID;
  name: string;
  user_id: ID;
  group_id: ID;
  proxy_token_prefix: string;
  max_tokens: number;
  token_quota_rules: string;
  /** 每分钟请求数上限；0 表示不限（60 秒窗口）。 */
  rpm_limit: number;
  /** 每分钟 token 数上限；0 表示不限（60 秒窗口）。 */
  tpm_limit: number;
  /** 最大并发请求数上限；0 表示不限。 */
  max_parallel_requests: number;
  /** 按下游模型名的每分钟请求数上限；只含非零项，未配置时为 {}。 */
  model_rpm_limit: Record<string, number>;
  /** 按下游模型名的每分钟 token 数上限；只含非零项，未配置时为 {}。 */
  model_tpm_limit: Record<string, number>;
  enabled: boolean;
  expires_at: string | null;
  expired_at: string | null;
  created_at: string;
  updated_at: string;
  bindings: KeyServiceModelBinding[];
  /** 密钥级 MCP 服务器授权；管理面列表/详情都会返回，旧服务端可能缺省。 */
  mcp_servers?: KeyMCPServerGrant[];
  /** 密钥级 Agent 授权；管理面列表/详情都会返回，旧服务端可能缺省。 */
  agents?: KeyAgentGrant[];
  token?: string;
}

/** BindingRequest 是密钥绑定请求体的一项：只表达「该密钥可见哪个下游模型」。 */
export interface BindingRequest {
  service_model_id: ID;
}

export interface KeyInput {
  name: string;
  user_id: ID;
  group_id: ID;
  max_tokens: number;
  token_quota_rules?: string;
  rpm_limit: number;
  tpm_limit: number;
  /** 按下游模型名的每分钟请求数上限；PUT 时按指标整体替换。 */
  model_rpm_limit?: Record<string, number>;
  /** 按下游模型名的每分钟 token 数上限；PUT 时按指标整体替换。 */
  model_tpm_limit?: Record<string, number>;
  expires_at?: string | null;
  bindings: BindingRequest[];
  /** 仅管理面 PUT 接受：非 nil 时全量替换授权（空数组 = 清空）。 */
  mcp_servers?: KeyMCPServerGrant[];
  /** 仅管理面 PUT 接受：全量替换密钥级 Agent 授权（空数组 = 清空）。 */
  agents?: KeyAgentGrant[];
}

export interface User {
  id: ID;
  username: string;
  display_name: string;
  type?: string;
  email: string;
  has_password: boolean;
  role: string;
  group_id: ID;
  enabled: boolean;
  token_quota_rules: string;
  rpm_limit: number;
  tpm_limit: number;
  max_parallel_requests: number;
  allowed_model_ids?: ID[];
  created_at: string;
  updated_at: string;
}

export interface UserInput {
  username: string;
  display_name?: string;
  role: string;
  group_id: ID;
  enabled?: boolean;
  email?: string;
  password?: string;
}

export interface UserGroup {
  id: ID;
  name: string;
  parent_group_id: ID;
  token_quota_rules: string;
  global_token_quota_rules: string;
  rpm_limit: number;
  tpm_limit: number;
  max_parallel_requests: number;
  allowed_model_ids?: ID[];
  allowed_model_ids_cap?: ID[];
  member_token_quota_cap?: string;
  shared_token_quota_cap?: string;
  rpm_limit_cap?: number;
  tpm_limit_cap?: number;
  max_parallel_requests_cap?: number;
  /** 成本突增倍数覆盖；null 表示继承全局设置。 */
  cost_spike_multiplier: number | null;
  /** 成本突增最小金额覆盖；null 表示继承全局设置。 */
  cost_spike_min_amount: number | null;
  created_at: string;
  updated_at: string;
}

export interface GroupInput {
  name: string;
  parent_group_id?: ID;
  token_quota_rules?: string;
  global_token_quota_rules?: string;
  rpm_limit?: number;
  tpm_limit?: number;
  max_parallel_requests?: number;
  allowed_model_ids?: ID[];
  allowed_model_ids_cap?: ID[];
  member_token_quota_cap?: string;
  shared_token_quota_cap?: string;
  rpm_limit_cap?: number;
  tpm_limit_cap?: number;
  max_parallel_requests_cap?: number;
  /** 仅管理面 PUT 接受：null 表示清空覆盖、继承全局设置。 */
  cost_spike_multiplier?: number | null;
  cost_spike_min_amount?: number | null;
}

/** GroupAdmin 是分组管理员绑定视图。 */
export interface GroupAdmin {
  id: ID;
  username: string;
  role: string;
}

/** 分组树用量指标，口径与看板 totals 一致。 */
export interface GroupUsageMetrics {
  request_count: number;
  success_count: number;
  failure_count: number;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  prompt_cache_read_tokens: number;
  prompt_cache_write_tokens: number;
  latency_sum_ms: number;
  timed_requests: number;
  /** 平台结算币种金额（纳元十进制字符串）。 */
  cost_platform_nanos: string;
}

export interface GroupUsageNode {
  id: ID;
  name: string;
  parent_group_id: ID;
  direct: GroupUsageMetrics;
  subtree: GroupUsageMetrics;
}

export interface GroupTreeResponse {
  platform_currency: string;
  coverage_start: string | null;
  groups: GroupUsageNode[];
}

/** Project 复用 users 表 type=project 的行，Key 通过 user_id 归属项目。 */
export interface Project {
  id: ID;
  name: string;
  group_id: ID;
  enabled: boolean;
  token_quota_rules: string;
  rpm_limit: number;
  tpm_limit: number;
  max_parallel_requests: number;
  allowed_model_ids?: ID[];
  /** 成本突增倍数覆盖；null 表示继承全局设置。 */
  cost_spike_multiplier: number | null;
  /** 成本突增最小金额覆盖；null 表示继承全局设置。 */
  cost_spike_min_amount: number | null;
  created_at: string;
  updated_at: string;
}

export interface ProjectInput {
  name: string;
  group_id: ID;
  enabled: boolean;
  token_quota_rules: string;
  rpm_limit: number;
  tpm_limit: number;
  max_parallel_requests: number;
  allowed_model_ids: ID[];
  /** 仅管理面 PUT 接受：null 表示清空覆盖、继承全局设置。 */
  cost_spike_multiplier?: number | null;
  cost_spike_min_amount?: number | null;
}

/** ManagedProject 是 GET /api/user/projects 返回的项目管理员可见项目（只读）。 */
export interface ManagedProject {
  id: ID;
  name: string;
  group_id: ID;
  group_name: string;
  enabled: boolean;
  token_quota_rules: string;
  rpm_limit: number;
  tpm_limit: number;
  max_parallel_requests: number;
  allowed_model_ids: ID[];
  created_at: string;
  updated_at: string;
}

/**
 * AgentUARule 是一条 User-Agent 规范化规则：按顺序匹配 pattern（正则），命中后归为 agent 名。
 * name 缺省时取 pattern 唯一的捕获组；name 固定时 pattern 不得含捕获组。
 */
export interface AgentUARule {
  pattern: string;
  name?: string;
}

/**
 * AgentUASample 是 GET /admin/settings/agent-ua-samples 的一行原始 User-Agent 观察记录，
 * 分类结果按当前规则快照实时计算，不落库。
 */
export interface AgentUASample {
  user_agent: string;
  request_count: number;
  /** RFC3339 时间戳。 */
  first_seen_at: string;
  last_seen_at: string;
  /** 当前规则下的 Agent 名；未匹配时为空串。 */
  agent: string;
  /** 命中的规则下标（0-based）；-1 表示未命中规则。 */
  matched_rule_index: number;
  /** rule=显式规则命中 / prefix=默认前缀回退 / none=未匹配。 */
  match_kind: "rule" | "prefix" | "none";
}

/** AgentUASamplesResponse 对齐 GET /admin/settings/agent-ua-samples；samples 恒为数组。 */
export interface AgentUASamplesResponse {
  samples: AgentUASample[];
  rule_count: number;
  limit: number;
}

export interface Settings {
  default_token_quota_rules: string;
  global_token_quota_rules: string;
  global_quota_scope: string;
  /** 全局预算计量单位，所有预算规则共用。 */
  quota_unit: QuotaUnit;
  /** 全站（Org）整体每分钟请求数上限；0 表示不限。 */
  global_rpm_limit: number;
  /** 全站（Org）整体每分钟 token 数上限；0 表示不限。 */
  global_tpm_limit: number;
  /** 全站（Org）最大并发请求数；0 表示不限。 */
  global_max_parallel_requests: number;
  user_key_limit: number;
  /** 平台结算币种（ISO 4217 三位大写，全局唯一）。 */
  platform_currency: string;
  /** User-Agent 规范化规则，顺序即优先级。 */
  agent_ua_rules: AgentUARule[];
  /** SMTP 邮件通知配置；smtp_password 只写不读，仅暴露是否已设置。 */
  smtp_host: string;
  smtp_port: number;
  smtp_username: string;
  smtp_password_set: boolean;
  smtp_from: string;
  smtp_security: string;
  public_base_url: string;
  /** 是否启用成本告警。 */
  cost_alert_enabled: boolean;
  /** 预算消耗速率告警阈值（百分比，1..100）。 */
  cost_burn_threshold_percent: number;
  /** 成本突增倍数阈值（1..1000）。 */
  cost_spike_multiplier: number;
  /** 成本突增最小金额（>= 0）。 */
  cost_spike_min_amount: number;
}

export interface Webhook {
  id: ID;
  name: string;
  url: string;
  secret: string;
  event_types: string[];
  enabled: boolean;
  created_at: string;
  updated_at: string;
}

export interface WebhookInput {
  name: string;
  url: string;
  /** 编辑时留空或省略表示保留原签名密钥；仅在需要轮换时传入新值。 */
  secret?: string;
  event_types: string[];
  enabled?: boolean;
}

export interface WebhookDelivery {
  id: ID;
  webhook_id: ID;
  event_type: string;
  status: string;
  attempts: number;
  last_status: number;
  last_error: string;
  created_at: string;
  updated_at: string;
}

export interface UsageSummaryRow {
  date?: string;
  user_id?: ID;
  api_key_id?: ID;
  /** 上游模型维度：计价与成本口径按它。 */
  provider_model_id?: ID;
  /** 下游模型维度：请求命中的对外名。 */
  service_model_id?: ID;
  group_id?: ID;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  prompt_cache_read_tokens: number;
  prompt_cache_write_tokens: number;
  request_count: number;
  /** 行金额的计价币种；只有 group_by=model 时唯一有意义，空串表示未配置。 */
  currency?: string;
  /** 模型币种金额（纳元十进制字符串）；只有 group_by=model 时可直接相加，其余维度恒为 0。 */
  cost_vendor_nanos: string;
  /** 平台结算币种金额（纳元十进制字符串）；记账时已统一到结算币种，任何维度都可相加。 */
  cost_platform_nanos: string;
  /** 该聚合行跨越了多个计价币种：模型币种金额不可跨模型求和。 */
  mixed_currency?: boolean;
}

/**
 * UsageSummary 是 /admin/usage/summary 的响应信封：顶层合计即当前筛选行的
 * cost_platform_nanos 之和，币种取平台的全局结算币种。
 */
export interface UsageSummary {
  group_by: GroupBy;
  rows: UsageSummaryRow[];
  total_cost_platform_nanos: string;
  platform_currency: string;
}

export interface UsageLogRow {
  id: ID;
  api_key_id: ID;
  user_id: ID;
  group_id: ID;
  /** 实际转发到的上游模型；cost_vendor_nanos 的币种按它取。 */
  provider_model_id: ID;
  /** 请求命中的下游对外模型。 */
  service_model_id: ID;
  model: string;
  provider: string;
  agent?: string;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  prompt_cache_read_tokens: number;
  prompt_cache_write_tokens: number;
  status_code: number;
  latency: number;
  /** 结算币种，与 cost_platform_nanos 同币种；不适用于模型币种的 cost_vendor_nanos。 */
  currency: string;
  /** 记账时的模型币种金额（纳元十进制字符串），币种见模型的 currency。 */
  cost_vendor_nanos: string;
  /** 记账时的平台结算币种金额（纳元十进制字符串），币种见 currency。 */
  cost_platform_nanos: string;
  created_at: string;
}

export type UserUsageBreakdownGroupBy = "agent" | "key" | "service_model";

export interface UserUsageDashboardRow {
  agent?: string;
  api_key_id?: ID;
  service_model_id?: ID;
  service_model_name?: string;
  request_count: number;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  cost_platform_nanos: string;
}

export interface UserUsageDashboardTotals {
  request_count: number;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  cost_platform_nanos: string;
}

export interface UserUsageDashboardResponse {
  group_by: UserUsageBreakdownGroupBy;
  platform_currency: string;
  rows: UserUsageDashboardRow[];
  totals: UserUsageDashboardTotals;
}

/** 个人用量明细行：只含用户可见字段，不含供应商侧模型、供应商或模型币种金额。 */
export interface UserUsageLogRow {
  id: ID;
  user_id: ID;
  group_id: ID;
  api_key_id: ID;
  service_model_id: ID;
  service_model_name: string;
  agent: string;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  prompt_cache_read_tokens: number;
  prompt_cache_write_tokens: number;
  status_code: number;
  latency: number;
  currency: string;
  cost_platform_nanos: string;
  created_at: string;
}

export interface UserUsageLogsResponse {
  logs: UserUsageLogRow[];
  total: number;
  page: number;
  page_size: number;
}

/** UsageTurnCall 是轮次内单条调用：复用明细行字段并补端点、请求日志关联 id 与配额标记。 */
export interface UsageTurnCall extends UsageLogRow {
  /** 该调用命中的数据面端点。 */
  endpoint: string;
  /** 为 false 表示网关内部开销（如自动路由的决策调用），不消耗配额。 */
  count_toward_quota: boolean;
  /** 请求日志行 id，仅启用请求日志采集时有值；为空时前端不渲染跳转链接。 */
  request_id: string;
}

/** UsageTurn 是 /admin/usage/turns 的一行轮次聚合；key 是轮次键（历史空键行为 r:<行 id>）。 */
export interface UsageTurn {
  key: string;
  source: "header" | "inferred" | "single";
  turn_id: string;
  started_at: string;
  ended_at: string;
  duration_ms: number;
  api_key_id: ID;
  user_id: ID;
  group_id: ID;
  call_count: number;
  success_count: number;
  failure_count: number;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  prompt_cache_read_tokens: number;
  prompt_cache_write_tokens: number;
  /** 轮次内结算币种金额合计（纳元十进制字符串）。 */
  cost_platform_nanos: string;
  calls: UsageTurnCall[];
}

/** UsageTurnsResponse 是 /admin/usage/turns 的响应体；model 币种金额只在 calls 中逐条给出。 */
export interface UsageTurnsResponse {
  turns: UsageTurn[];
  total: number;
  page: number;
  page_size: number;
  /** 结算币种，轮次金额合计与调用行结算费用都用它。 */
  currency: string;
}

export type GroupBy = "date" | "model" | "key" | "user" | "group";

export type DashboardGroupBy = "date" | "model" | "key" | "user" | "group" | "agent" | "endpoint" | "status_code";

/** UsageDashboardRow 是 /admin/usage/dashboard 的一行；仅 request_count 必有，维度字段显式序列化。 */
export interface UsageDashboardRow {
  date?: string;
  provider_model_id?: ID;
  service_model_id?: ID;
  api_key_id?: ID;
  user_id?: ID;
  group_id?: ID;
  agent?: string;
  endpoint?: string;
  status_code?: number;
  request_count: number;
  success_count?: number;
  failure_count?: number;
  prompt_tokens?: number;
  prompt_cache_read_tokens?: number;
  prompt_cache_write_tokens?: number;
  total_tokens?: number;
  completion_tokens?: number;
  latency_sum_ms?: number;
  timed_requests?: number;
  /** 平台结算币种金额（纳元十进制字符串）。 */
  cost_platform_nanos?: string;
}

/** UsageDashboardTotals 是完整过滤集合的合计；金额为十进制字符串，status_code 维度仅含 request_count。 */
export interface UsageDashboardTotals {
  request_count: number;
  success_count?: number;
  failure_count?: number;
  prompt_tokens?: number;
  prompt_cache_read_tokens?: number;
  prompt_cache_write_tokens?: number;
  total_tokens?: number;
  completion_tokens?: number;
  latency_sum_ms?: number;
  timed_requests?: number;
  cost_platform_nanos?: string;
}

export interface UsageDashboardResponse {
  group_by: DashboardGroupBy;
  platform_currency: string;
  row_count: number;
  coverage_start: string | null;
  rows: UsageDashboardRow[];
  totals: UsageDashboardTotals;
}

export interface UsageFilter {
  start?: string;
  end?: string;
  user_id?: number;
  group_id?: number;
  api_key_id?: number;
  provider_model_id?: number;
  service_model_id?: number;
}

export interface ConnectivityResult {
  ok: boolean;
  latency_ms?: number;
  /** 上游真实返回的助手文本（探测要求模型回一个 hello）。 */
  reply?: string;
  /** 上游自报的请求 id 与模型名，便于和上游日志对齐。 */
  upstream_id?: string;
  upstream_model?: string;
  error_kind?: string;
  message?: string;
}

export interface ImportDetail {
  kind: string;
  ref: string;
  action: string;
  message?: string;
}

export interface ImportResult {
  dry_run: boolean;
  summary: { created: number; skipped: number; errors: number };
  details: ImportDetail[];
}

export type QuotaUnit = "token" | "cost";

export interface QuotaRule {
  mode: "day" | "month" | "year" | "custom";
  limit: number;
  soft_limit?: number;
  unit?: QuotaUnit;
  start?: number;
  end?: number;
  refresh?: "daily" | "monthly" | "yearly" | "none";
}

export interface QuotaRuleUsage {
  rule_index: number;
  mode: "day" | "month" | "year" | "custom";
  limit: number;
  unit: QuotaUnit;
  used: string;
  active: boolean;
  period_start: number | null;
  period_end: number | null;
}

export interface QuotaUsageResponse {
  user_id: ID;
  usages: QuotaRuleUsage[];
}

/** QuotaRequestStatus 是提额申请单的派生状态：跨月未审批的 pending 会呈现为 expired。 */
export type QuotaRequestStatus = "pending" | "approved" | "rejected" | "withdrawn" | "expired";

/** QuotaRequest 是一个月内为某个用户或项目追加月度配额的申请单。 */
export interface QuotaRequest {
  id: ID;
  target_user_id: ID;
  target_type: string;
  target_name: string;
  requester_user_id: ID;
  requester_name: string;
  month: string;
  unit: QuotaUnit;
  amount: number;
  reason: string;
  status: QuotaRequestStatus;
  routed_group_id: ID;
  routed_group_name: string;
  approver_user_id: ID;
  approver_name: string;
  approver_note: string;
  created_at: string;
  decided_at: string | null;
}

/** MonthlyIncrease 是目标当前业务月可追加月度配额的资格与已批准金额。 */
export interface MonthlyIncrease {
  eligible: boolean;
  unit: QuotaUnit;
  limit: number;
  approved_amount: number;
}

/** QuotaRequestListResponse 对齐 GET /api/user/quota-requests。 */
export interface QuotaRequestListResponse {
  requests: QuotaRequest[];
  monthly_increase: MonthlyIncrease;
  platform_currency: string;
}

/** AdminQuotaRequestListResponse 对齐 GET /admin/quota-requests。 */
export interface AdminQuotaRequestListResponse {
  requests: QuotaRequest[];
  platform_currency: string;
}

/** 分组共享配额的实时规则用量。 */
export interface GroupQuotaUsageResponse {
  group_id: ID;
  usages: QuotaRuleUsage[];
}

/** 管理端预算页的四层预算规则窗口与已用量。 */
export interface BudgetUsageOverview {
  global: QuotaRuleUsage[];
  groups: { group_id: ID; usages: QuotaRuleUsage[] }[];
  users: { user_id: ID; usages: QuotaRuleUsage[] }[];
  keys: { api_key_id: ID; usages: QuotaRuleUsage[] }[];
}

/** 网关构建信息，对齐 GET /version（公开端点，无需鉴权）。 */
export interface BuildInfo {
  version: string;
  commit: string;
  build_time: string;
  dirty: boolean;
  go_version: string;
  started_at: string;
}

/** 策略配置字段；type 决定控件类型（string/int/bool/enum/model/json/keyword_rules）。 */
export interface RouterStrategyField {
  key: string;
  type: "string" | "int" | "bool" | "enum" | "model" | "json" | "keyword_rules";
  /** 仅 type=model 有意义：上游目录按该 mode 过滤（chat / decisions）。 */
  model_mode?: "chat" | "decisions";
  title: string;
  description?: string;
  default?: unknown;
  enum?: string[];
  min?: number;
  max?: number;
  required?: boolean;
}

/** 策略分类：simple 不分析请求内容、本地选择候选；auto 按请求内容自动选择候选。 */
export type StrategyCategory = "simple" | "auto";

export interface RouterStrategy {
  name: string;
  category: StrategyCategory;
  title: string;
  description?: string;
  fields: RouterStrategyField[];
  /** 候选边来源：derived 表示候选边由策略配置自动派生，WebUI 应隐藏候选边编辑；缺省视作 manual。 */
  candidate_source?: "manual" | "derived";
}

/** 决策路由的难度层级；id 稳定用于候选边引用，name 可改。 */
export interface RouterTier {
  id: string;
  name: string;
  description?: string;
}

/**
 * ServiceModel 是下游对外模型服务（`service_models`）：稳定的对外名 + 一份路由策略配置。
 * name 只作展示；name_key 由 name 归一化派生、只读，是数据面唯一匹配键。
 * 能力声明仅供 /v1/models 展示，不参与网关强制。
 */
export interface ServiceModel {
  id: ID;
  /** 资源种类：down（下游模型）；协议值输出在 protocol_type，down 行为空串。 */
  kind?: string;
  protocol_type?: string;
  /** 只读模型类型，由直接 up 候选的上游协议族派生；仅列表响应返回。 */
  mode?: "chat" | "embedding" | "decisions" | "rerank";
  name: string;
  /** 只读派生列：由 name 归一化生成（小写、trim、`/`/`:` → `-`）。 */
  name_key: string;
  display_name: string;
  description: string;
  enabled: boolean;
  /** 全局别名：客户端可用来替代对外名的其它模型名；未配置时为空数组。 */
  aliases: string[];
  routing_strategy: string;
  /** 策略私有配置 JSON 原文，形状由策略的 Describe/ValidateConfig 决定。 */
  routing_strategy_args: string;
  /** 路由决策频率：every_request / per_message / per_session；空值按 every_request。 */
  classification_frequency?: string;
  context_window: number;
  max_output_tokens: number;
  supports_image: boolean;
  effort_levels: string[];
  created_at: string;
  updated_at: string;
}

/** 新建下游模型；enabled 缺省为 true，策略配置缺失时按策略默认值补齐。 */
export interface ServiceModelInput {
  name: string;
  display_name?: string;
  description?: string;
  enabled?: boolean;
  /** 逗号分隔文本解析出的别名数组；PUT 时传空数组表示清空（缺省表示不改）。 */
  aliases?: string[];
  routing_strategy: string;
  routing_strategy_args: string;
  classification_frequency?: string;
  context_window?: number;
  max_output_tokens?: number;
  supports_image?: boolean;
  effort_levels?: string[];
}

/**
 * ServiceModelTarget 是下游模型到上游模型的关联边，承载顺序元数据。
 * 候选边 (service_model_id, provider_model_id) 唯一；
 * 定序统一按 (priority, provider_model_id)。
 */
export interface ServiceModelTarget {
  id: ID;
  service_model_id: ID;
  provider_model_id: ID;
  priority: number;
  enabled: boolean;
  /** 所属层级 id；空串表示未分配（仅非 decision 策略允许）。 */
  tier: string;
  /** 由自动创建流程生成的候选边；手工建的边为 false，且权重只存在于 routing_strategy_args。 */
  auto_created: boolean;
  created_at: string;
  updated_at: string;
}

export interface ServiceModelTargetInput {
  provider_model_id: ID;
  priority?: number;
  tier?: string;
  enabled?: boolean;
}

/**
 * ServiceModelPreview 是一次路由预览的结果。
 * 原生 primary 已删除（请求必须显式指定模型），因此没有 fallback 标志。
 */
export interface ServiceModelPreview {
  service_model_id: ID;
  strategy: string;
  provider_model_id: ID;
  model_id: string;
  model_name?: string;
  cause: string;
  detail?: Record<string, unknown>;
}

/** 请求日志列表行：对齐 GET /admin/request-logs，不含任何正文列或正文派生字段。 */
export interface RequestLogRow {
  id: string;
  created_at: string;
  method: string;
  path: string;
  model: string;
  api_key_hash: string;
  username: string;
  key_name: string;
  prompt_tokens: number;
  completion_tokens: number;
  prompt_cache_read_tokens: number;
  cost_platform_nanos: string;
  provider: string;
  provider_model_id: number;
  ttft_ms: number;
  status_code: number;
  latency_ms: number;
  stream: boolean;
  error: string;
  truncated: boolean;
}

/** 请求日志详情：对齐 GET /admin/request-logs/{id}，在列表行之上补出正文与白名单头。 */
export interface RequestLogDetail extends RequestLogRow {
  request_body: string;
  response_body: string;
  request_headers: string;
  response_headers: string;
}

export interface RequestLogsResponse {
  logs: RequestLogRow[];
  total: number;
  page: number;
  page_size: number;
}

/** 列表接口的 14 个查询参数；页面把它们放在 URL search params 里，取值均为字符串。 */
export interface RequestLogFilter {
  start?: string;
  end?: string;
  api_key_id?: string;
  api_key_hash?: string;
  model?: string;
  provider_model_id?: string;
  path?: string;
  status_code?: string;
  stream?: string;
  min_latency_ms?: string;
  max_latency_ms?: string;
  q?: string;
  page?: string;
  page_size?: string;
}

/** 审计记录的字段级差异；before/after 保留 JSON 原生类型。 */
export interface AuditLogChange {
  field: string;
  before: unknown;
  after: unknown;
}

/** 审计记录列表行：对齐 GET /admin/audit-logs 的响应行结构。 */
export interface AuditLogRow {
  id: number;
  created_at: string;
  actor_id: number;
  actor_username: string;
  action: string;
  resource_type: string;
  resource_id: number;
  resource_name: string;
  changes: AuditLogChange[];
  method: string;
  path: string;
  status_code: number;
  client_ip: string;
}

export interface AuditLogsResponse {
  logs: AuditLogRow[];
  total: number;
  page: number;
  page_size: number;
}

/** 审计记录列表与导出的 6 个筛选参数，以及列表分页参数；页面把它们放在 URL search params 里。 */
export interface AuditLogFilter {
  actor_id?: string;
  action?: string;
  resource_type?: string;
  resource_id?: string;
  start?: string;
  end?: string;
  page?: string;
  page_size?: string;
}

/** MCP 服务器的管理面响应；凭据只回 credential_id，绝不回明文。 */
export interface MCPServer {
  id: ID;
  name: string;
  alias: string;
  /** 工具名前缀，由服务端按 alias（空则 name）计算。 */
  prefix: string;
  description: string;
  transport: string;
  url: string;
  auth_mode: string;
  credential_id: ID;
  custom_headers: Record<string, string>;
  tool_allowlist: string[];
  tool_denylist: string[];
  timeout_seconds: number;
  enabled: boolean;
  created_at: string;
  updated_at: string;
}

/** 创建/局部更新/未保存表单探测共用的入参；省略字段由服务端按列默认值补齐。 */
export interface MCPServerInput {
  name?: string;
  alias?: string;
  description?: string;
  transport?: string;
  url?: string;
  auth_mode?: string;
  credential_id?: ID;
  custom_headers?: Record<string, string>;
  tool_allowlist?: string[];
  tool_denylist?: string[];
  timeout_seconds?: number;
  enabled?: boolean;
}

/** 完整工具目录的一项；allowed 表示服务器级白/黑名单是否放行。 */
export interface MCPTool {
  name: string;
  description: string;
  allowed: boolean;
}

/** 工具摘要，出现在连通性探测结果里。 */
export interface MCPToolPreview {
  name: string;
  description: string;
}

/** 连通性探测结果：成功/失败都体现在 ok，HTTP 状态一律 200。 */
export interface MCPConnectionTest {
  ok: boolean;
  latency_ms: number;
  server_name: string;
  server_version: string;
  tool_count: number;
  tools_preview: MCPToolPreview[];
  error_kind: string;
  message: string;
}

/** MCP 服务器 Summary 页的完整响应；只有 health 可能为 null（从未探测）。 */
export interface MCPServerSummary {
  health: MCPProbeHealth | null;
  calls: MCPCallSummary;
  authorizations: MCPKeyAuthorization[];
}

/** 最近一次探测的健康缓存结果；失败时 error_kind 非空且 tool_count 为 0。 */
export interface MCPProbeHealth {
  probed_at: string;
  ok: boolean;
  latency_ms: number;
  tool_count: number;
  error_kind: string;
}

/** 区间内的调用汇总；失败率由前端按 error_calls / total_calls 计算。 */
export interface MCPCallSummary {
  total_calls: number;
  error_calls: number;
  avg_latency_ms: number;
  by_tool: MCPToolCallStat[];
  by_error_kind: MCPErrorKindStat[];
  recent_failures: MCPRecentFailure[];
}

/** 按工具分组的调用统计；早期失败可能没有工具名（空串）。 */
export interface MCPToolCallStat {
  tool_name: string;
  calls: number;
  errors: number;
  avg_latency_ms: number;
}

/** 按错误类型分组的失败统计；error_kind 为空串表示上游工具返回错误。 */
export interface MCPErrorKindStat {
  error_kind: string;
  calls: number;
}

/** 最近失败明细；密钥/所有者名称缺失时为空串，由前端回退显示 #id。 */
export interface MCPRecentFailure {
  created_at: string;
  tool_name: string;
  namespaced_tool_name: string;
  error_kind: string;
  api_key_id: ID;
  api_key_name: string;
  user_id: ID;
  user_name: string;
  user_type: string;
  latency_ms: number;
  request_id: string;
}

/** 当前有效的一条密钥授权及其所有者。 */
export interface MCPKeyAuthorization {
  api_key_id: ID;
  api_key_name: string;
  api_key_prefix: string;
  api_key_enabled: boolean;
  user_id: ID;
  user_name: string;
  user_type: string;
  allowed_tools: string[];
}

/** 密钥级 MCP 授权；allowed_tools 为空数组表示该服务器的全部工具。 */
export interface KeyMCPServerGrant {
  server_id: ID;
  /** 服务端补出的只读字段；提交时只需 server_id 与 allowed_tools。 */
  name?: string;
  prefix?: string;
  allowed_tools: string[];
}

/** 密钥级 Agent 授权；提交时只需 agent_id。 */
export interface KeyAgentGrant {
  agent_id: ID;
  /** 服务端补出的只读字段。 */
  name?: string;
}

/** Agent 卡片里的技能条目（仅列出界面需要的字段，其余原样透传）。 */
export interface AgentSkill {
  id?: string;
  name?: string;
  description?: string;
  [key: string]: unknown;
}

/** Agent 卡片的对外视图（discover 的 public_card；其余字段原样透传）。 */
export interface AgentCard {
  name?: string;
  description?: string;
  version?: string;
  protocolVersion?: string;
  skills?: AgentSkill[];
  capabilities?: Record<string, unknown>;
  [key: string]: unknown;
}

/** 注册的 Agent 对外表示；card 为上游卡片原始快照。 */
export interface AgentResponse {
  id: ID;
  name: string;
  description: string;
  card_url: string;
  jsonrpc_url: string;
  protocol_version: string;
  card: AgentCard;
  card_fetched_at: string;
  auth_mode: string;
  credential_id: ID;
  timeout_seconds: number;
  enabled: boolean;
  created_at: string;
  updated_at: string;
}

/** Agent 创建/局部更新入参；省略字段由服务端按默认值补齐。 */
export interface AgentInput {
  name?: string;
  description?: string;
  card_url?: string;
  auth_mode?: string;
  credential_id?: ID;
  timeout_seconds?: number;
  enabled?: boolean;
}

/** 保存前探测结果：public_card 为接口地址替换成当前网关后的对外卡片。 */
export interface AgentDiscoverResponse {
  card: AgentCard;
  public_card: AgentCard;
  jsonrpc_url: string;
  protocol_version: string;
}

/** Agent 最近一次探测的健康缓存；从未探测时 summary.health 为 null。 */
export interface AgentProbeHealth {
  probed_at: string;
  ok: boolean;
  latency_ms: number;
  skill_count: number;
  /** 探测成功时空串；失败时属于健康错误封闭集合。 */
  error_kind: string;
}

/** 按方法分组的调用统计。 */
export interface AgentMethodStat {
  method: string;
  calls: number;
  errors: number;
  avg_latency_ms: number;
}

/** 失败调用按错误类型分组的计数。 */
export interface AgentErrorKindStat {
  error_kind: string;
  calls: number;
}

/** 最近失败明细（不含请求/响应正文）。 */
export interface AgentRecentFailure {
  created_at: string;
  method: string;
  error_kind: string;
  status_code: number;
  api_key_id: ID;
  api_key_name: string;
  user_id: ID;
  user_name: string;
  user_type: string;
  latency_ms: number;
  request_id: string;
}

/** Agent 调用汇总；失败率由前端用 error_calls / total_calls 计算。 */
export interface AgentCallSummary {
  total_calls: number;
  error_calls: number;
  avg_latency_ms: number;
  by_method: AgentMethodStat[];
  by_error_kind: AgentErrorKindStat[];
  recent_failures: AgentRecentFailure[];
}

/** 密钥级 Agent 授权视图；授权为整台 Agent 粒度。 */
export interface AgentKeyAuthorization {
  api_key_id: ID;
  api_key_name: string;
  api_key_prefix: string;
  api_key_enabled: boolean;
  user_id: ID;
  user_name: string;
  user_type: string;
}

/** GET /admin/agents/{id}/summary 响应。 */
export interface AgentSummary {
  health: AgentProbeHealth | null;
  calls: AgentCallSummary;
  authorizations: AgentKeyAuthorization[];
}

/** 站内通知列表项：read_at 为空表示未读；邮件通道状态不对外返回。 */
export interface NotificationItem {
  id: number;
  type: string;
  title: string;
  body: string;
  link: string;
  read_at: string | null;
  created_at: string;
}

/** 通知列表响应：total 按 status 过滤，unread_count 为本人未读总数。 */
export interface NotificationList {
  notifications: NotificationItem[];
  total: number;
  unread_count: number;
  page: number;
  page_size: number;
}

/** showback 项目维度行：cost 为后端固定小数位金额字符串，前端不重算。 */
export interface ShowbackProjectRow {
  project_id: ID;
  project_name: string;
  cost: string;
}

/** showback 分组维度行：direct_cost 为直属成本，subtree_cost 含子树汇总。 */
export interface ShowbackGroupRow {
  group_id: ID;
  group_name: string;
  parent_group_id: ID;
  direct_cost: string;
  subtree_cost: string;
}

/** GET /admin/finops/showback 报告顶层字段；scope 决定 rows 的行类型。 */
export interface ShowbackReportBase {
  scope: string;
  period: string;
  period_start: string;
  period_end: string;
  generated_at: string;
  currency: string;
}

/** 项目维度 showback 报告。 */
export interface ShowbackProjectReport extends ShowbackReportBase {
  scope: "project";
  rows: ShowbackProjectRow[];
}

/** 分组维度 showback 报告。 */
export interface ShowbackGroupReport extends ShowbackReportBase {
  scope: "group";
  rows: ShowbackGroupRow[];
}
