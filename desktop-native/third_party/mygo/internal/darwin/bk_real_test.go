//go:build darwin && bkreal

package darwin

// Real AppKit test of Backspace: with a plain keyboard layout, AppKit's own
// key bindings pass each Backspace on to the content, once, with whatever
// modifiers it is pressed. Nothing here is a stand-in for the input method.
//
//	go test -tags bkreal -count=1 -run RealBackspace -v ./internal/darwin

import (
	"os"
	"runtime"
	"testing"

	"github.com/egoist/mygo/internal/platform"
)

func init() { runtime.LockOSThread() }

var bkMain = make(chan func())

func TestMain(m *testing.M) {
	load()
	loadSurface()
	registerClasses()
	send(class("NSApplication"), "sharedApplication")
	done := make(chan int, 1)
	go func() { done <- m.Run() }()
	for {
		select {
		case code := <-done:
			os.Exit(code)
		case fn := <-bkMain:
			fn()
		}
	}
}

func TestRealBackspace(t *testing.T) {
	const shift, ctrl, option = 1 << 17, 1 << 18, 1 << 19
	for _, c := range []struct {
		name  string
		flags uint
		mods  platform.Modifiers
	}{
		{"Backspace", 0, 0},
		{"Shift", shift, platform.ModShift},
		{"Option", option, platform.ModAlt},
		{"Option Shift", option | shift, platform.ModAlt | platform.ModShift},
		{"Ctrl", ctrl, platform.ModCtrl},
		{"Ctrl Shift", ctrl | shift, platform.ModCtrl | platform.ModShift},
		{"Ctrl Option", ctrl | option, platform.ModCtrl | platform.ModAlt},
	} {
		t.Run(c.name, func(t *testing.T) {
			done := make(chan struct{})
			var keys []platform.SurfaceEvent
			var layout bool
			bkMain <- func() {
				defer close(done)
				if layout = keyboardLayoutSelected(); !layout {
					return
				}
				b := theBackend
				theBackend = New()
				defer func() { theBackend = b }()
				view := send(send(class("MyGoSurfaceView"), "alloc"), "init")
				defer release(view)
				h := &bkHandler{}
				s := &surface{view: view, w: &window{h: h}, input: platform.TextInputState{Active: true, Text: "ab", Start: 2, End: 2}}
				theBackend.bySurface[view] = s
				withPool(func() {
					del := nsString("\x7f")
					for range 2 {
						send(view, "keyDown:", uintptr(msgKeyEvent(class("NSEvent"), sel("keyEventWithType:location:modifierFlags:timestamp:windowNumber:context:characters:charactersIgnoringModifiers:isARepeat:keyCode:"),
							10, NSPoint{}, c.flags, 0, 0, 0, del, del, false, 51)))
					}
				})
				keys = h.got
			}
			<-done
			if !layout {
				t.Skip("the input source is not a plain keyboard layout")
			}
			if len(keys) != 2 {
				t.Fatalf("two presses sent %d events: %+v", len(keys), keys)
			}
			for _, k := range keys {
				if k.Kind != platform.KeyPressed || k.Key != platform.KeyBackspace || k.Mods != c.mods {
					t.Fatalf("sent %+v", k)
				}
			}
		})
	}
}

type bkHandler struct {
	platform.WindowHandler
	got []platform.SurfaceEvent
}

func (h *bkHandler) SurfaceEvent(ev platform.SurfaceEvent) bool {
	h.got = append(h.got, ev)
	return false
}
