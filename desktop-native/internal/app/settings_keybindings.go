package app

import (
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Keybindings section: every shortcut, grouped by what it acts on,
// each recorded by clicking its field and pressing the keys, cleared or
// reset one by one or all at once. The values live in settings.keybindings;
// the main window reads them back (kbSShortcut).

func init() { settingsPages["keybindings"] = (*App).settingsKeybindings }

// kbSConfig is one keybindingConfigs entry; key names its strings.
type kbSConfig struct {
	id, key, label, desc string
	mac, other           string // defaultValue on darwin and elsewhere
}

var kbSConfigs = []kbSConfig{
	{"newChatThread", "newChatThread", "New chat", "Create a new chat", "Cmd+N", "Ctrl+N"},
	{"newChatWithoutProject", "newChatWithoutProject", "New chat without project", "Start a new chat with no project, whatever the default is", "Cmd+Alt+N", "Ctrl+Alt+N"},
	{"newLocalChat", "newLocalChat", "New local chat", "Start a new chat in the open chat's project, on its own checkout rather than a worktree", "Cmd+Shift+N", "Ctrl+Shift+N"},
	{"newWindow", "newWindow", "New window", "Open another Alma window, on a new chat", "Cmd+Alt+Shift+N", "Ctrl+Alt+Shift+N"},
	{"quickChat", "quickChat", "Quick chat", "Open quick chat overlay window", "Cmd+Shift+Space", "Ctrl+Shift+Space"},
	{"searchThreads", "searchThreads", "Open search", "Open thread search modal", "Cmd+F", "Ctrl+F"},
	{"sendMessage", "sendMessage", "Send message", "Send the current message", "Enter", "Enter"},
	{"openSettings", "openSettings", "Open Settings", "Open the settings window", "Cmd+,", "Ctrl+,"},
	{"toggleSidebar", "toggleSidebar", "Toggle sidebar", "Show or hide the sidebar", "Cmd+B", "Ctrl+B"},
	{"switchSidebar", "switchSidebar", "Switch sidebar", "Switch the sidebar between Alma and Herdr", "Cmd+Shift+A", "Ctrl+Shift+A"},
	{"toggleArtifacts", "toggleArtifacts", "Toggle workspace panel", "Open or close the panel with the terminal, changes and preview", "Cmd+Alt+B", "Ctrl+Alt+B"},
	{"toggleDockFill", "toggleDockFill", "Fill with workspace panel", "Let the workspace panel fill the window, or restore it to its width", "Cmd+Alt+F", "Ctrl+Alt+F"},
	{"toggleTerminal", "toggleTerminal", "Toggle terminal", "Open the panel on Terminal, or close it", "Cmd+J", "Ctrl+J"},
	{"toggleDiff", "toggleDiff", "Toggle Changes", "Open the panel on Changes, or close it", "Cmd+D", "Ctrl+D"},
	{"togglePreview", "togglePreview", "Toggle Preview", "Open the panel on Preview, or close it", "Cmd+Shift+J", "Ctrl+Shift+J"},
	{"filePicker", "filePicker", "Find file", "Open Files in the workspace panel with the filter focused; Enter opens the first match", "Cmd+P", "Ctrl+P"},
	{"branchPicker", "branchPicker", "Switch branch", "Open the workspace's branch picker to find, switch or create a branch", "Cmd+Shift+G", "Ctrl+Shift+G"},
	{"projectSearch", "projectSearch", "Search in project", "Search the contents of the chat's workspace", "Cmd+Shift+F", "Ctrl+Shift+F"},
	{"toggleWhisper", "toggleWhisper", "Toggle voice input", "Start or stop voice recording", "Cmd+Shift+V", "Ctrl+Shift+V"},
	{"nextThread", "nextThread", "Next thread", "Switch to the next chat thread", "Ctrl+Tab", "Ctrl+Tab"},
	{"previousThread", "previousThread", "Previous thread", "Switch to the previous chat thread", "Ctrl+Shift+Tab", "Ctrl+Shift+Tab"},
	{"goBack", "goBack", "Back", "Return to the previous page in history", "Cmd+[", "Ctrl+["},
	{"goForward", "goForward", "Forward", "Go to the next page in history", "Cmd+]", "Ctrl+]"},
	{"stashPrompt", "stashPrompt", "Stash message", "Put the message being written aside, or bring it back", "Cmd+S", "Ctrl+S"},
	{"commandPalette", "commandPalette", "Command palette", "Open or close the command palette", "Cmd+K", "Ctrl+K"},
	{"modelPicker", "modelPicker", "Choose model", "Open the composer's model menu", "Cmd+Shift+M", "Ctrl+Shift+M"},
	{"reasoningEffort", "reasoningEffort", "Reasoning effort", "Step to the next reasoning level", "Cmd+Shift+E", "Ctrl+Shift+E"},
	{"favoriteThread", "favoriteThread", "Favorite thread", "Add the open thread to Favorites, or take it out", "Cmd+Shift+P", "Ctrl+Shift+P"},
	{"themePicker", "themePicker", "Choose theme", "Try the color themes on the window as you move through them", "Cmd+Alt+A", "Ctrl+Alt+A"},
	{"cycleTheme", "cycleTheme", "Cycle theme", "Switch between light, dark and system", "Cmd+Alt+Shift+A", "Ctrl+Alt+Shift+A"},
	{"openInEditor", "openInEditor", "Open in editor", "Open the chat's workspace in your editor", "Cmd+O", "Ctrl+O"},
	{"workspacePicker", "workspacePicker", "Select project", "Open the composer's project picker", "Cmd+Shift+X", "Ctrl+Shift+X"},
	{"openUsage", "openUsage", "Open usage", "Open Settings at Usage: tokens and cost", "Cmd+U", "Ctrl+U"},
	{"copyThreadReference", "copyThreadReference", "Copy thread reference", "Copy the open thread as a reference to paste into another chat", "Cmd+Alt+C", "Alt+Shift+C"},
	{"copyPRNumber", "copyPRNumber", "Copy PR number", "Copy the number of the open chat's pull request, as #123", "Cmd+Shift+K", "Ctrl+Shift+K"},
	{"previousWorktree", "previousWorktree", "Previous worktree", "Start a new chat in the worktree worked in most recently", "Cmd+Shift+L", "Ctrl+Shift+L"},
	{"focusInput", "focusInput", "Focus input", "Move the caret into the chat's message box", "Cmd+L", "Ctrl+L"},
	{"regenerateTitle", "regenerateTitle", "Regenerate title", "Name the open thread again from its conversation as it stands now", "Cmd+Alt+R", "Ctrl+Alt+R"},
	{"previousTurn", "previousTurn", "Previous turn", "Scroll the open thread to the prompt before the one being read", "Cmd+Alt+ArrowUp", "Ctrl+Alt+ArrowUp"},
	{"nextTurn", "nextTurn", "Next turn", "Scroll the open thread to the next prompt, or past the last to the end", "Cmd+Alt+ArrowDown", "Ctrl+Alt+ArrowDown"},
	{"retryTurn", "retryTurn", "Retry interrupted turn", "Run a turn that was cut off again, going on from the steps it finished", "F5", "F5"},
	{"sideChat", "sideChat", "Side chat", "Ask a side question with the open chat's context, in a pane beside it", "Cmd+Alt+S", "Ctrl+Alt+S"},
	{"runAction", "runAction", "Run action", "Run the open project's last action again in the dock's terminal", "Cmd+Shift+R", "Ctrl+Shift+R"},
	{"settleThread", "settleThread", "Mark done and next", "Mark the open conversation Done, an agent chat too, and open the next one; again on a Done one puts it back", "Cmd+Shift+S", "Ctrl+Shift+S"},
	{"archiveConversation", "archiveConversation", "Archive conversation", "Archive the open conversation, an agent chat too; again on an archived thread brings it back", "Cmd+Shift+Backspace", "Ctrl+Shift+Backspace"},
	{"deleteConversation", "deleteConversation", "Delete conversation", "Delete the open conversation (Undo brings a thread back; an agent chat asks first)", "Cmd+Alt+Backspace", "Ctrl+Alt+Backspace"},
}

// unassignable is whether the binding can be left with no keys: every
// shortcut but Send Message, which the composer always needs (an empty
// one sends with Enter, so "Unassigned" would read wrong).
func (k kbSConfig) unassignable() bool { return k.id != "sendMessage" }

func (k kbSConfig) def() string {
	if runtime.GOOS == "darwin" {
		return k.mac
	}
	return k.other
}

func (k kbSConfig) name() (string, string) {
	return i18n.T("settings.keybindings."+k.key+".label", k.label), i18n.T("settings.keybindings."+k.key+".description", k.desc)
}

// kbSGroups is the page's order: the shortcuts by what they act on. Every
// kbSConfigs entry is in one of them (TestKeybindingGroups).
var kbSGroups = []struct {
	key, title string
	ids        []string
}{
	{"chats", "Chats", []string{"newChatThread", "newChatWithoutProject", "newLocalChat", "quickChat", "sideChat", "searchThreads",
		"nextThread", "previousThread", "favoriteThread", "settleThread", "archiveConversation", "deleteConversation",
		"regenerateTitle", "copyThreadReference"}},
	{"writing", "Writing", []string{"sendMessage", "focusInput", "stashPrompt", "modelPicker", "reasoningEffort", "workspacePicker",
		"toggleWhisper", "previousTurn", "nextTurn", "retryTurn"}},
	{"project", "Project", []string{"filePicker", "projectSearch", "branchPicker", "previousWorktree", "copyPRNumber", "openInEditor",
		"runAction"}},
	{"panels", "Sidebar and panel", []string{"toggleSidebar", "switchSidebar", "toggleArtifacts", "toggleDockFill", "toggleTerminal",
		"toggleDiff", "togglePreview"}},
	{"app", "App", []string{"newWindow", "commandPalette", "openSettings", "openUsage", "themePicker", "cycleTheme", "goBack",
		"goForward"}},
}

// kbSExplain is the shortcuts whose name doesn't say all they do: their
// rows keep the description, the others are the name alone.
var kbSExplain = map[string]bool{
	"newLocalChat": true, "sideChat": true, "settleThread": true, "archiveConversation": true, "copyThreadReference": true,
	"stashPrompt": true, "reasoningEffort": true, "previousTurn": true, "nextTurn": true, "retryTurn": true, "previousWorktree": true,
	"runAction": true, "switchSidebar": true, "toggleArtifacts": true, "toggleDockFill": true, "cycleTheme": true,
}

// kbSState is the section's state: which field records.
type kbSState struct {
	recording string
	focusSeen bool // the recording field has had the focus
}

// kbSRecHold is the select id held open while a field records, so the
// window's Escape (close Settings) waits: the field takes Escape itself.
const kbSRecHold = "kbS-recording"

func (a *App) settingsKeybindings(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[kbSState](s, "kbS")
	conflicts := kbSConflicts(s)
	byID := make(map[string]kbSConfig, len(kbSConfigs))
	for _, k := range kbSConfigs {
		byID[k.id] = k
	}
	sgStack(c, func() {
		// Restore defaults (every binding) is the nav row's ↺.
		for _, g := range kbSGroups {
			sGroup(c.Key("kbS-group-"+g.key), p, i18n.T("settings.keybindings.groups."+g.key, g.title), func() {
				for _, id := range g.ids {
					a.kbSRow(c.Key("kbS-"+id), p, st, byID[id], conflicts[id])
				}
			})
		}
		kbSTips(c, p)
	})
	hold := s.selState(kbSRecHold)
	hold.open = st.recording != ""
}

// kbSValue is the binding id takes effect with: the stored one when the
// key is present (an empty one is unassigned, T3Code #28687), else its
// default, as kbSShortcut reads it. A missing key is "use the default";
// "" is the user's explicit "no shortcut", kept until Reset puts the
// default back.
func kbSValue(s *settingsWindow, k kbSConfig) (v string, custom bool) {
	if kb, ok := s.get("keybindings").(map[string]any); ok {
		if x, ok := kb[k.id].(string); ok && (x != "" || k.unassignable()) {
			return x, !kbSSameKeys(x, k.def())
		}
	}
	return k.def(), false
}

// kbSSameKeys is whether two recorded bindings are the same keys.
func kbSSameKeys(a, b string) bool {
	return strings.EqualFold(strings.ReplaceAll(a, " ", ""), strings.ReplaceAll(b, " ", ""))
}

// kbSCustom is the ids whose binding is not the default.
func kbSCustom(s *settingsWindow) []string {
	var ids []string
	for _, k := range kbSConfigs {
		if _, custom := kbSValue(s, k); custom {
			ids = append(ids, k.id)
		}
	}
	return ids
}

// kbSConflicts maps each id to the first other action bound to the same
// keys (by kbSConfigs order).
func kbSConflicts(s *settingsWindow) map[string]string {
	out := map[string]string{}
	vals := make([]string, len(kbSConfigs))
	for i, k := range kbSConfigs {
		vals[i], _ = kbSValue(s, k)
	}
	for i, k := range kbSConfigs {
		if vals[i] == "" {
			continue
		}
		for j, o := range kbSConfigs {
			if i != j && kbSSameKeys(vals[i], vals[j]) {
				out[k.id] = o.id
				break
			}
		}
	}
	return out
}

// kbSResetAll puts every binding back to its default (handleResetAll);
// quick chat's global shortcut follows at once.
func (a *App) kbSResetAll() {
	for _, k := range kbSConfigs {
		if _, custom := kbSValue(&a.sw, k); custom && k.id == "quickChat" {
			a.a2QuickChatLive(k.def()) // a2_shortcuts.go
		}
	}
	kb := map[string]any{}
	for _, k := range kbSConfigs {
		kb[k.id] = k.def()
	}
	a.sw.set("keybindings", kb)
}

type kbSFieldKey struct{}

// kbSAnchor is where a search for a shortcut lands: its row.
func kbSAnchor(id string) string { return "settings-kb-" + id }

// The shortcut field: its least width, and the padding either side of its
// text.
const (
	kbSFieldW    = 104
	kbSFieldPadX = 12
)

// kbSRow is one shortcut as a group row: its name (with a Custom badge
// when changed) on the left, a destructive "Conflicts with …" under it
// when another action has the same keys; Reset (when changed), Unassign
// (while the pointer is on the row) and the field on the right.
func (a *App) kbSRow(c *ui.Context, p *theme.Palette, st *kbSState, k kbSConfig, conflict string) {
	s := &a.sw
	T := i18n.T
	label, desc := k.name()
	if !kbSExplain[k.id] {
		desc = ""
	}
	value, custom := kbSValue(s, k)
	recording := st.recording == k.id
	spec := sRowSpec{title: label, desc: desc}
	if custom {
		// An unassigned row says so in its field; a second badge would repeat it.
		if value != "" {
			badge := T("settings.reset.custom", "Custom")
			spec.badge = func() { mgBadge(c, p, badge, false) }
		}
		spec.reset = func() { a.kbSSet(k.id, k.def()) }
	}
	for _, o := range kbSConfigs {
		if conflict != "" && o.id == conflict {
			name, _ := o.name()
			spec.alert = T("settings.reset.conflictsWith", "Conflicts with {{action}}", "action", name)
		}
	}
	if value != "" && k.unassignable() {
		spec.acts = func(op float32) {
			if sItemAct(c.Key("clear"), p, siKbX, T("settings.keybindings.unassign", "Unassign shortcut"), op) {
				a.kbSSet(k.id, "")
			}
		}
	}
	spec.control = func() {
		keys := kbLabel(value)
		shown := keys
		fg := p.Foreground
		switch {
		case recording:
			shown = T("settings.keybindings.pressKeys", "Press keys…")
			fg = p.MutedForeground
		case value == "":
			shown = T("settings.keybindings.unassigned", "Unassigned")
			fg = p.MutedForeground
		}
		// The field fits its chord and "Press keys…", and never narrows
		// below the width the short ones share. It is a pick until it
		// records, then a place to type.
		f := ui.Box(c.Key("field")).MinWidth(kbSFieldW).Height(swControlH).Shrink(0).Padding(0, kbSFieldPadX).Radius(swCardRadius).
			Justify(ui.Center).AlignItems(ui.Center).Focusable().Label(label).Value(shown).Cursor(ui.CursorPointer)
		focused := f.Focused()
		bg, border := p.Muted, ui.Transparent
		switch {
		case recording:
			bg, border = ui.Transparent, p.Ring
			f.InsetShadow(0, 0, 0, 1, p.Ring)
		case conflict != "":
			border = p.Destructive.Alpha(0.7)
		case focused:
			border = p.Ring
		case f.Hovered():
			bg = hoverFill(p)
		}
		f.Background(bg).Border(1, border).Transition(colorFade(hoverDuration))
		if f.Clicked() && !recording {
			st.recording, st.focusSeen = k.id, false
		}
		if recording && st.focusSeen && !focused {
			// onBlur: the focus went elsewhere.
			st.recording, recording = "", false
		}
		if recording {
			if focused {
				st.focusSeen = true
			}
			f.Focus()
			// Escape cancels; the field takes it ahead of the window's
			// Escape (close Settings) and Cmd+S (save), which it records.
			if f.Shortcut(0, ui.KeyEscape) {
				st.recording = ""
			}
			if f.Shortcut(ui.Cmd, ui.KeyS) {
				a.kbSSet(k.id, kbSFormat(ui.Cmd, ui.KeyS))
				st.recording = ""
			}
			f.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind != ui.InputKeyDown || st.recording != k.id {
					return ev.Kind == ui.InputText && st.recording == k.id
				}
				switch ev.Key {
				case ui.KeyUnknown:
					return true // a modifier alone
				case ui.KeyEscape:
					st.recording = ""
					return true
				case ui.KeyBackspace, ui.KeyDelete:
					if k.unassignable() {
						a.kbSSet(k.id, "")
					}
					st.recording = ""
					return true
				}
				v := kbSFormat(ev.Mods, ev.Key)
				if v == "" {
					return true
				}
				a.kbSSet(k.id, v)
				st.recording = ""
				return true
			})
		}
		f.Children(func() {
			ui.Column(c).AlignItems(ui.Center).Children(func() {
				ui.Text(c, shown).FontSize(textSm).LineHeight(lhSm).TextColor(fg).NoWrap()
				if recording && value != "" {
					// The chord holds its width while recording, so the
					// field and the reset beside it do not jump.
					ui.Text(c, keys).FontSize(textSm).LineHeight(lhSm).NoWrap().Height(0).Opacity(0)
				}
			})
		})
	}
	a2Mark(c, p, kbSAnchor(k.id), sRowOf(c, p, spec))
}

