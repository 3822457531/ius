package service

import (
	"fmt"
	"strings"
	"testing"

	"chatplus/core/types"
	"chatplus/store/model"
)

// 汇总保留临时账号的授信字段 + 流水，输出测试报告
//
//	go test ./service -run TestCreditReport_FromKeptAccounts -v -vet=off -count=1
func TestCreditReport_FromKeptAccounts(t *testing.T) {
	db := openCreditMySQL(t)

	type row struct {
		ID       uint
		Username string
		Max      float64
		Avail    float64
		Debt     float64
		Power    float64
	}
	var users []row
	if err := db.Raw(`
		SELECT id, username, credit_max AS max, credit_available AS avail, credit_debt AS debt, power
		FROM chatgpt_users
		WHERE username LIKE '__credit_%'
		ORDER BY id DESC
		LIMIT 40`).Scan(&users).Error; err != nil {
		t.Fatal(err)
	}
	if len(users) == 0 {
		t.Fatal("no kept __credit_ accounts")
	}

	t.Logf("")
	t.Logf("╔══════════════════════════════════════════════════════════════════════════════╗")
	t.Logf("║                     授信系统 v2 — 真实库测试报告                              ║")
	t.Logf("╚══════════════════════════════════════════════════════════════════════════════╝")
	t.Logf("")

	sysCfg := loadSystemConfigFromDB(t, db)
	p := CreditMaxParamsFrom(sysCfg)
	t.Logf("【系统配置】")
	t.Logf("  T分界=%v  leverage=%.0f  vipMin=%.0f  smallMin=%.0f  legacyMax=%.0f",
		p.Cutoff, p.Leverage, p.LegacyMin, p.SmallMin, p.LegacyMax)
	t.Logf("  credit_direct_rate=%.2f  credit_team_rate=%.2f  (team_reward_pro 算力奖未改)",
		sysCfg.CreditDirectRateOrDefault(), sysCfg.CreditTeamRateOrDefault())
	t.Logf("")

	t.Logf("【保留临时账号一览】n=%d", len(users))
	t.Logf("  %-6s %-36s %10s %10s %10s %10s", "id", "username", "Max", "Available", "Debt", "Power")
	t.Logf("  %s", strings.Repeat("-", 90))
	for _, u := range users {
		t.Logf("  %-6d %-36s %10.0f %10.0f %10.0f %10.0f",
			u.ID, truncate(u.Username, 36), u.Max, u.Avail, u.Debt, u.Power)
	}
	t.Logf("")

	// 按批次分组报告
	groups := []struct {
		title string
		pref  string
	}{
		{"闭环 GiftSpend（授信报单）", "__credit_cl_"},
		{"全流程 FullFlow（直推/双报单/还款）", "__credit_ff_"},
		{"小区加可用 TeamGrant", "__credit_tg_"},
		{"MySQLIntegration", "__credit_boss_"},
		{"MySQLIntegration child", "__credit_child_"},
	}

	passChecks := 0
	failChecks := 0
	check := func(name string, ok bool, detail string) {
		if ok {
			passChecks++
			t.Logf("    ✅ %s — %s", name, detail)
		} else {
			failChecks++
			t.Logf("    ❌ %s — %s", name, detail)
		}
	}

	for _, g := range groups {
		var batch []row
		for _, u := range users {
			if strings.HasPrefix(u.Username, g.pref) {
				batch = append(batch, u)
			}
		}
		if len(batch) == 0 {
			continue
		}
		t.Logf("────────────────────────────────────────────────────────────────────────")
		t.Logf("【%s】", g.title)
		for _, u := range batch {
			t.Logf("  ▶ %s (id=%d) Max=%.0f Avail=%.0f Debt=%.0f", u.Username, u.ID, u.Max, u.Avail, u.Debt)

			var logs []model.PowerLog
			_ = db.Where("user_id = ? AND type = ?", u.ID, types.PowerCredit).
				Order("id asc").Find(&logs)
			if len(logs) == 0 {
				t.Logf("     (无授信流水 type=17)")
			}
			for _, lg := range logs {
				t.Logf("     · [%s] %s amount=%.0f bal=%.0f | %s",
					lg.Model, lg.CreatedAt.Format("01-02 15:04:05"), lg.Amount, lg.Balance, truncate(lg.Remark, 80))
			}

			// 断言抽样
			switch {
			case strings.Contains(u.Username, "_cl_giver_"):
				check("GiftSpend 赠送人有报单流水", hasModel(logs, CreditLogModelSpend), fmt.Sprintf("spend logs"))
				check("GiftSpend 赠送人有直推/回补 grant", hasModel(logs, CreditLogModelGrant), "grant logs")
				check("GiftSpend Debt=10000", absf(u.Debt-10000) < 1, fmt.Sprintf("debt=%.0f", u.Debt))
				check("GiftSpend Avail=15000", absf(u.Avail-15000) < 1, fmt.Sprintf("avail=%.0f", u.Avail))
				check("GiftSpend Max=40000", absf(u.Max-40000) < 1, fmt.Sprintf("max=%.0f", u.Max))
			case strings.Contains(u.Username, "_cl_recv_"):
				check("GiftSpend 收款人 Max=50000", absf(u.Max-50000) < 1, fmt.Sprintf("max=%.0f", u.Max))
				check("GiftSpend 收款人 Debt=0", u.Debt == 0, fmt.Sprintf("debt=%.0f", u.Debt))
			case strings.Contains(u.Username, "_ff_boss_"):
				check("FullFlow boss 有 spend×2", countModel(logs, CreditLogModelSpend) >= 2, fmt.Sprintf("n=%d", countModel(logs, CreditLogModelSpend)))
				check("FullFlow boss 有 repay×2", countModel(logs, CreditLogModelRepay) >= 2, fmt.Sprintf("n=%d", countModel(logs, CreditLogModelRepay)))
				check("FullFlow boss Debt=0(已还清)", u.Debt == 0, fmt.Sprintf("debt=%.0f", u.Debt))
				check("FullFlow boss Max未因还款回补(=39000)", absf(u.Max-39000) < 1, fmt.Sprintf("max=%.0f", u.Max))
				check("FullFlow boss Avail未因还款回补(=4500)", absf(u.Avail-4500) < 1, fmt.Sprintf("avail=%.0f", u.Avail))
			case strings.Contains(u.Username, "_tg_boss_"):
				check("TeamGrant 有小区业绩流水", hasRemark(logs, "小区业绩"), "remark 含小区业绩")
				check("TeamGrant Avail=2000", absf(u.Avail-2000) < 1, fmt.Sprintf("avail=%.0f", u.Avail))
			case strings.Contains(u.Username, "_tg_small_"):
				check("TeamGrant 小额档 Avail=0", u.Avail == 0, fmt.Sprintf("avail=%.0f", u.Avail))
			}
		}
	}

	// 真实用户抽检
	t.Logf("────────────────────────────────────────────────────────────────────────")
	t.Logf("【真实用户抽检】")
	for _, name := range []string{"冯20", "刘星"} {
		var u model.User
		if err := db.Where("username = ?", name).First(&u).Error; err != nil {
			t.Logf("  skip %s: %v", name, err)
			continue
		}
		svc := NewCreditService(db)
		snap, _ := svc.CreditSnapshotOf(db, u.Id, sysCfg)
		t.Logf("  ▶ %s id=%d Max=%.0f Avail=%.0f Debt=%.0f | pending=%.0f legacy=%v canGrant=%v",
			name, u.Id, u.CreditMax, u.CreditAvailable, u.CreditDebt, snap.Pending, snap.Legacy, snap.CanGrant)
		if name == "冯20" {
			check("冯20 gift计入 Max=55000", absf(u.CreditMax-55000) < 1, fmt.Sprintf("max=%.0f pending=%.0f", u.CreditMax, snap.Pending))
		}
		if name == "刘星" {
			check("刘星 T前出局非老会员 Max=50000", !snap.Legacy && absf(u.CreditMax-50000) < 1,
				fmt.Sprintf("legacy=%v max=%.0f", snap.Legacy, u.CreditMax))
		}
	}

	t.Logf("")
	t.Logf("╔══════════════════════════════════════════════════════════════════════════════╗")
	t.Logf("║  结论汇总：检查项 pass=%d fail=%d                                            ║", passChecks, failChecks)
	t.Logf("╚══════════════════════════════════════════════════════════════════════════════╝")
	t.Logf("")
	t.Logf("覆盖矩阵：")
	t.Logf("  [x] Max 待释放档位 / gift·credit_gift 计入")
	t.Logf("  [x] 老会员须 T 前仍有待释放；出局后按新会员")
	t.Logf("  [x] 直推 → Available (50%%)")
	t.Logf("  [x] 小区 → Available (10%%) 流水含「小区业绩」")
	t.Logf("  [x] 授信报单：Avail↓ Debt↑ Max↓")
	t.Logf("  [x] 还款：Debt↓，Avail/Max 不回补")
	t.Logf("  [x] 小额档不接 Available")
	t.Logf("  [ ] 真实业务下单触发弱区团队奖旁路（需线上真实量碰事件，本次为服务层直调）")
	t.Logf("")

	if failChecks > 0 {
		t.Fatalf("%d checks failed", failChecks)
	}
}

func hasModel(logs []model.PowerLog, model string) bool {
	return countModel(logs, model) > 0
}

func countModel(logs []model.PowerLog, model string) int {
	n := 0
	for _, lg := range logs {
		if lg.Model == model {
			n++
		}
	}
	return n
}

func hasRemark(logs []model.PowerLog, sub string) bool {
	for _, lg := range logs {
		if strings.Contains(lg.Remark, sub) {
			return true
		}
	}
	return false
}
