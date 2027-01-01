package quotas

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/acproutes"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

func write(t *testing.T, path, body string, at time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func limits(at time.Time, id string, five, week float64, reset time.Time) string {
	b, _ := json.Marshal(map[string]any{"timestamp": at.UTC().Format(time.RFC3339Nano), "type": "event_msg", "payload": map[string]any{
		"type": "token_count", "rate_limits": map[string]any{
			"limit_id": id, "plan_type": "pro", "credits": nil,
			"primary":   map[string]any{"used_percent": five, "window_minutes": 300, "resets_at": reset.Unix()},
			"secondary": map[string]any{"used_percent": week, "window_minutes": 10080, "resets_at": reset.Add(72 * time.Hour).Unix()},
		}}})
	return string(b) + "\n"
}

func meta(provider string) string {
	return `{"timestamp":"2026-12-25T10:00:00Z","type":"session_meta","payload":{"id":"x","model_provider":"` + provider + `"}}` + "\n"
}

func session(home string, at time.Time, name string) string {
	return filepath.Join(home, "sessions", at.Format("2006"), at.Format("01"), at.Format("02"), "rollout-"+name+".jsonl")
}

func TestCodexReadsItsNewestRecord(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	reset := now.Add(2 * time.Hour).Truncate(time.Second)
	old := now.Add(-30 * time.Hour)
	write(t, session(home, old, "a"), meta("openai")+limits(old, "codex", 90, 90, reset), old)
	// The newest with the ChatGPT login: its last word counts, and another
	// model's own allowance after it does not.
	at := now.Add(-time.Minute)
	write(t, session(home, at, "b"), meta("openai")+limits(at.Add(-time.Hour), "codex", 5, 6, reset)+limits(at, "codex", 12.5, 38, reset)+
		limits(at, "codex_spark", 99, 99, reset)+`{"type":"response_item","payload":{"text":"\"rate_limits\" in words"}}`+"\n", at)
	// Newer still, but through another provider.
	write(t, session(home, now, "c"), meta("custom")+limits(now, "", 77, 77, reset), now)

	src := Codex(func() []string { return []string{home, t.TempDir()} }, nil)
	got, ok := src.Read(context.Background(), false)
	if !ok || len(got) != 1 {
		t.Fatalf("ok %v, %+v", ok, got)
	}
	a := got[0]
	if a.Plan != "pro" || a.AsOf != "" || len(a.Windows) != 2 {
		t.Fatalf("%+v", a)
	}
	if w := a.Windows[0]; w.Name != "5 hours" || w.Used != 12.5 || w.ResetsAt != reset.UTC().Format(time.RFC3339) {
		t.Errorf("five hours: %+v", w)
	}
	if w := a.Windows[1]; w.Name != "7 days" || w.Used != 38 {
		t.Errorf("the week: %+v", w)
	}
}

// A record can be gigabytes: only its end is read, wherever that falls.
func TestCodexReadsOnlyTheEnd(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	at := now.Add(-3 * time.Hour)
	body := meta("openai") + strings.Repeat(`{"type":"response_item","payload":{"text":"`+strings.Repeat("x", 1000)+`"}}`+"\n", 600) +
		limits(at, "codex", 41, 42, now.Add(time.Hour))
	write(t, session(home, at, "big"), body, at)
	got, _ := Codex(func() []string { return []string{home} }, nil).Read(context.Background(), false)
	if len(got) != 1 || got[0].Windows[0].Used != 41 {
		t.Fatalf("%+v", got)
	}
	if got[0].AsOf == "" {
		t.Error("numbers from three hours ago are not dated")
	}
}

// Two homes with one login are one account, with the newer numbers.
func TestCodexHomesWithOneLogin(t *testing.T) {
	one, two, other, now := t.TempDir(), t.TempDir(), t.TempDir(), time.Now()
	reset := now.Add(2 * time.Hour)
	hourAgo := now.Add(-time.Hour)
	write(t, session(one, now, "a"), meta("openai")+limits(hourAgo, "codex", 10, 10, reset), hourAgo)
	write(t, session(two, now, "b"), meta("openai")+limits(now, "codex", 20, 20, reset.Add(time.Second)), now)
	write(t, session(other, now, "c"), meta("openai")+limits(now, "codex", 30, 30, reset.Add(-time.Hour)), now)
	got, _ := Codex(func() []string { return []string{one, two, other} }, nil).Read(context.Background(), false)
	if len(got) != 2 || got[0].Windows[0].Used+got[1].Windows[0].Used != 50 {
		t.Fatalf("%+v", got)
	}
}

// Two Codex logins are two rows that can be told apart, in the homes' order,
// also when both were first used at the same moment.
func TestCodexLoginsHaveTheirNames(t *testing.T) {
	own, work, again, now := t.TempDir(), t.TempDir(), t.TempDir(), time.Now()
	login := func(home, account string) {
		write(t, filepath.Join(home, "auth.json"), `{"tokens":{"account_id":"`+account+`"}}`, now)
	}
	login(own, "one")
	login(work, "two")
	login(again, "one")
	reset := now.Add(2 * time.Hour)
	write(t, session(own, now, "a"), meta("openai")+limits(now.Add(-3*time.Minute), "codex", 10, 10, reset), now)
	write(t, session(work, now, "b"), meta("openai")+limits(now.Add(-2*time.Minute), "codex", 20, 20, reset), now)
	write(t, session(again, now, "c"), meta("openai")+limits(now.Add(-time.Minute), "codex", 30, 30, reset), now)
	name := "Work"
	s := &Service{
		Sources: []Source{Codex(func() []string { return []string{own, work, again} }, nil)},
		Label: func(dir string) string {
			switch dir {
			case own:
				return ""
			case work:
				return name
			}
			return "again"
		},
	}
	got, _ := s.Accounts(context.Background(), false)
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	// The third home is the first one's login: its newer numbers, one row.
	if got[0].Label != "" || got[0].Windows[0].Used != 30 || got[1].Label != "Work" || got[1].Windows[0].Used != 20 {
		t.Fatalf("%+v", got)
	}
	was := got[1].id()
	if got[0].id() == was {
		t.Error("both logins have the same id")
	}
	name = "Office"
	if got, _ = s.Accounts(context.Background(), false); got[1].Label != "Office" || got[1].id() != was {
		t.Errorf("after the new name: %+v, id %s, was %s", got[1], got[1].id(), was)
	}
}

// The answer of `codex app-server` to account/rateLimits/read.
func codexAnswer(t *testing.T, week float64, reset time.Time) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse([]byte(fmt.Sprintf(`{"limitId":"codex","limitName":null,"primary":null,"secondary":{"usedPercent":%v,"windowDurationMins":10080,"resetsAt":%d},"planType":"pro"}`, week, reset.Unix())))
	if err != nil {
		t.Fatal(err)
	}
	return obj(v)
}

