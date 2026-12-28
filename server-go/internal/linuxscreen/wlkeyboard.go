package linuxscreen

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

// wlkeyboard.go is a second keyboard for a wlroots Wayland desktop:
// zwp_virtual_keyboard_manager_v1 with a US keymap and the codes a real
// keyboard sends.
//
// wtype does the same with a keymap of its own per run, in which the first
// key always has code 1, whatever it types. The app in front reads that
// keymap and gets the right letter; Hyprland looks its shortcuts up by the
// code, in the computer's own layout, where 1 is Escape: Super+W arrived
// as Super+Escape, and so did every other shortcut (Discord: midas).

const (
	keyboardManager = "zwp_virtual_keyboard_manager_v1"
	seatInterface   = "wl_seat"
)

// zwp_virtual_keyboard_v1's requests by opcode.
const (
	keyboardKeymap    = 0
	keyboardKey       = 1
	keyboardModifiers = 2
)

// The ids the keyboard's client gives its objects, in the order it makes
// them: a Wayland id may only be one past the highest so far.
const (
	kbSeatID    = 4
	kbManagerID = 5
	keyboardID  = 6
	kbReadyID   = 7
)

// usKeymap is the keymap of a US keyboard, as setxkbmap prints it. The
// compositor fills the includes in from its own xkeyboard-config.
const usKeymap = `xkb_keymap {
	xkb_keycodes  { include "evdev+aliases(qwerty)" };
	xkb_types     { include "complete" };
	xkb_compat    { include "complete" };
	xkb_symbols   { include "pc+us+inet(evdev)" };
};
`

// keyHeld is how long a key stays down, as wtype holds it.
const keyHeld = 2 * time.Millisecond

// Real modifiers by their bit.
var modBits = map[string]uint32{"shift": 1 << 0, "ctrl": 1 << 2, "alt": 1 << 3, "super": 1 << 6}

// evdevCodes is each key's Linux code (KEY_* in input-event-codes.h) by
// the name XdotoolKey gives it. F13 up is left out: a US keymap has media
// keys there.
var evdevCodes = func() map[string]uint32 {
	m := map[string]uint32{
		"Escape": 1, "minus": 12, "equal": 13, "BackSpace": 14, "Tab": 15,
		"bracketleft": 26, "bracketright": 27, "Return": 28, "semicolon": 39, "apostrophe": 40, "grave": 41,
		"backslash": 43, "comma": 51, "period": 52, "slash": 53, "space": 57, "F11": 87, "F12": 88,
		"Home": 102, "Up": 103, "Page_Up": 104, "Left": 105, "Right": 106, "End": 107, "Down": 108,
		"Page_Down": 109, "Delete": 111,
	}
	row := func(first uint32, keys string) {
		for i, k := range keys {
			m[string(k)] = first + uint32(i)
		}
	}
	row(2, "1234567890")
	row(16, "qwertyuiop")
	row(30, "asdfghjkl")
	row(44, "zxcvbnm")
	for i, f := range strings.Fields("F1 F2 F3 F4 F5 F6 F7 F8 F9 F10") {
		m[f] = 59 + uint32(i)
	}
	return m
}()

// EvdevKey is the helper's combo ("super+w") as a key's Linux code and the
// modifiers held with it; false for one a US keyboard hasn't got.
func EvdevKey(combo string) (code, mods uint32, ok bool) {
	parts := strings.Split(XdotoolKey(combo), "+")
	code, ok = evdevCodes[parts[len(parts)-1]]
	if !ok {
		return 0, 0, false
	}
	for _, m := range parts[:len(parts)-1] {
		mods |= modBits[m]
	}
	return code, mods, true
}

// VirtualKeyboard is a bound zwp_virtual_keyboard_v1.
type VirtualKeyboard struct {
	conn net.Conn
	now  func() time.Time

	mu     sync.Mutex
	closed bool
}

// ErrNoVirtualKeyboard is a Wayland desktop without the protocol, or one
// that won't let this client have it.
var ErrNoVirtualKeyboard = errors.New("This Wayland desktop has no virtual keyboard")

