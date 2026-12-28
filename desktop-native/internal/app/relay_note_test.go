package app

import (
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// As the server writes them (server-go/internal/lead reportText,
// internal/legion tell and the brief).
const (
	relayOne   = "<lead-report> A thread of yours stopped.\n\n#1 \"小明：接口核对\" (Claude Code) finished.\nIts last reply:\n两个接口都对上了，**12 个用例全部通过**。\n\n- `go test ./api` 通过\n- 没有动数据库\nPR #7 open, CI passed (https://github.com/me/app/pull/7).\n\nNo other thread is working.\nDecide what comes next. A thread that says it is done without saying what it ran and what that showed goes back (`alma lead send #n`). </lead-report>"
	relayTwo   = "<lead-report> 2 threads of yours stopped.\n\n#1 \"Bolt: the battle panel (desktop)\" (Codex on my.local) needs the user (a permission prompt or a question).\nIts last reply:\nThe panel is drawn.\nIt asks the user:\nMay I delete the old one?\n\n#2 \"Cleo: \"quoted\" title\" (Alma) stopped with an error.\n\n1 other thread is still working.\nDecide what comes next. </lead-report>"
	relayTell  = "<legion-op id=\"op_1\">\nBolt failed. Standing orders say halt: tell no member anything new.\n</legion-op>\n\n<legion-op id=\"op_1\">\nThe user lifted the pause: carry on.\n</legion-op>"
	relayBrief = "<legion-op id=\"op_1\">\nYou command the squad \"First Squad\" (formation: line) in /Users/me/app.\n\nTask: tidy the API\n</legion-op>"
)

func TestRelayNoteParses(t *testing.T) {
	n := relayNoteOf(relayOne)
	if n == nil || len(n.threads) != 1 {
		t.Fatalf("one thread: %+v", n)
	}
	th := n.threads[0]
	if th.n != "1" || th.title != "小明：接口核对" || th.state != "done" {
		t.Errorf("thread: %+v", th)
	}
	if !strings.HasPrefix(th.body, "两个接口都对上了") || !strings.HasSuffix(th.body, "\n\nPR #7 open, CI passed (https://github.com/me/app/pull/7).") {
		t.Errorf("body: %q", th.body)
	}
	if got := n.title(); got != "小明：接口核对 · Done" {
		t.Errorf("title %q", got)
	}

	n = relayNoteOf("\n" + relayTwo + "\n")
	if n == nil || len(n.threads) != 2 {
		t.Fatalf("two threads: %+v", n)
	}
	if th := n.threads[0]; th.title != "Bolt: the battle panel (desktop)" || th.state != "needs_you" || th.body != "The panel is drawn.\n\nMay I delete the old one?" {
		t.Errorf("first: %+v", th)
	}
	if th := n.threads[1]; th.state != "error" || th.body != "" {
		t.Errorf("second: %+v", th)
	}
	if got := n.title(); got != "2 threads reported" {
		t.Errorf("title %q", got)
	}

	n = relayNoteOf(relayTell)
	if n == nil || !n.op || n.brief || !strings.HasSuffix(n.body, "carry on.") || strings.Contains(n.body, "legion-op") {
		t.Errorf("two op messages sent together: %+v", n)
	}
	if n = relayNoteOf(relayBrief); n == nil || !n.brief {
		t.Errorf("the brief: %+v", n)
	}
	// A wording not known yet keeps every word.
	if n = relayNoteOf("<lead-report> Something new.\nMore. </lead-report>"); n == nil || n.body != "Something new.\nMore." || n.title() != "Thread report" {
		t.Errorf("another wording: %+v", n)
	}
	// Words of the user's own stay theirs.
	for _, s := range []string{
		"plain", "",
		"why did I get this? " + relayOne,
		relayOne + "\nwhat is this",
		relayTell + "\nand go on",
		"<legion-op id=\"op_1\">\nnever closed",
	} {
		if relayNoteOf(s) != nil {
			t.Errorf("%q is taken for a note", s)
		}
	}
}

// The rail lists a message by its first 400 characters: a note cut short
// there still goes by its title.
func TestRelayNoteCutShort(t *testing.T) {
	cut := func(s string) string { return string([]rune(s)[:120]) }
	long := strings.Repeat("words ", 40)
	for in, want := range map[string]string{
		cut(relayOne): "小明：接口核对 · Done",
		cut(relayTwo): "2 threads reported",
		"<legion-op id=\"op_1\">\nBolt failed. " + long:                           "Operation update",
		"<legion-op id=\"op_1\">\nYou command the squad \"First Squad\" " + long:  "Operation brief",
		"<lead-report> A thread of yours stopped.\n\n#1 \"A title cut in the mid": "Thread report",
		"why <lead-report>?":           "why <lead-report>?",
		"<lead-report> is a tag I saw": "<lead-report> is a tag I saw",
		relayOne + "\nwhat is this":    relayOne + "\nwhat is this",
		relayTell + "\nand go on":      relayTell + "\nand go on",
	} {
		if got := relayShown(in); got != want {
			t.Errorf("%.60q: %q, want %q", in, got, want)
		}
	}
}

// A report is a pill in an Alma lead's chat, not the user's bubble; a
// click shows what the thread said, without the words meant for the lead.
func TestRelayNoteInAlmaChat(t *testing.T) {
	dir := os.Getenv("ALMA_SHOTS")
	for _, mode := range []string{"light", "dark"} {
		a, ts := liveApp()
		ts.data.Messages = []api.Message{
			mustMsg("u0", "user", "把接口核对和面板分给两个人做。", 0),
			mustMsg("a0", "assistant", "已经分下去了，等他们回报。", 1),
			ctWithMeta(mustMsg("n0", "user", relayOne, 2), map[string]any{"source": "lead-report", "automated": true, "leadReport": true}),
			mustMsg("a1", "assistant", "接口这边完成了，我接着等面板。", 3),
			mustMsg("n1", "user", relayTwo, 4),
			mustMsg("a2", "assistant", "面板想删掉旧的，请你定一下。", 5),
			mustMsg("n2", "user", relayTell, 6),
			mustMsg("a3", "assistant", "收到，继续。", 7),
		}
		a.settingsTree = map[string]any{"general": map[string]any{"theme": mode}}
		a.themeSetting = mode
		tt := ui.NewTester(a.View, 1100, 820)
		tt.SetScale(2)
		tt.SetDark(mode == "dark")
		ctFrames(tt, 20)
		for _, s := range []string{"小明：接口核对 · Done", "2 threads reported", "Operation update"} {
			if len(tt.FindAll(s)) == 0 {
				t.Fatalf("%s: no %q pill: %q", mode, s, tt.Texts())
			}
		}
		for _, s := range []string{"lead-report", "legion-op", "Decide what comes next", "Its last reply", "两个接口都对上了"} {
			if tt.HasText(s) {
				t.Fatalf("%s: a closed note shows %q: %q", mode, s, tt.Texts())
			}
		}
		relayShot(t, tt, dir, "relay-alma-"+mode+".png")
		if err := tt.Click("小明：接口核对 · Done"); err != nil {
			t.Fatal(err)
		}
		ctFrames(tt, 30)
		if !tt.HasText("两个接口都对上了") || tt.HasText("Decide what comes next") || tt.HasText("Its last reply") {
			t.Fatalf("%s: open: %q", mode, tt.Texts())
		}
		if err := tt.Click("2 threads reported"); err != nil {
			t.Fatal(err)
		}
		ctFrames(tt, 30)
		if !tt.HasText("May I delete the old one?") || !tt.HasText("Needs you") {
			t.Fatalf("%s: both threads: %q", mode, tt.Texts())
		}
		relayShot(t, tt, dir, "relay-alma-"+mode+"-open.png")
	}
}

func relayShot(t *testing.T, tt *ui.Tester, dir, name string) {
	t.Helper()
	if dir == "" {
		return
	}
	var b bytes.Buffer
	if err := png.Encode(&b, tt.Image()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The same in a coding agent's chat: its transcript has the report as a
// message of the user's.
func TestRelayNoteInAgentChat(t *testing.T) {
	at := func(n int) string {
		return time.Date(2026, 12, 26, 10, n, 0, 0, time.UTC).Format(time.RFC3339)
	}
	items := []map[string]any{
		{"id": "u1", "kind": "user", "text": "Split this between two threads.", "time": at(0)},
		{"id": "a1", "kind": "assistant", "text": "Both are at work.", "time": at(1)},
		{"id": "u2", "kind": "user", "text": relayTwo, "time": at(5)},
		{"id": "a2", "kind": "assistant", "text": "One of them has a question for you.", "time": at(6)},
		{"id": "u3", "kind": "user", "text": relayBrief, "time": at(8)},
		{"id": "a3", "kind": "assistant", "text": "Understood.", "time": at(9)},
	}
	h := newHdcLoadEarlierHarness(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"session_id": "s1",
			"page": map[string]any{"start": 0, "end": len(items), "items": items}})
	}, 900, 760)
	h.until(t, "the chat", func() bool { return h.tt.HasText("Understood.") })
	for _, s := range []string{"2 threads reported", "Operation brief"} {
		if !h.tt.HasText(s) {
			t.Fatalf("no %q pill: %q", s, h.tt.Texts())
		}
	}
	for _, s := range []string{"lead-report", "legion-op", "Decide what comes next", "You command the squad"} {
		if h.tt.HasText(s) {
			t.Fatalf("a closed note shows %q: %q", s, h.tt.Texts())
		}
	}
	if err := h.tt.Click("2 threads reported"); err != nil {
		t.Fatal(err)
	}
	h.until(t, "the card", func() bool { return h.tt.HasText("May I delete the old one?") })
	for range 20 {
		h.tt.Advance(16 * time.Millisecond)
		h.tt.Frame()
	}
	relayShot(t, h.tt, os.Getenv("ALMA_SHOTS"), "relay-agent.png")
	it := herdr.ChatItem{ID: "u2", Kind: herdr.KindUser, Text: relayTwo}
	if s := hdcFindText(&it); s != "" {
		t.Errorf("search looks inside a folded note: %q", s)
	}
}
