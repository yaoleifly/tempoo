package refs

// G324: the @-picker's message, artifact, tool and file kinds
// (providers.ts messageProvider, artifactProvider, toolProvider and
// fileProvider) answer in Go. Before, every search inside a thread deferred
// the whole request (the thread's transcript and the workspace's file tree
// were Node's), so typing @ in almost any thread woke Node.
//
// Node still answers when:
//   - ALMA_NODE_REFS_THREADSEARCH=1 (the kill switch);
//   - the thread's read is Node's (a generating thread, a repair Go does not
//     make) or a stored message holds a lone surrogate escape;
//   - a message holds a value Node would String() from a non-string;
//   - an artifact's text holds U+212A or U+017F (JS case-insensitive
//     matching without the u flag does not fold them as Go does);
//   - a message candidate is returned and its createdAt is not one Go
//     formats like Date.toLocaleString() under this process's locale and
//     time zone (Windows: always, as ICU reads the user's locale there);
//   - the context workspace is on a remote host (its tree is the remote
//     daemon's), or the server wired no FileTree.

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

// ThreadSearchEnv is G324's kill switch.
const ThreadSearchEnv = "ALMA_NODE_REFS_THREADSEARCH"

func threadSearchInGo() bool { return os.Getenv(ThreadSearchEnv) != "1" }

// FileTreeFunc is buildFileTreeShared(wsPath, {showHiddenFiles: false}) for
// a local workspace: remote=true when the path is a remote host's (Node's).
type FileTreeFunc func(ctx context.Context, wsPath string) (tree []any, remote bool, err error)

// threadRead is the search's one getThreadWithMessages(threadId).
type threadRead struct {
	done bool
	msgs []*jsonx.Object // nil: no such thread
	err  error
}

func (c *searchCtx) threadMessages() ([]*jsonx.Object, error) {
	if !c.tr.done {
		c.tr.done = true
		c.tr.msgs, c.tr.err = c.readThreadMessages()
	}
	return c.tr.msgs, c.tr.err
}

