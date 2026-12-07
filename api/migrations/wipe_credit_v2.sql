-- 授信 v2 上线：硬清全部历史额度与授信流水（可手工执行；程序启动也会幂等跑一次）
-- 注意：执行后 Available/Max/Debt/Floor 全部归 0，授信类明细删除。

UPDATE `chatgpt_users`
SET
  `credit_max` = 0,
  `credit_available` = 0,
  `credit_debt` = 0,
  `credit_max_floor` = 0;

-- 硬删授信流水（含软删）
DELETE FROM `chatgpt_power_logs` WHERE `type` = 17;

-- 幂等标记（与 service.WipeCreditHistoryOnce 一致；type=6 PowerGift，不会被授信清零删掉）
INSERT INTO `chatgpt_power_logs`
  (`user_id`, `username`, `type`, `amount`, `balance`, `mark`, `model`, `remark`, `created_at`)
SELECT 0, 'system', 6, 0, 0, 1, '授信v2已清零', '授信 v2 历史上线清零完成', NOW()
FROM DUAL
WHERE NOT EXISTS (
  SELECT 1 FROM `chatgpt_power_logs` WHERE `model` = '授信v2已清零' LIMIT 1
);
