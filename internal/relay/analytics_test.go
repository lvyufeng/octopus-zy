package relay

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// routingStatsTestNow 是测试固定的当前时间，避免依赖真实时钟跨越小时边界。
var routingStatsTestNow = time.Date(2025, 3, 15, 12, 34, 56, 0, time.UTC)

// setupRoutingStatsTest 为每个测试准备独立的 SQLite 数据库，并重置内存聚合状态。
func setupRoutingStatsTest(t *testing.T) (*gorm.DB, string) {
	t.Helper()
	resetRoutingStatsStateForTest()
	routingStatsFlushInterval = time.Hour // 测试显式调用 FlushRoutingStats 控制落库时机

	path := filepath.Join(t.TempDir(), "routing-stats.db")
	gdb, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := gdb.AutoMigrate(&model.RoutingStat{}); err != nil {
		t.Fatalf("auto migrate routing stat: %v", err)
	}
	previousDB := routingStatsDB
	previousNow := routingStatsNow
	routingStatsDB = func() *gorm.DB { return gdb }
	routingStatsNow = func() time.Time { return routingStatsTestNow }
	t.Cleanup(func() {
		resetRoutingStatsStateForTest()
		routingStatsDB = previousDB
		routingStatsNow = previousNow
		if sqlDB, err := gdb.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return gdb, path
}

// resetRoutingStatsStateForTest 停止周期任务并清空内存聚合与清理标记。
func resetRoutingStatsStateForTest() {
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
	routingStatsFlushMu.Lock()
	routingStatsMu.Lock()
	routingStatsPending = make(map[routingStatKey]*model.RoutingStat)
	routingStatsLoopStop = nil
	routingStatsLoopDone = nil
	routingStatsMu.Unlock()
	routingStatsLastCleanupHour = 0
	routingStatsFlushMu.Unlock()
}

func routingStatsTestSample() RoutingSample {
	return RoutingSample{
		GroupID: 101, ChannelID: 102, ChannelKeyID: 103, ModelID: 104,
		Attempts: 1, Failures: 2, Retries: 3, Switches: 4, AfterSwitch: 5,
		WithUsage: 6, InputTokens: 7, CacheInput: 6, CachedTokens: 8, WriteTokens: 9,
		SwitchInput: 10, SwitchCached: 11, WaitMS: 12, RetryMS: 13,
		FirstMS: 14, FirstCount: 15, DurationMS: 16, Requests: 17,
		ClientErrors: 18, AuthErrors: 19, RateLimits: 20, Timeouts: 21,
		ServerErrors: 22, OtherErrors: 23, Cost: 1.5,
	}
}

func routingStatsTestStat(sample RoutingSample, hour int64) model.RoutingStat {
	return model.RoutingStat{
		Hour: hour, GroupID: sample.GroupID, ChannelID: sample.ChannelID,
		ChannelKeyID: sample.ChannelKeyID, ModelID: sample.ModelID,
		Attempts: sample.Attempts, Failures: sample.Failures, Retries: sample.Retries,
		Switches: sample.Switches, AfterSwitch: sample.AfterSwitch, WithUsage: sample.WithUsage,
		InputTokens: sample.InputTokens, CacheInput: sample.CacheInput, CachedTokens: sample.CachedTokens, WriteTokens: sample.WriteTokens,
		SwitchInput: sample.SwitchInput, SwitchCached: sample.SwitchCached, WaitMS: sample.WaitMS,
		RetryMS: sample.RetryMS, FirstMS: sample.FirstMS, FirstCount: sample.FirstCount,
		DurationMS: sample.DurationMS, Requests: sample.Requests, ClientErrors: sample.ClientErrors,
		AuthErrors: sample.AuthErrors, RateLimits: sample.RateLimits, Timeouts: sample.Timeouts,
		ServerErrors: sample.ServerErrors, OtherErrors: sample.OtherErrors, Cost: sample.Cost,
	}
}

func addRoutingStatsTestStats(a, b model.RoutingStat) model.RoutingStat {
	a.Attempts += b.Attempts
	a.Failures += b.Failures
	a.Retries += b.Retries
	a.Switches += b.Switches
	a.AfterSwitch += b.AfterSwitch
	a.WithUsage += b.WithUsage
	a.InputTokens += b.InputTokens
	a.CacheInput += b.CacheInput
	a.CachedTokens += b.CachedTokens
	a.WriteTokens += b.WriteTokens
	a.SwitchInput += b.SwitchInput
	a.SwitchCached += b.SwitchCached
	a.WaitMS += b.WaitMS
	a.RetryMS += b.RetryMS
	a.FirstMS += b.FirstMS
	a.FirstCount += b.FirstCount
	a.DurationMS += b.DurationMS
	a.Requests += b.Requests
	a.ClientErrors += b.ClientErrors
	a.AuthErrors += b.AuthErrors
	a.RateLimits += b.RateLimits
	a.Timeouts += b.Timeouts
	a.ServerErrors += b.ServerErrors
	a.OtherErrors += b.OtherErrors
	a.Cost += b.Cost
	return a
}

func TestRecordRoutingSampleAggregatesPending(t *testing.T) {
	gdb, _ := setupRoutingStatsTest(t)
	hour := routingStatHour(routingStatsTestNow)

	first := routingStatsTestSample()
	second := routingStatsTestSample()
	second.Switches = 0
	second.AfterSwitch = 0
	second.WaitMS = 0
	second.Cost = 0.25
	other := RoutingSample{
		GroupID: 101, ChannelID: 102, ChannelKeyID: 103, ModelID: 105,
		Attempts: 3, Requests: 3, Cost: 2,
	}

	RecordRoutingSample(first)
	RecordRoutingSample(second)
	RecordRoutingSample(other)

	rows, err := RoutingReport(24)
	if err != nil {
		t.Fatalf("report: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2: %+v", len(rows), rows)
	}
	expectedFirst := addRoutingStatsTestStats(routingStatsTestStat(first, hour), routingStatsTestStat(second, hour))
	expectedOther := routingStatsTestStat(other, hour)
	if !reflect.DeepEqual(rows[0], expectedFirst) {
		t.Fatalf("first row = %+v, want %+v", rows[0], expectedFirst)
	}
	if !reflect.DeepEqual(rows[1], expectedOther) {
		t.Fatalf("second row = %+v, want %+v", rows[1], expectedOther)
	}

	var count int64
	if err := gdb.Model(&model.RoutingStat{}).Count(&count).Error; err != nil {
		t.Fatalf("count persisted rows: %v", err)
	}
	if count != 0 {
		t.Fatalf("persisted rows before flush = %d, want 0", count)
	}
}

func TestFlushRoutingStatsPersistsAndAccumulates(t *testing.T) {
	gdb, _ := setupRoutingStatsTest(t)
	hour := routingStatHour(routingStatsTestNow)

	first := routingStatsTestSample()
	RecordRoutingSample(first)
	if err := FlushRoutingStats(); err != nil {
		t.Fatalf("flush first batch: %v", err)
	}

	var stored []model.RoutingStat
	if err := gdb.Find(&stored).Error; err != nil {
		t.Fatalf("load stored rows: %v", err)
	}
	if len(stored) != 1 {
		t.Fatalf("stored rows = %d, want 1", len(stored))
	}
	if stored[0].ID == 0 {
		t.Fatal("expected persisted row to have a primary key")
	}
	stored[0].ID = 0
	expected := routingStatsTestStat(first, hour)
	if !reflect.DeepEqual(stored[0], expected) {
		t.Fatalf("stored row = %+v, want %+v", stored[0], expected)
	}

	rows, err := RoutingReport(24)
	if err != nil {
		t.Fatalf("report after flush: %v", err)
	}
	if len(rows) != 1 || !reflect.DeepEqual(rows[0], expected) {
		t.Fatalf("report after flush = %+v, want [%+v]", rows, expected)
	}

	// 同一小时桶继续累加：未落库查询应合并数据库与内存，不重复计数。
	second := routingStatsTestSample()
	second.Attempts = 100
	second.Requests = 200
	second.InputTokens = 300
	second.Cost = 2.25
	RecordRoutingSample(second)
	expectedSum := addRoutingStatsTestStats(expected, routingStatsTestStat(second, hour))

	rows, err = RoutingReport(24)
	if err != nil {
		t.Fatalf("report with pending: %v", err)
	}
	if len(rows) != 1 || !reflect.DeepEqual(rows[0], expectedSum) {
		t.Fatalf("report with pending = %+v, want [%+v]", rows, expectedSum)
	}

	if err := FlushRoutingStats(); err != nil {
		t.Fatalf("flush second batch: %v", err)
	}
	stored = nil
	if err := gdb.Find(&stored).Error; err != nil {
		t.Fatalf("reload stored rows: %v", err)
	}
	if len(stored) != 1 {
		t.Fatalf("stored rows after second flush = %d, want 1", len(stored))
	}
	stored[0].ID = 0
	if !reflect.DeepEqual(stored[0], expectedSum) {
		t.Fatalf("stored row after second flush = %+v, want %+v", stored[0], expectedSum)
	}

	rows, err = RoutingReport(24)
	if err != nil {
		t.Fatalf("report after second flush: %v", err)
	}
	if len(rows) != 1 || !reflect.DeepEqual(rows[0], expectedSum) {
		t.Fatalf("report after second flush = %+v, want [%+v]", rows, expectedSum)
	}
}

func TestRoutingReportWindowClampingAndOrdering(t *testing.T) {
	gdb, _ := setupRoutingStatsTest(t)

	empty, err := RoutingReport(24)
	if err != nil {
		t.Fatalf("empty report: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty report = %#v, want non-nil empty slice", empty)
	}

	currentHour := routingStatHour(routingStatsTestNow)
	fixtures := []struct {
		hoursAgo int64
		group    int
	}{
		{0, 1},
		{1, 2},
		{23, 3},
		{24, 4},
		{25, 5},
		{47, 6},
		{719, 7},
		{720, 8},
	}
	for _, fixture := range fixtures {
		stat := model.RoutingStat{
			Hour:     currentHour - fixture.hoursAgo*routingStatsHourSeconds,
			GroupID:  fixture.group,
			Requests: int64(fixture.group),
		}
		if err := gdb.Create(&stat).Error; err != nil {
			t.Fatalf("insert fixture: %v", err)
		}
	}

	cases := []struct {
		name   string
		hours  int
		groups []int
	}{
		{"one hour", 1, []int{1}},
		// 默认 24 小时：含当前小时与 23 小时前，不含 24 小时前。
		{"zero defaults to 24", 0, []int{3, 2, 1}},
		{"negative defaults to 24", -3, []int{3, 2, 1}},
		{"explicit 24", 24, []int{3, 2, 1}},
		{"48 covers 47 hours ago", 48, []int{6, 5, 4, 3, 2, 1}},
		// 超过 30 天按 30 天处理：720 小时前不在窗口内。
		{"720 keeps 30 day window", 720, []int{7, 6, 5, 4, 3, 2, 1}},
		{"over 30 days clamps", 5000, []int{7, 6, 5, 4, 3, 2, 1}},
	}
	for _, tc := range cases {
		rows, err := RoutingReport(tc.hours)
		if err != nil {
			t.Fatalf("%s: report(%d): %v", tc.name, tc.hours, err)
		}
		got := make([]int, len(rows))
		for i, row := range rows {
			got[i] = row.GroupID
		}
		if !reflect.DeepEqual(got, tc.groups) {
			t.Fatalf("%s: report(%d) groups = %v, want %v", tc.name, tc.hours, got, tc.groups)
		}
	}
}

func TestFlushRoutingStatsPurgesExpiredHourlyBuckets(t *testing.T) {
	gdb, _ := setupRoutingStatsTest(t)
	currentHour := routingStatHour(routingStatsTestNow)

	// 边界：720 小时前的桶已超出 30 天窗口应删除，719 小时前是最旧保留桶。
	expiredHour := currentHour - routingStatsRetentionHours*routingStatsHourSeconds
	keptHour := currentHour - (routingStatsRetentionHours-1)*routingStatsHourSeconds
	fixtures := []model.RoutingStat{
		{Hour: expiredHour, GroupID: 1, Requests: 9},
		{Hour: keptHour, GroupID: 2, Requests: 8},
		{Hour: currentHour, GroupID: 3, Requests: 7},
	}
	for i := range fixtures {
		if err := gdb.Create(&fixtures[i]).Error; err != nil {
			t.Fatalf("insert fixture: %v", err)
		}
	}

	if err := FlushRoutingStats(); err != nil {
		t.Fatalf("flush with cleanup: %v", err)
	}

	var remaining []model.RoutingStat
	if err := gdb.Order("group_id").Find(&remaining).Error; err != nil {
		t.Fatalf("load remaining rows: %v", err)
	}
	if len(remaining) != 2 || remaining[0].GroupID != 2 || remaining[1].GroupID != 3 {
		t.Fatalf("remaining rows = %+v, want groups 2 and 3", remaining)
	}

	// 查询最多回看 30 天，不会返回保留窗口之外的数据。
	rows, err := RoutingReport(routingStatsRetentionHours + 100)
	if err != nil {
		t.Fatalf("report after cleanup: %v", err)
	}
	if len(rows) != 2 || rows[0].GroupID != 2 || rows[1].GroupID != 3 {
		t.Fatalf("report after cleanup = %+v, want groups 2 and 3", rows)
	}
}

func TestFlushRoutingStatsRestoresPendingOnFailure(t *testing.T) {
	gdb, path := setupRoutingStatsTest(t)
	RecordRoutingSample(RoutingSample{
		GroupID: 7, ChannelID: 8, ChannelKeyID: 9, ModelID: 10,
		Attempts: 5, Requests: 5, InputTokens: 11, Cost: 0.5,
	})

	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatalf("get sql db: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close sql db: %v", err)
	}
	if err := FlushRoutingStats(); err == nil {
		t.Fatal("expected flush to fail while database is closed")
	}

	reopened, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("reopen sqlite: %v", err)
	}
	routingStatsDB = func() *gorm.DB { return reopened }
	t.Cleanup(func() {
		if sqlDB, err := reopened.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	rows, err := RoutingReport(24)
	if err != nil {
		t.Fatalf("report after reopen: %v", err)
	}
	if len(rows) != 1 || rows[0].Attempts != 5 || rows[0].Requests != 5 || rows[0].Cost != 0.5 {
		t.Fatalf("pending sample not preserved across failed flush: %+v", rows)
	}

	if err := FlushRoutingStats(); err != nil {
		t.Fatalf("flush after reopen: %v", err)
	}
	var stored []model.RoutingStat
	if err := reopened.Find(&stored).Error; err != nil {
		t.Fatalf("load stored rows: %v", err)
	}
	if len(stored) != 1 || stored[0].Attempts != 5 || stored[0].Requests != 5 || stored[0].InputTokens != 11 {
		t.Fatalf("stored rows after retry flush = %+v, want single accumulated row", stored)
	}
}

func TestRecordRoutingSampleConcurrent(t *testing.T) {
	gdb, _ := setupRoutingStatsTest(t)
	hour := routingStatHour(routingStatsTestNow)

	const goroutines = 8
	const perGoroutine = 100
	const total = goroutines * perGoroutine
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perGoroutine; j++ {
				RecordRoutingSample(RoutingSample{
					GroupID: 1, ChannelID: 2, ChannelKeyID: 3, ModelID: 4,
					Attempts: 1, Requests: 1, InputTokens: 2, Cost: 0.5,
				})
			}
		}()
	}
	wg.Wait()

	check := func(rows []model.RoutingStat) {
		t.Helper()
		if len(rows) != 1 {
			t.Fatalf("rows = %d, want 1: %+v", len(rows), rows)
		}
		row := rows[0]
		if row.Hour != hour || row.Attempts != total || row.Requests != total ||
			row.InputTokens != 2*total || row.Cost != 0.5*total {
			t.Fatalf("row = %+v, want hour=%d attempts=%d requests=%d input_tokens=%d cost=%v",
				row, hour, total, total, 2*total, 0.5*total)
		}
	}

	rows, err := RoutingReport(24)
	if err != nil {
		t.Fatalf("report pending: %v", err)
	}
	check(rows)

	if err := FlushRoutingStats(); err != nil {
		t.Fatalf("flush: %v", err)
	}
	var stored []model.RoutingStat
	if err := gdb.Find(&stored).Error; err != nil {
		t.Fatalf("load stored rows: %v", err)
	}
	check(stored)

	rows, err = RoutingReport(24)
	if err != nil {
		t.Fatalf("report after flush: %v", err)
	}
	check(rows)
}

