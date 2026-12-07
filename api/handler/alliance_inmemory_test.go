package handler

import (
	"bytes"
	"chatplus/core/types"
	"chatplus/store/model"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// These tests execute real handlers and transactions against a disposable SQLite
// database. MySQL row locking and background release jobs require separate tests.
type allianceFixture struct {
	t                    *testing.T
	db                   *gorm.DB
	h                    *AllianceHandler
	seller, buyer, other model.User
}

func newAllianceFixture(t *testing.T) *allianceFixture {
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
	if err = db.AutoMigrate(&model.User{}, &model.Order{}, &model.PowerLog{}, &model.PowerPool{}); err != nil {
		t.Fatal(err)
	}
	h, err := NewAllianceHandler(nil, db)
	if err != nil {
		t.Fatal(err)
	}
	f := &allianceFixture{t: t, db: db, h: h}
	for i, u := range []*model.User{&f.seller, &f.buyer, &f.other} {
		*u = model.User{Username: fmt.Sprintf("alliance-user-%d", i), Power: 100000, IsJh: 1}
		if err = db.Create(u).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Create(&model.Order{UserId: f.seller.Id, Username: f.seller.Username, OrderNo: "qualification", Status: types.OrderZyz, Sales: 50000, Power: 250000, NowPower: 250000, PayWay: "tg"}).Error; err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *allianceFixture) request(uid uint, method, path string, body any) map[string]any {
	f.t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		f.t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if uid > 0 {
			c.Set(types.LoginUserID, uid)
		}
		c.Next()
	})
	r.GET("/me", f.h.Me)
	r.GET("/listings", f.h.Listings)
	r.POST("/listings", f.h.CreateListing)
	r.POST("/exchange", f.h.Exchange)
	r.GET("/deals", f.h.PrivateDeals)
	r.POST("/messages", f.h.StartPrivateDeal)
	r.POST("/deals/:id/confirm", f.h.ConfirmPrivateDeal)
	req := httptest.NewRequest(method, path, bytes.NewReader(encoded))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var result map[string]any
	if err = json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		f.t.Fatalf("response %s: %v", w.Body.String(), err)
	}
	return result
}
func (f *allianceFixture) listing(zone string) model.AllianceListing {
	f.t.Helper()
	l := model.AllianceListing{OwnerId: f.seller.Id, Zone: zone, Name: "Test product", URL: "https://example.com",
		PayPower: 8000, ProductAmount: 700, ProfitPower: 2000, Status: 1,
		// 公域必须带区间，否则 exchange 会以「商家尚未设置兑换限额」拒绝
		MinPower: 1000, MaxPower: 200000}
	if err := f.db.Create(&l).Error; err != nil {
		f.t.Fatal(err)
	}
	return l
}
func (f *allianceFixture) user(id uint) model.User {
	f.t.Helper()
	var u model.User
	if err := f.db.First(&u, id).Error; err != nil {
		f.t.Fatal(err)
	}
	return u
}
func allianceData(t *testing.T, r map[string]any) map[string]any {
	t.Helper()
	mustOK(t, r)
	d, ok := r["data"].(map[string]any)
	if !ok {
		t.Fatalf("object required: %#v", r)
	}
	return d
}
func (f *allianceFixture) pendingCount() int64 {
	var count int64
	if err := f.db.Model(&model.Order{}).Where("pay_way = ?", alliancePayWayTopup).Count(&count).Error; err != nil {
		f.t.Fatal(err)
	}
	return count
}

