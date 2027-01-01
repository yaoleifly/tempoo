package herdr

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// farBox stands in for another computer: its lines run in a shell here
// with home as its home.
func farBox(t *testing.T, home string) MachineExec {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("another computer's lines are for its sh")
	}
	return func(_, line string, _ int) (MachineResult, error) {
		cmd := exec.Command("/bin/sh", "-c", line)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "SHELL=/bin/sh"}
		out, err := cmd.Output()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return MachineResult{Code: ee.ExitCode(), Stdout: out}, nil
		}
		return MachineResult{Stdout: out}, err
	}
}

// farHome is a home folder with a few folders in it, by its real path (pwd
// answers that one).
func farHome(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"proj/it's here", "proj/web", ".hidden"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "proj", "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return home
}

// machinesHC is a core with a computer called box, and the machine.* calls
// it got.
type machinesHC struct {
	*parentHC
	asked  []string
	refuse map[string]error
}

func (h *machinesHC) Call(method string, params any, timeout time.Duration) (any, error) {
	if strings.HasPrefix(method, "machine.") && method != "machine.list" {
		h.asked = append(h.asked, method+" "+jsonx.MarshalString(params))
		if err := h.refuse[method]; err != nil {
			return nil, err
		}
		if method == "machine.add" {
			return obj("name", "box", "target", paramMap(params)["target"], "host", "box.local", "id", "m1", "version", "0.1.23", "temporary", false), nil
		}
		return obj(), nil
	}
	return h.parentHC.Call(method, params, timeout)
}

func newMachinesSource(t *testing.T, home string) (*machinesHC, *CoreSource) {
	h := &machinesHC{refuse: map[string]error{}, parentHC: &parentHC{ccallHC: &ccallHC{
		doc:       obj("value", obj("spaces", []any{}), "version", 1.0),
		terminals: []any{},
		machines: []any{
			obj("name", "box", "target", "can@box", "host", "box.local", "state", "connected", "version", "0.1.23", "id", "m1"),
			obj("name", "Ubuntu", "target", "wsl.exe -d Ubuntu", "state", "connected"),
		},
	}}}
	n := 0
	src := NewCoreSource(h, CoreSourceOptions{
		Home:        t.TempDir(),
		AppRunning:  func() bool { return true },
		Now:         func() float64 { return 1_000 },
		Hex:         func() string { n++; return "010" + string(rune('0'+n)) },
		MachineExec: farBox(t, home),
	})
	return h, src
}

// spacesOf are the workspaces in the core's layout.
func labelledSpaces(h *machinesHC) []any {
	return asList(ccGet(h.doc.Val("value"), "spaces"))
}

