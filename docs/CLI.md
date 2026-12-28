# CLI Reference (aigatectl)

[English](CLI.md) | [简体中文](CLI.zh-CN.md)

`aigatectl` is the AIGate management CLI. It turns **159** gateway endpoints — the admin
plane (`/admin/*`), the user plane (`/api/user/*`), `GET /healthz`, `GET /version` and
`GET /metrics` — into **159** stable commands: one command per exposed endpoint, no
workflow orchestration, and no wrapping of the data-plane `/v1/*` inference endpoints.
Response bodies are written to stdout verbatim, diagnostics go only to stderr, and exit codes
are fixed so shell scripts, `make`, and CI can consume the tool directly.

The command count is **1:1** with the control-plane operations in `docs/openapi.yaml`:
every admin, user-plane, `/healthz`, `/version` and `/metrics` operation has exactly one `aigatectl`
command, and `internal/cli/openapi_test.go` asserts that coverage against the OpenAPI
document — adding a route on either side without a command fails the test. Data-plane
`/v1/*` and the data-plane MCP entrypoints `/mcp*` are not control-plane operations and are
not wrapped. Each command still maps to exactly one existing HTTP endpoint, so the server
keeps its single API surface.

## 1. Build and install

Requires Go 1.27+; no new dependencies.

```bash
make build-cli   # produces bin/aigatectl
```

Usage form:

```
aigatectl [global flags] <resource> <command> [flags]
```

`--help` / `-h` and `version` (without `--remote`) are local commands that issue no HTTP
request; `aigatectl version` prints `aigatectl <version> (local binary)` and exits 0.

`aigatectl` is a **separate binary** from the gateway, so the two versions are distinct:

| You want | Command | Reports |
|---|---|---|
| The CLI binary's own version | `aigatectl version` | This `aigatectl` binary (local, `(local binary)` marker) |
| The gateway's version / commit | `aigatectl build-info` | The running gateway via `GET /version` |
| The gateway's version / commit | `aigatectl version --remote` | Same request and output as `build-info`, prefixed with one line naming this local binary and the gateway URL it queried (the header goes to stdout only when the request succeeds; a failure leaves stdout empty and reports on stderr, with the exit code defined in §5) |

## 2. Configuration and credentials

`--url` precedence: flag > the `AIGATE_URL` environment variable > the default
`http://127.0.0.1:8080`. A trailing slash on the root address is normalized; an invalid
URL is rejected locally with exit code 2.

| Global flag | Environment variable | Default | Purpose |
|---|---|---|---|
| `--url <url>` | `AIGATE_URL` | `http://127.0.0.1:8080` | Gateway root address |
| `--timeout <duration>` | — | `30s` | Whole-request timeout (`time.Duration` text); raise it for `usage export` and `provider-models connectivity` |
| `--data <json\|@file\|->` | — | (none) | Request body; see §6 |
| `--id <positive int \| string>` | — | (none) | Path parameter; must be a positive integer, except string path segments: `calendar delete` (date), `guardrails instantiate` (template id), `request-logs get` (log id) |
| `--sub-id <positive int>` | — | (none) | Second integer path parameter (`target_id`, `price_id`); accepted only by commands that declare it |

**Credentials are read only from the environment.** The CLI offers no `--token`-style
flag, and tokens never enter argv, `ps` output, or logs.

| Environment variable | Applies to | Purpose |
|---|---|---|
| `AIGATE_ADMIN_TOKEN` | `/admin/*` | Admin access token for the admin plane |
| `AIGATE_ADMIN_TOKEN` | `/metrics` | Admin access token always required by the `aigatectl metrics` command (`PlaneAdmin`); the gateway endpoint itself becomes unauthenticated with `-metrics-public=true`, so `curl` / Prometheus scrapes need no token |
| `AIGATE_USER_TOKEN` | `/api/user/*` | User-plane access token; falls back to `AIGATE_ADMIN_TOKEN` when unset |
| (none) | `/healthz` | The health check needs no credentials |
| (none) | `/version` | Build info needs no credentials either |

The token is selected automatically from the command's resource group — the user does not
switch it. If the required token is missing, local validation fails with exit code 2 and
no request is sent.

### Recursive help

```bash
aigatectl --help                       # top level: global flags and resource list
aigatectl provider-models --help        # resource level: upstream deployments
aigatectl provider-models create --help # command level: that command's Usage line
aigatectl service-models --help         # resource level: downstream models (was `routers`)
aigatectl self --help                  # commands under self (including subgroups usage / keys / token / quota-requests / notifications)
aigatectl self keys --help             # subgroup: list/get/create/update/delete/rotate/usage
aigatectl self token --help            # subgroup: get/rotate
aigatectl self quota-requests --help   # subgroup: list/create/withdraw
aigatectl self notifications --help    # subgroup: list/read/read-all
```

`--help` may also be written `-h`. The five `self` subgroups `usage`, `keys`, `token`,
`quota-requests` and `notifications` take one more action token, so those command names have
three tokens (e.g. `self usage summary`, `self keys list`, `self token get`,
`self quota-requests list`, `self notifications list`).

## 3. Command reference (159 commands)

Each row gives two equivalent notations: a backticked `METHOD /path` endpoint token, and —
after the arrow — the equivalent request-line form with the method plus a backticked path.
The command table is kept in sync with `docs/openapi.yaml`: it covers every control-plane
endpoint one-to-one. There is no `GET /admin/users/{id}`, so no `users get` command exists;
likewise there is no `GET /admin/projects/{id}`, so no `projects get` command exists.

