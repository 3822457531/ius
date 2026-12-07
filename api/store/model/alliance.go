package model

// AllianceListing 联盟商城上架；私域商品仅所有者可见。
// PayPower / ProductAmount 在公域两个区里不再是「固定成交价」，而是比例基准：
// ratio = ProductAmount / PayPower（积分/算力），买家按区间内任意算力下单。
type AllianceListing struct {
	BaseModel
	OwnerId       uint    `gorm:"index;not null"`
	Zone          string  `gorm:"size:16;index;not null"`
	Name          string  `gorm:"size:128;not null"`
	Product       string  `gorm:"size:128"`
	Price         float64 `gorm:"default:0"`
	URL           string  `gorm:"size:512"`
	Phone         string  `gorm:"size:32"`
	Image         string  `gorm:"size:512"`
	PayPower      float64 `gorm:"default:10000"`
	ProductAmount float64 `gorm:"default:700"`
	// MinPower / MaxPower 是单笔支付算力区间（含两端）。公域两个区必须有 min>0 且 max>=min，
	// 0 表示「商家还没设过区间」——加列前上架的老商品就是这个状态，需商家重填后才能重新上架。
	MinPower    float64 `gorm:"default:0"`
	MaxPower    float64 `gorm:"default:0"`
	ProfitPower float64 `gorm:"default:0"`
	Status      int     `gorm:"default:1;index"`
}

func (AllianceListing) TableName() string { return "chatgpt_alliance_listings" }

type AllianceDeal struct {
	BaseModel
	ListingId       uint    `gorm:"index;not null"`
	Zone            string  `gorm:"size:16;index"`
	BuyerId         uint    `gorm:"index;not null"`
	SellerId        uint    `gorm:"index;not null"`
	Status          string  `gorm:"size:24;index"`
	BuyerConfirmed  bool    `gorm:"default:false"`
	SellerConfirmed bool    `gorm:"default:false"`
	PayPower        float64 `gorm:"default:0"`
	FeePower        float64 `gorm:"default:0"`
	// ProductAmount 是这一单实际兑换到的积分（按比例算出），与上架时的基准值不同。
	ProductAmount   float64 `gorm:"default:0"`
	CustomerPending float64 `gorm:"default:0"`
	MerchantPending float64 `gorm:"default:0"`
	HasReinvestBuy  bool    `gorm:"default:false"`
	HasReinvestSell bool    `gorm:"default:false"`
	Remark          string  `gorm:"size:512"`
	DoneAt          int64   `gorm:"default:0"`
}

func (AllianceDeal) TableName() string { return "chatgpt_alliance_deals" }

// AllianceMessage is migrated by AllianceHandler during initialization.
type AllianceMessage struct {
	BaseModel
	ListingId  uint   `gorm:"index;not null"`
	SenderId   uint   `gorm:"index;not null"`
	ReceiverId uint   `gorm:"index;not null"`
	Content    string `gorm:"type:text;not null"`
	// ReadAt 收件人的已读时间戳（毫秒），0 表示未读。
	// 只由收件人一侧写入，发送方永远是「已读」，所以不需要双向游标表。
	ReadAt int64 `gorm:"default:0;index"`
}

func (AllianceMessage) TableName() string { return "chatgpt_alliance_messages" }
