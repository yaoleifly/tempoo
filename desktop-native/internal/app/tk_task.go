package app

// TaskToolBlock and TaskOutputToolBlock (src/components/ai-elements/
// task-tool.tsx): the subagent card with its working dot grid, the
// interrupted task's "Resume as New Run" button, and the live task-status
// poll that resolves a card whose snapshot was taken mid-run.

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	tkTaskPoll            = 2500 * time.Millisecond
	tkStaleRunning        = "Task is still running..."
	tkInterruptedText     = "Interrupted (app restarted)"
	tkInterruptedTaskText = "Process terminated on app restart"
	// tkStoppedText: a run stopped before it finished, its record and
	// transcript kept, so it resumes as well (Discord: iuengei).
	tkStoppedText = "Generation stopped"
	// tkAsyncLaunchGrace keeps a freshly started async subagent in Running while
	// its initial transcript poll / sidechain creation settles (Discord: tangcuyu).
	tkAsyncLaunchGrace = 2 * time.Minute
)

// NON_TERMINAL_TASK_STATUSES
func tkNonTerminal(s string) bool {
	switch s {
	case "created", "resumed", "running", "async_launched", "queued", "pending", "in_progress":
		return true
	}
	return false
}

func tkTerminalTaskStatus(s string) bool {
	switch s {
	case "completed", "failed", "error", "cancelled", "canceled", "killed", "stopped", "interrupted", "not_found":
		return true
	}
	return false
}

func tkHasAsyncLaunchText(s string) bool {
	return strings.HasPrefix(strings.TrimSpace(s), "Async agent launched")
}

// tkIsAsyncLaunchOutput reports whether a Task/Agent tool output payload itself
// indicates an async background launch (JSON string, ACP content blocks,
// {"isAsync":true}, or {"status":"async_launched"}). Explicit terminal status
// values always return false.
func tkIsAsyncLaunchOutput(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return false
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return tkHasAsyncLaunchText(str)
	}
	blocksLaunch := func(arr []any) bool {
		for _, it := range arr {
			m, ok := it.(map[string]any)
			if !ok {
				continue
			}
			if t, ok := m["text"].(string); ok && tkHasAsyncLaunchText(t) {
				return true
			}
			if c, ok := m["content"].(map[string]any); ok {
				if t, ok := c["text"].(string); ok && tkHasAsyncLaunchText(t) {
					return true
				}
			}
		}
		return false
	}
	var arr []any
	if json.Unmarshal(raw, &arr) == nil {
		return blocksLaunch(arr)
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	if st, _ := m["status"].(string); st != "" {
		if tkTerminalTaskStatus(st) {
			return false
		}
		if st == "async_launched" {
			return true
		}
	}
	if isAsync, _ := m["isAsync"].(bool); isAsync {
		return true
	}
	for _, k := range []string{"message", "result", "output"} {
		if s, ok := m[k].(string); ok && tkHasAsyncLaunchText(s) {
			return true
		}
	}
	if arr, ok := m["content"].([]any); ok {
		return blocksLaunch(arr)
	}
	if s, ok := m["content"].(string); ok && tkHasAsyncLaunchText(s) {
		return true
	}
	return false
}

// tkPartAsyncLaunched reports whether pt represents an ACP async background
// subagent launch via either the wire flag or its output payload.
func tkPartAsyncLaunched(pt *api.Part) bool {
	if pt == nil {
		return false
	}
	var flag bool
	if msgRawField(pt, "asyncAgentLaunched", &flag) && flag {
		return true
	}
	return tkIsAsyncLaunchOutput(pt.Output)
}

func (a *App) tkNoteAsyncLive(callID string) {
	if callID == "" {
		return
	}
	if a.tk.asyncLive == nil {
		a.tk.asyncLive = map[string]time.Time{}
	}
	a.tk.asyncLive[callID] = time.Now()
}

func (a *App) tkAsyncPendingFresh(m *api.Message, callID string, now time.Time) bool {
	if callID != "" && a.tk.asyncLive != nil {
		if seen, ok := a.tk.asyncLive[callID]; ok {
			d := now.Sub(seen)
			if d >= -time.Minute && d < tkAsyncLaunchGrace {
				return true
			}
		}
	}
	if m == nil {
		return false
	}
	for _, s := range []string{m.UpdatedAt, m.CreatedAt, m.Timestamp} {
		if s == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			d := now.Sub(t)
			return d >= -5*time.Minute && d < tkAsyncLaunchGrace
		}
	}
	return false
}

