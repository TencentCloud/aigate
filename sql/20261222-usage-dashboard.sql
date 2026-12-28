-- Tencent Cloud AIGate 增量 DDL：用量页 Dashboard（明细行 endpoint 字段 + 五张派生日聚合表）。
-- 仅用于【升级已存在的数据库】，全新安装请只导入 sql/init.sql（它已包含全部列与新表）。
--
-- 执行方式：mysql -u... -p dbname < sql/20261222-usage-dashboard.sql
-- 幂等性：MySQL 8 不支持 ADD COLUMN IF NOT EXISTS，本文件**不可重复执行**，
--         重复执行会以 "Duplicate column name" 失败——这是刻意的，避免静默跳过漏建。
-- 本文件包含两部分：
--   1) llm_usage_logs 增加 endpoint 列（一次性执行，不可重复）；
--   2) 五张派生日聚合表及其索引的 CREATE TABLE IF NOT EXISTS（可安全重复执行）。
-- 发布顺序：先执行本脚本，再升级二进制；旧二进制兼容带默认值的新增列。

-- ---------------------------------------------------------------------------
-- 1) 用量明细：记录命中的数据面端点
-- ---------------------------------------------------------------------------
ALTER TABLE `llm_usage_logs`
    ADD COLUMN `endpoint` VARCHAR(64) NOT NULL DEFAULT ''
        COMMENT 'data-plane endpoint that served the request; empty when unknown'
        AFTER `provider`;

-- ---------------------------------------------------------------------------
-- 2) 派生日聚合表（仅记录计入配额的用量；明细表仍是权威账本）
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS `daily_usage_models` (
    `id`                        BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `date`                      DATETIME(3)     NOT NULL,
    `provider_model_id`         BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `service_model_id`          BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `endpoint`                  VARCHAR(64)     NOT NULL DEFAULT '',
    `request_count`             BIGINT          NOT NULL DEFAULT 0,
    `success_count`             BIGINT          NOT NULL DEFAULT 0,
    `failure_count`             BIGINT          NOT NULL DEFAULT 0,
    `prompt_tokens`             BIGINT          NOT NULL DEFAULT 0,
    `completion_tokens`         BIGINT          NOT NULL DEFAULT 0,
    `total_tokens`              BIGINT          NOT NULL DEFAULT 0,
    `prompt_cache_read_tokens`  BIGINT          NOT NULL DEFAULT 0,
    `prompt_cache_write_tokens` BIGINT          NOT NULL DEFAULT 0,
    `latency_sum_ms`            BIGINT          NOT NULL DEFAULT 0,
    `timed_requests`            BIGINT          NOT NULL DEFAULT 0,
    `cost_platform_nanos`       BIGINT          NOT NULL DEFAULT 0,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_daily_usage_models` (`date`, `provider_model_id`, `service_model_id`, `endpoint`),
    KEY `idx_daily_usage_models_model_date` (`provider_model_id`, `service_model_id`, `date`),
    KEY `idx_daily_usage_models_date` (`date`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `daily_usage_keys` (
    `id`                        BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `date`                      DATETIME(3)     NOT NULL,
    `api_key_id`                BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `endpoint`                  VARCHAR(64)     NOT NULL DEFAULT '',
    `request_count`             BIGINT          NOT NULL DEFAULT 0,
    `success_count`             BIGINT          NOT NULL DEFAULT 0,
    `failure_count`             BIGINT          NOT NULL DEFAULT 0,
    `prompt_tokens`             BIGINT          NOT NULL DEFAULT 0,
    `completion_tokens`         BIGINT          NOT NULL DEFAULT 0,
    `total_tokens`              BIGINT          NOT NULL DEFAULT 0,
    `prompt_cache_read_tokens`  BIGINT          NOT NULL DEFAULT 0,
    `prompt_cache_write_tokens` BIGINT          NOT NULL DEFAULT 0,
    `latency_sum_ms`            BIGINT          NOT NULL DEFAULT 0,
    `timed_requests`            BIGINT          NOT NULL DEFAULT 0,
    `cost_platform_nanos`       BIGINT          NOT NULL DEFAULT 0,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_daily_usage_keys` (`date`, `api_key_id`, `endpoint`),
    KEY `idx_daily_usage_keys_key_date` (`api_key_id`, `date`),
    KEY `idx_daily_usage_keys_date` (`date`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `daily_usage_users` (
    `id`                        BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `date`                      DATETIME(3)     NOT NULL,
    `user_id`                   BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `endpoint`                  VARCHAR(64)     NOT NULL DEFAULT '',
    `request_count`             BIGINT          NOT NULL DEFAULT 0,
    `success_count`             BIGINT          NOT NULL DEFAULT 0,
    `failure_count`             BIGINT          NOT NULL DEFAULT 0,
    `prompt_tokens`             BIGINT          NOT NULL DEFAULT 0,
    `completion_tokens`         BIGINT          NOT NULL DEFAULT 0,
    `total_tokens`              BIGINT          NOT NULL DEFAULT 0,
    `prompt_cache_read_tokens`  BIGINT          NOT NULL DEFAULT 0,
    `prompt_cache_write_tokens` BIGINT          NOT NULL DEFAULT 0,
    `latency_sum_ms`            BIGINT          NOT NULL DEFAULT 0,
    `timed_requests`            BIGINT          NOT NULL DEFAULT 0,
    `cost_platform_nanos`       BIGINT          NOT NULL DEFAULT 0,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_daily_usage_users` (`date`, `user_id`, `endpoint`),
    KEY `idx_daily_usage_users_user_date` (`user_id`, `date`),
    KEY `idx_daily_usage_users_date` (`date`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `daily_usage_groups` (
    `id`                        BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `date`                      DATETIME(3)     NOT NULL,
    `group_id`                  BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `endpoint`                  VARCHAR(64)     NOT NULL DEFAULT '',
    `request_count`             BIGINT          NOT NULL DEFAULT 0,
    `success_count`             BIGINT          NOT NULL DEFAULT 0,
    `failure_count`             BIGINT          NOT NULL DEFAULT 0,
    `prompt_tokens`             BIGINT          NOT NULL DEFAULT 0,
    `completion_tokens`         BIGINT          NOT NULL DEFAULT 0,
    `total_tokens`              BIGINT          NOT NULL DEFAULT 0,
    `prompt_cache_read_tokens`  BIGINT          NOT NULL DEFAULT 0,
    `prompt_cache_write_tokens` BIGINT          NOT NULL DEFAULT 0,
    `latency_sum_ms`            BIGINT          NOT NULL DEFAULT 0,
    `timed_requests`            BIGINT          NOT NULL DEFAULT 0,
    `cost_platform_nanos`       BIGINT          NOT NULL DEFAULT 0,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_daily_usage_groups` (`date`, `group_id`, `endpoint`),
    KEY `idx_daily_usage_groups_group_date` (`group_id`, `date`),
    KEY `idx_daily_usage_groups_date` (`date`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Failed requests only (non-2xx): request count, no tokens or cost.
CREATE TABLE IF NOT EXISTS `daily_usage_errors` (
    `id`            BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `date`          DATETIME(3)     NOT NULL,
    `endpoint`      VARCHAR(64)     NOT NULL DEFAULT '',
    `status_code`   BIGINT          NOT NULL DEFAULT 0,
    `request_count` BIGINT          NOT NULL DEFAULT 0,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_daily_usage_errors` (`date`, `endpoint`, `status_code`),
    KEY `idx_daily_usage_errors_endpoint_status_date` (`endpoint`, `status_code`, `date`),
    KEY `idx_daily_usage_errors_date` (`date`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;