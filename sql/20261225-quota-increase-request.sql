-- ---------------------------------------------------------------------------
-- 月度额度追加申请（QuotaRequest）：新增提额申请单表 `quota_requests`。
--
-- 升级脚本：仅适用于升级已存在且尚未包含该表的数据库（由旧版 sql/init.sql
-- 安装的库）；全新安装只导入 sql/init.sql（已包含本表与索引），不要跑本脚本。
-- 执行方式：mysql -u... -p dbname < sql/20261225-quota-increase-request.sql
--
-- 幂等性：CREATE TABLE IF NOT EXISTS 可安全重复执行。
-- 发布顺序：先执行本脚本，再升级二进制；旧二进制会忽略新增表。
-- ---------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS `quota_requests` (
    `id`                BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `target_user_id`    BIGINT UNSIGNED NOT NULL,
    `requester_user_id` BIGINT UNSIGNED NOT NULL,
    `month`             VARCHAR(7)      NOT NULL,
    `unit`              VARCHAR(16)     NOT NULL,
    `amount`            BIGINT          NOT NULL,
    `reason`            VARCHAR(500)    NOT NULL,
    `status`            VARCHAR(16)     NOT NULL DEFAULT 'pending',
    `pending_key`       VARCHAR(7)      NULL DEFAULT NULL,
    `routed_group_id`   BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `approver_user_id`  BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `approver_note`     VARCHAR(500)    NOT NULL DEFAULT '',
    `created_at`        DATETIME(3)     NOT NULL,
    `updated_at`        DATETIME(3)     NOT NULL,
    `decided_at`        DATETIME(3)     NULL DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_quota_requests_pending` (`target_user_id`, `pending_key`),
    KEY `idx_quota_requests_target_month` (`target_user_id`, `month`),
    KEY `idx_quota_requests_routed_group` (`routed_group_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;
