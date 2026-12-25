// Package toolcookies is the Go port of the headless tool cookie jar's
// routes (electron/server.ts over electron/toolCookieJar.ts):
// GET/POST/DELETE /api/tool-cookies.
//
// Go owns <userData>/tool-cookies.json while the group is on. It keeps the
// jar in memory the way ToolCookieJar does (loaded once, expired cookies
// dropped at load only, the whole jar written back on every set/remove as
// JSON.stringify(cookies)), and writes the file atomically. The jar is
// reloaded when the file's stat no longer matches what Go last loaded or
// wrote: that is a request Go deferred, which Node answered and saved.
//
// Node keeps its own copy for headless WebFetch (headerFor). After every
// write, before answering, Go calls POST /__alma_go/tool-cookies, which
// drops that copy, so the next WebFetch reads the new file.
//
// Defers (before any write), where Node's answer is not reproduced:
//   - a body that is not a plain utf-8 JSON object (express.json's other
//     outcomes), or one with a lone-surrogate escape;
//   - a cookie whose name, value or domain is an object or array (String()
//     of those), or whose path is truthy and not a string;
//   - non-ASCII domains, in the input, the filter or the jar (JS
//     toLowerCase differs from Go's for a few letters);
//   - a stored file Node would read differently: invalid UTF-8, lone
//     surrogates, entries that are not objects, or an entry whose
//     expirationDate, name, domain or path is of a type the jar code would
//     coerce or throw on;
//   - a repeated key, ';' or bad escapes in the query.
package toolcookies

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the kill-switch name.
const Group = "tool-cookies"

// FileName is the jar's file inside the data directory.
const FileName = "tool-cookies.json"

// Service serves the routes.
type Service struct {
	// DataDir is app.getPath('userData').
	DataDir string
	// Invalidate drops Node's in-memory jar (POST /__alma_go/tool-cookies).
	Invalidate func(ctx context.Context) error
	// Now is the clock (tests); time.Now when nil.
	Now func() time.Time

	mu      sync.Mutex
	cookies []any // *jsonx.Object each; nil = not loaded
	stamp   stamp
}

// Register adds the routes, in Node's order.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/tool-cookies", Group, false, s.list)
	r.Handle(http.MethodPost, "/api/tool-cookies", Group, true, s.set)
	r.Handle(http.MethodDelete, "/api/tool-cookies", Group, false, s.remove)
}

var errDefer = httpx.ErrDefer

// stamp identifies the file version Go's copy came from.
type stamp struct {
	exists bool
	info   os.FileInfo
}

func (a stamp) same(b stamp) bool {
	if a.exists != b.exists {
		return false
	}
	if !a.exists {
		return true
	}
	return os.SameFile(a.info, b.info) && a.info.Size() == b.info.Size() && a.info.ModTime().Equal(b.info.ModTime())
}