// Press presses a key and lets it go, with the modifiers down around it.
func (k *VirtualKeyboard) Press(code, mods uint32) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return wireErr(io.EOF)
	}
	hold := func(mods uint32) []byte {
		return wireMessage(keyboardID, keyboardModifiers, wu(mods), wu(0), wu(0), wu(0))
	}
	key := func(state uint32) []byte {
		return wireMessage(keyboardID, keyboardKey, wu(uint32(k.now().UnixMilli())), wu(code), wu(state))
	}
	send := func(b ...byte) error {
		_, err := k.conn.Write(b)
		if err != nil {
			k.closed = true
			k.conn.Close()
			return wireErr(err)
		}
		return nil
	}
	if mods != 0 {
		if err := send(hold(mods)...); err != nil {
			return err
		}
	}
	if err := send(key(1)...); err != nil {
		return err
	}
	time.Sleep(keyHeld)
	up := key(0)
	if mods != 0 {
		up = append(up, hold(0)...)
	}
	return send(up...)
}

// Close hangs up; the compositor takes the keyboard away.
func (k *VirtualKeyboard) Close() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.closed {
		k.closed = true
		k.conn.Close()
	}
}

// Closed: the compositor hung up; connect again.
func (k *VirtualKeyboard) Closed() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.closed
}

// ConnectKeyboard connects and makes the virtual keyboard on the first
// seat, and waits until the compositor has taken its keymap.
func (w *Wayland) ConnectKeyboard(path string) (*VirtualKeyboard, error) {
	c, err := w.dial(path)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*VirtualKeyboard, error) { c.Close(); return nil, err }
	if err := w.hello(c); err != nil {
		return fail(err)
	}
	var seat, manager uint32
	var haveSeat, haveManager bool
	for {
		e, err := readEvent(c)
		if err != nil {
			return fail(err)
		}
		switch {
		case e.object == wlDisplay && e.opcode == 0:
			// wl_display.error(object, code, message)
			msg, _, _ := wstring(e.body, 8)
			return fail(errors.New("Wayland error: " + msg))
		case e.object == wlRegistry && e.opcode == 0:
			// wl_registry.global(name, interface, version)
			iface, _, ok := wstring(e.body, 4)
			if !ok {
				continue
			}
			switch {
			case iface == seatInterface && !haveSeat:
				seat, haveSeat = binary.LittleEndian.Uint32(e.body), true
			case iface == keyboardManager:
				manager, haveManager = binary.LittleEndian.Uint32(e.body), true
			}
		case e.object == wlCallback && e.opcode == 0:
			if !haveSeat || !haveManager {
				return fail(ErrNoVirtualKeyboard)
			}
			for _, m := range [][]byte{
				wireMessage(wlRegistry, registryBind, wu(seat), ws(seatInterface), wu(1), wu(kbSeatID)),
				wireMessage(wlRegistry, registryBind, wu(manager), ws(keyboardManager), wu(1), wu(kbManagerID)),
				wireMessage(kbManagerID, managerCreate, wu(kbSeatID), wu(keyboardID)),
			} {
				if _, err := c.Write(m); err != nil {
					return fail(wireErr(err))
				}
			}
			if err := sendKeymap(c, usKeymap); err != nil {
				return fail(err)
			}
			if _, err := c.Write(wireMessage(wlDisplay, displaySync, wu(kbReadyID))); err != nil {
				return fail(wireErr(err))
			}
		case e.object == kbReadyID && e.opcode == 0:
			_ = c.SetDeadline(time.Time{})
			now := w.Now
			if now == nil {
				now = time.Now
			}
			k := &VirtualKeyboard{conn: c, now: now}
			// Hung up when the compositor goes; what it says is not read.
			go func() {
				_, _ = io.Copy(io.Discard, c)
				k.Close()
			}()
			return k, nil
		}
	}
}

// keymapRequest is keymap(format, fd, size), the text with a NUL after it;
// the file goes beside the message, not in it.
func keymapRequest(text string) []byte {
	const xkbV1 = 1
	return wireMessage(keyboardID, keyboardKeymap, wu(xkbV1), wu(uint32(len(text)+1)))
}
