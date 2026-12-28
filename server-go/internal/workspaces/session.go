package workspaces

// A thread's own workspace when its turn starts with none (server.ts
// prepareTurn, Node base 0.4.1432): databaseService.createSessionWorkspace
// (a Codex-style per-chat folder <root>/<YYYY-MM-DD>/<slug>[-N]/{outputs,
// work,tmp}) or, for an incognito chat, createTemporaryWorkspace
// (<userData>/workspaces/temp-<id>). The caller decides which, names the
// slug, and updates the thread; these write the folder and the row.

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/fsanswer"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
)
// SessionHint is createSessionWorkspace's display name from a raw hint:
// whitespace runs folded to one space, trimmed, the first 60 UTF-16 units.
// ok=false when that cut splits a surrogate pair (Node would store half).
func SessionHint(hint string) (string, bool) {
	var b strings.Builder
	space := false
	for _, r := range hint {
		if jsonx.IsJSSpace(r) {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(r)
	}
	return sliceUTF16(jsonx.TrimJS(b.String()), 60)
}

// sessionSlug is slugifySessionName for the slug Go's tool model gave
// (sanitizeBranchName's [a-z0-9-] output): dashes folded and trimmed, at
// most 40 code points, no trailing dash.
func sessionSlug(s string) string {
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "-")
	}
	s = strings.Trim(s, "-")
	if r := []rune(s); len(r) > 40 {
		s = strings.TrimRight(string(r[:40]), "-")
	}
	return s
}

// slugifySession normalizes an arbitrary slug hint to ASCII [a-z0-9-] (at most
// 40 chars), matching Node's databaseService.slugifySessionName.
func slugifySession(raw string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	return sessionSlug(b.String())
}

// createSession handles POST /api/workspaces/session {name?, slug?}: provisions
// a hidden per-chat date folder (<sessionRoot>/<YYYY-MM-DD>/<slug>/{outputs,work,tmp})
// so moving a project thread back to Uncategorized can transfer its outputs
// into the uncategorized date folder (Discord: Lifesign).
func (s *Service) createSession(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	b, ok := body(r, raw, over)
	if !ok {
		return errDefer
	}
	rawName, _ := b.Val("name").(string)
	rawSlug, _ := b.Val("slug").(string)
	name, ok := SessionHint(rawName)
	if !ok {
		return errDefer
	}
	var root string
	var err error
	if s.SessionRoot != nil {
		root, err = s.SessionRoot(r.Context(), db)
	} else {
		var home string
		home, err = os.UserHomeDir()
		if err == nil {
			root = filepath.Join(home, "Documents", "Alma")
		}
	}
	if err != nil {
		httpx.Error(w, r, 500, "Failed to resolve session workspace root: "+err.Error())
		return nil
	}
	ws, err := CreateSession(r.Context(), db, root, name, slugifySession(rawSlug))
	if err != nil {
		httpx.Error(w, r, 500, "Failed to create session workspace: "+err.Error())
		return nil
	}
	httpx.JSON(w, r, 201, ws)
	s.effect("workspace_created", ws)
	return nil
}

// sessionWait is how long a new chat's folder may take to answer.
const sessionWait = 5 * time.Second

// CreateSession is createSessionWorkspace(nameHint, slugOverride) under
// root: name is SessionHint's text ("" when none), slug the tool model's
// ("" when none: chat-<id prefix>). It returns the row as drizzle does.
func CreateSession(ctx context.Context, db *sql.DB, root, name, slug string) (*jsonx.Object, error) {
	now := time.Now()
	dayDir := filepath.Join(root, now.Format("2006-01-02")) // local date, as Node's
	if err := os.MkdirAll(dayDir, 0o755); err != nil {
		return nil, err
	}
	id := generateID()
	override := sessionSlug(slug)
	base := override
	if base == "" {
		base = "chat-" + id[:8]
	}
	dir := base
	for n := 2; ; n++ {
		if _, err := os.Stat(filepath.Join(dayDir, dir)); err != nil {
			break
		}
		dir = fmt.Sprintf("%s-%d", base, n)
	}
	wsDir := filepath.Join(dayDir, dir)
	for _, sub := range []string{"outputs", "work", "tmp"} {
		if err := os.MkdirAll(filepath.Join(wsDir, sub), 0o755); err != nil {
			return nil, err
		}
	}
	// Documents of a locked Mac: folders can be made there, and no read of
	// them returns (#585). The caller has another place for the chat.
	if err := fsanswer.Check(wsDir, sessionWait); err != nil {
		go func() { // only the empty folders just made; a removal may wait too
			for _, sub := range []string{"outputs", "work", "tmp", ""} {
				_ = os.Remove(filepath.Join(wsDir, sub))
			}
		}()
		return nil, fmt.Errorf("%s: %w", wsDir, err)
	}
	display := name
	if display == "" {
		display = override
	}
	if display == "" {
		display = "Session"
	}
	iso := now.UTC().Format("2006-01-02T15:04:05.000Z")
	return insertOwn(ctx, db, id, wsDir, display, false, true, iso)
}

// CreateTemporary is createTemporaryWorkspace: an incognito chat's folder
// under <userData>/workspaces, hidden from the list.
func CreateTemporary(ctx context.Context, db *sql.DB, dataDir string) (*jsonx.Object, error) {
	id := generateID()
	dir := filepath.Join(dataDir, "workspaces", "temp-"+id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return insertOwn(ctx, db, id, dir, "Temp Workspace", true, false, nowISO())
}

func insertOwn(ctx context.Context, db *sql.DB, id, dir, name string, temporary, session bool, iso string) (*jsonx.Object, error) {
	_, err := db.ExecContext(ctx, `INSERT INTO workspaces ("id", "path", "name", "is_temporary", "is_session", "show_in_list", "created_at", "updated_at") VALUES (?, ?, ?, ?, ?, 0, ?, ?)`,
		id, dir, name, b2i(temporary), b2i(session), iso, iso)
	if err != nil {
		return nil, err
	}
	w, err := byID(ctx, db, id)
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, sql.ErrNoRows
	}
	return w.obj, nil
}