| # | Command | Method · path | Example |
|---|---|---|---|
| 1 | `health` | `GET /healthz` → GET `/healthz` | `aigatectl health` |
| 2 | `build-info` | `GET /version` → GET `/version` | `aigatectl build-info` |
| 3 | `provider-models list` | `GET /admin/provider-models` → GET `/admin/provider-models` | `aigatectl provider-models list` |
| 4 | `provider-models create` | `POST /admin/provider-models` → POST `/admin/provider-models` | `aigatectl provider-models create --data @payload.json` |
| 5 | `provider-models get` | `GET /admin/provider-models/{id}` → GET `/admin/provider-models/{id}` | `aigatectl provider-models get --id 1` |
| 6 | `provider-models update` | `PUT /admin/provider-models/{id}` → PUT `/admin/provider-models/{id}` | `aigatectl provider-models update --id 1 --data @payload.json` |
| 7 | `provider-models delete` | `DELETE /admin/provider-models/{id}` → DELETE `/admin/provider-models/{id}` | `aigatectl provider-models delete --id 1` |
| 8 | `provider-models connectivity` | `POST /admin/provider-models/{id}/connectivity` → POST `/admin/provider-models/{id}/connectivity` | `aigatectl provider-models connectivity --id 1` |
| 9 | `provider-models discover` | `POST /admin/provider-models/discover` → POST `/admin/provider-models/discover` | `aigatectl provider-models discover --data @payload.json` |
| 10 | `provider-models probe-protocols` | `POST /admin/provider-models/probe-protocols` → POST `/admin/provider-models/probe-protocols` | `aigatectl provider-models probe-protocols --data @payload.json` |
| 11 | `prices list` | `GET /admin/provider-models/{id}/prices` → GET `/admin/provider-models/{id}/prices` | `aigatectl prices list --id 1` |
| 12 | `prices create` | `POST /admin/provider-models/{id}/prices` → POST `/admin/provider-models/{id}/prices` | `aigatectl prices create --id 1 --data @payload.json` |
| 13 | `prices delete` | `DELETE /admin/model-prices/{id}` → DELETE `/admin/model-prices/{id}` | `aigatectl prices delete --id 1` |
| 14 | `prices correct` | `POST /admin/model-prices/{id}/correct` → POST `/admin/model-prices/{id}/correct` | `aigatectl prices correct --id 1 --data @payload.json` |
| 15 | `provider-model-groups create` | `POST /admin/provider-model-groups` → POST `/admin/provider-model-groups` | `aigatectl provider-model-groups create --data @payload.json` |
| 16 | `provider-model-groups update` | `PUT /admin/provider-model-groups/{id}` → PUT `/admin/provider-model-groups/{id}` | `aigatectl provider-model-groups update --id 1 --data @payload.json` |
| 17 | `provider-model-groups delete` | `DELETE /admin/provider-model-groups/{id}` → DELETE `/admin/provider-model-groups/{id}` | `aigatectl provider-model-groups delete --id 1` |
| 18 | `provider-model-groups prices` | `POST /admin/provider-model-groups/{id}/prices` → POST `/admin/provider-model-groups/{id}/prices` | `aigatectl provider-model-groups prices --id 1 --data @payload.json` |
| 19 | `provider-model-groups prices-delete` | `DELETE /admin/provider-model-groups/{id}/prices/{price_id}` → DELETE `/admin/provider-model-groups/{id}/prices/{price_id}` | `aigatectl provider-model-groups prices-delete --id 1 --sub-id 2` |
| 20 | `provider-model-groups prices-correct` | `POST /admin/provider-model-groups/{id}/prices/{price_id}/correct` → POST `/admin/provider-model-groups/{id}/prices/{price_id}/correct` | `aigatectl provider-model-groups prices-correct --id 1 --sub-id 2 --data @payload.json` |
| 21 | `provider-model-groups variants` | `POST /admin/provider-model-groups/{id}/variants` → POST `/admin/provider-model-groups/{id}/variants` | `aigatectl provider-model-groups variants --id 1 --data @payload.json` |
| 22 | `service-models list` | `GET /admin/service-models` → GET `/admin/service-models` | `aigatectl service-models list` |
| 23 | `service-models create` | `POST /admin/service-models` → POST `/admin/service-models` | `aigatectl service-models create --data @payload.json` |
| 24 | `service-models strategies` | `GET /admin/service-models/strategies` → GET `/admin/service-models/strategies` | `aigatectl service-models strategies` |
| 25 | `service-models get` | `GET /admin/service-models/{id}` → GET `/admin/service-models/{id}` | `aigatectl service-models get --id 1` |
| 26 | `service-models update` | `PUT /admin/service-models/{id}` → PUT `/admin/service-models/{id}` | `aigatectl service-models update --id 1 --data @payload.json` |
| 27 | `service-models delete` | `DELETE /admin/service-models/{id}` → DELETE `/admin/service-models/{id}` | `aigatectl service-models delete --id 1` |
| 28 | `service-models preview` | `POST /admin/service-models/{id}/preview` → POST `/admin/service-models/{id}/preview` | `aigatectl service-models preview --id 1 --data @preview.json` |
| 29 | `service-models targets-list` | `GET /admin/service-models/{id}/targets` → GET `/admin/service-models/{id}/targets` | `aigatectl service-models targets-list --id 1` |
| 30 | `service-models targets-create` | `POST /admin/service-models/{id}/targets` → POST `/admin/service-models/{id}/targets` | `aigatectl service-models targets-create --id 1 --data @payload.json` |
| 31 | `service-models targets-update` | `PUT /admin/service-models/{id}/targets/{target_id}` → PUT `/admin/service-models/{id}/targets/{target_id}` | `aigatectl service-models targets-update --id 1 --sub-id 2 --data @payload.json` |
| 32 | `service-models targets-delete` | `DELETE /admin/service-models/{id}/targets/{target_id}` → DELETE `/admin/service-models/{id}/targets/{target_id}` | `aigatectl service-models targets-delete --id 1 --sub-id 2` |
| 33 | `calendar list` | `GET /admin/billing-calendar` → GET `/admin/billing-calendar` | `aigatectl calendar list` |
| 34 | `calendar set` | `PUT /admin/billing-calendar` → PUT `/admin/billing-calendar` | `aigatectl calendar set --data @payload.json` |
| 35 | `calendar delete` | `DELETE /admin/billing-calendar/{date}` → DELETE `/admin/billing-calendar/{date}` | `aigatectl calendar delete --id 2026-10-01` |
| 36 | `rates list` | `GET /admin/currency-rates` → GET `/admin/currency-rates` | `aigatectl rates list` |
| 37 | `rates create` | `POST /admin/currency-rates` → POST `/admin/currency-rates` | `aigatectl rates create --data @payload.json` |
| 38 | `rates delete` | `DELETE /admin/currency-rates/{id}` → DELETE `/admin/currency-rates/{id}` | `aigatectl rates delete --id 1` |
| 39 | `credentials list` | `GET /admin/credentials` → GET `/admin/credentials` | `aigatectl credentials list` |
| 40 | `credentials create` | `POST /admin/credentials` → POST `/admin/credentials` | `aigatectl credentials create --data @payload.json` |
| 41 | `credentials get` | `GET /admin/credentials/{id}` → GET `/admin/credentials/{id}` | `aigatectl credentials get --id 1` |
| 42 | `credentials update` | `PUT /admin/credentials/{id}` → PUT `/admin/credentials/{id}` | `aigatectl credentials update --id 1 --data @payload.json` |
| 43 | `credentials delete` | `DELETE /admin/credentials/{id}` → DELETE `/admin/credentials/{id}` | `aigatectl credentials delete --id 1` |
| 44 | `mcp list` | `GET /admin/mcp/servers` → GET `/admin/mcp/servers` | `aigatectl mcp list` |
| 45 | `mcp create` | `POST /admin/mcp/servers` → POST `/admin/mcp/servers` | `aigatectl mcp create --data @payload.json` |
| 46 | `mcp test-form` | `POST /admin/mcp/servers/test` → POST `/admin/mcp/servers/test` | `aigatectl mcp test-form --data @payload.json` |
| 47 | `mcp get` | `GET /admin/mcp/servers/{id}` → GET `/admin/mcp/servers/{id}` | `aigatectl mcp get --id 1` |
| 48 | `mcp update` | `PUT /admin/mcp/servers/{id}` → PUT `/admin/mcp/servers/{id}` | `aigatectl mcp update --id 1 --data @payload.json` |
| 49 | `mcp delete` | `DELETE /admin/mcp/servers/{id}` → DELETE `/admin/mcp/servers/{id}` | `aigatectl mcp delete --id 1` |
| 50 | `mcp test` | `POST /admin/mcp/servers/{id}/test` → POST `/admin/mcp/servers/{id}/test` | `aigatectl mcp test --id 1` |
| 51 | `mcp tools` | `GET /admin/mcp/servers/{id}/tools` → GET `/admin/mcp/servers/{id}/tools` | `aigatectl mcp tools --id 1` |
| 52 | `mcp summary` | `GET /admin/mcp/servers/{id}/summary` → GET `/admin/mcp/servers/{id}/summary` | `aigatectl mcp summary --id 1 --start 2026-12-01 --end 2026-12-07` |
| 53 | `keys list` | `GET /admin/keys` → GET `/admin/keys` | `aigatectl keys list` |
| 54 | `keys create` | `POST /admin/keys` → POST `/admin/keys` | `aigatectl keys create --data @payload.json` |
| 55 | `keys get` | `GET /admin/keys/{id}` → GET `/admin/keys/{id}` | `aigatectl keys get --id 1` |
| 56 | `keys update` | `PUT /admin/keys/{id}` → PUT `/admin/keys/{id}` | `aigatectl keys update --id 1 --data @payload.json` |
| 57 | `keys delete` | `DELETE /admin/keys/{id}` → DELETE `/admin/keys/{id}` | `aigatectl keys delete --id 1` |
| 58 | `keys rotate` | `POST /admin/keys/{id}/rotate` → POST `/admin/keys/{id}/rotate` | `aigatectl keys rotate --id 1` |
| 59 | `users list` | `GET /admin/users` → GET `/admin/users` | `aigatectl users list` |
| 60 | `users create` | `POST /admin/users` → POST `/admin/users` | `aigatectl users create --data @payload.json` |
| 61 | `users update` | `PUT /admin/users/{id}` → PUT `/admin/users/{id}` | `aigatectl users update --id 1 --data @payload.json` |
| 62 | `users delete` | `DELETE /admin/users/{id}` → DELETE `/admin/users/{id}` | `aigatectl users delete --id 1` |
| 63 | `groups list` | `GET /admin/user-groups` → GET `/admin/user-groups` | `aigatectl groups list` |
| 64 | `groups create` | `POST /admin/user-groups` → POST `/admin/user-groups` | `aigatectl groups create --data @payload.json` |
| 65 | `groups get` | `GET /admin/user-groups/{id}` → GET `/admin/user-groups/{id}` | `aigatectl groups get --id 1` |
| 66 | `groups update` | `PUT /admin/user-groups/{id}` → PUT `/admin/user-groups/{id}` | `aigatectl groups update --id 1 --data @payload.json` |
| 67 | `groups delete` | `DELETE /admin/user-groups/{id}` → DELETE `/admin/user-groups/{id}` | `aigatectl groups delete --id 1` |
| 68 | `usage summary` | `GET /admin/usage/summary` → GET `/admin/usage/summary` | `aigatectl usage summary` |
| 69 | `usage logs` | `GET /admin/usage/logs` → GET `/admin/usage/logs` | `aigatectl usage logs` |
| 70 | `usage export` | `GET /admin/usage/export` → GET `/admin/usage/export` | `aigatectl usage export` |
| 71 | `request-logs list` | `GET /admin/request-logs` → GET `/admin/request-logs` | `aigatectl request-logs list` |
| 72 | `request-logs get` | `GET /admin/request-logs/{id}` → GET `/admin/request-logs/{id}` | `aigatectl request-logs get --id 0123456789abcdef0123456789abcdef` |
| 73 | `settings get` | `GET /admin/settings` → GET `/admin/settings` | `aigatectl settings get` |
| 74 | `settings update` | `PUT /admin/settings` → PUT `/admin/settings` | `aigatectl settings update --data @payload.json` |
| 75 | `import run` | `POST /admin/import` → POST `/admin/import` | `aigatectl import run --data @payload.json` |
| 76 | `webhooks list` | `GET /admin/webhooks` → GET `/admin/webhooks` | `aigatectl webhooks list` |
| 77 | `webhooks create` | `POST /admin/webhooks` → POST `/admin/webhooks` | `aigatectl webhooks create --data @payload.json` |
| 78 | `webhooks get` | `GET /admin/webhooks/{id}` → GET `/admin/webhooks/{id}` | `aigatectl webhooks get --id 1` |
| 79 | `webhooks update` | `PUT /admin/webhooks/{id}` → PUT `/admin/webhooks/{id}` | `aigatectl webhooks update --id 1 --data @payload.json` |
| 80 | `webhooks delete` | `DELETE /admin/webhooks/{id}` → DELETE `/admin/webhooks/{id}` | `aigatectl webhooks delete --id 1` |
| 81 | `webhooks deliveries` | `GET /admin/webhooks/{id}/deliveries` → GET `/admin/webhooks/{id}/deliveries` | `aigatectl webhooks deliveries --id 1` |
| 82 | `guardrails list` | `GET /admin/guardrails` → GET `/admin/guardrails` | `aigatectl guardrails list` |
| 83 | `guardrails create` | `POST /admin/guardrails` → POST `/admin/guardrails` | `aigatectl guardrails create --data @payload.json` |
| 84 | `guardrails kinds` | `GET /admin/guardrails/kinds` → GET `/admin/guardrails/kinds` | `aigatectl guardrails kinds` |
| 85 | `guardrails presets` | `GET /admin/guardrails/presets` → GET `/admin/guardrails/presets` | `aigatectl guardrails presets` |
| 86 | `guardrails templates` | `GET /admin/guardrails/templates` → GET `/admin/guardrails/templates` | `aigatectl guardrails templates` |
| 87 | `guardrails instantiate` | `POST /admin/guardrails/templates/{id}/instantiate` → POST `/admin/guardrails/templates/{id}/instantiate` | `aigatectl guardrails instantiate --id baseline-pii-protection --data @payload.json` |
| 88 | `guardrails get` | `GET /admin/guardrails/{id}` → GET `/admin/guardrails/{id}` | `aigatectl guardrails get --id 1` |
| 89 | `guardrails update` | `PUT /admin/guardrails/{id}` → PUT `/admin/guardrails/{id}` | `aigatectl guardrails update --id 1 --data @payload.json` |
| 90 | `guardrails delete` | `DELETE /admin/guardrails/{id}` → DELETE `/admin/guardrails/{id}` | `aigatectl guardrails delete --id 1` |
| 91 | `guardrails bindings` | `GET /admin/guardrails/{id}/bindings` → GET `/admin/guardrails/{id}/bindings` | `aigatectl guardrails bindings --id 1` |
| 92 | `guardrails bindings-set` | `PUT /admin/guardrails/{id}/bindings` → PUT `/admin/guardrails/{id}/bindings` | `aigatectl guardrails bindings-set --id 1 --data @payload.json` |
| 93 | `guardrails test` | `POST /admin/guardrails/{id}/test` → POST `/admin/guardrails/{id}/test` | `aigatectl guardrails test --id 1 --data @payload.json` |
| 94 | `guardrail-runs list` | `GET /admin/guardrail-runs` → GET `/admin/guardrail-runs` | `aigatectl guardrail-runs list` |
| 95 | `guardrail-runs get` | `GET /admin/guardrail-runs/{id}` → GET `/admin/guardrail-runs/{id}` | `aigatectl guardrail-runs get --id 1` |
| 96 | `self me` | `GET /api/user/me` → GET `/api/user/me` | `aigatectl self me` |
| 97 | `self quota` | `GET /api/user/quota` → GET `/api/user/quota` | `aigatectl self quota` |
| 98 | `self usage summary` | `GET /api/user/usage/summary` → GET `/api/user/usage/summary` | `aigatectl self usage summary` |
| 99 | `self usage dashboard` | `GET /api/user/usage/dashboard` → GET `/api/user/usage/dashboard` | `aigatectl self usage dashboard` |
| 100 | `self usage logs` | `GET /api/user/usage/logs` → GET `/api/user/usage/logs` | `aigatectl self usage logs` |
| 101 | `self usage by-model` | `GET /api/user/usage/by-model` → GET `/api/user/usage/by-model` | `aigatectl self usage by-model` |
| 102 | `self keys list` | `GET /api/user/keys` → GET `/api/user/keys` | `aigatectl self keys list` |
| 103 | `self keys create` | `POST /api/user/keys` → POST `/api/user/keys` | `aigatectl self keys create --data @payload.json` |
| 104 | `self keys get` | `GET /api/user/keys/{id}` → GET `/api/user/keys/{id}` | `aigatectl self keys get --id 1` |
| 105 | `self keys update` | `PUT /api/user/keys/{id}` → PUT `/api/user/keys/{id}` | `aigatectl self keys update --id 1 --data @payload.json` |
| 106 | `self keys delete` | `DELETE /api/user/keys/{id}` → DELETE `/api/user/keys/{id}` | `aigatectl self keys delete --id 1` |
| 107 | `self keys usage` | `GET /api/user/keys/{id}/usage` → GET `/api/user/keys/{id}/usage` | `aigatectl self keys usage --id 1` |
| 108 | `self keys rotate` | `POST /api/user/keys/{id}/rotate` → POST `/api/user/keys/{id}/rotate` | `aigatectl self keys rotate --id 1` |
| 109 | `self models` | `GET /api/user/models` → GET `/api/user/models` | `aigatectl self models` |
| 110 | `self password` | `PUT /api/user/password` → PUT `/api/user/password` | `aigatectl self password --data @password.json` |
| 111 | `self token get` | `GET /api/user/token` → GET `/api/user/token` | `aigatectl self token get` |
| 112 | `self token rotate` | `POST /api/user/token` → POST `/api/user/token` | `aigatectl self token rotate` |
| 113 | `usage dashboard` | `GET /admin/usage/dashboard` → GET `/admin/usage/dashboard` | `aigatectl usage dashboard --group-by model` |
| 114 | `metrics` | `GET /metrics` → GET `/metrics` | `aigatectl metrics` |
| 115 | `audit-logs list` | `GET /admin/audit-logs` → GET `/admin/audit-logs` | `aigatectl audit-logs list` |
| 116 | `agent list` | `GET /admin/agents` → GET `/admin/agents` | `aigatectl agent list` |
| 117 | `agent create` | `POST /admin/agents` → POST `/admin/agents` | `aigatectl agent create --data @payload.json` |
| 118 | `agent discover` | `POST /admin/agents/discover` → POST `/admin/agents/discover` | `aigatectl agent discover --data @payload.json` |
| 119 | `agent get` | `GET /admin/agents/{id}` → GET `/admin/agents/{id}` | `aigatectl agent get --id 1` |
| 120 | `agent update` | `PUT /admin/agents/{id}` → PUT `/admin/agents/{id}` | `aigatectl agent update --id 1 --data @payload.json` |
| 121 | `agent delete` | `DELETE /admin/agents/{id}` → DELETE `/admin/agents/{id}` | `aigatectl agent delete --id 1` |
| 122 | `agent refresh` | `POST /admin/agents/{id}/refresh` → POST `/admin/agents/{id}/refresh` | `aigatectl agent refresh --id 1` |
| 123 | `agent summary` | `GET /admin/agents/{id}/summary` → GET `/admin/agents/{id}/summary` | `aigatectl agent summary --id 1 --start 2026-12-01 --end 2026-12-07` |
| 124 | `projects list` | `GET /admin/projects` → GET `/admin/projects` | `aigatectl projects list` |
| 125 | `projects create` | `POST /admin/projects` → POST `/admin/projects` | `aigatectl projects create --data @payload.json` |
| 126 | `projects update` | `PUT /admin/projects/{id}` → PUT `/admin/projects/{id}` | `aigatectl projects update --id 1 --data @payload.json` |
| 127 | `projects delete` | `DELETE /admin/projects/{id}` → DELETE `/admin/projects/{id}` | `aigatectl projects delete --id 1` |
| 128 | `usage group-tree` | `GET /admin/usage/group-tree` → GET `/admin/usage/group-tree` | `aigatectl usage group-tree --start 2026-01-01 --end 2026-01-31` |
| 129 | `groups quota` | `GET /admin/user-groups/{id}/quota` → GET `/admin/user-groups/{id}/quota` | `aigatectl groups quota --id 1` |
| 130 | `agent-context list` | `GET /admin/agent-context/policies` → GET `/admin/agent-context/policies` | `aigatectl agent-context list` |
| 131 | `agent-context create` | `POST /admin/agent-context/policies` → POST `/admin/agent-context/policies` | `aigatectl agent-context create --data @policy.json` |
| 132 | `agent-context get` | `GET /admin/agent-context/policies/{id}` → GET `/admin/agent-context/policies/{id}` | `aigatectl agent-context get --id 1` |
| 133 | `agent-context update` | `PUT /admin/agent-context/policies/{id}` → PUT `/admin/agent-context/policies/{id}` | `aigatectl agent-context update --id 1 --data @policy.json` |
| 134 | `agent-context delete` | `DELETE /admin/agent-context/policies/{id}` → DELETE `/admin/agent-context/policies/{id}` | `aigatectl agent-context delete --id 1` |
| 135 | `group-members add` | `POST /admin/user-groups/{id}/members` → POST `/admin/user-groups/{id}/members` | `aigatectl group-members add --id 1 --data '{"user_id":2}'` |
| 136 | `group-members remove` | `DELETE /admin/user-groups/{id}/members/{user_id}` → DELETE `/admin/user-groups/{id}/members/{user_id}` | `aigatectl group-members remove --id 1 --sub-id 2` |
| 137 | `group-admins get` | `GET /admin/user-groups/{id}/admins` → GET `/admin/user-groups/{id}/admins` | `aigatectl group-admins get --id 1` |
| 138 | `group-admins set` | `PUT /admin/user-groups/{id}/admins` → PUT `/admin/user-groups/{id}/admins` | `aigatectl group-admins set --id 1 --data '{"user_ids":[2,3]}'` |
| 139 | `usage budgets` | `GET /admin/usage/budgets` → GET `/admin/usage/budgets` | `aigatectl usage budgets` |
| 140 | `project-admins get` | `GET /admin/projects/{id}/admins` → GET `/admin/projects/{id}/admins` | `aigatectl project-admins get --id 1` |
| 141 | `project-admins set` | `PUT /admin/projects/{id}/admins` → PUT `/admin/projects/{id}/admins` | `aigatectl project-admins set --id 1 --data '{"user_ids":[2,3]}'` |
| 142 | `self projects` | `GET /api/user/projects` → GET `/api/user/projects` | `aigatectl self projects` |
| 143 | `provider-catalog list` | `GET /admin/provider-catalog` → GET `/admin/provider-catalog` | `aigatectl provider-catalog list` |
| 144 | `usage turns` | `GET /admin/usage/turns` → GET `/admin/usage/turns` | `aigatectl usage turns` |
| 145 | `quota-requests list` | `GET /admin/quota-requests` → GET `/admin/quota-requests` | `aigatectl quota-requests list --status pending` |
| 146 | `quota-requests approve` | `POST /admin/quota-requests/{id}/approve` → POST `/admin/quota-requests/{id}/approve` | `aigatectl quota-requests approve --id 1 --data '{"note":"ok"}'` |
| 147 | `quota-requests reject` | `POST /admin/quota-requests/{id}/reject` → POST `/admin/quota-requests/{id}/reject` | `aigatectl quota-requests reject --id 1 --data '{"note":"no"}'` |
| 148 | `self quota-requests list` | `GET /api/user/quota-requests` → GET `/api/user/quota-requests` | `aigatectl self quota-requests list` |
| 149 | `self quota-requests create` | `POST /api/user/quota-requests` → POST `/api/user/quota-requests` | `aigatectl self quota-requests create --data @payload.json` |
| 150 | `self quota-requests withdraw` | `POST /api/user/quota-requests/{id}/withdraw` → POST `/api/user/quota-requests/{id}/withdraw` | `aigatectl self quota-requests withdraw --id 1` |
| 151 | `self notifications list` | `GET /api/user/notifications` → GET `/api/user/notifications` | `aigatectl self notifications list` |
| 152 | `self notifications read` | `POST /api/user/notifications/{id}/read` → POST `/api/user/notifications/{id}/read` | `aigatectl self notifications read --id 1` |
| 153 | `self notifications read-all` | `POST /api/user/notifications/read-all` → POST `/api/user/notifications/read-all` | `aigatectl self notifications read-all` |
| 154 | `settings test-email` | `POST /admin/settings/test-email` → POST `/admin/settings/test-email` | `aigatectl settings test-email --data '{"to":"ops@example.com"}'` |
| 155 | `settings agent-ua-samples` | `GET /admin/settings/agent-ua-samples` → GET `/admin/settings/agent-ua-samples` | `aigatectl settings agent-ua-samples` |
| 156 | `audit-logs export` | `GET /admin/audit-logs/export` → GET `/admin/audit-logs/export` | `aigatectl audit-logs export` |
| 157 | `finops showback` | `GET /admin/finops/showback` → GET `/admin/finops/showback` | `aigatectl finops showback --scope group --period 2026-12 --format csv` |
| 158 | `usage reconciliation` | `GET /admin/usage/reconciliation` → GET `/admin/usage/reconciliation` | `aigatectl usage reconciliation --start 2026-01-01 --end 2026-01-31` |
| 159 | `usage outbox-retry` | `POST /admin/usage/outbox/retry` → POST `/admin/usage/outbox/retry` | `aigatectl usage outbox-retry --data '{"usage_ids":[]}'` |

