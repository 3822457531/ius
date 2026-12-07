package admin

// 后台联盟管理的真实 HTTP 往返测试：真实 handler、真实 SQLite 事务，不 mock 数据层。
// 覆盖：商品列表筛选与分页、强制下架/恢复上架、托管订单列表与汇总。
// 这里不验证算力结算——后台刻意不具备任何资金动作，结算只在 handler.AllianceHandler。

import (
	"bytes"
	"chatplus/core"
	"chatplus/core/types"
	"chatplus/store/model"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

type adminAllianceSuite struct {
	t   *testing.T
	db  *gorm.DB
	all *AllianceHandler
	r   *gin.Engine

	seller, buyer model.User
}

func newAdminAllianceSuite(t *testing.T) *adminAllianceSuite {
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
	t.Cleanup(func() { _ = sqlDB.Close() })

	if err := db.AutoMigrate(&model.User{}, &model.AllianceListing{}, &model.AllianceDeal{}, &model.Config{}, &model.PowerLog{}); err != nil {
		t.Fatal(err)
	}
	// SaveTiers 会读写 marker='system' 的那行配置，这里放一条空的真实记录。
	if err := db.Create(&model.Config{Key: "system", Config: "{}"}).Error; err != nil {
		t.Fatal(err)
	}

	s := &adminAllianceSuite{t: t, db: db, seller: model.User{Username: "seller"}, buyer: model.User{Username: "buyer"}}
	s.seller.Nickname = "商家甲"
	for _, u := range []*model.User{&s.seller, &s.buyer} {
		u.Status = true
		if err := db.Create(u).Error; err != nil {
			t.Fatal(err)
		}
	}

	all, err := NewAllianceHandler(&core.AppServer{Engine: gin.New(), SysConfig: &types.SystemConfig{}}, db)
	if err != nil {
		t.Fatal(err)
	}
	s.all = all

	gin.SetMode(gin.TestMode)
	s.r = gin.New()
	g := s.r.Group("/api/admin/alliance/")
	g.POST("listings", all.Listings)
	g.POST("listing/setStatus", all.SetListingStatus)
	g.POST("deals", all.Deals)
	g.POST("deal/cancel", all.CancelDeal)
	g.POST("tiers", all.Tiers)
	g.POST("tiers/save", all.SaveTiers)
	return s
}

func (s *adminAllianceSuite) post(path string, body any) map[string]any {
	s.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		s.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/admin/alliance/"+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.r.ServeHTTP(w, req)

	var env struct {
		Code    float64 `json:"code"`
		Message string  `json:"message"`
		Data    any     `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		s.t.Fatalf("%s 响应不是合法 JSON: %s", path, w.Body.String())
	}
	if env.Code != 0 {
		s.t.Fatalf("%s 期望成功，实际失败: %s", path, env.Message)
	}
	out, _ := env.Data.(map[string]any)
	return out
}

// try 允许期望失败的请求，返回 code 与 message，供校验类用例断言。
func (s *adminAllianceSuite) try(path string, body any) (float64, string) {
	s.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		s.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/admin/alliance/"+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.r.ServeHTTP(w, req)
	var env struct {
		Code    float64 `json:"code"`
		Message string  `json:"message"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		s.t.Fatalf("%s 响应不是合法 JSON: %s", path, w.Body.String())
	}
	return env.Code, env.Message
}

func TestAdminAllianceTiers(t *testing.T) {
	s := newAdminAllianceSuite(t)

	t.Run("未配置时下发默认档位", func(t *testing.T) {
		data := s.post("tiers", map[string]any{})
		if data["isDefault"] != true {
			t.Fatalf("空配置应标记为默认: %#v", data)
		}
		items, _ := data["tiers"].([]any)
		if len(items) != len(types.DefaultAllianceTiers()) {
			t.Fatalf("档位数量不符: %#v", data)
		}
		first := items[0].(map[string]any)
		if first["label"] != "普通会员" || fmt.Sprint(first["minInvest"]) != "1000" || fmt.Sprint(first["private"]) != "1" {
			t.Fatalf("首档应为普通会员 1000/私域1: %#v", first)
		}
		last := items[len(items)-1].(map[string]any)
		if last["label"] != "3星创客" || fmt.Sprint(last["exchange"]) != "2" || fmt.Sprint(last["profit"]) != "2" || fmt.Sprint(last["private"]) != "30" {
			t.Fatalf("末档应为 3星创客 2/2/30: %#v", last)
		}
	})

	t.Run("保存后立即生效并刷新缓存", func(t *testing.T) {
		custom := []map[string]any{
			{"key": "a", "label": "A档", "minInvest": 0, "private": 2, "exchange": 0, "profit": 0},
			{"key": "b", "label": "B档", "minInvest": 30000, "private": 40, "exchange": 5, "profit": 6},
		}
		data := s.post("tiers/save", map[string]any{"tiers": custom})
		if data["isDefault"] != false {
			t.Fatalf("保存后不应再标记默认: %#v", data)
		}
		// AppServer 缓存必须同步，否则线上要重启才生效
		if _, ok := s.all.App.SysConfig.AllianceTierFor(30000); !ok {
			t.Fatal("缓存未刷新")
		}
		tier, ok := s.all.App.SysConfig.AllianceTierFor(31000)
		if !ok || tier.Label != "B档" || tier.AllianceQuota("profit") != 6 {
			t.Fatalf("自定义档位未落到缓存: %#v ok=%v", tier, ok)
		}
	})

	t.Run("传空数组恢复出厂默认", func(t *testing.T) {
		data := s.post("tiers/save", map[string]any{"tiers": []any{}})
		if data["isDefault"] != true {
			t.Fatalf("清空后应标记默认: %#v", data)
		}
		if _, ok := s.all.App.SysConfig.AllianceTierFor(0); ok {
			t.Fatal("恢复默认后 0 投入不应命中任何档位")
		}
	})

	t.Run("非法档位被拒绝", func(t *testing.T) {
		bad := []struct {
			name  string
			tiers []map[string]any
		}{
			{"标识重复", []map[string]any{
				{"key": "x", "label": "X", "minInvest": 0},
				{"key": "x", "label": "Y", "minInvest": 1000},
			}},
			{"门槛未严格递增", []map[string]any{
				{"key": "x", "label": "X", "minInvest": 5000},
				{"key": "y", "label": "Y", "minInvest": 5000},
			}},
			{"名称为空", []map[string]any{{"key": "x", "label": " ", "minInvest": 0}}},
			{"名额超上限", []map[string]any{{"key": "x", "label": "X", "minInvest": 0, "private": 1001}}},
			{"名称为负", []map[string]any{{"key": "x", "label": "X", "minInvest": 0, "exchange": -1}}},
			{"档位过多", func() []map[string]any {
				out := make([]map[string]any, 11)
				for i := range out {
					out[i] = map[string]any{"key": fmt.Sprintf("k%d", i), "label": "L", "minInvest": i * 1000}
				}
				return out
			}()},
		}
		for _, tc := range bad {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				code, msg := s.try("tiers/save", map[string]any{"tiers": tc.tiers})
				if code == 0 {
					t.Fatalf("应被拒绝，实际通过: %#v", tc.tiers)
				}
				if msg == "" {
					t.Fatal("拒绝时应给出原因")
				}
			})
		}
		// 前面的失败不能污染已有配置
		data := s.post("tiers", map[string]any{})
		if data["isDefault"] != true {
			t.Fatalf("非法请求不应写入配置: %#v", data)
		}
	})
}

