package plugins

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// verdict is what PluginManifestSchema.safeParse (electron/plugins/types.ts,
// zod 4) would say: valid, invalid, or unsure — an input whose outcome this
// port does not vouch for (a url new URL alone decides, a "__proto__"
// record key). Invalid dominates unsure: one failing field fails the parse.
type verdict int

const (
	valid verdict = iota
	unsure
	invalid
)

func worse(a, b verdict) verdict {
	if b > a {
		return b
	}
	return a
}

type schema func(v any) (any, verdict)

type field struct {
	name string
	s    schema
	opt  bool
}

func req(name string, s schema) field { return field{name: name, s: s} }
func opt(name string, s schema) field { return field{name: name, s: s, opt: true} }

func zString(v any) (any, verdict) {
	if s, ok := v.(string); ok {
		return s, valid
	}
	return nil, invalid
}

func zNonEmpty(v any) (any, verdict) {
	if s, ok := v.(string); ok && s != "" {
		return s, valid
	}
	return nil, invalid
}

// zEmail is z.string().email(): zod 4's email regex, its two lookaheads
// (no leading ".", no "..") spelled out; the value is kept as given.
func zEmail(v any) (any, verdict) {
	s, ok := v.(string)
	if !ok || strings.HasPrefix(s, ".") || strings.Contains(s, "..") || !emailBody.MatchString(s) {
		return nil, invalid
	}
	return s, valid
}

var emailBody = lazyre.New(`^([A-Za-z0-9_'+\-.]*)[A-Za-z0-9_+-]@([A-Za-z0-9][A-Za-z0-9-]*\.)+[A-Za-z]{2,}$`)

// zURL is z.string().url(): new URL(value.trim()) parses, and the value is
// the trimmed string. Go vouches for a plain http(s) URL only (a dotted
// name ending in a letter label, a port new URL keeps, printable ASCII
// after it); any other string is unsure, as WHATWG's parser decides it.
func zURL(v any) (any, verdict) {
	s, ok := v.(string)
	if !ok {
		return nil, invalid
	}
	t := jsonx.TrimJS(s)
	m := plainURL.FindStringSubmatch(t)
	if m == nil || punycode.MatchString(t) { // UTS46 may reject an xn-- label
		return nil, unsure
	}
	if m[1] != "" {
		if p, err := strconv.Atoi(m[1]); err != nil || p > 65535 {
			return nil, unsure
		}
	}
	return t, valid
}

var punycode = lazyre.New(`(?i)^https?://([^/?#]*\.)?xn--`)

var plainURL = lazyre.New(`^(?i:https?)://(?:[A-Za-z0-9-]+\.)*[A-Za-z][A-Za-z0-9-]*(?::([0-9]{1,5}))?(?:[/?#][\x21-\x7e]*)?$`)

// zNumber is z.number(): finite numbers only.
func zNumber(v any) (any, verdict) {
	if f, ok := v.(float64); ok && !math.IsInf(f, 0) && !math.IsNaN(f) {
		return f, valid
	}
	return nil, invalid
}

func zUnknown(v any) (any, verdict) { return v, valid }

func zEnum(opts ...string) schema {
	return func(v any) (any, verdict) {
		s, ok := v.(string)
		if !ok {
			return nil, invalid
		}
		for _, o := range opts {
			if s == o {
				return s, valid
			}
		}
		return nil, invalid
	}
}

func zArray(el schema) schema {
	return func(v any) (any, verdict) {
		a, ok := v.([]any)
		if !ok {
			return nil, invalid
		}
		out := make([]any, 0, len(a))
		w := valid
		for _, x := range a {
			r, vd := el(x)
			w = worse(w, vd)
			out = append(out, r)
		}
		if w != valid {
			return nil, w
		}
		return out, valid
	}
}

// zObject strips unknown keys; the output's keys follow the shape's order.
func zObject(fields ...field) schema {
	return func(v any) (any, verdict) {
		o, ok := jsonx.AsObject(v)
		if !ok {
			return nil, invalid
		}
		out := jsonx.NewObject()
		w := valid
		for _, f := range fields {
			x, has := o.Get(f.name)
			if !has {
				if !f.opt {
					w = worse(w, invalid)
				}
				continue
			}
			r, vd := f.s(x)
			if vd != valid {
				w = worse(w, vd)
				continue
			}
			out.Set(f.name, r)
		}
		if w != valid {
			return nil, w
		}
		return out, valid
	}
}

// zRecord is z.record(z.string(), val): keys in the input's own order. A
// "__proto__" key would set the output's prototype in zod: unsure.
func zRecord(val schema) schema {
	return func(v any) (any, verdict) {
		o, ok := jsonx.AsObject(v)
		if !ok {
			return nil, invalid
		}
		out := jsonx.NewObject()
		w := valid
		for _, k := range o.Keys() {
			if k == "__proto__" {
				w = worse(w, unsure)
				continue
			}
			r, vd := val(o.Val(k))
			if vd != valid {
				w = worse(w, vd)
				continue
			}
			out.Set(k, r)
		}
		if w != valid {
			return nil, w
		}
		return out, valid
	}
}

// zUnion tries each member in order; the first valid one wins. With none
// valid, an unsure member makes the whole unsure.
func zUnion(members ...schema) schema {
	return func(v any) (any, verdict) {
		w := invalid
		for _, m := range members {
			r, vd := m(v)
			if vd == valid {
				return r, valid
			}
			if vd == unsure {
				w = unsure
			}
		}
		return nil, w
	}
}

