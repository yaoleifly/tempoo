package app

import (
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// permServer is a server that keeps chats' permission modes.
type permServer struct {
	mu    sync.Mutex
	modes map[string]string
	asks  bool
	old   bool   // answers as one from before the modes
	def   string // the default mode; "": answers as one from before it
	fail  bool
	log   []string
}

func (s *permServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/api/handoff/tool-approvals/grants" && r.Method == "PUT":
		var in struct{ ThreadID, Mode string }
		json.NewDecoder(r.Body).Decode(&in)
		s.log = append(s.log, "mode "+in.ThreadID+" "+in.Mode)
		if s.fail {
			w.WriteHeader(500)
			w.Write([]byte(`{"error":"no"}`))
			return
		}
		if in.Mode == "ask" && s.def == "" {
			delete(s.modes, in.ThreadID)
		} else {
			s.modes[in.ThreadID] = in.Mode
		}
		w.Write([]byte(`{"ok":true}`))
	case r.URL.Path == "/api/handoff/tool-approvals/grants":
		ids := []string{}
		for id := range s.modes {
			ids = append(ids, id)
		}
		out := map[string]any{"threadIds": ids}
		if !s.old {
			out["modes"], out["asks"] = s.modes, s.asks
		}
		if s.def != "" {
			out["defaultMode"] = s.def
		}
		json.NewEncoder(w).Encode(out)
	case r.URL.Path == "/api/threads" && r.Method == "POST":
		s.log = append(s.log, "create")
		json.NewEncoder(w).Encode(map[string]any{"id": "t-new", "title": "New Chat"})
	case strings.HasPrefix(r.URL.Path, "/api/threads/"):
		json.NewEncoder(w).Encode(map[string]any{"id": "t-new", "title": "New Chat"})
	default:
		http.NotFound(w, r)
	}
}

func (s *permServer) said() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.log)
}

func permSeed(t *testing.T, s *permServer) (*App, *ui.Tester, func(ok func() bool) bool) {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	t.Setenv("ALMA_DATA_DIR", t.TempDir())
	t.Cleanup(cmpPrefsW.wg.Wait)
	if s.modes == nil {
		s.modes = map[string]string{}
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	a, ts := liveApp()
	a.cmpInit()
	a.client = api.NewClient(srv.URL)
	a.cmp.models = []api.CmpModel{{ProviderID: "c", ProviderName: "Mine", ProviderType: "custom", ID: "m", Name: "Model",
		Capabilities: api.CmpCaps{FunctionCalling: true}}}
	ts.data.Model = "c:m"
	tt := ui.NewTester(a.View, 1280, 820)
	until := func(ok func() bool) bool {
		for range 150 {
			tt.Advance(30 * time.Millisecond)
			tt.Frame()
			if ok() {
				for range 12 { // what opened has settled
					tt.Advance(30 * time.Millisecond)
					tt.Frame()
				}
				return true
			}
			time.Sleep(5 * time.Millisecond)
		}
		return false
	}
	until(func() bool { return a.sb.toolAsks != nil })
	return a, tt, until
}

func permShot(t *testing.T, tt *ui.Tester, name string) {
	dir := os.Getenv("ALMA_SHOTS")
	if dir == "" {
		return
	}
	for _, dark := range []bool{false, true} {
		tt.SetDark(dark)
		for range 20 {
			tt.Advance(50 * time.Millisecond)
			tt.Frame()
		}
		var b bytes.Buffer
		png.Encode(&b, tt.Image())
		os.WriteFile(filepath.Join(dir, name+map[bool]string{false: "-light", true: "-dark"}[dark]+".png"), b.Bytes(), 0o644)
	}
	tt.SetDark(false)
	tt.Frame()
}

// permHas is a label that shows, not one of the message box's.
func permHas(tt *ui.Tester, label string) bool { _, ok := tt.Find(label); return ok }

func permClick(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("%v; texts %q", err, tt.Texts())
	}
}

const (
	permAskTip  = "Ask every time · Click to switch"
	permAutoTip = "Auto mode · Click to switch"
	permFullTip = "Full access (skip prompts) · Click to switch"
)