func TestAllianceInMemoryEscrow(t *testing.T) {
	for _, zone := range []string{allianceZoneExchange, allianceZoneProfit} {
		t.Run(zone, func(t *testing.T) {
			f := newAllianceFixture(t)
			l := f.listing(zone)
			r := allianceData(t, f.request(f.buyer.Id, http.MethodPost, "/exchange", map[string]any{"listingId": allianceId(l.Id), "zone": zone, "power": 8000}))
			id := parseAllianceID(asS(r["id"]))
			if f.user(f.buyer.Id).Power != 91920 || f.user(f.seller.Id).Power != 100000 || f.pendingCount() != 0 {
				t.Fatal("payment must debit only the buyer and escrow the principal")
			}
			if _, _, err := f.h.confirmDeal(f.buyer.Id, id); err == nil {
				t.Fatal("buyer received before shipment")
			}
			if _, _, err := f.h.confirmDeal(f.other.Id, id); err == nil {
				t.Fatal("nonparty confirmed")
			}
			if _, _, err := f.h.confirmDeal(f.seller.Id, id); err != nil {
				t.Fatal(err)
			}
			if f.user(f.seller.Id).Power != 100000 {
				t.Fatal("shipment settled early")
			}
			// Changing the listing after payment must not alter the deal snapshot.
			if err := f.db.Model(&l).Updates(map[string]any{"pay_power": 9000, "profit_power": 3000}).Error; err != nil {
				t.Fatal(err)
			}
			if _, _, err := f.h.confirmDeal(f.buyer.Id, id); err != nil {
				t.Fatal(err)
			}
			if _, _, err := f.h.confirmDeal(f.buyer.Id, id); err != nil {
				t.Fatal(err)
			}
			if f.user(f.seller.Id).Power != 108000 {
				t.Fatal("settlement missing or duplicated")
			}
			var pool model.PowerPool
			if err := f.db.First(&pool, 1).Error; err != nil {
				t.Fatal(err)
			}
			if pool.TotalPower != 80 {
				t.Fatalf("fee pool: %g", pool.TotalPower)
			}
			var logs int64
			f.db.Model(&model.PowerLog{}).Where("user_id = ?", f.seller.Id).Count(&logs)
			if logs != 1 {
				t.Fatal("seller logs duplicated")
			}
			if zone == allianceZoneExchange {
				if f.pendingCount() != 0 || f.user(f.buyer.Id).Coin != 0 {
					t.Fatal("exchange minted pending/coin")
				}
			} else {
				var grants []model.Order
				f.db.Where("pay_way = ?", alliancePayWayTopup).Order("id").Find(&grants)
				if len(grants) != 2 || grants[0].Power != 10000 || grants[1].Power != 2000 || grants[0].Sales != 2000 || grants[1].Sales != 2000 {
					t.Fatalf("invalid release grants: %+v", grants)
				}
				max, _, _, err := f.h.maxInvestAndReinvest(f.db, f.buyer.Id)
				if err != nil || max != 0 {
					t.Fatal("pending grant counted as investment qualification")
				}
			}
		})
	}
}

func TestAllianceInMemoryInvalidPayments(t *testing.T) {
	f := newAllianceFixture(t)
	l := f.listing(allianceZoneExchange)
	for _, tc := range []struct {
		name string
		user uint
		body map[string]any
	}{
		{"self", f.seller.Id, map[string]any{"listingId": allianceId(l.Id)}},
		{"zone mismatch", f.buyer.Id, map[string]any{"listingId": allianceId(l.Id), "zone": "private"}},
		{"missing listing", f.buyer.Id, map[string]any{"listingId": "9999"}},
		// 缺 power 就是「没填兑换数量」，必须拒
		{"missing power", f.buyer.Id, map[string]any{"listingId": allianceId(l.Id)}},
	} {
		t.Run(tc.name, func(t *testing.T) { mustFail(t, f.request(tc.user, http.MethodPost, "/exchange", tc.body), "") })
	}
	if err := f.db.Model(&model.User{}).Where("id = ?", f.buyer.Id).UpdateColumn("power", 8079.999999).Error; err != nil {
		t.Fatal(err)
	}
	mustFail(t, f.request(f.buyer.Id, http.MethodPost, "/exchange", map[string]any{"listingId": allianceId(l.Id), "power": 8000}), "")
	if err := f.db.Model(&model.User{}).Where("id = ?", f.buyer.Id).UpdateColumn("power", 8080).Error; err != nil {
		t.Fatal(err)
	}
	mustOK(t, f.request(f.buyer.Id, http.MethodPost, "/exchange", map[string]any{"listingId": allianceId(l.Id), "power": 8000}))
	if f.user(f.buyer.Id).Power != 0 {
		t.Fatal("exact balance payment failed")
	}
	mustFail(t, f.request(0, http.MethodGet, "/me", nil), "")
}