// Limits that were reset early are in no record until the next message:
// Codex is asked once its records are no longer fresh (X: @Coffee12s).
func TestCodexIsAskedWhenItsRecordsAreOld(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	noted, reset := now.Add(-3*time.Hour), now.Add(7*24*time.Hour).Truncate(time.Second)
	// Opening Codex touches a record without new numbers.
	write(t, session(home, noted, "a"), meta("openai")+limits(noted, "codex", 60, 96, now.Add(time.Hour)), now)
	var asked int
	var fail error
	src := Codex(func() []string { return []string{home} }, func(_ context.Context, h string) (*jsonx.Object, error) {
		if asked++; h != home {
			t.Errorf("asked in %s", h)
		}
		if fail != nil {
			return nil, fail
		}
		return codexAnswer(t, float64(asked), reset), nil
	})
	read := func(refresh bool) Account {
		t.Helper()
		got, ok := src.Read(context.Background(), refresh)
		if !ok || len(got) != 1 {
			t.Fatalf("ok %v, %+v", ok, got)
		}
		return got[0]
	}
	a := read(false)
	if asked != 1 || a.AsOf != "" || a.Plan != "pro" || len(a.Windows) != 1 || a.Windows[0] != (Window{Name: "7 days", Used: 1, ResetsAt: reset.UTC().Format(time.RFC3339), WindowSeconds: 7 * 24 * 3600}) {
		t.Fatalf("asked %d, %+v", asked, a)
	}
	// The answer stands for a while, unless the person wants new numbers.
	if a = read(false); asked != 1 || a.Windows[0].Used != 1 {
		t.Errorf("asked %d, %+v", asked, a)
	}
	if a = read(true); asked != 2 || a.Windows[0].Used != 2 {
		t.Errorf("asked %d, %+v", asked, a)
	}
	// No answer: the last one stays.
	fail = errors.New("offline")
	if a = read(true); asked != 3 || a.Windows[0].Used != 2 {
		t.Errorf("asked %d, %+v", asked, a)
	}
	// A message sent since tells newer numbers.
	at := time.Now().Add(time.Second)
	write(t, session(home, now, "b"), meta("openai")+limits(at, "codex", 7, 8, reset), at)
	if a = read(false); asked != 3 || a.Windows[0].Used != 7 {
		t.Errorf("asked %d, %+v", asked, a)
	}
}

