// Package personal is the Go port of the personal agent
// (electron/personal/policy.ts, personalAgent.ts, routes.ts).
//
// B86a: the rulebook (policy.go), the state file and the HTTP routes that
// read and edit it (agent.go, routes.go). It is not wired into the server
// yet; Node's PersonalAgent still owns state.json until B86b moves the
// turn hooks, the cron observer and the inbound/dispatch paths here.
package personal

import (
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

// Categories, coarsest useful split, in the order the TS lists them.
var ActionCategories = []string{"web", "browser", "files", "send", "spend"}

var CategoryLabels = map[string]string{
	"web":     "search and read the web",
	"browser": "use your browser",
	"files":   "change files on this Mac",
	"send":    "send messages or email as you",
	"spend":   "buy, pay or book",
}

// Settings is PersonalSettings, normalized.
type Settings struct {
	ThreadID       string // "" = null
	ReportResults  bool
	Proactive      bool
	Permissions    map[string]string
	DailyBudgetUsd *float64
	Routing        Routing
	AckReaction    *string
}

type Routing struct {
	Email, Telegram, Notifications bool
	MutedApps                      []string
	// IgnoreFrom and OnlyFrom are groups or people (part of a name) kept out
	// of triage, and, when OnlyFrom has entries, the only ones let in.
	IgnoreFrom, OnlyFrom []string
	// MutedChats are chats switched off under their app, "<app id>:<name>"
	// in lower case (macnotify.ChatKey).
	MutedChats []string
	AutoHandle bool
}

func defaultPermissions() map[string]string {
	return map[string]string{"web": "allow", "browser": "allow", "files": "allow", "send": "ask", "spend": "ask"}
}

// DefaultSettings is DEFAULT_PERSONAL_SETTINGS.
func DefaultSettings() Settings {
	b := 5.0
	ack := "👀"
	return Settings{
		ReportResults: true, Proactive: true, Permissions: defaultPermissions(), DailyBudgetUsd: &b,
		Routing:     Routing{Email: true, Telegram: true, MutedApps: []string{}, IgnoreFrom: []string{}, OnlyFrom: []string{}, MutedChats: []string{}, AutoHandle: true},
		AckReaction: &ack,
	}
}

// JS is the settings object as JSON.stringify writes it.
func (s Settings) JS() *jsonx.Object {
	o := jsonx.NewObject()
	if s.ThreadID == "" {
		o.Set("threadId", nil)
	} else {
		o.Set("threadId", s.ThreadID)
	}
	o.Set("reportResults", s.ReportResults)
	o.Set("proactive", s.Proactive)
	p := jsonx.NewObject()
	for _, c := range ActionCategories {
		p.Set(c, s.Permissions[c])
	}
	o.Set("permissions", p)
	if s.DailyBudgetUsd == nil {
		o.Set("dailyBudgetUsd", nil)
	} else {
		o.Set("dailyBudgetUsd", *s.DailyBudgetUsd)
	}
	r := jsonx.NewObject()
	r.Set("email", s.Routing.Email)
	r.Set("telegram", s.Routing.Telegram)
	r.Set("notifications", s.Routing.Notifications)
	apps := make([]any, len(s.Routing.MutedApps))
	for i, a := range s.Routing.MutedApps {
		apps[i] = a
	}
	r.Set("mutedApps", apps)
	r.Set("ignoreFrom", strList(s.Routing.IgnoreFrom))
	r.Set("onlyFrom", strList(s.Routing.OnlyFrom))
	r.Set("mutedChats", strList(s.Routing.MutedChats))
	r.Set("autoHandle", s.Routing.AutoHandle)
	o.Set("routing", r)
	if s.AckReaction == nil {
		o.Set("ackReaction", nil)
	} else {
		o.Set("ackReaction", *s.AckReaction)
	}
	return o
}

func strList(ss []string) []any {
	out := make([]any, len(ss))
	for i, x := range ss {
		out[i] = x
	}
	return out
}

// nameList is nameList: names, trimmed, each once (any case), at most 100.
func nameList(v any, _ bool) []string {
	out := []string{}
	arr, ok := v.([]any)
	if !ok {
		return out
	}
	seen := map[string]bool{}
	for _, x := range arr {
		s, ok := x.(string)
		if !ok {
			continue
		}
		s = jsonx.TrimJS(s)
		k := strings.ToLower(s)
		if s == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, s)
	}
	if len(out) > 100 {
		out = out[:100]
	}
	return out
}