// surrogateLike finds a stored surrogate escape, backslash-u D800 to DFFF
// (LIKE is ASCII case-insensitive): JSON.parse keeps a lone surrogate, Go
// reads U+FFFD.
var surrogateLike = func() string {
	var alts []string
	for _, h := range []string{"8", "9", "a", "b", "c", "d", "e", "f"} {
		alts = append(alts, `message LIKE '%\`+`ud`+h+`%'`)
	}
	return strings.Join(alts, " OR ")
}()

func (c *searchCtx) readThreadMessages() ([]*jsonx.Object, error) {
	db := c.s.db("chat_threads", "chat_messages")
	if db == nil {
		return nil, errDefer
	}
	var bad int
	if err := db.QueryRowContext(c.ctx, `SELECT EXISTS(SELECT 1 FROM chat_messages WHERE thread_id = ? AND (`+surrogateLike+`))`, *c.threadID).Scan(&bad); err != nil || bad != 0 {
		return nil, errDefer
	}
	th, err := threadshttp.ReadThreadRepaired(c.ctx, db, *c.threadID)
	if err != nil {
		return nil, errDefer
	}
	if th == nil {
		return nil, nil
	}
	list, ok := th.Val("messages").([]any)
	if !ok {
		return nil, errDefer
	}
	out := make([]*jsonx.Object, len(list))
	for i, m := range list {
		o, ok := jsonx.AsObject(m)
		if !ok {
			return nil, errDefer
		}
		out[i] = o
	}
	return out, nil
}

// threadKind runs a thread-scoped kind: [] without a thread or when the
// thread does not exist.
func (c *searchCtx) threadKind(each func(tid string, row, msg *jsonx.Object) ([]candidate, error)) ([]candidate, error) {
	if !set(c.threadID) {
		return []candidate{}, nil
	}
	if !threadSearchInGo() {
		return nil, errDefer
	}
	ms, err := c.threadMessages()
	if err != nil || ms == nil {
		return []candidate{}, err
	}
	cand := []candidate{}
	for _, row := range ms {
		msg, ok := jsonx.AsObject(row.Val("message"))
		if !ok {
			return nil, errDefer // m.message.role throws in Node
		}
		got, err := each(*c.threadID, row, msg)
		if err != nil {
			return nil, err
		}
		cand = append(cand, got...)
	}
	if c.query == "" {
		for i, j := 0, len(cand)-1; i < j; i, j = i+1, j-1 {
			cand[i], cand[j] = cand[j], cand[i]
		}
		return head(cand, c.limit), nil
	}
	return rankCandidates(cand, c.limit), nil
}

// ---- message ---------------------------------------------------------------

func (c *searchCtx) messageKind() ([]candidate, error) {
	created := map[candidate]string{}
	out, err := c.threadKind(func(tid string, row, msg *jsonx.Object) ([]candidate, error) {
		role, _ := msg.Val("role").(string)
		if role != "user" && role != "assistant" {
			return nil, nil
		}
		title, err := messageTitleOf(msg, role)
		if err != nil {
			return nil, err
		}
		if title == "user message" || title == "assistant message" {
			return nil, nil
		}
		sid, ok := or(row.Val("slotId"), row.Val("id")).(string)
		if !ok || sid == "" {
			return nil, errDefer
		}
		at, ok := row.Val("createdAt").(string)
		if !ok {
			return nil, errDefer
		}
		score := 1.0
		if c.query != "" {
			text, ok := uiMessageText(msg)
			if !ok {
				return nil, errDefer
			}
			if score, err = c.fz(StripInline(text)); err != nil {
				return nil, err
			}
		}
		cd := mk("message", FormatURI("thread", tid, "message", sid), tid+"/"+sid, title, "", score, obj("role", role, "createdAt", at))
		created[cd] = at
		return []candidate{cd}, nil
	})
	if err != nil {
		return nil, err
	}
	// The subtitle's toLocaleString, only for what is returned.
	for _, cd := range out {
		role, _ := cd.Val("meta").(*jsonx.Object).Val("role").(string)
		date, ok := localeDate(created[cd])
		if !ok {
			return nil, errDefer
		}
		cd.Set("subtitle", role+" · "+date)
	}
	return out, nil
}

// messageTitleOf is providers.ts messageTitle: the first non-blank line of
// excerptBlockText, clipped to 60, or "<role> message".
func messageTitleOf(msg *jsonx.Object, role string) (string, error) {
	text, err := excerptText(msg)
	if err != nil {
		return "", err
	}
	first := ""
	for _, l := range strings.Split(jsonx.TrimJS(StripInline(text)), "\n") {
		if jsonx.TrimJS(l) != "" {
			first = l
			break
		}
	}
	t, err := cl(first, 60)
	if err != nil {
		return "", err
	}
	if t == "" {
		t = role + " message"
	}
	return t, nil
}

// partType is String(part.type ?? empty); a non-string type is Node's.
func partType(p *jsonx.Object) (string, error) {
	switch t := p.Val("type").(type) {
	case nil:
		return "", nil
	case string:
		return t, nil
	}
	return "", errDefer
}

// strField is String(v ?? empty) for a string or nullish v.
func strField(v any) (string, error) {
	switch s := v.(type) {
	case nil:
		return "", nil
	case string:
		return s, nil
	}
	return "", errDefer
}

// excerptText is excerptBlockText before stripInlineReferences: the text of
// transcript.ts messageBlocks' last reply block, else of its first block.
func excerptText(msg *jsonx.Object) (string, error) {
	parts, isArr := msg.Val("parts").([]any)
	if !isArr {
		return "", nil
	}
	reply, hasReply := "", false
	for _, raw := range parts {
		p, ok := jsonx.AsObject(raw)
		if !ok {
			continue
		}
		typ, err := partType(p)
		if err != nil {
			return "", err
		}
		if typ != "text" {
			continue
		}
		s, err := strField(p.Val("text"))
		if err != nil {
			return "", err
		}
		if s = jsonx.TrimJS(s); s != "" {
			reply, hasReply = s, true
		}
	}
	if hasReply {
		return reply, nil
	}
	// No reply block: the first tool or file block.
	for _, raw := range parts {
		p, ok := jsonx.AsObject(raw)
		if !ok {
			continue
		}
		typ, _ := partType(p)
		switch {
		case strings.HasPrefix(typ, "tool-") || typ == "dynamic-tool":
			text, err := toolBlockText(p)
			if err != nil || text != "" {
				return text, err
			}
		case typ == "file":
			name, err := strField(firstNonNull(p.Val("filename"), p.Val("name"), p.Val("url")))
			if err != nil {
				return "", err
			}
			if name == "" {
				return "[file]", nil
			}
			return "[file: " + name + "]", nil
		}
	}
	return "", nil
}

func firstNonNull(vs ...any) any {
	for _, v := range vs {
		if v != nil {
			return v
		}
	}
	return nil
}

// toolBlockText is a tool part's block: its call, result and error lines.
func toolBlockText(p *jsonx.Object) (string, error) {
	var lines []string
	in, err := transcriptClip(stringifyPayload(firstNonNull(p.Val("input"), p.Val("args"), p.Val("arguments"))), 600)
	if err != nil {
		return "", err
	}
	if in != "" {
		lines = append(lines, "call: "+in)
	}
	res := subagentReport(p.Val("output"))
	if res == "" {
		res = stringifyPayload(firstNonNull(p.Val("output"), p.Val("result")))
	}
	if res, err = transcriptClip(res, 2000); err != nil {
		return "", err
	}
	if res != "" {
		lines = append(lines, "result: "+res)
	}
	if e, ok := p.Val("errorText").(string); ok && jsonx.TrimJS(e) != "" {
		e, err := transcriptClip(e, 600)
		if err != nil {
			return "", err
		}
		lines = append(lines, "error: "+e)
	}
	return strings.Join(lines, "\n"), nil
}

// transcriptClip is transcript.ts clip: trimmed, and past max cut with a
// count of what is left out (a cut through a surrogate pair is Node's).
func transcriptClip(text string, max int) (string, error) {
	t := jsonx.TrimJS(text)
	n := len16(t)
	if n <= max {
		return t, nil
	}
	h, cut := slice16(t, max)
	if cut {
		return "", errDefer
	}
	return h + "… [" + strconv.Itoa(n-max) + " more chars]", nil
}

func stringifyPayload(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	}
	return string(jsonx.Marshal(v))
}

