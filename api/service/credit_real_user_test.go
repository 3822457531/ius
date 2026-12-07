package service

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"chatplus/core/types"
	"chatplus/store/model"

	"github.com/BurntSushi/toml"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// 真实库联调：冯20 / 指定用户授信重算
//
//	go test ./service -run TestCreditRealUser_Feng20 -v -vet=off -count=1
//
// 设 CREDIT_MYSQL_IT=0 跳过；CREDIT_REAL_USER_ID 可换用户。
func TestCreditRealUser_Feng20(t *testing.T) {
	if os.Getenv("CREDIT_MYSQL_IT") == "0" {
		t.Skip("CREDIT_MYSQL_IT=0")
	}

	type appCfg struct {
		MysqlDns string
	}
	var cfg appCfg
	if _, err := toml.DecodeFile("config.toml", &cfg); err != nil {
		if _, err2 := toml.DecodeFile("../config.toml", &cfg); err2 != nil {
			t.Fatalf("config: %v / %v", err, err2)
		}
	}

	db, err := gorm.Open(mysql.Open(cfg.MysqlDns), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
		NamingStrategy: schema.NamingStrategy{
			TablePrefix:   "chatgpt_",
			SingularTable: false,
		},
	})
	if err != nil {
		t.Fatalf("mysql: %v", err)
	}

	userID := uint(6791)
	if v := os.Getenv("CREDIT_REAL_USER_ID"); v != "" {
		var id uint
		if _, err := fmt.Sscanf(v, "%d", &id); err == nil && id > 0 {
			userID = id
		}
	}

	var user model.User
	if err := db.First(&user, userID).Error; err != nil {
		t.Fatalf("user %d: %v", userID, err)
	}
	t.Logf("user id=%d username=%s nickname=%s", user.Id, user.Username, user.Nickname)
	t.Logf("before: max=%.6f avail=%.6f debt=%.6f floor=%.6f",
		user.CreditMax, user.CreditAvailable, user.CreditDebt, user.CreditMaxFloor)

	var orders []model.Order
	if err := db.Where("user_id = ? AND status IN ?", userID, []int{8, 9}).
		Order("id asc").Find(&orders).Error; err != nil {
		t.Fatalf("orders: %v", err)
	}
	var pendingSelf, pendingAll float64
	for _, o := range orders {
		t.Logf("order id=%d status=%d sales=%.2f pay_way=%q subject=%q created=%s",
			o.Id, o.Status, o.Sales, o.PayWay, o.Subject, o.CreatedAt.Format("2006-01-02 15:04:05"))
		if o.Status == types.OrderZyz && o.Sales > 0 {
			pendingAll += o.Sales
			if o.PayWay != "gift" && o.PayWay != "credit_gift" {
				pendingSelf += o.Sales
			}
		}
	}
	t.Logf("pending_all(含赠送)=%.2f  pending_self_only=%.2f  orders=%d", pendingAll, pendingSelf, len(orders))

	sysCfg := loadSystemConfigFromDB(t, db)
	params := CreditMaxParamsFrom(sysCfg)
	t.Logf("sys: leverage=%.2f smallMin=%.0f vipMin=%.0f legacyMax=%.0f cutoff=%v active=%v teamRate=%.2f directRate=%.2f",
		params.Leverage, params.SmallMin, params.LegacyMin, params.LegacyMax,
		params.Cutoff, params.LegacyActive, sysCfg.CreditTeamRateOrDefault(), sysCfg.CreditDirectRateOrDefault())

	svc := NewCreditService(db)
	beforeSnap, err := svc.CreditSnapshotOf(db, userID, sysCfg)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	t.Logf("snapshot(before write): max=%.2f legacy=%v pending=%.2f canGrant=%v afterCounted=%.2f beforeHist=%.2f",
		beforeSnap.Max, beforeSnap.Legacy, beforeSnap.Pending, beforeSnap.CanGrant,
		beforeSnap.CountedAfter, beforeSnap.Split.Before)

	snap, err := svc.RecalcMaxAndSnapshot(db, userID, sysCfg)
	if err != nil {
		t.Fatalf("recalc: %v", err)
	}
	after := loadUser(t, db, userID)
	t.Logf("after recalc: max=%.6f avail=%.6f debt=%.6f floor=%.6f",
		after.CreditMax, after.CreditAvailable, after.CreditDebt, after.CreditMaxFloor)
	t.Logf("snap: max=%.2f legacy=%v base=%.2f pending=%.2f canGrant=%v",
		snap.Max, snap.Legacy, snap.Base, snap.Pending, snap.CanGrant)

	if pendingAll+1e-9 >= params.LegacyMin && after.CreditMax <= 0 {
		t.Fatalf("pending_all=%.2f >= vipMin but credit_max still %.6f", pendingAll, after.CreditMax)
	}
	if pendingAll+1e-9 >= params.SmallMin && after.CreditMax <= 0 {
		t.Fatalf("pending_all=%.2f >= smallMin but credit_max still 0", pendingAll)
	}
}

func loadSystemConfigFromDB(t *testing.T, db *gorm.DB) *types.SystemConfig {
	t.Helper()
	var row model.Config
	if err := db.Where("marker = ?", "system").First(&row).Error; err != nil {
		t.Fatalf("system config: %v", err)
	}
	var cfg types.SystemConfig
	if err := json.Unmarshal([]byte(row.Config), &cfg); err != nil {
		t.Fatalf("decode system config: %v", err)
	}
	// 与 app_server 启动缺省对齐，避免库里缺字段时变成 0
	if cfg.CreditLeverage <= 0 {
		cfg.CreditLeverage = 5
	}
	if cfg.CreditDirectRate <= 0 {
		cfg.CreditDirectRate = 0.5
	}
	if cfg.CreditTeamRate < 0 {
		cfg.CreditTeamRate = 0.1
	}
	if cfg.CreditTeamRate == 0 {
		// 库里未配时：按产品默认 0.1（显式 0 关闭在联调里少见；真实缺省用 0.1）
		raw := map[string]json.RawMessage{}
		_ = json.Unmarshal([]byte(row.Config), &raw)
		if _, ok := raw["credit_team_rate"]; !ok {
			cfg.CreditTeamRate = 0.1
		}
	}
	if cfg.CreditSmallMinPower <= 0 {
		cfg.CreditSmallMinPower = 1000
	}
	if cfg.CreditLegacyMinPower <= 0 {
		cfg.CreditLegacyMinPower = 10000
	}
	if cfg.CreditLegacyMax <= 0 {
		cfg.CreditLegacyMax = 50000
	}
	return &cfg
}
