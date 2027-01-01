package app

// The IM stream of a bot room and a bot DM: an ordinary chat of bubbles, as
// Feishu and iMessage read. No reasoning folds, no tool cards, no step
// lists, no activity bars — a bot's turn is its answer, and a message with
// nothing to say draws no row at all. Normal Alma threads keep the chat
// list (chatview_list.go).

import (
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/ledger"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The stream's measures, in DIPs.
const (
	botIMBubbleR   = 14 // a bubble's corner
	botIMTailR     = 4  // the corner that points at its sender
	botIMAvatar    = 24 // a sender's round avatar
	botIMAvatarGap = 8  // avatar to bubble
	botIMGroupGap  = 16 // between two senders' groups
	botIMInsideGap = 4  // between two bubbles of one group
	botIMTextSize  = 14 // bubble text
	botIMTextLH    = 1.5
	botIMImgMaxW   = 300 // an image's widest, before the bubble's 72%
	botIMImgMaxH   = 280
	botIMImgR      = 12
	botIMHerdrMinW = 280 // a herdr card's narrowest under a short bubble
)

// botIMMaxPct is a bubble's widest share of the list.
const botIMMaxPct = 72

// botIMThread reports whether the thread reads as an IM chat: a bot room's
// thread, or a bot's 1:1 DM unless DMs use the chat view (bots_dm_view.go).
func (a *App) botIMThread(threadID string) bool {
	if threadID == "" {
		return false
	}
	return a.botRoomFor(threadID) != nil || a.botDMFor(threadID) != nil && !a.botDMChatView()
}

// chatOrBotIM is the thread's messages: the IM stream in a bot room or a bot
// DM, the chat list in every other thread.
func (a *App) chatOrBotIM(c *ui.Context, p *theme.Palette, ts *threadState) {
	if ts != nil && a.botIMThread(ts.id) {
		a.botIMChat(c, p, ts)
		return
	}
	a.chat(c, p, ts)
}

// botDMFor is the bot whose DM thread this is, if any.
func (a *App) botDMFor(threadID string) *api.BotProfile {
	if threadID == "" {
		return nil
	}
	for i := range a.bots.bots {
		if dm := a.bots.bots[i].DmThreadID; dm != nil && *dm == threadID {
			return &a.bots.bots[i]
		}
	}
	return nil
}

// botTitled is the bot whose own 1:1 chat this thread is: its title is the
// bot's face and name. The default bot's chat is Alma's own conversation,
// which goes by hers.
func (a *App) botTitled(threadID string) *api.BotProfile {
	if b := a.botDMFor(threadID); b != nil && !b.IsDefault {
		return b
	}
	return nil
}

// botTitleFace is a bot's face beside its name in a title. At rest whatever
// the bot is doing: its row in the sidebar and the chat itself say that.
func botTitleFace(c *ui.Context, p *theme.Palette, bot *api.BotProfile, size float32, slot string) ui.Element {
	mood := botMoodIdle
	if !bot.Enabled {
		mood = botMoodSleep
	}
	return botAvatarLive(c.Key("title-face"), p, bot.Avatar, bot.Color, bot.Slug, size, mood, slot, true)
}

// botIMSender is who a row of the stream belongs to.
type botIMSender struct {
	key    string // identity: rows of one sender in one group
	slug   string
	name   string
	avatar *string
	color  string
	self   bool   // the user's own message, on the right
	ran    string // what a bot's reply was written with, beside its name
}

// botIMSenderOf reads a message's sender: the user, the botAuthor the server
// stamped on a bot's reply, or — a DM carries no botAuthor — the bot the
// thread belongs to.
func (a *App) botIMSenderOf(ts *threadState, m *api.Message) botIMSender {
	if m.Role() == "user" {
		return botIMSender{key: "self", self: true}
	}
	if raw := m.Metadata.Extra["botAuthor"]; len(raw) > 0 {
		if s := botIMSenderOfRaw(raw); s.key != "" {
			return s
		}
	}
	if b := a.botDMFor(ts.id); b != nil {
		return botIMSenderOfMeta(botAuthorMetaOf(b))
	}
	return botIMSender{key: "bot"}
}

// botIMSenders keeps the sender each botAuthor names, by its JSON: a room's
// few bots stamp every message, and the stream asks each frame. A botAuthor
// that names nobody is kept as the zero sender.
var botIMSenders = struct {
	sync.Mutex
	m map[string]botIMSender
}{m: map[string]botIMSender{}}

// botIMSenderOfRaw is metadata.botAuthor as the stream's sender, the zero
// one when it names nobody.
func botIMSenderOfRaw(raw json.RawMessage) botIMSender {
	botIMSenders.Lock()
	defer botIMSenders.Unlock()
	s, ok := botIMSenders.m[string(raw)]
	if !ok {
		var ba api.BotAuthorMeta
		if json.Unmarshal(raw, &ba) == nil && (ba.Name != "" || ba.BotID != "") {
			s = botIMSenderOfMeta(ba)
		}
		if len(botIMSenders.m) >= 256 {
			clear(botIMSenders.m)
		}
		botIMSenders.m[string(raw)] = s
	}
	return s
}

// botIMSenderOfMeta is a BotAuthorMeta as the stream's sender.
func botIMSenderOfMeta(ba api.BotAuthorMeta) botIMSender {
	color := ""
	if ba.Color != nil {
		color = *ba.Color
	}
	key := ba.BotID
	if key == "" {
		key = ba.Slug
	}
	if key == "" {
		key = ba.Name
	}
	return botIMSender{key: "bot:" + key, slug: ba.Slug, name: ba.Name, avatar: ba.Avatar, color: color, ran: botRanLabel(ba.Name, ba.Harness, ba.ModelName)}
}

// botAuthorMetaOf is a BotProfile as metadata.botAuthor.
func botAuthorMetaOf(b *api.BotProfile) api.BotAuthorMeta {
	color := b.Color
	return api.BotAuthorMeta{BotID: b.ID, Slug: b.Slug, Name: b.Name, Avatar: b.Avatar, Color: &color}
}

// botIMRow is one message of the stream, with what its neighbours say about
// it: whether it opens its sender's group (avatar and name), whether it ends
// it (the tightened corner), the centered time separator above it, and the
// air above it.
type botIMRow struct {
	msg  *api.Message
	s    botIMSender
	t    time.Time
	dm   bool // a bot DM: no avatar, no name
	live bool // the reply still streaming
	head bool
	tail bool
	sep  string
	gap  float32
}

// botIMVisible reports whether a message has anything the stream shows: text
// with words, or a file. A tool-only or reasoning-only message draws no row,
// and neither does what the chat list hides (msgRow): a system notice, a
// compaction's summary or indicator, Alma's reminder to keep a promise
// (personalNudge, whose "[System: Your last message told the user…" showed
// as the user's bubble: Discord: junjie), startup recovery's envelope
// (recoveryInjected, whose "[System: The app was restarted…" did the same:
// yetone, 12-22), a silent reply, a repeated one.
func botIMVisible(m *api.Message) bool {
	if m.Role() == "system" || msgMetaBool(m, "isCompactionSummary") || msgMetaBool(m, "isCompactionIndicator") ||
		m.Role() == "user" && msgMetaBool(m, "personalNudge") || recoveryInjected(m) || n4IsSilentReply(m, false) || y1IsHiddenDuplicateReply(m) {
		return false
	}
	return botIMHasBubble(m) || len(botIMHerdrChats(m)) > 0 || len(botIMWidgets(m)) > 0
}

// botIMWidgets returns the finished generative-UI widget parts carried by a
// bot's message (from widgetRenderer or `alma send widget`).
func botIMWidgets(m *api.Message) []*api.Part {
	if m == nil || m.Role() != "assistant" {
		return nil
	}
	var out []*api.Part
	for i := range m.Message.Parts {
		pt := &m.Message.Parts[i]
		if msgToolName(pt) == "widgetRenderer" && !bpgStreaming(pt) {
			out = append(out, pt)
		}
	}
	return out
}

// botIMHerdrChats is the herdr chats a bot's reply carries cards for: the
// ones its tool calls opened, continued or showed (`alma herdr new|send|card`
// print the card line), and the one a report is about. The stream draws no
// tool rows, so these cards are the only way to them; a reply whose tool
// call opened a chat and said nothing else still shows, as its cards.
func botIMHerdrChats(m *api.Message) []n3aHerdrChat {
	if m.Role() != "assistant" {
		return nil
	}
	return n3aMessageChats(m, n3aChatsOf(m))
}

// botIMHerdrW is the herdr cards' narrowest: a card's own width under a
// bubble as short as "ok", inside the body's share of the stream.
func botIMHerdrW(r *botIMRow, avail float32) float32 {
	if avail <= 0 {
		return botIMHerdrMinW
	}
	return min(botIMHerdrMinW, avail*botIMBodyPct(r)/100)
}

// botIMCompletionText returns the user-facing result of an AttemptCompletion
// tool part, matching n3aPlainText and Android/iOS Bot IM streams.
func botIMCompletionText(pt *api.Part) string {
	if (pt.Type == "dynamic-tool" || strings.HasPrefix(pt.Type, "tool-")) && msgIsCompletion(msgToolName(pt)) {
		return n3aCompletionResult(pt)
	}
	return ""
}

// botIMHasBubble: the message has something for a bubble — words (including an
// AttemptCompletion result), a file, a voice capsule.
func botIMHasBubble(m *api.Message) bool {
	if _, ok := m.Voice(); ok {
		return true // a voice note, or a reply read aloud
	}
	for i := range m.Message.Parts {
		pt := &m.Message.Parts[i]
		switch {
		case pt.Type == "text" && botIMShowsText(pt.Text) && !botIMMarkerComing(m, pt):
			return true
		case pt.Type == "file" && pt.URL != "":
			return true
		default:
			if res := botIMCompletionText(pt); botIMShowsText(res) {
				return true
			}
		}
	}
	return false
}

// botIMMsgTime is a message's stamp: its createdAt, else its timestamp.
func botIMMsgTime(m *api.Message) time.Time {
	at := m.CreatedAt
	if at == "" {
		at = m.Timestamp
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return time.Time{}
	}
	return t.Local()
}

// botIMRows turns the thread's messages into the stream's rows: messages with
// nothing to show dropped, consecutive messages of one sender within 2
// minutes grouped, and a time separator after a pause of more than 5 minutes
// or a change of day. In a DM the new day opens a group and shows its date.
func (a *App) botIMRows(ts *threadState, msgs []api.Message) []botIMRow {
	const (
		groupGap = 2 * time.Minute
		sepGap   = 5 * time.Minute
	)
	rows := make([]botIMRow, 0, len(msgs))
	dm := a.botRoomFor(ts.id) == nil
	generating := a.generating[ts.id]
	tail := n1LiveTailIndex(msgs, generating)
	for i := range msgs {
		m := &msgs[i]
		if !botIMVisible(m) {
			continue
		}
		rows = append(rows, botIMRow{msg: m, s: a.botIMSenderOf(ts, m), t: botIMMsgTime(m), dm: dm, live: generating && i == tail})
	}
	sameGroup := func(a, b *botIMRow) bool {
		// A bot moved to another model says its name again. In its own chat
		// neither is drawn.
		if a.s.key != b.s.key || !dm && a.s.ran != b.s.ran {
			return false
		}
		if a.t.IsZero() || b.t.IsZero() {
			return true
		}
		return b.t.Sub(a.t) <= groupGap
	}
	for i := range rows {
		r := &rows[i]
		r.head = i == 0 || !sameGroup(&rows[i-1], r)
		r.tail = i == len(rows)-1 || !sameGroup(r, &rows[i+1])
		if i > 0 && !rows[i-1].t.IsZero() && !r.t.IsZero() {
			prev := &rows[i-1]
			newDay := !cvTeamSameDay(prev.t, r.t)
			if dm && newDay {
				prev.tail, r.head = true, true
				r.sep = czDayHM(r.t, true)
			} else if newDay || r.t.Sub(prev.t) > sepGap {
				r.sep = czTimeHM(r.t)
			}
		}
		switch {
		case i == 0:
			r.gap = 0
		case r.head:
			r.gap = botIMGroupGap
		default:
			r.gap = botIMInsideGap
		}
	}
	return rows
}

// botIMChat is the pane's content for a bot room or a bot DM: the stream,
// where a.chat draws the message list for every other thread.
func (a *App) botIMChat(c *ui.Context, p *theme.Palette, ts *threadState) {
	a.sfDrawn(c, ts.id)
	if ts.stale && ts.fetching == 0 {
		a.fetchThread(ts.id)
	}
	if a.chatShowsLoadState(ts) {
		a.chatLoading(c, p, ts)
		return
	}
	msgs := a.y2VisibleMsgs(ts, ts.data.Messages)
	pane := ui.Box(c.Key("bot-im-pane")).Grow(1).MinWidth(0).MinHeight(0)
	a.cmpNoteFree(pane)            // composer_expand.go
	a.mpThreadFade(c, pane, ts.id) // mp_messages.go
	pane.Children(func() {
		a.botIMList(c, p, ts, msgs)
		a.botIMApprovals(c, p, ts)
		a.botIMBrowserGuide(c, p, ts, msgs)
	})
}

// botIMApprovals is every approval this thread waits on, under the stream.
// The stream draws no tool rows, so the card a tool row would carry in
// Alma's chat — and msgPendingFooter leaves to it — has nowhere else to go:
// without it a bot DM said it needed permission and offered no way to give
// it (Discord: ekozhan).
func (a *App) botIMApprovals(c *ui.Context, p *theme.Palette, ts *threadState) {
	s := a.msgPending()
	var list []*api.ApprovalRequest
	for i := range s.approvals {
		if r := &s.approvals[i]; r.ThreadID == ts.id {
			list = append(list, r)
		}
	}
	if len(list) == 0 {
		return
	}
	el, er := a.botIMExtra(ts.id)
	ui.Scroll(c.Key("bot-im-approvals")).Shrink(0).MaxHeight(msgPendingApprovalsMaxH(c)).Children(func() {
		ui.Column(c).Gap(9.75).Padding(0, botIMPadX+er, 9.75, botIMPadX+el).Children(func() {
			for _, r := range list {
				ui.Column(c.Key(r.RequestID)).MaxWidth(468).MinWidth(300).Children(func() { a.msgApprovalCard(c, p, r) })
			}
		})
	})
}

// botIMBrowserGuide is the browser extension's guide, under the stream as
// the approvals are.
func (a *App) botIMBrowserGuide(c *ui.Context, p *theme.Palette, ts *threadState, msgs []api.Message) {
	el, er := a.botIMExtra(ts.id)
	a.browserGuide(c, p, ts, msgs, a.generating[ts.id], 0, botIMPadX+er, 9.75, botIMPadX+el)
}

// botIMList is the stream itself: a list of bubbles that follows the end as
// a chat does.
func (a *App) botIMList(c *ui.Context, p *theme.Palette, ts *threadState, msgs []api.Message) {
	rows := a.botIMRows(ts, msgs)
	ls := a.botIMListState(ts.id)
	if ls.AtEnd() && ts.unseenBelow > 0 {
		ts.unseenBelow = 0
	}
	a.botIMLoadEarlier(c, ts, msgs, ls)
	ls.Key = func(i int) any {
		if i >= 0 && i < len(rows) {
			return ledger.SendKey(rows[i].msg)
		}
		return i
	}
	split := cvSplitTreeOf(a.cvs.trees, a.current) != nil || a.cvTeamPaneBuilding()
	// The list's width from the last frame caps an image at the bubble's 72%
	// (chatList keeps its rows' width the same way).
	w0 := a.bots.imW[ts.id]
	if w0 <= 0 && !split && a.pc.mainNow > 0 {
		w0 = a.pc.mainNow
	}
	el, er := ccwExtra(w0, a.ccwMaxW(), botIMPadX, botIMPadX)
	avail := w0 - el - er
	list := ui.List(c, ls, len(rows), func(i int) {
		r := &rows[i]
		a.botIMRowView(c, p, ts, r, avail)
	})
	w := a.paneComposerW(list, split)
	if w <= 0 {
		w = w0
	}
	if w > 0 {
		a.botsEnsureMaps()
		a.bots.imW[ts.id] = w
		el, er = ccwExtra(w, a.ccwMaxW(), botIMPadX, botIMPadX)
	}
	list.FillWidth().Grow(1).Padding(9.75, botIMPadX+er, 13, botIMPadX+el)
	list.FontSmoothing(false) // as the chat list's (mainpane.go)
}

// botIMPadX is the stream's side padding.
const botIMPadX = 19.5

// botIMExtra is what the stream adds to each side so it keeps to Settings →
// Chat Width's centred column, as the chat list and the composer under it
// do: on a wide window a bot DM's (Alma's main conversation among them)
// bubbles ran from the window's left edge while the composer stood in the
// middle (Discord: tangcuyu, testForCat).
func (a *App) botIMExtra(threadID string) (el, er float32) {
	return ccwExtra(a.bots.imW[threadID], a.ccwMaxW(), botIMPadX, botIMPadX)
}

// botIMLoadEarlier pages back as the stream reaches its top, as the chat
// list does (lt_window.go). The stream keeps a list of its own, so it asks
// here rather than through chatList's.
func (a *App) botIMLoadEarlier(c *ui.Context, ts *threadState, msgs []api.Message, ls *ui.ListState) {
	if ts.lt.earlier <= 0 || ts.lt.loading || len(msgs) == 0 || a.client == nil {
		return
	}
	if first, last := ls.Visible(); last < first || first > 1 {
		return
	}
	if wait := time.Until(ts.lt.retryAt); wait > 0 {
		c.After(wait)
		return
	}
	a.ltFetchEarlier(ts, msgs[0].ID)
}

// botIMListState is this thread's list: at its end, gliding as a bot's reply
// comes in.
func (a *App) botIMListState(threadID string) *ui.ListState {
	a.botsEnsureMaps()
	ls := a.bots.imLists[threadID]
	if ls == nil {
		ls = &ui.ListState{
			FollowEnd:       true,
			FollowAnimation: &ui.Smooth,
			FollowFrameRate: sfStreamFPS,
			Estimate:        64,
		}
		a.bots.imLists[threadID] = ls
	}
	return ls
}

// botIMRow draws one message: its time separator, then the bubble — with the
// sender's avatar and name on a group's head — on the left for a bot, on the
// right for the user.
func (a *App) botIMRowView(c *ui.Context, p *theme.Palette, ts *threadState, r *botIMRow, avail float32) {
	ui.Column(c.Key("im-row-" + ledger.SendKey(r.msg))).Shrink(0).Children(func() {
		if r.sep != "" {
			ui.Row(c.Key("im-sep")).Padding(6.5, 0, 6.5, 0).Justify(ui.Center).Children(func() {
				ui.Text(c, r.sep).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Unselectable()
			})
		}
		row := ui.Row(c.Key("im-line")).Margin(r.gap, 0, 0, 0).Gap(botIMAvatarGap).AlignItems(ui.Start)
		if r.s.self {
			row.Justify(ui.End)
		}
		hovered := row.Hovered()
		row.Children(func() {
			if r.s.self {
				a.botIMActions(c, p, ts, r, hovered) // bots_im_actions.go: on the bubble's outer side
			}
			if !r.s.self && !r.dm {
				// A sender's bubbles share one left edge: the avatar stands in
				// its column on the group's head only.
				slot := ui.Box(c.Key("im-av")).Width(botIMAvatar).Shrink(0)
				if r.head {
					a.botPicNeed(r.s.avatar)
					slot.Children(func() {
						botAvatar(c.Key("av"), p, r.s.avatar, r.s.color, botIMSeed(r.s), botIMAvatar, false)
					})
				}
			}
			col := ui.Column(c.Key("im-body")).Shrink(1).MinWidth(0).MaxWidthPercent(botIMBodyPct(r))
			herdrChats := !r.s.self && len(botIMHerdrChats(r.msg)) > 0
			widgets := []*api.Part(nil)
			if !r.s.self {
				widgets = botIMWidgets(r.msg)
			}
			named := r.head && !r.s.self && !r.dm && r.s.name != ""
			if herdrChats || len(widgets) > 0 || named && r.s.ran != "" {
				col.AlignItems(ui.Start) // the cards' or the name's width doesn't stretch a short bubble
			}
			col.Children(func() {
				if named {
					ui.Row(c.Key("im-name")).Gap(6).MaxWidthPercent(100).Margin(0, 0, 3, 0).Children(func() {
						ui.Text(c, r.s.name).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
							MaxLines(1).Ellipsis("…").MinWidth(0).Unselectable()
						if r.s.ran != "" {
							ui.Text(c, r.s.ran).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(.6)).
								MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0).Unselectable()
						}
					})
				}
				if botIMHasBubble(r.msg) {
					a.botIMBubble(c, p, ts, r, avail)
				}
				// What stands under the bubble stands a block's space from it
				// and from its neighbours (chat_rhythm.go): these bring no
				// margin of their own.
				under := func() float32 {
					if botIMHasBubble(r.msg) {
						return chatBlock
					}
					return 0
				}()
				if len(widgets) > 0 {
					cardW := float32(600)
					if avail > 0 {
						w := avail * botIMBodyPct(r) / 100
						if !r.dm {
							w -= botIMAvatar + botIMAvatarGap
						}
						if w > 0 {
							cardW = min(w, 680)
						}
					}
					ui.Column(c.Key("im-widgets")).Width(cardW).MaxWidthPercent(100).Margin(under, 0, 0, 0).Gap(chatBlock).Children(func() {
						for _, pt := range widgets {
							a.bpGenUI(c, p, r.msg, pt)
						}
					})
					under = chatBlock
				}
				// The herdr chats the reply handed work to or points at: their
				// cards under its bubble, as Alma's chat list puts them under the
				// reply (n3a_herdrcards.go). The stream hides the tool rows that
				// print them, so without this the main conversation (Alma's DM)
				// named a chat no one could open (yetone, 12-22: hc:t1fx).
				if herdrChats {
					ui.Column(c.Key("im-herdr")).MinWidth(botIMHerdrW(r, avail)).Margin(under, 0, 0, 0).
						Children(func() { a.n3aHerdrCards(c, p, r.msg) })
				}
				if !r.s.self {
					a.d6RoutineChip(c, p, r.msg, r.live, chatTight)
				}
				a.n3aReactionChips(c, p, r.msg, r.s.self) // n3a_reactions.go
			})
			if !r.s.self {
				a.botIMActions(c, p, ts, r, hovered)
			}
		})
	})
}

