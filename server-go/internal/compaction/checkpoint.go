package compaction

import (
	"math"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The shape of a compaction summary (a "context checkpoint",
// postmortem/357): electron/compaction-checkpoint.ts. FinalizeSummary keeps
// the fixed headings of SummarySections in order ("None" under an empty
// one) and puts back a line of the previous summary's Constraints, or of its
// Active work "Hard facts" field, whose verbatim values are gone from the new
// one, unless the new summary has a line with the same label there. Both
// ports run testdata/checkpoint_cases.json.

// SummarySections is SUMMARY_SECTIONS.
var SummarySections = []string{"Active work", "Constraints", "Decisions", "Context"}

// Hard ceilings on carried-over Constraints and Hard facts so repeated
// compactions in long-lived threads stay strictly bounded instead of growing
// until the summary exceeds the segment being compacted (Discord: iamguantik).
const (
	MaxConstraintsLines = 25
	MaxConstraintsChars = 3000
	MaxHardFactsLines   = 30
	MaxHardFactsChars   = 3600
	MaxCheckpointTokens = 4000
)

const (
	activeWorkSection  = 0
	constraintsSection = 1
	decisionsSection   = 2
	contextSection     = 3
	factsLabel         = "Hard facts (verbatim)"
)

type section struct {
	title string
	lines []string
}

func trimSpaces(s string) string { return strings.Trim(s, " \t\r") }

var (
	headingRe            = lazyre.New(`^##[ \t]+(.+)$`)
	numberingRe          = lazyre.New(`^[0-9]+[.)][ \t]*`)
	trailColon           = lazyre.New(`[:：][ \t]*$`)
	noneRe               = lazyre.New(`(?i)^([-*][ \t]+)?none\b`)
	bulletRe             = lazyre.New(`^[ \t]*[-*][ \t]+`)
	listBulletRe         = lazyre.New(`^[ \t]*(?:[-*]|[0-9]+\.)[ \t]+`)
	fieldRe              = lazyre.New(`^ ?[-*][ \t]+\*\*(.+?)\*\*[ \t]*:?[ \t]*(.*)$`)
	factsFieldRe         = lazyre.New(`(?i)fact|事实`)
	doneFieldRe          = lazyre.New(`(?i)^(?:done|completed|已完成)`)
	subHeadRe            = lazyre.New(`^#{1,3}[ \t]`)
	subSectionRe         = lazyre.New(`^###[ \t]`)
	hexHashRe            = lazyre.New(`(?i)^[0-9a-f]{7,40}$`)
	codeSpanRe           = lazyre.New("`[^`\n]+`")
	pathOrURLRe          = lazyre.New("https?://[^ \t\r\n\f\v`'\"<>\\])）」,，。；;]+|(?:~|/[A-Za-z0-9._@-]+)/[A-Za-z0-9._/+@-]+")
	openFactRe           = lazyre.New(`(?i)(?:^|[^A-Za-z0-9_/-])(?:still|pending|waiting|blocked|in progress|unmerged|not yet|not (?:merged|deployed|released|switched|verified|tested|done|finished|closed|resolved|fixed)|unverified|unchecked|queued|running|wip)(?:$|[^A-Za-z0-9_/-])|仍|还在|还没|还未|还差|尚未|未完成|未核|未合|未上线|未发|未关|待(?:验证|合并|发布|上线|确认|审|处理|修|做)|等待|阻塞|排队|进行中`)
	noLongerRe           = lazyre.New(`(?i)(?:^|[^A-Za-z0-9_/-])no longer(?:$|[^A-Za-z0-9_/-])|不再`)
	retiredFactRe        = lazyre.New(`(?i)(?:^|[^A-Za-z0-9_/-])(?:merged|shipped|released|landed|closed|completed?|finished|resolved|retired|superseded|replaced|obsolete|removed|deleted|archived|deprecated|abandoned|cancelled|canceled|done|pushed to main|cherry-picked)(?:$|[^A-Za-z0-9_/-])|已(?:经)?(?:合并|合入|完成|关闭|发布|上线|删除|移除|清理|归档|废弃|淘汰|取代|替代|替换|取消|推[送]?到?[ \t]*main|解决)|(?:合并|合入|完成|关闭|发布|上线|删除|移除|清理|废弃)了|已合|已关|已删|已废|已过[期时]|过期|作废|✅|✓`)
	transcriptToolLineRe = lazyre.New(`^(?:call:|result:|error:|\[Tool:|\[Message sent-at)`)
	prRefRe              = lazyre.New(`^#[0-9]{2,}$`)
	prRefScanRe          = lazyre.New(`#[0-9]{2,}`)
	ruleDateTailRe       = lazyre.New(`(?i)[ \t]*[(（](?:date unknown|[0-9]{4}-[0-9]{2}-[0-9]{2}[^)）]*)[)）]`)
	ruleNormStripRe      = lazyre.New("[ \t\r\n\"'“”「」`.,;:!?，。；：！？、—–-]+")
	ruleUnitRe           = lazyre.New(`[a-z0-9][a-z0-9._/-]+|\p{Han}`)
	ruleNegationRe       = lazyre.New(`(?i)(?:^|[^A-Za-z0-9_/-])(?:never|not|no|don't|do not|avoid|stop|without|forbid|ban)(?:$|[^A-Za-z0-9_/-])|不要|不用|不必|无需|不许|不能|不准|禁止|不再|千万别|(?:^|[^特区分差告类识级个性])别(?:[^人的处]|$)|勿`)
	spacesRunRe          = lazyre.New(`[ \t]+`)
	factAtomCodeSpanRe   = lazyre.New("`([^`\n]+)`")
	factAtomASCIIWordRe  = lazyre.New(`[!-~]+`)
	factAtomWordLeadRe   = lazyre.New(`^[("'\[{<]+`)
	factAtomWordTrailRe  = lazyre.New(`[)"'\]}>,.;:!?]+$`)
	factAtomSignalRe     = lazyre.New(`[0-9/]`)
	tokenRes             = []*lazyre.Regexp{
		lazyre.New("`([^`\n]+)`"),
		lazyre.New(`"([^"\n]+)"`),
		lazyre.New(`“([^”\n]+)”`),
		lazyre.New(`「([^」\n]+)」`),
	}
	ruleStopwords = map[string]bool{
		"the": true, "and": true, "for": true, "with": true, "that": true, "this": true,
		"from": true, "into": true, "onto": true, "over": true, "under": true, "use": true,
		"are": true, "all": true, "any": true, "but": true, "can": true, "our": true,
		"you": true, "your": true, "its": true,
	}
)

func parseSections(text string) (preamble []string, sections []section) {
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if m := headingRe.FindStringSubmatch(line); m != nil {
			sections = append(sections, section{title: trimSpaces(m[1])})
			continue
		}
		if len(sections) > 0 {
			sections[len(sections)-1].lines = append(sections[len(sections)-1].lines, line)
		} else {
			preamble = append(preamble, line)
		}
	}
	return preamble, sections
}

func sectionIndex(title string) int {
	t := strings.ToLower(trimSpaces(trailColon.ReplaceAllString(numberingRe.ReplaceAllString(title, ""), "")))
	for i, s := range SummarySections {
		if strings.ToLower(s) == t {
			return i
		}
	}
	return -1
}

func trimBlankLines(lines []string) []string {
	a, b := 0, len(lines)
	for a < b && trimSpaces(lines[a]) == "" {
		a++
	}
	for b > a && trimSpaces(lines[b-1]) == "" {
		b--
	}
	return lines[a:b]
}

func isNone(lines []string) bool {
	return len(lines) == 1 && noneRe.MatchString(trimSpaces(lines[0]))
}

// HardTokens is hardTokens: a line's `code spans` and quoted text.
func HardTokens(line string) []string {
	var out []string
	for _, re := range tokenRes {
		for _, m := range re.FindAllStringSubmatch(line, -1) {
			if t := trimSpaces(m[1]); utf8.RuneCountInString(t) >= 2 {
				out = append(out, t)
			}
		}
	}
	return out
}

// FactAtoms is factAtoms: the identifiers in a fact line — its `code` spans,
// and its ASCII words of 4+ characters with a digit or a slash.
func FactAtoms(needle string) []string {
	var atoms []string
	for _, m := range factAtomCodeSpanRe.FindAllStringSubmatch(needle, -1) {
		atoms = append(atoms, m[1])
	}
	for _, w := range factAtomASCIIWordRe.FindAllString(factAtomCodeSpanRe.ReplaceAllLiteralString(needle, " "), -1) {
		w = factAtomWordTrailRe.ReplaceAllLiteralString(factAtomWordLeadRe.ReplaceAllLiteralString(w, ""), "")
		if len(w) >= 4 && factAtomSignalRe.MatchString(w) {
			atoms = append(atoms, w)
		}
	}
	return atoms
}

func isHexHash(s string) bool {
	if !hexHashRe.MatchString(s) {
		return false
	}
	hasDigit, hasHexAlpha := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			hasDigit = true
		} else if (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			hasHexAlpha = true
		}
	}
	return hasDigit && hasHexAlpha
}

