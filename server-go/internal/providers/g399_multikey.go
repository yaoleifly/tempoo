package providers

// G399: several API keys in one key field (multi-key-fetch.ts,
// yetone/alma-releases#894). Node's networkFetch is
// withMultiKeyRotation(networkFetchOnce): a request whose auth header holds
// a list (`Bearer sk-a,sk-b`) goes out with one key at a time, the next
// key tried only when the answer says the key does not fit, and the model's
// hit remembered. Go's provider fetches (LLMFetch: the Go turn, tool model
// and completions; FetchFunc: the Test button) sent the whole list as one
// key, so a multi-key provider answered 401 on every Go turn.
//
// A key list in the `key=` query is sent as it is (no Go provider puts its
// key there). The model-list merge is fetchEachKey's (fetch.go).

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// multiKeyHeaders is KEY_HEADERS, in the order findSlot reads them.
var multiKeyHeaders = []string{"authorization", "x-api-key", "x-goog-api-key", "api-key"}

const (
	multiKeyHitTTL = 7 * 24 * time.Hour
	multiKeyHitCap = 2000
)

type multiKeySlot struct {
	name, prefix string
	keys         []string
}

var bearerPrefix = lazyre.New(`(?i)^\s*Bearer\s+`)

// flatHeaderValue is flatHeaders' value: trimmed, each run of new lines
// (with the spaces around it) a comma. Node reads a list saved one key per
// line this way; a value with no new line is only trimmed, as Headers
// trims it.
var newLineRun = lazyre.New(`[ \t\v\f]*[\r\n]+[ \t\v\f\r\n]*`)

func flatHeaderValue(v string) string {
	return newLineRun.ReplaceAllString(strings.TrimSpace(v), ",")
}

// findMultiKeySlot is findSlot over the request's header pairs (names
// lowercased, a repeated name joined with ", " as Headers.get joins it).
func findMultiKeySlot(hs [][2]string) *multiKeySlot {
	for _, name := range multiKeyHeaders {
		var vals []string
		for _, kv := range hs {
			if kv[0] == name {
				vals = append(vals, kv[1])
			}
		}
		if len(vals) == 0 {
			continue
		}
		v := strings.Join(vals, ", ")
		if v == "" || !strings.ContainsAny(v, ",\n\r") {
			continue
		}
		prefix := ""
		if name == "authorization" {
			prefix = bearerPrefix.FindString(v)
			if prefix == "" {
				continue
			}
		}
		if keys := SplitAPIKeys(v[len(prefix):]); len(keys) > 1 {
			return &multiKeySlot{name: name, prefix: prefix, keys: keys}
		}
	}
	return nil
}

// keyProblem is KEY_PROBLEM: an answer body that says the key does not
// fit the model.
var keyProblem = lazyre.New(`(?i)no available channel|无可用渠道|没有可用|model[^.\n]{0,40}not (supported|found|available|allowed|exist)|not (allowed|authori[sz]ed|permitted) to (use|access)|does not have access|no access to|access to (this |the )?model|invalid[^.\n]{0,20}(api[ _-]?key|token)|incorrect api key|unauthori[sz]ed|permission denied|insufficient[^.\n]{0,20}(quota|balance|credit)|quota exceeded|exceeded your current quota|rate limit|额度|余额不足|无权|令牌|分组`)

// keyDoesNotFit is keyDoesNotFit: 401, 403 and 429, or a 4xx/5xx (not
// 408) whose body names a key or channel problem. The body is read and put
// back, as response.clone() leaves it.
func keyDoesNotFit(res *http.Response) bool {
	s := res.StatusCode
	if s == 401 || s == 403 || s == 429 {
		return true
	}
	if s < 400 || s == 408 {
		return false
	}
	b, err := io.ReadAll(res.Body)
	res.Body.Close()
	res.Body = io.NopCloser(bytes.NewReader(b))
	if err != nil {
		return false
	}
	return keyProblem.MatchString(clipUTF16(string(b), 4000))
}

// clipUTF16 is text.slice(0, n): the first n UTF-16 code units.
func clipUTF16(s string, n int) string {
	units := 0
	for i, r := range s {
		w := len(utf16.Encode([]rune{r}))
		if units+w > n {
			return s[:i]
		}
		units += w
	}
	return s
}

