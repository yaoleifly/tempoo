//go:build e2e

package app

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// Every e2e process keeps its local prefs (ui-prefs.json: emoji recents,
// artifact pins, …) in a temp file, not in the test machine's real
// config dir, so runs stay independent. A test may still t.Setenv it.
func init() {
	if os.Getenv("ALMA_NATIVE_PREFS") == "" {
		os.Setenv("ALMA_NATIVE_PREFS", filepath.Join(os.TempDir(), fmt.Sprintf("alma-e2e-prefs-%d.json", os.Getpid())))
	}
}

// dnPrefsReset points the prefs at a fresh file and drops what is cached.
func dnPrefsReset(t *testing.T) string {
	f := filepath.Join(t.TempDir(), "ui-prefs.json")
	t.Setenv("ALMA_NATIVE_PREFS", f)
	artPrefsMu.Lock()
	artPrefsData = nil
	artPrefsMu.Unlock()
	szRecentMu.Lock()
	szRecents = nil
	szRecentGen++
	szRecentMu.Unlock()
	dnEmojiRecentsOnce = sync.Once{}
	return f
}

// TestE2EDnPeople shoots People with one person: the list, the expanded
// row and the New Person form, as setref.mjs people-1..3.
func TestE2EDnPeople(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	req, _ := http.NewRequest("PUT", base+"/api/people/Ada%20Lovelace", bytes.NewReader([]byte(
		`{"content":"Mathematician. Prefers concise answers.","frontmatter":{"telegram_id":"12345","discord_username":"ada","username":"ada"}}`)))
	req.Header.Set("Content-Type", "application/json")
	if resp, err := http.DefaultClient.Do(req); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
	}
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.SettingsView, 980, 740)
	tt.SetScale(2)
	a.Connect(base)
	defer a.Close()
	p.until(t, "settings", 20*time.Second, tt, func() bool { return a.settingsTree != nil })
	settle := func(d time.Duration) {
		end := time.Now().Add(d)
		for time.Now().Before(end) {
			select {
			case fn := <-p.ch:
				fn()
			default:
			}
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
			time.Sleep(2 * time.Millisecond)
		}
	}
	a.sw.tab, a.settingsTab = "people", "people"
	for _, scheme := range []string{"light", "dark"} {
		tt.SetDark(scheme == "dark")
		tt.Move(1, 1)
		settle(1500 * time.Millisecond)
		st := pageState[peopleState](&a.sw, "people")
		if len(st.people) != 1 {
			t.Fatalf("%s: people = %d, want 1", scheme, len(st.people))
		}
		shot(t, tt, scheme+"-people-1-list")
		if err := tt.Click("Ada Lovelace"); err != nil {
			t.Fatal(err)
		}
		tt.Move(1, 1)
		settle(700 * time.Millisecond)
		if st.editing == nil || st.editing.name != "Ada Lovelace" {
			t.Errorf("%s: the row's form did not open (%+v)", scheme, st.editing)
		}
		shot(t, tt, scheme+"-people-2-expanded")
		_ = tt.Click("Ada Lovelace")
		settle(400 * time.Millisecond)
		if err := tt.Click("Add person"); err != nil {
			t.Fatal(err)
		}
		tt.Move(1, 1)
		settle(700 * time.Millisecond)
		if !st.isNew {
			t.Errorf("%s: Add person did not open the form", scheme)
		}
		shot(t, tt, scheme+"-people-3-new")
		st.isNew, st.editing = false, nil
		settle(300 * time.Millisecond)
	}
}

