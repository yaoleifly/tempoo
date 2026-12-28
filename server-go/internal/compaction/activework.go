package compaction

// Active work: electron/active-work.ts, byte for byte. The part of a
// compaction summary that must never get lost: the "## Active work" block
// (request, done, in progress, not done, promises, waiting on, next action,
// hard facts) every summary starts with, completed by code from the
// persisted active-work.md, the previous summary, the todo list and the
// transcript; the resume hint the first generation after a compaction
// reads; and the per-thread files under ~/.config/alma/threads/<id>.
// testdata/active_work_vectors.json (written by electron/active-work.test.ts)
// pins Go to Node.
//
// Regexes are ASCII-only on both sides (no \s, no (?i), no \w beyond ASCII),
// so RE2 and V8 match the same spans; JS's "." is [^\n\r  ].

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// ActiveWorkHeading is ACTIVE_WORK_HEADING.
const ActiveWorkHeading = "## Active work"

const (
	awRequest = iota
	awDone
	awInProgress
	awNotDone
	awPromises
	awWaiting
	awNext
	awFacts
	awCount
)

var awLabels = [awCount]string{
	"Original request",
	"Done",
	"In progress",
	"Not done (priority order)",
	"Promised, not yet delivered",
	"Waiting on",
	"First next action",
	"Hard facts (verbatim)",
}

var awFallback = [awCount]string{
	"Not recorded by the summarizer: the latest user message (kept verbatim after this summary) is the current request.",
	"None recorded.",
	"None recorded.",
	"Not recorded by the summarizer: re-read the original request and the archive, and check what is still missing before acting.",
	"None recorded.",
	"None recorded.",
	"Re-read the original request, check what is already done, then continue with the first unfinished item. Do not start over.",
	"None recorded.",
}

// ActiveWorkTodo is ActiveWorkTodo: one todo, content and status.
type ActiveWorkTodo struct {
	Content string
	Status  string
}

// ActiveWorkSources is ActiveWorkSources ("" = null for Previous/Persisted).
type ActiveWorkSources struct {
	Previous  string
	Persisted string
	Formatted string
	Todos     []ActiveWorkTodo
}

type awFields struct {
	v   [awCount]string
	set [awCount]bool
}

