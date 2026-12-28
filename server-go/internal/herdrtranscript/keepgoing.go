package herdrtranscript

// keep-going.ts: work a chat's agent goes on with by itself while it looks
// idle: a goal not yet reached, or a loop still scheduled. The sleep sweep
// leaves such a chat awake, since quitting the agent would end the loop or
// goal: Claude Code's session crons and wakeups die with the process, and
// neither Claude Code's nor Codex's goal moves while its agent is asleep.
//
//   - Claude Code: /goal writes a goal_status attachment on every check
//     (met or failed end it; /goal clear writes one with met: true). /loop is
//     a ScheduleWakeup the agent calls again each round, or a CronCreate job
//     no CronDelete has cancelled (recurring jobs expire after 7 days).
//     Claude Code also notes what the session has armed in a
//     session_cron_carry attachment (its crons, its next wakeup), which wins
//     over the calls before it: an interrupt (Esc) cancels the pending
//     wakeup with no call at all.
//   - Codex: /goal keeps the thread's goal in <CODEX_HOME>/goals_1.sqlite
//     (thread_goals.status active while it runs); its rollout's
//     thread_goal_updated events say the same where that database can't be
//     read.
//   - agy: its schedule tool's cron jobs, by its transcript and its task
//     panel (agycron.go).

import (
	"bytes"
	"context"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/cron/croner"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/store"
)

// Ongoing work: why a chat stays awake ("" when nothing of its own is coming).
const (
	OngoingGoalWork = "goal"
	OngoingLoopWork = "loop"
)

const (
	// GoalEndedShownMs: a goal met or failed stays shown this long at
	// most, or until the next prompt.
	GoalEndedShownMs = 24 * 60 * 60 * 1000
	// codexCompleteShownMs: Codex keeps no prompt time we read, so a goal
	// it completed stays shown this long.
	codexCompleteShownMs = 30 * 60 * 1000
	// CronRecurringMaxMs: Claude Code expires a recurring cron job after
	// this long (recurringMaxAgeMs).
	CronRecurringMaxMs = 7 * 24 * 60 * 60 * 1000
	// GoalStaleMs: a goal neither reached nor cleared and not checked for
	// this long was left behind, and no longer keeps the chat awake.
	GoalStaleMs = CronRecurringMaxMs
	// CronOneShotMs: a one-time cron job counts as coming this long at most.
	CronOneShotMs = 6 * 60 * 60 * 1000
	// wakeupMaxMs: ScheduleWakeup's delay is clamped to this.
	wakeupMaxMs = 60 * 60 * 1000
	// loopRoundMaxMs: a round that schedules the next wakeup this long
	// after it came started a new loop.
	loopRoundMaxMs = 6 * 60 * 60 * 1000
	// wakeupSlackMs: a wakeup this late has not come (the agent was busy,
	// or it was cancelled).
	wakeupSlackMs = 10 * 60 * 1000
	// skipOldOver: a transcript longer than this is first read from
	// ongoingLookbackMs before its last line, not from its start.
	skipOldOver = 64 << 20
	// ongoingLookbackMs: nothing older keeps a chat going.
	ongoingLookbackMs = GoalStaleMs + 24*60*60*1000
)

// GoalCheck is one check of a Claude Code goal.
type GoalCheck struct {
	At     float64
	Met    bool
	Reason string
}

func (c GoalCheck) js() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("at", c.At)
	o.Set("met", c.Met)
	o.Set("reason", c.Reason)
	return o
}

// OngoingGoal is a chat's goal as its agent keeps it, for its Goal chip.
type OngoingGoal struct {
	Objective string
	// Status: active, met, failed (Claude Code); active, paused, blocked,
	// usage_limited, budget_limited, complete (Codex).
	Status string
	// Since it was set; At when it last changed or was checked (ms).
	Since, At float64
	// Checks so far; Last the last one; Earlier up to four before it
	// (newest first). Claude Code only.
	Checks  float64
	Last    *GoalCheck
	Earlier []GoalCheck
	// Budget: Codex's spend (TokenBudget nil is null).
	Budget          bool
	TokenBudget     *float64
	TokensUsed      float64
	TimeUsedSeconds float64
}

// JS is the goal as the route sends it.
func (g *OngoingGoal) JS() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("objective", g.Objective)
	o.Set("status", g.Status)
	o.Set("since", g.Since)
	o.Set("at", g.At)
	o.Set("checks", g.Checks)
	if g.Last != nil {
		o.Set("last", g.Last.js())
	} else {
		o.Set("last", nil)
	}
	earlier := make([]any, len(g.Earlier))
	for i, c := range g.Earlier {
		earlier[i] = c.js()
	}
	o.Set("earlier", earlier)
	if g.Budget {
		if g.TokenBudget != nil {
			o.Set("tokenBudget", *g.TokenBudget)
		} else {
			o.Set("tokenBudget", nil)
		}
		o.Set("tokensUsed", g.TokensUsed)
		o.Set("timeUsedSeconds", g.TimeUsedSeconds)
	}
	return o
}

