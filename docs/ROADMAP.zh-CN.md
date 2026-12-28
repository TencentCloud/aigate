# 路线图

[English](ROADMAP.md) | [简体中文](ROADMAP.zh-CN.md)

本文说明 Tencent Cloud AIGate 的演进方向。这是一份"活"的高层计划：只定方向——具体怎么
实现，在各自启动时再决定。日常执行以 issue 为准，已交付内容记录在
[CHANGELOG.md](../CHANGELOG.md)。

## 已交付

- **v0.1.x** —— 能力基座：双协议数据面（OpenAI + Anthropic）、分层 token 配额与用量记账、
  凭据保险柜与 BYOK、签名 Webhook 事件、幂等导入与自助密钥。
- **v0.2.x** —— Responses API（含状态化响应与 `openai-responses` 上游协议）、Gemini 上游
  协议、决策模型入口、金额计费、可配置路由与模型发现、请求日志插件（`sqlite` / `es` /
  `cls`）、`aigatectl`、内嵌 Web UI 与 `/version`；模型降级、Anthropic 流式与转换修正、
  密钥生命周期、用户分组等。
- **v0.3.0** —— MCP 网关（始终启用）、下游服务模型与 1:N 路由、模型组（多凭据变体）、
  手动添加模型、连通性测试与模型发现、日志回调（Langfuse / OTLP）、护栏（策略、绑定、
  模板、测试面板与运行记录）、Embeddings/Rerank 入口与 `openai-embeddings` /
  `cohere-rerank` 上游协议、按密钥/上游模型限流（进程内或 Redis）、路由策略（加权
  simple-shuffle、least-busy、延迟/用量/成本感知、`llm` 与 `keyword`）与运行态指标、
  可逆 PII 令牌化与日志掩码、`aigatectl` 全量封装控制面端点（107 条命令一一对应
  `docs/openapi.yaml` 的管理面、用户面与 `/healthz`、`/version`）、配置实体软删除、
  合并后的 `ai_model` 表与图像生成
  （`/v1/images/generations` + `openai-images`）。
- **v0.4.0** —— 默认安全启动（未传 `-dev` 时主密钥必填、`enc:v2` 密文与
  `-previous-master-key` 在线轮换、启动安全自检）；持久用量记账：同步账本写入、硬预算
  预占、outbox 投影、对账报告与死信重试；金额计费与 FinOps 燃烧率/日突增告警、按项目/
  分组的月度 showback；A2A Agent 网关、Agent 上下文策略与 User-Agent 规则；项目与
  `group_admin` / `project_admin` 权限模型、租户层级配额/限流/并发上限、提额申请、站内
  通知与可选邮件、管理面审计日志、协议探测与供应商/模型目录；自助账户控制台；
  Prometheus `GET /metrics` 与内置阈值告警；通过共享 MySQL 配额账本与可选 Redis 限流/
  路由状态实现多实例协同。

明细见 [CHANGELOG.md](../CHANGELOG.md)。

## 下一步 — 候选

当前没有排期中的候选方向。进行中的工作以 issue 为准，本小节会在版本规划时更新。

## 更远 — 探索中

- **质量感知路由** —— 不止看成本与时延，也参考实测质量来选择模型。

## 暂不涉及（现阶段）

- 服务端渲染 —— 管理控制台是 `/ui/` 下的客户端 SPA。
- Agent 编排与工作流引擎 —— 属于相邻层；MCP 接入与 A2A Agent 网关已覆盖工具与 Agent
  连接。

## 我们如何做规划

- 日常执行以 issue 为准；本文随版本规划修订。
- v0.x 范围内，API 与配置保持向后兼容；如有例外会在 changelog 中明确标注。
- 欢迎通过项目的 issue 渠道提出反馈与设计讨论。
