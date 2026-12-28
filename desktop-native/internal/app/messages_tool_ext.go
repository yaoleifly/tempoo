package app

// Tool and text-part extras (owned by the tools fork): the Task/subagent
// block, live PTC output, tool images, the completion card, system
// reminders, the artifact indicator and the skill extraction card.

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// msgToolStore is the tools fork's view and stream state. It lives beside
// App (keyed by it) so that no shared struct had to grow a field.
type msgToolStore struct {
	subs      map[string]*msgSubRun // subagent runs, by subagentMessageId
	subSnap   map[string]bool       // threads reported as having live subagents in generating_snapshot
	subLoaded map[string]bool       // threads whose persisted runs were fetched
	liveAsk   map[string]bool       // threads whose live snapshots are being fetched, or will be soon

	ptc      map[string][]msgPtcCall // live inner calls, by run_script toolCallId
	ptcOrder []string

	skill map[string]*msgSkillProgress // by message id

	open    map[string]bool // generic disclosure state (reminders, PTC rows, artifacts)
	taskSet map[string]bool // a Task card the user toggled: its open state
	// tkfold.go: Task cards as drawn last frame, and the messages whose
	// turn was folded with Collapse all (cards that arrive later stay folded)
	taskShown map[string]bool
	foldedMsg map[string]bool
	typedAt   map[string]time.Time
}

var msgToolStores = map[*App]*msgToolStore{}

func (a *App) msgTools() *msgToolStore {
	s := msgToolStores[a]
	if s == nil {
		s = &msgToolStore{
			subs: map[string]*msgSubRun{}, subSnap: map[string]bool{}, subLoaded: map[string]bool{}, liveAsk: map[string]bool{},
			ptc: map[string][]msgPtcCall{}, skill: map[string]*msgSkillProgress{},
			open: map[string]bool{}, taskSet: map[string]bool{}, taskShown: map[string]bool{}, foldedMsg: map[string]bool{}, typedAt: map[string]time.Time{},
		}
		msgToolStores[a] = s
	}
	return s
}

func (a *App) msgToolsPeek() *msgToolStore { return msgToolStores[a] }

// msgIsCompletion is isAttemptCompletionToolName. It is asked of every step
// of every reply on screen each frame, so it looks at the name's end only: a
// pattern read an agent's whole script to get there (#814).
func msgIsCompletion(name string) bool {
	if head, ok := strings.CutSuffix(name, "AttemptCompletion"); ok {
		return head == "" || head[len(head)-1] == ':' || head[len(head)-1] == '.'
	}
	return strings.EqualFold(name, "attempt_completion")
}

// msgToolCardExt draws a standalone tool part; true when it handled it.
func (a *App) msgToolCardExt(c *ui.Context, p *theme.Palette, m *api.Message, pt *api.Part) bool {
	name := msgToolName(pt)
	switch {
	case name == "Task":
		a.tkTaskBlock(c, p, m, pt, "") // live poll + resume (tk_task.go)
		return true
	case name == "TaskOutput":
		a.tkTaskOutputBlock(c, p, m, pt) // TaskOutputToolBlock (tk_task.go)
		return true
	case msgIsCompletion(name):
		a.msgCompletionBlock(c, p, pt)
		return true
	}
	return false
}

// msgCompletionBlock is AttemptCompletionBlock: the answer as the reply's
// own Markdown, streaming while the call's input still streams.
func (a *App) msgCompletionBlock(c *ui.Context, p *theme.Palette, pt *api.Part) {
	in := msgInput(pt)
	res, _ := in["result"].(string)
	if res == "" {
		var out map[string]any
		_ = json.Unmarshal(pt.Output, &out)
		res, _ = out["result"].(string)
	}
	if res == "" {
		return
	}
	s := a.msgMarkdown(p)
	ui.Column(c).Padding(6.5, 0).Children(func() {
		if pt.State == "input-streaming" {
			markdown.Stream(c, res, &s.prose)
		} else {
			markdown.View(c, res, &s.prose)
		}
	})
}

// msgToolDetailExt draws a rail row's open detail; true when it handled it.
func (a *App) msgToolDetailExt(c *ui.Context, p *theme.Palette, pt *api.Part) bool {
	name := msgToolName(pt)
	if name == "TaskOutput" {
		a.tkTaskOutputBlock(c, p, nil, pt) // TaskOutputToolBlock (tk_task.go)
		return true
	}
	if name == "BashOutput" && a.msgBashOutputBare(c, p, pt) { // msg_bashoutput.go
		a.msgApprovalBlock(c, p, pt)
		return true
	}
	if name == "run_script" {
		a.msgArguments(c, p, pt)
		if pt.State == "input-available" || pt.State == "input-streaming" {
			a.msgPtcLive(c, p, pt.ToolCallID)
		}
		if res, ok := msgScriptResultOf(pt); ok {
			a.msgScriptResult(c, p, pt, res)
		} else {
			a.msgResult(c, p, pt)
		}
		a.msgApprovalBlock(c, p, pt)
		return true
	}
	if img := msgToolImages(pt.Output); img != nil {
		a.msgArguments(c, p, pt)
		a.mzToolImagesCaption(c, p, img) // mz_tools.go: the images are under the segment
		a.msgApprovalBlock(c, p, pt)
		return true
	}
	return false
}

// msgToolDetailAfter draws below the default detail (live PTC, images).
func (a *App) msgToolDetailAfter(c *ui.Context, p *theme.Palette, pt *api.Part) {}

// msgTextPart draws text part idx of an assistant message; true when it
// handled it (tool placeholder lines, artifact markers).
func (a *App) msgTextPart(c *ui.Context, p *theme.Palette, ts *threadState, m *api.Message, idx int, live bool) bool {
	return a.msgTextWithArtifacts(c, p, ts, m, idx, live)
}

// msgUserText draws what a user message's text carries besides the bubble
// (reminder cards) and returns the text for the bubble.
func (a *App) msgUserText(c *ui.Context, p *theme.Palette, m *api.Message, txt string) string {
	return a.msgUserReminders(c, p, m, txt)
}

// msgAssistantAfter draws below an assistant message's parts (the skill
// extraction card, the background agents still running).
func (a *App) msgAssistantAfter(c *ui.Context, p *theme.Palette, ts *threadState, m *api.Message, streaming bool) {
	// The background agents label sits on the footer row (mz_tools.go).
	a.msgSkillExtraction(c, p, m)
}

// msgToolOnEvent taps the /ws/threads frames the tools fork renders: the
// inner calls of a running script, subagent transcripts and skill
// extraction progress. Runs on the UI thread (events.go calls it).
func (a *App) msgToolOnEvent(ev api.Event) {
	switch ev.Type {
	case "ptc_inner_call":
		a.msgPtcOnEvent(ev.Data)
	case "subagent_message_delta":
		if d, err := ev.Delta(); err == nil {
			a.msgSubApply(ev.Type, msgSubEvent{Context: d.Context, Deltas: d.Deltas})
		}
	case "subagent_message_added", "subagent_message_completed":
		a.msgSubOnEvent(ev.Type, ev.Data)
	case "thread_generating":
		var d struct {
			ID           string `json:"id"`
			IsGenerating bool   `json:"isGenerating"`
		}
		if json.Unmarshal(ev.Data, &d) == nil && !d.IsGenerating {
			a.msgSubSettle(d.ID)
		}
	case "skill_extraction_progress":
		a.msgSkillOnEvent(ev.Data)
	}
}
