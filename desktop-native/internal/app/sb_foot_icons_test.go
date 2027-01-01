package app

import (
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// footRemote is one other computer, reached over the local network.
type footRemote struct{}

func (footRemote) Info() (string, bool, []herdr.RemoteHost, error) {
	return "t", true, []herdr.RemoteHost{{ID: "pc", Label: "hq"}}, nil
}
func (footRemote) Status(string) (herdr.TunnelStatus, error) {
	return herdr.TunnelStatus{State: herdr.TunnelReady, Route: "direct"}, nil
}
func (footRemote) Connect(string) error   { return nil }
func (footRemote) Reconnect(string) error { return nil }

// footCase is a window whose foot holds what a busy one does: background
// sessions, projects to filter by, the quota, the gem and another computer.
type footCase struct {
	mode    string
	width   float32
	dark    bool
	runs    int // background sessions
	running int // of them at work
	lang    string
	theme   string // a colour scheme's name
}

func newFootCase(t *testing.T, f footCase) (*App, *ui.Tester, func(n int)) {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	prev := i18n.Language()
	if f.lang == "" {
		f.lang = "en"
	}
	i18n.SetLanguage(f.lang)
	t.Cleanup(func() { i18n.SetLanguage(prev) })

	r := New()
	r.post = func(func()) {}
	r.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", footRemote{}, hdsPrefs{})
	r.hds.watched = map[string]bool{}
	r.hds.reg.Refresh()
	r.rc.loaded, r.rc.aligned = true, true
	a, _ := liveApp()
	a.post = r.post
	a.rc.parent, a.rc.host = r, "pc"
	a.client = api.NewClient("http://127.0.0.1:1")
	a.connected = true
	r.rc.kids, r.rc.sel = map[string]*App{"pc": a}, "pc"

	now := time.Now().UTC().Format(time.RFC3339)
	meta := json.RawMessage(`{"personalRun":{"runId":"r","kind":"dispatch","parentThreadId":null}}`)
	for i, title := range []string{"Morning plans", "Fix the login redirect", "Weekly report", "Kyoto trip"} {
		a.threads = append(a.threads, api.Thread{ID: fmt.Sprint("c", i), Title: title, UpdatedAt: now})
	}
	for i := range f.runs {
		id := fmt.Sprint("bg", i)
		a.threads = append(a.threads, api.Thread{ID: id, Title: fmt.Sprint("Nightly check ", i+1), UpdatedAt: now, Metadata: meta})
		if i < f.running {
			a.generating[id] = true
		}
	}
	ws := func(id, name string) api.Workspace { return api.Workspace{ID: id, Name: name, Path: "/w/" + name} }
	a.sbInit()
	a.sb.workspaces = []api.Workspace{ws("w1", "alma"), ws("w2", "magpie")}
	a.sb.smart.loaded = true
	a.sb.quota.from = map[string]*quotaFrom{"": {at: time.Now(), accounts: []api.QuotaAccount{
		quotaAcct("cc", "claude", quotaWin("5 hours", 0)),
		quotaAcct("cx", "codex", quotaWin("7 days", 38)),
		quotaAcct("gm", "agy", quotaWin("Weekly", 4)),
	}}}
	for _, x := range []*App{r, a} {
		x.sidebarMode, x.sidebarShown = f.mode, true
		x.sbInit()
		x.sb.width = f.width
		if f.theme != "" {
			x.settingsTree = map[string]any{"themeConfig": map[string]any{"lightTheme": f.theme, "darkTheme": f.theme}}
			x.rc.settings = x.settingsTree
		}
	}
	a.sbTouch()

	tt := ui.NewTester(r.View, 1180, 760)
	tt.SetScale(2)
	tt.SetDark(f.dark)
	frames := func(n int) {
		for range n {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	frames(30)
	return a, tt, frames
}

func footShot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("ALMA_SHOTS")
	f, err := os.Create(filepath.Join(dir, "foot-"+name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

// footQuota counts the quota's figures shown.
func footQuota(tt *ui.Tester) int {
	n := 0
	for _, s := range []string{"100%", "62%", "96%"} {
		if _, ok := tt.Find(s); ok {
			n++
		}
	}
	return n
}

// The Background sessions pill is an icon at every width and in every mode,
// the size of its neighbours and on their line; its count is in the label
// and tooltip. "Background 53" in words took half of the foot, cut the
// computer's name to its dots and left the quota one figure fewer.
func TestFootBackgroundIsAnIcon(t *testing.T) {
	for _, mode := range []string{"chrono", "project", "gtd", "smart"} {
		for _, w := range []float32{220, 256, 300, 360} {
			t.Run(fmt.Sprintf("%s-%v", mode, w), func(t *testing.T) {
				_, tt, frames := newFootCase(t, footCase{mode: mode, width: w, runs: 53})
				bg := tt.FindAll("Background 53")
				if len(bg) != 1 { // its label; a second one is the words drawn
					t.Fatalf("Background 53 is there %d times, want the icon's label alone: %q", len(bg), tt.Texts())
				}
				b := bg[0]
				if b.W != iconBtn || b.H != iconBtn {
					t.Errorf("the icon's button is %v×%v, want %v×%v", b.W, b.H, iconBtn, iconBtn)
				}
				// The row: More, Background, the scope, … the computer.
				more, _ := tt.Find("More")
				scope, ok := tt.Find("Workspaces and projects")
				host, ok2 := tt.Find("hq")
				if !ok || !ok2 {
					t.Fatalf("scope %v, computer %v: %q", ok, ok2, tt.Texts())
				}
				for _, r := range []ui.Rect{more, scope} {
					if r.W != b.W || r.H != b.H || r.Y != b.Y {
						t.Errorf("a neighbour is %+v, the icon %+v", r, b)
					}
				}
				if g, h := b.X-more.X-more.W, scope.X-b.X-b.W; g != h || g != footGap {
					t.Errorf("gaps %v and %v, want %v", g, h, footGap)
				}
				if host.X < scope.X+scope.W || host.X+host.W > w {
					t.Errorf("the computer is at %v–%v, in a sidebar %v wide with icons to %v", host.X, host.X+host.W, w, scope.X+scope.W)
				}
				if host.W < 55 { // its icon, "hq" and the chevron, whole
					t.Errorf("the computer's button is squeezed to %v", host.W)
				}
				if want := map[float32]int{220: 0, 256: 1, 300: 2, 360: 3}[w]; footQuota(tt) < want {
					t.Errorf("%d figures of the quota, want %d at least", footQuota(tt), want)
				}

				// The count shows under the pointer, and the list on a click.
				tt.Move(b.X+b.W/2, b.Y+b.H/2)
				frames(60)
				if n := len(tt.FindAll("Background 53")); n != 2 {
					t.Errorf("hovered: Background 53 is there %d times, want the label and its tooltip", n)
				}
				if err := tt.Click("Background 53"); err != nil {
					t.Fatal(err)
				}
				frames(30)
				if !tt.HasText("Background sessions") || !tt.HasText("Nightly check 1") {
					t.Errorf("a click did not open the list: %q", tt.Texts())
				}
				if r := tt.FindAll("Background 53"); len(r) == 0 || r[0] != b {
					t.Errorf("open, the button went from %+v to %+v", b, r)
				}
			})
		}
	}
}

// At work, the icon has a dot and says how many in its label; the foot is
// laid out just as at rest.
func TestFootBackgroundRunning(t *testing.T) {
	a, rest, _ := newFootCase(t, footCase{mode: "smart", width: 260, runs: 53})
	b0, _ := rest.Find("Background 53")
	h0, _ := rest.Find("hq")
	_, tt, _ := newFootCase(t, footCase{mode: "smart", width: 260, runs: 53, running: 2})
	b, ok := tt.Find("Background 53 · 2 running")
	if !ok || b != b0 {
		t.Fatalf("running: %v %+v, at rest %+v; %q", ok, b, b0, tt.Texts())
	}
	if h, _ := tt.Find("hq"); h != h0 {
		t.Errorf("the computer moved from %+v to %+v", h0, h)
	}
	// The dot lights pixels at the button's corner.
	at := func(tt *ui.Tester) (n int) {
		img := tt.Image()
		for y := b.Y + 2; y < b.Y+8; y += 0.5 {
			for x := b.X + b.W - 8; x < b.X+b.W-2; x += 0.5 {
				if img.At(int(x*2), int(y*2)) != img.At(int((b.X+1)*2), int((b.Y+b.H/2)*2)) {
					n++
				}
			}
		}
		return n
	}
	if r, d := at(rest), at(tt); d < r+40 {
		t.Errorf("no dot: %d pixels at the corner at rest, %d running", r, d)
	}
	// A chat of the main list at work is not a background session.
	a.generating["c0"] = true
	if n := a.bgRunning(a.bgRunList()); n != 0 {
		t.Errorf("%d background sessions at work, want none", n)
	}
}

// The foot's room is counted by the icon, whatever the count or language.
func TestFootBackgroundRoom(t *testing.T) {
	need := func(f footCase) (float32, float32) {
		f.mode, f.width = "chrono", 260
		a, _, _ := newFootCase(t, f)
		fit := a.sb.foot[sbFootKey{6.5, 9.7}]
		if fit == nil {
			t.Fatalf("no footer: %v", a.sb.foot)
		}
		return fit.last, fit.icons
	}
	none, noneI := need(footCase{})
	one, oneI := need(footCase{runs: 1})
	if one-none != footGap+iconBtn || oneI-noneI != footGap+iconBtn {
		t.Errorf("Background sessions take %v (icons alone %v), want %v", one-none, oneI-noneI, footGap+iconBtn)
	}
	for _, f := range []footCase{{runs: 1500}, {runs: 53, running: 7}, {runs: 53, lang: "ru"}, {runs: 53, lang: "zh"}} {
		if n, i := need(f); n != one || i != oneI {
			t.Errorf("%+v: the foot needs %v (icons %v), with one session %v (%v)", f, n, i, one, oneI)
		}
	}
}

// TestFootShots draws the foot in every mode, light and dark, for a look
// (ALMA_SHOTS).
func TestFootShots(t *testing.T) {
	if os.Getenv("ALMA_SHOTS") == "" {
		t.Skip("ALMA_SHOTS not set")
	}
	for _, th := range []string{"win98", "winxp", "longhorn"} {
		_, tt, _ := newFootCase(t, footCase{mode: "smart", width: 300, runs: 53, running: 2, theme: th})
		footShot(t, tt, th)
		w3Cur = w3State{}
	}
	for _, mode := range []string{"chrono", "project", "gtd", "smart"} {
		for _, dark := range []bool{false, true} {
			for _, w := range []float32{220, 260, 360} {
				for _, running := range []int{0, 2} {
					name := fmt.Sprintf("%s-%s-%v-%d", mode, map[bool]string{false: "light", true: "dark"}[dark], w, running)
					_, tt, frames := newFootCase(t, footCase{mode: mode, width: w, dark: dark, runs: 53, running: running})
					footShot(t, tt, name)
					if mode != "smart" || w != 360 || running == 0 {
						continue
					}
					for _, l := range []string{"Background 53 · 2 running", "Background 53"} { // now, and as it was
						if r, ok := tt.Find(l); ok {
							tt.Move(r.X+r.W/2, r.Y+r.H/2)
							frames(60)
							footShot(t, tt, name+"-hover")
							tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
							frames(30)
							footShot(t, tt, name+"-open")
							tt.Key(0, ui.KeyEscape)
							if m, ok := tt.Find("More"); ok {
								tt.Move(m.X+m.W/2, m.Y+m.H/2)
							}
							frames(30)
							footShot(t, tt, name+"-more")
							break
						}
					}
				}
			}
		}
	}
}
