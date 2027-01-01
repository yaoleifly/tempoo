package app

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// SOUL.md growing by itself (server-go/internal/soulgrow; Discord: fan): the
// last row of the Persona & memory card. A switch, how often, and what came
// of the last look. The setting is memory.soulGrowth, saved with the page.

func (a *App) d6GrowthFetch(st *d6State, mounted bool) {
	client := a.client
	if client == nil || st.growthIn || !st.growthAt.IsZero() && (!mounted || time.Since(st.growthAt) < d6Dedupe) {
		return
	}
	st.growthIn, st.growthAt = true, time.Now()
	go func() {
		g, err := client.SoulGrowth(a.ctx)
		a.update(func() {
			st.growthIn = false
			if err == nil && g.EveryDays > 0 { // an older server has no such route
				st.growth = g
			}
		})
	}()
}

// d6GrowthNow is the setting as the page has it: the server's until edited.
func (a *App) d6GrowthNow(st *d6State) (on bool, days int) {
	on, days = st.growth.Enabled, st.growth.EveryDays
	if m, ok := a.sw.get("memory.soulGrowth").(map[string]any); ok {
		if v, ok := m["enabled"].(bool); ok {
			on = v
		}
		if n := memNum(m["everyDays"], 0); n >= 1 {
			days = int(n)
		}
	}
	return on, days
}

func (a *App) d6GrowthSet(on bool, days int) {
	a.sw.set("memory.soulGrowth", map[string]any{"enabled": on, "everyDays": float64(days)})
}

func d6GrowthEvery(days int) string {
	T := i18n.T
	switch days {
	case 1:
		return T("settings.personal.growDay", "Every day")
	case 7:
		return T("settings.personal.growWeek", "Every week")
	case 14:
		return T("settings.personal.growWeeks", "Every 2 weeks")
	}
	return T("settings.personal.growDays", "Every {{count}} days", "count", g3FormatNum(float64(days)))
}

// d6GrowthLine is how the last look went, for Alma herself.
func d6GrowthLine(g *api.SoulGrowth) string {
	T := i18n.T
	for _, t := range g.Targets {
		if t.ID != "alma" {
			continue
		}
		switch {
		case t.Outcome == "failed":
			return T("settings.personal.growFailed", "Last look failed {{date}}: {{error}}", "date", d6When(t.LastRunAt), "error", t.Error)
		case t.Trait != "":
			return T("settings.personal.growAdded", "{{date}}: {{trait}}", "date", d6GrowthDay(t.TraitAt), "trait", t.Trait)
		case t.LastRunAt != "":
			return T("settings.personal.growNothing", "Looked {{date}}, nothing new.", "date", d6When(t.LastRunAt))
		}
	}
	return T("settings.personal.growNone", "Now and then, a line about what has changed is added to SOUL.md.")
}

func d6GrowthDay(day string) string {
	if t, err := time.ParseInLocation("2006-01-02", day, time.Local); err == nil {
		return fxSysShortDay(t, false)
	}
	return day
}

func (a *App) d6GrowthRow(c *ui.Context, p *theme.Palette, st *d6State) {
	label := i18n.T("settings.personal.grow", "Grows with you")
	on, days := a.d6GrowthNow(st)
	desc := ""
	if on {
		desc = d6GrowthLine(st.growth)
	}
	sRow(c.Key("d6-growth"), p, label, desc, func() {
		if on {
			steps := []int{1, 3, 7, 14}
			if !slices.Contains(steps, days) {
				steps = append(steps, days)
			}
			opts := make([]selOpt, len(steps))
			for i, n := range steps {
				opts[i] = selOpt{g3FormatNum(float64(n)), d6GrowthEvery(n)}
			}
			if v, ok := a.sw.sSelect(c, p, "d6-growth-every", g3FormatNum(float64(days)), opts); ok {
				for _, n := range steps {
					if v == g3FormatNum(float64(n)) && n != days {
						a.d6GrowthSet(on, n)
					}
				}
			}
		}
		if sSwitch(c.Key("switch"), p, label, on) {
			a.d6GrowthSet(!on, days)
		}
	})
}
