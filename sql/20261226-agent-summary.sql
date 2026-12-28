-- ---------------------------------------------------------------------------
-- Agent Summary 探测健康缓存与调用汇总索引增量 DDL：
-- agents 增加最近一次探测缓存五列（last_probe_at / last_probe_ok /
-- last_probe_latency_ms / last_probe_skill_count / last_probe_error_kind），
-- agent_calls 增加 (agent_id, created_at) 组合索引用于按 Agent 汇总调用。
--
-- 升级脚本：仅适用于已部署、尚未包含上述列与索引的 MySQL 实例；
-- 全新安装请只导入 sql/init.sql（它已包含全部结构与索引）。
-- 执行方式：mysql -u... -p <db> < sql/20261226-agent-summary.sql
-- 幂等性：非幂等。MySQL 8 的 ADD COLUMN / ADD INDEX 没有 ADD IF NOT EXISTS；
-- 重复执行会因列或索引已存在而报错。
-- ---------------------------------------------------------------------------

ALTER TABLE `agents`
    ADD COLUMN `last_probe_at` DATETIME(3) NULL DEFAULT NULL AFTER `enabled`,
    ADD COLUMN `last_probe_ok` TINYINT(1) NOT NULL DEFAULT 0 AFTER `last_probe_at`,
    ADD COLUMN `last_probe_latency_ms` BIGINT NOT NULL DEFAULT 0 AFTER `last_probe_ok`,
    ADD COLUMN `last_probe_skill_count` INT NOT NULL DEFAULT 0 AFTER `last_probe_latency_ms`,
    ADD COLUMN `last_probe_error_kind` VARCHAR(32) NOT NULL DEFAULT '' AFTER `last_probe_skill_count`;
ALTER TABLE `agent_calls`
    ADD INDEX `idx_agent_calls_agent_created_at` (`agent_id`, `created_at`);
