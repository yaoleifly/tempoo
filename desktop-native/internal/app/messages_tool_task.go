package app

// The Task tool card (TaskToolBlock) and the subagent transcripts it shows
// (useSubagentMessages, buildAcpSubagentMessages), plus the "N background
// agents running" label under a finished reply.

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var (
	msgIcBot         = lucide(`<path d="M12 8V4H8"/><rect width="16" height="12" x="4" y="8" rx="2"/><path d="M2 14h2"/><path d="M20 14h2"/><path d="M15 13v2"/><path d="M9 13v2"/>`)
	msgIcCircleCheck = lucide(`<circle cx="12" cy="12" r="10"/><path d="m9 12 2 2 4-4"/>`)
)

// msgSubRun is one subagent run: its transcript and where it belongs.
type msgSubRun struct {
	key, taskID, parentToolCallID, parentMessageID, threadID string
	model, effort                                            string // what the run got

	acc       *api.Accumulator
	streaming bool
	ended     bool // its completed frame came: a late snapshot does not start it again
}

// stuck: the run is being written, but its frames cannot be added, because
// the part of the stream before them is missing.
func (r *msgSubRun) stuck() bool {
	return r.streaming && r.acc != nil && (r.acc.Waiting() || r.acc.HasGap())
}

// msgSubKeyTime is the timestamp a run id ends with (subagent-<task>-<ts>).
func msgSubKeyTime(key string) int64 {
	i := strings.LastIndexByte(key, '-')
	n, _ := strconv.ParseInt(key[i+1:], 10, 64)
	return n
}

type msgSubEvent struct {
	Context      api.MsgSubagentContext `json:"context"`
	Message      *api.UIMessage         `json:"message"`
	Deltas       []api.Delta            `json:"deltas"`
	FinalMessage *api.UIMessage         `json:"finalMessage"`
}

func (s *msgToolStore) subRun(ctx api.MsgSubagentContext) *msgSubRun {
	r := s.subs[ctx.SubagentMessageID]
	if r == nil {
		r = &msgSubRun{key: ctx.SubagentMessageID,
			acc: api.NewAccumulator(api.Message{ID: ctx.SubagentMessageID, ThreadID: ctx.ThreadID,
				Message: api.UIMessage{ID: ctx.SubagentMessageID, Role: "assistant"}})}
		s.subs[r.key] = r
	}
	if ctx.TaskID != "" {
		r.taskID = ctx.TaskID
	}
	if ctx.ParentToolCallID != "" {
		r.parentToolCallID = ctx.ParentToolCallID
	}
	if ctx.ParentMessageID != "" {
		r.parentMessageID = ctx.ParentMessageID
	}
	if ctx.ThreadID != "" {
		r.threadID = ctx.ThreadID
	}
	if ctx.Model != "" {
		r.model = ctx.Model
	}
	if ctx.ReasoningEffort != "" {
		r.effort = ctx.ReasoningEffort
	}
	return r
}

// msgSubHasRunning reports whether threadID currently has at least one active
// streaming subagent run (foreground or background).
func (a *App) msgSubHasRunning(threadID string) bool {
	if threadID == "" {
		return false
	}
	s := a.msgToolsPeek()
	if s == nil {
		return false
	}
	if s.subSnap[threadID] {
		return true
	}
	for _, r := range s.subs {
		if r.streaming && r.threadID == threadID {
			return true
		}
	}
	return false
}

// msgSubHasAnyRunning reports whether any thread currently has an active
// streaming subagent run.
func (a *App) msgSubHasAnyRunning() bool {
	s := a.msgToolsPeek()
	if s == nil {
		return false
	}
	if len(s.subSnap) > 0 {
		return true
	}
	for _, r := range s.subs {
		if r.streaming && r.threadID != "" {
			return true
		}
	}
	return false
}

