package server

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/capturehost"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/linuxscreen"
	"github.com/yetone/alma/server-go/internal/screenlive"
)

// G202m: a Linux computer's screen on Go (openLinuxScreen in
// screen-linux.ts). The server takes the user's graphical session when it
// has none, then reaches the screen the way the desktop allows: a wlroots
// compositor itself, the portal on GNOME/KDE Wayland, and on X11 the native
// app's grabs (through the routes it registers) or its own.

// linuxRoutes is what the Linux screen uses of capturehost.Service.
type linuxRoutes interface {
	HasHost() bool
	Session() map[string]string
	ScreenGrab(ctx context.Context, a capturehost.ScreenShotArgs) (*capturehost.ScreenFrame, error)
}

// linuxReach is everything outside the server the Linux screen touches;
// tests fake each.
type linuxReach struct {
	Getenv   func(string) string
	Setenv   func(k, v string)
	Unsetenv func(string)
	// Run runs grim, wtype, xdotool, loginctl and the compositors' tools.
	Run   linuxscreen.Runner
	Probe func() linuxscreen.SessionProbe
	// Pointer connects the wlroots virtual pointer.
	Pointer func(getenv func(string) string) (linuxscreen.PointerDevice, error)
	// Keyboard connects the wlroots virtual keyboard; nil leaves the keys
	// to wtype.
	Keyboard func(getenv func(string) string) (linuxscreen.KeyboardDevice, error)

	Portal func(ctx context.Context, o linuxscreen.PortalOptions) (*linuxscreen.PortalScreen, error)
	X11    func() (linuxscreen.XSource, error)
	// Sleep paces the wait for the native app's capture host.
	Sleep    func(time.Duration)
	Now      func() time.Time
	UserName func() string
	Home     string
	DirExist func(string) bool
	Logf     func(format string, args ...any)
}

func hostLinuxReach() linuxReach {
	home, _ := os.UserHomeDir()
	return linuxReach{
		Getenv:   os.Getenv,
		Setenv:   func(k, v string) { os.Setenv(k, v) },
		Unsetenv: func(k string) { os.Unsetenv(k) },
		Run:      linuxscreen.ExecRunner,
		Probe:    linuxscreen.HostSessionProbe,
		Pointer: func(getenv func(string) string) (linuxscreen.PointerDevice, error) {
			p, err := (&linuxscreen.Wayland{}).ConnectPointer(linuxscreen.SocketPath(getenv))
			if err != nil {
				return nil, err
			}
			return p, nil
		},
		Keyboard: func(getenv func(string) string) (linuxscreen.KeyboardDevice, error) {
			k, err := (&linuxscreen.Wayland{}).ConnectKeyboard(linuxscreen.SocketPath(getenv))
			if err != nil {
				return nil, err
			}
			return k, nil
		},
		Portal: linuxscreen.OpenPortalScreen,
		X11: func() (linuxscreen.XSource, error) {
			g, err := linuxscreen.OpenX11Grabber(linuxscreen.X11Options{})
			if err != nil {
				return nil, err
			}
			return g, nil
		},
		Sleep:    time.Sleep,
		Now:      time.Now,
		UserName: linuxscreen.SessionUser,
		Home:     home,
		DirExist: func(p string) bool {
			info, err := os.Stat(p)
			return err == nil && info.IsDir()
		},
		Logf: log.Printf,
	}
}

// linuxScreen is one server's Linux screen: the session it adopted and
// the lock it watches outlive each phone.
type linuxScreen struct {
	routes linuxRoutes
	// displays are the native app's (NativePower), locked its lock-screen
	// events.
	displays func() []any
	locked   func() bool
	// dataDir holds the portal's restore token and logs/screen-sharing.log.
	dataDir, version string
	reach            linuxReach

	once     sync.Once
	tools    *linuxscreen.Tools
	adopter  *linuxscreen.SessionAdopter
	isLocked func() bool
}

func (l *linuxScreen) init() {
	l.once.Do(func() {
		r := l.reach
		l.tools = &linuxscreen.Tools{Getenv: r.Getenv, Run: r.Run}
		l.adopter = &linuxscreen.SessionAdopter{Getenv: r.Getenv, Setenv: r.Setenv, Unsetenv: r.Unsetenv, Logf: r.Logf}
		// loginctl's LockedHint at most once a second (cachedCheck).
		l.isLocked = linuxscreen.CachedCheck(func() (bool, error) { return l.sessionLocked(), nil }, time.Second, r.Now)
	})
}