type awParsed struct {
	fields        awFields
	before, after string
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func awKeyOfLabel(label string) int {
	l := asciiLower(label)
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(l, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("not done", "unfinished", "未完成", "pending", "todo"):
		return awNotDone
	case has("in progress", "进行中", "正在"):
		return awInProgress
	case has("promis", "承诺"):
		return awPromises
	case has("waiting", "等待", "在等"):
		return awWaiting
	case has("next", "下一步"):
		return awNext
	case has("fact", "事实"):
		return awFacts
	case has("request", "诉求", "intent"):
		return awRequest
	case strings.HasPrefix(l, "done") || has("completed", "已完成"):
		return awDone
	}
	return -1
}

var (
	awHeadingRE = lazyre.New(`^#{1,3}[ \t]*[Aa][Cc][Tt][Ii][Vv][Ee][ \t]+[Ww][Oo][Rr][Kk]`)
	awEndRE     = lazyre.New(`^#{1,2}[ \t]`)
	awNoneRE    = lazyre.New(`^[Nn][Oo][Nn][Ee]\b`)
	awFieldRE   = lazyre.New(`^ ?[-*][ \t]+\*\*([^\n\r\x{2028}\x{2029}]+?)\*\*[ \t]*:?[ \t]*([^\n\r\x{2028}\x{2029}]*)$`)
	awListRE    = lazyre.New(`^([-*]|[0-9]+\.)[ \t]`)
	awBulletRE  = lazyre.New(`^([-*]|[0-9]+\.)[ \t]+`)
)

func awIndent(line string) int {
	n := 0
	for n < len(line) && (line[n] == ' ' || line[n] == '\t') {
		n++
	}
	return n
}

func awFieldValue(first string, rest []string) string {
	min := -1
	for _, line := range rest {
		if jsTrim(line) == "" {
			continue
		}
		if n := awIndent(line); min < 0 || n < min {
			min = n
		}
	}
	lines := make([]string, 0, len(rest)+1)
	lines = append(lines, jsTrim(first))
	for _, line := range rest {
		if jsTrim(line) == "" {
			lines = append(lines, "")
			continue
		}
		cut := max(min, 0)
		if cut > len(line) {
			cut = len(line)
		}
		lines = append(lines, strings.TrimRight(line[cut:], " \t"))
	}
	return jsTrim(strings.Join(lines, "\n"))
}

func parseActiveWork(text string) *awParsed {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	start := -1
	for i, line := range lines {
		if awHeadingRE.MatchString(line) {
			start = i
			break
		}
	}
	if start < 0 {
		return nil
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if awEndRE.MatchString(lines[i]) {
			end = i
			break
		}
	}
	p := &awParsed{}
	key := -1
	first := ""
	var rest []string
	flush := func() {
		if key >= 0 && !p.fields.set[key] {
			if v := awFieldValue(first, rest); v != "" {
				p.fields.v[key], p.fields.set[key] = v, true
			}
		}
	}
	for i := start + 1; i < end; i++ {
		m := awFieldRE.FindStringSubmatch(lines[i])
		k := -1
		if m != nil {
			k = awKeyOfLabel(jsTrim(strings.TrimSuffix(m[1], ":")))
		}
		if m != nil && k >= 0 {
			flush()
			key, first, rest = k, m[2], nil
		} else if key >= 0 {
			rest = append(rest, lines[i])
		}
	}
	flush()
	p.before = jsTrim(strings.Join(lines[:start], "\n"))
	p.after = jsTrim(strings.Join(lines[end:], "\n"))
	return p
}

func awRenderField(label, value string) string {
	if !strings.Contains(value, "\n") && !awListRE.MatchString(value) {
		return "- **" + label + ":** " + value
	}
	lines := strings.Split(value, "\n")
	for i, line := range lines {
		if line != "" {
			lines[i] = "  " + line
		}
	}
	return "- **" + label + ":**\n" + strings.Join(lines, "\n")
}

func renderActiveWork(f *awFields) string {
	out := make([]string, 0, awCount+1)
	out = append(out, ActiveWorkHeading)
	for k := 0; k < awCount; k++ {
		v := awFallback[k]
		if f.set[k] {
			v = f.v[k]
		}
		out = append(out, awRenderField(awLabels[k], v))
	}
	return strings.Join(out, "\n")
}

// ---------------------------------------------------------------------------
// Hard facts
// ---------------------------------------------------------------------------

type awFactPattern struct {
	re    *lazyre.Regexp
	label string
}

var awFactPatterns = []awFactPattern{
	{lazyre.New(`(?:checkout|switch|worktree add[ -~]{0,200}?) -[bcBC] ([A-Za-z0-9][A-Za-z0-9._/-]{1,80})`), "branch"},
	{lazyre.New(`(?:Current branch|On branch|[Bb]ranch:)[ \t]+([A-Za-z0-9][A-Za-z0-9._/-]{1,80})`), "branch"},
	{lazyre.New(`((?:~|/Users/[A-Za-z0-9._-]+|/home/[A-Za-z0-9._-]+|/Volumes/[A-Za-z0-9._-]+)(?:/[A-Za-z0-9._+@-]+)*/(?:wt|worktrees|\.worktrees)/[A-Za-z0-9._+@-]+)`), "worktree"},
	{lazyre.New(`\b(w[0-9]+:p[0-9A-Za-z]+)\b`), "pane"},
	{lazyre.New(`\b[Pp]ane(?:[ _-]?[Ii][Dd])?[ \t]*[:=]?[ \t]*(%[0-9]+)`), "pane"},
	{lazyre.New(`\b(20[0-9]{2}(?:0[1-9]|1[0-2])(?:0[1-9]|[12][0-9]|3[01])(?:[01][0-9]|2[0-3])[0-5][0-9])\b`), "build"},
	{lazyre.New(`actions/runs/([0-9]{6,})`), "CI run"},
	{lazyre.New(`\b(?:[Rr]un[ _-]?[Ii][Dd]|CI run)[ \t]*[:=#]?[ \t]*([0-9]{6,})\b`), "CI run"},
	{lazyre.New(`(?:\b[Tt]ag|\b[Rr]elease[sd]?|\b[Vv]ersion|发版|版本)[ \t:=]*(v?[0-9]+\.[0-9]+\.[0-9]+)\b`), "version"},
	{lazyre.New(`\b(?:[Cc]ommit(?:ted)?|[Pp]ushed|[Mm]erged|[Cc]herry-picked)[ \t:]+([0-9a-f]{7,40})\b`), "commit"},
	{lazyre.New(`(?:^|\n)\[[A-Za-z0-9._/-]+ ([0-9a-f]{7,12})\] `), "commit"},
}

const maxExtractedFacts = 30

// HardFact is HardFact.
type HardFact struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// ExtractHardFacts is extractHardFacts: the facts of text, oldest first,
// each once (at its last mention), the latest 30. Byte offsets order the
// matches as JS's UTF-16 ones do.
func ExtractHardFacts(text string) []HardFact {
	type entry struct {
		fact        HardFact
		at, pattern int
	}
	seen := map[string]entry{}
	for pi, p := range awFactPatterns {
		for _, m := range p.re.FindAllStringSubmatchIndex(text, -1) {
			v := text[m[2]:m[3]]
			seen[p.label+" "+v] = entry{HardFact{p.label, v}, m[0], pi}
		}
	}
	list := make([]entry, 0, len(seen))
	for _, e := range seen {
		list = append(list, e)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].at != list[j].at {
			return list[i].at < list[j].at
		}
		return list[i].pattern < list[j].pattern
	})
	if len(list) > maxExtractedFacts {
		list = list[len(list)-maxExtractedFacts:]
	}
	out := make([]HardFact, len(list))
	for i, e := range list {
		out[i] = e.fact
	}
	return out
}