func (s *adminAllianceSuite) page(path string, body any) (map[string]any, []any) {
	s.t.Helper()
	data := s.post(path, body)
	page, _ := data["data"].(map[string]any)
	items, _ := page["items"].([]any)
	return page, items
}

func (s *adminAllianceSuite) listing(zone string, pay float64, status int) model.AllianceListing {
	s.t.Helper()
	row := model.AllianceListing{
		OwnerId: s.seller.Id, Zone: zone, Name: "后台测试-" + zone, Product: "后台测试-" + zone,
		URL: "https://example.com/p", PayPower: pay, ProductAmount: 700, Status: status,
	}
	if err := s.db.Create(&row).Error; err != nil {
		s.t.Fatal(err)
	}
	// Status 带 gorm `default:1`，Create 时传 0 会被默认值覆盖（与 PayPower 同类问题），
	// 这里用显式 UPDATE 落真实状态。
	if status != 1 {
		if err := s.db.Model(&row).UpdateColumn("status", status).Error; err != nil {
			s.t.Fatal(err)
		}
		row.Status = status
	}
	return row
}

func TestAdminAllianceListingList(t *testing.T) {
	s := newAdminAllianceSuite(t)
	active := s.listing("exchange", 8000, 1)
	s.listing("profit", 9000, 1)
	offline := s.listing("exchange", 7000, 0)

	t.Run("默认不过滤状态：在售与已下架都返回", func(t *testing.T) {
		page, items := s.page("listings", map[string]any{"page": 1, "page_size": 20})
		if fmt.Sprint(page["total"]) != "3" || len(items) != 3 {
			t.Fatalf("期望 3 条，实际 total=%v items=%d", page["total"], len(items))
		}
		// 商家展示名来自 users 表补齐
		if items[0].(map[string]any)["ownerName"] != "商家甲" {
			t.Fatalf("ownerName 未补齐: %#v", items[0])
		}
	})

	t.Run("状态筛选区分在售与已下架", func(t *testing.T) {
		_, items := s.page("listings", map[string]any{"status": 0})
		if len(items) != 1 || fmt.Sprint(items[0].(map[string]any)["id"]) != fmt.Sprint(offline.Id) {
			t.Fatalf("status=0 应只返回已下架商品: %#v", items)
		}
		if _, items = s.page("listings", map[string]any{"status": 1}); len(items) != 2 {
			t.Fatalf("status=1 应返回 2 条，实际 %d", len(items))
		}
	})

	t.Run("分区与关键词筛选", func(t *testing.T) {
		if _, items := s.page("listings", map[string]any{"zone": "profit"}); len(items) != 1 {
			t.Fatalf("zone=profit 应返回 1 条，实际 %d", len(items))
		}
		if _, items := s.page("listings", map[string]any{"keyword": "example.com"}); len(items) != 3 {
			t.Fatalf("链接关键词应命中 3 条，实际 %d", len(items))
		}
		if _, items := s.page("listings", map[string]any{"keyword": "不存在"}); len(items) != 0 {
			t.Fatalf("无效关键词应返回空，实际 %d", len(items))
		}
	})

	t.Run("统计不受状态筛选影响", func(t *testing.T) {
		data := s.post("listings", map[string]any{"status": 0})
		stat, _ := data["stat"].(map[string]any)
		if fmt.Sprint(stat["active"]) != "2" || fmt.Sprint(stat["offline"]) != "1" {
			t.Fatalf("统计不符: %#v", stat)
		}
	})

	t.Run("分页生效", func(t *testing.T) {
		page, items := s.page("listings", map[string]any{"page": 2, "page_size": 2})
		if len(items) != 1 || fmt.Sprint(page["total"]) != "3" {
			t.Fatalf("分页不符: total=%v items=%d", page["total"], len(items))
		}
	})

	t.Run("确认下架后统计与筛选同步", func(t *testing.T) {
		s.post("listing/setStatus", map[string]any{"id": fmt.Sprint(active.Id), "status": 0})
		data := s.post("listings", map[string]any{})
		stat, _ := data["stat"].(map[string]any)
		if fmt.Sprint(stat["active"]) != "1" || fmt.Sprint(stat["offline"]) != "2" {
			t.Fatalf("强制下架后统计不符: %#v", stat)
		}
	})
}

