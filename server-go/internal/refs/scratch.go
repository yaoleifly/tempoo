package refs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
)

// The scratch tray of electron/references/scratch.ts (「加入参考」, B21):
// create, list, delete, promote and the 60 s clock that expires rows and
// sends the one last-minutes reminder. Go is the only writer of
// scratch_references while the group is on, except the text/web promotion,
// which creates a snippet through Node's reference indexer and so is
// answered by Node.

const (
	scratchTTL         = 30 * time.Minute
	scratchRemindAhead = 3 * time.Minute
	scratchMaxText     = 50_000
	scratchMaxLabel    = 80
	scratchMaxStored   = 25 * 1024 * 1024
	scratchFetchLimit  = 20 * time.Second
	scratchSweepEvery  = 60 * time.Second
)

var scratchKinds = []string{"text", "file", "image", "web", "media"}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// isoTime is Date.prototype.toISOString.
func isoTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func (s *Service) scratchDir() string { return filepath.Join(s.DataDir, "scratch-references") }

func (s *Service) scratchDB() *sql.DB {
	if s.DataDir == "" {
		return nil
	}
	return s.db("scratch_references", "chat_messages")
}

// scratchEffect is Node's follow-up of a scratch write (cache drop and/or
// broadcast); failures are logged, as a broadcast cannot fail Node's write.
func (s *Service) scratchEffect(invalidate *string, typ string, data any) {
	if s.Effect != nil {
		if err := s.Effect(invalidate, typ, data); err != nil {
			log.Printf("[refs] scratch effect: %v", err)
		}
		return
	}
	_ = s.effect(invalidate, typ, data)
}

// ---- rows ---------------------------------------------------------------

