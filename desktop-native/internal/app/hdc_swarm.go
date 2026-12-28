package app

// The swarm a chat belongs to (electron/swarm, docs/swarm.md): a strip
// over the composer — its name, who is at work, how far it got — that
// opens the Swarm panel: Overview, Board, Members and Graph. Everything is
// read from GET /api/herdr/swarm?pane=, every two seconds while the chat
// is open; the person posts to the board as `you`.
//
// Monochrome, as agy's swarm board: the primary color only for what is
// about the person (a post naming them, a member waiting on them).

import (
	"context"
	"encoding/json"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ---- What the server says (SwarmService.snapshot) ----

type hdcSwarmSnap struct {
	Etag      string            `json:"etag"`
	Unchanged bool              `json:"unchanged"`
	Me        string            `json:"me"`
	Swarm     *hdcSwarmInfo     `json:"swarm"`
	Members   []hdcSwarmMember  `json:"members"`
	Posts     []hdcSwarmPost    `json:"posts"`
	Total     int               `json:"total"`
	Edges     []hdcSwarmEdge    `json:"edges"`
	Channels  []hdcSwarmChannel `json:"channels"`
	Plan      *hdcSwarmPlan     `json:"plan"`
}

type hdcSwarmInfo struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
	Done      *struct {
		Seq     int    `json:"seq"`
		At      string `json:"at"`
		Summary string `json:"summary"`
	} `json:"done"`
	Counts map[string]int `json:"counts"`
	Stalls int            `json:"stalls"`

	// Asks are the seqs of the posts still waiting for the person's answer;
	// nil from a server older than the list.
	Asks *[]int `json:"asks"`
}

type hdcSwarmMember struct {
	Name     string   `json:"name"`
	Role     string   `json:"role"`
	Pane     string   `json:"pane"`
	Agent    string   `json:"agent"`
	Model    string   `json:"model"`
	Parent   string   `json:"parent"`
	Group    string   `json:"group"`
	State    string   `json:"state"`
	Done     bool     `json:"done"`
	Posts    int      `json:"posts"`
	Activity string   `json:"activity"`
	Unread   int      `json:"unread"`
	Brief    string   `json:"brief"`
	Channels []string `json:"channels"`
	Workdir  string   `json:"workdir"`
}

type hdcSwarmPost struct {
	Seq     int      `json:"seq"`
	Agent   string   `json:"agent"`
	Text    string   `json:"text"`
	Time    string   `json:"time"`
	Channel string   `json:"channel"`
	To      []string `json:"to"`
	All     bool     `json:"all"`
	Kind    string   `json:"kind"`
	Refs    []int    `json:"refs"`
}

type hdcSwarmEdge struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Count int    `json:"count"`
	Last  int    `json:"last"`
}

type hdcSwarmChannel struct {
	Name     string `json:"name"`
	Archived bool   `json:"archived"`
}

type hdcSwarmPlan struct {
	Goal *struct {
		Title string `json:"title"`
		Line  string `json:"line"`
	} `json:"goal"`
	Tasks   map[string]string `json:"tasks"`
	Threads []struct {
		ID    string   `json:"id"`
		Title string   `json:"title"`
		Goal  string   `json:"goal"`
		Tasks []string `json:"tasks"`
	} `json:"threads"`
}

const (
	hdcSwarmYou     = "you"
	hdcSwarmMonitor = "monitor"
	hdcSwarmCoord   = "coordinator"
)

// hdcSwarmDecode turns the JSON the backend decoded back into a snapshot.
func hdcSwarmDecode(v any) (*hdcSwarmSnap, bool) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	var s hdcSwarmSnap
	if json.Unmarshal(b, &s) != nil {
		return nil, false
	}
	return &s, true
}

// ---- State ----

type hdcSwarmSt struct {
	pane    string // the chat snap is for
	snap    *hdcSwarmSnap
	kick    chan struct{}
	open    bool
	pres    presence
	tab     string // overview | board | members | graph
	draft   string
	channel string // the board's filter, "" for every channel
	focus   bool
	sending bool
	err     string
	// seen is the last post read; arrived, when later ones came in, for
	// the board's rise and the graph's travelling dots.
	seen     int
	arrived  map[int]time.Time
	board    ui.ScrollState
	follow   bool
	jump     bool // to the end of the board, at once, when it opens
	expanded map[int]bool
	postH    map[int]float32 // viewport-culling cached row heights by post seq
	postW    float32
	armed    string // the member (or "end") a first click on kill readied
	armedAt  time.Time
	replay   time.Time // the graph replaying the board since then
}

// hdcSwarmEffect follows the chat's swarm: every two seconds while there
// is one, every five while there is none (a /swarm may start one any time).
// On this computer a swarm's every write is broadcast (swarm_changed), so
// with none the chat asks again on that, and only once a minute besides,
// in case the socket missed one; a remote computer's broadcasts don't
// come here, so its chats keep asking every five seconds.
func (a *App) hdcSwarmEffect(ps *hdcPaneSt) {
	sel := ps.sel
	dep := ""
	if sel != nil && sel.Backend != nil && sel.Pane.ID != "" {
		dep = sel.Pane.ID
	}
	st := &ps.swarm
	if st.pane != dep {
		*st = hdcSwarmSt{pane: dep}
	}
	if st.kick == nil {
		st.kick = make(chan struct{}, 1)
	}
	kick := st.kick
	ps.effect("swarm", dep, func(ctx context.Context) {
		if dep == "" {
			return
		}
		etag := ""
		for ctx.Err() == nil {
			bell := a.swarmBell.wait() // before the read: a write during it rings again
			path := "/api/herdr/swarm?pane=" + url.QueryEscape(dep)
			if etag != "" {
				path += "&etag=" + url.QueryEscape(etag)
			}
			r, err := sel.Backend.Get(ctx, path)
			if ctx.Err() != nil {
				return
			}
			wait := 2 * time.Second
			snap, ok := (*hdcSwarmSnap)(nil), false
			if err == nil && r.OK {
				snap, ok = hdcSwarmDecode(r.JSON)
			}
			switch {
			case !ok:
				wait = 10 * time.Second // an older Alma, or the computer away
			case snap.Unchanged:
			case snap.Swarm == nil:
				etag, wait = "", 5*time.Second
				if !sel.Remote {
					wait = hdcSwarmQuietPoll
				}
				a.update(func() {
					if ps.swarm.pane == dep {
						ps.swarm.snap = nil
					}
				})
			default:
				etag = snap.Etag
				a.update(func() {
					if ps.swarm.pane == dep {
						hdcSwarmApply(&ps.swarm, snap)
					}
				})
			}
			select {
			case <-ctx.Done():
				return
			case <-kick:
				etag = ""
			case <-bell:
			case <-time.After(wait):
			}
		}
	})
}

// hdcSwarmQuietPoll is how often a chat on this computer with no swarm
// asks whether one started, when no swarm_changed came.
var hdcSwarmQuietPoll = time.Minute

// hdcBell wakes every waiter at once: wait gives the channel closed by
// the next ring.
type hdcBell struct {
	mu sync.Mutex
	ch chan struct{}
}

func (b *hdcBell) wait() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ch == nil {
		b.ch = make(chan struct{})
	}
	return b.ch
}

func (b *hdcBell) ring() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ch != nil {
		close(b.ch)
		b.ch = nil
	}
}

func hdcSwarmApply(st *hdcSwarmSt, snap *hdcSwarmSnap) {
	now := time.Now()
	if st.arrived == nil {
		st.arrived = map[int]time.Time{}
	}
	for k, t := range st.arrived {
		if now.Sub(t) > 3*time.Second {
			delete(st.arrived, k)
		}
	}
	first := st.snap == nil || st.snap.Swarm == nil || st.snap.Swarm.ID != snap.Swarm.ID
	top := 0
	for _, p := range snap.Posts {
		if !first && p.Seq > st.seen {
			st.arrived[p.Seq] = now
		}
		top = max(top, p.Seq)
	}
	if first {
		st.jump = true
	}
	st.seen = max(st.seen, top)
	st.snap = snap
}

func (st *hdcSwarmSt) refresh() {
	if st.kick != nil {
		select {
		case st.kick <- struct{}{}:
		default:
		}
	}
}

// ---- Reading a snapshot ----

func (s *hdcSwarmSnap) member(name string) *hdcSwarmMember {
	for i := range s.Members {
		if s.Members[i].Name == name {
			return &s.Members[i]
		}
	}
	return nil
}

// workers are the members that do the work, in the order they joined.
func (s *hdcSwarmSnap) workers() []*hdcSwarmMember {
	var out []*hdcSwarmMember
	for i := range s.Members {
		if m := &s.Members[i]; m.Role != hdcSwarmCoord && m.State != "killed" {
			out = append(out, m)
		}
	}
	return out
}

// needsYou is how many posts wait for the person's answer, and how many
// members wait on a question in their chats. A server older than Asks can't
// say which posts were answered: there every post naming the person since
// they last posted counts.
func (s *hdcSwarmSnap) needsYou() (posts, blocked int) {
	if s.Swarm != nil && s.Swarm.Asks != nil {
		posts = len(*s.Swarm.Asks)
	} else {
		for i := len(s.Posts) - 1; i >= 0; i-- {
			p := &s.Posts[i]
			if p.Agent == hdcSwarmYou {
				break
			}
			if hdcSwarmNames(p, hdcSwarmYou) {
				posts++
			}
		}
	}
	for i := range s.Members {
		if s.Members[i].State == "blocked" {
			blocked++
		}
	}
	return
}

func hdcSwarmNames(p *hdcSwarmPost, name string) bool {
	for _, t := range p.To {
		if t == name {
			return true
		}
	}
	return false
}

// hdcSwarmTree is the members as the Members tab lists them: the
// coordinator, then each worker followed by its own helpers; the killed last.
func hdcSwarmTree(s *hdcSwarmSnap) (rows []*hdcSwarmMember, depth map[string]int) {
	depth = map[string]int{}
	kids := map[string][]*hdcSwarmMember{}
	var roots, killed []*hdcSwarmMember
	for i := range s.Members {
		m := &s.Members[i]
		switch {
		case m.State == "killed":
			killed = append(killed, m)
		case m.Role == hdcSwarmCoord || m.Parent == "" || s.member(m.Parent) == nil:
			roots = append(roots, m)
		default:
			kids[m.Parent] = append(kids[m.Parent], m)
		}
	}
	sort.SliceStable(roots, func(i, j int) bool { return roots[i].Role == hdcSwarmCoord && roots[j].Role != hdcSwarmCoord })
	var walk func(m *hdcSwarmMember, d int)
	walk = func(m *hdcSwarmMember, d int) {
		if _, ok := depth[m.Name]; ok {
			return
		}
		depth[m.Name] = d
		rows = append(rows, m)
		for _, k := range kids[m.Name] {
			walk(k, d+1)
		}
	}
	for _, m := range roots {
		d := 0
		if m.Role != hdcSwarmCoord && m.Parent == hdcSwarmCoord {
			d = 1
		}
		walk(m, d)
	}
	for _, m := range killed {
		depth[m.Name] = 0
		rows = append(rows, m)
	}
	return rows, depth
}

