package app

// Inspect mode (PreviewContainer handleToggleInspect + IabManager
// startInspect): Electron's own picker overlay is injected into the page;
// its CDP binding becomes an in-page queue polled through Eval. A batch
// the picker is done with waits in the composer as chips (pk_stage.go)
// and goes out as buildElementPickMessage's block with the next send.

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

const bpInspectShim = `window.__almaIabInspectReport = function (p) { (window.__almaBpInspectQ = window.__almaBpInspectQ || []).push(p); };`

const bpInspectPoll = `(() => { const q = window.__almaBpInspectQ || []; window.__almaBpInspectQ = []; if (q.length) return JSON.stringify(q); return window.__almaIabInspect ? '' : 'gone'; })()`

// bpSetInspect starts or stops the picker in the tab's page.
func (a *App) bpSetInspect(t *bpTab, on bool) {
	b := a.bpS()
	b.inspectSeq++
	if !on || t == nil || t.view == nil {
		if b.inspecting && t != nil {
			a.bpEval(t, `window.__almaIabInspect ? (window.__almaIabInspect.cleanup(), true) : true`, func(any, error) {})
		}
		b.inspecting, b.inspectTab = false, ""
		return
	}
	seq := b.inspectSeq
	b.inspecting, b.inspectTab = true, t.id
	a.bpEval(t, bpInspectShim+"\n"+bpInspectScriptStaged, func(_ any, err error) {
		if err != nil && b.inspectSeq == seq {
			b.inspecting = false
			a.showError(err.Error())
			return
		}
		a.bpInspectLoop(t, seq)
	})
}

// bpInspectLoop polls the in-page queue until the session ends.
func (a *App) bpInspectLoop(t *bpTab, seq int) {
	b := a.bpS()
	if b.inspectSeq != seq || !b.inspecting {
		return
	}
	a.bpEvalQuiet(t, bpInspectPoll, func(r any, err error) {
		if b.inspectSeq != seq {
			return
		}
		s, _ := r.(string)
		switch {
		case err != nil || s == "gone":
			b.inspecting, b.inspectTab = false, ""
			a.redrawAll()
			return
		case s != "":
			for _, raw := range bpInspectBatch(s) {
				a.bpInspectPicked(t, raw)
			}
			a.redrawAll()
			if !b.inspecting {
				return
			}
		}
		time.AfterFunc(220*time.Millisecond, func() { a.onUI(func() { a.bpInspectLoop(t, seq) }) })
	})
}

// bpInspectBatch is the reports in a poll's answer. The picker reports
// each one as a JSON string (report(JSON.stringify(p)), the shape the
// Electron CDP binding takes), so the queue holds strings: each is
// unwrapped to its object. An entry already an object passes through.
func bpInspectBatch(s string) []json.RawMessage {
	var batch []json.RawMessage
	if json.Unmarshal([]byte(s), &batch) != nil {
		return nil
	}
	out := batch[:0]
	for _, raw := range batch {
		var str string
		if json.Unmarshal(raw, &str) == nil {
			raw = json.RawMessage(str)
		}
		if json.Valid(raw) {
			out = append(out, raw)
		}
	}
	return out
}

// bpInspectTick ends the session when the tab it lives in is left or
// navigates (a new document kills the overlay).
func (a *App) bpInspectTick(w *bpWs, t *bpTab) {
	b := a.bpS()
	if !b.inspecting {
		return
	}
	if t == nil || t.id != b.inspectTab || t.view == nil {
		if old := w.find(b.inspectTab); old != nil {
			a.bpSetInspect(old, false)
		} else {
			b.inspectSeq++
			b.inspecting, b.inspectTab = false, ""
		}
	}
}