// awFactLine is a fact line of a block's "Hard facts" field without its bullet.
func awFactLine(line string) string {
	return jsTrim(awBulletRE.ReplaceAllLiteralString(jsTrim(line), ""))
}

// awFactNeedle is a fact line reduced to the text to look for.
func awFactNeedle(line string) string {
	s := awFactLine(line)
	if len(s) >= 2 && strings.HasPrefix(s, "`") && strings.HasSuffix(s, "`") {
		s = s[1 : len(s)-1]
	}
	return jsTrim(s)
}

// ---------------------------------------------------------------------------
// EnsureActiveWork
// ---------------------------------------------------------------------------

const maxRequestChars = 600

func clipChars(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

const sentAt = "[Message sent-at:"

// UserWords is userWords: what the user wrote in a message the model was sent.
// The turn's context (date, mood, memories, rules) stands in front of it and
// ends at the sent-at line.
func UserWords(text string) string {
	at := strings.Index("\n"+text, "\n"+sentAt)
	if at < 0 {
		return text
	}
	_, words, _ := strings.Cut(text[at:], "\n")
	return words
}

func latestUserText(formatted string) string {
	entries := strings.Split(formatted, "\n\n---\n\n")
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		if !strings.HasPrefix(entry, "USER:\n") {
			continue
		}
		var kept []string
		for _, line := range strings.Split(UserWords(entry[len("USER:\n"):]), "\n") {
			if !strings.HasPrefix(line, sentAt) {
				kept = append(kept, line)
			}
		}
		body := jsTrim(strings.Join(kept, "\n"))
		if body != "" && !strings.HasPrefix(body, "<system-reminder>") {
			return clipChars(body, maxRequestChars)
		}
	}
	return ""
}

// todoContent is todoContent: trailing blanks of each line and outer
// whitespace dropped.
func todoContent(content string) string {
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if jsTrim(line) == "" {
			lines[i] = ""
		} else {
			lines[i] = strings.TrimRight(line, " \t")
		}
	}
	return jsTrim(strings.Join(lines, "\n"))
}

