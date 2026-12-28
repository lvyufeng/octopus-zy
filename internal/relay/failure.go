package relay

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/looplj/axonhub/llm/httpclient"
)

type upstreamFailure struct {
	reason string
	code   int
	delay  time.Duration
}

// Only use structured upstream errors. A number in an error body may be
// unrelated to the actual request status.
func classifyFailure(err error, timeout bool) upstreamFailure {
	f := upstreamFailure{reason: "other"}
	var failure *httpclient.Error
	if timeout || errors.Is(err, context.DeadlineExceeded) {
		f.reason = "timeout"
	} else if errors.As(err, &failure) {
		f.code = failure.StatusCode
		switch {
		case f.code == 401:
			f.reason = "auth"
		case f.code == 403:
			f.reason = "forbidden"
		case f.code == 429:
			f.reason = "rate_limit"
		case f.code == 408 || f.code == 504:
			f.reason = "timeout"
		case f.code == 400 || f.code == 413 || f.code == 422:
			f.reason = "client"
		case f.code >= 500:
			f.reason = "server"
		}
		f.delay = retryAfter(failure.Headers.Get("Retry-After"), time.Now())
	}
	return f
}

func retryAfter(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if secs, err := strconv.ParseInt(raw, 10, 64); err == nil && secs >= 0 {
		return time.Duration(min(secs, 86400)) * time.Second
	}
	if t, err := http.ParseTime(raw); err == nil {
		return max(0, min(t.Sub(now), 24*time.Hour))
	}
	return 0
}
