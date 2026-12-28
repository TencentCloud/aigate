-- Tencent Cloud AIGate 增量 DDL：Agent 系统提示词策略表（agent_context_policies）。
-- 仅用于【升级已存在的数据库】，全新安装请只导入 sql/init.sql（它已包含全部表）。
--
-- 执行方式：mysql -u... -p <db> < sql/20261224-agent-context-prompts.sql
-- 幂等性：本文件仅包含 CREATE TABLE IF NOT EXISTS，可安全重复执行。
-- 发布顺序：先执行本脚本，再升级二进制；旧二进制不读写该表，兼容。
--
-- agent 为 User-Agent 归一化后的 Agent 名，空串表示全局默认策略；活动行唯一。
-- config 为 JSON 文本，形状由调用方解释；唯一键包含软删哨兵 deleted_at，
-- 因此软删后可重新创建同名策略。

CREATE TABLE IF NOT EXISTS `agent_context_policies` (
    `id`         BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `agent`      VARCHAR(64)     NOT NULL DEFAULT '',
    `enabled`    TINYINT(1)      NOT NULL DEFAULT 1,
    `config`     TEXT            NOT NULL,
    `deleted_at` DATETIME(3)     NOT NULL DEFAULT '1970-01-01 00:00:00.000',
    `created_at` DATETIME(3)     NOT NULL,
    `updated_at` DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_agent_context_policies_agent` (`agent`, `deleted_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;
