package presentations

// validate.go is the PresentationValidate tool (electron/tools/presentation.ts
// presentationValidateTool): loadPresentationState, then validatePresentation
// (electron/presentations/validation.ts) on the parsed state, with the
// state's slide count and its outputPath relative to the workspace root.
//
// Validate answers only for a state Go reads exactly as Node does: the file
// exists, is UTF-8 without a BOM or lone surrogate, parses, passes the
// schema check (schema.go) and has an absolute outputPath. Anything else
// (Node's ENOENT, zod's error, a relative outputPath that Node resolves
// against its cwd, an SVG whose /i regexes JS and Go fold differently) goes
// to Node.

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// ValidateEnv keeps PresentationValidate in Node; the Go turn reads it
// with ALMA_NODE_GEN_OWNER (Node sends no config for it then either).
const ValidateEnv = "ALMA_NODE_GEN_NATIVE_TOOLS2"

// ValidateEnabled reports whether Go may run PresentationValidate.
func ValidateEnabled() bool {
	return os.Getenv(ValidateEnv) != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1"
}

// slideSize is validation.ts SLIDE_SIZE.
var slideSize = map[string][2]float64{"wide": {13.333, 7.5}, "standard": {10, 7.5}}

// jsSpace is JS's \s (WhiteSpace and LineTerminator).
const jsSpace = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

// unsafeSVG are validation.ts's five unsafe_svg regexes.
var unsafeSVG = []*lazyre.Regexp{
	lazyre.New(`(?i)<(?:script|foreignObject)\b`),
	lazyre.New(`(?i)` + jsSpace + `on[a-z]+` + jsSpace + `*=`),
	lazyre.New(`(?i)(?:href|src)` + jsSpace + `*=` + jsSpace + `*["'](?:https?:|file:|javascript:)`),
	lazyre.New(`(?i)@import\b`),
	lazyre.New(`(?i)url\(` + jsSpace + `*["']?` + jsSpace + `*(?:https?:|file:|javascript:)`),
}

// Validate runs PresentationValidate for presentation id in the workspace
// root. roles is getPresentationLayout(key)?.roles. It returns the tool's
// output as JSON text, or ok=false for Node.
func Validate(root, id string, roles func(string) ([]string, bool)) (string, bool) {
	if !filepath.IsAbs(root) || !simpleSegment(id) {
		return "", false
	}
	raw, err := os.ReadFile(filepath.Join(root, ".alma", "presentations", id, "presentation.json"))
	if err != nil || !validText(raw) {
		return "", false
	}
	v, err := jsonx.Parse(raw)
	if err != nil || !presentationOK(v) {
		return "", false
	}
	spec := v.(*jsonx.Object)
	out, _ := spec.Val("outputPath").(string)
	if !absOutput(out) || strings.ContainsRune(out, 0) {
		return "", false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(out))
	if err != nil {
		return "", false
	}
	issues, ok := validatePresentation(spec, roles)
	if !ok {
		return "", false
	}
	errs, warns := []any{}, []any{}
	for _, is := range issues {
		if is.Val("severity") == "error" {
			errs = append(errs, is)
		} else {
			warns = append(warns, is)
		}
	}
	slides, _ := spec.Val("slides").([]any)
	res := jsonx.NewObject()
	res.Set("valid", len(errs) == 0)
	res.Set("errors", errs)
	res.Set("warnings", warns)
	res.Set("slide_count", float64(len(slides)))
	res.Set("output_path", rel) // path.relative(...) || '.': Rel gives "." for the root itself
	return jsonx.MarshalString(res), true
}

