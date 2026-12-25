package iabstate

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/ncruces/go-sqlite3"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/store"
)

// catalog is MAC_CATALOG: source, app name, user-data dir under
// ~/Library/Application Support.
var catalog = []struct{ source, appName, sub string }{
	{"chrome", "Google Chrome", "Google/Chrome"},
	{"chrome-beta", "Google Chrome Beta", "Google/Chrome Beta"},
	{"chrome-canary", "Google Chrome Canary", "Google/Chrome Canary"},
	{"chromium", "Chromium", "Chromium"},
	{"edge", "Microsoft Edge", "Microsoft Edge"},
	{"brave", "Brave", "BraveSoftware/Brave-Browser"},
	{"arc", "Arc", "Arc/User Data"},
	{"vivaldi", "Vivaldi", "Vivaldi"},
}

func known(source any) bool {
	s, ok := source.(string)
	if !ok {
		return false
	}
	for _, c := range catalog {
		if c.source == s {
			return true
		}
	}
	return false
}

func (s *Service) goos() string {
	if s.GOOS != "" {
		return s.GOOS
	}
	return runtime.GOOS
}

func (s *Service) home() string {
	if s.Home != "" {
		return s.Home
	}
	h, _ := os.UserHomeDir()
	return h
}

// exists is fs.existsSync: stat follows links; any error is false.
func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// jsJoin is path.join: filepath.Join keeps no trailing slash, Node does.
func jsJoin(elem ...string) string {
	p := filepath.Join(elem...)
	if last := elem[len(elem)-1]; strings.HasSuffix(last, "/") && p != "/" {
		p += "/"
	}
	return p
}

func cookieDB(profile string) bool {
	return exists(jsJoin(profile, "Network", "Cookies")) || exists(jsJoin(profile, "Cookies"))
}

var profileDir = lazyre.New(`^Profile \d+$`)

// infoCache is raw?.profile?.info_cache ?? {}: its keys (Object.keys) and
// the value under each.
func infoCache(localState string) (keys []string, get func(string) any) {
	get = func(string) any { return nil }
	b, err := os.ReadFile(localState)
	if err != nil {
		return nil, get
	}
	raw, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(b)))
	if err != nil {
		return nil, get
	}
	p, ok := jsonx.AsObject(raw)
	if !ok {
		return nil, get
	}
	prof, ok := jsonx.AsObject(p.Val("profile"))
	if !ok {
		return nil, get
	}
	switch ic := prof.Val("info_cache").(type) {
	case *jsonx.Object:
		return ic.Keys(), ic.Val
	case []any:
		for i := range ic {
			keys = append(keys, strconv.Itoa(i))
		}
		return keys, func(k string) any {
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(ic) || strconv.Itoa(i) != k {
				return nil
			}
			return ic[i]
		}
	case string:
		// Object.keys of a string: one index per UTF-16 unit; its chars
		// have no name fields.
		for i := range utf16Len(ic) {
			keys = append(keys, strconv.Itoa(i))
		}
	}
	return keys, get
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

// listProfiles is listImportableProfiles.
func (s *Service) listProfiles() []any {
	out := []any{}
	if s.goos() != "darwin" {
		return out
	}
	for _, c := range catalog {
		root := jsJoin(s.home(), "Library", "Application Support", c.sub)
		if !exists(jsJoin(root, "Local State")) {
			continue
		}
		keys, get := infoCache(jsJoin(root, "Local State"))
		seen := map[string]bool{}
		var dirs []string
		add := func(d string) {
			if !seen[d] {
				seen[d] = true
				dirs = append(dirs, d)
			}
		}
		for _, k := range keys {
			add(k)
		}
		// readdirSync: libuv's scandir sorts by strcmp, as os.ReadDir does.
		if ents, err := os.ReadDir(root); err == nil {
			for _, e := range ents {
				if n := e.Name(); n == "Default" || profileDir.MatchString(n) {
					add(n)
				}
			}
		}
		for _, d := range dirs {
			pp := jsJoin(root, d)
			if !exists(pp) || !cookieDB(pp) {
				continue
			}
			info, _ := jsonx.AsObject(get(d))
			field := func(k string) any {
				if info == nil {
					return nil
				}
				return info.Val(k)
			}
			o := jsonx.NewObject()
			o.Set("id", c.source+":"+d)
			o.Set("source", c.source)
			o.Set("appName", c.appName)
			if n := field("name"); jsonx.Truthy(n) {
				o.Set("profileName", n)
			} else {
				o.Set("profileName", d)
			}
			o.Set("profileDirectoryName", d)
			o.Set("profilePath", pp)
			o.Set("rootPath", root)
			o.Set("hasCookies", true)
			if g := field("gaia_name"); jsonx.Truthy(g) {
				o.Set("gaiaName", g)
			}
			if u := field("user_name"); jsonx.Truthy(u) {
				o.Set("userName", u)
			}
			out = append(out, o)
		}
	}
	return out
}