// subagentReport is a Task result's own summary.
func subagentReport(output any) string {
	o, ok := jsonx.AsObject(output)
	if !ok {
		return ""
	}
	for _, k := range []string{"result", "summary", "text", "output", "content"} {
		if s, ok := o.Val(k).(string); ok && jsonx.TrimJS(s) != "" {
			return s
		}
	}
	return ""
}

// ---- toLocaleString ----------------------------------------------------------

// localeDate is new Date(iso).toLocaleString() under this process's
// default locale and time zone, for the locales whose format is known here.
func localeDate(iso string) (string, bool) {
	t, err := time.Parse("2006-01-02T15:04:05.000Z", iso)
	if err != nil || len(iso) != 24 {
		return "", false
	}
	style, loc, ok := nodeLocale()
	if !ok {
		return "", false
	}
	return formatLocale(style, t.In(loc))
}

// localeStyles maps a POSIX locale (codeset dropped) to the format ICU
// gives it (checked against the bundled Node).
var localeStyles = map[string]string{
	"": "en-US", "C": "en-US", "POSIX": "en-US", "en": "en-US", "en_US": "en-US",
	"en_SG": "en-SG", "en_AU": "en-SG", "en_GB": "en-GB", "en_CA": "en-CA",
	"en_IN": "en-IN", "en_HK": "en-IN", "en_NZ": "en-NZ", "en_IE": "en-IE", "en_ZA": "en-ZA",
	"zh": "zh", "zh_CN": "zh", "ja": "ja", "ja_JP": "ja",
	"de": "de", "de_DE": "de", "de_AT": "de", "de_CH": "de",
	"fr": "fr", "fr_FR": "fr", "fr_BE": "fr",
	"it": "it", "it_IT": "it", "pt": "it", "pt_BR": "it",
	"ru": "ru", "ru_RU": "ru", "es": "es", "es_ES": "es", "nl": "nl", "nl_NL": "nl",
}

