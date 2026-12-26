// Package email is the Go port of the email channel
// (electron/channels/email-api.ts and email-manager.ts).
//
// Routes: the account list, create, update and delete, the connectivity
// test, the manual check, the inbox list and detail, and the inbox item's
// status, draft and send. The writes run in one IMMEDIATE transaction each.
//
// Runners (mailer.go): when the server owns this group, Manager keeps one
// IMAP runner per enabled account, as EmailChannelManager does in Node, and
// Node's runners stay off (server.ts reads ALMA_GO_EMAIL_URL and forwards
// its syncRunners and checkNow here). After each account write the routes
// call SyncRunners, which is then Manager.Sync.
//
// Left to Node: a message outside parse.go's subset is parsed by mailparser
// over the bridge; the new-mail notification is Node's; the test and the
// send defer where Go would word a failure differently, or the draft is
// outside compose.go's subset (server-go/PLAN.md "B15 result").
package email

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"math"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the kill-switch name.
const Group = "email"

// Service serves the routes.
type Service struct {
	DB func() *sql.DB
	// SyncRunners is emailChannelManager.syncRunners(): Manager.Sync, or
	// Node's while the runners are Node's.
	SyncRunners func(ctx context.Context) error
	// Mail is the runners' manager; nil leaves the check to Node.
	Mail *Manager
	// ThreadSync is Node's broadcastThreadSync(type, data) on /ws/threads,
	// the broadcast registerEmailRoutes is given.
	ThreadSync func(ctx context.Context, typ string, data any) error
}

// Register adds the routes, in Node's order.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/email/accounts", Group, false, s.accounts)
	r.Handle(http.MethodPost, "/api/email/accounts", Group, true, s.createAccount)
	r.Handle(http.MethodPut, "/api/email/accounts/:id", Group, true, s.updateAccount)
	r.Handle(http.MethodDelete, "/api/email/accounts/:id", Group, false, s.deleteAccount)
	r.Handle(http.MethodPost, "/api/email/accounts/test", Group, true, s.testAccount)
	r.Handle(http.MethodPost, "/api/email/accounts/:id/check", Group, true, s.check)
	r.Handle(http.MethodGet, "/api/email/inbox", Group, false, s.inbox)
	r.Handle(http.MethodGet, "/api/email/inbox/:id", Group, false, s.item)
	r.Handle(http.MethodPut, "/api/email/inbox/:id/status", Group, true, s.status)
	r.Handle(http.MethodPut, "/api/email/inbox/:id/draft", Group, true, s.draft)
	r.Handle(http.MethodPost, "/api/email/inbox/:id/send", Group, true, s.send)
}

var accountsTable = &dbrow.Table{Name: "email_accounts", Cols: []dbrow.Col{
	{Key: "id", Name: "id", NotNull: true},
	{Key: "name", Name: "name", NotNull: true},
	{Key: "email", Name: "email", NotNull: true},
	{Key: "imapHost", Name: "imap_host", NotNull: true},
	{Key: "imapPort", Name: "imap_port", Kind: dbrow.Int, NotNull: true},
	{Key: "imapSecure", Name: "imap_secure", Kind: dbrow.Bool, NotNull: true},
	{Key: "smtpHost", Name: "smtp_host", NotNull: true},
	{Key: "smtpPort", Name: "smtp_port", Kind: dbrow.Int, NotNull: true},
	{Key: "smtpSecure", Name: "smtp_secure", Kind: dbrow.Bool, NotNull: true},
	{Key: "username", Name: "username", NotNull: true},
	{Key: "password", Name: "password", NotNull: true},
	{Key: "enabled", Name: "enabled", Kind: dbrow.Bool, NotNull: true},
	{Key: "notify", Name: "notify", Kind: dbrow.Bool, NotNull: true},
	{Key: "lastUid", Name: "last_uid", Kind: dbrow.Int, NotNull: true},
	{Key: "uidValidity", Name: "uid_validity"},
	{Key: "lastCheckedAt", Name: "last_checked_at"},
	{Key: "status", Name: "status", NotNull: true},
	{Key: "statusError", Name: "status_error"},
	{Key: "createdAt", Name: "created_at", NotNull: true},
	{Key: "updatedAt", Name: "updated_at", NotNull: true},
}}

