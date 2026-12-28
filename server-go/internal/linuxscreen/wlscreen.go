package linuxscreen

import (
	"context"
	"encoding/base64"
	"errors"
	"log"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/screenlive"
)

// wlscreen.go is waylandScreen (electron/screen-linux.ts): a wlroots
// desktop (Sway, Hyprland, niri) where the server reaches the compositor
// itself, with grim for the pictures and the virtual pointer, the virtual
// keyboard and wtype for the input.

// PointerDevice is what the screen uses of a VirtualPointer.
type PointerDevice interface {
	Move(x, y, width, height float64)
	Button(code uint32, pressed bool)
	Scroll(dx, dy float64)
	Close()
	Closed() bool
}

// KeyboardDevice is what the screen uses of a VirtualKeyboard.
type KeyboardDevice interface {
	Press(code, mods uint32) error
	Close()
	Closed() bool
}

// WaylandScreenOptions is what WaylandScreen takes; tests fake all of it.
type WaylandScreenOptions struct {
	// Pointer is the pointer already connected; Connect connects again
	// after the compositor hung up.
	Pointer PointerDevice
	Connect func() (PointerDevice, error)
	// Keyboard connects the virtual keyboard keys go through; nil, or an
	// error from it, leaves them to wtype.
	Keyboard func() (KeyboardDevice, error)
	// System is the desktop's displays (the ids capture and input use)
	// and the primary one's id.
	System func() ([]SystemDisplay, int64)
	// Tools reaches the compositor and runs grim and wtype.
	Tools *Tools
	// IsLocked reports whether the session is behind a lock screen (optional;
	// cached by the caller). While locked, Shot fails with code "locked" so
	// mobile opens the password/auto-unlock card instead of streaming the lock
	// screen (Discord: Alex).
	IsLocked func() bool
	Now      func() time.Time
	Sleep    func(time.Duration)
	Logf     func(format string, args ...any)
}

// outputsFresh is how long the compositor's outputs are taken as known.
const outputsFresh = 2 * time.Second

