// Package mobilerelay ports the Remote Access (mobile relay) route group of
// electron/server.ts to Go.
//
// Stage 1: the Go server owns the mobileRelay section of the settings row —
// GET /api/mobile-relay/status and the config writes (enable, token, e2e,
// disable, regenerate). After every Go write Node is told through the
// bridge (nodebridge.MobileRelayLive with sync), which re-reads the settings
// and restarts the relay and the team tunnel as mutateMobileRelaySettings
// does. A bridge failure before the write defers the request to Node.
//
// Stage 2 (B17): with a Runtime (Service.Relay) the relay connection itself
// lives here — Client dials the relay, registers, reconnects with backoff,
// keeps the heartbeat and watchdog, and carries the phone tunnels (plain
// HTTP/WebSocket, and the E2E responder). Node still decides what runs
// (syncMobileRelayFromSettings: device name, retired codes, dedupe key) and
// hands it to Runtime.Apply through NodeBridgePath; POST
// /api/mobile-relay/reconnect is served here. Every bridge answer carries
// the runtime status so Node's mirror stays current.
//
// B80: the sign-in flow, connect-account and oauth-callback, is served
// here too (oauth.go).
//
// B82: DELETE /api/mobile-relay/phones/:id (phones.go) revokes the phone's
// push registrations in SQLite here; Node is told to close the phone sockets.
//
// B96: POST /api/mobile-relay/lan-firewall/allow (lanfirewall.go) runs
// the Windows Firewall PowerShell here; LAN direct's listener stays Node's.
//
// The team relay stays in Node.
package mobilerelay

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/mcpclient"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/settings"
)

// Group is the route group's kill-switch name.
const Group = "mobile-relay"

const (
	defaultRelayURL = "https://relay.alma.now"
	legacyRelayURL  = "https://alma-relay.yetoneful.workers.dev"
	retiredTTLms    = 30 * 24 * 60 * 60 * 1000
	retiredLimit    = 3
)

// LiveFunc is nodebridge.Client.MobileRelayLive.
type LiveFunc func(ctx context.Context, sync bool, extra *jsonx.Object) (*jsonx.Object, error)

// Service serves the group.
type Service struct {
	Settings *settings.Service
	Live     LiveFunc
	// Relay is the Go-owned relay connection (B17); nil while Node owns it.
	Relay *Runtime
	// OAuth is the "Sign in with Google" flow (B80); nil leaves its routes
	// to Node.
	OAuth *OAuth
	// Phones removes a paired phone (B82); nil leaves the route to Node.
	Phones *Phones
	// Firewall is LAN direct's state for lan-firewall/allow (B96); nil
	// leaves the route to Node.
	Firewall FirewallBridge
	// Sync applies the stored relay settings in Go before a sync answer
	// (G37, Syncer.Sync); nil while Node computes the config.
	Sync func(ctx context.Context)
	// SignIn is the relay sign-in's health (Renewer.SignIn); nil: not known here.
	SignIn func() SignIn

	now  func() time.Time // tests
	code func() string    // tests
}

