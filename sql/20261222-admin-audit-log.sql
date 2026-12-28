-- Tencent Cloud AIGate 增量 DDL：管理操作审计日志表 admin_audit_logs。
-- 仅用于【升级已存在的数据库】，全新安装请只导入 sql/init.sql（它已包含本表）。
--
-- 执行方式：mysql -u... -p dbname < sql/20261222-admin-audit-log.sql
-- 幂等性：本文件仅包含 CREATE TABLE IF NOT EXISTS，可安全重复执行。
-- 发布顺序：先执行本脚本，再升级二进制；旧二进制不读写该表，兼容。

CREATE TABLE IF NOT EXISTS `admin_audit_logs` (
    `id`              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `created_at`      DATETIME(3)     NOT NULL,
    `actor_id`        BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `actor_username`  VARCHAR(191)    NOT NULL DEFAULT '',
    `action`          VARCHAR(32)     NOT NULL DEFAULT '',
    `resource_type`   VARCHAR(64)     NOT NULL DEFAULT '',
    `resource_id`     BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `resource_name`   VARCHAR(255)    NOT NULL DEFAULT '',
    `changes_json`    TEXT            NOT NULL,
    `method`          VARCHAR(16)     NOT NULL DEFAULT '',
    `path`            VARCHAR(255)    NOT NULL DEFAULT '',
    `status_code`     INT             NOT NULL DEFAULT 0,
    `client_ip`       VARCHAR(64)     NOT NULL DEFAULT '',
    PRIMARY KEY (`id`),
    KEY `idx_admin_audit_logs_created_at` (`created_at`),
    KEY `idx_admin_audit_logs_actor_id` (`actor_id`),
    KEY `idx_admin_audit_logs_resource` (`resource_type`, `resource_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;