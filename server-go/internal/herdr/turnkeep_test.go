package herdr

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/printer"
	"go/token"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
)

// tkRig is one run of the server over a folder of sessions: what it names
// is told by hand, and what it keeps goes to dir.
type tkRig struct {
	t       *testing.T
	keep    *TurnKeep
	titles  *TurnTitles
	n       *TurnNamer
	asked   []string
	answers []func(string, error)
}

func tkStart(t *testing.T, dir string) *tkRig {
	r := &tkRig{t: t}
	never := func(float64, func()) func() { return func() {} }
	r.keep = NewTurnKeep(filepath.Join(dir, "latest-turns.json"), never)
	r.titles = NewTurnTitles(TurnTitlesOptions{
		Summarize: func(text string, done func(string, error)) {
			r.asked = append(r.asked, text)
			r.answers = append(r.answers, done)
		},
		After: never,
		Warn:  func(string, ...any) {},
	})
	r.n = NewTurnNamer(TurnNamerOptions{
		Titles: r.titles,
		Transcript: func(pane string) (TurnTailReader, string, bool, error) {
			return &herdrtranscript.Transcript{Path: filepath.Join(dir, pane+".jsonl"), Format: herdrtranscript.Claude}, "s-" + pane, true, nil
		},
		PaneTurns:  &PaneTurnTitles{},
		Redecorate: func() {},
		After:      never,
		Warn:       t.Logf,
		Kept:       r.keep,
	})
	return r
}

// name is what pane is called, the model answering with answer when it is
// asked; asked is whether it was.
func (r *tkRig) name(pane, answer string, fail error) (title string, asked bool) {
	r.t.Helper()
	had, called := len(r.asked), false
	r.n.NamedTurnAsync(pane, math.Inf(1), true, func(s, _ string) { title, called = s, true })
	if asked = len(r.asked) > had; asked {
		r.answers[had](answer, fail)
	}
	if !called {
		r.t.Fatalf("%s: no answer", pane)
	}
	return title, asked
}

// stop ends the run and starts the next.
func (r *tkRig) restart(dir string) *tkRig {
	r.keep.Save()
	return tkStart(r.t, dir)
}

func tkWrite(t *testing.T, dir, pane string, at time.Time, turns ...string) {
	t.Helper()
	var b strings.Builder
	for i, s := range turns {
		who, text, _ := strings.Cut(s, ": ")
		content := fmt.Sprintf("%q", text)
		if who == "assistant" {
			content = fmt.Sprintf(`[{"type":"text","text":%q}]`, text)
		}
		fmt.Fprintf(&b, `{"parentUuid":null,"isSidechain":false,"sessionId":"x","type":"%s","uuid":"u%d","timestamp":"2026-12-01T00:00:0%d.000Z","message":{"role":"%s","content":%s}}`+"\n", who, i, i, who, content)
	}
	file := filepath.Join(dir, pane+".jsonl")
	if err := os.WriteFile(file, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, at, at); err != nil {
		t.Fatal(err)
	}
}

// TestLatestTurnsKeptAcrossStarts: a chat named before is named again after
// a restart with its transcript unread, and read anew once that changed.
func TestLatestTurnsKeptAcrossStarts(t *testing.T) {
	dir, at := t.TempDir(), time.Unix(1_790_000_000, 123_000_000)
	tkWrite(t, dir, "a", at, "user: fix the login page", "assistant: fixed it")
	r := tkStart(t, dir)
	if title, asked := r.name("a", "Login page fix", nil); title != "Login page fix" || !asked {
		t.Fatalf("first start: %q, asked %v", title, asked)
	}

	// Other words of the same length at the same time: only a read tells.
	tkWrite(t, dir, "a", at, "user: fix the sound page", "assistant: fixed it")
	r = r.restart(dir)
	if title, asked := r.name("a", "Sound page fix", nil); title != "Login page fix" || asked {
		t.Errorf("second start: %q, asked %v; want the name kept, nothing read or asked", title, asked)
	}
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(filepath.Join(dir, "latest-turns.json")); err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("kept as %v, %v; want it for the user alone", st, err)
		}
	}

	// Written to since, even with the size the same.
	tkWrite(t, dir, "a", at.Add(time.Millisecond), "user: speed up the sound", "assistant: done now")
	// The id is the first line's again, and stands for the turn: another one here.
	raw, _ := os.ReadFile(filepath.Join(dir, "a.jsonl"))
	os.WriteFile(filepath.Join(dir, "a.jsonl"), []byte(strings.ReplaceAll(string(raw), `"uuid":"u`, `"uuid":"v`)), 0o644)
	r = r.restart(dir)
	if title, asked := r.name("a", "Faster sound", nil); title != "Faster sound" || !asked {
		t.Errorf("after a change: %q, asked %v", title, asked)
	}

	// Gone: as without anything kept.
	os.Remove(filepath.Join(dir, "a.jsonl"))
	r = r.restart(dir)
	if title, _ := r.name("a", "", nil); title != "" {
		t.Errorf("with its transcript gone: %q", title)
	}
}

