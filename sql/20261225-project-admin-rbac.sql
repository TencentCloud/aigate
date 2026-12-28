-- ---------------------------------------------------------------------------
-- 项目管理员 RBAC（ProjectAdmin）：新增项目管理员绑定表 `user_project_admins`。
--
-- 升级脚本：仅适用于升级已存在且尚未包含该表的数据库（由旧版 sql/init.sql
-- 安装的库）；全新安装只导入 sql/init.sql（已包含全部列与索引），不要跑本脚本。
-- 执行方式：mysql -u... -p dbname < sql/20261225-project-admin-rbac.sql
--
-- 幂等性：CREATE TABLE IF NOT EXISTS 可安全重复执行。
-- 发布顺序：先执行本脚本，再升级二进制；旧二进制会忽略新增表。
-- ---------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS `user_project_admins` (
    `id`         BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `user_id`    BIGINT UNSIGNED NOT NULL,
    `project_id` BIGINT UNSIGNED NOT NULL,
    `created_at` DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_user_project_admins` (`user_id`, `project_id`),
    KEY `idx_user_project_admins_user_id` (`user_id`),
    KEY `idx_user_project_admins_project_id` (`project_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;
