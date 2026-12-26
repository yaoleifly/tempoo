package chromerelay

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The element tools (B71): chromeRelayManager's click, type, readContent
// and readDom. The Go server owns the refs a readDom mints, so the HTTP
// routes and Node's agent tools (which forward here in go mode, op
// "element") resolve the same "e12".

// Markdown is Node's htmlToMarkdown (Turndown with the gfm plugin) and
// Readability its @mozilla/readability bundle source; both stay JavaScript.
type Markdown struct {
	Convert     func(ctx context.Context, html any) (string, error)
	Readability func(ctx context.Context) (string, error)
}

const maxMarkdownChars = 60_000

// refEntry is where a ref from the last readDom points.
type refEntry struct {
	backendNodeID any
	role, name    any
}

type refSnapshot struct {
	capturedAt time.Time
	refs       map[string]refEntry
	size       int
}

type refStore struct {
	mu   sync.Mutex
	tabs map[string]*refSnapshot
}

func (s *refStore) get(tab any) *refSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tabs[mapKey(tab)]
}

func (s *refStore) set(tab any, snap *refSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tabs == nil {
		s.tabs = map[string]*refSnapshot{}
	}
	s.tabs[mapKey(tab)] = snap
}

func (s *refStore) delete(tab any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tabs, mapKey(tab))
}

// mapKey is a Map key's SameValueZero identity for a JSON primitive; every
// object is a key of its own.
func mapKey(v any) string {
	switch x := v.(type) {
	case undefinedT:
		return "u"
	case nil:
		return "n"
	case bool:
		if x {
			return "t"
		}
		return "f"
	case float64:
		if x == 0 {
			x = 0 // -0 is 0
		}
		if math.IsNaN(x) {
			return "dNaN"
		}
		return "d" + numString(x)
	case string:
		return "s" + x
	}
	return "o" + newObjKey()
}

var objKeyMu sync.Mutex
var objKeySeq int

func newObjKey() string {
	objKeyMu.Lock()
	defer objKeyMu.Unlock()
	objKeySeq++
	return numString(float64(objKeySeq))
}

// jsonStringify is JSON.stringify(v) spliced into a template literal
// (undefined prints as "undefined").
func jsonStringify(v any) string {
	if isUndef(v) {
		return "undefined"
	}
	return jsonx.MarshalString(v)
}

func tmpl(s string, kv ...string) string {
	return strings.NewReplacer(kv...).Replace(s)
}

// str is a template literal's ${v}; ok false where String(v) throws.
func str(v any) string {
	s, _ := jsString(v)
	return s
}

func (h *Hub) cdp(tabID any, method string, params *jsonx.Object) (any, error) {
	return h.Request("cdp.send", cdpParams(tabID, method, params))
}

// evalValue is `(await sendCDP(tabId, 'Runtime.evaluate', {expression,
// returnByValue: true}))?.result?.value`.
func (h *Hub) evalValue(tabID any, expression string, userGesture bool) (any, error) {
	p := jsonx.NewObject()
	p.Set("expression", expression)
	p.Set("returnByValue", true)
	if userGesture {
		p.Set("userGesture", true)
	}
	res, err := h.cdp(tabID, "Runtime.evaluate", p)
	if err != nil {
		return nil, err
	}
	return optValue(res), nil
}

// optValue is res?.result?.value (undefined through a null link).
func optValue(res any) any {
	if res == nil || isUndef(res) {
		return undefinedV
	}
	r := get(res, "result")
	if r == nil || isUndef(r) {
		return undefinedV
	}
	return get(r, "value")
}

// nullish is v ?? fallback.
func nullish(v, fallback any) any {
	if v == nil || isUndef(v) {
		return fallback
	}
	return v
}

// optGet is v?.key.
func optGet(v any, key string) any {
	if v == nil || isUndef(v) {
		return undefinedV
	}
	return get(v, key)
}

