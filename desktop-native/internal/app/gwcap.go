package app

// Window capture ("screenshot Alma beautifully"): WindowCaptureDialog.tsx,
// lib/windowCapture.ts, lib/captureBackgrounds.ts,
// lib/captureRedactionCandidates.ts and services/windowCaptureService.ts.
//
// It only ever captures Alma's own main window:
//
//  1. redact  — while a grab runs, the sidebar thread titles, workspace
//     names and the title strip's title paint as skeleton bars
//     (a.gwcRedact) and the capture-time UI (this dialog, toasts) is not
//     built, so no title pixel ever reaches the bitmap;
//  2. capture — macOS: `screencapture -l` of the window (the WindowServer
//     shadow and corners baked into the alpha); elsewhere, or when that
//     fails, Window.CapturePage, which renders the content itself;
//  3. compose — background (photo, colour field, solid, custom wallpaper,
//     transparent) and padding, rounded corners and a soft shadow for
//     CapturePage grabs (gwcap_compose.go).
//
// This file holds the state, the grab pipeline, the preferences, the
// wallpaper slot and the exports; gwcap_view.go the dialog.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/jpeg" // presets and wallpapers
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/webp" // wallpapers

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/sidecar"
)

func init() {
	palHooks["open-window-capture"] = func(a *App) { a.gwcOpen() }
}

// gwcPresetIDs are CAPTURE_PRESET_IDS: five photographs, then five
// colour fields (the swatch grid's two rows).
var gwcPresetIDs = []string{"sea", "canyon", "mist", "highland", "ocean", "silver", "azure", "indigo", "ember", "graphite"}

func gwcIsPreset(id string) bool {
	for _, p := range gwcPresetIDs {
		if p == id {
			return true
		}
	}
	return false
}

func gwcPresetFile(id string) string {
	switch id {
	case "silver", "azure", "indigo", "ember", "graphite":
		return "gwcap_assets/field-" + id + ".jpg"
	}
	return "gwcap_assets/" + id + ".jpg"
}

const (
	gwcMinPadding     = 0
	gwcMaxPadding     = 160
	gwcDefaultSolid   = "#2B3440" // DEFAULT_CAPTURE_SOLID_COLOR
	gwcDefaultRedact  = "#101114" // DEFAULT_SOLID_REDACTION_COLOR
	gwcPreviewMaxEdge = 1280
	gwcMinZoom        = 0.4
	gwcMaxZoom        = 6
	gwcMinRegionEdge  = 6
	gwcMaxHistory     = 100
	gwcMaxCandidates  = 150
	gwcMaxWallpaper   = 32 * 1024 * 1024
	gwcGrabTimeout    = 10 * time.Second
	gwcWallpaperBase  = "window-capture-wallpaper"
)

var gwcWallpaperExts = []string{".png", ".jpg", ".jpeg", ".webp"}

// gwcCornerRadius is captureCornerRadius: the window's own 26px corners
// on macOS, 12 elsewhere.
func gwcCornerRadius() float32 {
	if runtime.GOOS == "darwin" {
		return float32(n1MacWindowRadius()) // n1: c1aaeb42 (was 26)
	}
	return 12
}

// ---- options ----

type gwcBackground struct {
	Kind  string `json:"kind"` // solid | preset | wallpaper | transparent
	ID    string `json:"id,omitempty"`
	Color string `json:"color,omitempty"`
}

type gwcOptions struct {
	Redact     bool          `json:"redact"`
	Background gwcBackground `json:"background"`
	Padding    int           `json:"padding"`
	Shadow     bool          `json:"shadow"`
}

func gwcDefaults() gwcOptions {
	return gwcOptions{Redact: true, Background: gwcBackground{Kind: "preset", ID: "sea"}, Padding: 64, Shadow: true}
}

