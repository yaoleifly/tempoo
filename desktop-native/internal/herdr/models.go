package herdr

// The chat half of origin src/lib/herdr/models.ts: transcript items, their
// parsing, and the small text helpers the chat pane uses. The pane and
// snapshot half is H1's (types.go); chat_mirror.go mirrors what this file
// needs of it until the integrator unifies them.

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// ChatImage is HerdrImage: a backend path or URL of an image.
type ChatImage struct {
	URL string `json:"url"`
}

// ToolCall is HerdrToolCall.
type ToolCall struct {
	ID           string
	Name         string
	Summary      string
	Input        map[string]any
	Result       string
	HasResult    bool
	ResultImages []ChatImage
	IsError      bool
	Done         bool
	StartedAt    time.Time
}

// ChatItemKind: user | assistant | thinking | tool | notice | recap | teammate.
type ChatItemKind string

const (
	KindUser      ChatItemKind = "user"
	KindAssistant ChatItemKind = "assistant"
	KindThinking  ChatItemKind = "thinking"
	KindTool      ChatItemKind = "tool"
	KindNotice    ChatItemKind = "notice"
	KindRecap     ChatItemKind = "recap"
	KindTeammate  ChatItemKind = "teammate"
)

// ChatItem is HerdrChatItem.
type ChatItem struct {
	ID      string
	Kind    ChatItemKind
	Text    string
	From    string
	Summary string
	// Ask: of a recap Alma made, what the user first asked of the session.
	Ask    string
	Images []ChatImage
	Tool   *ToolCall
	Queued bool
	// Command: "input" (a slash command the agent ran) or "output".
	Command string
	// OnTerminal: an echo the chat put in itself.
	OnTerminal bool
	// Streaming: a pi reply still being written; the finished one comes with the same ID.
	Streaming bool
	Time      time.Time
}

// QueuedMessage is HerdrQueuedMessage. SendKeys are the keys that have the
// agent take what waits at its next step, read off its screen (agy's alt+m);
// Claude Code's are SendQueuedNowKeys. Editable: the agent gives it back to
// be changed (ChatBackend.TakeQueued); a host from before that doesn't say so.
type QueuedMessage struct {
	ID       string
	Text     string
	SendKeys []string
	Editable bool
}

// CanEditQueued tells whether the queued messages can be taken back. They
// come back together, so all of them have to be.
func CanEditQueued(queued []QueuedMessage) bool {
	for _, q := range queued {
		if !q.Editable {
			return false
		}
	}
	return len(queued) > 0
}

// SendNowKeys are the keys that have the agent take the queued messages now,
// nil when it has none.
func SendNowKeys(agent string, queued []QueuedMessage) []string {
	if agent == "claude" {
		return SendQueuedNowKeys
	}
	for _, q := range queued {
		if len(q.SendKeys) > 0 {
			return q.SendKeys
		}
	}
	return nil
}

// TodoItem is one task in a pane's current todo list.
type TodoItem struct {
	Content    string
	Status     string // "pending" | "in_progress" | "completed"
	ActiveForm string
}

// ChatPage is HerdrChatPage.
type ChatPage struct {
	Items      []ChatItem
	Start, End int
}

// AgentSettings is HerdrAgentSettings; "" / 0 is null.
type AgentSettings struct {
	Model string
	// ModelProvider is the provider Model is of, where the transcript says it
	// apart from the name (OpenCode).
	ModelProvider  string
	Effort         string
	Cwd            string
	GitBranch      string
	PermissionMode string
	ContextTokens  int
	// What the Claude Code session was configured with (claude-models.ts):
	// the model each /model alias was pointed at, the other model IDs set
	// up, and the one it starts on.
	Aliases      map[string]string
	Configured   []string
	DefaultModel string
	// What it starts on and with, an alias as is ("opus"): what the chat
	// names until a reply or /model, /effort says.
	StartModel  string
	StartEffort string
}

var chatKinds = map[string]bool{"user": true, "assistant": true, "thinking": true, "tool": true, "notice": true, "recap": true, "teammate": true}

func chatJstr(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

func chatJnum(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case int:
		return float64(n), true
	}
	return 0, false
}

func parseImages(v any) []ChatImage {
	list, _ := v.([]any)
	var out []ChatImage
	for _, j := range list {
		m, _ := j.(map[string]any)
		if u, ok := chatJstr(m["url"]); ok && u != "" {
			out = append(out, ChatImage{URL: u})
		}
	}
	return out
}

