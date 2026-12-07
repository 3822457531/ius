package handler

import (
	"bytes"
	"chatplus/core/types"
	"chatplus/store/model"
	"chatplus/utils"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestAllianceListingLimits(t *testing.T) {
	// 与 HTTP 套件同一份默认档位；这里只校验阶梯边界，配置化路径见 TestAllianceTiersConfigurable。
	cfg := types.SystemConfig{}
	for _, tc := range []struct {
		invest                    float64
		exchange, profit, private int64
	}{
		{0, 0, 0, 0}, {999, 0, 0, 0}, {1000, 0, 0, 1}, {4999, 0, 0, 3}, {9999, 0, 0, 3},
		{10000, 0, 0, 10}, {49999, 0, 0, 10}, {50000, 1, 1, 20}, {99999, 1, 1, 20},
		{100000, 2, 2, 30},
	} {
		tier, ok := cfg.AllianceTierFor(tc.invest)
		var got [3]int64
		if ok {
			got = [3]int64{tier.AllianceQuota("exchange"), tier.AllianceQuota("profit"), tier.AllianceQuota("private")}
		}
		if got != [3]int64{tc.exchange, tc.profit, tc.private} {
			t.Errorf("invest %g: got %v, want %v", tc.invest, got, []int64{tc.exchange, tc.profit, tc.private})
		}
	}
}

func TestAllianceEscrowHTTP(t *testing.T) {
	base := strings.TrimRight(os.Getenv("ALLIANCE_API"), "/")
	if base == "" {
		t.Skip("set ALLIANCE_API to a running isolated test API with its test database")
	}
	config := os.Getenv("ALLIANCE_TEST_CONFIG")
	if config == "" {
		t.Fatal("ALLIANCE_TEST_CONFIG must point to the same isolated test database config as the API")
	}
	var cfg struct{ MysqlDns string }
	if _, err := toml.DecodeFile(config, &cfg); err != nil {
		t.Fatal(err)
	}
	db, err := gorm.Open(mysql.Open(cfg.MysqlDns), &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "chatgpt_", SingularTable: false}})
	if err != nil {
		t.Fatal(err)
	}
	// 远程库 chatgpt_users.username 实际为短字符串列，纳秒时间戳（19 位）会让
	// "__al_outsider" 拼出 32 字符而触发 Error 1406；取 10 位即可保证唯一性。
	tag := fmt.Sprintf("%d", time.Now().UnixNano()%10000000000)
	pass, salt := "AllianceTest9!", "altsalt1"
	var ids []uint
	defer func() {
		db.Unscoped().Where("sender_id IN ? OR receiver_id IN ?", ids, ids).Delete(&model.AllianceMessage{})
		db.Unscoped().Where("buyer_id IN ? OR seller_id IN ?", ids, ids).Delete(&model.AllianceDeal{})
		db.Unscoped().Where("owner_id IN ?", ids).Delete(&model.AllianceListing{})
		db.Unscoped().Where("user_id IN ?", ids).Delete(&model.Order{})
		db.Unscoped().Where("user_id IN ?", ids).Delete(&model.PowerLog{})
		db.Unscoped().Where("id IN ?", ids).Delete(&model.User{})
	}()
	user := func(name string, invest, power float64) (model.User, string) {
		t.Helper()
		u := model.User{Username: "__al_" + name + tag, Nickname: name, Password: utils.GenPassword(pass, salt), Salt: salt, Status: true, Power: power, IsJh: 1, AllowTrade: true, AllowQ2: true, AllowMint: true}
		if e := db.Create(&u).Error; e != nil {
			t.Fatal(e)
		}
		ids = append(ids, u.Id)
		if invest > 0 {
			if e := db.Create(&model.Order{UserId: u.Id, Username: u.Username, OrderNo: name + tag, Status: types.OrderZyz, Sales: invest, Power: invest * 5, NowPower: invest * 5, PayWay: "tg"}).Error; e != nil {
				t.Fatal(e)
			}
		}
		res := httpJSON(t, http.MethodPost, base+"/api/user/login", "", map[string]any{"username": u.Username, "password": pass})
		mustOK(t, res)
		return u, asS(res["data"])
	}
	seller, st := user("seller", 50000, 0)
	buyer, bt := user("buyer", 0, 100000)
	outsider, ot := user("outsider", 1000, 0)
	_, star1 := user("star1", 10000, 0)
	_, star3 := user("star3", 100000, 0)
	get := func(path, tok string) map[string]any { return httpJSON(t, http.MethodGet, base+path, tok, nil) }
	post := func(path, tok string, b any) map[string]any { return httpJSON(t, http.MethodPost, base+path, tok, b) }
	data := func(r map[string]any) map[string]any { t.Helper(); mustOK(t, r); return r["data"].(map[string]any) }
	balance := func(id uint) float64 {
		t.Helper()
		var u model.User
		if e := db.First(&u, id).Error; e != nil {
			t.Fatal(e)
		}
		return u.Power
	}
	equal := func(got, want float64) {
		t.Helper()
		if math.Abs(got-want) > .000001 {
			t.Fatalf("got %g, want %g", got, want)
		}
	}
	listing := func(tok, zone string) map[string]any {
		// 公域必须给区间：min>0 且 max>=min，否则上架被拒（与 CreateListing 校验一致）
		return post("/api/alliance/listings", tok, map[string]any{"zone": zone, "name": zone + tag, "url": "https://example.com/product", "payPower": 8000, "productAmount": 700, "profitPower": 2000, "minPower": 1000, "maxPower": 80000, "price": 150, "image": "/images/product.png"})
	}
	ex := data(listing(st, "exchange"))
	pf := data(listing(st, "profit"))
	mustFail(t, listing(st, "exchange"), "")
	mustFail(t, listing(ot, "private"), "")
	mustFail(t, listing(star1, "exchange"), "")
	pv := data(listing(st, "private"))
	for _, tok := range []string{bt, ot} {
		r := get("/api/alliance/listings?zone=private", tok)
		mustOK(t, r)
		for _, v := range r["data"].([]any) {
			if asS(v.(map[string]any)["id"]) == asS(pv["id"]) {
				t.Fatal("private product leaked")
			}
		}
	}
	for _, tc := range []struct {
		tok             string
		public, private float64
	}{{st, 1, 20}, {star1, 0, 10}, {star3, 3, 30}} {
		m := data(get("/api/alliance/me", tc.tok))
		equal(asF(m["publicLimit"]), tc.public)
		equal(asF(m["privateLimit"]), tc.private)
	}
	mustFail(t, post("/api/alliance/listings", ot, map[string]any{"id": ex["id"], "zone": "exchange", "name": "steal", "url": "https://example.com", "payPower": 8000, "productAmount": 700, "minPower": 1000, "maxPower": 80000}), "")
	for _, l := range []map[string]any{ex, pf} {
		lid := asS(l["id"])
		// 新一代下单契约：买家自己输入支付算力，服务端按上架比例折算积分
		mustFail(t, post("/api/alliance/exchange", st, map[string]any{"listingId": lid, "power": 8000}), "")
		mustFail(t, post("/api/alliance/exchange", bt, map[string]any{"listingId": lid, "zone": "private", "power": 8000}), "")
		beforeBuyer, beforeSeller := balance(buyer.Id), balance(seller.Id)
		var beforePending int64
		db.Model(&model.Order{}).Where("user_id IN ?", []uint{buyer.Id, seller.Id}).Count(&beforePending)
		d := data(post("/api/alliance/exchange", bt, map[string]any{"listingId": lid, "zone": l["zone"], "power": 8000}))
		if asS(d["status"]) != "pending_seller" {
			t.Fatal(d)
		}
		equal(balance(buyer.Id), beforeBuyer-8080)
		equal(balance(seller.Id), beforeSeller)
		var pending int64
		db.Model(&model.Order{}).Where("user_id IN ?", []uint{buyer.Id, seller.Id}).Count(&pending)
		if pending != beforePending {
			t.Fatal("pending granted before receipt")
		}
		confirm := "/api/alliance/private-deals/" + asS(d["id"]) + "/confirm"
		mustFail(t, post(confirm, bt, map[string]any{}), "")
		mustFail(t, post(confirm, ot, map[string]any{}), "")
		data(post(confirm, st, map[string]any{}))
		equal(balance(seller.Id), beforeSeller)
		data(post(confirm, bt, map[string]any{}))
		equal(balance(seller.Id), beforeSeller+8000)
		data(post(confirm, bt, map[string]any{}))
		equal(balance(seller.Id), beforeSeller+8000)
		db.Model(&model.Order{}).Where("user_id IN ?", []uint{buyer.Id, seller.Id}).Count(&pending)
		if asS(l["zone"]) == "exchange" {
			if pending != beforePending {
				t.Fatal("exchange generated pending")
			}
			var u model.User
			db.First(&u, buyer.Id)
			equal(u.Coin, buyer.Coin)
		} else {
			if pending != beforePending+2 {
				t.Fatal("profit must generate exactly two pending orders")
			}
			no := "AX" + asS(d["id"])
			var bp, sp model.Order
			if e := db.Where("order_no = ?", no+"C").First(&bp).Error; e != nil {
				t.Fatal(e)
			}
			if e := db.Where("order_no = ?", no+"M").First(&sp).Error; e != nil {
				t.Fatal(e)
			}
			equal(bp.Power, 10000)
			equal(sp.Power, 2000)
		}
	}
	// Pre-order chat is available, but only to its two participants.
	msg := map[string]any{"listingId": ex["id"], "peerId": fmt.Sprint(seller.Id), "content": "请问平台产品如何交付？"}
	mustOK(t, post("/api/alliance/private-deals", bt, msg))
	r := get("/api/alliance/private-deals?action=messages&listingId="+asS(ex["id"])+"&peerId="+fmt.Sprint(buyer.Id), st)
	mustOK(t, r)
	if len(r["data"].([]any)) != 1 {
		t.Fatal("chat message missing")
	}
	mustFail(t, get("/api/alliance/private-deals?action=messages&listingId="+asS(ex["id"])+"&peerId="+fmt.Sprint(buyer.Id), ot), "")
	mustFail(t, post("/api/alliance/private-deals", ot, map[string]any{"listingId": pv["id"], "peerId": fmt.Sprint(seller.Id), "content": "private"}), "")
	_ = outsider
}

