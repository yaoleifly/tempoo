package screenlive

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The display at the phone's shape ("Fit to phone screen", remote desktop;
// screen-phone-display.ts). The native app's bridge makes a virtual display
// at the phone's shape (desktop-native sl_vdisplay.go) and the phone's video
// shows that instead: it fills the phone, nothing cropped. One at a time: a
// second phone asking takes it over and the first goes back to what it
// showed before. It goes when its phone turns the setting off or leaves, a
// few seconds after its socket drops.

// PhoneDisplayName is the name the bridge gives it.
const PhoneDisplayName = "Alma Phone"

// PhoneDisplayGone: what the phone hears when the native app went and took
// its display along.
const PhoneDisplayGone = "The Mac's Alma app closed and took the phone's display with it"

// PhoneDisplayTaken is what a phone is told when another phone took its display.
const PhoneDisplayTaken = "Another phone is showing its own display"

// PhoneReclaimGap is how long a phone asking for its display back waits
// before it may ask again, its input held meanwhile.
const PhoneReclaimGap = 3 * time.Second

// PhoneDisplayReclaim: a phone whose display another phone took asks for
// it back as soon as it is used again (a tap, a scroll, a key). There is
// one display at a time, and on a Mac with no screen of its own it is the
// only display there is, so the phone that lost it went on showing it at
// the other phone's shape: an iPhone's narrow strip of wallpaper on a Duo,
// the windows off its edges, until that phone reconnected (Discord: EC,
// 2026-12-10). The input that asks is dropped, and so is what follows it
// for a moment: it would land on a picture about to change shape
// (screen-phone-display.ts).
type PhoneDisplayReclaim struct {
	taken   bool
	askedAt time.Time
	asked   bool
}

// Lost: the display went, taken by another phone (asked back on input) or
// gone with the Mac's app (not).
func (r *PhoneDisplayReclaim) Lost(why string) { r.taken = why != PhoneDisplayGone }

// Reset: this phone asked for its display (or for none); nothing to ask back.
func (r *PhoneDisplayReclaim) Reset() { r.taken = false }

// OnInput is input from this phone; use for a tap, a scroll, a key (not a
// mere pointer move). "ask": ask for the display back now and drop it;
// "hold": drop it (an ask is on its way); "pass": deliver it.
func (r *PhoneDisplayReclaim) OnInput(use bool, now time.Time) string {
	if r.asked && now.Sub(r.askedAt) < PhoneReclaimGap {
		if r.taken {
			return "hold"
		}
		return "pass"
	}
	if !r.taken || !use {
		return "pass"
	}
	r.askedAt, r.asked = now, true
	return "ask"
}

// PhoneDisplayRelease: how long a disconnected phone's display stays warm,
// so a quick reconnect reuses it instead of a new CGVirtualDisplay (~3–4s).
// Seconds, never minutes: while it stands, the Mac's windows the phone used
// (and the Dock) are on a display no screen shows (X: @WeekitAlex,
// 2026-12-09).
const PhoneDisplayRelease = 8 * time.Second

type VirtualDisplayInfo struct {
	ID                         int64
	X, Y, Width, Height, Scale float64
}

type PhoneDisplayBridge struct {
	// Available: the bridge can make one (the native app on macOS).
	Available func() bool
	// Make makes, or reshapes, the display for a phone of w×h points; 0×0
	// takes it away (nil).
	Make func(ctx context.Context, key string, w, h float64) (*VirtualDisplayInfo, error)
	// MoveWindowOnto moves a window onto key's display; nil: it can't.
	MoveWindowOnto func(ctx context.Context, key string, windowID int64) (bool, error)
	// OnVirtualDisplays hears gone (the native app closed and its displays
	// with it) and back (it can make them again); nil: never.
	OnVirtualDisplays func(gone, back func()) func()
}

// PhoneDisplayHolder is the session showing it.
type PhoneDisplayHolder interface {
	// Lost: the display is no longer this one's; show what was shown
	// before, saying why. It must not wait on the PhoneDisplays' own ops.
	Lost(why string) error
	// Regain: the Mac's app is back after taking the display away with it.
	Regain()
}

// ParsePhoneSize: a phone's size in points from {w, h}, or nil.
func ParsePhoneSize(v any) *Size {
	o, _ := jsonx.AsObject(v)
	if o == nil {
		return nil
	}
	w, wok := o.Val("w").(float64)
	h, hok := o.Val("h").(float64)
	if !wok || !hok {
		return nil
	}
	return phoneSize(w, h)
}

func phoneSize(w, h float64) *Size {
	if w != w || h != h || w < 100 || h < 100 || w > 4000 || h > 4000 {
		return nil
	}
	return &Size{W: jsRound(w), H: jsRound(h)}
}

