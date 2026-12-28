# API Reference

[English](API.md) | [简体中文](API.zh-CN.md)

Tencent Cloud AIGate is a self-hosted LLM API gateway. It answers six surfaces — the data plane, the admin plane, the user plane, the MCP plane, the A2A plane, and an unauthenticated health check — and ships an embedded admin console at `/ui/` in the same binary.

All examples below use the base URL `http://127.0.0.1:8080`.

## 1. Overview

### Planes and authentication

| Plane | Path prefix | Authentication | Credential |
|-------|-------------|----------------|------------|
| Data plane | `/v1/*` | `Authorization: Bearer <token>`; `/v1/messages` also accepts `x-api-key` | Data-plane key (`sk-ag-…`) |
| Admin plane | `/admin/*` | `Authorization: Bearer <token>`; also accepts the `aigate_session` cookie (unsafe methods need `X-CSRF-Token`) | Access token of a user with `role=admin` (all routes) or `role=group_admin` (department-scoped routes only) (`gk-…`) |
| User plane | `/api/user/*` | `Authorization: Bearer <token>`; also accepts the `aigate_session` cookie (unsafe methods need `X-CSRF-Token`) | Access token of any enabled user (`gk-…`) |
| Web login | `/api/auth/*` | none for login; session cookie plus `X-CSRF-Token` for logout | Username or email and password |
| MCP plane | `/mcp/*` | `x-api-key` (preferred) or `Authorization: Bearer <token>` | Data-plane key (`sk-ag-…`) |
| A2A plane | `/a2a/*` | `x-api-key` (preferred) or `Authorization: Bearer <token>` | Data-plane key (`sk-ag-…`) |
| Health check | `/healthz` | none | — |
| Build info | `/version` | none | — |
| Prometheus metrics | `/metrics` | `Authorization: Bearer <token>` by default; none when `-metrics-public=true` | Access token of a user with `role=admin` (`gk-…`) |

The `Authorization` header value must start with `Bearer ` (case-insensitive scheme match on the admin plane; the data plane requires the exact `Bearer ` prefix). The token is trimmed of surrounding whitespace. Tokens are never accepted from query strings or other headers. On `/v1/messages`, the MCP plane, and the A2A plane, an `x-api-key` header takes precedence over `Authorization` when both are present.

On the user plane, a `user`, `group_admin`, or `project_admin` token is forced to act on its own data; an `admin` token may target another user with `?user_id=`. A `project_admin` token may also select a project it is bound to with `?project_id=` (§4.9).

Control-plane routes (`/admin/*` and `/api/user/*`) also accept the `aigate_session` HttpOnly
cookie issued by `POST /api/auth/login`. When an `Authorization` header is present, the request is
authenticated by Bearer only and never falls back to the cookie. Cookie-authenticated
`POST`/`PUT`/`PATCH`/`DELETE` requests must send the session's CSRF token in `X-CSRF-Token`; a
missing or mismatched token returns `403 invalid csrf token`. Cookies are not accepted by the data
plane, MCP, or A2A routes. Sessions expire after 24 hours; disabling or deleting a user, or
resetting their password, invalidates their existing sessions (a self-service password change
keeps the session that made it).

### Error response format

Every error response — on all planes except the Responses endpoints — uses a single shape, with `code` equal to the HTTP status code:

```json
{
  "error": {
    "message": "invalid API key",
    "type": "error",
    "code": 401
  }
}
```

The data plane's Responses endpoints (`/v1/responses` and its three lifecycle endpoints) instead use
the official OpenAI Error schema: `message` and `type` are strings, and `param` and `code` are always
present as `string | null` (never a numeric status code). For errors raised by the gateway itself,
`type` falls back by status (`authentication_error` for 401, `permission_error` for 403,
`rate_limit_error` for 429, `server_error` for 5xx and `invalid_request_error` otherwise);
`param` / `code` default to `null` (guardrail errors keep their own `type` and extra metadata):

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

`/v1/messages` uses the Anthropic error envelope (see that endpoint).

Optionally, an error body may carry extra keys next to the mandatory ones inside `error`: guardrail
rejections on `/v1/responses` add `guardrail_name`, `guardrail_kind`, `stage` and `categories`, and
quota rejections add `unit` (`token` or `cost`) and, for cost rules, `currency` — see §3.10.

### Admin token bootstrap

On startup the gateway ensures that at least one `role=admin` user exists:

| Situation | Behaviour |
|-----------|-----------|
| An admin already exists | Nothing is created. If `-init-admin-token` was supplied, it is ignored and a log line is emitted. |
| No admin, `-init-admin-token <TOKEN>` supplied | The user `admin` is created with that token. |
| No admin, no token supplied | A token is generated and **printed once to stdout** as `initial admin token (shown once): gk-…` |

### Token security semantics

| Rule | Detail |
|------|--------|
| Storage | Plaintext is never stored: user access tokens persist only the SHA-256 hash; data-plane keys additionally keep a display prefix. |
| One-time disclosure | A user access token is disclosed only by `POST /api/user/token`; a data-plane key only by key creation and rotation. No list or detail endpoint ever echoes either plaintext. |
| Upstream credentials | Stored only in `credentials.secrets_json` and referenced by `ai_model.credential_id` (upstream rows, `model_type='up'`); plaintext is never returned by any response (see §3.2). Model rows carry no key of their own. |
| Credential secrets | Credential values are returned masked on every read (see §3.2); the plaintext is never echoed back. |
| Webhook secrets | Webhook secrets are write-only: the read side always returns a mask (see §3.8). |
| Rotation | `POST /api/user/token` replaces the stored access-token hash, and key `rotate` replaces the key hash and display prefix; the previous credential stops working immediately. |
| Presentation | `token` is omitted from responses outside creation/regeneration (`omitempty`). |

### Request body limits

- The data plane (`/v1/*`) caps request bodies at **200 MiB** by default, configurable with `-max-request-body-mb` (`AIGATE_MAX_REQUEST_BODY_MB`, 1–1024); the admin and user planes stay at 1 MiB. Larger bodies are rejected outright — never truncated: the data plane returns `413`, the admin and user planes return `400`, all with `request body too large`.
- Write endpoints require a JSON object body. An empty body yields `400`: the data plane reports `invalid json body`; the admin and user planes append the parser cause, e.g. `invalid json body: EOF`.
- The MCP plane (`/mcp*`) is capped separately by the MCP SDK at **8 MiB** (`MaxRequestBodyBytes`), outside the 1 MiB `httpx` limit; `tools/call` arguments can be large text.
- The A2A plane (`POST /a2a/{name}`) caps JSON-RPC request bodies separately at **8 MiB**.

## 2. Data plane

### POST /v1/chat/completions

Forward an OpenAI-style chat completion request to the upstream model bound to the presented key. Streaming and non-streaming are both supported. The forwarding protocol is selected from the upstream model's `protocol_types`: when the set contains `openai-completions` the request passes through directly, otherwise one protocol is selected in `openai-responses` > `anthropic-messages` > `openai-completions` order and the request/response are translated (for example, an `anthropic-messages` upstream is translated to and from the Anthropic Messages API).

**Authentication:** `Authorization: Bearer sk-ag-…`

**Request fields**

The body is an OpenAI Chat Completions object. The gateway reads and rewrites only the fields below; everything else is forwarded untouched.

| Field | Type | Required | Notes |
|-------|------|----------|-------|
| `model` | string | **yes** | Target model. Must be non-empty and resolve to a downstream service model (`ai_model.name_key` or a global alias, with `model_type='down'`) that this key is bound to (see resolution rules). |
| `stream` | bool | no | `true` selects SSE streaming. |
| `max_tokens` | integer | Truncated down to the key's `max_tokens` limit when that limit is `> 0`. |
| `max_completion_tokens` | integer | Truncated by the same ceiling. |
| any other field | — | no | Passed through as-is. |

**Gateway transformations (before forwarding)**

| Transformation | Rule |
|----------------|------|
| Model substitution | The body's `model` is replaced with the resolved upstream `model_id` (original casing preserved). The client's value is never forwarded verbatim. |
| `max_tokens` cap | Applies only when the key's `max_tokens > 0`. Both `max_tokens` and `max_completion_tokens` are capped if present. If **neither** is present, `max_tokens` is injected at the limit. If the limit is `<= 0`, the body is left untouched. The model's `max_output_tokens` is a capability declaration and never caps a request. |
| Parameter normalisation | For OpenAI-type upstreams, GPT-5+ and o-series models receive the parameter under `max_completion_tokens` instead of `max_tokens` (and vice versa for other models). |
| Streaming | For `stream: true`, an OpenAI-type upstream additionally receives `stream: true` and `stream_options.include_usage: true`. |
| Custom headers | See "Custom header passthrough" below. |

**Model resolution rules**

A request names a **downstream service model** (`ai_model` row with `model_type='down'`), not an upstream row. Resolution
first matches the service model's `name_key` (its `name` lower-cased, trimmed and with `/` `:` normalised to `-`)
exactly; on a miss, a global alias (`aliases`, §3.11) of a non-soft-deleted downstream row is matched with the
same normalisation. Case and `/`/`:`/`-` differences are absorbed by that normalisation, the canonical name always
wins, a request resolved through an alias is equivalent to using the canonical name, and there is **no**
`provider/model_id` prefix disambiguation.

| Client `model` | Result |
|----------------|--------|
| absent or empty string | `400 model is required`. There is no default (primary) model. |
| matches a **bound** enabled service model, whose candidate set is non-empty | Forward to the candidate selected by the service model's routing strategy (`routing_strategy` / `routing_strategy_args`). The served upstream is reported in `X-AIGate-Routed-Model`. |
| no service model with that `name_key` or a matching alias (unknown, or disabled) | `400 unknown model`. |
| service model exists but the key is not bound to it | `400 model not allowed for this key`. |
| bound service model, but its candidate set is empty (all its upstreams are disabled / none usable) | `400 no available upstream model for this model`. |

Model binding is followed by the allowlist check: the service model must also belong to the
key's effective member allowlist, which is the key owner's `users.allowed_model_ids`
intersected with the effective group allowlist (`user_groups.allowed_model_ids_cap`
intersected with `user_groups.allowed_model_ids` along every active ancestor from root to
leaf). Any empty layer means "not restricted"; if all layers are empty every enabled service
model is allowed. The owner and group are read from the key's `api_keys.user_id` and
`api_keys.group_id` snapshots. A model outside the allowlist also returns
`400 model not allowed for this key`; `GET /v1/models` omits models outside it.

A service model resolves its **candidates** from all enabled `ai_model_targets` edges of the
service model; the selected candidate is
chosen by the service model's `routing_strategy` / `routing_strategy_args` (built-ins:
`decision`, `llm`, `keyword`, `simple-shuffle`, `least-busy`, `latency-based`, `usage-based` and `cost-based`;
see §3.11). Ties and any strategy error fall back to the first candidate ordered by
`(priority, upstream_id)`. Priority is only an ordering hint, not a hard grouping, and
several upstreams may share a priority. The
candidate set is also the fallback chain: when an
upstream fails after retries and the selected upstream's `compat_options.fallback` is `on`,
the next candidate is tried (see §3.11 and the `compat_options` table in §2). On a recursive
chain the deepest level tries its remaining candidates first, then unwinds outward.

A candidate edge may point at an `up` row (a direct forwarding target) **or at another
`down` row** (recursive routing): the down candidate is resolved through its own routing
strategy and candidate edges before returning. All ingress families (chat / decision /
embedding / image / rerank) accept down candidates; only leaf `up` rows are filtered by
ingress protocol family. Recursion is checked as follows: a path that
revisits a router already on the current path fails the request with
`400 routing loop detected`; more than 4 nested levels under the requested router fails with
`400 routing depth limit exceeded`. Recursive hops likewise use all enabled candidate edges
of the down candidate; the request's key must still be bound to
the **requested** service model (`model not allowed for this key` otherwise). A fallback
chain that reaches a down candidate resolves it recursively too. The response body and
`Resolved` identity fields keep the **outermost** requested downstream name, while
`X-AIGate-Routed-Model` reports the `model_id` of the finally selected `up` row.

Three independent switches gate a candidate: the downstream service model row's `enabled`,
the edge `ai_model_targets.enabled`, and the target `ai_model` row's `enabled`. A disabled
downstream name is `unknown model`; a disabled upstream target in the candidate set surfaces
as `no available upstream model for this model`.

Upstream credentials are resolved live from the selected candidate's `credential_id` (first
header secret). A missing, disabled or undecryptable credential is **not** a terminal error:
the gateway logs a warning, skips that candidate and tries the next one; only when every
candidate is unusable does the request fail with `500 internal server error`.

The same resolution, quota, and `max_tokens` logic applies to `/v1/chat/completions`,
`/v1/messages`, and `/v1/responses`.

**Response headers**

| Header | Meaning |
|--------|---------|
| `X-AIGate-Routed-Model` | The upstream `model_id` that actually served the request. |
| `X-AIGate-Fallback-Model` | Present only when a fallback to another candidate succeeded; carries that candidate's upstream `model_id`. `X-AIGate-Routed-Model` is updated to the final target. |

The response body **echoes the canonical name of the resolved downstream service model** (the
`ai_model.name` of the down row): an alias request still echoes the canonical name, never the upstream
`model_id`. `response_states.request_model`, usage/billing, key bindings, rate limits and webhook events
all use the canonical name too. `GET /v1/models` lists the canonical name and its aliases as separate
entries (see §2 `GET /v1/models`).

**Custom header passthrough**

A model may declare `custom_http_headers` (a JSON object of string values). Passthrough is all-or-nothing:

| Condition | Behaviour |
|-----------|-----------|
| Every configured header is present on the inbound request with an **exactly equal** value | Those headers are forwarded to the upstream (canonicalised name). |
| Any configured header is missing or has a different value | **No** custom header is forwarded at all, and a warning is logged. |
| Model has no `custom_http_headers` | No custom header handling. |

**Request example**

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

**Response — non-streaming**

The upstream status code and response body are passed through **verbatim** (no re-wrapping). A `200` therefore contains whatever the upstream returned, e.g.:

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

Upstream error statuses (e.g. `400`, `429`) are also passed through unchanged, with the upstream body.

**Response — streaming (`stream: true`)**

The response uses `Content-Type: text/event-stream` with `Cache-Control: no-cache` and `X-Accel-Buffering: no`, and is flushed incrementally. For an `anthropic-messages` upstream the Anthropic SSE events are converted into OpenAI `chat.completion.chunk` frames and terminated with `data: [DONE]`. If the upstream returns a non-`200` status before the stream starts, that status and body are passed through as JSON. Usage is recorded after the stream ends.

**Errors**

| Status | `message` | Cause |
|--------|-----------|-------|
| 401 | `missing API key` / `invalid API key` | No `Authorization` header (`missing`) vs malformed, unknown, or disabled key (`invalid`). |
| 400 | `failed to read request body` | The request body could not be read. |
| 413 | `request body too large` | The request body exceeds the data-plane limit (default 200 MiB, `-max-request-body-mb`); rejected outright, never truncated. |
| 400 | `invalid json body` | The body is not a JSON object. |
| 400 | `model is required` | No `model` field, or it is empty. |
| 400 | `unknown model` | No enabled service model has this `name_key` or a matching alias (unknown or disabled). |
| 400 | `model not allowed for this key` | The service model exists and is enabled, but the key is not bound to it. |
| 400 | `no available upstream model for this model` | No usable candidate (e.g. all its upstreams are disabled). |
| 400 | `routing strategy is not available` | The service model's `routing_strategy` names no registered strategy (configuration error). |
| 400 | `routing loop detected` | A `down` candidate re-enters a router already on the current resolution path. |
| 400 | `routing depth limit exceeded` | Recursive resolution exceeds 4 nested levels under the requested router. |
| 429 / 403 | `Global token quota exceeded` / `Group token quota exceeded` / `Model daily token quota exceeded` / `User token quota exceeded` / `Key token quota exceeded` | A quota check rejected the request. The status is `-quota-exceeded-status` (default `429`) and a `Retry-After` header is set. The body also names the measurement: `unit` (`token` or `cost`) and, for cost rules, `currency` — see §3.10. |
| 429 | `Org rate limit exceeded (rpm\|tpm)` / `User rate limit exceeded (rpm\|tpm)` / `Key rate limit exceeded (rpm\|tpm)` / `Key model rate limit exceeded (rpm\|tpm)` / `Upstream model rate limit exceeded` / `Max parallel requests exceeded` | A rate or concurrency bucket is full. Always `429` with `Retry-After` (seconds, ≥ 1; `1` for concurrency rejections), unrelated to `-quota-exceeded-status`; see "429 rate limiting" below. |
| 500 | `internal server error` | Failed to resolve the model (database error), or every candidate's credential is missing/disabled/undecryptable. |
| 500 | `streaming not supported by server` | `stream: true` but the server cannot flush the response. |
| 502 | `failed to connect to LLM backend` | Non-streaming: DNS/connect/TLS/timeout failure reaching the upstream. Details (including upstream addresses) are logged server-side only. |

#### 429 rate limiting

This ingress (like `/v1/messages` and `/v1/responses`) is rate limited by independent fixed
**60 s** RPM/TPM buckets (TTL-driven; Redis keys are prefixed `aigate:rl:`), so a burst at a
window boundary is possible. The buckets cover the Org tier (`settings.global_rpm_limit` /
`global_tpm_limit`), the effective user/project tier (`users.rpm_limit` / `tpm_limit`), keys
(`api_keys.rpm_limit` / `tpm_limit`), the key × downstream service model
(`model_rpm_limit` / `model_tpm_limit` on the key), and the selected upstream provider model
(`ai_model.rpm_limit` / `tpm_limit` on the selected `up` row). `0` = unlimited. Group
`rpm_limit` / `tpm_limit` / `max_parallel_requests` are member default caps: the non-zero minimum
along the key group's active ancestor chain (including the group itself) becomes the effective
cap of the key's owner user bucket; when the key has no owner user record it falls back to the
key bucket. Concurrency is capped separately by `max_parallel_requests` at the Org
(`settings.global_max_parallel_requests`), effective user/project, and key levels: a slot is
acquired at admission and held until the request finishes (including the end of a stream; a
`/v1/responses` request with `background: true` holds its slot until the background job finishes
and settles). Parallel leases have a 60 s TTL refreshed while the request is in flight.
RPM is counted once per request and never refunded; TPM reserves the input
estimate plus an output reserve (default 1024) and is settled against real usage when the request
ends (multi-return / less-make-up). Config changes take effect immediately. Redis command errors
fail open with a `slog.Warn` (no failover to in-process counting); see "Rate limiting" in
`docs/deploy.md`.

A rate-limited request **always** returns `429` with `Retry-After` in seconds (≥ 1), regardless
of `-quota-exceeded-status` (that flag only governs usage-quota rejections). Here the body is the
OpenAI-style error envelope; `/v1/responses` uses the official Responses error envelope (see §2)
and `/v1/messages` uses the Anthropic `rate_limit_error` envelope, all also with `Retry-After`.
Messages are `Org rate limit exceeded (rpm|tpm)`, `User rate limit exceeded (rpm|tpm)`,
`Key rate limit exceeded (rpm|tpm)`,
`Key model rate limit exceeded (rpm|tpm)`, `Upstream model rate limit exceeded` and
`Max parallel requests exceeded`. No `X-RateLimit-*` headers are returned and no new webhook
event types are emitted.

Concurrency rejections (`Max parallel requests exceeded`) also return `429` with
`Retry-After: 1`.

An upstream whose bucket is full is skipped for the next candidate in the chain; when all are
full and no attempt was made the response is `429` (breaker-only skips keep `502`; once an attempt
occurred the existing failure semantics remain). For `background: true` Responses, the primary
upstream is reserved before the queued row is created (full → `429`, no row). `/v1/decisions`,
`/v1/systemone`, internal routing calls made by the `decision` and `llm` strategies, the MCP
plane and `GET /v1/models` are **not** rate limited.

#### Hierarchy budgets and rate limits

Usage quotas are enforced as a chain (Org → model daily → group ancestor chain → user/project →
key); the first exceeded level rejects the request (status from `-quota-exceeded-status`,
default `429`, with `Retry-After`):

1. **Org** — `settings.global_token_quota_rules` against site-wide usage.
2. **Model daily** — `ai_model.quota_day` for the routed upstream model.
3. **Group ancestor chain** — `user_groups.global_token_quota_rules` is evaluated along the active
   ancestor chain of the key's group snapshot (`api_keys.group_id`), from root to leaf; each
   layer is counted against that ancestor's whole subtree (the group plus all descendants,
   including soft-deleted descendants). Unconfigured layers and `"[]"` are skipped. Group rules
   are **added on top of** Org rules rather than replacing them. Each layer also applies the
   admin-set `shared_token_quota_cap` rules; `rpm_limit_cap` / `tpm_limit_cap` /
   `max_parallel_requests_cap` join the allocations in the non-zero minimum cap applied to the
   user bucket.
4. **User / Project** — `users.token_quota_rules` against usage summed over all keys owned by
   the user. Resolution falls back from personal rules to the first configured member default
   rule (`user_groups.token_quota_rules`) walking up the group ancestor chain, then to
   `settings.default_token_quota_rules`; `"[]"` stops the fallback with no limit. Rules parsed
   from each active ancestor's `member_token_quota_cap` are appended after the base rules.
5. **Key** — `api_keys.token_quota_rules`.

All budget rules use the site-wide metering unit `settings.quota_unit` (`token` = token
count, the effective default; `cost` = platform settlement-currency amount). Every rule write
(settings, groups including caps, users, projects, keys and import) must match the current
unit and is rejected with 400 otherwise — token rules are stored without `unit`, cost rules
must explicitly carry `"unit":"cost"` (omitting it counts as token and is rejected). The model
daily quota `ai_model.quota_day` is not part of this setting
and stays a token count. See §3.7 for startup resolution and the switching guard.

Every rule supports an optional integer `soft_limit` (`>= 0`; when `limit >= 0` it must be
strictly below `limit`; for `unit=cost` it is also capped at `9,223,372,036`). When an active
rule's window usage reaches `soft_limit` and the request otherwise passes every hard quota
check, the gateway emits a `quota.soft_exceeded` webhook event (deduplicated per `scope` +
`scope_id` + `rule_index` + `window_start`) and still forwards the request. The event carries
`scope` (`global` for Org, `group`, `user`, or `key`), `scope_id`, `rule_index`, `mode`, `unit`,
`used`, `soft_limit`, `limit`, `window_start`, optional `window_end`, and `api_key_id`.
`used` is a token count for token rules and platform-settlement nanos for cost rules. If any
hard quota rejects the request, `quota.exceeded` is emitted and no soft alerts are sent.
`settings.global_quota_scope` is retained for compatibility and no longer affects quota
enforcement.

### POST /v1/messages

Anthropic Messages ingress. Forward an Anthropic-format request to the upstream model bound to the presented key, preserving Anthropic semantics for Anthropic upstreams and translating for OpenAI-compatible ones. Streaming and non-streaming, text, images, and tool calls are supported.

**Authentication:** `x-api-key: sk-ag-…` (preferred) or `Authorization: Bearer sk-ag-…`. Authentication failures always use the Anthropic error envelope.

**Request fields**

The body is an Anthropic Messages object. The gateway validates and rewrites only the fields below.

| Field | Type | Required | Notes |
|-------|------|----------|-------|
| `model` | string | **yes** | Must be non-empty. Resolved against the key's bindings exactly as on `/v1/chat/completions`. |
| `max_tokens` | integer | **yes** | Must be an integer `> 0`. Truncated down to the key's `max_tokens` limit when that limit is `> 0`. |
| `stream` | bool | no | `true` selects Anthropic SSE streaming. |
| `messages` / `system` / `tools` / `tool_choice` / `thinking` / `stop_sequences` | — | no | See the two upstream paths below. |
| any other field | — | no | Preserved in passthrough; otherwise forwarded as far as the conversion allows. |

Validation order: `model` missing → `400 model is required`; `max_tokens` missing or `<= 0` → `400 max_tokens is required`.

**Upstream paths**

The gateway selects a forwarding protocol from the resolved upstream model's `protocol_types`: it prefers `anthropic-messages` for this ingress, otherwise it picks one in `openai-responses` > `anthropic-messages` > `openai-completions` order and translates. The table describes the behaviour of the selected protocol:

| Upstream | Behaviour |
|----------|-----------|
| `anthropic-messages` | **Native passthrough.** The inbound body is forwarded unchanged except that `model` is replaced with the resolved upstream ID and `max_tokens` is capped by the key limit. Anthropic-only fields such as `cache_control` are therefore preserved end to end. Upstream responses (JSON or SSE) are returned verbatim. |
| `openai-completions` (and any other type, including `openai-responses`) | **Translation.** The Anthropic request is converted to an OpenAI request (`system` → a system message, images → data URIs, `tool_use`/`tool_result` → `tool_calls`/`role=tool`, `tools`/`tool_choice`/`stop_sequences` mapped), and the OpenAI response or SSE stream is translated back into Anthropic format. |

Passthrough request headers: `x-api-key` (resolved upstream key), `anthropic-version` (inbound value, defaulting to `2023-06-01`), `anthropic-beta` (forwarded when present), plus any matched `custom_http_headers`.

Upstream timeouts: 5 minutes non-streaming, 30 minutes streaming.

**Streaming event sequence**

For the translation path, the SSE stream is a well-formed Anthropic event sequence:

```text
message_start → content_block_start → content_block_delta* → content_block_stop
             → (further blocks) → message_delta → message_stop
```

The passthrough path forwards the upstream's own Anthropic event stream unchanged. Either way, usage is recorded after the stream ends (input/cache counts come from `message_start.message.usage`, output from `message_delta.usage`).

**Response — non-streaming**

A `200` returns the Anthropic Messages response object (verbatim for passthrough; translated from the OpenAI response for the conversion path).

**Errors**

All errors use the Anthropic envelope:

```json
{
  "type": "error",
  "error": {"type": "invalid_request_error", "message": "max_tokens is required"}
}
```

| Status | `error.type` | Cause |
|--------|--------------|-------|
| 401 | `authentication_error` | Missing or invalid/disabled key. |
| 400 | `invalid_request_error` | Unreadable body, invalid JSON, missing `model`, or missing/zero `max_tokens`; `unknown model` / `model not allowed for this key` / `no available upstream model for this model` from model resolution; also a translation failure. |
| 413 | `invalid_request_error` | The request body exceeds the data-plane limit (default 200 MiB, `-max-request-body-mb`); rejected outright, never truncated. |
| 429 / 403 | `rate_limit_error` | Quota exceeded (same status as configured by `-quota-exceeded-status`); a `Retry-After` header is set. |
| 429 | `rate_limit_error` | Rate or concurrency limit exceeded; **always** `429` (unrelated to `-quota-exceeded-status`) with `Retry-After` (seconds, ≥ 1). See "429 rate limiting" below. |
| 500 | `api_error` | Internal error, or streaming not supported by the server. |
| 502 | `api_error` | Could not connect to the upstream, or the upstream response could not be translated. |

#### 429 rate limiting

The same 60 s fixed-window limiter as `/v1/chat/completions` applies (see its "429 rate limiting"
note): independent Org, effective User/Project and Key RPM/TPM buckets (group caps are inherited
along the active group tree as member default caps), key × downstream service model, and the
selected upstream provider model — with `0` = unlimited — plus `max_parallel_requests`
concurrency caps at the Org, effective user/project, and key levels.
Rate and concurrency limiting is **always** `429` with `Retry-After` (seconds, ≥ 1; `1` for
concurrency rejections), unrelated to `-quota-exceeded-status`; on this ingress the body is the
Anthropic `{"type": "error", "error": {"type": "rate_limit_error", "message": "…"}}` envelope,
while chat uses the OpenAI-style error body and `/v1/responses` the official Responses error
envelope. The messages include `Org rate limit exceeded (rpm|tpm)`,
`User rate limit exceeded (rpm|tpm)`,
`Key rate limit exceeded (rpm|tpm)`, `Key model rate limit exceeded (rpm|tpm)`,
`Upstream model rate limit exceeded` and `Max parallel requests exceeded`. No `X-RateLimit-*`
headers, no new webhook events.

An upstream whose bucket is full is skipped for the next candidate; all full with no attempt →
`429` (breaker-only skips keep `502`). `/v1/embeddings`, `/v1/images/generations` and `/v1/rerank` use the same buckets (the Org, effective user/project and key tiers, key ×
service model, upstream model, and the concurrency caps). `/v1/decisions`, `/v1/systemone`, internal routing calls made by
the `decision` and `llm` strategies, the MCP plane and `GET /v1/models` are **not** rate limited.

**Known limitations**

- The translation path (OpenAI-compatible upstream) is **lossy** for fields that have no OpenAI equivalent — `cache_control` in particular is dropped. Use an `anthropic-messages` upstream when cache-control breakpoints matter.
- Unknown request fields are ignored rather than rejected (forward compatible).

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

`mode` is derived from the protocol family of the service model's candidate upstreams with a fixed priority **image > embedding > rerank > decisions > chat**: any candidate in the image family (`openai-images`) → `"image"`; otherwise any candidate in the embedding family (`openai-embeddings`) → `"embedding"`; otherwise any candidate in the rerank family (`cohere-rerank`) → `"rerank"`; otherwise any candidate in the decision family (`openai-decisions` / `systemone`) → `"decisions"`; otherwise (including no candidate edges) → `"chat"`. Downstream rows do not store an upstream protocol; `mode` is computed per request from the `ai_model_targets` edges. Mixed-family candidates are not committed in this release: attach only candidates of one protocol family to a service model.

List the models available to the presented key, in OpenAI list format.

**Authentication:** `Authorization: Bearer sk-ag-…`

**Response**

| Field | Type | Notes |
|-------|------|-------|
| `object` | string | Always `"list"`. |
| `data[].id` | string | The **canonical `name` of a downstream service model**, or one of its global aliases (each alias is a separate entry whose `id` is the alias). The `id` can be sent as `model` directly. |
| `data[].object` | string | Always `"model"`. |
| `data[].created` | integer | Unix seconds at request time (not a stored timestamp). |
| `data[].owned_by` | string | Always `"aigate"`. |
| `data[].context_window` | integer \| null | Context window in tokens, so a downstream agent can budget its prompt. `null` when not configured. |
| `data[].max_output_tokens` | integer \| null | Largest output the model can produce. `null` when not configured. Must never be confused with the key's `max_tokens` limit, which is a gateway-side cap. |
| `data[].supports_image` | bool | Whether the model accepts image input. `false` when not configured. |
| `data[].effort_levels` | string[] \| null | Accepted `reasoning_effort` values, ascending (`none`, `minimal`, `low`, `medium`, `high`, `xhigh`, `max`). `null` when not configured. |
| `data[].name` | string | Display name (`model_name`); falls back to `id`. |
| `data[].display_name` | string | Same value as `name`; the alias read by Claude Code gateway discovery. |
| `data[].context_length` | integer | Same value as `context_window`; omitted when unconfigured. |
| `data[].max_input_tokens` | integer | Derived input ceiling: `context_window - max_output_tokens`, or `context_window` when the output limit is absent. Omitted when the subtraction is `<= 0` or nothing is configured. This is a **derived** value, not a pass-through of an upstream number. |
| `data[].input` / `data[].input_modalities` | string[] | `["text","image"]` when `supports_image`, otherwise `["text"]`. |
| `data[].output_modalities` | string[] | Always `["text"]`. |
| `data[].mode` | string | Derived from candidate upstream protocol families with priority image > embedding > rerank > decisions > chat: `"image"`, `"embedding"`, `"rerank"`, `"decisions"`, or `"chat"` (default, including no candidates). |
| `data[].effort.supported_levels` | string[] | `effort_levels` without `none`; omitted when unconfigured or when only `none` was configured (nothing left to advertise). |
| `data[].supported_reasoning_levels` / `data[].reasoning.supported_efforts` | string[] | `effort_levels` without `minimal` (`none` stays as the off switch); omitted when unconfigured or when filtering leaves no level. |

Only the key's bound **enabled** downstream service models are returned; each appears once under
its canonical `name`, plus one separate entry per global alias (`id` = alias, same capability fields
and `mode` as the canonical entry). There is no synthetic `auto` item. A key holding the wildcard binding
(`service_model_id: 0`) lists every enabled downstream service model, including ones added later.

**Fetching from an upstream whose `max_input_tokens` is a true input ceiling**: that
number is treated as the context window, so the downstream `max_input_tokens` is that
value minus the model's output limit. `POST /admin/provider-models/discover` returns exactly what the
upstream declared, so review `model_info` before saving if the upstream's own numbers are an
input ceiling rather than a total capacity.

The alias fields are projections of the same four capability declarations. Fields derivable from
identity or gateway behaviour (`name`, `display_name`, `input`, `input_modalities`,
`output_modalities`, `mode`) are present on every row; capability-derived fields
(`context_length`, `max_input_tokens`, `effort`, `supported_reasoning_levels`, `reasoning`) are
**omitted** when their truth is unconfigured or when filtering leaves no value to advertise — they
never appear as `null`, empty arrays or empty objects. `context_window` is the **input plus output** token capacity ([DeepSeek's definition](https://api-docs.deepseek.com/zh-cn/api/list-models.md)),
and `context_length` is the same number. The `auto` pseudo-model keeps its minimal four-field
shape. No `default_level` / `default_effort` is advertised because the gateway has no such truth.

The four capability fields are **declarations only**: they are set on the model in the admin
plane and passed through verbatim so downstream agents can size their requests. The gateway
does not enforce them — it does not reject long prompts, image input or an unlisted
`reasoning_effort`. Output length is still capped solely by the key's `max_tokens`.

`output_modalities` stays `["text"]` — it is not derived from `mode: image` in this release:
`mode` is what distinguishes an image model, and `output_modalities` remains the downstream
alias's outward promise (independent of which upstream the request is finally routed to).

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
      "owned_by": "aigate",
      "context_window": 200000,
      "max_output_tokens": 128000,
      "supports_image": true,
      "effort_levels": ["low", "medium", "high"]
    }
  ]
}
```

**Errors**

| Status | `message` |
|--------|-----------|
| 401 | `missing API key` / `invalid API key` |
| 500 | `internal server error` |

### POST /v1/responses

OpenAI Responses API ingress. Forwards a Responses request to the upstream model bound to the
presented key: native passthrough for `openai-responses` upstreams, translation through chat
completions for `openai-completions` / `anthropic-messages` upstreams. Streaming and
non-streaming, text, images and function tool calls are supported, along with the four stateful
options `store`, `previous_response_id`, `conversation` and `background`.

**Authentication:** `Authorization: Bearer sk-ag-…`. Gateway-raised errors use the official OpenAI
Error schema (`message`, `type`, `param`, `code`; `param` and `code` are nullable strings) — **not**
the Anthropic envelope. Upstream non-2xx bodies are passed through verbatim.

> ⚠️ **Privacy warning 1: `store` defaults to `true` — omitting it still persists.**
>
> Under OpenAI semantics the default value of `store` is `true`. So **when the client sends no
> `store` field at all, the gateway still writes this turn's conversation content to the database**,
> retained for 7 days by default (`-response-retention-days`). This is the opposite of the intuition
> that nothing is saved unless explicitly requested.
>
> | Goal | How |
> |------|-----|
> | Do not persist this turn | Send `"store": false` **explicitly**. |
> | Forbid persistence site-wide | Start with `-allow-response-storage=false` (or `AIGATE_ALLOW_RESPONSE_STORAGE=false`): every request is treated as `store:false` and all stateful features are unavailable. |
> | Shorten retention | `-response-retention-days` (default `7`, `0` = keep forever). |
>
> With storage disabled site-wide, an **explicit** `"store": true` returns `400 response storage is
> disabled on this gateway` — the gateway rejects it outright instead of silently rewriting it to
> `store:false`, which would leave you believing the data was saved when it was not.

> ⚠️ **Privacy warning 2: `store: false` ≠ "does not read the database".**
>
> Whenever a request carries `previous_response_id` or `conversation`, the gateway **still reads**
> the parent row's history and prepends it to this request's `input` before sending it upstream.
> `store: false` only means "**this turn's result is not written to storage**". It is **not** a
> privacy switch: the previous turn's content is still read out and sent to the upstream provider.
>
> To touch no history at all, send neither `previous_response_id` nor `conversation`, and pass
> `"store": false` explicitly.

**Request fields**

The request body is an OpenAI Responses object. The gateway only reads and rewrites the fields
below; every other field is forwarded verbatim on the passthrough path.

| Field | Type | Required | Notes |
|-------|------|----------|-------|
| `model` | string | no | Target model. Resolution rules are identical to `/v1/chat/completions` (downstream service model `name_key` or global alias; `model is required` / `unknown model` / `model not allowed for this key` / `no available upstream model for this model`). |
| `input` | string \| array | **yes** | A string, or an array of input items. On the translation path, producing no chat message at all yields `400 invalid input`. |
| `instructions` | string | no | System prompt. Mapped to a system message on the translation path; **not** written into the conversation history snapshot (so a later turn does not re-inject it). |
| `stream` | bool | no | `true` selects SSE streaming. |
| `max_output_tokens` | integer | no | Capped by the key's `max_tokens` limit when that limit is `> 0`. |
| `tools` | array | no | Responses flat tool array; a non-array yields `400 invalid tools`. |
| `tool_choice` / `text` / any other field | — | no | Forwarded verbatim on the passthrough path; forwarded as far as it maps on the translation path. |
| `reasoning` | object | no | Accepted; the gateway does not implement reasoning summaries or encrypted reasoning itself. `reasoning.effort` is still honoured (`compat_options.default_reasoning_effort` fill and the `messages` route's thinking mapping), and the object is forwarded unchanged on the passthrough path. |
| `include` | array | no | Accepted and ignored by the gateway (forwarded unchanged on the passthrough path). |
| `store` | bool | no | **Defaults to `true`** (i.e. persisted by default — see warning 1). A non-boolean yields `400 invalid store`. |
| `previous_response_id` | string | no | Continue from the given turn (see warning 2). |
| `conversation` | string \| `{"id": "…"}` | no | Continue from the newest completed row in the conversation (see warning 2). |
| `background` | bool | no | `true` runs the request asynchronously (see "Background execution" below). |

**Stateful rules**

| Case | Behaviour |
|------|-----------|
| `previous_response_id` and `conversation` both present | `400 previous_response_id and conversation are mutually exclusive`. |
| `previous_response_id` names a row that is missing, **owned by another user**, or already pruned | `404 previous response not found`. All three cases share the **same code and wording**, leaving no gap for enumerating another user's response IDs. |
| `conversation` names a conversation with no usable row | Treated as a new conversation (no error). |
| The newest row in a conversation is `DELETE`d | That `conversation` falls back to the previous row; with no earlier row it is treated as a new conversation. |
| The parent row's `items` snapshot is corrupt | Degraded to "no history" (the request does not fail). |
| Site `-allow-response-storage=false` plus any stateful field | `400`: `previous_response_id`/`conversation` report `response storage is disabled on this gateway, previous_response_id and conversation are unavailable`; `background:true` reports `response storage is disabled on this gateway, background is unavailable`. |

The history used for continuation is a **cumulative snapshot**: each row's snapshot = the previous
history + this turn's `input` + this turn's output items, **excluding** `instructions`. Another
data-plane key belonging to the same user may continue that user's rows (ownership is checked per
user, not per key).

> ⚠️ **All data-plane keys of the same user share one conversation space.**
> Ownership is checked per **user**, not per key — that way rotating a key does not orphan existing
> conversations. The trade-off: if you issue several keys for one user to serve **different
> downstream applications**, application B can read application A's full conversation history if it
> obtains A's `previous_response_id`. `conversation` deserves extra care: its ID is an arbitrary
> client-supplied string, so the same name refers to the same history for that user.
> **To isolate applications, give each one its own user** rather than relying on separate keys.

**Upstream paths**

The gateway selects a forwarding protocol from the resolved upstream model's `protocol_types`: it prefers `openai-responses` for this ingress, otherwise it picks one in `openai-responses` > `anthropic-messages` > `openai-completions` order and translates. The table describes the behaviour of the selected protocol:

| Upstream | Behaviour |
|----------|-----------|
| `openai-responses` | **Passthrough.** The request body is forwarded verbatim (only `model` is replaced with the upstream ID and `store:false` is **forced**) to `<url>/responses`. The upstream response and every official SSE event are normalized to this gateway's view (see "Passthrough normalization" below); unknown extension event frames are relayed byte-for-byte. |
| `openai-completions` / `anthropic-messages` | **Translation.** The Responses request is converted to an OpenAI chat request (`instructions`/system → system message, input items → messages, `max_output_tokens` → `max_tokens`, `text.format` → `response_format` with a `json_schema` format wrapped under `response_format.json_schema`, flat `tools` → nested `tools`), and the chat response or SSE deltas are translated back into a Responses response / event sequence. |

Both paths **force the upstream `store: false`** — the gateway never duplicates your data into the
upstream vendor's storage. Upstream timeouts are the same on both: 5 minutes non-streaming,
30 minutes streaming.

**Response — non-streaming**

`200` returns a Responses response object. `id` is always a gateway-generated `resp_` + 32 hex
digits, never a passthrough of the upstream ID; the upstream ID is not recorded or exposed.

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
  "metadata": {},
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

The response always carries the required `Response` fields; `usage` is `null` until a terminal
state. Request echo fields (`instructions`, `tools`, `tool_choice`, `temperature`, `top_p`,
`parallel_tool_calls`, `metadata`, `previous_response_id`) come from the HTTP request, with official
defaults when absent (`null`, `[]`, `"auto"`, `1`, `1`, `true`, `{}`, `null`). `usage` details always
include `cached_tokens`, `cache_write_tokens` and `reasoning_tokens`; missing or invalid counts are
reported as 0. Message item IDs are derived from the response ID (`<response id>_msg`), and text
parts carry `annotations` and `logprobs` arrays.

`status` values: `queued`, `in_progress`, `completed`, `incomplete`, `failed`, `cancelled`.
An upstream `finish_reason=length` (or a content filter / refusal stop) yields `incomplete` with
`incomplete_details.reason` — truncation is reported explicitly, never silently treated as success.
`failed` carries an `error` object (`message`, `type`, plus nullable `code` and `param`); a
background failure uses `type: "background_error"`;
common `message` values include `failed to connect to LLM backend`,
`upstream returned status <code>`, `invalid upstream response` and `internal server error`.

**Response — streaming (`stream: true`)**

`Content-Type: text/event-stream` with `Cache-Control: no-cache` and `X-Accel-Buffering: no`. The
translation path's event order is:

```text
response.created → response.in_progress
  → response.output_item.added → response.content_part.added
  → response.output_text.delta* → response.output_text.done
  → response.content_part.done → response.output_item.done
  → response.completed (or response.incomplete / response.failed)
```

When the chat upstream streams tool calls, each one becomes its own `function_call` item:

```text
response.output_item.added
  → response.function_call_arguments.delta* → response.function_call_arguments.done
  → response.output_item.done
```

`message` and `function_call` items do not share `output_index`. If the upstream fails mid-stream,
the gateway emits `event: error` followed by a terminal event — a truncated stream is never reported
as `status: "completed"`.

Every emitted official SSE event carries a `sequence_number`, starting at 0 and increasing by 1
per event; passthrough extension frames are relayed verbatim (see below).
`response.output_text.delta` and `response.output_text.done` carry `logprobs` (an array; empty when
the upstream provides none). On the conversion paths, terminal-event semantics are:

- `response.completed` — normal end of the stream.
- `response.incomplete` — the upstream stopped early: a length stop (`finish_reason=length`, or the
  `messages` route's `max_tokens` / `model_context_window_exceeded`) maps to
  `incomplete_details.reason: "max_output_tokens"`; a content filter or the `messages` route's
  `refusal` maps to `"content_filter"`.
- `response.failed` — the upstream returned an `error` event or the stream was cut off. An `error`
  event is not terminal; the gateway follows it with `response.failed`, whose `response.error`
  carries the failure (`code` included when available, e.g. `context_length_exceeded` for an
  upstream context-length `400` on the `messages` route).

**Passthrough normalization**

On the `openai-responses` path, both the synchronous JSON response and every official event in the
SSE stream (payloads whose `type` is `error` or starts with `response.`) are normalized:

- Gateway identity fields `id`, `model`, `store` and `created_at` always take this request's values
  (including in `response.created`), so the upstream ID is never exposed.
- Request echo fields `instructions`, `tools`, `tool_choice`, `temperature`, `top_p`,
  `parallel_tool_calls`, `metadata` and `previous_response_id` always take the values received by
  the gateway; missing fields are filled with the defaults and conflicting upstream values are
  overridden.
- Upstream business results (`status`, `usage`, `output`, ...) are preserved; missing required
  fields are filled, existing values are not rewritten, and unknown extension fields are kept.
- The gateway assigns `sequence_number` itself from 0; upstream sequence numbers are ignored.
  Non-JSON frames, comment frames and non-official extension events (any type other than `error`
  or `response.*`) are relayed byte-for-byte and do not consume a sequence number.
- Upstream terminal events are relayed as-is (after normalization); the gateway does not invent
  terminal events for a passthrough stream. Usage is recorded after the stream ends.

**Model compatibility options (`compat_options`)**

A model's `compat_options` (see §3.1 `POST /admin/provider-models`) adapts `/v1/responses` traffic to its upstream. All fields are optional; an empty object means "no adaptation" and keeps the behaviour described above.

| Field | Type | Effect |
|-------|------|--------|
| `default_max_output_tokens` | integer | Filled in when the client sends no `max_output_tokens` (Anthropic otherwise defaults to 4096 and long agent turns end as `incomplete`). |
| `max_output_tokens_limit` | integer | Model-level cap on `max_output_tokens`; the key's `max_tokens` still applies and the stricter value wins. |
| `default_reasoning_effort` | string | Filled in when the client sends no `reasoning.effort` (`none`, `minimal`, `low`, `medium`, `high`, `xhigh`, `max`). |
| `upstream_headers` | object | Fixed headers sent on every upstream call (e.g. `anthropic-beta`); they win over passthrough `custom_http_headers`. Authentication and transport headers are rejected. At most 32 entries. |
| `responses_route` | string | `anthropic-messages` models only: `chat` (default) translates through chat completions; `messages` translates Responses ⇄ Anthropic Messages directly — see below. |
| `anthropic_thinking` | object | `messages` route: the `thinking` object sent upstream as-is (e.g. `{"type":"adaptive"}`). With `type: adaptive`, `reasoning.effort` maps to `output_config.effort`. When unset, a `reasoning.effort` yields `{"type":"enabled","budget_tokens":N}`. |
| `reasoning_history` | string | `openai-responses` models: which history `reasoning` items are forwarded — `keep` (default), `openai_only` (drop plain-text reasoning and non-OpenAI ciphertext, e.g. after switching from another model mid-session) or `drop`. |
| `strip_images` | bool | Replace input images with a short text note (upstreams that reject or silently ignore images). |
| `repair_history` | bool | `openai-responses` models: repair history before passthrough — drop item ids in foreign formats or with a prefix that does not match the item type (strict upstreams reject them after a mid-session model switch), repair or drop malformed tool arguments, rename duplicate `call_id`s, drop `__unknown_tool__` placeholder calls and unwrap serialized `[{type=text, text=…}]` assistant text. The `messages` route always applies these repairs and also drops unpaired calls/results. |
| `max_retries` | integer | Every data-plane route: retries (0–5, backoff 1 s then 3 s) on connection errors, `429`, `5xx` and `529` **before any byte reaches the client**. Request bodies are replayed; abandoned response bodies are drained and closed. `4xx` is never retried. |
| `stream_idle_timeout_seconds` | integer | `messages` route: longest silence between upstream SSE events (0–3600, `0` = unlimited); on timeout the stream ends with `response.failed`. |
| `fallback` | string | `off` (default) or `on`. When `on`, a request that still fails after `max_retries` is retried against the next candidate in the **same downstream service model's candidate set** (ordered by `(priority, upstream_id)`, excluding the one already tried), the candidate set being the downstream service model's enabled target edges. Only happens **before the first byte is written**; `4xx` never falls back; a target whose `context_window` cannot hold the same history is skipped. The upstream actually used is in the `X-AIGate-Fallback-Model` response header, and `X-AIGate-Routed-Model` is updated to it. |
| `breaker_threshold` | integer | Open a per-model circuit breaker after this many consecutive availability failures **within a 60 s window** (0–100, `0` = disabled). While open, the model is skipped entirely — including as a fallback target. The counter is cleared by a success, by a failure more than 60 s after the previous one, and by the cooldown elapsing (so a model that fails twice a day is never tripped, and an upstream that stays down still gets a probe after its cooldown). |
| `breaker_cooldown_seconds` | integer | How long the breaker stays open (0–3600, default 30 when `breaker_threshold` is set). Requires `breaker_threshold`. |
| `drop_tool_fields` | object | `openai-responses` models: before passthrough, delete fields from tool definitions by tool `type` (tools nested in a `namespace` are included). Keys are tool types, values are field-name arrays (1–32 each, at most 32 types; `type` cannot be dropped). Clients often add newer protocol fields to hosted tools, and upstreams that validate the tool schema strictly reject the whole request with `unknown field` — e.g. HaiHub DeepSeek and Codex's `web_search.search_content_types`: `{"web_search":["search_content_types"]}`. |

The `messages` route keeps what the chat translation loses: `instructions` and leading `system` / `developer` messages become `system`; thinking blocks are returned as `reasoning` items whose `encrypted_content` (prefix `aigate-anthropic-thinking-v1:`) replays the signed block on the next turn; `custom` tools (e.g. Codex `apply_patch`) are projected to a single `input` string parameter and returned as `custom_tool_call`; `namespace` tools are flattened; hosted tools are dropped; images inside tool results move to their own user message. Inline (base64) images bound for an Anthropic upstream are normalized first: WebP is re-encoded as PNG (Anthropic intermittently rejects some WebP files — large, lossless or ICC-tagged — with `400 Could not process image`, and an image left in history then fails every later turn), and images over 8000 px or 5 MB are scaled down. Images that cannot be decoded, and GIFs, are forwarded unchanged. History is repaired before conversion (non-object arguments, duplicate `call_id`s and unpaired calls/results). If the upstream rejects a replayed thinking signature with `400`, the request is retried once without history thinking. A context-length `400` on a streaming request ends as `response.failed` with `code: context_length_exceeded`, so Codex compacts the history and retries. On every route, reasoning items produced by the `messages` route are dropped before an `openai-responses` passthrough.


**Background execution (`background: true`)**

1. The gateway first completes authentication, model resolution and quota checks — **a rejected
   request never leaves a row behind**; it then inserts a row with `status: queued` and **returns
   that object immediately** (HTTP `200`).
2. The background task advances the status to `in_progress` and finally settles on `completed` /
   `failed` (or `cancelled` after a cancel).
3. The client polls `GET /v1/responses/{id}`. The `POST` reply and the `GET` before the background
   write-back are **the same row, byte-for-byte identical**.
4. Total task time is bounded by `-response-background-timeout` (default `30m`).

`background: true` requires persistence (the result needs somewhere to live): `store` is always
`true`, and an explicit `store: false` returns `400 background requires store to be true` (a
self-contradiction in the parameters, checked before the site switch).

A process restart can leave in-flight rows nobody will ever advance: after startup the gateway
marks `queued` / `in_progress` rows older than the background timeout as `failed` every minute,
with `error.message` set to `interrupted by restart`. In a multi-instance deployment the background
task runs on **the instance that received the request** and is not migrated; the status lives in the
database, so polling another instance still observes the correct status.

**Errors**

| Status | `message` | Cause |
|--------|-----------|-------|
| 401 | `missing API key` / `invalid API key` | No `Authorization` header vs malformed, unknown or disabled. |
| 400 | `failed to read request body` | The request body could not be read. |
| 413 | `request body too large` | Body exceeds the data-plane limit (default 200 MiB, `-max-request-body-mb`); rejected outright, never truncated. |
| 400 | `invalid json body` | The body is not a JSON object. |
| 400 | `invalid input` / `invalid tools` | `input` produced no message / `tools` is not an array (translation path). |
| 400 | `invalid store` / `invalid background` | A field that must be boolean is not. |
| 400 | `previous_response_id and conversation are mutually exclusive` | Both continuation fields present. |
| 404 | `previous response not found` | Parent row missing, owned by another user, or pruned. |
| 400 | `background requires store to be true` | `background:true` conflicts with an explicit `store:false`. |
| 400 | `response storage is disabled on this gateway` | Storage disabled site-wide but the client explicitly asked for `store:true`. |
| 400 | `response storage is disabled on this gateway, previous_response_id and conversation are unavailable` | Storage disabled site-wide but a continuation field was sent. |
| 400 | `response storage is disabled on this gateway, background is unavailable` | Storage disabled site-wide but `background:true` was requested. |
| 400 | `model is required` / `unknown model` / `model not allowed for this key` / `no available upstream model for this model` | Model resolution failed (same rules as `/v1/chat/completions`). |
| 429 / 403 | The same quota messages as `/v1/chat/completions` | Quota check rejected the request; the status comes from `-quota-exceeded-status`, with `Retry-After`. |
| 429 | `Org rate limit exceeded (rpm\|tpm)` / `User rate limit exceeded (rpm\|tpm)` / `Key rate limit exceeded (rpm\|tpm)` / `Key model rate limit exceeded (rpm\|tpm)` / `Upstream model rate limit exceeded` / `Max parallel requests exceeded` | Rate or concurrency limit exceeded; **always** `429` (unrelated to `-quota-exceeded-status`) with `Retry-After` (seconds, ≥ 1). See "429 rate limiting" below. |
| 500 | `internal server error` | Internal error (including entropy failure while generating a `resp_` ID). |
| 502 | `failed to connect to LLM backend` / `invalid upstream response` | Cannot reach the upstream / the upstream response cannot be parsed. |

#### 429 rate limiting

The same 60 s fixed-window limiter as `/v1/chat/completions` applies (see its "429 rate limiting"
note): independent Org, effective User/Project and Key RPM/TPM buckets (group caps are inherited
along the active group tree as member default caps), key × downstream service model, and the
selected upstream provider model — with `0` = unlimited — plus `max_parallel_requests`
concurrency caps at the Org, effective user/project, and key levels.
Rate and concurrency limiting is **always** `429` with `Retry-After` (seconds, ≥ 1; `1` for
concurrency rejections), unrelated to `-quota-exceeded-status`; the body is the Responses error
envelope (see §2), while chat keeps the OpenAI-style error envelope and `/v1/messages` uses the
Anthropic `rate_limit_error` envelope. The messages include `Org rate limit exceeded (rpm|tpm)`,
`User rate limit exceeded (rpm|tpm)`,
`Key rate limit exceeded (rpm|tpm)`, `Key model rate limit exceeded (rpm|tpm)`,
`Upstream model rate limit exceeded` and `Max parallel requests exceeded`. No `X-RateLimit-*`
headers, no new webhook events.

An upstream whose bucket is full is skipped for the next candidate; all full with no attempt →
`429` (breaker-only skips keep `502`). `background: true` reserves the primary upstream before
creating the queued row (full → `429`, no row), and its concurrency slot is released when the
background job settles. `/v1/embeddings`, `/v1/images/generations` and `/v1/rerank` use the same
buckets (the Org, effective user/project and key tiers, key × service model, upstream model,
and the concurrency caps). `/v1/decisions`, `/v1/systemone`, internal routing
calls made by the `decision` and `llm` strategies, the MCP plane and `GET /v1/models` are **not**
rate limited.

**Unsupported capabilities**

- **Built-in tools** (`web_search`, `file_search`, `code_interpreter`, …): they have no counterpart
  on the translation path and are **dropped**. `function` tools are mapped as-is; `namespace`
  tools (e.g. Codex MCP servers) are flattened to `namespace__name`; `custom` tools (e.g. Codex
  `apply_patch`) are projected to a function with a single `input` string parameter. Tool calls
  come back as `function_call` (with `namespace` when the tool had one) or `custom_tool_call`,
  and history calls of either kind are replayed under the same flattened names. Tools added
  mid-session through `additional_tools` input items are declared as well.
- **Responses-only structures**: `reasoning` items, `encrypted_content`, built-in tool outputs and
  `annotations` are **lossy** (dropped) on the translation path. Use an `openai-responses` upstream
  when these must survive end to end.
- **Non-function tools and upstream-side `store`**: the upstream `store` is always forced to
  `false`; the gateway does not let the upstream persist on your behalf.
- Unknown request fields are forwarded verbatim on the passthrough path and ignored rather than
  rejected on the translation path (forward compatibility).

**Request example — stateless (explicitly not persisted)**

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

**Request example — stateful continuation**

```bash
# Turn 1: store defaults to true, so this turn IS persisted
curl http://127.0.0.1:8080/v1/responses \
  -H "Authorization: Bearer <SK_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"model": "glm-5.1", "input": "hello"}'
# → {"id": "resp_0f3a…", "status": "completed", …}

# Turn 2: continue from the previous turn
curl http://127.0.0.1:8080/v1/responses \
  -H "Authorization: Bearer <SK_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "glm-5.1",
    "input": "say it again",
    "previous_response_id": "resp_0f3a…"
  }'
```

### GET /v1/responses/{id}

Reads one stored response. The returned object has the same shape as the `POST /v1/responses`
reply.

**Authentication:** `Authorization: Bearer sk-ag-…`

**Response:** `200` returns that row's response object — a `status: queued` object while the
background task has not written back yet, and the terminal object (`completed` / `incomplete` /
`failed` / `cancelled`) afterwards.

```bash
curl http://127.0.0.1:8080/v1/responses/resp_0f3a… \
  -H "Authorization: Bearer <SK_TOKEN>"
```

**Errors**

| Status | `message` |
|--------|-----------|
| 401 | `missing API key` / `invalid API key` |
| 404 | `previous response not found` (missing / owned by another user / pruned — same code and wording) |
| 500 | `internal server error` |

### DELETE /v1/responses/{id}

Deletes a finished response. **Only terminal** rows (`completed` / `failed` / `incomplete` /
`cancelled`) may be deleted; an in-flight row must be `cancel`led first.

**Authentication:** `Authorization: Bearer sk-ag-…`

**Response:** `200`

```json
{"id": "resp_0f3a…", "object": "response.deleted", "deleted": true}
```

Deleting the newest row of a conversation makes that `conversation` fall back to the previous row;
with no earlier row it is treated as a new conversation. After deletion the ID can no longer be used
as a `previous_response_id` (it returns 404).

**Errors**

| Status | `message` | Cause |
|--------|-----------|-------|
| 401 | `missing API key` / `invalid API key` | — |
| 404 | `previous response not found` | Missing / owned by another user / pruned. |
| 400 | `response is still running, cancel it before deleting` | The row is still `queued` / `in_progress`. |
| 500 | `internal server error` | — |

### POST /v1/responses/{id}/cancel

Cancels an in-flight (`queued` / `in_progress`) response: the status becomes `cancelled` and its
in-progress **upstream request is interrupted** (so compute and quota are not burned until the
background timeout).

**Authentication:** `Authorization: Bearer sk-ag-…`

**Response:** `200` returns the cancelled response object (`status: "cancelled"`).

**A terminal row cannot be cancelled** and returns `400`, whose body is the error envelope **plus
the current response object** — the client gets the result or the failure reason without issuing
another GET:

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

When a cancel races a completion, **whichever arrives first wins**: if the terminal status is
already written, the cancel simply returns that terminal status.

**Errors**

| Status | `message` | Cause |
|--------|-----------|-------|
| 401 | `missing API key` / `invalid API key` | — |
| 404 | `previous response not found` | Missing / owned by another user / pruned. |
| 400 | `response already finished and cannot be cancelled` | The row is terminal (the body also carries a `response` field). |
| 500 | `internal server error` | — |

### POST /v1/embeddings (embedding models)

Forward an OpenAI-compatible embeddings request (`input` string or array, optional `dimensions` / `encoding_format`) to an upstream whose `protocol_types` contains `openai-embeddings`. The endpoint resolves the downstream service model exactly like `/v1/chat/completions` (model binding, quota, routing strategy, candidates), then forwards to `<url>/embeddings` with only the body's `model` replaced by the resolved upstream `model_id`.

- **Protocol guard**: only `openai-embeddings` models are accepted; a chat or decision model resolves to `400 no available upstream model for this model` (its protocol family is filtered out of the embedding ingress's candidates) and never reaches an upstream.
- **Response**: `Content-Type: application/json`, upstream status code relayed. Only 2xx bodies have the top-level `model` field rewritten to the downstream service model name; non-2xx upstream error bodies are passed through byte-for-byte. Streaming is not supported.
- **Rate limit, circuit breaker and fallback**: the same 60 s window buckets as `/v1/chat/completions` (the Org, effective user/project and key tiers — group caps inherit along the group tree — key × service model, upstream model, and the concurrency caps) apply; an embedding request has no output tokens, so the TPM reservation is the estimated input size only (no default output reserve). Fallback candidates are limited to the embedding protocol family.
- **Billing**: embedding models default to `billing_mode: input_only`; for a 200 response usage rows record `completion_tokens = 0` and `total_tokens = prompt_tokens`, while the response body keeps the upstream `usage` verbatim. If the upstream omits `usage`, the provider estimates it from the input text.

```bash
curl http://127.0.0.1:8080/v1/embeddings \
  -H "Authorization: Bearer sk-ag-your-data-plane-key" \
  -H "Content-Type: application/json" \
  -d '{"model":"text-embedding-3-small","input":"hello world"}'
```

### POST /v1/images/generations (image models)

Forward an OpenAI-compatible images request (`prompt` required; `size`, `quality`, `n`, `response_format`, etc. are forwarded as the upstream expects) to an upstream whose `protocol_types` contains `openai-images`. The endpoint resolves the downstream service model exactly like `/v1/chat/completions` (model binding, quota, routing strategy, candidates), then posts to `<url>/images/generations` with only the top-level `model` replaced by the resolved upstream `model_id`.

- **Acceptance baseline**: this protocol only guarantees the `POST {base}/images/generations` path, the auth/custom headers and byte-for-byte response pass-through — it does not commit to any particular upstream shape (gpt-image family vs dall-e-2/3). There is no shape normalisation: `size` / `quality` / `output_format` / `response_format` are not validated and no `url` ↔ `b64_json` conversion is done; fill parameters according to the upstream's native semantics. The upstream `url` is registered **with `/v1`** (same convention as `openai-embeddings`, see §9 "Upstream URL joining").
- **Protocol guard**: only `openai-images` models are accepted; a chat, decision or embedding model resolves to `400 no available upstream model for this model` (its protocol family is filtered out of the image ingress's candidates) and never reaches an upstream. The existing non-chat short-circuit in `strategy_decision.go` (a request with no messages) also applies to image requests, so no decision call is made.
- **Response**: `Content-Type: application/json`, upstream status code relayed, **response body written back byte-for-byte** (no `model` echo, no `data[].b64_json` re-encoding, no `sanitizeUsage`); non-2xx upstream error bodies pass through as-is. Streaming is not supported; `/v1/images/edits` and `/v1/images/variations` are not exposed, and there is no unversioned alias.
- **Rate limit, circuit breaker and fallback**: the same 60 s window buckets as `/v1/chat/completions` (the Org, effective user/project and key tiers — group caps inherit along the group tree — key × service model, upstream model, and the concurrency caps) apply; an image request has no output tokens, so the TPM reservation is the estimated input size only (UTF-8 chars of `prompt` / 4, rounded up, at least 1; no default output reserve). Fallback candidates are limited to the `openai-images` protocol family.
- **Billing**: image models default to `billing_mode: input_only`; for a 200 response usage rows record `completion_tokens = 0` and `total_tokens = prompt_tokens`. Upstream `usage.input_tokens` maps to `prompt_tokens`; `output_tokens` / `total_tokens` are dropped; `usage.cost` keeps priority when present (upstream-reported cost). If the upstream omits `usage` (or returns only non-token fields), the provider estimates it from `prompt`.
- **Large responses**: the upstream response goes through `ReadUpstreamBody` with a **64 MiB** cap; over the cap returns an explicit error rather than silent truncation (multi-image base64 can reach it). The `url` or `b64_json` carrier is decided by the upstream: the gateway performs no URL proxying, no persistence, no URL renewal and no format conversion. Signed URLs expire on the upstream's schedule, and a returned URL should be treated as a secret.
- **Request body**: 200 MiB default (`-max-request-body-mb`); a larger body is rejected with `413 request body too large` (never truncated).
- **Not captured**: request log and callback capture do not include `/v1/images/generations` (same policy as `/v1/embeddings`).

```bash
curl http://127.0.0.1:8080/v1/images/generations \
  -H "Authorization: Bearer sk-ag-your-data-plane-key" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-image-1","prompt":"a red fox in snow"}'
```

### POST /v1/rerank (rerank models)

Forward a Cohere-compatible rerank request (`query` and `documents`, optional `top_n` / `return_documents` / `rank_fields`, etc.) to an upstream whose `protocol_types` contains `cohere-rerank`. The endpoint resolves the downstream service model exactly like `/v1/chat/completions` (model binding, quota, routing strategy, candidates), then posts to `<url>/rerank` with only the top-level `model` replaced by the resolved upstream `model_id`.

- **Protocol guard**: only `cohere-rerank` models are accepted; a chat, decision, embedding or image model resolves to `400 no available upstream model for this model` (its protocol family is filtered out of the rerank ingress's candidates) and never reaches an upstream. The existing non-chat short-circuit in `strategy_decision.go` (a request with no messages) also applies, so no decision call is made.
- **Request and response**: the original request bytes are forwarded; only the top-level `model` string is replaced (range replacement), so query/documents/top_n and unknown fields — including large integers — stay intact. On 2xx the top-level `model` is echoed as the downstream service name while `results`, `usage`, `provider` and all other bytes pass through unchanged. A 2xx response with empty or missing `results` is still passed through (that check belongs only to connectivity probes). Non-2xx upstream error bodies pass through byte-for-byte. Streaming is not supported; `/v2/rerank` and unversioned aliases are not exposed; guardrails do not apply.
- **Rate limit, circuit breaker and fallback**: the same 60 s window buckets as `/v1/chat/completions` (the Org, effective user/project and key tiers — group caps inherit along the active ancestor chain — key × service model, upstream model, and the concurrency caps) apply; a rerank request has no output tokens, so the TPM reservation is the estimated input size only (`query` plus document texts: string documents as-is, object documents only their `text` field, `image` ignored; UTF-8 chars / 4, rounded up, at least 1; no default output reserve). Fallback candidates are limited to the `cohere-rerank` protocol family.
- **Billing**: rerank models default to `billing_mode: input_only`; for a 2xx response usage rows record `completion_tokens = 0` and `total_tokens = prompt_tokens`. Input tokens map from `usage.input_tokens` → `usage.prompt_tokens` → `usage.total_tokens` (first positive value); a positive `usage.cost` is used as upstream-reported cost; `search_units` is neither stored nor priced. If the upstream omits token fields, the provider estimates them from `query` and document texts. The response `usage` stays the upstream original.
- **Large request / response**: request bodies default to 200 MiB (`-max-request-body-mb`) and larger ones return `413 request body too large` (never truncated); upstream responses go through `ReadUpstreamBody` with a **64 MiB** cap and an explicit error over it.
- **Not captured**: request log and callback capture do not include `/v1/rerank` (same policy as `/v1/embeddings`).
- **Manual model setup**: register the upstream with `protocol_types: ["cohere-rerank"]` and a `url` including `/v1`, then attach it to a service model. Registering `cohere-rerank` manually is required in the console because upstream discovery's declared `mode` does not include `rerank`.

```bash
curl http://127.0.0.1:8080/v1/rerank \
  -H "Authorization: Bearer sk-ag-your-data-plane-key" \
  -H "Content-Type: application/json" \
  -d '{"model":"rerank-v3","query":"what is a gateway?","documents":["a proxy","an LLM gateway"],"top_n":2}'
```

### POST /v1/decisions and POST /v1/systemone (decision models)

Decision models do not generate text. They answer typed questions and return
probabilities. The gateway exposes both protocols and lets either ingress reach
either upstream format (cross-protocol calls are translated by the gateway).

| Ingress | Protocol | Upstream `protocol_types` value |
|---------|----------|-----------------------|
| `POST /v1/decisions` (alias `POST /decisions`) | OpenAI Decisions | `openai-decisions` or `systemone` |
| `POST /v1/systemone` (alias `POST /systemone`) | TypeSafe System One | `systemone` or `openai-decisions` |

Neither ingress streams: `stream: true` is rejected with `400`.

These ingresses (and the internal routing calls made by the `decision` and `llm` strategies) are
**not** rate limited; only `/v1/chat/completions`, `/v1/messages`, `/v1/responses`, `/v1/embeddings`, `/v1/images/generations` and `/v1/rerank` are.

**OpenAI Decisions request** — `model`, `input` (string or message array) and
`questions` (1..128 items, `type` = `predicate` | `choice` | `score` | `box`;
`choices` 2..255 unique string/boolean values; `levels` 2..10 labelled levels;
optional `safety_identifier`).

**System One request** — `model`, `state` (string, object or array) and
`questions` (1..128 keys; key order is the answer order; `type` = `noul` |
`choice` | `score` | `box`; `criteria` is a 1..255 key map for `choice` and a
1..10 string array for `score`; optional `images` / `assets`).

The question-type names are protocol-specific: `noul` on `/v1/decisions` and
`predicate` on `/v1/systemone` are rejected with a 400 that names the
equivalent type.

**Response** — always in the ingress protocol: `/v1/decisions` returns an
`answers` array in request order (each with `name` and `type`), `/v1/systemone`
returns an `answers` object keyed by question name. Both keep the upstream
`usage` object. A refusal surfaces as `{"type":"refusal","name":...}` on the
OpenAI ingress, while a System One upstream `422 decision_refused` is relayed
verbatim.

**Cross-protocol mapping** — message arrays are joined with `\n\n` into
`state`; `predicate` <-> `noul`; `choices[{value,description}]` <-> `criteria{key: description}`
(boolean values become the strings `true`/`false`); `levels[{label,description}]`
<-> `criteria: [label, ...]`; `box` <-> `box`. Lossy fields are rejected with a
400 rather than dropped: `assets` (to OpenAI), `safety_identifier` (to System
One), and `input` messages whose role is neither `user`, `system` nor
`developer`.

**Billing** — decision models default to `billing_mode: input_only`: usage rows
record `completion_tokens = 0` and `total_tokens = prompt_tokens`, while the
response body still carries the upstream usage verbatim. Setting
`billing_mode: per_token` records the upstream numbers as reported.

### A2A Agent data plane

Registered Agents (see §3.16) are exposed under `/a2a/{name}`. The routes are always registered;
the data plane only ever reaches enabled Agents.

| Method | Path | Notes |
|--------|------|-------|
| GET | `/a2a/{name}/.well-known/agent-card.json` | Rewritten Agent card (modern discovery path) |
| GET | `/a2a/{name}/.well-known/agent.json` | Same card, legacy discovery alias |
| POST | `/a2a/{name}` | A2A JSON-RPC 2.0 forwarding; request body limit 8 MiB |

- Authentication uses a data-plane key (`sk-ag-…`) via `x-api-key` (preferred) or
  `Authorization: Bearer`. A missing token yields `401 missing API key`; an unknown, disabled or
  expired key — or an unknown, disabled or missing key owner user — yields `401 invalid API key`
  (an expired key also emits one `key.expired` event).
  A 401 carries a `WWW-Authenticate: Bearer` challenge.
- The key must be granted the Agent via `api_key_agents` (written through the `agents` field of
  keys in §3.3); otherwise `403 agent is not available to this key`. An unregistered or disabled
  Agent is `404 agent not found`. On `POST /a2a/{name}`, 401 / 403 / 404 and 500 use a JSON-RPC 2.0
  error object (`error.code = -32010`, `id = null`); the card discovery endpoint keeps the unified
  error structure. `-32010` lies in the `-32000`..`-32099` range reserved for implementation-defined
  codes (A2A 0.3 §8.2 / 1.0 §9.5) and means "rejected by the gateway before forwarding".
- The card is rewritten per request, with a shape chosen from the declared protocol version
  (major ≥ 1 → A2A 1.0, otherwise 0.3): the interface always points at
  `{scheme}://{host}/a2a/{name}`, the security scheme becomes `AIGateApiKey` bearer, and upstream
  `signatures` are removed. A 0.3 card emits `url` / `preferredTransport` / `protocolVersion` /
  `security` and OpenAPI 3.0-shaped `securitySchemes`, and drops `supportedInterfaces`; a 1.0 card
  emits `supportedInterfaces` / `securityRequirements` and discriminated-union-shaped
  `securitySchemes`, and drops 0.3-only fields. `protocolVersion` and interface versions are
  normalized to `Major.Minor` (no patch segment); `supportsAuthenticatedExtendedCard` is forced to
  `false` on 0.3 cards. The gateway derives the scheme/host from `r.TLS`/`r.Host` and does not trust
  `X-Forwarded-*`.
- The card endpoint returns an `ETag` (hash of the card content) and
  `Cache-Control: private, max-age=300`; a matching `If-None-Match` yields `304 Not Modified`.
- `POST /a2a/{name}` forwards the JSON-RPC envelope to the upstream JSON-RPC URL chosen during
  discovery. The upstream status and body pass through unchanged (including SSE). Invalid JSON-RPC
  envelopes and bodies over the limit get JSON-RPC error bodies from the gateway instead of the
  unified error structure. Every call carries `X-AIGate-Request-Id` matching
  `agent_calls.request_id`.
- Version negotiation: an empty `A2A-Version` is interpreted as `0.3`; a version that does not
  match the interface's declared `Major.Minor` produces `400 Bad Request` with
  `error.code = -32009` (`VersionNotSupportedError`) and is not forwarded. Patch segments do not
  affect negotiation. All `A2A-*` service parameter headers (e.g. `A2A-Extensions`) are forwarded;
  `A2A-Version` is normalized to `Major.Minor` before forwarding.
  Calls are audited asynchronously (`agent_calls`), and retention is
  controlled by `-agent-call-retention-days` (default 30, `0` = keep forever).

## 3. Admin plane

All `/admin/*` routes require `Authorization: Bearer <ADMIN_TOKEN>` where the token belongs to a user with `role=admin` or `role=group_admin`. Global routes (settings, models, credentials, webhooks, guardrails, MCP servers, agents, global usage/audit, group create/delete, group/project administrator binding management) are `admin`-only; a `group_admin` receives `403 insufficient role`. Department-scoped routes additionally accept `group_admin` and restrict the target to groups bound to that administrator and their descendants: `GET/PUT /admin/user-groups`, `GET /admin/user-groups/{id}`, `GET /admin/user-groups/{id}/quota`, group member add/remove, `GET /admin/users`, `PUT /admin/users/{id}`, `GET /admin/service-models` (read-only), `/admin/projects*`, `/admin/quota-requests*` (exact routed-group match; see §3.18), and the key routes (only keys owned by in-scope projects). Out-of-scope targets respond as not found. A `project_admin` token has no admin-plane access and receives `403 insufficient role` on every `/admin/*` route.

Path `{id}` values must be positive integers; a non-numeric or zero value yields `400 invalid <model|credential|key|user|group|project|webhook|service model|target|quota request> id`. A missing target yields `404 <model|credential|key|user|group|project|webhook|service model|target> not found`.

See "Authentication failures" in the appendix for `401` vs `403` semantics.

Upstream models (§3.1) and downstream service models (§3.11) are two kinds of row in the
single `ai_model` table, distinguished by `model_type` (`up` | `down`) and served through two
separate resource paths that filter on it. `ai_model.protocol_type` holds the upstream
protocol list (a JSON array of strings; empty for `down` rows); admin model responses
return it as `protocol_types` alongside a read-only `kind`. They also include the derived
read-only `mode`: upstream model responses and the service-model list return it, while
single service-model responses omit it.

### 3.1 Provider models

An **upstream provider model** is one deployable upstream: provider + one credential + one
upstream `model_id`. Upstream rows and downstream service models (§3.11) share the single
`ai_model` table and are told apart by `model_type` (`up` for upstream rows, `down` for
service models); a row is one or the other, never both. The admin API keeps the two resource
paths (`/admin/provider-models` and `/admin/service-models`); each filters the same table by
`model_type`. Model objects returned by the API (the `/admin/provider-models*` routes return
`kind: "up"` rows):

> **Soft delete:** the delete endpoints for this section's resources are logical deletes — the row is retained in the database with `deleted_at` set (not physically removed) and can be recovered by ops.

| Field | Type | Notes |
|-------|------|-------|
| `id` | integer | Server-assigned. |
| `kind` | string | Read-only resource kind: `up` on this resource (downstream service-model responses in §3.11 return `down`). Both resources share `ai_model`. |
| `provider` | string | Free-form label. |
| `model_id` | string | Upstream model identifier sent to the provider. |
| `model_name` | string | Display name. |
| `url` | string | Upstream base URL. |
| `credential_id` | integer | Credential referenced for the upstream key; `0` means none. |
| `protocol_types` | array of string | Upstream protocol set (stored as `ai_model.protocol_type`, a JSON string array): `openai-completions`, `anthropic-messages`, `openai-responses`, `openai-decisions`, `systemone`, `gemini-generate-content`, `openai-embeddings`, `openai-images`, `cohere-rerank`. Only the three chat protocols (`openai-responses`, `anthropic-messages`, `openai-completions`) allow multiple values; the server deduplicates and sorts them in that priority order. Other protocols are single-element sets. Forwarding picks a protocol from the set: the ingress protocol passes through when present, otherwise one is selected in the same priority order and translated. The set also determines how `url` is joined (see "Upstream URL joining" in §9). |
| `mode` | string | Read-only model type derived from `protocol_types`: `chat`, `embedding`, `decisions`, `image` or `rerank` (`openai-decisions` / `systemone` → `decisions`; `openai-images` → `image`; `cohere-rerank` → `rerank`). Same value domain as `GET /v1/models.mode`. |
| `billing_mode` | string | Billing basis: `per_token` (default, recorded as reported) or `input_only` (completion recorded as 0). Decision protocols (`openai-decisions` / `systemone`), `openai-embeddings`, `openai-images` and `cohere-rerank` default to `input_only` on creation. |
| `custom_http_headers` | object \| null | Allowed headers for passthrough (string values). |
| `compat_options` | object | Model compatibility options for `/v1/responses` (see "Model compatibility options" in §2 `POST /v1/responses`); `{}` when unset. |
| `quota_day` | integer | Model-level daily token quota; `-1` means unlimited. |
| `rpm_limit` | integer | Upstream-model requests per minute; `0` = unlimited. Counted in its own 60 s bucket group (see "429 rate limiting" in §2). |
| `tpm_limit` | integer | Upstream-model tokens per minute; `0` = unlimited. Tokens are reserved at admission and settled against real usage at request end. |
| `enabled` | bool | Disabled models are immediately unroutable. |
| `currency` | string | Pricing currency (ISO 4217). `""` = unconfigured, and the model does not participate in cost accounting (see "Cost billing" in §3.10). |
| `enable_peak_pricing` | bool | Peak/off-peak pricing switch (default `false`). When off, the period dimension is fixed to `""`: only the base prices and `rates` rows with `period=""` apply (`peak` / `offpeak` rows are ignored). |
| `use_upstream_cost` | bool | Trust the upstream-reported `usage.cost` (default `true`). When on and the upstream reports `cost > 0`, that value is used instead of computing from the price table. |
| `context_window` | integer | Context window in tokens; `0` = unconfigured. Declared capability, shown to operators only — it does not reject long requests. |
| `max_output_tokens` | integer | Largest output the model can produce; `0` = unconfigured. Declared capability, surfaced in `GET /v1/models` — it never caps a request (only the key's `max_tokens` does). |
| `supports_image` | bool | Declares that the model accepts image input. Shown only — image requests are not rejected yet. |
| `effort_levels` | array of string | Accepted `reasoning_effort` levels, normalised to ascending ladder order (`none`, `minimal`, `low`, `medium`, `high`, `xhigh`, `max`). `[]` = unconfigured. Declared capability, shown only. |
| `current_price` | object \| null | The currently effective price snapshot (the newest one whose `effective_at` is not in the future); `null` when the model has no price yet. Same shape as a price row (`base` + `rates`, see §3.10). Filled by single-model reads and by list/group responses, including `GET /admin/provider-models`. |
| `created_at` / `updated_at` | string | RFC 3339 timestamps. |

`api_key` is **never** present in any response: provider model rows store no key. The upstream key is
resolved live from `credential_id`'s first header secret (§3.2); a missing, disabled or
undecryptable credential makes that candidate unusable at data-plane time (`slog.Warn`, skip to
the next candidate).

Creating an upstream model also ensures an **auto-created service model** for its
`(provider, model_id)` group, and attaches the group's variants to it as `auto_created=true`
target edges (see "Auto-created service models" in §3.11). The same ensure runs when a
model group or a new variant is created. Renaming `provider` / `model_id` through
`PUT /admin/provider-models/{id}` follows the rename rules in §3.11 (the old group keeps its
auto-created instance while other rows share the old identity; renaming the last row migrates
the ownership key; a destination key clash falls back to the destination instance with a
warning). Deleting a model or a variant row first removes its `auto_created=true`
target edges; remaining manual edges still reject the delete with `409` and the auto-created
service model itself is retained in that case. Otherwise, if no manual edge remains and the
auto-created service model is left with zero targets and no other router targets it, it is
cascade-deleted together with its dependent rows (key bindings, key-level rate limits,
`scope=model` guardrail bindings) in the same transaction.

#### POST /admin/provider-models

| Field | Type | Required | Default | Notes |
|-------|------|----------|---------|-------|
| `provider` | string | no | `""` | |
| `model_id` | string | **yes** | — | Must be non-empty after trimming. |
| `model_name` | string | no | `""` | |
| `url` | string | **yes** | — | Must be non-empty after trimming. |
| `credential_id` | integer | no | `0` | Must reference an existing credential, else `400 credential <id> not found`. |
| `protocol_types` | array of string | **yes** | — | Protocol set of the new upstream row (stored in `ai_model.protocol_type`; the **response** field is also `protocol_types`). Single-protocol rows pass a one-element array; only the three chat protocols `openai-responses`, `anthropic-messages` and `openai-completions` may appear together. Unknown values or a mixed protocol family return `400`. The server deduplicates and sorts them as Responses > Messages > Completions. Valid values: `openai-completions`, `anthropic-messages`, `openai-responses`, `openai-decisions`, `systemone`, `gemini-generate-content`, `openai-embeddings`, `openai-images`, `cohere-rerank`. |
| `billing_mode` | string | no | derived | `per_token` or `input_only`; decision, embedding, image and rerank models default to `input_only`. |
| `custom_http_headers` | object | no | none | JSON object of string values; `null` stores an empty value. |
| `compat_options` | object | no | `{}` | Strictly validated: unknown fields or out-of-range values yield `400` with a message naming the field (e.g. `compat_options.responses_route must be one of: chat, messages`). |
| `quota_day` | integer | no | `-1` | |
| `rpm_limit` | integer | no | `0` | Requests per minute for this upstream model; `0` = unlimited. Negative → `400 rpm_limit must not be negative`. |
| `tpm_limit` | integer | no | `0` | Tokens per minute for this upstream model; `0` = unlimited. Negative → `400 tpm_limit must not be negative`. |
| `enabled` | bool | no | `true` | |
| `currency` | string | no | `""` | Pricing currency, ISO 4217 three letters (case-insensitive, normalised to upper case). Anything else yields `400 currency must be a 3-letter ISO 4217 code`. |
| `enable_peak_pricing` | bool | no | `false` | |
| `use_upstream_cost` | bool | no | `true` | |
| `context_window` | integer | no | `0` | Must be `>= 0`, else `400 context_window must not be negative`. |
| `max_output_tokens` | integer | no | `0` | Must be `>= 0`, else `400 max_output_tokens must not be negative`. |
| `supports_image` | bool | no | `false` | |
| `effort_levels` | array of string | no | `[]` | Each entry must be a known level and must not repeat, else `400` (`effort_levels contains an unknown level: ...` / `... a duplicate level: ...`). Case-insensitive; stored in ladder order. |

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

Response `201 Created` — a model object as described above. The auto-created service model and
its `auto_created=true` edges are written in the same transaction; if the default name clashes
with an existing service model, the create still succeeds, the automatic ensure is skipped and
a warning is logged (see §3.11).

| Status | Condition |
|--------|-----------|
| 201 | Created. |
| 400 | Invalid JSON; empty `model_id`; empty `url`; invalid `protocol_types` (empty, unknown or mixed family); malformed `custom_http_headers`; unknown `credential_id`; negative `rpm_limit` / `tpm_limit` (`... must not be negative`). |
| 401 / 403 | Authentication / authorisation failure. |
| 500 | Database error. |

#### GET /admin/provider-models

Response `200 OK`:

```json
{"models": [ /* model objects */ ]}
```

The array is `[]` when no models exist. Each object's `current_price` is populated (the currently effective snapshot, or `null`), matching single-model reads.

#### GET /admin/provider-models/{id}

Response `200 OK` — a single model object. `404 model not found` when absent.

#### PUT /admin/provider-models/{id}

Partial update. Only the fields present in the body are changed (absent fields are untouched).
Renaming `provider` and/or `model_id` follows the auto-created ownership rules in §3.11: the
old group's instance is left in place while other rows still share the old identity (only the
renamed row is moved to the destination instance), the last-row rename migrates the ownership
key while keeping the instance name and existing edges, and a destination key clash attaches
the row to the existing destination instance and retains the old instance with a warning.

| Field | Type | Notes |
|-------|------|-------|
| `provider` | string | |
| `model_id` | string | Rejected with `400` if empty. |
| `model_name` | string | |
| `url` | string | Rejected with `400` if empty. |
| `credential_id` | integer | `> 0` must reference an existing credential; `0` detaches the reference. |
| `protocol_types` | array of string | Protocol set (stored in `ai_model.protocol_type`). Must be valid enum values; a one-element array may use any protocol, while a multi-element array may only contain the three chat protocols. Deduplicated and sorted as Responses > Messages > Completions. |
| `billing_mode` | string | `per_token` or `input_only`; validated like create. |
| `custom_http_headers` | object \| null | An object replaces the value; `null` clears it. |
| `compat_options` | object \| null | An object replaces the whole value; `null` or `{}` clears it. Same validation as on create. |
| `quota_day` | integer | |
| `rpm_limit` | integer | `>= 0`; `0` = unlimited. Negative → `400 rpm_limit must not be negative`. |
| `tpm_limit` | integer | `>= 0`; `0` = unlimited. Negative → `400 tpm_limit must not be negative`. |
| `enabled` | bool | |
| `currency` | string | ISO 4217 three letters; `""` clears the pricing currency. Changing it invalidates the model's price cache immediately and never rewrites rows already accounted. |
| `enable_peak_pricing` | bool | |
| `use_upstream_cost` | bool | |
| `context_window` | integer | `>= 0`. |
| `max_output_tokens` | integer | `>= 0`; `0` clears the model-level ceiling (the key ceiling still applies). |
| `supports_image` | bool | |
| `effort_levels` | array of string | Replaces the whole list; `[]` clears it. Same validation as creation. |

```bash
curl -X PUT http://127.0.0.1:8080/admin/provider-models/1 \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"enabled": false}'
```

Response `200 OK` — the updated model object.

| Status | Condition |
|--------|-----------|
| 200 | Updated. |
| 400 | Invalid JSON; empty `model_id`/`url`; invalid `protocol_types` (empty, unknown or mixed family); malformed `custom_http_headers`; unknown `credential_id`; negative `rpm_limit` / `tpm_limit` (`... must not be negative`); invalid id; changing `protocol_types` across protocol families (chat / embedding / rerank / decisions / image) while the model still has a manual target edge (`upstream model is a target of N service model(s); detach it before changing protocol_types family`). Auto-created edges do not block the change. |
| 404 | Model not found. |

#### DELETE /admin/provider-models/{id}

Deletes an upstream provider model. In the same transaction, target edges created by the
auto-creation flow (`auto_created=true`) are removed first. If any **manual** target edge still
references the row, nothing is deleted and the request fails with `409`; detach those targets
first. If removing those edges leaves an auto-created service model (`auto_key` non-null) with
zero remaining target edges and no other router targets it, that service model and its dependent
rows (key bindings, key-level rate limits, `scope=model` guardrail bindings) are
**cascade-deleted** in the same transaction. Manual service models (`auto_key` null) are untouched.

Deletion **cascades** the model's price snapshots and their rate rows in the same transaction,
even when historical `llm_usage_logs.price_id` rows reference those snapshots; the usage rows
and `ai_model_price_corrections` audit rows are retained. Direct
`DELETE /admin/model-prices/{id}` keeps its `409` billed-usage guard.

Response `200 OK`:

```json
{"ok": true}
```

| Status | Condition |
|--------|-----------|
| 200 | Deleted; its price snapshots and rate rows are cascaded in the same transaction even with referencing usage (usage and correction audit rows are retained). |
| 400 | Invalid id. |
| 404 | Model not found. |
| 409 | `provider model is referenced by N service model target(s); detach them before deleting` (counts manual edges after auto edges are excluded). |

#### POST /admin/provider-models/{id}/connectivity

Probe an upstream with a minimal request — one user message asking the model to reply with the single word `hello`, `max_tokens=8` — to check that the address is reachable, the credential is valid, and the model actually answers.

The probe is dispatched by the model's protocol family. For an image model (`openai-images`) it degrades to a `/v1/models` **reachability check** only: no real image-generation request is sent and no real billing is incurred. On success `reply` is the fixed text `reachability check only: /v1/models responded, this does not guarantee image generation will succeed` — **connectivity for an image model is a reachability check and does not mean the model can generate images**. For a rerank model (`cohere-rerank`) it sends a minimal real `/rerank` request (`query: "hello"`, `documents: ["world"]`, `top_n: 1`); success requires valid JSON with a non-empty `results` array (`reply` is `rerank ok`), and the probe may incur upstream charges. Other families keep their existing probe.

**A completed probe returns HTTP `200`**; success or failure lives in the body's `ok` field:

| Body | Meaning |
|------|---------|
| `{"ok": true, "latency_ms": N, "reply": "hello", "upstream_id": "…", "upstream_model": "…"}` | Success. `latency_ms` is the full round trip in milliseconds — measured after the response body has been read, not when headers arrive — rounded and at least `1`. `reply` is the assistant text the upstream actually returned; `upstream_id`/`upstream_model` are what the upstream reported, for correlating with its own logs. |
| `{"ok": false, "error_kind": "…", "message": "…"}` | Failure. `error_kind` is a closed enum; `message` is human-readable. |

`error_kind` values:

| Value | Cause |
|-------|-------|
| `network_unreachable` | DNS/connect/TLS/timeout, or an SSRF rejection (the default catch-all). |
| `invalid_api_key` | The upstream rejected the credential. |
| `forbidden` | The upstream forbade the request. |
| `rate_limited` | The upstream rate-limited the probe. |
| `upstream_server` | The upstream returned a 5xx. |
| `upstream_client` | The upstream returned another 4xx. |

When a model has no `credential_id` reference, the probe sends no `Authorization` header. If the
upstream then answers 401, `error_kind` stays `invalid_api_key` but the `message` gains a trailing
`no upstream API key is configured for this model ...` hint, so a missing local key is not
mistaken for a wrong one. An empty key alone is not a failure (local Ollama / vLLM often
need no auth).

A 2xx response alone is not treated as success: the body must parse into a non-empty assistant message, otherwise the probe fails with `upstream_client`. This keeps a gateway that answers 200 without actually calling the model from looking reachable.

The outbound request uses the same SSRF protection as the data plane: a private/loopback upstream is blocked by default; pass `-allow-private-upstreams=true` (or run with `-dev`) to allow it. A blocked target is classified as `network_unreachable`. The upstream key is resolved live from the credential's first header secret; a resolution failure is a server-configuration error and returns `500` rather than a probe result.

An invalid path id (`400`), a missing model (`404`), and a credential/secret resolution failure (`500`) use the standard error envelope.

| Status | Condition |
|--------|-----------|
| 200 | Probe completed (whether `ok` is true or false). |
| 400 | Invalid id. |
| 404 | Model not found. |
| 500 | Credential/secret resolution failed. |

#### POST /admin/provider-models/discover

List the model ids an upstream exposes, so a console can offer a picker instead of asking operators to copy `model_id` by hand.

Request body:

| Field | Type | Meaning |
|-------|------|---------|
| `model_type` | string, required | `openai-completions`, `anthropic-messages`, `openai-responses`, `openai-decisions`, `systemone`, `gemini-generate-content`, `openai-embeddings`, `openai-images` or `cohere-rerank`. |
| `url` | string, required | Same semantics as an upstream `ai_model` row's `url`; the three chat protocols share one BaseUrl (a trailing `/` is trimmed; a trailing version segment such as `/v1` or `/v4` is kept and the protocol tail is appended directly, otherwise `/v1` is inserted), `gemini-generate-content` is the `/v1beta` base. |
| `api_key` | string, optional | Used directly — for a key that has not been stored yet. Retained for compatibility. |
| `credential_id` | number, optional | Resolve the credential's first header secret instead of passing a key. `0` means no credential. |

Both key sources are optional. `api_key` wins when both are present. When `api_key` is empty and `credential_id` is `0` (or omitted), the request is sent anonymously to the upstream `/models` endpoint without an `Authorization` header.

The result follows the connectivity convention — HTTP `200` when discovery completes, with success or failure in the body:

| Body | Meaning |
|------|---------|
| `{"ok": true, "models": ["gpt-4o", …]}` | Model ids reported by the upstream `/models` endpoint. |
| `{"ok": false, "error_kind": "…", "message": "…"}` | Same `error_kind` enum as the connectivity probe. |

On success the body also carries `model_info`: an array of the parsed capability truth shape
(`id`, and optionally `name`, `context_window`, `max_output_tokens`, `supports_image`,
`effort_levels`, `mode`), one entry per id in `models` and in the same order. Only fields the upstream
actually declared appear; an upstream that returns bare ids yields entries with only `id`.
`models` stays a `string[]`, and the failure body is unchanged. The parser accepts DeepSeek-style
and capability-rich listings as well as the legacy OpenAI / Anthropic / Gemini shapes, normalising
their aliases into this shape.

`mode` comes from the upstream model entry's `mode` (alias priority `mode` > `model_info.mode` >
`architecture.mode`) and is normalised to `chat` / `embedding` / `decisions`: upstream
`evaluation` maps to `decisions`, and missing or unknown values omit the field (e.g. upstream
entries without a `mode`). **Discovery `mode` never returns `image` or `rerank`** (the normalisation covers
only those three values, unlike the `/v1/models` `mode` enum); pick `openai-images` or `cohere-rerank`
manually in the console for those models. When creating a provider in the console, this field selects the
model protocol automatically: `embedding` → `openai-embeddings`, `decisions` → `openai-decisions`,
and anything else keeps the protocol chosen in the form.

Outbound requests use the data-plane SSRF protection: private/loopback targets are blocked by default; pass `-allow-private-upstreams=true` (or run with `-dev`) to allow them. A blocked target is reported as `network_unreachable`.

| Status | Condition |
|--------|-----------|
| 200 | Discovery completed (whether `ok` is true or false). |
| 400 | Invalid `model_type`/`url`, or a positive `credential_id` whose credential has no header secret. |
| 404 | Positive `credential_id` not found. |

#### POST /admin/provider-models/probe-protocols

Probes which chat protocol endpoints an upstream actually exposes, so the console can pre-select protocols
when adding or editing a provider. It sends one empty-object `POST {}` to each of the
`openai-completions`, `anthropic-messages` and `openai-responses` endpoints, consuming no inference tokens.
The result is only a pre-selection hint; operators may adjust it before saving.

Request body:

| Field | Type | Meaning |
|-------|------|---------|
| `url` | string, required | Upstream BaseUrl. The three chat protocols share one BaseUrl; a trailing `/` is trimmed, a trailing version segment such as `/v1` or `/v4` is kept, and `/v1` is inserted when there is no version segment. |
| `api_key` | string, optional | A transient plaintext key that has not been stored yet; wins when both key sources are present. |
| `credential_id` | number, optional | Resolve the credential's first header secret instead. `0` means no credential. |

Endpoint verdicts:

| Upstream response | `supported` | `error` | Notes |
|--------------------|-------------|---------|-------|
| `404` / `405` / `501` | `false` | empty | Endpoint absent; not a probe failure |
| `5xx`, network error, timeout or SSRF rejection | `false` | non-empty English reason | This endpoint failed to probe |
| Any other status (e.g. `400`, `401`, `429`) | `true` | empty | Endpoint exists; auth or parameters do not affect support |

A completed probe returns HTTP `200` (invalid input returns `400`; a missing credential returns `404`) with a body such as:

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

`protocols` contains only confirmed protocols, ordered Responses > Messages > Completions, and is `[]` when none
is supported. `results` always contains the three endpoints in the same order; one endpoint failing does not
affect the others.

Outbound requests use the data-plane SSRF protection: private/loopback targets are blocked by default;
pass `-allow-private-upstreams=true` (or run with `-dev`) to allow them, otherwise they are rejected.

| Status | Condition |
|--------|-----------|
| 200 | Probe completed (whether or not anything is supported, and regardless of individual endpoint failures). |
| 400 | Invalid JSON, missing `url`, or a positive `credential_id` whose credential has no header secret. |
| 404 | Positive `credential_id` not found. |

#### GET /admin/provider-catalog

Returns the built-in provider and model catalog compiled into the binary: a read-only snapshot
loaded from embedded data. It neither reads the database nor makes outbound requests. The console
and `aigatectl provider-catalog list` use it to prefill provider and model forms. Authentication
and permissions match the other `/admin/provider-*` routes (admin token or an administrator cookie
session).

Response fields:

| Field | Type | Meaning |
|-------|------|---------|
| `version` | string | Catalog snapshot version. |
| `providers` | object[] | Built-in providers. |
| `providers[].key` | string | Provider key (lowercase identifier such as `openai`). |
| `providers[].name` | string | Provider display name. |
| `providers[].default_url` | string | Default upstream BaseUrl. |
| `providers[].protocols` | string[] | Provider default protocol list (used to prefill the protocol selection). |
| `providers[].models` | object[] | Built-in models for this provider. |
| `models[].id` | string | Model ID sent upstream. |
| `models[].name` | string | Model display name. |
| `models[].protocols` | string[] | Protocols this model supports. |
| `models[].context_window` | integer | Context window in tokens (`0` when unknown). |
| `models[].max_output_tokens` | integer | Maximum output tokens (`0` when unknown). |
| `models[].supports_image` | boolean | Whether the model accepts image input. |
| `models[].effort_levels` | string[] | Supported reasoning effort levels. |
| `models[].pricing` | object, optional | Optional reference pricing. Base amounts are decimal strings per million tokens in `pricing.currency`; an empty string means the field is unavailable. Omitted when the model has no reference price. |
| `models[].pricing.currency` | string | Currency code: `USD`, or `CNY` for the seven mainland-China providers. |
| `models[].pricing.{input,output,cache_read,cache_write}_per_million` | string | Base (regular/off-peak) per-million price, and the first context tier when `rates` is present. |
| `models[].pricing.peak_hours` | object, optional | Peak-hour schedule (`timezone` plus `windows[]`, each with `workdays` or `days`, and `start`/`end`). Present when `period="peak"` rates exist. |
| `models[].pricing.rates` | object[], optional | Extended rates: `component` (`input`/`output`/`cache_read`/`cache_write`), `period` (`""` for a context tier or `"peak"` for a peak price), `context_min_tokens` and `amount_per_million`. |

Example response:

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

When a model has peak or context-tier pricing, its `pricing` also carries optional fields like these
(illustrative shape):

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

`peak_hours` and `period="peak"` rates always appear together. The four base fields are the regular
(or off-peak) price and the first context tier; `period=""` rates override the base field at and
above `context_min_tokens`.

| Status | Condition |
|--------|-----------|
| 200 | Returns the catalog snapshot. |
| 401 | Missing or invalid credentials. |
| 403 | Authenticated but not an administrator. |

#### Model groups

A **model group** is the set of upstream `ai_model` rows (`model_type='up'`) sharing `(provider, model_id)`: one
logical upstream model with one or more credential/URL variants. Every variant is still an
ordinary provider-model row; any row ID in the group can be used as `{id}` below — the server
resolves the whole group through that row's `(provider, model_id)`.

**Field ownership:**

- **Model-level (group-shared) fields** — `model_name`, `protocol_types`, `billing_mode`,
  `custom_http_headers`, `compat_options`, `quota_day`, `rpm_limit`, `tpm_limit`, `currency`,
  `enable_peak_pricing`, `use_upstream_cost`, `context_window`,
  `max_output_tokens`, `supports_image`, `effort_levels` — are configured once for
  the group and written to every variant row in the same transaction.
- **Variant-level fields** — `credential_id`, `url`, `enabled` — belong to each row. They are
  maintained through variant creation or `PUT /admin/provider-models/{id}` and are not changed by
  the group update endpoint. `enabled` may also be set when creating a group (applies to every
  created variant).
- `provider` and `model_id` identify the group and cannot be changed through the group update
  endpoint (the request body does not include them).

All group mutations run in a single transaction: either every variant is changed or none is.
Deleting a group removes all variants and their price snapshots atomically and is refused while
any variant is referenced by a service-model target edge. Group price writes, deletes and corrections apply to
every variant atomically; concurrent variant additions are serialized on the group so the
duplicate-credential check cannot be bypassed.

##### POST /admin/provider-model-groups

Creates one variant per deduplicated entry in `credential_ids`. The request body uses the same
fields as `POST /admin/provider-models`, except `credential_ids` replaces `credential_id`; all
other fields apply to every created row. `model_id`, `url`, `protocol_types` and `credential_ids`
are required; `provider` is optional and defaults to `""`.

`credential_ids` must be a non-empty array. Duplicate IDs are removed keeping first-seen order;
`0` (no credential) must not be mixed with positive IDs; each positive ID must reference an
existing credential (`400 credential <id> not found`).

Response `201 Created`:

```json
{"models": [ /* one model object per deduplicated credential_id, in that order */ ]}
```

The group's auto-created service model and one `auto_created=true` edge per created variant are
ensured in the same transaction; a name clash is skip-and-warn only (see §3.11).

| Status | Condition |
|--------|-----------|
| 201 | Created. |
| 400 | Invalid JSON; missing/invalid required fields; empty `credential_ids`; mixing `0` with a real credential; unknown credential. |
| 401 / 403 | Authentication / authorisation failure. |
| 409 | A provider model group with the same `provider` and `model_id` already exists. |
| 500 | Database error. |

##### PUT /admin/provider-model-groups/{id}

Applies model-level fields from the request body to every variant in the group in one
transaction and returns the updated group. The request body accepts the same fields as `PUT /admin/provider-models/{id}` minus `provider`, `model_id`, `url`, `credential_id` and
`enabled` (the identity fields and variant-level fields are omitted and not modified).
Changing `protocol_types` across protocol families (chat / embedding / rerank / decisions / image) is rejected with `400` while any variant is a
target of a manual service-model edge (`auto_created=false`); auto-created edges do not block it.

Response `200 OK`:

```json
{"models": [ /* updated model objects with current_price filled */ ]}
```

| Status | Condition |
|--------|-----------|
| 200 | Updated. |
| 400 | Invalid JSON; invalid id; invalid field values; malformed `custom_http_headers`/`compat_options`; cross-family `protocol_types` change while a variant has a manual target edge. |
| 401 / 403 | Authentication / authorisation failure. |
| 404 | Model/group not found. |
| 500 | Database error. |

##### DELETE /admin/provider-model-groups/{id}

Deletes every variant in the group and all of their price snapshots and rate rows in one
transaction. Deletion **cascades** even when historical `llm_usage_logs.price_id` rows reference
those snapshots; the usage rows and `ai_model_price_corrections` audit rows are retained
(direct `DELETE /admin/provider-model-groups/{id}/prices/{price_id}` and
`DELETE /admin/model-prices/{id}` keep their `409` billed-usage guard). Target edges created by
the auto-creation flow (`auto_created=true`) are removed first; if any **manual** target edge
still references a variant, nothing is deleted and the request fails with
`409 provider model is referenced by N service model target(s); detach them before deleting`.
If removing those edges leaves an auto-created service model (`auto_key` non-null) with zero
remaining target edges and no other router targets it, that service model and its dependent rows
are **cascade-deleted** in the same transaction.

Response `200 OK`:

```json
{"ok": true}
```

| Status | Condition |
|--------|-----------|
| 200 | Deleted; all variants, price snapshots and rate rows are cascaded (usage and correction audit rows are retained). |
| 400 | Invalid id. |
| 401 / 403 | Authentication / authorisation failure. |
| 404 | Model/group not found. |
| 409 | Referenced by one or more service-model targets. |
| 500 | Database error. |

##### POST /admin/provider-model-groups/{id}/prices

Appends the same price snapshot to every variant in the group in one transaction. The request
body is identical to `POST /admin/provider-models/{id}/prices`: `base` with all four required
`*_nanos` decimal strings, optional `rates[]` where each row requires `amount_nanos`, JSON
string `peak_hours`, and `effective_at` (see §3.10). Duplicate `effective_at` on any variant
returns `409 a price for model <id> already exists at <RFC3339>`.

Response `201 Created`:

```json
{"models": [ /* group model objects with current_price filled */ ]}
```

| Status | Condition |
|--------|-----------|
| 201 | Appended to every variant. |
| 400 | Invalid JSON; invalid id; invalid price fields. |
| 401 / 403 | Authentication / authorisation failure. |
| 404 | Model/group not found. |
| 409 | A price already exists at that `effective_at`. |
| 500 | Database error. |

##### DELETE /admin/provider-model-groups/{id}/prices/{price_id}

Deletes the price snapshots and their rate rows at `price_id`'s `effective_at` from every
variant in the group in one transaction. `price_id` must belong to one of the group's rows;
otherwise `404 price not found`. If any `llm_usage_logs` row references any snapshot being
deleted, nothing is deleted and the request returns `409 price snapshot has billed usage;
correct it instead of deleting`. Unlike this direct price deletion, deleting the whole upstream
model or model group cascades price snapshots/rates regardless of referencing usage while
retaining the usage and correction audit rows.

Response `200 OK`:

```json
{"ok": true}
```

| Status | Condition |
|--------|-----------|
| 200 | Deleted across the group. |
| 400 | Invalid id or `price_id`. |
| 401 / 403 | Authentication / authorisation failure. |
| 404 | Model/group not found, or price not in this group. |
| 409 | Any variant snapshot at this `effective_at` is referenced by billed usage (`price snapshot has billed usage; correct it instead of deleting`). |
| 500 | Database error. |

##### POST /admin/provider-model-groups/{id}/prices/{price_id}/correct

Corrects the group price snapshots at `price_id`'s `effective_at` across every variant in one
transaction and recomputes the historical computed usage that references any of them. The
request body is identical to `POST /admin/model-prices/{id}/correct`: it requires explicit
`peak_hours`, `base` (all four `*_nanos` fields), and `rates` (each row with `amount_nanos`),
and rejects `provider_model_id`, `currency`, or `effective_at` if present. `price_id` must
belong to one of the group's rows; otherwise `404 price not found`. Recompute semantics match
single-snapshot correction (§3.10), applied across every variant snapshot; failure rolls the
whole group correction back and the models' pricing caches are invalidated after commit.

Response `200 OK`:

```json
{"models": [ /* group model objects with current_price filled */ ], "affected_usage_count": 0, "skipped_upstream_count": 0, "resynced_usage_count": 0}
```

| Status | Condition |
|--------|-----------|
| 200 | Corrected and recomputed across the group. |
| 400 | Invalid JSON; invalid id or `price_id`; invalid/missing price fields; immutable field present. |
| 401 / 403 | Authentication / authorisation failure. |
| 404 | Model/group not found, or price not in this group. |
| 500 | Database error. |

##### POST /admin/provider-model-groups/{id}/variants

Adds a credential variant to the group in one transaction. The new row copies all model-level
fields from the addressed row, copies the representative row's current effective price snapshot
(if any), and defaults `url` to the representative's `url` when omitted/blank.
Adding a variant also ensures the group's auto-created service model and attaches the new row as
an `auto_created=true` edge (skip-and-warn on a name clash; see §3.11).

| Field | Type | Required | Default | Notes |
|-------|------|----------|---------|-------|
| `credential_id` | integer | **yes** | — | Must reference an existing credential; `0` means no credential. Must not duplicate another variant's `credential_id` in the group. |
| `url` | string | no | representative's `url` | Blank/whitespace copies the representative's `url`. |
| `enabled` | bool | no | `true` | |

Response `201 Created`:

```json
{"model": { /* the created variant, with current_price filled */ }}
```

| Status | Condition |
|--------|-----------|
| 201 | Variant created. |
| 400 | Invalid JSON; invalid id; missing `credential_id`; unknown credential. |
| 401 / 403 | Authentication / authorisation failure. |
| 404 | Model/group not found. |
| 409 | `a variant with this credential already exists in the model group`. |
| 500 | Database error. |

### 3.2 Credentials

> **Soft delete:** the delete endpoints for this section's resources are logical deletes — the row is retained in the database with `deleted_at` set (not physically removed) and can be recovered by ops.

Upstream credentials group one or more secrets and are referenced by a model's `credential_id`. The upstream key comes only from the credential's first `location=header` secret, resolved live at forward time (no snapshot); model rows store no `api_key`. A missing, disabled, undecryptable or header-less credential makes that candidate unavailable: the gateway routes around it within the candidate list, and only when every candidate is unusable does the request fail with `500 internal server error`.

Credential objects returned by the API:

| Field | Type | Notes |
|-------|------|-------|
| `id` | integer | Server-assigned. |
| `name` | string | Unique after trimming and case-insensitive comparison. |
| `description` | string | |
| `secrets` | array | Secret items; `value` is always a mask. |
| `enabled` | bool | A disabled credential makes the referencing candidate unavailable at forward time; the gateway routes around it within candidates. |
| `model_refs` | integer | Read-only. Number of upstream `ai_model` rows (`model_type='up'`) that reference this credential. |
| `mcp_refs` | integer | Read-only. Number of `mcp_servers` rows that reference this credential. |
| `agent_refs` | integer | Read-only. Number of `agents` rows that reference this credential. |
| `created_at` / `updated_at` | string | RFC 3339 timestamps. |

Secret item objects:

| Field | Type | Notes |
|-------|------|-------|
| `key` | string | Header name. |
| `value` | string | Masked on read: first 2 + `*`*(n-4) + last 2 for values longer than 4; an all-`*` mask for shorter values. |
| `location` | string | Only `header` is supported; omitted/empty is normalised to `header`. |

#### POST /admin/credentials

| Field | Type | Required | Default | Notes |
|-------|------|----------|---------|-------|
| `name` | string | **yes** | — | Must be non-empty after trimming. Unique after trimming and case-insensitive comparison; duplicate yields `400 credential name already exists`. |
| `description` | string | no | `""` | |
| `secrets` | array | no | none | Each item needs a non-empty `key`; `location` must be `header`. |
| `enabled` | bool | no | `true` | |

```bash
curl -X POST http://127.0.0.1:8080/admin/credentials \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "zhipu-prod",
    "description": "production upstream key",
    "secrets": [{"key": "Authorization", "value": "Bearer <UPSTREAM_KEY>", "location": "header"}]
  }'
```

Response `201 Created` — a credential object with masked `secrets`.

| Status | Condition |
|--------|-----------|
| 201 | Created. |
| 400 | Invalid JSON; empty `name`; duplicate `name` (`credential name already exists`); a secret with an empty `key` or a `location` other than `header`. |
| 500 | Database error. |

#### GET /admin/credentials

```json
{"credentials": [ /* credential objects, secrets masked */ ]}
```

#### GET /admin/credentials/{id}

Response `200 OK` — a single credential object (secrets masked). `404 credential not found` when absent.

#### PUT /admin/credentials/{id}

Partial update.

| Field | Type | Notes |
|-------|------|-------|
| `name` | string | Rejected with `400` if empty. When the trimmed name differs from the current name it must be unique after trimming and case-insensitive comparison, excluding this credential itself; duplicate yields `400 credential name already exists`. |
| `description` | string | |
| `secrets` | array | When present, **replaces** all secrets. Omit the field to leave them untouched. |
| `enabled` | bool | |

Response `200 OK` — the updated credential object.

#### DELETE /admin/credentials/{id}

Deletes the credential. If any model, MCP server or Agent still references it, the request is rejected with `409` and a message naming the reference count (`credential is referenced by N model(s); detach them before deleting`, `credential is referenced by N mcp server(s); detach them before deleting`, or `credential is referenced by N agent(s); detach them before deleting`):

```json
{
  "error": {
    "message": "credential is referenced by 2 model(s); detach them before deleting",
    "type": "error",
    "code": 409
  }
}
```

Detach the models (set their `credential_id` to `0` or another credential), MCP servers and Agents first.

| Status | Condition |
|--------|-----------|
| 200 | Deleted (`{"ok": true}`). |
| 404 | Credential not found. |
| 409 | Still referenced by one or more models, MCP servers or Agents. |

### 3.3 Keys

> **Soft delete:** the delete endpoints for this section's resources are logical deletes — the row is retained in the database with `deleted_at` set (not physically removed) and can be recovered by ops.

Data-plane keys (`sk-ag-…`) owned by a user and optionally bound to a set of downstream service models.

For a `group_admin`, this section exposes only keys owned by projects inside its groups:
list/get/update/delete/rotate return `404 key not found` for keys owned by normal users or
out-of-scope projects. `POST /admin/keys` requires the owner to be an in-scope project and
`group_id` to equal that project's `group_id` (`403 insufficient permission` /
`400 group_id must match the project's group_id`). `PUT /admin/keys/{id}` also rejects
`mcp_servers` or `agents` (even `[]`) from a `group_admin` with
`403 group_admin cannot update mcp_servers or agents`.

Key objects returned by the API:

| Field | Type | Notes |
|-------|------|-------|
| `id` | integer | Server-assigned. |
| `name` | string | |
| `user_id` | integer | Owning user ID. |
| `group_id` | integer | Optional group, `0` when unset. |
| `proxy_token_prefix` | string | Display prefix, e.g. `sk-ag-abcd1234…wxyz`. |
| `max_tokens` | integer | Request-side cap; `<= 0` means unlimited. |
| `rpm_limit` | integer | Key-wide requests per minute; `0` = unlimited. |
| `tpm_limit` | integer | Key-wide tokens per minute; `0` = unlimited. |
| `max_parallel_requests` | integer | Key-wide maximum concurrent in-flight requests; `0` = unlimited. |
| `model_rpm_limit` | object | Per-downstream-model requests per minute, keyed by downstream `ai_model.name` (`model_type='down'`); only non-zero entries, `{}` when unconfigured. |
| `model_tpm_limit` | object | Per-downstream-model tokens per minute, keyed by downstream `ai_model.name` (`model_type='down'`); only non-zero entries, `{}` when unconfigured. |
| `token_quota_rules` | string | Per-key period quota as normalised rule JSON; `""` = no key-level limit. Read-only on the user plane. Rules may include the optional `soft_limit` (see "Hierarchy budgets and rate limits" in §2). |
| `enabled` | bool | Disabled keys fail data-plane authentication with `401`. |
| `expires_at` | string / null | Optional expiry (RFC 3339, UTC); `null` = never expires. |
| `expired_at` | string / null | First observed rejection after expiry; `null` = not recorded. |
| `created_at` / `updated_at` | string | RFC 3339 timestamps. |
| `bindings` | array | Binding views (`[]` when none). |
| `mcp_servers` | array | MCP server grants (`[]` when none); see below. |
| `agents` | array | Agent grants (`[]` when none); see below. |
| `token` | string | **Only** present in the create and rotate responses. |

Binding view objects — a binding only expresses **visibility** (which downstream service models this
key may call); routing to upstream rows is a property of the service model, not the binding:

| Field | Type | Notes |
|-------|------|-------|
| `service_model_id` | integer | Referenced downstream service model ID; `0` is the wildcard item. |
| `name` | string | Downstream service model `name`; `"*"` for the wildcard item. |
| `name_key` | string | Normalised match key. |
| `display_name` | string | Display name. |
| `description` | string | Description. |
| `enabled` | bool | Whether the downstream service model is enabled. |
| `context_window` | integer | Declared capability. |
| `max_output_tokens` | integer | Declared capability. |
| `supports_image` | bool | Declared capability. |
| `effort_levels` | string | Declared capability (comma-separated ladder). |

For a key with the wildcard binding, the `bindings` view starts with
`{service_model_id: 0, name: "*", enabled: true}` (all other fields zero); detail and list
responses agree.

MCP grant view objects (`mcp_servers[]`):

| Field | Type | Notes |
|-------|------|-------|
| `server_id` | integer | Referenced MCP server ID. |
| `name` | string | Server name; filled in from server configuration, read-only on requests. |
| `prefix` | string | Tool-name prefix; filled in from server configuration, read-only on requests. |
| `allowed_tools` | array | Allowed upstream tool names for that server; `[]` = all tools, still bounded by the server-level allow/deny lists. |

Agent grant view objects (`agents[]`):

| Field | Type | Notes |
|-------|------|-------|
| `agent_id` | integer | Referenced Agent ID. |
| `name` | string | Agent name; filled in from the Agent configuration, read-only on requests. |

#### POST /admin/keys

| Field | Type | Required | Default | Notes |
|-------|------|----------|---------|-------|
| `name` | string | no | `""` | |
| `user_id` | integer | **yes** | — | Must reference an existing user; otherwise `400 user_id does not exist`. |
| `group_id` | integer | no | `0` | |
| `max_tokens` | integer | no | `0` | `<= 0` means no cap. |
| `rpm_limit` | integer | no | `0` | Key-wide requests per minute; `0` = unlimited. Negative → `400 rpm_limit must not be negative`. |
| `tpm_limit` | integer | no | `0` | Key-wide tokens per minute; `0` = unlimited. Negative → `400 tpm_limit must not be negative`. |
| `max_parallel_requests` | integer | no | `0` | Key-wide maximum concurrent in-flight requests; `0` = unlimited. Negative → `400 max_parallel_requests must not be negative`. |
| `model_rpm_limit` | object | no | `{}` | Map of downstream model name (`ai_model.name` of a `down` row) → requests per minute; `0` = unlimited for that model. Negative values, empty keys and unknown downstream names yield `400`. |
| `model_tpm_limit` | object | no | `{}` | Map of downstream model name (`ai_model.name` of a `down` row) → tokens per minute; `0` = unlimited for that model. Negative values, empty keys and unknown downstream names yield `400`. |
| `token_quota_rules` | string | no | `""` | Per-key period quota (rule array JSON, validated and normalised). `""` = no key-level limit; `"[]"` = explicitly unlimited. |
| `expires_at` | string | no | `null` | RFC 3339 timestamp; omitted/`null` = never expires. An unparsable value is rejected with `400 expires_at must be an RFC3339 timestamp`. |
| `bindings` | array | no | none | See below. |

Each binding object:

| Field | Type | Required | Notes |
|-------|------|----------|-------|
| `service_model_id` | integer | **yes** | Either `> 0` and referencing an existing downstream service model, or `0` for all enabled downstream models (including future ones); `0` must be exclusive. |

Bindings are a **set** of downstream service model IDs: `[]` means "can call nothing". `0` is an
exclusive wildcard sentinel for all enabled downstream models (including future ones), resolved
at request time; it cannot be mixed with other IDs or repeated. A duplicate ID returns
`duplicate service model binding: service_model_id N` (including `N=0`); mixing `0` with a
positive ID returns `service_model_id 0 must be exclusive`. There is no `role`, `sort_order` or
per-binding `api_key`.

Note: the per-user `settings.user_key_limit` applies to the self-service API (§4.4), **not** to admin-created keys.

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

Response `201 Created` — a key object whose `token` field holds the one-time plaintext (`sk-ag-…`). This is the only time it is returned besides rotation.

| Status | Condition |
|--------|-----------|
| 201 | Created. |
| 400 | Invalid JSON; unknown `user_id`; unknown `service_model_id`; duplicate binding (`duplicate service model binding: service_model_id N`); `0` mixed with positive IDs (`service_model_id 0 must be exclusive`); negative rate limits (`rpm_limit must not be negative` / `tpm_limit must not be negative` / `max_parallel_requests must not be negative` / `model_rpm_limit must not be negative` / `model_tpm_limit must not be negative`); empty map keys (`model_rpm_limit key must not be empty`); unknown downstream name (`unknown service model "…"`). |
| 401 / 403 | Authentication / authorisation failure. |
| 500 | Database error. |

#### GET /admin/keys

Response `200 OK`:

```json
{"keys": [ /* key objects, without token */ ]}
```

#### GET /admin/keys/{id}

Response `200 OK` — a single key object (no `token`). `404 key not found` when absent.

#### PUT /admin/keys/{id}

Partial update.

| Field | Type | Notes |
|-------|------|-------|
| `name` | string | |
| `max_tokens` | integer | |
| `rpm_limit` | integer | `>= 0`; `0` = unlimited. Negative → `400 rpm_limit must not be negative`. |
| `tpm_limit` | integer | `>= 0`; `0` = unlimited. Negative → `400 tpm_limit must not be negative`. |
| `max_parallel_requests` | integer | `>= 0`; `0` = unlimited. Negative → `400 max_parallel_requests must not be negative`. |
| `model_rpm_limit` | object | When present, **replaces the whole RPM metric** for all downstream models (per-metric whole replacement); `{}` clears it. Map keys are downstream model names (`ai_model.name` of a `down` row), values `>= 0` (`0` = unlimited). Omit to leave it untouched. |
| `model_tpm_limit` | object | When present, **replaces the whole TPM metric** for all downstream models (per-metric whole replacement); `{}` clears it. Map keys are downstream model names (`ai_model.name` of a `down` row), values `>= 0` (`0` = unlimited). Omit to leave it untouched. |
| `token_quota_rules` | string | `""` clears the key-level quota; otherwise a valid rule array (validated and normalised). |
| `enabled` | bool | |
| `expires_at` | string / null | An RFC 3339 value sets a new expiry (and clears `expired_at`); an explicit `null` clears both; anything else is `400`. |
| `bindings` | array | When present, **replaces** all bindings; `[]` clears them (can call nothing). `[{service_model_id: 0}]` sets the wildcard (all enabled downstream models, including future ones), and `0` must be exclusive; duplicates or mixes are rejected with `400` as above. Omit the field to leave bindings untouched. |
| `mcp_servers` | array | When present, **replaces** all MCP server grants; `[]` clears them. Omit to leave them untouched. Each item needs only `server_id` and `allowed_tools`; `name` / `prefix` are ignored. An unknown server yields `400 mcp server not found`. |
| `agents` | array | When present, **replaces** all Agent grants; `[]` clears them. Omit to leave them untouched. Each item needs only `agent_id`; `name` is ignored. An unknown agent yields `400 agent not found`. |

`user_id` and `group_id` are not updatable.

`group_admin` cannot submit `mcp_servers` or `agents` (even `[]`); doing so returns
`403 group_admin cannot update mcp_servers or agents`.

```bash
curl -X PUT http://127.0.0.1:8080/admin/keys/1 \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"enabled": false, "bindings": []}'
```

Response `200 OK` — the updated key object (no `token`).

| Status | Condition |
|--------|-----------|
| 200 | Updated. |
| 400 | Invalid JSON; invalid binding set; invalid MCP grant set or unknown server; negative rate/concurrency limits (`rpm_limit must not be negative` / `tpm_limit must not be negative` / `max_parallel_requests must not be negative`), empty map keys or unknown downstream names in `model_rpm_limit` / `model_tpm_limit` (`... must not be negative`, `model_..._limit key must not be empty`, `unknown service model "…"`); invalid id. |
| 403 | `group_admin` submitted `mcp_servers` or `agents` (even `[]`) — `group_admin cannot update mcp_servers or agents`. |
| 404 | Key not found. |

#### DELETE /admin/keys/{id}

Deletes the key and its bindings. Response `200 OK`:

```json
{"ok": true}
```

#### POST /admin/keys/{id}/rotate

Issues a new `sk-ag-` credential and invalidates the old one immediately. The key's bindings and settings are preserved.

Response `200 OK` — the key object with a fresh one-time `token`.

| Status | Condition |
|--------|-----------|
| 200 | Rotated. |
| 400 | Invalid id. |
| 404 | Key not found. |

### 3.4 Users

> **Soft delete:** the delete endpoints for this section's resources are logical deletes — the row is retained in the database with `deleted_at` set (not physically removed) and can be recovered by ops.

Users hold access tokens (`gk-…`) used to authenticate on the admin plane (when `role=admin`, or on department-scoped routes when `role=group_admin`) and the user plane. A user's access token is generated and rotated only by that user through `POST /api/user/token` (§4.7); creating a user never issues one. Project principals (`type=project`) live in the same `users` table but are managed through the `/admin/projects` endpoints below; the endpoints in this section only list and write normal users.
 Accounts with `role=project_admin` are ordinary users (`type=user`) that a system administrator binds to projects through `/admin/projects/{id}/admins` (see Projects below); they access only the user plane and cannot access `/admin/*`.

User objects returned by the API:

| Field | Type | Notes |
|-------|------|-------|
| `id` | integer | Server-assigned. |
| `username` | string | Login username (unique case-insensitively among active regular users). |
| `display_name` | string | Display name; `""` when unset. |
| `type` | string | Always `user` on the user endpoints; project rows are served by `/admin/projects` (see Projects below). |
| `role` | string | `admin`, `group_admin`, `project_admin`, or `user`. |
| `group_id` | integer | `0` when unset. |
| `email` | string | Login email, trimmed and lowercased; `""` when unset. |
| `has_password` | bool | Whether a login password is set. The password and its hash are never returned. |
| `enabled` | bool | Disabled users fail authentication with `401`, and their data-plane keys return `401 invalid API key` while disabled. |
| `token_quota_rules` | string | Per-user personal budget rule JSON; `""` means unconfigured (fall back to group member default rules, then `settings.default_token_quota_rules`). |
| `rpm_limit` | integer | User-wide requests per minute (`0` = unlimited). |
| `tpm_limit` | integer | User-wide tokens per minute (`0` = unlimited). |
| `max_parallel_requests` | integer | User-wide maximum concurrent in-flight requests (`0` = unlimited). |
| `allowed_model_ids` | array of integer | Downstream service model IDs the member may use; `[]` = not restricted. The effective set is `allowed_model_ids` intersected with the effective group allowlist (`cap ∩ allocation` along the active ancestor chain). |
| `created_at` / `updated_at` | string | RFC 3339 timestamps. |

#### POST /admin/users

| Field | Type | Required | Default | Notes |
|-------|------|----------|---------|-------|
| `username` | string | no | `""` | Login username; unique (case-insensitively) among active regular users. Duplicate → `409 username already exists`. |
| `display_name` | string | no | `""` | Display name. |
| `type` | string | no | `user` | `user` only; any other value (including `project`) returns `400 type must be user`. Create projects with `POST /admin/projects`. |
| `role` | string | no | `user` | Must be `admin`, `group_admin`, `project_admin`, or `user`. |
| `group_id` | integer | no | `0` | |
| `enabled` | bool | no | `true` | |
| `token_quota_rules` | string | no | `""` | Omitted/empty = unconfigured. Otherwise a valid rule JSON array (validated and normalised). |
| `rpm_limit` | integer | no | `0` | User-wide requests per minute. Negative → `400 rpm_limit must not be negative`. |
| `tpm_limit` | integer | no | `0` | User-wide tokens per minute. Negative → `400 tpm_limit must not be negative`. |
| `max_parallel_requests` | integer | no | `0` | User-wide maximum concurrent requests. Negative → `400 max_parallel_requests must not be negative`. |
| `allowed_model_ids` | array of integer | no | none | Downstream service model allowlist; omitted/empty = not restricted, an unknown downstream model returns `400`. |
| `email` | string | yes | — | Login email (trimmed and lowercased, at most 254 bytes); required. Invalid → `400 invalid email`; duplicate → `409 email already exists`. |
| `password` | string | yes | — | Login password (8–128 bytes); write-only, never echoed in responses or logs. |

```bash
curl -X POST http://127.0.0.1:8080/admin/users \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"username": "alice", "role": "user", "email": "alice@example.com", "password": "your-password"}'
```

Response `201 Created` — the created user object; no access token is issued (the user generates one through `POST /api/user/token`).

| Status | Condition |
|--------|-----------|
| 201 | Created. |
| 400 | Invalid JSON; invalid `role`; `type` other than empty/`user` (`type must be user`); invalid `token_quota_rules`; negative limits; missing or invalid email; missing password or length outside 8–128 bytes. |
| 409 | The email or username is already used by another user. |
| 500 | Database error. |

#### GET /admin/users

Response `200 OK`; only normal users (`type=user`) are returned — project rows are excluded:

```json
{"users": [ /* user objects, without token */ ]}
```

`admin` receives all normal users. A `group_admin` receives only normal users
(`role=user`) inside its bound groups and their descendants. Optional query parameters
(effective for `group_admin` only):

| Parameter | Type | Description |
|---|---|---|
| `q` | string | Case-insensitive username substring filter. |
| `unassigned` | `1` | Return only users with `group_id=0`, filtered by `q` when present. |

There is no single-user `GET /admin/users/{id}` endpoint.

#### PUT /admin/users/{id}

Partial update.

| Field | Type | Notes |
|-------|------|-------|
| `username` | string | Login username; unique case-insensitively among active regular users. Duplicate → `409 username already exists`. |
| `display_name` | string | Display name; omitted leaves it unchanged. |
| `role` | string | Must be `admin`, `group_admin`, `project_admin`, or `user`. |
| `group_id` | integer | |
| `enabled` | bool | |
| `token_quota_rules` | string | `""` clears the personal rules (fall back to group default rules → site default). |
| `rpm_limit` | integer | `>= 0`; `0` = unlimited. Negative → `400 rpm_limit must not be negative`. |
| `tpm_limit` | integer | `>= 0`; `0` = unlimited. Negative → `400 tpm_limit must not be negative`. |
| `max_parallel_requests` | integer | `>= 0`; `0` = unlimited. Negative → `400 max_parallel_requests must not be negative`. |
| `allowed_model_ids` | array of integer | Downstream model allowlist; explicit `[]` clears it. |
| `email` | string | Login email; omitted or empty leaves it unchanged. An account with no password yet must receive `email` and `password` together. Invalid → `400 invalid email`; duplicate → `409 email already exists`. |
| `password` | string | New login password (8–128 bytes); setting it revokes all of that user's sessions. |

`type` is immutable on update (a `type` field in the body is ignored). The endpoints in this
section only operate on normal users: an id that names a project row returns `404 user not found`
(and an id that names no row does too).

For a `group_admin`, update is allowed only for normal members (`role=user`)
inside the bound groups and their descendants; other targets return `403 insufficient permission`.
A `group_admin` cannot change `role` (`403 group_admin cannot change role`) or move a member
outside its scope (`403 group must be within your scope`). Creating and deleting users remain
`admin`-only.
Setting `enabled: false` also revokes all of the user's sessions and makes every data-plane key
owned by that user return `401 invalid API key` until the user is re-enabled.

Response `200 OK` — the updated user object (no `token`). `404 user not found` when absent.

#### DELETE /admin/users/{id}

Deletes the user and cascades to that user's keys and their bindings. Historical usage logs are retained.
An id that names a project row returns `404 user not found`; delete projects through
`DELETE /admin/projects/{id}`.

Response `200 OK`:

```json
{"ok": true}
```

#### Projects

Projects are quota, rate-limit and concurrency principals stored in the same `users` table as
`type=project` rows (`role=user`, no usable access token). Data-plane keys belong
to a project through `api_keys.user_id` = the project `id`, exactly as for a user. The endpoints
below are the only management surface for them: `/admin/users` neither lists nor accepts projects.
Deleting a project cascades to its keys and their bindings; historical usage logs are retained.

A `group_admin` sees only projects whose `group_id` is inside its authorised groups and may
create/update/delete within that scope. A `group_admin` create must set `group_id` to an
in-scope group (`400 group_id is required` when omitted, `403 group must be within your scope`
when out of scope); updates may not move a project out of scope. Out-of-scope projects respond
as `404 project not found`.

An account with `role=project_admin` can be bound to one or more projects through the
administrator endpoints below; it may then target those projects from the user plane with
`?project_id=` (§4.9) to read the project's information, quota and usage and to manage the
project's keys. Project configuration and the binding itself remain system-admin only, and a
`group_admin` cannot access this configuration. Bindings are removed automatically when the
project or the bound account is deleted.

Project objects returned by the API (they omit `token`, `role` and `type`):

| Field | Type | Notes |
|-------|------|-------|
| `id` | integer | Server-assigned; also the `user_id` of the project's keys. |
| `name` | string | Maps to `users.username`. |
| `group_id` | integer | `0` when unset. |
| `enabled` | bool | Whether the project is enabled (stored on `users.enabled`); while disabled, its data-plane keys return `401 invalid API key`. |
| `token_quota_rules` | string | Per-project budget rule JSON; `""` means unconfigured (fall back to group member default rules, then `settings.default_token_quota_rules`). |
| `rpm_limit` | integer | Project-wide requests per minute (`0` = unlimited). |
| `tpm_limit` | integer | Project-wide tokens per minute (`0` = unlimited). |
| `max_parallel_requests` | integer | Project-wide maximum concurrent in-flight requests (`0` = unlimited). |
| `allowed_model_ids` | array of integer | Downstream service model allowlist for project-owned keys; `[]` = not restricted. |
| `cost_spike_multiplier` | number \| null | Cost-spike alert multiplier override for this project; `null` = inherit `settings.cost_spike_multiplier`. Always present in responses. |
| `cost_spike_min_amount` | integer \| null | Cost-spike alert minimum amount override for this project (whole settlement-currency units); `null` = inherit `settings.cost_spike_min_amount`. Always present in responses. |
| `created_at` / `updated_at` | string | RFC 3339 timestamps. |

##### GET /admin/projects

Response `200 OK`; only `type=project` rows, ordered by ascending `id`:

```json
{"projects": [ /* project objects */ ]}
```

There is no single-project read endpoint.

##### POST /admin/projects

| Field | Type | Required | Default | Notes |
|-------|------|----------|---------|-------|
| `name` | string | yes | — | Trimmed; empty or whitespace-only → `400 name is required`. |
| `group_id` | integer | no | `0` | |
| `enabled` | bool | no | `true` | |
| `token_quota_rules` | string | no | `""` | Omitted/empty = unconfigured. Otherwise a valid rule JSON array (validated and normalised). |
| `rpm_limit` | integer | no | `0` | Negative → `400 rpm_limit must not be negative`. |
| `tpm_limit` | integer | no | `0` | Negative → `400 tpm_limit must not be negative`. |
| `max_parallel_requests` | integer | no | `0` | Negative → `400 max_parallel_requests must not be negative`. |
| `allowed_model_ids` | array of integer | no | none | Downstream model allowlist; omitted/empty = not restricted. |

`type` and `role` in the body are ignored: project rows are always `type=project`, `role=user`, and
never receive a usable access token (no `token` is returned).

Response `201 Created` — the created project object.

##### PUT /admin/projects/{id}

Partial update of `name`, `group_id`, `enabled`, `token_quota_rules` (`""` clears it), `rpm_limit`,
`tpm_limit`, `max_parallel_requests` and `allowed_model_ids`, with the same validation as create.

Response `200 OK` — the updated project object. `400 invalid project id` for a non-numeric or zero id;
`404 project not found` when the id is absent **or names a normal user** (the two APIs never cross
over).

`PUT` also accepts the two cost-alert override fields `cost_spike_multiplier` (number, 1..1000) and
`cost_spike_min_amount` (integer, `>= 0`): omitted keeps the current override, explicit `null`
clears it (once both fields are `null` the override row is dropped), and a number replaces it. Only
a system administrator may send either field — a `group_admin` submitting either one, even `null`,
gets `403 only admin can update cost alert overrides`; invalid values return `400`
(`cost_spike_multiplier must be a number`, `cost_spike_multiplier must be between 1 and 1000`,
`cost_spike_min_amount must be an integer`, `cost_spike_min_amount must not be negative`).
`POST /admin/projects` ignores override fields; create the project, then set them with `PUT`. See
§3.19 for how overrides are applied.

##### DELETE /admin/projects/{id}

Deletes the project, cascades to that project's keys and their bindings, and retains historical usage
logs.

Response `200 OK`:

```json
{"ok": true}
```

`400 invalid project id` for a non-numeric or zero id; `404 project not found` when the id is absent
or names a normal user.

##### GET /admin/projects/{id}/admins

Admin-only. Returns the project's bound project administrators, ordered by user id ascending.
Bindings whose user no longer exists are skipped:

```json
{"admins": [{"id": 5, "username": "proj-admin", "role": "project_admin"}]}
```

`400 invalid project id` for a non-numeric or zero id; `404 project not found` when the row is
absent or is not a `type=project` row.

##### PUT /admin/projects/{id}/admins

Admin-only full replacement. Request body: `{"user_ids": [5, 6]}` — `user_ids` is required
(missing or `null` returns `400 user_ids is required`) and `[]` clears all bindings. Every user
must exist (`400 user N not found`), be an ordinary user (`type=user`), and currently have role
`project_admin` (otherwise `400 user N must have role project_admin`). The replacement runs in
one transaction and is audited on the `project` resource (`admins` before/after values).
Returns the replaced `admins` list in the same shape as the `GET` response.

### 3.5 Groups

> **Soft delete:** the delete endpoints for this section's resources are logical deletes — the row is retained in the database with `deleted_at` set (not physically removed) and can be recovered by ops.

Groups form a tree (`parent_group_id`; `0` means a root group). Groups carry an optional shared
budget (`global_token_quota_rules`) and member default budget rules (`token_quota_rules`). A user
is assigned to a group through `user.group_id`. During a data-plane quota check each group budget
is evaluated along the key group's active ancestor chain from root to leaf, counted per ancestor
subtree (the group plus all descendants), on top of the Org budget (it no longer overrides the Org
rules), while a user's own rules fall back personal → the first configured group member default
walking up the group chain → global default (see "Hierarchy budgets and rate limits" in §2).
Groups can also set `rpm_limit` / `tpm_limit` / `max_parallel_requests`; these are member default
caps inherited along the active ancestor chain (non-zero minimum), applied to keys created with
this group id or any descendant group id.

Groups also carry the department-admin (`group_admin`) RBAC fields: `allowed_model_ids` and
system-admin caps (`allowed_model_ids_cap`, `member_token_quota_cap`, `shared_token_quota_cap`,
`rpm_limit_cap`, `tpm_limit_cap`, `max_parallel_requests_cap`). Caps are writable only by an
`admin`; a `group_admin` may edit allocations (`name`, `token_quota_rules`,
`global_token_quota_rules`, `rpm_limit`, `tpm_limit`, `max_parallel_requests`,
`allowed_model_ids`) of groups in scope. The effective values are computed at runtime:
quota caps are appended as an extra rule layer, rate/concurrency caps take the non-zero minimum
along the active ancestor chain, and the group model allowlist is
`allowed_model_ids_cap ∩ allowed_model_ids` along that chain. A `group_admin` list/get/quota
only sees bound groups and their descendants; group create/delete and administrator binding
remain `admin`-only.

Group objects returned by the API:

| Field | Type | Notes |
|-------|------|-------|
| `id` | integer | Server-assigned. |
| `name` | string | |
| `parent_group_id` | integer | Parent group id; `0` = root group. The tree is an adjacency list and writes are validated to stay acyclic. |
| `token_quota_rules` | string | JSON **text** containing member default budget rules. `""` or invalid JSON means **unconfigured** (fall back to the global default); `"[]"` means explicitly unlimited and stops the fallback; otherwise the normalised rule JSON. |
| `global_token_quota_rules` | string | Group shared budget rules: `""` or invalid JSON = unconfigured; `"[]"` = explicitly unlimited; otherwise evaluated along the key group snapshot's active ancestor chain, counted per ancestor subtree. Applies together with the Org rules. |
| `rpm_limit` | integer | Member default requests per minute (non-zero minimum along the active ancestor chain); `0` = unlimited. |
| `tpm_limit` | integer | Member default tokens per minute (same inheritance); `0` = unlimited. |
| `max_parallel_requests` | integer | Member default maximum concurrent in-flight requests (same inheritance); `0` = unlimited. |
| `allowed_model_ids` | integer[] | Downstream service model IDs allowed for group members; `[]` = no extra restriction. |
| `allowed_model_ids_cap` | integer[] | Admin-only ceiling for the group allowlist; `[]` = no ceiling. |
| `member_token_quota_cap` | string | Admin-only hard-ceiling rules JSON for member budgets; `""` = no ceiling. |
| `shared_token_quota_cap` | string | Admin-only hard-ceiling rules JSON for the group shared budget; `""` = no ceiling. |
| `rpm_limit_cap` | integer | Admin-only RPM ceiling; `0` = no ceiling. |
| `tpm_limit_cap` | integer | Admin-only TPM ceiling; `0` = no ceiling. |
| `max_parallel_requests_cap` | integer | Admin-only concurrency ceiling; `0` = no ceiling. |
| `cost_spike_multiplier` | number \| null | Cost-spike alert multiplier override for this group; `null` = inherit `settings.cost_spike_multiplier`. Always present in responses. |
| `cost_spike_min_amount` | integer \| null | Cost-spike alert minimum amount override for this group (whole settlement-currency units); `null` = inherit `settings.cost_spike_min_amount`. Always present in responses. |
| `created_at` / `updated_at` | string | RFC 3339 timestamps. |

#### POST /admin/user-groups

| Field | Type | Required | Default | Notes |
|-------|------|----------|---------|-------|
| `name` | string | no | `""` | |
| `parent_group_id` | integer | no | `0` | Parent group id; a missing or soft-deleted parent returns `400 parent group not found`. |
| `token_quota_rules` | string | no | `""` | Omitted/empty = unconfigured. Otherwise must be a valid JSON array (rules are validated and normalised). |
| `global_token_quota_rules` | string | no | `""` | Optional group shared budget; same validation. When set (including `"[]"`), each active ancestor layer from root to leaf is checked against that ancestor's subtree usage. |
| `rpm_limit` | integer | no | `0` | Member default requests per minute; negative → `400 rpm_limit must not be negative`. |
| `tpm_limit` | integer | no | `0` | Member default tokens per minute; negative → `400 tpm_limit must not be negative`. |
| `max_parallel_requests` | integer | no | `0` | Member default maximum concurrent requests; negative → `400 max_parallel_requests must not be negative`. |
| `allowed_model_ids` | integer[] | no | none | Group model allowlist; unknown downstream models return `400`. |
| `allowed_model_ids_cap` | integer[] | no | none | Admin-only allowlist ceiling. |
| `member_token_quota_cap` | string | no | `""` | Admin-only member budget ceiling rules JSON. |
| `shared_token_quota_cap` | string | no | `""` | Admin-only shared budget ceiling rules JSON. |
| `rpm_limit_cap` | integer | no | `0` | Admin-only RPM ceiling. |
| `tpm_limit_cap` | integer | no | `0` | Admin-only TPM ceiling. |
| `max_parallel_requests_cap` | integer | no | `0` | Admin-only concurrency ceiling. |

```bash
curl -X POST http://127.0.0.1:8080/admin/user-groups \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"name": "team-a", "token_quota_rules": "[{\"mode\":\"day\",\"limit\":1000000}]"}'
```

Response `201 Created` — a group object.

| Status | Condition |
|--------|-----------|
| 201 | Created. |
| 400 | Invalid JSON; `token_quota_rules` / `global_token_quota_rules` not a JSON array or failing rule validation; negative limits/caps; unknown downstream model ids; `parent_group_id` naming a missing group. |
| 500 | Database error. |

#### GET /admin/user-groups

```json
{"user_groups": [ /* group objects */ ]}
```

`admin` receives all groups; a `group_admin` receives its bound groups and their descendants.

#### GET /admin/user-groups/{id}

Response `200 OK` — a single group object. `404 group not found` when absent or outside a
`group_admin`'s scope.

#### GET /admin/user-groups/{id}/quota

Per-rule live view of the group's own `global_token_quota_rules`: usage is aggregated in real time
from `llm_usage_logs` across the whole subtree rooted at the group (the group itself plus all its
descendants). This view covers only the shared group budget; member default rules
(`token_quota_rules`) and the other tiers are not included. An unconfigured shared budget or an
empty rule list returns `usages: []`. A malformed id returns `400 invalid group id`; a missing or
deleted group, or one outside a `group_admin`'s scope, returns `404 group not found`.

Each `usages[]` entry has the same `RuleUsage` shape as the per-rule view in §4.2:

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

Partial update.

| Field | Type | Notes |
|-------|------|-------|
| `name` | string | |
| `parent_group_id` | integer | Omitted keeps the current parent; explicit `0` promotes the group to a root; a missing, self, or descendant parent returns `400`. |
| `token_quota_rules` | string | Same validation as create. |
| `global_token_quota_rules` | string | Same validation as create; `""` clears the shared budget. |
| `rpm_limit` | integer | `>= 0`; `0` = unlimited; negative → `400 rpm_limit must not be negative`. |
| `tpm_limit` | integer | `>= 0`; `0` = unlimited; negative → `400 tpm_limit must not be negative`. |
| `max_parallel_requests` | integer | `>= 0`; `0` = unlimited; negative → `400 max_parallel_requests must not be negative`. |
| `allowed_model_ids` | integer[] | Group model allowlist; explicit `[]` clears it. |
| `allowed_model_ids_cap` | integer[] | Admin-only allowlist ceiling; explicit `[]` clears it. |
| `member_token_quota_cap` | string | Admin-only member budget ceiling rules; `""` clears it. |
| `shared_token_quota_cap` | string | Admin-only shared budget ceiling rules; `""` clears it. |
| `rpm_limit_cap` | integer | Admin-only RPM ceiling. |
| `tpm_limit_cap` | integer | Admin-only TPM ceiling. |
| `max_parallel_requests_cap` | integer | Admin-only concurrency ceiling. |

Response `200 OK` — the updated group object.

For a `group_admin`, the list above is limited to `name`, `token_quota_rules`,
`global_token_quota_rules`, `rpm_limit`, `tpm_limit`, `max_parallel_requests` and
`allowed_model_ids`; submitting `parent_group_id` or any cap field returns `403 only admin can
update parent_group_id or quota and rate caps`. Allocations above a cap are not rejected at
write time; the cap is enforced at runtime.

`PUT` also accepts `cost_spike_multiplier` (number, 1..1000) and `cost_spike_min_amount` (integer,
`>= 0`) with the same omitted / `null` / numeric semantics as projects (§3.4). Either field is
admin-only: a `group_admin` submitting either one (even `null`) returns `403 only admin can update
cost alert overrides`, which is checked before the other admin-only fields.
`POST /admin/user-groups` ignores override fields; create the group, then set them with `PUT`.

#### POST /admin/user-groups/{id}/members

Adds an existing ordinary user to the group by setting `users.group_id` to `id`. Request body:
`{"user_id": N}` (required). Both `admin` and `group_admin` may call it; a `group_admin` may
only target in-scope groups and users that are unassigned or already inside its scope.

| Status | Condition |
|--------|-----------|
| 200 | Updated user object. |
| 400 | `invalid group id`, `user_id is required`, or the target is not an ordinary user (`type=user`, `role=user`). |
| 403 | The target user belongs to a group outside the caller's scope. |
| 404 | Group or user not found. |

#### DELETE /admin/user-groups/{id}/members/{user_id}

Removes an ordinary user from the group by setting `users.group_id` to `0`. Returns `{"ok": true}`.
A target that is not an ordinary user, or is not currently a member of the group, returns `400`;
an out-of-scope group returns `404`.

#### GET /admin/user-groups/{id}/admins

Admin-only. Returns the group's bound department administrators:

```json
{"admins": [{"id": 2, "username": "dept-admin", "role": "group_admin"}]}
```

`404 group not found` when the group does not exist.

#### PUT /admin/user-groups/{id}/admins

Admin-only full replacement. Request body: `{"user_ids": [2, 3]}` — `user_ids` is required and
`[]` clears all bindings. Every user must exist and currently have role `group_admin`
(otherwise `400`). Returns the replaced `admins` list in the same shape as the `GET` response.

#### DELETE /admin/user-groups/{id}

Returns `400 group has child groups` while the group still has active child groups; otherwise
deletes the group itself without cascading to users or keys. A user whose `group_id` now dangles
falls back to the global default rules.

Response `200 OK`:

```json
{"ok": true}
```

### 3.6 Usage queries

#### GET /admin/usage/summary

Aggregated token usage. Query parameters:

| Parameter | Type | Notes |
|-----------|------|-------|
| `group_by` | string | `date` (default), `model`, `key`, `user`, or `group`. |
| `start` / `end` | string | `YYYY-MM-DD`, interpreted in the business timezone; `end` includes the whole day. |
| `user_id` / `group_id` / `api_key_id` / `provider_model_id` / `service_model_id` | integer | Optional filters. `provider_model_id` is the upstream model that served the request; `service_model_id` is the downstream service model the request resolved to. |
| `include_descendants` | boolean | Only meaningful with `group_id`: when `true`, `group_id` matches that group's whole subtree (the group itself plus all descendants) instead of the single group. Default `false`. `true` without `group_id` returns `400 include_descendants requires group_id`; a non-boolean value returns `400 invalid include_descendants`. |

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

The `date` field is present only when `group_by=date`. When `group_by=date` with both `start` and `end` explicitly provided as a valid range (`start` <= `end`) spanning at most 366 days inclusive, missing dates in the range are returned as zero-valued rows in ascending date order; otherwise only dates with data are returned. `rows` is `[]` when there is no data.

Money fields (details in §3.10; all amounts are decimal strings in nanos):

| Field | Notes |
|-------|-------|
| `cost_platform_nanos` | Settlement amount in nanos of `platform_currency` (decimal string). Already normalised at accounting time, so it adds up across any grouping. |
| `cost_vendor_nanos` | Model-currency amount in nanos (decimal string). **Meaningful only when `group_by=model`** — other groupings may span currencies, so it is always `"0"` there. |
| `currency` | Currency of the row's amounts. Only unique for `group_by=model`; otherwise it is `MAX(currency)`. |
| `mixed_currency` | Present as `true` when the row spans several pricing currencies; treat the amounts per model then. |
| `total_cost_platform_nanos` / `platform_currency` | Envelope-level sum of the returned rows (nanos decimal string), in the platform settlement currency. |

#### GET /admin/usage/logs

Per-request usage details, newest first. Accepts the same time-range and id filters as `summary`, plus `page` (default 1) and `page_size` (default 50, capped at 500).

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

`agent` is the canonical name resolved from the full request `User-Agent` by the current
`settings.agent_ua_rules` rules (for example `codex`, `dsh`, or a plain product token such as
`curl`): rules are tried in configuration order and the first one that yields a non-empty name
wins; a capture-mode rule uses the text of its single capture group (normalized to ASCII
lowercase, RFC 9110 product token characters only, at most 64 bytes), and a fixed-name rule uses
its name (already validated as a canonical name when saved). When no rule matches, the
`User-Agent` is missing or the rule list is empty, the value is `""`. Rule changes never rewrite
historical rows; rows written before this field existed also carry `""`.

Errors on both: `400` for an invalid date, `group_by`, or id filter; `500` on a database error.

#### GET /admin/usage/turns

Usage aggregated by turn: a turn is all LLM calls triggered by one user ask. Turns are paginated
by the latest call time inside the turn, newest first; each turn's `calls` are ascending by time.

| Parameter | Type | Notes |
|-----------|------|-------|
| `start` / `end` / `user_id` / `group_id` / `api_key_id` / `provider_model_id` / `service_model_id` | — | Same names and semantics as `/admin/usage/logs`. `user_id` / `group_id` / `api_key_id` are turn-level ownership: a matched turn returns all of its calls (including internal routing calls, whose ownership fields are 0 and whose `count_toward_quota` is `false`); `provider_model_id` / `service_model_id` and `start` / `end` apply to calls, so only matching calls are returned and the turn summary is recomputed from them. |
| `page` / `page_size` | integer | `page` defaults to 1; `page_size` defaults to 50 (capped at 500). Invalid values return `400` (`invalid page` / `invalid page_size`). |

Ordering and pagination: turns are ordered by `MAX(created_at)` descending (ties broken by turn key
descending); the page of turns is selected first and their calls fetched afterwards. `calls` are
ordered by `created_at` ascending, ties broken by row id ascending.

Summary semantics: `call_count = len(calls)`; `success_count` counts 2xx calls and `failure_count`
the rest; the five token fields and `cost_platform_nanos` are sums over the turn's calls
(`cost_platform_nanos` is a decimal string); `started_at` is the earliest call's
`created_at - latency`, `ended_at` the latest `created_at`, and `duration_ms = ended_at - started_at`
(milliseconds, non-negative); the turn-level `api_key_id` / `user_id` / `group_id` come from the
earliest call with `api_key_id != 0`, falling back to the earliest call when all are 0.

`source` values: `header` (explicit `X-Conversation-Request-ID` request header; `turn_id` is the raw
header value), `inferred` (no turn header; inferred from the dsh session and the latest user ask),
`single` (single-call turn; legacy rows with an empty `turn_key` also map here even though their
stored `source` is empty). Legacy rows use `key` `r:<usage row id>` and an empty `turn_id`.
`currency` comes from `settings.platform_currency`; turn and call amounts use that currency.
DSH requests resolve the session from `X-Conversation-ID` /
`x-deepseek-harness-session-id`, then `session-id` / `session_id` / `x-client-request-id` /
`x-session-id`, then the request body `prompt_cache_key`. Inference ignores DSH-injected context
and notice messages and groups by the session's latest turn opener (a human ask, or a DSH notice /
agent message after the model's final reply); DSH auxiliary requests such as session titles,
summary repairs and compaction summaries are treated as `single`.

Each call additionally carries `endpoint` (the matched data-plane endpoint, empty when unclassified
or for internal calls) and `request_id` (the corresponding request-log row ID /
`X-AIGate-Request-Id`, usable to locate the call in `/admin/request-logs`; empty when requestlog was
not enabled or for legacy rows). All other call fields match the `/admin/usage/logs` row object.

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

Errors: `400` for an invalid date, id filter, or pagination value; `500` on a database error. The
legacy `/admin/usage/logs` and `/admin/usage/export` endpoints keep their fields and semantics;
`/api/user/usage/logs` keeps its pagination and isolation semantics with the service-model-safe
fields described in §4.3.

#### GET /admin/usage/export

Streams usage details (the same fields as `/admin/usage/logs`) as a downloadable file. Accepts the same time-range and id filters as `logs`; the export is streamed in batches (never loading the whole table into memory).

| Parameter | Type | Notes |
|-----------|------|-------|
| `format` | string | `csv` (default) or `json`. Anything else returns `400 format must be csv or json`. |
| `start` / `end` / `user_id` / `group_id` / `api_key_id` / `provider_model_id` / `service_model_id` | — | Same semantics as `/admin/usage/logs`. |

- `format=csv` → `text/csv` attachment with a header row (`id,api_key_id,user_id,group_id,provider_model_id,service_model_id,model,provider,agent,prompt_tokens,completion_tokens,total_tokens,prompt_cache_read_tokens,prompt_cache_write_tokens,status_code,latency,cost_vendor_nanos,cost_platform_nanos,created_at`).
- `format=json` → `{"logs": [ … ]}` streamed with the same row objects as `logs` (`agent`, `cost_vendor_nanos`, `cost_platform_nanos` and `currency` included).

Money amounts are **integer nanos** encoded as decimal digit strings in both formats (the CSV columns and JSON fields have the same names) — see §3.10 for the unit and the meaning of the two columns.

```bash
curl -OJ http://127.0.0.1:8080/admin/usage/export?format=csv&start=2026-09-01   -H "Authorization: Bearer <ADMIN_TOKEN>"
```

#### GET /admin/usage/dashboard

Per-dimension usage dashboard query. Only counted, quota-eligible requests (including failures) are included; the legacy `summary`/`logs`/`export` endpoints keep their fields and semantics.

| Parameter | Type | Notes |
|-----------|------|-------|
| `group_by` | string | `date` (default), `model`, `key`, `user`, `group`, `endpoint`, or `status_code`. |
| `start` / `end` | string | `YYYY-MM-DD`, interpreted in the business timezone; `end` includes the whole day; omitting both means no date bound; an invalid date or `start > end` returns `400`. |
| `provider_model_id` / `service_model_id` / `api_key_id` / `user_id` / `group_id` | integer | Optional exact filters; presence matters, so explicit `0` is a filter too (`group_id=0` = ungrouped, `service_model_id=0` = traffic without a resolved downstream model). A non-negative-integer value is required (`400` otherwise). |
| `endpoint` | string | Optional exact filter; presence matters, so `endpoint=` matches the empty endpoint (unclassified traffic). |
| `agent` | string | Optional exact filter for the canonical name resolved from the full request `User-Agent` by the current `settings.agent_ua_rules` rules (same semantics as the `agent` field of `/admin/usage/logs`). Accepted only with `group_by=agent` or `group_by=date` (either may also carry `endpoint`) and cannot be combined with the model/key/user/group id filters; other combinations return `400`. Presence matters, so `agent=` matches unknown agents (empty string). With `group_by=date` it yields that agent's daily trend. |
| `sort` | string | `cost` (default), `requests`, `tokens`, `success_rate`, or `dimension`. `date` and `status_code` are always ascending. |
| `order` | string | `asc` or `desc` (default). |
| `limit` / `offset` | integer | `limit` defaults to 50 (max 500), `offset` defaults to 0; both affect `rows` only. |

Table selection (one table answers each query; cross-class filters such as `group_by=key` with `group_id` return `400`): `date` alone or with `endpoint` reads `daily_usage_keys`; `date` with `agent` (optionally with `endpoint`) reads `daily_usage_agents`; `date` with one entity filter reads that entity's daily table; `model`/`key`/`user`/`group` read their own table; `endpoint` aggregates `daily_usage_keys`; `status_code` reads `daily_usage_errors` (failed requests only). `totals` and `row_count` always cover the full filtered set. When sorting by `success_rate`, rows without requests count as `0`.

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

Rows carry only the dimension field(s) selected by `group_by`: `date` for `date`; `provider_model_id` and `service_model_id` for `model`; `api_key_id` for `key`; `user_id` for `user`; `group_id` for `group`; `agent` for `agent`; `endpoint` for `endpoint`; and `date`, `endpoint`, `status_code` for `status_code`. Unselected dimension fields are omitted, and a selected dimension whose value is `0` or `""` is still serialized explicitly rather than omitted. `status_code` rows carry only `date`, `endpoint`, `status_code`, and `request_count`; their totals carry only `request_count`. `coverage_start` is the earliest date in the queried table, `null` when there is no data. `cost_platform_nanos` is a decimal string in settlement-currency nanos; the model currency is not returned here.

`GET /admin/usage/dashboard?group_by=agent` returns rows shaped `{"agent": "dsh", …metrics}` (with `agent: ""` for unknown agents), and `GET /admin/usage/dashboard?group_by=date&agent=dsh` returns that agent's daily trend (the rows carry no `agent` field).

#### GET /admin/usage/group-tree

Group-tree usage report: returns every active group (id ascending, zero-filled) with its own usage
(`direct`) and its subtree usage (`subtree`, i.e. the group plus all descendants, including
soft-deleted descendants). Ungrouped traffic (`group_id=0`) is excluded. Data comes from the
asynchronous `daily_usage_groups` rollup, with the same metrics as the usage dashboard.

| Parameter | Type | Notes |
|-----------|------|-------|
| `start` / `end` | string | `YYYY-MM-DD`, interpreted in the business timezone; `end` includes the whole day; omitting both means no date bound; an invalid date or `start > end` returns `400`. |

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

`direct` and `subtree` carry the same fields as `totals` of `/admin/usage/dashboard`:
`request_count`, `success_count`, `failure_count`, `prompt_tokens`, `completion_tokens`,
`total_tokens`, `prompt_cache_read_tokens`, `prompt_cache_write_tokens`, `latency_sum_ms`,
`timed_requests`, `cost_platform_nanos`. `coverage_start` is the earliest date in the rollup
table within the filter range, `null` when there is no data.

Errors: `400` for an invalid date; `500` on a database error.

#### GET /admin/usage/budgets

Bulk live view behind the admin budget page: returns the window and used amount of every rule
across the four budget tiers in one response. Requires the admin bearer token
(`Authorization: Bearer <ADMIN_TOKEN>`, see §3).

| List | Rule source | Usage scope |
|------|-------------|-------------|
| `global` | `settings.global_token_quota_rules` | The whole site |
| `groups[].usages` | `user_groups.global_token_quota_rules` | The group's whole subtree (the group itself plus all its descendants) |
| `users[].usages` | a normal user's explicit `token_quota_rules` | All usage of that user |
| `keys[].usages` | `api_keys.token_quota_rules` | That single key |

`users` lists normal users only (project principals are excluded) and reports only their explicit
personal rules — strategies inherited from the group member defaults or
`settings.default_token_quota_rules` never appear here. An entity whose rules are empty,
malformed or `[]` is still returned, with `usages: []`. The `groups`, `users` and `keys` arrays
are ordered by entity id ascending.

Response `200 OK`:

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

Each `usages[]` entry has the same `RuleUsage` shape as the per-rule view in §4.2. Errors: `500`
on a database error.

#### GET /admin/usage/reconciliation

Reconciliation report over the durable usage ledger (`llm_usage_logs`), quota reservations
(`quota_reservations` / `quota_reservation_items`) and the projection outbox (`usage_outbox`).
Requires the admin bearer token.

| Parameter | Type | Notes |
|-----------|------|-------|
| `start` / `end` | string | Optional half-open UTC interval `[start, end)`: `YYYY-MM-DD` in the business timezone (`end` includes the whole day) or an RFC 3339 timestamp. Invalid values return `400 invalid start` / `invalid end`; a reversed range returns `400 invalid time range`. **The interval filters only `ledger`** (by `llm_usage_logs.created_at`); `reservations` and `outbox` describe the state at query time and do not change with the range. |

Response `200 OK`:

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

- `ledger.rows` counts `llm_usage_logs` rows in the range; `count_toward_quota_rows` / `non_quota_rows` split them by `count_toward_quota`; `total_tokens` sums `total_tokens`; `total_cost_platform_nanos` sums `cost_platform_nanos` (decimal-string nanos in the platform settlement currency); `unpriced_rows` counts rows with `price_id = 0`.
- `reservations.status_counts` counts reservations by status (`active` / `settled` / `released` / `expired`). `active_reserved_amount` sums the item `reserved_amount` of reservations that are `active` and unexpired (`expires_at > now`). This is a diagnostic raw sum over all item rows: values from different buckets/scopes (`global` / group / user or project / key / `model`) and from both `token` and `cost` units are added as-is, so it is not a single-unit or single-scope total and must not be compared directly with a quota limit. `overshoot_count` / `overshoot_total` count and sum `actual_amount - reserved_amount` over `settled` items whose `actual_amount > reserved_amount` using the same raw cross-scope, cross-unit addition (an estimation deviation, not a concurrent oversell).
- `reservations` consistency anomalies: `settled_missing_usage_id` (`settled` without `usage_id`), `settled_missing_usage_row` (`settled` with a `usage_id` that has no ledger row), `released_with_usage_row` / `expired_with_usage_row` (`released` / `expired` still linked to an existing ledger row), and `active_overdue` (`active` with `expires_at` in the past but not yet rewritten to `expired`; not included in `active_reserved_amount`).
- `outbox.pending` / `outbox.dead` count outbox rows in that status. `outbox.dead_samples` lists up to 20 dead rows ordered by `updated_at` descending, each with `usage_id`, `attempts`, `last_error` and `updated_at`; it is `[]` when there are no dead rows.

Errors: `400` for an invalid time range, `401` without a credential, `403` for a non-admin token, `500` on a database error.

#### POST /admin/usage/outbox/retry

Re-drives dead outbox rows: matched `status='dead'` rows are set back to `pending`, `attempts` is reset to 0, and `next_attempt_at` is set to now so the worker retries them. Request body (optional; omitted or empty is equivalent to `{}`):

```json
{"usage_ids": ["0123…cdef"]}
```

`usage_ids` omitted, `[]` or `null` retries all dead rows; otherwise only dead rows whose `usage_id` is listed are retried. Returns `200 OK` with `{"retried": n}` (the number of rows moved back to `pending`). Invalid JSON returns `400 invalid json body: ...`; `401` without a credential, `403` for a non-admin token, `500` on a database error.

### 3.7 Settings

Global settings, stored as a single row.

| Field | Type | Notes |
|-------|------|-------|
| `default_token_quota_rules` | string | JSON text containing a rule array. Applied to a user with no personal rules and no group member default rules. |
| `global_token_quota_rules` | string | JSON text containing a rule array. The Org tier; always checked, no longer overridden by group rules. |
| `quota_unit` | string | Global budget metering unit: `token` = token counts, `cost` = platform settlement-currency amount (`platform_currency`); effective default `token`. Every budget rule must use this unit. See "Global quota unit" below. |
| `global_quota_scope` | string | Compatibility field (`site` or `group`). Stored and validated, but no longer affects quota checks. |
| `global_rpm_limit` | integer | Org-wide requests per minute across all requests; default `0` = unlimited. |
| `global_tpm_limit` | integer | Org-wide tokens per minute across all requests; default `0` = unlimited. |
| `global_max_parallel_requests` | integer | Org-wide maximum concurrent in-flight requests; default `0` = unlimited. |
| `user_key_limit` | integer | Maximum self-service keys per user; default `5`; `0` = unlimited (see §4.4). |
| `platform_currency` | string | Platform settlement currency (ISO 4217, upper case); default `CNY`. Every request's `cost_platform_nanos` is converted to this currency at accounting time and frozen there. |
| `agent_ua_rules` | array | User-Agent normalization rules, each `{pattern, name?}`: `pattern` is a regular expression; when `name` is omitted or empty the pattern must contain exactly one capture group, whose captured text becomes the canonical name; a non-empty `name` is used as a fixed name and the pattern must contain no capture groups. A canonical name is ASCII lowercase, RFC 9110 product token characters only, at most 64 bytes. Array order is match priority. On startup, if not yet initialized, the service seeds 9 initial rules (the previous built-in recognition rules), so the default behaviour is unchanged; `[]` means explicitly cleared and is never re-seeded on restart. |
| `smtp_host` | string | SMTP host; `""` = the email channel is off (in-site notifications keep working). |
| `smtp_port` | integer | SMTP port; required and in 1..65535 when `smtp_host` is set. |
| `smtp_username` | string | SMTP username; `""` = no AUTH. When `smtp_host` is set and this is non-empty, a saved password must exist. |
| `smtp_password_set` | bool | **Read-only output**: whether an SMTP password is saved. The password, its ciphertext and any mask are never returned. |
| `smtp_from` | string | Sender address (`a@b` or `Display Name <a@b>`); required when `smtp_host` is set. |
| `smtp_security` | string | Connection security: `none`, `starttls` (default) or `tls`; certificates are always verified. |
| `public_base_url` | string | Site access URL prefix used to build absolute links in emails (for example `https://aigate.example.com/ui`); may be `""`. |
| `cost_alert_enabled` | bool | Cost-alert master switch; default `true`. When `false`, cost burn-rate and cost-spike evaluation are skipped (overrides and showback are unaffected; see §3.19). |
| `cost_burn_threshold_percent` | integer | Burn-rate threshold percent in 1..100; default `90`. See §3.19 for the trigger rule. |
| `cost_spike_multiplier` | number | Cost-spike multiplier in 1..1000; default `2`. |
| `cost_spike_min_amount` | integer | Cost-spike minimum spend (whole settlement-currency units, `>= 0`); default `1`; `0` = no minimum. |

#### GET /admin/settings

When the service starts, the default row is created and, if `agent_ua_rules` is not yet initialized,
the 9 initial rules (the previous built-in recognition rules) are seeded at that point. Aside from
`agent_ua_rules`, defaults are `"[]"`, `"[]"`, `token`, `site`, `0`, `0`, `0`, `5`, `CNY`; SMTP fields
default to `smtp_security = "starttls"` and empty/`0` otherwise (so `smtp_password_set` is `false`);
the cost-alert fields default to `cost_alert_enabled = true`, `cost_burn_threshold_percent = 90`,
`cost_spike_multiplier = 2`, `cost_spike_min_amount = 1`.
`GET` therefore always returns the stored `agent_ua_rules`; it is `[]` only after an administrator
explicitly clears it.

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

Partial update.

| Field | Type | Notes |
|-------|------|-------|
| `default_token_quota_rules` | string | Must be a valid JSON **array** (an empty string or `null` is rejected). |
| `global_token_quota_rules` | string | Must be a valid JSON array. |
| `quota_unit` | string | Optional. Must be `token` or `cost`; anything else returns `400 quota_unit must be token or cost`. Switching is guarded (see "Global quota unit" below); token and amount limits are never converted. |
| `global_quota_scope` | string | Must be `site` or `group`; accepted for compatibility but no longer affects quota checks. |
| `global_rpm_limit` | integer | Must be `>= 0`; `0` means unlimited. Negative → `400 global_rpm_limit must be >= 0`. |
| `global_tpm_limit` | integer | Must be `>= 0`; `0` means unlimited. Negative → `400 global_tpm_limit must be >= 0`. |
| `global_max_parallel_requests` | integer | Must be `>= 0`; `0` means unlimited. Negative → `400 global_max_parallel_requests must be >= 0`. |
| `user_key_limit` | integer | Must be `>= 0`; `0` means unlimited. |
| `platform_currency` | string | Must be a 3-letter ISO 4217 code; an empty string is rejected (there is no "unset" settlement currency). Case-insensitive, stored upper case. Changing it only affects requests accounted afterwards. |
| `agent_ua_rules` | array | Optional. Omitted keeps the current rules; `[]` clears them; an array replaces them as a whole and preserves order. Element validation is the same as the `GET` field: a non-array, unknown fields, an empty/invalid regular expression, a wrong capture-group count or a non-canonical fixed name all return `400` and nothing is stored. After a successful save the writing instance takes effect immediately and other instances converge within 30 seconds. |
| `smtp_host` | string | `""` disables email. Surrounding whitespace is trimmed before validation; internal whitespace or control characters are rejected. |
| `smtp_port` | integer | Required and in 1..65535 when `smtp_host` is non-empty. |
| `smtp_username` | string | When `smtp_host` is non-empty and this is non-empty, a saved or submitted password is required; otherwise `400 smtp password is required when smtp_username is set`. With an empty `smtp_host` the username is stored without that check. |
| `smtp_password` | string | **Write-only**: when present and non-empty it replaces the saved password (encrypted at rest); omitted or empty keeps the current one (there is no way to clear it with an empty value). Plaintext max 256 bytes (`400 smtp_password must be at most 256 bytes`). |
| `smtp_from` | string | Required when `smtp_host` is non-empty and must parse with `net/mail.ParseAddress` to a non-empty address. |
| `smtp_security` | string | Must be `none`, `starttls` or `tls`; validated even when `smtp_host` is empty. |
| `public_base_url` | string | `""` is allowed. Non-empty must be an absolute `http`/`https` URL with a host name and no query or fragment; a trailing `/` is trimmed on save. |
| `cost_alert_enabled` | bool | Optional; omitted keeps the current value. |
| `cost_burn_threshold_percent` | integer | Optional; must be in 1..100. Other values → `400 cost_burn_threshold_percent must be between 1 and 100`. |
| `cost_spike_multiplier` | number | Optional; must be in 1..1000. Other values → `400 cost_spike_multiplier must be between 1 and 1000`. |
| `cost_spike_min_amount` | integer | Optional; must be `>= 0`. Negative → `400 cost_spike_min_amount must not be negative`. |

`agent_ua_rules` validation failures return `400` with a message starting with `agent_ua_rules`; element errors include the rule index (for example `agent_ua_rules[0].pattern is not a valid regular expression: …`).

SMTP fields are validated as one effective configuration (the current saved values merged with the
submitted fields); if any check fails the whole request returns `400` and nothing is written.
Host-dependent checks (port, sender, and the username-requires-password rule) apply only when
`smtp_host` is non-empty; with an empty `smtp_host` only `smtp_security`, the `smtp_password`
length limit and `public_base_url` are validated.
`smtp_password_set` is read-only — if present in the request it is ignored. Audit records log field
changes, with `smtp_password` always recorded as `***`/`***`.

Invalid cost-alert values reject the whole request before anything is written; changes to the four
cost-alert fields are audited on the `settings` resource like other fields.

```bash
curl -X PUT http://127.0.0.1:8080/admin/settings \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"global_rpm_limit": 600, "user_key_limit": 10}'
```

Response `200 OK` — the full settings object.

| Status | Condition |
|--------|-----------|
| 200 | Updated. |
| 400 | Invalid JSON; quota rules not a JSON array; invalid scope; negative limits; invalid `platform_currency`; `agent_ua_rules` not an array, unknown fields, invalid regular expression, wrong capture-group count or invalid fixed name; invalid SMTP configuration (security value, host/port, sender, password length, password requirement when `smtp_host` is set, `public_base_url`); invalid cost-alert values (`cost_burn_threshold_percent`, `cost_spike_multiplier`, `cost_spike_min_amount`); invalid `quota_unit` or rules blocked by the switching guard (see below). |
| 500 | Database error; or the settings were saved but this instance failed to reload the User-Agent rules (`settings saved, but this instance failed to reload user-agent rules: …`). |

##### Global quota unit

`quota_unit` fixes the metering unit for every budget rule in the site. `token` measures
`SUM(total_tokens)`; `cost` measures `SUM(cost_platform_nanos)` against a whole-unit amount of
the settlement currency. No token↔amount conversion exists, so switching never rewrites a
limit.

- **Rule writes.** Settings (`default_token_quota_rules`, `global_token_quota_rules`), groups
  (`token_quota_rules`, `global_token_quota_rules`, `member_token_quota_cap`,
  `shared_token_quota_cap`), users, projects, keys and the import path all validate every rule
  against the current unit. A mismatching rule returns 400 with the validated field name as the
  prefix (for example `default_token_quota_rules: rule unit "cost" does not match
  quota_unit "token"` for settings, or `token_quota_rules: ...` for group/user/project/key
  writes) and is not rewritten. With `token`, rules are stored without `unit`; with `cost`,
  every rule must explicitly carry `"unit":"cost"` (omitting it counts as token and is
  rejected). `""` and `[]` contain no rules and are always allowed.
- **Switching guard.** When `PUT` requests a `quota_unit` different from the current value,
  any budget rule outside the two `settings` rule fields supplied in that same request blocks
  the switch: `400 quota_unit cannot be changed while quota rules exist in <field list>`. A
  rule with `limit=-1` counts; empty/`[]` rules do not. Fields are named as
  `users.token_quota_rules`, `user_groups.member_token_quota_cap`,
  `api_keys.token_quota_rules`, and so on.
- **Same-request settings rules.** The request may switch and replace the two `settings` rule
  fields together; those fields are validated against the new unit. Re-submitting old-unit
  settings rules is rejected by that validation rather than silently rewritten — send `"[]"`
  or rewrite them to the new unit first. Omitting a settings rule field while it still holds
  rules counts as existing rules and blocks the switch.
- **Startup resolution.** `settings.quota_unit` is a new column (MySQL upgrade script
  `sql/20261225-quota-unit.sql`; fresh installs use `sql/init.sql`). An upgraded row starts
  with an empty string; before serving, startup scans all budget scopes: no rules → `token`;
  one single unit → that unit; mixed units, or rules conflicting with an already-set value,
  fail startup with an error listing the conflicting fields as `field(unit)` (for example
  `quota rules use mixed units: api_keys.token_quota_rules(cost), users.token_quota_rules(token)`).
  Startup never rewrites a limit.
- **Model daily quota.** `ai_model.quota_day` has no `unit` field and is not included: it
  always counts tokens.
- **Audit.** Settings updates are recorded on the `settings` resource; a changed `quota_unit`
  adds a `quota_unit` before/after entry.
#### POST /admin/settings/test-email

Sends a test email synchronously with the **currently saved** SMTP configuration (subject
`[AIGate] 测试邮件`, 10-second timeout). It does not write a `notifications` row, does not emit
webhooks and does not change settings. System admin only (same permission as the other global
settings routes).

Request body:

```json
{"to": "ops@example.com"}
```

| Status | Condition |
|--------|-----------|
| 200 | Sent: `{"ok": true}`. |
| 400 | Malformed JSON (`invalid json body: ...`); `to` cannot be parsed (`invalid email address`); SMTP is unconfigured or incomplete (`smtp is not configured`). |
| 401 | Not authenticated. |
| 403 | Insufficient role, or cookie-authenticated call without `X-CSRF-Token` (`invalid csrf token`). |
| 500 | Database error. |
| 502 | Delivery failed: `failed to send test email` (details go to the server log only). |

#### GET /admin/settings/agent-ua-samples

Returns the raw `User-Agent` strings observed on the data plane (deduplicated by exact bytes,
case-sensitive), together with a classification computed live from the current `agent_ua_rules`
snapshot. System admin only, with the same permission as the other global settings routes; no
request body and no query parameters.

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

| Field | Type | Notes |
|-------|------|-------|
| `samples` | array | **Always an array**; an empty list is `[]`, never `null`. Ordered by `request_count` descending, then `last_seen_at` descending, then `id` ascending. |
| `samples[].user_agent` | string | The original, unmodified `User-Agent` header. |
| `samples[].request_count` | integer | Number of requests carrying that exact string. |
| `samples[].first_seen_at` / `last_seen_at` | string | RFC 3339 timestamps of the first and most recent observation. |
| `samples[].agent` | string | Canonical agent name produced by the current rules; `""` when no rule matches. |
| `samples[].matched_rule_index` | integer | Index into the current `agent_ua_rules` array, **0-based**; `-1` when no rule matches. |
| `samples[].match_kind` | string | `rule` = a normal rule matched; `prefix` = the default catch-all rule `^([^/;(\s]+)` matched, so `agent` is the first product token; `none` = no rule matched (`agent` is `""` and `matched_rule_index` is `-1`). |
| `rule_count` | integer | Number of rules in the snapshot used for this response; `0` when the rules are not initialized. |
| `limit` | integer | Capacity of the observation list (`2000`); once full, new `User-Agent` strings are not admitted. |

Classification is recomputed on every read against the current rule snapshot and is never stored:
saving new rules changes the next response immediately, no stored sample is rewritten, and requests
from before the feature was enabled are not backfilled. `samples`, `rule_count` and `limit` are
returned even for an empty list.

| Status | Condition |
|--------|-----------|
| 200 | List returned. |
| 401 | Not authenticated. |
| 403 | Insufficient role, or cookie-authenticated call without `X-CSRF-Token` (`invalid csrf token`). |
| 500 | Database error. |

### 3.8 Webhooks

> **Soft delete:** the delete endpoints for this section's resources are logical deletes — the row is retained in the database with `deleted_at` set (not physically removed) and can be recovered by ops.

Webhook subscriptions receive outbound events. Delivery is asynchronous and signed; see the appendix for the exact semantics.

Webhook objects returned by the API:

| Field | Type | Notes |
|-------|------|-------|
| `id` | integer | Server-assigned. |
| `name` | string | |
| `url` | string | Receiver URL; must be `http` or `https`. |
| `secret` | string | **Always a mask** (write-only). |
| `event_types` | array | Subscribed types; `[]` means all. |
| `enabled` | bool | Disabled subscriptions receive nothing. |
| `created_at` / `updated_at` | string | RFC 3339 timestamps. |

#### POST /admin/webhooks

| Field | Type | Required | Default | Notes |
|-------|------|----------|---------|-------|
| `name` | string | no | `""` | |
| `url` | string | **yes** | — | Must parse as an `http`/`https` URL with a host. |
| `secret` | string | no | `""` | Used to sign deliveries (at most 256 bytes); never read back. |
| `event_types` | array | no | `[]` | Non-empty strings; `[]` (or omitted) subscribes to all. |
| `enabled` | bool | no | `true` | |

```bash
curl -X POST http://127.0.0.1:8080/admin/webhooks \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"name": "siem", "url": "https://example.com/hooks/llm",
       "secret": "<HMAC_SECRET>", "event_types": ["quota.exceeded"]}'
```

Response `201 Created` — a webhook object; `secret` is a mask.

| Status | Condition |
|--------|-----------|
| 201 | Created. |
| 400 | Invalid JSON; invalid URL; an `event_types` entry that is empty. |
| 500 | Database error. |

#### GET /admin/webhooks

```json
{"webhooks": [ /* webhook objects, secrets masked */ ]}
```

#### GET /admin/webhooks/{id}

Response `200 OK` — a single webhook object (secret masked). `404 webhook not found` when absent.

#### PUT /admin/webhooks/{id}

Partial update.

| Field | Type | Notes |
|-------|------|-------|
| `name` | string | |
| `url` | string | Must be a valid `http(s)` URL. |
| `secret` | string | **An empty string means "keep the current secret"** — the field cannot be read back, so it also cannot be cleared with an empty value. |
| `event_types` | array | Replaces the subscription set; `[]` subscribes to all. |
| `enabled` | bool | |

Response `200 OK` — the updated webhook object.

#### DELETE /admin/webhooks/{id}

Response `200 OK`:

```json
{"ok": true}
```

#### GET /admin/webhooks/{id}/deliveries

Paginated delivery records for the subscription, newest first (`page` default 1, `page_size` default 50, capped at 500).

| Field | Type | Notes |
|-------|------|-------|
| `id` | integer | Delivery ID. |
| `webhook_id` | integer | Owning subscription. |
| `event_type` | string | Delivered event type. |
| `status` | string | `pending`, `success`, or `failed`. |
| `attempts` | integer | Attempts made so far. |
| `last_status` | integer | HTTP status of the last attempt (`0` for a network error). |
| `last_error` | string | Error text of the last attempt. |
| `created_at` / `updated_at` | string | RFC 3339 timestamps. |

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

### 3.9 Import

Import existing data (groups, users, credentials, upstream models, downstream models, routing
edges and keys) in one call. This is the only **bulk** write surface — every entity also has its
own `POST` endpoint, and `GET /admin/usage/export` is a usage-detail export unrelated to this
endpoint.

**Processing order** is fixed as
`user_groups → users → credentials → provider_models → service_models → targets → auto service models → keys`:
a later entry may reference an entity created earlier in the same request (a provider model
references a credential by name, a routing edge references a downstream name and an upstream
model, a key references downstream names). `dry_run=true` validates and plans without writing.
The `auto service models` step runs after the explicit `service_models` and `targets` entries:
each newly imported `(provider, model_id)` group gets its auto-created service model and
`auto_created=true` edges ensured (see §3.11), so an explicitly imported service model of the
same name wins and the automatic ensure is skipped with a warning.

The payload section names (`provider_models[]`, `service_models[]`, `targets[]`, `keys[]`) are
the **import contract** and are unchanged; in the merged schema they create `ai_model` rows with
`model_type='up'` / `model_type='down'` and `ai_model_targets` edges respectively.

Group import stays flat: `user_groups[]` has no `parent_group_id` field and every imported group
is a root node (`parent_group_id = 0`); an unknown `parent_group_id` in the payload is ignored.
Set parents after import with `PUT /admin/user-groups/{id}`.

**Idempotency keys** — an entity that already exists is reported as `skipped`, so re-running
the same payload never duplicates data:

| Kind | Idempotency key |
|------|-----------------|
| `user_groups` | `name` |
| `users` | `name` |
| `credentials` | `name` |
| `provider_models` | `(provider, model_id)` among up rows |
| `service_models` | `name_key` (the normalized form of `name`) among down rows |
| `targets` | `(service_model name_key, (provider, model_id))` — keyed on the upstream's **identity** `(provider, model_id)`, not on a numeric row id, so `dry_run` resolves new rows consistently |
| `keys` | `token` (compared after hashing) |

A repeated entry **inside the same payload** is treated the same way (the second one is
`skipped`), so a payload may legally contain duplicates.

Auto-created service models and their `auto_created` target edges are maintained per newly
imported provider-model group and reported in `details` (kinds `service_model` / `target`). A
name-key clash records a `service_model` `skipped` warning with message
`auto service model skipped: name key already taken` (counted in `skipped`, not `errors`).
`dry_run=true` reports the same planned auto `created` / `skipped` entries without writing.

**Request body**

| Field | Type | Notes |
|-------|------|-------|
| `dry_run` | bool | Plan only, no writes. |
| `user_groups[].name` | string | Required. |
| `user_groups[].token_quota_rules` | string | Optional; validated like `/admin/user-groups`. |
| `users[].username` | string | Required. Imported users have no email, password, or access token; an administrator sets credentials with `PUT /admin/users/{id}`. |
| `users[].display_name` | string | Optional display name. |
| `users[].role` | string | `admin`, `group_admin`, `project_admin`, or `user`; default `user`. |
| `users[].group` | string | Group **name**; empty = no group. Must resolve to an existing/planned group. |
| `credentials[].name` | string | Required. |
| `credentials[].description` | string | Optional. |
| `credentials[].enabled` | bool | Optional; default `true`. |
| `credentials[].secrets` | array | Same shape and validation as `POST /admin/credentials`: `[{key, value, location}]`; `key` required, `location` only `header` (omitted → `header`). Values are encrypted at rest and never echoed. |
| `provider_models[].provider` / `model_id` | string | `model_id` required; `(provider, model_id)` is the key. |
| `provider_models[].url` | string | Required. |
| `provider_models[].credential` | string | Credential **name**; empty = no credential. Must resolve to an existing/planned credential. |
| `provider_models[].protocol_types` | array of string | Protocol set (stored in `ai_model.protocol_type`): `openai-completions`, `anthropic-messages`, `openai-responses`, `openai-decisions`, `systemone`, `gemini-generate-content`, `openai-embeddings`, `openai-images` or `cohere-rerank`. |
| `provider_models[].model_name` | string | Optional display name. |
| `provider_models[].quota_day` / `enabled` | integer / bool | Optional; defaults `-1` / `true`. |
| `provider_models[].context_window` | integer | Optional capability declaration; must be `>= 0` (validated like `POST /admin/provider-models`) and is copied to the auto-created service model. |
| `provider_models[].max_output_tokens` | integer | Optional capability declaration; must be `>= 0` and is copied to the auto-created service model. |
| `provider_models[].supports_image` | bool | Optional capability declaration; copied to the auto-created service model. |
| `provider_models[].effort_levels` | array | Optional; same validation and normalization as `POST /admin/provider-models`; copied to the auto-created service model. |
| `provider_models[].compat_options` | object | Optional; same validation as `POST /admin/provider-models`. |
| `service_models[].name` | string | Required. The public downstream name; `name_key` is derived from it. |
| `service_models[].display_name` / `description` | string | Optional. |
| `service_models[].enabled` | bool | Optional; default `true`. |
| `service_models[].routing_strategy` | string | Required; must be a registered strategy (see `GET /admin/service-models/strategies`). |
| `service_models[].routing_strategy_args` | string | Strategy-private config JSON; validated and normalized like `POST /admin/service-models`. |
| `service_models[].classification_frequency` | string | Optional; `every_request` (default), `per_message` or `per_session`, validated like `POST /admin/service-models`. |
| `service_models[].aliases` | array | Optional global aliases; validated like `POST /admin/service-models` (see §3.11). Import references still use the canonical `name`. |
| `service_models[].context_window` / `max_output_tokens` / `supports_image` / `effort_levels` | integer / integer / bool / array | Optional capability declarations; only surfaced by `/v1/models`, never enforced. |
| `targets[].service_model` | string | Downstream **name**; required and must resolve. |
| `targets[].provider` / `model_id` | string | Upstream model reference; required and must resolve to an existing/planned upstream row (`ai_model` with `model_type='up'`). |
| `targets[].priority` | integer | Optional; default `0`. Lower is tried first. |
| `targets[].enabled` | bool | Optional; default `true`. |
| `targets[].tier` | string | Optional tier label; trimmed and at most 64 characters (`tier must not exceed 64 characters` as an entry error). When a `service_models` entry defines `tiers`, its tier references and `default_model_id` are validated against the targets declared in the same import payload; violations are recorded as that service model's `error` detail and the row is not written. `dry_run` runs the same checks. |
| `keys[].token` | string | **Plaintext**; required. Hashed on import and never stored or echoed. |
| `keys[].user` | string | Owner **name**; required and must resolve. |
| `keys[].group` | string | Group name; empty = none. |
| `keys[].name` / `max_tokens` | string / integer | Optional. |
| `keys[].service_models` | array | Downstream **names** this key may call; empty = the key can call nothing. Duplicates within one entry are rejected. |

Upstream keys are **not** part of the model rows: put them in `credentials[].secrets` and
reference that credential from `provider_models[].credential`.

Imported target edges carry **no weight field** and cannot set `auto_created`; routing weights
belong only to the owning service model's `routing_strategy_args` (see §3.11), and imported
manual edges are stored with `auto_created=false`.
Legacy `scope` / `scope_id` fields in imported entries are ignored.
When `routing_strategy` is `keyword`, the service model derives its target edges from its rules
(see §3.11 "Derived candidate edges"): they are written on creation, and explicit `targets`
entries naming it are skipped (`details` action `skipped`, `message`
`candidate targets are derived from keyword rules`).

**Response**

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

- `details[].kind` is `group` / `user` / `credential` / `provider_model` / `service_model` /
  `target` / `key`.
- `details[].action` is `created` / `skipped` / `error`; `message` is present for errors.
  Auto-creation name clashes are `service_model` entries with `action=skipped` and a `message`
  (`auto service model skipped: name key already taken`).
- `details[].ref` carries only non-sensitive identifiers — a name, `provider/model_id`,
  `service_model→provider/model_id`, or
  a token display prefix — never a token plaintext and never a secret value.

A single failing entry is recorded and the rest continue; the request itself returns `200`.
Imported users do **not** return an access token and are created without an email or login
password, so they cannot log in or generate a token until an administrator sets credentials with
`PUT /admin/users/{id}`; after that the user can log in and generate or rotate their own token
through `POST /api/user/token`.

```bash
curl -X POST http://127.0.0.1:8080/admin/import \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{
    "dry_run": true,
    "user_groups": [{"name": "team-a", "token_quota_rules": "[{\"mode\":\"day\",\"limit\":1000000}]"}],
    "users": [{"username": "bob", "role": "user", "group": "team-a"}],
    "credentials": [{"name": "zhipu", "secrets": [{"key": "Authorization", "value": "Bearer <UPSTREAM_KEY>"}]}],
    "provider_models": [{"provider": "zhipu", "model_id": "glm-5.1", "url": "https://open.bigmodel.cn/api/paas/v4",
                         "credential": "zhipu", "protocol_types": ["openai-completions"]}],
    "service_models": [{"name": "glm-5.1", "routing_strategy": "decision",
                        "routing_strategy_args": "{\"decision_model_id\": 1, \"tiers\": [{\"id\": \"simple\", \"name\": \"SIMPLE\"}, {\"id\": \"complex\", \"name\": \"COMPLEX\"}], \"fallback_tier\": \"complex\"}"}],
    "targets": [{"service_model": "glm-5.1", "provider": "zhipu", "model_id": "glm-5.1", "tier": "simple"}],
    "keys": [{"name": "bob-default", "user": "bob", "group": "team-a", "token": "sk-legacy-…",
              "service_models": ["glm-5.1"]}]
  }'
```

### 3.10 Cost billing

The gateway can bill by **money** next to tokens: each model carries a price table, every
request records what it cost, quotas can be limited in money, and the usage reports expose
the amounts. Nothing here is on by default — a model with no `currency` simply keeps
recording `0`.

#### Money is integer nanos (JSON strings)

Every amount in the API is an **integer number of nanos** (`_nanos` suffix), one nano being
`1e-9` of a currency unit. One currency unit is `1000000000` nanos, so 0.075 CNY per
million tokens is stored as the unit price `"75000000"`, and one token costs `75` nanos —
no longer truncated to zero as with micros.

Every `*_nanos` field crossing the JSON API — price `base.*_nanos` and
`rates[].amount_nanos`, usage `cost_vendor_nanos` / `cost_platform_nanos`, summary
`total_cost_platform_nanos` — is a **decimal string** (`"75000000"`, matching
`^[0-9]+$`); the server stores int64 internally. The reason is JS `Number`'s safe-integer
limit of about `9e15`, which is exceeded at roughly 9 million currency units in nanos.
In requests, a JSON number, negative value, non-numeric string or value beyond int64 for a
`*_nanos` field returns 400. CSV exports use the same `cost_vendor_nanos` /
`cost_platform_nanos` columns with decimal digit string values. `/api/user/quota` `used`
is a string for both token and cost rules; `limit` stays a JSON number.

Unit prices remain **amount units per million tokens**, now in nanos: "1 CNY per million
tokens" is `"1000000000"`, and "0.075 CNY per million" is `"75000000"`. The cost formula
is `Σ(component tokens × component unit price nanos) / 1_000_000`, using 128-bit
multiply-add and saturating to the int64 maximum on overflow. **`currency_rates.rate_micros`
is unchanged**: it is still a micros ratio (JSON number), and conversion remains
`amount × rate_micros / 1e6` with `amount` now in nanos.

#### Two money columns, two currencies

Each usage row carries two amounts (nanos decimal strings), both frozen at accounting time:

| Field | Currency | Meaning |
|-------|----------|---------|
| `cost_vendor_nanos` | `ai_model.currency` of the selected upstream row at accounting time | What the request cost in the provider's currency. |
| `cost_platform_nanos` | `settings.platform_currency` (default `CNY`) | The same cost converted to the settlement currency, via the FX rate effective at accounting time. |

Both are written once, when the request is accounted. Appending a new price, changing a
model currency, an FX rate or `platform_currency` later **never rewrites history**: old rows
keep the amounts they were billed at (explicit price correction is the only exception, see
below). Same-currency models need no rate (`platform = vendor`). When the model currency
differs from the settlement currency and no rate covers the accounting instant, the vendor
amount is still stored and the platform amount is recorded as `"0"`.

Usage rows do not carry the model currency: join `ai_model.currency` (the upstream row) for
`cost_vendor_nanos`. That is why a summary row's `currency` describes only
`cost_platform_nanos` / the `group_by=model` amounts, and why `cost_vendor_nanos` is
`"0"` outside `group_by=model`.

#### Price snapshots: base + rates

Prices live in append-only snapshots. Each snapshot consists of a header, four **base**
prices `base`, and zero or more **extension rate rows** `rates` — the fixed six peak/off-peak
columns are gone:

| Field | Meaning |
|-------|---------|
| `base.input_nanos` / `base.output_nanos` / `base.cache_read_nanos` / `base.cache_write_nanos` | Base input / output / cache-read / cache-write price (nanos per million tokens, decimal string). The final fallback when no extension row matches a component; `0` is a valid price. |
| `rates[].component` | `input` / `output` / `cache_read` / `cache_write`. |
| `rates[].period` | `peak` / `offpeak` / `""` (empty string = period-agnostic wildcard). |
| `rates[].context_min_tokens` | Minimum prompt token count for the row to apply (integer, `>= 0`; `0` = base tier). |
| `rates[].amount_nanos` | Row unit price (nanos per million tokens, decimal string). |

Rate rows are unique on `(component, period, context_min_tokens)`. Pricing works as follows:

1. **Token split**: `prompt = max(0, prompt_tokens)`;
   `cache_read = min(max(0, prompt_cache_read_tokens), prompt)`;
   `cache_write = min(max(0, prompt_cache_write_tokens), prompt - cache_read)`;
   `input = prompt - cache_read - cache_write`; `output = max(0, completion_tokens)`.
   All four components are non-negative and `input + cache_read + cache_write == prompt`.
2. **Each component resolves independently**: candidates must match the component,
   `context_min_tokens <= prompt_tokens`, and `period` equal to the current period or the
   empty string (when the current period is `""`, only empty-string rows match). Pick the
   **largest `context_min_tokens` tier first** (tier priority beats period exactness); within
   that tier an exact `period` beats the `""` wildcard; if no row matches, fall back to
   `base.<component>_nanos`. Partial component/tier configurations are supported.
3. **Cost**: `Σ(component tokens × component unit price nanos) / 1_000_000` yields nanos
   (128-bit multiply-add, saturating to the int64 maximum).
4. **`cache_write` is independent**: cached write tokens are no longer folded into input
   cache-miss; they are priced with the `cache_write` component. With no matching row,
   `base.cache_write_nanos` applies and its default `0` means **free** — it never falls
   back to the input price.
5. **Upstream-reported cost wins**: when `use_upstream_cost` is `true` (the default) and the
   upstream response carries `usage.cost > 0`, that value (rounded to nanos; NaN/Inf/non-positive
   treated as 0) is stored as `cost_vendor_nanos` and no price is consulted.
6. **Otherwise the gateway computes it**, with `enable_peak_pricing` governing the period:
   - `enable_peak_pricing = false` (the default) → period is fixed to `""`: **only base
     prices and `rates` rows with `period=""` apply**, and all `peak` / `offpeak` rows
     are ignored. This is breaking: the old implementation always used the off-peak columns;
     a model that only configured `peak` / `offpeak` rows with a `0` base now bills `0`.
   - `enable_peak_pricing = true` → the peak/off-peak decision below; when the schedule
     cannot be evaluated (no `peak_hours`, bad timezone, malformed window, all `days` out
     of range) the request is billed at **peak** prices — fail closed, never a silent
     discount. Only models that opted in can take this path.

**Changing a price is not correcting one.** To adjust the regular price,
`POST /admin/provider-models/{id}/prices` appends a new snapshot (effective for new requests
from `effective_at`, never rewriting history). If an existing snapshot was entered wrong,
use `POST /admin/model-prices/{id}/correct` to fix it and recompute the historical usage
that references it.

#### Peak hours and the billing calendar

`peak_hours` is per price snapshot and is passed as a JSON **string**:

```json
{
  "timezone": "Asia/Shanghai",
  "windows": [
    {"days": [1, 2, 3, 4, 5], "start": "09:00", "end": "12:00"},
    {"days": [1, 2, 3, 4, 5], "start": "14:00", "end": "18:00"}
  ]
}
```

- `timezone` is an IANA name; `windows` must be non-empty when a timezone is given.
- Each window matches days either by an explicit list or as a workday window:
  - `days` uses Go `time.Weekday` numbering (`0` = Sunday … `6` = Saturday) and names the day
    the window **starts**. It must contain at least one value in `0..6` unless `workdays` is
    true.
  - `workdays: true` makes the window match the days the billing calendar treats as working
    days (unregistered dates fall back to Monday–Friday); `days` must be empty/omitted then.
- `start`/`end` are `HH:MM` (`24:00` is valid). The interval is half-open `[start, end)`;
  `end <= start` wraps past midnight, and the next day's `[00:00, end)` also counts. For a
  cross-midnight window the matching day is the day the window **starts** (the previous day).
- `{}`, an empty string, and the literal string `"null"` all mean "no schedule"; a JSON `null` is rejected on correction as a missing required field (on create it decodes as an empty string, also meaning no schedule).
- The **billing calendar** overrides the weekday rule: a date registered with
  `is_workday: false` is never peak (holidays), a date registered `true` stays a working day
  (make-up working days). Unregistered dates fall back to Monday–Friday = working day. A
  `workdays` window follows the same calendar: registered holidays do not match, registered
  make-up working days do match.
- Admin writes reject a `peak_hours` that could not be evaluated (bad timezone, malformed
  clock, unusable `days`, or `days` combined with `workdays: true`), because such a value
  would silently bill peak forever.

#### Routes and validation

| Route | Purpose |
|-------|---------|
| `GET /admin/provider-models/{id}/prices` | List price snapshots, newest first: `{"prices": [...]}`. Each snapshot carries `base`, `rates`, and `usage_count`. |
| `POST /admin/provider-models/{id}/prices` | **Append** a snapshot (price adjustment; never rewrites history); `201` with the price row. `effective_at` (RFC 3339) is required; `currency` defaults to the model's. A duplicate `effective_at` for the same model returns `409`. |
| `DELETE /admin/model-prices/{id}` | Delete a price row by **price** id: `{"ok": true}`. If any `llm_usage_logs.price_id = id` row references it, returns `409` (`price snapshot has billed usage; correct it instead of deleting`); unreferenced snapshots remain deletable and existing correction audit rows are never deleted. Deleting the upstream model or model group instead cascades all of its snapshots/rates even with referencing usage, retaining usage and audit rows. |
| `POST /admin/model-prices/{id}/correct` | **Correct** an existing snapshot and recompute the historical computed usage that references it; the request must explicitly provide `peak_hours`, `base`, and `rates` (see below), responds `200` with `{"price", "affected_usage_count", "skipped_upstream_count", "resynced_usage_count"}`; unknown price returns `404`. |
| `POST /admin/provider-model-groups/{id}/prices` | Append the same `base + rates` snapshot to every variant in the group; responds `201` with `{"models": [...]}`. Duplicate `effective_at` on any variant returns `409`. |
| `DELETE /admin/provider-model-groups/{id}/prices/{price_id}` | Delete the group snapshots and their rate rows at that `effective_at`; `409` when any referencing usage exists. |
| `POST /admin/provider-model-groups/{id}/prices/{price_id}/correct` | Correct every variant snapshot at that `effective_at` and recompute historical computed usage; same required `peak_hours` + `base` + `rates` body as single correction; responds `200` with `{"models": [...], "affected_usage_count", "skipped_upstream_count", "resynced_usage_count"}`. |
| `GET /admin/billing-calendar?year=2026[&month=10]` | Registered dates for the year (or month): `{"year": 2026, "days": [...]}`. `year` defaults to the current business-timezone year. |
| `PUT /admin/billing-calendar` | Upsert by date: `{"days": [{"date": "2026-10-01", "is_workday": false, "note": "国庆"}]}`. Non-empty array, unique dates, `is_workday` required on every entry; responds with the same shape. |
| `DELETE /admin/billing-calendar/{date}` | Remove the override for a `YYYY-MM-DD` date: `{"ok": true}`. |
| `GET /admin/currency-rates?from=USD&to=CNY` | Rate snapshots for the pair (both required): `{"from_currency": "USD", "to_currency": "CNY", "rates": [...]}`. |
| `POST /admin/currency-rates` | Append a rate: `{"from_currency", "to_currency", "effective_at", "rate_micros"}` → `201`. Same currency returns `400`; duplicate `effective_at` returns `409`. |
| `DELETE /admin/currency-rates/{id}` | Delete a rate row by id: `{"ok": true}`. |

Validation shared by create and correction (English messages, always `400`):

- `currency`: three-letter ISO 4217 (case-insensitive, stored uppercase); create defaults to
  the model's current currency; missing/invalid in both places is `400`; immutable on correction.
- `effective_at`: required RFC 3339 timestamp; duplicate `effective_at` for the same model is
  `409`; immutable on correction.
- `peak_hours`: JSON string; empty string, the literal string `"null"`, and `{}`
  mean no schedule, otherwise it must be evaluable (rules above). A JSON `null` is rejected
  on correction as a missing required field; on create it decodes as an empty string (no
  schedule).
- `base`: required on create and correction; must be a JSON object with all four fields
  `input_nanos` / `output_nanos` / `cache_read_nanos` / `cache_write_nanos` present and
  non-null (omitted, `null`, `{}`, or any missing/null field is `400`). Each value must be
  a valid non-negative decimal integer string (`^[0-9]+$` and within int64); JSON numbers,
  negatives and malformed strings are `400`. There are no implicit zero defaults.
- `rates`: may be omitted or `[]` on create (on correction it must be present); each row
  requires `component` ∈ `input|output|cache_read|cache_write`, `period` ∈
  `""|peak|offpeak`, `context_min_tokens` integer `>= 0`, and a non-null
  `amount_nanos` non-negative decimal integer string (missing or `null` `amount_nanos` is
  `400`); duplicate `(component, period, context_min_tokens)` in one snapshot is `400`.
- Correction additionally requires `peak_hours`, `base`, and `rates` explicitly (omitted or
  `null` is `400`; the whole price is replaced, never silently zeroed), requires all four
  `base` fields present and non-null (partial or `{}` base is `400`), and rejects any
  request that contains `provider_model_id`, `currency`, or `effective_at` (regardless of
  value) with `400`.
- The old six peak/off-peak price request fields are no longer read: unknown JSON fields are
  ignored, and a legacy body without `base` now returns `400` because `base` is required.
  Switch clients to `base + rates`.

Price object fields: `id`, `provider_model_id`, `currency`, `effective_at`,
`peak_hours`, `base`, `rates` (each row includes `id`), `usage_count` (number of usage
rows referencing the snapshot; accurate in price lists and correction responses, `0` in
create responses and the model's `current_price`), and `created_at`. `rates` is sorted by
`(component, period, context_min_tokens)`. `DELETE` succeeds only for snapshots with
`usage_count == 0`; referenced snapshots can only be corrected.

**Correction recomputation** (`POST /admin/model-prices/{id}/correct`) runs in a single
transaction; any failure rolls everything back, and the model's pricing cache is invalidated
after commit:

- Updates `peak_hours` and `base` and replaces all `rates` of the snapshot;
  `provider_model_id`, `currency`, and `effective_at` stay unchanged.
- Scans `llm_usage_logs WHERE price_id = id`: recomputes and updates
  `pricing_source='computed'` rows; `pricing_source='upstream'` rows keep their amounts
  and are counted in `skipped_upstream_count`.
- Reuses the recorded `pricing_period`; when `peak_hours` changed and the recorded period
  is non-empty, re-evaluates peak/off-peak at the row's `created_at` using the corrected
  schedule and the **current** `billing_calendar` and writes it back; a recorded `""`
  (peak pricing disabled) stays `""`.
- Converts platform amounts with the recorded `fx_rate_micros` (`0` stays `0`; same
  currency `1e6` is equivalent to no conversion).
- For rows whose outbox projection has not run yet (`usage_outbox.status` is `pending` or
  `dead`), the same transaction rewrites the cost and pricing period in the outbox payload
  and skips both daily-summary and derived-row deltas; the outbox worker later projects the
  corrected amounts once. For rows whose outbox is `done` (or that have no outbox row,
  i.e. historical usage), applies each recalculated row's delta to existing
  `daily_usage_summaries` rows (only rows with `count_toward_quota=true` and
  `total_tokens > 0`; no new summary rows are created).
- The same platform-amount delta for projected rows also updates existing derived daily
  rows in `daily_usage_models`, `daily_usage_keys`, `daily_usage_users`,
  `daily_usage_groups`, and `daily_usage_agents`; missing historical derived rows are
  skipped, not inserted.
- Appends an `ai_model_price_corrections` audit row with normalized before/after snapshot
  JSON, `affected_usage_count`, `skipped_upstream_count`, and `corrected_at`; the audit is
  append-only and is not deleted with the price or model.
- After the correction transaction commits, the handler invalidates the model cache and
  runs a post-commit resync in a fresh transaction: it re-reads the corrected snapshot,
  scans computed rows again (catching rows accounted concurrently while the correction
  ran), recomputes them from the stored `pricing_period` (re-evaluating peak/off-peak when
  `peak_hours` changed), updates only rows whose vendor/platform/period actually changed,
  applies the same projected/unprojected rule (rewrites unprojected outbox payloads;
  applies daily-summary and derived deltas to projected rows), and writes no audit row.
  `resynced_usage_count`
  reports how many rows this pass updated. A resync failure is logged as a warning and the
  request still returns `200` because the correction is already committed; likewise
  post-commit snapshot/count read failures fall back to a response built from the request
  (logging a warning) instead of returning `500`.
- Correcting a snapshot with no usage still updates the snapshot; all counts are `0`.

`rate_micros` reads "1 unit of `from_currency` = `rate_micros/1e6` units of `to_currency`"
(the usual FX quotation, applied as a multiplication). It must be between `1` and
`1000000000`: this is an **FX ratio**, still in micros and still a JSON number, not renamed
to `rate_nanos`.

Every successful write invalidates the data plane's in-process cache for that kind of data,
so the next request already sees the new price, calendar or rate — no restart needed.

**Create example** (`POST /admin/provider-models/1/prices`):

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

`201` response (ids and timestamps are illustrative):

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

**Correction example** (`POST /admin/model-prices/7/correct`; all three mutable fields are
required):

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

`200` response:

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
# Bill an upstream that prices in USD against a CNY settlement currency
# (rate_micros remains a micros ratio)
curl -X POST http://127.0.0.1:8080/admin/currency-rates \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"from_currency": "USD", "to_currency": "CNY", "effective_at": "2026-11-01T00:00:00Z", "rate_micros": 7100000}'
```

#### Quota rules in money

Each rule carries an optional `unit`, but the site-wide `settings.quota_unit` (§3.7)
decides the unit every rule must use: a write whose rule unit does not match the current
setting is rejected with 400 (the message is prefixed by the validated field name, for
example `token_quota_rules: rule unit "cost" does not match quota_unit "token"`) and no
limit is rewritten. Per-rule `unit` semantics:

| `unit` | Window usage compared with `limit` |
|--------|------------------------------------|
| `""` / `"token"` (default) | `SUM(total_tokens)` — unchanged behaviour of every pre-existing rule. |
| `"cost"` | `SUM(cost_platform_nanos)` against `limit × 1_000_000_000`; `limit` is a **whole-unit** amount of the settlement currency, capped at `9,223,372,036` (`MaxCostLimit`; exceeding it returns `400 cost limit must be <= 9223372036`). |

Anything else in `unit` is rejected on write. On write the rule is normalised to the global
unit: with `quota_unit=token`, `unit=token` (and the empty string) is normalised away so
stored rule JSON for existing rules stays byte-identical; with `quota_unit=cost`, every
rule must explicitly carry `"unit":"cost"` and is stored as submitted. See `/api/user/quota`
(§4.2) for how the unit surfaces in the
per-rule view: `used` is a
decimal string, and for cost rules it is the platform-settlement-currency amount in nanos.
The `quota.exceeded` webhook's `used` field is likewise nanos for cost rules and a token
count for token rules (`limit` remains the configured rule value).

#### Quota rejections carry `unit` and `currency`

A quota rejection still logs `… token quota exceeded` and still returns
`-quota-exceeded-status` (default `429`) with `Retry-After`, but the error body now names
the measurement:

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

`unit` is always present (`token` or `cost`; a rule without `unit` reports `token`).
`currency` is present only for `cost` rules and is the platform settlement currency. On
`/v1/messages` the envelope stays Anthropic-shaped and carries no extra keys.

### 3.11 Service models (downstream model names and routing)

> **Soft delete:** the delete endpoints for this section's resources are logical deletes — the row is retained in the database with `deleted_at` set (not physically removed) and can be recovered by ops.

A **service model** is the public, stable model name clients send as `model`. It is an
`ai_model` row with `model_type='down'` (upstream rows are `model_type='up'`, §3.1); the two
share the `ai_model` table but keep separate resource paths — `/admin/service-models` filters
`model_type='down'`. A service model owns the routing configuration (a strategy plus its
private JSON config) and the set of candidate upstreams attached via **target edges**
(`ai_model_targets`). There is no separate routing-rule table and no `auto` pseudo-model:
every request names a service model, and each service model is 1:1 with its routing
configuration. A candidate edge may target an `up` row or another `down` row (recursive
routing, §2).

**Configuration advice: prefer candidates of one protocol family per service model**
(chat / embedding / rerank / decisions / image). A `down` row is allowed: each ingress filters
candidates by protocol family (the image ingress keeps image-family leaf candidates only), and
recursion resolves the family at the leaf `up` row. `/v1/models` and preview `mode` follow the
recursively collected leaf families; mixed-family pools fall back to chat. The admin plane does
not enforce this.

**Service model object**

| Field | Type | Notes |
|-------|------|-------|
| `id` | integer | Server-assigned. |
| `kind` | string | Read-only. Always `"down"` on this resource (upstream model responses return `"up"`). |
| `protocol_type` | string | Always the empty string for a `down` row (`protocol_type` carries the protocol value only on `up` rows). |
| `mode` | string | Read-only model type derived from the protocol families of leaf `up` targets reachable through `ai_model_targets` (recursive `down` candidates are followed); same value domain and rules as `GET /v1/models.mode` (priority image > embedding > rerank > decisions > chat; disabled flags are **not applied as filters** — candidates are not excluded from derivation on those grounds). Returned **only** by the list response `GET /admin/service-models`; omitted from single-resource responses. |
| `name` | string | Public name; echoed back to clients. `name_key` is derived from it. |
| `name_key` | string | Read-only normalised match key (`name` lower-cased, trimmed, `/` and `:` → `-`), globally unique. The data plane matches on it first, then on normalised aliases (see "Global aliases" below). |
| `display_name` / `description` | string | Optional. |
| `aliases` | string[] | Global aliases (`down` rows only, stored as a JSON string array); an empty array when unset. See "Global aliases" below for resolution and validation. |
| `enabled` | bool | Disabled service models resolve to `unknown model`. |
| `routing_strategy` | string | Registered strategy name: `decision`, `llm`, `keyword`, `simple-shuffle`, `least-busy`, `latency-based`, `usage-based` or `cost-based`. |
| `routing_strategy_args` | string | Strategy-private config JSON string. Parsed, validated and normalised by the strategy on write; unknown fields are rejected. Accepted fields per strategy are listed under "Strategies" below. |
| `classification_frequency` | string | How often the strategy runs for one session: `every_request` (default), `per_message` or `per_session`. See "Routing decision frequency" below. Empty / unknown → `every_request`. |
| `context_window` / `max_output_tokens` / `supports_image` / `effort_levels` | int / int / bool / string[] | Capability declarations, shown by `/v1/models` only, never enforced. |
| `created_at` / `updated_at` | string | RFC 3339 timestamps. |

**Global aliases.** `aliases` holds globally callable alternative names for this downstream model.
The data plane resolves a request `model` by exact `name_key` first, then — with the same
normalisation (lower-case, trim, `/` `:` → `-`) — against the aliases of non-soft-deleted
downstream rows. An alias hit is fully equivalent to using the canonical name for routing candidates,
key bindings and key-level model rate limits, quotas, and usage/billing: these all use the canonical
`name`, and the response body `model` echoes the canonical name. The request log's `model` keeps the
raw name sent by the client (alias or canonical), so `GET /admin/request-logs?model=<canonical-name>`
cannot match requests sent through an alias. A disabled model hit through an
alias is still `unknown model`. Canonical names and aliases share one namespace: an empty alias,
one longer than 191 runes, a normalized duplicate, or a clash with the `name_key`/alias of any
non-soft-deleted downstream row (including disabled ones) returns `400` with an English message;
`POST` / `PUT` / import share this validation. `PUT` omitting `aliases` leaves them unchanged and
`[]` clears them. `GET /v1/models` lists, besides the canonical name, one separate entry per
alias for each visible and enabled model (`id` = alias, same capability fields and `mode` as the
canonical entry). Aliases are not reference keys: imported target edges and key-level model
rate-limit maps still refer to downstream models by their canonical `name`.

**Target edge object**

| Field | Type | Notes |
|-------|------|-------|
| `id` | integer | Server-assigned. |
| `service_model_id` | integer | Owning service model (`ai_model_targets.router_id`; must be a `down` row). |
| `provider_model_id` | integer | Target `ai_model.id` (`ai_model_targets.upstream_id`); may be an `up` row or another `down` row (recursive routing); must not equal the owning service model's own id (`400 upstream model cannot be the router itself`). |
| `priority` | integer | Ordering hint; several edges may share a priority. |
| `tier` | string | Optional tier label, trimmed and limited to 64 characters (`400 tier must not exceed 64 characters`); empty means unassigned. When the owning service model's `routing_strategy_args` defines `tiers` (the `decision` strategy), every enabled edge must name a declared tier `id` (`400 invalid config: tier of target <edge id> (provider_model_id <upstream id>, tier <tier label>) is not defined`), and a non-zero `default_model_id` must equal one of its edges' `provider_model_id` (`400 invalid config: default_model_id must be a target of this route`). Disabled edges are exempt from the tier check. |
| `enabled` | bool | Edge-level switch. |
| `auto_created` | bool | Read-only. `true` when the edge was created/maintained by the auto-creation flow; `false` for manually created edges and edges derived from a `keyword` route's rules (treated as manual edges). Not accepted on create/update (unknown JSON fields are ignored). |
| `created_at` / `updated_at` | string | RFC 3339 timestamps. |

The edge uniqueness constraint is `(service_model_id, provider_model_id)` on
`ai_model_targets(router_id, upstream_id, deleted_at)` (soft-deleted rows are excluded): the
same upstream cannot appear twice for the same service model.
Target edges carry **no weight**; routing weights live only in the owning service model's
`routing_strategy_args` (see `simple-shuffle` below).
Legacy `scope` / `scope_id` fields in create/update requests are ignored; responses no longer include them.

The internal `auto_key` of an auto-created service model is **not** exposed by any endpoint;
auto-created instances look like ordinary service models in the response.

**Routes**

| Route | Purpose |
|-------|---------|
| `GET /admin/service-models` | List service models: `{"service_models": [...]}`. |
| `POST /admin/service-models` | Create: `{"name", "display_name", "description", "enabled", "routing_strategy", "routing_strategy_args", "classification_frequency", "context_window", "max_output_tokens", "supports_image", "effort_levels", "aliases"}` → `201`. `aliases` is optional (`string[]`, empty array when unset); `enabled` defaults to `true`; `classification_frequency` defaults to `every_request`. Duplicate `name_key` → `409 a service model with the same name already exists`; invalid or conflicting alias → `400` (see "Global aliases" above). A `keyword` strategy derives its target edges from the rules (see "Derived candidate edges" below). |
| `GET /admin/service-models/{id}` | One service model. |
| `PUT /admin/service-models/{id}` | Partial update; absent fields unchanged. Omitting `aliases` leaves them unchanged, `[]` clears them; invalid or conflicting alias → `400` (see "Global aliases" above). Strategy config is re-validated; normalised config is written back; a derived strategy (`keyword`) recomputes and replaces the target edges on save. |
| `DELETE /admin/service-models/{id}` | Delete: `204`. In the same transaction clears its target edges, key bindings and `guardrail_bindings.scope=model` bindings. |
| `GET /admin/service-models/strategies` | Available strategies and their config fields: `{"strategies": [...]}`. `503` when the data plane is not wired. |
| `POST /admin/service-models/{id}/preview` | Run this service model's strategy for a real key without sending a forwarding request: `{"api_key_id", "request": {...}}` → `{"service_model_id", "strategy", "provider_model_id", "model_id", "model_name", "cause", "detail"}`. `cause` is one of `single_candidate` / `llm_classifier` / `tier_fallback` / `default_model` / `llm_route` / `keyword_match` / `keyword_no_match` / `non-chat request` / `simple_shuffle` / `least_busy` / `latency_based` / `usage_based` / `cost_based` / `first_candidate` (`first_candidate`: the strategy produced no usable answer, so the first candidate by `(priority, upstream_id)` is used; `llm_classifier`: for `decision`, the answer matched a tier and a candidate in its pool was picked; `tier_fallback`: for `decision`, the answer named an unknown tier or its pool was empty, so the fallback tier's pool was used; `default_model`: for `decision`, the decision call failed or the fallback pool was empty, so the configured default model was used; `detail.tier` carries the picked tier `id` for `llm_classifier` and `tier_fallback` (not set for `default_model`); `llm_route`: the `llm` strategy's chat model picked a candidate; `keyword_match`: the `keyword` strategy matched a rule, `detail.keyword` is the matched keyword in its configured original case; `keyword_no_match`: no `keyword` rule matched, so the first candidate in candidate order is used; `non-chat request`: a non-chat request with no `LatestAsk` (e.g. an embedding, image or rerank request), so `decision` / `llm` skip the decision/LLM model and return the first priced candidate, and `keyword` takes the no-match path). For the `decision` / `llm` strategies this really calls the corresponding model (`decision` calls the decision model, `llm` calls the configured chat model). Note: the Responses ingress (native `instructions` + `input`, no `messages` but a non-empty `LatestAsk`) is no longer skipped for having no messages, so `decision` / `llm` / `keyword` all evaluate it normally. |
| `GET /admin/service-models/{id}/targets` | List edges: `{"targets": [...]}`. |
| `POST /admin/service-models/{id}/targets` | Create an edge: `{"provider_model_id", "priority", "tier", "enabled"}` → `201`. `provider_model_id` may reference an `up` row or another `down` row (`ai_model.id`), but not `{id}` itself (`400 upstream model cannot be the router itself`). `tier` is trimmed and limited to 64 characters. Duplicate → `409 this upstream model is already a target`; unknown `provider_model_id` → `400 upstream model N not found`. Tier ownership is not checked here; it is checked when the owning service model is saved. Legacy `scope` / `scope_id` request fields are ignored. |
| `PUT /admin/service-models/{id}/targets/{target_id}` | Partial update of an edge owned by service model `{id}`; a target belonging to another service model yields `404 target not found`; changing `provider_model_id` to the owning model's own id yields `400 upstream model cannot be the router itself`. `tier` is trimmed and limited to 64 characters; the empty string clears it. Declared-tier validation runs when the owning service model is saved. |
| `DELETE /admin/service-models/{id}/targets/{target_id}` | Delete an edge: `204`. If the service model is auto-created (`auto_key` non-null) and removing this edge leaves it with zero targets and no other router targets it, the auto-created service model and its dependent rows are cascade-deleted in the same transaction. |

**Strategies are pluggable.** `GET /admin/service-models/strategies` publishes each strategy's
config field list so a client can render a form without hardcoding any strategy. Fields carry
`key`, `type` (`string` | `int` | `bool` | `enum` | `model` | `json` | `keyword_rules`), `title`,
`description`, `default`, `enum`, `min`, `max`, `required` and `model_mode` (meaningful only for
`type=model` fields; `chat` or `decisions`). A strategy carries `name`, `category` (`simple` or
`auto`), `title`, `description` and `fields`; `keyword_rules` is the "keyword → candidate" rule
array field (see `keyword` below). A strategy also carries `candidate_source`: `manual` (the
default; the field may be omitted) means target edges are maintained by hand, while `derived`
means the candidate set comes from the strategy config (currently only `keyword`, see "Derived
candidate edges" below).

**Validation.** Structural checks in the admin plane — name required, strategy required and
registered (`400 unknown routing strategy: <name>`), `classification_frequency` one of
`every_request` / `per_message` / `per_session` (`400 classification_frequency must be one of
every_request, per_message, per_session`), capability values non-negative, and `aliases`
validation/namespace conflicts (see "Global aliases" above) — plus the strategy's own validator
(required, unknown and out-of-range fields) both run before
writing, so a misconfigured service model is a `400` rather than a runtime surprise.
`routing_strategy_args` is normalised by the strategy on write.
`decision` configs additionally cross-check the model's target edges: every enabled edge must
carry a declared tier `id`, and a non-zero `default_model_id` must match one of its target
upstream IDs (see "Target edge object" above). The same checks run on import.

**Derived candidate edges.** For a derived strategy the candidate set is derived from the
strategy config instead of the target-edge endpoints. Currently only `keyword`: saving
(`POST /admin/service-models` / `PUT /admin/service-models/{id}`) takes each rule's
`provider_model_id` deduplicated in first-appearance order, writes them as the route's target
edges (`priority` = 0-based first-appearance index, `enabled=true`, empty `tier`, `auto_created=false`),
and replaces the previously stored edges (edges no longer named by the rules are deleted).
Rule targets must exist (soft-deleted rows count as missing) and must not be the route itself;
otherwise the save returns `400` (`invalid config: rule target upstream model <id> not found` /
`invalid config: rule target cannot be the router itself`). Switching a route away from
`keyword` keeps the derived edges as ordinary target edges. `POST /admin/import` derives edges
from the rules for newly created `keyword` routes as well; explicit `targets` entries naming a
`keyword` route are skipped (`details` action `skipped`, `message`
`candidate targets are derived from keyword rules`).

**Routing decision frequency.** `classification_frequency` decides how often the routing
strategy runs for one conversation. The data plane identifies the conversation from the
`X-Conversation-ID` header, falling back to `x-deepseek-harness-session-id`; a request without
either header is routed as `every_request`. `every_request` runs the strategy on every request;
`per_session` runs it once per session and replays the cached candidate on later requests;
`per_message` replays the cached candidate while the same turn is continuing — a turn is
identified by `X-Conversation-Request-ID`, or, when that header is absent, by the newest
non-system message in the request body being a new human user message (a new turn re-runs the
strategy and overwrites the cache). A replayed candidate must still be in the current candidate
set and, for runtime-aware strategies (`least-busy`, `latency-based`, `usage-based`,
`cost-based`, `simple-shuffle`), must not be cooling down and must pass the same upstream
RPM/TPM limit pre-filter the strategy path uses; otherwise the strategy runs again and
refreshes the cache. The decision cache
lives in-process and, with `-redis-url`, in the shared Redis with a one-hour idle TTL; reads and
writes are fail-open. Only the data plane reads the cache: a replay is logged with
`cause = cache_replay`. The preview endpoint (`POST /admin/service-models/{id}/preview`) always
runs the strategy and ignores the cache.

Known limitation: for `per_message` without `X-Conversation-Request-ID`, turn detection only
understands the `messages` shape (whether the newest non-system message is a new human user
message); a native Responses request (`instructions` + `input`, no `messages`) should carry that
header, otherwise turn detection does not apply.

**Strategies.** Eight strategies are built in (each carries a `category`, published as-is by
`GET /admin/service-models/strategies`: `simple` / `auto`). Simple strategies:
`simple-shuffle`, `least-busy`, `latency-based`, `usage-based`, `cost-based`. Auto strategies:
`decision`, `llm`, `keyword`. Strategy names and `routing_strategy_args` field
names are AIGate's own; the selection semantics follow common routing practice, and the
configuration is self-contained: there is no `ttl` or `ttft_percentile` parameter,
`priority` is only an ordering hint, and weights are not set on target edges — they live in the
routing instance's `routing_strategy_args`. All strategies reject unknown fields with `400`
and have their config normalised on write.

- `decision` — asks a decision-protocol model which tier a request belongs to, then picks the
  cheapest candidate in that tier's model pool. Config: `decision_model_id` (required, an
  `ai_model.id` that is either an enabled `up` row whose `protocol_types` contains a decision
  protocol — `openai-decisions` or `systemone` — or an enabled `down` service model. A `down`
  row is resolved at runtime through that service model's own routing strategy to a leaf `up`
  row in the decision protocol family, using the existing loop and depth guards; resolution
  runs without a user key (no user/key admission rate limits, no routing decision cache) while
  the call is still billed with `count_toward_quota = 0`, and `timeout_ms` covers the whole
  resolution plus the protocol call. A disabled `up` or `down` row fails with
  `decision model is disabled`, and an enabled `up` row whose `protocol_types` lacks a decision
  protocol fails with `decision model is not a decision-protocol model`. A `down` row that fails
  to resolve to a decision-protocol leaf reports the inner resolution error unchanged (for
  example `no available upstream model for this model`, an unavailable inner strategy, or a
  missing credential); an unknown ID returns a not-found error. It is a site-level ID that is
  not itself a candidate),
  `tiers` (required, 1–32 entries of `{"id","name","description"}` ordered from simplest to
  hardest: `id` and `name` are trimmed, must be non-empty and at most 64 runes; `id` and
  `name` are each unique case-insensitively; `description` is trimmed, at most 500 runes
  and omitted when empty), `fallback_tier` (required; must equal a declared tier `id`),
  `default_model_id` (optional; `0` or omitted means unset; a non-zero value must match one
  of this service model's target `provider_model_id`s), `max_chars` (default `8000`),
  `timeout_ms` (default `2000`, covering the whole decision call including resolving a `down` judge model)
  and `cooldown_seconds` (default `30`).
  The retired `max_candidates` field is rejected as an unknown field (`400 invalid config:
  unknown field "max_candidates"`), and missing `tiers` / `fallback_tier` return `invalid
  config: tiers is required` / `invalid config: fallback_tier is required`. Selection: a
  single candidate returns `single_candidate`; a non-chat request skips the decider and returns
  the cheapest priced candidate (`non-chat request`); otherwise the decider receives one option
  per tier (`value` = tier `id`;
  description = `name`, or `name — description` when set) and its answer is trimmed, then
  matched case-insensitively by `id` first and by `name` second. A non-empty matched pool
  selects its cheapest candidate with `cause = llm_classifier` and `detail.tier = <tier id>`;
  an unknown answer or an empty matched pool falls back to the `fallback_tier` pool with
  `cause = tier_fallback` and `detail.tier = <fallback tier id>`, without any extra model
  call. If the decision call fails (including an empty answer) or the fallback pool is also
  empty, the configured `default_model_id` is used with `cause = default_model` when it still
  belongs to the candidate set; otherwise the strategy errors and the first candidate in
  `(priority, upstream_id)` order is used with `cause = first_candidate`.
  The Responses ingress (native `instructions` + `input`, no `messages` but a non-empty
  `LatestAsk`) is no longer skipped as non-chat: it is treated as chat and calls the decision
  model, with `SystemPrompt + "\n\n" + LatestAsk` as the state; the embedding / image / rerank
  ingresses still take the `non-chat request` path.
- `llm` — uses one configured upstream chat model to pick a target candidate directly among the
  current candidates; the prompt is sent as chat messages and asks for JSON
  `{"choice":"<candidate key>"}`; the routing call is billed but does not count toward user
  quota. Config: `llm_model_id` (required, an `ai_model.id` that is either an enabled `up` row
  whose `protocol_types` contains a chat protocol (`openai-completions`, `anthropic-messages` or
  `openai-responses`) or an enabled `down` service model resolved at runtime through that service
  model's own routing strategy to a leaf `up` row in the chat protocol family using the existing
  loop and depth guards; resolution runs without a user key (no user/key admission rate limits,
  no routing decision cache) while the call is still billed with `count_toward_quota = 0`, and
  `timeout_ms` covers the whole resolution plus the protocol call. A disabled `up` or `down` row
  fails with `routing chat model is disabled`, and an enabled `up` row whose `protocol_types`
  lacks a chat protocol fails with `routing model is not a chat-protocol model`. A `down` row that
  fails to resolve to a chat-protocol leaf reports the inner resolution error unchanged (for
  example `no available upstream model for this model`, an unavailable inner strategy, or a
  missing credential); an unknown ID returns a not-found error), `max_candidates` (candidates
  beyond this are truncated by ascending price, default `8`), `max_chars` (longest request text
  sent to the routing model, truncated by rune, default `8000`), `timeout_ms` (hard deadline for
  the whole routing call including resolving a `down` judge model, default `3000`), `cooldown_seconds` (circuit cooldown after a failed call,
  default `30`). Behaviour: a single candidate returns `single_candidate`; no classifiable text
  (`LatestAsk` empty, i.e. embedding / image / rerank ingresses) returns the first priced
  candidate with `cause = non-chat request`; a successful call returns `llm_route`; a failed or
  timed-out call or an invalid answer falls back to the first candidate by
  `(priority, upstream_id)` with `cause = first_candidate`. Previewing `llm` really calls the
  configured chat model; the Responses ingress is supported (routed by the latest human input).
- `keyword` — matches the latest human input (`LatestAsk`) against "keyword → candidate" rules;
  purely local, no model call. Config: `rules` (required, at least one rule), each shaped like
  `{"keywords":["python","代码"],"provider_model_id":12}`, where `keywords` has at least one
  non-empty string and `provider_model_id` is the target candidate `ai_model.id` (an `up` or
  `down` row); this strategy's target edges are derived from the rules (see "Derived candidate
  edges" above); keywords are trimmed, empty strings dropped and deduplicated case-insensitively
  (first-seen case kept). Matching is case-insensitive: a keyword containing whitespace or any
  non-ASCII character matches as a substring (covering Chinese, Japanese, Korean, Russian, etc.),
  otherwise (pure ASCII, no whitespace) it matches on Unicode word boundaries (so `api` does not
  match `capital` and `error` does not match `terrorism`; word characters are Unicode letters,
  digits or `_`, and only a word-character start/end requires a boundary, so punctuation-edged
  keywords such as `c++` and `.net` match too). When several rules hit different candidates,
  `Select` picks the first candidate in candidate order that has a matching rule; candidate order
  is `(priority, upstream_id)`. For keyword routes saved through the management API, `priority`
  is the target's 0-based first-appearance index in the rules (so the target appearing earliest
  in the rules takes precedence); legacy/manual edges keep their manual `priority`, and equal
  priorities break ties by `upstream_id`. A rule whose candidate is not in the current candidate
  set is ignored. A single
  candidate returns `single_candidate`; a match returns `keyword_match` with
  `Detail = {"keyword": <the keyword as configured, original case>}`; no match (or an empty
  `LatestAsk`) returns the first candidate in candidate order with `cause = keyword_no_match`
  (a normal result: no error, no warning).
- `simple-shuffle` — weighted random among the candidates. Config: `weights` (JSON object
  mapping the canonical positive base-10 `provider_model_id` string — e.g. `"12"`, not `"0"`,
  `"+1"`, `"01"` or whitespace-padded — to an integer 1..10000) and `default_weight` (integer
  1..10000, default `1`, used for any candidate not listed in `weights`). Empty input is
  accepted and normalised to `{"weights":{},"default_weight":1}`. Weight keys refer to candidate
  `ai_model` IDs (an upstream row, or a down row when routing recursively). This is the strategy
  used by auto-created routing instances. Cause: `simple_shuffle`.
- `least-busy` — picks the candidate with the fewest inflight requests; ties are broken at
  random. Config: `{}` only. Cause: `least_busy`.
- `latency-based` — picks randomly among the candidates whose average latency is within
  `buffer_percent` of the lowest average; streaming uses TTFT and non-streaming uses total
  latency, an empty corresponding series falls back to the other one, and no samples count as
  `0` ms (warm-up for new candidates). Config: `max_samples` (integer 1..50, default `10`,
  number of most recent samples averaged) and `buffer_percent` (integer 0..100, default `0`).
  Cause: `latency_based`.
- `usage-based` — picks the candidate with the lowest TPM usage in the current 1-minute window
  (the same counter that enforces upstream rate limits); ties are broken at random. Config:
  `{}` only. Cause: `usage_based`.
- `cost-based` — picks the candidate with the lowest currently effective price; candidates
  without a comparable price sort after priced ones, and ties keep candidate order. Config:
  `{}` only. Cause: `cost_based`.

Except for `decision`, `llm` and `keyword`, the strategies filter out candidates that have already reached their
upstream `rpm_limit` / `tpm_limit` (the same 1-minute counters that produce `429`); `cost-based`
only does so when it has more than one candidate. The TPM check uses the same reservation amount
as enforcement:
estimated input tokens plus output reserve (the first positive `max_tokens` /
`max_completion_tokens` / `max_output_tokens` in the request, otherwise 1024), capped by the
smallest positive TPM limit among the key, the key × model limit row and all candidates, and at
least 1. `decision`, `llm`, `keyword` and `cost-based` short-circuit to `single_candidate` when the candidate set
has exactly one candidate before any upstream-limit filtering (so a sole candidate is returned
even if it is over its limit; `cost-based` with more than one initial candidate still returns
`cost_based` even if filtering leaves one eligible candidate). The four filtering strategies
(`simple-shuffle`, `least-busy`, `latency-based`, `usage-based`) apply upstream-limit filtering
first and return `single_candidate` only when exactly one eligible candidate remains, so a sole
candidate that is over its upstream limit is filtered out and the request falls through to
`first_candidate`. If a strategy cannot produce a usable answer (including all candidates being
over their upstream limits, or a decision-model failure), the gateway falls back to the first
candidate by `(priority, upstream_id)` with cause `first_candidate`.

**Runtime metrics and cooldown.** Runtime-aware strategies also read per-upstream inflight
attempts, recent TTFT/total latency samples and health cooldown, merged with the current-window
upstream RPM/TPM usage above. Upstream RPM/TPM buckets are counted on every attempt even when
their limit is `0` (`0` disables rejection only), so `usage-based` and the limit pre-filter see
real usage. Each attempt increments inflight with a 10-minute lease; up to the last 50 TTFT and
total samples per model are kept for 1 hour (refreshed on each write); latency samples are
recorded only for successful attempts. Availability failures — connection/transport errors,
retryable 5xx responses and a stream interrupted after it started — count as failures;
non-retryable 4xx, 429 and client cancellation are neutral. Three failures within a 60-second
window open a 30-second cooldown for that upstream; a success clears the failure count and
cooldown. Cooled-down candidates are filtered out centrally before the strategy runs; if every
candidate is cooling down, all candidates are kept (fail-open). With `-redis-url` configured,
inflight, latency and health state is shared between replicas through Redis (key prefix
`aigate:route:`), using the same client as rate limiting; metric reads/writes are bounded (200 ms
snapshot, 500 ms finish), any Redis command error fails open (empty/zero metrics, never a failed
request) and triggers a 5-second command cooldown. With `-redis-url` empty, inflight, latency,
health and rate-limit counters are per-instance.

**Auto-created service models.** So that every configured upstream model is immediately
callable by a public name, the gateway maintains one auto-created routing instance per
`(provider, model_id)` group. Ownership is recorded in an internal `auto_key`
(`sha256(provider + "\x00" + model_id)`, hex) that is not exposed through the API; manually
created service models have no `auto_key` and are never claimed by this flow.

- **Trigger points.** Creating a provider model (`POST /admin/provider-models`), creating a
  model group, adding a group variant, importing provider models (after explicit
  `service_models` / `targets` import sections), and the one-time startup backfill.
- **Default name.** `<provider>/<model_id>`, normalised to `name_key` like any service model.
  If the name or its normalised key exceeds 191 runes, the name is truncated and suffixed with
  `-` plus the first 12 hex characters of the `auto_key`.
- **Defaults.** `display_name` = `<provider>/<model_name>` (upstream `model_id` when `model_name` is empty; truncated to 191 runes if longer),
  `enabled=true`, `routing_strategy=simple-shuffle`, `routing_strategy_args="{}"`; capability
  fields (`context_window`, `max_output_tokens`, `supports_image`, `effort_levels`) are copied
  from the upstream model. The group's variants are attached as `priority=0` /
  `enabled=true` / `auto_created=true` target edges.
- **Manual instances win.** If the computed `name_key` already belongs to a manual service
  model (or another instance), the ensure step does **not** take over, rename, modify or attach
  edges to it: it is skipped and a warning is logged. The provider-model / group / variant
  write still succeeds; import records a `skipped` detail with message
  `auto service model skipped: name key already taken`.
- **Non-destructive maintenance.** Once an auto-created instance exists, ensure only adds
  missing `auto_created` edges; it never overwrites an administrator's rename, strategy,
  strategy args, capabilities or `enabled` value, and never creates a duplicate edge when a
  manual edge already exists for the same `(service_model_id, provider_model_id)` pair.
- **Lifecycle.** Renaming an upstream `provider` / `model_id` (single-row
  `PUT /admin/provider-models/{id}`; model-group updates reject changing these fields) updates
  the auto-created attachment as follows. If other rows still share the old identity, the old
  instance's `auto_key` is **not** moved: the renamed row's `auto_created` edges are removed and
  the destination group (all rows with the new identity) is ensured, so the row attaches to the
  destination auto-created instance (created if absent, with the same name-conflict skip rule);
  the old group keeps its auto-created instance with its remaining rows. If the renamed row was
  the last row of the old identity and an old auto-created instance exists, its `auto_key`
  migrates to the new identity (the instance, its name and its existing edges are kept) and the
  destination group is then ensured to attach any pre-existing destination rows. If the new
  `auto_key` is already held by another auto-created instance, it is not overwritten: the row's
  `auto_created` edges are removed, the destination instance takes over the row, and the old
  instance is retained (now orphaned) with a warning. If no old auto-created instance exists,
  only the destination group is ensured. Manual edges, instance names, strategies, strategy
  args and capability fields are never modified by a rename, and no auto-created edges are moved
  between service models beyond deleting the renamed row's `auto_created` edges in the cases
  above. Deleting a provider model, variant row or group first removes only its
  `auto_created=true` edges, still returns `409` while manual edges remain, and **retains** the
  auto-created service model. Deleting an auto-created service model removes its ownership; a
  later provider-model create, group create or variant create (or re-import) may recreate it
  with default values, while the one-time backfill will not resurrect it once its marker is
  set.
- **One-time startup backfill.** On startup the gateway checks the internal
  `settings.auto_service_model_backfill_v1` marker (not exposed by `/admin/settings`). When it
  is false, the gateway ensures an instance for every existing `(provider, model_id)` group,
  skipping name conflicts with a warning, then sets the marker to true. A failure only logs a
  warning and leaves the marker false so the next start retries.

**Billing and observability.** The routing model calls (`decision` and `llm`) are recorded in
usage detail with `count_toward_quota = 0`: their cost is visible but does not consume the
user's quota. Usage
rows record both `provider_model_id` (the upstream that served the request) and
`service_model_id` (the downstream name). The served upstream `model_id` is reported in the
`X-AIGate-Routed-Model` response header (and `X-AIGate-Fallback-Model` when a fallback applied);
the response body echoes the downstream `name` the client asked for. Earlier builds also
returned a router identifier header; that header is gone, and usage has no `router_id` column.

### 3.12 Request Logs

Request logs record the client-side request/response pair for a fixed set of inference
ingresses (POST `/v1/chat/completions`, `/v1/messages`, `/v1/responses`, `/v1/decisions`,
`/decisions`, `/v1/systemone` and `/systemone`; `/v1/embeddings`, `/v1/images/generations`
and `/v1/rerank` are not captured). Keyword guardrail matches in either body are replaced
with masked fragments before storage. They are **off by default** (`-request-log=none`): the two routes below are
registered only when a plugin is enabled and return `404` otherwise. Only admins can
read them (they hang off the existing `/admin/` auth subtree). Each captured request
carries an `X-AIGate-Request-Id` response header equal to the log row's `id`. See
[docs/request-log.md](request-log.md) for the plugin contract, per-implementation
configuration, retention and the recipe for adding an implementation.

#### GET /admin/request-logs

Paginated request-log rows, newest first. **Rows contain metadata only** — no request or
response bodies and no headers; fetch `GET /admin/request-logs/{id}` for the full entry.
All 14 filter parameters are optional and may be combined; `0` / empty means "no filter".

| Parameter | Type | Notes |
|-----------|------|-------|
| `start` / `end` | string | Time range. `YYYY-MM-DD` (business timezone, whole day; `end` includes that day) or RFC3339 (`2026-11-25T10:30:00+08:00` / `...Z`). Both bounds are normalised to a half-open UTC interval `[start, end)`: a date `end` becomes exclusive via +1 day, an RFC3339 `end` is exclusive as given. A value containing `T` is parsed as RFC3339. `start > end` → `400 invalid time range`. |
| `api_key_id` | integer | Filter by key. The admin plane resolves the key's current `proxy_token_hash` and filters on it; an unknown key → `404 api key not found`. When given together with `api_key_hash`, `api_key_id` wins. |
| `api_key_hash` | string | Filter directly by credential sha256 hex. **After a key rotate, older rows are reachable only via this parameter**, not `api_key_id`. |
| `model` | string | Exact match on the model name parsed from the request body. |
| `provider_model_id` | integer | Filter by the upstream deployment row actually used or last attempted for the request (`ai_model.id`). Requests rejected before forwarding have no upstream attempt and record `0`. Unlike `model`, which matches the name parsed from the request body, this matches the concrete upstream row chosen by routing. |
| `path` | string | Exact match on the ingress path, e.g. `/v1/messages`. |
| `status_code` | integer | Exact HTTP status code match. |
| `stream` | bool | `true` / `false` — only streaming or non-streaming rows. |
| `min_latency_ms` / `max_latency_ms` | integer | Inclusive latency bounds (ms). `min > max` → `400 invalid latency range`. |
| `q` | string | Full text, best effort: `LIKE` in sqlite, `multi_match` in ES, literal CQL search in CLS; no consistent scoring is promised. |
| `page` / `page_size` | integer | Defaults `1` / `50`; `page_size` capped at `500`. `(page-1)*page_size + page_size` must not exceed the shared `10000` result window, else `400 page out of range`. |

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

`logs` is `[]` (never `null`) when nothing matches. `model` is the model name parsed from
the request body, while `provider_model_id` is the upstream `ai_model.id` actually used or
last attempted for the request; it is `0` when no upstream was attempted, including
requests rejected before forwarding. All built-in implementations return the same
field set and the same filter/pagination semantics. `created_at` is UTC; `error` is a
status classification only when `status_code >= 400`; `truncated` marks a body cut at the
capture limit: the request body follows `-max-request-body-mb` (default 200 MiB) and the
response body is capped at 1 MiB. `username` / `key_name` are resolved by the admin plane from
`api_key_hash` against the current key and user; `prompt_tokens` / `completion_tokens` /
`prompt_cache_read_tokens` / `cost_platform_nanos` / `provider` are enriched from the
matching usage log by completion time and latency (empty or `0` when unmatched);
`ttft_ms` is the streaming first-byte latency in milliseconds and is `0` for
non-streaming or historical rows.

Errors: `400` (invalid parameter, time/latency range, or page outside the result
window), `401` (missing/invalid token), `403` (not an admin), `404` (`api key not found`
when `api_key_id` refers to a missing key), `500` (storage error).

#### GET /admin/request-logs/{id}

Returns the full entry for one request: the list row plus `request_body`,
`response_body`, `request_headers` and `response_headers`. `request_body` is the
client request body as sent; `response_body` is the response body (the raw SSE bytes
for streaming responses); keyword guardrail matches in either body are masked before
storage and unmatched content is stored as-is. Header fields are JSON objects of whitelisted headers.
Credential headers are never stored.

Path parameter `id` — the 32-character hex request ID from `X-AIGate-Request-Id`.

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

Errors: `400` (empty id), `401` (missing/invalid token), `403` (not an admin),
`404` (`request log not found`), `500` (storage error).

### 3.13 MCP servers

> **Soft delete:** the delete endpoints for this section's resources are logical deletes — the row is retained in the database with `deleted_at` set (not physically removed) and can be recovered by ops.

The admin plane registers upstream MCP servers, probes connectivity and reads tool catalogs.
Everything lives under the existing `/admin/` subtree and is always registered. The admin
plane still uses a `role=admin` `gk-…` token, unrelated to the `sk-ag-…` key authentication of
the downstream MCP plane.

| Method | Path | Notes |
|--------|------|-------|
| GET | `/admin/mcp/servers` | List (includes disabled); optional `enabled=true|false`, `keyword` (case-insensitive substring of name/alias/prefix/description) |
| POST | `/admin/mcp/servers` | Create, 201 |
| POST | `/admin/mcp/servers/test` | Probe an unsaved form |
| GET | `/admin/mcp/servers/{id}` | Detail |
| PUT | `/admin/mcp/servers/{id}` | Partial update |
| DELETE | `/admin/mcp/servers/{id}` | Delete; also deletes the referencing key grants in one transaction |
| POST | `/admin/mcp/servers/{id}/test` | Probe a saved server |
| GET | `/admin/mcp/servers/{id}/tools` | Full tool catalog (including filtered-out tools, each marked `allowed`) |
| GET | `/admin/mcp/servers/{id}/summary` | Read-only summary: latest probe health, interval call summary and current key grants; optional `start` / `end` (`YYYY-MM-DD` in the business time zone or RFC 3339) |

Server object:

| Field | Type | Notes |
|-------|------|-------|
| `id` | integer | Server-assigned. |
| `name` | string | Unique name; also the `/mcp/{name}` path value. |
| `alias` | string | Optional alias; when non-empty, used as the tool-name prefix. |
| `prefix` | string | Tool-name prefix computed on write from `alias` (else `name`) and unique; not accepted as input. |
| `description` | string | Description. |
| `transport` | string | `http` (Streamable HTTP) or `sse`; defaults to `http`. |
| `url` | string | Upstream MCP server URL. |
| `auth_mode` | string | `none` (default), `credential` or `bearer`. `credential` injects each secret item's `key` as the header name; `bearer` takes the credential's first header secret value and sends `Authorization: Bearer <value>` (an existing `Bearer ` prefix is not duplicated). |
| `credential_id` | integer | Required and `> 0` with `auth_mode=credential` or `bearer`, otherwise must be `0`. Responses return only the ID, never the credential plaintext. |
| `custom_headers` | object | JSON object of custom headers; values must be strings and `Authorization` / `x-api-key` are forbidden; empty object as `{}`. |
| `tool_allowlist` / `tool_denylist` | array | Server-level allow/deny lists; the deny list wins. An empty array disables that list. |
| `timeout_seconds` | integer | Per-RPC context timeout in seconds (default 60); no client-level timeout, so SSE long-lived connections are not cut short. |
| `enabled` | boolean | Defaults to `true`; disabled servers are absent from the registry and tool catalog. |
| `created_at` / `updated_at` | string | RFC 3339 timestamps. |

`name` and `alias` must match `^[A-Za-z0-9][A-Za-z0-9_.]{0,63}$` (no `-`, which is the
tool-name separator) and cannot be a reserved route word (`enabled` / `sse` / `toolsets`);
violations produce
`400 prefix must match ^[A-Za-z0-9][A-Za-z0-9_.]{0,63}$ (hyphen is the tool-name separator)`
or `400 prefix "<name>" is a reserved route word`. A non-string `custom_headers` value yields
`400 custom headers value for "<key>" must be a string`; a credential header yields
`400 custom headers must not set credential header "<key>"`. Duplicate name/prefix yields
`409 mcp server name or prefix already exists`. An invalid path id yields
`400 invalid mcp server id`. An invalid `transport` or `auth_mode` yields
`400 transport must be "http" or "sse"` or `400 auth mode must be "none", "credential" or "bearer"`.

Create, partial update and "probe an unsaved form" share one input object (all fields above
except `id` / `prefix` / `created_at` / `updated_at` are optional): creation fills omitted
fields from column defaults, updates change only present fields, and changing `name` / `alias`
recomputes `prefix`. Every write reloads the in-process registry and invalidates the tool
catalog cache immediately. The in-process registry also refreshes from the database every
30 seconds; unchanged snapshots are not rebuilt, and a changed snapshot invalidates the tool
catalog cache.

`GET /admin/mcp/servers` responds `200 OK`:

```json
{"mcp_servers": [ /* server objects */ ]}
```

`mcp_servers` is `[]` (never `null`) for an empty list or an empty filter result. An `enabled`
value other than `true`/`false` yields `400 enabled must be true or false`.

`POST /admin/mcp/servers/test` and `POST /admin/mcp/servers/{id}/test` connect to the upstream,
complete `initialize` and fetch `tools/list`, following the same convention as §3.1's model
connectivity probe: **always 200**, with success/failure in `ok`; only "server not found" (404),
"invalid id" (400), unreadable/invalid stored config (500) and credential-resolution failures
(500) use the unified error envelope:

| Field | Type | Notes |
|-------|------|-------|
| `ok` | boolean | Whether the probe succeeded. |
| `latency_ms` | integer | Round-trip time in milliseconds. |
| `server_name` / `server_version` | string | Server info from the upstream `initialize` result. |
| `tool_count` | integer | Size of the full upstream tool catalog. |
| `tools_preview` | array | `[{name, description}]`, at most 10 entries; `[]` on failure. |
| `error_kind` | string | Failure classification (e.g. `timeout` / `unauthorized` / `unreachable`); `""` on success. |
| `message` | string | Failure hint; the raw upstream error chain (which may contain URLs and credential plaintext) is never echoed. |

HTTP 401/403 from the upstream yields `error_kind=unauthorized` with
`message=upstream rejected credential`.

`GET /admin/mcp/servers/{id}/tools` responds `200 OK`, including tools filtered out by the
server-level allow/deny lists; a config/credential failure or an upstream catalog failure
returns the unified `500 internal server error`:

```json
{"tools": [{"name": "echo", "description": "Echo the input", "allowed": true}]}
```

**Probe health cache.** Only a probe of a saved server (`POST /admin/mcp/servers/{id}/test`)
records the latest probe result (`last_probe_at` / `last_probe_ok` / `last_probe_latency_ms` /
`last_probe_tool_count` / `last_probe_error_kind` on `mcp_servers`) before the response is
written. The write is best-effort (a database failure only logs, leaving the probe response and
status code unchanged), leaves `updated_at` untouched and writes no admin audit row. The
unsaved-form probe (`POST /admin/mcp/servers/test`), catalog fetches and data-plane tool calls
never write the cache. An in-flight probe is discarded if the server's connection fields changed
(or the row was deleted) in the meantime. `PUT /admin/mcp/servers/{id}` resets the cache to
"never probed" in the same update whenever a connection field (`transport` / `url` / `auth_mode` /
`credential_id` / `custom_headers` / `timeout_seconds`) actually changes; changing only `name` /
`alias` / `description` / `enabled` / `tool_allowlist` / `tool_denylist` keeps it.

`GET /admin/mcp/servers/{id}/summary` is read-only: it runs no upstream probe and never writes
the cache. `start` and `end` are optional (`YYYY-MM-DD` in the business time zone, or RFC 3339);
omitting both leaves the interval unbounded (call-record retention still applies), a date-form
`end` includes that day, and the interval is half-open `[start, end)`. Processing order: parse the
path `id`, parse the dates, load the server, then aggregate. An invalid `id` yields
`400 invalid mcp server id`; invalid bounds yield `400 invalid start` / `400 invalid end` and an
inverted interval `400 invalid time range`; a missing or deleted server yields
`404 mcp server not found`; database failures use the unified 500 envelope.

Response `200 OK`:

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

| Field | Type | Notes |
|-------|------|-------|
| `health` | object \| null | `null` when the server was never probed; otherwise `{probed_at, ok, latency_ms, tool_count, error_kind}`. When `ok=false`, `error_kind` is one of the closed set `timeout` / `unauthorized` / `unreachable` / `invalid_config` and `tool_count` is `0`; on success `error_kind` is `""`. |
| `calls.total_calls` | integer | Total calls by this server in the interval. |
| `calls.error_calls` | integer | Failing calls in the interval; a row is failing when `is_error = true OR error_kind <> ''`. |
| `calls.avg_latency_ms` | integer | Average latency over all calls in the interval, rounded to whole milliseconds; `0` when there are no calls. |
| `calls.by_tool` | array | Grouped by `tool_name` (early failures may be `""`); each `{tool_name, calls, errors, avg_latency_ms}`, sorted by `calls DESC, tool_name ASC`. |
| `calls.by_error_kind` | array | Failing rows only, grouped by `error_kind` (`""` means the upstream tool returned an error); each `{error_kind, calls}`, sorted by `calls DESC, error_kind ASC`. |
| `calls.recent_failures` | array | Up to 50 failing rows in the interval ordered by `created_at DESC, id DESC`: `{created_at, tool_name, namespaced_tool_name, error_kind, api_key_id, api_key_name, user_id, user_name, user_type, latency_ms, request_id}`. |
| `authorizations` | array | Current valid (non-deleted) key grants for the server, unaffected by `start` / `end`, sorted by `api_key_id ASC`: `{api_key_id, api_key_name, api_key_prefix, api_key_enabled, user_id, user_name, user_type, allowed_tools}`. Disabled keys are still listed with `api_key_enabled=false`; `allowed_tools: []` means all tools of the server (still bounded by the server-level allow/deny lists). |

Every array is `[]` (never `null`) on empty results. The failure rate is not returned; compute
`error_calls / total_calls`. `recent_failures` never includes argument/result bodies or error
messages, and its name joins deliberately ignore `deleted_at`: a soft-deleted key or user still
shows its last name, and only a physically missing row yields `""`.

`DELETE /admin/mcp/servers/{id}` returns the usual `200 OK` `{"ok": true}`.

Deleting a credential still referenced by an MCP server makes `DELETE /admin/credentials/{id}`
return `409 credential is referenced by %d mcp server(s); detach them before deleting`
(model references use `... %d model(s) ...` and Agent references use `... %d agent(s) ...`;
all three are checked, MCP references first, then models, then Agents).

### 3.14 Guardrails

> **Soft delete:** the delete endpoints for this section's resources are logical deletes — the row is retained in the database with `deleted_at` set (not physically removed) and can be recovered by ops.

Guardrails inspect request and response text at `pre_call`, `post_call` and `logging_only`
stages. Configuration lives in three MySQL tables (`guardrails`, `guardrail_bindings`,
`guardrail_runs`); the deployment and operations runbook is
[docs/guardrail.zh-CN.md](guardrail.zh-CN.md). All routes below require the admin token
(`auth.RequireAdmin`). Writes persist first and then synchronously reload the engine snapshot
on the current instance; other instances converge within the 30 s snapshot TTL.

Four kinds are registered: `keyword` (local keywords/regex), `llm_judge` (LLM judge),
`decision_model` (decision model) and `http` (generic remote HTTP guardrail).

`keyword` rules accept `block` / `mask` / `log` / `tokenize`. `tokenize` replaces matched
spans with reversible tokens (`[[AIGATE_PII:<TYPE>:<16 hex>]]`) before forwarding and restores
them in the response; mappings live in memory or Redis (`-redis-url`), encrypted with the
master key. Scope is the virtual key plus an optional session id from `X-AIGate-Session-Id`
(header precedence) or `metadata.session_id` (stripped before forwarding). Without a master
key, or on storage errors, `tokenize` degrades to the irreversible `mask_tag`. Request and
response logs/callbacks record masked PII fragments (`ab****om`) instead of raw text.

**Guardrail object** (returned by the list, detail, create and update routes):

| Field | Type | Notes |
|-------|------|-------|
| `id` | integer | Server-assigned. |
| `name` | string | Unique, 1–128 characters. |
| `kind` | string | One of the registered kinds. |
| `enabled` | bool | Only an admin can disable a guardrail. |
| `event_hooks` | array | Non-empty subset of `pre_call`, `post_call`, `logging_only`. |
| `action` | string | Default action (`block` when omitted); `action_effective=false` means it is display-only for this kind. |
| `action_effective` | bool | `true` only for `llm_judge`, whose top-level action is the action source. |
| `failure_mode` | string | `fail_open` / `fail_closed`, explicitly stored; `keyword` is always `fail_closed`, `llm_judge` always `fail_open`. |
| `stream_mode` | string | `off` / `observe` / `buffer` (stored value). |
| `timeout_ms` | integer | 100–60000, default 5000. |
| `config` | object | Kind-specific JSON, validated with `DisallowUnknownFields`; secret values are masked on read, so **`config` from a read is not a write-back payload**. |
| `bindings` | array | Binding objects, `[]` when unbound. |
| `runtime` | object | **This instance's** runtime state: `invalid`, `last_error` (optional), `effective_stream_mode`, `downgrade_reason` (optional). Not a database field. |
| `created_at` / `updated_at` | string | RFC 3339 timestamps. |

**Binding object**: `id`, `guardrail_id`, `scope` (`site` / `model` / `key`), `target_id`
(`0` for `site`), `enabled`, `created_at`. `scope=model` refers to a **downstream service model**
(`ai_model.id` of a `down` row, i.e. a service model), so binding a guardrail to a public name does not drift when its routing
candidates change. Deleting a service model or key also deletes its bindings in the same
transaction.

**Run object** (`guardrail_runs`): `id`, `request_id`, `api_key_id`, `user_id`, `group_id`,
`model`, `guardrail_id`, `guardrail_name`, `kind`, `stage`, `action`, `latency_ms`,
`score` (nullable), `detail` (structured JSON; never contains the original text), `created_at`.

#### GET /admin/guardrails

```json
{"items": [ /* guardrail objects with bindings and runtime */ ]}
```

`items` is `[]` (never `null`). The `runtime` sub-object is per instance; in a multi-instance
deployment a downgrade seen here is not a cluster-wide fact.

#### POST /admin/guardrails

| Field | Type | Required | Default | Notes |
|-------|------|----------|---------|-------|
| `name` | string | **yes** | — | Unique, 1–128 characters. |
| `kind` | string | **yes** | — | Must be a registered kind. |
| `enabled` | bool | no | `true` | |
| `event_hooks` | array | **yes** | — | Non-empty, only `pre_call` / `post_call` / `logging_only`; duplicates rejected. |
| `action` | string | no | `block` | `llm_judge` / `decision_model` only accept `block` / `log`; `keyword` / `decision_model` reject `mask`; `http` **rejects the field when present**. |
| `failure_mode` | string | no | kind default | `keyword` only `fail_closed`; `decision_model` / `http` accept `fail_open` / `fail_closed`; `llm_judge` **rejects the field when present** (always fail-open). |
| `stream_mode` | string | no | `observe` | `off` / `observe` / `buffer`. |
| `timeout_ms` | integer | no | `5000` | 100–60000; a kind-specific `config.timeout` takes precedence. |
| `config` | object | **yes** | — | Validated by the kind; unknown keys are rejected. `http` also rejects a `url` pointing at `/v1/*` and an unknown `credential_id`. `llm_judge` / `decision_model` configs require `model_id` to be an `up` row of the matching protocol family: `llm_judge` must be a chat-family model (image / embedding / rerank / decision models are rejected as chat models), `decision_model` must be a decision-protocol model. |
| `bindings` | array | no | — | Whole-set binding replacement; each item is `{scope, target_id, enabled}`. |

```bash
curl -X POST http://127.0.0.1:8080/admin/guardrails \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"name": "prompt-injection-filter", "kind": "keyword",
       "event_hooks": ["pre_call"], "failure_mode": "fail_closed",
       "config": {"words": [{"value": "ignore previous instructions", "action": "block"}]},
       "bindings": [{"scope": "site", "target_id": 0, "enabled": true}]}'
```

Response `201 Created` — a guardrail object. Statuses: `400` (invalid JSON, unknown field,
validation failure, duplicate name, bad binding), `401`, `403`, `500` (storage error or
`guardrail_reload_failed`).

#### GET /admin/guardrails/{id}

Response `200 OK` — one guardrail object with its full (masked) config and bindings.
`400` (invalid path id), `401`, `403`, `404` (`guardrail not found`), `500`.

#### PUT /admin/guardrails/{id}

Partial update; any field of the create body may appear. Pointer fields distinguish "absent"
from an explicit zero value, so `enabled: false`, `config: {}` and `bindings: []` are honoured.
`bindings`, when present, replaces the whole set; if the guardrail row was saved but the binding
replacement failed, the response is `400`/`500` with a `guardrail saved, but bindings were not
replaced: …` message. Response `200 OK` — the updated guardrail object.

**Do not PUT back the `config` from a `GET`**: secret-like values are masked on read (e.g.
`header_secrets.Authorization: "api_key"` becomes `"ap***ey"`), and writing a mask back would
replace the real credential key and break the guardrail at runtime (`has no usable header secret`,
503 under `fail_closed`). Such a `config` is rejected with `400`; either re-send the original
secret keys or omit `config` to keep the stored value (the same applies to `POST`).

#### DELETE /admin/guardrails/{id}

Deletes the guardrail and its bindings; returns `200 OK` `{"ok": true}`.
`400`/`401`/`403`/`404`/`500` as above.

#### GET /admin/guardrails/kinds

```json
{"items": [{"name": "keyword", "actions": ["allow", "flag", "mask", "block"],
            "supports_mask": true,
            "events": ["pre_call", "post_call", "logging_only"],
            "failure_modes": ["fail_closed"], "default_failure_mode": "fail_closed",
            "buffer_ok": false}]}
```

One item per registered kind (sorted): supported `actions`, `supports_mask`, supported `events`,
allowed `failure_modes`, `default_failure_mode` and whether the kind may run with
`stream_mode=buffer` (`buffer_ok`).

#### GET /admin/guardrails/presets

```json
{"items": [{"name": "credit_card", "category": "Payment Card Patterns", "description": "…",
            "embedded": true, "contextual": false, "default_action": ""}]}
```

The embedded preset pattern library; `embedded` marks an in-gateway implementation,
`contextual` a pattern with a nearby-keyword constraint, and `default_action` a preset's
built-in action (none of the 15 retained presets carries one).

#### GET /admin/guardrails/templates

```json
{"items": [ /* template summaries: id, title, description, complexity, tags,
              definition count, parameters, availability */ ]}
```

Lists the 3 embedded policy templates. The optional `lang` query parameter selects the language
of the card display fields (`title`, `description`, `complexity`, `tags`, and parameter
`label`/`placeholder`): `zh-CN` serves Chinese from the embedded Chinese overlay; any other value
(including `en`, absent, or unknown) serves English. Missing translations fall back to English.
Statuses: `401`, `403`, `503` (embedded template data could not be loaded).

#### POST /admin/guardrails/templates/{id}/instantiate

Instantiates one template in a single transaction. Body (all fields optional):
`parameters` (string map), `model_id` (chat model used by `llm_enrichment`; must be a chat-family
model — image / embedding / rerank / decision models are rejected), `name_prefix`.

```json
{"created": [ /* names of the created guardrails */ ],
 "skipped": [{"name": "…", "reason": "name already exists"}],
 "note": "created guardrails are disabled and unbound; review and enable them individually; …"}
```

Created guardrails are **always `enabled=false` and unbound**. `llm_enrichment` templates make
two real upstream calls and abort the whole instantiation (rolled back) on failure.
Statuses: `400` (invalid body / parameter), `401`, `403`, `404` (unknown template),
`500`, `502` (`llm_enrichment` failure), `503` (dependency unavailable).

#### GET /admin/guardrails/{id}/bindings

```json
{"bindings": [ /* binding objects */ ]}
```

`400` (invalid path id), `401`, `403`, `404` (`guardrail not found`), `500`.

#### PUT /admin/guardrails/{id}/bindings

Whole-set replacement; `bindings` is required and may be `[]` to unbind everything.
`scope` ∈ `site|model|key`; `scope=site` requires `target_id=0`, `model` (`ai_model.id` of a `down` row) /
`key` (`api_keys.id`) must reference an existing target; `(scope, target_id)` must not repeat. Response `200 OK` —
`{"bindings": [...]}` with the stored rows.

#### POST /admin/guardrails/{id}/test

```json
{"texts": ["用户提示词"], "metadata": {"model": "gpt-4o", "stage": "pre_call"}}
```

`texts` is required and non-empty; `metadata` may carry `model`, `stage` (default `pre_call`),
`route`, `input_type`, `request_id`, `stream`. The test uses the guardrail's **current**
configuration even when `enabled=false`, is not restricted by `event_hooks`, does **not**
write `guardrail_runs` and does **not** send webhooks — but `llm_judge`, `decision_model` and
`http` guardrails **make real upstream calls and consume them**.

```json
{"action": "block",
 "results": [{"guardrail_name": "pii", "kind": "keyword", "action": "block",
              "event": "pre_call", "reason": "…", "categories": ["secret"],
              "score": null, "latency_ms": 2}],
 "note": "test is not restricted by event_hooks; …"}
```

Statuses: `400` (invalid body, unknown guardrail or invalid config), `401`, `403`,
`429` (per-admin rate limit: 20 calls per minute), `500`,
`503` (guardrail unavailable / engine not assembled).

#### GET /admin/guardrail-runs

Paginated run records, newest first. Optional query parameters: `request_id`, `guardrail_id`,
`action`, `start` / `end` (`YYYY-MM-DD` or RFC3339, normalised to the half-open UTC interval
`[start, end)`), `page` (default `1`), `page_size` (default `50`, cap `500`).

```json
{"runs": [ /* run objects; detail is structured JSON, never the original text */ ],
 "total": 42, "page": 1, "page_size": 50}
```

Statuses: `400` (invalid filter), `401`, `403`, `500`.

#### GET /admin/guardrail-runs/{id}

Response `200 OK` — one run object including `detail`. `400` (invalid path id), `401`, `403`,
`404` (`guardrail run not found`), `500`.

**Data-plane contract.** Guardrails add three incremental response headers:
`X-AIGate-Request-Id` (32 hex, shared with `guardrail_runs.request_id` and the request log),
`X-AIGate-Guardrails` (comma-separated names of guardrails executed in `pre_call`, by ID) and
`X-AIGate-Guardrail-Outcome` (`allow` / `flag` / `mask` / `block` / `error`, when the decision
is known). Errors use the standard `{"error": {...}}` envelope with `type` set to
`guardrail_violation` (`400` on a `block`), `guardrail_unavailable` (`503` under
`fail_closed`) or `unknown_guardrail` (`400`); a failed admin-plane snapshot reload uses
`guardrail_reload_failed` (`500`). The error detail may add `guardrail_name`,
`guardrail_kind`, `stage` and `categories`. Request `metadata.guardrails` may **name**
guardrails to enable but has no key to disable them; the key is stripped before forwarding.

### 3.15 Audit Logs

Admin-plane write operations are recorded in an append-only audit log
(`admin_audit_logs`): fallback request-level rows plus handler-supplied action, resource and
field-level before/after changes. Sensitive fields (secrets, tokens, header maps and
credential-bearing URLs) are redacted before persistence. There are no audit write or delete
endpoints; the log is read-only over the API.

#### GET /admin/audit-logs

Paginated audit rows, newest first (`created_at DESC, id DESC`). All query parameters are
optional and may be combined; `0` / empty means "no filter".

| Parameter | Type | Notes |
|-----------|------|-------|
| `actor_id` | integer | Filter by the acting user ID. |
| `action` | string | Exact match on the audit action, e.g. `create`, `update`, `delete`, `rotate`. |
| `resource_type` | string | Exact match on the resource type, e.g. `user`, `api_key`, `settings`. |
| `resource_id` | integer | Filter by the affected resource ID. |
| `start` / `end` | string | Time range. `YYYY-MM-DD` (business timezone, whole day; a date-form `end` includes that day) or RFC3339. Both bounds are normalised to a half-open UTC interval `[start, end)`; a value containing `T` is parsed as RFC3339. `start > end` → `400 invalid time range`. |
| `page` / `page_size` | integer | Defaults `1` / `50`; `page_size` capped at `500`. Unlike request logs, there is no result-window cap. |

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

`logs` is `[]` (never `null`) when nothing matches. `changes` is `[]` when a row has no
field-level detail or its stored JSON cannot be decoded. `action` is empty for fallback
request-level rows; `resource_type` / `resource_id` / `resource_name` are empty or zero when no
handler described the request. `path` excludes the query string, `client_ip` is derived from
the connection address only, and `actor_username` / `resource_name` are snapshots from the time
of the action.

Errors: `400` (invalid parameter or time range), `401` (missing/invalid token), `403` (not
an admin), `500` (storage error).

#### GET /admin/audit-logs/export

Streams every audit row matching the filters as a CSV attachment (`Content-Type: text/csv;
charset=utf-8`, `Content-Disposition: attachment; filename="audit-logs.csv"`). Query parameters
are the same filters as `GET /admin/audit-logs` (`actor_id`, `action`, `resource_type`,
`resource_id`, `start`, `end`) with identical validation and `400` messages; pagination
parameters are not accepted (`page` / `page_size` are ignored). Rows are written in ascending
`id` order with no row cap. The header is `id, created_at, actor_id, actor_username, action,
resource_type, resource_id, resource_name, changes, method, path, status_code, client_ip`;
`created_at` is RFC 3339 UTC and `changes` is compact JSON array text (`[]` when empty or
undecodable). Errors: `400` (invalid parameter or time range), `401`, `403`, `500`. A failure
after streaming starts only aborts the response.

### 3.16 Agent registry

> **Soft delete:** deleting an Agent is logical — the row is retained with `deleted_at` set.

The admin plane registers upstream A2A Agents, probes their Agent cards and refreshes the stored
card snapshot. The in-process Agent registry refreshes from the database every 30 seconds;
unchanged snapshots are not rebuilt. The data-plane routes are described in §2 "A2A Agent data plane".

| Method | Path | Notes |
|--------|------|-------|
| GET | `/admin/agents` | List (includes disabled); optional `enabled=true|false` |
| POST | `/admin/agents` | Discover the Agent card, then create (201) |
| POST | `/admin/agents/discover` | Probe an unsaved form; does not persist or write an audit entry |
| GET | `/admin/agents/{id}` | Detail |
| PUT | `/admin/agents/{id}` | Partial update; `name` is immutable |
| DELETE | `/admin/agents/{id}` | Delete; also deletes the referencing key grants in one transaction |
| POST | `/admin/agents/{id}/refresh` | Re-discover with the stored settings; a failure keeps the old snapshot and returns 502 |
| GET | `/admin/agents/{id}/summary` | Read-only summary: latest probe health, interval call summary and current key grants; optional `start` / `end` (`YYYY-MM-DD` in the business time zone or RFC 3339) |

Agent object:

| Field | Type | Notes |
|-------|------|-------|
| `id` | integer | Server-assigned. |
| `name` | string | Unique name, also the `/a2a/{name}` path value; must match `^[a-z0-9][a-z0-9-]{0,63}$`. |
| `description` | string | Description; falls back to the card's `description` when empty. |
| `card_url` | string | Upstream Agent card URL (absolute `http(s)`, no userinfo). |
| `jsonrpc_url` | string | Upstream JSON-RPC interface selected from the card by the latest discovery/refresh. |
| `protocol_version` | string | Declared A2A protocol version computed by the latest discovery/refresh, normalized to `Major.Minor` (from the top-level declaration for 0.3 cards, from the selected interface for 1.0 cards); determines the downstream card shape and version negotiation. |
| `card` | object | Raw upstream card snapshot as stored. |
| `auth_mode` | string | `none` (default) or `credential`; `credential` requires `credential_id > 0`, other modes require `0`. |
| `credential_id` | integer | Referenced credential ID; only the ID is ever returned. |
| `timeout_seconds` | integer | Discovery and forwarding timeout in seconds, `1..3600` (default 60). |
| `enabled` | boolean | Defaults to `true`; disabled Agents are not registered on the data plane (`/a2a/{name}` returns 404) but still appear in the admin list. |
| `created_at` / `updated_at` | string | RFC 3339 timestamps. |

Discovery rules: a bare `card_url` (no path) tries `/.well-known/agent-card.json` and then
`/.well-known/agent.json`; a `card_url` with a path is fetched once as given. The response must be a
JSON object carrying a JSON-RPC interface. Redirects must stay same-origin with `card_url` for
every auth mode; with `auth_mode=credential`, the selected JSON-RPC interface must also stay
same-origin with `card_url`. A duplicate name returns
`409 agent name already exists`; an invalid path id returns `400 invalid agent id`, a missing Agent
returns `404 agent not found`, and card discovery failures return `502`.

**Probe health cache.** Creating an Agent (`POST /admin/agents`) stores the successful discovery as the
latest probe health (`last_probe_at` / `last_probe_ok` / `last_probe_latency_ms` /
`last_probe_skill_count` / `last_probe_error_kind` on `agents`) in the same INSERT; creation failure
writes nothing. `PUT /admin/agents/{id}` resets the cache to "never probed" in the same update whenever
a connection field (`card_url` / `auth_mode` / `credential_id` / `timeout_seconds`) actually changes; a
failed rediscovery returns 502 without persisting anything and keeps the old health. A successful
connection-field update then conditionally writes the fresh successful probe back using the updated
connection fields; if concurrent partial updates leave a connection configuration no probe covered, the
conditional write is discarded and health stays "never probed". Changing only `description` or `enabled`
keeps the cache. `POST /admin/agents/{id}/refresh` writes success health together with the refreshed card
snapshot (same `probed_at` / `card_fetched_at` timestamp); a failed refresh writes failure health (when
the request was not cancelled) before still returning 502 with the old snapshot kept. The health write
itself leaves `updated_at` untouched and writes no admin audit row (on a successful refresh `updated_at`
still changes through the existing card snapshot update); a conditional write is discarded when
connection fields changed or the Agent was deleted in the meantime, and its database failure only logs
without changing the response or status code. When a refresh fails and the request was cancelled or
disconnected (`r.Context().Err() != nil`), it is treated as an incomplete probe and writes no health. Rows that existed
before this feature (migration) have `last_probe_at = NULL` until the next write, so their summary
`health` is `null`.

`GET /admin/agents/{id}/summary` is read-only: it runs no upstream probe and never writes the cache.
`start` and `end` are optional (`YYYY-MM-DD` in the business time zone, or RFC 3339); omitting both
leaves the interval unbounded (call-record retention still applies), a date-form `end` includes that day,
and the interval is half-open `[start, end)`. Processing order: parse the path `id`, parse the dates,
load the Agent, then aggregate. An invalid `id` yields `400 invalid agent id`; invalid bounds yield
`400 invalid start` / `400 invalid end` and an inverted interval `400 invalid time range`; a missing or
deleted Agent yields `404 agent not found`; database failures use the unified 500 envelope.

Response `200 OK`:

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

| Field | Type | Notes |
|-------|------|-------|
| `health` | object \| null | `null` when the Agent was never probed; otherwise `{probed_at, ok, latency_ms, skill_count, error_kind}`. When `ok=false`, `error_kind` is one of the closed set `timeout` / `unauthorized` / `unreachable` / `invalid_card` / `invalid_config` and `skill_count` is `0`; on success `error_kind` is `""` and `skill_count` is the number of skills in the probed card. Health error kinds are a separate closed set from call error kinds. |
| `calls.total_calls` | integer | Total calls by this Agent in the interval. |
| `calls.error_calls` | integer | Failing calls in the interval; a row is failing when `is_error = true OR error_kind <> ''`. |
| `calls.avg_latency_ms` | integer | Average latency over all calls in the interval, rounded to whole milliseconds; `0` when there are no calls. |
| `calls.by_method` | array | Grouped by `method` (early failures may be `""`); each `{method, calls, errors, avg_latency_ms}`, sorted by `calls DESC, method ASC`. |
| `calls.by_error_kind` | array | Failing rows only, grouped by `error_kind` (the empty-string group exists only for compatibility); each `{error_kind, calls}`, sorted by `calls DESC, error_kind ASC`. Call error kinds reuse the existing enum `upstream_timeout` / `upstream_unreachable` / `upstream_error` / `invalid_request` / `client_canceled`. |
| `calls.recent_failures` | array | Up to 50 failing rows in the interval ordered by `created_at DESC, id DESC`: `{created_at, method, error_kind, status_code, api_key_id, api_key_name, user_id, user_name, user_type, latency_ms, request_id}`. |
| `authorizations` | array | Current valid (non-deleted) key grants for the Agent, unaffected by `start` / `end`, sorted by `api_key_id ASC`: `{api_key_id, api_key_name, api_key_prefix, api_key_enabled, user_id, user_name, user_type}`. Grants are whole-Agent (there is no `allowed_tools`). Disabled keys are still listed with `api_key_enabled=false`. |

Every array is `[]` (never `null`) on empty results. The failure rate is not returned; compute
`error_calls / total_calls`. `recent_failures` never includes request/response bodies or error messages,
and its name joins deliberately ignore `deleted_at`: a soft-deleted key or user still shows its last name,
and only a physically missing row yields `""`. The same rule applies to the owner names in
`authorizations`.

### 3.17 Agent context prompt policies

Agent context policies rewrite the prompt context sent upstream according to the canonical name
resolved at ingress from the request `User-Agent` by the current `settings.agent_ua_rules` rules
(e.g. `codex`, `dsh`, `codebuddy-code`). A policy's `agent` must be empty (the global default) or
a canonical name (lowercase, RFC 9110 product token characters only, at most 64 bytes); it does
not need to be resolvable by any rule. Policies apply on the data plane to
`POST /v1/chat/completions`, `POST /v1/messages` and `POST /v1/responses`, once per request and
before model routing, token budget estimation, TPM reservation and the guardrail `pre_call`
stage — so injected text is visible to guardrails. All routes below require the admin token
(`auth.RequireAdmin`). Writes persist first and then synchronously reload the engine snapshot on
the current instance; other instances converge within the 30 s snapshot TTL.

Matching priority: when an agent-specific row exists for that canonical name, only that row is
used; `enabled=false` on it means no rewrite at all (there is no fallback to the global
default). Otherwise the enabled global default row applies. A `User-Agent` that matches no
rule (including a missing one or an empty rule list) resolves to `""` and only matches the
global default.

| Method | Path | Notes |
|--------|------|-------|
| GET | `/admin/agent-context/policies` | List, ordered by `id` ascending, wrapped as `{"items": [...]}` |
| POST | `/admin/agent-context/policies` | Create (201) |
| GET | `/admin/agent-context/policies/{id}` | Detail |
| PUT | `/admin/agent-context/policies/{id}` | Partial update; omitted fields keep their values |
| DELETE | `/admin/agent-context/policies/{id}` | Logical delete; returns `{"ok": true}` |

**Policy object** (returned by list, detail, create and update):

| Field | Type | Notes |
|-------|------|-------|
| `id` | integer | Server-assigned. |
| `agent` | string | Canonical name (lowercase, RFC 9110 product token characters only, at most 64 bytes); `""` is the global default policy. |
| `enabled` | bool | Defaults to `true` on create. |
| `config` | object | Normalized strategy configuration (below). Invalid stored config degrades to `{}` on read. |
| `created_at` / `updated_at` | string | RFC 3339 timestamps. |

**`config.prompt.system`**:

| Field | Type | Notes |
|-------|------|-------|
| `mode` | string | `keep` (default), `append`, `replace` or `clear`. |
| `text` | string | Required and non-empty for `append` / `replace`; must be empty or omitted for `keep` / `clear`. |

**`config.prompt.user_message_suffix`**: string appended to the last `role=user` message
(string content is joined with `\n\n`; a content block array gets a text block appended).
Omitted or empty means no suffix. Unknown config keys are rejected
(`DisallowUnknownFields`); `{}` is accepted and normalized to `keep`.

The three optional filter lists below are validated the same way: unknown sections and unknown
keys inside a section return 400, and any empty or whitespace-only entry returns 400. Duplicates
are removed while preserving first-seen order; an omitted section is omitted from responses.
They only trim the context sent upstream — the gateway does not block, inspect, or audit model
calls, so a model that emits a call to a disabled tool in its response is not rejected here.

**`config.tools.disabled`**: array of canonical tool names to remove from the upstream context.
Matching is exact: Chat `tools[].function.name` and legacy `functions[].name`, Anthropic
`tools[].name`, and Responses `function` / `custom` tool names (a namespaced Responses tool is
matched as `namespace + "__" + name`). Matching tool definitions and their paired historical
calls/results are removed, and `tool_choice` / `function_call` targeting a disabled tool is
dropped.

**`config.mcp.disabled_servers`**: array of MCP server names to remove from the upstream context.
Matching is exact against flat tool names `mcp__<server>__*`, Responses namespaces
`mcp__<server>`, and `type: "mcp"` tools' `server_label`; matching tool definitions and history
entries are removed.

**`config.skills.disabled`**: array of skill names. Only safely locatable markup is stripped:
directory lines (``- `name`: description``) or `<skill>...<name>name</name>...</skill>` elements inside
`<available_skills>`, and complete `<skill_content name="name">...</skill_content>` blocks.
Plain-text mentions or incomplete markup are kept. Text blocks, messages, or tool results that
become empty after cleanup are removed together with their paired calls.

#### GET /admin/agent-context/policies

```json
{"items": [ /* policy objects, ordered by id ascending */ ]}
```

`items` is `[]` (never `null`). Statuses: `401`, `403`, `500`.

#### POST /admin/agent-context/policies

| Field | Type | Required | Default | Notes |
|-------|------|----------|---------|-------|
| `agent` | string | no | `""` | Canonical name (ASCII lowercase, RFC 9110 product token characters only, at most 64 bytes); does not need to be resolvable by any rule; `""` is the global default. Invalid names return 400. |
| `enabled` | bool | no | `true` | |
| `config` | object | **yes** | — | Validated and normalized before storage. |

```bash
curl -X POST http://127.0.0.1:8080/admin/agent-context/policies \
  -H "Authorization: Bearer <ADMIN_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"agent":"codex","enabled":true,"config":{"prompt":{"system":{"mode":"append","text":"Follow the repository conventions."},"user_message_suffix":"Answer concisely."}}}'
```

Response `201 Created` — a policy object. Statuses: `400` (invalid JSON, unknown field,
unsupported mode or mode/text mismatch, invalid/over-long agent, or a policy already exists
for that agent: `agent context policy already exists for this agent`), `401`, `403`,
`500` (storage error, or the policy was saved but this instance failed to reload:
`agent context policy saved, but this instance failed to reload: …`).

#### GET /admin/agent-context/policies/{id}

Response `200 OK` — one policy object. `400` (invalid path id), `401`, `403`, `404`
(`agent context policy not found`), `500`.

#### PUT /admin/agent-context/policies/{id}

Partial update; any field of the create body may appear. Omitted fields keep their current
values and explicit zero values (`enabled: false`) are honoured. When `config` is present it
replaces the whole configuration (passing `{}` normalizes back to `keep`); `agent` can be
changed as long as it stays valid and unique. Response `200 OK` — the updated policy object.
`400`, `401`, `403`, `404`, `500` as above.

#### DELETE /admin/agent-context/policies/{id}

Logical delete — the row is retained with `deleted_at` set, so the same `agent` can be
recreated later. Returns `200 OK` `{"ok": true}`. `400`/`401`/`403`/`404`/`500` as above.

### 3.18 Quota increase requests

Members ask for an increase to their monthly quota; administrators — or the group administrator
the request is routed to — approve or reject it. A request targets a user or project row,
records the current monthly rule's `unit`, and belongs to the business month (`YYYY-MM`) in
which it was submitted. A `pending` request from an earlier month is reported as `expired`
when read; the stored status is not rewritten.

| Method | Path | Notes |
|--------|------|-------|
| GET | `/admin/quota-requests` | List the requests visible to the caller; optional `status` filter |
| POST | `/admin/quota-requests/{id}/approve` | Approve the full requested amount; optional note body |
| POST | `/admin/quota-requests/{id}/reject` | Reject the request; optional note body |

Scope: `admin` sees every request. `group_admin` sees only requests whose `routed_group_id`
equals a group currently bound to that administrator (exact match, no subtree expansion);
a request outside the caller's scope answers exactly like a missing one. The list responds
with `{"requests": [...], "platform_currency": "CNY"}`; `requests` is always an array.
`status` filters on the derived status and accepts `pending`, `approved`, `rejected`,
`withdrawn` or `expired`; any other non-empty value returns `400 invalid status`.

`QuotaRequest` object (shared with the user plane, §4.10):

| Field | Type | Notes |
|-------|------|-------|
| `id` | integer | Request id. |
| `target_user_id` / `target_type` / `target_name` | integer / string / string | Target user or project row (`user` \| `project`); its name (the project name for projects). When the target row has been deleted, both `target_type` and `target_name` are `""` while the ID is kept; other deleted references report an empty name and keep their ID. |
| `requester_user_id` / `requester_name` | integer / string | The member who submitted the request. |
| `month` | string | Business month the request belongs to (`YYYY-MM`). |
| `unit` | string | `token` or `cost`, recorded from the monthly rule at submission. |
| `amount` | integer | Requested additional quota (whole settlement-currency units when `unit=cost`). |
| `reason` | string | Member-supplied reason (trimmed, at most 500 runes). |
| `status` | string | Derived status: `pending`, `approved`, `rejected`, `withdrawn` or `expired`. |
| `routed_group_id` / `routed_group_name` | integer / string | Group the request was routed to for approval (`0` = no bound group administrator; site administrators). |
| `approver_user_id` / `approver_name` | integer / string | Approver, or `0` / `""` before a decision. |
| `approver_note` | string | Trimmed approval note (at most 500 runes); `""` when undecided or empty. |
| `created_at` | string | RFC 3339 timestamp. |
| `decided_at` | string \| null | RFC 3339 decision time; `null` while undecided. |

Approve and reject accept an optional JSON body `{"note": "string"}`; an empty or
whitespace-only body is the same as no note, and the note is trimmed before length
checking. Only a request that is still `pending` in the current business month can be
decided. Approve additionally re-checks the target's current monthly rule: the rule must
still exist, must have a limit, and must use the same `unit`; `limit + approved_amount +
amount` must stay within the unit cap. On success the request stores `approved` or
`rejected`, the approver, the trimmed note and the decision time, and writes one audit
entry (`action=update`, `resource_type=quota_request`, changes `status` and `approver_note`).
The approved amount is then counted by the quota engine for that month (see the quota
hierarchy in §2); the stored rule itself is unchanged.

Errors:

| Status | Message | When |
|--------|---------|------|
| 400 | `invalid quota request id` | Path `id` is not a positive integer. |
| 400 | `invalid status` | List `status` is not one of the five derived values. |
| 400 | `invalid json body: ...` | Decision body is not valid JSON. |
| 400 | `note is too long` | Trimmed note is longer than 500 runes. |
| 403 | `insufficient role` | Caller is neither `admin` nor `group_admin`. |
| 403 | `cannot decide own quota request` | The approver submitted the request. |
| 404 | `quota request not found` | Request is missing or outside the caller's scope. |
| 409 | `quota request is no longer pending` | Stored status is not pending, or a concurrent decision won. |
| 409 | `quota request expired` | Pending request belongs to an earlier business month. |
| 409 | `monthly quota rule changed` | Approve only: target user gone, or the monthly rule was removed, unlimited, or changed unit. |
| 409 | `amount exceeds maximum allowed limit` | Approve only: the requested amount no longer fits the current limit. |

### 3.19 FinOps cost alerts and monthly showback

Throughout this section the **business time zone** is the one used for quota windows and billing
natural days/months (`-timezone`), and `_nanos` fields are integer nanos of the settlement
currency (`platform_currency`, 1 unit = 1,000,000,000 nanos).

#### Alert evaluation

The gateway starts a cost-alert evaluator at startup. It evaluates once immediately and then every
**5 minutes** (fixed; not configurable). Evaluation runs off the request path: it never blocks
traffic, and any read/write failure is logged with a warning and the affected evaluation is skipped
without emitting an event. Both alert kinds, `cost_burn_rate` and `cost_spike`, share the global
settings in §3.7, the same `alert.triggered` / `alert.resolved` event names (§8,
§9 "Webhook event delivery") and the same in-site/email notification channel as threshold alerts.

**Cost burn-rate alerts (`cost_burn_rate`)** evaluate cost budget rules in two scopes only:

- group rules from `user_groups.global_token_quota_rules`, with usage counted over the whole
  subtree (the group itself plus all descendants);
- project rules from `users.token_quota_rules`, with the project's own usage.

Site global/default rules (`settings.global_token_quota_rules`,
`settings.default_token_quota_rules`), ordinary-user rules, group member default rules
(`user_groups.token_quota_rules`) and key rules are not evaluated.

Only rules whose unit is `cost` and whose `limit` is `> 0` participate, and only while their window
is active and has an end time. A project monthly rule whose approved monthly increase is eligible
uses the raised limit. Spent amount is the sum of `cost_platform_nanos` over usage rows with
`count_toward_quota = true` in the rule's current window `[window_start, window_end)`.

An evaluation runs only after at least **10%** of the window has elapsed. The alert is hit when
`spent / budget >= (elapsed / total) × threshold_percent / 100` (computed in integers), which is
equivalent to *projected end-of-window spend ≥ `budget × threshold_percent / 100`*, where the
projection is `spent × total / elapsed` truncated to whole nanos. With the default 90%, an alert
triggers once spend reaches 90% of the budget scaled by the elapsed fraction of the window.

State is kept per `alert_key = cost_burn:<scope_type>:<scope_id>:<rule_index>` (rule index is the
0-based index in that scope's rule array) and per window:

- First hit inserts an `active` state and emits `alert.triggered`; further evaluations in the same
  window do not re-notify while the condition holds.
- A later evaluation that is no longer hit resolves the state and emits `alert.resolved`; the
  window stays resolved and does not re-trigger.
- When the window rolls over, an `active` alert for the old window is resolved first (emitting
  `alert.resolved` from the old snapshot) and the old state row is removed; the new window starts
  fresh.
- When the rule or its scope disappears, an `active` alert is resolved and the state row removed.

Payload fields for both `alert.triggered` and `alert.resolved`:

| Field | Type | Meaning |
|-------|------|---------|
| `kind` | string | `cost_burn_rate`. |
| `rule` | string | `cost_burn:<scope_type>:<scope_id>:<rule_index>`. |
| `scope_type` | string | `group` or `project`. |
| `scope_id` | integer | Group or project id. |
| `scope_name` | string | Group name or project name at trigger time. |
| `currency` | string | Settlement currency. |
| `window` | string | Rule window mode (`day`, `month`, `year`, `custom`). |
| `window_start` / `window_end` | string | RFC3339 UTC window bounds. |
| `triggered_at` | string | RFC3339 UTC time of the original trigger. |
| `value` | number | Projected end-of-window spend in settlement-currency units. |
| `threshold` | number | `budget × threshold_percent / 100` in settlement-currency units. |
| `spent` | number | Spend so far in settlement-currency units. |
| `threshold_percent` | integer | Threshold percent in force at the trigger. |
| `spent_nanos` | string | Spent amount as integer nanos. |
| `projected_nanos` | string | Projected end-of-window spend as integer nanos. |
| `budget_nanos` | string | Rule limit × 1,000,000,000. |

`alert.resolved` carries the trigger snapshot's identity fields (the same `rule`, `scope_type`,
`scope_id`, `scope_name`, `window`, `window_start`, `window_end` and original `triggered_at`), adds
`resolved_at` (RFC3339 UTC), and, when the alert resolves because the condition is no longer hit,
overlays the current numeric fields (`value`, `threshold`, `spent`, `threshold_percent`,
`spent_nanos`, `projected_nanos`, `budget_nanos`). A resolve caused by window rollover or
rule/scope removal has no current numbers: it keeps the trigger snapshot's numeric fields and adds
only `resolved_at`.

**Daily cost-spike alerts (`cost_spike`)** cover every active group and project regardless of
budget. The target day is the last **complete** calendar day in the business time zone; the
baseline is the sum of the seven previous complete days divided by **7** (a fixed denominator).
Group spend is the subtree sum (the group plus all descendants); project spend is its own usage;
both count only rows with `count_toward_quota = true`. Thresholds come from the project's or
group's override when set (`cost_spike_multiplier`, `cost_spike_min_amount`; §3.4/§3.5), otherwise
from the global settings. An alert hits when the baseline is `> 0`, target-day spend **strictly
exceeds** `baseline × multiplier`, and target-day spend is at least `min_amount` whole currency
units (`min_amount = 0` means no minimum). A zero baseline never triggers.

State is kept per `alert_key = cost_spike:<scope_type>:<scope_id>`:

- A hit with no state row inserts `active` and emits `alert.triggered`.
- Consecutive hit days keep the state `active` without a new notification (only the stored metric
  date advances).
- A later target day that is no longer hit resolves the state and emits `alert.resolved`.
- A resolved state ignores the same or an earlier target day and re-triggers only when a strictly
  later target day hits again.
- When the entity disappears, an `active` alert is resolved and the state row removed.

Payload fields for both event types:

| Field | Type | Meaning |
|-------|------|---------|
| `kind` | string | `cost_spike`. |
| `rule` | string | `cost_spike:<scope_type>:<scope_id>`. |
| `scope_type` / `scope_id` / `scope_name` | string / integer / string | As above. |
| `currency` | string | Settlement currency. |
| `window` | string | Always `day`. |
| `window_start` / `window_end` | string | RFC3339 UTC bounds of the target day. |
| `metric_date` | string | Target day as `YYYY-MM-DD` in the business time zone. |
| `triggered_at` | string | RFC3339 UTC time of the original trigger. |
| `value` | number | Target-day spend in settlement-currency units. |
| `threshold` | number | `baseline × multiplier` in settlement-currency units. |
| `baseline` | number | Seven-day average in settlement-currency units. |
| `cost_nanos` | string | Target-day spend as integer nanos. |
| `baseline_nanos` | string | Seven-day average as integer nanos, truncated. |
| `multiplier` | number | Multiplier in force. |
| `min_amount` | integer | Minimum amount in force, whole settlement-currency units. |

`alert.resolved` preserves the trigger snapshot's identity fields, `metric_date`, window and original
`triggered_at`, adds `resolved_at`, and overlays the current numeric fields (`value`, `threshold`,
`baseline`, `cost_nanos`, `baseline_nanos`, `multiplier`, `min_amount`). A resolve caused by entity
removal has no current numbers and only adds `resolved_at` to the snapshot.

**Delivery and notifications.** On each successful state transition the evaluator emits
`alert.triggered` / `alert.resolved` on the signed webhook channel with the payload above and turns
the same payload into an in-site notification (plus an email mirror when SMTP is configured) for
administrators. Cost-alert notifications use their own titles:
`成本燃烧率告警：<项目|分组> <名称>`, `成本燃烧率告警恢复：<项目|分组> <名称>`,
`成本突增告警：<项目|分组> <名称>` and `成本突增告警恢复：<项目|分组> <名称>`.
A burn-rate trigger body shows the rule, projected end-of-window spend, threshold (and
threshold percentage), spend so far, window mode and window bounds in the settlement currency; a
spike trigger body shows the rule, metric date, target-day spend, 7-day baseline, multiplier and
minimum amount (not the computed threshold). Resolved notifications carry no amounts: they repeat
the scope, rule and original `triggered_at`, plus the window (burn-rate: window mode and bounds;
spike: metric date). A failed notification is only logged and does not change the state transition.

**Disabling and shutdown.** With `settings.cost_alert_enabled = false`, both evaluations are skipped
entirely: no state transition, no event, no notification. Existing state rows (including `active`
ones) are left untouched, so disabling does not emit `alert.resolved`; re-enabling resumes from the
stored state. Showback and the override configuration are unaffected. On graceful shutdown the
evaluator is stopped before the webhook and notification machinery is torn down; the stop waits for
the evaluation loop within the shutdown budget and logs a warning if it does not finish in time.

#### GET /admin/finops/showback

Admin-only monthly cost showback report. A `group_admin` or lower role gets `403 insufficient role`;
missing or invalid credentials return 401.

Query parameters (validated in this order; all validation happens before any response header is
written):

| Parameter | Type | Required | Default | Notes |
|-----------|------|----------|---------|-------|
| `scope` | string | yes | — | `project` or `group`; anything else → `400 scope must be project or group`. |
| `period` | string | no | current business month | `YYYY-MM` in the business time zone; malformed → `400 period must be YYYY-MM`. The same `now` resolves the default period and `generated_at`, so they always agree. |
| `format` | string | no | `json` | `json` or `csv`; anything else → `400 format must be json or csv`. |

`500` (database error) is returned as JSON before any download headers are set.

**JSON** (`application/json`, `format=json` or omitted): `200 OK`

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

| Field | Type | Notes |
|-------|------|-------|
| `scope` | string | `project` or `group`. |
| `period` | string | The resolved `YYYY-MM` period. |
| `period_start` / `period_end` | string | The business-time-zone natural month converted to UTC, RFC3339; the range is half-open `[period_start, period_end)`. In `Asia/Shanghai` a month starts at 16:00 UTC on the previous day (as in the example). |
| `generated_at` | string | Report generation time, UTC RFC3339. |
| `currency` | string | `settings.platform_currency`. |
| `rows` | array | Project rows or group rows by `scope`; `[]` when there is no data, never `null`. |

Row shapes:

- `scope=project`: `{"project_id": uint, "project_name": string, "cost": string}` — current
  `type=project` rows with a nonzero cost, sorted by `project_id` ascending; `project_name` is the
  project name. Ordinary users never appear.
- `scope=group`: `{"group_id": uint, "group_name": string, "parent_group_id": uint, "direct_cost":
  string, "subtree_cost": string}` — active groups in preorder (roots and siblings by ascending
  `group_id`; a dangling parent is treated as a root and a cycle falls back to `group_id` order).
  A row appears only when its direct cost or subtree cost is nonzero; `direct_cost` is the group's
  own usage and `subtree_cost` includes all active descendants. Costs on `group_id = 0`, on deleted
  groups and on groups outside the active tree are aggregated into one final row with
  `group_id = 0`, `group_name = "未归属"`, `parent_group_id = 0` and
  `direct_cost = subtree_cost =` that sum, appended only when the sum is nonzero.

Amounts are **fixed 9-decimal strings** in the settlement currency (for example `"3.456789000"`),
never JSON numbers. The aggregation covers every usage row in the window, including rows with
`count_toward_quota = false` (the full ledger).

**CSV** (`text/csv; charset=utf-8`, `format=csv`): `Content-Disposition: attachment;
filename="showback-projects-<period>.csv"` (or `showback-groups-<period>.csv`). Every data row
repeats the period, period bounds, generation time and currency.

- project header: `period,period_start,period_end,generated_at,project_id,project_name,currency,cost`
- group header: `period,period_start,period_end,generated_at,group_id,group_name,parent_group_id,currency,direct_cost,subtree_cost`

| Status | Condition |
|--------|-----------|
| 200 | Report (JSON) or CSV attachment. |
| 400 | Invalid `scope`, `period` or `format` (messages above; JSON error body, no CSV headers). |
| 401 | Not authenticated. |
| 403 | Insufficient role (`insufficient role`): only a system administrator may call this endpoint. |
| 500 | Database error. |

The same report is available through `aigatectl finops showback` (`--scope`, `--period`, `--format`;
see [docs/CLI.md](CLI.md)) and in the WebUI at `/ui/finops` ([docs/WEBUI.zh-CN.md](WEBUI.zh-CN.md)).

## 4. User plane

Prefix `/api/user/*`. Any enabled user token (`user`, `group_admin`, `project_admin`, or `admin`) may authenticate; these routes also accept the `aigate_session` cookie issued by `POST /api/auth/login` (§4.8). A `user`-, `group_admin`-, or `project_admin`-role token is forced to act on its own data (its `user_id` is ignored); an `admin`-role token may target another user with `?user_id=`.

**Project workspaces.** A `project_admin` token may add `?project_id=<id>` to the endpoints that accept it — `GET /api/user/quota`, the four `/api/user/usage/*` endpoints (`summary`, `dashboard`, `logs`, `by-model`), `GET/POST /api/user/keys`, every method on `/api/user/keys/{id}` including `/rotate` and `/usage`, `GET /api/user/quota-requests` and `POST /api/user/quota-requests`, and `GET /api/user/models` — to switch the target owner from the caller to a project bound to that caller. A non-numeric or zero value returns `400 invalid project_id` (an empty value is treated as absent); a caller whose role is not `project_admin` returns `403 insufficient role`; an unbound, missing, or non-project target returns `404 project not found`. `?project_id=` takes precedence over `?user_id=`; without it the existing behaviour is unchanged. `GET /api/user/me` and `PUT /api/user/password` do not accept the selector and always act on the caller. `GET /api/user/projects` (§4.9) lists the bound projects.

### 4.1 GET /api/user/me

Returns the caller's identity, including the display name, group name (empty when ungrouped or when the group has been deleted), and email (`""` when unset). Cookie-authenticated calls also include `csrf_token` for subsequent write requests; Bearer calls omit the field. The read-only `quota_unit` reports the global budget metering unit (`token` or `cost`; a stored empty value is reported as `token`) so front-end rule editors can follow `settings.quota_unit`.

```json
{"id": 2, "username": "alice", "display_name": "Alice", "email": "alice@example.com", "role": "user", "group_id": 1, "group_name": "team-a", "quota_unit": "token"}
```

### 4.2 GET /api/user/quota

Per-rule view of the target user's effective quota rules (resolved through the personal →
group member default → global default chain; group member default rules inherit along the
active ancestor group chain, taking the first configured group walking upward, and `"[]"`
stops the fallback as explicitly unlimited). Rules parsed from `member_token_quota_cap`
are appended after the base rules. The Org tier and shared group budgets are not included
in this view.

The target owner is the caller unless an `admin` supplies `?user_id=` or a `project_admin`
supplies a bound `?project_id=` (§4, "Project workspaces"); the response's `user_id` is the
resolved owner (the project id for a project workspace).

| Field | Type | Notes |
|-------|------|-------|
| `user_id` | integer | The resolved target user. |
| `usages[]` | array | One entry per effective rule. |
| `usages[].rule_index` | integer | Rule index within the resolved set. |
| `usages[].mode` | string | `day`, `month`, `year`, or `custom`. |
| `usages[].limit` | integer | `-1` means the window is computed but usage is unlimited. With `unit=cost` it is a whole-unit amount of the settlement currency (capped at `9,223,372,036`, see §3.10). |
| `usages[].unit` | string | `token` or `cost`. Always a literal, so a rule written without `unit` reports `token`. |
| `usages[].used` | string | Usage in the current window as a decimal string (both token and cost rules): tokens when `unit=token`, settlement-currency **nanos** when `unit=cost` (1 unit = `1e9` nanos). |
| `usages[].active` | bool | Whether the rule currently applies. |
| `usages[].period_start` / `period_end` | integer \| null | Window bounds as Unix seconds; `null` end means open-ended. |

```json
{
  "user_id": 2,
  "usages": [
    {"rule_index": 0, "mode": "day", "limit": 1000000, "unit": "token", "used": "25310",
     "active": true, "period_start": 1758038400, "period_end": 1758124800}
  ]
}
```

### 4.3 Usage queries

`GET /api/user/usage/summary` and `GET /api/user/usage/by-model` mirror the admin endpoints but are row-level isolated: a `user`-, `group_admin`-, or `project_admin`-role token always sees its own usage regardless of any `user_id` filter. `GET /api/user/usage/logs` keeps pagination and the same row-level isolation, but returns the service-model-safe view described below. `GET /api/user/usage/dashboard` provides the personal dashboard breakdown with the same row-level isolation. An `admin` token may use `?user_id=` to select another user (it defaults to the caller).

`project_admin` tokens may add `?project_id=` to any of the four endpoints to see usage filtered
to the bound project (any `user_id` filter is ignored); the other roles receive the
`project_id` errors described in §4.

| Endpoint | Notes |
|----------|-------|
| `GET /api/user/usage/summary` | Same parameters, response, and `group_by=date` missing-date fill semantics as `/admin/usage/summary` (`group_by`, `start`/`end`, id filters). |
| `GET /api/user/usage/dashboard` | Personal dashboard breakdown by `agent` (default), `key`, or `service_model`; see below. |
| `GET /api/user/usage/logs` | Quota-counted rows in the service-model-safe view, with `page` / `page_size` pagination (newest first); see below. |
| `GET /api/user/usage/by-model` | Same as `summary` but always grouped by `model`; a `group_by` parameter is ignored. |

**Personal dashboard (`GET /api/user/usage/dashboard`).** `group_by` defaults to `agent` and accepts
`agent`, `key`, or `service_model`; any other value returns `400`. Filters are `start` / `end`,
`user_id`, `project_id`, `group_id`, `api_key_id`, and `service_model_id`. `provider_model_id` is
not part of this endpoint's contract and never filters dashboard rows (a malformed value is still
rejected by the shared usage-query parser). Only rows with `count_toward_quota = true` are counted,
matching the quota totals and the usage-log detail. The response contains `group_by`,
`platform_currency`, `rows`, and `totals`; all amounts are platform-settlement currency nanos
serialized as decimal strings (`cost_platform_nanos`). Each row carries only the selected
dimension (`agent`, `api_key_id`, or `service_model_id` with `service_model_name`; a selected
empty/0 dimension is still explicitly serialized) plus `request_count`, `prompt_tokens`,
`completion_tokens`, `total_tokens`, and `cost_platform_nanos`. `service_model_name` is resolved
from the service-model table and is an empty string when not found. Rows are ordered by
`cost_platform_nanos` descending, then by the dimension value ascending. With no matching data,
`rows` is `[]` and `totals` is all zeros. The response never contains provider model IDs, provider
names, or model-currency costs.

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

**Personal usage logs (`GET /api/user/usage/logs`).** Only `count_toward_quota = true` rows are
returned, and each row exposes exactly the 17 user-safe fields `id`, `user_id`, `group_id`,
`api_key_id`, `service_model_id`, `service_model_name`, `agent`, `prompt_tokens`,
`completion_tokens`, `total_tokens`, `prompt_cache_read_tokens`, `prompt_cache_write_tokens`,
`status_code`, `latency`, `currency`, `cost_platform_nanos`, and `created_at`. The provider-side
fields `provider_model_id`, `provider`, `model`, `cost_vendor_nanos`, and `count_toward_quota` are
no longer present. `service_model_name` is resolved from `service_model_id` through the service
model table (empty string when not found), `agent` uses the configured `agent_ua_rules` UA rule
resolution, and `currency` is the current platform settlement currency. The existing filters
(including `provider_model_id` as a filter parameter), `page` / `page_size` pagination,
newest-first ordering, and row-level isolation are unchanged. `/admin/usage/logs`, `summary`, and
`by-model` keep their existing contracts.

### 4.4 Self-service keys

> **Soft delete:** the delete endpoints for this section's resources are logical deletes — the row is retained in the database with `deleted_at` set (not physically removed) and can be recovered by ops.

`/api/user/keys` lets a user mint and manage their own data-plane keys. Four guardrails apply:

- **Count limit** — `settings.user_key_limit` (default `5`; `0` = unlimited). Exceeding it returns `400 key limit reached (limit N)`.
- **Model scope** — a new or updated key may only bind downstream service models inside the member's effective allowlist: the owner's `users.allowed_model_ids` intersected with the effective group allowlist (`user_groups.allowed_model_ids_cap` ∩ `user_groups.allowed_model_ids` along the active ancestor chain). An empty layer means "not restricted"; when every layer is empty the user may bind any non-deleted downstream service model (whether enabled or not). Creating a key uses the user's current group; updating uses the key's `group_id` snapshot. Binding a service model outside the set returns `400 model not available for this user`; when an allowlist exists but the intersection has no models, it returns `400 no available models, please contact an administrator`.
  A wildcard binding (`service_model_id: 0`) is rejected on this plane (`403 model not available for this user`) and does not affect the scope.
- **MCP grant scope** — `mcp_servers` (§3.3) is readable on the user plane; on create or update it may only select servers and tools already granted to the user's existing keys (a per-user union, not a site-wide one). Exceeding it returns `403 mcp server not available for this user` or `403 mcp tool not available for this user`. The whole request is validated before any write.
- **Agent grant scope** — `agents` (§3.3) on create or update may only select Agents already granted to the user's existing keys (a per-user union, not a site-wide one). Exceeding it returns `403 agent not available for this user`. The whole request is validated before any write.

A `project_admin` may add `?project_id=` to every key endpoint to act on keys owned by the bound
project. Every rule above then applies with the project as the owner: the count limit counts the
project's keys, the model allowlist is evaluated from the project's group and `allowed_model_ids`,
and new keys are stamped with the project's `user_id` / `group_id`; keys of any other owner still
return `404 key not found`. The project's `enabled` flag does not restrict this access.

Isolation: a key that is missing **or** owned by someone else returns `404 key not found`, so ids cannot be probed.

Methods: `POST /api/user/keys`, `GET /api/user/keys`, `GET /api/user/keys/{id}`, `PUT /api/user/keys/{id}`, `DELETE /api/user/keys/{id}`, `POST /api/user/keys/{id}/rotate`.

The key object is the same shape as the admin key object (§3.3). `token` is returned only by create and rotate.

#### POST /api/user/keys

| Field | Type | Required | Default | Notes |
|-------|------|----------|---------|-------|
| `name` | string | no | `""` | |
| `max_tokens` | integer | no | `0` | `<= 0` means no cap. |
| `bindings` | array | no | none | `[{service_model_id}]`; every entry must be inside the member's effective allowlist (member allowlist ∩ group allowlist). The wildcard `service_model_id: 0` is not accepted here: `403 model not available for this user`. |
| `mcp_servers` | array | no | none | `[{server_id, allowed_tools}]`; must stay within the union of the user's existing grants. Empty `allowed_tools` means "all tools of this server" but cannot widen a narrowed tool ceiling. |
| `agents` | array | no | none | `[{agent_id}]`; must stay within the union of the Agents already granted to the user's existing keys. |

`token_quota_rules` is **read-only** on the user plane: the field is returned by the key APIs but attempts to set it are ignored (only administrators can configure key-level quotas).

```bash
curl -X POST http://127.0.0.1:8080/api/user/keys \
  -H "Authorization: Bearer <USER_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"name": "my-key", "max_tokens": 4096,
       "bindings": [{"service_model_id": 1}]}'
```

Response `201 Created` — the key object with a one-time `token`.

| Status | Condition |
|--------|-----------|
| 201 | Created. |
| 400 | Invalid JSON; key limit reached; a model outside the allowed scope; no available models; an invalid binding set. |
| 403 | `mcp_servers` / `agents` outside the user-level grant union; `bindings` containing `service_model_id: 0` (`model not available for this user`). |
| 404 | The target user does not exist. |

#### GET /api/user/keys

```json
{"keys": [ /* key objects, without token */ ]}
```

#### GET /api/user/keys/{id}

Response `200 OK` — a single key object (no `token`). `404 key not found` when absent or not owned.

#### PUT /api/user/keys/{id}

Partial update.

| Field | Type | Notes |
|-------|------|-------|
| `name` | string | |
| `max_tokens` | integer | |
| `enabled` | bool | |
| `bindings` | array | When present, replaces all bindings; re-validated against the model scope. The wildcard `service_model_id: 0` is not accepted (`403 model not available for this user`). |
| `mcp_servers` | array | When present, replaces all MCP server grants; re-validated against the user-level union; `[]` clears them. |
| `agents` | array | When present, replaces all Agent grants; re-validated against the user-level union; `[]` clears them. |

#### DELETE /api/user/keys/{id}

Response `200 OK`:

```json
{"ok": true}
```

#### POST /api/user/keys/{id}/rotate

Issues a new `sk-ag-` credential and invalidates the old one immediately. Response `200 OK` — the key object with a fresh one-time `token`.

#### GET /api/user/keys/{id}/usage

Per-day usage trend of a single key (the same daily aggregation as `/api/user/usage/summary`). `user`-, `group_admin`-, and `project_admin`-role tokens may only query their own keys (anything else is `404 key not found`); a `project_admin` with `?project_id=` may query keys owned by that bound project; an `admin` token may query any key with `?user_id=`.

| Parameter | Type | Notes |
|-----------|------|-------|
| `start` / `end` | string | `YYYY-MM-DD` (business timezone, inclusive). When both are omitted the range defaults to the **last 30 days**. |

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

Returns the enabled downstream service models the caller may bind: the intersection of the
effective group allowlist and the member's `allowed_model_ids`. When neither layer configures an
allowlist, all enabled downstream service models are returned. A `project_admin` token may add
`?project_id=` to compute the candidates for a bound project (its group and `allowed_model_ids`)
instead; other callers receive the `project_id` errors described in §4. The list is otherwise
scoped to the caller (there is no `user_id` parameter).

```json
{"service_models": [{"id": 1, "name": "gpt-4o"}]}
```

An empty array is returned when the caller has no bindable models. `401` when unauthenticated.

### 4.6 PUT /api/user/password

Changes the caller's password. Body: `{"current_password": "...", "new_password": "..."}`. The new
password must be 8–128 bytes and differ from the current one. Response `200 {"ok": true}`.

A cookie-authenticated call keeps the current session and revokes every other session for the user;
a Bearer-authenticated call revokes all of the user's sessions. Passwords and hashes never appear in
responses. Cookie-authenticated calls require `X-CSRF-Token`.

| Status | Condition |
|--------|-----------|
| 400 | Current password missing or wrong (`invalid current password`); new password length invalid (`password must be 8-128 bytes`); new password equals the current one (`new password must differ from current password`). |
| 401 | Not authenticated. |
| 403 | Cookie-authenticated request without a matching `X-CSRF-Token` (`invalid csrf token`). |

### 4.7 Access token

User access tokens (`gk-…`) authenticate the admin and user planes (§1). They belong to their
owner, who manages them on the user plane; administrators cannot read or rotate another user's token.

Methods: `GET /api/user/token`, `POST /api/user/token`.

#### GET /api/user/token

Reports whether the caller currently has an access token. Response `200 OK`:

```json
{"has_token": true}
```

No plaintext or prefix is ever returned. `401` when unauthenticated; `500` on an internal error
(`internal server error`).

#### POST /api/user/token

Generates a new access token for the caller and invalidates the previous one immediately; calling it
again is equivalent to rotation. The plaintext appears only in this response:

```json
{"token": "gk-…"}
```

Cookie-authenticated calls require `X-CSRF-Token`. `401` when unauthenticated; `403` when the CSRF
token is missing or wrong (`invalid csrf token`); `500` on a database error while rotating the
token (`internal server error`).

### 4.8 Web login and sessions

Browser clients authenticate with a session cookie instead of a Bearer token.
`POST /api/auth/login` is public; the resulting `aigate_session` cookie is HttpOnly, `Path=/`,
`SameSite=Lax`, valid for 24 hours, and marked `Secure` when the request is TLS or carries
`X-Forwarded-Proto: https`. The cookie is accepted by `/api/user/*` and `/admin/*` only; data-plane,
MCP, and A2A routes keep requiring API keys. When a request carries an `Authorization` header, only
Bearer authentication is attempted.

#### POST /api/auth/login

Body `{"identifier": "alice", "password": "..."}` where `identifier` is a username or an email;
the legacy fields `username` and `email` are used in that order when `identifier` is empty.
Emails are trimmed and lowercased before lookup; usernames are matched case-insensitively.
Unknown accounts, accounts without a password, wrong passwords, and disabled accounts all return
`401 invalid username or password`. Attempts are rate limited per IP (60/minute) and per IP+identifier
(10/minute), returning `429 too many login attempts` with a `Retry-After` header. On success:

- `200` body: `{"user": {"id": 2, "username": "alice", "display_name": "Alice", "email": "alice@example.com", "role": "user"}, "csrf_token": "..."}`.
- Header: `Set-Cookie: aigate_session=…`.

#### POST /api/auth/logout

Revokes the session named by the `aigate_session` cookie and clears the cookie. The call is
idempotent: a missing or already-invalid cookie still returns `200 {"ok": true}`. A valid session
requires `X-CSRF-Token`; a missing or mismatched token returns `403 invalid csrf token`.

### 4.9 GET /api/user/projects

Lists the projects bound to the caller when its role is `project_admin`, ordered by ascending
project id. Any other role receives an empty list. Only the caller's own bindings are visible, and
bindings whose project row is gone or is not a `type=project` row are skipped. There are no query
parameters. Each element carries the project's read-only fields (field meanings as in §3.4's
project object, plus `group_name`):

| Field | Type | Notes |
|-------|------|-------|
| `id` | integer | Project id (also the `user_id` of the project's keys). |
| `name` | string | Project name. |
| `group_id` | integer | `0` when ungrouped. |
| `group_name` | string | Group name; `""` when ungrouped or when the group has been deleted. |
| `enabled` | bool | Whether the project is enabled. |
| `token_quota_rules` | string | Per-project budget rule JSON; `""` = unconfigured. |
| `rpm_limit` / `tpm_limit` | integer | Project-wide rate limits (`0` = unlimited). |
| `max_parallel_requests` | integer | Project-wide concurrency limit (`0` = unlimited). |
| `allowed_model_ids` | array of integer | Downstream service model allowlist; `[]` = not restricted. |
| `created_at` / `updated_at` | string | RFC 3339 timestamps. |

```json
{"projects": [{"id": 7, "name": "team-a", "group_id": 2, "group_name": "dept-a", "enabled": true,
  "token_quota_rules": "", "rpm_limit": 0, "tpm_limit": 0, "max_parallel_requests": 0,
  "allowed_model_ids": [1], "created_at": "2026-12-25T00:00:00Z", "updated_at": "2026-12-25T00:00:00Z"}]}
```

### 4.10 Quota increase requests

Members can request a monthly quota increase for themselves or — as a `project_admin` with a
bound `?project_id=` — for their project, list their requests, and withdraw their own pending
requests. Requests are monthly: only a request whose `month` is the current business month and that is
still `pending` can be approved, rejected or withdrawn, and a pending request that crosses
into a new month is reported as `expired` (see §3.18 for the object and approval rules).

| Method | Path | Notes |
|--------|------|-------|
| GET | `/api/user/quota-requests` | List all requests for the target plus current-month eligibility |
| POST | `/api/user/quota-requests` | Submit a request for this month (201) |
| POST | `/api/user/quota-requests/{id}/withdraw` | Withdraw the caller's own pending request |

The GET target is resolved like §4.2 (`admin` may pass `?user_id=`, a `project_admin` may pass
a bound `?project_id=`, everyone else acts on themselves). Creation accepts only
`?project_id=` and ignores `user_id`: a member cannot submit on behalf of another user.

GET responds with:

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

`requests` is always an array. `monthly_increase` describes the target's current business month
and is always present; when `eligible` is `false` it reports `unit: ""`, `limit: 0` and
`approved_amount: 0`:

| Field | Type | Notes |
|-------|------|-------|
| `eligible` | bool | Whether a monthly rule exists and is not unlimited (`false` when the target has no monthly rule or the rule limit is `-1`). |
| `unit` | string | `token` or `cost` of the monthly rule; `""` when `eligible=false`. |
| `limit` | integer | Base monthly limit plus `approved_amount` (the current effective limit); `0` when not eligible. |
| `approved_amount` | integer | Sum of the target's approved increases for this month and unit; `0` when not eligible. |

Creation body: `{"amount": 50, "reason": "Launch week traffic"}`.

| Field | Type | Notes |
|-------|------|-------|
| `amount` | integer (JSON integer only) | Required. Must be positive and fit within the current allowed headroom. |
| `reason` | string | Required after trimming; at most 500 runes. |

Creation validation order: target → request body → monthly rule (`target has no monthly quota
rule` / `monthly quota is unlimited`) → `amount` (`amount must be positive` / `amount exceeds
maximum allowed limit`) → `reason` (`reason is required` / `reason is too long`) → one pending
request per target per month. A success returns `201` and the created `QuotaRequest`; its
`routed_group_id` is the nearest group on the target's group chain that binds an available
group administrator other than the requester (`0` when none).

Withdraw is requester-only: a request that does not exist or was not submitted by the caller
answers `404 quota request not found`; the caller does not need to still be able to access the
target (for example after losing a project binding). Only a pending request of the current
month can be withdrawn. A success returns `200` and the `QuotaRequest` with status `withdrawn`.

Errors:

| Status | Message | When |
|--------|---------|------|
| 400 | `invalid project_id` / `403 insufficient role` / `404 project not found` | Project selector errors (see **Project workspaces** above). |
| 400 | `invalid json body: ...` | Creation body is invalid JSON or `amount` is not an integer. |
| 400 | `target has no monthly quota rule` | Creation: the target's base rule chain has no monthly rule. |
| 400 | `monthly quota is unlimited` | Creation: the monthly rule limit is `-1`. |
| 400 | `amount must be positive` | Creation: `amount <= 0`. |
| 400 | `amount exceeds maximum allowed limit` | Creation: `amount` does not fit the current limit and unit cap. |
| 400 | `reason is required` / `reason is too long` | Creation: trimmed reason is empty or longer than 500 runes. |
| 409 | `a pending quota request already exists for this target this month` | Creation: the target already has a pending request this month. |
| 400 | `invalid quota request id` | Withdraw: path `id` is not a positive integer. |
| 404 | `quota request not found` | Withdraw: missing, or submitted by someone else. |
| 409 | `quota request is no longer pending` | Withdraw: the stored status is not pending (or a concurrent decision won). |
| 409 | `quota request expired` | Withdraw: the pending request belongs to an earlier business month. |

### 4.11 Notifications

Each user can read only their own notifications; there is no admin endpoint to read or manage
another user's notifications. The caller's identity is always used — no notification endpoint
accepts a `user_id` or `project_id` selector, and marking a notification read is constrained by `(id, user_id)`:
a notification owned by someone else and a missing one both return `404 notification not found`,
never revealing existence. Cookie-authenticated writes require `X-CSRF-Token`.

Notification rows exist independently of email. When SMTP is configured (see §3.7) and the
recipient has a valid account email, the same notification is also mirrored by email: delivery is
asynchronous and retried, and a delivery failure never removes or blocks the in-site notification.
Without a complete SMTP configuration — or when the recipient has no valid email — the in-site
notification is still created and usable; no email is sent. Email state is internal and is not
exposed by these endpoints.

Notification object:

| Field | Type | Notes |
|-------|------|-------|
| `id` | integer | Notification id. |
| `type` | string | Event-shaped type, for example `alert.resolved`, `alert.triggered`, `quota_request.submitted`. |
| `title` | string | Short title. |
| `body` | string | Plain-text body (server-generated text is shown as-is). |
| `link` | string | In-site relative path for opening the target (a single leading `/`, never `//`); `""` means no link. |
| `read_at` | string or `null` | RFC 3339 read time; `null` while unread. |
| `created_at` | string | RFC 3339 creation time (UTC). |

#### GET /api/user/notifications

Query parameters: `status` — `all` (default) or `unread`; any other value returns
`400 invalid status`. Pagination follows the shared contract: `page` (default 1) and `page_size`
(default 50, capped at 500); invalid values return `400`. Results are ordered newest first
(`created_at` descending, then `id` descending). `total` counts the rows matching `status`, while `unread_count` is always the
caller's total unread count regardless of `status` (used for the page and the header badge).
`notifications` is `[]` (never `null`) when empty. `400`, `401`, `500`.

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

Marks one of the caller's notifications read and returns it. Calling it again for an already read
notification is idempotent and returns the same object. Invalid path id → `400 invalid notification
id`; missing or not owned → `404 notification not found`. Cookie-authenticated calls require
`X-CSRF-Token` (`403 invalid csrf token`).

#### POST /api/user/notifications/read-all

Marks all of the caller's unread notifications read and returns the affected count:

```json
{"updated": 3}
```

With no unread rows the response is `{"updated": 0}`. No audit is written. Cookie-authenticated
calls require `X-CSRF-Token` (`403 invalid csrf token`).

## 5. MCP plane

The MCP plane aggregates registered upstream MCP servers into a downstream MCP endpoint with
authentication, per-key authorisation and tool-call auditing. Its routes are always registered;
with no upstream servers registered the server list is simply empty. The three tables and the
retention period are covered in [docs/deploy.md](deploy.md); capabilities,
client setup examples and authorisation semantics are in [docs/mcp.md](mcp.md).

| Method | Path | Notes |
|--------|------|-------|
| POST | `/mcp` | Aggregate endpoint, Streamable HTTP JSON-RPC |
| GET | `/mcp` | SSE stream of the aggregate endpoint |
| DELETE | `/mcp` | End the session |
| GET | `/mcp/enabled` | Switch probe, no authentication, returns only `{"enabled": true}` |
| POST | `/mcp/{name}` | Single-server endpoint (Streamable HTTP JSON-RPC) |
| GET | `/mcp/{name}` | SSE stream of the single-server endpoint |
| DELETE | `/mcp/{name}` | End the session |
| GET | `/mcp/sse` | Legacy SSE: open the stream |
| POST | `/mcp/sse` | Legacy SSE: message return (with `?sessionid=`) |

Static routes win over `/mcp/{name}`: `/mcp/enabled` and `/mcp/sse` reach their own handlers;
`/mcp/a/b` is 404. `GET /mcp/enabled` returns only a boolean, never a catalog or grant info.
`/mcp/sse/messages` is **not registered**: the legacy SSE `endpoint` event supplies the return
URL with `?sessionid=`, and clients POST to that URL.

### Authentication and authorisation

- Every MCP HTTP request (including GET/POST/DELETE carrying a session id) is authenticated
  again. `x-api-key` takes precedence over `Authorization: Bearer`; both carry a data-plane
  `sk-ag-…` key. A missing token yields `401 missing API key`; an unknown, disabled or expired key
  — or an unknown, disabled or missing key owner user — yields `401 invalid API key`
  (indistinguishable), and an expired key also emits one
  `key.expired` event.
- The accessible server set comes from `api_key_mcp_servers`; disabled or deleted servers are
  absent from the registry and are never invented. The aggregate endpoint can **narrow** the set
  with `?servers=a,b` or `x-mcp-servers: a,b` (query parameter first), never widen it;
  this narrowing is re-evaluated on every `sk-ag-`-authenticated Streamable HTTP request
  (including GET/DELETE with a session id). Legacy `/mcp/sse` is the exception: the server set
  is fixed when the GET stream opens and intersected with current grants per request; SSE POST
  does not accept these parameters. Narrowing does not apply to `/mcp/{name}`;
  `/mcp/{name}` requires the name to be granted, otherwise
  `403 MCP server is not available to this key`.
- Per-key `allowed_tools` narrows the tool set further: `[]` means all tools of that server.
  Server-level `tool_denylist` wins over `tool_allowlist`; both apply to every key and cannot be
  bypassed by key grants.
- Sessions are bound to the key that opened them: POSTing to someone else's legacy SSE
  `sessionid` returns `401`, and reusing someone else's `Mcp-Session-Id` on Streamable HTTP
  returns `403 session does not belong to this key`. Neither may reuse another key's tool scope.

Tool names are `{prefix}-{tool}`, with `prefix` taken from the server's `alias` (else `name`);
the catalog is cached for 60 seconds by default (shorter with an upstream TTL hint) and invalidated after admin writes. `tools/list` shows only
the tools visible to that key; `tools/call` with an ungranted tool name returns JSON-RPC
`-32602`, while upstream unavailability, timeouts and disabled credentials return `-32603`
(without falling back to another credential). Catalogs beyond 2000 tools are truncated and
marked in `_meta["aigate/truncated"]`.

Every request gets a 32-character hex `X-AIGate-Request-Id` response header that matches
`mcp_tool_calls.request_id`. The audit table stores metadata only (session id, key/user/group
ids, server, tool name, request/response byte counts, `is_error`, `error_kind`, `latency_ms`) —
**no tool call bodies and no credential plaintext**. `error_kind` is a closed enum: `""`,
`upstream_timeout`, `upstream_unreachable`, `upstream_error`, `invalid_arguments`,
`tool_not_found`, `forbidden`. Writes are asynchronous; a full queue drops and counts rows rather
than blocking MCP requests. Retention is controlled by `-mcp-call-retention-days` (default 30,
`0` = keep forever).

## 6. Health check

### GET /healthz

No authentication.

Response `200 OK`:

```json
{"status": "ok"}
```

## 7. Build info

### GET /version

No authentication. Returns the build and startup identity of the running binary plus the
optional feature switches enabled on this instance, so an operator can confirm which code and
commit a deployment actually serves and the WebUI can hide disabled features. It carries no
configuration values, dependency information or internal endpoint list.

Response `200 OK`:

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

When the request-log plugin is off, `features` is `{"request_logs": false}`.

| Field | Meaning |
|-------|---------|
| `version` | Build-time string: the injected value (`-ldflags`), falling back to the compiled-in default. `make build` injects `git describe --tags --always --dirty` (e.g. `v0.1.0-59-g6d75021-dirty`), so it is **not** strict SemVer — do not parse it as one. |
| `commit` | Full git commit; injected value first, otherwise the Go toolchain's VCS stamp. `unknown` when neither is available. |
| `build_time` | RFC3339 UTC build (commit) time; `unknown` when unavailable. |
| `dirty` | `true` when the tree had uncommitted changes at build time, i.e. the binary matches no commit exactly. Only meaningful for builds made directly from a working tree: Docker and CI builds copy a clean tree, so it is always `false` there. |
| `go_version` | Go toolchain that compiled the binary. |
| `started_at` | RFC3339 UTC process start time; `unknown` if the process did not record it. |
| `features` | Object of optional feature switches for this instance. |
| `features.request_logs` | `true` when the request-log plugin is enabled (`-request-log` other than `none`, so the `/admin/request-logs` routes are registered); `false` otherwise. The WebUI hides the request-log entry when it is `false` and shows an unavailable notice when `/ui/request-logs` is opened directly. |

## 8. Prometheus metrics

### GET /metrics

**Authentication.** By default `auth.RequireAdmin` requires an admin access token
(`Authorization: Bearer <gk-…>`); a missing or invalid token yields 401 with the usual
`ErrorResponse`. `-metrics-public=true` / `AIGATE_METRICS_PUBLIC=true` explicitly removes
authentication for internal scrapes — keep the endpoint on a private interface or restrict
scrape sources at the ingress (see `deploy.md`). `aigatectl metrics` uses the admin token
and prints the response body verbatim.

**Content-Type.** Prometheus text exposition (`text/plain; version=0.0.4; charset=utf-8`),
including the Go runtime and process collectors. The OpenMetrics variant is not enabled;
there is no `Accept` negotiation and no JSON body.

**Scope.** Only **this instance's** metrics are exposed; cluster-level aggregation is done
by Prometheus by summing over scraped instances (see `prometheus-alert-rules.yaml`). Labels
are low-cardinality only (`endpoint`, `model`, `provider_model`, `status_code`, `outcome`,
`kind`, `rule`); credentials, tokens, request ids, user ids and upstream URLs are never
labels. Label values are escaped by the exposition library; each label dimension accepts
at most 1000 distinct values and values beyond the cap fold into an `overflow` series.

| Metric | Type | Labels | Meaning |
|--------|------|--------|---------|
| `aigate_requests_total` | counter | `endpoint`, `status_code` | Inference-ingress requests by the client-visible status code. |
| `aigate_request_duration_seconds` | histogram | `endpoint` | Wall-clock request duration, covering the whole SSE lifetime for streaming. |
| `aigate_inflight_requests` | gauge | `endpoint` | Requests currently in flight. |
| `aigate_tokens_total` | counter | `endpoint`, `model`, `kind` | Token counts; `kind` is `input` or `output`. |
| `aigate_cost_nanos_total` | counter | `endpoint`, `model` | Settled amount in nanos of the site's single settlement currency (no currency label). |
| `aigate_upstream_requests_total` | counter | `provider_model`, `outcome` | Upstream attempts; `outcome` is `success`, `failure` or `neutral`. |
| `aigate_upstream_duration_seconds` | histogram | `provider_model`, `kind` | Upstream attempt latency; `kind` is `ttft` or `total`. |
| `aigate_alert_state` | gauge | `rule` | 1 while the built-in threshold rule is active, 0 once resolved. |
| `aigate_alerts_triggered_total` | counter | `rule` | Monotonic count of built-in alert triggers. |

`endpoint` is a finite enumeration of inference ingresses (`/v1/chat/completions`,
`/v1/messages`, `/v1/responses`, `/v1/embeddings`, `/v1/rerank`,
`/v1/images/generations`, `/v1/decisions`, `/v1/systemone`); `/v1/models` and the
Responses lifecycle routes are not counted. `model` is the downstream service-model name
(same value as the `model` in `request.completed`), `provider_model` the upstream display
name. Retries/fallbacks produce multiple `aigate_upstream_requests_total` increments but
only one `aigate_requests_total` increment.

Example response (excerpt):

```text
# HELP aigate_requests_total Inference-ingress requests by client-visible status code.
# TYPE aigate_requests_total counter
aigate_requests_total{endpoint="/v1/chat/completions",status_code="200"} 42
# HELP aigate_alert_state Built-in threshold rule state (0/1).
# TYPE aigate_alert_state gauge
aigate_alert_state{rule="error_rate"} 0
```

### Alert events

Built-in threshold evaluation (configured with `-alert-config` / `-alert-config-file`)
reuses the existing signed webhook event channel with two new event types:
`alert.triggered` (a rule's condition was met and the state machine entered `active`)
and `alert.resolved` (the condition recovered). Their `data` payload contains only
structured fields. Alerts are evaluated against the site-wide 5m window only; rules
carrying `model` / `provider_model` are rejected at startup, so `model` is always empty:

| Field | Meaning |
|-------|---------|
| `rule` | Rule name from the alert configuration. |
| `kind` | `error_rate`, `slow_request`, `latency` or `upstream_failure_rate`. |
| `value` | Observed value that was compared to the threshold. |
| `threshold` | Configured threshold for the rule. |
| `window` | Evaluation window (`slow_request` evaluates a single request, not a window). |
| `model` | Always empty in this release; per-model filtering is not supported. |
| `instance` | Stable identifier of the process that emitted the event. |
| `triggered_at` | RFC3339 timestamp of the trigger. |

No request content, credentials, tokens, customer data or upstream addresses appear in
the payload. Subscribe precisely via `/admin/webhooks` `event_types` and inspect delivery
records at `/admin/webhooks/{id}/deliveries`; the usual signature and at-least-once
delivery semantics (§9 "Webhook event delivery") apply. Triggering also flips
`aigate_alert_state{rule}` to 1 and increments `aigate_alerts_triggered_total{rule}`.

Cost alerts (§3.19) reuse both event types with `kind` = `cost_burn_rate` or `cost_spike` and a
different payload (scope, amounts, windows); that section lists every field for both directions.
The metrics above apply to the built-in threshold rules only.

## 9. Appendix

### Status code summary

| Status | Where | Meaning |
|--------|-------|---------|
| 200 | all planes | Success; `DELETE` returns `{"ok": true}`. |
| 201 | admin writes (models, credentials, keys, users, groups, webhooks, MCP servers, Agents); user-plane key creation | Resource created. |
| 400 | all planes | Malformed body, invalid path id, or a field/business validation failure. |
| 401 | all planes | Credential missing, malformed, unknown, or disabled. |
| 403 | admin / user / MCP / A2A planes | Admin: valid credential but role or department scope insufficient; user plane: `mcp_servers` / `agents` outside the user-level grant union; MCP plane: server not granted or session belongs to another key; A2A plane: Agent not granted to the key. |
| 404 | admin / user planes | Target resource does not exist (or is not owned). |
| 409 | admin plane | Credential is still referenced by a model, MCP server or Agent and cannot be deleted; duplicate MCP server name/prefix; duplicate Agent name; a price or currency rate already exists at that `effective_at`. |
| 429 / 403 | data plane | Quota exceeded; the exact status is `-quota-exceeded-status` (default `429`) and a `Retry-After` header is set. The body carries `unit` (`token` / `cost`) and, for cost rules, `currency` (§3.10). |
| 429 | data plane | Rate or concurrency limit exceeded (the six ingresses only: `/v1/chat/completions`, `/v1/messages`, `/v1/responses`, `/v1/embeddings`, `/v1/images/generations`, `/v1/rerank`); **always** `429` regardless of `-quota-exceeded-status`, with `Retry-After` in seconds (≥ 1; `1` for concurrency). Responses error body on `/v1/responses`, OpenAI-style body on chat, Anthropic `rate_limit_error` on `/v1/messages` (§2 "429 rate limiting"). |
| 500 | all planes | Internal error. |
| 503 | data plane / guardrail admin test | A `fail_closed` guardrail failed (`guardrail_unavailable`), or the guardrail engine is unavailable. |
| 502 | data plane / admin plane | Data plane: upstream connection failure or an untranslatable upstream response. Admin plane: Agent card discovery or refresh failure. |

### Authentication failures: 401 vs 403

| Condition | Status | `message` |
|-----------|--------|-----------|
| Header missing, not `Bearer …`, or token unknown | 401 | `missing or invalid bearer token` |
| Token valid but the user is disabled | 401 | `user is disabled` |
| Token valid, user enabled, role not permitted | 403 | `insufficient role` |

On the data plane, an absent credential yields `401 missing API key`; an unknown key, a disabled key, and a key whose owner user is disabled or missing are indistinguishable and all yield `401 invalid API key`. On `/v1/messages`, the same conditions yield `401` with `error.type = authentication_error`.

The MCP plane uses the same `401 missing API key` / `401 invalid API key` and adds
`403 MCP server is not available to this key` and `403 session does not belong to this key`;
user-plane self-grants outside the MCP scope return `403 mcp server not available for this user`
/ `403 mcp tool not available for this user`. Tool errors inside an MCP session use JSON-RPC
error codes (`-32602` / `-32603`), not HTTP statuses.

The A2A plane uses the same `401 missing API key` / `401 invalid API key` (with a
`WWW-Authenticate: Bearer` challenge on 401), returns `404 agent not found` for an unregistered
or disabled Agent, and `403 agent is not available to this key` when the key lacks the Agent
grant. User-plane self-grants outside the Agent scope return
`403 agent not available for this user`. On `POST /a2a/{name}` these errors are carried by a
JSON-RPC error object (`error.code = -32010`); the card discovery endpoint keeps the unified
error structure. An `A2A-Version` that does not match the declared interface returns `400` with
`error.code = -32009` (`VersionNotSupportedError`).

### Webhook event delivery

**Envelope.** Each delivery `POST`s a JSON body to the subscription URL:

```json
{
  "id": "11",
  "type": "quota.exceeded",
  "created_at": "2026-09-01T16:00:00Z",
  "data": { }
}
```

`id` is the delivery ID (also the row id in `/admin/webhooks/{id}/deliveries`); `created_at` is UTC.

**Headers.**

| Header | Value |
|--------|-------|
| `Content-Type` | `application/json` |
| `X-Gateway-Event` | Event type (e.g. `request.completed`) |
| `X-Gateway-Delivery` | Delivery ID |
| `X-Gateway-Signature` | `sha256=<hex(hmac-sha256(secret, raw_body))>` |

Verify the signature by computing HMAC-SHA256 over the **raw request body** with the subscription secret, hex-encoding it, and comparing it to the value after `sha256=`.

**Delivery semantics.**

- Delivery is asynchronous and serialised by a single consumer; it never blocks the data plane.
- Each attempt has a **10-second timeout**. The delivery is retried on a non-2xx response or a network error.
- **At most 3 attempts**; before the 2nd and 3rd attempts the dispatcher waits **1s** and **5s** respectively.
- The delivery record is updated on every attempt (`attempts`, `last_status`, `last_error`) and ends in a terminal `success` or `failed`.
- The event queue (`-webhook-buffer`, default `256`) is bounded: when it is full, new events are dropped and counted (`webhook_dropped`) rather than blocking.
- Retries reuse the same delivery ID, so a receiver may see the same event more than once. Treat delivery as **at-least-once** and deduplicate by `X-Gateway-Delivery`. After the final attempt fails, the event is not re-sent.

**Event types and `data` fields.**

| `type` | Emitted when | `data` fields |
|--------|--------------|---------------|
| `request.completed` | A data-plane forward (including streaming) finishes. | `api_key_id`, `user_id`, `group_id`, `model`, `provider`, `status_code`, `latency_ms`, `usage` (`prompt_tokens`, `completion_tokens`, `total_tokens`, `prompt_cache_read_tokens`, `prompt_cache_write_tokens`) |
| `quota.exceeded` | A request is rejected by a quota check. | `api_key_id`, `user_id`, `group_id`, `model`, `kind` (`global` / `group` / `model` / `user` / `key`), `limit`, `used` (for `unit=cost` rules this is the platform-settlement-currency amount in **nanos**; for token rules it is the token count; `limit` is the configured rule value) |
| `quota.soft_exceeded` | A request passes every hard quota check but an active rule's usage reaches its `soft_limit`; sent at most once per rule and window. | `api_key_id`, `scope` (`global` / `group` / `user` / `key`), `scope_id`, `rule_index`, `mode`, `unit`, `used`, `soft_limit`, `limit`, `window_start`, `window_end` (omitted when open-ended) |
| `key.disabled` | An admin disables or deletes a key. | `key_id`, `name`, `user_id`, `reason` (`disabled` / `deleted`) |
| `key.expired` | A key is used after its `expires_at` (emitted once per validity window, on the first rejection). | `key_id`, `name`, `user_id` |
| `guardrail.blocked` | A `pre_call` or `post_call` guardrail rejects content. | `request_id`, `guardrail`, `kind`, `stage`, `model`, `categories` |
| `guardrail.flagged` | A guardrail matches but only records the hit (`log` / `flag`). | `request_id`, `guardrail`, `kind`, `stage`, `model`, `categories` |
| `guardrail.error` | A guardrail fails (including `fail_closed` unavailability). | `request_id`, `guardrail`, `kind`, `stage`, `model`, `categories`, `error_type` |
| `alert.triggered` | A built-in threshold rule's condition is met (§8), or a cost burn-rate/spike alert triggers (§3.19). | Threshold rules: `rule`, `kind`, `value`, `threshold`, `window`, `model`, `instance`, `triggered_at`; cost alerts: the payload in §3.19. |
| `alert.resolved` | A triggered built-in threshold rule's condition recovers (§8), or a cost burn-rate/spike alert resolves (§3.19). | Threshold rules: `rule`, `kind`, `value`, `threshold`, `window`, `model`, `instance`, `triggered_at`; cost alerts: the payload in §3.19. |

Only enabled subscriptions whose `event_types` is empty or contains the event type receive it.

### Secret encryption

The gateway can encrypt secret columns at rest with AES-256-GCM:

| Topic | Detail |
|-------|--------|
| Covered columns | `credentials.secrets_json`, `webhooks.secret`, `settings.smtp_password`. Model rows carry no key of their own; upstream keys live only in the credential vault. |
| Ciphertext format | `enc:v2:<key-id>:<base64(nonce ‖ ciphertext)>`, where `key-id` is the first 8 bytes of SHA-256 over the raw 32-byte key as 16 lowercase hex characters. Legacy `enc:v1:` + base64(nonce ‖ ciphertext) remains readable (no key id: tried with the current key, then the previous key). A value with neither prefix is plaintext. |
| Master key | 64 hex characters or base64 decoding to 32 bytes (`-master-key` / `AIGATE_MASTER_KEY`). **Required unless `-dev` is set**; a missing key without `-dev` refuses startup (`master key is required unless -dev is set...`). |
| Not configured | Only allowed with `-dev`: values are stored in plaintext and a warning is logged at startup; reads still work. |
| Configured | New/updated values are encrypted under the current key; existing plaintext rows are left as-is until migrated. |
| Rotation | Set `-previous-master-key` / `AIGATE_PREVIOUS_MASTER_KEY` (requires `-master-key`, must differ). Background rotation rewrites the three columns from `enc:v1:` / old-key `enc:v2:` to current-key `enc:v2:`, reporting `migrated` / `skipped` / `unrecoverable` / `failed` (`unrecoverable` is permanent; `failed` retries every minute). Clear old tokenvault entries (`aigate:pii:` Redis keys) before removing the previous key. |
| Migration | `-migrate-encrypt` encrypts existing plaintext rows in place and exits, printing `migrated`/`skipped`/`failed`; it is idempotent and requires a master key. |
| Startup self-check | Startup logs a `security self-check` report (mode, encryption + key ids, SSRF value/source, admin bootstrap outcome, per-column `plaintext`/`current_key`/`legacy_v1`/`unknown_key` counts, `metrics_public`) ending with `security self-check complete`; plaintext rows warn but do not block startup. |

See [docs/deploy.md](deploy.md) for the full runbook, including the warning to back up the master key (every encrypted value becomes unreadable if the key is lost) and the upgrade/rotation steps. Do not run 0.3.0 and 0.4.0 replicas together (0.3.0 treats `enc:v2:` as plaintext).

### Operational notes

| Topic | Detail |
|-------|--------|
| Request log capture | Request-log middleware covers the fixed POST paths `/v1/chat/completions`, `/v1/messages`, `/v1/responses`, `/v1/decisions`, `/decisions`, `/v1/systemone` and `/systemone`; `/v1/embeddings`, `/v1/images/generations` and `/v1/rerank` are **not** captured in this release. |
| Callback capture | Callback middleware captures only the three chat paths `/v1/chat/completions`, `/v1/messages` and `/v1/responses`; it does **not** capture the decisions/systemone ingresses or embeddings/images/rerank. |
| Upstream URL joining | See "Upstream URL joining" below. Trailing slashes on `url` are trimmed. |
| SSRF policy | Outbound requests (upstreams and webhook receivers) always run through URL, dial and redirect validation. Private/loopback targets are **blocked by default**; allow them explicitly with `-allow-private-upstreams=true` (or `AIGATE_ALLOW_PRIVATE_UPSTREAMS=true`), or run with `-dev` where the default is `true`. The permanently denied set (cloud metadata, link-local, unspecified, multicast, TEST-NET) is blocked in every configuration. |
| Body size | 200 MiB per request on the data plane by default (`-max-request-body-mb`), 1 MiB on the admin/user planes; larger bodies are rejected (`413` on the data plane, `400` on the admin/user planes) — never truncated. |
| Business timezone | Affects quota windows and usage/date bookkeeping only; it does not change API responses. |
| Usage write path | The ledger row is committed synchronously before a successful terminal response; if accounting fails the request fails instead of succeeding. Derived aggregates are projected asynchronously through the usage outbox. Amounts that cannot be computed are still booked as zero/partial values: no effective price or a pricing failure yields zero amounts and `price_id = 0` (counted as `ledger.unpriced_rows` in `GET /admin/usage/reconciliation`), while a missing FX rate keeps the model-currency amount and sets only the platform amount to zero (the row may keep a non-zero `price_id`). The gateway is still not the upstream bill's source of truth. |
| Delivery retention | `webhook_deliveries` rows are pruned by `-webhook-delivery-retention-days` (default `7`; `0` = keep forever): the dispatcher prunes once at startup and then hourly; there is no table cap. |

#### Upstream URL joining

The values in `ai_model.protocol_type` (exposed as the `protocol_types` array in the management API)
determine how `url` is joined. The three chat protocols (`openai-completions`, `openai-responses`,
`anthropic-messages`) share one BaseUrl: a trailing `/` is trimmed; if the path ends with a version
segment `/v<number>` (such as `/v1` or `/v4`), the protocol tail is appended directly to it;
otherwise `/v1` is inserted before the tail. Other protocol families keep their existing joining
rules:

| Value in `protocol_types` | `url` should be | The gateway actually requests |
|--------------|-----------------|-------------------------------|
| `openai-completions` | `<host>` or `<host>/v<number>` | `<host>/v1/chat/completions` or `<host>/v<number>/chat/completions` |
| `openai-responses` | `<host>` or `<host>/v<number>` | `<host>/v1/responses` or `<host>/v<number>/responses` |
| `anthropic-messages` | `<host>` or `<host>/v<number>` | `<host>/v1/messages` or `<host>/v<number>/messages` |
| `openai-decisions` | `<host>/v1` | `<url>/decisions` |
| `systemone` | `<host>/v1` | `<url>/systemone` |
| `gemini-generate-content` | `https://generativelanguage.googleapis.com/v1beta` | `<url>/models/{model}:generateContent` (streaming: `<url>/models/{model}:streamGenerateContent?alt=sse`) |
| `openai-embeddings` | `<host>/v1` | `<url>/embeddings` |
| `openai-images` | `<host>/v1` | `<url>/images/generations` |
| `cohere-rerank` | `<host>/v1` | `<url>/rerank` |

For the three chat protocols, a trailing slash is trimmed. When the path ends with a version
segment `/v<number>`, the protocol tail (`/chat/completions`, `/responses` or `/messages`) is
appended directly; otherwise `/v1` is inserted first. Hence both `https://api.openai.com/v1` and
`https://api.openai.com` with `openai-responses` request `https://api.openai.com/v1/responses`, and
`https://open.bigmodel.cn/api/paas/v4` with `openai-completions` requests
`https://open.bigmodel.cn/api/paas/v4/chat/completions`.

An empty, unknown or malformed `protocol_types` value yields an empty protocol set, so the row is
not a candidate for any request; set it explicitly when creating a model.

#### Gemini upstream (`gemini-generate-content`) limits

- **Single candidate only**: `n > 1` returns 400.
- **Images**: `image_url` must be an `https://` URL with a file extension
  (`.png`/`.jpg`/`.jpeg`/`.webp`/`.gif`/`.heic`/`.heif`) or a base64 data URI. The gateway
  never downloads the image; an `https` URL is fetched by Google. A missing extension or
  an `http://` URL returns 400.
- **Thought signature**: multi-turn tool calling on Gemini 3.x / 2.5 depends on
  `thoughtSignature`. The gateway encodes it into the returned `tool_calls[].id`
  (as `call_xxx_ts_<signature>`); clients must echo that `id` back unchanged. Through the
  `/v1/responses` ingress the signature degrades to Gemini's skip sentinel, because that
  ingress does not carry reasoning items.
- **Not supported**: audio, video and PDF input; Google-side tools (`googleSearch`,
  `codeExecution`); Vertex AI endpoints; explicit `cachedContents` management.

#### Responses stateful options and retention

| Topic | Detail |
|-------|--------|
| Storage switch | `-allow-response-storage` (`AIGATE_ALLOW_RESPONSE_STORAGE`, default `true`). Once `false`, every request is treated as `store:false` and `store:true` / `previous_response_id` / `conversation` / `background` all return `400`. |
| Retention | `-response-retention-days` (`AIGATE_RESPONSE_RETENTION_DAYS`, default `7`): days to retain `response_states` rows; `0` = keep forever; must be between `0` and `36500`. The gateway prunes once at startup and then hourly. |
| Background timeout | `-response-background-timeout` (`AIGATE_RESPONSE_BACKGROUND_TIMEOUT`, default `30m`): total run time of a `background:true` job; must be positive. |
| What is stored | Each row keeps the rewritten cumulative `items` snapshot (excluding `instructions`) and the response body. **Conversation content is user data** — configure the switch and retention to match your compliance requirements. |
| Expiry | Once a row is pruned its ID can no longer be used as `previous_response_id` (`404`); a `conversation` whose newest row it was falls back to the previous row. |

### Request log configuration

Request logging is a pluggable capability, **off by default**. The core only carries the
three "how to hand config to the plugin" settings below; the JSON content belongs to the
implementation (see [docs/request-log.md](request-log.md)).

| Flag | Environment variable | Default | Notes |
|------|----------------------|---------|-------|
| `-request-log` | `AIGATE_REQUEST_LOG` | `none` | Implementation name: `none` / `sqlite` / `es` / `cls`. Unknown names are rejected at startup. |
| `-request-log-config` | `AIGATE_REQUEST_LOG_CONFIG` | (empty) | Inline JSON object passed verbatim to the implementation; a non-empty value must be a valid JSON object. |
| `-request-log-config-file` | `AIGATE_REQUEST_LOG_CONFIG_FILE` | (empty) | Path to a JSON config file; takes precedence over `-request-log-config`. Use it for ES/CLS credentials so they stay out of argv. |

The core storage schema is unchanged — **no SQL migration is needed**.
