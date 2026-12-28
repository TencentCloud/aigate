# Deployment

[English](deploy.md) | [简体中文](deploy.zh-CN.md)

This document covers how to run Tencent Cloud AIGate, the full configuration
reference, secret encryption, the Docker image, the upstream SSRF policy, and
day-to-day operations. For a project overview see the [README](../README.md).

The gateway is a single binary with an embedded `/ui/` console. It needs a database
(SQLite for local use, MySQL for production) and network access to the upstream
model endpoints it forwards to (and, if webhooks are configured, to the
receivers it delivers to).

## Local: SQLite

SQLite is intended for local development and evaluation. It is single-writer
and cannot be deployed as multiple replicas.

```bash
make run
```

`make run` builds `bin/aigate` and starts it in development mode (`-dev`) with a
SQLite file:

```bash
bin/aigate -db-type sqlite -db-dsn aigate.db -init-admin-token dev-admin-token -dev
```

`-dev` is for local evaluation only: it relaxes exactly two defaults — a missing
master key is allowed (plaintext storage plus a startup warning) and
`-allow-private-upstreams` defaults to `true`. `dev-admin-token` is the local
development token passed by `make run`, not a production default; omit
`-init-admin-token` to have the gateway generate and print an admin token once.

On SQLite the gateway creates its tables automatically at startup, so there is
no schema step. `make build` produces the binary on its own, and `make test`
runs the unit tests. Run `bin/aigate -version` to print the version, commit, build
time and Go version, without touching the database.

## Production: MySQL

Use MySQL for anything beyond local evaluation. Schema management is explicit:
the gateway does **not** auto-migrate MySQL, so import `sql/init.sql` first.

```bash
# 1) Create the database.
mysql -h 127.0.0.1 -P 3306 -u root \
  -e "CREATE DATABASE aigate DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;"

# 2) Import the schema.
mysql -h 127.0.0.1 -P 3306 -u root aigate < sql/init.sql
```