// multiKeyModel is modelOf: the body's "model" string.
func multiKeyModel(body []byte) (string, bool) {
	if !bytes.Contains(body, []byte(`"model"`)) {
		return "", false
	}
	var v struct {
		Model any `json:"model"`
	}
	if json.Unmarshal(body, &v) != nil {
		return "", false
	}
	m, ok := v.Model.(string)
	return m, ok
}

// multiKeyFingerprint is fingerprint: a short digest of the list, so the
// hit cache never holds a key.
func multiKeyFingerprint(keys []string) string {
	h := uint32(0x811c9dc5)
	for _, r := range strings.Join(keys, "\n") {
		h ^= uint32(r)
		h *= 0x01000193
	}
	return strconv.Itoa(len(keys)) + ":" + strconv.FormatUint(uint64(h), 36)
}

type multiKeyHit struct {
	index int
	at    time.Time
	seq   uint64
}

// multiKeyHits is the hits map: the key index that answered a model last.
type multiKeyHits struct {
	mu   sync.Mutex
	m    map[string]multiKeyHit
	seq  uint64
	now  func() time.Time
	size int
}

var keyHits = &multiKeyHits{}

func (h *multiKeyHits) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

func (h *multiKeyHits) get(id string, count int) (int, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e, ok := h.m[id]
	if !ok {
		return 0, false
	}
	if h.clock().Sub(e.at) > multiKeyHitTTL || e.index >= count {
		delete(h.m, id)
		return 0, false
	}
	return e.index, true
}

func (h *multiKeyHits) remember(id string, index int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.m == nil {
		h.m = map[string]multiKeyHit{}
	}
	h.seq++
	h.m[id] = multiKeyHit{index: index, at: h.clock(), seq: h.seq}
	limit := h.size
	if limit == 0 {
		limit = multiKeyHitCap
	}
	if len(h.m) > limit {
		oldest, first := "", true
		var min uint64
		for k, e := range h.m {
			if first || e.seq < min {
				oldest, min, first = k, e.seq, false
			}
		}
		delete(h.m, oldest)
	}
}

func (h *multiKeyHits) forget(id string) {
	h.mu.Lock()
	delete(h.m, id)
	h.mu.Unlock()
}

// WithMultiKeyRotation is withMultiKeyRotation: a request whose auth
// header holds several keys goes out once per key, in order (the model's
// last hit first), until one answers ok or the answer is not a key
// problem; the last key's answer stands.
func WithMultiKeyRotation(inner func(*http.Request) (*http.Response, error)) func(*http.Request) (*http.Response, error) {
	return func(req *http.Request) (*http.Response, error) {
		var flat [][2]string
		for name, vs := range req.Header {
			for _, v := range vs {
				flat = append(flat, [2]string{strings.ToLower(name), flatHeaderValue(v)})
			}
		}
		slot := findMultiKeySlot(flat)
		if slot == nil {
			return inner(req)
		}
		var body []byte
		if req.Body != nil {
			b, err := io.ReadAll(req.Body)
			req.Body.Close()
			if err != nil {
				return nil, err
			}
			body = b
		}
		tag := req.URL.Path
		if m, ok := multiKeyModel(body); ok {
			tag = m
		}
		id := multiKeyFingerprint(slot.keys) + "|" + req.URL.Host + "|" + tag
		order := make([]int, 0, len(slot.keys))
		hit, hasHit := keyHits.get(id, len(slot.keys))
		if hasHit {
			order = append(order, hit)
		}
		for i := range slot.keys {
			if !hasHit || i != hit {
				order = append(order, i)
			}
		}
		for n, index := range order {
			one := req.Clone(req.Context())
			for name, vs := range one.Header {
				for i, v := range vs {
					vs[i] = flatHeaderValue(v)
				}
				one.Header[name] = vs
			}
			one.Header.Del(slot.name)
			one.Header.Set(slot.name, slot.prefix+slot.keys[index])
			if req.Body != nil {
				one.Body = io.NopCloser(bytes.NewReader(body))
				one.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
				one.ContentLength = int64(len(body))
			}
			res, err := inner(one)
			if err != nil {
				return nil, err
			}
			if res.StatusCode >= 200 && res.StatusCode <= 299 {
				keyHits.remember(id, index)
				return res, nil
			}
			if n == len(order)-1 || !keyDoesNotFit(res) {
				return res, nil
			}
			if hasHit && hit == index {
				keyHits.forget(id)
			}
			res.Body.Close()
		}
		return inner(req) // unreachable: the last try returns
	}
}
