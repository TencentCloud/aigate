-- ---------------------------------------------------------------------------
-- 用户登录标识与显示名（User Login Identifier & Display Name）增量 DDL：
-- users 增加 display_name 列，并增加活跃普通用户小写用户名的唯一生成列，
-- 使用户名可以作为登录标识；项目行、空用户名与软删行不参与唯一约束。
--
-- 升级脚本：仅适用于已部署、尚未包含 display_name 与 active_username_key 的实例；
-- 全新安装请只导入 sql/init.sql（它已包含全部结构与数据）。
-- 执行方式：mysql -u... -p <db> < sql/20261225-user-profile.sql
-- 幂等性：MySQL 8 不支持 ADD COLUMN IF NOT EXISTS；重复执行会因列或索引已存在而报错。
-- 若存量库存在重名活跃用户，需先人工合并/改名后再执行本脚本。
-- ---------------------------------------------------------------------------

ALTER TABLE `users`
    ADD COLUMN `display_name` VARCHAR(128) NOT NULL DEFAULT '' AFTER `username`,
    ADD COLUMN `active_username_key` VARCHAR(128)
        GENERATED ALWAYS AS (CASE WHEN `type` = 'user' AND `deleted_at` = '1970-01-01 00:00:00.000' AND `username` <> '' THEN LOWER(`username`) ELSE NULL END) STORED,
    ADD UNIQUE KEY `uk_users_active_username` (`active_username_key`);