`health`, `build-info` and `metrics` are single-token commands (`aigatectl health`,
`aigatectl build-info`, `aigatectl metrics`); `health` and `build-info` need no credentials
while `metrics` uses the admin token. Every other command uses two tokens `<resource>
<command>` (three for `self` subgroups). The local commands `version` and `--help` are
not counted among these 159 HTTP commands.
Commands with more than one path parameter use global flags: `--id` is the first path
parameter (positive integer, except `guardrails instantiate --id <template>`,
`request-logs get --id <id>` and `calendar delete --id <date>`, which are string path
segments), and `--sub-id` is the trailing integer path parameter (e.g. `target_id` for
`targets-update`, `price_id` for `prices-delete` / `prices-correct`, and `user_id` for
`group-members remove`).

## 4. Query flags

Only the following 38 commands accept query flags; parameters not declared in the contract
are never exposed. Flag names use hyphens and are converted to underscores when sent
(e.g. `--group-by` → `group_by`); values are passed through without business validation.

| CLI command | Method · path | Allowed query flags |
|---|---|---|
| `usage export` | `GET /admin/usage/export` | `--format`, `--start`, `--end`, `--user-id`, `--group-id`, `--api-key-id`, `--provider-model-id`, `--service-model-id` |
| `usage logs` | `GET /admin/usage/logs` | `--start`, `--end`, `--user-id`, `--group-id`, `--api-key-id`, `--provider-model-id`, `--service-model-id`, `--page`, `--page-size` |
| `usage summary` | `GET /admin/usage/summary` | `--group-by`, `--start`, `--end`, `--user-id`, `--group-id`, `--include-descendants`, `--api-key-id`, `--provider-model-id`, `--service-model-id` |
| `usage dashboard` | `GET /admin/usage/dashboard` | `--group-by`, `--start`, `--end`, `--provider-model-id`, `--service-model-id`, `--api-key-id`, `--user-id`, `--group-id`, `--endpoint`, `--agent`, `--sort`, `--order`, `--limit`, `--offset` |
| `usage group-tree` | `GET /admin/usage/group-tree` | `--start`, `--end` |
| `usage turns` | `GET /admin/usage/turns` | `--start`, `--end`, `--user-id`, `--group-id`, `--api-key-id`, `--provider-model-id`, `--service-model-id`, `--page`, `--page-size` |
| `usage reconciliation` | `GET /admin/usage/reconciliation` | `--start`, `--end` |
| `webhooks deliveries` | `GET /admin/webhooks/{id}/deliveries` | `--page`, `--page-size` |
| `calendar list` | `GET /admin/billing-calendar` | `--year` |
| `rates list` | `GET /admin/currency-rates` | `--from`, `--to` |
| `self quota` | `GET /api/user/quota` | `--user-id`, `--project-id` |
| `self models` | `GET /api/user/models` | `--project-id` |
| `self notifications list` | `GET /api/user/notifications` | `--status`, `--page`, `--page-size` |
| `self usage by-model` | `GET /api/user/usage/by-model` | `--start`, `--end`, `--user-id`, `--project-id`, `--group-id`, `--api-key-id`, `--provider-model-id`, `--service-model-id` |
| `self usage logs` | `GET /api/user/usage/logs` | `--start`, `--end`, `--user-id`, `--project-id`, `--group-id`, `--api-key-id`, `--provider-model-id`, `--service-model-id`, `--page`, `--page-size` |
| `self usage summary` | `GET /api/user/usage/summary` | `--group-by`, `--start`, `--end`, `--user-id`, `--project-id`, `--group-id`, `--api-key-id`, `--provider-model-id`, `--service-model-id` |
| `self usage dashboard` | `GET /api/user/usage/dashboard` | `--group-by`, `--start`, `--end`, `--user-id`, `--project-id`, `--group-id`, `--api-key-id`, `--service-model-id` |
| `self keys list` | `GET /api/user/keys` | `--user-id`, `--project-id` |
| `self keys get` | `GET /api/user/keys/{id}` | `--user-id`, `--project-id` |
| `self keys create` | `POST /api/user/keys` | `--user-id`, `--project-id` |
| `self keys update` | `PUT /api/user/keys/{id}` | `--user-id`, `--project-id` |
| `self keys delete` | `DELETE /api/user/keys/{id}` | `--user-id`, `--project-id` |
| `self keys rotate` | `POST /api/user/keys/{id}/rotate` | `--user-id`, `--project-id` |
| `self keys usage` | `GET /api/user/keys/{id}/usage` | `--start`, `--end`, `--user-id`, `--project-id` |
| `self quota-requests list` | `GET /api/user/quota-requests` | `--user-id`, `--project-id` |
| `self quota-requests create` | `POST /api/user/quota-requests` | `--project-id` |
| `request-logs list` | `GET /admin/request-logs` | `--start`, `--end`, `--api-key-id`, `--api-key-hash`, `--model`, `--provider-model-id`, `--path`, `--status-code`, `--stream`, `--min-latency-ms`, `--max-latency-ms`, `--q`, `--page`, `--page-size` |
| `audit-logs list` | `GET /admin/audit-logs` | `--actor-id`, `--action`, `--resource-type`, `--resource-id`, `--start`, `--end`, `--page`, `--page-size` |
| `audit-logs export` | `GET /admin/audit-logs/export` | `--actor-id`, `--action`, `--resource-type`, `--resource-id`, `--start`, `--end` |
| `finops showback` | `GET /admin/finops/showback` | `--scope`, `--period`, `--format` |
| `mcp list` | `GET /admin/mcp/servers` | `--enabled`, `--keyword` |
| `mcp summary` | `GET /admin/mcp/servers/{id}/summary` | `--start`, `--end` |
| `agent list` | `GET /admin/agents` | `--enabled` |
| `agent summary` | `GET /admin/agents/{id}/summary` | `--start`, `--end` |
| `guardrail-runs list` | `GET /admin/guardrail-runs` | `--request-id`, `--guardrail-id`, `--action`, `--start`, `--end`, `--page`, `--page-size` |
| `guardrails templates` | `GET /admin/guardrails/templates` | `--lang` |
| `users list` | `GET /admin/users` | `--q`, `--unassigned` |
| `quota-requests list` | `GET /admin/quota-requests` | `--status` |

