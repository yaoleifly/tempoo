package threadshttp

// GET /api/search/messages: keyword search over the messages of every
// chat (threads, bot DMs, Bot Rooms, channel chats routed into a thread),
// one result per matching message: its snippet, who wrote it, when, and the
// thread it is in. Sorted by relevance (FTS5 bm25, the default) or by time
// (newest first), optionally inside a time range, a thread, a project, a
// bot's own chats or one role. Go only: Node has no such route.
//
// It reads the same messages_fts index as /api/search/threads, so a query
// is tokenized the same way (CJK through internal/tokenizer). Every word
// must match; when no message has them all, any word may (Matched "any").

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/botlane"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/recovery"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/tokenizer"
)

// MessageSearchOpts scope and order a SearchMessages call.
type MessageSearchOpts struct {
	// Sort is "relevance" (default) or "time" (newest first).
	Sort string
	// Since and Until bound the message's timestamp (Since inclusive,
	// Until exclusive), as stored: 2006-01-02T15:04:05.000Z. "" = open.
	Since, Until string
	// Limit is the number of messages, 1–100 (default 20).
	Limit int
	// ThreadID limits the search to one thread.
	ThreadID string
	// WorkspaceID limits it to one project's threads.
	WorkspaceID string
	// BotID (an id or slug) limits it to that bot's own chats: its DM,
	// its routine and background runs, and the rooms it is a member of.
	BotID string
	// Role is "user" or "assistant" ("" = both).
	Role string
}

// MessageHit is one matching message.
type MessageHit struct {
	ThreadID        string  `json:"threadId"`
	ThreadTitle     string  `json:"threadTitle"`
	ThreadUpdatedAt string  `json:"threadUpdatedAt"`
	WorkspaceID     string  `json:"workspaceId,omitempty"`
	WorkspaceName   string  `json:"workspaceName,omitempty"`
	MessageID       string  `json:"messageId"`
	Role            string  `json:"role"`
	Author          string  `json:"author"`
	Timestamp       string  `json:"timestamp"`
	Snippet         string  `json:"snippet"`
	Score           float64 `json:"score"`
}

// MessageSearchResult is SearchMessages's answer.
type MessageSearchResult struct {
	Query   string       `json:"query"`
	Sort    string       `json:"sort"`
	Matched string       `json:"matched"` // all | any | none
	Since   string       `json:"since,omitempty"`
	Until   string       `json:"until,omitempty"`
	Results []MessageHit `json:"results"`
}

// ErrNoSuchBot is SearchMessages's answer to a BotID no bot has.
var ErrNoSuchBot = errors.New("no such bot")

func registerMessageSearch(r *router.Registry, s *Service) {
	r.Handle(http.MethodGet, "/api/search/messages", SearchGroup, false, s.searchMessages)
}

func (s *Service) searchMessages(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	q := r.URL.Query()
	keyword := strings.TrimSpace(q.Get("q"))
	if keyword == "" {
		httpx.Error(w, r, http.StatusBadRequest, `Query parameter "q" is required`)
		return nil
	}
	o := MessageSearchOpts{
		Sort: q.Get("sort"), ThreadID: q.Get("threadId"), WorkspaceID: q.Get("workspaceId"),
		BotID: q.Get("botId"), Role: q.Get("role"),
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			httpx.Error(w, r, http.StatusBadRequest, "limit takes a number from 1 to 100")
			return nil
		}
		o.Limit = n
	}
	now := time.Now()
	for _, b := range []struct {
		key string
		end bool
		dst *string
	}{{"since", false, &o.Since}, {"until", true, &o.Until}} {
		if v := q.Get(b.key); v != "" {
			t, err := ParseTimeBound(v, now, b.end)
			if err != nil {
				httpx.Error(w, r, http.StatusBadRequest, b.key+": "+err.Error())
				return nil
			}
			*b.dst = t
		}
	}
	out, err := SearchMessages(r.Context(), db, keyword, o)
	switch {
	case errors.Is(err, ErrNoSuchBot):
		httpx.Error(w, r, http.StatusNotFound, "No bot "+o.BotID)
		return nil
	case errors.Is(err, errBadOpt):
		httpx.Error(w, r, http.StatusBadRequest, err.Error())
		return nil
	case err != nil:
		return err
	}
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

var errBadOpt = errors.New("bad option")

const storedTime = "2006-01-02T15:04:05.000Z"

var relTime = lazyre.New(`^(\d+)\s*(h|d|w)$`)

// ParseTimeBound reads a since/until bound: 24h, 7d, 2w (that long before
// now), today, yesterday, a date (2026-12-01, local midnight; as an end
// bound the whole day is in), or an RFC 3339 / local "2026-12-01T15:04"
// time. The answer is in the stored UTC form.
func ParseTimeBound(s string, now time.Time, end bool) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	day := func(t time.Time) string {
		d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
		if end {
			d = d.AddDate(0, 0, 1)
		}
		return d.UTC().Format(storedTime)
	}
	switch s {
	case "today":
		return day(now), nil
	case "yesterday":
		return day(now.AddDate(0, 0, -1)), nil
	}
	if m := relTime.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		unit := map[string]time.Duration{"h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour}[m[2]]
		return now.Add(-time.Duration(n) * unit).UTC().Format(storedTime), nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, now.Location()); err == nil {
		return day(t), nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, strings.ToUpper(s)); err == nil {
			return t.UTC().Format(storedTime), nil
		}
	}
	for _, layout := range []string{"2006-01-02t15:04:05", "2006-01-02t15:04", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, s, now.Location()); err == nil {
			return t.UTC().Format(storedTime), nil
		}
	}
	return "", fmt.Errorf("%q is not a time (try 7d, 24h, today, 2026-12-01 or 2026-12-01T15:04)", s)
}

