package herdr

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// wslTabs is a Windows computer whose window has these workspaces.
func wslTabs(spaces, terminals []any) (*CoreSource, *ccallHC) {
	h := &ccallHC{
		made: 100,
		machines: []any{
			obj("name", "wsl-ubuntu", "target", "wsl.exe -d Ubuntu -e sh -c"),
			obj("name", "wsl-debian-12", "target", "wsl.exe -d Debian-12 -e sh -c"),
			obj("name", "mini", "target", "me@mini"),
		},
		terminals: terminals,
		doc:       obj("version", 1.0, "value", obj("spaces", spaces)),
	}
	n := 0
	return NewCoreSource(h, CoreSourceOptions{
		Home:       `C:\Users\me`,
		Windows:    true,
		AppRunning: func() bool { return false },
		Now:        func() float64 { return 1_000 },
		Hex:        func() string { n++; return string(rune('a' + n)) },
	}), h
}

// ranIn is where the last shell was started: its folder and hc's machine.
func ranIn(t *testing.T, h *ccallHC) (cwd, on string) {
	t.Helper()
	for i := len(h.calls) - 1; i >= 0; i-- {
		c := asList(h.calls[i])
		if c[0] == "run" {
			cwd, _ = c[2].(string)
			on, _ = c[3].(string)
			return cwd, on
		}
	}
	t.Fatal("no shell was started")
	return "", ""
}

// A new tab in a workspace that is in WSL is a shell in that distro,
// whichever way its folder is written: hc says /home/me/app, and so do the
// lists the clients read. Windows started its own PowerShell there instead:
// "cannot start pwsh.exe: (os error 267)" (Discord: -。-).
func TestTabInWslWorkspaceOpensInTheDistro(t *testing.T) {
	spaces := func() []any {
		return []any{
			obj("id", "s1", "folder", "/home/me/app", "name", "app", "tabs", []any{lostTab("a", "wsl-ubuntu/t1")}),
			obj("id", "s2", "folder", `C:\Users\me`, "name", "", "tabs", []any{lostTab("b", "wsl-ubuntu/t2")}),
			obj("id", "s3", "folder", nil, "name", "", "tabs", []any{lostTab("c", "wsl-debian-12/t3")}),
			obj("id", "s4", "folder", `C:\work`, "name", "win", "tabs", []any{lostTab("d", "t4")}),
			obj("id", "s5", "folder", "/home/me/app", "name", "both", "tabs", []any{lostTab("e", "wsl-ubuntu/t5"), lostTab("f", "wsl-debian-12/t6")}),
			obj("id", "s6", "folder", "/srv/app", "name", "far", "tabs", []any{lostTab("g", "mini/t7")}),
			obj("id", "s7", "folder", `\\wsl.localhost\Ubuntu\home\me\app`, "name", "unc", "tabs", []any{lostTab("h", "wsl-ubuntu/t8")}),
		}
	}
	terminals := func() []any {
		return []any{
			obj("address", "wsl-ubuntu/t1", "state", "live", "cwd", "/home/me/app"),
			obj("address", "wsl-ubuntu/t2", "state", "live", "cwd", "/home/me/api"),
			obj("address", "wsl-debian-12/t3", "state", "live", "cwd", "/srv/three"),
			obj("address", "t4", "state", "live", "cwd", `C:\work`),
			obj("address", "wsl-ubuntu/t5", "state", "live", "cwd", "/home/me/app"),
			obj("address", "wsl-debian-12/t6", "state", "live", "cwd", "/srv/six"),
			obj("address", "mini/t7", "state", "live", "cwd", "/srv/app", "labels", obj(SpaceLabel, "s6")),
			obj("address", "wsl-ubuntu/t8", "state", "live", "cwd", "/home/me/app"),
		}
	}
	for _, c := range []struct {
		name, space, asked, cwd, on string
	}{
		{"its own folder", "s1", "", "/home/me/app", "wsl-ubuntu"},
		{"the folder a client read off the list", "s1", "/home/me/app", "/home/me/app", "wsl-ubuntu"},
		{"another folder of the distro", "s1", "/home/me/.alma/worktrees/app/x", "/home/me/.alma/worktrees/app/x", "wsl-ubuntu"},
		{"made in Windows' home, its shell now in WSL", "s2", "", "/home/me/api", "wsl-ubuntu"},
		{"no folder of its own", "s3", "", "/srv/three", "wsl-debian-12"},
		{"two distros: the one with a shell in that folder", "s5", "/srv/six", "/srv/six", "wsl-debian-12"},
		{"two distros: else the first", "s5", "/opt", "/opt", "wsl-ubuntu"},
		{"written as Windows does", "s7", "", "/home/me/app", "wsl-ubuntu"},
		// Not WSL's: as before.
		{"a Windows workspace", "s4", "", `C:\work`, ""},
		{"a Windows folder asked for in a WSL workspace", "s1", `C:\work`, `C:\work`, ""},
		{"another computer", "s6", "", "/srv/app", "mini"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src, h := wslTabs(spaces(), terminals())
			p := obj("workspace_id", "hc:"+c.space)
			if c.asked != "" {
				p.Set("cwd", c.asked)
			}
			made, err := src.Call("tab.create", p, 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if cwd, on := ranIn(t, h); cwd != c.cwd || on != c.on {
				t.Errorf("opened in %q on %q, want %q on %q", cwd, on, c.cwd, c.on)
			}
			if pane, _ := firstPaneID(made); MachineOf(fromCoreID(pane)) != c.on {
				t.Errorf("the new pane is %q", pane)
			}
		})
	}
}

