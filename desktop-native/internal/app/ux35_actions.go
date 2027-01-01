package app

// T3Code's project scripts: a project's commands (dev server, tests, lint)
// one click away in the thread's header, each run in a terminal of its
// own. Alma had the dock's terminal, where the command had to be typed
// every time. Now a play icon sits beside the title's workspace:
//
//   - its menu lists the project's actions, and, with nothing to set up,
//     what the project already declares: package.json's scripts (run with
//     the package manager its lockfile names), Makefile targets, cargo and
//     go — T3Code starts every project empty;
//   - an action runs in the dock's Terminal, in a session named after it;
//     running it again restarts it there (Ctrl-C, then the command) rather
//     than piling up terminals;
//   - ⌘⇧R runs the last action again (Run Action in the palette);
//   - Add action… saves a name and a command for the project, Edit
//     changes or deletes one.

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ux35Action is a command run in the project's folder.
type ux35Action struct {
	Name    string `json:"name"`
	Command string `json:"command"`
}

// ux35Proj is a project's saved actions and the last command run.
type ux35Proj struct {
	Actions []ux35Action `json:"actions,omitempty"`
	Last    string       `json:"last,omitempty"` // a command
}

const ux35Key = "alma:project-actions"

func init() {
	palHooks["action:run-action"] = func(a *App) { a.ux35RunLast() }
	paletteActions = append(paletteActions,
		paletteActionItem{id: "action:run-action", labelKey: "settings.keybindings.runAction.label", label: "Run action",
			keywords: []string{"run", "script", "action", "dev", "test", "build", "terminal", "task"}, icon: piPlay, needsThread: true})
}

var ux35 struct {
	pending  *ux35Action // waiting for the dock to bind the thread's workspace
	pendFor  string      // the thread it was asked in
	pendAt   time.Time
	dlg      bool
	dlgPres  presence
	dlgPath  string
	dlgIndex int // -1: a new action
	dlgName  string
	dlgCmd   string
	dlgFocus bool
}

func ux35Projects() map[string]*ux35Proj {
	m := map[string]*ux35Proj{}
	artPrefGet(ux35Key, &m)
	return m
}

func ux35Get(path string) *ux35Proj {
	if p := ux35Projects()[path]; p != nil {
		return p
	}
	return &ux35Proj{}
}

func ux35Put(path string, p *ux35Proj) {
	m := ux35Projects()
	if len(p.Actions) == 0 && p.Last == "" {
		delete(m, path)
	} else {
		m[path] = p
	}
	artPrefSet(ux35Key, m)
}

// ---- what a project declares ----

var ux35MakeRE = lazyre.New(`^([A-Za-z0-9][A-Za-z0-9_.-]*)\s*:([^=]|$)`)

// ux35Common is the order package.json scripts are offered in.
var ux35Common = map[string]int{"dev": 0, "start": 1, "build": 2, "test": 3, "lint": 4, "typecheck": 5, "format": 6}

// ux35Detect is what dir declares: package.json scripts, Makefile
// targets, cargo, go. Commands only; a name is the command.
func ux35Detect(dir string) []ux35Action {
	if dir == "" {
		return nil
	}
	var out []ux35Action
	add := func(cmd string) { out = append(out, ux35Action{Name: cmd, Command: cmd}) }
	if b, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(b, &pkg) == nil && len(pkg.Scripts) > 0 {
			run := ux35PackageRunner(dir)
			names := make([]string, 0, len(pkg.Scripts))
			for n := range pkg.Scripts {
				if !strings.HasPrefix(n, "pre") && !strings.HasPrefix(n, "post") {
					names = append(names, n)
				}
			}
			sort.Slice(names, func(i, j int) bool {
				ri, oki := ux35Common[names[i]]
				rj, okj := ux35Common[names[j]]
				switch {
				case oki && okj:
					return ri < rj
				case oki != okj:
					return oki
				}
				return names[i] < names[j]
			})
			for _, n := range names[:min(len(names), 8)] {
				add(run + " " + n)
			}
		}
	}
	if f, err := os.Open(filepath.Join(dir, "Makefile")); err == nil {
		seen := map[string]bool{}
		sc := bufio.NewScanner(f)
		n := 0
		for sc.Scan() && n < 6 {
			if m := ux35MakeRE.FindStringSubmatch(sc.Text()); m != nil && !seen[m[1]] && m[1] != "PHONY" {
				seen[m[1]] = true
				add("make " + m[1])
				n++
			}
		}
		f.Close()
	}
	if ux35Exists(dir, "Cargo.toml") {
		add("cargo run")
		add("cargo test")
	}
	if ux35Exists(dir, "go.mod") {
		add("go test ./...")
		add("go build ./...")
	}
	return out[:min(len(out), 12)]
}

