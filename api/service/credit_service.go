package service

import (
	"fmt"
	"math"
	"time"

	"chatplus/core/types"
	"chatplus/store/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	CreditLogModelGrant   = "授信额度增加" // 可用额度增加（直推/小区）
	CreditLogModelSpend   = "授信报单"   // 可用额度消耗 + 待还增加
	CreditLogModelRepay   = "授信还款"   // 待还额度减少
	CreditLogModelRecalc  = "授信额度调整" // 兼容旧流水 / 管理员调整
	CreditLogModelMaxUp   = "最大额度增加" // 自投抬高最大额度
	CreditLogModelMaxDown = "最大额度减少" // 报单消耗等导致最大额度下调
	CreditLogModelAdmin   = "管理员授信调整"
)

// CreditService 授信额度：独立于可用算力，仅可报单，还款不回补可用额度
type CreditService struct {
	db *gorm.DB
}

func NewCreditService(db *gorm.DB) *CreditService {
	return &CreditService{db: db}
}

func round6(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}

// lockRow SQLite 不支持 FOR UPDATE，测试/兼容场景下跳过行锁
func lockRow(tx *gorm.DB) *gorm.DB {
	if tx == nil || tx.Dialector == nil {
		return tx
	}
	if name := tx.Dialector.Name(); name == "sqlite" {
		return tx
	}
	return tx.Clauses(clause.Locking{Strength: "UPDATE"})
}

// RecalcMax 按额度策略重算最大额度；不截断 Available（与 Max 解耦）
func (s *CreditService) RecalcMax(tx *gorm.DB, userId uint, cfg *types.SystemConfig) error {
	_, err := s.RecalcMaxAndSnapshot(tx, userId, cfg)
	return err
}

// RecalcMaxAndSnapshot 同 RecalcMax，并返回推导出的额度构成。
//
//	最大额度 = max(待释放规则基数, CreditMaxFloor) − 累计授信报单消耗
//
// CreditMaxFloor 仅作管理员保底（只升不降由 AdminAdjust 写入）；不再从旧流水自动 bootstrap。
// Available 不被 Max 截断。
func (s *CreditService) RecalcMaxAndSnapshot(tx *gorm.DB, userId uint, cfg *types.SystemConfig) (CreditSnapshot, error) {
	if tx == nil {
		tx = s.db
	}
	if userId == 0 {
		return CreditSnapshot{}, nil
	}
	params := CreditMaxParamsFrom(cfg)

	var user model.User
	if err := lockRow(tx).
		Select("id", "username", "credit_max", "credit_available", "credit_max_floor").
		First(&user, userId).Error; err != nil {
		return CreditSnapshot{}, err
	}

	split, err := s.loadInvestSplit(tx, userId, params)
	if err != nil {
		return CreditSnapshot{}, err
	}
	snap := EvaluateCredit(params, split)
	investBase := snap.Max

	spent, err := s.loadCreditSpent(tx, userId)
	if err != nil {
		return CreditSnapshot{}, err
	}

	oldMax := round6(user.CreditMax)
	floor := round6(user.CreditMaxFloor)
	if investBase < floor {
		investBase = floor
	}

	finalMax := round6(investBase - spent)
	if finalMax < 0 {
		finalMax = 0
	}
	snap.Max = finalMax

	if oldMax == snap.Max {
		return snap, nil
	}
	updates := map[string]interface{}{
		"credit_max": snap.Max,
	}
	if err := tx.Model(&model.User{}).Where("id = ?", userId).Updates(updates).Error; err != nil {
		return CreditSnapshot{}, err
	}
	deltaMax := round6(snap.Max - oldMax)
	if deltaMax > 0 {
		_ = tx.Create(&model.PowerLog{
			UserId:    userId,
			Username:  user.Username,
			Type:      types.PowerCredit,
			Amount:    deltaMax,
			Balance:   snap.Max,
			Mark:      types.PowerAdd,
			Model:     CreditLogModelMaxUp,
			Remark:    fmt.Sprintf("最大额度增加 +%.6f → %.6f", deltaMax, snap.Max),
			CreatedAt: time.Now(),
		}).Error
	} else if deltaMax < 0 {
		_ = tx.Create(&model.PowerLog{
			UserId:    userId,
			Username:  user.Username,
			Type:      types.PowerCredit,
			Amount:    -deltaMax,
			Balance:   snap.Max,
			Mark:      types.PowerSub,
			Model:     CreditLogModelMaxDown,
			Remark:    fmt.Sprintf("最大额度减少 %.6f → %.6f", -deltaMax, snap.Max),
			CreatedAt: time.Now(),
		}).Error
	}
	return snap, nil
}