func parseTool(j map[string]any) *ToolCall {
	id, _ := chatJstr(j["id"])
	name, _ := chatJstr(j["name"])
	if id == "" || name == "" {
		return nil
	}
	t := &ToolCall{ID: id, Name: name}
	t.Summary, _ = chatJstr(j["summary"])
	if in, ok := j["input"].(map[string]any); ok {
		t.Input = in
	} else {
		t.Input = map[string]any{}
	}
	t.Result, t.HasResult = chatJstr(j["result"])
	t.ResultImages = parseImages(j["result_images"])
	t.IsError = j["is_error"] == true
	t.Done = j["done"] == true
	if ts, ok := chatJstr(j["started_at"]); ok && ts != "" {
		if tm, err := time.Parse(time.RFC3339Nano, ts); err == nil {
			t.StartedAt = tm
		}
	}
	return t
}

// ParseChatItem is parseChatItem; ok is false for what it can't read.
func ParseChatItem(v any) (ChatItem, bool) {
	j, _ := v.(map[string]any)
	id, _ := chatJstr(j["id"])
	kind, _ := chatJstr(j["kind"])
	if id == "" || !chatKinds[kind] {
		return ChatItem{}, false
	}
	it := ChatItem{ID: id, Kind: ChatItemKind(kind)}
	it.Text, _ = chatJstr(j["text"])
	it.From, _ = chatJstr(j["from"])
	it.Summary, _ = chatJstr(j["summary"])
	it.Images = parseImages(j["images"])
	if tj, ok := j["tool"].(map[string]any); ok {
		it.Tool = parseTool(tj)
	}
	it.Queued = j["queued"] == true
	it.Streaming = j["streaming"] == true
	if c, _ := chatJstr(j["command"]); c == "input" || c == "output" {
		it.Command = c
	}
	if ts, _ := chatJstr(j["time"]); ts != "" {
		if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
			it.Time = t
		}
	}
	return it, true
}

// ParseQueued is parseQueued.
func ParseQueued(v any) []QueuedMessage {
	list, _ := v.([]any)
	var out []QueuedMessage
	for _, q := range list {
		m, _ := q.(map[string]any)
		id, _ := chatJstr(m["id"])
		text, ok := chatJstr(m["text"])
		if id != "" && ok {
			var keys []string
			list, _ := m["send_keys"].([]any)
			for _, k := range list {
				if s, ok := k.(string); ok && s != "" {
					keys = append(keys, s)
				}
			}
			editable, _ := m["editable"].(bool)
			out = append(out, QueuedMessage{ID: id, Text: text, SendKeys: keys, Editable: editable})
		}
	}
	return out
}

func normalizeTodoStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "completed", "done":
		return "completed"
	case "in_progress", "in-progress":
		return "in_progress"
	default:
		return "pending"
	}
}

func parseTodoList(v any, primaryKey string) ([]TodoItem, bool) {
	list, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]TodoItem, 0, len(list))
	for _, raw := range list {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		str := func(k string) string {
			s, _ := chatJstr(m[k])
			return strings.TrimSpace(s)
		}
		content := str(primaryKey)
		if content == "" && primaryKey != "content" {
			content = str("content")
		}
		if content == "" && primaryKey != "step" {
			content = str("step")
		}
		if content == "" && primaryKey != "title" {
			content = str("title")
		}
		if content == "" {
			continue
		}
		out = append(out, TodoItem{
			Content:    content,
			Status:     normalizeTodoStatus(str("status")),
			ActiveForm: str("activeForm"),
		})
	}
	return out, true
}

// ParseTodos decodes the server's `todos` array.
func ParseTodos(v any) []TodoItem {
	todos, ok := parseTodoList(v, "content")
	if !ok {
		return nil
	}
	return todos
}

// ExtractTodosFromTool extracts a todo list from a single tool call if it is a
// known todo/plan tool. ok is true even for an explicit clear when done is true.
func ExtractTodosFromTool(t *ToolCall) ([]TodoItem, bool) {
	if t == nil || t.IsError {
		return nil, false
	}
	var (
		todos []TodoItem
		ok    bool
	)
	switch t.Name {
	case "TodoWrite", "todo_write", "todowrite":
		todos, ok = parseTodoList(t.Input["todos"], "content")
	case "update_plan":
		todos, ok = parseTodoList(t.Input["plan"], "step")
	case "update_steps":
		todos, ok = parseTodoList(t.Input["steps"], "title")
	default:
		return nil, false
	}
	if !ok || (len(todos) == 0 && !t.Done) {
		return nil, false
	}
	return todos, true
}