Key points:

- `--group-by` appears on `usage summary`, `usage dashboard`, `self usage summary`, and `self usage dashboard`.
- `users list` accepts `--q` (name fragment) and `--unassigned 1` to discover ordinary
  users outside any group; both filters apply only to `group_admin` tokens.
- `--include-descendants` (converted to `include_descendants`) appears only on `usage summary`;
  it augments `--group-id` to aggregate over that group's whole subtree (the group itself plus
  all descendants) and is rejected by the gateway with 400 when given without `--group-id`.
- `--page` / `--page-size` appear on `usage logs`, `usage turns`, `self usage logs`, `self notifications list`,
  `webhooks deliveries`, `request-logs list`, `audit-logs list` and `guardrail-runs list`.
- `--status` appears on `self notifications list` (accepts `all` (default) or `unread`) and
  `quota-requests list` (accepts `pending` / `approved` / `rejected` / `withdrawn` / `expired`);
  any other value is rejected by the gateway with 400.
- `--format` appears on `usage export` (default `csv`) and `finops showback` (default `json`;
  `csv` returns a `text/csv` attachment that the CLI prints verbatim).
- `--scope` (`project` or `group`, required by the server) and `--period` (`YYYY-MM`, defaulting to
  the current business month when omitted) appear only on `finops showback`; it accepts only those
  three flags, and invalid values are rejected by the gateway with 400.