// tkSubRunRunning reports whether a polled ACP background subagent run is still
// active — either confirmed unfinished (even before its first output part
// arrives) or awaiting its initial poll while freshly launched.
func (a *App) tkSubRunRunning(m *api.Message, callID string, sr *tkSubRun, now time.Time) bool {
	if sr == nil {
		return false
	}
	if sr.run != nil {
		return !sr.run.Finished
	}
	return sr.polling && !sr.stopped && a.tkAsyncPendingFresh(m, callID, now)
}

var tkNotFoundRe = lazyre.New(`(?i)not found`)

type (
	tkTaskRotKey  struct{}
	tkTaskChevKey struct{}
	tkTaskOpenKey struct{}
	tkTaskBodyH   struct{}
	tkDotKey      struct{}
)

// tkTaskStatus is getTaskStatusInfo: a TaskOutput result's status fields.
type tkTaskStatus struct {
	status, taskID, updatedAt string
}

func tkTaskStatusInfo(raw json.RawMessage) *tkTaskStatus {
	raw = bytes.TrimSpace(raw)
	var m map[string]any
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &m) != nil {
		return nil
	}
	st, _ := m["status"].(string)
	if st == "" {
		return nil
	}
	id, _ := m["task_id"].(string)
	if id == "" {
		id, _ = m["taskId"].(string)
	}
	at, _ := m["updatedAt"].(string)
	return &tkTaskStatus{st, id, at}
}

// tkTaskOutputBlock is TaskOutputToolBlock: the same card titled
// "TaskOutput <id[:8]>", without a resume.
func (a *App) tkTaskOutputBlock(c *ui.Context, p *theme.Palette, m *api.Message, pt *api.Part) {
	desc := "TaskOutput"
	if id := strings.TrimSpace(msgStr(msgInput(pt)["task_id"])); id != "" {
		if len(id) > 8 {
			id = id[:8]
		}
		desc += " " + id
	}
	a.tkTaskBlock(c, p, m, pt, desc)
}

