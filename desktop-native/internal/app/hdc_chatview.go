package app

// Port of origin herdr/ChatView.tsx: an agent pane as a conversation, its
// transcript followed live, with what the agent is doing and the composer
// below.

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	// hdcBottomSlack: within this of the end, the view follows new items.
	hdcBottomSlack = 60
	// hdcInPlaceHold is how long a card the reader opened or closed moves,
	// while the view does not follow the end for it (p2).
	hdcInPlaceHold = 800 * time.Millisecond
	// hdcEchoAfter: how long a slash command has to show up in the
	// transcript before the chat shows it itself.
	hdcEchoAfter = 2500 * time.Millisecond
)

type (
	hdcRiseKey    struct{}
	hdcRiseStKey  struct{}
	hdcToBottomK  struct{}
	hdcArrivalKey struct{}
)

// hdcRise plays in once when first built: opacity 0 and y dy to rest over d.
func hdcRise(c *ui.Context, key any, dy float32, d time.Duration, animate bool, fn func()) ui.Element {
	return hdcRiseIn(ui.Column(c.Key(key)).Shrink(0), dy, d, animate, fn)
}

// hdcRiseIn is hdcRise in e, a column made for it.
func hdcRiseIn(e ui.Element, dy float32, d time.Duration, animate bool, fn func()) ui.Element {
	first := ui.Local(e, hdcRiseStKey{}, func() bool { return true })
	if *first {
		*first = false
		if animate {
			e.Jump(hdcRiseKey{}, 0)
		} else {
			e.Jump(hdcRiseKey{}, 1)
		}
	}
	v := e.AnimateWith(hdcRiseKey{}, 1, d, hdcEaseOut)
	if v < 1 {
		e.Opacity(v).Translate(0, dy*(1-v))
	}
	e.Children(fn)
	return e
}

