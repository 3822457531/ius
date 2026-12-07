package handler

import (
	"chatplus/core"
	"chatplus/core/types"
	"chatplus/store/model"
	"chatplus/utils/resp"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	allianceZoneExchange = "exchange"
	allianceZoneProfit   = "profit"
	allianceZonePrivate  = "private"
	alliancePayWay       = "alliance"
	alliancePayWayTopup  = "alliance_topup"
)

type AllianceHandler struct{ BaseHandler }

func NewAllianceHandler(app *core.AppServer, db *gorm.DB) (*AllianceHandler, error) {
	if err := db.AutoMigrate(&model.AllianceListing{}, &model.AllianceDeal{}, &model.AllianceMessage{}); err != nil {
		return nil, err
	}
	return &AllianceHandler{BaseHandler: BaseHandler{App: app, DB: db}}, nil
}

func allianceFee(pay float64) float64 { return math.Round(pay*.01*1e6) / 1e6 }
func allianceId(id uint) string       { return strconv.FormatUint(uint64(id), 10) }
func parseAllianceID(s string) uint {
	n, _ := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
	return uint(n)
}
func newAllianceNo(prefix string) string { return fmt.Sprintf("%s%d", prefix, time.Now().UnixNano()) }

// allianceRound 统一两位小数：积分只在展示与结算口径上取两位，
// 避免 123×0.07 这类乘法在库和页面里出现 8.610000000000001。
func allianceRound(v float64) float64 { return math.Round(v*100) / 100 }

// allianceRatio 是「1 算力换多少积分」。公域两个区按上架的基准值折算，
// 私域走赠送报单、不参与兑换，比例无意义。
func allianceRatio(l model.AllianceListing) float64 {
	if l.Zone == allianceZonePrivate || l.PayPower <= 0 {
		return 0
	}
	return l.ProductAmount / l.PayPower
}

// allianceLimitReady 判断上架是否已配置可交易区间。
// 加列前上架的老商品 min/max 都是 0，此时必须由商家重新填写才能再次可兑。
func allianceLimitReady(l model.AllianceListing) bool {
	return l.MinPower > 0 && l.MaxPower >= l.MinPower
}

// allianceCheckPower 校验买家输入的支付算力是否落在商家设定的区间内。
// 返回的错误文案直接给用户看，所以要带具体数字。
func allianceCheckPower(l model.AllianceListing, power float64) error {
	if math.IsNaN(power) || math.IsInf(power, 0) || power <= 0 {
		return fmt.Errorf("请输入有效的兑换算力")
	}
	if !allianceLimitReady(l) {
		return fmt.Errorf("商家尚未设置兑换限额，暂时无法兑换")
	}
	if power < l.MinPower {
		return fmt.Errorf("本商品最低兑换 %g 算力", l.MinPower)
	}
	if power > l.MaxPower {
		return fmt.Errorf("本商品最高兑换 %g 算力", l.MaxPower)
	}
	if l.PayPower <= 0 || l.ProductAmount <= 0 {
		return fmt.Errorf("请商家先设置兑换比例")
	}
	return nil
}

// allianceTier 取当前生效档位；App.SysConfig 可能尚未注入（如单测），
// 此时回落到默认档位，保证行为与老版本一致。
func (h *AllianceHandler) allianceTier(invest float64) (types.AllianceTier, bool) {
	cfg := types.SystemConfig{}
	if h.App != nil && h.App.SysConfig != nil {
		cfg = *h.App.SysConfig
	}
	return cfg.AllianceTierFor(invest)
}

// allianceQuota 返回某分区当前可上架数量。0 表示无权限。
func (h *AllianceHandler) allianceQuota(invest float64, zone string) int64 {
	tier, ok := h.allianceTier(invest)
	if !ok {
		return 0
	}
	return tier.AllianceQuota(zone)
}

func (h *AllianceHandler) maxInvestAndReinvest(tx *gorm.DB, id uint) (float64, float64, bool, error) {
	var a struct {
		MaxSales float64
		Total    float64
		Cnt      int64
	}
	err := tx.Model(&model.Order{}).
		Select("COALESCE(MAX(sales),0) AS max_sales, COALESCE(SUM(sales),0) AS total, COUNT(*) AS cnt").
		Where("user_id = ? AND status = ? AND (pay_way IS NULL OR pay_way NOT IN ?)", id, int(types.OrderZyz), []string{alliancePayWay, alliancePayWayTopup}).Scan(&a).Error
	return a.MaxSales, a.Total, a.Cnt > 0, err
}

