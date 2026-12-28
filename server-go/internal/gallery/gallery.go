// Package gallery is the Go port of GET /api/gallery/images and GET
// /api/gallery/images/:id (getGalleryImages / getGalleryImageById in
// electron/server.ts) over the gallery_images index, and of the removals
// DELETE /api/gallery/images[/:id] (clearGalleryImages /
// deleteGalleryImage: hideGalleryImage / clearGalleryImages in
// database-sqlite.ts).
//
// Node backfills that index once, synchronously, when it opens the
// database (ensureGalleryCacheReady), before Go's DB handle exists; after
// that its reads are plain table reads, which these are. The index rows
// themselves are written by Node's message writes.
//
// RegisterCache serves the binaries under /api/gallery/cache, Node's
// express.static(galleryCacheDir, { maxAge: '1d' }), for a plain GET/HEAD
// of an existing image file; anything else falls back to Node.
package gallery

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/chatpic"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/team"
)

// Group is the route group's kill-switch name.
const Group = "gallery"

// Register adds the group's Go routes, in Node's order.
func Register(r *router.Registry, db func() *sql.DB) {
	s := &service{db: db}
	r.Handle(http.MethodGet, "/api/gallery/images", Group, false, s.list)
	r.Handle(http.MethodGet, "/api/gallery/images/:id", Group, false, s.byID)
	r.Handle(http.MethodDelete, "/api/gallery/images", Group, false, s.clear)
	r.Handle(http.MethodDelete, "/api/gallery/images/:id", Group, false, s.remove)
}

type service struct{ db func() *sql.DB }

// RegisterCache adds GET /api/gallery/cache/{*path} over
// <dataDir>/gallery_cache.
func RegisterCache(r *router.Registry, dataDir string) {
	root := ""
	if dataDir != "" {
		root = filepath.Join(dataDir, "gallery_cache")
	}
	r.Handle(http.MethodGet, "/api/gallery/cache/{*path}", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		rel, ok := cacheRel(r)
		if !ok {
			return httpx.ErrDefer
		}
		if whole := Joined(root, rel); whole != "" {
			rel = whole
		}
		if root != "" && chatpic.Serve(w, r, filepath.Join(root, filepath.FromSlash(rel)), "public, max-age=86400") {
			return nil
		}
		return team.SendStatic(w, r, root, rel, httpx.Common, "public, max-age=86400")
	})
}

// cacheRel is the file path below the mount for a request serve-static
// answers like a file read (validators and ranges as team.SendStatic
// answers them), from a raw path with nothing to decode or normalize (no '%', backslash, colon,
// empty, dot or dot-leading segment, no trailing slash).
func cacheRel(r *http.Request) (string, bool) {
	// G234: send's 304 is team.SendStatic's; a precondition or a range it
	// would answer otherwise is deferred there.
	if team.Conditional(r) && httpx.ConditionalInNode() {
		return "", false
	}
	raw := r.RequestURI
	if i := strings.IndexByte(raw, '?'); i >= 0 {
		raw = raw[:i]
	}
	const mount = "/api/gallery/cache/"
	if len(raw) <= len(mount) || !strings.EqualFold(raw[:len(mount)], mount) {
		return "", false
	}
	rel := raw[len(mount):]
	if strings.ContainsAny(rel, "%\\:") || strings.HasSuffix(rel, "/") {
		return "", false
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg[0] == '.' {
			return "", false
		}
		for i := 0; i < len(seg); i++ {
			if c := seg[i]; c < 0x21 || c >= 0x7f {
				return "", false
			}
		}
	}
	return rel, true
}

func (s *service) handle() (*sql.DB, error) {
	if s.db == nil || s.db() == nil {
		return nil, httpx.ErrDefer
	}
	return s.db(), nil
}

const cols = `"id", "message_id", "thread_id", "thread_title", "part_index", "media_type", "filename", "width", "height", "aspect_ratio", "file_path", "created_at"`

