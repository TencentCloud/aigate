# 路线图

[English](ROADMAP.md) | [简体中文](ROADMAP.zh-CN.md)

本文说明 Tencent Cloud AIGate 的演进方向。这是一份"活"的高层计划：只定方向——具体怎么
实现，在各自启动时再决定。日常执行以 issue 为准，已交付内容记录在
[CHANGELOG.md](../CHANGELOG.md)。

## 已交付

- **v0.1.x** —— 能力基座：双协议数据面（OpenAI + Anthropic）、分层 token 配额与用量记账、
  凭据保险柜与 BYOK、签名 Webhook 事件、幂等导入与自助密钥。
- **v0.2.x** —— 模型降级、Anthropic 流式与转换修正、密钥生命周期、用户分组等。
- **v0.3.0** —— MCP 网关（始终启用）、下游服务模型与 1:N 路由、模型组（多凭据变体）、
  手动添加模型、连通性测试与模型发现、请求日志与日志回调（Langfuse / OTLP）、
  护栏（策略、绑定、模板、测试面板与运行记录）、Embeddings 入口与 `openai-embeddings`
  上游协议、按密钥/上游模型限流（进程内或 Redis）、路由策略（加权 simple-shuffle、
  least-busy、延迟/用量/成本感知）与运行态指标、可逆 PII 令牌化与日志掩码、
  `aigatectl` 全量封装控制面端点（106 条命令一一对应 `docs/openapi.yaml` 的管理面、
  用户面与 `/healthz`、`/version`）、配置实体软删除、合并后的 `ai_model` 表与图像生成
  （`/v1/images/generations` + `openai-images`）。

明细见 [CHANGELOG.md](../CHANGELOG.md)。

## 下一步 — 候选

- **更细的配额管理** —— 按用户、按分组更灵活的配额配置。
- **可观测性** —— 请求、错误与时延指标，为看板与告警做好准备。

## 更远 — 探索中

- **质量感知路由** —— 不止看成本与时延，也参考实测质量来选择模型。
- **多实例协同** —— 多副本部署时保持配额与路由状态一致。

## 暂不涉及（现阶段）

- 服务端渲染 —— 管理控制台是 `/ui/` 下的客户端 SPA。
- Agent 编排与工作流引擎 —— 属于相邻层；MCP 接入与会话绑定已由 MCP 网关覆盖。

## 我们如何做规划

- 日常执行以 issue 为准；本文随版本规划修订。
- v0.x 范围内，API 与配置保持向后兼容；如有例外会在 changelog 中明确标注。
- 欢迎通过项目的 issue 渠道提出反馈与设计讨论。
