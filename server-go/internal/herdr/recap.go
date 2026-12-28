package herdr

// A recap of where a chat stands, for when the user comes back to it
// (electron/herdr/recap.ts and the service's recapsFor). Claude Code writes
// one of its own (kind recap) when its user returns to the terminal; from
// Alma the user never does, and the other agents have none. So when a chat
// comes into view and its agent has been quiet a while, the tool model sums
// up the latest turns in a sentence or two, and says what the user asked for
// in the first place, read from how the session began: back after a while,
// they may not know any more what this one was for. A recap is kept beside
// the transcript, never in it: it hangs after the chat item that was the
// last one when it was written.

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/cron"
	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	// RecapAwayMS is RECAP_AWAY_MS: how long an agent has to have been
	// quiet before its chat gets a recap.
	RecapAwayMS = 5 * 60_000
	// RecapTailItems is RECAP_TAIL_ITEMS: items read from the end of a
	// transcript to write a recap from.
	RecapTailItems = 160
	// RecapHeadItems is RECAP_HEAD_ITEMS: items read from the start of a
	// transcript to say what the session is for.
	RecapHeadItems = 40
	// RecapHeadBytes is RECAP_HEAD_BYTES: how far into a file they are
	// looked for. A session often opens with a screenshot, which is in its
	// first line.
	RecapHeadBytes     = 16 * 1024 * 1024
	recapTimeoutMS     = 45_000
	recapLookbackTurns = 6
	recapInputChars    = 12_000
	recapOpeningChars  = 4_000
	recapOpeningAsks   = 3
	recapOpeningTexts  = 4
	recapAskChars      = 200
	recapExcerptMarker = "[…excerpt clipped for recap…]"
	recapPerSession    = 20
	recapSessions      = 400
	recapSaveDelayMS   = 1_000
)

// RecapSystem is RECAP_SYSTEM, the tool model's instructions.
const RecapSystem = `You write the recap a coding agent shows its user when they come back to an idle session. They may have been away for hours, with other sessions open, and no longer know what this one was for.
Answer with exactly two lines:
Ask: what the user originally asked for in this session, taken from how the session began. One short phrase, at most about 20 words (about 40 characters in Chinese or Japanese), that sums up the concrete problem or thing wanted in your own words; never copy their message out. If they opened with only a picture or a file, work out from the replies what it was about and say that, without mentioning the picture; if nothing tells, write none. If they have since moved on to different work, add that after a semicolon; the original ask stays first. No progress or results here.
Recap: one or two short sentences, at most about 40 words (about 80 characters in Chinese or Japanese), speaking as the agent in the first person: where things stand — what was done or found — then what comes next, or what you are waiting on from the user. Don't repeat the ask.
Use only what the conversation says; never invent progress, files or results. Report that the last turn failed or stopped only when the conversation gives explicit evidence, such as an interruption notice or an error that ended the turn. The marker ` + recapExcerptMarker + ` means text was omitted to fit the recap input. Never infer interruption from an excerpt boundary, ellipsis, or incomplete formatting.
Plain text: no markdown, no lists, no heading, nothing before or after the two lines.
Keep the labels "Ask:" and "Recap:" as they are; write everything after them in the language the user writes in.`

// Recap is HerdrRecap.
type Recap struct {
	ID    string
	Text  string
	Time  string // when it was written (ISO)
	After string // the chat item it follows
	// Ask is what the user first asked for in the session, "" when nothing
	// says; HasAsk is false for a recap written before this was kept (undefined).
	Ask    string
	HasAsk bool
}

// JS is the recap as the routes answer it.
func (r Recap) JS() *jsonx.Object {
	o := obj("id", r.ID, "text", r.Text, "time", r.Time, "after", r.After)
	if r.HasAsk {
		o.Set("ask", r.Ask)
	}
	return o
}

// RecapPlan is planRecap's answer: Due with After and Conversation, or not
// with Reason (busy, recent, nothing_new, native).
type RecapPlan struct {
	Due          bool
	After        string
	Conversation string
	Reason       string
}

