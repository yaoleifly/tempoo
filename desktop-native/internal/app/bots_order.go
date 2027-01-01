package app

// The bots in the order a person puts them (X: @ycyc0421): with many of
// them, the few used most go to the top. A row in the sidebar's Bots group
// is dragged to its place, as a project's header is (w8_dnd.go); the order
// is the computer's, so the phones show it too. The default bot stays first
// and takes no part in it.

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// sbBotDrag is a bot's row dragged to reorder (its id).
type sbBotDrag struct{ id string }

type botsOrder struct {
	arranged *bool // the computer's word: a person's order, nil when it can't keep one
	// While a row drags: it, the order at the start and now, and the row
	// last swapped with, held while the pointer stays on it so that two
	// rows don't change places every frame.
	dragged        string
	initial, local []string
	over           string
	sawOver        bool
	// saving is the order on its way to the computer: a list read
	// meanwhile may not have it yet.
	saving []string
}

// botsInOrder is the bots with those ids changing places among themselves;
// the others stay where they are.
func botsInOrder(bots []api.BotProfile, ids []string) []api.BotProfile {
	if len(ids) == 0 {
		return bots
	}
	byID := make(map[string]api.BotProfile, len(bots))
	for _, b := range bots {
		byID[b.ID] = b
	}
	named := make([]api.BotProfile, 0, len(ids))
	in := make(map[string]bool, len(ids))
	for _, id := range ids {
		if b, ok := byID[id]; ok && !b.IsDefault && !in[id] {
			in[id] = true
			named = append(named, b)
		}
	}
	out := slices.Clone(bots)
	for i := range out {
		if in[out[i].ID] {
			out[i], named = named[0], named[1:]
		}
	}
	return out
}

// sbBotRowDrag makes a bot's row a source and a target of the reorder.
func (a *App) sbBotRowDrag(row ui.Element, bot *api.BotProfile, listed []api.BotProfile) {
	o := &a.bots.order
	if o.arranged == nil || bot.IsDefault {
		return
	}
	row.Drag(sbBotDrag{bot.ID})
	if row.Dragging() && o.dragged == "" {
		ids := make([]string, 0, len(listed))
		for i := range listed {
			if !listed[i].IsDefault {
				ids = append(ids, listed[i].ID)
			}
		}
		o.dragged, o.initial, o.local = bot.ID, ids, slices.Clone(ids)
	}
	z5ProjDragOpacity(row, o.dragged == bot.ID) // z5_projdrag.go: the dragged one at .4
	if _, ok := ui.Drop[sbBotDrag](row); ok {
		a.botsDragEnd()
		return
	}
	d, ok := ui.DragOver[sbBotDrag](row)
	if !ok || d.id != o.dragged || d.id == bot.ID {
		return
	}
	o.sawOver = true
	if o.over == bot.ID {
		return
	}
	o.over = bot.ID
	from, to := slices.Index(o.local, d.id), slices.Index(o.local, bot.ID)
	if from < 0 || to < 0 {
		return
	}
	o.local = slices.Insert(slices.Delete(slices.Clone(o.local), from, from+1), to, d.id)
	a.sbTouch()
}

// botsDragTick ends a reorder whose drag ended off every row, or that
// Escape gave up: the order it reached is kept, as a project's is.
func (a *App) botsDragTick(c *ui.Context) {
	o := &a.bots.order
	if o.dragged == "" {
		return
	}
	if _, ok := ui.DraggedValue[sbBotDrag](c); !ok {
		a.botsDragEnd()
		return
	}
	if !o.sawOver { // off the row it swapped with: back onto it swaps again
		o.over = ""
	}
	o.sawOver = false
}

func (a *App) botsDragEnd() {
	o := &a.bots.order
	if o.dragged == "" {
		return
	}
	was, now := o.initial, o.local
	o.dragged, o.initial, o.local, o.over, o.sawOver = "", nil, nil, "", false
	a.sbTouch()
	if !slices.Equal(was, now) {
		a.botsSaveOrder(now)
	}
}

// botsSaveOrder shows the order at once and has the computer keep it. No
// ids: back to the order the bots were made in.
func (a *App) botsSaveOrder(ids []string) {
	client := a.client
	if client == nil {
		return
	}
	o := &a.bots.order
	o.saving = ids
	arranged := len(ids) > 0
	o.arranged = &arranged
	a.bots.bots = botsInOrder(a.bots.bots, ids)
	a.sbTouch()
	go func() {
		err := client.OrderBots(a.ctx, ids)
		a.update(func() {
			if !slices.Equal(o.saving, ids) { // another order was made since
				return
			}
			o.saving = nil
			if err != nil {
				a.showError(d6ErrText(err))
			}
			a.botsChanged()
		})
	}()
}

// botsOrderMenu adds the way back to a bot's menu, once there is an order.
func (a *App) botsOrderMenu(m *ui.Menu) {
	if v := a.bots.order.arranged; v == nil || !*v {
		return
	}
	if m.Item(i18n.T("bots.sidebar.resetOrder", "Restore Default Order")).Chosen() {
		a.botsSaveOrder(nil)
	}
}
