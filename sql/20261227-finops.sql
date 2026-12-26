-- ---------------------------------------------------------------------------
-- FinOps 成本告警与月度 Showback 增量 DDL：
-- settings 增加成本告警四列（cost_alert_enabled / cost_burn_threshold_percent /
-- cost_spike_multiplier / cost_spike_min_amount）；新增 finops_alert_overrides 表
-- （分组/项目级成本突增阈值覆盖）与 finops_alert_states 表（告警去重与 active/resolved 状态）。
--
-- 升级脚本：仅适用于已部署、尚未包含上述列与表的 MySQL 实例；
-- 全新安装请只导入 sql/init.sql（它已包含全部结构与索引）。
-- 执行方式：mysql -u... -p <db> < sql/20261227-finops.sql
-- 幂等性：非幂等。MySQL 8 的 ADD COLUMN 没有 IF NOT EXISTS；重复执行会因列已存在而报错
-- （两张 CREATE TABLE IF NOT EXISTS 可重复执行）。
-- ---------------------------------------------------------------------------

ALTER TABLE `settings`
    ADD COLUMN `cost_alert_enabled` TINYINT(1) NOT NULL DEFAULT 1 AFTER `public_base_url`,
    ADD COLUMN `cost_burn_threshold_percent` INT NOT NULL DEFAULT 90 AFTER `cost_alert_enabled`,
    ADD COLUMN `cost_spike_multiplier` DOUBLE NOT NULL DEFAULT 2 AFTER `cost_burn_threshold_percent`,
    ADD COLUMN `cost_spike_min_amount` BIGINT NOT NULL DEFAULT 1 AFTER `cost_spike_multiplier`;

CREATE TABLE IF NOT EXISTS `finops_alert_overrides` (
    `id`               BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `scope_type`       VARCHAR(16)     NOT NULL,
    `scope_id`         BIGINT UNSIGNED NOT NULL,
    `spike_multiplier` DOUBLE          NULL DEFAULT NULL,
    `spike_min_amount` BIGINT          NULL DEFAULT NULL,
    `updated_at`       DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_finops_alert_overrides` (`scope_type`, `scope_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `finops_alert_states` (
    `id`              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `alert_key`       VARCHAR(191)    NOT NULL,
    `alert_type`      VARCHAR(32)     NOT NULL,
    `scope_type`      VARCHAR(16)     NOT NULL,
    `scope_id`        BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `state`           VARCHAR(16)     NOT NULL,
    `window_start`    DATETIME(3)     NULL DEFAULT NULL,
    `window_end`      DATETIME(3)     NULL DEFAULT NULL,
    `metric_date`     DATETIME(3)     NULL DEFAULT NULL,
    `triggered_at`    DATETIME(3)     NOT NULL,
    `resolved_at`     DATETIME(3)     NULL DEFAULT NULL,
    `trigger_payload` TEXT            NOT NULL,
    `updated_at`      DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_finops_alert_states_alert_key` (`alert_key`),
    KEY `idx_finops_alert_states_alert_type` (`alert_type`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;
