package relay

import (
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"time"
)

// Health and slot changes are serialized by routeMu. Authorization errors for
// one model must not disable other grants on the same credential.
type penaltyScope struct{ key, grant int }
type keyPenalty struct {
	reason   string
	failures int
	until    time.Time
	probing  bool
}

var penalties = make(map[penaltyScope]*keyPenalty)

// Display observed health in every mode. Only guarded new sessions use
// the score. Client mistakes and cancellations are not provider faults.
type keyQuality struct {
	score float64
	seen  time.Time
}

var observedQuality = make(map[int]keyQuality)

func observeKey(key int, reason string) {
	if key == 0 || reason == "client" || reason == "interrupted" {
		return
	}
	routeMu.Lock()
	defer routeMu.Unlock()
	now := time.Now()
	prior := qualityLocked(key, now)
	score := 100.0
	if reason != "" {
		score = 0
	}
	if prior >= 0 {
		score = (3*prior + score) / 4
	}
	observedQuality[key] = keyQuality{score, now}
}

func qualityLocked(key int, now time.Time) float64 {
	if q, ok := observedQuality[key]; ok && now.Sub(q.seen) < 10*time.Minute {
		return q.score
	}
	return -1
}

func keyLoadLocked(c routeChoice) float64 {
	if k := keyLoads[c.keyID]; k != nil {
		return float64(k.active) / float64(max(1, c.keyLimit))
	}
	return 0
}

func (c routeChoice) scope(grant bool) penaltyScope {
	s := penaltyScope{key: c.keyID}
	if grant {
		s.grant = c.item.ChannelGrantID
	}
	return s
}

func (c routeChoice) penaltyLocked(now time.Time) *keyPenalty {
	for _, s := range []penaltyScope{c.scope(false), c.scope(true)} {
		if p := penalties[s]; p != nil {
			// A provider throttle is temporary. Respect its expiration without
			// requiring a paid health check before resuming a pinned conversation.
			if p.reason == "rate_limit" && !now.Before(p.until) {
				delete(penalties, s)
				continue
			}
			return p
		}
	}
	return nil
}

// An older in-flight success cannot undo a newer cooldown.
func (c routeChoice) succeeded() {
	routeMu.Lock()
	defer routeMu.Unlock()
	if c.bound != nil {
		c.bound.warm = true
		c.bound.keyID = c.keyID
	}
	// A normal request in an unguarded group is also evidence of
	// recovery if it started after this credential's cooldown expired.
	for _, s := range []penaltyScope{c.scope(false), c.scope(true)} {
		if p := penalties[s]; p != nil && (p == c.probe || !c.admittedAt.Before(p.until)) {
			delete(penalties, s)
		}
	}
}

func (c routeChoice) penalize(group model.Group, f upstreamFailure, attempts int) bool {
	if f.reason == "client" {
		return false
	}
	if c.probe == nil && f.reason != "rate_limit" && f.reason != "auth" && f.reason != "forbidden" && f.delay == 0 && attempts < group.RelayConfig.MemberMaxAttempts {
		return false
	}
	routeMu.Lock()
	defer routeMu.Unlock()
	now := time.Now()
	scope := c.scope(f.reason == "forbidden")
	last := penalties[scope]
	count := 1
	if last != nil {
		if now.Before(last.until) && last.reason == "auth" && f.reason != "auth" {
			return true
		}
		count = last.failures + 1
	}
	base := time.Duration(min(900, max(1, group.RelayConfig.MemberCooldownSeconds))) * time.Second
	if f.reason == "auth" || f.reason == "forbidden" {
		base = max(base, 5*time.Minute)
	}
	delay := min(base<<min(count-1, 6), time.Hour)
	if f.reason == "rate_limit" && f.delay > 0 {
		delay = f.delay
	}
	until := now.Add(max(delay, f.delay))
	if last != nil && last.until.After(until) {
		until = last.until
	}
	penalties[scope] = &keyPenalty{reason: f.reason, failures: count, until: until}
	if r := routes[group.ID]; r != nil && r.CurrentItemID == c.item.ID {
		r.CurrentItemID = 0
		r.AffinityUntil = 0
		r.affinityArmed = true
		publishRouteLocked(r)
	}
	return true
}

type KeyHealth struct {
	ChannelKeyID int    `json:"channel_key_id"`
	ChannelID    int    `json:"channel_id"`
	Name         string `json:"name"`
	Active       int    `json:"active"`
	Limit        int    `json:"limit"`
	Score        int    `json:"score"`
	Reason       string `json:"reason"`
	Until        int64  `json:"until"`
	Failures     int    `json:"failures"`
	Probing      bool   `json:"probing"`
}

func RoutingHealth() []KeyHealth {
	// Resolve the public labels outside the scheduler lock. Never include
	// a credential value, URL or user-supplied error in the snapshot.
	items := make([]routeChoice, 0)
	names := map[int]string{}
	for _, g := range op.ChannelGrantCandidates() {
		if !g.Available {
			continue
		}
		if c, ok := candidate(model.GroupItem{ChannelGrantID: g.ID, ChannelID: g.ChannelID}, ""); ok {
			items = append(items, c)
			names[c.keyID] = g.KeyName
		}
	}
	routeMu.Lock()
	defer routeMu.Unlock()
	rows := make([]KeyHealth, 0, len(names))
	index := map[int]int{}
	now := time.Now()
	for _, c := range items {
		i, ok := index[c.keyID]
		if !ok {
			k := KeyHealth{ChannelKeyID: c.keyID, ChannelID: c.item.ChannelID, Name: names[c.keyID], Limit: c.keyLimit, Score: int(qualityLocked(c.keyID, now))}
			if l := keyLoads[c.keyID]; l != nil {
				k.Active = l.active
			}
			i = len(rows)
			index[c.keyID] = i
			rows = append(rows, k)
		}
		k := &rows[i]
		if p := c.penaltyLocked(now); p != nil && p.until.Unix() >= k.Until {
			k.Until = p.until.Unix()
			k.Failures = p.failures
			k.Probing = p.probing
			k.Reason = p.reason
			if k.Score < 0 {
				k.Score = 100
			}
			k.Score = min(k.Score, max(0, 100-25*min(p.failures, 4)))
			if p.reason == "auth" {
				k.Score = 0
			}
		}
	}
	return rows
}