func hdcSwarmStateLabel(state string) string {
	switch state {
	case "working":
		return i18n.T("herdr.swarm.state.working", "Working")
	case "waiting":
		return i18n.T("herdr.swarm.state.waiting", "Waiting")
	case "blocked":
		return i18n.T("herdr.swarm.state.blocked", "Needs you")
	case "starting":
		return i18n.T("herdr.swarm.state.starting", "Starting")
	case "stopped":
		return i18n.T("herdr.swarm.state.stopped", "Stopped")
	case "killed":
		return i18n.T("herdr.swarm.state.killed", "Killed")
	}
	return state
}

func hdcSwarmStateColor(p *theme.Palette, state string) ui.Color {
	switch state {
	case "working":
		return p.Foreground
	case "blocked":
		return p.Primary
	case "starting":
		return p.MutedForeground
	case "stopped", "killed":
		return p.MutedForeground.Alpha(.35)
	}
	return p.MutedForeground.Alpha(.55)
}

// hdcSwarmPulse is a working member's breath: 0..1 over 1.6s.
func hdcSwarmPulse(now time.Time, phase float64) float32 {
	t := float64(now.UnixMilli()%1600)/1600 + phase
	return float32(.5 - .5*math.Cos(2*math.Pi*t))
}

// hdcSwarmCircle draws a filled circle via the rounded-rect SDF (OpFill)
// rather than rasterizing a Bezier path into the shared MaskAtlas: animated
// breathing dots and swarm pulses otherwise allocate new masks every frame,
// filling MaskAtlas and triggering MakeRoom evictions of icons and glyphs.
func hdcSwarmCircle(pt *ui.Painter, x, y, r float32, col ui.Color) {
	if r <= 0 || col.A == 0 {
		return
	}
	pt.Fill(ui.Rect{X: x - r, Y: y - r, W: 2 * r, H: 2 * r}, col, r)
}

// hdcSwarmDot is a member's state: a dot, breathing while it works.
func hdcSwarmDot(c *ui.Context, p *theme.Palette, state string, size float32, phase float64) {
	col := hdcSwarmStateColor(p, state)
	breathe := state == "working" && !c.Preferences().ReduceMotion
	fps := float32(30)
	if !d1Active(c) {
		fps = d1ClockInactiveFPS
	}
	ui.Box(c).Size(size+6, size+6).Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		if breathe {
			v := hdcSwarmPulse(pt.Now(), phase)
			hdcSwarmCircle(pt, cx, cy, size/2+3*v, col.Alpha(.18*(1-v)))
			pt.AnimationFrameRate(fps)
		}
		hdcSwarmCircle(pt, cx, cy, size/2, col)
	})
}

func hdcSwarmTitle(s *hdcSwarmSnap) string {
	if s.Swarm.Title != "" {
		return s.Swarm.Title
	}
	if s.Plan != nil && s.Plan.Goal != nil && s.Plan.Goal.Title != "" {
		return s.Plan.Goal.Title
	}
	return i18n.T("herdr.swarm.untitled", "Swarm")
}

func hdcSwarmTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// ---- The strip over the composer ----

func (a *App) hdcSwarmStrip(c *ui.Context, p *theme.Palette, ps *hdcPaneSt) {
	st := &ps.swarm
	s := st.snap
	shown := s != nil && s.Swarm != nil
	hdcReveal(c, "hdc-swarm", shown, func() {
		if s == nil || s.Swarm == nil {
			return
		}
		ui.Column(c.Key("hdc-swarm-pad")).FillWidth().Padding(0, 6.5, 4.875, 6.5).Children(func() {
			a.hdcSwarmStripBody(c, p, ps, s)
		})
	})
	a.hdcSwarmPanel(c, p, ps)
}

func (a *App) hdcSwarmStripBody(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, s *hdcSwarmSnap) {
	st := &ps.swarm
	title := hdcSwarmTitle(s)
	b := ui.ButtonBase(c.Key("hdc-swarm-strip")).FillWidth().MinHeight(34).AlignItems(ui.Center).Gap(8.125).Radius(12).
		Padding(4.875, 9.75, 4.875, 8.125).Border(1, p.Border.Alpha(.7)).Label(i18n.T("herdr.swarm.open", "Open the swarm")).
		Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, .06))
	bg := p.Background.Alpha(.95)
	if b.Hovered() {
		bg = p.Muted.Alpha(.6)
	}
	b.Background(bg).Transition(colorFade(hoverDuration))
	if b.Pressed() {
		b.Scale(.985, .985)
	}
	ws := s.workers()
	done := 0
	for _, m := range ws {
		if m.Done {
			done++
		}
	}
	working := s.Swarm.Counts["working"] + s.Swarm.Counts["starting"]
	waiting := s.Swarm.Counts["waiting"]
	mentions, blocked := s.needsYou()
	b.Children(func() {
		// Who is in it, a dot each.
		ui.Row(c.Key("dots")).Shrink(0).AlignItems(ui.Center).Gap(0).Children(func() {
			n := 0
			for i := range s.Members {
				m := &s.Members[i]
				if m.State == "killed" {
					continue
				}
				if n == 8 {
					ui.Text(c, "+"+strconv.Itoa(len(s.Members)-8)).FontSize(11).FontFeatures("tnum").TextColor(p.MutedForeground).Margin(0, 0, 0, 2)
					break
				}
				hdcSwarmDot(c.Key("d"+m.Name), p, m.State, 6.5, float64(n)*.17)
				n++
			}
		})
		ui.Text(c.Key("t"), title).FontSize(13).FontWeight(600).LineHeight(1.4).TextColor(p.Foreground).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).TextAlign(ui.Start)
		var parts []string
		switch {
		case s.Swarm.Done != nil:
			parts = append(parts, i18n.T("herdr.swarm.done", "Done"))
		default:
			if working > 0 {
				parts = append(parts, i18n.T("herdr.swarm.nWorking", "{{count}} working", "count", strconv.Itoa(working)))
			}
			if waiting > 0 {
				parts = append(parts, i18n.T("herdr.swarm.nWaiting", "{{count}} waiting", "count", strconv.Itoa(waiting)))
			}
		}
		ui.Text(c.Key("s"), strings.Join(parts, " · ")).FontSize(12.5).LineHeight(1.4).TextColor(p.MutedForeground).SingleLine().Shrink(0)
		ui.Box(c.Key("sp")).Grow(1)
		if mentions+blocked > 0 && s.Swarm.Done == nil {
			ui.Row(c.Key("you")).Shrink(0).AlignItems(ui.Center).Gap(4.875).Children(func() {
				hdcSwarmDot(c.Key("yd"), p, "blocked", 6, 0)
				ui.Text(c, i18n.T("herdr.swarm.needsYou", "Needs you")).FontSize(12.5).FontWeight(500).TextColor(p.Primary).SingleLine()
			})
		}
		if len(ws) > 0 {
			frac := float32(done) / float32(len(ws))
			rb := ui.Box(c.Key("ring")).Size(14, 14).Shrink(0)
			v := rb.AnimateWith(hdcSwarmRingKey{}, frac, 280*time.Millisecond, ui.CubicBezier(.77, 0, .175, 1))
			rb.Draw(func(pt *ui.Painter, r ui.Rect) {
				cx, cy := r.X+r.W/2, r.Y+r.H/2
				ring(pt, cx, cy, 5.5, 0, 360, p.Foreground.Alpha(.14))
				if v > 0 {
					ring(pt, cx, cy, 5.5, 0, v*360, p.Foreground)
				}
			})
			ui.Text(c.Key("n"), strconv.Itoa(done)+"/"+strconv.Itoa(len(ws))).FontSize(12.5).FontWeight(500).FontFeatures("tnum").TextColor(p.MutedForeground).Shrink(0)
		}
		ui.Icon(c, hdciChevronRight).Size(11.375, 11.375).TextColor(p.MutedForeground.Alpha(.7)).Shrink(0)
	})
	if b.Clicked() {
		st.open = true
		st.jump = true
		if st.tab == "" {
			st.tab = "overview"
			if mentions > 0 {
				st.tab = "board"
			}
		}
		st.refresh()
	}
}

type hdcSwarmRingKey struct{}

// ---- The panel ----

var hdcSwarmTabs = []struct{ id, key, en string }{
	{"overview", "herdr.swarm.tab.overview", "Overview"},
	{"board", "herdr.swarm.tab.board", "Board"},
	{"members", "herdr.swarm.tab.members", "Members"},
	{"graph", "herdr.swarm.tab.graph", "Graph"},
}

func (a *App) hdcSwarmPanel(c *ui.Context, p *theme.Palette, ps *hdcPaneSt) {
	st := &ps.swarm
	if st.snap == nil || st.snap.Swarm == nil {
		st.open = false
	}
	if !st.pres.shown(st.open) {
		return
	}
	s := st.snap
	if s == nil || s.Swarm == nil {
		return
	}
	close := func() { st.open = false }
	ww, wh := c.Size()
	ui.Overlay(c, func() {
		root := ui.Box(c.Key("hdc-swarm-dlg")).Absolute().Left(0).Top(0).Right(0).Bottom(0)
		if st.open {
			root.Modal()
		} else {
			root.PassThrough()
		}
		v := st.pres.progress(root, st.open, dialogDuration, cssEaseOut)
		if st.open && root.OverlayShortcut(0, ui.KeyEscape) {
			close()
		}
		root.Children(func() {
			back := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)
			dnFrostFade(back, v, 3, ui.RGBA(0, 0, 0, 0.3))
			if st.open && back.Clicked() {
				close()
			}
			w := min(900, ww-26)
			h := min(680, wh*.86)
			bg, edge := ui.Hex("#ffffff"), ui.Hex("#e5e7eb").Alpha(0.6)
			shadow := ui.RGBA(0, 0, 0, 0.14)
			if p.Dark {
				bg, edge, shadow = ui.Hex("#262626"), ui.Hex("#404040").Alpha(0.5), ui.RGBA(0, 0, 0, 0.4)
			}
			panel := ui.Column(c.Key("panel")).Absolute().Left((ww-w)/2).Top((wh-h)/2).Width(w).Height(h).Radius(radiusXl).
				Border(1, edge).Background(bg).TextColor(p.Foreground).Shadow(0, 8, 24, -8, shadow).TransformOrigin(.5, .5).Clip()
			st.pres.dialogPanel(panel, st.open)
			panel.Children(func() {
				a.hdcSwarmHead(c, p, ps, s)
				ui.Column(c.Key("body")).FillWidth().Grow(1).MinHeight(0).Children(func() {
					switch st.tab {
					case "board":
						a.hdcSwarmBoard(c.Key("board"), p, ps, s)
					case "members":
						a.hdcSwarmMembers(c.Key("members"), p, ps, s)
					case "graph":
						hdcSwarmGraph(c.Key("graph"), p, st, s)
					default:
						a.hdcSwarmOverview(c.Key("overview"), p, ps, s)
					}
				})
			})
		})
	})
}

