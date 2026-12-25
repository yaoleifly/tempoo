package app

// origin catch-up abd7de98..8a708b01 (y2): the renderer side.
//   - generationError.ts (b4d6ced9): a thinking-block binding refusal shows
//     in words a user can act on, not the provider's beta-header advice.
//   - Chat.tsx (8a9cf0d6): the WS connect-time generating_snapshot carries
//     `compacting`, the threads with a compaction in flight; a client that
//     missed the one-shot context_compacted clears its Compacting state.
//   - TypingIndicator.tsx: the row under the last user message also shows
//     "Compacting context...", the 5s "Context Compacted" result and the
//     memory / skill / tool analysis progress (Chat.tsx's state for it).

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ---- generationError.ts: thinking-block binding ----

var y2ThinkingBindingRe = lazyre.New(`(?i)invalid signature in thinking block|bound to a different conversation`)

// y2ThinkingBindingMessage is THINKING_BINDING_DISPLAY_MESSAGE.
const y2ThinkingBindingMessage = "The model's earlier reasoning no longer matches this conversation (the context was compacted or the system prompt changed). Press Retry to continue without it."

// y2MentionsThinkingBinding is mentionsThinkingBinding over a
// generation_error's data (error, message, responseBody, and the same in
// details) and prev, the text events.go derived from it.
func y2MentionsThinkingBinding(data []byte, prev string) bool {
	if y2ThinkingBindingRe.MatchString(prev) {
		return true
	}
	type fields struct {
		Error        any    `json:"error"`
		Message      string `json:"message"`
		ResponseBody string `json:"responseBody"`
	}
	var d struct {
		fields
		Details *fields `json:"details"`
	}
	if json.Unmarshal(data, &d) != nil {
		return y2ThinkingBindingRe.Match(data)
	}
	for _, f := range []*fields{&d.fields, d.Details} {
		if f == nil {
			continue
		}
		s, _ := f.Error.(string)
		for _, t := range []string{s, f.Message, f.ResponseBody} {
			if t != "" && y2ThinkingBindingRe.MatchString(t) {
				return true
			}
		}
	}
	return false
}

// ---- Chat.tsx typing-indicator state ----

// y2State is Chat.tsx's compactionInfo and the analysis / memory progress
// TypingIndicator shows, for the open thread (isCompacting itself is
// a.cv.compacting, chatview_gauge.go).
type y2State struct {
	thread string
	info   *y2CompactionInfo
	seq    int // bumps on every compactionInfo change: a stale 5s hide is a no-op

	toolStage, toolMsg   string
	skillStage, skillMsg string
	memStage, memMsg     string

	retrying string // retryingMessageId (y2_retry.go)

	waitAsked time.Time // the turn (its start) y2WaitNote asked the context size for
}

type y2CompactionInfo struct {
	count int
	saved int
}

// y2Sync clears the per-thread state on a thread switch, as Chat.tsx's
// thread-switch reset does.
func (a *App) y2Sync() {
	if a.y2.thread != a.current {
		a.y2 = y2State{thread: a.current, seq: a.y2.seq + 1}
	}
}

func (a *App) y2ClearStages() {
	a.y2.toolStage, a.y2.toolMsg = "", ""
	a.y2.skillStage, a.y2.skillMsg = "", ""
	a.y2.memStage, a.y2.memMsg = "", ""
}

// y2SetInfo sets compactionInfo; a non-nil one hides itself after 5s.
func (a *App) y2SetInfo(info *y2CompactionInfo) {
	a.y2.seq++
	a.y2.info = info
	if info == nil {
		return
	}
	seq := a.y2.seq
	time.AfterFunc(5*time.Second, func() {
		a.update(func() {
			if a.y2.seq == seq {
				a.y2.info = nil
			}
		})
	})
}

