package app

import (
	_ "embed"
	"log"
	"runtime"
	"time"

	"github.com/egoist/mygo"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The tray (menu bar) icon: createTray in electron/main.ts.

var (
	//go:embed menus_assets/almaTrayTemplate@2x.png
	menusTrayTemplate []byte
	//go:embed menus_assets/almaTrayTemplateDark@2x.png
	menusTrayTemplateDark []byte
	//go:embed menus_assets/almaTray@2x.png
	menusTrayColor []byte
	//go:embed menus_assets/alma.png
	menusIconAlma []byte
	//go:embed menus_assets/alma-alt1.png
	menusIconAlt1 []byte
)

const (
	trayIconStyleOriginal   = "original"
	trayIconStyleMonochrome = "monochrome"
)

// menusTrayIcon chooses the tray PNG and whether the OS tints it as a
// template. macOS always uses the template; Linux always uses the two-tone
// portrait; Windows defaults to the two-tone portrait (almaTray@2x.png,
// readable on both dark and light taskbars without inverting the face into a
// white silhouette, Discord: Smb) and switches to the monochrome template when
// general.trayIconStyle is "monochrome".
//
// A template's ink is white on a dark bar, so the drawing for a light one
// would show there as a negative: a black face in white hair (X: @hyou_yhb).
// dark, mygo's Tray.Dark, picks the one drawn for it (scripts/tray_glyph.py).
func menusTrayIcon(goos, style string, dark bool) ([]byte, bool) {
	if goos == "darwin" || goos == "windows" && style == trayIconStyleMonochrome {
		if dark {
			return menusTrayTemplateDark, true
		}
		return menusTrayTemplate, true
	}
	return menusTrayColor, false
}

func normalizeTrayIconStyle(style string) string {
	if style == trayIconStyleMonochrome {
		return trayIconStyleMonochrome
	}
	return trayIconStyleOriginal
}

func (a *App) menusTrayStyle() string {
	v, _ := a.settingAt("general.trayIconStyle").(string)
	return normalizeTrayIconStyle(v)
}

// menusTray shows (createTray) or removes (destroyTray) the icon.
func (a *App) menusTray(show bool) {
	s := &a.menus.sys
	if !show {
		if s.tray != nil {
			s.tray.Destroy()
			s.tray = nil
			s.trayStyle, s.trayDark = "", false
		}
		return
	}
	if s.tray != nil || !a.menusLive() {
		return
	}
	style := a.menusTrayStyle()
	icon, template := menusTrayIcon(runtime.GOOS, style, false)
	t, err := mygo.NewTray(mygo.TrayOptions{ID: "tempoo", Icon: icon, IconIsTemplate: template, ToolTip: "Tempoo"})
	if err != nil {
		log.Printf("[Tray] %v", err)
		return
	}
	s.tray, s.trayMenu, s.trayStyle, s.trayDark = t, "", style, false
	// macOS says how dark the bar is a moment after the icon is in it, and
	// again as the system's appearance or the wallpaper turns.
	t.OnAppearanceChange(func() {
		a.update(func() {
			if s.tray == t {
				a.menusApplyTrayIcon(s.trayStyle)
			}
		})
	})
	a.menusApplyTrayIcon(style)
	// The double click (and Linux's activation) shows the window.
	t.OnClick(func() { a.update(a.menusShowWindow) })
	a.menusTrayMenu()
}

// menusApplyTrayIcon updates the live tray icon when general.trayIconStyle
// or the bar's appearance changes.
func (a *App) menusApplyTrayIcon(style string) {
	s := &a.menus.sys
	if s.tray == nil || !a.menusLive() {
		return
	}
	style = normalizeTrayIconStyle(style)
	dark := s.tray.Dark()
	if style == s.trayStyle && dark == s.trayDark {
		return
	}
	icon, template := menusTrayIcon(runtime.GOOS, style, dark)
	if err := s.tray.SetIcon(icon, template); err != nil {
		log.Printf("[Tray] SetIcon: %v", err)
		return
	}
	s.trayStyle, s.trayDark = style, dark
}

// menusTrayMenu rebuilds the menu when the recorder's state changed, so
// the labels ("Start recording" / "Stop recording") stay accurate.
func (a *App) menusTrayMenu() {
	s := &a.menus.sys
	if s.tray == nil {
		return
	}
	key := "idle"
	if s.recOn {
		key = "rec"
	}
	if s.recStore {
		key += "+store"
	}
	// The language is part of the key: a switch in Settings rebuilds the
	// menu in the new language.
	key += "+" + i18n.Catalog()
	if key == s.trayMenu {
		return
	}
	s.trayMenu = key
	rec := i18n.T("tray.activityRecorder", "Activity Recorder")
	toggle := i18n.T("tray.startRecording", "Start recording")
	tip := "Tempoo"
	if s.recOn {
		recording := i18n.T("tray.recording", "recording")
		rec += " • " + recording
		toggle = i18n.T("tray.stopRecording", "Stop recording")
		tip = "Tempoo • " + recording
	}
	s.tray.SetToolTip(tip)
	s.tray.SetMenu(mygo.NewMenu(a.menusTrayItems(rec, toggle)))
}

// menusTrayItems is the tray's menu, in the current language.
func (a *App) menusTrayItems(rec, toggle string) []*mygo.MenuItem {
	s := &a.menus.sys
	click := func(fn func()) func(*mygo.MenuItem, *mygo.Window) {
		return func(*mygo.MenuItem, *mygo.Window) { a.update(fn) }
	}
	return []*mygo.MenuItem{
		{Label: i18n.T("tray.showApp", "Show Alma"), Click: click(a.menusShowWindow)},
		{Label: i18n.T("tray.quickChat", "Quick Chat"), Click: click(a.qwQcShow)}, // qw_a3.go
		mygo.Separator(),
		{Label: rec, Submenu: []*mygo.MenuItem{
			{Label: toggle, Click: click(a.menusToggleRecording)},
			{Label: i18n.T("tray.showDigest", "Show recent activity digest"), Disabled: !s.recStore, Click: click(a.menusDigest)},
			{Label: i18n.T("tray.recorderSettings", "Open recorder settings…"), Click: click(func() { a.showSettings("", "") })},
		}},
		mygo.Separator(),
		{Label: i18n.T("tray.settings", "Settings"), Click: click(func() { a.showSettings("", "") })},
		mygo.Separator(),
		{Label: i18n.T("tray.quit", "Quit Alma"), Click: func(*mygo.MenuItem, *mygo.Window) {
			a.menus.sys.quitting = true // isIntentionalQuit
			lcNoteQuit("tray-menu", nil)
			mygo.App.Quit()
		}},
	}
}

// menusTrayTicker is the 10s label refresh: the recorder's state from
// the backend.
func (a *App) menusTrayTicker() {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		a.menusPollRecorder()
		select {
		case <-a.ctx.Done():
			return
		case <-t.C:
		}
	}
}

