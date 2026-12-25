package teamhost

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"math"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/htmlmd"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/jsurl"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/mobilerelay"
	"github.com/yetone/alma/server-go/internal/team"
)

// The listener's member reads (GET me/members/policy/files, the /ws/team
// token check, the team name of /, /invite and ping) read the team tables
// and the settings row here instead of through the bridge's view op.
// ALMA_NODE_TEAM_HOST_READS=1 sends them back through Node.
const ReadsEnv = "ALMA_NODE_TEAM_HOST_READS"

// ReadsEnabled reports whether Go reads the team tables for the listener.
func ReadsEnabled() bool { return os.Getenv(ReadsEnv) != "1" }

// errDefer is "Node answers this one" (nothing written yet).
var errDefer = httpx.ErrDefer

func nowISO() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// goReads is whether this runtime reads in Go: switched on, and wired.
func (rt *Runtime) goReads() bool {
	return ReadsEnabled() && rt.cfg.DB != nil && rt.cfg.Settings != nil
}

func (rt *Runtime) db() (*sql.DB, error) {
	db := rt.cfg.DB()
	if db == nil {
		return nil, errDefer
	}
	return db, nil
}

// ---- the organizer (readTeamHostSettings) ------------------------------------

// hostIdentity is readTeamHostSettings' name and avatar: the trimmed
// settings.team.host.name or the OS user name, and the Gravatar hash of
// host.email or else of the relay account's email.
func (rt *Runtime) hostIdentity(ctx context.Context) (name string, avatar any, err error) {
	st, err := rt.cfg.Settings(ctx)
	if err != nil {
		return "", nil, errDefer
	}
	host := jsonx.NewObject()
	if st != nil {
		// `settings?.team?.host || {}`: a primitive or an array has no
		// name or email either.
		if tm, ok := jsonx.AsObject(st.Val("team")); ok {
			if h, ok := jsonx.AsObject(tm.Val("host")); ok {
				host = h
			}
		}
	}
	if n, ok := host.Val("name").(string); ok && jsonx.TrimJS(n) != "" {
		name = jsonx.TrimJS(n)
		if strings.ContainsRune(name, utf8.RuneError) {
			return "", nil, errDefer // maybe a lone surrogate JS kept
		}
	} else {
		if name, err = osUserName(); err != nil {
			return "", nil, errDefer
		}
	}
	email := ""
	if e, ok := host.Val("email").(string); ok {
		email = jsonx.TrimJS(e)
	}
	if email == "" {
		e, ok := mobilerelay.StoredAccountEmail(st)
		if !ok {
			return "", nil, errDefer
		}
		email = e
	}
	hash, ok := gravatarHash(email)
	if !ok {
		return "", nil, errDefer
	}
	return name, hash, nil
}

// teamName is TeamCore.teamName(): settings.team.host.teamName (trimmed,
// cut to 64) when it is set, else the organizer's name.
func (rt *Runtime) teamName(ctx context.Context) (string, error) {
	name, _, err := rt.hostIdentity(ctx)
	if err != nil {
		return "", err
	}
	st, err := rt.cfg.Settings(ctx)
	if err != nil {
		return "", errDefer
	}
	if st == nil {
		return name, nil
	}
	tm, ok := jsonx.AsObject(st.Val("team"))
	if !ok {
		return name, nil
	}
	h, ok := jsonx.AsObject(tm.Val("host"))
	if !ok {
		return name, nil
	}
	v, ok := h.Val("teamName").(string)
	if !ok {
		return name, nil
	}
	t, ok := htmlmd.UTF16Prefix(jsonx.TrimJS(v), 64)
	if !ok || strings.ContainsRune(t, utf8.RuneError) {
		return "", errDefer
	}
	if t == "" {
		return name, nil
	}
	return t, nil
}

