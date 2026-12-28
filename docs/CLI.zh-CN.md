# CLI 参考（aigatectl）

[English](CLI.md) | [简体中文](CLI.zh-CN.md)

`aigatectl` 是 AIGate 的管控命令行工具。它把管理面 `/admin/*`、用户面 `/api/user/*`
与 `GET /healthz`、`GET /version`、`GET /metrics` 共 **159 个端点** 变成 **159 条**稳定命令：每条命令对应一个
已暴露的端点，不做工作流编排，也不封装数据面 `/v1/*` 推理入口。响应体原样写到 stdout，
诊断信息只写 stderr，退出码固定，便于 shell 脚本、`make` 与 CI 直接调用。

命令数与路由数**是 1:1**：`docs/openapi.yaml` 里的每一个控制面操作（管理面、用户面、
`/healthz`、`/version`、`/metrics`）都有一条 `aigatectl` 命令，`internal/cli/openapi_test.go`
用该文件逐条断言覆盖关系，任何一端新增或遗漏都会让测试失败。数据面 `/v1/*` 与数据面
MCP 入口 `/mcp*` 不属于控制面，不在封装范围内。每条命令精确对应一个已有 HTTP 端点，
服务端不多开接口。

## 1. 构建与安装

需要 Go 1.27+，不引入任何新依赖。

```bash
make build-cli   # 产出 bin/aigatectl
```

用法形式：

```
aigatectl [global flags] <resource> <command> [flags]
```

`--help` / `-h` 与 `version`（不带 `--remote`）是本地命令，不发 HTTP 请求；`aigatectl version` 打印
`aigatectl <版本> (local binary)` 后退出 0。

`aigatectl` 与网关是**两个不同的二进制**，两边的版本必须区分：

| 想查什么 | 命令 | 报告的是 |
|---|---|---|
| CLI 二进制自身的版本 | `aigatectl version` | 本机 `aigatectl`（带 `(local binary)` 标识） |
| 后端服务的版本 / commit | `aigatectl build-info` | 远端网关，经 `GET /version` |
| 后端服务的版本 / commit | `aigatectl version --remote` | 请求与输出同 `build-info`，但先打一行标明本地二进制版本与所查询的网关地址（该行只在请求成功后写 stdout；失败时 stdout 为空、诊断写 stderr，退出码见 §5） |

## 2. 配置与凭据

`--url` 的优先级为：flag > `AIGATE_URL` 环境变量 > 默认值 `http://127.0.0.1:8080`。
根地址末尾的斜杠会被归一化；非法 URL 在本地报错并退出 2。

| 全局 flag | 环境变量 | 默认值 | 说明 |
|---|---|---|---|
| `--url <url>` | `AIGATE_URL` | `http://127.0.0.1:8080` | 网关根地址 |
| `--timeout <duration>` | — | `30s` | 整请求超时（`time.Duration` 文本）；`usage export`、`provider-models connectivity` 可调大 |
| `--data <json\|@file\|->` | — | （无） | 请求体，见 §6 |
| `--id <positive int \| string>` | — | （无） | 路径参数，必须为正整数；字符串路径段例外：`calendar delete` 的日期、`guardrails instantiate` 的模板标识、`request-logs get` 的日志 id |
| `--sub-id <positive int>` | — | （无） | 第二段整数路径参数（如 `target_id`、`price_id`），仅声明了它的命令接受 |

**凭据只从环境变量读取**：CLI 不提供 `--token` 之类的 flag，token 绝不进入 argv、
`ps` 输出或日志。

| 环境变量 | 适用端点 | 说明 |
|---|---|---|
| `AIGATE_ADMIN_TOKEN` | `/admin/*` | 管理面 admin 访问 token |
| `AIGATE_ADMIN_TOKEN` | `/metrics` | `aigatectl metrics` 命令始终需要 admin 访问 token（`PlaneAdmin`）；网关设置 `-metrics-public=true` 时该端点本身免鉴权，`curl` / Prometheus 抓取不需要凭据 |
| `AIGATE_USER_TOKEN` | `/api/user/*` | 用户面访问 token；未设置时回退 `AIGATE_ADMIN_TOKEN` |
| （无） | `/healthz` | 健康检查不需要凭据 |
| （无） | `/version` | 构建信息同样不需要凭据 |

按命令所属资源组自动选择 token，无需用户切换；所需 token 缺失时本地校验失败、退出 2，
且不发出请求。

### 递归帮助

```bash
aigatectl --help                       # 顶层：全局 flag 与资源列表
aigatectl provider-models --help        # 资源级：上游部署下的命令
aigatectl provider-models create --help # 命令级：该命令的 Usage 行
aigatectl service-models --help         # 资源级：下游对外模型（原 routers）
aigatectl self --help                  # self 下的命令（含子组 usage / keys / token / quota-requests / notifications）
aigatectl self keys --help             # 子组：list/get/create/update/delete/rotate/usage
aigatectl self token --help            # 子组：get/rotate
aigatectl self quota-requests --help   # 子组：list/create/withdraw
aigatectl self notifications --help    # 子组：list/read/read-all
```

