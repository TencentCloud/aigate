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
- **v0.2.x** — model fallback, Anthropic streaming and conversion fixes, key lifecycle,
  user groups and related work.
- **v0.3.0** — MCP gateway (always enabled), service models with 1:N routing, provider
  model groups (multi-credential variants), manual model entry, connectivity/discovery,
  request logs and log callbacks (Langfuse / OTLP), guardrails (policies, bindings,
  templates, test panel and run history), embeddings ingress and the `openai-embeddings`
  upstream protocol, per-key and per-provider-model rate limiting (in-process or Redis),
  routing strategies (weighted simple-shuffle, least-busy, latency/usage/cost-aware) with
  runtime metrics, reversible PII tokenization and log masking, full `aigatectl` coverage
  of the control-plane endpoints (106 commands mapping one-to-one to the admin, user-plane,
  `/healthz` and `/version` operations in `docs/openapi.yaml`), soft delete for config
  entities, the merged `ai_model` table and image generation (`/v1/images/generations` +
  `openai-images`).

See [CHANGELOG.md](../CHANGELOG.md) for details.

## Next — candidates

- **Finer-grained quota management** — more flexible quota settings for users
  and groups.
- **Observability** — metrics for requests, errors and latency, ready for
  dashboards and alerting.

## Later — exploring

- **Quality-aware routing** — pick models by measured quality, not only cost or
  latency.
- **Multi-instance coordination** — consistent quotas and routing state across
  replicas.

## Not planned (for now)

- Server-side rendering — the admin console is a client-side SPA under `/ui/`.
- Agent orchestration and workflow engines — those belong to adjacent layers;
  MCP access and session binding are already covered by the MCP gateway.

## How we plan

- Issues are the source of truth for ongoing work; this file is revised during
  release planning.
- API and configuration stay backward compatible within v0.x unless a change is
  explicitly flagged in the changelog.
- Feedback and design discussions are welcome via the project's issue tracker.
