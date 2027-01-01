package turns

// The Browser* tools in the native desktop app's server (BrowserOpen,
// Click, Type, Eval, Back, Forward, Reload, Close, Read and ReadDom):
// nativeIabBrowser.ts sends each call to the app's in-app browser
// host on /ws/iab-host, which the Go server holds (internal/iabhost). Node
// sets TurnNativeTools.Browser only when its BrowserManager would take that
// path (usesNativeIabBrowser) and ALMA_NODE_BROWSER_TOOLS is not 1; Go then
// asks the hub itself instead of handing the call to /turn/tool, where Node
// would ask the same hub over the bridged socket.
//
// Once a request is sent the call never falls back to Node (it would act on
// the page twice): the host's answer, or its error, is the result. BrowserRead
// alone may still go to Node after its read-only eval, when its markdown
// cannot be made exactly as Node's (htmlmd's JSError, a cut surrogate).

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/htmlmd"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// browser_scripts.json is nativeIabBrowser.ts's MAIN_CONTENT_HTML_SCRIPT and
// READ_DOM_SCRIPT, pinned by nativeIabBrowser.go.test.ts.
//
//go:embed browser_scripts.json
var browserScriptsJSON []byte

var browserScripts = sync.OnceValue(func() (s struct {
	MainContent string `json:"mainContent"`
	ReadDom     string `json:"readDom"`
}) {
	if err := json.Unmarshal(browserScriptsJSON, &s); err != nil {
		panic("turns: browser_scripts.json: " + err.Error())
	}
	return s
})

// browserSettle is SETTLE_MS: time for a back/forward/reload to start
// loading before the page is read.
const browserSettle = 800 * time.Millisecond

// browserMaxMarkdown is browserManager.ts MAX_MARKDOWN_CHARS.
const browserMaxMarkdown = 60_000

// IABHost is the in-app browser host (*iabhost.Hub): iab-native-host.ts's
// isConnected, listTargets and request.
type IABHost interface {
	Connected() bool
	Targets() []any
	Request(ctx context.Context, op string, body any) (int, any)
}

// nativeBrowserHint is NATIVE_BROWSER_FALLBACK_HINT.
const nativeBrowserHint = "To read a page without the browser, use WebFetch; to search, use WebSearch."

type nativeBrowser struct {
	host     IABHost
	thread   string
	ws       string // currentWorkspaceId(), "" for undefined
	resolved bool
	db       func() *sql.DB
	settle   time.Duration
}

// workspace is browserManager.ts currentWorkspaceId: the thread's artifact
// workspace when artifacts are on, else its workspace. A database error is
// Node's catch -> undefined.
func (b *nativeBrowser) workspace(ctx context.Context) string {
	if b.resolved {
		return b.ws
	}
	b.resolved = true
	if b.thread == "" || b.db == nil || b.db() == nil {
		return ""
	}
	var enable sql.NullFloat64
	var artifactWS, ws sql.NullString
	err := b.db().QueryRowContext(ctx, `SELECT enable_artifacts, artifact_workspace_id, workspace_id FROM chat_threads WHERE id = ?`, b.thread).
		Scan(&enable, &artifactWS, &ws)
	if err != nil {
		return ""
	}
	if enable.Valid && enable.Float64 == 1 && artifactWS.String != "" {
		b.ws = artifactWS.String
	} else {
		b.ws = ws.String
	}
	return b.ws
}

func iabStr(v any) string {
	s, _ := v.(string)
	return s
}

// iabErrorOf is errorOf: the body's non-empty string error.
func iabErrorOf(o *jsonx.Object) (string, bool) {
	if o == nil {
		return "", false
	}
	s, ok := o.Val("error").(string)
	return s, ok && s != ""
}

