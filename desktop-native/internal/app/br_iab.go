package app

// The in-app browser host bridge: `alma iab` (/api/iab/*) drives the
// browser panel's native web views.
//
// In Electron, IabManager (main process) drives the sidebar <webview>
// through CDP. The native app runs alma-server headless, so the server
// has no web contents to drive; with server-patches/iab-native-host.patch
// it forwards /api/iab/* to a host socket (/ws/iab-host) instead, and
// this file is that host: it publishes the bound tabs (per workspace the
// agent's tab, else the tab on screen) and answers each forwarded op on
// the mygo web view, in IabManager's response shapes.
//
// Capability check: the host counts as connected only after the server's
// welcome (api.BrIabHost); a stock server never sends one, so nothing
// here runs against it.
//
// JS dialogs, viewport emulation, raw CDP, file inputs, MHTML, fullPage
// screenshots and auto-PiP live in br_iab_*.go: WebView2 takes Electron's
// own CDP commands; WebKit gets the engine's dialog hooks and native
// equivalents. CUA input is emulated in the page.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	xdraw "golang.org/x/image/draw"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

const (
	brIabNavTimeout   = 20 * time.Second
	brIabUITimeout    = 10 * time.Second
	brIabPublishEvery = 750 * time.Millisecond
	brIabCalmTicks    = 8    // of those, before the targets are read though nothing stirred
	brIabMaxShotW     = 4096 // IAB_SCREENSHOT_MAX_WIDTH
	brIabMaxShotH     = 12000
	brIabMaxShotPx    = 16_000_000
)

// brIabPage is what the host needs of a page: the tab's mygo web view,
// or a test's fake (brIabState.newFake).
type brIabPage interface {
	Eval(js string) (any, error)
	LoadURL(u string) error
	URL() string
	CanGoBack() bool
	CanGoForward() bool
	GoBack()
	GoForward()
	Reload()
	Capture() ([]byte, error)
	PDF() ([]byte, error)
}

type brIabView struct{ v *mygo.WebView }

func (p brIabView) Eval(js string) (any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return p.v.Page().EvalContext(ctx, js)
}
func (p brIabView) LoadURL(u string) error   { return p.v.Page().LoadURL(u) }
func (p brIabView) URL() string              { return p.v.Page().URL() }
func (p brIabView) CanGoBack() bool          { return p.v.Page().CanGoBack() }
func (p brIabView) CanGoForward() bool       { return p.v.Page().CanGoForward() }
func (p brIabView) GoBack()                  { p.v.Page().GoBack() }
func (p brIabView) GoForward()               { p.v.Page().GoForward() }
func (p brIabView) Reload()                  { p.v.Page().Reload() }
func (p brIabView) Capture() ([]byte, error) { return p.v.CapturePage() }
func (p brIabView) PDF() ([]byte, error) {
	return p.v.Page().PrintToPDF(mygo.PDFOptions{Background: true})
}

type brIabBox struct{ X, Y, W, H float64 }

type brIabState struct {
	mu      sync.Mutex
	host    *api.BrIabHost
	engine  string
	fakes   map[string]brIabPage           // tab id -> test page
	refs    map[string]map[string]brIabBox // tab id -> get-visible-dom boxes
	newFake func(t *bpTab) brIabPage       // tests: pages for tabs without a web view
}

var (
	brIabStatesMu sync.Mutex
	brIabStates   = map[*App]*brIabState{}
)

func (a *App) brIab() *brIabState {
	brIabStatesMu.Lock()
	defer brIabStatesMu.Unlock()
	s := brIabStates[a]
	if s == nil {
		s = &brIabState{fakes: map[string]brIabPage{}, refs: map[string]map[string]brIabBox{}}
		brIabStates[a] = s
	}
	return s
}

// brIabStart dials /ws/iab-host (from Connect).
func (a *App) brIabStart(client *api.Client) {
	s := a.brIab()
	h := &api.BrIabHost{URL: client.WSURL(api.BrIabHostPath)}
	h.OnWelcome = func(engine string) {
		s.mu.Lock()
		s.engine = engine
		s.mu.Unlock()
	}
	h.OnRequest = a.brIabHandle
	h.K3OnLive = a.k3LiveOn(h) // k3_iablive.go: the phone's live browser
	a.slRtcStart(h)            // sl_rtcbridge.go: the server's WebRTC bridge
	s.mu.Lock()
	old := s.host
	s.host = h
	s.mu.Unlock()
	if old != nil {
		old.Close()
	}
	go h.Run(a.ctx)
	go a.brIabPublish(h)
}

// brIabPublish keeps the server's target list current while live.
func (a *App) brIabPublish(h *api.BrIabHost) {
	tick := time.NewTicker(brIabPublishEvery)
	defer tick.Stop()
	var at uint64 // stirred, as the targets were last read
	calm := brIabCalmTicks
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-tick.C:
		}
		if a.brIab().host != h {
			return
		}
		if !h.Live() {
			continue
		}
		// Nothing stirred: the same targets, without waking the UI thread
		// to read them.
		if now := a.stirred(); now != at || calm >= brIabCalmTicks {
			at, calm = now, 0
		} else {
			calm++
			continue
		}
		var out []api.BrIabTarget
		if !a.brIabPeek(func() {
			for _, b := range a.brIabBound() {
				out = append(out, api.BrIabTarget{WorkspaceID: b.key, URL: b.tab.url, Title: b.tab.title, Env: b.env})
			}
		}) {
			calm = brIabCalmTicks // read them at the next tick
			continue
		}
		h.SetTargets(a.ctx, out)
	}
}

