package chromerelay

import (
	"encoding/base64"
	"errors"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Register adds the group's Go routes. Node's element tools forward their
// click, type, read and read-dom here (op "element", B71), so one ref store
// serves both.
func Register(r *router.Registry, h *Hub) {
	get := func(path string, fn router.Handler) { r.Handle(http.MethodGet, path, Group, true, fn) }
	post := func(path string, fn router.Handler) { r.Handle(http.MethodPost, path, Group, true, fn) }
	get("/api/chrome-relay/status", h.status)
	get("/api/chrome-relay/token", h.getToken)
	post("/api/chrome-relay/token/regenerate", h.regenerate)
	post("/api/chrome-relay/launch-chrome", h.launch)
	get("/api/chrome-relay/extension-path", h.extensionPath)
	post("/api/chrome-relay/tabs", h.tabs)
	post("/api/chrome-relay/tabs/create", h.createTab)
	post("/api/chrome-relay/tabs/close", h.closeTab)
	post("/api/chrome-relay/navigate", h.navigate)
	post("/api/chrome-relay/click", h.click)
	post("/api/chrome-relay/type", h.typeText)
	post("/api/chrome-relay/screenshot", h.screenshot)
	post("/api/chrome-relay/read", h.read)
	post("/api/chrome-relay/read-dom", h.readDomRoute)
	post("/api/chrome-relay/eval", h.eval)
	post("/api/chrome-relay/scroll", h.scroll)
	post("/api/chrome-relay/upload", h.upload)
	post("/api/chrome-relay/back", h.back)
	post("/api/chrome-relay/forward", h.forward)
	post("/api/chrome-relay/detach", h.detach)
	post("/api/chrome-relay/detach-all", h.detachAll)
	post("/api/chrome-relay/call", h.call)
	post("/api/chrome-relay/guide", h.guide)
}

// reqBody is req.body after the body middleware: {} for a request with no
// body, the parsed object for a JSON one. Anything else (a form, an array,
// a body express.json rejects) defers.
func reqBody(r *http.Request, body []byte, over bool) (*jsonx.Object, bool) {
	if len(body) == 0 && !over {
		return jsonx.NewObject(), true
	}
	return httpx.JSONBody(r, body, over)
}

// sendJSON is res.status(status).json(v); res.json(undefined) sends an
// empty body with no ETag (res.send adds the charset to the type).
func sendJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	if isUndef(v) {
		hd := w.Header()
		httpx.Common(hd)
		hd.Set("Content-Type", "application/json; charset=utf-8")
		hd.Set("Content-Length", "0")
		w.WriteHeader(status)
		return
	}
	httpx.JSON(w, r, status, v)
}

// fail is `res.status(500).json({ error: error.message || fallback })`;
// a request that never settles leaves the response open until the client
// goes away.
func fail(w http.ResponseWriter, r *http.Request, status int, err error, fallback string) error {
	if errors.Is(err, errHung) {
		<-r.Context().Done()
		return nil
	}
	msg := err.Error()
	if msg == "" {
		msg = fallback
	}
	httpx.Error(w, r, status, msg)
	return nil
}

