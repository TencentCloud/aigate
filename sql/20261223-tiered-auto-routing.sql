-- 候选边增加层级标签；升级需先停旧版本再执行本脚本。
ALTER TABLE `ai_model_targets`
  ADD COLUMN `tier` VARCHAR(64) NOT NULL DEFAULT '' AFTER `priority`;