// brIabUI runs fn on the UI thread and waits for it.
func (a *App) brIabUI(fn func()) bool { return a.brIabWait(a.update, fn) }

// brIabPeek is brIabUI for an fn that only reads the state: it redraws
// nothing, so the publish poll leaves an idle window idle.
func (a *App) brIabPeek(fn func()) bool { return a.brIabWait(a.onUI, fn) }

func (a *App) brIabWait(run func(func()), fn func()) bool {
	done := make(chan struct{})
	run(func() {
		defer close(done)
		fn()
	})
	select {
	case <-done:
		return true
	case <-time.After(brIabUITimeout):
		return false
	}
}

// brIabTarget is one bound browser, resolved on the UI thread.
type brIabTarget struct {
	key  string // the workspace key (bpWsKey)
	tab  *bpTab
	page brIabPage
	env  string // environment name
	sess *mygo.Session
}

// brIabLivePageOf returns t's already-live page without lazily spawning a
// test fake (UI thread).
func (a *App) brIabLivePageOf(t *bpTab) brIabPage {
	if t == nil {
		return nil
	}
	if t.view != nil && !t.view.IsDestroyed() {
		return brIabView{t.view}
	}
	s := a.brIab()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fakes[t.id]
}

// brIabPageOf is the tab's page (UI thread).
func (a *App) brIabPageOf(t *bpTab) brIabPage {
	if p := a.brIabLivePageOf(t); p != nil {
		return p
	}
	if t == nil || t.url == "" {
		return nil
	}
	s := a.brIab()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.newFake != nil {
		p := s.newFake(t)
		s.fakes[t.id] = p
		return p
	}
	return nil
}

func (a *App) brIabEnvName(envID string) string {
	if e, ok := a.bpEnvByID(envID); ok {
		return e.Name
	}
	return "Default"
}

// brIabBound lists the bound browsers (UI thread): per workspace the
// agent's tab, else the active tab of the workspace on screen, else any
// live (non-destroyed) tab kept alive across thread switches or dock close.
func (a *App) brIabBound() []brIabTarget {
	cur := ""
	if a.artOwner() != "" && a.artS().open { // a thread's dock, or a herdr chat's
		cur = bpWsKey(a.artS().wsID)
	}
	keys := make([]string, 0, len(a.bpS().ws))
	for k := range a.bpS().ws {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []brIabTarget
	for _, k := range keys {
		w := a.bpS().ws[k]
		var t *bpTab
		var p brIabPage
		if at := w.find(w.agent); at != nil && !at.pinned && at.url != "" {
			if ap := a.brIabPageOf(at); ap != nil {
				t, p = at, ap
			}
		}
		if p == nil && k == cur {
			if act := w.activeTab(); act != nil && act.url != "" {
				if ap := a.brIabPageOf(act); ap != nil {
					t, p = act, ap
				}
			}
		}
		if p == nil {
			if act := w.activeTab(); act != nil && act.url != "" {
				if lp := a.brIabLivePageOf(act); lp != nil {
					t, p = act, lp
				}
			}
		}
		if p == nil {
			for _, cand := range w.tabs {
				if cand.url == "" {
					continue
				}
				if lp := a.brIabLivePageOf(cand); lp != nil {
					t, p = cand, lp
					break
				}
			}
		}
		if p != nil {
			// A remote herdr pane's workspace browses through that
			// computer: its cookies are that session's (bp_env.go).
			out = append(out, brIabTarget{key: k, tab: t, page: p, env: a.brIabEnvName(t.envID), sess: a.bpSessionOn(w.host, t.envID)})
		}
	}
	return out
}

// brIabResolve is IabManager.resolve (UI thread).
func (a *App) brIabResolve(ws string) (brIabTarget, error) {
	b, err := a.brIabResolve1(ws)
	if err == nil {
		a.c4AgentSeen(b.key) // c4_agentcap.go: the agent still uses this page
	}
	return b, err
}

func (a *App) brIabResolve1(ws string) (brIabTarget, error) {
	bound := a.brIabBound()
	if ws != "" {
		for _, b := range bound {
			if b.key == bpWsKey(ws) {
				return b, nil
			}
		}
		return brIabTarget{}, fmt.Errorf("No in-app browser bound for workspace %s. Open the Preview panel first.", ws)
	}
	switch len(bound) {
	case 0:
		return brIabTarget{}, errors.New("No in-app browser is open. Open the artifact Preview panel first.")
	case 1:
		return bound[0], nil
	}
	ids := make([]string, len(bound))
	for i, b := range bound {
		ids[i] = b.key
	}
	return brIabTarget{}, fmt.Errorf("Multiple in-app browsers open; pass --workspace <id>. Bound: %s", strings.Join(ids, ", "))
}

// brIabEnvID is resolveBrowserEnvironment: "" is the default environment.
func (a *App) brIabEnvID(name string) (string, error) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" || key == "default" {
		return "", nil
	}
	envs := a.bpEnvs()
	for _, e := range envs {
		if e.ID == key {
			return e.ID, nil
		}
	}
	for _, e := range envs {
		if strings.ToLower(e.Name) == key {
			return e.ID, nil
		}
	}
	names := []string{`"default"`}
	for _, e := range envs {
		b, _ := json.Marshal(e.Name)
		names = append(names, string(b))
	}
	q, _ := json.Marshal(strings.TrimSpace(name))
	return "", fmt.Errorf("No browser environment named %s. Environments: %s.", q, strings.Join(names, ", "))
}

func brIabErr(status int, err error) (int, any) {
	return status, map[string]any{"error": err.Error()}
}