// ExtractTodosFromItems finds the newest todo tool update in items.
func ExtractTodosFromItems(items []ChatItem) ([]TodoItem, bool) {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind != KindTool || items[i].Tool == nil {
			continue
		}
		if todos, ok := ExtractTodosFromTool(items[i].Tool); ok {
			return todos, true
		}
	}
	return nil, false
}

// TodosSignature returns a stable fingerprint for a todo list so UI dismiss
// state clears automatically whenever tasks or statuses change.
func TodosSignature(todos []TodoItem) string {
	if len(todos) == 0 {
		return ""
	}
	var b strings.Builder
	for i, td := range todos {
		if i > 0 {
			b.WriteByte('\x1f')
		}
		b.WriteString(td.Status)
		b.WriteByte('\x1e')
		b.WriteString(td.Content)
		if td.ActiveForm != "" {
			b.WriteByte('\x1e')
			b.WriteString(td.ActiveForm)
		}
	}
	return b.String()
}

// ParseAgentSettings is parseAgentSettings; nil when nothing was sent.
func ParseAgentSettings(v any) *AgentSettings {
	j, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	s := func(k string) string { x, _ := chatJstr(j[k]); return strings.TrimSpace(x) }
	out := &AgentSettings{Model: s("model"), Effort: s("effort"), Cwd: s("cwd"), GitBranch: s("gitBranch"), PermissionMode: s("permissionMode"), ModelProvider: s("modelProvider")}
	if n, ok := chatJnum(j["contextTokens"]); ok && n > 0 {
		out.ContextTokens = int(n)
	}
	if m, ok := j["models"].(map[string]any); ok {
		if al, ok := m["aliases"].(map[string]any); ok {
			for k, v := range al {
				if t, _ := chatJstr(v); strings.TrimSpace(t) != "" {
					if out.Aliases == nil {
						out.Aliases = map[string]string{}
					}
					out.Aliases[k] = strings.TrimSpace(t)
				}
			}
		}
		if list, ok := m["configured"].([]any); ok {
			for _, v := range list {
				if t, _ := chatJstr(v); strings.TrimSpace(t) != "" {
					out.Configured = append(out.Configured, strings.TrimSpace(t))
				}
			}
		}
		out.DefaultModel, _ = chatJstr(m["default"])
		out.DefaultModel = strings.TrimSpace(out.DefaultModel)
		out.StartModel, _ = chatJstr(m["start"])
		out.StartModel = strings.TrimSpace(out.StartModel)
		out.StartEffort, _ = chatJstr(m["effort"])
		out.StartEffort = strings.ToLower(strings.TrimSpace(out.StartEffort))
	}
	return out
}

// ParseChatPage is parseChatPage; nil without start and end.
func ParseChatPage(v any) *ChatPage {
	j, _ := v.(map[string]any)
	start, ok1 := chatJnum(j["start"])
	end, ok2 := chatJnum(j["end"])
	if !ok1 || !ok2 {
		return nil
	}
	p := &ChatPage{Start: int(start), End: int(end)}
	list, _ := j["items"].([]any)
	for _, x := range list {
		if it, ok := ParseChatItem(x); ok {
			p.Items = append(p.Items, it)
		}
	}
	return p
}

var reClaudeModel = lazyre.New(`(?i)^claude-([a-z]+)-(\d+)(?:-(\d{1,2}))?(?:-\d{8})?(\[1m\])?$`)

// ModelDisplayName: "claude-opus-5-5" reads "Opus 5.5".
func ModelDisplayName(model string) string {
	m := reClaudeModel.FindStringSubmatch(strings.TrimSpace(model))
	if m == nil {
		// An alias a session starts on ("opus[1m]") reads as the menu has it.
		base, oneM := strings.CutSuffix(strings.ToLower(strings.TrimSpace(model)), "[1m]")
		for _, a := range ClaudeModelAliases {
			if base == a.Alias {
				if oneM {
					return a.Name + " (1M)"
				}
				return a.Name
			}
		}
		return strings.TrimSpace(model)
	}
	v := m[2]
	if m[3] != "" {
		v += "." + m[3]
	}
	name := strings.ToUpper(m[1][:1]) + strings.ToLower(m[1][1:])
	s := name + " " + v
	if m[4] != "" {
		s += " (1M)"
	}
	return s
}

// AbbreviateHome writes the home folder as ~.
func AbbreviateHome(dir, home string) string {
	h := strings.TrimRight(home, `\/`)
	if h == "" {
		return dir
	}
	if dir == h {
		return "~"
	}
	if strings.HasPrefix(dir, h) && (dir[len(h)] == '/' || dir[len(h)] == '\\') {
		return "~" + dir[len(h):]
	}
	return dir
}

