package server

import (
	"context"
	"database/sql"
	"log"
	"os"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/workspaces"
)

// idleNoWorkspace is idleWorkspaceWhy's answer for a thread whose turn has
// no workspace path: prepareTurn provisions one (idleProvision).
const idleNoWorkspace = "no workspace path"

// idleProvisionEnabled: Go provisions the session workspace of a Node-less
// turn. ALMA_NODE_SESSION_WORKSPACE=1 leaves such a send to Node.
func idleProvisionEnabled() bool { return os.Getenv("ALMA_NODE_SESSION_WORKSPACE") != "1" }

// sessionFallbackInGo: G335, a session folder Go cannot make falls back to
// a temporary one here (Node's provisionSessionWorkspaceOrTemporary).
// ALMA_NODE_SESSION_FALLBACK=1 leaves such a send to Node.
func sessionFallbackInGo() bool { return os.Getenv("ALMA_NODE_SESSION_FALLBACK") != "1" }

var idleEscapedSurrogate = lazyre.New(`\\u[dD][89a-fA-F]`)

// idleMessageText is extractTextFromUIMessage on the send's userMessage
// (prepareTurn's hint when the thread has no title yet): its text parts,
// joined by newlines; "" where Node's filter throws (parts not an array, a
// null part) and its catch leaves the hint empty.
func idleMessageText(frame []byte) string {
	v, err := jsonx.Parse(frame)
	if err != nil {
		return ""
	}
	o, _ := jsonx.AsObject(v)
	d, _ := jsonx.AsObject(o.Val("data"))
	if d == nil {
		return ""
	}
	m, _ := jsonx.AsObject(d.Val("userMessage"))
	if m == nil {
		return ""
	}
	// No parts is ""; parts that are not an array throw on .filter.
	parts, _ := m.Val("parts").([]any)
	var texts []string
	for _, p := range parts {
		if p == nil {
			return "" // part.type on null throws
		}
		po, _ := jsonx.AsObject(p)
		if po == nil {
			continue
		}
		if t, ok := po.Val("text").(string); ok && po.Val("type") == "text" {
			texts = append(texts, t)
		}
	}
	return strings.Join(texts, "\n")
}