// tkTaskBlock is TaskToolBlock. descOverride set is the TaskOutput card,
// which has no resume, and a transcript only while it waits on its task.
func (a *App) tkTaskBlock(c *ui.Context, p *theme.Palette, m *api.Message, pt *api.Part, descOverride string) {
	isOutput := descOverride != ""
	s := a.msgTools()
	in := msgInput(pt)
	out := msgTaskResult(pt.Output)
	out.result = y1StripModelMarkers(out.result) // y1_origin.go
	messageStreaming := false
	if m != nil {
		a.msgSubEnsure(m.ThreadID)
		messageStreaming = a.msgIsLive(m)
	}
	// A TaskOutput still waiting on its task shows that task's run as it
	// streams, so the card is not blank until the result lands; once it
	// returns, the result alone (X: @qsx08148863).
	outputWaiting := isOutput && m != nil && messageStreaming &&
		(pt.State == "input-streaming" || pt.State == "input-available")
	desc := descOverride
	if desc == "" {
		if d, ok := in["description"].(string); ok {
			desc = d
		} else {
			desc = i18n.T("activity.taskFallback", "Task")
		}
	}
	agent := ""
	if id, _ := in["agent_id"].(string); strings.TrimSpace(id) != "" {
		agent = agFormatName(id)
	}
	asyncLaunched := tkPartAsyncLaunched(pt)
	if asyncLaunched && messageStreaming {
		a.tkNoteAsyncLive(pt.ToolCallID)
	}
	asyncRunning := asyncLaunched && messageStreaming

	// The transcript: subagent runs, else the ACP children in this message.
	type run struct {
		msg       api.Message
		streaming bool
	}
	var runs []run
	isStreaming, hasContent := false, false
	latestTask := ""
	runModel, runEffort := "", ""
	var startMs int64
	callID, taskID := pt.ToolCallID, out.taskID
	if isOutput {
		callID, taskID = "", strings.TrimSpace(msgStr(in["task_id"]))
	}
	if (!isOutput || outputWaiting && taskID != "") && m != nil {
		for _, r := range a.msgTaskRuns(callID, taskID) {
			if t := msgSubKeyTime(r.key); t > 0 && (startMs == 0 || t < startMs) {
				startMs = t
			}
			if r.taskID != "" {
				latestTask = r.taskID
			}
			if r.model != "" {
				runModel, runEffort = r.model, r.effort
			}
			parts := msgSubParts(r.acc.Msg.Message.Parts, r.streaming)
			isStreaming = isStreaming || r.streaming
			if len(parts) == 0 {
				continue
			}
			runs = append(runs, run{api.Message{ID: "sub:" + r.key, ThreadID: m.ThreadID,
				Message: api.UIMessage{ID: r.key, Role: "assistant", Parts: parts}}, r.streaming})
		}
		kids := msgAcpChildren(m, pt.ToolCallID)
		// A background subagent goes on after the turn's stream ends: once
		// it has, its transcript has what the stream left out (Discord:
		// Kotori0629). Keep it Running while the initial poll settles or
		// before the first output block arrives (Discord: tangcuyu).
		if !isOutput && len(runs) == 0 && asyncLaunched && !messageStreaming {
			sr := a.tkSubRunPoll(pt.ToolCallID, msgCreatedMs(m))
			if sr.run != nil && len(sr.run.Parts) > 0 {
				live := !sr.run.Finished
				runs = append(runs, run{api.Message{ID: "acp:" + pt.ToolCallID, ThreadID: m.ThreadID,
					Message: api.UIMessage{ID: "acp:" + pt.ToolCallID, Role: "assistant", Parts: msgSubParts(sr.run.Parts, live)}}, live})
				isStreaming = isStreaming || live
				kids = nil
			} else if a.tkSubRunRunning(m, pt.ToolCallID, sr, time.Now()) {
				asyncRunning = true
			}
		}
		if !isOutput && len(runs) == 0 && len(kids) > 0 {
			runs = append(runs, run{api.Message{ID: "acp:" + pt.ToolCallID, ThreadID: m.ThreadID,
				Message: api.UIMessage{ID: "acp:" + pt.ToolCallID, Role: "assistant", Parts: msgSubParts(kids, messageStreaming)}}, messageStreaming})
			isStreaming = isStreaming || messageStreaming
		}
		hasContent = len(runs) > 0
	}

	// Snapshot vs live status.
	var outTaskID string
	{
		var om map[string]any
		if json.Unmarshal(pt.Output, &om) == nil {
			if id, _ := om["taskId"].(string); strings.TrimSpace(id) != "" {
				outTaskID = strings.TrimSpace(id)
			}
		}
	}
	resumeTaskID := latestTask
	if resumeTaskID == "" {
		resumeTaskID = outTaskID
	}
	result, taskErr := out.result, ""
	if e, ok := tkOutputError(pt.Output); ok {
		taskErr = e
	}
	hideResult := result == msgTaskBgNote
	info := tkTaskStatusInfo(pt.Output)
	nonTerminal := info != nil && tkNonTerminal(info.status)
	var live *tkLive
	pollID := ""
	if nonTerminal && info.taskID != "" {
		live = a.tkLivePoll(info.taskID)
		if !live.stopped {
			pollID = info.taskID
		}
	}
	liveTerminal := live != nil && live.task != nil && !tkNonTerminal(live.task.Status)
	liveRunning := (pollID != "" && !liveTerminal) || (nonTerminal && info.taskID == "" && messageStreaming)
	displayResult, displayError := result, taskErr
	if nonTerminal {
		switch {
		case liveTerminal:
			displayResult, displayError = "", ""
			if r := live.task.Result; r != nil {
				displayResult, displayError = r.Result, r.Error
			}
		default:
			if result == tkStaleRunning {
				displayResult = ""
			}
			displayError = ""
		}
	}
	emptyLabel := func() string {
		var status, at string
		if nonTerminal && live != nil && live.task != nil {
			status, at = live.task.Status, live.task.UpdatedAt
		} else if info != nil {
			status, at = info.status, info.updatedAt
		}
		k, fb := "noOutput", "No output"
		switch {
		case status == "completed":
			k, fb = "statusCompletedNoOutput", "Task completed with no text output"
		case status == "failed":
			k, fb = "statusFailedNoDetail", "Task failed with no error details"
		case status == "not_found":
			k, fb = "statusNotFound", "Task not found — it may have been cleaned up"
		case status != "":
			k, fb = "statusStillRunning", "Task is still running"
		}
		label := i18n.T("chat.taskResume."+k, fb)
		if t, err := time.Parse(time.RFC3339Nano, at); at != "" && err == nil {
			label += " · " + fxSysTimeSec(t.Local())
		}
		return label
	}
	stopped := !isStreaming && !messageStreaming &&
		(pt.State == "output-error" && pt.ErrorText == tkStoppedText || taskErr == tkStoppedText)
	canResume := !isOutput && resumeTaskID != "" &&
		(pt.State == "output-error" && pt.ErrorText == tkInterruptedText || taskErr == tkInterruptedTaskText || stopped)

	key := "task:" + pt.ToolCallID
	if isOutput {
		key = "taskout:" + pt.ToolCallID
	}
	open := a.tkTaskDefaultOpen(m, isStreaming || asyncRunning || hasContent) // tkfold.go
	if s.taskSet[key] {
		open = s.open[key]
	}
	s.taskShown[key] = open
	// User toggles glide; programmatic open/close while streaming is instant.
	dur := 260 * time.Millisecond
	if isStreaming || asyncRunning {
		dur = 0
	}

	md := a.msgMarkdown(p)
	_, wh := c.Size()
	// my-3 under the reply's space-y-2: CSS collapses the margins, so a
	// card after another part sits 9.75 below it, not gap + 2×9.75.
	mt, mb := float32(9.75), float32(9.75)
	if !isOutput {
		mt, mb = 0, 9.75-6.5
		if tkFirstPart(m, pt) {
			mt = 9.75
		}
	}
	// Reverse: the body is built first so the header, pinned over it to
	// the top of the chat (sticky top-0 z-10), paints and hits above it.
	card := ui.Column(c.Key(key)).Reverse().FillWidth().Margin(mt, 0, mb, 0).Radius(radiusXl).Border(1, p.Border).Clip()
	a.w6TaskCardSeen(resumeTaskID, card) // w6_cardjump.go
	if a.tsTaskSnap(key) {
		dur = 0
	}
	card.Children(func() {
		header := func() {
			h := ui.ButtonBase(c).Sticky(0).FillWidth().Padding(9.75, 13).Gap(8.125).AlignItems(ui.Start).Background(p.Background).Label(desc).
				Transition(colorFade(150 * time.Millisecond))
			hov := h.Hovered()
			if hov {
				h.Background(p.Muted.Alpha(.4).Over(p.Background))
			}
			if open {
				h.BorderWidth(0, 0, 1, 0).BorderColor(p.Border)
			}
			if h.Clicked() {
				a.w5FloorLetGo(c)
				s.taskSet[key] = true
				s.open[key] = !open
				if open {
					a.tsTaskCollapsePinned(m, key, card, h)
				}
				if m != nil && m.ThreadID != "" {
					a.artAgentsNotePaneActive(false, m.ThreadID)
				}
			}
			h.Children(func() {
				ui.Box(c).Size(19.5, 19.5).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
					ui.Icon(c, msgIcBot).Size(13, 13).TextColor(p.MutedForeground)
				})
				ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Wrap().GapX(8.125).GapY(3.25).AlignItems(ui.Center).Children(func() {
					ui.Row(c).MinHeight(19.5).MinWidth(0).Shrink(1).Gap(4.875).AlignItems(ui.Center).Children(func() {
						ui.Text(c, desc).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).Shrink(1).MinWidth(0)
						ch := ui.Icon(c, msgIcChevronDown).Size(11.375, 11.375).TextColor(p.MutedForeground.Alpha(.6)).Shrink(0)
						ch.TransformOrigin(.5, .5).Rotate(180 * ch.AnimateWith(tkTaskRotKey{}, boolf(open), 150*time.Millisecond, twDefault))
						ch.Opacity(ch.AnimateWith(tkTaskChevKey{}, boolf(open || hov), 150*time.Millisecond, twDefault))
					})
					ui.Row(c).MinHeight(19.5).Gap(8.125).AlignItems(ui.Center).Children(func() {
						meta := p.MutedForeground.Alpha(.7)
						if agent != "" {
							ui.Text(c, agent).FontSize(textXs).LineHeight(lhXs).TextColor(meta).NoWrap()
						}
						tkTaskBadge(c, p, tkTaskShownState(pt.State, info, live), isStreaming, asyncRunning || liveRunning)
						if el := ux32TaskElapsed(c, key, startMs, isStreaming || asyncRunning || liveRunning, out.durationMs); el != "" {
							ui.Text(c, el).FontSize(textXs).LineHeight(lhXs).TextColor(meta).NoWrap().FontFeatures("tnum")
						}
						if ml := a.tkTaskModelLabel(runModel, runEffort); ml != "" {
							ui.Text(c, ml).FontSize(textXs).LineHeight(lhXs).TextColor(meta).NoWrap()
						}
					})
				})
			})

		}

		// The body: height 0 ⇄ content over 260ms cubic-bezier(.22,1,.36,1).
		defer header()
		wrap := ui.Column(c.Key("body")).FillWidth().ClipY()
		v := wrap.AnimateWith(tkTaskOpenKey{}, boolf(open), dur, msgCollapseEase)
		if !open && v <= 0 {
			wrap.Height(0)
			return
		}
		bodyH := a.tkTaskH(key)
		if v < 1 && *bodyH > 0 {
			wrap.Height(*bodyH * v)
		}
		wrap.Children(func() {
			inner := ui.Column(c.Key("in")).FillWidth().Shrink(0)
			if b := inner.LayoutBounds(); b.H > 0 {
				*bodyH = b.H
			}
			inner.Children(func() {
				a.mzTaskScrollOf(a.z5TaskFloor(key, open && (isStreaming || asyncRunning), min(wh*0.6, 640), ui.Scroll(c.Key("sc")).FillWidth().MaxHeight(min(wh*0.6, 640))), key, isStreaming).Children(func() {
					a.z5TaskFloorContent(c, key, ui.Column(c).Padding(13).Gap(6.5)).Children(func() {
						norm := strings.TrimSpace(displayResult)
						for ri := range runs {
							r := &runs[ri]
							lastRun := ri == len(runs)-1
							body := func() { a.msgSubTranscript(c, p, &r.msg, r.streaming, lastRun, norm, md) }
							if len(runs) == 1 {
								ui.Column(c.Key(r.msg.ID)).Gap(6.5).Children(body)
								continue
							}
							ui.Column(c.Key(r.msg.ID)).Radius(radiusMd).Border(1, p.Border.Alpha(.6)).Background(p.Muted.Alpha(.2)).
								Padding(9.75).Gap(6.5).Children(func() {
								ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
									ui.Text(c, strings.ToUpper(i18n.T("chat.taskResume.runLabel", "Run {{index}}", "index", ri+1))).
										FontSize(10).LineHeight(1.4).FontWeight(500).LetterSpacing(1.8).TextColor(p.SecondaryFg).
										Background(p.Secondary).Padding(1.625, 6.5).Radius(radiusMd)
									if r.streaming {
										ui.Text(c, i18n.T("chat.taskResume.resuming", "Resuming…")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
									}
								})
								body()
							})
						}
						mt := float32(0)
						if hasContent {
							mt = 6.5 // mt-4 over space-y-2
						}
						section := func(label string, fn func()) {
							ui.Column(c).Gap(4.875).Margin(mt, 0, 0, 0).Children(func() {
								ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground.Alpha(.7))
								fn()
							})
						}
						if displayResult != "" && pt.State == "output-available" && displayError == "" && !hideResult {
							section(i18n.T("taskTool.result", "Result"), func() { markdown.View(c, displayResult, a.mzResultMD(md)) })
						}
						if displayError != "" && pt.State == "output-available" {
							section(i18n.T("taskTool.errorLabel", "Error"), func() {
								tkTaskErrorBox(c, p, displayError)
								if canResume {
									a.tkResumeRow(c, p, m, pt, resumeTaskID)
								}
							})
						}
						if pt.State == "output-available" && displayResult == "" && displayError == "" && !hideResult &&
							!hasContent && !isStreaming && !asyncRunning {
							ui.Text(c, emptyLabel()).FontSize(textSm).LineHeight(lhSm).Italic().TextColor(p.MutedForeground.Alpha(.7))
						} else if open && !hasContent && displayResult == "" && displayError == "" && !(pt.State == "output-error" && pt.ErrorText != "") &&
							(isStreaming || asyncRunning || liveRunning || messageStreaming && !strings.HasPrefix(pt.State, "output-")) {
							// Open and at work, with nothing written yet.
							ui.Text(c, i18n.T("chat.taskResume.noOutputYet", "Nothing written yet")).FontSize(textSm).LineHeight(lhSm).Italic().TextColor(p.MutedForeground.Alpha(.7))
						}
						if pt.State == "output-error" && pt.ErrorText != "" {
							section(i18n.T("taskTool.errorLabel", "Error"), func() {
								tkTaskErrorBox(c, p, pt.ErrorText)
								if canResume {
									a.tkResumeRow(c, p, m, pt, resumeTaskID)
								}
							})
						}
					})
				})
			})
		})
	})
}