// 上架/订单的字段映射只保留一份：小程序端与后台管理端共用，
// 避免两边各写一套后在字段名或类型上漂移。
func AllianceListingVO(r model.AllianceListing) gin.H {
	// ratio / limitReady 让前端不必自己算比例，也避免「老商品能不能兑」有两套判断。
	return gin.H{"id": allianceId(r.Id), "ownerId": allianceId(r.OwnerId), "zone": r.Zone, "name": r.Name, "product": r.Product, "price": r.Price, "url": r.URL, "phone": r.Phone, "image": r.Image, "payPower": r.PayPower, "productAmount": r.ProductAmount, "minPower": r.MinPower, "maxPower": r.MaxPower, "ratio": allianceRatio(r), "limitReady": allianceLimitReady(r), "profitPower": r.ProfitPower, "status": r.Status, "createdAt": r.CreatedAt.UnixMilli()}
}
func AllianceDealVO(r model.AllianceDeal) gin.H {
	return gin.H{"id": allianceId(r.Id), "listingId": allianceId(r.ListingId), "zone": r.Zone, "buyerId": allianceId(r.BuyerId), "sellerId": allianceId(r.SellerId), "status": r.Status, "buyerConfirmed": r.BuyerConfirmed, "sellerConfirmed": r.SellerConfirmed, "payPower": r.PayPower, "feePower": r.FeePower, "productAmount": r.ProductAmount, "customerPending": r.CustomerPending, "merchantPending": r.MerchantPending, "remark": r.Remark, "createdAt": r.CreatedAt.UnixMilli(), "doneAt": r.DoneAt}
}

func (h *AllianceHandler) Me(c *gin.Context) {
	u, e := h.GetLoginUser(c)
	if e != nil {
		resp.NotAuth(c)
		return
	}
	max, total, re, e := h.maxInvestAndReinvest(h.DB, u.Id)
	if e != nil {
		resp.ERROR(c, e.Error())
		return
	}
	counts := map[string]int64{}
	for _, z := range []string{"exchange", "profit", "private"} {
		var n int64
		if e = h.DB.Model(&model.AllianceListing{}).Where("owner_id = ? AND status = 1 AND zone = ?", u.Id, z).Count(&n).Error; e != nil {
			resp.ERROR(c, e.Error())
			return
		}
		counts[z] = n
	}
	tier, hasTier := h.allianceTier(max)
	limits := gin.H{
		"exchangeLimit": tier.AllianceQuota(allianceZoneExchange),
		"profitLimit":   tier.AllianceQuota(allianceZoneProfit),
		"privateLimit":  tier.AllianceQuota(allianceZonePrivate),
	}
	if !hasTier {
		limits["exchangeLimit"], limits["profitLimit"], limits["privateLimit"] = int64(0), int64(0), int64(0)
	}
	// tier 供「我的」页等级徽章直接使用，避免前端再写一套门槛判断。
	tierVO := gin.H{"key": "", "label": "", "minInvest": 0}
	if hasTier {
		tierVO = gin.H{"key": tier.Key, "label": tier.Label, "minInvest": tier.MinInvest}
	}
	resp.SUCCESS(c, gin.H{
		"userId": allianceId(u.Id), "maxInvestOrder": max, "totalInvested": total, "hasReinvest": re,
		"exchangeListed": counts["exchange"], "profitListed": counts["profit"], "privateListed": counts["private"],
		"exchangeLimit": limits["exchangeLimit"], "profitLimit": limits["profitLimit"], "privateLimit": limits["privateLimit"],
		"tier": tierVO, "tiers": h.allianceTiersVO(),
	})
}

// allianceTiersVO 下发完整档位表，供前端展示「等级权益」与后台回显。
func (h *AllianceHandler) allianceTiersVO() []gin.H {
	out := []gin.H{}
	for _, t := range h.allianceTiers() {
		out = append(out, gin.H{"key": t.Key, "label": t.Label, "minInvest": t.MinInvest, "private": t.Private, "exchange": t.Exchange, "profit": t.Profit})
	}
	return out
}

func (h *AllianceHandler) allianceTiers() []types.AllianceTier {
	if h.App != nil && h.App.SysConfig != nil {
		return h.App.SysConfig.AllianceTiersOrDefault()
	}
	return types.DefaultAllianceTiers()
}

