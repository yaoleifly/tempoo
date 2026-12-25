package app

import (
	"crypto/sha1"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/audio"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// OnboardingOverlay.tsx, and App.tsx's first-launch gate and Space×7
// replay: the cinematic intro, an audio check, then a slowed looping video
// under "Alma", the subtitle and Start Now fading in over many seconds.

// The intro is short: Electron's took ~25s before Start Now even began to
// appear (title at 10s, a 15s button fade) and could only be hurried by
// pressing Space, which nobody knew. Now Start Now is there in ~5s, and
// Esc or Skip leaves at any point.
const (
	cvOnbTitleDelay    = 1500 * time.Millisecond
	cvOnbTitleFade     = 2 * time.Second
	cvOnbSubtitleAfter = 500 * time.Millisecond
	cvOnbSubtitleFade  = 1500 * time.Millisecond
	cvOnbButtonFade    = time.Second
	cvOnbButtonAfter   = 0
	cvOnbExit          = 900 * time.Millisecond
	cvOnbAudioFade     = 900 * time.Millisecond
	cvOnbMuteDelay     = time.Second
	cvOnbMuteFade      = 1500 * time.Millisecond
	cvOnbRootFade      = 800 * time.Millisecond // leaving is quick: no 2s wait after Start Now
	cvMainFade         = 700 * time.Millisecond // the main wrapper's duration-700
)

const (
	cvOnbVideoURL = ""
	cvOnbAudioURL = ""
	cvBrandTitle  = "Tempoo"
	cvBrandSub    = "Your AI, fast and unified."
	cvLaunchedKey = "tempoo.hasLaunchedBefore"
)

// cvOnboardingAuto is whether the first-launch gate may show the
// cinematic: tests seed onboarding.dismissed, and must not have it cover
// another file's shots if they don't. cvOnbMedia is whether it fetches
// and plays the video and music (the shots compare the chrome alone).
var (
	cvOnboardingAuto = func() bool { return !testing.Testing() }
	cvOnbMedia       = func() bool { return !testing.Testing() }
)

// cvOnboarding is the overlay's state.
type cvOnboarding struct {
	visible  bool
	decided  bool // the first-launch gate ran
	check    int  // 0 pending, 1 with-sound, 2 muted
	chosenAt time.Time
	// m2Refocus: the choice button is gone; the focus goes to the overlay
	// (the page's body in Electron), not to the next button (the mute
	// toggle, which Space would then press).
	m2Refocus bool

	title, subtitle, button bool
	titleAt, subtitleAt     time.Time
	muteShown               bool
	muted                   bool
	exiting                 bool
	exitAt                  time.Time

	video     *ui.VideoPlayer
	music     *audio.Player
	mediaLoad bool
}

// cvSpaceCount is App.tsx's spacePressCount.
type cvSpaceCount struct {
	n    int
	last time.Time
}

// cvSpaceRepeat is the gap under which a Space is taken for the key's
// auto-repeat (event.repeat), which resets the count: mygo's shortcuts do
// not carry the repeat flag.
const cvSpaceRepeat = 60 * time.Millisecond

// cvShowOnboarding is the Space×7 replay (and the first launch): the
// overlay from its audio check, the main window hidden behind it.
func (a *App) cvShowOnboarding() {
	st := a.cvApp()
	st.onb.stopMedia()
	st.onb = cvOnboarding{visible: true, decided: true}
	st.mainShown = false
	st.space = cvSpaceCount{}
	a.cgRevealHide() // cg_reveal.go: hideAllImmediately
	if a.win != nil {
		a.win.Invalidate()
	}
}

// cvOnboardingGate is loadOnboardingState: once settings are loaded, the
// cinematic plays unless onboarding.dismissed or the local
// hasLaunchedBefore mirror says this isn't the first launch.
func (a *App) cvOnboardingGate() {
	st := a.cvApp()
	if st.onb.decided || a.settingsTree == nil {
		return
	}
	st.onb.decided = true
	if !cvOnboardingAuto() {
		return
	}
	launched, _ := cvLocalGet(cvLaunchedKey)
	dismissed := false
	if o, ok := a.settingsTree["onboarding"].(map[string]any); ok {
		dismissed = truthy(o["dismissed"])
	}
	if dismissed || launched == "true" {
		if a.c3OnbPermFollows() { // c3_onboarding.go: not launched before until Permissions is done
			return
		}
		cvLocalSet(cvLaunchedKey, "true")
		a.frRevealStartFast() // fr_reveal.go: startReveal(true)
		return
	}
	a.cvShowOnboarding()
}

// cvSpaceShortcut counts Space presses outside text fields: the seventh
// within 1.5s of the one before replays the onboarding.
func (a *App) cvSpaceShortcut(c *ui.Context) {
	st := a.cvApp()
	// Not while the intro shows, nor where Space types: a terminal, the remote screen and the
	// simulator take text (TextCaret), and asking for the shortcut there
	// would take each Space's key from them, so seven spaces typed into a
	// herdr pane played the intro over the window (X: @Orz_C). Electron's
	// keydown skipped its inputs and textareas, xterm's among them.
	if st.onb.visible || c.TextFocused() {
		st.space = cvSpaceCount{}
		return
	}
	if !c.Shortcut(0, ui.KeySpace) {
		return
	}
	now := c.Now()
	gap := now.Sub(st.space.last)
	switch {
	case !st.space.last.IsZero() && gap < cvSpaceRepeat:
		st.space = cvSpaceCount{last: now}
		return
	case gap > 1500*time.Millisecond:
		st.space.n = 0
	}
	st.space.n++
	st.space.last = now
	if st.space.n >= 7 {
		a.cvShowOnboarding()
	}
}

// cvOnbChoose is handleAudioCheckChoice.
func (a *App) cvOnbChoose(c *ui.Context, withSound bool) {
	o := &a.cvApp().onb
	o.check = 2
	if withSound {
		o.check = 1
	}
	o.muted = !withSound
	o.chosenAt = c.Now()
	o.m2Refocus = true
	if cvOnbMedia() {
		a.cvOnbLoadMedia()
	}
}

// cvOnbStart is handleStart (and Skip/Esc): the overlay fades over 0.8s
// while the main window comes back, the music fades, and after 0.9s
// onboarding is done.
func (a *App) cvOnbStart(c *ui.Context) {
	st := a.cvApp()
	o := &st.onb
	if o.exiting {
		return
	}
	o.exiting, o.exitAt = true, c.Now()
	st.mainShown = true // onBeginReveal
}

// cvOnbComplete is handleOnboardingComplete.
func (a *App) cvOnbComplete() {
	st := a.cvApp()
	st.onb.stopMedia()
	st.onb.visible = false
	perm := a.c3OnbPermFollows() // c3_onboarding.go: Permissions first, then launched + reveal
	if !perm {
		cvLocalSet(cvLaunchedKey, "true")
	}
	st.mainShown = true
	if !perm {
		a.cgRevealStart() // cg_reveal.go: startReveal()
	}
	if a.settingsTree == nil {
		return
	}
	o, _ := a.settingsTree["onboarding"].(map[string]any)
	next := map[string]any{}
	for k, v := range o {
		next[k] = v
	}
	next["dismissed"] = true
	a.settingsTree["onboarding"] = next
	if cl := a.client; cl != nil {
		go func() { _ = cl.UpdateSettings(a.ctx, map[string]any{"onboarding": next}) }()
	}
}

func (o *cvOnboarding) stopMedia() {
	if o.music != nil {
		o.music.Close()
		o.music = nil
	}
	if o.video != nil {
		o.video.Close()
		o.video = nil
	}
}

// ---- media ----

var cvMediaMu sync.Mutex

// cvMediaFile fetches url once into the cache, and returns its path.
func cvMediaFile(url string) (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	sum := sha1.Sum([]byte(url))
	p := filepath.Join(dir, "alma", "media", hex.EncodeToString(sum[:8])+path.Ext(url))
	cvMediaMu.Lock()
	defer cvMediaMu.Unlock()
	if fi, err := os.Stat(p); err == nil && fi.Size() > 0 {
		return p, nil
	}
	resp, err := http.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", os.ErrNotExist
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	tmp := p + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		os.Remove(tmp)
		return "", err
	}
	f.Close()
	return p, os.Rename(tmp, p)
}