// ftsTerms are keyword's FTS5 terms, each quoted: CJK text segmented as
// the index was.
func ftsTerms(keyword string) []string {
	tokenized := keyword
	if cjk.MatchString(keyword) {
		if t, ok := tokenizer.ForIndex(keyword); ok {
			tokenized = t
		}
	}
	var out []string
	for _, t := range splitJSSpace(tokenized) {
		out = append(out, `"`+strings.ReplaceAll(t, `"`, `""`)+`"`)
	}
	return out
}

// SearchMessages is GET /api/search/messages over a trimmed, non-empty
// keyword.
func SearchMessages(ctx context.Context, db *sql.DB, keyword string, o MessageSearchOpts) (*MessageSearchResult, error) {
	switch o.Sort {
	case "":
		o.Sort = "relevance"
	case "relevance", "time":
	case "recent", "newest", "date":
		o.Sort = "time"
	default:
		return nil, fmt.Errorf("%w: sort is relevance or time", errBadOpt)
	}
	switch o.Role {
	case "", "user", "assistant":
	default:
		return nil, fmt.Errorf("%w: role is user or assistant", errBadOpt)
	}
	if o.Limit <= 0 {
		o.Limit = 20
	}
	o.Limit = min(o.Limit, 100)
	out := &MessageSearchResult{Query: keyword, Sort: o.Sort, Matched: "none", Since: o.Since, Until: o.Until, Results: []MessageHit{}}
	terms := ftsTerms(keyword)
	if len(terms) == 0 {
		return out, nil
	}

	var scopeSQL []string
	var scopeArgs []any
	if o.BotID != "" {
		var botID string
		var dm sql.NullString
		err := db.QueryRowContext(ctx, `SELECT id, dm_thread_id FROM bots WHERE id = ? OR slug = ? LIMIT 1`, o.BotID, strings.TrimPrefix(o.BotID, "@")).Scan(&botID, &dm)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) || strings.Contains(err.Error(), "no such table") {
				return nil, ErrNoSuchBot
			}
			return nil, err
		}
		cond := `(json_extract(t.metadata, '$.botDm.botId') = ? OR json_extract(t.metadata, '$.botRoutine.botId') = ? OR json_extract(t.metadata, '$.botChat.botId') = ? OR json_extract(t.metadata, '$.personalRun.botId') = ?`
		scopeArgs = append(scopeArgs, botID, botID, botID, botID)
		if dm.Valid && dm.String != "" {
			cond += ` OR t.id = ?`
			scopeArgs = append(scopeArgs, dm.String)
		}
		var one int
		if db.QueryRowContext(ctx, `SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'bot_room_members'`).Scan(&one) == nil {
			cond += ` OR t.id IN (SELECT room_thread_id FROM bot_room_members WHERE bot_id = ?)`
			scopeArgs = append(scopeArgs, botID)
		}
		scopeSQL = append(scopeSQL, cond+`)`)
	}
	if o.ThreadID != "" {
		scopeSQL = append(scopeSQL, `c.thread_id = ?`)
		scopeArgs = append(scopeArgs, o.ThreadID)
	}
	if o.WorkspaceID != "" {
		scopeSQL = append(scopeSQL, `t.workspace_id = ?`)
		scopeArgs = append(scopeArgs, o.WorkspaceID)
	}
	if o.Role != "" {
		scopeSQL = append(scopeSQL, `json_extract(c.message, '$.role') = ?`)
		scopeArgs = append(scopeArgs, o.Role)
	}
	if o.Since != "" {
		scopeSQL = append(scopeSQL, `c.timestamp >= ?`)
		scopeArgs = append(scopeArgs, o.Since)
	}
	if o.Until != "" {
		scopeSQL = append(scopeSQL, `c.timestamp < ?`)
		scopeArgs = append(scopeArgs, o.Until)
	}

	hits := []MessageHit{}
	err := func() error {
		var flag string
		contentless := db.QueryRowContext(ctx, `SELECT value FROM fts_metadata WHERE key = 'messages_fts_contentless'`).Scan(&flag) == nil && flag == "1"
		from := `messages_fts JOIN chat_messages c ON c.id = messages_fts.message_id`
		if contentless {
			from = `messages_fts JOIN messages_fts_map mp ON mp.fts_rowid = messages_fts.rowid JOIN chat_messages c ON c.id = mp.message_id`
		}
		order := `messages_fts.rank, c.timestamp DESC`
		if o.Sort == "time" {
			order = `c.timestamp DESC, messages_fts.rank`
		}
		run := func(match string) error {
			// A room member's hidden lane holds copies of the room and its
			// drafts; the room itself is what is found.
			where := append([]string{`messages_fts MATCH ?`, `COALESCE(t.is_incognito, 0) = 0`, botlane.NotLane("t.")}, scopeSQL...)
			args := append([]any{match}, scopeArgs...)
			// Rows whose text is not the user's to find (tool-only turns,
			// recovery injections, room passes) are dropped after the
			// query, so it reads more than it returns.
			fetch := o.Limit*3 + 30
			args = append(args, fetch)
			q := `SELECT c.id, c.thread_id, c.message, c.metadata, c.timestamp, messages_fts.rank,
			       t.title, t.updated_at, t.workspace_id, w.name
			FROM ` + from + `
			JOIN chat_threads t ON t.id = c.thread_id
			LEFT JOIN workspaces w ON w.id = t.workspace_id
			WHERE ` + strings.Join(where, " AND ") + `
			ORDER BY ` + order + `
			LIMIT ?`
			rows, err := db.QueryContext(ctx, q, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() && len(hits) < o.Limit {
				var rowID, threadID, raw, stamp string
				var md, title, updated, wsID, wsName sql.NullString
				var rank float64
				if err := rows.Scan(&rowID, &threadID, &raw, &md, &stamp, &rank, &title, &updated, &wsID, &wsName); err != nil {
					return err
				}
				h, ok := messageHit(raw, md.String, keyword)
				if !ok {
					continue
				}
				h.ThreadID, h.Timestamp = threadID, stamp
				h.ThreadTitle, h.ThreadUpdatedAt = title.String, updated.String
				h.WorkspaceID, h.WorkspaceName = wsID.String, wsName.String
				if h.MessageID == "" {
					h.MessageID = rowID
				}
				// bm25 is lower-is-better and negative; a score reads the
				// other way.
				h.Score, _ = strconv.ParseFloat(strconv.FormatFloat(-rank, 'g', 4, 64), 64)
				hits = append(hits, h)
			}
			return rows.Err()
		}
		if err := run(strings.Join(terms, " ")); err != nil {
			return err
		}
		out.Matched = "all"
		if len(hits) == 0 && len(terms) > 1 {
			if err := run(strings.Join(terms, " OR ")); err != nil {
				return err
			}
			out.Matched = "any"
		}
		if len(hits) == 0 {
			out.Matched = "none"
		}
		return nil
	}()
	if err != nil {
		if strings.Contains(err.Error(), "fts5") {
			return nil, fmt.Errorf("%w: %s", errBadOpt, err.Error())
		}
		return nil, err
	}
	if o.Sort == "time" {
		sort.SliceStable(hits, func(i, j int) bool { return hits[i].Timestamp > hits[j].Timestamp })
	}
	out.Results = hits
	return out, nil
}

