package app

// Voice capsules: a message's metadata.voice (a user's voice note, or an
// assistant reply read aloud by the server) drawn as Telegram draws a
// voice message: a round play/pause button, the waveform, and the
// duration. The audio is fetched through the API client (so through the
// relay when remote) into a cache keyed by its URL and played from there.
// One capsule plays at a time; starting one stops read-aloud, and
// read-aloud or dictation starting stops it. The end resets it.

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/egoist/mygo/audio"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The capsule's geometry, in DIPs.
const (
	vcButton   = 34
	vcBarW     = 3
	vcBarGap   = 2
	vcWaveH    = 24
	vcBarMin   = 3
	vcWaveMinW = 96
	vcWaveMaxW = 200
	vcTick     = 33 * time.Millisecond // the playhead's frame rate
	vcSpin     = 800 * time.Millisecond
	vcMotion   = 160 * time.Millisecond
	vcFetchMax = 64 << 20
)

var (
	vcIPlay  = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="currentColor"><path d="M8 5.6v12.8a1.1 1.1 0 0 0 1.66.95l10.4-6.4a1.1 1.1 0 0 0 0-1.9L9.66 4.65A1.1 1.1 0 0 0 8 5.6z"/></svg>`)
	vcIPause = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="currentColor"><rect x="6" y="5" width="4.2" height="14" rx="1.3"/><rect x="13.8" y="5" width="4.2" height="14" rx="1.3"/></svg>`)
)

type vcState struct {
	mu   sync.Mutex
	id   string // the message whose capsule is loading, playing or paused
	url  string
	stat string // "", "loading", "playing", "paused"
	pl   *audio.Player
	gen  int
	at   float64 // where a loading capsule starts, 0…1

	durs   map[string]time.Duration // the player's duration, for a voice without durationMs
	failed map[string]bool          // audio that would not decode here
}

var vcStates sync.Map // *App → *vcState

func (a *App) vcS() *vcState {
	v, _ := vcStates.LoadOrStore(a, &vcState{durs: map[string]time.Duration{}, failed: map[string]bool{}})
	return v.(*vcState)
}