// kbSSet is handleKeybindingUpdate: settings.keybindings[id] = v in the
// window's copy; quick chat's global shortcut is re-registered at once.
func (a *App) kbSSet(id, v string) {
	if id == "quickChat" {
		a.a2QuickChatLive(v) // a2_shortcuts.go
	}
	kb := map[string]any{}
	if cur, ok := a.sw.get("keybindings").(map[string]any); ok {
		for k, x := range cur {
			kb[k] = x
		}
	}
	kb[id] = v
	a.sw.set("keybindings", kb)
}

// kbSTips is what the rows don't say themselves, in one quiet paragraph
// under them.
func kbSTips(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	ui.Column(c).Padding(0, sgCardPadX).Gap(sgTextY).Children(func() {
		sDesc(c, p, T("settings.keybindings.tips.record", "Click a shortcut, then press the new keys. Esc cancels, Delete clears it."), 0)
		// ⌘1–⌘9 are fixed, so they are told here (ux3_jump.go).
		sDesc(c, p, T("settings.keybindings.tips.jumpToChat", "{{first}} to {{last}} open the first nine chats in the sidebar.",
			"first", ux3Label(1), "last", ux3Label(9)), 0)
	})
}

// kbSKeyNames is event.key for each key, as handleKeyDown records it
// (single characters upper-cased).
var kbSKeyNames = map[ui.Key]string{
	ui.KeyEnter: "Enter", ui.KeyTab: "Tab", ui.KeySpace: "Space", ui.KeyInsert: "Insert",
	ui.KeyHome: "Home", ui.KeyEnd: "End", ui.KeyPageUp: "PageUp", ui.KeyPageDown: "PageDown",
	ui.KeyLeft: "ArrowLeft", ui.KeyRight: "ArrowRight", ui.KeyUp: "ArrowUp", ui.KeyDown: "ArrowDown",
	ui.KeyF1: "F1", ui.KeyF2: "F2", ui.KeyF3: "F3", ui.KeyF4: "F4", ui.KeyF5: "F5", ui.KeyF6: "F6",
	ui.KeyF7: "F7", ui.KeyF8: "F8", ui.KeyF9: "F9", ui.KeyF10: "F10", ui.KeyF11: "F11", ui.KeyF12: "F12",
	ui.KeyMinus: "-", ui.KeyEqual: "=", ui.KeyComma: ",", ui.KeyPeriod: ".", ui.KeySlash: "/",
	ui.KeySemicolon: ";", ui.KeyQuote: "'", ui.KeyBracketLeft: "[", ui.KeyBracketRight: "]",
	ui.KeyBackslash: "\\", ui.KeyBackquote: "`", ui.KeyEscape: "Escape", ui.KeyBackspace: "Backspace",
	ui.KeyDelete: "Delete", ui.KeyContextMenu: "ContextMenu",
}

