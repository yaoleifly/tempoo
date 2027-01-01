package app

// qq2006_sound: original programmatically synthesized classic retro chime
// PCM sounds for the QQ 2006 skin (zero external copyrighted audio assets).

import (
	"math"
	"sync"

	"github.com/egoist/mygo/audio"
)

const qq2006SampleRate = 24000

var (
	qq2006SoundMu    sync.Mutex
	qq2006SoundCache = map[string]*audio.Sound{}
	// qq2006SoundPlay can be replaced in tests to observe sound calls without audio hardware.
	qq2006SoundPlay = qq2006PlayPCM
)

// qq2006SynthesizePCM generates a clean mono float32 PCM buffer for the named
// QQ 2006-style retro sound: "msg" (4-pulse classic pager beep), "cough"
// (double warm attention alert), "knock" (3 hollow wood knocks), "folder"
// (crisp UI click), or "nudge" (retro window-shake buzz).
func qq2006SynthesizePCM(name string) []float32 {
	const sr = qq2006SampleRate
	env := func(t, dur, attack, release float64) float64 {
		if t < 0 || t >= dur {
			return 0
		}
		g := 1.0
		if attack > 0 && t < attack {
			g = t / attack
		}
		if release > 0 && dur-t < release {
			g = min(g, (dur-t)/release)
		}
		return g
	}

	switch name {
	case "msg":
		// Classic "di-di-di-di" 4-pulse bright pager chime (~1960 Hz).
		const (
			pulses = 4
			onDur  = 0.044
			gapDur = 0.036
			step   = onDur + gapDur
			total  = pulses*step + 0.02
		)
		pcm := make([]float32, int(total*sr))
		for p := 0; p < pulses; p++ {
			t0 := float64(p) * step
			start := int(t0 * sr)
			end := min(len(pcm), int((t0+onDur)*sr))
			for i := start; i < end; i++ {
				lt := float64(i-start) / sr
				e := env(lt, onDur, 0.003, 0.008)
				// Fundamental + slight 2nd/3rd harmonic gives crisp retro piezo tone.
				s := math.Sin(2*math.Pi*1960*lt) + 0.22*math.Sin(2*math.Pi*3920*lt) + 0.08*math.Sin(2*math.Pi*5880*lt)
				pcm[i] = float32(s * e * 0.20)
			}
		}
		return pcm

	case "cough":
		// Two-beat warm low-mid attention alert.
		const total = 0.34
		pcm := make([]float32, int(total*sr))
		beats := []struct{ t0, dur, f0, f1 float64 }{
			{0.00, 0.095, 520, 360},
			{0.15, 0.125, 480, 310},
		}
		for _, b := range beats {
			start := int(b.t0 * sr)
			end := min(len(pcm), int((b.t0+b.dur)*sr))
			phase := 0.0
			for i := start; i < end; i++ {
				lt := float64(i-start) / sr
				f := b.f0 + (b.f1-b.f0)*(lt/b.dur)
				phase += 2 * math.Pi * f / sr
				e := env(lt, b.dur, 0.005, 0.03) * math.Exp(-lt*8)
				s := math.Sin(phase) + 0.35*math.Sin(2*phase)
				pcm[i] += float32(s * e * 0.28)
			}
		}
		return pcm

	case "knock":
		// Three crisp hollow door knocks ("dong-dong-dong").
		const total = 0.42
		pcm := make([]float32, int(total*sr))
		for k := 0; k < 3; k++ {
			t0 := float64(k) * 0.115
			dur := 0.075
			start := int(t0 * sr)
			end := min(len(pcm), int((t0+dur)*sr))
			phase := 0.0
			for i := start; i < end; i++ {
				lt := float64(i-start) / sr
				f := 420 - 170*(lt/dur)
				phase += 2 * math.Pi * f / sr
				e := env(lt, dur, 0.002, 0.015) * math.Exp(-lt*42)
				s := math.Sin(phase) + 0.3*math.Sin(2.7*phase)
				pcm[i] += float32(s * e * 0.34)
			}
		}
		return pcm

	case "nudge":
		// Classic rapid vibrating wobble alert for window nudge.
		const total = 0.36
		pcm := make([]float32, int(total*sr))
		phase := 0.0
		for i := range pcm {
			t := float64(i) / sr
			f := 620 + 180*math.Sin(2*math.Pi*28*t)
			phase += 2 * math.Pi * f / sr
			e := env(t, total, 0.006, 0.04) * (0.65 + 0.35*math.Sin(2*math.Pi*22*t))
			pcm[i] = float32(math.Sin(phase) * e * 0.22)
		}
		return pcm

	default: // "folder" UI tick
		const total = 0.022
		pcm := make([]float32, int(total*sr))
		for i := range pcm {
			t := float64(i) / sr
			e := env(t, total, 0.001, 0.008) * math.Exp(-t*140)
			s := math.Sin(2*math.Pi*1280*t) + 0.4*math.Sin(2*math.Pi*2560*t)
			pcm[i] = float32(s * e * 0.22)
		}
		return pcm
	}
}

func qq2006PlayPCM(name string) {
	qq2006SoundMu.Lock()
	snd := qq2006SoundCache[name]
	if snd == nil {
		if pcm := qq2006SynthesizePCM(name); len(pcm) > 0 {
			snd = audio.NewSound(qq2006SampleRate, 1, pcm)
			qq2006SoundCache[name] = snd
		}
	}
	qq2006SoundMu.Unlock()
	if snd != nil {
		snd.Play()
	}
}

// qq2006State keeps lightweight per-App QQ 2006 UI state (busy/mute toggle,
// local window-nudge animation timestamps) outside the shared App struct.
type qq2006AppState struct {
	busy       bool
	nudgeUntil int64 // unix ms
	nudgeSeed  string
}

var qq2006States = map[*App]*qq2006AppState{}

func (a *App) qq2006St() *qq2006AppState {
	s := qq2006States[a]
	if s == nil {
		s = &qq2006AppState{}
		qq2006States[a] = s
	}
	return s
}

// qq2006SoundsMuted reports whether QQ 2006 sound effects are silenced via
// the sidebar Busy toggle, the QQ 2006 settings switch, or global notification
// sound preference.
func (a *App) qq2006SoundsMuted() bool {
	if a == nil {
		return false
	}
	if a.qq2006St().busy {
		return true
	}
	if a.settingAt("themeConfig.qq2006Sounds") == false {
		return true
	}
	return !a.d1NotificationSoundEnabled()
}

// qq2006Sfx plays a synthesized QQ 2006 sound effect when the QQ 2006 skin is
// active (and not muted, unless force is true for explicit preview auditions).
func (a *App) qq2006Sfx(name string, force bool) {
	if a == nil || (!force && a.qq2006SoundsMuted()) {
		return
	}
	if qq2006SoundPlay != nil {
		qq2006SoundPlay(name)
	}
}
