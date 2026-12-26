package chromerelay

import (
	"errors"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

var (
	skipRoles        = roleSet("none", "generic", "InlineTextBox", "ignored")
	interactiveRoles = roleSet("button", "link", "textbox", "searchbox", "combobox", "listbox", "option", "checkbox", "radio",
		"switch", "slider", "spinbutton", "menuitem", "menuitemcheckbox", "menuitemradio", "tab", "treeitem")
	structuralRoles = roleSet("generic", "group", "list", "table", "row", "rowgroup", "grid", "treegrid", "menu", "menubar",
		"toolbar", "tablist", "tree", "directory", "document", "application", "presentation", "none")
)

func roleSet(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

func hasRole(set map[string]bool, role any) bool {
	s, ok := role.(string)
	return ok && set[s]
}

const readDomUsage = "Pass a ref (e.g. \"e4\") straight to ChromeRelayClick/ChromeRelayType as the selector — no need to build CSS. " +
	"Refs belong to THIS snapshot: after the page navigates or re-renders, read the DOM again rather than reusing them " +
	"(a stale ref is reported as such instead of silently hitting the wrong element). " +
	"Anything the user cannot actually reach — transparent, scaled away, covered by another element, or parked off the " +
	"document — is marked [hidden: …] on its line, and Click refuses it unless you pass allowHidden. Elements that are " +
	"merely scrolled out of view are not marked: clicking scrolls to them."

type axEntry struct {
	ref           string
	role, name    any
	value         any // undefined when falsy
	depth         int
	focused       bool
	disabled      bool
	backendNodeID any
}

type domFact struct {
	tag   string
	attrs *jsonx.Object
	path  string // "" for none
}

// errJS is a TypeError the Node code would throw inside readDom's try (it
// falls back to the JS extraction).
var errJS = errors.New("chromerelay: readDom threw")

// ReadDom is chromeRelayManager.readDom(tabId): it throws only when the
// fallback does.
func (h *Hub) ReadDom(tabID any) (*jsonx.Object, error) {
	out, err := h.readDomTree(tabID)
	if err == nil || errors.Is(err, errHung) {
		return out, err
	}
	h.cfg.Logf("[ChromeRelay] AX tree failed, falling back to JS extraction: %v", err)
	v, err := h.evalValue(tabID, jsDomFallback, false)
	if err != nil {
		return nil, err
	}
	title, err := h.evalValue(tabID, "document.title", false)
	if err != nil {
		return nil, err
	}
	u, err := h.evalValue(tabID, "window.location.href", false)
	if err != nil {
		return nil, err
	}
	o := jsonx.NewObject()
	o.Set("url", nullish(u, ""))
	o.Set("title", nullish(title, ""))
	o.Set("elements", nullish(v, "(empty)"))
	return o, nil
}

func (h *Hub) readDomTree(tabID any) (*jsonx.Object, error) {
	tree, err := h.cdp(tabID, "Accessibility.getFullAXTree", jsonx.NewObject())
	if err != nil {
		return nil, err
	}
	var nodes []any
	if n := or(optGet(tree, "nodes"), []any{}); true {
		l, ok := n.([]any)
		if !ok {
			return nil, errJS // not iterable
		}
		nodes = l
	}
	parent := map[string]any{}
	for _, node := range nodes {
		if node == nil {
			return nil, errJS
		}
		if ids := get(node, "childIds"); truthy(ids) {
			l, ok := ids.([]any)
			if !ok {
				if _, isStr := ids.(string); !isStr {
					return nil, errJS
				}
				for _, c := range ids.(string) { // a string iterates its characters
					parent[mapKey(string(c))] = get(node, "nodeId")
				}
				continue
			}
			for _, c := range l {
				parent[mapKey(c)] = get(node, "nodeId")
			}
		}
	}
	depthCache := map[string]int{}
	var depth func(id any, guard int) (int, error)
	depth = func(id any, guard int) (int, error) {
		k := mapKey(id)
		if d, ok := depthCache[k]; ok {
			return d, nil
		}
		if guard > 10000 {
			return 0, errors.New("Maximum call stack size exceeded")
		}
		d := 0
		if p, ok := parent[k]; ok && truthy(p) {
			pd, err := depth(p, guard+1)
			if err != nil {
				return 0, err
			}
			d = pd + 1
		}
		depthCache[k] = d
		return d, nil
	}

	var entries []axEntry
	for _, node := range nodes {
		if truthy(optGet(get(node, "ignored"), "value")) {
			continue
		}
		role := or(optGet(get(node, "role"), "value"), "")
		name := or(optGet(get(node, "name"), "value"), "")
		if hasRole(skipRoles, role) {
			continue
		}
		if strictEq(role, "StaticText") && !truthy(name) {
			continue
		}
		if !hasRole(interactiveRoles, role) {
			continue // filter 'interactive' (the only one the routes and tools use)
		}
		d, err := depth(or(get(node, "nodeId"), ""), 0)
		if err != nil {
			return nil, err
		}
		if d > 15 {
			continue
		}
		e := axEntry{ref: "e" + numString(float64(len(entries))), role: role, name: name, depth: d, backendNodeID: or(get(node, "backendDOMNodeId"), 0.0)}
		e.value = undefinedV
		if v := optGet(get(node, "value"), "value"); truthy(v) {
			e.value = v
		}
		if props := get(node, "properties"); truthy(props) {
			l, ok := props.([]any)
			if _, isStr := props.(string); isStr {
				ok, l = true, nil // its characters have no name
			}
			if !ok {
				return nil, errJS
			}
			for _, p := range l {
				if p == nil {
					return nil, errJS
				}
				switch {
				case strictEq(get(p, "name"), "focused"):
					e.focused = truthy(optGet(get(p, "value"), "value"))
				case strictEq(get(p, "name"), "disabled"):
					e.disabled = truthy(optGet(get(p, "value"), "value"))
				}
			}
		}
		entries = append(entries, e)
	}

	// One DOM.getDocument for the whole page: tag, attributes and a CSS
	// path per element. Enrichment only: a failure keeps what was found.
	facts := map[string]*domFact{}
	if doc, err := h.cdp(tabID, "DOM.getDocument", domDocParams()); err == nil {
		_ = walkDom(optGet(doc, "root"), nil, 0, facts)
	} else if errors.Is(err, errHung) {
		return nil, err
	}

	hidden := map[string]string{}
	var paths []any
	seenPath := map[string]bool{}
	for _, e := range entries {
		if f := facts[mapKey(e.backendNodeID)]; f != nil && f.path != "" && !seenPath[f.path] {
			seenPath[f.path] = true
			paths = append(paths, f.path)
		}
	}
	if len(paths) > 0 {
		v, err := h.evalValue(tabID, tmpl(jsDomProbe, "${ELEMENT_FACTS_FN}", jsElementFacts, "${JSON.stringify(paths)}", jsonx.MarshalString(paths)), false)
		if errors.Is(err, errHung) {
			return nil, err
		}
		if o, ok := jsonx.AsObject(nullish(v, nil)); err == nil && ok {
			for _, k := range o.Keys() {
				hidden[k] = str(o.Val(k))
			}
		}
	}

	// Compact: drop empty structural nodes with nothing meaningful below.
	has := make([]bool, len(entries))
	for i := len(entries) - 1; i >= 0; i-- {
		for j := i + 1; j < len(entries); j++ {
			if entries[j].depth <= entries[i].depth {
				break
			}
			if hasRole(interactiveRoles, entries[j].role) || truthy(entries[j].name) || has[j] {
				has[i] = true
				break
			}
		}
	}
	var compacted []axEntry
	for i, e := range entries {
		if !hasRole(structuralRoles, e.role) || hasRole(interactiveRoles, e.role) || truthy(e.name) || has[i] {
			compacted = append(compacted, e)
		}
	}

	const maxChars = 6000
	var sb strings.Builder
	outLen := 0
	refs := map[string]refEntry{}
	size := 0
	for _, e := range compacted {
		dom := facts[mapKey(e.backendNodeID)]
		attr := func(k string) any {
			if dom == nil {
				return undefinedV
			}
			return field(dom.attrs, k)
		}
		selector := ""
		switch id := attr("id"); {
		case truthy(id):
			s, ok := id.(string)
			if !ok {
				return nil, errJS // raw.replace is not a function
			}
			selector = "#" + cssIdent(s)
		case dom != nil && truthy(attr("name")):
			selector = dom.tag + `[name="` + str(attr("name")) + `"]`
		case dom != nil && truthy(attr("aria-label")):
			selector = dom.tag + `[aria-label="` + str(attr("aria-label")) + `"]`
		case dom != nil && truthy(attr("data-testid")):
			selector = dom.tag + `[data-testid="` + str(attr("data-testid")) + `"]`
		}
		if _, dup := refs[e.ref]; !dup {
			size++
		}
		refs[e.ref] = refEntry{backendNodeID: e.backendNodeID, role: e.role, name: e.name}

		line := strings.Repeat("  ", min(e.depth, 6)) + e.ref + " " + str(e.role)
		if truthy(e.name) {
			s, ok := e.name.(string)
			if !ok {
				return nil, errJS
			}
			line += ` "` + slice16(s, 80) + `"`
		}
		if truthy(e.value) {
			s, ok := e.value.(string)
			if !ok {
				return nil, errJS
			}
			line += ` val="` + slice16(s, 40) + `"`
		}
		if dom != nil {
			line += " <" + dom.tag
			if id := attr("id"); truthy(id) {
				line += "#" + str(id)
			}
			line += ">"
			if href := attr("href"); truthy(href) {
				s, ok := href.(string)
				if !ok {
					return nil, errJS
				}
				line += " href=" + slice16(s, 60)
			}
			for _, k := range []string{"type", "name", "target"} {
				if v := attr(k); truthy(v) {
					line += " " + k + "=" + str(v)
				}
			}
		}
		if selector != "" {
			line += " sel=" + selector
		}
		var flags []string
		if e.focused {
			flags = append(flags, "focused")
		}
		if e.disabled {
			flags = append(flags, "disabled")
		}
		if dom != nil && dom.path != "" {
			if r, ok := hidden[dom.path]; ok && r != "" {
				flags = append(flags, "hidden: "+r)
			}
		}
		if len(flags) > 0 {
			line += " [" + strings.Join(flags, ",") + "]"
		}
		line += "\n"
		if outLen+len16(line) > maxChars {
			sb.WriteString("... (truncated — " + numString(float64(len(compacted))) + " elements found, " + numString(float64(size)) + " shown)\n")
			break
		}
		sb.WriteString(line)
		outLen += len16(line)
	}

	title, err := h.evalValue(tabID, "document.title", false)
	if err != nil {
		return nil, err
	}
	u, err := h.evalValue(tabID, "window.location.href", false)
	if err != nil {
		return nil, err
	}
	h.refs.set(tabID, &refSnapshot{capturedAt: time.Now(), refs: refs, size: size})

	elements := sb.String()
	if elements == "" {
		elements = "(no interactive elements found)"
	}
	o := jsonx.NewObject()
	o.Set("url", nullish(u, ""))
	o.Set("title", nullish(title, ""))
	o.Set("elements", elements)
	o.Set("usage", readDomUsage)
	return o, nil
}

func domDocParams() *jsonx.Object {
	p := jsonx.NewObject()
	p.Set("depth", -1.0)
	p.Set("pierce", true)
	return p
}

// walkDom records each element's tag, attributes and CSS path. parentPath
// nil is "no path yet" (undefined), noPath a subtree no document-level
// querySelector reaches (null).
func walkDom(node any, parentPath *string, nth int, facts map[string]*domFact) error {
	if !truthy(node) {
		return nil
	}
	own := parentPath
	nodeType := get(node, "nodeType")
	switch {
	case strictEq(nodeType, 1.0) && truthy(get(node, "nodeName")):
		tag := strings.ToLower(str(get(node, "nodeName")))
		var p string
		switch {
		case parentPath == &noPath:
			own = &noPath
		case parentPath == nil:
			p = tag
			own = &p
		default:
			p = *parentPath + " > " + tag + ":nth-child(" + numString(float64(nth)) + ")"
			own = &p
		}
		if id := get(node, "backendNodeId"); truthy(id) {
			attrs := jsonx.NewObject()
			if flat := or(get(node, "attributes"), []any{}); true {
				l, ok := flat.([]any)
				if !ok {
					return errJS // flat.length on a non-array: indexes read undefined; stop like a throw
				}
				for i := 0; i+1 < len(l); i += 2 {
					attrs.Set(str(l[i]), l[i+1])
				}
			}
			f := &domFact{tag: tag, attrs: attrs}
			if own != &noPath {
				f.path = *own
			}
			facts[mapKey(id)] = f
		}
	case strictEq(nodeType, 9.0):
		if parentPath == &noPath {
			own = &noPath
		} else {
			own = nil
		}
	}
	n := 0
	if ch := or(get(node, "children"), []any{}); true {
		l, ok := ch.([]any)
		if !ok {
			return errJS
		}
		for _, c := range l {
			if c == nil {
				return errJS // child.nodeType on null
			}
			if strictEq(get(c, "nodeType"), 1.0) {
				n++
			}
			if err := walkDom(c, own, n, facts); err != nil {
				return err
			}
		}
	}
	if cd := get(node, "contentDocument"); truthy(cd) {
		if err := walkDom(cd, &noPath, 0, facts); err != nil {
			return err
		}
	}
	if roots := or(get(node, "shadowRoots"), []any{}); true {
		l, ok := roots.([]any)
		if !ok {
			return errJS
		}
		for _, r := range l {
			if err := walkDom(r, &noPath, 0, facts); err != nil {
				return err
			}
		}
	}
	return nil
}

var noPath = ""

var cssSpecial = lazyre.New(`[^\w-]`)

// cssIdent escapes an id for a `#id` selector.
func cssIdent(raw string) string {
	return cssSpecial.ReplaceAllStringFunc(raw, func(s string) string { return `\` + s })
}