// chatList is chatList: "<app id>:<name>" keys, trimmed and lower case,
// each once, at most 300.
func chatList(v any, _ bool) []string {
	out := []string{}
	arr, ok := v.([]any)
	if !ok {
		return out
	}
	seen := map[string]bool{}
	for _, x := range arr {
		s, ok := x.(string)
		if !ok {
			continue
		}
		s = strings.ToLower(jsonx.TrimJS(s))
		app, name, found := strings.Cut(s, ":")
		if !found || app == "" || name == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) > 300 {
		out = out[:300]
	}
	return out
}

func field(v any, k string) (any, bool) {
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, false
	}
	return o.Get(k)
}

func boolField(v any, k string, def bool) bool {
	x, _ := field(v, k)
	if b, ok := x.(bool); ok {
		return b
	}
	return def
}

// NormalizeSettings is normalizePersonalSettings: stored settings are user
// data from any client version, so every field is checked.
func NormalizeSettings(raw any) Settings {
	d := DefaultSettings()
	out := Settings{Permissions: defaultPermissions()}
	perms, _ := field(raw, "permissions")
	for _, c := range ActionCategories {
		v, _ := field(perms, c)
		if s, ok := v.(string); ok && (s == "allow" || s == "ask" || s == "never") {
			out.Permissions[c] = s
		}
	}
	out.DailyBudgetUsd = d.DailyBudgetUsd
	if v, has := field(raw, "dailyBudgetUsd"); has && v == nil {
		out.DailyBudgetUsd = nil
	} else if f, ok := v.(float64); ok && f >= 0 && !isInf(f) {
		out.DailyBudgetUsd = &f
	}
	if v, _ := field(raw, "threadId"); v != nil {
		if s, ok := v.(string); ok {
			out.ThreadID = s
		}
	}
	out.ReportResults = boolField(raw, "reportResults", d.ReportResults)
	out.Proactive = boolField(raw, "proactive", d.Proactive)
	routing, _ := field(raw, "routing")
	out.Routing = Routing{
		Email:         boolField(routing, "email", d.Routing.Email),
		Telegram:      boolField(routing, "telegram", d.Routing.Telegram),
		Notifications: boolField(routing, "notifications", d.Routing.Notifications),
		AutoHandle:    boolField(routing, "autoHandle", d.Routing.AutoHandle),
		MutedApps:     []string{},
		IgnoreFrom:    nameList(field(routing, "ignoreFrom")),
		OnlyFrom:      nameList(field(routing, "onlyFrom")),
		MutedChats:    chatList(field(routing, "mutedChats")),
	}
	if apps, _ := field(routing, "mutedApps"); apps != nil {
		if arr, ok := apps.([]any); ok {
			seen := map[string]bool{}
			for _, x := range arr {
				s, ok := x.(string)
				if !ok {
					continue
				}
				s = jsonx.TrimJS(s)
				if s == "" || seen[s] {
					continue
				}
				seen[s] = true
				out.Routing.MutedApps = append(out.Routing.MutedApps, s)
			}
			if len(out.Routing.MutedApps) > 200 {
				out.Routing.MutedApps = out.Routing.MutedApps[:200]
			}
		}
	}
	out.AckReaction = d.AckReaction
	if v, has := field(raw, "ackReaction"); has {
		switch x := v.(type) {
		case nil:
			out.AckReaction = nil
		case string:
			e := jsonx.TrimJS(x)
			if e == "" {
				out.AckReaction = nil
			} else if threadshttp.ValidReactionEmoji(e) {
				out.AckReaction = &e
			}
		}
	}
	return out
}

func isInf(f float64) bool { return f > 1.7976931348623157e308 || f != f }

// ── Classification ──────────────────────────────────────────────────────

// StringField is stringField: a string property of a tool input.
func StringField(input any, key string) (string, bool) {
	v, _ := field(input, key)
	s, ok := v.(string)
	return s, ok
}

var backgroundSources = map[string]bool{"cron": true, "heartbeat": true, "dispatch": true, "routed": true}

// IsBackgroundSource: turn sources that are runs nobody is watching.
func IsBackgroundSource(source string) bool { return backgroundSources[source] }

