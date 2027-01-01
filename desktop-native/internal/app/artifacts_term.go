package app

// The dock's Terminal tab (src/components/artifacts/TerminalContainer.tsx
// and src/contexts/TerminalContext.tsx): the session tabs, Create
// Terminal, kill and restart, over /ws/terminal/:id. The emulator is
// artifacts_term_vt.go, its view artifacts_term_view.go.

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/i18n"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Session status, as TerminalContainer's.
const (
	artTermConnecting   = "connecting"
	artTermConnected    = "connected"
	artTermDisconnected = "disconnected"
)

// artTermSession is one terminal: its emulator and its socket. They live
// while the tab is hidden, as the TSX keeps every TerminalContainer
// mounted.
type artTermSession struct {
	id, name string
	project  bool // a Run action's terminal: the project's, seen from each of its threads (ux35_actions.go)
	vt       *vtTerm
	conn     *api.ArtTermConn
	status   string
	gen      int  // bumps on reconnect: callbacks of an old socket drop
	hadFocus bool // the focus as of the last frame (focusReport)

	// output the socket brought, not yet written (socket goroutine → UI)
	mu      sync.Mutex
	pending []byte
	queued  bool

	fitCols, fitRows       int // the grid the view fits
	sharedCols, sharedRows int // terminal_resize's grid (0 = none)
	sentCols, sentRows     int // the size last sent

	// view
	sel        artTermSel
	scrollAcc  float32
	blinkFrom  time.Time
	mouseBtn   int // the button a mouse report holds, -1 none
	rows       map[*vtLine]*artTermRow
	bitmaps    map[uint32]*ui.Bitmap // the images' (artTermSession.drawImages)
	frame      uint32
	cacheKey   string
	lastChange uint32
}

// artTermState is the tab's state (TerminalContext).
type artTermState struct {
	sessions   []*artTermSession
	active     string
	counter    int
	threadID   string // the thread the sessions were loaded for
	loadSeq    int
	loading    bool
	creating   bool
	wasVisible bool
	focusReq   bool
	copyReq    bool
	copyClear  bool // let go of the selection once copied (artTermClipKey)
	pasteReq   bool
	// gridFocused: a session's screen has the keyboard, as of the last
	// frame that built the tab (artTermCloseFocused).
	gridFocused bool
	metrics     artTermMetrics
	close       artTermCloseAsk // ux60_term_close.go
	// agentWant asks for the herdr agent's own terminal (hd_term.go) once
	// the sessions are loaded: a load starts by clearing active.
	agentWant bool
	// autoDone: this opening of the tab already made its terminal, or found
	// one; closing the last one then leaves the empty state until the tab
	// is opened again (artTermAutoCreate).
	autoDone bool

	// areaCols, areaRows is the grid the tab's area holds, there before any
	// session is, once areaKnown (0: it could not be measured), and sized
	// the terminals waiting for it (artTermSized). areaAsked: the frame
	// that lays the area out is drawn.
	areaCols, areaRows   int
	areaAsked, areaKnown bool
	sized                []func(cols, rows int)
}

func (st *artTermState) bind(a *App, s *artState) {
	if s.threadID != st.threadID {
		st.load(a, s)
	}
}

// leave drops the sessions' sockets: the server keeps the ptys, which the
// next thread's load restores (persistTerminals).
func (st *artTermState) leave(a *App, s *artState) {
	st.closeAll()
	st.threadID = ""
	st.loadSeq++
	st.loading = false
}

func (st *artTermState) fileChanged(a *App, s *artState, path, event string) {}

func (st *artTermState) closeAll() {
	for _, ss := range st.sessions {
		ss.gen++
		if ss.conn != nil {
			ss.conn.Close()
			ss.conn = nil
		}
	}
	st.sessions, st.active, st.counter = nil, "", 0
}

func (st *artTermState) find(id string) *artTermSession {
	for _, ss := range st.sessions {
		if ss.id == id {
			return ss
		}
	}
	return nil
}

func (st *artTermState) activeSession() *artTermSession {
	if ss := st.find(st.active); ss != nil {
		return ss
	}
	return nil
}

