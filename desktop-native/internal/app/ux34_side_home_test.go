package app

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// ux34FarPath is where the rig's second computer answers.
const ux34FarPath = "/api/herdr-remote/t/pc"

// newUx34FarRig is the herdr page on an agent of another computer, mac-mini.
// sides is what that computer's /api/side-chats lists; nil and it is an Alma
// from before there was one.
func newUx34FarRig(t *testing.T, sides []any) *ux34AgentRig {
	t.Helper()
	far := &ux34AgentRig{t: t, record: "The drafts moved on the mini.", ids: "far-", sides: sides}
	return newUx34RigWith(t, false, far)
}

func (r *ux34AgentRig) made() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.created)
}

const (
	ux34FarParent  = "agent:pc:s-p1"
	ux34HereParent = "agent:" + herdr.LocalHostID + ":s-p1"
)

// A side chat about an agent on another computer is that computer's own: its
// Alma keeps the thread, reads the session and the files, and answers.
func TestUx34FarSideChatRunsThere(t *testing.T) {
	r := newUx34FarRig(t, []any{})
	a, far := r.a, r.far
	if p := a.ux34Parent(); p != ux34FarParent {
		t.Fatalf("parent = %q", p)
	}
	a.ux34Open(ux34FarParent, "")
	r.until("a blank side chat", func() bool { return r.tt.HasText("Ask about this session without interrupting Claude") })
	d := a.rc.docks["pc"]
	if d == nil {
		t.Fatal("no App for the other computer's side chats")
	}
	a.ux34Open(ux34FarParent, "Why is there a lock?")
	r.until("the question", func() bool { return len(far.sent("generate_response", "far-side-1")) == 1 })
	made := far.made()[0]
	about, _ := made["sideChat"].(map[string]any)
	if about["host"] != herdr.LocalHostID || about["session"] != "s-p1" || about["pane"] != "p1" || about["away"] != nil || made["workspaceId"] != "ws-alma" || made["model"] != "q:far" {
		t.Fatalf("created with %v", made)
	}
	if f := far.sent("generate_response", "far-side-1")[0]; f["ephemeralContext"] != "The drafts moved on the mini. [p1 files=1]" || f["readOnly"] != true || f["noTools"] == true {
		t.Fatalf("sent %v", f)
	}
	if n := len(r.made()); n != 0 {
		t.Fatalf("%d threads made on this computer", n)
	}

	r.answerIn(d, "far-side-1", "", "So two windows can't write the same draft at once.")
	r.until("the answer", func() bool { return r.tt.HasText("So two windows can't write the same draft at once.") })
	if a.threadByID("far-side-1") != nil || len(d.threads) != 0 {
		t.Error("the side chat is in a thread list")
	}
	if _, on := r.tt.Find("Can run commands"); !on {
		t.Errorf("no switch to let it run commands; on screen: %q", r.tt.Texts())
	}

	featShot(t, r.tt, "far-answer")

	// Another of that computer's chats is none of its business.
	b, _ := json.Marshal(api.Message{ID: "x", ThreadID: "other"})
	d.handleEvent(api.Event{Type: "message_added", Data: b})
	if d.states["other"] != nil {
		t.Error("it follows a chat that is not a side chat")
	}

	// A second one, and back to the first, on one strip.
	d.ux34NewBlank(ux34HereParent)
	a.ux34Open(ux34FarParent, "Is it safe on Windows?")
	r.until("the second question", func() bool { return len(far.sent("generate_response", "far-side-2")) == 1 })
	if got := d.ux34Tabs(ux34HereParent); !slices.Equal(got, []string{"far-side-1", "far-side-2"}) {
		t.Fatalf("tabs: %q", got)
	}

	// Brought back, it waits in the composer of the agent here.
	d.ux34SetActiveSide(ux34HereParent, "far-side-1")
	d.ux34BringBack("far-side-1")
	r.until("the quote in the agent's composer", func() bool { return len(a.hdcSt().draft("pc:p1").cites) == 1 })

	// The page went to another agent and back.
	a.hdsOpenPane("pc", "p2")
	a.artOpen(artTabSideChat)
	r.until("Codex's side chats", func() bool {
		return a.ux34Parent() == "agent:pc:s-p2" && r.tt.HasText("Ask about this session without interrupting Codex")
	})
	a.hdsOpenPane(herdr.LocalHostID, "p1")
	r.until("this computer's own agent", func() bool { return a.ux34Parent() == ux34HereParent })
	a.ux34Open(ux34HereParent, "And here?")
	r.until("a question about it, here", func() bool { return len(r.sent("generate_response", "side-1")) == 1 })
	if n := len(far.made()); n != 2 {
		t.Errorf("the other computer has %d side chats, not 2", n)
	}

	// Each chat's dock is as it was left (hd_dock_keep.go): Claude's there
	// comes back on the side chat it had.
	a.hdsOpenPane("pc", "p1")
	r.until("the side chat there again", func() bool {
		return a.ux34Parent() == ux34FarParent && r.tt.HasText("So two windows can't write the same draft at once.")
	})
}

