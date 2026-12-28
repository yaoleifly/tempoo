package app

// The new-workspace dialog's folder browser: a computer's folders, listed by
// its own Alma (/api/herdr/dirs), so a workspace on a remembered computer is
// chosen the way a Mac's Open panel chooses one: click selects, double-click
// opens, the path bar goes back up, Enter chooses, New Folder makes one.

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsBrowse is the browser's state while the dialog shows it.
type hdsBrowse struct {
	open    bool
	machine string // the ssh computer whose folders these are; "" is st's own
	path    string // the folder listed
	parent  string // "" at the top of the disk
	home    string
	dirs    []string
	loading bool
	err     string
	filter  string
	sel     string // the selected subfolder, "" for none
	seq     int    // the listing asked for last; older answers are dropped
	// A Windows computer's drives (`C:\`), and whether they are what is
	// listed: the step above the top of a disk.
	drives   []string
	atDrives bool

	// New Folder: the name being typed in the list's first row.
	naming     bool
	newName    string
	newBusy    bool
	newErr     string
	newFocused bool
}

// hdsFolderListing is /api/herdr/dirs's answer; Drives only from Windows.
type hdsFolderListing struct {
	Path, Parent, Home string
	Dirs, Drives       []string
}

// hdsDrivesPath is the path-bar step that lists a Windows computer's drives.
const hdsDrivesPath = "\x00drives"

func hdsDirsError(r herdr.Response, j map[string]any, fallback string) error {
	if j == nil {
		// An older Alma answers unknown routes with its web app.
		return &herdr.AgentError{Message: i18n.T("herdr.newWorkspace.browseUpdate", "Update Alma on that computer to browse its folders.")}
	}
	if code, _ := j["code"].(string); code == "EEXIST" {
		return &herdr.AgentError{Message: i18n.T("herdr.newWorkspace.folderExists", "A folder with that name already exists.")}
	}
	msg, _ := j["error"].(string)
	if msg == "" {
		msg = fallback
	}
	return &herdr.AgentError{Message: msg}
}

// hdsListFolders asks the computer behind st for dir's subfolders ("" is
// its home folder), or machine's, one of its ssh computers.
func hdsListFolders(ctx context.Context, st *herdr.Store, machine, dir string) (hdsFolderListing, error) {
	if hdsListFoldersHook != nil {
		return hdsListFoldersHook(dir)
	}
	at := "/api/herdr/dirs?path=" + url.QueryEscape(dir)
	if machine != "" {
		at = "/api/herdr/machine/dirs?machine=" + url.QueryEscape(machine) + "&path=" + url.QueryEscape(dir)
	}
	r, err := st.Backend.Get(ctx, at)
	if err != nil {
		return hdsFolderListing{}, err
	}
	j, _ := r.JSON.(map[string]any)
	if j == nil || !r.OK {
		return hdsFolderListing{}, hdsDirsError(r, j, i18n.T("herdr.newWorkspace.browseFailed", "Couldn't open that folder."))
	}
	var out hdsFolderListing
	out.Path, _ = j["path"].(string)
	out.Parent, _ = j["parent"].(string)
	out.Home, _ = j["home"].(string)
	strs := func(k string) []string {
		var l []string
		if ds, ok := j[k].([]any); ok {
			for _, d := range ds {
				if s, ok := d.(string); ok {
					l = append(l, s)
				}
			}
		}
		return l
	}
	out.Dirs, out.Drives = strs("dirs"), strs("drives")
	return out, nil
}

// hdsMakeFolder makes name in dir on the computer behind st, or on machine.
func hdsMakeFolder(ctx context.Context, st *herdr.Store, machine, dir, name string) error {
	if hdsMakeFolderHook != nil {
		return hdsMakeFolderHook(dir, name)
	}
	at, body := "/api/herdr/dirs", map[string]any{"path": dir, "name": name}
	if machine != "" {
		at, body["machine"] = "/api/herdr/machine/dirs", machine
	}
	r, err := st.Backend.Post(ctx, at, body)
	if err != nil {
		return err
	}
	j, _ := r.JSON.(map[string]any)
	if j == nil || !r.OK {
		return hdsDirsError(r, j, i18n.T("herdr.newWorkspace.newFolderFailed", "Couldn't make the folder."))
	}
	return nil
}

