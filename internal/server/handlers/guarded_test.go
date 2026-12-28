package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/relay"
	"github.com/gin-gonic/gin"
	"github.com/looplj/axonhub/llm"
)

// Count actual HTTP calls (including rejected prefills), not just client results.
func TestGuardedRelay(t *testing.T) {
	if err := db.InitDB("sqlite", t.TempDir()+"/guard.db", false); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var hits [5]atomic.Int32
	var status [5]atomic.Int32
	started, release := make(chan int, 1), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		i := strings.Index("abcde", key)
		if len(key) != 1 || i < 0 {
			t.Errorf("unexpected synthetic credential")
			w.WriteHeader(500)
			return
		}
		hits[i].Add(1)
		if i == 3 {
			select {
			case <-r.Context().Done():
			case <-time.After(4 * time.Second):
			}
			return
		}
		if code := int(status[i].Load()); code != 0 {
			if i != 4 {
				w.Header().Set("Retry-After", "3")
			}
			http.Error(w, "private fixture error", code)
			return
		}
		if r.Header.Get("X-Fixture") == "hold" {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"id\":\"chatcmpl-test\",\"object\":\"chat.completion.chunk\",\"model\":\"guard\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\n")
			w.(http.Flusher).Flush()
			started <- i
			select {
			case <-release:
			case <-ctx.Done():
			case <-r.Context().Done():
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"chatcmpl-test","object":"chat.completion","model":"guard","choices":[{"index":0,"message":{"role":"assistant","content":"ok-%d"},"finish_reason":"stop"}],"usage":{"prompt_tokens":500,"completion_tokens":1,"total_tokens":501,"prompt_tokens_details":{"cached_tokens":350}}}`, i)
	}))
	t.Cleanup(upstream.Close)
	detail := model.ChannelDetail{ChannelConfig: model.ChannelConfig{Name: "guard-fixture", BaseURL: upstream.URL, Enabled: true}, Models: []string{"guard", "other"}}
	for _, key := range []string{"a", "b", "c", "d", "e"} {
		var k model.ChannelKeyConfig
		if err := json.Unmarshal([]byte(fmt.Sprintf(`{"key":%q,"name":%q,"enabled":true,"max_concurrency":1}`, key, key)), &k); err != nil {
			t.Fatal(err)
		}
		detail.Keys = append(detail.Keys, k)
		for _, m := range detail.Models {
			detail.Grants = append(detail.Grants, model.ChannelGrantConfig{ModelName: m, KeyName: key, Protocols: model.ProtocolOpenAIChatCompletion})
		}
	}
	ch, err := op.ChannelCreate(&detail, ctx)
	if err != nil {
		t.Fatal(err)
	}
	// A legacy edit omitting a key's limit must not clear it. An explicit
	// zero must be accepted and visible on the next read.
	for _, limit := range []int{-1, 0, 1} {
		for i := range ch.Keys {
			if limit < 0 {
				ch.Keys[i].MaxConcurrency = nil
			} else {
				ch.Keys[i].MaxConcurrency = &limit
			}
		}
		ch, err = op.ChannelUpdate(ch, ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range ch.Keys {
			if k.ConcurrencyLimit() != max(0, limit) && limit >= 0 || limit < 0 && k.ConcurrencyLimit() != 1 {
				t.Fatal("credential limit did not round trip", limit, k.ConcurrencyLimit())
			}
		}
	}
	grants := map[string]int{}
	for _, g := range op.ChannelGrantCandidates() {
		if g.ChannelID == ch.ID {
			grants[g.KeyName+g.ModelName] = g.ID
		}
	}
	cfg := model.DefaultGroupRelayConfig()
	if cfg.GuardedRouting {
		t.Fatal("guard must be opt-in")
	}
	cfg.GuardedRouting = true
	cfg.MemberMaxAttempts = 1
	cfg.MaxTotalAttempts = 2
	cfg.CapacityWaitSeconds = 1
	cfg.RetryBudgetSeconds = 4
	cfg.LongContextTokens = 1024
	group := func(name string, mode model.GroupMode, keys ...string) {
		t.Helper()
		req := model.GroupCreateRequest{Name: name, Mode: mode, RelayConfig: cfg}
		for _, k := range keys {
			if grants[k] == 0 {
				t.Fatal("missing grant", k)
			}
			req.Items = append(req.Items, model.GroupItemInput{ChannelGrantID: grants[k]})
		}
		g, err := op.GroupCreate(&req, ctx)
		if err != nil {
			t.Fatal(err)
		}
		relay.ResetRouteState(g.ID)
		t.Cleanup(func() { relay.ResetRouteState(g.ID) })
	}
	cfg.RetryBudgetSeconds = 1
	group("timed", model.GroupModeFailover, "dguard", "aguard")
	cfg.MaxTotalAttempts = 1
	group("no-delay", model.GroupModeFailover, "eguard")
	cfg.MaxTotalAttempts = 2
	cfg.RetryBudgetSeconds = 4
	group("budget", model.GroupModeFailover, "bguard", "cguard", "aguard")
	group("ordered", model.GroupModeFailover, "aguard", "bguard", "cguard")
	group("pinned", model.GroupModeSmart, "aguard", "bguard")
	group("shared-key", model.GroupModeFailover, "aother")
	router := gin.New()
	router.POST("/", relay.Forward(llm.APIFormatOpenAIChatCompletion))
	call := func(name, session string, hold bool) *httptest.ResponseRecorder {
		raw := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":%q}],"stream":%t}`, name, strings.Repeat("word ", 2000), hold)
		req := httptest.NewRequest("POST", "/", strings.NewReader(raw)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Session-ID", session)
		if hold {
			req.Header.Set("X-Fixture", "hold")
		}
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		return out
	}
	counts := func() [3]int32 { return [3]int32{hits[0].Load(), hits[1].Load(), hits[2].Load()} }
	status[0].Store(400)
	for range 2 {
		if w := call("ordered", "bad", false); w.Code != 400 || strings.Contains(w.Body.String(), "private fixture") {
			t.Fatalf("invalid request: %d %s", w.Code, w.Body.String())
		}
	}
	if got := counts(); got != [3]int32{2, 0, 0} {
		t.Fatalf("client error replayed or harmed route: %v", got)
	}
	status[0].Store(0)
	done := make(chan int, 1)
	go func() { done <- call("pinned", "warm", true).Code }()
	select {
	case i := <-started:
		if i != 0 {
			t.Fatal("first target", i)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stream missing")
	}
	if w := call("pinned", "cold", false); w.Code != 200 || !strings.Contains(w.Body.String(), "ok-1") {
		t.Fatal("cold request ignored independent key load", w.Code)
	}
	for _, name := range []string{"shared-key", "pinned"} {
		if w := call(name, "warm", false); w.Code != 429 {
			t.Fatal("capacity should wait then reject without replay", name, w.Code)
		}
	}
	if got := counts(); got != [3]int32{3, 1, 0} {
		t.Fatal("replayed while busy", got)
	}
	close(release)
	if code := <-done; code != 200 {
		t.Fatal(code)
	}
	status[0].Store(429)
	if w := call("pinned", "warm", false); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatal("warm session should not move on throttling", w.Code)
	}
	if got := counts(); got != [3]int32{4, 1, 0} {
		t.Fatal("replayed after throttling", got)
	}
	status[0].Store(0)
	if w := call("ordered", "unrelated", false); w.Code != 200 || !strings.Contains(w.Body.String(), "ok-1") {
		t.Fatal("rate limit not shared among guarded groups", w.Code)
	}
	if got := counts(); got != [3]int32{4, 2, 0} {
		t.Fatal("throttled credential used", got)
	}
	// Retry budget must end this request before a third key can be charged.
	status[1].Store(502)
	status[2].Store(503)
	if w := call("budget", "new", false); w.Code != 503 || !strings.Contains(w.Body.String(), "budget") {
		t.Fatal("expected retry budget", w.Code, w.Body.String())
	}
	if got := counts(); got != [3]int32{4, 3, 1} {
		t.Fatal("attempt budget exceeded", got)
	}
	report, err := relay.RoutingReport(1)
	if err != nil {
		t.Fatal(err)
	}
	codes := map[int]int64{}
	var attempts, retries, clientErrors, limits, errors5xx, switches int64
	for _, row := range report {
		codes[row.UpstreamStatus] += row.Failures
		attempts += row.Attempts
		retries += row.Retries
		clientErrors += row.ClientErrors
		limits += row.RateLimits
		errors5xx += row.ServerErrors
		switches += row.Switches
	}
	if codes[400] != 2 || codes[429] != 1 || codes[502] != 1 || codes[503] != 1 {
		t.Fatal("unexpected status buckets", codes)
	}
	if attempts != 8 || retries != 1 || clientErrors != 2 || limits != 1 || errors5xx != 2 || switches != 1 {
		t.Fatalf("incorrect aggregated attempts=%d retries=%d client=%d rate=%d server=%d switches=%d", attempts, retries, clientErrors, limits, errors5xx, switches)
	}

	status[4].Store(429)
	if w := call("no-delay", "overloaded", false); w.Code != 429 || w.Header().Get("Retry-After") != "60" {
		t.Fatal("missing local cooldown", w.Code, w.Header())
	}
	before := time.Now()
	w := call("timed", "hang", false)
	if w.Code != 504 || hits[3].Load() != 1 || time.Since(before) > 2500*time.Millisecond {
		t.Fatalf("budget must cap time to first response: %v %d %v", w.Code, hits[3].Load(), time.Since(before))
	}
}
