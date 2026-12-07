package service

import (
	"fmt"
	"os"
	"testing"
	"time"

	"chatplus/core/types"
	"chatplus/store/model"

	"github.com/BurntSushi/toml"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

func openCreditMySQL(t *testing.T) *gorm.DB {
	t.Helper()
	if os.Getenv("CREDIT_MYSQL_IT") == "0" {
		t.Skip("CREDIT_MYSQL_IT=0")
	}
	type appCfg struct {
		MysqlDns string
	}
	var fileCfg appCfg
	if _, err := toml.DecodeFile("config.toml", &fileCfg); err != nil {
		if _, err2 := toml.DecodeFile("../config.toml", &fileCfg); err2 != nil {
			t.Fatalf("config: %v / %v", err, err2)
		}
	}
	db, err := gorm.Open(mysql.Open(fileCfg.MysqlDns), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
		NamingStrategy: schema.NamingStrategy{
			TablePrefix:   "chatgpt_",
			SingularTable: false,
		},
	})
	if err != nil {
		t.Fatalf("mysql: %v", err)
	}
	return db
}

func creditCleanupUsers(db *gorm.DB, names []string, orderNos []string) {
	var ids []uint
	_ = db.Model(&model.User{}).Where("username IN ?", names).Pluck("id", &ids)
	if len(ids) > 0 {
		_ = db.Unscoped().Where("user_id IN ?", ids).Delete(&model.PowerLog{}).Error
		_ = db.Unscoped().Where("user_id IN ?", ids).Delete(&model.Order{}).Error
		_ = db.Unscoped().Where("id IN ?", ids).Delete(&model.User{}).Error
	}
	if len(orderNos) > 0 {
		_ = db.Unscoped().Where("order_no IN ?", orderNos).Delete(&model.Order{}).Error
	}
}