// load is the context's thread effect: it lists the thread's sessions
// when persistTerminals is on (the default) and connects each.
func (st *artTermState) load(a *App, s *artState) {
	st.closeAll()
	st.threadID = s.threadID
	st.loadSeq++
	st.loading = false
	st.autoDone = false
	c := s.cl(a)
	if c == nil || s.threadID == "" {
		return
	}
	persist := a.artTermSettingBool("persistTerminals", true)
	seq, th, ws := st.loadSeq, s.threadID, s.wsID
	st.loading = true
	go func() {
		var rows []api.ArtTerminalSession
		var err error
		if persist {
			rows, err = c.ArtTerminalSessions(a.ctx, "", th)
		}
		// The project's Run terminals (no thread of their own) follow
		// every thread of the project (ux35_actions.go).
		var proj []api.ArtTerminalSession
		if ws != "" && err == nil {
			all, perr := c.ArtTerminalSessions(a.ctx, ws, "")
			if perr == nil {
				for _, r := range all {
					if (r.ThreadID == nil || *r.ThreadID == "") && r.Name != "" {
						proj = append(proj, r)
					}
				}
			}
		}
		a.update(func() {
			if st.loadSeq != seq {
				return
			}
			st.loading = false
			if err != nil {
				return
			}
			if s.hd {
				rows = artHdOwnRows(rows, ws) // hd_art.go
			}
			for i, r := range rows {
				name := r.Name
				if name == "" {
					name = "Terminal " + itoa(i+1)
				}
				if st.find(r.ID) == nil {
					st.add(a, r.ID, name)
				}
			}
			for _, r := range proj {
				if st.find(r.ID) == nil {
					st.add(a, r.ID, r.Name).project = true
				}
			}
			if len(st.sessions) > 0 && st.activeSession() == nil && st.active != artTermAgentID {
				st.active = st.sessions[0].id
			}
			st.counter = max(st.counter, len(rows))
			if len(rows) > 0 {
				a.artHdTermUsed(s) // hd_art.go
			}
		})
	}()
}

// artTermAutoCreate opens a terminal when the tab is opened with none: a
// thread's first visit to Terminal starts with a shell instead of the
// empty state and its Create Terminal button (Discord: Lifesign). Once
// per opening, after the thread's sessions are listed. A herdr chat is
// left as it was: its agent's own terminal is the tab's first session, and
// that pane may be found only after the list.
func (a *App) artTermAutoCreate(s *artState, hasAgent bool) {
	st := &s.term
	if st.autoDone || st.loading || st.creating || st.threadID != s.threadID || s.threadID == "" {
		return
	}
	if s.hd || hasAgent || len(st.sessions) > 0 || s.wsID == "" || !a.artReady() {
		st.autoDone = hasAgent || len(st.sessions) > 0
		return
	}
	if !st.areaKnown {
		return // the frame that lays the area out comes first
	}
	st.autoDone = true
	a.artTermCreate(s)
}

// artTermSizedWait is how long a terminal waits for the tab to be laid out.
const artTermSizedWait = time.Second

// artTermSized runs create with the grid its terminal will be drawn at: a
// shell started at another size prints its prompt there and is then resized
// under it, and on Windows the console and the screen part ways over where
// that prompt is (postmortem 670). At once while the tab is on screen, else
// when it has been laid out; with 0, 0 when it never is.
func (a *App) artTermSized(st *artTermState, create func(cols, rows int)) {
	if st.wasVisible && st.areaKnown {
		create(st.areaCols, st.areaRows)
		return
	}
	st.sized = append(st.sized, create)
	go func() {
		time.Sleep(artTermSizedWait)
		a.update(st.runSized)
	}()
}

func (st *artTermState) runSized() {
	waiting := st.sized
	st.sized = nil
	for _, create := range waiting {
		create(st.areaCols, st.areaRows)
	}
}

// artTermArea measures the tab's area, laid out last frame, for the
// terminals still to be made.
func (a *App) artTermArea(c *ui.Context, st *artTermState, b ui.Rect) {
	if b.W > 2*artTermInset && b.H > 2*artTermInset {
		st.areaCols, st.areaRows = artTermFit(b.W-2*artTermInset, b.H-2*artTermInset, a.artTermMetrics(st))
	} else if !st.areaAsked {
		st.areaAsked = true
		c.Invalidate()
		return
	}
	st.areaKnown = true
	st.runSized()
}