// cvOnbLoadMedia fetches and opens the video (playbackRate 0.3, looping)
// and the music (looping at volume 0.8, playing unless muted).
func (a *App) cvOnbLoadMedia() {
	o := &a.cvApp().onb
	if o.mediaLoad || (cvOnbVideoURL == "" && cvOnbAudioURL == "") {
		return
	}
	o.mediaLoad = true
	go func() {
		p, err := cvMediaFile(cvOnbVideoURL)
		if err != nil {
			return
		}
		d, err := cvOpenVideo(p, 0.3)
		if err != nil {
			return
		}
		vp, err := ui.NewVideoPlayer(d)
		if err != nil {
			return
		}
		a.update(func() {
			if !o.visible || o.video != nil {
				vp.Close()
				return
			}
			o.video = vp.SetLoop(true)
			vp.Play()
		})
	}()
	go func() {
		p, err := cvMediaFile(cvOnbAudioURL)
		if err != nil {
			return
		}
		d, err := cvOpenAudio(p)
		if err != nil {
			return
		}
		pl := audio.NewPlayer(d).SetLoop(true).SetVolume(0.8)
		a.update(func() {
			if !o.visible || o.music != nil {
				pl.Close()
				return
			}
			o.music = pl
			if !o.muted && !o.exiting {
				pl.Play()
			}
		})
	}()
}

