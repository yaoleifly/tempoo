package app

// PromptsPicker's ACP agent commands and plugin commands: an ACP thread
// lists its agent's slash commands (getACPCommands) after the built-ins and
// the prompts (cmpSlashPromptsLead), then the enabled plugins' commands,
// then skills.

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// tkSlashLoad starts the lazy loads the picker needs for composer key
// when its text matches the slash-command trigger: the ACP list for an ACP
// thread's provider and the plugin commands (again after f2PlCommandsTTL).
// Checking cmpSlashTrigger instead of strings.Contains avoids eagerly
// spawning an ACP agent when the user pastes a URL or file path (Discord: xiaoyumuxi).
func (a *App) tkSlashLoad(key, text string) {
	if a.client == nil || !cmpSlashTrigger.MatchString(cmpSlashTail(text)) {
		return
	}
	a.tkPluginsLoad()
	pid := a.tkACPProvider(key)
	if pid == "" {
		return
	}
	k := key + "\x00" + pid
	if a.tk.acp == nil {
		a.tk.acp = map[string]*tkACPList{}
	}
	if a.tk.acp[k] != nil {
		return
	}
	l := &tkACPList{loading: true}
	a.tk.acp[k] = l
	cl, ctx := a.client, a.ctx
	go func() {
		cmds, err := cl.TkACPCommands(ctx, key, pid)
		a.update(func() {
			l.loading = false
			if err == nil {
				l.cmds = cmds
				a.tk.slashGen++
			}
		})
	}()
}

// tkACPProvider is the provider id when composer key is a thread whose
// model is an ACP provider's (Chat.tsx's acpProviderId), else "".
func (a *App) tkACPProvider(key string) string {
	if key == "" {
		return ""
	}
	m := a.cmpModel(a.pickModel())
	if m == nil || m.ProviderType != "acp" {
		return ""
	}
	return m.ProviderID
}

// tkACPList is composer key's loaded ACP commands.
func (a *App) tkACPList(key string) *tkACPList {
	pid := a.tkACPProvider(key)
	if pid == "" || a.tk.acp == nil {
		return nil
	}
	return a.tk.acp[key+"\x00"+pid]
}

// tkSlashCounts reports how many ACP and plugin commands there are.
func (a *App) tkSlashCounts(key string) (acp, plugins int) {
	if l := a.tkACPList(key); l != nil {
		acp = len(l.cmds)
	}
	return acp, len(a.tk.plugins)
}

// tkSlashItems appends the ACP commands (name or description match) and
// the plugin commands (id, title or description match).
func (a *App) tkSlashItems(items []cmpSlashItem, key, search, lower string) []cmpSlashItem {
	if l := a.tkACPList(key); l != nil {
		for _, cmd := range l.cmds {
			if search != "" && !strings.Contains(strings.ToLower(cmd.Name), lower) && !strings.Contains(strings.ToLower(cmd.Description), lower) {
				continue
			}
			hint := ""
			if cmd.Input != nil {
				hint = cmd.Input.Hint
			}
			items = append(items, cmpSlashItem{kind: cmpSlashACP, id: cmd.Name, name: cmd.Name, label: "/" + cmd.Name, desc: strings.Join(strings.Fields(cmd.Description), " "), hint: hint})
		}
	}
	for _, cmd := range a.tk.plugins {
		if search != "" && !strings.Contains(strings.ToLower(cmd.ID), lower) && !strings.Contains(strings.ToLower(cmd.Title), lower) && !strings.Contains(strings.ToLower(cmd.Description), lower) {
			continue
		}
		desc := cmd.Description
		if desc == "" {
			desc = cmd.Title
		}
		if desc == "" {
			desc = i18n.T("chat.pluginCommand", "Plugin command")
		}
		items = append(items, cmpSlashItem{kind: cmpSlashPlugin, id: cmd.ID, name: cmd.Title, label: "/" + cmd.ID, desc: strings.Join(strings.Fields(desc), " ")})
	}
	return items
}

// tkSlashPick is handleSlashSelect for an ACP or a plugin command. ok is
// false for the other kinds.
func (a *App) tkSlashPick(it cmpSlashItem, base string) (string, bool) {
	switch it.kind {
	case cmpSlashACP:
		// An agent's command fills the composer, with or without a hint, as
		// in the Herdr composer: codex lists its skills here ("/$name"), and
		// a skill wants the task after it (X: @JcPu121734). Enter again
		// sends it.
		if base == "" {
			return "/" + it.name + " ", true
		}
		return base + " /" + it.name + " ", true
	case cmpSlashPlugin:
		a.tkRunPluginCommand(it)
		return base, true
	}
	return "", false
}

// tkRunPluginCommand is executePluginCommand: POST
// /api/plugins/execute-command (server-patches/plugins-channel.patch); a
// failure toasts "<name> failed: <message>" like Electron's catch.
func (a *App) tkRunPluginCommand(it cmpSlashItem) {
	name := it.name
	if name == "" {
		name = it.id
	}
	cl, ctx := a.client, a.ctx
	if cl == nil {
		a.showError(name + " failed: " + i18n.T("chat.pluginCommandUnavailable", "Plugin commands API not available"))
		return
	}
	go func() {
		_, err := cl.BrPlExecuteCommand(ctx, it.id, nil, false)
		if err == nil {
			return
		}
		msg := err.Error()
		if e, ok := err.(*api.Error); ok && e.Status == 404 && e.Message == "Route not found" {
			msg = i18n.T("chat.pluginCommandUnavailable", "Plugin commands API not available")
		}
		a.update(func() { a.showError(name + " failed: " + msg) })
	}()
}

// tkSlashLabel is the row's command: the mono /name in primary and, for an
// ACP command with an input hint, the hint in xs muted italic beside it.
func (a *App) tkSlashLabel(c *ui.Context, p *theme.Palette, it cmpSlashItem) {
	label := func() {
		ui.Text(c, it.label).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Primary).MaxLines(1)
	}
	if it.hint == "" {
		label()
		return
	}
	ui.Row(c).Gap(6.5).AlignItems(ui.Center).MinWidth(0).Children(func() {
		label()
		ui.Text(c, "<"+it.hint+">").FontSize(textXs).LineHeight(lhXs).Italic().TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
	})
}

// tkPluginsLoad fetches the plugin commands, again after f2PlCommandsTTL,
// for the slash picker and the command palette.
func (a *App) tkPluginsLoad() {
	if a.client == nil || a.tk.plugGet || time.Since(a.tk.plugAt) <= f2PlCommandsTTL {
		return
	}
	a.tk.plugGet = true
	cl, ctx := a.client, a.ctx
	go func() {
		cmds, err := cl.F2PluginCommands(ctx)
		a.update(func() {
			a.tk.plugGet, a.tk.plugAt = false, time.Now()
			if err == nil {
				a.tk.plugins = cmds
				a.tk.slashGen++
				a.pal.gen++
			}
		})
	}()
}