// taskH is the card body's measured height, for the open/close glide.
func (a *App) tkTaskH(key string) *float32 {
	if a.tk.taskH == nil {
		a.tk.taskH = map[string]*float32{}
	}
	h := a.tk.taskH[key]
	if h == nil {
		h = new(float32)
		a.tk.taskH[key] = h
	}
	return h
}

// tkOutputError is getTaskError: output.error when it is a string.
func tkOutputError(raw json.RawMessage) (string, bool) {
	var m map[string]any
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &m) != nil {
		return "", false
	}
	e, ok := m["error"].(string)
	return e, ok && e != ""
}

// tkTaskErrorBox: max-h-60 rounded-md border-destructive/40
// bg-destructive/10 p-3 text-sm text-destructive, pre-wrapped.
func tkTaskErrorBox(c *ui.Context, p *theme.Palette, e string) {
	ui.Scroll(c).FillWidth().MaxHeight(195).Radius(radiusMd).Border(1, p.Destructive.Alpha(.4)).Background(p.Destructive.Alpha(.1)).Children(func() {
		ui.Text(c, e).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive).Padding(9.75).Selectable()
	})
}

// tkTaskShownState is the state the badge speaks of. The Task call itself
// went fine when its agent failed: the failure is in what it answered, and
// the card said Completed over the agent's error (Discord: watsonldac).
func tkTaskShownState(state string, info *tkTaskStatus, live *tkLive) string {
	if state != "output-available" {
		return state
	}
	status := ""
	if info != nil {
		status = info.status
	}
	if live != nil && live.task != nil {
		status = live.task.Status
	}
	if status == "failed" {
		return "output-error"
	}
	return state
}

