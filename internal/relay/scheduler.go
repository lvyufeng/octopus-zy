package relay

import (
	"sync"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
)

type routeHint struct {
	session            [32]byte
	previous           [32]byte // Responses continuation belongs to a particular upstream.
	retry              int
	guard, long, cheap bool
	attempts           int
}

type routeChoice struct {
	admittedAt               time.Time
	item                     model.GroupItem
	limit                    int
	reason                   string
	ready                    <-chan struct{} // non-nil if capacity is occupied
	release                  func()
	missingResponse          bool
	keyID, keyLimit, modelID int
	bound                    *binding
	warm                     bool
	blockedUntil             time.Time
	probe                    *keyPenalty
	switched                 bool
}

type channelLoad struct {
	active int
	ready  chan struct{}
}

// Channel IDs are global, even across groups, models, credentials and routing modes.
// Capacity checks and reservation are one critical section under routeMu.
var channelLoads = make(map[int]*channelLoad)
var keyLoads = make(map[int]*channelLoad)

func activeLocked(id int) int {
	if load := channelLoads[id]; load != nil {
		return load.active
	}
	return 0
}

func (l *channelLoad) full(limit int) bool { return l != nil && limit > 0 && l.active >= limit }

func (c routeChoice) busyLocked() bool {
	return channelLoads[c.item.ChannelID].full(c.limit) || keyLoads[c.keyID].full(c.keyLimit)
}

func (choice *routeChoice) acquireLocked(b *binding) {
	id, kid := choice.item.ChannelID, choice.keyID
	load, key := channelLoads[id], keyLoads[kid]
	var busy *channelLoad
	if load.full(choice.limit) {
		busy = load
	} else if key.full(choice.keyLimit) {
		busy = key
	}
	if busy != nil {
		if busy.ready == nil {
			busy.ready = make(chan struct{})
		}
		choice.ready = busy.ready
		if b == nil {
			return
		}
	} else {
		if load == nil {
			load = &channelLoad{}
			channelLoads[id] = load
		}
		load.active++
		choice.admittedAt = time.Now()
		if kid != 0 {
			if key == nil {
				key = &channelLoad{}
				keyLoads[kid] = key
			}
			key.active++
		}
	}
	if b != nil {
		b.inFlight++
		choice.bound = b
		choice.warm = b.warm
	}
	probe := choice.probe
	choice.release = sync.OnceFunc(func() {
		routeMu.Lock()
		defer routeMu.Unlock()
		if b != nil {
			b.inFlight--
			b.lastUsed = time.Now()
		}
		if probe != nil {
			probe.probing = false
		}
		if busy != nil {
			return
		}
		freeLocked(channelLoads, id, load)
		if kid != 0 {
			freeLocked(keyLoads, kid, key)
		}
	})
}

func freeLocked(loads map[int]*channelLoad, id int, l *channelLoad) {
	l.active--
	if l.ready != nil {
		close(l.ready)
		l.ready = nil
	}
	if l.active == 0 {
		delete(loads, id)
	}
}

func candidate(item model.GroupItem, reason string) (routeChoice, bool) {
	ch, err := op.ChannelGet(item.ChannelID)
	if err != nil || !ch.Enabled {
		return routeChoice{}, false
	}
	grant, err := op.ChannelGrantGet(item.ChannelGrantID)
	if err != nil || grant.ChannelKey == nil || grant.ChannelModel == nil || grant.ChannelModel.ChannelID != ch.ID {
		return routeChoice{}, false
	}
	return routeChoice{item: item, reason: reason, limit: ch.MaxConcurrency, keyID: grant.ChannelKeyID, keyLimit: grant.ChannelKey.ConcurrencyLimit(), modelID: grant.ChannelModelID}, true
}

// Resolve limits once per attempt, before taking routeMu. The group snapshot
// already excludes disabled credentials and disabled or deleted channels.
func reserveRoute(group model.Group, hint routeHint) routeChoice {
	if group.Mode != model.GroupModeSmart && !hint.guard {
		item := pickGroupItem(group)
		if item.ID == 0 {
			return routeChoice{}
		}
		choice, ok := candidate(item, string(group.Mode))
		if !ok {
			releaseRouteProbe(group, item.ID)
			return routeChoice{}
		}
		routeMu.Lock()
		choice.acquireLocked(nil)
		routeMu.Unlock()
		if choice.ready != nil {
			releaseRouteProbe(group, item.ID)
		}
		return choice
	}

	options := make([]routeChoice, 0, len(group.Items))
	for _, item := range group.Items {
		if c, ok := candidate(item, "balanced"); ok {
			options = append(options, c)
		}
	}
	routeMu.Lock()
	defer routeMu.Unlock()
	if hint.guard {
		return chooseGuardedLocked(group, options, hint, time.Now())
	}
	return chooseSmartLocked(group, options, hint, time.Now())
}