// A workspace opened in a folder of another computer (X: @databottle):
// its shell runs there, in the folder as that computer names it, and the
// next tab opens there too.
func TestWorkspaceOnMachine(t *testing.T) {
	home := farHome(t)
	h, src := newMachinesSource(t, home)
	r := &CallRouter{Core: src}
	res, err := r.CallDirect("workspace.create", obj("label", "proj", "cwd", "~/proj", "focus", false, "extra_dirs", []any{}, MachineParam, "box"), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	run := h.runs[0]
	if run["on"] != "box" || run["cwd"] != home+"/proj" || run["keep"] != true {
		t.Fatalf("terminal.run = %v", run)
	}
	spaces := labelledSpaces(h)
	if len(spaces) != 1 || ccGet(spaces[0], "folder") != home+"/proj" || ccGet(spaces[0], "name") != "proj" {
		t.Fatalf("layout = %s", jsonx.MarshalString(spaces))
	}
	id := ccStr(ccGet(ccGet(res, "workspace"), "workspace_id"))
	if pane := ccStr(ccGet(ccGet(res, "root_pane"), "pane_id")); !isCoreID(id) || !strings.Contains(pane, "box/") {
		t.Fatalf("answer = %s", jsonx.MarshalString(res))
	}
	// Tabs there: its home, a folder under it, one by its path.
	for in, want := range map[string]any{"~": nil, "~/proj/it's here": home + "/proj/it's here", "/srv/x": "/srv/x"} {
		if _, err := r.CallDirect("tab.create", obj("workspace_id", id, "cwd", in), 5*time.Second); err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if run := h.runs[len(h.runs)-1]; run["on"] != "box" || run["cwd"] != want {
			t.Fatalf("a tab in %s ran %v, want cwd %v", in, run, want)
		}
	}
	var e *RPCError
	if _, err := r.CallDirect("tab.create", obj("workspace_id", id, "cwd", "~/nope"), 5*time.Second); !errors.As(err, &e) || e.Code != "no_such_folder" {
		t.Fatalf("a tab in a folder that isn't there: %v", err)
	}

	// No folder: its home.
	if _, err := r.CallDirect("workspace.create", obj("label", "", MachineParam, "box"), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if run := h.runs[len(h.runs)-1]; run["cwd"] != home {
		t.Fatalf("no folder ran %v", run)
	}
}

// Nothing is left in the list when the workspace can't be opened there.
func TestWorkspaceOnMachineFails(t *testing.T) {
	home := farHome(t)
	h, src := newMachinesSource(t, home)
	r := &CallRouter{Core: src}
	code := func(p *jsonx.Object) string {
		t.Helper()
		_, err := r.CallDirect("workspace.create", p, 5*time.Second)
		var e *RPCError
		if !errors.As(err, &e) {
			t.Fatalf("%s: %v", jsonx.MarshalString(p), err)
		}
		if n := len(labelledSpaces(h)); n != 0 {
			t.Fatalf("%s left %d workspaces", jsonx.MarshalString(p), n)
		}
		return e.Code
	}
	for _, dir := range []string{"~/nope", "/nope/there", "proj", "~/proj/file"} {
		if c := code(obj("cwd", dir, MachineParam, "box")); c != "no_such_folder" {
			t.Fatalf("%s: %s", dir, c)
		}
	}
	h.step = obj("failRun", []any{"box"})
	if c := code(obj("cwd", "~", MachineParam, "box")); c != "spawn_failed" {
		t.Fatal(c)
	}
	h.step = nil
	if c := code(obj("cwd", "~", "worktree", true, MachineParam, "box")); c != "invalid_params" {
		t.Fatal(c)
	}
	if c := code(obj("cwd", "~", "extra_dirs", []any{"/x"}, MachineParam, "box")); c != "invalid_params" {
		t.Fatal(c)
	}
	r.Core = nil
	if c := code(obj("cwd", "~", MachineParam, "box")); c != "herdr_unavailable" {
		t.Fatal(c)
	}
}

// machineService is the routes with the core h.
func machineService(t *testing.T, home string) (*machinesHC, *Runtime, *router.Registry) {
	h, src := newMachinesSource(t, home)
	dir := t.TempDir()
	rt, _ := routeRuntime(t, dir, t.TempDir(), jobj(t, `{"workspaces":[],"tabs":[],"panes":[]}`), func(int) {})
	rt.CoreSource, rt.Router.Core = src, src
	reg := router.New("")
	(&Service{DataDir: dir, Hub: newHub().hub, Runtime: rt}).Register(reg)
	return h, rt, reg
}

func TestMachineRoutes(t *testing.T) {
	h, rt, reg := machineService(t, farHome(t))
	last := func() string { return h.asked[len(h.asked)-1] }

	// This computer's own WSL distros are not computers of the list.
	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/machines", "", 200),
		`{"available":true,"machines":[{"name":"box","target":"can@box","host":"box.local","state":"connected","version":"0.1.23"}]}`)

	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/machines", `{"target":" ssh can@box:2222 "}`, 200),
		`{"machine":{"name":"box","target":"can@box:2222","host":"box.local","version":"0.1.23"}}`)
	if last() != `machine.add {"target":"can@box:2222"}` {
		t.Fatal(last())
	}
	routetest.Obj(t, reg, "POST", "/api/herdr/machines", `{"target":"box","name":" My box "}`, 200)
	if last() != `machine.add {"target":"box","name":"my-box"}` {
		t.Fatal(last())
	}
	// An option of ssh's is no host, nor is a line of words.
	asked := len(h.asked)
	for _, b := range []string{`{}`, `{"target":"-oProxyCommand=x"}`, `{"target":"ssh -p 22 box"}`, `{"target":"box ls"}`, `{"target":"box","name":"-"}`, `{"target":"-oProxyCommand=x","install":true}`} {
		routetest.Obj(t, reg, "POST", "/api/herdr/machines", b, 400)
	}
	if len(h.asked) != asked {
		t.Fatalf("asked %v", h.asked[asked:])
	}
	// Herdr Core's own words come back, with what it says to do.
	h.refuse["machine.add"] = &RPCError{Code: "hc_missing", Message: "hc is not installed on box", Hint: "add --install"}
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/machines", `{"target":"box"}`, 422),
		`{"error":{"code":"hc_missing","message":"hc is not installed on box","hint":"add --install"}}`)

	routetest.Obj(t, reg, "POST", "/api/herdr/machines/rename", `{"name":"box","to":" Den "}`, 200)
	if last() != `machine.rename {"machine":"box","new_name":"den"}` {
		t.Fatal(last())
	}
	routetest.Obj(t, reg, "POST", "/api/herdr/machines/rename", `{"name":"box","to":" "}`, 400)
	routetest.Obj(t, reg, "POST", "/api/herdr/machines/rename", `{"name":"box","to":"办公室"}`, 400)
	routetest.Obj(t, reg, "POST", "/api/herdr/machines/remove", `{"name":"box"}`, 200)
	if last() != `machine.rm {"machine":"box"}` {
		t.Fatal(last())
	}
	routetest.Obj(t, reg, "POST", "/api/herdr/machines/remove", `{}`, 400)

	// Without Herdr Core none can be added.
	rt.CoreSource, rt.Router.Core = nil, nil
	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/machines", "", 200), `{"available":false,"machines":[]}`)
	routetest.Obj(t, reg, "POST", "/api/herdr/machines", `{"target":"box"}`, 503)
	routetest.Obj(t, reg, "GET", "/api/herdr/machine/dirs?machine=box", "", 503)
}