var fitParamRe = lazyre.New(`^(\d+(?:\.\d+)?)x(\d+(?:\.\d+)?)$`)

// ParseFitParam reads ?fit=WxH on the screen socket (the phone's points).
func ParseFitParam(v string) *Size {
	m := fitParamRe.FindStringSubmatch(v)
	if m == nil {
		return nil
	}
	w, _ := strconv.ParseFloat(m[1], 64)
	h, _ := strconv.ParseFloat(m[2], 64)
	return phoneSize(w, h)
}

type phoneOwner struct {
	key      string
	holder   PhoneDisplayHolder
	released bool
}

type PhoneDisplays struct {
	bridge    PhoneDisplayBridge
	afterFunc func(time.Duration, func()) func() bool
	logf      func(string, ...any)
	chain     opChain

	mu           sync.Mutex
	owner        *phoneOwner
	info         *VirtualDisplayInfo
	releaseTimer *timer
	// dirty: a bridge Make(w,h) was started since the last confirmed removal
	// or bridge disconnect, so Hide/HideAll can still tear down a ghost
	// display even if Show timed out or lost ownership (Discord: 思维怪怪).
	dirty       bool
	lastAttempt string
	// ids: every id it has had; the Mac's list may still show one just taken away.
	ids map[int64]bool
	// orphan: the one whose display went with the native app, asked again once it is back.
	orphan *phoneOwner
}

func NewPhoneDisplays(bridge PhoneDisplayBridge, afterFunc func(time.Duration, func()) func() bool, logf func(string, ...any)) *PhoneDisplays {
	if afterFunc == nil {
		afterFunc = func(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop }
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	p := &PhoneDisplays{bridge: bridge, afterFunc: afterFunc, logf: logf, ids: map[int64]bool{}}
	if bridge.OnVirtualDisplays != nil {
		bridge.OnVirtualDisplays(
			func() { go p.chain.run(p.gone) },
			func() {
				p.mu.Lock()
				o := p.orphan
				p.orphan = nil
				p.mu.Unlock()
				if o != nil {
					o.holder.Regain()
				}
			})
	}
	return p
}

func (p *PhoneDisplays) clearReleaseTimerLocked() {
	p.releaseTimer.cancel()
	p.releaseTimer = nil
}

// gone: the native app closed (quit, crashed) and the display with it. Its
// holder goes back to what showed before, at once: a picture of the Mac's
// own display laid out as the phone's gone one was the 2026-11-30 Duo bug.
func (p *PhoneDisplays) gone() {
	p.mu.Lock()
	p.clearReleaseTimerLocked()
	prev := p.owner
	p.owner = nil
	p.info = nil
	p.dirty = false
	p.lastAttempt = ""
	if prev == nil || prev.released {
		p.mu.Unlock()
		return
	}
	p.orphan = prev
	p.mu.Unlock()
	if err := prev.holder.Lost(PhoneDisplayGone); err != nil {
		p.logf("[screen-live] phone display gone: %s", errMessage(err))
	}
}

func (p *PhoneDisplays) Available() bool { return p.bridge.Available != nil && p.bridge.Available() }

// Current: the display while it lives.
func (p *PhoneDisplays) Current() *VirtualDisplayInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.info == nil {
		return nil
	}
	i := *p.info
	return &i
}

func (p *PhoneDisplays) IsPhoneDisplay(id *int64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return id != nil && p.info != nil && p.info.ID == *id
}

// WasPhoneDisplay: one of the Mac's displays is (or just was) the phone's,
// not one for a picker.
func (p *PhoneDisplays) WasPhoneDisplay(id int64, label string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ids[id] || label == PhoneDisplayName
}

