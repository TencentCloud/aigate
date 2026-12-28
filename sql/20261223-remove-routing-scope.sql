-- ---------------------------------------------------------------------------
-- 删除路由候选边的作用域字段，并把唯一键收窄为 (router_id, upstream_id, deleted_at)。
--
-- 升级说明：
--   * 仅用于升级已存在的数据库；全新安装请只导入 sql/init.sql（它已包含新列与新唯一键）。
--   * 执行前必须停止旧版本二进制：旧版本仍会读写 scope/scope_id。
--   * 执行方式：mysql -u... -p dbname < sql/20261223-remove-routing-scope.sql
--
-- 存量数据清洗：
--   旧唯一键为 (router_id, upstream_id, scope, scope_id, deleted_at)，同一对
--   (router_id, upstream_id) 可能因作用域不同而存在多条活跃边（或同一软删时间戳的多条
--   历史边）。直接重建唯一键会以 "Duplicate entry ... for key 'uk_ai_model_targets'" 失败，
--   因此本脚本先按 (router_id, upstream_id, deleted_at) 分组去重：
--     - 每组保留 priority 最小的一行；priority 相同则保留 id 最小的一行；
--     - 删除组内其余行；
--     - 活跃边（deleted_at = '1970-01-01 00:00:00.000'）再按路由重排 priority：
--       按原 (priority, upstream_id, id) 排序后从 0 起连续编号，保持原有候选顺序并消除
--       重复/空洞；软删行只去重，不参与 priority 重排。
--
-- 原子性边界：
--   数据清洗在显式事务内执行并提交；随后用单条 ALTER TABLE 同时删除旧唯一键、旧作用域索引
--   与 scope/scope_id 列，并建立新唯一键（MySQL 8.0 单条 ALTER TABLE 原子执行）。因此不会
--   留下“列已删除但唯一键未建立”的半迁移 schema。若清洗提交后 ALTER 失败，修复失败原因后
--   重跑本脚本即可（清洗逻辑可重复执行）。
--
-- 幂等性：整个脚本不可重复执行——第二次执行会因旧唯一键/索引/列已不存在而失败（刻意如此，
--         避免静默跳过漏建）。请勿在未备份的线上库直接试跑。
-- ---------------------------------------------------------------------------

START TRANSACTION;

-- 待删除的重复行。
DROP TEMPORARY TABLE IF EXISTS `tmp_ai_model_targets_dedup`;
CREATE TEMPORARY TABLE `tmp_ai_model_targets_dedup` (
    `id` BIGINT UNSIGNED NOT NULL,
    PRIMARY KEY (`id`)
);

INSERT INTO `tmp_ai_model_targets_dedup` (`id`)
SELECT `id`
FROM (
    SELECT
        `id`,
        ROW_NUMBER() OVER (
            PARTITION BY `router_id`, `upstream_id`, `deleted_at`
            ORDER BY `priority` ASC, `id` ASC
        ) AS `rn`
    FROM `ai_model_targets`
) AS `ranked`
WHERE `rn` > 1;

DELETE `t`
FROM `ai_model_targets` AS `t`
JOIN `tmp_ai_model_targets_dedup` AS `d` ON `d`.`id` = `t`.`id`;

-- 活跃边的新 priority：保持原有 (priority, upstream_id, id) 顺序后从 0 连续编号。
DROP TEMPORARY TABLE IF EXISTS `tmp_ai_model_targets_priority`;
CREATE TEMPORARY TABLE `tmp_ai_model_targets_priority` (
    `id` BIGINT UNSIGNED NOT NULL,
    `priority` INT NOT NULL,
    PRIMARY KEY (`id`)
);

INSERT INTO `tmp_ai_model_targets_priority` (`id`, `priority`)
SELECT `id`, `rn` - 1
FROM (
    SELECT
        `id`,
        ROW_NUMBER() OVER (
            PARTITION BY `router_id`
            ORDER BY `priority` ASC, `upstream_id` ASC, `id` ASC
        ) AS `rn`
    FROM `ai_model_targets`
    WHERE `deleted_at` = '1970-01-01 00:00:00.000'
) AS `ranked`;

UPDATE `ai_model_targets` AS `t`
JOIN `tmp_ai_model_targets_priority` AS `p` ON `p`.`id` = `t`.`id`
SET `t`.`priority` = `p`.`priority`;

DROP TEMPORARY TABLE `tmp_ai_model_targets_dedup`;
DROP TEMPORARY TABLE `tmp_ai_model_targets_priority`;

COMMIT;

ALTER TABLE `ai_model_targets`
  DROP INDEX `uk_ai_model_targets`,
  DROP INDEX `idx_ai_model_targets_scope_id`,
  DROP COLUMN `scope`,
  DROP COLUMN `scope_id`,
  ADD UNIQUE KEY `uk_ai_model_targets` (`router_id`, `upstream_id`, `deleted_at`);
