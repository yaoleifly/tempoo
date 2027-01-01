package iabchrome

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/chromelive"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// The operations of /api/iab/*, answered as the desktop app's Preview panel
// answers them (desktop-native br_iab*.go), so the CLI, the browser tools
// and the skill work the same.

const (
	maxShotW  = 4096
	maxShotH  = 12000
	maxShotPx = 16_000_000

	readJS = `(() => ({ url: location.href, title: document.title, text: (document.body && document.body.innerText || '').slice(0, 40000) }))()`
)

// call is one request on one page.
type call struct {
	b  *Browser
	t  *tab
	p  *page
	in *jsonx.Object
}

type spec struct {
	run    func(*call, context.Context) (*jsonx.Object, error)
	limit  time.Duration
	throws bool // an error is 500 {error}, not 200 {success:false,error}
}

var ops map[string]spec

func init() {
	ops = map[string]spec{
		"navigate":        {(*call).navigate, 60 * time.Second, true},
		"info":            {(*call).info, 30 * time.Second, true},
		"reload":          {(*call).reload, 30 * time.Second, true},
		"rebuild":         {(*call).reload, 30 * time.Second, true},
		"back":            {(*call).back, 30 * time.Second, true},
		"forward":         {(*call).forward, 30 * time.Second, true},
		"screenshot":      {(*call).screenshot, 45 * time.Second, true},
		"cdp":             {(*call).cdp, 60 * time.Second, true},
		"dom-click":       {(*call).domClick, 30 * time.Second, true},
		"dom-type":        {(*call).domType, 30 * time.Second, true},
		"click":           {(*call).click, 30 * time.Second, false},
		"type":            {(*call).fill, 30 * time.Second, false},
		"locator":         {(*call).locator, 30 * time.Second, false},
		"eval":            {(*call).eval, 60 * time.Second, false},
		"scroll":          {(*call).scroll, 30 * time.Second, false},
		"read":            {(*call).read, 30 * time.Second, false},
		"read-dom":        {(*call).readDOM, 30 * time.Second, false},
		"get-visible-dom": {(*call).readDOM, 30 * time.Second, false},
		"viewport":        {(*call).viewport, 30 * time.Second, false},
		"upload":          {(*call).upload, 30 * time.Second, false},
		"download":        {(*call).download, 125 * time.Second, false},
		"download-media":  {(*call).downloadMedia, 125 * time.Second, false},
		"export":          {(*call).export, 90 * time.Second, false},
		"export-gsuite":   {(*call).exportGSuite, 125 * time.Second, false},
		"cua":             {(*call).cua, 30 * time.Second, false},
		"dialog":          {(*call).dialog, 30 * time.Second, false},
	}
}

// badRequest is an answer of 400.
type badRequest struct{ msg string }

func (e badRequest) Error() string { return e.msg }

// Request answers one operation: the status and the body the route sends.
func (b *Browser) Request(ctx context.Context, op string, body any) (int, any) {
	if op == "status" {
		return 200, obj("targets", b.Targets())
	}
	s, ok := ops[op]
	if !ok {
		return 404, obj("error", "Unknown in-app browser command: "+op)
	}
	in, ok := jsonx.AsObject(body)
	if !ok {
		in = jsonx.NewObject()
	}
	out, err := b.do(ctx, op, s, in)
	if err == nil {
		return 200, out
	}
	var bad badRequest
	switch {
	case errors.As(err, &bad):
		return 400, obj("error", bad.msg)
	case s.throws:
		return 500, obj("error", err.Error())
	}
	return 200, obj("success", false, "error", err.Error())
}

