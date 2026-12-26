package workspaces

// Chats whose folder was moved along with the chat folder (postmortem 479).
//
// A chat without a project lives in <general.sessionWorkspaceRoot>/<day>/
// <slug>, and its row keeps the absolute path. Somebody who moves the whole
// folder to another drive and points the setting at it left every older
// chat on the old path, which the next command made again, empty. Such a
// chat follows: the same <day>/<slug> under the folder set now.

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

var chatDay = lazyre.New(`^\d{4}-\d{2}-\d{2}$`)

// movedChatFolder is where the chat folder old went, now that chats live
// under root: "" when it is still where its row says, or can't be told.
// A folder already under root is never looked at on disk.
func movedChatFolder(old, root string) string {
	if old == "" || !filepath.IsAbs(old) || !filepath.IsAbs(root) {
		return ""
	}
	old, root = filepath.Clean(old), filepath.Clean(root)
	if strings.HasPrefix(old, strings.TrimSuffix(root, string(filepath.Separator))+string(filepath.Separator)) {
		return ""
	}
	day := filepath.Base(filepath.Dir(old))
	if !chatDay.MatchString(day) {
		return ""
	}
	to := filepath.Join(root, day, filepath.Base(old))
	if st, err := os.Stat(to); err != nil || !st.IsDir() {
		return ""
	}
	switch _, err := os.Stat(old); {
	case errors.Is(err, fs.ErrNotExist):
		return to
	case err != nil:
		return "" // a drive or a permission in the way, not a folder gone
	}
	// Made again by a command since: nothing in it, and the files are there.
	if hasFiles(old) || !hasFiles(to) {
		return ""
	}
	return to
}

// hasFiles reports anything but folders and what a file manager leaves; a
// folder that can't be read counts as holding something.
func hasFiles(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			found = true
			return fs.SkipAll
		}
		if d.IsDir() {
			return nil
		}
		switch strings.ToLower(d.Name()) {
		case ".ds_store", "thumbs.db", "desktop.ini":
			return nil
		}
		found = true
		return fs.SkipAll
	})
	return found
}

// FollowRoot points the chats whose folder now lies under the chat folder
// set today at it: every chat's, or with threadID that one's. It returns
// how many moved.
func (s *Service) FollowRoot(ctx context.Context, threadID string) int {
	db := s.db()
	if db == nil || s.SessionRoot == nil {
		return 0
	}
	root, err := s.SessionRoot(ctx, db)
	if err != nil || root == "" {
		return 0
	}
	last, n, err := followRoot(ctx, db, root, threadID)
	if err != nil {
		log.Printf("[Workspace] following the chat folder: %v", err)
	}
	if n > 0 {
		log.Printf("[Workspace] %d chat(s) follow the chat folder to its new place", n)
		// The clients read the whole list again on one event.
		s.effect("workspace_updated", last)
	}
	return n
}

func followRoot(ctx context.Context, db *sql.DB, root, threadID string) (last *jsonx.Object, n int, err error) {
	q := `SELECT "id", "path" FROM "workspaces" WHERE "is_session" = 1 AND COALESCE("remote_host_id", '') = '' AND "path" IS NOT NULL`
	var args []any
	if threadID != "" {
		q += ` AND "id" = (SELECT "workspace_id" FROM "chat_threads" WHERE "id" = ?)`
		args = append(args, threadID)
	}
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	type move struct{ id, to string }
	type row struct{ id, path string }
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.path); err != nil {
			rows.Close()
			return nil, 0, err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var moves []move
	for _, r := range all {
		if to := movedChatFolder(r.path, root); to != "" {
			moves = append(moves, move{r.id, to})
		}
	}
	for _, m := range moves {
		var used int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM "workspaces" WHERE "path" = ?`, m.to).Scan(&used); err != nil {
			return last, n, err
		}
		if used > 0 { // another chat's, or a project's
			continue
		}
		w, err := updateRow(ctx, db, m.id, []string{"path"}, []any{m.to})
		if err != nil {
			return last, n, err
		}
		if w != nil {
			last, n = w.obj, n+1
		}
	}
	return last, n, nil
}
