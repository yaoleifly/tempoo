package app

// More folders for a herdr workspace: besides the folder it was opened in,
// a workspace may span a backend and a frontend repo, a shared library.
// The computer's Alma keeps them (electron/herdr/workspace-dirs.ts) and
// hands them to every agent started in the workspace (--add-dir); the
// snapshot carries them as extra_dirs.

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsFolders is the workspace's Folders dialog.
type hdsFolders struct {
	open bool
	pres presence
	ws   herdr.Workspace
	dirs []string
	in   string
	busy bool
	err  string
}

// hdsOpenFolders opens the Folders dialog for ws.
func (a *App) hdsOpenFolders(ws herdr.Workspace) {
	f := &a.hds.folders
	*f = hdsFolders{open: true, pres: f.pres, ws: ws, dirs: slices.Clone(ws.ExtraDirs)}
}

func (a *App) hdsFoldersDialog(c *ui.Context, p *theme.Palette, sel hdsSel) {
	f := &a.hds.folders
	cancel := func() {
		if !f.busy {
			f.open = false
		}
	}
	save := func() {
		st := sel.Store
		if st == nil || f.busy {
			return
		}
		dirs := hdsDirsWithTyped(f.dirs, f.in)
		f.busy, f.err = true, ""
		id := f.ws.ID
		go func() {
			out, err := st.SetWorkspaceDirs(a.ctx, id, dirs)
			a.update(func() {
				f.busy = false
				if err != nil {
					f.err = err.Error()
					return
				}
				f.dirs, f.in, f.open = out, "", false
			})
		}()
	}
	msgDialog(c, p, "hds-folders", &f.pres, f.open, cancel, 440, func() {
		g4DlgHeader(c, p, f.ws.Title(), "")
		ui.Column(c).Gap(6.5).Padding(sgStep6, sgStep16).Children(func() {
			g4Text(c, i18n.T("projectCard.folders", "More folders"), textXs, 13, 500, p.Foreground)
			a.hdsDirsEditor(c.Key("dirs"), p, &f.dirs, &f.in, sel.Host == nil || !sel.Host.Remote, f.pres.entering)
			if f.err != "" {
				g4Xs(c, f.err, p.Destructive)
			}
		})
		g4DlgFooter(c, func() {
			if g4Btn(c, p, g4B{v: g4Outline, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
				cancel()
			}
			if g4Btn(c, p, g4B{v: g4Primary, label: i18n.T("common.save", "Save"), disabled: f.busy, spin: f.busy}).Clicked() {
				save()
			}
		})
	})
}

// hdsDirsWithTyped is dirs and the folder still in the field, which a
// Save or Create takes as if it had been added.
func hdsDirsWithTyped(dirs []string, typed string) []string {
	out := slices.Clone(dirs)
	if t := strings.TrimSpace(typed); t != "" && !slices.Contains(out, t) {
		out = append(out, t)
	}
	return out
}

// hdsDirsEditor lists dirs, each with a remove button, over a field that
// adds one (Enter, or Choose… on this computer).
func (a *App) hdsDirsEditor(c *ui.Context, p *theme.Palette, dirs *[]string, in *string, local, focus bool) {
	add := func(d string) {
		if d = strings.TrimSpace(d); d != "" && !slices.Contains(*dirs, d) {
			*dirs = append(*dirs, d)
		}
	}
	ui.Column(c).Gap(4.875).Children(func() {
		for i, d := range *dirs {
			row := ui.Row(c.Key(fmt.Sprint("d", i, d))).Height(26).Padding(0, 6.5).Gap(6.5).Radius(radiusMd).AlignItems(ui.Center).Background(p.Muted.Alpha(0.5))
			row.Children(func() {
				ui.Icon(c, cmpFolderOpen).Size(12, 12).Shrink(0).TextColor(p.MutedForeground)
				ui.Text(c, d).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
				if pjIconBtn(c.Key("del"), p, pjiTrash2, 12, i18n.T("common.remove", "Remove"), false).Clicked() {
					*dirs = slices.DeleteFunc(slices.Clone(*dirs), func(x string) bool { return x == d })
				}
			})
		}
		ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
			field := g3Input(c.Key("in"), p, in, "~/projects/lib")
			field.Font(theme.FontMono).FontSize(textXs).Grow(1).MinWidth(0)
			if focus {
				field.Focus()
			}
			field.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter && k.Mods == 0 {
					add(*in)
					*in = ""
					return true
				}
				return false
			})
			if local && g4Btn(c, p, g4B{v: g4Outline, icon: cmpFolderOpen, iconSize: 11.375, label: i18n.T("herdr.newWorkspace.browse", "Choose…")}).Clicked() {
				a.pickFolderFrom(hdsPickFrom(*in, *dirs, runtime.GOOS == "windows"), add)
			}
			if g4Btn(c, p, g4B{v: g4Outline, icon: pjiPlus, iconSize: 13, iconOnly: true, tip: i18n.T("projectCard.addFolder", "Add folder"),
				label: i18n.T("projectCard.addFolder", "Add folder"), disabled: strings.TrimSpace(*in) == ""}).Clicked() {
				add(*in)
				*in = ""
			}
		})
	})
}