`--help` 可写为 `-h`。`self` 的五个子组 `usage`、`keys`、`token`、`quota-requests`、`notifications`
需要再取一级动作，因此命令名是三个 token（如 `self usage summary`、`self keys list`、`self token get`、
`self quota-requests list`、`self notifications list`）。

## 3. 命令总表（159 条）

每行给出两种等价写法：反引号包裹的 `METHOD /path` 端点标记，以及箭头后「方法 +
反引号路径」的请求行写法；命令表与 `docs/openapi.yaml` 的控制面端点一一对应。
管理面没有 `GET /admin/users/{id}`，因此不提供 `users get`；也没有 `GET /admin/projects/{id}`，因此不提供 `projects get`。

| # | 命令 | 方法 · 路径 | 示例 |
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

`health`、`build-info` 与 `metrics` 是单 token 命令（`aigatectl health`、`aigatectl build-info`、
`aigatectl metrics`）：`health` 与 `build-info` 不需要任何凭据，`metrics` 使用 admin token；
其余命令为 `<resource> <command>` 两级（`self` 子组为三级）。本地命令 `version` 与 `--help`
不计入这 159 条 HTTP 命令。
带多段路径参数的命令用全局 flag 传参：`--id` 是前一段路径参数（正整数；`guardrails
instantiate --id <template>` 与 `request-logs get --id <id>` 是字符串路径段，`calendar
delete --id` 是日期），`--sub-id` 是末段整数路径参数（如 `targets-update` 的
`--sub-id` 为 `target_id`、`prices-delete`/`prices-correct` 的 `--sub-id` 为
`price_id`、`group-members remove` 的 `--sub-id` 为 `user_id`）。

## 4. 查询参数（query flag）

只有下列 38 条命令接受查询 flag；契约未声明的参数一律不暴露。flag 名用连字符，
发送时转换为下划线形式（如 `--group-by` → `group_by`）；值不做业务校验，交给服务端。

| CLI 命令 | 方法 · 路径 | 允许的 query flag |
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

要点：

- `--group-by` 出现在 `usage summary`、`usage dashboard`、`self usage summary` 与 `self usage dashboard` 四条命令上。
- `users list` 接受 `--q`（用户名片段）与 `--unassigned 1` 以发现尚未分组的普通用户；
  两个过滤条件仅对 `group_admin` token 生效。
- `--include-descendants`（发送时转为 `include_descendants`）只出现在 `usage summary` 上，
  需配合 `--group-id` 使用，表示按该分组整棵子树（含自身与全部后代）汇总口径；缺少
  `--group-id` 时由网关返回 400。
- `--page` / `--page-size` 出现在 `usage logs`、`usage turns`、`self usage logs`、`self notifications list`、
  `webhooks deliveries`、`request-logs list`、`audit-logs list` 与 `guardrail-runs list` 上。
- `--status` 出现在 `self notifications list` 上（仅接受 `all`（缺省）或 `unread`）以及
  `quota-requests list` 上（合法值为 `pending` / `approved` / `rejected` / `withdrawn` /
  `expired`）；其他值由网关返回 400。
- `--format` 出现在 `usage export`（缺省 `csv`）与 `finops showback`（缺省 `json`；`csv` 返回
  `text/csv` 附件，CLI 原样打印）上。
- `--scope`（`project` 或 `group`，服务端必填）与 `--period`（`YYYY-MM`，缺省当前业务月）只出现在
  `finops showback` 上；该命令只接受这三个 flag，非法值由网关返回 400。
- `--start` / `--end` 出现在 `usage summary`、`usage logs`、`usage turns`、`usage export`、
  `usage dashboard`、`usage group-tree`、`usage reconciliation` 与 `mcp summary`、`agent summary` 上；
  `usage group-tree` 只接受这两个 flag。
  `usage reconciliation`、`mcp summary` 与 `agent summary` 的两个 flag 都可选（`YYYY-MM-DD` 按业务时区解释，或 RFC 3339）；同时缺省则区间不设时间边界
  （summary 类接口仍受调用记录保留期影响，对账报表则账本不过滤），区间为半开 `[start, end)`。
  对账报表只有 `ledger` 组按时间区间过滤；`reservations` 与 `outbox` 始终反映查询时刻的当前状态。
