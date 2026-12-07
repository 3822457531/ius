package service

import (
	"chatplus/core/types"
	"chatplus/store/model"
	"time"
)

const creditV2WipeMarkerModel = "授信v2已清零"

// WipeCreditHistoryOnce 上线清零（幂等）：有标记则跳过；否则硬清字段+授信流水并写入标记。
func (s *CreditService) WipeCreditHistoryOnce() (wiped bool, users int64, logs int64, err error) {
	var n int64
	if err = s.db.Unscoped().Model(&model.PowerLog{}).
		Where("model = ?", creditV2WipeMarkerModel).
		Count(&n).Error; err != nil {
		return false, 0, 0, err
	}
	if n > 0 {
		return false, 0, 0, nil
	}

	users, logs, err = s.WipeAllCreditData()
	if err != nil {
		return false, users, logs, err
	}
	// 标记不能用 PowerCredit（会被下次 Wipe 删掉），用 PowerGift + 专用 model
	if err = s.db.Create(&model.PowerLog{
		UserId:    0,
		Username:  "system",
		Type:      types.PowerGift,
		Amount:    0,
		Balance:   0,
		Mark:      types.PowerAdd,
		Model:     creditV2WipeMarkerModel,
		Remark:    "授信 v2 历史上线清零完成",
		CreatedAt: time.Now(),
	}).Error; err != nil {
		return true, users, logs, err
	}
	logger.Infof("授信历史已硬清零：users=%d logs=%d", users, logs)
	return true, users, logs, nil
}

// BackfillCreditMaxFloor 已废弃：v2 改为上线硬清零，不再从流水恢复旧 Max。
func (s *CreditService) BackfillCreditMaxFloor(cfg *types.SystemConfig) (int, error) {
	_ = cfg
	return 0, nil
}
