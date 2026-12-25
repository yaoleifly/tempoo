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
type hdcSwarmBarKey struct{}
type hdcSwarmTabXKey struct{}
type hdcSwarmTabWKey struct{}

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
	ui.Row(c.Key("head")).FillWidth().Shrink(0).AlignItems(ui.Center).Gap(13).Padding(16.25, 16.25, 13, 19.5).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(.6)).Children(func() {
		ui.Column(c.Key("tt")).Grow(1).MinWidth(0).Gap(1.625).Children(func() {
			ui.Text(c, hdcSwarmTitle(s)).FontSize(15).FontWeight(600).LineHeight(1.35).SingleLine().Ellipsis("…").TextAlign(ui.Start)
			var meta []string
			n := len(s.workers())
			meta = append(meta, hdcPlural("herdr.swarm.workers", "{{count}} worker", "{{count}} workers", n))
			meta = append(meta, hdcPlural("herdr.swarm.posts", "{{count}} post", "{{count}} posts", s.Total))
			if t := hdcSwarmTime(s.Swarm.CreatedAt); !t.IsZero() {
				meta = append(meta, i18n.T("herdr.swarm.since", "since {{time}}", "time", t.Local().Format("15:04")))
			}
			ui.Text(c, strings.Join(meta, " · ")).FontSize(12).TextColor(p.MutedForeground).SingleLine().TextAlign(ui.Start)
		})
		// The tabs, a segmented control whose thumb slides between them.
		seg := ui.Row(c.Key("seg")).Shrink(0).Radius(9.75).Background(p.Muted.Alpha(.7)).Padding(2.4375)
		sel := 0
		for i, t := range hdcSwarmTabs {
			if t.id == st.tab || (st.tab == "" && i == 0) {
				sel = i
			}
		}
		var tabs []ui.Element
		seg.Children(func() {
			thumb := ui.Box(c.Key("thumb")).Absolute().Top(2.4375).Bottom(2.4375).Radius(7.3125).Background(bg2(p)).
				Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, .08)).IgnoreInput(true)
			for i, t := range hdcSwarmTabs {
				label := i18n.T(t.key, t.en)
				b := ui.ButtonBase(c.Key("tab-"+t.id)).Padding(3.25, 11.375).Radius(7.3125).Label(label)
				fg := p.MutedForeground
				if i == sel {
					fg = p.Foreground
				} else if b.Hovered() {
					fg = p.Foreground.Alpha(.8)
				}
				fg = fadeColor(b, fgKey{}, fg, hoverDuration)
				b.Children(func() {
					txt := label
					if t.id == "board" {
						if m, _ := s.needsYou(); m > 0 {
							txt = label + " · " + strconv.Itoa(m)
						}
					}
					ui.Text(c, txt).FontSize(12.5).FontWeight(500).TextColor(fg).SingleLine()
				})
				if b.Clicked() {
					st.tab = t.id
					if t.id == "board" {
						st.jump = true
					}
				}
				tabs = append(tabs, b)
			}
			if sel < len(tabs) {
				r := tabs[sel].LayoutBounds()
				ease := ui.CubicBezier(.77, 0, .175, 1)
				x := thumb.AnimateWith(hdcSwarmTabXKey{}, r.X, 220*time.Millisecond, ease)
				w := thumb.AnimateWith(hdcSwarmTabWKey{}, r.W, 220*time.Millisecond, ease)
				thumb.Left(x).Width(w)
				if r.W == 0 {
					thumb.Opacity(0)
				}
			}
		})
	})
}

// hdcSwarmPanelBg is the panel's own background (hdcDialog's).
func hdcSwarmPanelBg(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#262626")
	}
	return ui.Hex("#ffffff")
}

// bg2 is the raised surface inside the panel: the thumb, a card.
func bg2(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#333333")
	}
	return ui.Hex("#ffffff")
}

// ---- Overview ----