func getScratchRow(ctx context.Context, db *sql.DB, id string) (*jsonx.Object, error) {
	rows, err := db.QueryContext(ctx, `SELECT * FROM scratch_references WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	list, err := rowsJSON(rows)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return list[0].(*jsonx.Object), nil
}

func listScratchRows(ctx context.Context, db *sql.DB) ([]*jsonx.Object, error) {
	rows, err := db.QueryContext(ctx, `SELECT * FROM scratch_references WHERE expired_at IS NULL ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	list, err := rowsJSON(rows)
	if err != nil {
		return nil, err
	}
	out := make([]*jsonx.Object, len(list))
	for i, r := range list {
		out[i] = r.(*jsonx.Object)
	}
	return out, nil
}

// updateScratchRow is updateScratchReference: SET in the patch's key order;
// the row afterwards, or nil when it is gone.
func updateScratchRow(ctx context.Context, db *sql.DB, id string, patch *jsonx.Object) (*jsonx.Object, error) {
	keys := patch.Keys()
	sets := make([]string, len(keys))
	args := make([]any, 0, len(keys)+1)
	for i, k := range keys {
		sets[i] = k + " = ?"
		args = append(args, patch.Val(k))
	}
	args = append(args, id)
	res, err := db.ExecContext(ctx, `UPDATE scratch_references SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, nil
	}
	return getScratchRow(ctx, db, id)
}

// scratchPayload is parsePayload. ok=false for a stored payload whose JSON
// holds a surrogate escape, which Go cannot hand back as JS does.
func scratchPayload(row *jsonx.Object) (any, bool) {
	raw, isStr := row.Val("payload").(string)
	if !isStr {
		return jsonx.NewObject(), true
	}
	if hasSurrogateEscape([]byte(raw)) {
		return nil, false
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return jsonx.NewObject(), true
	}
	switch v.(type) {
	case *jsonx.Object, []any:
		return v, true
	}
	return jsonx.NewObject(), true
}

// payloadField reads a property of a parsed payload (an array has none of
// the payload's names).
func payloadField(p any, k string) any {
	if o, ok := p.(*jsonx.Object); ok {
		return o.Val(k)
	}
	return nil
}

func scratchKind(v any) string {
	if k, ok := v.(string); ok {
		for _, x := range scratchKinds {
			if x == k {
				return k
			}
		}
	}
	return "text"
}

// toScratch is toScratchReference.
func toScratch(row *jsonx.Object) (*jsonx.Object, bool) {
	id, isStr := row.Val("id").(string)
	payload, ok := scratchPayload(row)
	if !isStr || !ok {
		return nil, false
	}
	cited := row.Val("cited_at")
	return obj(
		"id", id,
		"uri", FormatURI("scratch", id),
		"kind", scratchKind(row.Val("kind")),
		"label", row.Val("label"),
		"payload", payload,
		"threadId", row.Val("thread_id"),
		"workspaceId", row.Val("workspace_id"),
		"createdAt", row.Val("created_at"),
		"expiresAt", row.Val("expires_at"),
		"expiredAt", row.Val("expired_at"),
		"promotedUri", row.Val("promoted_uri"),
		"citedAt", cited,
	), true
}

// isScratchCited is isCited. Uses the indexed `reference_links(to_uri)` table
// (~0.03 ms vs ~450 ms full-table scan of chat_messages), falling back to a
// time-bounded chat_messages scan only if reference_links_backfill_v1 hasn't run.
func isScratchCited(ctx context.Context, db *sql.DB, row *jsonx.Object) (bool, error) {
	if jsonx.Truthy(row.Val("cited_at")) {
		return true, nil
	}
	id, _ := row.Val("id").(string)
	uri := FormatURI("scratch", id)
	var one int
	if err := db.QueryRowContext(ctx, `SELECT 1 FROM reference_links WHERE to_uri = ? LIMIT 1`, uri).Scan(&one); err == nil {
		return true, nil
	} else if errors.Is(err, sql.ErrNoRows) {
		var bf int
		if bfErr := db.QueryRowContext(ctx, `SELECT 1 FROM migrations WHERE name = 'reference_links_backfill_v1' LIMIT 1`).Scan(&bf); bfErr == nil {
			return false, nil
		}
	}
	like := "%" + strings.NewReplacer(`%`, `\%`, `_`, `\_`, `\`, `\\`).Replace(uri) + "%"
	if createdAt, ok := row.Val("created_at").(string); ok && createdAt != "" {
		err := db.QueryRowContext(ctx, `SELECT 1 FROM chat_messages WHERE created_at >= ? AND message LIKE ? ESCAPE '\' LIMIT 1`, createdAt, like).Scan(&one)
		if err == nil {
			return true, nil
		}
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		// Minimal unit-test schemas without chat_messages.created_at fall through below.
	}
	err := db.QueryRowContext(ctx, `SELECT 1 FROM chat_messages WHERE message LIKE ? ESCAPE '\' LIMIT 1`, like).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// copyPath is parsePayload(row).path; ok=false when it is set but not a
// string (Node's startsWith would throw).
func copyPath(row *jsonx.Object) (string, bool) {
	p, ok := scratchPayload(row)
	if !ok {
		return "", false
	}
	v := payloadField(p, "path")
	if !jsonx.Truthy(v) {
		return "", true
	}
	str, isStr := v.(string)
	return str, isStr
}

// removeCopy drops a stored copy inside the scratch store; errors are
// swallowed, as in Node.
func (s *Service) removeCopy(p string) {
	if p == "" || !strings.HasPrefix(p, s.scratchDir()) {
		return
	}
	_ = os.RemoveAll(p)
}

// retireScratch is retireScratchReference.
func (s *Service) retireScratch(ctx context.Context, db *sql.DB, row *jsonx.Object, now time.Time, hard bool) (*jsonx.Object, error) {
	at := isoTime(now)
	id, _ := row.Val("id").(string)
	cited, err := isScratchCited(ctx, db, row)
	if err != nil {
		return nil, err
	}
	if cited {
		c := row.Val("cited_at")
		if c == nil {
			c = at
		}
		return updateScratchRow(ctx, db, id, obj("expired_at", at, "cited_at", c))
	}
	p, ok := copyPath(row)
	if !ok {
		return nil, errors.New("refs: scratch payload path is not a string")
	}
	s.removeCopy(p)
	if hard {
		_, err := db.ExecContext(ctx, `DELETE FROM scratch_references WHERE id = ?`, id)
		return nil, err
	}
	return updateScratchRow(ctx, db, id, obj("expired_at", at, "payload", "{}"))
}

// ---- JS string helpers ----------------------------------------------------

// slice16 is String.prototype.slice(0, n) by UTF-16 units; a surrogate pair
// it cuts becomes U+FFFD, which is what the lone half turns into once
// better-sqlite3 stores it. cut reports that a pair was cut.
func slice16(s string, n int) (out string, cut bool) {
	units := 0
	for i, r := range s {
		w := utf16.RuneLen(r)
		if w < 0 {
			w = 1
		}
		if units+w > n {
			if units < n {
				return s[:i] + "�", true
			}
			return s[:i], false
		}
		units += w
	}
	return s, false
}

func len16(s string) int {
	n := 0
	for _, r := range s {
		if utf16.RuneLen(r) == 2 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// collapseSpace is .replace(/\s+/g, ' ').
func collapseSpace(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		if jsonx.IsJSSpace(r) {
			if !in {
				b.WriteByte(' ')
			}
			in = true
			continue
		}
		in = false
		b.WriteRune(r)
	}
	return b.String()
}

func trimEndJS(s string) string { return strings.TrimRightFunc(s, jsonx.IsJSSpace) }

// normalizeLabel is normalizeLabel.
func normalizeLabel(raw, fallback string) string {
	label := jsonx.TrimJS(collapseSpace(raw))
	if label == "" {
		label = jsonx.TrimJS(collapseSpace(fallback))
	}
	if label == "" {
		label = "reference"
	}
	if len16(label) > scratchMaxLabel {
		head, _ := slice16(label, scratchMaxLabel-1)
		label = trimEndJS(head) + "…"
	}
	return label
}

// clipText is `text.length > MAX_TEXT_CHARS ? text.slice(0, MAX) : text`;
// ok=false when the cut splits a surrogate pair (Node would store the lone
// half as a \u escape that Go cannot hand back).
func clipText(text string) (string, bool) {
	if len16(text) <= scratchMaxText {
		return text, true
	}
	out, cut := slice16(text, scratchMaxText)
	return out, !cut
}

// winPaths: Node's path module is path.win32 on Windows, where '\\'
// separates too.
var winPaths = runtime.GOOS == "windows"

func isSep(c byte) bool { return c == '/' || winPaths && c == '\\' }

// posixExtname is path.extname.
func posixExtname(p string) string {
	startDot, startPart, end := -1, 0, -1
	matchedSlash := true
	preDotState := 0
	for i := len(p) - 1; i >= 0; i-- {
		c := p[i]
		if isSep(c) {
			if !matchedSlash {
				startPart = i + 1
				break
			}
			continue
		}
		if end == -1 {
			matchedSlash = false
			end = i + 1
		}
		if c == '.' {
			if startDot == -1 {
				startDot = i
			} else if preDotState != 1 {
				preDotState = 1
			}
		} else if startDot != -1 {
			preDotState = -1
		}
	}
	if startDot == -1 || end == -1 || preDotState == 0 || (preDotState == 1 && startDot == end-1 && startDot == startPart+1) {
		return ""
	}
	return p[startDot:end]
}

// posixBasename is path.basename(p).
func posixBasename(p string) string {
	end := len(p)
	for end > 0 && isSep(p[end-1]) {
		end--
	}
	p = p[:end]
	for i := len(p) - 1; i >= 0; i-- {
		if isSep(p[i]) {
			return p[i+1:]
		}
	}
	return p
}

// lowerExt is .toLowerCase() of an extension; ok=false outside ASCII,
// where JS and Go case mappings can differ.
func lowerExt(e string) (string, bool) {
	for i := 0; i < len(e); i++ {
		if e[i] >= utf8.RuneSelf {
			return "", false
		}
	}
	return strings.ToLower(e), true
}

var (
	schemeRe    = lazyre.New(`^[A-Za-z][A-Za-z0-9+.\-]*:`)
	userinfoRe  = lazyre.New(`^[A-Za-z0-9._~!$&'()*+,;=:\-]*$`)
	hostRe      = lazyre.New(`^[A-Za-z0-9.\-]+$`)
	ipv4Re      = lazyre.New(`^(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])(\.(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])){3}$`)
	numericLast = lazyre.New(`^([0-9]+|0[xX][0-9A-Fa-f]*)$`)
)

var specialSchemes = map[string]bool{"http": true, "https": true, "ws": true, "wss": true, "ftp": true, "file": true}

// encodeSet percent-encodes, as the URL parser does, the bytes of the path
// (special) or C0-control (opaque path) percent-encode set.
func encodeSet(s string, path bool) string {
	const hexd = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c > 0x7e || path && strings.IndexByte(" \"#<>?`{}", c) >= 0 {
			b.WriteByte('%')
			b.WriteByte(hexd[c>>4])
			b.WriteByte(hexd[c&15])
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// urlPathname is `new URL(u).pathname`: parsed=false where the constructor
// throws, ok=false for inputs whose WHATWG parse this port does not
// reproduce (the caller leaves those requests to Node).
func urlPathname(u string) (pathname string, parsed, ok bool) {
	for i := 0; i < len(u); i++ {
		if u[i] < 0x20 {
			return "", false, false // tab/newline removal, C0 stripping
		}
	}
	m := schemeRe.FindString(u)
	if m == "" {
		return "", false, true // relative without a base: throws
	}
	scheme := strings.ToLower(m[:len(m)-1])
	rest := u[len(m):]
	if !specialSchemes[scheme] {
		if strings.HasPrefix(rest, "/") {
			return "", false, false
		}
		if i := strings.IndexAny(rest, "?#"); i >= 0 {
			rest = rest[:i]
		}
		return encodeSet(rest, false), true, true
	}
	rest = strings.ReplaceAll(rest, `\`, "/")
	if !strings.HasPrefix(rest, "//") {
		return "", false, false
	}
	rest = rest[2:]
	authEnd := strings.IndexAny(rest, "/?#")
	if authEnd < 0 {
		authEnd = len(rest)
	}
	auth, tail := rest[:authEnd], rest[authEnd:]
	if i := strings.IndexAny(tail, "?#"); i >= 0 {
		tail = tail[:i]
	}
	host := auth
	if i := strings.LastIndexByte(auth, '@'); i >= 0 {
		if !userinfoRe.MatchString(auth[:i]) {
			return "", false, false
		}
		host = auth[i+1:]
	}
	if i := strings.LastIndexByte(host, ':'); i >= 0 {
		port := host[i+1:]
		host = host[:i]
		for j := 0; j < len(port); j++ {
			if port[j] < '0' || port[j] > '9' {
				return "", false, false
			}
		}
		if n, err := strconv.Atoi(port); port != "" && (err != nil || n > 65535) {
			return "", false, false
		}
		if scheme == "file" {
			return "", false, false
		}
	}
	if host == "" {
		if scheme != "file" {
			return "", false, true // a special URL needs a host: throws
		}
	} else {
		if !hostRe.MatchString(host) {
			return "", false, false
		}
		labels := strings.Split(strings.TrimSuffix(host, "."), ".")
		for _, l := range labels {
			if l == "" || strings.HasPrefix(strings.ToLower(l), "xn--") {
				return "", false, false
			}
		}
		if numericLast.MatchString(labels[len(labels)-1]) && !ipv4Re.MatchString(strings.TrimSuffix(host, ".")) {
			return "", false, false
		}
	}
	if tail == "" {
		tail = "/"
	}
	for _, seg := range strings.Split(tail, "/") {
		switch strings.ToLower(seg) {
		case ".", "..", "%2e", ".%2e", "%2e.", "%2e%2e":
			return "", false, false
		}
	}
	return encodeSet(tail, true), true, true
}

var byMime = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp", "image/svg+xml": ".svg"}

// extensionFor is extensionFor; ok=false where the request is left to Node.
func extensionFor(u, filename, mediaType string) (string, bool) {
	if filename != "" {
		if e := posixExtname(filename); e != "" {
			return lowerExt(e)
		}
	}
	p, parsed, ok := urlPathname(u)
	if !ok {
		return "", false
	}
	if !parsed {
		p = u
	}
	if e := posixExtname(p); e != "" && len16(e) <= 6 {
		return lowerExt(e)
	}
	return byMime[mediaType], true
}

// ---- the copy store --------------------------------------------------------

var dataURLRe = lazyre.New(`(?s)^data:([^;,]+)?(;base64)?,(.*)$`)

type storedCopy struct{ path, mediaType string }

// planDataURL decodes a data: URL as storeCopy does: valid=false where
// Node makes no copy, ok=false where its lenient base64 decoder could
// read the text differently (the request is left to Node).
func planDataURL(u string) (data []byte, mediaType string, valid, ok bool) {
	m := dataURLRe.FindStringSubmatch(u)
	if m == nil {
		return nil, "", false, true
	}
	if m[2] != "" {
		b, err := base64.StdEncoding.DecodeString(m[3])
		if err != nil {
			b, err = base64.RawStdEncoding.DecodeString(m[3])
		}
		if err != nil {
			return nil, "", false, false // Buffer.from's lenient base64
		}
		return b, m[1], true, true
	}
	d, err := url.PathUnescape(m[3])
	if err != nil || !utf8.ValidString(d) {
		return nil, "", false, true // decodeURIComponent throws: no copy
	}
	return []byte(d), m[1], true, true
}

var httpRe = lazyre.New(`(?i)^https?://`)

// storeCopy is storeCopy; nil when no copy could be made.
func (s *Service) storeCopy(ctx context.Context, id, u, ext, mediaType string) *storedCopy {
	dir := s.scratchDir()
	target := filepath.Join(dir, id+ext)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil
	}
	if strings.HasPrefix(u, "data:") {
		data, mt, valid, _ := planDataURL(u)
		if !valid || len(data) > scratchMaxStored {
			return nil
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return nil
		}
		if mt == "" {
			mt = mediaType
		}
		return &storedCopy{target, mt}
	}
	source := u
	if strings.HasPrefix(source, "file://") {
		p, parsed, _ := urlPathname(source)
		if !parsed {
			return nil
		}
		d, err := url.PathUnescape(p)
		if err != nil || !utf8.ValidString(d) {
			return nil
		}
		source = d
	}
	if filepath.IsAbs(source) {
		st, err := os.Stat(source)
		if err != nil || !st.Mode().IsRegular() || st.Size() > scratchMaxStored {
			return nil
		}
		if copyFile(source, target, st.Mode().Perm()) != nil {
			return nil
		}
		return &storedCopy{target, mediaType}
	}
	if httpRe.MatchString(source) {
		return s.fetchCopy(ctx, source, target, mediaType)
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// fetchCopy is storeCopy's fetch(): Node's global dispatcher (the stored
// proxy settings) with a 20 s budget for headers and body.
func (s *Service) fetchCopy(ctx context.Context, source, target, mediaType string) *storedCopy {
	client := s.HTTP
	if client == nil {
		client = providers.GlobalClient(s.DB)
	}
	ctx, cancel := context.WithTimeout(ctx, scratchFetchLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil
	}
	res, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil
	}
	if cl := res.Header.Get("Content-Length"); cl != "" && jsonx.StringToNumber(cl) > scratchMaxStored {
		return nil
	}
	buf, err := io.ReadAll(io.LimitReader(res.Body, scratchMaxStored+1))
	if err != nil || len(buf) > scratchMaxStored {
		return nil
	}
	if os.WriteFile(target, buf, 0o644) != nil {
		return nil
	}
	mt, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	if mt == "" {
		mt = mediaType
	}
	return &storedCopy{target, mt}
}

// ---- routes ---------------------------------------------------------------

func newScratchID() string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return "scr-" + hex.EncodeToString(b)
}

// optString reads a field Node uses as a string after `?? ”`: nullish is
// "", a string is itself, anything else makes Node throw a TypeError
// (ok=false: Node answers).
func optString(o *jsonx.Object, k string) (string, bool) {
	switch v := o.Val(k).(type) {
	case nil:
		return "", true
	case string:
		return v, true
	}
	return "", false
}

// truthyString reads `x || undefined` of a field later used as a string.
func truthyString(o *jsonx.Object, k string) (string, bool) {
	v := o.Val(k)
	if !jsonx.Truthy(v) {
		return "", true
	}
	s, ok := v.(string)
	return s, ok
}

// GET /api/refs/scratch
func (s *Service) listScratch(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.scratchDB()
	if db == nil {
		return errDefer
	}
	rows, err := listScratchRows(r.Context(), db)
	if err != nil {
		return errDefer
	}
	items := make([]any, 0, len(rows))
	for _, row := range rows {
		ref, ok := toScratch(row)
		if !ok {
			return errDefer
		}
		items = append(items, ref)
	}
	httpx.JSON(w, r, 200, obj("items", items))
	return nil
}

// POST /api/refs/scratch
func (s *Service) createScratch(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := httpx.JSONBody(r, body, over)
	if !ok || hasSurrogateEscape(body) {
		return errDefer
	}
	if !jsonx.Truthy(b.Val("kind")) || !jsonx.Truthy(b.Val("payload")) {
		httpx.Error(w, r, 400, "kind and payload are required")
		return nil
	}
	db := s.scratchDB()
	if db == nil {
		return errDefer
	}
	var kind string
	switch k := b.Val("kind").(type) {
	case string:
		kind = k
	case float64:
		kind = jsonx.FormatNumber(k)
	default:
		return errDefer
	}
	if !slices.Contains(scratchKinds, kind) {
		httpx.Error(w, r, 400, `Unknown scratch kind "`+kind+`"`)
		return nil
	}
	rawLabel, ok := optString(b, "label")
	if !ok {
		return errDefer
	}
	threadID, workspaceID := b.Val("threadId"), b.Val("workspaceId")
	for _, v := range []any{threadID, workspaceID} {
		if _, isStr := v.(string); v != nil && !isStr {
			return errDefer // better-sqlite3 binds numbers and rejects the rest
		}
	}
	in, isObj := b.Val("payload").(*jsonx.Object)
	if !isObj {
		in = jsonx.NewObject() // a primitive or an array has none of the payload's fields
	}
	fail := func(msg string) error {
		httpx.Error(w, r, 400, msg)
		return nil
	}
	id := newScratchID()
	payload := jsonx.NewObject()
	var fallback string
	switch kind {
	case "text":
		raw, ok := optString(in, "text")
		if !ok {
			return errDefer
		}
		text := jsonx.TrimJS(strings.ReplaceAll(raw, "\r\n", "\n"))
		if text == "" {
			return fail("Nothing to add: the text is empty")
		}
		clipped, ok := clipText(text)
		if !ok {
			return errDefer
		}
		payload.Set("text", clipped)
		if v := in.Val("url"); jsonx.Truthy(v) {
			payload.Set("url", v)
		}
		if v := in.Val("title"); jsonx.Truthy(v) {
			payload.Set("title", v)
		}
		first, _, _ := strings.Cut(text, "\n")
		fallback, _ = slice16(first, 40)
	case "web":
		rawURL, ok1 := optString(in, "url")
		rawTitle, ok2 := optString(in, "title")
		rawText, ok3 := optString(in, "text")
		if !ok1 || !ok2 || !ok3 {
			return errDefer
		}
		u := jsonx.TrimJS(rawURL)
		if !httpRe.MatchString(u) {
			return fail("A web reference needs an http(s) URL")
		}
		payload.Set("url", u)
		if t := jsonx.TrimJS(rawTitle); t != "" {
			payload.Set("title", t)
		}
		text := jsonx.TrimJS(strings.ReplaceAll(rawText, "\r\n", "\n"))
		clipped, ok := clipText(text)
		if !ok {
			return errDefer
		}
		if clipped != "" {
			payload.Set("text", clipped)
		}
		if t, _ := payload.Val("title").(string); t != "" {
			fallback = t
		} else {
			fallback = u
		}
	case "file":
		v := in.Val("fileUri")
		var canon, k string
		valid := false
		if jsonx.Truthy(v) {
			fu, isStr := v.(string)
			if !isStr {
				return errDefer
			}
			canon, k, valid = ParseURI(fu)
		}
		if !valid || k != "file" {
			return fail("A file reference needs an alma://file URI")
		}
		payload.Set("fileUri", canon)
		parts := strings.Split(strings.TrimPrefix(canon, scheme+"file/"), "/")
		fallback = decodeSegment(parts[len(parts)-1])
	case "image", "media":
		rawURL, ok1 := optString(in, "url")
		filename, ok2 := truthyString(in, "filename")
		mediaType, ok3 := truthyString(in, "mediaType")
		if !ok1 || !ok2 || !ok3 {
			return errDefer
		}
		u := jsonx.TrimJS(rawURL)
		if u == "" {
			return fail("An image/media reference needs a URL or path")
		}
		ext, ok := extensionFor(u, filename, mediaType)
		if !ok {
			return errDefer
		}
		if strings.HasPrefix(u, "data:") {
			if _, _, _, ok := planDataURL(u); !ok {
				return errDefer
			}
		}
		if filename != "" {
			fallback = filename
		} else {
			p, parsed, _ := urlPathname(u)
			if !parsed {
				p = u
			}
			if fallback = posixBasename(p); fallback == "" {
				fallback = u
			}
		}
		payload.Set("url", u)
		if filename != "" {
			payload.Set("filename", filename)
		}
		if mediaType != "" {
			payload.Set("mediaType", mediaType)
		}
		if c := s.storeCopy(r.Context(), id, u, ext, mediaType); c != nil {
			// Node's `payload.mediaType = … || undefined` reserved the
			// key's place before path, so it is set first here.
			if c.mediaType != "" {
				payload.Set("mediaType", c.mediaType)
			}
			payload.Set("path", c.path)
		}
	}
	label := normalizeLabel(rawLabel, fallback)
	now := s.now()
	s.scratchMu.Lock()
	_, err := db.ExecContext(r.Context(),
		`INSERT INTO scratch_references (id, kind, label, payload, thread_id, workspace_id, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, kind, label, jsonx.MarshalString(payload), threadID, workspaceID, isoTime(s.now()), isoTime(now.Add(scratchTTL)))
	var row *jsonx.Object
	if err == nil {
		row, err = getScratchRow(r.Context(), db, id)
	}
	s.scratchMu.Unlock()
	if err != nil || row == nil {
		if err == nil {
			err = errors.New("scratch row vanished")
		}
		httpx.Error(w, r, 400, err.Error())
		return nil
	}
	ref, ok := toScratch(row)
	if !ok {
		httpx.Error(w, r, 400, "scratch row unreadable")
		return nil
	}
	s.scratchEffect(nil, "scratch_refs_changed", obj("reason", "created", "ids", []any{id}))
	httpx.JSON(w, r, 200, ref)
	return nil
}

// DELETE /api/refs/scratch/:id
func (s *Service) deleteScratch(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	id := router.Param(r, "id")
	db := s.scratchDB()
	if db == nil {
		return errDefer
	}
	s.scratchMu.Lock()
	defer s.scratchMu.Unlock()
	row, err := getScratchRow(r.Context(), db, id)
	if err != nil {
		return errDefer
	}
	if row == nil {
		httpx.JSON(w, r, 200, obj("ok", false))
		return nil
	}
	if _, ok := copyPath(row); !ok {
		return errDefer
	}
	if _, err := s.retireScratch(r.Context(), db, row, s.now(), true); err != nil {
		httpx.Error(w, r, 500, err.Error())
		return nil
	}
	uri := FormatURI("scratch", id)
	s.scratchEffect(&uri, "scratch_refs_changed", obj("reason", "deleted", "ids", []any{id}))
	httpx.JSON(w, r, 200, obj("ok", true))
	return nil
}

// POST /api/refs/scratch/:id/promote: a file keeps its file URI, a stored
// image/media copy keeps its own, and a text or web reference becomes a
// snippet of its thread (or the body's) — createSnippetReference here too.
func (s *Service) promoteScratch(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	var bodyThread any // str(req.body?.threadId)
	if len(body) > 0 || over {
		b, ok := httpx.JSONBody(r, body, over)
		if !ok || hasSurrogateEscape(body) {
			return errDefer
		}
		if t, isStr := bstr(b.Val("threadId")); isStr {
			bodyThread = t
		}
	}
	id := router.Param(r, "id")
	db := s.scratchDB()
	if db == nil {
		return errDefer
	}
	s.scratchMu.Lock()
	defer s.scratchMu.Unlock()
	row, err := getScratchRow(r.Context(), db, id)
	if err != nil {
		return errDefer
	}
	if row == nil {
		httpx.Error(w, r, 400, "Reference not found")
		return nil
	}
	if jsonx.Truthy(row.Val("expired_at")) && !jsonx.Truthy(row.Val("cited_at")) {
		httpx.Error(w, r, 400, "This reference has expired")
		return nil
	}
	ref, ok := toScratch(row)
	if !ok {
		return errDefer
	}
	label := ref.Val("label")
	promoted := ref.Val("promotedUri")
	var invalidate *string
	if !jsonx.Truthy(promoted) {
		payload := ref.Val("payload")
		selfURI := ref.Val("uri").(string)
		patch := jsonx.NewObject()
		switch ref.Val("kind") {
		case "file":
			fu, isStr := payloadField(payload, "fileUri").(string)
			if !isStr {
				return errDefer
			}
			patch.Set("promoted_uri", fu)
			promoted = fu
		case "image", "media":
			if !jsonx.Truthy(payloadField(payload, "path")) {
				httpx.Error(w, r, 400, "No stored copy to keep — add it again from its file")
				return nil
			}
			patch.Set("promoted_uri", selfURI)
			patch.Set("expires_at", nil) // a kept copy is the object itself
			promoted = selfURI
		case "text", "web":
			thread, _ := ref.Val("threadId").(string)
			if thread == "" {
				thread, _ = bodyThread.(string)
			}
			if thread == "" {
				httpx.Error(w, r, 400, "Open a conversation first: a kept passage becomes a snippet of that conversation")
				return nil
			}
			pick := func(k string) (string, bool) { // a template literal's ${…}
				switch v := payloadField(payload, k).(type) {
				case nil:
					return "", true
				case string:
					return v, true
				}
				return "", false
			}
			u, uok := pick("url")
			t, tok := pick("title")
			txt, xok := pick("text")
			if !uok || !tok || !xok {
				return errDefer
			}
			source := ""
			if u != "" {
				if t != "" {
					source = "Source: " + t + " — " + u + "\n\n"
				} else {
					source = "Source: " + u + "\n\n"
				}
			}
			if jsonx.TrimJS(source+txt) == "" {
				httpx.Error(w, r, 400, "Nothing to keep: the reference has no text")
				return nil
			}
			text, msg := snippetText(source + txt)
			if msg != "" {
				httpx.Error(w, r, 400, msg)
				return nil
			}
			title, msg := normalizeSnippetTitle(label)
			if msg != "" {
				httpx.Error(w, r, 400, msg)
				return nil
			}
			sdb := s.db("reference_snippets", "reference_links")
			if sdb == nil {
				return errDefer
			}
			su, _, _, _ := insertSnippet(r.Context(), sdb, thread, nil, nil, text, title)
			if su == "" {
				return errDefer
			}
			patch.Set("promoted_uri", su)
			promoted = su
		default:
			return errDefer
		}
		updated, err := updateScratchRow(r.Context(), db, id, patch)
		if err != nil || updated == nil {
			httpx.Error(w, r, 400, "Reference not found")
			return nil
		}
		if ref, ok = toScratch(updated); !ok {
			httpx.Error(w, r, 400, "scratch row unreadable")
			return nil
		}
		invalidate = &selfURI
	}
	s.scratchEffect(invalidate, "scratch_refs_changed", obj("reason", "promoted", "ids", []any{id}))
	if pu, _ := promoted.(string); strings.HasPrefix(pu, "alma://snippet/") {
		thread := ref.Val("threadId")
		if thread == nil {
			thread = bodyThread
		}
		s.scratchEffect(nil, "reference_snippet_created", obj("uri", pu, "id", strings.TrimPrefix(pu, "alma://snippet/"), "threadId", thread))
	}
	httpx.JSON(w, r, 200, obj("uri", promoted, "label", label, "scratch", ref))
	return nil
}

// ---- the clock --------------------------------------------------------------

// SweepScratch is sweepScratchReferences plus the broadcasts of api.ts's
// sweep(): expire what is due, remind what enters its last three minutes.
func (s *Service) SweepScratch(ctx context.Context) error {
	db := s.scratchDB()
	if db == nil {
		return nil
	}
	s.scratchMu.Lock()
	defer s.scratchMu.Unlock()
	now := s.now()
	rows, err := listScratchRows(ctx, db)
	if err != nil {
		return err
	}
	var expired []any
	var expiring []*jsonx.Object
	for _, row := range rows {
		raw, isStr := row.Val("expires_at").(string)
		if !isStr || raw == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			continue
		}
		id, _ := row.Val("id").(string)
		if !at.After(now) {
			updated, err := s.retireScratch(ctx, db, row, now, false)
			if err != nil {
				return err
			}
			uri := FormatURI("scratch", id)
			s.scratchEffect(&uri, "", nil)
			if updated != nil {
				expired = append(expired, updated.Val("id"))
			}
		} else if at.Sub(now) <= scratchRemindAhead && !jsonx.Truthy(row.Val("reminded_at")) {
			updated, err := updateScratchRow(ctx, db, id, obj("reminded_at", isoTime(now)))
			if err != nil {
				return err
			}
			if updated != nil {
				expiring = append(expiring, updated)
			}
		}
	}
	if len(expired) > 0 {
		s.scratchEffect(nil, "scratch_refs_changed", obj("reason", "expired", "ids", expired))
	}
	for _, r := range expiring {
		s.scratchEffect(nil, "scratch_ref_expiring", obj("id", r.Val("id"), "label", r.Val("label"), "kind", scratchKind(r.Val("kind")), "expiresAt", r.Val("expires_at")))
	}
	return nil
}

// RunScratchClock is api.ts's clock: one sweep now (once ready returns),
// then one a minute until ctx ends. It runs only while the group is on;
// Node's own clock is then off (ALMA_GO_REFS_URL).
func (s *Service) RunScratchClock(ctx context.Context, ready func(context.Context) error, every time.Duration) {
	if ready != nil && ready(ctx) != nil {
		return
	}
	if every <= 0 {
		every = scratchSweepEvery
	}
	sweep := func() {
		if err := s.SweepScratch(ctx); err != nil && ctx.Err() == nil {
			log.Printf("[References] scratch sweep failed: %v", err)
		}
	}
	sweep()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sweep()
		}
	}
}