// RecapPlanOptions are planRecap's opts: now and lastActivity in ms (0
// for unknown), the pane's agent status, and the chat's latest recap.
type RecapPlanOptions struct {
	Now          float64
	LastActivity float64
	Status       string
	Prev         *Recap
}

func recapTimeOf(it *herdrtranscript.Item) float64 {
	if it == nil || it.Time == "" {
		return 0
	}
	if t, ok := cron.DateParseISO(it.Time); ok {
		return t
	}
	return 0
}

func recapSaid(it *herdrtranscript.Item) bool { return jsonx.TrimJS(it.Text) != "" }

func recapIsAsk(it *herdrtranscript.Item) bool {
	return it.Kind == "user" && recapSaid(it) && !IsAlmaNote(it.Text)
}

// PlanRecap is planRecap: whether items (the end of a chat) should get a
// recap now, and what it is written from.
func PlanRecap(items []*herdrtranscript.Item, o RecapPlanOptions) RecapPlan {
	no := func(reason string) RecapPlan { return RecapPlan{Reason: reason} }
	var live []*herdrtranscript.Item
	for _, it := range items {
		if it != nil && it.ID != "" {
			live = append(live, it)
		}
	}
	if len(live) == 0 {
		return no("nothing_new")
	}
	last := live[len(live)-1]
	if o.Status == "working" {
		return no("busy")
	}
	quietSince := max(o.LastActivity, recapTimeOf(last))
	if quietSince != 0 && o.Now-quietSince < RecapAwayMS {
		return no("recent")
	}
	// One written before recaps said what the session is for is written again.
	askless := o.Prev != nil && o.Prev.After == last.ID && !o.Prev.HasAsk
	if o.Prev != nil && o.Prev.After == last.ID && !askless {
		return no("nothing_new")
	}
	// Claude Code's own recap already says it.
	lastAsk := -1
	for i := len(live) - 1; i >= 0; i-- {
		if recapIsAsk(live[i]) {
			lastAsk = i
			break
		}
	}
	for _, it := range live[lastAsk+1:] {
		if it.Kind == "recap" {
			return no("native")
		}
	}
	// Something new since the last recap: the agent said or did something.
	prevAt := -1
	if o.Prev != nil {
		for i, it := range live {
			if it.ID == o.Prev.After {
				prevAt = i
				break
			}
		}
	}
	news := askless
	for _, it := range live[prevAt+1:] {
		if (it.Kind == "assistant" && recapSaid(it)) || it.Kind == "tool" {
			news = true
			break
		}
	}
	if !news {
		return no("nothing_new")
	}
	// A one-line exchange needs no recap: it is all on screen.
	asks, tools := 0, 0
	for _, it := range live {
		if recapIsAsk(it) {
			asks++
		}
		if it.Kind == "tool" {
			tools++
		}
	}
	if asks < 2 && tools < 1 {
		return no("nothing_new")
	}
	prev := o.Prev
	if askless {
		prev = nil
	}
	return RecapPlan{Due: true, After: last.ID, Conversation: RecapConversation(live, prev)}
}

var (
	recapBlankLines = lazyre.New(`\n{3,}`)
	recapSpaces     = lazyre.New(`[` + jsSpace + `]+`)
	recapTags       = lazyre.New(`(?i)</?[a-z][^>]*>`)
	recapMarks      = lazyre.New("[*_`#]+")
	recapLabel      = lazyre.New(`(?i)^[` + jsSpace + `]*(recap|summary|回顾|总结|概要|振り返り|요약)[` + jsSpace + `]*[:：][` + jsSpace + `]*`)
)

// recapSplitsSurrogate reports whether a UTF-16 boundary falls inside a code point.
func recapSplitsSurrogate(u []uint16, at int) bool {
	return at > 0 && at < len(u) && u[at-1] >= 0xd800 && u[at-1] <= 0xdbff &&
		u[at] >= 0xdc00 && u[at] <= 0xdfff
}

func recapHead(u []uint16, end int) string {
	if recapSplitsSurrogate(u, end) {
		end--
	}
	return string(utf16.Decode(u[:end]))
}

