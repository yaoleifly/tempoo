package app

// Plugin panels: a plugin's own page, shown as a tab of the side dock
// (electron/plugins/panelManager.ts, Discord: fan). The server sends every
// panel with its page (plugin_panels_update) and asks to show, close or
// message one; the page answers through window.alma, which plpDoc puts into
// it, and its messages go back over the same socket.
//
// The panels belong to the server, so the first window's App keeps the one
// list; each window keeps its own tabs and pages.

import (
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	plpTabPrefix = "plugin:" // a panel's tab id in the dock: this, then its id
	plpWaitMax   = 1000      // messages kept for a page that isn't ready; the oldest go first
)

type plpState struct {
	off bool // this App hosts no panels (a prompt app's window)

	// the first window's
	panels []api.BrPlPanel
	wait   map[string][]json.RawMessage // messages for panels no window has a page of yet

	// each window's
	tabs    []string           // the panels with a tab, in the order they were shown
	webs    map[string]*plpWeb // their pages, kept until the panel goes
	last    string             // the dock's last tab that isn't a panel's
	opened  string             // the panel the dock was opened for
	closing string             // it closes with the dock, once that is out of sight
	pal     theme.Palette      // the theme the pages have, and its CSS
	css     string
}

// plpWeb is one window's page of a panel.
type plpWeb struct {
	a     *App
	id    string
	w     *apWeb
	inst  string // the panel and the page it shows
	html  string
	gen   int  // counts the documents loaded
	ready bool // the document's bridge has answered
	wait  []json.RawMessage
	asked atomic.Bool // a drain is on its way to the page

	mu      sync.Mutex
	out     []json.RawMessage // on their way to the page, in one go
	posting bool
}

func plpTabPanel(tab string) (id string, ok bool) { return strings.CutPrefix(tab, plpTabPrefix) }

func (a *App) plpPanel(id string) *api.BrPlPanel {
	ps := a.nwRoot().plp.panels
	for i := range ps {
		if ps[i].ID == id {
			return &ps[i]
		}
	}
	return nil
}

// plpWindows are the windows on this server, the first one first.
func (a *App) plpWindows() []*App {
	r := a.nwRoot()
	out := []*App{r}
	for k := range r.nw.kids {
		out = append(out, k)
	}
	return out
}

// plpRedraw redraws the windows opened after the first, which update
// doesn't reach.
func (a *App) plpRedraw() {
	for _, w := range a.plpWindows()[1:] {
		if w.win != nil {
			w.win.Invalidate()
		}
	}
}

// ---- the server's frames ----

// plpHandle takes the panels' frames (f2PlHandle's default). UI thread.
func (a *App) plpHandle(ev api.Event) {
	if a.plp.off || a.qwQuickChat() {
		return // their Apps have a channel of their own; the main window's shows it
	}
	var d struct {
		Panels  []api.BrPlPanel `json:"panels"`
		ID      string          `json:"id"`
		Toggle  bool            `json:"toggle"`
		Message json.RawMessage `json:"message"`
	}
	switch ev.Type {
	case "plugin_panels_update", "plugin_panel_show", "plugin_panel_hide", "plugin_panel_message":
	default:
		return
	}
	if err := json.Unmarshal(ev.Data, &d); err != nil {
		log.Printf("plugin panels: %s: %v", ev.Type, err)
		return
	}
	switch ev.Type {
	case "plugin_panels_update":
		a.plpUpdate(d.Panels)
	case "plugin_panel_show":
		a.plpShow(d.ID, d.Toggle)
	case "plugin_panel_hide":
		for _, w := range a.plpWindows() {
			w.plpCloseTab(d.ID)
		}
	case "plugin_panel_message":
		if len(d.Message) == 0 {
			d.Message = json.RawMessage("null")
		}
		a.plpDeliver(d.ID, d.Message)
		return // nothing of ours to redraw
	}
	a.plpRedraw()
}