- `--start` / `--end` appear on `usage summary`, `usage logs`, `usage turns`, `usage export`,
  `usage dashboard`, `usage group-tree` and `usage reconciliation`, and on `mcp summary`
  and `agent summary`; `usage group-tree` accepts only those two flags.
  On `usage reconciliation`, `mcp summary` and `agent summary` both are optional
  (`YYYY-MM-DD` in the business time zone, or RFC 3339); omitting both leaves the interval
  unbounded (still bounded by call retention for the summary endpoints; for the reconciliation
  report it leaves the ledger unfiltered), and the interval is half-open `[start, end)`.
  On the reconciliation report only the `ledger` section is filtered by the interval;
  `reservations` and `outbox` always reflect the current state.
- `--endpoint` / `--sort` / `--order` / `--limit` / `--offset` appear only on `usage dashboard`; `--limit` defaults to 50 (max 500) and `--offset` to 0.
- `--agent` appears only on `usage dashboard`; it filters by the agent normalized from the request `User-Agent` (e.g. `codex`, `dsh`) and is accepted only with `--group-by agent` or `--group-by date` (either may also take `--endpoint`); other combinations return 400. `--agent ""` matches unknown agents.
- `--provider-model-id` and `--service-model-id` are the two model dimensions that replaced
  the retired `--ai-model-id` filter: the former selects by the upstream deployment
  (`ai_model` row with `model_type='up'`), the latter by the downstream name a caller requested
  (`ai_model` row with `model_type='down'`). They can be combined; both are offered on
  `usage summary`, `usage logs`, `usage turns`, `usage export`, `usage dashboard`,
  `self usage summary`, `self usage logs` and `self usage by-model`. `self usage dashboard`
  exposes only `--service-model-id`, `request-logs list` exposes only `--provider-model-id`,
  and `usage group-tree` / `usage reconciliation` accept neither.