func (b *Browser) do(ctx context.Context, op string, s spec, in *jsonx.Object) (*jsonx.Object, error) {
	limit := s.limit
	if ms := waitLimit(in); ms > limit {
		limit = ms
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	addr := ""
	if op == "navigate" {
		var err error
		if addr, err = address(text(in.Val("url"))); err != nil {
			return nil, err
		}
	}
	b.begin()
	defer b.end()
	t := b.tabFor(in, op == "navigate")
	if t == nil {
		return nil, errNoPage
	}
	defer b.leave(t)
	c := &call{b: b, t: t, in: in}
	// Twice: the browser may have gone away between two requests, and the
	// first word about it is a dead page.
	for try := 0; ; try++ {
		p, fresh, err := b.pageOf(ctx, t)
		if err != nil {
			if try == 0 && errors.Is(err, errGone) {
				continue
			}
			return nil, err
		}
		c.p = p
		if fresh && op != "navigate" {
			b.mu.Lock()
			back := t.url
			b.mu.Unlock()
			if err := b.navigate(ctx, p, back); err != nil {
				return nil, err
			}
		}
		var out *jsonx.Object
		if op == "navigate" {
			out, err = c.open(ctx, addr)
		} else {
			out, err = s.run(c, ctx)
		}
		if try == 0 && err != nil && errors.Is(err, errGone) {
			continue
		}
		return out, err
	}
}

// tabFor is the tab of the request's workspace, else its thread; a request
// that names neither gets the last used one.
func (b *Browser) tabFor(in *jsonx.Object, open bool) *tab {
	key := text(in.Val("workspace"))
	if key == "" {
		key = text(in.Val("thread"))
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tabs[key]
	if key == "" {
		if all := b.sortedLocked(); len(all) > 0 {
			t = all[0]
		} else {
			key = "default"
		}
	}
	if t == nil || (!open && t.url == "" && len(t.pages) == 0) {
		if !open {
			return nil
		}
		t = &tab{key: key}
		b.tabs[key] = t
		if all := b.sortedLocked(); len(all) > maxTabs {
			for _, o := range all[maxTabs:] {
				if len(o.pages) == 0 && o.busy == 0 {
					delete(b.tabs, o.key)
				}
			}
		}
	}
	t.busy++
	t.used = time.Now()
	return t
}

func (b *Browser) leave(t *tab) {
	b.mu.Lock()
	t.busy--
	t.used = time.Now()
	if t.busy == 0 && t.url == "" && len(t.pages) == 0 && b.tabs[t.key] == t {
		delete(b.tabs, t.key) // its first page never opened
	}
	b.mu.Unlock()
}

// waitLimit gives a waitFor the time it asks for.
func waitLimit(in *jsonx.Object) time.Duration {
	a, ok := jsonx.AsObject(in.Val("action"))
	if !ok || a.Val("m") != "waitFor" {
		return 0
	}
	args, _ := a.Val("args").([]any)
	if len(args) == 0 {
		return 0
	}
	o, ok := jsonx.AsObject(args[0])
	if !ok {
		return 0
	}
	ms, _ := number(o.Val("timeoutMs"))
	return time.Duration(min(ms, 10*60*1000))*time.Millisecond + 5*time.Second
}

// --- pages -------------------------------------------------------------

func (c *call) navigate(context.Context) (*jsonx.Object, error) { return nil, errNoPage } // open does it

func (c *call) open(ctx context.Context, addr string) (*jsonx.Object, error) {
	c.closeDialog(ctx)
	err := c.b.navigate(ctx, c.p, addr)
	// "nas.local:5000" was typed without a scheme: what doesn't speak
	// https may speak http.
	if rest, guessed := strings.CutPrefix(addr, "https://"); err != nil && guessed && !strings.Contains(text(c.in.Val("url")), "://") {
		s := err.Error()
		if strings.Contains(s, "ERR_SSL_PROTOCOL_ERROR") || strings.Contains(s, "ERR_CONNECTION_REFUSED") || strings.Contains(s, "ERR_CONNECTION_CLOSED") || strings.Contains(s, "ERR_CONNECTION_RESET") {
			if c.b.navigate(ctx, c.p, "http://"+rest) == nil {
				err = nil
			}
		}
	}
	if err != nil {
		c.b.mu.Lock()
		blank := c.t.url == "" && c.t.shown() == c.p
		if blank {
			c.b.removeLocked(c.p)
		}
		c.b.mu.Unlock()
		if blank {
			c.p.l.c.start("", "Target.closeTarget", map[string]any{"targetId": c.p.target})
		}
		return nil, err
	}
	u, title := c.where(ctx)
	if u == "" {
		u = addr
	}
	c.b.mu.Lock()
	c.t.look(u, title)
	if c.t.url == "" {
		c.t.url = u // about:blank by name
	}
	c.b.mu.Unlock()
	return obj("url", u, "title", title), nil
}

// where is the page's address and title.
func (c *call) where(ctx context.Context) (string, string) {
	c.b.mu.Lock()
	held := c.p.dlg != nil
	c.b.mu.Unlock()
	if !held {
		short, cancel := context.WithTimeout(ctx, 2*time.Second)
		raw, err := c.p.l.c.call(short, c.p.session, "Runtime.evaluate", map[string]any{"expression": "({ url: location.href, title: document.title })", "returnByValue": true})
		cancel()
		if err == nil {
			if v, err := evalValue(raw); err == nil {
				if o, ok := jsonx.AsObject(v); ok && text(o.Val("url")) != "" {
					return text(o.Val("url")), text(o.Val("title"))
				}
			}
		}
	}
	raw, err := c.p.l.c.call(ctx, "", "Target.getTargetInfo", map[string]any{"targetId": c.p.target})
	var v struct {
		TargetInfo struct{ URL, Title string }
	}
	if err != nil || json.Unmarshal(raw, &v) != nil {
		return "", ""
	}
	return v.TargetInfo.URL, v.TargetInfo.Title
}

type history struct {
	CurrentIndex int
	Entries      []struct {
		ID  int
		URL string
	}
}

func (c *call) history(ctx context.Context) (h history, err error) {
	raw, err := c.p.l.c.call(ctx, c.p.session, "Page.getNavigationHistory", nil)
	if err == nil {
		err = json.Unmarshal(raw, &h)
	}
	return h, err
}

// canBack: the blank page every tab begins with is none to go back to.
func (h history) canBack() bool {
	return h.CurrentIndex > 1 || h.CurrentIndex == 1 && h.Entries[0].URL != "about:blank"
}

func (h history) canForward() bool { return h.CurrentIndex+1 < len(h.Entries) }

func (c *call) info(ctx context.Context) (*jsonx.Object, error) {
	h, err := c.history(ctx)
	if err != nil {
		return nil, err
	}
	u, title := c.where(ctx)
	c.b.mu.Lock()
	popup := len(c.t.pages) > 1
	c.b.mu.Unlock()
	return obj("url", u, "title", title, "canGoBack", h.canBack() || popup, "canGoForward", h.canForward(), "env", "Default"), nil
}

func (c *call) reload(ctx context.Context) (*jsonx.Object, error) {
	return c.move(ctx, "Page.reload", nil)
}

func (c *call) back(ctx context.Context) (*jsonx.Object, error) {
	h, err := c.history(ctx)
	if err != nil {
		return nil, err
	}
	if h.canBack() {
		return c.move(ctx, "Page.navigateToHistoryEntry", map[string]any{"entryId": h.Entries[h.CurrentIndex-1].ID})
	}
	c.b.mu.Lock()
	popup := len(c.t.pages) > 1 && c.t.shown() == c.p
	if popup {
		c.b.removeLocked(c.p) // back to the page that opened it
	}
	c.b.mu.Unlock()
	if popup {
		c.p.l.c.start("", "Target.closeTarget", map[string]any{"targetId": c.p.target})
	}
	return obj("success", popup), nil
}

func (c *call) forward(ctx context.Context) (*jsonx.Object, error) {
	h, err := c.history(ctx)
	if err != nil {
		return nil, err
	}
	if !h.canForward() {
		return obj("success", false), nil
	}
	return c.move(ctx, "Page.navigateToHistoryEntry", map[string]any{"entryId": h.Entries[h.CurrentIndex+1].ID})
}

// move goes to another page of the history and waits for it. One that comes
// out of the browser's memory, or lies within the same document, never loads.
func (c *call) move(ctx context.Context, method string, params any) (*jsonx.Object, error) {
	c.closeDialog(ctx)
	ctx, cancel := context.WithTimeout(ctx, navigateTimeout)
	defer cancel()
	c.b.mu.Lock()
	c.p.loaders = map[string]bool{}
	c.b.mu.Unlock()
	if _, err := c.ask(ctx, method, params); err != nil {
		return nil, err
	}
	for late := time.After(700 * time.Millisecond); ; {
		c.b.mu.Lock()
		begun, gone, changed := len(c.p.loaders) > 0, c.p.gone, c.p.changed
		c.b.mu.Unlock()
		if gone {
			return nil, errPageGone
		}
		if begun {
			break
		}
		select {
		case <-changed:
			continue
		case <-late:
			return obj("success", true), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return obj("success", true), c.b.waitLoad(ctx, c.p, func() bool { return true })
}

// ask is a command to the page that a dialog may hold up.
func (c *call) ask(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.b.mu.Lock()
	before := c.p.dlg
	c.b.mu.Unlock()
	if before != nil && !strings.HasPrefix(method, "Page.handle") {
		return nil, &dialogError{before, false}
	}
	return c.b.await(ctx, c.p, method, params)
}

// closeDialog puts away a dialog nobody answered, for a page that is left.
func (c *call) closeDialog(ctx context.Context) {
	if p, _ := c.dialogPage(); p != nil {
		_, _ = p.l.c.call(ctx, p.session, "Page.handleJavaScriptDialog", map[string]any{"accept": false})
	}
}

// --- the page's elements -----------------------------------------------

func (c *call) click(ctx context.Context) (*jsonx.Object, error) {
	return c.engine(ctx, []any{obj("m", "locator", "args", []any{c.in.Val("selector")})}, obj("m", "click"))
}

func (c *call) fill(ctx context.Context) (*jsonx.Object, error) {
	steps := []any{obj("m", "locator", "args", []any{c.in.Val("selector")})}
	out, err := c.engine(ctx, steps, obj("m", "fill", "args", []any{text(c.in.Val("text"))}))
	if err != nil || out.Val("success") != true || c.in.Val("pressEnter") != true {
		return out, err
	}
	return c.engine(ctx, steps, obj("m", "press", "args", []any{"Enter"}))
}

func (c *call) locator(ctx context.Context) (*jsonx.Object, error) {
	steps, _ := c.in.Val("steps").([]any)
	if steps == nil {
		steps = []any{}
	}
	action, ok := jsonx.AsObject(c.in.Val("action"))
	if !ok {
		action = jsonx.NewObject()
	}
	return c.engine(ctx, steps, action)
}

// engine runs a locator with the page engine, which finds elements by role,
// text or selector and acts on them.
func (c *call) engine(ctx context.Context, steps []any, action *jsonx.Object) (*jsonx.Object, error) {
	payload := string(jsonx.Marshal(obj("steps", steps, "action", action)))
	expr := c.b.cfg.Engine + ";\nwindow.__almaIab.run(" + string(jsonx.Marshal(payload)) + ")"
	for {
		v, err := c.b.eval(ctx, c.p, expr)
		if err == nil {
			if o, ok := jsonx.AsObject(v); ok {
				if _, has := o.Get("success"); has {
					return o, nil
				}
			}
			return done(v), nil
		}
		var d *dialogError
		if errors.As(err, &d) && d.during {
			return obj("success", true, "dialog", d.dlg), nil // the click opened it
		}
		if !leftPage(err) {
			return nil, err
		}
		if action.Val("m") != "waitFor" {
			return obj("success", true), nil // a link was followed, or the window closed itself
		}
		// What is waited for may be on the page that comes.
		if errors.Is(err, errPageGone) {
			return nil, err
		}
		select {
		case <-time.After(100 * time.Millisecond):
		case <-ctx.Done():
			return nil, err
		}
	}
}

func (c *call) eval(ctx context.Context) (*jsonx.Object, error) {
	v, err := c.b.eval(ctx, c.p, "(async () => { return ("+text(c.in.Val("code"))+"); })()")
	if err != nil {
		return nil, err
	}
	return done(v), nil
}

func (c *call) scroll(ctx context.Context) (*jsonx.Object, error) {
	amount, ok := number(c.in.Val("amount"))
	if !ok || amount == 0 {
		amount = 500
	}
	if c.in.Val("direction") == "up" {
		amount = -amount
	}
	v, err := c.b.eval(ctx, c.p, "window.scrollBy({ top: "+jsonx.FormatNumber(amount)+", behavior: 'instant' }); true")
	if err != nil {
		return nil, err
	}
	return done(v), nil
}

func (c *call) read(ctx context.Context) (*jsonx.Object, error) {
	v, err := c.b.eval(ctx, c.p, readJS)
	if err != nil {
		return nil, err
	}
	return done(v), nil
}

func (c *call) readDOM(ctx context.Context) (*jsonx.Object, error) {
	v, err := c.b.eval(ctx, c.p, c.b.cfg.Engine+";\nwindow.__almaIab.snapshot()")
	if err != nil {
		return nil, err
	}
	boxes := map[string][2]float64{}
	els, _ := v.([]any)
	for _, el := range els {
		o, _ := jsonx.AsObject(el)
		if o == nil {
			continue
		}
		box, _ := jsonx.AsObject(o.Val("box"))
		if box == nil {
			continue
		}
		x, _ := number(box.Val("x"))
		y, _ := number(box.Val("y"))
		w, _ := number(box.Val("w"))
		h, _ := number(box.Val("h"))
		boxes[text(o.Val("ref"))] = [2]float64{math.Floor(x + w/2 + 0.5), math.Floor(y + h/2 + 0.5)}
	}
	c.b.mu.Lock()
	c.t.boxes = boxes
	c.b.mu.Unlock()
	return done(v), nil
}

func (c *call) domClick(ctx context.Context) (*jsonx.Object, error) {
	ref := text(c.in.Val("ref"))
	c.b.mu.Lock()
	at, ok := c.t.boxes[ref]
	c.b.mu.Unlock()
	if !ok {
		return nil, errf("Unknown ref %q; run get-visible-dom first", ref)
	}
	return c.mouse(ctx, at[0], at[1], "left", 1)
}

func (c *call) domType(ctx context.Context) (*jsonx.Object, error) {
	if out, err := c.domClick(ctx); err != nil || out.Has("dialog") {
		return out, err
	}
	return c.typeText(ctx, text(c.in.Val("text")))
}

// --- mouse and keyboard ------------------------------------------------

func (c *call) cua(ctx context.Context) (*jsonx.Object, error) {
	x, _ := number(c.in.Val("x"))
	y, _ := number(c.in.Val("y"))
	button := text(c.in.Val("button"))
	switch button {
	case "right", "middle", "back", "forward":
	default:
		button = "left"
	}
	switch action := text(c.in.Val("action")); action {
	case "click":
		return c.mouse(ctx, x, y, button, 1)
	case "double_click":
		return c.mouse(ctx, x, y, button, 2)
	case "move":
		return c.input(ctx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": x, "y": y})
	case "scroll":
		dx, _ := number(c.in.Val("deltaX"))
		dy, _ := number(c.in.Val("deltaY"))
		return c.input(ctx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseWheel", "x": x, "y": y, "deltaX": dx, "deltaY": dy})
	case "type":
		return c.typeText(ctx, text(c.in.Val("text")))
	case "keypress":
		return c.keys(ctx)
	default:
		return nil, badRequest{"Unknown cua action: " + action}
	}
}

func (c *call) mouse(ctx context.Context, x, y float64, button string, clicks int) (*jsonx.Object, error) {
	if out, err := c.input(ctx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": x, "y": y}); err != nil || out.Has("dialog") {
		return out, err
	}
	bit := map[string]int{"left": 1, "right": 2, "middle": 4, "back": 8, "forward": 16}[button]
	for n := 1; n <= clicks; n++ {
		for _, typ := range []string{"mousePressed", "mouseReleased"} {
			held := 0
			if typ == "mousePressed" {
				held = bit
			}
			out, err := c.input(ctx, "Input.dispatchMouseEvent", map[string]any{"type": typ, "x": x, "y": y, "button": button, "buttons": held, "clickCount": n})
			if err != nil || out.Has("dialog") {
				return out, err
			}
		}
	}
	return obj("success", true), nil
}

func (c *call) typeText(ctx context.Context, s string) (*jsonx.Object, error) {
	return c.input(ctx, "Input.insertText", map[string]any{"text": s})
}

// input sends one event. It is done when a dialog it opened holds it up, or
// when the page it closed is gone.
func (c *call) input(ctx context.Context, method string, params any) (*jsonx.Object, error) {
	_, err := c.ask(ctx, method, params)
	var d *dialogError
	switch {
	case err == nil, errors.Is(err, errPageGone):
		return obj("success", true), nil
	case errors.As(err, &d) && d.during:
		return obj("success", true, "dialog", d.dlg), nil
	}
	return nil, err
}

// keyNames are the other names of keys agents use.
var keyNames = map[string]string{
	"enter": "Enter", "return": "Enter", "tab": "Tab", "escape": "Escape", "esc": "Escape", "backspace": "Backspace",
	"delete": "Delete", "del": "Delete", "up": "ArrowUp", "down": "ArrowDown", "left": "ArrowLeft", "right": "ArrowRight",
	"arrowup": "ArrowUp", "arrowdown": "ArrowDown", "arrowleft": "ArrowLeft", "arrowright": "ArrowRight",
	"home": "Home", "end": "End", "pageup": "PageUp", "pagedown": "PageDown", "space": "Space",
}

func (c *call) keys(ctx context.Context) (*jsonx.Object, error) {
	var names []string
	if s, ok := c.in.Val("keys").(string); ok {
		if len([]rune(s)) == 1 {
			names = []string{s}
		} else {
			names = strings.Split(s, "+")
			if n := len(names); n > 1 && names[n-1] == "" { // "ctrl++"
				names = append(names[:n-2:n-2], "+")
			}
		}
	}
	list, _ := c.in.Val("keys").([]any)
	for _, k := range list {
		names = append(names, text(k))
	}
	mods, keys := "", []string{}
	for _, k := range names {
		switch low := strings.ToLower(k); low {
		case "meta", "cmd", "command", "super", "win":
			mods += "cmd+"
		case "ctrl", "control":
			mods += "ctrl+"
		case "alt", "option", "opt":
			mods += "alt+"
		case "shift":
			mods += "shift+"
		case "":
		default:
			if n := keyNames[low]; n != "" {
				k = n
			}
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("No non-modifier key to press")
	}
	for _, k := range keys {
		down, up := chromelive.KeyEvents(mods + k)
		for _, ev := range []map[string]any{down, up} {
			if out, err := c.input(ctx, "Input.dispatchKeyEvent", ev); err != nil || out.Has("dialog") {
				return out, err
			}
		}
	}
	return obj("success", true), nil
}

// --- pictures and settings of the page ---------------------------------

func (c *call) screenshot(ctx context.Context) (*jsonx.Object, error) {
	raw, err := c.ask(ctx, "Page.getLayoutMetrics", nil)
	if err != nil {
		return nil, err
	}
	var m struct {
		CSSVisualViewport struct{ PageX, PageY, ClientWidth, ClientHeight float64 }
		CSSContentSize    struct{ Width, Height float64 }
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	full := jsonx.Truthy(c.in.Val("fullPage"))
	clip := map[string]any{"x": m.CSSVisualViewport.PageX, "y": m.CSSVisualViewport.PageY}
	w, h := m.CSSVisualViewport.ClientWidth, m.CSSVisualViewport.ClientHeight
	if full {
		clip["x"], clip["y"] = 0, 0
		w, h = math.Max(w, m.CSSContentSize.Width), math.Max(h, m.CSSContentSize.Height)
	}
	w, h = math.Max(1, math.Ceil(w)), math.Max(1, math.Ceil(h))
	scale := shotScale(w, h)
	c.b.mu.Lock()
	dsf, _ := c.t.view["deviceScaleFactor"].(float64)
	c.b.mu.Unlock()
	if dsf <= 0 {
		dsf = 1
	}
	clip["width"], clip["height"], clip["scale"] = w, h, scale/dsf
	raw, err = c.ask(ctx, "Page.captureScreenshot", map[string]any{"format": "png", "clip": clip, "captureBeyondViewport": full})
	if err != nil {
		return nil, err
	}
	var shot struct{ Data string }
	if err := json.Unmarshal(raw, &shot); err != nil {
		return nil, err
	}
	pw, ph := int(math.Round(w*scale)), int(math.Round(h*scale))
	if cfg, err := png.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(shot.Data))); err == nil {
		pw, ph = cfg.Width, cfg.Height
	}
	u, title := c.where(ctx)
	return obj("image_base64", shot.Data, "width", pw, "height", ph, "url", u, "title", title, "bounded", scale < 1), nil
}

// shotScale keeps a long page's picture to a size that can be looked at.
func shotScale(w, h float64) float64 {
	return min(1, maxShotW/w, maxShotH/h, math.Sqrt(maxShotPx/(w*h)))
}

func (c *call) viewport(ctx context.Context) (*jsonx.Object, error) {
	w, _ := number(c.in.Val("width"))
	h, _ := number(c.in.Val("height"))
	var view map[string]any
	ua := ""
	if w >= 1 && h >= 1 {
		w, h = math.Round(min(w, 10000)), math.Round(min(h, 10000))
		mobile := jsonx.Truthy(c.in.Val("mobile"))
		dsf, _ := number(c.in.Val("deviceScaleFactor"))
		if dsf <= 0 {
			if dsf = 1; mobile {
				dsf = 3
			}
		}
		view = map[string]any{"width": w, "height": h, "deviceScaleFactor": dsf, "mobile": mobile, "screenWidth": w, "screenHeight": h}
		ua = text(c.in.Val("userAgent"))
	}
	c.b.mu.Lock()
	c.t.view, c.t.viewUA = view, ua
	c.b.mu.Unlock()
	if err := c.b.applyView(ctx, c.p); err != nil {
		return nil, err
	}
	return obj("success", true), nil
}

func (c *call) cdp(ctx context.Context) (*jsonx.Object, error) {
	method := text(c.in.Val("method"))
	if method == "" {
		return nil, errors.New("method is required")
	}
	var params any
	if o, ok := jsonx.AsObject(c.in.Val("params")); ok {
		params = json.RawMessage(jsonx.Marshal(o))
	}
	raw, err := c.b.await(ctx, c.p, method, params)
	if err != nil {
		return nil, err
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		return nil, err
	}
	return done(v), nil
}

// --- dialogs -----------------------------------------------------------

// dialogPage is the page of the tab whose dialog waits for an answer.
func (c *call) dialogPage() (*page, *jsonx.Object) {
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	for _, p := range slices.Backward(c.t.pages) {
		if p.dlg != nil {
			return p, p.dlg
		}
	}
	return nil, nil
}

func (c *call) dialog(ctx context.Context) (*jsonx.Object, error) {
	switch action := text(c.in.Val("action")); action {
	case "watch", "stop":
		auto := text(c.in.Val("auto"))
		if auto != "accept" && auto != "dismiss" {
			auto = ""
		}
		c.b.mu.Lock()
		c.t.watching, c.t.auto = action == "watch", auto
		c.b.mu.Unlock()
		if action == "stop" {
			c.closeDialog(ctx)
			return obj("success", true), nil
		}
		out := obj("watching", true, "auto", nil)
		if auto != "" {
			out.Set("auto", auto)
		}
		return done(out), nil
	case "get":
		_, d := c.dialogPage()
		if d == nil {
			return obj("success", true, "value", nil), nil
		}
		return done(d), nil
	case "accept", "dismiss":
		p, d := c.dialogPage()
		if p == nil {
			return nil, errors.New("No dialog is showing")
		}
		params := map[string]any{"accept": action == "accept"}
		if d.Val("type") == "prompt" {
			s, typed := c.in.Val("text").(string)
			if !typed {
				s = text(d.Val("defaultPrompt"))
			}
			params["promptText"] = s
		}
		if _, err := p.l.c.call(ctx, p.session, "Page.handleJavaScriptDialog", params); err != nil {
			return nil, err
		}
		c.b.mu.Lock()
		if p.dlg == d {
			p.dlg = nil
			p.touch()
		}
		c.b.mu.Unlock()
		return obj("success", true), nil
	default:
		return nil, badRequest{"Unknown dialog action: " + action}
	}
}

// --- values ------------------------------------------------------------

func obj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i < len(kv); i += 2 {
		v := kv[i+1]
		if n, ok := v.(int); ok {
			v = float64(n)
		}
		o.Set(kv[i].(string), v)
	}
	return o
}

// done is {success:true}, with the value when there is one.
func done(v any) *jsonx.Object {
	o := obj("success", true)
	if v != nil {
		o.Set("value", v)
	}
	return o
}

func text(v any) string {
	switch s := v.(type) {
	case nil:
		return ""
	case string:
		return s
	}
	return jsonx.ToString(v)
}

func number(v any) (float64, bool) {
	switch v.(type) {
	case float64, string:
		if n := jsonx.ToNumber(v); !math.IsNaN(n) && !math.IsInf(n, 0) {
			return n, true
		}
	}
	return 0, false
}

// address is what an address bar makes of the words typed into it.
func address(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("url is required")
	}
	if strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//") {
		return (&url.URL{Scheme: "file", Path: s}).String(), nil
	}
	low := strings.ToLower(s)
	for _, p := range []string{"data:", "blob:", "file:", "about:", "javascript:"} {
		if strings.HasPrefix(low, p) {
			return s, nil
		}
	}
	if strings.Contains(s, "://") {
		return s, nil
	}
	s = strings.TrimPrefix(s, "//")
	host := s
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || net.ParseIP(host) != nil {
		return "http://" + s, nil
	}
	return "https://" + s, nil
}

// --- files -------------------------------------------------------------

func (c *call) upload(ctx context.Context) (*jsonx.Object, error) {
	sel := text(c.in.Val("selector"))
	var files []string
	if list, ok := c.in.Val("files").([]any); ok {
		for _, f := range list {
			files = append(files, text(f))
		}
	} else if f := text(c.in.Val("file")); f != "" {
		files = []string{f}
	}
	if len(files) == 0 {
		return nil, errors.New("No file given")
	}
	names := []any{}
	for i, f := range files {
		abs, err := filepath.Abs(f)
		if err != nil {
			return nil, err
		}
		if st, err := os.Stat(abs); err != nil || st.IsDir() {
			return nil, errf("File not found: %s", f)
		}
		files[i] = abs
		names = append(names, abs)
	}
	if _, err := c.ask(ctx, "DOM.enable", nil); err != nil {
		return nil, err
	}
	raw, err := c.ask(ctx, "DOM.getDocument", map[string]any{"depth": 0})
	if err != nil {
		return nil, err
	}
	var doc struct{ Root struct{ NodeID int } }
	_ = json.Unmarshal(raw, &doc)
	raw, err = c.ask(ctx, "DOM.querySelector", map[string]any{"nodeId": doc.Root.NodeID, "selector": sel})
	if err != nil {
		return nil, err
	}
	var node struct{ NodeID int }
	_ = json.Unmarshal(raw, &node)
	if node.NodeID == 0 {
		return nil, errf("No element matches %s (expected an <input type=\"file\">)", sel)
	}
	if _, err := c.ask(ctx, "DOM.setFileInputFiles", map[string]any{"files": files, "nodeId": node.NodeID}); err != nil {
		return nil, err
	}
	return done(obj("files", names)), nil
}

func (c *call) download(ctx context.Context) (*jsonx.Object, error) {
	return c.fetch(ctx, text(c.in.Val("url")))
}

func (c *call) downloadMedia(ctx context.Context) (*jsonx.Object, error) {
	sel := text(c.in.Val("selector"))
	v, err := c.b.eval(ctx, c.p, `((sel) => {
  const el = document.querySelector(sel);
  if (!el) return null;
  const one = (e) => e.currentSrc || e.src || (e.tagName === 'A' && e.href) || '';
  let u = one(el);
  if (!u) for (const e of el.querySelectorAll('img, video, audio, source')) { u = one(e); if (u) break; }
  return u ? new URL(u, location.href).href : null;
})(`+string(jsonx.Marshal(sel))+`)`)
	if err != nil {
		return nil, err
	}
	if text(v) == "" {
		return nil, errf("No media URL found on %s", sel)
	}
	return c.fetch(ctx, text(v))
}

// fetch gets a file the way the page would: with its sign-in, its name and
// its address as the referrer.
func (c *call) fetch(ctx context.Context, link string) (*jsonx.Object, error) {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		if len(link) > 200 {
			link = link[:200] + "…"
		}
		return nil, errf("download %s: only http(s) URLs can be downloaded", link)
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	if ua, err := c.b.eval(ctx, c.p, "navigator.userAgent"); err == nil {
		req.Header.Set("User-Agent", text(ua))
	}
	if at, _ := c.where(ctx); strings.HasPrefix(at, "http") {
		if from, err := url.Parse(at); err == nil && !(from.Scheme == "https" && u.Scheme == "http") {
			from.User, from.Fragment = nil, ""
			req.Header.Set("Referer", from.String())
		}
	}
	client := &http.Client{Jar: newJar(ctx, c.p), Transport: c.b.transport(ctx)}
	defer client.CloseIdleConnections()
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, errors.New("download timed out (120s)")
		}
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		return nil, errf("download interrupted (HTTP %d)", res.StatusCode)
	}
	path, err := outPath(text(c.in.Val("out")), fileName(res))
	if err != nil {
		return nil, err
	}
	n, err := save(path, res.Body)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, errors.New("download timed out (120s)")
		}
		return nil, err
	}
	mime, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	return done(obj("path", path, "bytes", float64(n), "mimeType", strings.TrimSpace(mime))), nil
}