func recapTail(u []uint16, start int) string {
	if recapSplitsSurrogate(u, start) {
		start++
	}
	return string(utf16.Decode(u[start:]))
}

func recapClip(s string, n int) string {
	return recapExcerpt(s, n, true)
}

func recapExcerpt(s string, n int, keepEnding bool) string {
	t := recapBlankLines.ReplaceAllString(jsonx.TrimJS(s), "\n\n")
	u := u16(t)
	if len(u) <= n {
		return t
	}
	const gap = " " + recapExcerptMarker + " "
	available := n - len(u16(gap))
	if !keepEnding {
		return recapHead(u, available+1) + strings.TrimRight(gap, " ")
	}
	head := available / 2
	tail := len(u) - (available - head)
	return recapHead(u, head) + gap + recapTail(u, tail)
}

func recapOneLine(s string, n int) string { return recapClip(recapSpaces.ReplaceAllString(s, " "), n) }

// recapToolLine is toolLine: a tool call in a few words, its summary, else
// what it ran or touched.
func recapToolLine(t *herdrtranscript.Tool) string {
	pick := ""
	if in := t.Input(); in != nil {
		for _, k := range []string{"command", "cmd", "file_path", "path", "pattern", "query", "url", "description", "prompt"} {
			if s, ok := in.Val(k).(string); ok && jsonx.TrimJS(s) != "" {
				pick = s
				break
			}
		}
	}
	what := jsonx.TrimJS(t.Summary())
	if what == "" {
		what = pick
	}
	line := "Tool " + t.Name()
	if what != "" {
		line += ": " + recapOneLine(what, 200)
	}
	if t.IsError() {
		line += " (failed)"
	}
	return line
}

// RecapConversation is recapConversation: the latest turns as plain text
// for the model, oldest first.
func RecapConversation(items []*herdrtranscript.Item, prev *Recap) string {
	start, turns := 0, 0
	for i := len(items) - 1; i >= 0; i-- {
		if recapIsAsk(items[i]) {
			turns++
			if turns >= recapLookbackTurns {
				start = i
				break
			}
		}
	}
	var lines []string
	skipping := false
	for _, it := range items[start:] {
		if it.Kind == "user" && recapSaid(it) {
			skipping = IsAlmaNote(it.Text)
		}
		if skipping || !recapSaid(it) && it.Kind != "tool" {
			continue
		}
		switch it.Kind {
		case "user":
			lines = append(lines, "User: "+recapClip(it.Text, 1_500))
		case "assistant":
			lines = append(lines, "Agent: "+recapClip(it.Text, 1_500))
		case "tool":
			if it.Tool != nil {
				lines = append(lines, recapToolLine(it.Tool))
			}
		case "recap":
			lines = append(lines, "Earlier recap: "+recapOneLine(it.Text, 400))
		case "teammate":
			what := it.Summary
			if what == "" {
				what = it.Text
			}
			lines = append(lines, "Teammate "+it.From+": "+recapOneLine(what, 300))
		case "notice":
			lines = append(lines, "Notice: "+recapOneLine(it.Text, 200))
		}
	}
	earlier := ""
	if prev != nil {
		earlier = "Earlier recap: " + recapClip(prev.Text, 600) + "\n\n"
	}
	text := strings.Join(lines, "\n\n")
	budget := recapInputChars - len(u16(earlier))
	if u := u16(text); len(u) > budget {
		const gap = recapExcerptMarker + "\n\n"
		text = gap + recapTail(u, len(u)-(budget-len(u16(gap))))
	}
	return earlier + text
}

var recapTaskCommand = lazyre.New(`^/[^` + jsSpace + `]+[` + jsSpace + `]+[^` + jsSpace + `]`)

// recapOpensWith is opensWith: a message the session can begin with, being
// words, a picture, or a command with its task (`/loop 30m check the deploy`).
func recapOpensWith(it *herdrtranscript.Item) bool {
	if it.Kind == "notice" {
		return it.Command == "input" && recapTaskCommand.MatchString(jsonx.TrimJS(it.Text))
	}
	return it.Kind == "user" && (recapSaid(it) || len(it.Images) > 0) && !IsAlmaNote(it.Text)
}