// TestKeptTurnGoesOn: "continue" is the turn it follows, whose name isn't
// asked for again though the transcript is read anew.
func TestKeptTurnGoesOn(t *testing.T) {
	dir, at := t.TempDir(), time.Unix(1_790_000_000, 0)
	tkWrite(t, dir, "a", at, "user: fix the login page", "assistant: half of it")
	r := tkStart(t, dir)
	r.name("a", "Login page fix", nil)
	tkWrite(t, dir, "a", at.Add(time.Hour), "user: fix the login page", "assistant: half of it", "user: continue", "assistant: all of it")
	r = r.restart(dir)
	if title, asked := r.name("a", "Other", nil); title != "Login page fix" || asked {
		t.Errorf("went on: %q, asked %v", title, asked)
	}
	tkWrite(t, dir, "a", at.Add(2*time.Hour), "user: fix the login page", "assistant: half of it", "user: now make the search page faster", "assistant: ok")
	if title, asked := r.name("a", "Search page speed", nil); title != "Search page speed" || !asked {
		t.Errorf("a new turn: %q, asked %v", title, asked)
	}
}

// TestKeptTurnWithoutName: a turn the model had no usable name for isn't put
// to it at every start, one it couldn't be asked about is; neither is read
// again.
func TestKeptTurnWithoutName(t *testing.T) {
	dir, at := t.TempDir(), time.Unix(1_790_000_000, 0)
	const ask = "user: fix the login page"
	tkWrite(t, dir, "odd", at, ask)
	tkWrite(t, dir, "down", at, ask)
	tkWrite(t, dir, "none", at, "assistant: hello")
	r := tkStart(t, dir)
	for _, pane := range []string{"odd", "down", "none"} {
		answer, fail := "Weather report", error(nil) // of something else
		if pane == "down" {
			answer, fail = "", errors.New("no network")
		}
		want, wantAsked := "fix the login page", true
		if pane == "none" {
			want, wantAsked = "", false
		}
		if title, asked := r.name(pane, answer, fail); title != want || asked != wantAsked {
			t.Errorf("%s: %q, asked %v", pane, title, asked)
		}
	}
	for _, pane := range []string{"odd", "down", "none"} {
		tkWrite(t, dir, pane, at, strings.Replace(ask, "login", "sound", 1))
	}
	// "none" had another size: write it back so that only its words differ.
	tkWrite(t, dir, "none", at, "assistant: howdy")
	r = r.restart(dir)
	if title, asked := r.name("odd", "Login page fix", nil); title != "fix the login page" || asked {
		t.Errorf("odd again: %q, asked %v", title, asked)
	}
	if title, asked := r.name("none", "", nil); title != "" || asked {
		t.Errorf("none again: %q, asked %v", title, asked)
	}
	if title, asked := r.name("down", "Login page fix", nil); title != "Login page fix" || !asked || r.asked[0] != "User: fix the login page" {
		t.Errorf("down again: %q, asked %v %q", title, asked, r.asked)
	}
	// A week on, the model may do better.
	r = r.restart(dir)
	r.keep.now = func() time.Time { return time.Now().Add(unnamedDays * 24 * time.Hour) }
	if title, asked := r.name("odd", "Login page fix", nil); title != "Login page fix" || !asked {
		t.Errorf("odd a week on: %q, asked %v", title, asked)
	}
}

// TestKeptTurnsLetGo: those of chats gone a month are dropped; a file of
// other rules, or that isn't one, is as none.
func TestKeptTurnsLetGo(t *testing.T) {
	dir, at := t.TempDir(), time.Unix(1_790_000_000, 0)
	for _, pane := range []string{"a", "b"} {
		tkWrite(t, dir, pane, at, "user: fix the login page")
	}
	r := tkStart(t, dir)
	r.name("a", "Login page fix", nil)
	r.name("b", "Login page fix", nil)
	r = r.restart(dir)
	r.keep.now = func() time.Time { return time.Now().Add((keepTurnDays + 1) * 24 * time.Hour) }
	r.name("a", "", nil)
	r = r.restart(dir)
	if len(r.keep.turns) != 1 || r.keep.turns[filepath.Join(dir, "a.jsonl")] == nil {
		t.Errorf("kept %v, want a's alone", r.keep.turns)
	}
	file := filepath.Join(dir, "latest-turns.json")
	data, _ := os.ReadFile(file)
	for _, bad := range []string{"", "{", `[]`, `{"rules":1,"turns":{"x":null}}`, strings.Replace(string(data), fmt.Sprintf(`"rules":%d`, turnRules), `"rules":999`, 1)} {
		os.WriteFile(file, []byte(bad), 0o600)
		if k := NewTurnKeep(file, nil); len(k.turns) != 0 {
			t.Errorf("%.30q: kept %v", bad, k.turns)
		}
	}
}