func (a *App) hdcChatView(c *ui.Context, p *theme.Palette, s *hdcState, ps *hdcPaneSt, restart *hdcRestart) {
	sel := ps.sel
	pane := sel.Pane
	st := s.store.State()
	showScreen := func() { a.hdcSetPaneMode(sel, ps, "screen", false) }

	// Claude Code keeps /status, /cost and /help out of the transcript, agy
	// all its panels (/skills, /usage): the chat shows such a command itself,
	// until the transcript has it.
	if k := pane.ID + "\x00" + pane.SessionID; ps.effects["echo-session"] == nil || ps.effects["echo-session"].dep != k {
		ps.echoes = nil
		ps.effects["echo-session"] = &hdcEffect{dep: k}
	}
	items := herdr.WithCommandEchoes(st.Items, st.Queued, ps.echoes)

	var subagents []herdr.ChatItem
	for i := range items {
		if hdcIsRunningSubagent(&items[i]) {
			subagents = append(subagents, items[i])
		}
	}
	if len(subagents) == 0 {
		ps.subShown = false
	}
	a.hdcSubagentActivityEffect(ps, subagents)
	a.hdcSwarmEffect(ps)

	// Anything that may mean a transcript now exists, or moved on.
	s.store.SetWorking(pane.AgentStatus == "working")
	rph := ""
	if restart != nil {
		rph = string(restart.Phase)
	}
	if k := pane.AgentStatus + "|" + pane.SessionID + "|" + strconv.Itoa(ps.sent) + "|" + rph; ps.restartPh != k {
		ps.restartPh = k
		s.store.SyncSession(pane.SessionID)
		s.store.Nudge()
	}
	lastID := ""
	if len(items) > 0 {
		lastID = items[len(items)-1].ID
	}
	if restart != nil {
		a.hdcAnchorRestart(sel, lastID)
	}
	// The host's recaps, each after the item it sums up to (hd_recap.go).
	a.hdRecapEffect(c, sel, pane.AgentStatus == "working")
	items = hdRecapMerge(items, a.hdRecapsFor(sel))

	a.hdcSuggestionEffect(sel, ps)
	a.hdcRepliesEffect(sel, ps, items) // hdc_replies.go
	a.hdcStatusEffect(sel, ps)
	a.hdcScreenAskEffect(sel, ps)
	a.hdcFailureEffect(sel, ps, items) // hdc_failure.go
	a.hdcXmasEffect(ps, items)         // hdc_xmas.go
	showsWorking := pane.AgentStatus == "working" || (ps.statusLine != nil && ps.statusLine.Live)
	if !showsWorking && !ps.stoppingAt.IsZero() {
		ps.stoppingAt = time.Time{}
	}
	activity := ""
	if ps.statusLine != nil {
		activity = ps.statusLine.Text
	} else {
		for i := len(items) - 1; i >= 0; i-- {
			if items[i].Kind == herdr.KindTool {
				if t := items[i].Tool; t != nil && !t.Done {
					activity = strings.TrimSpace(t.Name + " " + t.Summary)
				}
				break
			}
		}
	}
	var lastUser time.Time
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == herdr.KindUser && !items[i].Queued {
			lastUser = items[i].Time
			break
		}
	}
	ps.send.note(&st, showsWorking, c.Now()) // hdc_sendmotion.go
	turnStart := ps.send.asked(&st, lastUser)
	if ps.statusLine != nil && ps.statusLine.ElapsedMs >= 0 && !ps.elapsedFrom.IsZero() {
		turnStart = ps.elapsedFrom
	}

	ps.citeItems = items // hdc_cite.go
	// A new session is another history: drop the old session's window,
	// anchors and arrival state before hdcWindow inspects them.
	if st.Generation != ps.gen {
		ps.gen = st.Generation
		ps.known = map[string]bool{}
		ps.arrivedAt = map[string]time.Time{}
		ps.following, ps.wheelLeft = true, false
		ps.unseenBelow = 0
		ps.queuedSeen = false
		ps.todoOpen, ps.todoAll, ps.todoSeen = false, false, false
		ps.todoDismissedSig = ""
		ps.todoKept = nil
		ps.anchor, ps.oldHold, ps.oldHoldFrame, ps.oldHoldPrev, ps.oldStandH = nil, 0, 0, "", 0
		ps.winFirst, ps.winTop, ps.winLast = "", false, ""
		ps.olderKeep, ps.olderKeepID, ps.olderShiftFrame = false, "", 0
		ps.olderRetryAt = time.Time{}
	}
	// Only the end of a long session is built (hdc_window.go); all is
	// everything loaded, for find, cites and the turns' ends.
	all := items
	wStart, wEnd := a.hdcWindow(c, ps, all)
	hasOlder := st.HasOlder || wStart > 0
	wStart = a.hdcWarm(c, ps, all, wStart, wEnd)
	items = items[wStart:wEnd]
	// A subagent looked in on again is drawn once, at its newest notice.
	if hide := hdcSupersededNotices(ps, all); hide != nil {
		kept := make([]herdr.ChatItem, 0, len(items))
		for _, it := range items {
			if !hide[it.ID] {
				kept = append(kept, it)
			}
		}
		items = kept
	}
	groups := hdcStepGroups(items)
	spans := hdcStepsSpans(all, wStart, wEnd) // hdc_stepspan.go
	lastKnown := -1
	for i, g := range groups {
		if ps.known[g[0].ID] {
			lastKnown = i
		}
	}
	hadKnown := len(ps.known) > 0
	now := time.Now()
	for i, g := range groups {
		id := g[0].ID
		if sent := st.ShownAs(id); sent != id && ps.known[sent] && !ps.send.fromQueue(g[0].Text) {
			// Sent from here: it has been in its row since.
		} else if hadKnown && i > lastKnown && !ps.known[id] {
			ps.arrivedAt[id] = now
			if !ps.atBottom && g[0].Kind != herdr.KindUser {
				ps.unseenBelow++
			}
		}
		ps.known[id] = true
	}
	for i := range st.Sending {
		// A new chat's first answer comes to a chat with a message in it.
		ps.known[st.Sending[i].ID] = true
	}

	agent := pane.AgentName()
	phase := st.Phase
	agentHasWorked := pane.AgentStatus == "working" || pane.AgentStatus == "done" || pane.AgentStatus == "blocked"
	unavailable := ""
	// Which pane and where the Mac looked, under the message (Codex).
	unavailableDetail := ""
	if phase.Kind == "unavailable" {
		switch {
		case phase.Code == "transcript_not_found" && agentHasWorked:
			unavailable = i18n.T("herdr.chat.transcriptMissing", "Alma can't find this session's transcript on this computer, so the chat can't show it. It keeps looking; until then the screen view shows the conversation. (A Claude running over SSH or in a container keeps its transcript elsewhere.)")
		case phase.Code == "transcript_not_found":
			unavailable = i18n.T("herdr.chat.noTranscriptYet", "The agent hasn't written anything in this session yet.")
		case phase.Code == "remote_unavailable":
			unavailable = i18n.T("herdr.chat.remoteUnavailable", "Alma can't read {{name}}'s chat on the computer it runs on. Use the screen view instead.", "name", agent)
		case phase.Code == "no_agent_session" && pane.OpensAsChat() && agentHasWorked && pane.Agent == "claude":
			unavailable = i18n.T("herdr.chat.sessionUnknown", "Alma can't tell which Claude session this pane is in yet, so the chat can't show it. It keeps looking; until then the screen view shows the conversation.")
		// It has been talking (or there is a session it could be): say why
		// Alma can't tell which, rather than "nothing written yet".
		case phase.Code == "no_agent_session" && pane.OpensAsChat() && (agentHasWorked || phase.Miss != nil && phase.Miss.Thread != ""):
			miss := phase.Miss
			switch {
			case miss != nil && miss.Thread != "" && len(miss.Rivals) > 0:
				thread := miss.Thread
				if len(thread) > 8 {
					thread = thread[:8]
				}
				unavailable = i18n.T("herdr.chat.sessionShared", "Another {{name}} tab in this folder, {{panes}}, could have started the same session ({{thread}}), so Alma won't guess which pane it belongs to. Send a message in this pane, or close the other tab, and Alma will pick up the session that answers.",
					"name", agent, "panes", strings.Join(miss.Rivals, ", "), "thread", thread)
			case miss != nil:
				unavailable = i18n.T("herdr.chat.sessionNotStarted", "No {{name}} session in this folder has started since this pane opened.", "name", agent)
			default:
				unavailable = i18n.T("herdr.chat.sessionUnknownAgent", "Alma can't tell which {{name}} session this pane is in yet.", "name", agent)
			}
			unavailableDetail = i18n.T("herdr.chat.sessionPane", "Pane {{pane}}", "pane", pane.ID)
			if miss != nil {
				unavailableDetail += "\n" + miss.Cwd
				if len(miss.Searched) > 0 {
					unavailableDetail += "\n" + i18n.T("herdr.chat.sessionLookedIn", "Looked in {{dirs}}", "dirs", strings.Join(miss.Searched, ", "))
				}
			}
		case phase.Code == "no_agent_session" && pane.OpensAsChat():
			unavailable = i18n.T("herdr.chat.noTranscriptYet", "The agent hasn't written anything in this session yet.")
		case phase.Code == "session_not_saved":
			unavailable = i18n.T("herdr.chat.sessionNotSaved", "This {{name}} was started with --no-session, so it saves no conversation to show here. Use the screen view instead.", "name", agent)
		case phase.Code == "unsupported_agent":
			unavailable = i18n.T("herdr.chat.unsupportedAgent", "Update Alma on your computer to read {{name}}'s chats here. Use the screen view until then.", "name", agent)
		default:
			unavailable = i18n.T("herdr.chat.noTranscript", "This pane's agent doesn't share a transcript. Use the screen view instead.")
		}
	}

	// Follow the end while the reader is there; keep their place when older
	// history is put above.
	sc := &ps.scroll
	// The end of what is built is not the end while the window stops short.
	near := sc.MaxY-sc.Y <= hdcBottomSlack && wEnd == len(all)
	// A jump (the timeline, a cite, find) lets go of the end before its
	// glide starts; this frame's near would take it back.
	wasFollowing := ps.following
	// A notch of the wheel up lets go of the end at once: within the slack
	// a streaming reply pinned the view back to the end before the glide
	// got anywhere, the first notch or two up doing nothing (Discord: zxy,
	// #902). Held until the reader is back at the very end.
	if sc.WheelingUp(c) {
		ps.wheelLeft = true
	} else if ps.wheelLeft && !sc.Wheeling(c) && sc.MaxY > 0 && sc.Y >= sc.MaxY-0.5 {
		ps.wheelLeft = false
	}
	if !sc.Scrolling() {
		ps.following = near && !ps.wheelLeft
	}
	ps.atBottom = near
	if near {
		ps.unseenBelow = 0
	}
	first := ""
	if len(items) > 0 {
		first = items[0].ID
	}
	// An older page is put in a frame after it is measured out of sight,
	// moving the scroll by its height then, so nothing on screen jumps.
	hold, cut := hdcOlderHold(c, ps, groups, first)
	olderShifted := false
	if an := ps.anchor; an != nil && hold == 0 && cut == 0 && ps.oldHold == 0 {
		switch {
		case an[1] < 0: // the page is in: MaxY is the new one
			sc.Y = max(0, -an[1]-1+(sc.MaxY-an[0]))
			ps.anchor = nil
			olderShifted = true
			ps.olderShiftFrame = c.Frame()
		case first != ps.firstID && ps.firstID != "":
			an[1] = -an[1] - 1
		case !st.LoadingOlder:
			// Failed or empty LoadOlder fetch: release the anchor so manual
			// retries work, and back off auto-load to avoid a tight retry loop.
			ps.anchor = nil
			if hasOlder {
				ps.olderRetryAt = time.Now().Add(3 * time.Second)
			}
		}
	}
	ps.firstID = first
	sig := m2HdcSigOf(items) // m2: pin in the frame the content grows (m2_hdc_pin.go)
	sig.sending = len(st.Sending)
	// p2: origin's ResizeObserver watches the scroller's own box, not its
	// content, so a card opened in place (the steps line, a tool's body)
	// does not pull the view to the end; only new items (m2Sig) and the
	// viewport resizing (the composer growing) do.
	viewH := sc.Bounds(c).H
	// A view the last frame left at the very end stays there, whatever
	// changed height above it: a reply far up reflowing, an image loading,
	// a turn's footer. Left alone, the offset held while the content above
	// grew, and the whole conversation stood that much lower for a frame,
	// a twitch at the bottom, every time the working bar's animations
	// rebuilt the pane (X: @Orz_C). A scroll by the reader, even a point,
	// leaves the end, and a card they open in place still opens in place.
	// A jump on its way (wasFollowing, Scrolling) is left to move, and so
	// is a notch of the wheel: its glide starts where the view stands, so
	// the frame after it the view is still at the end, and pinning it
	// there stopped the glide, the first notch up doing nothing
	// (X: @heyedisonwong).
	// A conversation that still fits (MaxY 0) is at its end too: a new
	// chat's first long reply, coming in line by line, grew past the bottom
	// with the view left at the top, and nothing after it was followed.
	atEnd := wasFollowing && !sc.Scrolling() && !sc.Wheeling(c) && sc.Y >= sc.MaxY-0.5 && time.Since(ps.openedAt) > hdcInPlaceHold
	if ps.following && ps.anchor == nil && !sc.Wheeling(c) && (viewH != ps.d2PinMaxY || !ps.d2Pinned || sig != ps.m2Sig || atEnd) {
		sc.Y = math.MaxFloat32
	}
	// What is below the messages on screen moves them up in one glide, not
	// at once: a message sent, a reply coming in, a turn's footer
	// (ui.ScrollState.FollowAnimation). Not as the chat opens and settles,
	// nor while an older page goes in above.
	sc.FollowAnimation, sc.FollowFrameRate, sc.FollowTail = nil, 0, false
	if ps.following && ps.anchor == nil && hold == 0 && cut == 0 && ps.oldHold == 0 && !olderShifted && time.Since(ps.openedAt) > hdcInPlaceHold {
		sc.FollowAnimation, sc.FollowFrameRate = &hdcFollow, sfStreamFPS
	}
	ps.d2PinMaxY, ps.d2Pinned = viewH, ps.following && ps.anchor == nil // p2: the viewport height
	ps.m2Sig = sig
	startOlder := func(manual bool) {
		if ps.anchor != nil {
			return
		}
		if manual {
			ps.olderRetryAt = time.Time{}
		}
		ps.anchor = &[2]float32{sc.MaxY, sc.Y}
		ps.olderKeep = true
		if len(all) > 0 {
			ps.olderKeepID = all[len(all)-1].ID
		}
		if hdcWinOlder(ps, all) {
			c.Invalidate()
		} else {
			s.store.LoadOlder()
		}
	}
	if !ps.following && sc.Y < 200 && sc.MaxY > 0 && hasOlder && !st.LoadingOlder && ps.anchor == nil {
		if wait := time.Until(ps.olderRetryAt); wait < 0 {
			startOlder(false)
		} else {
			c.After(wait + 5*time.Millisecond) // the working bar's clock built the view each second; it no longer does
		}
	}

	bar := ""
	// A message sent from here and not in the transcript yet is the newest
	// word too: the agent is on to it (X: @Orz_C, his sat dimmed under the card).
	busyItems := append(slices.Clone(st.Items), st.Sending...)
	busy := herdr.ChatBusy(busyItems, time.Now())
	if busy {
		// At work until the chat is too old to say: the working bar's clock
		// no longer builds the view each second to notice (mgClock).
		if wait := herdr.ChatBusyFor(busyItems, time.Now()); wait > 0 {
			c.After(wait)
		}
	}
	healthBlocked := pane.BlockedKind == "usage_limit" || pane.BlockedKind == "disconnected"
	switch {
	case restart != nil && restart.Phase != hdcRestartDone:
		bar = "restart"
	case pane.Disconnected != nil:
		bar = "disconnected"
	case pane.UsageLimit != nil && ps.dismissedHealth != hdcHealthKey(pane):
		bar = "usage_limit"
	case pane.IsSnoozed(time.Now().UnixMilli()):
		bar = "snoozed"
	// herdr refused a message: the agent waits on the person, whatever
	// the screen or the chat say (hdcBlockedError, X: @_Orion0o).
	case pane.AgentStatus == "blocked" && !healthBlocked && ps.refused:
		bar = "prompt"
	// Blocked with a dialog on its screen: the question is up, whatever the
	// chat says. An AskUserQuestion missing from the chat left its last
	// word, the person's message, at work, so only "Needs input" showed
	// (yetone/alma-releases#963).
	case pane.AgentStatus == "blocked" && !healthBlocked && ps.screenAsk:
		bar = "prompt"
	// The chat, from the agent's session file, has the last word: at work on
	// its next step with no call waiting, it asks nothing, whatever the
	// screen or an Alma reading it says (herdr.ChatBusy, X: @Orz_C).
	case ((pane.AgentStatus == "blocked" && !healthBlocked && !ps.boxShows) || ps.screenAsk) && !busy:
		bar = "prompt"
	case showsWorking || len(subagents) > 0 || (pane.AgentStatus == "blocked" && !healthBlocked && busy):
		bar = "working"
	}

	if bar == "prompt" {
		a.hdcPendingCalls(ps, herdr.PendingCalls(all), subagents)
	}

	anchored := restart
	if anchored != nil && (!anchored.Anchored || anchored.Finished.IsZero()) {
		anchored = nil
	}

	ps.imgNow = ps.imgNow[:0]
	// The turns' ends of what is built, from the start of its first turn:
	// over the whole session they joined every reply each frame.
	from := wStart
	for from > 0 && from < len(all) && (all[from].Kind != herdr.KindUser || all[from].Queued) {
		from--
	}
	// The agent is on the last turn, unless a message just sent waits to
	// open the next one (hdc_sendmotion.go).
	onLast := showsWorking && !ps.send.held && wEnd == len(all)
	ends := ux58Ends(all[from:wEnd], onLast)
	a.hdcTurnKeys(c, ps) // hdc_turnjump.go
	inScroll := false    // the held older page is measured out of sight
	trailingGroupID := ""
	if onLast && len(groups) > 0 {
		trailingGroupID = groups[len(groups)-1][0].ID
	}
	headed := hdcHeadedGroups(groups)
	turnHov := false // ux58TurnHover: the turn being built is under the pointer
	renderGroupEl := func(g []herdr.ChatItem) (el ui.Element) {
		id := g[0].ID
		_, arrived := ps.arrivedAt[id]
		user := g[0].Kind == herdr.KindUser
		_, out := ps.send.rest[id] // shown as sent, not in the transcript yet
		if out {
			arrived = id != s.handedSending[ps.key]
		}
		if inScroll && user && !out {
			defer func() { hdcTurnSeen(ps, id, el) }()
		}
		// The row of a message sent from here is the one it came up in.
		e := ui.Column(c.Key("g-" + st.ShownAs(id))).Shrink(0)
		if inScroll {
			if hdcCullStub(ps, g, e) { // hdc_cull.go: far out of sight
				return e
			}
			from := len(ps.imgNow)
			defer hdcCullBuilt(ps, id, from)
		}
		if user && arrived && ps.send.fromQueue(g[0].Text) {
			// The agent took it in: it goes up from the queue's place.
			lift := ps.send.lift(e)
			if v := hdcHandover(e, true); v < 1 {
				e.Translate(0, lift*(1-v))
			}
			arrived = false
		}
		return hdcRiseIn(e, 10, 320*time.Millisecond, arrived, func() {
			// ux58_hdc_turn_footer.go: a turn is one message, its footer
			// showing over any part of it.
			zone := ux58HoverZone(c)
			hov := ux58TurnHover(g, zone.Hovered(), &turnHov)
			zone.Children(func() {
				col := ui.Column(c).FillWidth().Gap(chatBlock)
				if headed[id] {
					col.Padding(chatHeadExtra, 0, 0, 0)
				}
				hdcCiteRow(c, p, ps, id, col) // hdc_cite.go: a cite's jump lands here
				col.Children(func() {
					if hdcIsStepsGroup(g) {
						var span time.Duration
						if id != trailingGroupID {
							span = spans[id]
						}
						a.hdcStepsGroup(c.Key("steps"), p, ps, g, id != trailingGroupID, span)
						a.hdcSentCards(c, p, ps, g) // hdc_filecards.go
					} else {
						a.hdcItemView(c.Key("item"), p, ps, &g[0], showScreen)
					}
					// A turn's foot opens as the turn ends (hdc_sendmotion.go),
					// the rows below it going down with it.
					foot := func(e ux58End) {
						var reply func()
						if it := &g[0]; it.Kind == herdr.KindAssistant {
							reply = func() { a.hdcCiteReply(s, ps, it) } // hdc_cite.go
						}
						// ux58_hdc_turn_footer.go, its "+N −M" and the files it shows from hdc_changed.go
						a.ux58Footer(c, p, ps, id, e, hov, reply, func() { a.hdcChangedStat(c, p, ps, id, e.files) })
						a.hdcChangedCard(c, p, ps, id, e.files)
					}
					if e, ok := ends[id]; ok || id == trailingGroupID {
						hdcRevealGap(c, "foot", ok, chatBlock, func() {
							ui.Column(c).FillWidth().Gap(chatBlock).Children(func() { foot(e) })
						})
					}
					if anchored != nil {
						for _, it := range g {
							if it.ID == anchored.AfterItemID {
								hdcRestartLine(c, p, anchored)
								break
							}
						}
					}
				})
			})
		})
	}
	renderGroup := func(g []herdr.ChatItem) { renderGroupEl(g) }

	// pl-3 pb-3: the conversation and the composer fill the pane.
	chatCol := ui.Column(c.Key("hdc-chat")).Grow(1).MinWidth(0).MinHeight(0).FillWidth().Padding(0, 0, 9.75, 9.75)
	colB := chatCol.LayoutBounds()
	ps.chatH = colB.H
	// Chat Width (ccw_chatwidth.go), as Alma's chat: the transcript and the
	// composer read as one column centred in the pane, their edges on the
	// same lines. During horizontal side-panel animations, paneHdcColWidths
	// tracks the current centering width without 1-frame lag and holds the
	// inner transcript width at its settled width so DirectWrite text never
	// re-wraps per frame and hdcCull stays active.
	colW, holdContentW := a.paneHdcColWidths(chatCol, sel, colB.W)
	rowsL, rowsR, botL, botR := a.hdcColumn(colW)
	if a.ccwMaxW() > 0 {
		services := c.Services()
		chatCol.Draw(func(_ *ui.Painter, r ui.Rect) {
			if r.W > 0 && math.Abs(float64(r.W-colW)) > 0.5 {
				services.Invalidate()
			}
		})
	}
	chatCol.Children(func() {
		a.leadBannersView(c, p, leadSelRef(sel), rowsL, rowsR) // lead_ui.go
		wrap := ui.Box(c.Key("hdc-scroll-wrap")).Grow(1).MinHeight(0).FillWidth()
		a.cmpNoteFree(wrap) // composer_expand.go
		wrap.Children(func() {
			held, rest := groups[:hold], groups[hold:]
			if cut > 0 {
				held = groups[:hold+1]
			}
			if hdcOlderMeasure(c, ps, held, renderGroup, hasOlder, rowsL, rowsR+a.paneHdcRestGutter(chatCol), holdContentW) {
				olderShifted = true
				ps.olderShiftFrame = c.Frame()
				ps.d2Pinned = ps.following
				if ps.olderKeep && len(all) > 0 {
					ps.olderKeepID = all[len(all)-1].ID
				}
			}
			ui.Scroll(c.Key("hdc-scroll")).TrackScroll(sc).Absolute().Left(0).Top(0).Right(0).Bottom(0).FontSmoothing(false).Children(func() {
				inScroll = true
				// p1: the page's leading (1.4, body's) for every item text without its own
				rows := ui.Column(c.Key("hdc-rows")).Gap(chatBlock).Padding(19.5+a.hdcFindRoom(ps), rowsR, 19.5, rowsL).LineHeight(1.4)
				rbW := rows.LayoutBounds().W
				cullW := rbW - rowsL - rowsR
				if holdContentW > 0 {
					rows.Width(rowsL + holdContentW + rowsR)
					cullW = holdContentW
				} else {
					rows.FillWidth()
					a.paneHdcNoteRestGutter(chatCol, colB.W, rbW)
				}
				shiftThisFrame := olderShifted || (c.Frame() > 0 && ps.olderShiftFrame == c.Frame())
				a.hdcCullBegin(c, p, ps, rows, cullW, first, hold == 0 && cut == 0 && !shiftThisFrame) // hdc_cull.go
				rows.Children(func() {
					ps.olderShown = hasOlder || hold > 0 || cut > 0
					if ps.olderShown {
						b := ui.ButtonBase(c.Key("hdc-older")).Height(22.75).AlignSelf(ui.Center).AlignItems(ui.Center).
							Label(i18n.T("herdr.chat.loadEarlier", "Load earlier messages"))
						b.Children(func() {
							if st.LoadingOlder || hold > 0 || cut > 0 {
								hdcSpin(c, 11.375, p.MutedForeground)
							} else {
								fg := p.MutedForeground
								if b.Hovered() {
									fg = p.Foreground
								}
								ui.Text(c, i18n.T("herdr.chat.loadEarlier", "Load earlier messages")).FontSize(12).TextColor(fg)
							}
						})
						if b.Clicked() && ps.anchor == nil && !st.LoadingOlder {
							startOlder(true)
						}

					}
					if phase.Kind == "loading" && len(items) == 0 && len(st.Sending) == 0 {
						ui.Row(c.Key("hdc-loading")).Justify(ui.Center).Padding(52, 0, 0, 0).Children(func() {
							hdcSpin(c, 16.25, p.MutedForeground)
						})
					}
					if (unavailable != "" || phase.Kind == "failed") && len(items) == 0 && len(st.Sending) == 0 {
						msg := unavailable
						if msg == "" {
							msg = phase.Message
						}
						ui.Column(c.Key("hdc-unavail")).AlignItems(ui.Center).Gap(6.5).Padding(52, 0, 0, 0).Children(func() {
							ui.Icon(c, hdcs3MessageSquareDashed).Size(19.5, 19.5).TextColor(p.MutedForeground.Alpha(.7))
							ui.Text(c, msg).FontSize(13).TextColor(p.MutedForeground).TextAlign(ui.Center).MaxWidth(340)
							if unavailableDetail != "" && msg == unavailable {
								ui.Text(c.Key("hdc-unavail-detail"), unavailableDetail).FontSize(11).TextColor(p.MutedForeground.Alpha(.75)).TextAlign(ui.Center).MaxWidth(340)
							}
							if hdcOutlineBtn(c.Key("hdc-show-screen"), p, hdciSquareTerminal, i18n.T("herdr.pane.showScreen", "Show terminal")).
								Margin(3.25, 0, 0, 0).Clicked() {
								showScreen()
							}
						})
					}
					if cut > 0 {
						// The old first group, as it was, stands in for the
						// one it folded into until that is measured.
						ps.oldStandH = renderGroupEl(groups[hold][cut:]).LayoutBounds().H
						rest = groups[hold+1:]
					}
					hdcNewPlace(ps, items)
					for _, g := range rest {
						if hdcNewIn(ps, g) {
							hdcNewLine(c, p)
						}
						renderGroup(g)
					}
					if wEnd == len(all) {
						a.hdcFailureRow(c, p, ps, ps.failure) // hdc_failure.go
						// What's sent from here and not in the transcript
						// yet (herdr/chat_sending.go), in the row it stays
						// in once it is.
						queued := ps.hdcWaiting(c, &st)
						for _, k := range ps.send.out(c, &st) {
							el := renderGroupEl([]herdr.ChatItem{k.V})
							if !k.Leaving {
								ps.send.row(k.Key, el, c.Now())
							}
							// Leaving, it failed: its words are back in the box.
							hdcExit(el, k.Leaving, 1, hdcLeaveD, hdcEaseOut)
						}
						a.hdcHandedCard(c, p, s, ps)
						a.hdcQueuedStack(c, p, ps, &st, queued)
					}
				})
				a.hdcCiteTick(c, ps) // hdc_cite.go
			})
			a.hdcToBottom(c, p, ps, showsWorking)
			a.hdcTimeline(c, p, s.store, &st, ps, all, wrap) // hdc_timeline.go
			a.hdcFindBar(c, p, ps, all)                      // hdc_find.go
		})
		a.hdcQuoteBar(c, p, s, ps, wrap) // hdc_quote.go
		ui.Column(c.Key("hdc-bottom")).FillWidth().Shrink(0).Padding(0, botR, 0, botL).Children(func() {
			a.hdcSwarmStrip(c, p, ps)
			if !a.lgSquadBar(c, p, leadSelRef(sel), 6.5) { // lg_battle.go
				a.leadStrip(c, p, leadSelRef(sel), 6.5) // lead_ui.go
			}
			a.hdcTodoBar(c, p, ps, st.Todos, showsWorking)
			a.hdcBarArea(c, p, s, ps, restart, bar, subagents, showsWorking, activity, turnStart, showScreen)
			a.hdcComposer(c, p, s, ps, st)
			a.hdcRewindDialog(c, p, s) // hdc_rewind.go
		})
	})
	ps.imgList = append(ps.imgList[:0], ps.imgNow...)
}