func TestAdminAllianceSetListingStatus(t *testing.T) {
	s := newAdminAllianceSuite(t)
	row := s.listing("exchange", 8000, 1)

	t.Run("强制下架写入 status=0", func(t *testing.T) {
		out := s.post("listing/setStatus", map[string]any{"id": fmt.Sprint(row.Id), "status": 0})
		if fmt.Sprint(out["status"]) != "0" {
			t.Fatalf("status 应为 0，实际 %v", out["status"])
		}
		var fresh model.AllianceListing
		if err := s.db.First(&fresh, row.Id).Error; err != nil {
			t.Fatal(err)
		}
		if fresh.Status != 0 {
			t.Fatalf("库内状态未更新: %d", fresh.Status)
		}
	})

	t.Run("恢复上架不受名额限制", func(t *testing.T) {
		// 后台是运营手段（违规/误挂），不做额度校验：同一分区堆两条也能恢复
		second := s.listing("exchange", 6000, 1)
		out := s.post("listing/setStatus", map[string]any{"id": fmt.Sprint(row.Id), "status": 1})
		if fmt.Sprint(out["status"]) != "1" {
			t.Fatalf("status 应为 1，实际 %v", out["status"])
		}
		var active int64
		s.db.Model(&model.AllianceListing{}).Where("owner_id = ? AND zone = ? AND status = 1", s.seller.Id, "exchange").Count(&active)
		if active != 2 {
			t.Fatalf("恢复正常后应有 2 条在售，实际 %d（second=%d）", active, second.Id)
		}
	})

	t.Run("进行中订单笔数回传", func(t *testing.T) {
		deal := model.AllianceDeal{ListingId: row.Id, Zone: "exchange", BuyerId: s.buyer.Id, SellerId: s.seller.Id, Status: "pending_seller"}
		if err := s.db.Create(&deal).Error; err != nil {
			t.Fatal(err)
		}
		out := s.post("listing/setStatus", map[string]any{"id": fmt.Sprint(row.Id), "status": 0})
		if fmt.Sprint(out["pendingDeals"]) != "1" {
			t.Fatalf("应回传 1 笔进行中订单，实际 %v", out["pendingDeals"])
		}
	})

	t.Run("非法参数被拒", func(t *testing.T) {
		for _, body := range []map[string]any{
			{"id": "", "status": 0},
			{"id": fmt.Sprint(row.Id), "status": 2},
			{"id": fmt.Sprint(row.Id)},
			{"id": "999999", "status": 0},
		} {
			if _, err := s.tryPost("listing/setStatus", body); err == nil {
				t.Fatalf("期望拒绝: %#v", body)
			}
		}
	})
}

