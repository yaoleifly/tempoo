package app

// Settings → Remote Access, RemoteLaunchFields (MobileRelaySettings.tsx):
// what opens on launch, and client-only mode; and RemoteLaunchNotice.tsx,
// the "couldn't reach <host>" toast with its retry.

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// gd1FieldsState is the section's own state: startedClientOnly (the mode
// as the section mounted; a different saved value needs a restart) and
// the save error.
type gd1FieldsState struct {
	mounted           bool
	startedClientOnly bool
	err               string
}

// gd1Stored is settings.remoteLaunch as the window has it.
func (a *App) gd1Stored() gd1RemoteLaunch {
	return gd1NormalizeRemoteLaunch(a.sw.saved["remoteLaunch"])
}

// gd1RemoteLaunchFields are what Alma opens on launch and the client-only
// switch (which needs a remembered computer), then the restart it asks for.
func (a *App) gd1RemoteLaunchFields(c *ui.Context, p *theme.Palette, hostCount int) {
	T := i18n.T
	st := pageState[gd1FieldsState](&a.sw, "gd1-launch")
	cur := a.gd1Stored()
	if !st.mounted {
		st.mounted, st.startedClientOnly = true, cur.ClientOnly
	}
	sRowOf(c.Key("gd1-open"), p, sRowSpec{title: T("remoteHandoff.launch", "On launch, open"), control: func() {
		box := ui.Box(c)
		if cur.ClientOnly {
			box.Opacity(0.5) // disabled:opacity-50
			a.sw.selState("gd1-open-on-launch").open = false
		}
		box.Children(func() {
			v, ok := a.sw.rowSelect(c, p, "gd1-open-on-launch", cur.OpenOnLaunch, []selOpt{
				{gd1OpenLastRemote, T("remoteHandoff.launchLastRemote", "The computer I was last in")},
				{gd1OpenLocal, T("remoteHandoff.launchLocal", "This computer")},
				{gd1OpenAsk, T("remoteHandoff.launchAsk", "Ask every time")},
			})
			if ok && !cur.ClientOnly && v != cur.OpenOnLaunch {
				a.gd1SaveFields(st, cur, map[string]any{"openOnLaunch": v})
			}
		})
	}})
	needsHost := hostCount == 0 && !cur.ClientOnly
	hint := T("remoteHandoff.clientOnlyHint", "Alma runs no agents here and goes straight to the other computer.")
	if needsHost {
		hint = T("remoteHandoff.clientOnlyNeedsHost", "Add a computer first.")
	}
	title := T("remoteHandoff.clientOnly", "Use this computer only as a client")
	sRowOf(c.Key("gd1-client-only"), p, sRowSpec{title: title, desc: hint, alert: st.err, control: func() {
		if w7DisabledSwitch(c, p, title, cur.ClientOnly, needsHost) {
			a.gd1SaveFields(st, cur, map[string]any{"clientOnly": !cur.ClientOnly})
		}
	}})
	if cur.ClientOnly != st.startedClientOnly {
		sRowOf(c.Key("gd1-restart"), p, sRowSpec{title: T("remoteHandoff.restartToApply", "Restart Alma to apply"), control: func() {
			if sButton(c.Key("gd1-restart-now"), p, btnOutlineSm, T("remoteHandoff.restart", "Restart now"), false).Clicked() {
				a.gd1Relaunch(gd1Argv()[1:])
			}
		}})
	}
}

// gd1SaveFields is the section's save: updateSettings({remoteLaunch:
// {openOnLaunch, clientOnly, ...patch}}), at once (not through the
// window's Save button).
func (a *App) gd1SaveFields(st *gd1FieldsState, cur gd1RemoteLaunch, patch map[string]any) {
	st.err = ""
	rl := map[string]any{"openOnLaunch": cur.OpenOnLaunch, "clientOnly": cur.ClientOnly}
	for k, v := range patch {
		rl[k] = v
	}
	client, s := a.client, &a.sw
	if client == nil {
		st.err = "alma api: not connected"
		return
	}
	go func() {
		err := client.UpdateSettings(a.ctx, map[string]any{"remoteLaunch": rl})
		a.update(func() {
			if err != nil {
				st.err = err.Error()
				return
			}
			for _, m := range []map[string]any{s.saved, s.local, a.settingsTree} {
				if m == nil {
					continue
				}
				next := map[string]any{}
				if prev, ok := m["remoteLaunch"].(map[string]any); ok {
					for k, v := range prev {
						next[k] = v
					}
				}
				for k, v := range rl {
					next[k] = v
				}
				m["remoteLaunch"] = next
			}
		})
	}()
}

// gd1Notice is RemoteLaunchNotice's toast: the launch could not reach the
// remembered host and opened this computer's Alma instead.
func (a *App) gd1Notice(hostID, host, errMsg string, retryFailed bool) {
	title := i18n.T("remoteHandoff.unreachable", "Couldn’t reach {{host}}, opened this computer’s Alma instead", "host", host)
	if retryFailed {
		title = i18n.T("remoteHandoff.retryFailed", "Still can’t reach {{host}}", "host", host)
	}
	it := a.c2PushKeyedToast("remote-launch-"+hostID, szToastWarning, title, errMsg)
	it.left = 30 * time.Second
	it.action = i18n.T("remoteHandoff.retry", "Retry")
	it.onAction = func() {
		go func() {
			if err := a.gd1OpenRemoteHost(hostID); err != nil {
				msg := err.Error()
				a.update(func() { a.gd1Notice(hostID, host, msg, true) })
			}
		}()
	}
}