// gwcNormalize is normalizeCaptureOptions over stored JSON.
func gwcNormalize(b []byte) gwcOptions {
	o := gwcDefaults()
	var in struct {
		Redact     *bool    `json:"redact"`
		Shadow     *bool    `json:"shadow"`
		Padding    *float64 `json:"padding"`
		Background *struct {
			Kind  string  `json:"kind"`
			ID    *string `json:"id"`
			Color *string `json:"color"`
		} `json:"background"`
	}
	if json.Unmarshal(b, &in) != nil {
		return o
	}
	if in.Redact != nil {
		o.Redact = *in.Redact
	}
	if in.Shadow != nil {
		o.Shadow = *in.Shadow
	}
	if in.Padding != nil {
		v := int(*in.Padding + 0.5)
		o.Padding = min(gwcMaxPadding, max(gwcMinPadding, v))
	}
	if bg := in.Background; bg != nil {
		switch {
		case bg.Kind == "transparent" || bg.Kind == "wallpaper":
			o.Background = gwcBackground{Kind: bg.Kind}
		case bg.Kind == "preset" && bg.ID != nil && gwcIsPreset(*bg.ID):
			o.Background = gwcBackground{Kind: "preset", ID: *bg.ID}
		case bg.Kind == "solid" && bg.Color != nil:
			o.Background = gwcBackground{Kind: "solid", Color: *bg.Color}
		}
	}
	return o
}

func gwcDataDir() string {
	dir := sidecar.DataDir()
	if dir == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(d, "alma")
	}
	return dir
}

func gwcPrefsPath() string {
	if d := gwcDataDir(); d != "" {
		return filepath.Join(d, "native-window-capture-prefs.json")
	}
	return ""
}

// gwcLoadPrefs is loadCapturePreferences (the renderer's localStorage
// key, natively a JSON file in the data directory).
func gwcLoadPrefs() gwcOptions {
	p := gwcPrefsPath()
	if p == "" {
		return gwcDefaults()
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return gwcDefaults()
	}
	return gwcNormalize(b)
}

var (
	gwcPrefsMu  sync.Mutex
	gwcPrefsSeq struct {
		sync.Mutex
		queued, written int
	}
)

// gwcSavePrefs is saveCapturePreferences; failures are non-fatal. The
// writes run off the UI thread, and a write older than one already on
// disk is dropped, so the file always ends at the latest options.
func gwcSavePrefs(o gwcOptions) {
	gwcPrefsSeq.Lock()
	gwcPrefsSeq.queued++
	seq := gwcPrefsSeq.queued
	gwcPrefsSeq.Unlock()
	go func() {
		p := gwcPrefsPath()
		if p == "" {
			return
		}
		b, _ := json.Marshal(o)
		gwcPrefsMu.Lock()
		defer gwcPrefsMu.Unlock()
		gwcPrefsSeq.Lock()
		stale := seq < gwcPrefsSeq.written
		if !stale {
			gwcPrefsSeq.written = seq
		}
		gwcPrefsSeq.Unlock()
		if stale {
			return
		}
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, b, 0o644)
	}()
}

// ---- regions and captures ----

// gwcRegion is a RedactionRegion in viewport DIPs.
type gwcRegion struct {
	X, Y, W, H float32
	Style      string // mosaic | blur | solid
	Color      string // the solid style's bar color
}

type gwcCand struct {
	gwcRegion
	Key string
}

type gwcPick struct{ Style, Color string }

// gwcSnap is one entry of the undo history: the drawn regions and the
// picked suggestions with their styles. Snapshots are never mutated.
type gwcSnap struct {
	id     int
	custom []gwcRegion
	picked map[string]gwcPick
}

// gwcRaw is RawCapture.
type gwcRaw struct {
	seq    int
	img    *image.RGBA
	scale  float32         // device px per DIP
	native bool            // a WindowServer grab: shadow and corners in the alpha
	rect   image.Rectangle // the opaque window body (native only)
	vw, vh float32         // the viewport, the regions' space
	cands  []gwcCand
}

type gwcDrag struct {
	kind           int // 0 none, 1 pan, 2 draft
	sx, sy, px, py float32
}

type gwcState struct {
	open      bool
	raw       *gwcRaw
	opts      gwcOptions
	lastSolid string

	wallpaper image.Image // the stored custom image, nil when none
	wallSeq   int
	wallThumb *ui.Bitmap

	capturing, exporting bool
	grab                 struct {
		active, redact, started bool
		frames                  int
		done                    func(*gwcRaw, error)
	}

	mode, source, style, redactColor string

	zoom, panX, panY float32
	panning          bool
	drag             gwcDrag
	draft            *gwcRegion
	hist             []gwcSnap
	idx, snapSeq     int
	frameW, frameH   float32
	resetW, resetH   float32 // display size the view was last reset for
	resetRaw         int
	hoverRegion      string
	frameX, frameY   float32 // the frame's padding box, in window DIPs
	press            string  // the region a press went down on

	prev    *ui.Bitmap
	prevKey gwcPrevKey
	busy    bool

	solidPop, redactPop gwcPop
	thumbs              map[string]*ui.Bitmap
	checker             *ui.Bitmap
	checkerW, checkerH  int
	svc                 ui.Services
	rawSeq              int
}

