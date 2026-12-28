// Package attachments is the Go port of the attachment routes of
// electron/server.ts: GET /api/attachments/resolve-path and the raw-byte
// uploads POST /api/attachments/image and /api/attachments/file, which
// write content-addressed files into userData/gallery_cache.
//
// The files are write-once (O_EXCL, same bytes → same name), so Node and
// Go can both write there. The image route reports the image's pixel
// size the way Node's image-size does; Go only answers for PNG, JPEG and
// GIF bytes whose header the standard decoders read, and defers every
// other body to Node, so a format only image-size knows keeps its size.
package attachments

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	_ "image/gif" // registers the GIF header reader
	_ "image/jpeg"
	_ "image/png"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/gallery"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "attachments"

// Service serves the group.
type Service struct {
	DataDir    string // Electron's userData
	PublicPort int    // the port URLs name (Node's this.port)
}

// Register adds the group's routes, in Node's order.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/attachments/resolve-path", Group, false, s.resolvePath)
	r.Handle(http.MethodPost, "/api/attachments/image", Group, true, s.uploadImage)
	r.Handle(http.MethodPost, "/api/attachments/file", Group, true, s.uploadFile)
	r.Handle(http.MethodPost, "/api/attachments/chunk", Group, true, s.uploadChunk)         // G161
	r.Handle(http.MethodPost, "/api/attachments/chunk/finish", Group, true, s.finishChunks) // G161
}

func (s *Service) cacheDir() string { return filepath.Join(s.DataDir, "gallery_cache") }

const marker = "/api/gallery/cache/"

func (s *Service) resolvePath(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.DataDir == "" {
		return httpx.ErrDefer
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return httpx.ErrDefer // Node's querystring keeps bad escapes; Go drops them
	}
	u := ""
	if v := q["url"]; len(v) == 1 { // a repeated key is an array in req.query
		u = v[0]
	}
	if u == "" {
		httpx.Error(w, r, 400, "url is required")
		return nil
	}
	idx := strings.Index(u, marker)
	if idx < 0 {
		httpx.Error(w, r, 404, "not a resolvable attachment url")
		return nil
	}
	raw := u[idx+len(marker):]
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	dec, ok := decodeURIComponent(raw)
	if !ok {
		return httpx.ErrDefer // Node's 500 carries V8's URIError text
	}
	name, ok := jsBasename(dec)
	if !ok {
		return httpx.ErrDefer
	}
	if name == "" {
		httpx.Error(w, r, 404, "not found")
		return nil
	}
	if whole := gallery.Joined(s.cacheDir(), dec); whole != "" { // a cut picture, opened as one
		name = whole
	}
	abs := filepath.Join(s.cacheDir(), name)
	if _, err := os.Stat(abs); err != nil {
		httpx.Error(w, r, 404, "not found")
		return nil
	}
	o := jsonx.NewObject()
	o.Set("path", abs)
	httpx.JSON(w, r, 200, o)
	return nil
}

// decodeURIComponent is JS's: every %XX must be hex and the bytes UTF-8.
func decodeURIComponent(s string) (string, bool) {
	if !strings.Contains(s, "%") {
		return s, true
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			b.WriteByte(s[i])
			continue
		}
		if i+2 >= len(s) {
			return "", false
		}
		v, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
		if err != nil {
			return "", false
		}
		b.WriteByte(byte(v))
		i += 2
	}
	out := b.String()
	return out, utf8.ValidString(out)
}

// jsBasename is Node's path.basename (no suffix). ok=false for a Windows
// name with a drive or device prefix, which path.win32 treats specially.
func jsBasename(p string) (string, bool) {
	isSep := func(c byte) bool { return c == '/' }
	if runtime.GOOS == "windows" {
		if strings.Contains(p, ":") {
			return "", false
		}
		isSep = func(c byte) bool { return c == '/' || c == '\\' }
	}
	end := len(p)
	for end > 0 && isSep(p[end-1]) {
		end--
	}
	start := end
	for start > 0 && !isSep(p[start-1]) {
		start--
	}
	return p[start:end], true
}

// rawBody mirrors the middleware chain in front of a route that has
// express.raw(types): the global express.json and express.urlencoded run
// first, so a JSON/form body never reaches it as bytes. bytes=nil with
// ok=true means the route sees no Buffer (its 400); ok=false defers.
func rawBody(r *http.Request, body []byte, over bool, matches func(mt string) bool) (raw []byte, ok bool) {
	if over || r.Header.Get("Content-Encoding") != "" {
		return nil, false
	}
	ct := r.Header.Get("Content-Type")
	if len(body) == 0 {
		return nil, true
	}
	if ct == "" {
		return nil, true // no type: no parser reads it
	}
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return nil, false
	}
	switch mt {
	case "application/json":
		// Parsed into an object (no Buffer) when valid, else a 400 of its own.
		if _, ok := httpx.JSONBody(r, body, over); ok {
			return nil, true
		}
		return nil, false
	case "application/x-www-form-urlencoded":
		return nil, false
	}
	if matches(mt) {
		return body, true
	}
	return nil, true
}