// quietReply is a room pass ("(no output)"): not part of the chat.
var quietReply = lazyre.New(`(?i)^\(?\s*no output\s*\)?\.?$`)

// messageHit reads a stored message for a result: its text, role, author
// and snippet; ok=false for a message with nothing to find in it.
func messageHit(raw, mdRaw, keyword string) (MessageHit, bool) {
	parsed, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return MessageHit{}, false
	}
	var md *jsonx.Object
	if mdRaw != "" {
		if v, err := jsonx.Parse([]byte(mdRaw)); err == nil {
			md, _ = jsonx.AsObject(v)
		}
	}
	var meta any
	if md != nil {
		meta = md
	}
	if recovery.Injected(parsed, meta) {
		return MessageHit{}, false
	}
	text := strings.TrimSpace(messageText(parsed))
	if text == "" || quietReply.MatchString(text) {
		return MessageHit{}, false
	}
	if md != nil && jsonx.Truthy(md.Val("personalDuplicateOf")) {
		return MessageHit{}, false
	}
	h := MessageHit{Role: "unknown"}
	if o, ok := jsonx.AsObject(parsed); ok {
		if s, ok := o.Val("id").(string); ok {
			h.MessageID = s
		}
		if s, ok := o.Val("role").(string); ok {
			h.Role = s
		}
	}
	switch h.Role {
	case "user":
		h.Author = "user"
	case "assistant":
		h.Author = "Alma (@alma)"
		if md != nil {
			if md.Val("source") == "room-system" {
				h.Author = "System"
			} else if ba, ok := jsonx.AsObject(md.Val("botAuthor")); ok && ba != nil {
				slug, _ := ba.Val("slug").(string)
				name, _ := ba.Val("name").(string)
				if slug != "" {
					if name == "" {
						name = slug
					}
					h.Author = name + " (@" + slug + ")"
				}
			}
		}
	default:
		h.Author = h.Role
	}
	snippet, ok := hitSnippet(text, keyword)
	if !ok {
		// İ/Σ: jsLower cannot place the hit; the start of the message.
		r := []rune(strings.Join(strings.Fields(text), " "))
		snippet = string(r[:min(len(r), 200)])
		if len(r) > 200 {
			snippet += "…"
		}
	}
	h.Snippet = snippet
	return h, true
}