func factProse(line string) string {
	return pathOrURLRe.ReplaceAllLiteralString(codeSpanRe.ReplaceAllLiteralString(line, " "), " ")
}

// IsOpenFactLine is isOpenFactLine: whether a line explicitly marks work as still open/in-progress.
func IsOpenFactLine(line string) bool {
	prose := factProse(line)
	return openFactRe.MatchString(prose) && !noLongerRe.MatchString(prose)
}

// IsFinishedFactLine is isFinishedFactLine: whether a line marks its item as finished, merged, closed, superseded or retired (and not still open).
func IsFinishedFactLine(line string) bool {
	prose := factProse(line)
	if openFactRe.MatchString(prose) && !noLongerRe.MatchString(prose) {
		return false
	}
	return retiredFactRe.MatchString(prose)
}

func isRetirableToken(token string) bool {
	return looksLikeHandle(token) || prRefRe.MatchString(token)
}

func isPRBoundaryByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_'
}

// RetirementTokens is retirementTokens: handle tokens (code spans, paths/ids, and #123 PR refs) eligible for retirement matching.
func RetirementTokens(line string) []string {
	body := trimSpaces(listBulletRe.ReplaceAllString(line, ""))
	if len(body) >= 2 && strings.HasPrefix(body, "`") && strings.HasSuffix(body, "`") {
		body = trimSpaces(body[1 : len(body)-1])
	}
	seen := map[string]bool{}
	var out []string
	for _, a := range FactAtoms(body) {
		if isRetirableToken(a) && !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	for _, loc := range prRefScanRe.FindAllStringIndex(body, -1) {
		if loc[0] > 0 && isPRBoundaryByte(body[loc[0]-1]) {
			continue
		}
		if loc[1] < len(body) && isPRBoundaryByte(body[loc[1]]) {
			continue
		}
		ref := body[loc[0]:loc[1]]
		if !seen[ref] {
			seen[ref] = true
			out = append(out, ref)
		}
	}
	return out
}

func transcriptNarrativeLines(transcript string) []string {
	var out []string
	skipTag := ""
	for _, raw := range strings.Split(transcript, "\n") {
		line := trimSpaces(raw)
		if skipTag == "persisted" {
			if strings.Contains(line, "</persisted-active-work>") {
				skipTag = ""
			}
			continue
		}
		if skipTag == "reminder" {
			if strings.Contains(line, "</system-reminder>") {
				skipTag = ""
			}
			continue
		}
		if strings.Contains(line, "<persisted-active-work>") {
			if !strings.Contains(line, "</persisted-active-work>") {
				skipTag = "persisted"
			}
			continue
		}
		if strings.Contains(line, "<system-reminder>") {
			if !strings.Contains(line, "</system-reminder>") {
				skipTag = "reminder"
			}
			continue
		}
		if line == "" || transcriptToolLineRe.MatchString(line) {
			continue
		}
		out = append(out, line)
	}
	return out
}

func isTokenBoundaryByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '/' || b == '-'
}

func containsToken(text, token string) bool {
	if token == "" {
		return false
	}
	for from := 0; from < len(text); {
		rel := strings.Index(text[from:], token)
		if rel < 0 {
			return false
		}
		at := from + rel
		end := at + len(token)
		beforeOK := at == 0 || !isTokenBoundaryByte(text[at-1])
		afterOK := end >= len(text) || !isTokenBoundaryByte(text[end])
		dotAlnum := end+1 < len(text) && text[end] == '.' && isAlnum(text[end+1])
		if beforeOK && afterOK && !dotAlnum {
			return true
		}
		from = at + 1
	}
	return false
}

// IsRetiredInDoneOrTranscript is isRetiredInDoneOrTranscript.
func IsRetiredInDoneOrTranscript(line string, doneLines []string, summary, transcript string) bool {
	rTokens := RetirementTokens(line)
	if len(rTokens) == 0 {
		return false
	}
	var missing []string
	for _, t := range rTokens {
		if !containsToken(summary, t) {
			missing = append(missing, t)
		}
	}
	if len(missing) == 0 {
		return false
	}
	var narrative []string
	if transcript != "" {
		narrative = transcriptNarrativeLines(transcript)
	}
	if len(doneLines) == 0 && len(narrative) == 0 {
		return false
	}
	retiredToken := func(token string) bool {
		for _, dl := range doneLines {
			if containsToken(dl, token) && !IsOpenFactLine(dl) {
				return true
			}
		}
		for i := len(narrative) - 1; i >= 0; i-- {
			if containsToken(narrative[i], token) {
				return IsFinishedFactLine(narrative[i])
			}
		}
		return false
	}
	retiredSet := map[string]bool{}
	hasRetiredPrimary := false
	for _, t := range missing {
		if retiredToken(t) {
			retiredSet[t] = true
			if !isHexHash(t) {
				hasRetiredPrimary = true
			}
		}
	}
	if len(retiredSet) == 0 {
		return false
	}
	for _, t := range missing {
		if !retiredSet[t] && !(isHexHash(t) && hasRetiredPrimary) {
			return false
		}
	}
	return true
}

// labelCut is the bullet-less body of a line and the byte offsets of its
// first ":" or "：" (colon < 0: none).
func labelCut(line string) (body string, colon, after int) {
	body = bulletRe.ReplaceAllString(line, "")
	colon = strings.IndexAny(body, ":：")
	if colon < 0 {
		return body, -1, -1
	}
	_, size := utf8.DecodeRuneInString(body[colon:])
	return body, colon, colon + size
}

