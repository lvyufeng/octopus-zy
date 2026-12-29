package relay

import (
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/bestruirui/octopus/internal/concurrency"
	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/charmbracelet/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	routingStatsDefaultHours     = 24
	routingStatsRetentionHours   = 30 * 24
	routingStatsHourSeconds      = int64(time.Hour / time.Second)
	routingStatsDefaultFlushTick = 5 * time.Second
)

// routingStatsFlushInterval 是内存聚合周期落库的间隔，测试可以调整以控制落库时机。
var routingStatsFlushInterval = routingStatsDefaultFlushTick

// routingStatsDB 返回统计落库使用的数据库；测试可替换为独立连接。
var routingStatsDB = func() *gorm.DB { return db.GetDB() }

// routingStatsNow 返回当前时间；测试可固定时钟以验证小时桶与保留边界。
var routingStatsNow = time.Now

var errRoutingStatsNoDB = errors.New("routing stats: database is not initialized")

// RoutingSample 是一次路由事件产生的聚合增量。
// 只包含数值维度与计数，不携带请求体、凭据或错误正文。
type RoutingSample = model.RoutingStat

type routingStatKey struct {
	Hour           int64
	GroupID        int
	ChannelID      int
	ChannelKeyID   int
	ModelID        int
	UpstreamStatus int
}

func (k routingStatKey) less(other routingStatKey) bool {
	if k.Hour != other.Hour {
		return k.Hour < other.Hour
	}
	if k.GroupID != other.GroupID {
		return k.GroupID < other.GroupID
	}
	if k.ChannelID != other.ChannelID {
		return k.ChannelID < other.ChannelID
	}
	if k.ChannelKeyID != other.ChannelKeyID {
		return k.ChannelKeyID < other.ChannelKeyID
	}
	if k.ModelID != other.ModelID {
		return k.ModelID < other.ModelID
	}
	return k.UpstreamStatus < other.UpstreamStatus
}

func routingStatKeyOf(row model.RoutingStat) routingStatKey {
	return routingStatKey{
		Hour:           row.Hour,
		GroupID:        row.GroupID,
		ChannelID:      row.ChannelID,
		ChannelKeyID:   row.ChannelKeyID,
		ModelID:        row.ModelID,
		UpstreamStatus: row.UpstreamStatus,
	}
}

var (
	// routingStatsMu 保护待落库的内存聚合以及周期任务的生命周期字段。
	routingStatsMu          sync.Mutex
	routingStatsPending     = make(map[routingStatKey]*model.RoutingStat)
	routingStatsLoopRunning bool
	routingStatsLoopStop    chan struct{}
	routingStatsLoopDone    chan struct{}

	// routingStatsFlushMu 串行化落库与报表读取：
	// 避免换出内存后、事务提交前出现查询漏计，也避免已落库批次与内存增量重复计数。
	routingStatsFlushMu         sync.Mutex
	routingStatsLastCleanupHour int64
)

// routingStatHour 返回 t 所在 UTC 小时桶的起始 Unix 秒。
func routingStatHour(t time.Time) int64 {
	return t.UTC().Truncate(time.Hour).Unix()
}

// routingStatsWindowStart 返回覆盖 hours 个完整小时桶（含当前小时）的起始 Unix 秒。
func routingStatsWindowStart(now time.Time, hours int) int64 {
	return routingStatHour(now) - int64(hours-1)*routingStatsHourSeconds
}

// routingStatsRetentionCutoff 返回保留窗口内最旧小时桶的起始 Unix 秒。
func routingStatsRetentionCutoff(now time.Time) int64 {
	return routingStatsWindowStart(now, routingStatsRetentionHours)
}