// menusPollRecorder runs off the UI thread.
func (a *App) menusPollRecorder() {
	got := make(chan *api.Client, 1)
	a.onUI(func() { got <- a.client })
	var cl *api.Client
	select {
	case cl = <-got:
	case <-a.ctx.Done():
		return
	}
	if cl == nil {
		return
	}
	on := false
	if st, err := cl.ActivityRecorderStatus(a.ctx); err == nil {
		on = st.Running
	}
	store := false
	if _, err := cl.PalActivityDigest(a.ctx, 5, 1); err == nil {
		store = true
	}
	a.onUI(func() {
		s := &a.menus.sys
		if s.recOn == on && s.recStore == store {
			return
		}
		s.recOn, s.recStore = on, store
		a.menusTrayMenu()
		a.redrawAll()
	})
}

// menusToggleRecording starts or stops the recorder.
func (a *App) menusToggleRecording() {
	cl, on := a.client, a.menus.sys.recOn
	if cl == nil {
		return
	}
	go func() {
		var err error
		if on {
			err = cl.ActivityRecorderStop(a.ctx)
		} else {
			err = cl.ActivityRecorderStart(a.ctx)
		}
		if err != nil {
			log.Printf("[Tray] toggle recording failed: %v", err)
		}
		a.menusPollRecorder()
	}()
}

// menusDigest shows the last hour's digest in a message box.
func (a *App) menusDigest() {
	cl := a.client
	if cl == nil {
		return
	}
	go func() {
		msg, err := cl.PalActivityDigest(a.ctx, 60, 6)
		if err != nil {
			log.Printf("[Tray] digest failed: %v", err)
			return
		}
		if msg == "" {
			msg = "No recent activity recorded yet."
		}
		_, _ = mygo.Dialog.Message(mygo.MessageOptions{
			Type: mygo.MessageInfo, Title: i18n.T("tray.digestTitle", "Activity Digest"), Message: i18n.T("tray.digestMessage", "Recent activity"), Detail: msg,
			Buttons: []string{"OK"},
		})
	}()
}