// call is NativeIabBrowser.call: one /api/iab/<op> request with the
// thread -> workspace rule. Its errors are the tool's throw.
func (b *nativeBrowser) call(ctx context.Context, op string, kv ...any) (*jsonx.Object, error) {
	if !b.host.Connected() {
		return nil, &nativeToolError{Msg: "Browser tools use the Alma app's in-app browser, which is not connected right now. " + nativeBrowserHint}
	}
	payload := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		payload.Set(kv[i].(string), kv[i+1])
	}
	if ws := b.workspace(ctx); ws != "" && (op == "navigate" || b.hasTarget(ws)) {
		payload.Set("workspace", ws)
	}
	if b.thread != "" {
		payload.Set("thread", b.thread)
	}
	status, body := b.host.Request(ctx, op, payload)
	o, _ := jsonx.AsObject(body)
	if status >= 400 {
		msg, ok := iabErrorOf(o)
		if !ok {
			msg = "In-app browser " + op + " failed (HTTP " + jsonx.FormatNumber(float64(status)) + ")."
		}
		return nil, &nativeToolError{Msg: msg + " " + nativeBrowserHint}
	}
	if o == nil {
		o = jsonx.NewObject()
	}
	return o, nil
}

func (b *nativeBrowser) hasTarget(ws string) bool {
	for _, t := range b.host.Targets() {
		if o, ok := jsonx.AsObject(t); ok && o.Val("workspaceId") == ws {
			return true
		}
	}
	return false
}

// navigate is NativeIabBrowser.navigate (BrowserOpen).
func (b *nativeBrowser) navigate(ctx context.Context, url string) (any, error) {
	r, err := b.call(ctx, "navigate", "url", url)
	if err != nil {
		return nil, err
	}
	u := iabStr(r.Val("url"))
	if u == "" {
		u = url
	}
	return jsjson.Obj("url", u, "title", iabStr(r.Val("title"))), nil
}

// action is NativeIabBrowser.click / type: a failure is the result.
func (b *nativeBrowser) action(ctx context.Context, op, fallback string, kv ...any) (any, error) {
	r, err := b.call(ctx, op, kv...)
	if err != nil {
		var te *nativeToolError
		if errors.As(err, &te) {
			return jsjson.Obj("success", false, "error", te.Msg), nil
		}
		return nil, err
	}
	if r.Val("success") == false {
		msg, ok := iabErrorOf(r)
		if !ok {
			msg = fallback
		}
		return jsjson.Obj("success", false, "error", msg), nil
	}
	return jsjson.Obj("success", true), nil
}

// evaluate is NativeIabBrowser.evaluate (BrowserEval): every failure, the
// host's included, is the result's error.
func (b *nativeBrowser) evaluate(ctx context.Context, code string) (any, error) {
	fail := func(msg string) (any, error) { return jsjson.Obj("result", "", "error", msg), nil }
	// The host evaluates an expression: a trailing `;` would end it early.
	r, err := b.call(ctx, "eval", "code", strings.TrimRight(jsTrim(code), ";"))
	if err != nil {
		var te *nativeToolError
		if errors.As(err, &te) {
			return fail(te.Msg)
		}
		return nil, err
	}
	if r.Val("success") == false {
		msg, ok := iabErrorOf(r)
		if !ok {
			msg = "Script failed in the page."
		}
		return fail(msg)
	}
	// JSON.stringify(value, null, 2) ?? '': an absent value is undefined.
	v, ok := r.Get("value")
	s, isStr := v.(string)
	switch {
	case !ok:
	case !isStr:
		s = string(jsonx.MarshalIndent(v, "  "))
	}
	return jsjson.Obj("result", s), nil
}

// info is NativeIabBrowser.info.
func (b *nativeBrowser) info(ctx context.Context) (url, title string, err error) {
	r, err := b.call(ctx, "info")
	if err != nil {
		return "", "", err
	}
	return iabStr(r.Val("url")), iabStr(r.Val("title")), nil
}

// evalInPage is NativeIabBrowser.evalInPage: the page's failure is a throw.
func (b *nativeBrowser) evalInPage(ctx context.Context, code string) (any, error) {
	r, err := b.call(ctx, "eval", "code", code)
	if err != nil {
		return nil, err
	}
	if r.Val("success") == false {
		msg, ok := iabErrorOf(r)
		if !ok {
			msg = "Script failed in the page."
		}
		return nil, &nativeToolError{Msg: msg}
	}
	return r.Val("value"), nil
}

