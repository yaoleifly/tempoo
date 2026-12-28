package telegrambridge

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/memplatform"
)

// The group metadata (G13f): TelegramBot's groupMeta (title, type, the
// members seen, last activity), activeTopicId (the forum topic a group last
// wrote in), the group logs (groups/<chatId>_<date>.log) and the directory
// they are listed in (groups/README.md), telegram-bot.ts. For a bot whose
// ledger is Go's they live here, per bot as in Node, and Node's TelegramBot
// writes and reads them through {op:'group-history', call, ...}:
//
//	add        {…, username?, isBotUser?, userId?, timestamp}  addToGroupHistory's member and log halves
//	meta       {chatId, title, type}                updateGroupMeta (Node runs autoProfileGroupMembers)
//	member     {chatId, name, username?, isBot, userId?, readme?}  a member learned from the Bot API
//	meta-init  {chatId, title, type, members, lastActive}  initGroupMetaFromLogs
//	meta-left  {chatId}                             leaveGroup's " [LEFT]"
//	readme     {now?}                               debouncedUpdateGroupReadme (now: updateGroupReadme)
//	topic      {chatId, topicId}                    activeTopicId.set
//	meta-view  → [[chatId, {title, type, members}]…]  the readers' view (members: the count)
//
// With these in Go a group turn's input and its sends need nothing of
// Node's (turninput.go, sends.go). ALMA_NODE_TG_GROUP=1 (or the ledger in
// Node) keeps them in Node: the start op answers group:false.

// EnvNodeGroup keeps the group metadata, logs and topics in Node.
const EnvNodeGroup = "ALMA_NODE_TG_GROUP"

func groupInGo() bool { return os.Getenv(EnvNodeLedger) != "1" && !nodeKeeps(EnvNodeGroup) }

const groupReadmeDebounce = 10 * time.Second

type groupMember struct {
	name     string
	username any // undefined (nil) or a string
	isBot    bool
	userID   any // undefined (nil) or a number
}

type groupInfo struct {
	title, typ  string
	members     []*groupMember // a Map: insertion order
	lastActive  float64
	memberIndex map[string]int
}

func (g *groupInfo) setMember(m *groupMember) {
	if g.memberIndex == nil {
		g.memberIndex = map[string]int{}
	}
	if i, ok := g.memberIndex[m.name]; ok {
		g.members[i] = m
		return
	}
	g.memberIndex[m.name] = len(g.members)
	g.members = append(g.members, m)
}

type groupMeta struct {
	dir  string // ~/.config/alma/groups
	logf func(string, ...any)

	mu     sync.Mutex
	order  []int64
	meta   map[int64]*groupInfo
	topics map[int64]any
	timer  *time.Timer
}

func newGroupMeta(logf func(string, ...any)) *groupMeta {
	dir := ""
	if home, err := os.UserHomeDir(); err == nil {
		dir = filepath.Join(home, ".config", "alma", "groups")
	}
	return &groupMeta{dir: dir, logf: logf, meta: map[int64]*groupInfo{}, topics: map[int64]any{}}
}

func (g *groupMeta) setLocked(id int64, info *groupInfo) {
	if _, ok := g.meta[id]; !ok {
		g.order = append(g.order, id)
	}
	g.meta[id] = info
}

// title is groupMeta.get(chatId)?.title ("" with ok false: none).
func (g *groupMeta) title(chatID int64) (string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if m := g.meta[chatID]; m != nil {
		return m.title, true
	}
	return "", false
}

func (g *groupMeta) memberCount(chatID int64) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if m := g.meta[chatID]; m != nil {
		return len(m.members)
	}
	return 0
}

// topic is activeTopicId.get(chatId) (nil: none).
func (g *groupMeta) topic(chatID int64) any {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.topics[chatID]
}

// added is addToGroupHistory after the history: the member, the log line.
func (g *groupMeta) added(chatID int64, from, text string, isBot bool, username any, isBotUser bool, userID any, ts float64, messageID any) {
	if !isBot && from != "Alma" {
		g.mu.Lock()
		if m := g.meta[chatID]; m != nil {
			m.setMember(&groupMember{name: from, username: username, isBot: isBotUser, userID: userID})
		}
		g.mu.Unlock()
	}
	g.appendLog(chatID, from, text, isBot, ts, messageID)
}