// tkTaskBadge is getStatusBadge.
func tkTaskBadge(c *ui.Context, p *theme.Palette, state string, streaming, running bool) {
	meta := p.MutedForeground.Alpha(.7)
	label := func(k, fb string, fg ui.Color) {
		ui.Text(c, i18n.T(k, fb)).FontSize(textXs).LineHeight(lhXs).TextColor(fg).NoWrap()
	}
	switch {
	case streaming || running || state == "input-streaming" || state == "input-available":
		ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(func() {
			tkWorkingDots(c, meta)
			switch {
			case running && !streaming:
				label("taskTool.running", "Running", meta)
			case streaming:
				label("taskTool.streaming", "Streaming", meta)
			case state == "input-streaming":
				label("taskTool.pending", "Pending", meta)
			default:
				label("taskTool.running", "Running", meta)
			}
		})
	case state == "output-available" || state == "approval-responded":
		ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(func() {
			fg := ui.Hex("#7da991").Alpha(.7) // emerald-500/70
			if p.Dark {
				fg = ui.Hex("#8dbba3").Alpha(.6) // emerald-400/60
			}
			ui.Icon(c, msgIcCircleCheck).Size(11.375, 11.375).TextColor(fg).Shrink(0)
			if state == "output-available" {
				label("taskTool.completed", "Completed", meta)
			} else {
				label("taskTool.approvalResponded", "Approval Responded", meta)
			}
		})
	case state == "output-error" || state == "output-denied":
		fg := ui.Hex("#b37c77").Alpha(.8) // red-500/80
		if p.Dark {
			fg = ui.Hex("#c28e8b").Alpha(.7) // red-400/70
		}
		ui.Row(c).Gap(3.25).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, msgIcCircleX).Size(11.375, 11.375).TextColor(fg).Shrink(0)
			if state == "output-error" {
				label("taskTool.error", "Error", fg)
			} else {
				label("taskTool.denied", "Denied", fg)
			}
		})
	case state == "approval-requested":
		ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(func() {
			ic := ui.Icon(c, tkClock).Size(11.375, 11.375).TextColor(meta).Shrink(0)
			// animate-pulse: opacity 1 → .5 → 1 over 2s, cubic-bezier(.4,0,.6,1),
			// painted alone (d1PaintPulse), not built.
			d1PaintPulse(c, ic, "pulse", d1AnimatePulse(tkPulseEase))
			label("taskTool.approvalRequested", "Approval Requested", meta)
		})
	}
}

