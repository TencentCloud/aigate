<p align="center">
  <img src="assets/logo.svg" alt="Tencent Cloud AIGate" width="360">
</p>

<h1 align="center">One binary. Every model call routed, governed, and accounted.</h1>

<p align="center">
  <a href="README.md">English</a> | <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <a href="https://github.com/TencentCloud/aigate/actions/workflows/ci.yml"><img src="https://github.com/TencentCloud/aigate/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache_2.0-blue.svg" alt="License: Apache-2.0"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.27%2B-00ADD8.svg" alt="Go 1.27+"></a>
  <a href="CHANGELOG.md"><img src="https://img.shields.io/badge/version-v0.4.0-informational.svg" alt="v0.4.0"></a>
</p>

**Tencent Cloud AIGate is a self-hosted, single-binary LLM gateway.** It puts
OpenAI and Anthropic behind one endpoint and makes the enterprise requirements —
service-model routing, five-level token quotas, usage accounting, signed
webhooks, SSRF-hardened egress — default behavior instead of add-ons.

- **Keep your SDK and your upstream.** Clients speak OpenAI or Anthropic;
  upstreams can be either protocol. AIGate translates when they differ and
  passes through natively when they match.
- **Govern without a platform team.** Model bindings, quotas, usage accounting,
  key lifecycle, event webhooks, MCP server registration, A2A agent registration
  and per-key grants are built in. There is no proxy fleet or sidecar to operate.
- **Run it like a CLI, not a platform.** One static binary or a non-root
  container; SQLite for a laptop, MySQL for production.

## Quick start

Docker is the fastest path. `AIGATE_MASTER_KEY` is required (generate one with
`openssl rand -hex 32`):

```bash
docker run --rm -p 8080:8080 \
  -e AIGATE_MASTER_KEY='<64-hex-or-base64-key>' \
  -v aigate-data:/data \
  ghcr.io/tencentcloud/aigate:0.4.0
```

The first start generates an admin token and prints it once (`initial admin token
(shown once): ...`); set `AIGATE_INIT_ADMIN_TOKEN` to choose your own.

For a self-contained end-to-end run — model, user, key and a chat completion
through a local mock upstream, no external API key required:

```bash
./demo/quickstart.sh
```

Or build from source:

```bash
make run
```

`make run` and the demo start the gateway in development mode (`-dev`), which
relaxes the fail-closed defaults for local evaluation.

Then open <http://localhost:8080/ui/> in a browser and sign in with the admin
token (`make run` sets the development token `dev-admin-token`; the Docker image
prints a generated token once) to manage models, credentials, keys and usage.

Full configuration, MySQL, credential encryption and container details:
[docs/deploy.md](docs/deploy.md).

For the `aigatectl` management CLI, see [docs/CLI.md](docs/CLI.md).

## Why AIGate

- **Built for model access, not general API traffic.** Routing, quotas,
  credentials, usage and webhooks are first-class concepts, not plugin chains.
  Where a capability needs another backend, its **implementation is replaceable**
  rather than chained: request logging ships `none` / `sqlite` / `es` / `cls`
  behind one interface (see [docs/request-log.md](docs/request-log.md)).
