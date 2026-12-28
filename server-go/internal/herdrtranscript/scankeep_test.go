package herdrtranscript

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

const keepNow = 1_790_000_000_000

func keepClock() float64 { return keepNow }

// keptIn has scans kept in a folder of the test's own.
func keptIn(t *testing.T) string {
	t.Helper()
	was := scansDir.Load()
	dir := filepath.Join(t.TempDir(), "scans")
	KeepScansIn(dir)
	t.Cleanup(func() { scansDir.Store(was) })
	return dir
}

// keepLines are the lines of a session with a bit of everything the scans
// gather, from a number on (so a later stretch differs), then pad bytes of
// what they pass over.
func keepLines(from, pad int) string {
	var b strings.Builder
	at := func(i int) string { return fmt.Sprintf("2026-09-20T01:%02d:%02d.000Z", from%60, i) }
	line := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	line(`{"type":"user","timestamp":"%s","message":{"role":"user","content":"go on %d"}}`, at(1), from)
	line(`{"type":"attachment","timestamp":"%s","attachment":{"type":"goal_status","condition":"all green","met":false,"reason":"no %d"}}`, at(2), from)
	line(`{"type":"assistant","timestamp":"%s","message":{"content":[{"type":"tool_use","id":"w%d","name":"ScheduleWakeup","input":{"delaySeconds":600,"prompt":"look \"again\""}}]}}`, at(3), from)
	line(`{"type":"assistant","timestamp":"%s","message":{"content":[{"type":"tool_use","id":"c%d","name":"CronCreate","input":{"cron":"*/5 * * * *","prompt":"é & <b>"}}]}}`, at(4), from)
	line(`{"type":"user","timestamp":"%s","message":{"content":[{"type":"tool_result","tool_use_id":"c%d","content":"Scheduled recurring job j%d (every 5 minutes)."}]}}`, at(5), from, from)
	line(`{"type":"assistant","timestamp":"%s","message":{"content":[{"type":"tool_use","id":"o%d","name":"CronCreate","input":{"cron":"1 1 1 1 *"}}]}}`, at(6), from)
	line(`{"type":"assistant","timestamp":"%s","message":{"content":[{"type":"tool_use","id":"b%d","name":"Bash","input":{"command":"sleep 9","run_in_background":true}}]}}`, at(7), from)
	line(`{"type":"user","timestamp":"%s","message":{"content":[{"type":"tool_result","tool_use_id":"b%d","content":"Command running in background with ID: job%d."}]}}`, at(8), from, from)
	line(`{"type":"mode_change","timestamp":"%s","mode":"goal","data":{"goal":{"objective":"ship %d","status":"active","tokenBudget":5,"tokensUsed":%d}}}`, at(9), from, from)
	filler := `{"type":"assistant","message":{"content":[{"type":"text","text":"` + strings.Repeat("z", 64<<10) + `"}]}}`
	for n := 0; n < pad; n += len(filler) + 1 {
		line("%s", filler)
	}
	return b.String()
}

// keptScan is one kind of scan, as a test drives it.
type keptScan struct {
	kind string
	// fresh is a new cache, as after a start: scan reads file and gives the
	// state (nil: not read yet), settle waits for the background.
	fresh func(keep bool) (scan func(file string) any, settle func(file string))
}

func keptScans() []keptScan {
	return []keptScan{
		{"claude", func(keep bool) (func(string) any, func(string)) {
			c := NewOngoingScan(keepClock).claude
			if !keep {
				c.keep = nil
			}
			return func(file string) (out any) {
				c.scan(file, func(s *claudeState) { v := *s; v.now = nil; out = v })
				return out
			}, c.settled
		}},
		{"pi", func(keep bool) (func(string) any, func(string)) {
			c := NewOngoingScan(keepClock).pi
			if !keep {
				c.keep = nil
			}
			return func(file string) (out any) {
				c.scan(file, func(s *piState) { v := *s; v.now = nil; out = v })
				return out
			}, c.settled
		}},
		{"jobs", func(keep bool) (func(string) any, func(string)) {
			c := newLineScans(freshJobIndex, indexJobLine)
			if keep {
				c.keep = keepJobs
			}
			return func(file string) (out any) {
				c.scan(file, func(s *jobIndex) { out = *s })
				return out
			}, c.settled
		}},
	}
}

func whole(t *testing.T, k keptScan, file string) any {
	t.Helper()
	scan, settle := k.fresh(false)
	scan(file)
	settle(file)
	state := scan(file)
	if state == nil {
		t.Fatalf("%s: never read", k.kind)
	}
	return state
}

