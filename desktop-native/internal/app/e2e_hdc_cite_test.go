//go:build e2e

package app

// Cite in herdr chat (hdc_cite.go): a sent message that opens with a
// quote shows it as Alma's cite card, found again from the text; a click
// on it lights the passage up in the reply. Quote on the passage the
// reply says twice cites the showing selected, over the composer. A
// second Quote adds a card under the first (X: @9Xiaorun80689), each with
// its own ×, and a message opening with two quotes shows two cards.

import (
	"encoding/json"
	"sort"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

const hdcCiteFixture = `{"page":{"start":0,"end":5,"items":[
{"id":"u1","kind":"user","text":"Add a test for the reset broadcast.","time":"2026-11-02T09:00:00Z"},
{"id":"a1","kind":"assistant","text":"Added ` + "`isTurnTransition`" + ` coverage in ` + "`Chat.test.tsx`" + `.\n\nAll 14 tests pass.\n\nThen I reran the suite with the retry on and a cold cache.\n\nAll 14 tests pass.","time":"2026-11-02T09:01:00Z"},
{"id":"u2","kind":"user","text":"> All 14 tests pass.\n\nWhich of them covers the reset path?","time":"2026-11-02T09:02:00Z"},
{"id":"a2","kind":"assistant","text":"` + "`keeps order on reset`" + ` and ` + "`reset is not a turn end`" + `, both new in this change.","time":"2026-11-02T09:03:00Z"},
{"id":"u3","kind":"user","text":"> All 14 tests pass.\n\n> Then I reran the suite with the retry on and a cold cache.\n\nWhy the rerun?","time":"2026-11-02T09:04:00Z"}
]},"queued":[],"settings":{"model":"claude-opus-5-5","effort":"medium","cwd":"/Users/me/alma","gitBranch":"main","contextTokens":12034},"home":"/Users/me"}`

func testE2EHdcCite(t *testing.T, dark bool) {
	scheme := map[bool]string{false: "light", true: "dark"}[dark]
	hdcE2EFixture = func(fx *hdcFixture) { fx.Chats["p2"] = json.RawMessage(hdcCiteFixture) }
	t.Cleanup(func() { hdcE2EFixture = nil })
	e := hdcE2ESetup(t, dark)
	e.cur = "p2"
	tt := e.tt
	tt.Frame()
	e.until(t, "the cite chat", func() bool { return tt.HasText("Why the rerun?") })
	tt.Move(640, 5)
	e.idle(600 * time.Millisecond)
	s := e.a.hdcSt()
	ps := s.panes[s.key]
	if ps == nil {
		t.Fatalf("no pane state for %q", s.key)
	}
	shows := func() []ui.Rect {
		rs := tt.FindAll("All 14 tests pass.")
		sort.Slice(rs, func(i, j int) bool { return rs[i].Y < rs[j].Y })
		return rs
	}

	// The sent message: its quote is the card, found in a1 from the text.
	rs := shows()
	if len(rs) != 4 {
		t.Fatalf("showings %v, want a1's two, u2's card and u3's first", rs)
	}
	if tt.HasText("> All 14 tests pass.") {
		t.Error("the quote shows as Markdown, not as the card")
	}
	h := ps.citeHits["u2\x00All 14 tests pass."]
	if h == nil || !h.listed || h.ct.MessageID != "a1" || h.occ != 0 {
		t.Fatalf("u2's cite = %+v, want a1's first showing", h)
	}
	// u3 opens with two quotes: two cards, both found in a1.
	reran := "Then I reran the suite with the retry on and a cold cache."
	if n := len(tt.FindAll(reran)); n != 2 {
		t.Errorf("%q shows %d times, want a1's and u3's second card", reran, n)
	}
	if h := ps.citeHits["u3\x00"+reran]; h == nil || !h.listed || h.ct.MessageID != "a1" {
		t.Errorf("u3's second cite = %+v, want found in a1", h)
	}
	if tt.HasText("> " + reran) {
		t.Error("u3's second quote shows as Markdown, not as a card")
	}
	shot(t, tt, "hdc-cite-sent-"+scheme)

	// A click on it: the passage lights up in a1.
	card := rs[2]
	tt.ClickAt(card.X+card.W/2, card.Y+card.H/2)
	e.idle(260 * time.Millisecond)
	f := ps.citeFlash
	if f == nil || f.id != "a1" || f.occ != 0 || f.start.IsZero() {
		t.Fatalf("flash = %+v, want a1's first showing playing", f)
	}
	shot(t, tt, "hdc-cite-jump-"+scheme)
	e.idle(1600 * time.Millisecond)
	if ps.citeFlash != nil {
		t.Error("the mark did not end")
	}

	// Quote on the second showing: the card over the composer is that one.
	quote := func(r ui.Rect, name string) {
		t.Helper()
		y := r.Y + r.H/2
		tt.Press(r.X+1, y)
		for x := r.X + 1; x < r.X+r.W-1; x += 12 {
			tt.Move(x, y)
			e.idle(16 * time.Millisecond)
		}
		tt.Move(r.X+r.W-1, y)
		tt.Release(r.X+r.W-1, y)
		e.idle(500 * time.Millisecond)
		shot(t, tt, name)
		q, ok := tt.Find("Quote")
		if !ok || q.H == 0 {
			t.Fatalf("no Quote pill over the selection: %+v", s.quote)
		}
		tt.ClickAt(q.X+q.W/2, q.Y+q.H/2)
		e.idle(500 * time.Millisecond)
	}
	rs = shows()
	quote(rs[1], "hdc-cite-pill-"+scheme)
	d := s.draft(s.key)
	if len(d.cites) != 1 || d.cites[0].ct.MessageID != "a1" || d.cites[0].occ != 1 || d.text != "" {
		t.Fatalf("draft cites %+v text %q, want a1's second showing as a card", d.cites, d.text)
	}
	tt.Type("why twice?")
	e.idle(300 * time.Millisecond)
	if d.text != "why twice?" {
		t.Errorf("typed %q (composer not focused?)", d.text)
	}
	shot(t, tt, "hdc-cite-composer-"+scheme)
	if got, want := hdcCitesSend(d.cites, d.text), "> All 14 tests pass.\n\nwhy twice?"; got != want {
		t.Errorf("would send %q, want %q", got, want)
	}

	// A second Quote adds a card under the first instead of replacing it.
	var para ui.Rect
	for _, r := range tt.FindAll(reran) {
		if para.H == 0 || r.Y < para.Y {
			para = r // a1's, above u3's card
		}
	}
	quote(para, "hdc-cite-pill2-"+scheme)
	if len(d.cites) != 2 || d.cites[0].occ != 1 || d.cites[1].ct.MessageID != "a1" || d.cites[1].ct.Text != reran {
		t.Fatalf("draft cites %+v, want a1's second showing then the rerun paragraph", d.cites)
	}
	if d.text != "why twice?" {
		t.Errorf("the second Quote changed the text: %q", d.text)
	}
	e.idle(400 * time.Millisecond)
	shot(t, tt, "hdc-cite-composer2-"+scheme)
	if n := len(tt.FindAll("Remove quote")); n < 2 {
		t.Errorf("%d Remove quote buttons, want one per card", n)
	}
	if got, want := hdcCitesSend(d.cites, d.text), "> All 14 tests pass.\n\n> "+reran+"\n\nwhy twice?"; got != want {
		t.Errorf("would send %q, want %q", got, want)
	}

	// × drops its own card only.
	xs := tt.FindAll("Remove quote")
	sort.Slice(xs, func(i, j int) bool { return xs[i].Y < xs[j].Y })
	if len(xs) > 0 && xs[0].H > 0 {
		x := xs[0]
		tt.ClickAt(x.X+x.W/2, x.Y+x.H/2)
		e.idle(400 * time.Millisecond)
		if len(d.cites) != 1 || d.cites[0].ct.Text != reran {
			t.Errorf("Remove quote on the first card left %+v, want the rerun one", d.cites)
		}
	}
	e.idle(400 * time.Millisecond)
	if xs := tt.FindAll("Remove quote"); len(xs) > 0 && xs[0].H > 0 {
		tt.ClickAt(xs[0].X+xs[0].W/2, xs[0].Y+xs[0].H/2)
		e.idle(400 * time.Millisecond)
		if len(d.cites) != 0 {
			t.Error("Remove quote kept the last cite")
		}
	}
}

func TestE2EHdcCiteLight(t *testing.T) { testE2EHdcCite(t, false) }
func TestE2EHdcCiteDark(t *testing.T)  { testE2EHdcCite(t, true) }

// Several cites over the composer, put there as Quote does (addCite), so
// this holds whatever the selection under the test harness does: a card
// for each, each × taking only its own, and the sent message shown with a
// card per quote.
func testE2EHdcCitesSeveral(t *testing.T, dark bool) {
	scheme := map[bool]string{false: "light", true: "dark"}[dark]
	hdcE2EFixture = func(fx *hdcFixture) { fx.Chats["p2"] = json.RawMessage(hdcCiteFixture) }
	t.Cleanup(func() { hdcE2EFixture = nil })
	e := hdcE2ESetup(t, dark)
	e.cur = "p2"
	tt := e.tt
	tt.Frame()
	e.until(t, "the cite chat", func() bool { return tt.HasText("Why the rerun?") })
	tt.Move(640, 5)
	e.idle(600 * time.Millisecond)
	s := e.a.hdcSt()
	ps := s.panes[s.key]
	if ps == nil {
		t.Fatalf("no pane state for %q", s.key)
	}
	reran := "Then I reran the suite with the retry on and a cold cache."

	// u3 opens with two quotes: a card for each, both found in a1.
	if n := len(tt.FindAll(reran)); n != 2 {
		t.Errorf("%q shows %d times, want a1's and u3's second card", reran, n)
	}
	if h := ps.citeHits["u3\x00"+reran]; h == nil || !h.listed || h.ct.MessageID != "a1" {
		t.Errorf("u3's second cite = %+v, want found in a1", h)
	}
	if h := ps.citeHits["u3\x00All 14 tests pass."]; h == nil || !h.listed || h.ct.MessageID != "a1" {
		t.Errorf("u3's first cite = %+v, want found in a1", h)
	}
	if tt.HasText("> " + reran) {
		t.Error("u3's second quote shows as Markdown, not as a card")
	}
	shot(t, tt, "hdc-cites-sent-"+scheme)

	var a1 *herdr.ChatItem
	for i := range ps.citeItems {
		if ps.citeItems[i].ID == "a1" {
			a1 = &ps.citeItems[i]
		}
	}
	if a1 == nil {
		t.Fatal("a1 not in the chat")
	}
	d := s.draft(s.key)
	d.addCite(hdcCiteMake(a1, "All 14 tests pass.", 1, nil))
	tt.Type("why twice?")
	e.idle(300 * time.Millisecond)
	d.addCite(hdcCiteMake(a1, reran, 0, nil))
	d.addCite(hdcCiteMake(a1, reran, 0, nil)) // the same one again: once
	e.idle(500 * time.Millisecond)
	shot(t, tt, "hdc-cites-composer-"+scheme)
	if len(d.cites) != 2 || d.text != "why twice?" {
		t.Fatalf("draft cites %+v text %q, want two cards and the text kept", d.cites, d.text)
	}
	xs := tt.FindAll("Remove quote")
	if len(xs) != 2 {
		t.Fatalf("%d Remove quote buttons, want one per card", len(xs))
	}
	if got, want := hdcCitesSend(d.cites, d.text), "> All 14 tests pass.\n\n> "+reran+"\n\nwhy twice?"; got != want {
		t.Errorf("would send %q, want %q", got, want)
	}

	// × on the first card takes only it.
	sort.Slice(xs, func(i, j int) bool { return xs[i].Y < xs[j].Y })
	tt.ClickAt(xs[0].X+xs[0].W/2, xs[0].Y+xs[0].H/2)
	e.idle(600 * time.Millisecond)
	if len(d.cites) != 1 || d.cites[0].ct.Text != reran {
		t.Fatalf("after × on the first card: %+v, want the rerun one left", d.cites)
	}
	if n := len(tt.FindAll("Remove quote")); n != 1 {
		t.Errorf("%d Remove quote buttons after one ×, want 1", n)
	}
	shot(t, tt, "hdc-cites-one-left-"+scheme)
	xs = tt.FindAll("Remove quote")
	if len(xs) == 1 {
		tt.ClickAt(xs[0].X+xs[0].W/2, xs[0].Y+xs[0].H/2)
		e.idle(600 * time.Millisecond)
	}
	tt.Move(640, 5) // off the × (its tooltip reads "Remove quote" too)
	e.idle(600 * time.Millisecond)
	if len(d.cites) != 0 || tt.HasText("Remove quote") {
		t.Errorf("after the last ×: cites %+v, a card still shown %v", d.cites, tt.HasText("Remove quote"))
	}
	// A Quote after they all folded away starts from a clean list.
	d.addCite(hdcCiteMake(a1, "All 14 tests pass.", 0, nil))
	e.idle(600 * time.Millisecond)
	shot(t, tt, "hdc-cites-again-"+scheme)
	if n := len(tt.FindAll("Remove quote")); n != 1 {
		t.Errorf("%d cards after quoting again, want 1: %v; cites %+v", n, tt.FindAll("Remove quote"), d.cites)
	}
}

func TestE2EHdcCitesSeveralLight(t *testing.T) { testE2EHdcCitesSeveral(t, false) }
func TestE2EHdcCitesSeveralDark(t *testing.T)  { testE2EHdcCitesSeveral(t, true) }
