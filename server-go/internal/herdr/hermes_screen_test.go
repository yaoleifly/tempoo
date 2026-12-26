package herdr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func hermesShot(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "hermes-screens", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Screens of Hermes Agent as hc gives them, 200 and 48 columns wide.
func TestHermesScreen(t *testing.T) {
	for name, want := range map[string]string{
		"idle": "idle", "working": "working", "approval": "blocked",
		"narrow-idle": "idle", "narrow-working": "working", "narrow-approval": "blocked",
	} {
		if got := HermesScreen(hermesShot(t, name)); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	// The other marks its box begins with, and other skins' prompts.
	for _, shot := range []string{"approval", "narrow-approval"} {
		screen := hermesShot(t, shot)
		at := strings.LastIndex(screen, "⚠")
		for mark, want := range map[string]string{
			"?": "ask", "✎": "ask", "🔐": "ask", "🔑": "ask", "⚙": "ask", "⠹": "working", "☤": "working",
			"●": "", "◉": "", "🎤": "idle", "❯": "idle", "coder ❯": "idle", "→": "idle",
		} {
			if got := HermesScreen(screen[:at] + mark + screen[at+len("⚠"):]); got != want {
				t.Errorf("%s with %s: %q, want %q", shot, mark, got, want)
			}
		}
	}
	// No box: a shell, Hermes starting, and the lines of the conversation.
	said := "────────────────────────────────────────\n● ⚠ look out\n────────────────────────────────────────\n\n╭─ ☤ Hermes ───╮\nHello\n"
	for _, screen := range []string{"", "~/app $ hermes\n", said, "────────────────────────────────────────\n⚠ Careful with this one.\n"} {
		if got := HermesScreen(screen); got != "" {
			t.Errorf("%q: %q, want none", screen, got)
		}
	}
	// What is typed in the box is not its mark, nor is a line of the answer.
	if got := HermesScreen(strings.Replace(hermesShot(t, "idle"), "❯ ", "❯ ⚠ ☤ ", 1)); got != "idle" {
		t.Errorf("typed marks: %q", got)
	}
}

// Hermes tells hc nothing: its state came out as idle while it answered and
// while it waited for a command to be allowed (X: @0x0000001b).
func TestHermesStateFromItsScreen(t *testing.T) {
	clock := 1_000_000.0
	now := func() float64 { return clock }
	cc := NewCoreClaude(CoreClaudeDeps{Home: t.TempDir(), Now: now})
	reads := 0
	s := NewCoreStatus(CoreStatusDeps{Home: cc.Deps.Home, Claude: cc, Now: now, ReadScreen: func(string) { reads++ }})
	look := func() *jsonx.Object {
		term, err := jsonx.Parse([]byte(`{"address":"t1","state":"live","cwd":"/work","status":null,"foreground":{"pid":7,"name":"hermes","argv":["hermes"],"cwd":"/work"}}`))
		if err != nil {
			t.Fatal(err)
		}
		o := term.(*jsonx.Object)
		s.InferStatus([]*jsonx.Object{o})
		return o
	}
	step := func(shot, state, kind string) float64 {
		t.Helper()
		clock += 2_500
		before := reads
		look()
		if reads != before+1 {
			t.Fatalf("%s: the screen was not read", shot)
		}
		s.ScreenRead("t1", shot)
		o := look()
		st := objOf(o.Val("status"))
		got, _ := strAt(st, "state")
		gotKind, _ := strAt(st, "kind")
		if got != state || gotKind != kind {
			t.Fatalf("%q %q, want %q %q", got, gotKind, state, kind)
		}
		ms, _ := numAt(o, "status_ms")
		return ms
	}
	if o := look(); o.Val("status") != nil {
		t.Fatalf("a state before the screen was read: %v", o.Val("status"))
	}
	idle, working, approval := hermesShot(t, "idle"), hermesShot(t, "working"), hermesShot(t, "approval")
	at := strings.LastIndex(approval, "⚠")
	question := approval[:at] + "?" + approval[at+len("⚠"):]

	step(idle, "idle", "")
	began := step(working, "working", "")
	if again := step(working, "working", ""); again != began {
		t.Fatalf("still working, since %v and then %v", began, again)
	}
	step(approval, "blocked", "")
	// A screen with no box to read leaves it as it was.
	step("drawing…", "blocked", "")
	step(question, "blocked", "ask")
	step(working, "working", "")
	ended := step(idle, "done", "")
	if again := step(idle, "done", ""); again != ended {
		t.Fatalf("done since %v and then %v", ended, again)
	}

	// Hermes left the terminal: what it did there goes with it.
	s.InferStatus(nil)
	if len(s.hermes)+len(s.turns)+len(s.screenOf) != 0 {
		t.Fatalf("left behind: %v %v %v", s.hermes, s.turns, s.screenOf)
	}
}
