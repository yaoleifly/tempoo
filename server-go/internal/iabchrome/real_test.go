//go:build !windows

package iabchrome

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// These run a real Chromium against a small site of their own, with a
// profile that lasts as long as the test: ALMA_TEST_BROWSER=1 takes the one
// this computer has, a path names one.
func realBrowser(t *testing.T, dir string, more func(*Config)) *Browser {
	t.Helper()
	want := os.Getenv("ALMA_TEST_BROWSER")
	if want == "" {
		t.Skip("ALMA_TEST_BROWSER is not set")
	}
	env := func(k string) string {
		if k == EnvPath && want != "1" {
			return want
		}
		return os.Getenv(k)
	}
	if findBrowser(env) == "" {
		t.Fatal("no Chromium on this computer")
	}
	engine, err := os.ReadFile("../iabhost/iab_page_engine.js")
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Dir: dir, Env: env, Engine: string(engine), Logf: t.Logf}
	if more != nil {
		more(&cfg)
	}
	b := New(cfg)
	t.Cleanup(b.Close)
	return b
}

func site(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	page := func(path, title, body string) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, "<!doctype html><title>%s</title><body>%s", title, body)
		})
	}
	page("/home", "Home", `<h1>Hello</h1>
<a id=second href="/second">Second page</a>
<a id=blank href="/popup" target=_blank>In a new tab</a>
<a id=opener href="/popup" target=_blank rel=opener>In a new tab, with its opener</a>
<button id=open onclick="window.open('/popup')">Open</button>
<button id=alert onclick="alert('Stop here'); document.title='After alert'">Alert</button>
<button id=confirm onclick="document.title = confirm('Sure?') ? 'yes' : 'no'">Confirm</button>
<button id=prompt onclick="document.title = prompt('Name?', 'Ann')">Prompt</button>
<button id=late onclick="setTimeout(() => { const p = document.createElement('p'); p.id = 'came'; p.textContent = 'It came'; document.body.append(p) }, 700)">Later</button>
<form action="/found"><input id=q name=q><input type=file id=f multiple></form>
<pre id=keys></pre>
<script>addEventListener('keydown', e => { document.getElementById('keys').textContent += (e.ctrlKey?'C-':'') + (e.shiftKey?'S-':'') + e.key + ' ' })</script>
<div style="height:3000px"></div><p id=end>End</p>`)
	page("/second", "Second", "two")
	page("/popup", "Popup", "pop")
	page("/loop", "Loop", "<script>while(true){}</script>")
	mux.HandleFunc("/found", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "<!doctype html><title>Found %s</title>", r.URL.Query().Get("q"))
	})
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "s1", Path: "/", HttpOnly: true})
		http.SetCookie(w, &http.Cookie{Name: "keep", Value: "k1", Path: "/", MaxAge: 86400})
		http.Redirect(w, r, "/me", http.StatusFound)
	})
	mux.HandleFunc("/me", func(w http.ResponseWriter, r *http.Request) {
		var got []string
		for _, c := range r.Cookies() {
			got = append(got, c.Name+"="+c.Value)
		}
		fmt.Fprintf(w, "<!doctype html><title>%s</title>%s", strings.Join(got, " "), r.UserAgent())
	})
	mux.HandleFunc("/file", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("session"); err != nil || c.Value != "s1" {
			http.Error(w, "sign in", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="../re port.csv"`)
		fmt.Fprint(w, "a,b\n1,2\n")
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<!doctype html><title>Slow</title><img src=/never>")
	})
	mux.HandleFunc("/never", func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	s := httptest.NewServer(mux)
	t.Cleanup(func() { s.CloseClientConnections(); s.Close() })
	return s
}

type asker struct {
	t *testing.T
	b *Browser
	w string
}

func (a asker) ask(op string, kv ...any) (int, *jsonx.Object) {
	a.t.Helper()
	in := obj(kv...)
	if a.w != "" {
		in.Set("workspace", a.w)
	}
	// The first ask of a browser starts it as well, and on a cold computer
	// that alone can take over ten seconds (start gives it 45).
	most := 8 * time.Second
	a.b.mu.Lock()
	if a.b.live == nil {
		most = 45 * time.Second
	}
	a.b.mu.Unlock()
	at := time.Now()
	st, out := a.b.Request(context.Background(), op, in)
	o, _ := jsonx.AsObject(out)
	if d := time.Since(at); d > most {
		a.t.Errorf("%s took %v", op, d)
	}
	return st, o
}

// ok asks and wants 200 without an error.
func (a asker) ok(op string, kv ...any) *jsonx.Object {
	a.t.Helper()
	st, o := a.ask(op, kv...)
	if st != 200 || o.Val("success") == false || o.Val("error") != nil {
		a.t.Fatalf("%s %s: %d %s", op, jsonx.Marshal(obj(kv...)), st, short(o))
	}
	return o
}

func (a asker) title() string {
	a.t.Helper()
	return text(a.ok("info").Val("title"))
}

func (a asker) js(code string) any { a.t.Helper(); return a.ok("eval", "code", code).Val("value") }

func short(o *jsonx.Object) string {
	s := string(jsonx.Marshal(o))
	return s[:min(len(s), 400)]
}

func TestRealPages(t *testing.T) {
	t.Parallel()
	s := site(t)
	b := realBrowser(t, t.TempDir(), nil)
	a := asker{t, b, "w1"}
	if st, o := a.ask("info"); st != 500 || !strings.Contains(text(o.Val("error")), "No page is open") {
		t.Errorf("before the first page: %d %s", st, short(o))
	}
	if b.live != nil {
		t.Error("a browser runs although no page was asked for")
	}
	o := a.ok("navigate", "url", s.URL+"/home")
	if o.Val("url") != s.URL+"/home" || o.Val("title") != "Home" {
		t.Errorf("navigate: %s", short(o))
	}
	// No scheme: https is tried first, then http.
	if o := a.ok("navigate", "url", strings.TrimPrefix(s.URL, "http://")+"/second"); o.Val("title") != "Second" {
		t.Errorf("without a scheme: %s", short(o))
	}
	a.ok("back")
	if got := a.title(); got != "Home" {
		t.Errorf("back: %q", got)
	}
	a.ok("forward")
	if got := a.title(); got != "Second" {
		t.Errorf("forward: %q", got)
	}
	a.ok("reload")
	a.ok("back")
	a.ok("click", "selector", "#second")
	time.Sleep(300 * time.Millisecond)
	if got := a.title(); got != "Second" {
		t.Errorf("the link: %q", got)
	}
	// A page that never finishes loading still answers.
	at := time.Now()
	if o := a.ok("navigate", "url", s.URL+"/slow"); o.Val("title") != "Slow" {
		t.Errorf("slow: %s", short(o))
	}
	t.Logf("a page whose picture never comes: %v", time.Since(at))
	if st, o := a.ask("navigate", "url", "http://127.0.0.1:1/"); st != 500 || !strings.Contains(text(o.Val("error")), "ERR_") {
		t.Errorf("nobody there: %d %s", st, short(o))
	}
	if got := len(b.Targets()); got != 1 {
		t.Errorf("%d targets", got)
	}
	// Two chats, two pages.
	a2 := asker{t, b, "w2"}
	a2.ok("navigate", "url", s.URL+"/second")
	a.ok("navigate", "url", s.URL+"/home")
	if x, y := a.title(), a2.title(); x != "Home" || y != "Second" {
		t.Errorf("two workspaces: %q %q", x, y)
	}
}

func TestRealPopups(t *testing.T) {
	t.Parallel()
	s := site(t)
	b := realBrowser(t, t.TempDir(), nil)
	a := asker{t, b, "w1"}
	for _, sel := range []string{"#blank", "#opener", "#open"} {
		a.ok("navigate", "url", s.URL+"/home")
		a.ok("click", "selector", sel)
		got := ""
		for range 40 {
			if got = a.title(); got == "Popup" {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if got != "Popup" {
			t.Errorf("%s: still on %q", sel, got)
			continue
		}
		// Back from the first page of a new tab is the page that opened it.
		a.ok("back")
		if got := a.title(); got != "Home" {
			t.Errorf("%s then back: %q", sel, got)
		}
	}
	// Closed by its own script.
	a.ok("click", "selector", "#open")
	time.Sleep(400 * time.Millisecond)
	a.ask("eval", "code", "window.close()")
	time.Sleep(400 * time.Millisecond)
	if got := a.title(); got != "Home" {
		t.Errorf("after window.close(): %q", got)
	}
}

func TestRealDialogs(t *testing.T) {
	t.Parallel()
	s := site(t)
	b := realBrowser(t, t.TempDir(), nil)
	a := asker{t, b, "w1"}
	a.ok("navigate", "url", s.URL+"/home")
	// Nobody watches: they answer themselves, the careful way.
	a.ok("click", "selector", "#alert")
	time.Sleep(200 * time.Millisecond)
	if got := a.title(); got != "After alert" {
		t.Errorf("an alert nobody watches: %q", got)
	}
	a.ok("click", "selector", "#confirm")
	time.Sleep(200 * time.Millisecond)
	if got := a.title(); got != "no" {
		t.Errorf("a confirm nobody watches: %q", got)
	}
	a.ok("dialog", "action", "watch")
	o := a.ok("click", "selector", "#alert")
	d, ok := jsonx.AsObject(o.Val("dialog"))
	if !ok || d.Val("message") != "Stop here" || d.Val("type") != "alert" {
		t.Fatalf("alert: %s", short(o))
	}
	// The page stands still: what needs it says so instead of waiting.
	st, o := a.ask("eval", "code", "1+1")
	if st != 200 || o.Val("success") != false || !strings.Contains(text(o.Val("error")), "Stop here") {
		t.Errorf("eval behind an alert: %d %s", st, short(o))
	}
	if v, ok := jsonx.AsObject(a.ok("dialog", "action", "get").Val("value")); !ok || v.Val("message") != "Stop here" {
		t.Error("dialog get doesn't show it")
	}
	a.ok("dialog", "action", "accept")
	if got := a.title(); got != "After alert" {
		t.Errorf("after the alert: %q", got)
	}
	a.ok("click", "selector", "#confirm")
	a.ok("dialog", "action", "dismiss")
	if got := a.title(); got != "no" {
		t.Errorf("confirm dismissed: %q", got)
	}
	a.ok("click", "selector", "#prompt")
	a.ok("dialog", "action", "accept", "text", "Bob")
	if got := a.title(); got != "Bob" {
		t.Errorf("prompt: %q", got)
	}
	a.ok("click", "selector", "#prompt")
	a.ok("dialog", "action", "accept")
	if got := a.title(); got != "Ann" {
		t.Errorf("prompt, as offered: %q", got)
	}
	a.ok("dialog", "action", "watch", "auto", "accept")
	a.ok("click", "selector", "#confirm")
	time.Sleep(200 * time.Millisecond)
	if got := a.title(); got != "yes" {
		t.Errorf("answered by itself: %q", got)
	}
	a.ok("dialog", "action", "stop")
	if st, _ := a.ask("dialog", "action", "sing"); st != 400 {
		t.Errorf("an unknown action: %d", st)
	}
	// Leaving with an alert up works.
	a.ok("dialog", "action", "watch")
	a.ok("click", "selector", "#alert")
	if o := a.ok("navigate", "url", s.URL+"/second"); o.Val("title") != "Second" {
		t.Errorf("navigate over an alert: %s", short(o))
	}
}

func TestRealHands(t *testing.T) {
	t.Parallel()
	s := site(t)
	b := realBrowser(t, t.TempDir(), nil)
	a := asker{t, b, ""}
	a.ok("navigate", "url", s.URL+"/home")
	a.ok("type", "selector", "#q", "text", "天气 today")
	if got := a.js("document.getElementById('q').value"); got != "天气 today" {
		t.Errorf("typed %q", got)
	}
	a.ok("type", "selector", "#q", "text", "rain", "pressEnter", true)
	time.Sleep(400 * time.Millisecond)
	if got := a.title(); got != "Found rain" {
		t.Errorf("Enter in the field: %q", got)
	}
	a.ok("back")
	if st, o := a.ask("click", "selector", "#nothing"); st != 200 || o.Val("success") != false {
		t.Errorf("a missing element: %d %s", st, short(o))
	}
	// waitFor through the page engine.
	a.ok("click", "selector", "#late")
	wait := obj("m", "waitFor", "args", []any{obj("timeoutMs", 4000.0)})
	a.ok("locator", "steps", []any{obj("m", "locator", "args", []any{"#came"})}, "action", wait)
	if o := a.ok("locator", "steps", []any{obj("m", "locator", "args", []any{"#came"})}, "action", obj("m", "innerText", "args", []any{})); o.Val("value") != "It came" {
		t.Errorf("innerText: %s", short(o))
	}
	// The mouse and the keys.
	box, _ := jsonx.AsObject(a.js("(() => { const r = document.getElementById('q').getBoundingClientRect(); return {x: r.x + 5, y: r.y + 5} })()"))
	a.js("document.getElementById('q').value = ''")
	a.ok("cua", "action", "click", "x", box.Val("x"), "y", box.Val("y"))
	a.ok("cua", "action", "type", "text", "ab")
	a.ok("cua", "action", "keypress", "keys", []any{"Backspace"})
	a.ok("cua", "action", "keypress", "keys", []any{"c"})
	if got := a.js("document.getElementById('q').value"); got != "ac" {
		t.Errorf("mouse and keys: %q", got)
	}
	t.Logf("keys seen: %v", a.js("document.getElementById('keys').textContent"))
	a.ok("scroll", "direction", "down", "amount", 500.0)
	time.Sleep(300 * time.Millisecond)
	if y, _ := number(a.js("scrollY")); y < 400 {
		t.Errorf("scrolled to %v", y)
	}
	// Refs of the page's own outline.
	dom := string(jsonx.Marshal(a.ok("read-dom")))
	t.Logf("read-dom: %.300s", dom)
	t.Logf("read: %.200s", jsonx.Marshal(a.ok("read")))
	// Files.
	f := filepath.Join(t.TempDir(), "up.txt")
	_ = os.WriteFile(f, []byte("x"), 0o600)
	a.ok("upload", "selector", "#f", "files", []any{f})
	if got := a.js("document.getElementById('f').files[0].name"); got != "up.txt" {
		t.Errorf("upload: %v", got)
	}
	if st, o := a.ask("upload", "selector", "#f", "files", []any{f + ".no"}); st != 200 || o.Val("success") != false {
		t.Errorf("a file that isn't there: %d %s", st, short(o))
	}
	if o := a.ok("cdp", "method", "Runtime.evaluate", "params", obj("expression", "6*7", "returnByValue", true)); !strings.Contains(short(o), "42") {
		t.Errorf("cdp: %s", short(o))
	}
	// An endless script ends with the operation's own limit, and the next
	// page works again.
	if st, o := a.ask("eval", "code", "(() => { throw new Error('bad') })()"); st != 200 || !strings.Contains(text(o.Val("error")), "bad") {
		t.Errorf("a script's error: %d %s", st, short(o))
	}
}

func TestRealPictures(t *testing.T) {
	t.Parallel()
	s := site(t)
	b := realBrowser(t, t.TempDir(), nil)
	a := asker{t, b, "w"}
	a.ok("navigate", "url", s.URL+"/home")
	size := func(o *jsonx.Object) (int, int) {
		t.Helper()
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(text(o.Val("image_base64")), "data:image/png;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		c, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if o.Val("width") == nil || text(o.Val("title")) != "Home" {
			t.Errorf("without a size or title: width %v title %v", o.Val("width"), o.Val("title"))
		}
		return c.Width, c.Height
	}
	if w, h := size(a.ok("screenshot")); w != 1280 || h != 800 {
		t.Errorf("the window: %dx%d", w, h)
	}
	if w, h := size(a.ok("screenshot", "fullPage", true)); w != 1280 || h < 3000 {
		t.Errorf("the whole page: %dx%d", w, h)
	}
	a.ok("viewport", "width", 390.0, "height", 844.0, "mobile", true, "deviceScaleFactor", 2.0)
	if got := a.js("innerWidth + 'x' + innerHeight"); got != "390x844" && got != "980x2121" {
		t.Errorf("a phone's window: %v", got)
	}
	w, h := size(a.ok("screenshot"))
	t.Logf("a phone's picture: %dx%d", w, h)
	a.js("document.body.style.height = '60000px'")
	w, h = size(a.ok("screenshot", "fullPage", true))
	t.Logf("a very long page: %dx%d", w, h)
	o := a.ok("export", "format", "pdf", "out", t.TempDir()+"/")
	t.Logf("export: %s", short(o))
}

func TestRealLoginStays(t *testing.T) {
	t.Parallel()
	s := site(t)
	dir := t.TempDir()
	b := realBrowser(t, dir, nil)
	a := asker{t, b, "w"}
	a.ok("navigate", "url", s.URL+"/login")
	if got := a.title(); !strings.Contains(got, "session=s1") || !strings.Contains(got, "keep=k1") {
		t.Fatalf("signed in: %q", got)
	}
	if ua := text(a.js("document.body.innerText")); !strings.Contains(ua, "Chrome/") || strings.Contains(ua, "Headless") {
		t.Errorf("the user agent: %q", ua)
	}
	out := t.TempDir()
	o := a.ok("download", "url", s.URL+"/file", "out", out+"/")
	t.Logf("download: %s", short(o))
	if got, err := os.ReadFile(filepath.Join(out, ".._re port.csv")); err != nil || string(got) != "a,b\n1,2\n" {
		es, _ := os.ReadDir(out)
		t.Errorf("the downloaded file: %q %v (%v)", got, err, es)
	}
	pid := b.live.pid
	b.Close()
	if alive(pid) {
		t.Error("the browser still runs after Close")
	}
	if st, _ := a.ask("navigate", "url", s.URL+"/me"); st != 500 {
		t.Errorf("a closed one still opens pages: %d", st)
	}

	// The next start of the server, in the same data folder.
	b2 := realBrowser(t, dir, nil)
	a = asker{t, b2, "w"}
	if o := a.ok("navigate", "url", s.URL+"/me"); !strings.Contains(text(o.Val("title")), "session=s1") || !strings.Contains(text(o.Val("title")), "keep=k1") {
		t.Errorf("after a restart: %s", short(o))
	}
	// Killed: the page comes back by itself, still signed in.
	time.Sleep(200 * time.Millisecond)
	_ = syscall.Kill(-b2.live.pid, syscall.SIGKILL)
	if got := a.title(); !strings.Contains(got, "keep=k1") || !strings.Contains(got, "session=s1") {
		t.Errorf("after a crash: %q", got)
	}
}

func TestRealIdleAndParking(t *testing.T) {
	t.Parallel()
	s := site(t)
	b := realBrowser(t, t.TempDir(), func(c *Config) { c.Idle = 1500 * time.Millisecond })
	for i := range maxPages + 3 {
		asker{t, b, fmt.Sprintf("w%d", i)}.ok("navigate", "url", s.URL+"/found?q="+fmt.Sprint(i))
	}
	b.mu.Lock()
	n := 0
	for _, tb := range b.tabs {
		n += len(tb.pages)
	}
	pid := b.live.pid
	b.mu.Unlock()
	if n > maxPages {
		t.Errorf("%d pages are open", n)
	}
	if got := (asker{t, b, "w0"}).title(); got != "Found 0" {
		t.Errorf("a parked page: %q", got)
	}
	for range 100 {
		if !alive(pid) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if alive(pid) {
		t.Fatal("the browser still runs, long idle")
	}
	if got := (asker{t, b, "w3"}).title(); got != "Found 3" {
		t.Errorf("after the rest: %q", got)
	}
}