// add appends a session and connects it.
func (st *artTermState) add(a *App, id, name string) *artTermSession {
	ss := &artTermSession{id: id, name: name, mouseBtn: -1}
	st.sessions = append(st.sessions, ss)
	a.artTermConnect(ss)
	return ss
}

// create is createTerminal: "Terminal N", made active.
func (a *App) artTermCreate(s *artState) {
	st := &s.term
	c := s.cl(a)
	if c == nil || s.wsID == "" || st.creating {
		return
	}
	st.counter++
	name := "Terminal " + itoa(st.counter)
	st.creating = true
	ws, th, seq, cwd := s.wsID, s.threadID, st.loadSeq, s.hdCwd // hdCwd: a herdr chat's folder (hd_art.go)
	cols, rows := st.areaCols, st.areaRows
	go func() {
		id, err := c.ArtTerminalCreateAt(a.ctx, ws, th, name, cwd, cols, rows)
		a.update(func() {
			st.creating = false
			if err != nil {
				a.showError(err.Error())
				return
			}
			if st.loadSeq != seq {
				return
			}
			if st.find(id) == nil {
				st.add(a, id, name)
			}
			st.active = id
			st.focusReq = true
			a.artHdTermUsed(s) // hd_art.go
		})
	}()
}

// artTermKill closes a session and kills its pty; the last remaining one
// becomes active.
func (a *App) artTermKill(s *artState, id string) {
	st := &s.term
	ss := st.find(id)
	if ss == nil {
		return
	}
	ss.gen++
	if ss.conn != nil {
		ss.conn.Close()
		ss.conn = nil
	}
	out := st.sessions[:0]
	for _, o := range st.sessions {
		if o != ss {
			out = append(out, o)
		}
	}
	st.sessions = out
	if st.active == id {
		st.active = ""
		if n := len(st.sessions); n > 0 {
			st.active = st.sessions[n-1].id
			st.focusReq = true
		}
	}
	if c := a.artCl(); c != nil {
		go func() { _ = c.ArtTerminalKill(a.ctx, id) }()
	}
}

// artTermRestart is the Restart button: clear, close and reconnect; the
// server replays the session's scrollback.
func (a *App) artTermRestart(ss *artTermSession) {
	ss.gen++
	if ss.conn != nil {
		ss.conn.Close()
		ss.conn = nil
	}
	ss.vt = nil
	ss.sel = artTermSel{}
	a.artTermConnect(ss)
}

// artTermConnect opens the session's socket.
func (a *App) artTermConnect(ss *artTermSession) {
	c := a.artCl()
	if c == nil {
		return
	}
	if ss.vt == nil {
		cols, rows := ss.fitCols, ss.fitRows
		if cols < 2 || rows < 1 {
			cols, rows = 80, 24
		}
		ss.vt = newVT(cols, rows)
	}
	ss.gen++
	gen := ss.gen
	ss.status = artTermConnecting
	ss.sentCols, ss.sentRows = 0, 0
	ss.mu.Lock()
	ss.pending, ss.queued = nil, false
	ss.mu.Unlock()
	ss.conn = c.ArtTerminalDial(a.ctx, ss.id,
		func() {
			a.update(func() {
				if ss.gen == gen {
					ss.status = artTermConnected
				}
			})
		},
		func(m api.ArtTermMsg) {
			switch {
			case m.Type == "terminal_output" && m.Cols == 0:
				ss.mu.Lock()
				ss.pending = append(ss.pending, m.Data...)
				q := ss.queued
				ss.queued = true
				ss.mu.Unlock()
				if !q {
					a.update(func() {
						if ss.gen == gen {
							a.artTermFlush(ss)
						}
					})
				}
			default:
				a.update(func() {
					if ss.gen == gen {
						a.artTermFlush(ss)
						ss.take(m)
					}
				})
			}
		},
		func(err error) {
			a.update(func() {
				if ss.gen == gen {
					ss.status = artTermDisconnected
				}
			})
		})
}

// artTermFlush writes what the socket brought and sends the terminal's
// answers (DA, DSR) back, as xterm's onData does.
func (a *App) artTermFlush(ss *artTermSession) {
	ss.mu.Lock()
	b := ss.pending
	ss.pending, ss.queued = nil, false
	ss.mu.Unlock()
	if len(b) == 0 || ss.vt == nil {
		return
	}
	ss.write(b)
}

