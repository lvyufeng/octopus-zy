package model

// ConcurrencyStat 是按 UTC 小时分桶的用户 API Key 并发观测统计。
// 只保存并发峰值与本地限额拦截次数，不保存 Key 原值、配置或请求明细。
type ConcurrencyStat struct {
	ID       int64 `gorm:"primaryKey;autoIncrement" json:"-"`
	Hour     int64 `gorm:"not null;uniqueIndex:idx_concurrency_stats_bucket,priority:1" json:"hour"`
	APIKeyID int   `gorm:"not null;uniqueIndex:idx_concurrency_stats_bucket,priority:2" json:"api_key_id"`
	Peak     int   `gorm:"not null;default:0" json:"peak"`
	Rejected int64 `gorm:"not null;default:0" json:"rejected"`
}

// TableName 固定表名，内存聚合落库语句依赖该名称。
func (ConcurrencyStat) TableName() string {
	return "concurrency_stats"
}
