package claudesub

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The Claude Code "cloaking" of claude-subscription-service.ts
// (buildCloakedRequest, signBillingHeaderCCH): a subscription request has
// to look like the CLI's or Anthropic bills it to extra usage. Go turns on
// the claude-subscription provider call Cloak from their fetch wrapper.

const (
	deviceIDFileName               = ".claude_subscription_device_id"
	cliEntrypoint                  = "cli"
	stainlessPackageVersion        = "0.112.1"
	stainlessRuntimeVersion        = "v22.13.0"
	fingerprintSalt                = "59cf53e54c78"
	cchSeed                 uint64 = 0x6e52736ac806831e
	sessionTTLMin                  = 30 * time.Minute
	sessionTTLMax                  = 300 * time.Minute
	claudeCodePrefix               = "You are Claude Code, Anthropic's official CLI for Claude."
)

var (
	cchPlaceholderRE = lazyre.New(`(x-anthropic-billing-header:[^"]*?\bcch=)00000(;)`)
	deviceIDRE       = lazyre.New(`^[a-f0-9]{64}$`)
)

type cloakSession struct {
	id       string
	lastUsed time.Time
	ttl      time.Duration
}

// ---- XXH64 -----------------------------------------------------------------

const (
	xxhP1 uint64 = 11400714785074694791
	xxhP2 uint64 = 14029467366897019727
	xxhP3 uint64 = 1609587929392839161
	xxhP4 uint64 = 9650029242287828579
	xxhP5 uint64 = 2870177450012600261
)

func xxhRotl(x uint64, r uint) uint64 { return x<<r | x>>(64-r) }
func xxhRound(acc, in uint64) uint64 {
	acc += in * xxhP2
	return xxhRotl(acc, 31) * xxhP1
}
func xxhMerge(acc, v uint64) uint64 {
	acc ^= xxhRound(0, v)
	return acc*xxhP1 + xxhP4
}
func le64(b []byte) uint64 {
	var v uint64
	for k := 7; k >= 0; k-- {
		v = v<<8 | uint64(b[k])
	}
	return v
}
func le32(b []byte) uint64 {
	return uint64(b[0]) | uint64(b[1])<<8 | uint64(b[2])<<16 | uint64(b[3])<<24
}

// xxHash64 is the service's xxHash64 (cespare/xxhash's algorithm).
func xxHash64(buf []byte, seed uint64) uint64 {
	n := len(buf)
	i := 0
	var h uint64
	if n >= 32 {
		v1, v2, v3, v4 := seed+xxhP1+xxhP2, seed+xxhP2, seed, seed-xxhP1
		for ; i <= n-32; i += 32 {
			v1 = xxhRound(v1, le64(buf[i:]))
			v2 = xxhRound(v2, le64(buf[i+8:]))
			v3 = xxhRound(v3, le64(buf[i+16:]))
			v4 = xxhRound(v4, le64(buf[i+24:]))
		}
		h = xxhRotl(v1, 1) + xxhRotl(v2, 7) + xxhRotl(v3, 12) + xxhRotl(v4, 18)
		h = xxhMerge(h, v1)
		h = xxhMerge(h, v2)
		h = xxhMerge(h, v3)
		h = xxhMerge(h, v4)
	} else {
		h = seed + xxhP5
	}
	h += uint64(n)
	for ; i+8 <= n; i += 8 {
		h ^= xxhRound(0, le64(buf[i:]))
		h = xxhRotl(h, 27)*xxhP1 + xxhP4
	}
	if i+4 <= n {
		h ^= le32(buf[i:]) * xxhP1
		h = xxhRotl(h, 23)*xxhP2 + xxhP3
		i += 4
	}
	for ; i < n; i++ {
		h ^= uint64(buf[i]) * xxhP5
		h = xxhRotl(h, 11) * xxhP1
	}
	h ^= h >> 33
	h *= xxhP2
	h ^= h >> 29
	h *= xxhP3
	h ^= h >> 32
	return h
}

// SignCCH is signBillingHeaderCCH: the billing header's cch=00000 becomes
// xxHash64(body, CCH_SEED) & 0xFFFFF as five hex digits. It must be the
// last change to the bytes sent.
func SignCCH(body []byte) []byte {
	loc := cchPlaceholderRE.FindSubmatchIndex(body)
	if loc == nil {
		return body
	}
	cch := fmt.Sprintf("%05x", xxHash64(body, cchSeed)&0xfffff)
	out := make([]byte, 0, len(body))
	out = append(out, body[:loc[3]]...)
	out = append(out, cch...)
	return append(out, body[loc[4]:]...)
}

