-- ---------------------------------------------------------------------------
-- 用户访问 Token 自助管理：移除 `api_token_prefix` 列，把 `api_token_hash` 上的唯一索引改为普通索引。
--
-- 升级脚本：仅适用于已部署且 `users` 表仍保留 `api_token_prefix` 列、
-- `uk_users_api_token_hash` 唯一索引的实例；全新安装只导入 sql/init.sql
-- （已包含变更后的列与索引），不要跑本文件。
-- 执行方式：mysql -u... -p dbname < sql/20261225-user-access-token.sql
--
-- 幂等性：MySQL 8 不支持 `DROP COLUMN IF EXISTS` / `DROP INDEX IF EXISTS`，本文件**不可重复执行**——
-- 重复执行会以 "Can't DROP ... check that column/key exists" 失败；这是刻意的，避免静默跳过漏建。
--
-- 唯一索引改为普通索引的原因：未生成访问 Token 的用户 `api_token_hash` 为空串，
-- 唯一索引会让多个无 Token 用户相互冲突。列类型与排序规则保持不变。
-- ---------------------------------------------------------------------------

ALTER TABLE `users`
    DROP INDEX `uk_users_api_token_hash`,
    ADD KEY `idx_users_api_token_hash` (`api_token_hash`),
    DROP COLUMN `api_token_prefix`;
