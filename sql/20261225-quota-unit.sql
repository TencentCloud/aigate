-- ---------------------------------------------------------------------------
-- 全局预算计量单位（Quota Unit）：`settings` 增加 `quota_unit` 列。
--
-- 升级脚本：仅适用于已部署且尚未包含 quota_unit 列的实例（由旧版 sql/init.sql
-- 安装的库）；全新安装只导入 sql/init.sql（已包含全部列与索引），不要跑本脚本。
-- 执行方式：mysql -u... -p dbname < sql/20261225-quota-unit.sql
--
-- 幂等性：MySQL 8 不支持 `ADD COLUMN IF NOT EXISTS`，本文件**不可重复执行**——
-- 重复执行会以 "Duplicate column name" 失败；这是刻意的，避免静默跳过漏建。
--
-- 约定：
--   * 列默认空串表示「升级后首次启动前尚未解析」；启动时由程序扫描存量预算规则，
--     解析为 token 或 cost 并写回；存在混合单位时拒绝启动并提示冲突字段。
--   * 位置与 sql/init.sql 一致（`global_token_quota_rules` 之后）。
-- ---------------------------------------------------------------------------

ALTER TABLE `settings`
    ADD COLUMN `quota_unit` VARCHAR(8) NOT NULL DEFAULT '' AFTER `global_token_quota_rules`;