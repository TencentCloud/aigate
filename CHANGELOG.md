# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.4.0] - 2026-12-27

### ⚠️ Breaking

**Provider protocols are stored as a JSON array, with no compatibility for old bare-string
rows.** `ai_model.protocol_type` now holds a JSON string array (for example
`["anthropic-messages","openai-completions"]`; `down` rows stay `""`). A legacy bare-string,
unknown, mixed-family or otherwise malformed value is ignored on read, so the row does not enter
any candidate set; rebuild the database from the updated `sql/init.sql` when upgrading.

- **Admin API.** Model create/update/list, model-group and import payloads use the
  `protocol_types` array instead of the scalar `model_type` field; empty, unknown and mixed-family
  arrays are rejected, and duplicate values are deduplicated. Upstream `discover` keeps its scalar
  `model_type` probe parameter.
- **Data plane.** Forwarding selects a protocol from the row's list for each ingress; the three
  chat protocols share one base URL, a trailing `/` is trimmed, and a trailing version segment
  (`/v1`, `/v4`, ...) is kept while bare hosts get `/v1` before the protocol path is appended.

**Routing target scope removed.** Candidate edges no longer carry `scope` / `scope_id`; a
downstream name resolves over all its enabled target edges, with `priority` only as an ordering
hint. The fields are gone from admin target responses and requests (unknown fields in old
payloads are ignored, so existing callers keep working), from the import contract, and from
`sql/init.sql`. MySQL upgrades must stop the old binary, run
`sql/20261223-remove-routing-scope.sql` (it first keeps one edge per
`(router_id, upstream_id, deleted_at)` group: lowest `priority`, then lowest `id`, and renumbers
active priorities per router before rebuilding the unique key), then start the new binary.

**User access tokens are self-service.** `POST /admin/users` now requires both `email` and
`password` and no longer issues or returns an access token; `POST /admin/users/{id}/rotate` and
`api_token_prefix` are removed from the API, user responses and the schema. Users query and
regenerate their own `gk-…` token through `GET /api/user/token` and `POST /api/user/token`
(CLI: `aigatectl self token get` / `self token rotate`); existing tokens stay valid until their
owner regenerates them. MySQL upgrades must run `sql/20261225-user-access-token.sql` (drops
`users.api_token_prefix` and replaces the unique `uk_users_api_token_hash` index with the
non-unique `idx_users_api_token_hash` index) before starting the new binary. The CLI subcommand
`users rotate` is removed; use `self token get` / `self token rotate` for your own token.

**Global budget metering unit.** `settings` gains a `quota_unit` column
(`token` | `cost`, effective default `token`). MySQL upgrades must stop the old binary, run
`sql/20261225-quota-unit.sql`, then start the new binary (fresh installs use `sql/init.sql`;
SQLite auto-migrates). On startup the program scans every budget rule scope and resolves the
unit: no rules → `token`, all rules sharing one unit → that unit; rules in both units, or rules
conflicting with an already-set value, fail startup with an error listing the conflicting
fields as `field(unit)` — limits are never silently rewritten. Switching the unit while any
budget rule still exists outside the settings rule fields supplied in the same request returns
`400 quota_unit cannot be changed while quota rules exist in <field list>` (a `limit=-1` rule
counts; `[]` and empty strings do not): clear the existing budget rules first, or replace the
settings rules in the same request. Token and amount limits are never converted. The model
daily quota `quota_day` is unchanged and remains a token count.

**Personal usage logs expose only the service-model-safe view.** `GET /api/user/usage/logs` now
returns only `count_toward_quota=true` rows and exactly the 17 user-safe fields `id`, `user_id`,
`group_id`, `api_key_id`, `service_model_id`, `service_model_name`, `agent`, `prompt_tokens`,
`completion_tokens`, `total_tokens`, `prompt_cache_read_tokens`, `prompt_cache_write_tokens`,
`status_code`, `latency`, `currency`, `cost_platform_nanos`, and `created_at`. The
provider-side fields `provider_model_id`, `provider`, `model`, `cost_vendor_nanos`, and
`count_toward_quota` are removed and `service_model_name` is added (resolved from the service
model table, empty when not found). The `provider_model_id` query filter, `page`/`page_size`
pagination, newest-first ordering, and row-level isolation are unchanged. `/admin/usage/logs`,
`summary`, and `by-model` keep their existing contracts; clients that read the removed fields
must switch to the service-model fields.

**Secure-by-default startup.** Without `-dev`, a missing master key refuses startup
(`master key is required unless -dev is set: ...`), and `-allow-private-upstreams` defaults to
`false` unless the flag or `AIGATE_ALLOW_PRIVATE_UPSTREAMS` is explicitly set. Previously a
missing master key fell back to plaintext storage and private/loopback upstreams were allowed by
default; deployments relying on those defaults must pass `-dev` (or set `AIGATE_DEV=true`) or
configure `-master-key` and `-allow-private-upstreams=true` explicitly.

**Key-versioned ciphertexts (`enc:v2:`).** New and re-sealed secret values are written as
`enc:v2:<key-id>:...` and only open with the matching current or previous master key. Existing
`enc:v1:` values remain readable with the configured master key. Mixed 0.3.0/0.4.0 deployments are
not supported because 0.3.0 cannot read `enc:v2:` values: upgrade every instance to 0.4.0 first,
then rotate the master key.

**Compose has no default tokens and requires a master key.** `docker-compose.yml` now uses
`ghcr.io/tencentcloud/aigate:0.4.0`, requires `AIGATE_MASTER_KEY`
(`${AIGATE_MASTER_KEY:?set AIGATE_MASTER_KEY (openssl rand -hex 32)}`), and drops the
`dev-admin-token` default of `AIGATE_INIT_ADMIN_TOKEN` (`${AIGATE_INIT_ADMIN_TOKEN:-}`), so a
first start with an empty init token generates and prints one instead of accepting a known token.

### Added

- **Usage reconciliation report and dead-letter retry.** New admin endpoint
  `GET /admin/usage/reconciliation` returns a JSON report over the durable usage ledger
  (`llm_usage_logs`), quota reservations (`quota_reservations` / `quota_reservation_items`) and
  the projection outbox (`usage_outbox`): ledger row counts (total / counted toward quota /
  excluding quota), token and platform-amount totals, unpriced (`price_id = 0`) row count;
  reservation status counts, in-flight reserved amount, estimation overshoot count and total,
  and overdue active leases; pending/dead outbox counts with up to 20 dead-letter samples
  (`usage_id`, `attempts`, `last_error`, `updated_at`); and consistency anomalies (`settled`
  missing `usage_id` or its ledger row, `released`/`expired` still linked to a ledger row,
  `active` past `expires_at`). Optional `start`/`end` query parameters (half-open UTC;
  `YYYY-MM-DD` in the business time zone or RFC 3339) filter only the ledger section; the
  reservation and outbox sections reflect the current state. New admin endpoint
  `POST /admin/usage/outbox/retry` moves matching `dead` outbox rows back to `pending`
  (resetting `attempts` and scheduling them now); the optional JSON body
  `{"usage_ids": [...]}` limits the retry, and an omitted body, empty array or `null` retries
  all dead rows; it returns `{"retried": n}`. Wrapped by `aigatectl usage reconciliation`
  (`--start`/`--end`) and `aigatectl usage outbox-retry` (`--data`), documented in the API/CLI
  references and `docs/openapi.yaml`.


- **Durable usage ledger and hard-budget reservations.** Successful requests are now booked
  before their success terminal: the `llm_usage_logs` row (including the pricing result) and
  the settlement of the request's quota reservation commit in one database transaction before
  a non-streaming success body is written, before the final SSE success event is released, and
  before a background Responses job is marked `completed`. Accounting failures make
  non-streaming requests return `503`, keep streaming requests from emitting a success
  terminal, and mark background jobs failed. Hard budgets (Org `global`, model daily, group
  ancestor chain, user/project, key; `token` and `cost` units) are reserved at admission as
  `booked + in-flight reservations + estimate <= limit`, serialized on shared
  `quota_buckets` row locks so concurrent replicas on MySQL do not oversell; the estimate is
  input estimate plus the request's `max_tokens` output reserve (default `1024`) and is not
  capped by the limit. New tables `quota_buckets`, `quota_reservations`,
  `quota_reservation_items` and `usage_outbox`; `llm_usage_logs` gains nullable `usage_id`
  (`VARCHAR(64)`, unique idempotency key; legacy rows keep `NULL`). Derived projections (daily
  dimension tables, legacy daily summary, User-Agent sample) run asynchronously through the
  outbox with idempotent claim/`done` transactions, exponential retry
  (`min(5s * 2^(attempts-1), 5m)`), a 10-attempt dead-letter limit and admin/CLI re-drive.
  Fixed defaults: reservation lease TTL `2m` with heartbeat renewal every TTL/3 (~40s);
  admission/release/settlement transaction retries `3`; outbox poll `1s`, batch `50`, claim
  lease `1m`, maintenance `1m`, bucket/terminal-reservation/`done`-outbox retention `7d`.
  Amounts that cannot be computed are still booked as zero/partial values (never dropped): no
  effective price or a pricing failure gives zero amounts and `price_id = 0` (the reconciliation
  report's unpriced rows), while a missing FX rate keeps the model-currency amount and sets only
  the platform amount to zero (the row may keep a non-zero `price_id`).

- **FinOps cost alerts (burn rate and daily spike).** `GET/PUT /admin/settings` gain four fields:
  `cost_alert_enabled` (bool, default `true`), `cost_burn_threshold_percent` (1..100, default
  `90`), `cost_spike_multiplier` (1..1000, default `2`) and `cost_spike_min_amount` (whole
  settlement-currency units, `>= 0`, default `1`); invalid values reject the whole settings update
  (`400 cost_burn_threshold_percent must be between 1 and 100`,
  `cost_spike_multiplier must be between 1 and 1000`,
  `cost_spike_min_amount must not be negative`). A new evaluator starts with the gateway (one
  immediate pass, then every 5 minutes, fixed and off the request path) and emits the existing
  `alert.triggered` / `alert.resolved` events with `kind = cost_burn_rate` or `kind = cost_spike`
  on the signed webhook channel, turning the same payload into admin in-site notifications (and
  the email mirror when SMTP is configured) with dedicated cost titles. Burn-rate alerts cover
  only two scopes' `cost` budget rules (`user_groups.global_token_quota_rules` over the subtree,
  project `users.token_quota_rules` over the project; site global/default, ordinary-user, group
  member default and key rules are not evaluated), wait for 10% of the window, trigger when
  projected end-of-window spend reaches `budget × threshold_percent / 100`, notify once per
  window, and resolve when a later evaluation no longer hits or the window/rule disappears. Spike
  alerts compare the previous complete business day with the 7-day average baseline for every
  active group and project (`baseline > 0`, target strictly above `baseline × multiplier`, target
  at least `min_amount`), stay active across consecutive hit days without re-notifying, and
  reopen only on a later hitting day. Groups and projects gain nullable `cost_spike_multiplier` /
  `cost_spike_min_amount` override fields (omitted keeps, explicit `null` clears, a number
  replaces; admin-only with `403 only admin can update cost alert overrides`; stored in the new
  `finops_alert_overrides` table), and alert dedup state lives in the new `finops_alert_states`
  table. With `cost_alert_enabled=false` both evaluations are skipped without touching existing
  state rows or emitting resolve events; on graceful shutdown the evaluator stops before the
  webhook/notification machinery is torn down. MySQL upgrades must stop the old binary, run
  `sql/20261227-finops.sql` (adds the four `settings` columns and the two tables; the
  `ALTER TABLE` is not idempotent, the two `CREATE TABLE IF NOT EXISTS` statements are), then
  start the new binary; fresh installs use the updated `sql/init.sql`, and SQLite picks the
  changes up at startup through AutoMigrate. No new CLI command or configuration flag is added
  for alerting.
- **Monthly project and group showback report.** New admin-only `GET /admin/finops/showback`
  (`scope=project|group`, optional `period=YYYY-MM` defaulting to the current business month,
  optional `format=json|csv` defaulting to `json`) returns the settlement-currency cost of the
  business-time-zone natural month `[period_start, period_end)` as UTC RFC3339 bounds with
  `generated_at` and `currency`: project rows (`project_id`, `project_name`, `cost`) for current
  projects with nonzero cost ordered by id, and group rows in group-tree preorder with
  `direct_cost` and `subtree_cost` plus a final `group_id=0` `"未归属"` row for unallocated cost.
  Amounts are fixed 9-decimal strings covering the full usage ledger (including rows with
  `count_toward_quota=false`); `format=csv` returns the same rows as a
  `showback-projects-<period>.csv` / `showback-groups-<period>.csv` attachment with the period
  bounds, generation time and currency repeated per row. Parameters validate in `scope` →
  `period` → `format` order with `400 scope must be project or group` / `400 period must be
  YYYY-MM` / `400 format must be json or csv` before any download header is written.
  `aigatectl finops showback` wraps the endpoint (159 commands in total). The WebUI adds a FinOps
  cost report page under Billing (`/ui/finops`) with a month picker, project and group tables and
  two CSV export buttons; the Settings page gains a cost-alert card (switch, threshold,
  multiplier, minimum) and the project/group edit dialogs gain the spike override inputs for
  admins (showing the inherited global values while an override is blank). API details are in
  docs/API.md §3.19 and docs/API.zh-CN.md §3.19; schema is in
  docs/er-diagram.md.
- **Agent summary page.** Clicking an Agent name in `/ui/agents` opens a read-only summary at
  `/ui/agents/:agentId`: basic info, card skills, the latest card-probe health, the current key
  authorizations (whole-Agent granularity, no tool scope), and interval call totals (default last
  7 days; tabs by method, by error kind, and the recent 50 failures; a failure row is
  `is_error = true OR error_kind <> ''`). The small refresh icon on the health card re-runs
  `POST /admin/agents/{id}/refresh`; a failed refresh keeps the old card snapshot while recording
  the failed health. The Agent detail and the summary are fetched separately so either reports
  its own error and can be retried independently, while the health, call totals, and key
  authorizations in the summary response come from the same request and fail together; the raw
  card JSON and credential values are never shown. Backed by the new read-only
  `GET /admin/agents/{id}/summary` endpoint
  (optional `start` / `end`, `YYYY-MM-DD` in the business time zone or RFC 3339; both omitted
  means no time bound; `health` is `null` until the first probe), wrapped by the new
  `aigatectl agent summary` command. `agents` gains the five `last_probe_*` columns
  (`last_probe_at` / `last_probe_ok` / `last_probe_latency_ms` / `last_probe_skill_count` /
  `last_probe_error_kind`) plus the `agent_calls (agent_id, created_at)` index; health is written
  in the same INSERT on create (a failed health write fails the whole create) and cleared in the
  same UPDATE when a connection field changes (so a failed write fails that update too); the
  conditional health write-back after the update and the success/failure health writes on refresh
  are best-effort — a failed write only logs and never changes the response or status code — and
  refresh failures record failed health unless the request was cancelled. MySQL upgrades must run
  `sql/20261226-agent-summary.sql` (adds the five `agents` columns and the `agent_calls` index);
  the script is not idempotent — re-running it fails on the already-existing column or index.
  Fresh installs use the updated `sql/init.sql`, and SQLite picks the changes up at startup
  through AutoMigrate.
- **MCP server summary page.** Clicking an MCP server name in `/ui/mcp` opens a read-only summary
  at `/ui/mcp/:serverId`: basic info, the latest probe health, the full tool catalog, current key
  authorizations (empty `allowed_tools` = all tools), and interval call totals (default last 7
  days; tabs by tool, by error kind, and recent 50 failures; a failure row is
  `is_error = true OR error_kind <> ''`). The summary blocks and the tool catalog load and fail
  independently, and `custom_headers` and credential values are never shown. It is backed by the
  new read-only `GET /admin/mcp/servers/{id}/summary` endpoint (`health` is `null` until the first
  probe and an object thereafter; optional `start` / `end`, `YYYY-MM-DD` in the business time zone
  or RFC 3339; both omitted means no time bound; date-form `end` includes that day, so the range
  is half-open `[start, end)`), wrapped by the new `aigatectl mcp summary`
  command. Saved-server probes (`POST /admin/mcp/servers/{id}/test`) now persist the latest probe
  health (`last_probe_at` / `last_probe_ok` / `last_probe_latency_ms` / `last_probe_tool_count` /
  `last_probe_error_kind`); the cache write is best-effort and never changes the probe response,
  unsaved-form probes and tool catalog fetches do not write it, and changing a connection field
  clears it back to "never probed". MySQL upgrades must run `sql/20261226-mcp-summary.sql` (adds
  the five `mcp_servers` columns and the `mcp_tool_calls (mcp_server_id, created_at)` index); the
  script is not idempotent — re-running it fails on the already-existing column or index. Fresh
  installs use the updated `sql/init.sql`, and SQLite picks the changes up at startup through
  AutoMigrate.
- **Audit log CSV export and WebUI viewer.** Admin write-operation audit logs can be streamed as
  a CSV attachment through `GET /admin/audit-logs/export` and `aigatectl audit-logs export`, and
  viewed in the WebUI audit log page at `/ui/audit-logs`.
- **MCP tool catalog shortcuts.** The MCP server drawer adds "Allow all" and "Deny all"
  buttons that write every fetched tool into `tool_allowlist` or `tool_denylist` and clear the
  other list.
- **MCP page shows the downstream endpoint.** The MCP servers page displays the Agent connection
  URL (`<current origin>/mcp`) together with the `x-api-key` / Bearer key hint and the
  `/mcp/<name>` single-server form.
