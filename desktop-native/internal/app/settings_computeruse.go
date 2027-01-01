package app

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ComputerUseSettings.tsx: the helper's status and permissions, a setup
// test, the three computerUse* toggles, and the approved-apps list with
// its revoke confirmation.

func init() { settingsPages["computer-use"] = (*App).settingsComputerUse }

type cuState struct {
	asked      bool
	helper     *api.CUStatus
	perms      *api.CUPermissions
	ping       *api.CUPing
	approvals  []api.CUApproval
	pingGen    int
	granting   bool
	testBusy   bool
	testResult string

	revoke   g4Dlg
	revokeID string
}

// cuLoad is the SWR fetches: the status (and, once the helper is there,
// its permissions and ping) and the approvals.
func (a *App) cuLoad(st *cuState, helper, approvals bool) {
	if a.client == nil {
		return
	}
	client, ctx := a.client, a.ctx
	if helper {
		go func() {
			h, err := client.CUStatus(ctx)
			if err != nil {
				return
			}
			a.update(func() {
				st.helper = h
				if h.Available {
					a.cuLoadPerms(st)
					a.cuLoadPing(st)
				}
			})
		}()
	}
	if approvals {
		go func() {
			list, err := client.CUApprovals(ctx)
			if err != nil {
				return
			}
			a.update(func() { st.approvals = list })
		}()
	}
}

func (a *App) cuLoadPerms(st *cuState) {
	client, ctx := a.client, a.ctx
	go func() {
		pm, err := client.CUPermissions(ctx)
		if err != nil {
			return
		}
		a.update(func() { st.perms = pm })
	}()
}

// cuLoadPing fetches the ping and, as refreshInterval: 15_000 does, again
// every 15s while the Settings window is open; the permissions and the
// approved apps come along, so the page keeps up on its own.
func (a *App) cuLoadPing(st *cuState) {
	st.pingGen++
	gen := st.pingGen
	client, ctx := a.client, a.ctx
	go func() {
		pg, err := client.CUPing(ctx)
		a.update(func() {
			if err == nil {
				st.ping = pg
			}
			if gen != st.pingGen {
				return
			}
			time.AfterFunc(15*time.Second, func() {
				a.update(func() {
					if gen == st.pingGen && a.sw.pages != nil && pageState[cuState](&a.sw, "computer-use") == st && st.helper != nil && st.helper.Available {
						a.cuLoadPing(st)
						a.cuLoadPerms(st)
						a.cuLoad(st, false, true)
					}
				})
			})
		})
	}()
}

func cuRelative(iso *string) string {
	if iso == nil || *iso == "" {
		return g4T("settings.computerUse.never", "never")
	}
	t, err := time.Parse(time.RFC3339Nano, *iso)
	if err != nil {
		return g4T("settings.computerUse.never", "never")
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return g4T("settings.computerUse.justNow", "just now")
	case d < time.Hour:
		return g4T("settings.computerUse.minutesAgo", "{{n}}m ago", "n", int(math.Round(d.Minutes())))
	case d < 24*time.Hour:
		return g4T("settings.computerUse.hoursAgo", "{{n}}h ago", "n", int(math.Round(d.Hours())))
	}
	return g4T("settings.computerUse.daysAgo", "{{n}}d ago", "n", int(math.Round(d.Hours()/24)))
}

