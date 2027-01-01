package app

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The keys T3Code's keybindings.ts gives and Alma had no answer for; the
// palette, model and effort keys are configurable (settings_keybindings.go):
//
//   - ⌘K opens the palette (commandPalette.toggle), the key every other
//     app gives it, beside Alma's ⌘F;
//   - ⌘⇧[ and ⌘⇧] step to the previous and next thread, as tabs do in a
//     browser (thread.previous / thread.next), beside Ctrl+Tab;
//   - ⌘⇧M opens the composer's model menu (modelPicker.toggle);
//   - ⌘⇧E steps the reasoning effort to the next level, the card showing
//     which (composer.effort);
//   - ⌘⇧P adds the open thread to Favorites, or takes it out (thread.pin);
//   - ⌘⌥⇧A steps the theme: Light, Dark, System (appearance.cycle), and
//     ⌘⌥A lists the color themes to try on the window (theme.select);
//   - ⌘⌥N opens a new chat with no project (chat.newWithoutProject);
//   - ⌘J, ⌘D and ⌘⇧J open the dock on Terminal, Changes and Preview, or
//     close it, and ⌘⌥B opens or closes it, and ⌘⌥F fills the window
//     with it or restores it (terminal.toggle, diff.toggle,
//     preview.toggle, rightPanel.toggle), and ⌘P finds a file there
//     (filePicker.toggle), and ⌘⇧G opens its branch picker
//     (composer.branch);
//   - ⌘⇧F searches the workspace's files (projectSearch.toggle);
//   - ⌘U opens Settings at Usage (usage.open);
//   - ⌘⇧X opens the composer's project picker, its search focused
//     (composer.workspace);
//   - ⌘⇧S marks the open thread Done and opens the next one that isn't
//     (thread.settle);
//   - ⌘⌥C copies the open thread's reference (thread.copyReference;
//     ⌘⇧C is the inspector's pick key);
//   - ⌘⇧K copies the open chat's PR number as #123
//     (pullRequest.copyNumber);
//   - ⌘⇧N starts a new chat in the open chat's project, on its own
//     checkout, not a worktree (chat.newLocal);
//   - ⌘⇧L starts a new chat in the worktree worked in last
//     (composer.previousWorktree), and ⌘L focuses the composer
//     (chat.focusInput);
//   - ⌘Z, with no text field focused, takes back the last delete while
//     its toast still offers Undo (thread.undo);
//   - in the composer, ⌥↑ with the caret at the start edits the last
//     queued message (thread.editQueuedMessage), and ⌘⇧↩ steers the first
//     into the running reply (thread.steerQueuedMessage); ⌘↩ sends the
//     box's message into the running reply, where Enter queues it
//     (composer.sendAlternate); ⌘⌥↩ sends and leaves for a new chat, or,
//     in a new chat, starts it in the background and stays
//     (composer.sendAndNewThread / composer.sendBackground).
func (a *App) ux15Shortcuts(c *ui.Context) {
	if a.palKey(c, "commandPalette") {
		if a.pal.open {
			a.closePalette()
		} else {
			a.openPalette()
		}
	}
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyBracketLeft) {
		a.palStepThread(-1)
	}
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyBracketRight) {
		a.palStepThread(1)
	}
	if !a.pal.open && a.palKey(c, "modelPicker") {
		a.cmp.modelOpen = !a.cmp.modelOpen
		a.cmp.modelFor = a.current
		if a.cmp.modelOpen {
			a.cmp.modelQ, a.cmp.modelHi = "", 0
		}
	}
	if !a.pal.open && a.palKey(c, "reasoningEffort") {
		a.ux15StepEffort()
	}
	if !a.pal.open && a.current != "" && a.palKey(c, "favoriteThread") {
		a.sbToggleFavorite(a.current)
	}
	if !a.pal.open && !a.th.open && a.palKey(c, "themePicker") {
		a.ux19ToggleThemes(a.ux19Dark(c)) // ux19_theme.go
	}
	a.ux19FocusKeys(c) // F6 (ux19_focus.go)
	if a.palKey(c, "cycleTheme") {
		a.ux15CycleTheme()
	}
	if !a.pal.open && a.palKey(c, "openInEditor") {
		a.ux17OpenEditor() // ux17_editor.go
	}
	if !a.pal.open && a.palKey(c, "newChatWithoutProject") {
		a.ux17NewChatNoProject()
	}
	if !a.pal.open && a.palKey(c, "toggleArtifacts") {
		a.ux17DockToggle() // ux17_dock.go
	}
	if !a.pal.open && a.palKey(c, "toggleDockFill") {
		a.ux17DockFill() // ux17_dock.go
	}
	if !a.pal.open && a.palKey(c, "toggleTerminal") {
		a.ux17DockTab(artTabTerminal)
	}
	if !a.pal.open && a.palKey(c, "toggleDiff") {
		a.ux17DockTab(artTabDiff)
	}
	if !a.pal.open && a.palKey(c, "togglePreview") {
		a.ux17DockTab(artTabPreview)
	}
	if !a.pal.open && a.palKey(c, "filePicker") {
		a.ux17FilePicker()
	}
	if !a.pal.open && a.palKey(c, "branchPicker") {
		a.ux17BranchPicker()
	}
	if !a.pal.open && !a.ps.open && a.palKey(c, "projectSearch") {
		a.ux18ToggleSearch() // ux18_search.go
	}
	if !a.pal.open && a.palKey(c, "openUsage") {
		a.openSettingsTab("usage", "")
	}
	if !a.pal.open && a.palKey(c, "workspacePicker") {
		a.ux17ToggleWorkspace()
	}
	if !a.pal.open && a.palKey(c, "settleThread") {
		if a.current != "" {
			a.ux17Settle() // ux17_settle.go
		} else {
			a.hdsSettleOpen() // hds_done.go
		}
	}
	if !a.pal.open && a.palKey(c, "archiveConversation") {
		a.convArchiveKey() // ux_convkeys.go
	}
	if !a.pal.open && a.palKey(c, "deleteConversation") {
		a.convDeleteKey()
	}
	if !a.pal.open && a.current != "" && a.palKey(c, "copyThreadReference") {
		a.ux17CopyThreadRef(c) // ux17_threadref.go
	}
	if !a.pal.open && a.artOwner() != "" && a.palKey(c, "copyPRNumber") { // a thread, or a herdr chat with a folder
		a.ux51CopyPR(c) // ux51_copy_pr.go
	}
	a.ux51Flush(c)
	if !a.pal.open && a.palKey(c, "newLocalChat") {
		a.ux53NewLocal() // ux53_new_local.go
	}
	if !a.pal.open && a.palKey(c, "previousWorktree") {
		a.ux52NewInPrev() // ux52_prev_worktree.go
	}
	// ⌘L / Ctrl+L puts the caret in the composer, as a browser's puts it
	// in the address bar. The in-app browser's ⌘L (T3Code's
	// preview.focusUrl) is its address bar's while the focus is in the
	// dock, or the pointer rests on the page with no field of Alma's
	// focused, as when the page has the keyboard; a terminal's Ctrl+L
	// (clear) is its own while it has the focus (artifacts_term_view.go).
	if bs := a.bpS(); bs.shown && (a.f6.inDock || bs.pageHov && !c.TextFocused()) {
		if c.Shortcut(ui.Cmd, ui.KeyL) {
			bs.addrFocus = true // bp_view.go
		}
	} else if !a.pal.open && a.palKey(c, "focusInput") {
		a.chatComposerFocus()
	}
	if !a.pal.open && a.current != "" && a.palKey(c, "previousTurn") {
		a.ux28StepTurn(-1) // ux28_turnnav.go
	}
	if !a.pal.open && a.current != "" && a.palKey(c, "nextTurn") {
		a.ux28StepTurn(1)
	}
	a.retryTurnShortcut(c) // retry_key.go: F5
	if !a.pal.open && a.current != "" && a.palKey(c, "runAction") {
		a.ux35RunLast() // ux35_actions.go
	}
	if parent := a.ux34Parent(); !a.pal.open && parent != "" && a.palKey(c, "sideChat") {
		a.ux34Toggle(parent) // ux34_side_chat.go
	}
	if !a.pal.open && a.current != "" && a.palKey(c, "regenerateTitle") {
		a.ux23RegenTitle(a.current) // ux23_title.go
	}
	// Only while there is a delete / settle / archive to take back and no text
	// to undo in: otherwise ⌘Z stays the Edit menu's.
	if g := a.ux15Undoable(); g != nil && !c.TextFocused() && c.Shortcut(ui.Cmd, ui.KeyZ) {
		a.ux7Undo(g)
		g.toast.removed = c.Now() // as its Undo button does
	} else if !c.TextFocused() && a.sbActiveUndo() != nil && c.Shortcut(ui.Cmd, ui.KeyZ) {
		a.sbTakeUndo()
	} else if !c.TextFocused() && a.cmpHasUndo(a.current) && c.Shortcut(ui.Cmd, ui.KeyZ) {
		a.ux27Restore(a.current, a.draft[a.current]) // ux27_attundo.go
	}
}