func (s *Service) profiles(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if !bodyless(r) {
		return httpx.ErrDefer
	}
	out := jsonx.NewObject()
	out.Set("profiles", s.listProfiles())
	httpx.JSON(w, r, 200, out)
	return nil
}

// windowsEpochMicros is Chrome's 1601 epoch, in µs before 1970.
const windowsEpochMicros = 11_644_473_600_000_000

// chromeTime is chromeTimeToUnixSeconds, in doubles as JS computes it.
func chromeTime(v float64) (float64, bool) {
	if v == 0 || math.IsNaN(v) || v <= 0 {
		return 0, false
	}
	u := v - windowsEpochMicros
	if u <= 0 {
		return 0, false
	}
	return math.Floor(u / 1_000_000), true
}

func historyAnswer(w http.ResponseWriter, r *http.Request, errMsg string, entries []any) error {
	out := jsonx.NewObject()
	out.Set("success", errMsg == "")
	if errMsg != "" {
		out.Set("error", errMsg)
	}
	if entries == nil {
		entries = []any{}
	}
	out.Set("entries", entries)
	httpx.JSON(w, r, 200, out)
	return nil
}

// history is POST /api/iab/history: listHistory({ source, profilePath, limit, query }).
func (s *Service) history(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	req := jsonx.NewObject()
	if len(body) > 0 || over {
		o, ok := httpx.JSONBody(r, body, over)
		if !ok {
			return httpx.ErrDefer
		}
		req = o
	}
	if s.goos() != "darwin" {
		return historyAnswer(w, r, "Reading browser history is currently supported on macOS only.", nil)
	}
	source, present := req.Get("source")
	if !known(source) {
		str := "undefined"
		if present {
			str = jsString(source)
		}
		return historyAnswer(w, r, "Unknown browser source: "+str, nil)
	}
	pp, ok := req.Val("profilePath").(string)
	if !ok || pp == "" {
		return historyAnswer(w, r, "profilePath is required", nil)
	}
	if !filepath.IsAbs(pp) {
		return httpx.ErrDefer // joined against Node's cwd
	}
	db := jsJoin(pp, "History")
	if !exists(db) {
		return historyAnswer(w, r, "This profile has no History database.", nil)
	}
	limit := 200.0
	switch l := req.Val("limit").(type) {
	case nil:
	case float64:
		limit = math.Min(math.Max(l, 1), 5000)
		if limit != math.Trunc(limit) {
			return httpx.ErrDefer // better-sqlite3 binds a REAL: SQLite's datatype error
		}
	default:
		return httpx.ErrDefer // Math.max's coercion
	}
	var query string
	if q := req.Val("query"); jsonx.Truthy(q) {
		query = jsString(q)
	}
	entries, msg, ok := readHistory(r.Context(), db, source.(string), int64(limit), query)
	if !ok {
		return httpx.ErrDefer
	}
	if msg != "" {
		return historyAnswer(w, r, "Failed to read history: "+msg, nil)
	}
	return historyAnswer(w, r, "", entries)
}

