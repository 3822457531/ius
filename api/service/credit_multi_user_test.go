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

// 真实库多账号：固定样本 + 轻量抽样，重算并核对 Max/Available/Debt
//
//	go test ./service -run TestCreditMultiRealUsers -v -vet=off -count=1
func TestCreditMultiRealUsers(t *testing.T) {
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
	if sqlDB, err := db.DB(); err == nil {
		sqlDB.SetConnMaxLifetime(2 * time.Minute)
		sqlDB.SetMaxOpenConns(4)
	}

	sysCfg := loadSystemConfigFromDB(t, db)
	params := CreditMaxParamsFrom(sysCfg)
	svc := NewCreditService(db)
	t.Logf("sys cutoff=%v leverage=%.0f vipMin=%.0f", params.Cutoff, params.Leverage, params.LegacyMin)

	// 固定：冯20 + 近期在投大单用户（按订单 id 倒序取 distinct user，避免 GROUP BY 全表）
	ids := []uint{6791}
	seen := map[uint]bool{6791: true}

	var recent []model.Order
	if err := db.Select("user_id", "sales", "pay_way").
		Where("status = ? AND sales >= ?", int(types.OrderZyz), 1000).
		Order("id DESC").
		Limit(80).
		Find(&recent).Error; err != nil {
		t.Fatalf("sample orders: %v", err)
	}
	for _, o := range recent {
		if seen[o.UserId] || len(ids) >= 12 {
			continue
		}
		var uname string
		_ = db.Model(&model.User{}).Select("username").Where("id = ?", o.UserId).Scan(&uname)
		if len(uname) >= 2 && uname[:2] == "__" {
			continue
		}
		ids = append(ids, o.UserId)
		seen[o.UserId] = true
	}
	t.Logf("sample user ids: %v", ids)

	type rowOut struct {
		id                  uint
		user                string
		pending, gift, self float64
		max0, max1          float64
		avail, debt         float64
		canGrant, legacy    bool
		ok                  bool
		note                string
	}
	var outs []rowOut
	failN := 0

	for _, id := range ids {
		var u model.User
		if err := db.First(&u, id).Error; err != nil {
			t.Logf("skip %d: %v", id, err)
			continue
		}
		out := rowOut{id: u.Id, user: u.Username, max0: u.CreditMax, avail: u.CreditAvailable, debt: u.CreditDebt}

		var orders []model.Order
		_ = db.Select("sales", "pay_way", "status").
			Where("user_id = ? AND status = ? AND sales > 0", id, int(types.OrderZyz)).
			Find(&orders)
		for _, o := range orders {
			out.pending += o.Sales
			if o.PayWay == "gift" || o.PayWay == "credit_gift" {
				out.gift += o.Sales
			} else {
				out.self += o.Sales
			}
		}

		snap, err := svc.CreditSnapshotOf(db, id, sysCfg)
		if err != nil {
			out.ok = false
			out.note = err.Error()
			failN++
			outs = append(outs, out)
			continue
		}
		out.canGrant = snap.CanGrant
		out.legacy = snap.Legacy

		if _, err := svc.RecalcMaxAndSnapshot(db, id, sysCfg); err != nil {
			out.ok = false
			out.note = "recalc: " + err.Error()
			failN++
			outs = append(outs, out)
			continue
		}
		after := loadUser(t, db, id)
		out.max1 = after.CreditMax
		out.avail = after.CreditAvailable
		out.debt = after.CreditDebt

		switch {
		case absf(after.CreditAvailable-u.CreditAvailable) > 1e-6:
			out.ok = false
			out.note = fmt.Sprintf("avail mutated %.0f→%.0f", u.CreditAvailable, after.CreditAvailable)
			failN++
		case absf(after.CreditDebt-u.CreditDebt) > 1e-6:
			out.ok = false
			out.note = fmt.Sprintf("debt mutated %.0f→%.0f", u.CreditDebt, after.CreditDebt)
			failN++
		case after.CreditMaxFloor <= 0 && absf(after.CreditMax-snap.Max) > 1e-4:
			out.ok = false
			out.note = fmt.Sprintf("max want %.0f got %.0f", snap.Max, after.CreditMax)
			failN++
		default:
			out.ok = true
			switch {
			case out.gift > 0 && out.self < 1e-6:
				out.note = "纯赠送计入"
			case out.gift > 0:
				out.note = "混合"
			default:
				out.note = "自投"
			}
			if after.CreditMaxFloor > 0 {
				out.note += fmt.Sprintf("+floor%.0f", after.CreditMaxFloor)
			}
		}
		outs = append(outs, out)
	}

	t.Logf("──── 多账号汇总 n=%d fail=%d ────", len(outs), failN)
	for _, r := range outs {
		mark := "OK"
		if !r.ok {
			mark = "FAIL"
		}
		t.Logf("[%s] id=%-5d %-14s pending=%7.0f gift=%7.0f self=%7.0f max %7.0f→%-7.0f avail=%7.0f debt=%7.0f grant=%v legacy=%v | %s",
			mark, r.id, truncate(r.user, 14), r.pending, r.gift, r.self, r.max0, r.max1, r.avail, r.debt, r.canGrant, r.legacy, r.note)
	}
	if failN > 0 {
		t.Fatalf("%d users failed", failN)
	}
}

func absf(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func truncate(s string, n int) string {
	rs := []rune(s)
	if len(rs) <= n {
		return s
	}
	return string(rs[:n-1]) + "…"
}
