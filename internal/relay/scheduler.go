package relay

import (
	"sync"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
)

type routeHint struct {
	session  [32]byte
	previous [32]byte // Responses continuation belongs to a particular upstream.
	retry    int
}

type routeChoice struct {
	item            model.GroupItem
	limit           int
	reason          string
	ready           <-chan struct{} // non-nil if capacity is occupied
	release         func()
	missingResponse bool
}

type channelLoad struct {
	active int
	ready  chan struct{}
}

// Channel IDs are global, even across groups, models, credentials and routing modes.
// Capacity checks and reservation are one critical section under routeMu.
var channelLoads = make(map[int]*channelLoad)

func activeLocked(id int) int {
	if load := channelLoads[id]; load != nil {
		return load.active
	}
	return 0
}

func (choice *routeChoice) acquireLocked(b *binding) {
	id := choice.item.ChannelID
	load := channelLoads[id]
	if load == nil {
		load = &channelLoad{}
		channelLoads[id] = load
	}
	if choice.limit > 0 && load.active >= choice.limit {
		if load.ready == nil {
			load.ready = make(chan struct{})
		}
		choice.ready = load.ready
		if b == nil {
			return
		}
	} else {
		load.active++
	}
	// Waiting is part of an active conversation too. Keep the binding live
	// across wakeups even if the idle TTL is shorter than the queue timeout.
	if b != nil {
		b.inFlight++
	}
	waiting := choice.ready != nil
	choice.release = sync.OnceFunc(func() {
		routeMu.Lock()
		defer routeMu.Unlock()
		// Only touch our own binding. A late stream must never reinstall a
		// stale target after another request has successfully failed over.
		if b != nil {
			b.inFlight--
			b.lastUsed = time.Now()
		}
		if waiting {
			return
		}
		load.active--
		if load.ready != nil {
			close(load.ready)
			load.ready = nil
		}
		if load.active == 0 {
			delete(channelLoads, id)
		}
	})
}

// Resolve limits once per attempt, before taking routeMu. The group snapshot
// already excludes disabled credentials and disabled or deleted channels.
func reserveRoute(group model.Group, hint routeHint) routeChoice {
	if group.Mode != model.GroupModeSmart {
		item := pickGroupItem(group)
		if item.ID == 0 {
			return routeChoice{}
		}
		channel, err := op.ChannelGet(item.ChannelID)
		if err != nil || !channel.Enabled {
			releaseRouteProbe(group, item.ID)
			return routeChoice{}
		}
		choice := routeChoice{item: item, limit: channel.MaxConcurrency, reason: string(group.Mode)}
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
		channel, err := op.ChannelGet(item.ChannelID)
		if err == nil && channel.Enabled {
			options = append(options, routeChoice{item: item, limit: channel.MaxConcurrency, reason: "balanced"})
		}
	}
	routeMu.Lock()
	defer routeMu.Unlock()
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
		busy := option.limit > 0 && count >= option.limit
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