// RecapOpening is recapOpening: how the session began, from its first items
// (what the user asked for and the agent's first words back).
func RecapOpening(head []*herdrtranscript.Item) string {
	var lines []string
	asks, replies := 0, 0
	skipping := false
	for _, it := range head {
		if it == nil {
			continue
		}
		if it.Kind == "user" && recapSaid(it) {
			skipping = IsAlmaNote(it.Text)
		}
		if skipping {
			continue
		}
		if recapOpensWith(it) {
			if asks++; asks > recapOpeningAsks {
				break
			}
			words := jsonx.TrimJS(StripUploadPaths(it.Text))
			if words == "" {
				words = "(only a picture or a file, no words)"
			}
			lines = append(lines, "User: "+recapClip(words, 1_500))
		} else if asks > 0 && it.Kind == "assistant" && recapSaid(it) && replies < recapOpeningTexts {
			replies++
			lines = append(lines, "Agent: "+recapClip(it.Text, 600))
		}
	}
	return recapExcerpt(strings.Join(lines, "\n\n"), recapOpeningChars, false)
}

var (
	recapAskMarks   = lazyre.New("[*`#]+")
	recapOneLiner   = lazyre.New(`([^\n])[ \t]+(Recap[ \t]*[:：])`)
	recapAskLabel   = lazyre.New(`(?i)^[` + jsSpace + `]*(?:(?:original )?(?:ask|request)|(?:原始)?(?:需求|请求)|(?:元の)?依頼|(?:исходный )?запрос|(?:(?:원래|최초) )?요청)[` + jsSpace + `]*[:：][` + jsSpace + `]*`)
	recapTextLabel  = lazyre.New(`(?i)^[` + jsSpace + `]*(?:recap|summary|回顾|总结|概要|振り返り|сводка|요약)[` + jsSpace + `]*[:：][` + jsSpace + `]*`)
	recapNoAskWords = lazyre.New(`(?i)^[` + jsSpace + `("'（]*(?:none|n/?a|unknown|unclear|not (?:stated|specified|clear)|无|没有|未知|不明|不明确|なし|нет|없음|-+|—+)[` + jsSpace + `)"'）.。]*$`)
)

// ReadRecap is readRecap: a model's answer taken apart, what was asked for
// ("" for none) and the recap; text is "" without a recap.
func ReadRecap(raw string) (ask, text string) {
	marked := recapAskMarks.ReplaceAllString(raw, "")
	// Both on one line.
	if m := recapOneLiner.FindStringSubmatchIndex(marked); m != nil {
		marked = marked[:m[3]] + "\n" + marked[m[4]:]
	}
	lines := strings.Split(marked, "\n")
	at, recapAt := -1, -1
	for i, l := range lines {
		if at < 0 && recapAskLabel.MatchString(l) {
			at = i
		}
		if recapAt < 0 && recapTextLabel.MatchString(l) {
			recapAt = i
		}
	}
	// Not the two lines asked for: all of it is the recap.
	if at < 0 || recapAt >= 0 && recapAt < at {
		return "", CleanRecap(raw)
	}
	// Without its label, the recap is what follows the ask's own line.
	from := recapAt
	if recapAt < 0 {
		from = at + 1
	}
	if text = CleanRecap(strings.Join(lines[from:], "\n")); text == "" {
		return "", ""
	}
	ask = recapAskLabel.ReplaceAllString(strings.Join(lines[at:from], " "), "")
	ask = jsonx.TrimJS(recapSpaces.ReplaceAllString(recapTags.ReplaceAllString(ask, " "), " "))
	if ask == "" || recapNoAskWords.MatchString(ask) {
		return "", text
	}
	if chars := []rune(ask); len(chars) > recapAskChars {
		ask = strings.TrimRightFunc(string(chars[:recapAskChars]), jsonx.IsJSSpace) + "…"
	}
	return ask, text
}