// msgSubApplySnapshot syncs the connect-time generating_snapshot's live
// subagent thread IDs, hydrating their live runs and settling any previously
// streaming threads that are no longer reported live.
func (a *App) msgSubApplySnapshot(subagentThreads []string) {
	s := a.msgToolsPeek()
	if len(subagentThreads) == 0 && (s == nil || (len(s.subSnap) == 0 && !a.msgSubHasAnyRunning())) {
		return
	}
	s = a.msgTools()
	next := make(map[string]bool, len(subagentThreads))
	for _, id := range subagentThreads {
		if id != "" {
			next[id] = true
		}
	}
	s.subSnap = next
	for id := range next {
		a.msgSubFetchLive(id, false)
	}
	// Re-check any previously streaming thread not listed in next so stale
	// runs from before a reconnect clear cleanly (without dropping live runs
	// on older servers that don't include subagents in generating_snapshot).
	seen := map[string]bool{}
	for _, r := range s.subs {
		if r.streaming && r.threadID != "" && !next[r.threadID] && !seen[r.threadID] {
			seen[r.threadID] = true
			a.msgSubSettle(r.threadID)
		}
	}
	a.sb.gtdRev++
	a.sbTouch()
	a.ux22AwakeSync()
}

// msgSubOnEvent folds the subagent_message_* frames into their runs. A
// delta for a run this client never saw start asks for the live snapshot.
func (a *App) msgSubOnEvent(typ string, data json.RawMessage) {
	var ev msgSubEvent
	if json.Unmarshal(data, &ev) == nil {
		a.msgSubApply(typ, ev)
	}
}

func (a *App) msgSubApply(typ string, ev msgSubEvent) {
	if ev.Context.SubagentMessageID == "" {
		return
	}
	s := a.msgTools()
	tid := ev.Context.ThreadID
	if existing := s.subs[ev.Context.SubagentMessageID]; tid == "" && existing != nil {
		tid = existing.threadID
	}
	wasRunning := a.msgSubHasRunning(tid)
	_, known := s.subs[ev.Context.SubagentMessageID]
	r := s.subRun(ev.Context)
	if tid == "" {
		tid = r.threadID
	}
	switch typ {
	case "subagent_message_added":
		if ev.Message != nil {
			r.acc.MergeSnapshot(api.Message{ID: r.key, ThreadID: r.threadID, Message: *ev.Message})
		}
		r.streaming, r.ended = true, false
	case "subagent_message_delta":
		if !known && a.client != nil {
			r.acc.AwaitBase()
		}
		r.streaming, r.ended = true, false
		r.acc.Apply(ev.Deltas)
		if r.stuck() {
			a.msgSubFetchLive(r.threadID, true)
		}
	case "subagent_message_completed":
		r.acc.Apply(ev.Deltas)
		if ev.FinalMessage != nil {
			final := api.Message{ID: r.key, ThreadID: r.threadID, Message: *ev.FinalMessage}
			if r.acc.Waiting() || r.acc.HasGap() {
				r.acc = api.NewAccumulator(final) // nothing here is worth merging
			} else {
				r.acc.MergeSnapshot(final)
			}
		}
		r.acc.Finalize()
		r.streaming, r.ended = false, true
		if tid != "" {
			still := false
			for _, other := range s.subs {
				if other.streaming && other.threadID == tid {
					still = true
					break
				}
			}
			if !still {
				if s.subSnap[tid] && !known && a.client != nil {
					a.msgSubFetchLive(tid, false)
				} else {
					delete(s.subSnap, tid)
				}
			}
		}
	}
	if a.msgSubHasRunning(tid) != wasRunning {
		a.sb.gtdRev++
		a.sbTouch()
		a.ux22AwakeSync()
	}
}

// msgSubEnsure loads a thread's persisted runs and its live snapshots the
// first time a card of it draws.
func (a *App) msgSubEnsure(threadID string) {
	s := a.msgTools()
	if threadID == "" || s.subLoaded[threadID] || a.client == nil {
		return
	}
	s.subLoaded[threadID] = true
	a.msgSubFetchRows(threadID)
	a.msgSubFetchLive(threadID, false)
}

