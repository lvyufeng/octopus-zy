package concurrency

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type statsTestClock struct{ now time.Time }

func (c *statsTestClock) Now() time.Time { return c.now }

func (c *statsTestClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

var statsTestBaseTime = time.Date(2025, 3, 15, 12, 34, 56, 0, time.UTC)

// setupStatsTest 为每个测试准备独立的 SQLite 数据库、固定时钟与干净的内存聚合状态。
func setupStatsTest(t *testing.T) (*gorm.DB, string, *statsTestClock) {
	t.Helper()
	resetStatsStateForTest()
	path := filepath.Join(t.TempDir(), "concurrency-stats.db")
	gdb, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := gdb.AutoMigrate(&model.ConcurrencyStat{}); err != nil {
		t.Fatalf("auto migrate concurrency stat: %v", err)
	}
	clock := &statsTestClock{now: statsTestBaseTime}
	previousDB, previousNow := statsDB, statsNow
	statsDB = func() *gorm.DB { return gdb }
	statsNow = clock.Now
	t.Cleanup(func() {
		resetStatsStateForTest()
		statsDB, statsNow = previousDB, previousNow
		if sqlDB, err := gdb.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return gdb, path, clock
}

// resetStatsStateForTest 清空全部内存状态；测试中也用于模拟进程重启。
func resetStatsStateForTest() {
	flushMu.Lock()
	mu.Lock()
	currentHour = 0
	active = make(map[int]int)
	hourPeak = make(map[int]int)
	pending = make(map[bucketKey]Metrics)
	lastCleanupHour = 0
	mu.Unlock()
	flushMu.Unlock()
}

func TestTryAcquireReleaseAndLocalLimitRejection(t *testing.T) {
	setupStatsTest(t)

	if !TryAcquire(1, 2) || !TryAcquire(1, 2) {
		t.Fatal("expected first two requests within limit to be admitted")
	}
	if TryAcquire(1, 2) {
		t.Fatal("expected request over local limit to be rejected")
	}
	if got := Active(1); got != 2 {
		t.Fatalf("active = %d, want 2", got)
	}

	// 0 与负数均视为不限制，并同样记录实际接纳的峰值。
	for i := 0; i < 3; i++ {
		if !TryAcquire(2, 0) {
			t.Fatalf("unlimited acquire %d rejected", i)
		}
	}
	if !TryAcquire(2, -1) {
		t.Fatal("negative limit should behave as unlimited")
	}
	if got := Active(2); got != 4 {
		t.Fatalf("unlimited active = %d, want 4", got)
	}

	metrics, err := Report(24)
	if err != nil {
		t.Fatalf("report: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 2, Peak: 2, Rejected: 1}) {
		t.Fatalf("key 1 metrics = %+v, want active=2 peak=2 rejected=1", got)
	}
	if got := metrics[2]; got != (Metrics{Active: 4, Peak: 4, Rejected: 0}) {
		t.Fatalf("key 2 metrics = %+v, want active=4 peak=4 rejected=0", got)
	}

	Release(1)
	Release(1)
	Release(1) // 重复释放不产生负数。
	for i := 0; i < 4; i++ {
		Release(2)
	}
	if got := Active(1); got != 0 {
		t.Fatalf("active after release = %d, want 0", got)
	}
	if got := Active(2); got != 0 {
		t.Fatalf("unlimited active after release = %d, want 0", got)
	}

	// 释放后峰值与拦截次数保持。
	metrics, err = Report(24)
	if err != nil {
		t.Fatalf("report after release: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 0, Peak: 2, Rejected: 1}) {
		t.Fatalf("key 1 metrics after release = %+v", got)
	}
	if got := metrics[2]; got != (Metrics{Active: 0, Peak: 4, Rejected: 0}) {
		t.Fatalf("key 2 metrics after release = %+v", got)
	}
}

func TestReportAcrossHoursRecordsContinuousSSEPeak(t *testing.T) {
	gdb, _, clock := setupStatsTest(t)
	hour0 := statHour(clock.Now())
	hour2 := hour0 + 2*hourSeconds

	if !TryAcquire(1, 2) || !TryAcquire(1, 2) {
		t.Fatal("expected key 1 within limit")
	}
	if TryAcquire(1, 2) {
		t.Fatal("expected key 1 rejected over limit")
	}
	if !TryAcquire(2, 0) {
		t.Fatal("expected key 2 admitted")
	}

	// 不释放即跨小时：持续活跃的请求必须在新小时记录峰值，旧小时拦截不串入新小时。
	clock.Advance(time.Hour)
	metrics, err := Report(1)
	if err != nil {
		t.Fatalf("report current hour: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 2, Peak: 2, Rejected: 0}) {
		t.Fatalf("key 1 current hour = %+v, want active=2 peak=2 rejected=0", got)
	}
	if got := metrics[2]; got != (Metrics{Active: 1, Peak: 1, Rejected: 0}) {
		t.Fatalf("key 2 current hour = %+v, want active=1 peak=1 rejected=0", got)
	}
	metrics, err = Report(2)
	if err != nil {
		t.Fatalf("report two hours: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 2, Peak: 2, Rejected: 1}) {
		t.Fatalf("key 1 two hours = %+v, want active=2 peak=2 rejected=1", got)
	}

	// 再跨一小时，在边界后释放：释放前仍在执行，新小时仍应保留跨小时峰值。
	clock.Advance(time.Hour)
	Release(1)
	Release(1)
	Release(2)
	metrics, err = Report(3)
	if err != nil {
		t.Fatalf("report three hours: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 0, Peak: 2, Rejected: 1}) {
		t.Fatalf("key 1 three hours = %+v, want active=0 peak=2 rejected=1", got)
	}
	if got := metrics[2]; got != (Metrics{Active: 0, Peak: 1, Rejected: 0}) {
		t.Fatalf("key 2 three hours = %+v, want active=0 peak=1 rejected=0", got)
	}

	if err := Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}
	var rows []model.ConcurrencyStat
	if err := gdb.Order("api_key_id, hour").Find(&rows).Error; err != nil {
		t.Fatalf("load stored rows: %v", err)
	}
	if len(rows) != 6 {
		t.Fatalf("stored rows = %d, want 3 hours x 2 keys: %+v", len(rows), rows)
	}
	seen := make(map[bucketKey]model.ConcurrencyStat, len(rows))
	for _, row := range rows {
		seen[bucketKey{Hour: row.Hour, APIKeyID: row.APIKeyID}] = row
	}
	for hour := hour0; hour <= hour2; hour += hourSeconds {
		key1, ok := seen[bucketKey{Hour: hour, APIKeyID: 1}]
		if !ok || key1.Peak != 2 {
			t.Fatalf("key 1 hour %d = %+v, want peak 2", hour, key1)
		}
		wantRejected := int64(0)
		if hour == hour0 {
			wantRejected = 1
		}
		if key1.Rejected != wantRejected {
			t.Fatalf("key 1 hour %d rejected = %d, want %d", hour, key1.Rejected, wantRejected)
		}
		key2, ok := seen[bucketKey{Hour: hour, APIKeyID: 2}]
		if !ok || key2.Peak != 1 || key2.Rejected != 0 {
			t.Fatalf("key 2 hour %d = %+v, want peak 1 rejected 0", hour, key2)
		}
	}
}

func TestReportWindowClampingAndRetentionCleanup(t *testing.T) {
	gdb, _, clock := setupStatsTest(t)
	current := statHour(clock.Now())
	fixtures := []struct {
		hoursAgo int64
		keyID    int
	}{
		{0, 1}, {1, 2}, {23, 3}, {24, 4}, {719, 5}, {720, 6},
	}
	for _, fixture := range fixtures {
		row := model.ConcurrencyStat{
			Hour:     current - fixture.hoursAgo*hourSeconds,
			APIKeyID: fixture.keyID,
			Peak:     fixture.keyID,
			Rejected: int64(fixture.keyID),
		}
		if err := gdb.Create(&row).Error; err != nil {
			t.Fatalf("insert fixture: %v", err)
		}
	}

	// 落库触发 30 天清理：720 小时前的桶删除，719 小时前为最旧保留桶。
	if err := Flush(); err != nil {
		t.Fatalf("flush with cleanup: %v", err)
	}
	var remaining int64
	if err := gdb.Model(&model.ConcurrencyStat{}).Count(&remaining).Error; err != nil {
		t.Fatalf("count remaining rows: %v", err)
	}
	if remaining != 5 {
		t.Fatalf("remaining rows = %d, want 5", remaining)
	}

	cases := []struct {
		name  string
		hours int
		keys  []int
	}{
		{"one hour", 1, []int{1}},
		{"zero defaults to 24", 0, []int{1, 2, 3}},
		{"negative defaults to 24", -3, []int{1, 2, 3}},
		{"explicit 24", 24, []int{1, 2, 3}},
		{"720 keeps 30 day window", 720, []int{1, 2, 3, 4, 5}},
		{"over 30 days clamps", 5000, []int{1, 2, 3, 4, 5}},
	}
	for _, tc := range cases {
		metrics, err := Report(tc.hours)
		if err != nil {
			t.Fatalf("%s: report(%d): %v", tc.name, tc.hours, err)
		}
		if len(metrics) != len(tc.keys) {
			t.Fatalf("%s: report(%d) keys = %v, want %v", tc.name, tc.hours, metrics, tc.keys)
		}
		for _, key := range tc.keys {
			got, ok := metrics[key]
			if !ok {
				t.Fatalf("%s: report(%d) missing key %d: %v", tc.name, tc.hours, key, metrics)
			}
			if got.Peak != key || got.Rejected != int64(key) || got.Active != 0 {
				t.Fatalf("%s: report(%d) key %d = %+v", tc.name, tc.hours, key, got)
			}
		}
	}
}

func TestFlushPersistsPeakMaxAndRejectedSumWithoutDuplicates(t *testing.T) {
	gdb, _, _ := setupStatsTest(t)

	TryAcquire(1, 2)
	TryAcquire(1, 2)
	if TryAcquire(1, 2) {
		t.Fatal("expected local limit rejection")
	}
	if err := Flush(); err != nil {
		t.Fatalf("flush first: %v", err)
	}
	metrics, err := Report(24)
	if err != nil {
		t.Fatalf("report after first flush: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 2, Peak: 2, Rejected: 1}) {
		t.Fatalf("key 1 after first flush = %+v, want active=2 peak=2 rejected=1", got)
	}

	// 释放后再次刷新：峰值不能被较小活跃数拉低，拦截数不能重复累加。
	Release(1)
	if err := Flush(); err != nil {
		t.Fatalf("flush second: %v", err)
	}
	metrics, err = Report(24)
	if err != nil {
		t.Fatalf("report after second flush: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 1, Peak: 2, Rejected: 1}) {
		t.Fatalf("key 1 after second flush = %+v, want active=1 peak=2 rejected=1", got)
	}

	// 同一小时限额收紧后继续拦截：内存合并报表与落库累加都不得重复旧批次。
	if TryAcquire(1, 1) || TryAcquire(1, 1) {
		t.Fatal("expected rejections after tightening limit")
	}
	metrics, err = Report(24)
	if err != nil {
		t.Fatalf("report with pending: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 1, Peak: 2, Rejected: 3}) {
		t.Fatalf("key 1 with pending = %+v, want active=1 peak=2 rejected=3", got)
	}
	if err := Flush(); err != nil {
		t.Fatalf("flush third: %v", err)
	}
	metrics, err = Report(24)
	if err != nil {
		t.Fatalf("report after third flush: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 1, Peak: 2, Rejected: 3}) {
		t.Fatalf("key 1 after third flush = %+v, want active=1 peak=2 rejected=3", got)
	}

	var rows []model.ConcurrencyStat
	if err := gdb.Find(&rows).Error; err != nil {
		t.Fatalf("load stored rows: %v", err)
	}
	if len(rows) != 1 || rows[0].APIKeyID != 1 || rows[0].Peak != 2 || rows[0].Rejected != 3 {
		t.Fatalf("stored rows = %+v, want single key 1 row with peak 2 rejected 3", rows)
	}
}

func TestRestartRestoresPersistedPeakAndRejected(t *testing.T) {
	gdb, _, _ := setupStatsTest(t)

	TryAcquire(1, 2)
	TryAcquire(1, 2)
	if TryAcquire(1, 2) {
		t.Fatal("expected local limit rejection")
	}
	if err := Flush(); err != nil {
		t.Fatalf("flush before restart: %v", err)
	}

	// 模拟进程重启：清空内存实时状态，只保留数据库。
	resetStatsStateForTest()
	if got := Active(1); got != 0 {
		t.Fatalf("active after restart = %d, want 0", got)
	}
	metrics, err := Report(24)
	if err != nil {
		t.Fatalf("report after restart: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 0, Peak: 2, Rejected: 1}) {
		t.Fatalf("key 1 after restart = %+v, want active=0 peak=2 rejected=1", got)
	}

	// 重启后同一小时继续观测：峰值与原值取大，拦截数累加。
	if !TryAcquire(1, 1) {
		t.Fatal("expected first post-restart request admitted")
	}
	if TryAcquire(1, 1) {
		t.Fatal("expected post-restart rejection")
	}
	metrics, err = Report(24)
	if err != nil {
		t.Fatalf("report after new hour activity: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 1, Peak: 2, Rejected: 2}) {
		t.Fatalf("key 1 after restart activity = %+v, want active=1 peak=2 rejected=2", got)
	}
	if err := Flush(); err != nil {
		t.Fatalf("flush after restart: %v", err)
	}
	metrics, err = Report(24)
	if err != nil {
		t.Fatalf("report after post-restart flush: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 1, Peak: 2, Rejected: 2}) {
		t.Fatalf("key 1 after post-restart flush = %+v, want active=1 peak=2 rejected=2", got)
	}

	var rows []model.ConcurrencyStat
	if err := gdb.Find(&rows).Error; err != nil {
		t.Fatalf("load stored rows: %v", err)
	}
	if len(rows) != 1 || rows[0].Peak != 2 || rows[0].Rejected != 2 {
		t.Fatalf("stored rows = %+v, want single row peak 2 rejected 2", rows)
	}
}

func TestFlushRestoresPendingOnFailureAndRetries(t *testing.T) {
	gdb, path, _ := setupStatsTest(t)

	TryAcquire(1, 2)
	TryAcquire(1, 2)
	if TryAcquire(1, 2) {
		t.Fatal("expected local limit rejection")
	}

	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatalf("get sql db: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close sql db: %v", err)
	}
	if err := Flush(); err == nil {
		t.Fatal("expected flush to fail while database is closed")
	}
	// 失败合回后继续在内存累计一次新的拦截，重试时两者都应保留且不重复。
	if TryAcquire(1, 2) {
		t.Fatal("expected rejection while still at limit")
	}

	reopened, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("reopen sqlite: %v", err)
	}
	statsDB = func() *gorm.DB { return reopened }
	t.Cleanup(func() {
		if sqlDB, err := reopened.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	metrics, err := Report(24)
	if err != nil {
		t.Fatalf("report after reopen: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 2, Peak: 2, Rejected: 2}) {
		t.Fatalf("key 1 after failed flush = %+v, want active=2 peak=2 rejected=2", got)
	}
	if err := Flush(); err != nil {
		t.Fatalf("flush after reopen: %v", err)
	}
	metrics, err = Report(24)
	if err != nil {
		t.Fatalf("report after retry flush: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 2, Peak: 2, Rejected: 2}) {
		t.Fatalf("key 1 after retry flush = %+v, want active=2 peak=2 rejected=2", got)
	}

	// 已成功落库后再新增拦截，第二次失败合回不能与库内旧值重复累加。
	if TryAcquire(1, 2) {
		t.Fatal("expected rejection at limit")
	}
	sqlDB, err = reopened.DB()
	if err != nil {
		t.Fatalf("get reopened sql db: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close reopened sql db: %v", err)
	}
	if err := Flush(); err == nil {
		t.Fatal("expected second flush to fail while database is closed")
	}

	reopenedAgain, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("reopen sqlite again: %v", err)
	}
	statsDB = func() *gorm.DB { return reopenedAgain }
	t.Cleanup(func() {
		if sqlDB, err := reopenedAgain.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	metrics, err = Report(24)
	if err != nil {
		t.Fatalf("report after second reopen: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 2, Peak: 2, Rejected: 3}) {
		t.Fatalf("key 1 after second failed flush = %+v, want active=2 peak=2 rejected=3", got)
	}
	if err := Flush(); err != nil {
		t.Fatalf("flush after second reopen: %v", err)
	}
	metrics, err = Report(24)
	if err != nil {
		t.Fatalf("report after second retry flush: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 2, Peak: 2, Rejected: 3}) {
		t.Fatalf("key 1 after second retry flush = %+v, want active=2 peak=2 rejected=3", got)
	}

	var rows []model.ConcurrencyStat
	if err := reopenedAgain.Find(&rows).Error; err != nil {
		t.Fatalf("load stored rows: %v", err)
	}
	if len(rows) != 1 || rows[0].Peak != 2 || rows[0].Rejected != 3 {
		t.Fatalf("stored rows = %+v, want single row peak 2 rejected 3", rows)
	}
}

func TestReportWithoutDatabaseAndFlushFailureKeepPending(t *testing.T) {
	resetStatsStateForTest()
	clock := &statsTestClock{now: statsTestBaseTime}
	previousDB, previousNow := statsDB, statsNow
	statsDB = func() *gorm.DB { return nil }
	statsNow = clock.Now
	t.Cleanup(func() {
		resetStatsStateForTest()
		statsDB, statsNow = previousDB, previousNow
	})

	TryAcquire(1, 0)
	TryAcquire(1, 0)
	metrics, err := Report(24)
	if err != nil {
		t.Fatalf("report without database: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 2, Peak: 2, Rejected: 0}) {
		t.Fatalf("key 1 without database = %+v, want active=2 peak=2 rejected=0", got)
	}
	if err := Flush(); err == nil {
		t.Fatal("expected flush without database to fail")
	}
	metrics, err = Report(24)
	if err != nil {
		t.Fatalf("report after failed flush without database: %v", err)
	}
	if got := metrics[1]; got != (Metrics{Active: 2, Peak: 2, Rejected: 0}) {
		t.Fatalf("key 1 after failed flush = %+v, want active=2 peak=2 rejected=0", got)
	}

	// 数据库就绪后重试落库，保留此前内存增量。
	gdb, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "late.db")), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("open late sqlite: %v", err)
	}
	if err := gdb.AutoMigrate(&model.ConcurrencyStat{}); err != nil {
		t.Fatalf("auto migrate late sqlite: %v", err)
	}
	statsDB = func() *gorm.DB { return gdb }
	t.Cleanup(func() {
		if sqlDB, err := gdb.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	if err := Flush(); err != nil {
		t.Fatalf("flush after database ready: %v", err)
	}
	var rows []model.ConcurrencyStat
	if err := gdb.Find(&rows).Error; err != nil {
		t.Fatalf("load late stored rows: %v", err)
	}
	if len(rows) != 1 || rows[0].APIKeyID != 1 || rows[0].Peak != 2 || rows[0].Rejected != 0 {
		t.Fatalf("late stored rows = %+v, want key 1 peak 2", rows)
	}
}

func TestConcurrentAcquireReleaseFlushAndReport(t *testing.T) {
	gdb, _, _ := setupStatsTest(t)

	const (
		goroutines = 8
		iterations = 60
		limit      = 4
	)
	var (
		wg        sync.WaitGroup
		counterMu sync.Mutex
		accepted  int
		rejected  int
	)
	stop := make(chan struct{})
	var observer sync.WaitGroup
	observer.Add(2)
	go func() {
		defer observer.Done()
		for {
			select {
			case <-stop:
				return
			default:
				if err := Flush(); err != nil {
					t.Errorf("concurrent flush: %v", err)
					return
				}
			}
		}
	}()
	go func() {
		defer observer.Done()
		for {
			select {
			case <-stop:
				return
			default:
				if _, err := Report(24); err != nil {
					t.Errorf("concurrent report: %v", err)
					return
				}
			}
		}
	}()

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				if TryAcquire(1, limit) {
					counterMu.Lock()
					accepted++
					counterMu.Unlock()
					time.Sleep(time.Microsecond)
					Release(1)
					continue
				}
				counterMu.Lock()
				rejected++
				counterMu.Unlock()
			}
		}()
	}
	wg.Wait()
	close(stop)
	observer.Wait()

	if accepted+rejected != goroutines*iterations || accepted == 0 {
		t.Fatalf("accepted=%d rejected=%d, want total %d with some accepted", accepted, rejected, goroutines*iterations)
	}
	if err := Flush(); err != nil {
		t.Fatalf("final flush: %v", err)
	}
	metrics, err := Report(24)
	if err != nil {
		t.Fatalf("final report: %v", err)
	}
	if got := Active(1); got != 0 {
		t.Fatalf("active after all releases = %d, want 0", got)
	}
	got := metrics[1]
	if got.Active != 0 {
		t.Fatalf("reported active = %d, want 0", got.Active)
	}
	if got.Peak <= 0 || got.Peak > limit {
		t.Fatalf("reported peak = %d, want 1..%d", got.Peak, limit)
	}
	if got.Rejected != int64(rejected) {
		t.Fatalf("reported rejected = %d, want %d", got.Rejected, rejected)
	}

	var rows []model.ConcurrencyStat
	if err := gdb.Find(&rows).Error; err != nil {
		t.Fatalf("load stored rows: %v", err)
	}
	if len(rows) != 1 || rows[0].Rejected != int64(rejected) || rows[0].Peak != got.Peak {
		t.Fatalf("stored rows = %+v, want single row peak %d rejected %d", rows, got.Peak, rejected)
	}
}

func TestStatHourUTCRolloverAndWindowBoundaries(t *testing.T) {
	zone := time.FixedZone("UTC+8", 8*3600)
	ts := time.Date(2024, 5, 6, 7, 59, 59, 999, zone) // 2024-05-05 23:59:59.000000999 UTC
	wantHour := time.Date(2024, 5, 5, 23, 0, 0, 0, time.UTC).Unix()
	if got := statHour(ts); got != wantHour {
		t.Fatalf("statHour = %d, want %d", got, wantHour)
	}
	if got := windowStart(ts, 24); got != wantHour-23*hourSeconds {
		t.Fatalf("windowStart(24) = %d, want %d", got, wantHour-23*hourSeconds)
	}
	if got := retentionCutoff(ts); got != wantHour-(retentionHours-1)*hourSeconds {
		t.Fatalf("retentionCutoff = %d, want %d", got, wantHour-(retentionHours-1)*hourSeconds)
	}
}

func TestSkippedHoursAndUnchangedPeak(t *testing.T) {
	gdb, _, clock := setupStatsTest(t)
	TryAcquire(7, 0)
	if err := Flush(); err != nil {
		t.Fatal(err)
	}
	clock.Advance(3 * time.Hour)
	Release(7)
	if err := Flush(); err != nil {
		t.Fatal(err)
	}
	var buckets []model.ConcurrencyStat
	if err := gdb.Order("hour").Find(&buckets).Error; err != nil {
		t.Fatal(err)
	}
	if len(buckets) != 4 {
		t.Fatalf("expected 4 hourly buckets, got %d", len(buckets))
	}
	for i, b := range buckets {
		if b.Hour != statHour(statsTestBaseTime)+int64(i)*hourSeconds || b.Peak != 1 || b.Rejected != 0 {
			t.Fatalf("incorrect hourly bucket: %+v", b)
		}
	}
	TryAcquire(7, 0)
	if len(pending) != 0 {
		t.Fatal("unchanged peak should not trigger a write")
	}
	Release(7)
}
