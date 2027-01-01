package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// rcbPump runs posted UI work and frames, as the window's loop does.
type rcbPump struct{ ch chan func() }

func (p *rcbPump) post(fn func()) { p.ch <- fn }

func (p *rcbPump) drain(tt *ui.Tester, d time.Duration) {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		select {
		case fn := <-p.ch:
			fn()
		case <-time.After(8 * time.Millisecond):
			tt.Frame()
		}
	}
}

// rcBrowseApp is this computer's App showing a remote computer's chat
// (served by rcServer) in Project mode, on the new-chat page.
func rcBrowseApp(t *testing.T) (*App, *App, *ui.Tester, *rcbPump) {
	t.Helper()
	dir, _ := os.MkdirTemp("", "rcbrowse")
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(dir, "prefs.json"))
	p := &rcbPump{ch: make(chan func(), 1024)}
	r := New()
	r.post = p.post
	r.threadsReady, r.connected = true, true
	r.sidebarMode = "project"
	r.sidebarShown = true
	r.rc.loaded = true
	k := New()
	k.rc.parent, k.rc.host = r, "pc"
	k.post = p.post
	k.client, _ = rcServer(t, nil)
	k.threadsReady, k.connected = true, true
	k.sidebarShown = true
	k.cmp.models = []api.CmpModel{{ProviderID: "p", ProviderName: "P", ProviderType: "openai", ID: "m", Name: "M",
		Capabilities: api.CmpCaps{FunctionCalling: true}}}
	k.defaultModel = "p:m"
	r.rc.kids = map[string]*App{"pc": k}
	r.rc.sel = "pc"
	tt := ui.NewTester(r.View, 1280, 820)
	p.drain(tt, 300*time.Millisecond)
	if r.rcFront() != k {
		t.Fatal("the remote chat is not the one shown")
	}
	return r, k, tt, p
}

func rcbClickLast(t *testing.T, tt *ui.Tester, s string) {
	t.Helper()
	fs := tt.FindAll(s)
	if len(fs) == 0 {
		t.Fatalf("no %q on screen: %v", s, tt.Texts())
	}
	f := fs[len(fs)-1]
	tt.ClickAt(f.X+f.W/2, f.Y+f.H/2)
}

// rcbBrowsing waits for the remote folder browser to list the remote
// computer's home.
func rcbBrowsing(t *testing.T, k *App, tt *ui.Tester, p *rcbPump) {
	t.Helper()
	p.drain(tt, 600*time.Millisecond)
	if !k.rcb.open || !tt.HasText("Choose a folder") || !tt.HasText("proj") || k.rcb.at.Path != "/home/u" {
		t.Fatalf("no remote folder browser: open=%v at=%q err=%q texts=%v", k.rcb.open, k.rcb.at.Path, k.rcb.err, tt.Texts())
	}
}

// Project mode's Add Project, on a remote computer's chat, opens the
// folder browser of that computer.
func TestRcAddProjectBrowsesTheRemoteComputer(t *testing.T) {
	_, k, tt, p := rcBrowseApp(t)
	// The PROJECTS header's folder-plus.
	if err := tt.Click(i18n.T("workspace.selectDirectory", "Add project")); err != nil {
		t.Fatalf("click Add Project: %v (%v)", err, tt.Texts())
	}
	rcbBrowsing(t, k, tt, p)
}

// New chat → + → Select Project → Select Directory..., on a remote
// computer's chat, opens that computer's folder browser too.
func TestRcSelectDirectoryBrowsesTheRemoteComputer(t *testing.T) {
	_, k, tt, p := rcBrowseApp(t)
	if err := tt.Click(i18n.T("chat.addMenu", "Add files and more")); err != nil {
		t.Fatalf("click +: %v (%v)", err, tt.Texts())
	}
	p.drain(tt, 400*time.Millisecond)
	if err := tt.Click(i18n.T("workspace.selectWorkspace", "Select project")); err != nil {
		t.Fatalf("click Select Project: %v (%v)", err, tt.Texts())
	}
	p.drain(tt, 400*time.Millisecond)
	rcbClickLast(t, tt, i18n.T("workspace.selectDirectory", "Select directory…")) // the card's footer
	rcbBrowsing(t, k, tt, p)
}