// plpUpdate takes the whole list. A panel that is still the same keeps its
// page, so a socket that dropped and came back loses nothing on screen.
func (a *App) plpUpdate(panels []api.BrPlPanel) {
	r := a.nwRoot()
	old := r.plp.panels
	r.plp.panels = panels
	for i := range old {
		if a.plpPanel(old[i].ID) != nil {
			continue
		}
		delete(r.plp.wait, old[i].ID)
		for _, w := range a.plpWindows() {
			w.plpDropTab(old[i].ID)
			if pw := w.plp.webs[old[i].ID]; pw != nil {
				pw.w.destroy()
				delete(w.plp.webs, old[i].ID)
			}
		}
	}
	for i := range panels {
		for _, w := range a.plpWindows() {
			if pw := w.plp.webs[panels[i].ID]; pw != nil {
				pw.load(&panels[i])
			}
		}
	}
}

// plpReset drops every panel: another backend's plugins.
func (a *App) plpReset() {
	if a.plp.off || a.qwQuickChat() {
		return
	}
	a.plpUpdate(nil)
	a.plpRedraw()
}

// plpClose drops this window's pages with the window.
func (a *App) plpClose() {
	for _, pw := range a.plp.webs {
		pw.w.destroy()
	}
	a.plp = plpState{off: true}
}

// plpTarget is the window a panel opens in: the one in front, else the
// first.
func (a *App) plpTarget() *App {
	ws := a.plpWindows()
	for _, w := range ws[1:] {
		if w.win != nil && w.win.IsFocused() {
			return w
		}
	}
	return ws[0]
}

// plpShow opens a panel's tab, or with toggle closes the one on screen.
func (a *App) plpShow(id string, toggle bool) {
	pn := a.plpPanel(id)
	if pn == nil {
		return
	}
	t := a.plpTarget()
	s := t.artS()
	tab := plpTabPrefix + id
	dock := t.artOwner() != ""
	if toggle && dock && s.open && s.tab == tab {
		t.plpCloseTab(id)
		return
	}
	if t.plp.closing == id {
		t.plp.closing = ""
	}
	if !slices.Contains(t.plp.tabs, id) {
		t.plp.tabs = append(t.plp.tabs, id)
	}
	if !dock {
		// The dock is a conversation's: the new-chat page has none.
		t.showToast(i18n.T("plugins.panelNeedsChat", "Open a conversation first: {{title}} shows beside it", "title", pn.Title))
		return
	}
	if _, plug := plpTabPanel(s.tab); !plug {
		t.plp.last = s.tab
	}
	if !s.open {
		t.plp.opened = id
	}
	t.plpKeepTab(s)
	t.artOpen(tab)
}

// plpKeepTab keeps a panel's tab open through a workspace bind that is on
// its way, which would put the workspace's saved tab in its place.
func (a *App) plpKeepTab(s *artState) {
	if s.binding || s.wsID == "" || s.threadID != a.artThread() {
		s.keepTab = true
	}
}

// ---- tabs ----

// plpCloseTab closes a panel's tab: back to the tab before it, or the dock
// closes when it was opened for the panel. The page stays as it is for the
// next time.
func (a *App) plpCloseTab(id string) {
	s := a.artS()
	if s.open && s.tab == plpTabPrefix+id && a.plp.opened == id {
		// The tab goes once the dock is out of sight (plpDockFrame):
		// another tab's contents would flash while it slides away.
		a.plp.closing = id
		a.artSetOpen(false)
		return
	}
	a.plpDropTab(id)
}

func (a *App) plpDropTab(id string) {
	a.plp.tabs = slices.DeleteFunc(a.plp.tabs, func(t string) bool { return t == id })
	s := a.artS()
	if s.tab != plpTabPrefix+id {
		return
	}
	if s.open && a.plp.opened == id {
		a.artSetOpen(false)
	}
	a.artSetTab(a.plpBackTab(s))
}

// plpBackTab is the tab to show once a panel's is gone.
func (a *App) plpBackTab(s *artState) string {
	if t := a.plp.last; artKnownTab(t) && (!s.hd || artHdTab(t)) {
		return t
	}
	return artTabFiles
}

