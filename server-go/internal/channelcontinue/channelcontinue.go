// Package channelcontinue is the bots' /continue (channel-continue.ts): a
// Telegram, Feishu/Lark, Discord or WeChat chat picks up a conversation the
// user had in the Alma app, so switching apps does not mean starting over.
//
// The chat's mapping to that thread is marked attached: the thread stays a
// desktop thread (in the sidebar, live in the window, its toasts and memory
// namespace its own), and only the turns sent from the chat are channel
// turns, told by their source.
package channelcontinue

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/dbrow"
)

// Choices is how many recent desktop threads `/continue <n>` picks from.
const Choices = 5

// Lang is the language a bot already answers its commands in.
type Lang int

const (
	ZH Lang = iota
	EN
)

// Thread is one desktop thread a chat can continue.
type Thread struct {
	ID      string
	Title   string
	Current bool // the chat is attached to it now
}

// HelpLine is the /continue line of a bot's /help.
func HelpLine(l Lang) string {
	if l == EN {
		return "/continue [number] - Continue a conversation from the Alma app"
	}
	return "/continue [序号] - 接着聊 Alma 桌面上的对话"
}

// hidden is what keeps a thread out of the desktop list or marks it as
// the system's: cron runs, team channels, room lanes, personal-agent runs, lead
// children and archived threads.
func hidden(title string, meta map[string]any) bool {
	if strings.HasPrefix(title, "⏰ Cron:") {
		return true
	}
	for _, k := range []string{"isCron", "cronFor", "teamChannel", "botLane", "personalRun", "leadParentId"} {
		if truthy(meta[k]) {
			return true
		}
	}
	return meta["gtdStatus"] == "archived"
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return x != ""
	}
	return true
}

// Recent is the desktop threads, most recently active first: made and used
// in the app (at least one message), not a channel's own thread, not
// incognito, a prompt app's, archived or the system's.
func Recent(ctx context.Context, db *sql.DB, platform, chatID, userID string, limit int) ([]Thread, error) {
	current := ""
	err := db.QueryRowContext(ctx, `SELECT thread_id FROM channel_mappings WHERE platform = ? AND external_chat_id = ? AND external_user_id = ? AND is_active = 1`,
		platform, chatID, userID).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT t.id, t.title, t.metadata FROM chat_threads t
		WHERE t.prompt_app_id IS NULL AND COALESCE(t.is_incognito, 0) = 0
		  AND NOT EXISTS (SELECT 1 FROM channel_mappings cm WHERE cm.thread_id = t.id AND COALESCE(cm.attached, 0) = 0)
		  AND EXISTS (SELECT 1 FROM chat_messages m WHERE m.thread_id = t.id)
		ORDER BY t.updated_at DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Thread
	for rows.Next() && len(out) < limit {
		var id, title string
		var meta sql.NullString
		if err := rows.Scan(&id, &title, &meta); err != nil {
			return nil, err
		}
		var m map[string]any
		if meta.Valid {
			_ = json.Unmarshal([]byte(meta.String), &m)
		}
		if hidden(title, m) {
			continue
		}
		out = append(out, Thread{ID: id, Title: title, Current: id == current})
	}
	return out, rows.Err()
}

// Attach points the chat (this sender's mapping key) at threadID, as
// setActiveChannelMapping does, with the mapping marked attached.
func Attach(ctx context.Context, db *sql.DB, platform, chatID, userID, threadID string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := isoNow()
	if _, err := tx.ExecContext(ctx, `UPDATE channel_mappings SET is_active = 0, updated_at = ? WHERE platform = ? AND external_chat_id = ? AND external_user_id = ?`,
		now, platform, chatID, userID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE channel_mappings SET is_active = 1, attached = 1, updated_at = ? WHERE platform = ? AND external_chat_id = ? AND external_user_id = ? AND thread_id = ?`,
		now, platform, chatID, userID, threadID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO channel_mappings (id, platform, external_chat_id, external_user_id, thread_id, is_active, attached, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 1, 1, ?, ?)`,
			dbrow.NewID(), platform, chatID, userID, threadID, now, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// IsAttached reports whether a chat follows threadID by /continue: the
// thread is the app's, so a bot leaves its workspace and model alone and
// does not fork it when busy.
func IsAttached(db *sql.DB, threadID string) bool {
	if db == nil || threadID == "" {
		return false
	}
	var one int
	return db.QueryRow(`SELECT 1 FROM channel_mappings WHERE thread_id = ? AND attached = 1 LIMIT 1`, threadID).Scan(&one) == nil
}

// SourceIsPlatform reports whether a turn's source is this bot's: an
// attached thread's replies reach the chat only for the chat's own turns.
func SourceIsPlatform(source, platform string) bool {
	switch platform {
	case "telegram":
		return source == "telegram" || source == "telegram-group"
	case "feishu", "lark":
		return source == "feishu" || source == "lark"
	}
	return source != "" && source == platform
}

// Gist is one line of the thread's last exchange: the start of the last
// top-level assistant text, else of the last user message.
func Gist(ctx context.Context, db *sql.DB, threadID string) (string, error) {
	rows, err := db.QueryContext(ctx, `SELECT message FROM chat_messages WHERE thread_id = ? AND parent_tool_call_id IS NULL ORDER BY created_at DESC, rowid DESC LIMIT 40`, threadID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	user := ""
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return "", err
		}
		var m struct {
			Role  string `json:"role"`
			Parts []struct {
				Type             string `json:"type"`
				Text             string `json:"text"`
				ParentToolCallID string `json:"parentToolCallId"`
			} `json:"parts"`
		}
		if json.Unmarshal([]byte(raw), &m) != nil {
			continue
		}
		var texts []string
		for _, p := range m.Parts {
			if p.Type == "text" && p.ParentToolCallID == "" && strings.TrimSpace(p.Text) != "" {
				texts = append(texts, p.Text)
			}
		}
		line := oneLine(strings.Join(texts, "\n"))
		if line == "" {
			continue
		}
		if m.Role == "assistant" {
			return line, rows.Err()
		}
		if m.Role == "user" && user == "" {
			user = line
		}
	}
	return user, rows.Err()
}

const gistMax = 100

// oneLine is the first non-empty line, light Markdown dropped, clamped.
func oneLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "#>*-` "))
		l = strings.ReplaceAll(l, "**", "")
		if l == "" {
			continue
		}
		if r := []rune(l); len(r) > gistMax {
			return strings.TrimSpace(string(r[:gistMax])) + "…"
		}
		return l
	}
	return ""
}