// TruncateMiddle cuts text in the middle to max characters (UTF-16 units in
// the TS; runes here).
func TruncateMiddle(text string, max int) string {
	r := []rune(text)
	if len(r) <= max {
		return text
	}
	keepEnd := int(math.Ceil(float64(max-1) * 0.6))
	keepStart := max - 1 - keepEnd
	return string(r[:keepStart]) + "…" + string(r[len(r)-keepEnd:])
}

// CompactTokens: 1234 → "1.2k", 135278 → "135k", 1.2M.
func CompactTokens(n int) string {
	f := float64(n)
	one := func(x float64) string { return strings.TrimSuffix(strconv.FormatFloat(x, 'f', 1, 64), ".0") }
	switch {
	case n < 1000:
		return strconv.Itoa(int(math.Round(f)))
	case n < 10_000:
		return one(f/1000) + "k"
	case n < 1_000_000:
		return fmt.Sprintf("%dk", int(math.Round(f/1000)))
	}
	return one(f/1_000_000) + "M"
}

// ImageExtensions is IMAGE_EXTENSIONS.
var ImageExtensions = map[string]bool{"png": true, "jpg": true, "jpeg": true, "gif": true, "webp": true, "heic": true}

// MediaPath is mediaPath: the backend path for an image the chat refers to.
func MediaPath(ref string) string {
	if strings.HasPrefix(ref, "/api/") {
		return ref
	}
	return "/api/herdr/file?path=" + chatEncodeURI(ref)
}