// botIMSeed is a sender's avatar seed: its slug, else its name, as wherever
// else its face is drawn. A bot that never picked a face had another one
// beside its bubbles than on the room's bar, from its id.
func botIMSeed(s botIMSender) string {
	if s.slug != "" {
		return s.slug
	}
	return s.name
}

// botIMBubble is a message's bubble: its text and its images or files, in
// the card with its hairline for a bot and in Alma's chat's own user card
// for the user.
func (a *App) botIMBubble(c *ui.Context, p *theme.Palette, ts *threadState, r *botIMRow, avail float32) {
	bg, fg := p.Card, p.Foreground
	if r.s.self {
		// The user's turn as Alma's chat draws it (mz_user.go), not the
		// accent: in a dark theme that is a near-white #c6c8ce, and a long
		// message glared beside the stream's dark bubbles (yetone,
		// 2026-12-22).
		bg, fg = p.ChatUserBg, w3UserFg(p)
	}
	rad := [4]float32{botIMBubbleR, botIMBubbleR, botIMBubbleR, botIMBubbleR}
	if r.tail {
		if r.s.self || r.dm {
			rad[2] = botIMTailR // bottom right, toward its sender
		} else {
			rad[3] = botIMTailR // bottom left, toward the avatar
		}
	}
	bubble := ui.Column(c.Key("im-bubble")).Padding(8, 12).Gap(chatBlock).Radius(rad[0], rad[1], rad[2], rad[3]).
		Background(bg).Clip()
	// The bubble hugs its own content. Stretched across the body column, a
	// group's first bubble took the sender's name line's width, so "了" from
	// Product Manager sat in a bubble three times as wide as "了" from aaa
	// (yetone, 2026-12-22).
	bubble.AlignSelf(botIMBubbleAlign(r.s.self)).MaxWidthPercent(100)
	if r.s.self {
		w3Bubble(bubble, p) // w3_retro.go, as the chat's user card
	} else {
		// A bot's card keeps its hairline: in a dark theme the user's card
		// is the same step above the canvas, and the edge tells them apart.
		bubble.Border(1, p.Border.Alpha(.5))
	}
	bubble.Selectable()
	a.botIMMenu(c, bubble, ts, r.msg)         // bots_im_actions.go
	a.n3aFlashRow(c, p, ts, bubble, r.msg.ID) // a quote's jump lands here
	// An image's widest, inside the bubble's padding and the avatar's column.
	imgMaxW := float32(botIMImgMaxW)
	if avail > 0 {
		inner := avail*botIMBodyPct(r)/100 - 24 // the bubble's padding
		if !r.s.self {
			inner -= botIMAvatar + botIMAvatarGap
		}
		if inner > 0 {
			imgMaxW = min(imgMaxW, inner)
		}
	}
	bubble.Children(func() {
		a.botIMQuote(c, p, ts, r) // bots_im_actions.go: what a reply answers
		// A voice note, or a bot's reply the server read aloud: its capsule
		// at the top of the bubble, as Alma's chat puts it above the text
		// (Discord: October — bot voice replies vanished with the bubbles).
		if v, ok := r.msg.Voice(); ok {
			ui.Row(c.Key("vc")).Children(func() { a.vcCapsule(c, p, r.msg, v, r.s.self) })
		}
		drawn := false // a part above, which a heading stands off from
		renderWords := func(partIdx int, raw string) {
			// A reply's "\n\n" at its end drew two blank lines at the
			// bubble's foot.
			pieces := []string{raw}
			if !r.s.self {
				pieces = cvChristmasSplit(raw) // the stocking between each two
			}
			for j, piece := range pieces {
				if j > 0 {
					a.cvChristmasControl(c, r.msg.ID+"-"+strconv.Itoa(partIdx)+"-"+strconv.Itoa(j-1))
				}
				txt := strings.TrimSpace(piece)
				switch {
				case txt == "":
				case !r.s.self && botIMMarkdownRe.MatchString(txt):
					top := float32(0)
					if drawn {
						top = chatHeadPad(txt)
					}
					a.botIMMarkdownText(c, p, "im-md-"+strconv.Itoa(partIdx)+"-"+strconv.Itoa(j), txt, top)
					drawn = true
				default:
					a.botIMText(c, p, txt, fg, r.s.self)
					drawn = true
				}
			}
		}
		var seenText strings.Builder
		for i := range r.msg.Message.Parts {
			pt := &r.msg.Message.Parts[i]
			switch {
			case pt.Type == "text":
				if !botIMShowsText(pt.Text) || botIMMarkerComing(r.msg, pt) {
					continue
				}
				seenText.WriteString(pt.Text)
				seenText.WriteByte('\n')
				renderWords(i, pt.Text)
			case pt.Type == "file":
				if pt.URL == "" {
					continue
				}
				if strings.Contains(pt.MediaType, "image") {
					maxH := min(float32(botIMImgMaxH), imgMaxW)
					u, name, draw := a.msgShown(r.msg.Message.Parts, i) // msg_joined.go
					if !draw {
						continue
					}
					drawn = true
					a.msgImageFit(c, p, ts, u, name, imgMaxW, maxH, botIMImgR, false)
					continue
				}
				drawn = true
				a.botIMFile(c, p, pt, fg, r.s.self)
			default:
				if res := botIMCompletionText(pt); botIMShowsText(res) && !strings.Contains(seenText.String(), strings.TrimSpace(res)) {
					renderWords(i, res)
				}
			}
		}
	})
}

