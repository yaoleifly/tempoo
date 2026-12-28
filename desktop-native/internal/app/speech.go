package app

import (
	"context"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Speech input: SpeechInputAction (src/components/SpeechInputAction.tsx)
// in the composer toolbar, shown while settings.whisper.enabled. A click
// (or keybindings.toggleWhisper) asks for the microphone, loads the
// settings.whisper.model Whisper model, and records with a SoundWave of
// the input level beside a MicOff button; the next click stops, shows a
// spinner while Whisper transcribes (settings.whisper.language), and
// appends the text to the composer's draft with a space. Errors (model
// not downloaded, microphone denied, no audio, Whisper's own) turn the
// mic destructive and become its tooltip until the next start.

const (
	spIdle = iota
	spInitializing
	spRecording
	spProcessing
)

type spState struct {
	phase   int
	pending bool // a start is asking for permission (the mic stays idle, as in Electron)
	err     string
	gen     int    // bumped by every start and cancel: late answers of older ones are dropped
	key     string // the composer the recording is for
	src     spSource
	stopCtx func() bool
	tr      spTranscriber
	cloud   bool // this recording goes to the cloud speech provider (spCloud)

	tip     cvTip // the Radix tooltip over the mic
	tipShut bool  // closed by a press, until the pointer leaves (Radix)

	mu         sync.Mutex // the recording, written by the source's goroutine
	captureGen int        // only this start may append samples, zero after release
	pcm        []float32
	tail       [spLevelWindow]float32 // the latest samples, a ring at tailAt
	at         int
}

func init() {
	palHooks["toggle-whisper"] = func(a *App) { a.spShortcut() }
}

// spSettings are settings.whisper's model and language.
func (a *App) spSettings() (model, lang string) {
	model, _ = a.settingAt("whisper.model").(string)
	lang, _ = a.settingAt("whisper.language").(string)
	if model == "" {
		model = "base"
	}
	if lang == "" {
		lang = "auto"
	}
	return model, lang
}

// spCloud reports whether Settings → Speech Input picks a cloud provider with
// its key set (whisper.provider, speechProviders.<id>.apiKey; OpenAI
// Compatible: its baseUrl): the server transcribes then (POST
// /api/speech/transcribe), with no model to load.
func (a *App) spCloud() bool {
	id, _ := a.settingAt("whisper.provider").(string)
	if !speechSTTProvider(id) {
		return false
	}
	key, _ := a.settingAt("speechProviders." + id + "." + speechReadyField(id)).(string)
	return strings.TrimSpace(key) != ""
}

// spBusy is the action's disabled prop: isStreaming || isSubmitting.
func (a *App) spBusy(key string) bool {
	return (key != "" && a.generating[key]) || a.cmp.submitting
}

// spShortcut is the app:toggleWhisper listener. A recording that runs,
// in this thread or one left behind, stops whatever this thread is doing.
func (a *App) spShortcut() {
	st := &a.sp
	if !truthy(a.settingAt("whisper.enabled")) || st.phase != spRecording && a.spBusy(a.current) || st.phase == spInitializing || st.phase == spProcessing {
		return
	}
	a.spToggle(a.current)
}

// spAway reports whether a recording (or its start or transcription)
// runs for a composer other than key's.
func (a *App) spAway(key string) bool {
	st := &a.sp
	return (st.phase != spIdle || st.pending) && st.key != key
}

// spRecordingIn reports whether the dictation running belongs to thread
// id: the sidebar marks its row while it records or transcribes.
func (a *App) spRecordingIn(id string) bool {
	st := &a.sp
	return id != "" && st.key == id && (st.phase == spRecording || st.phase == spProcessing)
}

// spRowMic is the sidebar row's mark for spRecordingIn: the mic in the
// destructive red the composer's recording mic has.
func spRowMic(c *ui.Context, p *theme.Palette, size float32) sbInk {
	b := ui.Box(c.Key("dictating")).Shrink(0).Tooltip(i18n.T("sidebar.dictating", "Dictating into this thread"))
	b.Children(func() {
		ui.Icon(c, cmpMic).Size(size, size).TextColor(p.Destructive)
	})
	return sbInk{b, p.Destructive}
}

// spOwnerTitle names the thread a recording runs for.
func (a *App) spOwnerTitle() string {
	if k := a.sp.key; k != "" {
		if t := a.threadByID(k); t != nil && strings.TrimSpace(t.Title) != "" {
			return t.Title
		}
	}
	return i18n.T("chat.newChat", "New Chat")
}

// spTextKey takes keybindings.toggleWhisper in the composer's text area:
// a focused editor takes Cmd+Shift+V as paste before window shortcuts see
// it, while Electron's window keydown listener runs first.
func (a *App) spTextKey(k ui.TextKey) bool {
	if !truthy(a.settingAt("whisper.enabled")) {
		return false
	}
	v, ok := a.palBinding("toggleWhisper")
	if !ok {
		return false
	}
	mods, key, ok := kbSParse(v)
	if !ok || k.Mods != mods || k.Key != key {
		return false
	}
	a.spShortcut()
	a.update(func() {})
	return true
}

func (a *App) spToggle(key string) {
	if a.sp.phase == spRecording {
		a.spStop()
	} else {
		a.spStart(key)
	}
}

// spFail ends the attempt gen with err shown, unless a newer one began.
func (a *App) spFail(gen int, err string) {
	a.update(func() {
		if a.sp.gen != gen {
			return
		}
		a.sp.phase, a.sp.pending, a.sp.err = spIdle, false, err
	})
}

// spStart is startRecording: permission, initializeWhisper, then the
// recorder.
func (a *App) spStart(key string) {
	st := &a.sp
	if st.pending || st.phase != spIdle || a.client == nil {
		return
	}
	a.vcStop() // vc_voice.go: dictation stops a voice capsule
	st.err = ""
	st.gen++
	st.pending = true
	st.key = key
	gen := st.gen
	st.mu.Lock()
	st.captureGen = gen
	st.pcm, st.at = st.pcm[:0], 0
	clear(st.tail[:])
	st.mu.Unlock()
	client := a.client
	model, _ := a.spSettings()
	cloud := a.spCloud()
	st.cloud = cloud
	if st.tr == nil && !cloud {
		st.tr = spNewTranscriber(a.ctx)
	}
	tr := st.tr
	go func() {
		// request-microphone-permission.
		switch spMicAccess() {
		case "denied", "restricted":
			a.spFail(gen, spMicDeniedText())
			spOpenMicSettings()
			return
		case "granted":
		default:
			answer := make(chan bool, 1)
			spRequestMic(func(ok bool) { answer <- ok })
			if !<-answer {
				a.spFail(gen, i18n.T("speech.microphonePermissionRequired", "Microphone permission is required for voice input."))
				return
			}
		}
		// initializeWhisper: the spinner while the model loads.
		a.update(func() {
			if a.sp.gen == gen {
				a.sp.phase = spInitializing
			}
		})
		if !cloud {
			status, err := client.SpeechStatus(a.ctx)
			if err != nil {
				a.spFail(gen, err.Error())
				return
			}
			if !slices.Contains(status.DownloadedModels, model) {
				a.spFail(gen, i18n.T("speech.modelNotDownloaded", "Speech model not downloaded. Go to Settings > Speech to download."))
				return
			}
			if err := tr.Init(spModelPath(status.ModelsDir, model)); err != nil {
				a.spFail(gen, err.Error())
				return
			}
		}
		src, err := spOpenSource(func(s []float32) {
			st.mu.Lock()
			defer st.mu.Unlock()
			if st.captureGen != gen {
				return // a late input from a stopped or canceled recording
			}
			st.pcm = append(st.pcm, s...)
			for _, v := range s {
				st.tail[st.at] = v
				st.at = (st.at + 1) % spLevelWindow
			}
		})
		if err != nil {
			msg := err.Error()
			if spMicDenied(err) {
				msg = spMicDeniedText()
			}
			a.spFail(gen, msg)
			return
		}
		a.update(func() {
			if a.sp.gen != gen {
				spCloseSource(src)
				return
			}
			a.sp.phase, a.sp.pending, a.sp.src = spRecording, false, src
			a.sp.stopCtx = context.AfterFunc(a.ctx, src.Close)
		})
	}()
}

// Close waits for a switch to a plain input. In a browser that switch
// can be waiting for a promise that needs this UI callback to return.
func spCloseSource(src spSource) {
	if webBuild {
		go src.Close()
		return
	}
	src.Close()
}

// spRelease detaches the recording before the device can deliver more
// frames, even if the next recording starts while Close is still running.
func (a *App) spRelease() []float32 {
	st := &a.sp
	st.mu.Lock()
	pcm := st.pcm
	st.pcm, st.captureGen = nil, 0
	st.mu.Unlock()
	if st.src != nil {
		st.stopCtx()
		spCloseSource(st.src)
		st.src, st.stopCtx = nil, nil
	}
	return pcm
}

// spStop is stopRecording: transcribe, then onTranscript.
func (a *App) spStop() {
	st := &a.sp
	if st.phase != spRecording {
		return
	}
	pcm := a.spRelease()
	st.phase = spProcessing
	gen, key, tr, cloud, client := st.gen, st.key, st.tr, st.cloud, a.client
	_, lang := a.spSettings()
	go func() {
		if len(pcm) == 0 {
			a.spFail(gen, i18n.T("speech.noAudioData", "No audio data captured"))
			return
		}
		if spSilent(pcm) {
			// Nothing but zeros from the microphone: say so here, rather
			// than send silence and have nothing come back.
			a.spFail(gen, i18n.T("speech.noSound", "The microphone sent only silence. Check the input device in your sound settings."))
			return
		}
		wav := spWAV(spResample(pcm, spRate, spWhisperRate), spWhisperRate)
		var text string
		var err error
		if cloud {
			var out *api.SpeechTranscript
			if out, err = client.SpeechTranscribe(a.ctx, wav, lang); err == nil {
				text = strings.TrimSpace(out.Text)
			}
		} else {
			text, err = tr.Transcribe(wav, lang)
		}
		if err != nil {
			a.spFail(gen, err.Error())
			return
		}
		if strings.TrimSpace(text) == "" {
			a.spFail(gen, i18n.T("speech.noSpeech", "No speech recognized"))
			return
		}
		a.update(func() {
			if a.sp.gen != gen {
				return
			}
			a.sp.phase = spIdle
			a.spInsert(key, text)
		})
	}()
}

// spInsert is ChatComposer's onTranscript: input ? input + " " + text :
// text, with the caret at the end.
func (a *App) spInsert(key, text string) {
	cur := a.draft[key]
	if cur != "" {
		cur += " " + text
	} else {
		cur = text
	}
	a.draft[key] = cur
	a.cmp.caret, a.cmp.caretKey = utf8.RuneCountInString(cur), key
	if key != a.current {
		// Its composer is off screen and saves nothing this frame: the
		// text is that thread's draft now (T3Code #35761).
		a.n1NewChatDraftSave(key, cur)
	}
}

// spCancel is the unmount cleanup: whatever runs is dropped.
func (a *App) spCancel() {
	st := &a.sp
	if st.phase == spIdle && !st.pending {
		return
	}
	a.spRelease()
	st.gen++
	st.phase, st.pending = spIdle, false
}

// spLevelNow is the analyser's level over the latest samples.
func (a *App) spLevelNow() float32 {
	st := &a.sp
	var buf [spLevelWindow]float32
	st.mu.Lock()
	n := copy(buf[:], st.tail[st.at:])
	copy(buf[n:], st.tail[:st.at])
	st.mu.Unlock()
	return spLevel(buf[:])
}

// spKeyLabel is formatKeybinding: "Cmd+Shift+V" -> "⌘⇧V".
func spKeyLabel(k string) string { return kbLabel(k) } // ux20_keylabel.go

type spFg struct{}
type spSpin struct{}

// spAction is SpeechInputAction in the toolbar row, nothing while speech
// input is off.
func (a *App) spAction(c *ui.Context, p *theme.Palette, key string, busy bool) {
	st := &a.sp
	if !truthy(a.settingAt("whisper.enabled")) {
		a.spCancel()
		return
	}
	// T3Code #35761: a recording belongs to the composer it started in and
	// keeps going when another thread opens; its text lands there. Here,
	// in another composer, the mic only offers to stop it.
	away := a.spAway(key)
	rec := st.phase == spRecording && !away
	loading := (st.phase == spInitializing || st.phase == spProcessing) && !away
	elsewhere := away && st.phase == spRecording
	disabled := busy && !elsewhere || loading || away && !elsewhere
	ui.Row(c).AlignItems(ui.Center).Children(func() {
		// SoundWave: five bars, redrawn every frame from the level.
		wave := ui.Row(c).AlignItems(ui.Center).Gap(2)
		if rec {
			wave.Height(19.5).Margin(0, 4.875, 0, 0).Children(func() {
				level := a.spLevelNow()
				for _, f := range [...]float32{0.6, 1.0, 0.75, 0.9, 0.5} {
					h := max(4, min(22, 4+level*f*18))
					ui.Box(c).Size(3, h).Radius(1.5).Background(p.Primary)
				}
			})
			c.AnimationFrame() // the level meter: a frame every vsync, as requestAnimationFrame
		}
		base := i18n.T("speech.startRecording", "Click to start voice input")
		switch {
		case elsewhere:
			base = i18n.T("speech.recordingElsewhere", "Recording into {{title}}. Click to stop", "title", a.spOwnerTitle())
		case rec:
			base = i18n.T("speech.stopRecording", "Click to stop recording")
		case st.phase == spProcessing:
			base = i18n.T("speech.processing", "Processing speech...")
		case st.err != "":
			base = st.err
		}
		tip := base
		if k, ok := a.palBinding("toggleWhisper"); ok && st.err == "" {
			tip += " (" + spKeyLabel(k) + ")"
		}
		b := cmpAction(c, p, i18n.T("speech.button", "Voice Input"), disabled).Width(29.3)
		if !b.Hovered() && !disabled { // a disabled button only loses pointer events; Radix needs a real leave to re-arm
			st.tipShut = false
		}
		if b.Pressed() {
			st.tipShut = true
		}
		a.spTooltip(c, p, b, "sp-tip-"+key, b.Hovered() && !st.tipShut, tip)
		hovered := b.Hovered() && !disabled
		fg := p.MutedForeground
		switch {
		case rec, elsewhere:
			fg = p.Destructive
		case st.err != "" && !hovered:
			fg = p.Destructive
		case hovered:
			fg = p.Foreground
		}
		fg = fadeColor(b, spFg{}, fg, hoverDuration)
		// m3: disabled:opacity-50 is Disabled's own half alpha (mygo ownAlpha); an Opacity here dimmed it twice
		b.Children(func() {
			switch {
			case loading:
				ic := ui.Icon(c, cmpLoader2).Size(13, 13).TextColor(fg)
				ic.Spinning(spSpin{}, time.Second)
			case rec, elsewhere:
				ui.Icon(c, spMicOff).Size(13, 13).TextColor(fg)
			default:
				ui.Icon(c, cmpMic).Size(13, 13).TextColor(fg)
			}
		})
		if b.Clicked() && !disabled {
			st.tipShut = true
			a.spToggle(key)
		}
	})
}

// spTooltip is the mic's TooltipContent: side top, 6 over it, one line of
// text-xs on bg-popover, open 300ms after hovered turns on.
func (a *App) spTooltip(c *ui.Context, p *theme.Palette, anchor ui.Element, key string, hovered bool, text string) {
	t := &a.sp.tip
	t.hover(c, hovered, cvTipDelay)
	if !t.pres.shown(t.open) {
		return
	}
	ui.Overlay(c, func() {
		tip := tipShadow(ui.Row(c.Key(key)).Padding(4.875, 9.75).Radius(radiusMd).Background(p.Popover).Border(1, p.Border).AlignItems(ui.Center), p).PassThrough().
			AttachTo(anchor, ui.AnchorTop, ui.AnchorBottom).Margin(0, 0, 6, 0)
		t.pres.radix(tip, t.open, 0, slide, 0.5, 1)
		tip.Children(func() {
			ui.Text(c, text).FontSize(textXs).LineHeight(lhXs).TextColor(p.PopoverForeground).NoWrap()
		})
	})
}

// spMicDeniedText names where this OS lets the microphone back in.
func spMicDeniedText() string {
	switch runtime.GOOS {
	case "darwin":
		return i18n.T("speech.microphoneDenied", "Microphone access denied. Please enable in System Settings > Privacy & Security > Microphone.")
	case "windows":
		return i18n.T("speech.microphoneDeniedWindows", "Microphone access denied. Please enable in Settings > Privacy & security > Microphone.")
	}
	return i18n.T("speech.microphoneDeniedOther", "Microphone access denied. Please allow microphone access in your system settings.")
}
