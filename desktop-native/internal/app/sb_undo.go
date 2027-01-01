package app

// Quiet inline sidebar footer undo cue ("Done, ⌘Z to undo" / "Archived 6,
// ⌘Z to undo") + global ⌘Z undo for Done/Settle and Archive actions, plus
// the "Archive all" confirm modal for Alma GTD's Done section.

import (
	"runtime"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const sbUndoDuration = 6 * time.Second

type sbUndoEntry struct {
	id      int
	herdr   bool
	label   string
	undo    func()
	expires time.Time
}

type sbGtdArchiveConfirm struct {
	open bool
	ids  []string
	pres presence
}

// sbUndoShortcut returns the platform undo key hint ("⌘Z" on macOS, "Ctrl+Z" elsewhere).
func sbUndoShortcut() string {
	if runtime.GOOS == "darwin" {
		return "⌘Z"
	}
	return "Ctrl+Z"
}

// sbPushUndo registers a recent sidebar settle/archive action so the sidebar
// footer shows a quiet inline "..., ⌘Z to undo" cue and pressing ⌘Z (when no
// text input is focused) reverses it immediately.
func (a *App) sbPushUndo(herdrSide bool, label string, undo func()) {
	if undo == nil {
		return
	}
	r := a.rcRoot()
	r.sb.undoSeq++
	id := r.sb.undoSeq
	r.sb.undo = &sbUndoEntry{
		id:      id,
		herdr:   herdrSide,
		label:   label,
		undo:    undo,
		expires: time.Now().Add(sbUndoDuration),
	}
	time.AfterFunc(sbUndoDuration+40*time.Millisecond, func() {
		r.updateIf(func() bool {
			if r.sb.undo != nil && r.sb.undo.id == id {
				r.sb.undo = nil
				return true
			}
			return false
		})
	})
}

// sbActiveUndo returns the current unexpired undo entry, clearing expired ones.
func (a *App) sbActiveUndo() *sbUndoEntry {
	r := a.rcRoot()
	u := r.sb.undo
	if u == nil {
		return nil
	}
	if time.Now().After(u.expires) {
		r.sb.undo = nil
		return nil
	}
	return u
}

// sbTakeUndo runs and clears the active sidebar undo action, reporting whether
// one was active.
func (a *App) sbTakeUndo() bool {
	r := a.rcRoot()
	u := r.sbActiveUndo()
	if u == nil {
		return false
	}
	fn := u.undo
	r.sb.undo = nil
	if fn != nil {
		fn()
	}
	return true
}

// sbFooterUndoCue renders the quiet inline undo status in the sidebar footer
// when an active undo entry matches herdrSide. It reports whether it drew so
// the caller can skip normal right-side footer accessories while it shows.
func (a *App) sbFooterUndoCue(c *ui.Context, p *theme.Palette, herdrSide bool) bool {
	u := a.sbActiveUndo()
	if u == nil || u.herdr != herdrSide {
		return false
	}
	if rem := time.Until(u.expires); rem > 0 {
		c.After(rem + 25*time.Millisecond)
	}
	text := i18n.T("sidebar.undo.inline", "{{label}}, {{key}} to undo", "label", u.label, "key", sbUndoShortcut())
	b := ui.ButtonBase(c.Key("sb-undo-cue")).Height(iconBtn).Padding(0, 6.5).Radius(radiusMd).
		AlignItems(ui.Center).Shrink(1).MinWidth(0).Label(text).Tooltip(i18n.T("common.undo", "Undo"))
	fg := p.MutedForeground
	if b.Hovered() {
		fg = p.Foreground
		b.Background(p.Muted.Alpha(0.55))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() {
		ui.Text(c, text).FontSize(11).FontWeight(500).LineHeight(lhXs).TextColor(fg).SingleLine().Ellipsis("…")
	})
	if b.Clicked() {
		a.sbTakeUndo()
	}
	return true
}

// sbGtdAskArchiveDone opens the confirmation modal to archive all Done threads.
func (a *App) sbGtdAskArchiveDone(ids []string) {
	if len(ids) == 0 {
		return
	}
	a.sb.gtdArchive = sbGtdArchiveConfirm{open: true, ids: append([]string(nil), ids...)}
}

// sbGtdArchiveDoneDialog renders the confirmation dialog for "Archive all" on
// the GTD Done section.
func (a *App) sbGtdArchiveDoneDialog(c *ui.Context, p *theme.Palette) {
	cf := &a.sb.gtdArchive
	open := cf.open && len(cf.ids) > 0
	if !cf.pres.shown(open) && !open {
		return
	}
	n := len(cf.ids)
	title := i18n.T("sidebar.done.archiveAllTitle", "Archive the {{count}} done chats?", "count", n)
	if n == 1 {
		title = i18n.T("sidebar.done.archiveAllTitleOne", "Archive the done chat?")
	}
	desc := i18n.T("sidebar.done.archiveAllDesc", "They stay available in Archived.")
	cancel := func() { cf.open = false }
	g3AlertDialog(c, p, "sb-gtd-archive-done", &cf.pres, open, cancel, title, desc, func() {
		if g3AlertButton(c.Key("cancel"), p, false, i18n.T("common.cancel", "Cancel")).Clicked() && open {
			cancel()
		}
		if g3AlertButton(c.Key("confirm"), p, false, i18n.T("common.confirm", "Confirm")).Clicked() && open {
			ids := cf.ids
			cf.open = false
			a.ux38ArchiveMany(ids)
		}
	})
}