// ---- view ----

type (
	cvOnbRootKey  struct{}
	cvOnbTitleKey struct{}
	cvOnbSubKey   struct{}
	cvOnbBtnKey   struct{}
	cvOnbMuteKey  struct{}
	cvOnbHoverKey struct{}
	cvOnbIconKey  struct{}
	cvMainKey     struct{}
)

var cvaiHeadphones15 = lucideStroke(`<path d="M3 14h3a2 2 0 0 1 2 2v3a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-7a9 9 0 0 1 18 0v7a2 2 0 0 1-2 2h-1a2 2 0 0 1-2-2v-3a2 2 0 0 1 2-2h3"></path>`, "1.5")

// cvMainCover is the main wrapper's opacity (transition-opacity
// duration-700 ease-in-out): the window's bg-background over the main
// view, as clear as the view is shown.
func (a *App) cvMainCover(c *ui.Context, p *theme.Palette) {
	st := a.cvApp()
	target := float32(1)
	if !st.mainShown {
		target = 0
	}
	cover := ui.Box(c.Key("cv-main-cover")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough()
	v := cover.AnimateWith(cvMainKey{}, target, cvMainFade, twEaseInOut)
	if v >= 1 {
		return
	}
	ui.Overlay(c, func() {
		ui.Box(c.Key("cv-main-cover-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Background).Opacity(1 - v).PassThrough()
	})
}

// cvOnboardingOverlay draws the overlay while visible.
func (a *App) cvOnboardingOverlay(c *ui.Context) {
	st := a.cvApp()
	o := &st.onb
	if !o.visible {
		return
	}
	now := c.Now()
	// The timers.
	if o.check != 0 {
		if !o.muteShown {
			if at := o.chosenAt.Add(cvOnbMuteDelay); now.Before(at) {
				c.After(at.Sub(now))
			} else {
				o.muteShown = true
			}
		}
		if !o.title {
			if at := o.chosenAt.Add(cvOnbTitleDelay); now.Before(at) {
				c.After(at.Sub(now))
			} else {
				o.title, o.titleAt = true, now
			}
		}
	}
	if o.title && !o.subtitle {
		if at := o.titleAt.Add(cvOnbTitleFade + cvOnbSubtitleAfter); now.Before(at) {
			c.After(at.Sub(now))
		} else {
			o.subtitle, o.subtitleAt = true, now
		}
	}
	if o.subtitle && !o.button {
		if at := o.subtitleAt.Add(cvOnbSubtitleFade + cvOnbButtonAfter); now.Before(at) {
			c.After(at.Sub(now))
		} else {
			o.button = true
		}
	}
	if o.exiting {
		if at := o.exitAt.Add(cvOnbExit); now.Before(at) {
			c.After(at.Sub(now))
		} else {
			a.cvOnbComplete()
			return
		}
		// fadeOutAudio: the volume down to 0 over the exit, linearly.
		if o.music != nil && !o.muted {
			k := float64(now.Sub(o.exitAt)) / float64(cvOnbAudioFade)
			o.music.SetVolume(0.8 * max(0, 1-k))
		}
	}

	ui.Overlay(c, func() {
		root := ui.Box(c.Key("cv-onboarding")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(ui.RGBA(0, 0, 0, 1)).Clip()
		if !o.exiting {
			root.Modal()
		}
		if o.m2Refocus && o.check != 0 { // m2
			root.Focusable().FocusRing(false).Focus()
			o.m2Refocus = false
		}
		target := float32(1)
		if o.exiting {
			target = 0
		}
		if v := root.AnimateWith(cvOnbRootKey{}, target, cvOnbRootFade, twDefault); v < 1 {
			root.Opacity(v)
		}
		// Esc skips the whole intro, from the audio check on.
		if !o.exiting && root.OverlayShortcut(0, ui.KeyEscape) {
			a.cvOnbStart(c)
		}
		// The window's Space: the next stage, at once.
		if !o.exiting && root.OverlayShortcut(0, ui.KeySpace) {
			switch {
			case !o.title:
				o.title, o.titleAt = true, now
			case !o.subtitle:
				o.subtitle, o.subtitleAt = true, now
			case !o.button:
				o.button = true
			}
		}
		root.Children(func() {
			if o.check != 0 && o.video != nil {
				ui.Video(c, o.video).Absolute().Left(0).Top(0).Right(0).Bottom(0).Fit(ui.Cover)
			}
			// bg-gradient-to-b from-black/35 via-black/35 to-black/55.
			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().Draw(func(pt *ui.Painter, r ui.Rect) {
				pt.FillGradient(r, ui.LinearGradient{From: ui.RGBA(0, 0, 0, 0.35), To: ui.RGBA(0, 0, 0, 0.55), Angle: 180, Start: 0.5, End: 1}, 0)
			})
			if o.check == 0 {
				a.cvOnbAudioCheck(c)
			} else {
				a.cvOnbMain(c, o)
			}
			if !o.exiting {
				a.cvOnbSkip(c)
			}
		})
	})
}

type cvOnbSkipKey struct{}

// cvOnbSkip is the Skip link, bottom right from the first frame: the intro
// is never a gate.
func (a *App) cvOnbSkip(c *ui.Context) {
	label := i18n.T("onboarding.skip", "Skip")
	b := ui.ButtonBase(c.Key("cv-onb-skip")).Absolute().Right(19.5).Bottom(19.5).Padding(4.875, 13).Radius(999).Label(label)
	fg := ui.RGBA(255, 255, 255, 0.55)
	if b.Hovered() {
		fg = ui.RGBA(255, 255, 255, 0.9)
	}
	fg = fadeColor(b, cvOnbSkipKey{}, fg, hoverDuration)
	if b.Clicked() {
		a.cvOnbStart(c)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(fg)
	})
}

// cvSerifShadowText is text with CSS's drop-shadow(x y blur color): a
// blurred copy of its glyphs under it.
func cvSerifShadowText(c *ui.Context, s string, size, lh float32, weight int, fg ui.Color, shadows ...[4]float32) ui.Element {
	box := ui.Box(c)
	box.Children(func() {
		for _, sh := range shadows {
			ui.Text(c, s).Font(theme.FontSerif).FontSize(size).FontWeight(weight).LineHeight(lh/size).TextAlign(ui.Center).
				TextColor(ui.RGBA(0, 0, 0, sh[3]*float32(fg.A)/255)).Absolute().Left(0).Top(0).Right(0).Translate(0, sh[0]).Blur(sh[1]).PassThrough()
		}
		// m2: absolute children paint after in-flow ones, so the in-flow copy
		// only sizes the box and the foreground paints last, over the shadows.
		ui.Text(c, s).Font(theme.FontSerif).FontSize(size).FontWeight(weight).LineHeight(lh / size).TextAlign(ui.Center).TextColor(ui.RGBA(0, 0, 0, 0))
		ui.Text(c, s).Font(theme.FontSerif).FontSize(size).FontWeight(weight).LineHeight(lh / size).TextAlign(ui.Center).TextColor(fg).Absolute().Left(0).Top(0).Right(0).PassThrough()
	})
	return box
}

// cvOnbPulse is animate-pulse's cubic-bezier(.4,0,.6,1).
var cvOnbPulse = ui.CubicBezier(.4, 0, .6, 1)

// cvOnbAudioCheck is the Audio Check Screen.
func (a *App) cvOnbAudioCheck(c *ui.Context) {
	white := func(al float32) ui.Color { return ui.RGBA(255, 255, 255, al) }
	ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		ui.Column(c).AlignItems(ui.Center).Gap(26).Padding(0, 19.5).Children(func() {
			// The icon: a pulsing bg-white/10 blur-2xl glow behind a 128px
			// ring of white/20 over bg-white/5 backdrop-blur-sm.
			ui.Box(c).Width(104).Height(104).Children(func() {
				glow := ui.Box(c.Key("cv-onb-glow")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Radius(52).Background(white(0.1)).Blur(32.5).PassThrough()
				// animate-pulse: opacity 1 → .5 → 1 over 2s, cubic-bezier(.4,0,.6,1),
				// as it paints (no build a frame).
				t := glow.PaintLoop("pulse", 2*time.Second, ui.Linear)
				glow.PaintAlpha(func(p *ui.Painter) float32 {
					k := t(p) * 2
					if k > 1 {
						k = 2 - k
					}
					return 1 - 0.5*cvOnbPulse(k)
				})
				ring := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Radius(52).Border(1, white(0.2)).Justify(ui.Center).AlignItems(ui.Center)
				frost(ring, true, 8, white(0.05)) // backdrop-blur-sm: 8px
				ring.Children(func() {
					ui.Icon(c, cvaiHeadphones15).Size(45.5, 45.5).TextColor(white(0.9))
				})
			})
			ui.Column(c).AlignItems(ui.Center).Gap(9.75).Children(func() {
				cvSerifShadowText(c, i18n.T("onboarding.audioCheck.title", "Ready to Experience?"), 19.5, 26, 500, white(0.95),
					[4]float32{8.125, 3.25, 0, 0.04}, [4]float32{3.25, 1.22, 0, 0.1})
				ui.Text(c, i18n.T("onboarding.audioCheck.description", "This experience includes ambient music and visuals. Are you in an environment where you can play sound, or do you have headphones on?")).
					FontSize(13).LineHeight(1.5).TextAlign(ui.Center).TextColor(white(0.6)).MaxWidth(364)
			})
			ui.Row(c).Gap(13).Children(func() {
				a.cvOnbCheckButton(c, "with", cvaiVolume2, i18n.T("onboarding.audioCheck.withSound", "Play with Sound"), true)
				a.cvOnbCheckButton(c, "muted", cvaiVolumeOff, i18n.T("onboarding.audioCheck.muted", "Continue Silently"), false)
			})
		})
	})
}

// cvOnbCheckButton is one of the two audio-check choices: min-w-[200px]
// rounded-full px-6 py-3.5 gap-3 text-sm font-medium backdrop-blur-sm,
// colors and border moving over 300ms, the icon growing 110% on hover.
// m2: min-w-[200px] is CSS px, not rem-scaled (was 162.5).
func (a *App) cvOnbCheckButton(c *ui.Context, key string, icon *ui.SVG, label string, primary bool) {
	b := ui.ButtonBase(c.Key("cv-onb-"+key)).MinWidth(200).Padding(11.375, 19.5).Radius(999).Gap(9.75).Justify(ui.Center).AlignItems(ui.Center).Label(label)
	h := b.Hovered()
	var bg, border, fg ui.Color
	switch {
	case primary && h:
		bg, border, fg = ui.RGBA(255, 255, 255, 0.2), ui.RGBA(255, 255, 255, 0.5), ui.RGBA(255, 255, 255, 1)
	case primary:
		bg, border, fg = ui.RGBA(255, 255, 255, 0.1), ui.RGBA(255, 255, 255, 0.3), ui.RGBA(255, 255, 255, 1)
	case h:
		bg, border, fg = ui.RGBA(255, 255, 255, 0.1), ui.RGBA(255, 255, 255, 0.3), ui.RGBA(255, 255, 255, 0.9)
	default:
		bg, border, fg = ui.RGBA(255, 255, 255, 0.05), ui.RGBA(255, 255, 255, 0.2), ui.RGBA(255, 255, 255, 0.7)
	}
	frost(b, true, 8, bg) // backdrop-blur-sm: 8px
	b.Border(1, border).Transition(colorFade(300 * time.Millisecond))
	fg = fadeColor(b, cvOnbHoverKey{}, fg, 300*time.Millisecond)
	if b.Clicked() {
		a.cvOnbChoose(c, primary)
	}
	b.Children(func() {
		ic := ui.Icon(c, icon).Size(16.25, 16.25).TextColor(fg)
		sc := float32(1)
		if h {
			sc = 1.1
		}
		sc = fadeValue(ic, cvOnbIconKey{}, sc, hoverDuration)
		ic.Scale(sc, sc)
		ui.Text(c, label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(fg)
	})
}

// cvOnbMain is the Main Content: the title and subtitle centred, Start
// Now below the middle, the mute toggle top right.
func (a *App) cvOnbMain(c *ui.Context, o *cvOnboarding) {
	ww, wh := c.Size()
	colW := min(ww, 624)
	left := (ww - colW) / 2
	shadow := [4]float32{8.125, 14.22, 0, 0.45}
	// The title block: absolute inset-x-0 top-1/2 -translate-y-1/2 px-6
	// flex-col items-center gap-4, in the max-w-3xl px-6 column.
	block := ui.Column(c.Key("cv-onb-block")).Absolute().Left(left+19.5).Width(colW-39).Top(0).Padding(0, 19.5).Gap(13).AlignItems(ui.Center).PassThrough()
	block.Translate(0, wh/2-block.Bounds().H/2)
	block.Children(func() {
		tv := float32(0)
		if o.title {
			tv = 1
		}
		t := cvSerifShadowText(c.Key("cv-onb-title"), cvBrandTitle, 58.5, 58.5, 500, ui.RGBA(255, 255, 255, 1), shadow)
		if v := t.AnimateWith(cvOnbTitleKey{}, tv, cvOnbTitleFade, twEaseOut); v < 1 {
			t.Opacity(v)
		}
		sv := float32(0)
		if o.subtitle {
			sv = 1
		}
		s := cvSerifShadowText(c.Key("cv-onb-sub"), cvBrandSub, 16.25, 16.25*1.625, 400, ui.RGBA(255, 255, 255, 0.8), shadow).MaxWidth(546)
		if v := s.AnimateWith(cvOnbSubKey{}, sv, cvOnbSubtitleFade, twEaseOut); v < 1 {
			s.Opacity(v)
		}
	})
	// Start Now: top-1/2, mt-32, in a min-h-[64px] row (m2: CSS px, was 52).
	ui.Row(c).Absolute().Left(left + 19.5).Width(colW - 39).Top(wh/2 + 104).MinHeight(64).Justify(ui.Center).AlignItems(ui.Center).PassThrough().Children(func() {
		label := "Start Now"
		b := ui.ButtonBase(c.Key("cv-onb-start")).Padding(8.125, 26).Radius(999).Label(label)
		bv := float32(0)
		if o.button {
			bv = 1
		}
		v := b.AnimateWith(cvOnbBtnKey{}, bv, cvOnbButtonFade, twEaseOut)
		if v < 1 {
			b.Opacity(v)
		}
		// disabled={!buttonVisible}, which the TSX button doesn't dim: it is
		// only made Disabled (mygo's half opacity) once fully faded out.
		b.Disabled(!o.button && v <= 0)
		if !o.button {
			b.PassThrough()
		}
		h := b.Hovered() && o.button
		bg, border := ui.RGBA(255, 255, 255, 0.1), ui.RGBA(255, 255, 255, 0.4)
		if h {
			bg, border = ui.RGBA(255, 255, 255, 0.2), ui.RGBA(255, 255, 255, 0.6)
		}
		frost(b, !o.exiting, 8, bg) // backdrop-blur-sm: 8px
		b.Border(1, border).Transition(colorFade(300 * time.Millisecond))
		if b.Clicked() && o.button && !o.exiting {
			a.cvOnbStart(c)
		}
		b.Children(func() {
			ui.Text(c, label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).LetterSpacing(0.025 * textSm).TextColor(ui.RGBA(255, 255, 255, 1))
		})
	})
	// The mute toggle: absolute top-6 right-6 rounded-full border-white/40
	// bg-black/40 p-1.5, opacity-90 a second after the choice (1.5s).
	m := ui.ButtonBase(c.Key("cv-onb-mute")).Absolute().Top(19.5).Right(19.5).Padding(4.875).Radius(999).Border(1, ui.RGBA(255, 255, 255, 0.4)).
		Label("Toggle sound")
	mv := float32(0)
	if o.muteShown {
		mv = 0.9
	}
	m.Opacity(m.AnimateWith(cvOnbMuteKey{}, mv, cvOnbMuteFade, twDefault))
	bg := ui.RGBA(0, 0, 0, 0.4)
	if m.Hovered() {
		bg = ui.RGBA(255, 255, 255, 0.1)
	}
	m.Background(bg).Transition(colorFade(cvOnbMuteFade))
	if m.Clicked() {
		o.muted = !o.muted
		if o.music != nil {
			if o.muted {
				o.music.Pause()
			} else {
				o.music.SetVolume(0.8)
				o.music.Play()
			}
		}
	}
	m.Children(func() {
		icon := cvaiVolume2
		if o.muted {
			icon = cvaiVolumeX
		}
		ui.Icon(c, icon).Size(11.375, 11.375).TextColor(ui.RGBA(255, 255, 255, 1))
	})
}

// cvAppOverlays is the window-wide layers this file family owns, over the
// main view and its menus: the main wrapper's fade, the updater dialog,
// the snowfall (z-[200]) and, over all, the onboarding cinematic. It also
// runs the update checks, the first-launch gate, the Space×7 replay and
// the Christmas music.
func (a *App) cvAppOverlays(c *ui.Context, p *theme.Palette) {
	if a.rc.parent != nil { // updates, onboarding: this computer's (rc_host.go)
		// This computer's launch gate, while another computer's chat
		// shows from launch: its own window reveals at once when the
		// user switches back, not after frRevealBootGrace.
		a.rc.parent.cvOnboardingGate()
		a.cvMainCover(c, p)
		// The parent's View doesn't run while a remote chat shows, so its
		// Software Update dialog draws here, over the remote chat.
		a.rc.parent.cvUpdaterDialog(c, p)
		return
	}
	st := a.cvApp()
	if !st.started {
		st.started = true
		a.cvUpdaterStart()
	}
	a.cvOnboardingGate()
	a.cvSpaceShortcut(c)
	a.cvXmasMusic()
	a.cvMainCover(c, p)
	a.cvUpdaterDialog(c, p)
	a.cvSnowfall(c, p)
	a.cvOnboardingOverlay(c)
}