var awSummaryHeadingRE = lazyre.New(`(?:^|\n)## Conversation Summary`)

// restAfterBlock is restAfterBlock: the text after the block, behind a
// heading the parser stops at.
func restAfterBlock(rest string) string {
	if rest == "" || awEndRE.MatchString(strings.SplitN(rest, "\n", 2)[0]) {
		return rest
	}
	heading := "## Conversation Summary"
	if awSummaryHeadingRE.MatchString(rest) {
		heading = "## Notes"
	}
	return heading + "\n\n" + rest
}

func todoLine(t ActiveWorkTodo) string { return "- [todo: " + t.Status + "] " + t.Content }

// EnsureActiveWork is ensureActiveWork: summary with a complete Active work
// block as its first section. Pure and a fixed point.
func EnsureActiveWork(summary string, src ActiveWorkSources) string {
	own := parseActiveWork(summary)
	persisted := parseActiveWork(src.Persisted)
	previous := parseActiveWork(src.Previous)
	var rest string
	if own != nil {
		var parts []string
		for _, s := range []string{own.before, own.after} {
			if s != "" {
				parts = append(parts, s)
			}
		}
		rest = jsTrim(strings.Join(parts, "\n\n"))
	} else {
		rest = jsTrim(summary)
	}

	var f awFields
	for k := 0; k < awCount; k++ {
		for _, p := range []*awParsed{own, persisted, previous} {
			if p != nil && p.fields.set[k] {
				f.v[k], f.set[k] = p.fields.v[k], true
				break
			}
		}
	}

	var todos, open []ActiveWorkTodo
	for _, t := range src.Todos {
		t.Content = todoContent(t.Content)
		if t.Content == "" {
			continue
		}
		todos = append(todos, t)
		if t.Status != "completed" {
			open = append(open, t)
		}
	}
	if !f.set[awRequest] {
		if latest := latestUserText(src.Formatted); latest != "" {
			f.v[awRequest] = "(auto-filled: the summarizer left this out) The latest user message:\n> " + strings.ReplaceAll(latest, "\n", "\n> ")
			f.set[awRequest] = true
		}
	}
	if !f.set[awNext] {
		var current *ActiveWorkTodo
		for i := range open {
			if open[i].Status == "in_progress" {
				current = &open[i]
				break
			}
		}
		if current == nil && len(open) > 0 {
			current = &open[0]
		}
		if current != nil {
			f.v[awNext], f.set[awNext] = "Continue the open todo: "+current.Content, true
		}
	}

	blank := func(k int) bool { return !f.set[k] || f.v[k] == awFallback[k] || awNoneRE.MatchString(f.v[k]) }
	blockText := func() string {
		vals := make([]string, awCount)
		for k := 0; k < awCount; k++ {
			if f.set[k] {
				vals[k] = f.v[k]
			}
		}
		return strings.Join(vals, "\n")
	}
	appendTo := func(k int, lines []string) {
		joined := strings.Join(lines, "\n")
		if blank(k) {
			f.v[k] = joined
		} else {
			f.v[k] = f.v[k] + "\n" + joined
		}
		f.set[k] = true
	}

	var missingOpen []string
	bt := blockText()
	for _, t := range open {
		if !strings.Contains(bt, t.Content) {
			missingOpen = append(missingOpen, todoLine(t))
		}
	}
	if len(missingOpen) > 0 {
		appendTo(awNotDone, missingOpen)
	}
	var missingDone []string
	bt = blockText()
	for _, t := range todos {
		if t.Status == "completed" && !strings.Contains(bt, t.Content) {
			missingDone = append(missingDone, todoLine(t))
		}
	}
	if len(missingDone) > 0 {
		appendTo(awDone, missingDone)
	}

	// Hard facts: the previous blocks' fact lines, then the transcript's. The
	// transcript's only when the summarizer wrote none. Finished/retired lines
	// are never resurrected, near-duplicates are skipped, and the field stays
	// bounded by MaxHardFactsLines / MaxHardFactsChars (Discord: iamguantik).
	var openParts []string
	for k := 0; k < awCount; k++ {
		if k == awDone || k == awFacts {
			continue
		}
		if f.set[k] {
			openParts = append(openParts, f.v[k])
		} else {
			openParts = append(openParts, "")
		}
	}
	openWorkText := strings.Join(openParts, "\n")
	var doneLines []string
	if f.set[awDone] && f.v[awDone] != awFallback[awDone] && !awNoneRE.MatchString(f.v[awDone]) {
		for _, raw := range strings.Split(f.v[awDone], "\n") {
			if t := jsTrim(raw); t != "" && !awNoneRE.MatchString(t) {
				doneLines = append(doneLines, t)
			}
		}
	}

	// When the summarizer omitted Hard facts and we inherited them from
	// persisted/previous, drop lines that are already finished or newly retired
	// (unless still referenced by open work).
	if (own == nil || !own.fields.set[awFacts]) && f.set[awFacts] && !blank(awFacts) {
		var filtered []string
		for _, l := range strings.Split(f.v[awFacts], "\n") {
			if jsTrim(l) == "" {
				continue
			}
			if !IsFinishedFactLine(l) && !IsRetiredInDoneOrTranscript(l, doneLines, openWorkText, src.Formatted) {
				filtered = append(filtered, l)
			}
		}
		if len(filtered) > 0 {
			f.v[awFacts] = strings.Join(filtered, "\n")
		} else {
			f.v[awFacts], f.set[awFacts] = "", false
		}
	}

	var existingFacts []string
	if !blank(awFacts) && f.set[awFacts] {
		var rawLines []string
		for _, l := range strings.Split(f.v[awFacts], "\n") {
			if jsTrim(l) != "" {
				rawLines = append(rawLines, l)
			}
		}
		bounded := BoundFactLines(rawLines, openWorkText, MaxHardFactsLines, MaxHardFactsChars)
		existingFacts = append(existingFacts, bounded...)
		changed := len(bounded) != len(rawLines)
		if !changed {
			for i := range bounded {
				if bounded[i] != rawLines[i] {
					changed = true
					break
				}
			}
		}
		if changed {
			f.v[awFacts] = strings.Join(bounded, "\n")
		}
	}

	type candidate struct{ needle, line string }
	var candidates []candidate
	for _, p := range []*awParsed{persisted, previous} {
		if p == nil || !p.fields.set[awFacts] {
			continue
		}
		for _, line := range strings.Split(p.fields.v[awFacts], "\n") {
			if n := awFactNeedle(line); n != "" && !awNoneRE.MatchString(n) {
				candidates = append(candidates, candidate{n, awFactLine(line)})
			}
		}
	}
	// A prior line was updated when a line of the summary's own facts under
	// the same label has an identifier it lacks (see active-work.ts).
	// Multi-line consolidation (2+ prior lines -> 1 new line with a brand-new
	// matching-shape identifier) supersedes non-open stale lines.
	var ownLines, priorLines []string
	if own != nil && own.fields.set[awFacts] {
		ownLines = strings.Split(own.fields.v[awFacts], "\n")
	}
	for _, c := range candidates {
		priorLines = append(priorLines, c.line)
	}
	single, priorSingle := singleLabels(ownLines), singleLabels(priorLines)
	ownByLabel := map[string][]string{}
	ownLinesByLabel := map[string][]string{}
	for _, line := range ownLines {
		l := labelOf(line)
		if l == "" {
			continue
		}
		if single[l] {
			ownByLabel[l] = FactAtoms(awFactNeedle(line))
		}
		ownLinesByLabel[l] = append(ownLinesByLabel[l], line)
	}
	priorAtomsByLabel := map[string]map[string]bool{}
	for _, c := range candidates {
		l := labelOf(c.line)
		if l == "" {
			continue
		}
		set := priorAtomsByLabel[l]
		if set == nil {
			set = map[string]bool{}
			priorAtomsByLabel[l] = set
		}
		for _, a := range FactAtoms(c.needle) {
			set[a] = true
		}
	}
	consolidatedByLabel := map[string][]string{}
	for l, lines := range ownLinesByLabel {
		if priorSingle[l] {
			continue
		}
		priorSet := priorAtomsByLabel[l]
		if priorSet == nil {
			continue
		}
		var brandNew []string
		valid := true
		for _, curLine := range lines {
			curAtoms := FactAtoms(awFactNeedle(curLine))
			hasNew := false
			for _, a := range curAtoms {
				if !priorSet[a] {
					hasNew = true
					break
				}
			}
			if hasNew {
				if brandNew != nil {
					valid = false
					break
				}
				brandNew = curAtoms
			} else if !IsOpenFactLine(curLine) {
				valid = false
				break
			}
		}
		if valid && brandNew != nil {
			consolidatedByLabel[l] = brandNew
		}
	}
	updated := func(line, needle string) bool {
		l := labelOf(line)
		if l == "" {
			return false
		}
		oldAtoms := FactAtoms(needle)
		if len(oldAtoms) == 0 {
			return false
		}
		if priorSingle[l] {
			ownAtoms, ok := ownByLabel[l]
			if !ok {
				return false
			}
			for _, a := range ownAtoms {
				if !strings.Contains(needle, a) {
					return updatesValues(oldAtoms, ownAtoms)
				}
			}
			return false
		}
		if IsOpenFactLine(line) {
			return false
		}
		consolidated, ok := consolidatedByLabel[l]
		return ok && updatesValues(oldAtoms, consolidated)
	}
	var extracted []HardFact
	if own == nil || !own.fields.set[awFacts] || own.fields.v[awFacts] == awFallback[awFacts] || awNoneRE.MatchString(own.fields.v[awFacts]) {
		extracted = append(ExtractHardFacts(StripActiveWorkDone(src.Previous)), ExtractHardFacts(src.Formatted)...)
	}
	bt = blockText()
	liveSummary := openWorkText + "\n" + strings.Join(existingFacts, "\n")
	var candidateLines []string
	seen := map[string]bool{}
	present := func(needle string) bool {
		if strings.Contains(bt, needle) || strings.Contains(rest, needle) {
			return true
		}
		for _, line := range candidateLines {
			if strings.Contains(line, needle) {
				return true
			}
		}
		return false
	}
	for _, c := range candidates {
		if seen[c.needle] {
			continue
		}
		seen[c.needle] = true
		if present(c.needle) {
			continue
		}
		if IsFinishedFactLine(c.line) {
			continue
		}
		if IsRetiredInDoneOrTranscript(c.line, doneLines, liveSummary, src.Formatted) {
			continue
		}
		if updated(c.line, c.needle) {
			continue
		}
		atoms := FactAtoms(c.needle)
		covered := len(atoms) > 0
		for _, a := range atoms {
			if !present(a) {
				covered = false
				break
			}
		}
		if covered {
			continue
		}
		asBullet := "- " + c.line
		if FactCoveredByAny(asBullet, existingFacts) || FactCoveredByAny(asBullet, candidateLines) {
			continue
		}
		candidateLines = append(candidateLines, asBullet)
	}
	for _, fact := range extracted {
		if seen[fact.Value] {
			continue
		}
		seen[fact.Value] = true
		if !present(fact.Value) {
			candidateLines = append(candidateLines, "- `"+fact.Label+" "+fact.Value+"`")
		}
	}
	existingChars := 0
	for _, l := range existingFacts {
		existingChars += LineBudgetLen(l)
	}
	tiers := make([]int, len(candidateLines))
	for i, l := range candidateLines {
		if IsPinnedFact(l, openWorkText) {
			tiers[i] = 2
		} else {
			tiers[i] = 1
		}
	}
	appended := FitCandidatesToBudget(len(existingFacts), existingChars, candidateLines, tiers, MaxHardFactsLines, MaxHardFactsChars)
	if len(appended) > 0 {
		appendTo(awFacts, appended)
	}

	block := renderActiveWork(&f)
	if after := restAfterBlock(rest); after != "" {
		return block + "\n\n" + after
	}
	return block
}

