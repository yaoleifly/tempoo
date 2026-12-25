package herdr

// B100: Herdr Core's setup routes and POST /api/herdr/open-url
// (registerHerdrRoutes in electron/herdr/index.ts, open-url.ts).
//
// The routes' checks, answers and statuses are Go's, and so is open-url's
// whole run: the URL check (openableUrl), the system opener (launchUrl)
// and the watch for the browser window the page landed in (openUrlHere).
// Node keeps what only it holds, one bridge op each (go-b88-bridge.ts):
// the setup's state machine (setup.state/install, waitOnline,
// ensureOnline), the screen helper's window list, and the Chrome Relay
// tab.

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
)

func (s *Service) registerB100(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/herdr/setup", Group, false, s.getSetup)
	r.Handle(http.MethodPost, "/api/herdr/setup/install", Group, true, s.setupAction("install"))
	r.Handle(http.MethodPost, "/api/herdr/setup/start", Group, true, s.setupAction("start"))
	r.Handle(http.MethodPost, "/api/herdr/open-url", Group, true, s.openURL)
}

// ---- setup -----------------------------------------------------------------

// setupAnswer is {online, ...setup.state()} from the bridge's setup op.
func (h *hubSession) setup(action string) (out *jsonx.Object, has, ok bool, err error) {
	a := jsonx.NewObject()
	a.Set("action", action)
	o, err := h.op("setup", a, action != "state")
	if err != nil {
		return nil, false, false, err
	}
	if has, _ = o.Val("has").(bool); !has {
		return nil, false, false, nil
	}
	ok, _ = o.Val("ok").(bool)
	t, _ := o.Val("state").(string)
	v, good := parseText(t)
	st, isObj := jsonx.AsObject(v)
	if !good || !isObj {
		if !h.wrote {
			return nil, false, false, errHubDefer
		}
		v, _ = jsonx.Parse([]byte(t))
		if st, isObj = jsonx.AsObject(v); !isObj {
			st = jsonx.NewObject()
		}
	}
	out = jsonx.NewObject()
	out.Set("online", o.Val("online") == true)
	for _, k := range st.Keys() {
		out.Set(k, st.Val(k))
	}
	return out, true, ok, nil
}

func unsupported(w http.ResponseWriter, r *http.Request) {
	rpcError(w, r, http.StatusBadRequest, "unsupported", "not available in this session")
}

// getSetup is GET /api/herdr/setup.
func (s *Service) getSetup(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if o, ok := s.setupIdle(r.Context()); ok {
		httpx.JSON(w, r, http.StatusOK, o)
		return nil
	}
	h, cancel := s.readSession(r)
	defer cancel()
	out, has, _, err := h.setup("state")
	if err != nil {
		return hubFailed(w, r, err)
	}
	if !has {
		st, err := h.state(false, false, false)
		if err != nil {
			return hubFailed(w, r, err)
		}
		out = jsonx.NewObject()
		out.Set("online", st.online)
		out.Set("phase", "unsupported")
	}
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

// setupAction is POST /api/herdr/setup/install and /setup/start.
func (s *Service) setupAction(action string) func(http.ResponseWriter, *http.Request, []byte, bool) error {
	return func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		out, has, ok, err := s.session(r).setup(action)
		if err != nil {
			return hubFailed(w, r, err)
		}
		if !has {
			unsupported(w, r)
			return nil
		}
		status := http.StatusOK
		if !ok {
			status = http.StatusBadGateway
		}
		httpx.JSON(w, r, status, out)
		return nil
	}
}

// ---- open-url --------------------------------------------------------------

// openURLWaitMs is OPEN_URL_WAIT_MS: how long a browser gets to show the page.
const (
	openURLWaitMs = 6000
	openURLPollMs = 150
	openURLSettle = 1500
	maxOpenURLLen = 8192
)

var urlScheme = lazyre.New(`^[A-Za-z][A-Za-z0-9+.\-]*:`)

// openableURL is openableUrl: the normalized http(s) URL (ok), or bad for
// what Node refuses with a 400; neither leaves the call to Node (a URL
// Go's parser does not read as WHATWG does).
func openableURL(raw any) (u string, ok, bad bool) {
	s, isStr := raw.(string)
	if !isStr || len(utf16.Encode([]rune(s))) > maxOpenURLLen {
		return "", false, true
	}
	t := jsonx.TrimJS(s)
	if p, good := providers.ParseFetchURL(t); good {
		if p.Path == "" && p.RawPath == "" {
			p.Path = "/"
		}
		return p.String(), true, false
	}
	// The scheme WHATWG reads: leading and trailing C0 controls and
	// spaces stripped, tabs and newlines dropped. No valid one means no
	// URL (there is no base); one but http(s) is refused; an http(s) URL
	// Go cannot vouch for is Node's to judge.
	u8 := strings.TrimFunc(t, func(r rune) bool { return r <= 0x20 })
	u8 = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(u8)
	m := urlScheme.FindString(u8)
	if m == "" {
		return "", false, true
	}
	switch strings.ToLower(m) {
	case "http:", "https:":
		return "", false, false
	}
	return "", false, true // parsed or not, not http(s)
}

// windowRow is a ScreenWindowRow, the fields openUrlHere reads.
type windowRow struct {
	id       float64
	app      string
	title    string
	bundleID string
	focused  bool
}