func (a *App) hdcSwarmOverview(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, s *hdcSwarmSnap) {
	st := &ps.swarm
	ui.Scroll(c.Key("sc")).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ui.Column(c.Key("col")).FillWidth().Gap(19.5).Padding(19.5, 22.75, 22.75, 22.75).Children(func() {
			// The goal.
			ui.Column(c.Key("goal")).FillWidth().Gap(4.875).Children(func() {
				title, line := hdcSwarmTitle(s), ""
				if s.Plan != nil && s.Plan.Goal != nil {
					if s.Plan.Goal.Title != "" {
						title = s.Plan.Goal.Title
					}
					line = s.Plan.Goal.Line
				}
				ui.Text(c, title).FontSize(19.5).FontWeight(600).LineHeight(1.3).TextAlign(ui.Start).FillWidth()
				if line != "" {
					ui.Text(c, line).FontSize(13).LineHeight(1.55).TextColor(p.MutedForeground).TextAlign(ui.Start).FillWidth()
				}
			})
			if d := s.Swarm.Done; d != nil {
				ui.Row(c.Key("done")).FillWidth().Gap(9.75).Padding(11.375, 13).Radius(13).Background(p.Muted.Alpha(.55)).Children(func() {
					ui.Icon(c, hdciCircleCheck).Size(14.625, 14.625).TextColor(p.Foreground).Shrink(0).Margin(1.625, 0, 0, 0)
					ui.Column(c.Key("t")).Grow(1).MinWidth(0).Gap(1.625).Children(func() {
						ui.Text(c, i18n.T("herdr.swarm.finished", "Finished")).FontSize(13).FontWeight(600).TextAlign(ui.Start)
						if d.Summary != "" {
							ui.Text(c, d.Summary).FontSize(13).LineHeight(1.55).TextColor(p.MutedForeground).TextAlign(ui.Start).FillWidth()
						}
					})
				})
			}
			// How far: the bar, and where each member stands.
			ws := s.workers()
			done := 0
			for _, m := range ws {
				if m.Done {
					done++
				}
			}
			ui.Column(c.Key("prog")).FillWidth().Gap(9.75).Children(func() {
				ui.Row(c.Key("lbl")).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("herdr.swarm.progress", "Progress")).FontSize(12.5).FontWeight(600).TextColor(p.MutedForeground)
					ui.Box(c).Grow(1)
					ui.Text(c, i18n.T("herdr.swarm.ofDone", "{{done}} of {{total}} done", "done", strconv.Itoa(done), "total", strconv.Itoa(len(ws)))).
						FontSize(12.5).FontFeatures("tnum").TextColor(p.MutedForeground)
				})
				frac := float32(0)
				if len(ws) > 0 {
					frac = float32(done) / float32(len(ws))
				}
				bar := ui.Box(c.Key("bar")).FillWidth().Height(5).Radius(9999).Background(p.Muted)
				v := bar.AnimateWith(hdcSwarmBarKey{}, frac, 280*time.Millisecond, ui.CubicBezier(.77, 0, .175, 1))
				bar.Draw(func(pt *ui.Painter, r ui.Rect) {
					if v > 0 {
						pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: max(r.H, r.W*v), H: r.H}, p.Foreground, r.H/2)
					}
				})
				ui.Row(c.Key("stats")).FillWidth().Gap(8.125).Children(func() {
					for _, k := range []string{"working", "waiting", "blocked", "stopped"} {
						n := s.Swarm.Counts[k]
						if k == "working" {
							n += s.Swarm.Counts["starting"]
						}
						tile := ui.Column(c.Key("st-"+k)).Grow(1).Basis(0).MinWidth(0).Gap(1.625).Padding(9.75, 11.375).Radius(11.375).
							Border(1, p.Border.Alpha(.6))
						fg := p.Foreground
						if k == "blocked" && n > 0 {
							tile.Background(p.Primary.Alpha(.08)).Border(1, p.Primary.Alpha(.3))
							fg = p.Primary
						}
						if n == 0 {
							fg = p.MutedForeground.Alpha(.6)
						}
						tile.Children(func() {
							ui.Row(c.Key("h")).AlignItems(ui.Center).Gap(3.25).Children(func() {
								dot := k
								if n == 0 {
									dot = "waiting"
								}
								hdcSwarmDot(c.Key("d"), p, dot, 6, 0)
								ui.Text(c, hdcSwarmStateLabel(k)).FontSize(11.5).TextColor(p.MutedForeground).SingleLine()
							})
							ui.Text(c, strconv.Itoa(n)).FontSize(19.5).FontWeight(600).FontFeatures("tnum").TextColor(fg).TextAlign(ui.Start)
						})
					}
				})
			})
			// The threads of the plan, each with its tasks.
			for _, sec := range hdcSwarmSections(s) {
				ui.Column(c.Key("th-" + sec.id)).FillWidth().Gap(3.25).Children(func() {
					ui.Row(c.Key("h")).FillWidth().AlignItems(ui.Center).Gap(6.5).Padding(0, 0, 3.25, 0).Children(func() {
						ui.Text(c, sec.title).FontSize(12.5).FontWeight(600).TextColor(p.MutedForeground).SingleLine()
						if sec.goal != "" {
							ui.Text(c, sec.goal).FontSize(12.5).TextColor(p.MutedForeground.Alpha(.7)).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
						}
					})
					for _, m := range sec.members {
						task := m.Brief
						if s.Plan != nil && s.Plan.Tasks[m.Name] != "" {
							task = s.Plan.Tasks[m.Name]
						}
						a.hdcSwarmTaskRow(c.Key("t-"+m.Name), p, ps, m, task)
					}
				})
			}
			if s.Swarm.Done == nil {
				ui.Row(c.Key("foot")).FillWidth().Justify(ui.End).Padding(6.5, 0, 0, 0).Children(func() {
					armed := st.armed == "end" && time.Since(st.armedAt) < 3*time.Second
					label := i18n.T("herdr.swarm.end", "End swarm")
					if armed {
						label = i18n.T("herdr.swarm.endConfirm", "Click again to end")
						c.After(3*time.Second - time.Since(st.armedAt))
					}
					b := hdcOutlineBtn(c.Key("end"), p, nil, label)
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

func (a *App) hdcSwarmTaskRow(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, m *hdcSwarmMember, task string) {
	b := ui.ButtonBase(c).FillWidth().AlignItems(ui.Center).Gap(9.75).Padding(7.3125, 9.75).Radius(11.375).Label(m.Name)
	szTitleTip(c, p, b, i18n.T("herdr.swarm.openChat", "Open {{name}}'s chat", "name", m.Name))
	if b.Hovered() {
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() {
		if m.Done {
			ui.Icon(c, hdciCircleCheck).Size(13, 13).TextColor(p.Foreground).Shrink(0)
		} else {
			ui.Box(c.Key("dw")).Size(13, 13).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				hdcSwarmDot(c.Key("d"), p, m.State, 7, float64(len(m.Name))*.13)
			})
		}
		ui.Text(c.Key("n"), m.Name).FontSize(13).FontWeight(600).TextColor(p.Foreground).SingleLine().Shrink(0)
		line := task
		if m.State == "working" && m.Activity != "" {
			line = m.Activity
		}
		t := ui.Text(c.Key("task"), line).FontSize(13).TextColor(p.MutedForeground).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Shrink(1).TextAlign(ui.Start)
		if m.Done {
			t.TextColor(p.MutedForeground.Alpha(.7))
		}
		ui.Text(c.Key("s"), hdcSwarmStateLabel(m.State)).FontSize(12).TextColor(hdcSwarmStateLabelColor(p, m.State)).SingleLine().Shrink(0)
	})
	if b.Clicked() {
		a.hdcSwarmOpenChat(ps, m)
	}
}

func hdcSwarmStateLabelColor(p *theme.Palette, state string) ui.Color {
	switch state {
	case "blocked":
		return p.Primary
	case "working":
		return p.Foreground.Alpha(.75)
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
				sp.Color, sp.Background, sp.Radius = p.Primary, p.Primary.Alpha(.12), 4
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
		ui.Row(c.Key("chans")).FillWidth().Shrink(0).Gap(4.875).Padding(9.75, 19.5, 0, 19.5).Children(func() {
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
					bg, fg = p.Foreground, p.Background
				} else if b.Hovered() {
					bg = p.Muted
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
		st.jump = false
		sc.ScrollTo(0, math.MaxFloat32, ui.Animation{})
	} else if _, fresh := st.arrived[newest]; fresh && st.follow {
		sc.ScrollTo(0, math.MaxFloat32, ui.Animation{Duration: 240 * time.Millisecond, Ease: hdcEaseOut})
	}
	scEl := ui.Scroll(c.Key("sc")).TrackScroll(sc).FillWidth().Grow(1).MinHeight(0)
	sb := scEl.Bounds()
	viewH := sb.H
	scrollTop := sc.Y
	cullOn := viewH > 0 && len(posts) > 24
	if st.postH == nil || (sb.W > 0 && math.Abs(float64(sb.W-st.postW)) > 1) {
		st.postH = map[int]float32{}
		st.postW = sb.W
	}
	const swarmOverscan = float32(420)
	const swarmGap = float32(1.625)
	scEl.Children(func() {
		ui.Column(c.Key("posts")).FillWidth().Gap(swarmGap).Padding(9.75, 13, 13, 13).Children(func() {
			if len(posts) == 0 {
				ui.Text(c.Key("empty"), i18n.T("herdr.swarm.noPosts", "Nothing on the board yet")).FontSize(13).TextColor(p.MutedForeground).
					FillWidth().TextAlign(ui.Center).Padding(52, 0)
			}
			if len(posts) > 0 && posts[0].Seq > 1 && s.Total > len(s.Posts) {
				ui.Text(c.Key("older"), i18n.T("herdr.swarm.older", "Earlier posts are on the computer: alma swarm read --since 0")).
					FontSize(12).TextColor(p.MutedForeground.Alpha(.7)).FillWidth().TextAlign(ui.Center).Padding(6.5, 0)
			}
			var prev *hdcSwarmPost
			y := float32(9.75)
			for i, pp := range posts {
				at, fresh := st.arrived[pp.Seq]
				animating := fresh && time.Since(at) < hdcEnterD
				grouped := prev != nil && prev.Agent == pp.Agent && pp.Kind == "" && prev.Kind == "" &&
					hdcSwarmTime(pp.Time).Sub(hdcSwarmTime(prev.Time)) < 2*time.Minute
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
	row := ui.Row(c.Key("row")).FillWidth().Gap(9.75).Padding(4.875, 9.75).Radius(11.375)
	if !grouped {
		row.Margin(6.5, 0, 0, 0)
	}
	if mine {
		row.Background(p.Primary.Alpha(.1))
	}
	if pp.Kind == "stall" || pp.Kind == "nudge" || pp.Kind == "system" {
		row.Opacity(.8)
	}
	row.Children(func() {
		ui.Box(c.Key("av")).Size(24, 24).Shrink(0).Children(func() {
			if !grouped {
				hdcSwarmAvatar(c, p, s, pp.Agent, 24)
			}
		})
		ui.Column(c.Key("main")).Grow(1).MinWidth(0).Gap(1.625).Children(func() {
			if !grouped {
				ui.Row(c.Key("h")).FillWidth().AlignItems(ui.Center).Gap(6.5).Children(func() {
					name := pp.Agent
					if name == hdcSwarmYou {
						name = i18n.T("herdr.swarm.you", "You")
					}
					ui.Text(c, name).FontSize(13).FontWeight(600).TextColor(p.Foreground).SingleLine().Shrink(0)
					if pp.Channel != "" && pp.Channel != "main" {
						ui.Text(c.Key("ch"), "#"+pp.Channel).FontSize(12).TextColor(p.MutedForeground).SingleLine().Shrink(0)
					}
					if t := hdcSwarmTime(pp.Time); !t.IsZero() {
						ui.Text(c.Key("tm"), t.Local().Format("15:04")).FontSize(11.5).FontFeatures("tnum").TextColor(p.MutedForeground.Alpha(.75)).Shrink(0)
					}
					ui.Box(c).Grow(1)
					ui.Text(c.Key("seq"), "#"+strconv.Itoa(pp.Seq)).FontSize(11.5).FontFeatures("tnum").TextColor(p.MutedForeground.Alpha(.55)).Shrink(0)
				})
			}
			ui.Row(c.Key("b")).FillWidth().Gap(6.5).AlignItems(ui.Start).Children(func() {
				badge := ""
				switch {
				case pp.Kind == "done":
					badge = i18n.T("herdr.swarm.badge.done", "Done")
				case pp.Kind == "brief":
					badge = i18n.T("herdr.swarm.badge.brief", "Brief")
				case pp.Kind == "stall":
					badge = i18n.T("herdr.swarm.badge.stall", "Stalled")
				}
				if badge != "" {
					ui.Row(c.Key("badge")).Shrink(0).AlignItems(ui.Center).Gap(3.25).Padding(.8125, 6.5).Radius(6.5).Margin(1.625, 0, 0, 0).
						Background(p.Muted).Children(func() {
						if pp.Kind == "done" {
							ui.Icon(c, hdciCheck).Size(9.75, 9.75).TextColor(p.Foreground)
						}
						ui.Text(c, badge).FontSize(11).FontWeight(600).TextColor(p.Foreground).SingleLine()
					})
				}
				t := ui.RichText(c.Key("txt"), hdcSwarmSpans(p, strings.TrimSpace(pp.Text), s.Me)...).FontSize(13).LineHeight(1.55).
					TextColor(p.Foreground.Alpha(.92)).Grow(1).MinWidth(0).TextAlign(ui.Start).Selectable()
				if pp.Kind == "stall" || pp.Kind == "nudge" {
					t.TextColor(p.MutedForeground)
				}
				if !st.expanded[pp.Seq] && (strings.Count(pp.Text, "\n") > 8 || len(pp.Text) > 900) {
					t.MaxLines(8).Ellipsis("…")
					more := ui.ButtonBase(c.Key("more")).Shrink(0).Label(i18n.T("herdr.swarm.more", "More"))
					more.Children(func() {
						ui.Text(c, i18n.T("herdr.swarm.more", "More")).FontSize(12).TextColor(p.MutedForeground)
					})
					if more.Clicked() {
						if st.expanded == nil {
							st.expanded = map[int]bool{}
						}
						st.expanded[pp.Seq] = true
					}
				}
			})
		})
	})
}

// hdcSwarmAvatar is a member's monogram: the coordinator solid, the person
// in the primary color, the monitor an hourglass, every worker the same
// quiet disc with its state on the rim.
func hdcSwarmAvatar(c *ui.Context, p *theme.Palette, s *hdcSwarmSnap, name string, size float32) {
	bg, fg := p.Muted, p.Foreground
	switch name {
	case hdcSwarmCoord:
		bg, fg = p.Foreground, p.Background
	case hdcSwarmYou:
		bg, fg = p.Primary, p.PrimaryForeground
	}
	box := ui.Box(c.Key("a-"+name)).Size(size, size).Radius(9999).Background(bg).Justify(ui.Center).AlignItems(ui.Center).Shrink(0)
	box.Children(func() {
		if name == hdcSwarmMonitor {
			ui.Icon(c, hdciHourglass).Size(size*.5, size*.5).TextColor(p.MutedForeground)
			return
		}
		ui.Text(c, hdcSwarmInitial(name)).FontSize(size * .46).FontWeight(600).TextColor(fg)
	})
	if m := s.member(name); m != nil && name != hdcSwarmCoord && (m.State == "working" || m.State == "blocked") {
		box.Border(1.5, hdcSwarmStateColor(p, m.State))
	}
}

func hdcSwarmInitial(name string) string {
	for _, r := range strings.ToUpper(name) {
		return string(r)
	}
	return "?"
}

func (a *App) hdcSwarmComposer(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, s *hdcSwarmSnap) {
	st := &ps.swarm
	ui.Column(c).FillWidth().Shrink(0).Gap(4.875).Padding(9.75, 13, 13, 13).BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(.6)).Children(func() {
		if st.err != "" {
			ui.Text(c.Key("err"), st.err).FontSize(12).TextColor(p.Destructive).TextAlign(ui.Start).FillWidth()
		}
		ui.Row(c.Key("row")).FillWidth().AlignItems(ui.Center).Gap(6.5).Padding(3.25, 3.25, 3.25, 13).Radius(9999).
			Border(1, p.Border).Background(p.Background).Children(func() {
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
				bg = p.Muted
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
				fg := p.Background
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
		ui.Column(c.Key("rows")).FillWidth().Gap(1.625).Padding(9.75, 13, 16.25, 13).Children(func() {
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
	row := ui.Row(c.Key("row")).FillWidth().AlignItems(ui.Center).Gap(9.75).Padding(8.125, 9.75, 8.125, 9.75+float32(depth)*19.5).Radius(13)
	if killed {
		row.Opacity(.45)
	}
	hover := row.Hovered()
	if hover && !killed {
		row.Background(rowHover(p))
	}
	row.Transition(colorFade(hoverDuration))
	row.Children(func() {
		hdcSwarmAvatar(c, p, s, m.Name, 28)
		open := ui.ButtonBase(c.Key("open")).Grow(1).MinWidth(0).Label(m.Name)
		if !killed {
			szTitleTip(c, p, open, i18n.T("herdr.swarm.openChat", "Open {{name}}'s chat", "name", m.Name))
		}
		open.Children(func() {
			ui.Column(c.Key("txt")).Grow(1).MinWidth(0).Gap(1.625).Children(func() {
				ui.Row(c.Key("l1")).FillWidth().AlignItems(ui.Center).Gap(6.5).Children(func() {
					n := ui.Text(c, m.Name).FontSize(13).FontWeight(600).TextColor(p.Foreground).SingleLine().Shrink(0)
					if killed {
						n.Strikethrough()
					}
					if m.Role == hdcSwarmCoord && m.Name != hdcSwarmCoord {
						ui.Text(c.Key("role"), i18n.T("herdr.swarm.coordinator", "coordinator")).FontSize(11.5).TextColor(p.MutedForeground).SingleLine().Shrink(0)
					}
					if m.Done {
						ui.Icon(c.Key("done"), hdciCircleCheck).Size(11.375, 11.375).TextColor(p.Foreground).Shrink(0)
					}
					ui.Row(c.Key("state")).Shrink(0).AlignItems(ui.Center).Gap(1.625).Children(func() {
						hdcSwarmDot(c.Key("d"), p, m.State, 6, float64(len(m.Name))*.11)
						ui.Text(c, hdcSwarmStateLabel(m.State)).FontSize(12).TextColor(hdcSwarmStateLabelColor(p, m.State)).SingleLine()
					})
				})
				line := m.Brief
				if m.State == "working" && m.Activity != "" {
					// Still text: its state dot says it works; a sweep on every
					// member at once was noise.
					ui.Text(c.Key("act"), m.Activity).FontSize(12.5).LineHeight(1.4).TextColor(p.MutedForeground).SingleLine().Ellipsis("…").MinWidth(0).FillWidth().TextAlign(ui.Start)
				} else if line != "" {
					ui.Text(c.Key("brief"), line).FontSize(12.5).LineHeight(1.4).TextColor(p.MutedForeground).SingleLine().Ellipsis("…").MinWidth(0).FillWidth().TextAlign(ui.Start)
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
			ui.Text(c.Key("meta"), strings.Join(meta, " · ")).FontSize(12).TextColor(p.MutedForeground).SingleLine().Shrink(0)
		}
		ui.Row(c.Key("posts")).Shrink(0).AlignItems(ui.Center).Gap(3.25).MinWidth(32.5).Justify(ui.End).Children(func() {
			ui.Icon(c, hdciMessageSquare).Size(11.375, 11.375).TextColor(p.MutedForeground.Alpha(.75))
			ui.Text(c, strconv.Itoa(m.Posts)).FontSize(12).FontFeatures("tnum").TextColor(p.MutedForeground)
		})
		if m.Unread > 0 && !killed {
			ui.Box(c.Key("unread")).Shrink(0).Padding(0, 5.6875).MinWidth(17.875).Height(17.875).Radius(9999).Background(p.Muted).
				Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ui.Text(c, strconv.Itoa(m.Unread)).FontSize(11).FontWeight(600).FontFeatures("tnum").TextColor(p.Foreground)
			})
		}
		// Kill: twice, the second click within three seconds.
		ui.Box(c.Key("kill-slot")).Shrink(0).MinWidth(26).Children(func() {
			if killed || m.Role == hdcSwarmCoord || s.Swarm.Done != nil {
				return
			}
			armed := st.armed == m.Name && time.Since(st.armedAt) < 3*time.Second
			if !hover && !armed {
				return
			}
			label := i18n.T("herdr.swarm.kill", "Kill {{name}}", "name", m.Name)
			var k ui.Element
			if armed {
				// Armed, it is the danger text button (mgBtn), small.
				k = mgBtn(c.Key("kill"), p, btnOpt{V: btnDanger, Sm: true, Label: i18n.T("herdr.swarm.killConfirm", "Kill")}).Label(label)
				c.After(3*time.Second - time.Since(st.armedAt))
			} else {
				k = ui.ButtonBase(c.Key("kill")).Height(26).MinWidth(26).Radius(radiusSm).Justify(ui.Center).AlignItems(ui.Center).Label(label)
				fg := p.MutedForeground
				if k.Hovered() {
					k.Background(p.Muted)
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
// workers on a ring around it, each one's helpers on an outer ring beside
// it, and the person above, when they took part.
func hdcSwarmLayout(s *hdcSwarmSnap, r ui.Rect) map[string]*hdcSwarmNode {
	nodes := map[string]*hdcSwarmNode{}
	cx, cy := r.X+r.W/2, r.Y+r.H/2+8
	short := min(r.W, r.H)
	r1 := short * .30
	r2 := short * .45
	rows, depth := hdcSwarmTree(s)
	var ring1 []*hdcSwarmMember
	kids := map[string][]*hdcSwarmMember{}
	for _, m := range rows {
		if m.State == "killed" {
			continue
		}
		switch {
		case m.Role == hdcSwarmCoord:
			nodes[m.Name] = &hdcSwarmNode{name: m.Name, x: cx, y: cy, r: 21, state: m.State, done: s.Swarm.Done != nil}
		case depth[m.Name] <= 1:
			ring1 = append(ring1, m)
		default:
			kids[m.Parent] = append(kids[m.Parent], m)
		}
	}
	angle := map[string]float64{}
	for i, m := range ring1 {
		t := -math.Pi/2 + 2*math.Pi*float64(i)/float64(max(1, len(ring1)))
		if len(ring1) > 1 {
			t += math.Pi / float64(len(ring1)) // keep the top for the person
		}
		angle[m.Name] = t
		nodes[m.Name] = &hdcSwarmNode{name: m.Name, x: cx + r1*float32(math.Cos(t)), y: cy + r1*float32(math.Sin(t)), r: 17, state: m.State, done: m.Done, parent: m.Parent}
	}
	var place func(parent string, d int)
	place = func(parent string, d int) {
		ks := kids[parent]
		base := angle[parent]
		spread := 0.42 / float64(d)
		for i, k := range ks {
			t := base + spread*(float64(i)-float64(len(ks)-1)/2)
			angle[k.Name] = t
			rad := r2 + float32(d-2)*short*.1
			nodes[k.Name] = &hdcSwarmNode{name: k.Name, x: cx + rad*float32(math.Cos(t)), y: cy + rad*float32(math.Sin(t)), r: 13, state: k.State, done: k.Done, parent: parent}
			place(k.Name, d+1)
		}
	}
	for _, m := range ring1 {
		place(m.Name, 2)
	}
	for i := range s.Posts {
		pp := &s.Posts[i]
		if pp.Agent == hdcSwarmYou || hdcSwarmNames(pp, hdcSwarmYou) {
			nodes[hdcSwarmYou] = &hdcSwarmNode{name: hdcSwarmYou, x: cx, y: r.Y + 30, r: 14, state: "you"}
			break
		}
	}
	return nodes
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
	ui.Box(c.Key("g")).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ui.Box(c.Key("canvas")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Draw(func(pt *ui.Painter, r ui.Rect) {
			hdcSwarmDrawGraph(pt, p, st, s, r)
		})
		ui.Row(c.Key("tools")).Absolute().Right(16.25).Top(13).Gap(6.5).Children(func() {
			label := i18n.T("herdr.swarm.replay", "Replay")
			if replaying {
				label = i18n.T("herdr.swarm.stopReplay", "Stop")
			}
			if hdcOutlineBtn(c.Key("replay"), p, hdciHistory, label).Clicked() {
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

func hdcSwarmDrawGraph(pt *ui.Painter, p *theme.Palette, st *hdcSwarmSt, s *hdcSwarmSnap, r ui.Rect) {
	now := pt.Now()
	nodes := hdcSwarmLayout(s, r)
	anim := false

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
		w := 1 + float32(math.Min(2.5, math.Log2(float64(e.Count))*.8))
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
	for i, k := range names {
		n := nodes[k]
		ring := hdcSwarmStateColor(p, n.state)
		fill, fg := bg2(p), p.Foreground
		switch {
		case n.name == hdcSwarmYou:
			fill, fg, ring = p.Primary, p.PrimaryForeground, p.Primary
		case n.name == hdcSwarmCoord:
			fill, fg = p.Foreground, p.Background
		case n.done:
			fill, fg = p.Muted, p.MutedForeground
		}
		if n.state == "working" {
			v := hdcSwarmPulse(now, float64(i)*.21)
			hdcSwarmCircle(pt, n.x, n.y, n.r+3+5*v, ring.Alpha(.16*(1-v)))
			anim = true
		}
		hdcSwarmCircle(pt, n.x, n.y, n.r+1.75, ring)
		hdcSwarmCircle(pt, n.x, n.y, n.r, fill)
		ini := hdcSwarmInitial(n.name)
		size := n.r * .82
		w, h := pt.MeasureText(0, ui.Span{Text: ini, Size: size, Weight: 600})
		pt.RichText(n.x-w/2, n.y-h/2, 0, ui.Span{Text: ini, Size: size, Weight: 600, Color: fg})
		label := n.name
		if n.name == hdcSwarmYou {
			label = i18n.T("herdr.swarm.you", "You")
		}
		lw, _ := pt.MeasureText(0, ui.Span{Text: label, Size: 11.5, Weight: 500})
		lc := p.Foreground.Alpha(.8)
		if n.state == "stopped" {
			lc = p.MutedForeground
		}
		pt.Fill(ui.Rect{X: n.x - lw/2 - 4, Y: n.y + n.r + 4, W: lw + 8, H: 17}, hdcSwarmPanelBg(p).Alpha(.92), 5)
		pt.RichText(n.x-lw/2, n.y+n.r+5, 0, ui.Span{Text: label, Size: 11.5, Weight: 500, Color: lc})
		if n.done && n.name != hdcSwarmCoord && n.name != hdcSwarmYou {
			// A tick on its shoulder.
			bx, by := n.x+n.r*.72, n.y-n.r*.72
			hdcSwarmCircle(pt, bx, by, 6.5, p.Foreground)
			pt.StrokePath(new(ui.Path).MoveTo(bx-2.6, by+.2).LineTo(bx-.6, by+2.2).LineTo(bx+2.8, by-1.8), 1.5, p.Background)
		}
	}
	if len(nodes) <= 1 {
		msg := i18n.T("herdr.swarm.noGraph", "Mentions between members show up here")
		w, _ := pt.MeasureText(0, ui.Span{Text: msg, Size: 13})
		pt.RichText(r.X+r.W/2-w/2, r.Y+r.H-40, 0, ui.Span{Text: msg, Size: 13, Color: p.MutedForeground})
	}
	if anim {
		pt.AnimationFrame()
	}
}