func TestRoutingReportWithoutDatabaseIncludesPending(t *testing.T) {
	resetRoutingStatsStateForTest()
	routingStatsFlushInterval = time.Hour
	previousDB := routingStatsDB
	previousNow := routingStatsNow
	routingStatsDB = func() *gorm.DB { return nil }
	routingStatsNow = func() time.Time { return routingStatsTestNow }
	t.Cleanup(func() {
		resetRoutingStatsStateForTest()
		routingStatsDB = previousDB
		routingStatsNow = previousNow
	})

	hour := routingStatHour(routingStatsTestNow)
	RecordRoutingSample(RoutingSample{
		GroupID: 1, ChannelID: 2, ChannelKeyID: 3, ModelID: 4,
		Attempts: 2, Requests: 2, Cost: 1.25,
	})
	rows, err := RoutingReport(0)
	if err != nil {
		t.Fatalf("report without database: %v", err)
	}
	expected := model.RoutingStat{
		Hour: hour, GroupID: 1, ChannelID: 2, ChannelKeyID: 3, ModelID: 4,
		Attempts: 2, Requests: 2, Cost: 1.25,
	}
	if len(rows) != 1 || !reflect.DeepEqual(rows[0], expected) {
		t.Fatalf("rows = %+v, want [%+v]", rows, expected)
	}
}