func (s *Service) file() (string, bool) {
	if s.DataDir == "" {
		return "", false
	}
	return filepath.Join(s.DataDir, FileName), true
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func statOf(p string) stamp {
	fi, err := os.Stat(p)
	if err != nil {
		return stamp{}
	}
	return stamp{exists: true, info: fi}
}

// loneSurrogate finds a \uD800-\uDFFF escape, which JSON.parse keeps and Go
// strings cannot hold.
var loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// load is ToolCookieJar.load(); errDefer when the file is one Node would
// read differently. Call with s.mu held.
func (s *Service) load() ([]any, error) {
	p, ok := s.file()
	if !ok {
		return nil, errDefer
	}
	st := statOf(p)
	if s.cookies != nil && s.stamp.same(st) {
		return s.cookies, nil
	}
	var all []any
	b, err := os.ReadFile(p)
	if err == nil {
		// readFileSync(…, 'utf8') replaces invalid bytes and JSON.parse
		// keeps lone surrogates: neither is reproduced.
		if !utf8.Valid(b) || loneSurrogate.Match(b) {
			return nil, errDefer
		}
		if v, err := jsonx.Parse(b); err == nil {
			all, _ = v.([]any)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		// Any read error is an empty jar in Node too; but a directory or a
		// permission error is unusual enough to leave to Node.
		return nil, errDefer
	}
	now := float64(s.now().UnixMilli()) / 1000
	kept := make([]any, 0, len(all))
	for _, e := range all {
		c, ok := jsonx.AsObject(e)
		if !ok || !storedOK(c) {
			return nil, errDefer
		}
		// c => !c.expirationDate || c.expirationDate > now
		if exp := c.Val("expirationDate"); jsonx.Truthy(exp) && !(exp.(float64) > now) {
			continue
		}
		kept = append(kept, c)
	}
	s.cookies = kept
	s.stamp = st
	return kept, nil
}

// storedOK: a stored cookie every jar function handles without coercing or
// throwing, so the port's answers are Node's.
func storedOK(c *jsonx.Object) bool {
	if exp := c.Val("expirationDate"); jsonx.Truthy(exp) {
		if _, ok := exp.(float64); !ok {
			return false
		}
	}
	name, ok := c.Val("name").(string)
	if !ok || !utf8.ValidString(name) {
		return false
	}
	d, ok := c.Val("domain").(string)
	if !ok || !isASCII(d) {
		return false
	}
	if p := c.Val("path"); jsonx.Truthy(p) {
		if _, ok := p.(string); !ok {
			return false
		}
	}
	return true
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// bare is toolCookieJar.ts bare() for an ASCII domain.
func bare(d string) string {
	return strings.ToLower(strings.TrimPrefix(d, "."))
}

// DomainMatches is cookieDomainMatches(cookieDomain, filter) for ASCII
// domains.
func DomainMatches(cookieDomain, filter string) bool {
	d, f := bare(cookieDomain), bare(filter)
	return d == f || strings.HasSuffix(d, "."+f)
}

// pathOr is `c.path || '/'` for a cookie that passed storedOK.
func pathOr(c *jsonx.Object) string {
	if p, ok := c.Val("path").(string); ok && p != "" {
		return p
	}
	return "/"
}

// keyOf is keyOf(c) for a cookie that passed storedOK.
func keyOf(c *jsonx.Object) string {
	return c.Val("name").(string) + "\x00" + bare(c.Val("domain").(string)) + "\x00" + pathOr(c)
}

// save is ToolCookieJar.save(), atomic: a temp file beside the jar, then a
// rename. A failure is logged and the in-memory jar kept, as in Node.
func (s *Service) save() bool {
	p, _ := s.file()
	data := jsonx.Marshal(s.cookies)
	if err := writeAtomic(p, data); err != nil {
		log.Printf("[ToolCookies] Failed to save: %v", err)
		return false
	}
	s.stamp = statOf(p)
	return true
}

func writeAtomic(p string, data []byte) error {
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return err
	}
	// writeFileSync's mode applies only to a new file: an existing jar keeps
	// its mode.
	mode := fs.FileMode(0o600)
	if fi, err := os.Stat(p); err == nil {
		mode = fi.Mode().Perm()
	}
	rb := make([]byte, 6)
	_, _ = rand.Read(rb)
	tmp := filepath.Join(dir, "."+FileName+"."+hex.EncodeToString(rb)+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, mode) // past the umask, as the old file had it
	}
	if err == nil {
		err = os.Rename(tmp, p)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// written tells Node its jar is stale; logged on failure (the file is
// already the new one).
func (s *Service) written(ctx context.Context) {
	if s.Invalidate == nil {
		return
	}
	if err := s.Invalidate(ctx); err != nil {
		log.Printf("[ToolCookies] Node jar refresh failed: %v", err)
	}
}

// domainQuery is `typeof req.query.domain === 'string' && req.query.domain
// ? req.query.domain : undefined` under Express 5's simple query parser;
// ok=false for queries that parser reads differently.
func domainQuery(r *http.Request) (string, bool) {
	raw := r.URL.RawQuery
	if strings.Count(raw, "&") >= 999 || strings.Contains(raw, ";") {
		return "", false
	}
	vals, err := url.ParseQuery(raw)
	if err != nil {
		return "", false
	}
	for k, v := range vals {
		if len(v) != 1 || !utf8.ValidString(k) || !utf8.ValidString(v[0]) {
			return "", false
		}
	}
	d := vals.Get("domain")
	if !isASCII(d) {
		return "", false
	}
	return d, true
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	domain, ok := domainQuery(r)
	if !ok {
		return errDefer
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.load()
	if err != nil {
		return err
	}
	out := []any{}
	for _, e := range all {
		if domain == "" || DomainMatches(e.(*jsonx.Object).Val("domain").(string), domain) {
			out = append(out, e)
		}
	}
	res := jsonx.NewObject()
	res.Set("success", true)
	res.Set("cookies", out)
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}

// primitive is a JSON value String() turns into text without calling
// anything user-defined.
func primitive(v any) bool {
	switch v.(type) {
	case nil, bool, float64, string:
		return true
	}
	return false
}

// cookieOf is one iteration of set()'s loop: nil for an input set() skips,
// errDefer for one this port does not reproduce.
func cookieOf(raw any) (*jsonx.Object, error) {
	c, ok := jsonx.AsObject(raw)
	if !ok {
		// !c, or a primitive / array: none has name, value or domain.
		return nil, nil
	}
	name, value, domain := c.Val("name"), c.Val("value"), c.Val("domain")
	_, hasValue := c.Get("value")
	if !jsonx.Truthy(name) || !hasValue || !jsonx.Truthy(domain) {
		return nil, nil
	}
	if !primitive(name) || !primitive(value) || !primitive(domain) {
		return nil, errDefer
	}
	path := c.Val("path")
	if jsonx.Truthy(path) {
		if _, ok := path.(string); !ok {
			return nil, errDefer
		}
	} else {
		path = "/"
	}
	d := jsonx.ToString(domain)
	if !isASCII(d) {
		return nil, errDefer
	}
	sameSite := "unspecified"
	if ss, ok := c.Val("sameSite").(string); ok && (ss == "lax" || ss == "strict" || ss == "no_restriction") {
		sameSite = ss
	}
	out := jsonx.NewObject()
	out.Set("name", jsonx.ToString(name))
	out.Set("value", jsonx.ToString(value))
	out.Set("domain", d)
	out.Set("path", path)
	out.Set("secure", jsonx.Truthy(c.Val("secure")))
	out.Set("httpOnly", jsonx.Truthy(c.Val("httpOnly")))
	// c.hostOnly ?? !String(c.domain).startsWith('.')
	if h, ok := c.Get("hostOnly"); ok && h != nil {
		out.Set("hostOnly", jsonx.DeepClone(h))
	} else {
		out.Set("hostOnly", !strings.HasPrefix(d, "."))
	}
	// JSON.stringify leaves out an undefined expirationDate.
	if exp, ok := c.Val("expirationDate").(float64); ok && exp > 0 {
		out.Set("expirationDate", exp)
	}
	out.Set("sameSite", sameSite)
	return out, nil
}

func (s *Service) set(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	in, ok := httpx.JSONBody(r, body, over)
	if !ok || loneSurrogate.Match(body) {
		return errDefer
	}
	input, ok := in.Val("cookies").([]any)
	if !ok {
		res := jsonx.NewObject()
		res.Set("success", false)
		res.Set("error", "Invalid cookie format: expected an array")
		httpx.JSON(w, r, http.StatusBadRequest, res)
		return nil
	}
	// Every input is checked before the jar changes.
	cookies := make([]*jsonx.Object, 0, len(input))
	for _, raw := range input {
		c, err := cookieOf(raw)
		if err != nil {
			return err
		}
		if c != nil {
			cookies = append(cookies, c)
		}
	}
	s.mu.Lock()
	all, err := s.load()
	if err != nil {
		s.mu.Unlock()
		return err
	}
	// new Map(all.map((c, i) => [keyOf(c), i])): a repeated key keeps the
	// last index.
	index := make(map[string]int, len(all))
	for i, e := range all {
		index[keyOf(e.(*jsonx.Object))] = i
	}
	count := 0
	for _, c := range cookies {
		k := keyOf(c)
		if at, ok := index[k]; ok {
			all[at] = c
		} else {
			index[k] = len(all)
			all = append(all, c)
		}
		count++
	}
	s.cookies = all
	s.save()
	s.mu.Unlock()
	s.written(r.Context())
	res := jsonx.NewObject()
	res.Set("success", true)
	res.Set("importedCount", float64(count))
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}

func (s *Service) remove(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	domain, ok := domainQuery(r)
	if !ok {
		return errDefer
	}
	s.mu.Lock()
	all, err := s.load()
	if err != nil {
		s.mu.Unlock()
		return err
	}
	keep := []any{}
	if domain != "" {
		for _, e := range all {
			if !DomainMatches(e.(*jsonx.Object).Val("domain").(string), domain) {
				keep = append(keep, e)
			}
		}
	}
	cleared := len(all) - len(keep)
	s.cookies = keep
	s.save()
	s.mu.Unlock()
	s.written(r.Context())
	res := jsonx.NewObject()
	res.Set("success", true)
	res.Set("clearedCount", float64(cleared))
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}

// ErrDefer is returned by HeaderFor when the jar is one Node would read
// differently: the caller leaves the request to Node.
var ErrDefer = errDefer

// HeaderFor is toolCookieJar.headerFor(url) for a URL already parsed the
// WHATWG way: protocol "http:" or "https:", the lower-case hostname and the
// pathname. "" when no cookie applies.
func (s *Service) HeaderFor(protocol, host, pathname string) (string, error) {
	if protocol != "http:" && protocol != "https:" {
		return "", nil
	}
	s.mu.Lock()
	all, err := s.load()
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	now := float64(s.now().UnixMilli()) / 1000
	type sent struct {
		pair string
		plen int
	}
	var out []sent
	for _, e := range all {
		c := e.(*jsonx.Object)
		d := bare(c.Val("domain").(string))
		var hostOK bool
		if jsonx.Truthy(c.Val("hostOnly")) {
			hostOK = host == d
		} else {
			hostOK = host == d || strings.HasSuffix(host, "."+d)
		}
		if !hostOK {
			continue
		}
		if jsonx.Truthy(c.Val("secure")) && protocol != "https:" {
			continue
		}
		if exp := c.Val("expirationDate"); jsonx.Truthy(exp) && exp.(float64) <= now {
			continue
		}
		p := pathOr(c)
		prefix := p
		if !strings.HasSuffix(p, "/") {
			prefix = p + "/"
		}
		if pathname != p && !strings.HasPrefix(pathname, prefix) {
			continue
		}
		// `${c.name}=${c.value}`: a value that is not a string is coerced
		// by String(), which is not reproduced.
		v, ok := c.Val("value").(string)
		if !ok {
			return "", errDefer
		}
		out = append(out, sent{c.Val("name").(string) + "=" + v, utf16Len(p)})
	}
	// RFC 6265: longer paths first (Array.prototype.sort is stable).
	sort.SliceStable(out, func(i, j int) bool { return out[i].plen > out[j].plen })
	parts := make([]string, len(out))
	for i, o := range out {
		parts[i] = o.pair
	}
	return strings.Join(parts, "; "), nil
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}