// msgSubFetchRows takes a thread's persisted runs. The row of a run being
// written lags its stream and has no sequence, so frames wait for the live
// snapshot; the row is shown until then.
func (a *App) msgSubFetchRows(threadID string) {
	s := a.msgTools()
	cl := a.client
	go func() {
		rows, err := cl.MsgSubagentMessages(a.ctx, threadID)
		if err != nil {
			return
		}
		a.update(func() {
			for i := range rows {
				row := &rows[i]
				key := row.Message.ID
				if key == "" {
					key = strings.TrimPrefix(row.ID, threadID+"--")
				}
				m := *row
				m.ID = key
				if old := s.subs[key]; old != nil && (old.streaming || old.ended) {
					if old.streaming {
						old.acc.Show(m)
					}
					continue
				}
				ctx := api.MsgSubagentContext{ThreadID: threadID, SubagentMessageID: key,
					TaskID: metaString(row, "subagentTaskId"), ParentMessageID: metaString(row, "subagentParentMessageId"),
					Model: metaString(row, "subagentModel"), ReasoningEffort: metaString(row, "subagentEffort")}
				if row.ParentToolCallID != nil {
					ctx.ParentToolCallID = *row.ParentToolCallID
				}
				r := s.subRun(ctx)
				r.acc = api.NewAccumulator(m)
				r.acc.AwaitBase()
				r.streaming = false
			}
		})
	}()
}

// msgSubRetry is how long a run whose stream has a hole waits before the
// next ask for its snapshot.
var msgSubRetry = 2 * time.Second

// msgSubFetchLive takes the runs still streaming, with the sequence each
// snapshot stands at. A frame that asks (quiet) does not while an ask is
// under way or due: as long as a run of the thread is stuck, the answer
// leads to the next one.
func (a *App) msgSubFetchLive(threadID string, quiet bool) {
	s := a.msgTools()
	if threadID == "" || a.client == nil || quiet && s.liveAsk[threadID] {
		return
	}
	s.liveAsk[threadID] = true
	cl := a.client
	go func() {
		live, err := cl.MsgLiveSubagents(a.ctx, threadID)
		a.update(func() {
			delete(s.liveAsk, threadID)
			wait := msgSubRetry
			if err != nil {
				wait *= 3
			} else {
				a.msgSubTakeLive(threadID, live)
			}
			a.msgSubUnstick(threadID, wait)
		})
	}()
}

// msgSubTakeLive bases the listed runs on their snapshots.
func (a *App) msgSubTakeLive(threadID string, live []api.MsgLiveSubagent) {
	s := a.msgTools()
	wasRunning := a.msgSubHasRunning(threadID)
	delete(s.subSnap, threadID)
	for _, l := range live {
		if l.Context.ThreadID == "" {
			l.Context.ThreadID = threadID
		}
		r := s.subRun(l.Context)
		if r.ended {
			continue // it ended while the answer was on its way
		}
		r.acc.Rebase(api.Message{ID: r.key, ThreadID: threadID, Message: l.Message}, l.LastSeq)
		r.streaming = true
	}
	if a.msgSubHasRunning(threadID) != wasRunning {
		a.sb.gtdRev++
		a.sbTouch()
		a.ux22AwakeSync()
	}
}

// msgSubUnstick asks again after wait, while a run of the thread is
// stuck. Until a snapshot helps, its card follows the stored copy: a server
// before 0.4.3042 can leave a run out of the live list.
func (a *App) msgSubUnstick(threadID string, wait time.Duration) {
	s := a.msgTools()
	stuck := false
	for _, r := range s.subs {
		if r.threadID == threadID && r.stuck() {
			stuck = true
			r.acc.AwaitBase()
		}
	}
	if !stuck || s.liveAsk[threadID] || a.ctx.Err() != nil {
		return
	}
	a.msgSubFetchRows(threadID)
	s.liveAsk[threadID] = true
	time.AfterFunc(wait, func() {
		a.update(func() {
			delete(s.liveAsk, threadID)
			for _, r := range s.subs {
				if r.threadID == threadID && r.stuck() {
					a.msgSubFetchLive(threadID, false)
					return
				}
			}
		})
	})
}

// msgSubSettle runs when a thread's reply ends: a run still marked
// streaming that the server no longer holds live was stopped or crashed
// without its completed frame, and stops streaming (Discord: iuengei: a
// stopped subagent kept showing Streaming). Background runs stay live on
// the server and keep streaming.
func (a *App) msgSubSettle(threadID string) {
	s := a.msgTools()
	if threadID == "" || a.client == nil {
		return
	}
	stale := s.subSnap[threadID]
	if !stale {
		for _, r := range s.subs {
			if r.streaming && r.threadID == threadID {
				stale = true
				break
			}
		}
	}
	if !stale {
		return
	}
	cl := a.client
	go func() {
		live, err := cl.MsgLiveSubagents(a.ctx, threadID)
		if err != nil {
			return
		}
		a.update(func() {
			wasRunning := a.msgSubHasRunning(threadID)
			msgSubSettleLive(s, threadID, live)
			if len(live) == 0 {
				delete(s.subSnap, threadID)
			}
			if a.msgSubHasRunning(threadID) != wasRunning {
				a.sb.gtdRev++
				a.sbTouch()
				a.ux22AwakeSync()
			}
		})
	}()
}