// hdcToBottom is the glass pill/circle that takes the reader back to the end,
// surfacing quiet monochrome information scent (unseen count or live dot) when
// new content arrived or the agent is working below.
func (a *App) hdcToBottom(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, working bool) {
	open := !ps.atBottom
	if !ps.toBottom.shown(open) {
		return
	}
	unseen := ps.unseenBelow
	wrap := ui.Row(c.Key("hdc-to-bottom")).Absolute().Bottom(9.75).Left(0).Right(0).Justify(ui.Center).PassThrough()
	var v float32
	if open {
		v = ps.toBottom.progress(wrap, open, hdcEnterD, hdcEaseOut)
	} else {
		v = ps.toBottom.progress(wrap, open, hdcLeaveD, hdcEaseOut)
	}
	sc := .9 + .1*v
	wrap.Opacity(v).Scale(sc, sc).Translate(0, 6*(1-v))
	wrap.Children(func() {
		label := i18n.T("herdr.chat.toBottom", "Scroll to bottom")
		if unseen > 0 {
			label = i18n.T("chat.followNewMessages", "Jump to {{count}} new", "count", unseen)
		} else if working {
			label = i18n.T("chat.followLiveReply", "Follow live reply")
		}
		b := ui.ButtonBase(c.Key("btn")).Height(26).Radius(13).Justify(ui.Center).AlignItems(ui.Center).Label(label).Tooltip(label).
			TransformOrigin(.5, .5)
		if unseen > 0 {
			b.Padding(0, 9, 0, 7).Gap(4)
		} else if working {
			b.Padding(0, 8, 0, 7).Gap(4)
		} else {
			b.Width(26)
		}
		// Translucent tinted pill without BackdropBlur so scrolling under this
		// floating button never splits the Metal render pass or runs 3 offscreen
		// blur passes per frame.
		bg, hbg, fg, hfg, ring := p.Popover.Alpha(.94), p.Popover, p.MutedForeground, p.Foreground, p.Border.Alpha(.75)
		shadow := ui.RGBA(0, 0, 0, .12)
		if p.Dark {
			bg, hbg, fg, hfg, ring = p.Muted.Alpha(.94), p.Muted, p.Foreground.Alpha(.75), p.Foreground, p.Input.Alpha(.75)
			shadow = ui.RGBA(0, 0, 0, .45)
		}
		if b.Hovered() {
			bg, fg = hbg, hfg
		}
		b.Background(bg).Border(1, ring).Shadow(0, 2, 10, 0, shadow).Transition(colorFade(150 * time.Millisecond))
		k := b.AnimateWith(scaleKey{}, 1-.08*boolf(b.Pressed()), 150*time.Millisecond, twEaseOut)
		b.Scale(k, k)
		fg = fadeColor(b, fgKey{}, fg, 150*time.Millisecond)
		b.Children(func() {
			ui.Icon(c, hdcsArrowDown).Size(15, 15).TextColor(fg)
			if unseen > 0 {
				badge := strconv.Itoa(unseen)
				if unseen > 99 {
					badge = "99+"
				}
				ui.Text(c, badge).FontSize(11).FontWeight(500).FontFeatures("tnum").TextColor(fg).SingleLine()
			} else if working {
				ui.Box(c.Key("live-dot")).Size(5, 5).Radius(2.5).Background(fg.Alpha(.7))
			}
		})
		if b.Clicked() && open {
			ps.unseenBelow = 0
			ps.following, ps.wheelLeft = true, false
			ps.olderKeep, ps.olderKeepID = false, ""
			ps.scroll.ScrollTo(0, math.MaxFloat32, ui.Animation{Duration: 320 * time.Millisecond, Ease: hdcEaseOut})
		}

	})
}

