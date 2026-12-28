package relay

import (
	"github.com/bestruirui/octopus/internal/model"
	"time"
)

// chooseGuardedLocked makes the eligibility, probe and reservation decisions
// atomically, including when several grants share the same upstream key.
func chooseGuardedLocked(group model.Group, options []routeChoice, h routeHint, now time.Time) routeChoice {
	route := groupRouteLocked(group)
	cfg := group.RelayConfig
	ttl := time.Duration(cfg.SessionAffinitySeconds) * time.Second
	session := sessionScope{group.ID, h.session}
	pin := findBindingLocked(session, ttl, now)
	continuation := h.previous != ([32]byte{})
	if continuation {
		pin = findBindingLocked(sessionScope{group.ID, h.previous}, ttl, now)
		if pin == nil {
			return routeChoice{missingResponse: true}
		}
	}
	if pin != nil {
		for _, c := range options {
			if c.item.ID != pin.itemID || c.item.ChannelGrantID != pin.grantID {
				continue
			}
			p := c.penaltyLocked(now)
			if p == nil && !isCooling(route, c.item.ID) {
				c.reason = "affinity"
				c.acquireLocked(pin)
				return c
			}
			if p != nil && p.reason == "rate_limit" && (continuation || pin.warm && (h.long || p.until.Sub(now) <= time.Duration(cfg.CapacityWaitSeconds)*time.Second)) {
				// The wait is still part of this active session. Do not lose
				// affinity if the configured idle TTL is shorter than Retry-After.
				pin.inFlight++
				c.release = func() { routeMu.Lock(); pin.inFlight--; pin.lastUsed = time.Now(); routeMu.Unlock() }
				c.blockedUntil = p.until
				c.reason = "affinity"
				return c
			}
			break
		}
		if continuation {
			return routeChoice{missingResponse: true}
		}
	}
	ordered := group.Mode == model.GroupModeFailover
	var best, full, probe routeChoice
	var score float64
	var earliest time.Time
	canProbe := (pin == nil || !pin.warm && pin.inFlight == 0) && h.cheap && h.attempts == 0 && route.ProbeItemID == 0
	for n := range options {
		i := n
		if !ordered {
			i = (n + route.cursor) % len(options)
		}
		c := options[i]
		id := c.item.ID
		p := c.penaltyLocked(now)
		if p != nil {
			if p.reason == "rate_limit" && (earliest.IsZero() || p.until.Before(earliest)) {
				earliest = p.until
			}
			if canProbe && !p.probing && !now.Before(p.until) && !c.busyLocked() && (probe.probe == nil || p.until.Before(probe.probe.until)) {
				probe = c
				probe.probe = p
			}
			continue
		}
		// Respect an existing member cooldown if the guard was just enabled.
		if until, cooling := route.Cooldowns[id]; cooling {
			if canProbe && until <= now.UnixMilli() && !c.busyLocked() && probe.item.ID == 0 {
				probe = c
			}
			continue
		}
		if c.busyLocked() {
			if full.item.ID == 0 {
				full = c
			}
			continue
		}
		if h.retry == id || ordered && route.AffinityUntil > now.UnixMilli() && route.CurrentItemID == id {
			best = c
			break
		}
		if ordered {
			if best.item.ID == 0 {
				best = c
			}
			continue
		}
		value := route.score(c, activeLocked(c.item.ChannelID)) + keyLoadLocked(c)
		if q := qualityLocked(c.keyID, now); q >= 0 {
			value += 0.15 * (100 - q) / 100
		}
		if best.item.ID == 0 || value < score {
			best, score = c, value
		}
	}
	if probe.item.ID != 0 {
		best = probe
		if best.probe != nil {
			best.probe.probing = true
		}
		best.reason = "recovery"
		route.ProbeItemID = best.item.ID
		publishRouteLocked(route)
	} else if best.item.ID == 0 {
		if full.item.ID != 0 {
			full.acquireLocked(nil)
			return full
		}
		return routeChoice{blockedUntil: earliest}
	} else if ordered {
		best.reason = "failover"
		if route.CurrentItemID != best.item.ID {
			route.CurrentItemID = best.item.ID
			route.AffinityUntil = 0
			publishRouteLocked(route)
		}
	}
	if !ordered {
		route.cursor = (route.cursor + 1) % len(options)
	}
	best.switched = pin != nil && pin.warm && pin.keyID != 0 && pin.keyID != best.keyID
	best.acquireLocked(bindLocked(session, best.item, now))
	return best
}
