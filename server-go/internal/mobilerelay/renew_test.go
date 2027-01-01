package mobilerelay

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/settings"
)

var tokenSerial atomic.Int32

// accountToken is a relay token of email that ends at exp.
func accountToken(email string, exp time.Time) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." +
		enc([]byte(fmt.Sprintf(`{"sub":"u1","email":%q,"aud":"alma-relay","exp":%d}`, email, exp.Unix()))) + ".sig" +
		strconv.Itoa(int(tokenSerial.Add(1)))
}

// refreshRig is a Renewer on a real settings row, with a refresh endpoint
// whose answers the test chooses.
type refreshRig struct {
	r       *Renewer
	db      *sql.DB
	set     *settings.Service
	srv     *httptest.Server
	asked   atomic.Int32
	mu      sync.Mutex
	answer  func(token string) (int, string)
	now     time.Time
	tokens  []string // what was sent
	told    []SignIn
	renewed int
}

const rigRelay = "http://relay.test"

func relayRow(url, key string, more string) string {
	return `{"theme":"dark","mobileRelay":{"enabled":true,"serverUrl":"` + url + `","connectCode":"code-1","registrationKey":"` + key + `","retiredCodes":[{"code":"c0","at":1}]` + more + `}}`
}

func newRefreshRig(t *testing.T, stored string, rt *Runtime) *refreshRig {
	t.Helper()
	g := &refreshRig{db: routetest.DB(t, schema), now: time.Now()}
	if _, err := g.db.Exec(`INSERT INTO app_settings VALUES ('default', ?, 'x', 'x')`, stored); err != nil {
		t.Fatal(err)
	}
	g.set = &settings.Service{DB: func() *sql.DB { return g.db }}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.asked.Add(1)
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.Method != http.MethodPost {
			t.Errorf("method %s", r.Method)
		}
		g.mu.Lock()
		g.tokens = append(g.tokens, tok)
		answer := g.answer
		g.mu.Unlock()
		status, body := answer(tok)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(g.srv.Close)
	g.r = NewRenewer(RenewerConfig{
		Relay: rt, Settings: g.set.Stored, Mutate: g.set.Mutate, URL: g.srv.URL, AccountRelay: rigRelay,
		Renewed: func(context.Context, *jsonx.Object) { g.renewed++ },
		Changed: func(a SignIn) { g.mu.Lock(); g.told = append(g.told, a); g.mu.Unlock() },
		now:     func() time.Time { g.mu.Lock(); defer g.mu.Unlock(); return g.now },
	})
	return g
}

func (g *refreshRig) set200(tok string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.answer = func(string) (int, string) { return 200, `{"token":"` + tok + `","expiresAt":1}` }
}

func (g *refreshRig) fail(status int, body string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.answer = func(string) (int, string) { return status, body }
}

func (g *refreshRig) pass(d time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.now = g.now.Add(d)
}

