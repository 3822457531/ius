package service

import (
	"testing"

	"chatplus/store/model"
)

// go test ./service -run TestCreditDebug_LiuXing -v -vet=off -count=1
func TestCreditDebug_LiuXing(t *testing.T) {
	db := openCreditMySQL(t)
	sysCfg := loadSystemConfigFromDB(t, db)
	params := CreditMaxParamsFrom(sysCfg)
	svc := NewCreditService(db)

	var u model.User
	if err := db.Where("username = ?", "刘星").First(&u).Error; err != nil {
		t.Fatal(err)
	}
	t.Logf("user id=%d max=%.0f avail=%.0f debt=%.0f floor=%.0f",
		u.Id, u.CreditMax, u.CreditAvailable, u.CreditDebt, u.CreditMaxFloor)
	t.Logf("cutoff=%v active=%v legacyMax=%.0f vipMin=%.0f leverage=%.0f",
		params.Cutoff, params.LegacyActive, params.LegacyMax, params.LegacyMin, params.Leverage)

	var orders []model.Order
	_ = db.Where("user_id = ?", u.Id).Order("id asc").Find(&orders)
	for _, o := range orders {
		t.Logf("order id=%d status=%d sales=%.0f pay_way=%q created=%s subject=%q",
			o.Id, o.Status, o.Sales, o.PayWay, o.CreatedAt.Format("2006-01-02 15:04:05"), o.Subject)
	}

	split, err := svc.loadInvestSplit(db, u.Id, params)
	if err != nil {
		t.Fatal(err)
	}
	snap := EvaluateCredit(params, split)
	t.Logf("split pending=%.0f beforeHist=%.0f after=%.0f afterCounted=%.0f",
		split.Pending, split.Before, split.After, split.AfterCounted)
	t.Logf("snap max=%.0f legacy=%v base=%.0f countedAfter=%.0f canGrant=%v",
		snap.Max, snap.Legacy, snap.Base, snap.CountedAfter, snap.CanGrant)
	t.Logf("期望: 非老会员 Max=pending×5=%.0f（T前已出局不维持资格）", split.Pending*params.Leverage)

	written, err := svc.RecalcMaxAndSnapshot(db, u.Id, sysCfg)
	if err != nil {
		t.Fatal(err)
	}
	after := loadUser(t, db, u.Id)
	t.Logf("recalc: max=%.0f legacy=%v", after.CreditMax, written.Legacy)
	if written.Legacy || after.CreditMax != 50000 {
		t.Fatalf("want non-legacy max=50000, got legacy=%v max=%v", written.Legacy, after.CreditMax)
	}
}