// Listings 只暴露在售公域商品；自己名下的商品（含已下架、含私域）始终可见，
// 否则商家下架后无法在页面里重新上架。
// 公域商品还要求已配置兑换区间：加列前上架的老商品对买家不可见，
// 但所有者仍能看到，方便他点编辑补上限额再上架。
func (h *AllianceHandler) Listings(c *gin.Context) {
	u, e := h.GetLoginUser(c)
	if e != nil {
		resp.NotAuth(c)
		return
	}
	q := h.DB.Where(
		"(status = 1 AND min_power > 0 AND max_power >= min_power AND (zone <> ? OR owner_id = ?)) OR owner_id = ?",
		allianceZonePrivate, u.Id, u.Id)
	if z := c.Query("zone"); z != "" {
		q = q.Where("zone = ?", z)
	}
	var rows []model.AllianceListing
	if e = q.Order("id DESC").Limit(200).Find(&rows).Error; e != nil {
		resp.ERROR(c, e.Error())
		return
	}
	out := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		out = append(out, AllianceListingVO(r))
	}
	resp.SUCCESS(c, out)
}

// CreateListing accepts id to edit an owned listing; quotas are serialized by owner.
func (h *AllianceHandler) CreateListing(c *gin.Context) {
	u, e := h.GetLoginUser(c)
	if e != nil {
		resp.NotAuth(c)
		return
	}
	var b struct {
		Id            string  `json:"id"`
		Zone          string  `json:"zone"`
		Name          string  `json:"name"`
		URL           string  `json:"url"`
		Phone         string  `json:"phone"`
		Image         string  `json:"image"`
		Price         float64 `json:"price"`
		PayPower      float64 `json:"payPower"`
		ProductAmount float64 `json:"productAmount"`
		MinPower      float64 `json:"minPower"`
		MaxPower      float64 `json:"maxPower"`
		ProfitPower   float64 `json:"profitPower"`
	}
	if c.ShouldBindJSON(&b) != nil {
		resp.ERROR(c, types.InvalidArgs)
		return
	}
	b.Name = strings.TrimSpace(b.Name)
	if b.Name == "" || len([]rune(b.Name)) > 128 || (b.Zone != "exchange" && b.Zone != "profit" && b.Zone != "private") {
		resp.ERROR(c, "请填写名称和有效分区")
		return
	}
	finite := func(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 1e12 }
	if !finite(b.Price) || !finite(b.PayPower) || !finite(b.ProductAmount) || !finite(b.MinPower) || !finite(b.MaxPower) || !finite(b.ProfitPower) {
		resp.ERROR(c, "金额无效")
		return
	}
	if b.Zone != "private" {
		p, err := url.Parse(b.URL)
		if err != nil || p.Host == "" || (p.Scheme != "https" && p.Scheme != "http") || b.PayPower <= 0 || b.ProductAmount <= 0 {
			resp.ERROR(c, "请填写有效平台链接、支付算力和兑换数量")
			return
		}
		// 公域必须给出可交易区间；min=0 会让商品变成「看得见但兑不了」，所以直接拒绝保存。
		if b.MinPower <= 0 || b.MaxPower < b.MinPower {
			resp.ERROR(c, "请填写兑换限额：最低必须大于 0，且不高于最高限额")
			return
		}
	} else {
		// 私域不参与兑换，区间无意义，强制归零避免脏值影响列表展示。
		b.MinPower, b.MaxPower = 0, 0
	}
	if b.Zone != "profit" {
		b.ProfitPower = 0
	}
	var row model.AllianceListing
	e = h.DB.Transaction(func(tx *gorm.DB) error {
		var owner model.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&owner, u.Id).Error; err != nil {
			return err
		}
		if b.Id != "" {
			if err := tx.First(&row, parseAllianceID(b.Id)).Error; err != nil {
				return fmt.Errorf("商品不存在")
			}
			if row.OwnerId != u.Id || row.Zone != b.Zone {
				return fmt.Errorf("无权编辑商品或更换分区")
			}
		} else {
			max, _, _, err := h.maxInvestAndReinvest(tx, u.Id)
			if err != nil {
				return err
			}
			limit := h.allianceQuota(max, b.Zone)
			var count int64
			if err = tx.Model(&model.AllianceListing{}).Where("owner_id = ? AND zone = ? AND status = 1", u.Id, b.Zone).Count(&count).Error; err != nil {
				return err
			}
			if limit == 0 || count >= limit {
				return fmt.Errorf("当前等级无上架权限或该区域名额已满")
			}
			row.OwnerId = u.Id
			row.Zone = b.Zone
			row.Status = 1
		}
		row.Name = b.Name
		row.Product = b.Name
		row.URL = b.URL
		row.Phone = b.Phone
		row.Image = b.Image
		row.Price = b.Price
		row.PayPower = b.PayPower
		row.ProductAmount = b.ProductAmount
		row.MinPower = b.MinPower
		row.MaxPower = b.MaxPower
		row.ProfitPower = b.ProfitPower
		return tx.Save(&row).Error
	})
	if e != nil {
		resp.ERROR(c, e.Error())
		return
	}
	resp.SUCCESS(c, AllianceListingVO(row))
}

