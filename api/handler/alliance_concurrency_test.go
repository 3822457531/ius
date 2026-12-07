package handler

import (
	"bytes"
	"chatplus/core/types"
	"chatplus/store/model"
	"chatplus/utils"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// 联盟并发一致性验收。
//
// SQLite 不支持 SELECT ... FOR UPDATE，因此这里只跑真实运行中的 API + 真实 MySQL：
// 行锁、条件更新、事务隔离级别三者共同决定结果，任何一项换掉都不再是同一个结论。
// 环境门槛与 TestAllianceEscrowHTTP 一致，缺一即跳过，绝不退回本地库伪造结论。

const allianceConcurrency = 6

type liveWorld struct {
	t    *testing.T
	base string
	db   *gorm.DB
	tag  string
	ids  []uint
}

func newLiveWorld(t *testing.T) *liveWorld {
	t.Helper()
	base := strings.TrimRight(os.Getenv("ALLIANCE_API"), "/")
	if base == "" {
		t.Skip("set ALLIANCE_API to a running isolated test API with its test database")
	}
	cfgPath := os.Getenv("ALLIANCE_TEST_CONFIG")
	if cfgPath == "" {
		t.Fatal("ALLIANCE_TEST_CONFIG must point to the same isolated test database config as the API")
	}
	var cfg struct{ MysqlDns string }
	if _, err := toml.DecodeFile(cfgPath, &cfg); err != nil {
		t.Fatal(err)
	}
	db, err := gorm.Open(mysql.Open(cfg.MysqlDns), &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "chatgpt_", SingularTable: false}})
	if err != nil {
		t.Fatal(err)
	}
	// 远程库 username 是短字符串列：前缀 + 10 位时间戳保持在 32 字符内。
	w := &liveWorld{t: t, base: base, db: db, tag: fmt.Sprintf("%d", time.Now().UnixNano()%10000000000)}
	t.Cleanup(w.cleanup)
	return w
}

// cleanup 按 user_id 级联硬删测试数据；任何一步失败都报告出来，
// 因为这是共享的真实库，静默残留会污染下一次运行。
func (w *liveWorld) cleanup() {
	steps := []struct {
		name string
		fn   func() error
	}{
		{"messages", func() error {
			return w.db.Unscoped().Where("sender_id IN ? OR receiver_id IN ?", w.ids, w.ids).Delete(&model.AllianceMessage{}).Error
		}},
		{"deals", func() error {
			return w.db.Unscoped().Where("buyer_id IN ? OR seller_id IN ?", w.ids, w.ids).Delete(&model.AllianceDeal{}).Error
		}},
		{"listings", func() error {
			return w.db.Unscoped().Where("owner_id IN ?", w.ids).Delete(&model.AllianceListing{}).Error
		}},
		{"orders", func() error {
			return w.db.Unscoped().Where("user_id IN ?", w.ids).Delete(&model.Order{}).Error
		}},
		{"power_logs", func() error {
			return w.db.Unscoped().Where("user_id IN ?", w.ids).Delete(&model.PowerLog{}).Error
		}},
		{"invite_codes", func() error {
			return w.db.Unscoped().Where("user_id IN ?", w.ids).Delete(&model.InviteCode{}).Error
		}},
		{"users", func() error {
			return w.db.Unscoped().Where("id IN ?", w.ids).Delete(&model.User{}).Error
		}},
	}
	for _, s := range steps {
		if err := s.fn(); err != nil {
			w.t.Errorf("cleanup %s: %v", s.name, err)
		}
	}
}

const livePass = "AllianceTest9!"

// user 建号并登录；invest > 0 时补一条已激活订单，满足“报单人须已激活”的前置条件。
func (w *liveWorld) user(name string, invest, power float64) (model.User, string) {
	w.t.Helper()
	salt := "altsalt1"
	u := model.User{Username: "__al_" + name + w.tag, Nickname: name, Password: utils.GenPassword(livePass, salt), Salt: salt, Status: true, Power: power, IsJh: 1, AllowTrade: true, AllowQ2: true, AllowMint: true}
	if err := w.db.Create(&u).Error; err != nil {
		w.t.Fatal(err)
	}
	w.ids = append(w.ids, u.Id)
	if invest > 0 {
		o := model.Order{UserId: u.Id, Username: u.Username, OrderNo: name + w.tag, Status: types.OrderZyz, Sales: invest, Power: invest * 5, NowPower: invest * 5, PayWay: "tg"}
		if err := w.db.Create(&o).Error; err != nil {
			w.t.Fatal(err)
		}
	}
	r, err := w.call(http.MethodPost, "/api/user/login", "", map[string]any{"username": u.Username, "password": livePass})
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
	if asF(r["code"]) != 0 {
		w.t.Fatalf("login failed: %#v", r)
	}
	return u, asS(r["data"])
}