func (c *call) export(ctx context.Context) (*jsonx.Object, error) {
	format := text(c.in.Val("format"))
	if format == "" {
		format = "pdf"
	}
	at, title := c.where(ctx)
	var data []byte
	switch format {
	case "pdf":
		raw, err := c.ask(ctx, "Page.printToPDF", map[string]any{"printBackground": true, "preferCSSPageSize": true})
		if err != nil {
			return nil, err
		}
		var v struct{ Data []byte }
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		data = v.Data
	case "html":
		v, err := c.b.eval(ctx, c.p, `'<!DOCTYPE html>\n' + document.documentElement.outerHTML`)
		if err != nil {
			return nil, err
		}
		data = []byte(text(v))
	case "md":
		v, err := c.b.eval(ctx, c.p, `document.body ? document.body.innerText : ''`)
		if err != nil {
			return nil, err
		}
		data = []byte("# " + title + "\n\n" + text(v))
	case "mhtml":
		raw, err := c.ask(ctx, "Page.captureSnapshot", map[string]any{"format": "mhtml"})
		if err != nil {
			return nil, err
		}
		var v struct{ Data string }
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		data = []byte(v.Data)
	default:
		return nil, fmt.Errorf("Unknown export format: %s", format)
	}
	path, err := outPath(text(c.in.Val("out")), exportName(title)+"."+format)
	if err != nil {
		return nil, err
	}
	if _, err := save(path, bytes.NewReader(data)); err != nil {
		return nil, err
	}
	return done(obj("path", path, "format", format, "url", at)), nil
}

