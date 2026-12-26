package teamhost

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"os"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/team"
)

// The listener's POST /api/team/join and POST /api/team/me write the team
// tables here (redeemInvite, updateMemberProfile, their audit rows); Node
// runs membersChanged after a profile change through the bridge's
// members-changed op. ALMA_NODE_TEAM_HOST_WRITES=1 sends them back to
// Node's join and me ops.
const WritesEnv = "ALMA_NODE_TEAM_HOST_WRITES"

// WritesEnabled reports whether Go writes the team tables for the listener.
func WritesEnabled() bool { return os.Getenv(WritesEnv) != "1" }

func (rt *Runtime) goWrites() bool { return WritesEnabled() && rt.goReads() }

var gravatarRe = lazyre.New(`^[a-f0-9]{64}$`)

// cleanAvatar is host.ts cleanAvatar: a Gravatar hash or null.
func cleanAvatar(v any) any {
	if s, ok := v.(string); ok && gravatarRe.MatchString(s) {
		return s
	}
	return nil
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// audit is service.ts audit (a failed write is only logged there too).
func audit(ctx context.Context, db *sql.DB, actor, action string, detail *jsonx.Object) {
	if _, err := db.ExecContext(ctx, `INSERT INTO team_audit (ts, actor, action, detail) VALUES (?, ?, ?, ?)`,
		nowISO(), actor, action, jsonx.MarshalString(detail)); err != nil {
		log.Printf("[Team] audit write failed: %v", err)
	}
}

type opError struct {
	status int
	msg    string
}

func (e *opError) Error() string { return e.msg }

// redeemInvite is service.ts redeemInvite in one BEGIN IMMEDIATE
// transaction: the member row and the invite's use. errDefer (nothing
// written) for a name JS would cut differently.
func (rt *Runtime) redeemInvite(ctx context.Context, code, requested string, avatar any) (token string, member any, err error) {
	db, err := rt.db()
	if err != nil {
		return "", nil, err
	}
	tx, err := db.BeginTx(ctx, nil) // BEGIN IMMEDIATE (store.Open)
	if err != nil {
		return "", nil, errDefer
	}
	defer func() { _ = tx.Rollback() }()
	var hash string
	var name, expires, usedBy any
	err = tx.QueryRowContext(ctx, `SELECT code_hash, name, expires_at, used_by FROM team_invites WHERE code_hash = ?`, sha256Hex(code)).
		Scan(&hash, &name, &expires, &usedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, &opError{403, "Invalid invite code"}
	}
	if err != nil {
		return "", nil, errDefer
	}
	exp, ok := expires.(string)
	if !ok || !(usedBy == nil || isString(usedBy)) || !(name == nil || isString(name)) {
		return "", nil, errDefer
	}
	if u, _ := usedBy.(string); u != "" {
		return "", nil, &opError{403, "Invite code already used"}
	}
	ts := nowISO()
	if exp < ts {
		return "", nil, &opError{403, "Invite code expired"}
	}
	// (requestedName || row.name || '').trim().slice(0, 64) || 'member'
	src := requested
	if src == "" {
		src, _ = name.(string)
	}
	n, ok := team.TrimSlice(src, 64)
	if !ok {
		return "", nil, errDefer
	}
	if n == "" {
		n = "member"
	}
	id := "m_" + randHex(6)
	token = "alma_tm_" + randHex(24)
	if _, err := tx.ExecContext(ctx, `INSERT INTO team_members (id, name, avatar, role, status, token_hash, invited_at, joined_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, n, avatar, "member", "active", sha256Hex(token), ts, ts); err != nil {
		return "", nil, errDefer
	}
	if _, err := tx.ExecContext(ctx, `UPDATE team_invites SET used_by = ?, used_at = ? WHERE code_hash = ?`, id, ts, hash); err != nil {
		return "", nil, errDefer
	}
	if err := tx.Commit(); err != nil {
		return "", nil, errDefer
	}
	detail := jsonx.NewObject()
	detail.Set("name", n)
	audit(ctx, db, id, "member.join", detail)
	m, err := rt.getMember(ctx, db, id)
	if err != nil || m == nil {
		// Written: Node's answer would be the same row; a read that fails
		// here is a 500 rather than a second redeem.
		return "", nil, &opError{500, "Internal Server Error"}
	}
	return token, m, nil
}

func isString(v any) bool { _, ok := v.(string); return ok }

// joinGo is POST /api/team/join after `code required`. false: nothing
// written, Node answers.
func (l *listener) joinGo(w http.ResponseWriter, r *http.Request, b *jsonx.Object, code string) bool {
	teamName, err := l.rt.teamName(r.Context())
	if err != nil {
		return false
	}
	requested, _ := b.Val("name").(string)
	token, member, err := l.rt.redeemInvite(r.Context(), code, requested, cleanAvatar(b.Val("avatar")))
	var oe *opError
	if errors.As(err, &oe) {
		sendError(w, r, oe.status, oe.msg)
		return true
	}
	if err != nil {
		return false
	}
	o := jsonx.NewObject()
	o.Set("token", token)
	o.Set("member", member)
	o.Set("teamName", teamName)
	sendJSON(w, r, 200, o)
	return true
}

// updateMeGo is POST /api/team/me behind auth: patch is what updateMe
// built from the body (name trimmed and cut, avatar present or not).
func (l *listener) updateMeGo(w http.ResponseWriter, r *http.Request, patch *jsonx.Object) bool {
	ctx := r.Context()
	tok, _, ok := bearerToken(r.Header.Values("Authorization"))
	if !ok {
		return false
	}
	teamName, err := l.rt.teamName(ctx)
	if err != nil {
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
	db, err := l.rt.db()
	if err != nil {
		return false
	}
	id, _ := member.Val("id").(string)
	l.rt.touch(ctx, id)
	if v, has := patch.Get("name"); has {
		if _, err := db.ExecContext(ctx, `UPDATE team_members SET name = ? WHERE id = ?`, v, id); err != nil {
			sendError(w, r, 500, err.Error())
			return true
		}
	}
	if v, has := patch.Get("avatar"); has {
		if _, err := db.ExecContext(ctx, `UPDATE team_members SET avatar = ? WHERE id = ?`, v, id); err != nil {
			sendError(w, r, 500, err.Error())
			return true
		}
	}
	updated, err := l.rt.getMember(ctx, db, id)
	if err != nil {
		sendError(w, r, 500, "Internal Server Error")
		return true
	}
	audit(ctx, db, id, "member.profile", patch)
	// core.membersChanged(): its broadcast reaches the member sockets
	// before this answer, as it did when Node wrote.
	b := jsonx.NewObject()
	b.Set("op", "members-changed")
	if _, err := l.rt.call(context.WithoutCancel(ctx), b); err != nil {
		log.Printf("[team-host] members-changed: %v", err)
	}
	o := jsonx.NewObject()
	o.Set("member", updated)
	o.Set("teamName", teamName)
	sendJSON(w, r, 200, o)
	return true
}
