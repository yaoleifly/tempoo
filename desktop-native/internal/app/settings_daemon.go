package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/daemon"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/sidecar"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Headless Background Daemon setting (Settings → General → System):
// manages the OS service (launchd LaunchAgent on macOS, systemd --user unit on
// Linux) and performs live, zero-restart handoff between the app-owned sidecar
// and the persistent background daemon on port 23001.

type daemonAppState struct {
	mu      sync.Mutex
	sidecar *atomic.Pointer[sidecar.Server]

	loaded        bool
	refreshing    bool
	lastCheck     time.Time
	info          daemon.Info
	available     bool
	unavailReason error
	busy          bool
	errMsg        string
}

type daemonSnapshot struct {
	sidecar       *atomic.Pointer[sidecar.Server]
	loaded        bool
	info          daemon.Info
	available     bool
	unavailReason error
	busy          bool
	errMsg        string
}

func (st *daemonAppState) snapshot() daemonSnapshot {
	st.mu.Lock()
	defer st.mu.Unlock()
	return daemonSnapshot{
		sidecar:       st.sidecar,
		loaded:        st.loaded,
		info:          st.info,
		available:     st.available,
		unavailReason: st.unavailReason,
		busy:          st.busy,
		errMsg:        st.errMsg,
	}
}

var daemonAppStates sync.Map // *App -> *daemonAppState

func (a *App) daemonState() *daemonAppState {
	v, _ := daemonAppStates.LoadOrStore(a, &daemonAppState{})
	return v.(*daemonAppState)
}

// SetSidecarHolder binds main.go's atomic sidecar pointer to App so toggling
// background daemon mode performs a live handoff and updates Quit ownership.
func (a *App) SetSidecarHolder(p *atomic.Pointer[sidecar.Server]) {
	st := a.daemonState()
	st.mu.Lock()
	st.sidecar = p
	st.mu.Unlock()
}

type daemonController struct {
	supported            func() bool
	managerName          func() string
	status               func() daemon.Info
	checkAvailable       func() error
	buildSpec            func(port int, appVersion, keychainService string) (daemon.Spec, error)
	writeConfig          func(spec daemon.Spec) (string, error)
	install              func(spec daemon.Spec) error
	uninstall            func() error
	waitPortFree         func(port int, d time.Duration) bool
	waitDaemonHealthy    func(ctx context.Context, base, wantVersion string) (sidecar.HealthInfo, bool)
	startOwned           func(ctx context.Context, port int, onSpawn func(*sidecar.Server)) (*sidecar.Server, error)
	ensureSafeStorageKey func() []string
	appVersion           func() string
	keychainService      func() string
	handoffTimeout       time.Duration
}

var daemonOps = daemonController{
	supported:   daemon.Supported,
	managerName: daemon.ManagerName,
	status: func() daemon.Info {
		if !mygo.App.IsReady() {
			return daemon.Info{Supported: daemon.Supported(), Platform: daemon.ManagerName()}
		}
		return daemon.Status()
	},
	checkAvailable: sidecar.CheckDaemonAvailable,
	buildSpec:      sidecar.BuildDaemonSpec,
	writeConfig:    daemon.WriteConfig,
	install:        daemon.Install,
	uninstall:      daemon.Uninstall,
	waitPortFree:   sidecar.WaitPortFree,
	waitDaemonHealthy: func(ctx context.Context, base, wantVersion string) (sidecar.HealthInfo, bool) {
		return sidecar.WaitDaemonHealthy(ctx, base, wantVersion)
	},
	startOwned: func(ctx context.Context, port int, onSpawn func(*sidecar.Server)) (*sidecar.Server, error) {
		return sidecar.StartWith(ctx, sidecar.Options{
			Port:            port,
			Attach:          true,
			Output:          Fa6LogOutput(),
			Env:             SafeStorageEnv(),
			AppVersion:      gb1AppVersion(),
			KeychainService: sidecar.DetectKeychainService(),
			OnSpawn:         onSpawn,
		})
	},
	ensureSafeStorageKey: SafeStorageEnv,
	appVersion:           gb1AppVersion,
	keychainService:      sidecar.DetectKeychainService,
	handoffTimeout:       35 * time.Second,
}

// daemonRowShown reports whether the Background Daemon setting should be drawn
// on General Settings (and indexed by settings search).
func (a *App) daemonRowShown() bool {
	return !webBuild && !a.rcRemote() && daemonOps.supported()
}