// botIMBubbleAlign is where a bubble sits in its body column: at the
// avatar's side for a bot, at the right edge for the user.
func botIMBubbleAlign(self bool) ui.Align {
	if self {
		return ui.End
	}
	return ui.Start
}

// botIMShowsText: a text part the stream shows — words, and not the "(no
// output)" a member who had nothing to add answers with, which the chat
// list hides too (n4IsSilentReply) (Discord: xssuper).
func botIMShowsText(s string) bool {
	return strings.TrimSpace(s) != "" && !n4IsWholeNoOutputSentinel(s)
}

// botIMMarkerComing: all a bot has written so far is the start of the
// Christmas marker (chatview_christmas.go), which never shows as letters.
func botIMMarkerComing(m *api.Message, pt *api.Part) bool {
	return pt.State == "streaming" && m.Role() == "assistant" && cvXmasPartial(pt.Text)
}

// botIMMarkdownRe: a bot's text written in Markdown — a table, code, a link,
// bold, strikethrough, a heading, a list, a quote or an HTML tag. Such a
// bubble renders it, as Alma's own replies do; before, a member's table
// showed as '| a | b |' runs and its `code` and [links](…) as typed
// (Discord: xssuper). An HTML tag counts too: a model's stray "</p>" at the
// end of a reply is HTML the chat list's Markdown drops, and plain text
// drew it as typed (X: @MindfulReturn).
var botIMMarkdownRe = lazyre.New(`(?m)^\s*\|.*\|\s*$|` + "`" + `|\]\(|\*\*|__|~~|</?[A-Za-z][A-Za-z0-9-]*(?:\s[^<>]*)?/?>|^\s{0,3}(?:#{1,6}\s|[-*+]\s|\d+[.)]\s|>)`)