var ownBundle = lazyre.New(`(?i)^com\.yetone\.alma`)
var ownApp = lazyre.New(`(?i)^alma$`)

func (w windowRow) own() bool {
	if w.bundleID != "" {
		return ownBundle.MatchString(w.bundleID)
	}
	return ownApp.MatchString(w.app)
}

func (w windowRow) object() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("id", w.id)
	o.Set("app", w.app)
	o.Set("title", w.title)
	if w.bundleID != "" {
		o.Set("bundleId", w.bundleID)
	}
	return o
}

// openURLDeps is OpenUrlDeps.
type openURLDeps struct {
	platform string
	launch   func(url string) error
	windows  func() ([]windowRow, bool) // ok=false: no screen helper (null)
	sleep    func(ms int)
	now      func() time.Time
}

// openURLHere is openUrlHere: the window the page showed in, or nil.
func openURLHere(url string, d openURLDeps) (*windowRow, error) {
	watch := d.platform == "darwin"
	before := map[float64]string{}
	if watch {
		rows, _ := d.windows()
		for _, w := range rows {
			before[w.id] = w.title
		}
	}
	if err := d.launch(url); err != nil {
		return nil, err
	}
	if !watch {
		return nil, nil
	}
	started := d.now()
	for {
		rows, ok := d.windows()
		if !ok {
			return nil, nil
		}
		for _, w := range rows {
			if !w.focused || w.own() {
				continue
			}
			title, seen := before[w.id]
			if !seen || title != w.title || d.now().Sub(started) >= openURLSettle*time.Millisecond {
				return &w, nil
			}
			break // rows.find: the first focused non-Alma window only
		}
		if d.now().Sub(started) >= openURLWaitMs*time.Millisecond {
			return nil, nil
		}
		d.sleep(openURLPollMs)
	}
}

// launchURL is launchUrl: the system opener, argv only, with execFile's
// error messages.
func launchURL(url string) error {
	file, args := "xdg-open", []string{url}
	switch runtime.GOOS {
	case "darwin":
		file = "open"
	case "windows":
		file, args = "rundll32", []string{"url.dll,FileProtocolHandler", url}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, file, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if errors.Is(err, exec.ErrNotFound) {
		return errors.New("spawn " + file + " ENOENT")
	}
	return errors.New("Command failed: " + file + " " + strings.Join(args, " ") + "\n" + stderr.String())
}

// windows is the bridge's windows op; ok=false for null (no helper, an
// error, or the bridge gone).
func (h *hubSession) windows() ([]windowRow, bool) {
	o, err := h.op("windows", nil, false)
	if err != nil {
		return nil, false
	}
	rows, isArr := o.Val("rows").([]any)
	if !isArr {
		return nil, false
	}
	out := make([]windowRow, 0, len(rows))
	for _, x := range rows {
		r, _ := jsonx.AsObject(x)
		if r == nil {
			continue
		}
		var w windowRow
		w.id, _ = r.Val("id").(float64)
		w.app, _ = r.Val("app").(string)
		w.title, _ = r.Val("title").(string)
		w.bundleID, _ = r.Val("bundleId").(string)
		w.focused = r.Val("focused") == true
		out = append(out, w)
	}
	return out, true
}

// openURL is POST /api/herdr/open-url.
func (s *Service) openURL(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	o := jsonx.NewObject()
	if len(body) > 0 || over {
		if hasSurrogateEscape(body) || !utf8.Valid(body) {
			return httpx.ErrDefer
		}
		var ok bool
		if o, ok = httpx.JSONBody(r, body, over); !ok {
			return httpx.ErrDefer
		}
	}
	u, ok, bad := openableURL(o.Val("url"))
	if bad {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "expected {url} with an http(s) link")
		return nil
	}
	if !ok {
		return httpx.ErrDefer
	}
	h := s.session(r)
	if o.Val("chrome") == true {
		a := jsonx.NewObject()
		a.Set("url", u)
		c, err := h.op("chrome-open", a, true)
		if errors.Is(err, errHubDefer) {
			return httpx.ErrDefer
		}
		switch {
		case err != nil:
			log.Printf("[herdr] open-url in Chrome failed, opening it the usual way: %v", err)
		case c.Val("error") != nil:
			log.Printf("[herdr] open-url in Chrome failed, opening it the usual way: %v", c.Val("error"))
		case c.Val("connected") == true:
			tab := jsonx.NewObject()
			tab.Set("tabId", c.Val("tabId"))
			out := jsonx.NewObject()
			out.Set("ok", true)
			out.Set("chrome", tab)
			httpx.JSON(w, r, http.StatusOK, out)
			return nil
		}
	}
	launch := s.launch
	if launch == nil {
		launch = launchURL
	}
	win, err := openURLHere(u, openURLDeps{
		platform: runtime.GOOS,
		launch: func(u string) error {
			h.wrote = true // the page is open: no deferral after this
			return launch(u)
		},
		windows: h.windows,
		sleep:   s.pause,
		now:     s.clock,
	})
	if err != nil {
		rpcError(w, r, http.StatusInternalServerError, "open_failed", err.Error())
		return nil
	}
	out := jsonx.NewObject()
	out.Set("ok", true)
	if win != nil {
		out.Set("window", win.object())
	}
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}