func (h *Hub) callOnNode(tabID, objectID any, fn string, args ...any) (any, error) {
	p := jsonx.NewObject()
	setDef(p, "objectId", objectID)
	p.Set("functionDeclaration", fn)
	list := make([]any, len(args))
	for i, a := range args {
		o := jsonx.NewObject()
		setDef(o, "value", a)
		list[i] = o
	}
	p.Set("arguments", list)
	p.Set("returnByValue", true)
	p.Set("awaitPromise", true)
	res, err := h.cdp(tabID, "Runtime.callFunctionOn", p)
	if err != nil {
		return nil, err
	}
	return optValue(res), nil
}

// currentUrl swallows every failure (” instead), except a request that
// never settles.
func (h *Hub) currentURL(tabID any) (any, error) {
	v, err := h.evalValue(tabID, "window.location.href", false)
	if errors.Is(err, errHung) {
		return nil, err
	}
	if err != nil {
		return "", nil
	}
	return nullish(v, ""), nil
}

type tabRec struct {
	id    any
	url   any
	title any
}

// tabIDSet is `new Map(tabs.map(t => [t.id, t]))`, empty on any failure.
func (h *Hub) tabIDSet() (keys []string, tabs map[string]any, err error) {
	tabs = map[string]any{}
	v, err := h.Request("tabs.list", nil)
	if errors.Is(err, errHung) {
		return nil, nil, err
	}
	list, ok := v.([]any)
	if err != nil || !ok {
		return nil, map[string]any{}, nil
	}
	for _, t := range list {
		if t == nil {
			return nil, map[string]any{}, nil // t.id throws
		}
	}
	for _, t := range list {
		k := mapKey(get(t, "id"))
		if _, seen := tabs[k]; !seen {
			keys = append(keys, k)
		}
		tabs[k] = t
	}
	return keys, tabs, nil
}

var refRE = lazyre.New(`^e[0-9]+$`)

// trimmed is selector.trim(), with the TypeError a non-string throws.
func trimmed(v any) (string, error) {
	switch x := v.(type) {
	case string:
		return jsonx.TrimJS(x), nil
	case nil:
		return "", errors.New("Cannot read properties of null (reading 'trim')")
	case undefinedT:
		return "", errors.New("Cannot read properties of undefined (reading 'trim')")
	}
	return "", errors.New("selector.trim is not a function")
}

func isRef(selector any) (bool, error) {
	s, err := trimmed(selector)
	if err != nil {
		return false, err
	}
	return refRE.MatchString(s), nil
}

type resolved struct {
	objectID any
	errMsg   string
}

func (h *Hub) resolveRef(tabID any, ref string) (resolved, error) {
	snap := h.refs.get(tabID)
	if snap == nil {
		return resolved{errMsg: `Ref "` + ref + `" is not known for this tab — call ChromeRelayReadDom first, then pass a ref it printed.`}, nil
	}
	entry, ok := snap.refs[jsonx.TrimJS(ref)]
	if !ok {
		return resolved{errMsg: `Ref "` + ref + `" was not in the last ChromeRelayReadDom of this tab (it listed ` + numString(float64(snap.size)) + ` refs). Re-read the DOM and use a ref from that output.`}, nil
	}
	p := jsonx.NewObject()
	setDef(p, "backendNodeId", entry.backendNodeID)
	res, err := h.cdp(tabID, "DOM.resolveNode", p)
	if errors.Is(err, errHung) {
		return resolved{}, err
	}
	if err != nil {
		return resolved{errMsg: `Ref "` + ref + `" could not be resolved: ` + err.Error()}, nil
	}
	objectID := optGet(optGet(res, "object"), "objectId")
	if !truthy(objectID) {
		age := math.Floor(float64(time.Since(snap.capturedAt).Milliseconds())/1000 + 0.5)
		return resolved{errMsg: `Ref "` + ref + `" (` + str(entry.role) + ` "` + str(entry.name) + `") no longer exists in the page — it was captured ` + numString(age) + `s ago and the DOM has changed since. Re-run ChromeRelayReadDom.`}, nil
	}
	return resolved{objectID: objectID}, nil
}