var (
	nodeLocaleEnv = os.LookupEnv
	nodeLocaleOS  = runtime.GOOS
	// nodeWinLocale is the Windows user's locale name (en-US), which ICU
	// starts in there whatever LANG says (G462,
	// g462_winlocale_windows.go); !ok: unknown.
	nodeWinLocale = func() (string, bool) { return "", false }
	nodeWinZone   = func() *time.Location { return time.Local }
)

// nodeLocale is ICU's default locale and the process time zone as Node
// reads them on macOS and Linux: the first of LC_ALL, LC_MESSAGES and LANG
// that is set, and TZ (else the system zone, as time.Local).
func nodeLocale() (style string, loc *time.Location, ok bool) {
	if nodeLocaleOS == "windows" {
		return windowsLocale()
	}
	id := ""
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v, set := nodeLocaleEnv(k); set {
			if v == "" || strings.ContainsRune(v, '@') {
				return "", nil, false // "und", or a variant tag
			}
			id, _, _ = strings.Cut(v, ".")
			if id == "" {
				return "", nil, false
			}
			break
		}
	}
	if style, ok = localeStyles[id]; !ok {
		return "", nil, false
	}
	loc = time.Local
	if tz, set := nodeLocaleEnv("TZ"); set {
		if tz == "" {
			loc = time.UTC
		} else if l, err := time.LoadLocation(strings.TrimPrefix(tz, ":")); err == nil {
			loc = l
		} else {
			return "", nil, false
		}
	}
	return style, loc, true
}

// windowsLocale is nodeLocale on Windows (G462): ICU's default locale is
// the user's (GetUserDefaultLocaleName, en-US, read as en_US), and the
// zone the system's, as time.Local reads it. A TZ that is set is Node's
// (Go does not know how ICU takes it there).
func windowsLocale() (string, *time.Location, bool) {
	if _, set := nodeLocaleEnv("TZ"); set {
		return "", nil, false
	}
	name, ok := nodeWinLocale()
	if !ok || strings.ContainsAny(name, ".@") {
		return "", nil, false
	}
	style, ok := localeStyles[strings.ReplaceAll(name, "-", "_")]
	if !ok || name == "" {
		return "", nil, false
	}
	return style, nodeWinZone(), true
}

// formatLocale is toLocaleString() of t (already in its zone) in style.
func formatLocale(style string, t time.Time) (string, bool) {
	y, mo, d := t.Date()
	m := int(mo)
	h, mi, s := t.Clock()
	if y < 1000 || y > 9999 {
		return "", false
	}
	h12 := h % 12
	if h12 == 0 {
		h12 = 12
	}
	period := func(am, pm string) string {
		if h < 12 {
			return am
		}
		return pm
	}
	switch style {
	case "en-US":
		return fmt.Sprintf("%d/%d/%d, %d:%02d:%02d %s", m, d, y, h12, mi, s, period("AM", "PM")), true
	case "en-SG":
		return fmt.Sprintf("%02d/%02d/%d, %d:%02d:%02d %s", d, m, y, h12, mi, s, period("am", "pm")), true
	case "en-GB":
		return fmt.Sprintf("%02d/%02d/%d, %02d:%02d:%02d", d, m, y, h, mi, s), true
	case "en-CA":
		return fmt.Sprintf("%d-%02d-%02d, %d:%02d:%02d %s", y, m, d, h12, mi, s, period("a.m.", "p.m.")), true
	case "en-IN":
		return fmt.Sprintf("%d/%d/%d, %d:%02d:%02d %s", d, m, y, h12, mi, s, period("am", "pm")), true
	case "en-NZ":
		return fmt.Sprintf("%d/%02d/%d, %d:%02d:%02d %s", d, m, y, h12, mi, s, period("am", "pm")), true
	case "en-IE":
		return fmt.Sprintf("%d/%d/%d, %02d:%02d:%02d", d, m, y, h, mi, s), true
	case "en-ZA":
		return fmt.Sprintf("%d/%02d/%02d, %02d:%02d:%02d", y, m, d, h, mi, s), true
	case "zh":
		return fmt.Sprintf("%d/%d/%d %02d:%02d:%02d", y, m, d, h, mi, s), true
	case "ja":
		return fmt.Sprintf("%d/%d/%d %d:%02d:%02d", y, m, d, h, mi, s), true
	case "de":
		return fmt.Sprintf("%d.%d.%d, %02d:%02d:%02d", d, m, y, h, mi, s), true
	case "fr":
		return fmt.Sprintf("%02d/%02d/%d %02d:%02d:%02d", d, m, y, h, mi, s), true
	case "it":
		return fmt.Sprintf("%02d/%02d/%d, %02d:%02d:%02d", d, m, y, h, mi, s), true
	case "ru":
		return fmt.Sprintf("%02d.%02d.%d, %02d:%02d:%02d", d, m, y, h, mi, s), true
	case "es":
		return fmt.Sprintf("%d/%d/%d, %d:%02d:%02d", d, m, y, h, mi, s), true
	case "nl":
		return fmt.Sprintf("%d-%d-%d, %02d:%02d:%02d", d, m, y, h, mi, s), true
	}
	return "", false
}