// Herdr Core is copied to the computer by its command: what it printed is
// the computer added, or why not.
func TestMachineInstall(t *testing.T) {
	h, rt, reg := machineService(t, farHome(t))
	run := runMachineCLI
	defer func() { runMachineCLI = run }()
	var args, env []string
	var stdout, stderr string
	var fail error
	runMachineCLI = func(_ context.Context, bin string, a, e []string) ([]byte, []byte, error) {
		args, env = append([]string{bin}, a...), e
		return []byte(stdout), []byte(stderr), fail
	}
	rt.coreCLI = func() (string, []string) { return "/bin/herdr-core", []string{"HC_SOCKET=/tmp/x.sock"} }
	stdout = "box now has hc 0.1.23\n" + `{"name":"box","target":"box","state":"connected","version":"0.1.23"}` + "\n"
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/machines", `{"target":"box","name":"den","install":true}`, 200),
		`{"machine":{"name":"box","target":"box","state":"connected","version":"0.1.23"}}`)
	if !slices.Equal(args, []string{"/bin/herdr-core", "machine", "add", "--json", "--install", "--name", "den", "box"}) || !slices.Contains(env, "HC_SOCKET=/tmp/x.sock") {
		t.Fatalf("ran %v with %v", args, env)
	}
	if len(h.asked) != 0 {
		t.Fatalf("asked %v too", h.asked)
	}
	stdout, fail = "", errors.New("exit status 1")
	stderr = "copying\n" + `{"error":{"hint":"try keys","kind":"unreachable","message":"cannot reach box"}}` + "\n"
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/machines", `{"target":"box","install":true}`, 422),
		`{"error":{"code":"unreachable","message":"cannot reach box","hint":"try keys"}}`)
	stderr = "one\nno space left on device\n"
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/machines", `{"target":"box","install":true}`, 422),
		`{"error":{"code":"install_failed","message":"no space left on device"}}`)
	rt.coreCLI = func() (string, []string) { return "", nil }
	routetest.Obj(t, reg, "POST", "/api/herdr/machines", `{"target":"box","install":true}`, 503)
}