// loadCreditSpent 累计已消耗的授信报单额度（用多少扣多少最大额度，还款不回补）
func (s *CreditService) loadCreditSpent(tx *gorm.DB, userId uint) (float64, error) {
	if tx == nil {
		tx = s.db
	}
	var spent float64
	q := tx.Model(&model.PowerLog{}).
		Where("user_id = ? AND type = ? AND mark = ? AND model = ?",
			userId, types.PowerCredit, types.PowerSub, CreditLogModelSpend).
		Where("deleted_at IS NULL")
	err := q.Select("COALESCE(SUM(amount), 0)").Scan(&spent).Error
	return round6(spent), err
}

// userCanReceiveAvailable 收奖人当前是否达标（待释放 ≥ 1 万）
func (s *CreditService) userCanReceiveAvailable(tx *gorm.DB, userId uint, cfg *types.SystemConfig) (bool, error) {
	params := CreditMaxParamsFrom(cfg)
	split, err := s.loadInvestSplit(tx, userId, params)
	if err != nil {
		return false, err
	}
	return CanReceiveAvailable(params, split), nil
}

// grantAvailable 给用户增加可用额度（不受 Max 封顶）
func (s *CreditService) grantAvailable(tx *gorm.DB, userId uint, delta float64, remark string) error {
	delta = round6(delta)
	if userId == 0 || delta <= 0 {
		return nil
	}
	var user model.User
	if err := lockRow(tx).First(&user, userId).Error; err != nil {
		return err
	}
	newAvail := round6(user.CreditAvailable + delta)
	if err := tx.Model(&model.User{}).Where("id = ?", userId).
		UpdateColumn("credit_available", newAvail).Error; err != nil {
		return err
	}
	return tx.Create(&model.PowerLog{
		UserId:    userId,
		Username:  user.Username,
		Type:      types.PowerCredit,
		Amount:    delta,
		Balance:   newAvail,
		Mark:      types.PowerAdd,
		Model:     CreditLogModelGrant,
		Remark:    remark,
		CreatedAt: time.Now(),
	}).Error
}

// GrantAvailableFromDirect 直推下级投入后，给上级增加可用额度（须上级待释放≥1万；不受 Max 封顶）
func (s *CreditService) GrantAvailableFromDirect(tx *gorm.DB, superiorId uint, investSales float64, cfg *types.SystemConfig, fromUsername string) error {
	if tx == nil {
		tx = s.db
	}
	if superiorId == 0 || investSales <= 0 {
		return nil
	}
	rate := 0.5
	if cfg != nil {
		rate = cfg.CreditDirectRateOrDefault()
	}
	if err := s.RecalcMax(tx, superiorId, cfg); err != nil {
		return err
	}
	ok, err := s.userCanReceiveAvailable(tx, superiorId, cfg)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	delta := round6(investSales * rate)
	if delta <= 0 {
		return nil
	}
	return s.grantAvailable(tx, superiorId, delta,
		fmt.Sprintf("直推用户 %s 投入 %.6f，获得可用授信 %.6f（比例 %.4f）", fromUsername, investSales, delta, rate))
}