- `--endpoint` / `--sort` / `--order` / `--limit` / `--offset` 只出现在 `usage dashboard` 上；`--limit` 缺省 50（上限 500），`--offset` 缺省 0。
- `--agent` 只出现在 `usage dashboard` 上；按请求 `User-Agent` 归一化出的智能体（如 `codex`、`dsh`）过滤，仅与 `--group-by agent` 或 `--group-by date` 组合时有效（两者均可再带 `--endpoint`），其他组合返回 400。`--agent ""` 匹配未知智能体。
- `--provider-model-id` 与 `--service-model-id` 是取代已退役 `--ai-model-id` 的两个模型维度：
  前者按上游部署（`ai_model` 行中 `model_type='up'`）过滤，后者按调用方请求的下游名（`ai_model` 行中 `model_type='down'`）过滤；
  二者可同时给出；`usage summary`、`usage logs`、`usage turns`、`usage export`、`usage dashboard` 与
  `self usage summary`、`self usage logs`、`self usage by-model` 都同时暴露它们；`self usage dashboard`
  只暴露 `--service-model-id`，`request-logs list` 只暴露 `--provider-model-id`，`usage group-tree`
  与 `usage reconciliation` 两者都不接受。
- `--year`（4 位年份，缺省按当前业务年度）只出现在 `calendar list` 上；
  `--from` / `--to`（ISO 4217 币种）只出现在 `rates list` 上，二者服务端均为必填，
  缺一个由网关返回 400。
- `self keys *` 全部接受 `--user-id` 与 `--project-id`；其中 `self keys usage` 只额外接受
  `--start` / `--end` / `--user-id` / `--project-id`，不暴露 `--group-id` / `--api-key-id` / `--provider-model-id` / `--service-model-id`。
- `--project-id`（发送时转为 `project_id`）出现在 `self quota`、`self models`、全部
  `self usage *`、全部 `self keys *` 与 `self quota-requests list` / `self quota-requests create`
  命令上；它把目标切换为项目工作区，仅对已绑定该项目的 `project_admin` token 生效；
  `self projects` 列出这些绑定，其他角色 token 调用时返回空列表。
- 其余命令不接受任何 query flag，其 argv 只允许为空或仅含命令自身的参数。

## 5. 退出码

| 码 | 含义 | 触发 |
|---|---|---|
| `0` | 成功 | HTTP 2xx（含 `provider-models connectivity` 的 `ok:false` 与 `import run` 的部分失败）；`--help`、`version` 也为 0 |
| `2` | 用法/本地错误 | flag 解析失败、未知命令、非法 `--id` / `--url`、缺少 token、`--data` 读文件/JSON 解析失败；`calendar delete` 额外拒绝空 `--id`、含 `/`、`?`、`#` 的值，以及 `.` / `..` 路径段 |
| `3` | 鉴权/授权失败 | 远端 401 / 403 |
| `4` | 远端业务错误 | 其它非 2xx（400/404/409/413/429/5xx 等） |
| `5` | 传输错误 | DNS / 连接 / TLS / 超时 / 响应体读取失败 |

stdout 只承载远端响应体；非 2xx 时把错误体的 `message`（或原样响应体）写到 stderr。

## 6. 请求体 `--data` 与敏感字段

`--data` 接受三种形式：JSON 字面量、`@file`（读文件）、`-`（读 stdin）。三种来源都会
在本地做 JSON 合法性校验，但**原样转发、不重新序列化**；带请求体的命令自动加
`Content-Type: application/json`。

```bash
aigatectl groups create --data '{"name":"demo"}'              # 不含敏感字段时可用字面量
aigatectl credentials create --data @credential.json           # 推荐：从文件读取
cat credential.json | aigatectl credentials create --data -     # 或从 stdin 读取
```

> **安全警告**：`--data` 的 JSON 字面量会出现在 argv 中，可能被 `ps`、shell 历史或
> 进程列表看到。**含敏感字段的请求体——`provider-models discover` / `probe-protocols` 的一次性 `api_key`、
> 凭据 `secrets[].value`、密码（`password`、`current_password`、`new_password`、`smtp_password`）、
> 自定义请求头映射（`custom_headers`、`custom_http_headers`、`upstream_headers`）、导入数据里的明文
> `token`、webhook `secret`——必须用 `--data @file` 或 `--data -`，绝不能放 argv。** 上游模型已不再保存 `api_key`，
> 只通过 `credential_id` 引用凭据；仅 `discover` 与 `probe-protocols` 接收一次性明文且不落库。
> CLI 不检测请求体内容，是否走文件/stdin 由调用方负责。同理，凭据只从环境变量读取，
> 不提供 `--token`。

## 7. 特殊语义

- `provider-models connectivity` 的探测结果恒为 HTTP 200，成败体现在 body 的 `ok`；CLI 按 HTTP
  状态判定，仍退出 0，body 原样输出，由调用方读 `ok`。
- `provider-models discover` 同口径：上游列不出模型时返回 HTTP 200 + `ok:false` 与
  `error_kind` / `message`，能列出时返回 `ok:true` + `models: []`；入参与控制台
  「拉取模型」一致，接受一次性的 `api_key` 或 `credential_id`。