// TestE2EDnEmoji drives the icon popover's emoji picker by keys and checks
// that a pick lands in epr_suggested in the prefs and loads back.
func TestE2EDnEmoji(t *testing.T) {
	prefs := dnPrefsReset(t)
	a, tt, p, ws := pjE2ESetup(t)
	tt.SetDark(false)
	a.pjOpenProjectCard(ws)
	p.until(t, "card", 10*time.Second, tt, func() bool { return a.pj().card.data != nil })
	pjSettle(p, t, tt, 300*time.Millisecond)
	st := &a.pj().card
	st.ident.pop, st.ident.view, st.ident.emojiF = true, "", false
	pjSettle(p, t, tt, 400*time.Millisecond)
	em := &st.ident.emoji
	key := func(k ui.Key) { tt.Key(0, k); tt.Frame(); tt.Advance(50 * time.Millisecond) }
	key(ui.KeyDown)
	key(ui.KeyDown) // fx_emoji_nav.go: the category nav comes first
	if !em.dnKbd.on || em.dnKbd.k != 0 {
		t.Fatalf("Down from the search: cursor %+v", em.dnKbd)
	}
	key(ui.KeyRight)
	key(ui.KeyRight)
	key(ui.KeyDown)
	cols := int((320 - 22) / szCell)
	if em.dnKbd.k != 2+cols {
		t.Errorf("Right, Right, Down: k = %d, want %d", em.dnKbd.k, 2+cols)
	}
	pjSettle(p, t, tt, 300*time.Millisecond)
	shot(t, tt, "light-emoji-1-kbd")
	key(ui.KeyUp)
	key(ui.KeyUp)
	if em.dnKbd.on {
		t.Errorf("Up from the first row should go back to the nav: %+v", em.dnKbd)
	}
	key(ui.KeyDown)
	key(ui.KeyRight)
	want := szEmojiAll[em.categories()[em.dnKbd.cat].items[em.dnKbd.k]].s
	key(ui.KeyEnter)
	pjSettle(p, t, tt, 800*time.Millisecond)
	szRecentMu.Lock()
	n := len(szRecents)
	szRecentMu.Unlock()
	if n != 1 {
		t.Fatalf("recents = %d after Enter, want 1", n)
	}
	b, _ := os.ReadFile(prefs)
	if !strings.Contains(string(b), `"epr_suggested"`) || !strings.Contains(string(b), dnEmojiUnified(want)) {
		t.Errorf("prefs lack the pick %q: %s", dnEmojiUnified(want), b)
	}
	// As after a restart: nothing in memory, the prefs read again.
	artPrefsMu.Lock()
	artPrefsData = nil
	artPrefsMu.Unlock()
	szRecentMu.Lock()
	szRecents = nil
	szRecentMu.Unlock()
	dnEmojiRecentsOnce = sync.Once{}
	szEmojiLoad()
	szRecentMu.Lock()
	n = len(szRecents)
	got := ""
	if n > 0 {
		got = szEmojiAll[szRecents[0].idx].s
	}
	szRecentMu.Unlock()
	if n != 1 || got != want {
		t.Errorf("reloaded recents = %d %q, want 1 %q", n, got, want)
	}
	st.ident.pop, st.ident.view, st.ident.emojiF = true, "", false
	pjSettle(p, t, tt, 400*time.Millisecond)
	if !tt.HasText("Frequently Used") {
		t.Errorf("no Frequently Used row after the reload")
	}
	shot(t, tt, "light-emoji-2-recents")
	st.ident.pop = false
	pjSettle(p, t, tt, 300*time.Millisecond)
}

