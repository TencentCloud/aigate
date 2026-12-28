-- Tencent Cloud AIGate 增量 DDL：Agent 网关的三张表（agents、api_key_agents、agent_calls）。
-- 仅用于【升级已存在的数据库】，全新安装请只导入 sql/init.sql（它已包含全部表）。
--
-- 执行方式：mysql -u... -p dbname < sql/20261223-agent-gateway.sql
-- 幂等性：本文件仅包含 CREATE TABLE IF NOT EXISTS，可安全重复执行。
-- 发布顺序：先执行本脚本，再升级二进制；旧二进制不读写这些表，兼容。

-- Agent 网关：上游 A2A Agent 登记项（软删除）。card_json 保存上游卡片原始快照，
-- jsonrpc_url/protocol_version 为登记或刷新时算出的运行时视图。
CREATE TABLE IF NOT EXISTS `agents` (
    `id`               BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `name`             VARCHAR(64)     NOT NULL DEFAULT '',
    `description`      VARCHAR(1024)   NOT NULL DEFAULT '',
    `card_url`         VARCHAR(512)    NOT NULL DEFAULT '',
    `card_json`        MEDIUMTEXT      NOT NULL,
    `card_fetched_at`  DATETIME(3)     NOT NULL,
    `jsonrpc_url`      VARCHAR(512)    NOT NULL DEFAULT '',
    `protocol_version` VARCHAR(64)     NOT NULL DEFAULT '',
    `auth_mode`        VARCHAR(32)     NOT NULL DEFAULT 'none',
    `credential_id`    BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `timeout_seconds`  INT             NOT NULL DEFAULT 60,
    `enabled`          TINYINT(1)      NOT NULL DEFAULT 1,
    `deleted_at`       DATETIME(3)     NOT NULL DEFAULT '1970-01-01 00:00:00.000',
    `created_at`       DATETIME(3)     NOT NULL,
    `updated_at`       DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_agents_name` (`name`, `deleted_at`),
    KEY `idx_agents_credential_id` (`credential_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- 密钥级 Agent 授权（软删除），与 api_key_mcp_servers 同构。
CREATE TABLE IF NOT EXISTS `api_key_agents` (
    `id`         BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `api_key_id` BIGINT UNSIGNED NOT NULL,
    `agent_id`   BIGINT UNSIGNED NOT NULL,
    `deleted_at` DATETIME(3)     NOT NULL DEFAULT '1970-01-01 00:00:00.000',
    `created_at` DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_api_key_agent` (`api_key_id`, `agent_id`, `deleted_at`),
    KEY `idx_api_key_agents_agent_id` (`agent_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- 仅追加的 Agent 调用审计行，按 created_at 保留期清理（不加 deleted_at）。
CREATE TABLE IF NOT EXISTS `agent_calls` (
    `id`          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `request_id`  VARCHAR(64)     NOT NULL DEFAULT '',
    `api_key_id`  BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `user_id`     BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `group_id`    BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `agent_id`    BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `agent_name`  VARCHAR(128)    NOT NULL DEFAULT '',
    `method`      VARCHAR(64)     NOT NULL DEFAULT '',
    `is_error`    TINYINT(1)      NOT NULL DEFAULT 0,
    `status_code` INT             NOT NULL DEFAULT 0,
    `error_kind`  VARCHAR(32)     NOT NULL DEFAULT '',
    `latency_ms`  INT             NOT NULL DEFAULT 0,
    `created_at`  DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    KEY `idx_agent_calls_request_id` (`request_id`),
    KEY `idx_agent_calls_api_key_id` (`api_key_id`),
    KEY `idx_agent_calls_user_id` (`user_id`),
    KEY `idx_agent_calls_group_id` (`group_id`),
    KEY `idx_agent_calls_agent_id` (`agent_id`),
    KEY `idx_agent_calls_created_at` (`created_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;
