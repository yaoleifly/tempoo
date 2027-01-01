package app

// Per-model API keys (yetone/alma-releases#894, Discord: vito wang): a
// gateway that issues one key per model family keeps a single provider,
// with a key per family. Folded by default under the provider's own
// settings: most providers have one key.
//
// The server never shows a stored key: each route comes back with its
// key blank and hasKey set, and a route sent back with a blank key keeps
// the key it has. So a row edits its models freely, and its key field is
// only for a new key.

import (
	"crypto/rand"
	"encoding/hex"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// provKeyRow is one route being edited.
type provKeyRow struct {
	id, name   string
	models     string // ids and patterns, comma separated
	key        string // a new key; "" keeps the stored one
	hasKey     bool
	dirty      bool
	focusModel bool
	focusKey   bool
}

// provKeyRoutes is the rows of each provider shown since the page opened.
var provKeyRoutes = struct{ rows map[string][]*provKeyRow }{map[string][]*provKeyRow{}}

func provKeyRowsFrom(routes []api.ProvKeyRoute) []*provKeyRow {
	out := make([]*provKeyRow, 0, len(routes))
	for _, r := range routes {
		out = append(out, &provKeyRow{id: r.ID, name: r.Name, models: strings.Join(append(append([]string{}, r.Models...), r.ModelPatterns...), ", "), hasKey: r.HasKey})
	}
	return out
}

// provSplitModels splits a row's text into exact ids and `*` patterns.
func provSplitModels(s string) (models, patterns []string) {
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '\n' || r == ' ' || r == '\t' }) {
		if strings.Contains(f, "*") {
			patterns = append(patterns, f)
		} else {
			models = append(models, f)
		}
	}
	return models, patterns
}

// provKeyRoutesBody is the keyRoutes a write sends: complete rows only (a
// row needs models and a key, stored or new); nil for none.
func provKeyRoutesBody(rows []*provKeyRow) any {
	var out []map[string]any
	for _, r := range rows {
		models, patterns := provSplitModels(r.models)
		if len(models)+len(patterns) == 0 || (r.key == "" && !r.hasKey) {
			continue
		}
		m := map[string]any{"id": r.id, "apiKey": strings.TrimSpace(r.key), "models": append([]string{}, models...)}
		if r.name != "" {
			m["name"] = r.name
		}
		if len(patterns) > 0 {
			m["modelPatterns"] = patterns
		}
		out = append(out, m)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func provKeyRouteID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "r" + hex.EncodeToString(b[:])
}

// provKeyRoutesSave writes the rows; a new key, once stored, leaves its
// field (the row then shows it as saved).
func (a *App) provKeyRoutesSave(st *provState, id string) {
	rows := provKeyRoutes.rows[id]
	sent := map[*provKeyRow]string{}
	for _, r := range rows {
		r.dirty = false
		if r.key != "" {
			sent[r] = r.key
		}
	}
	body := provKeyRoutesBody(rows)
	if a.client == nil {
		return
	}
	client := a.client
	go func() {
		out, err := client.ProvUpdate(a.ctx, id, map[string]any{"keyRoutes": body})
		a.update(func() {
			if err != nil {
				a.showError(d6ErrText(err))
				return
			}
			stored := map[string]bool{}
			if out != nil {
				for _, r := range out.KeyRoutes {
					stored[r.ID] = r.HasKey
				}
			}
			for r, k := range sent {
				if stored[r.id] && r.key == k {
					r.key, r.hasKey = "", true
				}
			}
			a.provLoad(st)
		})
	}()
}

// provKeyRoutesRow is the keys that only some of the models use.
func (a *App) provKeyRoutesRow(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig) {
	id := prov.ID
	if provKeyRoutes.rows[id] == nil {
		provKeyRoutes.rows[id] = provKeyRowsFrom(prov.KeyRoutes)
	}
	rows := provKeyRoutes.rows[id]
	spec := sRowSpec{title: provT("settings.providersUi.keyRoutes"), desc: provT("settings.providersUi.keyRoutesHint"), control: func() {
		if sButton(c.Key("add"), p, btnOutlineSm, provT("settings.providersUi.addKeyRoute"), false).Clicked() {
			provKeyRoutes.rows[id] = append(rows[:len(rows):len(rows)], &provKeyRow{id: provKeyRouteID()})
		}
	}}
	if len(rows) > 0 {
		spec.below = func() {
			save := false
			ui.Column(c).Gap(sgIconX).Children(func() {
				for i, r := range rows {
					ui.Row(c.Key("kr-" + r.id)).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
						m := provInput(c.Key("models"), p, &r.models, provT("settings.providersUi.keyRouteModels")).Grow(3).Basis(0).MinWidth(0)
						if m.Changed() {
							r.dirty = true
						}
						if r.focusModel && !m.Focused() && r.dirty {
							save = true
						}
						r.focusModel = m.Focused()
						ph := provT("settings.providersUi.enterApiKeyPlaceholder")
						if r.hasKey {
							ph = "•••••••• " + provT("settings.providersUi.keyRouteSaved")
						}
						k := provInput(c.Key("key"), p, &r.key, ph).Password().Grow(2).Basis(0).MinWidth(0)
						if k.Changed() {
							r.dirty = true
						}
						if r.focusKey && !k.Focused() && r.dirty {
							save = true
						}
						r.focusKey = k.Focused()
						if sItemDel(c.Key("del"), p, siProvTrash2, provT("common.delete"), 1) {
							provKeyRoutes.rows[id] = append(rows[:i:i], rows[i+1:]...)
							save = true
						}
					})
				}
			})
			if save {
				a.provKeyRoutesSave(st, id)
			}
		}
	}
	provRow(c, p, "keyroutes", spec)
}
