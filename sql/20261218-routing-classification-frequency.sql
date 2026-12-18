-- ---------------------------------------------------------------------------
-- 下游模型路由分类频率：ai_model.classification_frequency
-- （路由策略的判定频率：every_request | per_message | per_session）。
--
-- 仅用于升级已存在的数据库，全新安装请只导入 sql/init.sql（它已包含该列与索引）。
-- 执行方式：mysql -u... -p dbname < sql/20261218-routing-classification-frequency.sql
-- 幂等性：不可重复执行——MySQL 8 不支持 ADD COLUMN IF NOT EXISTS，重复执行会以
--         "Duplicate column name" 失败（刻意如此，避免静默跳过漏建）。
--
-- classification_frequency 以 VARCHAR(16) NOT NULL DEFAULT 'every_request' 落库；
-- 存量行自动取默认值 every_request（升级后行为与升级前完全一致）。
-- ---------------------------------------------------------------------------

ALTER TABLE `ai_model`
    ADD COLUMN `classification_frequency` VARCHAR(16) NOT NULL DEFAULT 'every_request'
    COMMENT 'routing decision frequency: every_request | per_message | per_session'
    AFTER `routing_strategy_args`;