func TestCodexIsLeftAlone(t *testing.T) {
	now := time.Now()
	for name, at := range map[string]time.Time{"in use": now.Add(-5 * time.Minute), "unused": now.Add(-8 * 24 * time.Hour)} {
		home, asked := t.TempDir(), 0
		write(t, session(home, at, "a"), meta("openai")+limits(at, "codex", 60, 70, now.Add(time.Hour)), at)
		src := Codex(func() []string { return []string{home, filepath.Join(home, "gone")} }, func(context.Context, string) (*jsonx.Object, error) {
			asked++
			return nil, errors.New("signed out")
		})
		if got, _ := src.Read(context.Background(), false); asked != 0 || len(got) != 1 || got[0].Windows[0].Used != 60 {
			t.Errorf("%s: asked %d, %+v", name, asked, got)
		}
		// Refresh asks, though not in a folder that isn't there.
		if got, _ := src.Read(context.Background(), true); asked != 1 || len(got) != 1 || got[0].Windows[0].Used != 60 {
			t.Errorf("%s: asked %d after refresh, %+v", name, asked, got)
		}
	}
}

// The record touched last may hold older numbers than the one before it.
func TestCodexNewestNumbersStand(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	write(t, session(home, now, "a"), meta("openai")+limits(now.Add(-26*time.Hour), "codex", 90, 90, now.Add(time.Hour)), now)
	write(t, session(home, now, "b"), meta("openai")+limits(now.Add(-time.Minute), "codex", 11, 12, now.Add(time.Hour)), now.Add(-time.Minute))
	got, _ := Codex(func() []string { return []string{home} }, nil).Read(context.Background(), false)
	if len(got) != 1 || got[0].Windows[0].Used != 11 {
		t.Errorf("%+v", got)
	}
}

func claudeConf(at time.Time, used float64) string {
	b, _ := json.Marshal(map[string]any{
		"oauthAccount": map[string]any{"emailAddress": "me@example.com", "organizationRole": "admin"},
		"cachedUsageUtilization": map[string]any{"fetchedAtMs": at.UnixMilli(), "utilization": map[string]any{
			"five_hour": map[string]any{"utilization": used, "resets_at": "2099-01-01T00:00:00.123456+00:00"},
			"seven_day": map[string]any{"utilization": 61, "resets_at": "2099-01-03T00:00:00+00:00"}, "seven_day_opus": nil,
		}}})
	return string(b)
}

func TestClaudeAsksTheVendorOnlyWhenItMust(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	conf := filepath.Join(home, ".claude.json")
	asked, answer := 0, `{"fiveHour":{"utilization":7,"resetsAt":"2099-01-01T00:00:00Z"},"sevenDay":{"utilization":8},"subscriptionType":"max"}`
	src := Claude(func() string { return home }, func() bool { return false }, func(context.Context) *jsonx.Object {
		asked++
		v, _ := jsonx.Parse([]byte(answer))
		return obj(v)
	})
	read := func(refresh bool) ([]Account, bool) { return src.Read(context.Background(), refresh) }

	if got, ok := read(false); !ok || got != nil || asked != 0 {
		t.Fatalf("no Claude here: %v %+v, asked %d", ok, got, asked)
	}
	write(t, conf, `{"numStartups":3}`, now)
	if got, _ := read(true); got != nil || asked != 0 {
		t.Fatalf("signed out: %+v, asked %d", got, asked)
	}
	write(t, conf, claudeConf(now.Add(-time.Minute), 44), now)
	if got, _ := read(false); len(got) != 1 || got[0].Windows[0].Used != 44 || got[0].AsOf != "" || asked != 0 {
		t.Fatalf("Claude's own fresh note: %+v, asked %d", got, asked)
	}
	write(t, conf, claudeConf(now.Add(-48*time.Hour), 44), now.Add(-30*time.Hour))
	if got, _ := read(false); len(got) != 1 || got[0].Windows[0].Used != 44 || got[0].AsOf == "" || asked != 0 {
		t.Fatalf("not used today: %+v, asked %d", got, asked)
	}
	if got, _ := read(true); len(got) != 1 || got[0].Windows[0].Used != 7 || got[0].Plan != "max" || got[0].Account != "me@example.com" || asked != 1 {
		t.Fatalf("asked for: %+v, asked %d", got, asked)
	}
	write(t, conf, claudeConf(now.Add(-time.Hour), 44), now)
	if got, _ := read(false); got[0].Windows[0].Used != 7 || asked != 2 {
		t.Fatalf("in use, the note an hour old: %+v, asked %d", got, asked)
	}
	answer = `{}`
	if got, ok := read(false); !ok || got[0].Windows[0].Used != 44 || got[0].AsOf == "" || len(got[0].Windows) != 2 {
		t.Fatalf("no answer: %v %+v", ok, got)
	}
	if src.Due(now.Add(time.Minute)) || !src.Due(now.Add(-time.Minute)) {
		t.Error("due follows Claude's use")
	}
}

