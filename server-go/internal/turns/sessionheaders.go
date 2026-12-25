package turns

import (
	"crypto/rand"
	"fmt"
	"net/url"
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// commandCodeSessionHeader is the header Command Code reads a
// conversation's id from.
const commandCodeSessionHeader = "CommandCode-Session-Id"

var sessionPlaceholder = lazyre.New(`\{\{\s*(?:sessionId|threadId)\s*\}\}`)

// isCommandCodeURL is custom-session-headers.ts isCommandCodeURL: base is
// commandcode.ai or a subdomain of it.
func isCommandCodeURL(base string) bool {
	if base == "" {
		return false
	}
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "commandcode.ai" || strings.HasSuffix(h, ".commandcode.ai")
}

// withSessionHeaders is custom-session-headers.ts withSessionHeaders: a
// custom provider's headers for one chat. Command Code wants every request
// of a conversation to carry the same CommandCode-Session-Id, and a new one
// for a new conversation, so its prompt cache is reused (required on its
// subscription plans from 2026-12-23). `{{sessionId}}` / `{{threadId}}` in
// a header's value become the chat's id, and a provider on commandcode.ai
// gets CommandCode-Session-Id by itself unless one is set (Discord: cgyy).
// A request with no chat behind it gets an id of its own.
func withSessionHeaders(headers []headerEntry, base, threadID string) []headerEntry {
	id := threadID
	sid := func() string {
		if id == "" {
			id = newSessionUUID()
		}
		return id
	}
	var out []headerEntry
	for i, e := range headers {
		s, ok := e.value.(string)
		if !ok || !sessionPlaceholder.MatchString(s) {
			continue
		}
		if out == nil {
			out = append([]headerEntry(nil), headers...)
		}
		out[i].value = sessionPlaceholder.ReplaceAllStringFunc(s, func(string) string { return sid() })
	}
	if out == nil {
		out = headers
	}
	if isCommandCodeURL(base) {
		lower := strings.ToLower(commandCodeSessionHeader)
		for _, e := range out {
			if asciiLower(e.name) == lower && e.value != nil {
				return out
			}
		}
		out = append(append([]headerEntry(nil), out...), headerEntry{commandCodeSessionHeader, sid()})
	}
	return out
}

func newSessionUUID() string {
	var u [16]byte
	_, _ = rand.Read(u[:])
	u[6] = u[6]&0x0f | 0x40
	u[8] = u[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
}