// WaylandScreen is this wlroots session's screen and input.
func WaylandScreen(o WaylandScreenOptions) *screenlive.OwnScreen {
	now, sleep, logf, t := o.Now, o.Sleep, o.Logf, o.Tools
	if now == nil {
		now = time.Now
	}
	if sleep == nil {
		sleep = time.Sleep
	}
	if logf == nil {
		logf = log.Printf
	}
	var mu sync.Mutex
	pointer := o.Pointer
	var cached []CompositorOutput
	var cachedAt time.Time
	readOutputs := func(force bool) []CompositorOutput {
		at := now()
		mu.Lock()
		if !force && cached != nil && at.Sub(cachedAt) < outputsFresh {
			c := cached
			mu.Unlock()
			return c
		}
		mu.Unlock()
		next := t.Outputs()
		if next != nil {
			mu.Lock()
			cached, cachedAt = next, at
			mu.Unlock()
		}
		return next
	}
	ensure := func() (PointerDevice, error) {
		mu.Lock()
		defer mu.Unlock()
		if pointer == nil || pointer.Closed() {
			p, err := o.Connect()
			if err != nil {
				return nil, err
			}
			pointer = p
		}
		return pointer, nil
	}
	var keyboard KeyboardDevice
	noKeyboard := o.Keyboard == nil
	keys := func() KeyboardDevice {
		mu.Lock()
		defer mu.Unlock()
		if noKeyboard || keyboard != nil && !keyboard.Closed() {
			return keyboard
		}
		k, err := o.Keyboard()
		if err != nil {
			keyboard = nil
			noKeyboard = errors.Is(err, ErrNoVirtualKeyboard)
			logf("[screen-live] keys go through wtype: %v", err)
			return nil
		}
		keyboard = k
		return k
	}
	// display is the one asked for, else the primary.
	display := func(displayID *int64) ([]SystemDisplay, SystemDisplay, error) {
		all, primary := o.System()
		var found *SystemDisplay
		for i := range all {
			if displayID != nil && all[i].ID == *displayID {
				found = &all[i]
				break
			}
		}
		if found == nil {
			for i := range all {
				if all[i].ID == primary {
					found = &all[i]
					break
				}
			}
		}
		if found == nil && len(all) > 0 {
			found = &all[0]
		}
		if found == nil {
			return nil, SystemDisplay{}, errors.New("No screen to capture")
		}
		return all, *found, nil
	}
	// The virtual pointer's absolute motion spans the whole output layout.
	layout := func(all []SystemDisplay) Rect {
		if len(all) == 0 {
			return Rect{Width: 1, Height: 1}
		}
		x0, y0 := math.Inf(1), math.Inf(1)
		x1, y1 := math.Inf(-1), math.Inf(-1)
		for _, d := range all {
			b := d.Bounds
			x0, y0 = math.Min(x0, b.X), math.Min(y0, b.Y)
			x1, y1 = math.Max(x1, b.X+b.Width), math.Max(y1, b.Y+b.Height)
		}
		return Rect{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}
	}
	moveTo := func(a *jsonx.Object) (PointerDevice, error) {
		p, err := ensure()
		if err != nil {
			return nil, err
		}
		var id *int64
		if v, ok := a.Val("display_id").(float64); ok {
			n := int64(v)
			id = &n
		}
		all, d, err := display(id)
		if err != nil {
			return nil, err
		}
		l := layout(all)
		fx, fy := jsonx.ToNumber(a.Val("x")), jsonx.ToNumber(a.Val("y"))
		p.Move(d.Bounds.X-l.X+fx*d.Bounds.Width, d.Bounds.Y-l.Y+fy*d.Bounds.Height, l.Width, l.Height)
		return p, nil
	}
	waker := &DisplayWaker{Deps: WakerDeps{
		Outputs: func() []CompositorOutput { return readOutputs(true) },
		Wake:    t.WakeOutputs,
		// A one-pixel jiggle that ends where the cursor was: activity to
		// the idle daemon, nothing on screen.
		Nudge: func() error {
			cx, cy, ok := t.CursorPosition()
			if !ok {
				return nil
			}
			p, err := ensure()
			if err != nil {
				return err
			}
			all, _ := o.System()
			l := layout(all)
			x, y := cx-l.X, cy-l.Y
			if x > 0 {
				p.Move(x-1, y, l.Width, l.Height)
			} else {
				p.Move(x+1, y, l.Width, l.Height)
			}
			p.Move(x, y, l.Width, l.Height)
			return nil
		},
		Wait: sleep,
		Now:  now,
		Logf: logf,
	}}
	// A frame normally takes well under a second; a hung screencopy shouldn't hold the stream for long.
	grim := func(args []string) ([]byte, error) { return t.run("grim", args, GrimTimeout) }
	wtype := func(args ...string) error {
		_, err := t.run("wtype", args, 5*time.Second)
		return err
	}
	// press goes over the virtual keyboard, with the codes a real one has;
	// wtype has the keys and the desktops it can't do.
	press := func(combo string) error {
		if code, mods, ok := EvdevKey(combo); ok {
			if k := keys(); k != nil && k.Press(code, mods) == nil {
				return nil
			}
		}
		args := WtypeKey(combo)
		if args == nil {
			return errors.New("Unknown key: " + combo)
		}
		return wtype(args...)
	}

	return &screenlive.OwnScreen{
		Shot: func(_ context.Context, a screenlive.OwnShot) (*screenlive.Frame, error) {
			if o.IsLocked != nil && o.IsLocked() {
				return nil, &screenlive.CodedError{Code: "locked", Message: LockedMessage}
			}
			all, d, err := display(a.DisplayID)
			if err != nil {
				return nil, err
			}
			b := d.Bounds
			native := d.Scale
			if native == 0 {
				native = 1
			}
			name := ""
			if outputs := readOutputs(false); outputs != nil {
				if m, ok := MatchOutputs(placedOf(all), outputs)[d.ID]; ok {
					if m.Width > 0 && m.Height > 0 {
						b = Rect{X: m.X, Y: m.Y, Width: m.Width, Height: m.Height}
					}
					if m.Scale > 0 {
						native = m.Scale
					}
					name = m.Name
				}
			}
			if t.env("ALMA_NO_LINUX_SHARP_CAPTURE") == "1" {
				name = ""
			}
			args, scale := GrimArgs(GrimShot{Bounds: b, NativeScale: native, MaxWidth: a.MaxWidth, Quality: a.Quality, OutputName: name})
			if _, err := waker.Ensure(b, false); err != nil {
				return nil, err
			}
			jpeg, err := grim(args)
			if err != nil {
				// The monitors may have gone to sleep since the last check: wake them and try once more.
				woke, werr := waker.Ensure(b, true)
				if werr != nil {
					return nil, werr
				}
				if !woke {
					return nil, err
				}
				if jpeg, err = grim(args); err != nil {
					return nil, err
				}
			}
			w, h, ok := JpegSize(jpeg)
			if !ok {
				w, h = int(jsRound(b.Width*scale)), int(jsRound(b.Height*scale))
			}
			return &screenlive.Frame{Data: base64.StdEncoding.EncodeToString(jpeg), Width: float64(w), Height: float64(h)}, nil
		},
		Displays: func(context.Context) ([]screenlive.ScreenDisplay, error) {
			all, primary := o.System()
			return t.Displays(all, primary), nil
		},
		Workspaces: func(_ context.Context, displayID *int64) ([]*jsonx.Object, error) {
			all, _ := o.System()
			list := t.Workspaces(placedOf(all), displayID)
			if list == nil {
				return nil, nil
			}
			out := make([]*jsonx.Object, len(list))
			for i, w := range list {
				out[i] = w.JSON()
			}
			return out, nil
		},
		SwitchWorkspace: func(_ context.Context, id string) error { return t.SwitchWorkspace(id) },
		Input: func(_ context.Context, a *jsonx.Object) error {
			switch a.Val("kind") {
			case "pointer":
				p, err := moveTo(a)
				if err != nil {
					return err
				}
				// Paced like a hand (screen-click.ts), as the portal's input is.
				action, _ := a.Val("action").(string)
				button, _ := a.Val("button").(string)
				return PlayPointer(action, ButtonCode(button), PointerSink{
					Move:   func() error { return nil },
					Button: p.Button,
					Wait:   sleep,
				})
			case "scroll":
				p, err := moveTo(a)
				if err != nil {
					return err
				}
				// Natural direction in, wheel direction out: positive dy shows what is above.
				p.Scroll(-jsonx.ToNumber(a.Val("dx")), -jsonx.ToNumber(a.Val("dy")))
				return nil
			case "key":
				key, _ := a.Val("key").(string)
				return press(key)
			case "text":
				// wtype types characters; line breaks go as Return presses.
				text, _ := a.Val("text").(string)
				text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
				for i, line := range strings.Split(text, "\n") {
					if i > 0 {
						if err := press("return"); err != nil {
							return err
						}
					}
					if line != "" {
						if err := wtype("--", line); err != nil {
							return err
						}
					}
				}
			}
			return nil
		},
		Close: func() {
			mu.Lock()
			p := pointer
			pointer = nil
			k := keyboard
			keyboard = nil
			mu.Unlock()
			if p != nil {
				p.Close()
			}
			if k != nil {
				k.Close()
			}
		},
		// grim leaves the pointer out of every shot (it draws it only with
		// -c): in mouse mode the phone draws its own, or there was none.
		HonorsCursor: true,
	}
}

// placedOf: the displays where they sit, to match to the compositor's outputs.
func placedOf(all []SystemDisplay) []Placed {
	placed := make([]Placed, len(all))
	for i, s := range all {
		placed[i] = Placed{ID: s.ID, X: s.Bounds.X, Y: s.Bounds.Y}
	}
	return placed
}