// ---- artifact --------------------------------------------------------------

func (c *searchCtx) artifactKind() ([]candidate, error) {
	return c.threadKind(func(tid string, row, msg *jsonx.Object) ([]candidate, error) {
		if msg.Val("role") != "assistant" {
			return nil, nil
		}
		text, ok := uiMessageText(msg)
		if !ok {
			return nil, errDefer
		}
		if text == "" {
			return nil, nil
		}
		mid, ok := row.Val("id").(string)
		if !ok {
			return nil, errDefer
		}
		arts, ok := parseArtifacts(text, mid)
		if !ok {
			return nil, errDefer
		}
		var out []candidate
		for _, a := range arts {
			title := a.title
			if title == "" {
				title = a.typ + " artifact"
			}
			sub := a.typ
			var lang any
			if a.lang != "" {
				sub += " · " + a.lang
				lang = a.lang
			}
			score, err := c.score(a.title, a.typ, lang)
			if err != nil {
				return nil, err
			}
			out = append(out, mk("artifact", FormatURI("artifact", tid, mid, a.id), tid+"/"+mid+"/"+a.id, title, sub, score, nil))
		}
		return out, nil
	})
}

type parsedArtifact struct {
	id, typ, title, lang string
	start, end           int
}

// jsSpaceClass is JS `\s`.
const jsSpaceClass = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

const fence = "```"

var (
	artifactXMLRe  = lazyre.New(`(?i)<artifact` + jsSpaceClass + `+(?:[^>]*?` + jsSpaceClass + `+)?type=["']([^"']+)["'](?:` + jsSpaceClass + `+[^>]*?` + jsSpaceClass + `+)?(?:title=["']([^"']+)["'])?[^>]*>([\s\S]*?)</artifact>`)
	artifactExtRe  = lazyre.New(`(?i)` + fence + `artifact:(\w+)(?::([^\n]+))?\n([\s\S]*?)` + fence)
	artifactAutoRe = lazyre.New(fence + `(\w*)\n([\s\S]*?)` + fence)
	mermaidRe      = lazyre.New(`^(graph|sequenceDiagram|classDiagram|flowchart|erDiagram|gantt|pie|gitGraph|mindmap|timeline|journey)`)
	reactFnRe      = lazyre.New(`function` + jsSpaceClass + `+\w+` + jsSpaceClass + `*\([^)]*\)` + jsSpaceClass + `*\{[\s\S]*return` + jsSpaceClass + `*\(?` + jsSpaceClass + `*<`)
	reactTitleRe   = lazyre.New(`(?:export` + jsSpaceClass + `+(?:default` + jsSpaceClass + `+)?)?(?:function|const)` + jsSpaceClass + `+(\w+)`)
	htmlTitleRe    = lazyre.New(`(?i)<title>([^<]+)</title>`)
)

