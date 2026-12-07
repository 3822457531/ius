package main

// 只读探测：确认 API 实际连接的 MySQL 是什么样的库。
// 只执行 SELECT / COUNT，不写任何数据。
import (
	"fmt"
	"os"

	"github.com/BurntSushi/toml"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func main() {
	var cfg struct{ MysqlDns string }
	if _, err := toml.DecodeFile("config.toml", &cfg); err != nil {
		fmt.Println("decode config:", err)
		os.Exit(1)
	}
	fmt.Println("DSN:", maskDSN(cfg.MysqlDns))

	db, err := gorm.Open(mysql.Open(cfg.MysqlDns), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{TablePrefix: "chatgpt_", SingularTable: false},
	})
	if err != nil {
		fmt.Println("connect:", err)
		os.Exit(1)
	}
	var name, ver string
	db.Raw("SELECT DATABASE()").Scan(&name)
	db.Raw("SELECT VERSION()").Scan(&ver)
	fmt.Printf("database=%s version=%s\n\n", name, ver)

	tables := []string{
		"users", "orders", "power_logs", "power_pool",
		"alliance_listings", "alliance_deals", "alliance_messages",
		"invite_codes", "cs_sessions", "cs_messages", "admin_users",
	}
	fmt.Println("table                              rows")
	for _, t := range tables {
		var n int64
		full := "chatgpt_" + t
		if err := db.Raw("SELECT COUNT(*) FROM " + full).Scan(&n).Error; err != nil {
			fmt.Printf("%-34s  (missing)\n", full)
			continue
		}
		fmt.Printf("%-34s  %d\n", full, n)
	}

	// 最近业务活跃度：真实库一定有近期数据
	fmt.Println()
	var latest struct {
		OrderAt  *string
		UserAt   *string
		PowerAt  *string
		Alliance *string
	}
	db.Raw("SELECT MAX(created_at) FROM chatgpt_orders").Scan(&latest.OrderAt)
	db.Raw("SELECT MAX(created_at) FROM chatgpt_users").Scan(&latest.UserAt)
	db.Raw("SELECT MAX(created_at) FROM chatgpt_power_logs").Scan(&latest.PowerAt)
	db.Raw("SELECT MAX(created_at) FROM chatgpt_alliance_listings").Scan(&latest.Alliance)
	p := func(label string, v *string) {
		if v == nil {
			fmt.Printf("%-28s (none)\n", label)
			return
		}
		fmt.Printf("%-28s %s\n", label, *v)
	}
	p("latest order", latest.OrderAt)
	p("latest user", latest.UserAt)
	p("latest power_log", latest.PowerAt)
	p("latest alliance listing", latest.Alliance)

	// 联盟已有的真实数据规模，决定能否安全插入测试数据
	fmt.Println()
	var zone struct {
		Zone string
		N    int64
	}
	rows, err := db.Raw("SELECT zone, COUNT(*) AS n FROM chatgpt_alliance_listings GROUP BY zone").Rows()
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			rows.Scan(&zone.Zone, &zone.N)
			fmt.Printf("alliance zone %-10s %d\n", zone.Zone, zone.N)
		}
	}
}

func maskDSN(dsn string) string {
	// user:pass@tcp(host:port)/db → user:***@tcp(host:port)/db
	at := -1
	for i := 0; i < len(dsn); i++ {
		if dsn[i] == '@' {
			at = i
			break
		}
	}
	colon := -1
	for i := 0; i < len(dsn); i++ {
		if dsn[i] == ':' {
			colon = i
			break
		}
	}
	if at < 0 || colon < 0 || colon > at {
		return dsn
	}
	return dsn[:colon+1] + "***" + dsn[at:]
}