// CleanRecap is cleanRecap: a model's answer as a recap, one paragraph
// with no label, or "" for none.
func CleanRecap(raw string) string {
	t := recapTags.ReplaceAllString(raw, " ")
	t = recapMarks.ReplaceAllString(t, "")
	t = recapLabel.ReplaceAllString(t, "")
	t = jsonx.TrimJS(recapSpaces.ReplaceAllString(t, " "))
	if u := u16(t); len(u) > 600 {
		return strings.TrimRightFunc(recapHead(u, 600), jsonx.IsJSSpace) + "…"
	}
	return t
}

// RecapWriter is RecapWriter: writes a recap from the conversation's text
// (RecapSystem's two lines),
// "" when it can't.
type RecapWriter func(conversation string) (string, error)

// RecapsOptions are HerdrRecaps' model, file and clock.
type RecapsOptions struct {
	Write RecapWriter // nil: no model
	File  string      // "": not kept
	// TimeoutMS is how long a recap may take (0: 45s).
	TimeoutMS float64
	Now       func() float64
	After     func(ms float64, f func()) (cancel func())
	Warn      func(format string, args ...any)
}

// RecapResult is ensure's answer.
type RecapResult struct {
	Made   bool
	Reason string // "" when made
}

type recapJob struct {
	done    chan struct{}
	res     RecapResult
	waiters int
}

// Recaps is HerdrRecaps: the recaps of each session, kept in a file, and
// the writing of new ones.
type Recaps struct {
	o RecapsOptions

	mu        sync.Mutex
	order     []string
	by        map[string][]Recap
	writing   map[string]*recapJob
	saveTimer func()
}

// NewRecaps reads the recaps kept in o.File.
func NewRecaps(o RecapsOptions) *Recaps {
	if o.TimeoutMS == 0 {
		o.TimeoutMS = recapTimeoutMS
	}
	if o.Now == nil {
		o.Now = func() float64 { return float64(time.Now().UnixMilli()) }
	}
	x := &Recaps{o: o, by: map[string][]Recap{}, writing: map[string]*recapJob{}}
	if o.File != "" {
		x.load()
	}
	return x
}

func (x *Recaps) warn(format string, args ...any) {
	if x.o.Warn != nil {
		x.o.Warn(format, args...)
		return
	}
	log.Printf(format, args...)
}

// Of is of(session).
func (x *Recaps) Of(session string) []Recap {
	x.mu.Lock()
	defer x.mu.Unlock()
	return append([]Recap(nil), x.by[session]...)
}

// Ensure is ensure: writes the session's recap when one is due; one at a
// time per session, so two clients opening the chat get the same one. head
// (nil: items) reads the session's first items, asked for only when one is
// written.
func (x *Recaps) Ensure(session string, items []*herdrtranscript.Item, now, lastActivity float64, status string, head func() []*herdrtranscript.Item) RecapResult {
	x.mu.Lock()
	if job := x.writing[session]; job != nil {
		job.waiters++
		x.mu.Unlock()
		<-job.done
		return job.res
	}
	var prev *Recap
	if list := x.by[session]; len(list) > 0 {
		p := list[len(list)-1]
		prev = &p
	}
	plan := PlanRecap(items, RecapPlanOptions{Now: now, LastActivity: lastActivity, Status: status, Prev: prev})
	if !plan.Due {
		x.mu.Unlock()
		return RecapResult{Reason: plan.Reason}
	}
	if x.o.Write == nil {
		x.mu.Unlock()
		return RecapResult{Reason: "no_model"}
	}
	job := &recapJob{done: make(chan struct{})}
	x.writing[session] = job
	x.mu.Unlock()
	first := items
	if head != nil {
		first = head()
	}
	askBefore := ""
	if prev != nil {
		askBefore = prev.Ask
	}
	job.res = x.run(session, plan.After, plan.Conversation, askBefore, first)
	x.mu.Lock()
	delete(x.writing, session)
	x.mu.Unlock()
	close(job.done)
	return job.res
}