// OngoingLoop is a chat's loop: what it runs, how often, and when next.
type OngoingLoop struct {
	Prompt string
	// Every is the seconds a /loop's wakeup last waited; nil for a cron job.
	Every *float64
	Cron  *string
	Next  *float64
	// Runs done, Since the first began, Last the last ended.
	Runs  float64
	Since float64
	Last  *float64
}

func orNull[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

// JS is the loop as the route sends it.
func (l *OngoingLoop) JS() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("prompt", l.Prompt)
	o.Set("every", orNull(l.Every))
	o.Set("cron", orNull(l.Cron))
	o.Set("next", orNull(l.Next))
	o.Set("runs", l.Runs)
	o.Set("since", l.Since)
	o.Set("last", orNull(l.Last))
	return o
}

// OngoingDetail is a chat's goal and loop.
type OngoingDetail struct {
	Goal *OngoingGoal
	Loop *OngoingLoop
}

// JS is {goal, loop}.
func (d *OngoingDetail) JS() *jsonx.Object {
	o := jsonx.NewObject()
	if d.Goal != nil {
		o.Set("goal", d.Goal.JS())
	} else {
		o.Set("goal", nil)
	}
	if d.Loop != nil {
		o.Set("loop", d.Loop.JS())
	} else {
		o.Set("loop", nil)
	}
	return o
}

type cronJob struct {
	at        float64
	recurring bool
	cron      *string
	prompt    *string
}

type pendingCall struct {
	name   string
	at     float64
	jobID  string
	cron   *string
	prompt *string
}

// claudeState is ClaudeState. Its crons keep the Map's order: a job set
// again keeps its place.
type claudeState struct {
	now        func() float64
	goal       *string
	goalAt     float64
	goalSince  *float64
	goalChecks []GoalCheck
	goalCount  float64
	goalEnded  *OngoingGoal
	promptAt   float64

	wakeupDue    *float64
	wakeupCall   *string
	wakeupPrompt string
	wakeupEvery  *float64
	wakeupRuns   float64
	wakeupSince  *float64
	wakeupLast   *float64

	crons     map[string]cronJob
	cronOrder []string
	pending   map[string]pendingCall
}

func (s *claudeState) setCron(id string, j cronJob) {
	if _, ok := s.crons[id]; !ok {
		s.cronOrder = append(s.cronOrder, id)
	}
	s.crons[id] = j
}

func (s *claudeState) deleteCron(id string) {
	if _, ok := s.crons[id]; !ok {
		return
	}
	delete(s.crons, id)
	for i, k := range s.cronOrder {
		if k == id {
			s.cronOrder = append(s.cronOrder[:i:i], s.cronOrder[i+1:]...)
			break
		}
	}
}

// piState is an omp (pi) session's goal mode, as its latest mode_change
// entry left it.
type piState struct {
	now  func() float64
	mode *string
	goal *OngoingGoal
}

type codexState struct {
	now       func() float64
	status    *string
	at        float64
	objective *string
}

func refOf[T any](v T) *T { return &v }

var timestampMark = []byte(`"timestamp":"`)

// timeAfter is the time of the first line starting in [pos, pos+256 KB).
func timeAfter(f *os.File, pos, sz int64) (float64, bool) {
	buf := make([]byte, min(256<<10, sz-pos))
	n, _ := f.ReadAt(buf, pos)
	b := buf[:max(n, 0)]
	nl := -1
	if pos != 0 {
		nl = bytes.IndexByte(b, '\n')
		if nl < 0 {
			return 0, false
		}
	}
	return timeIn(b, nl+1, false)
}

// timeIn is the first (or, with last, the last) timestamp in b from from on.
func timeIn(b []byte, from int, last bool) (float64, bool) {
	var i int
	if last {
		i = bytes.LastIndex(b, timestampMark)
	} else {
		i = indexOfFrom(b, timestampMark, from)
	}
	if i < from {
		return 0, false
	}
	start := i + len(timestampMark)
	end := bytes.IndexByte(b[start:], '"')
	if end < 0 || end > 40 {
		return 0, false
	}
	return parseISODate(latin1(b[start : start+end]))
}

// RecentStart is recentStart: where to begin reading a long transcript,
// about lookback ms before its last line, by its lines' timestamps (they
// only go forward). 0 when its times can't be read.
func RecentStart(f *os.File, sz int64, lookback float64) int64 {
	tail := make([]byte, min(sz, 1<<20))
	n, _ := f.ReadAt(tail, sz-int64(len(tail)))
	last, ok := timeIn(tail[:max(n, 0)], 0, true)
	if !ok {
		return 0
	}
	since := last - lookback
	// The last position whose next line is still older than since.
	var lo, hi int64 = 0, sz
	for hi-lo > 1<<20 {
		mid := (lo + hi) / 2
		if t, ok := timeAfter(f, mid, sz); ok && t < since {
			lo = mid
		} else {
			hi = mid // newer, or unknown: begin earlier rather than miss it
		}
	}
	return lo
}

