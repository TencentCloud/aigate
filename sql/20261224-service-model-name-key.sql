-- ---------------------------------------------------------------------------
-- 活跃下游服务模型 name_key 数据库级唯一约束。
--
-- `ai_model` 增加生成列 `active_name_key`：仅活跃的 down 行（model_type = 'down'
-- 且未软删）取 `name_key`，up 行与软删行取 NULL；再对该列建立唯一索引
-- `uk_ai_model_active_name_key`。NULL 不参与唯一冲突，因此 up 行的空 name_key
-- 与软删行不会互相阻塞，软删后同名可重新创建。
--
-- 升级脚本：仅适用于升级已存在且尚未包含该列/索引的数据库（由旧版 sql/init.sql
-- 安装的库）；全新安装只导入 sql/init.sql（已包含），不要跑本文件。
-- 执行方式：mysql -u... -p dbname < sql/20261224-service-model-name-key.sql
--
-- 幂等性：不可重复执行（MySQL 8 不支持 ADD COLUMN IF NOT EXISTS），重复执行会以
-- "Duplicate column name" 或 "Duplicate key name" 失败（刻意如此，避免静默跳过漏建）。
--
-- 存量重复数据预检（建议升级前先执行）：
--   SELECT `name_key`, COUNT(*) AS `n`, GROUP_CONCAT(`id` ORDER BY `id`) AS `ids`
--   FROM `ai_model`
--   WHERE `model_type` = 'down' AND `deleted_at` = '1970-01-01 00:00:00.000'
--   GROUP BY `name_key`
--   HAVING `n` > 1;
-- 若查出重复：先人工处理（每个 name_key 只保留一条活跃行，其余改名或软删，并迁移其
-- 路由边 ai_model_targets.router_id、密钥绑定 api_key_service_models.model_id、
-- 密钥级限流 api_key_model_rate_limits.model_id 与 scope=model 的护栏绑定），
-- 再执行本脚本。存在重复时单条 ALTER TABLE 会整体失败回滚，不会留下半迁移 schema。
--
-- MySQL 的 DATETIME 按值比较，以上哨兵值即「未软删」的唯一口径（与 GORM 软删除一致）；
-- 生成列表达式与 sql/init.sql 保持一致。
-- ---------------------------------------------------------------------------

ALTER TABLE `ai_model`
    ADD COLUMN `active_name_key` VARCHAR(191)
        GENERATED ALWAYS AS (CASE WHEN `model_type` = 'down' AND `deleted_at` = '1970-01-01 00:00:00.000' THEN `name_key` ELSE NULL END) STORED
        AFTER `name_key`,
    ADD UNIQUE KEY `uk_ai_model_active_name_key` (`active_name_key`);
