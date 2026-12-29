// Package concurrency 记录用户 API Key 的进程内实时并发与按小时聚合的并发观测数据。
// 只做观测，不改变限额判定之外的任何请求流程。热路径只在内存互斥锁下更新计数，不访问数据库。
package concurrency

import (
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	defaultReportHours = 24
	retentionHours     = 30 * 24
	hourSeconds        = int64(time.Hour / time.Second)
)

// Metrics 是单个 API Key 在统计窗口内的并发观测结果。
// Active 为当前实时并发，Peak 为窗口内每小时峰值的最大值，Rejected 为窗口内本地限额拦截次数之和。
type Metrics struct {
	Active   int
	Peak     int
	Rejected int64
}

type bucketKey struct {
	Hour     int64
	APIKeyID int
}

var (
	statsDB  = db.GetDB
	statsNow = time.Now

	// mu covers admission and the in-memory snapshot only. No I/O on the request path.
	mu          sync.Mutex
	active      = make(map[int]int)
	currentHour int64
	hourPeak    = make(map[int]int)
	pending     = make(map[bucketKey]Metrics)

	// Serialize report/flush across the handoff from memory to the database.
	flushMu         sync.Mutex
	lastCleanupHour int64
)

func statHour(t time.Time) int64 { return t.UTC().Truncate(time.Hour).Unix() }

func windowStart(now time.Time, hours int) int64 {
	return statHour(now) - int64(hours-1)*hourSeconds
}

func retentionCutoff(now time.Time) int64 { return windowStart(now, retentionHours) }

func merge(m Metrics, peak int, rejected int64) Metrics {
	m.Peak = max(m.Peak, peak)
	m.Rejected += rejected
	return m
}

// A stream spanning an hour boundary contributes to both hours, even if no new
// requests arrive. Only seed retained buckets, never one row per elapsed second.
func advanceLocked(hour int64) {
	if hour == currentHour {
		return
	}
	start := max(currentHour+hourSeconds, hour-(retentionHours-1)*hourSeconds)
	currentHour = hour
	clear(hourPeak)
	for id, n := range active {
		hourPeak[id] = n
		for h := min(start, hour); h <= hour; h += hourSeconds {
			k := bucketKey{h, id}
			pending[k] = merge(pending[k], n, 0)
		}
	}
}

// TryAcquire counts only local concurrency rejections. Admitted requests keep
// their slot through retries, capacity waits and the last streaming event.
func TryAcquire(id, limit int) bool {
	mu.Lock()
	defer mu.Unlock()
	advanceLocked(statHour(statsNow()))
	n := active[id]
	k := bucketKey{currentHour, id}
	if limit > 0 && n >= limit {
		pending[k] = merge(pending[k], n, 1)
		return false
	}
	n++
	active[id] = n
	if n > hourPeak[id] {
		hourPeak[id] = n
		pending[k] = merge(pending[k], n, 0)
	}
	return true
}

func Release(id int) {
	mu.Lock()
	defer mu.Unlock()
	advanceLocked(statHour(statsNow()))
	if active[id] <= 1 {
		delete(active, id)
	} else {
		active[id]--
	}
}

func Active(id int) int {
	mu.Lock()
	defer mu.Unlock()
	return active[id]
}

// Report combines the current live counts with the selected hourly window.
// Aggregate in SQL so polling requires at most one result row per API key.
func Report(hours int) (map[int]Metrics, error) {
	if hours <= 0 {
		hours = defaultReportHours
	}
	flushMu.Lock()
	defer flushMu.Unlock()

	mu.Lock()
	now := statsNow()
	hour := statHour(now)
	cutoff := windowStart(now, min(hours, retentionHours))
	advanceLocked(hour)
	result := make(map[int]Metrics, len(active))
	for id, n := range active {
		result[id] = Metrics{Active: n, Peak: n}
	}
	for k, m := range pending {
		if k.Hour >= cutoff && k.Hour <= hour {
			result[k.APIKeyID] = merge(result[k.APIKeyID], m.Peak, m.Rejected)
		}
	}
	mu.Unlock()

	if gdb := statsDB(); gdb != nil {
		var rows []model.ConcurrencyStat
		err := gdb.Model(&model.ConcurrencyStat{}).
			Select("api_key_id, MAX(peak) AS peak, SUM(rejected) AS rejected").
			Where("hour BETWEEN ? AND ?", cutoff, hour).
			Group("api_key_id").Scan(&rows).Error
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			result[r.APIKeyID] = merge(result[r.APIKeyID], r.Peak, r.Rejected)
		}
	}
	return result, nil
}

// Flush swaps the dirty buckets. A failed transaction is merged back into any
// increments accepted during the write. An unchanged live peak needs no rewrite.
func Flush() error {
	flushMu.Lock()
	defer flushMu.Unlock()
	mu.Lock()
	now := statsNow()
	hour := statHour(now)
	advanceLocked(hour)
	batch := pending
	pending = make(map[bucketKey]Metrics)
	mu.Unlock()

	cutoff := retentionCutoff(now)
	rows := make([]model.ConcurrencyStat, 0, len(batch))
	for k, m := range batch {
		if k.Hour >= cutoff {
			rows = append(rows, model.ConcurrencyStat{Hour: k.Hour, APIKeyID: k.APIKeyID, Peak: m.Peak, Rejected: m.Rejected})
		}
	}
	cleanup := lastCleanupHour != hour
	if len(rows) == 0 && !cleanup {
		return nil
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Hour != rows[j].Hour {
			return rows[i].Hour < rows[j].Hour
		}
		return rows[i].APIKeyID < rows[j].APIKeyID
	})
	gdb := statsDB()
	var err error
	if gdb == nil {
		err = errors.New("concurrency stats: database is not initialized")
	} else {
		err = gdb.Transaction(func(tx *gorm.DB) error {
			if len(rows) > 0 {
				if err := persist(tx, rows); err != nil {
					return err
				}
			}
			if cleanup {
				return tx.Where("hour < ?", cutoff).Delete(&model.ConcurrencyStat{}).Error
			}
			return nil
		})
	}
	if err != nil {
		mu.Lock()
		for _, r := range rows {
			k := bucketKey{r.Hour, r.APIKeyID}
			pending[k] = merge(pending[k], r.Peak, r.Rejected)
		}
		mu.Unlock()
		return err
	}
	lastCleanupHour = hour
	return nil
}

// persist 在事务内把增量合并到数据库：先保证桶行存在，再逐桶做峰值取大、拦截数累加的 UPDATE。
func persist(tx *gorm.DB, rows []model.ConcurrencyStat) error {
	seeds := make([]model.ConcurrencyStat, len(rows))
	for i := range rows {
		seeds[i] = model.ConcurrencyStat{Hour: rows[i].Hour, APIKeyID: rows[i].APIKeyID}
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(&seeds, 25).Error; err != nil {
		return err
	}
	for i := range rows {
		row := rows[i]
		if err := tx.Exec(concurrencyStatAddSQL, row.Peak, row.Peak, row.Rejected, row.Hour, row.APIKeyID).Error; err != nil {
			return err
		}
	}
	return nil
}

// concurrencyStatAddSQL 让峰值按小时取大、拦截数累加，SQLite/MySQL/Postgres 行为一致。
const concurrencyStatAddSQL = `UPDATE concurrency_stats SET
	peak = CASE WHEN peak < ? THEN ? ELSE peak END,
	rejected = rejected + ?
WHERE hour = ? AND api_key_id = ?`