var keys = []string{"id", "messageId", "threadId", "threadTitle", "partIndex", "mediaType", "filename", "width", "height", "aspectRatio", "filePath", "createdAt"}

// scanRow is the GalleryImageRecord mapping of a better-sqlite3 row.
func scanRow(rows interface{ Scan(...any) error }) (*jsonx.Object, error) {
	vals := make([]any, len(keys))
	ptrs := make([]any, len(keys))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, err
	}
	o := jsonx.NewObject()
	for i, k := range keys {
		switch x := vals[i].(type) {
		case nil, string, float64:
			o.Set(k, x)
		case int64:
			if x > 1<<53 || x < -(1<<53) {
				return nil, httpx.ErrDefer
			}
			o.Set(k, float64(x))
		default: // a BLOB (a Buffer in Node)
			return nil, httpx.ErrDefer
		}
	}
	return o, nil
}

// staticURL is toStaticUrl(filePath): the /api/gallery/cache URL of a
// file that exists, "" for none. ok=false when Node's answer is not
// reproduced (no Host header, a path whose basename differs).
func staticURL(r *http.Request, filePath any) (string, bool) {
	p, isStr := filePath.(string)
	if filePath != nil && !isStr {
		return "", false
	}
	if p == "" {
		return "", true
	}
	if _, err := os.Stat(p); err != nil {
		return "", true
	}
	if r.Host == "" || r.TLS != nil {
		return "", false
	}
	base := filepath.Base(p)
	if base == "." || strings.ContainsAny(base, `/\`) {
		return "", false
	}
	return "http://" + r.Host + "/api/gallery/cache/" + base, true
}

// queryInt is `q[key] ? parseInt(q[key], 10) : def` for the values this
// port reads exactly (absent, empty, or plain digits).
func queryInt(q url.Values, key string) (n int64, present, ok bool) {
	vals, has := q[key]
	if !has {
		return 0, false, true
	}
	if len(vals) != 1 {
		return 0, false, false
	}
	v := vals[0]
	if v == "" {
		return 0, false, true
	}
	if len(v) > 15 {
		return 0, false, false
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return 0, false, false
		}
		n = n*10 + int64(c-'0')
	}
	return n, true, true
}

func (s *service) list(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return httpx.ErrDefer
	}
	limit, paged, ok1 := queryInt(q, "limit")
	offset, _, ok2 := queryInt(q, "offset")
	if !ok1 || !ok2 {
		return httpx.ErrDefer
	}
	db, err := s.handle()
	if err != nil {
		return err
	}
	stmt := `SELECT ` + cols + ` FROM gallery_images ORDER BY created_at DESC`
	var args []any
	if paged {
		stmt += ` LIMIT ? OFFSET ?`
		args = []any{limit, offset}
	}
	rows, err := db.QueryContext(r.Context(), stmt, args...)
	if err != nil {
		return httpx.ErrDefer
	}
	defer rows.Close()
	images := []any{}
	for rows.Next() {
		o, err := scanRow(rows)
		if err != nil {
			return httpx.ErrDefer
		}
		u, ok := staticURL(r, o.Val("filePath"))
		if !ok {
			return httpx.ErrDefer
		}
		if u != "" {
			o.Set("url", u)
		}
		images = append(images, o)
	}
	if rows.Err() != nil {
		return httpx.ErrDefer
	}
	var total int64
	if err := db.QueryRowContext(r.Context(), `SELECT COUNT(1) AS count FROM gallery_images`).Scan(&total); err != nil {
		return httpx.ErrDefer
	}
	if !paged {
		httpx.JSON(w, r, 200, images)
		return nil
	}
	out := jsonx.NewObject()
	out.Set("images", images)
	out.Set("total", float64(total))
	out.Set("hasMore", total > offset+int64(len(images)))
	httpx.JSON(w, r, 200, out)
	return nil
}

func urlObj(u string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("url", u)
	return o
}

func (s *service) byID(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	id := router.Param(r, "id")
	db, err := s.handle()
	if err != nil {
		return err
	}
	row, err := scanRow(db.QueryRowContext(r.Context(), `SELECT `+cols+` FROM gallery_images WHERE id = ?`, id))
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return httpx.ErrDefer
	default:
		u, ok := staticURL(r, row.Val("filePath"))
		if !ok {
			return httpx.ErrDefer
		}
		if u != "" {
			httpx.JSON(w, r, 200, urlObj(u))
			return nil
		}
	}

	dash := strings.LastIndex(id, "-")
	if dash == -1 {
		httpx.Error(w, r, 400, "Invalid image id format")
		return nil
	}
	messageID := id[:dash]
	index, isNum, ok := parseIndex(id[dash+1:])
	if !ok {
		return httpx.ErrDefer
	}
	if !isNum {
		httpx.Error(w, r, 400, "Invalid part index")
		return nil
	}
	msg, found, err := readMessage(r, db, messageID)
	if err != nil {
		return httpx.ErrDefer
	}
	if !found {
		httpx.Error(w, r, 404, "Message not found")
		return nil
	}
	if msg == nil {
		return httpx.ErrDefer // null.parts: Node's TypeError 500
	}
	var parts any
	if o, ok := jsonx.AsObject(msg); ok {
		parts = o.Val("parts")
	}
	if !jsonx.Truthy(parts) {
		httpx.Error(w, r, 404, "No parts in message")
		return nil
	}
	list, isArr := parts.([]any)
	if !isArr {
		if _, isStr := parts.(string); isStr {
			// for…of over a string walks characters, none an image.
			httpx.Error(w, r, 404, "Image not found")
			return nil
		}
		return httpx.ErrDefer // not iterable: Node's TypeError 500
	}
	if u, ok := ImageAt(list, index); ok {
		httpx.JSON(w, r, 200, urlObj(u))
		return nil
	}
	httpx.Error(w, r, 404, "Image not found")
	return nil
}

// parseIndex is parseInt(s, 10) for a string without '-': isNum=false is
// NaN; ok=false past the digits a float64 holds exactly.
func parseIndex(s string) (n float64, isNum, ok bool) {
	s = strings.TrimLeftFunc(s, jsonx.IsJSSpace)
	s = strings.TrimPrefix(s, "+")
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, false, true
	}
	d := strings.TrimLeft(s[:i], "0")
	if len(d) > 15 {
		return 0, true, false
	}
	for _, c := range d {
		n = n*10 + float64(c-'0')
	}
	return n, true, true
}

// readMessage is getMessageById(id).message; Drizzle parses both json
// columns, so either failing defers (Node's 500).
func readMessage(r *http.Request, db *sql.DB, id string) (any, bool, error) {
	var msg, meta any
	err := db.QueryRowContext(r.Context(), `SELECT "message", "metadata" FROM "chat_messages" WHERE "id" = ? LIMIT 1`, id).Scan(&msg, &meta)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if s, ok := meta.(string); ok {
		if _, err := jsonx.Parse([]byte(s)); err != nil {
			return nil, false, err
		}
	} else if meta != nil {
		return nil, false, httpx.ErrDefer
	}
	s, ok := msg.(string)
	if !ok {
		return nil, false, httpx.ErrDefer
	}
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		return nil, false, err
	}
	return v, true, nil
}

// utf16Len is a JS string's length.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xffff {
			n += 2
		} else {
			n++
		}
	}
	if !utf8.ValidString(s) {
		return -1
	}
	return n
}

// ImageAt walks parts as getGalleryImageById does: file parts with an
// image media type and tool results carrying an inline image share one
// index space, in part order.
func ImageAt(parts []any, index float64) (string, bool) {
	cur := 0.0
	for _, part := range parts {
		p, ok := jsonx.AsObject(part)
		if !ok {
			continue
		}
		url, found := "", false
		typ, hasType := p.Get("type")
		mt, isMT := p.Val("mediaType").(string)
		u, isURL := p.Val("url").(string)
		if hasType && typ == "file" && isMT && strings.Contains(mt, "image") && isURL {
			url, found = u, true
		} else if t, ok := typ.(string); ok {
			isTool := strings.HasPrefix(t, "tool-") || t == "dynamic-tool"
			st, stIsStr := p.Val("state").(string)
			done := !stIsStr || st == "output-available"
			if out, ok := jsonx.AsObject(p.Val("output")); isTool && done && ok {
				if b64, ok := out.Val("image_base64").(string); ok && utf16Len(b64) >= 16 {
					mime := "image/jpeg"
					if m, ok := out.Val("mime_type").(string); ok && strings.HasPrefix(m, "image/") {
						mime = m
					}
					url, found = "data:"+mime+";base64,"+b64, true
				}
			}
		}
		if found {
			if cur == index {
				return url, true
			}
			cur++
		}
	}
	return "", false
}

// removalTables reports whether Node's migration made the tables a removal
// writes (gallery_hidden, gallery_cache_meta); an older database defers.
func removalTables(r *http.Request, db *sql.DB) bool {
	var n int
	err := db.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM sqlite_master WHERE type = 'table' AND name IN ('gallery_hidden', 'gallery_cache_meta')`).Scan(&n)
	return err == nil && n == 2
}