type gwcPrevKey struct {
	raw, snap, wall int
	opts            gwcOptions
}

// gwcStates holds each App's capture state (UI thread only).
var gwcStates = map[*App]*gwcState{}

func (a *App) gwc() *gwcState {
	st := gwcStates[a]
	if st == nil {
		st = &gwcState{mode: "pan", source: "auto", style: "mosaic", redactColor: gwcDefaultRedact, zoom: 1, lastSolid: gwcDefaultSolid}
		st.hist = []gwcSnap{{picked: map[string]gwcPick{}}}
		gwcStates[a] = st
	}
	return st
}

// gwcHideChrome reports whether the capture-time UI (toasts) is to stay
// unbuilt this frame: html.alma-capturing.
func (a *App) gwcHideChrome() bool {
	st := gwcStates[a]
	return st != nil && st.grab.active
}

// gwcRedacting reports whether redactable text paints as bars this frame.
func (a *App) gwcRedacting() bool {
	st := gwcStates[a]
	return st != nil && st.grab.active && st.grab.redact
}

func (st *gwcState) snap() gwcSnap {
	if st.idx < len(st.hist) {
		return st.hist[st.idx]
	}
	return gwcSnap{picked: map[string]gwcPick{}}
}

func (st *gwcState) resetHistory() {
	st.snapSeq++
	st.hist = []gwcSnap{{id: st.snapSeq, picked: map[string]gwcPick{}}}
	st.idx = 0
}

// push is pushRegionEdit: next replaces everything after the current
// entry, capped at gwcMaxHistory.
func (st *gwcState) push(next gwcSnap) {
	st.snapSeq++
	next.id = st.snapSeq
	stack := append(append([]gwcSnap(nil), st.hist[:st.idx+1]...), next)
	if over := len(stack) - gwcMaxHistory; over > 0 {
		stack = stack[over:]
	}
	st.hist, st.idx = stack, len(stack)-1
}

func (st *gwcState) undo() {
	if st.idx > 0 {
		st.idx--
	}
}

func (st *gwcState) redo() {
	if st.idx < len(st.hist)-1 {
		st.idx++
	}
}

func (st *gwcState) styleInfo() gwcPick {
	if st.style == "solid" {
		return gwcPick{"solid", st.redactColor}
	}
	return gwcPick{Style: st.style}
}

// active is activeRegions: the picked suggestions, then the drawn ones.
func gwcActive(raw *gwcRaw, s gwcSnap) []gwcRegion {
	var out []gwcRegion
	if raw != nil {
		for _, cd := range raw.cands {
			if pk, ok := s.picked[cd.Key]; ok {
				r := cd.gwcRegion
				r.Style, r.Color = pk.Style, pk.Color
				out = append(out, r)
			}
		}
	}
	return append(out, s.custom...)
}

// ---- the grab ----

// gwcGrab takes the window's PNG: natively first unless preferNative is
// false, reporting whether it did. Tests replace it.
var gwcGrab = func(a *App, preferNative bool) ([]byte, bool, error) {
	w := a.win
	if w == nil {
		return nil, false, errors.New("Window capture is unavailable in this environment")
	}
	if preferNative {
		if b, err := gwcNativeGrab(w); err == nil && len(b) > 0 {
			return b, true, nil
		}
	}
	b, err := w.CapturePage()
	if err == nil && len(b) == 0 {
		err = errors.New("empty-capture")
	}
	return b, false, err
}

// gwcWindowState is the minimized / hidden check of window-capture:page.
var gwcWindowState = func(a *App) error {
	if a.win == nil {
		return nil
	}
	if a.win.IsMinimized() {
		return errors.New(i18n.T("capture.minimized", "The Alma window is minimized — restore it and try again"))
	}
	if !a.win.IsVisible() {
		return errors.New(i18n.T("capture.hidden", "The Alma window is hidden — show it and try again"))
	}
	return nil
}

