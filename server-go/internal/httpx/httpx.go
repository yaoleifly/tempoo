// Package httpx answers HTTP requests the way the Node server's Express app
// does, so a route moved to Go is byte-compatible with the one it replaces:
// X-Powered-By, res.json's
// Content-Type, the weak ETag and the 304 freshness check of res.send.
package httpx

import (
	"bytes"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// ErrDefer, returned by a Go handler before it has written anything, hands
// the request to the Node server unchanged (its body is replayed). Handlers
// use it for every input whose exact Node behavior they do not reproduce.
var ErrDefer = errors.New("httpx: defer to the Node server")

// BodyLimit is express.json's limit (50mb, in body-parser's 1024 units).
const BodyLimit = 50 * 1024 * 1024

// JSON sends v as res.json does (status, then JSON.stringify of v).
func JSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	b := Buffer()
	jsonx.MarshalTo(b, v)
	Send(w, r, status, "application/json; charset=utf-8", b.Bytes())
	PutBuffer(b)
}

// Buffer is an empty buffer from the ones responses are built in; give it
// back with PutBuffer once its bytes are sent.
func Buffer() *bytes.Buffer {
	b := jsonBufs.Get().(*bytes.Buffer)
	b.Reset()
	return b
}

func PutBuffer(b *bytes.Buffer) {
	if b.Cap() <= 8<<20 {
		jsonBufs.Put(b)
	}
}

// jsonBufs keeps response buffers between requests: a thread list is
// hundreds of KB, which a fresh buffer reached by doubling, every time.
var jsonBufs = sync.Pool{New: func() any { return new(bytes.Buffer) }}

// Error sends {"error": msg}.
func Error(w http.ResponseWriter, r *http.Request, status int, msg string) {
	o := jsonx.NewObject()
	o.Set("error", msg)
	JSON(w, r, status, o)
}

// Common sets the headers every Express response carries. No CORS header:
// a page that may read an answer got its own from originguard.
func Common(h http.Header) {
	h.Set("X-Powered-By", "Express")
}

// NoContent is res.status(204).send().
func NoContent(w http.ResponseWriter) {
	Common(w.Header())
	w.WriteHeader(http.StatusNoContent)
}

// Send is res.send(body) with a Content-Type already chosen.
func Send(w http.ResponseWriter, r *http.Request, status int, contentType string, body []byte) {
	h := w.Header()
	Common(h)
	if status == http.StatusNoContent || status == http.StatusNotModified {
		w.WriteHeader(status)
		return
	}
	send(w, r, status, contentType, ETag(body), body)
}

// SendTagged is Send for a body whose ETag is worked out already, or is
// not of these bytes.
func SendTagged(w http.ResponseWriter, r *http.Request, status int, contentType, etag string, body []byte) {
	Common(w.Header())
	send(w, r, status, contentType, etag, body)
}

