package service

import (
	"testing"
	"time"

	"chatplus/core/types"
	"chatplus/store/model"

	"gorm.io/gorm"
)

// legacyCfg 分界时刻 D0；门槛 1 万、老会员基数 5 万、杠杆 5
func legacyCfg() *types.SystemConfig {
	return &types.SystemConfig{
		CreditLeverage:       5,
		CreditDirectRate:     0.5,
		CreditTeamRate:       0.1,
		CreditSmallMinPower:  1000,
		CreditLegacyCutoff:   "2026-01-01 00:00:00",
		CreditLegacyMinPower: 10000,
		CreditLegacyMax:      50000,
	}
}

func cutoffTime(t *testing.T) time.Time {
	t.Helper()
	ts, ok := legacyCfg().CreditLegacyCutoffTime()
	if !ok {
		t.Fatal("cutoff parse failed")
	}
	return ts
}

func orderAt(t *testing.T, db *gorm.DB, userID uint, sales float64, status types.OrderStatus, at time.Time) {
	t.Helper()
	o := &model.Order{
		UserId: userID, Username: "u", OrderNo: at.Format("150405.000000") + "-" + string(rune('0'+int(sales)%10)),
		Status: status, Sales: sales, Power: sales * 5, NowPower: sales * 5,
	}
	if err := db.Create(o).Error; err != nil {
		t.Fatalf("create order: %v", err)
	}
	if err := db.Model(&model.Order{}).Where("id = ?", o.Id).
		UpdateColumn("created_at", at).Error; err != nil {
		t.Fatalf("set created_at: %v", err)
	}
}

func maxOf(t *testing.T, db *gorm.DB, userID uint, cfg *types.SystemConfig) CreditSnapshot {
	t.Helper()
	snap, err := NewCreditService(db).RecalcMaxAndSnapshot(db, userID, cfg)
	if err != nil {
		t.Fatalf("recalc: %v", err)
	}
	return snap
}

// 老会员：T 前仍有待释放 ≥1 万 → 固定 5 万
func TestLegacy_OldInvestOnly_CappedAtLegacyBase(t *testing.T) {
	db := setupCreditTestDB(t)
	cutoff := cutoffTime(t)

	mustUser(t, db, &model.User{Username: "old10w", Power: 0})
	orderAt(t, db, 1, 100000, types.OrderZyz, cutoff.Add(-time.Hour))

	if snap := maxOf(t, db, 1, legacyCfg()); !snap.Legacy || snap.Max != 50000 {
		t.Fatalf("want legacy max 50000, got legacy=%v max=%v", snap.Legacy, snap.Max)
	}
}

// 新会员：无 T 前投入，待释放 1 万 → 1万×5
func TestLegacy_NoOldInvest_UsesCurrentMechanism(t *testing.T) {
	db := setupCreditTestDB(t)
	cutoff := cutoffTime(t)

	mustUser(t, db, &model.User{Username: "newbie", Power: 0})
	orderAt(t, db, 1, 10000, types.OrderZyz, cutoff.Add(time.Hour))

	if snap := maxOf(t, db, 1, legacyCfg()); snap.Legacy || snap.Max != 50000 {
		t.Fatalf("want non-legacy max 50000, got legacy=%v max=%v", snap.Legacy, snap.Max)
	}
}

// 老会员：T 前 10 万 + T 后待释放 1 万 → 5万 + 1万×5
func TestLegacy_OldPlusNew_AddsOnTopOfLegacyBase(t *testing.T) {
	db := setupCreditTestDB(t)
	cutoff := cutoffTime(t)

	mustUser(t, db, &model.User{Username: "zhangsan", Power: 0})
	orderAt(t, db, 1, 100000, types.OrderZyz, cutoff.Add(-24*time.Hour))
	orderAt(t, db, 1, 10000, types.OrderZyz, cutoff.Add(24*time.Hour))

	if snap := maxOf(t, db, 1, legacyCfg()); !snap.Legacy || snap.Max != 100000 {
		t.Fatalf("want legacy max 100000, got legacy=%v max=%v", snap.Legacy, snap.Max)
	}
}