func claudeConfFor(email string, at time.Time, used float64) string {
	b, _ := json.Marshal(map[string]any{
		"oauthAccount": map[string]any{"emailAddress": email, "organizationRole": "admin"},
		"cachedUsageUtilization": map[string]any{"fetchedAtMs": at.UnixMilli(), "utilization": map[string]any{
			"five_hour": map[string]any{"utilization": used, "resets_at": "2099-01-01T00:00:00.123456+00:00"},
			"seven_day": map[string]any{"utilization": 61, "resets_at": "2099-01-03T00:00:00+00:00"},
		}}})
	return string(b)
}

func TestClaudeAccountsReadsExtraDirsLocally(t *testing.T) {
	home, dirA, dirB, dirDup := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	now := time.Now()
	write(t, filepath.Join(dirA, ".claude.json"), claudeConfFor("a@example.com", now.Add(-time.Minute), 12), now)
	write(t, filepath.Join(dirB, ".claude.json"), claudeConfFor("b@example.com", now.Add(-2*time.Hour), 55), now.Add(-2*time.Hour))
	write(t, filepath.Join(dirDup, ".claude.json"), claudeConfFor("A@example.com", now.Add(-3*time.Hour), 99), now.Add(-3*time.Hour))

	asked := 0
	src := ClaudeAccounts(
		func() string { return home },
		func() []string { return []string{dirA, dirB, dirDup, filepath.Join(home, "missing")} },
		func() bool { return false },
		func(context.Context) *jsonx.Object {
			asked++
			return nil
		},
	)
	for _, refresh := range []bool{false, true} {
		got, ok := src.Read(context.Background(), refresh)
		if !ok || len(got) != 2 || asked != 0 {
			t.Fatalf("refresh=%v: ok=%v asked=%d got=%+v", refresh, ok, asked, got)
		}
		if got[0].Account != "a@example.com" || got[0].Windows[0].Used != 12 || got[0].AsOf != "" {
			t.Errorf("account A: %+v", got[0])
		}
		if got[1].Account != "b@example.com" || got[1].Windows[0].Used != 55 || got[1].AsOf == "" {
			t.Errorf("account B: %+v", got[1])
		}
	}
	if src.Due(now.Add(time.Minute)) || !src.Due(now.Add(-time.Minute)) {
		t.Error("Due should track extra Claude account files")
	}
}