// ActiveWorkBlockOf is activeWorkBlockOf: the rendered block, or "".
func ActiveWorkBlockOf(summary string) string {
	p := parseActiveWork(summary)
	if p == nil {
		return ""
	}
	return renderActiveWork(&p.fields)
}

// ResumeHint is resumeHint ("" objective = none).
func ResumeHint(block, latestObjective string) string {
	objective := ""
	if latestObjective != "" {
		objective = "\n\nLatest user message:\n" + latestObjective
	}
	state := "Context was just compacted. The summary above is the state of YOUR OWN work in progress.\n\n"
	if block != "" {
		state = "Context was just compacted. This is the state of YOUR OWN work in progress, carried over from before the compaction:\n\n" + block + "\n\n"
	}
	return "<system-reminder>\n" + state +
		"继续未完成项，不要重新开始。Continue the unfinished items from \"First next action\" on; do not start over, do not redo what is Done, do not stop early, and keep every promise listed. Only the latest user message can change course — if it asks for something else, follow it." +
		objective + "\n</system-reminder>"
}

// ---------------------------------------------------------------------------
// Persistence: ~/.config/alma/threads/<id>/{active-work.md,todos.json}
// ---------------------------------------------------------------------------

const (
	ActiveWorkFile = "active-work.md"
	TodosFile      = "todos.json"
)

