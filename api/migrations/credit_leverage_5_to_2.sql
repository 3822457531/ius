-- 授信杠杆 5→2：Max / 最大额度变更流水按比例折算（×0.4），典型 50000→20000
-- 同时更新系统配置里的 credit_leverage / credit_legacy_max
-- 执行前请备份；Available / Debt / 授信报单·还款·可用增加 流水不动（非杠杆系数）
-- 本脚本勿重复执行（会再次 ×0.4）

-- 1) 用户 Max / Floor：统一 ×2/5（含 50000→20000、55000→22000、100000→40000 等）
UPDATE `chatgpt_users`
SET
  `credit_max` = ROUND(`credit_max` * 2 / 5, 6),
  `credit_max_floor` = ROUND(`credit_max_floor` * 2 / 5, 6)
WHERE `credit_max` > 0 OR `credit_max_floor` > 0;

-- 2) 最大额度变更流水（界面「最大额度增加 +50000」等）→ ×2/5
--    model: 最大额度增加 / 最大额度减少；type=17 授信
--    同步改写 remark，避免备注仍写旧 5 万数字
UPDATE `chatgpt_power_logs`
SET
  `remark` = CASE
    WHEN `model` = '最大额度增加' THEN
      CONCAT(
        '最大额度增加 +',
        TRIM(TRAILING '.' FROM TRIM(TRAILING '0' FROM CAST(ROUND(`amount` * 2 / 5, 6) AS CHAR))),
        ' → ',
        TRIM(TRAILING '.' FROM TRIM(TRAILING '0' FROM CAST(ROUND(`balance` * 2 / 5, 6) AS CHAR)))
      )
    WHEN `model` = '最大额度减少' THEN
      CONCAT(
        '最大额度减少 ',
        TRIM(TRAILING '.' FROM TRIM(TRAILING '0' FROM CAST(ROUND(`amount` * 2 / 5, 6) AS CHAR))),
        ' → ',
        TRIM(TRAILING '.' FROM TRIM(TRAILING '0' FROM CAST(ROUND(`balance` * 2 / 5, 6) AS CHAR)))
      )
    ELSE `remark`
  END,
  `amount` = ROUND(`amount` * 2 / 5, 6),
  `balance` = ROUND(`balance` * 2 / 5, 6)
WHERE `type` = 17
  AND `model` IN ('最大额度增加', '最大额度减少')
  AND (`amount` > 0 OR `balance` > 0);

-- 3) 系统配置：杠杆 2、老会员固定上限 20000（config_json 列）
UPDATE `chatgpt_configs`
SET `config_json` = JSON_SET(
  `config_json`,
  '$.credit_leverage', 2,
  '$.credit_legacy_max', 20000
)
WHERE `marker` = 'system';

-- 4) 重启后端后，用户打开资料会按新杠杆 RecalcMax；
--    Floor 已按比例下调，避免保底仍钉在旧 5 万。
--    若库中已有按新杠杆写出的 Max 流水，勿再跑本脚本。
