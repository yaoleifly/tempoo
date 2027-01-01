package mobilerelay

// The Renewer keeps the Alma account's relay sign-in alive. The token
// relay.alma.now wants lasts 60 days and nothing renewed it: the day it ran
// out the relay refused this computer (4401) every 75 s, while the phones at
// home went on working over the LAN, so it was found out on the road, as "my
// network is broken" (postmortem/790).
//
//   - Half its life before the end, and whenever the relay refuses it, the
//     token is traded for a fresh one at api.alma.now (POST /relay/refresh,
//     which also takes one that ran out in the last 60 days).
//   - The new token replaces the old one in the stored settings only if the
//     old one is still there, the pairing code and the phones untouched, and
//     running relay clients take it without dropping a phone.
//   - When the server says for good that it will not renew (account banned or
//     gone, out too long), nothing is asked again until the token changes (or
//     a day passed), and SignIn says so to the desktop and the phones.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// DefaultRefreshURL trades a relay token for a fresh one.
const DefaultRefreshURL = "https://api.alma.now/relay/refresh"

// SignInEvent is broadcast on /ws/settings and /ws/threads (the phones') when
// the SignIn changes.
const SignInEvent = "relay_sign_in"

const (
	// renewBefore: a token with less than this left is renewed (its life is
	// 60 days, so a computer has to stay off for a month to miss it).
	renewBefore = 30 * 24 * time.Hour
	// warnBefore: with renewal refused for good, the end is announced this
	// long ahead.
	warnBefore = 14 * 24 * time.Hour
	// renewRetryMin…renewRetryMax space the retries of a failure that may pass.
	renewRetryMin = time.Minute
	renewRetryMax = time.Hour
	// renewDeadRetry: a refusal for good is asked about again this seldom (a
	// ban can be lifted).
	renewDeadRetry = 24 * time.Hour
	// renewGap keeps a clock that is far off (a fresh token already "ran
	// out") from renewing over and over.
	renewGap = 12 * time.Hour
	// renewTick is the longest sleep: a laptop's sleep stops Go's timers.
	renewTick = time.Hour
	// tempFailsShown: failures that may pass before the user hears of them.
	tempFailsShown = 3
)

// SignIn is the relay sign-in's health, for the desktop's banner and the
// phones' notice.
type SignIn struct {
	// State is none (no Alma account), ok, renewing (refused or run out, a
	// new token is being asked for), expiring, expired or refused.
	State string
	// ExpiresAt is the token's end in ms (0: it names none).
	ExpiresAt int64
	// Reason is the server's code for refusing (account_banned, …), or
	// relay_key for a self-hosted relay's own key.
	Reason string
	// NeedsSignIn: Remote Access is on and only the user can put it right.
	NeedsSignIn bool
}

// JSON is the wire shape. It names no account and no code: phones get it.
func (a SignIn) JSON() *jsonx.Object {
	o := jsonx.NewRecord(4)
	o.Set("state", a.State)
	if a.ExpiresAt > 0 {
		o.Set("expiresAt", float64(a.ExpiresAt))
	} else {
		o.Set("expiresAt", nil)
	}
	if a.Reason != "" {
		o.Set("reason", a.Reason)
	} else {
		o.Set("reason", nil)
	}
	o.Set("needsSignIn", a.NeedsSignIn)
	return o
}

// RenewerConfig wires a Renewer.
type RenewerConfig struct {
	Relay *Runtime
	// Settings reads the stored settings, Mutate changes them (settings.Service).
	Settings func(ctx context.Context) (*jsonx.Object, error)
	Mutate   func(ctx context.Context, fn func(st *jsonx.Object) error) (*jsonx.Object, error)
	// Renewed runs after a new token is stored: the clients hear of the
	// settings, the relay clients take the token.
	Renewed func(ctx context.Context, saved *jsonx.Object)
	// Changed hears every change of the SignIn.
	Changed func(a SignIn)
	// HTTP is the client for the request (the network settings' proxy).
	HTTP func() *http.Client
	// URL is DefaultRefreshURL, and AccountRelay relay.alma.now: the only
	// relay whose token goes to URL. Both change together, in a test rig.
	URL, AccountRelay string

	now func() time.Time // tests
}

// Renewer renews the token and knows the SignIn.
type Renewer struct {
	cfg  RenewerConfig
	poke chan struct{}

	mu       sync.Mutex
	key      string // the token the fields below are about
	fresh    bool   // it came from a renewal (until notUntil)
	dead     string // the server's code when it refused for good
	fails    int    // failures that may pass, in a row
	notUntil time.Time
	last     SignIn
	told     bool
}