// 完整闭环：直推加可用 → 授信报单给两人 → 余额不足 → 部分/全额还款 → Max/Available 不回补
//
//	go test ./service -run TestCreditClosedLoop_FullFlow -v -vet=off -count=1
func TestCreditClosedLoop_FullFlow(t *testing.T) {
	db := openCreditMySQL(t)
	sysCfg := loadSystemConfigFromDB(t, db)
	svc := NewCreditService(db)

	tag := fmt.Sprintf("ff%d", time.Now().Unix()%1e8)
	bossName := "__credit_ff_boss_" + tag
	childName := "__credit_ff_child_" + tag
	recv1Name := "__credit_ff_r1_" + tag
	recv2Name := "__credit_ff_r2_" + tag
	smallName := "__credit_ff_small_" + tag
	names := []string{bossName, childName, recv1Name, recv2Name, smallName}
	orders := []string{
		"FF-BOSS-" + tag, "FF-CHILD-" + tag,
		"FF-R1-" + tag, "FF-R2-" + tag, "FF-SMALL-" + tag,
	}
	// 不清理临时账号，方便后台查流水
	_ = creditCleanupUsers

	logCredit := func(step, who string, u model.User) {
		t.Logf("[%s] %-28s Max=%7.0f Avail=%7.0f Debt=%7.0f Power=%7.0f",
			step, who, u.CreditMax, u.CreditAvailable, u.CreditDebt, u.Power)
	}

	// ── A. boss 自投 1万 → Max=5万 ──
	boss := model.User{Username: bossName, Nickname: "ff-boss", Password: "x", Salt: "x", Status: true, Power: 20000, IsJh: 1}
	if err := db.Create(&boss).Error; err != nil {
		t.Fatal(err)
	}
	mustOrder(t, db, &model.Order{
		UserId: boss.Id, Username: bossName, OrderNo: orders[0],
		Status: types.OrderZyz, Sales: 10000, Power: 50000, NowPower: 50000, PayWay: "ff",
	})
	if err := svc.RecalcMax(db, boss.Id, sysCfg); err != nil {
		t.Fatal(err)
	}
	logCredit("A", "boss 自投后", loadUser(t, db, boss.Id))

	// ── B. 直推 child 投 2万 → boss 可用 +1万 ──
	child := model.User{Username: childName, Nickname: "ff-child", Password: "x", Salt: "x", Status: true, Power: 0, IsJh: 1, ZjFid: int(boss.Id)}
	if err := db.Create(&child).Error; err != nil {
		t.Fatal(err)
	}
	mustOrder(t, db, &model.Order{
		UserId: child.Id, Username: childName, OrderNo: orders[1],
		Status: types.OrderZyz, Sales: 20000, Power: 100000, NowPower: 100000, PayWay: "ff",
	})
	if err := svc.AfterInvest(db, loadUser(t, db, child.Id), 20000, sysCfg); err != nil {
		t.Fatal(err)
	}
	b := loadUser(t, db, boss.Id)
	c := loadUser(t, db, child.Id)
	logCredit("B", "boss 收直推奖后", b)
	logCredit("B", "child 自投后", c)
	if b.CreditAvailable != 10000 {
		t.Fatalf("boss avail want 10000 got %v", b.CreditAvailable)
	}
	if c.CreditMax != 100000 {
		t.Fatalf("child max want 100000 got %v", c.CreditMax)
	}

	// ── C. 小额档用户：不可接 Available ──
	small := model.User{Username: smallName, Nickname: "ff-small", Password: "x", Salt: "x", Status: true, Power: 0, IsJh: 1}
	if err := db.Create(&small).Error; err != nil {
		t.Fatal(err)
	}
	mustOrder(t, db, &model.Order{
		UserId: small.Id, Username: smallName, OrderNo: orders[4],
		Status: types.OrderZyz, Sales: 3000, Power: 15000, NowPower: 15000, PayWay: "ff",
	})
	if err := svc.GrantAvailableFromDirect(db, small.Id, 50000, sysCfg, "x"); err != nil {
		t.Fatal(err)
	}
	s := loadUser(t, db, small.Id)
	logCredit("C", "小额档被灌可用(应拒绝)", s)
	if s.CreditMax != 15000 || s.CreditAvailable != 0 {
		t.Fatalf("small want max=15000 avail=0 got max=%v avail=%v", s.CreditMax, s.CreditAvailable)
	}

	// ── D. 建两个收款人（boss 直推）──
	recv1 := model.User{Username: recv1Name, Nickname: "ff-r1", Password: "x", Salt: "x", Status: true, Power: 0, IsJh: 0, ZjFid: int(boss.Id)}
	recv2 := model.User{Username: recv2Name, Nickname: "ff-r2", Password: "x", Salt: "x", Status: true, Power: 0, IsJh: 0, ZjFid: int(boss.Id)}
	if err := db.Create(&recv1).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&recv2).Error; err != nil {
		t.Fatal(err)
	}

	// ── E. 授信报单 6000 给 recv1 ──
	t.Logf("[E] boss 授信报单 6000 → recv1")
	if err := svc.SpendForGift(db, boss.Id, bossName, 6000, orders[2], recv1Name, sysCfg); err != nil {
		t.Fatal(err)
	}
	mustOrder(t, db, &model.Order{
		UserId: recv1.Id, Username: recv1Name, OrderNo: orders[2],
		Status: types.OrderZyz, Sales: 6000, Power: 30000, NowPower: 30000, PayWay: "credit_gift",
	})
	if err := svc.AfterGift(db, loadUser(t, db, boss.Id), loadUser(t, db, recv1.Id), 6000, sysCfg); err != nil {
		t.Fatal(err)
	}
	b = loadUser(t, db, boss.Id)
	r1 := loadUser(t, db, recv1.Id)
	logCredit("E", "boss 报单recv1后", b)
	logCredit("E", "recv1", r1)
	// spend 6000: avail 10000→4000, debt=6000, max 50000→44000
	// AfterGift 直推奖 6000×0.5=3000 → avail=7000
	if b.CreditDebt != 6000 || b.CreditMax != 44000 || b.CreditAvailable != 7000 {
		t.Fatalf("after r1: want debt=6000 max=44000 avail=7000 got debt=%v max=%v avail=%v",
			b.CreditDebt, b.CreditMax, b.CreditAvailable)
	}
	if r1.CreditMax != 30000 { // 6000×5
		t.Fatalf("recv1 max want 30000 got %v", r1.CreditMax)
	}

	// ── F. 再报单 5000 给 recv2 ──
	t.Logf("[F] boss 授信报单 5000 → recv2")
	if err := svc.SpendForGift(db, boss.Id, bossName, 5000, orders[3], recv2Name, sysCfg); err != nil {
		t.Fatal(err)
	}
	mustOrder(t, db, &model.Order{
		UserId: recv2.Id, Username: recv2Name, OrderNo: orders[3],
		Status: types.OrderZyz, Sales: 5000, Power: 25000, NowPower: 25000, PayWay: "credit_gift",
	})
	if err := svc.AfterGift(db, loadUser(t, db, boss.Id), loadUser(t, db, recv2.Id), 5000, sysCfg); err != nil {
		t.Fatal(err)
	}
	b = loadUser(t, db, boss.Id)
	r2 := loadUser(t, db, recv2.Id)
	logCredit("F", "boss 报单recv2后", b)
	logCredit("F", "recv2", r2)
	// avail 7000-5000+2500=4500; debt=11000; max=44000-5000=39000
	if b.CreditDebt != 11000 || b.CreditMax != 39000 || b.CreditAvailable != 4500 {
		t.Fatalf("after r2: want debt=11000 max=39000 avail=4500 got debt=%v max=%v avail=%v",
			b.CreditDebt, b.CreditMax, b.CreditAvailable)
	}
	if r2.CreditMax != 25000 {
		t.Fatalf("recv2 max want 25000 got %v", r2.CreditMax)
	}

	// ── G. 可用不足应失败 ──
	t.Logf("[G] 尝试超额报单 10000（可用仅 4500）")
	err := svc.SpendForGift(db, boss.Id, bossName, 10000, "FF-FAIL-"+tag, "x", sysCfg)
	if err == nil {
		t.Fatal("expected insufficient credit")
	}
	t.Logf("    预期失败: %v", err)
	b = loadUser(t, db, boss.Id)
	if b.CreditAvailable != 4500 || b.CreditDebt != 11000 {
		t.Fatalf("state must unchanged after fail, avail=%v debt=%v", b.CreditAvailable, b.CreditDebt)
	}

	// ── H. 部分还款 3000：Debt↓ Power↓，Available/Max 不回补 ──
	t.Logf("[H] 部分还款 3000")
	availBefore, maxBefore := b.CreditAvailable, b.CreditMax
	powerBefore := b.Power
	_ = db.Model(&model.User{}).Where("id = ?", boss.Id).UpdateColumn("power", gorm.Expr("power + ?", 3000))
	repay, err := svc.RepayFromIncome(db, boss.Id, bossName, 3000, "FF-REPAY1-"+tag)
	if err != nil {
		t.Fatal(err)
	}
	if repay != 3000 {
		t.Fatalf("repay want 3000 got %v", repay)
	}
	b = loadUser(t, db, boss.Id)
	logCredit("H", "boss 部分还款后", b)
	if b.CreditDebt != 8000 {
		t.Fatalf("debt want 8000 got %v", b.CreditDebt)
	}
	if b.CreditAvailable != availBefore {
		t.Fatalf("avail must NOT restore, %v→%v", availBefore, b.CreditAvailable)
	}
	if b.CreditMax != maxBefore {
		t.Fatalf("max must NOT restore on repay, %v→%v", maxBefore, b.CreditMax)
	}
	if b.Power != powerBefore {
		t.Fatalf("power should back to %v got %v", powerBefore, b.Power)
	}

	// ── I. 再入账还清剩余 8000 ──
	t.Logf("[I] 全额还清剩余债务 8000")
	_ = db.Model(&model.User{}).Where("id = ?", boss.Id).UpdateColumn("power", gorm.Expr("power + ?", 10000))
	repay, err = svc.RepayFromIncome(db, boss.Id, bossName, 10000, "FF-REPAY2-"+tag)
	if err != nil {
		t.Fatal(err)
	}
	if repay != 8000 {
		t.Fatalf("repay want 8000 got %v", repay)
	}
	b = loadUser(t, db, boss.Id)
	logCredit("I", "boss 还清后", b)
	if b.CreditDebt != 0 {
		t.Fatalf("debt want 0 got %v", b.CreditDebt)
	}
	if b.CreditAvailable != availBefore {
		t.Fatalf("avail still not restore, got %v", b.CreditAvailable)
	}
	if b.CreditMax != maxBefore {
		t.Fatalf("max still not restore, got %v", b.CreditMax)
	}
	// 入账 10000 还 8000 → power = powerBefore + 2000
	if b.Power != powerBefore+2000 {
		t.Fatalf("power want %v got %v", powerBefore+2000, b.Power)
	}

	// ── J. 无债务再还款 → 0 ──
	repay, err = svc.RepayFromIncome(db, boss.Id, bossName, 100, "FF-REPAY3-"+tag)
	if err != nil || repay != 0 {
		t.Fatalf("no-debt repay want 0 got %v err=%v", repay, err)
	}

	// ── K. 流水统计 ──
	var spendN, grantN, repayN int64
	_ = db.Model(&model.PowerLog{}).Where("user_id = ? AND model = ?", boss.Id, CreditLogModelSpend).Count(&spendN)
	_ = db.Model(&model.PowerLog{}).Where("user_id = ? AND model = ?", boss.Id, CreditLogModelGrant).Count(&grantN)
	_ = db.Model(&model.PowerLog{}).Where("user_id = ? AND model = ?", boss.Id, CreditLogModelRepay).Count(&repayN)
	t.Logf("[K] 流水 spend=%d grant=%d repay=%d", spendN, grantN, repayN)
	if spendN != 2 || repayN != 2 || grantN < 3 {
		// grant: child直推1 + recv1直推1 + recv2直推1 = 3
		t.Fatalf("logs want spend=2 repay=2 grant>=3 got spend=%d repay=%d grant=%d", spendN, repayN, grantN)
	}

	t.Logf("[OK] 全流程通过：直推加可用 / 双人授信报单 / 超额拒绝 / 部分+全额还款不回补 Max·Available")
	t.Logf("[KEEP] 临时账号已保留: %v | boss=%d child=%d recv1=%d recv2=%d small=%d",
		names, boss.Id, child.Id, recv1.Id, recv2.Id, small.Id)
}