func TestAdminAllianceDealList(t *testing.T) {
	s := newAdminAllianceSuite(t)
	l := s.listing("profit", 8000, 1)
	deals := []model.AllianceDeal{
		{ListingId: l.Id, Zone: "profit", BuyerId: s.buyer.Id, SellerId: s.seller.Id, Status: "pending_seller", PayPower: 8000, FeePower: 80, Remark: "让利区订单"},
		{ListingId: l.Id, Zone: "profit", BuyerId: s.buyer.Id, SellerId: s.seller.Id, Status: "done", PayPower: 8000, FeePower: 80, Remark: "已完成订单"},
	}
	for i := range deals {
		if err := s.db.Create(&deals[i]).Error; err != nil {
			t.Fatal(err)
		}
	}

	page, items := s.page("deals", map[string]any{})
	if fmt.Sprint(page["total"]) != "2" || len(items) != 2 {
		t.Fatalf("期望 2 笔订单，实际 total=%v items=%d", page["total"], len(items))
	}
	if items[0].(map[string]any)["buyerName"] != "buyer" || items[0].(map[string]any)["sellerName"] != "商家甲" {
		t.Fatalf("买卖双方展示名未补齐: %#v", items[0])
	}

	if _, items = s.page("deals", map[string]any{"status": "done"}); len(items) != 1 {
		t.Fatalf("status=done 应返回 1 笔，实际 %d", len(items))
	}
	if _, items = s.page("deals", map[string]any{"keyword": "让利区"}); len(items) != 1 {
		t.Fatalf("备注关键词应命中 1 笔，实际 %d", len(items))
	}
	if _, items = s.page("deals", map[string]any{"zone": "exchange"}); len(items) != 0 {
		t.Fatalf("zone=exchange 应返回空，实际 %d", len(items))
	}

	data := s.post("deals", map[string]any{})
	stat, _ := data["stat"].(map[string]any)
	if fmt.Sprint(stat["payPower"]) != "16000" || fmt.Sprint(stat["feePower"]) != "160" {
		t.Fatalf("托管算力汇总不符: %#v", stat)
	}
}

func TestAdminAllianceCancelDeal(t *testing.T) {
	s := newAdminAllianceSuite(t)
	l := s.listing("exchange", 8000, 1)
	if err := s.db.Model(&s.buyer).UpdateColumn("power", 10000).Error; err != nil {
		t.Fatal(err)
	}
	s.buyer.Power = 10000
	deal := model.AllianceDeal{
		ListingId: l.Id, Zone: "exchange", BuyerId: s.buyer.Id, SellerId: s.seller.Id,
		Status: "pending_seller", PayPower: 8000, FeePower: 80,
	}
	if err := s.db.Create(&deal).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Model(&s.buyer).UpdateColumn("power", 1920).Error; err != nil {
		t.Fatal(err)
	}

	out := s.post("deal/cancel", map[string]any{"id": fmt.Sprint(deal.Id)})
	row, _ := out["deal"].(map[string]any)
	if fmt.Sprint(row["status"]) != "cancelled" {
		t.Fatalf("取消后状态应为 cancelled: %#v", out)
	}
	var buyer model.User
	if err := s.db.First(&buyer, s.buyer.Id).Error; err != nil {
		t.Fatal(err)
	}
	if buyer.Power != 10000 {
		t.Fatalf("应退回本金和手续费，余额 %g", buyer.Power)
	}

	out = s.post("deal/cancel", map[string]any{"id": fmt.Sprint(deal.Id)})
	if err := s.db.First(&buyer, s.buyer.Id).Error; err != nil {
		t.Fatal(err)
	}
	if buyer.Power != 10000 {
		t.Fatalf("重复取消不应再次退款，余额 %g", buyer.Power)
	}

	sent := model.AllianceDeal{
		ListingId: l.Id, Zone: "exchange", BuyerId: s.buyer.Id, SellerId: s.seller.Id,
		Status: "pending_buyer", SellerConfirmed: true, PayPower: 1000, FeePower: 10,
	}
	if err := s.db.Create(&sent).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.tryPost("deal/cancel", map[string]any{"id": fmt.Sprint(sent.Id)}); err == nil {
		t.Fatal("商家已发单的订单不应被取消")
	}
}

// tryPost 返回业务错误信息，用于断言拒绝路径。
func (s *adminAllianceSuite) tryPost(path string, body any) (string, error) {
	s.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		s.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/admin/alliance/"+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.r.ServeHTTP(w, req)

	var env struct {
		Code    float64 `json:"code"`
		Message string  `json:"message"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		return "", fmt.Errorf("非法 JSON: %s", w.Body.String())
	}
	if env.Code == 0 {
		return "", nil
	}
	return env.Message, fmt.Errorf("%s", env.Message)
}