// TestScansKeptAcrossStarts: after a start a long session's scan goes on
// from where it was, reads only what was added, and knows just what a scan
// of the whole file does.
func TestScansKeptAcrossStarts(t *testing.T) {
	for _, k := range keptScans() {
		t.Run(k.kind, func(t *testing.T) {
			dir := keptIn(t)
			file := filepath.Join(t.TempDir(), "s.jsonl")
			// The last line isn't whole yet: it is read again once it is.
			begun := `{"type":"user","timestamp":"2026-09-20T02:00:00.000Z","message":{"role":"user","content":"la`
			if err := os.WriteFile(file, []byte(keepLines(1, readAtOnce+1<<20)+begun), 0o600); err != nil {
				t.Fatal(err)
			}
			scan, settle := k.fresh(true)
			if scan(file) != nil {
				t.Fatal("a long file was read on the caller's turn")
			}
			settle(file)
			kept, _ := filepath.Glob(filepath.Join(dir, k.kind+"-*.json"))
			if len(kept) != 1 {
				t.Fatalf("kept %v", kept)
			}
			if st, _ := os.Stat(kept[0]); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
				t.Fatalf("kept as %v", st.Mode())
			}
			first := scan(file)

			appendTo(t, file, `st"}}`+"\n"+keepLines(2, 0))
			next, _ := k.fresh(true)
			got := next(file)
			if got == nil {
				t.Fatal("the next start reads the session again")
			}
			if want := whole(t, k, file); !reflect.DeepEqual(got, want) {
				t.Fatalf("went on to\n %+v\nwant\n %+v", got, want)
			}
			if reflect.DeepEqual(got, first) {
				t.Fatal("what was added was not read")
			}

			// Not the file that was read, or not by these rules: read whole.
			saved, err := os.ReadFile(kept[0])
			if err != nil {
				t.Fatal(err)
			}
			body, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range []struct {
				name        string
				saved, file []byte
			}{
				{"another start", saved, append([]byte(`{"a":1}`+"\n"), body...)},
				{"cut short", saved, body[:len(body)-len(body)/64]},
				{"other rules", bytes.Replace(saved, fmt.Appendf(nil, `{"rules":%d,`, scanRules), []byte(`{"rules":0,`), 1), body},
				{"half written", saved[:len(saved)/2], body},
			} {
				if c.name != "half written" && c.name != "other rules" && bytes.Equal(c.file, body) || c.name == "other rules" && bytes.Equal(c.saved, saved) {
					t.Fatalf("%s: the case changes nothing", c.name)
				}
				os.WriteFile(kept[0], c.saved, 0o600)
				os.WriteFile(file, c.file, 0o600)
				scan, settle := k.fresh(true)
				if scan(file) != nil {
					t.Fatalf("%s: the kept scan was used", c.name)
				}
				settle(file)
				if got, want := scan(file), whole(t, k, file); !reflect.DeepEqual(got, want) {
					t.Fatalf("%s: read\n %+v\nwant\n %+v", c.name, got, want)
				}
			}
		})
	}
}

