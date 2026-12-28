-- Tencent Cloud AIGate 增量 DDL：settings.agent_ua_rules（User-Agent 规范化规则 JSON）。
-- 仅用于升级已存在的数据库；全新安装请导入 sql/init.sql。
-- 执行：mysql -u... -p <db> < sql/20261225-agent-ua-rules.sql
-- 幂等性：不可重复执行（重复会以 Duplicate column name 失败，为刻意行为）。
-- 发布顺序：先执行本脚本，再升级二进制。
ALTER TABLE `settings`
  ADD COLUMN `agent_ua_rules` TEXT NOT NULL DEFAULT ('') AFTER `platform_currency`;
