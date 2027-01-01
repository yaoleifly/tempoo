package app

import (
	"context"
	"encoding/json"
	"net/url"
	"sync"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// The settings and providers sockets (src/lib/settingsSync.ts,
// src/lib/providerSync.ts): changes made elsewhere (another client, a
// skill's `alma config`, the server itself) reach the native windows.
//
// theme_preview: the Settings window and the main window share one
// settings tree here, so a local pick is already live; the socket carries
// it to (and from) other clients, as settingsSyncClient does.

// syncSocketsStart opens /ws/settings and /ws/providers for client; they
// reconnect with the socket's backoff until a.ctx ends.
func (a *App) syncSocketsStart(client *api.Client) {
	set := &api.Socket{URL: client.WSURL("/ws/settings")}
	set.OnEvent = func(ev api.Event) { a.syncSettingsEvent(client, ev) }
	set.OnConnect = func() { a.relaySignInFetch(client) } // relay_signin.go
	syncSettingsSockets.Store(a, set)
	go set.Run(a.ctx)

	prov := &api.Socket{URL: client.WSURL("/ws/providers")}
	prov.OnEvent = func(ev api.Event) {
		switch ev.Type {
		case "provider_created", "provider_updated", "provider_deleted":
			a.syncProvidersChanged(client)
		}
	}
	syncProviderSockets.Store(a, prov)
	go prov.Run(a.ctx)
}

// syncSettingsSockets is each App's /ws/settings socket, for sends.
var syncSettingsSockets sync.Map // *App → *api.Socket

// syncProviderSockets is each App's /ws/providers socket, for reconnect kicks.
var syncProviderSockets sync.Map // *App → *api.Socket

// syncSocketsKick wakes /ws/settings and /ws/providers out of reconnect
// backoff immediately (e.g. after a live sidecar ↔ daemon handoff).
func (a *App) syncSocketsKick() {
	if v, ok := syncSettingsSockets.Load(a); ok {
		v.(*api.Socket).Kick()
	}
	if v, ok := syncProviderSockets.Load(a); ok {
		v.(*api.Socket).Kick()
	}
}

// syncSendThemePreview is settingsSyncClient.sendThemePreview: dropped
// while the socket is down.
func (a *App) syncSendThemePreview(name string) {
	v, ok := syncSettingsSockets.Load(a)
	if !ok {
		return
	}
	var tn any
	if name != "" {
		tn = name
	}
	sock, ctx := v.(*api.Socket), a.ctx
	go sock.SendRaw(ctx, map[string]any{"type": "theme_preview", "themeName": tn, "timestamp": time.Now().UTC().Format(time.RFC3339Nano)})
}

// syncSettingsEvent runs on the socket goroutine.
func (a *App) syncSettingsEvent(client *api.Client, ev api.Event) {
	switch ev.Type {
	case "settings_updated":
		// useSettings mutates with the normalized broadcast; the load
		// path normalizes, and the Settings window keeps unsaved edits
		// (settings.go: a dirty local survives a new tree). The saved
		// theme is re-applied over any preview.
		a.update(func() {
			if d := a.tcStore(); d.preview != nil {
				d.preview, d.gen = nil, d.gen+1
			}
		})
		a.loadSettings(client)
	case "theme_preview":
		var name string
		_ = json.Unmarshal(ev.ThemeName, &name) // null → the default theme
		a.update(func() {
			d := a.tcStore()
			d.preview, d.gen = &name, d.gen+1
			a.tcInvalidateMain()
		})
	case "labels_updated":
		// GTDSidebar mutateLabels.
		a.update(func() {
			if a.sb.inited {
				a.uiSFetchLabels(&a.sb.lp.labels)
			}
		})
	case "custom_themes_updated":
		// Refresh custom themes whenever created, refined, or deleted via API
		// (e.g. by the theme-creator skill) so active palettes repaint live.
		a.update(func() {
			a.tcLoadCustoms(true)
		})
	case "plugin_updates_available":
		// usePluginUpdates: the badge's list.
		var list []json.RawMessage
		if json.Unmarshal(ev.Data, &list) == nil {
			n := len(list)
			a.update(func() { a.sb.proj.pluginN = n })
		} else {
			a.update(a.sbFetchPluginUpdates)
		}
	case "relay_sign_in":
		var in api.MobileRelaySignIn
		if json.Unmarshal(ev.Data, &in) == nil {
			a.relaySignInTake(in)
		}
	case "plugin_settings_updated":
		// Chat.tsx: reload an enabled plugin, then re-activate the thread
		// so its UI (status bar) refreshes.
		var d struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(ev.Data, &d) != nil || d.ID == "" {
			return
		}
		a.syncReloadPlugin(client, d.ID)
	}
}

// syncProvidersChanged is useModelsWithSync / useProvidersWithSync's
// mutate: the model list, and the Settings providers list if it is loaded.
func (a *App) syncProvidersChanged(client *api.Client) {
	go a.loadModels(client)
	a.update(func() {
		st := pageState[provState](&a.sw, "providers")
		if st != nil && st.loaded {
			a.provLoad(st)
		}
		a.fxTeamModelsRefetch() // fx_team.go: Team's Default model list
		// fx_agentsmodels.go: Agents' model list
		a.fxAgentsModelsRefetch()
		// The composer's gauge asks again: a model's context window set
		// in Settings → Providers is the gauge's denominator, and until a
		// thread or model switch it kept the old one (Discord: Blues).
		a.ctxKey = ""
		a.cvPanesAsk("")
		a.cv.provDirty = true // the no-model guidance re-reads the provider list
	})
}

func (a *App) syncReloadPlugin(client *api.Client, id string) {
	ctx := a.ctx
	id = url.PathEscape(id)
	var p struct {
		Enabled bool `json:"enabled"`
	}
	if client.SyncDo(ctx, "GET", "/api/plugins/"+id, nil, &p) != nil || !p.Enabled {
		return
	}
	if client.SyncDo(ctx, "POST", "/api/plugins/"+id+"/disable", nil, nil) != nil {
		return
	}
	if client.SyncDo(ctx, "POST", "/api/plugins/"+id+"/enable", nil, nil) != nil {
		return
	}
	done := make(chan string, 1)
	a.update(func() { done <- a.current })
	select {
	case tid := <-done:
		if tid != "" {
			_ = client.SyncDo(context.WithoutCancel(ctx), "POST", "/api/threads/"+tid+"/activate", nil, nil)
		}
	case <-ctx.Done():
	}
}