// gwcBegin is captureWindowRaw: it hides the capture-time UI (and
// redacts), lets two frames show, collects the suggestions, grabs, and
// calls done on the UI thread.
func (a *App) gwcBegin(redact bool, done func(*gwcRaw, error)) {
	st := a.gwc()
	if st.grab.active {
		done(nil, errors.New("A window capture is already in progress"))
		return
	}
	if err := gwcWindowState(a); err != nil {
		done(nil, err)
		return
	}
	st.capturing = true
	st.grab.active, st.grab.redact, st.grab.started, st.grab.frames = true, redact, false, 0
	st.grab.done = done
}

// gwcGrabFrame runs once a frame from the overlay while a grab is
// pending: the two frames (nextFrame twice), then the grab.
func (a *App) gwcGrabFrame(c *ui.Context) {
	st := a.gwc()
	if !st.grab.active || st.grab.started {
		return
	}
	st.grab.frames++
	if st.grab.frames < 3 {
		c.AnimationFrame()
		return
	}
	st.grab.started = true
	vw, vh := c.Size()
	cands := a.gwcCandidates(c, vw, vh)
	ds := c.DeviceScale()
	go func() {
		raw, err := gwcRunGrab(a, vw, vh, ds)
		if raw != nil {
			raw.cands = cands
		}
		a.update(func() {
			st.grab.active, st.capturing = false, false
			done := st.grab.done
			st.grab.done = nil
			if done != nil {
				done(raw, err)
			}
		})
	}()
}

func gwcRunGrab(a *App, vw, vh, ds float32) (*gwcRaw, error) {
	type res struct {
		raw *gwcRaw
		err error
	}
	ch := make(chan res, 1)
	go func() {
		raw, err := gwcGrabDecode(a, vw, vh, ds)
		ch <- res{raw, err}
	}()
	select {
	case r := <-ch:
		return r.raw, r.err
	case <-time.After(gwcGrabTimeout):
		return nil, errors.New("Window capture timed out")
	}
}

func gwcGrabDecode(a *App, vw, vh, ds float32) (*gwcRaw, error) {
	b, native, err := gwcGrab(a, true)
	if err != nil {
		return nil, err
	}
	img, err := gwcDecodeRGBA(b)
	if err != nil {
		return nil, errors.New("Failed to decode captured image")
	}
	raw := &gwcRaw{img: img, native: native, vw: max(1, vw), vh: max(1, vh)}
	if native {
		r, ok := gwcFindOpaque(img, 250)
		W, H := img.Bounds().Dx(), img.Bounds().Dy()
		// The window must dominate the grab; a blank or denied one fails.
		if !ok || float64(r.Dx()) < float64(W)*0.3 || float64(r.Dy()) < float64(H)*0.3 {
			raw.native = false
			b, _, err = gwcGrab(a, false)
			if err != nil {
				return nil, err
			}
			if img, err = gwcDecodeRGBA(b); err != nil {
				return nil, errors.New("Failed to decode captured image")
			}
			raw.img = img
		} else {
			raw.rect = r
		}
	}
	raw.scale = ds
	if raw.scale <= 0 {
		raw.scale = float32(raw.img.Bounds().Dx()) / raw.vw
	}
	return raw, nil
}

func gwcDecodeRGBA(b []byte) (*image.RGBA, error) {
	src, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if r, ok := src.(*image.RGBA); ok && r.Rect.Min == (image.Point{}) {
		return r, nil
	}
	out := image.NewRGBA(image.Rect(0, 0, src.Bounds().Dx(), src.Bounds().Dy()))
	draw.Draw(out, out.Rect, src, src.Bounds().Min, draw.Src)
	return out, nil
}