// copyFile copies src to dst; ok false when src cannot be read as a file
// (copyFileSync's message names Node's own temp path).
func copyFile(src, dst string) (ok bool, err error) {
	in, err := os.Open(src)
	if err != nil {
		return false, err
	}
	defer in.Close()
	if st, err := in.Stat(); err != nil || !st.Mode().IsRegular() {
		return false, err
	}
	out, err := os.Create(dst)
	if err != nil {
		return false, err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return false, err
	}
	return true, out.Close()
}

// readHistory copies the History database (and its WAL sidecars) aside
// and reads the urls table. msg is SQLite's message on failure; ok false
// leaves the request to Node.
func readHistory(ctx context.Context, src, source string, limit int64, query string) (entries []any, msg string, ok bool) {
	dir, err := os.MkdirTemp("", "alma-history-")
	if err != nil {
		return nil, "", false
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, source+".db")
	if ok, err := copyFile(src, tmp); !ok || err != nil {
		return nil, "", false
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if exists(src + suffix) {
			_, _ = copyFile(src+suffix, tmp+suffix)
		}
	}
	db, err := store.OpenReadOnly(tmp)
	if err != nil {
		return nil, "", false
	}
	defer db.Close()
	where, args := "", []any{}
	if query != "" {
		where = "WHERE url LIKE ? OR title LIKE ?"
		args = append(args, "%"+query+"%", "%"+query+"%")
	}
	args = append(args, limit)
	rows, err := db.QueryContext(ctx, `SELECT url, title, visit_count, last_visit_time FROM urls `+where+` ORDER BY last_visit_time DESC LIMIT ?`, args...)
	if err != nil {
		m, ok := sqliteMessage(err)
		return nil, m, ok
	}
	defer rows.Close()
	entries = []any{}
	for rows.Next() {
		var u, title, visits, last any
		if err := rows.Scan(&u, &title, &visits, &last); err != nil {
			return nil, "", false
		}
		u, ok1 := jsValue(u)
		title, ok2 := jsValue(title)
		visits, ok3 := jsValue(visits)
		last, ok4 := jsValue(last)
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return nil, "", false
		}
		e := jsonx.NewObject()
		e.Set("url", u)
		if jsonx.Truthy(title) {
			e.Set("title", title)
		} else {
			e.Set("title", "")
		}
		e.Set("visitCount", visits)
		switch lv := last.(type) {
		case nil:
		case float64:
			if sec, ok := chromeTime(lv); ok {
				e.Set("lastVisit", sec)
			}
		default:
			return nil, "", false // JS comparison coercion on a string
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		m, ok := sqliteMessage(err)
		return nil, m, ok
	}
	return entries, "", true
}

// jsValue is what better-sqlite3 hands back for a column: integers as
// doubles (double(int64), rounding as Go's conversion does), text, null;
// BLOBs stay Node's.
func jsValue(v any) (any, bool) {
	switch x := v.(type) {
	case nil, string:
		return x, true
	case int64:
		return float64(x), true
	case float64:
		return x, true
	case bool:
		if x {
			return 1.0, true
		}
		return 0.0, true
	}
	return nil, false
}

// sqliteMessage is sqlite3_errmsg, the message better-sqlite3 throws:
// ncruces formats an *Error "sqlite3: <errstr>[: <errmsg>]", and a bare
// code "sqlite3: <errstr>" (errmsg is then errstr).
func sqliteMessage(err error) (string, bool) {
	var se *sqlite3.Error
	if errors.As(err, &se) {
		if se.Unwrap() != nil {
			return "", false
		}
		rest, ok := strings.CutPrefix(se.Error(), "sqlite3: ")
		if !ok {
			return "", false
		}
		if _, msg, found := strings.Cut(rest, ": "); found {
			return msg, true
		}
		return rest, true
	}
	var xc sqlite3.ExtendedErrorCode
	var ec sqlite3.ErrorCode
	var s string
	switch {
	case errors.As(err, &xc):
		s = xc.Error()
	case errors.As(err, &ec):
		s = ec.Error()
	default:
		return "", false
	}
	rest, ok := strings.CutPrefix(s, "sqlite3: ")
	return rest, ok && !strings.Contains(rest, ": ")
}