func send(w http.ResponseWriter, r *http.Request, status int, contentType, etag string, body []byte) {
	h := w.Header()
	h.Set("ETag", etag)
	if Fresh(r, status, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", contentType)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// ETag is the `etag` package's weak tag, Express's default.
func ETag(body []byte) string {
	sum := sha1.Sum(body)
	hash := base64.StdEncoding.EncodeToString(sum[:])[:27]
	return `W/"` + strconv.FormatInt(int64(len(body)), 16) + "-" + hash + `"`
}

var noCacheRe = lazyre.New(`(?:^|,)\s*?no-cache\s*?(?:,|$)`)

// Fresh is Express's req.fresh for a response with this status and ETag
// (and no Last-Modified).
func Fresh(r *http.Request, status int, etag string) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if !(status >= 200 && status < 300) && status != http.StatusNotModified {
		return false
	}
	noneMatch := noneMatchHeader(r)
	modifiedSince := r.Header.Get("If-Modified-Since")
	if noneMatch == "" && modifiedSince == "" {
		return false
	}
	if noCacheRe.MatchString(r.Header.Get("Cache-Control")) {
		return false
	}
	// fresh 2: If-None-Match takes precedence over If-Modified-Since.
	if noneMatch != "" {
		return etagMatches(noneMatch, etag)
	}
	// If-Modified-Since against a response with no Last-Modified is stale.
	return false
}

// noneMatchHeader is req.headers['if-none-match']: Node joins repeated
// lines with ", ".
func noneMatchHeader(r *http.Request) string {
	return strings.Join(r.Header.Values("If-None-Match"), ", ")
}

// etagMatches is fresh's If-None-Match test: "*", or a token of the list
// (parseTokenList: split on commas, spaces around each dropped) equal to
// etag, weak or not.
func etagMatches(noneMatch, etag string) bool {
	if noneMatch == "*" {
		return true
	}
	if etag == "" {
		return false
	}
	for _, m := range strings.Split(noneMatch, ",") {
		m = strings.Trim(m, " ")
		if m == etag || m == "W/"+etag || "W/"+m == etag {
			return true
		}
	}
	return false
}

// FileFresh is send()'s conditional GET for a file it answers 200 with
// these ETag and Last-Modified (fresh, from the fresh package): fresh=true
// is its 304. ok=false is a request Go leaves to Node: If-Match or
// If-Unmodified-Since (send's 412 check), a Range on an answer that is not
// fresh (206/416), or an If-Modified-Since date Go cannot read.
func FileFresh(r *http.Request, etag, lastModified string) (fresh, ok bool) {
	h := r.Header
	if h.Get("If-Match") != "" || h.Get("If-Unmodified-Since") != "" {
		return false, false
	}
	noneMatch, since := noneMatchHeader(r), h.Get("If-Modified-Since")
	switch {
	case noneMatch == "" && since == "":
	case noCacheRe.MatchString(h.Get("Cache-Control")):
	case noneMatch != "":
		// fresh 2: If-None-Match takes precedence over If-Modified-Since.
		fresh = etagMatches(noneMatch, etag)
	default:
		lm, err := http.ParseTime(lastModified)
		ims, err2 := http.ParseTime(since)
		if err != nil || err2 != nil {
			return false, false
		}
		fresh = !lm.After(ims)
	}
	if !fresh && h.Get("Range") != "" {
		return false, false
	}
	return fresh, true
}

// ConditionalInNode is the kill switch ALMA_NODE_FILE_CONDITIONAL=1: a
// file request with a validator or a range is Node's again (G234).
func ConditionalInNode() bool { return os.Getenv("ALMA_NODE_FILE_CONDITIONAL") == "1" }

// NotModified is send()'s 304: the headers already set, less the
// Content-* ones, and no body.
func NotModified(w http.ResponseWriter) {
	h := w.Header()
	for _, k := range []string{"Content-Encoding", "Content-Language", "Content-Length", "Content-Range", "Content-Type"} {
		h.Del(k)
	}
	w.WriteHeader(http.StatusNotModified)
}

// ReadBody reads at most limit+1 bytes. over reports a body past the
// limit; the request's Body is replaced so it can still be read (or
// proxied) from the start.
func ReadBody(r *http.Request, limit int64) (body []byte, over bool, err error) {
	if r.Body == nil || r.Body == http.NoBody {
		return nil, false, nil
	}
	orig := r.Body
	body, err = io.ReadAll(io.LimitReader(orig, limit+1))
	over = int64(len(body)) > limit
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(body), orig), orig}
	return body, over, err
}

// JSONBody is the common case of express.json(): a utf-8 application/json
// request whose body is a JSON object. ok=false for anything else (another
// content type or charset, Content-Encoding, an empty, invalid, oversized
// or non-object body), which the caller defers to Node.
func JSONBody(r *http.Request, body []byte, over bool) (*jsonx.Object, bool) {
	if over || len(body) == 0 || r.Header.Get("Content-Encoding") != "" {
		return nil, false
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	mt, params, _ := strings.Cut(ct, ";")
	if strings.TrimSpace(mt) != "application/json" {
		return nil, false
	}
	for _, p := range strings.Split(params, ";") {
		k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
		if k == "charset" && strings.Trim(v, `"`) != "utf-8" {
			return nil, false
		}
	}
	v, err := jsonx.Parse(body)
	if err != nil {
		return nil, false
	}
	o, ok := jsonx.AsObject(v)
	return o, ok
}