// take handles a frame that has to wait for the output before it.
func (ss *artTermSession) take(m api.ArtTermMsg) {
	switch m.Type {
	case "terminal_output": // history, at the grid it was written at
		if ss.vt != nil && m.Cols >= 2 && m.Rows >= 1 {
			ss.vt.Resize(m.Cols, m.Rows)
			ss.write([]byte(m.Data))
		}
	case "terminal_exit":
		ss.status = artTermDisconnected
		ss.vt.Write([]byte("\r\n\x1b[90m" + i18n.T("artifactsUi.terminalExited", "Terminal process exited.") + "\x1b[0m\r\n"))
	case "terminal_killed":
		ss.status = artTermDisconnected
	case "terminal_resize":
		if m.Pty != "" && ss.vt != nil {
			ss.vt.conpty = m.Pty == "conpty"
		}
		if m.Cols >= 2 && m.Rows >= 1 {
			ss.sharedCols, ss.sharedRows = m.Cols, m.Rows
			ss.applySize()
		}
	}
}

// write puts output on the emulator and sends its answers back.
func (ss *artTermSession) write(b []byte) {
	ss.vt.Write(b)
	if len(ss.vt.reply) > 0 {
		if ss.conn != nil {
			_ = ss.conn.Input(string(ss.vt.reply))
		}
		ss.vt.reply = ss.vt.reply[:0]
	}
}

// applySize resizes the emulator to its fit, or the shared grid where that
// is smaller (fitInstance).
func (ss *artTermSession) applySize() {
	if ss.vt == nil {
		return
	}
	cols, rows := ss.fitCols, ss.fitRows
	if cols < 2 || rows < 1 {
		cols, rows = ss.sharedCols, ss.sharedRows
	} else if ss.sharedCols >= 2 && ss.sharedRows >= 1 {
		cols, rows = min(cols, ss.sharedCols), min(rows, ss.sharedRows)
	}
	if cols >= 2 && rows >= 1 {
		ss.vt.Resize(cols, rows)
	}
}

// artTermEvent takes the thread socket's terminal_created / terminal_closed
// (TerminalContext's listeners). events.go's handleEvent calls it.
func (a *App) artTermEvent(ev api.Event) {
	var d struct {
		ThreadID  string `json:"threadId"`
		SessionID string `json:"sessionId"`
		Name      string `json:"name"`
	}
	if json.Unmarshal(ev.Data, &d) != nil || d.SessionID == "" {
		return
	}
	s := a.artS()
	st := &s.term
	if d.ThreadID == "" || d.ThreadID != a.artOwner() {
		return
	}
	switch ev.Type {
	case "terminal_created":
		if st.threadID != d.ThreadID {
			return
		}
		if st.find(d.SessionID) == nil {
			name := d.Name
			if name == "" {
				st.counter++
				name = "Terminal " + itoa(st.counter)
			}
			st.add(a, d.SessionID, name)
		}
		st.active = d.SessionID
		st.focusReq = true
		a.artSetTab(artTabTerminal)
		a.artSetOpen(true)
	case "terminal_closed":
		if ss := st.find(d.SessionID); ss != nil {
			ss.gen++
			if ss.conn != nil {
				ss.conn.Close()
				ss.conn = nil
			}
			out := st.sessions[:0]
			for _, o := range st.sessions {
				if o != ss {
					out = append(out, o)
				}
			}
			st.sessions = out
			if st.active == d.SessionID {
				st.active = ""
				if n := len(st.sessions); n > 0 {
					st.active = st.sessions[n-1].id
				}
			}
		}
	}
}

// artTermSetting is settings.terminal.<key>.
func (a *App) artTermSetting(key string) any {
	m, _ := a.settingsTree["terminal"].(map[string]any)
	if m == nil {
		return nil
	}
	return m[key]
}

func (a *App) artTermSettingBool(key string, def bool) bool {
	if v, ok := a.artTermSetting(key).(bool); ok {
		return v
	}
	return def
}

// ---- the tab ----