// An Alma that can't list side chats gets none: this computer answers out of
// an excerpt, as before.
func TestUx34FarOldAlmaStaysHere(t *testing.T) {
	r := newUx34FarRig(t, nil)
	r.a.ux34Open(ux34FarParent, "Why is there a lock?")
	r.until("the question, asked here", func() bool { return len(r.sent("generate_response", "side-1")) == 1 })
	about, _ := r.made()[0]["sideChat"].(map[string]any)
	if about["host"] != "pc" || about["away"] != true {
		t.Fatalf("created about %v", about)
	}
	if len(r.far.made()) != 0 || r.a.rc.docks["pc"] != nil {
		t.Error("the other computer was used")
	}
	r.answer("side-1", "", "Two windows would collide.")
	r.until("the answer", func() bool { return r.tt.HasText("Two windows would collide.") })
}

// A machine Herdr reaches (hc) has no Alma, whatever it is reached through.
func TestUx34MachineStaysHere(t *testing.T) {
	r := newUx34FarRig(t, []any{})
	ref := *r.a.ux34AgentOf(r.a.hdcSelection())
	if !r.a.ux34Remote(&ref) {
		t.Fatalf("%+v is not another computer's", ref)
	}
	ref.machine = true
	if r.a.ux34Remote(&ref) {
		t.Error("a machine's side chat would leave this computer")
	}
}

// Side chats made here before stay in the strip and go on here.
func TestUx34FarKeepsTheOlderOnes(t *testing.T) {
	r := newUx34FarRig(t, []any{})
	a := r.a
	ux34Sides["old-1"] = &ux34Side{Parent: ux34FarParent, Title: "Asked last week", Shown: 1, At: 5,
		Agent: &ux34Agent{Host: "pc", Pane: "p1", Session: "s-p1", Agent: "Claude", Cwd: "/code/alma", Away: true}}
	a.ux34Open(ux34FarParent, "")
	r.until("the blank one", func() bool {
		return a.rc.docks["pc"] != nil && r.tt.HasText("Ask about this session without interrupting Claude")
	})
	d := a.rc.docks["pc"]
	if got := d.ux34OlderTabs(ux34HereParent); !slices.Equal(got, []string{"old-1"}) {
		t.Fatalf("open: %q", got)
	}
	a.ux34CloseTab(ux34FarParent, "old-1")
	if got := d.ux34AllClosed(ux34HereParent); !slices.Equal(got, []string{"old-1"}) {
		t.Fatalf("closed: %q", got)
	}
	d.ux34Show(ux34HereParent, "old-1")
	r.until("the older one's tab", func() bool { return r.tt.HasText("Asked last week") })
	if o, _, key := d.ux34OnScreen(ux34HereParent); o != a || key != "old-1" {
		t.Fatalf("on screen: %q", key)
	}
	featShot(t, r.tt, "far-older")
	// Opened from anywhere, the tab still shows it.
	a.ux34Open(ux34FarParent, "")
	if o, _, _ := d.ux34OnScreen(ux34HereParent); o != a {
		t.Error("opening the tab left the older one")
	}
	// A new question is the other computer's.
	a.ux34Open(ux34FarParent, "And now?")
	r.until("the new question", func() bool { return len(r.far.sent("generate_response", "far-side-1")) == 1 })
	if o, _, key := d.ux34OnScreen(ux34HereParent); o != d || key != "far-side-1" {
		t.Errorf("on screen: %q", key)
	}
	if len(r.made()) != 0 {
		t.Error("made here")
	}
}

// What was typed about the session and not sent goes along.
func TestUx34FarTakesTheDraft(t *testing.T) {
	r := newUx34FarRig(t, []any{})
	a := r.a
	k := a.ux34ActiveKey(ux34FarParent)
	a.uxDraftTake(k, "half a question")
	a.ux34Open(ux34FarParent, "")
	r.until("its tab", func() bool { return a.rc.docks["pc"] != nil })
	d := a.rc.docks["pc"]
	r.until("the draft", func() bool { return d.draft[d.ux34ActiveKey(ux34HereParent)] == "half a question" })
	if a.draft[k] != "" || len(a.ux34OpenTabs(ux34FarParent)) != 0 {
		t.Errorf("it is still here: %q in %q", a.draft[k], a.ux34OpenTabs(ux34FarParent))
	}
	if got := d.uxDraftsPref(); got == uxDraftsKey || !strings.HasSuffix(got, "pc") {
		t.Errorf("kept under %q", got)
	}
}

// Asked before the other computer has said anything, the question waits for it.
func TestUx34FarWaitsForTheAnswer(t *testing.T) {
	r := newUx34FarRig(t, []any{})
	a := r.a
	delete(a.ux34S().homes, "pc")
	h := &ux34Home{asking: true, since: time.Now(), asked: time.Now()}
	a.ux34S().homes = map[string]*ux34Home{"pc": h}
	a.ux34Open(ux34FarParent, "Why is there a lock?")
	for range 20 {
		r.frame()
	}
	if len(r.made())+len(r.far.made()) != 0 || !a.artS().open || a.artS().tab != artTabSideChat {
		t.Fatalf("made %d here and %d there; tab %q", len(r.made()), len(r.far.made()), a.artS().tab)
	}
	h.yes, h.asking = true, false
	r.until("the question", func() bool { return len(r.far.sent("generate_response", "far-side-1")) == 1 })

	// One that never says is answered here.
	silent := &ux34Home{asking: true, since: time.Now().Add(-ux34HomePatience), asked: time.Now()}
	a.ux34S().homes["pc"] = silent
	if o, p, wait := a.ux34HomeOf(ux34FarParent); o != a || p != ux34FarParent || wait != nil {
		t.Errorf("still waiting: %q", p)
	}
}