// botIMTableRe: a Markdown table's delimiter row, "|---|:--:|".
var botIMTableRe = lazyre.New(`(?m)^\s*\|?\s*:?-{3,}:?\s*(?:\|\s*:?-{3,}:?\s*)+\|?\s*$`)

// botIMBodyPct is how wide a message's bubble may grow, in percent of the
// stream: 72, as a messenger's, but a bot's reply that carries a table
// takes the chat column, as Alma's chat gives a table, so a report's
// columns fit instead of being cut at the bubble's edge — an eight-column
// stock table showed its last column as "-96" (X: @MindfulReturn).
func botIMBodyPct(r *botIMRow) float32 {
	if r.s.self {
		return botIMMaxPct
	}
	if len(botIMWidgets(r.msg)) > 0 {
		return 92
	}
	for i := range r.msg.Message.Parts {
		pt := &r.msg.Message.Parts[i]
		txt := ""
		if pt.Type == "text" {
			txt = pt.Text
		} else {
			txt = botIMCompletionText(pt)
		}
		if txt != "" && botIMTableRe.MatchString(txt) {
			return 100
		}
	}
	return botIMMaxPct
}

type botIMMd struct {
	base *markdown.Theme
	fg   ui.Color
	o    markdown.Options
}

var botIMMds = map[*App]*botIMMd{}