func chooseSmartLocked(group model.Group, options []routeChoice, hint routeHint, now time.Time) routeChoice {
	route := groupRouteLocked(group)
	ttl := time.Duration(group.RelayConfig.SessionAffinitySeconds) * time.Second
	if ttl <= 0 {
		ttl = time.Duration(model.DefaultGroupRelayConfig().SessionAffinitySeconds) * time.Second
	}
	scope := sessionScope{group.ID, hint.session}
	preferred := findBindingLocked(scope, ttl, now)
	// A previous_response_id refers to state stored by one provider. Never
	// replay a continuation on an unrelated account, even during failover.
	continuation := hint.previous != ([32]byte{})
	if continuation {
		preferred = findBindingLocked(sessionScope{group.ID, hint.previous}, ttl, now)
		if preferred == nil {
			return routeChoice{missingResponse: true}
		}
	}
	if preferred != nil {
		for _, option := range options {
			item := option.item
			if item.ID == preferred.itemID && item.ChannelGrantID == preferred.grantID && !isCooling(route, item.ID) {
				option.reason = "affinity"
				option.acquireLocked(preferred)
				return option
			}
		}
		if continuation {
			return routeChoice{missingResponse: true}
		}
	}

	// Only cold sessions may move in response to load or latency. Rotate the
	// starting point so equal scores also balance sequential short requests.
	var best, full, probe routeChoice
	var bestScore float64
	var deadline int64
	for i := range options {
		option := options[(i+route.cursor)%len(options)]
		id := option.item.ID
		count := activeLocked(option.item.ChannelID)
		busy := option.busyLocked()
		if until, cooling := route.Cooldowns[id]; cooling {
			if !busy && route.ProbeItemID == 0 && until <= now.UnixMilli() && (probe.item.ID == 0 || until < deadline) {
				probe, deadline = option, until
			}
			continue
		}
		if busy {
			if full.item.ID == 0 {
				full = option
			}
			continue
		}
		if hint.retry == id {
			best = option
			break
		}
		score := route.score(option, count)
		if option.keyLimit > 0 {
			score += keyLoadLocked(option)
		}
		if best.item.ID == 0 || score < bestScore {
			best, bestScore = option, score
		}
	}
	if probe.item.ID != 0 && hint.retry == 0 {
		best = probe
		best.reason = "recovery"
		route.ProbeItemID = best.item.ID
		publishRouteLocked(route)
	} else if best.item.ID == 0 {
		if full.item.ID != 0 {
			full.acquireLocked(nil)
		}
		return full
	}
	route.cursor = (route.cursor + 1) % len(options)
	best.switched = preferred != nil && preferred.warm && preferred.keyID != 0 && preferred.keyID != best.keyID
	best.acquireLocked(bindLocked(scope, best.item, now))
	return best
}

// Load dominates bounded latency and price adjustments. A missing price is
// neutral. Do not estimate the cost of a cache miss for an existing session.
func (r *RouteState) score(option routeChoice, count int) float64 {
	load := float64(count) / float64(max(1, option.limit))
	latency := min(1.0, r.latency[option.item.ID].Seconds()/10)
	price := 0.0
	if info, err := op.LLMGet(option.item.ModelName); err == nil && info.Input > 0 {
		price = info.Input / (info.Input + 10)
	}
	return load + 0.08*latency + 0.02*price
}

func noteRouteSuccess(group model.Group, item model.GroupItem, elapsed time.Duration) {
	if group.Mode != model.GroupModeSmart {
		return
	}
	routeMu.Lock()
	defer routeMu.Unlock()
	r := routes[group.ID]
	if r == nil || isCooling(r, item.ID) {
		return
	}
	if r.latency == nil {
		r.latency = make(map[int]time.Duration)
	}
	if old := r.latency[item.ID]; old > 0 {
		elapsed = (old*3 + elapsed) / 4
	}
	r.latency[item.ID] = elapsed
}
