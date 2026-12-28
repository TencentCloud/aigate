-- Tencent Cloud AIGate 增量 DDL：租户层级配额（用户类型/预算规则、用户与组限流并发上限、
-- 全站限流并发上限与软告警去重表）。
-- 仅用于【升级已存在的数据库】，全新安装请只导入 sql/init.sql（它已包含全部列与新表）。
--
-- 执行方式：mysql -u... -p dbname < sql/20261222-tenant-hierarchy-quota.sql
-- 幂等性：MySQL 8 不支持 ADD COLUMN IF NOT EXISTS，本文件**不可重复执行**，
--         重复执行会以 "Duplicate column name" 失败——这是刻意的，避免静默跳过漏建。
-- 本文件包含两部分：
--   1) users / user_groups / settings / api_keys 增加列（一次性执行，不可重复）；
--   2) quota_soft_alerts 软告警去重表及其唯一索引的 CREATE TABLE IF NOT EXISTS（可安全重复执行）。
-- 发布顺序：先执行本脚本，再升级二进制；旧二进制兼容带默认值的新增列。

-- ---------------------------------------------------------------------------
-- 1) 用户层级：类型、用户级预算规则、用户级限流与并发上限
-- ---------------------------------------------------------------------------
ALTER TABLE `users`
    ADD COLUMN `type` VARCHAR(16) NOT NULL DEFAULT 'user' AFTER `username`,
    ADD COLUMN `token_quota_rules` TEXT NOT NULL AFTER `group_id`,
    ADD COLUMN `rpm_limit` INT NOT NULL DEFAULT 0 AFTER `token_quota_rules`,
    ADD COLUMN `tpm_limit` INT NOT NULL DEFAULT 0 AFTER `rpm_limit`,
    ADD COLUMN `max_parallel_requests` INT NOT NULL DEFAULT 0 AFTER `tpm_limit`;

-- ---------------------------------------------------------------------------
-- 2) 组层级：组级限流与并发上限
-- ---------------------------------------------------------------------------
ALTER TABLE `user_groups`
    ADD COLUMN `rpm_limit` INT NOT NULL DEFAULT 0 AFTER `global_token_quota_rules`,
    ADD COLUMN `tpm_limit` INT NOT NULL DEFAULT 0 AFTER `rpm_limit`,
    ADD COLUMN `max_parallel_requests` INT NOT NULL DEFAULT 0 AFTER `tpm_limit`;

-- ---------------------------------------------------------------------------
-- 3) 全站层级：全站限流与并发上限
-- ---------------------------------------------------------------------------
ALTER TABLE `settings`
    ADD COLUMN `global_rpm_limit` INT NOT NULL DEFAULT 0 AFTER `global_quota_scope`,
    ADD COLUMN `global_tpm_limit` INT NOT NULL DEFAULT 0 AFTER `global_rpm_limit`,
    ADD COLUMN `global_max_parallel_requests` INT NOT NULL DEFAULT 0 AFTER `global_tpm_limit`;

-- ---------------------------------------------------------------------------
-- 4) 密钥层级：密钥级并发上限
-- ---------------------------------------------------------------------------
ALTER TABLE `api_keys`
    ADD COLUMN `max_parallel_requests` INT NOT NULL DEFAULT 0 AFTER `tpm_limit`;

-- ---------------------------------------------------------------------------
-- 5) 配额软告警去重表（按 (scope, scope_id, rule_index, window_start) 唯一）
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS `quota_soft_alerts` (
    `id`           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `scope`        VARCHAR(16)     NOT NULL DEFAULT '',
    `scope_id`     BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `rule_index`   INT             NOT NULL DEFAULT 0,
    `window_start` BIGINT          NOT NULL DEFAULT 0,
    `created_at`   DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_quota_soft_alerts` (`scope`, `scope_id`, `rule_index`, `window_start`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;