// vcFetch puts the voice's audio in the cache and returns its path; tests
// replace it.
var vcFetch = func(a *App, ctx context.Context, v api.Voice) (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	sum := sha1.Sum([]byte(v.URL))
	p := filepath.Join(dir, "alma", "voice", hex.EncodeToString(sum[:10])+v.Ext())
	if fi, err := os.Stat(p); err == nil && fi.Size() > 0 {
		return p, nil
	}
	if a.client == nil {
		return "", errors.New("voice: not connected")
	}
	b, err := a.client.ArtFetchBytes(ctx, v.URL, vcFetchMax)
	if err != nil {
		return "", err
	}
	if len(b) == 0 {
		return "", errors.New("voice: empty audio")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	tmp := fmt.Sprintf("%s.%d.part", p, time.Now().UnixNano())
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return p, nil
}

// vcStop stops the capsule playing or loading, if any.
func (a *App) vcStop() {
	s := a.vcS()
	s.mu.Lock()
	s.stopLocked()
	s.mu.Unlock()
}

func (s *vcState) stopLocked() {
	s.gen++
	if s.pl != nil {
		z2TtsFadeOut(s.pl, nil)
	}
	s.id, s.url, s.stat, s.pl, s.at = "", "", "", nil, 0
}

// vcToggle is the button: play, pause, resume, or cancel a load.
func (a *App) vcToggle(id string, v api.Voice) {
	s := a.vcS()
	s.mu.Lock()
	if s.id == id {
		switch s.stat {
		case "playing":
			s.pl.Pause()
			s.stat = "paused"
			s.mu.Unlock()
			return
		case "paused":
			s.mu.Unlock()
			a.ttsStop(a.ttsPlayer())
			s.mu.Lock()
			if s.id == id && s.stat == "paused" {
				s.pl.Play()
				s.stat = "playing"
			}
			s.mu.Unlock()
			return
		case "loading":
			s.stopLocked()
			s.mu.Unlock()
			return
		}
	}
	s.mu.Unlock()
	a.vcStart(id, v, 0)
}

// vcSeek moves the capsule to at (0…1 of its length): a playing or paused
// one goes there, an idle one starts there.
func (a *App) vcSeek(id string, v api.Voice, at float64) {
	at = min(max(at, 0), 1)
	s := a.vcS()
	s.mu.Lock()
	if s.id == id {
		switch {
		case s.stat == "loading":
			s.at = at
		case s.pl != nil:
			s.pl.Seek(time.Duration(at * float64(s.pl.Duration())))
		}
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	a.vcStart(id, v, at)
}

func (a *App) vcStart(id string, v api.Voice, at float64) {
	a.ttsStop(a.ttsPlayer()) // read-aloud stops for a capsule
	s := a.vcS()
	s.mu.Lock()
	s.stopLocked()
	gen := s.gen
	s.id, s.url, s.stat, s.at = id, v.URL, "loading", at
	s.mu.Unlock()
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		path, err := vcFetch(a, ctx, v)
		var pl *audio.Player
		decodeErr := false
		if err == nil {
			if pl, err = vcOpen(path); err != nil {
				decodeErr = true
				os.Remove(path) // a bad download is fetched again next time
			}
		}
		s.mu.Lock()
		if s.gen != gen {
			s.mu.Unlock()
			if pl != nil {
				pl.Close()
			}
			return
		}
		if err != nil {
			if decodeErr {
				s.failed[v.URL] = true
			}
			s.id, s.url, s.stat, s.at = "", "", "", 0
			s.mu.Unlock()
			a.update(func() {})
			return
		}
		if d := pl.Duration(); d > 0 {
			s.durs[v.URL] = d
			if s.at > 0 {
				pl.Seek(time.Duration(s.at * float64(d)))
			}
		}
		pl.OnEnd(func() {
			s.mu.Lock()
			if s.gen == gen {
				s.gen++
				s.id, s.url, s.stat, s.pl, s.at = "", "", "", nil, 0
				defer pl.Close()
			}
			s.mu.Unlock()
			a.update(func() {})
		})
		s.pl, s.stat = pl, "playing"
		pl.Play()
		s.mu.Unlock()
		a.update(func() {})
	}()
}

// vcResample fits a waveform to n bars: the loudest of each bucket when
// there are more amplitudes than bars, interpolated when fewer, and a flat
// row (zeros) when there are none.
func vcResample(w []float64, n int) []float32 {
	out := make([]float32, max(n, 0))
	if n <= 0 || len(w) == 0 {
		return out
	}
	if len(w) == 1 {
		for i := range out {
			out[i] = float32(w[0])
		}
		return out
	}
	if len(w) >= n {
		for i := range out {
			lo := i * len(w) / n
			hi := max((i+1)*len(w)/n, lo+1)
			var m float64
			for _, x := range w[lo:hi] {
				m = max(m, x)
			}
			out[i] = float32(m)
		}
		return out
	}
	for i := range out {
		f := float64(i) * float64(len(w)-1) / float64(max(n-1, 1))
		j := int(f)
		if j >= len(w)-1 {
			out[i] = float32(w[len(w)-1])
			continue
		}
		t := f - float64(j)
		out[i] = float32(w[j]*(1-t) + w[j+1]*t)
	}
	return out
}

// vcClock is a duration as m:ss: a length rounded (a heard voice is at
// least 0:01), an elapsed time counted down to the second it is in.
func vcClock(d time.Duration, elapsed bool) string {
	sec := int(d.Seconds())
	if !elapsed {
		sec = int(math.Round(d.Seconds()))
		if d > 0 && sec == 0 {
			sec = 1
		}
	}
	sec = max(sec, 0)
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
}

// vcWaveWidth is the waveform's width for a voice this long, as Telegram
// widens a longer note.
func vcWaveWidth(d time.Duration) float32 {
	w := vcWaveMinW + float32(d.Seconds())*4
	return min(max(w, vcWaveMinW), vcWaveMaxW)
}

type vcIconKey struct{}

// vcCapsule draws the capsule of message m. In the user's bubble its
// colours come from the bubble's foreground; on an assistant reply from
// the primary colour.
func (a *App) vcCapsule(c *ui.Context, p *theme.Palette, m *api.Message, v api.Voice, inBubble bool) {
	s := a.vcS()
	s.mu.Lock()
	stat := ""
	var pos, pdur time.Duration
	if s.id == m.ID {
		stat = s.stat
		if s.pl != nil {
			pos, pdur = s.pl.Position(), s.pl.Duration()
		}
	}
	known := s.durs[v.URL]
	failed := s.failed[v.URL]
	at := s.at
	s.mu.Unlock()

	dur := time.Duration(v.DurationMs) * time.Millisecond
	switch {
	case pdur > 0 && dur <= 0:
		dur = pdur
	case dur <= 0:
		dur = known
	}
	frac := 0.0
	switch {
	case stat == "loading":
		frac = at
	case stat != "" && pdur > 0:
		frac = min(max(float64(pos)/float64(pdur), 0), 1)
	}
	canPlay := !failed && vcCanPlay(v.Ext())

	var btnBg, btnFg, played, rest, label ui.Color
	if inBubble {
		fg := w3UserFg(p)
		btnBg, btnFg, played, rest, label = fg, p.ChatUserBg, fg, fg.Alpha(.38), fg.Alpha(.72)
	} else {
		btnBg, btnFg, played, rest, label = p.Primary, p.PrimaryForeground, p.Primary, p.MutedForeground.Alpha(.4), p.MutedForeground
	}
	if !canPlay {
		btnBg = btnBg.Alpha(.45)
	}

	ui.Row(c.Key("vc:" + m.ID)).Gap(9.75).AlignItems(ui.Center).Shrink(0).Children(func() {
		name := i18n.T("chat.voice.play", "Play")
		switch stat {
		case "playing":
			name = i18n.T("chat.voice.pause", "Pause")
		case "loading":
			name = i18n.T("common.loading", "Loading...")
		}
		btn := ui.ButtonBase(c).Size(vcButton, vcButton).Radius(vcButton / 2).Background(btnBg).
			Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Label(name).Disabled(!canPlay)
		if canPlay && btn.Pressed() {
			btn.Scale(.97, .97)
		}
		btn.Children(func() {
			kind, ic, sz := "play", vcIPlay, float32(16)
			switch stat {
			case "playing":
				kind, ic = "pause", vcIPause
			case "loading":
				kind, ic, sz = "load", luLoaderCircle, 18
			}
			ui.Box(c.Key(kind)).Size(sz, sz).Transition(ui.ElementTransition{Duration: vcMotion, Ease: hdcEaseOut,
				Enter: &ui.Motion{Opacity: 0, Scale: .9}}).Children(func() {
				e := ui.Icon(c, ic).Size(sz, sz).TextColor(btnFg)
				if kind == "play" {
					e.Margin(0, 0, 0, 1.5) // the triangle's optical centre
				}
				if kind == "load" {
					e.Spinning(msgSpinKey{}, vcSpin)
				}
			})
		})
		if canPlay && btn.Clicked() {
			a.vcToggle(m.ID, v)
		}

		w := vcWaveWidth(dur)
		n := int((w + vcBarGap) / (vcBarW + vcBarGap))
		amps := vcResample(v.Waveform, n)
		wave := ui.Row(c).Width(w).Height(vcWaveH).Gap(vcBarGap).AlignItems(ui.Center).Shrink(0)
		if canPlay {
			wave.Cursor(ui.CursorPointer)
		}
		cut := float32(frac) * float32(n)
		wave.Children(func() {
			for i, amp := range amps {
				col := rest
				if stat != "" && float32(i)+.5 <= cut {
					col = played
				}
				h := max(float32(vcBarMin), amp*vcWaveH)
				ui.Box(c).Width(vcBarW).Height(h).Radius(vcBarW / 2).Background(col).Shrink(0).
					Transition(ui.ElementTransition{Duration: vcMotion, Ease: hdcEaseOut, Colors: true})
			}
		})
		if canPlay {
			x, _, over := wave.PointerPosition()
			_, _, dragging := wave.Dragged()
			switch {
			case wave.Clicked() && over:
				a.vcSeek(m.ID, v, float64(x/w))
			case dragging && stat != "" && stat != "loading":
				a.vcSeek(m.ID, v, float64(min(max(x, 0), w)/w))
			}
		}

		txt := vcClock(dur, false)
		if stat == "playing" || stat == "paused" {
			txt = vcClock(pos, true)
		}
		ui.Text(c, txt).FontSize(textXs).LineHeight(lhXs).TextColor(label).FontFeatures("tnum").Unselectable().Shrink(0)
	})
	if stat == "playing" {
		c.After(vcTick)
	}
}