// setListingStatus 是下架/重新上架的唯一入口：仅所有者可操作；
// 重新上架必须重新核销该分区名额（下架只是让位，不是免检）。
func (h *AllianceHandler) setListingStatus(uid, id uint, status int) (gin.H, error) {
	var row model.AllianceListing
	var pending int64
	err := h.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&row, id).Error; err != nil {
			return fmt.Errorf("商品不存在")
		}
		if row.OwnerId != uid {
			return fmt.Errorf("只能操作自己上架的商品")
		}
		if row.Status != status {
			if status == 1 {
				// 老商品（加列前上架）没有区间，必须先编辑补上，否则上架后买家也兑不了。
				if row.Zone != allianceZonePrivate && !allianceLimitReady(row) {
					return fmt.Errorf("请先设置兑换限额（最高不低于最低，且最低大于 0）再上架")
				}
				max, _, _, err := h.maxInvestAndReinvest(tx, uid)
				if err != nil {
					return err
				}
				limit := h.allianceQuota(max, row.Zone)
				var count int64
				if err = tx.Model(&model.AllianceListing{}).Where("owner_id = ? AND zone = ? AND status = 1", uid, row.Zone).Count(&count).Error; err != nil {
					return err
				}
				if limit == 0 || count >= limit {
					return fmt.Errorf("当前等级无上架权限或该区域名额已满")
				}
			}
			row.Status = status
			if err := tx.Save(&row).Error; err != nil {
				return err
			}
		}
		// 进行中的托管订单不因下架而中断，把笔数回给前端做风险提示。
		return tx.Model(&model.AllianceDeal{}).Where("listing_id = ? AND status IN ?", id, []string{"pending_seller", "pending_buyer"}).Count(&pending).Error
	})
	if err != nil {
		return nil, err
	}
	out := AllianceListingVO(row)
	out["pendingDeals"] = pending
	return out, nil
}

func (h *AllianceHandler) changeListingStatus(c *gin.Context, status int) {
	u, e := h.GetLoginUser(c)
	if e != nil {
		resp.NotAuth(c)
		return
	}
	var b struct {
		Id string `json:"id"`
	}
	if c.ShouldBindJSON(&b) != nil || parseAllianceID(b.Id) == 0 {
		resp.ERROR(c, types.InvalidArgs)
		return
	}
	out, e := h.setListingStatus(u.Id, parseAllianceID(b.Id), status)
	if e != nil {
		resp.ERROR(c, e.Error())
		return
	}
	resp.SUCCESS(c, out)
}

// OfflineListing 下架：停止新兑换，已托管的订单继续由订单页推进。
func (h *AllianceHandler) OfflineListing(c *gin.Context) { h.changeListingStatus(c, 0) }

// OnlineListing 重新上架。
func (h *AllianceHandler) OnlineListing(c *gin.Context) { h.changeListingStatus(c, 1) }

func (h *AllianceHandler) addPowerLog(tx *gorm.DB, u model.User, typ types.PowerType, amount float64, mark types.PowerMark, name, remark, no string) error {
	return tx.Create(&model.PowerLog{UserId: u.Id, Username: u.Username, Type: typ, Amount: amount, Balance: u.Power, Mark: mark, Model: name, Remark: remark, OrderNo: no, CreatedAt: time.Now()}).Error
}
func (h *AllianceHandler) feeToPool(tx *gorm.DB, amount float64) error {
	var p model.PowerPool
	if e := tx.Where("id = ?", 1).FirstOrCreate(&p, model.PowerPool{BaseModel: model.BaseModel{Id: 1}}).Error; e != nil {
		return e
	}
	return tx.Model(&model.PowerPool{}).Where("id = ?", 1).UpdateColumn("total_power", gorm.Expr("total_power + ?", amount)).Error
}
func (h *AllianceHandler) grantPendingOrder(tx *gorm.DB, u model.User, sales, power float64, way, subject, no string) error {
	if power <= 0 {
		return nil
	}
	return tx.Create(&model.Order{UserId: u.Id, Username: u.Username, OrderNo: no, Subject: subject, Amount: 1, Status: types.OrderZyz, PayWay: way, Power: power, NowPower: power, Sales: sales}).Error
}

