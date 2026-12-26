-- LLM Gateway schema (full table creation for the MySQL production environment)
-- Convention: one-to-one with the GORM models; keep the two in sync (see internal/model/*.go).
-- Migration strategy: this file is the single source of truth for a fresh install; apply schema changes by editing it directly.
-- If an already-deployed instance needs an in-place upgrade, add an incremental sql/YYYYMMDD-<slug>.sql (year-first date prefix, e.g. sql/20261002-add-foo.sql).
-- Note: the SQLite local-development path creates tables via GORM AutoMigrate and does not use this file.

CREATE TABLE IF NOT EXISTS `users` (
    `id`           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `username`         VARCHAR(128)    NOT NULL DEFAULT '',
    `display_name`     VARCHAR(128)    NOT NULL DEFAULT '',
    -- type: user | project (tenant hierarchy)
    `type`             VARCHAR(16)     NOT NULL DEFAULT 'user',
    `role`             VARCHAR(16)     NOT NULL DEFAULT 'user',
    `group_id`         BIGINT UNSIGNED NOT NULL DEFAULT 0,
    -- token_quota_rules: per-user period quota JSON ('' = not configured)
    `token_quota_rules` TEXT           NOT NULL,
    -- rpm_limit / tpm_limit / max_parallel_requests: per-user rate and concurrency caps; 0 = unlimited
    `rpm_limit`            INT         NOT NULL DEFAULT 0,
    `tpm_limit`            INT         NOT NULL DEFAULT 0,
    `max_parallel_requests` INT        NOT NULL DEFAULT 0,
    -- allowed_model_ids: per-member allowed downstream service model IDs (JSON array; '' = no extra restriction)
    `allowed_model_ids`    TEXT        NOT NULL,
    `api_token_hash`   VARCHAR(64)     NOT NULL DEFAULT '',
    -- email: login identifier (unique across active users; NULL = not configured)
    `email`            VARCHAR(255)    NULL     DEFAULT NULL,
    `password_hash`    VARCHAR(255)    NOT NULL DEFAULT '',
    `enabled`          TINYINT(1)      NOT NULL DEFAULT 1,
    `deleted_at`       DATETIME(3)     NOT NULL DEFAULT '1970-01-01 00:00:00.000',
    -- active_username_key: active non-project users carry the lowercased username, all other rows NULL;
    -- uniqueness of username is enforced by its unique index below.
    `active_username_key` VARCHAR(128)
        GENERATED ALWAYS AS (CASE WHEN `type` = 'user' AND `deleted_at` = '1970-01-01 00:00:00.000' AND `username` <> '' THEN LOWER(`username`) ELSE NULL END) STORED,
    `created_at`       DATETIME(3)     NOT NULL,
    `updated_at`       DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    KEY `idx_users_api_token_hash` (`api_token_hash`),
    UNIQUE KEY `uk_users_email` (`email`, `deleted_at`),
    UNIQUE KEY `uk_users_active_username` (`active_username_key`),
    KEY `idx_users_group_id` (`group_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Login sessions: only the SHA-256 hash of the session token is stored;
-- csrf_token is echoed back to the browser for CSRF validation.
CREATE TABLE IF NOT EXISTS `user_sessions` (
    `id`         BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `user_id`    BIGINT UNSIGNED NOT NULL,
    `token_hash` CHAR(64)        NOT NULL,
    `csrf_token` VARCHAR(64)     NOT NULL DEFAULT '',
    `expires_at` DATETIME(3)     NOT NULL,
    `created_at` DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_user_sessions_token_hash` (`token_hash`),
    KEY `idx_user_sessions_user_id` (`user_id`),
    KEY `idx_user_sessions_expires_at` (`expires_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- AI models: one table for upstream models (model_type = 'up') and downstream model
-- services (model_type = 'down'); a row is exactly one kind. Upstream-only columns are
-- zero on down rows and downstream-only columns are zero on up rows.
-- NOTE: the protocol column is `protocol_type` (a JSON array of protocol ids, e.g.
-- ["openai-completions"]) -- NOT model_type, which is the up/down discriminator. Down rows
-- must have protocol_type = '' (no default is applied on the down path), which is how
-- recursive routing tells a down node apart.
CREATE TABLE IF NOT EXISTS `ai_model` (
    `id`                  BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `model_type`          VARCHAR(8)      NOT NULL DEFAULT '',
    `model_id`            VARCHAR(191)    NOT NULL DEFAULT '',
    `model_name`          VARCHAR(191)    NOT NULL DEFAULT '',
    `provider`            VARCHAR(64)     NOT NULL DEFAULT '',
    `url`                 VARCHAR(512)    NOT NULL DEFAULT '',
    `credential_id`       BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `protocol_type`       TEXT            NOT NULL,
    `billing_mode`        VARCHAR(32)     NOT NULL DEFAULT 'per_token',
    `custom_http_headers` TEXT            NOT NULL,
    `quota_day`           BIGINT          NOT NULL DEFAULT -1,
    -- rpm_limit / tpm_limit: per-upstream requests/tokens per minute; 0 = unlimited
    `rpm_limit`           INT             NOT NULL DEFAULT 0,
    `tpm_limit`           INT             NOT NULL DEFAULT 0,
    `enabled`             TINYINT(1)      NOT NULL DEFAULT 1,
    -- currency: model pricing currency (ISO 4217); '' = not configured, no monetary accounting
    `currency`            VARCHAR(3)      NOT NULL DEFAULT '',
    -- enable_peak_pricing: switch peak/off-peak pricing on (rates live in ai_model_price_rates)
    `enable_peak_pricing` TINYINT(1)      NOT NULL DEFAULT 0,
    -- use_upstream_cost: trust usage.cost reported by the upstream when > 0
    `use_upstream_cost`   TINYINT(1)      NOT NULL DEFAULT 1,
    -- context_window: context window in tokens (display only); 0 = not configured
    `context_window`      BIGINT          NOT NULL DEFAULT 0,
    -- max_output_tokens: per-model output ceiling; min() with api_keys.max_tokens; 0 = not configured
    `max_output_tokens`   BIGINT          NOT NULL DEFAULT 0,
    -- supports_image: capability flag (display only, not enforced); 0 = not configured
    `supports_image`      TINYINT(1)      NOT NULL DEFAULT 0,
    -- effort_levels: accepted reasoning_effort ladder, comma separated; '' = not configured
    `effort_levels`       VARCHAR(128)    NOT NULL DEFAULT '',
    -- compat_options: per-model upstream compatibility options (JSON object); '' or '{}' = none
    `compat_options`      TEXT            NOT NULL,
    -- downstream-only columns (zero on up rows)
    -- name_key is the normalized match key; name is display only.
    -- Uniqueness for active down rows is enforced by the generated active_name_key column
    -- and its unique index; up rows and soft-deleted rows are NULL and never collide.
    `name`                VARCHAR(191)    NOT NULL DEFAULT '',
    `name_key`            VARCHAR(191)    NOT NULL DEFAULT '',
    -- active_name_key: active down rows carry name_key, all other rows NULL; unique below.
    -- Enforces one active service model per normalized name without a partial index.
    `active_name_key`     VARCHAR(191)
        GENERATED ALWAYS AS (CASE WHEN `model_type` = 'down' AND `deleted_at` = '1970-01-01 00:00:00.000' THEN `name_key` ELSE NULL END) STORED,
    `display_name`        VARCHAR(191)    NOT NULL DEFAULT '',
    `description`         VARCHAR(512)    NOT NULL DEFAULT '',
    `aliases`             TEXT            NOT NULL,
    `routing_strategy`    VARCHAR(32)     NOT NULL DEFAULT '',
    -- routing_strategy_args: strategy-private JSON; capability columns are display-only
    `routing_strategy_args` TEXT          NOT NULL,
    -- classification_frequency: routing decision frequency: every_request | per_message | per_session
    `classification_frequency` VARCHAR(16) NOT NULL DEFAULT 'every_request',
    -- auto_key: auto-maintained routing-instance ownership key; NULL for manual instances
    `auto_key`            CHAR(64)        NULL,
    `deleted_at`          DATETIME(3)     NOT NULL DEFAULT '1970-01-01 00:00:00.000',
    `created_at`          DATETIME(3)     NOT NULL,
    `updated_at`          DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_ai_model_auto_key` (`auto_key`, `deleted_at`),
    UNIQUE KEY `uk_ai_model_active_name_key` (`active_name_key`),
    KEY `idx_ai_model_credential_id` (`credential_id`),
    KEY `idx_ai_model_model_type` (`model_type`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `api_keys` (
    `id`           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `name`         VARCHAR(128)    NOT NULL DEFAULT '',
    `user_id`     BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `group_id`     BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `proxy_token_hash`   VARCHAR(64)     NOT NULL DEFAULT '',
    `proxy_token_prefix` VARCHAR(32)     NOT NULL DEFAULT '',
    `max_tokens`   BIGINT          NOT NULL DEFAULT 0,
    -- token_quota_rules: per-key period quota JSON ('' = unlimited); checked as the 4th quota level
    `token_quota_rules` TEXT       NOT NULL,
    `enabled`      TINYINT(1)      NOT NULL DEFAULT 1,
    `expires_at`   DATETIME(3)     NULL DEFAULT NULL,
    `expired_at`   DATETIME(3)     NULL DEFAULT NULL,
    -- rpm_limit / tpm_limit: per-key requests/tokens per minute; 0 = unlimited
    `rpm_limit`    INT             NOT NULL DEFAULT 0,
    `tpm_limit`    INT             NOT NULL DEFAULT 0,
    -- max_parallel_requests: per-key in-flight request cap; 0 = unlimited
    `max_parallel_requests` INT    NOT NULL DEFAULT 0,
    `deleted_at`   DATETIME(3)     NOT NULL DEFAULT '1970-01-01 00:00:00.000',
    `created_at`   DATETIME(3)     NOT NULL,
    `updated_at`   DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_api_keys_proxy_token_hash` (`proxy_token_hash`, `deleted_at`),
    KEY `idx_api_keys_user_id` (`user_id`),
    KEY `idx_api_keys_group_id` (`group_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `llm_usage_logs` (
    `id`                        BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    -- usage_id: accounting idempotency key (64-hex); NULL for legacy rows.
    `usage_id`                  VARCHAR(64)     NULL DEFAULT NULL,
    `api_key_id`                BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `user_id`                   BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `group_id`                  BIGINT UNSIGNED NOT NULL DEFAULT 0,
    -- provider_model_id: the upstream model that served the request (prices and cost key off it).
    `provider_model_id`         BIGINT UNSIGNED NOT NULL DEFAULT 0,
    -- service_model_id: the downstream model name the request resolved to (0 = none, e.g. internal calls).
    `service_model_id`          BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `model`                     VARCHAR(191)    NOT NULL DEFAULT '',
    `provider`                  VARCHAR(64)     NOT NULL DEFAULT '',
    -- endpoint: the data-plane endpoint that served the request (e.g. /v1/chat/completions);
    -- '' when it cannot be classified. Stored for dashboards only, not exposed by legacy APIs.
    `endpoint`                  VARCHAR(64)     NOT NULL DEFAULT '',
    -- agent: client agent parsed from the request User-Agent (e.g. codex / dsh);
    -- '' when it cannot be recognized. Stored for dashboards only, not exposed by legacy APIs.
    `agent`                     VARCHAR(64)     NOT NULL DEFAULT '',
    -- turn_key: turn grouping key (64-hex); '' for legacy rows, queries fall back to single-turn.
    `turn_key`                  VARCHAR(64)     NOT NULL DEFAULT '',
    -- turn_source: turn source, header / inferred; '' means single.
    `turn_source`               VARCHAR(16)     NOT NULL DEFAULT '',
    -- turn_id: raw X-Conversation-Request-ID (only set for header source).
    `turn_id`                   VARCHAR(191)    NOT NULL DEFAULT '',
    -- request_id: request log row ID (X-AIGate-Request-Id); only set when requestlog captures.
    `request_id`                VARCHAR(64)     NOT NULL DEFAULT '',
    `prompt_tokens`             BIGINT          NOT NULL DEFAULT 0,
    `completion_tokens`         BIGINT          NOT NULL DEFAULT 0,
    `total_tokens`              BIGINT          NOT NULL DEFAULT 0,
    `prompt_cache_read_tokens`  BIGINT          NOT NULL DEFAULT 0,
    `prompt_cache_write_tokens` BIGINT          NOT NULL DEFAULT 0,
    `status_code`               BIGINT          NOT NULL DEFAULT 0,
    `latency`                   BIGINT          NOT NULL DEFAULT 0,
    -- Two monetary columns only (integer nanos, 1 unit = 1e9 nanos); no per-tier breakdown.
    -- cost_vendor_nanos: amount in the model currency; the currency is ai_model.currency (up row).
    -- cost_platform_nanos: amount in settings.platform_currency, fixed at accounting time.
    `cost_vendor_nanos`         BIGINT          NOT NULL DEFAULT 0,
    `cost_platform_nanos`       BIGINT          NOT NULL DEFAULT 0,
    -- Pricing context captured at accounting time (supports exact correction/recalculation).
    -- price_id: selected ai_model_prices snapshot (0 = unpriced).
    -- pricing_period: '' / peak / offpeak; pricing_source: computed / upstream / '' (unpriced).
    -- fx_rate_micros: model->platform exchange rate used at accounting time (0 = missing).
    `price_id`                  BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `pricing_period`            VARCHAR(16)     NOT NULL DEFAULT '',
    `pricing_source`            VARCHAR(16)     NOT NULL DEFAULT '',
    `fx_rate_micros`            BIGINT          NOT NULL DEFAULT 0,
    -- count_toward_quota: 1 = normal request, counted toward user/key/group/global quota.
    -- 0 = gateway-internal overhead (auto-router decision calls): cost is recorded, quota is not consumed.
    `count_toward_quota`        TINYINT(1)      NOT NULL DEFAULT 1,
    `created_at`                DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_llm_usage_logs_usage_id` (`usage_id`),
    KEY `idx_llm_usage_logs_api_key_id` (`api_key_id`),
    KEY `idx_llm_usage_logs_user_id` (`user_id`),
    KEY `idx_llm_usage_logs_group_id` (`group_id`),
    KEY `idx_llm_usage_logs_price_id` (`price_id`),
    KEY `idx_llm_usage_logs_turn_key` (`turn_key`),
    KEY `idx_llm_usage_logs_request_id` (`request_id`),
    KEY `idx_llm_usage_logs_created_at` (`created_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Quota ledger row-lock buckets: one row per (scope, scope_id, unit, window_start, window_end).
-- window_end = 0 means the window has no upper bound. Model: internal/model/quota_ledger.go.
CREATE TABLE IF NOT EXISTS `quota_buckets` (
    `id`           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `scope`        VARCHAR(16)     NOT NULL DEFAULT '',
    `scope_id`     BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `unit`         VARCHAR(16)     NOT NULL DEFAULT '',
    `window_start` BIGINT          NOT NULL DEFAULT 0,
    `window_end`   BIGINT          NOT NULL DEFAULT 0,
    `created_at`   DATETIME(3)     NOT NULL,
    `updated_at`   DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_quota_buckets` (`scope`, `scope_id`, `unit`, `window_start`, `window_end`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Quota reservations: one in-flight admission (active -> settled/released/expired).
-- Model: internal/model/quota_ledger.go.
CREATE TABLE IF NOT EXISTS `quota_reservations` (
    `id`          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `status`      VARCHAR(16)     NOT NULL DEFAULT '',
    `admitted_at` DATETIME(3)     NOT NULL,
    `expires_at`  DATETIME(3)     NOT NULL,
    `settled_at`  DATETIME(3)     NULL DEFAULT NULL,
    `usage_id`    VARCHAR(64)     NULL DEFAULT NULL,
    `created_at`  DATETIME(3)     NOT NULL,
    `updated_at`  DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    KEY `idx_quota_reservations_status_expires_at` (`status`, `expires_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Quota reservation items: per-bucket reserved and actual amounts of one reservation.
-- Model: internal/model/quota_ledger.go.
CREATE TABLE IF NOT EXISTS `quota_reservation_items` (
    `id`              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `reservation_id`  BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `scope`           VARCHAR(16)     NOT NULL DEFAULT '',
    `scope_id`        BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `unit`            VARCHAR(16)     NOT NULL DEFAULT '',
    `window_start`    BIGINT          NOT NULL DEFAULT 0,
    `window_end`      BIGINT          NOT NULL DEFAULT 0,
    `reserved_amount` BIGINT          NOT NULL DEFAULT 0,
    `actual_amount`   BIGINT          NOT NULL DEFAULT 0,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_quota_reservation_items` (`reservation_id`, `scope`, `scope_id`, `unit`, `window_start`, `window_end`),
    KEY `idx_quota_reservation_items_bucket` (`scope`, `scope_id`, `unit`, `window_start`, `window_end`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Usage outbox: pending/done/dead delivery rows for usage-derived projections, keyed by usage_id.
-- Model: internal/model/usage_outbox.go.
CREATE TABLE IF NOT EXISTS `usage_outbox` (
    `id`              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `usage_id`        VARCHAR(64)     NOT NULL DEFAULT '',
    `status`          VARCHAR(16)     NOT NULL DEFAULT '',
    `attempts`        INT             NOT NULL DEFAULT 0,
    `next_attempt_at` DATETIME(3)     NOT NULL,
    `last_error`      TEXT            NOT NULL,
    `payload`         TEXT            NOT NULL,
    `created_at`      DATETIME(3)     NOT NULL,
    `updated_at`      DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_usage_outbox_usage_id` (`usage_id`),
    KEY `idx_usage_outbox_status_next_attempt_at` (`status`, `next_attempt_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `daily_usage_summaries` (
    `id`                        BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `date`                      DATETIME(3)     NOT NULL,
    `user_id`                   BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `api_key_id`                BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `provider_model_id`         BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `service_model_id`          BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `group_id`                  BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `prompt_tokens`             BIGINT          NOT NULL DEFAULT 0,
    `completion_tokens`         BIGINT          NOT NULL DEFAULT 0,
    `total_tokens`              BIGINT          NOT NULL DEFAULT 0,
    `prompt_cache_read_tokens`  BIGINT          NOT NULL DEFAULT 0,
    `prompt_cache_write_tokens` BIGINT          NOT NULL DEFAULT 0,
    `request_count`             BIGINT          NOT NULL DEFAULT 0,
    `cost_vendor_nanos`         BIGINT          NOT NULL DEFAULT 0,
    `cost_platform_nanos`       BIGINT          NOT NULL DEFAULT 0,
    -- currency: pricing currency of provider_model_id; set on first insert, never overwritten
    `currency`                  VARCHAR(3)      NOT NULL DEFAULT '',
    PRIMARY KEY (`id`),
    -- The rollup key carries both model dimensions: the same upstream reached through two
    -- downstream names is two distinct consumptions and must not be merged.
    UNIQUE KEY `uk_daily_usage` (`date`, `user_id`, `api_key_id`, `provider_model_id`, `service_model_id`),
    KEY `idx_daily_usage_summaries_group_id` (`group_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Derived daily rollups per dimension, written only for usage rows that count toward quota.
-- They serve dashboard reports; daily_usage_summaries remains the quota ledger.
CREATE TABLE IF NOT EXISTS `daily_usage_models` (
    `id`                        BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `date`                      DATETIME(3)     NOT NULL,
    `provider_model_id`         BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `service_model_id`          BIGINT UNSIGNED NOT NULL DEFAULT 0,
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
    UNIQUE KEY `uk_daily_usage_models` (`date`, `provider_model_id`, `service_model_id`, `endpoint`),
    KEY `idx_daily_usage_models_model_date` (`provider_model_id`, `service_model_id`, `date`),
    KEY `idx_daily_usage_models_date` (`date`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `daily_usage_keys` (
    `id`                        BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `date`                      DATETIME(3)     NOT NULL,
    `api_key_id`                BIGINT UNSIGNED NOT NULL DEFAULT 0,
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
    UNIQUE KEY `uk_daily_usage_keys` (`date`, `api_key_id`, `endpoint`),
    KEY `idx_daily_usage_keys_key_date` (`api_key_id`, `date`),
    KEY `idx_daily_usage_keys_date` (`date`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `daily_usage_users` (
    `id`                        BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `date`                      DATETIME(3)     NOT NULL,
    `user_id`                   BIGINT UNSIGNED NOT NULL DEFAULT 0,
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
    UNIQUE KEY `uk_daily_usage_users` (`date`, `user_id`, `endpoint`),
    KEY `idx_daily_usage_users_user_date` (`user_id`, `date`),
    KEY `idx_daily_usage_users_date` (`date`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `daily_usage_groups` (
    `id`                        BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `date`                      DATETIME(3)     NOT NULL,
    `group_id`                  BIGINT UNSIGNED NOT NULL DEFAULT 0,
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
    UNIQUE KEY `uk_daily_usage_groups` (`date`, `group_id`, `endpoint`),
    KEY `idx_daily_usage_groups_group_date` (`group_id`, `date`),
    KEY `idx_daily_usage_groups_date` (`date`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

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

-- Failed requests only (non-2xx): request count, no tokens or cost.
CREATE TABLE IF NOT EXISTS `daily_usage_errors` (
    `id`            BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `date`          DATETIME(3)     NOT NULL,
    `endpoint`      VARCHAR(64)     NOT NULL DEFAULT '',
    `status_code`   BIGINT          NOT NULL DEFAULT 0,
    `request_count` BIGINT          NOT NULL DEFAULT 0,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_daily_usage_errors` (`date`, `endpoint`, `status_code`),
    KEY `idx_daily_usage_errors_endpoint_status_date` (`endpoint`, `status_code`, `date`),
    KEY `idx_daily_usage_errors_date` (`date`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `user_groups` (
    `id`                BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `name`              VARCHAR(128)    NOT NULL DEFAULT '',
    -- parent_group_id: parent group ID for the group tree (0 = root group)
    `parent_group_id`   BIGINT UNSIGNED NOT NULL DEFAULT 0,
    -- token_quota_rules: default budget rules for group members
    `token_quota_rules` TEXT            NOT NULL,
    -- global_token_quota_rules: group shared budget rules for this group's subtree ('' = not configured)
    `global_token_quota_rules` TEXT     NOT NULL,
    -- rpm_limit / tpm_limit / max_parallel_requests: member default caps inherited along the group tree; 0 = unlimited
    `rpm_limit`            INT          NOT NULL DEFAULT 0,
    `tpm_limit`            INT          NOT NULL DEFAULT 0,
    `max_parallel_requests` INT         NOT NULL DEFAULT 0,
    -- allowed_model_ids: allowed downstream service model IDs assigned to this group (JSON array; '' = no extra restriction)
    `allowed_model_ids`     TEXT         NOT NULL,
    -- allowed_model_ids_cap: system-admin ceiling for allowed models (JSON array; '' = no ceiling)
    `allowed_model_ids_cap` TEXT         NOT NULL,
    -- member_token_quota_cap / shared_token_quota_cap: hard ceiling rules for member and shared budgets (quota rules JSON; '' = no ceiling)
    `member_token_quota_cap` TEXT        NOT NULL,
    `shared_token_quota_cap` TEXT        NOT NULL,
    -- rpm_limit_cap / tpm_limit_cap / max_parallel_requests_cap: system-admin ceilings; 0 = no ceiling
    `rpm_limit_cap`         INT          NOT NULL DEFAULT 0,
    `tpm_limit_cap`         INT          NOT NULL DEFAULT 0,
    `max_parallel_requests_cap` INT      NOT NULL DEFAULT 0,
    `deleted_at`        DATETIME(3)     NOT NULL DEFAULT '1970-01-01 00:00:00.000',
    `created_at`        DATETIME(3)     NOT NULL,
    `updated_at`        DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    KEY `idx_user_groups_parent_group_id` (`parent_group_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Group admin bindings: many-to-many between admin users and the groups they manage.
-- Model: internal/model/group_admin.go.
CREATE TABLE IF NOT EXISTS `user_group_admins` (
    `id`         BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `user_id`    BIGINT UNSIGNED NOT NULL,
    `group_id`   BIGINT UNSIGNED NOT NULL,
    `created_at` DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_user_group_admins` (`user_id`, `group_id`),
    KEY `idx_user_group_admins_user_id` (`user_id`),
    KEY `idx_user_group_admins_group_id` (`group_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Project admin bindings: many-to-many between admin users and the projects they manage.
-- Model: internal/model/project_admin.go.
CREATE TABLE IF NOT EXISTS `user_project_admins` (
    `id`         BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `user_id`    BIGINT UNSIGNED NOT NULL,
    `project_id` BIGINT UNSIGNED NOT NULL,
    `created_at` DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_user_project_admins` (`user_id`, `project_id`),
    KEY `idx_user_project_admins_user_id` (`user_id`),
    KEY `idx_user_project_admins_project_id` (`project_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `settings` (
    `id`                             BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `default_token_quota_rules`      TEXT            NOT NULL,
    `global_token_quota_rules`       TEXT            NOT NULL,
    -- quota_unit: global budget unit (token | cost); '' only before the first startup after upgrade
    `quota_unit`                     VARCHAR(8)      NOT NULL DEFAULT '',
    `global_quota_scope`             VARCHAR(16)     NOT NULL DEFAULT 'site',
    -- global_rpm_limit / global_tpm_limit / global_max_parallel_requests: site-wide caps; 0 = unlimited
    `global_rpm_limit`               INT             NOT NULL DEFAULT 0,
    `global_tpm_limit`               INT             NOT NULL DEFAULT 0,
    `global_max_parallel_requests`   INT             NOT NULL DEFAULT 0,
    `user_key_limit`                 INT             NOT NULL DEFAULT 5,
    -- platform_currency: single settlement currency for monetary quotas and reports
    `platform_currency`              VARCHAR(3)      NOT NULL DEFAULT 'CNY',
    -- agent_ua_rules: ordered User-Agent normalization rules JSON ('' = not yet initialized; engine seeds defaults on first start)
    `agent_ua_rules`                 TEXT            NOT NULL DEFAULT (''),
    `auto_service_model_backfill_v1` TINYINT(1)      NOT NULL DEFAULT 0,
    -- SMTP email channel for notifications; smtp_password is write-only and encrypted (default enc:v2:<key-id>:...; legacy enc:v1: readable)
    `smtp_host`                      VARCHAR(255)    NOT NULL DEFAULT '',
    `smtp_port`                      INT             NOT NULL DEFAULT 0,
    `smtp_username`                  VARCHAR(255)    NOT NULL DEFAULT '',
    `smtp_password`                  VARCHAR(512)    NOT NULL DEFAULT '',
    `smtp_from`                      VARCHAR(255)    NOT NULL DEFAULT '',
    `smtp_security`                  VARCHAR(16)     NOT NULL DEFAULT 'starttls',
    -- public_base_url: site base URL used to build links in notification emails
    `public_base_url`                VARCHAR(255)    NOT NULL DEFAULT '',
    -- FinOps cost alerts: global switch, burn-rate threshold percent, spike multiplier and min trigger amount (whole currency units)
    `cost_alert_enabled`             TINYINT(1)      NOT NULL DEFAULT 1,
    `cost_burn_threshold_percent`    INT             NOT NULL DEFAULT 90,
    `cost_spike_multiplier`          DOUBLE          NOT NULL DEFAULT 2,
    `cost_spike_min_amount`          BIGINT          NOT NULL DEFAULT 1,
    `updated_at`                     DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Default settings row. Kept to the columns that exist in EVERY version of the schema, so this
-- statement also succeeds when re-applied over an existing database (upgrade path); the new
-- columns simply fall back to their column defaults.
INSERT IGNORE INTO `settings` (`id`, `default_token_quota_rules`, `global_token_quota_rules`, `global_quota_scope`, `user_key_limit`, `updated_at`)
VALUES (1, '[]', '[]', 'site', 5, NOW(3));

-- Upstream credentials: a set of secret items, referenced by ai_model.credential_id (up rows) and resolved at forward time.
-- secrets_json is encrypted per the master-key policy (AES-256-GCM, default format enc:v2:<key-id>:...; legacy enc:v1: readable); plaintext JSON only in -dev without a master key.
CREATE TABLE IF NOT EXISTS `credentials` (
    `id`           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `name`         VARCHAR(128)    NOT NULL DEFAULT '',
    `description`  VARCHAR(1024)   NOT NULL DEFAULT '',
    `secrets_json` TEXT            NOT NULL,
    `enabled`      TINYINT(1)      NOT NULL DEFAULT 1,
    `deleted_at`   DATETIME(3)     NOT NULL DEFAULT '1970-01-01 00:00:00.000',
    `created_at`   DATETIME(3)     NOT NULL,
    `updated_at`   DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Webhook event subscriptions: event_types is a JSON string array ("[]" means subscribe to all); secret is write-only and never read back.
CREATE TABLE IF NOT EXISTS `webhooks` (
    `id`          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `name`        VARCHAR(128)    NOT NULL DEFAULT '',
    `url`         VARCHAR(512)    NOT NULL DEFAULT '',
    `secret`      VARCHAR(512)    NOT NULL DEFAULT '',
    `event_types` TEXT            NOT NULL,
    `enabled`     TINYINT(1)      NOT NULL DEFAULT 1,
    `deleted_at`  DATETIME(3)     NOT NULL DEFAULT '1970-01-01 00:00:00.000',
    `created_at`  DATETIME(3)     NOT NULL,
    `updated_at`  DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Webhook delivery records: each attempt updates attempts/last_status/last_error; terminal states are success/failed.
CREATE TABLE IF NOT EXISTS `webhook_deliveries` (
    `id`          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `webhook_id`  BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `event_type`  VARCHAR(64)     NOT NULL DEFAULT '',
    `payload`     TEXT            NOT NULL,
    `status`      VARCHAR(16)     NOT NULL DEFAULT 'pending',
    `attempts`    INT             NOT NULL DEFAULT 0,
    `last_status` INT             NOT NULL DEFAULT 0,
    `last_error`  VARCHAR(512)    NOT NULL DEFAULT '',
    `created_at`  DATETIME(3)     NOT NULL,
    `updated_at`  DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    KEY `idx_webhook_deliveries_webhook_id` (`webhook_id`),
    KEY `idx_webhook_deliveries_created_at` (`created_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Responses API session state: items is the accumulated conversation snapshot (complete input + output items),
-- response_body is the full Responses JSON returned by GET /v1/responses/{id}. Rows are pruned by created_at.
CREATE TABLE IF NOT EXISTS `response_states` (
    `id`                   VARCHAR(64)     NOT NULL,
    `conversation_id`      VARCHAR(64)     NOT NULL DEFAULT '',
    `owner_user_id`        BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `owner_api_key_id`     BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `request_model`        VARCHAR(191)    NOT NULL DEFAULT '',
    `previous_response_id` VARCHAR(64)     NOT NULL DEFAULT '',
    `status`               VARCHAR(16)     NOT NULL DEFAULT 'queued',
    `items`                LONGTEXT        NOT NULL,
    `response_body`        LONGTEXT        NOT NULL,
    `input_tokens`         INT             NOT NULL DEFAULT 0,
    `output_tokens`        INT             NOT NULL DEFAULT 0,
    `total_tokens`         INT             NOT NULL DEFAULT 0,
    `reasoning_tokens`     INT             NOT NULL DEFAULT 0,
    `error`                TEXT            NOT NULL,
    `created_at`           DATETIME(3)     NOT NULL,
    `updated_at`           DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    KEY `idx_response_states_created_at` (`created_at`),
    KEY `idx_response_states_owner` (`owner_user_id`, `owner_api_key_id`),
    KEY `idx_response_states_conversation` (`conversation_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Model price snapshots (cost billing). Rule header of an immutable version: four base prices
-- in integer nanos per million tokens plus the peak-hour schedule. Extended rate rows live in
-- ai_model_price_rates. A new price is appended with a new effective_at (price adjustment); a
-- mistaken snapshot is corrected explicitly with an audit trail.
-- peak_hours is JSON: {"timezone":"Asia/Shanghai","windows":[{"days":[1,2,3,4,5],"start":"09:00","end":"12:00"}]}
-- (days use Go time.Weekday, 0=Sunday; "{}" means no schedule).
CREATE TABLE IF NOT EXISTS `ai_model_prices` (
    `id`                      BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `provider_model_id`       BIGINT UNSIGNED NOT NULL DEFAULT 0,
    -- currency: snapshot of the model currency at insert time, so later model edits do not rewrite history
    `currency`                VARCHAR(3)      NOT NULL DEFAULT '',
    `effective_at`            DATETIME(3)     NOT NULL,
    `peak_hours`              TEXT            NOT NULL,
    `base_input_nanos`        BIGINT          NOT NULL DEFAULT 0,
    `base_output_nanos`       BIGINT          NOT NULL DEFAULT 0,
    `base_cache_read_nanos`   BIGINT          NOT NULL DEFAULT 0,
    `base_cache_write_nanos`  BIGINT          NOT NULL DEFAULT 0,
    `created_at`              DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_ai_model_prices_effective` (`provider_model_id`, `effective_at`),
    KEY `idx_ai_model_prices_provider_model_id` (`provider_model_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Extended price rate rows: optional per component/period/context-tier overrides on top of
-- ai_model_prices base columns. period uses '' (empty string) as wildcard, not NULL, so the
-- unique key actually enforces uniqueness on both MySQL and SQLite.
CREATE TABLE IF NOT EXISTS `ai_model_price_rates` (
    `id`                 BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `price_id`           BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `component`          VARCHAR(16)     NOT NULL,
    `period`             VARCHAR(16)     NOT NULL DEFAULT '',
    `context_min_tokens` BIGINT          NOT NULL DEFAULT 0,
    `amount_nanos`       BIGINT          NOT NULL DEFAULT 0,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_ai_model_price_rates_combo` (`price_id`, `component`, `period`, `context_min_tokens`),
    KEY `idx_ai_model_price_rates_price_id` (`price_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Price correction audit rows (append-only): records the before/after snapshot JSON and how
-- many usage rows were recalculated or skipped. Survives price/model deletion.
CREATE TABLE IF NOT EXISTS `ai_model_price_corrections` (
    `id`                     BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `price_id`               BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `provider_model_id`      BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `before_json`            TEXT            NOT NULL,
    `after_json`             TEXT            NOT NULL,
    `affected_usage_count`   BIGINT          NOT NULL DEFAULT 0,
    `skipped_upstream_count` BIGINT          NOT NULL DEFAULT 0,
    `corrected_at`           DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    KEY `idx_ai_model_price_corrections_price_id` (`price_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Billing calendar: workday overrides that correct the weekday matching of peak_hours
-- (public holidays = 0, make-up working days = 1). Unlisted dates follow the weekday rule.
-- date is a business-timezone date label, the same convention as daily_usage_summaries.date.
CREATE TABLE IF NOT EXISTS `billing_calendar` (
    `date`       DATE        NOT NULL,
    `is_workday` TINYINT(1)  NOT NULL DEFAULT 1,
    `note`       VARCHAR(128) NOT NULL DEFAULT '',
    `updated_at` DATETIME(3) NOT NULL,
    PRIMARY KEY (`date`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Currency exchange rates: 1 unit of from_currency = rate_micros/1e6 units of to_currency.
-- Append-only like prices; the rate effective at accounting time is used, so history never moves.
CREATE TABLE IF NOT EXISTS `currency_rates` (
    `id`            BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `from_currency` VARCHAR(3)      NOT NULL,
    `to_currency`   VARCHAR(3)      NOT NULL,
    `effective_at`  DATETIME(3)     NOT NULL,
    `rate_micros`   BIGINT          NOT NULL,
    `created_at`    DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_currency_rates_effective` (`from_currency`, `to_currency`, `effective_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `mcp_servers` (
    `id`                    BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `name`                  VARCHAR(128)    NOT NULL DEFAULT '',
    `alias`                 VARCHAR(128)    NOT NULL DEFAULT '',
    `prefix`                VARCHAR(128)    NOT NULL DEFAULT '',
    `description`           VARCHAR(1024)   NOT NULL DEFAULT '',
    `transport`             VARCHAR(16)     NOT NULL DEFAULT 'http',
    `url`                   VARCHAR(512)    NOT NULL DEFAULT '',
    `auth_mode`             VARCHAR(32)     NOT NULL DEFAULT 'none',
    `credential_id`         BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `custom_headers`        TEXT            NOT NULL,
    `tool_allowlist`        TEXT            NOT NULL,
    `tool_denylist`         TEXT            NOT NULL,
    `timeout_seconds`       INT             NOT NULL DEFAULT 60,
    `enabled`               TINYINT(1)      NOT NULL DEFAULT 1,
    `last_probe_at`         DATETIME(3)     NULL,
    `last_probe_ok`         TINYINT(1)      NOT NULL DEFAULT 0,
    `last_probe_latency_ms` BIGINT          NOT NULL DEFAULT 0,
    `last_probe_tool_count` INT             NOT NULL DEFAULT 0,
    `last_probe_error_kind` VARCHAR(32)     NOT NULL DEFAULT '',
    `deleted_at`            DATETIME(3)     NOT NULL DEFAULT '1970-01-01 00:00:00.000',
    `created_at`            DATETIME(3)     NOT NULL,
    `updated_at`            DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_mcp_servers_name` (`name`, `deleted_at`),
    UNIQUE KEY `uk_mcp_servers_prefix` (`prefix`, `deleted_at`),
    KEY `idx_mcp_servers_credential_id` (`credential_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Per-key MCP server grants: allowed_tools is a JSON array, empty means all tools of that server.
CREATE TABLE IF NOT EXISTS `api_key_mcp_servers` (
    `id`            BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `api_key_id`    BIGINT UNSIGNED NOT NULL,
    `mcp_server_id` BIGINT UNSIGNED NOT NULL,
    `allowed_tools` TEXT            NOT NULL,
    `deleted_at`    DATETIME(3)     NOT NULL DEFAULT '1970-01-01 00:00:00.000',
    `created_at`    DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_api_key_mcp_server` (`api_key_id`, `mcp_server_id`, `deleted_at`),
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
    `cost_nanos`           BIGINT          NOT NULL DEFAULT 0,
    `created_at`           DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    KEY `idx_mcp_tool_calls_request_id` (`request_id`),
    KEY `idx_mcp_tool_calls_api_key_id` (`api_key_id`),
    KEY `idx_mcp_tool_calls_user_id` (`user_id`),
    KEY `idx_mcp_tool_calls_group_id` (`group_id`),
    KEY `idx_mcp_tool_calls_mcp_server_id` (`mcp_server_id`),
    KEY `idx_mcp_tool_calls_created_at` (`created_at`),
    KEY `idx_mcp_tool_calls_mcp_server_created_at` (`mcp_server_id`, `created_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Agent 网关：上游 A2A Agent 登记项（软删除）。card_json 保存上游卡片原始快照，
-- jsonrpc_url/protocol_version 为登记或刷新时算出的运行时视图。
CREATE TABLE IF NOT EXISTS `agents` (
    `id`                      BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `name`                    VARCHAR(64)     NOT NULL DEFAULT '',
    `description`             VARCHAR(1024)   NOT NULL DEFAULT '',
    `card_url`                VARCHAR(512)    NOT NULL DEFAULT '',
    `card_json`               MEDIUMTEXT      NOT NULL,
    `card_fetched_at`         DATETIME(3)     NOT NULL,
    `jsonrpc_url`             VARCHAR(512)    NOT NULL DEFAULT '',
    `protocol_version`        VARCHAR(64)     NOT NULL DEFAULT '',
    `auth_mode`               VARCHAR(32)     NOT NULL DEFAULT 'none',
    `credential_id`           BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `timeout_seconds`         INT             NOT NULL DEFAULT 60,
    `enabled`                 TINYINT(1)      NOT NULL DEFAULT 1,
    `last_probe_at`           DATETIME(3)     NULL DEFAULT NULL,
    `last_probe_ok`           TINYINT(1)      NOT NULL DEFAULT 0,
    `last_probe_latency_ms`   BIGINT          NOT NULL DEFAULT 0,
    `last_probe_skill_count`  INT             NOT NULL DEFAULT 0,
    `last_probe_error_kind`   VARCHAR(32)     NOT NULL DEFAULT '',
    `deleted_at`              DATETIME(3)     NOT NULL DEFAULT '1970-01-01 00:00:00.000',
    `created_at`              DATETIME(3)     NOT NULL,
    `updated_at`              DATETIME(3)     NOT NULL,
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
    KEY `idx_agent_calls_created_at` (`created_at`),
    KEY `idx_agent_calls_agent_created_at` (`agent_id`, `created_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Guardrails: one row per guardrail policy. `kind` selects the implementation and the shape of
-- `config` (JSON). `event_hooks` is a JSON array of pre_call / post_call / logging_only.
-- `failure_mode` intentionally has no column default: the default differs per kind and is written
-- explicitly by the admin layer (see docs/plans/2026-12-14-guardrail-design.md §6.1).
CREATE TABLE IF NOT EXISTS `guardrails` (
    `id`           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `name`         VARCHAR(128)    NOT NULL DEFAULT '',
    `kind`         VARCHAR(32)     NOT NULL DEFAULT '',
    `enabled`      TINYINT(1)      NOT NULL DEFAULT 1,
    `event_hooks`  VARCHAR(255)    NOT NULL DEFAULT '',
    `action`       VARCHAR(16)     NOT NULL DEFAULT 'block',
    `failure_mode` VARCHAR(16)     NOT NULL,
    `stream_mode`  VARCHAR(16)     NOT NULL DEFAULT 'observe',
    `timeout_ms`   INT             NOT NULL DEFAULT 5000,
    `config`       TEXT            NOT NULL,
    `deleted_at`   DATETIME(3)     NOT NULL DEFAULT '1970-01-01 00:00:00.000',
    `created_at`   DATETIME(3)     NOT NULL,
    `updated_at`   DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_guardrails_name` (`name`, `deleted_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Guardrail bindings: where a guardrail applies. scope is site (target_id = 0),
-- model (ai_model.id of a down row, the downstream name) or key (api_keys.id);
-- (guardrail_id, scope, target_id) is unique. The model scope is deliberately bound to the
-- downstream dimension so a rule survives upstream candidate drift. Bindings are removed in the
-- same transaction when the guardrail, its target service model, or its target key
-- (including via user deletion).
CREATE TABLE IF NOT EXISTS `guardrail_bindings` (
    `id`           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `guardrail_id` BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `scope`        VARCHAR(16)     NOT NULL DEFAULT 'site',
    `target_id`    BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `enabled`      TINYINT(1)      NOT NULL DEFAULT 1,
    `deleted_at`   DATETIME(3)     NOT NULL DEFAULT '1970-01-01 00:00:00.000',
    `created_at`   DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_guardrail_binding` (`guardrail_id`, `scope`, `target_id`, `deleted_at`),
    KEY `idx_guardrail_bindings_scope_target` (`scope`, `target_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Guardrail runs: one row per guardrail execution, written asynchronously (bounded queue).
-- `detail` holds structured rule names / categories / scores only -- never the scanned text.
-- score is NULL for kinds that do not produce a numeric score.
CREATE TABLE IF NOT EXISTS `guardrail_runs` (
    `id`             BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `request_id`     VARCHAR(64)     NOT NULL DEFAULT '',
    `api_key_id`     BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `user_id`        BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `group_id`       BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `model`          VARCHAR(191)    NOT NULL DEFAULT '',
    `guardrail_id`   BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `guardrail_name` VARCHAR(128)    NOT NULL DEFAULT '',
    `kind`           VARCHAR(32)     NOT NULL DEFAULT '',
    `stage`          VARCHAR(16)     NOT NULL DEFAULT '',
    `action`         VARCHAR(16)     NOT NULL DEFAULT '',
    `latency_ms`     INT             NOT NULL DEFAULT 0,
    `score`          DOUBLE          NULL,
    `detail`         TEXT            NOT NULL,
    `created_at`     DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    KEY `idx_guardrail_runs_request` (`request_id`),
    KEY `idx_guardrail_runs_created` (`created_at`),
    KEY `idx_guardrail_runs_guardrail` (`guardrail_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Agent system-prompt policies: one row per normalized agent name ('' = global default).
-- `config` is a JSON document interpreted by the caller. Rows are soft-deleted, and the unique
-- key includes the sentinel deleted_at so a policy can be recreated for the same agent.
-- Model: internal/model/agentcontext.go.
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

-- ai_model self edges: router_id (a model_type='down' row) to upstream_id (an up or down row),
-- carrying ordering. The pair is unique among active rows; ordering is (priority, upstream_id).
CREATE TABLE IF NOT EXISTS `ai_model_targets` (
    `id`          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `router_id`   BIGINT UNSIGNED NOT NULL,
    `upstream_id` BIGINT UNSIGNED NOT NULL,
    `priority`    INT             NOT NULL DEFAULT 0,
    `tier`        VARCHAR(64)     NOT NULL DEFAULT '',
    `enabled`     TINYINT(1)      NOT NULL DEFAULT 1,
    `auto_created` TINYINT(1)     NOT NULL DEFAULT 0,
    `deleted_at`  DATETIME(3)     NOT NULL DEFAULT '1970-01-01 00:00:00.000',
    `created_at`  DATETIME(3)     NOT NULL,
    `updated_at`  DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_ai_model_targets` (`router_id`, `upstream_id`, `deleted_at`),
    KEY `idx_ai_model_targets_router_id` (`router_id`),
    KEY `idx_ai_model_targets_upstream_id` (`upstream_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Per-key grants of downstream ai_model rows (visibility only, no upstream key material).
CREATE TABLE IF NOT EXISTS `api_key_service_models` (
    `id`         BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `api_key_id` BIGINT UNSIGNED NOT NULL,
    `model_id`   BIGINT UNSIGNED NOT NULL,
    `deleted_at` DATETIME(3)     NOT NULL DEFAULT '1970-01-01 00:00:00.000',
    `created_at` DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_api_key_service_model` (`api_key_id`, `model_id`, `deleted_at`),
    KEY `idx_api_key_service_models_model_id` (`model_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Per-key rate limits scoped to a downstream ai_model row (0 = unlimited). Keyed by model_id
-- so renaming the downstream name does not lose the configuration; rows are removed in the
-- same transaction when the key or the model row is deleted.
CREATE TABLE IF NOT EXISTS `api_key_model_rate_limits` (
    `id`         BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `api_key_id` BIGINT UNSIGNED NOT NULL,
    `model_id`   BIGINT UNSIGNED NOT NULL,
    `rpm_limit`  INT             NOT NULL DEFAULT 0,
    `tpm_limit`  INT             NOT NULL DEFAULT 0,
    `deleted_at` DATETIME(3)     NOT NULL DEFAULT '1970-01-01 00:00:00.000',
    `created_at` DATETIME(3)     NOT NULL,
    `updated_at` DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_api_key_model_rate_limits` (`api_key_id`, `model_id`, `deleted_at`),
    KEY `idx_api_key_model_rate_limits_model_id` (`model_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Admin operation audit log: append-only rows for /admin/* write requests.
-- `actor_username` and `resource_name` are snapshots taken when the action happened.
-- Model: internal/model/admin_audit_log.go.
CREATE TABLE IF NOT EXISTS `admin_audit_logs` (
    `id`              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `created_at`      DATETIME(3)     NOT NULL,
    `actor_id`        BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `actor_username`  VARCHAR(191)    NOT NULL DEFAULT '',
    `action`          VARCHAR(32)     NOT NULL DEFAULT '',
    `resource_type`   VARCHAR(64)     NOT NULL DEFAULT '',
    `resource_id`     BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `resource_name`   VARCHAR(255)    NOT NULL DEFAULT '',
    `changes_json`    TEXT            NOT NULL,
    `method`          VARCHAR(16)     NOT NULL DEFAULT '',
    `path`            VARCHAR(255)    NOT NULL DEFAULT '',
    `status_code`     INT             NOT NULL DEFAULT 0,
    `client_ip`       VARCHAR(64)     NOT NULL DEFAULT '',
    PRIMARY KEY (`id`),
    KEY `idx_admin_audit_logs_created_at` (`created_at`),
    KEY `idx_admin_audit_logs_actor_id` (`actor_id`),
    KEY `idx_admin_audit_logs_resource` (`resource_type`, `resource_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Per-rule quota soft alert dedup: one row per (scope, scope_id, rule_index, window_start).
-- Written with ON CONFLICT DO NOTHING; a unique-key hit means the alert for this window was
-- already emitted and must not be re-sent.
CREATE TABLE IF NOT EXISTS `quota_soft_alerts` (
    `id`           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `scope`        VARCHAR(16)     NOT NULL DEFAULT '',
    `scope_id`     BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `rule_index`   INT             NOT NULL DEFAULT 0,
    `window_start` BIGINT          NOT NULL DEFAULT 0,
    `created_at`   DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_quota_soft_alerts` (`scope`, `scope_id`, `rule_index`, `window_start`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Monthly quota increase requests: temporary increase of a target's monthly quota for one
-- business month. `pending_key` holds `month` while the row is pending and is cleared on
-- decision, so the unique key allows at most one pending request per target per month.
-- Model: internal/model/quota_request.go.
CREATE TABLE IF NOT EXISTS `quota_requests` (
    `id`                BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `target_user_id`    BIGINT UNSIGNED NOT NULL,
    `requester_user_id` BIGINT UNSIGNED NOT NULL,
    `month`             VARCHAR(7)      NOT NULL,
    `unit`              VARCHAR(16)     NOT NULL,
    `amount`            BIGINT          NOT NULL,
    `reason`            VARCHAR(500)    NOT NULL,
    `status`            VARCHAR(16)     NOT NULL DEFAULT 'pending',
    `pending_key`       VARCHAR(7)      NULL DEFAULT NULL,
    `routed_group_id`   BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `approver_user_id`  BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `approver_note`     VARCHAR(500)    NOT NULL DEFAULT '',
    `created_at`        DATETIME(3)     NOT NULL,
    `updated_at`        DATETIME(3)     NOT NULL,
    `decided_at`        DATETIME(3)     NULL DEFAULT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_quota_requests_pending` (`target_user_id`, `pending_key`),
    KEY `idx_quota_requests_target_month` (`target_user_id`, `month`),
    KEY `idx_quota_requests_routed_group` (`routed_group_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Per-user in-app notifications: one row per recipient; email delivery state lives on the same row
-- (status pending/sent/failed/skipped, error summary and attempt count). Rows are physically pruned by created_at.
CREATE TABLE IF NOT EXISTS `notifications` (
    `id`             BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `user_id`        BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `type`           VARCHAR(64)     NOT NULL DEFAULT '',
    `title`          VARCHAR(255)    NOT NULL DEFAULT '',
    `body`           TEXT            NOT NULL,
    `link`           VARCHAR(512)    NOT NULL DEFAULT '',
    `read_at`        DATETIME(3)     NULL,
    `email_status`   VARCHAR(16)     NOT NULL DEFAULT 'pending',
    `email_error`    VARCHAR(512)    NOT NULL DEFAULT '',
    `email_attempts` INT             NOT NULL DEFAULT 0,
    `created_at`     DATETIME(3)     NOT NULL,
    `updated_at`     DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    KEY `idx_notifications_user` (`user_id`, `created_at`),
    KEY `idx_notifications_created_at` (`created_at`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Observed raw User-Agent samples: one row per exact UA (byte-exact, case-sensitive).
-- utf8mb4_bin on user_agent keeps dedup case-sensitive on MySQL; SQLite's unique index is BINARY.
-- Model: internal/model/agent_ua_samples.go.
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

-- Per-scope cost spike alert threshold overrides (group / project); NULL component = inherit the global setting.
-- One row per (scope_type, scope_id); a row with both components NULL is deleted (full inheritance).
-- Model: internal/model/finops.go.
CREATE TABLE IF NOT EXISTS `finops_alert_overrides` (
    `id`               BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `scope_type`       VARCHAR(16)     NOT NULL,
    `scope_id`         BIGINT UNSIGNED NOT NULL,
    `spike_multiplier` DOUBLE          NULL DEFAULT NULL,
    `spike_min_amount` BIGINT          NULL DEFAULT NULL,
    `updated_at`       DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_finops_alert_overrides` (`scope_type`, `scope_id`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;

-- Cost alert state rows: one per alert key, used for trigger dedup and active/resolved CAS transitions.
-- Rows are physically deleted by the cleanup logic. Model: internal/model/finops.go.
CREATE TABLE IF NOT EXISTS `finops_alert_states` (
    `id`              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    `alert_key`       VARCHAR(191)    NOT NULL,
    `alert_type`      VARCHAR(32)     NOT NULL,
    `scope_type`      VARCHAR(16)     NOT NULL,
    `scope_id`        BIGINT UNSIGNED NOT NULL DEFAULT 0,
    `state`           VARCHAR(16)     NOT NULL,
    `window_start`    DATETIME(3)     NULL DEFAULT NULL,
    `window_end`      DATETIME(3)     NULL DEFAULT NULL,
    `metric_date`     DATETIME(3)     NULL DEFAULT NULL,
    `triggered_at`    DATETIME(3)     NOT NULL,
    `resolved_at`     DATETIME(3)     NULL DEFAULT NULL,
    `trigger_payload` TEXT            NOT NULL,
    `updated_at`      DATETIME(3)     NOT NULL,
    PRIMARY KEY (`id`),
    UNIQUE KEY `uk_finops_alert_states_alert_key` (`alert_key`),
    KEY `idx_finops_alert_states_alert_type` (`alert_type`)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;