// hdcRestartLine is RestartLine: "Restarted · 14:02" across the chat.
func hdcRestartLine(c *ui.Context, p *theme.Palette, r *hdcRestart) {
	at := r.Finished
	if at.IsZero() {
		at = time.Now()
	}
	ui.Row(c.Key("hdc-restarted")).AlignItems(ui.Center).Gap(6.5).Children(func() {
		ui.Box(c).Height(1).Grow(1).Background(p.Border)
		ui.Icon(c, hdciRotateCw).Size(9.75, 9.75).TextColor(p.MutedForeground)
		ui.Text(c, i18n.T("herdr.restart.line", "Restarted · {{time}}", "time", at.Format("15:04"))).FontSize(11.5).TextColor(p.MutedForeground)
		ui.Box(c).Height(1).Grow(1).Background(p.Border)
	})
}

// hdcOutlineBtn is the small secondary text button (mgBtn) with an icon.
func hdcOutlineBtn(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string) ui.Element {
	return mgBtn(c, p, btnOpt{V: btnOutline, Sm: true, Icon: icon, Label: label})
}

// ---- the background reads (useEffect + async loops) ----

// hdcSuggestionEffect: Claude Code thinks up its suggestion a moment after
// a turn ends: read the prompt line a few times then, and not while it works.
func (a *App) hdcSuggestionEffect(sel *hdcSel, ps *hdcPaneSt) {
	pane := sel.Pane
	dep := pane.ID + "|" + pane.Agent + "|" + pane.AgentStatus
	if pane.Agent != "claude" || pane.AgentStatus == "working" || pane.AgentStatus == "blocked" {
		ps.suggestion = ""
		ps.effect("suggestion", dep, func(context.Context) {})
		return
	}
	b, id := sel.Backend, pane.ID
	ps.effect("suggestion", dep, func(ctx context.Context) {
		// The waits between reads, as iOS's readSuggestion: the last read is
		// some 13s after the turn, since a long turn's suggestion comes late.
		for _, d := range []time.Duration{300, 1500, 3500, 8000} {
			if !hdcSleep(ctx, d*time.Millisecond) {
				return
			}
			screen, err := b.Screen(ctx, id, true)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				continue
			}
			next := herdr.ClaudeSuggestion(screen)
			a.update(func() {
				if ctx.Err() == nil {
					ps.suggestion = next
				}
			})
			if next != "" {
				return
			}
		}
	})
}