// The computer, in tests.
var (
	hdsListFoldersHook func(dir string) (hdsFolderListing, error)
	hdsMakeFolderHook  func(dir, name string) error
)

// hdsBrowseTo lists dir and selects sel in it; the current listing stays
// shown until the new one comes. hdsDrivesPath lists the drives.
func (a *App) hdsBrowseTo(st *herdr.Store, dir, sel string) {
	a.hdsBrowseLoad(st, dir, sel, false)
}

// hdsBrowseLoad is hdsBrowseTo; orHome lists home instead when dir is not
// on that computer (a folder carried over from this one).
func (a *App) hdsBrowseLoad(st *herdr.Store, dir, sel string, orHome bool) {
	b := &a.hds.browse
	b.seq++
	seq := b.seq
	if dir == hdsDrivesPath {
		b.loading, b.err, b.atDrives = false, "", true
		b.path, b.parent, b.dirs = "", "", hdsDriveNames(b.drives)
		b.filter, b.sel, b.naming = "", sel, false
		return
	}
	b.loading, b.err = true, ""
	machine := b.machine
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
		defer cancel()
		l, err := hdsListFolders(ctx, st, machine, dir)
		if err != nil && orHome && dir != "" {
			l, err = hdsListFolders(ctx, st, machine, "")
		}
		a.update(func() {
			if b.seq != seq {
				return
			}
			b.loading = false
			if err != nil {
				b.err = err.Error()
				return
			}
			b.path, b.parent, b.home, b.dirs = l.Path, l.Parent, l.Home, l.Dirs
			b.filter, b.sel, b.naming, b.atDrives = "", sel, false, false
			if len(l.Drives) > 0 {
				b.drives = l.Drives
			}
		})
	}()
}

// hdsOpenBrowse shows the browser at the folder typed so far, or home.
func (a *App) hdsOpenBrowse(st *herdr.Store) {
	b := &a.hds.browse
	*b = hdsBrowse{open: true, seq: b.seq, machine: a.hds.newWsMachine}
	a.hdsBrowseTo(st, strings.TrimSpace(a.hds.newWsFolder), "")
}

// hdsBrowseUp opens the enclosing folder with the one left selected, as
// Finder's ⌘↑ does; above the top of a Windows disk are its drives.
func (a *App) hdsBrowseUp(st *herdr.Store) {
	b := &a.hds.browse
	switch {
	case b.atDrives:
	case b.parent != "":
		a.hdsBrowseTo(st, b.parent, hdsBase(b.path))
	case len(b.drives) > 0 && b.path != "":
		a.hdsBrowseTo(st, hdsDrivesPath, hdsDriveName(b.path))
	}
}