// Register adds the group's Go routes.
func Register(r *router.Registry, s *Service) {
	r.Handle(http.MethodGet, "/api/mobile-relay/status", Group, false, s.status)
	if s.SignIn != nil {
		r.Handle(http.MethodGet, SignInPath, Group, false, s.signIn)
	}
	r.Handle(http.MethodPost, "/api/mobile-relay/enable", Group, true, s.enable)
	r.Handle(http.MethodPost, "/api/mobile-relay/token", Group, true, s.token)
	r.Handle(http.MethodPost, "/api/mobile-relay/e2e", Group, true, s.e2e)
	r.Handle(http.MethodPost, "/api/mobile-relay/disable", Group, false, s.disable)
	r.Handle(http.MethodPost, "/api/mobile-relay/regenerate", Group, false, s.regenerate)
	r.Handle(http.MethodPost, "/api/mobile-relay/reconnect", Group, false, s.reconnect)
	r.Handle(http.MethodPost, LinkDropsPath, Group, true, s.linkDrops)
	r.Handle(http.MethodPost, ProbePath, Group, false, s.probe)
	if s.OAuth != nil {
		r.Handle(http.MethodPost, "/api/mobile-relay/connect-account", Group, false, s.connectAccount)
		r.Handle(http.MethodGet, "/api/mobile-relay/oauth-callback", Group, false, s.oauthCallback)
	}
	if s.Phones != nil {
		r.Handle(http.MethodDelete, "/api/mobile-relay/phones/:id", Group, false, s.removePhone)
	}
	if s.Firewall != nil {
		r.Handle(http.MethodPost, "/api/mobile-relay/lan-firewall/allow", Group, false, s.lanFirewallAllow)
	}
}

// SignInPath answers with the relay sign-in's health alone: the phones ask at
// each connection, so it reads nothing and wakes nobody.
const SignInPath = "/api/mobile-relay/sign-in"

func (s *Service) signIn(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	httpx.JSON(w, r, 200, s.SignIn().JSON())
	return nil
}

func (s *Service) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// generateConnectCode is randomBytes(32).toString('base64url').
func (s *Service) generateConnectCode() string {
	if s.code != nil {
		return s.code()
	}
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// config is readMobileRelaySettings' answer.
type config struct {
	enabled         bool
	serverURL       string
	connectCode     string
	registrationKey string // "" is undefined
	e2e             bool
}

// relaySection is `settings?.mobileRelay || {}` (and what a spread of it
// copies): nil for an empty section; ok=false for a truthy non-object,
// which this port leaves to Node.
func relaySection(st *jsonx.Object) (*jsonx.Object, bool) {
	if st == nil {
		return nil, true
	}
	switch v := st.Val("mobileRelay").(type) {
	case nil:
		return nil, true
	case bool:
		return nil, !v
	case float64:
		return nil, v == 0 || math.IsNaN(v)
	case string:
		return nil, v == ""
	case *jsonx.Object:
		return v, true
	}
	return nil, false
}

// readConfig is readMobileRelaySettings on the stored object.
func readConfig(st *jsonx.Object) (config, bool) {
	relay, ok := relaySection(st)
	if !ok {
		return config{}, false
	}
	if relay == nil {
		relay = jsonx.NewObject()
	}
	c := config{enabled: relay.Val("enabled") == true, e2e: relay.Val("e2eEncryption") != false}
	if u, ok := relay.Val("serverUrl").(string); ok {
		c.serverURL = strings.TrimRight(u, "/")
	}
	if c.serverURL == legacyRelayURL {
		c.serverURL = defaultRelayURL
	}
	if code, ok := relay.Val("connectCode").(string); ok {
		c.connectCode = code
	}
	if key, ok := relay.Val("registrationKey").(string); ok {
		c.registrationKey = key
	}
	return c, true
}

// readStatusConfig is readConfig for a read that spreads nothing:
// `settings?.mobileRelay || {}` reads no field off a truthy non-object
// (a string, true, a number, an array), so each field takes its default
// (G459).
func readStatusConfig(st *jsonx.Object) config {
	if c, ok := readConfig(st); ok {
		return c
	}
	return config{e2e: true}
}

// TeamRelayAccount is teamRelayConfig's shared half (G283): the relay
// server (DEFAULT_MOBILE_RELAY_URL when none is stored) and the
// registration key ("" for none) the team tunnel signs in with.
func TeamRelayAccount(st *jsonx.Object) (serverURL, registrationKey string) {
	c, _ := readConfig(st)
	if c.serverURL == "" {
		c.serverURL = defaultRelayURL
	}
	return c.serverURL, c.registrationKey
}

// TeamRelayReady: the team tunnel may dial the relay. relay.alma.now wants
// the Alma account; a self-hosted relay may be open, and answers for itself.
func TeamRelayReady(serverURL, registrationKey string) bool {
	return registrationKey != "" || (serverURL != "" && serverURL != defaultRelayURL)
}

// ConnectCode is readMobileRelaySettings().connectCode: the stored pairing
// code, "" for none (G37b: the push's `mac`).
func ConnectCode(st *jsonx.Object) string {
	c, _ := readConfig(st)
	return c.connectCode
}

// accountEmail is the best-effort JWT payload decode of the status route:
// JSON.parse(Buffer.from(key.split('.')[1], 'base64url').toString()).
// ok=false where this port would read the text differently.
func accountEmail(key string) (email any, ok bool) {
	if key == "" {
		return nil, true
	}
	parts := strings.Split(key, ".")
	if len(parts) < 2 {
		return nil, true // Buffer.from(undefined) throws
	}
	raw := nodeBase64(parts[1])
	if !utf8.Valid(raw) {
		return nil, false // Node's U+FFFD runs can differ from Go's
	}
	text := string(raw)
	v, err := jsonx.Parse([]byte(text))
	if err != nil {
		return nil, true // JSON.parse throws
	}
	if o, isObj := jsonx.AsObject(v); isObj {
		if e, isStr := o.Val("email").(string); isStr {
			return e, true
		}
	}
	return nil, true
}

// nodeBase64 is Buffer.from(s, 'base64url') (Node's forgiving decoder,
// nbytes Base64Decode, where simdutf refuses the text): both alphabets,
// every other character skipped, the first '=' ends it, and a lone last
// character adds nothing. G459: a key the strict decode refused woke
// Node for the team status.
func nodeBase64(s string) []byte {
	var vals []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		var v byte
		switch {
		case c == '=':
			i = len(s)
			continue
		case c >= 'A' && c <= 'Z':
			v = c - 'A'
		case c >= 'a' && c <= 'z':
			v = c - 'a' + 26
		case c >= '0' && c <= '9':
			v = c - '0' + 52
		case c == '+' || c == '-':
			v = 62
		case c == '/' || c == '_':
			v = 63
		default:
			continue
		}
		vals = append(vals, v)
	}
	out := make([]byte, 0, len(vals)*3/4)
	for i := 0; i < len(vals); i += 4 {
		g := vals[i:min(i+4, len(vals))]
		if len(g) >= 2 {
			out = append(out, g[0]<<2|g[1]>>4)
		}
		if len(g) >= 3 {
			out = append(out, g[1]<<4|g[2]>>2)
		}
		if len(g) == 4 {
			out = append(out, g[2]<<6|g[3])
		}
	}
	return out
}