// 小额档：待释放 1000~9999 → Max=×5，非老会员基数
func TestLegacy_SmallPending_ShowsLeverageOnly(t *testing.T) {
	db := setupCreditTestDB(t)
	cutoff := cutoffTime(t)

	mustUser(t, db, &model.User{Username: "small", Power: 0})
	orderAt(t, db, 1, 2000, types.OrderZyz, cutoff.Add(-time.Hour))

	snap := maxOf(t, db, 1, legacyCfg())
	if snap.Legacy || snap.Max != 10000 || snap.CanGrant {
		t.Fatalf("want non-legacy max=10000 canGrant=false, got legacy=%v max=%v canGrant=%v",
			snap.Legacy, snap.Max, snap.CanGrant)
	}
}

// T 前单出局后不再是老会员；仅剩 T 后在投时按新会员 ×5
func TestLegacy_MaxDropsAfterOrderExpiry(t *testing.T) {
	db := setupCreditTestDB(t)
	cutoff := cutoffTime(t)

	mustUser(t, db, &model.User{Username: "old", Power: 0})
	orderAt(t, db, 1, 100000, types.OrderZyz, cutoff.Add(-time.Hour))
	if snap := maxOf(t, db, 1, legacyCfg()); !snap.Legacy || snap.Max != 50000 {
		t.Fatalf("before expiry want legacy 50000, got legacy=%v max=%v", snap.Legacy, snap.Max)
	}

	if err := db.Model(&model.Order{}).Where("user_id = ?", 1).
		UpdateColumn("status", int(types.OrderYjs)).Error; err != nil {
		t.Fatal(err)
	}
	// T 前已全部出局 → 无 pending → Max=0，且失去老会员资格
	if snap := maxOf(t, db, 1, legacyCfg()); snap.Legacy || snap.Max != 0 {
		t.Fatalf("after T-before expiry want non-legacy max=0, got legacy=%v max=%v", snap.Legacy, snap.Max)
	}

	// 再下一笔 T 后 1 万 → 新会员 5 万（不能再叠老会员基数）
	orderAt(t, db, 1, 10000, types.OrderZyz, cutoff.Add(time.Hour))
	if snap := maxOf(t, db, 1, legacyCfg()); snap.Legacy || snap.Max != 50000 {
		t.Fatalf("T-after only want non-legacy 50000, got legacy=%v max=%v", snap.Legacy, snap.Max)
	}
}

// 刘星场景：T 前单已出局 + T 后在投 1 万 → 非老会员，Max=5 万
func TestLegacy_CompletedBeforeT_NotLegacy(t *testing.T) {
	db := setupCreditTestDB(t)
	cutoff := cutoffTime(t)

	mustUser(t, db, &model.User{Username: "liuxing", Power: 0})
	orderAt(t, db, 1, 5000, types.OrderYjs, cutoff.Add(-200*24*time.Hour))
	orderAt(t, db, 1, 10000, types.OrderYjs, cutoff.Add(-50*24*time.Hour))
	orderAt(t, db, 1, 10000, types.OrderZyz, cutoff.Add(26*time.Hour))

	snap := maxOf(t, db, 1, legacyCfg())
	if snap.Legacy {
		t.Fatal("completed T-before orders must NOT keep legacy")
	}
	if snap.Max != 50000 {
		t.Fatalf("want new-member max 50000, got %v", snap.Max)
	}
	if snap.Split.Before != 0 {
		t.Fatalf("pending-before want 0 got %v", snap.Split.Before)
	}
}

// Available 不被 Max 截断
func TestLegacy_AvailableNotTruncatedByMax(t *testing.T) {
	db := setupCreditTestDB(t)
	cutoff := cutoffTime(t)

	mustUser(t, db, &model.User{
		Username: "old", Power: 0,
		CreditMax: 50000, CreditAvailable: 80000, CreditDebt: 30000,
	})
	orderAt(t, db, 1, 100000, types.OrderZyz, cutoff.Add(-time.Hour))

	maxOf(t, db, 1, legacyCfg())

	u := loadUser(t, db, 1)
	if u.CreditMax != 50000 {
		t.Fatalf("max want 50000 got %v", u.CreditMax)
	}
	if u.CreditAvailable != 80000 {
		t.Fatalf("available must stay 80000, got %v", u.CreditAvailable)
	}
	if u.CreditDebt != 30000 {
		t.Fatalf("debt must stay 30000, got %v", u.CreditDebt)
	}
}

