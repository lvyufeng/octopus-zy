package relay

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/looplj/axonhub/llm/httpclient"
)

func TestGuardFailureClassification(t *testing.T) {
	for code, want := range map[int]string{400: "client", 413: "client", 422: "client", 401: "auth", 403: "forbidden", 429: "rate_limit", 500: "server", 503: "server", 504: "timeout"} {
		f := classifyFailure(fmt.Errorf("wrapped: %w", &httpclient.Error{StatusCode: code, Body: []byte("429 misleading"), Headers: http.Header{"Retry-After": {"9"}}}), false)
		if f.reason != want || f.delay != 9*time.Second {
			t.Fatal(code, f)
		}
	}
	now := time.Now().UTC().Truncate(time.Second)
	if x := retryAfter(now.Add(35*time.Second).Format(http.TimeFormat), now); x != 35*time.Second {
		t.Fatal(x)
	}
	for _, s := range []string{"bad", "-3", ""} {
		if retryAfter(s, now) != 0 {
			t.Fatal(s)
		}
	}
}

func TestGuardRecoveryAndScope(t *testing.T) {
	const id = 44820
	cfg := model.DefaultGroupRelayConfig()
	cfg.GuardedRouting = true
	cfg.MemberMaxAttempts = 1
	a := routeChoice{item: model.GroupItem{ID: 1, ChannelGrantID: 4, ChannelID: id}, keyID: id, keyLimit: 1}
	b := a
	b.item.ID = 2
	b.item.ChannelGrantID = 5
	c := a
	c.item.ID = 3
	c.item.ChannelGrantID = 6
	c.keyID++
	g := model.Group{ID: id, Mode: model.GroupModeSmart, RelayConfig: cfg, Items: []model.GroupItem{a.item, b.item, c.item}}
	defer ResetRouteState(id)
	defer func() {
		routeMu.Lock()
		delete(penalties, a.scope(true))
		delete(penalties, a.scope(false))
		routeMu.Unlock()
	}()
	now := time.Now()
	choose := func(when time.Time, h routeHint, opts ...routeChoice) routeChoice {
		routeMu.Lock()
		defer routeMu.Unlock()
		return chooseGuardedLocked(g, opts, h, when)
	}
	// 403 belongs only to this grant, 401 blocks every grant of this credential.
	a.penalize(g, upstreamFailure{reason: "forbidden"}, 1)
	got := choose(now, routeHint{}, a, b)
	if got.item.ID != 2 {
		t.Fatal("permission error affected sibling model")
	}
	got.release()
	a.penalize(g, upstreamFailure{reason: "auth"}, 1)
	got = choose(now, routeHint{}, a, b, c)
	if got.item.ID != 3 {
		t.Fatal("401 did not isolate the credential")
	}
	got.release()
	later := now.Add(2 * time.Hour)
	got = choose(later, routeHint{long: true}, b, c)
	if got.item.ID != 3 || got.probe != nil {
		t.Fatal("expensive prompt used as a probe")
	}
	got.release()
	probe := choose(later, routeHint{cheap: true}, b, c)
	if probe.probe == nil || probe.item.ID != 2 {
		t.Fatal("missing recovery probe")
	}
	other := choose(later, routeHint{cheap: true}, b, c)
	if other.item.ID != 3 {
		t.Fatal("duplicate probe")
	}
	other.release()
	probe.penalize(g, upstreamFailure{reason: "auth"}, 1)
	releaseRouteProbe(g, probe.item.ID)
	probe.release()
	p := penalties[b.scope(false)]
	if p.failures != 2 || time.Until(p.until) < 9*time.Minute {
		t.Fatal("not backing off", p)
	}
	probe = choose(later, routeHint{cheap: true}, b, c)
	if probe.probe == nil {
		t.Fatal("did not retry cooled credential")
	}
	probe.succeeded()
	recordRouteSuccess(g, probe.item.ID)
	probe.release()
	if penalties[b.scope(false)] != nil {
		t.Fatal("credential did not recover")
	}
	if penalties[a.scope(true)] == nil {
		t.Fatal("wrong scope reset")
	}
}

func TestGuardSharedCredentialPressure(t *testing.T) {
	const id = 84855
	cfg := model.DefaultGroupRelayConfig()
	cfg.GuardedRouting = true
	g := model.Group{ID: id, Mode: model.GroupModeSmart, RelayConfig: cfg}
	var opts []routeChoice
	for i := 0; i < 4; i++ {
		it := model.GroupItem{ID: i + 1, ChannelID: id, ChannelGrantID: i + 1}
		g.Items = append(g.Items, it)
		opts = append(opts, routeChoice{item: it, keyID: id + i%2, keyLimit: 2 + i%2, limit: 7})
	}
	defer ResetRouteState(id)
	for _, same := range []bool{false, true} {
		results := make(chan routeChoice, 128)
		for i := range 128 {
			go func() {
				if same {
					i = 0
				}
				h := routeHint{session: hintDigest(1, 1, "s", fmt.Sprint(same, i))}
				routeMu.Lock()
				c := chooseGuardedLocked(g, opts, h, time.Now())
				routeMu.Unlock()
				results <- c
			}()
		}
		var choices []routeChoice
		hits := map[int]int{}
		for range 128 {
			c := <-results
			choices = append(choices, c)
			if c.ready == nil {
				hits[c.keyID]++
			}
		}
		for _, c := range choices {
			if c.release != nil {
				c.release()
				c.release()
			}
		}
		if same {
			if len(hits) != 1 || hits[id]+hits[id+1] < 2 || hits[id] > 2 || hits[id+1] > 3 {
				t.Fatal("warm session split", hits)
			}
		} else if hits[id] != 2 || hits[id+1] != 3 {
			t.Fatal("wrong key load", hits)
		}
		if keyLoads[id] != nil || keyLoads[id+1] != nil || channelLoads[id] != nil {
			t.Fatal("slot leak")
		}
	}
}

func TestKeyHealthObservation(t *testing.T) {
	const key = 85060
	c := routeChoice{keyID: key}
	defer func() { delete(observedQuality, key); delete(penalties, c.scope(false)) }()
	observeKey(key, "")
	observeKey(key, "client")
	observeKey(key, "interrupted")
	if qualityLocked(key, time.Now()) != 100 {
		t.Fatal("client behaviour changed health")
	}
	observeKey(key, "timeout")
	if qualityLocked(key, time.Now()) != 75 {
		t.Fatal("timeout should reduce score")
	}
	if qualityLocked(key, time.Now().Add(time.Hour)) != -1 {
		t.Fatal("old score survived")
	}
	penalties[c.scope(false)] = &keyPenalty{reason: "server", until: time.Now().Add(-time.Second)}
	c.admittedAt = time.Now().Add(-time.Minute)
	c.succeeded()
	if penalties[c.scope(false)] == nil {
		t.Fatal("stale success cleared cooldown")
	}
	c.admittedAt = time.Now()
	c.succeeded()
	if penalties[c.scope(false)] != nil {
		t.Fatal("fresh success ignored")
	}
}
