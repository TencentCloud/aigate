-- ---------------------------------------------------------------------------
-- 配额账本、预占与 outbox 增量 DDL：
-- llm_usage_logs 增加记账幂等键 usage_id（可空，历史行为 NULL）与唯一索引
-- uk_llm_usage_logs_usage_id；新增配额桶 quota_buckets、预占 quota_reservations、
-- 预占明细 quota_reservation_items 与派生投影 outbox usage_outbox 四张表。
--
-- 升级脚本：仅适用于已部署、尚未包含上述列/索引/表的 MySQL 实例；
-- 全新安装请只导入 sql/init.sql（它已包含全部结构与索引）。
-- 执行方式：mysql -u... -p <db> < sql/20261226-quota-accounting.sql
-- 幂等性：ALTER TABLE 部分非幂等（MySQL 8 的 ADD COLUMN / ADD UNIQUE KEY 没有
-- IF NOT EXISTS，重复执行会因列或索引已存在而报错）；CREATE TABLE 部分可重复执行。
-- ---------------------------------------------------------------------------

ALTER TABLE `llm_usage_logs`
    ADD COLUMN `usage_id` VARCHAR(64) NULL DEFAULT NULL AFTER `id`,
    ADD UNIQUE KEY `uk_llm_usage_logs_usage_id` (`usage_id`);

CREATE TABLE IF NOT EXISTS `quota_buckets` (
    `id`           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `scope`        VARCHAR(16)     NOT NULL DEFAULT '',
    `scope_id`     BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `unit`         VARCHAR(16)     NOT NULL DEFAULT '',
    `window_start` BIGINT          NOT NULL DEFAULT 0,
    `window_end`   BIGINT          NOT NULL DEFAULT 0,
    `created_at`   DATETIME(3)     NOT NULL,
    `updated_at`   DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_quota_buckets` (`scope`, `scope_id`, `unit`, `window_start`, `window_end`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `quota_reservations` (
    `id`          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `status`      VARCHAR(16)     NOT NULL DEFAULT '',
    `admitted_at` DATETIME(3)     NOT NULL,
    `expires_at`  DATETIME(3)     NOT NULL,
    `settled_at`  DATETIME(3)     NULL DEFAULT NULL,
    `usage_id`    VARCHAR(64)     NULL DEFAULT NULL,
    `created_at`  DATETIME(3)     NOT NULL,
    `updated_at`  DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    KEY `idx_quota_reservations_status_expires_at` (`status`, `expires_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `quota_reservation_items` (
    `id`              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `reservation_id`  BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `scope`           VARCHAR(16)     NOT NULL DEFAULT '',
    `scope_id`        BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `unit`            VARCHAR(16)     NOT NULL DEFAULT '',
    `window_start`    BIGINT          NOT NULL DEFAULT 0,
    `window_end`      BIGINT          NOT NULL DEFAULT 0,
    `reserved_amount` BIGINT          NOT NULL DEFAULT 0,
    `actual_amount`   BIGINT          NOT NULL DEFAULT 0,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_quota_reservation_items` (`reservation_id`, `scope`, `scope_id`, `unit`, `window_start`, `window_end`),
    KEY `idx_quota_reservation_items_bucket` (`scope`, `scope_id`, `unit`, `window_start`, `window_end`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `usage_outbox` (
    `id`              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `usage_id`        VARCHAR(64)     NOT NULL DEFAULT '',
    `status`          VARCHAR(16)     NOT NULL DEFAULT '',
    `attempts`        INT             NOT NULL DEFAULT 0,
    `next_attempt_at` DATETIME(3)     NOT NULL,
    `last_error`      TEXT            NOT NULL,
    `payload`         TEXT            NOT NULL,
    `created_at`      DATETIME(3)     NOT NULL,
    `updated_at`      DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_usage_outbox_usage_id` (`usage_id`),
    KEY `idx_usage_outbox_status_next_attempt_at` (`status`, `next_attempt_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;