// botIMMarkdownText is a bot's Markdown text in its bubble: Alma's prose,
// at the bubble's 14px and 1.5, tables scrolling inside the bubble. key is
// its own within the bubble, as a reply can hold several texts; top is the
// space it adds above itself.
func (a *App) botIMMarkdownText(c *ui.Context, p *theme.Palette, key, text string, top float32) {
	s := a.msgMarkdown(p)
	m := botIMMds[a]
	if m == nil {
		m = &botIMMd{}
		botIMMds[a] = m
	}
	if m.base != s.prose.Theme || m.fg != p.Foreground {
		m.base, m.fg = s.prose.Theme, p.Foreground
		m.o = markdown.Options{}
		msgCopyOptions(&m.o, &s.prose)
		m.o.LinkIcon, m.o.LinkLabel, m.o.InlineEmoji = s.prose.LinkIcon, s.prose.LinkLabel, msgInlineEmoji
		m.o.Reveal = nil // a bubble lands whole
		th := *s.prose.Theme
		k := th.FontSize / botIMTextSize
		th.BlockSpacing *= k
		th.ListPadding *= k
		th.ListItemPadding *= k
		th.NestedListIndent *= k
		th.NestedListSpacing *= k
		th.FontSize, th.LineHeight = botIMTextSize, botIMTextLH
		th.Text, th.Marker, th.QuoteText = p.Foreground, p.Foreground, p.Foreground
		m.o.Theme = &th
	}
	ui.Column(c.Key(key)).Margin(top, 0, 0, 0).MinWidth(0).Shrink(1).Children(func() {
		markdown.View(c, strings.TrimSpace(text), &m.o)
	})
}

