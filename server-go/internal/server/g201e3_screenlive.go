package server

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/screenlive"
	"github.com/yetone/alma/server-go/internal/sysclip"
)

// G201e3: the rest of the screen's world on Go: the privacy screen (the
// native app's), the menu bar and Dock, windows fitted to the phone (the
// helper's fit_window/place_window), the clipboard, the Mac's own lock
// setting and the agent's action clock.

// screenLiveMore fills in what screenLiveDeps leaves out.
func (s *Server) screenLiveMore(d *screenlive.Deps) {
	d.DryRun = os.Getenv("ALMA_SCREEN_INPUT_DRY_RUN") == "1"
	clip := &sysclip.Clipboard{}
	d.ReadClipboard = clip.Read
	d.WriteClipboard = clip.Write
	// Headless: the transient paste can't be told (clipboardIsTransient).
	d.ClipboardTransient = func() bool { return false }
	d.ScreenLockSetting = func(ctx context.Context) string { return screenlive.ReadScreenLockSetting(ctx, "", nil) }
	d.SinceComputerUseAction = s.screenSinceAction
	if !d.DryRun {
		d.KeepDisplayOn = screenlive.KeepDisplayOn
	}
	if s.Capture != nil && (runtime.GOOS == "darwin" || runtime.GOOS == "windows") {
		d.Privacy = screenlive.NewPrivacyScreen(s.screenPrivacyPost, 0, 0, nil, log.Printf)
	}
	if runtime.GOOS == "darwin" {
		d.MacChrome = screenlive.NewMacChromeControl(nil, nil)
		if dir := s.cfg.DataDir; dir != "" && !d.DryRun {
			// #969: settings a phone changed before Alma last went are put back.
			d.MacChrome.KeepIn(filepath.Join(dir, "screen-mac-chrome.json"))
			go func() {
				if err := d.MacChrome.RestoreLeftover(); err != nil {
					log.Printf("[screen-live] menu bar and Dock: putting the Mac's own settings back: %v", err)
				}
			}()
		}
		d.WindowFits = screenlive.NewWindowFits(screenFitOps(d.Helper), screenlive.WindowFitRelease, nil, log.Printf)
	}
}

// screenSinceAction is msSinceLastComputerUseAction: the Go PiP's clock,
// never while Node notes the actions (Node's own clock is Node's).
func (s *Server) screenSinceAction() time.Duration {
	if s.pipStack == nil {
		return time.Duration(1<<63 - 1)
	}
	return s.pipStack.SinceAction()
}

// screenPrivacyPost is nativeScreenPrivacy: POST /screen/privacy.
func (s *Server) screenPrivacyPost(ctx context.Context, on bool, ttl time.Duration) (screenlive.PrivacyReply, error) {
	b := jsonx.NewObject()
	b.Set("on", on)
	b.Set("ttlMs", ttl.Milliseconds())
	v, err := s.Capture.ScreenPost(ctx, "/screen/privacy", b, 8*time.Second)
	if err != nil {
		return screenlive.PrivacyReply{}, err
	}
	return screenlive.ParsePrivacyReply(v), nil
}

// screenFitOps is computerUseManager.fitWindow and placeWindow on the
// shared connection.
func screenFitOps(h screenlive.Helper) screenlive.WindowFitOps {
	return screenlive.WindowFitOps{
		Fit: func(ctx context.Context, wid int64, w, hgt float64) (before, frame screenlive.WindowFrame, err error) {
			a := jsonx.NewObject()
			a.Set("window_id", wid)
			a.Set("width", w)
			a.Set("height", hgt)
			v, err := h.Call(ctx, "", "fit_window", a, 5*time.Second)
			if err != nil {
				return before, frame, err
			}
			o, _ := jsonx.AsObject(v)
			if o != nil {
				before, frame = windowFrameOf(o.Val("before")), windowFrameOf(o.Val("frame"))
			}
			return before, frame, nil
		},
		Place: func(ctx context.Context, wid int64, frame, expect screenlive.WindowFrame) (bool, error) {
			a := jsonx.NewObject()
			a.Set("window_id", wid)
			flatFrame(a, "frame", frame)
			flatFrame(a, "expect", expect)
			v, err := h.Call(ctx, "", "place_window", a, 5*time.Second)
			if err != nil {
				return false, err
			}
			o, _ := jsonx.AsObject(v)
			return o != nil && o.Val("placed") == true, nil
		},
	}
}

func windowFrameOf(v any) screenlive.WindowFrame {
	o, _ := jsonx.AsObject(v)
	if o == nil {
		return screenlive.WindowFrame{}
	}
	num := func(k string) float64 { f, _ := o.Val(k).(float64); return f }
	return screenlive.WindowFrame{X: num("x"), Y: num("y"), Width: num("width"), Height: num("height")}
}

// flatFrame is placeWindow's flat(k, r): k_x, k_y, k_width, k_height.
func flatFrame(a *jsonx.Object, k string, r screenlive.WindowFrame) {
	a.Set(k+"_x", r.X)
	a.Set(k+"_y", r.Y)
	a.Set(k+"_width", r.Width)
	a.Set(k+"_height", r.Height)
}
