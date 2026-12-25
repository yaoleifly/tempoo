package app

import (
	"log"
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// Another Alma window, each on a chat of its own: one per display or
// desktop space, or two chats side by side with their own panels
// (Discord: Kayphoon). The window is a whole App of its own, on the same
// server: its own chat socket and settings sync. What exists once per
// computer stays with the first window — the in-app browser and plugin
// hosts, herdr, updates, screen capture, Appshots — so a second window
// neither registers them twice nor takes them away when it closes.
type nwState struct {
	parent *App          // the first window's App; nil there
	kids   map[*App]bool // on the first window: the others
	// scope is this window's project filter and workspace pick, on a
	// window opened after the first: it starts as its opener's and is not
	// saved, so one window can keep to project A while another shows B
	// (Discord: jym). The first window's are ux39Scope/ux72Active, saved.
	scope *nwScope
}

type nwScope struct{ project, space string }

// nwScopeGet is a's project filter (ux39) and workspace pick (ux72).
func (a *App) nwScopeGet() (project, space string) {
	if a.nw.scope != nil {
		return a.nw.scope.project, a.nw.scope.space
	}
	if !ux39Loaded {
		ux39Loaded = true
		ux39Scope, _ = cvLocalGet(ux39Key)
	}
	if !ux72Loaded {
		ux72Loaded = true
		ux72Active, _ = cvLocalGet(ux72Key)
	}
	return ux39Scope, ux72Active
}

// nwScopeSet sets them; only the first window's are saved.
func (a *App) nwScopeSet(project, space string) {
	if a.nw.scope != nil {
		a.nw.scope.project, a.nw.scope.space = project, space
		return
	}
	if old, _ := a.nwScopeGet(); old != project {
		cvLocalSet(ux39Key, project)
	}
	if _, old := a.nwScopeGet(); old != space {
		cvLocalSet(ux72Key, space)
	}
	ux39Loaded, ux39Scope = true, project
	ux72Loaded, ux72Active = true, space
}

// nwIAppWindow is Lucide's app-window.
var nwIAppWindow = lucide(`<rect x="2" y="4" width="20" height="16" rx="2"/><path d="M10 4v4"/><path d="M2 8h20"/><path d="M6 4v4"/>`)

// nwRoot is the first window's App.
func (a *App) nwRoot() *App {
	if a.nw.parent != nil {
		return a.nw.parent
	}
	return a
}

// nwExtra is whether a is a window opened after the first.
func (a *App) nwExtra() bool { return a.nw.parent != nil }

// nwCan is whether a can open another window: not from Quick Chat, nor
// from the Alma side of another computer, whose chats this server
// doesn't have.
func (a *App) nwCan() bool { return !a.qwQuickChat() && a.rc.parent == nil }

// nwOpen opens another window on thread id ("" = a new chat).
func (a *App) nwOpen(id string) {
	if !a.nwCan() {
		return
	}
	r := a.nwRoot()
	if r.client == nil {
		a.showToast(i18n.T("common.loading", "Loading..."))
		return
	}
	k := New()
	k.nw.parent = r
	k.post = r.post
	k.themeSetting = r.themeSetting
	k.settingsTree = r.settingsTree
	k.sidebarMode = r.sidebarMode
	k.sidebarShown = r.sidebarShown
	k.sidebarWidth = r.sidebarWidth
	k.sb.width = r.sb.width
	pr, sp := a.nwScopeGet()
	k.nw.scope = &nwScope{project: pr, space: sp}
	if r.nw.kids == nil {
		r.nw.kids = map[*App]bool{}
	}
	r.nw.kids[k] = true
	if nwNewWindow != nil { // nil in tests
		win := nwNewWindow(nwOptions(k, a.win))
		if win == nil {
			delete(r.nw.kids, k)
			k.Close()
			return
		}
		// Attached before Connect: the socket's callbacks then reach the
		// UI thread through the window.
		k.Attach(win)
		win.OnClosed(func() {
			k.Close()
			delete(r.nw.kids, k)
		})
		defer func() { win.Show(); win.Focus() }()
	}
	k.Connect(r.client.Base)
	if id != "" {
		// After Connect's own update, which sets the client: entered
		// then, the chat is fetched at once.
		k.update(func() { k.navigate(id) })
	}
}

// nwNewWindow makes the window; a test leaves it nil.
var nwNewWindow = func(o mygo.WindowOptions) *mygo.Window {
	defer func() {
		if e := recover(); e != nil {
			log.Printf("new window: %v", e)
		}
	}()
	return mygo.NewWindow(o)
}

// nwOptions are main.go's window options, 30 points down and right of
// the window it was opened from, so the new one doesn't hide it exactly.
func nwOptions(k *App, from *mygo.Window) mygo.WindowOptions {
	o := mygo.WindowOptions{
		Title:                "Tempoo",
		Width:                1200,
		Height:               800,
		MinWidth:             500, // as main.go
		MinHeight:            600,
		TitleBarStyle:        mygo.TitleBarHidden,
		TrafficLightPosition: &mygo.Point{X: 19, Y: 21},
		HideWindowButtons:    runtime.GOOS != "darwin",
		BackgroundColor:      k.WindowBackground(),
		CornerRadius:         VbWindowCornerRadius(),
		Vibrancy:             VbMainVibrancy(),
		Content:              ui.View(k.View),
	}
	if from != nil && !from.IsDestroyed() {
		b := from.Bounds()
		o.Width, o.Height = b.Width, b.Height
		o.X, o.Y = b.X+30, b.Y+30
	}
	return o
}

// nwCloseKids closes the other windows with the first.
func (a *App) nwCloseKids() {
	for k := range a.nw.kids {
		if k.win != nil && !k.win.IsDestroyed() {
			k.win.Close() // OnClosed closes k
			continue
		}
		delete(a.nw.kids, k)
		k.Close()
	}
}

// nwWindowFor is the window a notification about thread id opens it in:
// one already on it, else one keeping to its project, else one listing
// every project, else a. With project A in the first window and B in a
// New Window, a notification from A opened in the B window, the one that
// raised it, and moved that window over to A (Discord: jym).
func (a *App) nwWindowFor(id string) *App {
	r := a.nwRoot()
	wins := []*App{a}
	if r != a {
		wins = append(wins, r)
	}
	for k := range r.nw.kids {
		if k != a {
			wins = append(wins, k)
		}
	}
	for _, w := range wins {
		if w.current == id {
			return w
		}
	}
	var all *App
	for _, w := range wins {
		t := w.threadByID(id)
		if t == nil {
			continue
		}
		scope := w.ux39ScopeKey()
		if scope == "" {
			if all == nil {
				all = w
			}
			continue
		}
		if !w.ux39Out(t, scope) {
			return w
		}
	}
	if all != nil {
		return all
	}
	return a
}

// nwOpenThread brings the window for thread id (nwWindowFor) forward on
// it, for a notification's click.
func (a *App) nwOpenThread(id string) {
	w := a.nwWindowFor(id)
	open := func() {
		w.menusShowWindow()
		w.navigate(id)
		w.ntFollowThread(id) // nt_follow.go
	}
	if w == a {
		open()
		return
	}
	w.update(open)
}
