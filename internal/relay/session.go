package relay

import (
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"net/http"
	"strings"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/tidwall/gjson"
)

// Session hints influence routing only. The index contains no prompt or identifier text.
func hintDigest(keyID int, protocol model.Protocol, kind, value string) [32]byte {
	h := sha256.New()
	var scope [9]byte
	binary.BigEndian.PutUint64(scope[:8], uint64(keyID))
	scope[8] = byte(protocol)
	h.Write(scope[:])
	h.Write([]byte(kind))
	h.Write([]byte{0})
	h.Write([]byte(value))
	var digest [32]byte
	h.Sum(digest[:0])
	return digest
}

func sessionKey(headers http.Header, body []byte, protocol model.Protocol, keyID int) [32]byte {
	for _, name := range []string{"X-Session-Id", "Session-Id", "Session_id", "X-Claude-Code-Session-Id"} {
		if id := strings.TrimSpace(headers.Get(name)); id != "" {
			return hintDigest(keyID, protocol, "session", id)
		}
	}
	for _, field := range []string{"metadata.session_id", "prompt_cache_key"} {
		if id := strings.TrimSpace(gjson.GetBytes(body, field).Str); id != "" {
			return hintDigest(keyID, protocol, field, id)
		}
	}
	// Some clients encode a session inside metadata.user_id. A plain user ID
	// alone is not a conversation and would funnel unrelated work into one slot.
	user := gjson.GetBytes(body, "metadata.user_id").Str
	if id := gjson.Get(user, "session_id").Str; id != "" {
		return hintDigest(keyID, protocol, "session", id)
	}
	if _, id, ok := strings.Cut(user, "_session_"); ok && id != "" {
		return hintDigest(keyID, protocol, "session", id)
	}

	field := "messages"
	if protocol == model.ProtocolOpenAIResponse {
		field = "input"
	}
	messages := gjson.GetBytes(body, field)
	if messages.Type == gjson.String && messages.Str != "" {
		return hintDigest(keyID, protocol, "user", messages.Str)
	}
	var digest [32]byte
	messages.ForEach(func(_, msg gjson.Result) bool {
		if msg.Get("role").Str != "user" {
			return true
		}
		content := msg.Get("content")
		if content.IsArray() {
			// Use the first text block. A later turn can append tool results
			// or change per-block cache directives without changing the prefix.
			content = content.Get("#(text!=\"\").text")
		}
		if content.Str != "" {
			digest = hintDigest(keyID, protocol, "user", content.Str)
		}
		return false
	})
	return digest
}

type sessionScope struct {
	groupID int
	digest  [32]byte
}

type binding struct {
	scope           sessionScope
	itemID, grantID int
	lastUsed        time.Time
	inFlight        int
	warm            bool // At least one upstream response was committed.
	keyID           int
}

// These structures share routeMu with capacity selection. Insert at admission,
// before the first response, so parallel requests cannot choose different members.
const maxBindings = 8192

var sessionIndex = make(map[sessionScope]*list.Element)
var sessionOrder list.List

func dropBindingLocked(el *list.Element) {
	delete(sessionIndex, el.Value.(*binding).scope)
	sessionOrder.Remove(el)
}

func findBindingLocked(scope sessionScope, ttl time.Duration, now time.Time) *binding {
	el := sessionIndex[scope]
	if el == nil {
		return nil
	}
	b := el.Value.(*binding)
	if b.inFlight == 0 && now.Sub(b.lastUsed) >= ttl {
		dropBindingLocked(el)
		return nil
	}
	sessionOrder.MoveToFront(el)
	return b
}

func bindLocked(scope sessionScope, item model.GroupItem, now time.Time) *binding {
	if scope.digest == ([32]byte{}) {
		return nil
	}
	if el := sessionIndex[scope]; el != nil {
		b := el.Value.(*binding)
		if b.itemID == item.ID && b.grantID == item.ChannelGrantID {
			sessionOrder.MoveToFront(el)
			b.lastUsed = now
			return b
		}
		dropBindingLocked(el)
	}
	if sessionOrder.Len() >= maxBindings {
		dropBindingLocked(sessionOrder.Back())
	}
	b := &binding{scope: scope, itemID: item.ID, grantID: item.ChannelGrantID, lastUsed: now}
	sessionIndex[scope] = sessionOrder.PushFront(b)
	return b
}