// bpPickEl is PickedElementInfo (the DOM and region kinds).
type bpPickEl struct {
	Kind     string            `json:"kind"`
	Selector string            `json:"selector"`
	Tag      string            `json:"tag"`
	ID       string            `json:"id"`
	Classes  []string          `json:"classes"`
	Role     string            `json:"role"`
	Text     string            `json:"text"`
	HTML     string            `json:"html"`
	Rect     *bpPickRect       `json:"rect"`
	Attrs    map[string]string `json:"attrs"`
	React    *struct {
		Components []string `json:"components"`
		Source     string   `json:"source"`
	} `json:"react"`
	Anchors []struct {
		Selector string     `json:"selector"`
		Label    string     `json:"label"`
		Rect     bpPickRect `json:"rect"`
	} `json:"anchors"`
	Container *struct {
		Selector string `json:"selector"`
		Label    string `json:"label"`
	} `json:"container"`
	Message string `json:"message"`

	PageRect *bpPickRect `json:"pageRect"` // a region's drawn box, for the card's hover highlight

	x3 x3PickExtra // x3_inspect.go: cssRules, inlineStyle, regionShot, cardShot
}

type bpPickRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

func bpRound(v float64) int { return int(math.Round(v)) }

// bpInspectPicked handles one report from the page.
func (a *App) bpInspectPicked(t *bpTab, raw json.RawMessage) {
	b := a.bpS()
	var rep struct {
		Cancelled bool       `json:"cancelled"`
		Items     []bpPickEl `json:"items"`
	}
	_ = json.Unmarshal(raw, &rep)
	b.inspecting, b.inspectTab = false, ""
	b.inspectSeq++
	if rep.Cancelled || len(rep.Items) == 0 {
		return
	}
	// With no thread open the picks wait in the home composer, whose send
	// creates the thread (cmpCreateAndSend).
	a.x3InspectSubmit(t, rep.Items) // x3_inspect.go: CSS provenance and shots, then cmpSubmit
}

func bpPickLabel(el *bpPickEl) string {
	if el.Kind == "region" {
		if el.Rect != nil {
			return fmt.Sprintf("region %d×%d", bpRound(el.Rect.Width), bpRound(el.Rect.Height))
		}
		return "region"
	}
	if el.ID != "" {
		return el.Tag + "#" + el.ID
	}
	if len(el.Classes) > 0 {
		return el.Tag + "." + el.Classes[0]
	}
	return el.Tag
}

func bpPickLines(el *bpPickEl, ind string) []string {
	var l []string
	add := func(f string, args ...any) { l = append(l, ind+fmt.Sprintf(f, args...)) }
	react := func(what string) {
		if el.React != nil && len(el.React.Components) > 0 {
			src := ""
			if el.React.Source != "" {
				src = " — " + el.React.Source
			}
			add("- %s (innermost first): %s%s", what, strings.Join(el.React.Components, " < "), src)
		}
	}
	box := func() {
		if el.Rect != nil {
			add("- box: %d×%d at (%d, %d) in the viewport", bpRound(el.Rect.Width), bpRound(el.Rect.Height), bpRound(el.Rect.X), bpRound(el.Rect.Y))
		}
	}
	if el.Kind == "region" {
		add("- kind: freeform REGION the user drew with a marquee — an area, not a single element")
		box()
		if el.Container != nil {
			add("- smallest element containing the region: %s — selector: %s", el.Container.Label, el.Container.Selector)
		}
		if len(el.Anchors) > 0 {
			add("- elements inside the region:")
			for i, an := range el.Anchors {
				add("  %d. %s — %s (%d×%d at %d, %d)", i+1, an.Label, an.Selector, bpRound(an.Rect.Width), bpRound(an.Rect.Height), bpRound(an.Rect.X), bpRound(an.Rect.Y))
			}
		}
		if el.Text != "" {
			add("- text in the containing element: %q", el.Text)
		}
		react("React owner components of the container")
		l = append(l, x3PickRegionLines(el, ind)...) // x3_inspect.go
		return l
	}
	add("- selector: %s", el.Selector)
	idp, clp := "", ""
	if el.ID != "" {
		idp = fmt.Sprintf(` id="%s"`, el.ID)
	}
	if len(el.Classes) > 0 {
		clp = fmt.Sprintf(` class="%s"`, strings.Join(el.Classes, " "))
	}
	add("- element: <%s%s%s>", el.Tag, idp, clp)
	if el.Role != "" {
		add("- role: %s", el.Role)
	}
	if el.Text != "" {
		add(`- text: "%s"`, el.Text)
	}
	box()
	if len(el.Attrs) > 0 {
		keys := make([]string, 0, len(el.Attrs))
		for k := range el.Attrs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = fmt.Sprintf(`%s="%s"`, k, el.Attrs[k])
		}
		add("- attributes: %s", strings.Join(parts, " "))
	}
	if el.HTML != "" {
		add("- outerHTML (truncated): %s", el.HTML)
	}
	react("React owner components")
	l = append(l, x3PickCSSLines(el, ind)...) // x3_inspect.go
	return l
}

