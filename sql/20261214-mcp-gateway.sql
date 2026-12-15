-- Tencent Cloud AIGate 增量 DDL：MCP 网关 M1 的三张表。
-- 仅用于【升级已存在的数据库】，全新安装请只导入 sql/init.sql（它已包含全部表）。
--
-- 执行方式：mysql -u... -p dbname < sql/20261214-mcp-gateway.sql
-- 幂等性：本文件只含 CREATE TABLE IF NOT EXISTS，**可以重复执行**，与其余四个增量脚本不同。

-- MCP servers: Prefix is the tool-name prefix (Alias, else Name) and carries the unique
-- constraint; Alias cannot carry it because an empty string is a real value in both MySQL and SQLite.
-- custom_headers/tool_allowlist/tool_denylist are JSON strings; credential_id references credentials.id.
CREATE TABLE IF NOT EXISTS `mcp_servers` (
    `id`              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `name`            VARCHAR(128)    NOT NULL DEFAULT '',
    `alias`           VARCHAR(128)    NOT NULL DEFAULT '',
    `prefix`          VARCHAR(128)    NOT NULL DEFAULT '',
    `description`     VARCHAR(1024)   NOT NULL DEFAULT '',
    `transport`       VARCHAR(16)     NOT NULL DEFAULT 'http',
    `url`             VARCHAR(512)    NOT NULL DEFAULT '',
    `auth_mode`       VARCHAR(32)     NOT NULL DEFAULT 'none',
    `credential_id`   BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `custom_headers`  TEXT            NOT NULL,
    `tool_allowlist`  TEXT            NOT NULL,
    `tool_denylist`   TEXT            NOT NULL,
    `timeout_seconds` INT             NOT NULL DEFAULT 60,
    `enabled`         TINYINT(1)      NOT NULL DEFAULT 1,
    `created_at`      DATETIME(3)     NOT NULL,
    `updated_at`      DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_mcp_servers_name` (`name`),
    UNIQUE KEY `uk_mcp_servers_prefix` (`prefix`),
    KEY `idx_mcp_servers_credential_id` (`credential_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Per-key MCP server grants: allowed_tools is a JSON array, empty means all tools of that server.
CREATE TABLE IF NOT EXISTS `api_key_mcp_servers` (
    `id`            BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `api_key_id`    BIGINT UNSIGNED NOT NULL,
    `mcp_server_id` BIGINT UNSIGNED NOT NULL,
    `allowed_tools` TEXT            NOT NULL,
    `created_at`    DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_api_key_mcp_server` (`api_key_id`, `mcp_server_id`),
    KEY `idx_api_key_mcp_servers_mcp_server_id` (`mcp_server_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Append-only MCP tool call audit rows; pruned by created_at (retention days).
CREATE TABLE IF NOT EXISTS `mcp_tool_calls` (
    `id`                   BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `request_id`           VARCHAR(64)     NOT NULL DEFAULT '',
    `session_id`           VARCHAR(128)    NOT NULL DEFAULT '',
    `api_key_id`           BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `user_id`              BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `group_id`             BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `mcp_server_id`        BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `mcp_server_name`      VARCHAR(128)    NOT NULL DEFAULT '',
    `tool_name`            VARCHAR(191)    NOT NULL DEFAULT '',
    `namespaced_tool_name` VARCHAR(255)    NOT NULL DEFAULT '',
    `arguments_bytes`      INT             NOT NULL DEFAULT 0,
    `result_bytes`         INT             NOT NULL DEFAULT 0,
    `is_error`             TINYINT(1)      NOT NULL DEFAULT 0,
    `error_kind`           VARCHAR(32)     NOT NULL DEFAULT '',
    `latency_ms`           INT             NOT NULL DEFAULT 0,
    `cost_micros`          BIGINT          NOT NULL DEFAULT 0,
    `created_at`           DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    KEY `idx_mcp_tool_calls_request_id` (`request_id`),
    KEY `idx_mcp_tool_calls_api_key_id` (`api_key_id`),
    KEY `idx_mcp_tool_calls_user_id` (`user_id`),
    KEY `idx_mcp_tool_calls_group_id` (`group_id`),
    KEY `idx_mcp_tool_calls_mcp_server_id` (`mcp_server_id`),
    KEY `idx_mcp_tool_calls_created_at` (`created_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;