// chatEncodeURI is JS's.
func chatEncodeURI(s string) string {
	const keep = "-_.!~*'()"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte(keep, c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// EncodeURIComponent exports it for the UI's routes.
func EncodeURIComponent(s string) string { return chatEncodeURI(s) }

// NoticeEvent is a notice Claude Code writes about work it set going.
type NoticeEvent struct {
	Subject  string // command | agent | monitor | task
	Name     string
	State    string // done | failed | waiting | stopped | other
	ExitCode *int
	Rest     string
}

var (
	reNotice        = lazyre.New(`(?i)^\s*(background command|background task|command|subagent|agent|monitor|task|workflow)\s+"([^"\n]+)"\s+([^\n]+?)\s*$`)
	reExitCode      = lazyre.New(`(?i)exit code (-?\d+)`)
	reNoticeFailed  = lazyre.New(`(?i)\b(fail|error|crash)`)
	reNoticeWaiting = lazyre.New(`(?i)\bwaiting\b`)
	reNoticeStopped = lazyre.New(`(?i)\b(stopped|killed|cancel+ed|interrupted|timed out)\b`)
	reNoticeDone    = lazyre.New(`(?i)^(has )?(finished|completed|succeeded|done)\b`)
	noticeSubjects  = map[string]string{"background command": "command", "command": "command", "agent": "agent", "subagent": "agent", "monitor": "monitor", "task": "task", "background task": "task", "workflow": "task"}
)

// ParseNoticeEvent is noticeEvent.
func ParseNoticeEvent(text string) *NoticeEvent {
	m := reNotice.FindStringSubmatch(text)
	if m == nil {
		return nil
	}
	rest := strings.TrimSuffix(m[3], ".")
	ev := &NoticeEvent{Subject: noticeSubjects[strings.ToLower(m[1])], Name: strings.TrimSpace(m[2]), State: "other", Rest: rest}
	if c := reExitCode.FindStringSubmatch(rest); c != nil {
		n, _ := strconv.Atoi(c[1])
		ev.ExitCode = &n
		if n == 0 {
			ev.State = "done"
		} else {
			ev.State = "failed"
		}
	} else if reNoticeFailed.MatchString(rest) {
		ev.State = "failed"
	} else if reNoticeWaiting.MatchString(rest) {
		ev.State = "waiting"
	} else if reNoticeStopped.MatchString(rest) {
		ev.State = "stopped"
	} else if reNoticeDone.MatchString(rest) {
		ev.State = "done"
	}
	return ev
}

// SupersededNotices is the ids of the waiting notices a later notice of the
// same job makes stale. Claude Code writes `Agent "x" is waiting on its own
// background work` each time it looks in on a job that is still going, so
// one subagent stood in the chat as a card per look, all saying the same.
// Only the newest word on a job is drawn; its finish or failure is never
// hidden. nil when nothing is.
func SupersededNotices(items []ChatItem) map[string]bool {
	var seen, out map[string]bool
	for i := len(items) - 1; i >= 0; i-- {
		it := &items[i]
		if it.Kind != KindNotice {
			continue
		}
		ev := ParseNoticeEvent(strings.TrimSpace(it.Text))
		if ev == nil {
			continue
		}
		key := ev.Subject + "\x00" + ev.Name
		if seen[key] {
			if ev.State == "waiting" {
				if out == nil {
					out = map[string]bool{}
				}
				out[it.ID] = true
			}
			continue
		}
		if seen == nil {
			seen = map[string]bool{}
		}
		seen[key] = true
	}
	return out
}

// reUploadImage is a picture the composer attached: the path it was
// uploaded to, under herdr/uploads, bare or in quotes (a path with a space,
// as the Mac's "Application Support" has).
var reUploadImage = lazyre.New(`(?i)"[^"\n]*[\\/]herdr[\\/]uploads[\\/][^"\n]*\.(?:png|jpe?g|gif|webp|heic)"|[^\s"]*[\\/]herdr[\\/]uploads[\\/][^\s"]*\.(?:png|jpe?g|gif|webp|heic)`)

// containsFoldASCII reports whether s contains the lowercase ASCII substring
// sub, case-insensitively and without allocating.
func containsFoldASCII(s, sub string) bool {
	n := len(sub)
	if n == 0 {
		return true
	}
	if len(s) < n {
		return false
	}
	first := sub[0]
	limit := len(s) - n
	for i := 0; i <= limit; i++ {
		if s[i]|0x20 != first {
			continue
		}
		match := true
		for j := 1; j < n; j++ {
			b := s[i+j]
			if b >= 'A' && b <= 'Z' {
				b |= 0x20
			}
			if b != sub[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// hasAnyImageExtASCII reports whether s contains a dot followed by one of the
// image extensions ImagePathsIn recognizes (case-insensitive ASCII), without
// allocating. Used as a fast pre-filter before []rune conversion.
func hasAnyImageExtASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '.' {
			continue
		}
		rem := len(s) - i - 1
		if rem < 3 {
			continue
		}
		c0, c1, c2 := s[i+1]|0x20, s[i+2]|0x20, s[i+3]|0x20
		switch {
		case c0 == 'p' && c1 == 'n' && c2 == 'g':
			return true
		case c0 == 'j' && c1 == 'p' && c2 == 'g':
			return true
		case c0 == 'g' && c1 == 'i' && c2 == 'f':
			return true
		case rem >= 4:
			c3 := s[i+4] | 0x20
			if (c0 == 'j' && c1 == 'p' && c2 == 'e' && c3 == 'g') ||
				(c0 == 'w' && c1 == 'e' && c2 == 'b' && c3 == 'p') ||
				(c0 == 'h' && c1 == 'e' && c2 == 'i' && c3 == 'c') {
				return true
			}
		}
	}
	return false
}

// UploadImagesIn finds the pictures the composer attached to a message and
// gives the text without their paths: the bubble shows them as pictures,
// not as a line of path (Discord: czr, a Windows path the image scan below
// didn't take for one).
func UploadImagesIn(text string) ([]string, string) {
	if !strings.ContainsAny(text, "/\\") || !containsFoldASCII(text, "herdr") || !containsFoldASCII(text, "uploads") {
		return nil, text
	}
	locs := reUploadImage.FindAllStringIndex(text, -1)
	if locs == nil {
		return nil, text
	}
	var paths []string
	var b strings.Builder
	last := 0
	for _, l := range locs {
		paths = append(paths, strings.Trim(text[l[0]:l[1]], `"`))
		b.WriteString(text[last:l[0]])
		last = l[1]
		if last < len(text) && text[last] == ' ' {
			last++
		}
	}
	b.WriteString(text[last:])
	return paths, strings.TrimSpace(b.String())
}

// ImagePathsIn is imagePathsIn, scanned by hand: Go's regexp has no
// lookahead. A path starts at ~/ or / (not //), or at a Windows drive
// (C:\ or C:/), where the character before isn't a word or path character,
// runs to whitespace or a stop character, and ends in an image extension
// not followed by a word character or another extension.
func ImagePathsIn(text string) []string {
	if !strings.ContainsAny(text, "/\\") || !hasAnyImageExtASCII(text) {
		return nil
	}
	const stops = "`)]\"'<>，。；、！？）」》"
	isWordish := func(r rune) bool {
		return r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_./~\\-", r))
	}
	isAfter := func(r rune) bool {
		return r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-')
	}
	isAlnum := func(r rune) bool { return r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)) }
	rs := []rune(text)
	var seen map[string]bool
	var out []string
	for i := 0; i < len(rs); i++ {
		if i > 0 && isWordish(rs[i-1]) {
			continue
		}
		j := i
		if rs[j] == '~' {
			j++
		} else if rs[j] < 128 && unicode.IsLetter(rs[j]) && j+2 < len(rs) && rs[j+1] == ':' && (rs[j+2] == '\\' || rs[j+2] == '/') {
			j += 2 // a Windows drive
		}
		if j >= len(rs) || (rs[j] != '/' && (j == i || rs[j] != '\\')) || (j+1 < len(rs) && (rs[j+1] == '/' || rs[j+1] == '\\')) {
			continue
		}
		// The longest run of path characters.
		end := j
		for end < len(rs) && !unicode.IsSpace(rs[end]) && !strings.ContainsRune(stops, rs[end]) {
			end++
		}
		// Backtrack to the longest prefix ending in an image extension
		// that the lookahead accepts (regex greedy semantics).
		found := -1
		for k := end; k > j+1; k-- {
			if !hasImageExt(rs[j+1 : k]) {
				continue
			}
			if k < len(rs) {
				if isAfter(rs[k]) {
					continue
				}
				if rs[k] == '.' && k+1 < len(rs) && isAlnum(rs[k+1]) {
					continue
				}
			}
			found = k
			break
		}
		if found < 0 {
			continue
		}
		p := string(rs[i:found])
		if len(out) == 0 {
			out = append(out, p)
		} else if len(out) == 1 {
			if out[0] != p {
				out = append(out, p)
			}
		} else {
			if seen == nil {
				seen = make(map[string]bool, len(out)+2)
				for _, prev := range out {
					seen[prev] = true
				}
			}
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
		i = found - 1
	}
	return out
}

func hasImageExt(r []rune) bool {
	n := len(r)
	if n >= 5 && r[n-4] == '.' {
		c0, c1, c2 := lowerASCIIRune(r[n-3]), lowerASCIIRune(r[n-2]), lowerASCIIRune(r[n-1])
		if (c0 == 'p' && c1 == 'n' && c2 == 'g') ||
			(c0 == 'j' && c1 == 'p' && c2 == 'g') ||
			(c0 == 'g' && c1 == 'i' && c2 == 'f') {
			return true
		}
	}
	if n >= 6 && r[n-5] == '.' {
		c0, c1, c2, c3 := lowerASCIIRune(r[n-4]), lowerASCIIRune(r[n-3]), lowerASCIIRune(r[n-2]), lowerASCIIRune(r[n-1])
		if (c0 == 'j' && c1 == 'p' && c2 == 'e' && c3 == 'g') ||
			(c0 == 'w' && c1 == 'e' && c2 == 'b' && c3 == 'p') ||
			(c0 == 'h' && c1 == 'e' && c2 == 'i' && c3 == 'c') {
			return true
		}
	}
	return false
}

func lowerASCIIRune(r rune) rune {
	if r >= 'A' && r <= 'Z' {
		return r + ('a' - 'A')
	}
	return r
}

// Herdr Core (without its own ansi read) repaints each run of cells as
// "\x1b[0;<sgr>m", so dim comes as "\x1b[0;2m" there, not "\x1b[2m".
var reSuggestion = lazyre.New(`^(?:\x1b\[0m)?\x1b\[(?:0;)?2m([^\x1b]+)\x1b\[0m\s*$`)

// ClaudeSuggestion is claudeSuggestion: the dim text on an empty prompt line.
func ClaudeSuggestion(ansi string) string {
	lines := splitLines(ansi)
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		if !strings.HasPrefix(line, "❯ ") && !strings.HasPrefix(line, "❯ ") {
			continue
		}
		_, sz := utf8.DecodeRuneInString(line)
		rest := line[sz:]
		_, sz2 := utf8.DecodeRuneInString(rest)
		rest = rest[sz2:]
		m := reSuggestion.FindStringSubmatch(rest)
		if m == nil {
			return ""
		}
		return PlainInline(strings.TrimSpace(m[1]))
	}
	return ""
}

var (
	reMdLink   = lazyre.New(`\[([^\]\n]*)\]\([^)\n]*\)`)
	reMdCode   = lazyre.New("`([^`\n]*)`")
	reMdStrong = lazyre.New(`\*\*(.+?)\*\*|__(.+?)__|~~(.+?)~~`)
	reMdEm     = lazyre.New(`(^|[^\w*])\*([^\s*][^*\n]*?)\*`)
)

// PlainInline is a reply chip's text, sent as typed: inline code, **bold**,
// *italics*, ~~strike~~ and [links](…) are their words alone (a chip read
// "顺手把 **TestFlight…"; iOS/Android AgentReplies mirror it). snake_case
// stays as it is.
func PlainInline(s string) string {
	s = reMdCode.ReplaceAllString(s, "$1")
	s = reMdLink.ReplaceAllString(s, "$1")
	s = reMdStrong.ReplaceAllString(s, "$1$2$3")
	return reMdEm.ReplaceAllString(s, "$1$2")
}

func splitLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.Split(s, "\n")
}

// StatusLine is AgentStatusLine.
type StatusLine struct {
	Text      string
	ElapsedMs int64 // -1 when the line has no counter
	Live      bool
}

var (
	reCounters       = lazyre.New(`\s*\(([^()]*)\)?\s*$`)
	reCounted        = lazyre.New(`\d+s|interrupt|tokens|to cancel`)
	reClosedCounters = lazyre.New(`\([^()]*(?:\d+s|interrupt|tokens|to cancel)[^()]*\)`)
	reWideGap        = lazyre.New(`\s{3,}`)
	reCounter        = lazyre.New(`^\s*(?:(\d+)h\s*)?(?:(\d+)m\s*)?(?:(\d+)s)?`)
	// Claude Code's, Codex's •, and CodeBuddy's ✶✸✹✺✷.
	spinners    = "·✢✳✶✻✽*•✸✹✺✷"
	ompSpinners = "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏◜◠◝◞◡◟"
)

// ompWorkingText extracts the working intent from an omp working row
// (`⎋ <intent>` on macOS, `Esc <intent>` on Linux/Windows), rejecting key hints
// such as "Esc to cancel".
func ompWorkingText(line string) (string, bool) {
	var rest string
	switch {
	case strings.HasPrefix(line, "⎋ "):
		rest = strings.TrimSpace(line[len("⎋ "):])
	case strings.HasPrefix(line, "Esc "):
		rest = strings.TrimSpace(line[len("Esc "):])
		low := strings.ToLower(rest)
		if strings.HasPrefix(low, "to ") || strings.HasPrefix(low, "again") || strings.HasPrefix(low, ":") {
			return "", false
		}
	default:
		return "", false
	}
	if rest == "" {
		return "", false
	}
	return rest, true
}

func counterMs(c string) int64 {
	m := reCounter.FindStringSubmatch(c)
	if m == nil || (m[1] == "" && m[2] == "" && m[3] == "") {
		return -1
	}
	n := func(s string) int64 { v, _ := strconv.ParseInt(s, 10, 64); return v }
	return ((n(m[1])*60+n(m[2]))*60 + n(m[3])) * 1000
}

func trimEdge(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return r == '│' || r == ' ' || unicode.IsSpace(r) })
}

