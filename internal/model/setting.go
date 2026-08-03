package model

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

type SettingKey string

const (
	SettingKeyProxyURL                  SettingKey = "proxy_url"
	SettingKeyStatsSaveInterval         SettingKey = "stats_save_interval"          // 将统计信息写入数据库的周期(分钟)
	SettingKeyModelInfoUpdateInterval   SettingKey = "model_info_update_interval"   // 模型信息更新间隔(小时)
	SettingKeySyncLLMInterval           SettingKey = "sync_llm_interval"            // LLM 同步间隔(小时)
	SettingKeyRelayLogKeepPeriod        SettingKey = "relay_log_keep_period"        // 日志保存时间范围(天)
	SettingKeyRelayLogKeepEnabled       SettingKey = "relay_log_keep_enabled"       // 是否保留历史日志
	SettingKeyCORSAllowOrigins          SettingKey = "cors_allow_origins"           // 跨域白名单(逗号分隔, 如 "example.com,example2.com"). 为空不允许跨域, "*"允许所有
	SettingKeyCircuitBreakerThreshold   SettingKey = "circuit_breaker_threshold"    // 熔断触发阈值（连续失败次数）
	SettingKeyCircuitBreakerCooldown    SettingKey = "circuit_breaker_cooldown"     // 熔断基础冷却时间（秒）
	SettingKeyCircuitBreakerMaxCooldown SettingKey = "circuit_breaker_max_cooldown" // 熔断最大冷却时间（秒），指数退避上限
	SettingKeyTrajectoryDumpEnabled     SettingKey = "trajectory_dump_enabled"      // 是否保存 Claude Code 轨迹
	SettingKeyTrajectoryDumpDir         SettingKey = "trajectory_dump_dir"          // 轨迹文件输出目录
	SettingKeyTrajectoryKeepPeriod      SettingKey = "trajectory_keep_period"       // 轨迹归档保存时间范围(天)
	SettingKeyTrajectoryMaxSize         SettingKey = "trajectory_max_size_mb"       // 轨迹目录总容量上限(MB)
)

type Setting struct {
	Key   SettingKey `json:"key" gorm:"primaryKey"`
	Value string     `json:"value" gorm:"not null"`
}

func DefaultSettings() []Setting {
	return []Setting{
		{Key: SettingKeyProxyURL, Value: ""},
		{Key: SettingKeyStatsSaveInterval, Value: "10"},                // 默认10分钟保存一次统计信息
		{Key: SettingKeyCORSAllowOrigins, Value: ""},                   // CORS 默认不允许跨域，设置为 "*" 才允许所有来源
		{Key: SettingKeyModelInfoUpdateInterval, Value: "24"},          // 默认24小时更新一次模型信息
		{Key: SettingKeySyncLLMInterval, Value: "24"},                  // 默认24小时同步一次LLM
		{Key: SettingKeyRelayLogKeepPeriod, Value: "7"},                // 默认日志保存7天
		{Key: SettingKeyRelayLogKeepEnabled, Value: "true"},            // 默认保留历史日志
		{Key: SettingKeyCircuitBreakerThreshold, Value: "5"},           // 默认连续失败5次触发熔断
		{Key: SettingKeyCircuitBreakerCooldown, Value: "60"},           // 默认基础冷却60秒
		{Key: SettingKeyCircuitBreakerMaxCooldown, Value: "600"},       // 默认最大冷却600秒（10分钟）
		{Key: SettingKeyTrajectoryDumpEnabled, Value: "false"},         // 默认不保存轨迹，需要时在设置里开启
		{Key: SettingKeyTrajectoryDumpDir, Value: "data/trajectories"}, // 默认与数据库同在 data 目录下
		{Key: SettingKeyTrajectoryKeepPeriod, Value: "30"},             // 默认归档保留30天
		{Key: SettingKeyTrajectoryMaxSize, Value: "2048"},              // 默认目录上限2GB
	}
}

func (s *Setting) Validate() error {
	switch s.Key {
	case SettingKeyModelInfoUpdateInterval, SettingKeySyncLLMInterval, SettingKeyRelayLogKeepPeriod,
		SettingKeyCircuitBreakerThreshold, SettingKeyCircuitBreakerCooldown, SettingKeyCircuitBreakerMaxCooldown:
		_, err := strconv.Atoi(s.Value)
		if err != nil {
			return fmt.Errorf("model info update interval must be an integer")
		}
		return nil
	case SettingKeyRelayLogKeepEnabled:
		if s.Value != "true" && s.Value != "false" {
			return fmt.Errorf("relay log keep enabled must be true or false")
		}
		return nil
	case SettingKeyTrajectoryDumpEnabled:
		if s.Value != "true" && s.Value != "false" {
			return fmt.Errorf("trajectory dump enabled must be true or false")
		}
		return nil
	case SettingKeyTrajectoryKeepPeriod, SettingKeyTrajectoryMaxSize:
		value, err := strconv.Atoi(s.Value)
		if err != nil {
			return fmt.Errorf("trajectory setting must be an integer")
		}
		if value < 0 {
			return fmt.Errorf("trajectory setting must not be negative")
		}
		return nil
	case SettingKeyTrajectoryDumpDir:
		if strings.TrimSpace(s.Value) == "" {
			return fmt.Errorf("trajectory dump dir must not be empty")
		}
		// 目录由管理员配置，但仍拒绝 NUL 字节，避免出现无法处理的路径。
		if strings.ContainsRune(s.Value, 0) {
			return fmt.Errorf("trajectory dump dir contains invalid character")
		}
		return nil
	case SettingKeyProxyURL:
		if s.Value == "" {
			return nil
		}
		parsedURL, err := url.Parse(s.Value)
		if err != nil {
			return fmt.Errorf("proxy URL is invalid: %w", err)
		}
		validSchemes := map[string]bool{
			"http":   true,
			"https":  true,
			"socks5": true,
		}
		if !validSchemes[parsedURL.Scheme] {
			return fmt.Errorf("proxy URL scheme must be http, https, socks, or socks5")
		}
		if parsedURL.Host == "" {
			return fmt.Errorf("proxy URL must have a host")
		}
		return nil
	}

	return nil
}