// botIMText is a bubble's text, 14px at 1.5, with @mentions in the accent.
func (a *App) botIMText(c *ui.Context, p *theme.Palette, text string, fg ui.Color, self bool) {
	spans := botIMSpans(text, p, self)
	if len(spans) == 1 && spans[0].Color == (ui.Color{}) {
		ui.Text(c, text).FontSize(botIMTextSize).LineHeight(botIMTextLH).TextColor(fg).Wrap()
		return
	}
	ui.RichText(c, spans...).FontSize(botIMTextSize).LineHeight(botIMTextLH).TextColor(fg).Wrap()
}

// botIMSpans splits text on @mentions: each one takes the accent color, a
// heavier weight and a tint behind it, inline, as a chat shows who a message
// calls.
func botIMSpans(text string, p *theme.Palette, self bool) []ui.Span {
	col, tint := p.Primary, p.Primary.Alpha(.1)
	var spans []ui.Span
	rest := text
	for {
		i := strings.IndexByte(rest, '@')
		if i < 0 {
			break
		}
		j := i + 1
		for j < len(rest) {
			r, sz := utf8.DecodeRuneInString(rest[j:])
			if r == '_' || r == '-' || r == '.' || unicode.IsLetter(r) || unicode.IsDigit(r) {
				j += sz
				continue
			}
			break
		}
		if j == i+1 { // a bare @: keep it as text and look on
			if i > 0 {
				spans = append(spans, ui.Span{Text: rest[:i]})
			}
			spans = append(spans, ui.Span{Text: "@"})
			rest = rest[i+1:]
			continue
		}
		if i > 0 {
			spans = append(spans, ui.Span{Text: rest[:i]})
		}
		spans = append(spans, ui.Span{Text: rest[i:j], Color: col, Weight: 600,
			Background: tint, Radius: 4, BackgroundPadding: 1})
		rest = rest[j:]
	}
	if rest != "" || len(spans) == 0 {
		spans = append(spans, ui.Span{Text: rest})
	}
	return spans
}

