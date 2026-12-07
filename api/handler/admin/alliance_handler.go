package admin

// 联盟板块的后台管理：商品（含已下架）与托管订单。
// 写操作只有强制下架 / 恢复上架，以及代买家取消尚未发单的托管订单。
// 取消走 handler.CancelAllianceDeal，退回托管算力和服务费，不另写一套扣款。

import (
	"chatplus/core"
	"chatplus/core/types"
	"chatplus/handler"
	"chatplus/store/model"
	"chatplus/store/vo"
	"chatplus/utils"
	"chatplus/utils/resp"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type AllianceHandler struct {
	handler.BaseHandler
}

func NewAllianceHandler(app *core.AppServer, db *gorm.DB) (*AllianceHandler, error) {
	return &AllianceHandler{BaseHandler: handler.BaseHandler{App: app, DB: db}}, nil
}

// pageRequest 是后台列表的公共分页/筛选入参。
// Status 用指针区分“不过滤”和“筛选 0（已下架）”。
type pageRequest struct {
	Zone     string `json:"zone"`
	Status   *int   `json:"status"`
	Keyword  string `json:"keyword"`
	OwnerId  string `json:"owner_id"`
	Page     int    `json:"page"`
	PageSize int    `json:"page_size"`
}

func (r *pageRequest) normalize() {
	if r.Page < 1 {
		r.Page = 1
	}
	if r.PageSize < 1 || r.PageSize > 200 {
		r.PageSize = 20
	}
	r.Keyword = strings.TrimSpace(r.Keyword)
	r.Zone = strings.TrimSpace(r.Zone)
}

func (r *pageRequest) offset() int { return (r.Page - 1) * r.PageSize }

// usernames 一次性补齐展示名，避免每行再来一次查询。
func (h *AllianceHandler) usernames(ids []uint) map[uint]string {
	uniq := make([]uint, 0, len(ids))
	seen := map[uint]bool{}
	for _, id := range ids {
		if id > 0 && !seen[id] {
			seen[id] = true
			uniq = append(uniq, id)
		}
	}
	out := map[uint]string{}
	if len(uniq) == 0 {
		return out
	}
	var users []model.User
	if err := h.DB.Select("id", "username", "nickname").Where("id IN ?", uniq).Find(&users).Error; err != nil {
		return out
	}
	for _, u := range users {
		name := u.Username
		if u.Nickname != "" {
			name = u.Nickname
		}
		out[u.Id] = name
	}
	return out
}

// Listings 商品列表：分区 / 状态 / 关键词（商品名、平台链接）/ 商家 ID。
func (h *AllianceHandler) Listings(c *gin.Context) {
	var data pageRequest
	if err := c.ShouldBindJSON(&data); err != nil {
		resp.ERROR(c, types.InvalidArgs)
		return
	}
	data.normalize()

	base := h.DB.Model(&model.AllianceListing{})
	if data.Zone != "" {
		base = base.Where("zone = ?", data.Zone)
	}
	if owner := utils.IntValue(data.OwnerId, 0); owner > 0 {
		base = base.Where("owner_id = ?", owner)
	}
	if data.Keyword != "" {
		like := "%" + data.Keyword + "%"
		base = base.Where("name LIKE ? OR url LIKE ?", like, like)
	}

	// 顶部统计始终按“当前分区/商家/关键词”统计，不受状态筛选影响，
	// 这样切到“已下架”标签时还能看到在售总量。
	var stat struct {
		Active  int64
		Offline int64
	}
	if err := base.Session(&gorm.Session{}).
		Select("COALESCE(SUM(status = 1),0) AS active, COALESCE(SUM(status <> 1),0) AS offline").
		Scan(&stat).Error; err != nil {
		resp.ERROR(c, err.Error())
		return
	}

	session := base.Session(&gorm.Session{})
	if data.Status != nil {
		session = session.Where("status = ?", *data.Status)
	}

	var total int64
	if err := session.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		resp.ERROR(c, err.Error())
		return
	}
	var rows []model.AllianceListing
	if err := session.Order("id DESC").Offset(data.offset()).Limit(data.PageSize).Find(&rows).Error; err != nil {
		resp.ERROR(c, err.Error())
		return
	}

	owners := make([]uint, 0, len(rows))
	for _, r := range rows {
		owners = append(owners, r.OwnerId)
	}
	names := h.usernames(owners)
	items := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		g := handler.AllianceListingVO(r)
		g["ownerName"] = names[r.OwnerId]
		items = append(items, g)
	}
	resp.SUCCESS(c, gin.H{
		"data": vo.NewPage(total, data.Page, data.PageSize, items),
		"stat": gin.H{"active": stat.Active, "offline": stat.Offline},
	})
}