// msgSubSettleLive ends the thread's streaming runs absent from live.
func msgSubSettleLive(s *msgToolStore, threadID string, live []api.MsgLiveSubagent) {
	held := map[string]bool{}
	for _, l := range live {
		held[l.Context.SubagentMessageID] = true
	}
	for _, r := range s.subs {
		if r.streaming && r.threadID == threadID && !held[r.key] {
			r.acc.Finalize()
			r.streaming = false
		}
	}
}

// msgTaskRuns is collectTaskSubagentMessages: the runs whose parent call
// is this card, else the latest run of its task, oldest first.
func (a *App) msgTaskRuns(toolCallID, taskID string) []*msgSubRun {
	s := a.msgTools()
	var byCall, byTask []*msgSubRun
	for _, r := range s.subs {
		switch {
		case toolCallID != "" && r.parentToolCallID == toolCallID:
			byCall = append(byCall, r)
		case taskID != "" && r.taskID == taskID:
			byTask = append(byTask, r)
		}
	}
	sortRuns := func(rs []*msgSubRun) {
		sort.Slice(rs, func(i, j int) bool { return msgSubKeyTime(rs[i].key) < msgSubKeyTime(rs[j].key) })
	}
	if len(byCall) > 0 {
		sortRuns(byCall)
		return byCall
	}
	if len(byTask) > 0 {
		sortRuns(byTask)
		return byTask[len(byTask)-1:]
	}
	return nil
}

var msgAcpNames = map[string]string{"Terminal": "Bash", "Read File": "Read", "Write File": "Write", "Edit File": "Edit"}

// msgSubParts normalises a subagent transcript's tool parts: ACP names
// map to Alma's, and calls of a finished run are complete.
func msgSubParts(parts []api.Part, streaming bool) []api.Part {
	out := make([]api.Part, len(parts))
	copy(out, parts)
	for i := range out {
		pt := &out[i]
		if !pt.IsTool() {
			continue
		}
		if n, ok := msgAcpNames[msgToolName(pt)]; ok {
			if pt.Type == "dynamic-tool" {
				pt.ToolName = n
			} else {
				pt.Type = "tool-" + n
			}
		}
		if !streaming && (pt.State == "input-streaming" || pt.State == "input-available") {
			pt.State = "output-available"
		}
	}
	return out
}

// msgAcpChildren is buildAcpSubagentMessages: the tool parts of this
// message an ACP agent made under the Task call.
func msgAcpChildren(m *api.Message, callID string) []api.Part {
	var out []api.Part
	for i := range m.Message.Parts {
		pt := &m.Message.Parts[i]
		var parent string
		// n1: c1c2621d the subagent's text and thinking too
		if (pt.IsTool() || n1SubagentWords(pt)) && msgRawField(pt, "parentToolCallId", &parent) && parent == callID {
			out = append(out, *pt)
		}
	}
	return out
}

// msgIsLive reports whether m is the reply its thread is generating now.
func (a *App) msgIsLive(m *api.Message) bool {
	if !a.generating[m.ThreadID] {
		return false
	}
	ts := a.states[m.ThreadID]
	if ts == nil || ts.data == nil || len(ts.data.Messages) == 0 {
		return false
	}
	// n1: 93e4024b the live tail passes over pending steers
	return ts.data.Messages[n1LiveTailIndex(ts.data.Messages, true)].ID == m.ID
}

const msgTaskBgNote = "Agent started in background. Use TaskOutput to check results."

// msgTaskOutput reads a Task result: its text, an error, and the status
// a resumed task reports.
type msgTaskOutput struct {
	result, err, status, taskID string
	durationMs                  float64
}