- **MCP upstream Bearer authentication.** MCP servers accept `auth_mode=bearer`: it resolves the
  first header secret from the referenced credential and sends `Authorization: Bearer <value>`
  (an existing `Bearer ` prefix is kept, and the secret item's `key` name is ignored), so a
  credential created from the WebUI API Key form works directly with GitHub Copilot and other
  Bearer-only upstreams. `credential` remains for custom header names. The WebUI MCP server form
  adds the "Bearer token" auth mode. Upstream HTTP 401/403 responses are now classified as
  `unauthorized` with the message `upstream rejected credential` instead of `unreachable`.
- **Monthly quota increase requests.** Users and project administrators can request an extra
  amount for the current month's monthly quota; the new `quota_requests` table stores requests
  targeting a user or project row with the submitted unit, amount, reason, business month and
  routed approval group. User-plane endpoints `GET/POST /api/user/quota-requests` list requests
  together with the current-month `monthly_increase` eligibility (`eligible`, `unit`, `limit`,
  `approved_amount`) and create a request, and `POST /api/user/quota-requests/{id}/withdraw`
  withdraws the caller's still-pending request; `project_admin` targets a bound project with
  `?project_id=` and `admin` may read another user's requests with `?user_id=`, while creation
  targets the caller or that project. Admin endpoints `GET /admin/quota-requests` and
  `POST /admin/quota-requests/{id}/approve|reject` list requests and approve or reject them with
  an optional `note`; `admin` sees every request while `group_admin` sees only
  requests routed to a group it currently administers (exact match, no subtree), and a request can
  never be decided by its own requester. Approving makes the requested amount count toward the
  target's current-month monthly quota without rewriting the stored rules, and records an audit
  entry; previous-month pending requests report as `expired`. CLI adds
  `aigatectl quota-requests list/approve/reject` and
  `aigatectl self quota-requests list/create/withdraw`. WebUI adds the request/withdraw section to
  My quota (also reused on the project detail page) and an admin "Quota requests" review page at
  `/ui/quota-requests`, exposed to `group_admin` as well. MySQL upgrades must run
  `sql/20261225-quota-increase-request.sql` before upgrading the binary; fresh installs from the
  updated `sql/init.sql` already contain the new table and must not run it (SQLite picks it up at
  startup through AutoMigrate).
- **Provider logos in the WebUI.** Provider rows on `/ui/providers` show the brand logo of
  recognized vendors instead of the two-letter initials tile; unrecognized names keep the
  initials fallback. Four official brand SVGs (Groq, Together AI, Fireworks AI, OpenRouter)
  join the brand icon set so every built-in catalog provider resolves to an icon.
- **Global budget metering unit.** New `settings.quota_unit` (`token` | `cost`, effective
  default `token`) fixes the metering unit of every budget rule; all rule write paths
  (settings, groups including member/shared caps, users, projects, keys and import) reject
  rules of another unit with 400 (`token` rules store no `unit`, `cost` rules must explicitly
  carry `"unit":"cost"`). `GET /admin/settings` returns `quota_unit`; `PUT /admin/settings`
  accepts it (`400 quota_unit must be token or cost` for other values), enforces the switching
  guard, accepts replacement settings rules in the same request, and records `quota_unit` in
  the settings audit entry (`aigatectl settings update` passes it through the request body).
  New `GET /api/user/me` field `quota_unit` (read-only, `token` fallback) lets the settings
  page choose the global unit and the rule editor (`QuotaRuleEditor`) follow it without a
  per-rule unit choice.
- **Notification center and email notifications.** A new `notifications` table stores in-site
  notifications per recipient; users read only their own through `GET /api/user/notifications`
  (`status=all|unread`, `page`, `page_size`), mark one as read with
  `POST /api/user/notifications/{id}/read`, and mark all as read with
  `POST /api/user/notifications/read-all`. Threshold alert trigger/resolve events notify admins
  through this channel. Email is an asynchronous mirror sent over SMTP: `GET/PUT /admin/settings`
  gain `smtp_host`, `smtp_port`, `smtp_username`, `smtp_password_set` (read-only), `smtp_from`,
  `smtp_security` (`none`/`starttls`/`tls`) and `public_base_url`, while `smtp_password` is
  write-only and encrypted at rest. Configure SMTP in the admin console under Settings → Email
  notifications with no restart, and verify with `POST /admin/settings/test-email`; in-site
  notifications keep working without SMTP. SMTP connections use the outbound SSRF protection, so
  strict mode (`-allow-private-upstreams=false`) rejects private relays.
  `-notification-retention-days` / `AIGATE_NOTIFICATION_RETENTION_DAYS` (default 90, `0` = keep
  forever) prunes old rows. MySQL upgrades must run `sql/20261225-notifications.sql`. CLI adds
  `aigatectl self notifications list/read/read-all` and `aigatectl settings test-email`  (153
  commands in total); the WebUI adds the personal notification page, the header bell with an unread
  badge, and the email-notification settings section with test email.
- **Project admin RBAC.** A new `project_admin` role (accepted by admin user create/update and
  import role validation) lets an ordinary account manage the API keys and read the quota, usage
  and allowed models of projects it is bound to. New admin-only endpoints
  `GET/PUT /admin/projects/{id}/admins` query and replace (`{"user_ids": [...]}`) the binding list;
  bindings live in the new `user_project_admins` table (MySQL upgrade:
  `sql/20261225-project-admin-rbac.sql`). New `GET /api/user/projects` lists the caller's bound
  projects, and the user-plane quota, usage, key and model endpoints accept an optional
  `project_id` selector so a `project_admin` acts on a bound project with the same validation and
  key ownership rules as the personal workspace; `project_admin` tokens cannot access any
  `/admin/*` path. CLI adds `aigatectl project-admins get/set`, `aigatectl self projects`, and
  `--project-id` on the `self quota`, `self models`, `self usage *` and `self keys *` commands.
  The WebUI adds the `project_admin` role option, the personal "My Projects" list/detail pages,
  and the admin project-administrator drawer.
- **Self-service user access token.** New user-plane endpoints `GET /api/user/token` (returns
  `{"has_token": bool}`) and `POST /api/user/token` (issues a fresh `gk-…` token and invalidates
  the previous one, returning plaintext once) let each user manage their own access token.
  `aigatectl self token get` and `aigatectl self token rotate` wrap them; the CLI now has 153
  commands.
- **Group admin RBAC.** A new `group_admin` role manages its bound groups and all descendant
  groups. New endpoints: `GET/PUT /admin/user-groups/{id}/admins` (system admin only) and
  `POST/DELETE /admin/user-groups/{id}/members`; `GET /admin/users` accepts `q` and
  `unassigned=1` for scoped searches. Groups and users gain `allowed_model_ids`; groups gain
  admin-controlled ceilings (`allowed_model_ids_cap`, `member_token_quota_cap`,
  `shared_token_quota_cap`, `rpm_limit_cap`, `tpm_limit_cap`, `max_parallel_requests_cap`).
  The data plane enforces `group allow list ∩ member allow list ∩ key binding`, and quota and
  rate limits are additionally capped by the new group ceiling columns. `group_admin` tokens can
  manage in-scope projects and project keys, while global routes stay admin-only. New CLI
  commands `aigatectl group-members add/remove` and `aigatectl group-admins get/set`, plus the
  MySQL upgrade script `sql/20261224-group-admin-rbac.sql`.
- **User login and personal console.** `users` now carry an `email` (trimmed/lowercased,
  unique across active rows) and a PBKDF2-HMAC-SHA256 `password_hash`; the new
  `user_sessions` table stores SHA-256 session token hashes with a CSRF token and 24-hour
  expiry. New endpoints: `POST /api/auth/login` (HttpOnly `aigate_session` cookie plus a
  CSRF token in the body), `POST /api/auth/logout`, `PUT /api/user/password` (change the
  password; a cookie-authenticated change keeps the current session, a Bearer change
  revokes all sessions), and `GET /api/user/models` (enabled downstream models the
  caller's keys can bind). Cookie sessions authenticate `/api/user/*` and `/admin/*`;
  `POST`/`PUT`/`PATCH`/`DELETE` require `X-CSRF-Token`. Login accepts a username or email identifier and failures share one
  `401 invalid username or password` response, rate limited per IP and per IP+identifier.
  Active regular-user usernames are unique case-insensitively; users also carry an optional
  `display_name` exposed through admin, `/api/user/me` and login responses
  (MySQL upgrade: `sql/20261225-user-profile.sql`).
  Admin user create/update accept `email`/`password` (write-only; non-clearable) and
  user responses expose `email` and `has_password`; disabling a user or changing the
  password revokes existing sessions. `aigatectl self models` and `aigatectl self password`
  wrap the new self-service endpoints. MySQL upgrades must run
  `sql/20261224-user-login.sql` before upgrading the binary.
- **Budget and usage page.** New `GET /admin/usage/budgets` returns the live window and
  consumed amount of every periodic budget rule across the site, group, user and key tiers in
  one response; `aigatectl usage budgets` wraps it. The WebUI adds a Budget & usage page under
  Billing (`/ui/budget-usage`) with four tabs, an editable site-level budget and
  RPM/TPM/concurrency form, and per-group/user/key dialogs that update their budget rules,
  rate limits and concurrency through the existing admin endpoints. Admin key list responses
  now include `max_parallel_requests`.
- **Agent context prompt policies.** New `agent_context_policies` table and `/admin/agent-context/policies`
  admin API (list/create plus detail/update/delete by id) store per-agent or global-default prompt
  rewrites: `config.prompt.system` (`keep` / `append` / `replace` / `clear`) and
  `config.prompt.user_message_suffix`. Policies apply in the data plane to
  `POST /v1/chat/completions`, `POST /v1/messages` and `POST /v1/responses` once per request,
  before routing, token budget estimation, TPM reservation and the guardrail `pre_call` stage; an
  agent-specific row takes precedence over the global default and `enabled: false` disables
  rewriting for that agent. `aigatectl agent-context list/create/get/update/delete` wrap the API
  and the WebUI gains an Agent context page. MySQL upgrades must run
  `sql/20261224-agent-context-prompts.sql` before upgrading the binary.
- **Agent context tool filtering.** Policy `config` gains optional `tools.disabled`,
  `mcp.disabled_servers` and `skills.disabled` lists. Matching tool definitions, paired
  historical calls/results, MCP server tools and skill catalog markup are trimmed from the
  upstream request context before routing, token budget estimation, TPM reservation and the
  guardrail `pre_call` stage; the admin API rejects unknown config sections or fields and blank
  list entries (`400`), and stores lists deduplicated in first-seen order. Filtering only trims
  the context sent upstream and never blocks or rejects model calls.
- **Configurable User-Agent normalization rules.** User-Agent normalization now reads the ordered
  `settings.agent_ua_rules` array (returned by `GET /admin/settings`, accepted by
  `PUT /admin/settings`) instead of hard-coded families. Each rule is `{pattern, name?}`: with no
  `name` the pattern's single capture group provides the agent canonical name; a non-empty `name`
  is a fixed name and the pattern must contain no capture groups. Rules match the full
  `User-Agent` in array order and the first rule that yields a non-empty name wins, so the
  mapping can be changed without a release. The previous built-in recognition rules ship as the
  nine initial rules seeded on the
  first startup (the column's empty string means "not yet initialized"; `[]` marks an explicit
  clear and is never re-seeded), keeping default behaviour unchanged. Invalid arrays, unknown
  fields, invalid regexes, capture-group count mismatches and non-canonical fixed names return
  `400` without storing anything; a save takes effect immediately on the writing instance and
  other instances converge within 30 seconds. The WebUI Settings page gains a rule editor.
  MySQL upgrades must run `sql/20261225-agent-ua-rules.sql` before upgrading the binary.
- **Observed User-Agent samples.** The data plane now records raw `User-Agent` strings in the new
  `agent_ua_samples` table (deduplicated byte-exactly, up to 2000 distinct values, with request
  count and first/last seen timestamps); requests predating the upgrade are not backfilled. New
  admin endpoint `GET /admin/settings/agent-ua-samples` returns
  `{"samples": [...], "rule_count": N, "limit": 2000}`, classifying every row live against the
  current `agent_ua_rules` snapshot: `match_kind` is `rule` (ordinary rule), `prefix` (the default
  catch-all rule `^([^/;(\s]+)`, i.e. the first product token) or `none`, and
  `matched_rule_index` is 0-based (`-1` for `none`). `samples` is always an array; classification
  is never stored, so saving new rules changes the next read immediately without rewriting
  history. CLI adds `aigatectl settings agent-ua-samples` (153 commands in total). MySQL upgrades
  must run `sql/20261225-agent-ua-samples.sql` before upgrading the binary; the script uses
  `CREATE TABLE IF NOT EXISTS` and is repeatable, while fresh installs from the updated
  `sql/init.sql` must not run it (SQLite auto-migrates at startup).
- **Group hierarchy.** `user_groups` gains `parent_group_id` (`0` = root group). The admin
  group API returns the field; `POST` defaults it to `0` and `PUT` omits it to keep the current
  parent or accepts `0` to root the group. A missing parent, self/descendant parent or deleting
  a group that still has active children is rejected with `400`. Group quota rules now follow
  the tree: each ancestor's `global_token_quota_rules` layer is checked root to leaf against
  that ancestor's whole-subtree usage, and user rules fall back up the chain to the first
  configured `token_quota_rules`. Group `rpm_limit`, `tpm_limit` and `max_parallel_requests`
  are member default caps inherited along the active ancestor chain instead of independent
  group-wide buckets. New `GET /admin/usage/group-tree?start=&end=` returns every active group
  with its own `direct` usage and `subtree` usage, wrapped by `aigatectl usage group-tree
  --start --end`. MySQL upgrades must run `sql/20261224-group-hierarchy.sql` before upgrading
  the binary.
- **Project summary page.** Clicking a project name in the Projects table opens a per-project
  summary showing range usage, quota balance and rule source, project-level RPM/TPM/concurrency
  limits, and a drawer to adjust the project-level quota policy; no API or database changes are
  required.
- **Group summary page.** Clicking a group name in the Groups table opens a per-group summary at
  route `/ui/groups/:groupId`, with range usage switchable between direct members and the whole
  subtree (`GET /admin/usage/summary?group_id=N&include_descendants=true`), the group's shared
  quota usage (`GET /admin/user-groups/{id}/quota`), member default policies, and a drawer that
  updates `global_token_quota_rules`, `token_quota_rules`, `rpm_limit`, `tpm_limit` and
  `max_parallel_requests` through `PUT /admin/user-groups/{id}`.
- **Administrator user summary page.** Clicking a username in the Users table opens a per-user
  summary showing periodic quota usage and rule source, user-level RPM/TPM/concurrency limits,
  range spend, request and token totals, cache hit rate, a trend chart, and daily/model/key
  breakdowns. The quota drawer edits the user's policy (inherit defaults, explicit unlimited, or
  custom token/cost rules including soft thresholds) plus RPM, TPM and concurrency; no API or
  database changes are required.
- **Service models as auto-routing judges.** The `decision` strategy's `decision_model_id` and the
  `llm` strategy's `llm_model_id` may now point at an enabled `down` service model instead of only
  an enabled `up` row. The data plane resolves the judge through that service model's own routing
  strategy to a leaf `up` row of the protocol family the strategy needs, reusing the existing depth
  and loop guards and credential fallback; judge resolution runs without a user key (no user/key
  admission rate limit, no routing decision cache), is billed with `count_toward_quota = 0`, and the
  strategy timeout covers the whole resolution. Strategy descriptors document service models as
  judges, and the WebUI judge dropdowns list all service models alongside the `model_mode`-filtered
  `up` rows.
- **Global aliases for downstream service models.** `down` rows now carry an `aliases` JSON
  string array, maintainable through `POST` / `PUT /admin/service-models` and `POST /admin/import`
  (`service_models[].aliases`; PUT omits the field to keep it, `[]` clears it). The data plane
  resolves a request `model` by `name_key` first, then by a normalized alias; routing, key
  bindings, rate limits, billing, usage logs and the response `model` all keep using the canonical
  `name`, while the request log's `model` keeps the raw name sent by the client (alias or
  canonical) — `GET /admin/request-logs?model=<canonical-name>` does not match alias requests.
  `GET /v1/models` lists the canonical name and each alias as separate entries with the
  same capability fields and mode. Canonical names and aliases share one namespace (including
  disabled rows): empty, overlong, normalized-duplicate and conflicting aliases return 400.
  MySQL upgrades must run `sql/20261223-service-model-alias.sql` before upgrading the binary.
- **Project management API and CLI.** New `GET/POST /admin/projects` and
  `PUT/DELETE /admin/projects/{id}` manage the `type='project'` rows of `users` (no schema
  change). The `Project` object exposes `id`, `name`, `group_id`, `enabled`,
  `token_quota_rules`, `rpm_limit`, `tpm_limit`, `max_parallel_requests`, `created_at`
  and `updated_at`; data-plane keys belong to a project through `api_keys.user_id`.
  Projects never receive a usable token and cannot rotate. `aigatectl projects
  list/create/update/delete` wrap the four endpoints, and the WebUI gains a Projects page
  under Access plus a project count KPI and a Top projects ranking on the dashboard;
  key and usage owner mappings include projects.
- **Prometheus metrics and built-in threshold alerting.** New `GET /metrics` endpoint
  (admin token by default; `-metrics-public=true` / `AIGATE_METRICS_PUBLIC=true` opens it for
  internal scrapes) exposes nine `aigate_` metrics — requests, duration, inflight, tokens,
  cost, upstream attempts and latency, alert state and trigger count — with low-cardinality
  labels only. Threshold rules (`-alert-config` / `AIGATE_ALERT_CONFIG` and
  `-alert-config-file` / `AIGATE_ALERT_CONFIG_FILE`) drive a cooldown state machine that
  evaluates `error_rate`, `slow_request`, `latency` and `upstream_failure_rate`; with
  `-redis-url` set, window deltas are aggregated across pods and one instance is elected
  per rule, while Redis failures fail open to local evaluation. Triggers and recoveries emit
  `alert.triggered` / `alert.resolved` through the existing signed webhook channel.
  `aigatectl metrics` wraps the endpoint with the admin token; `docs/prometheus-alert-rules.yaml`
  provides cluster-level error-rate and P99-latency rule examples.
- **Admin audit log API and CLI.** New `GET /admin/audit-logs` returns the append-only audit log
  (`admin_audit_logs`) of admin-plane write operations: actor, action, resource, method/path,
  status code, client IP and field-level before/after changes with secrets, tokens, header maps
  and credential-bearing URLs redacted. Query filters cover `actor_id`, `action`,
  `resource_type`, `resource_id`, `start`/`end` and pagination; `aigatectl audit-logs list`
  wraps the endpoint. MySQL upgrades must run `sql/20261222-admin-audit-log.sql` before
  upgrading the binary.
- **Peak hours `workdays` windows.** `peak_hours` windows may now set `workdays: true`
  instead of an explicit `days` list; the window then matches whichever days the billing
  calendar treats as working days (registered holidays do not count, registered make-up
  working days do, unregistered days fall back to Monday–Friday). `workdays: true` with a
  non-empty `days` list is rejected on write.
- **Provider protocol endpoint probing.** New `POST /admin/provider-models/probe-protocols`
  sends `POST {}` once to the Responses, Messages and Chat endpoints and returns per-endpoint
  `supported` / `status` / `error` with the confirmed protocols in priority order. A new CLI
  command `aigatectl provider-models probe-protocols` wraps it, and the provider drawer probes
  automatically when the URL and credential are set (it does not overwrite manually selected
  protocols; "Re-probe" forces the result back in).
- **Usage agent dimension.** Usage detail rows and CSV exports (`GET /admin/usage/logs`,
  `GET /admin/usage/export`) now carry an `agent` field (CSV column right after
  `provider`) normalized from the request `User-Agent` (leading product token,
  lowercased and truncated to 64 bytes; `codex*` and `deepseek-harness`/`dsh`
  families collapse to `codex` and `dsh`, `CLI/… CodeBuddy/…` collapses to
  `codebuddy-code`, `CodeBuddy`/`CodeBuddyIDE` to `codebuddy-ide`, and
  `WorkBuddy`/`CLI/… WorkBuddy/…` to `workbuddy`, while other product tokens such as
  `curl` are kept as-is; empty when the `User-Agent` is missing/unparseable or for
  historical rows).
  `GET /admin/usage/dashboard` gains
  `group_by=agent` and an `agent` filter accepted with `group_by=agent` or
  `group_by=date` (either may also combine with `endpoint`; other combinations return
  400), backed by the new `daily_usage_agents` daily aggregate table. `aigatectl usage
  dashboard` gains `--agent`, and the WebUI usage page adds an Agents tab (no "view logs"
  drill-down) and an Agent column in request logs. MySQL upgrades must run
  `sql/20261222-usage-agent.sql` before upgrading the binary.