func (a *App) artTerminalTab(c *ui.Context, p *theme.Palette, s *artState, visible bool) {
	st := &s.term
	if s.threadID != "" && st.threadID != s.threadID {
		st.load(a, s)
	}
	if visible && !st.wasVisible {
		st.focusReq = true // the visibility effect: fit, then focus
		st.autoDone = false
		st.areaCols, st.areaRows, st.areaAsked, st.areaKnown = 0, 0, false, false
		if ss := st.activeSession(); ss != nil {
			ss.sentCols, ss.sentRows = 0, 0
		}
	}
	st.wasVisible = visible
	if !visible {
		return
	}
	agent, agentName := a.artHdAgentTerm(s) // hd_term.go: a herdr chat's agent
	a.artHdAgentPick(s, agent)
	onAgent := agent != nil && st.active == artTermAgentID
	ss := st.activeSession()
	if ss == nil && !onAgent && len(st.sessions) > 0 {
		st.active = st.sessions[0].id
		ss = st.sessions[0]
	}
	ui.Column(c.Key("art-term")).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Children(func() {
		a.artTermToolbar(c, p, s, ss, agent, agentName)
		a.artTermCloseDialog(c, p, s) // ux60_term_close.go
		area := ui.Column(c.Key("art-term-area"))
		a.artTermArea(c, st, area.LayoutBounds())
		a.artTermAutoCreate(s, agent != nil)
		area.Grow(1).FillWidth().MinWidth(0).MinHeight(0).Background(p.Background).Clip().Children(func() {
			if onAgent {
				a.artHdAgentScreen(c, p, s, agent)
				return
			}
			if ss == nil {
				a.artTermEmpty(c, p, s)
				return
			}
			ui.Column(c.Key("art-term-inset")).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Padding(artTermInset).Children(func() {
				a.artTermGrid(c.Key("grid-"+ss.id), p, s, ss)
			})
		})
	})
}

// artTermInset is the terminal's padding inside the tab's area.
const artTermInset = 3.25

// artTermTextNudge moves the toolbar's labels down half a DIP: Chromium
// puts their baseline a device pixel lower than the centered layout does.
const artTermTextNudge = 0.5

// artTermToolbar is the session strip: tabs, +, status and Restart.
func (a *App) artTermToolbar(c *ui.Context, p *theme.Palette, s *artState, active *artTermSession, agent *hdtPane, agentName string) {
	st := &s.term
	st.gridFocused = false // the grid, built after this, says so again
	// h-9 is 29.25; Chromium snaps its bottom edge down to the device pixel
	// and the native layout rounds it up, so 29 lands the border where it does.
	ui.Row(c.Key("art-term-bar")).FillWidth().Height(29).Shrink(0).Padding(0, 4).Gap(2).AlignItems(ui.Center).
		Background(p.Muted.Alpha(0.3)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		tabsArea := ui.Row(c).Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Center).Gap(2)
		tabCount := len(st.sessions)
		if agent != nil {
			tabCount++
		}
		stripW := max(0, tabsArea.LayoutBounds().W-26)
		tabsArea.Children(func() {
			var kill string
			ui.ScrollHorizontal(c.Key("tt-scroll")).Scrollbars(false).Shrink(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(2).Children(func() {
					if agent != nil {
						a.artHdAgentTab(c.Key("tt-agent"), p, s, agent, agentName) // hd_term.go
					}
					if !a.artReady() {
						return // a herdr chat's agent alone (hd_term.go)
					}
					for _, ss := range st.sessions {
						if a.artTermTabButton(c.Key("tt-"+ss.id), p, ss, ss == active, stripW, tabCount) {
							kill = ss.id
						}
					}
				})
			})
			if kill != "" {
				a.artTermAskClose(s, kill) // ux60_term_close.go
			}
			if a.artReady() {
				label := i18n.T("artifactsUi.newTerminal", "New Terminal")
				if artTermGhostBtn(c.Key("tt-plus"), p, artTIPlus, label, kbLabel(artTermNewKey())) {
					a.artTermCreate(s)
				}
			}
		})
		if active == nil {
			return
		}
		ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(3.25).Children(func() {
			dot, label := ui.RGB(0xef, 0x44, 0x44), i18n.T("artifactsUi.disconnected", "Disconnected")
			switch active.status {
			case artTermConnected:
				dot, label = ui.RGB(0x22, 0xc5, 0x5e), i18n.T("artifactsUi.connected", "Connected")
			case artTermConnecting:
				label = i18n.T("artifactsUi.connecting", "Connecting…")
				dot = ui.RGB(0xea, 0xb3, 0x08) // yellow-500
			}
			ui.Box(c).Size(4.875, 4.875).Radius(4.875).Background(dot).Shrink(0)
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).SingleLine().Margin(artTermTextNudge, 0, 0, 0)
			if artTermGhostBtn(c.Key("tt-restart"), p, artTIRefreshCw, i18n.T("artifactsUi.restart", "Restart")) {
				a.artTermRestart(active)
				st.focusReq = true
			}
		})
	})
}