// gwcCandidates is collectRedactionCandidates over what the last frame
// showed: text boxes of the main pane at least 24×12, the outermost of
// nested ones, at most 150, clipped to the viewport.
func (a *App) gwcCandidates(c *ui.Context, vw, vh float32) []gwcCand {
	left := a.sb.fv.mainLeft
	var out []gwcCand
	for _, cb := range z6CapBoxes(c) { // images too (z6_capture.go)
		r := cb.r
		if len(out) >= gwcMaxCandidates {
			break
		}
		if r.W < 24 || r.H < 12 || r.X+r.W <= 0 || r.Y+r.H <= 0 || r.X >= vw || r.Y >= vh {
			continue
		}
		// The sidebar and the title strip hold no content blocks but the
		// few p/h1 they mark (z6).
		if !cb.block && (r.X < left || r.Y < 40) {
			continue
		}
		x, y := max(0, r.X), max(0, r.Y)
		w, h := min(vw, r.X+r.W)-x, min(vh, r.Y+r.H)-y
		if w < 24 || h < 12 || (w > vw*0.9 && h > vh*0.6) {
			continue
		}
		inside := false
		for _, o := range out {
			if x >= o.X-0.5 && y >= o.Y-0.5 && x+w <= o.X+o.W+0.5 && y+h <= o.Y+o.H+0.5 {
				inside = true
				break
			}
		}
		if inside {
			continue
		}
		key := fmt.Sprintf("r:%d:%d:%d:%d", int(x+0.5), int(y+0.5), int(w+0.5), int(h+0.5))
		out = append(out, gwcCand{gwcRegion{X: x, Y: y, W: w, H: h}, key})
	}
	return out
}

// ---- opening, retaking ----

// gwcOpen is openDialog: the dialog opens once the first grab succeeds.
func (a *App) gwcOpen() {
	st := a.gwc()
	if st.open || st.capturing {
		return
	}
	prefs := gwcLoadPrefs()
	st.opts = prefs
	if prefs.Background.Kind == "solid" {
		st.lastSolid = prefs.Background.Color
	}
	wallCh := make(chan image.Image, 1)
	go func() { wallCh <- gwcLoadWallpaper() }()
	a.gwcBegin(prefs.Redact, func(raw *gwcRaw, err error) {
		if err != nil {
			a.gwcFailed(err.Error())
			return
		}
		wall := <-wallCh
		a.gwcSetWallpaper(wall)
		if prefs.Background.Kind == "wallpaper" && wall == nil {
			st.opts.Background = gwcDefaults().Background
		}
		st.resetHistory()
		st.draft, st.drag, st.mode = nil, gwcDrag{}, "pan"
		a.gwcSetRaw(raw)
		st.open = true
	})
}

func (a *App) gwcSetRaw(raw *gwcRaw) {
	st := a.gwc()
	st.rawSeq++
	raw.seq = st.rawSeq
	st.raw = raw
}

// gwcRetake grabs again with redact (the stored option when nil).
func (a *App) gwcRetake(redact *bool) {
	st := a.gwc()
	r := st.opts.Redact
	if redact != nil {
		r = *redact
	}
	a.gwcBegin(r, func(raw *gwcRaw, err error) {
		if err != nil {
			a.gwcFailed(err.Error())
			return
		}
		a.gwcSetRaw(raw)
	})
}

func (a *App) gwcClose() {
	st := a.gwc()
	st.open = false
	st.solidPop.open, st.redactPop.open = false, false
	st.drag, st.draft, st.panning = gwcDrag{}, nil, false
}

// gwcFailed is toast.error(t('capture.failed'), {description}).
func (a *App) gwcFailed(desc string) {
	a.pushToast(toastError, i18n.T("capture.failed", "Capture failed"), desc)
}

// ---- wallpaper slot ----

func gwcWallpaperPath() string {
	d := gwcDataDir()
	if d == "" {
		return ""
	}
	for _, ext := range gwcWallpaperExts {
		p := filepath.Join(d, gwcWallpaperBase+ext)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func gwcLoadWallpaper() image.Image {
	p := gwcWallpaperPath()
	if p == "" {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	img, _, err := ui.DecodeUpright(b)
	if err != nil {
		return nil
	}
	return img
}

func (a *App) gwcSetWallpaper(img image.Image) {
	st := a.gwc()
	st.wallpaper = img
	st.wallSeq++
	st.wallThumb = nil
	if img != nil {
		st.wallThumb = ui.NewBitmap(gwcThumb(img, 64))
	}
}

// gwcPickWallpaper is handlePickWallpaper: the picked file is copied
// into the single managed slot, then read back from there.
func (a *App) gwcPickWallpaper() {
	win := a.win
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: "Choose Background Image",
			Filters: []mygo.FileFilter{{Name: "Images", Extensions: []string{"png", "jpg", "jpeg", "webp"}}}})
		if err != nil {
			a.update(func() { a.gwcFailed(err.Error()) })
			return
		}
		if len(paths) == 0 {
			return
		}
		img, err := gwcStoreWallpaper(paths[0])
		a.update(func() {
			if err != nil {
				a.gwcFailed(err.Error())
				return
			}
			st := a.gwc()
			a.gwcSetWallpaper(img)
			st.opts.Background = gwcBackground{Kind: "wallpaper"}
			gwcSavePrefs(st.opts)
		})
	}()
}