- **Tenant hierarchy budgets, rate limits and concurrency caps.** Admin API now exposes
  Org-level `settings.global_token_quota_rules` / `global_rpm_limit` / `global_tpm_limit` /
  `global_max_parallel_requests`, per-group `global_token_quota_rules` / `rpm_limit` /
  `tpm_limit` / `max_parallel_requests`, per-user (or project) `token_quota_rules` /
  `rpm_limit` / `tpm_limit` / `max_parallel_requests`, and per-key `max_parallel_requests`.
  Usage quotas are enforced in Org → model daily → Group → User/Project → Key order, and
  RPM/TPM/concurrency caps at each tier are independent scopes that all apply. Quota rules
  accept an optional `soft_limit` that emits a `quota.soft_exceeded` webhook event (deduplicated
  per rule + window) without rejecting the request. `User.type` (`user` / `project`) adds
  project principals that cannot hold `admin` role or rotate tokens. MySQL upgrades must run
  `sql/20261222-tenant-hierarchy-quota.sql` before upgrading the binary.
- **A2A Agent gateway.** The admin API exposes `/admin/agents` (list, create, discover, get,
  update, delete, refresh) for registering upstream A2A Agents: the Agent card is discovered from
  `card_url` (a bare base URL tries `/.well-known/agent-card.json`, then
  `/.well-known/agent.json`) with `auth_mode` `none` or `credential` and a per-Agent timeout.
  The data plane publishes rewritten cards at `/a2a/{name}/.well-known/agent-card.json` and
  `.well-known/agent.json`, and forwards A2A JSON-RPC 2.0 requests at `POST /a2a/{name}` with
  `sk-ag-` key authentication, per-key Agent grants (`agents` on `PUT /admin/keys/{id}` and on
  self-service key create/update), and asynchronous call audit. `aigatectl agent
  list/create/discover/get/update/delete/refresh` mirrors the admin API. MySQL upgrades must run
  `sql/20261223-agent-gateway.sql`; `agent_calls` retention is controlled by
  `-agent-call-retention-days` (default 30, `0` = keep forever).
- **Tiered `decision` routing.** The `decision` strategy config replaces `max_candidates` with
  an ordered `tiers` list (1–32 entries of `{id, name, description}`), `fallback_tier` (a
  declared tier `id`) and optional `default_model_id` (an upstream model id). Candidate edges
  carry an optional `tier` label (target create/update/read and import `targets`); saving a
  service model validates that every enabled edge names a declared tier and that
  `default_model_id` is one of the route's edges. The decision model picks a tier (matched by
  `id`, then `name`, both case-insensitively), the cheapest candidate in that tier's pool wins
  (`llm_classifier`, `detail.tier`), an unknown tier or an empty pool falls back to
  `fallback_tier` (`tier_fallback`), and a failed decision call or an empty fallback pool uses
  `default_model` (`default_model`), otherwise `first_candidate`. A legacy config that still
  carries `max_candidates` fails with `400` (`invalid config: unknown field "max_candidates"`),
  and a config without `tiers` fails with `invalid config: tiers is required`. The WebUI service-model
  routing drawer edits tiers, fallback tier, and default model in place of the flat edge table.
  MySQL upgrades must run `sql/20261223-tiered-auto-routing.sql` before upgrading the binary.
- **Derived candidate edges for `keyword` routes.** Strategy descriptors now expose
  `candidate_source` (`manual` / `derived`); `keyword` is `derived`. Saving a `keyword` route
  (`POST /admin/service-models`, `PUT /admin/service-models/{id}`) derives candidate edges from the
  rules' `provider_model_id` values, deduplicated in first-appearance order
  (`priority` = 0-based first-appearance index), and replaces the previous edges; switching the route to another strategy
  keeps those edges as ordinary candidates. Rule targets must exist (soft-deleted rows count as
  missing) and must not be the route's own id, otherwise the save fails with `400`
  (`invalid config: rule target upstream model <id> not found` /
  `invalid config: rule target cannot be the router itself`). On `POST /admin/import`, explicit
  `targets` entries naming a derived route are skipped (`details` action `skipped`, message
  `candidate targets are derived from keyword rules`). The WebUI routing and new-service drawers
  hide candidate-edge editors for derived strategies and only edit the rules; saving refreshes the
  target list. No schema change.
- **Version feature switches and request-log UI gating.** `GET /version` now returns a
  `features` object alongside the existing build fields; `features.request_logs` is `true` when
  the request-log plugin is enabled (`-request-log` other than `none`) and `false` otherwise.
  The WebUI hides the request-log entry when it is `false` and shows an unavailable notice when
  `/ui/request-logs` is opened directly; the theme anti-flash script now loads from the external
  `/ui/theme-init.js` file so the page CSP stays `script-src 'self'`.
- **Built-in provider and model catalog.** New `GET /admin/provider-catalog` returns the read-only
  provider and model catalog compiled into the binary: a snapshot version plus providers with their
  default BaseUrl, protocols, models, context window, maximum output tokens, image support, effort
  levels and optional reference pricing (official CNY prices for seven mainland-China providers;
  USD with context tiers elsewhere). The endpoint neither reads the database nor makes outbound
  requests and uses the same admin authentication as the other `/admin/provider-*` routes;
  `aigatectl provider-catalog list` wraps it, bringing the CLI to 137 commands. The WebUI provider
  drawer surfaces the catalog: when creating a provider it can pick a built-in provider to prefill
  the name, default endpoint and protocols, and built-in models can be ticked alongside manual and
  pulled models, saving each with its own catalog protocols. Selecting a built-in model previews its
  currency, base/off-peak price, peak price, context tiers and peak hours; when the import switch
  is enabled, creating the model writes its currency and peak-pricing flag and posts the full price
  snapshot (base, rates and peak_hours). A model creation and its price request count separately in
  the batch result, and a price failure does not roll back the created model. The snapshot keeps
  future-deprecated models and prefers priced duplicates; mainland-China models without official
  CNY pricing carry no reference price rather than falling back to USD.
  Models that already exist or are pending manual creation are disabled and never submitted twice.
  A failed catalog load shows a notice above the protocol fields without blocking the manual or
  upstream-pull flows. No schema change.
- **Usage turns and request-log drill-down.** `/ui/usage?tab=logs` (`Turns` / `轮次`) now lists
  turns instead of individual calls: one row per user prompt with the call count, aggregated
  tokens, cost and duration, the agent and models involved, and a `header` / `inferred` /
  `single` source badge; expanding a row shows each call and links it to
  `/ui/request-logs?request_log_id=<request_id>` when a request-log id was captured. New
  `GET /admin/usage/turns` returns turns ordered by latest call (paged) with the same filters as
  `/admin/usage/logs`: `user_id` / `group_id` / `api_key_id` select whole turns (including their
  internal routing calls), while `start` / `end` / `provider_model_id` / `service_model_id`
  select calls and recompute the turn summary; `aigatectl usage turns` wraps it (CLI now 141
  commands). Usage rows now store `turn_key`, `turn_source`, `turn_id` and `request_id`: a turn
  is keyed by the `X-Conversation-Request-ID` request header when present, otherwise inferred
  from the dsh session and the latest human question, otherwise a fresh single turn per request.
  Legacy rows without a `turn_key` come back as `single` turns keyed `r:<usage row id>` and are
  not backfilled. MySQL upgrades must run `sql/20261225-usage-turns.sql` before upgrading the
  binary; the new columns default to empty, so an old binary stays compatible with them.

- **Personal dashboard and user-safe usage logs.** Regular users and project administrators now
  land on the personal dashboard at `/ui/my` after login; `/ui/my/keys`, `/ui/my/usage`, and the
  other personal pages stay available, and the personal sidebar starts with the "Overview" entry
  for `/ui/my`. The dashboard defaults to the current month and offers today, yesterday, this
  week, this month, last 30 days, and custom ranges; it shows the current month's quota, an
  activity heatmap, and Agent / API key / service model / cost trend tabs with quota-counted
  request details paged 25 at a time. New `GET /api/user/usage/dashboard` returns quota-counted
  breakdowns (`group_by=agent` default, or `key` / `service_model`) with `group_by`,
  `platform_currency`, `rows`, and `totals`, resolving `service_model_name` from the service model
  table and never exposing provider-side fields; row-level isolation and `project_id` selection
  match the other user usage endpoints, and `provider_model_id` does not filter the dashboard.
  `GET /api/user/usage/logs` returns only quota-counted rows in the 17-field user-safe view with
  `service_model_name` and `agent` (see Breaking). `aigatectl self usage dashboard` wraps the new
  endpoint.
- **Development mode.** `-dev` / `AIGATE_DEV` restores the permissive startup defaults: a missing
  master key is allowed (with the existing plaintext-storage warning) and
  `-allow-private-upstreams` defaults to `true`. An explicit flag or
  `AIGATE_ALLOW_PRIVATE_UPSTREAMS` still takes precedence over the mode default, and the startup
  security report records whether the effective value came from a flag, the environment, or the
  mode default.
- **Master key rotation.** `-previous-master-key` / `AIGATE_PREVIOUS_MASTER_KEY` keeps an old key
  alongside the current master key (requires `-master-key`): reads open ciphertexts sealed with
  either key, writes always use the current key, and a background job started when a previous key
  is configured re-seals legacy `enc:v1:` and older-key `enc:v2:` rows in
  `credentials.secrets_json`, `webhooks.secret`, and `settings.smtp_password`, retrying every
  minute while a run fails or any row fails to update. A completed run logs `migrated`, `skipped`,
  and `unrecoverable` (damaged or unknown-key values are left unchanged with a warning) counts, and
  the completion message reminds operators to clean up old tokenvault entries before removing
  `-previous-master-key`. Every replica must switch its key ring together: take all old-ring
  replicas out of service before any new-ring replica serves requests.
- **Startup security self-check.** Startup logs `security self-check` findings for `mode`
  (`dev`), `encryption` (`enabled`, `key_id`, `previous_key_id`), `ssrf`
  (`allow_private_upstreams`, `source`), `admin_bootstrap` (`outcome`: `existing` / `configured`
  / `generated`), per-column stored secret counts (`plaintext`, `current_key`, `legacy_v1`,
  `unknown_key` for `credentials.secrets_json`, `webhooks.secret`, `settings.smtp_password`), and
  `risky_flags` (`metrics_public`), followed by a warning total; rows with plaintext, legacy
  `enc:v1:`, or unknown-key values are reported as warnings.
- **Legacy `enc:v1:` ciphertexts remain readable.** Values sealed by 0.3.0 open with the current
  master key and are re-sealed to `enc:v2:` by the rotation above; `Version` is now `0.4.0`.

### Changed

- **Usage accounting is synchronous; hard budgets fail closed by default.**
  `llm_usage_logs.created_at` is now the admission time (quota-window attribution, peak/off-peak
  pricing and daily grouping follow admission; requests crossing midnight belong to the
  admission day), and window keys are fixed at admission and stored on reservation items.
  Successful responses wait for the accounting transaction, so streaming requests add one
  database transaction before the terminal frame and non-streaming requests before the body.
  Database failures while reading quota rules or summing ledger usage, cost estimation without a
  usable platform amount, bucket/deadlock failures, and reservation/settlement/accounting
  transaction failures now reject the request with `503` instead of admitting it (malformed
  quota-rule JSON already stored in the database keeps the legacy "treated as unconfigured"
  semantics; API writes validate rules); `-quota-fail-open` (`AIGATE_QUOTA_FAIL_OPEN`, default
  `false`) restores the old warn-and-admit behavior without a reservation, which no longer
  guarantees no oversell. Quota
  admissions reserve every hard rule (including a model daily candidate's own bucket before
  switching candidates) and settle or release the whole reservation atomically. `-usage-buffer`
  is deprecated/no-op (still parsed and must be `>= 1`); the `usage_dropped` field in the stopped
  log line and the asynchronous usage queue are removed. Quota limit rejections keep
  `-quota-exceeded-status` and the existing messages/Retry-After. Public APIs and the user/display
  usage views still read from the ledger; soft-budget alerts keep their semantics.
- **Responses API protocol field alignment.** `/v1/responses` output (sync, SSE, background, and
  the `GET` / `DELETE` / `cancel` lifecycle endpoints) now follows the official OpenAI Responses
  field shape so official SDK clients can parse it. Every SSE event carries a monotonically
  increasing `sequence_number`; `response.output_text.delta` / `.done` carry `logprobs`; terminal
  `usage` always includes `input_tokens_details.cached_tokens`,
  `input_tokens_details.cache_write_tokens`, and `output_tokens_details.reasoning_tokens`; required
  `Response` fields are populated and request echo fields (`instructions`, `tools`, `tool_choice`,
  `temperature`, `top_p`, `parallel_tool_calls`, `metadata`, `previous_response_id`) are returned.
  All three upstream paths agree on the gateway `id` / `model` / `store` (including
  `response.created`); incomplete/refusal stops end as `response.incomplete` with the matching
  `incomplete_details.reason`, and an `error` event is followed by a unique `response.failed`.
  Passthrough normalizes official events while relaying unknown extension frames byte-for-byte,
  and prioritizes gateway identity and request echo fields over conflicting upstream values.
  Local Responses errors now use the official `{"error":{"message","type","param","code"}}` schema
  with nullable `code` and `param` instead of a numeric `code`; other endpoints are unchanged.
  `reasoning` and `include` are accepted without gateway-side semantics.
- **The user API no longer exposes projects.** `GET /admin/users` lists only `type=user`
  rows; `POST /admin/users` rejects `type=project` with `400 type must be user`; and
  update/delete/rotate return `404 user not found` when the id names a project row.
  Project management moved to `/admin/projects`.
- **Any `ai_model` can be a routing upstream, recursively.** Service-model candidates may now
  target another service model (`down` row) as well as a provider model (`up` row); every
  ingress family routes through the chain and the deepest candidate set now drives fallback
  retries before unwinding outward. Candidate selectors in WebUI (target edges, `weights`,
  `keyword` rules) merge provider and service-model catalogs and exclude the model itself; the
  API rejects self-targeting edges with a 400. Remaining limits: recursive hops still read only
  `global` candidate edges, and leaf cost/runtime metrics are not aggregated back onto a
  routing candidate.

- **Data-plane keys now use the `sk-ag-` prefix.** Newly generated keys start with
  `sk-ag-` (the `sk-` prefix is kept for OpenAI-compatible clients), and
  `proxy_token_prefix` shows the new format (e.g. `sk-ag-12…wxyz`). Authentication
  hashes the full token and never parses the prefix, so already-issued `sk-` keys
  remain valid without migration.
- **Group budget no longer overrides the site budget.** `settings.global_token_quota_rules`
  is always enforced as the Org tier and `user_groups.global_token_quota_rules` applies as an
  additional per-group (key group snapshot) budget; `settings.global_quota_scope` is kept for
  API compatibility but ignored. User quota resolution now checks personal rules
  (`users.token_quota_rules`) before group member defaults and the site default. Rate-limit
  rejections name the limiting tier (`Org` / `Group` / `User` / `Key`), and concurrency
  rejections return `Max parallel requests exceeded`.
- **Usage logs read API and export semantics are unchanged.** Only `/ui/usage?tab=logs` switched
  to turns; `/admin/usage/logs`, `/admin/usage/export` and `/api/user/usage/logs` keep their
  rows, fields, filters and export behavior, and legacy usage rows keep their history.
- **WebUI label wording.** The FinOps menu entry and page title now read `Cost report`
  (`成本报表` in Chinese); the Chinese UI consistently uses `智能体` in place of `Agent`
  (the English labels remain `Agents` / `Agent context`).

### Fixed

- **Baseline PII protection now covers bare `sk-` API keys.** The embedded preset library gains
  `sk_api_key` (`\bsk-[A-Za-z0-9_\-]{16,}\b`, Credential Patterns), and the
  `baseline-pii-protection` template's `credentials-api-keys` guardrail references it (action
  `BLOCK`). Keyword guardrails and templates that already referenced `generic_api_key` alone no
  longer miss `sk-`-prefixed keys. `GET /admin/guardrails/presets` now lists 15 presets.
- **A2A 协议标准兼容性。** 下游 Agent 卡片不再混用两代字段：由登记时算出的声明版本决定形状
  （0.3 输出 `url` / `preferredTransport` / `security` 与 OpenAPI 3.0 的 `securitySchemes`；
  1.0 输出 `supportedInterfaces` / `securityRequirements` 与判别联合形状的 `securitySchemes`），
  版本号统一规范化为 `Major.Minor`；此前把 1.0 的 `supportedInterfaces` 混写进 0.3 卡片的上游
  会被误判为 1.0，且版本取自接口条目而非卡片声明，导致对 0.3 Agent 宣称 1.0。
  `POST /a2a/{name}` 的鉴权/授权/未找到错误改为 JSON-RPC 2.0 错误对象
  （自定义码 `-32010`，`id: null`），401 附 `WWW-Authenticate: Bearer`；空 `A2A-Version` 按
  `0.3` 解释，与接口声明不符返回 `400` / `-32009` `VersionNotSupportedError`，patch 段不参与协商；
  全部 `A2A-*` service parameter 头（含 `A2A-Extensions`）透传，`A2A-Version` 规范化后转发；
  卡片端点补 `ETag` / `Cache-Control` 并支持 `If-None-Match` 返回 304。
- **MCP 工具目录被当前放行规则过滤。** 编辑 MCP 服务器并重新拉取工具目录时，抽屉改为展示上游返回的全部工具（不再只保留 `allowed=true` 的项）；此前一旦保存过白名单，后续重新拉取只显示已白名单工具，无法勾选其他工具。
- **禁用用户的数据面密钥不再可用。** 数据面密钥鉴权现在同时校验属主用户存在且启用；
  用户（或项目）被禁用后，其名下 `sk-…` 密钥访问 `/v1/*`、`/mcp` 与 `/a2a/*` 均返回
  `401 invalid API key`，重新启用后恢复。此前管理员禁用用户只吊销其 `gk-` 访问令牌与会话，
  已签发（含自助签发）的 `sk-` 密钥仍可继续调用数据面。
- **DSH 请求的轮次识别。** DSH 的 `/v1/responses` 与 `/v1/chat/completions` 请求不再全部落成
  `single`：会话键从 DSH 实际发送的 `session-id` / `session_id` / `x-client-request-id` /
  `x-session-id` 及请求体 `prompt_cache_key` 取得，推断时忽略 DSH 注入的 `<system-reminder>`、
  skill / 记忆上下文、子代理通知、代理消息、模型切换、压缩检查点等非提问消息，以会话内最新
  开轮消息分组（模型最终回复之后的通知或代理消息开启新一轮，工具续跑保持同一轮）；会话标题、
  修复摘要与压缩摘要等辅助请求按单条处理。AIGate 自行维护的 `X-Conversation-ID`、
  会话头与其他客户端的推断行为不变。
- **WebUI 亮/暗主题与可访问性修复。** 登录页英雄区在暗色主题下恢复可读；暗色链接、活动
  Tab、进度条、图表图例与亮色弱化文本、占位符、状态提示的对比度达到阈值；表格行内危险
  操作按钮恢复红色文案与正确悬停态；移动端顶栏语言/主题选择器不再被截断并保留图标，顶部
  面包屑去重，侧栏底部版本信息不再重复截断；用量页 KPI 网格在各断点铺满，请求日志移动端
  起止时间完整显示；补充统一焦点环、表头 `scope`、图表可访问名称与减少动态效果支持。
- **WebUI 请求日志行高不再被长单元格撑开。** 用量页 Request logs 标签的表头与数据单元格
  不再换行，数据行固定为单行高度，列超出屏幕时保持横向滚动；独立请求日志页继续为等高的
  两行设计并补回归测试。