// ux15Undoable is the newest delete whose toast still offers Undo.
func (a *App) ux15Undoable() *ux7Group {
	for i := len(a.ux7.groups) - 1; i >= 0; i-- {
		g := a.ux7.groups[i]
		if !g.done && g.toast != nil && g.toast.removed.IsZero() {
			return g
		}
	}
	return nil
}

// ux15QueueKey takes the composer's keys for the queued messages.
func (a *App) ux15QueueKey(key string, k ui.TextKey) bool {
	q := a.cmp.queue[key]
	if len(q) == 0 {
		return false
	}
	switch {
	case k.Key == ui.KeyUp && k.Mods == ui.Alt:
		if st, en := k.Selection(); st != 0 || en != 0 {
			return false
		}
		m := q[len(q)-1]
		a.cmp.editID, a.cmp.editText = m.id, m.content
	case k.Key == ui.KeyEnter && k.Mods == ui.Cmd|ui.Shift:
		if !a.generating[key] {
			return false
		}
		a.cmpSteer(key, q[0].id)
	default:
		return false
	}
	a.update(func() {})
	return true
}

// ux15ShowFor is how long ⌘⇧E's card stays when the pointer isn't on it.
const ux15ShowFor = 1500 * time.Millisecond

// ux15StepEffort is ⌘⇧E: the next reasoning level of the open composer's
// model, after the highest Off, while nothing is being sent.
func (a *App) ux15StepEffort() {
	key := a.current
	m := a.cmpModel(a.pickModel())
	if !a.cmpSupportsReasoning(m) || (key != "" && a.generating[key]) || a.cmp.submitting {
		return
	}
	opts := append([]string{"off"}, cmpAllowedEfforts(m)...)
	i := slices.Index(opts, a.cmpEffort(key, m))
	a.cmpSetEffort(key, opts[(i+1)%len(opts)])
	h := &a.cmp.effortP
	h.owner = key
	a.cmp.cards.show(h) // composer_cards.go: no other card stays up under it
	g := h.gen
	time.AfterFunc(ux15ShowFor, func() {
		a.update(func() {
			if h.gen == g && !a.cmp.effortIn {
				h.open, h.want = false, false
			}
		})
	})
}