// SetListingStatus 强制下架（0）/ 恢复上架（1）。后台不受上架名额限制，
// 因为这里处理的是违规、投诉、误挂等运营场景。
func (h *AllianceHandler) SetListingStatus(c *gin.Context) {
	var data struct {
		Id     string `json:"id"`
		Status *int   `json:"status"`
	}
	if err := c.ShouldBindJSON(&data); err != nil {
		resp.ERROR(c, types.InvalidArgs)
		return
	}
	id := utils.IntValue(data.Id, 0)
	if id <= 0 || data.Status == nil || (*data.Status != 0 && *data.Status != 1) {
		resp.ERROR(c, "请指定商品和状态")
		return
	}

	var row model.AllianceListing
	if err := h.DB.First(&row, id).Error; err != nil {
		resp.ERROR(c, "商品不存在")
		return
	}
	if row.Status != *data.Status {
		if err := h.DB.Model(&model.AllianceListing{}).Where("id = ?", id).UpdateColumn("status", *data.Status).Error; err != nil {
			resp.ERROR(c, err.Error())
			return
		}
		row.Status = *data.Status
	}

	// 下架不会中断进行中的托管订单，把未完成笔数回给后台做提示。
	var pending int64
	if err := h.DB.Model(&model.AllianceDeal{}).Where("listing_id = ? AND status IN ?", id, []string{"pending_seller", "pending_buyer"}).Count(&pending).Error; err != nil {
		resp.ERROR(c, err.Error())
		return
	}
	out := handler.AllianceListingVO(row)
	out["pendingDeals"] = pending
	resp.SUCCESS(c, out)
}

// CancelDeal 后台取消尚未发单的托管订单，托管算力和服务费退回买家。
func (h *AllianceHandler) CancelDeal(c *gin.Context) {
	var data struct {
		Id string `json:"id"`
	}
	if err := c.ShouldBindJSON(&data); err != nil {
		resp.ERROR(c, types.InvalidArgs)
		return
	}
	id := utils.IntValue(data.Id, 0)
	if id <= 0 {
		resp.ERROR(c, "请指定订单")
		return
	}
	out, msg, err := handler.CancelAllianceDeal(h.DB, uint(id), 0)
	if err != nil {
		resp.ERROR(c, err.Error())
		return
	}
	resp.SUCCESS(c, gin.H{"deal": out, "message": msg})
}

// Tiers 读取当前生效的联盟档位配额。配置为空时返回默认值，前端能立刻看到可编辑的基线。
func (h *AllianceHandler) Tiers(c *gin.Context) {
	cfg := types.SystemConfig{}
	if h.App != nil && h.App.SysConfig != nil {
		cfg = *h.App.SysConfig
	}
	items := make([]gin.H, 0, len(cfg.AllianceTiersOrDefault()))
	for _, t := range cfg.AllianceTiersOrDefault() {
		items = append(items, gin.H{"key": t.Key, "label": t.Label, "minInvest": t.MinInvest, "private": t.Private, "exchange": t.Exchange, "profit": t.Profit})
	}
	resp.SUCCESS(c, gin.H{"tiers": items, "isDefault": len(cfg.AllianceTiers) == 0})
}