func TestAllianceInMemorySettlementRollback(t *testing.T) {
	f := newAllianceFixture(t)
	l := f.listing(allianceZoneProfit)
	r := allianceData(t, f.request(f.buyer.Id, http.MethodPost, "/exchange", map[string]any{"listingId": allianceId(l.Id), "power": 8000}))
	id := parseAllianceID(asS(r["id"]))
	if _, _, err := f.h.confirmDeal(f.seller.Id, id); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Callback().Create().Before("gorm:create").Register("alliance_test_failure", func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "Order" {
			tx.AddError(errors.New("test release insertion failure"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.h.confirmDeal(f.buyer.Id, id); err == nil {
		t.Fatal("expected rollback")
	}
	if f.user(f.seller.Id).Power != 100000 || f.pendingCount() != 0 {
		t.Fatal("settlement was not rolled back")
	}
	var d model.AllianceDeal
	f.db.First(&d, id)
	if d.Status != "pending_buyer" {
		t.Fatal("failed settlement marked complete")
	}
}

func TestAllianceInMemoryListingPermissions(t *testing.T) {
	f := newAllianceFixture(t)
	body := func(zone string) map[string]any {
		return map[string]any{
			"zone": zone, "name": "Platform", "url": "https://example.com",
			"payPower": 8000, "productAmount": 700, "price": 288,
			"minPower": 1000, "maxPower": 200000,
		}
	}
	for _, zone := range []string{"exchange", "profit"} {
		mustOK(t, f.request(f.seller.Id, http.MethodPost, "/listings", body(zone)))
		mustFail(t, f.request(f.seller.Id, http.MethodPost, "/listings", body(zone)), "")
	}
	mustFail(t, f.request(f.buyer.Id, http.MethodPost, "/listings", body("private")), "")
	b := body("private")
	b["url"] = ""
	r := allianceData(t, f.request(f.seller.Id, http.MethodPost, "/listings", b))
	b["id"] = r["id"]
	b["price"] = 399
	mustOK(t, f.request(f.seller.Id, http.MethodPost, "/listings", b))
	mustFail(t, f.request(f.other.Id, http.MethodPost, "/listings", b), "")
	for _, path := range []string{"/listings", "/listings?zone=private"} {
		r := f.request(f.buyer.Id, http.MethodGet, path, nil)
		mustOK(t, r)
		for _, raw := range r["data"].([]any) {
			if raw.(map[string]any)["zone"] == "private" {
				t.Fatal("private product leaked")
			}
		}
	}
	for _, patch := range []map[string]any{{"name": ""}, {"name": strings.Repeat("a", 129)}, {"url": "javascript:alert(1)"}, {"payPower": -1}, {"productAmount": 0}} {
		b := body("exchange")
		for k, v := range patch {
			b[k] = v
		}
		mustFail(t, f.request(f.seller.Id, http.MethodPost, "/listings", b), "")
	}
}

func TestAllianceInMemoryChat(t *testing.T) {
	f := newAllianceFixture(t)
	l := f.listing(allianceZoneExchange)
	private := f.listing(allianceZonePrivate)
	body := func(lid uint, content string) map[string]any {
		return map[string]any{"listingId": allianceId(lid), "peerId": allianceId(f.seller.Id), "content": content}
	}
	mustOK(t, f.request(f.buyer.Id, http.MethodPost, "/messages", body(l.Id, " hello ")))
	mustOK(t, f.request(f.buyer.Id, http.MethodPost, "/messages", body(l.Id, strings.Repeat("中", 2000))))
	mustFail(t, f.request(f.buyer.Id, http.MethodPost, "/messages", body(l.Id, strings.Repeat("中", 2001))), "")
	mustFail(t, f.request(f.buyer.Id, http.MethodPost, "/messages", body(l.Id, "  ")), "")
	mustFail(t, f.request(f.buyer.Id, http.MethodPost, "/messages", body(private.Id, "secret")), "")
	path := fmt.Sprintf("/deals?action=messages&listingId=%d&peerId=%d", l.Id, f.buyer.Id)
	r := f.request(f.seller.Id, http.MethodGet, path, nil)
	mustOK(t, r)
	rows := r["data"].([]any)
	if len(rows) != 2 || rows[0].(map[string]any)["content"] != "hello" {
		t.Fatal("history not persisted or ordered")
	}
	mustFail(t, f.request(f.other.Id, http.MethodGet, path, nil), "")
	for i := 0; i < 201; i++ {
		if err := f.db.Create(&model.AllianceMessage{ListingId: l.Id, SenderId: f.seller.Id, ReceiverId: f.buyer.Id, Content: fmt.Sprintf("message %03d", i)}).Error; err != nil {
			t.Fatal(err)
		}
	}
	r = f.request(f.seller.Id, http.MethodGet, path, nil)
	mustOK(t, r)
	rows = r["data"].([]any)
	if len(rows) != 200 || rows[0].(map[string]any)["content"] != "message 001" {
		t.Fatal("latest history limit/order incorrect")
	}
}
