package app

import (
	"fmt"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Auto-settle, as T3Code's: threads left in the Inbox with nothing new for
// chat.autoSettleDays days are marked Done, so the list keeps to what is
// still going on. A thread someone gave a status (To Do, In Progress), a
// favorite, a pinned one, the open one and one still replying are left be.
// Off unless chosen; checked as the threads load and every hour after.

const ux25SettlePath = "chat.autoSettleDays"

// ux25SettleBatch caps one pass, so a first run over a long history
// doesn't send a storm of patches.
const ux25SettleBatch = 100

func (a *App) ux25SettleDays() int {
	chat, _ := a.settingsTree["chat"].(map[string]any)
	switch v := chat["autoSettleDays"].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

// ux25AutoSettle marks the stale Inbox threads Done; it returns their ids.
func (a *App) ux25AutoSettle(now time.Time) []string {
	days := a.ux25SettleDays()
	if days <= 0 || !a.threadsReady {
		return nil
	}
	cut := now.Add(-time.Duration(days) * 24 * time.Hour)
	activeLeads := a.sbGtdActiveLeads()
	leadParents := a.sbLeadParentMap()
	byID := make(map[string]*api.Thread, len(a.threads))
	for i := range a.threads {
		byID[a.threads[i].ID] = &a.threads[i]
	}
	statusMemo := make(map[string]string, len(a.threads))
	var ids []string
	for i := range a.threads {
		t := &a.threads[i]
		if t.ID == a.current || t.IsGenerating || a.sbThreadWorking(t.ID) || t.IsFavorited || t.IsFavoritePinned ||
			t.SidebarPinSlot != nil || a.goneThreads[t.ID] || sbIsRun(t) {
			continue
		}
		if m := sbThreadMeta(t); m.AutoSettleOff || m.GtdStatus != "" && m.GtdStatus != "inbox" {
			continue
		}
		// Active Leads and children of active/in-progress Leads surface in In Progress, not Inbox.
		if st, _ := a.sbGtdEffectiveStatus(t, activeLeads, leadParents, byID, statusMemo); st != "inbox" {
			continue
		}
		u := sbParseTime(t.UpdatedAt)
		if u.IsZero() || u.After(cut) {
			continue
		}
		ids = append(ids, t.ID)
		if len(ids) == ux25SettleBatch {
			break
		}
	}
	if len(ids) > 0 {
		a.sbSetStatus(ids, "done")
	}
	return ids
}

// ux25SettleLoaded runs a pass as the threads load, and starts the hourly
// one the first time.
func (a *App) ux25SettleLoaded() {
	a.ux25AutoSettle(time.Now())
	if a.ux25SettleTimer {
		return
	}
	a.ux25SettleTimer = true
	var tick func()
	tick = func() {
		a.update(func() { a.ux25AutoSettle(time.Now()) })
		time.AfterFunc(time.Hour, tick)
	}
	time.AfterFunc(time.Hour, tick)
}

// ux25AutoSettleRow is the setting, a row of Settings → Chat's Context.
func (a *App) ux25AutoSettleRow(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	T := i18n.T
	cur := "0"
	if v, ok := s.get(ux25SettlePath).(float64); ok && v > 0 {
		cur = strconv.Itoa(int(v))
	}
	opts := []selOpt{{"0", T("settings.chat.autoSettle.off", "Off")}}
	for _, d := range []int{3, 7, 14, 30} {
		opts = append(opts, selOpt{strconv.Itoa(d), fmt.Sprintf(T("settings.chat.autoSettle.days", "After %d days"), d)})
	}
	a2Mark(c, p, "settings-chat-auto-settle", sRowOf(c.Key("auto-settle"), p, sRowSpec{ // a2_anchor.go
		title: T("settings.chat.autoSettle.title", "Mark inactive threads Done"),
		desc:  T("settings.chat.autoSettle.description", "Inbox threads with no activity for a while move to Done."),
		reset: s.resetFor(ux25SettlePath),
		control: func() {
			if v, ok := s.rowSelect(c, p, "auto-settle", cur, opts); ok && v != cur {
				n, _ := strconv.Atoi(v)
				s.set(ux25SettlePath, float64(n))
			}
		}}))
}

// ---- ux45: per-thread opt-out ----
//
// T3Code's thread menu turns auto-settle off for one thread. With
// auto-settle on, Alma's menu does the same: Don't mark Done when inactive
// keeps a thread out of the pass, Mark Done when inactive lets it back in.

// ux45Label is the menu item for t, while auto-settle is on.
func (a *App) ux45Label(t *api.Thread) (string, bool) {
	if a.ux25SettleDays() <= 0 || sbIsRun(t) {
		return "", false
	}
	if sbThreadMeta(t).AutoSettleOff {
		return i18n.T("sidebar.contextMenu.autoSettleOn", "Mark Done when inactive"), true
	}
	return i18n.T("sidebar.contextMenu.autoSettleOff", "Don't mark Done when inactive"), true
}

// ux45Toggle flips t's opt-out.
func (a *App) ux45Toggle(t *api.Thread) {
	a.sbPatchMeta(t.ID, map[string]any{"autoSettleOff": !sbThreadMeta(t).AutoSettleOff})
}
