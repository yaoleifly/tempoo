package presentations

// schema.go is electron/presentations/schema.ts (zod 4.3) as a yes/no
// check: valid reports whether presentationSchema.parse accepts a parsed
// presentation.json. Go only answers from states it accepts and defers
// the whole request to Node otherwise, so the check may be stricter than
// zod (it rejects unsafe integers and non-finite numbers zod would also
// reject, and every malformed value) but must never accept what zod
// rejects. Unknown keys are stripped by zod and ignored here.

import (
	"math"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const maxSafeInt = 1<<53 - 1

var inf = math.Inf(1)

// fv checks one object's fields; ok drops to false on the first failure.
type fv struct {
	o  *jsonx.Object
	ok bool
}

func newFV(v any) *fv {
	o, ok := jsonx.AsObject(v)
	return &fv{o: o, ok: ok}
}

func (f *fv) get(k string, req bool) (any, bool) {
	if !f.ok {
		return nil, false
	}
	v, has := f.o.Get(k)
	if !has && req {
		f.ok = false
	}
	return v, has
}

func (f *fv) check(k string, req bool, test func(any) bool) {
	if v, has := f.get(k, req); has && !test(v) {
		f.ok = false
	}
}

func strOK(v any, min, max int) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	n := utf16Len(s)
	return n >= min && (max < 0 || n <= max)
}

// numOK is z.number() (finite) with .min/.max (inclusive), .positive
// (lo exclusive) and .int() (a safe integer).
func numOK(v any, lo, hi float64, loEx, integer bool) bool {
	x, ok := v.(float64)
	if !ok || math.IsNaN(x) || math.IsInf(x, 0) {
		return false
	}
	if integer && (math.Trunc(x) != x || math.Abs(x) > maxSafeInt) {
		return false
	}
	if loEx {
		if !(x > lo) {
			return false
		}
	} else if x < lo {
		return false
	}
	return x <= hi
}