// SaveTiers 覆盖写入联盟档位配额。
// 这里是后台唯一会改业务规则的接口，所以校验从严：档位数 1~10、门槛严格递增、
// 名额 0~1000，且写库后立刻刷新 AppServer 缓存，否则要等重启才生效。
func (h *AllianceHandler) SaveTiers(c *gin.Context) {
	var data struct {
		Tiers []types.AllianceTier `json:"tiers"`
	}
	if err := c.ShouldBindJSON(&data); err != nil {
		resp.ERROR(c, types.InvalidArgs)
		return
	}
	if len(data.Tiers) > 10 {
		resp.ERROR(c, "档位数量不能超过 10 个")
		return
	}
	// 传空数组 = 清除自定义，回落到出厂默认；不另开「重置」接口，避免前端再存一份默认值。
	seenKey := map[string]bool{}
	lastMin := 0.0
	for i := range data.Tiers {
		t := &data.Tiers[i]
		t.Key = strings.TrimSpace(t.Key)
		t.Label = strings.TrimSpace(t.Label)
		if t.Key == "" || t.Label == "" {
			resp.ERROR(c, "档位标识和名称不能为空")
			return
		}
		if seenKey[t.Key] {
			resp.ERROR(c, "档位标识重复："+t.Key)
			return
		}
		seenKey[t.Key] = true
		if t.MinInvest < 0 || (i > 0 && t.MinInvest <= lastMin) {
			resp.ERROR(c, "投入门槛必须严格递增")
			return
		}
		lastMin = t.MinInvest
		for _, n := range []int64{t.Private, t.Exchange, t.Profit} {
			if n < 0 || n > 1000 {
				resp.ERROR(c, "上架名额需在 0~1000 之间")
				return
			}
		}
	}

	// 与其它系统配置写入保持同一模式：整份 JSON 覆盖 + 刷新缓存。
	err := h.DB.Transaction(func(tx *gorm.DB) error {
		var config model.Config
		if err := tx.Where("marker = ?", "system").First(&config).Error; err != nil {
			return err
		}
		var current types.SystemConfig
		if err := utils.JsonDecode(config.Config, &current); err != nil {
			return err
		}
		current.AllianceTiers = data.Tiers
		if len(data.Tiers) == 0 {
			// 显式 nil：omitempty 会省略空数组，nil 更明确表达「未自定义」。
			current.AllianceTiers = nil
		}
		updated := utils.JsonEncode(&current)
		if err := tx.Model(&config).Update("config_json", updated).Error; err != nil {
			return err
		}
		if h.App != nil && h.App.SysConfig != nil {
			// 必须解码进全新结构体再整体覆盖：json.Unmarshal 对缺失字段保留旧值，
			// 直接解到缓存里会让「恢复默认」清不掉旧档位。
			fresh := &types.SystemConfig{}
			if err := utils.JsonDecode(updated, fresh); err != nil {
				return err
			}
			*h.App.SysConfig = *fresh
		}
		return nil
	})
	if err != nil {
		resp.ERROR(c, err.Error())
		return
	}
	h.Tiers(c)
}

// Deals 托管订单列表：分区 / 状态 / 关键词（备注）/ 页码。
func (h *AllianceHandler) Deals(c *gin.Context) {
	var data struct {
		Zone     string `json:"zone"`
		Status   string `json:"status"` // 空 = 全部；pending_seller / pending_buyer / done
		Keyword  string `json:"keyword"`
		Page     int    `json:"page"`
		PageSize int    `json:"page_size"`
	}
	if err := c.ShouldBindJSON(&data); err != nil {
		resp.ERROR(c, types.InvalidArgs)
		return
	}
	req := pageRequest{Zone: data.Zone, Keyword: data.Keyword, Page: data.Page, PageSize: data.PageSize}
	req.normalize()

	session := h.DB.Model(&model.AllianceDeal{})
	if req.Zone != "" {
		session = session.Where("zone = ?", req.Zone)
	}
	if status := strings.TrimSpace(data.Status); status != "" {
		session = session.Where("status = ?", status)
	}
	if req.Keyword != "" {
		like := "%" + req.Keyword + "%"
		session = session.Where("remark LIKE ? OR status LIKE ?", like, like)
	}

	var total int64
	if err := session.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		resp.ERROR(c, err.Error())
		return
	}
	var rows []model.AllianceDeal
	if err := session.Order("id DESC").Offset(req.offset()).Limit(req.PageSize).Find(&rows).Error; err != nil {
		resp.ERROR(c, err.Error())
		return
	}

	ids := make([]uint, 0, len(rows)*2)
	for _, r := range rows {
		ids = append(ids, r.BuyerId, r.SellerId)
	}
	names := h.usernames(ids)
	items := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		g := handler.AllianceDealVO(r)
		g["buyerName"] = names[r.BuyerId]
		g["sellerName"] = names[r.SellerId]
		items = append(items, g)
	}

	var sum struct {
		Pay float64
		Fee float64
	}
	if err := session.Session(&gorm.Session{}).Select("COALESCE(SUM(pay_power),0) AS pay, COALESCE(SUM(fee_power),0) AS fee").Scan(&sum).Error; err != nil {
		resp.ERROR(c, err.Error())
		return
	}
	resp.SUCCESS(c, gin.H{
		"data": vo.NewPage(total, req.Page, req.PageSize, items),
		"stat": gin.H{"payPower": sum.Pay, "feePower": sum.Fee},
	})
}