var inboxTable = &dbrow.Table{Name: "inbox_items", Cols: []dbrow.Col{
	{Key: "id", Name: "id", NotNull: true},
	{Key: "accountId", Name: "account_id", NotNull: true},
	{Key: "uid", Name: "uid", Kind: dbrow.Int},
	{Key: "messageId", Name: "message_id"},
	{Key: "subject", Name: "subject"},
	{Key: "fromAddr", Name: "from_addr"},
	{Key: "toAddrs", Name: "to_addrs"},
	{Key: "ccAddrs", Name: "cc_addrs"},
	{Key: "date", Name: "date"},
	{Key: "snippet", Name: "snippet"},
	{Key: "bodyText", Name: "body_text"},
	{Key: "bodyHtml", Name: "body_html"},
	{Key: "attachments", Name: "attachments"},
	{Key: "status", Name: "status", NotNull: true},
	{Key: "draft", Name: "draft"},
	{Key: "sentAt", Name: "sent_at"},
	{Key: "createdAt", Name: "created_at", NotNull: true},
	{Key: "updatedAt", Name: "updated_at", NotNull: true},
}}

var errDefer = httpx.ErrDefer

func (s *Service) db() (*sql.DB, error) {
	if s == nil || s.DB == nil || s.DB() == nil {
		return nil, errDefer
	}
	return s.DB(), nil
}

// writeDB is db() for a write: it also needs Node's broadcast.
func (s *Service) writeDB() (*sql.DB, error) {
	if s == nil || s.ThreadSync == nil {
		return nil, errDefer
	}
	return s.db()
}

// broadcast is the route's broadcast(type, data); a failure is logged (the
// row is committed, as in Node when a socket send fails).
func (s *Service) broadcast(ctx context.Context, typ string, data any) {
	if err := s.ThreadSync(ctx, typ, data); err != nil {
		log.Printf("[email] broadcast %s: %v", typ, err)
	}
}

// readTx is one read transaction (a consistent snapshot); any error defers.
func readTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return errDefer
	}
	defer tx.Rollback() //nolint:errcheck
	if err := fn(tx); err != nil {
		return errDefer
	}
	return nil
}

// writeTx runs fn in one BEGIN IMMEDIATE transaction; any error rolls back
// and defers (nothing was written).
func writeTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errDefer
	}
	defer tx.Rollback() //nolint:errcheck
	if err := fn(tx); err != nil {
		if !errors.Is(err, errDefer) {
			log.Printf("[email] deferring after %v", err)
		}
		return errDefer
	}
	if err := tx.Commit(); err != nil {
		return errDefer
	}
	return nil
}

// loneSurrogate finds a \uD800-\uDFFF escape: JSON.parse keeps a lone
// surrogate that Go strings cannot hold, so such input defers.
var loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// parse is JSON.parse of a stored column; ok is false when it throws.
func parse(raw string) (any, bool, error) {
	if loneSurrogate.MatchString(raw) || !utf8.ValidString(raw) {
		return nil, false, errDefer
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return nil, false, nil
	}
	return v, true, nil
}

// query is req.query under Express 5's "simple" parser for plain inputs;
// anything else (a repeated key — an array in Express —, ';', invalid
// UTF-8, 1000+ pairs) is ok=false.
func query(r *http.Request) (map[string]string, bool) {
	raw := r.URL.RawQuery
	if strings.Count(raw, "&") >= 999 || strings.Contains(raw, ";") {
		return nil, false
	}
	vals, err := url.ParseQuery(raw)
	if err != nil {
		return nil, false
	}
	out := map[string]string{}
	for k, v := range vals {
		if len(v) != 1 || !utf8.ValidString(k) || !utf8.ValidString(v[0]) {
			return nil, false
		}
		out[k] = v[0]
	}
	return out, true
}