func (a *App) settingsComputerUse(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[cuState](s, "computer-use")
	if !st.asked {
		st.asked = true
		a.cuLoad(st, true, true)
	}

	sgStack(c, func() {
		sGroup(c.Key("setup"), p, "", func() { a.cuSetup(c, p, st) })
		sGroup(c.Key("use"), p, "", func() {
			strict := s.get("computerUseStrictApproval") == true
			if sSwitchRow(c.Key("cu-strict"), p, g4T("settings.computerUse.strictTitle", "Ask before each new app"), g4T("settings.computerUse.strictDesc", ""), strict, false) {
				s.set("computerUseStrictApproval", !strict)
			}
			pip := s.get("computerUsePipEnabled") != false
			a2Mark(c, p, "settings-cu-pip", ui.Column(c.Key("cu-pip")).Children(func() {
				if sSwitchRow(c, p, g4T("settings.computerUse.pipTitle", "Picture-in-picture"), g4T("settings.computerUse.pipDesc", ""), pip, false) {
					a.cuSetPip(!pip)
				}
			}))
		})
		sGroup(c.Key("apps"), p, g4T("settings.computerUse.approvedApps", "Approved apps"), func() { a.cuApps(c, p, st) })
		sAdvanced(c, p, "computer-use", nil, func() {
			logging := s.get("computerUseActionLogging") == true
			if sSwitchRow(c.Key("cu-log"), p, g4T("settings.computerUse.actionLogTitle", "Keep a log of actions"), g4T("settings.computerUse.actionLogDesc", ""), logging, false) {
				s.set("computerUseActionLogging", !logging)
			}
		})
	})

	a.g4Modal(c, p, "cu-revoke", &st.revoke, true, func(panel ui.Element) {
		g4AlertHeader(c, p, g4T("settings.computerUse.revokeTitle", "Revoke approval?"), func() {
			g4Rich(c, textSm, 16.25, p.MutedForeground,
				g4T("settings.computerUse.revokeDesc1", ""), "`"+st.revokeID+"`", g4T("settings.computerUse.revokeDesc2", ""))
		})
		g4AlertFooter(c, func() {
			if g4Btn(c.Key("cu-revoke-cancel"), p, g4B{v: g4Outline, label: g4T("common.cancel", "Cancel")}).Clicked() {
				st.revoke.open = false
			}
			if g4Btn(c.Key("cu-revoke-ok"), p, g4B{v: g4Danger, label: g4T("settings.computerUse.revoke", "Revoke")}).Clicked() && st.revoke.open {
				st.revoke.open = false
				a.cuRevoke(st, st.revokeID)
			}
		})
	})
}

func (a *App) cuGrant(st *cuState) {
	if a.client == nil {
		return
	}
	st.granting = true
	client, ctx := a.client, a.ctx
	go func() {
		err := client.CUGrant(ctx)
		a.update(func() {
			st.granting = false
			if err != nil {
				return
			}
			// Give the user a beat to react to the macOS dialog, then poll.
			time.AfterFunc(2500*time.Millisecond, func() { a.update(func() { a.cuLoadPerms(st) }) })
		})
	}()
}

func (a *App) cuRevoke(st *cuState, id string) {
	if a.client == nil || id == "" {
		return
	}
	client, ctx := a.client, a.ctx
	go func() {
		if err := client.CURevoke(ctx, id); err != nil {
			return
		}
		a.update(func() { a.cuLoad(st, false, true) })
	}()
}

// cuRunTest is runTest: status, then ping and permissions, as lines.
func (a *App) cuRunTest(st *cuState) {
	if a.client == nil {
		return
	}
	st.testBusy, st.testResult = true, ""
	client, ctx := a.client, a.ctx
	go func() {
		res := func() string {
			s, err := client.CUStatus(ctx)
			if err != nil {
				return "✗ " + d6ErrText(err)
			}
			if !s.Available {
				return g4T("settings.computerUse.helperNotFound", "Helper not found. Reinstall Alma.")
			}
			pg, err := client.CUPing(ctx)
			if err != nil {
				return "✗ " + d6ErrText(err)
			}
			pm, err := client.CUPermissions(ctx)
			if err != nil {
				return "✗ " + d6ErrText(err)
			}
			bits := []string{g4T("settings.computerUse.helperAlive", "✓ Helper v{{version}} alive (uptime {{uptime}}s)",
				"version", pg.Version, "uptime", pg.UptimeS)}
			if pm.Accessibility {
				bits = append(bits, g4T("settings.computerUse.axGranted", "✓ Accessibility permission granted"))
			} else {
				bits = append(bits, g4T("settings.computerUse.axMissing", "✗ Accessibility permission missing"))
			}
			if pm.ScreenRecording {
				bits = append(bits, g4T("settings.computerUse.srGranted", "✓ Screen Recording permission granted"))
			} else {
				bits = append(bits, g4T("settings.computerUse.srMissing", "✗ Screen Recording permission missing"))
			}
			return strings.Join(bits, "\n")
		}()
		a.update(func() { st.testBusy, st.testResult = false, res })
	}()
}

