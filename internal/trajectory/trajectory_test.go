package trajectory

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testConfig(dir string) Config {
	return Config{Enabled: true, Dir: dir, MaxSizeMB: 64}
}

func testInput(sessionID string) Input {
	headers := http.Header{}
	headers.Set(SessionHeader, sessionID)
	return Input{
		RequestBody:  []byte(`{"model":"claude-opus-5","messages":[{"role":"user","content":"hi"}]}`),
		ResponseBody: []byte(`{"id":"msg_1","role":"assistant","content":[{"type":"text","text":"hello"}]}`),
		Headers:      headers,
		FlowID:       "flow-1",
		Duration:     1500 * time.Millisecond,
	}
}

func readLines(t *testing.T, path string) []Record {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var records []Record
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var rec Record
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("line is not valid json: %v (line=%s)", err, line)
		}
		records = append(records, rec)
	}
	return records
}

func TestSanitizeSessionIDBlocksTraversal(t *testing.T) {
	cases := []struct{ in, want string }{
		{"abc-123_XYZ", "abc-123_XYZ"},
		{"../../etc/passwd", "etcpasswd"},
		{"..%2f..%2froot", "2f2froot"},
		{"a/b\\c", "abc"},
		{"", ""},
		{"///", ""},
		{strings.Repeat("a", sessionIDMaxLen+50), strings.Repeat("a", sessionIDMaxLen)},
	}
	for _, tc := range cases {
		if got := sanitizeSessionID(tc.in); got != tc.want {
			t.Errorf("sanitizeSessionID(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestWriteStaysInsideSessionsDir(t *testing.T) {
	dir := t.TempDir()
	w := NewWriter()

	in := testInput("../../escape")
	if err := w.Write(testConfig(dir), in); err != nil {
		t.Fatalf("Write: %v", err)
	}

	// 目录外不应该出现任何文件。
	if _, err := os.Stat(filepath.Join(dir, "..", "escape")); err == nil {
		t.Fatal("file escaped the trajectory dir")
	}

	matches, err := filepath.Glob(filepath.Join(SessionsDir(dir), sessionGlob))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		t.Fatalf("expected 1 session file, got %d (%v)", len(matches), matches)
	}
	if base := filepath.Base(matches[0]); base != "session_escape.jsonl" {
		t.Errorf("unexpected file name %q", base)
	}
}

func TestWriteRecordShape(t *testing.T) {
	dir := t.TempDir()
	w := NewWriter()

	if err := w.Write(testConfig(dir), testInput("sess-a")); err != nil {
		t.Fatalf("Write: %v", err)
	}

	records := readLines(t, filepath.Join(SessionsDir(dir), "session_sess-a.jsonl"))
	if len(records) != 1 {
		t.Fatalf("expected 1 record, got %d", len(records))
	}

	rec := records[0]
	if rec.FlowID != "flow-1" {
		t.Errorf("flow_id = %q, want flow-1", rec.FlowID)
	}
	// duration 以秒为单位，与 mitmproxy 产物一致。
	if rec.Duration != 1.5 {
		t.Errorf("duration = %v, want 1.5", rec.Duration)
	}

	// request/response 必须是嵌套对象而不是被转义的字符串。
	var req map[string]any
	if err := json.Unmarshal(rec.Request, &req); err != nil {
		t.Fatalf("request is not an object: %v", err)
	}
	if req["model"] != "claude-opus-5" {
		t.Errorf("request.model = %v", req["model"])
	}
	var res map[string]any
	if err := json.Unmarshal(rec.Response, &res); err != nil {
		t.Fatalf("response is not an object: %v", err)
	}
	if res["id"] != "msg_1" {
		t.Errorf("response.id = %v", res["id"])
	}
}

func TestWriteAppendsAndSeparatesSessions(t *testing.T) {
	dir := t.TempDir()
	w := NewWriter()
	cfg := testConfig(dir)

	for range 3 {
		if err := w.Write(cfg, testInput("sess-a")); err != nil {
			t.Fatalf("Write: %v", err)
		}
	}
	if err := w.Write(cfg, testInput("sess-b")); err != nil {
		t.Fatalf("Write: %v", err)
	}

	if got := len(readLines(t, filepath.Join(SessionsDir(dir), "session_sess-a.jsonl"))); got != 3 {
		t.Errorf("sess-a lines = %d, want 3", got)
	}
	if got := len(readLines(t, filepath.Join(SessionsDir(dir), "session_sess-b.jsonl"))); got != 1 {
		t.Errorf("sess-b lines = %d, want 1", got)
	}
}

func TestWriteSkipConditions(t *testing.T) {
	dir := t.TempDir()
	w := NewWriter()
	cfg := testConfig(dir)

	noHeader := testInput("sess-a")
	noHeader.Headers = http.Header{}

	emptyResponse := testInput("sess-a")
	emptyResponse.ResponseBody = nil

	disabled := testConfig(dir)
	disabled.Enabled = false

	cases := []struct {
		name string
		cfg  Config
		in   Input
	}{
		{"disabled", disabled, testInput("sess-a")},
		{"no session header", cfg, noHeader},
		{"empty response", cfg, emptyResponse},
	}
	for _, tc := range cases {
		if err := w.Write(tc.cfg, tc.in); err != nil {
			t.Errorf("%s: unexpected error %v", tc.name, err)
		}
	}

	matches, _ := filepath.Glob(filepath.Join(SessionsDir(dir), sessionGlob))
	if len(matches) != 0 {
		t.Errorf("expected no files written, got %v", matches)
	}
}

func TestWriteRejectsInvalidJSON(t *testing.T) {
	dir := t.TempDir()
	w := NewWriter()

	in := testInput("sess-a")
	in.ResponseBody = []byte(`{"truncated":`)

	if err := w.Write(testConfig(dir), in); err == nil {
		t.Fatal("expected error for invalid response json")
	}

	matches, _ := filepath.Glob(filepath.Join(SessionsDir(dir), sessionGlob))
	if len(matches) != 0 {
		t.Errorf("no file should be created for invalid json, got %v", matches)
	}
}

func TestQuotaStopsWritingAndReportsOnce(t *testing.T) {
	dir := t.TempDir()
	w := NewWriter()

	// 1MB 上限，用大 payload 快速触顶。
	cfg := Config{Enabled: true, Dir: dir, MaxSizeMB: 1}
	big := testInput("sess-big")
	big.ResponseBody = []byte(`{"text":"` + strings.Repeat("x", 200*1024) + `"}`)

	var quotaErrs int
	for range 12 {
		err := w.Write(cfg, big)
		if err != nil && IsQuotaExceeded(err) {
			quotaErrs++
		} else if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	}

	if quotaErrs == 0 {
		t.Fatal("expected quota to be enforced")
	}

	size, err := dirSize(dir)
	if err != nil {
		t.Fatal(err)
	}
	if size > 2*1024*1024 {
		t.Errorf("dir grew to %d bytes despite 1MB quota", size)
	}
}

func TestQuotaPrunesOldestArchiveToMakeRoom(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(ArchivesDir(dir), 0o755); err != nil {
		t.Fatal(err)
	}

	// 放两个归档占满配额，最旧的应当先被删。
	payload := make([]byte, 600*1024)
	for _, name := range []string{"2026-01-01.tar.gz", "2026-06-01.tar.gz"} {
		if err := os.WriteFile(filepath.Join(ArchivesDir(dir), name), payload, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	w := NewWriter()
	cfg := Config{Enabled: true, Dir: dir, MaxSizeMB: 1}
	if err := w.Write(cfg, testInput("sess-a")); err != nil {
		t.Fatalf("Write: %v", err)
	}

	if _, err := os.Stat(filepath.Join(ArchivesDir(dir), "2026-01-01.tar.gz")); !os.IsNotExist(err) {
		t.Error("oldest archive should have been pruned")
	}
	if _, err := os.Stat(filepath.Join(ArchivesDir(dir), "2026-06-01.tar.gz")); err != nil {
		t.Error("newer archive should have been kept")
	}
}

// writeAgedSession 造一个指定修改日期的会话文件。
func writeAgedSession(t *testing.T, dir, sessionID string, age time.Duration) string {
	t.Helper()
	sessionsDir := SessionsDir(dir)
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sessionsDir, "session_"+sessionID+".jsonl")
	if err := os.WriteFile(path, []byte(`{"request":{},"response":{},"flow_id":"f","duration":1}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
	return path
}

func archiveEntries(t *testing.T, path string) []string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	defer file.Close()

	gzReader, err := gzip.NewReader(file)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer gzReader.Close()

	var names []string
	tarReader := tar.NewReader(gzReader)
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		names = append(names, header.Name)
	}
	return names
}

func TestArchiveDailyGroupsByDateAndSkipsToday(t *testing.T) {
	dir := t.TempDir()

	yesterday := time.Now().AddDate(0, 0, -1)
	twoDaysAgo := time.Now().AddDate(0, 0, -2)

	writeAgedSession(t, dir, "old-a", 24*time.Hour)
	writeAgedSession(t, dir, "old-b", 24*time.Hour)
	writeAgedSession(t, dir, "older", 48*time.Hour)
	writeAgedSession(t, dir, "today", 0)

	result, err := ArchiveDaily(dir, 0)
	if err != nil {
		t.Fatalf("ArchiveDaily: %v", err)
	}

	if result.Sessions != 3 {
		t.Errorf("archived sessions = %d, want 3", result.Sessions)
	}
	if len(result.Archives) != 2 {
		t.Errorf("archives = %v, want 2 entries", result.Archives)
	}

	// 今天的会话必须留在 sessions 目录里继续写。
	if _, err := os.Stat(filepath.Join(SessionsDir(dir), "session_today.jsonl")); err != nil {
		t.Error("today's session should not be archived")
	}
	// 昨天的应该已经被移走。
	if _, err := os.Stat(filepath.Join(SessionsDir(dir), "session_old-a.jsonl")); !os.IsNotExist(err) {
		t.Error("yesterday's session should have been removed after archiving")
	}

	yesterdayArchive := filepath.Join(ArchivesDir(dir), yesterday.Format(dateLayout)+archiveExt)
	entries := archiveEntries(t, yesterdayArchive)
	if len(entries) != 2 {
		t.Errorf("yesterday archive entries = %v, want 2", entries)
	}

	olderArchive := filepath.Join(ArchivesDir(dir), twoDaysAgo.Format(dateLayout)+archiveExt)
	if entries := archiveEntries(t, olderArchive); len(entries) != 1 {
		t.Errorf("older archive entries = %v, want 1", entries)
	}
}

func TestArchiveDailyMergesIntoExistingArchive(t *testing.T) {
	dir := t.TempDir()

	writeAgedSession(t, dir, "first", 24*time.Hour)
	if _, err := ArchiveDaily(dir, 0); err != nil {
		t.Fatalf("first ArchiveDaily: %v", err)
	}

	// 同一天再来一个会话文件，二次打包不能覆盖掉第一次的内容。
	writeAgedSession(t, dir, "second", 24*time.Hour)
	if _, err := ArchiveDaily(dir, 0); err != nil {
		t.Fatalf("second ArchiveDaily: %v", err)
	}

	archive := filepath.Join(ArchivesDir(dir), time.Now().AddDate(0, 0, -1).Format(dateLayout)+archiveExt)
	entries := archiveEntries(t, archive)
	if len(entries) != 2 {
		t.Fatalf("entries = %v, want both sessions retained", entries)
	}
}

func TestArchiveDailyPrunesExpired(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(ArchivesDir(dir), 0o755); err != nil {
		t.Fatal(err)
	}

	stale := time.Now().AddDate(0, 0, -40).Format(dateLayout) + archiveExt
	fresh := time.Now().AddDate(0, 0, -2).Format(dateLayout) + archiveExt
	for _, name := range []string{stale, fresh} {
		if err := os.WriteFile(filepath.Join(ArchivesDir(dir), name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	result, err := ArchiveDaily(dir, 30)
	if err != nil {
		t.Fatalf("ArchiveDaily: %v", err)
	}

	if len(result.Pruned) != 1 || result.Pruned[0] != stale {
		t.Errorf("pruned = %v, want [%s]", result.Pruned, stale)
	}
	if _, err := os.Stat(filepath.Join(ArchivesDir(dir), fresh)); err != nil {
		t.Error("archive within retention window should be kept")
	}
}

func TestClearRemovesEverything(t *testing.T) {
	dir := t.TempDir()
	w := NewWriter()
	if err := w.Write(testConfig(dir), testInput("sess-a")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ArchivesDir(dir), "2026-01-01"+archiveExt), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := Clear(dir); err != nil {
		t.Fatalf("Clear: %v", err)
	}

	for _, sub := range []string{SessionsDir(dir), ArchivesDir(dir)} {
		entries, err := os.ReadDir(sub)
		if err != nil {
			t.Fatalf("%s should still exist: %v", sub, err)
		}
		if len(entries) != 0 {
			t.Errorf("%s not empty: %v", sub, entries)
		}
	}
}

func tarEntryNames(t *testing.T, gzData string) []string {
	t.Helper()
	gzReader, err := gzip.NewReader(strings.NewReader(gzData))
	if err != nil {
		t.Fatalf("gzip: %v", err)
	}
	defer gzReader.Close()

	var names []string
	tr := tar.NewReader(gzReader)
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar: %v", err)
		}
		names = append(names, header.Name)
	}
	return names
}

// 列表要把「已归档的天」和「还没归档的散文件天」合并成一个视图，最新在前。
func TestListDaysMergesArchivedAndLiveDays(t *testing.T) {
	dir := t.TempDir()

	writeAgedSession(t, dir, "sess-today-a", 0)
	writeAgedSession(t, dir, "sess-today-b", 0)
	writeAgedSession(t, dir, "sess-yesterday", 26*time.Hour)
	writeAgedSession(t, dir, "sess-3days", 3*24*time.Hour)

	// 归档掉隔日的，今天的留在 sessions 目录。
	if _, err := ArchiveDaily(dir, 0); err != nil {
		t.Fatalf("archive: %v", err)
	}

	days, err := ListDays(dir)
	if err != nil {
		t.Fatalf("list days: %v", err)
	}
	if len(days) != 3 {
		t.Fatalf("expected 3 days, got %d (%+v)", len(days), days)
	}

	// 倒序：最新在前。
	for i := 1; i < len(days); i++ {
		if days[i-1].Date <= days[i].Date {
			t.Fatalf("days not sorted newest-first: %+v", days)
		}
	}

	today := time.Now().Format(dateLayout)
	if days[0].Date != today {
		t.Fatalf("expected today first, got %s", days[0].Date)
	}
	if days[0].Archived {
		t.Fatalf("today must not be archived yet")
	}
	if days[0].Sessions != 2 {
		t.Fatalf("expected 2 sessions today, got %d", days[0].Sessions)
	}
	if days[0].Size <= 0 {
		t.Fatalf("expected positive size for today")
	}

	for _, day := range days[1:] {
		if !day.Archived {
			t.Fatalf("%s should be archived: %+v", day.Date, day)
		}
	}
}

// 未归档的天：现场打包，且不能动原文件（当天还在继续写）。
func TestStreamDayPacksLiveSessionsWithoutDeleting(t *testing.T) {
	dir := t.TempDir()
	pathA := writeAgedSession(t, dir, "sess-a", 0)
	writeAgedSession(t, dir, "sess-b", 0)
	today := time.Now().Format(dateLayout)

	var buf strings.Builder
	count, err := StreamDay(dir, today, &buf)
	if err != nil {
		t.Fatalf("stream day: %v", err)
	}
	if count != 2 {
		t.Fatalf("expected 2 files, got %d", count)
	}

	if _, err := os.Stat(pathA); err != nil {
		t.Fatalf("source file must survive download: %v", err)
	}

	names := tarEntryNames(t, buf.String())
	if len(names) != 2 {
		t.Fatalf("expected 2 tar entries, got %v", names)
	}
}

// 已归档的天：直接把归档原样输出，内容必须能正常解包。
func TestStreamDayServesArchivedDay(t *testing.T) {
	dir := t.TempDir()
	writeAgedSession(t, dir, "sess-old", 26*time.Hour)
	yesterday := time.Now().Add(-26 * time.Hour).Format(dateLayout)

	if _, err := ArchiveDaily(dir, 0); err != nil {
		t.Fatalf("archive: %v", err)
	}

	var buf strings.Builder
	if _, err := StreamDay(dir, yesterday, &buf); err != nil {
		t.Fatalf("stream archived day: %v", err)
	}

	names := tarEntryNames(t, buf.String())
	if len(names) != 1 || names[0] != "session_sess-old.jsonl" {
		t.Fatalf("unexpected entries: %v", names)
	}
}

// 每一天只出现在自己的包里，不会串到别的日期。
func TestStreamDayIsolatesDates(t *testing.T) {
	dir := t.TempDir()
	writeAgedSession(t, dir, "sess-today", 0)
	writeAgedSession(t, dir, "sess-yesterday", 26*time.Hour)

	today := time.Now().Format(dateLayout)
	var buf strings.Builder
	if _, err := StreamDay(dir, today, &buf); err != nil {
		t.Fatalf("stream: %v", err)
	}
	names := tarEntryNames(t, buf.String())
	if len(names) != 1 || names[0] != "session_sess-today.jsonl" {
		t.Fatalf("today's pack leaked other days: %v", names)
	}
}

// 日期参数直接参与文件名拼接，必须挡掉穿越和非法日期。
func TestStreamDayRejectsBadDates(t *testing.T) {
	dir := t.TempDir()
	writeAgedSession(t, dir, "sess-today", 0)

	bad := []string{
		"../../etc/passwd",
		"..",
		"2026-08-03/../../secret",
		"2026-13-45",
		"2026-8-3",
		"not-a-date",
		"",
		"2026-08-03\x00",
	}
	for _, date := range bad {
		var buf strings.Builder
		if _, err := StreamDay(dir, date, &buf); err == nil {
			t.Errorf("StreamDay(%q) should have failed", date)
		}
		if buf.Len() != 0 {
			t.Errorf("StreamDay(%q) wrote %d bytes before failing", date, buf.Len())
		}
	}
}

func TestStreamDayMissingDate(t *testing.T) {
	dir := t.TempDir()
	var buf strings.Builder
	if _, err := StreamDay(dir, "2020-01-01", &buf); err == nil {
		t.Fatal("expected error for a day with no data")
	}
}

func TestListDaysEmptyDir(t *testing.T) {
	days, err := ListDays(t.TempDir())
	if err != nil {
		t.Fatalf("list on empty dir: %v", err)
	}
	if len(days) != 0 {
		t.Fatalf("expected no days, got %+v", days)
	}
}

// 下载正在被追加的文件时，tar 长度必须严格等于头里声明的值，否则整个包结构错位。
func TestStreamDayToleratesConcurrentAppend(t *testing.T) {
	dir := t.TempDir()
	path := writeAgedSession(t, dir, "sess-grow", 0)
	today := time.Now().Format(dateLayout)

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
		defer file.Close()
		line := []byte(`{"request":{},"response":{},"flow_id":"x","duration":0.1}` + "\n")
		for {
			select {
			case <-stop:
				return
			default:
				if _, err := file.Write(line); err != nil {
					return
				}
			}
		}
	}()

	var buf strings.Builder
	_, err := StreamDay(dir, today, &buf)
	close(stop)
	wg.Wait()
	if err != nil {
		t.Fatalf("stream: %v", err)
	}

	gzReader, err := gzip.NewReader(strings.NewReader(buf.String()))
	if err != nil {
		t.Fatalf("gzip: %v", err)
	}
	defer gzReader.Close()

	tarReader := tar.NewReader(gzReader)
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar corrupt: %v", err)
		}
		body, err := io.ReadAll(tarReader)
		if err != nil {
			t.Fatalf("tar body: %v", err)
		}
		if int64(len(body)) != header.Size {
			t.Fatalf("%s: %d bytes but header says %d", header.Name, len(body), header.Size)
		}
		// 截断必须落在行边界上，不能读出半个 JSON。
		if !strings.HasSuffix(string(body), "\n") {
			t.Fatalf("expected complete lines, got tail %q", string(body[max(0, len(body)-40):]))
		}
	}
}