// kbSKeyByName is kbSKeyNames the other way round, for kbSParse: every
// frame parses each shortcut the window registers (palKey), and walking
// kbSKeyNames for each was a few percent of a frame.
var kbSKeyByName = map[string]ui.Key{}

func init() {
	for i := 0; i < 10; i++ {
		kbSKeyNames[ui.Key0+ui.Key(i)] = string(rune('0' + i))
	}
	for i := 0; i < 26; i++ {
		kbSKeyNames[ui.KeyA+ui.Key(i)] = string(rune('A' + i))
	}
	for k, n := range kbSKeyNames {
		kbSKeyByName[n] = k
	}
}

// kbSFormat is handleKeyDown's string: Cmd, Ctrl, Alt, Shift, then the
// key, joined by "+". Unlike event.key, a shifted character keeps its
// unshifted name (Shift+1, not Shift+!).
func kbSFormat(mods ui.Modifiers, key ui.Key) string {
	name, ok := kbSKeyNames[key]
	if !ok {
		return ""
	}
	var parts []string
	if mods&ui.Super != 0 {
		parts = append(parts, "Cmd")
	}
	if mods&ui.Ctrl != 0 {
		parts = append(parts, "Ctrl")
	}
	if mods&ui.Alt != 0 {
		parts = append(parts, "Alt")
	}
	if mods&ui.Shift != 0 {
		parts = append(parts, "Shift")
	}
	return strings.Join(append(parts, name), "+")
}

