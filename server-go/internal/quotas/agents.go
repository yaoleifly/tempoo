package quotas

// The coding agents' own logins.

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/acproutes"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

func obj(v any) *jsonx.Object { o, _ := jsonx.AsObject(v); return o }

func text(o *jsonx.Object, k string) string {
	if o == nil {
		return ""
	}
	v, _ := o.Val(k).(string)
	return v
}

func num(o *jsonx.Object, k string) (float64, bool) {
	if o == nil {
		return 0, false
	}
	switch v := o.Val(k).(type) {
	case float64:
		return v, true
	case int64:
		return float64(v), true
	case int:
		return float64(v), true
	}
	return 0, false
}

func modTime(path string) time.Time {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// ---- Codex -----------------------------------------------------------------

const (
	codexEvery = time.Minute
	codexDays  = 7          // day folders looked at
	codexFiles = 12         // records read, newest first
	codexTail  = 256 * 1024 // of a record, which can be gigabytes
	codexHead  = 64 * 1024  // the first line says the provider
	codexFresh = 15 * time.Minute
	codexAsk   = 10 * time.Minute // between two questions to the vendor
	codexInUse = 7 * 24 * time.Hour
)

var codexProviderRe = lazyre.New(`"model_provider"\s*:\s*"([^"]*)"`)

// codexRead is one login's numbers and when they were true.
type codexRead struct {
	place int // its home's among the homes
	Account
	at time.Time
}

// Codex reads the limits Codex noted in its newest session records, and asks
// the vendor through live where those are no longer fresh: a limit that was
// reset early is in no record until the next message (X: @Coffee12s). A home
// unused for a week is asked only when the person wants new numbers.
func Codex(homes func() []string, live func(ctx context.Context, home string) (*jsonx.Object, error)) Source {
	// Read runs one at a time (Service.start), so these need no lock.
	asked := map[string]time.Time{}
	answers := map[string]codexRead{}
	return Source{Name: "codex", Every: codexEvery, Read: func(ctx context.Context, refresh bool) ([]Account, bool) {
		var all []codexRead
		for i, home := range homes() {
			now := time.Now()
			r, ok := codexNoted(home)
			used := r.at
			if a, was := answers[home]; was && (!ok || a.at.After(r.at)) {
				r, ok = a, true
			}
			due := ok && now.Sub(r.at) > codexAsk && now.Sub(used) < codexInUse && now.Sub(asked[home]) > codexAsk
			// Whether it is signed in only Codex knows: the login may be in
			// the system's keyring.
			if live != nil && (due || refresh && !modTime(home).IsZero()) {
				asked[home] = now
				if l, err := live(ctx, home); err == nil {
					if a, told := codexTold(l); told {
						r, ok = codexRead{Account: a, at: now}, true
						answers[home] = r
					}
				}
			}
			if !ok {
				continue
			}
			if !r.at.IsZero() && now.Sub(r.at) > codexFresh {
				r.AsOf = r.at.UTC().Format(time.RFC3339)
			}
			r.place, r.dir, r.login = i, home, codexLogin(home)
			all = append(all, r)
		}
		// Two homes may hold one login: the newer numbers stand, in the first
		// home's place.
		sort.SliceStable(all, func(i, j int) bool { return all[i].at.After(all[j].at) })
		var logins []codexRead
	next:
		for _, r := range all {
			for i := range logins {
				if o := &logins[i]; resetTogether(o.Account, r.Account) && !otherCodexLogin(o.dir, r.dir) {
					if r.place < o.place {
						o.place, o.dir = r.place, r.dir
					}
					continue next
				}
			}
			logins = append(logins, r)
		}
		sort.Slice(logins, func(i, j int) bool { return logins[i].place < logins[j].place })
		var out []Account
		for _, r := range logins {
			out = append(out, r.Account)
		}
		return out, true
	}}
}

type record struct {
	path string
	at   time.Time
	size int64
}

// codexRecords are the newest records of home, newest first.
func codexRecords(home string) []record {
	root := filepath.Join(home, "sessions")
	days := []string{root}
	for range 3 { // year, month, day
		var next []string
		for i := len(days) - 1; i >= 0 && len(next) < codexDays; i-- {
			es, err := os.ReadDir(days[i])
			if err != nil {
				continue
			}
			for j := len(es) - 1; j >= 0 && len(next) < codexDays; j-- {
				if es[j].IsDir() {
					next = append(next, filepath.Join(days[i], es[j].Name()))
				}
			}
		}
		sort.Strings(next)
		days = next
	}
	var out []record
	for _, d := range days {
		es, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range es {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			if fi, err := e.Info(); err == nil {
				out = append(out, record{filepath.Join(d, e.Name()), fi.ModTime(), fi.Size()})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].at.After(out[j].at) })
	if len(out) > codexFiles {
		out = out[:codexFiles]
	}
	return out
}

// codexNoted is home's login as its records last tell it. A record touched
// later may still hold older numbers, so the time beside them decides.
func codexNoted(home string) (best codexRead, ok bool) {
	for _, rec := range codexRecords(home) {
		if ok && !rec.at.After(best.at) {
			break // nothing in it can be newer
		}
		f, err := os.Open(rec.path)
		if err != nil {
			continue
		}
		r, found := codexLimits(f, rec.size)
		f.Close()
		if !found {
			continue
		}
		if r.at.IsZero() {
			r.at = rec.at
		}
		if !ok || r.at.After(best.at) {
			best, ok = r, true
		}
	}
	return best, ok
}

func codexLimits(f io.ReaderAt, size int64) (codexRead, bool) {
	head := make([]byte, min(size, codexHead))
	n, _ := f.ReadAt(head, 0)
	// Another provider's limits are not the ChatGPT login's.
	if m := codexProviderRe.FindSubmatch(head[:n]); m != nil && string(m[1]) != "openai" {
		return codexRead{}, false
	}
	tail := make([]byte, min(size, codexTail))
	n, _ = f.ReadAt(tail, size-int64(len(tail)))
	lines := bytes.Split(tail[:n], []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		if !bytes.Contains(lines[i], []byte(`"rate_limits"`)) {
			continue
		}
		v, err := jsonx.Parse(lines[i])
		if err != nil {
			continue
		}
		p := obj(obj(v).Val("payload"))
		if p == nil {
			continue
		}
		rl := obj(p.Val("rate_limits"))
		if rl == nil {
			continue
		}
		if id := text(rl, "limit_id"); id != "" && id != "codex" {
			continue // one model's own allowance
		}
		a, ok := codexWindows(rl, "plan_type", "used_percent", "window_minutes", "resets_at")
		if !ok {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, text(obj(v), "timestamp"))
		return codexRead{Account: a, at: at}, true
	}
	return codexRead{}, false
}

// otherCodexLogin reports two homes known to be signed in to different
// accounts. Two logins first used at the same time have windows that reset
// together, too. A home that keeps its login in the system's keyring tells
// nothing.
func otherCodexLogin(a, b string) bool {
	x, y := codexLogin(a), codexLogin(b)
	return x != "" && y != "" && x != y
}

func codexLogin(home string) string {
	data, err := os.ReadFile(filepath.Join(home, "auth.json"))
	if err != nil {
		return ""
	}
	v, _ := jsonx.Parse(data)
	if o := obj(v); o != nil {
		return text(obj(o.Val("tokens")), "account_id")
	}
	return ""
}

// codexTold is the login as Codex itself answers.
func codexTold(l *jsonx.Object) (Account, bool) {
	return codexWindows(l, "planType", "usedPercent", "windowDurationMins", "resetsAt")
}

// codexWindows reads a set of limits: the records and the app-server spell
// the same fields differently.
func codexWindows(l *jsonx.Object, plan, used, minutes, resets string) (Account, bool) {
	a := Account{Provider: "codex", Name: "Codex", Plan: text(l, plan), own: true}
	for _, slot := range []string{"primary", "secondary"} {
		w := obj(l.Val(slot))
		spent, ok := num(w, used)
		if !ok {
			continue
		}
		mins, _ := num(w, minutes)
		winSecs := int(mins * 60)
		if winSecs <= 0 {
			if slot == "primary" {
				winSecs = 5 * 3600
			} else {
				winSecs = 7 * 24 * 3600
			}
		}
		win := Window{Name: windowName(mins, slot), Used: spent, WindowSeconds: winSecs}
		if at, ok := num(w, resets); ok && at > 0 {
			win.ResetsAt = time.Unix(int64(at), 0).UTC().Format(time.RFC3339)
		}
		a.Windows = append(a.Windows, win)
	}
	return a, len(a.Windows) > 0
}

// windowName is a window's name in Magpie's words, which the app
// translates.
func windowName(minutes float64, slot string) string {
	switch {
	case minutes >= 4*60 && minutes <= 6*60:
		return "5 hours"
	case minutes >= 6*24*60 && minutes <= 8*24*60:
		return "7 days"
	case minutes >= 28*24*60 && minutes <= 31*24*60:
		return "Monthly"
	case minutes > 0 && minutes < 24*60:
		return jsonx.ToString(float64(int(minutes/60+.5))) + " hours"
	case minutes > 0:
		return jsonx.ToString(float64(int(minutes/(24*60)+.5))) + " days"
	case slot == "primary":
		return "5 hours"
	}
	return "7 days"
}

// ---- Claude Code -----------------------------------------------------------

const (
	claudeEvery = 10 * time.Minute
	claudeFresh = 15 * time.Minute
	claudeInUse = 24 * time.Hour
)

// Claude reads the default Claude Pro/Max login: what Claude Code noted of it
// when that is fresh, else what the vendor answers live. The vendor is asked
// only when Claude Code is signed in and was used since the last read, or when
// the person wants new numbers.
func Claude(home func() string, signedIn func() bool, live func(ctx context.Context) *jsonx.Object) Source {
	return ClaudeAccounts(home, nil, signedIn, live)
}

// ClaudeAccounts reads the default Claude login and any further Claude
// AgentAccount folders from extraDirs. Extra folders are read strictly from
// their local <dir>/.claude.json cache (never via live), because live uses the
// default login's credentials and global network rather than each account's
// own credentials and proxy.
func ClaudeAccounts(home func() string, extraDirs func() []string, signedIn func() bool, live func(ctx context.Context) *jsonx.Object) Source {
	path := func() string { return filepath.Join(home(), ".claude.json") }
	extra := func() []string {
		if extraDirs == nil {
			return nil
		}
		return extraDirs()
	}
	// extraUsed is whether another account was used since t.
	extraUsed := func(t time.Time) bool {
		for _, dir := range extra() {
			if dir != "" && modTime(filepath.Join(dir, ".claude.json")).After(t) {
				return true
			}
		}
		return false
	}
	// The default login's last numbers and when they were read. A source is
	// read once at a time, so they need no lock.
	var kept *Account
	var keptAt time.Time
	// A vendor that gives no numbers (a login that no longer holds, too many
	// asks) is asked less and less often, until it does or the person asks.
	var refused int
	var quiet time.Time
	ask := live
	if live != nil {
		ask = func(ctx context.Context) *jsonx.Object {
			q := live(ctx)
			if q == nil || (obj(q.Val("fiveHour")) == nil && obj(q.Val("sevenDay")) == nil) {
				refused = min(refused+1, 6)
				quiet = time.Now().Add(claudeEvery << refused)
			} else {
				refused, quiet = 0, time.Time{}
			}
			return q
		}
	}
	readDefault := func(ctx context.Context, refresh bool) (Account, bool, bool) {
		live := ask
		if !refresh && time.Now().Before(quiet) {
			live = nil
		}
		// Only another account was used: its folder is no reason to ask the
		// vendor about this one.
		if !refresh && kept != nil && !modTime(path()).After(keptAt) && extraUsed(keptAt) {
			return dated(*kept, keptAt, claudeFresh), true, true
		}
		at := time.Now()
		a, has, ok := readDefaultClaude(ctx, path(), signedIn, live, refresh)
		switch {
		case has:
			kept, keptAt = &a, at
		case ok: // signed out
			kept = nil
		case kept != nil: // no answer: the numbers from before, dated
			return dated(*kept, keptAt, 0), true, true
		}
		return a, has, ok
	}
	return Source{
		Name: "claude", Every: claudeEvery,
		Due: func(last time.Time) bool {
			return modTime(path()).After(last) || extraUsed(last)
		},
		Read: func(ctx context.Context, refresh bool) ([]Account, bool) {
			var out []Account
			def, hasDef, ok := readDefault(ctx, refresh)
			if hasDef {
				out = append(out, def)
			}
			seenDir := map[string]bool{filepath.Clean(home()): true}
			for _, dir := range extra() {
				if dir == "" {
					continue
				}
				clean := filepath.Clean(dir)
				if seenDir[clean] {
					continue
				}
				seenDir[clean] = true
				a, found := readExtraClaude(clean)
				if !found || claudeDuplicate(out, a) {
					continue
				}
				out = append(out, a)
			}
			if len(out) > 0 {
				return out, true
			}
			return nil, ok
		},
	}
}

// dated is a with the time its numbers are from, once they are older than old.
func dated(a Account, at time.Time, old time.Duration) Account {
	if a.AsOf == "" && time.Since(at) >= old {
		a.AsOf = at.UTC().Format(time.RFC3339)
	}
	return a
}

func readDefaultClaude(ctx context.Context, confPath string, signedIn func() bool, live func(ctx context.Context) *jsonx.Object, refresh bool) (Account, bool, bool) {
	data, _ := os.ReadFile(confPath)
	v, _ := jsonx.Parse(data)
	conf := obj(v)
	var login *jsonx.Object
	if conf != nil {
		login = obj(conf.Val("oauthAccount"))
	}
	if login == nil && (signedIn == nil || !signedIn()) {
		return Account{}, false, true
	}
	a := Account{Provider: "claude", Name: "Claude Code", own: true, Account: text(login, "emailAddress")}
	noted, at := claudeNoted(conf)
	if !refresh && len(noted) > 0 && time.Since(at) < claudeFresh {
		a.Windows = noted
		return a, true, true
	}
	var q *jsonx.Object
	if live != nil && (refresh || time.Since(modTime(confPath)) < claudeInUse) {
		q = live(ctx)
	}
	for _, k := range [][2]string{{"fiveHour", "5 hours"}, {"sevenDay", "7 days"}, {"sevenDayOpus", "7 days · Opus"}, {"sevenDaySonnet", "7 days · Sonnet"}} {
		var w *jsonx.Object
		if q != nil {
			w = obj(q.Val(k[0]))
		}
		if used, ok := num(w, "utilization"); ok {
			a.Windows = append(a.Windows, Window{Name: k[1], Used: used, ResetsAt: text(w, "resetsAt")})
		}
	}
	if len(a.Windows) > 0 {
		a.Plan = text(q, "subscriptionType")
		return a, true, true
	}
	if len(noted) > 0 { // the vendor gave no answer: the older numbers, dated
		a.Windows, a.AsOf = noted, at.UTC().Format(time.RFC3339)
		return a, true, true
	}
	return Account{}, false, false
}

func readExtraClaude(dir string) (Account, bool) {
	data, err := os.ReadFile(filepath.Join(dir, ".claude.json"))
	if err != nil {
		return Account{}, false
	}
	v, _ := jsonx.Parse(data)
	conf := obj(v)
	if conf == nil {
		return Account{}, false
	}
	noted, at := claudeNoted(conf)
	if len(noted) == 0 {
		return Account{}, false
	}
	login := obj(conf.Val("oauthAccount"))
	a := Account{Provider: "claude", Name: "Claude Code", own: true, dir: dir, Account: text(login, "emailAddress"), Windows: noted}
	if !at.IsZero() && time.Since(at) >= claudeFresh {
		a.AsOf = at.UTC().Format(time.RFC3339)
	}
	return a, true
}

func claudeDuplicate(existing []Account, cand Account) bool {
	for _, o := range existing {
		if cand.Account != "" && strings.EqualFold(o.Account, cand.Account) {
			return true
		}
		if cand.Account == "" && o.Account == "" && resetTogether(o, cand) {
			return true
		}
	}
	return false
}

// claudeNoted is cachedUsageUtilization of ~/.claude.json, where Claude Code
// keeps its last look at the limits.
func claudeNoted(conf *jsonx.Object) ([]Window, time.Time) {
	if conf == nil {
		return nil, time.Time{}
	}
	c := obj(conf.Val("cachedUsageUtilization"))
	if c == nil {
		return nil, time.Time{}
	}
	ms, _ := num(c, "fetchedAtMs")
	u := obj(c.Val("utilization"))
	if u == nil || ms <= 0 {
		return nil, time.Time{}
	}
	var out []Window
	for _, k := range [][2]string{{"five_hour", "5 hours"}, {"seven_day", "7 days"}, {"seven_day_opus", "7 days · Opus"}, {"seven_day_sonnet", "7 days · Sonnet"}} {
		w := obj(u.Val(k[0]))
		if used, ok := num(w, "utilization"); ok {
			out = append(out, Window{Name: k[1], Used: used, ResetsAt: text(w, "resets_at")})
		}
	}
	return out, time.UnixMilli(int64(ms))
}

// ---- Antigravity -----------------------------------------------------------

const agyEvery = 15 * time.Minute

// newest is when a file of dir last changed.
func newest(dir string) (at time.Time) {
	es, err := os.ReadDir(dir)
	if err != nil {
		return at
	}
	for _, e := range es {
		if fi, err := e.Info(); err == nil && fi.ModTime().After(at) {
			at = fi.ModTime()
		}
	}
	return at
}

// Agy reads `agy usage`, when one of the Antigravity CLI's conversations went
// on since the last read: the command starts agy and asks the vendor.
//
// Only agy knows whether it is signed in. Its login is in the system's
// keyring; the antigravity-oauth-token file is there only where agy could not
// reach one (over SSH, in its daemon), so on most computers there is none.
// Signed out, `agy usage` says so and ends, and asks for no login.
func Agy(home func() string, usage func(ctx context.Context) ([]acproutes.Window, error)) Source {
	dir := func() string { return filepath.Join(home(), ".gemini", "antigravity-cli") }
	return Source{
		Name: "agy", Every: agyEvery,
		Due: func(last time.Time) bool { return newest(filepath.Join(dir(), "conversations")).After(last) },
		Read: func(ctx context.Context, _ bool) ([]Account, bool) {
			if modTime(filepath.Join(dir(), "conversations")).IsZero() {
				return nil, true // never used here
			}
			rows, err := usage(ctx)
			if err != nil && strings.Contains(err.Error(), "sign in") {
				return nil, true
			}
			if err != nil || len(rows) == 0 {
				return nil, false
			}
			return []Account{agyAccount(rows)}, true
		},
	}
}

func agyAccount(rows []acproutes.Window) Account {
	a := Account{Provider: "agy", Name: "Antigravity", own: true}
	for _, r := range rows {
		name := r.Window
		switch name {
		case "fiveHour":
			name = "5 hours"
		case "weekly":
			name = "Weekly"
		}
		a.Windows = append(a.Windows, Window{Name: name, Group: r.Group, Used: 100 - r.Remaining, ResetsAt: r.ResetsAt})
	}
	return a
}