// AgentStatusLineOf is agentStatusLine: the spinner line above the input box.
func AgentStatusLineOf(screen string) *StatusLine {
	raw := splitLines(screen)
	lines := make([]string, len(raw))
	for i, l := range raw {
		l = trimEdge(l)
		if k := strings.Index(l, "│"); k >= 0 {
			l = l[:k]
		}
		lines[i] = trimEdge(l)
	}
	input := -1
	ompBand := false
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i], "❯") || strings.HasPrefix(lines[i], "›") {
			input = i
			break
		}
		if lines[i] == "╰─" || strings.HasPrefix(lines[i], "╰─ ") {
			input = i
			ompBand = true
			break
		}
	}
	// CodeBuddy's input box is a > between two rules.
	ruled := false
	for i := len(lines) - 1; i > max(0, input); i-- {
		if (lines[i] == ">" || strings.HasPrefix(lines[i], "> ")) && lines[i-1] != "" && strings.Trim(lines[i-1], "─") == "" {
			input, ompBand, ruled = i, false, true
			break
		}
	}
	if input < 0 {
		return nil
	}
	for i := input - 1; i >= max(0, input-8); i-- {
		line := lines[i]
		// Its tip and the messages that wait stand between the two.
		if ruled && (strings.HasPrefix(line, "└ ") || strings.HasPrefix(line, "↳ ") || strings.HasPrefix(line, "Messages to be submitted")) {
			continue
		}
		if line == "" || strings.HasPrefix(line, "⎿") || strings.Trim(line, "─━═╭╮╰╯") == "" {
			continue
		}
		// omp's default `band` composer puts its status band right above `╰─`
		// and active background-job child lines (`└─` / `├─`) under the working row.
		if ompBand && (i == input-1 || strings.HasPrefix(line, "└─") || strings.HasPrefix(line, "├─")) {
			continue
		}
		if text, ok := ompWorkingText(line); ok {
			if loc := reWideGap.FindStringIndex(text); loc != nil {
				text = text[:loc[0]]
			}
			text = strings.TrimSpace(text)
			if text == "" {
				return nil
			}
			return &StatusLine{Text: text, ElapsedMs: -1, Live: true}
		}
		g, sz := utf8.DecodeRuneInString(line)
		isOmpSpin := strings.ContainsRune(ompSpinners, g)
		if !strings.ContainsRune(spinners, g) && !isOmpSpin {
			return nil
		}
		text := strings.TrimSpace(line[sz:])
		if g == '•' && !strings.Contains(text, "interrupt") {
			return nil
		}
		// Whatever box drawing shares the row (a rule, a panel's border) is
		// not the status.
		if k := strings.IndexFunc(text, func(r rune) bool { return r >= 0x2500 && r <= 0x257f }); k >= 0 {
			text = strings.TrimRight(text[:k], " \t")
		}
		if loc := reClosedCounters.FindStringIndex(text); loc != nil {
			text = text[:loc[1]]
		}
		if loc := reWideGap.FindStringIndex(text); loc != nil {
			text = text[:loc[0]]
		}
		st := &StatusLine{ElapsedMs: -1}
		if loc := reCounters.FindStringSubmatchIndex(text); loc != nil {
			inner := ""
			if loc[2] >= 0 {
				inner = text[loc[2]:loc[3]]
			}
			if reCounted.MatchString(inner) {
				text = text[:loc[0]]
				st.ElapsedMs = counterMs(inner)
				st.Live = true
			}
		}
		if isOmpSpin && !st.Live {
			return nil
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return nil
		}
		st.Text = text
		return st
	}
	return nil
}