var artifactTypes = map[string]bool{"code": true, "html": true, "react": true, "mermaid": true, "svg": true, "script": true}

// parseArtifacts is shared/lib/artifactParser.ts parseArtifacts(text,
// messageId, false). Offsets are bytes, not UTF-16 units: they are only
// compared. ok=false where Go's case folding is not JS's.
func parseArtifacts(text, messageID string) ([]parsedArtifact, bool) {
	if strings.ContainsRune(text, rune(0x212a)) || strings.ContainsRune(text, rune(0x17f)) {
		return nil, false
	}
	var all []parsedArtifact
	group := func(m []int, i int) (string, bool) {
		if m[2*i] < 0 {
			return "", false
		}
		return text[m[2*i]:m[2*i+1]], true
	}
	for _, m := range artifactXMLRe.FindAllStringSubmatchIndex(text, -1) {
		raw, _ := group(m, 1)
		typ, ok := jsLower(raw)
		if !ok {
			return nil, false
		}
		if !artifactTypes[typ] {
			continue
		}
		body, _ := group(m, 3)
		title, _ := group(m, 2)
		if title == "" {
			title = extractTitle(typ, "", body)
		}
		all = append(all, parsedArtifact{typ: typ, title: title, start: m[0], end: m[1]})
	}
	for _, m := range artifactExtRe.FindAllStringSubmatchIndex(text, -1) {
		raw, _ := group(m, 1)
		typ := strings.ToLower(raw)
		if !artifactTypes[typ] {
			continue
		}
		body, _ := group(m, 3)
		content := jsonx.TrimJS(body)
		custom, _ := group(m, 2)
		title := jsonx.TrimJS(custom)
		if title == "" {
			title = extractTitle(typ, typ, content)
		}
		lang := typ
		switch typ {
		case "react":
			lang = "tsx"
		case "script":
			lang = "typescript"
		}
		all = append(all, parsedArtifact{typ: typ, title: title, lang: lang, start: m[0], end: m[1]})
	}
	existing := append([]parsedArtifact(nil), all...)
	for _, m := range artifactAutoRe.FindAllStringSubmatchIndex(text, -1) {
		start, end := m[0], m[1]
		overlaps := false
		for _, r := range existing {
			if (start >= r.start && start < r.end) || (end > r.start && end <= r.end) {
				overlaps = true
				break
			}
		}
		if overlaps {
			continue
		}
		lang, _ := group(m, 1)
		body, _ := group(m, 2)
		content := jsonx.TrimJS(body)
		if content == "" {
			continue
		}
		typ := detectArtifactType(lang, content)
		if typ == "" || typ == "mermaid" {
			continue
		}
		all = append(all, parsedArtifact{typ: typ, title: extractTitle(typ, lang, content), lang: lang, start: start, end: end})
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].start < all[j].start })
	for i := range all {
		all[i].id = "artifact-" + messageID + "-" + strconv.Itoa(i)
	}
	return all, true
}

func detectArtifactType(language, content string) string {
	lang := strings.ToLower(jsonx.TrimJS(language)) // \w*: ASCII
	switch lang {
	case "bun", "script":
		return "script"
	case "typescript", "ts", "javascript", "js":
		if strings.Contains(content, "Bun.") || (strings.Contains(content, "import { ") && strings.Contains(content, ` from "bun`)) {
			return "script"
		}
	}
	if lang == "mermaid" || mermaidRe.MatchString(strings.TrimLeftFunc(content, jsonx.IsJSSpace)) {
		return "mermaid"
	}
	if lang == "svg" || (lang == "xml" && strings.Contains(content, "<svg")) {
		return "svg"
	}
	if lang == "html" || lang == "htm" {
		return "html"
	}
	if lang == "jsx" || lang == "tsx" {
		if strings.Contains(content, "export default") || strings.Contains(content, "export function") || strings.Contains(content, "export const") || reactFnRe.MatchString(content) {
			return "react"
		}
	}
	return ""
}

