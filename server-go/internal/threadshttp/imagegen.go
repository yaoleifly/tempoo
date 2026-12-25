package threadshttp

// go-bridge(imagegen): the provider call of a chat turn's image generation
// (server.ts handleImageGenerationRequest) and the generated image's
// gallery_cache file run here, for the branches Go sends exactly as Node:
//
//   - volcengine: POST {baseURL || ark}/images/generations, JSON
//     {model, prompt, image | image_urls};
//   - openrouter: POST {baseURL}/images (buildOpenRouterImageRequest, the
//     provider's custom headers, 3 min header timer, no retry);
//   - gpt-image / chatgpt-image: POST {baseURL}/images/generations (JSON)
//     or, with reference images, /images/edits as undici serializes the
//     FormData (3 min header timer, no retry).
//
// Node keeps the prompt and reference extraction, image_generating, the
// message row and its broadcasts, the cleanup, and these branches: async
// polling (async-image-generation.ts), plugin providers (the registry's
// SDK fetch) and the AI SDK's openai-compatible generateImage.
//
// Node POSTs {branch, modelId, prompt, referenceImages, rawAspect, imgSize,
// baseURL, apiKey (String()), customHeaders} to ImageGenPath and gets:
//
//   - {fallback: reason}: nothing was sent; Node runs its own branch;
//   - {done: true, cacheUrl, mediaType}: the image is in gallery_cache
//     (persistInlineDataUrlToCache's file, for an image/* data URL);
//   - {done: true, dataUrl}: the image, for Node to persist as it would;
//   - {error: message}: the branch's thrown Error's message;
//   - {json: base64}: an OK response whose body Go does not read the way
//     V8 would (a parse error, an odd shape, a lone surrogate escape, a
//     download URL Go would not fetch as undici): Node reads these bytes as
//     the response and runs its own code from response.json() on.
//
// ALMA_NODE_IMAGE_GEN=1 keeps all of it in Node.

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
)

const (
	// ImageGenPath is where Node hands an image generation's provider call over.
	ImageGenPath = "/__alma_go/image-gen/run"
	// ImageGenEnv tells the Node child Go runs it.
	ImageGenEnv = "ALMA_GO_IMAGE_GEN_URL"
	// GroupImageGen is the bridge's kill-switch name.
	GroupImageGen = "image-gen"
)

// ImageGenEnabled is false under ALMA_NODE_IMAGE_GEN=1.
func ImageGenEnabled() bool { return os.Getenv("ALMA_NODE_IMAGE_GEN") != "1" }

// The image calls' networkFetch overrides (almaTimeoutMs: 3 * 60_000,
// almaRetryAttempts: 0); volcengine's call and the downloads have none.
var (
	imageTimeoutMs = float64(180_000)
	imageRetries   = 0
)

// loneEscape is a \uD800–\uDFFF escape: V8 keeps a lone surrogate where
// Go's decoder writes U+FFFD, so such input stays with Node (conservative:
// a pair or an escaped backslash counts too).
var loneEscape = lazyre.New(`\\u[dD][89abcdefABCDEF]`)

// persistableMime is a media type Go writes to gallery_cache itself:
// isPersistableInlineFilePart is true for it (image/*, never text-like)
// and persistBufferToCache's extension needs no case folding.
var persistableMime = lazyre.New(`^image/[a-z0-9.-]+$`)

func (s *Service) imageAnswer(w http.ResponseWriter, r *http.Request, kv ...any) {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	httpx.JSON(w, r, 200, o)
}