// remove is deleteGalleryImage: the image leaves the Gallery (its message
// keeps it) and its id is remembered so Node's re-sync or rebuild of the
// index does not bring it back.
func (s *service) remove(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	id := router.Param(r, "id")
	db, err := s.handle()
	if err != nil {
		return err
	}
	if !removalTables(r, db) {
		return httpx.ErrDefer
	}
	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		return httpx.ErrDefer
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(r.Context(), `INSERT OR IGNORE INTO gallery_hidden (id, hidden_at) VALUES (?, ?)`, id, time.Now().UTC().Format("2006-01-02T15:04:05.000Z")); err != nil {
		return httpx.ErrDefer
	}
	res, err := tx.ExecContext(r.Context(), `DELETE FROM gallery_images WHERE id = ?`, id)
	if err != nil {
		return httpx.ErrDefer
	}
	n, _ := res.RowsAffected()
	if tx.Commit() != nil {
		return httpx.ErrDefer
	}
	o := jsonx.NewObject()
	o.Set("success", true)
	o.Set("removed", n > 0)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// clear is clearGalleryImages: every listed image leaves the Gallery, and
// the newest created_at becomes the 'cleared_before' cutoff Node's sync
// keeps out; images made afterwards show as before.
func (s *service) clear(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.handle()
	if err != nil {
		return err
	}
	if !removalTables(r, db) {
		return httpx.ErrDefer
	}
	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		return httpx.ErrDefer
	}
	defer tx.Rollback()
	var newest, prev sql.NullString
	if err := tx.QueryRowContext(r.Context(), `SELECT MAX(created_at) FROM gallery_images`).Scan(&newest); err != nil {
		return httpx.ErrDefer
	}
	err = tx.QueryRowContext(r.Context(), `SELECT value FROM gallery_cache_meta WHERE key = 'cleared_before'`).Scan(&prev)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return httpx.ErrDefer
	}
	if newest.Valid && newest.String != "" && (!prev.Valid || prev.String == "" || newest.String > prev.String) {
		if _, err := tx.ExecContext(r.Context(), `INSERT OR REPLACE INTO gallery_cache_meta (key, value) VALUES ('cleared_before', ?)`, newest.String); err != nil {
			return httpx.ErrDefer
		}
	}
	res, err := tx.ExecContext(r.Context(), `DELETE FROM gallery_images`)
	if err != nil {
		return httpx.ErrDefer
	}
	n, _ := res.RowsAffected()
	if tx.Commit() != nil {
		return httpx.ErrDefer
	}
	o := jsonx.NewObject()
	o.Set("success", true)
	o.Set("deleted", float64(n))
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}