// y2OnEvent folds the /ws/threads frames Chat.tsx reads for the typing
// indicator. Runs on the UI thread, beside cvOnEvent.
func (a *App) y2OnEvent(ev api.Event) {
	a.y2UpstreamRetryOnEvent(ev)
	switch ev.Type {
	case "generating_snapshot", "context_compaction_started", "context_compacted",
		"tool_analysis_progress", "skill_analysis_progress", "memory_retrieval_progress",
		"thread_generating", "generation_error", "error":
	default:
		return
	}
	a.y2Sync()
	a.cvGaugeSync()
	id := a.current
	switch ev.Type {
	case "generating_snapshot":
		// context_compacted is one-shot; a client that was disconnected when
		// it fired would show "Compacting…" forever. Servers that predate
		// `compacting` omit it: leave the state alone then.
		var d struct {
			Compacting *[]string `json:"compacting"`
		}
		if json.Unmarshal(ev.Data, &d) != nil || d.Compacting == nil {
			return
		}
		prev := a.cv.compactingIDs
		a.cv.compactingIDs = map[string]bool{}
		for _, t := range *d.Compacting {
			a.cvSetCompacting(t, true)
		}
		a.cv.compacting = id != "" && a.cv.compactingIDs[id]
		for t := range prev {
			if !a.cv.compactingIDs[t] {
				a.cmpTurnFinished(t)
			}
		}
	case "context_compaction_started":
		if ev.ThreadID() == id && id != "" {
			a.y2SetInfo(nil)
		}
	case "context_compacted":
		var d struct {
			OriginalTokens        int  `json:"originalTokens"`
			CompactedTokens       int  `json:"compactedTokens"`
			CompactedMessageCount int  `json:"compactedMessageCount"`
			Success               bool `json:"success"`
		}
		if ev.ThreadID() != id || id == "" || json.Unmarshal(ev.Data, &d) != nil {
			return
		}
		if d.Success && d.CompactedMessageCount > 0 {
			a.y2SetInfo(&y2CompactionInfo{count: d.CompactedMessageCount, saved: d.OriginalTokens - d.CompactedTokens})
		}
	case "tool_analysis_progress", "skill_analysis_progress", "memory_retrieval_progress":
		if ev.Type == "memory_retrieval_progress" {
			a.memRetrievalNotice(ev.Data)
		}
		var d struct {
			Stage   string `json:"stage"`
			Message string `json:"message"`
		}
		if ev.ThreadID() != id || id == "" || json.Unmarshal(ev.Data, &d) != nil {
			return
		}
		switch ev.Type {
		case "tool_analysis_progress":
			a.y2.toolStage, a.y2.toolMsg = d.Stage, d.Message
		case "skill_analysis_progress":
			a.y2.skillStage, a.y2.skillMsg = d.Stage, d.Message
		default:
			a.y2.memStage, a.y2.memMsg = d.Stage, d.Message
		}
	case "thread_generating":
		var d struct {
			ID           string `json:"id"`
			IsGenerating bool   `json:"isGenerating"`
			Reason       string `json:"reason"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		// Stages clear when a turn really finishes (postmortem/012).
		if d.ID == id && id != "" && !d.IsGenerating && d.Reason != "reset" {
			a.y2ClearStages()
			a.y2RetryDone()
		}
	case "generation_error", "error":
		if t := ev.ThreadID(); t == "" || t == id {
			a.y2ClearStages()
			a.y2RetryDone()
		}
	}
}

// y2TypingLabel is TypingIndicator's displayMessage, progress states
// only: a conclusive ("ready") analysis echo is never shown.
func (a *App) y2TypingLabel() (label string, info *y2CompactionInfo) {
	label, _, info = a.y2Typing()
	return
}

// y2Typing is TypingIndicator's displayMessage with its orb kind, chosen
// in the same branch so the animation and the words never disagree.
func (a *App) y2Typing() (label string, kind y2OrbKind, info *y2CompactionInfo) {
	s := &a.y2
	switch {
	case a.cv.compacting:
		return i18n.T("chat.autoCompact.compacting", "Compacting context..."), y2OrbCompacting, nil
	case a.y2RetryFor(a.current) != nil:
		return a.y2RetryFor(a.current).label(y2RetryNow()), y2OrbThinking, nil
	case s.info != nil:
		return i18n.T("chat.autoCompact.compactedTitle", "Context Compacted"), y2OrbThinking, s.info
	case s.memStage == "retrieving" && s.memMsg != "":
		return i18n.T("chat.memory.retrieving", "Retrieving memories..."), y2OrbSearchingMemory, nil
	case s.skillStage != "" && s.skillMsg != "" && s.skillStage != "ready":
		return s.skillMsg, y2OrbChoosingSkills, nil
	case s.toolStage != "" && s.toolMsg != "" && s.toolStage != "ready":
		return s.toolMsg, y2OrbChoosingTools, nil
	}
	return i18n.T("chat.aiThinking", "Thinking..."), y2OrbThinking, nil
}

// y2TypingFooter is Chat.tsx's footer slot under the last row: while the
// turn has no reply yet, or a compaction or upstream retry runs, the image
// placeholder or else TypingIndicator.
func (a *App) y2TypingFooter(c *ui.Context, p *theme.Palette, ts *threadState, msgs []api.Message, generating bool) {
	a.y2Sync()
	a.cvGaugeSync()
	cur := ts.id == a.current
	retry := (*y2UpstreamRetry)(nil)
	if generating {
		retry = a.y2RetryFor(ts.id)
	}
	// (localIsLoading || retryingMessageId) && the last visible is the user's
	retrying := cur && a.y2.retrying != ""
	waiting := (generating || retrying) && len(msgs) > 0 && msgs[len(msgs)-1].Role() == "user"
	if !waiting && retry == nil && !(cur && (a.cv.compacting || a.y2.info != nil)) {
		return
	}
	if retry == nil && a.w6ImageGenPlaceholder(c, p, ts) {
		return
	}
	label, kind, info := "", y2OrbThinking, (*y2CompactionInfo)(nil)
	isRetryNotice := false
	if cur && a.cv.compacting {
		label, kind, info = a.y2Typing()
	} else if retry != nil {
		label = retry.label(y2RetryNow())
		isRetryNotice = true
	} else if cur {
		label, kind, info = a.y2Typing()
	} else {
		label = i18n.T("chat.aiThinking", "Thinking...")
	}
	ui.Row(c.Key("y2-typing")).Gap(6.5).Padding(0, 39, 13, 32.5).AlignItems(ui.Center).Children(func() {
		// px-4 pb-4; LoadingOrb kind label cssSize=16 (y2_orb.go).
		y2LoadingOrb(c, p, kind, 16).Label(label)
		if isRetryNotice {
			ui.Text(c.Key("y2-typing-label"), label).FontSize(textSm).LineHeight(lhSm).TextColor(y2RetryFg(p)).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
		} else {
			// shimmer-text shimmer-text-active truncate
			spans := []ui.Span{{Text: label, Size: textSm, Color: p.MutedForeground}}
			if !cvIndPulseStill {
				spans = mpShimmer(c, p, spans)
			}
			rt := ui.RichText(c.Key("y2-typing-label"), spans...).FontSize(textSm).LineHeight(lhSm).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
			if !cvIndPulseStill {
				m1ShimmerOn(c, p, rt)
			}
		}
		if info != nil {
			a.y2CompactedChip(c, p, info)
		}
		if waiting && kind == y2OrbThinking && !isRetryNotice && info == nil {
			a.y2WaitNote(c, p, ts.id)
		}
	})
}

// y2WaitQuiet is how long a turn may be silent before the line says more
// than "Thinking...": most answers have started by then, and theirs stays
// as short as it was.
const y2WaitQuiet = 10 * time.Second

// y2WaitText is what follows "Thinking..." once a turn has been silent for
// y2WaitQuiet: how long it has been, and how much the model has to read. A
// model on this computer can take minutes to read a long prompt and says
// nothing while it does (Ollama reports no progress), and a line that never
// changed looked dead (X: @ho_bevan). Empty before that.
func y2WaitText(waited time.Duration, u *api.ContextUsage) string {
	if waited < y2WaitQuiet {
		return ""
	}
	s := fmtElapsed(int64(waited / time.Second))
	if u != nil && u.TotalTokens > 0 {
		s += " · " + i18n.T("chat.waitContext", "~{{tokens}} tokens of context", "tokens", fmtTokens(u.TotalTokens))
	}
	return s
}

// y2WaitNote is y2WaitText on the typing row, ticking each second. The start
// is the hover card's (ux50Since): a turn whose start this window didn't see
// has no clock rather than a wrong one.
func (a *App) y2WaitNote(c *ui.Context, p *theme.Palette, id string) {
	since, ok := ux50Since[id]
	if !ok {
		return
	}
	waited := max(0, time.Since(since))
	if waited < y2WaitQuiet {
		c.After(y2WaitQuiet - waited)
		return
	}
	if id == a.current && !a.y2.waitAsked.Equal(since) {
		// The size kept is from before this message, and a new chat has none
		// until its first turn is over.
		a.y2.waitAsked = since
		a.fetchContextUsage(id, a.pickModel())
	}
	c.After(time.Second - waited%time.Second)
	ui.Text(c.Key("y2-typing-wait"), y2WaitText(waited, a.ctxUsage[id])).FontSize(textXs).LineHeight(lhSm).
		FontFeatures("tnum").TextColor(p.MutedForeground.Alpha(0.7)).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
}

// y2CompactedChip is the "N messages compacted" chip with its tooltip
// (title, then "Saved ~N tokens").
func (a *App) y2CompactedChip(c *ui.Context, p *theme.Palette, info *y2CompactionInfo) {
	chip := ui.Row(c.Key("y2-compacted")).Gap(3.25).AlignItems(ui.Center).Shrink(0).Cursor(ui.CursorHelp) // cursor-help
	fg := fadeColor(chip, y2ChipFgKey{}, y2ChipFg(p, chip.Hovered()), hoverDuration)                      // transition-colors
	chip.Children(func() {
		ui.Icon(c, cviFoldVertical).Size(9.75, 9.75).TextColor(fg)
		ui.Text(c, i18n.T("chat.autoCompact.compacted", "{{count}} messages compacted", "count", strconv.Itoa(info.count))).
			FontSize(textSm).LineHeight(lhSm).TextColor(fg).NoWrap()
	})
	// TooltipContent side="top" max-w-xs: a text-xs block of the
	// font-medium mb-1 title over the muted saved line.
	a.mrTooltip(c, p, chip, "y2-compacted", mrTop, 260, true, func() { // mr_tips.go
		ui.Column(c).Gap(3.25).Children(func() {
			ui.Text(c, i18n.T("chat.autoCompact.compactedTitle", "Context Compacted")).
				FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.PopoverForeground)
			ui.Text(c, i18n.T("chat.autoCompact.savedTokens", "Saved ~{{tokens}} tokens", "tokens", cvGroup(info.saved))).
				FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		})
	})
}

type y2ChipFgKey struct{}

// y2ChipFg: text-muted-foreground/70, hover:text-muted-foreground.
func y2ChipFg(p *theme.Palette, hovered bool) ui.Color {
	if hovered {
		return p.MutedForeground
	}
	return p.MutedForeground.Alpha(0.7)
}
