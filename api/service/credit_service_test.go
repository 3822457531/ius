package service

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"chatplus/core/types"
	"chatplus/store/model"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// creditTestDBSeq 保证每个测试拿独立的内存库名。
// 不能只靠 time.Now().UnixNano()：Windows 时钟精度约 15ms，相邻测试会撞名，
// 共享 cache=shared 的库会让彼此的用户/订单互相污染。
var creditTestDBSeq int64

func setupCreditTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	seq := atomic.AddInt64(&creditTestDBSeq, 1)
	dsn := fmt.Sprintf("file:credit_test_%d_%d?mode=memory&cache=shared", time.Now().UnixNano(), seq)
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.User{}, &model.Order{}, &model.PowerLog{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

func creditCfg() *types.SystemConfig {
	return &types.SystemConfig{
		CreditLeverage:       5,
		CreditDirectRate:     0.5,
		CreditTeamRate:       0.1,
		CreditSmallMinPower:  1000,
		CreditLegacyMinPower: 10000,
	}
}

func mustUser(t *testing.T, db *gorm.DB, u *model.User) {
	t.Helper()
	if err := db.Create(u).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
}

func mustOrder(t *testing.T, db *gorm.DB, o *model.Order) {
	t.Helper()
	if err := db.Create(o).Error; err != nil {
		t.Fatalf("create order: %v", err)
	}
}

func loadUser(t *testing.T, db *gorm.DB, id uint) model.User {
	t.Helper()
	var u model.User
	if err := db.First(&u, id).Error; err != nil {
		t.Fatalf("load user %d: %v", id, err)
	}
	return u
}

func TestRecalcMax_FromSelfInvest(t *testing.T) {
	db := setupCreditTestDB(t)
	svc := NewCreditService(db)
	mustUser(t, db, &model.User{Username: "boss", Power: 1000})
	mustOrder(t, db, &model.Order{
		UserId: 1, Username: "boss", OrderNo: "o1",
		Status: types.OrderZyz, Sales: 10000, Power: 50000, NowPower: 50000,
	})

	if err := svc.RecalcMax(db, 1, creditCfg()); err != nil {
		t.Fatal(err)
	}
	u := loadUser(t, db, 1)
	if u.CreditMax != 50000 {
		t.Fatalf("CreditMax want 50000 got %v", u.CreditMax)
	}
	if u.CreditAvailable != 0 {
		t.Fatalf("CreditAvailable want 0 got %v", u.CreditAvailable)
	}
}

func TestGrantAvailable_NotCappedByMax(t *testing.T) {
	db := setupCreditTestDB(t)
	svc := NewCreditService(db)
	mustUser(t, db, &model.User{Username: "boss", Power: 1000})
	mustOrder(t, db, &model.Order{
		UserId: 1, Username: "boss", OrderNo: "o1",
		Status: types.OrderZyz, Sales: 10000, Power: 50000, NowPower: 50000,
	})
	if err := svc.RecalcMax(db, 1, creditCfg()); err != nil {
		t.Fatal(err)
	}

	// 直推 10万 → 50% = 5万
	if err := svc.GrantAvailableFromDirect(db, 1, 100000, creditCfg(), "down1"); err != nil {
		t.Fatal(err)
	}
	u := loadUser(t, db, 1)
	if u.CreditAvailable != 50000 {
		t.Fatalf("after 10w invest avail want 50000 got %v", u.CreditAvailable)
	}

	// 再投 20万 → 再加 10万，不受 Max 封顶
	if err := svc.GrantAvailableFromDirect(db, 1, 200000, creditCfg(), "down2"); err != nil {
		t.Fatal(err)
	}
	u = loadUser(t, db, 1)
	if u.CreditAvailable != 150000 {
		t.Fatalf("avail want 150000 got %v", u.CreditAvailable)
	}
	if u.CreditMax != 50000 {
		t.Fatalf("max should stay 50000 got %v", u.CreditMax)
	}
}

func TestGrantAvailable_SmallTierBlocked(t *testing.T) {
	db := setupCreditTestDB(t)
	svc := NewCreditService(db)
	mustUser(t, db, &model.User{Username: "small", Power: 0})
	mustOrder(t, db, &model.Order{
		UserId: 1, Username: "small", OrderNo: "s1",
		Status: types.OrderZyz, Sales: 5000, Power: 25000, NowPower: 25000,
	})
	if err := svc.GrantAvailableFromDirect(db, 1, 100000, creditCfg(), "down"); err != nil {
		t.Fatal(err)
	}
	u := loadUser(t, db, 1)
	if u.CreditAvailable != 0 {
		t.Fatalf("small tier must not receive avail, got %v", u.CreditAvailable)
	}
	if u.CreditMax != 25000 {
		t.Fatalf("small tier max want 25000 got %v", u.CreditMax)
	}
}

func TestRecalcMax_GiftAndCreditGiftCount(t *testing.T) {
	db := setupCreditTestDB(t)
	svc := NewCreditService(db)
	mustUser(t, db, &model.User{Username: "recv", Power: 0})
	mustOrder(t, db, &model.Order{
		UserId: 1, Username: "recv", OrderNo: "g1",
		Status: types.OrderZyz, PayWay: "gift", Sales: 10000, Power: 50000, NowPower: 50000,
	})
	mustOrder(t, db, &model.Order{
		UserId: 1, Username: "recv", OrderNo: "s1",
		Status: types.OrderZyz, PayWay: "gift", Sales: 1000, Power: 5000, NowPower: 5000,
	})
	if err := svc.RecalcMax(db, 1, creditCfg()); err != nil {
		t.Fatal(err)
	}
	// pending=11000 → VIP → 11000×5
	if u := loadUser(t, db, 1); u.CreditMax != 55000 {
		t.Fatalf("gift orders must raise max, want 55000 got %v", u.CreditMax)
	}
}

func TestGrantAvailableFromTeam(t *testing.T) {
	db := setupCreditTestDB(t)
	svc := NewCreditService(db)
	mustUser(t, db, &model.User{Username: "boss", Power: 0})
	mustOrder(t, db, &model.Order{
		UserId: 1, Username: "boss", OrderNo: "o1",
		Status: types.OrderZyz, Sales: 10000, Power: 50000, NowPower: 50000,
	})
	if err := svc.GrantAvailableFromTeam(db, 1, 20000, creditCfg(), "child"); err != nil {
		t.Fatal(err)
	}
	u := loadUser(t, db, 1)
	if u.CreditAvailable != 2000 { // 20000×0.1
		t.Fatalf("team avail want 2000 got %v", u.CreditAvailable)
	}
}

func TestSpendForGift_DebtAndNoRestoreOnRepay(t *testing.T) {
	db := setupCreditTestDB(t)
	svc := NewCreditService(db)
	mustUser(t, db, &model.User{
		Username: "boss", Power: 1000,
		CreditMax: 50000, CreditAvailable: 50000, CreditDebt: 0,
	})
	// 自投 1 万 → 基数 Max=5 万；报单消耗会从 Max 再扣
	mustOrder(t, db, &model.Order{
		UserId: 1, Username: "boss", OrderNo: "boss-self",
		Status: types.OrderZyz, Sales: 10000, Power: 50000, NowPower: 50000,
	})

	if err := svc.SpendForGift(db, 1, "boss", 20000, "ORD-C1", "recv", creditCfg()); err != nil {
		t.Fatal(err)
	}
	u := loadUser(t, db, 1)
	if u.CreditAvailable != 30000 {
		t.Fatalf("avail want 30000 got %v", u.CreditAvailable)
	}
	if u.CreditDebt != 20000 {
		t.Fatalf("debt want 20000 got %v", u.CreditDebt)
	}
	// 用掉 2 万额度 → Max 同步扣到 3 万
	if u.CreditMax != 30000 {
		t.Fatalf("max want 30000 got %v", u.CreditMax)
	}

	// 收益入账后还款：先模拟入账 +100，再还款
	if err := db.Model(&model.User{}).Where("id = ?", 1).
		UpdateColumn("power", gorm.Expr("power + ?", 100)).Error; err != nil {
		t.Fatal(err)
	}
	repay, err := svc.RepayFromIncome(db, 1, "boss", 100, "ORD-INCOME")
	if err != nil {
		t.Fatal(err)
	}
	if repay != 100 {
		t.Fatalf("repay want 100 got %v", repay)
	}
	u = loadUser(t, db, 1)
	if u.CreditDebt != 19900 {
		t.Fatalf("debt want 19900 got %v", u.CreditDebt)
	}
	// 方案 A：还款不回补可用额度
	if u.CreditAvailable != 30000 {
		t.Fatalf("avail must NOT restore, want 30000 got %v", u.CreditAvailable)
	}
	if u.Power != 1000 { // 1000+100-100
		t.Fatalf("power want 1000 got %v", u.Power)
	}

	var repayLog int64
	db.Model(&model.PowerLog{}).Where("user_id = ? AND model = ?", 1, CreditLogModelRepay).Count(&repayLog)
	if repayLog != 1 {
		t.Fatalf("expect 1 repay log, got %d", repayLog)
	}
	var spendLog int64
	db.Model(&model.PowerLog{}).Where("user_id = ? AND model = ?", 1, CreditLogModelSpend).Count(&spendLog)
	if spendLog != 1 {
		t.Fatalf("expect 1 spend log, got %d", spendLog)
	}
}

func TestSpendForGift_Insufficient(t *testing.T) {
	db := setupCreditTestDB(t)
	svc := NewCreditService(db)
	mustUser(t, db, &model.User{
		Username: "boss", Power: 100,
		CreditMax: 5000, CreditAvailable: 1000, CreditDebt: 0,
	})
	err := svc.SpendForGift(db, 1, "boss", 2000, "ORD-X", "recv", creditCfg())
	if err == nil {
		t.Fatal("expected insufficient error")
	}
	u := loadUser(t, db, 1)
	if u.CreditAvailable != 1000 || u.CreditDebt != 0 {
		t.Fatalf("state should unchanged, avail=%v debt=%v", u.CreditAvailable, u.CreditDebt)
	}
}

func TestRepayFromIncome_NoDebt(t *testing.T) {
	db := setupCreditTestDB(t)
	svc := NewCreditService(db)
	mustUser(t, db, &model.User{Username: "boss", Power: 500, CreditDebt: 0})
	repay, err := svc.RepayFromIncome(db, 1, "boss", 50, "x")
	if err != nil {
		t.Fatal(err)
	}
	if repay != 0 {
		t.Fatalf("want 0 repay got %v", repay)
	}
	u := loadUser(t, db, 1)
	if u.Power != 500 {
		t.Fatalf("power should unchanged got %v", u.Power)
	}
}

func TestRepayFromIncome_PartialAndFull(t *testing.T) {
	db := setupCreditTestDB(t)
	svc := NewCreditService(db)
	mustUser(t, db, &model.User{
		Username: "boss", Power: 0,
		CreditAvailable: 0, CreditDebt: 80, CreditMax: 50000,
	})
	// 入账 100，债务只有 80 → 还 80，余额剩 20
	_ = db.Model(&model.User{}).Where("id = ?", 1).UpdateColumn("power", 100)
	repay, err := svc.RepayFromIncome(db, 1, "boss", 100, "full")
	if err != nil {
		t.Fatal(err)
	}
	if repay != 80 {
		t.Fatalf("repay want 80 got %v", repay)
	}
	u := loadUser(t, db, 1)
	if u.CreditDebt != 0 {
		t.Fatalf("debt want 0 got %v", u.CreditDebt)
	}
	if u.Power != 20 {
		t.Fatalf("power want 20 got %v", u.Power)
	}
	if u.CreditAvailable != 0 {
		t.Fatalf("avail still 0, got %v", u.CreditAvailable)
	}
}

func TestRecalcMax_SmallPendingShowsLeverage(t *testing.T) {
	db := setupCreditTestDB(t)
	svc := NewCreditService(db)
	mustUser(t, db, &model.User{Username: "u", Power: 1000})
	mustOrder(t, db, &model.Order{
		UserId: 1, Username: "u", OrderNo: "small-1",
		Status: types.OrderZyz, Sales: 3000, Power: 15000, NowPower: 15000,
	})
	if err := svc.RecalcMax(db, 1, creditCfg()); err != nil {
		t.Fatal(err)
	}
	if u := loadUser(t, db, 1); u.CreditMax != 15000 {
		t.Fatalf("small pending max want 15000 got %v", u.CreditMax)
	}
	mustOrder(t, db, &model.Order{
		UserId: 1, Username: "u", OrderNo: "big-1",
		Status: types.OrderZyz, Sales: 10000, Power: 50000, NowPower: 50000,
	})
	if err := svc.RecalcMax(db, 1, creditCfg()); err != nil {
		t.Fatal(err)
	}
	// pending=13000 → VIP → 13000×5
	if u := loadUser(t, db, 1); u.CreditMax != 65000 {
		t.Fatalf("vip pending max want 65000 got %v", u.CreditMax)
	}
}

func TestAdminAdjustCredit_SetsFloor(t *testing.T) {
	db := setupCreditTestDB(t)
	svc := NewCreditService(db)
	mustUser(t, db, &model.User{Username: "u", Power: 0})
	maxV, availV := 88888.0, 12345.0
	if err := svc.AdminAdjustCredit(db, 1, 99, &maxV, &availV); err != nil {
		t.Fatal(err)
	}
	u := loadUser(t, db, 1)
	if u.CreditMax != 88888 || u.CreditMaxFloor != 88888 || u.CreditAvailable != 12345 {
		t.Fatalf("got max=%v floor=%v avail=%v", u.CreditMax, u.CreditMaxFloor, u.CreditAvailable)
	}
	// 无待释放时公式为 0，但 Floor 保底
	if err := svc.RecalcMax(db, 1, creditCfg()); err != nil {
		t.Fatal(err)
	}
	if u = loadUser(t, db, 1); u.CreditMax != 88888 {
		t.Fatalf("admin floor must keep max 88888 got %v", u.CreditMax)
	}
}

func TestAfterInvest_UpdatesSelfAndSuperior(t *testing.T) {
	db := setupCreditTestDB(t)
	svc := NewCreditService(db)

	mustUser(t, db, &model.User{Username: "boss", Power: 100}) // id=1
	mustOrder(t, db, &model.Order{
		UserId: 1, Username: "boss", OrderNo: "boss-o1",
		Status: types.OrderZyz, Sales: 10000, Power: 50000, NowPower: 50000,
	})
	if err := svc.RecalcMax(db, 1, creditCfg()); err != nil {
		t.Fatal(err)
	}

	mustUser(t, db, &model.User{Username: "child", Power: 0, ZjFid: 1}) // id=2
	mustOrder(t, db, &model.Order{
		UserId: 2, Username: "child", OrderNo: "child-o1",
		Status: types.OrderZyz, Sales: 20000, Power: 100000, NowPower: 100000,
	})

	child := loadUser(t, db, 2)
	if err := svc.AfterInvest(db, child, 20000, creditCfg()); err != nil {
		t.Fatal(err)
	}

	boss := loadUser(t, db, 1)
	// 20000 * 0.5 = 10000 可用
	if boss.CreditAvailable != 10000 {
		t.Fatalf("boss avail want 10000 got %v", boss.CreditAvailable)
	}
	if boss.CreditMax != 50000 {
		t.Fatalf("boss max want 50000 got %v", boss.CreditMax)
	}

	child = loadUser(t, db, 2)
	// 自投 2万 ×5 = 最大 10万
	if child.CreditMax != 100000 {
		t.Fatalf("child max want 100000 got %v", child.CreditMax)
	}
}

// 授信报单：可用额度只给收款人的直推上级；隔代付款人不拿额度；收款人 Max 不因授信单增加。
// 链：giver(1) → mid(2) → receiver(3)；giver 给孙代 receiver 报单。
func TestAfterGift_TopupGoesToDirectReferrer(t *testing.T) {
	db := setupCreditTestDB(t)
	svc := NewCreditService(db)

	mustUser(t, db, &model.User{Username: "giver", Power: 0})    // id=1
	mustUser(t, db, &model.User{Username: "mid", ZjFid: 1})      // id=2
	mustUser(t, db, &model.User{Username: "receiver", ZjFid: 2}) // id=3

	// mid 自投 1万 → max=5万，才能承接可用额度
	mustOrder(t, db, &model.Order{
		UserId: 2, Username: "mid", OrderNo: "m-o1",
		Status: types.OrderZyz, Sales: 10000, Power: 50000, NowPower: 50000,
	})
	if err := svc.RecalcMax(db, 2, creditCfg()); err != nil {
		t.Fatal(err)
	}

	giver := loadUser(t, db, 1)
	receiver := loadUser(t, db, 3)

	mustOrder(t, db, &model.Order{
		UserId: 3, Username: "receiver", OrderNo: "r-o1",
		Status: types.OrderZyz, PayWay: "credit_gift", Sales: 20000, Power: 100000, NowPower: 100000,
	})
	if err := svc.AfterGift(db, giver, receiver, 20000, creditCfg()); err != nil {
		t.Fatal(err)
	}

	if g := loadUser(t, db, 1); g.CreditAvailable != 0 {
		t.Fatalf("隔代付款人不应获得额度，got %v", g.CreditAvailable)
	}
	// 直推 mid：20000×0.5=10000
	if mid := loadUser(t, db, 2); mid.CreditAvailable != 10000 {
		t.Fatalf("直推上级 avail want 10000 got %v", mid.CreditAvailable)
	}
	// credit_gift 计入收款人待释放 → Max=20000×5
	if r := loadUser(t, db, 3); r.CreditMax != 100000 {
		t.Fatalf("receiver max want 100000 got %v", r.CreditMax)
	}
}

func TestAfterGift_TopupToDirectReferrer(t *testing.T) {
	db := setupCreditTestDB(t)
	svc := NewCreditService(db)

	mustUser(t, db, &model.User{Username: "giver"})             // id=1
	mustUser(t, db, &model.User{Username: "receiver", ZjFid: 1}) // id=2

	mustOrder(t, db, &model.Order{
		UserId: 1, Username: "giver", OrderNo: "g-o1",
		Status: types.OrderZyz, Sales: 10000, Power: 50000, NowPower: 50000,
	})

	giver := loadUser(t, db, 1)
	receiver := loadUser(t, db, 2)
	mustOrder(t, db, &model.Order{
		UserId: 2, Username: "receiver", OrderNo: "r-o1",
		Status: types.OrderZyz, PayWay: "credit_gift", Sales: 20000, Power: 100000, NowPower: 100000,
	})

	if err := svc.AfterGift(db, giver, receiver, 20000, creditCfg()); err != nil {
		t.Fatal(err)
	}

	if g := loadUser(t, db, 1); g.CreditAvailable != 10000 {
		t.Fatalf("直推 avail want 10000 got %v", g.CreditAvailable)
	}
	if r := loadUser(t, db, 2); r.CreditMax != 100000 {
		t.Fatalf("receiver max want 100000 (credit_gift 计入) got %v", r.CreditMax)
	}
}

func TestCreditConfigDefaults(t *testing.T) {
	cfg := types.SystemConfig{}
	if cfg.CreditLeverageOrDefault() != 2 {
		t.Fatalf("leverage default want 2")
	}
	if cfg.CreditDirectRateOrDefault() != 0.5 {
		t.Fatalf("rate default want 0.5")
	}
	cfg.CreditDirectRate = 2
	if cfg.CreditDirectRateOrDefault() != 1 {
		t.Fatalf("rate >1 should clamp to 1")
	}
	if cfg.CreditSmallMinPowerOrDefault() != 1000 {
		t.Fatalf("small min default want 1000")
	}
}

func TestWipeCreditHistoryOnce_Idempotent(t *testing.T) {
	db := setupCreditTestDB(t)
	svc := NewCreditService(db)
	mustUser(t, db, &model.User{Username: "u", CreditMax: 100, CreditAvailable: 50, CreditDebt: 10, CreditMaxFloor: 100})
	if err := db.Create(&model.PowerLog{
		UserId: 1, Username: "u", Type: types.PowerCredit, Amount: 50,
		Balance: 50, Mark: types.PowerAdd, Model: CreditLogModelGrant, CreatedAt: time.Now(),
	}).Error; err != nil {
		t.Fatal(err)
	}

	wiped, _, _, err := svc.WipeCreditHistoryOnce()
	if err != nil || !wiped {
		t.Fatalf("first wipe want true, got wiped=%v err=%v", wiped, err)
	}
	u := loadUser(t, db, 1)
	if u.CreditMax != 0 || u.CreditAvailable != 0 || u.CreditDebt != 0 || u.CreditMaxFloor != 0 {
		t.Fatalf("fields must be 0: %+v", u)
	}
	var creditLogs int64
	db.Unscoped().Model(&model.PowerLog{}).Where("type = ?", types.PowerCredit).Count(&creditLogs)
	if creditLogs != 0 {
		t.Fatalf("credit logs want 0 got %d", creditLogs)
	}

	wiped, _, _, err = svc.WipeCreditHistoryOnce()
	if err != nil || wiped {
		t.Fatalf("second wipe must skip, wiped=%v err=%v", wiped, err)
	}
}
