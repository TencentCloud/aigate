-- ---------------------------------------------------------------------------
-- 用户分组树状层级（Group Hierarchy）：`user_groups` 增加 `parent_group_id`
-- 与父节点反查索引 `idx_user_groups_parent_group_id`。
--
-- 升级脚本：仅适用于已部署且尚未加列的实例（即由未包含分组层级的 sql/init.sql
-- 安装的库）；全新安装只导入 sql/init.sql（已包含全部列与索引），不要跑本文件。
-- 执行方式：mysql -u... -p dbname < sql/20261224-group-hierarchy.sql
--
-- 幂等性：MySQL 8 不支持 `ADD COLUMN IF NOT EXISTS`，本文件**不可重复执行**——
-- 重复执行会以 "Duplicate column name" 或 "Duplicate key name" 失败；这是刻意的，
-- 避免静默跳过漏建。
--
-- 约定：
--   * `parent_group_id = 0` 表示根分组；树为邻接表，写校验由应用层保证无环。
--   * 位置与 sql/init.sql 一致（`name` 之后）。
-- ---------------------------------------------------------------------------

ALTER TABLE `user_groups`
    ADD COLUMN `parent_group_id` BIGINT UNSIGNED NOT NULL DEFAULT 0 AFTER `name`,
    ADD KEY `idx_user_groups_parent_group_id` (`parent_group_id`);