func TestRoutingStatJSONShape(t *testing.T) {
	stat := model.RoutingStat{
		ID: 99, Hour: 1700000000,
		GroupID: 1, ChannelID: 2, ChannelKeyID: 3, ModelID: 4,
		Attempts: 5, Failures: 6, Retries: 7, Switches: 8, AfterSwitch: 9,
		WithUsage: 10, InputTokens: 11, CacheInput: 8, CachedTokens: 12, WriteTokens: 13,
		SwitchInput: 14, SwitchCached: 15, WaitMS: 16, RetryMS: 17,
		FirstMS: 18, FirstCount: 19, DurationMS: 20, Requests: 21,
		ClientErrors: 22, AuthErrors: 23, RateLimits: 24, Timeouts: 25,
		ServerErrors: 26, OtherErrors: 27, Cost: 28.5,
	}
	raw, err := json.Marshal(stat)
	if err != nil {
		t.Fatalf("marshal routing stat: %v", err)
	}
	var got map[string]float64
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal routing stat: %v", err)
	}
	want := map[string]float64{
		"hour": 1700000000, "group_id": 1, "channel_id": 2, "channel_key_id": 3, "model_id": 4,
		"attempts": 5, "failures": 6, "retries": 7, "switches": 8, "after_switch": 9,
		"with_usage": 10, "upstream_status": 0, "input_tokens": 11, "cache_input": 8, "cached_tokens": 12, "write_tokens": 13,
		"switch_input": 14, "switch_cached": 15, "wait_ms": 16, "retry_ms": 17,
		"first_ms": 18, "first_count": 19, "duration_ms": 20, "requests": 21,
		"client_errors": 22, "auth_errors": 23, "rate_limits": 24, "timeouts": 25,
		"server_errors": 26, "other_errors": 27, "cost": 28.5,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("json fields = %v, want %v", got, want)
	}
}

func TestRoutingHourlyBucketBoundaries(t *testing.T) {
	zone := time.FixedZone("UTC+8", 8*3600)
	ts := time.Date(2024, 5, 6, 7, 59, 59, 999, zone) // 2024-05-05 23:59:59.000000999 UTC
	wantHour := time.Date(2024, 5, 5, 23, 0, 0, 0, time.UTC).Unix()
	if got := routingStatHour(ts); got != wantHour {
		t.Fatalf("routingStatHour = %d, want %d", got, wantHour)
	}
	if got := routingStatsWindowStart(ts, 24); got != wantHour-23*routingStatsHourSeconds {
		t.Fatalf("routingStatsWindowStart(24) = %d, want %d", got, wantHour-23*routingStatsHourSeconds)
	}
	// 保留窗口恰为 30*24 个小时桶，含当前小时。
	if got := routingStatsRetentionCutoff(ts); got != wantHour-(routingStatsRetentionHours-1)*routingStatsHourSeconds {
		t.Fatalf("routingStatsRetentionCutoff = %d, want %d", got, wantHour-(routingStatsRetentionHours-1)*routingStatsHourSeconds)
	}
}
