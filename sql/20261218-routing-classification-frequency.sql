-- AI gate 20261218: downstream routing classification frequency
ALTER TABLE `ai_model`
    ADD COLUMN `classification_frequency` VARCHAR(16) NOT NULL DEFAULT 'every_request'
    COMMENT 'routing decision frequency: every_request | per_message | per_session'
    AFTER `routing_strategy_args`;