// GrantAvailableFromTeam 小区/弱区业绩转化为可用额度（独立于 team_reward_pro 算力奖）。
// base 为弱区计入业绩（与团队奖同一套 base，不乘 TeamRewardPro）。
func (s *CreditService) GrantAvailableFromTeam(tx *gorm.DB, receiverId uint, base float64, cfg *types.SystemConfig, fromUsername string) error {
	if tx == nil {
		tx = s.db
	}
	if receiverId == 0 || base <= 0 {
		return nil
	}
	rate := 0.1
	if cfg != nil {
		rate = cfg.CreditTeamRateOrDefault()
	}
	if rate <= 0 {
		return nil
	}
	if err := s.RecalcMax(tx, receiverId, cfg); err != nil {
		return err
	}
	ok, err := s.userCanReceiveAvailable(tx, receiverId, cfg)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	delta := round6(base * rate)
	if delta <= 0 {
		return nil
	}
	return s.grantAvailable(tx, receiverId, delta,
		fmt.Sprintf("小区业绩 %.6f（来自 %s），获得可用授信 %.6f（比例 %.4f）", base, fromUsername, delta, rate))
}

// AfterInvest 真实入单完成后：刷新本人 Max，并给其直推上级增加可用额度（推荐奖）。
func (s *CreditService) AfterInvest(tx *gorm.DB, investor model.User, sales float64, cfg *types.SystemConfig) error {
	if tx == nil {
		tx = s.db
	}
	if sales <= 0 || investor.Id == 0 {
		return nil
	}
	if err := s.RecalcMax(tx, investor.Id, cfg); err != nil {
		return err
	}
	if investor.ZjFid > 0 {
		return s.GrantAvailableFromDirect(tx, uint(investor.ZjFid), sales, cfg, investor.Username)
	}
	return nil
}

// AfterGift 授信报单完成后的授信处理。
// 收款人 Max 按待释放订单重算（credit_gift 计入）；可用额度加给收款人的直推上级。
func (s *CreditService) AfterGift(tx *gorm.DB, giver, receiver model.User, sales float64, cfg *types.SystemConfig) error {
	_ = giver
	return s.AfterInvest(tx, receiver, sales, cfg)
}