func (l *linuxScreen) sessionLocked() bool {
	events := l.locked
	if events == nil {
		events = func() bool { return false }
	}
	return l.tools.SessionLocked(events)
}

// system is the desktop's displays as the native app reported them (the
// ids capture and input use), else the shim's one 1920x1080 display.
func (l *linuxScreen) system() ([]linuxscreen.SystemDisplay, int64) {
	var list []any
	if l.displays != nil {
		list = l.displays()
	}
	return linuxSystemDisplays(list)
}

func linuxSystemDisplays(list []any) ([]linuxscreen.SystemDisplay, int64) {
	out := make([]linuxscreen.SystemDisplay, 0, len(list))
	for _, e := range list {
		o, _ := jsonx.AsObject(e)
		if o == nil {
			out = nil
			break
		}
		id, ok := o.Val("id").(float64)
		b, _ := jsonx.AsObject(o.Val("bounds"))
		if !ok || b == nil {
			out = nil
			break
		}
		var r [4]float64
		whole := true
		for i, k := range []string{"x", "y", "width", "height"} {
			v, isNum := b.Val(k).(float64)
			whole = whole && isNum
			r[i] = v
		}
		if !whole {
			out = nil
			break
		}
		d := linuxscreen.SystemDisplay{ID: int64(id), Bounds: linuxscreen.Rect{X: r[0], Y: r[1], Width: r[2], Height: r[3]}, Scale: 1}
		d.Label, _ = o.Val("label").(string)
		if f, ok := o.Val("scaleFactor").(float64); ok && f > 0 {
			d.Scale = f
		}
		d.Primary = o.Val("primary") == true
		out = append(out, d)
	}
	if len(out) == 0 {
		return []linuxscreen.SystemDisplay{{Bounds: linuxscreen.Rect{Width: 1920, Height: 1080}, Scale: 1, Primary: true}}, 0
	}
	for _, d := range out {
		if d.Primary {
			return out, d.ID
		}
	}
	return out, out[0].ID
}

// place is the display asked for, else the primary: where xdotool aims.
func (l *linuxScreen) place(displayID *int64) linuxscreen.Place {
	all, primary := l.system()
	pick := all[0]
	for _, d := range all {
		if d.ID == primary {
			pick = d
		}
	}
	if displayID != nil {
		for _, d := range all {
			if d.ID == *displayID {
				pick = d
				break
			}
		}
	}
	b := pick.Bounds
	return linuxscreen.Place{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height, Scale: pick.Scale}
}

func (l *linuxScreen) xdotool(args []string) error {
	_, err := l.tools.Run("xdotool", args, 5*time.Second)
	return err
}

// open is openLinuxScreen.
func (l *linuxScreen) open(ctx context.Context) (*screenlive.OwnScreen, string) {
	l.init()
	r := l.reach
	return linuxscreen.OpenLinuxScreen(linuxscreen.LinuxScreenOptions{
		Getenv:  r.Getenv,
		Setenv:  r.Setenv,
		Adopter: l.adopter,
		Native:  l.routes.Session,
		Probe:   r.Probe(),
		HasHost: l.routes.HasHost,
		WaitHost: func(d time.Duration) bool {
			for end := r.Now().Add(d); r.Now().Before(end); {
				if l.routes.HasHost() {
					return true
				}
				r.Sleep(100 * time.Millisecond)
			}
			return l.routes.HasHost()
		},
		Pointer: func() (linuxscreen.PointerDevice, error) { return r.Pointer(r.Getenv) },
		Wayland: func(p linuxscreen.PointerDevice) *screenlive.OwnScreen {
			var keyboard func() (linuxscreen.KeyboardDevice, error)
			if r.Keyboard != nil {
				keyboard = func() (linuxscreen.KeyboardDevice, error) { return r.Keyboard(r.Getenv) }
			}
			return linuxscreen.WaylandScreen(linuxscreen.WaylandScreenOptions{
				Pointer:  p,
				Connect:  func() (linuxscreen.PointerDevice, error) { return r.Pointer(r.Getenv) },
				Keyboard: keyboard,
				System:   l.system,
				Tools:    l.tools,
				IsLocked: l.isLocked,
				Now:      r.Now,
				Sleep:    r.Sleep,
				Logf:     r.Logf,
			})
		},
		Portal: func() (*screenlive.OwnScreen, error) {
			p, err := r.Portal(ctx, linuxscreen.PortalOptions{
				OnAsking:  screenlive.AskingFrom(ctx),
				Monitors:  func() []linuxscreen.SystemDisplay { all, _ := l.system(); return all },
				TokenFile: filepath.Join(l.dataDir, "screen-portal-token"),
				LogDir:    filepath.Join(l.dataDir, "logs"),
				Version:   l.version,
				Getenv:    r.Getenv,
				Home:      r.Home,
			})
			if err != nil {
				return nil, err
			}
			return linuxscreen.PortalOwn(p, l.isLocked, r.Now), nil
		},
		X11: func() (*screenlive.OwnScreen, *linuxscreen.X11Problem) {
			return linuxscreen.OpenX11Screen(linuxscreen.X11ScreenOptions{
				Shown:    r.Getenv("DISPLAY"),
				Open:     r.X11,
				IsLocked: l.isLocked,
				Xdotool:  l.xdotool,
				Now:      r.Now,
				Logf:     r.Logf,
			})
		},
		Hosted:   l.hosted,
		UserName: r.UserName,
		Logf:     r.Logf,
	})
}

