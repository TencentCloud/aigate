-- ---------------------------------------------------------------------------
-- 通知与 SMTP 邮件通道（Notifications & SMTP Settings）增量 DDL：
-- 新增 notifications 表（站内通知 + 邮件投递状态），settings 增加 SMTP 配置列
-- （smtp_host / smtp_port / smtp_username / smtp_password / smtp_from /
-- smtp_security / public_base_url）。
--
-- 升级脚本：仅适用于已部署、尚未包含 notifications 表与 settings 新增列的实例；
-- 全新安装请只导入 sql/init.sql（它已包含全部结构与数据）。
-- 执行方式：mysql -u... -p <db> < sql/20261225-notifications.sql
-- 幂等性：非幂等。MySQL 8 支持 CREATE TABLE IF NOT EXISTS，但 ADD COLUMN 没有
-- IF NOT EXISTS；重复执行会因列已存在而报错。
-- ---------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS `notifications` (
    `id`             BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `user_id`        BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `type`           VARCHAR(64)     NOT NULL DEFAULT '',
    `title`          VARCHAR(255)    NOT NULL DEFAULT '',
    `body`           TEXT            NOT NULL,
    `link`           VARCHAR(512)    NOT NULL DEFAULT '',
    `read_at`        DATETIME(3)     NULL,
    `email_status`   VARCHAR(16)     NOT NULL DEFAULT 'pending',
    `email_error`    VARCHAR(512)    NOT NULL DEFAULT '',
    `email_attempts` INT             NOT NULL DEFAULT 0,
    `created_at`     DATETIME(3)     NOT NULL,
    `updated_at`     DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    KEY `idx_notifications_user` (`user_id`, `created_at`),
    KEY `idx_notifications_created_at` (`created_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

ALTER TABLE `settings`
    ADD COLUMN `smtp_host` VARCHAR(255) NOT NULL DEFAULT '' AFTER `auto_service_model_backfill_v1`,
    ADD COLUMN `smtp_port` INT NOT NULL DEFAULT 0 AFTER `smtp_host`,
    ADD COLUMN `smtp_username` VARCHAR(255) NOT NULL DEFAULT '' AFTER `smtp_port`,
    ADD COLUMN `smtp_password` VARCHAR(512) NOT NULL DEFAULT '' AFTER `smtp_username`,
    ADD COLUMN `smtp_from` VARCHAR(255) NOT NULL DEFAULT '' AFTER `smtp_password`,
    ADD COLUMN `smtp_security` VARCHAR(16) NOT NULL DEFAULT 'starttls' AFTER `smtp_from`,
    ADD COLUMN `public_base_url` VARCHAR(255) NOT NULL DEFAULT '' AFTER `smtp_security`;