// TestTurnSourceOf: only a transcript that is one local file is kept.
func TestTurnSourceOf(t *testing.T) {
	dir := t.TempDir()
	tkWrite(t, dir, "a", time.Unix(1_790_000_000, 0), "user: hi")
	file := filepath.Join(dir, "a.jsonl")
	for _, c := range []struct {
		t    TurnTailReader
		want bool
	}{
		{&herdrtranscript.Transcript{Path: file}, true},
		{&herdrtranscript.Transcript{Path: file, Format: herdrtranscript.Claude}, true},
		{&herdrtranscript.Transcript{Path: file, Format: herdrtranscript.Pi}, true},
		{&herdrtranscript.Transcript{Path: file, Format: herdrtranscript.Codex}, true},
		{&herdrtranscript.Transcript{Path: file, Format: herdrtranscript.Agy}, false},
		{&herdrtranscript.Transcript{Path: file, Format: herdrtranscript.OpenCode}, false},
		{&herdrtranscript.Transcript{Path: file, Format: herdrtranscript.Grok}, false},
		{&herdrtranscript.Transcript{Path: file, Sidechain: true}, false},
		{&herdrtranscript.Transcript{Path: dir}, false},
		{&herdrtranscript.Transcript{Path: file + "x"}, false},
		{&herdrtranscript.Transcript{}, false},
		{(*herdrtranscript.Transcript)(nil), false},
		{&ttReader{}, false},
		{nil, false},
	} {
		if _, ok := turnSourceOf(c.t); ok != c.want {
			t.Errorf("%+v: %v", c.t, ok)
		}
	}
}

// TestTurnRulesVersion: a turn is kept across updates of Alma, so a rule of
// how it is told changed without raising turnRules would leave the chats at
// rest with what the old rule told. When this fails: raise turnRules if the
// same transcript may now give another turn, then put the new sum here.
func TestTurnRulesVersion(t *testing.T) {
	const wantRules, wantSum = 1, "e92ac3fe1c9a926f"
	funcs := map[string]bool{}
	for _, n := range []string{"ReadLatestTurn", "ReadLatestTurnPages", "tailAsk", "turnAsked", "headTurn", "replyTurn", "turnText", "clipUTF16", "hasText", "isAsk", "isSubstantiveAsk", "IsAlmaNote", "IsFollowUpAsk", "isFollowUpClause", "splitClauses", "StripUploadPaths", "AskTitle"} {
		funcs[n] = true
	}
	// The patterns and limits they go by, but not those of a title.
	values := map[string]bool{}
	for _, n := range []string{"turnUserChars", "turnReplyChars", "latestTurnFirstWant", "latestTurnStepWant", "latestTurnMaxPages", "askTitleChars", "almaLeadNote",
		"uploadMediaExt", "uploadSeg", "followUpMaxRunes", "clauseMaxRunes", "uploadHint", "uploadPathDQ", "uploadPathSQ", "uploadPathTok", "uploadPathLead", "uploadToken", "imagePlaceholder",
		"bareCommandLine", "horizSpaces", "clauseSplit", "edgeTrim", "followUpEn", "zhPre", "zhVerb", "zhSuf", "followUpZhAction", "followUpZhAck", "followUpJa", "askMarks", "pastePlaceholder", "bareCommand"} {
		values[n] = true
	}
	fset := token.NewFileSet()
	f, err := goparser.ParseFile(fset, "turntitle.go", nil, 0) // no comments
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ValueSpec:
			if values[n.Names[0].Name] {
				delete(values, n.Names[0].Name)
				printer.Fprint(h, fset, n)
			}
		case *ast.FuncDecl:
			if n.Recv == nil && funcs[n.Name.Name] {
				delete(funcs, n.Name.Name)
				printer.Fprint(h, fset, n)
			}
		}
		return true
	})
	if len(funcs)+len(values) > 0 {
		t.Fatalf("turntitle.go has no %v %v", funcs, values)
	}
	if sum := hex.EncodeToString(h.Sum(nil))[:16]; turnRules != wantRules || sum != wantSum {
		t.Errorf("turnRules %d with rules %s; the test knows %d with %s", turnRules, sum, wantRules, wantSum)
	}
}
