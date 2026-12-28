-- Tencent Cloud AIGate 增量 DDL：原始 User-Agent 观察列表 agent_ua_samples。
-- 仅用于升级已存在的数据库；全新安装请导入 sql/init.sql。
-- 执行：mysql -u... -p <db> < sql/20261225-agent-ua-samples.sql
-- 幂等性：CREATE TABLE IF NOT EXISTS，可重复执行。
-- user_agent 使用 utf8mb4_bin，保证按字节精确、大小写敏感去重（与 SQLite 的 BINARY 唯一索引一致）。
CREATE TABLE IF NOT EXISTS `agent_ua_samples` (
    `id`             BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `user_agent`     VARCHAR(512) COLLATE utf8mb4_bin NOT NULL,
    `request_count`  BIGINT          NOT NULL DEFAULT 0,
    `first_seen_at`  DATETIME(3)     NOT NULL,
    `last_seen_at`   DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_agent_ua_samples_user_agent` (`user_agent`),
    KEY `idx_agent_ua_samples_last_seen_at` (`last_seen_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;
