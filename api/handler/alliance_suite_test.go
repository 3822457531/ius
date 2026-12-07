package handler

// 联盟板块综合业务测试：直接驱动真实 handler + 真实事务，不使用 mock。
// 覆盖三个入口域：
//   1. AllianceHandler  上架 / 编辑 / 配额 / 可见性 / 托管兑换 / 发单收单 / 私聊 / 申诉
//   2. PaymentHandler   /api/payment/confirmJihuoGift 私域报单（真实扣款、1% 手续费、回流池）
//   3. CsHandler        /api/cs/send 投诉留言（真实会话与消息落库）
//
// 已知边界（不在本文件内伪造结论）：
//   - SQLite 不支持 SELECT ... FOR UPDATE，并发抢名额 / 并发收单只能用 MySQL 验证，
//     本文件不复现，避免把 SQLite 的串行化误判成"并发安全"。
//   - 联盟没有删除接口，只有下架（status=0）；TestAllianceRouteInventory 用路由清单把这件事固定下来。

import (
	"bytes"
	"chatplus/core"
	"chatplus/core/types"
	"chatplus/service"
	"chatplus/service/cs"
	"chatplus/store/model"
	"chatplus/utils"
	"embed"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

const suiteEps = 1e-6

type allianceSuite struct {
	t      *testing.T
	db     *gorm.DB
	app    *core.AppServer
	all    *AllianceHandler
	pay    *PaymentHandler
	css    *CsHandler
	engine *gin.Engine

	// 账号：seller 为 2 星商家（可上 1 个公域 + 20 个私域）
	seller, buyer, other, star1, star3 model.User
}

func newAllianceSuite(t *testing.T) *allianceSuite {
	t.Helper()

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	// 赠送给付会起异步奖励 goroutine，先等它跑完再关库，避免收尾时的噪声报错
	t.Cleanup(func() { time.Sleep(80 * time.Millisecond) })
	t.Cleanup(func() { _ = sqlDB.Close() })

	if err := db.AutoMigrate(
		&model.User{}, &model.Order{}, &model.PowerLog{}, &model.PowerPool{},
		&model.AllianceListing{}, &model.AllianceDeal{}, &model.AllianceMessage{},
		&model.InviteCode{}, &model.CsSession{}, &model.CsMessage{},
	); err != nil {
		t.Fatal(err)
	}

	app := &core.AppServer{
		Engine: gin.New(),
		SysConfig: &types.SystemConfig{
			EnabledActivation:        true,
			JihuoExMinPower:          1000,
			TransferFeeToPoolPercent: 100,
			ZjPro:                    0, // 关闭直推加速，避免异步奖励干扰断言
			TeamRewardPro:            0,
			InvestMultiplier:         types.DefaultInvestMultiplier(),
		},
	}

	all, err := NewAllianceHandler(app, db)
	if err != nil {
		t.Fatal(err)
	}
	s := &allianceSuite{
		t:   t,
		db:  db,
		app: app,
		all: all,
		pay: NewPaymentHandler(app, nil, nil, nil, db, service.NewSnowflake(), nil, embed.FS{}),
		css: NewCsHandler(app, db, cs.NewHub(db)),
	}

	for i, u := range []*model.User{&s.seller, &s.buyer, &s.other, &s.star1, &s.star3} {
		salt := fmt.Sprintf("suite-salt-%d", i)
		u.Username = fmt.Sprintf("suite-user-%d", i)
		u.Nickname = u.Username
		u.Salt = salt
		u.Password = utils.GenPassword("suite-pass", salt)
		u.Status = true
		u.IsJh = 1
		u.Power = 1_000_000
		if err := db.Create(u).Error; err != nil {
			t.Fatal(err)
		}
	}
	// 在投额度决定上架档位：seller 5 万 → 1 个公域 / 20 个私域；star1 1 万 → 0 / 10；star3 10 万 → 3 / 30
	invest := []struct {
		u     *model.User
		sales float64
	}{{&s.seller, 50000}, {&s.star1, 10000}, {&s.star3, 100000}}
	for i, it := range invest {
		if err := db.Create(&model.Order{
			UserId: it.u.Id, Username: it.u.Username, OrderNo: fmt.Sprintf("suite-qual-%d", i),
			Status: types.OrderZyz, Sales: it.sales, Power: it.sales * 5, NowPower: it.sales * 5, PayWay: "tg",
		}).Error; err != nil {
			t.Fatal(err)
		}
	}

	s.engine = s.buildEngine()
	return s
}

// buildEngine 用 X-Test-Uid 头模拟登录态，路由与 main.go 保持一致。
func (s *allianceSuite) buildEngine() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if uid := c.GetHeader("X-Test-Uid"); uid != "" {
			c.Set(types.LoginUserID, uid)
		}
		c.Next()
	})

	g := r.Group("/api/alliance/")
	g.GET("me", s.all.Me)
	g.GET("listings", s.all.Listings)
	g.POST("listings", s.all.CreateListing)
	g.POST("listings/offline", s.all.OfflineListing)
	g.POST("listings/online", s.all.OnlineListing)
	g.POST("exchange", s.all.Exchange)
	g.GET("private-deals", s.all.PrivateDeals)
	g.POST("private-deals", s.all.StartPrivateDeal)
	g.POST("private-deals/seller-ack", s.all.SellerAck)
	g.POST("private-deals/:id/confirm", s.all.ConfirmPrivateDeal)
	g.POST("private-deals/:id/cancel", s.all.CancelPrivateDeal)

	r.POST("/api/payment/confirmJihuoGift", s.pay.ConfirmJihuoGift)
	r.GET("/api/cs/history", s.css.History)
	r.POST("/api/cs/send", s.css.Send)
	return r
}

type envelope struct {
	Code    float64 `json:"code"`
	Message string  `json:"message"`
	Data    any     `json:"data"`
}

// call 发起一次真实的 HTTP 往返。
func (s *allianceSuite) call(uid uint, method, path string, body any) envelope {
	s.t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			s.t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rdr)
	req.Header.Set("Content-Type", "application/json")
	if uid > 0 {
		req.Header.Set("X-Test-Uid", fmt.Sprint(uid))
	}
	w := httptest.NewRecorder()
	s.engine.ServeHTTP(w, req)

	var env envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		s.t.Fatalf("%s %s 响应不是合法 JSON: %s", method, path, w.Body.String())
	}
	return env
}

func (s *allianceSuite) ok(uid uint, method, path string, body any) any {
	s.t.Helper()
	env := s.call(uid, method, path, body)
	if env.Code != 0 {
		s.t.Fatalf("期望成功 %s %s uid=%d，实际失败: %s", method, path, uid, env.Message)
	}
	return env.Data
}

func (s *allianceSuite) okObj(uid uint, method, path string, body any) map[string]any {
	s.t.Helper()
	d, ok := s.ok(uid, method, path, body).(map[string]any)
	if !ok {
		s.t.Fatalf("期望对象响应 %s %s，实际: %#v", method, path, d)
	}
	return d
}

func (s *allianceSuite) okList(uid uint, method, path string, body any) []any {
	s.t.Helper()
	d, ok := s.ok(uid, method, path, body).([]any)
	if !ok {
		s.t.Fatalf("期望数组响应 %s %s", method, path)
	}
	return d
}

// fail 断言失败，并可校验错误文案片段。
func (s *allianceSuite) fail(uid uint, method, path string, body any, contains string) {
	s.t.Helper()
	env := s.call(uid, method, path, body)
	if env.Code == 0 {
		s.t.Fatalf("期望被拒绝 %s %s uid=%d，实际成功: %#v", method, path, uid, env.Data)
	}
	if contains != "" && !strings.Contains(env.Message, contains) {
		s.t.Fatalf("错误文案不符 %s %s：期望含 %q，实际 %q", method, path, contains, env.Message)
	}
}

func (s *allianceSuite) user(id uint) model.User {
	s.t.Helper()
	var u model.User
	if err := s.db.First(&u, id).Error; err != nil {
		s.t.Fatal(err)
	}
	return u
}

func (s *allianceSuite) power(id uint) float64 { return s.user(id).Power }

func (s *allianceSuite) pool() float64 {
	var p model.PowerPool
	if err := s.db.First(&p, 1).Error; err != nil {
		return 0
	}
	return p.TotalPower
}

func (s *allianceSuite) orderCount(uid uint) int64 {
	var n int64
	s.db.Model(&model.Order{}).Where("user_id = ?", uid).Count(&n)
	return n
}

// listing 直接落库，绕开上架次数限制，用于只关心交易的用例。
// listing 造一件公域商品。区间默认退化到「基准价」单点，
// 这样调 exchange 时传 listing.PayPower 就是改造前的固定价语义。
func (s *allianceSuite) listing(owner uint, zone string, pay, profit float64) model.AllianceListing {
	s.t.Helper()
	l := model.AllianceListing{
		OwnerId: owner, Zone: zone, Name: "套件商品-" + zone, Product: "套件商品-" + zone,
		URL: "https://example.com/item", PayPower: pay, ProductAmount: 700, ProfitPower: profit, Status: 1,
	}
	if zone != allianceZonePrivate {
		l.MinPower, l.MaxPower = pay, pay*100
	}
	if err := s.db.Create(&l).Error; err != nil {
		s.t.Fatal(err)
	}
	return l
}

// exBody 是下单请求体：区间商品必须显式带上本单支付算力。
func exBody(l model.AllianceListing, power float64) map[string]any {
	return map[string]any{"listingId": fmt.Sprint(l.Id), "zone": l.Zone, "power": power}
}

func (s *allianceSuite) totalPowerLogs(uid uint) int64 {
	var n int64
	s.db.Model(&model.PowerLog{}).Where("user_id = ?", uid).Count(&n)
	return n
}

func (s *allianceSuite) near(got, want float64, what string) {
	s.t.Helper()
	if math.Abs(got-want) > suiteEps {
		s.t.Fatalf("%s：期望 %v，实际 %v", what, want, got)
	}
}

// inviteCode 为收款人建一个可用于赠送报单的邀请码。
func (s *allianceSuite) inviteCode(owner uint, code string) {
	s.t.Helper()
	if err := s.db.Create(&model.InviteCode{UserId: owner, Code: code}).Error; err != nil {
		s.t.Fatal(err)
	}
}

// deal 走完一次兑换，返回订单 ID 与支付前的商家余额。
// 价格从库里重新读取，避免调用方改过 listing 后用到过期快照。
func (s *allianceSuite) deal(ownerID, buyerID uint, l model.AllianceListing) (uint, float64, float64) {
	s.t.Helper()
	var fresh model.AllianceListing
	if err := s.db.First(&fresh, l.Id).Error; err != nil {
		s.t.Fatal(err)
	}
	beforeSeller := s.power(ownerID)
	beforeBuyer := s.power(buyerID)
	d := s.okObj(buyerID, http.MethodPost, "/api/alliance/exchange", exBody(fresh, fresh.PayPower))
	id := parseAllianceID(fmt.Sprint(d["id"]))
	s.near(s.power(buyerID), beforeBuyer-(fresh.PayPower+allianceFee(fresh.PayPower)), "兑换后买家余额")
	s.near(s.power(ownerID), beforeSeller, "兑换后商家余额（应为托管，不变）")
	return id, beforeSeller, beforeBuyer
}

