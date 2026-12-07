package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"chatplus/core/types"
	"chatplus/store/model"
	"chatplus/utils"

	"github.com/BurntSushi/toml"
	"github.com/golang-jwt/jwt/v5"
	"github.com/go-redis/redis/v8"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// 本地实库复现：Boss 授信报单给弱区直推 → 查 credit_team_rate×0.1 是否进可用
//
//	cd api
//	$env:CREDIT_TEAM_REPRO='1'; go test ./service -run TestCreditTeamRepro_WeakAreaGift -v -vet=off -count=1
func TestCreditTeamRepro_WeakAreaGift(t *testing.T) {
	if os.Getenv("CREDIT_TEAM_REPRO") != "1" {
		t.Skip("set CREDIT_TEAM_REPRO=1 to run live weak-area credit gift repro")
	}

	type appCfg struct {
		MysqlDns string
		Session  struct {
			SecretKey string
		}
		RedisStruct struct {
			Host     string
			Port     int
			Password string
			DB       int
		} `toml:"Redis"`
	}
	var cfg appCfg
	if _, err := toml.DecodeFile("config.toml", &cfg); err != nil {
		if _, err2 := toml.DecodeFile("../config.toml", &cfg); err2 != nil {
			t.Fatalf("config: %v / %v", err, err2)
		}
	}
	if cfg.MysqlDns == "" || cfg.Session.SecretKey == "" {
		t.Fatal("missing mysql/session in config")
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

	sysCfg := loadSystemConfigFromDB(t, db)
	teamRate := sysCfg.CreditTeamRateOrDefault()
	directRate := sysCfg.CreditDirectRateOrDefault()
	t.Logf("[cfg] credit_team_rate=%.4f credit_direct_rate=%.4f credit_leverage=%.0f team_reward_pro=%.4f legacy_max=%.0f",
		teamRate, directRate, sysCfg.CreditLeverageOrDefault(), sysCfg.TeamRewardPro, sysCfg.CreditLegacyMaxOrDefault())

	tag := fmt.Sprintf("tr%d", time.Now().Unix()%1e8)
	plainPass := "Repro123!"
	salt := "reprosalt"
	passHash := utils.GenPassword(plainPass, salt)

	bossName := "__repro_boss_" + tag
	leftName := "__repro_left_" + tag
	recvName := "__repro_recv_" + tag
	giftAmt := 10000.0

	mkUser := func(name string, zjFid int, power, avail float64) model.User {
		u := model.User{
			Username: name, Nickname: name, Password: passHash, Salt: salt,
			Status: true, Power: power, IsJh: 1, ZjFid: zjFid,
			CreditAvailable: avail,
		}
		if err := db.Create(&u).Error; err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		return u
	}

	boss := mkUser(bossName, 0, 5000, 30000) // 够付 1% 手续费 + 报 1 万
	left := mkUser(leftName, int(boss.Id), 0, 0)
	recv := mkUser(recvName, int(boss.Id), 0, 0)

	// Boss / Left 有在投单（VIP 门槛 + 团队奖路径「有在投才继续」）
	mustOrder := func(uid uint, uname, ono string, sales float64) {
		if err := db.Create(&model.Order{
			UserId: uid, Username: uname, OrderNo: ono,
			Status: types.OrderZyz, Sales: sales, Power: sales * 5, NowPower: sales * 5,
			PayWay: "repro", Subject: "repro-pending",
		}).Error; err != nil {
			t.Fatalf("order %s: %v", ono, err)
		}
	}
	mustOrder(boss.Id, bossName, "REPRO-BOSS-"+tag, 10000)
	mustOrder(left.Id, leftName, "REPRO-LEFT-"+tag, 20000)

	svc := NewCreditService(db)
	if err := svc.RecalcMax(db, boss.Id, sysCfg); err != nil {
		t.Fatalf("recalc boss: %v", err)
	}
	boss = loadUser(t, db, boss.Id)
	t.Logf("[setup] boss id=%d max=%.0f avail=%.0f debt=%.0f", boss.Id, boss.CreditMax, boss.CreditAvailable, boss.CreditDebt)

	type placeNode struct {
		UserID       int       `gorm:"column:user_id;primaryKey"`
		ParentID     int       `gorm:"column:parent_id"`
		LeftChildID  int       `gorm:"column:left_child_id"`
		RightChildID int       `gorm:"column:right_child_id"`
		LeftPerf     float64   `gorm:"column:left_perf"`
		RightPerf    float64   `gorm:"column:right_perf"`
		TotalPerf    float64   `gorm:"column:total_perf"`
		CreatedAt    time.Time `gorm:"column:created_at"`
		UpdatedAt    time.Time `gorm:"column:updated_at"`
	}
	now := time.Now()
	nodes := []placeNode{
		{UserID: int(boss.Id), ParentID: 0, LeftChildID: int(left.Id), RightChildID: int(recv.Id),
			LeftPerf: 50000, RightPerf: 0, TotalPerf: 50000, CreatedAt: now, UpdatedAt: now},
		{UserID: int(left.Id), ParentID: int(boss.Id), CreatedAt: now, UpdatedAt: now},
		{UserID: int(recv.Id), ParentID: int(boss.Id), CreatedAt: now, UpdatedAt: now},
	}
	for _, n := range nodes {
		if err := db.Table("chatgpt_placement_nodes").Create(&n).Error; err != nil {
			t.Fatalf("placement %d: %v", n.UserID, err)
		}
	}
	t.Logf("[setup] placement boss left=%d(perf=50000) right=recv#%d(perf=0) → recv 在弱区", left.Id, recv.Id)

	inviteCode := fmt.Sprintf("R%06d", time.Now().Unix()%1e6)
	if err := db.Create(&model.InviteCode{UserId: recv.Id, Code: inviteCode, CreatedAt: now}).Error; err != nil {
		t.Fatalf("invite: %v", err)
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"user_id": boss.Id,
		"expired": time.Now().Add(time.Hour).Unix(),
	})
	tokenStr, err := token.SignedString([]byte(cfg.Session.SecretKey))
	if err != nil {
		t.Fatal(err)
	}
	rdb := redis.NewClient(&redis.Options{
		Addr:     fmt.Sprintf("%s:%d", cfg.RedisStruct.Host, cfg.RedisStruct.Port),
		Password: cfg.RedisStruct.Password,
		DB:       cfg.RedisStruct.DB,
	})
	defer rdb.Close()
	ctx := context.Background()
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Fatalf("redis: %v", err)
	}
	sessKey := fmt.Sprintf("users/%d", boss.Id)
	if err := rdb.Set(ctx, sessKey, "1", time.Hour).Err(); err != nil {
		t.Fatalf("redis set session: %v", err)
	}
	t.Logf("[auth] redis key %s ok", sessKey)

	before := loadUser(t, db, boss.Id)
	t.Logf("[before] boss avail=%.6f max=%.6f", before.CreditAvailable, before.CreditMax)

	payload, _ := json.Marshal(map[string]interface{}{
		"code": inviteCode, "power": giftAmt, "password": plainPass,
	})
	req, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1:5678/api/payment/confirmJihuoCreditGift", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", tokenStr)
	httpClient := &http.Client{Timeout: 45 * time.Second}
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatalf("api: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	t.Logf("[api] status=%d body=%s", resp.StatusCode, string(body))
	if resp.StatusCode != 200 {
		t.Fatalf("credit gift http %d", resp.StatusCode)
	}
	var wrap struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(body, &wrap)
	if wrap.Code != 0 {
		t.Fatalf("business code=%d msg=%s body=%s", wrap.Code, wrap.Message, body)
	}

	// 团队奖/小区授信在 goroutine 异步发放，轮询流水
	deadline := time.Now().Add(15 * time.Second)
	var teamLogs []model.PowerLog
	for {
		_ = db.Where("user_id = ? AND model = ? AND remark LIKE ?", boss.Id, CreditLogModelGrant, "%小区业绩%").
			Order("id desc").Find(&teamLogs).Error
		if len(teamLogs) > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}

	after := loadUser(t, db, boss.Id)
	deltaAvail := after.CreditAvailable - before.CreditAvailable
	expectDirect := giftAmt * directRate
	expectTeam := giftAmt * teamRate
	expectNet := -giftAmt + expectDirect + expectTeam // 同步直推 + 异步小区

	t.Logf("[after]  boss avail=%.6f max=%.6f debt=%.6f", after.CreditAvailable, after.CreditMax, after.CreditDebt)
	t.Logf("[delta] avail %+.6f | expect spend=-%.0f direct=+%.0f team=+%.0f net≈%+.0f",
		deltaAvail, giftAmt, expectDirect, expectTeam, expectNet)

	var allGrants []model.PowerLog
	_ = db.Where("user_id = ? AND model = ?", boss.Id, CreditLogModelGrant).Order("id asc").Find(&allGrants)
	for _, g := range allGrants {
		t.Logf("[grant-log] id=%d amount=%.6f remark=%s created=%s", g.Id, g.Amount, g.Remark, g.CreatedAt.Format(time.RFC3339))
	}
	if len(teamLogs) == 0 {
		t.Fatalf("FAIL: 没有「小区业绩」授信流水 → credit_team_rate 未落到可用（查服务端日志量碰路径）")
	}
	gotTeam := teamLogs[0].Amount
	t.Logf("[team-log] amount=%.6f want≈%.6f remark=%s", gotTeam, expectTeam, teamLogs[0].Remark)
	if absf(gotTeam-expectTeam) > 1e-3 {
		t.Fatalf("team grant amount mismatch want %.6f got %.6f", expectTeam, gotTeam)
	}
	t.Logf("[KEEP] boss=%s(%d) left=%s(%d) recv=%s(%d) invite=%s — 勿删，对照流水/日志",
		bossName, boss.Id, leftName, left.Id, recvName, recv.Id, inviteCode)
}
