// Package chanops holds the pieces a channel bot's brain (Discord, Feishu /
// Lark) used to ask its bot in Node for, done in Go (server-go/PLAN.md G20):
// the channel's workspace, a new thread and a thread's title or workspace,
// the chat log line, the tool results' file paths, and the commitment
// classifier. Each answers ErrNode where
// Node would not do the same thing; the caller then makes the old bridge
// call, before anything was written or sent.
package chanops

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// ErrNode: Node is to answer (the caller makes the old bridge call).
var ErrNode = errors.New("chanops: Node's")

func workspaceExists(ctx context.Context, db *sql.DB, id string) (bool, error) {
	var one int
	err := db.QueryRowContext(ctx, `SELECT 1 FROM "workspaces" WHERE "id" = ?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Workspace is channel-mapping.ts getWorkspaceIdForChannel(platform,
// key): settings[platform].channelWorkspaceMap[key], then
// general.defaultWorkspaceId (each only while the workspace exists), then
// the built-in default workspace (DefaultWorkspace: created when missing).
func Workspace(ctx context.Context, db *sql.DB, settings *jsonx.Object, dataDir, platform, key string) (string, error) {
	if db == nil || dataDir == "" {
		return "", ErrNode
	}
	bound := func(v any) (string, error) {
		if !jsonx.Truthy(v) {
			return "", nil
		}
		id, ok := v.(string)
		if !ok {
			return "", ErrNode
		}
		found, err := workspaceExists(ctx, db, id)
		if err != nil {
			return "", ErrNode
		}
		if found {
			return id, nil
		}
		return "", nil
	}
	if settings != nil {
		if p, ok := jsonx.AsObject(settings.Val(platform)); ok {
			cm := p.Val("channelWorkspaceMap")
			if m, isObj := jsonx.AsObject(cm); isObj {
				id, err := bound(m.Val(key))
				if err != nil || id != "" {
					return id, err
				}
			} else if _, isArr := cm.([]any); isArr {
				return "", ErrNode
			} else if s, isStr := cm.(string); isStr && s != "" {
				return "", ErrNode // a string's index: Node's
			}
		}
		if g, ok := jsonx.AsObject(settings.Val("general")); ok {
			id, err := bound(g.Val("defaultWorkspaceId"))
			if err != nil || id != "" {
				return id, err
			}
		}
	}
	id, err := DefaultWorkspace(ctx, db, dataDir)
	if err != nil {
		return "", ErrNode
	}
	return id, nil
}

// DefaultWorkspaceInGo reports whether Go creates the default workspace
// row; ALMA_NODE_GEN_DEFAULT_WS=1, ALMA_NODE_GEN_OWNER=1 or
// ALMA_NODE_GEN_REGISTRY=1 leave that to Node (ErrNode, the caller defers).
func DefaultWorkspaceInGo() bool {
	return os.Getenv("ALMA_NODE_GEN_DEFAULT_WS") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" && os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// DefaultWorkspace is database-sqlite.ts getOrCreateDefaultWorkspace()'s
// id: the first row whose path is <userData>/workspaces/default, else that
// directory (mkdir -p) and a new row as Drizzle inserts it ('Default', not
// temporary, shown in the list, the schema's false defaults). On a fresh
// database it is what the first channel turn needs before Node ever ran
// (G21: a lazy Node stays down). The insert is conditional, so a racing
// creator (Node's or another Go caller's) leaves one row.
func DefaultWorkspace(ctx context.Context, db *sql.DB, dataDir string) (string, error) {
	if db == nil || dataDir == "" {
		return "", ErrNode
	}
	p := filepath.Join(dataDir, "workspaces", "default")
	first := func() (string, error) {
		var id string
		err := db.QueryRowContext(ctx, `SELECT "id" FROM "workspaces" WHERE "path" = ? LIMIT 1`, p).Scan(&id)
		return id, err
	}
	id, err := first()
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if !DefaultWorkspaceInGo() {
		return "", ErrNode
	}
	if err := os.MkdirAll(p, 0o755); err != nil {
		return "", err
	}
	now := dbrow.Now()
	if _, err := db.ExecContext(ctx, `INSERT INTO "workspaces" ("id", "path", "name", "is_temporary", "show_in_list", "is_session", "is_worktree", "auto_worktree", "created_at", "updated_at")
		SELECT ?, ?, 'Default', 0, 1, 0, 0, 0, ?, ? WHERE NOT EXISTS (SELECT 1 FROM "workspaces" WHERE "path" = ?)`,
		dbrow.NewID(), p, now, now, p); err != nil {
		return "", err
	}
	return first()
}

// optStr is str(a.x): a non-empty string, else undefined (nil). ok is false
// for a value the bridge call would not have carried as a string.
func optStr(v any) (any, bool) {
	if v == nil {
		return nil, true
	}
	s, ok := v.(string)
	if !ok {
		return nil, false
	}
	if s == "" {
		return nil, true
	}
	return s, true
}

// CreateThread is the bridges' 'create-thread' call:
// databaseService.createThread(str(title) ?? 'New Chat', str(model),
// str(workspaceId), undefined, str(parentThreadId)).
func CreateThread(ctx context.Context, db *sql.DB, title string, model, workspaceID, parentThreadID any) (string, error) {
	if db == nil {
		return "", ErrNode
	}
	return createThreadIn(ctx, db, title, model, workspaceID, parentThreadID, "")
}

// CreateThreadTx is CreateThread inside tx.
func CreateThreadTx(ctx context.Context, tx *sql.Tx, title string, model, workspaceID, parentThreadID any) (string, error) {
	return createThreadIn(ctx, tx, title, model, workspaceID, parentThreadID, "")
}

// CreateThreadWithEffortTx is CreateThreadTx with an explicit reasoning_effort
// (falling back to 'medium' when empty or invalid).
func CreateThreadWithEffortTx(ctx context.Context, tx *sql.Tx, title string, model, workspaceID, parentThreadID any, reasoningEffort string) (string, error) {
	return createThreadIn(ctx, tx, title, model, workspaceID, parentThreadID, reasoningEffort)
}

// ResolvePersonalThreadEffort returns the initial reasoning_effort for a
// Personal Agent work thread:
//  1. explicit effort (e.g. dispatch --effort)
//  2. project default (workspaces.project_config.defaultReasoningEffort)
//  3. global setting (app_settings chat.newChatReasoningEffort)
//  4. parent/main thread's reasoning_effort
//  5. "medium"
func ResolvePersonalThreadEffort(ctx context.Context, db *sql.DB, explicitEffort, workspaceID, parentThreadID string) string {
	if e := strings.TrimSpace(explicitEffort); threadshttp.IsValidReasoningEffort(e) {
		return e
	}
	if db == nil {
		return "medium"
	}
	if workspaceID != "" {
		if _, pEffort, err := threadshttp.ProjectRunDefaults(db, workspaceID); err == nil {
			if e := strings.TrimSpace(pEffort); threadshttp.IsValidReasoningEffort(e) {
				return e
			}
		}
	}
	if gEffort, err := threadshttp.NewChatReasoningEffort(db); err == nil {
		if e := strings.TrimSpace(gEffort); threadshttp.IsValidReasoningEffort(e) {
			return e
		}
	}
	if parentThreadID != "" {
		var pe sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT "reasoning_effort" FROM "chat_threads" WHERE "id" = ?`, parentThreadID).Scan(&pe); err == nil {
			if e := strings.TrimSpace(pe.String); threadshttp.IsValidReasoningEffort(e) {
				return e
			}
		}
	}
	return "medium"
}

type threadExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func createThreadIn(ctx context.Context, db threadExecer, title string, model, workspaceID, parentThreadID any, reasoningEffort string) (string, error) {
	m, ok1 := optStr(model)
	ws, ok2 := optStr(workspaceID)
	parent, ok3 := optStr(parentThreadID)
	if !ok1 || !ok2 || !ok3 {
		return "", ErrNode
	}
	if title == "" {
		title = "New Chat"
	}
	effort := "medium"
	if e := strings.TrimSpace(reasoningEffort); threadshttp.IsValidReasoningEffort(e) {
		effort = e
	}
	id := dbrow.NewID()
	now := dbrow.Now()
	// The insert as Drizzle binds it: the given values, the schema defaults
	// (false, 'medium', {}), NULL for the rest.
	if _, err := db.ExecContext(ctx, `INSERT INTO "chat_threads" ("id", "title", "model", "tools", "tools_compact_view", "prompt_app_id", "workspace_id", "artifact_workspace_id", "is_generating", "is_favorited", "is_favorite_pinned", "favorite_pinned_order", "sidebar_pin_slot", "is_incognito", "enable_artifacts", "parent_thread_id", "reasoning_effort", "fast_mode", "skill_ids", "metadata", "created_at", "updated_at")
		VALUES (?, ?, ?, NULL, NULL, NULL, ?, NULL, 0, 0, 0, NULL, NULL, 0, 0, ?, ?, NULL, NULL, '{}', ?, ?)`,
		id, title, m, ws, parent, effort, now, now); err != nil {
		return "", err
	}
	return id, nil
}