- `provider-models probe-protocols` 以 `--data` 调 `POST /admin/provider-models/probe-protocols`；
  响应含 `protocols`（确认支持的协议，按 Responses > Messages > Completions 排序）与 `results`
  （每个对话端点的探测明细）。
- 供应商协议集合使用 `protocol_types` 数组字段，出现在 `provider-models create` /
  `provider-models update` 以及 `provider-model-groups` 的创建/更新请求体；单值 `model_type`
  只保留在 `provider-models discover`（探测参数）。
- `service-models strategies` 与 `service-models preview` 是 `routers strategies` /
  `routers preview` 的承接者。`preview` 的 `--id` 现在是**下游 service model** id
  （不再是路由规则 id）：请求体仍是 `api_key_id` + `request` 对象，响应回显
  `service_model_id` / `provider_model_id`，且不含 `router_id` 与 `fallback` 字段。
- `import run` 单条失败仍返回 200（`details[].action=error`）；同样按 HTTP 判定、退出 0。
- `usage export --format csv` 返回 `text/csv` 文本流，CLI 原样打印，不做 JSON 解码。
- `finops showback --format csv` 返回 `text/csv` 附件（含账期、账期起止、生成时间、币种与成本列），
  CLI 原样打印，不做 JSON 解码；JSON 响应中的金额为固定 9 位小数的字符串而非数字。
- `metrics` 对应 `GET /metrics`，使用 admin token，原样打印 `text/plain` 的
  Prometheus 文本指标，不做 JSON 解码。
- 多数 `DELETE` 类命令返回 `{"ok":true}`，原样输出；`service-models delete` 与 `service-models targets-delete`
  例外，返回 HTTP 204 空响应体（退出 0，stdout 为空）。
- `create` / `rotate` 类命令响应里的 `token`（含 `self token rotate`）是一次性明文，只经 stdout 出现一次，
  不写日志、不缓存、不落盘；之后任何列表/详情接口都不再回显。
- 管理面没有 `GET /admin/users/{id}`，故不提供 `users get`；也没有 `GET /admin/projects/{id}`，故不提供 `projects get`。
- `project-admins get` / `project-admins set` 对应 `/admin/projects/{id}/admins`（仅
  `admin`；`--id` 为项目 id，`set` 以 `--data` 全量替换 `user_ids`）；`self projects` 对应
  `GET /api/user/projects`。
- `health` 对应 `GET /healthz`，不需要任何凭据；`version`（不带 `--remote`）是本地命令，报告的是
  **aigatectl 二进制自身**，不发请求。
- `build-info` 对应 `GET /version`，不需要凭据，原样打印**网关**的构建信息
  （`version`、`commit`、`build_time`、`dirty`、`go_version`、`started_at`、`features`），
  可直接 `aigatectl build-info | jq .commit`。`version --remote` 是它的别名：
  请求与 JSON 输出完全相同，只是先加一行标明本地二进制版本与所查询的网关地址，
  避免把两个二进制的版本混为一谈。这一行只在请求成功后写 stdout；网关不可达或返回
  非 2xx 时 stdout 保持为空，失败信息只进 stderr，因此 `| jq` 不会读到多余的一行。
- `prices list` / `prices create` 的 `--id` 是**上游模型（provider model）** id，而 `prices delete` / `prices correct`
  的 `--id` 是**价目行** id（`/admin/model-prices/{id}`），两者不可混用。模型组价目纠错
  （`POST /admin/provider-model-groups/{id}/prices/{price_id}/correct`）是
  `provider-model-groups prices-correct --id <group_id> --sub-id <price_id>`。
- `calendar delete --id` 是日期字符串（`YYYY-MM-DD`），`guardrails instantiate --id` 是模板标识，
  `request-logs get --id` 是请求日志 id：这三条命令的 `--id` 按字符串路径段原样发送；
  其余命令仍在分发前本地拒绝非整数 `--id`。`--sub-id` 只属于声明了第二段路径参数的命令，
  其它命令给出 `--sub-id` 一律本地报错退出 2。
- `rates list` 必须同时给出 `--from` 与 `--to`；CLI 原样转发，币种合法性由网关校验
  （缺失或格式错误返回 400）。
- `agent-context create` / `agent-context update` 原样转发 `--data`。策略 `config` 除
  `prompt` 外还可携带 `tools.disabled`、`mcp.disabled_servers` 与 `skills.disabled`
  名单，用于从上游上下文裁剪工具定义、成对的历史调用/结果与 skill 标记，不会拦截或
  拒绝模型调用。
- 2xx 响应体原样写 stdout（不解析、不重排、不加装饰）；非 2xx 的诊断信息只写 stderr。
