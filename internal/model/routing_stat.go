package model

// RoutingStat 是按小时分桶的路由聚合统计。
// 只保存数值维度与聚合计数，不保存请求体、凭据、错误正文或单次请求明细。
type RoutingStat struct {
	ID             int64   `gorm:"primaryKey;autoIncrement" json:"-"`
	Hour           int64   `gorm:"not null;uniqueIndex:idx_routing_stats_bucket,priority:1" json:"hour"`
	GroupID        int     `gorm:"not null;default:0;uniqueIndex:idx_routing_stats_bucket,priority:2" json:"group_id"`
	ChannelID      int     `gorm:"not null;default:0;uniqueIndex:idx_routing_stats_bucket,priority:3" json:"channel_id"`
	ChannelKeyID   int     `gorm:"not null;default:0;uniqueIndex:idx_routing_stats_bucket,priority:4" json:"channel_key_id"`
	ModelID        int     `gorm:"not null;default:0;uniqueIndex:idx_routing_stats_bucket,priority:5" json:"model_id"`
	UpstreamStatus int     `gorm:"not null;default:0;uniqueIndex:idx_routing_stats_bucket,priority:6" json:"upstream_status"`
	Attempts       int64   `gorm:"not null;default:0" json:"attempts"`
	Failures       int64   `gorm:"not null;default:0" json:"failures"`
	Retries        int64   `gorm:"not null;default:0" json:"retries"`
	Switches       int64   `gorm:"not null;default:0" json:"switches"`
	AfterSwitch    int64   `gorm:"not null;default:0" json:"after_switch"`
	WithUsage      int64   `gorm:"not null;default:0" json:"with_usage"`
	InputTokens    int64   `gorm:"not null;default:0" json:"input_tokens"`
	CacheInput     int64   `gorm:"not null;default:0" json:"cache_input"`
	CachedTokens   int64   `gorm:"not null;default:0" json:"cached_tokens"`
	WriteTokens    int64   `gorm:"not null;default:0" json:"write_tokens"`
	SwitchInput    int64   `gorm:"not null;default:0" json:"switch_input"`
	SwitchCached   int64   `gorm:"not null;default:0" json:"switch_cached"`
	WaitMS         int64   `gorm:"not null;default:0" json:"wait_ms"`
	RetryMS        int64   `gorm:"not null;default:0" json:"retry_ms"`
	FirstMS        int64   `gorm:"not null;default:0" json:"first_ms"`
	FirstCount     int64   `gorm:"not null;default:0" json:"first_count"`
	DurationMS     int64   `gorm:"not null;default:0" json:"duration_ms"`
	Requests       int64   `gorm:"not null;default:0" json:"requests"`
	ClientErrors   int64   `gorm:"not null;default:0" json:"client_errors"`
	AuthErrors     int64   `gorm:"not null;default:0" json:"auth_errors"`
	RateLimits     int64   `gorm:"not null;default:0" json:"rate_limits"`
	Timeouts       int64   `gorm:"not null;default:0" json:"timeouts"`
	ServerErrors   int64   `gorm:"not null;default:0" json:"server_errors"`
	OtherErrors    int64   `gorm:"not null;default:0" json:"other_errors"`
	Cost           float64 `gorm:"not null;default:0" json:"cost"`
}

// TableName 固定表名，内存聚合落库语句依赖该名称。
func (RoutingStat) TableName() string {
	return "routing_stats"
}