// ServeImageGen answers Node's handleImageGenerationRequest.
func (s *Service) ServeImageGen(w http.ResponseWriter, r *http.Request) {
	fallback := func(why string) { s.imageAnswer(w, r, "fallback", why) }
	raw, err := io.ReadAll(io.LimitReader(r.Body, 512<<20))
	if err != nil {
		fallback("read")
		return
	}
	if loneEscape.Match(raw) {
		fallback("surrogate")
		return
	}
	v, err := jsonx.Parse(raw)
	in, ok := jsonx.AsObject(v)
	if err != nil || !ok || s.ImageNet == nil {
		fallback("off")
		return
	}
	branch, _ := in.Val("branch").(string)
	modelID, ok1 := in.Val("modelId").(string)
	prompt, ok2 := in.Val("prompt").(string)
	apiKey, ok3 := in.Val("apiKey").(string)
	apiKey = providers.PrimaryAPIKey(apiKey)
	imgSize, ok4 := in.Val("imgSize").(string)
	refsAny, ok5 := in.Val("referenceImages").([]any)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
		fallback("body")
		return
	}
	refs := make([]string, len(refsAny))
	for i, x := range refsAny {
		str, ok := x.(string)
		if !ok {
			fallback("body")
			return
		}
		refs[i] = str
	}
	// provider.baseURL || default
	baseURL := ""
	switch b := in.Val("baseURL").(type) {
	case string:
		baseURL = b
	case nil:
	default:
		fallback("baseURL")
		return
	}
	trim := func(def string) string {
		if baseURL == "" {
			baseURL = def
		}
		return strings.TrimRight(baseURL, "/")
	}

	var req providers.StreamRequest
	var label string // the Error's prefix: `${label} image generation failed: ...`
	auth := "Bearer " + apiKey
	switch {
	case branch == "volcengine":
		if baseURL == "" {
			baseURL = "https://ark.cn-beijing.volces.com/api/v3"
		}
		body := jsonx.NewObject()
		body.Set("model", modelID)
		body.Set("prompt", prompt)
		if len(refs) == 1 {
			body.Set("image", refs[0])
		} else if len(refs) > 1 {
			body.Set("image_urls", refsAny)
		}
		req = providers.StreamRequest{Method: http.MethodPost, URL: baseURL + "/images/generations",
			Headers: [][2]string{{"Content-Type", "application/json"}, {"Authorization", auth}}, Body: jsonx.Marshal(body)}
		label = "Volcengine"
	case branch == "openrouter":
		base := trim("https://openrouter.ai/api/v1")
		hdr := jsonx.NewObject()
		hdr.Set("Content-Type", "application/json")
		hdr.Set("Authorization", auth)
		if ch, ok := in.Val("customHeaders").(string); ok && ch != "" {
			// JSON.parse(provider.customHeaders) spread into the headers;
			// a parse error is ignored (Node warns).
			if cv, err := jsonx.Parse([]byte(ch)); err == nil {
				switch c := cv.(type) {
				case *jsonx.Object:
					for _, k := range c.Keys() {
						sv, ok := c.Val(k).(string)
						if !ok {
							fallback("customHeaders")
							return
						}
						hdr.Set(k, sv)
					}
				case nil, bool, float64:
				default:
					fallback("customHeaders")
					return
				}
			}
		} else if !ok && in.Val("customHeaders") != nil {
			fallback("customHeaders")
			return
		}
		pairs := make([][2]string, 0, hdr.Len())
		for _, k := range hdr.Keys() {
			pairs = append(pairs, [2]string{k, hdr.Val(k).(string)})
		}
		body := jsonx.NewObject()
		body.Set("model", modelID)
		body.Set("prompt", prompt)
		if len(refs) > 0 {
			list := make([]any, len(refs))
			for i, u := range refs {
				iu := jsonx.NewObject()
				iu.Set("url", u)
				e := jsonx.NewObject()
				e.Set("type", "image_url")
				e.Set("image_url", iu)
				list[i] = e
			}
			body.Set("input_references", list)
		}
		if aspect := in.Val("rawAspect"); jsonx.Truthy(aspect) && aspect != "auto" {
			body.Set("aspect_ratio", aspect)
		}
		req = providers.StreamRequest{Method: http.MethodPost, URL: base + "/images", Headers: pairs, Body: jsonx.Marshal(body),
			TimeoutMs: &imageTimeoutMs, Retries: &imageRetries}
		label = "OpenRouter"
	case branch == "openai":
		base := trim("https://api.openai.com/v1")
		if len(refs) > 0 {
			body, ctype := imageEditsForm(modelID, prompt, imgSize, refs)
			req = providers.StreamRequest{Method: http.MethodPost, URL: base + "/images/edits",
				Headers: [][2]string{{"Authorization", auth}, {"Content-Type", ctype}}, Body: body}
		} else {
			body := jsonx.NewObject()
			body.Set("model", modelID)
			body.Set("prompt", prompt)
			if imgSize != "" {
				body.Set("size", imgSize)
			}
			req = providers.StreamRequest{Method: http.MethodPost, URL: base + "/images/generations",
				Headers: [][2]string{{"Content-Type", "application/json"}, {"Authorization", auth}}, Body: jsonx.Marshal(body)}
		}
		req.TimeoutMs, req.Retries = &imageTimeoutMs, &imageRetries
		label = "OpenAI"
	default:
		fallback("branch")
		return
	}
	if err := s.ImageNet.Preflight(r.Context(), false, req); err != nil {
		fallback("request")
		return
	}

	// From here on the request is sent: every outcome is Node's own.
	fail := func(msg string) { s.imageAnswer(w, r, "error", msg) }
	res, err := s.ImageNet.Net(r.Context(), req)
	if err != nil {
		fail(fetchMessage(err))
		return
	}
	body, rerr := io.ReadAll(res.Body)
	res.Body.Close()
	if !res.OK() {
		// response.text().catch(() => response.statusText)
		text := res.StatusText
		if rerr == nil {
			text = jsonx.DecodeUTF8(bytes.TrimPrefix(body, []byte("\xEF\xBB\xBF")))
		}
		fail(fmt.Sprintf("%s image generation failed: %d %s", label, res.Status, text))
		return
	}
	if rerr != nil {
		fail(fetchMessage(rerr))
		return
	}
	handoff := func() { s.imageAnswer(w, r, "json", base64.StdEncoding.EncodeToString(body)) }
	text := jsonx.DecodeUTF8(bytes.TrimPrefix(body, []byte("\xEF\xBB\xBF")))
	if loneEscape.MatchString(text) {
		handoff()
		return
	}
	pv, perr := jsonx.Parse([]byte(text))
	data, isObj := pv.(*jsonx.Object)
	if perr != nil || !isObj {
		handoff()
		return
	}
	// data.data?.[0]
	var item any
	switch list := data.Val("data").(type) {
	case nil:
	case []any:
		if len(list) > 0 {
			item = list[0]
		}
	default:
		handoff()
		return
	}
	itemObj, isItem := item.(*jsonx.Object)
	if item != nil && !isItem {
		if jsonx.Truthy(item) {
			handoff()
			return
		}
		item = nil
	}

	if label == "OpenRouter" {
		// openRouterImageResponseToDataUrl
		var b64 any
		if isItem {
			b64 = itemObj.Val("b64_json")
		}
		if !jsonx.Truthy(b64) {
			fail("OpenRouter API returned no image data")
			return
		}
		bs, ok := b64.(string)
		mt := itemObj.Val("media_type")
		if !ok || (jsonx.Truthy(mt) && !isString(mt)) {
			handoff()
			return
		}
		mediaType := "image/png"
		if jsonx.Truthy(mt) {
			mediaType = mt.(string)
		}
		s.imageDone(w, r, "data:"+mediaType+";base64,"+bs, nil)
		return
	}

	if item == nil {
		fail("No image returned from " + label + " API")
		return
	}
	b64, u := itemObj.Val("b64_json"), itemObj.Val("url")
	switch {
	case jsonx.Truthy(b64):
		bs, ok := b64.(string)
		if !ok {
			handoff()
			return
		}
		s.imageDone(w, r, "data:image/png;base64,"+bs, nil)
	case jsonx.Truthy(u):
		us, ok := u.(string)
		if !ok {
			handoff()
			return
		}
		dl := providers.StreamRequest{Method: http.MethodGet, URL: us}
		if s.ImageNet.Preflight(r.Context(), false, dl) != nil {
			handoff()
			return
		}
		img, err := s.ImageNet.Net(r.Context(), dl)
		if err != nil {
			fail(fetchMessage(err))
			return
		}
		if !img.OK() {
			img.Body.Close()
			fail(fmt.Sprintf("Failed to download generated image: %d", img.Status))
			return
		}
		buf, err := io.ReadAll(img.Body)
		img.Body.Close()
		if err != nil {
			fail(fetchMessage(err))
			return
		}
		ct := strings.Join(img.Header.Values("Content-Type"), ", ")
		if ct == "" {
			ct = "image/png"
		}
		s.imageDone(w, r, "data:"+ct+";base64,"+base64.StdEncoding.EncodeToString(buf), buf)
	default:
		fail(label + " API returned no image data (no url or b64_json)")
	}
}