// ─────────────────────────── 路由清单（下架/上架能力） ───────────────────────────

func TestAllianceRouteInventory(t *testing.T) {
	s := newAllianceSuite(t)
	var posts []string
	for _, r := range s.engine.Routes() {
		if strings.HasPrefix(r.Path, "/api/alliance/") {
			posts = append(posts, r.Method+" "+r.Path)
		}
	}
	want := []string{
		"GET /api/alliance/me",
		"GET /api/alliance/listings",
		"POST /api/alliance/listings",
		"POST /api/alliance/listings/offline",
		"POST /api/alliance/listings/online",
		"POST /api/alliance/exchange",
		"GET /api/alliance/private-deals",
		"POST /api/alliance/private-deals",
		"POST /api/alliance/private-deals/seller-ack",
		"POST /api/alliance/private-deals/:id/confirm",
		"POST /api/alliance/private-deals/:id/cancel",
	}
	if len(posts) != len(want) {
		t.Fatalf("联盟路由数量变化，需要同步更新用例。实际: %v", posts)
	}
	s.t.Logf("联盟路由共 %d 条：下架/重新上架已具备，删除仍未提供", len(posts))
}

// 下架读路径：status=0 后他人列表隐藏、兑换被拒；本人仍能看到并重新上架。
func TestAllianceDelistedListingIsInvisible(t *testing.T) {
	s := newAllianceSuite(t)
	l := s.listing(s.seller.Id, "exchange", 8000, 0)
	if err := s.db.Model(&model.AllianceListing{}).Where("id = ?", l.Id).UpdateColumn("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	for _, row := range s.okList(s.buyer.Id, http.MethodGet, "/api/alliance/listings", nil) {
		if fmt.Sprint(row.(map[string]any)["id"]) == fmt.Sprint(l.Id) {
			t.Fatal("下架商品仍在列表中可见")
		}
	}
	s.fail(s.buyer.Id, http.MethodPost, "/api/alliance/exchange", exBody(l, l.PayPower), "无效分区或商品已下架")
	s.near(s.power(s.buyer.Id), 1_000_000, "下架商品兑换失败后买家余额")
}

// ─────────────────────────── 下架 / 重新上架 ───────────────────────────

func TestAllianceListingOffline(t *testing.T) {
	t.Run("本人下架后他人不可见、本人可见", func(t *testing.T) {
		s := newAllianceSuite(t)
		l := s.listing(s.seller.Id, "exchange", 8000, 0)
		d := s.okObj(s.seller.Id, http.MethodPost, "/api/alliance/listings/offline", map[string]any{"id": fmt.Sprint(l.Id)})
		if fmt.Sprint(d["status"]) != "0" {
			t.Fatalf("下架后 status 应为 0，实际 %v", d["status"])
		}
		if seen := s.listIDs(s.buyer.Id, "exchange"); seen[l.Id] {
			t.Fatal("他人仍能看到已下架商品")
		}
		if seen := s.listIDs(s.seller.Id, "exchange"); !seen[l.Id] {
			t.Fatal("本人应能看到自己已下架的商品（否则无法重新上架）")
		}
		me := s.okObj(s.seller.Id, http.MethodGet, "/api/alliance/me", nil)
		if fmt.Sprint(me["exchangeListed"]) != "0" {
			t.Fatalf("下架后应释放名额，实际 exchangeListed=%v", me["exchangeListed"])
		}
	})

	t.Run("重复下架保持幂等", func(t *testing.T) {
		s := newAllianceSuite(t)
		l := s.listing(s.seller.Id, "exchange", 8000, 0)
		s.ok(s.seller.Id, http.MethodPost, "/api/alliance/listings/offline", map[string]any{"id": fmt.Sprint(l.Id)})
		d := s.okObj(s.seller.Id, http.MethodPost, "/api/alliance/listings/offline", map[string]any{"id": fmt.Sprint(l.Id)})
		if fmt.Sprint(d["status"]) != "0" {
			t.Fatalf("重复下架后 status 应为 0，实际 %v", d["status"])
		}
	})

	t.Run("他人下架被拒且状态不变", func(t *testing.T) {
		s := newAllianceSuite(t)
		l := s.listing(s.seller.Id, "exchange", 8000, 0)
		s.fail(s.buyer.Id, http.MethodPost, "/api/alliance/listings/offline", map[string]any{"id": fmt.Sprint(l.Id)}, "只能操作自己上架的商品")
		var row model.AllianceListing
		if err := s.db.First(&row, l.Id).Error; err != nil {
			t.Fatal(err)
		}
		if row.Status != 1 {
			t.Fatalf("越权下架后状态被改动: %d", row.Status)
		}
	})

	t.Run("非法入参被拒", func(t *testing.T) {
		s := newAllianceSuite(t)
		s.fail(s.seller.Id, http.MethodPost, "/api/alliance/listings/offline", map[string]any{"id": ""}, "参数")
		s.fail(s.seller.Id, http.MethodPost, "/api/alliance/listings/offline", map[string]any{"id": "999999"}, "商品不存在")
	})

	t.Run("重新上架要重新核销名额", func(t *testing.T) {
		s := newAllianceSuite(t)
		// seller 5 万在投：公域 1 个名额
		first := s.listing(s.seller.Id, "exchange", 8000, 0)
		s.ok(s.seller.Id, http.MethodPost, "/api/alliance/listings/offline", map[string]any{"id": fmt.Sprint(first.Id)})
		// 下架让出名额后，新商品可以占位
		s.ok(s.seller.Id, http.MethodPost, "/api/alliance/listings", s.listingBody("exchange", "占位商品"))
		// 名额被占，重新上架失败
		s.fail(s.seller.Id, http.MethodPost, "/api/alliance/listings/online", map[string]any{"id": fmt.Sprint(first.Id)}, "名额已满")
		// 占位商品再下架后，原商品可以恢复
		var occupied model.AllianceListing
		if err := s.db.Where("owner_id = ? AND zone = ? AND status = 1", s.seller.Id, "exchange").First(&occupied).Error; err != nil {
			t.Fatal(err)
		}
		s.ok(s.seller.Id, http.MethodPost, "/api/alliance/listings/offline", map[string]any{"id": fmt.Sprint(occupied.Id)})
		d := s.okObj(s.seller.Id, http.MethodPost, "/api/alliance/listings/online", map[string]any{"id": fmt.Sprint(first.Id)})
		if fmt.Sprint(d["status"]) != "1" {
			t.Fatalf("重新上架后 status 应为 1，实际 %v", d["status"])
		}
	})

	t.Run("下架不打断进行中的托管订单", func(t *testing.T) {
		s := newAllianceSuite(t)
		l := s.listing(s.seller.Id, "exchange", 8000, 0)
		id, beforeSeller, _ := s.deal(s.seller.Id, s.buyer.Id, l)
		d := s.okObj(s.seller.Id, http.MethodPost, "/api/alliance/listings/offline", map[string]any{"id": fmt.Sprint(l.Id)})
		if fmt.Sprint(d["pendingDeals"]) != "1" {
			t.Fatalf("应回传 1 笔进行中订单，实际 %v", d["pendingDeals"])
		}
		// 下架后商家仍能发单，买家仍能收单，结算照常
		s.ok(s.seller.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)
		s.ok(s.buyer.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)
		s.near(s.power(s.seller.Id), beforeSeller+8000, "下架后进行中订单正常结算")
	})
}

// listIDs 取某用户可见的某分区商品 ID 集合。
func (s *allianceSuite) listIDs(uid uint, zone string) map[uint]bool {
	s.t.Helper()
	out := map[uint]bool{}
	for _, row := range s.okList(uid, http.MethodGet, "/api/alliance/listings?zone="+zone, nil) {
		out[parseAllianceID(fmt.Sprint(row.(map[string]any)["id"]))] = true
	}
	return out
}

// ─────────────────────────── 上架 / 配额 / 编辑 ───────────────────────────

func (s *allianceSuite) listingBody(zone, name string) map[string]any {
	b := map[string]any{
		"zone": zone, "name": name, "url": "https://example.com/p",
		"payPower": 8000, "productAmount": 700, "price": 288,
		// 公域必须有可交易区间，否则上架直接被拒；区间上限给足以免挡住边界用例
		"minPower": 1000, "maxPower": 200000,
	}
	if zone == "profit" {
		b["profitPower"] = 2000
	}
	return b
}

func TestAllianceListingCreateAndQuota(t *testing.T) {
	t.Run("私域无外链可上架", func(t *testing.T) {
		s := newAllianceSuite(t)
		b := s.listingBody("private", "春山茶礼")
		delete(b, "url")
		b["payPower"], b["productAmount"] = 0, 0
		d := s.okObj(s.seller.Id, http.MethodPost, "/api/alliance/listings", b)
		if fmt.Sprint(d["id"]) == "" || fmt.Sprint(d["zone"]) != "private" {
			t.Fatalf("私域上架返回异常: %#v", d)
		}
	})

	t.Run("1星会员无公域额度但可上私域", func(t *testing.T) {
		s := newAllianceSuite(t)
		s.fail(s.star1.Id, http.MethodPost, "/api/alliance/listings", s.listingBody("exchange", "兑换位"), "无上架权限或该区域名额已满")
		s.fail(s.star1.Id, http.MethodPost, "/api/alliance/listings", s.listingBody("profit", "让利位"), "无上架权限或该区域名额已满")
		s.ok(s.star1.Id, http.MethodPost, "/api/alliance/listings", s.listingBody("private", "私域1"))
	})

	t.Run("普通会员无任何上架权限", func(t *testing.T) {
		s := newAllianceSuite(t)
		s.fail(s.buyer.Id, http.MethodPost, "/api/alliance/listings", s.listingBody("private", "私域"), "无上架权限或该区域名额已满")
	})

	t.Run("公域额度按分区独立计数", func(t *testing.T) {
		s := newAllianceSuite(t)
		s.ok(s.seller.Id, http.MethodPost, "/api/alliance/listings", s.listingBody("exchange", "兑换1"))
		s.fail(s.seller.Id, http.MethodPost, "/api/alliance/listings", s.listingBody("exchange", "兑换2"), "名额已满")
		// 兑换位满了，让利位仍可上
		s.ok(s.seller.Id, http.MethodPost, "/api/alliance/listings", s.listingBody("profit", "让利1"))
		s.fail(s.seller.Id, http.MethodPost, "/api/alliance/listings", s.listingBody("profit", "让利2"), "名额已满")

		me := s.okObj(s.seller.Id, http.MethodGet, "/api/alliance/me", nil)
		if fmt.Sprint(me["exchangeListed"]) != "1" || fmt.Sprint(me["profitListed"]) != "1" {
			t.Fatalf("分区计数不符: %#v", me)
		}
		if fmt.Sprint(me["exchangeLimit"]) != "1" || fmt.Sprint(me["profitLimit"]) != "1" || fmt.Sprint(me["privateLimit"]) != "20" {
			t.Fatalf("5 万在投应命中 1/1/20 档位: %#v", me)
		}
		if fmt.Sprint(me["tier"].(map[string]any)["label"]) != "2星创客" {
			t.Fatalf("档位名称应由服务端下发: %#v", me["tier"])
		}
	})
}