// ThreadsRoot is the parent of every threadStateDir: ~/.config/alma/threads,
// beside the compaction archive root Node hands Go ("" when none is).
func ThreadsRoot(archiveRoot string) string {
	if archiveRoot == "" {
		// Node always names the archive root; without one (tests, an old
		// Node) nothing is read or written.
		return ""
	}
	return filepath.Join(filepath.Dir(archiveRoot), "threads")
}

// ThreadsRootOfHome is ThreadsRoot for a home directory.
func ThreadsRootOfHome(home string) string {
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "alma", "threads")
}

// ThreadStateDir is threadStateDir under root ("" when either is "").
func ThreadStateDir(root, threadID string) string {
	if root == "" || threadID == "" {
		return ""
	}
	return filepath.Join(root, sanitizeThreadID(threadID))
}

func writeAtomic(file string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o777); err != nil {
		return err
	}
	tmp := file + "." + strconv.Itoa(os.Getpid()) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o666); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

// ReadActiveWorkFile is readActiveWorkFile ("" = null).
func ReadActiveWorkFile(root, threadID string) string {
	dir := ThreadStateDir(root, threadID)
	if dir == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(dir, ActiveWorkFile))
	if err != nil {
		return ""
	}
	return string(b)
}

// ActiveWorkFileText is activeWorkFileText.
func ActiveWorkFileText(threadID, block string) string {
	return "<!-- Alma: the active work of thread " + threadID + ", rewritten at every compaction and read first by the next one. -->\n" + block + "\n"
}