func (h *AllianceHandler) Exchange(c *gin.Context) {
	u, e := h.GetLoginUser(c)
	if e != nil {
		resp.NotAuth(c)
		return
	}
	var b struct {
		ListingId string  `json:"listingId"`
		Zone      string  `json:"zone"`
		Power     float64 `json:"power"` // 买家输入的本单支付算力，不再是上架时的固定值
	}
	if c.ShouldBindJSON(&b) != nil {
		resp.ERROR(c, types.InvalidArgs)
		return
	}
	var d model.AllianceDeal
	e = h.DB.Transaction(func(tx *gorm.DB) error {
		var l model.AllianceListing
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&l, parseAllianceID(b.ListingId)).Error; err != nil {
			return fmt.Errorf("上架不存在")
		}
		if l.Status != 1 || (l.Zone != "exchange" && l.Zone != "profit") || (b.Zone != "" && b.Zone != l.Zone) {
			return fmt.Errorf("无效分区或商品已下架")
		}
		if l.OwnerId == u.Id {
			return fmt.Errorf("不能兑换自己的上架")
		}
		// 区间校验与扣款都在同一事务里：商家刚改过限额时以库里最新值为准。
		if err := allianceCheckPower(l, b.Power); err != nil {
			return err
		}
		// 按比例折算本单积分，两位小数；比例由商家填的「支付算力:兑换积分」决定。
		amount := allianceRound(b.Power * allianceRatio(l))
		fee := allianceFee(b.Power)
		need := b.Power + fee
		res := tx.Model(&model.User{}).Where("id = ? AND power >= ?", u.Id, need).UpdateColumn("power", gorm.Expr("power - ?", need))
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return fmt.Errorf("可用算力不足，需要 %g", need)
		}
		var buyer model.User
		if err := tx.First(&buyer, u.Id).Error; err != nil {
			return err
		}
		d = model.AllianceDeal{ListingId: l.Id, Zone: l.Zone, BuyerId: u.Id, SellerId: l.OwnerId, Status: "pending_seller", PayPower: b.Power, FeePower: fee, ProductAmount: amount, Remark: fmt.Sprintf("%s：%g算力兑换%g积分", l.Name, b.Power, amount)}
		// 让利额是商家设定的固定值，不随本单兑换多少缩放（否则小额单几乎不产生待释放）。
		if l.Zone == "profit" {
			d.CustomerPending = l.ProfitPower * 5
			d.MerchantPending = l.ProfitPower
		}
		if err := tx.Create(&d).Error; err != nil {
			return err
		}
		return h.addPowerLog(tx, buyer, types.PowerDh, need, types.PowerSub, "联盟托管支付", fmt.Sprintf("平台托管 %g，买家服务费 %g；订单 %d", b.Power, fee, d.Id), fmt.Sprintf("AX%d", d.Id))
	})
	if e != nil {
		resp.ERROR(c, e.Error())
		return
	}
	out := AllianceDealVO(d)
	out["message"] = "支付成功，算力由平台托管，等待商家发单"
	resp.SUCCESS(c, out)
}

// Existing routes now serve public orders and listing-scoped C2C conversations.
func (h *AllianceHandler) PrivateDeals(c *gin.Context) {
	u, e := h.GetLoginUser(c)
	if e != nil {
		resp.NotAuth(c)
		return
	}
	if c.Query("action") == "messages" {
		h.messages(c, u)
		return
	}
	if c.Query("action") == "conversations" {
		if e = h.conversations(c, u); e != nil {
			resp.ERROR(c, e.Error())
		}
		return
	}
	var rows []model.AllianceDeal
	if e = h.DB.Where("zone IN ? AND (buyer_id = ? OR seller_id = ?)", []string{"exchange", "profit"}, u.Id, u.Id).Order("id DESC").Limit(200).Find(&rows).Error; e != nil {
		resp.ERROR(c, e.Error())
		return
	}
	out := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		out = append(out, AllianceDealVO(r))
	}
	resp.SUCCESS(c, out)
}
func (h *AllianceHandler) StartPrivateDeal(c *gin.Context) {
	u, e := h.GetLoginUser(c)
	if e != nil {
		resp.NotAuth(c)
		return
	}
	h.sendMessage(c, u)
}
func (h *AllianceHandler) SellerAck(c *gin.Context) {
	resp.ERROR(c, "请在订单中点击已发单；私域报单请使用赠送接口")
}

// allianceThread 是一条会话的键：(商品, 对方)。类型提到包级，是因为
// 「商品名/商家名」和「未读数」两批补充数据都要按同一份键对齐。
type allianceThread struct {
	listing, peer uint
	content       string
}