func labelOf(line string) string {
	body, colon, _ := labelCut(line)
	if colon <= 0 {
		return ""
	}
	prefix := body[:colon]
	if strings.ContainsAny(prefix, "`\"“「") || utf8.RuneCountInString(prefix) > 60 {
		return ""
	}
	return strings.ToLower(trimSpaces(strings.ReplaceAll(prefix, "*", "")))
}

// factTokens is a fact line's values: its hard tokens, or else the text
// after its label.
func factTokens(line string) []string {
	tokens := HardTokens(line)
	if len(tokens) > 0 || labelOf(line) == "" {
		return tokens
	}
	body, _, after := labelCut(line)
	if value := trimSpaces(body[after:]); utf8.RuneCountInString(value) >= 2 {
		return []string{value}
	}
	return nil
}

// namedField finds a named field inside an Active work body (at < 0: none).
func namedField(body []string, match *lazyre.Regexp) (at, end int) {
	at = -1
	for i, line := range body {
		if m := fieldRe.FindStringSubmatch(line); m != nil && match.MatchString(trimSpaces(strings.TrimSuffix(m[1], ":"))) {
			at = i
			break
		}
	}
	if at < 0 {
		return -1, -1
	}
	end = at + 1
	for end < len(body) && !fieldRe.MatchString(body[end]) && !subHeadRe.MatchString(body[end]) {
		end++
	}
	for end > at+1 && trimSpaces(body[end-1]) == "" {
		end--
	}
	return at, end
}

// factsField is where the Hard facts field of an Active work body is: its
// field line and the end of its sub-lines (at < 0: none).
func factsField(body []string) (at, end int) {
	return namedField(body, factsFieldRe)
}