// ux15PaletteToggle is the commandPalette binding on the open palette,
// which holds the keys while it is up.
func (a *App) ux15PaletteToggle(root ui.Element) bool {
	v, ok := a.palBinding("commandPalette")
	if !ok {
		return false
	}
	mods, key, ok := kbSParse(v)
	return ok && root.OverlayShortcut(mods, key)
}

// ux15SteerKey reports whether k is ⌘↩ in the composer of a thread whose
// reply is running, and ⌘↩ isn't the send key itself: it does the other
// of the follow-up setting (steer when Enter queues, queue when it steers).
func (a *App) ux15SteerKey(key string, k ui.TextKey, submitKey string) bool {
	return key != "" && a.generating[key] && k.Key == ui.KeyEnter && k.Mods == ui.Cmd &&
		kbSFormat(k.Mods, k.Key) != submitKey
}

// ux15SteerSubmit submits text the other way from the follow-up setting.
func (a *App) ux15SteerSubmit(submit func(string) bool, text string) bool {
	a.cmp.steerOnce = true
	defer func() { a.cmp.steerOnce = false }()
	return submit(text)
}

// ux15BackgroundKey reports whether k is ⌘⌥↩ and that isn't the send key.
func (a *App) ux15BackgroundKey(k ui.TextKey, submitKey string) bool {
	return k.Key == ui.KeyEnter && k.Mods == ui.Cmd|ui.Alt && kbSFormat(k.Mods, k.Key) != submitKey
}

// ux15BackgroundSubmit sends text without staying on its thread: from a
// thread it then opens a new chat; from a new chat the thread starts
// without being opened, the box left clear for the next.
func (a *App) ux15BackgroundSubmit(key string, submit func(string) bool, text string) bool {
	if key == "" {
		a.cmp.bgOnce = true
		defer func() { a.cmp.bgOnce = false }()
		return submit(text)
	}
	if !submit(text) {
		return false
	}
	a.draft[key] = ""
	a.newChat()
	return true
}

// ux15CycleTheme is ⌘⌥⇧A: the palette's Theme toggle, saying where it went
// (System can look the same as the theme before it).
func (a *App) ux15CycleTheme() {
	for i := range paletteToggles {
		if it := &paletteToggles[i]; it.path == "general.theme" {
			a.paletteToggle(it)
			v := themeOf(a.themeSetting)
			key := v
			if v == themeSoftDark {
				key = "softDark"
			}
			a.showToast(i18n.T("settings.theme", "Theme") + ": " + i18n.T("settings.appearance."+key, it.cycleLabels[v]))
			if a.win != nil {
				a.win.Invalidate()
			}
			return
		}
	}
}

// palTextKey reports whether k, in a text field, is the binding id: for
// a binding the field would take for itself, as ⌘⇧X its cut.
func (a *App) palTextKey(k ui.TextKey, id string) bool {
	v, ok := a.palBinding(id)
	if !ok {
		return false
	}
	mods, key, ok := kbSParse(v)
	return ok && k.Mods == mods && k.Key == key
}

// ux17ToggleWorkspace is ⌘⇧X: the composer's project card, opened with its
// search focused (Enter takes the first match, Escape closes it), or
// closed. A chat with messages keeps its project, so there is nothing to
// open there.
func (a *App) ux17ToggleWorkspace() {
	w := a.cmpWs()
	h := &w.p
	if h.open {
		h.open = false
		h.gen++
		return
	}
	key := a.current
	if a.cmpWsSelection(key).locked || (key != "" && a.generating[key]) || a.cmp.submitting {
		return
	}
	h.open = true
	h.gen++
	w.focusReq = true
}

// ux17NewChatNoProject is ⌘⌥N: a new chat, its project set to none
// rather than the default one.
func (a *App) ux17NewChatNoProject() {
	a.newChat()
	a.cmpWsPatch("", map[string]any{"workspaceId": nil})
}
