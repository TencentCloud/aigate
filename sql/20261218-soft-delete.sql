-- ---------------------------------------------------------------------------
-- 软删除（Soft Delete）：13 张配置实体表加 `deleted_at` 列，11 个既有唯一键追加该列。
--
-- 升级脚本：仅适用于已部署且 `deleted_at` 尚未加上的实例（例如由 0.4.0 版 sql/init.sql
-- 安装的库）；全新安装只导入 sql/init.sql（已包含全部列与唯一键），不要跑本文件。
-- 执行方式：mysql -u... -p dbname < sql/20261218-soft-delete.sql
--
-- 幂等性：MySQL 8 不支持 `ADD COLUMN IF NOT EXISTS`，本文件**不可重复执行**——
-- 重复执行会以 "Duplicate column name" 或 "Can't DROP ... check that column/key exists" 失败；
-- 这是刻意的，避免静默跳过漏建。
--
-- 约定：
--   * `deleted_at` 位置与 sql/init.sql 一致（`created_at` 之前；无 `created_at` 的表放末尾）。
--   * 哨兵值 `1970-01-01 00:00:00.000` 表示「未删除」；业务代码以零值哨兵过滤活跃行。
--   * 唯一键改为 `(业务列..., deleted_at)`，同一 `ALTER TABLE` 内 `DROP INDEX` + `ADD UNIQUE KEY`，
--     避免出现无唯一约束的窗口：软删旧行把 `deleted_at` 置为当前时间，与活跃行
--     （`deleted_at` 为哨兵值）不再冲突，同名/同 token 可再次创建。
--   * 含 `ADD COLUMN` 与索引重建的语句均为单条 `ALTER TABLE`（MySQL 8 支持多子句）。
--   * `user_groups`、`credentials`、`webhooks` 没有唯一键，只有 `ADD COLUMN`。
--   * `api_key_model_rate_limits.model_id` 为当前列名（`sql/20261216-rate-limit.sql` 的
--     `service_model_id` 是 0.4.0 合并表前的旧口径，不可照抄）。
-- ---------------------------------------------------------------------------

ALTER TABLE `users`
    ADD COLUMN `deleted_at` DATETIME(3) NOT NULL DEFAULT '1970-01-01 00:00:00.000' AFTER `enabled`,
    DROP INDEX `uk_users_api_token_hash`,
    ADD UNIQUE KEY `uk_users_api_token_hash` (`api_token_hash`, `deleted_at`);

ALTER TABLE `user_groups`
    ADD COLUMN `deleted_at` DATETIME(3) NOT NULL DEFAULT '1970-01-01 00:00:00.000' AFTER `global_token_quota_rules`;

ALTER TABLE `credentials`
    ADD COLUMN `deleted_at` DATETIME(3) NOT NULL DEFAULT '1970-01-01 00:00:00.000' AFTER `enabled`;

ALTER TABLE `api_keys`
    ADD COLUMN `deleted_at` DATETIME(3) NOT NULL DEFAULT '1970-01-01 00:00:00.000' AFTER `tpm_limit`,
    DROP INDEX `uk_api_keys_proxy_token_hash`,
    ADD UNIQUE KEY `uk_api_keys_proxy_token_hash` (`proxy_token_hash`, `deleted_at`);

ALTER TABLE `ai_model`
    ADD COLUMN `deleted_at` DATETIME(3) NOT NULL DEFAULT '1970-01-01 00:00:00.000' AFTER `auto_key`,
    DROP INDEX `uk_ai_model_auto_key`,
    ADD UNIQUE KEY `uk_ai_model_auto_key` (`auto_key`, `deleted_at`);

ALTER TABLE `ai_model_targets`
    ADD COLUMN `deleted_at` DATETIME(3) NOT NULL DEFAULT '1970-01-01 00:00:00.000' AFTER `auto_created`,
    DROP INDEX `uk_ai_model_targets`,
    ADD UNIQUE KEY `uk_ai_model_targets` (`router_id`, `upstream_id`, `scope`, `scope_id`, `deleted_at`);

ALTER TABLE `webhooks`
    ADD COLUMN `deleted_at` DATETIME(3) NOT NULL DEFAULT '1970-01-01 00:00:00.000' AFTER `enabled`;

ALTER TABLE `guardrails`
    ADD COLUMN `deleted_at` DATETIME(3) NOT NULL DEFAULT '1970-01-01 00:00:00.000' AFTER `config`,
    DROP INDEX `uk_guardrails_name`,
    ADD UNIQUE KEY `uk_guardrails_name` (`name`, `deleted_at`);

ALTER TABLE `guardrail_bindings`
    ADD COLUMN `deleted_at` DATETIME(3) NOT NULL DEFAULT '1970-01-01 00:00:00.000' AFTER `enabled`,
    DROP INDEX `uk_guardrail_binding`,
    ADD UNIQUE KEY `uk_guardrail_binding` (`guardrail_id`, `scope`, `target_id`, `deleted_at`);

ALTER TABLE `mcp_servers`
    ADD COLUMN `deleted_at` DATETIME(3) NOT NULL DEFAULT '1970-01-01 00:00:00.000' AFTER `enabled`,
    DROP INDEX `uk_mcp_servers_name`,
    DROP INDEX `uk_mcp_servers_prefix`,
    ADD UNIQUE KEY `uk_mcp_servers_name` (`name`, `deleted_at`),
    ADD UNIQUE KEY `uk_mcp_servers_prefix` (`prefix`, `deleted_at`);

ALTER TABLE `api_key_mcp_servers`
    ADD COLUMN `deleted_at` DATETIME(3) NOT NULL DEFAULT '1970-01-01 00:00:00.000' AFTER `allowed_tools`,
    DROP INDEX `uk_api_key_mcp_server`,
    ADD UNIQUE KEY `uk_api_key_mcp_server` (`api_key_id`, `mcp_server_id`, `deleted_at`);

ALTER TABLE `api_key_service_models`
    ADD COLUMN `deleted_at` DATETIME(3) NOT NULL DEFAULT '1970-01-01 00:00:00.000' AFTER `model_id`,
    DROP INDEX `uk_api_key_service_model`,
    ADD UNIQUE KEY `uk_api_key_service_model` (`api_key_id`, `model_id`, `deleted_at`);

ALTER TABLE `api_key_model_rate_limits`
    ADD COLUMN `deleted_at` DATETIME(3) NOT NULL DEFAULT '1970-01-01 00:00:00.000' AFTER `tpm_limit`,
    DROP INDEX `uk_api_key_model_rate_limits`,
    ADD UNIQUE KEY `uk_api_key_model_rate_limits` (`api_key_id`, `model_id`, `deleted_at`);
