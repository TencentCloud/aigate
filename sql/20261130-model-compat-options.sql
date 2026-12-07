-- ---------------------------------------------------------------------------
-- 模型兼容选项：compat_options（JSON 对象，见 internal/model/compat.go）
--
-- 升级脚本：仅当数据库是 20261130 之前建的实例时才需要执行一次；
-- 全新安装直接导入 sql/init.sql 即可，不要跑本文件（会因列已存在而报错）。
-- MySQL 的 TEXT 列不能带默认值，因此先加列再把存量行回填为 '{}'。
-- ---------------------------------------------------------------------------

ALTER TABLE `ai_models`
    ADD COLUMN `compat_options` TEXT NOT NULL AFTER `effort_levels`;

UPDATE `ai_models` SET `compat_options` = '{}' WHERE `compat_options` = '';
