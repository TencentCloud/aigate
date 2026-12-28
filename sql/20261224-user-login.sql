-- ---------------------------------------------------------------------------
-- 用户登录（User Login）增量 DDL：users 增加 email / password_hash 列与邮箱唯一键，
-- 并新建登录会话表 user_sessions。
--
-- 升级脚本：仅适用于 20261224 之前创建、尚未包含这些结构的实例；
-- 全新安装请只导入 sql/init.sql（它已包含全部结构与数据）。
-- 执行方式：mysql -u... -p <db> < sql/20261224-user-login.sql
-- 幂等性：user_sessions 使用 CREATE TABLE IF NOT EXISTS，可重复执行；
-- 但 users 的 ALTER TABLE ADD COLUMN / ADD UNIQUE KEY 不可重复执行，重复执行会因
-- 列或索引已存在而报错。该脚本只执行一次。
-- 发布顺序：先执行本脚本，再升级二进制；旧二进制不读写这些列与表，兼容。
-- ---------------------------------------------------------------------------

ALTER TABLE `users`
    ADD COLUMN `email`         VARCHAR(255) NULL     DEFAULT NULL,
    ADD COLUMN `password_hash` VARCHAR(255) NOT NULL DEFAULT '',
    ADD UNIQUE KEY `uk_users_email` (`email`, `deleted_at`);

-- 登录会话：只存会话 token 的 SHA-256 哈希；csrf_token 明文入库供回显校验。
CREATE TABLE IF NOT EXISTS `user_sessions` (
    `id`         BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `user_id`    BIGINT UNSIGNED NOT NULL,
    `token_hash` CHAR(64)        NOT NULL,
    `csrf_token` VARCHAR(64)     NOT NULL DEFAULT '',
    `expires_at` DATETIME(3)     NOT NULL,
    `created_at` DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_user_sessions_token_hash` (`token_hash`),
    KEY `idx_user_sessions_user_id` (`user_id`),
    KEY `idx_user_sessions_expires_at` (`expires_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;