func (a *App) daemonRefresh(force bool) {
	st := a.daemonState()
	st.mu.Lock()
	if st.refreshing || st.busy {
		st.mu.Unlock()
		return
	}
	if !force && st.loaded && time.Since(st.lastCheck) < 5*time.Second {
		st.mu.Unlock()
		return
	}
	st.refreshing = true
	st.lastCheck = time.Now()
	st.mu.Unlock()

	ops := daemonOps
	go func() {
		info := ops.status()
		availErr := ops.checkAvailable()
		a.update(func() {
			st.mu.Lock()
			st.refreshing = false
			st.loaded = true
			st.info = info
			st.available = availErr == nil
			st.unavailReason = availErr
			st.mu.Unlock()
		})
	}()
}

// settingsDaemonRow draws the Background Daemon toggle and live status badge
// inside Settings → General → System.
func (a *App) settingsDaemonRow(c *ui.Context, p *theme.Palette) {
	if !a.daemonRowShown() {
		return
	}
	a.daemonRefresh(false)
	snap := a.daemonState().snapshot()
	T := i18n.T

	mgr := snap.info.Platform
	if mgr == "" {
		mgr = daemonOps.managerName()
	}
	on := snap.info.Installed
	attachedDaemon := snap.sidecar != nil && snap.sidecar.Load() != nil && snap.sidecar.Load().Daemon
	running := snap.info.Running || (on && attachedDaemon)

	title := T("settings.daemon.title", "Background daemon")
	desc := T("settings.daemon.desc",
		"Keep alma-server running in the background ({{manager}}) after quitting Alma so chat channels, scheduled tasks, and mobile access stay active.",
		"manager", mgr)
	canToggle := !snap.busy && snap.loaded && (on || snap.available)
	if !on && snap.loaded && !snap.available {
		switch {
		case errors.Is(snap.unavailReason, sidecar.ErrDaemonAppImage):
			desc = T("settings.daemon.appImageUnavailable",
				"Not available when running from a temporary AppImage. Install the .deb or .rpm package to use background daemon mode.")
		default:
			desc = T("settings.daemon.devUnavailable",
				"Requires a packaged Alma app build to register a background service.")
		}
	}

	var badge func()
	switch {
	case snap.busy:
		badge = func() {
			pill := ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Padding(sgChipPadY, sgChipPadX).Radius(9.5)
			pill.Background(p.Muted).Children(func() {
				g5Spinner(c, 9.75, p.MutedForeground)
				ui.Text(c, T("settings.daemon.switching", "Switching…")).FontSize(11).LineHeight(15.7143 / 11).TextColor(p.MutedForeground)
			})
		}
	case on && running:
		badge = func() {
			pill := ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Padding(sgChipPadY, sgChipPadX).Radius(9.5)
			fg := g5Green600
			if p.Dark {
				fg = g5Green400
			}
			pill.Background(g5Green500.Alpha(0.15)).Children(func() {
				ui.Icon(c, siCheck).Size(9.75, 9.75).TextColor(fg)
				ui.Text(c, T("settings.daemon.running", "Running via {{manager}}", "manager", mgr)).
					FontSize(11).LineHeight(15.7143 / 11).TextColor(fg)
			})
		}
	case on && !running:
		badge = func() {
			pill := ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Padding(sgChipPadY, sgChipPadX).Radius(9.5)
			pill.Background(p.Muted).Children(func() {
				ui.Text(c, T("settings.daemon.stopped", "Stopped")).FontSize(11).LineHeight(15.7143 / 11).TextColor(p.MutedForeground)
			})
		}
	case !on && snap.loaded && !snap.available:
		badge = func() {
			pill := ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Padding(sgChipPadY, sgChipPadX).Radius(9.5)
			pill.Background(p.Muted).Children(func() {
				ui.Text(c, T("settings.daemon.unavailable", "Unavailable")).FontSize(11).LineHeight(15.7143 / 11).TextColor(p.MutedForeground)
			})
		}
	}

	a2Mark(c, p, "settings-general-daemon", sRowOf(c.Key("daemon"), p, sRowSpec{
		title: title,
		desc:  desc,
		alert: snap.errMsg,
		badge: badge,
		control: func() {
			box := ui.Box(c)
			if !canToggle {
				box.Opacity(0.5)
			}
			box.Children(func() {
				if sSwitch(c, p, title, on) && canToggle {
					a.daemonSetEnabled(!on)
				}
			})
		},
	}))
}