// tkWorkingDots is WorkingDotGrid: 2 columns × 4 rows of 2px dots, 1.5px
// apart, each blinking off in turn (column-major, 0.25s apart) on a 2s
// ease-in-out loop: .9 at 0%, .12 at 6%, .9 at 12.5% and after. The dots
// blink as the frames paint: the grid's Draw asks for the next frame of
// the endless animations' grid alone (ui.Painter.After), where asking for
// it from the view (LoopFrame) built the whole window 30 times a second
// while a Task ran.
func tkWorkingDots(c *ui.Context, fg ui.Color) {
	g := ui.Box(c).Size(2*2+1.5, 4*2+3*1.5).Shrink(0)
	ran, running := m1PausedClockFor(c, g, tkDotKey{}) // m1_loop.go: paused behind another app
	g.Draw(func(p *ui.Painter, r ui.Rect) {
		now := p.Now()
		const period = 2 * time.Second
		tkPaintDots(p, r, fg, float32(ran(now)%period)/float32(period))
		if running {
			p.After(d1LoopNext(now))
		}
	})
}

// tkPaintDots paints the working dots in r at t (0–1) through their loop.
func tkPaintDots(p *ui.Painter, r ui.Rect, fg ui.Color, t float32) {
	const dot, gap = 2, 1.5
	for col := 0; col < 2; col++ {
		for row := 0; row < 4; row++ {
			ph := t - float32(col*4+row)*0.125
			for ph < 0 {
				ph++
			}
			p.Fill(ui.Rect{X: r.X + float32(col)*(dot+gap), Y: r.Y + float32(row)*(dot+gap), W: dot, H: dot}, fg.Alpha(tkDotOpacity(ph)), .5)
		}
	}
}