func httpJSON(t *testing.T, method, url, token string, body any) map[string]any {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, e := json.Marshal(body)
		if e != nil {
			t.Fatal(e)
		}
		rdr = bytes.NewReader(b)
	}
	req, e := http.NewRequest(method, url, rdr)
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	res, e := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	raw, e := io.ReadAll(res.Body)
	if e != nil {
		t.Fatal(e)
	}
	var out map[string]any
	if e = json.Unmarshal(raw, &out); e != nil {
		t.Fatalf("invalid response: %s", raw)
	}
	return out
}
func mustOK(t *testing.T, r map[string]any) {
	t.Helper()
	if asF(r["code"]) != 0 {
		t.Fatalf("expected success: %#v", r)
	}
}
func mustFail(t *testing.T, r map[string]any, sub string) {
	t.Helper()
	if asF(r["code"]) == 0 {
		t.Fatalf("expected rejection: %#v", r)
	}
	if sub != "" && !strings.Contains(fmt.Sprint(r["message"]), sub) {
		t.Fatal(r)
	}
}
func asF(v any) float64 {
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
func asS(v any) string {
	if v == nil {
		return ""
	}
	if f, ok := v.(float64); ok {
		return fmt.Sprintf("%.0f", f)
	}
	return fmt.Sprint(v)
}
