package compaction

import (
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The gap pass of a compaction (postmortem/357):
// electron/compaction-gaps.ts. GapCandidates lists what a summary leaves
// out — the previous summary's and the transcript's identifiers, and short
// lines the user wrote — a model judges each keep or drop (GapSystem), and
// GapVerdict reads its answer into the lines FinalizeSummaryWith adds. Both
// ports run testdata/gap_cases.json.

// GapItem is GapItem: Kind "id" or "rule".
type GapItem struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
	Line  string `json:"line"`
	// Abbreviated: the note names it only shortened (its tail, ~ for the
	// home folder); kept whatever the answer says.
	Abbreviated bool `json:"abbreviated,omitempty"`
	// Open: the previous summary's open work (In progress, Not done,
	// Promised, Waiting on, First next action) names it; dropped only with
	// evidence.
	Open bool `json:"open,omitempty"`
}

var gapHome = lazyre.New(`^/(?:Users|home)/[^/]+(/.*)$`)

// abbreviated is abbreviated: whether note names value only by its last
// path segment (a run id, a file name) or with ~ for its home folder.
func abbreviated(value, note string) bool {
	if m := gapHome.FindStringSubmatch(value); m != nil && strings.Contains(note, "~"+m[1]) {
		return true
	}
	if !strings.Contains(value, "/") {
		return false
	}
	trimmed := strings.TrimRight(value, "/")
	tail := trimmed[strings.LastIndex(trimmed, "/")+1:]
	return utf8.RuneCountInString(tail) >= 5 && strings.ContainsAny(tail, "0123456789._-") && strings.Contains(note, tail)
}

// MaxGapRules is MAX_GAP_RULES.
const MaxGapRules = 80

const (
	minGapRule = 4
	maxGapRule = 200
)

func isHandleChar(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("_/.:~@#$-", c) >= 0
}

func isWordChar(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '/' || c == '-'
}