var imageExt = map[string]string{
	"image/png":  "png",
	"image/jpeg": "jpg",
	"image/jpg":  "jpg",
	"image/webp": "webp",
	"image/gif":  "gif",
}

func (s *Service) uploadImage(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if s.DataDir == "" || s.PublicPort == 0 {
		return httpx.ErrDefer
	}
	buf, ok := rawBody(r, body, over, func(mt string) bool {
		return strings.HasPrefix(mt, "image/") || mt == "application/octet-stream"
	})
	if !ok {
		return httpx.ErrDefer
	}
	if len(buf) == 0 {
		httpx.Error(w, r, 400, "No image bytes in request body")
		return nil
	}
	width, height, ok := imageSize(buf)
	if !ok {
		return httpx.ErrDefer
	}
	rawType, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
	rawType = strings.TrimSpace(rawType)
	mediaType := rawType
	if rawType == "" || rawType == "application/octet-stream" {
		mediaType = "image/jpeg"
	}
	ext := imageExt[strings.ToLower(mediaType)]
	if ext == "" {
		ext = "bin"
	}
	filename := "upload-" + hash16(buf) + "." + ext
	filePath, err := writeOnce(s.cacheDir(), filename, buf)
	if err != nil {
		httpx.Error(w, r, 500, "Failed to upload image: "+err.Error())
		return nil
	}
	o := jsonx.NewObject()
	o.Set("url", "http://localhost:"+strconv.Itoa(s.PublicPort)+marker+filename)
	o.Set("filename", filename)
	o.Set("mediaType", mediaType)
	if width > 0 {
		o.Set("width", width)
	}
	if height > 0 {
		o.Set("height", height)
	}
	o.Set("filePath", filePath)
	httpx.JSON(w, r, 200, o)
	return nil
}

// imageSize reads PNG/JPEG/GIF headers. ok=false for anything else.
func imageSize(b []byte) (int, int, bool) {
	isPNG := bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n"))
	isJPEG := bytes.HasPrefix(b, []byte{0xFF, 0xD8})
	isGIF := bytes.HasPrefix(b, []byte("GIF87a")) || bytes.HasPrefix(b, []byte("GIF89a"))
	if !isPNG && !isJPEG && !isGIF {
		return 0, 0, false
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return 0, 0, false
	}
	return cfg.Width, cfg.Height, true
}

func hash16(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])[:16]
}

// writeOnce writes a content-addressed file unless it exists (Node's
// writeFile with flag 'wx', EEXIST ignored).
func writeOnce(dir, name string, b []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	p := filepath.Join(dir, name)
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return p, nil
		}
		return "", err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return "", err
	}
	return p, f.Close()
}

var unsafeName = lazyre.New(`[^a-zA-Z0-9._-]+`)
var unsafeExt = lazyre.New(`[^a-z0-9.]`)

// attachmentName is persistBinaryAttachment's filename for the bytes'
// hash and the X-Alma-Filename header. ok=false where Node's path
// functions would differ from this one (Windows drive prefixes).
func attachmentName(hash, encoded string) (string, bool) {
	original := "attachment.bin"
	if encoded != "" {
		if d, ok := decodeURIComponent(encoded); ok {
			original = d
		} else {
			original = encoded
		}
	}
	base, ok := jsBasename(original)
	if !ok {
		return "", false
	}
	safe := unsafeName.ReplaceAllString(base, "_")
	if len(safe) > 100 { // ASCII only after the replace, so bytes are UTF-16 units
		safe = safe[len(safe)-100:]
	}
	if safe == "" {
		safe = "attachment.bin"
	}
	ext := unsafeExt.ReplaceAllString(strings.ToLower(jsExtname(safe)), "")
	if len(ext) > 12 {
		ext = ext[:12]
	}
	if ext == "" {
		ext = ".bin"
	}
	return "attachment-" + hash + ext, true
}

// jsExtname is Node's path.extname of a basename (no separators).
func jsExtname(base string) string {
	i := strings.LastIndexByte(base, '.')
	if i <= 0 || base == ".." { // no dot, or a leading dot only: ".bashrc"
		return ""
	}
	return base[i:]
}

func (s *Service) uploadFile(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if s.DataDir == "" {
		return httpx.ErrDefer
	}
	buf, ok := rawBody(r, body, over, func(string) bool { return true })
	if !ok {
		return httpx.ErrDefer
	}
	if len(buf) == 0 {
		httpx.Error(w, r, 400, "No file bytes in request body")
		return nil
	}
	enc := ""
	if v := r.Header.Values("X-Alma-Filename"); len(v) > 0 {
		if len(v) > 1 {
			return httpx.ErrDefer // Node joins repeated custom headers with ", "
		}
		enc = v[0]
	}
	filename, ok := attachmentName(hash16(buf), enc)
	if !ok {
		return httpx.ErrDefer
	}
	filePath, err := writeOnce(s.cacheDir(), filename, buf)
	if err != nil {
		httpx.Error(w, r, 500, "Failed to upload file: "+err.Error())
		return nil
	}
	o := jsonx.NewObject()
	o.Set("filePath", filePath)
	o.Set("filename", filename)
	o.Set("size", len(buf))
	httpx.JSON(w, r, 200, o)
	return nil
}