func hexN(s string, min, max int) bool {
	if len(s) < min || len(s) > max {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func hexOK(v any) bool {
	s, ok := v.(string)
	return ok && hexN(s, 6, 6)
}

func boolOK(v any) bool { _, ok := v.(bool); return ok }

func (f *fv) str(k string, req bool, min, max int) {
	f.check(k, req, func(v any) bool { return strOK(v, min, max) })
}

func (f *fv) num(k string, req bool, lo, hi float64) {
	f.check(k, req, func(v any) bool { return numOK(v, lo, hi, false, false) })
}

func (f *fv) integer(k string, req bool, lo, hi float64) {
	f.check(k, req, func(v any) bool { return numOK(v, lo, hi, false, true) })
}

func (f *fv) positive(k string, req bool) {
	f.check(k, req, func(v any) bool { return numOK(v, 0, inf, true, false) })
}

func (f *fv) hex(k string, req bool) { f.check(k, req, hexOK) }

func (f *fv) boolean(k string, req bool) { f.check(k, req, boolOK) }

func (f *fv) enum(k string, req bool, vals ...string) {
	f.check(k, req, func(v any) bool {
		s, ok := v.(string)
		if !ok {
			return false
		}
		for _, x := range vals {
			if s == x {
				return true
			}
		}
		return false
	})
}

// array is z.array(item).min(min).max(max); max < 0 is no maximum.
func (f *fv) array(k string, req bool, min, max int, item func(any) bool) {
	f.check(k, req, func(v any) bool { return arrOK(v, min, max, item) })
}

func arrOK(v any, min, max int, item func(any) bool) bool {
	a, ok := v.([]any)
	if !ok || len(a) < min || (max >= 0 && len(a) > max) {
		return false
	}
	for _, x := range a {
		if !item(x) {
			return false
		}
	}
	return true
}

func (f *fv) object(k string, req bool, test func(any) bool) { f.check(k, req, test) }

func position(f *fv) {
	f.num("x", true, 0, inf)
	f.num("y", true, 0, inf)
	f.positive("w", true)
	f.positive("h", true)
}

func animationOK(v any) bool {
	f := newFV(v)
	f.enum("effect", true, "appear", "fade", "dissolve", "wipe", "wedge", "wheel", "circle", "strips", "blinds", "checkerboard", "barnDoor", "randomBars")
	f.enum("phase", false, "entrance", "exit")
	f.enum("start", false, "click", "withPrevious", "afterPrevious")
	f.integer("durationMs", false, 100, 10_000)
	f.integer("delayMs", false, 0, 10_000)
	f.enum("direction", false, "left", "right", "up", "down", "horizontal", "vertical", "in", "out")
	f.check("spokes", false, func(v any) bool { x, ok := v.(float64); return ok && (x == 1 || x == 2) })
	return f.ok
}

func base(f *fv) {
	position(f)
	f.str("id", true, 1, 120)
	f.integer("zIndex", false, 0, 10_000)
	f.boolean("allowOverlap", false)
	f.array("animations", false, 0, 2, animationOK)
}

// hyperlinkOK is the object plus its refine: exactly one of url or slide
// (url has min(1) and slide is positive, so present means truthy).
func hyperlinkOK(v any) bool {
	f := newFV(v)
	f.str("url", false, 1, 2_048)
	f.check("slide", false, func(v any) bool { return numOK(v, 0, inf, true, true) })
	f.str("tooltip", false, 0, 300)
	if !f.ok {
		return false
	}
	return f.o.Has("url") != f.o.Has("slide")
}

func bulletOK(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	f := newFV(v)
	f.enum("type", false, "bullet", "number")
	f.check("characterCode", false, func(v any) bool { s, ok := v.(string); return ok && hexN(s, 4, 6) })
	f.num("indent", false, 0, 180)
	f.integer("numberStartAt", false, 1, 32_767)
	return f.ok
}

func runOK(v any) bool {
	f := newFV(v)
	f.str("text", true, 0, -1)
	f.str("fontFace", false, 1, 120)
	f.num("fontSize", false, 8, 240)
	f.hex("color", false)
	for _, k := range []string{"bold", "italic", "underline", "strike", "superscript", "subscript", "breakLine", "softBreakBefore"} {
		f.boolean(k, false)
	}
	f.check("bullet", false, bulletOK)
	f.integer("indentLevel", false, 0, 8)
	f.object("hyperlink", false, hyperlinkOK)
	return f.ok
}

var iconName = lazyre.New(`^[a-z0-9-]+$`)

func altText(f *fv) { f.str("altText", true, 1, 500) }

func elementOK(v any) bool {
	f := newFV(v)
	if !f.ok {
		return false
	}
	t, _ := f.o.Val("type").(string)
	switch t {
	case "text":
		f.str("text", false, 0, -1)
		f.array("runs", false, 1, 200, runOK)
		f.str("fontFace", false, 1, 120)
		f.num("fontSize", false, 8, 240)
		f.hex("color", false)
		f.boolean("bold", false)
		f.boolean("italic", false)
		f.boolean("breakLine", false)
		f.enum("align", false, "left", "center", "right")
		f.enum("valign", false, "top", "middle", "bottom")
		f.num("margin", false, 0, 48)
		f.enum("fit", false, "shrink", "resize")
		f.num("transparency", false, 0, 100)
		f.num("lineSpacing", false, 8, 240)
		f.num("paragraphSpacingBefore", false, 0, 240)
		f.num("paragraphSpacingAfter", false, 0, 240)
		f.check("bullet", false, bulletOK)
		f.integer("indentLevel", false, 0, 8)
		f.object("hyperlink", false, hyperlinkOK)
	case "image":
		f.str("path", true, 1, -1)
		altText(f)
		f.enum("fit", false, "cover", "contain", "stretch")
		f.num("transparency", false, 0, 100)
		f.boolean("rounding", false)
	case "shape":
		f.enum("shape", true, "rect", "roundRect", "ellipse", "line", "chevron", "diamond", "triangle", "hexagon", "arc", "cloud", "gear6")
		f.hex("fill", false)
		f.num("fillTransparency", false, 0, 100)
		f.hex("line", false)
		f.num("lineWidth", false, 0, 24)
		f.enum("dash", false, "solid", "dash", "dashDot", "lgDash", "sysDot")
		f.enum("beginArrow", false, "none", "arrow", "diamond", "oval", "stealth", "triangle")
		f.enum("endArrow", false, "none", "arrow", "diamond", "oval", "stealth", "triangle")
		f.num("rotation", false, -360, 360)
		f.object("hyperlink", false, hyperlinkOK)
	case "svg":
		f.str("svg", true, 1, 1_000_000)
		altText(f)
		f.enum("fit", false, "contain", "stretch")
		f.object("hyperlink", false, hyperlinkOK)
	case "diagram":
		f.str("source", true, 1, 50_000)
		altText(f)
		for _, k := range []string{"background", "foreground", "line", "accent", "surface", "border"} {
			f.hex(k, false)
		}
		f.num("padding", false, 0, 120)
		f.boolean("transparent", false)
	case "icon":
		f.check("name", true, func(v any) bool { s, ok := v.(string); return ok && utf16Len(s) <= 120 && iconName.MatchString(s) })
		altText(f)
		f.hex("color", false)
		f.num("strokeWidth", false, 0.5, 8)
		f.object("hyperlink", false, hyperlinkOK)
	case "math":
		f.str("latex", true, 1, 10_000)
		altText(f)
		f.hex("color", false)
		f.boolean("display", false)
	case "qr":
		f.str("data", true, 1, 4_096)
		altText(f)
		f.hex("dark", false)
		f.hex("light", false)
		f.enum("errorCorrection", false, "low", "medium", "quartile", "high")
		f.integer("margin", false, 0, 8)
	case "code":
		f.str("code", true, 1, 20_000)
		f.str("language", false, 0, 50)
		f.str("fontFace", false, 1, 120)
		f.num("fontSize", false, 8, 36)
		f.hex("color", false)
		f.hex("background", false)
		f.hex("accent", false)
		f.num("padding", false, 0, 48)
		f.boolean("showLanguage", false)
	case "chart":
		f.enum("chartType", true, "bar", "column", "line", "area", "radar", "pie", "doughnut")
		f.array("categories", true, 1, 100, func(v any) bool { return strOK(v, 0, -1) })
		f.array("series", true, 1, 20, seriesOK)
		for _, k := range []string{"showLegend", "showTitle", "showValue", "showLabel", "showSeriesName", "showPercent", "showGridLines", "smoothLine"} {
			f.boolean(k, false)
		}
		f.str("title", false, 0, -1)
		f.enum("grouping", false, "clustered", "stacked", "percentStacked")
		f.enum("legendPosition", false, "bottom", "left", "right", "top", "topRight")
		f.enum("dataLabelPosition", false, "bottom", "bestFit", "center", "left", "right", "top", "insideEnd", "outsideEnd")
		f.str("categoryAxisTitle", false, 0, 200)
		f.str("valueAxisTitle", false, 0, 200)
		f.num("valueAxisMin", false, -inf, inf)
		f.num("valueAxisMax", false, -inf, inf)
		f.str("valueFormatCode", false, 0, 50)
		f.hex("gridLineColor", false)
		f.num("lineSize", false, 0.25, 12)
		f.enum("marker", false, "circle", "dash", "diamond", "dot", "none", "square", "triangle")
		f.num("doughnutHoleSize", false, 10, 90)
	case "table":
		f.array("rows", true, 1, 200, func(v any) bool {
			return arrOK(v, 0, -1, func(c any) bool { return strOK(c, 0, -1) })
		})
		f.integer("headerRows", false, 0, 10)
		f.num("fontSize", false, 8, 48)
		for _, k := range []string{"color", "headerFill", "headerColor", "borderColor", "bodyFill", "alternateRowFill", "highlightFill"} {
			f.hex(k, false)
		}
		f.num("borderWidth", false, 0, 6)
		f.array("highlightRows", false, 0, 30, func(v any) bool { return numOK(v, 0, inf, false, true) })
		f.boolean("firstColumnBold", false)
		f.enum("align", false, "left", "center", "right")
		f.enum("valign", false, "top", "middle", "bottom")
		f.num("cellMargin", false, 0, 22)
		positives := func(v any) bool { return numOK(v, 0, inf, true, false) }
		f.array("columnWidths", false, 0, -1, positives)
		f.array("rowHeights", false, 0, -1, positives)
	default:
		return false
	}
	base(f)
	return f.ok
}

func seriesOK(v any) bool {
	f := newFV(v)
	f.str("name", true, 1, -1)
	f.array("values", true, 1, 100, func(v any) bool { return numOK(v, -inf, inf, false, false) })
	f.hex("color", false)
	f.array("pointColors", false, 1, 100, func(v any) bool { return v == nil || hexOK(v) })
	return f.ok
}

func stopOK(v any) bool {
	f := newFV(v)
	f.num("position", true, 0, 1)
	f.hex("color", true)
	f.num("transparency", false, 0, 100)
	return f.ok
}

func slideOK(v any) bool {
	f := newFV(v)
	f.str("id", true, 1, 120)
	f.enum("role", false, "hero", "supporting", "data", "transition", "summary")
	f.str("layoutKey", true, 1, 120)
	f.hex("background", false)
	f.object("backgroundGradient", false, func(v any) bool {
		g := newFV(v)
		g.num("angle", false, 0, 359)
		g.array("stops", true, 2, 8, stopOK)
		return g.ok
	})
	f.object("transition", false, func(v any) bool {
		g := newFV(v)
		g.enum("type", true, "cut", "fade", "push", "wipe", "split", "randomBars")
		g.enum("speed", false, "slow", "medium", "fast")
		g.enum("direction", false, "left", "right", "up", "down")
		g.enum("orientation", false, "horizontal", "vertical")
		g.enum("splitDirection", false, "in", "out")
		g.boolean("advanceOnClick", false)
		g.num("advanceAfterSeconds", false, 0.1, 3_600)
		return g.ok
	})
	f.str("speakerNotes", false, 0, -1)
	f.array("elements", true, 1, 200, elementOK)
	return f.ok
}

func themeOK(v any) bool {
	f := newFV(v)
	f.str("name", true, 1, 120)
	f.str("headFontFace", false, 1, 120)
	f.str("bodyFontFace", false, 1, 120)
	for _, k := range []string{"background", "foreground", "accent", "muted"} {
		f.hex(k, false)
	}
	return f.ok
}

func storyOK(v any) bool {
	f := newFV(v)
	f.str("audience", true, 1, -1)
	f.str("purpose", true, 1, -1)
	f.str("coreMessage", true, 1, -1)
	f.array("narrative", true, 1, -1, func(v any) bool { return strOK(v, 1, -1) })
	return f.ok
}

func designOK(v any) bool {
	f := newFV(v)
	f.str("visualDirection", true, 1, -1)
	f.str("imageDirection", true, 1, -1)
	f.enum("density", false, "airy", "balanced", "dense")
	f.num("minimumBodyFontSize", false, 12, 32)
	f.num("minimumTitleFontSize", false, 24, 64)
	return f.ok
}

// isoDatetime is the subset of z.string().datetime() (zod 4: a calendar
// date, T, HH:MM with optional :SS and fraction, then Z) Go accepts: full
// seconds and at most 3 fraction digits, where Date.parse is plain.
var isoDatetime = lazyre.New(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,3})?Z$`)

// datetimeMS is Date.parse of a value that passed z.string().datetime().
func datetimeMS(v any) (int64, bool) {
	s, ok := v.(string)
	if !ok || !isoDatetime.MatchString(s) {
		return 0, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0, false
	}
	return t.UnixMilli(), true
}

// presentationOK is presentationSchema.safeParse(v).success, narrowed as
// the file comment says.
func presentationOK(v any) bool {
	f := newFV(v)
	f.check("version", true, func(v any) bool { x, ok := v.(float64); return ok && x == 1 })
	f.integer("revision", false, 0, inf)
	f.str("id", true, 1, 120)
	f.str("title", true, 1, 300)
	f.str("author", false, 0, 200)
	f.str("company", false, 0, 200)
	f.str("subject", false, 0, 500)
	f.enum("layout", false, "wide", "standard")
	f.str("outputPath", true, 1, -1)
	f.str("assetBasePath", true, 1, -1)
	f.object("theme", true, themeOK)
	f.object("story", true, storyOK)
	f.object("design", true, designOK)
	f.array("slides", true, 0, 200, slideOK)
	for _, k := range []string{"createdAt", "updatedAt"} {
		f.check(k, true, func(v any) bool { _, ok := datetimeMS(v); return ok })
	}
	return f.ok
}