// isoUTC is new Date(ms).toISOString() (ok false: an invalid date throws).
func isoUTC(ms float64) (string, bool) {
	if math.IsNaN(ms) || math.IsInf(ms, 0) || math.Abs(ms) > 8.64e15 {
		return "", false
	}
	t := time.UnixMilli(int64(ms)).UTC()
	if t.Year() < 0 || t.Year() > 9999 {
		return "", false
	}
	return t.Format("2006-01-02T15:04:05.000Z"), true
}

// appendLog is appendToGroupLog: errors are ignored, as there.
func (g *groupMeta) appendLog(chatID int64, from, text string, isBot bool, ts float64, messageID any) {
	if g.dir == "" {
		return
	}
	iso, ok := isoUTC(ts)
	if !ok {
		return
	}
	if err := os.MkdirAll(g.dir, 0o755); err != nil {
		return
	}
	tag := ""
	if argTruthy(messageID) {
		tag = " [msg:" + jsonx.ToString(messageID) + "]"
	}
	who := "[" + from + "]"
	if isBot {
		who = "[" + from + " (BOT)]"
	}
	line := "[" + iso[11:19] + "]" + tag + " " + who + ": " + strings.ReplaceAll(text, "\n", " ") + "\n"
	f, err := os.OpenFile(filepath.Join(g.dir, jsonx.FormatNumber(float64(chatID))+"_"+iso[:10]+".log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, werr := f.WriteString(line)
	_ = f.Close()
	if werr != nil {
		return
	}
	g.mu.Lock()
	if m := g.meta[chatID]; m != nil {
		m.lastActive = ts
	}
	g.mu.Unlock()
	g.debounceReadme()
}

// debounceReadme is debouncedUpdateGroupReadme: one write 10 s after the
// first change (later changes do not push it back).
func (g *groupMeta) debounceReadme() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.timer != nil {
		return
	}
	g.timer = time.AfterFunc(groupReadmeDebounce, func() {
		g.mu.Lock()
		g.timer = nil
		g.mu.Unlock()
		g.writeReadme()
	})
}

// writeReadme is updateGroupReadme: errors are ignored, as there.
func (g *groupMeta) writeReadme() {
	if g.dir == "" {
		return
	}
	if err := os.MkdirAll(g.dir, 0o755); err != nil {
		return
	}
	path := filepath.Join(g.dir, "README.md")
	notes := ""
	if b, err := os.ReadFile(path); err == nil {
		content := jsonx.DecodeUTF8(b)
		if i := strings.Index(content, "## Notes\n"); i >= 0 {
			notes = jsonx.TrimJS(content[i+len("## Notes\n"):])
		}
	} else if !os.IsNotExist(err) {
		return
	}
	ents, err := os.ReadDir(g.dir)
	if err != nil {
		return
	}
	var gids []string
	counts := map[string]int{}
	for _, e := range ents {
		n := e.Name()
		if !strings.HasSuffix(n, ".log") {
			continue
		}
		gid, _, _ := strings.Cut(n, "_")
		if _, ok := counts[gid]; !ok {
			gids = append(gids, gid)
		}
		counts[gid]++
	}
	lines := []string{"# Telegram Groups", "", "Auto-generated directory of Alma's Telegram group chats.", "", "## Groups", ""}
	g.mu.Lock()
	for _, id := range g.order {
		m := g.meta[id]
		key := jsonx.FormatNumber(float64(id))
		var members []string
		for i, mb := range m.members {
			if i == 20 {
				break
			}
			tag := ""
			if jsTruthy(mb.username) {
				tag = "@" + jsonx.ToString(mb.username)
			}
			bot := ""
			if mb.isBot {
				bot = " 🤖"
			}
			uid := ""
			if argTruthy(mb.userID) {
				uid = " [id:" + jsonx.ToString(mb.userID) + "]"
			}
			if tag != "" {
				members = append(members, memplatform.SenderName(mb.name)+" ("+tag+uid+bot+")")
			} else {
				members = append(members, memplatform.SenderName(mb.name)+uid+bot)
			}
		}
		iso, ok := isoUTC(m.lastActive)
		if !ok {
			g.mu.Unlock()
			return // toISOString throws: nothing is written
		}
		known := strings.Join(members, ", ")
		if known == "" {
			known = "none yet"
		}
		lines = append(lines,
			"### "+m.title,
			"- **Chat ID:** `"+key+"`",
			"- **Type:** "+m.typ,
			"- **Known members:** "+known,
			"- **Log files:** "+strconv.Itoa(counts[key])+" day(s)",
			"- **Last active:** "+strings.Replace(iso, "T", " ", 1)[:19],
			"- **View history:** `alma group history "+key+"`",
			"- **Search:** `alma group search <keyword>`",
			"")
	}
	for _, gid := range gids {
		f := jsonx.StringToNumber(gid)
		if f == math.Trunc(f) && !math.IsInf(f, 0) {
			if _, ok := g.meta[int64(f)]; ok {
				continue
			}
		}
		lines = append(lines, "### Unknown Group", "- **Chat ID:** `"+gid+"`", "- **Log files:** "+strconv.Itoa(counts[gid])+" day(s)", "- **View history:** `alma group history "+gid+"`", "")
	}
	g.mu.Unlock()
	lines = append(lines, "## File Format", "",
		"Log files: `<chatId>_<YYYY-MM-DD>.log`",
		"Each line: `[HH:MM:SS] [SenderName]: message text`",
		"Bot messages: `[HH:MM:SS] [Alma]: message text`",
		"")
	if notes != "" {
		lines = append(lines, "## Notes", notes)
	}
	_ = os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

// op answers the group metadata's calls; handled is false for another call.
func (g *groupMeta) op(body *jsonx.Object) (result any, handled bool) {
	chatID := num(body.Val("chatId"))
	switch str(body.Val("call")) {
	case "meta":
		g.mu.Lock()
		if m := g.meta[chatID]; m != nil {
			m.title, m.typ = str(body.Val("title")), str(body.Val("type"))
		} else {
			g.setLocked(chatID, &groupInfo{title: str(body.Val("title")), typ: str(body.Val("type")), lastActive: float64(nowMS())})
		}
		g.mu.Unlock()
	case "member":
		g.mu.Lock()
		if m := g.meta[chatID]; m != nil {
			m.setMember(&groupMember{name: str(body.Val("name")), username: body.Val("username"), isBot: jsonx.Truthy(body.Val("isBot")), userID: body.Val("userId")})
		}
		g.mu.Unlock()
		if jsonx.Truthy(body.Val("readme")) {
			g.debounceReadme()
		}
	case "meta-init":
		info := &groupInfo{title: str(body.Val("title")), typ: str(body.Val("type"))}
		for _, n := range strList(body.Val("members")) {
			info.setMember(&groupMember{name: n})
		}
		info.lastActive, _ = argNum(body.Val("lastActive"))
		g.mu.Lock()
		g.setLocked(chatID, info)
		g.mu.Unlock()
	case "meta-left":
		g.mu.Lock()
		if m := g.meta[chatID]; m != nil {
			m.title += " [LEFT]"
		}
		g.mu.Unlock()
		g.debounceReadme()
	case "readme":
		if jsonx.Truthy(body.Val("now")) {
			g.writeReadme()
		} else {
			g.debounceReadme()
		}
	case "topic":
		if t := body.Val("topicId"); argTruthy(t) {
			g.mu.Lock()
			g.topics[chatID] = t
			g.mu.Unlock()
		}
	case "meta-view":
		g.mu.Lock()
		defer g.mu.Unlock()
		_, one := body.Get("chatId")
		out := []any{}
		for _, id := range g.order {
			if one && id != chatID {
				continue
			}
			m := g.meta[id]
			out = append(out, []any{float64(id), obj("title", m.title, "type", m.typ, "members", float64(len(m.members)))})
		}
		return out, true
	default:
		return nil, false
	}
	return true, true
}

// groupAdded is Node's add {chatId, from, text, isBot, messageId,
// username, isBotUser, userId, timestamp}: the member and the log line.
func (b *Bot) groupAdded(body *jsonx.Object) {
	ts, ok := argNum(body.Val("timestamp"))
	if !ok {
		ts = float64(nowMS())
	}
	b.groups.added(num(body.Val("chatId")), str(body.Val("from")), str(body.Val("text")), jsonx.Truthy(body.Val("isBot")),
		body.Val("username"), jsonx.Truthy(body.Val("isBotUser")), body.Val("userId"), ts, body.Val("messageId"))
}