func (a *App) hdcSwarmHead(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, s *hdcSwarmSnap) {
	st := &ps.swarm
	ui.Row(c.Key("head")).FillWidth().Shrink(0).AlignItems(ui.Center).Gap(13).Padding(16.25, hdcSwarmPadX, 14.625, hdcSwarmPadX).
		BorderWidth(0, 0, 1, 0).BorderColor(hdcSwarmLine(p)).Children(func() {
		ui.Column(c.Key("tt")).Grow(1).MinWidth(0).Gap(1.625).Children(func() {
			ui.Text(c, hdcSwarmTitle(s)).FontSize(15).FontWeight(600).LineHeight(1.35).SingleLine().Ellipsis("…").TextAlign(ui.Start)
			var meta []string
			n := len(s.workers())
			meta = append(meta, hdcPlural("herdr.swarm.workers", "{{count}} worker", "{{count}} workers", n))
			meta = append(meta, hdcPlural("herdr.swarm.posts", "{{count}} post", "{{count}} posts", s.Total))
			if t := hdcSwarmTime(s.Swarm.CreatedAt); !t.IsZero() {
				meta = append(meta, i18n.T("herdr.swarm.since", "since {{time}}", "time", t.Local().Format("15:04")))
			}
			ui.Text(c, strings.Join(meta, " · ")).FontSize(12).LineHeight(1.4).FontFeatures("tnum").TextColor(p.MutedForeground).SingleLine().TextAlign(ui.Start)
		})
		// The tabs, a segmented control whose thumb slides between them.
		seg := ui.Row(c.Key("seg")).Shrink(0).Radius(8.125).Background(hdcSwarmFill(p)).Padding(2)
		thumbBg := hdcSwarmPanelBg(p)
		if p.Dark {
			thumbBg = thumbBg.Mix(p.Foreground, .17)
		}
		pill := mcBeginPill(seg, 6.125, thumbBg, true)
		seg.Children(func() {
			for i, t := range hdcSwarmTabs {
				label := i18n.T(t.key, t.en)
				on := t.id == st.tab || (st.tab == "" && i == 0)
				b := ui.ButtonBase(c.Key("tab-"+t.id)).Height(24).Padding(0, 11.375).Radius(6.125).AlignItems(ui.Center).Gap(4.875).
					Label(label).Selected(on)
				under := pill.item(b, on)
				fg := p.MutedForeground
				if on || b.Hovered() {
					fg = p.Foreground
				}
				if on && !under {
					b.Background(thumbBg)
				} else {
					b.Background(ui.Color{}) // the pill beneath is the fill
				}
				fg = fadeColor(b, fgKey{}, fg, hoverDuration)
				b.Children(func() {
					ui.Text(c, label).FontSize(12.5).FontWeight(500).LineHeight(1.4).TextColor(fg).SingleLine()
					if t.id == "board" {
						if m, _ := s.needsYou(); m > 0 {
							ui.Text(c.Key("n"), strconv.Itoa(m)).FontSize(12.5).FontWeight(600).LineHeight(1.4).FontFeatures("tnum").TextColor(p.Primary).SingleLine()
						}
					}
				})
				if b.Clicked() {
					st.tab = t.id
					if t.id == "board" {
						st.jump = true
					}
				}
			}
		})
		pill.end(c, seg)
	})
}

// hdcSwarmPanelBg is the panel's own background (hdcDialog's).
func hdcSwarmPanelBg(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#262626")
	}
	return ui.Hex("#ffffff")
}

// hdcSwarmPadX is the panel's margin: the head, what the tabs show and the
// board's field all start and end on it. A row that lights up under the
// pointer reaches hdcSwarmBleed past it, so its text stays on the line.
const (
	hdcSwarmPadX  = float32(22.75)
	hdcSwarmBleed = float32(9.75)
)

// hdcSwarmFill is the one quiet fill of the panel (the tabs' track, a badge,
// the field), and hdcSwarmLine its hairline. Both are the text's colour,
// thinned: the palette's own muted is tinted, and shows on the grey panel.
func hdcSwarmFill(p *theme.Palette) ui.Color {
	if p.Dark {
		return p.Foreground.Alpha(.07)
	}
	return p.Foreground.Alpha(.05)
}

func hdcSwarmLine(p *theme.Palette) ui.Color { return p.Foreground.Alpha(.08) }

// hdcSwarmBtn is the small button in the panel's own grey: on it the theme's
// pill reads blue.
func hdcSwarmBtn(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string) ui.Element {
	q := *p
	q.Muted = hdcSwarmPanelBg(p).Mix(p.Foreground, .08)
	q.Accent = hdcSwarmPanelBg(p).Mix(p.Foreground, .14)
	return hdcOutlineBtn(c, &q, icon, label)
}

// hdcSwarmDisc is a member's disc: opaque, since the graph's lines run
// under it.
func hdcSwarmDisc(p *theme.Palette) ui.Color {
	if p.Dark {
		return hdcSwarmPanelBg(p).Mix(p.Foreground, .13)
	}
	return hdcSwarmPanelBg(p).Mix(p.Foreground, .075)
}

// ---- Overview ----

func (a *App) hdcSwarmOverview(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, s *hdcSwarmSnap) {
	st := &ps.swarm
	ww, _ := c.Size()
	wide := ww >= 720
	ui.Scroll(c.Key("sc")).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ui.Column(c.Key("col")).FillWidth().Gap(19.5).Padding(19.5, hdcSwarmPadX-hdcSwarmBleed, hdcSwarmPadX, hdcSwarmPadX-hdcSwarmBleed).Children(func() {
			// The goal, in its own words; its title only when the head
			// doesn't say it already.
			title, line := "", ""
			if s.Plan != nil && s.Plan.Goal != nil {
				line = s.Plan.Goal.Line
				if s.Plan.Goal.Title != hdcSwarmTitle(s) {
					title = s.Plan.Goal.Title
				}
			}
			if title != "" || line != "" {
				ui.Column(c.Key("goal")).FillWidth().Gap(3.25).Padding(0, hdcSwarmBleed).Children(func() {
					if title != "" {
						ui.Text(c.Key("t"), title).FontSize(15).FontWeight(600).LineHeight(1.4).TextAlign(ui.Start).FillWidth()
					}
					if line != "" {
						ui.Text(c.Key("l"), line).FontSize(13.5).LineHeight(1.6).TextColor(p.Foreground.Alpha(.78)).TextAlign(ui.Start).FillWidth()
					}
				})
			}
			if d := s.Swarm.Done; d != nil {
				ui.Row(c.Key("done")).FillWidth().Padding(0, hdcSwarmBleed).Children(func() {
					ui.Row(c.Key("card")).Grow(1).MinWidth(0).AlignItems(ui.Start).Gap(9.75).Padding(13, 14.625).Radius(11.375).Background(hdcSwarmFill(p)).Children(func() {
						ui.Icon(c, hdciCircleCheck).Size(14.625, 14.625).TextColor(p.Foreground).Shrink(0).Margin(1.625, 0, 0, 0)
						ui.Column(c.Key("t")).Grow(1).MinWidth(0).Gap(1.625).Children(func() {
							ui.Text(c, i18n.T("herdr.swarm.finished", "Finished")).FontSize(13).FontWeight(600).LineHeight(1.4).TextAlign(ui.Start)
							if d.Summary != "" {
								ui.Text(c, d.Summary).FontSize(13).LineHeight(1.55).TextColor(p.MutedForeground).TextAlign(ui.Start).FillWidth()
							}
						})
					})
				})
			}
			hdcSwarmProgress(c.Key("prog"), p, s)
			// The plan as a table: a thread at the left, its members beside
			// it, a hairline between threads.
			secs := hdcSwarmSections(s)
			bare := len(secs) == 1 && secs[0].id == "rest"
			nameW := hdcSwarmNameW(c, s)
			ui.Column(c.Key("plan")).FillWidth().Children(func() {
				for i, sec := range secs {
					if i > 0 {
						ui.Row(c.Key("hr-"+sec.id)).FillWidth().Padding(0, hdcSwarmBleed).Children(func() {
							ui.Box(c.Key("l")).Grow(1).Height(1).Background(hdcSwarmLine(p))
						})
					}
					members := func() {
						ui.Column(c.Key("ms")).Grow(1).MinWidth(0).Children(func() {
							for _, m := range sec.members {
								task := m.Brief
								if s.Plan != nil && s.Plan.Tasks[m.Name] != "" {
									task = s.Plan.Tasks[m.Name]
								}
								a.hdcSwarmTaskRow(c.Key("t-"+m.Name), p, ps, m, task, nameW)
							}
						})
					}
					if bare {
						members()
						continue
					}
					var th ui.Element
					if wide {
						th = ui.Row(c.Key("th-" + sec.id)).AlignItems(ui.Start).Gap(6.5)
					} else {
						th = ui.Column(c.Key("th-" + sec.id))
					}
					th.FillWidth().Padding(6.5, 0)
					th.Children(func() {
						h := ui.Column(c.Key("h")).Shrink(0).Gap(1.625).Padding(6.5, hdcSwarmBleed)
						if wide {
							h.Width(146.25)
						} else {
							h.FillWidth()
						}
						h.Children(func() {
							ui.Text(c.Key("t"), sec.title).FontSize(12.5).FontWeight(500).LineHeight(1.456).TextColor(p.MutedForeground).TextAlign(ui.Start).FillWidth()
							if sec.goal != "" {
								ui.Text(c.Key("g"), sec.goal).FontSize(11.5).LineHeight(1.45).TextColor(p.MutedForeground.Alpha(.7)).TextAlign(ui.Start).MaxLines(2).Ellipsis("…").FillWidth()
							}
						})
						members()
					})
				}
			})
			if s.Swarm.Done == nil {
				ui.Row(c.Key("foot")).FillWidth().Justify(ui.End).Padding(0, hdcSwarmBleed).Children(func() {
					armed := st.armed == "end" && time.Since(st.armedAt) < 3*time.Second
					label := i18n.T("herdr.swarm.end", "End swarm")
					if armed {
						label = i18n.T("herdr.swarm.endConfirm", "Click again to end")
						c.After(3*time.Second - time.Since(st.armedAt))
					}
					b := hdcSwarmBtn(c.Key("end"), p, nil, label)
					if armed {
						b.Border(1, p.Destructive)
					}
					if b.Clicked() {
						if armed {
							st.armed = ""
							a.hdcSwarmCall(ps, "/api/herdr/swarm/end", map[string]any{"id": s.Swarm.ID})
						} else {
							st.armed, st.armedAt = "end", time.Now()
						}
					}
				})
			}
		})
	})
}

// hdcSwarmStandings are where a worker can stand, in the order the progress
// bar shows them.
var hdcSwarmStandings = []string{"done", "working", "blocked", "waiting", "stopped"}

func hdcSwarmStanding(m *hdcSwarmMember) string {
	switch {
	case m.Done:
		return "done"
	case m.State == "starting":
		return "working"
	case m.State == "working", m.State == "blocked", m.State == "stopped":
		return m.State
	}
	return "waiting"
}

func hdcSwarmStandingColor(p *theme.Palette, k string) ui.Color {
	switch k {
	case "done":
		return p.Foreground
	case "working":
		return p.Foreground.Alpha(.45)
	case "blocked":
		return p.Primary
	case "waiting":
		return p.Foreground.Alpha(.16)
	}
	return p.Foreground.Alpha(.07)
}

// hdcSwarmProgress is how far the swarm is: a bar with a piece for every
// worker, and beneath it how many stand where. Nobody blocked or stopped is
// not said.
func hdcSwarmProgress(c *ui.Context, p *theme.Palette, s *hdcSwarmSnap) {
	ws := s.workers()
	if len(ws) == 0 {
		return
	}
	n := map[string]int{}
	for _, m := range ws {
		n[hdcSwarmStanding(m)]++
	}
	gap := float32(3.25)
	if len(ws) > 24 {
		gap = 1
	}
	ui.Column(c).FillWidth().Gap(9.75).Padding(0, hdcSwarmBleed).Children(func() {
		ui.Row(c.Key("bar")).FillWidth().Gap(gap).Children(func() {
			i := 0
			for _, k := range hdcSwarmStandings {
				for range n[k] {
					ui.Box(c.Key("s" + strconv.Itoa(i))).Grow(1).Basis(0).Height(4).Radius(2).
						Background(hdcSwarmStandingColor(p, k)).Transition(colorFade(280 * time.Millisecond))
					i++
				}
			}
		})
		ui.Row(c.Key("key")).FillWidth().AlignItems(ui.Center).Gap(16.25).Children(func() {
			for _, k := range hdcSwarmStandings[1:] {
				if n[k] == 0 {
					continue
				}
				ui.Row(c.Key("k-" + k)).Shrink(0).AlignItems(ui.Center).Gap(6.5).Children(func() {
					ui.Box(c.Key("d")).Size(6, 6).Shrink(0).Radius(9999).Background(hdcSwarmStandingColor(p, k))
					ui.Text(c.Key("l"), hdcSwarmStateLabel(k)).FontSize(12.5).LineHeight(1.4).TextColor(p.MutedForeground).SingleLine()
					ui.Text(c.Key("n"), strconv.Itoa(n[k])).FontSize(12.5).FontWeight(500).LineHeight(1.4).FontFeatures("tnum").TextColor(p.Foreground).SingleLine()
				})
			}
			ui.Box(c.Key("sp")).Grow(1)
			ui.Text(c.Key("of"), i18n.T("herdr.swarm.ofDone", "{{done}} of {{total}} done", "done", strconv.Itoa(n["done"]), "total", strconv.Itoa(len(ws)))).
				FontSize(12.5).LineHeight(1.4).FontFeatures("tnum").TextColor(p.MutedForeground).SingleLine().Shrink(0)
		})
	})
}

// hdcSwarmNameW is the names' column in the overview: the widest name's
// width, within reason, so every task starts on one line.
func hdcSwarmNameW(c *ui.Context, s *hdcSwarmSnap) float32 {
	w := float32(0)
	for i := range s.Members {
		if m := &s.Members[i]; m.Role != hdcSwarmCoord && m.State != "killed" {
			nw, _ := c.MeasureText(0, ui.Span{Text: m.Name, Size: 13, Weight: 600})
			w = max(w, nw)
		}
	}
	return min(max(w+6.5, 58.5), 162.5)
}

type hdcSwarmSection struct {
	id, title, goal string
	members         []*hdcSwarmMember
}

// hdcSwarmSections are the plan's threads with their members, then any
// worker no thread names; with no plan, one section of every worker.
func hdcSwarmSections(s *hdcSwarmSnap) []hdcSwarmSection {
	var out []hdcSwarmSection
	placed := map[string]bool{}
	if s.Plan != nil {
		for i, t := range s.Plan.Threads {
			sec := hdcSwarmSection{id: t.ID, title: t.Title, goal: t.Goal}
			if sec.id == "" {
				sec.id = strconv.Itoa(i)
			}
			if sec.title == "" {
				sec.title = sec.id
			}
			for _, name := range t.Tasks {
				name = strings.ToLower(strings.TrimPrefix(name, "@"))
				if m := s.member(name); m != nil && !placed[name] {
					placed[name] = true
					sec.members = append(sec.members, m)
				}
				// A thread naming a group takes its members.
				for i := range s.Members {
					if m := &s.Members[i]; m.Group == name && !placed[m.Name] {
						placed[m.Name] = true
						sec.members = append(sec.members, m)
					}
				}
			}
			if len(sec.members) > 0 {
				out = append(out, sec)
			}
		}
	}
	rest := hdcSwarmSection{id: "rest", title: i18n.T("herdr.swarm.tasks", "Tasks")}
	if len(out) > 0 {
		rest.title = i18n.T("herdr.swarm.other", "Other")
	}
	for i := range s.Members {
		m := &s.Members[i]
		if m.Role == hdcSwarmCoord || placed[m.Name] || m.State == "killed" {
			continue
		}
		rest.members = append(rest.members, m)
	}
	if len(rest.members) > 0 {
		out = append(out, rest)
	}
	return out
}

func (a *App) hdcSwarmTaskRow(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, m *hdcSwarmMember, task string, nameW float32) {
	b := ui.ButtonBase(c).FillWidth().AlignItems(ui.Center).Gap(9.75).Padding(6.5, hdcSwarmBleed).Radius(8.125).Label(m.Name)
	szTitleTip(c, p, b, i18n.T("herdr.swarm.openChat", "Open {{name}}'s chat", "name", m.Name))
	if b.Hovered() {
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() {
		if m.Done {
			ui.Icon(c, hdciCircleCheck).Size(13, 13).TextColor(p.Foreground).Shrink(0)
		} else {
			ui.Row(c.Key("dw")).Size(13, 13).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				hdcSwarmDot(c.Key("d"), p, m.State, 6.5, float64(len(m.Name))*.13)
			})
		}
		ui.Text(c.Key("n"), m.Name).FontSize(13).FontWeight(600).LineHeight(1.4).TextColor(p.Foreground).SingleLine().Ellipsis("…").
			Width(nameW).Shrink(0).TextAlign(ui.Start)
		line := task
		if m.State == "working" && m.Activity != "" {
			line = m.Activity
		}
		t := ui.Text(c.Key("task"), line).FontSize(13).LineHeight(1.4).TextColor(p.MutedForeground).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Shrink(1).TextAlign(ui.Start)
		if m.Done {
			t.TextColor(p.MutedForeground.Alpha(.7))
		}
		hdcSwarmStateNote(c.Key("s"), p, m)
	})
	if b.Clicked() {
		a.hdcSwarmOpenChat(ps, m)
	}
}

// hdcSwarmStateNote is a member's state in a word, when it is news: one at
// work shows its breathing dot and what it does, one done its tick.
func hdcSwarmStateNote(c *ui.Context, p *theme.Palette, m *hdcSwarmMember) {
	if m.Done || m.State == "working" {
		return
	}
	ui.Text(c, hdcSwarmStateLabel(m.State)).FontSize(12).LineHeight(1.4).TextColor(hdcSwarmStateLabelColor(p, m.State)).SingleLine().Shrink(0)
}

func hdcSwarmStateLabelColor(p *theme.Palette, state string) ui.Color {
	if state == "blocked" {
		return p.Primary
	}
	return p.MutedForeground.Alpha(.75)
}

func (a *App) hdcSwarmOpenChat(ps *hdcPaneSt, m *hdcSwarmMember) {
	if m.Pane == "" || m.State == "killed" || ps.sel == nil {
		return
	}
	ps.swarm.open = false
	a.hdsOpenPane(ps.sel.HostID, m.Pane)
}

// hdcSwarmCall posts an action as the person and reads the swarm again.
func (a *App) hdcSwarmCall(ps *hdcPaneSt, path string, body map[string]any) {
	sel := ps.sel
	if sel == nil || sel.Backend == nil {
		return
	}
	st := &ps.swarm
	st.sending, st.err = true, ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		r, err := sel.Backend.Post(ctx, path, body)
		msg := ""
		switch {
		case err != nil:
			msg = err.Error()
		case !r.OK:
			msg = i18n.T("herdr.errors.http", "The computer answered with HTTP {{status}}.", "status", strconv.Itoa(r.Status))
			if e, ok := chatJSONError(r.JSON); ok {
				msg = e
			}
		}
		a.update(func() {
			st.sending, st.err = false, msg
			st.refresh()
		})
	}()
}

func chatJSONError(v any) (string, bool) {
	m, _ := v.(map[string]any)
	e, _ := m["error"].(map[string]any)
	s, ok := e["message"].(string)
	return s, ok && s != ""
}

// ---- Board ----

var hdcSwarmToken = lazyre.New(`@#?[a-z0-9][a-z0-9_-]*|#\d+\b|\[done\]|\[stall\]`)

type hdcSwarmSpanKey struct {
	text       string
	fg, pri, m ui.Color
}

var hdcSwarmSpanCache = map[hdcSwarmSpanKey][]ui.Span{}

