package app

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Settings → Data → Data Management's last line, as T3Code's one-click
// database cleanup: the database's size, and Reclaim space, which VACUUMs
// it (database-sqlite.ts reclaimSpace) and says how much it freed.

type ux25ReclaimState struct {
	asked bool
	bytes int64 // the size last fetched; 0 unknown
	busy  bool
}

func (a *App) ux25Reclaim(c *ui.Context, p *theme.Palette) {
	st := pageState[ux25ReclaimState](&a.sw, "ux25-reclaim")
	if !st.asked && a.client != nil {
		st.asked = true
		client := a.client
		go func() {
			n, err := client.StorageBytes(a.ctx)
			a.update(func() {
				if err == nil {
					st.bytes = n
				}
			})
		}()
	}
	T := i18n.T
	size := ""
	if st.bytes > 0 {
		size = aboutBytes(st.bytes)
	}
	sRow(c.Key("ux25-reclaim"), p, T("settings.data.database", "Database"), size, func() {
		if mgBtn(c.Key("reclaim"), p, btnOpt{V: btnOutline, Icon: siDataLoader2If(st.busy), Spin: st.busy, Disabled: st.busy || a.client == nil,
			Label: T("settings.data.reclaimSpace", "Reclaim space")}).Clicked() {
			a.ux25DoReclaim(st)
		}
	})
}

func (a *App) ux25DoReclaim(st *ux25ReclaimState) {
	st.busy = true
	client := a.client
	go func() {
		before, after, err := client.ReclaimSpace(a.ctx)
		a.update(func() {
			st.busy = false
			if err != nil {
				a.dataSToast(toastError, err.Error())
				return
			}
			st.bytes = after
			if freed := before - after; freed > 0 {
				a.dataSToast(toastSuccess, fmt.Sprintf(i18n.T("settings.data.reclaimed", "Freed %s"), aboutBytes(freed)))
			} else {
				a.dataSToast(toastSuccess, i18n.T("settings.data.nothingToReclaim", "Nothing to reclaim"))
			}
		})
	}()
}