- `--year` (a 4-digit year; omitted means the current business year) appears only on
  `calendar list`; `--from` / `--to` (ISO 4217 codes) appear only on `rates list` and are
  required by the server — omitting one is reported by the gateway as a 400.
- Every `self keys *` command accepts `--user-id` and `--project-id`; `self keys usage`
  accepts only `--start` / `--end` / `--user-id` / `--project-id` in addition, and does not
  expose `--group-id`, `--api-key-id`, `--provider-model-id`, or `--service-model-id`.
- `--project-id` (converted to `project_id`) appears on `self quota`, `self models`, every
  `self usage *` command, every `self keys *` command and `self quota-requests list` /
  `self quota-requests create`; it selects a project workspace and is honoured only for
  `project_admin` tokens bound to that project. `self projects` lists those bindings and
  returns an empty list for every other token.
- All other commands accept no query flags; their argv may be empty or hold only the
  command's own arguments.

## 5. Exit codes

| Code | Meaning | Trigger |
|---|---|---|
| `0` | Success | HTTP 2xx (including `provider-models connectivity` with `ok:false` and a partial `import run` failure); `--help` and `version` also return 0 |
| `2` | Usage / local error | Flag parse failure, unknown command, invalid `--id` / `--url`, missing token, `--data` file-read or JSON parse failure; `calendar delete` rejects an empty `--id`, one containing `/`, `?`, `#`, or the segments `.` / `..` |
| `3` | Authentication / authorization failure | Remote 401 / 403 |
| `4` | Remote business error | Any other non-2xx (400/404/409/413/429/5xx, etc.) |
| `5` | Transport error | DNS / connect / TLS / timeout / response-body read failure |

