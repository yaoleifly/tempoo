package app

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Team page (#/team, TeamPage.tsx and components/team/*): the landing
// (join with a link / host a team) while this machine is on no team; then
// the channel rail, the channel header with search over the whole team,
// one timeline of people's posts and the team's Alma, the composer (reply,
// @ candidates, Alma's draft, ask toggle) and the members panel with the
// organizer's invite block. Live updates come over /ws/team.
//
// Elsewhere: the private pane a sidebar thread is dragged into
// (chatview_team_pane.go), images and the lightbox
// (chatview_team_images.go), the "Reply to this" selection toolbar and
// the deep links (chatview_team_links.go).

// cvTeamGroupWindow is GROUP_WINDOW_MS: one author's posts within it fold
// into one group.
const cvTeamGroupWindow = 5 * time.Minute

// cvTeamLinkRE is lib/teamInvite.ts LINK.
var (
	cvTeamLinkRE   = lazyre.New(`(https?://[^\s#,，]+)#([A-Za-z0-9_-]+)((?:\s*,\s*[A-Za-z0-9.-]+:\d{1,5})*)`)
	cvTeamFullWide = strings.NewReplacer("，", ",", "：", ":", "＃", "#", "．", ".", "／", "/")
	cvTeamMention  = lazyre.New(`(^|\s)@([^\s@]*)$`)
)

// cvTeamRow is one laid-out message (layout() in TeamMessages.tsx), built
// when the messages change, never per frame.
type cvTeamRow struct {
	id, slot          string
	slotKey           string
	rowKey            string
	dayKey            string
	head              bool
	day               string
	time              string
	name              string
	avatar            *string
	alma, mine        bool
	text              string
	tools             string
	repliedName       string
	repliedText       string
	repliedSlot       string
	repliedQuote      bool
	msg               *api.CVTeamMessage
	streamingEligible bool
}

func (r *cvTeamRow) cachedSlotKey() string {
	if r.slotKey == "" {
		r.slotKey = "tm-slot-" + r.id
	}
	return r.slotKey
}

func (r *cvTeamRow) cachedRowKey() string {
	if r.rowKey == "" {
		r.rowKey = "row-" + r.id
	}
	return r.rowKey
}

func (r *cvTeamRow) cachedDayKey() string {
	if r.dayKey == "" {
		r.dayKey = "day-" + r.id
	}
	return r.dayKey
}

// cvTeamHit is a search hit, its snippet split around the match.
type cvTeamHit struct {
	id, thread, slot string
	name             string
	avatar           *string
	alma             bool
	where, when      string
	pre, match, post string
}

type cvTeamState struct {
	ts teamState // the Settings → Team helpers: avatars, copy, people

	// A member's name being edited (team_nicknames.go): yours renames you,
	// another's sets their nickname here.
	memEdit, memEditText string
	memEditFocus         bool
	memMenu              bzMenu

	entered      bool
	status       *api.TeamStatus
	counts       *api.CVTeamStatusCounts
	channels     []api.CVTeamChannel
	members      *api.TeamMembers
	policy       *api.TeamPolicy
	avatars      map[string]*string
	selected     string
	shown        string
	msgs         []api.CVTeamMessage
	rows         []cvTeamRow
	rowsDirty    bool
	epoch        int
	loading      bool
	loadErr      string
	generating   bool
	pinned       bool
	wheelLeft    bool    // a mouse wheel notch up let go of the end (hdc_chatview.go)
	restoreY     float32 // a remembered offset to apply once the channel lays out (-1: none)
	scroll       ui.ScrollState
	highlight    string
	flash        string
	flashGen     int
	membersOpen  bool
	archivedOpen bool

	// search
	searchText string
	searchQ    string
	searchOn   bool
	hits       []cvTeamHit
	hitsQ      string
	searchBusy bool
	searchErr  string
	searchGen  int
	searchLine [3]string // before, the query, after
	hitsScroll ui.ScrollState

	// composer
	draft        string
	replyTo      *api.CVTeamMessage
	replyQuote   *string
	askTeam      *bool
	replyAsk     *bool
	sending      bool
	sendErr      string
	quiet        string
	proposed     *api.CVTeamDraft
	pendingSlot  string
	composer     ui.Handle
	focusNext    bool
	caretTo      int
	marks        cmpMarks
	mentionHi    int
	mentionStart int
	mentionCaret int
	mentionQ     string
	dismissedFor *string
	cands        []string

	// rail
	adding   bool
	newName  string
	creating bool
	railH    ui.Handle
	railSeen bool // the add-channel input has held focus once

	// invite
	invite     *api.TeamInvite
	inviteCopy bool
	inviteGen  int // bumped per copy; the "copied" mark clears after its own
	inviteBusy string
	inviteErr  string

	// landing
	tab      string
	link     string
	name     string
	email    string
	landInit bool
	landBusy bool
	landErr  string
	joinLink string // a deep link's invite, until the status is known

	sock   *api.Socket
	cancel context.CancelFunc

	pane cvTeamPane // chatview_team_pane.go
	img  cvTeamImgs // chatview_team_images.go
	sel  cvTeamSel  // chatview_team_links.go

	md      markdown.Options
	mdTheme markdown.Theme
	mdDark  bool
	x2gen   int // x2_codetheme.go: a base46 change rebuilds
	mdReady bool

	// Viewport culling for long team channels (mirrors hdc_cull.go): rows far
	// out of sight stand in as empty boxes of their measured height instead of
	// rebuilding Markdown and chrome for hundreds of off-screen messages every frame.
	cull cvTeamCull
}

const cvTeamCullMargin float32 = 200

type cvTeamCull struct {
	w             float32
	dark          bool
	x2gen         int
	first         string
	on            bool
	fast          bool // true when every row has a valid cached height (collapse offscreen runs into spacers)
	rowsY, lo, hi float32
	sel           ui.Rect
	hasSel        bool
	heights       []float32
	ids           []string
	textLens      []int
}

var cvTeamStates = map[*App]*cvTeamState{}

func (a *App) cvTeam() *cvTeamState {
	st := cvTeamStates[a]
	if st == nil {
		st = &cvTeamState{pinned: true, restoreY: -1, tab: "join", caretTo: -1}
		cvTeamPaneLoad(st) // chatview_team_pane.go
		cvTeamStates[a] = st
	}
	return st
}

// cvTeamRoute is cvEnter's hook: entering /team refetches and opens the
// socket, any other route closes it.
func (a *App) cvTeamRoute(route string) {
	if route == "/team" {
		a.cvTeamEnter()
		return
	}
	if st := cvTeamStates[a]; st != nil && st.entered {
		a.cvTeamLeave(st)
	}
}

func (a *App) cvTeamEnter() {
	st := a.cvTeam()
	st.entered = true
	st.searchOn, st.searchText = false, ""
	if a.client == nil {
		return
	}
	a.cvTeamFetchStatus(st)
	if st.status != nil && cvTeamIn(st.status) {
		a.cvTeamFetchTeam(st)
	}
	if st.sock == nil {
		ctx, cancel := context.WithCancel(a.ctx)
		sock := &api.Socket{URL: a.client.WSURL("/ws/team")}
		sock.OnEvent = func(ev api.Event) { a.update(func() { a.cvTeamEvent(st, ev) }) }
		sock.OnConnect = func() {
			a.update(func() {
				if st.shown != "" {
					a.cvTeamSync(st, st.shown)
				}
			})
		}
		st.sock, st.cancel = sock, cancel
		go sock.Run(ctx)
	}
}

func (a *App) cvTeamLeave(st *cvTeamState) {
	st.entered = false
	if st.sock != nil {
		st.cancel()
		st.sock.Close()
		st.sock, st.cancel = nil, nil
	}
}

func cvTeamIn(s *api.TeamStatus) bool { return s.Mode == "host" || s.Mode == "member" }

// ---- fetches ----

func (a *App) cvTeamFetchStatus(st *cvTeamState) {
	client := a.client
	if client == nil {
		return
	}
	go func() {
		s, counts, err := client.CVTeamStatus(a.ctx)
		a.update(func() {
			if err != nil {
				return
			}
			was := st.status != nil && cvTeamIn(st.status)
			if !st.landInit {
				st.landInit = true
				st.name, st.email = s.Host.Name, s.Host.Email
			}
			st.status, st.counts, st.ts.status = s, counts, s
			st.rowsDirty = true
			a.cvTeamApplyJoin(st) // chatview_team_links.go
			if !was && cvTeamIn(s) {
				a.cvTeamFetchTeam(st)
			}
		})
	}()
}

// cvTeamFetchTeam loads what the in-team view reads: channels, members,
// policy, Alma's pending draft and the People records.
func (a *App) cvTeamFetchTeam(st *cvTeamState) {
	client := a.client
	if client == nil {
		return
	}
	a.cvTeamFetchChannels(st)
	go func() {
		m, err := client.TeamMembers(a.ctx)
		a.update(func() {
			if err == nil {
				a.cvTeamSetMembers(st, m)
			}
		})
	}()
	go func() {
		pol, err := client.TeamPolicy(a.ctx)
		a.update(func() {
			if err == nil {
				st.policy = pol
			}
		})
	}()
	go func() {
		d, err := client.CVTeamDraft(a.ctx)
		a.update(func() {
			if err == nil && d != nil {
				a.cvTeamTakeDraft(st, d)
			}
		})
	}()
	a.teamLoadPeople(&st.ts)
}

func (a *App) cvTeamFetchChannels(st *cvTeamState) {
	client := a.client
	if client == nil {
		return
	}
	go func() {
		chs, err := client.CVTeamChannels(a.ctx)
		a.update(func() {
			if err == nil {
				st.channels = chs
				a.updRestoreTeamChannelVerify(st)
			}
		})
	}()
}

func (a *App) cvTeamSetMembers(st *cvTeamState, m *api.TeamMembers) {
	st.members, st.ts.members = m, m
	st.avatars = map[string]*string{m.Organizer.ID: m.Organizer.Avatar}
	for i := range m.Members {
		st.avatars[m.Members[i].ID] = m.Members[i].Avatar
	}
	st.rowsDirty = true
}

// cvTeamLoad is load(id): the channel's messages, replacing the list.
func (a *App) cvTeamLoad(st *cvTeamState, id string) {
	client := a.client
	if client == nil {
		return
	}
	st.epoch++
	epoch := st.epoch
	st.loading, st.loadErr = true, ""
	go func() {
		list, err := client.CVTeamMessages(a.ctx, id)
		a.update(func() {
			if epoch != st.epoch {
				return
			}
			st.loading = false
			if err != nil {
				st.loadErr = teamErr(err)
				return
			}
			st.msgs = list
			st.rowsDirty = true
		})
	}()
}

// cvTeamSync is sync(id): fetch again and fold in what was missing.
func (a *App) cvTeamSync(st *cvTeamState, id string) {
	client := a.client
	if client == nil || id == "" {
		return
	}
	epoch := st.epoch
	go func() {
		list, err := client.CVTeamMessages(a.ctx, id)
		if err != nil {
			return
		}
		a.update(func() {
			if epoch != st.epoch {
				return
			}
			known := make(map[string]bool, len(st.msgs))
			for i := range st.msgs {
				known[st.msgs[i].ID] = true
			}
			added := false
			for _, m := range list {
				if !known[m.ID] {
					st.msgs = append(st.msgs, m)
					added = true
				}
			}
			if !added {
				return
			}
			sort.SliceStable(st.msgs, func(i, j int) bool {
				return cvTeamTime(st.msgs[i].Timestamp).Before(cvTeamTime(st.msgs[j].Timestamp))
			})
			st.rowsDirty = true
		})
	}()
}

func (a *App) cvTeamTakeDraft(st *cvTeamState, d *api.CVTeamDraft) {
	st.proposed = d
	st.selected = d.ThreadID
	st.draft = d.Text
	st.replyTo, st.replyQuote, st.replyAsk = nil, nil, nil
	st.pendingSlot = teamStr(d.ReplyToSlotID)
	st.focusNext = true
}

// cvTeamEvent is the /ws/team onmessage handler.
func (a *App) cvTeamEvent(st *cvTeamState, ev api.Event) {
	switch ev.Type {
	case "team_status":
		var d struct {
			State string `json:"state"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		a.cvTeamFetchStatus(st)
		if d.State == "connected" {
			a.cvTeamFetchChannels(st)
			a.cvTeamSync(st, st.shown)
		}
		return
	case "team_channels_changed":
		var d struct {
			Channels []api.CVTeamChannel `json:"channels"`
		}
		if json.Unmarshal(ev.Data, &d) == nil && d.Channels != nil {
			st.channels = d.Channels
		}
		return
	case "team_members_changed":
		var m api.TeamMembers
		if json.Unmarshal(ev.Data, &m) == nil {
			a.cvTeamSetMembers(st, &m)
		}
		return
	case "team_draft":
		var d api.CVTeamDraft
		if json.Unmarshal(ev.Data, &d) == nil && d.ThreadID != "" {
			a.cvTeamTakeDraft(st, &d)
		}
		return
	case "team_policy":
		var pol api.TeamPolicy
		if json.Unmarshal(ev.Data, &pol) == nil {
			st.policy = &pol
			st.quiet = ""
		}
		return
	case "message_added", "message_updated", "message_deleted", "thread_generating", "generation_error":
	default:
		return
	}
	if st.shown == "" || ev.ThreadID() != st.shown {
		return
	}
	switch ev.Type {
	case "thread_generating":
		var d struct {
			IsGenerating bool `json:"isGenerating"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		st.generating = d.IsGenerating
	case "generation_error":
		st.generating = false
	case "message_deleted":
		var d struct {
			ID        string `json:"id"`
			MessageID string `json:"messageId"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		out := st.msgs[:0]
		for _, m := range st.msgs {
			if m.ID != d.ID && m.ID != d.MessageID {
				out = append(out, m)
			}
		}
		st.msgs = out
		st.rowsDirty = true
	default:
		var m api.CVTeamMessage
		if json.Unmarshal(ev.Data, &m) != nil || m.ID == "" || m.Role == "" {
			return
		}
		for i := range st.msgs {
			if st.msgs[i].ID == m.ID {
				st.msgs[i] = m
				st.rowsDirty = true
				return
			}
		}
		st.msgs = append(st.msgs, m)
		st.rowsDirty = true
	}
}

// ---- text ----

func cvTeamTime(iso string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, iso)
	if err != nil {
		return time.Time{}
	}
	return t.Local()
}

func cvTeamTimeOf(iso string) string {
	t := cvTeamTime(iso)
	if t.IsZero() {
		return ""
	}
	return fxSysTimeHM2(t) // system locale (fx_sysdates.go)
}

func cvTeamSameDay(a, b time.Time) bool {
	return a.Year() == b.Year() && a.YearDay() == b.YearDay()
}

func cvTeamDayOf(iso string) string {
	t := cvTeamTime(iso)
	if t.IsZero() {
		return ""
	}
	now := time.Now()
	switch {
	case cvTeamSameDay(t, now):
		return i18n.T("team.common.today", "")
	case cvTeamSameDay(t, now.AddDate(0, 0, -1)):
		return i18n.T("team.messages.yesterday", "")
	}
	return fxSysLongWeekday(t)
}

// cvTeamWhenOf is the search hit's when: day · time.
func cvTeamWhenOf(iso string) string {
	t := cvTeamTime(iso)
	if t.IsZero() {
		return ""
	}
	now := time.Now()
	day := ""
	switch {
	case cvTeamSameDay(t, now):
		day = i18n.T("team.common.today", "")
	case t.Year() == now.Year():
		day = fxSysShortDay(t, false)
	default:
		day = fxSysShortDay(t, true)
	}
	return day + " · " + fxSysTimeHM2(t)
}

// cvTeamTextOf is textOf: the text parts, or an AttemptCompletion's result.
func cvTeamTextOf(m *api.CVTeamMessage) string {
	var b strings.Builder
	for _, pt := range m.Parts {
		if pt.Type == "text" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(pt.Text)
		}
	}
	s := strings.TrimSpace(b.String())
	if s != "" || m.Role != "assistant" {
		return s
	}
	for _, pt := range m.Parts {
		if pt.Type == "tool-AttemptCompletion" {
			var out struct {
				Result string `json:"result"`
			}
			if json.Unmarshal(pt.Output, &out) == nil {
				return strings.TrimSpace(out.Result)
			}
			return ""
		}
	}
	return ""
}

func cvTeamAuthorOf(m *api.CVTeamMessage) string {
	if m.Role == "assistant" {
		return "Alma"
	}
	if au := m.Metadata.TeamAuthor; au != nil {
		return teamShownName(au.MemberID, au.Name)
	}
	return i18n.T("team.common.someone", "")
}

func cvTeamAuthorID(m *api.CVTeamMessage) string {
	if m.Metadata.TeamAuthor != nil {
		return m.Metadata.TeamAuthor.MemberID
	}
	return ""
}

func cvTeamImages(m *api.CVTeamMessage) int {
	n := 0
	for _, pt := range m.Parts {
		if pt.Type == "file" && pt.URL != "" && strings.HasPrefix(pt.MediaType, "image/") {
			n++
		}
	}
	return n
}

func cvTeamTools(m *api.CVTeamMessage) int {
	n := 0
	for _, pt := range m.Parts {
		if strings.HasPrefix(pt.Type, "tool-") || pt.Type == "dynamic-tool" {
			n++
		}
	}
	return n
}

func cvTeamTrunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func (st *cvTeamState) myID() string {
	if st.status != nil && st.status.Me != nil {
		return st.status.Me.ID
	}
	return ""
}

func (st *cvTeamState) avatarOf(m *api.CVTeamMessage) *string {
	if id := cvTeamAuthorID(m); id != "" {
		if av, ok := st.avatars[id]; ok && av != nil {
			return av
		}
	}
	if m.Metadata.TeamAuthor != nil {
		return m.Metadata.TeamAuthor.Avatar
	}
	return nil
}

// cvTeamLayout is layout(messages): heads, day rules, and the per-row text.
func (st *cvTeamState) layout() {
	st.rows = st.rows[:0]
	bySlot := make(map[string]*api.CVTeamMessage, len(st.msgs))
	for i := range st.msgs {
		bySlot[st.msgs[i].Slot()] = &st.msgs[i]
	}
	my := st.myID()
	var prev *api.CVTeamMessage
	prevDay := ""
	for i := range st.msgs {
		m := &st.msgs[i]
		day := cvTeamDayOf(m.Timestamp)
		newDay := day != prevDay
		same := prev != nil && prev.Role == m.Role && cvTeamAuthorID(prev) == cvTeamAuthorID(m) &&
			teamStr(m.Metadata.ReplyToSlotID) == "" &&
			cvTeamTime(m.Timestamp).Sub(cvTeamTime(prev.Timestamp)) < cvTeamGroupWindow
		alma := m.Role == "assistant"
		r := cvTeamRow{
			id: m.ID, slot: m.Slot(), head: newDay || !same, time: cvTeamTimeOf(m.Timestamp),
			name: cvTeamAuthorOf(m), avatar: st.avatarOf(m), alma: alma,
			mine: !alma && my != "" && cvTeamAuthorID(m) == my, text: cvTeamTextOf(m), msg: m,
		}
		if newDay {
			r.day = day
		}
		if alma {
			if n := cvTeamTools(m); n > 0 {
				r.tools = teamPlural("team.messages.usedTools", n)
			}
		}
		if rs := teamStr(m.Metadata.ReplyToSlotID); rs != "" {
			if rm := bySlot[rs]; rm != nil {
				r.repliedName, r.repliedSlot = cvTeamAuthorOf(rm), rs
				if q := teamStr(m.Metadata.Quote); q != "" {
					r.repliedText, r.repliedQuote = q, true
				} else {
					r.repliedText = cvTeamTrunc(cvTeamTextOf(rm), 160)
				}
			}
		}
		st.rows = append(st.rows, r)
		prev, prevDay = m, day
	}
	if n := len(st.rows); n > 0 {
		st.rows[n-1].streamingEligible = true
	}
	st.rowsDirty = false
}

// cvTeamSnippet is Snippet: the sentence around the first match.
func cvTeamSnippet(text, query string) (pre, match, post string) {
	q := []rune(strings.ToLower(strings.TrimSpace(query)))
	r := []rune(text)
	at := -1
	if len(q) > 0 {
	outer:
		for i := 0; i+len(q) <= len(r); i++ {
			for j := range q {
				if unicode.ToLower(r[i+j]) != q[j] {
					continue outer
				}
			}
			at = i
			break
		}
	}
	if at < 0 {
		return string(r[:min(len(r), 200)]), "", ""
	}
	start := max(0, at-70)
	end := min(len(r), at+len(q)+130)
	pre = string(r[start:at])
	if start > 0 {
		pre = "…" + pre
	}
	match = string(r[at : at+len(q)])
	post = string(r[at+len(q) : end])
	if end < len(r) {
		post += "…"
	}
	return pre, match, post
}

func (a *App) cvTeamSearch(st *cvTeamState, q string) {
	st.searchGen++
	gen := st.searchGen
	st.searchQ, st.searchOn = q, true
	st.searchBusy, st.searchErr = true, ""
	client := a.client
	if client == nil {
		return
	}
	my := st.myID()
	go func() {
		list, err := client.CVTeamSearch(a.ctx, q)
		a.update(func() {
			if gen != st.searchGen {
				return
			}
			st.searchBusy = false
			if err != nil {
				st.searchErr = teamErr(err)
				return
			}
			st.hitsQ = q
			st.hits = st.hits[:0]
			for i := range list {
				h := &list[i]
				alma := h.Role == "assistant"
				hit := cvTeamHit{id: h.ID, thread: h.ThreadID, slot: h.Slot(), alma: alma, avatar: st.avatarOf(h),
					when: cvTeamWhenOf(h.Timestamp)}
				hit.name = cvTeamAuthorOf(h)
				if !alma && my != "" && cvTeamAuthorID(h) == my {
					hit.name = i18n.T("team.search.you", "")
				}
				hit.where = "#" + h.ChannelName
				if h.ChannelKind == "thread" {
					hit.where = h.ChannelName
				}
				if text := cvTeamTextOf(h); text != "" {
					hit.pre, hit.match, hit.post = cvTeamSnippet(text, q)
				} else if n := cvTeamImages(h); n > 0 {
					hit.pre = teamPlural("team.search.images", n)
				}
				st.hits = append(st.hits, hit)
			}
			key := "team.search.results"
			if len(st.hits) == 0 {
				key = "team.search.noResults"
			}
			var line string
			if len(st.hits) == 0 {
				line = i18n.T(key, "", "query", q)
			} else {
				line = teamPlural(key, len(st.hits), "query", q)
			}
			st.searchLine = cvTeamSplitTag(line, "q")
			if len(st.hits) >= 50 {
				st.searchLine[2] += i18n.T("team.search.newest50", "")
			}
		})
	}()
}

// cvTeamSplitTag splits "a <t>b</t> c" into a, b, c.
func cvTeamSplitTag(s, tag string) [3]string {
	open, closing := "<"+tag+">", "</"+tag+">"
	i := strings.Index(s, open)
	j := strings.Index(s, closing)
	if i < 0 || j < i {
		return [3]string{s, "", ""}
	}
	return [3]string{s[:i], s[i+len(open) : j], s[j+len(closing):]}
}

// ---- page ----

func (a *App) cvTeamPage(c *ui.Context, p *theme.Palette) {
	st := a.cvTeam()
	if !st.entered {
		a.cvTeamEnter()
	}
	root := ui.Row(c.Key("cv-team")).Grow(1).Margin(-8, 0, 0, 0).MinHeight(0).AlignItems(ui.Stretch)
	root.Children(func() {
		if st.status == nil {
			return
		}
		if !cvTeamIn(st.status) {
			a.cvTeamLanding(c, p, st)
			return
		}
		a.cvTeamSyncChannel(st)
		a.cvTeamRail(c, p, st)
		col := ui.Column(c.Key("tm-main")).Grow(1).MinWidth(0)
		if st.pane.thread != "" {
			col.MinWidth(cvTeamTeamMinW)
		}
		col.Children(func() {
			a.cvTeamHeader(c, p, st)
			if st.searchOn {
				a.cvTeamResults(c, p, st)
			} else {
				a.cvTeamMessages(c, p, st)
			}
			if ch := st.channel(); ch != nil && ch.ArchivedAt != nil {
				a.cvTeamArchivedNote(c, p, st)
			} else {
				a.cvTeamComposer(c, p, st)
			}
			a.cvTeamPaneDrop(c, p, st, col)
		})
		if st.pane.thread != "" {
			a.cvTeamPaneView(c, p, st, root.Bounds().W)
		}
		if st.membersOpen {
			a.cvTeamMembers(c, p, st)
		}
		a.cvTeamSelToolbar(c, p, st) // chatview_team_links.go
		a.cvTeamLightbox(c, p, st)   // chatview_team_images.go
	})
}

func (st *cvTeamState) channelID() string {
	if st.selected != "" {
		return st.selected
	}
	for i := range st.channels {
		if st.channels[i].ArchivedAt == nil {
			return st.channels[i].ThreadID
		}
	}
	if len(st.channels) > 0 {
		return st.channels[0].ThreadID
	}
	return ""
}

func (st *cvTeamState) channel() *api.CVTeamChannel {
	id := st.channelID()
	for i := range st.channels {
		if st.channels[i].ThreadID == id {
			return &st.channels[i]
		}
	}
	return nil
}

func (st *cvTeamState) channelLabel() string {
	ch := st.channel()
	if ch == nil {
		return ""
	}
	if ch.Kind == "thread" {
		return ch.Name
	}
	return "#" + ch.Name
}

// cvTeamSyncChannel is the channelId effect: a new channel clears the
// list, takes its generating flag and loads; then rows and the pending
// reply target follow the messages.
func (a *App) cvTeamSyncChannel(st *cvTeamState) {
	if id := st.channelID(); id != st.shown {
		st.shown = id
		st.msgs = st.msgs[:0]
		st.rowsDirty = true
		st.pinned = true
		st.wheelLeft = false
		st.scroll.Y = math.MaxFloat32
		st.restoreY = cvTeamScrollRecall(id)
		st.generating = false
		if ch := st.channel(); ch != nil {
			st.generating = ch.Generating
		}
		if id != "" {
			a.cvTeamLoad(st, id)
		}
	}
	a.fa5TeamLangCheck(st) // fa5_team.go
	if st.rowsDirty {
		st.layout()
	}
	if st.pendingSlot != "" {
		for i := range st.msgs {
			if st.msgs[i].Slot() == st.pendingSlot {
				m := st.msgs[i]
				st.replyTo, st.replyQuote, st.replyAsk = &m, nil, nil
				st.pendingSlot = ""
				break
			}
		}
	}
}

// ---- landing ----

func (a *App) cvTeamLanding(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	T := i18n.T
	ui.Column(c).Grow(1).Justify(ui.Center).AlignItems(ui.Center).Padding(0, 26).Children(func() {
		ui.Column(c).Width(312).MaxWidth(312).Children(func() {
			ui.Text(c, T("team.landing.title", "")).FontSize(13).LineHeight(1.5).FontWeight(500).TextColor(p.Foreground)
			ui.Text(c, T("team.landing.intro", "")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Wrap().
				Margin(4.875, 0, 0, 0)
			ui.Row(c).Margin(19.5, 0, 0, 0).Gap(13).AlignItems(ui.Baseline).Children(func() {
				for _, tab := range [2]string{"join", "host"} {
					label := T("team.landing.joinWithLink", "")
					if tab == "host" {
						label = T("team.landing.hostTeam", "")
					}
					b := ui.ButtonBase(c.Key("tm-tab-" + tab)).Label(label)
					fg := p.MutedForeground
					if st.tab == tab || b.Hovered() {
						fg = p.Foreground
					}
					fg = fadeColor(b, fgKey{}, fg, hoverDuration)
					if b.Clicked() {
						st.tab = tab
					}
					b.Children(func() {
						ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(fg)
					})
				}
			})
			join := st.tab == "join"
			canJoin := cvTeamLinkRE.MatchString(cvTeamFullWide.Replace(st.link)) && !st.landBusy
			submit := func() {
				if join && !canJoin || !join && st.landBusy || a.client == nil {
					return
				}
				st.landBusy, st.landErr = true, ""
				client := a.client
				link, name, email := strings.TrimSpace(st.link), strings.TrimSpace(st.name), strings.TrimSpace(st.email)
				go func() {
					var err error
					if join {
						err = client.TeamJoinWithLink(a.ctx, link, name, email)
					} else {
						err = client.TeamEnableHost(a.ctx, 0, name, email, nil)
					}
					a.update(func() {
						st.landBusy = false
						if err != nil {
							st.landErr = teamErr(err)
							return
						}
						a.cvTeamFetchStatus(st)
					})
				}()
			}
			ui.Column(c).Margin(9.75, 0, 0, 0).Gap(6.5).Children(func() {
				onKey := func(k ui.TextKey) bool {
					if k.Key == ui.KeyEnter {
						submit()
						return true
					}
					return false
				}
				if join {
					if in := dataSInput(c, p, "tm-link", &st.link, "https://relay.alma.now/c/…#code", p.Foreground).OnTextKey(onKey); !fa5TeamDeep[st] {
						in.AutoFocus() // fa5_team.go: the name field takes it after a deep link
					}
				}
				ph := T("team.landing.yourName", "")
				if !join {
					ph = T("team.landing.yourNameOrganizer", "")
				}
				if in := dataSInput(c, p, "tm-name", &st.name, ph, p.Foreground).OnTextKey(onKey); join && fa5TeamDeep[st] {
					in.AutoFocus()
				}
				dataSInput(c, p, "tm-email", &st.email, T("team.landing.emailPlaceholder", ""), p.Foreground).OnTextKey(onKey)
				ui.Row(c).Padding(3.25, 0, 0, 0).Gap(9.75).AlignItems(ui.Center).Children(func() {
					label := T("team.common.join", "")
					if !join {
						label = T("team.common.startHosting", "")
					}
					disabled := !canJoin
					if !join {
						disabled = st.landBusy
					}
					if cvTeamOutlineButton(c.Key("tm-land-go"), p, label, st.landBusy, disabled) {
						submit()
					}
					if st.landErr != "" {
						ui.Text(c, st.landErr).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).Wrap().Shrink(1)
						return
					}
					note := T("team.landing.askOrganizer", "")
					if !join {
						note = T("team.landing.inviteAfter", "")
					}
					ui.Text(c, note).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap().Shrink(1)
				})
			})
		})
	})
}

// cvTeamOutlineButton is the small secondary text button (mgBtn), a
// spinner leading while busy.
func cvTeamOutlineButton(c *ui.Context, p *theme.Palette, label string, busy, disabled bool) bool {
	var icon *ui.SVG
	if busy {
		icon = cvaiLoaderCircle
	}
	return mgBtn(c, p, btnOpt{V: btnOutline, Sm: true, Icon: icon, Spin: busy, Label: label, Disabled: disabled}).Shrink(0).Clicked() && !disabled
}

// ---- small pieces ----

// cvTeamAlmaAvatar is AlmaAvatar: the app icon on a muted disc.
func cvTeamAlmaAvatar(c *ui.Context, p *theme.Palette, size float32) ui.Element {
	return ui.Box(c).Size(size, size).Radius(size / 2).Background(p.Muted).Clip().Shrink(0).
		Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		ui.Image(c, theme.AlmaIcon()).Size(size, size)
	})
}

// cvTeamGhostIcon is Button variant="ghost" size="icon-xs" in muted.
func cvTeamGhostIcon(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, size, iconPx float32, hoverFg bool) bool {
	b := ui.ButtonBase(c).Size(size, size).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Label(label).Tooltip(label).Shrink(0)
	fg := p.MutedForeground
	if b.Hovered() {
		bg := hoverFill(p)
		b.Background(bg)
		if hoverFg {
			fg = p.Foreground
		} else {
			fg = hoverText(p)
		}
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Children(func() { ui.Icon(c, icon).Size(iconPx, iconPx).TextColor(fg) })
	return b.Clicked()
}

// ---- rail ----

func (a *App) cvTeamRail(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	T := i18n.T
	s := st.status
	teamName := "Team"
	if s.Mode == "host" {
		if n := teamHostTeamName(s.Host); n != "" {
			teamName = n
		}
	} else if n := teamStr(s.Client.TeamName); n != "" {
		teamName = n
	}
	sel := st.channelID()
	ui.Column(c.Key("tm-rail")).Width(169).Shrink(0).BorderWidth(0, 1, 0, 0).BorderColor(p.Border.Alpha(0.6)).Children(func() {
		ui.Row(c).Height(35.75).Shrink(0).AlignItems(ui.Center).Padding(0, 13).Children(func() {
			ui.Text(c, teamName).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
		})
		ui.Scroll(c.Key("tm-rail-list")).Grow(1).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(0, 6.5, 9.75, 6.5).Gap(1.625).Children(func() {
				group := func(label string, top float32) {
					ui.Text(c, label).FontSize(11).LineHeight(1.4).TextColor(p.MutedForeground).Padding(top, 6.5, 1.625, 6.5)
				}
				group(T("team.rail.channels", ""), 6.5)
				nArchived, nShared := 0, 0
				archivedSel := false
				for i := range st.channels {
					ch := &st.channels[i]
					switch {
					case ch.ArchivedAt != nil:
						nArchived++
						archivedSel = archivedSel || ch.ThreadID == sel
					case ch.Kind == "thread":
						nShared++
					default:
						a.cvTeamChannelRow(c, p, st, ch, ch.ThreadID == sel)
					}
				}
				if s.Mode == "host" {
					a.cvTeamAddChannel(c, p, st)
				}
				if nShared > 0 {
					group(T("team.rail.sharedThreads", ""), 13)
					for i := range st.channels {
						if ch := &st.channels[i]; ch.ArchivedAt == nil && ch.Kind == "thread" {
							a.cvTeamChannelRow(c, p, st, ch, ch.ThreadID == sel)
						}
					}
				}
				if nArchived > 0 {
					show := st.archivedOpen || archivedSel
					b := ui.ButtonBase(c.Key("tm-archived-toggle")).Label(T("team.rail.archived", "")).Margin(13, 0, 0, 0).Height(16.25).
						Gap(3.25).Padding(0, 6.5).Radius(radiusMd).AlignItems(ui.Center)
					fg := p.MutedForeground
					if b.Hovered() {
						fg = p.Foreground
					}
					fg = fadeColor(b, fgKey{}, fg, hoverDuration)
					if b.Clicked() {
						st.archivedOpen = !show
					}
					rot := float32(0)
					if show {
						rot = 90
					}
					b.Children(func() {
						ic := ui.Icon(c, cvtiChevronRight).Size(11, 11).TextColor(fg).Shrink(0)
						ic.Rotate(fadeValue(ic, "rot", rot, hoverDuration))
						ui.Text(c, T("team.rail.archived", "")).FontSize(11).LineHeight(1.4).TextColor(fg).Grow(1)
						ui.Text(c, itoa(nArchived)).FontSize(11).LineHeight(1.4).TextColor(p.MutedForeground.Alpha(0.7))
					})
					if show {
						for i := range st.channels {
							if ch := &st.channels[i]; ch.ArchivedAt != nil {
								a.cvTeamChannelRow(c, p, st, ch, ch.ThreadID == sel)
							}
						}
					}
				}
			})
		})
	})
}

func (a *App) cvTeamChannelRow(c *ui.Context, p *theme.Palette, st *cvTeamState, ch *api.CVTeamChannel, active bool) {
	b := ui.ButtonBase(c.Key("tm-ch-"+ch.ThreadID)).Label(ch.Name).Height(22.75).Shrink(0).Padding(0, 6.5).Gap(4.875).
		Radius(radiusMd).AlignItems(ui.Center)
	fg, glyph := p.MutedForeground, p.MutedForeground.Alpha(0.6)
	switch {
	case active:
		b.Background(p.Muted)
		fg, glyph = p.Foreground, p.MutedForeground
	case b.Hovered():
		b.Background(rowHover(p))
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	if b.Clicked() {
		st.selected = ch.ThreadID
		st.searchOn, st.searchText = false, ""
	}
	b.Children(func() {
		switch {
		case ch.ArchivedAt != nil:
			ui.Icon(c, cvtiArchive).Size(13, 13).TextColor(glyph).Shrink(0)
		case ch.Kind == "thread":
			ui.Icon(c, cvtiMessageSquareText).Size(13, 13).TextColor(glyph).Shrink(0)
		default:
			ui.Text(c, "#").FontSize(textSm).LineHeight(lhSm).TextColor(glyph).Shrink(0)
		}
		ui.Text(c, ch.Name).FontSize(textSm).LineHeight(lhSm).TextColor(fg).MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
		if ch.Generating {
			ui.Box(c).Size(4.875, 4.875).Radius(2.4375).Background(p.Foreground.Alpha(0.6)).Shrink(0).
				Tooltip(i18n.T("team.common.almaAnswering", ""))
		}
	})
}

func (a *App) cvTeamAddChannel(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	T := i18n.T
	if !st.adding {
		label := T("team.rail.addChannel", "")
		b := ui.ButtonBase(c.Key("tm-add-ch")).Label(label).Height(22.75).Shrink(0).Padding(0, 6.5).Gap(4.875).
			Radius(radiusMd).AlignItems(ui.Center)
		fg := p.MutedForeground.Alpha(0.7)
		if b.Hovered() {
			b.Background(rowHover(p))
			fg = p.Foreground
		}
		b.Transition(colorFade(hoverDuration))
		fg = fadeColor(b, fgKey{}, fg, hoverDuration)
		if b.Clicked() {
			st.adding, st.newName, st.railSeen = true, "", false
		}
		b.Children(func() {
			ui.Icon(c, cvtiPlus).Size(13, 13).TextColor(fg).Shrink(0)
			ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(fg).Grow(1)
		})
		return
	}
	create := func() {
		n := strings.TrimSpace(st.newName)
		if n == "" || st.creating || a.client == nil {
			return
		}
		st.creating = true
		client := a.client
		go func() {
			ch, err := client.CVTeamCreateChannel(a.ctx, n)
			a.update(func() {
				st.creating = false
				if err != nil {
					return
				}
				st.newName, st.adding = "", false
				a.cvTeamFetchChannels(st)
				st.selected = ch.ThreadID
				st.searchOn = false
			})
		}()
	}
	ui.Row(c.Key("tm-add-form")).Height(22.75).Shrink(0).Padding(0, 6.5).Gap(4.875).Radius(radiusMd).AlignItems(ui.Center).
		Background(p.Muted.Alpha(0.5)).Children(func() {
		ui.Text(c, "#").FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground.Alpha(0.6)).Shrink(0)
		in := ui.TextInputBase(c.Key("tm-add-in"), &st.newName).Bind(&st.railH).AutoFocus().
			Placeholder(T("team.rail.newChannelPlaceholder", "")).PlaceholderColor(p.MutedForeground.Alpha(0.5)).
			TextColor(p.Foreground).FontSize(textSm).LineHeight(22.75 / textSm).Background(ui.Transparent).BorderWidth(0).
			Padding(0).Grow(1).MinWidth(0).Label(T("team.rail.newChannelName", "")).Disabled(st.creating).
			OnTextKey(func(k ui.TextKey) bool {
				switch k.Key {
				case ui.KeyEnter:
					create()
					return true
				case ui.KeyEscape:
					k.SetText("")
					st.newName, st.adding = "", false
					return true
				}
				return false
			})
		if in.Shortcut(0, ui.KeyEscape) {
			st.newName, st.adding = "", false
		}
		if in.Changed() {
			if norm := strings.ToLower(strings.Join(strings.Fields(st.newName), "-")); norm != st.newName &&
				!strings.HasSuffix(st.newName, " ") || strings.ContainsAny(st.newName, "ABCDEFGHIJKLMNOPQRSTUVWXYZ\t") {
				st.newName = cvTeamChannelName(st.newName)
			} else if strings.HasSuffix(st.newName, " ") {
				st.newName = cvTeamChannelName(st.newName)
			}
		}
		// onBlur: an empty form folds back into the button.
		if c.Focused(st.railH) {
			st.railSeen = true
		} else if st.railSeen && strings.TrimSpace(st.newName) == "" {
			st.adding, st.railSeen = false, false
		}
	})
}

// cvTeamChannelName is the input's replace(/\s+/g, '-').toLowerCase().
func cvTeamChannelName(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !space {
				b.WriteByte('-')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// ---- header ----

func (a *App) cvTeamHeader(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	T := i18n.T
	s := st.status
	ch := st.channel()
	ui.Row(c.Key("tm-head")).Height(35.75).Shrink(0).AlignItems(ui.Center).Padding(0, 16.25).Gap(9.75).Children(func() {
		label := "…"
		if ch != nil {
			label = st.channelLabel()
		}
		ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1)
		if ch != nil && ch.ArchivedAt != nil {
			ui.Text(c, T("team.header.archived", "")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
		}
		if s.Mode == "member" && s.Client.State != "connected" {
			conn := T("team.header.reconnecting", "")
			if s.Client.State == "error" {
				conn = teamStr(s.Client.LastError)
				if conn == "" {
					conn = T("team.header.disconnected", "")
				}
			}
			ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(func() {
				g5Spinner(c, 11, p.MutedForeground)
				ui.Text(c, conn).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).MaxLines(1)
			})
		}
		ui.Spacer(c)
		a.cvTeamSearchBox(c, p, st)
		if s.Mode == "host" && ch != nil {
			icon, label, tip := cvtiArchive, T("team.header.archiveChannel", ""), T("team.header.archiveChannelHint", "")
			if ch.ArchivedAt != nil {
				icon, label, tip = cvtiArchiveRestore, T("team.header.reopenChannel", ""), T("team.header.reopenChannel", "")
			}
			if fa5TeamGhost(c.Key("tm-archive"), p, icon, label, tip, 19.5, 13, false) {
				a.cvTeamSetArchived(st, ch.ArchivedAt == nil)
			}
		}
		a.cvTeamMembersToggle(c, p, st)
	})
}

func (a *App) cvTeamSetArchived(st *cvTeamState, archived bool) {
	id := st.channelID()
	client := a.client
	if id == "" || client == nil {
		return
	}
	go func() {
		ch, err := client.CVTeamSetArchived(a.ctx, id, archived)
		a.update(func() {
			if err != nil {
				a.pushToast(toastError, teamErr(err), "")
				return
			}
			for i := range st.channels {
				if st.channels[i].ThreadID == ch.ThreadID {
					st.channels[i].ArchivedAt = ch.ArchivedAt
				}
			}
		})
	}()
}

func (a *App) cvTeamSearchBox(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	T := i18n.T
	box := ui.Row(c.Key("tm-search")).Width(182).Height(22.75).Shrink(0).Gap(4.875).Padding(0, 6.5).Radius(radiusMd).
		AlignItems(ui.Center).Border(1, ui.Transparent)
	focus := box.FocusWithin()
	if focus || st.searchOn {
		box.Background(p.Background).BorderColor(p.Border)
	} else {
		box.Background(p.Muted.Alpha(0.5))
	}
	box.Transition(colorFade(hoverDuration))
	box.Children(func() {
		ui.Icon(c, cvtiSearch).Size(12, 12).TextColor(p.MutedForeground).Shrink(0)
		sin := ui.TextInputBase(c.Key("tm-search-in"), &st.searchText).Placeholder(T("team.header.searchMessages", "")).
			PlaceholderColor(p.MutedForeground.Alpha(0.7)).Label(T("team.header.searchMessages", "")).TextColor(p.Foreground).
			FontSize(textXs).LineHeight(lhXs).Background(ui.Transparent).BorderWidth(0).Padding(0).Grow(1).MinWidth(0).
			OnTextKey(func(k ui.TextKey) bool {
				switch k.Key {
				case ui.KeyEnter:
					if q := strings.TrimSpace(k.Text()); q != "" {
						a.cvTeamSearch(st, q)
					} else {
						st.searchOn = false
					}
					return true
				case ui.KeyEscape:
					k.SetText("")
					st.searchText, st.searchOn = "", false
					a.c2().teamFocus = 0 // c2: and blur, as the input does
					return true
				}
				return false
			})
		sin.FocusBind(&a.c2().teamFocus, 1) // c2_team.go
		if sin.Shortcut(0, ui.KeyEscape) {
			st.searchText, st.searchOn = "", false
			a.c2().teamFocus = 0
		}
		if st.searchText != "" || st.searchOn {
			b := ui.ButtonBase(c.Key("tm-search-x")).Size(19.5, 19.5).Margin(0, -3.25, 0, 0).Radius(radiusMd).
				Justify(ui.Center).AlignItems(ui.Center).Label(T("team.header.clearSearch", "")).Shrink(0)
			if b.Hovered() {
				bg := hoverFill(p)
				b.Background(bg)
			}
			if b.Clicked() {
				st.searchText, st.searchOn = "", false
			}
			b.Children(func() { ui.Icon(c, cvtiX).Size(11, 11).TextColor(p.MutedForeground) })
		}
	})
}

func (a *App) cvTeamMembersToggle(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	T := i18n.T
	s := st.status
	type person struct {
		name   string
		avatar *string
	}
	var people [3]person
	n, total := 0, 1
	if st.members != nil {
		people[0] = person{st.members.Organizer.Name, st.members.Organizer.Avatar}
	} else {
		people[0] = person{s.Host.Name, s.Host.Avatar}
	}
	n = 1
	if st.members != nil {
		for i := range st.members.Members {
			m := &st.members.Members[i]
			if m.Status != "active" {
				continue
			}
			total++
			if n < 3 {
				people[n] = person{m.Name, m.Avatar}
				n++
			}
		}
	}
	label := T("team.header.showMembers", "")
	if st.membersOpen {
		label = T("team.header.hideMembers", "")
	}
	b := ui.ButtonBase(c.Key("tm-members-toggle")).Label(label).Tooltip(label).Height(22.75).Padding(0, 4.875).Gap(4.875).
		Radius(radiusMd).AlignItems(ui.Center).Shrink(0)
	fg := p.MutedForeground
	if st.membersOpen || b.Hovered() {
		fg = p.Foreground
	}
	if b.Hovered() {
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	if b.Clicked() {
		a.cvTeamToggleMembers(st)
	}
	b.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			for i := 0; i < n; i++ {
				av := a.teamAvatar(c.Key(i), &st.ts, people[i].name, people[i].avatar, 18).Shadow(0, 0, 0, 2, p.Background)
				if i > 0 {
					av.Margin(0, 0, 0, -4.875)
				}
			}
		})
		ui.Text(c, itoa(total)).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
	})
}

// ---- messages ----

func (a *App) cvTeamMessages(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	T := i18n.T
	last := len(st.msgs) - 1
	pending := st.generating && (last < 0 || st.msgs[last].Role != "assistant")
	if st.loading && len(st.msgs) == 0 {
		ui.Column(c.Key("tm-msgs-state")).Grow(1).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Text(c, T("common.loading", "")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		})
		return
	}
	if !st.loading && st.loadErr == "" && len(st.msgs) == 0 && !pending {
		a.cvTeamEmpty(c, p, st)
		return
	}
	cvTeamScrollRestore(st)
	// A notch of the mouse wheel up lets go of the bottom immediately: within
	// the 48px slack, pinning scroll.Y back to MaxFloat32 cancelled the wheel
	// glide on every upward tick (Discord: 毛丁, same class as hdc_chatview.go).
	cvTeamUpdatePin(st, st.scroll.WheelingUp(c), st.scroll.Wheeling(c))
	cvTeamScrollRemember(st)
	a.applyMarkdownTheme(p)
	if !st.mdReady || st.mdDark != p.Dark || st.x2gen != a.x2ThemeGen(p) || st.mdTheme.CodeFont != a.md.Theme.CodeFont {
		st.x2gen = a.x2ThemeGen(p)
		st.mdTheme = *a.md.Theme
		st.mdTheme.FontSize = textSm
		m2TeamRemSpacing(&st.mdTheme) // m2: the prose spacings are rems (m2_team_md.go)
		st.md.Theme = &st.mdTheme
		st.md.CodeBlock, st.md.Code, st.md.OnLink, st.md.LoadImage = a.md.CodeBlock, a.md.Code, a.md.OnLink, a.md.LoadImage
		st.md.OnLinkClick, st.md.CodeClick = a.md.OnLinkClick, a.md.CodeClick
		st.md.Math, st.md.InlineMath = a.md.Math, a.md.InlineMath
		st.mdReady, st.mdDark = true, p.Dark
	}
	ui.Scroll(c.Key("tm-msgs")).TrackScroll(&st.scroll).Grow(1).Shrink(1).MinHeight(0).Children(func() {
		ui.Row(c).Padding(0, 19.5).Justify(ui.Center).Children(func() {
			col := ui.Column(c.Key("tm-rows")).Grow(1).MaxWidth(624).MinWidth(0).Padding(6.5, 0, 13, 0)
			first := ""
			if len(st.rows) > 0 {
				first = st.rows[0].id
			}
			cvTeamCullBegin(c, p, st, col, first)
			col.Children(func() {
				if st.loadErr != "" {
					ui.Text(c, st.loadErr).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).Padding(19.5, 0).Wrap()
				}
				if st.cull.fast {
					// Collapse contiguous offscreen rows into single spacer boxes
					// instead of emitting O(N) keyed slot columns & closures per frame.
					var spacer float32
					spacerIdx := 0
					flushSpacer := func() {
						if spacer > 0 {
							ui.Box(c.Key(spacerIdx)).Height(spacer).Shrink(0)
							spacer = 0
							spacerIdx++
						}
					}
					y := float32(6.5) // matches col top padding
					cu := &st.cull
					for i := range st.rows {
						r := &st.rows[i]
						h := cu.heights[i]
						vis := r.streamingEligible || st.flash == r.slot ||
							(y+h >= cu.lo && y <= cu.hi) ||
							(cu.hasSel && cu.rowsY+y < cu.sel.Y+cu.sel.H && cu.sel.Y < cu.rowsY+y+h)
						if !vis {
							spacer += h
							y += h
							continue
						}
						flushSpacer()
						slot := ui.Column(c.Key(r.cachedSlotKey())).Shrink(0)
						if b := slot.LayoutBounds(); b.H > 0 {
							cu.heights[i] = b.H
						}
						slot.Children(func() {
							a.cvTeamRow(c, p, st, r)
						})
						y += h
					}
					flushSpacer()
				} else {
					cu := &st.cull
					for i := range st.rows {
						r := &st.rows[i]
						slot := ui.Column(c.Key(r.cachedSlotKey())).Shrink(0)
						if b := slot.LayoutBounds(); b.H > 0 && i < len(cu.heights) {
							cu.heights[i] = b.H
							cu.ids[i] = r.id
							cu.textLens[i] = len(r.text)
						}
						if cvTeamCullStub(st, r, slot) {
							continue
						}
						slot.Children(func() {
							a.cvTeamRow(c, p, st, r)
						})
					}
				}
				if pending {
					ui.Row(c).Margin(9.75, 0, 0, 0).Padding(3.25, 0).Gap(9.75).AlignItems(ui.Center).Children(func() {
						cvTeamAlmaAvatar(c, p, 28)
						ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
							cvLoadingOrb(c, p, 16)
							ui.Text(c, T("team.messages.almaAnsweringEllipsis", "")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
						})
					})
				}
			})
		})
	})
}

func cvTeamCullBegin(c *ui.Context, p *theme.Palette, st *cvTeamState, rows ui.Element, first string) {
	cu := &st.cull
	rb := rows.LayoutBounds()
	view := st.scroll.Bounds(c)
	n := len(st.rows)
	same := rb.W == cu.w && p.Dark == cu.dark && st.x2gen == cu.x2gen && first == cu.first
	if !same {
		cu.heights = cu.heights[:0]
		cu.ids = cu.ids[:0]
		cu.textLens = cu.textLens[:0]
	}
	if cap(cu.heights) < n {
		cu.heights = append(make([]float32, 0, n), cu.heights...)
		cu.ids = append(make([]string, 0, n), cu.ids...)
		cu.textLens = append(make([]int, 0, n), cu.textLens...)
	}
	oldLen := len(cu.heights)
	if oldLen < n {
		cu.heights = cu.heights[:n]
		cu.ids = cu.ids[:n]
		cu.textLens = cu.textLens[:n]
		for i := oldLen; i < n; i++ {
			cu.heights[i] = 0
			cu.ids[i] = ""
			cu.textLens[i] = -1
		}
	} else if oldLen > n {
		cu.heights = cu.heights[:n]
		cu.ids = cu.ids[:n]
		cu.textLens = cu.textLens[:n]
	}
	cu.w, cu.dark, cu.x2gen, cu.first = rb.W, p.Dark, st.x2gen, first
	cu.on = same && rb.W > 0 && view.H > 0 && st.highlight == ""
	cu.fast = false
	if !cu.on {
		return
	}
	allMeasured := st.loadErr == "" && n > 0
	if allMeasured {
		for i := range st.rows {
			r := &st.rows[i]
			if cu.heights[i] <= 0 || cu.ids[i] != r.id || cu.textLens[i] != len(r.text) {
				cu.heights[i] = 0
				allMeasured = false
			}
		}
	}
	cu.fast = allMeasured
	if !cu.fast && st.scroll.Scrolling() {
		cu.on = false
		return
	}
	top := min(st.scroll.Y, st.scroll.MaxY)
	m := cvTeamCullMargin
	cu.rowsY, cu.lo, cu.hi = rb.Y, top-m, top+view.H+m
	ts, ok := c.TextSelection()
	cu.sel, cu.hasSel = ts.Rect, ok
}

func cvTeamCullStub(st *cvTeamState, r *cvTeamRow, e ui.Element) bool {
	cu := &st.cull
	if !cu.on || r.streamingEligible || st.flash == r.slot {
		return false
	}
	b := e.LayoutBounds()
	if b.H <= 0 {
		return false
	}
	if y := b.Y - cu.rowsY; y+b.H >= cu.lo && y <= cu.hi {
		return false
	}
	if cu.hasSel && b.Y < cu.sel.Y+cu.sel.H && cu.sel.Y < b.Y+b.H {
		return false
	}
	e.Height(b.H)
	return true
}

func (a *App) cvTeamEmpty(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	name := "general"
	if ch := st.channel(); ch != nil {
		name = ch.Name
	}
	var first, second string
	host0 := st.status.Mode == "host" && st.counts != nil && st.counts.Host.Members == 0
	switch {
	case host0:
		first = "#" + name + " is ready."
		second = "Nobody has joined yet — copy an invite link from the members panel."
	default:
		first = "This is the start of #" + name + "."
		second = "Say @alma to bring the team’s Alma in."
		if st.almaSilenced() {
			second = "Everyone in the team sees what is posted here."
		}
	}
	ui.Column(c.Key("tm-msgs-state")).Grow(1).Justify(ui.Center).AlignItems(ui.Center).Padding(0, 19.5).Children(func() {
		ui.Column(c).MaxWidth(260).AlignItems(ui.Center).Children(func() {
			ui.Text(c, first).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Center).Wrap()
			ui.Text(c, second).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).TextAlign(ui.Center).Wrap().
				Margin(3.25, 0, 0, 0)
		})
	})
}

func (st *cvTeamState) almaSilenced() bool {
	return st.status != nil && st.status.Mode != "host" && st.policy != nil && st.policy.Mode == "silent"
}

func (a *App) cvTeamRow(c *ui.Context, p *theme.Palette, st *cvTeamState, r *cvTeamRow) {
	T := i18n.T
	if r.day != "" {
		ui.Row(c.Key(r.cachedDayKey())).Padding(13, 0).Gap(9.75).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Height(1).Grow(1).Background(p.Border.Alpha(0.6))
			ui.Text(c, r.day).FontSize(11).LineHeight(1.4).TextColor(p.MutedForeground)
			ui.Box(c).Height(1).Grow(1).Background(p.Border.Alpha(0.6))
		})
	}
	row := ui.Row(c.Key(r.cachedRowKey())).Margin(0, -9.75).Padding(1.625, 9.75).Gap(9.75).Radius(8.125).AlignItems(ui.Start)
	if r.head {
		row.Margin(9.75, -9.75, 0, -9.75).Padding(3.25, 9.75)
	}
	hover := row.Hovered()
	switch {
	case st.flash == r.slot:
		row.Background(p.Muted.Alpha(0.8))
	case hover:
		row.Background(p.Muted.Alpha(0.3))
	}
	row.Transition(colorFade(hoverDuration))
	a.c2TeamCenter(c, st, r, row) // c2_team.go: block 'center'
	if st.highlight != "" && st.highlight == r.slot {
		a.c2TeamJump(st, r, row) // c2_team.go: was row.ScrollIntoView()
		st.highlight = ""
		st.pinned = false
		st.flash = r.slot
		st.flashGen++
		gen := st.flashGen
		time.AfterFunc(1200*time.Millisecond, func() {
			a.update(func() {
				if st.flashGen == gen {
					st.flash = ""
				}
			})
		})
	}
	showOp := fadeValue(row, "reveal", cvTeamB2f(hover), hoverDuration)
	row.Children(func() {
		ui.Column(c).Width(22.75).Shrink(0).Padding(1.625, 0, 0, 0).Children(func() {
			switch {
			case r.head && r.alma:
				cvTeamAlmaAvatar(c, p, 28)
			case r.head:
				a.teamAvatar(c, &st.ts, r.name, r.avatar, 28)
			default:
				if showOp > 0 {
					ui.Text(c, r.time).FontSize(10).LineHeight(1.3).TextColor(p.MutedForeground).TextAlign(ui.End).
						Padding(1.625, 0, 0, 0).Opacity(showOp).MaxLines(1)
				}
			}
		})
		body := ui.Column(c.Key(st.sel.keyOf(r))).Grow(1).Shrink(1).MinWidth(0).Selectable()
		a.cvTeamSelWatch(c, st, r, body) // chatview_team_links.go
		body.Children(func() {
			if r.head {
				ui.Row(c).Gap(6.5).AlignItems(ui.Baseline).Children(func() {
					nameFg := p.Foreground.Alpha(0.9)
					if r.mine || r.alma {
						nameFg = p.Foreground
					}
					ui.Text(c, r.name).FontSize(textXs).LineHeight(16.25 / textXs).FontWeight(500).TextColor(nameFg)
					ui.Text(c, r.time).FontSize(textXs).LineHeight(16.25 / textXs).TextColor(p.MutedForeground)
					if !r.alma {
						a.cvTeamReplyAffordance(c, p, st, r, showOp)
					}
				})
			} else if !r.alma {
				ui.Box(c).Absolute().Right(9.75).Top(1.625).Children(func() {
					a.cvTeamReplyAffordance(c, p, st, r, showOp)
				})
			}
			if r.repliedName != "" {
				b := ui.ButtonBase(c.Key("replied")).Label(r.repliedName).Margin(1.625, 0, 3.25, 0).BorderWidth(0, 0, 0, 2).
					Padding(0, 0, 0, 6.5).Gap(4.875).AlignItems(ui.Baseline).AlignSelf(ui.Start).MaxWidth(9999)
				fg, bc := p.MutedForeground, p.Border
				if b.Hovered() {
					fg, bc = p.Foreground, p.Foreground.Alpha(0.4)
				}
				b.BorderColor(bc).Transition(colorFade(hoverDuration))
				fg = fadeColor(b, fgKey{}, fg, hoverDuration)
				if b.Clicked() {
					st.highlight = r.repliedSlot
				}
				b.Children(func() {
					ui.Text(c, r.repliedName).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg).Shrink(0)
					t := ui.Text(c, r.repliedText).FontSize(textXs).LineHeight(lhXs).TextColor(fg).Shrink(1).MinWidth(0).Ellipsis("…")
					if r.repliedQuote {
						t.Wrap().MaxLines(3)
					} else {
						t.MaxLines(1)
					}
				})
			}
			if r.alma {
				ui.Column(c).Children(func() {
					if r.tools != "" {
						ui.Text(c, r.tools).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					}
					if r.text != "" {
						a.c2TeamMarkdown(c, st, r) // c2_team.go: streaming fade on the live reply
					}
				})
			} else if r.text != "" {
				ui.Text(c, r.text).FontSize(textSm).LineHeight(19.5 / textSm).TextColor(p.Foreground).Wrap()
			}
			if cvTeamImages(r.msg) > 0 {
				a.cvTeamMessageImages(c, p, st, r.msg, body.LayoutBounds().W) // chatview_team_images.go
			}
		})
	})
	_ = T
}

func cvTeamB2f(b bool) float32 {
	if b {
		return 1
	}
	return 0
}

// cvTeamReplyAffordance is ReplyAffordance: revealed on the row's hover.
func (a *App) cvTeamReplyAffordance(c *ui.Context, p *theme.Palette, st *cvTeamState, r *cvTeamRow, op float32) {
	label := i18n.T("team.messages.reply", "")
	b := ui.ButtonBase(c.Key("reply")).Label(label).Tooltip(label).Gap(3.25).AlignItems(ui.Center).Shrink(0)
	fg := p.MutedForeground
	if b.Hovered() {
		fg = p.Foreground
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	if b.Focused() {
		op = 1
	}
	b.Opacity(op)
	if b.Clicked() {
		m := *r.msg
		st.replyTo, st.replyQuote, st.replyAsk = &m, nil, nil
		st.focusNext = true
	}
	b.Children(func() {
		ui.Icon(c, cvtiCornerUpLeft).Size(11, 11).TextColor(fg)
		ui.Text(c, i18n.T("team.messages.replyLower", "")).FontSize(11).LineHeight(1.4).TextColor(fg)
	})
}

// ---- search results ----

func (a *App) cvTeamResults(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	T := i18n.T
	ui.Scroll(c.Key("tm-hits")).TrackScroll(&st.hitsScroll).Grow(1).Shrink(1).MinHeight(0).Children(func() {
		ui.Row(c).Justify(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MaxWidth(624).MinWidth(0).Padding(13, 19.5).Children(func() {
				ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
					switch {
					case st.searchBusy && st.hitsQ == "" && st.hits == nil:
						cvLoadingOrb(c, p, 14) // chatview_orb.go
						ui.Text(c, T("team.search.searchingEllipsis", "")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					case st.searchErr != "":
						ui.Text(c, st.searchErr).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive)
					default:
						ui.RichText(c,
							ui.Span{Text: st.searchLine[0], Size: textXs, Color: p.MutedForeground},
							ui.Span{Text: st.searchLine[1], Size: textXs, Color: p.Foreground},
							ui.Span{Text: st.searchLine[2], Size: textXs, Color: p.MutedForeground},
						).LineHeight(lhXs)
					}
				})
				ui.Column(c).Margin(6.5, 0, 0, 0).Children(func() {
					for i := range st.hits {
						a.cvTeamHitRow(c, p, st, &st.hits[i])
					}
				})
			})
		})
	})
}

func (a *App) cvTeamHitRow(c *ui.Context, p *theme.Palette, st *cvTeamState, h *cvTeamHit) {
	b := ui.ButtonBase(c.Key("hit-"+h.id)).Label(h.name).Padding(8.125, 9.75).Gap(9.75).Radius(8.125).AlignItems(ui.Start)
	if b.Hovered() {
		b.Background(p.Muted.Alpha(0.6))
	}
	b.Transition(colorFade(hoverDuration))
	if b.Clicked() {
		st.selected = h.thread
		st.highlight = h.slot
		st.searchOn, st.searchText = false, ""
	}
	b.Children(func() {
		ui.Box(c).Margin(1.625, 0, 0, 0).Shrink(0).Children(func() {
			if h.alma {
				cvTeamAlmaAvatar(c, p, 24)
			} else {
				a.teamAvatar(c, &st.ts, h.name, h.avatar, 24)
			}
		})
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(6.5).AlignItems(ui.Baseline).Children(func() {
				ui.Text(c, h.name).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Foreground)
				ui.Text(c, h.where).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				ui.Text(c, h.when).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			})
			ui.RichText(c,
				ui.Span{Text: h.pre, Size: textSm, Color: p.MutedForeground},
				ui.Span{Text: h.match, Size: textSm, Color: p.Foreground},
				ui.Span{Text: h.post, Size: textSm, Color: p.MutedForeground},
			).LineHeight(19.5/textSm).Wrap().MaxLines(3).Ellipsis("…").Margin(1.625, 0, 0, 0)
		})
	})
}

// ---- archived note ----

func (a *App) cvTeamArchivedNote(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	ui.Row(c.Key("tm-archived-note")).Height(39).Shrink(0).AlignItems(ui.Center).Gap(9.75).Padding(0, 16.25).
		BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(0.6)).Children(func() {
		ui.Text(c, i18n.T("team.channelArchivedNote", "This channel is archived — nobody can post here.")).FontSize(textSm).LineHeight(lhSm).
			TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Grow(1).Shrink(1)
		if st.status.Mode != "host" {
			return
		}
		b := ui.ButtonBase(c.Key("tm-reopen")).Label("Reopen").Padding(3.25, 6.5).Radius(radiusMd).Shrink(0)
		fg := p.MutedForeground
		if b.Hovered() {
			b.Background(rowHover(p))
			fg = p.Foreground
		}
		b.Transition(colorFade(hoverDuration))
		fg = fadeColor(b, fgKey{}, fg, hoverDuration)
		if b.Clicked() {
			a.cvTeamSetArchived(st, false)
		}
		b.Children(func() {
			ui.Text(c, i18n.T("team.channelReopen", "Reopen")).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
		})
	})
}

// ---- composer ----

func (st *cvTeamState) ask(a *App) bool {
	if st.replyTo != nil && st.replyTo.Role != "assistant" {
		return st.replyAsk != nil && *st.replyAsk
	}
	if st.askTeam != nil {
		return *st.askTeam
	}
	return a.settingsTree != nil && a.defaultModel == "" // c2: settings ? !hasOwnModel : false
}

func (st *cvTeamState) mentionables() []string {
	var out []string
	if !st.almaSilenced() {
		out = append(out, "alma")
	}
	if st.policy != nil {
		out = append(out, st.policy.Topics...)
	}
	if st.members != nil {
		self := st.myID()
		seen := map[string]bool{}
		add := func(id, name string) {
			if id != self && !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
		add(st.members.Organizer.ID, st.members.Organizer.Name)
		for i := range st.members.Members {
			add(st.members.Members[i].ID, st.members.Members[i].Name)
		}
	}
	return out
}

// cvTeamMentionAt is mentionAtCaret over the text before the caret (bytes).
func cvTeamMentionAt(text string, caret int) (start int, query string, ok bool) {
	if caret > len(text) {
		caret = len(text)
	}
	before := text[:caret]
	m := cvTeamMention.FindStringSubmatchIndex(before)
	if m == nil {
		return 0, "", false
	}
	q := before[m[4]:m[5]]
	return len(before) - len(q) - 1, q, true
}

func cvTeamRuneToByte(s string, n int) int {
	i := 0
	for b := range s {
		if i == n {
			return b
		}
		i++
	}
	return len(s)
}

func (a *App) cvTeamSend(st *cvTeamState) {
	text := strings.TrimSpace(st.draft)
	id := st.channelID()
	files := st.cvTeamUploadedFiles()
	if _, uploading := st.cvTeamAttachState(); uploading {
		return // still uploading
	}
	if (text == "" && len(files) == 0) || id == "" || st.sending || a.client == nil {
		return
	}
	st.sending, st.sendErr = true, ""
	in := api.CVTeamSubmit{Text: text, Files: files, AskTeamAlma: st.ask(a) && !st.almaSilenced()}
	if st.replyTo != nil {
		slot := st.replyTo.Slot()
		in.ReplyToSlotID = &slot
		in.Quote = st.replyQuote
	}
	proposed := st.proposed != nil
	client := a.client
	go func() {
		r, err := client.CVTeamSubmit(a.ctx, id, in)
		a.update(func() {
			st.sending = false
			st.focusNext = true
			if err != nil {
				st.sendErr = teamErr(err)
				return
			}
			switch r.Reason {
			case "rate_member":
				st.quiet = "Alma stayed quiet — you have used this hour’s answers."
			case "rate_channel":
				st.quiet = "Alma stayed quiet — this channel has used this hour’s answers."
			case "silent":
				st.quiet = "Alma stayed quiet — the organizer set it to silent."
			default:
				st.quiet = ""
			}
			st.draft = ""
			st.replyTo, st.replyQuote, st.replyAsk = nil, nil, nil
			st.img.atts = nil
			if proposed {
				st.proposed = nil
				go func() { _ = client.CVTeamClearDraft(a.ctx) }()
			}
			a.cvTeamSync(st, id)
			time.AfterFunc(2*time.Second, func() { a.update(func() { a.cvTeamSync(st, id) }) })
		})
	}()
}

func (a *App) cvTeamComposer(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	T := i18n.T
	label := st.channelLabel()
	disabled := st.channelID() == ""
	ui.Row(c.Key("tm-composer")).Shrink(0).Padding(6.5, 19.5, 16.25, 19.5).Justify(ui.Center).Children(func() {
		wrap := ui.Column(c).Grow(1).MaxWidth(624).MinWidth(0)
		wrap.Children(func() {
			box := ui.Column(c).Border(1, p.Border).Background(p.Background).Clip()
			box.Radius(n1ConcentricRadius(c, box.Bounds(), 18.875)) // concentric with the window's corner
			if c.Focused(st.composer) {
				box.BorderColor(p.Foreground.Alpha(0.2))
			}
			st.img.svc = c.Services()
			if !disabled {
				if box.FileDragOver() {
					box.BorderColor(p.Foreground.Alpha(0.4)).Background(p.Muted.Alpha(0.4))
				}
				if paths := box.DroppedFiles(); len(paths) > 0 {
					a.cvTeamAddPaths(st, paths)
				}
			}
			box.Transition(colorFade(hoverDuration))
			box.Children(func() {
				switch {
				case st.replyTo != nil:
					ui.Row(c).Padding(9.75, 13, 0, 13).Gap(6.5).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, cvtiCornerUpLeft).Size(12, 12).TextColor(p.MutedForeground).Shrink(0)
						parts := cvTeamSplitTag(T("team.composer.replyingTo", "", "name", cvTeamAuthorOf(st.replyTo)), "name")
						ui.RichText(c,
							ui.Span{Text: parts[0], Size: textXs, Color: p.MutedForeground},
							ui.Span{Text: parts[1], Size: textXs, Color: p.Foreground},
							ui.Span{Text: parts[2], Size: textXs, Color: p.MutedForeground},
						).LineHeight(lhXs).Shrink(0)
						q := cvTeamTextOf(st.replyTo)
						if st.replyQuote != nil {
							q = *st.replyQuote
						}
						ui.Text(c, cvTeamTrunc(q, 120)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
							MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
						if cvTeamTextButton(c.Key("tm-cancel-reply"), p, T("team.composer.cancelReply", ""), func(fg ui.Color) {
							ui.Icon(c, cvtiX).Size(12, 12).TextColor(fg)
						}) {
							st.replyTo, st.replyQuote, st.replyAsk = nil, nil, nil
						}
					})
				case st.proposed != nil:
					ui.Row(c).Padding(9.75, 13, 0, 13).Gap(6.5).AlignItems(ui.Center).Children(func() {
						cvTeamAlmaAvatar(c, p, 14)
						ui.Text(c, T("team.composer.draftedByAlma", "")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
							MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
						discard := T("team.composer.discard", "")
						if cvTeamTextButton(c.Key("tm-discard"), p, discard, func(fg ui.Color) {
							ui.Text(c, discard).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
						}) {
							st.proposed = nil
							st.draft = ""
							st.replyTo, st.replyQuote, st.replyAsk = nil, nil, nil
							st.pendingSlot = ""
							if client := a.client; client != nil {
								go func() { _ = client.CVTeamClearDraft(a.ctx) }()
							}
						}
					})
				}
				a.cvTeamStrip(c, p, st) // chatview_team_images.go
				ph := ""
				switch {
				case label != "" && len(st.img.atts) > 0:
					ph = T("team.composer.placeholderWithImages", "")
				case label != "":
					ph = T("team.composer.placeholder", "", "channel", label)
				}
				prev := st.draft
				ta := ui.TextAreaBase(c.Key("tm-comp-in"), &st.draft).Bind(&st.composer).Lines(1, 8).MaxHeight(200).
					Placeholder(ph).PlaceholderColor(p.MutedForeground.Alpha(0.6)).TextColor(p.Foreground).
					FontSize(textSm).LineHeight(19.5/textSm).Padding(9.75, 13, 3.25, 13).Background(ui.Transparent).
					BorderWidth(0).Disabled(disabled)
				if st.focusNext {
					st.focusNext = false
					st.composer.Focus()
				}
				if st.caretTo >= 0 {
					ta.SetTextSelection(st.caretTo, st.caretTo)
					st.caretTo = -1
				}
				st.marks.apply(c, ta, st.draft, p, textSm, "", nil) // links (cmp_marks.go)
				ta.OnTextKey(func(k ui.TextKey) bool { return a.cvTeamComposerKey(st, k) })
				ta.OnPaste(a.cvTeamPasteFn(st))
				if len(st.cands) > 0 && ta.Shortcut(0, ui.KeyEscape) {
					d := st.draft
					st.dismissedFor = &d
					st.cands = st.cands[:0]
				}
				if st.draft != prev || ta.Changed() {
					st.quiet, st.sendErr = "", ""
				}
				_, caretR := ta.TextSelection()
				a.cvTeamMentionState(st, cvTeamRuneToByte(st.draft, caretR))
				ui.Row(c).Padding(0, 6.5, 6.5, 9.75).Gap(6.5).AlignItems(ui.Center).Children(func() {
					a.cvTeamAskToggle(c, p, st)
					if fa5TeamGhost(c.Key("tm-image"), p, cvtiImage, T("team.composer.addImage", ""), T("team.composer.addImageHint", ""), 26, 13, disabled) {
						a.cvTeamPickImages(st)
					}
					ui.Spacer(c)
					ready, uploading := st.cvTeamAttachState()
					can := (strings.TrimSpace(st.draft) != "" || ready > 0) && !uploading && !disabled && !st.sending
					a.cvTeamSendButton(c, p, st, can)
				})
			})
			if len(st.cands) > 0 {
				a.cvTeamMentionList(c, p, st)
			}
			note, tone := st.quiet, p.MutedForeground
			if st.sendErr != "" {
				note, tone = st.sendErr, p.Destructive
			}
			if note != "" {
				ui.Text(c, note).FontSize(textXs).LineHeight(lhXs).TextColor(tone).Margin(4.875, 0, 0, 0).Padding(0, 13).Wrap()
			}
		})
	})
}

// cvTeamTextButton is a bare muted button that turns foreground on hover.
func cvTeamTextButton(c *ui.Context, p *theme.Palette, label string, body func(fg ui.Color)) bool {
	b := ui.ButtonBase(c).Label(label).Tooltip(label).Shrink(0).AlignItems(ui.Center)
	fg := p.MutedForeground
	if b.Hovered() {
		fg = p.Foreground
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Children(func() { body(fg) })
	return b.Clicked()
}

func (a *App) cvTeamMentionState(st *cvTeamState, caret int) {
	start, q, ok := cvTeamMentionAt(st.draft, caret)
	if !ok || st.dismissedFor != nil && *st.dismissedFor == st.draft {
		if len(st.cands) > 0 {
			st.cands = st.cands[:0]
		}
		return
	}
	if q != st.mentionQ || len(st.cands) == 0 {
		st.mentionHi = 0
	}
	st.mentionStart, st.mentionCaret, st.mentionQ = start, caret, q
	lq := strings.ToLower(q)
	st.cands = st.cands[:0]
	for _, m := range st.mentionables() {
		if strings.Contains(strings.ToLower(m), lq) {
			st.cands = append(st.cands, m)
			if len(st.cands) == 8 {
				break
			}
		}
	}
	if st.mentionHi >= len(st.cands) {
		st.mentionHi = 0
	}
}

// cvTeamComplete puts the candidate in for the @token at the caret.
func (st *cvTeamState) complete(cand string) (string, int) {
	insert := "@" + cand
	if strings.HasPrefix(cand, "alma://") {
		insert = cand
	}
	caret := min(st.mentionCaret, len(st.draft))
	next := st.draft[:st.mentionStart] + insert + " " + st.draft[caret:]
	pos := len([]rune(st.draft[:st.mentionStart] + insert + " "))
	return next, pos
}

func (a *App) cvTeamComposerKey(st *cvTeamState, k ui.TextKey) bool {
	if n := len(st.cands); n > 0 {
		switch k.Key {
		case ui.KeyDown:
			st.mentionHi = (st.mentionHi + 1) % n
			return true
		case ui.KeyUp:
			st.mentionHi = (st.mentionHi - 1 + n) % n
			return true
		case ui.KeyTab, ui.KeyEnter:
			next, pos := st.complete(st.cands[min(st.mentionHi, n-1)])
			k.SetText(next)
			st.draft, st.caretTo = next, pos
			st.cands = st.cands[:0]
			return true
		case ui.KeyEscape:
			d := k.Text()
			st.dismissedFor = &d
			st.cands = st.cands[:0]
			return true
		}
	}
	if k.Key == ui.KeyEnter && k.Mods&ui.Shift == 0 {
		st.draft = k.Text()
		if !st.sending {
			a.cvTeamSend(st) // it checks for text or a ready image
		}
		return true
	}
	return false
}

func (a *App) cvTeamMentionList(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	h := 2 + 6.5 + float32(len(st.cands))*22.75
	popShadow(ui.Column(c.Key("tm-mentions")).Absolute().Left(9.75).Top(-(h+6.5)).MinWidth(130).Padding(3.25).Radius(8.125).
		Border(1, p.Border).Background(p.Popover), p).
		Label(i18n.T("team.composer.mentionCandidates", "")).Children(func() {
		for i, cand := range st.cands {
			b := ui.ButtonBase(c.Key("m-"+cand)).Label(cand).Padding(3.25, 6.5).Gap(6.5).Radius(radiusMd).AlignItems(ui.Center)
			if b.Hovered() && st.mentionHi != i {
				st.mentionHi = i
			}
			fg := p.MutedForeground
			if i == st.mentionHi {
				b.Background(p.Muted)
				fg = p.Foreground
			}
			if b.Clicked() {
				next, pos := st.complete(cand)
				st.draft, st.caretTo = next, pos
				st.cands = st.cands[:0]
				st.composer.Focus()
			}
			b.Children(func() {
				if cand == "alma" {
					cvTeamAlmaAvatar(c, p, 16)
				}
				label := "@" + cand
				if strings.HasPrefix(cand, "alma://") {
					label = cand // TeamComposer shows alma:// candidates bare
				}
				t := ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(fg).MaxLines(1).Ellipsis("…").Grow(1)
				if strings.HasPrefix(cand, "alma://") {
					t.Font(theme.FontMono).FontSize(textXs)
				}
			})
		}
	})
}

func (a *App) cvTeamAskToggle(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	T := i18n.T
	if st.almaSilenced() {
		ui.Row(c.Key("tm-silent")).Gap(4.875).Padding(0, 4.875).AlignItems(ui.Center).Tooltip(T("team.composer.silentHint", "")).Children(func() {
			cvTeamAlmaAvatar(c, p, 14).Opacity(0.5)
			ui.Text(c, T("team.composer.silent", "")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		})
		return
	}
	ask := st.ask(a)
	label, tip := T("team.composer.askAlma", ""), T("team.composer.askOffHint", "")
	if ask {
		label, tip = T("team.composer.almaWillAnswer", ""), T("team.composer.askOnHint", "")
	}
	b := ui.ButtonBase(c.Key("tm-ask")).Label(label).Tooltip(tip).Height(22.75).Padding(0, 4.875).Gap(4.875).Radius(radiusMd).
		AlignItems(ui.Center).Shrink(0)
	fg := p.MutedForeground
	if ask || b.Hovered() {
		fg = p.Foreground
	}
	if b.Hovered() {
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	if b.Clicked() {
		v := !ask
		if st.replyTo != nil && st.replyTo.Role != "assistant" {
			st.replyAsk = &v
		} else {
			st.askTeam = &v
		}
	}
	b.Children(func() {
		av := cvTeamAlmaAvatar(c, p, 14)
		if !ask {
			av.Opacity(0.6)
		}
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
	})
}

// cvTeamSendButton is PromptInputSubmit size="icon".
func (a *App) cvTeamSendButton(c *ui.Context, p *theme.Palette, st *cvTeamState, can bool) {
	label := i18n.T("team.composer.post", "")
	b := ui.ButtonBase(c.Key("tm-send")).Size(26, 26).Radius(13).Justify(ui.Center).AlignItems(ui.Center).Label(label).Shrink(0)
	switch {
	case st.sending:
		b.Disabled(true).Background(p.Primary)
		b.Children(func() { g5Spinner(c, iconSize, colorWhite) })
	case !can:
		b.Disabled(true).Background(p.Muted)
		b.Children(func() {
			ui.Icon(c, luSend).Size(iconSize, iconSize).TextColor(p.MutedForeground.Alpha(0.6)).Translate(-1, 1)
		})
	default:
		bg := p.Primary
		if b.Hovered() {
			bg = p.Primary.Alpha(0.85)
		}
		b.Background(bg)
		b.Children(func() {
			ui.Icon(c, luSend).Size(iconSize, iconSize).TextColor(colorWhite).Translate(-1, 1)
		})
		if b.Clicked() {
			a.cvTeamSend(st)
		}
	}
}

// ---- members panel ----

func (a *App) cvTeamMembers(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	T := i18n.T
	s := st.status
	isHost := s.Mode == "host"
	type mrow struct {
		id, name         string
		avatar           *string
		online, me, orgz bool
	}
	org := mrow{id: "organizer", online: true, me: isHost, orgz: true}
	switch {
	case st.members != nil:
		org.name, org.avatar = st.members.Organizer.Name, st.members.Organizer.Avatar
	case isHost:
		org.name, org.avatar = s.Host.Name, s.Host.Avatar
	default:
		org.name = teamStr(s.Client.TeamName)
		if org.name == "" {
			org.name = T("team.members.organizer", "")
		}
	}
	total, online := 1, 1
	if st.members != nil {
		for i := range st.members.Members {
			if m := &st.members.Members[i]; m.Status == "active" {
				total++
				if m.Online {
					online++
				}
			}
		}
	}
	ui.Column(c.Key("tm-members")).Width(208).Shrink(0).BorderWidth(0, 0, 0, 1).BorderColor(p.Border.Alpha(0.6)).Children(func() {
		ui.Row(c).Height(35.75).Shrink(0).AlignItems(ui.Center).Gap(6.5).Padding(0, 13).Children(func() {
			ui.Text(c, T("team.members.title", "")).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground)
			ui.Text(c, T("team.members.countOnline", "", "total", total, "online", online)).FontSize(textSm).LineHeight(lhSm).
				TextColor(p.MutedForeground)
			ui.Spacer(c)
			if cvTeamGhostIcon(c.Key("tm-members-x"), p, cvtiX, T("team.header.hideMembers", ""), 19.5, 13, false) {
				a.cvTeamToggleMembers(st)
			}
		})
		ui.Scroll(c.Key("tm-members-list")).Grow(1).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(0, 6.5, 9.75, 6.5).Children(func() {
				row := func(r mrow) {
					e := ui.Row(c.Key("mem-"+r.id)).Height(29.25).Padding(0, 6.5).Gap(8.125).Radius(radiusMd).AlignItems(ui.Center)
					hover := e.Hovered()
					if hover {
						e.Background(rowHover(p))
					}
					a.cvTeamMemberMenu(c, st, e, r.id, r.name, r.me)
					e.Children(func() {
						a.teamAvatar(c, &st.ts, r.name, r.avatar, 24)
						if st.memEdit == r.id {
							a.cvTeamMemberEdit(c, p, st, r.id, r.name, r.me)
							return
						}
						shown := r.name
						if !r.me {
							shown = teamShownName(r.id, r.name)
						}
						nt := ui.Text(c, shown).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
						if shown != r.name {
							nt.Tooltip(r.name)
						}
						teamPresence(c, p, r.online)
						tag := ""
						switch {
						case r.orgz && r.me:
							tag = T("team.members.organizerYou", "")
						case r.orgz:
							tag = T("team.members.organizer", "")
						case r.me:
							tag = T("team.members.you", "")
						case !r.online:
							tag = T("team.members.away", "")
						}
						if tag != "" {
							ui.Text(c, tag).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1)
						}
						ui.Spacer(c)
						if !r.me {
							op := float32(0)
							if hover {
								op = 1
							}
							a.teamSavePerson(c.Key("save"), p, &st.ts, r.id, r.name, fadeValue(e, teamOpacityKey{}, op, hoverDuration))
						}
					})
				}
				row(org)
				if st.members != nil {
					me := teamStr(s.Client.MemberID)
					for i := range st.members.Members {
						m := &st.members.Members[i]
						if m.Status != "active" {
							continue
						}
						row(mrow{id: m.ID, name: m.Name, avatar: m.Avatar, online: m.Online, me: !isHost && m.ID == me})
					}
				} else if !isHost {
					ui.Row(c).Gap(4.875).Padding(6.5).AlignItems(ui.Center).Children(func() {
						g5Spinner(c, 11, p.MutedForeground)
						ui.Text(c, T("team.members.loading", "")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					})
				}
			})
		})
		if isHost {
			a.cvTeamInviteBlock(c, p, st)
		}
	})
	st.memMenu.draw(c, p, "tm-mem-menu")
}

func (a *App) cvTeamInviteRun(st *cvTeamState, kind string, fn func(client *api.Client) error) {
	if st.inviteBusy != "" || a.client == nil {
		return
	}
	st.inviteBusy, st.inviteErr = kind, ""
	client := a.client
	go func() {
		err := fn(client)
		a.update(func() {
			st.inviteBusy = ""
			if err != nil {
				st.inviteErr = teamErr(err)
			}
		})
	}()
}

// cvTeamInviteCopied marks the invite link copied for a moment, like the
// settings page's copy buttons; a later copy restarts the moment.
func (a *App) cvTeamInviteCopied(st *cvTeamState) {
	st.inviteCopy = true
	st.inviteGen++
	gen := st.inviteGen
	time.AfterFunc(1500*time.Millisecond, func() {
		a.update(func() {
			if st.inviteGen == gen {
				st.inviteCopy = false
			}
		})
	})
}

func (a *App) cvTeamInviteBlock(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	T := i18n.T
	s := st.status
	createInvite := func(cc *ui.Context) {
		// The link comes back after the click's frame is gone, and a
		// Context writes nothing outside its frame: copy through the
		// window's Services, or "copied" shows over an empty clipboard.
		svc := cc.Services()
		a.cvTeamInviteRun(st, "invite", func(client *api.Client) error {
			inv, err := client.TeamCreateInvite(a.ctx, "")
			if err != nil {
				return err
			}
			a.update(func() {
				st.invite, st.inviteCopy = inv, false
				if l := teamStr(inv.Link); l != "" {
					svc.WriteClipboard(l)
					a.cvTeamInviteCopied(st)
				}
			})
			return nil
		})
	}
	action := func(key, label, kind string, run func()) {
		b := ui.ButtonBase(c.Key(key)).Label(label).Gap(4.875).AlignItems(ui.Center).AlignSelf(ui.Start).Disabled(st.inviteBusy != "")
		fg := p.Foreground
		if b.Hovered() {
			fg = p.Foreground.Alpha(0.7)
		}
		fg = fadeColor(b, fgKey{}, fg, hoverDuration)
		if st.inviteBusy != "" {
			b.Opacity(0.6)
		}
		if b.Clicked() && st.inviteBusy == "" {
			run()
		}
		b.Children(func() {
			if st.inviteBusy == kind {
				g5Spinner(c, 11, fg)
			}
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
		})
	}
	relay := s.Host.Relay
	ui.Column(c.Key("tm-invite")).Shrink(0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(0.6)).Padding(9.75, 13, 13, 13).Children(func() {
		muted := func(t string) ui.Element {
			return ui.Text(c, t).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap()
		}
		if inv := st.invite; inv != nil && teamStr(inv.Link) != "" {
			link := teamStr(inv.Link)
			ui.Column(c).Gap(3.25).Children(func() {
				ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, cvtiCheck).Size(12, 12).TextColor(p.Foreground)
					l := T("team.invite.link", "")
					if st.inviteCopy {
						l = T("team.invite.linkCopied", "")
					}
					ui.Text(c, l).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground)
				})
				// The link stays copyable: "copied" clears on its own and the
				// button copies the same unused link again (Discord: Lifesign).
				ui.Row(c).Gap(4.875).AlignItems(ui.Center).MinWidth(0).Children(func() {
					ui.Text(c, link).Font(theme.FontMono).FontSize(11).LineHeight(1.4).TextColor(p.MutedForeground).MaxLines(1).
						Ellipsis("…").Tooltip(link).MinWidth(0).Shrink(1)
					label := T("team.settings.copyInviteLink", "")
					b := ui.ButtonBase(c.Key("tm-copy-again")).Size(19.5, 19.5).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).
						Label(label).Tooltip(label).Shrink(0)
					if b.Hovered() {
						b.Background(hoverFill(p))
					}
					b.Transition(colorFade(hoverDuration))
					if b.Clicked() {
						c.WriteClipboard(link)
						a.cvTeamInviteCopied(st)
					}
					icon := siTeamCopy
					if st.inviteCopy {
						icon = siTeamCheck
					}
					b.Children(func() { ui.Icon(c, icon).Size(13, 13).TextColor(p.MutedForeground) })
				})
				ui.Row(c).Children(func() {
					pre := ""
					if !inv.ViaRelay {
						pre = T("team.invite.thisNetworkOnly", "") + " · "
					}
					muted(pre + T("team.invite.singleUseWeek", "") + " · ").Shrink(1)
					another := T("team.invite.another", "")
					if cvTeamTextButton(c.Key("tm-another"), p, another, func(fg ui.Color) {
						ui.Text(c, another).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
					}) {
						createInvite(c)
					}
				})
			})
			return
		}
		var text, actLabel, actKind string
		var act func()
		blocked := true
		switch {
		case teamStr(relay.URL) != "":
			blocked = false
		case !relay.Enabled:
			text, actLabel, actKind = T("team.invite.relayOffHint", ""), T("team.invite.turnOnRelay", ""), "relay"
			act = func() {
				a.cvTeamInviteRun(st, "relay", func(client *api.Client) error {
					err := client.TeamSetRelay(a.ctx, true)
					a.update(func() { st.invite = nil; a.cvTeamFetchStatus(st) })
					return err
				})
			}
		case !relay.SignedIn:
			text, actLabel, actKind = T("team.invite.signInHint", ""), T("settings.mobileRelay.signInGoogle", ""), "sign-in"
			act = func() {
				a.cvTeamInviteRun(st, "sign-in", func(client *api.Client) error {
					u, err := client.TeamBeginRelaySignIn(a.ctx)
					if err == nil {
						openExternal(u)
						a.update(func() { st.invite = nil })
					}
					return err
				})
			}
		case relay.State == "error":
			text = T("team.invite.relayUnreachable", "")
			if e := teamStr(relay.LastError); e != "" {
				text = T("team.invite.relayError", "", "error", e)
			}
		default:
			text = T("team.common.connectingRelay", "")
		}
		if !blocked {
			ui.Column(c).Gap(3.25).Children(func() {
				action("tm-copy-invite", T("team.invite.copyInviteLink", ""), "invite", func() { createInvite(c) })
				muted(T("team.invite.opensAnywhere", ""))
				if st.inviteErr != "" {
					ui.Text(c, st.inviteErr).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).Wrap()
				}
			})
			return
		}
		ui.Column(c).Gap(4.875).Children(func() {
			muted(text)
			if act != nil {
				action("tm-invite-act", actLabel, actKind, act)
			} else {
				ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(func() {
					g5Spinner(c, 11, p.MutedForeground)
					muted(T("team.invite.waiting", ""))
				})
			}
			if len(s.Host.LanAddresses) > 0 {
				ui.Row(c).AlignItems(ui.Center).Gap(3).Children(func() {
					muted(T("team.invite.sameNetwork", ""))
					action("tm-local-link", T("team.invite.copyLocalLink", ""), "invite", func() { createInvite(c) })
				})
			}
			if st.inviteErr != "" {
				ui.Text(c, st.inviteErr).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).Wrap()
			}
		})
	})
}
