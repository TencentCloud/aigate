-- Tencent Cloud AIGate 增量 DDL：用量页轮次明细（明细行 turn_key / turn_source / turn_id / request_id 字段 + 两个索引）。
-- 仅用于【升级已存在的数据库】，全新安装请只导入 sql/init.sql（它已包含全部列与索引）。
--
-- 执行方式：mysql -u... -p dbname < sql/20261225-usage-turns.sql
-- 幂等性：MySQL 8 不支持 ADD COLUMN IF NOT EXISTS，本文件**不可重复执行**，
--         重复执行会以 "Duplicate column name" 或 "Duplicate key name" 失败——这是刻意的，避免静默跳过漏建。
-- 发布顺序：先执行本脚本，再升级二进制；旧二进制兼容带默认值的新增列。

-- ---------------------------------------------------------------------------
-- 用量明细：记录轮次分组与请求日志关联，列顺序与 sql/init.sql 一致（agent 之后）
-- ---------------------------------------------------------------------------
ALTER TABLE `llm_usage_logs`
    ADD COLUMN `turn_key` VARCHAR(64) NOT NULL DEFAULT ''
        COMMENT 'turn grouping key (64-hex); empty for legacy rows'
        AFTER `agent`,
    ADD COLUMN `turn_source` VARCHAR(16) NOT NULL DEFAULT ''
        COMMENT 'turn source: header / inferred; empty means single'
        AFTER `turn_key`,
    ADD COLUMN `turn_id` VARCHAR(191) NOT NULL DEFAULT ''
        COMMENT 'raw X-Conversation-Request-ID (only set for header source)'
        AFTER `turn_source`,
    ADD COLUMN `request_id` VARCHAR(64) NOT NULL DEFAULT ''
        COMMENT 'request log row ID (X-AIGate-Request-Id); only set when requestlog captures'
        AFTER `turn_id`,
    ADD KEY `idx_llm_usage_logs_turn_key` (`turn_key`),
    ADD KEY `idx_llm_usage_logs_request_id` (`request_id`);
