package app

import (
	"context"
	"encoding/json"
	"log"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/ledger"
)

// handleEvent applies one /ws/threads frame. Runs on the UI thread.
func (a *App) handleEvent(ev api.Event) {
	a.sfFlushPending()
	if a.rc.dock && !a.ux34DockWants(ev) { // ux34_side_home.go
		return
	}
	n4Ctx.main = true
	defer func() { n4Ctx.main = false }()
	defer a.ux28OnEvent(ev) // ux28_snooze.go: a snoozed thread that asks or fails wakes now
	a.cvOnEvent(ev)
	a.cvCrewOnEvent(ev)
	a.pjOnEvent(ev)
	if !a.rc.dock {
		a.qwNtOnEvent(ev) // desktop notifications (qw_nt_triggers.go)
	}
	a.msgToolOnEvent(ev)
	a.c2OnEvent(ev)   // c2_refs.go: date page live refresh
	a.d6OnEvent(ev)   // d6_settings.go: personal_state_changed
	a.botsOnEvent(ev) // bots_state.go: bot_state_changed, room_state_changed, thread_generating
	a.w6OnEvent(ev)   // w6_imagegen.go: imageGeneratingThreadId
	if !a.rc.dock {
		a.w4OnEvent(ev) // w4_tts.go: auto-read replies, remote_host_status
	}
	a.y2OnEvent(ev)   // y2_origin.go: generating_snapshot compacting, typing-indicator state
	a.extOnEvent(ev)  // ext_live.go: a bot chat new to the list, with Show External Chats on
	a.bdOnEvent(ev)         // bd_api.go: board_changed
	a.cardSharesOnEvent(ev) // bp_card_frame.go: card_share_updated
	a.memExtractOnEvent(ev)
	a.lgOnEvent(ev)   // lg_page.go: legion_changed
	if ev.Type == "lead_changed" || ev.Type == "legion_changed" {
		a.leadRefreshAll()
		a.leadNudgeAll() // lead.go: links polled slowly while they hold nothing
	}
	if ev.Type == "swarm_changed" {
		a.swarmBell.ring() // hdc_swarm.go: chats with no swarm ask again
	}
	a.cronOnEvent(ev) // ux25_cron.go: cron_state_changed
	if sbWorkspaceEvent(ev.Type) {
		a.sbFetchWorkspaces() // a project made, changed or removed elsewhere (alma project create)
	}
	switch ev.Type {
	case "thread_focus":
		a.sbFocusThread(ev.ThreadID()) // sidebar_motion.go: reveal + highlight the row
	case "generating_snapshot":
		var d struct {
			IDs       []string `json:"ids"`
			Subagents []string `json:"subagents"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		a.generating = map[string]bool{}
		a.genSnapSeen = true
		for _, id := range d.IDs {
			a.generating[id] = true
		}
		a.msgSubApplySnapshot(d.Subagents)
		a.sb.gtdRev++

	case "thread_generating":
		var d struct {
			ID             string `json:"id"`
			IsGenerating   bool   `json:"isGenerating"`
			Reason         string `json:"reason"`
			Model          string `json:"model"`
			EphemeralModel bool   `json:"ephemeralModel"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		was := a.generating[d.ID]
		if d.IsGenerating {
			a.generating[d.ID] = true
			if !was {
				a.sb.gtdRev++
			}
			if d.Reason != "reset" {
				a.bumpThreadActivity(d.ID, ev.Timestamp)
			}
			a.uxNoteStreamActivity(d.ID)
			if !was {
				ux50Since[d.ID] = time.Now() // ux50: the hover card's Working for
			}
			a.ux26Clear(d.ID) // ux26_failbadge.go
			if ts := a.states[d.ID]; ts != nil {
				ts.lastError = ""
				ts.errDetailOpen = false
				if ts.data != nil && d.Model != "" && !d.EphemeralModel {
					next := *ts.data // metadata only: the message array is untouched
					next.Model = d.Model
					ts.data = &next
				}
			}
		} else {
			delete(a.generating, d.ID)
			delete(ux50Since, d.ID)
			if was {
				a.sb.gtdRev++
			}
			// A real turn transition (postmortem/012): never on a reset sync.
			if was && d.Reason != "reset" {
				a.bumpThreadActivity(d.ID, ev.Timestamp)
				a.ux1TurnEnded(d.ID)
				a.onTurnFinished(d.ID)
			}
		}

	case "generation_completed", "generation_stopped":
		id := ev.ThreadID()
		if ev.Type == "generation_completed" {
			a.bumpThreadActivity(id, ev.Timestamp)
			a.w8OnCompleted(ev) // w8_shell.go: UnreadThreadsContext
			// gb1_analytics.go: the analytics event
			if !a.rc.dock {
				a.gb1GenCompleted(ev)
			}
		} else {
			var d struct {
				UnprocessedSteerCount int `json:"unprocessedSteerCount"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			if d.UnprocessedSteerCount > 0 && id == a.current {
				a.n1NotifyStoppedUnprocessedSteers(id, d.UnprocessedSteerCount)
			}
		}
		if ts := a.states[id]; ts != nil {
			a.finalizeThreadAccs(ts, false)
		}
	case "generation_error", "error":
		var d struct {
			ThreadID string `json:"threadId"`
			Error    any    `json:"error"`
			Message  string `json:"message"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		if ev.Type == "generation_error" {
			a.ux26OnError(d.ThreadID) // ux26_failbadge.go
			if d.ThreadID != "" && a.generating[d.ThreadID] {
				delete(a.generating, d.ThreadID)
				delete(ux50Since, d.ThreadID)
				a.sb.gtdRev++
			}
		} else if d.ThreadID != "" && a.generating[d.ThreadID] {
			// Early WS error before generation started (no active accumulators):
			// clear optimistic generating flag so composer never wedges.
			if ts := a.states[d.ThreadID]; ts == nil || len(ts.accs) == 0 {
				delete(a.generating, d.ThreadID)
				delete(ux50Since, d.ThreadID)
				a.sb.gtdRev++
			}
		}
		if ts := a.states[d.ThreadID]; ts != nil {
			msg := d.Message
			if s, ok := d.Error.(string); ok && s != "" {
				msg = s
			} else if m, ok := d.Error.(map[string]any); ok {
				if s, ok := m["message"].(string); ok {
					msg = s
				}
			}
			if msg == "" {
				msg = "Generation failed"
			}
			msg = a1GenErrorText(ev.Data, msg) // a1_main.go
			ts.lastError = msg
			ts.lastErrKey = a1AuthErrorProvider(ev.Data)
			a.ux33OnError(ts, ev.Data) // ux33_usage_limit.go
			if ev.Type == "generation_error" {
				a.finalizeThreadAccs(ts, false)
			}
		}

	case "message_added", "message_updated":
		m, err := ev.Message()
		if err != nil {
			log.Printf("%s: %v", ev.Type, err)
			return
		}
		if m.ParentToolCallID == nil {
			ts := m.UpdatedAt
			if ts == "" {
				ts = m.Timestamp
			}
			if ts == "" {
				ts = ev.Timestamp
			}
			a.bumpThreadActivity(m.ThreadID, ts)
		}
		a.onMessage(m, ev.Type == "message_added")
	case "message_delta":
		d, err := ev.Delta()
		if err != nil {
			log.Printf("message_delta: %v", err)
			return
		}
		a.onDeltas(d.ThreadID, d.MessageID, d.Deltas)

	case "message_deleted":
		var d struct {
			ID       string `json:"id"`
			ThreadID string `json:"threadId"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		if ts := a.states[d.ThreadID]; ts != nil && !a.mpSmoking(d.ID) { // mp_messages.go drops it after its smoke
			a.removeMessages(ts, []string{d.ID}, "message_deleted")
		}

	case "message_rollback":
		var d struct {
			ThreadID          string   `json:"threadId"`
			Mode              string   `json:"mode"`
			DeletedMessageIDs []string `json:"deletedMessageIds"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		if ts := a.states[d.ThreadID]; ts != nil && d.Mode == "files-and-messages" {
			a.removeMessages(ts, d.DeletedMessageIDs, "message_rollback")
		}

	case "thread_messages_reloaded":
		var d struct {
			ThreadID string `json:"threadId"`
		}
		if json.Unmarshal(ev.Data, &d) == nil && d.ThreadID != "" {
			if ts := a.states[d.ThreadID]; ts != nil {
				ts.lt.turnsKey = ""
			}
			a.refetchLive(d.ThreadID)
		}

	case "thread_created":
		var t api.Thread
		if json.Unmarshal(ev.Data, &t) == nil && t.ID != "" {
			delete(a.goneThreads, t.ID) // restored from Recently Deleted (trash.go)
			a.mergeThreadMeta(t)
		}

	case "thread_updated":
		var t api.Thread
		if json.Unmarshal(ev.Data, &t) != nil || t.ID == "" {
			return
		}
		a.mergeThreadMeta(t)
		if a.client != nil && t.ID == a.artOwner() && !artIsHd(t.ID) {
			if wsID := artTargetWorkspace(&t); wsID != "" {
				s := a.artS()
				if s.wsID != wsID || s.threadID != t.ID {
					a.artBind(t.ID)
				}
			}
		}
		// Structural changes (version switch, edit): authoritative refetch,
		// requestedAt stamped inside fetchThread before the request; a
		// thread not on screen is read when it is drawn (refetchLive).
		a.refetchLive(t.ID)

	case "smart_categories_updated":
		a.sbSmartOnEvent(ev.Data)

	case "thread_workspace_set":
		var d struct {
			ID            string `json:"id"`
			WorkspaceID   string `json:"workspaceId"`
			WorkspacePath string `json:"workspacePath"`
		}
		if json.Unmarshal(ev.Data, &d) == nil && d.ID != "" && d.WorkspaceID != "" {
			wsID := d.WorkspaceID
			for i := range a.threads {
				if a.threads[i].ID == d.ID {
					a.threads[i].WorkspaceID = &wsID
					break
				}
			}
			if ts := a.states[d.ID]; ts != nil && ts.data != nil {
				ts.data.Thread.WorkspaceID = &wsID
			}
			if d.WorkspacePath != "" {
				if a.cv.ws == nil {
					a.cv.ws = map[string]*cvWorkspace{}
				}
				if a.cv.ws[wsID] == nil || a.cv.ws[wsID].w == nil {
					a.cv.ws[wsID] = &cvWorkspace{loaded: true, w: &api.CVWorkspace{ID: wsID, Path: d.WorkspacePath}}
				}
			}
			if a.client != nil && d.ID == a.artOwner() && !artIsHd(d.ID) {
				a.artBind(d.ID)
			}
		}

	case "thread_read": // rs_readsync.go: read on another device
		a.rsOnRead(ev.ThreadID())

	case "thread_deleted":
		a.removeThread(ev.ThreadID())
		delete(a.unread, ev.ThreadID()) // w8: markRead
		if a.trash.open {
			a.trashLoad(nil) // it is in Recently Deleted now
		}

	case "title_generating": // m1_title.go: the title thinks
		var d struct {
			ID                string `json:"id"`
			IsGeneratingTitle bool   `json:"isGeneratingTitle"`
		}
		if json.Unmarshal(ev.Data, &d) == nil && d.ID != "" {
			m1TitleGenerating(d.ID, d.IsGeneratingTitle)
		}

	case "title_generated":
		var d struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		if t := a.threadByID(d.ID); t != nil {
			m1TitleGenerated(d.ID, sbTitle(t), d.Title) // m1_title.go: thinking → delete → type
			t.Title = d.Title
			a.sbTouch()
		}
		if ts := a.states[d.ID]; ts != nil && ts.data != nil {
			next := *ts.data
			next.Title = d.Title
			ts.data = &next
		}

	case "tool_group_summary":
		a.tgsOnAlmaEvent(ev.Data)

	case "context_usage_update":
		var d struct {
			ThreadID string `json:"threadId"`
			api.ContextUsage
		}
		if json.Unmarshal(ev.Data, &d) == nil && d.ThreadID != "" {
			u := d.ContextUsage
			// The broadcast leaves the output reserve out (only GET
			// context-usage has it): keep the one we have, or the
			// "auto-compacts at" line falls back to the bare threshold
			// after every step.
			if prev := a.ctxUsage[d.ThreadID]; u.OutputReserve == 0 && prev != nil && prev.ContextWindow == u.ContextWindow {
				u.OutputReserve = prev.OutputReserve
			}
			if a.ctxSeq == nil {
				a.ctxSeq = map[string]uint64{}
			}
			a.ctxSeq[d.ThreadID]++
			a.ctxUsage[d.ThreadID] = &u
		}

	case "terminal_created", "terminal_closed":
		a.artTermEvent(ev)
	}
}

// onMessage folds a full message row in (message_added / message_updated).
func (a *App) onMessage(m api.Message, added bool) {
	if m.ParentToolCallID != nil {
		return // subagent rows render inside their task block
	}
	ts := a.states[m.ThreadID]
	if ts == nil {
		return // not a live thread; its next entry fetch will have it
	}
	if ts.ledger.IsTombstoned(m.ID) {
		return
	}
	if !added {
		// message_updated for a row that is not in the list is ignored by
		// the renderer too (findMessageIndex === -1). Check BEFORE allocating
		// an accumulator, consuming ts.early, or cancelling gapResync so a
		// throttled message_updated arriving after a dropped message_added
		// cannot swallow the reply until reload.
		if ts.data == nil || indexOf(ts.data.Messages, m.ID) < 0 {
			return
		}
	}
	acc := ts.accs[m.ID]
	if acc == nil {
		acc = api.NewAccumulator(m)
		ts.accs[m.ID] = acc
		if early := ts.early[m.ID]; len(early) > 0 {
			beforeDedup := acc.PartAddDeduped
			acc.Apply(early)
			if delta := acc.PartAddDeduped - beforeDedup; delta > 0 {
				streamDiagCounters.partAddDeduped.Add(delta)
			}
			delete(ts.early, m.ID)
		}
	} else {
		beforeStale := acc.StaleSnapshots
		acc.ReconcileSnapshot(m, false)
		if delta := acc.StaleSnapshots - beforeStale; delta > 0 {
			streamDiagCounters.staleSnapshots.Add(delta)
		}
	}
	if acc.HasGap() {
		a.scheduleGapResync(m.ThreadID, m.ID)
	} else {
		a.clearGapResync(m.ThreadID, m.ID)
	}
	a.writeLive(ts, acc.Msg)
	a.uxNoteStreamActivity(m.ThreadID)
	if added {
		a.mpNoteArrival(&acc.Msg) // mp_messages.go: another device's message floats in
		if acc.Msg.Role() != "user" && !ts.list.AtEnd() {
			ts.unseenBelow++
		}
	}
}

func (a *App) onDeltas(threadID, messageID string, ds []api.Delta) {
	a.uxNoteStreamActivity(threadID)
	ts := a.states[threadID]
	if ts == nil || ts.ledger.IsTombstoned(messageID) {
		return
	}
	acc := ts.accs[messageID]
	if acc == nil {
		if ts.data != nil {
			if i := indexOf(ts.data.Messages, messageID); i >= 0 {
				acc = api.NewAccumulator(ts.data.Messages[i])
				ts.accs[messageID] = acc
			}
		}
		if acc == nil {
			cur := ts.early[messageID]
			wasEmpty := len(cur) == 0
			room := api.MaxPendingDeltas - len(cur)
			if room > 0 {
				if len(ds) > room {
					streamDiagCounters.earlyDropped.Add(int64(len(ds) - room))
					ds = ds[:room]
				}
				ts.early[messageID] = append(cur, ds...)
			} else if len(ds) > 0 {
				streamDiagCounters.earlyDropped.Add(int64(len(ds)))
			}
			if wasEmpty && len(ts.early[messageID]) > 0 {
				streamDiagCounters.earlyOrphans.Add(1)
			}
			if len(ts.early[messageID]) > 0 {
				a.scheduleGapResync(threadID, messageID)
			}
			return
		}
	}
	hadGap := acc.HasGap()
	beforeDedup := acc.PartAddDeduped
	changed := acc.Apply(ds)
	if delta := acc.PartAddDeduped - beforeDedup; delta > 0 {
		streamDiagCounters.partAddDeduped.Add(delta)
	}
	if acc.HasGap() {
		if !hadGap {
			streamDiagCounters.deltaGaps.Add(1)
		}
		a.scheduleGapResync(threadID, messageID)
	} else if hadGap {
		a.clearGapResync(threadID, messageID)
	}
	if changed {
		a.writeLive(ts, acc.Msg)
		a.polSynthOnDeltas(threadID, messageID, ds)
	}
}

// writeLive merges a live message through the ledger (rule 3).
func (a *App) writeLive(ts *threadState, m api.Message) {
	ts.ledger.MarkLiveWrite(m.ID)
	base := ts.data
	if base != nil && base.ID == m.ThreadID {
		i := -1
		if n := len(base.Messages); n > 0 && base.Messages[n-1].ID == m.ID {
			i = n - 1
		} else {
			i = indexOf(base.Messages, m.ID)
		}
		if i >= 0 {
			cur := &base.Messages[i]
			slot := cur.Metadata.SlotID
			if (m.Metadata.SlotID == "" || m.Metadata.SlotID == slot) && ledger.SendKey(cur) == ledger.SendKey(&m) {
				cloned := m.Clone()
				if slot != "" && cloned.Metadata.SlotID != slot {
					cloned.Metadata.SlotID = slot
				}
				base.Messages[i] = cloned
				return
			}
		}
	}
	if base == nil {
		base = &api.ThreadWithMessages{Thread: api.Thread{ID: ts.id}}
	}
	next := ts.ledger.Merge(base, m.Clone())
	a.setMessages(ts, next, "live")
	// A slot replacement drops the old version (and its tail) from the
	// path; their accumulators go with them.
	for id := range ts.accs {
		if ts.ledger.IsPathDropped(id) && indexOf(ts.data.Messages, id) < 0 {
			delete(ts.accs, id)
		}
	}
}

// removeMessages tombstones ids and then drops them: removal with proof.
func (a *App) removeMessages(ts *threadState, ids []string, reason string) {
	gone := map[string]bool{}
	for _, id := range ids {
		ts.ledger.AddTombstone(id)
		delete(ts.accs, id)
		delete(ts.early, id)
		a.clearGapResync(ts.id, id)
		gone[id] = true
	}
	if ts.data == nil {
		return
	}
	next := *ts.data
	next.Messages = make([]api.Message, 0, len(ts.data.Messages))
	for _, m := range ts.data.Messages {
		if !gone[m.ID] {
			next.Messages = append(next.Messages, m)
		}
	}
	a.setMessages(ts, &next, reason)
}

func (a *App) onTurnFinished(threadID string) {
	a.cmpTurnFinished(threadID)
	// The gauge asks again once a turn is over: an ACP agent's turn sends
	// no context_usage_update, so the number it showed was the last one a
	// broadcast carried, from turns ago (Discord: Ling_Ruilin).
	if threadID == a.current {
		a.fetchContextUsage(threadID, a.pickModel())
	}
	// The unread mark is generation_completed's (w8OnCompleted). Finalize
	// before dropping accumulators in case thread_generating:false arrived
	// ahead of generation_completed.
	if ts := a.states[threadID]; ts != nil {
		a.finalizeThreadAccs(ts, true)
	}
}

func (a *App) finalizeThreadAccs(ts *threadState, countUnfinalized bool) {
	// Deltas still held behind a missing one when the turn ends: the resync
	// timer goes with the accumulators below, so read the thread again now.
	holes := len(ts.early) > 0
	for mid, acc := range ts.accs {
		delete(ts.accs, mid)
		holes = holes || acc.HasGap()
		// Only rows still on the path: an accumulator for a message a
		// slot replacement dropped (the regenerated-away version) must
		// not live-write it back over its replacement.
		if ts.data == nil || indexOf(ts.data.Messages, mid) < 0 {
			continue
		}
		if acc.Finalize() && countUnfinalized {
			streamDiagCounters.unfinalizedOnTurnEnd.Add(1)
		}
		a.writeLive(ts, acc.Msg)
	}
	clear(ts.early)
	a.clearThreadGapResyncs(ts.id)
	if holes {
		a.refetchLive(ts.id)
	}
}

func indexOf(ms []api.Message, id string) int {
	for i := len(ms) - 1; i >= 0; i-- {
		if ms[i].ID == id {
			return i
		}
	}
	return -1
}

// ---- outgoing ----

// send submits text in the current thread (creating one from home).
func (a *App) send(text string) {
	if a.client == nil || a.socket == nil {
		a.showToast("Not connected to the Alma server yet")
		return
	}
	if a.msgResendEdit(text) {
		return
	}
	if a.current == "" {
		a.createAndSend(text)
		return
	}
	a.sendTo(a.current, text)
}

func (a *App) createAndSend(text string) {
	c := a.client
	model := a.pickModel()
	incognito := a.incognito
	go func() {
		body := map[string]any{"title": api.NewThreadTitle}
		if incognito {
			body["isIncognito"] = true
		}
		if model != "" {
			body["model"] = model
		}
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 20*time.Second)
		defer cancel()
		t, err := c.CreateThread(ctx, body)
		a.update(func() {
			if err != nil {
				a.showError(i18n.T("errors.createChat", "Couldn't create chat: {{error}}", "error", err.Error()))
				return
			}
			a.mergeThreadMeta(*t)
			ts := a.state(t.ID)
			ts.data = &api.ThreadWithMessages{Thread: *t}
			a.pushNav(t.ID)
			a.current = t.ID
			a.setHomeIncognito(false)
			ts.entryFence = nowMs()
			a.sendTo(t.ID, text)
		})
	}()
}

func (a *App) pickModel() string { return a.pickModelFor(a.current) }

// pickModelFor is the model a message to threadID goes out with — the
// thread's own, so a queue flushed in the background never borrows the
// open thread's model.
//
// A model this computer no longer offers (its provider removed, the model
// disabled, an id written by another device) is passed over for the next
// one down: kept, the chip read "Select model..." and every send went out
// with a model that cannot answer.
func (a *App) pickModelFor(threadID string) string {
	if base, ok := ux34DraftBase(threadID); ok {
		if m := a.ux34DraftModel(threadID); a.modelUsable(m) {
			return m
		}
		return a.pickModelFor(base)
	}
	if threadID != "" {
		if ts := a.states[threadID]; ts != nil && ts.data != nil && a.modelUsable(ts.data.Model) {
			return ts.data.Model
		}
		if t := a.threadByID(threadID); t != nil && a.modelUsable(t.Model) {
			return t.Model
		}
	}
	if a.modelUsable(a.draftModel) {
		return a.draftModel
	}
	if m := a.newChatModel(); m != "" { // settings_newchat.go
		return m
	}
	if a.modelUsable(a.defaultModel) {
		return a.defaultModel
	}
	if len(a.models) > 0 {
		return a.models[0].Key()
	}
	return ""
}

// modelUsable: set, and among the models this computer offers. Before the
// list has loaded every set model counts, so nothing is passed over early;
// once it has loaded empty, no set model is usable.
func (a *App) modelUsable(key string) bool {
	if key == "" {
		return false
	}
	if len(a.models) == 0 {
		return !a.modelsLoaded
	}
	for i := range a.models {
		if a.models[i].Key() == key {
			return true
		}
	}
	return false
}

var optimisticSeq atomic.Uint64

func nextOptimisticID() string {
	return ledger.OptimisticID(strconv.FormatInt(nowMs(), 10) + "-" + strconv.FormatUint(optimisticSeq.Add(1), 10))
}

func (a *App) sendTo(threadID, text string) {
	if t := a.threadByID(threadID); t != nil && !ux28Until(t).IsZero() {
		a.ux28Unsnooze(threadID, false) // a message to it means it is for now
	}
	ts := a.state(threadID)
	oid := nextOptimisticID()
	depth := 0
	if ts.data != nil {
		depth = len(ts.data.Messages)
	}
	parts := []api.Part{{Type: "text", Text: text}}
	opt := api.Message{
		ID: oid, ThreadID: threadID,
		Message:   api.UIMessage{ID: oid, Role: "user", Parts: parts},
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Metadata:  api.Meta{Depth: &depth, OptimisticID: oid},
	}
	a.writeLive(ts, opt)
	ts.lastError = ""
	ts.errDetailOpen = false

	a.ux30Redirect(threadID) // ux30_redirect.go: a waiting call is declined, the message steers
	generating := a.generating[threadID]
	typ := "generate_response"
	if generating {
		typ = "steer_generation"
	}
	payload := map[string]any{
		"threadId":            threadID,
		"tools":               []string{"__auto__"},
		"enabledMCPServerIds": []string{},
		"model":               a.pickModelFor(threadID),
		"userMessage":         map[string]any{"role": "user", "parts": parts},
		"userMessageMetadata": map[string]any{"sentAtTimeZone": ianaZone(), "optimisticId": oid},
		"fromQuickChat":       false,
	}
	if ts.data != nil && ts.data.ReasoningEffort != "" {
		payload["reasoningEffort"] = ts.data.ReasoningEffort
	}
	a.ux34Restrict(threadID, payload) // ux34_side_agent.go: a side question reads
	sock := a.socket
	if sock == nil {
		return
	}
	// Perceived latency: enter generating immediately on send (rather than
	// waiting 200-1500ms for the WS echo), rolling back if the write fails.
	if !generating {
		if a.generating == nil {
			a.generating = map[string]bool{}
		}
		a.generating[threadID] = true
		ux50Since[threadID] = time.Now() // the server's echo finds it generating already
		ts.lastStreamAt = time.Now()
	}
	send := a.ux34Sender(threadID, sock, typ, payload) // ux34_side_agent.go
	go func() {
		err := send()
		if err != nil {
			a.update(func() {
				// The bubble never reached the server: removal with proof,
				// as cmpSend (T3Code #35102).
				a.removeMessages(ts, []string{oid}, "rollback")
				if !generating {
					delete(a.generating, threadID)
					delete(ux50Since, threadID)
				}
				// Graceful degradation: never drop the user's words on a blip.
				if threadID != "" && strings.TrimSpace(a.draft[threadID]) == "" {
					if a.draft == nil {
						a.draft = map[string]string{}
					}
					a.draft[threadID] = text
				}
				it := a.sendFailedToast(err)
				if it == nil {
					return
				}
				it.action = i18n.T("chat.loadRetry", "Retry")
				it.onAction = func() {
					if a.draft[threadID] == text {
						delete(a.draft, threadID)
					}
					a.sendTo(threadID, text)
				}
			})
			return
		}
		a.confirmOptimistic(sock, threadID, oid, typ, payload)
	}()
}

// optimisticWatch is how long a sent bubble waits for its echo before the
// thread is refetched (a var for tests).
var optimisticWatch = 15 * time.Second

// optimisticChecks bounds the watch: about a minute of refetches.
const optimisticChecks = 4

// confirmOptimistic watches a send sock wrote for the server's echo; call it
// right after the write succeeded.
func (a *App) confirmOptimistic(sock *api.Socket, threadID, oid, typ string, payload map[string]any) {
	n := sock.Session()
	a.watchOptimistic(&sentWatch{sock: sock, sent: n, seen: n, wait: optimisticWatch, threadID: threadID, oid: oid, typ: typ, payload: payload})
}

// sentWatch is a send waiting for its echo.
type sentWatch struct {
	sock               *api.Socket
	sent               uint64 // the connection the frame went out on, 0 = none
	seen               uint64 // the last connection it was looked for on
	wait               time.Duration
	threadID, oid, typ string
	payload            map[string]any
	checks             int
}

// watchOptimistic refetches the thread while the bubble waits for its echo
// and sends the frame again only when the connection it went out on dropped
// since: a frame written on a connection that is still up reached the
// server. A slow echo is not a lost send — a long thread can take half a
// minute to prepare its turn — and resending it then made the server take
// the copies as new messages on the busy thread: two or three identical
// user rows, each running as a steer (Discord: pseudoyu, 0.4.1082). The
// resend carries the same optimisticId, and the server takes a send once
// per id (electron/send-dedupe.ts), so a copy that did arrive is dropped.
//
// It looks as soon as the socket is back, not at the next optimisticWatch: a
// remote computer's tunnel changes from the relay to the direct route about a
// second after it opens, and a question asked in that second sat there for 15
// (postmortem 751). The phones do the same (postmortem 268).
func (a *App) watchOptimistic(w *sentWatch) {
	ctx := a.ctxOrBg()
	go func() {
		back := w.sock.WaitLater(ctx, w.seen, w.wait)
		if ctx.Err() != nil {
			return
		}
		a.update(func() {
			if !a.unechoed(w) {
				return // echoed (placeholder replaced) or thread gone
			}
			if back {
				w.seen = w.sock.Session()
				// The thread says first whether the frame made it.
				a.fetchThreadThen(w.threadID, func() {
					if a.unechoed(w) {
						a.resendLost(w)
					}
				})
				return
			}
			a.fetchThread(w.threadID)
			if w.checks++; w.checks < optimisticChecks {
				a.resendLost(w)
			}
		})
	}()
}

// unechoed reports that the send's bubble still waits for the server's row.
func (a *App) unechoed(w *sentWatch) bool {
	ts := a.states[w.threadID]
	return ts != nil && ts.data != nil && indexOf(ts.data.Messages, w.oid) >= 0
}

// resendLost writes the frame again when the connection it went out on is
// gone, and goes on watching. A thread at work took a send, but only this
// connection's own snapshot says so: what the last one left (the send marks
// the thread itself) kept the frame back for another optimisticWatch, as a
// server still starting its Node answers the snapshot late.
func (a *App) resendLost(w *sentWatch) {
	if a.socket != w.sock {
		return
	}
	if w.sent != 0 && w.sock.Session() == w.sent || (w.typ == "generate_response" && a.genSnapSeen && a.generating[w.threadID]) {
		a.watchOptimistic(w)
		return
	}
	go func() {
		w.sent = 0 // still down
		if w.sock.Send(a.ctx, w.typ, w.payload) == nil {
			w.sent = w.sock.Session()
			w.seen = w.sent
		}
		a.watchOptimistic(w)
	}()
}

func (a *App) stop(threadID string) { a.stopWith(threadID, false) }

// stopWith stops the thread's turn. goesOn: only to make way for the next
// one, so the operation the chat commands is not stopped with it.
func (a *App) stopWith(threadID string, goesOn bool) {
	if a.socket == nil {
		return
	}
	a.held.takeBack(threadID) // send_hold.go: a message still waiting for the server
	payload := map[string]any{"threadId": threadID}
	if goesOn {
		payload["goesOn"] = true
	}
	send := a.ux34Sender(threadID, a.socket, "stop_generation", payload)
	go func() { _ = send() }()
}

func (a *App) regenerate(threadID, assistantID string) {
	if a.socket == nil {
		return
	}
	if true { // w4_regen.go: composer selections + stop-then-retry
		a.w4Regenerate(threadID, assistantID)
		return
	}
	payload := map[string]any{
		"threadId":            threadID,
		"tools":               []string{"__auto__"},
		"enabledMCPServerIds": []string{},
		"model":               a.pickModel(),
		"userMessage":         nil,
		"retryOfMessageId":    assistantID,
		"fromQuickChat":       false,
	}
	sock := a.socket
	go func() {
		if err := sock.Send(a.ctx, "generate_response", payload); err != nil {
			a.update(func() { a.showToast("Couldn't regenerate: " + err.Error()) })
		}
	}()
}

func (a *App) switchVersion(threadID, messageID, dir string) {
	c := a.client
	go func() {
		_, err := c.SwitchVersion(a.ctx, messageID, dir)
		a.update(func() {
			if err != nil {
				a.showError(err.Error())
				return
			}
			a.fetchThread(threadID) // the server excluded the old branch
		})
	}()
}

func (a *App) deleteMessage(threadID, messageID string) {
	c := a.client
	if ts := a.states[threadID]; ts != nil {
		a.mpDeleteMessage(ts, messageID) // mp_messages.go: tombstone now, smoke, drop after 750ms
	}
	go func() {
		if err := c.DeleteMessage(a.ctx, messageID); err != nil {
			a.update(func() {
				if ts := a.states[threadID]; ts != nil {
					a.mpRollbackDeleteMessage(ts, messageID) // mp_messages.go: undo mpDeleteMessage
				}
				a.showError(err.Error())
				a.fetchThread(threadID)
			})
		}
	}()
}

func (a *App) newChat() {
	scope := a.ux39Active() // ux39: the list's project is the new chat's
	if a.sidebarMode == "project" {
		// In project mode the open chat's project comes first: a new chat
		// from inside a project's chat belongs to that project.
		if proj := a.ux53OpenProject(); proj != "" {
			scope = proj
		}
	}
	a.navigate("")
	a.monkApplyNewChatMonthlyGuard()
	if scope != "" {
		a.cmpWsPatch("", map[string]any{"workspaceId": scope})
	}
}

func (a *App) renameThread(id, title string) {
	if t := a.threadByID(id); t != nil {
		t.Title = title
	}
	c := a.client
	go func() {
		if _, err := c.UpdateThread(a.ctx, id, map[string]any{"title": title}); err != nil {
			a.update(func() {
				delete(a.goneThreads, id) // still there: let the refetch restore it
				a.showError(err.Error())
				a.fetchThreads()
			})
		}
	}()
}

func (a *App) setFavorite(id string, fav bool) {
	if t := a.threadByID(id); t != nil {
		t.IsFavorited = fav
	}
	c := a.client
	go func() {
		if _, err := c.UpdateThread(a.ctx, id, map[string]any{"isFavorited": fav, "skipUpdatedAt": true}); err != nil {
			a.update(func() { a.showError(err.Error()) })
		}
	}()
}

func (a *App) setThreadModel(id, model string) {
	if id == "" {
		a.draftModel = model
		return
	}
	if ux34IsDraftKey(id) {
		a.ux34SetDraftModel(id, model)
		return
	}
	if ts := a.states[id]; ts != nil && ts.data != nil {
		next := *ts.data
		next.Model = model
		ts.data = &next
	}
	if t := a.threadByID(id); t != nil {
		t.Model = model
	}
	c := a.client
	go func() {
		if _, err := c.UpdateThread(a.ctx, id, map[string]any{"model": model}); err != nil {
			a.update(func() { a.showError(err.Error()) })
		}
	}()
}