func (h *Hub) status(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if _, ok := reqBody(r, body, over); !ok {
		return httpx.ErrDefer
	}
	o := jsonx.NewObject()
	o.Set("connected", h.Connected())
	o.Set("attachedTabs", h.AttachedTabs())
	if p, err := h.ExtensionPath(r.Context()); err == nil {
		o.Set("extensionPath", p)
	} else {
		o.Set("extensionPath", nil)
		o.Set("extensionError", err.Error())
	}
	h.about(o)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

func (h *Hub) getToken(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if _, ok := reqBody(r, body, over); !ok {
		return httpx.ErrDefer
	}
	o := jsonx.NewObject()
	o.Set("token", h.Token(r.Context()))
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

func (h *Hub) regenerate(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if _, ok := reqBody(r, body, over); !ok {
		return httpx.ErrDefer
	}
	o := jsonx.NewObject()
	o.Set("token", h.Regenerate(r.Context()))
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

func (h *Hub) launch(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if _, ok := reqBody(r, body, over); !ok {
		return httpx.ErrDefer
	}
	if err := h.Launch(r.Context()); err != nil {
		o := jsonx.NewObject()
		msg := err.Error()
		if msg == "" {
			msg = "Failed to launch Chrome"
		}
		o.Set("error", msg)
		if code := errCode(err); code != "" {
			o.Set("code", code)
		}
		httpx.JSON(w, r, http.StatusInternalServerError, o)
		return nil
	}
	o := jsonx.NewObject()
	o.Set("success", true)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

func (h *Hub) extensionPath(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if _, ok := reqBody(r, body, over); !ok {
		return httpx.ErrDefer
	}
	o := jsonx.NewObject()
	p, err := h.ExtensionPath(r.Context())
	if err != nil {
		o.Set("path", nil)
		o.Set("available", false)
		o.Set("error", err.Error())
	} else {
		o.Set("path", p)
		o.Set("available", p != "")
	}
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// Config is GET /api/browser-relay/config for a request the Origin check
// let through: the public port and the token, and to a copy of the extension
// other than the one Alma works with, that it is busy (and in which browser,
// when that isn't the one asking).
func (h *Hub) Config(w http.ResponseWriter, r *http.Request) {
	o := jsonx.NewObject()
	o.Set("port", float64(h.cfg.PublicPort))
	o.Set("token", h.Token(r.Context()))
	if instance, ok := queryParam(r.RequestURI, "instance"); ok {
		if browser, taken := h.taken(instance, r.Header.Get("Origin")); taken {
			o.Set("busy", true)
			if browser != "" && browser != browserName(r.UserAgent()) {
				o.Set("browser", browser)
			}
		}
	}
	httpx.JSON(w, r, http.StatusOK, o)
}

// ---- tab operations ---------------------------------------------------------

func (h *Hub) tabs(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := reqBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	tabs, err := h.forRequest(r, b).Request("tabs.list", nil)
	if err != nil {
		return fail(w, r, 500, err, "Failed to list tabs")
	}
	o := jsonx.NewObject()
	setDef(o, "tabs", tabs)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

func (h *Hub) createTab(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := reqBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	tab, err := h.forRequest(r, b).openTab(field(b, "url"), field(b, "active") == true)
	if err != nil {
		return fail(w, r, 500, err, "Failed to create tab")
	}
	sendJSON(w, r, http.StatusOK, tab)
	return nil
}

func (h *Hub) closeTab(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := reqBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	tabID, ok := field(b, "tabId").(float64)
	if !ok || math.IsNaN(tabID) || math.IsInf(tabID, 0) {
		o := jsonx.NewObject()
		o.Set("error", "tabId is required")
		httpx.JSON(w, r, http.StatusBadRequest, o)
		return nil
	}
	params := jsonx.NewObject()
	params.Set("tabId", tabID)
	res, err := h.forRequest(r, b).Request("tabs.close", params)
	if err != nil {
		return fail(w, r, 500, err, "Failed to close tab")
	}
	sendJSON(w, r, http.StatusOK, res)
	return nil
}

// openTab is createTab: a new tab, behind the one the person is looking at
// unless front asks for it. The extension takes a missing `active` for true,
// so it is always said.
func (h *Hub) openTab(url any, front bool) (any, error) {
	params := jsonx.NewObject()
	if truthy(url) {
		params.Set("url", url)
	}
	params.Set("active", front)
	tab, err := h.Request("tabs.create", params)
	if err != nil {
		return nil, err
	}
	if !front && !h.inOwnTabs() { // an agent's own tab is made so by the extension
		if o, ok := jsonx.AsObject(tab); ok {
			if id, ok := field(o, "id").(float64); ok {
				h.actInFront(id)
			}
		}
	}
	return h.settleTab(tab)
}

// actInFront makes a tab behave as the one in front, wherever it is: Chrome
// lets a page behind others draw no frames, so what it loads on scroll or on
// a frame never comes, and drops the keys sent to it. It lasts until the
// debugger lets the tab go. A page that can't be debugged stays as it is.
func (h *Hub) actInFront(tabID any) {
	p := jsonx.NewObject()
	p.Set("enabled", true)
	_, _ = h.cdp(tabID, "Emulation.setFocusEmulationEnabled", p)
}

// settleTab is the rest of createTab: a tab with an id waits for its url
// and title, which replace the empty ones chrome.tabs.create answered.
func (h *Hub) settleTab(tab any) (any, error) {
	o, ok := jsonx.AsObject(tab)
	if !ok {
		return tab, nil // tab?.id is undefined
	}
	id, has := o.Get("id")
	if !has {
		return tab, nil
	}
	settled, err := h.waitForTabMetadata(id)
	if err != nil {
		return nil, err
	}
	if settled == nil {
		return tab, nil
	}
	out := o.Clone()
	setDef(out, "url", or(settled.url, field(o, "url")))
	setDef(out, "title", or(settled.title, field(o, "title")))
	return out, nil
}

type tabMeta struct{ url, title any }

var newtabRe = lazyre.New(`^chrome://newtab`)

// metadataPoll is waitForTabMetadata's poll interval and patience.
var (
	metadataPoll    = 250 * time.Millisecond
	metadataTimeout = 5 * time.Second
)

// waitForTabMetadata polls tabs.list until the tab has a real url and a
// title; any failure answers what it saw last. Only a request that never
// settles is an error.
func (h *Hub) waitForTabMetadata(tabID any) (*tabMeta, error) {
	deadline := time.Now().Add(metadataTimeout)
	var last *tabMeta
	for time.Now().Before(deadline) {
		tabs, err := h.Request("tabs.list", nil)
		if errors.Is(err, errHung) {
			return nil, err
		}
		if err != nil {
			return last, nil
		}
		arr, ok := tabs.([]any)
		if !ok {
			return last, nil // tabs.find is not a function
		}
		var t *jsonx.Object
		found := false
		for _, x := range arr {
			if x == nil {
				return last, nil // reading 'id' of null
			}
			if strictEq(get(x, "id"), tabID) {
				t, _ = jsonx.AsObject(x)
				found = true
				break
			}
		}
		if found {
			last = &tabMeta{url: or(field(t, "url"), ""), title: or(field(t, "title"), "")}
			isSettled := truthy(last.url) && !strictEq(last.url, "about:blank")
			if isSettled {
				s, ok := jsString(last.url)
				if !ok {
					return last, nil
				}
				isSettled = !newtabRe.MatchString(s)
			}
			if isSettled && truthy(last.title) {
				return last, nil
			}
		}
		time.Sleep(metadataPoll)
	}
	return last, nil
}

func (h *Hub) navigate(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := reqBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	params := jsonx.NewObject()
	setDef(params, "tabId", field(b, "tabId"))
	setDef(params, "url", field(b, "url"))
	res, err := h.forRequest(r, b).Request("tabs.navigate", params)
	if err != nil {
		return fail(w, r, 500, err, "Failed to navigate")
	}
	sendJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Hub) screenshot(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := reqBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	v := h.forRequest(r, b)
	tab, note, err := v.agentTab(field(b, "tabId"))
	if err != nil {
		return fail(w, r, 500, err, "Failed to take screenshot")
	}
	params := jsonx.NewObject()
	setDef(params, "tabId", tab)
	res, err := v.Request("tabs.screenshot", params)
	if err != nil {
		return fail(w, r, 500, err, "Failed to take screenshot")
	}
	success, err := readProp(res, "success")
	if err != nil {
		return fail(w, r, 500, err, "Failed to take screenshot")
	}
	img := get(res, "image_base64")
	if !truthy(success) || !truthy(img) {
		o := jsonx.NewObject()
		o.Set("error", or(get(res, "error"), "Screenshot failed"))
		httpx.JSON(w, r, http.StatusInternalServerError, o)
		return nil
	}
	buf, err := bufferFrom(img)
	if err != nil {
		return fail(w, r, 500, err, "Failed to take screenshot")
	}
	p := filepath.Join(nodeTmpdir(), "alma-screenshot-"+strconv.FormatInt(time.Now().UnixMilli(), 10)+".png")
	if err := os.WriteFile(p, buf, 0o666); err != nil {
		return fail(w, r, 500, fsError(err, "open", p, ""), "Failed to take screenshot")
	}
	o := jsonx.NewObject()
	o.Set("path", p)
	setDef(o, "url", get(res, "url"))
	setDef(o, "title", get(res, "title"))
	setDef(o, "width", get(res, "width"))
	setDef(o, "height", get(res, "height"))
	if note != "" {
		o.Set("tabId", tab)
		o.Set("tabNote", note)
	}
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// errBufferArg is Buffer.from's ERR_INVALID_ARG_TYPE.
const errBufferArg = "The first argument must be of type string or an instance of Buffer, ArrayBuffer, or Array or an Array-like Object. Received "

// bufferFrom is Buffer.from(v, 'base64') for a truthy JSON value.
func bufferFrom(v any) ([]byte, error) {
	switch x := v.(type) {
	case string:
		return decodeBase64(x), nil
	case float64:
		s := numString(x)
		if x == 0 && math.Signbit(x) {
			s = "-0"
		}
		return nil, errors.New(errBufferArg + "type number (" + s + ")")
	case bool:
		return nil, errors.New(errBufferArg + "type boolean (" + strconv.FormatBool(x) + ")")
	case []any:
		out := make([]byte, len(x))
		for i, e := range x {
			n, ok := jsNumber(e)
			if !ok {
				return nil, errNoPrimitive
			}
			out[i] = byte(toInt32(n))
		}
		return out, nil
	}
	// A plain object: Buffer.from's valueOf/length/{type:'Buffer'} cases
	// are not reproduced (PLAN.md B37 deviations).
	return nil, errors.New(errBufferArg + "an instance of Object")
}

// toInt32 is ToInt32 (what `x & 255` starts from).
func toInt32(n float64) int32 {
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return 0
	}
	n = math.Trunc(n)
	m := math.Mod(n, 4294967296)
	if m < 0 {
		m += 4294967296
	}
	return int32(uint32(m))
}

// decodeBase64 is Node's forgiving base64 decoder: both alphabets,
// characters outside them skipped, decoding stops at the first '='.
func decodeBase64(s string) []byte {
	vals := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		var v byte
		switch {
		case c >= 'A' && c <= 'Z':
			v = c - 'A'
		case c >= 'a' && c <= 'z':
			v = c - 'a' + 26
		case c >= '0' && c <= '9':
			v = c - '0' + 52
		case c == '+' || c == '-':
			v = 62
		case c == '/' || c == '_':
			v = 63
		case c == '=':
			i = len(s)
			continue
		default:
			continue
		}
		vals = append(vals, v)
	}
	// Rebuild a padded standard encoding of the 6-bit values and decode it.
	const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	n := len(vals) - len(vals)%4
	if len(vals)%4 == 1 {
		vals = vals[:n] // a lone sextet carries no byte
	}
	var sb strings.Builder
	for _, v := range vals {
		sb.WriteByte(alpha[v])
	}
	enc := sb.String()
	// Trailing bits of a partial group may be non-zero: decode by hand.
	out := make([]byte, 0, len(enc)*3/4)
	for i := 0; i+4 <= len(enc); i += 4 {
		b, _ := base64.StdEncoding.DecodeString(enc[i : i+4])
		out = append(out, b...)
	}
	switch rest := vals[n:]; len(rest) {
	case 2:
		out = append(out, rest[0]<<2|rest[1]>>4)
	case 3:
		out = append(out, rest[0]<<2|rest[1]>>4, rest[1]<<4|rest[2]>>2)
	}
	return out
}

// evalResult is evaluate(tabId, code)'s answer.
func (h *Hub) evaluate(tabID, code any) (*jsonx.Object, error) {
	out := jsonx.NewObject()
	failed := func(err error) (*jsonx.Object, error) {
		if errors.Is(err, errHung) {
			return nil, err
		}
		out.Set("result", "")
		out.Set("error", err.Error())
		return out, nil
	}
	cdp := func(method string, params *jsonx.Object) (any, error) {
		return h.Request("cdp.send", cdpParams(tabID, method, params))
	}
	p := jsonx.NewObject()
	setDef(p, "expression", code)
	p.Set("returnByValue", false)
	p.Set("awaitPromise", true)
	p.Set("replMode", true)
	p.Set("userGesture", true)
	res, err := cdp("Runtime.evaluate", p)
	if err != nil {
		return failed(err)
	}
	if ex := get(res, "exceptionDetails"); truthy(ex) {
		out.Set("result", "")
		out.Set("error", or(or(get(get(ex, "exception"), "description"), get(ex, "text")), "Unknown evaluation error"))
		return out, nil
	}
	result := get(res, "result")
	objectID := get(result, "objectId")
	if strictEq(get(result, "subtype"), "promise") && truthy(objectID) {
		ap := jsonx.NewObject()
		ap.Set("promiseObjectId", objectID)
		ap.Set("returnByValue", true)
		settled, err := cdp("Runtime.awaitPromise", ap)
		if err != nil {
			return failed(err)
		}
		if ex := get(settled, "exceptionDetails"); truthy(ex) {
			out.Set("result", "")
			out.Set("error", or(or(get(get(ex, "exception"), "description"), get(ex, "text")), "The promise rejected"))
			return out, nil
		}
		res = settled
	} else if truthy(objectID) {
		cp := jsonx.NewObject()
		cp.Set("objectId", objectID)
		cp.Set("functionDeclaration", "function () { return this; }")
		cp.Set("returnByValue", true)
		byValue, err := cdp("Runtime.callFunctionOn", cp)
		if err != nil {
			return failed(err)
		}
		if truthy(get(byValue, "result")) {
			res = byValue
		}
	}
	result = get(res, "result")
	value := get(result, "value")
	typ := or(get(result, "subtype"), get(result, "type"))
	if isUndef(value) && strictEq(typ, "undefined") {
		out.Set("result", "")
		out.Set("type", typ)
		out.Set("error", "The code ran and evaluated to undefined — end the snippet with the expression whose value you want back.")
		return out, nil
	}
	switch v := value.(type) {
	case string:
		out.Set("result", v)
	case undefinedT:
		out.Set("result", "")
	default:
		out.Set("result", string(jsonx.MarshalIndent(v, "  ")))
	}
	setDef(out, "type", typ)
	return out, nil
}

// cdpParams is sendCDP's {tabId, method, params: params || {}}.
func cdpParams(tabID any, method string, params *jsonx.Object) *jsonx.Object {
	o := jsonx.NewObject()
	setDef(o, "tabId", tabID)
	o.Set("method", method)
	if params == nil {
		params = jsonx.NewObject()
	}
	o.Set("params", params)
	return o
}

func (h *Hub) eval(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := reqBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	v := h.forRequest(r, b)
	res, err := v.inTab(field(b, "tabId"), func(tab any) (*jsonx.Object, error) {
		return v.evaluate(tab, field(b, "code"))
	})
	if err != nil {
		return fail(w, r, 500, err, "Failed to evaluate")
	}
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}

// runScript is a Runtime.evaluate with returnByValue (scroll, back,
// forward); its answer is not read.
func (h *Hub) runScript(tabID any, expression string) (*jsonx.Object, error) {
	return h.inTab(tabID, func(tab any) (*jsonx.Object, error) {
		p := jsonx.NewObject()
		p.Set("expression", expression)
		p.Set("returnByValue", true)
		if _, err := h.Request("cdp.send", cdpParams(tab, "Runtime.evaluate", p)); err != nil {
			return nil, err
		}
		return success(), nil
	})
}

func success() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("success", true)
	return o
}

func (h *Hub) scroll(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := reqBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	amount := field(b, "amount")
	if isUndef(amount) {
		amount = 500.0 // the parameter's default
	}
	var pixels string
	if strictEq(field(b, "direction"), "up") {
		n, ok := jsNumber(amount)
		if !ok {
			return fail(w, r, 500, errNoPrimitive, "Failed to scroll")
		}
		pixels = numString(-n)
	} else {
		s, ok := jsString(amount)
		if !ok {
			return fail(w, r, 500, errNoPrimitive, "Failed to scroll")
		}
		pixels = s
	}
	res, err := h.forRequest(r, b).runScript(field(b, "tabId"), "window.scrollBy(0, "+pixels+")")
	if err != nil {
		return fail(w, r, 500, err, "Failed to scroll")
	}
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Hub) upload(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := reqBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	selector := `input[type="file"]`
	if s := field(b, "selector"); truthy(s) {
		str, ok := s.(string)
		if !ok {
			return httpx.ErrDefer // selector.replace on a non-string: Node's own TypeError text
		}
		selector = str
	}
	v := h.forRequest(r, b)
	res, err := v.inTab(field(b, "tabId"), func(tab any) (*jsonx.Object, error) {
		return v.uploadFile(tab, selector, field(b, "filePath"))
	})
	if err != nil {
		return fail(w, r, 500, err, "Failed to upload file")
	}
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}

// uploadFile is uploadFile(tabId, selector, filePath).
func (h *Hub) uploadFile(tabID any, selector string, filePath any) (*jsonx.Object, error) {
	out := jsonx.NewObject()
	failed := func(msg string) (*jsonx.Object, error) {
		out.Set("success", false)
		out.Set("error", msg)
		return out, nil
	}
	cdp := func(method string, params *jsonx.Object) (any, error) {
		return h.Request("cdp.send", cdpParams(tabID, method, params))
	}
	files := func() []any {
		if isUndef(filePath) {
			return []any{nil}
		}
		return []any{filePath}
	}
	caught := func(err error) (*jsonx.Object, error) {
		if errors.Is(err, errHung) {
			return nil, err
		}
		return failed(err.Error())
	}
	dp := jsonx.NewObject()
	dp.Set("depth", 0.0)
	doc, err := cdp("DOM.getDocument", dp)
	if err != nil {
		return caught(err)
	}
	root := get(get(doc, "root"), "nodeId")
	if !truthy(root) {
		return failed("Could not get document root")
	}
	qp := jsonx.NewObject()
	qp.Set("nodeId", root)
	qp.Set("selector", selector)
	q, err := cdp("DOM.querySelector", qp)
	if err != nil {
		return caught(err)
	}
	nodeID := get(q, "nodeId")
	if !truthy(nodeID) {
		ep := jsonx.NewObject()
		ep.Set("expression", `(() => {
                        let input = document.querySelector('`+strings.ReplaceAll(selector, "'", `\'`)+`');
                        if (!input) {
                            // Look for any file input on the page
                            input = document.querySelector('input[type="file"]');
                        }
                        if (input) {
                            input.style.display = 'block';
                            input.style.opacity = '1';
                            return true;
                        }
                        return false;
                    })()`)
		ep.Set("returnByValue", true)
		created, err := cdp("Runtime.evaluate", ep)
		if err != nil {
			return caught(err)
		}
		if !truthy(get(get(created, "result"), "value")) {
			return failed("Element not found: " + selector)
		}
		rp := jsonx.NewObject()
		rp.Set("nodeId", root)
		rp.Set("selector", `input[type="file"]`)
		retry, err := cdp("DOM.querySelector", rp)
		if err != nil {
			return caught(err)
		}
		nodeID = get(retry, "nodeId")
		if !truthy(nodeID) {
			return failed("File input not found even after retry")
		}
	}
	sp := jsonx.NewObject()
	sp.Set("nodeId", nodeID)
	sp.Set("files", files())
	if _, err := cdp("DOM.setFileInputFiles", sp); err != nil {
		return caught(err)
	}
	out.Set("success", true)
	return out, nil
}

func (h *Hub) history(expression, fallback string) router.Handler {
	return func(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
		b, ok := reqBody(r, body, over)
		if !ok {
			return httpx.ErrDefer
		}
		res, err := h.forRequest(r, b).runScript(field(b, "tabId"), expression)
		if err != nil {
			return fail(w, r, 500, err, fallback)
		}
		httpx.JSON(w, r, http.StatusOK, res)
		return nil
	}
}

func (h *Hub) back(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	return h.history("history.back()", "Failed to go back")(w, r, body, over)
}

func (h *Hub) forward(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	return h.history("history.forward()", "Failed to go forward")(w, r, body, over)
}

func (h *Hub) detach(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := reqBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	params := jsonx.NewObject()
	setDef(params, "tabId", field(b, "tabId"))
	res, err := h.Request("debugger.detach", params)
	if err != nil {
		// Node answers this failure with 200.
		return fail(w, r, http.StatusOK, err, "Failed to detach")
	}
	sendJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Hub) detachAll(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if _, ok := reqBody(r, body, over); !ok {
		return httpx.ErrDefer
	}
	results, err := h.detachEach()
	if err != nil {
		return fail(w, r, 500, err, "Failed to detach all")
	}
	o := jsonx.NewObject()
	o.Set("results", results)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// detachEach is detach-all's loop: `for (const tab of tabs)` over what
// tabs.list answered.
func (h *Hub) detachEach() ([]any, error) {
	tabs, err := h.Request("tabs.list", nil)
	if err != nil {
		return nil, err
	}
	var items []any
	switch x := tabs.(type) {
	case []any:
		items = x
	case string:
		for _, ch := range x {
			items = append(items, string(ch))
		}
	default:
		return nil, errors.New("tabs is not iterable")
	}
	results := []any{}
	for _, tab := range items {
		if tab == nil {
			return nil, errors.New("Cannot read properties of null (reading 'id')")
		}
		id := get(tab, "id")
		params := jsonx.NewObject()
		setDef(params, "tabId", id)
		_, err := h.Request("debugger.detach", params)
		if errors.Is(err, errHung) {
			return nil, err
		}
		o := jsonx.NewObject()
		setDef(o, "tabId", id)
		o.Set("detached", err == nil)
		results = append(results, o)
	}
	return results, nil
}