// conversations 返回「我参与的会话」按 (商品, 对方) 去重后的最近一条。
// listingId 可选：商家在某件商品下可能同时接待多个买家，按商品过滤后就是该商品的咨询列表；
// 买家侧过滤后只剩卖家一条。两端共用同一份数据，形态由「我在这次会话里的角色」决定。
func (h *AllianceHandler) conversations(c *gin.Context, u model.User) error {
	q := h.DB.Where("sender_id = ? OR receiver_id = ?", u.Id, u.Id)
	if lid := parseAllianceID(c.Query("listingId")); lid > 0 {
		q = q.Where("listing_id = ?", lid)
	}
	var rows []model.AllianceMessage
	if err := q.Order("id DESC").Limit(500).Find(&rows).Error; err != nil {
		return err
	}

	seen := map[string]bool{}
	threads := make([]allianceThread, 0, len(rows))
	peers := make([]uint, 0, len(rows))
	listingIds := make([]uint, 0, len(rows))
	for _, r := range rows {
		peer := r.SenderId
		if peer == u.Id {
			peer = r.ReceiverId
		}
		key := fmt.Sprintf("%d:%d", r.ListingId, peer)
		if seen[key] {
			continue
		}
		seen[key] = true
		peers = append(peers, peer)
		listingIds = append(listingIds, r.ListingId)
		threads = append(threads, allianceThread{r.ListingId, peer, r.Content})
	}

	listings := h.listingBriefs(listingIds)
	owners := make([]uint, 0, len(listings))
	for _, l := range listings {
		owners = append(owners, l.OwnerId)
	}
	names := h.usernames(append(owners, peers...))
	unread := h.unreadCounts(u.Id)
	out := make([]gin.H, 0, len(threads))
	for _, t := range threads {
		l := listings[t.listing]
		// peerName 是 username（不是昵称）；ownerName 让买家侧标题能写出「商家 · 商品」。
		out = append(out, gin.H{
			"listingId": allianceId(t.listing), "listingName": l.Name,
			"ownerId": allianceId(l.OwnerId), "ownerName": names[l.OwnerId],
			"peerId": allianceId(t.peer), "peerName": names[t.peer],
			"content": t.content, "unread": unread[fmt.Sprintf("%d:%d", t.listing, t.peer)],
		})
	}
	resp.SUCCESS(c, out)
	return nil
}

// listingBriefs 批量取会话涉及的商品名与商家 id，避免每条会话单查一次。
func (h *AllianceHandler) listingBriefs(ids []uint) map[uint]model.AllianceListing {
	out := map[uint]model.AllianceListing{}
	uniq := make([]uint, 0, len(ids))
	seen := map[uint]bool{}
	for _, id := range ids {
		if id > 0 && !seen[id] {
			seen[id] = true
			uniq = append(uniq, id)
		}
	}
	if len(uniq) == 0 {
		return out
	}
	var rows []model.AllianceListing
	if err := h.DB.Select("id", "owner_id", "name").Where("id IN ?", uniq).Find(&rows).Error; err != nil {
		return out
	}
	for _, r := range rows {
		out[r.Id] = r
	}
	return out
}

// unreadCounts 统计「发给我的未读」，键是 (商品, 发送方)。
// 用一条分组 SQL 而不是逐会话 COUNT，会话多的时候不会退化成 N+1。
func (h *AllianceHandler) unreadCounts(uid uint) map[string]int64 {
	out := map[string]int64{}
	var rows []struct {
		ListingId uint
		SenderId  uint
		N         int64
	}
	if err := h.DB.Model(&model.AllianceMessage{}).
		Select("listing_id, sender_id, COUNT(*) AS n").
		Where("receiver_id = ? AND read_at = 0", uid).
		Group("listing_id, sender_id").Scan(&rows).Error; err != nil {
		return out
	}
	for _, r := range rows {
		out[fmt.Sprintf("%d:%d", r.ListingId, r.SenderId)] = r.N
	}
	return out
}

// usernames 批量取 username（登录名），昵称为空时才用它兜底。
// 聊天里必须显示账号名：昵称人人可改、可重复，客服与商家据此对不上人。
func (h *AllianceHandler) usernames(ids []uint) map[uint]string {
	out := map[uint]string{}
	uniq := make([]uint, 0, len(ids))
	seen := map[uint]bool{}
	for _, id := range ids {
		if id > 0 && !seen[id] {
			seen[id] = true
			uniq = append(uniq, id)
		}
	}
	if len(uniq) == 0 {
		return out
	}
	var users []model.User
	if err := h.DB.Select("id", "username", "nickname").Where("id IN ?", uniq).Find(&users).Error; err != nil {
		return out
	}
	for _, u := range users {
		name := strings.TrimSpace(u.Username)
		if name == "" {
			name = strings.TrimSpace(u.Nickname)
		}
		out[u.Id] = name
	}
	return out
}
func (h *AllianceHandler) ConfirmPrivateDeal(c *gin.Context) {
	u, e := h.GetLoginUser(c)
	if e != nil {
		resp.NotAuth(c)
		return
	}
	out, msg, e := h.confirmDeal(u.Id, parseAllianceID(c.Param("id")))
	if e != nil {
		resp.ERROR(c, e.Error())
		return
	}
	resp.SUCCESS(c, gin.H{"deal": out, "message": msg})
}

