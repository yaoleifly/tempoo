//go:build e2e

package app

// The Outputs panel beside a herdr chat: the files the conversation wrote,
// newest first, a preview of the one picked, attaching it to the composer;
// and, when it started subagents, a picker beside the heading for a
// subagent's own outputs, never a second row of tabs.

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func outPanelFixture(fx *hdcFixture) { outPanelFixtureN(fx, 2) }

// outPanelFixtureN is the chat with its first n subagents.
func outPanelFixtureN(fx *hdcFixture, n int) {
	now := time.Now().UTC()
	ts := func(min int) string { return now.Add(time.Duration(min-30) * time.Minute).Format(time.RFC3339) }
	write := func(id, path, content string, min int) map[string]any {
		return map[string]any{"id": id, "kind": "tool", "time": ts(min), "tool": map[string]any{
			"id": id, "name": "Write", "summary": path, "done": true, "result": "ok",
			"input": map[string]any{"file_path": path, "content": content}}}
	}
	agent := func(id, desc, kind string, min int, done bool) map[string]any {
		return map[string]any{"id": id, "kind": "tool", "time": ts(min), "tool": map[string]any{
			"id": id, "name": "Agent", "summary": desc, "done": done,
			"input": map[string]any{"description": desc, "subagent_type": kind, "prompt": "…"}}}
	}
	items := []any{
		map[string]any{"id": "u1", "kind": "user", "text": "Research the launch and write it up.", "time": ts(0)},
	}
	for i, g := range []map[string]any{
		agent("g1", "Survey competitor pricing", "general-purpose", 1, true),
		agent("g2", "Collect launch metrics", "Explore", 2, false),
	} {
		if i < n {
			items = append(items, g)
		}
	}
	items = append(items,
		write("w1", "/Users/me/alma/docs/launch-notes.md", "# Launch notes\n\n- Pricing: three tiers\n- Metrics: weekly actives up 18%\n- Risks: onboarding drop-off\n", 3),
		// A reply links a file a command made, one written above under
		// another name, and one in a Markdown link.
		map[string]any{"id": "a0", "kind": "assistant", "time": ts(4), "text": "Packed it into `/Users/me/alma/docs/dist/app-1.0.zip`; the copy is in [the listing](docs/store/listing.md), next to `docs/launch-notes.md`.\n\n```\ndocs/ignored.md\n```"},
		write("w2", "/Users/me/alma/docs/report/index.html", "<!doctype html>\n<title>Launch report</title>\n<h1>Launch report</h1>\n", 5),
		map[string]any{"id": "t3", "kind": "tool", "time": ts(8), "tool": map[string]any{
			"id": "t3", "name": "Edit", "summary": "launch-notes.md", "done": true, "result": "ok",
			"input": map[string]any{"file_path": "/Users/me/alma/docs/launch-notes.md", "old_string": "- Risks: onboarding drop-off", "new_string": "- Risks: onboarding drop-off\n- Next: a follow-up survey"}}},
		map[string]any{"id": "a1", "kind": "assistant", "text": "Wrote the notes and a one-page report.", "time": ts(9)},
	)
	var chat map[string]any
	json.Unmarshal(fx.Chats["p2"], &chat)
	chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
	fx.Chats["p2"], _ = json.Marshal(chat)
}