// cuSetup is what Computer Use stands on: the helper, its two macOS
// permissions, and a check of all three.
func (a *App) cuSetup(c *ui.Context, p *theme.Palette, st *cuState) {
	helper := sRowSpec{title: g4T("settings.computerUse.helperSection", "Helper"), desc: g4T("settings.computerUse.helperDesc", ""), control: func() {
		switch {
		case st.ping != nil:
			sValue(c, p, g4T("settings.computerUse.helperRunning", "Running · v{{version}}", "version", st.ping.Version))
		case st.helper != nil && !st.helper.Available:
			sValue(c, p, g4T("settings.computerUse.helperMissing", "Not found"))
		}
	}}
	if st.helper != nil && !st.helper.Available {
		helper.alert = g4T("settings.computerUse.helperPathMissing", "")
	}
	sRowOf(c.Key("helper"), p, helper)

	pm := st.perms
	perm := func(id, label, alert string, ok bool, give func()) {
		sRowOf(c.Key(id), p, sRowSpec{title: label, alert: alert, control: func() {
			if pm == nil {
				return
			}
			if ok && alert == "" {
				sValue(c, p, g4T("settings.computerUse.allowed", "Allowed"))
				return
			}
			if sButton(c.Key("allow"), p, btnOutlineSm, g4T("settings.computerUse.allow", "Allow…"), st.granting).Clicked() {
				give()
			}
		}})
	}
	guard := ""
	if pm != nil && pm.FocusGuard != nil && pm.FocusGuard.ArmFailures > 0 {
		guard = g4T("settings.computerUse.focusGuardBody", "")
	}
	perm("cu-ax", g4T("settings.computerUse.accessibility", "Accessibility"), guard, pm != nil && pm.Accessibility, func() { a.cuGrant(st) })
	perm("cu-sr", g4T("settings.computerUse.screenRecording", "Screen Recording"), "", pm != nil && pm.ScreenRecording, func() {
		openExternal(permPrivacyPaneURL("Privacy_ScreenCapture"))
	})

	check := sRowSpec{title: g4T("settings.computerUse.testMySetup", "Test my setup"), control: func() {
		if mgBtn(c.Key("cu-test"), p, btnOpt{V: btnOutlineSm, Label: g4T("settings.computerUse.test", "Test"), Spin: st.testBusy, Disabled: st.testBusy}).Clicked() && !st.testBusy {
			a.cuRunTest(st)
		}
	}}
	if st.testResult != "" {
		check.below = func() { g4Xs(c, st.testResult, p.MutedForeground) }
	}
	sRowOf(c.Key("check"), p, check)
}

// cuSetPip switches the floating view. Switching off retires the live panel
// immediately (both Computer Use and browser mirrors when browserAutoPip
// follows this setting).
func (a *App) cuSetPip(on bool) {
	a.sw.set("computerUsePipEnabled", on)
	if on {
		return
	}
	if a.sw.raw("chat.browserAutoPip") == nil {
		a.bpPipRetireBrowser()
	}
	if a.client != nil {
		client, ctx := a.client, a.ctx
		go func() { _ = client.CUInvalidatePip(ctx, "computer:desktop") }()
	}
}

// cuApps is the apps Alma may work, each with the way to take that back.
func (a *App) cuApps(c *ui.Context, p *theme.Palette, st *cuState) {
	if len(st.approvals) == 0 {
		sBlock(c.Key("none"), p, func() { g4Sm(c, g4T("settings.computerUse.noApprovedApps", ""), p.MutedForeground) })
		return
	}
	for _, ap := range st.approvals {
		name := ap.BundleID
		if ap.AppName != nil && *ap.AppName != "" {
			name = *ap.AppName
		}
		sRow(c.Key(ap.BundleID), p, name, g4T("settings.computerUse.usedLast", "{{count}}× used · last {{last}}",
			"count", ap.UseCount, "last", cuRelative(ap.LastUsedAt)), func() {
			if sButton(c.Key("revoke"), p, btnDanger, g4T("settings.computerUse.revoke", "Revoke"), false).Clicked() {
				st.revokeID, st.revoke.open = ap.BundleID, true
			}
		})
	}
}