// hdcSwarmSpans is a post's text with its mentions and refs set apart:
// one naming the person in the primary color (memoized across frames).
func hdcSwarmSpans(p *theme.Palette, text, me string) []ui.Span {
	key := hdcSwarmSpanKey{text: text, fg: p.Foreground, pri: p.Primary, m: p.MutedForeground}
	if cached, ok := hdcSwarmSpanCache[key]; ok {
		return cached
	}
	if len(hdcSwarmSpanCache) > 512 {
		clear(hdcSwarmSpanCache)
	}
	var out []ui.Span
	at := 0
	for _, loc := range hdcSwarmToken.FindAllStringIndex(strings.ToLower(text), -1) {
		if loc[0] > at {
			out = append(out, ui.Span{Text: text[at:loc[0]]})
		}
		tok := text[loc[0]:loc[1]]
		low := strings.ToLower(tok)
		switch {
		case low == "[done]" || low == "[stall]":
			// shown as the post's badge
			if loc[1] < len(text) && text[loc[1]] == ' ' {
				loc[1]++
			}
		case strings.HasPrefix(low, "@"):
			sp := ui.Span{Text: tok, Weight: 600, Color: p.Foreground}
			if low == "@you" {
				sp.Color = p.Primary // the whole post is lit already
			}
			out = append(out, sp)
		default:
			out = append(out, ui.Span{Text: tok, Color: p.MutedForeground, DottedUnderline: true, DecorationColor: p.MutedForeground.Alpha(.5)})
		}
		at = loc[1]
	}
	if at < len(text) {
		out = append(out, ui.Span{Text: text[at:]})
	}
	hdcSwarmSpanCache[key] = out
	return out
}

func (a *App) hdcSwarmBoard(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, s *hdcSwarmSnap) {
	st := &ps.swarm
	chans := []string{}
	for _, ch := range s.Channels {
		if !ch.Archived && ch.Name != "main" {
			chans = append(chans, ch.Name)
		}
	}
	if st.channel != "" && st.channel != "main" && !hdcContains(chans, st.channel) {
		st.channel = ""
	}
	if len(chans) > 0 {
		ui.Row(c.Key("chans")).FillWidth().Shrink(0).Gap(4.875).Padding(11.375, hdcSwarmPadX, 0, hdcSwarmPadX-hdcSwarmBleed).Children(func() {
			all := append([]string{"", "main"}, chans...)
			for _, ch := range all {
				label := "#" + ch
				if ch == "" {
					label = i18n.T("herdr.swarm.allChannels", "All")
				}
				b := ui.ButtonBase(c.Key("ch-"+ch)).Padding(2.4375, 9.75).Radius(9999).Label(label)
				on := st.channel == ch
				bg, fg := ui.Color{}, p.MutedForeground
				if on {
					bg, fg = hdcSwarmDisc(p), p.Foreground
				} else if b.Hovered() {
					bg = hdcSwarmFill(p)
				}
				b.Background(bg).Transition(colorFade(hoverDuration)).Children(func() {
					ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
				})
				if b.Clicked() {
					st.channel = ch
					st.jump = true
				}
			}
		})
	}
	sc := &st.board
	near := sc.MaxY-sc.Y <= 48
	if !sc.Scrolling() {
		st.follow = near
	}
	var posts []*hdcSwarmPost
	for i := range s.Posts {
		pp := &s.Posts[i]
		ch := pp.Channel
		if ch == "" {
			ch = "main"
		}
		if st.channel == "" || ch == st.channel {
			posts = append(posts, pp)
		}
	}
	newest := 0
	if len(posts) > 0 {
		newest = posts[len(posts)-1].Seq
	}
	if st.jump {
		// Set, not ScrollTo: a list that isn't measured yet has no end to
		// scroll to.
		sc.Y = math.MaxFloat32
	} else if _, fresh := st.arrived[newest]; fresh && st.follow {
		sc.ScrollTo(0, math.MaxFloat32, ui.Animation{Duration: 240 * time.Millisecond, Ease: hdcEaseOut})
	}
	scEl := ui.Scroll(c.Key("sc")).TrackScroll(sc).FillWidth().Grow(1).MinHeight(0)
	sb := scEl.Bounds()
	viewH := sb.H
	scrollTop := sc.Y
	if st.jump {
		// Once more when the list has its width: which posts are cut short
		// depends on it.
		if st.jump = sb.W <= 0; st.jump {
			c.AnimationFrame()
		}
	}
	cullOn := viewH > 0 && len(posts) > 24
	if st.postH == nil || (sb.W > 0 && math.Abs(float64(sb.W-st.postW)) > 1) {
		st.postH = map[int]float32{}
		st.postW = sb.W
	}
	const swarmOverscan = float32(420)
	const swarmGap = float32(1.625)
	const swarmTop = float32(6.5)
	scEl.Children(func() {
		ui.Column(c.Key("posts")).FillWidth().Gap(swarmGap).Padding(swarmTop, hdcSwarmPadX-hdcSwarmBleed, 16.25, hdcSwarmPadX-hdcSwarmBleed).Children(func() {
			if len(posts) == 0 {
				ui.Text(c.Key("empty"), i18n.T("herdr.swarm.noPosts", "Nothing on the board yet")).FontSize(13).TextColor(p.MutedForeground).
					FillWidth().TextAlign(ui.Center).Padding(52, 0)
			}
			if len(posts) > 0 && posts[0].Seq > 1 && s.Total > len(s.Posts) {
				ui.Text(c.Key("older"), i18n.T("herdr.swarm.older", "Earlier posts are on the computer: alma swarm read --since 0")).
					FontSize(12).TextColor(p.MutedForeground.Alpha(.7)).FillWidth().TextAlign(ui.Center).Padding(6.5, 0)
			}
			var prev *hdcSwarmPost
			y := swarmTop
			for i, pp := range posts {
				at, fresh := st.arrived[pp.Seq]
				animating := fresh && time.Since(at) < hdcEnterD
				grouped := hdcSwarmGrouped(prev, pp)
				post := pp
				h, known := st.postH[pp.Seq]
				// Keep the last 8 posts and animating posts unculled so tail scroll stays crisp.
				if cullOn && known && !animating && i < len(posts)-8 && (y+h < scrollTop-swarmOverscan || y > scrollTop+viewH+swarmOverscan) {
					ui.Box(c.Key("p-" + strconv.Itoa(pp.Seq))).FillWidth().Height(h)
					y += h + swarmGap
					prev = pp
					continue
				}
				wrap := ui.Column(c.Key("pw-" + strconv.Itoa(pp.Seq))).FillWidth()
				wrap.Children(func() {
					hdcRise(c, "p-"+strconv.Itoa(pp.Seq), 8, hdcEnterD, animating, func() {
						a.hdcSwarmPostRow(c, p, ps, s, post, grouped)
					})
				})
				if bh := wrap.Bounds().H; bh > 0 {
					st.postH[pp.Seq] = bh
					y += bh + swarmGap
				} else if known {
					y += h + swarmGap
				} else {
					y += 56 + swarmGap
				}
				prev = pp
			}
		})
	})
	a.hdcSwarmComposer(c.Key("composer"), p, ps, s)
}

func hdcContains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func (a *App) hdcSwarmPostRow(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, s *hdcSwarmSnap, pp *hdcSwarmPost, grouped bool) {
	st := &ps.swarm
	mine := hdcSwarmNames(pp, hdcSwarmYou)
	// From the top: the avatar beside the name, however long the post.
	row := ui.Row(c.Key("row")).FillWidth().AlignItems(ui.Start).Gap(11.375).Padding(4.875, hdcSwarmBleed).Radius(9.75)
	if !grouped {
		row.Margin(9.75, 0, 0, 0)
	}
	if mine {
		row.Background(p.Primary.Alpha(.08))
	}
	if pp.Kind == "stall" || pp.Kind == "nudge" || pp.Kind == "system" {
		row.Opacity(.8)
	}
	row.Children(func() {
		ui.Box(c.Key("av")).Width(hdcSwarmPostAv).Shrink(0).Children(func() {
			if !grouped {
				hdcSwarmAvatar(c, p, pp.Agent, hdcSwarmPostAv)
			}
		})
		ui.Column(c.Key("main")).Grow(1).MinWidth(0).Gap(1.625).Children(func() {
			if !grouped {
				ui.Row(c.Key("h")).FillWidth().AlignItems(ui.Baseline).Gap(6.5).Children(func() {
					name := pp.Agent
					if name == hdcSwarmYou {
						name = i18n.T("herdr.swarm.you", "You")
					}
					ui.Text(c.Key("name"), name).FontSize(13).FontWeight(600).LineHeight(1.4).TextColor(p.Foreground).SingleLine().Shrink(0)
					hdcSwarmBadge(c.Key("badge"), p, pp.Kind)
					if pp.Channel != "" && pp.Channel != "main" {
						ui.Text(c.Key("ch"), "#"+pp.Channel).FontSize(12).LineHeight(1.4).TextColor(p.MutedForeground).SingleLine().Shrink(0)
					}
					if t := hdcSwarmTime(pp.Time); !t.IsZero() {
						ui.Text(c.Key("tm"), t.Local().Format("15:04")).FontSize(11.5).LineHeight(1.4).FontFeatures("tnum").TextColor(p.MutedForeground.Alpha(.75)).Shrink(0)
					}
				})
			}
			t := ui.RichText(c.Key("txt"), hdcSwarmSpans(p, strings.TrimSpace(pp.Text), s.Me)...).FontSize(13).LineHeight(1.6).
				TextColor(p.Foreground.Alpha(.88)).FillWidth().TextAlign(ui.Start).Selectable()
			if pp.Kind == "stall" || pp.Kind == "nudge" {
				t.TextColor(p.MutedForeground)
			}
			if hdcSwarmLong(pp.Text, st.postW-120) {
				open := st.expanded[pp.Seq]
				label := i18n.T("herdr.prompt.showLess", "Show less")
				if !open {
					t.MaxLines(hdcSwarmClamp).Ellipsis("…")
					label = i18n.T("herdr.swarm.more", "More")
				}
				more := ui.ButtonBase(c.Key("more")).AlignSelf(ui.Start).Shrink(0).Padding(1.625, 0, 3.25, 0).Label(label)
				fg := p.MutedForeground
				if more.Hovered() {
					fg = p.Foreground
				}
				fg = fadeColor(more, fgKey{}, fg, hoverDuration)
				more.Children(func() {
					ui.Text(c, label).FontSize(12).FontWeight(500).LineHeight(1.4).TextColor(fg).SingleLine()
				})
				if more.Clicked() {
					if st.expanded == nil {
						st.expanded = map[int]bool{}
					}
					st.expanded[pp.Seq] = !open
				}
			}
		})
		// Its number, what a #ref in another post means: a column of its
		// own, so it never moves the text.
		ui.Text(c.Key("seq"), "#"+strconv.Itoa(pp.Seq)).FontSize(11.5).LineHeight(1.6).FontFeatures("tnum").
			TextColor(p.MutedForeground.Alpha(.5)).SingleLine().MinWidth(26).Shrink(0).TextAlign(ui.End)
	})
}

// hdcSwarmPostAv is the avatar beside a post.
const hdcSwarmPostAv = float32(26)