// 未配置分界：全员按待释放 × 杠杆
func TestLegacy_CutoffUnset_FallsBackToCurrentMechanism(t *testing.T) {
	db := setupCreditTestDB(t)
	cfg := &types.SystemConfig{CreditLeverage: 5, CreditDirectRate: 0.5, CreditSmallMinPower: 1000, CreditLegacyMinPower: 10000}

	mustUser(t, db, &model.User{Username: "u", Power: 0})
	orderAt(t, db, 1, 100000, types.OrderZyz, time.Now().Add(-24*time.Hour))

	snap := maxOf(t, db, 1, cfg)
	if snap.Legacy {
		t.Fatal("legacy must be inactive without cutoff")
	}
	if snap.Max != 500000 {
		t.Fatalf("want 500000 got %v", snap.Max)
	}
}

func TestEvaluateCredit_Pure(t *testing.T) {
	p := CreditMaxParamsFrom(legacyCfg())

	cases := []struct {
		name     string
		split    InvestSplit
		wantMax  float64
		wantBase float64
		legacy   bool
		grant    bool
	}{
		{"VIP老+T后达标", InvestSplit{Pending: 110000, Before: 100000, After: 10000, AfterCounted: 10000, Total: 110000}, 100000, 50000, true, true},
		{"VIP老无新增", InvestSplit{Pending: 100000, Before: 100000, Total: 100000}, 50000, 50000, true, true},
		{"小额档", InvestSplit{Pending: 2000, Before: 2000, Total: 2000}, 10000, 0, false, false},
		{"新VIP", InvestSplit{Pending: 10000, After: 10000, AfterCounted: 10000, Total: 10000}, 50000, 0, false, true},
		{"无投入", InvestSplit{}, 0, 0, false, false},
		{"低于小额档", InvestSplit{Pending: 500, Total: 500}, 0, 0, false, false},
	}
	for _, c := range cases {
		got := EvaluateCredit(p, c.split)
		if got.Max != c.wantMax || got.Base != c.wantBase || got.Legacy != c.legacy || got.CanGrant != c.grant {
			t.Fatalf("%s: want max=%v base=%v legacy=%v grant=%v, got max=%v base=%v legacy=%v grant=%v",
				c.name, c.wantMax, c.wantBase, c.legacy, c.grant,
				got.Max, got.Base, got.Legacy, got.CanGrant)
		}
	}
}

// 老会员资格：T 前待释放 Before 须 ≥ VIP 门槛（出局单不进 Before）
func TestEvaluateCredit_LegacyNeedsVipPendingBefore(t *testing.T) {
	p := CreditMaxParamsFrom(legacyCfg())
	// T 前待释放仅 5000，总 pending 12000 → 非老会员，Max=pending×5
	got := EvaluateCredit(p, InvestSplit{Pending: 12000, Before: 5000, After: 7000, AfterCounted: 0, Total: 12000})
	if got.Legacy || got.Max != 60000 {
		t.Fatalf("want non-legacy 60000, got legacy=%v max=%v", got.Legacy, got.Max)
	}
	// T 前待释放 12000（全是 T 前在投）→ 老会员固定 5 万
	got = EvaluateCredit(p, InvestSplit{Pending: 12000, Before: 12000, Total: 12000})
	if !got.Legacy || got.Max != 50000 {
		t.Fatalf("want legacy 50000, got legacy=%v max=%v", got.Legacy, got.Max)
	}
	// 刘星：Before=0（T 前已出局），AfterCounted=10000 → 新会员 5 万
	got = EvaluateCredit(p, InvestSplit{Pending: 10000, Before: 0, After: 10000, AfterCounted: 10000, Total: 10000})
	if got.Legacy || got.Max != 50000 {
		t.Fatalf("liuxing case want non-legacy 50000, got legacy=%v max=%v", got.Legacy, got.Max)
	}
}
