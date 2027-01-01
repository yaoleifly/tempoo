// Package archiver is the Go port of electron/services/threadArchiver.ts
// (B54): every chat thread exported as a markdown file under the
// workspace's threads/ folder, for grep-based memory search.
//
// The Go server owns the archiver while the group is on: its route
// (POST /api/threads/archive), its clocks (a first pass two minutes after
// start, then every 30 minutes), its per-thread 20 s debounce after a turn
// ends, one pass at a time, and the .archive-state.json watermark. Node is
// told so by ALMA_GO_ARCHIVE_URL: it starts no archiver of its own and
// reports a finished turn to NodeBridgePath instead.
package archiver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/store"
)

// Group is the route group's kill-switch name.
const Group = "threadarchive"

// NodeBridgePath is where Node reports a finished turn ({op:'thread', threadId}).
const NodeBridgePath = "/__alma_go/archive-node"

const (
	archiveInterval = 30 * time.Minute
	startupDelay    = 2 * time.Minute
	threadDebounce  = 20 * time.Second
	cronPrefix      = "⏰ Cron:"
)

// Service is one archiver. Dir resolves the workspace folder (settings
// workspace.path, else the default workspace) once, when Run starts it.
type Service struct {
	DB  func() *sql.DB
	Dir func(ctx context.Context) (string, error)
	Now func() time.Time
	// OwnDir is the default workspace, where only this Alma writes: the
	// sweep may take a file there that it leaves in a folder of the user's
	// choice (forget.go). "" = none.
	OwnDir string

	// Test hooks; zero means the Node values.
	StartupDelay, Interval, Debounce time.Duration

	mu       sync.Mutex
	started  bool
	stopped  bool
	dir      string
	last     float64 // lastArchiveTime, ms
	pending  map[string]*time.Timer
	pass     sync.Mutex // exclusive(): one pass at a time
	inflight sync.WaitGroup

	// files is held from the last look at a chat to its file's write, and
	// while files are removed: a delete is seen by the write, or its
	// removal comes after it.
	files      sync.Mutex
	gone       map[string]struct{} // Forget's, not removed yet
	forgetting bool
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func dur(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// Register adds POST /api/threads/archive.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodPost, "/api/threads/archive", Group, true, s.archiveRoute)
}

func (s *Service) archiveRoute(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if over || (len(body) > 0 && !bodyOK(r, body)) {
		return httpx.ErrDefer // express.json's own answers
	}
	s.mu.Lock()
	ok := s.started && !s.stopped
	s.mu.Unlock()
	if !ok {
		httpx.Send(w, r, http.StatusServiceUnavailable, "application/json; charset=utf-8", []byte(`{"error":"Thread archiver not initialized"}`))
		return nil
	}
	s.goPass(func() { s.archiveAll(); s.sweep() })
	httpx.Send(w, r, http.StatusOK, "application/json; charset=utf-8", []byte(`{"message":"Archive triggered"}`))
	return nil
}

// bodyOK: a body express.json accepts without complaint (or does not parse).
func bodyOK(r *http.Request, body []byte) bool {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if !strings.Contains(ct, "json") {
		return true
	}
	_, ok := httpx.JSONBody(r, body, false)
	return ok
}

// Run starts the archiver once ready returns, then runs its clocks until
// ctx ends. Node: initializeThreadArchiver + start().
func (s *Service) Run(ctx context.Context, ready func(context.Context) error) {
	if ready != nil && ready(ctx) != nil {
		return
	}
	dir, err := s.Dir(ctx)
	if err != nil {
		log.Printf("[ThreadArchiver] Init error: %v", err)
		return
	}
	archiveDir := filepath.Join(dir, "threads")
	if err := os.MkdirAll(archiveDir, 0o755); err != nil {
		log.Printf("[ThreadArchiver] Init error: %v", err)
		return
	}
	s.mu.Lock()
	s.dir = archiveDir
	s.last = loadState(filepath.Join(archiveDir, ".archive-state.json"))
	s.started = true
	s.forgetLocked() // deleted while the server came up
	s.mu.Unlock()
	log.Printf("[ThreadArchiver] Started in Go (B54), archiving to %s", archiveDir)

	first := time.NewTimer(dur(s.StartupDelay, startupDelay))
	tick := time.NewTicker(dur(s.Interval, archiveInterval))
	defer first.Stop()
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			s.Stop()
			return
		case <-first.C:
			s.goPass(func() { s.archiveUpdated(); s.sweep() })
		case <-tick.C:
			s.goPass(s.archiveUpdated)
		}
	}
}