// kbSParse reads a binding back into modifiers and a key.
func kbSParse(v string) (ui.Modifiers, ui.Key, bool) {
	if v == "" {
		return 0, 0, false
	}
	parts := strings.Split(v, "+")
	if strings.HasSuffix(v, "++") { // the "+" key itself
		parts = append(parts[:len(parts)-2], "+")
	}
	var mods ui.Modifiers
	for _, m := range parts[:len(parts)-1] {
		switch m {
		case "Cmd", "Meta", "Command", "Super":
			mods |= ui.Super
		case "Ctrl", "Control":
			mods |= ui.Ctrl
		case "Alt", "Option":
			mods |= ui.Alt
		case "Shift":
			mods |= ui.Shift
		default:
			return 0, 0, false
		}
	}
	last := parts[len(parts)-1]
	if len([]rune(last)) == 1 {
		last = strings.ToUpper(last)
	}
	if k, ok := kbSKeyByName[last]; ok {
		return mods, k, true
	}
	return 0, 0, false
}

// kbSShortcut is c.Shortcut for the main window's configurable shortcut
// id: settings.keybindings[id] when set, the built-in mods+key when the
// setting is missing, and nothing when it was cleared ("") or does not
// parse.
func (a *App) kbSShortcut(c *ui.Context, id string, mods ui.Modifiers, key ui.Key) bool {
	if kb, ok := a.settingAt("keybindings").(map[string]any); ok {
		if v, ok := kb[id].(string); ok {
			m, k, ok := kbSParse(v)
			if !ok {
				return false
			}
			mods, key = m, k
		}
	}
	return c.Shortcut(mods, key)
}
