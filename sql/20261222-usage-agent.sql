-- Tencent Cloud AIGate 增量 DDL：用量按客户端 Agent 维度聚合（明细行 agent 字段 + daily_usage_agents 派生表）。
-- 仅用于【升级已存在的数据库】，全新安装请只导入 sql/init.sql（它已包含全部列与新表）。
--
-- 执行方式：mysql -u... -p dbname < sql/20261222-usage-agent.sql
-- 幂等性：MySQL 8 不支持 ADD COLUMN IF NOT EXISTS，本文件**不可重复执行**，
--         重复执行会以 "Duplicate column name" 失败——这是刻意的，避免静默跳过漏建。
-- 本文件包含两部分：
--   1) llm_usage_logs 增加 agent 列（一次性执行，不可重复）；
--   2) daily_usage_agents 派生表及其索引的 CREATE TABLE IF NOT EXISTS（可安全重复执行）。
-- 发布顺序：先执行本脚本，再升级二进制；旧二进制兼容带默认值的新增列。

-- ---------------------------------------------------------------------------
-- 1) 用量明细：记录从 User-Agent 解析出的客户端 Agent
-- ---------------------------------------------------------------------------
ALTER TABLE `llm_usage_logs`
    ADD COLUMN `agent` VARCHAR(64) NOT NULL DEFAULT ''
        COMMENT 'client agent parsed from the request User-Agent; empty when unrecognized'
        AFTER `endpoint`;

-- ---------------------------------------------------------------------------
-- 2) 按 Agent 聚合的派生日表（仅记录计入配额的用量；明细表仍是权威账本）
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS `daily_usage_agents` (
    `id`                        BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `date`                      DATETIME(3)     NOT NULL,
    `agent`                     VARCHAR(64)     NOT NULL DEFAULT '',
    `endpoint`                  VARCHAR(64)     NOT NULL DEFAULT '',
    `request_count`             BIGINT          NOT NULL DEFAULT 0,
    `success_count`             BIGINT          NOT NULL DEFAULT 0,
    `failure_count`             BIGINT          NOT NULL DEFAULT 0,
    `prompt_tokens`             BIGINT          NOT NULL DEFAULT 0,
    `completion_tokens`         BIGINT          NOT NULL DEFAULT 0,
    `total_tokens`              BIGINT          NOT NULL DEFAULT 0,
    `prompt_cache_read_tokens`  BIGINT          NOT NULL DEFAULT 0,
    `prompt_cache_write_tokens` BIGINT          NOT NULL DEFAULT 0,
    `latency_sum_ms`            BIGINT          NOT NULL DEFAULT 0,
    `timed_requests`            BIGINT          NOT NULL DEFAULT 0,
    `cost_platform_nanos`       BIGINT          NOT NULL DEFAULT 0,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_daily_usage_agents` (`date`, `agent`, `endpoint`),
    KEY `idx_daily_usage_agents_agent_date` (`agent`, `date`),
    KEY `idx_daily_usage_agents_date` (`date`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;