// hdcSwarmClamp is how many lines a long post shows until it is opened, and
// hdcSwarmLong whether one is long: a few lines past the clamp, so More
// always has more than a line or two to show.
const hdcSwarmClamp = 5

func hdcSwarmLong(text string, w float32) bool {
	if w <= 0 {
		w = 640 // not measured yet
	}
	per := max(20, int(w/6.6)) // columns of 13px text; a wide character takes two
	n := 0
	for line := range strings.SplitSeq(strings.TrimSpace(text), "\n") {
		cols := 0
		for _, r := range line {
			cols++
			if r >= 0x1100 {
				cols++
			}
		}
		if n += max(1, (cols+per-1)/per); n > hdcSwarmClamp+3 {
			return true
		}
	}
	return false
}

// hdcSwarmBadge says what kind of post it is, beside its author.
func hdcSwarmBadge(c *ui.Context, p *theme.Palette, kind string) {
	label := ""
	switch kind {
	case "done":
		label = i18n.T("herdr.swarm.badge.done", "Done")
	case "brief":
		label = i18n.T("herdr.swarm.badge.brief", "Brief")
	case "stall":
		label = i18n.T("herdr.swarm.badge.stall", "Stalled")
	default:
		return
	}
	ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(3.25).Padding(0, 5.6875).Height(16.25).Radius(5).Background(hdcSwarmFill(p)).Children(func() {
		fg := p.MutedForeground
		if kind == "done" {
			fg = p.Foreground
			ui.Icon(c, hdciCheck).Size(9.75, 9.75).TextColor(fg)
		}
		ui.Text(c, label).FontSize(11).FontWeight(500).LineHeight(1.4).TextColor(fg).SingleLine()
	})
}

// hdcSwarmGrouped is whether a post goes under the one before it, without
// its author again: the same one's, of the same kind (talk, or a round of
// briefs), within two minutes.
func hdcSwarmGrouped(prev, pp *hdcSwarmPost) bool {
	return prev != nil && prev.Agent == pp.Agent && prev.Channel == pp.Channel && prev.Kind == pp.Kind &&
		(pp.Kind == "" || pp.Kind == "brief") &&
		hdcSwarmTime(pp.Time).Sub(hdcSwarmTime(prev.Time)) < 2*time.Minute
}

// hdcSwarmAvatar is a member's monogram: the coordinator solid, the person
// in the primary color, the monitor an hourglass, every worker the same
// quiet disc.
func hdcSwarmAvatar(c *ui.Context, p *theme.Palette, name string, size float32) {
	bg, fg := hdcSwarmDisc(p), p.Foreground.Alpha(.85)
	switch name {
	case hdcSwarmCoord:
		bg, fg = p.Foreground, hdcSwarmPanelBg(p)
	case hdcSwarmYou:
		bg, fg = p.Primary, p.PrimaryForeground
	}
	ui.Row(c.Key("a-"+name)).Size(size, size).Radius(9999).Background(bg).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
		if name == hdcSwarmMonitor {
			ui.Icon(c, hdciHourglass).Size(size*.46, size*.46).TextColor(p.MutedForeground)
			return
		}
		ui.Text(c, hdcSwarmInitial(name)).FontSize(size * .43).FontWeight(600).LineHeight(1.2).TextColor(fg)
	})
}

// hdcSwarmMark is a member's state on the shoulder of its disc: a dot that
// breathes while it works, a tick once it is done. on is what the disc sits
// on, which the mark is cut out of. Whether it moves is said back, for the
// caller to ask for the next frame.
func hdcSwarmMark(pt *ui.Painter, p *theme.Palette, x, y float32, state string, done bool, on ui.Color, now time.Time, phase float64, still bool) bool {
	if done {
		hdcSwarmCircle(pt, x, y, 7.25, on)
		hdcSwarmCircle(pt, x, y, 5.5, p.Foreground)
		pt.StrokePath(new(ui.Path).MoveTo(x-2.3, y+.2).LineTo(x-.6, y+1.9).LineTo(x+2.4, y-1.6), 1.35, hdcSwarmPanelBg(p))
		return false
	}
	moves := state == "working" && !still
	hdcSwarmCircle(pt, x, y, 5.25, on)
	if moves {
		v := hdcSwarmPulse(now, phase)
		hdcSwarmCircle(pt, x, y, 3.5+3*v, p.Foreground.Alpha(.2*(1-v)))
	}
	hdcSwarmCircle(pt, x, y, 3.5, hdcSwarmStateColor(p, state))
	return moves
}

func hdcSwarmInitial(name string) string {
	for _, r := range strings.ToUpper(name) {
		return string(r)
	}
	return "?"
}

func (a *App) hdcSwarmComposer(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, s *hdcSwarmSnap) {
	st := &ps.swarm
	ui.Column(c).FillWidth().Shrink(0).Gap(4.875).Padding(13, hdcSwarmPadX, 16.25, hdcSwarmPadX).BorderWidth(1, 0, 0, 0).BorderColor(hdcSwarmLine(p)).Children(func() {
		if st.err != "" {
			ui.Text(c.Key("err"), st.err).FontSize(12).TextColor(p.Destructive).TextAlign(ui.Start).FillWidth()
		}
		field := ui.Row(c.Key("row")).FillWidth().AlignItems(ui.Center).Gap(6.5).Padding(3.25, 3.25, 3.25, 14.625).Radius(9999).
			Background(p.Foreground.Alpha(.03)).Transition(colorFade(hoverDuration))
		edge := p.Foreground.Alpha(.12)
		if field.FocusWithin() {
			edge = p.Foreground.Alpha(.26)
		}
		field.Border(1, edge).Children(func() {
			ph := i18n.T("herdr.swarm.placeholder", "Post to the board — @name wakes them")
			if st.channel != "" && st.channel != "main" {
				ph = i18n.T("herdr.swarm.placeholderIn", "Post to #{{channel}}", "channel", st.channel)
			}
			in := ui.TextInputBase(c.Key("in"), &st.draft).Grow(1).MinWidth(0).Height(26).FontSize(13).TextColor(p.Foreground).
				Placeholder(ph).PlaceholderColor(p.MutedForeground.Alpha(.8)).Label(ph)
			send := func() {
				text := strings.TrimSpace(st.draft)
				if text == "" || st.sending {
					return
				}
				body := map[string]any{"as": hdcSwarmYou, "id": s.Swarm.ID, "text": text}
				if st.channel != "" && st.channel != "main" {
					body["channel"] = st.channel
				}
				st.draft = ""
				st.follow, st.jump = true, true
				a.hdcSwarmCall(ps, "/api/herdr/swarm/post", body)
			}
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter && k.Mods == 0 {
					send()
					return true
				}
				return false
			})
			if st.focus {
				st.focus = false
				in.Focus()
			}
			ok := strings.TrimSpace(st.draft) != "" && !st.sending
			b := ui.ButtonBase(c.Key("send")).Size(26, 26).Shrink(0).Radius(9999).Justify(ui.Center).AlignItems(ui.Center).
				Label(i18n.T("herdr.swarm.send", "Post")).Disabled(!ok)
			bg := p.Foreground
			if !ok {
				bg = hdcSwarmFill(p)
			}
			b.Background(bg).Transition(colorFade(hoverDuration))
			if ok && b.Pressed() {
				b.Scale(.94, .94)
			}
			b.Children(func() {
				if st.sending {
					hdcSpin(c, 13, p.MutedForeground)
					return
				}
				fg := hdcSwarmPanelBg(p)
				if !ok {
					fg = p.MutedForeground
				}
				ui.Icon(c, hdciArrowUp).Size(13, 13).TextColor(fg)
			})
			if b.Clicked() {
				send()
			}
		})
	})
}

// ---- Members ----

func (a *App) hdcSwarmMembers(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, s *hdcSwarmSnap) {
	rows, depth := hdcSwarmTree(s)
	ui.Scroll(c.Key("sc")).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ui.Column(c.Key("rows")).FillWidth().Gap(1.625).Padding(11.375, hdcSwarmPadX-hdcSwarmBleed, hdcSwarmPadX, hdcSwarmPadX-hdcSwarmBleed).Children(func() {
			for _, m := range rows {
				ui.Column(c.Key("m-" + m.Name)).FillWidth().Children(func() {
					a.hdcSwarmMemberRow(c, p, ps, s, m, depth[m.Name])
				})
			}
		})
	})
}