// osUserName is os.userInfo().username. On Windows libuv asks
// GetUserNameW, the account name alone; Go names it DOMAIN\user.
func osUserName() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", errDefer
	}
	name := u.Username
	if runtime.GOOS == "windows" {
		name = name[strings.LastIndex(name, `\`)+1:]
	}
	if name == "" {
		return "", errDefer
	}
	return name, nil
}

// gravatarHash is service.ts gravatarHash: sha256 of the trimmed,
// lowercased email, null for none. ok=false for a non-ASCII address, whose
// toLowerCase this port does not reproduce.
func gravatarHash(email string) (any, bool) {
	e := jsonx.TrimJS(email)
	for i := 0; i < len(e); i++ {
		if e[i] >= 0x80 {
			return nil, false
		}
	}
	e = strings.ToLower(e)
	if e == "" {
		return nil, true
	}
	return sha256Hex(e), true
}

// ---- members ------------------------------------------------------------------

const memberCols = `id, name, avatar, role, status, invited_at, joined_at, revoked_at, last_seen_at`

type rowScanner interface{ Scan(dest ...any) error }

// scanMember is rowToMember. A column of a type Node would hand on as
// something other than a string or null defers.
func scanMember(sc rowScanner) (*jsonx.Object, error) {
	var v [9]any
	ptrs := make([]any, len(v))
	for i := range v {
		ptrs[i] = &v[i]
	}
	if err := sc.Scan(ptrs...); err != nil {
		return nil, err
	}
	keys := [...]string{"id", "name", "avatar", "role", "status", "invitedAt", "joinedAt", "revokedAt", "lastSeenAt"}
	o := jsonx.NewObject()
	for i, k := range keys {
		switch x := v[i].(type) {
		case nil:
			o.Set(k, nil)
		case string:
			o.Set(k, jsonx.DecodeUTF8([]byte(x))) // better-sqlite3 decodes lossily
		case []byte:
			return nil, errDefer // a BLOB is a Buffer in Node
		default:
			return nil, errDefer
		}
	}
	return o, nil
}

// bearerToken is host.ts bearer(req). ok=false for a header Node reads as
// latin1 (a non-ASCII byte), which this port leaves to Node.
func bearerToken(h []string) (tok string, present, ok bool) {
	if len(h) == 0 {
		return "", false, true
	}
	v := h[0]
	for i := 0; i < len(v); i++ {
		if v[i] >= 0x80 {
			return "", false, false
		}
	}
	if !strings.HasPrefix(v, "Bearer ") {
		return "", false, true
	}
	return jsonx.TrimJS(v[7:]), true, true
}

// authenticate is authenticateToken: the active member whose token hash
// matches, nil for none.
func (rt *Runtime) authenticate(ctx context.Context, token string) (*jsonx.Object, error) {
	if token == "" || !strings.HasPrefix(token, "alma_tm_") {
		return nil, nil
	}
	db, err := rt.db()
	if err != nil {
		return nil, err
	}
	m, err := scanMember(db.QueryRowContext(ctx, `SELECT `+memberCols+` FROM team_members WHERE token_hash = ? AND status = 'active'`, sha256Hex(token)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, errDefer
	}
	return m, nil
}

// touch is touchMember (its failure is cosmetic there too).
func (rt *Runtime) touch(ctx context.Context, id string) {
	if db, err := rt.db(); err == nil {
		_, _ = db.ExecContext(ctx, `UPDATE team_members SET last_seen_at = ? WHERE id = ?`, nowISO(), id)
	}
}

func (rt *Runtime) getMember(ctx context.Context, db *sql.DB, id string) (any, error) {
	m, err := scanMember(db.QueryRowContext(ctx, `SELECT `+memberCols+` FROM team_members WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, errDefer
	}
	return m, nil
}

// membersView is TeamCore.membersView with online from this listener's
// own sockets (Node mirrors them from presence reports).
func (rt *Runtime) membersView(ctx context.Context, online []string) (*jsonx.Object, error) {
	name, avatar, err := rt.hostIdentity(ctx)
	if err != nil {
		return nil, err
	}
	db, err := rt.db()
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT `+memberCols+` FROM team_members ORDER BY invited_at ASC`)
	if err != nil {
		return nil, errDefer
	}
	defer rows.Close()
	here := map[string]bool{}
	for _, id := range online {
		here[id] = true
	}
	list := []any{}
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, errDefer
		}
		id, _ := m.Val("id").(string)
		o := jsonx.NewObject()
		o.Set("id", m.Val("id"))
		o.Set("name", m.Val("name"))
		o.Set("avatar", m.Val("avatar"))
		o.Set("status", m.Val("status"))
		o.Set("online", here[id])
		list = append(list, o)
	}
	if rows.Err() != nil {
		return nil, errDefer
	}
	org := jsonx.NewObject()
	org.Set("id", "organizer")
	org.Set("name", name)
	org.Set("avatar", avatar)
	team, err := rt.teamName(ctx)
	if err != nil {
		return nil, err
	}
	out := jsonx.NewObject()
	out.Set("organizer", org)
	out.Set("members", list)
	out.Set("teamName", team)
	return out, nil
}

// ---- policy -------------------------------------------------------------------

// loneEscape is a \uD800–\uDFFF escape: JSON.parse keeps a lone one,
// jsonx.Parse makes it U+FFFD.
var loneEscape = lazyre.New(`\\u[dD][89a-fA-F]`)

// readPolicy is getPolicy: normalizePolicy over the stored row, the
// default without one or when it does not parse.
func (rt *Runtime) readPolicy(ctx context.Context) (*jsonx.Object, error) {
	db, err := rt.db()
	if err != nil {
		return nil, err
	}
	return policyRow(ctx, db)
}

// rowQuerier is a *sql.DB or a *sql.Tx.
type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// policyRow is service.ts getPolicy over q.
func policyRow(ctx context.Context, q rowQuerier) (*jsonx.Object, error) {
	var data, updated any
	err := q.QueryRowContext(ctx, `SELECT data, updated_at FROM team_policy WHERE id = 1`).Scan(&data, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return normalizePolicy(jsonx.NewObject(), nil)
	}
	if err != nil {
		return nil, errDefer
	}
	text, ok1 := data.(string)
	upd, ok2 := updated.(string)
	if !ok1 || !ok2 || loneEscape.MatchString(text) {
		return nil, errDefer
	}
	v, err := jsonx.Parse([]byte(text))
	if err != nil {
		return normalizePolicy(jsonx.NewObject(), nil) // DEFAULT_TEAM_POLICY
	}
	// {...JSON.parse(data), updatedAt}: a primitive or an array spreads
	// no mode, topics or rate.
	r, ok := jsonx.AsObject(v)
	if !ok {
		r = jsonx.NewObject()
	}
	return normalizePolicy(r, upd)
}

// normalizePolicy is service.ts normalizePolicy; updatedAt nil is the
// default's null.
func normalizePolicy(r *jsonx.Object, updatedAt any) (*jsonx.Object, error) {
	mode := "on_mention"
	if m, ok := r.Val("mode").(string); ok && (m == "silent" || m == "on_mention" || m == "topics") {
		mode = m
	}
	topics := []any{}
	if arr, ok := r.Val("topics").([]any); ok {
		seen := map[string]bool{}
		for _, t := range arr {
			s, ok := t.(string)
			if !ok {
				continue
			}
			v, ok := team.TrimSlice(s, 200)
			if !ok || !lowerSafe(v) {
				return nil, errDefer
			}
			key := strings.ToLower(v)
			if v == "" || seen[key] {
				continue
			}
			seen[key] = true
			topics = append(topics, v)
			if len(topics) >= 50 {
				break
			}
		}
	}
	rate := jsonx.NewObject()
	src, ok := jsonx.AsObject(r.Val("rate"))
	if !ok {
		src = jsonx.NewObject()
	}
	for _, k := range []string{"perMember", "perChannel"} {
		v, ok := normalizeRate(src.Val(k))
		if !ok {
			return nil, errDefer
		}
		rate.Set(k, v)
	}
	out := jsonx.NewObject()
	out.Set("mode", mode)
	out.Set("topics", topics)
	out.Set("rate", rate)
	out.Set("updatedAt", updatedAt)
	return out, nil
}

// lowerSafe: strings.ToLower is String.prototype.toLowerCase on s (no
// non-ASCII letter with a case mapping, where the two can differ).
func lowerSafe(s string) bool {
	for _, c := range s {
		if c >= 0x80 && (unicode.ToLower(c) != c || unicode.ToUpper(c) != c || unicode.IsUpper(c) || unicode.IsTitle(c)) {
			return false
		}
	}
	return true
}

// normalizeRate is service.ts normalizeRate for a stored value: null or a
// number (what setPolicy writes); a string or an object is Node's.
func normalizeRate(v any) (any, bool) {
	var n float64
	switch x := v.(type) {
	case nil:
		return nil, true
	case float64:
		n = x
	case bool:
		if x {
			n = 1
		}
	case string:
		if x == "" {
			return nil, true
		}
		return nil, false
	default:
		return nil, false
	}
	if math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
		return nil, true
	}
	return math.Min(10000, math.Floor(n)), true
}

// ---- files --------------------------------------------------------------------

// teamFilePath is TeamCore.teamFilePath for the raw :name param: nil (404)
// unless a team channel message refers to the gallery file.
func (rt *Runtime) teamFilePath(ctx context.Context, raw string) (any, error) {
	name, ok := jsurl.DecodeURIComponent(raw)
	if !ok {
		return nil, errDefer // Express answers 400 itself
	}
	if name == "" || !plainBase(name) || strings.HasPrefix(name, ".") || rt.cfg.DataDir == "" {
		if rt.cfg.DataDir == "" {
			return nil, errDefer
		}
		return nil, nil
	}
	db, err := rt.db()
	if err != nil {
		return nil, err
	}
	var one int
	err = db.QueryRowContext(ctx, `SELECT 1 FROM chat_messages
             WHERE thread_id IN (SELECT thread_id FROM team_channels)
               AND instr(message, ?) > 0
             LIMIT 1`, "/api/gallery/cache/"+name).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, errDefer
	}
	return filepath.Join(rt.cfg.DataDir, "gallery_cache", name), nil
}

// plainBase is name === path.basename(name): no separator, and on Windows
// (path.win32) no backslash and no drive letter in front either.
func plainBase(name string) bool {
	if runtime.GOOS != "windows" {
		return !strings.Contains(name, "/")
	}
	if strings.ContainsAny(name, `/\`) {
		return false
	}
	c := name[0] | 0x20
	return len(name) < 2 || name[1] != ':' || c < 'a' || c > 'z'
}

// ---- the listener's side ------------------------------------------------------

// memberGo is member() read here: auth, then the view, then touchMember
// (the view does not show last_seen_at, so the order is Node's in what
// it answers). false (nothing written) sends it through the bridge.
func (l *listener) memberGo(w http.ResponseWriter, r *http.Request, what string, args map[string]string) bool {
	ctx := r.Context()
	tok, _, ok := bearerToken(r.Header.Values("Authorization"))
	if !ok {
		return false
	}
	member, err := l.rt.authenticate(ctx, tok)
	if err != nil {
		return false
	}
	if member == nil {
		sendError(w, r, 401, "Unauthorized")
		return true
	}
	id, _ := member.Val("id").(string)
	var body *jsonx.Object
	var file any
	switch what {
	case "me":
		name, err := l.rt.teamName(ctx)
		if err != nil {
			return false
		}
		body = jsonx.NewObject()
		body.Set("member", member)
		body.Set("teamName", name)
	case "members":
		if body, err = l.rt.membersView(ctx, l.memberIDs()); err != nil {
			return false
		}
	case "policy":
		p, err := l.rt.readPolicy(ctx)
		if err != nil {
			return false
		}
		body = jsonx.NewObject()
		body.Set("policy", p)
	case "file":
		if file, err = l.rt.teamFilePath(ctx, args["name"]); err != nil {
			return false
		}
	case "channels", "messages", "search":
		var list []any
		switch what {
		case "channels":
			list, err = l.rt.channelsView(ctx)
		case "messages":
			list, err = l.rt.messagesView(ctx, args["id"])
		default:
			q, ok := searchQuery(args["query"])
			if !ok {
				return false
			}
			list, err = l.rt.search(ctx, q)
		}
		var ve *viewErr
		if errors.As(err, &ve) {
			// The route's try/catch (touchMember ran before the view).
			l.rt.touch(ctx, id)
			sendError(w, r, ve.status, ve.msg)
			return true
		}
		if err != nil {
			return false
		}
		body = jsonx.NewObject()
		body.Set(map[string]string{"channels": "channels", "messages": "messages", "search": "results"}[what], list)
	default:
		return false
	}
	l.rt.touch(ctx, id)
	if what != "file" {
		sendJSON(w, r, 200, body)
		return true
	}
	if file == nil {
		sendError(w, r, 404, "Not found")
		return true
	}
	return team.SendFile(w, r, file.(string), listenerCommon) == nil
}

// tokenQuery is a query string URLSearchParams reads as plain bytes.
var tokenQuery = lazyre.New(`^[A-Za-z0-9_.~=&-]*$`)

// wsAuth is the /ws/team upgrade's token check (authenticate, touch):
// ok=false is 401; an error destroys the socket.
func (l *listener) wsAuth(r *http.Request) (member *jsonx.Object, ok bool, err error) {
	q := r.URL.RawQuery
	if l.rt.goReads() && tokenQuery.MatchString(q) {
		// new URL(...).searchParams.get('token'): the first one.
		token := ""
		for _, kv := range strings.Split(q, "&") {
			k, v, _ := strings.Cut(kv, "=")
			if k == "token" {
				token = v
				break
			}
		}
		m, err := l.rt.authenticate(r.Context(), token)
		if err == nil {
			if m == nil {
				return nil, false, nil
			}
			id, _ := m.Val("id").(string)
			l.rt.touch(r.Context(), id)
			return m, true, nil
		}
	}
	b := jsonx.NewObject()
	b.Set("op", "auth")
	b.Set("query", q)
	out, err := l.rt.call(r.Context(), b)
	if err != nil {
		return nil, false, err
	}
	member, ok = jsonx.AsObject(out.Val("member"))
	return member, ok, nil
}