stdout carries only the remote response body; on a non-2xx response the error body's
`message` (or the raw body) is written to stderr.

## 6. Request bodies and `--data` with sensitive fields

`--data` accepts three forms: a JSON literal, `@file` (read a file), or `-` (read stdin).
All three are validated as JSON locally but are **forwarded byte-for-byte, without
re-serialization**; commands with a body automatically set
`Content-Type: application/json`.

```bash
aigatectl groups create --data '{"name":"demo"}'              # literal is fine without sensitive fields
aigatectl credentials create --data @credential.json           # preferred: read from a file
cat credential.json | aigatectl credentials create --data -     # or read from stdin
```

> **Security warning**: a `--data` JSON literal appears in argv and can be seen by `ps`,
> shell history, or process listings. **Bodies containing sensitive fields — the transient
> `api_key` of `provider-models discover` / `probe-protocols`, credential `secrets[].value`,
> passwords (`password`, `current_password`, `new_password`, `smtp_password`), custom header maps
> (`custom_headers`, `custom_http_headers`, `upstream_headers`), import plaintext `token`
> values, or webhook `secret` — must use `--data @file` or `--data -`;
> never put them in argv.** Provider models no longer carry a stored `api_key`: they
> reference `credential_id`, and only `discover` and `probe-protocols` take a one-shot plaintext key that is
> never persisted. The CLI does not inspect body contents, so choosing file/stdin is the
> caller's responsibility. Likewise, credentials come only from the environment; there is
> no `--token` flag.