var (
	spendRE    = lazyre.New(`(?i)(place\s+(your\s+)?order|buy\s+now|complete\s+(the\s+)?(purchase|order|booking|payment)|confirm\s+(and\s+)?(pay|purchase|order|booking|payment)|pay\s+now|submit\s+(payment|order)|proceed\s+to\s+(payment|checkout)|\bcheckout\b|book\s+now|reserve\s+now|confirm\s+booking|下单|立即购买|提交订单|确认支付|立即支付|去支付|付款|确认预订|立即预订|确认购买)`)
	sendBashRE = lazyre.New(`(?i)` + strings.Join([]string{
		`\balma\s+(?:telegram|discord|feishu|lark|weixin|wechat|email|mail|slack|team|channel|channels|comms)\s+(?:[\w-]+\s+)?(?:send|reply|forward|post|dm|broadcast)\b`,
		`\balma\s+(?:dm|msg|broadcast)\b`,
		`\b(?:sendmail|mutt|msmtp)\b`,
		`(?:^|[;&|]\s*)mail\s+-s\b`,
		`\bosascript\b[\s\S]*\b(?:Messages|Mail)\b[\s\S]*\bsend\b`,
		`\bgh\s+(?:issue|pr)\s+(?:create|comment|review)\b`,
		`\bcurl\b[\s\S]*(?:api\.telegram\.org/bot[^\s]*/send|hooks\.slack\.com|discord(?:app)?\.com/api/webhooks|api\.sendgrid\.com|api\.mailgun\.net|api\.twilio\.com)`,
	}, "|"))
	browserBashRE    = lazyre.New(`(?i)\balma\s+(?:browser|iab|cdp|cu|cua)\b`)
	browserActBashRE = lazyre.New(`(?i)\balma\s+(?:browser|iab|cdp)\s+(?:[\w-]+\s+)?(?:click|dom-click|type|dom-type|press|submit|eval|exec)\b`)
	browserToolRE    = lazyre.New(`^(Browser|ChromeRelay)`)
	browserActToolRE = lazyre.New(`^(Browser|ChromeRelay)(Click|Type|Eval|Upload)$`)
	fileTools        = map[string]bool{"Write": true, "Edit": true, "MultiEdit": true, "NotebookEdit": true}
	webTools         = map[string]bool{"WebSearch": true, "WebFetch": true}
)

// safeStringify: a string as is, anything else as JSON (” for undefined).
func safeStringify(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return jsonx.MarshalString(v)
}

// ClassifyToolCall is classifyToolCall: the categories one call touches,
// most sensitive first.
func ClassifyToolCall(toolName string, input any) []string {
	out := []string{}
	text := safeStringify(input)
	if toolName == "Bash" {
		command, ok := StringField(input, "command")
		if !ok {
			command = text
		}
		if browserActBashRE.MatchString(command) && spendRE.MatchString(command) {
			out = append(out, "spend")
		}
		if sendBashRE.MatchString(command) {
			out = append(out, "send")
		}
		if browserBashRE.MatchString(command) {
			out = append(out, "browser")
		}
		return out
	}
	if browserToolRE.MatchString(toolName) {
		if browserActToolRE.MatchString(toolName) && spendRE.MatchString(text) {
			out = append(out, "spend")
		}
		return append(out, "browser")
	}
	if fileTools[toolName] {
		out = append(out, "files")
	}
	if webTools[toolName] {
		out = append(out, "web")
	}
	return out
}

// ── Coding work belongs in herdr ────────────────────────────────────────

const DirectCodingMarker = "ALMA_USER_SAID_DIRECT=1"

func isWordByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isJSSpaceByte(s string, i int) (int, bool) {
	for j, r := range s[i:] {
		if j > 0 {
			break
		}
		if jsonx.IsJSSpace(r) {
			n := len(string(r))
			return n, true
		}
	}
	return 0, false
}

// heredocEnd finds the terminator of a heredoc whose body starts at from:
// the regex's lazy `[\s\S]*?\n\s*WORD(?=\s|$)`. It returns the index just
// past WORD, or -1.
func heredocEnd(s string, from int, word string) int {
	for i := from; i < len(s); i++ {
		if s[i] != '\n' {
			continue
		}
		j := i + 1
		for j < len(s) {
			n, ok := isJSSpaceByte(s, j)
			if !ok {
				break
			}
			j += n
		}
		if strings.HasPrefix(s[j:], word) {
			k := j + len(word)
			if k == len(s) {
				return k
			}
			if _, ok := isJSSpaceByte(s, k); ok {
				return k
			}
		}
	}
	return -1
}

