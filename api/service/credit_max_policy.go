package service

import (
	"time"

	"chatplus/core/types"
	"chatplus/store/model"

	"gorm.io/gorm"
)

// 授信额度策略（CreditMaxPolicy）v2
//
// 档位只看「当前仍有待释放」的订单合计（status=质押中；含自投 / gift / credit_gift）：
//
//	pending < SmallMin（默认 1000）  →  Max = 0
//	SmallMin ≤ pending < VipMin      →  Max = pending × 杠杆（仅展示；不接 Available）
//	pending ≥ VipMin（默认 1 万）    →  达标档，可接 Available：
//	  老会员（T 前仍有待释放合计 ≥ VipMin）: Max = 固定上限 + T 后待释放达标单 × 杠杆
//	  否则                                : Max = pending × 杠杆
//
// 已出局订单不维持老会员资格：T 前单全部释放完后，即使历史上投过，也只按新会员算。
// Available 与 Max 解耦：推广加可用、报单扣可用；Max 随待释放订单结束可降到 0，
// 但不截断 Available。
const (
	defaultCreditLegacyMinPower = 10000.0
	defaultCreditLegacyMax      = 20000.0
	defaultCreditSmallMinPower  = 1000.0
)

// CreditMaxParams 额度策略参数（从 SystemConfig 归一化得到，避免下游反复判空）
type CreditMaxParams struct {
	Leverage     float64   // 杠杆倍数
	LegacyMax    float64   // 老会员固定上限基数
	LegacyMin    float64   // VIP / 分界后单笔计入门槛（默认 1 万）
	SmallMin     float64   // 小额档下限（默认 1000）；低于此无 Max
	LegacyActive bool      // 是否启用分界（未配置分界时刻时为 false）
	Cutoff       time.Time // 分界时刻
}

func CreditMaxParamsFrom(cfg *types.SystemConfig) CreditMaxParams {
	p := CreditMaxParams{
		Leverage:  2,
		LegacyMax: defaultCreditLegacyMax,
		LegacyMin: defaultCreditLegacyMinPower,
		SmallMin:  defaultCreditSmallMinPower,
	}
	if cfg == nil {
		return p
	}
	p.Leverage = cfg.CreditLeverageOrDefault()
	p.LegacyMax = cfg.CreditLegacyMaxOrDefault()
	p.LegacyMin = cfg.CreditLegacyMinPowerOrDefault()
	p.SmallMin = cfg.CreditSmallMinPowerOrDefault()
	p.Cutoff, p.LegacyActive = cfg.CreditLegacyCutoffTime()
	return p
}

// InvestSplit 投入切分（全部基于当前待释放 status=质押中）。
//
//	Pending       待释放合计 → 档位与普通 Max
//	Before        待释放中分界前合计 → 老会员资格（须 ≥ VipMin；出局单不计）
//	After         待释放中分界后合计（排查用）
//	AfterCounted  待释放中分界后「单笔 ≥ 门槛」合计 → 老会员叠加项
type InvestSplit struct {
	Pending      float64
	Before       float64
	After        float64
	AfterCounted float64
	Total        float64 // 兼容旧字段：= Pending
}

// IsLegacyInvest 老会员资格：分界前仍有待释放合计 ≥ VIP 门槛（已出局不维持资格）。
func IsLegacyInvest(p CreditMaxParams, split InvestSplit) bool {
	return p.LegacyActive && split.Before+1e-9 >= p.LegacyMin
}

// CanReceiveAvailable 是否可承接推广/小区带来的可用额度：当前待释放 ≥ VIP 门槛。
func CanReceiveAvailable(p CreditMaxParams, split InvestSplit) bool {
	min := p.LegacyMin
	if min <= 0 {
		min = defaultCreditLegacyMinPower
	}
	return split.Pending+1e-9 >= min
}

// CountedAfter 参与老会员「T 后叠加」的待释放达标投入。
func CountedAfter(p CreditMaxParams, split InvestSplit) float64 {
	if p.LegacyMin > 0 && split.AfterCounted+1e-9 < p.LegacyMin {
		return 0
	}
	return split.AfterCounted
}