var tkPulseEase = ui.Bounce(ui.CubicBezier(.4, 0, .6, 1))

var tkDotEase = ui.CubicBezier(.42, 0, .58, 1)

func tkDotOpacity(ph float32) float32 {
	ease := tkDotEase
	switch {
	case ph < 0.06:
		return .9 + (.12-.9)*ease(ph/0.06)
	case ph < 0.125:
		return .12 + (.9-.12)*ease((ph-0.06)/0.065)
	}
	return .9
}

// tkResumeRow is the "Resume as New Run" button and its hint.
func (a *App) tkResumeRow(c *ui.Context, p *theme.Palette, m *api.Message, pt *api.Part, taskID string) {
	busy := a.tk.resuming[taskID]
	ui.Column(c).Gap(6.5).AlignItems(ui.Start).Children(func() {
		label := i18n.T("chat.taskResume.resumeAsNewRun", "Resume as New Run")
		if busy {
			label = i18n.T("chat.taskResume.resuming", "Resuming…")
		}
		icon := tkRotateCcw
		if busy {
			icon = msgIcLoaderCircle
		}
		b := mgBtn(c.Key("tk-resume"), p, btnOpt{V: btnOutline, Sm: true, Icon: icon, Spin: busy, Label: label, Disabled: busy})
		if b.Clicked() && !busy {
			var threadID, messageID, toolCallID string
			if m != nil {
				threadID, messageID = m.ThreadID, m.ID
			}
			if pt != nil {
				toolCallID = pt.ToolCallID
			}
			a.tkResumeTask(taskID, threadID, messageID, toolCallID)
		}
		ui.Text(c, i18n.T("chat.taskResume.resumeHint", "Starts a fresh retry from this interruption point.")).
			FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
	})
}

// tkResumeErrorMessage builds the user-facing error toast for a failed resume,
// appending the concrete server error when available.
func tkResumeErrorMessage(err error) string {
	base := i18n.T("chat.taskResume.resumeFailed", "Failed to resume the interrupted task")
	if err == nil {
		return base
	}
	var ae *api.Error
	detail := ""
	if errors.As(err, &ae) {
		detail = strings.TrimSpace(ae.Message)
	}
	if detail == "" {
		detail = strings.TrimSpace(err.Error())
	}
	if detail == "" {
		return base
	}
	return base + ": " + detail
}

// tkApplyResumedPart folds the newly started task into the parent Task tool
// part through onMessage so the old error box clears immediately even before
// the WebSocket message_updated frame arrives. If the resumed run has already
// finished via WebSocket, Accumulator.ReconcileSnapshot keeps the terminal state.
func (a *App) tkApplyResumedPart(threadID, messageID, toolCallID string, resumed *api.TkTask) {
	if threadID == "" || messageID == "" || toolCallID == "" || resumed == nil || resumed.ID == "" {
		return
	}
	ts := a.states[threadID]
	if ts == nil {
		return
	}
	var base *api.Message
	if acc := ts.accs[messageID]; acc != nil {
		m := acc.Msg.Clone()
		base = &m
	} else if ts.data != nil {
		if idx := indexOf(ts.data.Messages, messageID); idx >= 0 {
			m := ts.data.Messages[idx].Clone()
			base = &m
		}
	}
	if base == nil {
		return
	}
	status := resumed.Status
	if status == "" {
		status = "running"
	}
	outBytes, err := json.Marshal(map[string]any{
		"taskId":    resumed.ID,
		"status":    status,
		"updatedAt": resumed.UpdatedAt,
		"message":   "Agent resumed from interruption point.",
	})
	if err != nil {
		return
	}
	patched := false
	for i := range base.Message.Parts {
		pt := &base.Message.Parts[i]
		if pt.ToolCallID != toolCallID {
			continue
		}
		if pt.Merge(map[string]json.RawMessage{
			"state":     json.RawMessage(`"input-available"`),
			"output":    outBytes,
			"errorText": nil,
		}) == nil {
			patched = true
		}
		break
	}
	if patched {
		a.onMessage(*base, false)
	}
}

