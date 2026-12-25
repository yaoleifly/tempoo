package herdr

// A recap of where a chat stands, for when the user comes back to it
// (electron/herdr/recap.ts and the service's recapsFor). Claude Code writes
// one of its own (kind recap) when its user returns to the terminal; from
// Alma the user never does, and the other agents have none. So when a chat
// comes into view and its agent has been quiet a while, the tool model sums
// up the latest turns in a sentence or two. A recap is kept beside the
// transcript, never in it: it hangs after the chat item that was the last
// one when it was written.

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
	RecapTailItems     = 160
	recapTimeoutMS     = 45_000
	recapLookbackTurns = 6
	recapInputChars    = 12_000
	recapPerSession    = 20
	recapSessions      = 400
	recapSaveDelayMS   = 1_000
)

// RecapSystem is RECAP_SYSTEM, the tool model's instructions.
const RecapSystem = `You write the recap a coding agent shows its user when they come back to an idle session.
Speak as the agent, in the first person. One or two short sentences, at most about 40 words (about 80 characters in Chinese or Japanese): where things stand — what was done or found — then what comes next, or what you are waiting on from the user.
Use only what the conversation says; never invent progress, files or results. If the last turn failed or stopped, say so.
Plain text: no markdown, no lists, no heading, no lead-in like "Recap:".
Write in the language the user writes in.`

// Recap is HerdrRecap.
type Recap struct {
	ID    string
	Text  string
	Time  string // when it was written (ISO)
	After string // the chat item it follows
}

// JS is the recap as the routes answer it.
func (r Recap) JS() *jsonx.Object {
	return obj("id", r.ID, "text", r.Text, "time", r.Time, "after", r.After)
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
	if o.Prev != nil && o.Prev.After == last.ID {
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
	news := false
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
	return RecapPlan{Due: true, After: last.ID, Conversation: RecapConversation(live, o.Prev)}
}

var (
	recapBlankLines = lazyre.New(`\n{3,}`)
	recapSpaces     = lazyre.New(`[` + jsSpace + `]+`)
	recapTags       = lazyre.New(`(?i)</?[a-z][^>]*>`)
	recapMarks      = lazyre.New("[*_`#]+")
	recapLabel      = lazyre.New(`(?i)^[` + jsSpace + `]*(recap|summary|回顾|总结|概要|振り返り)[` + jsSpace + `]*[:：][` + jsSpace + `]*`)
)

// recapCut is s.slice(0, n) when s is longer than n UTF-16 units.
func recapCut(s string, n int) (string, bool) {
	u := u16(s)
	if len(u) <= n {
		return s, false
	}
	return string(utf16.Decode(u[:n])), true
}

func recapClip(s string, n int) string {
	t := recapBlankLines.ReplaceAllString(jsonx.TrimJS(s), "\n\n")
	if c, cut := recapCut(t, n); cut {
		return c + "…"
	}
	return t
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
	text := strings.Join(lines, "\n\n")
	if u := u16(text); len(u) > recapInputChars {
		text = "…" + string(utf16.Decode(u[len(u)-recapInputChars:]))
	}
	if prev != nil {
		return "Earlier recap: " + prev.Text + "\n\n" + text
	}
	return text
}

// CleanRecap is cleanRecap: a model's answer as a recap, one paragraph
// with no label, or "" for none.
func CleanRecap(raw string) string {
	t := recapTags.ReplaceAllString(raw, " ")
	t = recapMarks.ReplaceAllString(t, "")
	t = recapLabel.ReplaceAllString(t, "")
	t = jsonx.TrimJS(recapSpaces.ReplaceAllString(t, " "))
	if c, cut := recapCut(t, 600); cut {
		return strings.TrimRightFunc(c, jsonx.IsJSSpace) + "…"
	}
	return t
}

// RecapWriter is RecapWriter: writes a recap from the conversation's text,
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
// time per session, so two clients opening the chat get the same one.
func (x *Recaps) Ensure(session string, items []*herdrtranscript.Item, now, lastActivity float64, status string) RecapResult {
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
	job.res = x.run(session, plan.After, plan.Conversation)
	x.mu.Lock()
	delete(x.writing, session)
	x.mu.Unlock()
	close(job.done)
	return job.res
}

func (x *Recaps) run(session, after, conversation string) RecapResult {
	type answer struct {
		text string
		err  error
	}
	got := make(chan answer, 1)
	go func() {
		raw, err := x.o.Write(conversation)
		got <- answer{CleanRecap(raw), err}
	}()
	text := ""
	timer := time.NewTimer(time.Duration(x.o.TimeoutMS * float64(time.Millisecond)))
	select {
	case a := <-got:
		timer.Stop()
		if a.err != nil {
			x.warn("[herdr] writing a recap failed: %v", a.err)
		} else {
			text = a.text
		}
	case <-timer.C:
	}
	if text == "" {
		return RecapResult{Reason: "failed"}
	}
	sum := sha1.Sum([]byte(session + "\x00" + after))
	recap := Recap{
		ID:    "recap-" + hex.EncodeToString(sum[:])[:16],
		Text:  text,
		Time:  time.UnixMilli(int64(x.o.Now())).UTC().Format("2006-01-02T15:04:05.000Z"),
		After: after,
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
				list = append(list, Recap{ID: id, Text: text, Time: at, After: after})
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
	done := r.Recaps.Ensure(session, page.Items, r.o.Now(), lastActivity, status)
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
