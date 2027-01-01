//go:build e2e

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// The origin catch-up 23312a0f..2d30b65a (n3a), against the o5 server:
// emoji reactions (9954ba5b), Telegram-style replies (95ca25c0,
// f3d16436) and herdr chat cards (43f548c6).

// n3aInject adds a row through the test route and returns its id.
func n3aInject(t *testing.T, base, thread, role string, parts []any) string {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"role": role, "parts": parts})
	resp, err := http.Post(base+"/api/threads/"+thread+"/inject-test-message", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		MessageID string `json:"messageId"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.MessageID == "" {
		t.Fatalf("inject: %v %d", err, resp.StatusCode)
	}
	return out.MessageID
}

func n3aText(s string) []any { return []any{map[string]any{"type": "text", "text": s}} }

// n3aServerMsg is the stored row, from GET /api/threads/:id.
func n3aServerMsg(t *testing.T, h *n2Harness, id string) *api.Message {
	t.Helper()
	th, err := h.c.Thread(context.Background(), h.main)
	if err != nil {
		t.Fatal(err)
	}
	for i := range th.Messages {
		if th.Messages[i].ID == id {
			return &th.Messages[i]
		}
	}
	t.Fatalf("no message %s on the server", id)
	return nil
}

func n3aServerEmojis(t *testing.T, h *n2Harness, id string) []string {
	var out []string
	for _, r := range n3aServerReactions(n3aServerMsg(t, h, id)) {
		out = append(out, r.Emoji)
	}
	return out
}

// n3aSetMeta writes metadata.<key> on a stored row (the server keeps no
// route for it but the personal agent's).
func n3aSetMeta(t *testing.T, h *n2Harness, id, key string, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	q := fmt.Sprintf(`UPDATE chat_messages SET metadata = json_set(COALESCE(metadata,'{}'), '$.%s', json('%s')) WHERE id = '%s';`,
		key, strings.ReplaceAll(string(b), "'", "''"), id)
	if out, err := exec.Command("sqlite3", "-cmd", ".timeout 5000", cvCrewTestDB(t, h.base), q).CombinedOutput(); err != nil {
		t.Fatalf("seed: %v\n%s", err, out)
	}
}

// n3aOpen opens the main thread once its last text shows.
func n3aOpen(h *n2Harness, last string) {
	h.until("connect", 20*time.Second, func() bool { return h.a.connected })
	h.a.openThread(h.main)
	h.until("thread", 20*time.Second, func() bool { return h.mt.HasText(last) })
	// The tool-model notice sits over the composer's corner.
	if h.mt.HasText("Tool model not configured") {
		_ = h.mt.Click("Dismiss")
		h.until("notice gone", 3*time.Second, func() bool { return !h.mt.HasText("Tool model not configured") })
	}
	h.settle(500 * time.Millisecond)
}

// n3aWidest is the widest element showing s: a question card's "React"
// option rather than the toolbar's React button (9954ba5b) above it.
func n3aWidest(tt *ui.Tester, s string) (float32, float32) {
	var best ui.Rect
	for _, r := range tt.FindAll(s) {
		if r.W > best.W {
			best = r
		}
	}
	return d6Center(best)
}

func n3aFind(t *testing.T, tt *ui.Tester, s string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(s)
	if !ok {
		t.Fatalf("no %q; texts %q", s, tt.Texts())
	}
	return r
}

// TestE2EN3aReactions: the hover toolbar's React picker adds a reaction
// that the server stores; the chip removes it; a reaction set by another
// client (the API) arrives live on the user's bubble.
func TestE2EN3aReactions(t *testing.T) {
	h := n2Setup(t)
	defer h.a.Close()
	u := n3aInject(t, h.base, h.main, "user", n3aText("Plan the trip to Kyoto"))
	as := n3aInject(t, h.base, h.main, "assistant", n3aText("Option A is faster. Option B is cheaper."))
	mt := h.mt
	n3aOpen(h, "Option A is faster. Option B is cheaper.")

	hoverReply := func() {
		r := n3aFind(t, mt, "Option A is faster. Option B is cheaper.")
		mt.Move(r.X+10, r.Y+r.H/2)
		h.settle(300 * time.Millisecond)
	}
	hoverReply()
	// The assistant's toolbar has React; the user's (not hovered) does not show.
	reacts := d6Uniq(mt, "React")
	if len(reacts) == 0 {
		t.Fatalf("no React button; texts %q", mt.Texts())
	}
	rb := reacts[len(reacts)-1]
	mt.Move(d6Center(rb))
	h.settle(400 * time.Millisecond)
	h.shotBoth(mt, "n3a-react-tooltip", func() { mt.Move(d6Center(rb)) })
	mt.ClickAt(d6Center(rb))
	h.until("picker", 3*time.Second, func() bool { return mt.HasText("React with 🎉") && h.a.n3aPickerOpen(as) })
	h.settle(300 * time.Millisecond)
	// The toolbar stays while the picker is open, pointer away or not.
	mt.Move(1200, 400)
	h.settle(300 * time.Millisecond)
	if !h.a.n3aPickerOpen(as) || !mt.HasText("React with 👍") {
		t.Fatal("the picker closed when the pointer left the row")
	}
	h.shotBoth(mt, "n3a-react-picker", nil)
	for _, e := range []string{"👍", "❤️", "😂", "🎉", "🔥", "👀"} {
		if !mt.HasText("React with " + e) {
			t.Fatalf("picker misses %s", e)
		}
	}
	// Pick 🎉: optimistic chip at once, stored on the server.
	pr := n3aFind(t, mt, "React with 🎉")
	mt.ClickAt(d6Center(pr))
	h.until("chip", 2*time.Second, func() bool { return mt.HasText("Remove 🎉") })
	if h.a.n3aPickerOpen(as) {
		t.Fatal("picking should close the picker")
	}
	h.until("stored 🎉", 5*time.Second, func() bool { return strings.Join(n3aServerEmojis(t, h, as), "") == "🎉" })
	mt.Move(1200, 400)
	h.shotBoth(mt, "n3a-react-chip", nil)

	// A second one through the picker (it shows 🎉 as active: "Remove").
	hoverReply()
	rb = d6Uniq(mt, "React")[len(d6Uniq(mt, "React"))-1]
	mt.ClickAt(d6Center(rb))
	h.until("picker 2", 3*time.Second, func() bool { return mt.HasText("React with 👍") })
	if !mt.HasText("Remove 🎉") {
		t.Fatal("the active emoji should offer removal")
	}
	mt.ClickAt(d6Center(n3aFind(t, mt, "React with 👍")))
	h.until("stored 🎉👍", 5*time.Second, func() bool { return strings.Join(n3aServerEmojis(t, h, as), "") == "🎉👍" })

	// Click the 🎉 chip: removed, here and on the server.
	h.settle(300 * time.Millisecond)
	var chip ui.Rect
	for _, r := range d6Uniq(mt, "Remove 🎉") {
		chip = r
	}
	mt.ClickAt(d6Center(chip))
	h.until("chip gone", 2*time.Second, func() bool { return !mt.HasText("Remove 🎉") })
	h.until("stored 👍", 5*time.Second, func() bool { return strings.Join(n3aServerEmojis(t, h, as), "") == "👍" })

	// Another client reacts to the user's bubble: message_updated brings it.
	d6Req(t, http.MethodPost, h.base+"/api/messages/"+u+"/reactions", map[string]any{"emoji": "❤️", "op": "add"})
	h.until("user chip", 5*time.Second, func() bool { return mt.HasText("Remove ❤️") })
	ur := n3aFind(t, mt, "Plan the trip to Kyoto")
	cr := n3aFind(t, mt, "Remove ❤️")
	if cr.Y < ur.Y+ur.H || cr.X+cr.W < ur.X {
		t.Fatalf("user chip %v should sit under the bubble %v, end-aligned", cr, ur)
	}
	ar := n3aFind(t, mt, "Option A is faster. Option B is cheaper.")
	tr := n3aFind(t, mt, "Remove 👍")
	if tr.Y < ar.Y+ar.H || tr.X > ar.X+40 {
		t.Fatalf("assistant chip %v should sit under the reply %v, start-aligned", tr, ar)
	}
	mt.Move(1200, 400)
	h.shotBoth(mt, "n3a-react-both", nil)

	// The picker closes on Escape.
	hoverReply()
	rb = d6Uniq(mt, "React")[len(d6Uniq(mt, "React"))-1]
	mt.ClickAt(d6Center(rb))
	h.until("picker 3", 3*time.Second, func() bool { return h.a.n3aPickerOpen(as) })
	mt.Key(0, ui.KeyEscape)
	h.until("picker closed", 2*time.Second, func() bool { return !h.a.n3aPickerOpen(as) })
	h.settle(400 * time.Millisecond)
	if mt.HasText("React with 👍") {
		t.Fatal("the picker stays drawn after Escape")
	}
}

// TestE2EN3aReply: right-click a reply opens Reply / Copy; Reply puts the
// strip over the composer and the caret in it; Escape drops it; the turn
// sent carries metadata.replyTo, and the sent bubble shows the quote.
func TestE2EN3aReply(t *testing.T) {
	h := n2Setup(t)
	defer h.a.Close()
	n3aInject(t, h.base, h.main, "user", n3aText("Plan the trip to Kyoto"))
	as := n3aInject(t, h.base, h.main, "assistant", n3aText("## Options\n\nOption A is **faster**. Option B is cheaper."))
	mt := h.mt
	n3aOpen(h, "Option B is cheaper.")

	r := n3aFind(t, mt, "Options")
	mt.RightClickAt(r.X+30, r.Y+r.H/2)
	h.until("menu", 2*time.Second, func() bool { return mt.HasText("Reply") && h.a.n3a.menu != nil })
	if m := mt.Menu(); m != nil {
		t.Fatalf("the platform menu opened too: %q", m)
	}
	if !mt.HasText("Copy") {
		t.Fatal("the menu has no Copy")
	}
	h.settle(300 * time.Millisecond)
	h.shotBoth(mt, "n3a-reply-menu", nil)

	// Copy: the plain text, and a toast.
	mt.ClickAt(n3aMenuItemAt(t, h, "Copy"))
	h.until("copied", 2*time.Second, func() bool { return h.a.n3a.menu == nil })
	if got := mt.Clipboard(); got != "## Options\n\nOption A is **faster**. Option B is cheaper." {
		t.Fatalf("clipboard %q", got)
	}

	// One press outside closes it.
	mt.RightClickAt(r.X+30, r.Y+r.H/2)
	h.until("menu outside", 2*time.Second, func() bool { return h.a.n3a.menu != nil })
	h.settle(200 * time.Millisecond)
	mt.ClickAt(1100, 600)
	h.until("closed outside", 2*time.Second, func() bool { return h.a.n3a.menu == nil })

	// Escape closes the menu.
	mt.RightClickAt(r.X+30, r.Y+r.H/2)
	h.until("menu 2", 2*time.Second, func() bool { return h.a.n3a.menu != nil })
	mt.Key(0, ui.KeyEscape)
	h.until("menu closed", 2*time.Second, func() bool { return h.a.n3a.menu == nil })

	// Reply: the strip, and the composer has the caret.
	mt.RightClickAt(r.X+30, r.Y+r.H/2)
	h.until("menu 3", 2*time.Second, func() bool { return h.a.n3a.menu != nil })
	mt.ClickAt(n3aMenuItemAt(t, h, "Reply"))
	h.until("strip", 2*time.Second, func() bool { return mt.HasText("Replying to Alma") })
	excerpt := "Options Option A is **faster**. Option B is cheaper."
	if !mt.HasText(excerpt) {
		t.Fatalf("strip excerpt; texts %q", mt.Texts())
	}
	mt.Move(1200, 300)
	h.settle(300 * time.Millisecond)
	h.shotBoth(mt, "n3a-reply-strip", nil)

	// Escape in the composer cancels the reply.
	mt.Key(0, ui.KeyEscape)
	h.until("strip gone", 2*time.Second, func() bool { return !mt.HasText("Replying to Alma") })
	// The cancel button does too.
	mt.RightClickAt(r.X+30, r.Y+r.H/2)
	h.until("menu 4", 2*time.Second, func() bool { return h.a.n3a.menu != nil })
	mt.ClickAt(n3aMenuItemAt(t, h, "Reply"))
	h.until("strip 2", 2*time.Second, func() bool { return mt.HasText("Replying to Alma") })
	mt.ClickAt(d6Center(n3aFind(t, mt, "Cancel reply")))
	h.until("strip gone 2", 2*time.Second, func() bool { return !mt.HasText("Replying to Alma") })

	// Reply and send.
	mt.RightClickAt(r.X+30, r.Y+r.H/2)
	h.until("menu 5", 2*time.Second, func() bool { return h.a.n3a.menu != nil })
	mt.ClickAt(n3aMenuItemAt(t, h, "Reply"))
	h.until("strip 3", 2*time.Second, func() bool { return mt.HasText("Replying to Alma") })
	h.settle(200 * time.Millisecond)
	mt.Type("Go with B")
	mt.Key(0, ui.KeyEnter)
	h.until("answer", 30*time.Second, func() bool { return mt.HasText("Done. The forecast says sunny all week.") })
	h.until("idle", 20*time.Second, func() bool { return !h.a.generating[h.main] })
	if mt.HasText("Replying to Alma") {
		t.Fatal("the strip stays after sending")
	}
	th, err := h.c.Thread(context.Background(), h.main)
	if err != nil {
		t.Fatal(err)
	}
	var sent *api.Message
	for i := range th.Messages {
		if th.Messages[i].Role() == "user" && strings.Contains(n3aPlainText(&th.Messages[i]), "Go with B") {
			sent = &th.Messages[i]
		}
	}
	if sent == nil {
		t.Fatal("no sent message on the server")
	}
	rt := n3aMsgReplyTo(sent)
	if rt == nil || rt.MessageID != as || rt.ThreadID != h.main || rt.Role != "assistant" || rt.Excerpt != excerpt {
		t.Fatalf("server replyTo %+v", rt)
	}
	// The sent bubble's quote, after the server's own copy replaced the optimistic one.
	h.settle(500 * time.Millisecond)
	if len(d6Uniq(mt, "Alma: "+excerpt)) == 0 {
		t.Fatalf("no quote; texts %q", mt.Texts())
	}
	q := d6Uniq(mt, "Alma: "+excerpt)[0]
	g := n3aFind(t, mt, "Go with B")
	if q.Y+q.H > g.Y+1 {
		t.Fatalf("quote %v should sit above the bubble %v", q, g)
	}
	mt.Move(1200, 300)
	h.shotBoth(mt, "n3a-reply-sent", nil)
}

// TestE2EN3aReplyJump: a quote (seeded, as the personal agent writes them
// on assistant rows too) jumps back to its original and flashes it; one
// whose original is gone reads as unavailable.
func TestE2EN3aReplyJump(t *testing.T) {
	h := n2Setup(t)
	defer h.a.Close()
	orig := n3aInject(t, h.base, h.main, "assistant", n3aText("The cheapest flight is 420 on Friday."))
	for i := 0; i < 14; i++ {
		n3aInject(t, h.base, h.main, "user", n3aText(fmt.Sprintf("Filler question %d", i)))
		n3aInject(t, h.base, h.main, "assistant", n3aText(fmt.Sprintf("Filler answer %d\n\nwith a second paragraph to take room.", i)))
	}
	rep := n3aInject(t, h.base, h.main, "user", n3aText("Book that one"))
	asr := n3aInject(t, h.base, h.main, "assistant", n3aText("Booked, as you asked earlier."))
	n3aSetMeta(t, h, rep, "replyTo", map[string]any{"messageId": orig, "threadId": h.main, "role": "assistant", "excerpt": "The cheapest flight is 420 on Friday."})
	n3aSetMeta(t, h, asr, "replyTo", map[string]any{"messageId": "gone-123", "threadId": h.main, "role": "user", "excerpt": "Something deleted"})
	mt := h.mt
	n3aOpen(h, "Booked, as you asked earlier.")
	h.until("quotes", 5*time.Second, func() bool {
		return mt.HasText("Alma: The cheapest flight is 420 on Friday.") && mt.HasText("Something deleted")
	})
	if mt.HasText("Filler question 0") {
		t.Skip("the window shows the whole thread: nothing to jump to")
	}
	mt.Move(1200, 300)
	h.shotBoth(mt, "n3a-reply-quotes", nil)
	// The unavailable quote is no button.
	if len(d6Uniq(mt, "You: Something deleted")) != 0 {
		t.Fatal("a quote whose original is gone should not be a button")
	}
	q := d6Uniq(mt, "Alma: The cheapest flight is 420 on Friday.")
	mt.ClickAt(d6Center(q[len(q)-1]))
	h.until("scrolled", 5*time.Second, func() bool {
		r, ok := mt.Find("The cheapest flight is 420 on Friday.")
		return ok && r.Y > 0 && r.Y < 760 && h.a.n3a.flash != nil && !h.a.n3a.flash.start.IsZero()
	})
	h.settle(150 * time.Millisecond)
	shot(t, mt, "light-n3a-reply-flash")
	h.until("flash done", 4*time.Second, func() bool { return h.a.n3a.flash == nil })
}

// TestE2EN3aHerdrCards: a personal-agent reply whose Bash calls started
// or continued herdr chats ends with one row per chat; with no herdr
// running the card reads "<agent> is on it"; clicking opens the pane.
func TestE2EN3aHerdrCards(t *testing.T) {
	h := n2Setup(t)
	defer h.a.Close()
	n3aInject(t, h.base, h.main, "user", n3aText("Fix the login bug and update the docs"))
	tool := func(id, cmd, out string) map[string]any {
		return map[string]any{"type": "tool-Bash", "toolCallId": id, "state": "output-available",
			"input": map[string]any{"command": cmd}, "output": out}
	}
	n3aInject(t, h.base, h.main, "assistant", []any{
		map[string]any{"type": "text", "text": "Handing these to coding agents."},
		tool("c1", "alma herdr new --agent claude", `Herdr chat started: w1-p2 [claude] in "alma"`+"\nPrompt sent."),
		tool("c2", "alma herdr send w3-p1", `Herdr chat continued: w3-p1 [codex] in "docs site"`),
		tool("c3", "alma herdr send w1-p2", `Herdr chat continued: w1-p2 [claude] in "alma"`),
		map[string]any{"type": "text", "text": "Both are on it."},
	})
	mt := h.mt
	n3aOpen(h, "Both are on it.")
	h.until("cards", 5*time.Second, func() bool { return mt.HasText("Claude Code is on it") && mt.HasText("Codex is on it") })
	if !mt.HasText("alma") || !mt.HasText("docs site") {
		t.Fatalf("workspaces; texts %q", mt.Texts())
	}
	if n := len(d6Uniq(mt, "Claude Code is on it")); n != 1 {
		t.Fatalf("w1-p2 should show once, got %d", n)
	}
	c1 := n3aFind(t, mt, "Claude Code is on it")
	c2 := n3aFind(t, mt, "Codex is on it")
	if n3aAbs(c1.X-c2.X) > 1 || n3aAbs(c2.Y-c1.Y-replyRowH-1) > 1 {
		t.Fatalf("two rows, one under the other: %v %v", c1, c2)
	}
	end := n3aFind(t, mt, "Both are on it.")
	if c1.Y < end.Y {
		t.Fatalf("cards %v should follow the reply's text %v", c1, end)
	}
	mt.Move(1200, 300)
	h.shotBoth(mt, "n3a-herdr-cards", nil)
	mt.Move(d6Center(c1))
	h.shotBoth(mt, "n3a-herdr-cards-hover", func() { mt.Move(d6Center(c1)) })
	mt.ClickAt(d6Center(c1))
	h.until("pane route", 3*time.Second, func() bool { return h.a.cvRoute() == herdr.PaneRoute(herdr.LocalHostID, "w1-p2") })
}

func n3aAbs(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

// n3aMenuItemAt is the center of the reply menu's item labelled s (the
// toolbar under the menu has a Copy too).
func n3aMenuItemAt(t *testing.T, h *n2Harness, s string) (float32, float32) {
	t.Helper()
	mn := h.a.n3a.menu
	if mn == nil {
		t.Fatal("no reply menu")
	}
	for _, r := range d6Uniq(h.mt, s) {
		if r.X >= mn.left && r.Y >= mn.top && r.Y < mn.top+n3aMenuH {
			return d6Center(r)
		}
	}
	t.Fatalf("no %q in the menu", s)
	return 0, 0
}