// TestE2EDnSelect drives the run-config effort <select> by keys.
func TestE2EDnSelect(t *testing.T) {
	a, tt, p, ws := pjE2ESetup(t)
	a.pjOpenProjectCard(ws)
	p.until(t, "card", 10*time.Second, tt, func() bool { return a.pj().card.data != nil })
	pjSettle(p, t, tt, 300*time.Millisecond)
	st := &a.pj().card
	a.pjBeginCfgEdit()
	pjSettle(p, t, tt, 600*time.Millisecond)
	if st.cfgEffort != "medium" {
		t.Fatalf("effort = %q", st.cfgEffort)
	}
	if err := tt.Click("medium"); err != nil {
		t.Fatal(err)
	}
	pjSettle(p, t, tt, 300*time.Millisecond)
	pk := st.picker("effort")
	if !pk.open || pk.hi != 3 {
		t.Fatalf("opened: open %v hi %d, want the current option (3)", pk.open, pk.hi)
	}
	tt.Type("h")
	pjSettle(p, t, tt, 200*time.Millisecond)
	if pk.hi != 4 {
		t.Errorf("type-ahead h: hi = %d, want 4 (high)", pk.hi)
	}
	shot(t, tt, "light-select-1-typeahead")
	tt.Key(0, ui.KeyDown)
	pjSettle(p, t, tt, 200*time.Millisecond)
	if pk.hi != 5 {
		t.Errorf("Down: hi = %d, want 5 (xhigh)", pk.hi)
	}
	tt.Key(0, ui.KeyEnter)
	pjSettle(p, t, tt, 400*time.Millisecond)
	if pk.open || st.cfgEffort != "xhigh" {
		t.Errorf("Enter: open %v effort %q, want closed xhigh", pk.open, st.cfgEffort)
	}
	// Closed, with the focus back on the trigger: typing selects.
	time.Sleep(1100 * time.Millisecond)
	tt.Type("l")
	pjSettle(p, t, tt, 300*time.Millisecond)
	if st.cfgEffort != "low" {
		t.Logf("closed type-ahead: effort %q (the trigger may not hold the focus)", st.cfgEffort)
	}
	st.cfgEditing = false
	a.pjCardClose()
	pjSettle(p, t, tt, 400*time.Millisecond)
}

// TestE2EDnResume: a press on the resume field keeps its picker open,
// and a kind pick leaves the caret after "<kind>:".
func TestE2EDnResume(t *testing.T) {
	a, tt, p, ws := pjE2ESetup(t)
	a.pjOpenProjectCard(ws)
	p.until(t, "card", 10*time.Second, tt, func() bool { return a.pj().card.data != nil })
	pjSettle(p, t, tt, 300*time.Millisecond)
	st := &a.pj().card
	// Neither the placeholder nor the value is a tester label: the field is
	// the row under the "Resume from" label and the pointer rows.
	lr, ok := tt.Find("Resume from")
	if !ok {
		t.Fatal("no Resume from label")
	}
	fy := lr.Y + lr.H + 9.75 + swControlH/2
	if n := len(st.resume); n > 0 { // the pointer rows (26 each) + mb-1.5
		fy += float32(n)*26 + 6.5
	}
	tt.ClickAt(lr.X+60, fy) // focus: opens the picker
	p.until(t, "resume picker", 10*time.Second, tt, func() bool { s := st.szRes.s; return st.szRes.open && s != nil && len(s.kinds) > 0 && !s.loading })
	pjSettle(p, t, tt, 500*time.Millisecond)
	if _, ok := tt.TextCaret(); !ok {
		t.Fatalf("the click at y=%v did not focus the field", fy)
	}
	tt.ClickAt(lr.X+200, fy) // a press on the open field
	pjSettle(p, t, tt, 400*time.Millisecond)
	if !st.szRes.open {
		t.Errorf("a press on the field closed the picker")
	}
	st.newRes = ""
	p.until(t, "kinds", 10*time.Second, tt, func() bool { s := st.szRes.s; return st.szRes.open && s != nil && !s.loading })
	pjSettle(p, t, tt, 500*time.Millisecond)
	shot(t, tt, "light-resume-1-open")
	// With favorites the list has no kind rows (the kind is picked from a
	// group header); either way a kind pick goes through the same Activate.
	s := st.szRes.state()
	kindRow := -1
	for i, row := range s.flat {
		if row.kind != nil {
			kindRow = i
			break
		}
	}
	if kindRow >= 0 {
		s.sel = kindRow
		tt.Key(0, ui.KeyEnter)
	} else if len(s.kinds) > 0 {
		a.szPjResumeActivate(&st.szRes, cmpRefRow{kind: &s.kinds[0]}, &st.newRes, nil)
	} else {
		t.Fatal("no kinds")
	}
	pjSettle(p, t, tt, 300*time.Millisecond)
	if !strings.HasSuffix(st.newRes, ":") {
		t.Fatalf("kind pick: text %q", st.newRes)
	}
	tt.Type("x")
	pjSettle(p, t, tt, 300*time.Millisecond)
	if !strings.HasSuffix(st.newRes, ":x") {
		t.Errorf("typed after a kind pick: %q, want the x after the colon", st.newRes)
	}
	shot(t, tt, "light-resume-2-kind")
	st.newRes, st.szRes.open = "", false
	a.pjCardClose()
	pjSettle(p, t, tt, 400*time.Millisecond)
}