// hosted is the native app's sidecar on X11: the app grabs the display,
// drawing the pointer only when asked, and xdotool plays the input.
func (l *linuxScreen) hosted() *screenlive.OwnScreen {
	in := &linuxscreen.XdotoolInput{Run: l.xdotool, Place: l.place}
	return &screenlive.OwnScreen{
		Shot: func(ctx context.Context, a screenlive.OwnShot) (*screenlive.Frame, error) {
			f, err := l.routes.ScreenGrab(ctx, capturehost.ScreenShotArgs{DisplayID: a.DisplayID, MaxWidth: a.MaxWidth, Quality: a.Quality, Cursor: a.Cursor})
			if err != nil {
				return nil, ownScreenErr(err)
			}
			return &screenlive.Frame{Data: f.Data, Width: f.Width, Height: f.Height}, nil
		},
		Input: func(_ context.Context, a *jsonx.Object) error { return in.Input(a) },
		Displays: func(context.Context) ([]screenlive.ScreenDisplay, error) {
			all, primary := l.system()
			return l.tools.Displays(all, primary), nil
		},
		Close:        func() {},
		HonorsCursor: true,
	}
}

// relock: locked again as the phone leaves, unless it is already.
func (l *linuxScreen) relock(context.Context) error {
	l.init()
	if l.sessionLocked() {
		return nil
	}
	return l.tools.LockSession()
}

// nativeCaptureOff: ALMA_NO_LINUX_NATIVE_CAPTURE=1 keeps a Linux screen
// on the screenshot pump instead of the native app's capture as video
// (displaySource).
func nativeCaptureOff(goos string, getenv func(string) string) bool {
	return goos == "linux" && getenv("ALMA_NO_LINUX_NATIVE_CAPTURE") == "1"
}

// desktop reports the Linux desktop/compositor hint for mobile shortcuts.
func (l *linuxScreen) desktop() string {
	l.init()
	getenv := l.reach.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	return linuxscreen.DetectDesktop(func(k string) string {
		if k == "HOME" && l.reach.Home != "" {
			if v := getenv(k); v != "" {
				return v
			}
			return l.reach.Home
		}
		return getenv(k)
	}, l.reach.DirExist)
}

// screenLiveLinux makes the session's grabs this computer's own.
func (s *Server) screenLiveLinux(d *screenlive.Deps, c linuxRoutes, reach linuxReach) {
	l := &linuxScreen{routes: c, dataDir: s.cfg.DataDir, reach: reach}
	if s.NativePower != nil {
		l.displays, l.locked = s.NativePower.Displays, s.NativePower.Locked
	}
	l.version = s.nodeGetenv("ALMA_VERSION")
	if l.version == "" {
		l.version = bundleVersion(s.nodeScript)
	}
	d.OwnGrabs = "linux"
	d.Platform = "linux"
	d.Desktop = l.desktop
	d.HelperAvailable = func() bool { return false }
	d.OpenOwn = l.open
	d.OwnRelock = l.relock
}