// plpDockFrame works out the dock's panel tabs, before the dock or the
// title strip's tools list them.
func (a *App) plpDockFrame(c *ui.Context, s *artState) {
	if id := a.plp.closing; id != "" && (s.open || !s.contentVisible) {
		a.plp.closing = ""
		a.plpDropTab(id)
		c.Invalidate() // the title strip is drawn before the dock
	}
	s.pluginTabs = s.pluginTabs[:0]
	for _, id := range a.plp.tabs {
		if pn := a.plpPanel(id); pn != nil {
			s.pluginTabs = append(s.pluginTabs, artTab{id: plpTabPrefix + id, label: pn.Title, icon: plpSVG(pn.Icon)})
		}
	}
	id, plug := plpTabPanel(s.tab)
	if plug && !slices.ContainsFunc(s.pluginTabs, func(t artTab) bool { return t.id == s.tab }) {
		// A tab remembered from before (a session, an update's restart).
		a.artSetTab(a.plpBackTab(s))
		plug = false
	}
	if s.open {
		if !plug {
			a.plp.last = s.tab
		}
		if !plug || id != a.plp.opened {
			a.plp.opened = "" // used for something else since
		}
	}
}

// plpTabMenu is a panel tab's right-click menu.
func (a *App) plpTabMenu(b ui.Element, tab string) {
	id, ok := plpTabPanel(tab)
	if !ok {
		return
	}
	b.ContextMenu(func(m *ui.Menu) {
		if m.Item(i18n.T("artifactsUi.closeTab", "Close tab")).Chosen() {
			a.plpCloseTab(id)
		}
	})
}

const plpTabXW = 4.875 + 13 // the close button in a labelled tab, with its gap

// plpTabX is a labelled panel tab's close button, shown on the open tab
// and under the pointer. It reports a click.
func plpTabX(c *ui.Context, p *theme.Palette, show bool) bool {
	x := ui.ButtonBase(c.Key("x")).Size(13, 13).Shrink(0).Radius(3.25).Justify(ui.Center).AlignItems(ui.Center).
		Label(i18n.T("artifactsUi.closeTab", "Close tab"))
	if !show && !x.Hovered() {
		x.Opacity(0)
	}
	if x.Hovered() {
		x.Background(p.MutedForeground.Alpha(0.2))
	}
	x.Children(func() { ui.Icon(c, bpIX).Size(9.75, 9.75).TextColor(p.MutedForeground) })
	return x.Clicked()
}

// plpDockTab is a panel's tab: its page, filling the dock.
func (a *App) plpDockTab(c *ui.Context, p *theme.Palette, s *artState) {
	id, _ := plpTabPanel(s.tab)
	pn := a.plpPanel(id)
	if pn == nil {
		return
	}
	if a.plp.css == "" || a.plp.pal != *p {
		a.plp.pal, a.plp.css = *p, plpThemeCSS(p)
	}
	pw := a.plpWebFor(pn)
	if pw.w.failed {
		apErrorState(c, p, "Failed to render")
		return
	}
	pw.w.set("theme", plpThemeJS(a.plp.css)) // in place: the page keeps its state
	ui.Column(c.Key("plp-" + id)).Grow(1).FillWidth().MinHeight(0).Children(func() {
		pw.w.build(c, p.Background)
	})
}

// ---- the page ----

// plpWebFor is this window's page of a panel, made the first time it is
// drawn. It takes what the plugin has said to the panel until now.
func (a *App) plpWebFor(pn *api.BrPlPanel) *plpWeb {
	if pw := a.plp.webs[pn.ID]; pw != nil {
		return pw
	}
	pw := &plpWeb{a: a, id: pn.ID}
	pw.w = &apWeb{a: a, q: make(chan func(*mygo.WebView), 64), done: make(chan struct{}), applied: map[string]string{}}
	pw.w.onTitle, pw.w.onLoad = pw.drain, pw.drain
	if a.plp.webs == nil {
		a.plp.webs = map[string]*plpWeb{}
	}
	a.plp.webs[pn.ID] = pw
	if a.win != nil {
		pw.w.create()
	}
	pw.load(pn)
	r := a.nwRoot()
	pw.wait = r.plp.wait[pn.ID]
	delete(r.plp.wait, pn.ID)
	return pw
}

// load shows pn's page, unless the window shows it already.
func (pw *plpWeb) load(pn *api.BrPlPanel) {
	if pw.gen > 0 && pw.inst == pn.Instance && pw.html == pn.HTML {
		return
	}
	pw.inst, pw.html = pn.Instance, pn.HTML
	pw.gen++
	pw.ready, pw.wait = false, nil // what waited was for the page before
	pw.mu.Lock()
	pw.out = nil
	pw.mu.Unlock()
	pw.w.loadHTML(plpDoc(pn.HTML, pw.a.plp.css, pw.gen), time.Now())
}