func (a *App) hdcSwarmMemberRow(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, s *hdcSwarmSnap, m *hdcSwarmMember, depth int) {
	st := &ps.swarm
	killed := m.State == "killed"
	const av, gap = float32(30), float32(11.375)
	// Everyone the coordinator started stands level with it; a helper goes
	// in under its worker, its avatar below the worker's name.
	in := float32(max(0, depth-1)) * (av + gap)
	row := ui.Row(c.Key("row")).FillWidth().AlignItems(ui.Center).Gap(gap).MinHeight(48.75).Padding(6.5, hdcSwarmBleed, 6.5, hdcSwarmBleed+in).Radius(9.75)
	if killed {
		row.Opacity(.45)
	}
	hover := row.Hovered()
	on := hdcSwarmPanelBg(p)
	if hover && !killed {
		row.Background(rowHover(p))
		on = on.Mix(p.Foreground, float32(rowHover(p).A)/255)
	}
	row.Transition(colorFade(hoverDuration))
	still := c.Preferences().ReduceMotion
	fps := float32(30)
	if !d1Active(c) {
		fps = d1ClockInactiveFPS
	}
	row.Children(func() {
		ui.Box(c.Key("av")).Size(av, av).Shrink(0).DrawOver(func(pt *ui.Painter, r ui.Rect) {
			if killed {
				return
			}
			if hdcSwarmMark(pt, p, r.X+r.W-3.5, r.Y+r.H-3.5, m.State, m.Done, on, pt.Now(), float64(len(m.Name))*.11, still) {
				pt.AnimationFrameRate(fps)
			}
		}).Children(func() {
			hdcSwarmAvatar(c, p, m.Name, av)
		})
		open := ui.ButtonBase(c.Key("open")).Grow(1).MinWidth(0).Label(m.Name)
		if !killed {
			szTitleTip(c, p, open, i18n.T("herdr.swarm.openChat", "Open {{name}}'s chat", "name", m.Name))
		}
		open.Children(func() {
			ui.Column(c.Key("txt")).Grow(1).MinWidth(0).Gap(.8125).Children(func() {
				ui.Row(c.Key("l1")).FillWidth().AlignItems(ui.Center).Gap(6.5).Children(func() {
					n := ui.Text(c, m.Name).FontSize(13).FontWeight(600).LineHeight(1.4).TextColor(p.Foreground).SingleLine().Shrink(0)
					if killed {
						n.Strikethrough()
					}
					if m.Role == hdcSwarmCoord && m.Name != hdcSwarmCoord {
						ui.Text(c.Key("role"), i18n.T("herdr.swarm.coordinator", "coordinator")).FontSize(12).LineHeight(1.4).TextColor(p.MutedForeground).SingleLine().Shrink(0)
					}
					hdcSwarmStateNote(c.Key("state"), p, m)
					if m.Unread > 0 && !killed {
						// Beside the name, so the columns at the right keep
						// their places.
						ui.Row(c.Key("unread")).Shrink(0).Padding(0, 4.875).MinWidth(16.25).Height(16.25).Radius(9999).Background(hdcSwarmDisc(p)).
							Justify(ui.Center).AlignItems(ui.Center).Children(func() {
							ui.Text(c, strconv.Itoa(m.Unread)).FontSize(11).FontWeight(600).LineHeight(1.4).FontFeatures("tnum").TextColor(p.Foreground)
						})
					}
				})
				line := m.Brief
				if m.State == "working" && m.Activity != "" {
					// Still text: its state dot says it works; a sweep on every
					// member at once was noise.
					line = m.Activity
				}
				if line != "" {
					ui.Text(c.Key("line"), line).FontSize(12.5).LineHeight(1.4).TextColor(p.MutedForeground).SingleLine().Ellipsis("…").MinWidth(0).FillWidth().TextAlign(ui.Start)
				}
			})
		})
		if open.Clicked() {
			a.hdcSwarmOpenChat(ps, m)
		}
		var meta []string
		if m.Agent != "" {
			meta = append(meta, m.Agent)
		}
		if m.Model != "" {
			meta = append(meta, herdr.ModelDisplayName(m.Model))
		}
		if len(meta) > 0 {
			ui.Text(c.Key("meta"), strings.Join(meta, " · ")).FontSize(12).LineHeight(1.4).TextColor(p.MutedForeground).SingleLine().Shrink(0)
		}
		// The last column: how much it posted, and under the pointer the way
		// to kill it, in the same place. Killing takes two clicks, the
		// second within three seconds.
		armed := st.armed == m.Name && time.Since(st.armedAt) < 3*time.Second
		canKill := !killed && m.Role != hdcSwarmCoord && s.Swarm.Done == nil
		ui.Row(c.Key("end")).Shrink(0).MinWidth(39).Height(26).AlignItems(ui.Center).Justify(ui.End).Children(func() {
			if !canKill || (!hover && !armed) {
				if m.Posts > 0 {
					ui.Row(c.Key("posts")).Shrink(0).AlignItems(ui.Center).Gap(4.0625).Children(func() {
						ui.Icon(c, hdciMessageSquare).Size(11.375, 11.375).TextColor(p.MutedForeground.Alpha(.75))
						ui.Text(c, strconv.Itoa(m.Posts)).FontSize(12).LineHeight(1.4).FontFeatures("tnum").TextColor(p.MutedForeground)
					})
				}
				return
			}
			label := i18n.T("herdr.swarm.kill", "Kill {{name}}", "name", m.Name)
			var k ui.Element
			if armed {
				// Armed, it is the danger text button (mgBtn), small.
				k = mgBtn(c.Key("kill"), p, btnOpt{V: btnDanger, Sm: true, Label: i18n.T("herdr.swarm.killConfirm", "Kill")}).Label(label)
				c.After(3*time.Second - time.Since(st.armedAt))
			} else {
				k = ui.ButtonBase(c.Key("kill")).Height(26).MinWidth(26).Radius(radiusSm).Margin(0, -7.3125, 0, 0).Justify(ui.Center).AlignItems(ui.Center).Label(label)
				fg := p.MutedForeground
				if k.Hovered() {
					k.Background(hdcSwarmFill(p))
					fg = p.Foreground
				}
				k.Children(func() { ui.Icon(c, hdciXBold).Size(11.375, 11.375).TextColor(fg) })
			}
			szTitleTip(c, p, k, label)
			if k.Clicked() {
				if armed {
					st.armed = ""
					a.hdcSwarmCall(ps, "/api/herdr/swarm/kill", map[string]any{"as": hdcSwarmYou, "id": s.Swarm.ID, "name": m.Name})
				} else {
					st.armed, st.armedAt = m.Name, time.Now()
				}
			}
		})
	})
}

// ---- Graph ----

type hdcSwarmNode struct {
	name   string
	x, y   float32
	r      float32
	state  string
	done   bool
	parent string
}

// hdcSwarmLayout places the members: the coordinator in the middle, its
// workers on a ring around it as wide as the panel lets it be, each one's
// helpers on the rings outside, and the person above, when they took part.
func hdcSwarmLayout(s *hdcSwarmSnap, r ui.Rect) map[string]*hdcSwarmNode {
	nodes := map[string]*hdcSwarmNode{}
	cx, cy := r.X+r.W/2, r.Y+r.H/2+8
	rows, depth := hdcSwarmTree(s)
	var ring1 []*hdcSwarmMember
	kids := map[string][]*hdcSwarmMember{}
	rings := 1
	for _, m := range rows {
		if m.State == "killed" {
			continue
		}
		switch {
		case m.Role == hdcSwarmCoord:
			nodes[m.Name] = &hdcSwarmNode{name: m.Name, x: cx, y: cy, r: 22, state: m.State, done: s.Swarm.Done != nil}
		case depth[m.Name] <= 1:
			ring1 = append(ring1, m)
		default:
			kids[m.Parent] = append(kids[m.Parent], m)
			rings = max(rings, depth[m.Name])
		}
	}
	// The outermost ring leaves room for the names beside it; the ones
	// inside share what is left.
	ry := r.H * .345
	if rings > 1 {
		ry = r.H * .4
	}
	rx := max(ry*.8, min(ry*1.55, r.W/2-91))
	at := func(d int, t float64) (x, y float32) {
		f := float32(1)
		if rings > 1 {
			f = .62 + .38*float32(d-1)/float32(rings-1)
		}
		return cx + rx*f*float32(math.Cos(t)), cy + ry*f*float32(math.Sin(t))
	}
	angle := map[string]float64{}
	for i, m := range ring1 {
		// Half a step on: the top is the person's.
		t := -math.Pi/2 + 2*math.Pi*(float64(i)+.5)/float64(len(ring1))
		angle[m.Name] = t
		x, y := at(1, t)
		nodes[m.Name] = &hdcSwarmNode{name: m.Name, x: x, y: y, r: 18, state: m.State, done: m.Done, parent: m.Parent}
	}
	var place func(parent string, d int)
	place = func(parent string, d int) {
		ks := kids[parent]
		base := angle[parent]
		spread := 0.42 / float64(d)
		for i, k := range ks {
			t := base + spread*(float64(i)-float64(len(ks)-1)/2)
			angle[k.Name] = t
			x, y := at(d, t)
			nodes[k.Name] = &hdcSwarmNode{name: k.Name, x: x, y: y, r: 14, state: k.State, done: k.Done, parent: parent}
			place(k.Name, d+1)
		}
	}
	for _, m := range ring1 {
		place(m.Name, 2)
	}
	for i := range s.Posts {
		pp := &s.Posts[i]
		if pp.Agent == hdcSwarmYou || hdcSwarmNames(pp, hdcSwarmYou) {
			nodes[hdcSwarmYou] = &hdcSwarmNode{name: hdcSwarmYou, x: cx, y: r.Y + 30, r: 16, state: "you"}
			break
		}
	}
	return nodes
}

const hdcSwarmLabelH = float32(17)

// hdcSwarmLabel is where a member's name goes in the graph, and whether a
// line runs through it there all the same.
type hdcSwarmLabel struct {
	ui.Rect
	crossed bool
}

// hdcSwarmLabelSpots finds where each member's name goes: beside its circle,
// on the side away from the middle, or where the fewest lines run through
// it. Under every circle, as they were, the names sat on the lines and hid
// their arrowheads.
func hdcSwarmLabelSpots(nodes map[string]*hdcSwarmNode, edges []hdcSwarmEdge, r ui.Rect, width func(name string) float32) map[string]hdcSwarmLabel {
	names := make([]string, 0, len(nodes))
	for k := range nodes {
		names = append(names, k)
	}
	sort.Strings(names)
	const steps = 20
	var line []ui.Point
	for _, e := range edges {
		a, b := nodes[e.From], nodes[e.To]
		if a == nil || b == nil || a == b {
			continue
		}
		x0, y0, qx, qy, x1, y1 := hdcSwarmCurve(a, b)
		for i := range steps + 1 {
			x, y := hdcSwarmQuad(x0, y0, qx, qy, x1, y1, float32(i)/steps)
			line = append(line, ui.Point{X: x, Y: y})
		}
	}
	cx, cy := r.X+r.W/2, r.Y+r.H/2+8
	out := map[string]hdcSwarmLabel{}
	for _, k := range names {
		n := nodes[k]
		w := width(k)
		const off = 7
		dx, dy := n.x-cx, n.y-cy
		if l := float32(math.Hypot(float64(dx), float64(dy))); l > 1 {
			dx, dy = dx/l, dy/l
		} else {
			dx, dy = 0, 0
		}
		best := float32(math.MaxFloat32)
		for _, c := range []struct {
			ux, uy float32
			at     ui.Rect
		}{
			{0, 1, ui.Rect{X: n.x - w/2, Y: n.y + n.r + 4}},
			{1, 0, ui.Rect{X: n.x + n.r + off, Y: n.y - hdcSwarmLabelH/2}},
			{-1, 0, ui.Rect{X: n.x - n.r - off - w, Y: n.y - hdcSwarmLabelH/2}},
			{0, -1, ui.Rect{X: n.x - w/2, Y: n.y - n.r - 4 - hdcSwarmLabelH}},
		} {
			at := c.at
			at.W, at.H = w, hdcSwarmLabelH
			cost, crossed := 3*(1-(dx*c.ux+dy*c.uy)), false
			if at.X < r.X+4 || at.Y < r.Y+4 || at.X+w > r.X+r.W-4 || at.Y+at.H > r.Y+r.H-4 {
				cost += 1000
			}
			for _, q := range line {
				if q.X > at.X-3 && q.X < at.X+w+3 && q.Y > at.Y-1 && q.Y < at.Y+at.H+1 {
					cost += 4
					crossed = true
				}
			}
			for _, o := range names {
				m := nodes[o]
				if o != k {
					// The nearest the label comes to the other's circle.
					ex := max(at.X-m.x, 0, m.x-at.X-w)
					ey := max(at.Y-m.y, 0, m.y-at.Y-at.H)
					if ex*ex+ey*ey < (m.r+4)*(m.r+4) {
						cost += 200
					}
				}
				if l, ok := out[o]; ok && at.X < l.X+l.W+4 && l.X < at.X+w+4 && at.Y < l.Y+l.H && l.Y < at.Y+at.H {
					cost += 100
				}
			}
			if cost < best {
				best, out[k] = cost, hdcSwarmLabel{at, crossed}
			}
		}
	}
	return out
}