func isString(v any) bool { _, ok := v.(string); return ok }

// fetchMessage is a rejected fetch's or body read's error.message.
func fetchMessage(err error) string {
	if msg, ok := providers.FetchFailure(err); ok {
		return msg
	}
	if err == providers.ErrTerminated {
		return "terminated"
	}
	// The bridge request ended (Node is gone): nobody reads the answer.
	return err.Error()
}

// generatedMime is imageDataUrl.match(/^data:([^;,]+)/)?.[1] || 'image/png'.
func generatedMime(dataURL string) string {
	rest := strings.TrimPrefix(dataURL, "data:")
	if len(rest) == len(dataURL) {
		return "image/png"
	}
	if i := strings.IndexAny(rest, ";,"); i >= 0 {
		rest = rest[:i]
	}
	if rest == "" {
		return "image/png"
	}
	return rest
}

// imageDone answers a generated image: persistUIMessageImages's
// gallery_cache file when Go writes it as Node would, else the data URL.
// raw is the downloaded bytes (nil: decode the data URL's base64).
func (s *Service) imageDone(w http.ResponseWriter, r *http.Request, dataURL string, raw []byte) {
	mime := generatedMime(dataURL)
	prefix := "data:" + mime + ";base64,"
	if persistableMime.MatchString(mime) && strings.HasPrefix(dataURL, prefix) && s.DataDir != "" {
		buf := raw
		if buf == nil {
			buf = nodeBase64(dataURL[len(prefix):])
		}
		if u, err := s.persistBufferToCache(buf, mime); err == nil {
			s.imageAnswer(w, r, "done", true, "cacheUrl", u, "mediaType", mime)
			return
		}
	}
	s.imageAnswer(w, r, "done", true, "dataUrl", dataURL)
}

