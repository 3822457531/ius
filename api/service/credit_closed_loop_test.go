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

// 真实库闭环：授信可用 → 给下级授信报单 → 对比 Max/Available/Debt
//
//	go test ./service -run TestCreditClosedLoop_GiftSpend -v -vet=off -count=1
func TestCreditClosedLoop_GiftSpend(t *testing.T) {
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

	tag := fmt.Sprintf("cl%d", time.Now().Unix()%1e8)
	giverName := "__credit_cl_giver_" + tag
	recvName := "__credit_cl_recv_" + tag
	orderNos := []string{"CL-SELF-" + tag, "CL-GIFT-" + tag}

	cleanup := func() {
		var ids []uint
		_ = db.Model(&model.User{}).Where("username IN ?", []string{giverName, recvName}).Pluck("id", &ids)
		if len(ids) > 0 {
			_ = db.Unscoped().Where("user_id IN ?", ids).Delete(&model.PowerLog{}).Error
			_ = db.Unscoped().Where("user_id IN ?", ids).Delete(&model.Order{}).Error
			_ = db.Unscoped().Where("order_no IN ?", orderNos).Delete(&model.Order{}).Error
			_ = db.Unscoped().Where("id IN ?", ids).Delete(&model.User{}).Error
		}
	}
	// 不清理临时账号，方便后台查流水；每次 tag 唯一避免撞名
	_ = cleanup

	sysCfg := loadSystemConfigFromDB(t, db)
	svc := NewCreditService(db)

	// ── 1) 建赠送人：自投 1 万 → Max=5 万；再灌 2 万可用 ──
	giver := model.User{
		Username: giverName, Nickname: "cl-giver", Password: "x", Salt: "x",
		Status: true, Power: 5000, IsJh: 1,
	}
	if err := db.Create(&giver).Error; err != nil {
		t.Fatalf("create giver: %v", err)
	}
	if err := db.Create(&model.Order{
		UserId: giver.Id, Username: giverName, OrderNo: orderNos[0],
		Status: types.OrderZyz, Sales: 10000, Power: 50000, NowPower: 50000, PayWay: "cl",
		Subject: "闭环自投",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.RecalcMax(db, giver.Id, sysCfg); err != nil {
		t.Fatal(err)
	}
	availSeed := 20000.0
	if err := svc.AdminAdjustCredit(db, giver.Id, 0, nil, &availSeed); err != nil {
		t.Fatal(err)
	}

	recv := model.User{
		Username: recvName, Nickname: "cl-recv", Password: "x", Salt: "x",
		Status: true, Power: 0, IsJh: 0, ZjFid: int(giver.Id),
	}
	if err := db.Create(&recv).Error; err != nil {
		t.Fatalf("create recv: %v", err)
	}

	g0 := loadUser(t, db, giver.Id)
	r0 := loadUser(t, db, recv.Id)
	t.Logf("[1] 准备完毕")
	t.Logf("    赠送人 %s id=%d  Max=%.0f Available=%.0f Debt=%.0f", giverName, g0.Id, g0.CreditMax, g0.CreditAvailable, g0.CreditDebt)
	t.Logf("    收款人 %s id=%d  Max=%.0f Available=%.0f Debt=%.0f", recvName, r0.Id, r0.CreditMax, r0.CreditAvailable, r0.CreditDebt)

	if g0.CreditMax != 50000 || g0.CreditAvailable != 20000 || g0.CreditDebt != 0 {
		t.Fatalf("giver prep want max=50000 avail=20000 debt=0, got max=%v avail=%v debt=%v",
			g0.CreditMax, g0.CreditAvailable, g0.CreditDebt)
	}

	// ── 2) 授信报单 1 万：扣可用 + 加待还 + Max 扣消耗 ──
	spendAmt := 10000.0
	t.Logf("[2] 授信报单 SpendForGift amount=%.0f → %s", spendAmt, recvName)
	if err := svc.SpendForGift(db, giver.Id, giverName, spendAmt, orderNos[1], recvName, sysCfg); err != nil {
		t.Fatalf("SpendForGift: %v", err)
	}
	g1 := loadUser(t, db, giver.Id)
	t.Logf("    报单后赠送人 Max=%.0f Available=%.0f Debt=%.0f", g1.CreditMax, g1.CreditAvailable, g1.CreditDebt)
	t.Logf("    Δ Max=%.0f  Δ Available=%.0f  Δ Debt=%.0f",
		g1.CreditMax-g0.CreditMax, g1.CreditAvailable-g0.CreditAvailable, g1.CreditDebt-g0.CreditDebt)

	if g1.CreditAvailable != 10000 {
		t.Fatalf("after spend avail want 10000 got %v", g1.CreditAvailable)
	}
	if g1.CreditDebt != 10000 {
		t.Fatalf("after spend debt want 10000 got %v", g1.CreditDebt)
	}
	// 基数 5 万 − 消耗 1 万 = Max 4 万
	if g1.CreditMax != 40000 {
		t.Fatalf("after spend max want 40000 got %v", g1.CreditMax)
	}

	// ── 3) 收款人落 credit_gift 在投单 + AfterGift（抬收款人 Max，直推上级再拿 50% 可用）──
	if err := db.Create(&model.Order{
		UserId: recv.Id, Username: recvName, OrderNo: orderNos[1],
		Status: types.OrderZyz, Sales: spendAmt, Power: spendAmt * 5, NowPower: spendAmt * 5,
		PayWay: "credit_gift", Subject: fmt.Sprintf("授信报单：%.0f", spendAmt),
	}).Error; err != nil {
		t.Fatal(err)
	}
	giverReloaded := loadUser(t, db, giver.Id)
	recvReloaded := loadUser(t, db, recv.Id)
	t.Logf("[3] AfterGift：刷新收款人 Max，并给直推上级加可用(%.0f×%.2f)", spendAmt, sysCfg.CreditDirectRateOrDefault())
	if err := svc.AfterGift(db, giverReloaded, recvReloaded, spendAmt, sysCfg); err != nil {
		t.Fatalf("AfterGift: %v", err)
	}

	g2 := loadUser(t, db, giver.Id)
	r2 := loadUser(t, db, recv.Id)
	t.Logf("    赠送人最终 Max=%.0f Available=%.0f Debt=%.0f", g2.CreditMax, g2.CreditAvailable, g2.CreditDebt)
	t.Logf("    收款人最终 Max=%.0f Available=%.0f Debt=%.0f", r2.CreditMax, r2.CreditAvailable, r2.CreditDebt)

	// 收款人：credit_gift 1 万计入 → Max=5 万；自己 Available 仍为 0
	if r2.CreditMax != 50000 {
		t.Fatalf("receiver max want 50000 got %v", r2.CreditMax)
	}
	if r2.CreditAvailable != 0 {
		t.Fatalf("receiver avail want 0 got %v", r2.CreditAvailable)
	}
	if r2.CreditDebt != 0 {
		t.Fatalf("receiver debt want 0 got %v", r2.CreditDebt)
	}

	// 赠送人：Spend 后 avail=10000，AfterGift 再获直推奖 10000×0.5=5000 → avail=15000
	// Debt 仍 10000；Max 仍 40000（自投基数 − 消耗，不受下级单影响）
	wantAvail := 15000.0
	if g2.CreditAvailable != wantAvail {
		t.Fatalf("giver final avail want %.0f got %v (spend后退回直推奖)", wantAvail, g2.CreditAvailable)
	}
	if g2.CreditDebt != 10000 {
		t.Fatalf("giver final debt want 10000 got %v", g2.CreditDebt)
	}
	if g2.CreditMax != 40000 {
		t.Fatalf("giver final max want 40000 got %v", g2.CreditMax)
	}

	// ── 4) 流水：报单 1 笔 + 直推可用增加 ≥1 ──
	var spendN, grantN int64
	_ = db.Model(&model.PowerLog{}).Where("user_id = ? AND model = ?", giver.Id, CreditLogModelSpend).Count(&spendN)
	_ = db.Model(&model.PowerLog{}).Where("user_id = ? AND model = ?", giver.Id, CreditLogModelGrant).Count(&grantN)
	t.Logf("[4] 流水 spend=%d grant=%d", spendN, grantN)
	if spendN != 1 {
		t.Fatalf("spend logs want 1 got %d", spendN)
	}
	if grantN < 1 {
		t.Fatalf("grant logs want >=1 got %d", grantN)
	}

	// ── 5) 对照真实用户冯20：只读重算，不改动其 Available/Debt ──
	var feng model.User
	if err := db.Where("id = ?", 6791).First(&feng).Error; err != nil {
		t.Logf("[5] skip 冯20: %v", err)
	} else {
		beforeMax, beforeAvail, beforeDebt := feng.CreditMax, feng.CreditAvailable, feng.CreditDebt
		snap, err := svc.RecalcMaxAndSnapshot(db, feng.Id, sysCfg)
		if err != nil {
			t.Fatalf("feng recalc: %v", err)
		}
		feng = loadUser(t, db, feng.Id)
		t.Logf("[5] 冯20 对照 id=%d pending=%.0f max=%.0f(was %.0f) avail=%.0f debt=%.0f canGrant=%v",
			feng.Id, snap.Pending, feng.CreditMax, beforeMax, feng.CreditAvailable, feng.CreditDebt, snap.CanGrant)
		if feng.CreditAvailable != beforeAvail || feng.CreditDebt != beforeDebt {
			t.Fatalf("冯20 avail/debt must not change on RecalcMax")
		}
		if snap.Pending+1e-9 >= 10000 && feng.CreditMax < 50000 {
			t.Fatalf("冯20 pending>=1万 but max=%v", feng.CreditMax)
		}
	}

	t.Logf("[OK] 闭环通过：报单扣可用/加待还/降Max；收款人 gift 抬 Max；直推上级再拿可用奖")
	t.Logf("[KEEP] 临时账号已保留 giver=%s(%d) recv=%s(%d) orders=%v",
		giverName, giver.Id, recvName, recv.Id, orderNos)
}