// pickFolder opens the OS folder picker off the UI goroutine and hands
// the folder picked to set on it.
func (a *App) pickFolder(set func(string)) { a.pickFolderFrom("", set) }

// pickFolderFrom is pickFolder opening at from, or at the nearest folder
// above it that is there; with "" the OS picks the place, the last one used
// as a rule.
func (a *App) pickFolderFrom(from string, set func(string)) {
	if d1HdsPickHook != nil {
		if path := d1HdsPickHook(); path != "" {
			set(path)
		}
		return
	}
	go func() {
		// Looked at here and not by the picker: a stopped WSL distro starts
		// for it, and that takes seconds.
		paths, err := openFolderPicker(pickStart(from, folderThere))
		if err != nil || len(paths) == 0 || paths[0] == "" {
			return
		}
		a.update(func() { set(paths[0]) })
	}()
}

// openFolderPicker is the OS folder picker at a folder; tests stand in for it.
var openFolderPicker = func(at string) ([]string, error) {
	if !mygo.App.IsReady() {
		return nil, nil
	}
	return mygo.Dialog.Open(mygo.OpenDialogOptions{Directory: true, CreateDirectories: true, DefaultPath: at})
}

func folderThere(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// pickStart is the folder a picker opens at for a path somebody typed: that
// folder, else the nearest one above it. A bare `\\wsl.localhost` is given
// back as it is: only the Windows shell can open it (it lists the distros), a
// stat says there is nothing there. "" when no folder can be named.
func pickStart(typed string, there func(string) bool) string {
	p := strings.TrimSpace(typed)
	if rest, ok := strings.CutPrefix(p, "~"); ok && (rest == "" || rest[0] == '/' || rest[0] == '\\') {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		p = home + rest
	}
	if unc := strings.ReplaceAll(p, "/", `\`); strings.HasPrefix(unc, `\\`) {
		parts := strings.FieldsFunc(unc, func(r rune) bool { return r == '\\' })
		for n := len(parts); n > 1; n-- {
			at := `\\` + strings.Join(parts[:n], `\`)
			if n == 2 {
				at += `\` // a share's top folder
			}
			if there(at) {
				return at
			}
		}
		if len(parts) > 0 {
			return `\\` + parts[0]
		}
		return ""
	}
	drive := hdsWinPath(p)
	if !drive && !strings.HasPrefix(p, "/") {
		return ""
	}
	for {
		if there(p) {
			return p
		}
		trimmed := strings.TrimRight(p, `/\`)
		i := strings.LastIndexByte(trimmed, '/')
		if drive {
			i = strings.LastIndexAny(trimmed, `/\`)
		}
		if i <= 0 {
			return ""
		}
		if p = trimmed[:i]; len(p) == 2 && drive {
			p += `\` // C: alone is the drive's current folder
		}
	}
}

// hdsWinPath reports a path as Windows writes it: `C:\…` or `\\host\…`.
func hdsWinPath(p string) bool {
	return strings.HasPrefix(p, `\\`) ||
		len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') && (p[0]|0x20 >= 'a' && p[0]|0x20 <= 'z')
}

// hdsPickFrom is where the new-workspace dialog's picker opens: at the folder
// typed. With nothing typed the OS goes to the place it used last. On Windows
// any other dialog of Alma moves that place, away from a WSL distro too, so
// there it is the folder the most used workspace is in.
func hdsPickFrom(typed string, recent []string, windows bool) string {
	if typed = strings.TrimSpace(typed); typed != "" || !windows {
		return typed
	}
	for _, dir := range recent {
		if !hdsWinPath(dir) {
			continue
		}
		if i := strings.LastIndexAny(strings.TrimRight(dir, `/\`), `/\`); i > 2 {
			return dir[:i]
		}
		return dir
	}
	return ""
}

// hdsNewWsDirs is the new-workspace dialog's more folders: a quiet
// "More folders" button until one is wanted.
func (a *App) hdsNewWsDirs(c *ui.Context, p *theme.Palette, sel hdsSel) {
	s := &a.hds
	if !s.newWsDirsOpen && len(s.newWsDirs) == 0 {
		b := g4Btn(c.Key("more-dirs"), p, g4B{v: g4Ghost, sm: true, icon: pjiPlus, iconSize: 12, label: i18n.T("projectCard.folders", "More folders"), fg: p.MutedForeground})
		b.AlignSelf(ui.Start)
		if b.Clicked() {
			s.newWsDirsOpen = true
		}
		return
	}
	ui.Column(c.Key("dirs")).Gap(4.875).Children(func() {
		g4Text(c, i18n.T("projectCard.folders", "More folders"), textXs, 13, 500, p.Foreground)
		a.hdsDirsEditor(c, p, &s.newWsDirs, &s.newWsDirIn, sel.Host == nil || !sel.Host.Remote, false)
	})
}