// ---- identity --------------------------------------------------------------

// DeviceID is getDeviceId(): one 64-hex id per install, kept in
// <userData>/.claude_subscription_device_id.
func (s *Service) DeviceID() string {
	s.cloakMu.Lock()
	defer s.cloakMu.Unlock()
	if s.deviceID != "" {
		return s.deviceID
	}
	p := filepath.Join(s.DataDir, deviceIDFileName)
	if b, err := os.ReadFile(p); err == nil {
		if id := strings.TrimSpace(string(b)); deviceIDRE.MatchString(id) {
			s.deviceID = id
			return id
		}
	}
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	id := hex.EncodeToString(raw)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err == nil {
		err = os.WriteFile(p, []byte(id), 0o600)
		if err != nil {
			log.Printf("[ClaudeSubscription] Failed to persist device id, using in-memory only: %v", err)
		}
	}
	s.deviceID = id
	return id
}

func randomUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// SessionID is getSessionId(key): a UUID per key, reused within a random
// 30–300 minute TTL from its last use.
func (s *Service) SessionID(key string) string {
	s.cloakMu.Lock()
	defer s.cloakMu.Unlock()
	now := s.now()
	if e, ok := s.sessions[key]; ok && now.Sub(e.lastUsed) < e.ttl {
		e.lastUsed = now
		return e.id
	}
	for k, e := range s.sessions {
		if now.Sub(e.lastUsed) >= e.ttl {
			delete(s.sessions, k)
		}
	}
	if s.sessions == nil {
		s.sessions = map[string]*cloakSession{}
	}
	span := int64(sessionTTLMax - sessionTTLMin)
	r, _ := rand.Int(rand.Reader, big.NewInt(span))
	e := &cloakSession{id: randomUUID(), lastUsed: now, ttl: sessionTTLMin + time.Duration(r.Int64())}
	s.sessions[key] = e
	return e.id
}

// claimedVersion is getClaimedCliVersion() after refreshClaimedCliVersion():
// a stale probe runs (and is waited for) first.
func (s *Service) claimedVersion() string {
	s.maybeProbe()
	for range 120 {
		s.verMu.Lock()
		probing, v := s.probing, s.version
		s.verMu.Unlock()
		if !probing {
			if v == "" {
				v = cliVersionFloor
			}
			return v
		}
		time.Sleep(100 * time.Millisecond)
	}
	s.verMu.Lock()
	v := s.version
	s.verMu.Unlock()
	if v == "" {
		v = cliVersionFloor
	}
	return v
}

// jsCharAt is messageText[i] || '0' over UTF-16 code units.
func jsCharAt(s string, i int) string {
	u := utf16.Encode([]rune(s))
	if i >= len(u) {
		return "0"
	}
	// A lone surrogate becomes U+FFFD, as in Node's UTF-8 encoding of it.
	return string(rune(u[i]))
}

// fingerprint is computeFingerprint.
func fingerprint(text, version string) string {
	in := fingerprintSalt + jsCharAt(text, 4) + jsCharAt(text, 7) + jsCharAt(text, 20) + version
	h := sha256.Sum256([]byte(in))
	return hex.EncodeToString(h[:])[:3]
}

// firstUserText is extractFirstUserMessageText.
func firstUserText(messages any) string {
	arr, _ := messages.([]any)
	for _, m := range arr {
		o, _ := m.(*jsjson.Object)
		if o == nil {
			continue
		}
		if role, _ := o.Get("role"); role != "user" {
			continue
		}
		c, _ := o.Get("content")
		switch x := c.(type) {
		case string:
			return x
		case []any:
			for _, b := range x {
				bo, _ := b.(*jsjson.Object)
				if bo == nil {
					continue
				}
				if t, _ := bo.Get("type"); t == "text" {
					txt, _ := bo.Get("text")
					s, _ := txt.(string)
					return s
				}
			}
		}
		return ""
	}
	return ""
}

func blockText(b any) (string, bool) {
	o, _ := b.(*jsjson.Object)
	if o == nil {
		return "", false
	}
	t, _ := o.Get("text")
	s, ok := t.(string)
	return s, ok
}