func (g *refreshRig) row(t *testing.T) string {
	t.Helper()
	var s string
	if err := g.db.QueryRow(`SELECT settings_data FROM app_settings`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

const day = 24 * time.Hour

// Half its life before the end the token is traded for a fresh one; the
// pairing code and the phones' retired codes are not touched.
func TestRenewerRenewsAheadOfTime(t *testing.T) {
	old := accountToken("a@example.com", time.Now().Add(20*day))
	fresh := accountToken("a@example.com", time.Now().Add(60*day))
	g := newRefreshRig(t, relayRow(rigRelay, old, ""), nil)
	g.set200(fresh)
	if d := g.r.look(context.Background()); d != 0 {
		t.Fatalf("after a renewal it looks again at once, not in %v", d)
	}
	if got, want := g.row(t), relayRow(rigRelay, fresh, ""); got != want {
		t.Fatalf("stored\n%s\nwant\n%s", got, want)
	}
	if g.renewed != 1 || len(g.tokens) != 1 || g.tokens[0] != old {
		t.Fatalf("renewed %d, sent %d", g.renewed, len(g.tokens))
	}
	// The fresh one has its time.
	if d := g.r.look(context.Background()); d != renewTick || g.asked.Load() != 1 {
		t.Fatalf("next look in %v, asked %d", d, g.asked.Load())
	}
	// The clients hear the new end date, and nothing else.
	if a := g.r.SignIn(); a.State != "ok" || a.NeedsSignIn || len(g.told) != 1 || g.told[0] != a {
		t.Fatalf("sign-in %+v told %v", a, g.told)
	}
}

func TestRenewerLeavesATokenWithTimeAlone(t *testing.T) {
	g := newRefreshRig(t, relayRow(rigRelay, accountToken("a@example.com", time.Now().Add(31*day)), ""), nil)
	g.fail(500, "")
	if d := g.r.look(context.Background()); d != renewTick || g.asked.Load() != 0 {
		t.Fatalf("look in %v, asked %d", d, g.asked.Load())
	}
	g.pass(day + time.Minute)
	g.r.look(context.Background())
	if g.asked.Load() != 1 {
		t.Fatalf("due, asked %d", g.asked.Load())
	}
}

// A computer that was off when its token ran out: renewed at the start.
func TestRenewerRenewsAnExpiredToken(t *testing.T) {
	fresh := accountToken("a@example.com", time.Now().Add(60*day))
	g := newRefreshRig(t, relayRow(rigRelay, accountToken("a@example.com", time.Now().Add(-2*day)), ""), nil)
	g.set200(fresh)
	g.r.look(context.Background())
	g.r.look(context.Background())
	if a := g.r.SignIn(); a.State != "ok" || g.renewed != 1 {
		t.Fatalf("%+v renewed %d", a, g.renewed)
	}
	for _, a := range g.told {
		if a.NeedsSignIn {
			t.Fatalf("the user was asked to sign in although it renewed: %+v", a)
		}
	}
}

// The account's token put away while a self-hosted relay is in use is kept
// alive too, and that relay's own key goes nowhere.
func TestRenewerPutAwayTokenAndForeignKeys(t *testing.T) {
	old := accountToken("a@example.com", time.Now().Add(5*day))
	fresh := accountToken("a@example.com", time.Now().Add(60*day))
	more := func(k string) string {
		return `,"registrationKeys":{"http://b.test":"kb","` + rigRelay + `":"` + k + `"}`
	}
	g := newRefreshRig(t, relayRow("http://own.test", "own-key", more(old)), nil)
	g.set200(fresh)
	g.r.look(context.Background())
	if got, want := g.row(t), relayRow("http://own.test", "own-key", more(fresh)); got != want {
		t.Fatalf("stored\n%s\nwant\n%s", got, want)
	}

	// Even a JWT at another relay is not sent to api.alma.now.
	for _, key := range []string{"own-key", accountToken("a@example.com", time.Now().Add(-day))} {
		g = newRefreshRig(t, relayRow("http://own.test", key, ""), nil)
		g.fail(500, "")
		g.r.look(context.Background())
		if g.asked.Load() != 0 {
			t.Fatal("a self-hosted relay's key was sent away")
		}
	}
}

// Refused for good: said once, asked again only a day later, and a new
// sign-in starts over.
func TestRenewerPermanentRefusal(t *testing.T) {
	for _, c := range []struct {
		status int
		code   string
	}{{401, "expired_too_long"}, {401, "invalid_token"}, {403, "account_not_found"}, {403, "account_banned"}} {
		logFile := filepath.Join(t.TempDir(), "relay.log")
		rt := NewRuntime(RuntimeConfig{})
		rt.log.SetFile(logFile)
		g := newRefreshRig(t, relayRow(rigRelay, accountToken("a@example.com", time.Now().Add(-61*day)), ""), rt)
		before := g.row(t)
		g.fail(c.status, `{"error":"no","code":"`+c.code+`"}`)
		if d := g.r.look(context.Background()); d != renewTick {
			t.Fatalf("%s: next look in %v", c.code, d)
		}
		for range 23 {
			g.pass(time.Hour)
			g.r.look(context.Background())
		}
		if g.asked.Load() != 1 {
			t.Fatalf("%s: asked %d times in a day", c.code, g.asked.Load())
		}
		want := SignIn{State: "expired", Reason: c.code, NeedsSignIn: true, ExpiresAt: g.r.SignIn().ExpiresAt}
		if a := g.r.SignIn(); a != want || len(g.told) != 1 || g.told[0] != want {
			t.Fatalf("%s: %+v told %+v", c.code, a, g.told)
		}
		g.pass(time.Hour)
		g.r.look(context.Background())
		if g.asked.Load() != 2 || len(g.told) != 1 {
			t.Fatalf("%s: a day later asked %d told %d", c.code, g.asked.Load(), len(g.told))
		}
		if g.row(t) != before {
			t.Fatalf("%s: the settings changed", c.code)
		}
		rt.Close()
		b, _ := os.ReadFile(logFile)
		if n := strings.Count(string(b), "cannot be renewed ("+c.code+")"); n != 1 {
			t.Fatalf("%s: logged %d times\n%s", c.code, n, b)
		}
		if strings.Contains(string(b), g.tokens[0]) || strings.Contains(string(b), "a@example.com") {
			t.Fatalf("%s: the log names the account or the token", c.code)
		}

		// Signed in again: fine at once.
		if _, err := g.db.Exec(`UPDATE app_settings SET settings_data = ?`, relayRow(rigRelay, accountToken("a@example.com", g.now.Add(60*day)), "")); err != nil {
			t.Fatal(err)
		}
		g.r.look(context.Background())
		if a := g.r.SignIn(); a.State != "ok" || a.NeedsSignIn || len(g.told) != 2 {
			t.Fatalf("%s: after a sign-in %+v", c.code, a)
		}
	}
}

// Banned while the token still works: the end is announced two weeks ahead,
// and only with Remote Access on.
func TestRenewerExpiring(t *testing.T) {
	stored := relayRow(rigRelay, accountToken("a@example.com", time.Now().Add(20*day)), "")
	g := newRefreshRig(t, stored, nil)
	g.fail(403, `{"code":"account_banned"}`)
	g.r.look(context.Background())
	if a := g.r.SignIn(); a.State != "ok" || a.NeedsSignIn {
		t.Fatalf("20 days ahead %+v", a)
	}
	g.pass(7 * day)
	g.r.look(context.Background())
	if a := g.r.SignIn(); a.State != "expiring" || !a.NeedsSignIn || a.Reason != "account_banned" {
		t.Fatalf("13 days ahead %+v", a)
	}
	off := newRefreshRig(t, strings.Replace(stored, `"enabled":true`, `"enabled":false`, 1), nil)
	off.pass(21 * day)
	off.fail(403, `{"code":"account_banned"}`)
	off.r.look(context.Background())
	for _, a := range append(off.told, off.r.SignIn()) {
		if a.NeedsSignIn {
			t.Fatalf("Remote Access off, yet the user is told: %+v", a)
		}
	}
}

// Failures that may pass: retried ever more seldom, and no word to the user,
// whose computer may simply be offline.
func TestRenewerTemporaryFailures(t *testing.T) {
	for name, answer := range map[string][2]string{
		"server error":        {"503", `{"code":"not_configured"}`},
		"hotel wifi page":     {"403", `<html>Please sign in to the Wi-Fi</html>`},
		"unknown code":        {"401", `{"code":"something_new"}`},
		"an older token":      {"200", `{"token":"` + accountToken("a@example.com", time.Now().Add(-9*day)) + `"}`},
		"another account":     {"200", `{"token":"` + accountToken("b@example.com", time.Now().Add(60*day)) + `"}`},
		"no token":            {"200", `{}`},
		"somebody's redirect": {"302", ``},
	} {
		g := newRefreshRig(t, relayRow(rigRelay, accountToken("a@example.com", time.Now().Add(-day)), ""), nil)
		before := g.row(t)
		status, _ := strconv.Atoi(answer[0])
		g.fail(status, answer[1])
		var waits []time.Duration
		for range 9 {
			d := g.r.look(context.Background())
			waits = append(waits, d.Round(time.Second))
			g.pass(d)
		}
		if got := fmt.Sprint(waits); got != "[1m0s 2m0s 4m0s 8m0s 16m0s 32m0s 1h0m0s 1h0m0s 1h0m0s]" {
			t.Fatalf("%s: waits %s", name, got)
		}
		if g.asked.Load() != 9 || g.row(t) != before || g.renewed != 0 {
			t.Fatalf("%s: asked %d renewed %d", name, g.asked.Load(), g.renewed)
		}
		if a := g.r.SignIn(); a.State != "renewing" || a.NeedsSignIn {
			t.Fatalf("%s: %+v", name, a)
		}
	}
}

// Signed in with another account, or turned to another relay, while the
// request was out: what the user did counts.
func TestRenewerKeepsAChangeMadeMeanwhile(t *testing.T) {
	old := accountToken("a@example.com", time.Now().Add(day))
	other := accountToken("b@example.com", time.Now().Add(60*day))
	for _, meanwhile := range []string{relayRow(rigRelay, other, ""), relayRow(rigRelay, "", "")} {
		g := newRefreshRig(t, relayRow(rigRelay, old, ""), nil)
		fresh := accountToken("a@example.com", time.Now().Add(60*day))
		g.answer = func(string) (int, string) {
			if _, err := g.db.Exec(`UPDATE app_settings SET settings_data = ?`, meanwhile); err != nil {
				t.Error(err)
			}
			return 200, `{"token":"` + fresh + `"}`
		}
		if d := g.r.look(context.Background()); d != 0 || g.row(t) != meanwhile || g.renewed != 0 {
			t.Fatalf("wait %v renewed %d row %s", d, g.renewed, g.row(t))
		}
	}
}

// ---- with a relay ----------------------------------------------------------

func liveConfig(url, key string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("serverUrl", url)
	o.Set("connectCode", "code-1")
	o.Set("registrationKey", key)
	o.Set("e2eEncryption", false)
	o.Set("deviceName", "Mac")
	o.Set("retiredCodes", []any{})
	return o
}

func (a *agentSide) refuse(t *testing.T) *jsonx.Object {
	t.Helper()
	reg := a.nextJSON(t, "register")
	a.sendJSON(t, "t", "error", "message", "Sign in with your Alma account to use this relay")
	_ = a.ws.Close(4401, "Relay token required")
	return reg
}

// The whole way: the relay refuses the token that ran out, it is renewed, and
// the client is back with the same code, without a new client.
func TestRefusedTokenIsRenewedAndTheLinkComesBack(t *testing.T) {
	relay := newMockRelay(t)
	tm := fastTiming
	tm.refusedMin = time.Hour // only the new token may dial again
	rt := NewRuntime(RuntimeConfig{timing: &tm})
	t.Cleanup(rt.Close)
	old := accountToken("a@example.com", time.Now().Add(-time.Hour))
	fresh := accountToken("a@example.com", time.Now().Add(60*day))
	g := newRefreshRig(t, relayRow(relay.srv.URL, old, ""), rt)
	g.r.cfg.AccountRelay = relay.srv.URL
	g.set200(fresh)
	g.r.cfg.Renewed = func(_ context.Context, saved *jsonx.Object) {
		relay, _ := relaySection(saved)
		rt.Apply(liveConfig(relay.Val("serverUrl").(string), relay.Val("registrationKey").(string)))
	}
	rt.Apply(liveConfig(relay.srv.URL, old))
	main := rt.Main()
	if reg := relay.accept(t).refuse(t); reg.Val("key") != old {
		t.Fatal("the first try did not use the stored token")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { g.r.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	a := relay.accept(t)
	if reg := a.register(t, 3); reg.Val("key") != fresh || a.th != sha("code-1") {
		t.Fatal("the link did not come back with the fresh token and the same code")
	}
	waitState(t, main, "connected")
	if rt.Main() != main {
		t.Fatal("the client was replaced")
	}
	waitFor(t, "sign-in ok", func() bool { return g.r.SignIn().State == "ok" })
}

// Refused right after a renewal, renewing again is no way out: say so.
func TestRefusedFreshTokenIsShown(t *testing.T) {
	relay := newMockRelay(t)
	tm := fastTiming
	tm.refusedMin = time.Hour
	rt := NewRuntime(RuntimeConfig{timing: &tm})
	t.Cleanup(rt.Close)
	old := accountToken("a@example.com", time.Now().Add(-time.Hour))
	fresh := accountToken("a@example.com", time.Now().Add(60*day))
	g := newRefreshRig(t, relayRow(relay.srv.URL, old, ""), rt)
	g.r.cfg.AccountRelay = relay.srv.URL
	g.set200(fresh)
	g.r.look(context.Background())
	rt.Apply(liveConfig(relay.srv.URL, fresh))
	relay.accept(t).refuse(t)
	waitFor(t, "refusal", func() bool { _, n := rt.Refused(); return n == 1 })
	g.r.look(context.Background())
	if a := g.r.SignIn(); a.State != "refused" || !a.NeedsSignIn || g.asked.Load() != 1 {
		t.Fatalf("%+v asked %d", a, g.asked.Load())
	}
}

// A self-hosted relay's wrong key (4003) is told, and nothing is sent away.
func TestRefusedSelfHostedKeyIsShown(t *testing.T) {
	relay := newMockRelay(t)
	tm := fastTiming
	tm.refusedMin = time.Hour
	rt := NewRuntime(RuntimeConfig{timing: &tm})
	t.Cleanup(rt.Close)
	g := newRefreshRig(t, relayRow(relay.srv.URL, "own-key", ""), rt)
	g.fail(500, "")
	rt.Apply(liveConfig(relay.srv.URL, "own-key"))
	a := relay.accept(t)
	a.nextJSON(t, "register")
	a.sendJSON(t, "t", "error", "message", "Invalid registration key")
	_ = a.ws.Close(4003, "Invalid registration key")
	waitFor(t, "refusal", func() bool { _, n := rt.Refused(); return n == 1 })
	g.r.look(context.Background())
	if a := g.r.SignIn(); a != (SignIn{State: "refused", Reason: "relay_key", NeedsSignIn: true}) || g.asked.Load() != 0 {
		t.Fatalf("%+v asked %d", a, g.asked.Load())
	}
}

// A fresh token of the same account while the link is up: the socket and the
// client stay; another account's token starts a new client.
func TestRenewedTokenKeepsALiveLink(t *testing.T) {
	relay := newMockRelay(t)
	rt := NewRuntime(RuntimeConfig{timing: &fastTiming})
	t.Cleanup(rt.Close)
	t1 := accountToken("a@example.com", time.Now().Add(day))
	t2 := accountToken("a@example.com", time.Now().Add(60*day))
	rt.Apply(liveConfig(relay.srv.URL, t1))
	main := rt.Main()
	a := relay.accept(t)
	a.register(t, 3)
	waitState(t, main, "connected")
	rt.Apply(liveConfig(relay.srv.URL, t2))
	select {
	case <-a.closed:
		t.Fatal("the link was dropped for a renewed token")
	case <-relay.agents:
		t.Fatal("a second link was opened")
	case <-time.After(150 * time.Millisecond):
	}
	if rt.Main() != main {
		t.Fatal("the client was replaced")
	}
	// The next register, whenever it comes, uses the fresh one.
	_ = a.ws.Close(websocket.StatusInternalError, "relay restarts")
	if reg := relay.accept(t).register(t, 3); reg.Val("key") != t2 {
		t.Fatal("the old token was used again")
	}
	rt.Apply(liveConfig(relay.srv.URL, accountToken("b@example.com", time.Now().Add(60*day))))
	if rt.Main() == main {
		t.Fatal("another account went on with the old client")
	}
}

// The day it ran out the relay was asked every 75 s: the watchdog took the
// wait for a stuck dial. Refusals space out, are logged once, and the
// watchdog lets them be.
func TestRefusalsSpaceOut(t *testing.T) {
	relay := newMockRelay(t)
	tm := fastTiming
	tm.refusedMin = 30 * time.Millisecond
	tm.refusedMax = 480 * time.Millisecond
	tm.dialStuck = 20 * time.Millisecond
	tm.watchdog = 5 * time.Millisecond
	logFile := filepath.Join(t.TempDir(), "relay.log")
	lg := &Logger{}
	lg.SetFile(logFile)
	var heard atomic.Int32
	c := startClient(t, ClientConfig{ServerURL: relay.srv.URL, ConnectCode: "c", RegistrationKey: "k", Log: lg,
		OnRefused: func() { heard.Add(1) }}, tm)
	var at []time.Time
	for range 5 {
		a := relay.accept(t)
		at = append(at, time.Now())
		a.refuse(t)
	}
	for i, least := range []time.Duration{30, 120, 480, 480} {
		if gap := at[i+1].Sub(at[i]); gap < least*time.Millisecond {
			t.Fatalf("retry %d after %v, want at least %vms", i+1, gap, int(least))
		}
	}
	waitFor(t, "five refusals", func() bool { k, n := c.Refused(); return k == "k" && n == 5 && heard.Load() == 5 })
	b, _ := os.ReadFile(logFile)
	if n := strings.Count(string(b), "Relay rejected connection"); n != 1 {
		t.Fatalf("logged %d times\n%s", n, b)
	}
	// Accepted again: the count starts over.
	relay.accept(t).register(t, 3)
	waitState(t, c, "connected")
	if _, n := c.Refused(); n != 0 {
		t.Fatalf("refusals %d after a good register", n)
	}
}

// ---- the route -------------------------------------------------------------

func TestSignInRoute(t *testing.T) {
	a := SignIn{State: "expired", ExpiresAt: 1_800_000_000_000, Reason: "account_banned", NeedsSignIn: true}
	reg, _ := setupWith(t, `{}`, func(s *Service) { s.SignIn = func() SignIn { return a } })
	get := func(path string) (int, string) {
		w, err := routetest.Do(t, reg, http.MethodGet, path, "")
		if err != nil {
			t.Fatal(err)
		}
		return w.Code, w.Body.String()
	}
	want := `{"state":"expired","expiresAt":1800000000000,"reason":"account_banned","needsSignIn":true}`
	if code, body := get(SignInPath); code != 200 || body != want {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := get("/api/mobile-relay/status"); code != 200 || !strings.Contains(body, `"signIn":`+want) {
		t.Fatalf("status %d %s", code, body)
	}
	a = SignIn{State: "none"}
	if _, body := get(SignInPath); body != `{"state":"none","expiresAt":null,"reason":null,"needsSignIn":false}` {
		t.Fatalf("none: %s", body)
	}
}