// 真实有可用额度的用户：只读快照 + 模拟「若报单」前后对照（不真实扣生产用户）
//
//	go test ./service -run TestCreditRealUsers_WithAvailable -v -vet=off -count=1
func TestCreditRealUsers_WithAvailable(t *testing.T) {
	db := openCreditMySQL(t)
	sysCfg := loadSystemConfigFromDB(t, db)
	svc := NewCreditService(db)

	var users []model.User
	if err := db.Where("credit_available > 0 OR credit_debt > 0").
		Order("credit_available DESC").
		Limit(10).
		Find(&users).Error; err != nil {
		t.Fatal(err)
	}
	if len(users) == 0 {
		t.Log("无 Available/Debt>0 的真实用户，跳过抽样（可用临时闭环覆盖）")
		return
	}

	t.Logf("──── 真实有授信余额用户 n=%d ────", len(users))
	for _, u := range users {
		before := u
		snap, err := svc.RecalcMaxAndSnapshot(db, u.Id, sysCfg)
		if err != nil {
			t.Fatalf("user %d recalc: %v", u.Id, err)
		}
		after := loadUser(t, db, u.Id)
		t.Logf("id=%-5d %-14s max %7.0f→%-7.0f avail=%7.0f debt=%7.0f pending=%.0f grant=%v",
			after.Id, truncate(after.Username, 14), before.CreditMax, after.CreditMax,
			after.CreditAvailable, after.CreditDebt, snap.Pending, snap.CanGrant)
		if absf(after.CreditAvailable-before.CreditAvailable) > 1e-6 || absf(after.CreditDebt-before.CreditDebt) > 1e-6 {
			t.Fatalf("user %d avail/debt must not change on recalc", u.Id)
		}
		// 可报单空间提示
		if after.CreditAvailable > 0 {
			t.Logf("       → 可授信报单上限(按可用)=%.0f；报单后 Debt+=该额，Max 按消耗下调，还款不回补可用", after.CreditAvailable)
		}
	}
}