// hdcSwarmCurve is the bend an edge takes from a to b: to its left, so
// the two directions between a pair run apart.
func hdcSwarmCurve(a, b *hdcSwarmNode) (x0, y0, qx, qy, x1, y1 float32) {
	dx, dy := b.x-a.x, b.y-a.y
	l := float32(math.Hypot(float64(dx), float64(dy)))
	if l == 0 {
		return a.x, a.y, a.x, a.y, b.x, b.y
	}
	ux, uy := dx/l, dy/l
	x0, y0 = a.x+ux*(a.r+3), a.y+uy*(a.r+3)
	x1, y1 = b.x-ux*(b.r+4), b.y-uy*(b.r+4)
	mx, my := (x0+x1)/2, (y0+y1)/2
	bend := l * .14
	return x0, y0, mx - uy*bend, my + ux*bend, x1, y1
}

func hdcSwarmQuad(x0, y0, qx, qy, x1, y1, t float32) (float32, float32) {
	u := 1 - t
	return u*u*x0 + 2*u*t*qx + t*t*x1, u*u*y0 + 2*u*t*qy + t*t*y1
}

const hdcSwarmReplayStep = 260 * time.Millisecond
const hdcSwarmFlight = 900 * time.Millisecond

func hdcSwarmGraph(c *ui.Context, p *theme.Palette, st *hdcSwarmSt, s *hdcSwarmSnap) {
	replaying := !st.replay.IsZero() && time.Since(st.replay) < time.Duration(len(s.Posts)+4)*hdcSwarmReplayStep
	if !replaying {
		st.replay = time.Time{}
	}
	still := c.Preferences().ReduceMotion
	fps := float32(30) // a slow breath looks the same at 30
	if !d1Active(c) {
		fps = d1ClockInactiveFPS
	}
	ui.Box(c.Key("g")).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ui.Box(c.Key("canvas")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Draw(func(pt *ui.Painter, r ui.Rect) {
			hdcSwarmDrawGraph(pt, p, st, s, r, still, fps)
		})
		ui.Row(c.Key("tools")).Absolute().Right(hdcSwarmPadX).Top(14.625).Gap(6.5).Children(func() {
			label := i18n.T("herdr.swarm.replay", "Replay")
			if replaying {
				label = i18n.T("herdr.swarm.stopReplay", "Stop")
			}
			if hdcSwarmBtn(c.Key("replay"), p, hdciHistory, label).Clicked() {
				if replaying {
					st.replay = time.Time{}
				} else {
					st.replay = time.Now()
				}
			}
		})
		if replaying {
			// Where the replay is: #seq of the post in flight.
			i := int(time.Since(st.replay) / hdcSwarmReplayStep)
			if i < len(s.Posts) {
				pp := &s.Posts[i]
				ui.Column(c.Key("cap")).Absolute().Left(19.5).Right(19.5).Bottom(16.25).AlignItems(ui.Center).IgnoreInput(true).Children(func() {
					ui.Text(c, "#"+strconv.Itoa(pp.Seq)+"  "+pp.Agent+": "+strings.ReplaceAll(pp.Text, "\n", " ")).FontSize(12.5).
						TextColor(p.MutedForeground).SingleLine().Ellipsis("…").MaxWidth(620)
				})
			}
		}
	})
}

func hdcSwarmDrawGraph(pt *ui.Painter, p *theme.Palette, st *hdcSwarmSt, s *hdcSwarmSnap, r ui.Rect, still bool, fps float32) {
	now := pt.Now()
	nodes := hdcSwarmLayout(s, r)
	anim, breathe := false, false

	// Which edges to draw, and which posts are in flight.
	type flight struct {
		from, to string
		t        float32
	}
	var flights []flight
	edges := s.Edges
	top := 0
	for _, pp := range s.Posts {
		top = max(top, pp.Seq)
	}
	if !st.replay.IsZero() {
		upto := int(now.Sub(st.replay) / hdcSwarmReplayStep)
		m := map[[2]string]*hdcSwarmEdge{}
		edges = nil
		for i := 0; i < len(s.Posts) && i <= upto; i++ {
			pp := &s.Posts[i]
			for _, to := range pp.To {
				k := [2]string{pp.Agent, to}
				e := m[k]
				if e == nil {
					edges = append(edges, hdcSwarmEdge{From: pp.Agent, To: to})
					e = &edges[len(edges)-1]
					m = map[[2]string]*hdcSwarmEdge{}
					for j := range edges {
						m[[2]string{edges[j].From, edges[j].To}] = &edges[j]
					}
					e = m[k]
				}
				e.Count++
				e.Last = pp.Seq
			}
			if i >= upto-3 {
				t := float32(now.Sub(st.replay.Add(time.Duration(i)*hdcSwarmReplayStep))) / float32(hdcSwarmFlight)
				if t >= 0 && t <= 1 {
					for _, to := range pp.To {
						flights = append(flights, flight{pp.Agent, to, t})
					}
				}
			}
		}
		top = 0
		if upto >= 0 && upto < len(s.Posts) {
			top = s.Posts[upto].Seq
		} else if len(s.Posts) > 0 {
			top = s.Posts[len(s.Posts)-1].Seq
		}
		anim = true
	} else {
		for i := range s.Posts {
			pp := &s.Posts[i]
			at, ok := st.arrived[pp.Seq]
			if !ok {
				continue
			}
			t := float32(now.Sub(at)) / float32(hdcSwarmFlight)
			if t <= 1 {
				anim = true
				for _, to := range pp.To {
					flights = append(flights, flight{pp.Agent, to, t})
				}
			}
		}
	}

	// Edges: thicker for more posts, darker for more recent ones.
	for _, e := range edges {
		a, b := nodes[e.From], nodes[e.To]
		if a == nil || b == nil || a == b {
			continue
		}
		rec := float32(1) - float32(max(0, top-e.Last))/24
		rec = max(0, min(1, rec))
		col := p.Foreground.Alpha(.10 + .32*rec)
		if e.To == hdcSwarmYou || e.From == hdcSwarmYou {
			col = p.Primary.Alpha(.18 + .4*rec)
		}
		w := 1 + float32(math.Min(1.75, math.Log2(float64(e.Count))*.6))
		x0, y0, qx, qy, x1, y1 := hdcSwarmCurve(a, b)
		pt.StrokePath(new(ui.Path).MoveTo(x0, y0).QuadTo(qx, qy, x1, y1), w, col)
		// The arrowhead.
		tx, ty := x1-qx, y1-qy
		tl := float32(math.Hypot(float64(tx), float64(ty)))
		if tl > 0 {
			tx, ty = tx/tl, ty/tl
			s := float32(4.5) + w
			pt.FillPath(new(ui.Path).MoveTo(x1, y1).LineTo(x1-tx*s-ty*s*.55, y1-ty*s+tx*s*.55).LineTo(x1-tx*s+ty*s*.55, y1-ty*s-tx*s*.55).Close(), col)
		}
	}
	// The posts on their way.
	for _, f := range flights {
		a, b := nodes[f.from], nodes[f.to]
		if a == nil || b == nil || a == b {
			continue
		}
		x0, y0, qx, qy, x1, y1 := hdcSwarmCurve(a, b)
		t := 1 - float32(math.Pow(float64(1-f.t), 3)) // ease out
		x, y := hdcSwarmQuad(x0, y0, qx, qy, x1, y1, t)
		col := p.Foreground
		if f.to == hdcSwarmYou {
			col = p.Primary
		}
		fade := float32(1)
		if f.t > .85 {
			fade = (1 - f.t) / .15
		}
		hdcSwarmCircle(pt, x, y, 7, col.Alpha(.14*fade))
		hdcSwarmCircle(pt, x, y, 3.25, col.Alpha(fade))
	}
	// The members.
	names := make([]string, 0, len(nodes))
	for k := range nodes {
		names = append(names, k)
	}
	sort.Strings(names)
	label := func(name string) string {
		if name == hdcSwarmYou {
			return i18n.T("herdr.swarm.you", "You")
		}
		return name
	}
	// The names go by every line there is, also while a replay has drawn
	// only some: a name that moved with each post would hop about.
	spots := hdcSwarmLabelSpots(nodes, s.Edges, r, func(name string) float32 {
		w, _ := pt.MeasureText(0, ui.Span{Text: label(name), Size: 12, Weight: 500})
		return w
	})
	panel := hdcSwarmPanelBg(p)
	for i, k := range names {
		n := nodes[k]
		fill, fg := hdcSwarmDisc(p), p.Foreground.Alpha(.85)
		switch n.name {
		case hdcSwarmYou:
			fill, fg = p.Primary, p.PrimaryForeground
		case hdcSwarmCoord:
			fill, fg = p.Foreground, panel
		}
		hdcSwarmCircle(pt, n.x, n.y, n.r, fill)
		ini := hdcSwarmInitial(n.name)
		size := n.r * .8
		w, h := pt.MeasureText(0, ui.Span{Text: ini, Size: size, Weight: 600})
		pt.RichText(n.x-w/2, n.y-h/2, 0, ui.Span{Text: ini, Size: size, Weight: 600, Color: fg})
		if n.name != hdcSwarmYou {
			if hdcSwarmMark(pt, p, n.x+n.r*.74, n.y+n.r*.74, n.state, n.done, panel, now, float64(i)*.21, still) {
				breathe = true
			}
		}
		lc := p.Foreground.Alpha(.8)
		if n.state == "stopped" {
			lc = p.MutedForeground
		}
		at := spots[k]
		if at.crossed {
			// The line stops short of the letters, as on a map.
			for a := range 8 {
				sin, cos := math.Sincos(float64(a) * math.Pi / 4)
				pt.RichText(at.X+2*float32(cos), at.Y+1+2*float32(sin), 0, ui.Span{Text: label(k), Size: 12, Weight: 500, Color: panel})
			}
		}
		pt.RichText(at.X, at.Y+1, 0, ui.Span{Text: label(k), Size: 12, Weight: 500, Color: lc})
	}
	if len(nodes) <= 1 {
		msg := i18n.T("herdr.swarm.noGraph", "Mentions between members show up here")
		w, _ := pt.MeasureText(0, ui.Span{Text: msg, Size: 13})
		pt.RichText(r.X+r.W/2-w/2, r.Y+r.H-40, 0, ui.Span{Text: msg, Size: 13, Color: p.MutedForeground})
	}
	switch {
	case anim:
		pt.AnimationFrame()
	case breathe:
		pt.AnimationFrameRate(fps)
	}
}
