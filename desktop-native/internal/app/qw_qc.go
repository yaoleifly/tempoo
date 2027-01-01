package app

// Quick Chat (src/pages/QuickChat.tsx + electron/main.ts
// createQuickChatWindow): a floating, always-on-top panel near the bottom
// of the screen with a full chat in it. It is a second *App bound to its
// own window and its own /ws/threads socket, so the message list, the
// ledger and the composer are exactly the main window's; the only
// differences are the chrome (qwQcView) and fromQuickChat on sends.
//
// The Hummingbird front-app chip and the AccessibilityRequestModal are
// hb_chip.go / hb_probe*.go.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// qwState is the secondary-windows-A state on App (qw_*.go).
type qwState struct {
	quick  bool // this App draws the Quick Chat window
	parent *App // the main App, on the Quick Chat App
	qc     *qwQc
	share  *qwShare // qw_share.go
	focus  bool     // focus + select the composer on the next frame (qw_a3.go)
}

// qwQc is the Quick Chat window, owned by the main App.
type qwQc struct {
	app       *App
	win       *mygo.Window
	click     bool // click-through ("ambient") mode
	appliedCT bool // quickChatClickThroughDefault applied once
	suppress  time.Time
	closes    int // fa5: close requests (tests read it)
}

func init() {
	palHooks["toggle-quick-chat"] = func(a *App) { a.qwQcToggle() }
}

// qwQuickChat reports whether a is the Quick Chat window's App
// (cmpPayload's fromQuickChat).
func (a *App) qwQuickChat() bool { return a.qw.quick }

// qwQcToggle is the global shortcut / tray / palette action: wake an
// ambient panel, hide a visible one, show a hidden one, or create it.
func (a *App) qwQcToggle() {
	if a.qw.quick {
		a = a.qw.parent
	}
	if a == nil {
		return
	}
	q := a.qw.qc
	if q == nil || q.win == nil || q.win.IsDestroyed() {
		a.qwQcCreate()
		return
	}
	if q.click && q.win.IsVisible() {
		q.setClick(false)
		q.win.Focus()
		return
	}
	if q.win.IsVisible() {
		q.win.Hide()
		return
	}
	a.hbCaptureThen(func() { q.win.Show(); q.win.Focus(); q.app.qwQcFocusSoon() }) // hb_chip.go; qw_a3.go
}

type qwQcSize struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

// qwQcStateFile keeps the size, as loadQuickChatWindowState does; the
// position is always recomputed (centered, 50px above the work area's
// bottom).
func qwQcStateFile() string {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "quick-chat-window-state.json")
}

func qwQcLoadSize() (int, int) {
	w, h := 600, 400
	if f := qwQcStateFile(); f != "" {
		if b, err := os.ReadFile(f); err == nil {
			var s qwQcSize
			if json.Unmarshal(b, &s) == nil && s.Width >= 300 && s.Height >= 200 {
				w, h = s.Width, s.Height
			}
		}
	}
	return w, h
}

func qwQcSaveSize(w, h int) {
	f := qwQcStateFile()
	if f == "" || w <= 0 || h <= 0 {
		return
	}
	b, _ := json.Marshal(qwQcSize{Width: w, Height: h})
	_ = os.WriteFile(f, b, 0o644)
}

func (a *App) qwQcCreate() {
	if a.client == nil {
		a.showToast(i18n.T("common.loading", "Loading…"))
		return
	}
	child := New()
	child.qw.quick = true
	child.qw.parent = a
	child.sidebarShown = false
	q := &qwQc{app: child}
	a.qw.qc = q
	hbQc.excluded = false // a new QuickChat starts with includeContext on
	child.qw.focus = true

	w, h := qwQcLoadSize()
	wa := mygo.Screen.PrimaryDisplay().WorkArea
	mac := runtime.GOOS == "darwin"
	opts := mygo.WindowOptions{
		Title:             "Quick Chat",
		Width:             w,
		Height:            h,
		X:                 wa.X + (wa.Width-w)/2,
		Y:                 wa.Y + wa.Height - h - 50,
		MinWidth:          360,
		MinHeight:         240,
		Frameless:         true,
		Panel:             true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		BackgroundColor:   "#1a1a2e", // backgroundColor off macOS
		Content:           ui.View(child.qwQcView),
	}
	if mac {
		// transparent: isMacQuickChat: the desktop shows through the
		// page's bg-background/80 layers (qwQcView).
		opts.CornerRadius = n1MacWindowRadius() // n1: c1aaeb42 (was 26)
		opts.Transparent = true
		opts.BackgroundColor = "#00000000"
	}
	win := mygo.NewWindow(opts)
	q.win = win
	child.Attach(win)
	win.OnClose(func(*mygo.CloseEvent) {
		qwQcSaveSize(win.Size())
	})
	win.OnClosed(func() {
		child.Close()
		if a.qw.qc == q {
			a.qw.qc = nil
		}
	})
	win.OnBlur(func() { child.qwQcBlur() })
	child.Connect(a.client.Base)
	// gb1_analytics.go: quick_chat_opened + $pageview
	a.gb1QcOpened(child)
	a.hbCaptureThen(func() { win.Show(); win.Focus() }) // hb_chip.go
}