- **Production-extracted.** AIGate is the model-access layer of
  [ClawPro](https://cloud.tencent.com/document/product/213/129156), so its
  behavior reflects request patterns and failure modes that have already run in
  production.
- **Boring on purpose.** The admin console is embedded in the same binary — no
  separate frontend service, no sidecars, no proxy fleet; a single static binary
  with SQLite or MySQL.

## When not to use AIGate

- You need an end-user portal or a customer-facing UI — the embedded `/ui/`
  console is for operators and signed-in users.
- You need a model marketplace, resale or customer billing product.
- You need agent orchestration or a workflow engine — those belong to adjacent
  layers; MCP and A2A agent access are provided by the gateway.
- You need a Python-native plugin ecosystem and do not want a Go service.

## How it compares

| | AIGate | LiteLLM | One API | Kong / Envoy AI Gateway |
|---|---|---|---|---|
| Form factor | single Go binary / container | Python proxy + SDK | Go service + web UI | general gateway + plugins |
| Protocol surface | OpenAI + Anthropic, ingress and upstream | broad provider adapters | OpenAI-compatible | plugin-dependent |
| Quotas | five-level built in | budgets / rate limits | user / channel quotas | plugin or config |
| BYOK | per-key binding, encrypted at rest | provider keys | channel keys | plugin |
| UI | embedded `/ui/` console | admin UI | web UI | separate |
| Best fit | teams that want governance without a platform | Python-centric stacks | multi-channel key distribution | an existing gateway stack |

> Directional comparison; check each project's current documentation before
> choosing. AIGate deliberately does less: it is a gateway, not a platform.

<p align="center">
  <img src="assets/architecture.svg" alt="Clients send OpenAI- or Anthropic-format requests with an sk-ag- key; the gateway handles auth, model routing, quota, usage accounting, webhook events and SSRF-hardened egress; upstreams are an OpenAI-compatible endpoint or the Anthropic Messages API" width="100%">
</p>

## Origin

AIGate is incubated by [ClawPro](https://cloud.tencent.com/document/product/213/129156),
Tencent Cloud's enterprise AI agent management platform. Building governed
model access for an entire workforce is what shaped this gateway: multi-tenant
quotas, per-key model bindings, complete usage accounting and hardened outbound
access are defaults, not add-ons. The full story is in
[docs/why-aigate.md](docs/why-aigate.md).

## Start here

- [Why AIGate](docs/why-aigate.md)
- [API reference](docs/API.md)
- [Deployment](docs/deploy.md)
- [MCP gateway](docs/mcp.md)
- [Roadmap](docs/ROADMAP.md)
- [Contributing](CONTRIBUTING.md)
- [Security policy](SECURITY.md)

## Features

- **Admin console (Web UI)** — a React SPA embedded in the same binary under
  `/ui/`, with operator pages for providers and service models, credentials, keys,
  users, groups, projects, usage, request logs, audit logs, guardrails, MCP servers,
  agents, FinOps cost reports, settings, webhooks and import, plus a personal
  workspace (keys, usage, quotas, projects, notifications) for signed-in users;
  English and Simplified Chinese with instant switching.
- **Dual-format data plane** — `POST /v1/chat/completions`, `POST /v1/messages`
  (Anthropic Messages ingress), `POST /v1/responses` (with `GET` and `DELETE
  /v1/responses/{id}`, `POST /v1/responses/{id}/cancel`, and optional stateful
  storage), and `GET /v1/models`, authenticated with `sk-ag-` keys that are stored
  only as SHA-256 hashes and never in plaintext.
- **Anthropic ingress with passthrough fidelity** — `x-api-key` (preferred) or
  `Authorization: Bearer`; an `anthropic-messages` upstream receives the request
  natively (so `cache_control` and other Anthropic-only fields survive), while
  an OpenAI-compatible upstream gets full request/response/SSE translation.
- **Protocol adapters** — one request path reaches OpenAI Chat Completions,
  OpenAI Responses, Anthropic Messages, Gemini generateContent, OpenAI embeddings
  and image generation, Cohere-style rerank and decision-model upstreams, passing
  through when protocols match and translating when they differ.
- **Service models with 1:N routing** — clients call a stable downstream
  service-model name; its routing strategy (`decision`) picks among candidate
  upstreams attached through prioritized target edges, and falls back
  within that candidate set. Forced replacement of the upstream model ID,
  `max_tokens` cap enforcement, and opt-in custom-header passthrough remain.
- **Quota and usage accounting** — five-level token quotas (global → model → group →
  user/project → key) with `429`/`Retry-After` rejection; group-level overrides for
  the global tier; hard budgets reserved at admission from a durable ledger;
  per-request ledger rows (including cache read/write tokens) committed before
  a success terminal, with daily aggregates projected asynchronously through an
  outbox, an admin reconciliation report, and dead-letter retry; CSV/JSON usage
  export and per-key usage trends.
- **Cost billing and FinOps** — per-model price snapshots with price correction,
  peak/off-peak billing calendar, currency rates and settlement currency, cost
  budgets, burn-rate and daily-spike cost alerts, and monthly project/group
  showback reports with CSV export.
- **Credential vault** — upstream credentials are managed separately from
  models and referenced by `credential_id`; secrets are masked on read and
  encrypted at rest as `enc:v2` AES-256-GCM ciphertexts with the master key
  (required unless `-dev`); `-previous-master-key` enables online rotation.
- **Legacy import** — `POST /admin/import` ingests existing groups, users,
  credentials, provider models, service models, routing edges, and keys in one
  idempotent, dry-run-capable call.
- **Connectivity and discovery** — `POST /admin/provider-models/{id}/connectivity`
  probes an upstream with a minimal request and returns a structured error
  classification; upstream model discovery and protocol probing are built in, and
  `/admin/provider-catalog` serves the read-only built-in provider/model catalog.
- **Self-service keys** — users mint and rotate their own keys under
  `/api/user/keys`, bounded by a per-user limit and the member's effective model
  allowlist (the owner's `allowed_model_ids` intersected with the active group
  chain's allowlist); a single-key usage trend endpoint is included.
- **Key lifecycle** — optional per-key expiry (`expires_at`, RFC 3339; an
  explicit `null` clears it) with `expired_at` recording the first rejection:
  an expired key is rejected exactly like an invalid credential and emits
  `key.expired` once per validity window. Deleting an upstream model is refused
  while service-model edges still reference it.
- **Webhook event egress** — `request.completed`, `quota.exceeded`,
  `quota.soft_exceeded`, `key.disabled`, `key.expired`, `guardrail.blocked`,
  `guardrail.flagged`, `guardrail.error`, `alert.triggered` and `alert.resolved`
  are delivered asynchronously with HMAC-SHA256 signatures, retries, and queryable
  delivery records (older rows are pruned after `-webhook-delivery-retention-days`,
  default 7 days).
- **Observability and audit** — optional request logs (`none` / `sqlite` / `es` /
  `cls`), log callbacks (`langfuse` / `langfuse_otel`), Prometheus `GET /metrics`
  with built-in threshold alerting (webhook events plus in-site and optional email
  notifications), and an append-only admin audit log with CSV export.
- **Admin API** — models, credentials, keys, users, groups, projects, quota
  requests, settings, webhooks, import, usage/cost queries, guardrails, MCP and
  agent registries, agent context policies, optional request-log queries, audit
  logs and the provider catalog under `/admin/*`; admin access token or signed-in
  admin session, with the console at `/ui/`.
- **MCP gateway** — always enabled (no separate switch): aggregates upstream
  MCP servers into `/mcp`, `/mcp/{name}` and legacy `/mcp/sse` endpoints,
  authenticated with `sk-ag-` keys and scoped by per-key server/tool grants, with
  server-prefixed tool names and an `mcp_tool_calls` audit table that stores no
  bodies or credential plaintext. Supports Streamable HTTP and legacy SSE; the
  registry is managed via `/admin/mcp/servers` and the WebUI page. See
  [docs/mcp.md](docs/mcp.md).
- **A2A agent gateway** — register upstream A2A agents under `/admin/agents`; the
  gateway publishes rewritten agent cards at `/a2a/{name}/.well-known/agent-card.json`
  (and the legacy `.well-known/agent.json`) and forwards JSON-RPC requests at
  `POST /a2a/{name}` using `sk-ag-` keys with per-key agent grants and call
  auditing.
- **Guardrails** — per-request policy checks (`keyword`, `llm_judge`,
  `decision_model`, and remote `http`) bound to ingress and model surfaces; preset
  datasets and templates, configurable through `/admin/guardrails*` and the WebUI,
  with template instantiation, test panel and run history.
- **Embeddings ingress** — `POST /v1/embeddings` with its own `openai-embeddings`
  upstream protocol, sharing key binding, quota and routing with chat.
- **Rerank ingress** — `POST /v1/rerank` with its own `cohere-rerank` upstream
  protocol, sharing key binding, quota, routing, rate limiting and fallback with chat.
- **Image generation ingress** — `POST /v1/images/generations` with its own
  `openai-images` upstream protocol, sharing key binding, quota, routing and rate
  limiting with chat.
- **Decision-model ingress** — `POST /v1/decisions` and `POST /v1/systemone`
  (with unversioned aliases) forward decision-model requests through the same
  key binding, quota and routing path.
- **Rate limiting** — per-key, key × service-model and per-upstream-model
  fixed-window limits with in-process or shared Redis (`-redis-url`) state.
- **Routing strategies** — `decision`, `llm`, `keyword`, `simple-shuffle` (weighted),
  least-busy, latency-based, usage-based and cost-based strategies with runtime
  metrics (inflight, latency, TTFT, health) and Redis-backed shared state.
- **Hardened outbound path** — every upstream request, webhook delivery and SMTP
  connection passes through SSRF protection: URL validation, dial-time
  re-resolution, and redirect checks.
- **Single binary and container** — static build; a multi-stage `Dockerfile`
  runs as a non-root user with a health check.

## Quick start from source (SQLite)

Requires Go 1.27+. Building the embedded Web UI (`make run` / `make build`) also
needs Node 22 and pnpm 10.

```bash
make run
```

`make run` builds `bin/aigate` and starts it in development mode (`-dev`) over a
local SQLite file. The equivalent explicit gateway invocation is:

```bash
go run ./cmd/aigate -db-type sqlite -db-dsn aigate.db -init-admin-token dev-admin-token -dev
```

The explicit invocation skips the Web UI build; run `make build-webui` first if you
need the embedded console at `/ui/`.

`-dev` relaxes only two defaults: a missing master key is allowed (plaintext
storage plus a startup warning) and `-allow-private-upstreams` defaults to
`true`. `dev-admin-token` is the local development token set by `make run` and
this example, not a production default.

With `-init-admin-token`, the first boot creates an admin with exactly that
token. Boots after the first one are idempotent: an existing admin makes the
flag a no-op. Omit the flag instead and the gateway generates an admin token
and prints it once on stdout.

`-master-key` / `AIGATE_MASTER_KEY` is **required** unless `-dev` is set: without
either, the gateway refuses to start. In `-dev` it may be omitted, which stores
credential secrets (`credentials.secrets_json`), webhook secrets and the SMTP
password in plaintext and logs a startup warning. Set it to encrypt them at rest
as `enc:v2` ciphertexts, with online rotation via `-previous-master-key` (see
[docs/deploy.md](docs/deploy.md)).

### Minimal end-to-end example

The IDs `1` (credential), `2` (provider model), `3` (service model), `4` (target), `5` (user)
below are the ones this flow creates on a fresh database; substitute whatever your own calls
return. Run it against the local `-dev` gateway started above; `dev-admin-token`
below is that local admin token, not a production default.

```bash
ADMIN=dev-admin-token   # local -dev quickstart token set by `make run`
BASE=http://127.0.0.1:8080

# 1) Store the upstream key in a credential. Upstream keys live only in
#    credentials.secrets_json; provider model rows carry no key.
curl -sS "$BASE/admin/credentials" \
  -H "Authorization: Bearer $ADMIN" -H 'Content-Type: application/json' \
  -d '{"name": "zhipu",
       "secrets": [{"key": "Authorization", "value": "Bearer <upstream-api-key>"}]}'

# 2) Register an upstream provider model that references the credential.
#    `protocol_types` is the protocol list; the three chat protocols may be
#    combined and share one base URL (a trailing `/` or `/v1` is trimmed):
#    openai-completions / openai-responses / anthropic-messages.
#    Other protocols (embeddings, images, rerank, ...) are single-element lists.
curl -sS "$BASE/admin/provider-models" \
  -H "Authorization: Bearer $ADMIN" -H 'Content-Type: application/json' \
  -d '{
        "provider": "zhipu",
        "model_id": "glm-5.1",
        "model_name": "GLM-5.1",
        "url": "https://open.bigmodel.cn/api/paas/v4",
        "credential_id": 1,
        "protocol_types": ["openai-completions"]
      }'

# 3) Create a downstream service model (the public name clients send) and
#    attach the upstream to it as a target edge. With one candidate the
#    decision strategy short-circuits to it (decision_model_id is still a
#    required config field).
curl -sS "$BASE/admin/service-models" \
  -H "Authorization: Bearer $ADMIN" -H 'Content-Type: application/json' \
  -d "{
        \"name\": \"glm-5.1\",
        \"routing_strategy\": \"decision\",
        \"routing_strategy_args\": \"{\\\"decision_model_id\\\": 2}\"
      }"

curl -sS "$BASE/admin/service-models/3/targets" \
  -H "Authorization: Bearer $ADMIN" -H 'Content-Type: application/json' \
  -d '{"provider_model_id": 2}'

# 4) Create the user that owns the data-plane key (email and password are
#    required for user creation and Web UI login) and issue a key bound to the
#    downstream service model. The sk-ag- token is returned exactly once.
curl -sS "$BASE/admin/users" \
  -H "Authorization: Bearer $ADMIN" -H 'Content-Type: application/json' \
  -d '{"username": "demo", "email": "demo@example.com", "password": "demo-password"}'

curl -sS "$BASE/admin/keys" \
  -H "Authorization: Bearer $ADMIN" -H 'Content-Type: application/json' \
  -d '{"name": "demo-key", "user_id": 5,
       "bindings": [{"service_model_id": 3}]}'

# 5) Forward a request through the gateway using the sk-ag- token, naming the
#    downstream service model. The same token also works on the
#    Anthropic-compatible ingress via x-api-key.
curl -sS "$BASE/v1/chat/completions" \
  -H "Authorization: Bearer sk-ag-..." -H 'Content-Type: application/json' \
  -d '{"model": "glm-5.1", "messages": [{"role": "user", "content": "hello"}]}'

curl -sS "$BASE/v1/messages" \
  -H "x-api-key: sk-ag-..." -H 'Content-Type: application/json' \
  -d '{"model": "glm-5.1", "max_tokens": 64,
       "messages": [{"role": "user", "content": "hello"}]}'
```

The request `model` must be a **downstream service model** name; it is matched
on the normalized `name_key` (case-insensitive, `/` and `:` treated as `-`).
There is no `provider/model_id` prefix matching and no primary-model fallback:
omitting `model` is a `400 model is required`. The response body echoes the
downstream name (`glm-5.1`), while `X-AIGate-Routed-Model` reports the upstream
`model_id` that actually served the request (`X-AIGate-Fallback-Model` when a
fallback applied). Drop `"stream": true` into the body to get an SSE response.
`GET /v1/models` lists the key's enabled downstream models, and `GET /healthz`
is an unauthenticated liveness probe.

## Production (MySQL)

SQLite is for local use only (single-writer, no multi-replica deployment).
Production uses MySQL; create the database, import `sql/init.sql`, and point
`-db-dsn` at it. Full instructions, the complete configuration reference, the
credential-encryption runbook, the Docker notes, and the upstream SSRF policy are
in [docs/deploy.md](docs/deploy.md).

## Configuration

Every option is available as both a flag and a `AIGATE_*` environment
variable; a flag takes precedence over the environment variable, which takes
precedence over the default.

| Flag | Environment variable | Default | Purpose |
|------|----------------------|---------|---------|
| `-addr` | `AIGATE_ADDR` | `:8080` | Listen address |
| `-db-type` | `AIGATE_DB_TYPE` | `sqlite` | `sqlite` or `mysql` |
| `-db-dsn` | `AIGATE_DB_DSN` | `aigate.db` | SQLite file path or MySQL DSN |
| `-dev` | `AIGATE_DEV` | `false` | Development mode: allows a missing master key (plaintext + warning) and defaults `-allow-private-upstreams` to `true`; not for production |
| `-timezone` | `AIGATE_TIMEZONE` | `Asia/Shanghai` | IANA timezone for quota windows and daily aggregates |
| `-usage-buffer` | `AIGATE_USAGE_BUFFER` | `256` | Deprecated no-op (must still be >= 1); usage accounting is synchronous |
| `-webhook-buffer` | `AIGATE_WEBHOOK_BUFFER` | `256` | Capacity of the webhook event queue (must be >= 1) |
| `-webhook-delivery-retention-days` | `AIGATE_WEBHOOK_DELIVERY_RETENTION_DAYS` | `7` | Days to retain `webhook_deliveries` rows (`0` = keep forever; must be 0–36500) |
| `-allow-response-storage` | `AIGATE_ALLOW_RESPONSE_STORAGE` | `true` | Responses storage switch; `false` makes `store`/`previous_response_id`/`conversation`/`background` return 400 |
| `-response-retention-days` | `AIGATE_RESPONSE_RETENTION_DAYS` | `7` | Days to retain `response_states` rows (`0` = keep forever; must be 0–36500) |
| `-response-background-timeout` | `AIGATE_RESPONSE_BACKGROUND_TIMEOUT` | `30m` | Run-time cap for `background:true` jobs (timed-out or restart-orphaned rows become `failed`; must be positive) |
| `-max-request-body-mb` | `AIGATE_MAX_REQUEST_BODY_MB` | `200` | Data-plane request body limit in MiB (1–1024) |
| `-quota-exceeded-status` | `AIGATE_QUOTA_EXCEEDED_STATUS` | `429` | Status code for quota rejection (`429` or `403`) |
| `-quota-fail-open` | `AIGATE_QUOTA_FAIL_OPEN` | `false` | Admit requests when quota reservation infrastructure fails (`false` = fail-closed with `503`) |
| `-init-admin-token` | `AIGATE_INIT_ADMIN_TOKEN` | (empty) | Bootstrap admin token; generated and printed once when empty |
| `-allow-private-upstreams` | `AIGATE_ALLOW_PRIVATE_UPSTREAMS` | `false` (`true` with `-dev`) | Allow private/loopback upstreams; opt in explicitly with `true` |
| `-master-key` | `AIGATE_MASTER_KEY` | (empty) | 64-hex or base64 32-byte key for AES-256-GCM; required unless `-dev` is set (`-dev`: empty = plaintext + warning) |
| `-previous-master-key` | `AIGATE_PREVIOUS_MASTER_KEY` | (empty) | Old key for an online rotation window; requires `-master-key` and must differ from it |
| `-migrate-encrypt` | — | `false` | One-off: encrypt existing plaintext secret rows, then exit (requires a master key) |
| `-request-log` | `AIGATE_REQUEST_LOG` | `none` | Request-log implementation: `none` (default, off), `sqlite`, `es` or `cls` |
| `-request-log-config` | `AIGATE_REQUEST_LOG_CONFIG` | (empty) | Inline JSON config passed verbatim to the request-log plugin |
| `-request-log-config-file` | `AIGATE_REQUEST_LOG_CONFIG_FILE` | (empty) | JSON config file path (takes precedence); put ES/CLS credentials here so they stay out of argv |
| `-callback` | `AIGATE_CALLBACK` | `none` | Log callback implementation: `none` (default, off), `langfuse` or `langfuse_otel`. An unknown name is rejected at startup. |
| `-callback-config` | `AIGATE_CALLBACK_CONFIG` | (empty) | Inline JSON object handed verbatim to the callback plugin; a non-empty value must be a valid JSON object. |
| `-callback-config-file` | `AIGATE_CALLBACK_CONFIG_FILE` | (empty) | Path to a JSON config file; takes precedence over `-callback-config`. **Put Langfuse credentials here**. |
| `-redis-url` | `AIGATE_REDIS_URL` | (empty) | Redis URL for shared rate limiting and routing runtime state; empty = in-process |
| `-mcp-call-retention-days` | `AIGATE_MCP_CALL_RETENTION_DAYS` | `30` | Days to retain `mcp_tool_calls` audit rows (`0` = keep forever; must be 0–36500) |
| `-agent-call-retention-days` | `AIGATE_AGENT_CALL_RETENTION_DAYS` | `30` | Days to retain `agent_calls` audit rows (`0` = keep forever; must be 0–36500) |
| `-guardrail-run-retention-days` | `AIGATE_GUARDRAIL_RUN_RETENTION_DAYS` | `0` | Days to retain `guardrail_runs` rows (`0` = keep forever; must be 0–36500) |
| `-notification-retention-days` | `AIGATE_NOTIFICATION_RETENTION_DAYS` | `90` | Days to retain `notifications` rows (`0` = keep forever; must be 0–36500) |
| `-metrics-public` | `AIGATE_METRICS_PUBLIC` | `false` | Expose `GET /metrics` without an admin token; pair with a private listener or ingress restriction |
| `-alert-config` | `AIGATE_ALERT_CONFIG` | (empty) | Inline JSON object with built-in threshold rules |
| `-alert-config-file` | `AIGATE_ALERT_CONFIG_FILE` | (empty) | Path to an alert-rules JSON file; takes precedence over `-alert-config` |

Invalid configuration is rejected at startup rather than silently defaulted.
`-version` prints the version, commit, build time and Go version and exits; the same
data is served at runtime by `GET /version`. The authoritative table lives in
[docs/deploy.md](docs/deploy.md).

## Documentation

| Topic | Location |
|-------|----------|
| Background and design principles | [docs/why-aigate.md](docs/why-aigate.md) |
| API reference — endpoints, payloads, examples | [docs/API.md](docs/API.md) |
| Deployment, configuration, encryption, Docker | [docs/deploy.md](docs/deploy.md) |
| OpenAPI 3.0 document | [docs/openapi.yaml](docs/openapi.yaml) |
| CLI reference — `aigatectl` commands | [docs/CLI.md](docs/CLI.md) |
| Guardrails — policies, bindings, runs (Chinese) | [docs/guardrail.zh-CN.md](docs/guardrail.zh-CN.md) |
| MCP gateway | [docs/mcp.md](docs/mcp.md) |
| Log callback (Langfuse / OTLP) | [docs/log-callback.md](docs/log-callback.md) |
| Request logs (SQLite / Elasticsearch / CLS) | [docs/request-log.md](docs/request-log.md) |
| Web UI console (Chinese) | [docs/WEBUI.zh-CN.md](docs/WEBUI.zh-CN.md) |
| Changelog | [CHANGELOG.md](CHANGELOG.md) |

## Contributing

Feedback and pull requests are welcome — open an issue or a pull request on
the repository.

## License

Apache-2.0 — see [LICENSE](LICENSE) and [NOTICE](NOTICE).