func (x *Recaps) run(session, after, latest, askBefore string, head []*herdrtranscript.Item) RecapResult {
	opening := RecapOpening(head)
	conversation := latest
	if opening != "" {
		conversation = "How the session began:\n\n" + opening + "\n\n----\n\nThe latest turns:\n\n" + latest
	}
	type answer struct {
		ask, text string
		err       error
	}
	got := make(chan answer, 1)
	go func() {
		raw, err := x.o.Write(conversation)
		ask, text := ReadRecap(raw)
		got <- answer{ask, text, err}
	}()
	ask, text := "", ""
	timer := time.NewTimer(time.Duration(x.o.TimeoutMS * float64(time.Millisecond)))
	select {
	case a := <-got:
		timer.Stop()
		if a.err != nil {
			x.warn("[herdr] writing a recap failed: %v", a.err)
		} else {
			ask, text = a.ask, a.text
		}
	case <-timer.C:
	}
	if text == "" {
		return RecapResult{Reason: "failed"}
	}
	// Always the model's summary, never the user's message itself. Left out,
	// or nothing to do with the chat: the one written before, which still
	// holds, or none.
	if ask = Grounded(ask, conversation); ask == "" {
		ask = askBefore
	}
	sum := sha1.Sum([]byte(session + "\x00" + after))
	recap := Recap{
		ID:    "recap-" + hex.EncodeToString(sum[:])[:16],
		Text:  text,
		Time:  time.UnixMilli(int64(x.o.Now())).UTC().Format("2006-01-02T15:04:05.000Z"),
		After: after,
		Ask:   ask, HasAsk: true,
	}
	x.mu.Lock()
	var list []Recap
	for _, r := range x.by[session] {
		if r.After != after {
			list = append(list, r)
		}
	}
	list = append(list, recap)
	if len(list) > recapPerSession {
		list = list[len(list)-recapPerSession:]
	}
	x.drop(session)
	x.order = append(x.order, session)
	x.by[session] = list
	for len(x.order) > recapSessions {
		x.drop(x.order[0])
	}
	x.scheduleSave()
	x.mu.Unlock()
	return RecapResult{Made: true}
}

func (x *Recaps) drop(session string) {
	if _, ok := x.by[session]; !ok {
		return
	}
	delete(x.by, session)
	for i, s := range x.order {
		if s == session {
			x.order = append(x.order[:i], x.order[i+1:]...)
			break
		}
	}
}

func (x *Recaps) load() {
	raw, err := os.ReadFile(x.o.File)
	if err != nil {
		return
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		return
	}
	saved, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	for _, session := range saved.Keys() {
		var list []Recap
		for _, e := range asAnyList(saved.Val(session)) {
			o := objOf(e)
			if o == nil {
				continue
			}
			id, ok1 := o.Val("id").(string)
			text, ok2 := o.Val("text").(string)
			at, ok3 := o.Val("time").(string)
			after, ok4 := o.Val("after").(string)
			if ok1 && ok2 && ok3 && ok4 {
				ask, has := o.Val("ask").(string)
				list = append(list, Recap{ID: id, Text: text, Time: at, After: after, Ask: ask, HasAsk: has})
			}
		}
		if len(list) == 0 {
			continue
		}
		if len(list) > recapPerSession {
			list = list[len(list)-recapPerSession:]
		}
		x.drop(session)
		x.order = append(x.order, session)
		x.by[session] = list
	}
}

// scheduleSave is scheduleSave; x.mu is held.
func (x *Recaps) scheduleSave() {
	if x.o.File == "" || x.saveTimer != nil {
		return
	}
	fire := func() {
		x.mu.Lock()
		x.saveTimer = nil
		x.mu.Unlock()
		x.Save()
	}
	if x.o.After != nil {
		x.saveTimer = x.o.After(recapSaveDelayMS, fire)
		return
	}
	t := time.AfterFunc(recapSaveDelayMS*time.Millisecond, fire)
	x.saveTimer = func() { t.Stop() }
}

// Save writes the recaps now (tests, and a quit that shouldn't lose the
// last one).
func (x *Recaps) Save() {
	if x.o.File == "" {
		return
	}
	x.mu.Lock()
	out := jsonx.NewObject()
	for _, session := range x.order {
		l := make([]any, 0, len(x.by[session]))
		for _, r := range x.by[session] {
			l = append(l, r.JS())
		}
		out.Set(session, l)
	}
	x.mu.Unlock()
	err := os.MkdirAll(filepath.Dir(x.o.File), 0o755)
	if err == nil {
		tmp := x.o.File + ".tmp"
		if err = os.WriteFile(tmp, jsonx.Marshal(out), 0o644); err == nil {
			err = os.Rename(tmp, x.o.File)
		}
	}
	if err != nil {
		x.warn("[herdr] saving recaps failed: %v", err)
	}
}

