// Package quotas gathers what is left on every account this computer knows
// of, for the sidebar (X: @Coffee12s): the coding agents' own logins and the
// accounts of a Magpie gateway. Until now each was shown only on its
// provider's page in Settings.
//
// It answers with what it has kept and reads again behind the answer, so the
// sidebar can ask often. Numbers an agent has written down itself come first;
// a vendor is asked only when the agent has been used since the last read.
//
// Go only: Node has no such route.
package quotas

import (
	"context"
	"hash/fnv"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the routes' group.
const Group = "quotas"

const (
	// answerWait is how long an answer waits for reads under way.
	answerWait = 1500 * time.Millisecond
	// refreshWait is the same when the person asked for new numbers.
	refreshWait = 20 * time.Second
	// refreshGap keeps a pressed Refresh from asking a vendor twice.
	refreshGap = 20 * time.Second
	// staleAfter is how long numbers stand undated when reads fail.
	staleAfter = 15 * time.Minute
	// forgetAfter is how long a window is taken to be whole again after its
	// reset when nothing newer was read: the longest of the agents' own.
	forgetAfter = 7 * 24 * time.Hour
	// sameReset is how far apart two reads of one window's reset may be.
	sameReset = 2 * time.Minute
)

// Window is one allowance: Used percent of it is spent.
type Window struct {
	Name          string
	Group         string
	Used          float64
	Display       string
	Text          string
	Unlimited     bool
	ResetsAt      string
	WindowSeconds int
}

// Account is one login's or key's allowance.
type Account struct {
	Provider string // claude, codex, agy, or Magpie's own id
	Icon     string // Magpie's icon id
	Name     string
	Account  string
	Label    string // what the person calls a login besides the agent's own
	Plan     string
	Balance  string
	AsOf     string // the numbers are from then
	Windows  []Window
	own      bool   // read here, not told by a gateway
	dir      string // the agent's folder it was read from
	login    string // the account's id, where the agent keeps one
	machine  string // the other computer it is signed in on
}

// Machine returns the remote machine name this account belongs to, or "" for local.
func (a Account) Machine() string { return a.machine }

// tells reports a figure: rows of words alone are not worth a line.
func (a Account) tells() bool {
	for _, w := range a.Windows {
		if w.Text == "" {
			return true
		}
	}
	return a.Balance != ""
}

// Source is one place accounts are read from.
type Source struct {
	Name string
	// Every is how long an answer stands.
	Every time.Duration
	// Due says, once Every is over, whether a read can tell anything new
	// since the last one; nil is always.
	Due func(last time.Time) bool
	// Read reads the accounts. ok=false keeps the ones known.
	Read func(ctx context.Context, refresh bool) (accounts []Account, ok bool)
}

type kept struct {
	at       time.Time // of the last read
	told     time.Time // of the last one that answered
	accounts []Account
	reading  chan struct{} // closed when the read under way ends
}

// Service serves the accounts.
type Service struct {
	Sources []Source
	Now     func() time.Time // a test sets it
	// Label names the login an agent keeps in dir, "" for the agent's own.
	Label func(dir string) string
	// Off says the person has the figures hidden: then nobody is asked, not
	// even for a phone that shows them.
	Off func() bool

	mu   sync.Mutex
	kept map[string]*kept
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Register adds the routes.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/quotas", Group, false, s.serve)
	r.Handle(http.MethodPost, "/api/quotas/refresh", Group, false, s.serve)
}

// serve is GET /api/quotas and POST /api/quotas/refresh: {accounts, pending},
// pending while a read is still under way.
func (s *Service) serve(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	accounts, pending := s.Accounts(r.Context(), r.Method == http.MethodPost)
	list := make([]any, 0, len(accounts))
	for _, a := range accounts {
		list = append(list, a.object())
	}
	o := jsonx.NewObject()
	o.Set("accounts", list)
	if pending {
		o.Set("pending", true)
	}
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// start begins a read of src when one is due, and gives the one under way.
func (s *Service) start(src Source, refresh bool) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.kept == nil {
		s.kept = map[string]*kept{}
	}
	k := s.kept[src.Name]
	if k == nil {
		k = &kept{}
		s.kept[src.Name] = k
	}
	if k.reading != nil {
		return k.reading
	}
	now := s.now()
	if !k.at.IsZero() {
		age := now.Sub(k.at)
		switch {
		case refresh:
			if age < refreshGap {
				return nil
			}
		case age < src.Every:
			return nil
		case src.Due != nil && !src.Due(k.at):
			return nil
		}
	}
	done := make(chan struct{})
	k.reading = done
	go func() {
		// Its own context: the answer that started it may be long gone.
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		accounts, ok := src.Read(ctx, refresh)
		s.mu.Lock()
		defer s.mu.Unlock()
		k.at, k.reading = now, nil
		if ok {
			k.accounts, k.told = accounts, now
		}
		close(done)
	}()
	return done
}

// Accounts are the accounts with something to tell, the agents' own logins
// first; pending says a read is still under way.
func (s *Service) Accounts(ctx context.Context, refresh bool) (out []Account, pending bool) {
	if s.Off != nil && s.Off() {
		return nil, false
	}
	wait := answerWait
	if refresh {
		wait = refreshWait
	}
	var reads []chan struct{}
	for _, src := range s.Sources {
		if ch := s.start(src, refresh); ch != nil {
			reads = append(reads, ch)
		}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for _, ch := range reads {
		select {
		case <-ch:
			continue
		default:
		}
		if pending {
			continue
		}
		select {
		case <-ch:
		case <-timer.C:
			pending = true
		case <-ctx.Done():
			pending = true
		}
	}
	s.mu.Lock()
	var all []Account
	for _, src := range s.Sources {
		k := s.kept[src.Name]
		if k == nil {
			continue
		}
		for _, a := range k.accounts {
			// A source that has stopped answering: say when it last did.
			if a.AsOf == "" && k.at.Sub(k.told) > staleAfter {
				a.AsOf = k.told.UTC().Format(time.RFC3339)
			}
			all = append(all, a)
		}
	}
	s.mu.Unlock()
	now := s.now()
	for _, a := range besides(all) {
		if a.own && told(all, a) {
			continue
		}
		if a.dir != "" && a.machine == "" && s.Label != nil {
			a.Label = s.Label(a.dir)
		}
		a = a.at(now)
		if a.tells() {
			out = append(out, a)
		}
	}
	return out, pending
}

// LocalAgentAccounts returns local coding-agent quota accounts (claude, codex,
// agy) without querying remote machines or honoring the sidebar visibility toggle.
// Used by automatic Herdr failover candidate selection.
func (s *Service) LocalAgentAccounts(ctx context.Context) []Account {
	if s == nil {
		return nil
	}
	var reads []chan struct{}
	for _, src := range s.Sources {
		if src.Name != "claude" && src.Name != "codex" && src.Name != "agy" {
			continue
		}
		if ch := s.start(src, false); ch != nil {
			reads = append(reads, ch)
		}
	}
	timer := time.NewTimer(answerWait)
	defer timer.Stop()
	timedOut := false
	for _, ch := range reads {
		select {
		case <-ch:
			continue
		default:
		}
		if timedOut {
			continue
		}
		select {
		case <-ch:
		case <-timer.C:
			timedOut = true
		case <-ctx.Done():
			timedOut = true
		}
	}
	s.mu.Lock()
	var all []Account
	for _, src := range s.Sources {
		if src.Name != "claude" && src.Name != "codex" && src.Name != "agy" {
			continue
		}
		k := s.kept[src.Name]
		if k == nil {
			continue
		}
		for _, a := range k.accounts {
			if a.machine != "" {
				continue
			}
			if a.AsOf == "" && k.at.Sub(k.told) > staleAfter {
				a.AsOf = k.told.UTC().Format(time.RFC3339)
			}
			all = append(all, a)
		}
	}
	s.mu.Unlock()
	now := s.now()
	var out []Account
	for _, a := range besides(all) {
		if a.dir != "" && a.machine == "" && s.Label != nil {
			a.Label = s.Label(a.dir)
		}
		a = a.at(now)
		if a.tells() {
			out = append(out, a)
		}
	}
	return out
}

// at is the account at now: a window whose reset has passed since the read
// is whole again. In numbers older than forgetAfter it is left out: the plan
// may have ended since, and it'd show as all there for good (Discord: never).
func (a Account) at(now time.Time) Account {
	read, err := time.Parse(time.RFC3339Nano, a.AsOf)
	old := err == nil && now.Sub(read) > forgetAfter
	ws := make([]Window, 0, len(a.Windows))
	for _, w := range a.Windows {
		t, err := time.Parse(time.RFC3339Nano, w.ResetsAt)
		if w.Text == "" && (err != nil || !t.After(now)) {
			if old {
				continue
			}
			if err == nil {
				w.Used, w.Display, w.ResetsAt = 0, "", ""
			}
		}
		ws = append(ws, w)
	}
	a.Windows = ws
	return a
}

// vendor is the maker behind a provider id, "" for one no agent here signs
// in to by itself.
func vendor(provider string) string {
	switch provider {
	case "claude", "codex":
		return provider
	case "agy", "agy-tui", "antigravity":
		return "agy"
	}
	return ""
}

// told reports whether a gateway tells of own's account too: the same
// address, or a window that resets at the same moment.
func told(all []Account, own Account) bool {
	v := vendor(own.Provider)
	for _, a := range all {
		if a.own || vendor(a.Provider) != v {
			continue
		}
		if (own.Account != "" && strings.EqualFold(own.Account, a.Account)) || resetTogether(own, a) {
			return true
		}
	}
	return false
}

// resetTogether reports two accounts with a window that resets at the same
// moment, which are one login read twice.
func resetTogether(a, b Account) bool {
	for _, x := range a.Windows {
		tx, err := time.Parse(time.RFC3339Nano, x.ResetsAt)
		if err != nil {
			continue
		}
		for _, y := range b.Windows {
			if ty, err := time.Parse(time.RFC3339Nano, y.ResetsAt); err == nil && tx.Sub(ty).Abs() <= sameReset {
				return true
			}
		}
	}
	return false
}

// id names an account in the preferences of the app that shows it. It is a
// hash: the address stays out of that file.
func (a Account) id() string {
	who := strings.ToLower(a.Account)
	if who == "" && a.Label != "" {
		who = a.dir // the label may be changed
	}
	h := fnv.New64a()
	h.Write([]byte(a.Provider + "\n" + a.Name + "\n" + who))
	return a.Provider + ":" + strconv.FormatUint(h.Sum64(), 36)
}

func (a Account) object() *jsonx.Object {
	o := jsonx.NewObject()
	set := func(o *jsonx.Object, k, v string) {
		if v != "" {
			o.Set(k, v)
		}
	}
	o.Set("id", a.id())
	o.Set("provider", a.Provider)
	set(o, "icon", a.Icon)
	o.Set("name", a.Name)
	set(o, "account", a.Account)
	set(o, "label", a.Label)
	set(o, "machine", a.machine)
	set(o, "plan", a.Plan)
	set(o, "balance", a.Balance)
	set(o, "asOf", a.AsOf)
	ws := make([]any, 0, len(a.Windows))
	for _, w := range a.Windows {
		e := jsonx.NewObject()
		e.Set("name", w.Name)
		set(e, "group", w.Group)
		if w.Text != "" {
			e.Set("text", w.Text)
		} else {
			e.Set("used", max(0, min(100, w.Used)))
		}
		set(e, "display", w.Display)
		if w.Unlimited {
			e.Set("unlimited", true)
		}
		set(e, "resetsAt", w.ResetsAt)
		if w.WindowSeconds > 0 {
			e.Set("windowSeconds", w.WindowSeconds)
		}
		ws = append(ws, e)
	}
	o.Set("windows", ws)
	return o
}