// WriteActiveWorkFile is writeActiveWorkFile (best-effort).
func WriteActiveWorkFile(root, threadID, summary string) {
	dir := ThreadStateDir(root, threadID)
	if dir == "" {
		return
	}
	block := ActiveWorkBlockOf(summary)
	if block == "" {
		return
	}
	if err := writeAtomic(filepath.Join(dir, ActiveWorkFile), []byte(ActiveWorkFileText(threadID, block))); err != nil {
		log.Printf("[ActiveWork] Could not write active-work.md: %v", err)
	}
}

// ReadTodosFile is readTodosFile.
func ReadTodosFile(root, threadID string) []ActiveWorkTodo {
	dir := ThreadStateDir(root, threadID)
	if dir == "" {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(dir, TodosFile))
	if err != nil {
		return nil
	}
	var list []any
	if json.Unmarshal(b, &list) != nil {
		return nil
	}
	var out []ActiveWorkTodo
	for _, v := range list {
		o, ok := v.(map[string]any)
		if !ok {
			continue
		}
		c, ok := o["content"].(string)
		if !ok {
			continue
		}
		s, ok := o["status"].(string)
		if !ok {
			s = "pending"
		}
		out = append(out, ActiveWorkTodo{Content: c, Status: s})
	}
	return out
}

