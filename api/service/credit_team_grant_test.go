package service

import (
	"fmt"
	"testing"
	"time"

	"chatplus/core/types"
	"chatplus/store/model"
)

// 真实库：小区业绩 → 可用额度（保留账号查流水）
//
//	go test ./service -run TestCreditClosedLoop_TeamGrant -v -vet=off -count=1
func TestCreditClosedLoop_TeamGrant(t *testing.T) {
	db := openCreditMySQL(t)
	sysCfg := loadSystemConfigFromDB(t, db)
	svc := NewCreditService(db)

	tag := fmt.Sprintf("tg%d", time.Now().Unix()%1e8)
	bossName := "__credit_tg_boss_" + tag
	fromName := "__credit_tg_from_" + tag
	smallName := "__credit_tg_small_" + tag

	boss := model.User{Username: bossName, Nickname: "tg-boss", Password: "x", Salt: "x", Status: true, Power: 0, IsJh: 1}
	if err := db.Create(&boss).Error; err != nil {
		t.Fatal(err)
	}
	mustOrder(t, db, &model.Order{
		UserId: boss.Id, Username: bossName, OrderNo: "TG-BOSS-" + tag,
		Status: types.OrderZyz, Sales: 10000, Power: 50000, NowPower: 50000, PayWay: "tg",
	})
	if err := svc.RecalcMax(db, boss.Id, sysCfg); err != nil {
		t.Fatal(err)
	}

	small := model.User{Username: smallName, Nickname: "tg-small", Password: "x", Salt: "x", Status: true, Power: 0, IsJh: 1}
	if err := db.Create(&small).Error; err != nil {
		t.Fatal(err)
	}
	mustOrder(t, db, &model.Order{
		UserId: small.Id, Username: smallName, OrderNo: "TG-SMALL-" + tag,
		Status: types.OrderZyz, Sales: 3000, Power: 15000, NowPower: 15000, PayWay: "tg",
	})

	base := 20000.0 // 模拟弱区业绩
	rate := sysCfg.CreditTeamRateOrDefault()
	t.Logf("[1] boss id=%d max=%.0f avail=%.0f | credit_team_rate=%.2f base=%.0f → expect +%.0f",
		boss.Id, loadUser(t, db, boss.Id).CreditMax, loadUser(t, db, boss.Id).CreditAvailable, rate, base, base*rate)

	if err := svc.GrantAvailableFromTeam(db, boss.Id, base, sysCfg, fromName); err != nil {
		t.Fatal(err)
	}
	b := loadUser(t, db, boss.Id)
	want := round6(base * rate)
	t.Logf("[2] boss 收小区可用后 Max=%.0f Avail=%.0f Debt=%.0f", b.CreditMax, b.CreditAvailable, b.CreditDebt)
	if absf(b.CreditAvailable-want) > 1e-6 {
		t.Fatalf("boss avail want %.0f got %v", want, b.CreditAvailable)
	}

	// 小额档应拒绝
	if err := svc.GrantAvailableFromTeam(db, small.Id, base, sysCfg, fromName); err != nil {
		t.Fatal(err)
	}
	s := loadUser(t, db, small.Id)
	t.Logf("[3] small 被灌小区可用(应拒绝) Max=%.0f Avail=%.0f", s.CreditMax, s.CreditAvailable)
	if s.CreditAvailable != 0 {
		t.Fatalf("small must not receive team avail, got %v", s.CreditAvailable)
	}

	var grantN int64
	_ = db.Model(&model.PowerLog{}).
		Where("user_id = ? AND model = ? AND remark LIKE ?", boss.Id, CreditLogModelGrant, "%小区业绩%").
		Count(&grantN)
	t.Logf("[4] boss 小区授信流水条数=%d（remark 含「小区业绩」）", grantN)
	if grantN < 1 {
		t.Fatal("missing team credit grant log")
	}

	t.Logf("[KEEP] boss=%s(%d) small=%s(%d) from=%s — 查流水 model=授信额度增加，备注含小区业绩",
		bossName, boss.Id, smallName, small.Id, fromName)
}