// publicStatus is getMobileRelayPublicStatus: the config part from c, then
// the live part Node reports.
func publicStatus(c config, live *jsonx.Object) (*jsonx.Object, bool) {
	email, ok := accountEmail(c.registrationKey)
	if !ok {
		return nil, false
	}
	paired := c.enabled && c.serverURL != "" && c.connectCode != ""
	out := jsonx.NewObject()
	out.Set("enabled", c.enabled)
	out.Set("serverUrl", c.serverURL)
	out.Set("e2eEncryption", c.e2e)
	if paired && !c.e2e {
		out.Set("connectUrl", c.serverURL+"/c/"+c.connectCode)
	} else {
		out.Set("connectUrl", nil)
	}
	switch {
	case !paired:
		out.Set("pairingLink", nil)
	case c.e2e:
		out.Set("pairingLink", "alma://connect?u="+mcpclient.EncodeURIComponent(c.serverURL)+"&k="+mcpclient.EncodeURIComponent(c.connectCode)+"&e2e=1")
	default:
		out.Set("pairingLink", "alma://connect?u="+mcpclient.EncodeURIComponent(c.serverURL+"/c/"+c.connectCode))
	}
	out.Set("hasToken", c.registrationKey != "")
	out.Set("accountEmail", email)
	for _, k := range live.Keys() {
		out.Set(k, live.Val(k))
	}
	return out, true
}