var idChars = lazyre.New(`^[@A-Za-z0-9\-_./]+$`)

func zPluginID(v any) (any, verdict) {
	s, ok := v.(string)
	// The id names the plugin's folder: "." and ".." are none.
	if !ok || !idChars.MatchString(s) || strings.Trim(s, ".") == "" {
		return nil, invalid
	}
	return s, valid
}

var semverPrefix = lazyre.New(`^[0-9]+\.[0-9]+\.[0-9]+`)

func zVersion(v any) (any, verdict) {
	s, ok := v.(string)
	if !ok || !semverPrefix.MatchString(s) {
		return nil, invalid
	}
	return s, valid
}

var pluginTypes = []string{"tool", "ui", "theme", "provider", "transform", "integration", "composite"}

var str = zString

var manifestSchema = zObject(manifestFields...)

// manifestFields are the manifest's top-level fields (manifestSchema).
var manifestFields = func() []field {
	author := zUnion(zString, zObject(req("name", str), opt("email", zEmail), opt("url", zURL)))
	contributes := zObject(
		opt("tools", zArray(zObject(req("id", str), req("name", str), req("description", str)))),
		opt("components", zObject(
			opt("sidebar", zArray(zObject(req("id", str), req("title", str), req("icon", str), opt("order", zNumber), req("component", str)))),
			opt("settingsPanels", zArray(zObject(req("id", str), req("title", str), opt("icon", str), opt("order", zNumber), req("component", str)))),
			opt("toolbar", zArray(zObject(req("id", str), req("icon", str), req("tooltip", str), req("command", str), opt("when", str)))),
			opt("contextMenus", zArray(zObject(req("id", str), req("title", str), req("command", str), opt("icon", str), opt("when", str), opt("group", str)))),
			opt("artifactRenderers", zArray(zObject(req("id", str), req("mimeTypes", zArray(str)), opt("fileExtensions", zArray(str)), req("component", str), req("displayName", str)))),
			opt("statusBar", zArray(zObject(req("id", str), req("alignment", zEnum("left", "right")), opt("priority", zNumber), opt("command", str)))),
		)),
		opt("themes", zArray(zObject(req("id", str), req("label", str), req("type", zEnum("dark", "light")), req("colors", zRecord(str))))),
		opt("providers", zArray(zObject(req("id", str), req("name", str), opt("icon", str), opt("authType", zEnum("api-key", "oauth", "none"))))),
		opt("keybindings", zArray(zObject(req("command", str), req("key", str), opt("when", str)))),
		opt("commands", zArray(zObject(req("id", str), req("title", str), opt("icon", str), opt("category", str)))),
		opt("configuration", zObject(req("title", str), req("properties", zRecord(zObject(
			req("type", zEnum("string", "number", "boolean", "array", "object")),
			opt("default", zUnknown),
			opt("description", str),
			opt("enum", zArray(str)),
			opt("minimum", zNumber),
			opt("maximum", zNumber),
		))))),
		opt("locales", zArray(str)),
	)
	return []field{
		req("id", zPluginID),
		req("name", zNonEmpty),
		req("version", zVersion),
		req("description", str),
		req("author", author),
		req("main", str),
		opt("icon", str),
		opt("homepage", zURL),
		opt("repository", str),
		opt("license", str),
		opt("keywords", zArray(str)),
		req("engines", zObject(req("alma", str), opt("node", str))),
		req("type", zUnion(zEnum(pluginTypes...), zArray(zEnum(pluginTypes...)))),
		opt("permissions", zArray(str)),
		opt("contributes", contributes),
		opt("dependencies", zRecord(str)),
		opt("activationEvents", zArray(str)),
	}
}()

var loneSurrogateEscape = lazyre.New(`\\u[dD][89a-fA-F]`)

// parseManifest is pluginManager.parseManifest on a manifest.json's bytes
// (fs.readFileSync utf-8, JSON.parse, safeParse): the stripped manifest, or
// invalid (Node's null), or unsure. Non-UTF-8 bytes (TextDecoder's
// replacement) and surrogate escapes (JSON.stringify writes a lone one
// back escaped, Go's decoder replaces it) are unsure.
func parseManifest(data []byte) (*jsonx.Object, verdict) {
	if !utf8.Valid(data) || loneSurrogateEscape.Match(data) {
		return nil, unsure
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return nil, invalid
	}
	out, vd := manifestSchema(v)
	if vd != valid {
		return nil, vd
	}
	m, _ := jsonx.AsObject(out)
	return m, valid
}

// manifestUnsureWhy names, for the Node wake reason (G349), why
// parseManifest is unsure of data: a fixed phrase, or the top-level field
// it cannot vouch for (a schema's own name, never the manifest's value).
func manifestUnsureWhy(data []byte) string {
	if !utf8.Valid(data) {
		return "manifest not UTF-8"
	}
	if loneSurrogateEscape.Match(data) {
		return "manifest surrogate escape"
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return "manifest unsure"
	}
	if o, ok := jsonx.AsObject(v); ok {
		for _, f := range manifestFields {
			if x, has := o.Get(f.name); has {
				if _, vd := f.s(x); vd == unsure {
					return "manifest unsure: " + f.name
				}
			}
		}
	}
	return "manifest unsure"
}

// authorName is `typeof author === 'string' ? author : author.name`.
func authorName(m *jsonx.Object) string {
	switch a := m.Val("author").(type) {
	case string:
		return a
	case *jsonx.Object:
		s, _ := a.Val("name").(string)
		return s
	}
	return ""
}
