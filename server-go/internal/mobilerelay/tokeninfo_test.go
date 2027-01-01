package mobilerelay

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func fakeRelayToken(payload string) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." + enc([]byte(payload)) + ".sig"
}

func TestTokenRejectionNamesAnExpiredToken(t *testing.T) {
	now := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
	expired := fakeRelayToken(`{"sub":"u1","aud":"alma-relay","exp":1796195340}`) // 2026-12-02 07:09 UTC
	fresh := fakeRelayToken(`{"sub":"u1","aud":"alma-relay","exp":1801379340}`)
	said := "Sign in with your Alma account to use this relay"

	got := tokenRejection(expired, said, now)
	if !strings.Contains(got, "expired on 2026-12-02 07:09 UTC") || !strings.Contains(got, "Settings → Remote Access") {
		t.Fatalf("expired: %q", got)
	}
	if got := tokenRejection(fresh, said, now); got != said {
		t.Fatalf("fresh: %q", got)
	}
	if got := tokenRejection("", said, now); got != said {
		t.Fatalf("none: %q", got)
	}
	if got := tokenRejection("not-a-jwt", said, now); got != said {
		t.Fatalf("garbage: %q", got)
	}

	for key, want := range map[string]string{
		"":          "no Alma account token",
		expired:     "expired 2026-12-02 07:09 UTC",
		fresh:       "valid until 2027-01-31",
		"not-a-jwt": "without an expiry (9 characters)",
	} {
		if got := describeRelayToken(key, now); !strings.Contains(got, want) {
			t.Errorf("describe(%q) = %q, want %q", key, got, want)
		}
		if key != "" && strings.Contains(describeRelayToken(key, now), key) {
			t.Errorf("the token itself is in the log line")
		}
	}
}

func TestExpiredTokenErrorFrameAnd4401Backoff(t *testing.T) {
	expired := fakeRelayToken(`{"sub":"u1","aud":"alma-relay","exp":1700000000}`)
	c := NewClient(ClientConfig{
		ServerURL:       "http://127.0.0.1:1",
		ConnectCode:     "test-code",
		RegistrationKey: expired,
	})
	c.t.reconnectMin = 10 * time.Millisecond
	c.t.reconnectMax = 50 * time.Millisecond
	c.reconnectDelay = c.t.reconnectMin
	c.stopped = true // avoid spawning timers on disconnect

	c.handleFrame(frameOf("t", "error", "message", "Sign in with your Alma account to use this relay"))
	if c.lastError == nil || !strings.Contains(*c.lastError, "expired on") {
		t.Fatalf("error frame lost expiry hint: %v", c.lastError)
	}

	rc := &relayConn{cancel: func() {}, out: newWSWriter(), hbStop: make(chan struct{}), key: expired}
	c.conn = rc
	c.stopped = false
	c.onClose(rc, relayCloseBadToken, "Relay token required")
	c.mu.Lock()
	if c.reconnectTimer != nil {
		c.reconnectTimer.Stop()
		c.reconnectTimer = nil
	}
	c.stopped = true
	lastErr := ""
	if c.lastError != nil {
		lastErr = *c.lastError
	}
	c.mu.Unlock()
	if !strings.Contains(lastErr, "expired on") {
		t.Fatalf("4401 close lost expiry hint: %q", lastErr)
	}
}