func isAlnum(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

func wrapBare(segment, value string, atLineStart, atLineEnd bool) string {
	var out strings.Builder
	from := 0
	for at := strings.Index(segment, value); at >= 0; {
		end := at + len(value)
		before, after, next := byte('`'), byte('`'), byte(' ')
		if at > 0 {
			before = segment[at-1]
		} else if atLineStart {
			before = ' '
		}
		if end < len(segment) {
			after = segment[end]
		} else if atLineEnd {
			after = ' '
		}
		if end+1 < len(segment) {
			next = segment[end+1]
		}
		if isHandleChar(before) || isWordChar(after) || ((after == '.' || after == ':') && isAlnum(next)) {
			at++
		} else {
			out.WriteString(segment[from:at] + "`" + value + "`")
			from = end
			at = end
		}
		i := strings.Index(segment[at:], value)
		if i < 0 {
			break
		}
		at += i
	}
	out.WriteString(segment[from:])
	return out.String()
}

// MarkIdentifiers is markIdentifiers: note with the conversation's
// identifiers it writes bare put in code spans, longest first, so the next
// merge's checklist (code spans and URLs only) still sees them; the
// Constraints section, the user's words, is left as it is.
func MarkIdentifiers(note, transcript, previousSummary string) string {
	var all []Identifier
	if previousSummary != "" {
		all = append(all, ExtractIdentifiers(previousSummary, MaxIdentifiers)...)
	}
	all = append(all, ExtractIdentifiers(transcript, MaxIdentifiers)...)
	var values []string
	listed := map[string]bool{}
	for _, i := range all {
		if listed[i.Value] || strings.HasPrefix(i.Value, "http") || !strings.Contains(note, i.Value) {
			continue
		}
		listed[i.Value] = true
		values = append(values, i.Value)
	}
	if len(values) == 0 {
		return note
	}
	sort.SliceStable(values, func(a, b int) bool { return utf8.RuneCountInString(values[a]) > utf8.RuneCountInString(values[b]) })
	fenced, constraints := false, false
	lines := strings.Split(note, "\n")
	for n, line := range lines {
		if strings.HasPrefix(trimASCIISpaces(line), "```") {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		if gapSection.MatchString(line) {
			constraints = gapConstraints.MatchString(line)
		}
		if constraints {
			continue
		}
		for _, v := range values {
			if !strings.Contains(line, v) {
				continue
			}
			parts := strings.Split(line, "`")
			if len(parts)%2 == 0 {
				break
			}
			for i, p := range parts {
				if i%2 == 0 {
					parts[i] = wrapBare(p, v, i == 0, i == len(parts)-1)
				}
			}
			line = strings.Join(parts, "`")
		}
		lines[n] = line
	}
	return strings.Join(lines, "\n")
}

// GapSystem is GAP_SYSTEM (TestGapSystemMatchesTS).
const GapSystem = `You audit a handoff note. A model wrote the note from a long conversation; the next agent will read only the note. Below the note are items that the note does not contain verbatim: identifiers, each with the line of its latest mention in the conversation or in the previous note, and short lines the user wrote. Decide for each whether the next agent needs it.

Keep an identifier unless the line or the note shows its work finished, cancelled or replaced by something newer, or it is only a reference (news, docs, an example, error text, code). Work started and never shown finished stays open however long ago it was mentioned: a worktree or branch not merged, a pane or job still running, a build or review waited on, a port or host in use, a rule.
Keep a user line when it is a standing rule or preference (how to work, what to always or never do, a requirement every result must meet) that the note's Constraints do not already carry in any wording; a task elsewhere in the note that works toward it does not carry it, and following it once does not end it. Drop feature requests and bug reports (the note's tasks carry those), one-off instructions for a single step, requests already handled, questions, complaints, chat, and text the user quotes or relays from someone else.
The note carries an identifier only when it has it exactly as written: a run id without its URL, a file name without its path, ~ for a home folder or a short hash does not count.
Drop only with evidence that it finished, was cancelled or was replaced. Not being mentioned again is not evidence, and neither is an unclear state: then keep. Evidence names this identifier or its own work: another pane closing or another branch merging does not end it. When the latest line says it is still open, keep it.

Answer with one line per item, in the items' order, and nothing else:
<n>: keep — <for an identifier: one line for the note, what it is and its state, at most 25 words, the identifier verbatim in backticks; for a user line: nothing>
<n>: drop — <the evidence, at most 12 words: the handle that shows it ended (commit, build, version), or why it is only a reference>`

var (
	gapToolLine = lazyre.New(`^(call:|result:|error:|\[Tool:|\[Message sent-at)`)
	gapRole     = lazyre.New(`^(USER|ASSISTANT|SYSTEM|TOOL)(?: \(continued\))?:$`)
	gapBullet   = lazyre.New(`^[-*>][ \t]+`)
	gapVerdict  = lazyre.New(`(?i)^\[?([0-9]+)\]?[ \t]*[:.)]?[ \t]*(?:[^\n]*?[ \t][—:-]+[ \t]*)?(keep|drop)\b[ \t]*[—:-]*[ \t]*(.*)$`)
)

// gapCarriesValue is carriesValue: v is value, or value is a whole path
// segment run at its start or end.
func gapCarriesValue(v, value string) bool {
	return v == value || strings.HasPrefix(v, value+"/") || strings.HasSuffix(v, "/"+value)
}

// gapListedHas: whether a listed value carries v.
func gapListedHas(listed map[string]bool, v string) bool {
	for l := range listed {
		if gapCarriesValue(l, v) {
			return true
		}
	}
	return false
}

// gapLastLine is lastLineOf: the last line of text that mentions value,
// trimmed and cut as ExtractIdentifiers cuts it.
func gapLastLine(text, value string) string {
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if !strings.Contains(lines[i], value) {
			continue
		}
		rs := []rune(trimASCIISpaces(lines[i]))
		if len(rs) > maxIdentLine {
			return string(rs[:maxIdentLine-1]) + "…"
		}
		return string(rs)
	}
	return ""
}

// gapFactLine is factLine: the mention line when it has the identifier in a
// code span, else the identifier and its mention.
func gapFactLine(it GapItem) string {
	// A line of the previous summary's Active work keeps its words, not its
	// field label.
	bare := trimASCIISpaces(gapFieldLabel.ReplaceAllLiteralString(awBulletRE.ReplaceAllLiteralString(strings.TrimLeft(it.Line, " \t"), ""), ""))
	if strings.Contains(bare, "`"+it.Value+"`") {
		return bare
	}
	return "`" + it.Value + "` — " + it.Line
}

// GapBackstop is gapBackstop: the fact lines a failed gap call leaves in,
// the items ExtractHardFacts finds in either text, unjudged — not the
// previous summary's Hard facts, which FinalizeSummary puts back.
func GapBackstop(items []GapItem, transcript, previousSummary string) []string {
	prevActive := StripActiveWorkDone(previousSummary)
	found := append(ExtractHardFacts(prevActive), ExtractHardFacts(transcript)...)
	carriedOver := ""
	if p := parseActiveWork(previousSummary); p != nil {
		carriedOver = p.fields.v[awFacts]
	}
	var out []string
	for _, it := range items {
		if it.Kind != "id" || strings.Contains(carriedOver, it.Value) || IsFinishedFactLine(it.Line) {
			continue
		}
		for _, f := range found {
			if gapCarriesValue(it.Value, f.Value) {
				out = append(out, gapFactLine(it))
				break
			}
		}
	}
	return out
}

// GapCandidates is gapCandidates: what note leaves out, each once — the
// previous summary's identifiers (a merge), the transcript's, then the
// user's lines that are not questions (questionRe; the latest MaxGapRules).
func GapCandidates(transcript, note, previousSummary string) []GapItem {
	var ids []GapItem
	listed := map[string]bool{}
	openWork := ""
	if prev := parseActiveWork(previousSummary); prev != nil {
		for _, k := range []int{awInProgress, awNotDone, awPromises, awWaiting, awNext} {
			openWork += prev.fields.v[k] + "\n"
		}
	}
	// Skip previousSummary's Done field so already-completed handles retired in an
	// earlier round are not re-audited back into Hard facts (Discord: iamguantik).
	prevActive := StripActiveWorkDone(previousSummary)
	item := func(value, line string) GapItem {
		return GapItem{Kind: "id", Value: value, Line: line, Abbreviated: abbreviated(value, note), Open: strings.Contains(openWork, value)}
	}
	var all []Identifier
	if prevActive != "" {
		all = append(all, ExtractIdentifiers(prevActive, MaxIdentifiers)...)
	}
	all = append(all, ExtractIdentifiers(transcript, MaxIdentifiers)...)
	for _, i := range all {
		if gapToolLine.MatchString(i.Line) || strings.Contains(note, i.Value) || listed[i.Value] {
			continue
		}
		listed[i.Value] = true
		ids = append(ids, item(i.Value, i.Line))
	}
	for _, text := range []string{prevActive, transcript} {
		for _, f := range ExtractHardFacts(text) {
			// Part of an item already listed (a run id of its URL, a folder
			// of a path): that item carries it.
			if strings.Contains(note, f.Value) || gapListedHas(listed, f.Value) {
				continue
			}
			line := gapLastLine(text, f.Value)
			if gapToolLine.MatchString(line) {
				continue
			}
			listed[f.Value] = true
			ids = append(ids, item(f.Value, line))
		}
	}
	var rules []GapItem
	seen := map[string]bool{}
	role := ""
	inReminder := false
	for _, raw := range strings.Split(transcript, "\n") {
		if m := gapRole.FindStringSubmatch(raw); m != nil {
			role = m[1]
			inReminder = false
			continue
		}
		if role != "USER" {
			continue
		}
		if strings.Contains(raw, "<system-reminder>") {
			inReminder = true
		}
		if inReminder {
			if strings.Contains(raw, "</system-reminder>") {
				inReminder = false
			}
			continue
		}
		line := gapBullet.ReplaceAllString(trimASCIISpaces(raw), "")
		n := utf8.RuneCountInString(line)
		if n < minGapRule || n > maxGapRule || line[0] == '[' || line[0] == '<' || gapToolLine.MatchString(line) || seen[line] || strings.Contains(note, line) {
			continue
		}
		if questionRe.MatchString(line) {
			continue
		}
		seen[line] = true
		rules = append(rules, GapItem{Kind: "rule", Value: line, Line: line})
	}
	if len(rules) > MaxGapRules {
		rules = rules[len(rules)-MaxGapRules:]
	}
	return append(ids, rules...)
}

// GapRequest is gapRequest: the gap call's prompt.
func GapRequest(note string, items []GapItem) string {
	list := make([]string, len(items))
	for n, it := range items {
		if it.Kind == "id" {
			list[n] = "[" + strconv.Itoa(n+1) + "] identifier `" + it.Value + "` — " + it.Line
		} else {
			list[n] = "[" + strconv.Itoa(n+1) + "] user line: " + it.Line
		}
	}
	return "<note>\n" + note + "\n</note>\n\n<items>\n" + strings.Join(list, "\n") + "\n</items>"
}

// Drop-reason checks (dropProven).
var (
	// gapOpenClaim is OPEN_CLAIM: a drop reason that calls the identifier's
	// work still open, which is not the evidence of an end GapSystem asks for.
	gapOpenClaim = lazyre.New(`(?i)\b(?:still|pending|waiting|blocked|in progress|not yet|not (?:merged|deployed|released|switched|verified|tested)|unverified|unchecked|queued)\b|仍|还在|还没|还未|还差|尚未|未完成|未核|未合|未上线|未发|待(?:验证|合并|发布|上线|确认|审)|等待|阻塞|排队`)
	gapNoLonger  = lazyre.New(`(?i)\bno longer\b|不再`)
	// gapFieldLabel is FIELD_LABEL: an Active work field label at the start
	// of a line.
	gapFieldLabel = lazyre.New(`^\*\*[^*\n]+\*\*[ \t]*:?[ \t]*`)
	// gapReplacedClaim is REPLACED_CLAIM: a newer value replaced it.
	gapReplacedClaim = lazyre.New(`(?i)\b(?:superseded|replaced|newer|obsolete)\b|取代|替代|替换|新版`)
	// gapEndClaim is END_CLAIM: a drop reason that says the work ended.
	gapEndClaim = lazyre.New(`(?i)\b(?:merged|completed?|done|finished|closed|shipped|released|landed|superseded|replaced|resolved|fixed)\b|合并|完成|关闭|发布|上线|取代|替代|修复|解决`)
	// gapItemEnded is ITEM_ENDED: an item's own line that says its work
	// ended, stricter than gapEndClaim ("npm 发布 x" names the release).
	gapItemEnded = lazyre.New(`(?i)\b(?:merged|completed|done|finished|closed|shipped|released|landed|resolved|fixed)\b|已(?:经)?(?:合并|合入|完成|关闭|发布|上线|修复|解决)|(?:合并|合入|完成|关闭|发布|上线|修复|解决)了|✅|✓`)
	gapDigits    = lazyre.New(`\d+`)
	// gapUnsureClaim is UNSURE_CLAIM: a drop reason that admits it does not know.
	gapUnsureClaim = lazyre.New(`(?i)\b(?:not mentioned|never mentioned|no (?:later |further |new )?(?:mention|evidence|update|news)|unknown|unclear|uncertain|not sure)\b|未提及|没(?:有)?(?:再)?提|未知|不清楚|不确定|不明`)
	// gapStanding, gapOneOff, gapRetracted are STANDING, ONE_OFF, RETRACTED:
	// a standing rule is dropped only as carried or withdrawn.
	gapStanding     = lazyre.New(`(?i)一定|必须|务必|不要|不许|不能|不准|禁止|每次|总是|永远|以后|一律|始终|都要|只能|要|别|\b(?:always|never|must|don't|do not|every time|from now on|only)\b`)
	gapOneOff       = lazyre.New(`(?i)一下|帮我|帮忙|麻烦|\b(?:please|can you|could you)\b`)
	gapRetracted    = lazyre.New(`(?i)retract|withdr[ae]w|revok|supersed|replac|cancel|overrid|reversed|changed (?:to|their mind)|撤回|取消|改[为成]|不再需要|作废|推翻`)
	gapCarriedClaim = lazyre.New(`(?i)constraint|carrie[sd]|already (?:in|listed|noted|recorded|covered|captured)|in (?:the )?note|已(?:在|有|收录|记录|列)|收录|约束`)
	gapReasonSplit  = lazyre.New("[ \t,;()（），。；：、\"'`]+")
	gapReasonTail   = lazyre.New(`[.:]+$`)
	gapConstraints  = lazyre.New(`^##[ \t]+Constraints\b`)
	gapSection      = lazyre.New(`^##[ \t]`)
	gapUnit         = lazyre.New(`[a-z0-9][a-z0-9._/-]+|\p{Han}`)
)

// gapUnits is units: lowercase ASCII words of two or more characters and Han
// characters.
func gapUnits(s string) map[string]bool {
	out := map[string]bool{}
	for _, u := range gapUnit.FindAllString(strings.ToLower(s), -1) {
		out[u] = true
	}
	return out
}

// gapCarried is carried: whether a line of the note's Constraints holds at
// least 60% of line's content units.
func gapCarried(line, note string) bool {
	want := gapUnits(line)
	if len(want) == 0 {
		return false
	}
	inside := false
	for _, raw := range strings.Split(note, "\n") {
		if gapConstraints.MatchString(raw) {
			inside = true
			continue
		}
		if gapSection.MatchString(raw) {
			inside = false
		}
		if !inside {
			continue
		}
		have := gapUnits(raw)
		hit := 0
		for u := range want {
			if have[u] {
				hit++
			}
		}
		if hit*5 >= len(want)*3 {
			return true
		}
	}
	return false
}

// gapOnOneLine is onOneLine: whether some line of text that holds a also
// holds b.
func gapOnOneLine(text, a, b string) bool {
	if a == "" {
		return false
	}
	for from := 0; ; {
		i := strings.Index(text[from:], a)
		if i < 0 {
			return false
		}
		i += from
		start := strings.LastIndex(text[:i], "\n") + 1
		end := strings.Index(text[i:], "\n")
		if end < 0 {
			end = len(text)
		} else {
			end += i
		}
		if strings.Contains(text[start:end], b) {
			return true
		}
		from = i + len(a)
	}
}

// gapShape is shapeOf: the identifier with its digit runs collapsed.
func gapShape(s string) string { return gapDigits.ReplaceAllString(strings.ToLower(s), "0") }

// gapDropProven is dropProven: every handle the reason cites is in the note
// or source and not all of them are older than the identifier's latest
// mention (source runs oldest first: the previous summary, then the
// conversation), it does not call an identifier's work still open
// (gapOpenClaim) or admit it does not know (gapUnsureClaim), an identifier
// whose latest line calls it still open is dropped only with a handle from
// that line or later, a user line it calls carried is in Constraints, and a
// standing rule is dropped only as carried or withdrawn.
func gapDropProven(it GapItem, reason, note, source string) bool {
	var cited []string
	for _, raw := range gapReasonSplit.Split(reason, -1) {
		token := gapReasonTail.ReplaceAllString(raw, "")
		if !looksLikeHandle(token) || token == it.Value {
			continue
		}
		if !strings.Contains(note, token) && !strings.Contains(source, token) {
			return false
		}
		cited = append(cited, token)
	}
	// Evidence the conversation had before the line of the item's latest
	// mention cannot show that it ended; evidence on that line or later, on
	// the item's own line, or only in the note counts.
	latestLine := 0
	if at := strings.LastIndex(source, it.Value); at >= 0 {
		latestLine = strings.LastIndex(source[:at], "\n") + 1
	}
	isFresh := func(t string) bool {
		return strings.Contains(it.Line, t) || !strings.Contains(source, t) || strings.LastIndex(source, t) >= latestLine
	}
	// Evidence is about this item: a newer value of the same shape, or a
	// handle named on one line with it (see TS).
	tied := func(t string) bool {
		return gapShape(t) == gapShape(it.Value) || strings.Contains(it.Line, t) || gapOnOneLine(note, it.Value, t) || gapOnOneLine(source, it.Value, t)
	}
	fresh, replaced := false, false
	for _, t := range cited {
		if isFresh(t) && tied(t) {
			fresh = true
		}
		if isFresh(t) {
			// shapeOf: a newer value of the same thing has the same shape.
			if gapShape(t) == gapShape(it.Value) {
				replaced = true
			}
		}
	}
	replaced = replaced && gapReplacedClaim.MatchString(reason)
	if gapUnsureClaim.MatchString(reason) {
		return false
	}
	if it.Kind == "id" {
		if len(cited) > 0 && !fresh {
			return false
		}
		// Open work the previous summary handed over leaves only with
		// evidence about it (see TS).
		latest := it.Line
		if strings.Contains(source, it.Value) {
			end := strings.Index(source[latestLine:], "\n")
			if end < 0 {
				latest = source[latestLine:]
			} else {
				latest = source[latestLine : latestLine+end]
			}
		}
		// Its own line or its latest mention says it ended.
		ended := false
		for _, l := range []string{it.Line, latest} {
			if gapItemEnded.MatchString(l) || gapNoLonger.MatchString(l) {
				ended = true
			}
		}
		if it.Open && !fresh && !ended {
			return false
		}
		// Latest mention still open: only a newer value of the same shape
		// that replaced it ends it (see TS).
		if gapOpenClaim.MatchString(latest) && !gapNoLonger.MatchString(latest) && !replaced {
			return false
		}
		// An end claim cites the handle that shows it, unless the item's
		// own line does.
		if len(cited) == 0 && gapEndClaim.MatchString(reason) && !ended {
			return false
		}
		return !gapOpenClaim.MatchString(reason) || gapNoLonger.MatchString(reason)
	}
	if gapCarriedClaim.MatchString(reason) {
		return gapCarried(it.Value, note)
	}
	return !gapStanding.MatchString(it.Value) || gapOneOff.MatchString(it.Value) || gapRetracted.MatchString(reason)
}

// GapVerdict is gapVerdict: the kept facts and rules of a gap answer; ok
// false when fewer than half the items were answered. A drop
// whose reason does not hold up (gapDropProven) counts as a keep.
func GapVerdict(items []GapItem, answer, note, source string) (facts, rules []string, ok bool) {
	type verdict struct {
		keep bool
		text string
	}
	verdicts := map[int]verdict{}
	for _, raw := range strings.Split(answer, "\n") {
		m := gapVerdict.FindStringSubmatch(trimASCIISpaces(raw))
		if m == nil {
			continue
		}
		n, err := strconv.Atoi(m[1])
		if err != nil || n < 1 || n > len(items) {
			continue
		}
		if strings.EqualFold(m[2], "keep") {
			verdicts[n-1] = verdict{true, trimASCIISpaces(m[3])}
		} else if _, has := verdicts[n-1]; !has {
			// A drop whose reason does not hold up counts as a keep.
			verdicts[n-1] = verdict{keep: !gapDropProven(items[n-1], trimASCIISpaces(m[3]), note, source)}
		}
	}
	if len(items) == 0 || len(verdicts)*2 < len(items) {
		return nil, nil, false
	}
	facts, rules = []string{}, []string{}
	for n, it := range items {
		v, has := verdicts[n]
		if has && !v.keep && !it.Abbreviated {
			continue
		}
		if it.Kind == "rule" {
			if RuleLike(it.Value) {
				rules = append(rules, `"`+it.Value+`"`)
			}
		} else if v.text != "" && strings.Contains(v.text, "`"+it.Value+"`") {
			facts = append(facts, v.text)
		} else {
			facts = append(facts, gapFactLine(it))
		}
	}
	return facts, rules, true
}