func TestE2EOutPanel(t *testing.T) {
	for _, dark := range []bool{false, true} {
		scheme := "light"
		if dark {
			scheme = "dark"
		}
		t.Run(scheme, func(t *testing.T) {
			old, oldOpen := hdcIsFile, edOpenAt
			hdcIsFile = func(p string) bool { return strings.HasPrefix(p, "/Users/me/alma/docs/") }
			var opened []string
			edOpenAt = func(id, path string, line, col int) error {
				opened = append(opened, path)
				return nil
			}
			hdcE2EFixture, hdcE2EDock = outPanelFixture, true
			sub := []any{map[string]any{"id": "s1", "kind": "tool", "time": time.Now().UTC().Format(time.RFC3339), "tool": map[string]any{
				"id": "s1", "name": "Write", "summary": "metrics.csv", "done": true, "result": "ok",
				"input": map[string]any{"file_path": "/Users/me/alma/docs/metrics.csv", "content": "week,actives\n47,1204\n48,1421\n"}}}}
			hdcFakeSubagent = map[string]any{"page": map[string]any{"items": sub, "start": 0, "end": len(sub)}, "agent": map[string]any{"type": "Explore", "finished": false}}
			t.Cleanup(func() {
				hdcIsFile, edOpenAt, hdcE2EFixture, hdcE2EDock, hdcFakeSubagent = old, oldOpen, nil, false, nil
			})
			e := hdcE2ESetup(t, dark)
			tt := e.tt
			e.cur = "p2"
			tt.Frame()
			// Outputs is a tab of the chat's dock, as Alma Chat's: the
			// header's own Outputs and subtasks panel is gone. The fixture's
			// folder is not on this computer, so the dock has no workspace:
			// Outputs needs none.
			e.until(t, "the dock", func() bool { return e.a.artS().hd && e.a.artOwner() == "hd:local:p2" })
			e.a.artSetTab(artTabOutputs)
			e.a.artSetOpen(true)
			tt.Frame()
			e.idle(800 * time.Millisecond) // the dock slides open; its content shows once it is there
			e.until(t, "outputs panel", func() bool { return tt.HasText("index.html") })
			outNoNestedTabs(t, e)
			// Newest first: the Edit moved launch-notes.md up.
			for _, s := range []string{"launch-notes.md", "docs/report", "Today", "+6", "app-1.0.zip", "listing.md", "docs/store"} {
				if !tt.HasText(s) {
					t.Errorf("no %q in the panel: %s", s, strings.Join(tt.Texts(), " | "))
				}
			}
			// The panel is the right column: the chat's own text (the code
			// block, the reply's links) is to its left.
			px := e.find(t, "Today").X - 40
			// Each file's type is its icon (fileicon), not its extension
			// spelled out on a tinted square. (The chat's file card under the
			// reply names its kind, "Archive · ZIP"; that is left of px.)
			for _, s := range []string{"MD", "HTML", "ZIP"} {
				for _, r := range tt.FindAll(s) {
					if r.X >= px {
						t.Errorf("a %q badge where the file type's icon goes", s)
					}
				}
			}
			var inPanel []string
			for _, s := range []string{"ignored.md", "launch-notes.md"} {
				for _, r := range tt.FindAll(s) {
					if r.X >= px {
						inPanel = append(inPanel, s)
					}
				}
			}
			if slices.Contains(inPanel, "ignored.md") || len(inPanel) > 3 {
				t.Errorf("a path in a code block, or a file twice under two names: %s", strings.Join(tt.Texts(), " | "))
			}
			e.idle(600 * time.Millisecond)
			shot(t, tt, "out-files-"+scheme)
			// A row's actions come with the pointer: Attach gives that file.
			if outInPanel(e, px, "Attach") {
				t.Error("a row's actions show without the pointer over it")
			}
			outHover(e, "index.html")
			r := outPickerAt(t, e, px, "Attach")
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			e.idle(300 * time.Millisecond)
			hs := e.a.hdcSt()
			if d := hs.draft(hs.key); d.text != "@docs/report/index.html " {
				t.Errorf("draft %q focus %v; want the file attached", d.text, d.focus)
			}
			r = e.find(t, "Open in editor")
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			e.idle(200 * time.Millisecond)
			if len(opened) != 1 || opened[0] != "/Users/me/alma/docs/report/index.html" {
				t.Errorf("opened %v", opened)
			}
			outHover(e, "index.html")
			shot(t, tt, "out-hover-"+scheme)
			// None of the files is on this computer anymore, as when an agent
			// removed its worktree: a click shows what the chat wrote, the
			// edit made to it included.
			r = outPickerAt(t, e, px, "launch-notes.md")
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			e.idle(600 * time.Millisecond)
			for _, s := range []string{"This file isn't there anymore. Below is what this chat wrote.", "Next: a follow-up survey", "Launch notes"} {
				if !strings.Contains(strings.Join(tt.Texts(), "\n"), s) {
					t.Errorf("no %q for a file that is gone: %s", s, strings.Join(tt.Texts(), " | "))
				}
			}
			shot(t, tt, "out-gone-"+scheme)
			r = outPickerAt(t, e, px, "Back")
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			e.idle(300 * time.Millisecond)
			// Two subagents: the picker beside the heading, the chat's own
			// outputs first; picking one shows what that subagent wrote, in
			// the same place, and Main brings the chat's back.
			pick := outPickerAt(t, e, px, "Main")
			tt.ClickAt(pick.X+pick.W/2, pick.Y+pick.H/2)
			e.idle(400 * time.Millisecond)
			for _, s := range []string{"Subagents", "Survey competitor pricing", "Collect launch metrics"} {
				if !tt.HasText(s) {
					t.Errorf("no %q in the picker's menu: %s", s, strings.Join(tt.Texts(), " | "))
				}
			}
			shot(t, tt, "out-picker-menu-"+scheme)
			r = outPickerAt(t, e, px, "Collect launch metrics")
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			e.until(t, "the subagent's outputs", func() bool { return outInPanel(e, px, "metrics.csv") })
			if outInPanel(e, px, "launch-notes.md") || outInPanel(e, px, "Main") {
				t.Errorf("the chat's own outputs still shown beside the subagent's: %s", strings.Join(tt.Texts(), " | "))
			}
			outNoNestedTabs(t, e)
			e.idle(600 * time.Millisecond)
			shot(t, tt, "out-sub-picked-"+scheme)
			r = outPickerAt(t, e, px, "Collect launch metrics")
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			e.idle(400 * time.Millisecond)
			r = outPickerAt(t, e, px, "Main")
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			e.until(t, "the chat's own outputs again", func() bool { return outInPanel(e, px, "launch-notes.md") })
		})
	}
}