// NewRenewer makes a Renewer and lets the runtime wake it.
func NewRenewer(cfg RenewerConfig) *Renewer {
	if cfg.URL == "" {
		cfg.URL = DefaultRefreshURL
	}
	if cfg.AccountRelay == "" {
		cfg.AccountRelay = defaultRelayURL
	}
	r := &Renewer{cfg: cfg, poke: make(chan struct{}, 1), last: SignIn{State: "none"}}
	if cfg.Relay != nil {
		cfg.Relay.onChange = r.Poke
	}
	return r
}

// Poke has the Renewer look again: the relay refused or took the token, or
// the settings changed. It never waits.
func (r *Renewer) Poke() {
	if r == nil {
		return
	}
	select {
	case r.poke <- struct{}{}:
	default:
	}
}

// SignIn is what the last look found.
func (r *Renewer) SignIn() SignIn {
	if r == nil {
		return SignIn{State: "none"}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last
}

// Run looks at the start, when poked and at least every renewTick, until ctx ends.
func (r *Renewer) Run(ctx context.Context) {
	for {
		t := time.NewTimer(r.look(ctx))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-r.poke:
			t.Stop()
		case <-t.C:
		}
	}
}

// clock is the wall clock alone: a wait must count the time the computer slept.
func (r *Renewer) clock() time.Time {
	if r.cfg.now != nil {
		return r.cfg.now()
	}
	return time.Now().Round(0)
}

// accountKey is the Alma account's token in st, and the address it is put
// away under when another relay is in use ("" for the one in use).
func (r *Renewer) accountKey(st *jsonx.Object) (key, away string) {
	c, ok := readConfig(st)
	if !ok {
		return "", ""
	}
	if r.isAccountRelay(c.serverURL) {
		key = c.registrationKey
	} else if relay, _ := relaySection(st); relay != nil {
		if o, ok := jsonx.AsObject(relay.Val("registrationKeys")); ok && o != nil {
			key, _ = o.Val(r.cfg.AccountRelay).(string)
			away = r.cfg.AccountRelay
		}
	}
	if !isAccountToken(key) {
		return "", ""
	}
	return key, away
}

func (r *Renewer) isAccountRelay(serverURL string) bool {
	return relayKeyAddress(serverURL) == r.cfg.AccountRelay
}

var errKeyChanged = errors.New("the relay token changed meanwhile")

// look renews the token when it is time, works out the SignIn and says when
// to look again.
func (r *Renewer) look(ctx context.Context) time.Duration {
	st, err := r.cfg.Settings(ctx)
	if err != nil {
		return renewRetryMin
	}
	key, away := r.accountKey(st)
	now := r.clock()
	r.mu.Lock()
	if key != r.key {
		r.key, r.fresh, r.dead, r.fails, r.notUntil = key, false, "", 0, time.Time{}
	}
	notUntil := r.notUntil
	r.mu.Unlock()
	r.tell(r.signIn(st, key, away, now))

	exp, ok := relayTokenExpiry(key)
	if !ok {
		return renewTick
	}
	if due := exp.Add(-renewBefore); now.Before(due) && !(away == "" && r.refused(key)) {
		return min(renewTick, due.Sub(now))
	}
	if !now.Before(notUntil) {
		if r.renew(ctx, key, away, exp, now) {
			return 0 // look at what is stored now
		}
		if ctx.Err() != nil {
			return renewTick
		}
		r.mu.Lock()
		notUntil = r.notUntil
		r.mu.Unlock()
		r.tell(r.signIn(st, key, away, now))
	}
	return max(min(renewTick, notUntil.Sub(r.clock())), time.Second)
}

// refused: the relay refused key the last time it was asked.
func (r *Renewer) refused(key string) bool {
	if r.cfg.Relay == nil {
		return false
	}
	k, n := r.cfg.Relay.Refused()
	return n > 0 && k == key
}