// A chat's permission mode is a shield in the composer's row, no words
// beside it (X: @LockUrLep): its card picks another, the server is told, and
// the + menu does not repeat it.
func TestComposerPermissionMode(t *testing.T) {
	s := &permServer{asks: true}
	a, tt, until := permSeed(t, s)
	if permHas(tt, "Ask every time") || permHas(tt, "Auto mode") {
		t.Fatal("the shield has words beside it")
	}
	permClick(t, tt, "Add files and more")
	if !until(func() bool { return permHas(tt, "Tools & Skills") }) || permHas(tt, "Permission mode") {
		t.Fatalf("the menu repeats the permission mode: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	until(func() bool { return !permHas(tt, "Tools & Skills") })
	permShot(t, tt, "perm-row")
	permClick(t, tt, permAskTip)
	if !until(func() bool { return permHas(tt, "Only dangerous commands ask") }) {
		t.Fatalf("the shield opened no card: %q", tt.Texts())
	}
	permShot(t, tt, "perm-card")
	permClick(t, tt, "Full access")
	if !until(func() bool { return slices.Contains(s.said(), "mode t1 bypass") }) {
		t.Fatalf("the server heard %q", s.said())
	}
	if !permHas(tt, permFullTip) || permHas(tt, "Full access") || permHas(tt, "Only dangerous commands ask") {
		t.Fatalf("no shield, or the card stayed: %q", tt.Texts())
	}
	permShot(t, tt, "perm-chip")

	// Set on a phone, or by a card's "Allow in This Chat".
	a.cgMode("t1", "auto")
	if !until(func() bool { return permHas(tt, permAutoTip) }) {
		t.Fatalf("the shield did not follow: %q", tt.Texts())
	}
	permClick(t, tt, permAutoTip)
	if !until(func() bool { return permHas(tt, "Ask every time") }) {
		t.Fatalf("the shield did not open its menu: %q", tt.Texts())
	}
	permShot(t, tt, "perm-chip-card")
	permClick(t, tt, "Ask every time")
	if !until(func() bool {
		return slices.Contains(s.said(), "mode t1 ask") && permHas(tt, permAskTip)
	}) {
		t.Fatalf("asking again: server %q, %q", s.said(), tt.Texts())
	}

	// A server that did not take it leaves the chat as it was.
	s.mu.Lock()
	s.fail = true
	s.mu.Unlock()
	a.cgSetMode("t1", "bypass")
	if !until(func() bool { return len(s.said()) == 3 && a.cgModeOf("t1") == "ask" }) {
		t.Fatalf("a refused mode stands: %q", a.cgModeOf("t1"))
	}
}

// Where nothing would ask, or the server knows no modes, none is offered.
func TestComposerPermissionModeNotOffered(t *testing.T) {
	for name, s := range map[string]*permServer{
		"nothing asks":  {modes: map[string]string{"t1": "bypass"}},
		"an old server": {old: true, asks: true},
	} {
		t.Run(name, func(t *testing.T) {
			a, tt, until := permSeed(t, s)
			until(func() bool { return a.sb.toolAsks != nil })
			if permHas(tt, permAskTip) || permHas(tt, permFullTip) {
				t.Fatalf("offered: %q", tt.Texts())
			}
		})
	}
	t.Run("hidden", func(t *testing.T) {
		s := &permServer{asks: true, modes: map[string]string{"t1": "auto"}}
		a, tt, until := permSeed(t, s)
		a.settingsTree = map[string]any{"general": map[string]any{"hiddenFeatures": []any{featPermission}}}
		tt.Invalidate()
		if !until(func() bool { return permHas(tt, permAutoTip) }) {
			t.Fatal("a chat that does not ask must say so all the same")
		}
		a.cgMode("t1", "ask")
		if !until(func() bool { return !permHas(tt, permAutoTip) }) || permHas(tt, permAskTip) {
			t.Fatal("a hidden feature has its shield")
		}
	})
}

// Picked before the chat exists, it is set as the chat is made, before the
// first message, and the next new chat asks again.
func TestComposerPermissionModeNewChat(t *testing.T) {
	s := &permServer{asks: true}
	a, tt, until := permSeed(t, s)
	a.draftModel = "c:m"
	a.newChat()
	until(func() bool { return a.current == "" })
	if !until(func() bool { return permHas(tt, permAskTip) }) {
		t.Fatalf("no shield in a new chat: %q", tt.Texts())
	}
	permClick(t, tt, permAskTip)
	until(func() bool { return permHas(tt, "Only dangerous commands ask") })
	permClick(t, tt, "Auto mode")
	if !until(func() bool { return permHas(tt, permAutoTip) }) || len(s.said()) != 0 {
		t.Fatalf("pending: server %q, %q", s.said(), tt.Texts())
	}
	permShot(t, tt, "perm-new-chat")
	a.cmpCreateAndSend("hello", nil)
	if !until(func() bool { return a.current == "t-new" }) {
		t.Fatal("no chat made")
	}
	if got := s.said(); !slices.Equal(got, []string{"create", "mode t-new auto"}) {
		t.Fatalf("the server heard %q", got)
	}
	if a.cgModeOf("t-new") != "auto" || a.cmpPermMode("") != "ask" {
		t.Fatalf("the chat is %q, the next new one %q", a.cgModeOf("t-new"), a.cmpPermMode(""))
	}
}

// Settings → General → Default permission mode (X: @LockUrLep): a chat with
// no mode of its own stands on it, new ones too, and "Ask" picked by hand is
// a choice like the others.
func TestComposerPermissionDefault(t *testing.T) {
	s := &permServer{asks: true, def: "bypass", modes: map[string]string{"t9": "auto"}}
	a, tt, until := permSeed(t, s)
	if !until(func() bool { return permHas(tt, permFullTip) }) {
		t.Fatalf("the chat does not show the default: %q", tt.Texts())
	}
	if a.cgModeOf("t9") != "auto" {
		t.Fatalf("a chat's own mode: %q", a.cgModeOf("t9"))
	}
	a.cgSetMode("t1", "ask")
	if !until(func() bool { return a.cgModeOf("t1") == "ask" && slices.Equal(s.said(), []string{"mode t1 ask"}) }) {
		t.Fatalf("asking under full access: %q, server %q", a.cgModeOf("t1"), s.said())
	}

	a.draftModel = "c:m"
	a.newChat()
	until(func() bool { return a.current == "" })
	if a.cmpPermMode("") != "bypass" {
		t.Fatalf("a new chat is %q", a.cmpPermMode(""))
	}
	pick := func(label string) {
		t.Helper()
		permClick(t, tt, permFullTip)
		until(func() bool { return permHas(tt, "Tools ask before they run") })
		permClick(t, tt, label)
		until(func() bool { return !permHas(tt, "Tools ask before they run") })
	}
	pick("Full access") // as it is: nothing to set
	if a.cmp.permPending != "" {
		t.Fatalf("pending %q", a.cmp.permPending)
	}
	pick("Ask every time")
	if a.cmpPermMode("") != "ask" || a.cmp.permPending != "ask" {
		t.Fatalf("picked ask, the new chat is %q (%q)", a.cmpPermMode(""), a.cmp.permPending)
	}
	a.cmpCreateAndSend("hello", nil)
	if !until(func() bool { return a.current == "t-new" }) {
		t.Fatal("no chat made")
	}
	if got := s.said(); !slices.Equal(got[1:], []string{"create", "mode t-new ask"}) {
		t.Fatalf("the server heard %q", got)
	}
	if a.cgModeOf("t-new") != "ask" || a.cmpPermMode("") != "bypass" {
		t.Fatalf("the chat is %q, the next new one %q", a.cgModeOf("t-new"), a.cmpPermMode(""))
	}

	s.mu.Lock()
	s.def = "auto"
	s.mu.Unlock()
	a.cgDefault(a.client, "auto")
	if a.cmpPermMode("") != "auto" || a.cgModeOf("t-new") != "ask" {
		t.Fatalf("the default changed: new %q, set to ask %q", a.cmpPermMode(""), a.cgModeOf("t-new"))
	}
}

// Its row in Settings: picked there it is stored; without a server that has
// it, or with everything approved, there is no row.
func TestSettingsDefaultPermissionMode(t *testing.T) {
	h := newSettingsHarness(t, "general", 900)
	has := func() bool { _, ok := h.tt.Find("Default permission mode"); return ok }
	if has() {
		t.Fatal("a row the server knows nothing of")
	}
	h.a.sb.toolDefault = "ask"
	h.tt.Invalidate()
	h.tt.Frame()
	if !has() || !permHas(h.tt, "Tools ask before they run") {
		t.Fatalf("no row: %q", h.tt.Texts())
	}
	permShot(t, h.tt, "settings-default-permission")
	h.a.sw.set(cmpPermDefaultPath, "bypass")
	h.tt.Frame()
	if !permHas(h.tt, "Full access") || !permHas(h.tt, "Tools run without asking") {
		t.Fatalf("picked: %q", h.tt.Texts())
	}
	permShot(t, h.tt, "settings-default-permission-full")
	if permHas(h.tt, "Ask only for high-risk commands") {
		t.Fatal("which commands ask, where none does")
	}
	// The old switch is on: the row says what it does, and a mode picked
	// there takes it off.
	h.a.sw.set(cmpPermDefaultPath, "ask")
	h.a.sw.set(autoApprovePath, true)
	h.tt.Frame()
	if !has() || !permHas(h.tt, "Full access") || permHas(h.tt, "Auto-approve all tool requests") {
		t.Fatalf("everything approved: %q", h.tt.Texts())
	}
	h.a.setPermDefaultMode("auto")
	h.tt.Frame()
	if h.a.sw.on(autoApprovePath) || h.a.sw.str(cmpPermDefaultPath) != "auto" || !permHas(h.tt, "Ask only for high-risk commands") {
		t.Fatalf("auto picked: %q", h.tt.Texts())
	}
}

// What asks before it runs stands in one group: Alma's own chats, then the
// coding agents (X: @LockUrLep).
func TestSettingsToolPermissionsGroup(t *testing.T) {
	h := newSettingsHarness(t, "general", 1400)
	h.a.sb.toolDefault = "ask"
	h.a.sw.set("general.herdrEnabled", true)
	h.tt.Invalidate()
	h.frames(20)
	permShot(t, h.tt, "settings-tool-permissions")
	last := float32(0)
	for _, s := range []string{"Tool permissions", "Default permission mode", "Ask only for high-risk commands",
		"Start coding agents without permission prompts", "Show Herdr permission mode button", "Behavior"} {
		r, ok := h.tt.Find(s)
		if !ok || r.Y <= last {
			t.Fatalf("%q at %v (found %v), after %v: %q", s, r.Y, ok, last, h.tt.Texts())
		}
		last = r.Y
	}
}
