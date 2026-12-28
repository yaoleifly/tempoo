package telegrambridge

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/memplatform"
)

// The private chat logs, ~/.config/alma/chats/<chatId>_<date>.log:
// TelegramBot.appendToChatLog (telegram-bot.ts). For a bot whose brain is
// Go's the Go server is their only writer; each of Node's call sites (the
// media and text branches, sendMessage's bot replies, MessageBridge's
// logSentMessageId, updateGroupVoiceTranscription) posts
//
//	{op:'group-history', call:'chat-log', chatId, from, text, isBot, timestamp, messageId?, userId?, username?}
//
// through the ledger's promise chain, so the lines land in call order.
// Node's line has no dedup: every call appends one line. timestamp is
// Node's Date.now() at the call, so the file and the clock are Node's.
//
// ALMA_NODE_TG_CHATLOG=1 (Go's env) keeps the writes in Node: start
// answers chatLog:false.

// EnvNodeChatLog keeps the private chat logs' writes in Node.
const EnvNodeChatLog = "ALMA_NODE_TG_CHATLOG"

func chatLogInGo() bool { return !nodeKeeps(EnvNodeChatLog) }

// chatLogs logs each file the first time Go writes it.
type chatLogs struct {
	mu   sync.Mutex
	seen map[string]bool
}

// jsISO is new Date(ms).toISOString() split into its date and its
// HH:MM:SS, for the years toISOString writes with four digits; ok is false
// otherwise (Node then writes the line itself).
func jsISO(v any) (date, clock string, ok bool) {
	f, isNum := v.(float64)
	if !isNum || math.IsNaN(f) || math.IsInf(f, 0) {
		return "", "", false
	}
	ms := int64(math.Trunc(f)) // TimeClip
	t := time.UnixMilli(ms).UTC()
	if t.Year() < 0 || t.Year() > 9999 {
		return "", "", false
	}
	return t.Format("2006-01-02"), t.Format("15:04:05"), true
}

// chatLogLine is appendToChatLog's file and line; ok is false when Go
// does not write it the same way (Node writes it).
func chatLogLine(dir string, body *jsonx.Object) (file, line string, ok bool) {
	date, clock, ok := jsISO(body.Val("timestamp"))
	if !ok {
		return "", "", false
	}
	text, isStr := body.Val("text").(string)
	if !isStr {
		// text.replace throws in Node; the catch writes nothing.
		return "", "", true
	}
	chatID, hasChat := body.Get("chatId")
	file = filepath.Join(dir, jsTmpl(chatID, hasChat)+"_"+date+".log")
	msgTag := ""
	if m, has := body.Get("messageId"); has && jsTruthy(m) {
		msgTag = " [msg:" + jsonx.ToString(m) + "]"
	}
	isBot := jsTruthy(body.Val("isBot"))
	userTag := ""
	if u, has := body.Get("userId"); !isBot && has && jsTruthy(u) {
		name := "unknown"
		if n, has := body.Get("username"); has && jsTruthy(n) {
			name = jsonx.ToString(n)
		}
		userTag = " (@" + name + ") [id:" + jsonx.ToString(u) + "]"
	}
	who := "[Alma]"
	if !isBot {
		from, hasFrom := body.Get("from")
		who = "[" + memplatform.SenderName(jsTmpl(from, hasFrom)) + userTag + "]"
	}
	return file, "[" + clock + "]" + msgTag + " " + who + ": " + strings.ReplaceAll(text, "\n", " ") + "\n", true
}

// chatLog writes one line; false when Node is to write it.
func (s *Service) chatLog(body *jsonx.Object) bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	dir := filepath.Join(home, ".config", "alma", "chats")
	file, line, ok := chatLogLine(dir, body)
	if !ok {
		return false
	}
	if line == "" {
		return true
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return true // Node's catch: nothing written
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o666)
	if err != nil {
		return true
	}
	_, _ = f.WriteString(line)
	_ = f.Close()
	s.sentLineWritten(body)
	s.logs.mu.Lock()
	first := !s.logs.seen[file]
	if s.logs.seen == nil {
		s.logs.seen = map[string]bool{}
	}
	s.logs.seen[file] = true
	s.logs.mu.Unlock()
	if first {
		s.cfg.Logf("[TelegramBrain] chat log written in Go: %s", filepath.Base(file))
	}
	return true
}