// TestClaudeAccountsKeepsTheDefaultLogin: the default login's row stays when
// the vendor gives no answer, and another account's use is no reason to ask
// the vendor about it.
func TestClaudeAccountsKeepsTheDefaultLogin(t *testing.T) {
	home, dir, now := t.TempDir(), t.TempDir(), time.Now()
	conf, other := filepath.Join(home, ".claude.json"), filepath.Join(dir, ".claude.json")
	write(t, conf, claudeConf(now.Add(-time.Hour), 44), now.Add(-time.Minute))
	write(t, other, claudeConfFor("b@example.com", now.Add(-time.Minute), 55), now.Add(-time.Minute))
	asked, answer := 0, `{"fiveHour":{"utilization":7,"resetsAt":"2099-01-01T00:00:00Z"}}`
	src := ClaudeAccounts(func() string { return home }, func() []string { return []string{dir} }, func() bool { return true },
		func(context.Context) *jsonx.Object {
			asked++
			v, _ := jsonx.Parse([]byte(answer))
			return obj(v)
		})
	check := func(when string, wantAsked int, wantDated bool) {
		t.Helper()
		got, ok := src.Read(context.Background(), false)
		if !ok || len(got) != 2 || got[0].Account != "me@example.com" || got[0].Windows[0].Used != 7 || got[1].Account != "b@example.com" {
			t.Fatalf("%s: ok=%v %+v", when, ok, got)
		}
		if asked != wantAsked || (got[0].AsOf != "") != wantDated {
			t.Fatalf("%s: asked %d, dated %q", when, asked, got[0].AsOf)
		}
	}
	check("both signed in", 1, false)
	write(t, other, claudeConfFor("b@example.com", now, 56), now.Add(time.Minute))
	check("only the other account was used", 1, false)
	// The default login is used again, its note is gone and the vendor is silent.
	answer = `{}`
	write(t, conf, `{"oauthAccount":{"emailAddress":"me@example.com"}}`, now.Add(time.Minute))
	check("no answer", 2, true)
}

// TestAgySignedInHasNoTokenFile: agy keeps its login in the system's keyring,
// and a row that waited for the token file was shown on hardly any computer
// (X: @Coffee12s).
func TestAgySignedInHasNoTokenFile(t *testing.T) {
	home, ran := t.TempDir(), 0
	rows := []acproutes.Window{{Group: "Gemini", Window: "fiveHour", Remaining: 90}, {Group: "Gemini", Window: "weekly", Remaining: 25.5, ResetsAt: "2099-01-01T00:00:00Z"}}
	var fails error
	src := Agy(func() string { return home }, func(context.Context) ([]acproutes.Window, error) {
		ran++
		if fails != nil {
			return nil, fails
		}
		return rows, nil
	})
	if got, ok := src.Read(context.Background(), true); !ok || got != nil || ran != 0 || src.Due(time.Time{}) {
		t.Fatalf("never used here: %+v, ran %d", got, ran)
	}
	write(t, filepath.Join(home, ".gemini", "antigravity-cli", "conversations", "a.db"), "x", time.Now())
	if !src.Due(time.Time{}) {
		t.Error("a first conversation isn't due")
	}
	got, ok := src.Read(context.Background(), false)
	if !ok || len(got) != 1 || got[0].Windows[0] != (Window{Name: "5 hours", Group: "Gemini", Used: 10}) || got[0].Windows[1].Used != 74.5 || got[0].Windows[1].Name != "Weekly" {
		t.Fatalf("%v %+v", ok, got)
	}
	// What agy 1.6.4 prints when nobody is signed in: an answer, no account.
	fails = errors.New("Error: Please sign in to view account usage. Launch the CLI without arguments to sign in.")
	if got, ok := src.Read(context.Background(), false); !ok || got != nil {
		t.Errorf("signed out: %v %+v", ok, got)
	}
	fails = errors.New("no")
	if _, ok = src.Read(context.Background(), false); ok {
		t.Error("a failed run counts as an answer")
	}
}

func fixed(name string, every time.Duration, read func() ([]Account, bool)) Source {
	return Source{Name: name, Every: every, Read: func(context.Context, bool) ([]Account, bool) { return read() }}
}

func TestOneLoginIsShownOnce(t *testing.T) {
	at := time.Now().Add(time.Hour).UTC()
	reset := at.Format(time.RFC3339)
	near := at.Add(20 * time.Second).Format(time.RFC3339Nano)
	s := &Service{Sources: []Source{
		fixed("claude", time.Hour, func() ([]Account, bool) {
			return []Account{{Provider: "claude", Name: "Claude Code", Account: "Me@example.com", own: true, Windows: []Window{{Name: "5 hours", Used: 1}}}}, true
		}),
		fixed("codex", time.Hour, func() ([]Account, bool) {
			return []Account{{Provider: "codex", Name: "Codex", own: true, Windows: []Window{{Name: "7 days", Used: 2, ResetsAt: reset}}}}, true
		}),
		fixed("agy", time.Hour, func() ([]Account, bool) {
			return []Account{{Provider: "agy", Name: "Antigravity", own: true, Windows: []Window{{Name: "Weekly", Used: 3}}}}, true
		}),
		fixed("magpie", time.Hour, func() ([]Account, bool) {
			return []Account{
				{Provider: "claude", Name: "Claude Code", Account: "me@example.com", Windows: []Window{{Name: "5 hours", Used: 4}}},
				{Provider: "codex", Name: "Codex", Account: "Work", Windows: []Window{{Name: "7 days", Used: 5, ResetsAt: near}}},
				{Provider: "agy-tui", Name: "Antigravity", Account: "else@example.com", Windows: []Window{{Name: "Weekly", Used: 6}}},
				{Provider: "deepseek", Name: "DeepSeek", Balance: "$7.00"},
				{Provider: "words", Name: "Words", Windows: []Window{{Name: "Page", Text: "open"}}},
				{Provider: "none", Name: "None"},
			}, true
		}),
	}}
	got, pending := s.Accounts(context.Background(), false)
	var names []string
	for _, a := range got {
		names = append(names, a.Provider)
	}
	if want := "agy claude codex agy-tui deepseek"; strings.Join(names, " ") != want || pending {
		t.Fatalf("%v, pending %v; want %s", names, pending, want)
	}
}

func TestReadsBehindTheAnswer(t *testing.T) {
	now := time.Now()
	hold, reads, fail := make(chan struct{}), 0, false
	reset := now.Add(10 * time.Minute)
	s := &Service{Now: func() time.Time { return now }, Sources: []Source{fixed("codex", time.Minute, func() ([]Account, bool) {
		<-hold
		reads++
		return []Account{{Provider: "codex", Name: "Codex", own: true, Windows: []Window{{Name: "5 hours", Used: float64(reads), ResetsAt: reset.Format(time.RFC3339)}}}}, !fail
	})}}
	if got, pending := s.Accounts(context.Background(), false); len(got) != 0 || !pending {
		t.Fatalf("a slow read holds the answer: %+v %v", got, pending)
	}
	close(hold)
	used := func() float64 {
		t.Helper()
		got, pending := s.Accounts(context.Background(), false)
		if len(got) != 1 || pending {
			t.Fatalf("%+v, pending %v", got, pending)
		}
		return got[0].Windows[0].Used
	}
	if u := used(); u != 1 {
		t.Fatalf("used %v: the read under way was not waited for", u)
	}
	now = now.Add(30 * time.Second)
	if u := used(); u != 1 {
		t.Fatalf("read again within the minute (%v)", u)
	}
	now = now.Add(time.Minute)
	if u := used(); u != 2 {
		t.Fatalf("not read again after the minute (%v)", u)
	}
	// Past its reset, a window is whole again, whatever was last read.
	fail = true
	now = now.Add(20 * time.Minute)
	got, _ := s.Accounts(context.Background(), false)
	if w := got[0].Windows[0]; w.Used != 0 || w.ResetsAt != "" {
		t.Errorf("after the reset: %+v", w)
	}
	if got[0].AsOf == "" {
		t.Error("numbers from before the reads failed are not dated")
	}
}

// A plan that ended weeks ago isn't all there: past a week without newer
// numbers, a window after its reset is unknown.
func TestOldNumbersAreForgotten(t *testing.T) {
	now := time.Now()
	at := func(d time.Duration) string { return now.Add(d).UTC().Format(time.RFC3339) }
	const day = 24 * time.Hour
	windows := []Window{
		{Name: "5 hours", Used: 40, ResetsAt: at(-20 * day)}, {Name: "7 days", Used: 61, ResetsAt: at(-15 * day)}, {Name: "7 days · Opus"},
		{Name: "month", Used: 30, ResetsAt: at(day)}, {Name: "credits", Text: "$5"},
	}
	read := func(asOf string) (out []string) {
		s := &Service{Now: func() time.Time { return now }, Sources: []Source{fixed("claude", time.Minute, func() ([]Account, bool) {
			return []Account{{Provider: "claude", Name: "Claude Code", own: true, AsOf: asOf, Windows: windows}}, true
		})}}
		s.Accounts(context.Background(), true)
		got, _ := s.Accounts(context.Background(), false)
		for _, a := range got {
			for _, w := range a.Windows {
				out = append(out, fmt.Sprint(w.Name, " ", w.Used))
			}
		}
		return out
	}
	if got := read(at(-21 * day)); fmt.Sprint(got) != "[month 30 credits 0]" {
		t.Errorf("three weeks old: %q", got)
	}
	// Two days old, they are whole again after the reset, as before.
	if got := read(at(-2 * day)); fmt.Sprint(got) != "[5 hours 0 7 days 0 7 days · Opus 0 month 30 credits 0]" {
		t.Errorf("two days old: %q", got)
	}
	windows = windows[:3]
	if got := read(at(-21 * day)); got != nil {
		t.Errorf("nothing known, yet shown: %q", got)
	}
}