var (
	hdcStatusIdleGrace = 2500 * time.Millisecond
	hdcStatusIdleStill = time.Minute
	hdcStatusIdlePoll  = 600 * time.Millisecond
	hdcStatusLivePoll  = time.Second
	hdcStatusWorkPoll  = 2 * time.Second
)

// hdcIdleWatch is how long a terminal is still read once herdr calls its
// agent done: a moment, as herdr says so while PreCompact hooks run; then as
// long as a spinner's counters move. It used to stop after a minute whatever
// the screen showed, so a longer compaction lost the Stop button (Discord:
// Blues). A screen that stands still is a dead one.
type hdcIdleWatch struct {
	liveAt, movedAt time.Time
	last            herdr.StatusLine
}

// goesOn: line was read at now (nil: no running spinner); read on?
func (w *hdcIdleWatch) goesOn(line *herdr.StatusLine, now time.Time) bool {
	if line == nil {
		return now.Sub(w.liveAt) <= hdcStatusIdleGrace
	}
	w.liveAt = now
	if *line != w.last {
		w.last, w.movedAt = *line, now
	}
	return now.Sub(w.movedAt) <= hdcStatusIdleStill
}

// hdcStatusEffect reads what the terminal says the agent is doing while it
// works (compacting, running hooks…), and for a moment after it stops.
func (a *App) hdcStatusEffect(sel *hdcSel, ps *hdcPaneSt) {
	pane := sel.Pane
	working := pane.AgentStatus == "working"
	dep := pane.ID + "|" + pane.SessionID + "|" + pane.Agent + "|" + pane.AgentStatus
	if !working {
		if e := ps.effects["status"]; e == nil || e.dep != dep {
			ps.statusLine = nil
			ps.elapsedFrom = time.Time{}
		}
	}
	if !working && (pane.Agent != "claude" || pane.AgentStatus == "blocked") {
		ps.effect("status", dep, func(context.Context) {})
		return
	}
	tap := ps.screenTap(sel.Backend, pane.ID)
	ps.effect("status", dep, func(ctx context.Context) {
		start := time.Now()
		watch := hdcIdleWatch{liveAt: start, movedAt: start}
		poll := hdcStatusIdlePoll
		if working {
			poll = hdcStatusWorkPoll
		}
		sub := tap.join(poll)
		defer sub.leave()
		for ctx.Err() == nil {
			var next *herdr.StatusLine
			read, ok := sub.next(ctx)
			if !ok {
				return
			}
			if read.err == nil {
				next = herdr.AgentStatusLineOf(read.screen)
			}
			if ctx.Err() != nil {
				return
			}
			if !working && (next == nil || !next.Live) {
				next = nil
			}
			if !working && !watch.goesOn(next, time.Now()) {
				a.update(func() {
					if ctx.Err() != nil {
						return
					}
					ps.statusLine = nil
					ps.elapsedFrom = time.Time{}
				})
				return
			}
			got := next
			// Redrawn only when what the view shows moves: the line read
			// every poll is mostly the one already shown, its clock counting
			// on from elapsedFrom.
			a.updateIf(func() bool {
				if ctx.Err() != nil {
					return false
				}
				was, wasFrom := ps.statusLine, ps.elapsedFrom
				ps.statusLine = got
				if got != nil && got.ElapsedMs >= 0 {
					from := time.Now().Add(-time.Duration(got.ElapsedMs) * time.Millisecond)
					// Whole seconds on a 2s poll: move only when it really jumps.
					if ps.elapsedFrom.IsZero() || ps.elapsedFrom.Sub(from).Abs() >= 3*time.Second {
						ps.elapsedFrom = from
					}
				}
				return !hdcSameStatusLine(was, got) || !ps.elapsedFrom.Equal(wasFrom)
			})
			d := hdcStatusIdlePoll
			switch {
			case working:
				d = hdcStatusWorkPoll
			case next != nil:
				d = hdcStatusLivePoll
			}
			sub.setEvery(d)
		}
	})
}