- **Request-log request bodies are no longer truncated at 1 MiB.** The capture limit now
  follows the data-plane request body limit (`-max-request-body-mb`, default 200 MiB), so
  requests the gateway accepts are stored in full; `truncated` also stays set when PII
  masking shortens an oversized body. The response body keeps its 1 MiB capture cap.
- **Exhausted fallback now returns the upstream error instead of an empty `200`.** With
  `fallback` enabled but no further candidate available (single candidate, or every later
  candidate has an open breaker), `/v1/chat/completions`, `/v1/messages` and `/v1/responses`
  write the error status and body on both streaming and non-streaming paths. Also fixed:
  editing a webhook without entering a new secret preserves the existing signing secret;
  guardrail regex boundary scanning is iterative so long inputs cannot overflow the stack;
  billing price/currency/calendar caches expire after a finite TTL so multi-replica updates
  converge; switching a guardrail binding's scope clears its stale `target_id`.
- **MCP/Agent registry convergence and session cleanup.** The in-process MCP server registry
  and Agent registry now reload from the database every 30 seconds (unchanged snapshots are not
  rebuilt, and a changed MCP snapshot invalidates the tool catalog cache). MCP session bindings
  expire after 30 minutes without an authenticated request and are capped at 4096 entries;
  invalid `auth_mode` / `transport` values on MCP server writes return HTTP 400 instead of
  silently behaving as `none` / `http`.
- **Active downstream service model names are unique at the database level.** `ai_model`
  gains a generated column `active_name_key` (equal to `name_key` only for active `down`
  rows, otherwise `NULL`) with unique index `uk_ai_model_active_name_key`, closing the
  unlocked check-then-insert race. `up` rows and soft-deleted rows are `NULL`, so they never
  collide and a deleted name can be reused. MySQL upgrades must run
  `sql/20261224-service-model-name-key.sql` before upgrading the binary; pre-existing active
  duplicate `name_key` rows must be resolved first (the preflight query in the script reports
  their ids).
- **Accounting is persisted when the client cancels.** The usage transaction (ledger row,
  outbox payload and reservation settlement) now runs with a 5-second timeout detached from the
  request/background context, so a client disconnect, background `cancel` or request timeout
  after upstream tokens were produced still books usage and settles the reservation instead of
  failing accounting and releasing the quota; a real storage failure still returns the
  accounting error.
- **Price corrections handle usage that is not yet projected.** Correcting a price snapshot
  while referenced usage rows still have pending or dead outbox entries no longer fails: the
  correction rewrites those outbox payloads with the corrected cost fields and peak period
  (keeping other fields), and the later projection applies them once. The
  projection transaction now locks and re-reads the latest outbox payload so it cannot overwrite
  a correction with a stale snapshot; price correction and resync transactions retry transient
  lock conflicts up to 3 times.


### Database migration

- **MySQL: `sql/20261226-quota-accounting.sql`.** Adds the nullable
  `llm_usage_logs.usage_id` (`VARCHAR(64) NULL DEFAULT NULL`) with unique key
  `uk_llm_usage_logs_usage_id` (legacy rows stay `NULL`; both MySQL and SQLite unique indexes
  allow multiple `NULL`s) and creates the four tables `quota_buckets`,
  `quota_reservations`, `quota_reservation_items` and `usage_outbox` with their indexes. The
  `ALTER TABLE` part is upgrade-only and non-idempotent (a second run fails with
  `Duplicate column name` / `Duplicate key name`); the `CREATE TABLE IF NOT EXISTS` statements
  are repeatable. Run it before starting the new binary on a MySQL instance whose schema
  predates this change; fresh installs from the updated `sql/init.sql` already include all of
  them and must not run it. SQLite picks them up through AutoMigrate.
- **MySQL: `sql/20261227-finops.sql`.** Adds the four FinOps settings columns and the
  `finops_alert_overrides` / `finops_alert_states` tables (see the FinOps entry above; the
  `ALTER TABLE` is non-idempotent, the `CREATE TABLE IF NOT EXISTS` statements are repeatable).
  Fresh installs from `sql/init.sql` already include them.

## [0.3.3] - 2026-12-23

### Fixed

- **Null history fields on Responses passthrough.** Codex replays reasoning items with
  `content: null` / `encrypted_content: null`. Strict upstreams (e.g. HaiHub DeepSeek)
  reject the whole request with `data did not match any variant of ResponseInput`, so a
  conversation could never switch to such a model. Top-level null fields on history items
  are now dropped before any `openai-responses` passthrough (null and absent are equivalent
  in the Responses spec). History cleaning on the primary path no longer depends on the
  model having `compat_options`, matching the fallback path.

## [0.3.2] - 2026-12-23

### Added