// tkResumeTask is ChatMessageCard's handleResumeInterruptedTask.
func (a *App) tkResumeTask(taskID, threadID, messageID, toolCallID string) {
	if a.client == nil || a.tk.resuming[taskID] {
		return
	}
	if a.tk.resuming == nil {
		a.tk.resuming = map[string]bool{}
	}
	a.tk.resuming[taskID] = true
	cl, ctx := a.client, a.ctx
	go func() {
		resumed, err := cl.TkResumeAgentTask(ctx, taskID)
		a.update(func() {
			delete(a.tk.resuming, taskID)
			if err != nil {
				a.showError(tkResumeErrorMessage(err))
				return
			}
			delete(a.tk.live, taskID)
			if resumed != nil && resumed.ID != "" {
				delete(a.tk.live, resumed.ID)
				a.tkApplyResumedPart(threadID, messageID, toolCallID, resumed)
				if tkNonTerminal(resumed.Status) || resumed.Status == "" {
					a.tkLivePoll(resumed.ID)
				}
			}
			if threadID != "" {
				a.msgSubFetchLive(threadID, false)
			}
		})
	}()
}

// tkLivePoll is the card's useSWR on getAgentTaskDetail: every 2.5s until
// the task is terminal, a 404 resolving it as not_found and any other
// error stopping the poll. It runs while the card draws.
func (a *App) tkLivePoll(taskID string) *tkLive {
	if a.tk.live == nil {
		a.tk.live = map[string]*tkLive{}
	}
	l := a.tk.live[taskID]
	if l == nil {
		l = &tkLive{}
		a.tk.live[taskID] = l
	}
	l.seen = time.Now()
	if l.polling || l.stopped || a.client == nil || l.task != nil && !tkNonTerminal(l.task.Status) {
		return l
	}
	l.polling = true
	var tick func(first bool)
	tick = func(first bool) {
		cl, ctx := a.client, a.ctx
		go func() {
			if !first {
				select {
				case <-time.After(tkTaskPoll):
				case <-ctx.Done():
					return
				}
			}
			t, err := cl.TkAgentTask(ctx, taskID)
			var ae *api.Error
			if err != nil && (errors.As(err, &ae) && ae.Status == 404 || tkNotFoundRe.MatchString(err.Error())) {
				t, err = &api.TkTask{ID: taskID, Status: "not_found"}, nil
			}
			a.update(func() {
				if err != nil {
					l.stopped, l.polling = true, false
					return
				}
				l.task = t
				if !tkNonTerminal(t.Status) || time.Since(l.seen) > 5*time.Second {
					l.polling = false // terminal, or the card is gone (unmounted)
					return
				}
				tick(false)
			})
		}()
	}
	tick(true)
	return l
}

// tkSubRunPoll reads the transcript of the background subagent the Task
// call callID started, every 2.5s while the card draws and the run is not
// over. A run never found stops after a few tries (not Claude Code, or a
// server without the route).
func (a *App) tkSubRunPoll(callID string, sinceMs int64) *tkSubRun {
	if a.tk.subRuns == nil {
		a.tk.subRuns = map[string]*tkSubRun{}
	}
	l := a.tk.subRuns[callID]
	if l == nil {
		l = &tkSubRun{}
		a.tk.subRuns[callID] = l
	}
	l.seen = time.Now()
	if l.polling || l.stopped || a.client == nil || l.run != nil && l.run.Finished {
		return l
	}
	toolUseID := callID
	if i := strings.Index(toolUseID, "_dup_"); i > 0 {
		toolUseID = toolUseID[:i]
	}
	l.polling = true
	misses := 0
	var tick func(first bool)
	tick = func(first bool) {
		cl, ctx := a.client, a.ctx
		go func() {
			if !first {
				select {
				case <-time.After(tkTaskPoll):
				case <-ctx.Done():
					return
				}
			}
			r, err := cl.TkSubagentRun(ctx, toolUseID, sinceMs)
			a.update(func() {
				if err != nil {
					l.stopped, l.polling = true, false
					return
				}
				if !r.Found {
					if misses++; misses >= 4 {
						l.stopped, l.polling = true, false
						return
					}
				} else {
					l.run = r
				}
				if r.Found && r.Finished || time.Since(l.seen) > 5*time.Second {
					l.polling = false // over, or the card is gone
					return
				}
				tick(false)
			})
		}()
	}
	tick(true)
	return l
}

// msgCreatedMs is when m was made, in Unix ms; 0 when unknown.
func msgCreatedMs(m *api.Message) int64 {
	for _, s := range []string{m.CreatedAt, m.Timestamp} {
		if t, err := time.Parse(time.RFC3339Nano, s); s != "" && err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

// tkFirstPart reports whether pt is m's first drawn part (step-starts and
// empty text draw nothing): only it keeps the card's top margin.
func tkFirstPart(m *api.Message, pt *api.Part) bool {
	if m == nil {
		return true
	}
	for i := range m.Message.Parts {
		q := &m.Message.Parts[i]
		if q == pt {
			return true
		}
		if q.Type == "step-start" || (q.Type == "text" && strings.TrimSpace(q.Text) == "") {
			continue
		}
		return false
	}
	return true
}