func gwcStoreWallpaper(src string) (image.Image, error) {
	fi, err := os.Stat(src)
	if err != nil {
		return nil, err
	}
	if fi.Size() > gwcMaxWallpaper {
		return nil, errors.New("image-too-large")
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return nil, err
	}
	img, _, err := ui.DecodeUpright(b)
	if err != nil {
		return nil, errors.New("wallpaper-read-failed")
	}
	ext := strings.ToLower(filepath.Ext(src))
	known := false
	for _, e := range gwcWallpaperExts {
		known = known || e == ext
	}
	if !known {
		ext = ".png"
	}
	d := gwcDataDir()
	if d == "" {
		return nil, errors.New("wallpaper-pick-failed")
	}
	for _, e := range gwcWallpaperExts {
		_ = os.Remove(filepath.Join(d, gwcWallpaperBase+e))
	}
	_ = os.MkdirAll(d, 0o755)
	if err := os.WriteFile(filepath.Join(d, gwcWallpaperBase+ext), b, 0o644); err != nil {
		return nil, err
	}
	return img, nil
}

// ---- backgrounds ----

var (
	gwcBgMu    sync.Mutex
	gwcBgCache = map[string]image.Image{}
)

// gwcPresetImage is loadPresetBackgroundImage, decoded once.
func gwcPresetImage(id string) image.Image {
	gwcBgMu.Lock()
	defer gwcBgMu.Unlock()
	if img, ok := gwcBgCache[id]; ok {
		return img
	}
	b, err := gwcAssets.ReadFile(gwcPresetFile(id))
	if err != nil {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	gwcBgCache[id] = img
	return img
}

// gwcResolveBg is resolveBackgroundImage.
func gwcResolveBg(bg gwcBackground, wall image.Image) image.Image {
	switch bg.Kind {
	case "preset":
		return gwcPresetImage(bg.ID)
	case "wallpaper":
		if wall != nil {
			return wall
		}
		return gwcLoadWallpaper()
	}
	return nil
}

// ---- preview and exports ----

// gwcPlacement is computeComposedWindowPlacement plus the output scale
// of the preview (outputScale 1 for exports).
type gwcPlace struct {
	offX, offY, sx, sy, cw, ch float32
	out                        float32
}

func gwcPlacement(raw *gwcRaw, padding int, preview bool) gwcPlace {
	W, H := raw.img.Bounds().Dx(), raw.img.Bounds().Dy()
	os := float32(1)
	if preview {
		os = min(1, gwcPreviewMaxEdge/float32(max(1, max(W, H))))
	}
	l := gwcLayoutFor(raw, padding, os)
	return gwcPlace{offX: float32(l.winX), offY: float32(l.winY), sx: float32(l.winW) / raw.vw, sy: float32(l.winH) / raw.vh,
		cw: float32(l.cw), ch: float32(l.ch), out: os}
}

// gwcSchedulePreview recomposes the preview off the UI thread when what
// it shows changed, one at a time.
func (a *App) gwcSchedulePreview(c *ui.Context) {
	st := a.gwc()
	if st.raw == nil {
		return
	}
	s := st.snap()
	key := gwcPrevKey{raw: st.raw.seq, snap: s.id, wall: st.wallSeq, opts: st.opts}
	if key == st.prevKey || st.busy {
		return
	}
	st.busy, st.prevKey = true, key
	raw, opts, wall := st.raw, st.opts, st.wallpaper
	regions := gwcActive(raw, s)
	go func() {
		img := gwcComposeAll(raw, regions, s.id, opts, wall, true)
		a.update(func() {
			st.busy = false
			if img == nil {
				return
			}
			if st.prev != nil {
				if w, h := st.prev.Size(); w == img.Rect.Dx() && h == img.Rect.Dy() {
					st.prev.Update(img)
					return
				}
			}
			st.prev = ui.NewBitmap(img)
		})
		c.Invalidate()
	}()
}

// gwcComposeAll bakes the regions and composes at preview or full size.
func gwcComposeAll(raw *gwcRaw, regions []gwcRegion, snapID int, opts gwcOptions, wall image.Image, preview bool) *image.RGBA {
	baked := gwcBakeCached(raw, regions, snapID)
	bg := gwcResolveBg(opts.Background, wall)
	pl := gwcPlacement(raw, opts.Padding, preview)
	return gwcCompose(raw, baked, opts, bg, pl.out)
}

func gwcEncodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// gwcExport composes at full resolution and encodes the PNG off the UI
// thread, then calls done on it.
func (a *App) gwcExport(done func(png []byte, err error)) {
	st := a.gwc()
	if st.raw == nil || st.exporting {
		return
	}
	st.exporting = true
	s := st.snap()
	raw, opts, wall := st.raw, st.opts, st.wallpaper
	regions := gwcActive(raw, s)
	go func() {
		img := gwcComposeAll(raw, regions, s.id, opts, wall, false)
		var b []byte
		var err error
		if img == nil {
			err = errors.New("Window capture failed")
		} else {
			b, err = gwcEncodePNG(img)
		}
		a.update(func() {
			st.exporting = false
			done(b, err)
		})
	}()
}

// gwcCopy is handleCopy.
func (a *App) gwcCopy() {
	st := a.gwc()
	a.gwcExport(func(b []byte, err error) {
		if err == nil {
			st.svc.WriteClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, b))))
		}
		if err != nil {
			a.gwcFailed(err.Error())
			return
		}
		a.gwcClose()
	})
}

