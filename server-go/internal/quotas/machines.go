package quotas

// The coding agents' logins on the other computers: those added over SSH,
// and on Windows its WSL distros. An agent working there spends what is left
// there, which this computer's logins say nothing about (X: @JuatYao).

import (
	"bytes"
	"context"
	_ "embed"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/acproutes"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Machine is another computer whose agents' logins are looked at.
type Machine struct {
	Name  string // Herdr Core's
	Label string // what the person knows it by
	Up    bool   // connected: one that isn't is never woken for this
}

const (
	machinesEvery = 3 * time.Minute  // the agents' own notes are read
	machineAsk    = 30 * time.Minute // Codex and Antigravity are asked at most this often
	machineWait   = 70               // seconds for a computer's answer
	machineMark   = "@@alma-quota "
)

//go:embed machines.sh
var machineScript string

var machineMail = lazyre.New(`"emailAddress"\s*:\s*"([^"]{1,200})"`)

// machineLine is the shell line that reads the logins of the computer it
// runs on: in the person's login shell, whose PATH has the agents and whose
// proxy leads to the vendors, else without.
func machineLine(refresh, ask bool) string {
	var b strings.Builder
	for _, v := range []struct {
		name string
		on   bool
	}{{"R", refresh}, {"ASK", ask}} {
		b.WriteString(v.name + "=")
		if v.on {
			b.WriteString("1")
		}
		b.WriteString("\n")
	}
	b.WriteString(machineScript)
	return "ALMA_QUOTA=" + shq(b.String()) + "; export ALMA_QUOTA\n" +
		`s=${SHELL:-$(getent passwd "$(id -un)" 2>/dev/null | cut -d: -f7)}` + "\n" +
		`o=$(TERM=dumb "${s:-/bin/sh}" -ilc 'exec sh -c "$ALMA_QUOTA"' </dev/null 2>/dev/null)` + "\n" +
		`case "$o" in *'` + machineMark + `end'*) printf '%s\n' "$o"; exit 0 ;; esac` + "\n" +
		`PATH="$PATH:$HOME/.local/bin:$HOME/.bun/bin:$HOME/.npm-global/bin:/opt/homebrew/bin:/usr/local/bin" sh -c "$ALMA_QUOTA" </dev/null 2>/dev/null`
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// machineSeen is what is known of one computer's logins, each with when its
// numbers were true.
type machineSeen struct {
	codex, claude, agy codexRead
	asked              time.Time
}

// Machines are the agents' logins on the other computers.
func Machines(list func() ([]Machine, bool), exec func(machine, line string, timeoutS int) ([]byte, error)) Source {
	seen := map[string]*machineSeen{} // one read runs at a time
	return Source{
		Name: "machines", Every: machinesEvery,
		Read: func(ctx context.Context, refresh bool) ([]Account, bool) {
			all, ok := list()
			if !ok {
				return nil, false
			}
			now := time.Now()
			var wg sync.WaitGroup
			known := map[string]*machineSeen{}
			for _, m := range all {
				was := seen[m.Name]
				if was == nil {
					was = &machineSeen{}
				}
				known[m.Name] = was
				if !m.Up {
					continue
				}
				ask := refresh || now.Sub(was.asked) >= machineAsk
				wg.Go(func() {
					out, err := exec(m.Name, machineLine(refresh, ask), machineWait)
					if err != nil || !bytes.Contains(out, []byte(machineMark+"end")) {
						return
					}
					was.told(out, now)
					if ask {
						was.asked = now
					}
				})
			}
			done := make(chan struct{})
			go func() { wg.Wait(); close(done) }()
			select {
			case <-done:
			case <-ctx.Done():
				// The late one still writes to its own; forget them all.
				seen = map[string]*machineSeen{}
				return nil, false
			}
			seen = known
			var out []Account
			for _, m := range all {
				s := known[m.Name]
				for _, r := range []codexRead{s.claude, s.codex, s.agy} {
					if len(r.Windows) == 0 {
						continue
					}
					a := r.Account
					a.own, a.machine, a.dir, a.Label = true, m.Label, "machine:"+m.Name, m.Label
					a.Windows = slices.Clone(a.Windows)
					out = append(out, dated(a, r.at, claudeFresh))
				}
			}
			return out, true
		},
	}
}

// told takes in one answer. What it doesn't speak of stays as it was, but a
// login that is gone or another now.
func (s *machineSeen) told(out []byte, now time.Time) {
	var login, mail string
	var codex, claude codexRead
	var agy []string
	for _, line := range strings.Split(jsonx.DecodeUTF8(out), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), machineMark)
		if !ok {
			continue
		}
		kind, rest, _ := strings.Cut(rest, " ")
		switch kind {
		case "codex-login":
			login = strings.TrimSpace(rest)
		case "codex":
			if r, ok := codexLimits(strings.NewReader(rest), int64(len(rest))); ok && r.at.After(codex.at) {
				codex = r
			}
		case "codex-now":
			v, _ := jsonx.Parse([]byte(rest))
			if o := obj(v); o != nil {
				if res := obj(o.Val("result")); res != nil {
					if a, ok := codexTold(acproutes.CodexOwnLimits(res)); ok {
						codex = codexRead{Account: a, at: now}
					}
				}
			}
		case "claude-login":
			if m := machineMail.FindStringSubmatch(rest); m != nil {
				mail = m[1]
			}
		case "claude":
			v, _ := jsonx.Parse([]byte("{" + strings.TrimRight(strings.TrimSpace(rest), ",") + "}"))
			if ws, at := claudeNoted(obj(v)); len(ws) > 0 && at.After(claude.at) {
				claude = codexRead{Account: Account{Windows: ws}, at: at}
			}
		case "agy":
			agy = append(agy, rest)
		}
	}
	if login != s.codex.login {
		s.codex = codexRead{}
	}
	if len(codex.Windows) > 0 && !codex.at.Before(s.codex.at) {
		codex.login = login
		s.codex = codex
	}
	if !strings.EqualFold(mail, s.claude.Account.Account) {
		s.claude = codexRead{}
	}
	if len(claude.Windows) > 0 && !claude.at.Before(s.claude.at) {
		claude.Account = Account{Provider: "claude", Name: "Claude Code", Account: mail, Windows: claude.Windows}
		s.claude = claude
	}
	if rows, ok := acproutes.ParseAgyUsage(strings.Join(agy, "\n")); ok && len(rows) > 0 {
		s.agy = codexRead{Account: agyAccount(rows), at: now}
	}
}

// besides are the accounts with each login once: one that is signed in on
// this computer as well, or on two of the others, is one allowance. The
// first told stays, with the newer numbers of the two.
func besides(all []Account) []Account {
	var out []Account
next:
	for _, a := range all {
		if a.machine != "" {
			for i, o := range out {
				if vendor(o.Provider) != vendor(a.Provider) || !sameLogin(o, a) {
					continue
				}
				if o.own && o.AsOf != "" && a.AsOf == "" {
					out[i].Windows, out[i].AsOf = a.Windows, ""
				}
				continue next
			}
		}
		out = append(out, a)
	}
	return out
}

func sameLogin(a, b Account) bool {
	switch {
	case a.Account != "" && b.Account != "":
		return strings.EqualFold(a.Account, b.Account)
	case a.login != "" && b.login != "":
		return a.login == b.login
	}
	return resetTogether(a, b)
}