// call 与 httpJSON 同语义，但把失败作为值返回：可以在 goroutine 里安全调用。
func (w *liveWorld) call(method, path, token string, body any) (map[string]any, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, w.base+path, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	res, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("invalid response %q: %w", raw, err)
	}
	return out, nil
}

func (w *liveWorld) mustOK(r map[string]any, err error) map[string]any {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
	if asF(r["code"]) != 0 {
		w.t.Fatalf("expected success: %#v", r)
	}
	return r
}

func (w *liveWorld) data(r map[string]any, err error) map[string]any {
	w.t.Helper()
	return w.mustOK(r, err)["data"].(map[string]any)
}

// burst 让 n 个请求在同一时刻起跑，返回各自结果。
func (w *liveWorld) burst(n int, fn func(i int) (map[string]any, error)) []map[string]any {
	out := make([]map[string]any, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			r, err := fn(i)
			if err != nil {
				out[i] = map[string]any{"code": -1.0, "message": err.Error()}
				return
			}
			out[i] = r
		}(i)
	}
	close(start)
	wg.Wait()
	return out
}

// tally 返回成功数与失败原因，用于判断“只有 N 个请求真正落地”。
func tally(rs []map[string]any) (int, []string) {
	ok := 0
	var msgs []string
	for _, r := range rs {
		if asF(r["code"]) == 0 {
			ok++
			continue
		}
		msgs = append(msgs, fmt.Sprint(r["message"]))
	}
	return ok, msgs
}

func (w *liveWorld) listing(token, zone string, profitPower float64) string {
	w.t.Helper()
	d := w.data(w.call(http.MethodPost, "/api/alliance/listings", token, map[string]any{
		"zone": zone, "name": zone + "并发" + w.tag, "url": "https://example.com/product",
		"payPower": 8000, "productAmount": 700, "profitPower": profitPower, "price": 150,
		"minPower": 1000, "maxPower": 80000,
	}))
	return asS(d["id"])
}

func (w *liveWorld) power(id uint) float64 {
	w.t.Helper()
	var u model.User
	if err := w.db.First(&u, id).Error; err != nil {
		w.t.Fatal(err)
	}
	return u.Power
}

func (w *liveWorld) pool() float64 {
	var p model.PowerPool
	if err := w.db.Where("id = ?", 1).First(&p).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0
		}
		w.t.Fatal(err)
	}
	return p.TotalPower
}

func (w *liveWorld) orders(userIDs ...uint) int64 {
	var n int64
	w.db.Model(&model.Order{}).Where("user_id IN ?", userIDs).Count(&n)
	return n
}