func activeOpenWorkText(body []string) string {
	var out []string
	skip := false
	for _, line := range body {
		if m := fieldRe.FindStringSubmatch(line); m != nil {
			label := trimSpaces(strings.TrimSuffix(m[1], ":"))
			skip = factsFieldRe.MatchString(label) || doneFieldRe.MatchString(label)
		}
		if !skip {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func doneFieldLines(body []string) []string {
	at, end := namedField(body, doneFieldRe)
	if at < 0 {
		return nil
	}
	var out []string
	if inline := trimSpaces(fieldRe.FindStringSubmatch(body[at])[2]); inline != "" && !noneRe.MatchString(inline) {
		out = append(out, inline)
	}
	for _, line := range body[at+1 : end] {
		if t := trimSpaces(line); t != "" && !noneRe.MatchString(t) {
			out = append(out, t)
		}
	}
	return out
}

// StripActiveWorkDone is stripActiveWorkDone: text with any Active work -> Done field removed.
func StripActiveWorkDone(text string) string {
	if text == "" {
		return text
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	inActive := false
	inDone := false
	for _, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")
		if m := headingRe.FindStringSubmatch(line); m != nil {
			inActive = sectionIndex(trimSpaces(m[1])) == activeWorkSection
			inDone = false
			out = append(out, raw)
			continue
		}
		if inActive {
			if m := fieldRe.FindStringSubmatch(line); m != nil {
				label := trimSpaces(strings.TrimSuffix(m[1], ":"))
				inDone = doneFieldRe.MatchString(label)
				if inDone {
					continue
				}
			} else if subHeadRe.MatchString(line) {
				inDone = false
			}
			if inDone {
				continue
			}
		}
		out = append(out, raw)
	}
	return strings.Join(out, "\n")
}

// factLines is the fact lines of an Active work body: the field's inline
// value when it is one, and its bullets.
func factLines(body []string) []string {
	at, end := factsField(body)
	if at < 0 {
		return nil
	}
	var out []string
	if inline := trimSpaces(fieldRe.FindStringSubmatch(body[at])[2]); inline != "" && !noneRe.MatchString(inline) {
		out = append(out, "- "+inline)
	}
	for _, line := range body[at+1 : end] {
		if bulletRe.MatchString(line) {
			out = append(out, line)
		}
	}
	return out
}

// dropped is the lines of prev missing from summary and not updated under
// the same label in current.
// singleLabels is singleLabels: the labels on exactly one line of lines. A
// label on several names a list, and a new line under it is not an update.
func singleLabels(lines []string) map[string]bool {
	count := map[string]int{}
	seen := map[string]bool{}
	for _, line := range lines {
		line = trimSpaces(line)
		if seen[line] {
			continue
		}
		seen[line] = true
		if lb := labelOf(line); lb != "" {
			count[lb]++
		}
	}
	out := map[string]bool{}
	for lb, n := range count {
		if n == 1 {
			out[lb] = true
		}
	}
	return out
}

// updatesValues is updatesValues (TS): each value of old that now lacks has
// a newer one of its shape (or another git commit hash) in now.
func updatesValues(old, now []string) bool {
	has := func(list []string, v string) bool {
		for _, x := range list {
			if x == v {
				return true
			}
		}
		return false
	}
	for _, v := range old {
		if has(now, v) {
			continue
		}
		ok := false
		for _, n := range now {
			if !has(old, n) && (gapShape(n) == gapShape(v) || (isHexHash(n) && isHexHash(v))) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

type droppedOpts struct {
	skipFinished bool
	doneLines    []string
	liveSummary  string
	hasLive      bool
	transcript   string
	isRule       bool
}

// dropped is dropped (TS): lines of prev missing from summary, not finished/retired,
// not near-duplicates, and not updated under the same label in current.
func dropped(prev, current []string, summary string, tokensOf func(string) []string, opts droppedOpts) []string {
	was, now := singleLabels(prev), singleLabels(current)
	nowByLabel := map[string][]string{}
	for _, line := range current {
		if lb := labelOf(line); lb != "" {
			nowByLabel[lb] = append(nowByLabel[lb], line)
		}
	}
	prevTokensByLabel := map[string]map[string]bool{}
	for _, line := range prev {
		lb := labelOf(line)
		if lb == "" {
			continue
		}
		set := prevTokensByLabel[lb]
		if set == nil {
			set = map[string]bool{}
			prevTokensByLabel[lb] = set
		}
		for _, t := range HardTokens(line) {
			set[t] = true
		}
	}
	consolidatedByLabel := map[string][]string{}
	if !opts.isRule {
		for lb, lines := range nowByLabel {
			if was[lb] {
				continue
			}
			priorSet := prevTokensByLabel[lb]
			if priorSet == nil {
				continue
			}
			var brandNew []string
			valid := true
			for _, curLine := range lines {
				curHard := HardTokens(curLine)
				hasNew := false
				for _, n := range curHard {
					if !priorSet[n] {
						hasNew = true
						break
					}
				}
				if hasNew {
					if brandNew != nil {
						valid = false
						break
					}
					brandNew = curHard
				} else if !IsOpenFactLine(curLine) {
					valid = false
					break
				}
			}
			if valid && brandNew != nil {
				consolidatedByLabel[lb] = brandNew
			}
		}
	}
	var out []string
	for _, line := range prev {
		tokens := tokensOf(line)
		if len(tokens) == 0 {
			continue
		}
		present := true
		for _, t := range tokens {
			if !strings.Contains(summary, t) {
				present = false
				break
			}
		}
		if present {
			continue
		}
		if opts.skipFinished {
			if IsFinishedFactLine(line) {
				continue
			}
			live := summary
			if opts.hasLive {
				live = opts.liveSummary
			}
			if IsRetiredInDoneOrTranscript(line, opts.doneLines, live, opts.transcript) {
				continue
			}
		}
		if opts.isRule && RuleCoveredByAny(line, current) {
			continue
		}
		if !opts.isRule && FactCoveredByAny(line, current) {
			continue
		}
		lb := labelOf(line)
		if lb != "" {
			hard := HardTokens(line)
			if was[lb] && now[lb] {
				nowHard := HardTokens(nowByLabel[lb][0])
				if len(hard) == 0 || updatesValues(hard, nowHard) {
					continue
				}
			} else if !opts.isRule && !IsOpenFactLine(line) && len(hard) > 0 {
				if consolidated, ok := consolidatedByLabel[lb]; ok && updatesValues(hard, consolidated) {
					continue
				}
			}
		}
		out = append(out, line)
	}
	return out
}

func normalizeRuleText(line string) string {
	s := trimSpaces(bulletRe.ReplaceAllString(line, ""))
	s = ruleDateTailRe.ReplaceAllLiteralString(s, "")
	s = ruleNormStripRe.ReplaceAllLiteralString(s, "")
	return strings.ToLower(s)
}

func ruleUnits(line string) map[string]bool {
	cleaned := strings.ToLower(ruleDateTailRe.ReplaceAllLiteralString(trimSpaces(bulletRe.ReplaceAllString(line, "")), ""))
	out := map[string]bool{}
	for _, u := range ruleUnitRe.FindAllString(cleaned, -1) {
		out[u] = true
	}
	return out
}

func backtickSpans(line string) []string {
	var out []string
	for _, m := range factAtomCodeSpanRe.FindAllStringSubmatch(line, -1) {
		if t := trimSpaces(m[1]); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func quoteKeyOf(line string) string {
	m := quoteBulletRe.FindStringSubmatch(line)
	if m == nil {
		return ""
	}
	return trimSpaces(m[1] + m[2] + m[3])
}

// RuleCoveredByAny is ruleCoveredByAny: whether candidate duplicates or is substantially covered by an existing Constraints line.
func RuleCoveredByAny(candidate string, existing []string) bool {
	candTrim := trimSpaces(candidate)
	candNorm := normalizeRuleText(candidate)
	candQuote := quoteKeyOf(candidate)
	candUnits := ruleUnits(candidate)
	candSpans := backtickSpans(candidate)
	candNeg := ruleNegationRe.MatchString(candidate)
	for _, raw := range existing {
		if !bulletRe.MatchString(raw) {
			continue
		}
		if trimSpaces(raw) == candTrim {
			return true
		}
		if candNorm != "" && candNorm == normalizeRuleText(raw) {
			return true
		}
		if candQuote != "" && candQuote == quoteKeyOf(raw) {
			return true
		}
		if len(candUnits) < 4 {
			continue
		}
		if candNeg != ruleNegationRe.MatchString(raw) {
			continue
		}
		spansOK := true
		for _, s := range candSpans {
			if !strings.Contains(raw, s) {
				spansOK = false
				break
			}
		}
		if !spansOK {
			continue
		}
		have := ruleUnits(raw)
		hit := 0
		asciiMissing := false
		for u := range candUnits {
			if have[u] {
				hit++
			} else if len(u) > 0 && ((u[0] >= 'a' && u[0] <= 'z') || (u[0] >= '0' && u[0] <= '9')) && !ruleStopwords[u] {
				asciiMissing = true
				break
			}
		}
		if !asciiMissing && hit*5 >= len(candUnits)*4 {
			return true
		}
	}
	return false
}

func normalizeFactText(line string) string {
	body := trimSpaces(listBulletRe.ReplaceAllString(line, ""))
	if len(body) >= 2 && strings.HasPrefix(body, "`") && strings.HasSuffix(body, "`") {
		body = trimSpaces(body[1 : len(body)-1])
	}
	body = strings.ReplaceAll(body, "`", "")
	body = strings.ReplaceAll(body, "：", ":")
	body = spacesRunRe.ReplaceAllLiteralString(body, " ")
	return strings.ToLower(body)
}

func dedupeAtoms(line string) []string {
	body := trimSpaces(listBulletRe.ReplaceAllString(line, ""))
	if len(body) >= 2 && strings.HasPrefix(body, "`") && strings.HasSuffix(body, "`") {
		body = trimSpaces(body[1 : len(body)-1])
	}
	var out []string
	for _, a := range FactAtoms(body) {
		if utf8.RuneCountInString(a) >= 2 {
			out = append(out, a)
		}
	}
	return out
}

func isAtomBoundaryByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func containsAtom(text, atom string) bool {
	if atom == "" {
		return false
	}
	for from := 0; from < len(text); {
		rel := strings.Index(text[from:], atom)
		if rel < 0 {
			return false
		}
		at := from + rel
		end := at + len(atom)
		beforeOK := at == 0 || !isAtomBoundaryByte(text[at-1])
		afterOK := end >= len(text) || !isAtomBoundaryByte(text[end])
		dotAlnum := end+1 < len(text) && text[end] == '.' && isAlnum(text[end+1])
		if beforeOK && afterOK && !dotAlnum {
			return true
		}
		from = at + 1
	}
	return false
}

// FactCoveredByAny is factCoveredByAny.
func FactCoveredByAny(candidate string, existing []string) bool {
	candBody := trimSpaces(listBulletRe.ReplaceAllString(candidate, ""))
	candNorm := normalizeFactText(candidate)
	atoms := dedupeAtoms(candidate)
	var b strings.Builder
	for _, raw := range existing {
		body := trimSpaces(listBulletRe.ReplaceAllString(raw, ""))
		if body == candBody {
			return true
		}
		if candNorm != "" && candNorm == normalizeFactText(raw) {
			return true
		}
		b.WriteString(body)
		b.WriteByte('\n')
	}
	if len(atoms) == 0 {
		return false
	}
	joined := b.String()
	for _, a := range atoms {
		if !containsAtom(joined, a) {
			return false
		}
	}
	return true
}

// IsPinnedFact is isPinnedFact.
func IsPinnedFact(line, openWorkText string) bool {
	if IsOpenFactLine(line) {
		return true
	}
	if openWorkText == "" {
		return false
	}
	for _, a := range dedupeAtoms(line) {
		if containsAtom(openWorkText, a) {
			return true
		}
	}
	return false
}

// LineBudgetLen is lineBudgetLen.
func LineBudgetLen(line string) int {
	return utf8.RuneCountInString(trimSpaces(line))
}

func trimByPriority(lines []string, tiers []int, maxLines, maxChars int) []string {
	totalChars := 0
	for _, l := range lines {
		totalChars += LineBudgetLen(l)
	}
	if len(lines) <= maxLines && totalChars <= maxChars {
		return lines
	}
	drop := map[int]bool{}
	keptCount := len(lines)
	for _, tier := range []int{0, 1, 2} {
		for i := 0; i < len(lines) && (keptCount > maxLines || totalChars > maxChars); i++ {
			if tiers[i] != tier || drop[i] || keptCount <= 1 {
				continue
			}
			drop[i] = true
			keptCount--
			totalChars -= LineBudgetLen(lines[i])
		}
	}
	out := make([]string, 0, keptCount)
	for i, l := range lines {
		if !drop[i] {
			out = append(out, l)
		}
	}
	return out
}

func boundConstraintsBody(body []string) []string {
	if isNone(body) || len(body) == 0 {
		return body
	}
	type nonBullet struct {
		at   int
		line string
	}
	var keptBullets []string
	var nonBullets []nonBullet
	for _, line := range body {
		if !bulletRe.MatchString(line) {
			nonBullets = append(nonBullets, nonBullet{at: len(keptBullets), line: line})
			continue
		}
		if RuleCoveredByAny(line, keptBullets) {
			continue
		}
		keptBullets = append(keptBullets, line)
	}
	tiers := make([]int, len(keptBullets))
	for i, l := range keptBullets {
		if RuleLike(l) {
			tiers[i] = 1
		}
	}
	bounded := trimByPriority(keptBullets, tiers, MaxConstraintsLines, MaxConstraintsChars)
	if len(bounded) == len(keptBullets) && len(nonBullets) == 0 && len(keptBullets) == len(body) {
		return body
	}
	if len(nonBullets) == 0 {
		return bounded
	}
	var out []string
	bi := 0
	for _, nb := range nonBullets {
		for bi < len(bounded) && bi < nb.at {
			out = append(out, bounded[bi])
			bi++
		}
		out = append(out, nb.line)
	}
	for bi < len(bounded) {
		out = append(out, bounded[bi])
		bi++
	}
	return trimBlankLines(out)
}

// BoundFactLines is boundFactLines.
func BoundFactLines(lines []string, openWorkText string, maxLines, maxChars int) []string {
	var deduped []string
	for _, line := range lines {
		if FactCoveredByAny(line, deduped) {
			continue
		}
		deduped = append(deduped, line)
	}
	tiers := make([]int, len(deduped))
	for i, l := range deduped {
		switch {
		case IsFinishedFactLine(l):
			tiers[i] = 0
		case IsPinnedFact(l, openWorkText):
			tiers[i] = 2
		default:
			tiers[i] = 1
		}
	}
	return trimByPriority(deduped, tiers, maxLines, maxChars)
}

func rewriteFactsField(body, keptFacts []string) []string {
	at, end := factsField(body)
	if at < 0 {
		return body
	}
	m := fieldRe.FindStringSubmatch(body[at])
	label := strings.TrimSuffix(m[1], ":")
	var next []string
	next = append(next, body[:at]...)
	if len(keptFacts) == 0 {
		next = append(next, "- **"+label+":** None")
		next = append(next, body[end:]...)
		return next
	}
	next = append(next, "- **"+label+":**")
	for _, line := range keptFacts {
		if bulletRe.MatchString(line) {
			if indentOf(line) >= 2 {
				next = append(next, line)
			} else {
				next = append(next, "  "+trimSpaces(line))
			}
		} else {
			next = append(next, "  - "+trimSpaces(line))
		}
	}
	next = append(next, body[end:]...)
	return next
}

func boundActiveWorkFacts(body []string) []string {
	if isNone(body) || len(body) == 0 {
		return body
	}
	current := factLines(body)
	if len(current) == 0 {
		return body
	}
	openWorkText := activeOpenWorkText(body)
	bounded := BoundFactLines(current, openWorkText, MaxHardFactsLines, MaxHardFactsChars)
	same := len(bounded) == len(current)
	if same {
		for i := range bounded {
			if bounded[i] != current[i] {
				same = false
				break
			}
		}
	}
	if same {
		return body
	}
	return rewriteFactsField(body, bounded)
}

// FitCandidatesToBudget is fitCandidatesToBudget.
func FitCandidatesToBudget(existingCount, existingChars int, candidates []string, tiers []int, maxLines, maxChars int) []string {
	chosen := map[int]bool{}
	count := existingCount
	chars := existingChars
	for _, tier := range []int{2, 1, 0} {
		for i, cand := range candidates {
			if tiers[i] != tier || chosen[i] {
				continue
			}
			l := LineBudgetLen(cand)
			if count+1 > maxLines || chars+l > maxChars {
				continue
			}
			chosen[i] = true
			count++
			chars += l
		}
	}
	var out []string
	for i, cand := range candidates {
		if chosen[i] {
			out = append(out, cand)
		}
	}
	return out
}

// addRules is addRules: lines ("- …") appended to Constraints, its "None"
// replaced; duplicates and lines exceeding the cap are skipped.
func addRules(bodies [][]string, lines []string) int {
	var existing []string
	if !isNone(bodies[constraintsSection]) {
		existing = append(existing, bodies[constraintsSection]...)
	}
	var unique []string
	for _, raw := range lines {
		line := strings.TrimRight(raw, " \t\r")
		if line == "" || RuleCoveredByAny(line, existing) || RuleCoveredByAny(line, unique) {
			continue
		}
		unique = append(unique, line)
	}
	if len(unique) == 0 {
		return 0
	}
	curCount, curChars := 0, 0
	for _, l := range existing {
		if bulletRe.MatchString(l) {
			curCount++
			curChars += LineBudgetLen(l)
		}
	}
	tiers := make([]int, len(unique))
	for i, l := range unique {
		if RuleLike(l) {
			tiers[i] = 1
		}
	}
	fitting := FitCandidatesToBudget(curCount, curChars, unique, tiers, MaxConstraintsLines, MaxConstraintsChars)
	if len(fitting) == 0 {
		return 0
	}
	if isNone(bodies[constraintsSection]) {
		bodies[constraintsSection] = nil
	}
	bodies[constraintsSection] = append(bodies[constraintsSection], fitting...)
	return len(fitting)
}

var (
	// ruleCue is RULE_CUE: words that make a user line a rule.
	ruleCue = lazyre.New(`(?i)一定|必须|务必|不要|不用|不必|无需|直接|不许|不能|不准|禁止|每次|每回|总是|永远|以后|今后|一律|始终|都要|都得|只能|只用|记得|记住|默认|千万|不再|忽略|统一|优先|时(?:用|要|先|别|不|都|只)|前先|后再|(?:^|[^需主重只想])要(?:[^是不么]|$)|(?:^|[^特区分差告类识级个性])别(?:[^人的处]|$)|\b(?:always|never|must|don't|do not|every time|from now on|make sure|remember|use|prefer|avoid|stop)\b`)
	// questionRe is QUESTION: a line that asks.
	questionRe = lazyre.New(`[?？]$|[吗呢][?？]`)
	// oneStepRe and lastingRe are ONE_STEP and LASTING.
	oneStepRe = lazyre.New(`(?i)一下|帮我|帮忙|麻烦|赶紧|\b(?:please|can you|could you)\b`)
	lastingRe = lazyre.New(`(?i)以后|今后|每次|每回|总是|永远|一律|始终|\b(?:always|never|every time|from now on)\b`)
)

// asksOnce is asksOnce: a question, or a one-step request without a word of
// lasting.
func asksOnce(text string) bool {
	return questionRe.MatchString(text) || (oneStepRe.MatchString(text) && !lastingRe.MatchString(text))
}

// RuleLike is ruleLike: whether a user line reads as a standing rule; the
// gap pass's kept user lines go into Constraints only then.
func RuleLike(line string) bool {
	text := trimSpaces(bulletRe.ReplaceAllString(line, ""))
	return ruleCue.MatchString(text) && !asksOnce(text)
}

// keepsRule is keepsRule: whether a previous Constraints line a merge dropped
// is put back — all but a question or a one-step request.
func keepsRule(line string) bool {
	return !asksOnce(trimSpaces(bulletRe.ReplaceAllString(line, "")))
}

// addFacts is addFacts: values appended under Active work's Hard facts
// field (made when missing); duplicates and lines exceeding the cap are skipped.
func addFacts(bodies [][]string, values []string) int {
	body := bodies[activeWorkSection]
	if isNone(body) {
		body = nil
	}
	existingFacts := factLines(body)
	openWorkText := activeOpenWorkText(body)
	existingBullets := map[string]bool{}
	for _, line := range existingFacts {
		existingBullets[trimSpaces(bulletRe.ReplaceAllString(line, ""))] = true
	}
	var unique []string
	var uniqueBullets []string
	for _, raw := range values {
		v := trimSpaces(raw)
		if v == "" {
			continue
		}
		asBullet := "- " + v
		if existingBullets[v] || FactCoveredByAny(asBullet, existingFacts) || FactCoveredByAny(asBullet, uniqueBullets) {
			continue
		}
		unique = append(unique, v)
		uniqueBullets = append(uniqueBullets, asBullet)
	}
	if len(unique) == 0 {
		return 0
	}
	curChars := 0
	for _, l := range existingFacts {
		curChars += LineBudgetLen(l)
	}
	formatted := make([]string, len(unique))
	tiers := make([]int, len(unique))
	for i, v := range unique {
		formatted[i] = "  - " + v
		if IsPinnedFact(formatted[i], openWorkText) {
			tiers[i] = 2
		} else {
			tiers[i] = 1
		}
	}
	fitting := FitCandidatesToBudget(len(existingFacts), curChars, formatted, tiers, MaxHardFactsLines, MaxHardFactsChars)
	if len(fitting) == 0 {
		return 0
	}
	var next []string
	if at, end := factsField(body); at < 0 {
		next = append(append(append(next, body...), "- **"+factsLabel+":**"), fitting...)
	} else {
		m := fieldRe.FindStringSubmatch(body[at])
		next = append(next, body[:at]...)
		next = append(next, "- **"+strings.TrimSuffix(m[1], ":")+":**")
		if inline := trimSpaces(m[2]); inline != "" && !noneRe.MatchString(inline) {
			next = append(next, "  - "+inline)
		}
		next = append(next, body[at+1:end]...)
		next = append(next, fitting...)
		next = append(next, body[end:]...)
	}
	bodies[activeWorkSection] = next
	return len(fitting)
}

// IsCheckpoint is isCheckpoint: the summary has one of SummarySections'
// headings.
func IsCheckpoint(summary string) bool {
	_, sections := parseSections(summary)
	for _, s := range sections {
		if sectionIndex(s.title) >= 0 {
			return true
		}
	}
	return false
}

// FinalizeSummary is finalizeSummary: the summary in its fixed shape and
// how many Constraints / Hard facts lines of previous it put back.
func FinalizeSummary(summary, previous string) (string, int) {
	return FinalizeSummaryWith(summary, previous, nil, nil)
}

var (
	// wrappedRe is a bullet the model wrapped whole in backticks, its own
	// bullet inside: "- `- Port: `17883`" and a closing backtick.
	wrappedRe     = lazyre.New("^([ \t]*(?:[-*]|[0-9]+\\.)[ \t]+)`[-*][ \t]+(.*)$")
	backtickRunRe = lazyre.New("`{2,}")
)

// UnwrapBullets is unwrapBullets: each wrappedRe bullet of text unwrapped
// to "- Port: `17883`" — the outer backticks and the inner bullet go, a run
// of backticks (a span the wrapping doubled, at every compaction once more)
// becomes one, and a backtick left unpaired at the end goes.
func UnwrapBullets(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		m := wrappedRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		body := backtickRunRe.ReplaceAllString(m[2], "`")
		if strings.Count(body, "`")%2 == 1 && strings.HasSuffix(body, "`") {
			body = body[:len(body)-1]
		}
		lines[i] = m[1] + body
	}
	return strings.Join(lines, "\n")
}

// FinalizeSummaryWith is finalizeSummary with extra: the gap pass's kept
// facts (under Hard facts) and rules (under Constraints).
func FinalizeSummaryWith(summary, previous string, facts, rules []string) (string, int) {
	return FinalizeSummaryWithTranscript(summary, previous, "", facts, rules)
}

// FinalizeSummaryWithTranscript is finalizeSummary with optional extra gap-pass
// items and raw transcript text used to detect retired handles.
func FinalizeSummaryWithTranscript(summary, previous, transcript string, facts, rules []string) (string, int) {
	summary = UnwrapBullets(summary)
	previous = UnwrapBullets(previous)
	if !IsCheckpoint(summary) {
		return summary, 0
	}
	preamble, sections := parseSections(summary)

	bodies := make([][]string, len(SummarySections))
	var others []section
	for _, s := range sections {
		i := sectionIndex(s.title)
		if i < 0 {
			others = append(others, s)
			continue
		}
		lines := trimBlankLines(s.lines)
		if len(bodies[i]) > 0 && len(lines) > 0 {
			bodies[i] = append(bodies[i], "")
		}
		bodies[i] = append(bodies[i], lines...)
	}

	bodies[constraintsSection] = boundConstraintsBody(bodies[constraintsSection])
	bodies[activeWorkSection] = boundActiveWorkFacts(bodies[activeWorkSection])

	restored := 0
	if previous != "" {
		prev := make([][]string, len(SummarySections))
		_, ps := parseSections(previous)
		for _, s := range ps {
			if i := sectionIndex(s.title); i >= 0 {
				prev[i] = append(prev[i], s.lines...)
			}
		}

		var curParts []string
		curParts = append(curParts, preamble...)
		for _, b := range bodies {
			curParts = append(curParts, b...)
		}
		for _, o := range others {
			curParts = append(curParts, o.lines...)
		}
		currentText := strings.Join(curParts, "\n")

		var prevRules []string
		for _, line := range prev[constraintsSection] {
			if bulletRe.MatchString(line) && keepsRule(line) {
				prevRules = append(prevRules, line)
			}
		}
		lostRules := dropped(prevRules, bodies[constraintsSection], currentText, HardTokens, droppedOpts{isRule: true})
		restored += addRules(bodies, lostRules)

		currentFacts := factLines(bodies[activeWorkSection])
		liveSummary := activeOpenWorkText(bodies[activeWorkSection]) + "\n" + strings.Join(currentFacts, "\n")
		lostFacts := dropped(factLines(prev[activeWorkSection]), currentFacts, currentText, factTokens, droppedOpts{
			skipFinished: true,
			doneLines:    doneFieldLines(bodies[activeWorkSection]),
			liveSummary:  liveSummary,
			hasLive:      true,
			transcript:   transcript,
		})
		values := make([]string, len(lostFacts))
		for i, line := range lostFacts {
			values[i] = trimSpaces(bulletRe.ReplaceAllString(line, ""))
		}
		restored += addFacts(bodies, values)
	}
	if rules != nil || facts != nil {
		extra := make([]string, len(rules))
		for i, r := range rules {
			extra[i] = "- " + r
		}
		addRules(bodies, extra)
		addFacts(bodies, facts)
	}

	// A section of the model's own goes under Context as a "### " topic: the
	// note keeps its four headings.
	for _, s := range others {
		body := trimBlankLines(s.lines)
		if len(body) == 0 {
			continue
		}
		if isNone(bodies[contextSection]) {
			bodies[contextSection] = nil
		}
		if len(bodies[contextSection]) > 0 {
			bodies[contextSection] = append(bodies[contextSection], "")
		}
		bodies[contextSection] = append(append(bodies[contextSection], "### "+s.title), body...)
	}

	dedupeQuotes(bodies)

	var out []string
	if p := trimBlankLines(preamble); len(p) > 0 {
		out = append(out, strings.Join(p, "\n"))
	}
	for i, name := range SummarySections {
		body := bodies[i]
		if len(body) == 0 {
			body = []string{"None"}
		}
		out = append(out, "## "+name+"\n"+strings.Join(body, "\n"))
	}
	return strings.Join(out, "\n\n"), restored
}

var (
	// quoteBulletRe is a bullet that opens with a quote of the user.
	quoteBulletRe = lazyre.New(`^[ \t]*[-*][ \t]+(?:"([^"\n]+)"|“([^”\n]+)”|「([^」\n]+)」)`)
	fenceRe       = lazyre.New("^[ \t]*(?:```|~~~)")
)

func indentOf(line string) int { return len(line) - len(strings.TrimLeft(line, " \t")) }

// dedupeQuotes says each quote of the user once. A model may write one quote
// under Original request and again in Constraints (Flash, at a third
// compaction); one copy stays: the Constraints one when the quote reads as a
// rule (RuleLike), else the first outside Constraints, so a request is not
// filed as a rule. Hard facts lines, lines in a code fence and lines with
// sub-lines stay. The date after the quote does not count.
func dedupeQuotes(bodies [][]string) {
	type at struct {
		i, j int
		fact bool
	}
	seen := map[string][]at{}
	var keys []string
	for i, body := range bodies {
		fAt, fEnd := -1, -1
		if i == activeWorkSection {
			fAt, fEnd = factsField(body)
		}
		fenced := false
		for j, line := range body {
			if fenceRe.MatchString(line) {
				fenced = !fenced
			}
			if fenced {
				continue
			}
			m := quoteBulletRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			if j+1 < len(body) && trimSpaces(body[j+1]) != "" && indentOf(body[j+1]) > indentOf(line) {
				continue
			}
			key := trimSpaces(m[1] + m[2] + m[3])
			if _, ok := seen[key]; !ok {
				keys = append(keys, key)
			}
			seen[key] = append(seen[key], at{i, j, fAt >= 0 && j > fAt && j < fEnd})
		}
	}
	drop := map[[2]int]bool{}
	for _, key := range keys {
		ats := seen[key]
		if len(ats) < 2 {
			continue
		}
		keep := -1
		find := func(ok func(at) bool) {
			for k, a := range ats {
				if keep < 0 && ok(a) {
					keep = k
				}
			}
		}
		if RuleLike(key) {
			find(func(a at) bool { return a.i == constraintsSection })
		}
		find(func(a at) bool { return a.fact })
		find(func(a at) bool { return a.i != constraintsSection })
		find(func(at) bool { return true })
		for k, a := range ats {
			if k != keep && !a.fact {
				drop[[2]int{a.i, a.j}] = true
			}
		}
	}
	if len(drop) == 0 {
		return
	}
	for i, body := range bodies {
		var kept []string
		for j, line := range body {
			if !drop[[2]int{i, j}] {
				kept = append(kept, line)
			}
		}
		bodies[i] = trimBlankLines(kept)
	}
}

// splitContextBlocks splits Context lines into logical topic blocks (separated
// by `### ` headings or blank lines).
func splitContextBlocks(lines []string) [][]string {
	var blocks [][]string
	var cur []string
	flush := func() {
		clean := trimBlankLines(cur)
		if len(clean) > 0 {
			blocks = append(blocks, clean)
		}
		cur = nil
	}
	for _, line := range lines {
		if subSectionRe.MatchString(line) || trimSpaces(line) == "" {
			flush()
			if subSectionRe.MatchString(line) {
				cur = append(cur, line)
			}
		} else {
			cur = append(cur, line)
		}
	}
	flush()
	return blocks
}

// TrimCheckpointToBudget is trimCheckpointToBudget: progressively trims
// lower-priority and carried-over checkpoint sections (unknown/extra sections
// -> Context -> Decisions -> Done history -> oldest/non-pinned Hard facts ->
// oldest/non-standing Constraints) until fits(candidate) returns true.
func TrimCheckpointToBudget(summary string, fits func(candidate string) bool) string {
	if !IsCheckpoint(summary) || fits(summary) {
		return summary
	}
	rawPreamble, parsedSections := parseSections(summary)
	type slot struct {
		title string
		kind  int
		lines []string
	}
	slots := make([]slot, len(parsedSections))
	for i, s := range parsedSections {
		slots[i] = slot{
			title: s.title,
			kind:  sectionIndex(s.title),
			lines: trimBlankLines(s.lines),
		}
	}
	preamble := trimBlankLines(rawPreamble)
	candidate := func() string {
		var out []string
		if len(preamble) > 0 {
			out = append(out, strings.Join(preamble, "\n"))
		}
		for _, s := range slots {
			if s.kind < 0 {
				if len(s.lines) == 0 {
					continue
				}
				out = append(out, "## "+s.title+"\n"+strings.Join(s.lines, "\n"))
			} else {
				body := s.lines
				if len(body) == 0 {
					body = []string{"None"}
				}
				out = append(out, "## "+s.title+"\n"+strings.Join(body, "\n"))
			}
		}
		return strings.Join(out, "\n\n")
	}

	// 0. Trim non-standard sections (e.g. legacy "## Conversation Summary" after Active work).
	for si := range slots {
		if slots[si].kind >= 0 || len(slots[si].lines) == 0 {
			continue
		}
		orig := append([]string(nil), slots[si].lines...)
		for start := 1; start <= len(orig); start++ {
			slots[si].lines = trimBlankLines(orig[start:])
			if next := candidate(); fits(next) {
				return next
			}
		}
	}

	// 1. Drop oldest Context topic blocks (archive holds full history), then oldest lines of the last block.
	for si := range slots {
		if slots[si].kind != contextSection || isNone(slots[si].lines) || len(slots[si].lines) == 0 {
			continue
		}
		blocks := splitContextBlocks(slots[si].lines)
		for start := 1; start < len(blocks); start++ {
			var lines []string
			for idx, b := range blocks[start:] {
				if idx > 0 {
					lines = append(lines, "")
				}
				lines = append(lines, b...)
			}
			slots[si].lines = lines
			if next := candidate(); fits(next) {
				return next
			}
		}
		if len(blocks) > 0 {
			lastBlock := blocks[len(blocks)-1]
			if len(lastBlock) > 1 {
				hasHeading := subSectionRe.MatchString(lastBlock[0])
				var heading, items []string
				if hasHeading {
					heading = []string{lastBlock[0]}
					items = lastBlock[1:]
				} else {
					items = lastBlock
				}
				for start := 1; start < len(items); start++ {
					lines := make([]string, 0, len(heading)+len(items)-start)
					lines = append(lines, heading...)
					lines = append(lines, items[start:]...)
					slots[si].lines = lines
					if next := candidate(); fits(next) {
						return next
					}
				}
			}
		}
		if !isNone(slots[si].lines) {
			slots[si].lines = []string{"None"}
			if next := candidate(); fits(next) {
				return next
			}
		}
	}

	// 2. Drop oldest Decisions bullets.
	for si := range slots {
		if slots[si].kind != decisionsSection || isNone(slots[si].lines) || len(slots[si].lines) == 0 {
			continue
		}
		orig := append([]string(nil), slots[si].lines...)
		for start := 1; start <= len(orig); start++ {
			rest := trimBlankLines(orig[start:])
			if len(rest) > 0 {
				slots[si].lines = rest
			} else {
				slots[si].lines = []string{"None"}
			}
			if next := candidate(); fits(next) {
				return next
			}
		}
	}

	// 3. Trim older Done history inside Active work.
	for si := range slots {
		if slots[si].kind != activeWorkSection || isNone(slots[si].lines) || len(slots[si].lines) == 0 {
			continue
		}
		at, end := namedField(slots[si].lines, doneFieldRe)
		if at < 0 {
			continue
		}
		m := fieldRe.FindStringSubmatch(slots[si].lines[at])
		label := strings.TrimSuffix(m[1], ":")
		inline := trimSpaces(m[2])
		beforeDone := append([]string(nil), slots[si].lines[:at]...)
		afterDone := append([]string(nil), slots[si].lines[end:]...)
		var sub []string
		for _, l := range slots[si].lines[at+1 : end] {
			if trimSpaces(l) != "" {
				sub = append(sub, l)
			}
		}
		if len(sub) > 0 {
			for start := 1; start <= len(sub); start++ {
				rest := sub[start:]
				var nextLines []string
				nextLines = append(nextLines, beforeDone...)
				if len(rest) > 0 {
					nextLines = append(nextLines, "- **"+label+":**")
					nextLines = append(nextLines, rest...)
				} else {
					nextLines = append(nextLines, "- **"+label+":** None")
				}
				nextLines = append(nextLines, afterDone...)
				slots[si].lines = nextLines
				if next := candidate(); fits(next) {
					return next
				}
			}
		} else if inline != "" && !noneRe.MatchString(inline) {
			var nextLines []string
			nextLines = append(nextLines, beforeDone...)
			nextLines = append(nextLines, "- **"+label+":** None")
			nextLines = append(nextLines, afterDone...)
			slots[si].lines = nextLines
			if next := candidate(); fits(next) {
				return next
			}
		}
	}

	// 4. Trim Hard facts (finished -> unpinned oldest -> pinned oldest). Each byte saves 2x (summary + resumeHint).
	for si := range slots {
		if slots[si].kind != activeWorkSection || isNone(slots[si].lines) || len(slots[si].lines) == 0 {
			continue
		}
		facts := factLines(slots[si].lines)
		if len(facts) == 0 {
			continue
		}
		openWorkText := activeOpenWorkText(slots[si].lines)
		tiers := make([]int, len(facts))
		for i, l := range facts {
			switch {
			case IsFinishedFactLine(l):
				tiers[i] = 0
			case IsPinnedFact(l, openWorkText):
				tiers[i] = 2
			default:
				tiers[i] = 1
			}
		}
		var dropOrder []int
		for _, tier := range []int{0, 1, 2} {
			for i := range facts {
				if tiers[i] == tier {
					dropOrder = append(dropOrder, i)
				}
			}
		}
		droppedIdx := map[int]bool{}
		for _, idx := range dropOrder {
			droppedIdx[idx] = true
			var kept []string
			for i, l := range facts {
				if !droppedIdx[i] {
					kept = append(kept, l)
				}
			}
			slots[si].lines = rewriteFactsField(slots[si].lines, kept)
			if next := candidate(); fits(next) {
				return next
			}
		}
	}

	// 5. Trim Constraints (non-standing oldest -> standing oldest).
	for si := range slots {
		if slots[si].kind != constraintsSection || isNone(slots[si].lines) || len(slots[si].lines) == 0 {
			continue
		}
		orig := append([]string(nil), slots[si].lines...)
		tiers := make([]int, len(orig))
		for i, l := range orig {
			if bulletRe.MatchString(l) && RuleLike(l) {
				tiers[i] = 1
			}
		}
		var dropOrder []int
		for _, tier := range []int{0, 1} {
			for i := range orig {
				if tiers[i] == tier {
					dropOrder = append(dropOrder, i)
				}
			}
		}
		droppedIdx := map[int]bool{}
		for _, idx := range dropOrder {
			droppedIdx[idx] = true
			var filtered []string
			for i, l := range orig {
				if !droppedIdx[i] {
					filtered = append(filtered, l)
				}
			}
			kept := trimBlankLines(filtered)
			if len(kept) > 0 {
				slots[si].lines = kept
			} else {
				slots[si].lines = []string{"None"}
			}
			if next := candidate(); fits(next) {
				return next
			}
		}
	}

	return summary
}

// CheckpointTokenCap is checkpointTokenCap: bounded by MaxCheckpointTokens on
// large windows and by 25% of targetTokenLimit on smaller windows (floor 1,500).
func CheckpointTokenCap(targetTokenLimit float64) int {
	if !(targetTokenLimit > 0) {
		return MaxCheckpointTokens
	}
	quarter := int(math.Floor(targetTokenLimit * 0.25))
	if quarter < 1500 {
		quarter = 1500
	}
	if quarter > MaxCheckpointTokens {
		return MaxCheckpointTokens
	}
	return quarter
}

// TrimCheckpointForBudgetOpts configures TrimCheckpointForBudget.
type TrimCheckpointForBudgetOpts struct {
	BodyTokens         func(candidate string) int
	TotalTokens        func(candidate string) int
	OriginalTokenCount int
	TargetTokenLimit   float64
}

// TrimCheckpointForBudget is trimCheckpointForBudget: progressively trims a
// checkpoint summary body so it stays within CheckpointTokenCap and helps the
// compacted output shrink below OriginalTokenCount (and within TargetTokenLimit
// when achievable).
func TrimCheckpointForBudget(summary string, opts TrimCheckpointForBudgetOpts) string {
	bodyCap := CheckpointTokenCap(opts.TargetTokenLimit)
	target := 0.0
	if opts.TargetTokenLimit > 0 {
		target = opts.TargetTokenLimit
	}
	orig := opts.OriginalTokenCount

	curBody := opts.BodyTokens(summary)
	curTotal := opts.TotalTokens(summary)
	if curBody <= bodyCap && curTotal < orig && (target <= 0 || float64(curTotal) <= target) {
		return summary
	}

	okBody := func(c string) bool { return opts.BodyTokens(c) <= bodyCap }
	okShrink := func(c string) bool { return opts.TotalTokens(c) < orig }
	okTarget := func(c string) bool { return target <= 0 || float64(opts.TotalTokens(c)) <= target }

	if target > 0 {
		strict := TrimCheckpointToBudget(summary, func(c string) bool { return okBody(c) && okShrink(c) && okTarget(c) })
		if strict != summary {
			return strict
		}
	}
	if curBody > bodyCap || curTotal >= orig {
		shrunk := TrimCheckpointToBudget(summary, func(c string) bool { return okBody(c) && okShrink(c) })
		if shrunk != summary {
			return shrunk
		}
	}
	if curBody > bodyCap {
		return TrimCheckpointToBudget(summary, okBody)
	}
	return summary
}