// TestKeepScansInLetsGo: a scan nothing used in a month is removed; none is
// kept without a folder.
func TestKeepScansInLetsGo(t *testing.T) {
	dir := keptIn(t)
	os.MkdirAll(dir, 0o700)
	old, used := filepath.Join(dir, "claude-old.json"), filepath.Join(dir, "claude-used.json")
	for _, p := range []string{old, used} {
		os.WriteFile(p, []byte("{}"), 0o600)
	}
	long := time.Now().Add(-keepScanFor - time.Hour)
	os.Chtimes(old, long, long)
	KeepScansIn(dir)
	for i := 0; ; i++ {
		if _, err := os.Stat(old); os.IsNotExist(err) {
			break
		}
		if i > 200 {
			t.Fatal("an old scan is still there")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(used); err != nil {
		t.Fatal(err)
	}
	KeepScansIn("")
	if p := savedScanPath("claude", "x"); p != "" {
		t.Fatalf("kept in %q", p)
	}
}

// TestSavedScansHoldEveryField: a field added to a scan's state must be
// written down too (then raise scanRules, and the count here).
func TestSavedScansHoldEveryField(t *testing.T) {
	for _, c := range []struct {
		state any
		n     int
	}{{claudeState{}, 18}, {cronJob{}, 4}, {pendingCall{}, 5}, {piState{}, 3}, {jobIndex{}, 2}, {jobEntry{}, 3}} {
		if n := reflect.TypeOf(c.state).NumField(); n != c.n {
			t.Errorf("%T has %d fields, %d are written down (scankeep.go)", c.state, n, c.n)
		}
	}
	// A state with everything set comes back whole.
	one, s := 1.5, "s"
	full := &claudeState{
		goal: &s, goalAt: 1, goalSince: &one, goalChecks: []GoalCheck{{At: 1, Met: true, Reason: "r"}}, goalCount: 2,
		goalEnded: &OngoingGoal{Objective: "o", Status: "met", Last: &GoalCheck{At: 3}, Earlier: []GoalCheck{}}, promptAt: 4,
		wakeupDue: &one, wakeupCall: &s, wakeupPrompt: "p", wakeupEvery: &one, wakeupRuns: 5, wakeupSince: &one, wakeupLast: &one,
		crons: map[string]cronJob{}, pending: map[string]pendingCall{"t": {name: "CronDelete", at: 6, jobID: "j", cron: &s, prompt: &s}},
	}
	full.setCron("b", cronJob{at: 7, recurring: true, cron: &s, prompt: &s})
	full.setCron("a", cronJob{at: 8})
	keep := keepClaude(nil)
	data, err := json.Marshal(keep.save(full))
	if err != nil {
		t.Fatal(err)
	}
	if back, err := keep.load(data); err != nil || !reflect.DeepEqual(back, full) {
		t.Fatalf("came back as %+v (%v), want %+v", back, err, full)
	}
}

// TestScanRulesVersion: a scan is kept across updates of Alma, so a rule of
// what it gathers changed without raising scanRules would leave the long
// sessions with what the old rule gathered. When this fails: raise scanRules
// if the same lines may now give another state, then put the new sum here.
func TestScanRulesVersion(t *testing.T) {
	const wantRules, wantSum = 1, "94e0421f87902296"
	rules := map[string][]string{
		"keepgoing.go":  {"claudeWants", "foldClaudeLine", "foldClaudeParsed", "stampTime", "ownWords", "firstLetter", "ourCalls", "foldPiLine", "contentText", "lineTime", "msOf", "strOf", "nonEmpty", "jsNumber", "setCron", "deleteCron"},
		"background.go": {"indexJobLine", "indexJobResult", "hasJobName", "idAfter"},
	}
	// The patterns and limits they go by.
	limits := map[string]bool{"reScheduled": true, "wakeupMaxMs": true, "loopRoundMaxMs": true, "reJobNamed": true, "jobResultMax": true}
	h := sha256.New()
	for _, file := range []string{"background.go", "keepgoing.go"} {
		fset := token.NewFileSet()
		f, err := goparser.ParseFile(fset, file, nil, 0) // no comments
		if err != nil {
			t.Fatal(err)
		}
		found := 0
		ast.Inspect(f, func(n ast.Node) bool {
			if v, ok := n.(*ast.ValueSpec); ok && limits[v.Names[0].Name] {
				delete(limits, v.Names[0].Name)
				printer.Fprint(h, fset, v)
			}
			return true
		})
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			for _, name := range rules[file] {
				if fn.Name.Name == name {
					found++
					printer.Fprint(h, fset, fn)
				}
			}
		}
		if found != len(rules[file]) {
			t.Fatalf("%s has %d of %v", file, found, rules[file])
		}
	}
	if len(limits) > 0 {
		t.Fatalf("no %v", limits)
	}
	if sum := hex.EncodeToString(h.Sum(nil))[:16]; scanRules != wantRules || sum != wantSum {
		t.Errorf("scanRules %d with rules %s; the test knows %d with %s", scanRules, sum, wantRules, wantSum)
	}
}

// TestBackgroundScansTakeTurns: with every slot taken a scan in the
// background waits, and goes on once one is free.
func TestBackgroundScansTakeTurns(t *testing.T) {
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, []byte(strings.Repeat(strings.Repeat("x", 1023)+"\n", readAtOnce>>10+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	for range cap(scanSlots) {
		scanSlots <- struct{}{}
	}
	lines := 0
	c := newLineScans(func() struct{} { return struct{}{} }, func(struct{}, []byte, int64) { lines++ })
	c.scan(file, nil)
	time.Sleep(50 * time.Millisecond)
	s := c.m[file]
	s.mu.Lock()
	early := s.offset
	s.mu.Unlock()
	for range cap(scanSlots) {
		<-scanSlots
	}
	c.settled(file)
	if early != 0 {
		t.Fatalf("read %d bytes with no slot free", early)
	}
	if !c.scan(file, nil) || lines != readAtOnce>>10+1 {
		t.Fatalf("read %d lines", lines)
	}
}