var (
	userMark       = []byte(`"type":"user"`)
	wakeupMark     = []byte("ScheduleWakeup")
	cronMark       = []byte("Cron")
	threadGoalMark = []byte("thread_goal")
	modeChangeMark = []byte(`"mode_change"`)
)

// claudeWants is foldClaudeLine's first test, on the line's bytes: most
// lines are passed over unread. A session is searched whole once (GBs), so
// the marks with a '_' are found in one pass by it, and each of the others
// is looked for only when it would tell.
func claudeWants(s *claudeState, b []byte) bool {
	result := false
	for i := 0; ; {
		u := bytes.IndexByte(b[i:], '_')
		if u < 0 {
			break
		}
		u += i
		i = u + 1
		switch {
		case u >= 4 && hasAt(b, u-4, "goal_status"), u >= 7 && hasAt(b, u-7, "session_cron_carry"):
			return true
		case !result && u >= 4 && hasAt(b, u-4, "tool_result"):
			if len(s.pending) > 0 {
				return true
			}
			result = true
		}
	}
	return !result && bytes.Contains(b, userMark) || bytes.Contains(b, cronMark) || bytes.Contains(b, wakeupMark)
}

// contentText is keep-going's textOf: a string, or its parts' texts
// joined by newlines.
func contentText(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		parts := make([]string, len(c))
		for i, p := range c {
			if t, ok := get(p, "text").(string); ok {
				parts[i] = t
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// lineTime is the line's timestamp, or now when it has none.
func lineTime(line any, now func() float64) float64 {
	if s, ok := get(line, "timestamp").(string); ok {
		if t, ok := parseISODate(s); ok {
			return t
		}
	}
	return now()
}

// msOf is a time as Claude Code writes one: ms since the epoch or an ISO
// string; nil unless it is after the epoch.
func msOf(v any) *float64 {
	var t float64
	switch x := v.(type) {
	case float64:
		t = x
	case string:
		if isDigits(x) {
			t, _ = strconv.ParseFloat(x, 64)
		} else if p, ok := parseISODate(x); ok {
			t = p
		} else {
			return nil
		}
	default:
		return nil
	}
	if math.IsNaN(t) || math.IsInf(t, 0) || t <= 0 {
		return nil
	}
	return &t
}

func strOf(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

func sameStr(a *string, b string) bool { return a != nil && *a == b }

// A cron job made: its id after the kind (JS \s is any white space).
var reScheduled = lazyre.New(`Scheduled (recurring job|one-shot task) ([^\s\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}(]+)`)

// foldClaudeLine folds one Claude Code transcript line that claudeWants
// into the state. Of the lines it is handed, few tell anything: most only
// say a mark's word somewhere in a tool's output, or are other calls'
// results while one is waited for. So a line is walked over first, and only
// one with a goal, a carry or a call of ours in it is parsed (postmortem/610).
func foldClaudeLine(s *claudeState, raw []byte) {
	typ, meta, message, stamp, told := "", false, -1, -1, false
	ok := eachMember(raw, 0, func(key []byte, at int) bool {
		switch string(key) {
		case "type":
			typ = plainString(raw, at)
		case "isMeta":
			meta = bytes.HasPrefix(raw[at:], []byte("true"))
		case "message":
			message = at
		case "timestamp":
			stamp = at
		case "attachment":
			eachMember(raw, at, func(key []byte, at int) bool {
				if string(key) != "type" {
					return true
				}
				t := plainString(raw, at)
				told = t == "goal_status" || t == "session_cron_carry"
				return false
			})
		}
		return true
	})
	if ok {
		// The person's own words, not a command's echo or a reminder.
		if typ == "user" && !meta && message >= 0 && ownWords(raw, message) {
			s.promptAt = stampTime(raw, stamp, s.now)
		}
		if !(told && typ == "attachment") && (message < 0 || !ourCalls(s, raw, message)) {
			return
		}
	}
	if line, ok := parseJSON(raw); ok {
		foldClaudeParsed(s, line, get(line, "type"))
	}
}

// stampTime is lineTime of a line whose timestamp is at i, -1 for none.
func stampTime(b []byte, i int, now func() float64) float64 {
	if i >= 0 {
		if t, ok := parseISODate(plainString(b, i)); ok {
			return t
		}
	}
	return now()
}

// ownWords reports whether the text of the message at i, trimmed, is there
// and starts with anything but a "<".
func ownWords(b []byte, i int) bool {
	said := false
	eachMember(b, i, func(key []byte, at int) bool {
		if string(key) != "content" {
			return true
		}
		if b[at] == '"' {
			_, said = firstLetter(b, at)
			return false
		}
		eachItem(b, at, func(i int) bool {
			begun := false
			eachMember(b, i, func(key []byte, at int) bool {
				if string(key) != "text" {
					return true
				}
				if b[at] == '"' {
					begun, said = firstLetter(b, at)
				}
				return false
			})
			return !begun // the first part with words in it tells
		})
		return false
	})
	return said
}

// firstLetter reports whether the string at i has anything but white space
// in it, and whether that starts with something else than a "<".
func firstLetter(b []byte, i int) (begun, own bool) {
	for k := i + 1; k < len(b); k++ {
		switch c := b[k]; {
		case c == ' ':
		case c == '"':
			return false, false
		case c == '\\' && k+1 < len(b) && (b[k+1] == 'n' || b[k+1] == 't' || b[k+1] == 'r'):
			k++
		case c == '\\' || c >= 0x80:
			// An escape, or perhaps one of the wide spaces.
			end := skipString(b, i+1)
			if end < 0 {
				return false, false
			}
			v, _ := parseJSON(b[i:end])
			text, _ := v.(string)
			text = trimStart(text)
			return text != "", text != "" && text[0] != '<'
		default:
			return true, c != '<'
		}
	}
	return false, false
}

// ourCalls reports whether the message at i holds a call foldClaudeParsed
// takes in, or the result of one that is waited for.
func ourCalls(s *claudeState, b []byte, i int) bool {
	ours := false
	eachMember(b, i, func(key []byte, at int) bool {
		if string(key) != "content" {
			return true
		}
		eachItem(b, at, func(i int) bool {
			typ, name, result := "", "", ""
			eachMember(b, i, func(key []byte, at int) bool {
				switch string(key) {
				case "type":
					typ = plainString(b, at)
				case "name":
					name = plainString(b, at)
				case "tool_use_id":
					result = plainString(b, at)
				}
				return typ == "" || typ == "tool_use" && name == "" || typ == "tool_result" && result == ""
			})
			switch typ {
			case "tool_use":
				ours = name == "ScheduleWakeup" || name == "CronCreate" || name == "CronDelete"
			case "tool_result":
				_, ours = s.pending[result]
			}
			return !ours
		})
		return false
	})
	return ours
}

// foldClaudeParsed folds a line's goal, carry or calls into the state.
func foldClaudeParsed(s *claudeState, line, typ any) {
	a := get(line, "attachment")
	if typ == "attachment" && is(a, "type", "goal_status") {
		at := lineTime(line, s.now)
		condition, _ := get(a, "condition").(string)
		reason, _ := get(a, "reason").(string)
		met, failed, sentinel := get(a, "met") == true, get(a, "failed") == true, get(a, "sentinel") == true
		if met || failed || condition == "" {
			// /goal clear writes a sentinel with met: true: no outcome to show.
			s.goalEnded = nil
			if condition != "" && !sentinel {
				g := &OngoingGoal{Objective: condition, Status: "met", Since: at, At: at, Checks: 1, Last: &GoalCheck{At: at, Met: met, Reason: reason}, Earlier: []GoalCheck{}}
				if failed {
					g.Status = "failed"
				}
				if sameStr(s.goal, condition) {
					if s.goalSince != nil {
						g.Since = *s.goalSince
					}
					g.Checks = s.goalCount + 1
					for i := len(s.goalChecks) - 1; i >= 0 && len(g.Earlier) < 4; i-- {
						g.Earlier = append(g.Earlier, s.goalChecks[i])
					}
				}
				s.goalEnded = g
			}
			s.goal = nil
		} else {
			if !sameStr(s.goal, condition) {
				s.goalSince = refOf(at)
				s.goalChecks = nil
				s.goalCount = 0
			}
			s.goal = refOf(condition)
			s.goalEnded = nil
			if !sentinel {
				s.goalCount++
				s.goalChecks = append(s.goalChecks, GoalCheck{At: at, Reason: reason})
				if len(s.goalChecks) > 5 {
					s.goalChecks = append([]GoalCheck(nil), s.goalChecks[len(s.goalChecks)-5:]...)
				}
			}
		}
		s.goalAt = at
		return
	}
	if typ == "attachment" && is(a, "type", "session_cron_carry") {
		at := lineTime(line, s.now)
		s.crons, s.cronOrder = map[string]cronJob{}, nil
		tasks, _ := get(a, "tasks").([]any)
		for _, t := range tasks {
			id, ok := get(t, "id").(string)
			if !ok {
				continue
			}
			j := cronJob{at: at, recurring: get(t, "recurring") == true, cron: strOf(get(t, "cron")), prompt: strOf(get(t, "prompt"))}
			if c := msOf(get(t, "createdAt")); c != nil {
				j.at = *c
			}
			s.setCron(id, j)
		}
		s.wakeupDue = msOf(get(get(a, "wakeup"), "scheduledFor"))
		s.wakeupCall = nil
		return
	}
	content, ok := get(get(line, "message"), "content").([]any)
	if !ok {
		return
	}
	at := lineTime(line, s.now)
	for _, b := range content {
		btype := get(b, "type")
		if id, ok := get(b, "id").(string); ok && btype == "tool_use" {
			input := get(b, "input")
			switch get(b, "name") {
			case "ScheduleWakeup":
				if get(input, "stop") == true {
					s.wakeupDue, s.wakeupCall = nil, nil
				} else {
					delay := jsNumber(get(input, "delaySeconds"))
					if math.IsNaN(delay) || math.IsInf(delay, 0) {
						delay = 0
					}
					wait := math.Min(math.Max(delay, 60)*1000, wakeupMaxMs)
					// A wakeup while none is pending starts the loop's count
					// over (a round may take a while before it schedules the next).
					if s.wakeupDue == nil || at > *s.wakeupDue+loopRoundMaxMs || s.wakeupRuns == 0 {
						s.wakeupRuns = 0
						s.wakeupSince = refOf(at)
					}
					s.wakeupRuns++
					s.wakeupLast = refOf(at)
					s.wakeupEvery = refOf(wait / 1000)
					if p, ok := get(input, "prompt").(string); ok {
						s.wakeupPrompt = p
					}
					s.wakeupDue = refOf(at + wait)
					s.wakeupCall = refOf(id)
				}
				s.pending[id] = pendingCall{name: "ScheduleWakeup", at: at}
			case "CronCreate":
				s.pending[id] = pendingCall{name: "CronCreate", at: at, cron: strOf(get(input, "cron")), prompt: strOf(get(input, "prompt"))}
			case "CronDelete":
				if job, ok := get(input, "id").(string); ok {
					s.pending[id] = pendingCall{name: "CronDelete", at: at, jobID: job}
				}
			}
			continue
		}
		useID, ok := get(b, "tool_use_id").(string)
		if btype != "tool_result" || !ok {
			continue
		}
		call, ok := s.pending[useID]
		if !ok {
			continue
		}
		delete(s.pending, useID)
		failed := get(b, "is_error") == true
		switch call.name {
		case "ScheduleWakeup":
			if failed && sameStr(s.wakeupCall, useID) {
				s.wakeupDue, s.wakeupCall = nil, nil
			}
		case "CronCreate":
			if failed {
				continue
			}
			if m := reScheduled.FindStringSubmatch(contentText(get(b, "content"))); m != nil {
				s.setCron(strings.TrimSuffix(m[2], "."), cronJob{at: call.at, recurring: m[1] == "recurring job", cron: nonEmpty(call.cron), prompt: nonEmpty(call.prompt)})
			}
		case "CronDelete":
			if !failed && call.jobID != "" {
				s.deleteCron(call.jobID)
			}
		}
	}
}

// nonEmpty is `...(call.cron ? { cron: call.cron } : {})`.
func nonEmpty(p *string) *string {
	if p == nil || *p == "" {
		return nil
	}
	return p
}

// jsNumber is Number(v) for a JSON value.
func jsNumber(v any) float64 {
	if v == nil {
		return math.NaN() // Number(undefined); a null comes out the same here
	}
	return jsonx.ToNumber(v)
}

func (j cronJob) live(now float64) bool {
	limit := float64(CronOneShotMs)
	if j.recurring {
		limit = CronRecurringMaxMs
	}
	return now-j.at < limit
}

// claudeOngoing is what a Claude Code transcript still has coming.
func claudeOngoing(s *claudeState, now float64) string {
	if s.goal != nil && *s.goal != "" && now-s.goalAt < GoalStaleMs {
		return OngoingGoalWork
	}
	if s.wakeupDue != nil && now < *s.wakeupDue+wakeupSlackMs {
		return OngoingLoopWork
	}
	for _, id := range s.cronOrder {
		if s.crons[id].live(now) {
			return OngoingLoopWork
		}
	}
	return ""
}

// CronNext is cronNext: when a cron expression next fires after now, in
// local time; false when it can't be read.
func CronNext(expr string, now float64) (float64, bool) {
	c, err := croner.Parse(expr, "")
	if err != nil {
		return 0, false
	}
	t, ok := c.Next(time.UnixMilli(int64(now)))
	if !ok {
		return 0, false
	}
	return float64(t.UnixMilli()), true
}

// claudeDetail is what a Claude Code transcript's goal and loop are.
func claudeDetail(s *claudeState, now float64) OngoingDetail {
	var d OngoingDetail
	if s.goal != nil && *s.goal != "" && now-s.goalAt < GoalStaleMs {
		g := &OngoingGoal{Objective: *s.goal, Status: "active", Since: s.goalAt, At: s.goalAt, Checks: s.goalCount, Earlier: []GoalCheck{}}
		if s.goalSince != nil {
			g.Since = *s.goalSince
		}
		if n := len(s.goalChecks); n > 0 {
			last := s.goalChecks[n-1]
			g.Last = &last
			for i := n - 2; i >= 0 && len(g.Earlier) < 4; i-- {
				g.Earlier = append(g.Earlier, s.goalChecks[i])
			}
		}
		d.Goal = g
	} else if e := s.goalEnded; e != nil && now-e.At < GoalEndedShownMs && !(s.promptAt > e.At) {
		d.Goal = e
	}
	if s.wakeupDue != nil && now < *s.wakeupDue+wakeupSlackMs {
		l := &OngoingLoop{Prompt: s.wakeupPrompt, Every: s.wakeupEvery, Next: refOf(*s.wakeupDue), Runs: s.wakeupRuns, Since: *s.wakeupDue, Last: s.wakeupLast}
		if s.wakeupSince != nil {
			l.Since = *s.wakeupSince
		}
		d.Loop = l
	} else {
		var newest *cronJob
		for _, id := range s.cronOrder {
			if j := s.crons[id]; j.live(now) && (newest == nil || j.at > newest.at) {
				newest = &j
			}
		}
		if newest != nil {
			l := &OngoingLoop{Cron: newest.cron, Since: newest.at}
			if newest.prompt != nil {
				l.Prompt = *newest.prompt
			}
			if newest.cron != nil {
				if t, ok := CronNext(*newest.cron, now); ok {
					l.Next = &t
				}
			}
			d.Loop = l
		}
	}
	return d
}

// codexShown: a Codex goal still going, or done a moment ago.
func codexShown(g *OngoingGoal, now float64) bool {
	if g.Status == "complete" {
		return now-g.At < codexCompleteShownMs
	}
	return now-g.At < GoalStaleMs
}

// foldCodexLine folds one Codex rollout line into the state
// (thread_goal_updated).
func foldCodexLine(s *codexState, raw []byte) {
	if !bytes.Contains(raw, threadGoalMark) {
		return
	}
	line, ok := parseJSON(raw)
	if !ok {
		return
	}
	payload := get(line, "payload")
	if get(payload, "type") != "thread_goal_updated" {
		return
	}
	goal := get(payload, "goal")
	s.status = strOf(get(goal, "status"))
	s.objective = strOf(get(goal, "objective"))
	s.at = lineTime(line, s.now)
}

// foldPiLine folds one omp session line into the state. omp's goal mode
// writes a mode_change entry each time the goal is set, paused, resumed,
// met or dropped: {type:"mode_change", timestamp, mode:"goal"|"goal_paused"|
// "none"…, data:{goal:{objective, status, tokensUsed, …, createdAt,
// updatedAt}}}. While the mode is goal and the goal active, omp starts the
// next round by itself a moment after one ends.
func foldPiLine(s *piState, raw []byte) {
	if !bytes.Contains(raw, modeChangeMark) {
		return
	}
	line, ok := parseJSON(raw)
	if !ok || get(line, "type") != "mode_change" {
		return
	}
	s.mode = strOf(get(line, "mode"))
	at := lineTime(line, s.now)
	g := get(get(line, "data"), "goal")
	switch {
	case isObj(g):
		goal := &OngoingGoal{Status: "active", Since: at, At: at, Earlier: []GoalCheck{}, Budget: true}
		if v, ok := get(g, "objective").(string); ok {
			goal.Objective = v
		}
		if v, ok := get(g, "status").(string); ok {
			goal.Status = v
		}
		if t := msOf(get(g, "createdAt")); t != nil {
			goal.Since = *t
		}
		if t := msOf(get(g, "updatedAt")); t != nil && *t > at {
			goal.At = *t
		}
		if v, ok := get(g, "tokenBudget").(float64); ok {
			goal.TokenBudget = &v
		}
		if v, ok := get(g, "tokensUsed").(float64); ok {
			goal.TokensUsed = v
		}
		if v, ok := get(g, "timeUsedSeconds").(float64); ok {
			goal.TimeUsedSeconds = v
		}
		s.goal = goal
	case s.goal != nil && !sameStr(s.mode, "goal"):
		// Out of goal mode with no goal said: the one there was no longer runs.
		goal := *s.goal
		if goal.Status == "active" {
			goal.Status = "paused"
		}
		goal.At = at
		s.goal = &goal
	}
}

// piOngoing: an omp session's goal goes on (goal mode, the goal active,
// not stale).
func piOngoing(s *piState, now float64) bool {
	return sameStr(s.mode, "goal") && s.goal != nil && s.goal.Status == "active" && now-s.goal.At < GoalStaleMs
}

// PiGoalGapMs: how long after its transcript was last written an omp pane
// in an ongoing goal is still taken as between two rounds. omp starts the
// next round 800ms after one ends, but holds it back when the round before
// made no progress or something waits in the composer, and then writes
// nothing.
const PiGoalGapMs = 30_000

// PiGoalBetweenRounds is piGoalBetweenRounds: an omp (or pi) pane herdr
// calls done is only between two rounds of its goal, which goes on, and
// the transcript was written to a moment ago. The chat isn't settled then,
// and its end of round isn't "Finished" (X: @Orz_C).
func PiGoalBetweenRounds(goalGoesOn bool, writtenAt, now float64) bool {
	return goalGoesOn && now-writtenAt < PiGoalGapMs
}

// OngoingKind is ongoingKind: the transcript format whose goal or loop
// OngoingScan reads for an agent; pi and omp write the same one. "": none.
func OngoingKind(agent string) string {
	switch agent {
	case Claude, Codex:
		return agent
	case Pi, "omp":
		return Pi
	}
	return ""
}

// codexGoalRow reads the thread's row of <home>/goals_1.sqlite; ok false
// when that database can't be read (undefined), row nil when the thread
// has none.
func codexGoalRow(home, threadID, cols string) (row []any, ok bool) {
	file := filepath.Join(home, "goals_1.sqlite")
	if _, err := os.Stat(file); err != nil {
		return nil, false
	}
	db, err := store.OpenReadOnly(file)
	if err != nil {
		return nil, false
	}
	defer db.Close()
	ctx := context.Background()
	c, err := db.Conn(ctx)
	if err != nil {
		return nil, false
	}
	defer c.Close()
	if _, err := c.ExecContext(ctx, "PRAGMA busy_timeout = 5000"); err != nil {
		return nil, false
	}
	rows, err := c.QueryContext(ctx, "SELECT "+cols+" FROM thread_goals WHERE thread_id = ?", threadID)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	if !rows.Next() {
		if rows.Err() != nil {
			return nil, false
		}
		return nil, true
	}
	n := strings.Count(cols, ",") + 1
	row = make([]any, n)
	ptrs := make([]any, n)
	for i := range row {
		ptrs[i] = &row[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, false
	}
	return row, true
}

// sqlNumber is Number(v) of a column better-sqlite3 gives.
func sqlNumber(v any) float64 {
	switch x := v.(type) {
	case int64:
		return float64(x)
	case float64:
		return x
	case string:
		return jsonx.ToNumber(x)
	case []byte:
		return jsonx.ToNumber(string(x))
	case nil:
		return 0
	}
	return math.NaN()
}

// orZero is `Number(v) || 0`.
func orZero(f float64) float64 {
	if math.IsNaN(f) {
		return 0
	}
	return f
}

// CodexGoalStatus is codexGoalStatus: a Codex thread's goal (its status,
// when it last changed); ok false when the database can't be read, found
// false when the thread has no goal.
func CodexGoalStatus(home, threadID string) (status string, at float64, found, ok bool) {
	row, ok := codexGoalRow(home, threadID, "status, updated_at_ms")
	if !ok {
		return "", 0, false, false
	}
	if row == nil {
		return "", 0, false, true
	}
	st, isStr := row[0].(string)
	if !isStr {
		return "", 0, false, true
	}
	return st, orZero(sqlNumber(row[1])), true, true
}

// codexGoal is a Codex thread's whole goal row; ok false when the database
// can't be read.
func codexGoal(home, threadID string) (*OngoingGoal, bool) {
	row, ok := codexGoalRow(home, threadID, "objective, status, token_budget, tokens_used, time_used_seconds, created_at_ms, updated_at_ms")
	if !ok {
		return nil, false
	}
	if row == nil {
		return nil, true
	}
	st, isStr := row[1].(string)
	if !isStr {
		return nil, true
	}
	n := func(v any) float64 {
		if f, ok := v.(float64); ok && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f
		}
		return orZero(sqlNumber(v))
	}
	objective, _ := row[0].(string)
	g := &OngoingGoal{Objective: objective, Status: st, Since: n(row[5]), At: n(row[6]), Earlier: []GoalCheck{}, Budget: true, TokensUsed: n(row[3]), TimeUsedSeconds: n(row[4])}
	if row[2] != nil {
		g.TokenBudget = refOf(n(row[2]))
	}
	return g, true
}

// CodexHomeOf is codexHomeOf: the Codex home a rollout lies in
// (<home>/sessions/YYYY/MM/DD/rollout-….jsonl), "" when it isn't in one.
func CodexHomeOf(rollout string) string {
	abs, err := filepath.Abs(rollout)
	if err != nil {
		return ""
	}
	sep := string(filepath.Separator)
	parts := strings.Split(abs, sep)
	i := -1
	for k := len(parts) - 1; k >= 0; k-- {
		if parts[k] == "sessions" {
			i = k
			break
		}
	}
	if i <= 0 || len(parts)-i != 5 {
		return ""
	}
	if home := strings.Join(parts[:i], sep); home != "" {
		return home
	}
	return sep
}

// OngoingScan reads transcripts for loops and goals, each from where it was
// left: a session file only grows, so a sweep reads only what was added.
type OngoingScan struct {
	// Now is Date.now (nil: the clock).
	Now    func() float64
	claude *lineScans[*claudeState]
	codex  *lineScans[*codexState]
	agy    *lineScans[*agyState]
	pi     *lineScans[*piState]
}

// NewOngoingScan is new OngoingScan().
func NewOngoingScan(now func() float64) *OngoingScan {
	if now == nil {
		now = func() float64 { return float64(time.Now().UnixMilli()) }
	}
	o := &OngoingScan{Now: now}
	o.claude = newLineScans(func() *claudeState {
		return &claudeState{now: now, crons: map[string]cronJob{}, pending: map[string]pendingCall{}}
	}, func(s *claudeState, line []byte, _ int64) {
		if claudeWants(s, line) {
			foldClaudeLine(s, line)
		}
	})
	o.codex = newLineScans(func() *codexState { return &codexState{now: now} }, func(s *codexState, line []byte, _ int64) {
		foldCodexLine(s, line)
	})
	o.agy = newLineScans(func() *agyState { return &agyState{now: now, crons: map[string]*AgyCron{}} }, func(s *agyState, line []byte, _ int64) {
		if agyWants(line) {
			foldAgyLine(s, line)
		}
	})
	o.pi = newLineScans(func() *piState { return &piState{now: now} }, func(s *piState, line []byte, _ int64) {
		foldPiLine(s, line)
	})
	start := func(f *os.File, sz int64) int64 {
		if sz > skipOldOver {
			return RecentStart(f, sz, ongoingLookbackMs)
		}
		return 0
	}
	o.claude.startAt, o.codex.startAt, o.agy.startAt, o.pi.startAt = start, start, start, start
	// Codex says its goal in a database, and agy rewinds a file in place.
	o.claude.keep, o.pi.keep = keepClaude(now), keepPi(now)
	return o
}

// maxOngoingScans is how many transcripts' loop and goal scans each agent
// kind keeps: above the chats asked about every round (/api/herdr/ongoing
// walks every pane, sleeping chats too; HQ has ~120 pi and omp ones), or
// each round reads them all again. A scan's state is a few fields.
const maxOngoingScans = 512

// Of is a chat's ongoing work ("goal", "loop" or ""): agent is the pane's,
// file its transcript, sessionID the agent's id.
func (o *OngoingScan) Of(agent, file, sessionID string, now float64) string {
	switch agent {
	case Claude:
		work := ""
		o.claude.scan(file, func(s *claudeState) { work = claudeOngoing(s, now) })
		o.claude.trim(maxOngoingScans)
		return work
	case Codex:
		// Codex counts the goal's time while it works, so a running goal's row moves.
		active := func(status string, at float64) bool { return status == "active" && now-at < GoalStaleMs }
		if home := CodexHomeOf(file); home != "" {
			if st, at, found, ok := CodexGoalStatus(home, sessionID); ok {
				if found && active(st, at) {
					return OngoingGoalWork
				}
				return ""
			}
		}
		work := ""
		o.codex.scan(file, func(s *codexState) {
			if s.status != nil && active(*s.status, s.at) {
				work = OngoingGoalWork
			}
		})
		o.codex.trim(maxOngoingScans)
		return work
	case Pi, "omp":
		work := ""
		o.pi.scan(file, func(s *piState) {
			if piOngoing(s, now) {
				work = OngoingGoalWork
			}
		})
		o.pi.trim(maxOngoingScans)
		return work
	}
	return ""
}

// Detail is a chat's goal and loop in full, for its Goal chip; nil when it
// has neither.
func (o *OngoingScan) Detail(agent, file, sessionID string, now float64) *OngoingDetail {
	var d *OngoingDetail
	switch agent {
	case Claude:
		o.claude.scan(file, func(s *claudeState) {
			got := claudeDetail(s, now)
			d = &got
		})
		o.claude.trim(maxOngoingScans)
	case Codex:
		var goal *OngoingGoal
		ok := false
		if home := CodexHomeOf(file); home != "" {
			goal, ok = codexGoal(home, sessionID)
		}
		if !ok {
			o.codex.scan(file, func(s *codexState) {
				if s.status != nil && *s.status != "" {
					goal = &OngoingGoal{Status: *s.status, Since: s.at, At: s.at, Earlier: []GoalCheck{}}
					if s.objective != nil {
						goal.Objective = *s.objective
					}
				}
			})
			o.codex.trim(maxOngoingScans)
		}
		d = &OngoingDetail{}
		if goal != nil && codexShown(goal, now) {
			d.Goal = goal
		}
	case Pi, "omp":
		d = &OngoingDetail{}
		o.pi.scan(file, func(s *piState) {
			if s.goal != nil && codexShown(s.goal, now) {
				g := *s.goal
				d.Goal = &g
			}
		})
		o.pi.trim(maxOngoingScans)
	}
	if d == nil || d.Goal == nil && d.Loop == nil {
		return nil
	}
	return d
}

// OfWhole is ofWhole: the same as Of, for the sleep sweep. While a long
// transcript is still being read it waits for it, so a loop not yet read
// is never taken for none.
func (o *OngoingScan) OfWhole(agent, file, sessionID string) string {
	work := o.Of(agent, file, sessionID, o.Now())
	reading := o.claude.readingOf(file)
	if reading == nil {
		reading = o.codex.readingOf(file)
	}
	if reading == nil {
		reading = o.pi.readingOf(file)
	}
	if reading == nil {
		return work
	}
	<-reading
	return o.Of(agent, file, sessionID, o.Now())
}

// readingOf is the file's scan's reading: closed when its background read
// is over; nil when none is going on.
func (c *lineScans[S]) readingOf(file string) chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.m[file]; s != nil {
		return s.reading
	}
	return nil
}