// hdsOpenDir opens name in the listing shown: a subfolder, or a drive.
func (a *App) hdsOpenDir(st *herdr.Store, name string) {
	b := &a.hds.browse
	if b.atDrives {
		a.hdsBrowseTo(st, name+`\`, "")
		return
	}
	a.hdsBrowseTo(st, hdsJoin(b.path, name), "")
}

// hdsDriveName is a Windows drive's name as the list shows it: `C:\` is C:.
func hdsDriveName(p string) string {
	if len(p) >= 2 && p[1] == ':' {
		return strings.ToUpper(p[:2])
	}
	return strings.TrimRight(p, `\`)
}

// hdsDriveLabel is how a drive's name reads in the list and the path bar: a
// WSL distro's top, \\wsl.localhost\Ubuntu, is Ubuntu (WSL); the rest as is.
func hdsDriveLabel(name string) string {
	low := strings.ToLower(name)
	for _, host := range []string{`\\wsl.localhost\`, `\\wsl$\`} {
		if strings.HasPrefix(low, host) {
			if distro := strings.Trim(name[len(host):], `\`); distro != "" && !strings.Contains(distro, `\`) {
				return distro + " (WSL)"
			}
		}
	}
	return name
}

func hdsDriveNames(drives []string) []string {
	out := make([]string, 0, len(drives))
	for _, d := range drives {
		out = append(out, hdsDriveName(d))
	}
	return out
}

// hdsTypedPath reads what is typed in the search field as a folder to go
// to, when it is one: /…, ~, ~/…, C:, C:\… or C:/… ("" otherwise).
func hdsTypedPath(s string) string {
	s = strings.TrimSpace(s)
	switch {
	case s == "~", strings.HasPrefix(s, "/"), strings.HasPrefix(s, "~/"), strings.HasPrefix(s, `~\`), strings.HasPrefix(s, `\\`):
		return s
	case len(s) >= 2 && s[1] == ':' && (s[0]|0x20 >= 'a' && s[0]|0x20 <= 'z') && (len(s) == 2 || s[2] == '/' || s[2] == '\\'):
		return s
	}
	return ""
}

// hdsBrowseChosen is the folder Choose takes: the selected one, else the
// one shown.
func (b *hdsBrowse) chosen() string {
	if b.sel != "" {
		return hdsJoin(b.path, b.sel)
	}
	return b.path
}

// hdsStartNewFolder puts a name row at the top of the list.
func (a *App) hdsStartNewFolder() {
	b := &a.hds.browse
	if b.path == "" || b.loading {
		return
	}
	name := i18n.T("herdr.newWorkspace.untitledFolder", "untitled folder")
	taken := map[string]bool{}
	for _, d := range b.dirs {
		taken[strings.ToLower(d)] = true
	}
	for i := 2; taken[strings.ToLower(name)]; i++ {
		name = i18n.T("herdr.newWorkspace.untitledFolder", "untitled folder") + " " + itoa(i)
	}
	b.naming, b.newName, b.newErr, b.newFocused, b.filter = true, name, "", false, ""
}

// hdsFinishNewFolder makes the folder named so far and selects it.
func (a *App) hdsFinishNewFolder(st *herdr.Store) {
	b := &a.hds.browse
	name := strings.TrimSpace(b.newName)
	if b.newBusy {
		return
	}
	if name == "" {
		b.naming = false
		return
	}
	b.newBusy, b.newErr = true, ""
	dir, seq, machine := b.path, b.seq, b.machine
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
		defer cancel()
		err := hdsMakeFolder(ctx, st, machine, dir, name)
		a.update(func() {
			b.newBusy = false
			if b.seq != seq || b.path != dir {
				return
			}
			if err != nil {
				b.newErr = err.Error()
				return
			}
			a.hdsBrowseTo(st, dir, name)
		})
	}()
}

// hdsSep is the computer's path separator, as its paths show it.
func hdsSep(p string) string {
	if strings.Contains(p, `\`) && !strings.Contains(p, "/") {
		return `\`
	}
	return "/"
}

// hdsJoin is dir/name in the computer's own separator.
func hdsJoin(dir, name string) string {
	sep := hdsSep(dir)
	return strings.TrimRight(dir, sep) + sep + name
}

// hdsBase is the last name in p.
func hdsBase(p string) string {
	sep := hdsSep(p)
	p = strings.TrimRight(p, sep)
	return p[strings.LastIndex(p, sep)+1:]
}

// hdsCrumb is one step of the path bar: its label and the folder it opens.
type hdsCrumb struct{ label, path string }

// hdsCrumbs is p as path-bar steps; home is one step, "~".
func hdsCrumbs(p, home string) []hdsCrumb {
	sep := hdsSep(p)
	var out []hdsCrumb
	rest := p
	if home != "" && (p == home || strings.HasPrefix(p, strings.TrimRight(home, sep)+sep)) {
		out = append(out, hdsCrumb{"~", home})
		rest = strings.TrimPrefix(p[len(home):], sep)
		p = home
	} else {
		// The disk's top: "/", "C:\", or a share's, "\\host\share\".
		top := sep
		if sep == `\` {
			top = hdsWinTop(p)
		}
		out = append(out, hdsCrumb{hdsDriveLabel(strings.TrimSuffix(top, `\`)), top})
		rest = strings.TrimPrefix(p, top)
		p = top
	}
	for _, name := range strings.Split(rest, sep) {
		if name == "" {
			continue
		}
		p = hdsJoin(p, name)
		out = append(out, hdsCrumb{name, p})
	}
	return out
}

// hdsWinTop is the top of the Windows disk or share p is on.
func hdsWinTop(p string) string {
	from, names := 0, 1
	if strings.HasPrefix(p, `\\`) {
		from, names = 2, 2
	}
	for i := from; i < len(p); i++ {
		if p[i] == '\\' {
			if names--; names == 0 {
				return p[:i+1]
			}
		}
	}
	return p
}

// hdsBrowseCrumbs is the path bar's steps: on a Windows computer the
// drives ("This PC") come first.
func hdsBrowseCrumbs(b *hdsBrowse) []hdsCrumb {
	pc := hdsCrumb{i18n.T("herdr.newWorkspace.drives", "This PC"), hdsDrivesPath}
	if b.atDrives {
		return []hdsCrumb{pc}
	}
	crumbs := hdsCrumbs(b.path, b.home)
	if len(b.drives) > 0 && b.path != "" {
		crumbs = append([]hdsCrumb{pc}, crumbs...)
	}
	return crumbs
}

// hdsFilterDirs is the names containing f, ignoring case.
func hdsFilterDirs(dirs []string, f string) []string {
	f = strings.ToLower(strings.TrimSpace(f))
	if f == "" {
		return dirs
	}
	var out []string
	for _, d := range dirs {
		if strings.Contains(strings.ToLower(d), f) {
			out = append(out, d)
		}
	}
	return out
}

// hdsBrowseBody is the dialog's body while browsing: the path bar, a search
// field and the subfolders. ↑↓ select, → or ⌘↓ opens, ← or ⌘↑ goes up
// (Backspace too, in an empty search), Enter chooses.
func (a *App) hdsBrowseBody(c *ui.Context, p *theme.Palette, st *herdr.Store, choose func()) {
	b := &a.hds.browse
	typed := hdsTypedPath(b.filter)
	shown := b.dirs
	if typed == "" {
		shown = hdsFilterDirs(b.dirs, b.filter)
	}
	hot := -1
	for i, d := range shown {
		if d == b.sel {
			hot = i
		}
	}
	if hot < 0 {
		b.sel = ""
	}
	move := func(d int) {
		if len(shown) == 0 {
			return
		}
		i := hot + d
		if hot < 0 {
			i = 0
			if d < 0 {
				i = len(shown) - 1
			}
		}
		if i >= 0 && i < len(shown) {
			b.sel = shown[i]
		}
	}
	open := func(name string) { a.hdsOpenDir(st, name) }
	ui.Column(c).Gap(6.5).Padding(6.5, 19.5).Children(func() {
		a.hdsPathBar(c, p, st)
		in := g3Input(c.Key("hds-browse-filter"), p, &b.filter, i18n.T("herdr.newWorkspace.filter", "Search"))
		in.FontSize(textXs)
		if !b.naming {
			in.Focus()
		}
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Composing() || k.Mods&^ui.Super != 0 {
				return false
			}
			cmd := k.Mods == ui.Super
			empty := k.Text() == ""
			switch {
			case k.Key == ui.KeyDown && cmd, k.Key == ui.KeyRight && !cmd && empty:
				if b.sel != "" {
					open(b.sel)
				}
				return true
			case k.Key == ui.KeyUp && cmd, k.Key == ui.KeyLeft && !cmd && empty, k.Key == ui.KeyBackspace && !cmd && empty:
				a.hdsBrowseUp(st)
				return true
			case k.Key == ui.KeyDown && !cmd:
				move(1)
				return true
			case k.Key == ui.KeyUp && !cmd:
				move(-1)
				return true
			}
			return false
		})
		switch {
		case !in.Submitted():
		case typed != "":
			a.hdsBrowseTo(st, typed, "") // a path typed there opens it
		case b.atDrives && b.sel != "":
			open(b.sel)
		case b.path != "":
			choose()
		}
		ui.Scroll(c.Key("hds-browse-list:" + b.path)).Height(234).Children(func() {
			if b.naming {
				a.hdsNewFolderRow(c, p, st)
			}
			if len(shown) == 0 && !b.loading && !b.naming {
				msg := i18n.T("herdr.newWorkspace.noFolders", "No folders here")
				if b.err != "" {
					msg = b.err
				}
				ui.Box(c).FillWidth().Padding(19.5, 6.5).Children(func() {
					g4Xs(c, msg, p.MutedForeground)
				})
				return
			}
			for _, name := range shown {
				name := name
				on := b.sel == name
				label := name
				if b.atDrives {
					label = hdsDriveLabel(name)
				}
				row := ui.ButtonBase(c.Key("dir:"+name)).FillWidth().Height(26).Gap(6.5).Radius(radiusMd).Padding(0, 6.5).AlignItems(ui.Center).Label(label)
				fg, icon := p.Foreground, p.MutedForeground
				switch {
				case on:
					row.Background(p.Primary)
					fg, icon = p.PrimaryForeground, p.PrimaryForeground
				case row.Hovered():
					row.Background(p.Muted.Alpha(0.6))
				}
				row.Children(func() {
					ui.Icon(c, apIFolder).Size(13, 13).Shrink(0).TextColor(icon)
					ui.Text(c, label).Grow(1).Shrink(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).
						TextColor(fg).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
					ui.Icon(c, apIChevronRight).Size(11.375, 11.375).Shrink(0).TextColor(icon.Alpha(0.7))
				})
				if row.DoubleClicked() {
					open(name)
				} else if row.Clicked() {
					b.sel = name
				}
			}
		})
		if b.err != "" && len(shown) > 0 {
			g4Xs(c, b.err, p.Destructive)
		}
	})
}

// hdsPathBar is the folder's path as steps, each opening its folder, the
// last steps kept when they don't all fit.
func (a *App) hdsPathBar(c *ui.Context, p *theme.Palette, st *herdr.Store) {
	b := &a.hds.browse
	crumbs := hdsBrowseCrumbs(b)
	// 480 dialog − 2×19.5 padding − the spinner.
	const maxW = 480 - 39 - 20
	sepW, _ := c.MeasureText(0, ui.Span{Text: " › ", Size: textXs})
	width := func(cs []hdsCrumb) float32 {
		var w float32
		for i, cr := range cs {
			tw, _ := c.MeasureText(0, ui.Span{Text: cr.label, Size: textXs, Weight: 500})
			w += tw + 9.75
			if i > 0 {
				w += sepW
			}
		}
		return w
	}
	cut := false
	for len(crumbs) > 1 && width(crumbs) > maxW {
		crumbs, cut = crumbs[1:], true
	}
	ui.Row(c).Height(22.75).AlignItems(ui.Center).Children(func() {
		if cut {
			ui.Text(c, "… ›").FontSize(textXs).TextColor(p.MutedForeground).Padding(0, 3.25)
		}
		for i, cr := range crumbs {
			cr := cr
			last := i == len(crumbs)-1
			if i > 0 {
				ui.Text(c, "›").FontSize(textXs).TextColor(p.MutedForeground).Padding(0, 1.625)
			}
			bt := ui.ButtonBase(c.Key("crumb:"+cr.path)).Height(22.75).Padding(0, 4.875).Radius(radiusMd).AlignItems(ui.Center).Shrink(1).MinWidth(0).Label(cr.label)
			fg := p.MutedForeground
			if last {
				fg = p.Foreground
			} else if bt.Hovered() {
				bt.Background(p.Muted.Alpha(0.6))
				fg = p.Foreground
			}
			bt.Children(func() {
				ui.Text(c, cr.label).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(fg).MaxLines(1).Ellipsis("…")
			})
			if bt.Clicked() && !last {
				a.hdsBrowseTo(st, cr.path, "")
			}
		}
		ui.Box(c).Grow(1)
		if b.loading || b.newBusy {
			sp := ui.Box(c.Key("hds-browse-spin")).Shrink(0)
			sp.Children(func() { g4Spin(sp, ui.Icon(c, hdsILoader2).Size(11.375, 11.375).TextColor(p.MutedForeground)) })
		}
	})
}

// hdsNewFolderRow is the name of the folder New Folder makes, being typed
// where it will appear: Enter makes it, Escape (the dialog's) drops it.
func (a *App) hdsNewFolderRow(c *ui.Context, p *theme.Palette, st *herdr.Store) {
	b := &a.hds.browse
	ui.Row(c).FillWidth().Height(30).Gap(6.5).Padding(0, 3.25, 0, 6.5).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, apIFolder).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
		in := ui.TextInputBase(c.Key("hds-newfolder"), &b.newName).Height(24).Padding(0, 6.5).Grow(1).MinWidth(0).
			FontSize(textSm).Radius(radiusMd).Border(1, p.Ring).Background(p.Background).TextColor(p.Foreground)
		in.Focus()
		if !b.newFocused {
			b.newFocused = true
			in.SetTextSelection(0, len([]rune(b.newName)))
		}
		if in.Submitted() {
			a.hdsFinishNewFolder(st)
		}
	})
	if b.newErr != "" {
		ui.Box(c).Padding(0, 6.5, 3.25, 26).Children(func() { g4Xs(c, b.newErr, p.Destructive) })
	}
}