## 7. Special semantics

- `provider-models connectivity` always returns HTTP 200; success or failure is carried in the
  body's `ok`. The CLI judges by HTTP status, still exits 0, prints the body verbatim, and
  leaves the `ok` check to the caller.
- `provider-models discover` shares that contract: it returns HTTP 200 with `ok:false` plus
  `error_kind` / `message` when the upstream cannot be listed, and `ok:true` with
  `models: []` when it can. It accepts the same transient `api_key` /
  `credential_id` pair as the console's "pull models" flow.
- `provider-models probe-protocols` calls `POST /admin/provider-models/probe-protocols` with
  `--data`; the response carries `protocols` (confirmed supported protocols, ordered
  Responses > Messages > Completions) and `results` (one entry per chat endpoint).
- Provider protocol lists use the `protocol_types` array on `provider-models create` /
  `provider-models update` and the `provider-model-groups` create/update payloads; the scalar
  `model_type` remains only on `provider-models discover` (a probe parameter).
- `service-models strategies` and `service-models preview` are the successors of
  `routers strategies` / `routers preview`. `preview`'s `--id` is now the **downstream
  service-model** id (not a routing-rule id): the request body still carries
  `api_key_id` plus a `request` object, and the response reports `service_model_id` /
  `provider_model_id`, and no `router_id` or `fallback` field.
- `import run` still returns 200 when individual entries fail
  (`details[].action=error`); likewise judged by HTTP status with exit 0.
- `usage export --format csv` returns a `text/csv` stream that the CLI prints verbatim
  without JSON decoding.
- `finops showback --format csv` returns a `text/csv` attachment (period, period bounds,
  generation time, currency and cost columns) that the CLI prints verbatim without JSON decoding;
  JSON responses carry cost amounts as fixed 9-decimal strings, not numbers.
- `metrics` maps to `GET /metrics`, uses the admin token, and prints the `text/plain`
  Prometheus exposition verbatim without JSON decoding.
- Most `DELETE` commands return `{"ok":true}`, printed verbatim; `service-models delete` and
  `service-models targets-delete` return HTTP 204 with an empty body (exit 0, stdout empty).
- The `token` in `create` / `rotate` responses (including `self token rotate`) is a one-time plaintext value: it appears
  on stdout exactly once, is never logged, cached, or written to disk, and no list or
  detail endpoint ever echoes it again.
- There is no `GET /admin/users/{id}`, so no `users get` command is provided, and no
  `GET /admin/projects/{id}`, so no `projects get` command is provided either.
- `project-admins get` / `project-admins set` map `/admin/projects/{id}/admins` (admin-only;
  `--id` is the project id, `set` replaces `user_ids` via `--data`); `self projects` maps
  `GET /api/user/projects`.
- `health` maps to `GET /healthz` and needs no credentials; `version` (without `--remote`)
  is a local command that issues no request.
- `build-info` maps to `GET /version` and needs no credentials. It prints the **gateway's**
  build info (`version`, `commit`, `build_time`, `dirty`, `go_version`,
  `started_at`, `features`) verbatim, so `aigatectl build-info | jq .commit` works in scripts.
  `version --remote` is an alias: same request and same JSON, preceded by one stdout line
  naming this local binary and the gateway URL, so the two binaries are never confused.
  That header is written only after a successful response — when the gateway is
  unreachable or returns non-2xx, stdout stays empty and the failure is reported on
  stderr, so piping to `jq` never sees a stray header line.
- `prices list` / `prices create` take the **provider-model** id, while `prices delete` /
  `prices correct` take the **price-row** id (`/admin/model-prices/{id}`); the two are not
  interchangeable. Group price correction
  (`POST /admin/provider-model-groups/{id}/prices/{price_id}/correct`) is
  `provider-model-groups prices-correct --id <group_id> --sub-id <price_id>`.
- `calendar delete --id` is a `YYYY-MM-DD` date string, `guardrails instantiate --id` is a
  template identifier and `request-logs get --id` is a request-log id: those three `--id`
  values are sent verbatim as a single path segment. Every other command still rejects a
  non-integer `--id` locally before dispatch. `--sub-id` belongs only to commands that
  declare a second integer path parameter; any other command rejects it with exit 2.
- `rates list` requires both `--from` and `--to`; the CLI forwards whatever is given and
  the gateway validates the currency codes (`400` on a missing or malformed pair).
- `agent-context create` / `agent-context update` forward `--data` verbatim. The policy
  `config` accepts optional `tools.disabled`, `mcp.disabled_servers` and `skills.disabled`
  lists next to `prompt`; they trim tool definitions, paired history calls/results and skill
  markup from the upstream context and never block or reject model calls.
- 2xx response bodies are written to stdout verbatim (no parsing, reordering, or
  decoration); diagnostics for non-2xx go only to stderr.