func titleOf(t Thread) string {
	if strings.TrimSpace(t.Title) == "" {
		return "Untitled"
	}
	return t.Title
}

// Who is what a bot knows about the people who write to it.
type Who struct {
	// Owner is the owner's user id on this platform ("" when Alma was never
	// told it), Key the name USER.md keeps it under.
	Owner, Key string
	// Listed: the writer got here through a list of people the user keeps.
	Listed bool
}

// mayContinue reports whether userID may open the desktop's conversations:
// the owner; where Alma does not know the owner, the people on the user's
// list, else the first person who ever wrote to this bot directly.
func mayContinue(ctx context.Context, db *sql.DB, platform, userID string, w Who) (bool, error) {
	if w.Owner != "" {
		return userID == w.Owner, nil
	}
	if w.Listed {
		return true, nil
	}
	var first string
	err := db.QueryRowContext(ctx, `SELECT external_user_id FROM channel_mappings WHERE platform = ? AND external_user_id != 'group' ORDER BY created_at, rowid LIMIT 1`, platform).Scan(&first)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return first == userID, err
}

func ownerOnlyText(l Lang, key, userID string) string {
	if l == EN {
		s := "/continue opens the owner's conversations in the Alma app, so only the owner can use it."
		if key != "" {
			s += "\nIf that is you, ask Alma on your computer to add this to USER.md: " + key + ": \"" + userID + "\""
		}
		return s
	}
	s := "/continue 会打开主人在 Alma 桌面上的对话，只有主人能用。"
	if key != "" {
		s += "\n如果你就是主人，在电脑上让 Alma 把这一行写进 USER.md：" + key + ": \"" + userID + "\""
	}
	return s
}

// Run is /continue [n] for one chat: it attaches the chat and returns the
// reply. isGroup refuses it: a group would see the user's desktop history;
// w says whose direct message it is.
func Run(ctx context.Context, db *sql.DB, l Lang, platform, chatID, userID, args string, isGroup bool, w Who) (string, error) {
	if isGroup {
		if l == EN {
			return "/continue works in a direct message with the bot, so your Alma conversations stay private.", nil
		}
		return "/continue 只能在和机器人的私聊里用，桌面上的对话不会发到群里。", nil
	}
	if db == nil {
		return "", errors.New("database not open")
	}
	if ok, err := mayContinue(ctx, db, platform, userID, w); err != nil {
		return "", err
	} else if !ok {
		return ownerOnlyText(l, w.Key, userID), nil
	}
	list, err := Recent(ctx, db, platform, chatID, userID, Choices)
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		if l == EN {
			return "No conversations in the Alma app to continue yet.", nil
		}
		return "Alma 桌面上还没有可以接着聊的对话。", nil
	}
	args = strings.TrimSpace(args)
	pick := 1
	if args != "" {
		n, err := strconv.Atoi(args)
		if err != nil || strings.TrimLeft(args, "0123456789") != "" || n < 1 || n > len(list) {
			return listText(l, list), nil
		}
		pick = n
	}
	t := list[pick-1]
	if err := Attach(ctx, db, platform, chatID, userID, t.ID); err != nil {
		return "", err
	}
	gist, err := Gist(ctx, db, t.ID)
	if err != nil {
		return "", err
	}
	return attachedText(l, t, gist, len(list) > 1 && args == ""), nil
}

func attachedText(l Lang, t Thread, gist string, more bool) string {
	var b strings.Builder
	if l == EN {
		fmt.Fprintf(&b, "✅ Continuing \"%s\" from the Alma app.", titleOf(t))
		if gist != "" {
			b.WriteString("\nLast: " + gist)
		}
		if more {
			b.WriteString("\nAnother one: /continue list")
		}
		return b.String()
	}
	fmt.Fprintf(&b, "✅ 已接上桌面对话: \"%s\"", titleOf(t))
	if gist != "" {
		b.WriteString("\n上次：" + gist)
	}
	if more {
		b.WriteString("\n换一个：/continue list")
	}
	return b.String()
}

func listText(l Lang, list []Thread) string {
	lines := make([]string, len(list))
	for i, t := range list {
		mark := ""
		if t.Current {
			mark = " ✅"
		}
		lines[i] = fmt.Sprintf("%d. %s%s", i+1, titleOf(t), mark)
	}
	if l == EN {
		return "Recent conversations in the Alma app:\n\n" + strings.Join(lines, "\n") + "\n\nSend /continue <number> to pick one."
	}
	return "Alma 桌面上最近的对话：\n\n" + strings.Join(lines, "\n") + "\n\n发送 /continue <序号> 接着聊。"
}

func isoNow() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }
