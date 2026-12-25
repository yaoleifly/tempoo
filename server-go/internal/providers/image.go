package providers

// The image group (server-go/PLAN.md "B32 design" §3–4): GET
// /api/image/models (getImageModels) and POST /api/image/generate
// (generateImageApi). Provider rows, the Gemini listing and the picker
// rules run here; model capabilities, plugin providers and the generation
// itself stay in Node behind the bridge.

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/modelcaps"
	"github.com/yetone/alma/server-go/internal/router"
)

// ImageGroup is the image routes' kill-switch name.
const ImageGroup = "image"

// RegisterImage adds the image group's routes, in Express order.
func (s *Service) RegisterImage(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/image/models", ImageGroup, false, s.ImageModels)
	r.Handle(http.MethodPost, "/api/image/generate", ImageGroup, true, s.ImageGenerate)
}

// ---- picker rules (electron/image-model-selection.ts) ---------------------

// jsSpace is JavaScript's \s outside unicode mode.
const jsSpace = `\t\n\x0B\f\r \x{00A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}`

// legacyImageRe is LEGACY_IMAGE_MODEL_NAME_RE without its imagen
// lookarounds (hasImagen), matched against asciiLower(id): `/i` without
// the u flag folds ASCII letters only, and \b is the ASCII word boundary
// in both engines.
var legacyImageRe = lazyre.New(`gpt-image|chatgpt-image|mai-image|seedream|dall[` + jsSpace + `.-]?e|stable[` + jsSpace + `-]?diffusion|\bsdxl\b|\bflux\b|nano-banana|grok[^\n\r\x{2028}\x{2029}]*imag`)

// asciiLower lowers A–Z only.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func isLowerASCIILetter(c byte) bool { return c >= 'a' && c <= 'z' }

// hasImagen is (?<![a-z])imagen(?![a-z]) on a lowered id.
func hasImagen(l string) bool {
	for off := 0; ; {
		i := strings.Index(l[off:], "imagen")
		if i < 0 {
			return false
		}
		i += off
		end := i + len("imagen")
		if (i == 0 || !isLowerASCIILetter(l[i-1])) && (end == len(l) || !isLowerASCIILetter(l[end])) {
			return true
		}
		off = i + 1
	}
}

// isImageModelForPicker is image-model-selection.ts isImageModelForPicker.
func isImageModelForPicker(id string, caps *jsonx.Object) bool {
	if caps != nil && caps.Val("imageOutput") == true {
		return true
	}
	l := asciiLower(id)
	return legacyImageRe.MatchString(l) || hasImagen(l)
}

// autoImageModelPriority is AUTO_IMAGE_MODEL_PRIORITY.
var autoImageModelPriority = []string{
	"gpt-image-2.5",
	"gpt-image-2",
	"nano-banana-2",
	"nano-banana-pro",
	"nano-banana",
	"gemini-3-pro-image",
	"gemini-2.5-flash-image",
	"gemini-2.0-flash",
}

// pickAutoImageModel is image-model-selection.ts pickAutoImageModel (nil
// for null). value.toLowerCase() lowers non-ASCII characters into ASCII
// only for U+0130 (to "i̇") and U+212A (to "k"): no needle contains a "k",
// and an "i" followed by U+0307 cannot complete one, so lowering ASCII is
// exact.
func pickAutoImageModel(values []string) any {
	for _, preferred := range autoImageModelPriority {
		for _, v := range values {
			if strings.Contains(asciiLower(v), preferred) {
				return v
			}
		}
	}
	if len(values) > 0 {
		return values[0]
	}
	return nil
}

// ---- GET /api/image/models -------------------------------------------------

// errGeminiSkip is a throw inside getImageModels' Gemini try: the catch
// skips the Gemini models.
var errGeminiSkip = errors.New("gemini listing skipped")

// geminiImageIDs is the filter/map/filter over the listing's JSON, with
// the inputs on which that chain throws reported as errGeminiSkip.
func geminiImageIDs(data any, enabled map[string]bool) ([]string, error) {
	if data == nil {
		return nil, errGeminiSkip // null.models
	}
	var models any
	if o, ok := jsonx.AsObject(data); ok {
		models = o.Val("models")
	}
	list, ok := listOrEmpty(models)
	if !ok {
		return nil, errGeminiSkip // a truthy non-array has no filter
	}
	var names []any
	for _, e := range list {
		if e == nil {
			return nil, errGeminiSkip
		}
		m, ok := jsonx.AsObject(e)
		if !ok {
			continue // a primitive or array: no supportedGenerationMethods
		}
		gen := false
		switch sgm := m.Val("supportedGenerationMethods").(type) {
		case nil:
		case []any:
			for _, x := range sgm {
				if x == "generateContent" {
					gen = true
					break
				}
			}
		case string:
			gen = strings.Contains(sgm, "generateContent")
		default:
			return nil, errGeminiSkip // .includes is not a function
		}
		if !gen {
			continue
		}
		var has func(sub string) bool
		switch name := m.Val("name").(type) {
		case string:
			has = func(sub string) bool { return strings.Contains(name, sub) }
		case []any:
			has = func(sub string) bool {
				for _, x := range name {
					if x == sub {
						return true
					}
				}
				return false
			}
		default:
			return nil, errGeminiSkip
		}
		if (has("image") || has("nano-banana") || has("imagen")) && !has("imagen") {
			names = append(names, m.Val("name"))
		}
	}
	var ids []string
	for _, n := range names {
		name, ok := n.(string)
		if !ok {
			return nil, errGeminiSkip // an array has no replace
		}
		id := strings.TrimPrefix(name, "models/")
		if enabled[id] {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// geminiImageModels runs getImageModels' Gemini try. ok=false means the
// request must go to Node: before anything was sent when the URL is one
// this port does not reproduce, after it for an answer it cannot decode
// (Node then lists again).
func (s *Service) geminiImageModels(ctx context.Context, google *jsonx.Object) (ids []string, ok bool) {
	base, _ := google.Val("baseURL").(string)
	if base == "" {
		base = "https://generativelanguage.googleapis.com"
	}
	base = strings.TrimRight(base, "/")
	apiPath := "/v1beta"
	if strings.HasSuffix(base, "/v1beta") {
		apiPath = ""
	}
	key, _ := google.Val("apiKey").(string)
	key = PrimaryAPIKey(key)
	f := &netFetcher{DB: s.DB, Plain: true}
	res, err := f.Fetch(ctx, base+apiPath+"/models?key="+key, nil)
	if err != nil {
		var fe *fetchError
		if errors.As(err, &fe) {
			return nil, true // fetch rejected: caught
		}
		return nil, false
	}
	if !res.ok() {
		return nil, true
	}
	data, parsed := res.json()
	if !parsed {
		return nil, true // resp.json() rejected: caught
	}
	enabled := map[string]bool{}
	if arr, isArr := google.Val("models").([]any); isArr {
		for _, m := range arr {
			if id, isStr := m.(string); isStr {
				enabled[id] = true
			}
		}
	}
	ids, err = geminiImageIDs(data, enabled)
	if err != nil {
		return nil, true
	}
	return ids, true
}

func imageEntry(value, label, provider string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("value", value)
	o.Set("label", label)
	o.Set("provider", provider)
	return o
}

// ImageModels is GET /api/image/models.
func (s *Service) ImageModels(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	if s.Bridge == nil {
		return errDefer
	}
	ctx := r.Context()
	rows, err := allProviders(ctx, db)
	if err != nil {
		return errDefer
	}

	// 1) The Gemini provider: the first google row with a key, not off.
	var google *jsonx.Object
	for _, p := range rows {
		if p.Val("type") == "google" && jsonx.Truthy(p.Val("apiKey")) && p.Val("enabled") != false {
			google = p
			break
		}
	}
	if google != nil {
		if _, ok := google.Val("apiKey").(string); !ok {
			return errDefer
		}
		if b := google.Val("baseURL"); b != nil {
			if _, ok := b.(string); !ok {
				return errDefer
			}
		}
	}

	// 2) Other providers' enabled models, decided once the capabilities
	// are in (Node computes them synchronously, so the order of the
	// lookups and the Gemini request is not observable).
	type cand struct {
		value, label, provider, id string
	}
	var cands []cand
	var ops []modelcaps.Op
	for _, p := range rows {
		pid, _ := p.Val("id").(string)
		if pid == "" {
			if jsonx.Truthy(p.Val("id")) {
				return errDefer
			}
			continue
		}
		if p.Val("type") == "google" || p.Val("enabled") == false {
			continue
		}
		var enabled []any
		if arr, ok := p.Val("models").([]any); ok {
			enabled = arr
		}
		avail, ok := listOrEmpty(p.Val("availableModels"))
		if !ok {
			return errDefer // (truthy non-array).map throws: Node's 500
		}
		byID := map[string]any{}
		for _, m := range avail {
			if m == nil {
				return errDefer // null.id throws
			}
			if id, ok := propOf(m, "id").(string); ok {
				byID[id] = m
			} else if _, isObj := jsonx.AsObject(m); isObj && propOf(m, "id") != nil {
				return errDefer // a non-string key; get() by a string never hits it, but stay out
			}
		}
		if len(enabled) == 0 {
			continue
		}
		typ, ok := p.Val("type").(string)
		if !ok {
			return errDefer
		}
		name, _ := p.Val("name").(string)
		if name == "" {
			if jsonx.Truthy(p.Val("name")) {
				return errDefer
			}
			name = typ
		}
		for _, e := range enabled {
			id, ok := e.(string)
			if !ok {
				return errDefer
			}
			stored := byID[id]
			md, _ := jsonx.AsObject(stored)
			caps := propOf(stored, "capabilities")
			ops = append(ops, modelcaps.Op{Fn: "withOverridesSync", ModelID: id, ProviderType: capabilityType(typ, md), Options: overrideOptions(md, caps, hasStoredCaps(caps))})
			cands = append(cands, cand{value: pid + ":" + id, label: id + " · " + name, provider: name, id: id})
		}
	}
	caps, err := s.caps(ctx, false, ops)
	if err != nil {
		return err
	}
	// 3) Plugin providers (Node's plugin runtime).
	plugins, err := s.Bridge.ImagePluginModels(ctx)
	if err != nil {
		return errDefer
	}

	var gem []string
	if google != nil {
		var ok bool
		if gem, ok = s.geminiImageModels(ctx, google); !ok {
			return errDefer
		}
	}

	models := []any{}
	values := []string{}
	add := func(o *jsonx.Object, v string) {
		models = append(models, o)
		values = append(values, v)
	}
	for _, id := range gem {
		add(imageEntry(id, id, "Gemini"), id)
	}
	for i, c := range cands {
		if isImageModelForPicker(c.id, caps[i]) {
			add(imageEntry(c.value, c.label, c.provider), c.value)
		}
	}
	for _, e := range plugins {
		o, ok := jsonx.AsObject(e)
		if !ok {
			return errDefer
		}
		v, ok := o.Val("value").(string)
		if !ok {
			return errDefer
		}
		add(o, v)
	}
	out := jsonx.NewObject()
	out.Set("models", models)
	out.Set("best", pickAutoImageModel(values))
	out.Set("hasGoogle", len(gem) > 0)
	httpx.JSON(w, r, 200, out)
	return nil
}

// ---- POST /api/image/generate ---------------------------------------------

// parseModelString is electron/model-utils.ts parseModelString.
func parseModelString(m string) (providerID, modelID string, ok bool) {
	if m == "" {
		return "", "", false
	}
	if strings.HasPrefix(m, "plugin:") {
		parts := strings.Split(m, ":")
		if len(parts) >= 4 {
			providerID = strings.Join(parts[:3], ":")
			modelID = strings.Join(parts[3:], ":")
			if providerID != "" && modelID != "" {
				return providerID, modelID, true
			}
		}
		return "", "", false
	}
	i := strings.IndexByte(m, ':')
	if i < 0 || i == 0 || i == len(m)-1 {
		return "", "", false
	}
	return m[:i], m[i+1:], true
}

// ImageGenerate is POST /api/image/generate: validation here, the plugin
// provider lookup and the generation in Node.
func (s *Service) ImageGenerate(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	body, ok := httpx.JSONBody(r, raw, over)
	if !ok || s.Bridge == nil {
		return errDefer
	}
	model, _ := body.Val("model").(string)
	if model == "" {
		httpx.Error(w, r, 400, "model is required")
		return nil
	}
	prompt, _ := body.Val("prompt").(string)
	if prompt == "" {
		httpx.Error(w, r, 400, "prompt is required")
		return nil
	}
	providerID, modelID, ok := parseModelString(model)
	if !ok || !isPluginProvider(providerID) {
		httpx.Error(w, r, 400, "This endpoint serves plugin providers only (model format: plugin:<pluginId>:<providerId>:<modelId>)")
		return nil
	}
	req := jsonx.NewObject()
	req.Set("providerId", providerID)
	req.Set("modelId", modelID)
	req.Set("prompt", prompt)
	if v, has := body.Get("images"); has {
		req.Set("images", v)
	}
	if v, has := body.Get("aspectRatio"); has {
		req.Set("aspectRatio", v)
	}
	// Node does not abort a generation when the client hangs up.
	ans, err := s.Bridge.MediaCall(context.WithoutCancel(r.Context()), "image/generate", req)
	if err != nil {
		return errDefer
	}
	switch {
	case ans.Val("found") == false:
		httpx.Error(w, r, 404, "Provider '"+providerID+"' not found")
	case ans.Has("error"):
		msg, _ := ans.Val("error").(string)
		httpx.Error(w, r, 500, msg)
	default:
		res, ok := jsonx.AsObject(ans.Val("result"))
		if !ok {
			return errDefer
		}
		httpx.JSON(w, r, 200, res)
	}
	return nil
}