func msgTaskResult(raw json.RawMessage) msgTaskOutput {
	var o msgTaskOutput
	if len(raw) == 0 {
		return o
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		o.result = str
		return o
	}
	blocks := func(arr []any) string {
		var b []string
		for _, it := range arr {
			m, _ := it.(map[string]any)
			t, _ := m["text"].(string)
			if t == "" || strings.HasPrefix(t, "agentId:") || strings.HasPrefix(t, "Async agent launched successfully") {
				continue
			}
			b = append(b, t)
		}
		return strings.Join(b, "\n\n")
	}
	var arr []any
	if json.Unmarshal(raw, &arr) == nil {
		o.result = blocks(arr)
		return o
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return o
	}
	for _, k := range []string{"result", "output", "message"} {
		if s, ok := m[k].(string); ok && s != "" {
			o.result = s
			break
		}
	}
	if o.result == "" {
		if arr, ok := m["content"].([]any); ok {
			o.result = blocks(arr)
		} else if s, ok := m["content"].(string); ok {
			o.result = s
		}
	}
	o.err = msgStr(m["error"])
	o.status, _ = m["status"].(string)
	o.taskID, _ = m["taskId"].(string)
	if o.taskID == "" {
		o.taskID, _ = m["task_id"].(string)
	}
	for _, k := range []string{"durationMs", "totalDurationMs", "duration_ms"} {
		if f, ok := m[k].(float64); ok && f > 0 {
			o.durationMs = f
			break
		}
	}
	return o
}

func msgSpin(c *ui.Context, size float32, fg ui.Color) {
	ic := ui.Icon(c, msgIcLoaderCircle).Size(size, size).TextColor(fg)
	ic.TransformOrigin(0.5, 0.5).Spinning("spin", time.Second)
}

func (a *App) msgTaskError(c *ui.Context, p *theme.Palette, e string) {
	ui.Column(c).Radius(radiusMd).Border(1, p.Destructive.Alpha(.4)).Background(p.Destructive.Alpha(.1)).Padding(9.75).Gap(3.25).Children(func() {
		ui.Text(c, i18n.T("taskTool.errorLabel", "Error")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Destructive)
		ui.Scroll(c).MaxHeight(195).Children(func() {
			ui.Text(c, e).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive).Selectable()
		})
	})
}

// msgSubTranscript draws one run as the reply itself is drawn: text as
// prose, tool groups as activity segments. The last run's trailing text
// is dropped when it is the result shown below.
func (a *App) msgSubTranscript(c *ui.Context, p *theme.Palette, m *api.Message, live, lastRun bool, result string, md *msgUIState) {
	defer a.msgPassFor(m)() // msg_pass.go
	d := a.msgDerive(m, live)
	for gi := range d.groups {
		g := &d.groups[gi]
		last := gi == len(d.groups)-1
		switch g.kind {
		case msgGroupActivity:
			a.msgActivity(c, p, m, g, live && last, live)
		case msgGroupText:
			pt := &m.Message.Parts[g.start]
			t := strings.TrimSpace(pt.Text)
			if t == "" || (lastRun && last && t == result) {
				continue
			}
			ui.Column(c.Key(fmt.Sprint(m.ID, g.start))).Children(func() {
				if live && last && pt.State != "done" {
					markdown.Stream(c, pt.Text, &md.prose)
				} else {
					markdown.View(c, pt.Text, &md.prose)
				}
			})
		case msgGroupTool:
			a.msgToolCard(c, p, m, &m.Message.Parts[g.start])
		}
	}
}

// msgBackgroundAgents is the "N background agents running" label: the
// runs still streaming under a reply that has finished.
func (a *App) msgBackgroundAgents(c *ui.Context, p *theme.Palette, m *api.Message) {
	calls := map[string]bool{}
	for i := range m.Message.Parts {
		if pt := &m.Message.Parts[i]; pt.IsTool() && msgToolName(pt) == "Task" {
			calls[pt.ToolCallID] = true
		}
	}
	if len(calls) == 0 {
		return
	}
	a.msgSubEnsure(m.ThreadID)
	n := 0
	for _, r := range a.msgTools().subs {
		if r.streaming && (r.parentMessageID == m.ID || calls[r.parentToolCallID]) {
			n++
		}
	}
	if n == 0 {
		return
	}
	ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(func() {
		msgSpin(c, 11.375, p.MutedForeground)
		ui.Text(c, msgPlural("chat.backgroundAgentsRunning", "{{count}} agent still running in the background · continues automatically when it finishes", "{{count}} agents still running in the background · continues automatically when they finish", n)).
			FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
	})
}