- **`compat_options.drop_tool_fields`.** `openai-responses` models can declare, per tool
  `type`, which tool-definition fields to delete before passthrough (nested `namespace`
  tools included). Strict upstreams that validate the tool schema (e.g. HaiHub DeepSeek
  rejecting Codex's `web_search.search_content_types` with `unknown field`) can now be
  adapted by configuration; unconfigured models forward tools unchanged.

## [0.3.1] - 2026-12-23

### Fixed

- **Responses output-budget protocol isolation.** `/v1/responses` no longer guesses the
  wire protocol from whether `max_output_tokens` is present. Legal Codex requests that
  omit every output budget no longer gain a top-level `max_tokens` field, and model
  declarations never inject a new `max_output_tokens` when the client omitted it.
- **Strict Responses upstream compatibility (HaiHub DeepSeek).** Chat-only output fields
  (`max_tokens`, `max_completion_tokens`) are stripped at the Responses boundary and
  normalized aliases migrate to valid `max_output_tokens`; passthrough strips them again
  as a final guard across sync, background, and fallback paths. Explicit key-level
  `max_tokens` policy continues to enforce a valid `max_output_tokens` cap.

## [0.3.0] - 2026-12-21

### Added

- **Usage dashboard API and CLI.** New `GET /admin/usage/dashboard` endpoint queries
  per-dimension daily aggregates (`date`, `model`, `key`, `user`, `group`, `endpoint`,
  `status_code`) with `start`/`end`, id filters, `endpoint`, `sort`/`order`,
  `limit`/`offset`, returning rows, totals and `coverage_start`. Five new tables
  (`daily_usage_models`, `daily_usage_keys`, `daily_usage_users`, `daily_usage_groups`,
  `daily_usage_errors`) are maintained on the accounting path, and `llm_usage_logs` gains
  an `endpoint` column. `aigatectl usage dashboard` wraps the endpoint, and MySQL upgrades
  must run `sql/20261222-usage-dashboard.sql` before upgrading the binary.
- **Request logs record and filter by upstream provider model.** Every request-log row
  (SQLite, Elasticsearch and CLS) now carries `provider_model_id`, the `ai_model.id` of
  the upstream model actually used or last attempted for the request (a routing fallback
  records the last attempt); `0` means no upstream was attempted — including requests
  rejected before forwarding — as well as old logs written before this field existed.
  `model` still holds the requested model name parsed from the request body.
  `GET /admin/request-logs` accepts `provider_model_id` as an exact integer filter
  (`0` / absent means no filter), `aigatectl request-logs list` gains
  `--provider-model-id`, and the WebUI request-log page shows and filters the upstream
  model.

- **LLM and keyword routing strategies.** Two new auto-routing strategies
  (`category: auto`) join `decision`: `llm` asks a configured upstream chat model
  (`llm_model_id`, an `up` row in the chat protocol family) to pick a candidate and
  returns JSON `{"choice": "<candidate key>"}` (config: `llm_model_id`,
  `max_candidates` default 8, `max_chars` default 8000, `timeout_ms` default 3000,
  `cooldown_seconds` default 30; causes `llm_route`, failure/timeout/unknown choice
  falls back to the first candidate with `first_candidate`; the routing call is
  metered but does not count toward user quota; preview really calls the chat model),
  and `keyword` matches the latest human input against `rules`
  (`[{"keywords": [...], "provider_model_id": N}]`, at least one rule) without
  calling any model: matching is case-insensitive — substring for keywords with
  whitespace or non-ASCII characters, Unicode word boundaries for pure-ASCII
  keywords otherwise — several matches resolve by candidate order
  `(priority, provider_model_id)`, a match returns `keyword_match` with
  `detail.keyword` (the keyword's configured original case), no match returns the
  first candidate with `keyword_no_match`. Both strategies accept the `/v1/responses`
  ingress (routed by the latest human input) and are available in
  `GET /admin/service-models/strategies` with `category`, field `model_mode` and the
  new `keyword_rules` field type.

- **Simple / auto routing tabs on the model-services page.** The model-services page
  splits into a Simple routing tab (`category: simple`: `simple-shuffle`, `least-busy`,
  `latency-based`, `usage-based`, `cost-based`) and an Auto routing tab
  (`category: auto`: `decision`, `llm`, `keyword`); creating a service model only
  offers the current tab's strategies (defaults: `simple-shuffle` / `decision`), while
  the routing-settings drawer can switch a model across categories. `model` fields
  are filtered by their declared `model_mode` (`decisions` vs `chat`), and `keyword`
  rules get a row editor (comma-separated keywords + target upstream select).

- **Responses ingress for the auto-routing strategies.** `decision`, `llm` and
  `keyword` now evaluate `/v1/responses` requests by the latest human input
  (`instructions` + `input`) instead of skipping them as non-chat; embedding, image
  and rerank ingresses still short-circuit (`non-chat request`) and `keyword` takes
  its `keyword_no_match` path. Known limitation: `per_message` turn detection without
  `X-Conversation-Request-ID` only recognises the `messages` shape, so native
  Responses requests should carry that header.

- **Strategy descriptors gain `category`, `model_mode` and `keyword_rules`.**
  `GET /admin/service-models/strategies` now publishes each strategy's `category`
  (`simple` / `auto`), `model_mode` on `model` fields (`chat` / `decisions`), and the
  new `keyword_rules` field type; `RouterPreview.cause` adds `llm_route`,
  `keyword_match` and `keyword_no_match`.

- **Rerank support.** New `POST /v1/rerank` data-plane ingress for Cohere-compatible
  rerank requests, backed by the new `cohere-rerank` upstream protocol (registered with a
  `url` including `/v1` and called at `<url>/rerank`). Rerank models are accepted by the
  admin API, default to `input_only` billing, surface as `mode: rerank` on service models
  and `/v1/models`, and get a minimal real `/rerank` connectivity probe (valid JSON with
  non-empty `results`; it may incur upstream charges). Requests preserve the raw body
  except the top-level `model`, 2xx responses only echo the downstream `model` name,
  non-2xx errors pass through, fallback stays within rerank candidates, and TPM
  reservation estimates query/document text only. Billing maps
  `usage.input_tokens`/`prompt_tokens`/`total_tokens` and `usage.cost` while ignoring
  `search_units`; rerank is not captured by request logs or callbacks and has no
  streaming or guardrails. The console exposes `cohere-rerank` in the protocol select
  and a Rerank mode label.

- **WebUI favicon.** The management console now declares the AIGate brand mark as its
  favicon, so the browser tab shows an icon instead of the default globe.

- **Soft delete for config entities.** Deleting a user, group, credential, key, model, target
  edge, guardrail, MCP server, webhook, or any of their bindings is now a logical delete:
  the row is kept with `deleted_at` set, hidden from lists/lookups and excluded from
  uniqueness, and can be recovered by ops. 13 config tables gain a `deleted_at` column
  (`DATETIME(3) NOT NULL DEFAULT '1970-01-01 00:00:00.000'`, the sentinel for "active"), and
  the 11 existing `UNIQUE KEY`s append it so a name/token can be reused after a delete.
  Applies to the admin and user-plane delete endpoints documented in `docs/API.md`; no
  restore API or UI is included.

- **CLI parity with the control plane.** `aigatectl` now wraps every control-plane
  operation in `docs/openapi.yaml` — 107 commands, one per admin, user-plane, `/healthz`
  and `/version` endpoint. The previously unwrapped endpoints gain commands:
  `guardrails` (12), `guardrail-runs` (2), `mcp` (8), `request-logs` (2),
  `provider-model-groups` (7), `service-models targets-*` (4), `prices correct` (1).
  Multi-segment paths use global `--id` and the new `--sub-id`; `request-logs get --id`
  and `guardrails instantiate --id` take string path segments. A new
  `TestOpenAPICoverage` fails if either side drifts.
- **Routing decision frequency per session.** Service models gain
  `classification_frequency` (`every_request` default | `per_message` | `per_session`) on the
  admin API (create/update/response/import), documented in `docs/API.md`,
  `docs/API.zh-CN.md` and `docs/openapi.yaml`; the WebUI model-service create and routing
  settings forms expose a three-option picker. The data plane reuses the last chosen candidate
  per conversation (`X-Conversation-ID`, falling back to `x-deepseek-harness-session-id`)
  through a routing decision cache (in-process, or the shared Redis with `-redis-url`, wired in
  `cmd/aigate` next to the route metrics), replaying only while the cached candidate is still
  healthy; `per_message` refreshes on a new turn (`X-Conversation-Request-ID` or a new human
  user message). Cache reads and writes are fail-open.

- **Model type in the management WebUI.** `/admin/provider-models*` and the
  `GET /admin/service-models` list now return a read-only `mode` (`chat`, `embedding`,
  `decisions`) derived from protocol families (for service models: direct `up` targets
  only), and both WebUI model lists show a "Model type" column. The value domain matches
  `GET /v1/models.mode`. The provider drawer's protocol selector is relabelled
  "Protocol type" so "Model type" now unambiguously means the derived `mode` column.

- **Request-log list columns.** The request-logs console table is reorganised into
  12 columns (time, model, input/output/cache-hit tokens, cost, total latency, provider,
  TTF, username, key name, status); method, path, key hash, stream and error columns are
  dropped from the table, and status shows success or the error classification. Rows gain
  `username` / `key_name` (resolved from `api_key_hash`), `prompt_tokens` /
  `completion_tokens` / `prompt_cache_read_tokens` / `cost_platform_nanos` / `provider`
  (enriched from the matching usage log by completion time and latency), and `ttft_ms`.
  `ttft_ms` is a new `requestlog.Entry` / `Row` field captured as the streaming
  first-byte latency and persisted by the sqlite, ES and CLS plugins.

### ⚠️ Breaking

**The model tables are merged back into a single `ai_model` table, and downstream candidates
may now be routed recursively.** There is no automatic migration, dual-write or compatibility
layer; MySQL deploys import the updated `sql/init.sql` on a fresh database (or recreate the
affected tables) and SQLite picks the schema up through AutoMigrate.

- **Schema.** `provider_models` and `service_models` are replaced by one `ai_model` table with
  a `model_type` column (`up` | `down`) telling the two kinds apart; the protocol column is
  renamed to `protocol_type` (empty string on `down` rows, default `openai-completions` on
  `up` rows). Routing edges move to `ai_model_targets(router_id, upstream_id, scope, scope_id,
  priority, enabled, auto_created)`: `router_id` must be a `down` row; `upstream_id` may be an
  `up` row **or another `down` row**. `api_key_service_models.service_model_id` is renamed to
  `api_key_service_models.model_id`; usage/billing columns `provider_model_id` /
  `service_model_id` keep their names and refer to the `ai_model` rows.
- **Admin API.** `/admin/provider-models*` and `/admin/service-models*` keep their resource
  paths and filter the shared `ai_model` table by `model_type`. Model responses gain a
  read-only `kind` (`up` | `down`); the protocol value is returned as `protocol_type` (the
  request bodies keep `model_type` to express the protocol value). Target create/update
  messages now read `upstream model N not found` / `this upstream model is already a target in
  the same scope`; the cross-family change error reads `upstream model is a target of N
  service model(s); detach it before changing model_type family`. `decision_model_id` points
  to an `ai_model.id` that must be an `up` row with a decision protocol, otherwise the
  decision call fails with `decision model is not a decision-protocol model`.
- **Data plane.** A `down` candidate recurses: it is resolved through its own strategy and
  candidate edges. Recursion has a depth limit of 4 (`400 routing depth limit exceeded`) and
  detects cycles (`400 routing loop detected`); recursive hops only consider `global` scope
  edges. Fallback chains resolve `down` candidates recursively too. The response body still
  echoes the outermost requested downstream name; `X-AIGate-Routed-Model` reports the finally
  selected `up` row's `model_id`.
- **WebUI model-service page.** Row actions split into Routing settings / Preview / Edit /
  Delete; the Routing settings drawer combines strategy, params and candidate edges, the Edit
  drawer keeps basic info + capabilities only, the new model-service drawer configures
  everything in one form. Strategy args get a visual editor: `simple-shuffle` `weights` is a
  row editor (upstream picker over all `/admin/provider-models` rows + weight 1..10000;
  out-of-range rows are dropped) and `decision_model_id` is a dropdown of decision-protocol
  upstream rows (`kind !== "down"` and `protocol_type` in `openai-decisions`/`systemone`, with
  an empty-state hint). The candidate-edge picker still lists upstream rows only (targets may
  reference a `down` row via the API, resolved recursively by the data plane). The preview
  diagram shows candidate upstream cards → hit strategy + params → downstream model, with
  cause + `#provider_model_id` in the result strip, no selected-card styling, and
  loading/error/empty states for the candidate edges.

### Added

- **Image models (end to end).** New upstream protocol `openai-images` (upstream `POST
  <url>/images/generations`; `url` must include `/v1`) and new data-plane ingress
  `POST /v1/images/generations`: it resolves the downstream service model through the same
  chain as `/v1/chat/completions` (key binding, quota, routing strategy, candidates), forwards
  with only the top-level `model` replaced by the resolved upstream `model_id`, relays the
  upstream status and **writes the response body back byte-for-byte** (no `model` echo, no
  `data[].b64_json` re-encoding, no `sanitizeUsage`; non-2xx upstream error bodies pass
  through as-is), and applies the same 60 s rate-limit buckets, circuit breaker and fallback
  (fallback candidates are restricted to the image protocol family). An image request has no
  output tokens, so its TPM reservation is the estimated `prompt` size (UTF-8 chars / 4,
  rounded up, at least 1) without the default output reserve. Image models default to
  `billing_mode: input_only`; on a 200 response usage rows record `completion_tokens = 0` and
  `total_tokens = prompt_tokens`; upstream `usage.input_tokens` maps to `prompt_tokens` while
  `output_tokens` / `total_tokens` are dropped and `usage.cost` keeps priority, and a missing
  (or non-token) upstream `usage` is estimated from `prompt`. Chat/Responses/decision/embedding
  ingresses reject image models, `/v1/images/generations` rejects non-image models
  (`model type %s does not support image generations`), `guardrail` chat-model resolution
  rejects image models, `GET /v1/models` gains `mode: image` (priority image > embedding >
  decisions > chat), and changing `model_type` across families (chat ↔ image ↔ embedding ↔
  decision) is blocked while a manual target references the model. **Connectivity for an image
  model is a `/v1/models` reachability check only** (`reachability check only: /v1/models
  responded, this does not guarantee image generation will succeed`) — no real image request
  and no real billing. The upstream response is capped at 64 MiB by `ReadUpstreamBody` (an
  explicit error instead of silent truncation). **Not included in this release**: per-image /
  per-megapixel billing, an async job layer, any upstream shape normalisation (no
  `size`/`quality`/`output_format`/`response_format` validation, no `url` ↔ `b64_json`
  conversion), request-log/callback capture of `/v1/images/generations`, and
  `/v1/images/edits` / `/v1/images/variations` / streaming image generation.
- **Embedding models (end to end).** New upstream protocol `openai-embeddings` (upstream
  `POST <url>/embeddings`; `url` must include `/v1`) and new data-plane ingress
  `POST /v1/embeddings`: it resolves the downstream service model through the same chain as
  `/v1/chat/completions` (key binding, quota, routing strategy, candidates), forwards with
  only `model` replaced by the upstream `model_id`, relays the upstream status and body (2xx
  bodies have the top-level `model` rewritten to the downstream name; non-2xx error bodies
  pass through byte-for-byte), and applies the same 60 s rate-limit buckets, circuit breaker
  and fallback (fallback candidates are restricted to the embedding protocol family). An
  embedding request has no output tokens, so its TPM reservation is the estimated input size
  without the default output reserve. Embedding models default to `billing_mode: input_only`;
  on a 200 response usage rows record `completion_tokens = 0` and
  `total_tokens = prompt_tokens`, and a missing upstream `usage` is estimated from the input
  text. Chat/Responses/decision ingresses reject embedding models, `/v1/embeddings` rejects
  non-embedding models, `guardrail` chat-model resolution and admin model connectivity probes
  are protocol-family aware (embedding models are probed via `/embeddings`), and changing
  `model_type` across families (chat ↔ embedding ↔ decision) is blocked while a manual
  target references the model, and request-log/callback capture does not include `/v1/embeddings`.
- **Model `mode` (`chat` / `embedding` / `decisions`).** `POST /admin/provider-models/discover`
  now parses the upstream `mode` of each model (`mode` > `model_info.mode` > `architecture.mode`,
  upstream `evaluation` normalised to `decisions`, unknown/missing omitted) and returns it as
  `model_info[].mode`. The provider drawer maps it on import: `embedding` creates
  `openai-embeddings` models, `decisions` creates `openai-decisions` models, everything else
  keeps the form's protocol; the protocol select no longer offers `systemone` for new models
  (existing `systemone` models stay editable; the protocol remains accepted by the API and
  `/v1/systemone`). `GET /v1/models` now derives `data[].mode` from the service model's
  candidate upstream protocol families (embedding → `embedding`, decision → `decisions`,
  otherwise `chat`, including models with no candidates) instead of always `"chat"`.
- **Reversible PII tokenization (guardrails).** `keyword` rules accept a new `tokenize`
  action: matched spans are replaced with `[[AIGATE_PII:<TYPE>:<16 hex>]]` tokens before
  reaching the upstream model and restored in responses (streaming SSE included, including
  Responses `*.done` / `completed` events). Mappings live in memory or Redis (`-redis-url`),
  encrypted with the master key; scope is the virtual key plus an optional session id from
  `X-AIGate-Session-Id` or `metadata.session_id` (stripped before forwarding). Degrades to
  the irreversible `mask_tag` when the master key is missing or storage fails. Request and
  response logs/callbacks (including Langfuse) now record masked PII fragments
  (first 2 + `****` + last 2 runes) instead of raw text.
- **All-models key bindings.** Administrators can bind a key to `service_model_id: 0` through
  `bindings` on `POST /admin/keys` and `PUT /admin/keys/{id}`: a runtime wildcard over every
  enabled downstream service model, so models added later become usable without re-binding.
  `0` must be exclusive (mixing it with positive IDs returns 400
  `service_model_id 0 must be exclusive`; a duplicate returns
  `duplicate service model binding: service_model_id 0`), while `[]` still means no models.
  Key detail and list responses echo the wildcard as a `bindings` item with
  `service_model_id: 0`, `name: "*"` and `enabled: true`, and `GET /v1/models` lists all enabled
  downstream names for such keys. The self-service API rejects `0` with 403
  `model not available for this user`, and a wildcard key does not widen the user's model scope.
  The WebUI model binding control is now a multi-select with an "All models" option.
- **Localized guardrail policy template cards.** `GET /admin/guardrails/templates` accepts an
  optional `lang` query parameter: `zh-CN` returns the card display fields (`title`, `description`,
  `complexity`, `tags`, and parameter `label`/`placeholder`) from the embedded
  `policy_templates_zh.json` overlay; `en`, absent, or unknown values return English. Missing ids
  or fields fall back to English. The WebUI template list now requests the current interface
  language and refetches on language switch. English template definitions and instantiation are
  unchanged.
- **Auto-created service models.** Every `(provider, model_id)` group now gets an automatically
  maintained service model: default name `<provider>/<model_id>` (truncated by rune and suffixed
  with `-` plus the first 12 hex characters of `auto_key` when the name or normalised key would
  exceed 191 runes), `display_name` from the upstream `model_name` (or `model_id` when empty),
  `enabled=true`, `routing_strategy=simple-shuffle`, `routing_strategy_args="{}"`, capability
  fields (`context_window`, `max_output_tokens`, `supports_image`, `effort_levels`) copied from
  the upstream, and one `auto_created=true` `global` target edge per variant. Ownership uses the
  internal `service_models.auto_key` (`sha256(provider + "\x00" + model_id)`, hex), which is not
  exposed by the API. A manually created service model of the same name is never taken over,
  renamed or given edges: the automatic ensure is skipped with a warning (import records a
  `skipped` detail with message `auto service model skipped: name key already taken`). Creating
  a provider model, model group or group variant, importing provider models (after explicit
  `service_models` / `targets`), and a one-time startup backfill all ensure the instance. Ensure
  never overwrites an administrator's name, strategy, strategy args, capabilities or `enabled`.
  Renaming upstream `provider` / `model_id` preserves the old group's instance while other rows
  remain (moving only the renamed row to the destination instance), migrates `auto_key` when the
  renamed row was the last row of the old group (keeping its name and edges and attaching existing
  destination rows), and falls back to the existing destination instance with a warning when the
  destination `auto_key` is already taken. Deleting an upstream model, variant or group removes
  only `auto_created=true` edges (manual edges still return `409`) and retains the auto-created
  service model. A deleted auto-created instance can be recreated by a later
  provider-model/group/variant creation or re-import, but the one-time backfill
  (`settings.auto_service_model_backfill_v1`) does not run again.
- **Built-in routing strategies.** `simple-shuffle`, `latency-based`, `least-busy`, `usage-based`
  and `cost-based` are registered alongside `decision`, all driven by the routing instance's
  `routing_strategy_args` JSON. `simple-shuffle` accepts
  `{"weights":{"<provider_model_id>":1..10000},"default_weight":1..10000}` (canonical positive
  base-10 `provider_model_id` keys; a missing candidate weight uses `default_weight`, default
  `1`; unknown fields rejected; empty input accepted and normalised to
  `{"weights":{},"default_weight":1}`). `latency-based` accepts `max_samples` (1..50, default
  `10`) and `buffer_percent` (0..100, default `0`). `least-busy`, `usage-based` and `cost-based`
  accept `{}` only. Strategy names and arguments are AIGate's own: semantics are borrowed from
  common routing practice; the configuration is self-contained (no `ttl` / `ttft_percentile`;
  `priority` is an ordering hint, not a hard tier; weights live in the routing instance JSON, not
  on targets). `GET /admin/service-models/strategies` now emits `json` field types for the
  strategy form, and preview `cause` gains `simple_shuffle`, `least_busy`, `latency_based`,
  `usage_based` and `cost_based`.
- **Routing runtime metrics and health cooldown.** Runtime-aware strategies also read per-upstream
  inflight attempts, recent TTFT/total latency samples and health cooldown. Each attempt takes a
  10-minute inflight lease; at most the last 50 samples per latency kind are kept for 1 hour
  (refreshed on write); three failures within a 60-second window (connection/transport errors,
  retryable 5xx, or a stream interrupted after it started; non-retryable 4xx, 429 and client
  cancellation are neutral) open a 30-second cooldown, and a success clears the count and
  cooldown. Cooled-down candidates are filtered centrally before strategy selection; if every
  candidate is cooling down, all are kept (fail-open). The strategy RPM/TPM pre-filter uses the
  same TPM reservation as enforcement (input estimate + output reserve, capped by the smallest
  effective TPM limit among key, key-model and candidates), and upstream RPM/TPM buckets count
  every attempt even when their limit is `0` (only rejection is disabled). `-redis-url` now shares
  both the rate-limit counters and this routing runtime state between replicas (routing keys under
  `aigate:route:`); without it both are per-instance. Redis metric errors fail open with a
  5-second command cooldown, and metric reads/writes are bounded (200 ms snapshot, 500 ms finish).
- **`auto_created` on target edges.** Service-model target responses expose read-only
  `auto_created`; target create/update requests accept neither `auto_created` nor a weight.
  `POST /admin/import` `provider_models[]` accepts optional `context_window`,
  `max_output_tokens`, `supports_image` and `effort_levels` (validated like
  `POST /admin/provider-models`) and copies them to the auto-created service model. Import
  ensures auto service models after explicit entries, reports planned/created auto entries in
  `details` (also under `dry_run=true`), and records manual name conflicts as `skipped` warnings.
- **WebUI service-model routing form.** New service models default to `simple-shuffle`; strategy
  `json` fields render as editable JSON textareas, and auto-created target edges carry an
  "Auto" badge. Creating or updating a provider model invalidates the service-model cache.
- **WebUI 亮色/暗色主题**：支持亮色、暗色与跟随系统三态，配色复刻 DSH Web 的 token；切换控件位于顶栏语言切换旁与登录页右上角，偏好记忆在 `localStorage` 的 `aigate.ui.theme`（默认跟随系统），首屏内联脚本避免加载时闪白。

### Changed

- **Guardrail preset data trimmed to the 3 templates in use.** The preset dataset now
  ships only `baseline-pii-protection`, `nsfw-content-filter-basic` and
  `nsfw-content-filter-all-regions` (15 definitions), plus the 14 preset patterns and 8 category
  files they reference. `GET /admin/guardrails/templates` and `/admin/guardrails/presets` return
  the reduced sets; the 8 RE2-incompatible lookaround pattern implementations and the
  `policy_categories/` dataset were removed with them. Existing keyword guardrails that reference
  a removed preset or category must be reconfigured.
- **MCP gateway is always on.** The `-mcp-enabled` / `AIGATE_MCP_ENABLED` site-level switch is
  removed: `/mcp*` and `/admin/mcp/*` routes are always registered, and an instance with no
  registered upstream MCP servers simply serves an empty server list. `GET /mcp/enabled`
  remains as a boolean probe.
- **Auto-created service model default display name.** The `display_name` of an auto-created
  service model is now `<provider>/<model_name>` (falling back to the upstream `model_id` when
  `model_name` is empty; truncated to 191 runes). Existing auto-created instances and manual
  edits are not rewritten.
- **Upstream model lifecycle now maintains service models.** Creating a provider model, model
  group or variant atomically ensures the group's auto-created service model and
  `auto_created=true` edges. Deleting an upstream model, variant or group first removes only
  its `auto_created` edges; remaining manual edges still reject the delete with `409`, and the
  auto-created service model is retained. Renaming `provider` / `model_id` migrates `auto_key`
  only when the renamed row is the last row of the old group; otherwise the old instance stays
  with the remaining rows and the row attaches to the destination auto-created instance (see
  `docs/API.md`). Manual same-name service models are never hijacked.
- **Upstream model lifecycle cascade-deletes empty auto service models.** Deleting an upstream
  model, a model group, or the last auto-created candidate edge of an auto-created service model
  (`auto_key` non-null) now removes that service model and its dependent rows (key bindings,
  key-level rate limits, `scope=model` guardrail bindings) in the same transaction. Manual
  service models are untouched; an upstream still referenced by manual edges still returns
  `409` and keeps its auto-created service model.
- **Import processing order.** `POST /admin/import` now runs
  `user_groups → users → credentials → provider_models → service_models → targets → auto service models → keys`;
  explicit `service_models` / `targets` win over auto-created entries. Target edges imported by
  any path carry no weight; weights are only in `routing_strategy_args`.
- **Service model strategy contract.** `docs/API.md`, `docs/API.zh-CN.md` and
  `docs/openapi.yaml` now document the eight strategies, the per-strategy
  `routing_strategy_args` schemas, the reservation-based upstream limit filter, the
  cooldown/inflight context, the new preview causes and the read-only `auto_created` target
  field.

### Database migration

- **MySQL: `sql/20261218-routing-classification-frequency.sql`.** Adds
  `ai_model.classification_frequency` (`VARCHAR(16) NOT NULL DEFAULT 'every_request'`,
  upgrade-only, non-idempotent). Fresh installs from the updated `sql/init.sql` already
  contain the column and must not run it. SQLite picks it up through AutoMigrate.
- **MySQL: `sql/20261218-soft-delete.sql`.** Adds `deleted_at`
  (`DATETIME(3) NOT NULL DEFAULT '1970-01-01 00:00:00.000'`) to the 13 config tables
  (`users`, `user_groups`, `credentials`, `api_keys`, `ai_model`, `ai_model_targets`,
  `webhooks`, `guardrails`, `guardrail_bindings`, `mcp_servers`, `api_key_mcp_servers`,
  `api_key_service_models`, `api_key_model_rate_limits`) and rebuilds the 11 unique keys to
  end in `deleted_at` (`DROP INDEX` + `ADD UNIQUE KEY` in one `ALTER TABLE`). The script is
  upgrade-only and non-idempotent (a second run fails with `Duplicate column name` or
  `Can't DROP ...`); run it before starting the new binary on a MySQL instance whose schema
  predates this change. Fresh installs from the updated `sql/init.sql` already contain these
  columns and keys and must not run it. SQLite picks the column up through AutoMigrate.
- **MySQL: `sql/20261216-auto-service-model.sql`.** Adds `service_models.auto_key` (`CHAR(64)
  NULL`) with unique key `uk_service_models_auto_key`, `service_model_targets.auto_created`
  (`TINYINT(1) NOT NULL DEFAULT 0`), and `settings.auto_service_model_backfill_v1`
  (`TINYINT(1) NOT NULL DEFAULT 0`). The script is upgrade-only and non-idempotent (a second
  run fails with `Duplicate column name`); run it before starting the new binary on a MySQL
  instance whose schema predates this change. Fresh installs from the updated `sql/init.sql`
  already contain these columns and must not run it. SQLite picks the columns up through
  AutoMigrate. On first start the one-time backfill creates the auto-created service models
  (name clashes are skipped with a warning; failure leaves the marker false to retry).

### ⚠️ Breaking

**Billing amounts moved from micros (10^-6) to nanos (10^-9), and the price API contract
is replaced by `base + rates` with decimal-string nanosecond fields.** There is no automatic
migration and no dual-write or legacy JSON compatibility layer.

- **Price API replaced.** `ai_model_prices` drops the six `peak_*` / `offpeak_*` price
  columns and now stores four base prices (`base_input_nanos`, `base_output_nanos`,
  `base_cache_read_nanos`, `base_cache_write_nanos`). Extension rows live in the new
  `ai_model_price_rates` table keyed by `(component, period, context_min_tokens)`, with
  `component` in `input | output | cache_read | cache_write` and `period` in
  `"" | peak | offpeak`. `POST /admin/provider-models/{id}/prices`,
  `GET /admin/provider-models/{id}/prices`, and `current_price` now use the
  `base { input_nanos, output_nanos, cache_read_nanos, cache_write_nanos } + rates[]`
  shape; the old six response columns no longer exist, and the six old request fields are
  no longer read (unknown JSON fields are ignored; an old payload without `base` now
  returns `400` because all four `base` fields are required — switch clients to
  `base + rates`).
  Every `*_nanos` field is a non-negative decimal **string** in JSON (a bare JSON number is
  rejected with 400). Rate resolution picks the largest `context_min_tokens <= prompt_tokens`
  tier first, then an exact `period` over the `""` wildcard, falling back to the component's
  `base_*_nanos`. Validation rejects invalid component/period, negative values, duplicate
  `(component, period, context_min_tokens)` combinations, invalid `peak_hours` and invalid
  currency (same rules as before for `effective_at`/duplicate 409).
- **Nanos everywhere, renamed fields.** `llm_usage_logs` and `daily_usage_summaries`
  rename `cost_vendor_micros` → `cost_vendor_nanos` and `cost_platform_micros` →
  `cost_platform_nanos`; `mcp_tool_calls.cost_micros` → `cost_nanos` (schema only, no
  readers/writers yet). Admin and user usage summary/logs JSON rename correspondingly to
  `cost_vendor_nanos`, `cost_platform_nanos`, and `total_cost_platform_nanos` and emit
  them as decimal strings; `GET /admin/usage/export` uses the same renamed CSV header and
  writes decimal digit strings in both CSV and JSON exports. `currency_rates.rate_micros`
  is **unchanged**: it remains a micros ratio (JSON number, `1e-6` precision), and the
  conversion formula stays `amount × rate_micros / 1e6` with `amount` now in nanos.
  Internal calculations use 128-bit products and saturate to `math.MaxInt64` on overflow.
- **Quota fields and limits.** `/api/user/quota` `RuleUsage.used` is now a decimal
  **string** for both token and cost rules; `limit` stays a JSON number. Cost rules compare
  `SUM(cost_platform_nanos)` against `limit × 1_000_000_000`, and the cost `limit` upper
  bound is now `MaxCostLimit = 9,223,372,036` (previously `9,000,000,000,000`; validation
  error `cost limit must be <= 9223372036`). `quota.exceeded` webhook `used` is now the
  platform-settlement-currency amount in **nanos** for cost rules (tokens are unchanged for
  token rules).
- **`cache_write` is billed independently.** Cached write tokens are split out of input
  (no longer folded into input cache-miss) and priced by `cache_write`; when no matching
  rate row exists, `base_cache_write_nanos` applies and its default `0` means **free** —
  it does **not** fall back to the input price. Token splitting clamps negative values to 0
  and guarantees `input + cache_read + cache_write == prompt`.
- **`enable_peak_pricing=false` semantics changed.** When peak pricing is disabled,
  `period` is fixed to `""`: only `base` and `rates` rows with `period=""` apply;
  `peak` / `offpeak` rows are ignored (previously requests always used the off-peak
  columns). If a model only configured `peak`/`offpeak` rows while its base price is `0`,
  requests are now billed `0`. With `enable_peak_pricing=true`, peak/off-peak resolution is
  unchanged and an unevaluable schedule still fails closed to `peak`.
- **Schema: 26 tables, no in-place upgrade.** `sql/init.sql` now creates **26 tables**:
  the 23 base tables, `api_key_model_rate_limits`, and the
  new `ai_model_price_rates` and `ai_model_price_corrections`;
  `llm_usage_logs` adds `price_id`, `pricing_period`, `pricing_source`, and
  `fx_rate_micros`; cost columns are renamed as above. MySQL instances (0.2.x or older) are
  **not supported for in-place upgrade** — back up, re-initialize from the new
  `sql/init.sql`, and recreate downstream data. SQLite dev databases are rebuilt from
  AutoMigrate (delete the old file). 0.3.0 is fresh-install only: the incremental scripts
  shipped up to 0.3.0 (including `sql/20261216-rate-limit.sql`, which applies to pre-0.3.0
  instances only) must not be run against a 0.3.0 schema.

### Added

- **Price correction endpoint `POST /admin/model-prices/{id}/correct`.** Fixes a mistaken
  existing snapshot and recalculates the historical usage rows that reference it. The
  request requires explicit `peak_hours`, `base`, and `rates` (omitted or `null`
  fields are 400; the full price is replaced) and rejects `provider_model_id`, `currency`
  or `effective_at` if present (400). It returns `200` with
  `{"price": ..., "affected_usage_count": N, "skipped_upstream_count": M, "resynced_usage_count": R}`; unknown price
  is `404`. In a single transaction it rewrites the snapshot header and replaces all rate
  rows, recomputes `pricing_source='computed'` usage rows (`upstream`-reported rows keep
  their amounts and are counted as skipped), re-evaluates `pricing_period` when
  `peak_hours` changed for previously peak-enabled rows (keeping `""` for peak-disabled
  rows), converts platform amounts with the recorded `fx_rate_micros`, applies deltas to
  existing `daily_usage_summaries` rows for quota-counting usage, and appends an
  `ai_model_price_corrections` audit row with normalized before/after snapshot JSON, the
  usage counts, and `corrected_at`. Any failure rolls everything back; the model's pricing cache
  is invalidated after commit. Correcting a snapshot with no usage still updates the
  snapshot with counts `0`. Price **adjustments** remain append-only snapshots and never
  rewrite history.
- **`usage_count` and delete protection for price snapshots.** Price objects now carry
  `usage_count`, the number of `llm_usage_logs` rows referencing the snapshot (accurate in
  price lists and correction responses; `0` in create responses and the model's
  `current_price`). `DELETE /admin/model-prices/{id}` returns `409` with
  `price snapshot has billed usage; correct it instead of deleting` when any usage row
  references the snapshot; unreferenced snapshots remain deletable, and correction audit
  rows are never deleted with the price or model.
- **Model group price endpoints follow the nanos contract.**
  `POST /admin/provider-model-groups/{id}/prices` accepts the same `base` + `rates`
  string-nanos body as single-model create (all four `base` fields and each rate's
  `amount_nanos` are required). `DELETE /admin/provider-model-groups/{id}/prices/{price_id}`
  deletes the snapshots and their rate rows for every variant and returns `409` when any
  variant snapshot is referenced by usage. New
  `POST /admin/provider-model-groups/{id}/prices/{price_id}/correct` requires explicit
  `peak_hours`, `base`, and `rates`, corrects every variant snapshot at that effective time,
  recomputes historical computed usage, and returns
  `{"models": [...], "affected_usage_count": N, "skipped_upstream_count": M, "resynced_usage_count": R}`.
- **Context-length tiers and independent cache-write pricing** are expressible through
  `rates` rows without adding columns. The WebUI price editor edits four base prices plus
  extension rows, warns when peak pricing is disabled (only base and wildcard rows apply)
  and when `base_cache_write_nanos` is `0` while input price is `> 0` (cache writes are
  free), supports the "append adjustment" vs "correct and recompute history" flows with a
  confirmation dialog, and disables deleting snapshots with `usage_count > 0`. Usage and
  quota views render nanos using string/BigInt arithmetic.

### Added

- **Credentials page and reference counts.** The console adds a credentials page (list with name,
  masked API Key, model/MCP reference counts and status, name search, create/edit/delete).
  Credential responses now include read-only `model_refs` and `mcp_refs` (row counts referencing
  provider models and MCP servers); credential names are unique after trimming and
  case-insensitive comparison on create and rename (`400 credential name already exists`).
- **Provider model group endpoints.** `POST /admin/provider-model-groups`,
  `PUT`/`DELETE /admin/provider-model-groups/{id}`,
  `POST /admin/provider-model-groups/{id}/prices`,
  `DELETE /admin/provider-model-groups/{id}/prices/{price_id}`, and
  `POST /admin/provider-model-groups/{id}/variants` manage `(provider, model_id)` groups and their
  credential variants transactionally: group updates sync model-level fields across variants,
  price writes/deletes apply to every variant, variant creation copies the representative's
  model-level fields and all price snapshots (including future-dated snapshots) with their rate
  rows, and deleting a group is refused with 409 while any variant is a service-model target. `GET /admin/provider-models` now populates
  `current_price`.
- **Provider page aggregation and multi-credential UI.** The providers page aggregates model
  entries by `(provider, model_id)`, expands them into credential variants, allows selecting
  existing/new/no credentials, edits model-level display name/capabilities/prices once with
  transactional sync to all variants, maintains each variant's credential/URL/enabled state and
  connectivity test, and shows credential names in service-model upstream candidates.
- **Anonymous model discovery.** `POST /admin/provider-models/discover` allows `credential_id=0`
  with an empty `api_key` to query the upstream `/models` anonymously without sending an
  `Authorization` header; `api_key` is retained for compatibility.

### ⚠️ Breaking

**The model routing contract is replaced: a public service model (`service_models`) now
routs to 1..N upstream provider models (`provider_models`) through scoped, prioritized target
edges, instead of key-bound `ai_models` with a `role=primary/fallback` pair.** There is no
automatic migration and no dual-write compatibility layer.

- **Tables**: `ai_models` is renamed `provider_models` (one row = provider + one key + one
  upstream `model_id`; it no longer stores an `api_key`). New: `service_models` (the public
  downstream name + its `routing_strategy`), `service_model_targets` (the N:N edges carrying
  `scope` / `scope_id` / `priority` / `enabled`), `api_key_service_models` (key visibility,
  replacing `api_key_models`). Deleted: `model_routers`, `api_key_models`,
  `llm_usage_logs.router_id`, the eight `settings.auto_router_*` columns.
  `llm_usage_logs` / `daily_usage_summaries` gain `service_model_id` and rename
  `ai_model_id` → `provider_model_id`; `ai_model_prices` renames its `ai_model_id` →
  `provider_model_id`; `api_key_models`/BYOK columns (`user_key_required`, binding `api_key`,
  `role`, `sort_order`) are gone. `sql/init.sql` then created **23 tables** (was 22 — the
  three guardrail/MCP tables stay; `model_routers`/`api_key_models` are removed).
- **Upgrading**: existing MySQL instances are **not** supported for in-place upgrade — back
  up, re-install with the new `sql/init.sql`, and re-create downstream names and routing
  edges (the old database cannot derive them). The six `sql/2026*.sql` incremental scripts
  (`20261123-cost-billing.sql`, `20261124-auto-routing.sql`, `20261124-model-capabilities.sql`,
  `20261130-model-compat-options.sql`, `20261214-guardrails.sql`, `20261214-mcp-gateway.sql`)
  and `sql/20261216-rate-limit.sql` apply to **pre-0.3.0 (0.2.x) only** and must not be run
  against a 0.3.0 schema. SQLite dev databases are rebuilt from AutoMigrate (reset
  the file).
- **Endpoints**: `/admin/models` → `/admin/provider-models` (CRUD, `/discover`,
  `/{id}/connectivity`, `/{id}/prices`); the seven `/admin/model-routers*` endpoints are
  removed. New: `/admin/service-models` CRUD, `/admin/service-models/strategies`,
  `/admin/service-models/{id}/preview`, and `/admin/service-models/{id}/targets` (+
  `/{target_id}`). `POST /admin/import` accepts the five-section payload
  (`credentials`, `provider_models`, `service_models`, `targets`, `keys`) in the order
  `user_groups → users → credentials → provider_models → service_models → targets → keys`.
  `GET /admin/usage/export` is unchanged (usage export).
- **Keys**: bindings are `service_model_id` sets — `role`, `sort_order`, `api_key` and
  `has_key` are gone; deleting a service model clears its targets, key bindings and
  `guardrail_bindings.scope=model` bindings in one transaction; deleting a provider model
  is refused while any target edge references it (409); `scope=model` guardrail bindings now
  point at `service_models.id`.
- **Data-plane contract**: the request must name a downstream service model (no `primary`
  fallback, no `provider/model_id` prefix disambiguation, no `auto` pseudo-model). Response
  bodies / `response_states.request_model` / `/v1/models` echo the downstream `name`; the
  served upstream `model_id` is reported in `X-AIGate-Routed-Model` (and
  `X-AIGate-Fallback-Model` when fallback applied). `X-AIGate-Router-Id` is removed.
  Upstream credentials are resolved live from the selected candidate's `credential_id`
  (first header secret) with **no** fallback to a model-owned key; an unavailable credential
  skips to the next candidate and only fails the request when every candidate is unusable.
- **Error message mapping** (contractual, English):

  | Scenario | 0.2.x | 0.3.0 |
  | --- | --- | --- |
  | `model` missing | chat/Responses fell back to primary; Anthropic `model is required` | `model is required` (400) |
  | downstream name not found | — | `unknown model` (400) |
  | name exists but not bound to this key | `requested model is not bound to this key` | `model not allowed for this key` (400) |
  | candidate set empty | `no available model for this key` | `no available upstream model for this model` (400) |
  | credential missing/disabled/undecryptable | silently fell back to the model's own `api_key`; decrypt failure → 500 | skip to next candidate (`slog.Warn`); all candidates unusable → 500 `internal server error` + `slog.Error` |
  | unknown routing strategy | — | `routing strategy is not available` (400) |

  The BYOK-only message `the bound model requires a user-provided key, but none is configured
  on this binding` is removed with BYOK.
- **`AGENTS.md` compatibility exception**: the repository convention that v0.x keeps API and
  configuration backwards compatible is explicitly waived for this release (a deliberate,
  breaking refactor). The `decision` routing strategy remains the sole registered strategy;
  `DecisionCaller`/`BreakerSource` now key on `service_model_id` instead of `router_id`.
- **Version note**: the historical `[0.2.0]` section already contains the sentence "Version
  bumped to `0.3.0`" (it described a column-adding migration script at the time). That is a
  different, older statement and does not refer to this release; this `[0.3.0]` entry is the
  actual `internal/version.Version` value.
- **Dashboard / CLI**: the console's routing page becomes the "Service models" page
  (providers page keeps upstream models); `aigatectl` renames `models` → `provider-models`
  and `routers` → `service-models` (70 commands; 85 admin routes, 56 wrapped, 22 MCP/guardrail
  plus 3 request-log and 4 target endpoints not wrapped).

### Added

- `provider_models` / `service_models` / `service_model_targets` / `api_key_service_models`
  entities and schema, with a normalized `service_models.name_key` unique index and target
  uniqueness `(service_model_id, provider_model_id, scope, scope_id)`.
- Routing chain: most-specific scope tier (`key > user > group > global`) without tier
  fallback, candidate set ordered by `(priority, provider_model_id)`, per-request quota
  check once, and **in-candidate-set** fallback when retries are exhausted.
- Console "Service models" page and provider-model editing on the providers page; usage
  views show both `provider_model_id` and `service_model_id`.
- Import payload with `credentials` and `service_models`/`targets` sections; preview result
  is now `{service_model_id, strategy, provider_model_id, model_id, model_name, cause, detail}`
  with no `fallback` field (`cause` uses `first_candidate`).
- **Rate limiting on the three inference ingresses.** `POST /v1/chat/completions`,
  `POST /v1/messages` and `POST /v1/responses` now enforce three independent 60-second
  fixed-window bucket groups (RPM and TPM each): key overall (`api_keys.rpm_limit` /
  `tpm_limit`), key × downstream service model (new `api_key_model_rate_limits` table,
  exposed as `model_rpm_limit` / `model_tpm_limit` maps keyed by downstream
  `service_models.name`), and upstream provider model (`provider_models.rpm_limit` /
  `tpm_limit`, counted against the `provider_model_id` actually selected). `0` = unlimited.
  RPM is counted once per request and never refunded; TPM reserves the input estimate plus
  an output reserve (default 1024) and settles against real usage at request end
  (multi-return / less-make-up). An upstream whose bucket is full is skipped for the next
  candidate; all full with no attempt → `429` (breaker-only skips keep `502`), and
  `background:true` Responses reserves the primary upstream before creating the queued row.
  `/v1/decisions`, `/v1/systemone`, internal routing decision calls, the MCP plane and
  `GET /v1/models` are not rate limited.
- **Shared Redis counters and 429 semantics.** New `-redis-url` / `AIGATE_REDIS_URL`
  (default empty): without Redis the limiter is in-process and enforced per instance only
  (startup warning `redis is not configured; rate limits are enforced per instance only`);
  `redis://` / `rediss://` share counters across replicas through `aigate:rl:`-prefixed
  keys with a 60 s TTL, and an invalid URL rejects startup (`invalid redis-url: ...`).
  A failed startup Ping only warns; Redis command errors fail open with `slog.Warn` and no
  failover to in-process counting. Rate limiting is **always** `429` with `Retry-After`
  (seconds, ≥ 1), unrelated to `-quota-exceeded-status`; OpenAI-style error body on
  chat/responses, Anthropic `rate_limit_error` envelope on `/v1/messages`, with messages
  `Key rate limit exceeded (rpm|tpm)`, `Key model rate limit exceeded (rpm|tpm)` and
  `Upstream model rate limit exceeded`. No `X-RateLimit-*` headers or new webhook events.
- **Schema, admin fields and console.** `sql/init.sql` now creates **24 tables** (was 23),
  adding `api_key_model_rate_limits` (so it shipped in 0.3.0); `sql/20261216-rate-limit.sql`
  is the upgrade-only, non-idempotent MySQL script for pre-0.3.0 instances (0.3.0 fresh
  installs already include it). Admin key CRUD accepts/returns `rpm_limit`, `tpm_limit`,
  `model_rpm_limit`, `model_tpm_limit` (negatives → 400 with English messages, unknown
  downstream names → 400; PUT maps are per-metric whole replacements), provider-model CRUD
  accepts `rpm_limit` / `tpm_limit`, the keys page gains RPM/TPM inputs plus a per-model
  limit editor and the provider models page gains RPM/TPM inputs. Import is deliberately
  not extended this release. Limits are read in real time so changes take effect
  immediately; deleting/disabling keys or models needs no bucket cleanup (60 s TTL).
  All fields are optional with default `0` = unlimited, so this remains backwards
  compatible in both API and configuration.

### Removed

- `model_routers` table/endpoints, `ai_models` table, `api_key_models`, `auto` pseudo-model,
  `user_key_required`/BYOK, `role`/`sort_order`, per-binding `api_key`, `llm_usage_logs.router_id`,
  `settings.auto_router_*`, `X-AIGate-Router-Id`, and the `provider/model_id` prefix matching.

### Added

- **Model metadata aliases.** Upstream `/models` listings are now normalised into one capability
  truth shape (id, display name, context window, max output, image support, effort levels),
  accepting capability-rich responses as well as the legacy OpenAI / Anthropic /
  Gemini shapes. `POST /admin/models/discover` returns those parsed values in a new `model_info`
  array while `models` stays a `string[]`, and the console shows a capability summary per fetched
  model and saves it with the selected models. `GET /v1/models` now projects the same truth into
  the aliases downstream agents read (`name`, `display_name`, `context_length`,
  `max_input_tokens`, `input` / `input_modalities`, `output_modalities`, `mode`, `effort`,
  `supported_reasoning_levels`, `reasoning`) on top of the unchanged four capability fields.
  `max_input_tokens` is a derived input ceiling (`context_window - max_output_tokens`), never a
  pass-through of an upstream value; non-positive results are omitted. Capability-derived aliases
  are omitted when unconfigured, identity/constant aliases are always present. No schema change.
  See `docs/API.md` §2 (`GET /v1/models`) and §3.1 (`POST /admin/models/discover`).
- **MCP gateway (M1).** `/mcp`, `/mcp/{name}`, `/mcp/sse` and `/mcp/enabled` (originally behind
  a `-mcp-enabled` / `AIGATE_MCP_ENABLED` switch, default `false`; removed in 0.3.0)
  aggregate registered upstream
  MCP servers behind `sk-` key authentication with per-key server/tool grants, server-prefixed
  tool names, Streamable HTTP and legacy SSE, and session-to-key binding. Admin CRUD, connectivity
  probes and tool catalogs live under `/admin/mcp/servers*`; keys carry a replaceable
  `mcp_servers: [{server_id, name, prefix, allowed_tools}]` grant view, and the console gains an
  MCP servers page. Tool calls are audited in `mcp_tool_calls` (metadata only, no bodies or
  credential plaintext) with `-mcp-call-retention-days` / `AIGATE_MCP_CALL_RETENTION_DAYS`
  (default 30). MySQL upgrades use the re-runnable `sql/20261214-mcp-gateway.sql`. See
  `docs/mcp.md` and `docs/API.md` §3.13/§5.
- **Log callbacks with Langfuse.** A new `-callback` / `AIGATE_CALLBACK` switch selects a
  pluggable log-callback implementation; the first one (`langfuse`) pushes one trace and one
  generation per inference request (chat completions, Anthropic messages and Responses, streamed
  or not, successes and failures) to the Langfuse ingestion API. Content is sent in full by
  default and can be redacted with `log_content=false`; credentials belong in
  `-callback-config-file`. Delivery is asynchronous and best-effort and never blocks the data
  plane. See `docs/log-callback.md` for coverage and limits.
- **Langfuse v4 (OTLP) callback.** A new `langfuse_otel` implementation sends one
  OTLP/HTTP JSON generation span per inference request to `/api/public/otel/v1/traces`,
  for Langfuse v4 `events_only` deployments where the legacy ingestion endpoint rejects
  trace and observation events. It shares the configuration parsing and the event field
  helpers with the existing `langfuse` implementation and needs no new dependencies. See
  `docs/log-callback.md`.

### Added

- **Guardrails now inspect request and response text on every inference ingress** — four
  kinds (`keyword`, `llm_judge`, `decision_model`, `http`), three stages (`pre_call`,
  `post_call`, `logging_only`) and site/model/key bindings, all configured through the new
  `/admin/guardrails*` and `/admin/guardrail-runs*` admin routes and the "Guardrails" console
  page. `pre_call` can block (`400 guardrail_violation`) or mask text before it reaches the
  upstream; `post_call` runs on the response side; `logging_only` only records hits and never
  changes traffic. Streaming uses `off` / `observe` / `buffer` modes, with v1 fixed to
  `block_only` rewriting. Guardrails are additive: with none configured the data-plane
  behaviour is unchanged apart from one atomic snapshot read.
- **Three incremental response headers and three webhook events make guardrail decisions
  observable.** `X-AIGate-Guardrails` lists the executed guardrails, `X-AIGate-Guardrail-Outcome`
  gives the final decision (`allow` / `flag` / `mask` / `block` / `error`), and
  `X-AIGate-Request-Id` (shared with the existing request-log contract) correlates a request
  with its `guardrail_runs` rows. The new `guardrail.blocked`, `guardrail.flagged` and
  `guardrail.error` event types can be subscribed to like any other webhook event. Error bodies
  keep the standard envelope but may set `type` to `guardrail_violation` (`400`),
  `guardrail_unavailable` (`503` under `fail_closed`), `unknown_guardrail` (`400`) or
  `guardrail_reload_failed` (`500` on the admin plane), plus `guardrail_name`,
  `guardrail_kind`, `stage` and `categories`.
- **Preset patterns, policy templates and a test panel** — 85 embedded content-filter
  patterns with RE2-compatible assertions (`/admin/guardrails/presets`, `/admin/guardrails/kinds`),
  16 policy templates that instantiate in one transaction and always produce **disabled,
  unbound** guardrails (`/admin/guardrails/templates`, `.../templates/{id}/instantiate`), and
  `POST /admin/guardrails/{id}/test` for trying a configuration against sample text. The test
  panel does not write `guardrail_runs` or emit webhooks, but judge/decision/HTTP guardrails
  **do make real upstream calls**, so it is rate-limited to 20 calls per minute per admin.
- **`-guardrail-run-retention-days`** (`AIGATE_GUARDRAIL_RUN_RETENTION_DAYS`, default `0` =
  keep forever, `0`–`36500`) controls pruning of `guardrail_runs` rows, with the same
  "prune once at startup, then hourly" behaviour as `webhook-delivery-retention-days` /
  `response-retention-days`. Audit records therefore do not grow forever only when an operator
  explicitly opts in.
- **MySQL schema migration** — three new tables (`guardrails`, `guardrail_bindings`,
  `guardrail_runs`) in `sql/init.sql` for fresh installs, plus the idempotent
  `sql/20261214-guardrails.sql` for in-place upgrades. No existing table is altered; SQLite
  continues to be handled by `AutoMigrate`. Deployment, operations and the v1 known limits are
  documented in `docs/guardrail.zh-CN.md`.
- **The caller cannot weaken a guardrail through the request.** `metadata.guardrails` only
  *names* guardrails to enable and is stripped before forwarding; there is no opt-out key, so
  disabling a guardrail is an admin-console action (`enabled=false` or removing bindings).

### Fixed

- **The provider form no longer discards an API key silently.** Typing a key without a
  credential name used to skip credential creation entirely while still saving the models, so
  every later "test connectivity" hit the upstream unauthenticated and reported
  `invalid_api_key` with no hint that the key was never stored. Saving now stops with an
  explicit message instead (masked values that mean "keep the stored key" are not affected, and
  leaving the key blank while keeping the credential name still means "keep the stored key").
- **The connectivity probe says when no local key is configured.** If a model resolves to an
  empty upstream key and the upstream answers 401, the failure message now appends
  `no upstream API key is configured for this model ...`, so a missing credential is not
  mistaken for a wrong one. `error_kind` stays `invalid_api_key`, and an empty key alone is not
  treated as a failure, because local Ollama / vLLM endpoints often need no auth.

### Changed

- **Minimum Go version raised to 1.27.** `go.mod`, the CI container image and the
  Dockerfile build stage now require Go 1.27; the GitHub workflows follow `go.mod`.
- **Private and loopback upstreams are now allowed by default.** A self-hosted gateway's
  upstreams are frequently local or on the intranet (Ollama / vLLM, a self-hosted model
  service, a local API proxy such as one-api), and strict-by-default made the console's
  "fetch model list" step fail with `network unreachable: target address not allowed:
  127.0.0.1` on a provider that was in fact reachable. `-allow-private-upstreams` /
  `AIGATE_ALLOW_PRIVATE_UPSTREAMS` now default to `true`; run with `=false` for the previous
  strict behaviour.
- **The always-denied set is unchanged.** Cloud metadata endpoints, link-local, unspecified,
  multicast/broadcast, `0.0.0.0/8`, `192.0.0.0/24`, `240.0.0.0/4` and the TEST-NET ranges stay
  blocked in every configuration, and URL, dial-time and redirect validation still run on every
  outbound request (upstreams and webhook receivers alike).

### Added

- **Upstream failures no longer surface as user-visible errors** — three layers, all opt-in per
  model through `compat_options`, all defaulting to the previous behaviour:
  - **L1 retry** — `max_retries` now applies to **every** data-plane route (`/v1/chat/completions`,
    `/v1/messages`, the `chat` conversion route, the `messages` route and the
    `openai-responses` passthrough), not just the last two. Retries happen before any byte
    reaches the client, on connection failures, `429`, `5xx` and `529`, with the same 1 s / 3 s
    backoff. Request bodies are replayed through `GetBody`, and every abandoned response body is
    drained and closed so a retry cannot leak a connection.
  - **L2 circuit breaker** — `breaker_threshold` / `breaker_cooldown_seconds` open a per-model
    breaker after N consecutive availability failures **within a 60 s window**. While open, the model
    is skipped entirely (including as a fallback target), so a request is not sent into an upstream
    that is already down. The counter is cleared by a success, by a failure more than the window
    after the previous one, and by the cooldown elapsing — so a single blip never accumulates into a
    trip, a model that fails twice a day is never tripped, and an upstream that stays down still
    gets a probe after its cooldown instead of being skipped forever.
  - **L3 fallback** — `fallback: "on"` switches to the next `role=fallback` model bound to the key
    (by `sort_order`) once retries are exhausted. The model actually used is reported in the
    `X-AIGate-Fallback-Model` response header, on every ingress (`/v1/chat/completions`,
    `/v1/messages`, `/v1/responses`) and on both streaming and non-streaming requests; the header
    is set before the attempt starts, because response headers are only mutable before the first
    byte is written. Its absence means no fallback happened.
- **Three hard rules keep fallback from corrupting a response or hiding a bug**:
  - it only happens **before the first byte is written** — falling back mid-stream would emit a
    second `response.created` and break the client's SSE state machine;
  - a fallback target whose `context_window` cannot hold the same history is skipped, so the
    switch cannot immediately fail with a context-length error;
  - `4xx` responses never trigger a retry or a fallback — the request itself is at fault, and
    switching models would only mask the defect.

### Fixed

- **Tool results containing images no longer blow past the upstream context window** — tools such
  as `view_image` return `[{"type":"input_image","image_url":"data:image/png;base64,..."}]`. The
  chat route only looked for a `text` field in those parts and, finding none, JSON-serialised the
  whole array into the `tool` message, so the base64 payload was tokenised as ordinary text. A
  single 1.6 MB screenshot costs about 1.13 M tokens that way — past minimax-m4's 1,024,000-token
  window — and the upstream answered with a blanket
  `400001 the request was rejected by an internal MaaS component`. Because clients resend the
  whole history every turn, one screenshot wedged the conversation permanently. The chat route now
  extracts images from tool results and sends them as real `image_url` parts on a `user` message
  following the tool results, matching what the Anthropic `messages` route has always done; the
  tool message keeps only its text parts plus a short marker. Measured on the failing conversation,
  the same 2 MB request drops from about 1.13 M prompt tokens to 110,299 and returns `200`.
  Images are flushed only after the whole run of tool results, so an assistant message's parallel
  `tool_calls` stay answered by contiguous `tool` messages.

### Fixed

- **Histories that start with a tool call no longer fail on TokenPlan upstreams** — a Responses
  `input` whose first item is a `function_call` / `custom_tool_call` (common after compaction,
  trimming, or resuming mid-conversation) translated to a chat `messages` array that begins with
  an `assistant` message carrying `tool_calls`. Some chat-completions upstreams (Tencent Cloud
  TokenPlan's MiniMax and Kimi) require the first non-system message to be `user` and otherwise
  reject the request with `400001 the request was rejected by an internal MaaS component`.
  Because clients resend the whole history every turn, one such turn wedged the conversation
  permanently. The chat route now prepends a short, instruction-free `user` message when the
  sequence would otherwise start with `assistant` or `tool`; requests that already start with a
  `system` / `developer` / `user` message are left untouched.
- **Truncated histories ending on a tool call no longer fail on TokenPlan upstreams** — a history
  that stops right after a `function_call` / `custom_tool_call` (the call was issued but its result
  was never written back, e.g. after compaction, trimming, or resuming mid-conversation) translated
  to a chat `messages` array ending with an `assistant` message whose `tool_calls` are unanswered.
  The same upstreams reject that shape with the same `400001`, wedging the conversation for the
  same reason. The chat route now appends a placeholder `tool` result for every unanswered call;
  the placeholder says explicitly that no result was recorded, so the model does not mistake it for
  a real tool run. Already balanced sequences are left untouched.

### Fixed

- **Codex MCP and `apply_patch` tools reach chat-completions upstreams** — when `/v1/responses`
  was translated to chat completions (e.g. Kimi, DeepSeek or any `openai-completions` model),
  only `function` tools were declared. Codex sends MCP servers as `namespace` tools and
  `apply_patch` as a `custom` tool, so the model saw none of them: it typically replied with one
  sentence about what it was going to do and the turn ended a few seconds later. The chat route
  now uses the same tool mapping as the Anthropic `messages` route: `namespace` tools are
  flattened to `namespace__name`, `custom` tools are projected to a single `input` string
  parameter, `additional_tools` input items are declared, and `tool_choice` naming a tool is
  rewritten to the flattened name. Calls come back as `function_call` with `namespace` or as
  `custom_tool_call` (streaming emits `response.custom_tool_call_input.done`), and history
  `custom_tool_call` / `custom_tool_call_output` items are replayed instead of dropped.
- **Completed chat streams are no longer billed as 502** — after `data: [DONE]` the gateway kept
  reading until the upstream closed the connection. Codex disconnects as soon as it receives
  `response.completed`, so the read failed with `context canceled` and a successful request was
  logged as `502` with zero tokens. The OpenAI-compatible stream now returns on `[DONE]`, and a
  read error after the upstream already finished is recorded as `200` with its usage (and the
  round is persisted when `store` is on).

### Fixed

- **WebP screenshots no longer break Anthropic conversations** — Anthropic intermittently
  rejects some WebP images (large, lossless, ICC-tagged — the kind screenshot tools export)
  with `400 Could not process image`. Because Codex-style clients resend the whole history
  every turn, one such image made every following turn fail until the history was
  compacted. Inline images bound for an Anthropic upstream (the `/v1/responses` `messages`
  route and chat-to-Anthropic translation) are now normalized: WebP is re-encoded as PNG at
  its original size, and images over 8000 px or 5 MB are scaled down (PNG, falling back to
  JPEG q85). This includes extended WebP files that set the alpha flag on a lossless
  payload, which Go's decoder rejects on its own. Images that cannot be decoded, and GIFs,
  are forwarded unchanged, and conversions are cached so a repeated history image is
  decoded once.

### Changed

- **The data-plane request body limit now defaults to 200 MiB** (was 1 MiB) —
  `-max-request-body-mb` / `AIGATE_MAX_REQUEST_BODY_MB` still accepts 1–1024, and the
  admin and user planes stay at 1 MiB. Codex-style clients resend the whole history plus
  screenshots on every turn, so the old default turned ordinary long conversations into
  `413 request body too large`, and context compaction (which also uploads the full
  history) failed for the same reason. Deployments that set the variable explicitly are
  unaffected.

### Fixed

- **`developer` messages no longer break OpenAI-compatible chat upstreams** — Codex sends
  its instructions as `role: developer`. When a `/v1/responses` request was translated to
  `/v1/chat/completions`, that role was forwarded as is, and upstreams that only accept
  `system` / `user` / `assistant` / `tool` (for example Tencent Cloud TokenHub) rejected
  every turn with `400001 request parameters are malformed`. The gateway now rewrites
  `developer` to `system` before calling a chat-completions upstream; `developer` already
  has system-level priority, so the prompt meaning is unchanged.

### Fixed

- **Model `context_window` / `max_output_tokens` now constrain forwarding, not just the
  console** — before, a client (Codex) that sized `max_output_tokens` from the capability
  table could send an output budget above what the upstream model accepts, and the upstream
  answered `400` while the gateway only reported a generic error. `/v1/responses` and
  `/v1/chat/completions` now cap the requested output to `min(model max_output_tokens,
  context_window − estimated input − 4096)`, with a floor of 1024 tokens. The cap only
  tightens; a stricter key-level limit still wins, and models without the two fields behave
  exactly as before.
- **Upstream 4xx/5xx bodies are passed through on the Responses stream path** — when a
  translated (`/v1/responses` ⇄ chat completions) request failed before any response event
  was produced, the gateway replaced the upstream error body with its own
  `upstream returned status N`. Callers now see the real cause (quota exhausted, invalid
  API key, `max_tokens` over limit, malformed parameters) instead of a status code.

## [0.2.0] - 2026-12-07

### Added

- **Model compatibility options (`compat_options`) for `/v1/responses`** — `ai_models`
  gains a `compat_options` JSON object (also on `POST`/`PUT /admin/models`, the model
  response and `POST /admin/import`), strictly validated (unknown fields and out-of-range
  values are rejected with a `400` naming the field). It adapts Responses traffic per
  model: default / capped `max_output_tokens`, default `reasoning.effort`, fixed
  `upstream_headers` (e.g. `anthropic-beta`), `reasoning_history` filtering for
  `openai-responses` passthrough (`keep` / `openai_only` / `drop`), `repair_history`
  (drops foreign or mismatched item ids and repairs tool-call history, so switching models
  mid-session no longer fails with `400`), and `strip_images`. Models without the option
  behave exactly as before. Upgrade path: `sql/20261130-model-compat-options.sql`.
- **Responses ⇄ Anthropic Messages route** — with `compat_options.responses_route:
  "messages"`, `anthropic-messages` models are translated directly instead of through chat
  completions, keeping `system`, signed thinking blocks (replayed on the next turn via
  `reasoning.encrypted_content`), adaptive or budget thinking with effort mapping,
  `custom` tools such as Codex `apply_patch` (returned as `custom_tool_call`), namespace
  tools and images inside tool results. History is repaired before conversion; the route
  retries before the first byte (`max_retries`), retries once without history thinking
  when a signature is rejected, enforces `stream_idle_timeout_seconds`, and turns a
  context-length `400` into `response.failed` with `code: context_length_exceeded` so
  Codex compacts and retries. Streaming, non-streaming, `store` and `background` are
  supported.
- **Configurable data-plane body limit** — `-max-request-body-mb` /
  `AIGATE_MAX_REQUEST_BODY_MB` (default `1`, range 1–1024) raises the `/v1/*` request body
  limit for agent clients that resend full histories and screenshots; admin and user
  planes stay at 1 MiB.

- **Request-log plugin capability (pluggable raw request/response capture)** — request
  logging is now a replaceable capability: one `requestlog.Plugin` interface, a named
  registry (`Register` / `Names` / `Open`), and an edge middleware that tees the raw
  client-side request and response bodies (including raw SSE bytes) for every inference
  ingress, then writes asynchronously through a bounded queue so the data plane is never
  blocked. Each captured request carries the request ID returned in the
  `X-AIGate-Request-Id` response header. Three implementations ship in-tree: `none`
  (no-op), `sqlite` (its own `request_logs` table in a local SQLite file) and `es`
  (Elasticsearch 8.x/9.x over stdlib `net/http`, no new dependency). Each implementation
  owns its own schema and configuration; the core `sql/init.sql` is untouched, so
  **no SQL migration is needed (不需要 SQL 迁移；核心 schema 未变)** — MySQL deployments
  need no incremental script. Enabled by three new flags: `-request-log` /
  `AIGATE_REQUEST_LOG` (default `none`), `-request-log-config` /
  `AIGATE_REQUEST_LOG_CONFIG` (default empty, inline JSON object) and
  `-request-log-config-file` / `AIGATE_REQUEST_LOG_CONFIG_FILE` (default empty, JSON file
  path; takes precedence, and is where ES credentials belong so they stay out of argv).
  The capability is **off by default (默认关闭)**: with `none` the middleware is not
  installed and no request/response body is written to disk. Admin read endpoints
  `GET /admin/request-logs` (paginated metadata-only rows) and
  `GET /admin/request-logs/{id}` (full entry with bodies and whitelisted headers) are
  registered only when a plugin is enabled; the list accepts **13 filter parameters**
  (`start`, `end`, `api_key_id`, `api_key_hash`, `model`, `path`, `status_code`,
  `stream`, `min_latency_ms`, `max_latency_ms`, `q`, `page`, `page_size`) with a shared
  half-open UTC `[start, end)` range and a 10000 result window. Credential headers are
  hashed, never stored, and the raw plugin config is never logged. A new **Request logs**
  page in the WebUI lists metadata and expands a row into the full request/response
  bodies. See `docs/request-log.md` / `docs/request-log.zh-CN.md` for the plugin
  contract, per-implementation configuration, retention and the three-step recipe to
  add another implementation.

- **Request-log `cls` implementation (Tencent Cloud Log Service)** — a fourth built-in
  implementation writes captured request/response records to Tencent Cloud CLS and fully
  implements `Write` / `Search` / `Get`, so the admin list/detail and the WebUI page work
  unchanged. Built on `tencentcloud-sdk-go` (`DescribeIndex` / `ModifyIndex` /
  `SearchLog` / `UploadLog`); the `LogGroupList` for `UploadLog` uses a hand-written
  protobuf encoder, so no `protoc` toolchain is needed. `Init` probes the topic index and
  creates or fills it automatically, validating field types (**fail-fast**: refuses to
  start if probing fails or an existing field has the wrong type), so the key needs
  `ModifyIndex`. Configuration is `region`, `topic_id`, `secret_id`,
  `secret_key`, `timeout`, `compress_type`. **No `retention_days`**: CLS cannot delete by
  condition, so retention is owned by the log topic lifecycle configuration and the
  gateway never prunes. `Search` / `Get` default to the last 7 days; `Search` issues two
  calls (results + `count(*)`) with `total` degrading to 0 if the count fails; `page_size`
  is capped at 500; `q` is escaped so it cannot open a CQL SQL pipe.

- **`auto` pseudo-model (cost-aware routing)** — `GET /v1/models` now lists an `auto`
  entry (owned_by `aigate`) when enabled, and `model: "auto"` on
  `/v1/chat/completions`, `/v1/messages` and `/v1/responses` is routed to the cheapest
  bound model that can handle the request. Candidates are the key's own bindings, using
  the same resolvability filter as `/v1/models` (a `user_key_required` binding with no
  key is excluded, so a routed request never fails for a reason the caller did not
  cause); decision-protocol models are always excluded. Short, single-turn requests that
  hit a local "this is simple" signal skip the classifier and take the cheapest priced
  candidate; everything else asks the configured decision model (a `choice` question
  built from the candidate list, described only by *relative* price tier, never absolute
  numbers). Every failure — no decision model, timeout, non-200, an unknown or
  out-of-pool choice — falls back to the key's primary model, so `auto` never turns a
  normal request into an error. A process-local circuit breaker (30s default cooldown)
  stops repeated timeouts. The response body still echoes `auto`; the model actually used
  is reported in the `X-AIGate-Routed-Model` header. If a key binds a real model named
  `auto`, that explicit binding wins over the pseudo-model. **Billing**: the decision
  call is recorded in usage detail but does *not* count toward quota — a new
  `llm_usage_logs.count_toward_quota` column (default `1`) excludes such rows from the
  global/user/key/group token sums and the cost sum, and the daily rollup is skipped for
  them, so `quota_day` is unaffected too. Existing rows default to `1`, so upgrading
  changes no current behavior. MySQL deployments need
  `sql/20261124-auto-routing.sql`.

- **Model routers (configurable routing rules)** — routing is now a first-class
  resource rather than a single site-wide switch. A new `model_routers` table holds one
  row per rule: a name, a **strategy**, strategy-private `config` JSON, a **scope**
  (`global` / `group` / `user` / `key`) plus scope id, a `priority`, and an enabled
  flag. Adding a strategy needs no schema change, no data-plane change and no page
  change: it is one Go type implementing the `Strategy` interface (`Name`, `Describe`,
  `ValidateConfig`, `Select`) registered in an `init`, and the admin API publishes each
  strategy's field list so the console renders its form from the server's descriptor.
  `decision` (the previous `auto` behavior) is the first strategy. A request is matched
  to exactly one rule: the most specific scope wins (`key` > `user` > `group` >
  `global`), and within one scope the lowest `priority` wins; duplicate
  `(scope, scope_id, priority)` is rejected at write time rather than resolving
  randomly at run time. Only requests naming `model: "auto"` are routed — a request
  naming a real model is untouched. The circuit breaker is per router, so one dead
  decision model does not stop the others. `llm_usage_logs` gains `router_id` so usage
  can be aggregated per rule, and the routed model and matched rule are returned in the
  `X-AIGate-Routed-Model` and `X-AIGate-Router-Id` response headers. Upgrading migrates
  an existing `settings.auto_router_*` configuration into one `global` `decision` rule
  named `auto` (only when it was enabled), so behavior is unchanged after the upgrade;
  the old settings columns are kept for one release as a rollback path and are no
  longer read. MySQL deployments need `sql/20261124-auto-routing.sql`.

- **Model routing admin API and console page** — seven admin endpoints manage rules:
  list, create, read, update, delete, plus `GET /admin/model-routers/strategies` and
  `POST /admin/model-routers/{id}/preview`. The strategies endpoint publishes each
  strategy's config field list (`string`/`int`/`bool`/`enum`/`model`, with defaults,
  ranges and required flags) so a client renders a strategy's form without hardcoding
  it; the preview endpoint runs a rule's strategy for a real key and reports the model
  and cause it would pick without sending anything upstream — including the case where
  it would fall back to the key's primary model. Structural validation (name, strategy,
  legal scope, scope id, unique priority) lives in the admin plane and config validation
  is delegated to the strategy, so a misconfigured rule is a `400` rather than a runtime
  surprise; the strategy normalizes `config` on write. The console gains a **Model
  routing** page (`/ui/model-routers`) with a rules table, an edit drawer whose strategy
  fields come from the server, and a preview panel. `aigatectl routers` is still to
  come.

- **Gemini upstream protocol** — `ai_models.model_type` gains `gemini-generate-content`,
  so a model can be backed by the Google Generative Language API
  (`https://generativelanguage.googleapis.com/v1beta`). All three chat ingresses reach it,
  cross-protocol translated as usual: text (single and multi-turn), tool calling
  (single-round and multi-round with `thoughtSignature` round-tripping), streaming, and
  images. Images become `inlineData` for base64 data URIs and `fileData` for `https` URLs
  with a known extension; the gateway never downloads an image itself, so the user-supplied
  URL is fetched by Google instead of becoming a new outbound request from the gateway.
  `thoughtSignature` rides on the returned tool-call `id` as `call_xxx_ts_<signature>` and is
  stripped back to the base id before the request reaches Gemini, with Gemini's
  `skip_thought_signature_validator` sentinel covering clients that do not echo the id.
  `reasoning_effort` maps to `thinkingBudget` on the 2.5 family (per-model ranges) and to
  `thinkingLevel` on Gemini 3 and later, because `thinkingBudget` was removed there; an
  unrecognised model name omits `thinkingConfig` rather than guessing a budget that would be
  rejected. `n > 1` returns 400, since only the first candidate would otherwise be returned.
  Known degradation: through `/v1/responses` the signature always falls back to the sentinel,
  because that ingress does not carry reasoning items.

- **Decision models (both protocols)** — the gateway now serves decision models, which
  answer typed questions with calibrated probabilities instead of text, on two new
  data-plane routes: `POST /v1/decisions` (OpenAI Decisions, aliases `/decisions`) and
  `POST /v1/systemone` (TypeSafe System One, alias `/systemone`). Two new
  `ai_models.model_type` values select the upstream format — `openai-decisions` and
  `systemone` — and either ingress reaches either upstream: same-protocol calls pass
  through, cross-protocol calls are translated through an internal representation
  (`predicate` <-> `noul`, `choices` <-> `criteria`, `levels` <-> `criteria` array,
  `box` <-> `box`, message arrays flattened into `state` with `\n\n`). Fields a target
  protocol cannot express (`assets`, `safety_identifier`, non-user input roles) are
  rejected with a 400 that names them rather than silently dropped. Neither route
  streams. The new `ai_models.billing_mode` column (`per_token` default, `input_only`
  for decision models) records decision usage as input-only, so usage rows carry
  `completion_tokens = 0` while responses keep the upstream `usage` verbatim. The admin
  API and console accept the new model types, `POST /admin/models/{id}/connectivity`
  probes a decision model with a yes/no question and replies `yes=<probability>`, and
  changing `model_type` across the chat/decision families is refused while the model is
  still bound to keys. MySQL deployments need
  `ALTER TABLE ai_models ADD COLUMN billing_mode VARCHAR(32) NOT NULL DEFAULT 'per_token' AFTER model_type;`

- **Build info everywhere** — a public, unauthenticated `GET /version` returns the running
  binary's `version`, `commit`, `build_time`, `dirty`, `go_version` and `started_at`, so an
  operator can confirm which code and commit a deployment actually serves. The value is
  assembled by the new `internal/version` package: `version` is injected at build time via
  `-ldflags` (Makefile and Docker `--build-arg VERSION`; the Makefile default is
  `git describe --tags --always --dirty`, so it is not strict SemVer), while `commit`/`build_time`
  fall back to the VCS metadata the Go toolchain stamps automatically, so even a bare
  `go build` reports a real commit. `dirty` is only meaningful for builds made from a
  working tree; Docker and CI builds copy a clean tree and always report `false`.
  `-version` now prints the same information,
  `aigatectl build-info` (alias `version --remote`, which prefixes a line naming the
  local binary and the gateway URL, written only after a successful response) queries
  the gateway, while bare `aigatectl version`
  keeps reporting the CLI binary itself, and the admin
  console shows the version and short commit at the bottom of the sidebar with the full
  details on hover. `/healthz` is unchanged.

- **`aigatectl` management CLI** — a second binary (`make build-cli` → `bin/aigatectl`)
  that exposes all 53 non-`/v1/*` endpoints (39 `/admin/*` + 12 `/api/user/*` +
  `GET /healthz` + `GET /version`) as discoverable commands, built on a reusable `internal/client` HTTP
  client and covered by end-to-end tests. Credentials are read only from the environment;
  see [docs/CLI.md](docs/CLI.md).
- **Model discovery** — `POST /admin/models/discover` lists the model ids an
  upstream exposes, using a stored credential or a one-off key. Outbound calls
  share the data-plane SSRF protection and reuse the connectivity `error_kind`
  enum. The admin console uses it to populate the model picker when a provider
  is added.
- **Admin Web UI** — a React SPA embedded in the same binary and served under
  `/ui/` (with `/` redirecting there). Covers models, credentials, keys, users,
  groups, usage (summary, request logs, CSV export), settings, webhooks and
  import; English and Simplified Chinese with instant switching. Built with
  pnpm + Vite and embedded via `go:embed` from `internal/webui`, so a plain
  `go build` still works without Node thanks to a committed `.gitkeep`
  placeholder. `make build` now builds the frontend first, the Dockerfile gains
  a Node stage, and CI adds a webui job with Vitest and Playwright.
- **Responses API ingress** — `POST /v1/responses` plus the lifecycle endpoints
  `GET /v1/responses/{id}`, `DELETE /v1/responses/{id}` and
  `POST /v1/responses/{id}/cancel`, authenticated by `sk-` data-plane keys.
  Streaming and non-streaming, with gateway-issued `resp_` IDs, Responses SSE
  events on the translation path, and a `response.deleted` reply for deletes.
- **`openai-responses` upstream protocol** — a new `ai_models.model_type` value
  alongside `openai-completions` and `anthropic-messages`, completing the 3×3
  ingress × upstream matrix: `/v1/responses` reaches every upstream type
  (passthrough for `openai-responses`, translation through chat completions
  otherwise), `/v1/chat/completions` and `/v1/messages` reach
  `openai-responses` upstreams through the provider adapter. All paths force
  the upstream `store:false`; the URL is joined as `<url>/responses`, so `url`
  must include `/v1` (unlike `anthropic-messages`, whose `url` is a bare host).
- **Stateful responses** — `store`, `previous_response_id`, `conversation` and
  `background` on `/v1/responses`, backed by a `response_states` table holding
  the cumulative item snapshot. **`store` defaults to `true`**, so a request
  that omits it is still persisted (7 days by default); `store:false` only
  stops the current turn from being written and does **not** prevent the
  gateway from reading a `previous_response_id`/`conversation` history.
  `background:true` returns a `queued` object immediately and runs the job
  asynchronously with cancel propagation to the upstream; rows abandoned by a
  restart are marked `failed` (`interrupted by restart`).
- **New configuration** — `-allow-response-storage` /
  `AIGATE_ALLOW_RESPONSE_STORAGE` (default `true`; `false` disables all stateful
  features and rejects an explicit `store:true` with `400` rather than silently
  rewriting it), `-response-retention-days` /
  `AIGATE_RESPONSE_RETENTION_DAYS` (default `7`, `0` = keep forever, `<= 36500`),
  and `-response-background-timeout` / `AIGATE_RESPONSE_BACKGROUND_TIMEOUT`
  (default `30m`, must be positive).

- **Cost billing** — the gateway can now account requests in **money** next to
  tokens. Each model carries append-only price snapshots with six raw unit
  prices (peak/off-peak × cache-hit input / cache-miss input / output, stored as
  integer micros per million tokens), written through the new
  `GET|POST /admin/models/{id}/prices` and `DELETE /admin/model-prices/{id}`;
  `ai_models` gains `currency`, `enable_peak_pricing` (default `false`) and
  `use_upstream_cost` (default `true`), and model responses echo them plus the
  currently effective `current_price`. Every usage row records two amounts
  frozen at accounting time — `cost_vendor_micros` in the model currency and
  `cost_platform_micros` in the new global `settings.platform_currency`
  (default `CNY`) — so later price, rate or currency changes never rewrite
  history; a request billed through a currency pair with no effective rate keeps
  its vendor amount and records `0` for the platform amount. Peak pricing is
  data, not code: each snapshot carries a `peak_hours` JSON schedule (IANA
  timezone, `HH:MM` windows on `time.Weekday` days, half-open,
  midnight-wrapping) and a new **billing calendar**
  (`GET|PUT /admin/billing-calendar`, `DELETE /admin/billing-calendar/{date}`)
  overrides the weekday rule with holidays and make-up working days.
  Off-peak is billed whenever `enable_peak_pricing` is `false`; an unevaluable
  schedule bills peak (fail-closed), and the admin plane rejects schedules that
  cannot be evaluated. FX rates are append-only snapshots too
  (`GET|POST /admin/currency-rates`, `DELETE /admin/currency-rates/{id}`,
  `rate_micros` meaning "1 unit `from` = `rate_micros`/1e6 units `to`", bounded
  to 1..1e9, same-currency pairs refused). Upstream-reported `usage.cost > 0`
  wins over computed prices when `use_upstream_cost` is on. Quota rules gain an
  optional `unit` (`token` default, or `cost` compared against settlement-currency
  micros, `limit` capped at 9e12), and requests that reach the upstream but fail
  (interrupted streams, upstream error bodies) are billed instead of being
  dropped. Admin writes invalidate the data plane's in-process caches
  immediately. The console gains the price editor, model pricing controls,
  `/billing-calendar`, `/currency-rates`, the settlement-currency setting, cost
  columns in usage and a spend card on the dashboard; `aigatectl` gains
  `prices`, `calendar` and `rates`.

### Fixed

- **Responses passthrough stream truncation** — the passthrough SSE writer now reports the
  full byte count to its caller, so long streams are no longer cut short.
- **Tool-call history when text follows a call** — assistant text emitted between a
  `function_call` and its output is merged into the same tool-calls message instead of
  being emitted as a separate assistant turn, so OpenAI-compatible upstreams no longer
  reject the replayed history.
- **Model capability declarations rendered in the console** — the model picker shows the
  declared context window and effort ladder instead of an unlabeled list.

### Added

- **Model capability declarations** — `ai_models` gains `context_window`,
  `max_output_tokens`, `supports_image` and `effort_levels` (also on
  `POST`/`PUT /admin/models` and in the model response), and `GET /v1/models`
  now includes all four per entry so a downstream agent can size its own
  requests: `context_window` and `max_output_tokens` as integers (or `null` when
  unconfigured), `supports_image` as a boolean, `effort_levels` as an ascending
  array (or `null`). They are **declarations only** — the gateway performs no
  logic on them: long prompts, image input and an unlisted `reasoning_effort`
  are all forwarded unchanged, and output length is still capped solely by the
  key's `max_tokens`. The model edit drawer in the WebUI edits them.
  `effort_levels` is validated (known levels, no duplicates) and stored in
  ascending ladder order. Upgrade path: `sql/20261124-model-capabilities.sql`.

### Changed

- **Pricing settings moved into the price drawer** — the model edit drawer no
  longer carries the pricing currency or the peak/upstream-cost switches; the
  price drawer now opens with a "Pricing settings" block that saves them back to
  the model (they stay model-level, not per price version) and then appends
  price snapshots in that currency. The provider list also shows each model's
  price status inline.
- **Usage reports carry amounts** — the usage summarize/log/export responses are
  extended, additively: summary rows gain `currency`, `cost_vendor_micros`,
  `cost_platform_micros` and, when a row spans currencies, `mixed_currency`
  (with `cost_vendor_micros` pinned to `0` outside `group_by=model`), the summary
  envelope gains `total_cost_platform_micros` and `platform_currency`, detail
  rows gain `currency`, `cost_vendor_micros` and `cost_platform_micros`, and the
  CSV export gains the two `cost_*_micros` columns before `created_at`. The
  user-plane `/api/user/quota` view gains `usages[].unit`. Quota rejections keep
  their status, message and `Retry-After`, but the error body now names the
  measurement with `unit` (`token` / `cost`) and, for cost rules, `currency`.
  Existing rows read back as `0`, which matches "billing starts when accounting
  starts", and rules without `unit` still mean tokens and are stored
  byte-identically.
- **Schema upgrade step** — `sql/20261123-cost-billing.sql` adds the three new
  tables (`ai_model_prices`, `billing_calendar`, `currency_rates`) and the new
  columns (`ai_models.currency` / `enable_peak_pricing` / `use_upstream_cost`,
  `llm_usage_logs.cost_vendor_micros` / `cost_platform_micros`,
  `daily_usage_summaries.cost_vendor_micros` / `cost_platform_micros` /
  `currency`, `settings.platform_currency`) for an **existing** MySQL database;
  `sql/init.sql` already contains all of it for fresh installs. The file is
  deliberately **not** idempotent — MySQL 8 has no `ADD COLUMN IF NOT EXISTS`,
  so re-running it fails loudly with `Duplicate column name` rather than
  silently skipping a missed change. SQLite deployments get everything from
  AutoMigrate at startup. Version bumped to `0.3.0`.

## [0.1.0] - 2026-10-02

First release: a single-binary, self-hostable LLM gateway with a data plane
(OpenAI-compatible + Anthropic Messages), an admin plane, a user-facing API, and
an outbound webhook event channel.

### Added

- **Core proxy** — `POST /v1/chat/completions` (streaming and non-streaming) and
  `GET /v1/models`, authenticated by `sk-` data-plane keys. Case-insensitive
  model resolution with primary fallback, forced replacement of the upstream
  model ID, `max_tokens` cap enforcement, and whitelisted custom-header
  passthrough. OpenAI-compatible and Anthropic Messages upstream adapters share
  a single request path. SSRF protection (URL validation, dial-time
  re-resolution, redirect validation) applies to every outbound request.
- **Anthropic ingress** — `POST /v1/messages` with `x-api-key` or Bearer
  authentication, native passthrough for Anthropic upstreams (`cache_control`
  preserved), and Anthropic → OpenAI request translation with response/SSE
  back-translation for OpenAI-compatible upstreams.
- **Quota engine** — rule-based token quotas over natural day/month/year and
  anchored custom windows with `429`/`Retry-After` rejection (configurable to
  `403`), including fail-closed handling of inactive windows and `limit=-1`.
  Checks run in four tiers — global → model daily → user → key — where the user
  tier resolves through the group policy → global default chain, the global tier
  supports group-level overrides (`groups.global_token_quota_rules`) with
  per-group accounting, and each key can carry its own `token_quota_rules`
  (unset or `[]` = no key-level limit).
- **Usage accounting and queries** — asynchronous per-request `llm_usage_logs`
  plus daily `daily_usage_summaries` (including cache read/write tokens),
  written through a bounded queue without blocking forwarding. Admin and
  user-facing query APIs (summary by date/model/key/user/group, paginated
  details), a streaming CSV/JSON export (`GET /admin/usage/export`), and a
  per-key daily trend endpoint (`GET /api/user/keys/{id}/usage`).
- **Key lifecycle** — optional per-key expiry (`expires_at`, RFC 3339; an
  explicit `null` clears it) with `expired_at` recording the first rejection:
  an expired key is rejected exactly like an invalid credential and emits
  `key.expired` once per validity window. Deleting a model promotes the affected
  keys' smallest-`sort_order` remaining binding to primary.
- **Bring your own key (BYOK)** — mark a model `user_key_required` and it stores
  no shared credential: each key binding carries its own upstream key (encrypted
  at rest, never echoed — only `has_key` is reported), resolved per request and
  isolated per binding; an unresolvable binding is rejected instead of silently
  falling back to the shared key. `/v1/models` skips bindings without a key.
- **Credential vault** — upstream credentials are managed separately from models
  and referenced by `credential_id`; secrets are masked on read and encrypted at
  rest with AES-256-GCM when a master key is configured (binding-level BYOK keys
  included); `-migrate-encrypt` re-seals existing plaintext rows.
- **Legacy import** — `POST /admin/import` ingests existing groups, users,
  models, and keys (with optional per-binding BYOK keys) in one idempotent,
  dry-run-capable call.
- **Connectivity testing** — `POST /admin/models/{id}/connectivity` probes an
  upstream with a minimal request and returns a structured error classification
  (BYOK models are reported as not probeable without a binding key).
- **Self-service keys** — users mint and rotate their own keys under
  `/api/user/keys`, bounded by a per-user limit and a model scope derived from
  their existing keys; per-key quotas are administrator-managed and read-only on
  the user plane.
- **Webhook event egress** — `/admin/webhooks` CRUD with write-only secrets
  (read-side masking), http/https URL validation, and `event_types` filtering.
  Asynchronous delivery with HMAC-SHA256 signatures (`X-Gateway-Signature`),
  10-second per-attempt timeout, up to 3 attempts with 1s/5s retry waits, and
  terminal `success`/`failed` status; delivery records are queryable via
  `GET /admin/webhooks/{id}/deliveries` and pruned after
  `-webhook-delivery-retention-days` (default 7, `0` = keep forever). Events:
  `request.completed`, `quota.exceeded` (`kind`: `global` / `model` / `user` /
  `key`), `key.disabled`, `key.expired`.
- **Admin and user planes** — Bearer-only authentication on `/admin/*` and
  `/api/user/*` (no frontend); users, groups, models, credentials, keys,
  settings, webhooks, import, and usage queries on the admin side; identity,
  quota view, usage queries, and self-service keys with row-level isolation on
  the user side.
- **Deployment** — single binary with SQLite for local evaluation and MySQL for
  production; explicit schema management (`sql/init.sql` as the single source of
  truth; in-place upgrades via `sql/YYYYMMDD-<slug>.sql`); multi-stage
  `Dockerfile`; graceful shutdown draining the usage and webhook queues;
  `GET /healthz`; `-version`.