func extractTitle(typ, language, content string) string {
	switch typ {
	case "react":
		if m := reactTitleRe.FindStringSubmatch(content); m != nil {
			return m[1]
		}
	case "html":
		if m := htmlTitleRe.FindStringSubmatch(content); m != nil {
			return m[1]
		}
	}
	switch typ {
	case "code":
		if language == "" {
			language = "unknown"
		}
		return "Code (" + language + ")"
	case "html":
		return "HTML Preview"
	case "react":
		return "React Component"
	case "mermaid":
		return "Mermaid Diagram"
	case "svg":
		return "SVG Image"
	case "script":
		return "Bun Script"
	}
	return ""
}

// ---- tool ------------------------------------------------------------------

func (c *searchCtx) toolKind() ([]candidate, error) {
	return c.threadKind(func(tid string, row, msg *jsonx.Object) ([]candidate, error) {
		var parts []any
		switch p := msg.Val("parts").(type) {
		case []any:
			parts = p
		case string: // for…of walks its characters: no tool parts
		default:
			if jsonx.Truthy(p) {
				return nil, errDefer // for…of throws in Node
			}
		}
		var out []candidate
		for _, raw := range parts {
			p, ok := jsonx.AsObject(raw)
			if !ok {
				continue
			}
			typ, ok := p.Val("type").(string)
			if !ok || !(strings.HasPrefix(typ, "tool-") || typ == "dynamic-tool") {
				continue
			}
			callID := p.Val("toolCallId")
			if !jsonx.Truthy(callID) {
				continue
			}
			cid, ok := callID.(string)
			if !ok {
				return nil, errDefer
			}
			var name any = typ[len("tool-"):]
			if typ == "dynamic-tool" {
				name = or(p.Val("toolName"), "tool")
			}
			ns, ok := name.(string)
			if !ok {
				return nil, errDefer
			}
			input, has := p.Get("input")
			var shown, scored string
			switch v := input.(type) {
			case string:
				shown, scored = v, v
			case nil:
				if has {
					shown = "null" // typeof null === 'object'
				}
				scored = `""`
			default:
				shown = string(jsonx.Marshal(v))
				scored = shown
			}
			sub, err := cl(shown, 80)
			if err != nil {
				return nil, err
			}
			score, err := c.score(ns, scored)
			if err != nil {
				return nil, err
			}
			out = append(out, mk("tool", FormatURI("tool", tid, cid), tid+"/"+cid, ns, sub, score, nil))
		}
		return out, nil
	})
}

// ---- file ------------------------------------------------------------------

const fileTreeTTL = 8 * time.Second

type flatFile struct {
	name, path string
	isDir      bool
	modifiedAt any
	hasMod     bool
}

type fileTreeEntry struct {
	at    time.Time
	files []flatFile
}

type fileTreeCache struct {
	mu sync.Mutex
	m  map[string]fileTreeEntry
}

func (t *fileTreeCache) clear() {
	t.mu.Lock()
	t.m = nil
	t.mu.Unlock()
}

// expire drops the tree of id taken at at, once it is too old to use.
func (t *fileTreeCache) expire(id string, at time.Time) {
	t.mu.Lock()
	if e, ok := t.m[id]; ok && e.at.Equal(at) {
		delete(t.m, id)
	}
	t.mu.Unlock()
}

// workspaceFiles is flatWorkspaceFiles(ws): the tree flattened depth-first,
// kept 8s per workspace id.
func (c *searchCtx) workspaceFiles(id, wsPath string) ([]flatFile, error) {
	s := c.s
	now := s.now()
	s.trees.mu.Lock()
	e, ok := s.trees.m[id]
	s.trees.mu.Unlock()
	if ok && now.Sub(e.at) < fileTreeTTL {
		return e.files, nil
	}
	tree, remote, err := s.FileTree(c.ctx, wsPath)
	if err != nil || remote {
		return nil, errDefer
	}
	out := []flatFile{}
	if !flattenTree(tree, &out) {
		return nil, errDefer
	}
	s.trees.mu.Lock()
	if s.trees.m == nil {
		s.trees.m = map[string]fileTreeEntry{}
	}
	s.trees.m[id] = fileTreeEntry{at: now, files: out}
	s.trees.mu.Unlock()
	time.AfterFunc(fileTreeTTL, func() { s.trees.expire(id, now) })
	return out, nil
}