// botIMFile is a file part that is not an image: a small card in the bubble.
func (a *App) botIMFile(c *ui.Context, p *theme.Palette, pt *api.Part, fg ui.Color, self bool) {
	name := pt.Filename
	if name == "" {
		name = "Unknown file"
	}
	chip, meta := p.Background.Alpha(.55), p.MutedForeground
	// A click opens it, a drag takes it out, as the chat list's file card
	// (msgFilePart); a data: file has the Download button. Before, the chip
	// did nothing (Discord: fan).
	row := ui.Row(c.Key("im-file")).Gap(8).AlignItems(ui.Center)
	if w4IsGalleryAttachment(pt.URL) {
		a.w4AttachmentCard(pt.URL, row) // w4_open.go
		a.ux59DragAttachment(row, pt.URL)
	}
	row.Children(func() {
		ui.Box(c.Key("ic")).Padding(5.5).Radius(radiusSm).Background(chip).Children(func() {
			ui.Icon(c, msgFileIcon(msgFileKind(name))).Size(15, 15).TextColor(meta)
		})
		ui.Column(c.Key("txt")).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, name).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(fg).MaxLines(1).Ellipsis("…")
			if m := ux24FileMeta(name, ux24DataSize(pt.URL)); m != "" {
				ui.Text(c, m).FontSize(textXs).LineHeight(lhXs).TextColor(meta).MaxLines(1).Ellipsis("…")
			}
		})
		if strings.HasPrefix(pt.URL, "data:") {
			// fa1DataDownload's button, in the bubble's ink.
			label := i18n.T("chat.downloadFile", "Download file")
			b := ui.ButtonBase(c.Key("dl")).Padding(3.25).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).
				Label(label).Tooltip(label).Shrink(0)
			ink := meta
			if b.Hovered() {
				b.Background(chip)
				ink = fg
			}
			b.Transition(colorFade(hoverDuration))
			ink = fadeColor(b, fgKey{}, ink, hoverDuration)
			b.Children(func() { ui.Icon(c, apIDownload).Size(16, 16).TextColor(ink) })
			if b.Clicked() {
				if data, err := msgFetchImage(a.ctx, a.client, pt.URL, ""); err == nil {
					a.cvTeamLightboxDownload(&cvTeamLbImg{filename: name}, data)
				}
			}
		}
	})
}