// renew trades key for a fresh token and stores it. False: not before notUntil.
func (r *Renewer) renew(ctx context.Context, key, away string, exp, now time.Time) bool {
	fresh, code, err := r.ask(ctx, key)
	if ctx.Err() != nil {
		return false
	}
	if err == nil && code == "" {
		// Another account's token, or one that ends no later, is no renewal.
		if newExp, ok := relayTokenExpiry(fresh); !ok || !newExp.After(exp) || !SameAccount(key, fresh) {
			err = errors.New("the answer is not a newer token of this account")
		}
	}
	if err == nil && code == "" {
		var saved *jsonx.Object
		saved, err = r.cfg.Mutate(ctx, func(st *jsonx.Object) error {
			if k, a := r.accountKey(st); k != key || a != away {
				return errKeyChanged
			}
			relay, _ := relaySection(st)
			relay = relay.Clone()
			if away == "" {
				relay.Set("registrationKey", fresh)
			} else {
				keys, _ := jsonx.AsObject(relay.Val("registrationKeys"))
				keys = keys.Clone()
				keys.Set(away, fresh)
				relay.Set("registrationKeys", keys)
			}
			st.Set("mobileRelay", relay)
			return nil
		})
		if errors.Is(err, errKeyChanged) {
			return true // signed in or out meanwhile: that one counts
		}
		if err == nil {
			r.log("log", "Relay sign-in renewed:", describeRelayToken(fresh, now))
			r.mu.Lock()
			r.key, r.fresh, r.dead, r.fails, r.notUntil = fresh, true, "", 0, now.Add(renewGap)
			r.mu.Unlock()
			r.cfg.Renewed(ctx, saved)
			return true
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if code != "" {
		if r.dead == "" {
			r.log("error", "Relay sign-in cannot be renewed ("+code+"); sign in again in Settings → Remote Access.")
		}
		r.dead, r.fails, r.notUntil = code, 0, now.Add(renewDeadRetry)
		return false
	}
	// r.dead stays: a day later a network failure says nothing new.
	delay := renewRetryMin
	for i := 0; i < r.fails && delay < renewRetryMax; i++ {
		delay *= 2
	}
	r.fails++
	r.notUntil = now.Add(min(delay, renewRetryMax))
	if r.fails <= tempFailsShown {
		r.log("warn", "Relay sign-in renewal failed, will try again:", err.Error())
	}
	return false
}

// permanentCodes are the refusals of POST /relay/refresh that only a new
// sign-in changes.
var permanentCodes = map[string]bool{
	"invalid_token": true, "expired_too_long": true, "account_not_found": true, "account_banned": true,
}

// ask is the request. code is a refusal for good; err may pass.
func (r *Renewer) ask(ctx context.Context, key string) (fresh, code string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.cfg.URL, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	client := http.Client{}
	if r.cfg.HTTP != nil {
		if c := r.cfg.HTTP(); c != nil {
			client = *c
		}
	}
	// The token goes to this address only.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	var body struct{ Token, Code string }
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return "", "", err
	}
	bad := json.Unmarshal(raw, &body) != nil
	switch {
	case res.StatusCode == http.StatusOK && !bad && looksLikeRelayToken(body.Token):
		return body.Token, "", nil
	case (res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden) && !bad && permanentCodes[body.Code]:
		return "", body.Code, nil // not a hotel Wi-Fi's 403 page
	}
	return "", "", errors.New("HTTP " + res.Status)
}

// signIn is the SignIn of the stored settings.
func (r *Renewer) signIn(st *jsonx.Object, key, away string, now time.Time) SignIn {
	c, ok := readConfig(st)
	if !ok || c.registrationKey == "" {
		return SignIn{State: "none"}
	}
	a := SignIn{State: "ok"}
	running := c.enabled && c.serverURL != "" && c.connectCode != ""
	refused := running && r.refused(c.registrationKey)
	exp, hasExp := relayTokenExpiry(c.registrationKey)
	if hasExp {
		a.ExpiresAt = exp.UnixMilli()
	}
	if !r.isAccountRelay(c.serverURL) || away != "" || key == "" {
		// A key of the user's own relay: nothing here can renew it.
		if refused {
			a.State, a.Reason, a.NeedsSignIn = "refused", "relay_key", true
		}
		return a
	}
	r.mu.Lock()
	dead, given := r.dead, r.fails >= tempFailsShown || r.fresh && now.Before(r.notUntil)
	r.mu.Unlock()
	out := hasExp && !exp.After(now)
	switch {
	case out || refused:
		a.State = "renewing"
		// Offline, a token that ran out is no news: the relay has to have
		// refused it, or the server to have said it will not renew.
		if dead != "" || refused && given {
			a.State, a.Reason, a.NeedsSignIn = "refused", dead, running
			if out {
				a.State = "expired"
			}
		}
	case dead != "" && hasExp && exp.Sub(now) <= warnBefore:
		a.State, a.Reason, a.NeedsSignIn = "expiring", dead, running
	}
	return a
}

// tell keeps a and reports a change.
func (r *Renewer) tell(a SignIn) {
	r.mu.Lock()
	changed := a != r.last && (r.told || a.NeedsSignIn)
	r.told, r.last = true, a
	r.mu.Unlock()
	if changed && r.cfg.Changed != nil {
		r.cfg.Changed(a)
	}
}

func (r *Renewer) log(level string, parts ...string) {
	if r.cfg.Relay != nil {
		r.cfg.Relay.log.Log(level, parts...)
	}
}

// SameAccount: both are tokens of one Alma account, so one can take the
// other's place on a running link.
func SameAccount(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ea, _ := accountEmail(a)
	eb, _ := accountEmail(b)
	s, _ := ea.(string)
	return s != "" && ea == eb
}