// ux35PackageRunner is how dir's package.json scripts run: the package
// manager its lockfile names.
func ux35PackageRunner(dir string) string {
	switch {
	case ux35Exists(dir, "pnpm-lock.yaml"):
		return "pnpm run"
	case ux35Exists(dir, "bun.lock"), ux35Exists(dir, "bun.lockb"):
		return "bun run"
	case ux35Exists(dir, "yarn.lock"):
		return "yarn"
	}
	return "npm run"
}

func ux35Exists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

// ---- running ----

// ux35Run runs act in the dock's Terminal, in its own session: the one
// named after it when it is there (restarted), else a new one.
func (a *App) ux35Run(path string, act ux35Action) {
	act.Command = strings.TrimSpace(act.Command)
	if act.Command == "" || a.client == nil || a.current == "" {
		return
	}
	if path != "" {
		pr := ux35Get(path)
		pr.Last = act.Command
		ux35Put(path, pr)
	}
	s := a.artS()
	if s.wsID == "" || s.threadID != a.current {
		// The dock binds the thread's workspace on opening; the action
		// waits for it (ux35Tick).
		ux35.pending, ux35.pendFor, ux35.pendAt = &act, a.current, time.Now()
		a.artOpen(artTabTerminal)
		return
	}
	a.ux35RunBound(act)
}

func (a *App) ux35RunBound(act ux35Action) {
	s := a.artS()
	c := a.client
	st := &s.term
	a.artOpen(artTabTerminal)
	for _, ss := range st.sessions {
		if ss.project && ss.name == act.Name {
			st.active, st.focusReq = ss.id, true
			id := ss.id
			go func() {
				_ = c.ArtTerminalInput(a.ctx, id, "\x03")
				time.Sleep(150 * time.Millisecond)
				_ = c.ArtTerminalInput(a.ctx, id, act.Command+"\r")
			}()
			return
		}
	}
	// The project's terminal, not the thread's: every thread of the
	// project finds it under the same tab, so parallel threads share one
	// dev server rather than each hiding its own.
	ws, seq := s.wsID, st.loadSeq
	a.artTermSized(st, func(cols, rows int) {
		go func() {
			id, err := c.ArtTerminalCreateAt(a.ctx, ws, "", act.Name, "", cols, rows)
			a.update(func() {
				if err != nil {
					a.showError(err.Error())
					return
				}
				if st.loadSeq != seq {
					return
				}
				if st.find(id) == nil {
					st.add(a, id, act.Name).project = true
				}
				st.active, st.focusReq = id, true
			})
			if err != nil {
				return
			}
			// The shell prints its prompt first (artA3TermSSH waits the same).
			time.Sleep(600 * time.Millisecond)
			_ = c.ArtTerminalInput(a.ctx, id, act.Command+"\r")
		}()
	})
}

// ux35Tick runs a waiting action once the dock has bound its thread's
// workspace; it gives up after a while, or when the thread changes.
func (a *App) ux35Tick() {
	if ux35.pending == nil {
		return
	}
	if ux35.pendFor != a.current || time.Since(ux35.pendAt) > 10*time.Second {
		if ux35.pendFor == a.current {
			a.showError(i18n.T("references.surfaceActions.needWorkspace", "This thread has no workspace — open one to create a terminal."))
		}
		ux35.pending = nil
		return
	}
	if s := a.artS(); s.wsID != "" && s.threadID == a.current && !s.binding {
		act := *ux35.pending
		ux35.pending = nil
		a.ux35RunBound(act)
		return
	}
	if a.win != nil {
		a.win.Invalidate()
	}
}