func brIabFail(err error) (int, any) {
	return 200, map[string]any{"success": false, "error": err.Error()}
}

func brIabOK(v any) (int, any) {
	if v == nil {
		return 200, map[string]any{"success": true}
	}
	return 200, map[string]any{"success": true, "value": v}
}

// brIabEval is Eval with the script's own error message.
func brIabEval(p brIabPage, js string) (any, error) {
	v, err := p.Eval(js)
	var ee *mygo.EvalError
	if errors.As(err, &ee) {
		return nil, errors.New(ee.Message)
	}
	return v, err
}

func brIabJS(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func brIabStr(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func brIabNum(m map[string]any, k string, def float64) float64 {
	if f, ok := m[k].(float64); ok {
		return f
	}
	return def
}

// brIabHandle answers one forwarded /api/iab/<op> (on the socket's
// goroutine; page calls stay off the UI thread).
func (a *App) brIabHandle(r api.BrIabRequest) (int, any) {
	body := map[string]any{}
	_ = json.Unmarshal(r.Body, &body)
	if body == nil {
		body = map[string]any{}
	}
	if s, out, ok := hcHandle(r.Op, body); ok { // hc_computers.go: alma herdr --computer
		return s, out
	}
	ws := brIabStr(body, "workspace")
	switch r.Op {
	case "status":
		var targets []map[string]any
		a.brIabPeek(func() {
			for _, b := range a.brIabBound() {
				targets = append(targets, map[string]any{"workspaceId": b.key, "url": b.tab.url, "title": b.tab.title, "env": b.env})
			}
		})
		if targets == nil {
			targets = []map[string]any{}
		}
		return 200, map[string]any{"targets": targets}
	case "navigate":
		a.c4PipNoteThread(ws, brIabStr(body, "thread")) // c4_pip.go
		return a.brIabNavigate(ws, brIabStr(body, "url"), brIabStr(body, "env"))
	case "browser-guide":
		return a.bgdPhone(body) // browser_guide_phone.go
	case "scrape":
		return a.brIabScrape(body) // br_iab_scrape.go: WebSearch's result page
	case "pip", "pip/show", "pip/hide", "pip/toggle", "pip/status":
		action := strings.TrimPrefix(r.Op, "pip/")
		if r.Op == "pip" {
			action = brIabStr(body, "action")
			if action == "" {
				action = "toggle"
			}
		}
		return a.brIabPipAction(action, ws) // br_iab_pip.go
	}
	b, err := a.brIabTargetFor(ws)
	throws := map[string]bool{"info": true, "reload": true, "rebuild": true, "back": true, "forward": true, "screenshot": true, "cdp": true, "dom-click": true, "dom-type": true}
	if err != nil {
		if throws[r.Op] {
			return brIabErr(500, err)
		}
		return brIabFail(err)
	}
	p := b.page
	switch r.Op {
	case "info":
		return 200, a.brIabInfo(b)
	case "rebuild":
		a.brIabUI(func() {
			if w := a.bpS().ws[b.key]; w != nil && b.tab != nil {
				a.bpRebuildTab(w, b.tab)
			}
		})
		return 200, map[string]any{"success": true}
	case "reload":
		rebuilt := false
		a.brIabUI(func() {
			if b.tab != nil && (b.tab.dead || (b.tab.view != nil && b.tab.view.IsDestroyed())) {
				if w := a.bpS().ws[b.key]; w != nil {
					a.bpRebuildTab(w, b.tab)
					rebuilt = true
				}
			}
		})
		if !rebuilt {
			p.Reload()
		}
		return 200, map[string]any{"success": true}
	case "back":
		if !p.CanGoBack() {
			return 200, map[string]any{"success": false}
		}
		p.GoBack()
		return 200, map[string]any{"success": true}
	case "forward":
		if !p.CanGoForward() {
			return 200, map[string]any{"success": false}
		}
		p.GoForward()
		return 200, map[string]any{"success": true}
	case "screenshot":
		shot := brIabScreenshot
		if body["fullPage"] == true {
			shot = brIabFullPage // br_iab_shot.go
		}
		out, err := shot(b)
		if err != nil {
			return brIabErr(500, err)
		}
		return 200, out
	case "click":
		return a.brIabLocator(p, []any{map[string]any{"m": "locator", "args": []any{brIabStr(body, "selector")}}}, map[string]any{"m": "click"})
	case "type":
		steps := []any{map[string]any{"m": "locator", "args": []any{brIabStr(body, "selector")}}}
		st, res := a.brIabLocator(p, steps, map[string]any{"m": "fill", "args": []any{brIabStr(body, "text")}})
		if m, _ := res.(map[string]any); m != nil && m["success"] == true && body["pressEnter"] == true {
			return a.brIabLocator(p, steps, map[string]any{"m": "press", "args": []any{"Enter"}})
		}
		return st, res
	case "eval":
		v, err := brIabEval(p, "(async () => { return ("+brIabStr(body, "code")+"); })()")
		if err != nil {
			return brIabFail(err)
		}
		return 200, map[string]any{"success": true, "value": v}
	case "scroll":
		dy := brIabNum(body, "amount", 500)
		if brIabStr(body, "direction") == "up" {
			dy = -dy
		}
		if _, err := brIabEval(p, fmt.Sprintf("window.scrollBy({ top: %v, behavior: 'instant' }); true", dy)); err != nil {
			return brIabFail(err)
		}
		return brIabOK(nil)
	case "read-dom":
		v, err := a.brIabSnapshot(p)
		if err != nil {
			return brIabFail(err)
		}
		return 200, map[string]any{"success": true, "value": v}
	case "read":
		v, err := brIabEval(p, `(() => ({ url: location.href, title: document.title, text: (document.body && document.body.innerText || '').slice(0, 40000) }))()`)
		if err != nil {
			return brIabFail(err)
		}
		return 200, map[string]any{"success": true, "value": v}
	case "viewport":
		return a.brIabViewport(b, body) // br_iab_viewport.go
	case "locator":
		steps, _ := body["steps"].([]any)
		if steps == nil {
			steps = []any{}
		}
		action, _ := body["action"].(map[string]any)
		if action == nil {
			action = map[string]any{}
		}
		return a.brIabLocator(p, steps, action)
	case "cdp":
		params, _ := body["params"].(map[string]any)
		return a.brIabCDP(b, brIabStr(body, "method"), params) // br_iab_cdp.go
	case "upload":
		return brIabUpload(p, brIabStr(body, "selector"), brIabUploadFiles(body)) // br_iab_upload.go
	case "download":
		return a.brIabDownload(b, brIabStr(body, "url"), brIabStr(body, "out"))
	case "download-media":
		sel := brIabStr(body, "selector")
		v, err := brIabEval(p, `(() => { const el = document.querySelector(`+brIabJS(sel)+`); if (!el) return null; const inner = el.querySelector && el.querySelector('img,video,audio,source'); const u = el.currentSrc || el.src || el.href || el.getAttribute('data-src') || (inner && (inner.currentSrc || inner.src)) || null; return u ? new URL(u, location.href).href : null; })()`)
		if err != nil {
			return brIabFail(err)
		}
		u, _ := v.(string)
		if u == "" {
			return brIabFail(fmt.Errorf("No media URL found on %s", sel))
		}
		return a.brIabDownload(b, u, brIabStr(body, "out"))
	case "dialog":
		if dp, ok := p.(brIabDialogPage); ok { // br_iab_dialog.go: the engine's own dialogs
			return brIabDialogNative(b.tab.id, dp, brIabStr(body, "action"), brIabStr(body, "auto"), body["text"])
		}
		return brIabDialog(p, brIabStr(body, "action"), brIabStr(body, "auto"), body["text"])
	case "export":
		f := brIabStr(body, "format")
		if f == "" {
			f = "pdf"
		}
		if f == "mhtml" {
			return a.brIabExportMHTML(b, brIabStr(body, "out")) // br_iab_mhtml.go
		}
		return brIabExport(b, f, brIabStr(body, "out"))
	case "export-gsuite":
		return a.brIabExportGsuite(b, brIabStr(body, "type"), brIabStr(body, "out"))
	case "cua":
		return brIabCua(p, body)
	case "get-visible-dom":
		v, err := a.brIabSnapshot(p)
		if err != nil {
			return brIabFail(err)
		}
		refs := map[string]brIabBox{}
		arr, _ := v.([]any)
		for _, e := range arr {
			m, _ := e.(map[string]any)
			ref, _ := m["ref"].(string)
			bx, _ := m["box"].(map[string]any)
			if ref != "" && bx != nil {
				refs[ref] = brIabBox{brIabNum(bx, "x", 0), brIabNum(bx, "y", 0), brIabNum(bx, "w", 0), brIabNum(bx, "h", 0)}
			}
		}
		s := a.brIab()
		s.mu.Lock()
		s.refs[b.tab.id] = refs
		s.mu.Unlock()
		return 200, map[string]any{"success": true, "value": v}
	case "dom-click", "dom-type":
		ref := brIabStr(body, "ref")
		s := a.brIab()
		s.mu.Lock()
		bx, ok := s.refs[b.tab.id][ref]
		s.mu.Unlock()
		if !ok {
			return brIabFail(fmt.Errorf("Unknown ref %q; run get-visible-dom first", ref))
		}
		st, res := brIabCua(p, map[string]any{"action": "click", "x": float64(int(bx.X + bx.W/2 + 0.5)), "y": float64(int(bx.Y + bx.H/2 + 0.5))})
		if r.Op == "dom-click" {
			return st, res
		}
		if m, _ := res.(map[string]any); m == nil || m["success"] != true {
			return st, res
		}
		return brIabCua(p, map[string]any{"action": "type", "text": brIabStr(body, "text")})
	}
	return brIabErr(404, fmt.Errorf("Unknown in-app browser command: %s", r.Op))
}

func (a *App) brIabTargetFor(ws string) (brIabTarget, error) {
	var b brIabTarget
	var err error
	if !a.brIabUI(func() { b, err = a.brIabResolve(ws) }) {
		return b, errors.New("The app did not answer in time.")
	}
	return b, err
}

// brIabInfo is IabPageInfo.
func (a *App) brIabInfo(b brIabTarget) map[string]any {
	title, _ := brIabEval(b.page, "document.title")
	ts, _ := title.(string)
	return map[string]any{
		"url":          b.page.URL(),
		"title":        ts,
		"canGoBack":    b.page.CanGoBack(),
		"canGoForward": b.page.CanGoForward(),
		"env":          b.env,
	}
}

// brIabAddress is the address goto was given as one the page can load:
// "example.com" and "localhost:3000" get a scheme as in the address bar
// (mygo took them as paths of the app's own pages, or as a scheme, and the
// page stayed blank), a path is a local file.
func brIabAddress(u string) string {
	u = strings.TrimSpace(u)
	l := strings.ToLower(u)
	for _, s := range []string{"data:", "blob:", "file:", "about:", "javascript:"} {
		if strings.HasPrefix(l, s) {
			return u
		}
	}
	if strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//") {
		return (&url.URL{Scheme: "file", Path: u}).String()
	}
	return bpAddress(strings.TrimPrefix(u, "//"))
}

// brIabNavigate is IabManager.navigate: the agent never loads over the
// user's page or into another environment; it gets its own tab (opened
// behind the user's reading tab, or parked when the workspace is off
// screen), then waits for the load.
func (a *App) brIabNavigate(ws, u, env string) (int, any) {
	if strings.TrimSpace(u) == "" {
		return brIabErr(500, errors.New("url is required"))
	}
	u = brIabAddress(u)
	var (
		t      *bpTab
		envErr error
		resErr error
	)
	if !a.brIabUI(func() {
		envID, err := a.brIabEnvID(env)
		if err != nil {
			envErr = err
			return
		}
		key := bpWsKey(ws)
		if ws == "" {
			bound := a.brIabBound()
			switch {
			case len(bound) == 1:
				key = bound[0].key
			case len(bound) > 1:
				_, resErr = a.brIabResolve("")
				return
			default:
				key = bpWsKey(a.artS().wsID)
			}
		}
		wsID := key
		if key == bpNoWorkspace {
			wsID = ""
		}
		w := a.bpWorkspace(wsID)
		a.c4AgentTouch(key) // c4_agentcap.go
		var cur *bpTab
		for _, b := range a.brIabBound() {
			if b.key == key {
				cur = b.tab
			}
		}
		wrongEnv := cur != nil && env != "" && cur.envID != envID
		if cur == nil || bpUserOwned(cur) || wrongEnv {
			reading := a.k1AgentUserReading(key, w) // k1_agent.go: openUrlForAgent's userReading
			if reading && wsID != "" {
				a.bpIabOpenTab(wsID, u, envID) // bp_iab.go: behind the reading tab
				t = w.find(w.agent)
			} else {
				t = a.bpOpenForAgent(w, u, reading, envID)
				a.bpEnsureView(w, t)
				if !reading {
					a.bpA3AgentReveal(wsID) // bp_a3.go: an open dock switches to the Browser
				}
			}
			a.brIabMaybeAutoPip(key, t) // br_iab_pip.go: a fresh tab
			return
		}
		t = cur
		a.bpNavigate(w, t, u)
		if !a.bpPipAutoShow() && !a.k1AgentUserReading(key, w) {
			a.bpA3AgentReveal(wsID)
		}
	}) {
		return brIabErr(500, errors.New("The app did not answer in time."))
	}
	if envErr != nil {
		return brIabErr(400, envErr)
	}
	if resErr != nil {
		return brIabErr(500, resErr)
	}
	if t == nil {
		return brIabErr(500, errors.New("Could not open a tab for the agent."))
	}
	deadline := time.Now().Add(brIabNavTimeout)
	var b brIabTarget
	fakeLoaded := false
	for {
		ready, gone, failed := false, false, ""
		a.brIabPeek(func() {
			// A page that could not be opened is an error, as Electron's
			// loadURL threw: "Navigated:" with no title read as a success
			// (Discord: fan).
			if !t.loading && !t.creating {
				if t.failErr != nil {
					failed = bpLoadFailureText(runtime.GOOS, t.failErr) // bp_loaderr.go
					return
				}
				if t.netErr != "" {
					failed = "The page failed to load: " + t.netErr // rc_net.go
					return
				}
			}
			found := false
			for _, x := range a.brIabBound() {
				if x.tab == t {
					b, found = x, true
				}
			}
			if !found {
				gone = t.view == nil && !t.creating && a.brIabPageOf(t) == nil && !mygo.WebViewAvailable()
				return
			}
			ready = t.view == nil || (!t.loading && !t.creating)
		})
		if failed != "" {
			return brIabErr(500, errors.New(failed))
		}
		if b.page != nil && t.view == nil && !fakeLoaded {
			fakeLoaded = true
			_ = b.page.LoadURL(u)
		}
		if ready {
			break
		}
		if gone {
			return brIabErr(500, errors.New("This app cannot show web pages (no web view available)."))
		}
		if time.Now().After(deadline) {
			if b.page == nil {
				return brIabErr(500, errors.New("The in-app browser tab was closed while the page was loading."))
			}
			return brIabErr(500, errors.New("In-app browser navigation timed out after 20000ms"))
		}
		time.Sleep(50 * time.Millisecond)
	}
	a.brIabUI(func() { a.brIabMaybeAutoPip(b.key, b.tab) }) // br_iab_pip.go
	return 200, a.brIabInfo(b)
}

// brIabEngineReady installs IabManager's page engine (window.__almaIab).
func (a *App) brIabEngineReady(p brIabPage) error {
	if v, _ := p.Eval("window.__almaIab ? true : false"); v == true {
		return nil
	}
	s := a.brIab()
	s.mu.Lock()
	src := s.engine
	s.mu.Unlock()
	if src == "" {
		return errors.New("The in-app browser engine is unavailable (the server sent none).")
	}
	_, err := brIabEval(p, src)
	return err
}

func (a *App) brIabLocator(p brIabPage, steps []any, action map[string]any) (int, any) {
	if err := a.brIabEngineReady(p); err != nil {
		return brIabFail(err)
	}
	payload := brIabJS(map[string]any{"steps": steps, "action": action})
	v, err := brIabEval(p, "window.__almaIab.run("+brIabJS(payload)+")")
	if err != nil {
		return brIabFail(err)
	}
	if m, ok := v.(map[string]any); ok {
		if _, has := m["success"]; has {
			return 200, m
		}
	}
	return 200, map[string]any{"success": true, "value": v}
}

func (a *App) brIabSnapshot(p brIabPage) (any, error) {
	if err := a.brIabEngineReady(p); err != nil {
		return nil, err
	}
	return brIabEval(p, "window.__almaIab.snapshot()")
}

// brIabScreenshot is the viewport at CSS pixels (the capture is at the
// display's scale), bounded like boundScreenshotSize.
func brIabScreenshot(b brIabTarget) (map[string]any, error) {
	raw, err := brIabCaptureSettled(b.page) // br_iab_shot.go: not the blank first frame
	if err != nil {
		return nil, err
	}
	src, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	cssW, cssH := float64(sw), float64(sh)
	if v, err := brIabEval(b.page, "[innerWidth, innerHeight]"); err == nil {
		if arr, ok := v.([]any); ok && len(arr) == 2 {
			if w, ok := arr[0].(float64); ok && w > 0 && (w < cssW || brIabVpOf(b.tab.id) != nil) {
				cssW = w
				if h, ok := arr[1].(float64); ok && h > 0 {
					cssH = h
				} else {
					cssH = float64(sh) * w / float64(sw)
				}
			}
		}
	}
	scale := 1.0
	for _, s := range []float64{brIabMaxShotW / cssW, brIabMaxShotH / cssH} {
		if s < scale {
			scale = s
		}
	}
	if px := cssW * cssH; px > brIabMaxShotPx {
		if s := math.Sqrt(brIabMaxShotPx / px); s < scale {
			scale = s
		}
	}
	ow, oh := max(1, int(cssW*scale)), max(1, int(cssH*scale))
	out := raw
	if ow != sw || oh != sh {
		dst := image.NewRGBA(image.Rect(0, 0, ow, oh))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
		var buf bytes.Buffer
		if err := png.Encode(&buf, dst); err != nil {
			return nil, err
		}
		out = buf.Bytes()
	}
	title, _ := brIabEval(b.page, "document.title")
	ts, _ := title.(string)
	return map[string]any{
		"image_base64": base64.StdEncoding.EncodeToString(out),
		"width":        ow,
		"height":       oh,
		"url":          b.page.URL(),
		"title":        ts,
		"bounded":      scale < 1,
	}, nil
}

// brIabOutPath is resolveOutPath: a directory (or "dir/") gets the file
// name; nothing means ~/Downloads.
func brIabOutPath(out, filename string) (string, error) {
	safe := regexp.MustCompile(`[/\\]+`).ReplaceAllString(filename, "_")
	if safe == "" {
		safe = "download"
	}
	if out != "" {
		full := out
		if st, err := os.Stat(out); strings.HasSuffix(out, "/") || (err == nil && st.IsDir()) {
			full = filepath.Join(out, safe)
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return "", err
		}
		return full, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Downloads", safe), nil
}

// brIabDownload saves u with the tab's session cookies (a cookie-gated
// download works as in Electron's will-download path).
func (a *App) brIabDownload(b brIabTarget, u, out string) (int, any) {
	pu, err := url.Parse(u)
	if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") {
		return brIabFail(fmt.Errorf("download %s: only http(s) URLs can be downloaded", u))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return brIabFail(err)
	}
	if b.sess != nil {
		if cs, err := b.sess.Cookies.List(mygo.CookieFilter{URL: u}); err == nil {
			for _, c := range cs {
				req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
			}
		}
	}
	if ua, _ := brIabEval(b.page, "navigator.userAgent"); ua != nil {
		if s, ok := ua.(string); ok && s != "" {
			req.Header.Set("User-Agent", s)
		}
	}
	if ref := b.page.URL(); strings.HasPrefix(ref, "http") {
		req.Header.Set("Referer", ref)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return brIabFail(errors.New("download timed out (120s)"))
		}
		return brIabFail(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return brIabFail(fmt.Errorf("download interrupted (HTTP %d)", resp.StatusCode))
	}
	name := ""
	if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil {
		name = params["filename"]
	}
	if name == "" {
		name = path.Base(resp.Request.URL.Path)
		if name == "/" || name == "." {
			name = ""
		}
	}
	dest, err := brIabOutPath(out, name)
	if err != nil {
		return brIabFail(err)
	}
	f, err := os.Create(dest)
	if err != nil {
		return brIabFail(err)
	}
	n, err := io.Copy(f, resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return brIabFail(fmt.Errorf("download interrupted: %v", err))
	}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return brIabOK(map[string]any{"path": dest, "bytes": n, "mimeType": mt})
}

// brIabExport is exportPage. WebKit has no MHTML writer.
func brIabExport(b brIabTarget, format, out string) (int, any) {
	title, _ := brIabEval(b.page, "document.title")
	ts, _ := title.(string)
	name := regexp.MustCompile(`[^\w.-]+`).ReplaceAllString(ts, "_")
	if len(name) > 80 {
		name = name[:80]
	}
	if name == "" {
		name = "page"
	}
	var data []byte
	switch format {
	case "pdf":
		pdf, err := b.page.PDF()
		if err != nil {
			return brIabFail(err)
		}
		data = pdf
	case "html":
		v, err := brIabEval(b.page, `'<!DOCTYPE html>\n' + document.documentElement.outerHTML`)
		if err != nil {
			return brIabFail(err)
		}
		s, _ := v.(string)
		data = []byte(s)
	case "md":
		v, err := brIabEval(b.page, `(() => { const ttl = document.title || ''; const body = document.body ? document.body.innerText : ''; return (ttl ? '# ' + ttl + '\n\n' : '') + body; })()`)
		if err != nil {
			return brIabFail(err)
		}
		s, _ := v.(string)
		data = []byte(s)
	case "mhtml":
		return brIabFail(errors.New("MHTML export is not available in the native app's in-app browser; use pdf, html or md."))
	default:
		return brIabFail(fmt.Errorf("Unknown export format: %s", format))
	}
	dest, err := brIabOutPath(out, name+"."+format)
	if err != nil {
		return brIabFail(err)
	}
	if err := os.WriteFile(dest, data, 0o644); err != nil {
		return brIabFail(err)
	}
	return brIabOK(map[string]any{"path": dest, "format": format, "url": b.page.URL()})
}

var brIabGsuiteRe = lazyre.New(`https://docs\.google\.com/(document|spreadsheets|presentation|drawings)/d/([^/]+)`)

func (a *App) brIabExportGsuite(b brIabTarget, typ, out string) (int, any) {
	cur := b.page.URL()
	m := brIabGsuiteRe.FindStringSubmatch(cur)
	if m == nil {
		if cur == "" {
			cur = "about:blank"
		}
		return brIabFail(fmt.Errorf("Current tab is not a Google Workspace doc (got %s)", cur))
	}
	allowed := map[string][]string{
		"document":     {"pdf", "docx", "odt", "rtf", "txt", "html", "epub", "md"},
		"spreadsheets": {"xlsx", "ods", "csv", "tsv", "pdf"},
		"presentation": {"pptx", "odp", "pdf", "txt"},
		"drawings":     {"png", "svg", "pdf", "jpeg"},
	}
	ok := false
	for _, x := range allowed[m[1]] {
		ok = ok || x == typ
	}
	if !ok {
		return brIabFail(fmt.Errorf("%s cannot export as %q; allowed: %s", m[1], typ, strings.Join(allowed[m[1]], ", ")))
	}
	return a.brIabDownload(b, "https://docs.google.com/"+m[1]+"/d/"+m[2]+"/export?format="+url.QueryEscape(typ), out)
}

// brIabDialog emulates the CDP dialog session in the page: alert,
// confirm and prompt are replaced while watching, answered by the auto
// policy or by the accept/dismiss queued before the dialog (WebKit
// dialogs cannot be held open for a later answer).
func brIabDialog(p brIabPage, action, auto string, text any) (int, any) {
	install := `(() => { const S = window.__almaIabDlg || (window.__almaIabDlg = { auto: null, next: null, pending: null, orig: { alert: window.alert, confirm: window.confirm, prompt: window.prompt } });
  const decide = (type, message, def) => { const pol = S.next || (S.auto ? { accept: S.auto === 'accept' } : null); S.next = null; S.pending = { type, message: String(message ?? ''), defaultPrompt: def ?? '', handled: pol ? (pol.accept ? 'accepted' : 'dismissed') : 'dismissed' }; return pol || { accept: false }; };
  window.alert = m => { decide('alert', m); };
  window.confirm = m => decide('confirm', m).accept;
  window.prompt = (m, d) => { const pol = decide('prompt', m, d); return pol.accept ? (pol.text ?? d ?? '') : null; };
  return S; })()`
	switch action {
	case "watch":
		a := any(nil)
		if auto == "accept" || auto == "dismiss" {
			a = auto
		}
		if _, err := brIabEval(p, install+`; window.__almaIabDlg.auto = `+brIabJS(a)+`; true`); err != nil {
			return brIabFail(err)
		}
		return brIabOK(map[string]any{"watching": true, "auto": a})
	case "get":
		v, err := brIabEval(p, `(window.__almaIabDlg && window.__almaIabDlg.pending) || null`)
		if err != nil {
			return brIabFail(err)
		}
		return 200, map[string]any{"success": true, "value": v}
	case "accept", "dismiss":
		next := map[string]any{"accept": action == "accept"}
		if action == "accept" && text != nil {
			next["text"] = text
		}
		if _, err := brIabEval(p, `window.__almaIabDlg || `+install+`; window.__almaIabDlg.next = `+brIabJS(next)+`; window.__almaIabDlg.pending = null; true`); err != nil {
			return brIabFail(err)
		}
		return brIabOK(nil)
	case "stop":
		_, _ = brIabEval(p, `(() => { const S = window.__almaIabDlg; if (S) { window.alert = S.orig.alert; window.confirm = S.orig.confirm; window.prompt = S.orig.prompt; delete window.__almaIabDlg; } return true; })()`)
		return brIabOK(nil)
	}
	return brIabErr(400, fmt.Errorf("Unknown dialog action: %s", action))
}

var brIabKeyNames = map[string]string{
	"enter": "Enter", "return": "Enter", "tab": "Tab", "escape": "Escape", "esc": "Escape",
	"backspace": "Backspace", "delete": "Delete", "space": " ", "arrowup": "ArrowUp", "up": "ArrowUp",
	"arrowdown": "ArrowDown", "down": "ArrowDown", "arrowleft": "ArrowLeft", "left": "ArrowLeft",
	"arrowright": "ArrowRight", "right": "ArrowRight", "pageup": "PageUp", "pagedown": "PageDown",
	"home": "Home", "end": "End",
}

// brIabCua is CUA coordinate input, synthesized in the page (WebKit has
// no CDP Input domain): pointer/mouse events at the point, wheel scroll on
// the scrollable ancestor, insertText into the focused element, keys as
// KeyboardEvents with their default editing action.
func brIabCua(p brIabPage, body map[string]any) (int, any) {
	if st, res, ok := x3CuaCDP(p, body); ok { // x3_iab_trusted.go: trusted input over CDP, as origin
		return st, res
	}
	if st, res, ok := z3CuaInput(p, body); ok { // z3_iab_input.go: trusted native input on WebKit
		return st, res
	}
	x, y := brIabNum(body, "x", 0), brIabNum(body, "y", 0)
	var js string
	switch act := brIabStr(body, "action"); act {
	case "click", "double_click", "move":
		button := brIabStr(body, "button")
		if button == "" {
			button = "left"
		}
		count := 1
		if act == "double_click" {
			count = 2
		}
		js = fmt.Sprintf(`((x, y, kind, button, count) => {
  const el = document.elementFromPoint(x, y) || document.body;
  const btn = ({ left: 0, middle: 1, right: 2 })[button] ?? 0;
  const o = { bubbles: true, cancelable: true, composed: true, clientX: x, clientY: y, button: btn, view: window };
  el.dispatchEvent(new PointerEvent('pointermove', o)); el.dispatchEvent(new MouseEvent('mousemove', o));
  if (kind === 'move') return true;
  for (let i = 1; i <= count; i++) {
    const d = { ...o, detail: i };
    el.dispatchEvent(new PointerEvent('pointerdown', d));
    if (el.dispatchEvent(new MouseEvent('mousedown', d)) && i === 1) { const f = el.closest('input,textarea,select,button,a[href],[tabindex],[contenteditable=""],[contenteditable="true"]'); if (f && f.focus) f.focus(); }
    el.dispatchEvent(new PointerEvent('pointerup', d)); el.dispatchEvent(new MouseEvent('mouseup', d));
    if (btn === 0) { if (i === 1 && typeof el.click === 'function') el.click(); else el.dispatchEvent(new MouseEvent('click', d)); }
    else if (btn === 2) el.dispatchEvent(new MouseEvent('contextmenu', d));
  }
  if (count === 2) el.dispatchEvent(new MouseEvent('dblclick', { ...o, detail: 2 }));
  return true; })(%v, %v, %s, %s, %d)`, x, y, brIabJS(act), brIabJS(button), count)
	case "scroll":
		js = fmt.Sprintf(`((x, y, dx, dy) => {
  for (let el = document.elementFromPoint(x, y); el && el !== document.body && el !== document.documentElement; el = el.parentElement) {
    const s = getComputedStyle(el);
    if ((/(auto|scroll)/.test(s.overflowY) && el.scrollHeight > el.clientHeight) || (/(auto|scroll)/.test(s.overflowX) && el.scrollWidth > el.clientWidth)) { el.scrollBy(dx, dy); return true; }
  }
  window.scrollBy(dx, dy); return true; })(%v, %v, %v, %v)`, x, y, brIabNum(body, "deltaX", 0), brIabNum(body, "deltaY", 0))
	case "type":
		js = `((t) => { const el = document.activeElement; if (!el || el === document.body) return true;
  if (document.execCommand('insertText', false, t)) return true;
  if ('value' in el) { el.value += t; el.dispatchEvent(new Event('input', { bubbles: true })); }
  return true; })(` + brIabJS(brIabStr(body, "text")) + `)`
	case "keypress":
		var raw []string
		switch k := body["keys"].(type) {
		case []any:
			for _, x := range k {
				s, _ := x.(string)
				raw = append(raw, s)
			}
		case string:
			raw = strings.Split(k, "+")
		}
		mods := 0
		var keys []string
		for _, r := range raw {
			k := strings.TrimSpace(r)
			if k == "" {
				continue
			}
			switch strings.ToLower(k) {
			case "alt":
				mods |= 1
			case "control", "ctrl":
				mods |= 2
			case "meta", "cmd", "command":
				mods |= 4
			case "shift":
				mods |= 8
			default:
				if n, ok := brIabKeyNames[strings.ToLower(k)]; ok {
					k = n
				}
				keys = append(keys, k)
			}
		}
		if len(keys) == 0 {
			return brIabFail(errors.New("No non-modifier key to press"))
		}
		js = fmt.Sprintf(`((keys, mods) => {
  for (const key of keys) {
    const el = document.activeElement || document.body;
    const o = { key, bubbles: true, cancelable: true, composed: true, altKey: !!(mods & 1), ctrlKey: !!(mods & 2), metaKey: !!(mods & 4), shiftKey: !!(mods & 8) };
    const go = el.dispatchEvent(new KeyboardEvent('keydown', o));
    if (go && (mods & 6) && key.toLowerCase() === 'a') document.execCommand('selectAll');
    else if (go && !(mods & 7)) {
      if (key.length === 1) { el.dispatchEvent(new KeyboardEvent('keypress', o)); document.execCommand('insertText', false, (mods & 8) ? key.toUpperCase() : key); }
      else if (key === 'Enter') {
        if (el.tagName === 'TEXTAREA' || el.isContentEditable) document.execCommand('insertLineBreak');
        else if (el.form) { if (el.form.requestSubmit) el.form.requestSubmit(); else el.form.submit(); }
        else if (el.tagName === 'BUTTON' || el.tagName === 'A') el.click();
      }
      else if (key === 'Backspace') document.execCommand('delete');
      else if (key === 'Delete') document.execCommand('forwardDelete');
    }
    el.dispatchEvent(new KeyboardEvent('keyup', o));
  }
  return true; })(%s, %d)`, brIabJS(keys), mods)
	default:
		return brIabErr(400, fmt.Errorf("Unknown cua action: %s", act))
	}
	if _, err := brIabEval(p, js); err != nil {
		return brIabFail(err)
	}
	return brIabOK(nil)
}