func (h *AllianceHandler) CancelPrivateDeal(c *gin.Context) {
	u, e := h.GetLoginUser(c)
	if e != nil {
		resp.NotAuth(c)
		return
	}
	out, msg, e := CancelAllianceDeal(h.DB, parseAllianceID(c.Param("id")), u.Id)
	if e != nil {
		resp.ERROR(c, e.Error())
		return
	}
	resp.SUCCESS(c, gin.H{"deal": out, "message": msg})
}
func (h *AllianceHandler) confirmDeal(uid, id uint) (gin.H, string, error) {
	var result gin.H
	msg := ""
	err := h.DB.Transaction(func(tx *gorm.DB) error {
		var d model.AllianceDeal
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&d, id).Error; e != nil {
			return fmt.Errorf("订单不存在")
		}
		if uid != d.BuyerId && uid != d.SellerId {
			return fmt.Errorf("无权操作订单")
		}
		if d.Zone != "exchange" && d.Zone != "profit" {
			return fmt.Errorf("私域报单请使用赠送接口")
		}
		if d.Status == "done" {
			result = AllianceDealVO(d)
			msg = "订单已完成"
			return nil
		}
		if uid == d.SellerId {
			if d.Status != "pending_seller" {
				return fmt.Errorf("当前订单不能发单")
			}
			d.SellerConfirmed = true
			d.Status = "pending_buyer"
			msg = "已发单，等待买家收单"
		} else {
			if d.Status != "pending_buyer" || !d.SellerConfirmed {
				return fmt.Errorf("请等待商家发单后再确认收单")
			}
			var seller, buyer model.User
			if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&seller, d.SellerId).Error; e != nil {
				return e
			}
			if e := tx.First(&buyer, d.BuyerId).Error; e != nil {
				return e
			}
			if e := tx.Model(&seller).UpdateColumn("power", gorm.Expr("power + ?", d.PayPower)).Error; e != nil {
				return e
			}
			seller.Power += d.PayPower
			no := fmt.Sprintf("AX%d", d.Id)
			if e := h.addPowerLog(tx, seller, types.PowerSk, d.PayPower, types.PowerAdd, "联盟托管结算", "买家已收单，平台放款", no); e != nil {
				return e
			}
			if e := h.feeToPool(tx, d.FeePower); e != nil {
				return e
			}
			if d.Zone == "profit" {
				// Static release uses sales as its daily calculation base. Both
				// grants are excluded from performance and listing qualification.
				if e := h.grantPendingOrder(tx, buyer, d.MerchantPending, d.CustomerPending, alliancePayWayTopup, "联盟让利：买家让利额×5待释放", no+"C"); e != nil {
					return e
				}
				if e := h.grantPendingOrder(tx, seller, d.MerchantPending, d.MerchantPending, alliancePayWayTopup, "联盟让利：商家让利额待释放", no+"M"); e != nil {
					return e
				}
			}
			d.BuyerConfirmed = true
			d.Status = "done"
			d.DoneAt = time.Now().UnixMilli()
			msg = "已收单，平台已向商家结算"
		}
		if e := tx.Save(&d).Error; e != nil {
			return e
		}
		result = AllianceDealVO(d)
		return nil
	})
	return result, msg, err
}