// ChatRestartErrorMessage uses the same wording as a restart from the sidebar.
func ChatRestartErrorMessage(code, detail, name string) string {
	return RestartErrorMessage(code, detail, name)
}

// ChatFirstString is firstString: the first string under key anywhere in v.
func ChatFirstString(key string, v any) string {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if s := ChatFirstString(key, e); s != "" {
				return s
			}
		}
	case map[string]any:
		if s, ok := x[key].(string); ok {
			return s
		}
		for _, e := range x {
			if s := ChatFirstString(key, e); s != "" {
				return s
			}
		}
	}
	return ""
}

// LocalCommandEcho is a command the chat shows itself.
type LocalCommandEcho struct {
	ID          string
	Name        string
	Text        string
	AfterID     string // "" when the chat was empty
	CountAtSend int
	Time        time.Time
	// Output is what the agent showed for it on its screen (AgyPanel).
	Output string
}

// CommandCount is commandCount. A plugin's skill may be typed by its own name
// alone, and Claude Code records it with its plugin's before it: "/hello" is
// the "/demo:hello" of the transcript (X: @JingDi21).
func CommandCount(items []ChatItem, queued []QueuedMessage, name string) int {
	sent := func(text string) bool {
		words := strings.Fields(text)
		if len(words) == 0 {
			return false
		}
		word, slash := strings.CutPrefix(strings.ToLower(words[0]), "/")
		if !slash {
			return false
		}
		if word != name && !strings.Contains(name, ":") {
			word = word[strings.LastIndexByte(word, ':')+1:]
		}
		return word == name
	}
	n := 0
	for _, it := range items {
		if !it.OnTerminal && (it.Kind == KindUser || (it.Kind == KindNotice && it.Command != "output")) && sent(it.Text) {
			n++
		}
	}
	for _, q := range queued {
		if sent(q.Text) {
			n++
		}
	}
	return n
}

// WithCommandEchoes is withCommandEchoes.
func WithCommandEchoes(items []ChatItem, queued []QueuedMessage, echoes []LocalCommandEcho) []ChatItem {
	var shown []LocalCommandEcho
	for _, e := range echoes {
		if CommandCount(items, queued, e.Name) <= e.CountAtSend {
			shown = append(shown, e)
		}
	}
	if len(shown) == 0 {
		return items
	}
	out := append([]ChatItem(nil), items...)
	for _, e := range shown {
		item := ChatItem{ID: e.ID, Kind: KindNotice, Text: e.Text, Command: "input", OnTerminal: true, Time: e.Time}
		at := 0
		if e.AfterID != "" {
			at = len(out)
			for i := range out {
				if out[i].ID == e.AfterID {
					at = i + 1
					break
				}
			}
		}
		for at < len(out) && out[at].OnTerminal {
			at++
		}
		put := []ChatItem{item}
		if e.Output != "" {
			put = append(put, ChatItem{ID: e.ID + ":output", Kind: KindNotice, Text: e.Output, Command: "output", OnTerminal: true, Time: e.Time})
		}
		out = slices.Insert(out, at, put...)
	}
	return out
}