func TestAllianceConcurrency(t *testing.T) {
	w := newLiveWorld(t)

	// 每个场景用独立账号：一个场景的余额/配额污染不影响另一个场景的结论。
	t.Run("上架名额只允许一个请求抢到", func(t *testing.T) {
		owner, tok := w.user("qs", 50000, 0) // 2 星：公域 1 个名额
		rs := w.burst(allianceConcurrency, func(i int) (map[string]any, error) {
			return w.call(http.MethodPost, "/api/alliance/listings", tok, map[string]any{
				"zone": "exchange", "name": fmt.Sprintf("quota-%d-%s", i, w.tag), "url": "https://example.com/p",
				"payPower": 8000, "productAmount": 700, "price": 150, "minPower": 1000, "maxPower": 80000,
			})
		})
		ok, msgs := tally(rs)
		if ok != 1 {
			t.Fatalf("并发 %d 次抢唯一名额，成功 %d 次（应为 1），失败原因：%v", allianceConcurrency, ok, msgs)
		}
		var n int64
		w.db.Model(&model.AllianceListing{}).Where("owner_id = ? AND zone = ? AND status = 1", owner.Id, "exchange").Count(&n)
		if n != 1 {
			t.Fatalf("库内公域商品 %d 个，应恰好 1 个", n)
		}
	})

	t.Run("余额只够一单时不能超发", func(t *testing.T) {
		seller, stok := w.user("es", 100000, 0)
		buyer, btok := w.user("eb", 0, 8080) // 恰好 8000 + 1% 服务费
		lid := w.listing(stok, "exchange", 0)
		rs := w.burst(allianceConcurrency, func(int) (map[string]any, error) {
			return w.call(http.MethodPost, "/api/alliance/exchange", btok, map[string]any{"listingId": lid, "zone": "exchange", "power": 8000})
		})
		ok, msgs := tally(rs)
		if ok != 1 {
			t.Fatalf("余额仅够一单，成功 %d 次（应为 1），失败原因：%v", ok, msgs)
		}
		if p := w.power(buyer.Id); p != 0 {
			t.Fatalf("买家余额 %g，应被扣到 0", p)
		}
		if n := w.orders(buyer.Id, seller.Id); n != 1 {
			t.Fatalf("订单数 %d，应恰好 1 条", n)
		}
	})

	t.Run("并发收单只结算一次", func(t *testing.T) {
		seller, stok := w.user("ds", 100000, 0)
		buyer, btok := w.user("db", 0, 100000)
		lid := w.listing(stok, "profit", 2000)
		deal := w.data(w.call(http.MethodPost, "/api/alliance/exchange", btok, map[string]any{"listingId": lid, "zone": "profit", "power": 8000}))
		confirm := "/api/alliance/private-deals/" + asS(deal["id"]) + "/confirm"
		w.mustOK(w.call(http.MethodPost, confirm, stok, map[string]any{}))

		sellerBefore, poolBefore, pendingBefore := w.power(seller.Id), w.pool(), w.orders(buyer.Id, seller.Id)
		rs := w.burst(allianceConcurrency, func(int) (map[string]any, error) {
			return w.call(http.MethodPost, confirm, btok, map[string]any{})
		})
		// 收单是幂等接口：后来者返回“订单已完成”也算成功，所以只能按副作用判定。
		var errs []string
		for _, r := range rs {
			if asF(r["code"]) != 0 && !strings.Contains(fmt.Sprint(r["message"]), "已完成") {
				errs = append(errs, fmt.Sprint(r["message"]))
			}
		}
		if len(errs) > 0 {
			t.Fatalf("并发收单出现非幂等失败：%v", errs)
		}
		if got := w.power(seller.Id) - sellerBefore; got != 8000 {
			t.Fatalf("商家到账 %g，应为 8000（重复放款说明未做行锁）", got)
		}
		if got := w.orders(buyer.Id, seller.Id) - pendingBefore; got != 2 {
			t.Fatalf("新增待释放单 %d 份，应为 2 份", got)
		}
		if got := w.pool() - poolBefore; got != 80 {
			t.Fatalf("回流池新增 %g，应为 80（重复入池）", got)
		}
	})

	t.Run("并发报单只扣一次", func(t *testing.T) {
		giver, gtok := w.user("gg", 1000, 2020) // 恰好 2000 + 1% 服务费
		receiver, _ := w.user("gr", 0, 0)
		// chatgpt_invite_codes.code 是 char(8)，只能用 8 位码。
		code := w.tag[2:]
		var occupied int64
		w.db.Model(&model.InviteCode{}).Where("code = ?", code).Count(&occupied)
		if occupied != 0 {
			t.Skipf("邀请码 %s 已被真实数据占用，换一次运行", code)
		}
		if err := w.db.Create(&model.InviteCode{UserId: receiver.Id, Code: code}).Error; err != nil {
			t.Fatal(err)
		}
		poolBefore, receiverBefore := w.pool(), w.orders(receiver.Id)
		rs := w.burst(allianceConcurrency, func(int) (map[string]any, error) {
			return w.call(http.MethodPost, "/api/payment/confirmJihuoGift", gtok, map[string]any{"code": code, "power": 2000, "password": livePass})
		})
		ok, msgs := tally(rs)
		if ok != 1 {
			t.Fatalf("余额仅够一次报单，成功 %d 次（应为 1），失败原因：%v", ok, msgs)
		}
		if p := w.power(giver.Id); p != 0 {
			t.Fatalf("赠送方余额 %g，应被扣到 0", p)
		}
		if got := w.orders(receiver.Id) - receiverBefore; got != 1 {
			t.Fatalf("收款人新增订单 %d 条，应为 1 条", got)
		}
		if got := w.pool() - poolBefore; got != 20 {
			t.Fatalf("回流池新增 %g，应为 20", got)
		}
	})
}
