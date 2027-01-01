package quotas

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// farHost runs lines as another computer would: a shell of its own, whose
// home is home and whose programs are those in home/bin.
func farHost(t *testing.T, home string) func(string, string, int) ([]byte, error) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the line is for a POSIX shell")
	}
	return func(_, line string, _ int) ([]byte, error) {
		ctx, stop := context.WithTimeout(t.Context(), 40*time.Second)
		defer stop()
		c := exec.CommandContext(ctx, "/bin/sh", "-c", line)
		c.Env = []string{"HOME=" + home, "SHELL=/bin/sh", "PATH=" + filepath.Join(home, "bin") + ":/usr/bin:/bin:/usr/sbin:/sbin"}
		return c.Output()
	}
}

func program(t *testing.T, home, name, body string) {
	t.Helper()
	p := filepath.Join(home, "bin", name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// claudeFile is .claude.json as Claude Code writes it: indented by two.
func claudeFile(mail string, at time.Time, used float64) string {
	v, _ := jsonx.Parse([]byte(claudeConfFor(mail, at, used)))
	o := obj(v)
	b := "{\n"
	for i, k := range []string{"oauthAccount", "cachedUsageUtilization"} {
		in := obj(o.Val(k))
		b += `  "` + k + "\": {\n"
		for j, f := range in.Keys() {
			x := jsonx.Marshal(in.Val(f))
			b += `    "` + f + `": ` + string(x)
			if j < len(in.Keys())-1 {
				b += ","
			}
			b += "\n"
		}
		b += "  }"
		if i == 0 {
			b += ","
		}
		b += "\n"
	}
	return b + "}\n"
}

func one(t *testing.T, all []Account, provider string) Account {
	t.Helper()
	for _, a := range all {
		if a.Provider == provider {
			return a
		}
	}
	t.Fatalf("no %s in %+v", provider, all)
	return Account{}
}

func TestMachinesReadTheirOwnLogins(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	codex := filepath.Join(home, ".codex")
	write(t, filepath.Join(codex, "auth.json"), `{"tokens":{"account_id":"acct-1","access_token":"far-secret"}}`, now)
	write(t, session(codex, now, "a"), meta("openai")+limits(now.Add(-time.Minute), "codex", 12, 34, now.Add(time.Hour)), now.Add(-time.Minute))
	// Another provider's session is not this login's.
	write(t, session(codex, now, "b"), meta("other")+limits(now, "codex", 99, 99, now.Add(time.Hour)), now)
	write(t, filepath.Join(home, ".claude.json"), claudeFile("far@example.com", now.Add(-time.Minute), 44), now)
	box := []Machine{{Name: "wsl-ubuntu", Label: "Ubuntu", Up: true}, {Name: "asleep", Label: "asleep"}}
	var said []byte
	far := farHost(t, home)
	src := Machines(func() ([]Machine, bool) { return box, true }, func(m, line string, s int) ([]byte, error) {
		if m != "wsl-ubuntu" {
			t.Errorf("asked %s, which isn't connected", m)
		}
		out, err := far(m, line, s)
		said = append(said, out...)
		return out, err
	})
	all, ok := src.Read(context.Background(), false)
	if !ok || len(all) != 2 {
		t.Fatalf("%v %+v\n%s", ok, all, said)
	}
	cx, cc := one(t, all, "codex"), one(t, all, "claude")
	if len(cx.Windows) != 2 || cx.Windows[0].Used != 12 || cx.Windows[1].Used != 34 || cx.Label != "Ubuntu" || cx.AsOf != "" {
		t.Errorf("codex %+v", cx)
	}
	if len(cc.Windows) != 2 || cc.Windows[0].Used != 44 || cc.Account != "far@example.com" || cc.Label != "Ubuntu" || cc.AsOf != "" {
		t.Errorf("claude %+v", cc)
	}
	if strings.Contains(string(said), "far-secret") {
		t.Error("a login left that computer")
	}

	// It can't be read now: what it told stands.
	far = func(string, string, int) ([]byte, error) { return nil, errors.New("gone") }
	if all, ok := src.Read(context.Background(), false); !ok || len(all) != 2 {
		t.Errorf("after a failed read: %v %+v", ok, all)
	}
	// Taken off the list, it is gone.
	box = nil
	if all, ok := src.Read(context.Background(), false); !ok || len(all) != 0 {
		t.Errorf("no computers: %v %+v", ok, all)
	}
}

func TestMachinesClaudeIsNeverAsked(t *testing.T) {
	for _, s := range []string{"credentials", "anthropic.com", "curl", "accessToken", "security find"} {
		if strings.Contains(machineScript, s) {
			t.Errorf("the script speaks of %q", s)
		}
	}
	home, now := t.TempDir(), time.Now()
	write(t, filepath.Join(home, ".claude.json"), claudeFile("far@example.com", now.Add(-26*time.Hour), 44), now)
	src := Machines(func() ([]Machine, bool) { return []Machine{{Name: "m", Label: "m", Up: true}}, true }, farHost(t, home))
	all, _ := src.Read(context.Background(), true)
	if cc := one(t, all, "claude"); cc.AsOf == "" || cc.Windows[0].Used != 44 {
		t.Errorf("a day-old note: %+v", cc)
	}
}

func TestMachinesAskCodexAndAntigravity(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	codex := filepath.Join(home, ".codex")
	log := filepath.Join(home, "asked")
	write(t, filepath.Join(codex, "auth.json"), `{"tokens":{"account_id":"acct-1"}}`, now)
	write(t, session(codex, now.Add(-time.Hour), "a"), meta("openai")+limits(now.Add(-time.Hour), "codex", 12, 34, now.Add(time.Hour)), now.Add(-time.Hour))
	program(t, home, "codex", `echo codex >>`+shq(log)+`
while IFS= read -r l; do
  case $l in *rateLimits/read*) echo '{"id":2,"result":{"rateLimits":{"limitId":"codex","planType":"plus","primary":{"usedPercent":70,"windowDurationMins":300,"resetsAt":4070908800},"secondary":{"usedPercent":20,"windowDurationMins":10080,"resetsAt":4070908800}}}}' ;; esac
done
`)
	src := Machines(func() ([]Machine, bool) { return []Machine{{Name: "m", Label: "m", Up: true}}, true }, farHost(t, home))
	asked := func() int { b, _ := os.ReadFile(log); return strings.Count(string(b), "codex") }
	all, _ := src.Read(context.Background(), false)
	if cx := one(t, all, "codex"); cx.Windows[0].Used != 70 || cx.AsOf != "" || asked() != 1 {
		t.Errorf("asked %d: %+v", asked(), cx)
	}
	// Not again so soon, and what it told stays over the older note.
	all, _ = src.Read(context.Background(), false)
	if cx := one(t, all, "codex"); cx.Windows[0].Used != 70 || asked() != 1 {
		t.Errorf("asked %d: %+v", asked(), cx)
	}
	all, _ = src.Read(context.Background(), true)
	if asked() != 2 || len(all) != 1 {
		t.Errorf("a person's ask: %d, %+v", asked(), all)
	}
}

// Signed in to one account here and there, it is one allowance.
func TestMachinesSameLoginOnce(t *testing.T) {
	win := func(used float64) []Window {
		return []Window{{Name: "5 hours", Used: used, ResetsAt: "2099-01-01T00:00:00Z"}}
	}
	here := Account{Provider: "claude", Name: "Claude Code", Account: "me@example.com", Windows: win(5), own: true}
	same := Account{Provider: "claude", Name: "Claude Code", Account: "Me@example.com", Windows: win(50), own: true, machine: "Ubuntu"}
	other := Account{Provider: "claude", Name: "Claude Code", Account: "you@example.com", Windows: win(50), own: true, machine: "Ubuntu"}
	cx := Account{Provider: "codex", Name: "Codex", Windows: win(5), own: true, login: "a"}
	cxFar := Account{Provider: "codex", Name: "Codex", Windows: win(6), own: true, login: "b", machine: "Ubuntu"}
	for _, c := range []struct {
		name string
		in   []Account
		want int
	}{
		{"same login", []Account{here, same}, 1},
		{"another login", []Account{here, other}, 2},
		{"another codex login", []Account{cx, cxFar}, 2},
		{"two here", []Account{here, here}, 2},
	} {
		if got := besides(slices.Clone(c.in)); len(got) != c.want {
			t.Errorf("%s: %d accounts, want %d: %+v", c.name, len(got), c.want, got)
		}
	}
	old := here
	old.AsOf = "2026-12-01T00:00:00Z"
	if got := besides([]Account{old, same}); len(got) != 1 || got[0].AsOf != "" || got[0].Windows[0].Used != 50 || got[0].machine != "" {
		t.Errorf("the newer numbers: %+v", got)
	}
}