func TestServeShape(t *testing.T) {
	s := &Service{Sources: []Source{fixed("m", time.Hour, func() ([]Account, bool) {
		return []Account{{Provider: "cursor", Icon: "cursor", Name: "Cursor", Account: "a@example.com", Plan: "pro", Windows: []Window{
			{Name: "Month", Used: 130, ResetsAt: "2099-01-01T00:00:00Z"}, {Name: "Credits", Text: "12 left"}, {Name: "On-demand", Display: "$0.00", Unlimited: true},
		}}}, true
	})}}
	w := httptest.NewRecorder()
	if err := s.serve(w, httptest.NewRequest("GET", "/api/quotas", nil), nil, false); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Accounts []map[string]any `json:"accounts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Accounts) != 1 {
		t.Fatalf("%v %s", err, w.Body)
	}
	id, _ := got.Accounts[0]["id"].(string)
	if !strings.HasPrefix(id, "cursor:") || strings.Contains(id, "example") {
		t.Errorf("id %q", id)
	}
	want := `"provider":"cursor","icon":"cursor","name":"Cursor","account":"a@example.com","plan":"pro","windows":[` +
		`{"name":"Month","used":100,"resetsAt":"2099-01-01T00:00:00Z"},{"name":"Credits","text":"12 left"},{"name":"On-demand","used":0,"display":"$0.00","unlimited":true}]}]}`
	if !strings.Contains(w.Body.String(), want) {
		t.Errorf("got  %s\nwant …%s", w.Body, want)
	}
}

// Hidden by the person, nobody is asked: not for a phone, not for a refresh.
func TestHiddenAsksNobody(t *testing.T) {
	var read atomic.Int32
	off := false
	s := &Service{Off: func() bool { return off }, Sources: []Source{fixed("m", 0, func() ([]Account, bool) {
		read.Add(1)
		return []Account{{Provider: "claude", Windows: []Window{{Name: "5 hours", Used: 1}}}}, true
	})}}
	if got, _ := s.Accounts(t.Context(), true); len(got) != 1 {
		t.Fatalf("shown: %+v", got)
	}
	was := read.Load()
	off = true
	for _, refresh := range []bool{false, true} {
		w := httptest.NewRecorder()
		if err := s.serve(w, httptest.NewRequest("GET", "/api/quotas", nil), nil, refresh); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(w.Body.String(), `"accounts":[]`) {
			t.Errorf("hidden: %s", w.Body)
		}
	}
	if read.Load() != was {
		t.Error("hidden, yet asked")
	}
}

// A vendor that gives no numbers is left alone for longer each time.
func TestClaudeRefusalIsNotRepeated(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	write(t, filepath.Join(home, ".claude.json"), claudeConf(now.Add(-time.Hour), 44), now)
	asked, answer := 0, `{}`
	src := Claude(func() string { return home }, func() bool { return true }, func(context.Context) *jsonx.Object {
		asked++
		v, _ := jsonx.Parse([]byte(answer))
		return obj(v)
	})
	for range 3 {
		if got, ok := src.Read(t.Context(), false); !ok || got[0].Windows[0].Used != 44 {
			t.Fatalf("%v %+v", ok, got)
		}
	}
	if asked != 1 {
		t.Errorf("refused, yet asked %d times", asked)
	}
	answer = `{"fiveHour":{"utilization":7,"resetsAt":"2099-01-01T00:00:00Z"}}`
	if got, _ := src.Read(t.Context(), true); asked != 2 || got[0].Windows[0].Used != 7 {
		t.Errorf("the person asked: %d, %+v", asked, got)
	}
	if _, _ = src.Read(t.Context(), false); asked != 3 {
		t.Errorf("answered again, it is asked as before: %d", asked)
	}
}