// UpdateThread is the 'update-thread' call: databaseService.updateThread
// with the one string field.
func UpdateThread(ctx context.Context, db *sql.DB, threadID, key, value string) error {
	if db == nil {
		return ErrNode
	}
	updates := jsonx.NewObject()
	updates.Set(key, value)
	err := threadshttp.WriteTx(ctx, db, func(tx *sql.Tx) error {
		_, err := threadshttp.UpdateThread(tx, threadID, updates, false)
		return err
	})
	if errors.Is(err, httpx.ErrDefer) {
		return ErrNode
	}
	return err
}

// ChatLog appends one line to ~/.config/alma/groups/<prefix>_<channel>_<date>.log:
// the bridges' appendChatLog (UTC date and clock, as toISOString). botTag
// is the bot's own tag ("[Alma]" for Feishu, "[Alma (BOT)]" for Discord).
// Errors are swallowed, as Node's catch does.
func ChatLog(prefix, channelID, from, text string, isBot bool, botTag string, at time.Time, messageID string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	dir := filepath.Join(home, ".config", "alma", "groups")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	file, line := ChatLogLine(dir, prefix, channelID, from, text, isBot, botTag, at, messageID)
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o666)
	if err != nil {
		return
	}
	_, _ = f.WriteString(line)
	_ = f.Close()
}

// ChatLogLine is ChatLog's file and line.
func ChatLogLine(dir, prefix, channelID, from, text string, isBot bool, botTag string, at time.Time, messageID string) (file, line string) {
	t := at.UTC()
	file = filepath.Join(dir, prefix+"_"+channelID+"_"+t.Format("2006-01-02")+".log")
	msgTag := ""
	if messageID != "" {
		msgTag = " [msg:" + messageID + "]"
	}
	who := "[" + from + "]"
	if isBot {
		who = botTag
	}
	return file, "[" + t.Format("15:04:05") + "]" + msgTag + " " + who + ": " + strings.ReplaceAll(text, "\n", " ") + "\n"
}

const jsSpace = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

var (
	toolFileRe  = lazyre.New("([/~](?:[^" + jsSpace + "`\"'<>()\\[\\]{}])+\\.[0-9A-Za-z_]+)")
	trailPunct  = lazyre.New(`[.,;:!?)]+$`)
	lastAsstErr = errors.New("chanops: message row")
)

// ToolResultFiles is the files sendFilesFromToolResults would send from
// the thread's last top-level assistant message (alreadySent left out);
// ErrNode where Node's reading could differ.
func ToolResultFiles(ctx context.Context, db *sql.DB, threadID string, alreadySent map[string]bool) ([]string, error) {
	return ToolResultFilesFor(ctx, db, threadID, "", alreadySent)
}