// A WSL workspace whose last tab was closed stays listed, and its next tab
// opens in the distro again: no terminal is left to say which one it was.
func TestEmptiedWslWorkspaceOpensInTheDistro(t *testing.T) {
	src, h := wslTabs(
		[]any{obj("id", "s1", "folder", "/home/me/app", "name", "app", "tabs", []any{lostTab("a", "wsl-debian-12/t1")})},
		[]any{obj("address", "wsl-debian-12/t1", "state", "live", "cwd", "/home/me/app")},
	)
	call := func(method string, p *jsonx.Object) {
		t.Helper()
		if _, err := src.Call(method, p, 5*time.Second); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	call("tab.close", obj("tab_id", "hc:a", "keep_workspace", true))
	left := keptLabels(t, src)["hc:s1"]
	if left == nil || ccGet(left, "machine") != nil || ccGet(left, "label") != "app" {
		t.Fatalf("the emptied workspace: %s", js(left))
	}
	call("tab.create", obj("workspace_id", "hc:s1"))
	if cwd, on := ranIn(t, h); cwd != "/home/me/app" || on != "wsl-debian-12" {
		t.Errorf("opened in %q on %q", cwd, on)
	}
}

// Off Windows a WSL-looking machine name means nothing: a shell opens as it
// did.
func TestWslFolderOnlyOnWindows(t *testing.T) {
	src, h := wslTabs(
		[]any{obj("id", "s1", "folder", "/home/me/app", "name", "app", "tabs", []any{lostTab("a", "wsl-ubuntu/t1")})},
		[]any{obj("address", "wsl-ubuntu/t1", "state", "live", "cwd", "/home/me/app")},
	)
	src.opts.Windows = false
	if _, err := src.Call("tab.create", obj("workspace_id", "hc:s1"), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if cwd, on := ranIn(t, h); cwd != "/home/me/app" || on != "" {
		t.Errorf("opened in %q on %q", cwd, on)
	}
}

// A new workspace, and the repository a worktree is made from, are asked for
// by the folder the lists show: /home/me/app is in the distro whose shell is
// there, else in the first one with a shell, else in one hc knows.
func TestWslFolderOfANewWorkspace(t *testing.T) {
	debian := obj("address", "wsl-debian-12/t1", "state", "live", "cwd", "/srv/six")
	ubuntu := obj("address", "wsl-ubuntu/t2", "state", "live", "cwd", "/home/me/app")
	windows := obj("address", "t3", "state", "live", "cwd", `C:\work`)
	for _, c := range []struct {
		name, asked string
		terminals   []any
		cwd, on     string
	}{
		{"the distro with a shell there", "/home/me/app", []any{windows, debian, ubuntu}, "/home/me/app", "wsl-ubuntu"},
		{"else the first one with a shell", "/opt", []any{windows, debian, ubuntu}, "/opt", "wsl-debian-12"},
		{"else one hc knows", "/opt", []any{windows}, "/opt", "wsl-ubuntu"},
		{"a Windows folder", `C:\work`, []any{debian}, `C:\work`, ""},
		{"no folder", "", []any{debian}, `C:\Users\me`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			src, h := wslTabs([]any{}, c.terminals)
			p := obj("label", "new")
			if c.asked != "" {
				p.Set("cwd", c.asked)
			}
			if _, err := src.Call("workspace.create", p, 5*time.Second); err != nil {
				t.Fatal(err)
			}
			if cwd, on := ranIn(t, h); cwd != c.cwd || on != c.on {
				t.Errorf("opened in %q on %q, want %q on %q", cwd, on, c.cwd, c.on)
			}
		})
	}
	src, _ := wslTabs([]any{}, []any{ubuntu})
	src.opts.Windows = false
	if got := src.WslFolder("/home/me/app"); got != "/home/me/app" {
		t.Errorf("off Windows: %q", got)
	}
}

// wslRepoCore is a Herdr Core whose /repo is this computer's folder at.
type wslRepoCore struct{ at string }

func (wslRepoCore) Call(string, *jsonx.Object, time.Duration) (any, error) { return obj(), nil }
func (wslRepoCore) HasAgent(string) bool                                   { return false }
func (wslRepoCore) MachineExec() MachineExec                               { return nil }
func (c wslRepoCore) WslFolder(cwd string) string {
	if cwd == "/repo" {
		return c.at
	}
	return cwd
}

// The worktree itself is made where that folder is, not by Windows' own git
// in a folder it can't enter.
func TestWorktreeOfAWslWorkspace(t *testing.T) {
	g := newFolderRig(t)
	api := filepath.Join(g.shop, "api")
	r := NewCallRouter(t.TempDir(), func(string, any, time.Duration) (any, error) { return obj(), nil },
		wslRepoCore{api}, func() (bool, bool) { return true, false }, func() *jsonx.Object { return obj() }, func() {})
	res, err := r.withWorktree("workspace.create", obj("cwd", "/repo"), obj(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := strAt(objOf(objOf(res).Val("worktree")), "path"); p == "" {
		t.Errorf("no worktree: %s", js(objOf(res)))
	}
}