// setClick is quick-chat-set-clickthrough: the panel stays visible but
// ignores the mouse, dimmed to opacity-60.
func (q *qwQc) setClick(v bool) {
	q.click = v
	if q.win == nil || q.win.IsDestroyed() {
		return
	}
	q.win.SetIgnoreMouseEvents(v)
	if v {
		q.win.SetOpacity(0.6)
	} else {
		q.win.SetOpacity(1)
	}
	q.win.Invalidate()
}

func (a *App) qwQcSelf() *qwQc {
	if a.qw.parent == nil {
		return nil
	}
	return a.qw.parent.qw.qc
}

// qwQcBlur hides the panel on blur when settings.general.quickChatHideOnBlur
// is on, unless a composer popover is open or an action just ran.
func (a *App) qwQcBlur() {
	a.update(func() {
		q := a.qwQcSelf()
		if q == nil || q.win == nil || q.win.IsDestroyed() {
			return
		}
		if on, _ := a.settingAt("general.quickChatHideOnBlur").(bool); !on {
			return
		}
		if time.Now().Before(q.suppress) || a.cmp.modelOpen || a.cmp.capsIn || a.cmp.effortIn || a.cmp.aspectIn {
			return
		}
		q.win.Hide()
	})
}

// qwQcClose is window.quickChatWindow.close(): the window is destroyed,
// so the next open starts a new chat.
func (a *App) qwQcClose() {
	if q := a.qwQcSelf(); q != nil {
		q.closes++ // fa5
	}
	if q := a.qwQcSelf(); q != nil && q.win != nil {
		q.suppress = time.Now().Add(600 * time.Millisecond)
		q.win.Close()
	}
}

// qwQcExpand is quick-chat-window-expand: hide the panel, bring the main
// window up and open the thread there with this chat's tools.
func (a *App) qwQcExpand() {
	q := a.qwQcSelf()
	main := a.qw.parent
	if q == nil || main == nil {
		return
	}
	q.suppress = time.Now().Add(600 * time.Millisecond)
	id := a.current
	tools := a.cmp.tools[id]
	mcp := a.cmp.mcp[id]
	q.win.Hide()
	main.update(func() {
		main.menusShowWindow()
		if main.win != nil && !main.win.IsDestroyed() {
			main.win.Show()
			main.win.Focus()
		}
		if id == "" {
			return
		}
		main.cmpInit()
		if tools != nil {
			t := *tools
			main.cmp.tools[id] = &t
		}
		if mcp != nil {
			main.cmp.mcp[id] = append([]string(nil), mcp...)
		}
		main.navigate(id)
	})
}

// qwQcNewChat clears the thread and the draft; the thread is created on
// the first send.
func (a *App) qwQcNewChat() {
	a.current = ""
	a.draft[""] = ""
	a.cmpInit()
	// handleNewChat: setSelectedTools([]) — no tools, not Auto; the MCP
	// servers and the model stay as they are.
	a.cmp.tools[""] = &cmpSel{}
}

func (a *App) qwQcKeys(c *ui.Context) {
	q := a.qwQcSelf()
	if q != nil && !q.appliedCT && a.settingsTree != nil {
		q.appliedCT = true
		if on, _ := a.settingAt("general.quickChatClickThroughDefault").(bool); on {
			q.setClick(true)
		}
	}
	if a.palKey(c, "newChatThread") { // app:newChatThread → handleNewChat
		a.qwQcNewChat()
	}
	a.w8QcKeys(c) // w8_shell.go: Cmd/Ctrl+Shift+Space closes
	if c.Shortcut(0, ui.KeyEscape) {
		switch {
		case a.cmp.modelOpen:
			a.cmp.modelOpen = false
		default:
			a.qwQcClose()
		}
	}
}