// ToolResultFilesFor is ToolResultFiles for the named assistant message when
// present (falling back to the last top-level assistant message).
func ToolResultFilesFor(ctx context.Context, db *sql.DB, threadID, assistantMessageID string, alreadySent map[string]bool) ([]string, error) {
	msg, err := AssistantMessage(ctx, db, threadID, assistantMessageID)
	if err != nil {
		return nil, ErrNode
	}
	if msg == nil {
		return nil, nil
	}
	ps, ok := msg.Val("parts").([]any)
	if !ok {
		if jsonx.Truthy(msg.Val("parts")) {
			return nil, ErrNode
		}
		return nil, nil
	}
	return filesInParts(ps, alreadySent)
}

// filesInParts is sendFilesFromToolResults's loop over the parts: the
// existing regular files its tool results name.
func filesInParts(ps []any, alreadySent map[string]bool) ([]string, error) {
	home, _ := os.UserHomeDir()
	var out []string
	for _, p := range ps {
		po, ok := jsonx.AsObject(p)
		if !ok {
			return nil, ErrNode
		}
		pt, isStr := po.Val("type").(string)
		if !isStr {
			if jsonx.Truthy(po.Val("type")) {
				return nil, ErrNode
			}
			continue
		}
		if !strings.HasPrefix(pt, "tool-") {
			continue
		}
		var text string
		if s, isStr := po.Val("result").(string); isStr {
			text = s
		} else if t := po.Val("text"); jsonx.Truthy(t) {
			s, isStr := t.(string)
			if !isStr {
				return nil, ErrNode
			}
			text = s
		}
		if text == "" {
			continue
		}
		for _, m := range toolFileRe.FindAllStringSubmatch(text, -1) {
			fp := trailPunct.ReplaceAllString(m[1], "")
			if strings.HasPrefix(fp, "~") {
				if home == "" {
					return nil, ErrNode
				}
				fp = home + fp[1:]
			}
			if strings.Contains(fp, "/selfies/") || strings.Contains(fp, "/alma/selfies") || alreadySent[fp] {
				continue
			}
			st, err := os.Stat(fp)
			if err != nil || !st.Mode().IsRegular() {
				continue
			}
			out = append(out, fp)
		}
	}
	return out, nil
}

func parseRowMessage(row any) (*jsonx.Object, error) {
	var msg any
	if o, ok := jsonx.AsObject(row); ok {
		msg = o.Val("message")
	}
	if s, ok := msg.(string); ok {
		v, err := jsonx.Parse([]byte(s))
		if err != nil {
			return nil, lastAsstErr // JSON.parse throws
		}
		msg = v
	}
	m, ok := jsonx.AsObject(msg)
	if !ok {
		return nil, lastAsstErr
	}
	return m, nil
}

// LastAssistant is the thread's last top-level (non-subagent) assistant
// message (nil for none).
func LastAssistant(ctx context.Context, db *sql.DB, threadID string) (*jsonx.Object, error) {
	return AssistantMessage(ctx, db, threadID, "")
}

// AssistantMessage returns the named top-level assistant message when
// assistantMessageID is non-empty and matches a non-subagent assistant row,
// otherwise the thread's last top-level assistant message (nil for none).
func AssistantMessage(ctx context.Context, db *sql.DB, threadID, assistantMessageID string) (*jsonx.Object, error) {
	if db == nil {
		return nil, lastAsstErr
	}
	rows, err := threadshttp.ThreadMessages(db, threadID)
	if err != nil {
		return nil, err
	}
	if assistantMessageID != "" {
		for _, r := range rows {
			o, ok := jsonx.AsObject(r)
			if !ok || jsonx.Truthy(o.Val("parentToolCallId")) {
				continue
			}
			if jsonx.ToString(o.Val("id")) != assistantMessageID {
				continue
			}
			m, err := parseRowMessage(o)
			if err != nil {
				return nil, err
			}
			if m.Val("role") == "assistant" {
				return m, nil
			}
		}
	}
	for i := len(rows) - 1; i >= 0; i-- {
		if o, ok := jsonx.AsObject(rows[i]); ok && jsonx.Truthy(o.Val("parentToolCallId")) {
			continue
		}
		m, err := parseRowMessage(rows[i])
		if err != nil {
			return nil, err
		}
		if m.Val("role") == "assistant" {
			return m, nil
		}
	}
	return nil, nil
}

