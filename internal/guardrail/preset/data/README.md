# 预置数据来源与内容

本目录是 `internal/guardrail/preset` 包 `go:embed` 的预置数据。内容按 MIT 许可使用第三方数据
（`Copyright (c) 2023 Berri AI`），许可全文见同目录的
[`LICENSE.third-party-data`](./LICENSE.third-party-data)，仓库 `NOTICE` 亦有对应归属段落。

## 数据集来源

| 项 | 值 |
| --- | --- |
| 数据集版本 | `d0db042c6dd` |
| 本地化日期 | 2026-12-15 |
| 模式文件（相对数据源根） | `proxy/guardrails/guardrail_hooks/content_filter/patterns.json` |
| 模板文件（相对数据源根） | `policy_templates.json` |
| 分类文件（相对数据源根） | `proxy/guardrails/content_filter_data/categories/` |

## 裁剪后的内容

数据源的完整数据集已按网关实际需要裁剪，只保留 3 个策略模板依赖的内容：

| 文件 | 内容 | 来源 |
| --- | --- | --- |
| `policy_templates.json` | 3 个模板：基础 PII 保护、NSFW 内容过滤（基础版/全区域） | 数据源根 `policy_templates.json`，字段命名本地化并归一化 `category_file` |
| `policy_templates_zh.json` | 3 条模板卡片展示字段的中文覆盖 | 本仓库新增，非数据源文件 |
| `patterns.json` | 15 条模式 | `content_filter/patterns.json`（原文 85 条，保留被上述模板引用的 14 条，条目内容不改）；另含本仓库新增的 `sk_api_key`（裸 `sk-` 开头的 API Key） |
| `categories/*.json` | 8 个分类 | `content_filter_data/categories/` 下 YAML 转 JSON、JSON 原样复制 |

保留的 3 个模板共 15 条 `guardrailDefinitions`，全部是 `content_filter` + `pre_call`，引用
15 条 prebuilt 模式与 8 个分类；基础 PII 保护的 `credentials-api-keys` 额外引用本仓库新增的
`sk_api_key`（动作 BLOCK）。没有自定义 regex、`blocked_words`、`category_file`、
`parameters`、`llm_enrichment`、`mcp_security` 或 `post_call`。其中 `au_tfn` 是唯一带
`keyword_pattern` 的上下文型模式；`bias_racial` 与 `harmful_child_safety` 通过
`inherit_from` 继承 `harm_toxic_abuse.json`，继承链闭合在这 8 个文件内。

原始数据集里其余 13 个模板、71 条模式、24 个 `categories/` 文件与
`content_filter_data/policy_templates/`（本仓库原 `policy_categories/`）全部 28 个文件均未
被这 3 个模板引用，故不随仓库分发。数据源中的 8 条 Go RE2 不兼容断言型模式
（负向先行/后行断言）也不在保留范围内，因此本仓库不再需要相应的 Go 边界校验实现。

分类的三种数据形态仍全部在用：JSON 的 `match` 管道交替式 + `tags` + 数字 `severity`；
`keywords` + `severity` + `exceptions`；以及 `identifier_words` + `additional_block_words` /
`inherit_from` 的条件式分类。匹配细节（`*` 通配、`\b` 边界、`exceptions` 优先、
`severity_threshold` 判定）见 `preset/category.go`。

## 嵌入方式

`go:embed` 使用精确模式，只嵌入 `patterns.json`、`policy_templates.json`、
`policy_templates_zh.json` 与 `categories/*.json`；`README.md` 与
`LICENSE.third-party-data` 不进入二进制（`data_internal_test.go` 对此有断言）。

## 中文覆盖

`policy_templates_zh.json` 只含 `title`、`description`、`complexity`、`tags` 与可选的
`parameters[].label` / `placeholder`，不重复护栏定义。当前语言代码为 `zh-CN`，由
`preset.PolicyTemplatesLocalized` 按 `preset/policyTemplateLocales` 的映射读取；缺 `id` 或
字段为空时回退英文。新增语种时新增 `policy_templates_<lang>.json`、在映射里登记并加入
`go:embed`。