// jsonBody is express.json's object body, or ok=false (defer).
func jsonBody(r *http.Request, body []byte, over bool) (*jsonx.Object, bool) {
	in, ok := httpx.JSONBody(r, body, over)
	if !ok || loneSurrogate.Match(body) {
		return nil, false
	}
	return in, true
}

// protoKeys are Object.prototype's properties: counts[a.id] on a plain
// object finds them for such an id, which this port does not reproduce.
var protoKeys = map[string]bool{
	"__proto__": true, "constructor": true, "hasOwnProperty": true, "isPrototypeOf": true,
	"propertyIsEnumerable": true, "toString": true, "toLocaleString": true, "valueOf": true,
	"__defineGetter__": true, "__defineSetter__": true, "__lookupGetter__": true, "__lookupSetter__": true,
}

var statuses = map[string]bool{"pending": true, "dismissed": true, "done": true}

// ---- accounts ---------------------------------------------------------------

func (s *Service) accounts(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	var out []any
	err = readTx(r.Context(), db, func(tx *sql.Tx) error {
		counts := map[string]float64{}
		rows, err := tx.Query(`SELECT "account_id", count(*) FROM "inbox_items" WHERE "status" = ? GROUP BY "account_id"`, "pending")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id any
			var n int64
			if err := rows.Scan(&id, &n); err != nil {
				return err
			}
			sid, ok := id.(string)
			if !ok || protoKeys[sid] {
				return errDefer
			}
			counts[sid] = float64(n)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		list, err := accountsTable.All(tx, `ORDER BY "created_at" DESC`)
		if err != nil {
			return err
		}
		for _, x := range list {
			a := x.(*jsonx.Object)
			id, ok := a.Val("id").(string)
			if !ok || protoKeys[id] {
				return errDefer
			}
			a.Delete("password")
			a.Set("pendingCount", counts[id])
		}
		out = list
		return nil
	})
	if err != nil {
		return err
	}
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

// ---- inbox ------------------------------------------------------------------

// attachments is parseInboxAttachments: the parsed array, else [].
func attachments(item *jsonx.Object) (any, error) {
	raw, _ := item.Val("attachments").(string)
	if raw == "" {
		return []any{}, nil
	}
	v, ok, err := parse(raw)
	if err != nil {
		return nil, err
	}
	if a, isArr := v.([]any); ok && isArr {
		return a, nil
	}
	return []any{}, nil
}

// draftOf is parseInboxDraft: the parsed draft when it has an array to and
// string subject and body, else nil (null).
func draftOf(item *jsonx.Object) (any, error) {
	raw, _ := item.Val("draft").(string)
	if raw == "" {
		return nil, nil
	}
	v, ok, err := parse(raw)
	if err != nil || !ok {
		return nil, err
	}
	d, isObj := jsonx.AsObject(v)
	if !isObj {
		return nil, nil // a primitive or array has no .to array
	}
	if _, ok := d.Val("to").([]any); !ok {
		return nil, nil
	}
	if _, ok := d.Val("subject").(string); !ok {
		return nil, nil
	}
	if _, ok := d.Val("body").(string); !ok {
		return nil, nil
	}
	return d, nil
}

// limitOf is Number(req.query.limit) || 50 as Drizzle's .limit() takes it:
// a negative number adds no LIMIT (n < 0 here); a fraction or an infinity
// is SQLite's "datatype mismatch" (defer).
func limitOf(q map[string]string) (int64, bool) {
	raw, ok := q["limit"]
	if !ok {
		return 50, true
	}
	n := jsonx.StringToNumber(raw)
	if math.IsNaN(n) || n == 0 {
		return 50, true
	}
	if n != math.Trunc(n) || math.Abs(n) > 1<<53 {
		return 0, false
	}
	if n < 0 {
		return -1, true
	}
	return int64(n), true
}

func (s *Service) inbox(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	q, ok := query(r)
	if !ok {
		return errDefer
	}
	limit, ok := limitOf(q)
	if !ok {
		return errDefer
	}
	var conds []string
	var args []any
	if v := q["accountId"]; v != "" {
		conds = append(conds, `"account_id" = ?`)
		args = append(args, v)
	}
	if v := q["status"]; statuses[v] {
		conds = append(conds, `"status" = ?`)
		args = append(args, v)
	}
	rest := ""
	if len(conds) > 0 {
		rest = "WHERE " + strings.Join(conds, " AND ") + " "
	}
	rest += `ORDER BY "created_at" DESC`
	if limit >= 0 {
		rest += " LIMIT ?"
		args = append(args, limit)
	}
	out := []any{}
	err = readTx(r.Context(), db, func(tx *sql.Tx) error {
		items, err := inboxTable.All(tx, rest, args...)
		if err != nil {
			return err
		}
		for _, x := range items {
			item := x.(*jsonx.Object)
			d, err := draftOf(item)
			if err != nil {
				return err
			}
			att, err := attachments(item)
			if err != nil {
				return err
			}
			o := jsonx.NewObject()
			o.Set("id", item.Val("id"))
			o.Set("accountId", item.Val("accountId"))
			o.Set("subject", item.Val("subject"))
			o.Set("from", item.Val("fromAddr"))
			o.Set("date", item.Val("date"))
			o.Set("snippet", item.Val("snippet"))
			o.Set("status", item.Val("status"))
			o.Set("hasDraft", d != nil)
			o.Set("sentAt", item.Val("sentAt"))
			o.Set("attachmentCount", float64(len(att.([]any))))
			out = append(out, o)
		}
		return nil
	})
	if err != nil {
		return err
	}
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

func notFound(w http.ResponseWriter, r *http.Request) error {
	httpx.Error(w, r, http.StatusNotFound, "Inbox item not found")
	return nil
}

// addrs is JSON.parse(item[key] || '[]'); a throw is Node's 500 (defer).
func addrs(item *jsonx.Object, key string) (any, error) {
	raw, _ := item.Val(key).(string)
	if raw == "" {
		return []any{}, nil
	}
	v, ok, err := parse(raw)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errDefer
	}
	return v, nil
}

func (s *Service) item(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	id := router.Param(r, "id")
	var item *jsonx.Object
	err = readTx(r.Context(), db, func(tx *sql.Tx) error {
		item, err = inboxTable.One(tx, `WHERE "id" = ?`, id)
		return err
	})
	if err != nil {
		return err
	}
	if item == nil {
		return notFound(w, r)
	}
	to, err := addrs(item, "toAddrs")
	if err != nil {
		return err
	}
	cc, err := addrs(item, "ccAddrs")
	if err != nil {
		return err
	}
	att, err := attachments(item)
	if err != nil {
		return err
	}
	d, err := draftOf(item)
	if err != nil {
		return err
	}
	item.Set("toAddrs", to)
	item.Set("ccAddrs", cc)
	item.Set("attachments", att)
	item.Set("draft", d)
	httpx.JSON(w, r, http.StatusOK, item)
	return nil
}

// ---- inbox writes -----------------------------------------------------------

func (s *Service) status(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	db, err := s.writeDB()
	if err != nil {
		return err
	}
	in, ok := jsonBody(r, body, over)
	if !ok {
		return errDefer
	}
	st, _ := in.Val("status").(string)
	if !statuses[st] {
		httpx.Error(w, r, http.StatusBadRequest, "status must be pending|dismissed|done")
		return nil
	}
	id := router.Param(r, "id")
	var gotID, gotStatus any
	found := false
	err = writeTx(r.Context(), db, func(tx *sql.Tx) error {
		row := tx.QueryRow(`UPDATE "inbox_items" SET "status" = ?, "updated_at" = ? WHERE "id" = ? RETURNING "id", "status"`, st, dbrow.Now(), id)
		switch err := row.Scan(&gotID, &gotStatus); err {
		case nil:
			found = true
		case sql.ErrNoRows:
		default:
			return err
		}
		if _, ok := gotID.(string); found && !ok {
			return errDefer
		}
		if _, ok := gotStatus.(string); found && !ok {
			return errDefer
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !found {
		return notFound(w, r)
	}
	data := jsonx.NewObject()
	data.Set("id", gotID)
	data.Set("status", gotStatus)
	s.broadcast(r.Context(), "inbox_item_updated", data)
	httpx.JSON(w, r, http.StatusOK, data)
	return nil
}

// addressList is normalizeAddressList.
func addressList(raw any) []any {
	out := []any{}
	switch x := raw.(type) {
	case string:
		for _, p := range strings.FieldsFunc(x, func(r rune) bool { return r == ',' || r == ';' }) {
			if t := jsonx.TrimJS(p); t != "" {
				out = append(out, t)
			}
		}
	case []any:
		for _, v := range x {
			if s, ok := v.(string); ok {
				if t := jsonx.TrimJS(s); t != "" {
					out = append(out, t)
				}
			}
		}
	}
	return out
}

// draftFromBody is email-api.ts draftFromBody: the draft, or the 400 error.
func draftFromBody(b *jsonx.Object) (*jsonx.Object, string) {
	to := addressList(b.Val("to"))
	if len(to) == 0 {
		return nil, "draft needs at least one recipient (to)"
	}
	subject, _ := b.Val("subject").(string)
	if jsonx.TrimJS(subject) == "" {
		return nil, "draft needs a subject"
	}
	text, _ := b.Val("body").(string)
	if jsonx.TrimJS(text) == "" {
		return nil, "draft needs a body"
	}
	d := jsonx.NewObject()
	d.Set("to", to)
	d.Set("cc", addressList(b.Val("cc")))
	d.Set("subject", subject)
	d.Set("body", text)
	if s, ok := b.Val("inReplyTo").(string); ok {
		d.Set("inReplyTo", s)
	} else {
		d.Set("inReplyTo", nil)
	}
	return d, ""
}

func (s *Service) draft(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	db, err := s.writeDB()
	if err != nil {
		return err
	}
	in, ok := jsonBody(r, body, over)
	if !ok {
		return errDefer
	}
	id := router.Param(r, "id")
	clear := in.Has("draft") && in.Val("draft") == nil
	var d *jsonx.Object
	var bad string
	if !clear {
		d, bad = draftFromBody(in)
	}
	missing := false
	err = writeTx(r.Context(), db, func(tx *sql.Tx) error {
		var x int
		switch err := tx.QueryRow(`SELECT 1 FROM "inbox_items" WHERE "id" = ?`, id).Scan(&x); err {
		case nil:
		case sql.ErrNoRows:
			missing = true
			return nil
		default:
			return err
		}
		if bad != "" {
			return nil
		}
		var stored any
		if !clear {
			stored = string(jsonx.Marshal(d))
		}
		_, err := tx.Exec(`UPDATE "inbox_items" SET "draft" = ?, "updated_at" = ? WHERE "id" = ?`, stored, dbrow.Now(), id)
		return err
	})
	if err != nil {
		return err
	}
	if missing {
		return notFound(w, r)
	}
	if bad != "" {
		httpx.Error(w, r, http.StatusBadRequest, bad)
		return nil
	}
	res := jsonx.NewObject()
	res.Set("id", id)
	if clear {
		res.Set("draft", nil)
		s.broadcast(r.Context(), "inbox_item_updated", res)
		httpx.JSON(w, r, http.StatusOK, res)
		return nil
	}
	ev := jsonx.NewObject()
	ev.Set("id", id)
	ev.Set("hasDraft", true)
	s.broadcast(r.Context(), "inbox_item_updated", ev)
	res.Set("draft", d)
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}