// absOutput: path.relative(root, out) reads out as it stands. On Windows
// (G299) that is a drive or UNC path; path.win32 resolves a rooted \x
// against the cwd's drive, and a \\?\ path its own way, which Go leaves to
// Node. path.win32.relative compares case-insensitively, as filepath.Rel
// does there.
func absOutput(out string) bool {
	if runtime.GOOS != "windows" {
		return strings.HasPrefix(out, "/")
	}
	return filepath.IsAbs(out) && !strings.HasPrefix(out, `\\?\`) && !strings.HasPrefix(out, `//?/`)
}

// validText: readFile(path, "utf8") then JSON.parse reads it as Go does.
func validText(raw []byte) bool {
	return !hasLoneSurrogateEscape(raw) && !strings.HasPrefix(string(raw), "\uFEFF") && utf8.Valid(raw)
}

func issue(severity, code, message, slideID, elementID string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("severity", severity)
	o.Set("code", code)
	o.Set("message", message)
	if slideID != "" {
		o.Set("slideId", slideID)
	}
	if elementID != "" {
		o.Set("elementId", elementID)
	}
	return o
}

func num(o *jsonx.Object, k string, def float64) float64 {
	if x, ok := o.Val(k).(float64); ok {
		return x
	}
	return def
}

func arr(o *jsonx.Object, k string) ([]any, bool) {
	a, ok := o.Val(k).([]any)
	return a, ok
}

func objs(a []any) []*jsonx.Object {
	out := make([]*jsonx.Object, 0, len(a))
	for _, x := range a {
		o, _ := jsonx.AsObject(x)
		out = append(out, o)
	}
	return out
}

var fmtNum = jsonx.FormatNumber

func validatePresentation(spec *jsonx.Object, roles func(string) ([]string, bool)) ([]*jsonx.Object, bool) {
	var issues []*jsonx.Object
	sl, _ := arr(spec, "slides")
	slides := objs(sl)
	if len(slides) == 0 {
		issues = append(issues, issue("warning", "empty_deck", "The presentation has no slides yet", "", ""))
	}
	seen := map[string]bool{}
	for _, s := range slides {
		id := str(s, "id")
		if seen[id] {
			issues = append(issues, issue("error", "duplicate_slide_id", "Duplicate slide id: "+id, id, ""))
		}
		seen[id] = true
		var ok bool
		if issues, ok = validateSlide(s, spec, issues, roles); !ok {
			return nil, false
		}
	}
	for i := 1; i < len(slides); i++ {
		if str(slides[i-1], "layoutKey") == str(slides[i], "layoutKey") {
			issues = append(issues, issue("warning", "adjacent_duplicate_layout",
				"Slides "+str(slides[i-1], "id")+" and "+str(slides[i], "id")+" use the same layout", str(slides[i], "id"), ""))
		}
	}
	return issues, true
}

type box struct{ x, y, w, h float64 }

func boxOf(e *jsonx.Object) box {
	return box{num(e, "x", 0), num(e, "y", 0), num(e, "w", 0), num(e, "h", 0)}
}

func overlaps(a, b box) bool {
	return a.x < b.x+b.w && a.x+a.w > b.x && a.y < b.y+b.h && a.y+a.h > b.y
}

func overlapAreaRatio(a, b box) float64 {
	w := max(0, min(a.x+a.w, b.x+b.w)-max(a.x, b.x))
	h := max(0, min(a.y+a.h, b.y+b.h)-max(a.y, b.y))
	return w * h / min(a.w*a.h, b.w*b.h)
}

// textOf is `element.runs?.map(run => run.text).join("") ?? element.text`.
func textOf(e *jsonx.Object) string {
	if runs, ok := arr(e, "runs"); ok {
		var b strings.Builder
		for _, r := range objs(runs) {
			b.WriteString(str(r, "text"))
		}
		return b.String()
	}
	return str(e, "text") // default ''
}

// splitLines is text.split(/\r?\n/).
func splitLines(s string) []string {
	parts := strings.Split(s, "\n")
	for i := 0; i < len(parts)-1; i++ {
		parts[i] = strings.TrimSuffix(parts[i], "\r")
	}
	return parts
}

func approximateTextOverflow(e *jsonx.Object) bool {
	text := textOf(e)
	if jsonx.TrimJS(text) == "" {
		return false
	}
	b := boxOf(e)
	margin := num(e, "margin", 0)
	fontSize := num(e, "fontSize", 20)
	usableW := max(1, b.w*72-margin*2)
	usableH := max(1, b.h*72-margin*2)
	perLine := max(1, math.Floor(usableW/(fontSize*0.52)))
	lines := 0.0
	for _, line := range splitLines(text) {
		lines += max(1, math.Ceil(float64(utf16Len(line))/perLine))
	}
	return lines*(fontSize*1.2) > usableH*1.08
}

func validateSlide(s, spec *jsonx.Object, issues []*jsonx.Object, roles func(string) ([]string, bool)) ([]*jsonx.Object, bool) {
	sid := str(s, "id")
	layout := str(spec, "layout")
	if layout == "" {
		layout = "wide"
	}
	size := slideSize[layout]
	role := str(s, "role")
	if role == "" {
		role = "supporting"
	}
	key := str(s, "layoutKey")
	if rs, found := roles(key); found {
		match := false
		for _, r := range rs {
			match = match || r == role
		}
		if !match {
			issues = append(issues, issue("warning", "layout_role_mismatch",
				"Layout "+key+" is intended for "+strings.Join(rs, ", ")+" slides, not "+role, sid, ""))
		}
	}
	if g, ok := jsonx.AsObject(s.Val("backgroundGradient")); ok {
		st, _ := arr(g, "stops")
		stops := objs(st)
		for i := 1; i < len(stops); i++ {
			if num(stops[i], "position", 0) <= num(stops[i-1], "position", 0) {
				issues = append(issues, issue("error", "gradient_stop_order", "Gradient stops on slide "+sid+" must be strictly increasing", sid, ""))
				break
			}
		}
	}
	el, _ := arr(s, "elements")
	elements := objs(el)
	animations := 0
	for _, e := range elements {
		a, _ := arr(e, "animations")
		animations += len(a)
	}
	if animations > 4 {
		issues = append(issues, issue("error", "too_many_animations",
			"Slide "+sid+" has "+fmtNum(float64(animations))+" animations; the production limit is 4", sid, ""))
	}
	design, _ := jsonx.AsObject(spec.Val("design"))
	ids := map[string]bool{}
	for _, e := range elements {
		eid, typ := str(e, "id"), str(e, "type")
		if ids[eid] {
			issues = append(issues, issue("error", "duplicate_element_id", "Duplicate element id: "+eid, sid, eid))
		}
		ids[eid] = true
		if a, _ := arr(e, "animations"); typ == "code" && len(a) > 0 {
			issues = append(issues, issue("error", "unsupported_animation_target",
				"Code element "+eid+" expands into multiple PowerPoint objects and cannot be animated as one object", sid, eid))
		}
		b := boxOf(e)
		if b.x+b.w > size[0]+0.001 || b.y+b.h > size[1]+0.001 {
			issues = append(issues, issue("error", "off_canvas", "Element "+eid+" extends outside the "+layout+" slide canvas", sid, eid))
		}
		switch typ {
		case "text":
			empty := jsonx.TrimJS(str(e, "text")) == ""
			if runs, ok := arr(e, "runs"); ok && empty {
				for _, r := range objs(runs) {
					if jsonx.TrimJS(str(r, "text")) != "" {
						empty = false
						break
					}
				}
			}
			if empty {
				issues = append(issues, issue("warning", "empty_text", "Element "+eid+" contains no text", sid, eid))
			}
			// element.id.toLowerCase(): only ASCII letters lowercase into
			// "title", except İ (→ "i̇"), which Go's ToLower maps to "i".
			if strings.ContainsRune(eid, '\u0130') {
				return nil, false
			}
			minimum := num(design, "minimumBodyFontSize", 17)
			if strings.Contains(asciiLower(eid), "title") {
				minimum = num(design, "minimumTitleFontSize", 32)
			}
			if fs := num(e, "fontSize", 20); fs < minimum {
				issues = append(issues, issue("warning", "font_too_small",
					"Element "+eid+" uses "+fmtNum(fs)+"pt; the design contract requires at least "+fmtNum(minimum)+"pt", sid, eid))
			}
			if approximateTextOverflow(e) {
				issues = append(issues, issue("warning", "possible_text_overflow",
					"Element "+eid+" may overflow its text box; shorten the copy or enlarge the box", sid, eid))
			}
		case "svg":
			svg := str(e, "svg")
			// JS's /i (no u flag) folds no non-ASCII letter into ASCII; Go's
			// (?i) folds ſ into s and the Kelvin sign into k.
			if strings.ContainsAny(svg, "\u017f\u212a") {
				return nil, false
			}
			for _, re := range unsafeSVG {
				if re.MatchString(svg) {
					issues = append(issues, issue("error", "unsafe_svg", "SVG "+eid+" contains active content", sid, eid))
					break
				}
			}
		case "chart":
			cats, _ := arr(e, "categories")
			se, _ := arr(e, "series")
			for _, sr := range objs(se) {
				vals, _ := arr(sr, "values")
				name := str(sr, "name")
				if len(vals) != len(cats) {
					issues = append(issues, issue("error", "chart_length_mismatch",
						"Chart series "+name+" has "+fmtNum(float64(len(vals)))+" values for "+fmtNum(float64(len(cats)))+" categories", sid, eid))
				}
				if pc, ok := arr(sr, "pointColors"); ok && len(pc) != len(vals) {
					issues = append(issues, issue("error", "chart_point_color_length_mismatch",
						"Chart series "+name+" has "+fmtNum(float64(len(pc)))+" point colors for "+fmtNum(float64(len(vals)))+" values", sid, eid))
				}
			}
		case "table":
			rows, _ := arr(e, "rows")
			cols := 0
			if len(rows) > 0 {
				r0, _ := rows[0].([]any)
				cols = len(r0)
			}
			ragged := cols == 0
			for _, r := range rows {
				ra, _ := r.([]any)
				ragged = ragged || len(ra) != cols
			}
			if ragged {
				issues = append(issues, issue("error", "ragged_table", "Table "+eid+" must have the same number of cells in every row", sid, eid))
			}
			if cw, ok := arr(e, "columnWidths"); ok && len(cw) != cols {
				issues = append(issues, issue("error", "table_width_mismatch",
					"Table "+eid+" has "+fmtNum(float64(cols))+" columns but "+fmtNum(float64(len(cw)))+" column widths", sid, eid))
			}
			if rh, ok := arr(e, "rowHeights"); ok && len(rh) != len(rows) {
				issues = append(issues, issue("error", "table_height_mismatch",
					"Table "+eid+" has "+fmtNum(float64(len(rows)))+" rows but "+fmtNum(float64(len(rh)))+" row heights", sid, eid))
			}
			hl, _ := arr(e, "highlightRows")
			for _, h := range hl {
				if x, _ := h.(float64); x >= float64(len(rows)) {
					issues = append(issues, issue("error", "table_highlight_out_of_range", "Table "+eid+" highlights a row that does not exist", sid, eid))
					break
				}
			}
		}
	}
	var cands []*jsonx.Object
	for _, e := range elements {
		if str(e, "type") != "shape" && e.Val("allowOverlap") != true {
			cands = append(cands, e)
		}
	}
	for i := range cands {
		for j := i + 1; j < len(cands); j++ {
			a, b := boxOf(cands[i]), boxOf(cands[j])
			if overlaps(a, b) && overlapAreaRatio(a, b) > 0.08 {
				issues = append(issues, issue("warning", "element_overlap",
					"Elements "+str(cands[i], "id")+" and "+str(cands[j], "id")+" overlap", sid, ""))
			}
		}
	}
	return issues, true
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