// imageEditsForm is the /images/edits FormData as undici's extractBody
// writes it: model, prompt, size?, then each reference as a Blob named
// reference-<i>.<ext> under `image` (one) or `image[]` (several).
func imageEditsForm(model, prompt, size string, refs []string) ([]byte, string) {
	boundary := fmt.Sprintf("----formdata-undici-0%011d", rand.Int64N(100_000_000_000))
	prefix := "--" + boundary + "\r\nContent-Disposition: form-data"
	var b bytes.Buffer
	field := func(name, value string) {
		b.WriteString(prefix + `; name="` + formEscape(normalizeLF(name)) + "\"\r\n\r\n" + normalizeLF(value) + "\r\n")
	}
	field("model", model)
	field("prompt", prompt)
	if size != "" {
		field("size", size)
	}
	name := "image"
	if len(refs) > 1 {
		name = "image[]"
	}
	for i, dataURL := range refs {
		meta, b64 := "", dataURL
		if c := strings.IndexByte(dataURL, ','); c > 0 {
			meta, b64 = dataURL[:c], dataURL[c+1:]
		}
		mediaType := "image/png"
		if j := strings.Index(meta, "data:"); j >= 0 {
			m := meta[j+5:]
			if k := strings.IndexByte(m, ';'); k >= 0 {
				m = m[:k]
			}
			if m != "" {
				mediaType = m
			}
		}
		ext := "png"
		if parts := strings.Split(mediaType, "/"); len(parts) > 1 && parts[1] != "" {
			ext = parts[1]
		}
		ctype := blobType(mediaType)
		if ctype == "" {
			ctype = "application/octet-stream"
		}
		b.WriteString(prefix + `; name="` + formEscape(normalizeLF(name)) + `"; filename="` + formEscape(fmt.Sprintf("reference-%d.%s", i, ext)) + "\"\r\n" +
			"Content-Type: " + ctype + "\r\n\r\n")
		b.Write(nodeBase64(b64))
		b.WriteString("\r\n")
	}
	b.WriteString("--" + boundary + "--\r\n")
	return b.Bytes(), "multipart/form-data; boundary=" + boundary
}

// blobType is new Blob(parts, { type }).type: "" when any code unit is
// outside U+0020–U+007E, else lower-cased.
func blobType(t string) string {
	for i := 0; i < len(t); i++ {
		if t[i] < 0x20 || t[i] > 0x7e {
			return ""
		}
	}
	return strings.ToLower(t)
}

func formEscape(s string) string {
	return strings.NewReplacer("\n", "%0A", "\r", "%0D", `"`, "%22").Replace(s)
}

var lineBreaks = lazyre.New(`\r?\n|\r`)

func normalizeLF(s string) string { return lineBreaks.ReplaceAllString(s, "\r\n") }

// nodeBase64 is Buffer.from(s, 'base64'): both alphabets, any other
// character skipped, decoding stops at the first '='.
func nodeBase64(s string) []byte {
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
	out := make([]byte, 0, len(vals)*3/4+2)
	i := 0
	for ; i+4 <= len(vals); i += 4 {
		n := uint32(vals[i])<<18 | uint32(vals[i+1])<<12 | uint32(vals[i+2])<<6 | uint32(vals[i+3])
		out = append(out, byte(n>>16), byte(n>>8), byte(n))
	}
	switch len(vals) - i {
	case 2:
		n := uint32(vals[i])<<18 | uint32(vals[i+1])<<12
		out = append(out, byte(n>>16))
	case 3:
		n := uint32(vals[i])<<18 | uint32(vals[i+1])<<12 | uint32(vals[i+2])<<6
		out = append(out, byte(n>>16), byte(n>>8))
	}
	return out
}
