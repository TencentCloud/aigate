-- ---------------------------------------------------------------------------
-- 下游模型全局别名：ai_model.aliases
-- （JSON 字符串数组；空串或 "[]" 表示未配置，与规范名共用命名空间）。
--
-- 仅用于升级已存在的数据库，全新安装请只导入 sql/init.sql（它已包含该列）。
-- 执行方式：mysql -u... -p dbname < sql/20261223-service-model-alias.sql
-- 幂等性：不可重复执行——MySQL 8 不支持 ADD COLUMN IF NOT EXISTS，重复执行会以
--         "Duplicate column name" 失败（刻意如此，避免静默跳过漏建）。
--
-- aliases 以 TEXT NOT NULL 落库（MySQL 8 的 TEXT 不能有普通字面量默认值）；
-- 存量行自动填 ''（升级后行为与未配置别名完全一致）。
-- ---------------------------------------------------------------------------

ALTER TABLE `ai_model`
    ADD COLUMN `aliases` TEXT NOT NULL
    AFTER `description`;