// plpDeliver gives a plugin's message to every page of its panel.
func (a *App) plpDeliver(id string, msg json.RawMessage) {
	if a.plpPanel(id) == nil {
		return
	}
	n := 0
	for _, w := range a.plpWindows() {
		if pw := w.plp.webs[id]; pw != nil {
			n++
			if pw.ready {
				pw.post(msg)
			} else {
				pw.wait = plpWaitAdd(pw.wait, msg)
			}
		}
	}
	if n == 0 {
		r := a.nwRoot()
		if r.plp.wait == nil {
			r.plp.wait = map[string][]json.RawMessage{}
		}
		r.plp.wait[id] = plpWaitAdd(r.plp.wait[id], msg)
	}
}

func plpWaitAdd(q []json.RawMessage, m json.RawMessage) []json.RawMessage {
	if len(q) >= plpWaitMax {
		q = slices.Delete(q, 0, len(q)-plpWaitMax+1)
	}
	return append(q, m)
}

// post gives the page messages, in order: those that come while it is busy
// go together.
func (pw *plpWeb) post(msgs ...json.RawMessage) {
	pw.mu.Lock()
	pw.out = append(pw.out, msgs...)
	on := pw.posting
	pw.posting = true
	pw.mu.Unlock()
	if on {
		return
	}
	pw.w.do(func(v *mygo.WebView) {
		pw.mu.Lock()
		q := pw.out
		pw.out, pw.posting = nil, false
		pw.mu.Unlock()
		if len(q) == 0 {
			return
		}
		list, err := json.Marshal(q)
		if err == nil {
			// As a string the page parses: a literal would give
			// "__proto__" its meaning in a script.
			var lit []byte
			if lit, err = json.Marshal(string(list)); err == nil {
				_, err = v.Page().Eval("window.__alma.deliver(" + string(lit) + ")")
			}
		}
		if err != nil {
			log.Printf("plugin panel %s: message: %v", pw.id, err)
		}
	})
}

// drain takes what the page has posted. The page rings by changing its
// title, and a load asks once more, for a page that set a title of its own
// over the ring.
func (pw *plpWeb) drain() {
	if !pw.asked.CompareAndSwap(false, true) {
		return
	}
	pw.w.do(func(v *mygo.WebView) {
		pw.asked.Store(false)
		res, err := v.Page().Eval("window.__alma ? window.__alma.drain() : null")
		m, _ := res.(map[string]any)
		if err != nil || m == nil {
			return // no document yet
		}
		gen, _ := m["gen"].(float64)
		msgs, _ := m["msgs"].([]any)
		cur := make(chan bool, 1)
		pw.a.update(func() { cur <- pw.answered(int(gen)) })
		select {
		case ok := <-cur:
			if !ok {
				return // a page replaced since
			}
		case <-pw.w.done:
			return
		}
		for _, s := range msgs {
			if s, ok := s.(string); ok {
				pw.a.plpSend(pw.id, s)
			}
		}
	})
}

// answered is the bridge of document gen answering: from the first time,
// the page takes messages. False for a document replaced since. UI thread.
func (pw *plpWeb) answered(gen int) bool {
	if gen != pw.gen || pw.w.gone {
		return false
	}
	if !pw.ready {
		pw.ready = true
		if len(pw.wait) > 0 {
			pw.post(pw.wait...)
			pw.wait = nil
		}
	}
	return true
}

// plpSend sends the plugin a message its page posted, JSON text. Not on the
// UI thread.
func (a *App) plpSend(id, msg string) {
	r := a.nwRoot()
	brPlMu.Lock()
	var sock *api.Socket
	if ch := brPlChannels[r]; ch != nil {
		sock = ch.sock
	}
	brPlMu.Unlock()
	var err error = api.ErrNotConnected
	if sock != nil && r.ctx != nil {
		err = sock.Send(r.ctx, "plugin_panel_message", map[string]any{"id": id, "message": json.RawMessage(msg)})
	}
	if err != nil && (r.ctx == nil || r.ctx.Err() == nil) {
		log.Printf("plugin panel %s: the page's message was lost: %v", id, err)
	}
}

var (
	plpHeadRe    = lazyre.New(`(?i)<head(\s[^>]*)?>`)
	plpHTMLRe    = lazyre.New(`(?i)<html(\s[^>]*)?>`)
	plpDoctypeRe = lazyre.New(`(?i)<!doctype[^>]*>`)
)