// bpPickMessage is buildElementPickMessage's content (no CSS provenance:
// that needs CDP's CSS domain, which mygo's web view does not expose).
func bpPickMessage(items []bpPickEl, url, title string) string {
	single := len(items) == 1
	region := false
	for _, it := range items {
		if it.Kind == "region" {
			region = true
		}
	}
	var intro string
	switch {
	case single && !region:
		intro = "The user point-and-clicked this element in the artifact preview browser and described what should change about it. Use the location details below (selector, viewport box, matched CSS source, React owner) to locate the source in this thread's workspace that renders/styles this element, and make the change."
	case single:
		intro = "The user drew a region over the artifact preview browser and described what should change inside it. Use the location details below (containing element, elements inside the region, viewport box) — plus the attached region screenshot, if any — to locate the source in this thread's workspace and make the change."
	default:
		intro = fmt.Sprintf("The user marked %d elements/regions in the artifact preview browser and described a change for each. For every numbered item below, use its location details (selector or containing element, viewport box, matched CSS source, React owner) to locate the source in this thread's workspace and make the requested change.", len(items))
	}
	lines := []string{intro, ""}
	if url != "" {
		pg := "page: " + url
		if title != "" {
			pg += " (" + title + ")"
		}
		lines = append(lines, pg, "")
	}
	type card struct {
		L   string      `json:"l"`
		T   string      `json:"t"`
		N   string      `json:"n,omitempty"`
		B   string      `json:"b,omitempty"`
		Src string      `json:"src,omitempty"` // x3_inspect.go
		Sel string      `json:"sel,omitempty"`
		R   *bpPickRect `json:"r,omitempty"`
		Sh  string      `json:"sh,omitempty"` // x3_inspect.go
	}
	cards := make([]card, 0, len(items))
	for i := range items {
		it := &items[i]
		note := strings.TrimSpace(it.Message)
		prefix, ind := "", ""
		if !single {
			prefix, ind = fmt.Sprintf("[%d] ", i+1), "  "
		}
		lines = append(lines, fmt.Sprintf(`%srequested change: "%s"`, prefix, note))
		lines = append(lines, bpPickLines(it, ind)...)
		lines = append(lines, "")
		cd := card{L: bpPickLabel(it), T: it.Tag, N: note, Sel: it.Selector}
		cd.Src, cd.Sh = x3PickCard(it) // x3_inspect.go
		if it.Rect != nil {
			cd.B = fmt.Sprintf("%d×%d", bpRound(it.Rect.Width), bpRound(it.Rect.Height))
		}
		if it.Kind == "region" {
			cd.R = it.PageRect // bz_inspect.go lights it on hover
			cd.Sel = ""
			if it.Container != nil {
				cd.Sel = it.Container.Selector
			}
		}
		cards = append(cards, cd)
	}
	block := "<picked-element>\n" + strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n</picked-element>"
	cj, _ := json.Marshal(map[string]any{"els": cards})
	return block + "\n\n<system-reminder>alma-picked-elements:" + string(cj) + "</system-reminder>"
}