var gsuite = map[string][]string{
	"document":     {"pdf", "docx", "odt", "rtf", "txt", "html", "epub", "md"},
	"spreadsheets": {"xlsx", "ods", "csv", "tsv", "pdf"},
	"presentation": {"pptx", "odp", "pdf", "txt"},
	"drawings":     {"png", "svg", "pdf", "jpeg"},
}

func (c *call) exportGSuite(ctx context.Context) (*jsonx.Object, error) {
	at, _ := c.where(ctx)
	kind, id := "", ""
	if rest, ok := strings.CutPrefix(at, "https://docs.google.com/"); ok {
		if parts := strings.Split(rest, "/"); len(parts) >= 3 && parts[1] == "d" {
			kind, id = parts[0], parts[2]
		}
	}
	allowed := gsuite[kind]
	if allowed == nil || id == "" {
		return nil, errf("Current tab is not a Google Workspace doc (got %s)", at)
	}
	typ := text(c.in.Val("type"))
	if !slices.Contains(allowed, typ) {
		return nil, errf("%s cannot export as %q; allowed: %s", kind, typ, strings.Join(allowed, ", "))
	}
	return c.fetch(ctx, "https://docs.google.com/"+kind+"/d/"+url.PathEscape(id)+"/export?format="+typ)
}