// hdcSameStatusLine reports whether a and b show the same: the view reads
// a line's text, whether it is live and whether it has a counter.
func hdcSameStatusLine(a, b *herdr.StatusLine) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Text == b.Text && a.Live == b.Live && (a.ElapsedMs >= 0) == (b.ElapsedMs >= 0)
}

// hdcEchoIfUnrecorded shows a command that keeps out of the transcript
// (Claude Code's /status and /cost, agy's /skills…) unless it shows up there
// in a moment, with what agy drew for it on its screen (hdc_agypanel.go).
func (a *App) hdcEchoIfUnrecorded(s *hdcState, ps *hdcPaneSt, message string) {
	if ps.panelStop != nil {
		ps.panelStop() // the panel after this is the next command's
		ps.panelStop = nil
	}
	ps.echoSeq++
	seq := ps.echoSeq
	pane := ps.sel.Pane
	name := pane.LocalCommand(message)
	if name == "" {
		return
	}
	st := s.store.State()
	after := ""
	if n := len(st.Items); n > 0 {
		after = st.Items[n-1].ID
	}
	echo := herdr.LocalCommandEcho{
		ID: "local-command:" + strconv.FormatInt(time.Now().UnixMilli(), 10) + ":" + name, Name: name,
		Text: strings.TrimSpace(message), AfterID: after, CountAtSend: herdr.CommandCount(st.Items, st.Queued, name), Time: time.Now(),
	}
	store := s.store
	session := pane.ID + "\x00" + pane.SessionID
	time.AfterFunc(hdcEchoAfter, func() {
		a.update(func() {
			now := store.State()
			if herdr.CommandCount(now.Items, now.Queued, name) > echo.CountAtSend {
				return
			}
			// The pane moved to another session meanwhile (/resume): the
			// command is the old session's, and an echo placed in the new
			// one stayed below everything said there.
			if p := ps.sel.Pane; now.Generation != st.Generation || p.ID+"\x00"+p.SessionID != session {
				return
			}
			agy := pane.AgyLocalCommand(message) != ""
			if agy && hdcAgyTookTurn(pane.AgentStatus, ps.sel.Pane.AgentStatus, st.Items, now.Items) {
				return
			}
			ps.echoes = append(ps.echoes, echo)
			// Unless another was sent meanwhile: the panel is that one's.
			if agy && ps.echoSeq == seq {
				a.hdcAgyPanelWatch(ps, echo.ID, session)
			}
		})
	})
}

// The transcript's and the bottom's side paddings in hdc-chat (which pads
// its left by 9.75): the rows keep 19.5 left and 39 right (the timeline's
// room), the composer 0 and 8.125. With a Chat Width set and room to
// spare, both centre on one column of that width: the rows' text and the
// composer's box share their edges, as in Alma's chat (cmpInColumn).
func (a *App) hdcColumn(w float32) (rowsL, rowsR, botL, botR float32) {
	const chatPadL = 9.75
	rowsL, rowsR, botL, botR = 19.5, 39, 0, 8.125
	maxW := a.ccwMaxW()
	el, er := ccwExtra(w, maxW, chatPadL+rowsL, rowsR)
	if el == 0 && er == 0 {
		return
	}
	rowsL, rowsR = rowsL+el, rowsR+er
	// The column's edges, from hdc-chat's left: the composer's box spans it.
	left, right := chatPadL+rowsL, w-rowsR
	return rowsL, rowsR, left - chatPadL, w - right
}
