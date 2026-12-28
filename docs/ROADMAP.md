# Roadmap

[English](ROADMAP.md) | [简体中文](ROADMAP.zh-CN.md)

Where Tencent Cloud AIGate is heading. This is a living, high-level plan: it sets the
direction only — how each item is implemented is decided when work starts.
Day-to-day work is tracked in issues, and shipped work is recorded in
[CHANGELOG.md](../CHANGELOG.md).

## Shipped

- **v0.1.x** — the foundation: dual-format data plane (OpenAI + Anthropic), tiered token
  quotas with usage accounting, credential vault with BYOK, signed webhook events, and
  idempotent import plus self-service keys.
- **v0.2.x** — the Responses API (with stateful responses and the `openai-responses`
  upstream protocol), Gemini upstream protocol, decision-model ingress, cost billing,
  configurable routing and model discovery, the request-log plugin (`sqlite` / `es` /
  `cls`), `aigatectl`, the embedded Web UI and `/version`; model fallback, Anthropic
  streaming and conversion fixes, key lifecycle and user groups.
- **v0.3.0** — MCP gateway (always enabled), service models with 1:N routing, provider
  model groups (multi-credential variants), manual model entry, connectivity/discovery,
  log callbacks (Langfuse / OTLP), guardrails (policies, bindings, templates, test panel
  and run history), embeddings/rerank ingress and the `openai-embeddings` /
  `cohere-rerank` upstream protocols, per-key and per-provider-model rate limiting
  (in-process or Redis), routing strategies (weighted simple-shuffle, least-busy,
  latency/usage/cost-aware, `llm` and `keyword`) with runtime metrics, reversible PII
  tokenization and log masking, full `aigatectl` coverage of the control-plane endpoints
  (107 commands mapping one-to-one to the admin, user-plane, `/healthz` and `/version`
  operations in `docs/openapi.yaml`), soft delete for config entities, the merged
  `ai_model` table and image generation (`/v1/images/generations` + `openai-images`).
- **v0.4.0** — secure-by-default startup (master key required without `-dev`, `enc:v2`
  ciphertexts with `-previous-master-key` rotation and a startup security self-check);
  durable usage accounting with synchronous ledger writes, hard-budget reservations,
  outbox projections, a reconciliation report and dead-letter retry; cost billing with
  FinOps burn-rate/daily-spike alerts and monthly project/group showback; the A2A Agent
  gateway, agent context policies and User-Agent rules; projects and `group_admin` /
  `project_admin` RBAC, tenant hierarchy quotas, rate limits and concurrency caps, quota
  increase requests, notifications with optional email, admin audit logs, provider
  protocol probing and the provider/model catalog; the self-service account console;
  Prometheus `GET /metrics` with built-in threshold alerting; and multi-instance
  coordination through the shared MySQL quota ledger and optional Redis rate-limit and
  routing state.

See [CHANGELOG.md](../CHANGELOG.md) for details.

## Next — candidates

No candidates are currently scheduled. Work in progress is tracked in the issue
tracker, and this section will be updated during release planning.

## Later — exploring

- **Quality-aware routing** — pick models by measured quality, not only cost or
  latency.

## Not planned (for now)

- Server-side rendering — the admin console is a client-side SPA under `/ui/`.
- Agent orchestration and workflow engines — those belong to adjacent layers;
  MCP access and the A2A Agent gateway already cover tool and agent connectivity.

## How we plan

- Issues are the source of truth for ongoing work; this file is revised during
  release planning.
- API and configuration stay backward compatible within v0.x unless a change is
  explicitly flagged in the changelog.
- Feedback and design discussions are welcome via the project's issue tracker.