// ux35RunLast is ⌘⇧R: the project's last action, else its first, else
// Add action.
func (a *App) ux35RunLast() {
	ws := a.cvThreadWorkspace()
	if ws == nil || ws.Path == "" {
		return
	}
	pr := ux35Get(ws.Path)
	all := append(append([]ux35Action{}, pr.Actions...), ux35Detect(ux35Dir(ws.Path))...)
	for _, act := range all {
		if act.Command == pr.Last {
			a.ux35Run(ws.Path, act)
			return
		}
	}
	switch {
	case pr.Last != "":
		a.ux35Run(ws.Path, ux35Action{Name: pr.Last, Command: pr.Last}) // its action was deleted since
	case len(pr.Actions) > 0:
		a.ux35Run(ws.Path, pr.Actions[0])
	default:
		a.ux35Edit(ws.Path, -1)
	}
}

// ux35Running is the actions with a terminal open in the project: the
// menu's checks (the last command run is ⌘⇧R's, not a state to show).
func (a *App) ux35Running() map[string]bool {
	out := map[string]bool{}
	for _, ss := range a.artS().term.sessions {
		if ss.project {
			out[ss.name] = true
		}
	}
	return out
}

// ux35Dir is path when it is a folder on this computer (a remote
// server's projects declare nothing here).
func ux35Dir(path string) string {
	if path != "" && edIsLocal(path) {
		return path
	}
	return ""
}

// ---- the header ----

// ux35Crumb is the play icon beside the title's workspace.
func (a *App) ux35Crumb(c *ui.Context, p *theme.Palette, path string) {
	a.ux35Tick()
	if path == "" || !a.featOn(featRunAction) {
		return
	}
	tip := i18n.T("chat.projectActions.run", "Run an action")
	if v, ok := a.palBinding("runAction"); ok && v != "" {
		tip += "  " + kbLabel(v)
	}
	b := ui.ButtonBase(c.Key("cv-run-action")).AlignItems(ui.Center).Label(tip).Tooltip(tip).Shrink(0)
	l := a.cvMetaLook() // chatview_title.go: a tool's box in the title strip
	fg := l.button(b, p, false)
	b.Menu(func(m *ui.Menu) { a.ux35Menu(m, path) })
	b.Children(func() {
		ui.Icon(c, piPlay).Size(l.icon, l.icon).TextColor(fg).Margin(l.iconTop, 0, 0, 0) // as the folder and package icons
	})
}

func (a *App) ux35Menu(m *ui.Menu, path string) {
	pr := ux35Get(path)
	running := a.ux35Running()
	saved := map[string]bool{}
	for _, act := range pr.Actions {
		saved[act.Command] = true
		if m.Item(act.Name).Checked(running[act.Name]).Chosen() {
			a.ux35Run(path, act)
		}
	}
	var found []ux35Action
	for _, act := range ux35Detect(ux35Dir(path)) {
		if !saved[act.Command] {
			found = append(found, act)
		}
	}
	if len(found) > 0 {
		if len(pr.Actions) > 0 {
			m.Separator()
		}
		for _, act := range found {
			if m.Item(act.Name).Checked(running[act.Name]).Chosen() {
				a.ux35Run(path, act)
			}
		}
	}
	if len(pr.Actions) > 0 || len(found) > 0 {
		m.Separator()
	}
	if m.Item(i18n.T("chat.projectActions.add", "Add Action…")).Chosen() {
		a.ux35Edit(path, -1)
	}
	if len(pr.Actions) > 0 {
		m.Submenu(i18n.T("chat.projectActions.edit", "Edit Action"), func(m *ui.Menu) {
			for i, act := range pr.Actions {
				if m.Item(act.Name).Chosen() {
					a.ux35Edit(path, i)
				}
			}
		})
	}
}

// ---- the dialog ----