// Cut16 is s.substring(0, n); ok false where the cut splits a surrogate
// pair (a lone surrogate a Go string cannot carry).
func Cut16(s string, n int) (string, bool) {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s, true
	}
	if utf16.IsSurrogate(rune(u[n-1])) && u[n-1] < 0xdc00 {
		return "", false
	}
	return string(utf16.Decode(u[:n])), true
}

// Cut16Lossy is s.substring(0, n) for a bot whose bookkeeping is all Go's
// (G21): a cut through a surrogate pair keeps the lone half as U+FFFD,
// where JS would keep the half itself.
func Cut16Lossy(s string, n int) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s
	}
	return string(utf16.Decode(u[:n]))
}

// YesNo is a bridge's detectCommitment: the tool model's answer to prompt
// (the bridge's own text with the excerpt in), YES or not. ErrNode where
// Node is to ask (a plugin provider, a request Go cannot make).
func YesNo(ctx context.Context, db *sql.DB, gen *toolgen.Service, prompt string) (bool, error) {
	if gen == nil || db == nil {
		return false, ErrNode
	}
	res, err := toolmodel.Resolve(db, false)
	if err != nil {
		return false, ErrNode
	}
	model, isStr := res.Val("model").(string)
	if !isStr {
		if res.Val("model") != nil {
			return false, ErrNode
		}
		return false, nil
	}
	if model == "" {
		return false, nil
	}
	pid, mid, ok := embeddings.ParseModelString(model)
	if !ok {
		return false, nil
	}
	// getUnifiedProvider + getAIModel: no usage tracking; a plugin
	// provider's getAIModelByProviderId is Node's (ErrNode).
	usage := toolgen.Usage{Off: true}
	lm, err := gen.Model(ctx, pid, mid, usage)
	if err != nil {
		return false, ErrNode
	}
	if lm == nil {
		return false, nil
	}
	out, ok, err := gen.Prompt(ctx, pid, mid, prompt, usage)
	if errors.Is(err, toolgen.ErrNode) {
		return false, ErrNode
	}
	if err != nil || !ok {
		return false, nil
	}
	return strings.ToUpper(jsonx.TrimJS(out)) == "YES", nil
}

// VoiceSmartInstructions is tts-utils shouldSendVoiceSmart's instructions,
// verbatim: the tool model's VOICE or TEXT for a channel reply (Discord,
// Telegram).
const VoiceSmartInstructions = "You decide if an AI chat reply should be sent as a VOICE message or TEXT. Answer ONLY \"VOICE\" or \"TEXT\".\n\n" +
	"Choose VOICE when:\n" +
	"- The reply is short and emotional (greetings, reactions, exclamations)\n" +
	"- The reply is playful, funny, or warm\n" +
	"- Someone just sent a voice message (always reply voice)\n" +
	"- The reply is a short casual chat message (1-2 sentences)\n" +
	"- It would feel more natural spoken than typed\n\n" +
	"Choose TEXT when:\n" +
	"- The reply contains code, links, commands, or technical content\n" +
	"- The reply is long (>3 sentences) or complex\n" +
	"- The reply contains structured information (lists, steps)\n" +
	"- The reply is a formal or informational answer\n" +
	"- Reading is more practical than listening\n\n" +
	"In group chats, lean slightly towards TEXT unless the reply is clearly better as voice.\n" +
	"In private chats, be more willing to use voice for casual conversation."