func flattenTree(nodes []any, out *[]flatFile) bool {
	for _, n := range nodes {
		o, ok := jsonx.AsObject(n)
		if !ok {
			return false
		}
		name, ok1 := o.Val("name").(string)
		p, ok2 := o.Val("path").(string)
		if !ok1 || !ok2 {
			return false
		}
		mod, has := o.Get("modifiedAt")
		*out = append(*out, flatFile{name: name, path: p, isDir: o.Val("type") == "directory", modifiedAt: mod, hasMod: has})
		if ch := o.Val("children"); ch != nil {
			list, ok := ch.([]any)
			if !ok || !flattenTree(list, out) {
				return false
			}
		}
		if len(*out) > 20000 {
			return true
		}
	}
	return true
}

func (c *searchCtx) file() ([]candidate, error) {
	ws, err := c.contextWorkspace()
	if err != nil {
		return nil, err
	}
	if ws == nil {
		return []candidate{}, nil
	}
	if !threadSearchInGo() || c.s.FileTree == nil || truthy(ws.Val("remote_host_id")) {
		return nil, errDefer // the remote daemon's tree, or Node's
	}
	id, err1 := strOf(ws, "id")
	wsPath, err2 := strOf(ws, "path")
	if err1 != nil || err2 != nil || id == "" {
		return nil, errDefer
	}
	files, err := c.workspaceFiles(id, wsPath)
	if err != nil {
		return nil, err
	}
	toCandidate := func(f flatFile, score float64) candidate {
		title := f.name
		if f.isDir {
			title += "/"
		}
		var sub any = posixDirname(strings.ReplaceAll(f.path, `\`, "/"))
		if sub == "." {
			sub = or(ws.Val("name"), ws.Val("path"))
		}
		meta := obj("path", f.path, "isDir", f.isDir, "workspaceId", id)
		if f.hasMod {
			meta.Set("modifiedAt", f.modifiedAt)
		}
		segs := []string{id}
		for _, seg := range strings.Split(f.path, "/") {
			if seg != "" {
				segs = append(segs, seg)
			}
		}
		return mk("file", FormatURI("file", segs...), id+"/"+f.path, title, sub, score, meta)
	}
	if c.query == "" {
		type dated struct {
			f  flatFile
			ms int64
		}
		var list []dated
		for _, f := range files {
			if f.isDir {
				continue
			}
			var ms int64
			if jsonx.Truthy(f.modifiedAt) {
				s, ok := f.modifiedAt.(string)
				t, err := time.Parse("2006-01-02T15:04:05.000Z", s)
				if !ok || err != nil || len(s) != 24 {
					return nil, errDefer // Date.parse of another shape
				}
				ms = t.UnixMilli()
			}
			list = append(list, dated{f, ms})
		}
		sort.SliceStable(list, func(i, j int) bool { return list[i].ms > list[j].ms })
		out := []candidate{}
		for _, d := range head(list, c.limit) {
			out = append(out, toCandidate(d.f, 1))
		}
		return out, nil
	}
	cand := make([]candidate, 0, len(files))
	for _, f := range files {
		score, err := c.fz(f.name, f.path)
		if err != nil {
			return nil, err
		}
		if f.isDir {
			score--
		}
		cand = append(cand, toCandidate(f, score))
	}
	return rankCandidates(cand, c.limit), nil
}

// posixDirname is path.posix.dirname.
func posixDirname(p string) string {
	if p == "" {
		return "."
	}
	hasRoot := p[0] == '/'
	end := -1
	matchedSlash := true
	for i := len(p) - 1; i >= 1; i-- {
		if p[i] == '/' {
			if !matchedSlash {
				end = i
				break
			}
		} else {
			matchedSlash = false
		}
	}
	if end == -1 {
		if hasRoot {
			return "/"
		}
		return "."
	}
	if hasRoot && end == 1 {
		return "//"
	}
	return p[:end]
}