// RecordRoutingSample 把一次路由聚合增量累加到当前小时桶。
// 线程安全、不访问数据库；批量落库由周期任务或 FlushRoutingStats 完成。
func RecordRoutingSample(s RoutingSample) {
	if s == (RoutingSample{}) {
		return
	}
	key := routingStatKey{
		Hour:           routingStatHour(routingStatsNow()),
		GroupID:        s.GroupID,
		ChannelID:      s.ChannelID,
		ChannelKeyID:   s.ChannelKeyID,
		ModelID:        s.ModelID,
		UpstreamStatus: s.UpstreamStatus,
	}

	routingStatsMu.Lock()
	stat, ok := routingStatsPending[key]
	if !ok {
		stat = &model.RoutingStat{
			Hour:           key.Hour,
			GroupID:        key.GroupID,
			ChannelID:      key.ChannelID,
			ChannelKeyID:   key.ChannelKeyID,
			ModelID:        key.ModelID,
			UpstreamStatus: key.UpstreamStatus,
		}
		routingStatsPending[key] = stat
	}
	addRoutingStat(stat, s)
	routingStatsMu.Unlock()

}

// RoutingReport 返回最近 hours 个小时桶（含当前小时）的路由聚合统计，
// 合并数据库已落库数据与内存中尚未落库的增量。hours 非正数按 24 处理，
// 超过 30 天按 30 天处理。
func RoutingReport(hours int) ([]model.RoutingStat, error) {
	if hours <= 0 {
		hours = routingStatsDefaultHours
	}
	if hours > routingStatsRetentionHours {
		hours = routingStatsRetentionHours
	}
	now := routingStatsNow()
	cutoff := routingStatsWindowStart(now, hours)
	if retentionCutoff := routingStatsRetentionCutoff(now); cutoff < retentionCutoff {
		cutoff = retentionCutoff
	}

	routingStatsFlushMu.Lock()
	defer routingStatsFlushMu.Unlock()

	rows := make(map[routingStatKey]*model.RoutingStat)
	if gdb := routingStatsDB(); gdb != nil {
		if err := cleanupRoutingStatsLocked(gdb, now); err != nil {
			return nil, err
		}
		var stored []model.RoutingStat
		if err := gdb.Where("hour >= ? AND hour <= ?", cutoff, routingStatHour(now)).Find(&stored).Error; err != nil {
			return nil, err
		}
		for i := range stored {
			row := stored[i]
			row.ID = 0 // Both persisted and pending buckets have the same public identity.
			rows[routingStatKeyOf(row)] = &row
		}
	}

	routingStatsMu.Lock()
	for key, pending := range routingStatsPending {
		if key.Hour < cutoff || key.Hour > routingStatHour(now) {
			continue
		}
		if existing, ok := rows[key]; ok {
			addRoutingStat(existing, *pending)
			continue
		}
		row := *pending
		row.ID = 0
		rows[key] = &row
	}
	routingStatsMu.Unlock()

	result := make([]model.RoutingStat, 0, len(rows))
	for _, row := range rows {
		result = append(result, *row)
	}
	sort.Slice(result, func(i, j int) bool {
		return routingStatKeyOf(result[i]).less(routingStatKeyOf(result[j]))
	})
	return result, nil
}

// FlushRoutingStats 把内存中待落库的聚合增量写入数据库，并清理超过 30 天的小时桶。
// 前一次落库失败时增量会合并回内存，下一次调用会重试。
func FlushRoutingStats() error {
	routingStatsFlushMu.Lock()
	err := flushRoutingStatsLocked(routingStatsNow())
	routingStatsFlushMu.Unlock()
	if db.GetDB() != nil {
		return errors.Join(err, concurrency.Flush())
	}
	return err
}

// StopRoutingStats 停止周期落库并同步 flush 尚未落库的统计，供进程正常退出时调用。
func StopRoutingStats() error {
	routingStatsMu.Lock()
	stopCh, doneCh := routingStatsLoopStop, routingStatsLoopDone
	if routingStatsLoopRunning {
		close(stopCh)
		routingStatsLoopRunning = false
	}
	routingStatsMu.Unlock()
	if doneCh != nil {
		<-doneCh
	}
	return FlushRoutingStats()
}