// daemonSetEnabled toggles the OS background daemon ON or OFF with a live
// handoff on the active port so the open desktop window keeps working
// uninterrupted and Quit respects the new ownership immediately.
func (a *App) daemonSetEnabled(enable bool) {
	st := a.daemonState()
	st.mu.Lock()
	if st.busy {
		st.mu.Unlock()
		return
	}
	st.busy = true
	st.errMsg = ""
	holder := st.sidecar
	st.mu.Unlock()

	port := sidecar.Port()
	prevBase := ""
	if a.client != nil {
		prevBase = a.client.Base
	}
	if holder != nil {
		if cur := holder.Load(); cur != nil && cur.Port > 0 {
			port = cur.Port
			if prevBase == "" {
				prevBase = cur.BaseURL
			}
		}
	}
	ops := daemonOps

	go func() {
		var err error
		if enable {
			err = a.daemonEnableHandoff(ops, holder, port, prevBase)
		} else {
			err = a.daemonDisableHandoff(ops, holder, port, prevBase)
		}
		info := ops.status()
		availErr := ops.checkAvailable()
		a.update(func() {
			st.mu.Lock()
			st.busy = false
			st.loaded = true
			st.lastCheck = time.Now()
			st.info = info
			st.available = availErr == nil
			st.unavailReason = availErr
			if err != nil {
				st.errMsg = d6ErrText(err)
			} else {
				st.errMsg = ""
			}
			st.mu.Unlock()
		})
	}()
}

func (a *App) daemonEnableHandoff(ops daemonController, holder *atomic.Pointer[sidecar.Server], port int, prevBase string) error {
	// Ensure the safe-storage key exists in the OS credential store before the
	// standalone daemon boots and looks it up.
	_ = ops.ensureSafeStorageKey()

	appVer := ops.appVersion()
	spec, err := ops.buildSpec(port, appVer, ops.keychainService())
	if err != nil {
		return err
	}
	// Validate and write the service config before stopping the running sidecar.
	if _, err := ops.writeConfig(spec); err != nil {
		return err
	}

	var hadOwned bool
	if holder != nil {
		if cur := holder.Load(); cur != nil && cur.Owned {
			hadOwned = true
			log.Printf("daemon: stopping app-owned sidecar on port %d for live handoff", port)
			cur.Stop()
			ops.waitPortFree(port, 4*time.Second)
		}
	}

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	installErr := ops.install(spec)
	healthy := false
	if installErr == nil {
		timeout := ops.handoffTimeout
		if timeout <= 0 {
			timeout = 35 * time.Second
		}
		wctx, cancel := context.WithTimeout(context.Background(), timeout)
		_, healthy = ops.waitDaemonHealthy(wctx, base, "")
		cancel()
		if !healthy {
			installErr = fmt.Errorf("background daemon did not respond on port %d within %v", port, timeout)
		}
	}

	if installErr != nil {
		log.Printf("daemon: enable failed (%v); rolling back", installErr)
		_ = ops.uninstall()
		ops.waitPortFree(port, 3*time.Second)
		if hadOwned {
			if restored, rerr := ops.startOwned(context.Background(), port, func(s *sidecar.Server) {
				if holder != nil {
					holder.Store(s)
				}
			}); rerr == nil && restored != nil {
				if holder != nil {
					holder.Store(restored)
				}
				a.daemonReattach(prevBase, restored.BaseURL)
			} else if rerr != nil {
				log.Printf("daemon: rollback restart failed: %v", rerr)
			}
		}
		return installErr
	}

	if holder != nil {
		holder.Store(&sidecar.Server{BaseURL: base, Port: port, Owned: false, Daemon: true})
	}
	log.Printf("daemon: live handoff complete; attached to background daemon on %s", base)
	a.daemonReattach(prevBase, base)
	return nil
}

func (a *App) daemonDisableHandoff(ops daemonController, holder *atomic.Pointer[sidecar.Server], port int, prevBase string) error {
	if err := ops.uninstall(); err != nil {
		return err
	}
	// If the desktop app already owns a live sidecar (e.g., daemon plist was
	// installed on disk but stopped), uninstalling the config is all we need.
	if holder != nil {
		if cur := holder.Load(); cur != nil && cur.Owned {
			log.Printf("daemon: uninstalled stopped background service; keeping existing app-owned sidecar on %s", cur.BaseURL)
			return nil
		}
	}
	ops.waitPortFree(port, 5*time.Second)
	s, err := ops.startOwned(context.Background(), port, func(s *sidecar.Server) {
		if holder != nil {
			holder.Store(s)
		}
	})
	if err != nil {
		return fmt.Errorf("background daemon stopped, but restarting local server failed: %w", err)
	}
	if holder != nil {
		holder.Store(s)
	}
	log.Printf("daemon: disabled; switched back to app-owned sidecar on %s", s.BaseURL)
	a.daemonReattach(prevBase, s.BaseURL)
	return nil
}

func (a *App) daemonReattach(prevBase, newBase string) {
	if newBase == "" {
		return
	}
	if prevBase != newBase || a.client == nil {
		a.Connect(newBase)
		return
	}
	a.update(func() {
		if a.socket != nil {
			a.socket.Kick()
			a.syncSocketsKick()
			if c := a.client; c != nil && !webBuild && !a.nwExtra() {
				a.k2UpdateHostStart(c)
				a.fa6CaptureHostStart(c)
			}
		}
	})
}