// SpendForGift 授信报单：扣可用额度、增加待还债务，并按消耗同步下调最大额度（还款不回补）
func (s *CreditService) SpendForGift(tx *gorm.DB, userId uint, username string, amount float64, orderNo string, receiverName string, cfg *types.SystemConfig) error {
	if tx == nil {
		tx = s.db
	}
	amount = round6(amount)
	if userId == 0 || amount <= 0 {
		return fmt.Errorf("授信报单金额无效")
	}
	if err := s.RecalcMax(tx, userId, cfg); err != nil {
		return err
	}
	res := tx.Model(&model.User{}).
		Where("id = ? AND credit_available >= ?", userId, amount).
		Updates(map[string]interface{}{
			"credit_available": gorm.Expr("credit_available - ?", amount),
			"credit_debt":      gorm.Expr("credit_debt + ?", amount),
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("授信可用额度不足")
	}
	var user model.User
	if err := tx.Select("credit_available", "credit_debt").First(&user, userId).Error; err != nil {
		return err
	}
	if err := tx.Create(&model.PowerLog{
		UserId:    userId,
		Username:  username,
		Type:      types.PowerCredit,
		Amount:    amount,
		Balance:   user.CreditAvailable,
		Mark:      types.PowerSub,
		Model:     CreditLogModelSpend,
		OrderNo:   orderNo,
		Remark:    fmt.Sprintf("授信报单 %.6f 给 %s：可用-%.6f，待还+%.6f（当前待还 %.6f），订单号：%s", amount, receiverName, amount, amount, user.CreditDebt, orderNo),
		CreatedAt: time.Now(),
	}).Error; err != nil {
		return err
	}
	return s.RecalcMax(tx, userId, cfg)
}

// RepayFromIncome 日收益入账后立刻还款：扣减 user.power 与 credit_debt，记「授信还款」流水。
// 不回补 credit_available。返回实际还款额。
func (s *CreditService) RepayFromIncome(tx *gorm.DB, userId uint, username string, grossIncome float64, orderNo string) (float64, error) {
	if tx == nil {
		tx = s.db
	}
	grossIncome = round6(grossIncome)
	if userId == 0 || grossIncome <= 0 {
		return 0, nil
	}
	var user model.User
	if err := lockRow(tx).
		Select("id", "username", "power", "credit_debt").
		First(&user, userId).Error; err != nil {
		return 0, err
	}
	if user.CreditDebt <= 0 {
		return 0, nil
	}
	repay := grossIncome
	if repay > user.CreditDebt {
		repay = user.CreditDebt
	}
	repay = round6(repay)
	if repay <= 0 {
		return 0, nil
	}
	if user.Power < repay {
		repay = round6(user.Power)
	}
	if repay <= 0 {
		return 0, nil
	}

	res := tx.Model(&model.User{}).
		Where("id = ? AND power >= ? AND credit_debt >= ?", userId, repay, repay).
		Updates(map[string]interface{}{
			"power":       gorm.Expr("power - ?", repay),
			"credit_debt": gorm.Expr("credit_debt - ?", repay),
		})
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected == 0 {
		return 0, nil
	}
	var after model.User
	_ = tx.Select("power", "credit_debt").First(&after, userId)
	if username == "" {
		username = user.Username
	}
	if err := tx.Create(&model.PowerLog{
		UserId:    userId,
		Username:  username,
		Type:      types.PowerCredit,
		Amount:    repay,
		Balance:   after.Power,
		Mark:      types.PowerSub,
		Model:     CreditLogModelRepay,
		OrderNo:   orderNo,
		Remark:    fmt.Sprintf("收益自动偿还授信 %.6f（原收益 %.6f），剩余待还 %.6f", repay, grossIncome, after.CreditDebt),
		CreatedAt: time.Now().Add(time.Millisecond),
	}).Error; err != nil {
		return 0, err
	}
	return repay, nil
}

// AdminAdjustCredit 管理员强制调整 Max / Available；Max 同步写入 Floor 作为保底。
func (s *CreditService) AdminAdjustCredit(tx *gorm.DB, userId uint, adminId uint, newMax, newAvail *float64) error {
	if tx == nil {
		tx = s.db
	}
	if userId == 0 || (newMax == nil && newAvail == nil) {
		return nil
	}
	var user model.User
	if err := lockRow(tx).First(&user, userId).Error; err != nil {
		return err
	}
	updates := map[string]interface{}{}
	var remarks []string

	if newMax != nil {
		v := round6(*newMax)
		if v < 0 {
			v = 0
		}
		updates["credit_max"] = v
		updates["credit_max_floor"] = v
		remarks = append(remarks, fmt.Sprintf("Max %.6f→%.6f", user.CreditMax, v))
	}
	if newAvail != nil {
		v := round6(*newAvail)
		if v < 0 {
			v = 0
		}
		updates["credit_available"] = v
		remarks = append(remarks, fmt.Sprintf("Available %.6f→%.6f", user.CreditAvailable, v))
	}
	if len(updates) == 0 {
		return nil
	}
	if err := tx.Model(&model.User{}).Where("id = ?", userId).Updates(updates).Error; err != nil {
		return err
	}
	bal := user.CreditAvailable
	if newAvail != nil {
		bal = round6(*newAvail)
	}
	remark := fmt.Sprintf("管理员(%d)调整授信：%s", adminId, joinRemark(remarks))
	return tx.Create(&model.PowerLog{
		UserId:    userId,
		Username:  user.Username,
		Type:      types.PowerCredit,
		Amount:    0,
		Balance:   bal,
		Mark:      types.PowerAdd,
		Model:     CreditLogModelAdmin,
		Remark:    remark,
		CreatedAt: time.Now(),
	}).Error
}

func joinRemark(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	out := parts[0]
	for i := 1; i < len(parts); i++ {
		out += "；" + parts[i]
	}
	return out
}

// WipeAllCreditData 硬清全部用户授信字段 + 授信类流水（上线一次）。
func (s *CreditService) WipeAllCreditData() (users int64, logs int64, err error) {
	res := s.db.Model(&model.User{}).Where("1 = 1").Updates(map[string]interface{}{
		"credit_max":       0,
		"credit_available": 0,
		"credit_debt":      0,
		"credit_max_floor": 0,
	})
	if res.Error != nil {
		return 0, 0, res.Error
	}
	users = res.RowsAffected

	// 硬删授信流水（含已软删），避免脏明细
	del := s.db.Unscoped().Where("type = ?", types.PowerCredit).Delete(&model.PowerLog{})
	if del.Error != nil {
		return users, 0, del.Error
	}
	return users, del.RowsAffected, nil
}