// idleProvision is prepareTurn's last workspace step for a thread whose turn
// has no workspace path: an incognito chat gets a temporary workspace,
// any other a session workspace named by the tool model; the thread takes
// it (updateThread) and thread_workspace_set and workspace_created go out.
// A why means nothing was written and Node prepares the turn.
func (s *Server) idleProvision(ctx context.Context, db *sql.DB, threadID string, frame []byte) string {
	if idleEscapedSurrogate.Match(frame) {
		return "no workspace path, an escaped surrogate in the send"
	}
	var title sql.NullString
	var incognito sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT "title", "is_incognito" FROM "chat_threads" WHERE "id" = ?`, threadID).Scan(&title, &incognito); err != nil {
		return "thread row: " + err.Error()
	}
	var ws *jsonx.Object
	var err error
	if incognito.Int64 != 0 {
		if s.cfg.DataDir == "" {
			return "no workspace path, no userData for a temporary one"
		}
		ws, err = workspaces.CreateTemporary(ctx, db, s.cfg.DataDir)
	} else {
		hint := ""
		if title.Valid && title.String != "" && title.String != "New Chat" {
			hint = title.String
		} else {
			hint = idleMessageText(frame)
		}
		name, ok := workspaces.SessionHint(hint)
		if !ok {
			return "no workspace path, a session name cut through a surrogate pair"
		}
		root, rerr := threadshttp.SessionRoot(ctx, db)
		if rerr != nil {
			return "no workspace path, session root: " + rerr.Error()
		}
		slug := ""
		if src := jsonx.TrimJS(hint); src != "" {
			slug, err = s.titles.SessionSlug(toolgen.WithSession(ctx, threadID), src)
			if err != nil {
				return "no workspace path, the slug is Node's"
			}
		}
		ws, err = workspaces.CreateSession(ctx, db, root, name, slug)
		if err != nil && s.cfg.DataDir != "" && sessionFallbackInGo() {
			// G335: provisionSessionWorkspaceOrTemporary — Controlled
			// Folder Access refusing Documents, a full or read-only disk:
			// the temporary folder under userData, as Node's fallback.
			log.Printf("[Workspace] Session workspace could not be created, using a temporary one: %v", err)
			if tw, terr := workspaces.CreateTemporary(ctx, db, s.cfg.DataDir); terr == nil {
				ws, err = tw, nil
			}
		}
	}
	if err != nil {
		return "no workspace path, session workspace: " + err.Error()
	}
	id, _ := ws.Val("id").(string)
	path, _ := ws.Val("path").(string)
	log.Printf("[Workspace] Provisioned session workspace: id=%s, path=%s (in Go)", id, path)
	if _, err := db.ExecContext(ctx, `UPDATE "chat_threads" SET "workspace_id" = ?, "updated_at" = ? WHERE "id" = ?`, id, time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), threadID); err != nil {
		// The folder and row stay, as Node's would after a failed update;
		// Node provisions its own.
		return "no workspace path, thread update: " + err.Error()
	}
	set := jsonx.NewObject()
	set.Set("id", threadID)
	set.Set("workspaceId", id)
	set.Set("workspacePath", path)
	for _, b := range []struct {
		typ  string
		data any
	}{{"thread_workspace_set", set}, {"workspace_created", ws}} {
		if err := s.Bridge.ThreadSync(ctx, b.typ, b.data); err != nil {
			log.Printf("[Workspace] %s for thread %s: %v", b.typ, threadID, err)
		}
	}
	log.Printf("[Workspace] Session workspace ready for thread %s: %s", threadID, path)
	return ""
}

// idleGenerating is prepareTurn's early updateThread({isGenerating: true,
// model}) and its thread_generating {id, isGenerating: true, model} (an
// idle send never has an ephemeral model: idleFrameWhy). A stand-in's model
// is this turn's only: the row keeps its own, and the event says so. A retry
// names the reply it replaces (threads/replaces.go).
func (s *Server) idleGenerating(ctx context.Context, db *sql.DB, threadID, model, retryOf string, standIn bool) {
	set, args := `"model" = ?, `, []any{model, time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), threadID}
	if standIn {
		set, args = "", args[1:]
	}
	if _, err := db.ExecContext(ctx, `UPDATE "chat_threads" SET "is_generating" = 1, `+set+`"updated_at" = ? WHERE "id" = ?`, args...); err != nil {
		log.Printf("[GoIdle] thread %s: early isGenerating: %v", threadID, err)
		return
	}
	// A map: Broadcast's envelope hands it to encoding/json, keys sorted
	// (id, isGenerating, model: Node's order).
	data := map[string]any{"id": threadID, "isGenerating": true, "model": model}
	if standIn {
		data["ephemeralModel"] = true
	}
	if retryOf != "" {
		data["replacesMessageId"] = retryOf
	}
	if ba := s.botAuthorMapForGenerating(ctx, threadID); ba != nil {
		data["botAuthor"] = ba
	}
	if err := s.Threads.Broadcast(ctx, "thread_generating", data, nil); err != nil {
		log.Printf("[GoIdle] thread %s: early thread_generating: %v", threadID, err)
	}
}

// idleAutoWorktree is idleWorkspaceWhy's answer for the first message of a
// thread whose project works in worktrees (prepareTurn's auto worktree).
const idleAutoWorktree = "an auto worktree for the first message"

// idleWorktreeEnabled: G219, Go makes a Node-less turn's auto worktree.
// ALMA_NODE_IDLE_WORKTREE=1 leaves such a send to Node.
func idleWorktreeEnabled() bool { return os.Getenv("ALMA_NODE_IDLE_WORKTREE") != "1" }

// idleWorktreeText is extractTextFromUIMessage on the send's userMessage
// for createAutoWorktreeInGo's userText; ok=false where Node's call throws
// (parts truthy but not an array, a null part), which fails Node's turn.
func idleWorktreeText(frame []byte) (string, bool) {
	v, err := jsonx.Parse(frame)
	if err != nil {
		return "", false
	}
	o, _ := jsonx.AsObject(v)
	d, _ := jsonx.AsObject(o.Val("data"))
	if d == nil {
		return "", false
	}
	m, _ := jsonx.AsObject(d.Val("userMessage"))
	if m == nil {
		// userMessage ? … : '' (a primitive has no parts either).
		return "", true
	}
	pv := m.Val("parts")
	if !jsonx.Truthy(pv) {
		return "", true
	}
	parts, ok := pv.([]any)
	if !ok {
		return "", false
	}
	var texts []string
	for _, p := range parts {
		if p == nil {
			return "", false
		}
		po, _ := jsonx.AsObject(p)
		if po == nil {
			continue
		}
		if t, ok := po.Val("text").(string); ok && po.Val("type") == "text" {
			texts = append(texts, t)
		}
	}
	return strings.Join(texts, "\n"), true
}

// idleWorktree is prepareTurn's auto worktree for a Node-less turn
// (createAutoWorktreeInGo answered in process): the worktree and its
// workspace row, the thread pointed at it, workspace_created and
// thread_updated, the branch renamed in the background. Not a git
// repository or a failed attempt leaves the project's own folder, as
// Node's catch does. A why means nothing was made and Node prepares the
// turn (it makes the worktree itself).
func (s *Server) idleWorktree(ctx context.Context, db *sql.DB, threadID string, frame []byte) string {
	if idleEscapedSurrogate.Match(frame) {
		return idleAutoWorktree + ", an escaped surrogate in the send"
	}
	text, ok := idleWorktreeText(frame)
	if !ok {
		return idleAutoWorktree + ", a message Node's text read throws on"
	}
	var wsID sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT "workspace_id" FROM "chat_threads" WHERE "id" = ?`, threadID).Scan(&wsID); err != nil || !wsID.Valid || wsID.String == "" {
		return idleAutoWorktree + ", thread row"
	}
	// git's fetch can outlast the build's bound; the rows it writes after
	// must not fail on it.
	path, fallback := s.worktrees.AutoWorktreeTurn(context.WithoutCancel(ctx), threadID, wsID.String, text)
	if fallback != "" {
		return idleAutoWorktree + ", " + fallback
	}
	log.Printf("[GoIdle] thread %s: auto worktree in Go, workspace path %v", threadID, path)
	return ""
}