// Another computer's folders are listed and made the way this one's are.
func TestMachineDirs(t *testing.T) {
	home := farHome(t)
	_, _, reg := machineService(t, home)
	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/machine/dirs?machine=box&path=", "", 200),
		`{"path":"`+home+`","parent":"`+filepath.Dir(home)+`","home":"`+home+`","dirs":["proj"]}`)
	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/machine/dirs?machine=box&path=~/proj", "", 200),
		`{"path":"`+home+`/proj","parent":"`+home+`","home":"`+home+`","dirs":["it's here","web"]}`)
	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/machine/dirs?machine=box&path=~/proj/web", "", 200),
		`{"path":"`+home+`/proj/web","parent":"`+home+`/proj","home":"`+home+`","dirs":[]}`)
	routetest.Obj(t, reg, "GET", "/api/herdr/machine/dirs?machine=box&path=~/nope", "", 404)
	routetest.Obj(t, reg, "GET", "/api/herdr/machine/dirs?machine=box&path=proj", "", 400)
	routetest.Obj(t, reg, "GET", "/api/herdr/machine/dirs?path=~", "", 400)
	if top := routetest.Obj(t, reg, "GET", "/api/herdr/machine/dirs?machine=box&path=/", "", 200); top.Val("path") != "/" || top.Val("parent") != nil {
		t.Fatal(js(top))
	}

	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/machine/dirs", `{"machine":"box","path":"~/proj","name":" new one "}`, 200),
		`{"path":"`+home+`/proj/new one"}`)
	if st, err := os.Stat(filepath.Join(home, "proj", "new one")); err != nil || !st.IsDir() {
		t.Fatal(err)
	}
	routetest.Obj(t, reg, "POST", "/api/herdr/machine/dirs", `{"machine":"box","path":"~/proj","name":"new one"}`, 409)
	routetest.Obj(t, reg, "POST", "/api/herdr/machine/dirs", `{"machine":"box","path":"~/nope","name":"x"}`, 404)
	routetest.Obj(t, reg, "POST", "/api/herdr/machine/dirs", `{"machine":"box","path":"~","name":"a/b"}`, 400)
}

// "~/app" typed for a workspace on another computer is that computer's.
func TestFolderElsewhere(t *testing.T) {
	r := &Runtime{Router: &CallRouter{}}
	if !r.folderElsewhere("workspace.create", obj("cwd", "~/app", MachineParam, "box")) {
		t.Fatal("a folder on box was read here")
	}
	if r.folderElsewhere("workspace.create", obj("cwd", "~/app")) || r.folderElsewhere("tab.create", obj("cwd", "~/app")) || r.folderElsewhere("tab.create", nil) {
		t.Fatal("a folder here was left alone")
	}
}