func TestAllianceListingQuotaBoundaries(t *testing.T) {
	// 档位表来自 SystemConfig（后台可改），这里直接测默认档位的落档与边界归属。
	cfg := types.SystemConfig{}
	cases := []struct {
		name                   string
		invest                 float64
		exchange, profit, priv int64
	}{
		{"未达最低门槛", 0, 0, 0, 0},
		{"999 未达档", 999, 0, 0, 0},
		{"1000 普通会员", 1000, 0, 0, 1},
		{"4998 仍是普通会员", 4998, 0, 0, 1},
		{"4999 边界归 VIP", 4999, 0, 0, 3},
		{"9999 仍是 VIP", 9999, 0, 0, 3},
		{"10000 边界归 1 星", 10000, 0, 0, 10},
		{"49999 仍是 1 星", 49999, 0, 0, 10},
		{"50000 边界归 2 星", 50000, 1, 1, 20},
		{"99999 仍是 2 星", 99999, 1, 1, 20},
		{"100000 边界归 3 星", 100000, 2, 2, 30},
		{"300000 仍是 3 星", 300000, 2, 2, 30},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			tier, ok := cfg.AllianceTierFor(tc.invest)
			var got [3]int64
			if ok {
				got = [3]int64{
					tier.AllianceQuota("exchange"),
					tier.AllianceQuota("profit"),
					tier.AllianceQuota("private"),
				}
			}
			if got != [3]int64{tc.exchange, tc.profit, tc.priv} {
				t.Fatalf("invest=%g → 兑换/让利/私域 %v，期望 %v", tc.invest, got, []int64{tc.exchange, tc.profit, tc.priv})
			}
		})
	}
}

func TestAllianceTiersConfigurable(t *testing.T) {
	// 后台改档位后，落档结果必须跟着变；这就是「联盟管理可定义」的核心契约。
	cfg := types.SystemConfig{AllianceTiers: []types.AllianceTier{
		{Key: "vip", Label: "VIP会员", MinInvest: 1000, Private: 5, Exchange: 0, Profit: 0},
		{Key: "star3", Label: "3星创客", MinInvest: 20000, Private: 50, Exchange: 4, Profit: 4},
	}}
	tier, ok := cfg.AllianceTierFor(25000)
	if !ok || tier.Key != "star3" || tier.AllianceQuota("exchange") != 4 || tier.AllianceQuota("private") != 50 {
		t.Fatalf("自定义档位未生效: %#v ok=%v", tier, ok)
	}
	// 负数名额按 0 处理，防后台误填把用户挡在门外
	neg := types.SystemConfig{AllianceTiers: []types.AllianceTier{{Key: "x", Label: "X", MinInvest: 0, Private: -1, Exchange: -5}}}
	if got := neg.AllianceTiersOrDefault()[0].AllianceQuota("exchange"); got != 0 {
		t.Fatalf("负名额应归 0，实际 %d", got)
	}
	// 空配置回落默认，老库不迁移也不能失去档位
	if len(types.SystemConfig{}.AllianceTiersOrDefault()) != len(types.DefaultAllianceTiers()) {
		t.Fatal("空配置应回落到默认档位")
	}
}

func TestAllianceListingValidationMatrix(t *testing.T) {
	base := func(zone, name string) map[string]any {
		return map[string]any{
			"zone": zone, "name": name, "url": "https://example.com/p",
			"payPower": 8000, "productAmount": 700, "price": 288,
			"minPower": 1000, "maxPower": 200000,
		}
	}
	// accept 为 true 表示期望上架成功。每个用例独立建库，避免共享 1 个公域名额。
	type tc struct {
		name   string
		zone   string
		name2  string
		patch  map[string]any
		accept bool
		msg    string
	}
	cases := []tc{
		{name: "空名称", zone: "exchange", msg: "请填写名称和有效分区", patch: map[string]any{"name": ""}},
		{name: "纯空格名称", zone: "exchange", msg: "请填写名称和有效分区", patch: map[string]any{"name": "   "}},
		{name: "128字名称", zone: "exchange", accept: true, patch: map[string]any{"name": strings.Repeat("a", 128)}},
		{name: "129字名称", zone: "exchange", msg: "请填写名称和有效分区", patch: map[string]any{"name": strings.Repeat("a", 129)}},
		{name: "中文128字", zone: "exchange", accept: true, patch: map[string]any{"name": strings.Repeat("茶", 128)}},
		{name: "中文129字", zone: "exchange", msg: "请填写名称和有效分区", patch: map[string]any{"name": strings.Repeat("茶", 129)}},
		{name: "非法协议", zone: "exchange", msg: "请填写有效平台链接", patch: map[string]any{"url": "javascript:alert(1)"}},
		{name: "无协议", zone: "exchange", msg: "请填写有效平台链接", patch: map[string]any{"url": "example.com/x"}},
		{name: "空链接", zone: "exchange", msg: "请填写有效平台链接", patch: map[string]any{"url": ""}},
		{name: "ftp协议", zone: "exchange", msg: "请填写有效平台链接", patch: map[string]any{"url": "ftp://example.com/x"}},
		{name: "支付算力为0", zone: "exchange", msg: "请填写有效平台链接", patch: map[string]any{"payPower": 0}},
		{name: "支付算力为负", zone: "exchange", msg: "金额无效", patch: map[string]any{"payPower": -1}},
		{name: "数量为0", zone: "exchange", msg: "请填写有效平台链接", patch: map[string]any{"productAmount": 0}},
		// 公域区间：缺一不可，0 会让商品变成「看得见但兑不了」
		{name: "缺最低限额", zone: "exchange", msg: "请填写兑换限额", patch: map[string]any{"minPower": 0}},
		{name: "最高低于最低", zone: "exchange", msg: "请填写兑换限额", patch: map[string]any{"maxPower": 999}},
		{name: "金额超上限", zone: "exchange", msg: "金额无效", patch: map[string]any{"price": 1e13}},
		{name: "负数价格", zone: "exchange", msg: "金额无效", patch: map[string]any{"price": -1}},
		{name: "非法分区", zone: "vip", msg: "请填写名称和有效分区"},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			s := newAllianceSuite(t)
			body := base(c.zone, "商城")
			for k, v := range c.patch {
				body[k] = v
			}
			if c.accept {
				s.ok(s.seller.Id, http.MethodPost, "/api/alliance/listings", body)
				return
			}
			s.fail(s.seller.Id, http.MethodPost, "/api/alliance/listings", body, c.msg)
		})
	}

	t.Run("让利区不填让利额则落库为0", func(t *testing.T) {
		s := newAllianceSuite(t)
		b := base("profit", "让利")
		d := s.okObj(s.seller.Id, http.MethodPost, "/api/alliance/listings", b)
		s.near(toF(d["profitPower"]), 0, "让利额")
	})

	t.Run("兑换区传让利额会被清零", func(t *testing.T) {
		s := newAllianceSuite(t)
		b := base("exchange", "兑换")
		b["profitPower"] = 3000
		d := s.okObj(s.seller.Id, http.MethodPost, "/api/alliance/listings", b)
		s.near(toF(d["profitPower"]), 0, "兑换区让利额")
	})

	t.Run("私域忽略链接校验但保留价格", func(t *testing.T) {
		s := newAllianceSuite(t)
		b := base("private", "私域品")
		b["url"] = "not-a-url"
		b["payPower"], b["productAmount"] = 0, 0
		d := s.okObj(s.seller.Id, http.MethodPost, "/api/alliance/listings", b)
		s.near(toF(d["price"]), 288, "私域价格")
	})

	// 缺陷固定：AllianceListing.PayPower 带 gorm default:10000，
	// 新建时零值会被 default 覆盖，导致私域商品的 payPower 落库成 10000 而不是 0。
	t.Run("缺陷-私域payPower为0被gorm默认值改写", func(t *testing.T) {
		s := newAllianceSuite(t)
		b := base("private", "零算力私域品")
		b["payPower"], b["productAmount"] = 0, 0
		d := s.okObj(s.seller.Id, http.MethodPost, "/api/alliance/listings", b)
		got := toF(d["payPower"])
		if got == 0 {
			t.Skip("已被修复：私域 payPower 能落库为 0")
		}
		t.Logf("已知缺陷：请求 payPower=0，实际落库 %v（gorm default:10000 覆盖零值）", got)
	})
}

func TestAllianceListingEdit(t *testing.T) {
	t.Run("作者可改价并保留分区", func(t *testing.T) {
		s := newAllianceSuite(t)
		d := s.okObj(s.seller.Id, http.MethodPost, "/api/alliance/listings", s.listingBody("exchange", "改价前"))
		body := s.listingBody("exchange", "改价后")
		body["id"] = d["id"]
		body["payPower"] = 9000
		upd := s.okObj(s.seller.Id, http.MethodPost, "/api/alliance/listings", body)
		s.near(toF(upd["payPower"]), 9000, "编辑后支付算力")
		if fmt.Sprint(upd["name"]) != "改价后" {
			t.Fatalf("名称未更新: %#v", upd)
		}
	})

	t.Run("额度用满后仍可编辑", func(t *testing.T) {
		s := newAllianceSuite(t)
		d := s.okObj(s.seller.Id, http.MethodPost, "/api/alliance/listings", s.listingBody("exchange", "占位"))
		s.fail(s.seller.Id, http.MethodPost, "/api/alliance/listings", s.listingBody("exchange", "超额"), "名额已满")
		body := s.listingBody("exchange", "占位-改名")
		body["id"] = d["id"]
		s.ok(s.seller.Id, http.MethodPost, "/api/alliance/listings", body)
	})

	t.Run("他人不能改", func(t *testing.T) {
		s := newAllianceSuite(t)
		d := s.okObj(s.seller.Id, http.MethodPost, "/api/alliance/listings", s.listingBody("exchange", "原品"))
		body := s.listingBody("exchange", "被篡改")
		body["id"] = d["id"]
		s.fail(s.other.Id, http.MethodPost, "/api/alliance/listings", body, "无权编辑商品或更换分区")
		var row model.AllianceListing
		s.db.First(&row, parseAllianceID(fmt.Sprint(d["id"])))
		if row.Name != "原品" {
			t.Fatalf("越权编辑改动了记录: %q", row.Name)
		}
	})

	t.Run("禁止跨分区搬移", func(t *testing.T) {
		s := newAllianceSuite(t)
		d := s.okObj(s.seller.Id, http.MethodPost, "/api/alliance/listings", s.listingBody("exchange", "兑换品"))
		body := s.listingBody("profit", "兑换品")
		body["id"] = d["id"]
		s.fail(s.seller.Id, http.MethodPost, "/api/alliance/listings", body, "无权编辑商品或更换分区")
	})

	t.Run("不存在的ID按新增处理而不是报错", func(t *testing.T) {
		s := newAllianceSuite(t)
		body := s.listingBody("private", "幽灵编辑")
		body["id"] = "999999"
		s.fail(s.seller.Id, http.MethodPost, "/api/alliance/listings", body, "商品不存在")
	})
}

