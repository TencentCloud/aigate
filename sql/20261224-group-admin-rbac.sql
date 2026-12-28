-- ---------------------------------------------------------------------------
-- 部门管理员 RBAC（GroupAdmin）：新增部门管理员绑定表 `user_group_admins`，
-- 并为 `users` / `user_groups` 增加模型范围与配额/限流上限列。
--
-- 升级脚本：仅适用于升级已存在且尚未包含这些列/表的数据库（由旧版 sql/init.sql
-- 安装的库）；全新安装只导入 sql/init.sql（已包含全部列与索引），不要跑本脚本。
-- 执行方式：mysql -u... -p dbname < sql/20261224-group-admin-rbac.sql
--
-- 幂等性：MySQL 8 不支持 `ADD COLUMN IF NOT EXISTS`，本文件的 ALTER TABLE 部分
-- **不可重复执行**——重复执行会以 "Duplicate column name" 失败，这是刻意的，
-- 避免静默跳过漏建；CREATE TABLE IF NOT EXISTS 部分可安全重复执行。
-- 发布顺序：先执行本脚本，再升级二进制；旧二进制会忽略新增列与表。
-- 存量行的新增文本列按类型隐式默认值填充为空串，整型上限列填充为 0。
-- ---------------------------------------------------------------------------

ALTER TABLE `users`
    ADD COLUMN `allowed_model_ids` TEXT NOT NULL AFTER `max_parallel_requests`;

ALTER TABLE `user_groups`
    ADD COLUMN `allowed_model_ids` TEXT NOT NULL AFTER `max_parallel_requests`,
    ADD COLUMN `allowed_model_ids_cap` TEXT NOT NULL AFTER `allowed_model_ids`,
    ADD COLUMN `member_token_quota_cap` TEXT NOT NULL AFTER `allowed_model_ids_cap`,
    ADD COLUMN `shared_token_quota_cap` TEXT NOT NULL AFTER `member_token_quota_cap`,
    ADD COLUMN `rpm_limit_cap` INT NOT NULL DEFAULT 0 AFTER `shared_token_quota_cap`,
    ADD COLUMN `tpm_limit_cap` INT NOT NULL DEFAULT 0 AFTER `rpm_limit_cap`,
    ADD COLUMN `max_parallel_requests_cap` INT NOT NULL DEFAULT 0 AFTER `tpm_limit_cap`;

CREATE TABLE IF NOT EXISTS `user_group_admins` (
    `id`         BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `user_id`    BIGINT UNSIGNED NOT NULL,
    `group_id`   BIGINT UNSIGNED NOT NULL,
    `created_at` DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_user_group_admins` (`user_id`, `group_id`),
    KEY `idx_user_group_admins_user_id` (`user_id`),
    KEY `idx_user_group_admins_group_id` (`group_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;
