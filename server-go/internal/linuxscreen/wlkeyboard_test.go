package linuxscreen

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestEvdevKey(t *testing.T) {
	for _, c := range []struct {
		combo      string
		code, mods uint32
	}{
		{"super+w", 17, 64}, {"super+escape", 1, 64}, {"super+1", 2, 64}, {"super+0", 11, 64},
		{"super+shift+q", 16, 65}, {"super+space", 57, 64}, {"super+return", 28, 64}, {"ctrl+alt+left", 105, 12},
		{"cmd+c", 46, 4}, {"cmd+tab", 15, 8}, {"cmd+space", 57, 64}, {"a", 30, 0}, {"shift+m", 50, 1},
		{"Enter", 28, 0}, {"Backspace", 14, 0}, {"forwarddelete", 111, 0}, {"f1", 59, 0}, {"f10", 68, 0},
		{"alt+f4", 62, 8}, {"f11", 87, 0}, {"f12", 88, 0}, {"pageup", 104, 0}, {"/", 53, 0}, {"`", 41, 0}, {"p", 25, 0}, {"l", 38, 0},
	} {
		code, mods, ok := EvdevKey(c.combo)
		if !ok || code != c.code || mods != c.mods {
			t.Errorf("%s: %d %d %v", c.combo, code, mods, ok)
		}
	}
	for _, combo := range []string{"", "ctrl+bogus", "hyper+a", "f13", "ctrl+"} {
		if code, _, ok := EvdevKey(combo); ok {
			t.Errorf("%q: %d", combo, code)
		}
	}
	// Every key the phones can name has a code of its own.
	seen := map[uint32]string{}
	for name, code := range evdevCodes {
		if had, ok := seen[code]; ok {
			t.Errorf("%s and %s are both %d", had, name, code)
		}
		seen[code] = name
	}
	for _, name := range keysyms {
		if _, ok := evdevCodes[name]; !ok {
			t.Errorf("no code for %s", name)
		}
	}
}

type fakeKeys struct {
	mu     sync.Mutex
	keys   []string
	closed bool
	err    error
}

func (k *fakeKeys) Press(code, mods uint32) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err != nil {
		return k.err
	}
	k.keys = append(k.keys, fmt.Sprintf("%d/%d", code, mods))
	return nil
}
func (k *fakeKeys) Close()       { k.mu.Lock(); k.closed = true; k.mu.Unlock() }
func (k *fakeKeys) Closed() bool { k.mu.Lock(); defer k.mu.Unlock(); return k.closed }

// Keys go over the virtual keyboard with real codes; text, and what the
// keyboard can't do, through wtype.
func TestWaylandKeysOverTheKeyboard(t *testing.T) {
	r, _ := newWlRig(t)
	var made []*fakeKeys
	var refuse error
	asked := 0
	s := WaylandScreen(WaylandScreenOptions{
		Pointer: &fakePtr{},
		Tools:   &Tools{Getenv: func(string) string { return "" }, Run: r.run},
		Keyboard: func() (KeyboardDevice, error) {
			asked++
			if refuse != nil {
				return nil, refuse
			}
			k := &fakeKeys{}
			made = append(made, k)
			return k, nil
		},
		Logf: func(string, ...any) {},
	})
	in := func(kind, v string) error {
		o := jsonx.NewObject()
		o.Set("kind", kind)
		o.Set(kind, v)
		return s.Input(context.Background(), o)
	}
	must := func(kind, v string) {
		t.Helper()
		if err := in(kind, v); err != nil {
			t.Fatalf("%s %q: %v", kind, v, err)
		}
	}
	must("key", "super+w")
	must("key", "ctrl+shift+c")
	must("key", "f13")
	must("text", "hi\nthere")
	if err := in("key", "ctrl+bogus"); err == nil || err.Error() != "Unknown key: ctrl+bogus" {
		t.Fatal(err)
	}
	if len(made) != 1 || !reflect.DeepEqual(made[0].keys, []string{"17/64", "46/5", "28/0"}) {
		t.Fatalf("%d %v", len(made), made[0].keys)
	}
	if got, want := r.last("wtype"), []string{"wtype -k F13", "wtype -- hi", "wtype -- there"}; !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}

	// The compositor hung up: the next key connects again.
	made[0].Close()
	must("key", "a")
	if len(made) != 2 || !reflect.DeepEqual(made[1].keys, []string{"30/0"}) {
		t.Fatal(len(made))
	}
	// A key that didn't go over goes through wtype.
	made[1].err = errors.New("gone")
	must("key", "b")
	if got := r.last("wtype"); got[len(got)-1] != "wtype -k b" {
		t.Fatal(got)
	}
	s.Close()
	if !made[1].Closed() {
		t.Fatal("the keyboard stayed")
	}

	// A desktop without the protocol is asked once; another failure may pass.
	asked, refuse = 0, errors.New("The Wayland compositor did not answer")
	must("key", "a")
	must("key", "a")
	if asked != 2 {
		t.Fatal(asked)
	}
	refuse = ErrNoVirtualKeyboard
	must("key", "a")
	must("key", "a")
	if asked != 3 {
		t.Fatal(asked)
	}
	if n := r.count("wtype -k a"); n != 4 {
		t.Fatal(n)
	}
}

func TestNoVirtualKeyboard(t *testing.T) {
	for _, globals := range [][]global{
		nil,
		{{1, "wl_seat", 7}},
		{{1, "zwp_virtual_keyboard_manager_v1", 1}},
	} {
		f := &fakeCompositor{globals: globals}
		if _, err := (&Wayland{Dial: f.dial(t)}).ConnectKeyboard(sockPath); !errors.Is(err, ErrNoVirtualKeyboard) {
			t.Fatal(globals, err)
		}
	}
	if !strings.HasSuffix(usKeymap, "};\n") {
		t.Fatal("the keymap is cut off")
	}
}
