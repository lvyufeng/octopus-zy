package relay

import (
	"github.com/looplj/axonhub/llm"
	"time"
)

// A request has exactly one final result and zero or more upstream attempts.
// Failed attempts are attributed to their own credential, not to the last one.
type routingMeter struct {
	started       time.Time
	attempts      int
	last          RoutingSample
	pending       bool
	wait, backoff time.Duration
}

func (m *routingMeter) begin(c routeChoice) {
	if m.pending {
		m.finishRound("interrupted", nil, "")
	}
	s := RoutingSample{GroupID: m.last.GroupID, ChannelID: c.item.ChannelID, ChannelKeyID: c.keyID, ModelID: c.modelID, Attempts: 1}
	if m.attempts > 0 {
		s.Retries = 1
	}
	if (m.last.ChannelKeyID != 0 && m.last.ChannelKeyID != c.keyID) || (m.attempts == 0 && c.switched) {
		s.Switches = 1
	}
	if s.Switches > 0 || m.last.AfterSwitch > 0 {
		s.AfterSwitch = 1
	}
	m.attempts++
	m.pending = true
	m.last = s
}

func (m *routingMeter) finishRound(reason string, usage *llm.Usage, modelName string) {
	if !m.pending {
		return
	}
	s := &m.last
	if reason != "" && reason != "interrupted" {
		s.Failures = 1
		switch reason {
		case "client":
			s.ClientErrors = 1
		case "auth", "forbidden":
			s.AuthErrors = 1
		case "rate_limit":
			s.RateLimits = 1
		case "timeout":
			s.Timeouts = 1
		case "server":
			s.ServerErrors = 1
		default:
			s.OtherErrors = 1
		}
	}
	if usage != nil {
		metrics := usageMetrics(modelName, usage)
		s.Cost = metrics.InputCost + metrics.OutputCost
		s.WithUsage = 1
		s.InputTokens = max(0, usage.PromptTokens)
		if d := usage.PromptTokensDetails; d != nil {
			s.CacheInput = s.InputTokens
			s.CachedTokens = min(s.CacheInput, max(0, d.CachedTokens))
			s.WriteTokens = min(s.CacheInput-s.CachedTokens, max(0, d.WriteCachedTokens))
			if s.AfterSwitch > 0 {
				s.SwitchInput = s.CacheInput
				s.SwitchCached = s.CachedTokens
			}
		}
	}
	observeKey(s.ChannelKeyID, reason)
	RecordRoutingSample(*s)
	m.pending = false
}

func (m *routingMeter) finish() {
	m.finishRound("interrupted", nil, "")
	RecordRoutingSample(RoutingSample{GroupID: m.last.GroupID, ChannelID: m.last.ChannelID, ChannelKeyID: m.last.ChannelKeyID, ModelID: m.last.ModelID,
		Requests: 1, WaitMS: m.wait.Milliseconds(), RetryMS: m.backoff.Milliseconds(), DurationMS: time.Since(m.started).Milliseconds()})
}