// plpBaseStyle comes before the page's own styles, which win over it.
const plpBaseStyle = `<style>
body { margin: 0; background: var(--alma-background); color: var(--alma-foreground); font: 13px/1.5 -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, 'Helvetica Neue', Arial, sans-serif; }
</style>`

// plpDoc is a panel's document: the plugin's, or its fragment in a body,
// with the theme's variables and window.alma ahead of its own scripts.
func plpDoc(html, theme string, gen int) string {
	head := "<style id=\"alma-theme\">" + theme + "</style>\n" + plpBaseStyle + "\n<script>" + fmt.Sprintf(plpBridge, gen) + "</script>\n"
	for _, re := range []*lazyre.Regexp{plpHeadRe, plpHTMLRe, plpDoctypeRe} {
		if at := re.FindStringIndex(html); at != nil {
			return html[:at[1]] + "\n" + head + html[at[1]:]
		}
	}
	return "<!DOCTYPE html>\n<html>\n<head>\n" + head + "<meta charset=\"utf-8\">\n" +
		"<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n" +
		"<style>body { padding: 12px; }</style>\n</head>\n<body>\n" + html + "\n</body>\n</html>"
}

// plpBridge is window.alma. What the page posts waits in it for the app,
// which the changed title tells to come and get it (an untrusted page has no
// other way out); what the plugin posts waits for the first handler.
const plpBridge = `(function () {
  var gen = %d, out = [], bell = 0, inbox = [], handlers = [];
  function ring() { document.title = 'ap:q' + ++bell; }
  function flush() {
    while (inbox.length && handlers.length) {
      var m = inbox.shift();
      handlers.slice().forEach(function (h) { try { h(m); } catch (e) { console.error(e); } });
    }
  }
  Object.defineProperty(window, '__alma', { value: {
    drain: function () { var msgs = out; out = []; return { gen: gen, msgs: msgs }; },
    deliver: function (s) { inbox = inbox.concat(JSON.parse(s)); flush(); }
  } });
  window.alma = {
    postMessage: function (m) { var s = JSON.stringify(m); out.push(s === undefined ? 'null' : s); ring(); },
    onMessage: function (h) {
      if (typeof h !== 'function') throw new TypeError('alma.onMessage takes a function');
      handlers.push(h);
      Promise.resolve().then(flush);
      return { dispose: function () { var i = handlers.indexOf(h); if (i >= 0) handlers.splice(i, 1); } };
    }
  };
  ring();
})();`

// plpThemeCSS is the theme for a page: the colours as variables, and its
// scheme (so light-dark() and the form controls follow).
func plpThemeCSS(p *theme.Palette) string {
	scheme := "light"
	if p.Dark {
		scheme = "dark"
	}
	var b strings.Builder
	b.WriteString(":root { color-scheme: " + scheme + ";")
	for _, v := range []struct {
		name string
		c    ui.Color
	}{
		{"background", p.Background}, {"foreground", p.Foreground},
		{"card", p.Card}, {"muted", p.Muted}, {"muted-foreground", p.MutedForeground},
		{"primary", p.Primary}, {"primary-foreground", p.PrimaryForeground},
		{"accent", p.Accent}, {"border", p.Border}, {"destructive", p.Destructive},
	} {
		b.WriteString(" --alma-" + v.name + ": " + w1CSSColor(v.c) + ";")
	}
	b.WriteString(" }")
	return b.String()
}

func plpThemeJS(css string) string {
	lit, _ := json.Marshal(css)
	return "document.getElementById('alma-theme').textContent = " + string(lit)
}

// ---- icons ----

var plpSVGs = map[string]*ui.SVG{}

// plpSVG is a plugin's icon, parsed once; the puzzle piece without one, or
// for markup that isn't an SVG. UI thread.
func plpSVG(markup string) *ui.SVG {
	if markup == "" {
		return hdciPuzzle
	}
	if v, ok := plpSVGs[markup]; ok {
		return v
	}
	v, err := ui.ParseSVG([]byte(markup))
	if err != nil {
		log.Printf("plugin icon: %v", err)
		v = hdciPuzzle
	}
	if len(plpSVGs) >= 256 { // an icon that a plugin draws anew each time
		clear(plpSVGs)
	}
	plpSVGs[markup] = v
	return v
}