// ux35Edit opens the dialog on action i of path's project, -1 for a new
// one.
func (a *App) ux35Edit(path string, i int) {
	ux35.dlg, ux35.dlgPath, ux35.dlgIndex, ux35.dlgFocus = true, path, i, true
	ux35.dlgName, ux35.dlgCmd = "", ""
	if pr := ux35Get(path); i >= 0 && i < len(pr.Actions) {
		ux35.dlgName, ux35.dlgCmd = pr.Actions[i].Name, pr.Actions[i].Command
	}
}

// ux35Save stores the dialog's action; ok is false when it lacks a
// command.
func ux35Save(path string, i int, name, cmd string) bool {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = cmd
	}
	pr := ux35Get(path)
	act := ux35Action{Name: name, Command: cmd}
	if i >= 0 && i < len(pr.Actions) {
		if pr.Last == pr.Actions[i].Command {
			pr.Last = cmd
		}
		pr.Actions[i] = act
	} else {
		pr.Actions = append(pr.Actions, act)
	}
	ux35Put(path, pr)
	return true
}

func ux35Delete(path string, i int) {
	pr := ux35Get(path)
	if i < 0 || i >= len(pr.Actions) {
		return
	}
	if pr.Last == pr.Actions[i].Command {
		pr.Last = ""
	}
	pr.Actions = append(pr.Actions[:i:i], pr.Actions[i+1:]...)
	ux35Put(path, pr)
}

func (a *App) ux35Dialog(c *ui.Context, p *theme.Palette) {
	cancel := func() { ux35.dlg = false }
	editing := ux35.dlgIndex >= 0
	title := i18n.T("chat.projectActions.addTitle", "Add Action")
	if editing {
		title = i18n.T("chat.projectActions.editTitle", "Edit Action")
	}
	save := func(run bool) {
		path, i := ux35.dlgPath, ux35.dlgIndex
		if !ux35Save(path, i, ux35.dlgName, ux35.dlgCmd) {
			return
		}
		ux35.dlg = false
		if run {
			pr := ux35Get(path)
			if i < 0 {
				i = len(pr.Actions) - 1
			}
			if i >= 0 && i < len(pr.Actions) {
				a.ux35Run(path, pr.Actions[i])
			}
		}
	}
	msgDialog(c, p, "ux35-action", &ux35.dlgPres, ux35.dlg, cancel, 420, func() {
		g4DlgHeader(c, p, title, "")
		ui.Column(c).Gap(6.5).Padding(sgStep6, sgStep16).Children(func() {
			name := g3Input(c.Key("ux35-name"), p, &ux35.dlgName, i18n.T("chat.projectActions.name", "Name (e.g. Dev server)"))
			cmd := g3Input(c.Key("ux35-cmd"), p, &ux35.dlgCmd, i18n.T("chat.projectActions.command", "Command (e.g. pnpm dev)"))
			if ux35.dlgFocus && ux35.dlgPres.entering {
				ux35.dlgFocus = false
				name.Focus()
			}
			if name.Submitted() {
				cmd.Focus()
			}
			if cmd.Submitted() {
				save(!editing)
			}
		})
		g4DlgFooter(c, func() {
			if editing {
				if g4Btn(c, p, g4B{v: g4Danger, label: i18n.T("common.delete", "Delete")}).Clicked() {
					ux35Delete(ux35.dlgPath, ux35.dlgIndex)
					ux35.dlg = false
				}
				ui.Box(c).Grow(1)
			}
			if g4Btn(c, p, g4B{v: g4Outline, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
				cancel()
			}
			blank := strings.TrimSpace(ux35.dlgCmd) == ""
			if !editing && g4Btn(c, p, g4B{v: g4Outline, label: i18n.T("common.save", "Save"), disabled: blank}).Clicked() {
				save(false)
			}
			label := i18n.T("chat.projectActions.saveRun", "Save and Run")
			if editing {
				label = i18n.T("common.save", "Save")
			}
			if g4Btn(c, p, g4B{v: g4Primary, label: label, disabled: blank}).Clicked() {
				save(!editing)
			}
		})
	})
}