// CancelAllianceDeal 退回买家已付的托管算力和服务费。
// actor 为买家本人；传 0 表示后台代操作。商家不能取消。
// 只有已付款且商家尚未发单（pending_seller）可以取消。
func CancelAllianceDeal(db *gorm.DB, id, actor uint) (gin.H, string, error) {
	var result gin.H
	msg := ""
	err := db.Transaction(func(tx *gorm.DB) error {
		var d model.AllianceDeal
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&d, id).Error; e != nil {
			return fmt.Errorf("订单不存在")
		}
		if actor != 0 {
			if actor == d.SellerId {
				return fmt.Errorf("商家不能取消订单")
			}
			if actor != d.BuyerId {
				return fmt.Errorf("无权操作订单")
			}
		}
		if d.Zone != "exchange" && d.Zone != "profit" {
			return fmt.Errorf("该订单不能取消")
		}
		if d.Status == "cancelled" {
			result = AllianceDealVO(d)
			msg = "订单已取消"
			return nil
		}
		if d.Status == "done" || d.BuyerConfirmed {
			return fmt.Errorf("订单已完成，不能取消")
		}
		if d.Status != "pending_seller" || d.SellerConfirmed {
			return fmt.Errorf("商家已发单，不能取消订单")
		}
		var buyer model.User
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&buyer, d.BuyerId).Error; e != nil {
			return e
		}
		refund := d.PayPower + d.FeePower
		if e := tx.Model(&buyer).UpdateColumn("power", gorm.Expr("power + ?", refund)).Error; e != nil {
			return e
		}
		buyer.Power += refund
		no := fmt.Sprintf("AX%d", d.Id)
		if e := tx.Create(&model.PowerLog{
			UserId: buyer.Id, Username: buyer.Username, Type: types.PowerRefund, Amount: refund,
			Balance: buyer.Power, Mark: types.PowerAdd, Model: "联盟订单取消",
			Remark: fmt.Sprintf("退回托管算力 %g 与服务费 %g", d.PayPower, d.FeePower), OrderNo: no, CreatedAt: time.Now(),
		}).Error; e != nil {
			return e
		}
		d.Status = "cancelled"
		d.DoneAt = time.Now().UnixMilli()
		if e := tx.Save(&d).Error; e != nil {
			return e
		}
		result = AllianceDealVO(d)
		msg = "已取消，托管算力和服务费已退回"
		return nil
	})
	return result, msg, err
}

func (h *AllianceHandler) chatScope(uid, lid, peer uint) error {
	var l model.AllianceListing
	if e := h.DB.First(&l, lid).Error; e != nil {
		return fmt.Errorf("商品不存在")
	}
	if l.Zone == "private" || peer == 0 || peer == uid {
		return fmt.Errorf("无效会话")
	}
	if l.OwnerId != uid && l.OwnerId != peer {
		return fmt.Errorf("无权访问会话")
	}
	var n int64
	if e := h.DB.Model(&model.User{}).Where("id = ?", peer).Count(&n).Error; e != nil {
		return e
	}
	if n == 0 {
		return fmt.Errorf("对方不存在")
	}
	return nil
}
func (h *AllianceHandler) messages(c *gin.Context, u model.User) {
	lid, peer := parseAllianceID(c.Query("listingId")), parseAllianceID(c.Query("peerId"))
	if e := h.chatScope(u.Id, lid, peer); e != nil {
		resp.ERROR(c, e.Error())
		return
	}
	var rows []model.AllianceMessage
	if e := h.DB.Where("listing_id = ? AND ((sender_id = ? AND receiver_id = ?) OR (sender_id = ? AND receiver_id = ?))", lid, u.Id, peer, peer, u.Id).Order("id DESC").Limit(200).Find(&rows).Error; e != nil {
		resp.ERROR(c, e.Error())
		return
	}
	// 读取即已读：只清「对方发给我」的未读，自己发的对我不算未读。
	// 放在读之后，保证这次返回的列表里未读消息仍然可见（前端靠它决定是否还在闪）。
	if e := h.DB.Model(&model.AllianceMessage{}).
		Where("listing_id = ? AND sender_id = ? AND receiver_id = ? AND read_at = 0", lid, peer, u.Id).
		Update("read_at", time.Now().UnixMilli()).Error; e != nil {
		// 已读失败不影响读消息本身，下次轮询会话列表会重试。
		_ = e
	}
	out := make([]gin.H, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		out = append(out, gin.H{"id": allianceId(r.Id), "senderId": allianceId(r.SenderId), "content": r.Content, "createdAt": r.CreatedAt.UnixMilli()})
	}
	resp.SUCCESS(c, out)
}
func (h *AllianceHandler) sendMessage(c *gin.Context, u model.User) {
	var b struct {
		ListingId string `json:"listingId"`
		PeerId    string `json:"peerId"`
		Content   string `json:"content"`
	}
	if c.ShouldBindJSON(&b) != nil {
		resp.ERROR(c, types.InvalidArgs)
		return
	}
	b.Content = strings.TrimSpace(b.Content)
	lid, peer := parseAllianceID(b.ListingId), parseAllianceID(b.PeerId)
	if len([]rune(b.Content)) == 0 || len([]rune(b.Content)) > 2000 {
		resp.ERROR(c, "消息长度应为1～2000字")
		return
	}
	if e := h.chatScope(u.Id, lid, peer); e != nil {
		resp.ERROR(c, e.Error())
		return
	}
	row := model.AllianceMessage{ListingId: lid, SenderId: u.Id, ReceiverId: peer, Content: b.Content}
	if e := h.DB.Create(&row).Error; e != nil {
		resp.ERROR(c, e.Error())
		return
	}
	resp.SUCCESS(c)
}