// qwQcRootRadius is the Quick Chat root container's corner radius: matches
// the native window's CornerRadius on macOS (n1MacWindowRadius), 0 elsewhere.
func qwQcRootRadius() float32 {
	if runtime.GOOS == "darwin" {
		return float32(n1MacWindowRadius())
	}
	return 0
}

// qwQcView is the Quick Chat window's root.
func (a *App) qwQcView(c *ui.Context) {
	p := canvasPalette(a.palette(c)) // the conversation pane's white, as in the main window
	a.uiSApply(c)
	c.CopyOnSelect(a.copiesOnSelect())
	a.qwQcKeys(c)
	q := a.qwQcSelf()
	click := q != nil && q.click
	radius := qwQcRootRadius()
	a.qwQcEnsureDefaults() // qw_qc_compact.go
	// The root's absolute bg-background/80 layer, under the header,
	// messages and input areas, each bg-background/80 again; the window
	// itself is transparent on macOS. (backdrop-filter: blur(18px) blurs
	// nothing behind a transparent Electron window either.)
	cgKoreanRoot(ui.Box(c).Fill().Background(p.Background.Alpha(0.8)).Radius(radius).Border(1, p.Border).Clip()).Children(func() {
		ui.Column(c).Fill().Background(p.Background.Alpha(0.8)).Children(func() {
			a.qwQcHeader(c, p, click)
			a.qwQcBody(c, p)
		})
		a.hbModal(c, p) // hb_chip.go
		a.toaster(c, p) // QuickChat has no ToolModelReminder
	})
}

func (a *App) qwQcHeader(c *ui.Context, p *theme.Palette, click bool) {
	ui.Row(c).Shrink(0).Height(35.75).Padding(0, 9.75, 0, 9.75).AlignItems(ui.Center).DragWindow().Children(func() {
		title := "Quick Chat"
		if click {
			title = "Quick Chat · ambient (press shortcut to wake)"
		}
		ui.Text(c, title).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.MutedForeground).Grow(1).MaxLines(1)
		ui.Row(c).Gap(3.25).AlignItems(ui.Center).Children(func() {
			g := ghostIcon{w: 22.75, radius: radiusXl, icon: iconSize, fg: p.Foreground}
			eye, eyeLabel := qwEye, "Enable click-through (window stays visible but ignores mouse)"
			if click {
				eye, eyeLabel = qwEyeOff, "Disable click-through (also: press the QuickChat shortcut)"
			}
			if g.build(c.Key("qc-eye"), p, eye, eyeLabel).Clicked() {
				if q := a.qwQcSelf(); q != nil {
					q.setClick(!q.click)
				}
			}
			if g.build(c.Key("qc-new"), p, qwPlus, i18n.T("quickChat.newChat", "New chat")).Clicked() {
				a.qwQcNewChat()
			}
			if g.build(c.Key("qc-expand"), p, qwExpand, i18n.T("quickChat.expandToMain", "Expand to main window")).Clicked() {
				a.qwQcExpand()
			}
			if g.build(c.Key("qc-close"), p, qwX, "Close (Esc)").Clicked() {
				a.qwQcClose()
			}
		})
	})
}

func (a *App) qwQcBody(c *ui.Context, p *theme.Palette) {
	if a.current == "" {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			if a.client == nil {
				ui.Spinner(c).FontSize(textBody)
				return
			}
			ui.Text(c, i18n.T("chat.quickEmpty", "Start a conversation...")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
		})
	} else {
		a.chatOrBotIM(c, p, a.state(a.current))
	}
	a.fa5QcErrorBanner(c, p) // fa5_qc.go
	ui.Column(c).Shrink(0).Padding(0, 6.5, 6.5, 6.5).Children(func() {
		if a.current != "" {
			ts := a.state(a.current)
			a.msgAboveComposer(c, p, ts)
		}
		a.hbChip(c, p) // hb_chip.go
		a.composer(c, p, false)
	})
}
