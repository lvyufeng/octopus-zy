package handlers

import (
	"context"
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

// Exercise the actual relay, including the interval between the first SSE event
// and the end of the stream. A queue timeout must never trigger another prefill.
func TestSmartRoutingProtectsWarmSessions(t *testing.T) {
	if err := db.InitDB("sqlite", t.TempDir()+"/relay.db", false); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var hits [2]atomic.Int32
	var fail [2]atomic.Bool
	hold := make(chan struct{})
	entered := make(chan int, 2)
	items := make([]model.GroupItemInput, 2)
	for i := range items {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits[i].Add(1)
			if r.URL.Path == "/v1/responses" {
				const response = `{"id":"resp_%d","object":"response","status":"completed","model":"fake","output":[{"type":"message","id":"item","role":"assistant","status":"completed","content":[{"type":"output_text","text":"route-%d","annotations":[]}]}]}`
				if r.Header.Get("X-Fixture") == "events" {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":"+response+"}\n\n", i, i)
				} else {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, response, i, i)
				}
				return
			}
			if fail[i].Load() {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			if r.Header.Get("X-Fixture") == "hold" {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"id\":\"chatcmpl-test\",\"object\":\"chat.completion.chunk\",\"model\":\"fake\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\n")
				w.(http.Flusher).Flush()
				entered <- i
				select {
				case <-hold:
				case <-ctx.Done():
				case <-r.Context().Done():
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"id":"chatcmpl-test","object":"chat.completion","model":"fake","choices":[{"index":0,"message":{"role":"assistant","content":"route-%d"},"finish_reason":"stop"}]}`, i)
		}))
		t.Cleanup(server.Close)
		channel, err := op.ChannelCreate(&model.ChannelDetail{
			ChannelConfig: model.ChannelConfig{Name: fmt.Sprintf("ch%d", i), BaseURL: server.URL, Enabled: true, MaxConcurrency: 1},
			Models:        []string{"fake"},
			Keys:          []model.ChannelKeyConfig{{Name: "k", Key: "synthetic", Enabled: true}},
			Grants:        []model.ChannelGrantConfig{{ModelName: "fake", KeyName: "k", Protocols: model.ProtocolOpenAIChatCompletion | model.ProtocolOpenAIResponse}},
		}, ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, grant := range op.ChannelGrantCandidates() {
			if grant.ChannelID == channel.ID {
				items[i].ChannelGrantID = grant.ID
			}
		}
	}
	cfg := model.DefaultGroupRelayConfig()
	cfg.MemberMaxAttempts, cfg.CapacityWaitSeconds = 1, 1
	addGroup := func(name string, mode model.GroupMode, members []model.GroupItemInput) {
		t.Helper()
		group, err := op.GroupCreate(&model.GroupCreateRequest{Name: name, Mode: mode, RelayConfig: cfg, Items: members}, ctx)
		if err != nil {
			t.Fatal(err)
		}
		relay.ResetRouteState(group.ID)
		t.Cleanup(func() { relay.ResetRouteState(group.ID) })
	}
	addGroup("smart", model.GroupModeSmart, items)
	router := gin.New()
	router.POST("/v1/chat/completions", func(c *gin.Context) { c.Set("api_key_id", 42) }, relay.Forward(llm.APIFormatOpenAIChatCompletion))
	call := func(ctx context.Context, group, session string, stream bool) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"first"}],"stream":%t}`, group, stream)
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Session-ID", session)
		if stream {
			req.Header.Set("X-Fixture", "hold")
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	check := func(w *httptest.ResponseRecorder, channel int) {
		t.Helper()
		if w.Code != 200 || !strings.Contains(w.Body.String(), fmt.Sprintf("route-%d", channel)) {
			t.Fatalf("expected channel %d, got HTTP %d %s", channel, w.Code, w.Body.String())
		}
	}
	first := call(ctx, "smart", "warm", false)
	a := 0
	if hits[1].Load() == 1 {
		a = 1
	}
	check(first, a)
	b := 1 - a
	addGroup("shared", model.GroupModeFailover, items[a:a+1])
	streamDone := make(chan *httptest.ResponseRecorder, 1)
	go func() { streamDone <- call(ctx, "smart", "warm", true) }()
	select {
	case got := <-entered:
		if got != a {
			t.Fatalf("stable session switched from %d to %d", a, got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stream never started")
	}
	check(call(ctx, "smart", "cold", false), b)
	for _, group := range []string{"smart", "shared"} {
		w := call(ctx, group, "warm", false)
		if w.Code != 429 || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), "rate_limit_error") {
			t.Fatalf("%s should time out without switching: %d %s", group, w.Code, w.Body.String())
		}
	}
	if hits[a].Load() != 2 || hits[b].Load() != 1 {
		t.Fatal("unexpected upstream traffic from saturated sessions")
	}

	// A waiting request can be stopped through the existing admin API.
	_, updates := relay.OpenRequestStream()
	defer relay.CloseRequestStream(updates)
	waiting := func() (<-chan *httptest.ResponseRecorder, uint64) {
		t.Helper()
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- call(ctx, "smart", "warm", false) }()
		timeout := time.After(2 * time.Second)
		for {
			select {
			case state, ok := <-updates:
				if !ok {
					t.Fatal("lost log stream")
				}
				if state.WaitingCapacity {
					if state.ChannelLimit != 1 || state.ChannelName != fmt.Sprintf("ch%d", a) {
						t.Fatalf("incorrect occupancy: %q, limit %d", state.ChannelName, state.ChannelLimit)
					}
					return done, state.ID
				}
			case <-timeout:
				t.Fatal("no capacity wait reported")
			}
		}
	}
	stopped, id := waiting()
	relay.CancelRequest(id)
	select {
	case <-stopped:
	case <-time.After(800 * time.Millisecond):
		t.Fatal("canceled request kept waiting")
	}
	next, _ := waiting()
	close(hold)
	if w := <-streamDone; w.Code != 200 || !strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatalf("stream not completed: %d %s", w.Code, w.Body.String())
	}
	check(<-next, a)
	check(call(ctx, "shared", "new", false), a)
	t.Run("Responses continuation stays with its provider", func(t *testing.T) {
		addGroup("responses", model.GroupModeSmart, items)
		router.POST("/v1/responses", func(c *gin.Context) {
			id := 42
			if c.GetHeader("X-Other-Key") != "" {
				id++
			}
			c.Set("api_key_id", id)
		}, relay.Forward(llm.APIFormatOpenAIResponse))
		post := func(body, header string) *httptest.ResponseRecorder {
			req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body)).WithContext(ctx)
			req.Header.Set("Content-Type", "application/json")
			if header != "" {
				req.Header.Set(header, "events")
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			return w
		}
		for _, stream := range []bool{true, false} {
			header := ""
			if stream {
				header = "X-Fixture"
			}
			w := post(fmt.Sprintf(`{"model":"responses","input":"first","stream":%t}`, stream), header)
			target := 0
			if strings.Contains(w.Body.String(), "route-1") {
				target = 1
			}
			check(w, target)
			followup := fmt.Sprintf(`{"model":"responses","input":"next","previous_response_id":"resp_%d"}`, target)
			check(post(followup, ""), target)
			if w := post(followup, "X-Other-Key"); w.Code != http.StatusConflict {
				t.Fatalf("wrong key used provider's response route: %d", w.Code)
			}
		}
	})
	fail[a].Store(true)
	check(call(ctx, "smart", "warm", false), b)
	fail[a].Store(false)
	check(call(ctx, "smart", "warm", false), b)
}