// outHover puts the pointer over the panel's row of a file: the chat's own
// Changed files card lists it too, the panel's is the last.
func outHover(e *hdcE2E, name string) {
	if all := e.tt.FindAll(name); len(all) > 0 {
		r := all[len(all)-1]
		e.tt.Move(r.X+r.W/2, r.Y+r.H/2)
		e.idle(300 * time.Millisecond)
	}
}

// outInPanel: s is drawn right of x, in the dock.
func outInPanel(e *hdcE2E, x float32, s string) bool {
	for _, r := range e.tt.FindAll(s) {
		if r.X >= x {
			return true
		}
	}
	return false
}

// outPickerAt is the last s right of x: the picker or its menu's row.
func outPickerAt(t *testing.T, e *hdcE2E, x float32, s string) ui.Rect {
	t.Helper()
	var got ui.Rect
	ok := false
	for _, r := range e.tt.FindAll(s) {
		if r.X >= x {
			got, ok = r, true
		}
	}
	if !ok {
		t.Fatalf("no %q in the dock: %s", s, strings.Join(e.tt.Texts(), " | "))
	}
	return got
}

// outNoNestedTabs: the Outputs tab holds no second row of tabs, no
// "Subtasks" and no "Outputs N" segment.
func outNoNestedTabs(t *testing.T, e *hdcE2E) {
	t.Helper()
	for _, s := range e.tt.Texts() {
		if strings.HasPrefix(s, "Subtasks") || strings.HasPrefix(s, "Outputs ") {
			t.Errorf("a nested tab %q in the Outputs tab: %s", s, strings.Join(e.tt.Texts(), " | "))
		}
	}
}

// The picker is there only when there is a choice: none with no subagent,
// one with a single subagent; the heading is Outputs either way.
func TestE2EOutPanelStates(t *testing.T) {
	for _, n := range []int{0, 1} {
		for _, dark := range []bool{false, true} {
			scheme := "light"
			if dark {
				scheme = "dark"
			}
			t.Run(strconv.Itoa(n)+"-"+scheme, func(t *testing.T) {
				old := hdcIsFile
				hdcIsFile = func(p string) bool { return strings.HasPrefix(p, "/Users/me/alma/docs/") }
				hdcE2EFixture, hdcE2EDock = func(fx *hdcFixture) { outPanelFixtureN(fx, n) }, true
				t.Cleanup(func() { hdcIsFile, hdcE2EFixture, hdcE2EDock = old, nil, false })
				e := hdcE2ESetup(t, dark)
				tt := e.tt
				e.cur = "p2"
				tt.Frame()
				e.until(t, "the dock", func() bool { return e.a.artS().hd && e.a.artOwner() == "hd:local:p2" })
				e.a.artSetTab(artTabOutputs)
				e.a.artSetOpen(true)
				tt.Frame()
				e.idle(800 * time.Millisecond)
				e.until(t, "outputs panel", func() bool { return tt.HasText("index.html") })
				px := e.find(t, "Today").X - 40
				outNoNestedTabs(t, e)
				if got := outInPanel(e, px, "Main"); got != (n > 0) {
					t.Errorf("%d subagents: picker shown %v: %s", n, got, strings.Join(tt.Texts(), " | "))
				}
				e.idle(600 * time.Millisecond)
				shot(t, tt, "out-state"+strconv.Itoa(n)+"-"+scheme)
			})
		}
	}
}