// stripHeredocs is .replace(/<<-?\s*(['"]?)(\w+)\1[^\n]*\n[\s\S]*?\n\s*\2(?=\s|$)/g, ' ').
func stripHeredocs(s string) string {
	var b strings.Builder
	i := 0
	for i < len(s) {
		if !strings.HasPrefix(s[i:], "<<") {
			b.WriteByte(s[i])
			i++
			continue
		}
		end := heredocAt(s, i)
		if end < 0 {
			b.WriteByte(s[i])
			i++
			continue
		}
		b.WriteByte(' ')
		i = end
	}
	return b.String()
}

func heredocAt(s string, start int) int {
	j := start + 2
	for _, dash := range []bool{true, false} {
		k := j
		if dash {
			if k >= len(s) || s[k] != '-' {
				continue
			}
			k++
		}
		for k < len(s) {
			n, ok := isJSSpaceByte(s, k)
			if !ok {
				break
			}
			k += n
		}
		for _, quoted := range []bool{true, false} {
			q := byte(0)
			w := k
			if quoted {
				if w >= len(s) || (s[w] != '\'' && s[w] != '"') {
					continue
				}
				q = s[w]
				w++
			}
			we := w
			for we < len(s) && isWordByte(s[we]) {
				we++
			}
			for l := we; l > w; l-- { // (\w+) backtracks to shorter words
				p := l
				if quoted {
					if p >= len(s) || s[p] != q {
						continue
					}
					p++
				}
				nl := strings.IndexByte(s[p:], '\n')
				if nl < 0 {
					continue
				}
				if e := heredocEnd(s, p+nl+1, s[w:l]); e >= 0 {
					return e
				}
			}
		}
	}
	return -1
}

var (
	singleQuotedRE = lazyre.New(`'[^']*'`)
	doubleQuotedRE = lazyre.New(`"(?:[^"\\]|\\.)*"`)
	segmentSplitRE = lazyre.New("\\|\\||&&|\\$\\(|[;|&\n`()]")
	assignRE       = lazyre.New(`^\w+=`)
	xcodebuildRead = lazyre.New(`^-(version|showsdks|list|showBuildSettings|showdestinations|help)$`)
	npmBuildRE     = lazyre.New(`^(build|package|make|dist|release)(:|$)`)
	gitTagReadRE   = lazyre.New(`^(-l|--list|-n\d*|--contains|--points-at|--sort.*|--merged|--no-merged)$`)
	ghReleaseRE    = lazyre.New(`^(create|upload|edit|delete)$`)
	ghPRRE         = lazyre.New(`^(create|merge)$`)
)