func (b *nativeBrowser) wait(ctx context.Context) error {
	if b.settle <= 0 {
		return nil
	}
	tm := time.NewTimer(b.settle)
	defer tm.Stop()
	select {
	case <-tm.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// history is NativeIabBrowser.history (BrowserBack, BrowserForward).
func (b *nativeBrowser) history(ctx context.Context, op string) (any, error) {
	r, err := b.call(ctx, op)
	if err != nil {
		return nil, err
	}
	ok := r.Val("success") != false
	if ok {
		if err := b.wait(ctx); err != nil {
			return nil, err
		}
	}
	u, title, err := b.info(ctx)
	if err != nil {
		return nil, err
	}
	return jsjson.Obj("success", ok, "url", u, "title", title), nil
}

// reload is NativeIabBrowser.reload (BrowserReload).
func (b *nativeBrowser) reload(ctx context.Context) (any, error) {
	if _, err := b.call(ctx, "reload"); err != nil {
		return nil, err
	}
	if err := b.wait(ctx); err != nil {
		return nil, err
	}
	u, title, err := b.info(ctx)
	if err != nil {
		return nil, err
	}
	return jsjson.Obj("url", u, "title", title), nil
}

// readDom is NativeIabBrowser.readDom(READ_DOM_SCRIPT) (BrowserReadDom).
func (b *nativeBrowser) readDom(ctx context.Context) (any, error) {
	v, err := b.evalInPage(ctx, jsTrim(browserScripts().ReadDom))
	if err != nil {
		return nil, err
	}
	elements, isStr := v.(string)
	if !isStr {
		if v == nil {
			v = []any{} // v ?? []
		}
		elements = string(jsonx.MarshalIndent(v, "  "))
	}
	u, title, err := b.info(ctx)
	if err != nil {
		return nil, err
	}
	return jsjson.Obj("url", u, "title", title, "elements", elements), nil
}

// read is browserManager.ts readContent in the native app (BrowserRead):
// readHtml, htmlToMarkdown and the MAX_MARKDOWN_CHARS cut.
func (b *nativeBrowser) read(ctx context.Context) (any, error) {
	v, err := b.evalInPage(ctx, "({ url: location.href, title: document.title, html: "+jsTrim(browserScripts().MainContent)+" })")
	if err != nil {
		return nil, err
	}
	page, _ := jsonx.AsObject(v)
	if page == nil {
		page = jsonx.NewObject()
	}
	md, err := htmlmd.ToMarkdown(iabStr(page.Val("html")))
	if err != nil {
		return nil, errNativeFallback
	}
	truncated := htmlmd.UTF16Len(md) > browserMaxMarkdown
	if truncated {
		p, ok := htmlmd.UTF16Prefix(md, browserMaxMarkdown)
		if !ok {
			return nil, errNativeFallback
		}
		md = p + "\n..."
	}
	return jsjson.Obj("url", iabStr(page.Val("url")), "title", iabStr(page.Val("title")), "markdown", md, "truncated", truncated), nil
}

func (t *turn) nativeBrowserFor() *nativeBrowser {
	var h IABHost
	if t.r.Browser != nil {
		h = t.r.Browser()
	} else if t.r.IAB != nil {
		h = t.r.IAB()
	}
	if h == nil {
		return nil
	}
	return &nativeBrowser{host: h, thread: t.p.ThreadID, db: t.r.DB, settle: browserSettle}
}

// screenshot is NativeIabBrowser.screenshot (BrowserScreenshot): every
// failure, the host's included, is the result's error.
func (b *nativeBrowser) screenshot(ctx context.Context) (any, error) {
	r, err := b.call(ctx, "screenshot")
	if err != nil {
		var te *nativeToolError
		if errors.As(err, &te) {
			return jsjson.Obj("success", false, "error", te.Msg), nil
		}
		return nil, err
	}
	image, _ := r.Val("image_base64").(string)
	if image == "" {
		msg, ok := iabErrorOf(r)
		if !ok {
			msg = "The in-app browser returned no screenshot."
		}
		return jsjson.Obj("success", false, "error", msg), nil
	}
	num := func(k string) any {
		if f, ok := r.Val(k).(float64); ok {
			return f
		}
		return jsjson.Undefined
	}
	str := func(k string) string { s, _ := r.Val(k).(string); return s }
	return jsjson.Obj("success", true, "image_base64", image, "width", num("width"), "height", num("height"),
		"url", str("url"), "title", str("title")), nil
}

// jsTemplateField is a template literal's ${o[k]} for the values a tool
// result can hold.
func jsTemplateField(o *jsjson.Object, k string) string {
	v, set := o.Get(k)
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return jsonx.FormatNumber(x)
	case bool:
		if x {
			return "true"
		}
		return "false"
	case nil:
		if set {
			return "null"
		}
	}
	return "undefined"
}

// browserScreenshotModelOutput is browserScreenshotTool's toModelOutput:
// the image only for a model confirmed to see images (modelCanSeeImages),
// else the caption and imageNotLoadedNotice; a string output (the vision
// gate's reason) as is.
func browserScreenshotModelOutput(out any, visionInput *bool) provider.ToolResultOutput {
	o, ok := out.(*jsjson.Object)
	if !ok || o == nil {
		s, _ := out.(string)
		return provider.ToolResultOutput{Type: "text", Value: s}
	}
	get := func(k string) any { v, _ := o.Get(k); return v }
	image, _ := get("image_base64").(string)
	if jsTruthy(get("success")) && image != "" {
		tmpl := func(k string) string { return jsTemplateField(o, k) }
		caption := "Browser screenshot (" + tmpl("width") + "x" + tmpl("height") + ") - " + tmpl("title") + " (" + tmpl("url") + ")"
		if visionInput == nil || !*visionInput {
			notice := toolImageNoticeUnconfirmed
			if visionInput != nil {
				notice = toolImageNoticeUnsupported
			}
			return provider.ToolResultOutput{Type: "text", Value: caption + "\n" + notice}
		}
		mt := "image/jpeg"
		if strings.HasPrefix(image, "iVBOR") {
			mt = "image/png" // Electron captures JPEG; the native app's browser answers PNG.
		}
		return provider.ToolResultOutput{Type: "content", Content: []provider.ToolResultContent{
			{Type: "text", Text: caption},
			{Type: "file", Data: provider.DataFromBase64(image), MediaType: mt},
		}}
	}
	if e, ok := get("error").(string); ok && e != "" {
		return provider.ToolResultOutput{Type: "text", Value: e}
	}
	return provider.ToolResultOutput{Type: "text", Value: "Screenshot failed"}
}

func browserRun(ctx context.Context, b *nativeBrowser, kind string, in *jsjson.Object) (any, error) {
	switch kind {
	case "BrowserOpen":
		return b.navigate(ctx, in.GetString("url"))
	case "BrowserClick":
		sel := in.GetString("selector")
		return b.action(ctx, "click", "Could not click "+sel, "selector", sel)
	case "BrowserType":
		sel := in.GetString("selector")
		press, _ := in.Get("pressEnter")
		return b.action(ctx, "type", "Could not type into "+sel, "selector", sel, "text", in.GetString("text"), "pressEnter", press == true)
	case "BrowserEval":
		return b.evaluate(ctx, in.GetString("code"))
	case "BrowserBack":
		return b.history(ctx, "back")
	case "BrowserForward":
		return b.history(ctx, "forward")
	case "BrowserReload":
		return b.reload(ctx)
	case "BrowserClose":
		// browserManager.close(): the native app's calls never make a target of
		// their own, so there is nothing to destroy.
		return jsjson.Obj("closed", true), nil
	case "BrowserReadDom":
		return b.readDom(ctx)
	case "BrowserRead":
		return b.read(ctx)
	case "BrowserScreenshot":
		return b.screenshot(ctx)
	}
	return nil, errNativeFallback
}