// StartRoutingStats starts one writer after database initialization.
func StartRoutingStats() {
	routingStatsMu.Lock()
	if routingStatsLoopRunning {
		routingStatsMu.Unlock()
		return
	}
	interval := routingStatsFlushInterval
	if interval <= 0 {
		interval = routingStatsDefaultFlushTick
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	routingStatsLoopStop = stopCh
	routingStatsLoopDone = doneCh
	routingStatsLoopRunning = true
	routingStatsMu.Unlock()

	go func() {
		defer close(doneCh)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := FlushRoutingStats(); err != nil {
					log.Warn("routing stats flush failed", "error", err)
				}
			case <-stopCh:
				return
			}
		}
	}()
}

func flushRoutingStatsLocked(now time.Time) error {
	currentHour := routingStatHour(now)
	needCleanup := routingStatsLastCleanupHour != currentHour
	cutoff := routingStatsRetentionCutoff(now)

	// 换出待落库增量；失败时再合并回内存，避免阻塞写入路径。
	routingStatsMu.Lock()
	batch := routingStatsPending
	routingStatsPending = make(map[routingStatKey]*model.RoutingStat)
	routingStatsMu.Unlock()

	rows := make([]model.RoutingStat, 0, len(batch))
	for key, stat := range batch {
		if key.Hour < cutoff {
			continue // 超出保留窗口的迟到数据不再落库
		}
		rows = append(rows, *stat)
	}
	sort.Slice(rows, func(i, j int) bool {
		return routingStatKeyOf(rows[i]).less(routingStatKeyOf(rows[j]))
	})

	if len(rows) == 0 && !needCleanup {
		return nil
	}
	gdb := routingStatsDB()
	if gdb == nil {
		restoreRoutingRows(rows)
		return errRoutingStatsNoDB
	}

	err := gdb.Transaction(func(tx *gorm.DB) error {
		if len(rows) > 0 {
			if err := persistRoutingStats(tx, rows); err != nil {
				return err
			}
		}
		if needCleanup {
			if err := tx.Where("hour < ?", cutoff).Delete(&model.RoutingStat{}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		restoreRoutingRows(rows)
		return err
	}
	if needCleanup {
		routingStatsLastCleanupHour = currentHour
	}
	return nil
}

// cleanupRoutingStatsLocked 清理超出 30 天保留窗口的小时桶，每个小时最多执行一次。
func cleanupRoutingStatsLocked(gdb *gorm.DB, now time.Time) error {
	currentHour := routingStatHour(now)
	if routingStatsLastCleanupHour == currentHour {
		return nil
	}
	cutoff := routingStatsRetentionCutoff(now)
	if err := gdb.Where("hour < ?", cutoff).Delete(&model.RoutingStat{}).Error; err != nil {
		return err
	}
	routingStatsLastCleanupHour = currentHour
	return nil
}

// persistRoutingStats 在事务内把增量累加到数据库：先保证桶行存在，再逐桶做增量 UPDATE。
// 使用 INSERT ... ON CONFLICT DO NOTHING（MySQL 为 ON DUPLICATE KEY UPDATE）与普通
// UPDATE，不依赖各数据库特有的 UPSERT 表达式，SQLite/MySQL/Postgres 行为一致。
func persistRoutingStats(tx *gorm.DB, rows []model.RoutingStat) error {
	seeds := make([]model.RoutingStat, len(rows))
	for i := range rows {
		seeds[i] = model.RoutingStat{
			Hour:           rows[i].Hour,
			GroupID:        rows[i].GroupID,
			ChannelID:      rows[i].ChannelID,
			ChannelKeyID:   rows[i].ChannelKeyID,
			ModelID:        rows[i].ModelID,
			UpstreamStatus: rows[i].UpstreamStatus,
		}
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(&seeds, 25).Error; err != nil {
		return err
	}
	for i := range rows {
		if err := addRoutingStatRow(tx, &rows[i]); err != nil {
			return err
		}
	}
	return nil
}

// routingStatAddSQL 只做数值列加法，列顺序必须与 addRoutingStatRow 的参数顺序一致。
const routingStatAddSQL = `UPDATE routing_stats SET
	attempts = attempts + ?,
	failures = failures + ?,
	retries = retries + ?,
	switches = switches + ?,
	after_switch = after_switch + ?,
	with_usage = with_usage + ?,
	input_tokens = input_tokens + ?,
	cache_input = cache_input + ?,
	cached_tokens = cached_tokens + ?,
	write_tokens = write_tokens + ?,
	switch_input = switch_input + ?,
	switch_cached = switch_cached + ?,
	wait_ms = wait_ms + ?,
	retry_ms = retry_ms + ?,
	first_ms = first_ms + ?,
	first_count = first_count + ?,
	duration_ms = duration_ms + ?,
	requests = requests + ?,
	client_errors = client_errors + ?,
	auth_errors = auth_errors + ?,
	rate_limits = rate_limits + ?,
	timeouts = timeouts + ?,
	server_errors = server_errors + ?,
	other_errors = other_errors + ?,
	cost = cost + ?
WHERE hour = ? AND group_id = ? AND channel_id = ? AND channel_key_id = ? AND model_id = ? AND upstream_status = ?`

func addRoutingStatRow(tx *gorm.DB, row *model.RoutingStat) error {
	return tx.Exec(routingStatAddSQL,
		row.Attempts, row.Failures, row.Retries, row.Switches, row.AfterSwitch,
		row.WithUsage, row.InputTokens, row.CacheInput, row.CachedTokens, row.WriteTokens,
		row.SwitchInput, row.SwitchCached, row.WaitMS, row.RetryMS, row.FirstMS,
		row.FirstCount, row.DurationMS, row.Requests, row.ClientErrors, row.AuthErrors,
		row.RateLimits, row.Timeouts, row.ServerErrors, row.OtherErrors, row.Cost,
		row.Hour, row.GroupID, row.ChannelID, row.ChannelKeyID, row.ModelID, row.UpstreamStatus,
	).Error
}

func restoreRoutingRows(rows []model.RoutingStat) {
	if len(rows) == 0 {
		return
	}
	routingStatsMu.Lock()
	defer routingStatsMu.Unlock()
	for i := range rows {
		row := rows[i]
		key := routingStatKeyOf(row)
		if pending, ok := routingStatsPending[key]; ok {
			addRoutingStat(pending, row)
			continue
		}
		row.ID = 0
		routingStatsPending[key] = &row
	}
}

func addRoutingStat(dst *model.RoutingStat, src model.RoutingStat) {
	dst.Attempts += src.Attempts
	dst.Failures += src.Failures
	dst.Retries += src.Retries
	dst.Switches += src.Switches
	dst.AfterSwitch += src.AfterSwitch
	dst.WithUsage += src.WithUsage
	dst.InputTokens += src.InputTokens
	dst.CacheInput += src.CacheInput
	dst.CachedTokens += src.CachedTokens
	dst.WriteTokens += src.WriteTokens
	dst.SwitchInput += src.SwitchInput
	dst.SwitchCached += src.SwitchCached
	dst.WaitMS += src.WaitMS
	dst.RetryMS += src.RetryMS
	dst.FirstMS += src.FirstMS
	dst.FirstCount += src.FirstCount
	dst.DurationMS += src.DurationMS
	dst.Requests += src.Requests
	dst.ClientErrors += src.ClientErrors
	dst.AuthErrors += src.AuthErrors
	dst.RateLimits += src.RateLimits
	dst.Timeouts += src.Timeouts
	dst.ServerErrors += src.ServerErrors
	dst.OtherErrors += src.OtherErrors
	dst.Cost += src.Cost
}