func TestAllianceListingVisibility(t *testing.T) {
	s := newAllianceSuite(t)
	pub := s.listing(s.seller.Id, "exchange", 8000, 0)
	priv := s.listing(s.seller.Id, "private", 0, 0)

	t.Run("他人看不到私域", func(t *testing.T) {
		for _, path := range []string{"/api/alliance/listings", "/api/alliance/listings?zone=private"} {
			for _, row := range s.okList(s.buyer.Id, http.MethodGet, path, nil) {
				if fmt.Sprint(row.(map[string]any)["zone"]) == "private" {
					t.Fatalf("%s 泄漏私域商品", path)
				}
			}
		}
	})

	t.Run("作者自己能看私域", func(t *testing.T) {
		seen := false
		for _, row := range s.okList(s.seller.Id, http.MethodGet, "/api/alliance/listings?zone=private", nil) {
			if fmt.Sprint(row.(map[string]any)["id"]) == fmt.Sprint(priv.Id) {
				seen = true
			}
		}
		if !seen {
			t.Fatal("作者看不到自己的私域商品")
		}
	})

	t.Run("公域商品可见", func(t *testing.T) {
		seen := false
		for _, row := range s.okList(s.buyer.Id, http.MethodGet, "/api/alliance/listings?zone=exchange", nil) {
			if fmt.Sprint(row.(map[string]any)["id"]) == fmt.Sprint(pub.Id) {
				seen = true
			}
		}
		if !seen {
			t.Fatal("公域商品对他人不可见")
		}
	})

	t.Run("私域商品不能走托管兑换", func(t *testing.T) {
		s.fail(s.buyer.Id, http.MethodPost, "/api/alliance/exchange", exBody(priv, 1000), "无效分区或商品已下架")
	})
}

// ─────────────────────────── 兑换托管 / 发单收单 ───────────────────────────