// TestAgentsOnMachine: a tab on another computer is offered the agents that
// computer's own login shell finds: one lying off that shell's PATH can't be
// started there. A shell that can't say leaves the usual folders.
func TestAgentsOnMachine(t *testing.T) {
	home := farHome(t)
	put := func(p, body string, mode os.FileMode) {
		t.Helper()
		p = filepath.Join(home, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	put(".local/bin/pi", "#!/bin/sh\n", 0o755)
	put("tools/codex", "#!/bin/sh\n", 0o755)
	put(".profile", "PATH=\"$PATH:$HOME/tools\"\n", 0o644)
	calls := 0
	box := farBox(t, home)
	exec := func(machine, line string, secs int) (MachineResult, error) {
		calls++
		if machine != "box" {
			return MachineResult{}, errors.New("no such machine")
		}
		return box(machine, line, secs)
	}
	ia := NewInstalledAgents(InstalledAgentsOptions{Home: t.TempDir()})
	for range 2 {
		got := ia.OnMachine(exec, "box")
		if slices.Contains(got, "pi") || !slices.Contains(got, "codex") || slices.Contains(got, "devin") {
			t.Fatalf("on box: %v", got)
		}
	}
	if calls != 1 {
		t.Errorf("looked %d times within a minute", calls)
	}
	put("tools/odd", "#!/bin/sh\necho no such syntax\nexit 127\n", 0o755)
	odd := func(machine, line string, secs int) (MachineResult, error) {
		return box(machine, "SHELL="+home+"/tools/odd\n"+line, secs)
	}
	if got := ia.OnMachine(odd, "odd"); !slices.Contains(got, "pi") || slices.Contains(got, "codex") {
		t.Errorf("behind a shell that can't say: %v", got)
	}
	if got := ia.OnMachine(exec, "gone"); got != nil {
		t.Errorf("a machine that doesn't answer: %v", got)
	}
	if got := ia.OnMachine(nil, "box"); got != nil {
		t.Errorf("no Core: %v", got)
	}
	snap := obj("workspaces", []any{obj("workspace_id", "w1"), obj("workspace_id", "w2", "machine", "box")})
	if m := machineOfWorkspace(snap, "w2"); m != "box" {
		t.Errorf("w2 is on %q", m)
	}
	if m := machineOfWorkspace(snap, "w1"); m != "" {
		t.Errorf("w1 is on %q", m)
	}
}

// A name as people type one becomes one Herdr Core takes.
func TestMachineName(t *testing.T) {
	for in, want := range map[string]string{"": "", "  ": "", "Office Mac": "office-mac", "vps_2.eu": "vps_2.eu", "-x-": "x", "Büro": "bro",
		"studio mac (upstairs, behind the plants)": "studio-mac-upstairs-behind-the-p"} {
		if got, ok := machineName(in); got != want || !ok {
			t.Errorf("machineName(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	if got, ok := machineName("办公室"); ok {
		t.Errorf("a name with no letter kept: %q", got)
	}
}

// The other computers whose logins are read: a distro goes by its own name,
// and one that isn't connected is told as such.
func TestComputers(t *testing.T) {
	h, src := newMachinesSource(t, farHome(t))
	h.machines = append(h.machines.([]any), obj("name", "wsl-debian", "target", "wsl.exe -d Debian -e sh -c", "state", "connected"), obj("name", "den", "target", "me@den", "state", "offline"))
	dir := t.TempDir()
	rt, _ := routeRuntime(t, dir, t.TempDir(), jobj(t, `{"workspaces":[],"tabs":[],"panes":[]}`), func(int) {})
	rt.CoreSource, rt.Router.Core = src, src
	s := &Service{DataDir: dir, Hub: newHub().hub, Runtime: rt}
	got, ok := s.Computers()
	want := []Computer{{"box", "box", true}, {"Ubuntu", "Ubuntu", true}, {"wsl-debian", "Debian", true}, {"den", "den", false}}
	if !ok || !slices.Equal(got, want) {
		t.Errorf("%v %v, want %v", ok, got, want)
	}
	out, err := s.ExecOn("box", "echo there", 5)
	if err != nil || string(out) != "there\n" {
		t.Errorf("%q %v", out, err)
	}
	if _, err := (&Service{}).ExecOn("box", "echo there", 5); err == nil {
		t.Error("ran without a core")
	}
}