// gwcFileName is defaultCaptureFileName: "Alma 2026-08-18 at 14.30.45.png".
func gwcFileName(t time.Time) string {
	return "Alma " + t.Format("2006-01-02") + " at " + t.Format("15.04.05") + ".png"
}

// gwcSave is handleSave: the save dialog, then a "Saved" toast whose
// action shows the file in Finder.
func (a *App) gwcSave() {
	st := a.gwc()
	win := a.win
	a.gwcExport(func(b []byte, err error) {
		if err != nil {
			a.gwcFailed(err.Error())
			return
		}
		st.exporting = true
		go func() {
			home, _ := os.UserHomeDir()
			path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, Title: "Save Capture",
				DefaultPath: filepath.Join(home, "Desktop", gwcFileName(time.Now())),
				Filters:     []mygo.FileFilter{{Name: "PNG Image", Extensions: []string{"png"}}}})
			if err == nil && path != "" {
				err = os.WriteFile(path, b, 0o644)
			}
			a.update(func() {
				st.exporting = false
				if err != nil {
					a.gwcFailed(err.Error())
					return
				}
				if path == "" {
					return
				}
				it := a.pushToast(toastSuccess, i18n.T("capture.saved", "Saved"), "")
				it.action = i18n.T("capture.reveal", "Show in Finder")
				if runtime.GOOS != "darwin" {
					it.action = artRevealLabel()
				}
				it.onAction = func() { mygo.Shell.ShowItemInFolder(path) }
				a.gwcClose()
			})
		}()
	})
}

// ---- redaction while grabbing ----

const (
	gwcBar    = iota // .alma-capture-redact: a left-aligned skeleton bar
	gwcCenter        // the -center variant: 40%, centred
)

// gwcBarPct is the bar widths of the rows' nth-child(4n+1…4n+3) rules.
var gwcBarPct = [4]float32{0.62, 0.46, 0.74, 0.55}

// gwcRedact is html.alma-capturing-redact on a redactable text: while a
// grab with privacy on is pending, the text paints transparent and a
// rounded bar of 0.55em at currentColor 22% stands in for it.
func (a *App) gwcRedact(t ui.Element, fg ui.Color, kind int) ui.Element {
	if !a.gwcRedacting() {
		return t
	}
	t.TextColor(ui.RGBA(0, 0, 0, 0))
	return t.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 || r.H <= 0 {
			return
		}
		h := r.H / 1.43 * 0.55 // the line box is ~1.43em
		w := r.W * gwcBarPct[int(r.Y/26)&3]
		x := r.X
		if kind == gwcCenter {
			w = r.W * 0.4
			x = r.X + (r.W-w)/2
		}
		p.Fill(ui.Rect{X: x, Y: r.Y + (r.H-h)/2, W: w, H: h}, fg.Alpha(0.22), h/2)
	})
}
