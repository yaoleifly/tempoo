package iabchrome

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const navigateTimeout = 20 * time.Second

// settleTimeout is how long a page whose text is there may take for the
// rest: a picture or a stream that never ends holds nobody up for longer.
const settleTimeout = 5 * time.Second

var (
	errPageGone = errors.New("The page closed.")
	errNoPage   = errors.New("No page is open in the server's browser yet. Open one first: alma iab goto <url>.")
)

// on is every event of the browser, in order.
func (b *Browser) on(l *live, e event) {
	switch e.method {
	case "Target.targetCreated":
		var v struct {
			TargetInfo struct{ TargetID, Type, OpenerID string }
		}
		if json.Unmarshal(e.params, &v) != nil || v.TargetInfo.Type != "page" || v.TargetInfo.OpenerID == "" {
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		opener := l.byTarget[v.TargetInfo.OpenerID]
		if opener == nil || l.byTarget[v.TargetInfo.TargetID] != nil {
			return
		}
		t := opener.t
		if t.joining == 0 {
			t.joined = make(chan struct{})
		}
		t.joining++
		go b.join(l, t, v.TargetInfo.TargetID)
	case "Target.targetInfoChanged":
		var v struct {
			TargetInfo struct{ TargetID, URL, Title string }
		}
		if json.Unmarshal(e.params, &v) != nil {
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if p := l.byTarget[v.TargetInfo.TargetID]; p != nil && p.t.shown() == p {
			p.t.look(v.TargetInfo.URL, v.TargetInfo.Title)
		}
	case "Target.targetDestroyed", "Target.targetCrashed":
		var v struct{ TargetID string }
		if json.Unmarshal(e.params, &v) != nil {
			return
		}
		b.mu.Lock()
		p := l.byTarget[v.TargetID]
		if p != nil {
			b.removeLocked(p)
		}
		b.mu.Unlock()
		if p != nil && e.method == "Target.targetCrashed" {
			l.c.start("", "Target.closeTarget", map[string]any{"targetId": v.TargetID})
		}
	case "Page.lifecycleEvent":
		var v struct{ FrameID, LoaderID, Name string }
		if json.Unmarshal(e.params, &v) != nil {
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		p := l.bySession[e.session]
		if p == nil || v.FrameID != p.target {
			return // a frame inside the page
		}
		switch v.Name {
		case "init":
			p.loaders[v.LoaderID] = true
			p.dom, p.loaded = false, false
			p.t.boxes = nil // they were of the page before
		case "DOMContentLoaded":
			p.dom = true
		case "load":
			p.dom, p.loaded = true, true
		default:
			return
		}
		p.touch()
	case "Page.javascriptDialogOpening":
		var v struct{ URL, Message, Type, DefaultPrompt string }
		if json.Unmarshal(e.params, &v) != nil {
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		p := l.bySession[e.session]
		if p == nil {
			return
		}
		accept := v.Type == "alert" || v.Type == "beforeunload"
		if p.t.watching && v.Type != "beforeunload" {
			if p.t.auto == "" {
				p.dlg = obj("type", v.Type, "message", v.Message, "url", v.URL)
				if v.Type == "prompt" {
					p.dlg.Set("defaultPrompt", v.DefaultPrompt)
				}
				p.touch()
				return
			}
			accept = p.t.auto == "accept"
		}
		// Not waited for: this is the goroutine its answer's events come on.
		l.c.start(p.session, "Page.handleJavaScriptDialog", map[string]any{"accept": accept, "promptText": v.DefaultPrompt})
	case "Page.javascriptDialogClosed":
		b.mu.Lock()
		if p := l.bySession[e.session]; p != nil {
			p.dlg = nil
			p.touch()
		}
		b.mu.Unlock()
	case "Fetch.requestPaused":
		var v struct{ RequestID string }
		if json.Unmarshal(e.params, &v) == nil {
			l.c.start(e.session, "Fetch.continueRequest", map[string]any{"requestId": v.RequestID})
		}
	case "Fetch.authRequired":
		var v struct {
			RequestID     string
			AuthChallenge struct{ Source string }
		}
		if json.Unmarshal(e.params, &v) != nil {
			return
		}
		answer := map[string]any{"response": "Default"}
		if v.AuthChallenge.Source == "Proxy" && l.proxyUser != nil {
			pw, _ := l.proxyUser.Password()
			answer = map[string]any{"response": "ProvideCredentials", "username": l.proxyUser.Username(), "password": pw}
		}
		l.c.start(e.session, "Fetch.continueWithAuth", map[string]any{"requestId": v.RequestID, "authChallengeResponse": answer})
	}
}

func (t *tab) shown() *page {
	if len(t.pages) == 0 {
		return nil
	}
	return t.pages[len(t.pages)-1]
}

// look remembers where the tab is.
func (t *tab) look(url, title string) {
	if url == "" || url == "about:blank" {
		return
	}
	t.url, t.title = url, title
}

func (b *Browser) removeLocked(p *page) {
	delete(p.l.byTarget, p.target)
	delete(p.l.bySession, p.session)
	p.gone, p.dlg = true, nil
	p.touch()
	for i, q := range p.t.pages {
		if q == p {
			p.t.pages = append(p.t.pages[:i:i], p.t.pages[i+1:]...)
			break
		}
	}
}

// join makes a pop-up the tab's page.
func (b *Browser) join(l *live, t *tab, target string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := b.attach(ctx, l, t, target)
	b.mu.Lock()
	defer b.mu.Unlock()
	if t.joining--; t.joining == 0 {
		close(t.joined)
	}
	if err != nil && l.c.alive() {
		b.cfg.Logf("[browser] a new window: %v", err)
	}
}

func (b *Browser) attach(ctx context.Context, l *live, t *tab, target string) (*page, error) {
	raw, err := l.c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": target, "flatten": true})
	if err != nil {
		return nil, err
	}
	var v struct{ SessionID string }
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	p := &page{l: l, t: t, target: target, session: v.SessionID, changed: make(chan struct{}), loaders: map[string]bool{}}
	b.mu.Lock()
	l.byTarget[target], l.bySession[p.session] = p, p
	b.mu.Unlock()
	_, err = l.c.call(ctx, p.session, "Page.enable", nil)
	if err == nil {
		_, err = l.c.call(ctx, p.session, "Page.setLifecycleEventsEnabled", map[string]any{"enabled": true})
	}
	if err == nil && l.proxyUser != nil {
		_, err = l.c.call(ctx, p.session, "Fetch.enable", map[string]any{"handleAuthRequests": true})
	}
	if err == nil {
		err = b.applyView(ctx, p)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err == nil && (p.gone || b.live != l) {
		err = errPageGone
	}
	if err != nil {
		b.removeLocked(p)
		return nil, err
	}
	t.pages = append(t.pages, p)
	return p, nil
}

// applyView gives the page the size and the name the tab has.
func (b *Browser) applyView(ctx context.Context, p *page) error {
	b.mu.Lock()
	view, ua := p.t.view, p.t.viewUA
	b.mu.Unlock()
	mobile := false
	if view == nil {
		view = map[string]any{"width": viewW, "height": viewH, "deviceScaleFactor": 1, "mobile": false}
	} else {
		mobile = view["mobile"] == true
	}
	if ua == "" {
		ua = p.l.ua
	}
	_, err := p.l.c.call(ctx, p.session, "Emulation.setDeviceMetricsOverride", view)
	if err != nil {
		return err
	}
	touch := map[string]any{"enabled": mobile}
	if mobile {
		touch["maxTouchPoints"] = 5
	}
	_, _ = p.l.c.call(ctx, p.session, "Emulation.setTouchEmulationEnabled", touch)
	if ua != "" {
		_, _ = p.l.c.call(ctx, p.session, "Emulation.setUserAgentOverride", map[string]any{"userAgent": ua})
	}
	return nil
}

// pageOf is the page the tab shows, opened when it has none. fresh: it was
// opened now and is blank.
func (b *Browser) pageOf(ctx context.Context, t *tab) (p *page, fresh bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	b.mu.Lock()
	joined := t.joined
	if t.joining == 0 {
		joined = nil
	}
	b.mu.Unlock()
	if joined != nil {
		select {
		case <-joined:
		case <-time.After(5 * time.Second):
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	b.mu.Lock()
	p = t.shown()
	b.mu.Unlock()
	if p != nil && p.l.c.alive() {
		return p, false, nil
	}
	l, err := b.running(ctx)
	if err != nil {
		return nil, false, err
	}
	b.parkOthers(l, t)
	raw, err := l.c.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"})
	if err != nil {
		return nil, false, err
	}
	var v struct{ TargetID string }
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, false, err
	}
	p, err = b.attach(ctx, l, t, v.TargetID)
	if err != nil {
		l.c.start("", "Target.closeTarget", map[string]any{"targetId": v.TargetID})
	}
	return p, true, err
}

// parkOthers closes the pages nobody looked at for the longest time, when
// one more would be too many. Their tabs open again where they were.
func (b *Browser) parkOthers(l *live, t *tab) {
	b.mu.Lock()
	defer b.mu.Unlock()
	open := 0
	for _, o := range b.sortedLocked() {
		if o == t || len(o.pages) == 0 {
			continue
		}
		if open++; open < maxPages || o.busy > 0 {
			continue
		}
		for _, p := range append([]*page(nil), o.pages...) {
			b.removeLocked(p)
			l.c.start("", "Target.closeTarget", map[string]any{"targetId": p.target})
		}
	}
}

// navigate opens an address in the page and waits until it is there.
func (b *Browser) navigate(ctx context.Context, p *page, url string) error {
	ctx, cancel := context.WithTimeout(ctx, navigateTimeout)
	defer cancel()
	b.mu.Lock()
	p.loaders = map[string]bool{}
	b.mu.Unlock()
	raw, err := p.l.c.call(ctx, p.session, "Page.navigate", map[string]any{"url": url})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return errf("In-app browser navigation timed out after 20000ms")
		}
		return err
	}
	var v struct {
		LoaderID, ErrorText string
		IsDownload          bool
	}
	_ = json.Unmarshal(raw, &v)
	if v.IsDownload {
		return errf("%s is a file to download, not a page. Get it with: alma iab download <url> --out <file>", url)
	}
	if v.ErrorText != "" {
		return errf("%s didn't open: %s", url, v.ErrorText)
	}
	if v.LoaderID == "" {
		return nil // within the same page
	}
	return b.waitLoad(ctx, p, func() bool { return p.loaders[v.LoaderID] })
}

// waitLoad waits for the load of a page that has begun; one whose text is
// there counts when the rest takes too long.
func (b *Browser) waitLoad(ctx context.Context, p *page, begun func() bool) error {
	var enough <-chan time.Time
	for {
		b.mu.Lock()
		done, dom := begun() && p.loaded, begun() && p.dom
		held, gone, changed := p.dlg != nil, p.gone, p.changed
		b.mu.Unlock()
		if gone {
			return errPageGone
		}
		if done || held {
			return nil
		}
		if dom && enough == nil {
			enough = time.After(settleTimeout)
		}
		select {
		case <-changed:
		case <-enough:
			if dom {
				return nil
			}
			enough = nil // another page came in between
		case <-ctx.Done():
			if dom {
				return nil
			}
			return errf("In-app browser navigation timed out after 20000ms")
		}
	}
}

// eval runs an expression in the page and gives its value.
func (b *Browser) eval(ctx context.Context, p *page, expr string) (any, error) {
	b.mu.Lock()
	dlg := p.dlg
	b.mu.Unlock()
	if dlg != nil {
		return nil, &dialogError{dlg, false}
	}
	raw, err := b.await(ctx, p, "Runtime.evaluate", map[string]any{
		"expression": expr, "awaitPromise": true, "returnByValue": true, "userGesture": true,
	})
	if errors.Is(err, context.DeadlineExceeded) {
		p.l.c.start(p.session, "Runtime.terminateExecution", nil) // an endless loop would hold the page
		return nil, errors.New("The page didn't answer in time.")
	}
	if err != nil {
		return nil, err
	}
	return evalValue(raw)
}

// await is a command to the page that ends early when the page goes, or
// when a dialog of it waits for the caller, who is the one waiting here.
func (b *Browser) await(ctx context.Context, p *page, method string, params any) (json.RawMessage, error) {
	b.mu.Lock()
	before := p.dlg
	b.mu.Unlock()
	id, ch := p.l.c.start(p.session, method, params)
	for {
		b.mu.Lock()
		dlg, gone, changed := p.dlg, p.gone, p.changed
		b.mu.Unlock()
		if dlg != nil && dlg != before || gone {
			// The answer may have come first.
			select {
			case r := <-ch:
				return r.result, r.err
			default:
			}
			p.l.c.forget(id)
			if gone {
				return nil, errPageGone
			}
			return nil, &dialogError{dlg, true}
		}
		select {
		case r := <-ch:
			return r.result, r.err
		case <-changed:
		case <-ctx.Done():
			p.l.c.forget(id)
			return nil, ctx.Err()
		}
	}
}

// dialogError: a dialog of the page waits for an answer. during: the
// command itself brought it up.
type dialogError struct {
	dlg    *jsonx.Object
	during bool
}

func (e *dialogError) Error() string {
	msg := text(e.dlg.Val("message"))
	if r := []rune(msg); len(r) > 200 {
		msg = string(r[:200]) + "…"
	}
	return fmt.Sprintf("The page shows a dialog (%s: %q) and waits for the answer: alma iab dialog accept | dismiss", text(e.dlg.Val("type")), msg)
}

func evalValue(raw json.RawMessage) (any, error) {
	v, err := jsonx.Parse(raw)
	if err != nil {
		return nil, err
	}
	o, _ := jsonx.AsObject(v)
	if o == nil {
		return nil, nil
	}
	res, _ := jsonx.AsObject(o.Val("result"))
	if ex, ok := jsonx.AsObject(o.Val("exceptionDetails")); ok {
		msg, _ := ex.Val("text").(string)
		if e, ok := jsonx.AsObject(ex.Val("exception")); ok {
			if d, _ := e.Val("description").(string); d != "" {
				msg = d
			} else if val, has := e.Get("value"); has {
				msg = jsonx.ToString(val)
			}
		}
		if i := strings.Index(msg, "\n    at "); i > 0 {
			msg = msg[:i] // its stack is the wrapper's
		}
		return nil, errors.New(msg)
	}
	if res == nil {
		return nil, nil
	}
	if u, _ := res.Val("unserializableValue").(string); u != "" {
		return u, nil // NaN, Infinity, 10n
	}
	return res.Val("value"), nil
}

// leftPage: the page went away under a script, which is what a click on a
// link does.
func leftPage(err error) bool {
	if errors.Is(err, errPageGone) {
		return true
	}
	s := err.Error()
	return strings.Contains(s, "navigated or closed") || strings.Contains(s, "context was destroyed") || strings.Contains(s, "Cannot find context")
}