`sql/init.sql` creates every table (49 tables: `users`, `user_sessions`, `ai_model`,
`api_keys`, `llm_usage_logs`, `quota_buckets`, `quota_reservations`,
`quota_reservation_items`, `usage_outbox`, `daily_usage_summaries`,
`daily_usage_models`, `daily_usage_keys`, `daily_usage_users`, `daily_usage_groups`,
`daily_usage_agents`, `daily_usage_errors`, `user_groups`, `user_group_admins`,
`user_project_admins`, `settings`, `credentials`, `webhooks`, `webhook_deliveries`,
`response_states`, `ai_model_prices`, `ai_model_price_rates`,
`ai_model_price_corrections`, `billing_calendar`, `currency_rates`, `ai_model_targets`,
`api_key_service_models`, `api_key_model_rate_limits`, `mcp_servers`,
`api_key_mcp_servers`, `mcp_tool_calls`, `agents`, `api_key_agents`, `agent_calls`,
`guardrails`, `guardrail_bindings`, `guardrail_runs`, `agent_context_policies`,
`admin_audit_logs`, `quota_soft_alerts`, `quota_requests`, `notifications`,
`agent_ua_samples`, `finops_alert_overrides`, `finops_alert_states`) and seeds the
singleton `settings` row used for global defaults.
`ai_model` holds both kinds of model row, distinguished by `model_type` (`up`
for upstream deployments, `down` for public downstream names); the protocol
column is `protocol_type` (a JSON string array on `up` rows, empty on `down`
rows). `ai_model_targets` holds the
routing edges (`router_id` = `down` row, `upstream_id` = `up` or `down` row) and
`api_key_service_models` key visibility (column `model_id`);
`api_key_model_rate_limits` holds the
per-key, per-downstream-model rate limits; `ai_model_price_rates` holds extension
rate rows and `ai_model_price_corrections` the price-correction audit. The three
`mcp_*` tables are the MCP gateway's server registry, per-key grants and tool-call
audit (see [docs/mcp.md](mcp.md)); the three Agent gateway tables (`agents`,
`api_key_agents`, `agent_calls`) are its registry, per-key grants and call audit; the
three `guardrail*` tables are the guardrail
engine's configuration, bindings and run audit (see [docs/guardrail.zh-CN.md](guardrail.zh-CN.md)).
`quota_buckets`, `quota_reservations`, `quota_reservation_items` and `usage_outbox`
are the durable quota reservation ledger and the usage projection outbox (see "Durable usage
accounting and quota reservation"); `llm_usage_logs.usage_id` is the accounting idempotency
key. `quota_requests` / `quota_soft_alerts` back quota-increase requests and soft-alert dedup,
`notifications` backs notifications/SMTP, `agent_ua_samples` observed User-Agent samples,
`user_sessions` WebUI login sessions, `user_project_admins` project admin RBAC, and
`finops_alert_overrides` / `finops_alert_states` FinOps alert overrides and dedup state.

Then start the gateway against the DSN. The DSN follows the
`go-sql-driver/mysql` format and must keep `parseTime=True`:

```bash
bin/aigate \
  -db-type mysql \
  -db-dsn 'user:password@tcp(127.0.0.1:3306)/aigate?charset=utf8mb4&parseTime=True&loc=Local' \
  -timezone Asia/Shanghai \
  -init-admin-token '<bootstrap-admin-token>' \
  -master-key '<64-hex-or-base64-key>'
```

The DSN is `user:password@tcp(host:port)/database?params`. Keep `parseTime=True`
so timestamp columns scan correctly, and set `charset=utf8mb4`.

Schema changes must be kept in sync between the GORM models and `sql/init.sql`
(the single source of truth for a fresh install): edit `sql/init.sql` directly.
**0.3.0 does not support in-place upgrades from 0.2.x**: back up any existing MySQL
instance (0.2.x or older), re-initialize it from the new `sql/init.sql`, and recreate the
application data (models, routing, keys, prices, etc.); the old schema cannot derive the
merged `ai_model` tables, soft-delete columns, rate-limit tables or nano pricing columns
in place. SQLite dev databases are rebuilt by AutoMigrate on startup (delete the old
file). 0.3.0 is fresh-install only from 0.2.x: the incremental scripts shipped before
0.3.0 (including `sql/20261216-rate-limit.sql`, which applies to pre-0.3.0 instances
only) must not be run against a 0.3.0 schema. The upgrade-only scripts for instances
whose schema predates these columns are documented in `CHANGELOG.md` (0.3.0 → Database
migration); fresh installs from the updated `sql/init.sql` already include all columns
and tables.
Incremental scripts for the 0.4.0 changes are documented in `CHANGELOG.md` (0.4.0 → Breaking and
0.4.0 → Database migration): for example `sql/20261226-quota-accounting.sql` adds
`llm_usage_logs.usage_id` and the four quota/outbox tables, and `sql/20261227-finops.sql` adds
the FinOps settings columns and tables. Fresh installs from `sql/init.sql` already include
them and must not run those scripts.

## Configuration reference

Every option is available as both a command-line flag and a `AIGATE_*`
environment variable. Precedence is: **flag > environment variable > default**.
Configuration is validated at startup; an invalid value (unknown `db-type`,
bad `timezone`, `usage-buffer < 1`, `webhook-buffer < 1`, a retention-days value
outside `0`..`36500` (`webhook-delivery-retention-days`, `response-retention-days`,
`mcp-call-retention-days`, `agent-call-retention-days`,
`guardrail-run-retention-days` or `notification-retention-days`),
`max-request-body-mb` outside `1`..`1024`, a non-positive
`response-background-timeout`, a `quota-exceeded-status` other than 429 or 403, a
non-boolean `quota-fail-open`, an invalid `redis-url`, empty `addr`/`db-dsn`, an
empty `request-log`/`callback` name or an invalid config object/path for either or
for `-alert-config`, a malformed master key, a missing master key when `-dev` is not
set, a `-previous-master-key` without `-master-key`, `-migrate-encrypt` without a
master key, or an invalid alert rule)
makes the process exit rather than fall back silently.

| Flag | Environment variable | Default | Validation / notes |
|------|----------------------|---------|--------------------|
| `-addr` | `AIGATE_ADDR` | `:8080` | Listen address. Must not be empty. |
| `-db-type` | `AIGATE_DB_TYPE` | `sqlite` | `sqlite` or `mysql`. |
| `-db-dsn` | `AIGATE_DB_DSN` | `aigate.db` | SQLite file path or MySQL DSN. Must not be empty. |
| `-dev` | `AIGATE_DEV` | `false` | Development mode. Relaxes exactly two defaults: a missing master key is allowed (plaintext storage plus a startup warning), and `-allow-private-upstreams` defaults to `true`. Everything else stays strict, and an explicit flag or env value still overrides. Do not use in production. |
| `-timezone` | `AIGATE_TIMEZONE` | `Asia/Shanghai` | IANA name; used for quota windows and daily aggregation labels. Must load. |
| `-usage-buffer` | `AIGATE_USAGE_BUFFER` | `256` | Deprecated no-op, retained for backward compatibility. The value is still parsed and must be >= 1; usage accounting is synchronous and no longer uses this queue. |
| `-webhook-buffer` | `AIGATE_WEBHOOK_BUFFER` | `256` | Capacity of the webhook event queue. Must be >= 1; an invalid value is rejected at startup rather than silently clamped. |
| `-webhook-delivery-retention-days` | `AIGATE_WEBHOOK_DELIVERY_RETENTION_DAYS` | `7` | Days to retain `webhook_deliveries` rows before they are pruned (`0` = keep forever). The dispatcher prunes at startup and then hourly; must be >= 0 and <= 36500. |
| `-allow-response-storage` | `AIGATE_ALLOW_RESPONSE_STORAGE` | `true` | Site-level Responses storage switch. When `false` every request is treated as `store:false`, and `store` / `previous_response_id` / `conversation` / `background` all return `400` (an explicit `store:true` is rejected rather than silently rewritten). |
| `-response-retention-days` | `AIGATE_RESPONSE_RETENTION_DAYS` | `7` | Days to retain `response_states` rows (`0` = keep forever). The gateway prunes at startup and then hourly; must be >= 0 and <= 36500. |
| `-response-background-timeout` | `AIGATE_RESPONSE_BACKGROUND_TIMEOUT` | `30m` | Maximum run time of a `background:true` Responses job; rows that time out or are left behind by a restart are marked `failed`. Must be positive. |
| `-max-request-body-mb` | `AIGATE_MAX_REQUEST_BODY_MB` | `200` | Data-plane (`/v1/*`) request body limit in MiB (1–1024). The 200 MiB default covers agent clients such as Codex, which resend the full history plus screenshots on every turn. Admin and user planes stay at 1 MiB. |
| `-quota-exceeded-status` | `AIGATE_QUOTA_EXCEEDED_STATUS` | `429` | `429` or `403` only. Status code used when a quota check rejects a request. |
| `-quota-fail-open` | `AIGATE_QUOTA_FAIL_OPEN` | `false` | When quota reservation infrastructure fails (e.g. a database error), fail closed with `503` by default; set `true` to warn and admit the request without a reservation. Quota-limit rejections stay enforced either way. Must be a boolean. |
| `-redis-url` | `AIGATE_REDIS_URL` | (empty) | Redis URL shared by rate limiting **and** routing runtime state (inflight, latency, health cooldown): `redis://` or `rediss://` (e.g. `redis://user:pass@host:6379/0`). Empty = in-process limiter and per-instance routing metrics, **per instance only** (correct for a single replica); a production multi-replica deployment **must** set Redis or each replica counts and routes on its own state. An invalid URL rejects startup (`invalid redis-url: ...`); a failed startup Ping only warns. See "Rate limiting" and "Routing runtime metrics". |
| `-init-admin-token` | `AIGATE_INIT_ADMIN_TOKEN` | (empty) | Bootstrap admin token. Empty means "generate and print once". |
| `-allow-private-upstreams` | `AIGATE_ALLOW_PRIVATE_UPSTREAMS` | `false` (`true` with `-dev`) | Allow private/loopback upstreams. Without `-dev` the default `false` denies them; opt in explicitly with `true` (or run with `-dev`). An explicit flag or env value always wins over the mode default. See "Upstream SSRF policy". |
| `-master-key` | `AIGATE_MASTER_KEY` | (empty) | AES-256-GCM master key: 64 hex characters or base64 decoding to 32 bytes. **Required unless `-dev` is set**: without either the process refuses to start. With `-dev`, empty disables encryption (plaintext storage plus a startup warning). See "Secret encryption". |
| `-previous-master-key` | `AIGATE_PREVIOUS_MASTER_KEY` | (empty) | Old master key for an online rotation window. Requires `-master-key` and must differ from it. When set, startup launches background rotation of the three secret columns to the current key. Remove it only after clearing old tokenvault entries. See "Secret encryption". |
| `-migrate-encrypt` | — | `false` | One-off start-up switch: encrypt existing plaintext secret rows and exit without serving. Requires `-master-key`. See "Secret encryption". |
| `-request-log` | `AIGATE_REQUEST_LOG` | `none` | Request-log implementation: `none` (default, off), `sqlite`, `es` or `cls`. An unknown name is rejected at startup. Enabling it registers `GET /admin/request-logs` and `GET /admin/request-logs/{id}`. |
| `-request-log-config` | `AIGATE_REQUEST_LOG_CONFIG` | (empty) | Inline JSON object handed verbatim to the request-log plugin; a non-empty value must be a valid JSON object. |
| `-request-log-config-file` | `AIGATE_REQUEST_LOG_CONFIG_FILE` | (empty) | Path to a JSON config file; takes precedence over `-request-log-config`. **Put backend credentials (ES or CLS) here**, not in the inline flag or argv. |
| `-callback` | `AIGATE_CALLBACK` | `none` | Log callback implementation: `none` (default, off), `langfuse` or `langfuse_otel`. An unknown name is rejected at startup. |
| `-callback-config` | `AIGATE_CALLBACK_CONFIG` | (empty) | Inline JSON object handed verbatim to the callback plugin; a non-empty value must be a valid JSON object. |
| `-callback-config-file` | `AIGATE_CALLBACK_CONFIG_FILE` | (empty) | Path to a JSON config file; takes precedence over `-callback-config`. **Put Langfuse credentials here**. |
| `-mcp-call-retention-days` | `AIGATE_MCP_CALL_RETENTION_DAYS` | `30` | Days to retain `mcp_tool_calls` audit rows (`0` = keep forever). Pruned at startup and then hourly; must be >= 0 and <= 36500. |
| `-agent-call-retention-days` | `AIGATE_AGENT_CALL_RETENTION_DAYS` | `30` | Days to retain `agent_calls` audit rows (`0` = keep forever). Pruned at startup and then hourly; must be >= 0 and <= 36500. |
| `-guardrail-run-retention-days` | `AIGATE_GUARDRAIL_RUN_RETENTION_DAYS` | `0` | Days to retain `guardrail_runs` rows (`0` = keep forever). Pruned at startup and then hourly; must be >= 0 and <= 36500. |
| `-notification-retention-days` | `AIGATE_NOTIFICATION_RETENTION_DAYS` | `90` | Days to retain `notifications` rows (`0` = keep forever). The notification service prunes at startup and then hourly; must be >= 0 and <= 36500. |
| `-metrics-public` | `AIGATE_METRICS_PUBLIC` | `false` | Allow unauthenticated access to `GET /metrics`. By default the endpoint requires an admin access token; enabling this must be paired with a private listener or ingress source restriction. See "Metrics and alerting". |
| `-alert-config` | `AIGATE_ALERT_CONFIG` | (empty) | Inline JSON object with built-in threshold rules; a non-empty value must be a valid JSON object. |
| `-alert-config-file` | `AIGATE_ALERT_CONFIG_FILE` | (empty) | Path to an alert-rules JSON file; takes precedence over `-alert-config`. Rule fields out of range reject startup. |

The request-log plugin is **off by default**; the core storage schema is unchanged, so
enabling it needs **no SQL migration**. Implementation-specific configuration (and ES
credentials) belongs in the JSON supplied via `-request-log-config-file`, which keeps
secrets out of the process command line — see [docs/request-log.md](request-log.md).

With `-request-log=es` (`timeout` default `5s`) or `-request-log=cls` (`timeout` default
`10s`), the backend must be reachable and its index usable or creatable **before the gateway
starts**: `Init` probes/creates the index at startup and a failure makes the gateway refuse
to start. Runtime outages, by contrast, only produce warnings and never block the data
plane.

Log callbacks are also **off by default** (`-callback=none`). With `-callback=langfuse` the
gateway asynchronously delivers a trace/generation to Langfuse per request; for the setup
(credentials file, coverage and limitations) see [docs/log-callback.md](log-callback.md).
For self-hosted Langfuse v4 `events_only` deployments (such as a docker-compose deployment) use
`-callback=langfuse_otel` (OTLP endpoint) instead: the legacy ingestion endpoint accepts only
scores there, returning 207 with a 400 for every event, so all trace/generation events are
rejected. Both implementations share the same config keys, so the same credentials file is
enough.

`-init-admin-token` is consulted only when no admin exists yet. If an admin is
already present the flag is ignored and a log line records that. The token is
stored as a hash; the plaintext is never persisted.

`-version` (or `--version`) prints the multi-line build info (`Tencent Cloud AIGate
<version>`, `commit`, `dirty`, `build time`, `go version`) and exits before any
configuration or database work; it takes no other flags. The same data is served
at runtime by `GET /version` (see `API.md`), where `started_at` is also included.
The response also carries `features` (for example `features.request_logs`) describing
which optional capabilities are enabled.

How the fields are filled:

- `version` is injected at build time. `make build` uses `git describe --tags
  --always --dirty`, so a local build may read `v0.1.0-59-g6d75021-dirty` rather
  than a bare `v0.1.0`. The Docker image takes `--build-arg VERSION=...` (CI passes
  the tag name). Neither form is strict SemVer — do not parse `version` as one;
  use the separate `dirty` field to detect an uncommitted tree.
- `commit` / `build_time` come from the Go toolchain's VCS stamp unless injected.
- `dirty` is only meaningful for builds made directly from a working tree. Docker
  and CI builds copy a clean tree, so it is always `false` there.

## Rate limiting

Rate limiting covers the three inference ingresses `POST /v1/chat/completions`,
`POST /v1/messages` and `POST /v1/responses` only. `/v1/decisions`, `/v1/systemone`,
internal routing decision calls, the MCP plane and `GET /v1/models` are **not** rate
limited.

**Window and buckets.** Every bucket is a fixed **60-second** window driven by its TTL;
with Redis, bucket keys are prefixed `aigate:rl:`. The window starts at the bucket's first
write: `PEXPIRE` sets the 60 s TTL on that first `INCRBY`, `PTTL` reports the remaining
window (used for `Retry-After`), and the key expiring starts the next window. The Lua script
deliberately does **not** call Redis `TIME`, so there is no replica clock drift and the
TTL-driven window can be advanced with miniredis `FastForward` in tests. A fixed window
permits a short burst across a window boundary (up to twice a limit in two adjacent
windows) — this is inherent to fixed windows and is expected. Three independent bucket
groups are checked with no mixing:

1. Key overall — `api_keys.rpm_limit` / `tpm_limit`.
2. Key × downstream service model — `api_key_model_rate_limits`, exposed on the admin
   key API as `model_rpm_limit` / `model_tpm_limit` maps keyed by the downstream
   `ai_model.name` (a `down` row).
3. Upstream provider model — `ai_model.rpm_limit` / `tpm_limit` on the selected `up` row,
   counted against the `provider_model_id` actually selected.

`0` means unlimited (the default for every field). RPM is counted once per request and
is never refunded; TPM reserves an input estimate plus an output reserve (default
`1024` tokens, capped by the smallest effective TPM limit) and is settled against real
usage when the request ends (multi-return / less-make-up). An early return after
reservation refunds the reserve in full. The upstream provider-model buckets are
incremented on every attempt even when their configured limit is `0` (`0` only disables
rejection, not counting), so `usage-based` and the strategy limit pre-filter can read
real usage.

**Redis and fail-open.** With `-redis-url` empty the gateway uses an in-process limiter
and logs `redis is not configured; rate limits are enforced per instance only`; a
multi-replica deployment must configure `redis://` / `rediss://` to share counters and routing
runtime state.
An invalid URL refuses to start (`invalid redis-url: ...`); a failed startup Ping only
produces a warning. Redis command errors during a request fail open: the gateway logs
`slog.Warn` and lets that request through, **without** falling back to in-process
counting (which would make multi-replica accounting drift). Buckets carry no
configuration, and limits are read from the database in real time, so changing a limit
takes effect immediately. Deleting or disabling a key or model needs no bucket
cleanup — the buckets expire naturally with the 60-second TTL.

**Rejections and routing.** Rate limiting is **always** `429` with `Retry-After` in
seconds (≥ 1), unrelated to `-quota-exceeded-status` (which only governs usage quotas).
Chat/Responses use the OpenAI-style error body, `/v1/messages` the Anthropic
`rate_limit_error` envelope; messages are `Key rate limit exceeded (rpm|tpm)`,
`Key model rate limit exceeded (rpm|tpm)` and `Upstream model rate limit exceeded`.
No `X-RateLimit-*` headers and no new webhook event types. An upstream whose bucket is
full is skipped for the next candidate in the chain; when all candidates are full and
no attempt was made the response is `429` (breaker-only skips keep `502`, and once an
attempt occurred the existing failure semantics remain). `background: true` Responses
reserves the primary upstream before creating the queued row (full → `429`, no row).

## Durable usage accounting and quota reservation

Usage accounting and hard budgets are synchronous and backed by the database ledger:

- **Success requires a booked ledger row first.** `llm_usage_logs` (with its pricing result)
  and the settlement of the request's quota reservation commit in one database transaction
  before a success terminal reaches the client. For streaming responses the last SSE event
  is held behind a tail gate until the accounting transaction succeeds; for non-streaming
  responses the success body is written after the commit; background Responses mark
  `completed` only after the commit. If accounting fails, non-streaming requests return `503`,
  streaming requests never emit a success terminal, and background jobs are marked failed.
  There is no local write-ahead fallback: while the database is unavailable, in-flight requests
  end with an error terminal and their reservations are reclaimed by lease expiry.
- **Hard budgets are reserved at admission.** Every hard rule (Org `global`, model daily,
  group ancestor chain, user/project, key; token and cost units) is checked as
  `booked + in-flight reservations + this request's estimate <= limit` inside a transaction
  that locks the relevant `quota_buckets` rows. Bucket rows hold no counters: booked usage is
  summed from `llm_usage_logs`, and in-flight reservations are the `active` reservations with
  `expires_at > now` (expired leases stop counting automatically). For conversation-type
  ingresses (`/v1/chat/completions`, `/v1/messages`, `/v1/responses`, `/v1/decisions`,
  `/v1/systemone`) the estimate is input estimate plus output reserve from the request's
  `max_tokens` (default `1024`); embeddings, images, and rerank reserve input only. The estimate
  is never capped by the limit. Actual usage above the estimate pushes the settled usage past
  the limit once: this is an estimation deviation, not a concurrent oversell. Cost rules
  estimate platform nanos from the local prices; any missing price/currency/rate fails closed.
- **Fail-closed by default.** Database failures while resolving quota rules or summing ledger
  usage, cost estimation without a usable platform amount (missing price, currency or rate),
  bucket transaction failures, exhausted deadlock retries, and reservation/settlement/accounting
  transaction failures reject the request (`503` for infrastructure failures; quota rejections
  keep `-quota-exceeded-status` and its messages/Retry-After). `-quota-fail-open` (default
  `false`) restores the legacy fail-open behavior for quota infrastructure failures: warn and
  admit without a reservation; when enabled, oversell is no longer guaranteed to be prevented.
  Soft-budget alerts and read/display APIs are unaffected. Malformed quota-rule JSON already
  stored in the database keeps its legacy semantics and is treated as unconfigured (skipped)
  rather than a fail-closed error; API writes validate rule JSON, so this applies only to
  legacy or externally edited data.
- **Derived projections are asynchronous.** The accounting transaction also inserts one
  `usage_outbox` row. A worker applies the derived projections (User-Agent sample, daily
  dimension tables, legacy daily summary) and marks the row `done` in the same transaction.
  Failures retry with exponential backoff; after the maximum attempts the row becomes `dead`
  with `last_error` and can be re-driven via `POST /admin/usage/outbox/retry`. Ledger rows are
  never rolled back by projection failures. `-usage-buffer` is a deprecated no-op: the flag is
  still parsed and must be `>= 1`, but usage no longer uses a queue. A price correction for a
  ledger row whose outbox row is still `pending` or `dead` rewrites the cost/period in that
  outbox payload and leaves the daily-summary and derived-row deltas to the outbox worker, so
  the corrected amount is projected once; rows whose outbox is `done` (or that have no outbox
  row) get the direct daily-summary and derived-row deltas instead.
- **Reconciliation.** `GET /admin/usage/reconciliation` reports ledger counts/totals, unpriced
  rows (`price_id = 0`), reservation status counts and consistency anomalies, in-flight amount
  and estimation overshoot, and outbox pending/dead counts with dead-letter samples (CLI:
  `aigatectl usage reconciliation` / `aigatectl usage outbox-retry`). Amounts that cannot be
  computed are still booked, never dropped: with no effective price or a pricing failure both
  amounts are zero and `price_id = 0` (the unpriced row count); when only the FX rate is missing,
  the model-currency amount is kept and the platform amount is zero (such rows may still keep a
  non-zero `price_id`). The gateway is still not the upstream bill's source of truth.
- **Admission-time timestamps.** `llm_usage_logs.created_at` is fixed at admission, not
  completion, so quota-window attribution, peak/off-peak pricing and daily grouping follow
  admission time; a request crossing midnight belongs to the admission day. Window keys are
  fixed at admission and stored on reservation items; settlement never recomputes them.

Defaults for the lease, retry and cleanup constants (code constants, not flags):

- reservation lease TTL `2m`, renewed by a heartbeat every TTL/3 (`~40s`) while a request is in
  flight; admission, release and settlement transactions retry transient deadlock/lock-wait
  conflicts up to `3` attempts in total, then fail closed;
- outbox worker: poll every `1s`, batch `50`, claim lease `1m`, retry base `5s`, exponential cap
  `5m` (`min(5s * 2^(attempts-1), 5m)`), max `10` attempts, maintenance every `1m`; `quota_buckets`,
  terminal reservations (`settled`/`released`/`expired`) and `done` outbox rows are retained
  `7d`; `dead` outbox rows are kept until re-driven.

Behavioral boundaries:

- Rules and limits are re-resolved on every admission from the ledger. Enabling a rule or
  lowering a limit immediately counts already-booked usage in the current window, and new
  admissions follow the new limit.
- **Rule changes do not apply retroactively to in-flight requests.** Requests already in
  flight when a rule is enabled or lowered and that had no reservation for that bucket still
  book their usage at settlement, so they can push the bucket over the limit once at the
  moment of change; admissions after that are rejected. The reconciliation report reflects
  this as booked usage exceeding the limit; to get zero deviation, change rules at a window
  boundary with no in-flight requests.
- Estimation deviations (actual usage above the estimate) likewise appear in the report
  (`overshoot_count` / `overshoot_total`) instead of a post-hoc rejection.
- Lease-expiry extreme case: if the database is unavailable long enough for an in-flight
  request's lease to expire and heartbeat renewal to fail while the request keeps running,
  its later settlement still books usage; concurrent admissions in the same window can
  temporarily oversell once. The report exposes overdue active leases (`active_overdue`) and
  background maintenance rewrites them to `expired`.
- **Multi-instance deployments must share MySQL and keep host clocks synchronized.**
  Correctness across replicas relies on MySQL row locks on `quota_buckets` and shared ledger
  tables; Redis does not participate in accounting or quota admission. Timestamps and window
  keys come from each instance's local clock, so unsynchronized clocks break cross-instance
  expectations. SQLite is single-instance only.

## Routing runtime metrics

Runtime-aware routing strategies read per-upstream routing state in addition to the rate-limit
buckets: inflight attempts, recent TTFT/total latency samples and health cooldown. Each upstream
attempt increments inflight while it is running (a 10-minute lease; the Redis key TTL is 20
minutes) and records at most the last 50 TTFT and total samples per model (sample keys are kept
for 1 hour and refreshed on each write); latency is recorded only for successful attempts.
Availability failures — connection/transport errors, retryable 5xx responses and a stream
interrupted after it started — count as failures; non-retryable 4xx, 429 and client cancellation
are neutral. Three failures within a 60-second window open a 30-second cooldown for that
upstream; a success clears the failure count and the cooldown. Before a strategy runs, all
cooled-down candidates are filtered out centrally; if every candidate is cooling down, all are
kept (fail-open). The strategy RPM/TPM pre-filter compares each candidate's current-window usage
plus the same TPM reservation used by enforcement (input estimate + output reserve, capped by the
smallest effective TPM limit) against its limit, so the pre-filter and the `429` path agree.

With `-redis-url` set, inflight, latency and health state is stored in Redis under the
`aigate:route:` key prefix and shared by all replicas, using the same client as rate limiting.
Metric reads and writes are bounded (200 ms snapshot, 500 ms finish); any Redis command error
fails open — metrics return empty/zero values and never fail a request — and triggers a
5-second command cooldown during which metric commands skip Redis (the error warning is
rate-limited to once per 10 seconds). With `-redis-url` empty, inflight, latency and health are
per-instance only, alongside the in-process rate limiter.

## Metrics and alerting

`GET /metrics` serves Prometheus text exposition with the nine `aigate_` metrics (requests,
duration, inflight, tokens, cost, upstream attempts/latency, alert state and trigger count),
plus the Go runtime and process collectors. See §8 of [API.md](API.md) for the metric and
label list and [prometheus-alert-rules.yaml](prometheus-alert-rules.yaml) for two cluster-level
rule examples.

**Scrape and access.** By default `GET /metrics` requires an admin access token
(`auth.RequireAdmin`); `aigatectl metrics` uses it and prints the body verbatim. Set
`-metrics-public=true` / `AIGATE_METRICS_PUBLIC=true` only when the scrape source is trusted:
bind the gateway to a private interface, or restrict `/metrics` by source at the ingress /
network policy. **Do not expose an unauthenticated `/metrics` to the public internet** —
model names and traffic patterns are observable there. The endpoint always reports **this
instance's** counters; cluster-level sums belong in Prometheus.

**Single instance (`-redis-url` empty).** The threshold evaluator uses only the in-memory
sliding window; no Redis commands are issued and startup logs the single-instance mode.
`error_rate`, `latency`, `slow_request` and `upstream_failure_rate` are evaluated locally,
with a cooldown state machine per rule. `/metrics` needs no extra configuration.

**Multiple pods (`-redis-url` set).** Data-plane observation stays in-memory (atomic
counters, no request-path I/O). On each evaluation tick every instance publishes its window
delta under the `aigate:alert:` key prefix with a short TTL, reads all instance deltas and
sums them into a **cluster-level window**, so a 5% error rate spread across pods still
triggers and a single-pod wobble is not reported as a site-wide failure. A rule-level
reentrant lock (Lua: `GET == instance` renews, otherwise `SET NX EX`; TTL = the rule's
`cooldown`) elects one instance to run the state machine, flip `aigate_alert_state`,
increment `aigate_alerts_triggered_total` and emit the alert event; the holder re-enters on
every evaluation and renews the TTL, so recovery and later incidents are not frozen for a
whole cooldown, while other instances stay excluded until the TTL lapses. The others only
log `slog.Debug`. Publish, Fleet or election failures fail open to local window evaluation
with `slog.Warn` (a failed publish skips the Fleet read entirely); the data plane never sees
Redis state. Use the same `redis://` / `rediss://` URL as rate limiting and routing runtime
state.

**Rules and events.** `-alert-config` takes an inline JSON object, `-alert-config-file` a
file path (the file wins, matching request-log config precedence); both empty means the
default rule set. Negative or zero thresholds, short/long or zero windows,
unknown `kind`, duplicate names and invalid durations reject startup. A trigger or
recovery emits `alert.triggered` / `alert.resolved` through the existing signed
webhook channel, with only structured `rule`, `kind`, `value`, `threshold`, `window`,
`model`, `instance`, `triggered_at` fields —
no credentials, request bodies or user identifiers. Subscribe with `/admin/webhooks`
`event_types` and inspect `/admin/webhooks/{id}/deliveries`.

A copyable file with all fields and the four default rules is
[alert-rules.example.json](alert-rules.example.json) (strict JSON, so the field explanations
live here rather than as comments in the file). The same content as an inline
`-alert-config` value:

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

| Field | Type | Meaning |
|-------|------|---------|
| `name` | string | Unique, non-empty rule name; also the `rule` label and event field. |
| `kind` | string | `error_rate`, `latency`, `upstream_failure_rate` or `slow_request`. |
| `threshold` | number | Required and positive. A **ratio** for `error_rate` / `upstream_failure_rate` (e.g. `0.05` = 5%); **seconds** for `latency` (P99) / `slow_request` (single request). |
| `window` | string | Fixed `5m` for window rules (a shorter or longer value is rejected at startup, not silently evaluated on 5m data); **not allowed** for `slow_request`. |
| `min_samples` | integer | Optional, `>= 0`; minimum sample count for a window rule; **not allowed** for `slow_request`. |
| `cooldown` | string | Required and positive duration (`time.ParseDuration`, e.g. `10m`); also the leader-lock TTL. |
| `model` / `provider_model` | string | Must stay empty: per-model filtering is not supported in this release, and a non-empty value rejects startup with `model filter is not supported`. |

The four default rules, used when both flags are empty: `error_rate` threshold `0.05`
(5%), `latency` threshold `10` (seconds, P99), `upstream_failure_rate` threshold `0.10`
(10%), all with `window: 5m`, `min_samples: 20`, `cooldown: 10m`; plus `slow_request`
threshold `30` (seconds) with `cooldown: 5m` and no `window` / `min_samples`.

To disable built-in alerting entirely, pass an explicit empty array (an empty `-alert-config`
string would fall back to the defaults):

```bash
aigate -alert-config '{"rules":[]}'
aigate -alert-config-file empty-rules.json   # {"rules":[]}
```

Alerts are evaluated against the site-wide 5m window only; per-model rule filters
(`model` / `provider_model`) are not supported and such a config is rejected at
startup with `model filter is not supported`. `slow_request` is detected on the
request path with an atomic flag, but its event is emitted by the 10s evaluation
tick (after the same leader election): in single-instance/normal cases delivery
lags by at most one tick; in cluster mode, if the rule's leader lock is still
held, the hit is kept locally and emitted on the first tick after the lock is
released — never lost, but the delay can be longer.

## Email notifications (SMTP)

Notifications (threshold-alert and FinOps cost-alert trigger/resolve events) are stored in the
`notifications` table, one row per recipient. When SMTP is configured, the same notification is
also mirrored to the recipient's account email; email delivery is asynchronous and retried, and a
failure never affects the in-site notification. With no SMTP configuration, in-site notifications
still work and no email is sent.

SMTP is configured in the admin console under **Settings → Email notifications** (or via
`PUT /admin/settings`; see `docs/API.md` §3.7). The configuration lives in the database settings
row, so changes apply to subsequent emails **without restarting** the gateway — each send reads
the latest settings. `POST /admin/settings/test-email` sends a test email immediately using the
saved configuration.

- Fields: `smtp_host`, `smtp_port`, `smtp_username`, `smtp_password` (write-only, encrypted at
  rest), `smtp_from`, `smtp_security` (`none` / `starttls` / `tls`; default `starttls`,
  certificates always verified), and `public_base_url` (prefix for absolute links in emails).
- Saving validates the merged effective configuration (current saved values + submitted fields);
  invalid values return `400` and nothing is stored. An empty `smtp_host` disables the email
  channel.
- **The SSRF policy applies to SMTP too.** SMTP connections are dialed through the same outbound
  SSRF protection as upstream requests. Private and loopback SMTP relays are denied by default;
  opt in with `-allow-private-upstreams=true` (or run with `-dev`, whose default for the switch is
  `true`). Without the opt-in, a private/loopback SMTP host is rejected at dial time: delivery is
  recorded as failed while in-site notifications are unaffected. Use a reachable public SMTP
  relay, or explicitly opt in for an internal relay.

## Secret encryption

Three columns hold secrets: `credentials.secrets_json` (the upstream credentials; every
upstream `ai_model` row references one by `credential_id`), `webhooks.secret`, and
`settings.smtp_password` (the SMTP password, write-only and never returned by the API).
Model rows carry no key of their own. The three columns are covered by the same policy.

| State | Behaviour |
|-------|-----------|
| No master key, `-dev` not set | The process refuses to start: `master key is required unless -dev is set: pass -master-key or AIGATE_MASTER_KEY, or use -dev`. |
| No master key with `-dev` | Values are stored as plaintext. The gateway logs a warning at startup: `AIGATE_MASTER_KEY is not configured: credential secrets and upstream api keys will be stored in plaintext...`. |
| Master key configured | New writes are encrypted with AES-256-GCM; the stored value is `enc:v2:<key-id>:<base64(nonce‖ciphertext)>`. Reads and forwards transparently decrypt to the plaintext for the upstream. |
| Malformed master key | The process refuses to start and reports why. |

**Ciphertext format.** `key-id` is the first 8 bytes of the SHA-256 of the raw 32-byte key,
written as 16 lowercase hex characters. A `v2` ciphertext is decrypted with the key whose
`key-id` matches — the current key, or the previous key during a rotation window. Legacy
`enc:v1:<base64(nonce‖ciphertext)>` ciphertexts stay readable: they carry no key id, so the
gateway tries the current key and then the previous key. A value with neither prefix is treated
as plaintext.

**Master key format.** It must decode to exactly 32 bytes, given as either 64
hex characters or a base64 value (standard or URL-safe, padded or unpadded).
Generate one, for example, with:

```bash
openssl rand -hex 32
```

**"Configured means new writes are encrypted."** Enabling `-master-key` changes
how *new and updated* values are written; it does **not** rewrite rows already
stored in plaintext. Forwarding keeps working during the transition because the
reader treats any value without the `enc:v1:`/`enc:v2:` prefix as plaintext (and
decrypts values that have one). To encrypt the existing rows in place, run the
one-off migration:

```bash
# Encrypt existing plaintext secret rows, then exit (no server is started).
bin/aigate -db-type mysql \
  -db-dsn '<DSN>' \
  -master-key '<key>' \
  -migrate-encrypt
```

The migration prints a single summary line:

```text
encryption migration finished: migrated=<n> skipped=<n> failed=<n>
```

- `migrated` — plaintext rows that were encrypted in this run.
- `skipped` — rows that were already ciphertext (`enc:v1:` or `enc:v2:`, under
  any key) or empty. The migration does not rotate keys; use the rotation
  procedure below for that.
- `failed` — rows that could not be encrypted; the run does not abort on the
  first failure, so review the log for these.

The migration is **idempotent**: re-running it skips already-encrypted rows and
does not double-encrypt. It requires a master key; run without one it exits with
`-migrate-encrypt requires a master key`.

**Online key rotation.** Set the new key as `-master-key` and the old key as
`-previous-master-key` (or `AIGATE_MASTER_KEY` / `AIGATE_PREVIOUS_MASTER_KEY`).
The previous key requires a current key and must differ from it (same format);
an invalid or identical pair refuses startup. When both are configured, startup
launches a background rotation over `credentials.secrets_json`, `webhooks.secret`
and `settings.smtp_password` on every replica. Rows are rewritten from `enc:v1:`
or old-key `enc:v2:` to a current-key `enc:v2:` with conditional updates, so
concurrent writes are never overwritten; every replica can run it safely.
The rotation result counts:

- `migrated` — rows rewritten to a current-key `enc:v2:`.
- `skipped` — rows already sealed with the current key, plaintext, or
  concurrently rewritten (the conditional update did not match). Empty rows are
  not scanned by the rotation.
- `unrecoverable` — rows that are sealed but cannot be decrypted with the
  current or previous key (unknown `key-id` or corrupt ciphertext). They are
  logged with the table and row ID (never the value) and skipped permanently;
  they are not retried. Fix by restoring the key that can decrypt those rows or
  by re-entering that credential, webhook secret or SMTP password. Resolve these
  rows before removing `-previous-master-key`.
- `failed` — rows whose update failed, and scan failures. These are retried every
  minute until they succeed or the process shuts down.

Completion is logged as
`master key rotation finished: remove -previous-master-key only after clearing old tokenvault entries (see docs/deploy)`
with `migrated`, `skipped` and `unrecoverable` counts; `unrecoverable > 0` adds a
`WARN` line. Without a previous key no background rotation runs (`enc:v1:` rows
stay readable).

**Clear tokenvault entries before removing the old key.** Guardrail `tokenize`
mappings are sealed with the master key and are **not** part of the DB rotation.
With Redis they live under the `aigate:pii:` key prefix; without Redis they are
in-process and cleared by a restart. During the current+previous window these
entries remain readable. Removing `-previous-master-key` while old entries still
exist makes them undecryptable: a scope's `Snapshot` fails if any entry in it
cannot be decrypted, so restoration degrades to masking for that entire scope
(including current-key tokens newly written in that scope) until the old entries
are cleaned up; new writes still succeed. Clear the `aigate:pii:*` keys in a
maintenance window (or confirm they have expired) before removing the previous
key.

> **Back up the master key and keep it safe.** There is no key-escrow or
> recovery path: if the master key is lost, every encrypted value becomes
> unreadable and upstream calls fail. Store it in your secret manager, not in
> the repository or the database. Rotation requires both keys to be configured
> as described above; see "Upgrading to 0.4.0 and rotating the master key".

## Docker

The repository ships a multi-stage `Dockerfile`: it builds a static binary
(CGO disabled; SQLite uses a pure-Go driver) and copies it into a minimal
`alpine` runtime that runs as a non-root user (UID/GID 65532).

```bash
docker build -t aigate .
```

Release images are tagged `0.4.0` (`ghcr.io/tencentcloud/aigate:0.4.0`).

Run it with SQLite (the default). The default DSN is `/data/aigate.db`, and the
image pre-creates `/data` as a writable volume for the non-root user, so mount a
host directory there to persist data:

```bash
docker run -d --name aigate \
  -p 8080:8080 \
  -v "$PWD/gateway-data:/data" \
  -e AIGATE_MASTER_KEY='<64-hex-or-base64-key>' \
  aigate
```

`AIGATE_MASTER_KEY` is required: without it the container exits at startup with
`master key is required unless -dev is set...` (do not add `-dev` to a production
container). On the first start with no admin, the gateway generates an admin token
and prints it **once** to stdout — read it with `docker logs aigate`; set
`AIGATE_INIT_ADMIN_TOKEN` to choose your own token instead.

Notes:

- **Port** — the image exposes `8080`; publish it as needed (`-p 8080:8080`).
- **Data directory** — SQLite defaults to the container working directory path
  `/data/aigate.db`. Mount a volume at `/data` to keep the database across
  restarts; without a mount, a container restart loses all data.
- **Master key** — `-e AIGATE_MASTER_KEY=…` is required; see "Secret encryption".
- **Admin token** — `AIGATE_INIT_ADMIN_TOKEN` is optional. When empty, the first
  start generates a token and prints it once (see above); only its hash is stored.
- **Health check** — the image declares a `HEALTHCHECK` that calls
  `GET /healthz` (via `wget`) every 30s, with a 3s timeout and a 5s start
  period. `docker ps` shows `healthy`/`unhealthy`; a healthy response is
  `{"status":"ok"}`.
- **MySQL** — override the command to point at an external database:
  `docker run ... aigate -db-type mysql -db-dsn '<DSN>' -master-key '<key>'`.

**Docker Compose.** The repository's `docker-compose.yml` runs
`ghcr.io/tencentcloud/aigate:0.4.0` and reads `AIGATE_MASTER_KEY` from the
environment; `docker compose up` fails with an error when it is unset. It does
not pass `-dev`, and `AIGATE_INIT_ADMIN_TOKEN` has no default: when empty, the
first start generates an admin token and prints it once to the container logs
(`docker compose logs aigate`).

## Upstream SSRF policy

Outbound requests to upstream model endpoints and to webhook receivers
pass through SSRF protection on three points: URL validation before the request,
address validation at dial time (re-resolving DNS), and validation of every
redirect target.

The Langfuse log-callback egress is outside this policy: its target is set by the
operator-configured `host`, it uses the standard-library HTTP client instead of the
SSRF dialer, and `-allow-private-upstreams` does not apply to it.

Two tiers of addresses are denied:

1. **Permanently denied** — rejected regardless of configuration, because
   allowing them has no legitimate use. This covers cloud metadata endpoints
   (`169.254.169.254`, `100.100.100.200`, `fd00:ec2::254`), link-local
   (`169.254.0.0/16`, `fe80::/10`), unspecified (`0.0.0.0`, `::`),
   multicast/broadcast, `0.0.0.0/8`, `192.0.0.0/24`, `240.0.0.0/4`, and the
   TEST-NET ranges (`192.0.2.0/24`, `198.51.100.0/24`, `203.0.113.0/24`).
2. **Private/loopback tier** — denied by default. Allowed only when
   `-allow-private-upstreams=true` (or `AIGATE_ALLOW_PRIVATE_UPSTREAMS=true`) is
   set explicitly, or when the process runs with `-dev`, which supplies `true` as
   the default for this switch. This covers loopback (`127.0.0.0/8`, `::1`),
   RFC1918 (`10/8`, `172.16/12`, `192.168/16`), CGNAT
   (`100.64.0.0/10`), `198.18.0.0/15`, ULA (`fc00::/7`), and `2001:db8::/32`.

In production (no `-dev`) private and loopback upstreams are blocked unless you
opt in explicitly. The startup security self-check reports the effective value and
whether it came from the flag, the environment variable, or the mode default. To
allow a local Ollama/vLLM instance, a self-hosted model service on a private
network, or a local API proxy:

```bash
bin/aigate ... -allow-private-upstreams=true
# or
AIGATE_ALLOW_PRIVATE_UPSTREAMS=true bin/aigate ...
```

For local development you can relax both this default and the master-key
requirement at once with `-dev`. Without the opt-in, an upstream that resolves to
a private or loopback address is rejected with a `target address not allowed`
error. The switch only controls this tier; the permanently denied set (including
cloud metadata addresses) stays blocked in every configuration. The same policy
applies to webhook delivery (and SMTP), so a webhook receiver on a private network
is governed by the same switch.

Environment proxies (`HTTP_PROXY` / `HTTPS_PROXY`) are **not** honored for
upstream requests: with a proxy, the dial-time check would validate the proxy
address instead of the real target, which conflicts with the always-on SSRF
chain. Terminate egress through a transparent proxy or a dedicated NAT instead.

## Operations

### Start-up and graceful shutdown

On `SIGINT`/`SIGTERM` the gateway stops accepting new requests, waits up to
10 seconds for in-flight requests to finish, then drains in this order:
`srv.Shutdown` → MCP gateway → Agent audit writer → request-log writer → callback Dispatcher
→ alert and FinOps evaluators → notification service → guardrail → usage outbox worker →
webhook event queue. All stages share the same 10-second budget, so undrained events are
lost when it runs out. The `stopped` log line reports four counters: `webhook_dropped`,
`request_log_dropped`, `callback_dropped` and `mcp_dropped` (the callback counter covers
`Submit`-side drops only). There is no usage counter: usage accounting is synchronous and
either commits before a success terminal or fails the request (see "Durable usage accounting
and quota reservation"). Derived daily aggregates are projected asynchronously through the
outbox, and webhook delivery is best-effort with retries.

### Startup security self-check

After the bootstrap admin is ready and before the HTTP listener starts, the
gateway logs a structured startup self-check report. It never blocks startup and
never prints key material or tokens. Each finding is one structured slog line
`security self-check` with `check`, `warn` and the fields below; a final
`security self-check complete` line reports the `warnings` count.

| `check` | Fields | Warns when |
|---------|--------|------------|
| `mode` | `dev` | — (reports whether `-dev` is active) |
| `encryption` | `enabled`, `key_id`, `previous_key_id` (plus `rotation`: `on-startup` while a previous key is configured) | encryption is disabled (`key_id` / `previous_key_id` are empty when not configured) |
| `ssrf` | `allow_private_upstreams`, `source` (`flag` / `env` / `default`) | private/loopback upstreams are allowed |
| `admin_bootstrap` | `outcome` (`existing` / `configured` / `generated`; plus `token`: `printed once` when `generated`) | — (`generated` means the token was printed once at startup) |
| `secret_rows` | `table`, `column`, `plaintext`, `current_key`, `legacy_v1`, `unknown_key` (one line per column; plus `action`: `run -migrate-encrypt` when plaintext rows exist) | any plaintext, legacy `enc:v1:`, or `unknown_key` row (any `enc:v2:` row not sealed by the current key, including old-key rows during a rotation window); or ciphertext rows while encryption is disabled; a failed scan is one line with `error` |
| `risky_flags` | `metrics_public` | `-metrics-public=true` |

The three scanned columns are `credentials.secrets_json`, `webhooks.secret` and
`settings.smtp_password`. Plaintext rows in production are only warned about and
do not block startup: run `-migrate-encrypt` or re-save the configuration to
encrypt them. `legacy_v1` rows remain readable while the key that sealed them is
configured (current or previous); the dual-key rotation rewrites them to
current-key `enc:v2:`. `unknown_key` counts every `enc:v2:` row not sealed by the
current key: old-key `enc:v2:` rows in a rotation window are included and will be
rewritten by the background rotation. Only a truly unknown key-id or corrupt
ciphertext cannot be decrypted and needs the sealing key restored or that
configuration re-entered. The self-check runs before the background rotation
starts, so those rows warn on that startup. A failed scan is reported as one
warning and does not block startup.

### Logging

Logs are structured and go to stderr via `log/slog`. Startup logs the listen
address, DB type, timezone, and the startup security self-check report (which
includes the SSRF setting and an encryption-disabled warning); the `stopped` line
logs all four dropped counters. Request-path failures (model resolution, upstream
errors, accounting write failures) and webhook delivery failures are logged with the
relevant identifiers.

### First-boot admin token

When no admin exists and `-init-admin-token` is empty, the gateway generates a
token and prints it to stdout **once**, prefixed with
`initial admin token (shown once):`. Only the hash is stored, so a lost token
cannot be recovered — issue a new one from the admin API instead. Restarting
the gateway does not recreate or reprint the admin.

### Request limits

Admin and user-plane request bodies are limited to 1 MiB; data-plane `/v1/*`
requests default to 200 MiB (`-max-request-body-mb`, 1–1024). The HTTP server uses
a 10-second header read timeout; upstream calls use a 5-minute timeout;
decision-model calls use 2 minutes, and streaming `/v1/messages` and `/v1/responses`
requests (and Gemini streaming) may run up to 30 minutes.

### Health check

`GET /healthz` returns `{"status":"ok"}` and requires no authentication; use it
for liveness probes. The Docker image uses it as its `HEALTHCHECK`.

### Webhook delivery

Webhook subscriptions live under `/admin/webhooks`; each delivery is attempted
at most **3 times** (waiting 1s and 5s between attempts) with a 10-second
timeout per attempt, and the outcome is recorded as `success` or `failed`. See
the API reference's "Webhook event delivery" appendix for the envelope, headers,
and signature.

To debug deliveries, use the queryable delivery records:

```bash
# Inspect recent deliveries for a subscription (paginated, newest first).
curl -sS "http://127.0.0.1:8080/admin/webhooks/1/deliveries?page=1&page_size=50" \
  -H "Authorization: Bearer <ADMIN_TOKEN>"
```

Each record carries `status`, `attempts`, `last_status`, and `last_error`; an
unreachable receiver has `last_status` 0 and the transport error in `last_error`,
while a receiver returning an error reports `last_status` 5xx. Because delivery is
asynchronous, a receiver that is slow or unavailable cannot affect the data
plane: when the event queue (`-webhook-buffer`) is full, events are dropped and
counted rather than blocking.

> **Delivery-record retention.** `webhook_deliveries` rows are pruned by
> `-webhook-delivery-retention-days` (default `7`; `0` keeps them forever): the
> dispatcher prunes expired rows at startup and then hourly. Set it to `0` to keep
> the history indefinitely and archive or delete old rows yourself.

## Building and testing

```bash
make build      # build bin/aigate
make test       # unit tests
make vet        # go vet
make test-e2e       # end-to-end smoke test on SQLite (no external service needed)
make test-e2e-mysql # the same suite on MySQL (starts a mysql:8.0 container; requires Docker)
```

Building from source requires **Go 1.27+** (`go.mod` declares `go 1.27.0`). `make build`
also builds the embedded WebUI first, so it additionally requires Node.js and pnpm (the
Dockerfile uses `node:22-alpine` and pins `pnpm@10.4.1`).

`make test-e2e` builds both binaries and drives them with a mock upstream against a
throwaway SQLite database (created by the gateway via `AutoMigrate`, deleted after the run).
`make test-e2e-mysql` starts a disposable `mysql:8.0` container (Docker required; the host
`mysql` client is optional because the script falls back to `docker exec`), resets the
dedicated `aigate_e2e` database, imports `sql/init.sql`, and runs the same suite; set
`AIGATE_E2E_MYSQL_USE_EXISTING=1` to reuse an already running MySQL service instead. See
`test/e2e/README.md` for prerequisites and environment overrides.

## Upgrading to 0.4.0 and rotating the master key

This section covers only the 0.4.0 defaults, ciphertext format and master-key
switching. It does not replace the schema work: 0.4.0 MySQL schema migrations still
follow the 0.4.0 Breaking section of `CHANGELOG.md` and the MySQL sections below
(including the `protocol_type` JSON-array change, which has no compatibility with
legacy bare-string rows — rebuild from the updated `sql/init.sql` when upgrading).
SQLite picks up schema changes through AutoMigrate at startup.

**0.3.0 and 0.4.0 replicas must not run at the same time**: 0.3.0
only recognises `enc:v1:` and treats an `enc:v2:` value as plaintext, so it would
forward the ciphertext itself as a credential. Replace every replica in one step.

Existing deployments upgrading to 0.4.0 must either:

- configure a master key (`-master-key` or `AIGATE_MASTER_KEY`; reuse the key the
  0.3.0 deployment used if it had one, otherwise set one now), or
- pass `-dev` (development only; never for a production deployment).

A deployment that relies on private/loopback upstreams must also set
`-allow-private-upstreams=true` (or `AIGATE_ALLOW_PRIVATE_UPSTREAMS=true`), because
the production default is now `false`.

### Upgrade from 0.3.0 to 0.4.0 (keeping the master key)

1. Stop all 0.3.0 replicas.
2. On MySQL, run the schema migrations required by 0.4.0 — in particular
   `sql/20261223-remove-routing-scope.sql`, `sql/20261225-user-access-token.sql`,
   `sql/20261225-quota-unit.sql`, `sql/20261226-quota-accounting.sql` and
   `sql/20261227-finops.sql`, plus any other script required by the `CHANGELOG.md`
   0.4.0 notes and the MySQL sections below — and rebuild from the updated
   `sql/init.sql` for the `protocol_type` JSON-array change. SQLite uses
   AutoMigrate at startup.
3. Start 0.4.0 on all replicas with the same master key the 0.3.0 deployment used,
   or set a master key now if it had none (no previous key is needed in this step).
4. Confirm the startup self-check reports encryption enabled with the expected
   `key_id`, and that its warnings match your intent; then verify requests work.

Existing `enc:v1:` rows stay readable (any row that is updated is re-encrypted as
`enc:v2:`, and the dual-key rotation rewrites the rest). Plaintext rows are only
warned about; encrypt them with `-migrate-encrypt`.

### Rotate the master key (online)

Every replica must run 0.4.0, and the key ring must switch on all replicas together.

1. On every replica, set the new key as `-master-key` and the old key as
   `-previous-master-key` (or `AIGATE_MASTER_KEY` / `AIGATE_PREVIOUS_MASTER_KEY`),
   then restart all replicas together. **The key ring must switch on all replicas
   together**: a replica still on the old ring alone (`current=A`, no previous
   key) cannot decrypt rows already re-sealed under the new key B. Take all
   old-ring replicas out of service before any new-ring replica starts serving
   requests; never roll the key-ring change replica by replica. Do not configure
   the previous key on only some replicas.
2. The gateway starts background rotation of `credentials.secrets_json`,
   `webhooks.secret` and `settings.smtp_password`; concurrent replicas are safe
   because updates are conditional. On every replica wait for
   `master key rotation finished: remove -previous-master-key only after clearing old tokenvault entries (see docs/deploy)`.
   `migrated` and `skipped` are normal. If `unrecoverable > 0`, those rows are
   logged and skipped permanently: restore the key that can decrypt them or
   re-enter that credential, webhook secret or SMTP password, then restart the
   replica so rotation runs again (it is idempotent). `failed` rows and scan
   errors retry every minute automatically.
3. Clear tokenvault entries sealed with the old key (Redis keys under the
   `aigate:pii:` prefix) in a maintenance window, or confirm they have expired.
   In-process (no Redis) entries are cleared by restarting the gateway.
4. Only after that, remove `-previous-master-key` from every replica and restart.

Removing the previous key while old tokenvault entries still exist makes those
entries undecryptable: a scope's `Snapshot` fails if any entry in it cannot be
decrypted, so restoration degrades to masking for that entire scope — including
current-key tokens newly written in that scope — until the old entries are
cleaned up. New writes still succeed. `-previous-master-key` requires `-master-key`,
uses the same format, and must differ from it; an invalid or identical key refuses
startup. Rotating again uses the same procedure.

## Historical: upgrading from 0.1.0 to 0.2.0 (0.2.x only; 0.3.0 is fresh-install only)

MySQL deployments do **not** auto-migrate; SQLite deployments pick everything up from
AutoMigrate at startup. On MySQL, run the scripts below **in this order** before
starting the new binary. A fresh install only needs `sql/init.sql`. The first four
are not idempotent — a second run fails with `Duplicate column name`, which is
deliberate. **The last two are exceptions**: `sql/20261214-guardrails.sql` and
`sql/20261214-mcp-gateway.sql` contain only `CREATE TABLE IF NOT EXISTS` and can be
re-run.

```bash
mysql -u... -p dbname < sql/20261123-cost-billing.sql         # billing_mode + prices/rates
mysql -u... -p dbname < sql/20261124-auto-routing.sql         # model routers + auto routing
mysql -u... -p dbname < sql/20261124-model-capabilities.sql   # context_window, max_output_tokens, supports_image, effort_levels
mysql -u... -p dbname < sql/20261130-model-compat-options.sql # compat_options (backfilled to '{}')
mysql -u... -p dbname < sql/20261214-guardrails.sql          # guardrail tables: guardrails / guardrail_bindings / guardrail_runs
mysql -u... -p dbname < sql/20261214-mcp-gateway.sql         # MCP tables: mcp_servers / api_key_mcp_servers / mcp_tool_calls
```

All six only add columns/tables and backfill newly added columns (plus migrate an enabled
legacy auto-router config into one `model_routers` row when present); they delete no existing
data and can run online, though the column additions may lock tables briefly. Existing models
keep their previous behaviour until someone sets the new fields. The `response_states` table
for stateful Responses calls is created by
AutoMigrate on SQLite and is part of `sql/init.sql` for MySQL — run that script first if
the instance predates it. MCP routes are always registered with no separate switch; with no
upstream servers registered the list is simply empty.

**Run the `sql/20261214-mcp-gateway.sql` script on every upgrade.** Existing key-management
endpoints read `api_key_mcp_servers` on this version: `BuildKeyResponse` / `ListKeyResponses`
call `ListMCPServers` and credential deletion calls `CountMCPCredentialRefs`. On a MySQL
instance where `sql/20261214-mcp-gateway.sql` has not been applied, those pre-existing key
CRUD/list and credential-delete requests fail with 500. The upgrade must apply all six
scripts before starting the new binary.

The data-plane body limit is a flag rather than a schema change: `-max-request-body-mb`
defaults to 200 and applies to `/v1/*` only.

### Rate-limiting schema upgrade (pre-0.3.0 only)

`api_key_model_rate_limits` and the rate-limit columns ship in **0.3.0** (`sql/init.sql`
creates 26 tables including them). `sql/20261216-rate-limit.sql`
applies only to MySQL instances created before 0.3.0 (pre-0.3.0 / 20261216); do not run it
on a 0.3.0 schema. **0.3.0 is fresh-install only** from 0.2.x — import `sql/init.sql`.

> Historical note: at the time of this script the model schema was `provider_models` /
> `service_models`. On the current (merged `ai_model`) release the only supported install
> path is a fresh `sql/init.sql` (0.3.0 fresh-install policy); the script below is kept for
> its historical upgrade window only.

```bash
mysql -u... -p dbname < sql/20261216-rate-limit.sql     # (historical, pre-0.3.0) api_keys / provider_models rpm_limit + tpm_limit, api_key_model_rate_limits
```

It is an **upgrade-only, non-idempotent** script (`ALTER TABLE ... ADD COLUMN` plus
`CREATE TABLE`); a second run fails with `Duplicate column name`, which is deliberate.
SQLite picks up the columns and the new table from AutoMigrate. The script only adds
columns/tables and rewrites no existing rows, so with no limits configured (all `0` =
unlimited) data-plane behaviour is unchanged.

### Auto service model schema upgrade (MySQL only; pre-0.3.0 model schema)

> Historical note: this script targets the pre-0.3.0 model schema, whose model tables were
> `provider_models` and `service_models` / `service_model_targets`. The 0.3.0 release
> merges them into `ai_model` + `ai_model_targets`; import the current `sql/init.sql` on a
> fresh database instead of running these incremental scripts.

The auto-created service model feature adds `service_models.auto_key` (`CHAR(64) NULL` with
unique key `uk_service_models_auto_key`), `service_model_targets.auto_created` (`TINYINT(1)
NOT NULL DEFAULT 0`), and `settings.auto_service_model_backfill_v1` (`TINYINT(1) NOT NULL
DEFAULT 0`). On MySQL, apply the new incremental script once before starting the new binary:

```bash
mysql -u... -p dbname < sql/20261216-auto-service-model.sql # auto_key + uk_service_models_auto_key, target auto_created, backfill marker
```

This is the upgrade script for a MySQL instance created from a pre-0.3.0 `sql/init.sql`
**before** these columns existed. Fresh installs from the updated `sql/init.sql` already
contain all three columns and must not run it. It is upgrade-only and non-idempotent
(`ALTER TABLE ... ADD COLUMN` and a new unique index); a second run fails with
`Duplicate column name`, deliberately. SQLite picks the columns up from AutoMigrate at
startup. The script only adds columns/indexes and rewrites no existing rows, so existing
routing behaviour is unchanged until the new binary backfills: on first start, the
one-time backfill (`settings.auto_service_model_backfill_v1`) creates one service model per
existing `(provider, model_id)` group, attaches `auto_created=true` edges, skips name clashes
with a warning, and marks the backfill done.

### Usage dashboard and agent schema upgrade (MySQL only)

The usage dashboard feature adds `llm_usage_logs.endpoint` and five daily aggregate tables
(`daily_usage_models`, `daily_usage_keys`, `daily_usage_users`, `daily_usage_groups`,
`daily_usage_errors`) with their indexes. **On MySQL, run `sql/20261222-usage-dashboard.sql`
before upgrading the binary**:

```bash
mysql -u... -p dbname < sql/20261222-usage-dashboard.sql # endpoint column + five daily aggregate tables
```

The usage agent dimension adds `llm_usage_logs.agent` and the `daily_usage_agents` daily
aggregate table. **On MySQL, run `sql/20261222-usage-agent.sql` after the dashboard script
and before upgrading the binary** (it places `agent` after `endpoint`):

```bash
mysql -u... -p dbname < sql/20261222-usage-agent.sql # agent column + daily_usage_agents table
```

The `ALTER TABLE` parts of both scripts are upgrade-only and non-idempotent (a second run
fails with `Duplicate column name`, deliberately); the `CREATE TABLE IF NOT EXISTS` parts
are safe to re-run. SQLite picks up the new columns and tables from AutoMigrate at
startup. The old binary tolerates the added columns (they have defaults). Existing
historical usage is not backfilled into the new tables; queries spanning the upgrade date
use `coverage_start` to indicate partial coverage.

### Admin audit log schema upgrade (MySQL only)

The admin operation audit log feature adds the `admin_audit_logs` table (append-only rows
for `/admin/*` write requests). **On MySQL, run `sql/20261222-admin-audit-log.sql` before
upgrading the binary**:

```bash
mysql -u... -p dbname < sql/20261222-admin-audit-log.sql # admin_audit_logs table
```

The script contains only `CREATE TABLE IF NOT EXISTS` and is safe to re-run; no existing
rows are rewritten. SQLite picks the table up from AutoMigrate at startup.

### Agent gateway schema upgrade (MySQL only)

The A2A Agent gateway adds the `agents`, `api_key_agents` and `agent_calls` tables.
**On MySQL, run `sql/20261223-agent-gateway.sql` before upgrading the binary**:

```bash
mysql -u... -p dbname < sql/20261223-agent-gateway.sql # agents, api_key_agents, agent_calls tables
```

The script contains only `CREATE TABLE IF NOT EXISTS` and is safe to re-run; no existing
rows are rewritten. SQLite picks the tables up from AutoMigrate at startup, and the old
binary ignores them.

### Group hierarchy schema upgrade (MySQL only)

Group hierarchy adds `user_groups.parent_group_id` (`0` = root group) and the ordinary index
`idx_user_groups_parent_group_id` on that column. **On MySQL, run
`sql/20261224-group-hierarchy.sql` before upgrading the binary**:

```bash
mysql -u... -p dbname < sql/20261224-group-hierarchy.sql # parent_group_id column + idx_user_groups_parent_group_id index
```

The script contains only `ALTER TABLE ... ADD COLUMN` / `ADD KEY` and is not safe to re-run
(a second run fails with `Duplicate column name` / `Duplicate key name`, deliberately).
SQLite picks up the column and index from AutoMigrate at startup, and the old binary ignores
them.

### Active service-model name uniqueness schema upgrade (MySQL only)

Active downstream service models (`model_type='down'` and not soft-deleted) gain a
database-level unique constraint on `name_key`: `ai_model` adds a generated column
`active_name_key` (equal to `name_key` for active `down` rows, `NULL` for `up` and
soft-deleted rows) plus unique index `uk_ai_model_active_name_key`. **On MySQL, run
`sql/20261224-service-model-name-key.sql` before upgrading the binary**:

```bash
mysql -u... -p dbname < sql/20261224-service-model-name-key.sql # active_name_key generated column + unique index
```

Before running it, execute the preflight query in the script header to confirm there are no
active duplicate `down` rows with the same `name_key`. If any exist, keep one, rename or
soft-delete the rest, and migrate their target edges, key bindings, per-key rate limits and
`scope=model` guardrail bindings first. A duplicate makes the single `ALTER TABLE` fail and
roll back as a whole, leaving no half-migrated schema. The script is not safe to re-run (a
second run fails with `Duplicate column name` / `Duplicate key name`, deliberately). SQLite
picks up the generated column and index from AutoMigrate at startup.

### Routing scope, service-model alias, and tiered routing schema upgrades (MySQL only)

This release removes `ai_model_targets.scope` / `scope_id` (and narrows the unique key to
`router_id, upstream_id, deleted_at`), adds `ai_model.aliases` for global downstream-model
aliases, and adds `ai_model_targets.tier` for tiered `decision` routing. **On MySQL, stop the
old binary and run these three scripts in order before starting the new binary**:

```bash
mysql -u... -p dbname < sql/20261223-remove-routing-scope.sql # dedupe edges, drop scope columns, rebuild unique key
mysql -u... -p dbname < sql/20261223-service-model-alias.sql  # ai_model.aliases
mysql -u... -p dbname < sql/20261223-tiered-auto-routing.sql  # ai_model_targets.tier
```

`20261223-remove-routing-scope.sql` first keeps one row per `(router_id, upstream_id, deleted_at)`
group (lowest `priority`, then lowest `id`) and renumbers active `priority` values per router, so
existing duplicate scoped edges do not fail unique-key creation. The data cleanup commits in a
transaction; the schema change is a single atomic `ALTER TABLE`, so a failed rerun cannot leave a
half-migrated schema. None of the three scripts is safe to re-run (a second run fails on
already-missing or already-existing columns/indexes, deliberately).

### Agent context prompt policies schema upgrade (MySQL only)

The agent context prompt policy feature adds the `agent_context_policies` table (one row per
normalized agent name, `''` = global default). **On MySQL, run
`sql/20261224-agent-context-prompts.sql` before upgrading the binary**:

```bash
mysql -u... -p dbname < sql/20261224-agent-context-prompts.sql # agent_context_policies table
```

The script contains only `CREATE TABLE IF NOT EXISTS` and is safe to re-run; no existing
rows are rewritten. SQLite picks the table up from AutoMigrate at startup, and the old binary
ignores it.

### Group admin RBAC schema upgrade (MySQL only)

Department admin RBAC adds the `user_group_admins` table and new columns on `users`
(`allowed_model_ids`) and `user_groups` (`allowed_model_ids`, `allowed_model_ids_cap`,
`member_token_quota_cap`, `shared_token_quota_cap`, `rpm_limit_cap`, `tpm_limit_cap`,
`max_parallel_requests_cap`). **On MySQL, run `sql/20261224-group-admin-rbac.sql` before
upgrading the binary**:

```bash
mysql -u... -p dbname < sql/20261224-group-admin-rbac.sql # user_group_admins + allow-list and cap columns
```

The `ALTER TABLE` parts are upgrade-only and not safe to re-run (a second run fails with
`Duplicate column name`, deliberately); the `CREATE TABLE IF NOT EXISTS` part is safe to
re-run. Existing rows receive implicit type defaults (empty strings for text columns, `0`
for the integer cap columns). SQLite picks up the columns and table from AutoMigrate at
startup, and the old binary ignores them.

### Project admin RBAC schema upgrade (MySQL only)

Project admin RBAC adds the `user_project_admins` table (one row per project-admin binding).
**On MySQL, run `sql/20261225-project-admin-rbac.sql` before upgrading the binary**:

```bash
mysql -u... -p dbname < sql/20261225-project-admin-rbac.sql # user_project_admins table
```

The script contains only `CREATE TABLE IF NOT EXISTS` and is safe to re-run; no existing
rows are rewritten. SQLite picks the table up from AutoMigrate at startup, and the old binary
ignores it.
### Self-service user access token schema upgrade (MySQL only)

Self-service access tokens drop `users.api_token_prefix` and replace the unique
`uk_users_api_token_hash` index with the non-unique `idx_users_api_token_hash` index (users
without a token store an empty hash, which the unique index rejects). **On MySQL, stop the old
binary, run `sql/20261225-user-access-token.sql`, then start the new binary**:

```bash
mysql -u... -p dbname < sql/20261225-user-access-token.sql # drop api_token_prefix, replace uk_users_api_token_hash with idx_users_api_token_hash
```

The `ALTER TABLE` is upgrade-only and not safe to re-run (a second run fails with `Can't DROP
... check that column/key exists`, deliberately). Existing `api_token_hash` values are kept,
so issued tokens stay valid. The old binary expects the dropped column and unique index, so it
must not run against the migrated schema. SQLite picks up the change through AutoMigrate at
startup. Fresh installs from the updated `sql/init.sql` already contain the new schema and
must not run the script.

### User-Agent normalization rules schema upgrade (MySQL only)

User-Agent normalization becomes configurable through `settings.agent_ua_rules`, a
`TEXT NOT NULL DEFAULT ('')` column on `settings` (the empty string means "not yet initialized";
`[]` means an administrator explicitly cleared the rules). **On MySQL, run
`sql/20261225-agent-ua-rules.sql` before starting the new binary**:

```bash
mysql -u... -p dbname < sql/20261225-agent-ua-rules.sql # settings.agent_ua_rules column
```

The `ALTER TABLE` is upgrade-only and not safe to re-run (a second run fails with
`Duplicate column name`, deliberately). Fresh installs from the updated `sql/init.sql` already
contain the column and must not run the script. On the first start after the upgrade the engine
writes the nine initial rules (the old built-in recognition rules) into the empty column; a row
holding `[]` is never re-seeded. SQLite picks up the column from AutoMigrate at startup, and the
old binary ignores it.

### Observed User-Agent samples schema upgrade (MySQL only)

The observed User-Agent list adds the `agent_ua_samples` table (raw `User-Agent` text, request
count, first/last seen time), capped at 2000 distinct strings. **On MySQL, run
`sql/20261225-agent-ua-samples.sql` before starting the new binary**:

```bash
mysql -u... -p dbname < sql/20261225-agent-ua-samples.sql # agent_ua_samples table
```

The script only contains `CREATE TABLE IF NOT EXISTS`, so it is safe to re-run and never rewrites
existing rows. `user_agent` uses the `utf8mb4_bin` collation for byte-exact, case-sensitive
deduplication. Fresh installs from the updated `sql/init.sql` already contain the table and must
not run the script; SQLite picks it up through AutoMigrate at startup. Samples are collected
from requests made after the new binary starts — historical requests are not backfilled.

### Notifications and SMTP schema upgrade (MySQL only)

Notifications and SMTP settings add the `notifications` table and seven `settings` columns
(`smtp_host`, `smtp_port`, `smtp_username`, `smtp_password`, `smtp_from`, `smtp_security`,
`public_base_url`). **On MySQL, run `sql/20261225-notifications.sql` before upgrading the
binary**:

```bash
mysql -u... -p dbname < sql/20261225-notifications.sql # notifications table + settings SMTP columns
```

`CREATE TABLE IF NOT EXISTS` is safe to re-run, but the `ALTER TABLE ... ADD COLUMN` statement
is not (a second run fails with `Duplicate column name`, deliberately). SQLite picks up the table
and columns through AutoMigrate at startup. Fresh installs from the updated `sql/init.sql` already
include them and must not run the script. SMTP settings configured through the admin console take
effect without a restart (see "Email notifications (SMTP)").

### Additional 0.4.0 schema upgrade scripts (MySQL only)

The remaining 0.4.0 schema changes below also require their scripts on a MySQL instance
whose schema predates them (they are documented in `CHANGELOG.md`). Run the matching
scripts before starting the new binary. Fresh installs from the updated `sql/init.sql`
already contain all of them and must not run the scripts; SQLite picks them up through
AutoMigrate at startup. Scripts containing only `CREATE TABLE IF NOT EXISTS`
(`sql/20261225-quota-increase-request.sql`) are safe to re-run; scripts with `ALTER TABLE`
are upgrade-only, and a second run fails with `Duplicate column name` / `Duplicate key name`,
deliberately.

```bash
mysql -u... -p dbname < sql/20261222-tenant-hierarchy-quota.sql # user/group/site limits + quota_soft_alerts
mysql -u... -p dbname < sql/20261224-user-login.sql            # users email/password_hash + user_sessions
mysql -u... -p dbname < sql/20261225-quota-unit.sql            # settings.quota_unit
mysql -u... -p dbname < sql/20261225-user-profile.sql          # users display_name + active_username_key
mysql -u... -p dbname < sql/20261225-quota-increase-request.sql # quota_requests table
mysql -u... -p dbname < sql/20261225-usage-turns.sql           # turn_key/turn_source/turn_id/request_id columns + indexes
mysql -u... -p dbname < sql/20261226-agent-summary.sql         # agents probe-health columns + agent_calls index
mysql -u... -p dbname < sql/20261226-mcp-summary.sql           # mcp_servers probe-health columns + mcp_tool_calls index
mysql -u... -p dbname < sql/20261226-quota-accounting.sql      # usage_id + quota/outbox tables
mysql -u... -p dbname < sql/20261227-finops.sql                # FinOps settings columns + alert override/state tables
```