// BetaHeader is buildAnthropicBetaHeader.
func BetaHeader(model string) string {
	if strings.Contains(strings.ToLower(model), "haiku") {
		return "oauth-2025-04-20,interleaved-thinking-2025-05-14,redact-thinking-2026-02-12,context-management-2025-06-27,prompt-caching-scope-2026-01-05,claude-code-20250219"
	}
	return "claude-code-20250219,oauth-2025-04-20,interleaved-thinking-2025-05-14,redact-thinking-2026-02-12,context-management-2025-06-27,prompt-caching-scope-2026-01-05,advanced-tool-use-2025-11-20,effort-2025-11-24"
}

// Header is one cloaking header, in Node's order.
type Header struct{ Name, Value string }

func stainlessArch() string {
	switch runtime.GOARCH {
	case "arm64":
		return "arm64"
	case "amd64":
		return "x64"
	}
	return "x86"
}

func stainlessOS() string {
	switch runtime.GOOS {
	case "darwin":
		return "MacOS"
	case "windows":
		return "Windows"
	case "freebsd":
		return "FreeBSD"
	}
	return "Linux"
}

// Cloak is buildCloakedRequest: body with the billing header and the
// Claude Code prefix first in system and metadata.user_id set, plus the
// headers to merge over the SDK's. The billing header's cch is still the
// placeholder; SignCCH the final bytes.
func (s *Service) Cloak(body *jsjson.Object, model, sessionKey string, streaming bool) (*jsjson.Object, []Header) {
	version := s.claimedVersion()
	deviceID := s.DeviceID()
	account, _ := s.AccountUUID().(string)
	sessionID := s.SessionID(sessionKey)

	out := jsjson.NewObject()
	if body != nil {
		out = body.Clone()
	}
	var remaining []any
	switch sys, _ := out.Get("system"); x := sys.(type) {
	case []any:
		remaining = append(remaining, x...)
	case string:
		if x != "" {
			remaining = []any{jsjson.Obj("type", "text", "text", x)}
		}
	}
	take := func(match func(string) bool) any {
		for i, b := range remaining {
			if t, ok := blockText(b); ok && match(t) {
				remaining = append(remaining[:i:i], remaining[i+1:]...)
				return b
			}
		}
		return nil
	}
	billing := take(func(t string) bool { return strings.Contains(t, "x-anthropic-billing-header") })
	if billing == nil {
		msgs, _ := out.Get("messages")
		fp := fingerprint(firstUserText(msgs), version)
		billing = jsjson.Obj("type", "text", "text", "x-anthropic-billing-header: cc_version="+version+"."+fp+"; cc_entrypoint="+cliEntrypoint+"; cch=00000;")
	}
	prefix := take(func(t string) bool { return strings.Contains(t, "You are Claude Code") })
	if prefix == nil {
		prefix = jsjson.Obj("type", "text", "text", claudeCodePrefix, "cache_control", jsjson.Obj("type", "ephemeral"))
	}
	out.Set("system", append([]any{billing, prefix}, remaining...))

	meta := jsjson.NewObject()
	if m, ok := out.Get("metadata"); ok {
		if mo, _ := m.(*jsjson.Object); mo != nil {
			meta = mo.Clone()
		}
	}
	uid, _ := jsjson.Marshal(jsjson.Obj("device_id", deviceID, "account_uuid", account, "session_id", sessionID))
	meta.Set("user_id", string(uid))
	out.Set("metadata", meta)

	accept := "application/json"
	if streaming {
		accept = "text/event-stream"
	}
	headers := []Header{
		{"user-agent", "claude-cli/" + version + " (external, cli)"},
		{"X-Claude-Code-Session-Id", sessionID},
		{"anthropic-beta", BetaHeader(model)},
		{"anthropic-dangerous-direct-browser-access", "true"},
		{"anthropic-version", "2023-06-01"},
		{"x-app", "cli"},
		{"x-client-request-id", randomUUID()},
		{"Accept", accept},
		{"X-Stainless-Lang", "js"},
		{"X-Stainless-Package-Version", stainlessPackageVersion},
		{"X-Stainless-Runtime", "node"},
		{"X-Stainless-Runtime-Version", stainlessRuntimeVersion},
		{"X-Stainless-Arch", stainlessArch()},
		{"X-Stainless-Os", stainlessOS()},
		{"X-Stainless-Timeout", "600"},
		{"X-Stainless-Retry-Count", "0"},
	}
	return out, headers
}

// TurnAccessToken is getAccessToken() for a turn's fetch.
func (s *Service) TurnAccessToken(ctx context.Context) (string, error) {
	v, err := s.AccessToken(ctx)
	if err != nil {
		return "", err
	}
	t, _ := v.(string)
	return t, nil
}
