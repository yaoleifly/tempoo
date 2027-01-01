package app

import (
	"log"
	"runtime"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// pjPermScreen is App.tsx's isPermissionsVisible step: the first-launch
// PermissionsScreen, after the cinematic or alone for a returning user.
type pjPermScreen struct {
	decided bool
	shown   bool
	pres    presence
	st      permState
	// recOn is the Activity Recorder switch: off unless turned on here or
	// in Settings (X: @AnderLu29).
	recOn bool
}

// pjPermGOOS is runtime.GOOS; the e2e test forces "darwin".
var pjPermGOOS = runtime.GOOS

// pjPermAuto mirrors cvOnboardingAuto: tests force the step themselves.
var pjPermAuto = func() bool { return cvOnboardingAuto() }

// pjShowPermissions forces the step (tests, Settings "show again").
func (a *App) pjShowPermissions() {
	s := &a.pj().perm
	s.decided, s.shown = true, true
}

func (a *App) pjPermissionsGate(c *ui.Context, p *theme.Palette) {
	s := &a.pj().perm
	if !s.decided && a.settingsTree != nil {
		ob := a.cvApp().onb
		// Wait for the cinematic gate and, when it plays, for its end.
		if ob.decided && !ob.visible {
			s.decided = true
			o, _ := a.settingsTree["onboarding"].(map[string]any)
			if pjPermAuto() && pjPermGOOS == "darwin" && !truthy(o["permissionsDismissed"]) {
				s.shown = true
				ar, _ := a.settingsTree["activityRecorder"].(map[string]any)
				s.recOn = ar["enabled"] == true
				a.cgRevealHide() // fr: hideAllImmediately; pjPermissionsDone reveals
			}
		}
	}
	open := s.shown
	// No exit animation in Electron: unmount at once (a presence held
	// open for an exit nobody drives would never unmount).
	if !s.pres.shown(open) || !open {
		return
	}
	T := i18n.T
	ww, _ := c.Size()
	colW := min(416, ww-52)
	root := ui.Column(c.Key("pj-permissions")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Background).
		Padding(32.5, 26).Modal()
	// animate-in fade-in duration-300 (no exit animation in Electron).
	root.Opacity(s.pres.progress(root, open, 300e6, twDefault))
	mount := ui.Local(root, permMount{}, func() permMount { return permMount{} })
	now := c.Now()
	if s.st.data == nil || now.Sub(s.st.probed) >= permPollEvery {
		d := permProbe()
		s.st.data, s.st.probed = &d, now
	}
	c.After(permPollEvery - now.Sub(s.st.probed))
	root.Children(func() {
		ui.Scroll(c.Key("body")).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).Width(colW).AlignSelf(ui.Center).Gap(19.5).Padding(32.5, 0, 13, 0).Children(func() {
				ui.Column(c).Gap(9.75).Children(func() {
					ui.Text(c, T("settings.permissions.heading", "System permissions")).FontSize(19.5).FontWeight(500).LineHeight(26.0 / 19.5).TextColor(p.Foreground)
					for _, k := range []string{"onboardingIntro", "local"} {
						ui.Text(c, T("settings.permissions."+k, "")).FontSize(textSm).LineHeight(1.625).TextColor(p.MutedForeground).Wrap()
					}
				})
				a.permChecklist(c, p, &s.st, mount)
				a.pjRecorderRow(c, p, s)
			})
		})
		// The footer spans the screen (outside max-w-lg): Continue sits at the right edge.
		ui.Row(c).Shrink(0).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).
			Padding(13, 0, 6.5, 0).Children(func() {
			ui.Box(c)
			if pjPrimaryBtn(c.Key("continue"), p, T("settings.permissions.continue", "Continue"), false, false, false).Clicked() {
				a.pjPermissionsDone()
			}
		})
	})
}

// pjPermissionsDone is handlePermissionsComplete.
func (a *App) pjPermissionsDone() {
	s := &a.pj().perm
	s.shown = false
	cvLocalSet(cvLaunchedKey, "true")
	a.frRevealAfterPermissions() // fr_reveal.go: handlePermissionsComplete
	if a.settingsTree == nil {
		return
	}
	o, _ := a.settingsTree["onboarding"].(map[string]any)
	next := map[string]any{}
	for k, v := range o {
		next[k] = v
	}
	next["dismissed"], next["permissionsDismissed"] = true, true
	a.settingsTree["onboarding"] = next
	if cl := a.client; cl != nil {
		go func() { _ = cl.UpdateSettings(a.ctx, map[string]any{"onboarding": next}) }()
	}
}

// pjRecorderRow is the Activity Recorder's opt-in on the permissions step:
// what it does (records the screen, analyzes it with the chat model in the
// background) and a switch, off by default (X: @AnderLu29).
func (a *App) pjRecorderRow(c *ui.Context, p *theme.Palette, s *pjPermScreen) {
	T := i18n.T
	sGroup(c.Key("pj-recorder"), p, "", func() {
		if sSwitchRow(c, p, T("settings.activityRecorder.title", "Activity recorder"), T("settings.permissions.activityRecorderHint", ""), s.recOn, false) {
			a.pjSetRecorder(s, !s.recOn)
		}
	})
}

// pjSetRecorder stores the choice and starts or stops the recorder, as
// the Settings page's switch does.
func (a *App) pjSetRecorder(s *pjPermScreen, on bool) {
	s.recOn = on
	if a.settingsTree != nil {
		ar, _ := a.settingsTree["activityRecorder"].(map[string]any)
		next := map[string]any{}
		for k, v := range ar {
			next[k] = v
		}
		next["enabled"] = on
		a.settingsTree["activityRecorder"] = next
	}
	cl := a.client
	if cl == nil {
		return
	}
	go func() {
		if err := cl.ActivityRecorderUpdateConfig(a.ctx, map[string]any{"enabled": on}); err != nil {
			log.Printf("[Onboarding] activity recorder config: %v", err)
		}
		var err error
		if on {
			err = cl.ActivityRecorderStart(a.ctx)
		} else {
			err = cl.ActivityRecorderStop(a.ctx)
		}
		if err != nil {
			log.Printf("[Onboarding] activity recorder: %v", err)
		}
	}()
}