func shellSegments(command string) []string {
	s := stripHeredocs(command)
	s = singleQuotedRE.ReplaceAllString(s, "''")
	s = doubleQuotedRE.ReplaceAllString(s, `""`)
	var out []string
	for _, x := range segmentSplitRE.Split(s, -1) {
		if x = jsonx.TrimJS(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

var wrappers = map[string]bool{"sudo": true, "time": true, "nohup": true, "env": true, "command": true, "exec": true, "npx": true, "bunx": true, "xcrun": true}
var gitWrite = map[string]bool{"commit": true, "push": true, "rebase": true, "merge": true, "cherry-pick": true, "revert": true, "am": true, "apply": true, "reset": true}

func contains(a []string, x string) bool {
	for _, v := range a {
		if v == x {
			return true
		}
	}
	return false
}

func segmentKind(seg string) string {
	w := strings.FieldsFunc(seg, jsonx.IsJSSpace)
	for len(w) > 0 && (assignRE.MatchString(w[0]) || wrappers[w[0]]) {
		w = w[1:]
	}
	if len(w) == 0 {
		return ""
	}
	bin := w[0][strings.LastIndexByte(w[0], '/')+1:]
	args := w[1:]
	at := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	switch bin {
	case "gradlew", "gradlew.bat", "gradle":
		for _, a := range args {
			if a != "--version" && a != "-v" {
				return "build"
			}
		}
		return ""
	case "xcodebuild":
		for _, a := range args {
			if xcodebuildRead.MatchString(a) {
				return ""
			}
		}
		return "build"
	case "electron-builder", "fastlane":
		return "build"
	case "npm", "pnpm", "yarn", "bun":
		sub := at(0)
		if sub == "run" || sub == "exec" {
			sub = at(1)
		}
		if contains(args, "electron-builder") {
			return "build"
		}
		if sub != "" && npmBuildRE.MatchString(sub) {
			return "build"
		}
		if sub == "version" && len(args) > 1 {
			return "release"
		}
		if sub == "publish" {
			return "release"
		}
		return ""
	case "cargo", "go", "swift":
		if at(0) == "build" {
			return "build"
		}
		return ""
	case "git":
		i := 0
		for i < len(args) && strings.HasPrefix(args[i], "-") {
			if args[i] == "-C" || args[i] == "-c" {
				i += 2
			} else {
				i++
			}
		}
		if i >= len(args) {
			return ""
		}
		sub, rest := args[i], args[i+1:]
		if gitWrite[sub] {
			return "git"
		}
		if sub == "tag" {
			if len(rest) == 0 {
				return ""
			}
			for _, a := range rest {
				if gitTagReadRE.MatchString(a) {
					return ""
				}
			}
			return "git"
		}
		if sub == "worktree" && len(rest) > 0 && rest[0] == "add" {
			return "git"
		}
		if (sub == "checkout" && contains(rest, "-b")) || (sub == "switch" && (contains(rest, "-c") || contains(rest, "-C"))) {
			return "git"
		}
		return ""
	case "gh":
		if at(0) == "release" && ghReleaseRE.MatchString(at(1)) {
			return "release"
		}
		if at(0) == "pr" && ghPRRE.MatchString(at(1)) {
			return "release"
		}
	}
	return ""
}

// CodingCommandKind is codingCommandKind: "build", "git", "release" or "".
func CodingCommandKind(command string) string {
	for _, seg := range shellSegments(command) {
		if k := segmentKind(seg); k != "" {
			return k
		}
	}
	return ""
}

var codingKindLabel = map[string]string{"build": "a build", "git": "a git write", "release": "a release"}

// CodingWorkBlockText is codingWorkBlockText.
func CodingWorkBlockText(command, kind string) string {
	first := ""
	for _, l := range strings.Split(command, "\n") {
		if jsonx.TrimJS(l) != "" {
			first = l
			break
		}
	}
	first = jsonx.TrimJS(first)
	return strings.Join([]string{
		"[Blocked: coding work goes to herdr] `" + Clip(first, 160) + "` is " + codingKindLabel[kind] + ". You don't write code, build, commit, tag, push or release from here — a coding agent in herdr does, where the user can see and take over the work.",
		"Hand off the whole job instead: load the `herdr` skill, find the project with `alma herdr workspaces` (`alma herdr computers --workspaces` for the other computers too; add `--computer <name>` when it is on another one), then `alma herdr new --workspace <w> --title \"<short title>\" \"<the full task: what to change, how to build/release it, what done means>\"`, and tell the user in one line where it went. Undo nothing you already did; put it in the task.",
		"Only if the user explicitly told you in this conversation to do it yourself, run the command again prefixed with `" + DirectCodingMarker + "`.",
	}, "\n")
}

var modeOrder = map[string]int{"allow": 0, "ask": 1, "never": 2}

// Decide is decide: the strictest rule among the categories a call
// touches; category "" when none applies.
func Decide(categories []string, permissions map[string]string) (mode, category string) {
	mode = "allow"
	for _, c := range categories {
		m := permissions[c]
		if m == "" {
			m = "allow"
		}
		if modeOrder[m] > modeOrder[mode] {
			mode, category = m, c
		}
	}
	return mode, category
}

func oneLine(s string) string { return jsonx.TrimJS(collapseJSSpace(s)) }

// collapseJSSpace is .replace(/\s+/g, ' ') with JS's \s.
func collapseJSSpace(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		if jsonx.IsJSSpace(r) {
			if !in {
				b.WriteByte(' ')
			}
			in = true
			continue
		}
		in = false
		b.WriteRune(r)
	}
	return b.String()
}

// DescribeToolCall is describeToolCall.
func DescribeToolCall(toolName string, input any) string {
	if toolName == "Bash" {
		command, _ := StringField(input, "command")
		description, _ := StringField(input, "description")
		if description != "" {
			return Clip(description+": "+command, 400)
		}
		return Clip(command, 400)
	}
	return Clip(toolName+" "+safeStringify(input), 400)
}

// SummarizeToolCall is summarizeToolCall: one line for the approval card.
func SummarizeToolCall(toolName string, input any) string {
	if toolName == "Bash" {
		d, _ := StringField(input, "description")
		if d = oneLine(d); d != "" {
			return Clip(d, 140)
		}
		command, _ := StringField(input, "command")
		first := ""
		for _, l := range strings.Split(command, "\n") {
			if jsonx.TrimJS(l) != "" {
				first = l
				break
			}
		}
		return Clip(oneLine(first), 140)
	}
	return Clip(oneLine(toolName+" "+safeStringify(input)), 140)
}

var (
	mdInlineRE = lazyre.New("[\\\\`*_\\[\\]<>|~]")
	mdBlockRE  = lazyre.New(`^(\s*)([#+-])`)
	mdListRE   = lazyre.New(`^(\s*\d+)([.)])`)
)

// EscapeMarkdown is escapeMarkdown.
func EscapeMarkdown(s string) string {
	s = mdInlineRE.ReplaceAllString(s, `\$0`)
	s = mdBlockRE.ReplaceAllString(s, `$1\$2`)
	return mdListRE.ReplaceAllString(s, `$1\$2`)
}

var (
	paraSplitRE  = lazyre.New(`\n\s*\n`)
	headingLead  = lazyre.New(`^(#{1,6}\s|---+$|` + "```" + `)`)
	headingLines = lazyre.New(`(?m)^#{1,6}\s+`)
)

// ConclusionOf is conclusionOf: the first prose paragraph, flattened.
func ConclusionOf(text string, max int) string {
	t := jsonx.TrimJS(strings.ReplaceAll(text, "\r", ""))
	if t == "" {
		return ""
	}
	var paragraphs []string
	for _, p := range paraSplitRE.Split(t, -1) {
		if p = jsonx.TrimJS(p); p != "" {
			paragraphs = append(paragraphs, p)
		}
	}
	prose := ""
	for _, p := range paragraphs {
		if !headingLead.MatchString(p) {
			prose = p
			break
		}
	}
	if prose == "" && len(paragraphs) > 0 {
		prose = paragraphs[0]
	}
	flat := jsonx.TrimJS(collapseJSSpace(headingLines.ReplaceAllString(prose, "")))
	return Clip(flat, max)
}

// ReportOf is reportOf: what the main conversation is told when a run
// finishes, its whole final reply. Keeping only the first paragraph dropped
// the "blocked: I need the project directory from you" after a verdict, so
// a stuck run read as finished. Leading headings and rules are skipped,
// paragraphs are kept, and a reply over max (UTF-16 units) is cut at a
// paragraph, else sentence, boundary with an ellipsis.
func ReportOf(text string, max int) string {
	t := jsonx.TrimJS(strings.ReplaceAll(text, "\r", ""))
	if t == "" {
		return ""
	}
	var paragraphs []string
	for _, p := range paraSplitRE.Split(t, -1) {
		if p = jsonx.TrimJS(p); p != "" {
			paragraphs = append(paragraphs, p)
		}
	}
	first := 0
	for first < len(paragraphs) && headingLead.MatchString(paragraphs[first]) {
		first++
	}
	if first == len(paragraphs) {
		first = 0
	}
	body := strings.Join(paragraphs[first:], "\n\n")
	u := utf16.Encode([]rune(body))
	if len(u) <= max || max < 3 {
		return Clip(body, max)
	}
	// Leave room for the longest ending, "\n\n…".
	room := u[:max-3]
	trim := func(n int) string { return strings.TrimRightFunc(string(utf16.Decode(room[:n])), jsonx.IsJSSpace) }
	// The latest boundary that still keeps at least half the room.
	para := -1
	for i := len(room) - 2; i >= 0; i-- {
		if room[i] == '\n' && room[i+1] == '\n' {
			para = i
			break
		}
	}
	if para*2 >= max {
		return trim(para) + "\n\n…"
	}
	// /[.!?。！？](?=\s|$)|[。！？]/g
	sentence := -1
	for i, c := range room {
		switch c {
		case '。', '！', '？':
			sentence = i + 1
		case '.', '!', '?':
			if i+1 == len(room) || jsonx.IsJSSpace(rune(room[i+1])) {
				sentence = i + 1
			}
		}
	}
	if sentence*2 >= max {
		return trim(sentence) + " …"
	}
	return Clip(body, max)
}

// ── Inbound triage ──────────────────────────────────────────────────────

var subjectPrefixRE = lazyre.New(`(?i)^\s*((re|fw|fwd|aw|sv|回复|答复|转发)\s*(\[\d+\])?\s*[:：]\s*)+`)

// NormalizeSubject is normalizeSubject.
func NormalizeSubject(subject string) string {
	s := subjectPrefixRE.ReplaceAllString(subject, "")
	return strings.ToLower(jsonx.TrimJS(collapseJSSpace(s)))
}

// InboundMessage is an external message for the user.
type InboundMessage struct {
	Source, From, Subject, Text, URL, ThreadKey string
	// Self is the user's own identity on this channel (their email
	// address), so their words are not taken for the sender's.
	Self string
}

// InboundKey is inboundKey: same key, same thread.
func InboundKey(m InboundMessage) string {
	if m.ThreadKey != "" {
		return m.Source + ":" + m.ThreadKey
	}
	return m.Source + ":" + strings.ToLower(m.From) + ":" + NormalizeSubject(m.Subject)
}

// TriageDecision is where an inbound message goes.
type TriageDecision struct {
	Action    string
	Interrupt bool
	ThreadID  string
	Title     string
	Summary   string
	Reason    string
}

// TriageCandidate is an open conversation triage may route to.
type TriageCandidate struct{ ID, Title string }

var braceRE = lazyre.New(`\{[\s\S]*\}`)

// ParseTriage is parseTriage; ok false is null.
func ParseTriage(text string, candidates []TriageCandidate, autoHandle bool) (TriageDecision, bool) {
	m := braceRE.FindString(text)
	if m == "" {
		return TriageDecision{}, false
	}
	v, err := jsonx.Parse([]byte(m))
	j, ok := jsonx.AsObject(v)
	if err != nil || !ok {
		return TriageDecision{}, false
	}
	action := "notify"
	if a, _ := j.Val("action").(string); a == "ignore" || a == "notify" || a == "new_thread" || a == "existing_thread" {
		action = a
	}
	threadID, _ := j.Val("threadId").(string)
	if action == "existing_thread" {
		found := false
		for _, c := range candidates {
			if c.ID == threadID {
				found = true
			}
		}
		if !found {
			action = "new_thread"
		}
	}
	if !autoHandle && (action == "new_thread" || action == "existing_thread") {
		action = "notify"
	}
	if action != "existing_thread" {
		threadID = ""
	}
	d := TriageDecision{Action: action, ThreadID: threadID}
	d.Interrupt, _ = j.Val("interrupt").(bool)
	if t, ok := j.Val("title").(string); ok && jsonx.TrimJS(t) != "" {
		d.Title = Clip(jsonx.TrimJS(t), 80)
	}
	if s, ok := j.Val("summary").(string); ok {
		d.Summary = Clip(jsonx.TrimJS(s), 300)
	}
	if s, ok := j.Val("reason").(string); ok {
		d.Reason = Clip(jsonx.TrimJS(s), 120)
	}
	return d, true
}

var bulkRE = lazyre.New(`(?i)(no-?reply|newsletter|notifications?@|mailer-daemon|marketing|digest|unsubscribe)`)

// FallbackTriage is fallbackTriage: without a model.
func FallbackTriage(m InboundMessage) TriageDecision {
	if m.Source == "notification" {
		s := m.Subject
		if s == "" {
			s = ConclusionOf(m.Text, 160)
		}
		return TriageDecision{Action: "ignore", Summary: Clip(s, 200), Reason: "already shown on the Mac"}
	}
	if bulkRE.MatchString(m.From + " " + sliceTailUTF16(m.Text, 600)) {
		s := m.Subject
		if s == "" {
			s = ConclusionOf(m.Text, 160)
		}
		if s == "" {
			s = "New message"
		}
		return TriageDecision{Action: "ignore", Summary: Clip(s, 200), Reason: "looks automated"}
	}
	s := m.Subject
	if s == "" {
		s = ConclusionOf(m.Text, 160)
	}
	if s == "" {
		s = "New message"
	}
	return TriageDecision{Action: "notify", Summary: Clip(s, 200), Reason: "no triage model"}
}

// ── Budget ──────────────────────────────────────────────────────────────

// LocalDay is localDay: the local calendar day, YYYY-MM-DD.
func LocalDay(t time.Time) string { return t.Local().Format("2006-01-02") }

// OverBudget is overBudget.
func OverBudget(spent float64, budget *float64) bool { return budget != nil && spent >= *budget }

// ── quiet replies (services/heartbeatReply.ts, shared/lib/noOutputReply.ts) ─

const noOutputWords = `(?:no output|nothing to report|无输出|無輸出|没有输出|沒有輸出|无内容|出力なし)`

var (
	noOutputBare = lazyre.New("(?i)^[\\s\"'`*_“”「」『』]*" + noOutputWords + "[\\s\"'`*_“”「」『』。.]*$")
	noOutputTail = lazyre.New("(?i)[(（]\\s*" + noOutputWords + "\\s*[)）][\\s\"'`*_“”「」『』。.]*$")
	// The whole reply is the bracketed sentinel with a stray token the
	// model let slip inside it ("(no output京)"): still silence. Only the
	// whole reply, so "… (no output from the linter)" is never taken for one.
	noOutputBracketStray = lazyre.New("(?i)^[\\s\"'`*_“”「」『』]*[(（]\\s*" + noOutputWords + "[^()（）\\n]{0,16}[)）][\\s\"'`*_“”「」『』。.]*$")
	noOutputHead         = lazyre.New("(?i)^[\\s\"'`*_“”「」『』]*[(（]\\s*" + noOutputWords + "\\s*[)）]")
	hbHead               = lazyre.New(`(?i)^HEARTBEAT_OK`)
	hbTail               = lazyre.New(`(?i)HEARTBEAT_OK\s*$`)
)

// IsQuietRunReply is isQuietRunReply: nothing worth telling the user.
func IsQuietRunReply(text string) bool {
	t := jsonx.TrimJS(text)
	if t == "" || noOutputBare.MatchString(t) || noOutputTail.MatchString(t) || noOutputBracketStray.MatchString(t) {
		return true
	}
	h := jsonx.TrimJS(collapseJSSpace(t))
	return hbHead.MatchString(h) || hbTail.MatchString(h)
}

// OpensQuiet is IsQuietRunReply for a room, where a bot that stays quiet
// sometimes goes on to say why ("(no output)\nThis one is for @dev."): the
// sentinel it opens with is its answer, the rest is not for the room.
func OpensQuiet(text string) bool {
	return IsQuietRunReply(text) || noOutputHead.MatchString(text)
}

// ── helpers ─────────────────────────────────────────────────────────────

// Clip is clip: at most max UTF-16 units, with an ellipsis.
func Clip(s string, max int) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= max {
		return s
	}
	cut := max - 1
	if cut < 0 {
		cut = 0
	}
	return strings.TrimRightFunc(string(utf16.Decode(u[:cut])), jsonx.IsJSSpace) + "…"
}

func sliceTailUTF16(s string, n int) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s
	}
	return string(utf16.Decode(u[len(u)-n:]))
}