// CreditSnapshot 额度推导结果
type CreditSnapshot struct {
	Max          float64
	Legacy       bool
	Base         float64
	CountedAfter float64
	Pending      float64
	CanGrant     bool // 是否可接 Available
	Split        InvestSplit
}

// EvaluateCredit 纯函数：策略参数 + 投入切分 → 额度构成（不含报单消耗扣减）。
func EvaluateCredit(p CreditMaxParams, split InvestSplit) CreditSnapshot {
	pending := round6(split.Pending)
	smallMin := p.SmallMin
	if smallMin <= 0 {
		smallMin = defaultCreditSmallMinPower
	}
	vipMin := p.LegacyMin
	if vipMin <= 0 {
		vipMin = defaultCreditLegacyMinPower
	}

	snap := CreditSnapshot{
		Pending:  pending,
		CanGrant: pending+1e-9 >= vipMin,
		Split:    split,
	}

	if pending+1e-9 < smallMin {
		return snap
	}

	// 小额档：只展示 ×杠杆
	if pending+1e-9 < vipMin {
		snap.Max = round6(pending * p.Leverage)
		snap.CountedAfter = 0
		return snap
	}

	after := CountedAfter(p, split)
	snap.CountedAfter = after
	if IsLegacyInvest(p, split) {
		snap.Legacy = true
		snap.Base = p.LegacyMax
		snap.Max = round6(p.LegacyMax + after*p.Leverage)
		return snap
	}
	snap.Max = round6(pending * p.Leverage)
	return snap
}

// CalcCreditMax 只要额度数值时的便捷入口
func CalcCreditMax(p CreditMaxParams, split InvestSplit) float64 {
	return EvaluateCredit(p, split).Max
}

// loadInvestSplit 全部按当前待释放切分；T 前待释放 ≥ 门槛才算老会员。
// gift / credit_gift 与真实自投同等计入。
func (s *CreditService) loadInvestSplit(tx *gorm.DB, userId uint, p CreditMaxParams) (InvestSplit, error) {
	var split InvestSplit
	if tx == nil {
		tx = s.db
	}
	pendingBase := func() *gorm.DB {
		return tx.Model(&model.Order{}).
			Where("user_id = ? AND sales > 0 AND status = ? AND (pay_way IS NULL OR pay_way = '' OR pay_way <> ?)",
				userId, int(types.OrderZyz), "alliance_topup")
	}
	sum := func(q *gorm.DB, dst *float64) error {
		return q.Select("COALESCE(SUM(sales), 0)").Scan(dst).Error
	}

	if err := sum(pendingBase(), &split.Pending); err != nil {
		return split, err
	}
	split.Pending = round6(split.Pending)
	split.Total = split.Pending

	minSales := p.LegacyMin
	if minSales <= 0 {
		minSales = defaultCreditLegacyMinPower
	}

	if !p.LegacyActive {
		split.After = split.Pending
		if err := sum(pendingBase().Where("sales >= ?", minSales), &split.AfterCounted); err != nil {
			return split, err
		}
		split.AfterCounted = round6(split.AfterCounted)
		return split, nil
	}

	// Before = T 前仍在投；已出局不再维持老会员
	if err := sum(pendingBase().Where("created_at < ?", p.Cutoff), &split.Before); err != nil {
		return split, err
	}
	split.Before = round6(split.Before)
	split.After = round6(split.Pending - split.Before)

	if err := sum(pendingBase().Where("created_at >= ? AND sales >= ?", p.Cutoff, minSales), &split.AfterCounted); err != nil {
		return split, err
	}
	split.AfterCounted = round6(split.AfterCounted)
	return split, nil
}

// CreditSnapshotOf 只读推导某用户的额度构成，不落库
func (s *CreditService) CreditSnapshotOf(tx *gorm.DB, userId uint, cfg *types.SystemConfig) (CreditSnapshot, error) {
	if tx == nil {
		tx = s.db
	}
	if userId == 0 {
		return CreditSnapshot{}, nil
	}
	params := CreditMaxParamsFrom(cfg)
	split, err := s.loadInvestSplit(tx, userId, params)
	if err != nil {
		return CreditSnapshot{}, err
	}
	return EvaluateCredit(params, split), nil
}