// describeElement is the one-line description of a facts object.
func describeElement(f any) string {
	if !truthy(f) {
		return "unknown element"
	}
	s := "<" + str(get(f, "tag"))
	if id := get(f, "id"); truthy(id) {
		s += "#" + str(id)
	}
	s += ">"
	if t := get(f, "text"); truthy(t) {
		s += ` "` + jsSlice(t, 60) + `"`
	}
	if href := get(f, "href"); truthy(href) {
		s += " href=" + str(href)
	}
	return s
}

// jsSlice is v.slice(0, n) on a string (other values print as themselves).
func jsSlice(v any, n int) string {
	if s, ok := v.(string); ok {
		return slice16(s, n)
	}
	return str(v)
}

func slice16(s string, n int) string {
	u := 0
	for i, r := range s {
		w := 1
		if r >= 0x10000 {
			w = 2
		}
		if u+w > n {
			return s[:i]
		}
		u += w
	}
	return s
}

func len16(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// sleep is the click's settle poll interval; tests shorten it.
var settlePoll, settleFor = 400 * time.Millisecond, 2500 * time.Millisecond

// Click is chromeRelayManager.click(tabId, selector, {index, allowHidden}).
func (h *Hub) Click(tabID, selector, index, allowHidden any) (*jsonx.Object, error) {
	out := jsonx.NewObject()
	failed := func(err error) (*jsonx.Object, error) {
		if errors.Is(err, errHung) {
			return nil, err
		}
		out = jsonx.NewObject()
		out.Set("success", false)
		setDef(out, "selector", selector)
		out.Set("error", err.Error())
		return out, nil
	}
	urlBefore, err := h.currentURL(tabID)
	if err != nil {
		return failed(err)
	}
	beforeKeys, _, err := h.tabIDSet()
	if err != nil {
		return failed(err)
	}
	before := map[string]bool{}
	for _, k := range beforeKeys {
		before[k] = true
	}

	var facts, matchCount, matchedIndex any = undefinedV, undefinedV, undefinedV
	var objectID any
	ref, err := isRef(selector)
	if err != nil {
		return failed(err)
	}
	if ref {
		r, err := h.resolveRef(tabID, selector.(string))
		if err != nil {
			return failed(err)
		}
		if r.errMsg != "" {
			o := jsonx.NewObject()
			o.Set("success", false)
			o.Set("error", r.errMsg)
			setDef(o, "selector", selector)
			return o, nil
		}
		objectID = r.objectID
		if facts, err = h.callOnNode(tabID, objectID, h.factsOnThis()); err != nil {
			return failed(err)
		}
		matchCount, matchedIndex = 1.0, 0.0
	} else {
		idx := nullish(index, 0.0)
		p, err := h.evalValue(tabID, tmpl(jsClickProbe,
			"${ELEMENT_FACTS_FN}", jsElementFacts,
			"${JSON.stringify(selector)}", jsonStringify(selector),
			"${index}", str(idx)), false)
		if err != nil {
			return failed(err)
		}
		if !truthy(p) {
			o := jsonx.NewObject()
			o.Set("success", false)
			o.Set("error", "The page did not answer the element query.")
			setDef(o, "selector", selector)
			return o, nil
		}
		matchCount = get(p, "matchCount")
		if !truthy(matchCount) {
			o := jsonx.NewObject()
			o.Set("success", false)
			setDef(o, "selector", selector)
			o.Set("matchCount", 0.0)
			o.Set("error", "No element matches "+str(selector)+`. If this came from ChromeRelayReadDom, pass the ref itself (e.g. "e4") — refs are accepted here.`)
			return o, nil
		}
		if truthy(get(p, "outOfRange")) {
			o := jsonx.NewObject()
			o.Set("success", false)
			setDef(o, "selector", selector)
			setDef(o, "matchCount", matchCount)
			o.Set("error", "index "+str(idx)+" is out of range: "+str(selector)+" matches "+str(matchCount)+" element(s).")
			return o, nil
		}
		facts = get(p, "facts")
		matchedIndex = get(p, "matchedIndex")
	}

	if truthy(facts) && !truthy(get(facts, "visible")) && !truthy(allowHidden) {
		reason := get(facts, "hiddenReason")
		rs, isStr := reason.(string)
		o := jsonx.NewObject()
		o.Set("success", false)
		setDef(o, "selector", selector)
		setDef(o, "matchCount", matchCount)
		setDef(o, "matchedIndex", matchedIndex)
		setDef(o, "element", facts)
		if isStr && strings.HasPrefix(rs, "detached") {
			o.Set("error", describeElement(facts)+" is no longer in the page — it was replaced or removed after ChromeRelayReadDom captured it. Read the DOM again and use a fresh ref; clicking this would have had no effect on anything the user can see.")
		} else {
			o.Set("error", "Refusing to click "+describeElement(facts)+": it is not visible to the user ("+str(reason)+"). "+
				"A person could not click this. If the page really does drive this element from script, retry with allowHidden: true.")
		}
		return o, nil
	}

	if objectID != nil {
		p := jsonx.NewObject()
		setDef(p, "objectId", objectID)
		p.Set("functionDeclaration", jsClickFn)
		p.Set("returnByValue", true)
		p.Set("awaitPromise", true)
		p.Set("userGesture", true)
		if _, err := h.cdp(tabID, "Runtime.callFunctionOn", p); err != nil {
			return failed(err)
		}
	} else {
		if _, err := h.evalValue(tabID, tmpl(jsClickBySelector,
			"${JSON.stringify(selector)}", jsonStringify(selector),
			"${matchedIndex ?? 0}", str(nullish(matchedIndex, 0.0))), true); err != nil {
			return failed(err)
		}
	}

	// Let the consequences settle: poll the tab list for new tabs.
	var opened []*tabRec
	seen := map[string]bool{}
	deadline := time.Now().Add(settleFor)
	readable := len(beforeKeys) > 0
	for time.Now().Before(deadline) {
		time.Sleep(settlePoll)
		keys, snap, err := h.tabIDSet()
		if err != nil {
			return failed(err)
		}
		if len(keys) == 0 {
			continue
		}
		readable = true
		for _, k := range keys {
			if before[k] || seen[k] {
				continue
			}
			seen[k] = true
			t := snap[k]
			opened = append(opened, &tabRec{id: get(t, "id"), url: or(get(t, "url"), "(loading)"), title: or(get(t, "title"), "")})
		}
		for _, rec := range opened {
			live := snap[mapKey(rec.id)]
			if live == nil {
				continue
			}
			if u := get(live, "url"); truthy(u) {
				rec.url = u
			}
			if t := get(live, "title"); truthy(t) {
				rec.title = t
			}
		}
		done := len(opened) > 0
		for _, o := range opened {
			if strictEq(o.url, "(loading)") || !truthy(o.title) {
				done = false
			}
		}
		if done {
			break
		}
	}
	urlAfter, err := h.currentURL(tabID)
	if err != nil {
		return failed(err)
	}

	out.Set("success", true)
	setDef(out, "selector", selector)
	setDef(out, "element", facts)
	setDef(out, "matchCount", matchCount)
	setDef(out, "matchedIndex", matchedIndex)
	navigated := false
	if truthy(urlAfter) && truthy(urlBefore) && !strictEq(urlAfter, urlBefore) {
		n := jsonx.NewObject()
		n.Set("from", urlBefore)
		n.Set("to", urlAfter)
		out.Set("navigated", n)
		navigated = true
	}
	note := ""
	hasNote := false
	addNote := func(s string) {
		if hasNote && note != "" {
			note += " " + s
		} else {
			note = s
		}
		hasNote = true
	}
	if len(opened) > 0 {
		list := make([]any, len(opened))
		for i, o := range opened {
			t := jsonx.NewObject()
			setDef(t, "id", o.id)
			t.Set("url", o.url)
			t.Set("title", o.title)
			list[i] = t
		}
		out.Set("openedTabs", list)
		addNote("This click opened " + numString(float64(len(opened))) + " new tab(s). They are NOT attached to Alma — " +
			"ask the user to attach one via the Alma extension before trying to read or drive it.")
	} else if !readable {
		addNote("Could not read the tab list, so it is unknown whether this click opened a new tab.")
	} else if href := get(facts, "href"); truthy(facts) && truthy(href) && httpRE.MatchString(str(href)) && !navigated {
		addNote("The page did not navigate and no new tab appeared, even though this element links to " + str(href) + ". The page likely handled the click in script.")
	}
	if truthy(facts) && !truthy(get(facts, "visible")) {
		addNote("Clicked an element the user cannot see (" + str(get(facts, "hiddenReason")) + "), because allowHidden was set.")
	}
	if truthy(matchCount) {
		if n, ok := jsNumber(matchCount); ok && n > 1 {
			addNote(str(selector) + " matched " + str(matchCount) + " elements; clicked index " + str(nullish(matchedIndex, 0.0)) + ". Pass index to choose another, or use a ref from ChromeRelayReadDom.")
		}
	}
	if hasNote {
		out.Set("note", note)
	}
	return out, nil
}

var httpRE = lazyre.New(`(?i)^https?:`)

func (h *Hub) factsOnThis() string {
	return tmpl(jsFactsOnThis, "${ELEMENT_FACTS_FN}", jsElementFacts)
}

// Type is chromeRelayManager.type(tabId, selector, text, pressEnter).
func (h *Hub) Type(tabID, selector, text, pressEnter any) (*jsonx.Object, error) {
	result := func(reason string, target any, msg any) *jsonx.Object {
		o := jsonx.NewObject()
		o.Set("success", false)
		o.Set("reason", reason)
		setDef(o, "target", target)
		setDef(o, "error", msg)
		return o
	}
	failed := func(err error) (*jsonx.Object, error) {
		if errors.Is(err, errHung) {
			return nil, err
		}
		return result("exception", undefinedV, err.Error()), nil
	}
	if isUndef(pressEnter) {
		pressEnter = false
	}
	ref, err := isRef(selector)
	if err != nil {
		return failed(err)
	}
	var refObjectID any
	if ref {
		r, err := h.resolveRef(tabID, selector.(string))
		if err != nil {
			return failed(err)
		}
		if r.errMsg != "" {
			return result("ref_unresolved", undefinedV, r.errMsg), nil
		}
		refObjectID = r.objectID
	}
	sel := jsonStringify(selector)
	var facts any
	if refObjectID != nil {
		facts, err = h.callOnNode(tabID, refObjectID, h.factsOnThis())
	} else {
		facts, err = h.evalValue(tabID, tmpl(jsTypeFacts, "${JSON.stringify(selector)}", sel, "${ELEMENT_FACTS_FN}", jsElementFacts), false)
	}
	if err != nil {
		return failed(err)
	}
	if !truthy(facts) {
		return result("not_found", undefinedV, "No element matches "+str(selector)+`. If this came from ChromeRelayReadDom, pass its ref (e.g. "e10") — refs are accepted here.`), nil
	}
	d := describeElement(facts)
	switch {
	case !truthy(get(facts, "editable")):
		return result("not_editable", facts, d+" cannot accept typing: it is a <"+str(get(facts, "tag"))+`>, not an input, textarea, or contenteditable element. Find the actual field with ChromeRelayReadDom (look for role "textbox").`), nil
	case truthy(get(facts, "disabled")):
		return result("disabled", facts, d+" is disabled, so it cannot receive text."), nil
	case truthy(get(facts, "readOnly")):
		return result("readonly", facts, d+" is readonly — text written here is discarded by the page, which is why this used to look like success."), nil
	case !truthy(get(facts, "visible")):
		return result("not_visible", facts, d+" is not visible to the user ("+str(get(facts, "hiddenReason"))+"); a person could not type into it."), nil
	}

	focusValue, err := h.evalValue(tabID, tmpl(jsTypeFocus, "${JSON.stringify(selector)}", sel), false)
	if err != nil {
		return failed(err)
	}
	var focusEval any
	if refObjectID != nil {
		tag := get(facts, "tag")
		input := strictEq(tag, "input") || strictEq(tag, "textarea")
		o := jsonx.NewObject()
		o.Set("success", true)
		o.Set("isContentEditable", !input)
		o.Set("isInput", input)
		focusEval = o
	} else {
		fallback := jsonx.NewObject()
		fallback.Set("success", false)
		fallback.Set("error", "The page did not answer the focus call.")
		focusEval = nullish(focusValue, fallback)
	}
	if !truthy(get(focusEval, "success")) {
		return result("focus_failed", facts, get(focusEval, "error")), nil
	}
	if refObjectID != nil {
		if _, err := h.callOnNode(tabID, refObjectID, jsTypeFocusRef); err != nil {
			return failed(err)
		}
	}

	switch {
	case truthy(get(focusEval, "isContentEditable")):
		p := jsonx.NewObject()
		setDef(p, "text", text)
		h.actInFront(tabID)
		if _, err := h.cdp(tabID, "Input.insertText", p); err != nil {
			return failed(err)
		}
	case refObjectID != nil:
		wrote, err := h.callOnNode(tabID, refObjectID, jsTypeWriteRef, text)
		if err != nil {
			return failed(err)
		}
		if !truthy(wrote) {
			return result("write_failed", facts, "The page did not accept the write."), nil
		}
	default:
		v, err := h.evalValue(tabID, tmpl(jsTypeWrite, "${JSON.stringify(selector)}", sel, "${JSON.stringify(text)}", jsonStringify(text)), false)
		if err != nil {
			return failed(err)
		}
		fallback := jsonx.NewObject()
		fallback.Set("success", false)
		fallback.Set("error", "The page did not answer the write call.")
		in := nullish(v, fallback)
		if !truthy(get(in, "success")) {
			return result("write_failed", facts, get(in, "error")), nil
		}
	}

	if truthy(pressEnter) {
		h.actInFront(tabID)
		for _, typ := range []string{"keyDown", "keyUp"} {
			p := jsonx.NewObject()
			p.Set("type", typ)
			p.Set("key", "Enter")
			p.Set("code", "Enter")
			p.Set("windowsVirtualKeyCode", 13.0)
			p.Set("nativeVirtualKeyCode", 13.0)
			if typ == "keyDown" {
				p.Set("text", "\r") // without it no keypress follows, and a form is not sent
			}
			if _, err := h.cdp(tabID, "Input.dispatchKeyEvent", p); err != nil {
				return failed(err)
			}
		}
	}

	var after any
	if refObjectID != nil {
		after, err = h.callOnNode(tabID, refObjectID, jsTypeValueRef)
	} else {
		after, err = h.evalValue(tabID, tmpl(jsTypeValue, "${JSON.stringify(selector)}", sel), false)
	}
	if err != nil {
		return failed(err)
	}
	out := jsonx.NewObject()
	out.Set("success", true)
	out.Set("target", facts)
	value, isStr := after.(string)
	if isStr {
		out.Set("value", value)
	}
	note, hasNote := "", false
	if isStr && !strictEq(value, text) && !truthy(pressEnter) {
		t, ok := jsString(text)
		if !ok {
			return failed(errNoPrimitive)
		}
		if strings.Contains(value, t) {
			note = `The field now reads "` + slice16(value, 120) + `" — the text was appended to existing content rather than replacing it.`
		} else {
			note = `The field now reads "` + slice16(value, 120) + `", which is not what was typed. The page may be reformatting or rejecting the input.`
		}
		hasNote = true
	}
	if truthy(pressEnter) {
		if hasNote && note != "" {
			note += " "
		}
		note += "Enter was pressed; the field may have been submitted and cleared."
		hasNote = true
	}
	if hasNote {
		out.Set("note", note)
	}
	return out, nil
}

// ReadContent is chromeRelayManager.readContent(tabId): it throws.
func (h *Hub) ReadContent(ctx context.Context, tabID any) (*jsonx.Object, error) {
	if h.cfg.Markdown == nil {
		return nil, errors.New("chromerelay: no markdown converter")
	}
	bundle, err := h.readability(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := h.evalValue(tabID, bundle, false); err != nil {
		return nil, err
	}
	article, err := h.evalValue(tabID, jsReadArticle, false)
	if err != nil {
		return nil, err
	}
	article = nullish(article, nil)
	var html any
	if c := optGet(article, "content"); truthy(c) {
		html = c
	} else {
		v, err := h.evalValue(tabID, jsReadFallback, false)
		if err != nil {
			return nil, err
		}
		html = nullish(v, "")
	}
	markdown, err := h.cfg.Markdown.Convert(ctx, html)
	if err != nil {
		return nil, err
	}
	truncated := len16(markdown) > maxMarkdownChars
	if truncated {
		markdown = slice16(markdown, maxMarkdownChars) + "\n..."
	}
	title, err := h.evalValue(tabID, "document.title", false)
	if err != nil {
		return nil, err
	}
	u, err := h.evalValue(tabID, "window.location.href", false)
	if err != nil {
		return nil, err
	}
	out := jsonx.NewObject()
	out.Set("url", nullish(u, ""))
	out.Set("title", nullish(nullish(optGet(article, "title"), title), ""))
	out.Set("markdown", markdown)
	out.Set("truncated", truncated)
	return out, nil
}

func (h *Hub) readability(ctx context.Context) (string, error) {
	h.bundleMu.Lock()
	defer h.bundleMu.Unlock()
	if h.bundle != "" {
		return h.bundle, nil
	}
	src, err := h.cfg.Markdown.Readability(ctx)
	if err != nil {
		return "", err
	}
	h.bundle = "(() => { const module = { exports: {} }; const exports = module.exports; " + src + " window.Readability = module.exports || exports; })();"
	return h.bundle, nil
}

// routes for click, type, read and read-dom.

func (h *Hub) click(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := reqBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	v := h.forRequest(r, b)
	res, err := v.inTab(field(b, "tabId"), func(tab any) (*jsonx.Object, error) {
		return v.Click(tab, field(b, "selector"), undefinedV, undefinedV)
	})
	if err != nil {
		return fail(w, r, 500, err, "Failed to click")
	}
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Hub) typeText(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := reqBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	v := h.forRequest(r, b)
	res, err := v.inTab(field(b, "tabId"), func(tab any) (*jsonx.Object, error) {
		return v.Type(tab, field(b, "selector"), field(b, "text"), field(b, "pressEnter"))
	})
	if err != nil {
		return fail(w, r, 500, err, "Failed to type")
	}
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Hub) read(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := reqBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	v := h.forRequest(r, b)
	res, err := v.inTab(field(b, "tabId"), func(tab any) (*jsonx.Object, error) {
		return v.ReadContent(r.Context(), tab)
	})
	if err != nil {
		return fail(w, r, 500, err, "Failed to read content")
	}
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Hub) readDomRoute(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := reqBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	v := h.forRequest(r, b)
	res, err := v.inTab(field(b, "tabId"), v.ReadDom)
	if err != nil {
		return fail(w, r, 500, err, "Failed to read DOM")
	}
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}