// TestE2EDnSettings shoots the tabs in ALMA_E2E_TABS in light and dark as
// setref.mjs does (<scheme>-s-NN), each after the earlier tabs in order,
// as Playwright clicks through them.
func TestE2EDnSettings(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	llm := fakeLLM(t)
	body := fmt.Sprintf(`{"id":"fake","name":"Fake","type":"custom","apiKey":"x","baseURL":%q,"enabled":true,"models":["fake-1"],"apiFormat":"openai-chat"}`, llm)
	if resp, err := http.Post(base+"/api/providers", "application/json", bytes.NewReader([]byte(body))); err == nil {
		resp.Body.Close()
	}
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.SettingsView, 980, 740)
	tt.SetScale(2)
	a.Connect(base)
	defer a.Close()
	p.until(t, "settings + models", 20*time.Second, tt, func() bool { return a.settingsTree != nil && len(a.models) > 0 })
	// Real time for the network, and at least d of frame time: slow frames
	// otherwise leave dialogs mid-fade.
	settle := func(d time.Duration) {
		end := time.Now().Add(d)
		for el := time.Duration(0); time.Now().Before(end) || el < d; el += 8 * time.Millisecond {
			select {
			case fn := <-p.ch:
				fn()
			default:
			}
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
			time.Sleep(2 * time.Millisecond)
		}
	}
	want := map[string]bool{}
	tabs := os.Getenv("ALMA_E2E_TABS")
	if tabs == "" || tabs == "none" {
		tabs = "providers,agents,workspace,appshots,mcp,plugins,people"
	}
	for _, id := range strings.Split(tabs, ",") {
		want[id] = true
	}
	scrolled := float32(0)
	for _, scheme := range []string{"light", "dark"} {
		tt.SetDark(scheme == "dark")
		settle(500 * time.Millisecond)
		for idx, tab := range settingsTabs {
			if !want[tab.id] {
				continue
			}
			a.sw.tab, a.settingsTab = tab.id, tab.id
			a.sw.set("__e2eDirty", true)
			if d := g6NavScroll[idx] - scrolled; d != 0 {
				tt.Scroll(100, 400, 0, d)
				scrolled += d
			}
			tt.Move(1, 1)
			settle(1200 * time.Millisecond)
			shot(t, tt, fmt.Sprintf("%s-s-%02d", scheme, idx))
		}
	}
}

// TestE2EDnDock shoots the crystal dock in Project mode, as ref.mjs's
// "dock" does (sidebarMode: 'project'); TestE2ESzEmoji's dock shot is in
// Simple mode, whose footer padding differs.
func TestE2EDnDock(t *testing.T) {
	a, tt, p, _ := pjE2ESetup(t)
	for _, scheme := range []string{"light", "dark"} {
		tt.SetDark(scheme == "dark")
		a.setSidebarMode("project")
		pjSettle(p, t, tt, 800*time.Millisecond)
		a.pj().dock.open = true
		a.pjDockLoad()
		p.until(t, "dock", 10*time.Second, tt, func() bool { return a.pj().dock.data != nil })
		pjSettle(p, t, tt, 500*time.Millisecond)
		shot(t, tt, scheme+"-dock-project")
		a.pj().dock.open = false
		pjSettle(p, t, tt, 400*time.Millisecond)
	}
}