// Stop is stop(): pending debounces are dropped, a running pass ends at
// its next thread. Wait returns once passes in flight are done.
func (s *Service) Stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	was := s.started
	s.stopped = true
	for _, t := range s.pending {
		t.Stop()
	}
	s.pending = nil
	s.mu.Unlock()
	if was {
		log.Printf("[ThreadArchiver] Stopped")
	}
}

// Wait blocks until the passes started so far are done.
func (s *Service) Wait() { s.inflight.Wait() }

func (s *Service) isStopped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

func (s *Service) goPass(fn func()) {
	s.inflight.Add(1)
	go func() {
		defer s.inflight.Done()
		s.pass.Lock()
		defer s.pass.Unlock()
		fn()
	}()
}

// ServeNode takes Node's turn end ({op:'thread', threadId}: archiveThread)
// and the chats it deleted or purged ({op:'forget', threadIds}).
func (s *Service) ServeNode(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	v, perr := jsonx.Parse(data)
	o, ok := jsonx.AsObject(v)
	if err != nil || perr != nil || !ok {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	switch o.Val("op") {
	case "thread":
		id, ok := o.Val("threadId").(string)
		if !ok {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		s.ArchiveThread(id)
	case "forget":
		list, ok := o.Val("threadIds").([]any)
		if !ok {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		ids := make([]string, 0, len(list))
		for _, v := range list {
			if id, ok := v.(string); ok {
				ids = append(ids, id)
			}
		}
		s.Forget(ids...)
	default:
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

// ArchiveThread is archiveThread(): debounced per thread, so a busy chat
// is written once its turns settle.
func (s *Service) ArchiveThread(threadID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || !s.started {
		return
	}
	if s.pending == nil {
		s.pending = map[string]*time.Timer{}
	}
	if t := s.pending[threadID]; t != nil {
		t.Stop()
	}
	var t *time.Timer
	t = time.AfterFunc(dur(s.Debounce, threadDebounce), func() {
		s.mu.Lock()
		if s.pending[threadID] != t || s.stopped {
			s.mu.Unlock()
			return
		}
		delete(s.pending, threadID)
		s.mu.Unlock()
		s.goPass(func() {
			th, err := s.thread(threadID)
			if err != nil {
				log.Printf("[ThreadArchiver] Failed to archive thread %s: %v", threadID, err)
				return
			}
			if th == nil {
				s.Forget(threadID) // private or deleted: nothing, or what it was before
				return
			}
			if strings.HasPrefix(th.title.String, cronPrefix) {
				return
			}
			if _, err := s.write(th); err != nil {
				log.Printf("[ThreadArchiver] Failed to archive thread %s: %v", threadID, err)
			}
		})
	})
	s.pending[threadID] = t
}

type threadRow struct {
	id                         string
	title, model, created, upd sql.NullString
}

const threadCols = `SELECT id, title, model, created_at, updated_at FROM chat_threads`

func scanThreads(rows *sql.Rows) ([]*threadRow, error) {
	defer rows.Close()
	var out []*threadRow
	for rows.Next() {
		t := &threadRow{}
		if err := rows.Scan(&t.id, &t.title, &t.model, &t.created, &t.upd); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// thread is a chat that may have an archive, or nil: the database says that
// it is private or gone.
func (s *Service) thread(id string) (*threadRow, error) {
	db := s.DB()
	if db == nil {
		return nil, errors.New("no database")
	}
	rows, err := db.Query(threadCols+` WHERE id = ? AND NOT `+private, id)
	if err != nil {
		return nil, err
	}
	list, err := scanThreads(rows)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return list[0], nil
}

// archiveUpdated is archiveUpdatedThreads(): threads updated since the
// watermark, which is taken before the query.
func (s *Service) archiveUpdated() {
	db := s.DB()
	if db == nil {
		return
	}
	started := s.now()
	s.mu.Lock()
	last := s.last
	s.mu.Unlock()
	since, ok := isoMillis(last)
	if !ok {
		log.Printf("[ThreadArchiver] Archive cycle failed: RangeError: Invalid time value")
		return
	}
	s.forgetPrivate(db, since)
	rows, err := db.Query(threadCols+` WHERE updated_at > ? AND `+kept+` ORDER BY updated_at ASC`, since)
	if err == nil {
		var list []*threadRow
		if list, err = scanThreads(rows); err == nil {
			n := s.list(list)
			if s.isStopped() {
				return
			}
			s.saveState(started)
			if n > 0 {
				log.Printf("[ThreadArchiver] Archived %d thread(s) in %dms", n, s.now().Sub(started).Milliseconds())
			}
			return
		}
	}
	log.Printf("[ThreadArchiver] Archive cycle failed: %v", err)
}

// forgetPrivate removes the archives of chats made private since the last
// pass by a write nothing was broadcast about.
func (s *Service) forgetPrivate(db *sql.DB, since string) {
	rows, err := db.Query(threadCols+` WHERE updated_at > ? AND `+private, since)
	if err != nil {
		return
	}
	list, err := scanThreads(rows)
	if err != nil {
		return
	}
	ids := make([]string, len(list))
	for i, t := range list {
		ids[i] = t.id
	}
	s.Forget(ids...)
}

// archiveAll is archiveAllThreads(): every thread but cron and private ones.
func (s *Service) archiveAll() {
	db := s.DB()
	if db == nil {
		return
	}
	started := s.now()
	rows, err := db.Query(threadCols + ` WHERE ` + kept + ` ORDER BY created_at ASC`)
	if err == nil {
		var list []*threadRow
		if list, err = scanThreads(rows); err == nil {
			n := s.list(list)
			if s.isStopped() {
				return
			}
			s.saveState(started)
			log.Printf("[ThreadArchiver] Full archive complete: %d thread(s) in %dms", n, s.now().Sub(started).Milliseconds())
			return
		}
	}
	log.Printf("[ThreadArchiver] Full archive failed: %v", err)
}

func (s *Service) list(threads []*threadRow) int {
	n := 0
	for _, t := range threads {
		if s.isStopped() {
			break
		}
		ok, err := s.write(t)
		if err != nil {
			log.Printf("[ThreadArchiver] Failed to archive thread %s: %v", t.id, err)
		} else if ok {
			n++
		}
	}
	return n
}

// The text parts, as archiveThreadInternal pulls them out in SQLite; big is
// the row of a message too large for that (store.BigMessage), read alone.
var messageQuery = strings.ReplaceAll(`SELECT created_at,
	CASE WHEN octet_length(message) <= $big AND json_valid(message) THEN json_extract(message, '$.role') END AS role,
	CASE WHEN octet_length(message) <= $big AND json_valid(message) THEN (
		SELECT group_concat(json_extract(p.value, '$.text'), char(10))
		FROM json_each(message, '$.parts') p
		WHERE json_extract(p.value, '$.type') = 'text'
		  AND trim(coalesce(json_extract(p.value, '$.text'), '')) <> ''
	) END AS text,
	CASE WHEN octet_length(message) > $big THEN rowid END AS big
FROM chat_messages WHERE thread_id = ? ORDER BY created_at ASC, rowid ASC`, "$big", strconv.Itoa(store.BigMessage))

// readBig fills in a big message's role and text, as messageQuery gives them
// for the others (a message deleted meanwhile keeps neither).
func (m *Message) readBig(db *sql.DB, row int64) error {
	rows, err := db.Query(`SELECT message FROM chat_messages WHERE rowid = ?`, row)
	if err != nil {
		return err
	}
	defer rows.Close() //nolint:errcheck
	if rows.Next() {
		var raw sql.RawBytes
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		role, parts := store.MessageText(raw)
		m.Role = role
		var texts []string
		for _, t := range parts {
			if strings.Trim(t, " ") != "" {
				texts = append(texts, t)
			}
		}
		if len(texts) > 0 {
			all := strings.Join(texts, "\n")
			m.Text = &all
		}
	}
	return rows.Err()
}

// Message is one row's archived text.
type Message struct {
	Role    any // json_extract's value: a string, a number or nil
	Created any
	Text    *string
}

// write is archiveThreadInternal: false when the thread has no rows, or may
// have no archive any more.
func (s *Service) write(t *threadRow) (bool, error) {
	db := s.DB()
	if db == nil {
		return false, nil
	}
	rows, err := db.Query(messageQuery, t.id)
	if err != nil {
		return false, err
	}
	var msgs []Message
	big := map[int]int64{} // the index in msgs → the row
	for rows.Next() {
		var created, role any
		var text sql.NullString
		var row sql.NullInt64
		if err := rows.Scan(&created, &role, &text, &row); err != nil {
			rows.Close()
			return false, err
		}
		m := Message{Role: sqlValue(role), Created: sqlValue(created)}
		if text.Valid {
			m.Text = &text.String
		}
		if row.Valid {
			big[len(msgs)] = row.Int64
		}
		msgs = append(msgs, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	for i, row := range big {
		if err := msgs[i].readBig(db, row); err != nil {
			return false, err
		}
	}
	if len(msgs) == 0 {
		return false, nil
	}
	if !t.created.Valid {
		return false, errors.New("TypeError: Cannot read properties of null (reading 'substring')")
	}
	th := Thread{ID: t.id, Title: nullable(t.title), Model: nullable(t.model), CreatedAt: t.created.String, UpdatedAt: nullable(t.upd)}
	md := strings.Join(BuildMarkdown(th, len(msgs), msgs, FormatTime), "\n")
	s.mu.Lock()
	dir := s.dir
	s.mu.Unlock()
	name := FileName(th)
	s.files.Lock()
	defer s.files.Unlock()
	if st, _, err := s.state(t.id); err != nil || st != chatKept {
		return false, err // deleted or made private since it was read
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(md), 0o644); err != nil {
		return true, err
	}
	DropStale(dir, name, th)
	return true, nil
}

// DropStale removes the thread's archives under an earlier title: the file
// is named by the title, so a renamed thread left its old file beside the
// new one, a second archive of the same thread (Discord: Freedom). Only the
// same created day's files can be the thread's; each is the thread's when
// its front matter names its id.
func DropStale(dir, keep string, t Thread) {
	day := utf16Prefix(t.CreatedAt, 10) + "_"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	want := "---\nthreadId: " + t.ID + "\n"
	for _, e := range entries {
		n := e.Name()
		if n == keep || e.IsDir() || !strings.HasPrefix(n, day) || !strings.HasSuffix(n, ".md") {
			continue
		}
		f, err := os.Open(filepath.Join(dir, n))
		if err != nil {
			continue
		}
		head := make([]byte, len(want))
		_, err = io.ReadFull(f, head)
		f.Close()
		if err == nil && string(head) == want {
			_ = os.Remove(filepath.Join(dir, n))
		}
	}
}

func sqlValue(v any) any {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return v
}

func nullable(n sql.NullString) *string {
	if !n.Valid {
		return nil
	}
	return &n.String
}

// Thread is a ThreadRow: nil for a NULL column.
type Thread struct {
	ID        string
	Title     *string
	Model     *string
	CreatedAt string
	UpdatedAt *string
}

var unsafeTitle = lazyre.New(`[/\\:*?"<>|]`)

// SafeTitle is safeThreadTitle.
func SafeTitle(title *string) string {
	t := "Untitled"
	if title != nil && *title != "" {
		t = *title
	}
	return unsafeTitle.ReplaceAllString(t, "_")
}

// FileName is `${date}_${slug}.md`: the created day and the first 60
// UTF-16 units of the safe title, trimmed, with each whitespace run an
// underscore.
func FileName(t Thread) string {
	slug := jsonx.TrimJS(utf16Prefix(SafeTitle(t.Title), 60))
	slug = joinSpaceRuns(slug)
	return utf16Prefix(t.CreatedAt, 10) + "_" + slug + ".md"
}

// utf16Prefix is String.prototype.substring(0, n); a pair cut in half is
// a lone surrogate, which writeFile's utf-8 turns into U+FFFD.
func utf16Prefix(s string, n int) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s
	}
	return string(utf16.Decode(u[:n]))
}

// joinSpaceRuns is .replace(/\s+/g, '_').
func joinSpaceRuns(s string) string {
	var b strings.Builder
	inRun := false
	for _, r := range s {
		if jsonx.IsJSSpace(r) {
			if !inRun {
				b.WriteByte('_')
			}
			inRun = true
			continue
		}
		inRun = false
		b.WriteRune(r)
	}
	return b.String()
}

func jsString(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return jsonx.FormatNumber(x)
	}
	return jsonx.ToString(v)
}

func orNull(p *string) string {
	if p == nil {
		return "null"
	}
	return *p
}

var systemPrefix = lazyre.New(`(?s)^\[System:.*?\]`)

// cleanText is .replace(/^\[System:.*?\]\s*/s, ”).trim().
func cleanText(s string) string {
	if loc := systemPrefix.FindStringIndex(s); loc != nil {
		s = strings.TrimLeftFunc(s[loc[1]:], jsonx.IsJSSpace)
	}
	return jsonx.TrimJS(s)
}

// BuildMarkdown is buildThreadMarkdown: YAML frontmatter, then one section
// per message with text.
func BuildMarkdown(t Thread, count int, msgs []Message, formatTime func(any) string) []string {
	title := SafeTitle(t.Title)
	model := "unknown"
	if t.Model != nil && *t.Model != "" {
		model = *t.Model
	}
	lines := []string{
		"---",
		"threadId: " + t.ID,
		`title: "` + strings.ReplaceAll(title, `"`, `\"`) + `"`,
		"createdAt: " + t.CreatedAt,
		"updatedAt: " + orNull(t.UpdatedAt),
		"model: " + model,
		"messageCount: " + strconv.Itoa(count),
		"---",
		"",
	}
	for _, m := range msgs {
		if m.Text == nil || *m.Text == "" {
			continue
		}
		role := jsString(m.Role)
		switch m.Role {
		case "user":
			role = "User"
		case "assistant":
			role = "Assistant"
		}
		text := cleanText(*m.Text)
		if text == "" {
			continue
		}
		lines = append(lines, "## "+role+" ("+formatTime(m.Created)+")", "", text, "")
	}
	return lines
}

// FormatTime is formatTime: new Date(created_at) in local time, as
// "YYYY-MM-DD HH:mm"; an unreadable date prints NaN fields, as Node's does.
func FormatTime(v any) string {
	t, ok := parseJSDate(v)
	if !ok {
		return "NaN-NaN-NaN NaN:NaN"
	}
	t = t.Local()
	p := func(n int) string {
		if n < 10 {
			return "0" + strconv.Itoa(n)
		}
		return strconv.Itoa(n)
	}
	return strconv.Itoa(t.Year()) + "-" + p(int(t.Month())) + "-" + p(t.Day()) + " " + p(t.Hour()) + ":" + p(t.Minute())
}

var (
	isoFull = lazyre.New(`^([+-]\d{6}|\d{4})(?:-(\d{2})(?:-(\d{2}))?)?(?:[T ](\d{2}):(\d{2})(?::(\d{2})(?:\.(\d+))?)?(Z|[+-]\d{2}:\d{2})?)?$`)
)

// parseJSDate reads the ISO 8601 forms Date.parse defines (the strings
// the database stores). A date-only form is UTC, a date-time without an
// offset is local, as in JS.
func parseJSDate(v any) (time.Time, bool) {
	switch x := v.(type) {
	case nil:
		return time.UnixMilli(0), true // new Date(null)
	case int64:
		return time.UnixMilli(x), true
	case float64:
		if math.IsNaN(x) || math.Abs(x) > 8.64e15 {
			return time.Time{}, false
		}
		return time.UnixMilli(int64(x)), true
	case string:
		m := isoFull.FindStringSubmatch(x)
		if m == nil {
			return time.Time{}, false
		}
		num := func(s string, def int) int {
			if s == "" {
				return def
			}
			n, _ := strconv.Atoi(strings.TrimPrefix(s, "+"))
			return n
		}
		year, mon, day := num(m[1], 0), num(m[2], 1), num(m[3], 1)
		hh, mm, ss := num(m[4], 0), num(m[5], 0), num(m[6], 0)
		ms := 0
		if m[7] != "" {
			f := (m[7] + "00")[:3]
			ms, _ = strconv.Atoi(f)
		}
		if mon < 1 || mon > 12 || day < 1 || day > 31 || hh > 24 || mm > 59 || ss > 59 || (hh == 24 && (mm|ss|ms) != 0) {
			return time.Time{}, false
		}
		loc := time.UTC
		if m[4] != "" && m[8] == "" {
			loc = time.Local
		}
		t := time.Date(year, time.Month(mon), day, hh, mm, ss, ms*1e6, loc)
		if off := m[8]; off != "" && off != "Z" {
			h, _ := strconv.Atoi(off[1:3])
			mi, _ := strconv.Atoi(off[4:6])
			d := time.Duration(h)*time.Hour + time.Duration(mi)*time.Minute
			if off[0] == '+' {
				t = t.Add(-d)
			} else {
				t = t.Add(d)
			}
		}
		return t, true
	}
	return time.Time{}, false
}

// isoMillis is new Date(ms).toISOString().
func isoMillis(ms float64) (string, bool) {
	if math.IsNaN(ms) || math.Abs(ms) > 8.64e15 {
		return "", false
	}
	t := time.UnixMilli(int64(ms)).UTC()
	if y := t.Year(); y < 0 || y > 9999 {
		return "", false // the extended-year form; no watermark is that far out
	}
	return t.Format("2006-01-02T15:04:05.000Z"), true
}

// loadState is loadState(): data.lastArchiveTime || 0.
func loadState(file string) float64 {
	b, err := os.ReadFile(file)
	if err != nil {
		return 0
	}
	var data map[string]any
	if json.Unmarshal(b, &data) != nil {
		return 0
	}
	if n, ok := data["lastArchiveTime"].(float64); ok && n != 0 {
		return n
	}
	return 0
}

func (s *Service) saveState(started time.Time) {
	ms := float64(started.UnixMilli())
	s.mu.Lock()
	s.last = ms
	file := filepath.Join(s.dir, ".archive-state.json")
	s.mu.Unlock()
	_ = os.WriteFile(file, []byte(`{"lastArchiveTime":`+jsonx.FormatNumber(ms)+`}`), 0o644)
}