// Round is round: four decimals, as Math.round(n*1e4)/1e4.
func Round(n float64) float64 { return jsRound(n*10000) / 10000 }

func jsRound(x float64) float64 {
	f := float64(int64(x))
	if x < 0 && f != x {
		f--
	}
	if x-f >= 0.5 {
		return f + 1
	}
	return f
}

var (
	turnEndFilterRE = lazyre.New(`^(content_filter|safety|prohibited_content|blocklist|spii|recitation|refusal|image_safety|sensitive)$`)
	turnEndToolRE   = lazyre.New(`^(tool_calls|tool_use|function_call)$`)
	turnEndLengthRE = lazyre.New(`^(length|max_tokens|max_output_tokens)$`)
)

// TurnEndFailure is turnEndFailure: why a background turn that ended with
// reason (the last step's raw finish reason) came to no conclusion, or ""
// when it ended as a turn should. A content filter's cut, a turn left on a
// tool call and a reply cut at the output limit were all marked done, with
// the provider's stock sentence or "Nothing to report" as the conclusion
// (Discord: 南京最清纯).
func TurnEndFailure(reason string, zh bool) string {
	return turnEndFailure(reason, zh, false)
}

// TurnEndFailureOf is TurnEndFailure for a run whose reply endedOnCompletion
// or not: one that handed its answer over through AttemptCompletion did
// not stop on a tool call, though its last step says tool_calls.
func TurnEndFailureOf(reason string, zh, endedOnCompletion bool) string {
	return turnEndFailure(reason, zh, endedOnCompletion)
}

func turnEndFailure(reason string, zh, endedOnCompletion bool) string {
	r := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(reason)), "-", "_")
	switch {
	case r == "":
		return ""
	case turnEndFilterRE.MatchString(r):
		if zh {
			return "被服务商的内容过滤中断（" + reason + "），没有得出结论"
		}
		return "the provider's content filter stopped it (" + reason + ") before it reached a conclusion"
	case turnEndToolRE.MatchString(r):
		if endedOnCompletion {
			return ""
		}
		if zh {
			return "停在了工具调用上（" + reason + "），没有得出结论"
		}
		return "it stopped on a tool call (" + reason + ") before it reached a conclusion"
	case turnEndLengthRE.MatchString(r):
		if zh {
			return "回复到了输出上限被截断（" + reason + "）"
		}
		return "its reply was cut off at the output limit (" + reason + ")"
	}
	return ""
}
