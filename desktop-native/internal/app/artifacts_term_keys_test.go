package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// termKeysRig is the dock's terminal with one session, typed in.
func termKeysRig(t *testing.T) *artTermSizeRig {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	t.Setenv("ALMA_DATA_DIR", t.TempDir())
	r := newArtTermSizeRig(t)
	r.a.artOpen(artTabTerminal)
	r.until(t, "a terminal", func() bool {
		if ss := r.s.term.activeSession(); ss != nil {
			return ss.fitCols > 0
		}
		// The workspace the app looks up by itself answers nothing here
		// and may come after the rig's own.
		if r.s.wsID == "" {
			r.s.wsID, r.s.threadID = "w1", r.a.current
			r.a.artTermCreate(r.s)
		}
		return false
	})
	r.focus(t)
	return r
}

func (r *artTermSizeRig) focus(t *testing.T) {
	t.Helper()
	r.s.term.focusReq = true
	r.until(t, "the terminal's focus", func() bool { return r.s.term.gridFocused })
}

func (r *artTermSizeRig) key(mods ui.Modifiers, k ui.Key) {
	r.s.wsID, r.s.threadID = "w1", r.a.current // see termKeysRig
	r.tt.Key(mods, k)
	r.frames(2)
}

func (r *artTermSizeRig) count(t *testing.T, n int) {
	t.Helper()
	r.until(t, itoa(n)+" terminals", func() bool { return len(r.s.term.sessions) == n && !r.s.term.creating })
}

// A new tab, the tabs before and after, and closing, all from the terminal
// being typed in; in the chat the same keys are the chat's.
func TestTermTabKeys(t *testing.T) {
	for _, pc := range []bool{false, true} {
		t.Run(map[bool]string{false: "mac", true: "pc"}[pc], func(t *testing.T) {
			old := hdtCtrlCopies
			t.Cleanup(func() { hdtCtrlCopies = old })
			hdtCtrlCopies = pc
			mods := ui.Cmd
			if pc {
				mods |= ui.Shift
			}
			r := termKeysRig(t)
			first := r.s.term.active
			r.key(mods, ui.KeyT)
			r.count(t, 2)
			second := r.s.term.active
			if second == first {
				t.Fatal("the new terminal is not the one shown")
			}
			r.focus(t)

			r.key(ui.Cmd|ui.Shift, ui.KeyBracketLeft)
			if r.s.term.active != first {
				t.Fatalf("the tab before: %q, want %q", r.s.term.active, first)
			}
			r.until(t, "focus on the tab gone to", func() bool { return r.s.term.gridFocused })
			r.key(ui.Cmd|ui.Shift, ui.KeyBracketRight)
			if r.s.term.active != second {
				t.Fatalf("the tab after: %q, want %q", r.s.term.active, second)
			}
			r.focus(t)

			closeTab := func() {
				if pc {
					r.key(mods, ui.KeyW)
				} else if !r.a.menusCloseInWindow() { // the menu bar has ⌘W
					t.Fatal("⌘W closed nothing")
				}
			}
			closeTab()
			r.count(t, 1)
			if !r.a.artS().open || r.s.term.active != first {
				t.Fatalf("panel open %v, active %q: want the first terminal in it", r.a.artS().open, r.s.term.active)
			}

			r.a.chatComposerFocus()
			r.until(t, "the composer's focus", func() bool { return !r.s.term.gridFocused })
			r.key(mods, ui.KeyT)
			time.Sleep(20 * time.Millisecond)
			r.frames(3)
			if n := len(r.s.term.sessions); n != 1 || r.s.term.creating {
				t.Fatalf("the chat's key opened a terminal: %d", n)
			}
			if !pc {
				if !r.a.menusCloseInWindow() || r.a.artS().open {
					t.Fatal("⌘W in the chat must close the panel")
				}
				if len(r.s.term.sessions) != 1 {
					t.Fatal("and leave the terminal running")
				}
			}
		})
	}
}

// Off macOS Ctrl+W and Ctrl+T belong to the shell.
func TestTermShellKeepsCtrlW(t *testing.T) {
	old := hdtCtrlCopies
	t.Cleanup(func() { hdtCtrlCopies = old })
	hdtCtrlCopies = true
	r := termKeysRig(t)
	r.key(ui.Ctrl, ui.KeyW)
	r.key(ui.Ctrl, ui.KeyT)
	time.Sleep(20 * time.Millisecond)
	r.frames(3)
	if n := len(r.s.term.sessions); n != 1 || r.s.term.creating {
		t.Fatalf("%d terminals, creating %v", n, r.s.term.creating)
	}
	for k, want := range map[ui.Key]string{ui.KeyW: "\x17", ui.KeyT: "\x14"} {
		ev := ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Ctrl, Key: k}
		if got, _ := artTermKey(r.s.term.activeSession().vt, ev); got != want {
			t.Errorf("Ctrl+%v sends %q, want %q", k, got, want)
		}
	}
}
