package relay

import (
	"net/http"
	"testing"
	"time"

	"github.com/bestruirui/octopus/internal/model"
)

func TestSessionKey(t *testing.T) {
	chat := model.ProtocolOpenAIChatCompletion
	for _, tc := range []struct {
		name, header string
		protocol     model.Protocol
		first, next  string
	}{
		{"explicit", "X-Session-Id", chat, `{"prompt_cache_key":"a"}`, `{"prompt_cache_key":"b"}`},
		{"codex", "Session-Id", model.ProtocolOpenAIResponse, `{"input":"first"}`, `{"input":"next"}`},
		{"cache", "", chat, `{"prompt_cache_key":"proj","messages":[]}`, `{"prompt_cache_key":"proj","messages":[{"role":"user","content":"different"}]}`},
		{"metadata", "", model.ProtocolAnthropicMessage, `{"metadata":{"session_id":"s"}}`, `{"metadata":{"session_id":"s"},"messages":[]}`},
		{"chat", "", chat, `{"messages":[{"role":"system","content":"common"},{"role":"user","content":"hello"}]}`, `{"messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"hi"},{"role":"user","content":"continue"}]}`},
		{"blocks", "", model.ProtocolAnthropicMessage, `{"messages":[{"role":"user","content":[{"type":"text","text":"prefix"}]}]}`, `{"messages":[{"role":"user","content":[{"type":"text","text":"prefix"}]},{"role":"assistant","content":"reply"}]}`},
		{"responses", "", model.ProtocolOpenAIResponse, `{"input":[{"role":"user","content":"hi"}]}`, `{"input":[{"role":"user","content":"hi"},{"role":"assistant","content":"hello"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := make(http.Header)
			if tc.header != "" {
				h.Set(tc.header, "session-1")
			}
			k := sessionKey(h, []byte(tc.first), tc.protocol, 7)
			if k == ([32]byte{}) || k != sessionKey(h, []byte(tc.next), tc.protocol, 7) {
				t.Fatal("multi-turn request lost its session")
			}
			other := chat
			if tc.protocol == chat {
				other = model.ProtocolAnthropicMessage
			}
			if k == sessionKey(h, []byte(tc.first), tc.protocol, 8) ||
				k == sessionKey(h, []byte(tc.first), other, 7) {
				t.Fatal("different key or protocol shares a binding")
			}
		})
	}
	for _, body := range []string{`{}`, `{"messages":[{"role":"system","content":"shared"}]}`, `{"messages":[]}`} {
		if sessionKey(nil, []byte(body), chat, 7) != ([32]byte{}) {
			t.Fatal("shared system messages must not bind unrelated sessions")
		}
	}
	a := sessionKey(nil, []byte(`{"messages":[{"role":"user","content":"a"}]}`), chat, 7)
	b := sessionKey(nil, []byte(`{"messages":[{"role":"user","content":"b"}]}`), chat, 7)
	if a == b {
		t.Fatal("different user prompts share a binding")
	}
}

// The channel is held by a different conversation. Simulate a long queue
// without sleeping or relying on the precision of scheduler timers.
func TestWaitingForCapacityProtectsSession(t *testing.T) {
	g := model.Group{ID: 810, Mode: model.GroupModeSmart, RelayConfig: model.DefaultGroupRelayConfig()}
	g.RelayConfig.SessionAffinitySeconds = 1
	a := model.GroupItem{ID: 1, ChannelID: 801, ChannelGrantID: 11}
	b := model.GroupItem{ID: 2, ChannelID: 802, ChannelGrantID: 12}
	g.Items = []model.GroupItem{a, b}
	t.Cleanup(func() { ResetRouteState(g.ID) })
	options := []routeChoice{{item: a, limit: 1}, {item: b, limit: 1}}
	hint := routeHint{session: [32]byte{1}}
	now := time.Now()
	choose := func(h routeHint, at time.Time) routeChoice {
		routeMu.Lock()
		defer routeMu.Unlock()
		return chooseSmartLocked(g, options, h, at)
	}
	holder := routeChoice{item: a, limit: 1}
	routeMu.Lock()
	bindLocked(sessionScope{g.ID, hint.session}, a, now)
	holder.acquireLocked(nil)
	routeMu.Unlock()
	defer holder.release()
	first := choose(hint, now)
	if first.ready == nil || first.item.ID != a.ID {
		t.Fatal("warm conversation did not enter the original channel's queue")
	}
	defer first.release()
	second := choose(hint, now.Add(2*time.Second))
	defer second.release()
	if second.ready == nil || second.item.ID != a.ID {
		t.Fatal("queueing longer than the TTL must not trigger a second prefill")
	}
	first.release()
	second.release()
	// Once idle, the same binding should expire and let the request use B.
	cold := choose(hint, time.Now().Add(2*time.Second))
	defer cold.release()
	if cold.ready != nil || cold.item.ID != b.ID {
		t.Fatal("idle binding did not expire")
	}
}