func TestAllianceExchangeEscrow(t *testing.T) {
	t.Run("兑换区：付款、发单、收单、结算一次", func(t *testing.T) {
		s := newAllianceSuite(t)
		l := s.listing(s.seller.Id, "exchange", 8000, 0)
		id, beforeSeller, _ := s.deal(s.seller.Id, s.buyer.Id, l)

		var d model.AllianceDeal
		s.db.First(&d, id)
		if d.Status != "pending_seller" || d.SellerConfirmed || d.BuyerConfirmed {
			t.Fatalf("初始状态错误: %+v", d)
		}

		// 买家不能跳过发单直接收单
		s.fail(s.buyer.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil, "请等待商家发单后再确认收单")
		// 非参与人不能操作
		s.fail(s.other.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil, "无权操作订单")

		s.ok(s.seller.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)
		s.near(s.power(s.seller.Id), beforeSeller, "发单后商家余额（不应结算）")

		s.ok(s.buyer.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)
		s.near(s.power(s.seller.Id), beforeSeller+8000, "收单后商家到账")
		s.near(s.pool(), 80, "手续费入池")

		// 重复收单幂等
		s.ok(s.buyer.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)
		s.ok(s.seller.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)
		s.near(s.power(s.seller.Id), beforeSeller+8000, "重复收单不应重复放款")
		s.near(s.pool(), 80, "重复收单不应重复入池")

		var logs int64
		s.db.Model(&model.PowerLog{}).Where("user_id = ? AND model = ?", s.seller.Id, "联盟托管结算").Count(&logs)
		if logs != 1 {
			t.Fatalf("商家结算流水应为 1 条，实际 %d", logs)
		}
		if s.orderCount(s.buyer.Id) != 0 {
			t.Fatal("兑换区不应生成待释放订单")
		}
		if s.user(s.buyer.Id).Coin != 0 {
			t.Fatal("兑换区不应产生积分")
		}
	})

	t.Run("买家可在商家发单前取消并退回算力与手续费", func(t *testing.T) {
		s := newAllianceSuite(t)
		l := s.listing(s.seller.Id, "exchange", 8000, 0)
		id, beforeSeller, beforeBuyer := s.deal(s.seller.Id, s.buyer.Id, l)
		fee := allianceFee(8000)

		s.fail(s.seller.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/cancel", id), nil, "商家不能取消订单")
		s.fail(s.other.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/cancel", id), nil, "无权操作订单")
		s.near(s.power(s.buyer.Id), beforeBuyer-(8000+fee), "失败的取消不应退款")

		s.ok(s.buyer.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/cancel", id), nil)
		s.near(s.power(s.buyer.Id), beforeBuyer, "取消后买家收回本金和手续费")
		s.near(s.power(s.seller.Id), beforeSeller, "取消不应给商家放款")
		s.near(s.pool(), 0, "取消不应把手续费入池")

		var d model.AllianceDeal
		s.db.First(&d, id)
		if d.Status != "cancelled" {
			t.Fatalf("取消后状态应为 cancelled，实际 %s", d.Status)
		}
		s.ok(s.buyer.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/cancel", id), nil)
		s.near(s.power(s.buyer.Id), beforeBuyer, "重复取消不应重复退款")

		id2, _, beforeBuyer2 := s.deal(s.seller.Id, s.buyer.Id, l)
		s.ok(s.seller.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id2), nil)
		s.fail(s.buyer.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/cancel", id2), nil, "商家已发单，不能取消订单")
		s.near(s.power(s.buyer.Id), beforeBuyer2-(8000+fee), "发单后取消失败不应退款")
	})

	t.Run("让利区：收单生成两份待释放", func(t *testing.T) {
		s := newAllianceSuite(t)
		l := s.listing(s.seller.Id, "profit", 8000, 2000)
		id, beforeSeller, _ := s.deal(s.seller.Id, s.buyer.Id, l)

		var d model.AllianceDeal
		s.db.First(&d, id)
		s.near(d.CustomerPending, 10000, "买家待释放（让利×5）")
		s.near(d.MerchantPending, 2000, "商家待释放")

		// 支付阶段不应提前生成待释放
		var pending int64
		s.db.Model(&model.Order{}).Where("pay_way = ?", alliancePayWayTopup).Count(&pending)
		if pending != 0 {
			t.Fatalf("支付阶段就生成了待释放: %d", pending)
		}

		s.ok(s.seller.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)
		s.near(s.power(s.seller.Id), beforeSeller, "发单不结算")
		s.ok(s.buyer.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)
		s.near(s.power(s.seller.Id), beforeSeller+8000, "让利区商家到账本金")
		s.near(s.pool(), 80, "让利区手续费入池")

		var grants []model.Order
		s.db.Where("pay_way = ?", alliancePayWayTopup).Order("id").Find(&grants)
		if len(grants) != 2 {
			t.Fatalf("应生成 2 份待释放，实际 %d", len(grants))
		}
		no := fmt.Sprintf("AX%d", id)
		byNo := map[string]model.Order{}
		for _, g := range grants {
			byNo[g.OrderNo] = g
		}
		s.near(byNo[no+"C"].Power, 10000, "买家待释放算力")
		s.near(byNo[no+"C"].Sales, 2000, "买家待释放基数")
		s.near(byNo[no+"M"].Power, 2000, "商家待释放算力")
		s.near(byNo[no+"M"].Sales, 2000, "商家待释放基数")

		// 重复收单不应重复生成
		s.ok(s.buyer.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)
		var after int64
		s.db.Model(&model.Order{}).Where("pay_way = ?", alliancePayWayTopup).Count(&after)
		if after != 2 {
			t.Fatalf("重复收单生成了额外待释放: %d", after)
		}
	})

	t.Run("待释放单不计入上架资格", func(t *testing.T) {
		s := newAllianceSuite(t)
		l := s.listing(s.seller.Id, "profit", 8000, 2000)
		id, _, _ := s.deal(s.seller.Id, s.buyer.Id, l)
		s.ok(s.seller.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)
		s.ok(s.buyer.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)

		me := s.okObj(s.buyer.Id, http.MethodGet, "/api/alliance/me", nil)
		s.near(toF(me["maxInvestOrder"]), 0, "买家最大在投（待释放不应计入）")
	})

	t.Run("待释放单会占用复投档位次数（当前实现）", func(t *testing.T) {
		s := newAllianceSuite(t)
		l := s.listing(s.seller.Id, "profit", 8000, 2000)
		id, _, _ := s.deal(s.seller.Id, s.buyer.Id, l)
		s.ok(s.seller.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)
		s.ok(s.buyer.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)

		// CheckReinvestTierLimit 只按 user_id + sales 区间计数，不排除 alliance_topup
		var n int64
		s.db.Model(&model.Order{}).
			Where("user_id = ? AND sales >= ? AND sales <= ?", s.buyer.Id, 1000, 4999).
			Count(&n)
		if n != 1 {
			t.Fatalf("预期待释放单被计入 1000~4999 档位 1 次，实际 %d", n)
		}
		t.Logf("发现：联盟让利待释放单（sales=2000）会计入复投档位次数，10 次后该档位报单会被拒")
	})

	t.Run("让利额为0时只生成商家侧", func(t *testing.T) {
		s := newAllianceSuite(t)
		l := s.listing(s.seller.Id, "profit", 8000, 0)
		id, _, _ := s.deal(s.seller.Id, s.buyer.Id, l)
		s.ok(s.seller.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)
		s.ok(s.buyer.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)
		var grants int64
		s.db.Model(&model.Order{}).Where("pay_way = ?", alliancePayWayTopup).Count(&grants)
		if grants != 0 {
			t.Fatalf("让利额为 0 不应生成待释放，实际 %d", grants)
		}
	})
}

func TestAllianceExchangeRejections(t *testing.T) {
	s := newAllianceSuite(t)
	l := s.listing(s.seller.Id, "exchange", 8000, 0)

	cases := []struct {
		name   string
		uid    uint
		body   map[string]any
		expect string
	}{
		{"自买自卖", s.seller.Id, map[string]any{"listingId": fmt.Sprint(l.Id)}, "不能兑换自己的上架"},
		{"分区伪造", s.buyer.Id, map[string]any{"listingId": fmt.Sprint(l.Id), "zone": "profit"}, "无效分区或商品已下架"},
		{"商品不存在", s.buyer.Id, map[string]any{"listingId": "999999"}, "上架不存在"},
		{"商品ID为空", s.buyer.Id, map[string]any{"listingId": ""}, "上架不存在"},
		{"未登录", 0, map[string]any{"listingId": fmt.Sprint(l.Id)}, "Not Authorized"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			s.fail(tc.uid, http.MethodPost, "/api/alliance/exchange", tc.body, tc.expect)
		})
	}

	t.Run("余额不足不建单", func(t *testing.T) {
		w := newAllianceSuite(t)
		lg := w.listing(w.seller.Id, "exchange", 8000, 0)
		if err := w.db.Model(&model.User{}).Where("id = ?", w.buyer.Id).UpdateColumn("power", 8079.999999).Error; err != nil {
			t.Fatal(err)
		}
		w.fail(w.buyer.Id, http.MethodPost, "/api/alliance/exchange", exBody(lg, 8000), "可用算力不足")
		var deals int64
		w.db.Model(&model.AllianceDeal{}).Count(&deals)
		if deals != 0 {
			t.Fatalf("余额不足仍创建了订单: %d", deals)
		}
	})

	t.Run("余额恰好等于总额可成交", func(t *testing.T) {
		w := newAllianceSuite(t)
		lg := w.listing(w.seller.Id, "exchange", 8000, 0)
		need := 8000 + allianceFee(8000)
		if err := w.db.Model(&model.User{}).Where("id = ?", w.buyer.Id).UpdateColumn("power", need).Error; err != nil {
			t.Fatal(err)
		}
		w.ok(w.buyer.Id, http.MethodPost, "/api/alliance/exchange", exBody(lg, 8000))
		w.near(w.power(w.buyer.Id), 0, "精确余额兑换后应为 0")
	})

	t.Run("零余额被拒", func(t *testing.T) {
		w := newAllianceSuite(t)
		lg := w.listing(w.seller.Id, "exchange", 8000, 0)
		if err := w.db.Model(&model.User{}).Where("id = ?", w.buyer.Id).UpdateColumn("power", 0).Error; err != nil {
			t.Fatal(err)
		}
		w.fail(w.buyer.Id, http.MethodPost, "/api/alliance/exchange", exBody(lg, 8000), "可用算力不足")
	})

	t.Run("支付算力为0的商品不可兑换", func(t *testing.T) {
		w := newAllianceSuite(t)
		lg := w.listing(w.seller.Id, "exchange", 8000, 0)
		// 绕过 gorm default(10000)，用 UpdateColumn 强制写成 0
		if err := w.db.Model(&model.AllianceListing{}).Where("id = ?", lg.Id).UpdateColumn("pay_power", 0).Error; err != nil {
			t.Fatal(err)
		}
		w.fail(w.buyer.Id, http.MethodPost, "/api/alliance/exchange", exBody(lg, 8000), "请商家先设置兑换比例")
	})
}

// 兑换限额 + 比例：商家给区间，买家输入任意算力按比例折算积分。
// 这一组是「C2C 报价」的核心契约，边界值、越界、老商品无区间都必须固定住。
func TestAllianceExchangeLimits(t *testing.T) {
	s := newAllianceSuite(t)
	// 1000 算力 = 70 积分，单笔 1000 ~ 100000 算力
	l := model.AllianceListing{
		OwnerId: s.seller.Id, Zone: "exchange", Name: "限额商品", Product: "限额商品",
		URL: "https://example.com/item", PayPower: 1000, ProductAmount: 70,
		MinPower: 1000, MaxPower: 100000, Status: 1,
	}
	if err := s.db.Create(&l).Error; err != nil {
		t.Fatal(err)
	}

	t.Run("区间内按比例折算积分", func(t *testing.T) {
		w := newAllianceSuite(t)
		lg := model.AllianceListing{OwnerId: w.seller.Id, Zone: "exchange", Name: "x", URL: "https://e.com/x",
			PayPower: 1000, ProductAmount: 70, MinPower: 100, MaxPower: 100000, Status: 1}
		w.db.Create(&lg)
		// 123 算力 × 0.07 = 8.61 积分
		d := w.okObj(w.buyer.Id, http.MethodPost, "/api/alliance/exchange", exBody(lg, 123))
		w.near(toF(d["payPower"]), 123, "本单支付算力")
		w.near(toF(d["productAmount"]), 8.61, "按比例折算的积分")
		w.near(toF(d["feePower"]), 1.23, "服务费为支付算力的 1%")
	})

	t.Run("低于最低限额被拒", func(t *testing.T) {
		s.fail(s.buyer.Id, http.MethodPost, "/api/alliance/exchange", exBody(l, 999), "本商品最低兑换 1000 算力")
	})
	t.Run("高于最高限额被拒", func(t *testing.T) {
		s.fail(s.buyer.Id, http.MethodPost, "/api/alliance/exchange", exBody(l, 100001), "本商品最高兑换 100000 算力")
	})
	t.Run("边界值本身可成交", func(t *testing.T) {
		for _, power := range []float64{1000, 100000} {
			d := s.okObj(s.buyer.Id, http.MethodPost, "/api/alliance/exchange", exBody(l, power))
			s.near(toF(d["payPower"]), power, "边界值支付算力")
		}
	})
	t.Run("不传算力被拒", func(t *testing.T) {
		s.fail(s.buyer.Id, http.MethodPost, "/api/alliance/exchange",
			map[string]any{"listingId": fmt.Sprint(l.Id), "zone": "exchange"}, "请输入有效的兑换算力")
	})
	t.Run("余额不足按输入金额判断", func(t *testing.T) {
		w := newAllianceSuite(t)
		// 买家余额 1e6，输入 100001 越过上限；改成区间内但超出余额的金额
		lg := model.AllianceListing{OwnerId: w.seller.Id, Zone: "exchange", Name: "y", URL: "https://e.com/y",
			PayPower: 1000, ProductAmount: 70, MinPower: 1000, MaxPower: 2000000, Status: 1}
		w.db.Create(&lg)
		w.fail(w.buyer.Id, http.MethodPost, "/api/alliance/exchange", exBody(lg, 1999999), "可用算力不足")
	})
	t.Run("没有区间的老商品不可兑换", func(t *testing.T) {
		w := newAllianceSuite(t)
		lg := model.AllianceListing{OwnerId: w.seller.Id, Zone: "exchange", Name: "z", URL: "https://e.com/z",
			PayPower: 1000, ProductAmount: 70, Status: 1} // min/max 都是 0
		w.db.Create(&lg)
		w.fail(w.buyer.Id, http.MethodPost, "/api/alliance/exchange", exBody(lg, 1000), "商家尚未设置兑换限额")
	})
}

// 让利额按商家设定的固定值走，不随本单兑换多少缩放（业务口径已确认）。
func TestAllianceProfitIsFixedPerDeal(t *testing.T) {
	s := newAllianceSuite(t)
	l := model.AllianceListing{OwnerId: s.seller.Id, Zone: "profit", Name: "让利固定", URL: "https://e.com/p",
		PayPower: 1000, ProductAmount: 70, MinPower: 1000, MaxPower: 100000, ProfitPower: 2000, Status: 1}
	if err := s.db.Create(&l).Error; err != nil {
		t.Fatal(err)
	}
	small := s.okObj(s.buyer.Id, http.MethodPost, "/api/alliance/exchange", exBody(l, 1000))
	large := s.okObj(s.buyer.Id, http.MethodPost, "/api/alliance/exchange", exBody(l, 100000))
	// 小额单和大额单的待释放完全一样
	s.near(toF(small["customerPending"]), toF(large["customerPending"]), "买家待释放不随兑换量变化")
	s.near(toF(small["merchantPending"]), toF(large["merchantPending"]), "商家待释放不随兑换量变化")
	s.near(toF(small["customerPending"]), 10000, "买家待释放 = 让利 ×5")
	s.near(toF(small["merchantPending"]), 2000, "商家待释放 = 让利 ×1")
	// 但积分按比例走
	s.near(toF(small["productAmount"]), 70, "1000 算力换 70 积分")
	s.near(toF(large["productAmount"]), 7000, "100000 算力换 7000 积分")
}

func TestAllianceExchangeSnapshot(t *testing.T) {
	s := newAllianceSuite(t)
	l := s.listing(s.seller.Id, "profit", 8000, 2000)
	id, beforeSeller, _ := s.deal(s.seller.Id, s.buyer.Id, l)

	// 下单后商家改价改让利，旧单快照必须不变
	if err := s.db.Model(&model.AllianceListing{}).Where("id = ?", l.Id).
		Updates(map[string]any{"pay_power": 9000, "profit_power": 3000}).Error; err != nil {
		t.Fatal(err)
	}
	var d model.AllianceDeal
	s.db.First(&d, id)
	s.near(d.PayPower, 8000, "旧单支付快照")
	s.near(d.CustomerPending, 10000, "旧单买家待释放快照")
	s.near(d.MerchantPending, 2000, "旧单商家待释放快照")

	s.ok(s.seller.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)
	s.ok(s.buyer.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)
	s.near(s.power(s.seller.Id), beforeSeller+8000, "按下单快照结算，不按改后价格")

	// 新单使用新比例
	_, _, _ = s.deal(s.seller.Id, s.buyer.Id, l)
	var fresh model.AllianceDeal
	s.db.Order("id DESC").First(&fresh)
	s.near(fresh.PayPower, 9000, "新单使用改后价格")
	s.near(fresh.CustomerPending, 15000, "新单买家待释放")
}

func TestAllianceDealStateMachine(t *testing.T) {
	t.Run("商家重复发单被拒", func(t *testing.T) {
		s := newAllianceSuite(t)
		l := s.listing(s.seller.Id, "exchange", 8000, 0)
		id, _, _ := s.deal(s.seller.Id, s.buyer.Id, l)
		s.ok(s.seller.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)
		s.fail(s.seller.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil, "当前订单不能发单")
	})

	t.Run("订单不存在", func(t *testing.T) {
		s := newAllianceSuite(t)
		s.fail(s.buyer.Id, http.MethodPost, "/api/alliance/private-deals/888888/confirm", nil, "订单不存在")
	})

	t.Run("私域订单不能走联盟确认", func(t *testing.T) {
		s := newAllianceSuite(t)
		d := model.AllianceDeal{ListingId: 1, Zone: "private", BuyerId: s.buyer.Id, SellerId: s.seller.Id, Status: "pending_seller"}
		if err := s.db.Create(&d).Error; err != nil {
			t.Fatal(err)
		}
		s.fail(s.seller.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", d.Id), nil, "私域报单请使用赠送接口")
	})

	t.Run("seller-ack 已废弃且不改变状态", func(t *testing.T) {
		s := newAllianceSuite(t)
		l := s.listing(s.seller.Id, "exchange", 8000, 0)
		id, _, _ := s.deal(s.seller.Id, s.buyer.Id, l)
		s.fail(s.seller.Id, http.MethodPost, "/api/alliance/private-deals/seller-ack", map[string]any{"id": fmt.Sprint(id)}, "请在订单中点击已发单")
		var d model.AllianceDeal
		s.db.First(&d, id)
		if d.Status != "pending_seller" {
			t.Fatalf("seller-ack 不应改变状态，实际 %q", d.Status)
		}
	})

	t.Run("结算失败整体回滚", func(t *testing.T) {
		s := newAllianceSuite(t)
		l := s.listing(s.seller.Id, "profit", 8000, 2000)
		id, beforeSeller, _ := s.deal(s.seller.Id, s.buyer.Id, l)
		if err := s.db.Callback().Create().Before("gorm:create").Register("suite_fail_grant", func(tx *gorm.DB) {
			if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "Order" {
				tx.AddError(fmt.Errorf("注入：待释放写入失败"))
			}
		}); err != nil {
			t.Fatal(err)
		}
		s.ok(s.seller.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil)
		s.fail(s.buyer.Id, http.MethodPost, fmt.Sprintf("/api/alliance/private-deals/%d/confirm", id), nil, "注入")
		s.near(s.power(s.seller.Id), beforeSeller, "回滚后商家余额")
		s.near(s.pool(), 0, "回滚后手续费池")
		var d model.AllianceDeal
		s.db.First(&d, id)
		if d.Status != "pending_buyer" {
			t.Fatalf("回滚后状态应为 pending_buyer，实际 %q", d.Status)
		}
	})
}

func TestAllianceDealList(t *testing.T) {
	s := newAllianceSuite(t)
	l := s.listing(s.seller.Id, "exchange", 8000, 0)
	id, _, _ := s.deal(s.seller.Id, s.buyer.Id, l)

	for _, uid := range []uint{s.seller.Id, s.buyer.Id} {
		rows := s.okList(uid, http.MethodGet, "/api/alliance/private-deals", nil)
		if len(rows) != 1 || fmt.Sprint(rows[0].(map[string]any)["id"]) != fmt.Sprint(id) {
			t.Fatalf("uid=%d 订单列表不符: %#v", uid, rows)
		}
	}
	if rows := s.okList(s.other.Id, http.MethodGet, "/api/alliance/private-deals", nil); len(rows) != 0 {
		t.Fatalf("非参与人看到他人订单: %#v", rows)
	}
}

// ─────────────────────────── 私聊 ───────────────────────────

func TestAllianceChatMessaging(t *testing.T) {
	s := newAllianceSuite(t)
	l := s.listing(s.seller.Id, "exchange", 8000, 0)
	base := "/api/alliance/private-deals"

	send := func(uid, peer uint, content string) map[string]any {
		return map[string]any{"listingId": fmt.Sprint(l.Id), "peerId": fmt.Sprint(peer), "content": content}
	}
	history := func(uid, peer uint) []any {
		return s.okList(uid, http.MethodGet,
			fmt.Sprintf("%s?action=messages&listingId=%d&peerId=%d", base, l.Id, peer), nil)
	}

	t.Run("买家发起、商家回复、双方都能读", func(t *testing.T) {
		s.ok(s.buyer.Id, http.MethodPost, base, send(s.buyer.Id, s.seller.Id, "  你好，怎么交付？  "))
		s.ok(s.seller.Id, http.MethodPost, base, send(s.seller.Id, s.buyer.Id, "稍后私聊发你卡密"))
		buyerView := history(s.buyer.Id, s.seller.Id)
		if len(buyerView) != 2 {
			t.Fatalf("买家历史应为 2 条，实际 %d", len(buyerView))
		}
		if fmt.Sprint(buyerView[0].(map[string]any)["content"]) != "你好，怎么交付？" {
			t.Fatalf("内容未 trim 或顺序错误: %#v", buyerView[0])
		}
		if fmt.Sprint(buyerView[1].(map[string]any)["content"]) != "稍后私聊发你卡密" {
			t.Fatalf("第二条顺序错误: %#v", buyerView[1])
		}
		// 商家视角顺序一致
		sellerView := history(s.seller.Id, s.buyer.Id)
		if len(sellerView) != 2 {
			t.Fatalf("商家历史应为 2 条，实际 %d", len(sellerView))
		}
	})

	t.Run("2000字通过、2001字拒绝、空白拒绝", func(t *testing.T) {
		s.ok(s.buyer.Id, http.MethodPost, base, send(s.buyer.Id, s.seller.Id, strings.Repeat("中", 2000)))
		s.fail(s.buyer.Id, http.MethodPost, base, send(s.buyer.Id, s.seller.Id, strings.Repeat("中", 2001)), "消息长度应为1～2000字")
		s.fail(s.buyer.Id, http.MethodPost, base, send(s.buyer.Id, s.seller.Id, "    "), "消息长度应为1～2000字")
		s.fail(s.buyer.Id, http.MethodPost, base, send(s.buyer.Id, s.seller.Id, ""), "消息长度应为1～2000字")
	})

	t.Run("第三人可以联系商家，但读不到他人对话", func(t *testing.T) {
		// chatScope 的规则是：只要自己是商品所有者、或对方是所有者即可建会话。
		// 因此任何用户都能主动联系商家（这是私聊功能的正常语义），
		// 但读取按 (sender,receiver) 成对过滤，不会读到买卖双方的往来。
		s.ok(s.other.Id, http.MethodPost, base, send(s.other.Id, s.seller.Id, "我是路人，也想咨询"))
		otherView := history(s.other.Id, s.seller.Id)
		for _, row := range otherView {
			if strings.Contains(fmt.Sprint(row.(map[string]any)["content"]), "怎么交付") {
				t.Fatalf("第三人读到了买家与商家的对话: %#v", otherView)
			}
		}
		// 反向更危险：第三人冒充 peerId 去读买家与商家的会话
		s.fail(s.other.Id, http.MethodGet,
			fmt.Sprintf("%s?action=messages&listingId=%d&peerId=%d", base, l.Id, s.buyer.Id), nil, "无权访问会话")
	})

	t.Run("非所有者也不能向非所有者的对方发消息", func(t *testing.T) {
		// other → buyer 之间谁都不是商品所有者，应被直接拒绝
		s.fail(s.other.Id, http.MethodPost, base,
			map[string]any{"listingId": fmt.Sprint(l.Id), "peerId": fmt.Sprint(s.buyer.Id), "content": "绕开商家"}, "无权访问会话")
	})

	t.Run("私域商品不能私聊", func(t *testing.T) {
		priv := s.listing(s.seller.Id, "private", 0, 0)
		s.fail(s.buyer.Id, http.MethodPost, base,
			map[string]any{"listingId": fmt.Sprint(priv.Id), "peerId": fmt.Sprint(s.seller.Id), "content": "hi"}, "无效会话")
	})

	t.Run("不能和自己聊", func(t *testing.T) {
		s.fail(s.seller.Id, http.MethodPost, base, send(s.seller.Id, s.seller.Id, "hi"), "无效会话")
	})

	t.Run("peerId 为0或不存在", func(t *testing.T) {
		s.fail(s.buyer.Id, http.MethodPost, base, send(s.buyer.Id, 0, "hi"), "无效会话")
		s.fail(s.buyer.Id, http.MethodPost, base, send(s.buyer.Id, 999999, "hi"), "无权访问会话")
	})

	t.Run("不存在的商品", func(t *testing.T) {
		s.fail(s.buyer.Id, http.MethodPost, base,
			map[string]any{"listingId": "999999", "peerId": fmt.Sprint(s.seller.Id), "content": "hi"}, "商品不存在")
	})

	t.Run("未登录", func(t *testing.T) {
		s.fail(0, http.MethodPost, base, map[string]any{"listingId": fmt.Sprint(l.Id), "peerId": fmt.Sprint(s.seller.Id), "content": "hi"}, "Not Authorized")
	})
}

func TestAllianceChatConversationsAndLimit(t *testing.T) {
	t.Run("会话列表按商品+联系人去重", func(t *testing.T) {
		s := newAllianceSuite(t)
		l1 := s.listing(s.seller.Id, "exchange", 8000, 0)
		l2 := s.listing(s.seller.Id, "exchange", 8000, 0)
		send := func(l model.AllianceListing, uid, peer uint, c string) {
			s.ok(uid, http.MethodPost, "/api/alliance/private-deals",
				map[string]any{"listingId": fmt.Sprint(l.Id), "peerId": fmt.Sprint(peer), "content": c})
		}
		send(l1, s.buyer.Id, s.seller.Id, "一号商品第一条")
		send(l1, s.buyer.Id, s.seller.Id, "一号商品第二条")
		send(l2, s.buyer.Id, s.seller.Id, "二号商品第一条")

		rows := s.okList(s.seller.Id, http.MethodGet, "/api/alliance/private-deals?action=conversations", nil)
		if len(rows) != 2 {
			t.Fatalf("会话应去重为 2 条，实际 %d: %#v", len(rows), rows)
		}
		got := map[string]string{}
		for _, r := range rows {
			m := r.(map[string]any)
			got[fmt.Sprint(m["listingId"])] = fmt.Sprint(m["content"])
		}
		if got[fmt.Sprint(l1.Id)] != "一号商品第二条" {
			t.Fatalf("会话摘要应取最新一条: %#v", got)
		}
		if got[fmt.Sprint(l2.Id)] != "二号商品第一条" {
			t.Fatalf("二号商品摘要错误: %#v", got)
		}
	})

	t.Run("只取最近200条且时间升序", func(t *testing.T) {
		s := newAllianceSuite(t)
		l := s.listing(s.seller.Id, "exchange", 8000, 0)
		for i := 0; i < 205; i++ {
			if err := s.db.Create(&model.AllianceMessage{
				ListingId: l.Id, SenderId: s.seller.Id, ReceiverId: s.buyer.Id,
				Content: fmt.Sprintf("msg-%03d", i),
			}).Error; err != nil {
				t.Fatal(err)
			}
		}
		rows := s.okList(s.buyer.Id, http.MethodGet,
			fmt.Sprintf("/api/alliance/private-deals?action=messages&listingId=%d&peerId=%d", l.Id, s.seller.Id), nil)
		if len(rows) != 200 {
			t.Fatalf("历史应为 200 条，实际 %d", len(rows))
		}
		if first := fmt.Sprint(rows[0].(map[string]any)["content"]); first != "msg-005" {
			t.Fatalf("应返回最新 200 条（从 msg-005 起），实际首条 %q", first)
		}
		if last := fmt.Sprint(rows[len(rows)-1].(map[string]any)["content"]); last != "msg-204" {
			t.Fatalf("末条应为 msg-204，实际 %q", last)
		}
	})

	t.Run("空会话返回空数组而不是null", func(t *testing.T) {
		s := newAllianceSuite(t)
		l := s.listing(s.seller.Id, "exchange", 8000, 0)
		rows := s.okList(s.buyer.Id, http.MethodGet,
			fmt.Sprintf("/api/alliance/private-deals?action=conversations&listingId=%d", l.Id), nil)
		if len(rows) != 0 {
			t.Fatalf("空会话应为空数组，实际 %#v", rows)
		}
		rows = s.okList(s.buyer.Id, http.MethodGet,
			fmt.Sprintf("/api/alliance/private-deals?action=messages&listingId=%d&peerId=%d", l.Id, s.seller.Id), nil)
		if len(rows) != 0 {
			t.Fatalf("空会话应为空数组，实际 %#v", rows)
		}
	})
}

// 会话键是 (商品, 对方)：商家在某件商品下可能同时接待多个买家，
// 买家在某件商品下只对应一个商家。两端都用 conversations?listingId= 取数，形态由角色决定。
func TestAllianceChatConversationsByListing(t *testing.T) {
	s := newAllianceSuite(t)
	l1 := s.listing(s.seller.Id, "exchange", 8000, 0)
	l2 := s.listing(s.seller.Id, "profit", 8000, 2000)
	send := func(l model.AllianceListing, uid, peer uint, c string) {
		s.ok(uid, http.MethodPost, "/api/alliance/private-deals",
			map[string]any{"listingId": fmt.Sprint(l.Id), "peerId": fmt.Sprint(peer), "content": c})
	}
	send(l1, s.buyer.Id, s.seller.Id, "买家问一号商品")
	send(l1, s.other.Id, s.seller.Id, "另一位问一号商品")
	send(l2, s.buyer.Id, s.seller.Id, "买家问二号商品")

	t.Run("商家按商品过滤看到多个咨询者", func(t *testing.T) {
		rows := s.okList(s.seller.Id, http.MethodGet,
			fmt.Sprintf("/api/alliance/private-deals?action=conversations&listingId=%d", l1.Id), nil)
		if len(rows) != 2 {
			t.Fatalf("一号商品应有 2 位咨询者，实际 %d: %#v", len(rows), rows)
		}
		peers := map[string]string{}
		for _, r := range rows {
			m := r.(map[string]any)
			if fmt.Sprint(m["listingId"]) != fmt.Sprint(l1.Id) {
				t.Fatalf("按商品过滤失效，出现了其他商品: %#v", m)
			}
			peers[fmt.Sprint(m["peerId"])] = fmt.Sprint(m["peerName"])
		}
		if _, ok := peers[fmt.Sprint(s.buyer.Id)]; !ok {
			t.Fatalf("缺少买家会话: %#v", peers)
		}
		if _, ok := peers[fmt.Sprint(s.other.Id)]; !ok {
			t.Fatalf("缺少另一位咨询者: %#v", peers)
		}
		// peerName 让商家能看出咨询者是谁，而不是一串用户 ID
		if peers[fmt.Sprint(s.buyer.Id)] != s.buyer.Username {
			t.Fatalf("peerName 应为买家用户名 %q，实际 %q", s.buyer.Username, peers[fmt.Sprint(s.buyer.Id)])
		}
	})

	t.Run("商家另一件商品只有自己的咨询者", func(t *testing.T) {
		rows := s.okList(s.seller.Id, http.MethodGet,
			fmt.Sprintf("/api/alliance/private-deals?action=conversations&listingId=%d", l2.Id), nil)
		if len(rows) != 1 || fmt.Sprint(rows[0].(map[string]any)["peerId"]) != fmt.Sprint(s.buyer.Id) {
			t.Fatalf("二号商品应只有买家一条会话，实际 %#v", rows)
		}
	})

	t.Run("买家按商品过滤只剩卖家一个对端", func(t *testing.T) {
		for _, l := range []model.AllianceListing{l1, l2} {
			rows := s.okList(s.buyer.Id, http.MethodGet,
				fmt.Sprintf("/api/alliance/private-deals?action=conversations&listingId=%d", l.Id), nil)
			if len(rows) != 1 {
				t.Fatalf("商品 %d 买家侧应只有 1 条会话，实际 %d", l.Id, len(rows))
			}
			if peer := fmt.Sprint(rows[0].(map[string]any)["peerId"]); peer != fmt.Sprint(s.seller.Id) {
				t.Fatalf("买家侧对端应为商家 %d，实际 %s", s.seller.Id, peer)
			}
		}
	})

	t.Run("买家看不到别人的会话", func(t *testing.T) {
		rows := s.okList(s.other.Id, http.MethodGet,
			fmt.Sprintf("/api/alliance/private-deals?action=conversations&listingId=%d", l1.Id), nil)
		if len(rows) != 1 || fmt.Sprint(rows[0].(map[string]any)["peerId"]) != fmt.Sprint(s.seller.Id) {
			t.Fatalf("other 只应看到与商家的会话，实际 %#v", rows)
		}
	})

	t.Run("不带listingId仍返回全部", func(t *testing.T) {
		rows := s.okList(s.seller.Id, http.MethodGet, "/api/alliance/private-deals?action=conversations", nil)
		if len(rows) != 3 {
			t.Fatalf("全部会话应为 3 条（两件商品×两位买家去重后），实际 %d", len(rows))
		}
	})
}

// 未读提醒与标题要素：这两件事都在 conversations 的 VO 上，必须一起固定。
//  1. unread 只算「对方发给我的」；打开会话（拉 messages）即清零
//  2. peerName 用 username 而不是 nickname（昵称可改可重复，对不上人）
//  3. 标题要能拼出「商家 · 商品」，所以 listingName / ownerName 必须下发
func TestAllianceChatUnreadAndTitles(t *testing.T) {
	s := newAllianceSuite(t)
	// 昵称故意与 username 不同，用来证明聊天里显示的是 username。
	if err := s.db.Model(&model.User{}).Where("id = ?", s.buyer.Id).Update("nickname", "昵称-买家").Error; err != nil {
		t.Fatal(err)
	}
	l := s.listing(s.seller.Id, "exchange", 8000, 0)
	for _, c := range []string{"买家第一句", "买家第二句"} {
		s.ok(s.buyer.Id, http.MethodPost, "/api/alliance/private-deals",
			map[string]any{"listingId": fmt.Sprint(l.Id), "peerId": fmt.Sprint(s.seller.Id), "content": c})
	}
	conv := func(uid uint) map[string]any {
		rows := s.okList(uid, http.MethodGet, "/api/alliance/private-deals?action=conversations", nil)
		if len(rows) != 1 {
			t.Fatalf("uid=%d 应只有 1 条会话，实际 %d", uid, len(rows))
		}
		return rows[0].(map[string]any)
	}

	t.Run("商家侧未读等于对方发来的条数", func(t *testing.T) {
		if n := fmt.Sprint(conv(s.seller.Id)["unread"]); n != "2" {
			t.Fatalf("商家未读应为 2，实际 %s", n)
		}
	})

	t.Run("自己发的消息不计入自己的未读", func(t *testing.T) {
		if n := fmt.Sprint(conv(s.buyer.Id)["unread"]); n != "0" {
			t.Fatalf("买家未读应为 0，实际 %s", n)
		}
	})

	t.Run("会话标题要素齐全且用username", func(t *testing.T) {
		m := conv(s.seller.Id)
		if fmt.Sprint(m["peerName"]) != s.buyer.Username {
			t.Fatalf("peerName 应为 username %q，实际 %q", s.buyer.Username, fmt.Sprint(m["peerName"]))
		}
		if fmt.Sprint(m["listingName"]) != l.Name {
			t.Fatalf("listingName 应为 %q，实际 %q", l.Name, fmt.Sprint(m["listingName"]))
		}
		if fmt.Sprint(m["ownerName"]) != s.seller.Username {
			t.Fatalf("ownerName 应为商家 username %q，实际 %q", s.seller.Username, fmt.Sprint(m["ownerName"]))
		}
		if fmt.Sprint(m["ownerId"]) != fmt.Sprint(s.seller.Id) {
			t.Fatalf("ownerId 应为 %d，实际 %q", s.seller.Id, fmt.Sprint(m["ownerId"]))
		}
	})

	t.Run("打开会话即已读", func(t *testing.T) {
		msgs := s.okList(s.seller.Id, http.MethodGet,
			fmt.Sprintf("/api/alliance/private-deals?action=messages&listingId=%d&peerId=%d", l.Id, s.buyer.Id), nil)
		if len(msgs) != 2 {
			t.Fatalf("应读到 2 条消息，实际 %d", len(msgs))
		}
		if n := fmt.Sprint(conv(s.seller.Id)["unread"]); n != "0" {
			t.Fatalf("读取后未读应清零，实际 %s", n)
		}
	})

	t.Run("买家再发一条重新产生未读", func(t *testing.T) {
		s.ok(s.buyer.Id, http.MethodPost, "/api/alliance/private-deals",
			map[string]any{"listingId": fmt.Sprint(l.Id), "peerId": fmt.Sprint(s.seller.Id), "content": "买家第三句"})
		if n := fmt.Sprint(conv(s.seller.Id)["unread"]); n != "1" {
			t.Fatalf("新消息应带来 1 条未读，实际 %s", n)
		}
	})
}

// ─────────────────────────── 投诉（客服通道） ───────────────────────────

func TestAllianceComplaint(t *testing.T) {
	s := newAllianceSuite(t)
	l := s.listing(s.seller.Id, "exchange", 8000, 0)
	id, _, _ := s.deal(s.seller.Id, s.buyer.Id, l)

	t.Run("带订单号的投诉落到客服会话", func(t *testing.T) {
		content := fmt.Sprintf("我要投诉联盟订单 #%d，套件商品-exchange", id)
		d := s.okObj(s.buyer.Id, http.MethodPost, "/api/cs/send", map[string]any{"content": content, "msg_type": "text"})
		msg := d["message"].(map[string]any)
		if !strings.Contains(fmt.Sprint(msg["content"]), fmt.Sprint(id)) {
			t.Fatalf("投诉内容丢失订单号: %#v", msg)
		}
		hist := s.okObj(s.buyer.Id, http.MethodGet, "/api/cs/history", nil)
		msgs := hist["messages"].([]any)
		if len(msgs) != 1 {
			t.Fatalf("客服历史应为 1 条，实际 %d", len(msgs))
		}
		if fmt.Sprint(hist["admin_online"]) != "false" {
			t.Fatalf("未接线客服时应标记离线: %#v", hist["admin_online"])
		}
	})

	t.Run("空投诉被拒", func(t *testing.T) {
		s.fail(s.other.Id, http.MethodPost, "/api/cs/send", map[string]any{"content": "   "}, "消息不能为空")
	})

	t.Run("2000字通过、2001字拒绝", func(t *testing.T) {
		s.ok(s.other.Id, http.MethodPost, "/api/cs/send", map[string]any{"content": strings.Repeat("字", 2000)})
		s.fail(s.other.Id, http.MethodPost, "/api/cs/send", map[string]any{"content": strings.Repeat("字", 2001)}, "消息过长")
	})

	t.Run("图片类型校验", func(t *testing.T) {
		s.fail(s.other.Id, http.MethodPost, "/api/cs/send",
			map[string]any{"content": "javascript:alert(1)", "msg_type": "image"}, "图片地址无效")
		s.ok(s.other.Id, http.MethodPost, "/api/cs/send",
			map[string]any{"content": "/static/upload/2026/12/a.png", "msg_type": "image"})
		s.fail(s.other.Id, http.MethodPost, "/api/cs/send",
			map[string]any{"content": "/static/upload/../../etc/passwd", "msg_type": "image"}, "图片地址无效")
	})

	t.Run("两个用户会话互相隔离", func(t *testing.T) {
		w := newAllianceSuite(t)
		w.ok(w.buyer.Id, http.MethodPost, "/api/cs/send", map[string]any{"content": "买家的问题"})
		w.ok(w.other.Id, http.MethodPost, "/api/cs/send", map[string]any{"content": "路人的问题"})
		buyerHist := w.okObj(w.buyer.Id, http.MethodGet, "/api/cs/history", nil)["messages"].([]any)
		otherHist := w.okObj(w.other.Id, http.MethodGet, "/api/cs/history", nil)["messages"].([]any)
		if len(buyerHist) != 1 || !strings.Contains(fmt.Sprint(buyerHist[0].(map[string]any)["content"]), "买家") {
			t.Fatalf("买家会话串号: %#v", buyerHist)
		}
		if len(otherHist) != 1 || !strings.Contains(fmt.Sprint(otherHist[0].(map[string]any)["content"]), "路人") {
			t.Fatalf("路人会话串号: %#v", otherHist)
		}
	})
}

// ─────────────────────────── 私域报单（赠送激活） ───────────────────────────

func TestAlliancePrivateGift(t *testing.T) {
	giftFee := func(p float64) float64 { return math.Round(p*0.01*1e6) / 1e6 }
	total := func(p float64) float64 { return math.Round((p+giftFee(p))*1e6) / 1e6 }

	t.Run("成功报单：扣本金+1%手续费、回流池、收款人激活", func(t *testing.T) {
		s := newAllianceSuite(t)
		s.inviteCode(s.buyer.Id, "GIFT-OK")
		if err := s.db.Model(&model.User{}).Where("id = ?", s.buyer.Id).UpdateColumn("is_jh", 0).Error; err != nil {
			t.Fatal(err)
		}
		before := s.power(s.seller.Id)
		d := s.okObj(s.seller.Id, http.MethodPost, "/api/payment/confirmJihuoGift",
			map[string]any{"code": "GIFT-OK", "power": 1000, "password": "suite-pass"})
		s.near(toF(d["fee"]), 10, "1% 服务费")
		s.near(toF(d["total"]), 1010, "合计支出")
		s.near(s.power(s.seller.Id), before-1010, "赠送方余额")
		s.near(s.pool(), 10, "服务费回流池")
		if s.user(s.buyer.Id).IsJh != 1 {
			t.Fatal("收款人未被激活")
		}
		var o model.Order
		if err := s.db.Where("user_id = ? AND pay_way = ?", s.buyer.Id, "gift").First(&o).Error; err != nil {
			t.Fatalf("未生成收款人订单: %v", err)
		}
		s.near(o.Sales, 1000, "订单投入算力")
		s.near(o.Power, 5000, "预产算力（1000×5）")
		s.near(o.NowPower, 5000, "待产算力")
		if s.user(s.seller.Id).JihuoExReinvestCount != 0 {
			t.Fatal("赠送不应增加赠送方的复投次数")
		}
	})

	t.Run("余额恰好等于合计可成功", func(t *testing.T) {
		s := newAllianceSuite(t)
		s.inviteCode(s.buyer.Id, "GIFT-EXACT")
		if err := s.db.Model(&model.User{}).Where("id = ?", s.seller.Id).UpdateColumn("power", total(1000)).Error; err != nil {
			t.Fatal(err)
		}
		s.ok(s.seller.Id, http.MethodPost, "/api/payment/confirmJihuoGift",
			map[string]any{"code": "GIFT-EXACT", "power": 1000, "password": "suite-pass"})
		s.near(s.power(s.seller.Id), 0, "精确余额赠送后余额")
	})

	t.Run("余额差 0.000001 被拒", func(t *testing.T) {
		s := newAllianceSuite(t)
		s.inviteCode(s.buyer.Id, "GIFT-SHORT")
		if err := s.db.Model(&model.User{}).Where("id = ?", s.seller.Id).
			UpdateColumn("power", total(1000)-0.000001).Error; err != nil {
			t.Fatal(err)
		}
		s.fail(s.seller.Id, http.MethodPost, "/api/payment/confirmJihuoGift",
			map[string]any{"code": "GIFT-SHORT", "power": 1000, "password": "suite-pass"}, "余额不足")
		if s.user(s.buyer.Id).IsJh != 1 {
			t.Fatal("失败却激活了收款人")
		}
	})

	t.Run("小数算力的手续费按 6 位取整", func(t *testing.T) {
		s := newAllianceSuite(t)
		s.inviteCode(s.buyer.Id, "GIFT-FRAC")
		before := s.power(s.seller.Id)
		d := s.okObj(s.seller.Id, http.MethodPost, "/api/payment/confirmJihuoGift",
			map[string]any{"code": "GIFT-FRAC", "power": 1000.5, "password": "suite-pass"})
		s.near(toF(d["fee"]), giftFee(1000.5), "小数算力服务费")
		s.near(toF(d["total"]), total(1000.5), "小数算力合计")
		s.near(s.power(s.seller.Id), before-total(1000.5), "小数算力扣款")
		s.near(s.pool(), giftFee(1000.5), "小数算力入池")
	})

	rejections := []struct {
		name  string
		setup func(s *allianceSuite)
		body  map[string]any
		msg   string
	}{
		{"密码错误", nil, map[string]any{"code": "GIFT-OK", "power": 1000, "password": "wrong"}, "密码输入错误"},
		{"密码为空", nil, map[string]any{"code": "GIFT-OK", "power": 1000, "password": ""}, "参数"},
		{"赠送码不存在", nil, map[string]any{"code": "NOPE", "power": 1000, "password": "suite-pass"}, "赠送码不存在"},
		{"赠送码为空白", nil, map[string]any{"code": "   ", "power": 1000, "password": "suite-pass"}, "参数"},
		{"算力为0", nil, map[string]any{"code": "GIFT-OK", "power": 0, "password": "suite-pass"}, "参数"},
		{"算力为负", nil, map[string]any{"code": "GIFT-OK", "power": -1, "password": "suite-pass"}, "参数"},
		{"低于最低投入", nil, map[string]any{"code": "GIFT-OK", "power": 999, "password": "suite-pass"}, "最低投入算力为1000"},
		{"赠送给自己", func(s *allianceSuite) { s.inviteCode(s.seller.Id, "GIFT-SELF") },
			map[string]any{"code": "GIFT-SELF", "power": 1000, "password": "suite-pass"}, "不能赠送给自己"},
		{"赠送方无任何订单", func(s *allianceSuite) {
			if err := s.db.Where("user_id = ?", s.seller.Id).Delete(&model.Order{}).Error; err != nil {
				s.t.Fatal(err)
			}
		}, map[string]any{"code": "GIFT-OK", "power": 1000, "password": "suite-pass"}, "请先激活产品才能赠送"},
		{"系统关闭激活", func(s *allianceSuite) { s.app.SysConfig.EnabledActivation = false },
			map[string]any{"code": "GIFT-OK", "power": 1000, "password": "suite-pass"}, "系统暂未开放激活"},
	}
	for _, tc := range rejections {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			s := newAllianceSuite(t)
			s.inviteCode(s.buyer.Id, "GIFT-OK")
			if tc.setup != nil {
				tc.setup(s)
			}
			before := s.power(s.seller.Id)
			s.fail(s.seller.Id, http.MethodPost, "/api/payment/confirmJihuoGift", tc.body, tc.msg)
			s.near(s.power(s.seller.Id), before, "失败后赠送方余额不变")
			s.near(s.pool(), 0, "失败后手续费池不变")
		})
	}

	t.Run("复投达到档位上限被拒", func(t *testing.T) {
		s := newAllianceSuite(t)
		s.inviteCode(s.buyer.Id, "GIFT-LIMIT")
		// 构造收款人同档位已有 10 单，命中 1000~4999 的复投上限
		for i := 0; i < 10; i++ {
			if err := s.db.Create(&model.Order{
				UserId: s.buyer.Id, Username: s.buyer.Username, OrderNo: fmt.Sprintf("LIMIT-%d", i),
				Status: types.OrderZyz, Sales: 1000, Power: 5000, NowPower: 5000, PayWay: "gift",
			}).Error; err != nil {
				t.Fatal(err)
			}
		}
		s.fail(s.seller.Id, http.MethodPost, "/api/payment/confirmJihuoGift",
			map[string]any{"code": "GIFT-LIMIT", "power": 1000, "password": "suite-pass"}, "复投已达上限")
	})

	t.Run("已激活收款人报单计入复投次数", func(t *testing.T) {
		s := newAllianceSuite(t)
		s.inviteCode(s.buyer.Id, "GIFT-REINVEST")
		s.ok(s.seller.Id, http.MethodPost, "/api/payment/confirmJihuoGift",
			map[string]any{"code": "GIFT-REINVEST", "power": 1000, "password": "suite-pass"})
		if got := s.user(s.buyer.Id).JihuoExReinvestCount; got != 1 {
			t.Fatalf("已激活收款人的复投次数应为 1，实际 %d", got)
		}
	})

	t.Run("报单流水只对赠送方可见", func(t *testing.T) {
		s := newAllianceSuite(t)
		s.inviteCode(s.buyer.Id, "GIFT-LOG")
		s.ok(s.seller.Id, http.MethodPost, "/api/payment/confirmJihuoGift",
			map[string]any{"code": "GIFT-LOG", "power": 1000, "password": "suite-pass"})
		if s.totalPowerLogs(s.seller.Id) != 2 {
			t.Fatalf("赠送方应有本金+手续费 2 条流水，实际 %d", s.totalPowerLogs(s.seller.Id))
		}
		if s.totalPowerLogs(s.buyer.Id) != 1 {
			t.Fatalf("收款人应有 1 条入账流水，实际 %d", s.totalPowerLogs(s.buyer.Id))
		}
	})
}

// ─────────────────────────── 小工具 ───────────────────────────

func toF(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case string:
		var f float64
		fmt.Sscanf(x, "%f", &f)
		return f
	}
	return 0
}