// publicStatus with how the relay sign-in stands: every answer that carries a
// status carries it, or the client would take the server for an older one.
func (s *Service) publicStatus(c config, live *jsonx.Object) (*jsonx.Object, bool) {
	out, ok := publicStatus(c, live)
	if ok && s.SignIn != nil {
		out.Set("signIn", s.SignIn().JSON())
	}
	return out, ok
}

func (s *Service) live(r *http.Request, sync bool) (*jsonx.Object, error) {
	return s.liveWith(r, sync, nil)
}

// liveWith is live with extra body keys; with the Go runtime the body
// carries its status (Node's mirror of it would lag a state change).
func (s *Service) liveWith(r *http.Request, sync bool, extra *jsonx.Object) (*jsonx.Object, error) {
	if s.Live == nil {
		return nil, errors.New("no bridge")
	}
	if sync && s.Sync != nil {
		sctx, scancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
		s.Sync(sctx)
		scancel()
	}
	if s.Relay != nil {
		if extra == nil {
			extra = jsonx.NewObject()
		}
		extra.Set("relay", s.Relay.Status().JSON())
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	return s.Live(ctx, sync, extra)
}

// ---- GET /api/mobile-relay/status ---------------------------------------

func (s *Service) status(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.Settings == nil {
		return httpx.ErrDefer
	}
	stored, err := s.Settings.Stored(r.Context())
	if err != nil {
		return httpx.ErrDefer // readMobileRelaySettings' catch is not reproduced
	}
	c, ok := readConfig(stored)
	if !ok {
		return httpx.ErrDefer
	}
	live, err := s.live(r, false)
	if err != nil {
		return httpx.ErrDefer
	}
	out, ok := s.publicStatus(c, live)
	if !ok {
		return httpx.ErrDefer
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

// ---- writes ---------------------------------------------------------------

// field is one key of the object mutate returns; undef is a value of
// undefined (the spread keeps the key, JSON drops it).
type field struct {
	key   string
	val   any
	undef bool
}

// body is req.body for the routes that read one: an empty body is
// express.json's undefined (every field undefined).
func body(r *http.Request, b []byte, over bool) (*jsonx.Object, bool) {
	if len(b) == 0 && !over {
		return jsonx.NewObject(), true
	}
	return httpx.JSONBody(r, b, over)
}

func currentFields(c config) []field {
	return []field{
		{key: "enabled", val: c.enabled},
		{key: "serverUrl", val: c.serverURL},
		{key: "connectCode", val: c.connectCode},
		{key: "registrationKey", val: c.registrationKey, undef: c.registrationKey == ""},
		{key: "e2eEncryption", val: c.e2e},
	}
}

func set(fs []field, key string, val any, undef bool) []field {
	for i := range fs {
		if fs[i].key == key {
			fs[i] = field{key: key, val: val, undef: undef}
			return fs
		}
	}
	return append(fs, field{key: key, val: val, undef: undef})
}

// mutate is mutateMobileRelaySettings: next builds the new section from
// readMobileRelaySettings and the stored row; the result is spread over the
// stored section, saved, and Node is told before settings_updated goes out.
// On success it has answered with the public status.
func (s *Service) mutate(w http.ResponseWriter, r *http.Request, next func(c config, stored *jsonx.Object) []field) error {
	after, live, err := s.write(r, next, true)
	if errors.Is(err, httpx.ErrDefer) {
		return err
	}
	if err != nil {
		httpx.Error(w, r, 500, err.Error())
		return nil
	}
	out, ok := s.publicStatus(after, live)
	if !ok {
		httpx.Error(w, r, 500, "mobile-relay: status not computed") // unreachable: checked before the write
		return nil
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

// write is mutateMobileRelaySettings itself: the new section saved, Node
// told, settings_updated broadcast. httpx.ErrDefer means nothing was
// written. withStatus also refuses a row whose status this port would not
// compute.
func (s *Service) write(r *http.Request, next func(c config, stored *jsonx.Object) []field, withStatus bool) (config, *jsonx.Object, error) {
	if s.Settings == nil {
		return config{}, nil, httpx.ErrDefer
	}
	// Node must be there to apply the write: ask before writing.
	if _, err := s.live(r, false); err != nil {
		return config{}, nil, httpx.ErrDefer
	}
	var after config
	saved, err := s.Settings.Mutate(r.Context(), func(st *jsonx.Object) error {
		c, ok := readConfig(st)
		if !ok {
			return httpx.ErrDefer
		}
		relay, _ := relaySection(st)
		merged := jsonx.NewObject()
		if relay != nil {
			merged = relay.Clone()
		}
		for _, f := range next(c, st) {
			if f.undef {
				merged.Delete(f.key)
			} else {
				merged.Set(f.key, f.val)
			}
		}
		st.Set("mobileRelay", merged)
		after, _ = readConfig(st)
		if _, ok := accountEmail(after.registrationKey); withStatus && !ok {
			return httpx.ErrDefer // a status this port would not compute
		}
		return nil
	})
	if err != nil {
		return config{}, nil, err
	}
	live, err := s.live(r, true)
	s.Settings.Broadcast("settings_updated", saved)
	if err != nil {
		return config{}, nil, err
	}
	return after, live, nil
}

var httpURL = lazyre.New(`^https?://`)

// POST /api/mobile-relay/enable
func (s *Service) enable(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	in, ok := body(r, b, over)
	if !ok {
		return httpx.ErrDefer
	}
	serverURL := ""
	if v, ok := in.Val("serverUrl").(string); ok {
		serverURL = strings.TrimRight(jsonx.TrimJS(v), "/")
	}
	if !httpURL.MatchString(serverURL) {
		httpx.Error(w, r, 400, "Relay server URL must start with http:// or https://")
		return nil
	}
	e2e, hasE2E := in.Val("e2eEncryption").(bool)
	relayToken, hasToken := in.Val("relayToken").(string)
	if hasToken {
		relayToken = jsonx.TrimJS(relayToken)
	}
	return s.mutate(w, r, func(c config, st *jsonx.Object) []field {
		code := c.connectCode
		if code == "" {
			code = s.generateConnectCode()
		}
		if !hasE2E {
			e2e = c.e2e
		}
		var given *string
		if hasToken {
			given = &relayToken
		}
		key, away := keysForMove(c, st, serverURL, given)
		return []field{
			{key: "enabled", val: true},
			{key: "serverUrl", val: serverURL},
			{key: "connectCode", val: code},
			{key: "e2eEncryption", val: e2e},
			{key: "registrationKey", val: key, undef: key == ""},
			{key: "registrationKeys", val: away, undef: away == nil},
		}
	})
}

// POST /api/mobile-relay/token
func (s *Service) token(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	in, ok := body(r, b, over)
	if !ok {
		return httpx.ErrDefer
	}
	relayToken, _ := in.Val("relayToken").(string)
	relayToken = jsonx.TrimJS(relayToken)
	return s.mutate(w, r, func(c config, _ *jsonx.Object) []field {
		return set(currentFields(c), "registrationKey", relayToken, relayToken == "")
	})
}

// POST /api/mobile-relay/e2e
func (s *Service) e2e(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	in, ok := body(r, b, over)
	if !ok {
		return httpx.ErrDefer
	}
	enabled, isBool := in.Val("enabled").(bool)
	if !isBool {
		httpx.Error(w, r, 400, "enabled must be a boolean")
		return nil
	}
	return s.mutate(w, r, func(c config, _ *jsonx.Object) []field {
		return set(currentFields(c), "e2eEncryption", enabled, false)
	})
}

// POST /api/mobile-relay/disable
func (s *Service) disable(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	return s.mutate(w, r, func(c config, _ *jsonx.Object) []field {
		return set(currentFields(c), "enabled", false, false)
	})
}

// POST /api/mobile-relay/regenerate
func (s *Service) regenerate(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	return s.mutate(w, r, func(c config, st *jsonx.Object) []field {
		fs := set(currentFields(c), "connectCode", s.generateConnectCode(), false)
		if c.connectCode != "" {
			now := s.clock().UnixMilli()
			list := retiredCodes(st, now)
			entry := jsonx.NewObject()
			entry.Set("code", c.connectCode)
			entry.Set("at", float64(now))
			list = append(list, entry)
			if len(list) > retiredLimit {
				list = list[len(list)-retiredLimit:]
			}
			fs = append(fs, field{key: "retiredCodes", val: list})
		}
		return fs
	})
}

// retiredCodes is readRetiredMobileRelayCodes: the stored entries still
// within the TTL, as stored.
func retiredCodes(st *jsonx.Object, now int64) []any {
	relay, _ := jsonx.AsObject(st.Val("mobileRelay"))
	if relay == nil {
		return []any{}
	}
	list, ok := relay.Val("retiredCodes").([]any)
	if !ok {
		return []any{}
	}
	cutoff := float64(now - retiredTTLms)
	out := []any{}
	for _, item := range list {
		e, ok := jsonx.AsObject(item)
		if !ok {
			continue
		}
		code, ok1 := e.Val("code").(string)
		at, ok2 := e.Val("at").(float64)
		if ok1 && code != "" && ok2 && at > cutoff {
			out = append(out, e)
		}
	}
	return out
}

// ---- POST /api/mobile-relay/reconnect (B17) ---------------------------------

// reconnect takes the pairing back after another desktop replaced this one
// (state 'replaced'), or retries an 'error' now. Without a running client
// Node re-reads the settings (syncMobileRelayFromSettings, not the team).
func (s *Service) reconnect(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.Relay == nil || s.Settings == nil {
		return httpx.ErrDefer
	}
	stored, err := s.Settings.Stored(r.Context())
	if err != nil {
		return httpx.ErrDefer
	}
	c, ok := readConfig(stored)
	if !ok {
		return httpx.ErrDefer
	}
	if _, ok := accountEmail(c.registrationKey); !ok {
		return httpx.ErrDefer
	}
	var live *jsonx.Object
	if s.Relay.Reconnect() {
		live, err = s.liveWith(r, false, nil)
	} else {
		extra := jsonx.NewObject()
		extra.Set("team", false)
		live, err = s.liveWith(r, true, extra)
	}
	if err != nil {
		httpx.Error(w, r, 500, err.Error())
		return nil
	}
	out, _ := s.publicStatus(c, live)
	httpx.JSON(w, r, 200, out)
	return nil
}

// StoredAccountEmail is getMobileRelayPublicStatus().accountEmail, or ""
// read from the stored settings (the team host's Gravatar fallback).
// ok=false where this port leaves the decode to Node.
func StoredAccountEmail(st *jsonx.Object) (string, bool) {
	c := readStatusConfig(st)
	email, ok := accountEmail(c.registrationKey)
	if !ok {
		return "", false
	}
	s, _ := email.(string)
	return s, true
}

// StoredSignIn is the relay sign-in a stored settings object holds:
// whether the team tunnel may dial with it (TeamRelayReady), and
// getMobileRelayPublicStatus().accountEmail (a string or nil). ok=false
// for a section or key this port leaves to Node.
func StoredSignIn(st *jsonx.Object) (signedIn bool, email any, ok bool) {
	c := readStatusConfig(st)
	email, ok = accountEmail(c.registrationKey)
	if !ok {
		return false, nil, false
	}
	return TeamRelayReady(c.serverURL, c.registrationKey), email, true
}