// Show makes (or reshapes) the display for key's phone of w×h points.
func (p *PhoneDisplays) Show(key string, holder PhoneDisplayHolder, w, h float64) (*VirtualDisplayInfo, error) {
	var out *VirtualDisplayInfo
	var err error
	p.chain.run(func() {
		p.mu.Lock()
		if !p.Available() {
			// Asked while the Mac's app is away (restarting): asked again
			// once it is back.
			p.orphan = &phoneOwner{key: key, holder: holder}
			p.mu.Unlock()
			err = errors.New("unsupported: this Mac can't make a virtual display")
			return
		}
		p.orphan = nil
		p.clearReleaseTimerLocked()
		prev := p.owner
		var lose PhoneDisplayHolder
		if prev != nil && prev.key != key {
			// Its video leaves the display before the display goes (unless
			// the previous session already disconnected and left it warm).
			p.owner = nil
			if !prev.released {
				lose = prev.holder
			}
		}
		p.dirty = true
		p.lastAttempt = key
		p.mu.Unlock()
		if lose != nil {
			if e := lose.Lost(PhoneDisplayTaken); e != nil {
				p.logf("[screen-live] phone display handover: %s", errMessage(e))
			}
		}
		info, e := p.bridge.Make(context.Background(), key, w, h)
		p.mu.Lock()
		if e != nil {
			// A failed reshape keeps the old one (the bridge says so by
			// answering it); a failed first try leaves none. On timeout, the
			// bridge may still finish spawning the virtual display — send a
			// compensating 0×0 teardown right away so no ghost display leaks.
			timedOut := strings.Contains(e.Error(), "did not come up in time")
			if p.owner == nil {
				p.info = nil
				if !timedOut && prev == nil {
					p.dirty = false
					p.lastAttempt = ""
				}
			}
			needCleanup := p.owner == nil && timedOut
			p.mu.Unlock()
			if needCleanup {
				if p.remove(key) {
					p.mu.Lock()
					if p.owner == nil && p.lastAttempt == key {
						p.dirty = false
						p.lastAttempt = ""
					}
					p.mu.Unlock()
				}
			}
			err = e
			return
		}
		defer p.mu.Unlock()
		if info == nil {
			err = errors.New("the virtual display was not made")
			return
		}
		p.owner = &phoneOwner{key: key, holder: holder}
		i := *info
		p.info = &i
		p.ids[info.ID] = true
		out = info
	})
	return out, err
}

// BringWindow brings window wid onto key's display while it is key's: an
// app chosen in the phone's dock came forward wherever its window lay, and
// one on the Mac's own display stayed out of the phone's picture.
func (p *PhoneDisplays) BringWindow(key string, wid int64) bool {
	p.mu.Lock()
	ok := p.owner != nil && p.owner.key == key && p.info != nil && p.bridge.MoveWindowOnto != nil
	p.mu.Unlock()
	if !ok {
		return false
	}
	moved, err := p.bridge.MoveWindowOnto(context.Background(), key, wid)
	return err == nil && moved
}

// Hide takes key's display away now (and waits until the Mac let it go).
func (p *PhoneDisplays) Hide(key string) {
	p.chain.run(func() {
		p.mu.Lock()
		if p.orphan != nil && p.orphan.key == key {
			p.orphan = nil
		}
		if p.owner == nil {
			if p.dirty && p.lastAttempt == key {
				p.clearReleaseTimerLocked()
				p.dirty = false
				p.lastAttempt = ""
				p.mu.Unlock()
				p.remove(key)
				return
			}
			p.mu.Unlock()
			return
		}
		if p.owner.key != key {
			p.mu.Unlock()
			return
		}
		p.clearReleaseTimerLocked()
		p.owner = nil
		p.info = nil
		p.dirty = false
		p.lastAttempt = ""
		p.mu.Unlock()
		p.remove(key)
	})
}

func (p *PhoneDisplays) remove(key string) bool {
	if _, err := p.bridge.Make(context.Background(), key, 0, 0); err != nil {
		p.logf("[screen-live] phone display removal: %s", errMessage(err))
		return false
	}
	return true
}

// Release keeps key's display warm for delay after an unplanned
// disconnect, so the reconnecting phone reuses it; unclaimed, it goes.
func (p *PhoneDisplays) Release(key string, delay time.Duration) {
	if delay <= 0 {
		p.Hide(key)
		return
	}
	p.chain.run(func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.orphan != nil && p.orphan.key == key {
			p.orphan = nil
		}
		if p.owner == nil {
			if !p.dirty {
				return
			}
			p.clearReleaseTimerLocked()
			var mine *timer
			mine = &timer{stop: p.afterFunc(delay, func() {
				p.mu.Lock()
				if p.releaseTimer == mine {
					p.releaseTimer = nil
				}
				p.mu.Unlock()
				go p.HideAll()
			})}
			p.releaseTimer = mine
			return
		}
		if p.owner.key != key {
			return
		}
		p.owner.released = true
		p.clearReleaseTimerLocked()
		var mine *timer
		mine = &timer{stop: p.afterFunc(delay, func() {
			p.mu.Lock()
			if p.releaseTimer == mine {
				p.releaseTimer = nil
			}
			p.mu.Unlock()
			go p.Hide(key)
		})}
		p.releaseTimer = mine
	})
}

// HideAll removes whichever display is held (shutdown, or last client leaving).
func (p *PhoneDisplays) HideAll() {
	p.chain.run(func() {
		p.mu.Lock()
		p.orphan = nil
		p.clearReleaseTimerLocked()
		prev := p.owner
		dirty := p.dirty
		p.owner = nil
		p.info = nil
		p.dirty = false
		p.lastAttempt = ""
		p.mu.Unlock()
		if prev != nil {
			p.remove(prev.key)
		} else if dirty {
			p.remove("*")
		}
	})
}