func recapsJS(list []Recap) []any {
	out := make([]any, 0, len(list))
	for _, r := range list {
		out = append(out, r.JS())
	}
	return out
}

// errRecapDefer is a pane whose transcript Go doesn't read (agy): Node's
// service answers it.
var errRecapDefer = fmt.Errorf("herdr: recap left to node")

// RecapsFor is recapsFor: the chat's recaps, writing one first when write
// is set and one is due. code is the transcript lookup's error code.
func (r *Runtime) RecapsFor(pane string, write bool) (out *jsonx.Object, code string, err error) {
	r.Transcripts.Prepare(pane)
	found := r.Transcripts.For(pane)
	if found.Code != "" {
		return nil, found.Code, nil
	}
	t := found.Reader(r.Images)
	if t == nil {
		return nil, "", errRecapDefer
	}
	session, err := branchSession(t, found.SessionID)
	if err != nil {
		return nil, "", errRecapDefer
	}
	if r.o.RecapsOn != nil && !r.o.RecapsOn() {
		return obj("session_id", session, "recaps", []any{}, "made", false, "reason", "off"), "", nil
	}
	if !write {
		return obj("session_id", session, "recaps", recapsJS(r.Recaps.Of(session))), "", nil
	}
	lastActivity := 0.0
	if st, err := os.Stat(found.Path); err == nil {
		lastActivity = float64(st.ModTime().UnixNano()) / 1e6
	}
	page, err := t.ReadBefore(-1, RecapTailItems)
	if err != nil {
		return nil, "", err
	}
	status := ""
	if p := r.PaneSession(pane); p != nil {
		status = "unknown"
		if v := p.Val("agent_status"); jsonx.Truthy(v) {
			status = jsonx.ToString(v)
		}
	}
	// What the session is for is in its first messages, long gone from the tail.
	head := func() []*herdrtranscript.Item {
		first, err := t.ReadHeadMax(RecapHeadItems, RecapHeadBytes)
		if err != nil {
			return page.Items
		}
		return first
	}
	done := r.Recaps.Ensure(session, page.Items, r.o.Now(), lastActivity, status, head)
	out = obj("session_id", session, "recaps", recapsJS(r.Recaps.Of(session)), "made", done.Made)
	if done.Reason != "" {
		out.Set("reason", done.Reason)
	}
	return out, "", nil
}

// recap is GET /api/herdr/recap?pane= and POST /api/herdr/recap {pane_id}:
// a chat's recaps; POST, sent when a chat comes into view, writes one
// first when its agent has been quiet a while.
func (s *Service) recap(write bool) func(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	return func(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
		pane := ""
		msg := "expected ?pane="
		if write {
			msg = "expected {pane_id}"
			b, ok := b88Body(r, body, over)
			if !ok {
				return httpx.ErrDefer
			}
			switch v := b.Val("pane_id").(type) {
			case nil:
			case string, float64, bool:
				pane = jsonx.ToString(v)
			default:
				return httpx.ErrDefer
			}
		} else {
			q, ok := paneQuery(r)
			if !ok {
				return httpx.ErrDefer
			}
			pane = q["pane"]
		}
		if pane == "" {
			rpcError(w, r, http.StatusBadRequest, "bad_request", msg)
			return nil
		}
		out, code, err := s.Runtime.RecapsFor(pane, write)
		switch {
		case err == errRecapDefer:
			return httpx.ErrDefer
		case err != nil:
			rpcError(w, r, http.StatusOK, "read_failed", err.Error())
		case code != "":
			rpcError(w, r, http.StatusOK, code, "no chat transcript for this pane")
		default:
			httpx.JSON(w, r, http.StatusOK, out)
		}
		return nil
	}
}