// artTermTabButton is one session tab; it reports a click on its X.
func (a *App) artTermTabButton(c *ui.Context, p *theme.Palette, ss *artTermSession, active bool, stripW float32, tabCount int) bool {
	st := &a.artS().term
	b := ui.ButtonBase(c).Height(20.5).Shrink(0).Gap(3.5).AlignItems(ui.Center).
		Radius(999).Label(artTermName(ss.name))
	hover := b.Hovered()
	showX := active || hover
	capW, _ := adaptiveTabCap(stripW, tabCount, 48, 140, 2, showX)
	capW = b.AnimateWith("tw", capW, 150*time.Millisecond, twEaseOut)
	b.MaxWidth(capW)
	if showX {
		b.Padding(0, 4, 0, 8)
	} else {
		b.Padding(0, 8, 0, 8)
	}
	fg := p.MutedForeground
	switch {
	case active:
		b.Background(p.Background)
		fg = p.Foreground
	case hover:
		b.Background(rowHover(p))
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	if b.Clicked() {
		st.active = ss.id
		st.focusReq = true
	}
	killed := b.MiddleClicked()
	b.Children(func() {
		if ss.project {
			ui.Icon(c, piPlay).Size(8, 8).TextColor(fg).Shrink(0)
		}
		ui.Text(c, artTermName(ss.name)).FontSize(textXs).LineHeight(lhXs).TextColor(fg).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).
			Margin(artTermTextNudge, 0, 0, 0)
		if showX {
			x := ui.ButtonBase(c.Key("x")).Size(13, 13).Shrink(0).Radius(999).Justify(ui.Center).AlignItems(ui.Center).
				Label(i18n.T("artifactsUi.closeTerminal", "Close terminal"))
			if x.Hovered() {
				x.Background(p.Muted)
			}
			if x.Clicked() {
				killed = true
			}
			x.Children(func() { ui.Icon(c, artTIX).Size(9.5, 9.5).TextColor(fg.Alpha(0.75)) })
		}
	})
	return killed
}

// artTermGhostBtn is a size="icon" h-7 w-7 ghost button with a 9.75 icon.
// keys, its shortcut, follow the label in the tooltip.
func artTermGhostBtn(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, keys ...string) bool {
	b := ui.ButtonBase(c).Size(22.75, 22.75).Shrink(0).Radius(radiusXl).Justify(ui.Center).AlignItems(ui.Center).
		Label(label).Tooltip(strings.Join(append([]string{label}, keys...), "  "))
	if b.Hovered() {
		b.Background(hoverFill(p))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() { ui.Icon(c, icon).Size(9.75, 9.75).TextColor(p.Foreground) })
	return b.Clicked()
}

// artTermEmpty is "No active terminal" with its Create Terminal button.
func (a *App) artTermEmpty(c *ui.Context, p *theme.Palette, s *artState) {
	ui.Column(c.Key("art-term-empty")).Grow(1).FillWidth().Background(p.Background.Alpha(0.8)).
		AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Text(c, i18n.T("artifactsUi.noActiveTerminal", "No active terminal")).FontSize(textSm).LineHeight(lhSm).
			TextColor(p.MutedForeground).Margin(0, 0, 6.5, 0)
		label := i18n.T("artifactsUi.createTerminal", "Create Terminal")
		if mgBtn(c.Key("art-term-create"), p, btnOpt{V: btnOutline, Sm: true, Icon: artTIPlus, Label: label, Disabled: s.term.creating}).Clicked() {
			a.artTermCreate(s)
		}
	})
}