// WriteTodosFile is writeTodosFile: data is the list's JSON (best-effort).
func WriteTodosFile(root, threadID string, data []byte) {
	dir := ThreadStateDir(root, threadID)
	if dir == "" {
		return
	}
	if err := writeAtomic(filepath.Join(dir, TodosFile), append(append([]byte(nil), data...), '\n')); err != nil {
		log.Printf("[ActiveWork] Could not write todos.json: %v", err)
	}
}

// PersistedActiveWorkPrompt is persistedActiveWorkPrompt ("" = none).
func PersistedActiveWorkPrompt(persisted string, todos []ActiveWorkTodo) string {
	block := ActiveWorkBlockOf(persisted)
	var lines []string
	for _, t := range todos {
		if jsTrim(t.Content) != "" {
			lines = append(lines, todoLine(t))
		}
	}
	if block == "" && len(lines) == 0 {
		return ""
	}
	var parts []string
	if block != "" {
		parts = append(parts, block)
	}
	if len(lines) > 0 {
		parts = append(parts, "Todo list (TodoWrite):\n"+strings.Join(lines, "\n"))
	}
	return "<persisted-active-work>\n" +
		"Saved on disk before this transcript (the last compaction's Active work and the thread's todo list). Carry every open item, promise and hard fact forward unless the transcript shows it was finished or cancelled.\n\n" +
		strings.Join(parts, "\n\n") + "\n</persisted-active-work>"
}

// ActiveWorkState is what a compaction reads from disk first.
type ActiveWorkState struct {
	Root, ThreadID string
	Persisted      string
	Todos          []ActiveWorkTodo
}

// LoadActiveWorkState is loadActiveWorkState.
func LoadActiveWorkState(root, threadID string) ActiveWorkState {
	return ActiveWorkState{Root: root, ThreadID: threadID, Persisted: ReadActiveWorkFile(root, threadID), Todos: ReadTodosFile(root, threadID)}
}

// WithPersisted is context-compactor's withPersistedActiveWork: the
// summarizer's input with the persisted active work ahead of the transcript.
func (s ActiveWorkState) WithPersisted(formatted string) string {
	p := PersistedActiveWorkPrompt(s.Persisted, s.Todos)
	if p == "" || jsTrim(formatted) == "" {
		return formatted
	}
	return p + "\n\n---\n\n" + formatted
}

// Complete is completeActiveWork: summary (before its archive block) with
// its block completed, and saved to active-work.md.
func (s ActiveWorkState) Complete(summary, previous, formatted string) string {
	return s.CompleteWithTrim(summary, previous, formatted, nil)
}

// CompleteWithTrim is completeActiveWork with an optional budget trimmer
// applied before active-work.md is persisted.
func (s ActiveWorkState) CompleteWithTrim(summary, previous, formatted string, trim func(string) string) string {
	ensured := EnsureActiveWork(StripArchiveBlocks(summary), ActiveWorkSources{Previous: previous, Persisted: s.Persisted, Formatted: formatted, Todos: s.Todos})
	finalSummary := ensured
	if trim != nil {
		finalSummary = trim(ensured)
	}
	if finalSummary != ensured {
		log.Printf("[ContextCompactor] Trimmed checkpoint summary from ~%d to ~%d tokens to stay within budget",
			EstimateTokensFromText(ensured), EstimateTokensFromText(finalSummary))
	}
	WriteActiveWorkFile(s.Root, s.ThreadID, finalSummary)
	return finalSummary
}

// Notice is noticeWithActiveWork: a summarizer-less summary carrying the
// Active work known from the previous summary, the file and the todos.
func (s ActiveWorkState) Notice(notice, previous string) string {
	known := ActiveWorkBlockOf(previous) != "" || ActiveWorkBlockOf(s.Persisted) != ""
	for _, t := range s.Todos {
		if jsTrim(t.Content) != "" {
			known = true
		}
	}
	if !known {
		return notice
	}
	return s.Complete(notice, previous, "")
}
