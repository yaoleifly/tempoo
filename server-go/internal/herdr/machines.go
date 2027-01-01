package herdr

// The computers Herdr Core reaches over ssh (`hc machine add can@10.0.0.7`):
// listed, added, renamed and forgotten from Alma, and a workspace opened in
// a folder of one. Adding needs only that ssh logs in there without a
// question (X: @databottle); where it doesn't yet, a password puts this
// computer's key there first (machine_signin.go).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os/exec"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/yetone/alma/server-go/internal/fsbrowse"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/sshlogin"
)

const (
	// MachineParam is workspace.create's machine: the folder is there.
	MachineParam = "machine"
	// machineAddTimeout: ssh gives up on a host that doesn't answer well
	// before this.
	machineAddTimeout = 90 * time.Second
	// machineInstallTimeout: Herdr Core is some 20 MB to copy there.
	machineInstallTimeout = 10 * time.Minute
)

func (s *Service) registerMachineRoutes(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/herdr/machine/list", Group, false, s.machineList) // machine_files.go
	r.Handle(http.MethodGet, "/api/herdr/machine/read", Group, false, s.machineRead)
	r.Handle(http.MethodGet, "/api/herdr/machine/dirs", Group, false, s.machineDirs)
	r.Handle(http.MethodPost, "/api/herdr/machine/dirs", Group, true, s.machineMakeDir)
	r.Handle(http.MethodGet, "/api/herdr/machines", Group, false, s.machinesList)
	r.Handle(http.MethodPost, "/api/herdr/machines", Group, true, s.machinesAdd)
	r.Handle(http.MethodPost, "/api/herdr/machines/rename", Group, true, s.machinesRename)
	r.Handle(http.MethodPost, "/api/herdr/machines/remove", Group, true, s.machinesRemove)
}

// farFolderScript prints the folder dir names on another machine, absolute:
// "" and "~" are home there, "~/x" is under it. Exit 3 when it can't be
// entered. false for a path that says no folder there (a relative one).
func farFolderScript(dir string) (string, bool) {
	at := ""
	switch {
	case dir == "" || dir == "~":
		at = `"$HOME"`
	case strings.HasPrefix(dir, "~/"):
		at = `"$HOME"/` + machineShq(dir[2:])
	case strings.HasPrefix(dir, "/"):
		at = machineShq(dir)
	default:
		return "", false
	}
	return "cd -- " + at + " 2>/dev/null || exit 3\npwd\n", true
}

// farFolder is dir on machine as an absolute path there. Herdr Core starts a
// shell in the folder as it is given, so "~/app" was a folder named "~".
func (s *CoreSource) farFolder(machine, dir string) (string, error) {
	none := &RPCError{Code: "no_such_folder", Message: "no folder " + dir + " on " + machine}
	line, ok := farFolderScript(dir)
	if !ok {
		return "", none
	}
	res, err := s.exec(machine, line, 20)
	if err != nil {
		return "", err
	}
	out := strings.TrimSuffix(string(res.Stdout), "\n")
	if res.Code != 0 || !strings.HasPrefix(out, "/") {
		return "", none
	}
	return out, nil
}

// createOn is workspace.create with a machine: a workspace in a folder of
// another of hc's machines, and its first shell there. The folder is looked
// up first, and a workspace whose shell never opened is taken out again: no
// terminal would say where it is.
func (s *CoreSource) createOn(machine string, p *jsonx.Object) (any, error) {
	asked, _ := strAt(p, "cwd")
	folder, err := s.farFolder(machine, jsonx.TrimJS(asked))
	if err != nil {
		return nil, err
	}
	id := "sp" + s.newHex()
	label, _ := strAt(p, "label")
	if _, err := s.editLayout(func(spaces []any) ([]any, any) {
		return append(spaces, obj("id", id, "folder", folder, "name", label, "tabs", []any{})), nil
	}); err != nil {
		return nil, err
	}
	address, err := s.openShellOn(id, folder, machine)
	if err != nil {
		_, _ = s.editLayout(func(spaces []any) ([]any, any) {
			kept := make([]any, 0, len(spaces))
			for _, v := range spaces {
				if val(objOf(v), "id") != id {
					kept = append(kept, v)
				}
			}
			return kept, nil
		})
		return nil, err
	}
	return obj("workspace", obj("workspace_id", coreID(id)), "root_pane", obj("pane_id", coreID(address))), nil
}

// machineObject is one of machine.list's machines as Alma's clients read it.
func machineObject(m *jsonx.Object) *jsonx.Object {
	out := obj()
	for _, k := range []string{"name", "target", "host", "state", "version"} {
		if v, ok := strAt(m, k); ok {
			out.Set(k, v)
		}
	}
	return out
}

// machinesList is GET /api/herdr/machines: the computers added, this
// computer's own WSL distros left out. available: one can be added here.
func (s *Service) machinesList(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	list := []any{}
	res, err := s.machineCall("machine.list", obj(), 5*time.Second)
	if err != nil {
		httpx.JSON(w, r, http.StatusOK, obj("available", false, "machines", list))
		return nil
	}
	l, _ := val(objOf(res), "machines").([]any)
	for _, v := range l {
		if m := objOf(v); m != nil && !strings.HasPrefix(targetOf(m), "wsl.exe -d ") {
			list = append(list, machineObject(m))
		}
	}
	httpx.JSON(w, r, http.StatusOK, obj("available", true, "machines", list))
	return nil
}

// Computer is another one of hc's machines.
type Computer struct {
	Name  string
	Label string // a WSL distro's own name, else Name
	Up    bool   // connected now
}

// Computers are the other computers added, this one's WSL distros too;
// ok=false when Herdr Core doesn't say.
func (s *Service) Computers() (out []Computer, ok bool) {
	res, err := s.machineCall("machine.list", obj(), 5*time.Second)
	if err != nil {
		return nil, false
	}
	l, _ := val(objOf(res), "machines").([]any)
	for _, v := range l {
		m := objOf(v)
		name, _ := strAt(m, "name")
		if name == "" {
			continue
		}
		c := Computer{Name: name, Label: name, Up: val(m, "state") == "connected"}
		if d := wslDistroOf(m); d != "" {
			c.Label = d
		}
		out = append(out, c)
	}
	return out, true
}

// ExecOn runs a shell line on one of the Computers and gives what it printed.
func (s *Service) ExecOn(machine, line string, timeoutS int) ([]byte, error) {
	if s.Runtime == nil || s.Runtime.CoreSource == nil {
		return nil, unavailable("Herdr Core is not running")
	}
	res, err := s.Runtime.CoreSource.MachineExec()(machine, line, timeoutS)
	return res.Stdout, err
}

// sshTarget is a host as the person typed it, "ssh " before it dropped;
// "" for what can be none: ssh would read a leading "-" as an option.
func sshTarget(in string) string {
	t := strings.TrimSpace(in)
	if rest, ok := strings.CutPrefix(t, "ssh "); ok {
		t = strings.TrimSpace(rest)
	}
	if strings.HasPrefix(t, "-") || strings.ContainsFunc(t, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }) {
		return ""
	}
	return t
}

// machineName is a computer's name as Herdr Core takes one (1-32 of a-z 0-9
// - _ . from a letter or digit on): "Office Mac" is office-mac. "" stays "",
// Herdr Core's own pick; false for a name none of which is left.
func machineName(typed string) (string, bool) {
	typed = strings.TrimSpace(typed)
	var b strings.Builder
	for _, c := range strings.ToLower(typed) {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_', c == '.', c == '-':
			b.WriteRune(c)
		case unicode.IsSpace(c):
			b.WriteByte('-')
		}
	}
	name := strings.TrimLeft(b.String(), "-_.")
	name = strings.TrimRight(name[:min(len(name), 32)], "-_.")
	return name, typed == "" || name != ""
}

func badMachineName(w http.ResponseWriter, r *http.Request) {
	rpcError(w, r, http.StatusBadRequest, "bad_name", "a computer's name is letters, digits, - _ and .")
}

// machinesAdd is POST /api/herdr/machines {target, name?, install?,
// password?, hostKey?}: adds the computer ssh reaches as target. hc_missing
// and incompatible say that Herdr Core isn't there, or is too old; install
// copies this one there. What password and hostKey are for is in
// machine_signin.go.
func (s *Service) machinesAdd(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	typed, _ := b.Val("target").(string)
	target := sshTarget(typed)
	if target == "" {
		rpcError(w, r, http.StatusBadRequest, "invalid_params", "not an ssh host")
		return nil
	}
	asked, _ := b.Val("name").(string)
	name, ok := machineName(asked)
	if !ok {
		badMachineName(w, r)
		return nil
	}
	password, _ := b.Val("password").(string)
	hostKey, _ := b.Val("hostKey").(string)
	res, err := s.addMachine(r.Context(), target, name, b.Val("install") == true, password, hostKey)
	if err != nil {
		machineFailed(w, r, err)
		return nil
	}
	m := objOf(res)
	if m == nil {
		m = obj()
	}
	s.Runtime.Hub.Kick() // what runs there shows
	httpx.JSON(w, r, http.StatusOK, obj("machine", machineObject(m)))
	return nil
}

// machinesRename is POST /api/herdr/machines/rename {name, to}.
func (s *Service) machinesRename(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	return s.machineEdit(w, r, body, over, "machine.rename", "to", "new_name")
}

// machinesRemove is POST /api/herdr/machines/remove {name}: forgotten here;
// what runs there goes on.
func (s *Service) machinesRemove(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	return s.machineEdit(w, r, body, over, "machine.rm", "", "")
}

func (s *Service) machineEdit(w http.ResponseWriter, r *http.Request, body []byte, over bool, method, field, param string) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	name, _ := b.Val("name").(string)
	p := obj("machine", name)
	if field != "" {
		typed, _ := b.Val(field).(string)
		to, ok := machineName(typed)
		if !ok {
			badMachineName(w, r)
			return nil
		}
		if to == "" {
			name = ""
		}
		p.Set(param, to)
	}
	if name == "" {
		rpcError(w, r, http.StatusBadRequest, "invalid_params", "a computer's name is required")
		return nil
	}
	if _, err := s.machineCall(method, p, 15*time.Second); err != nil {
		machineFailed(w, r, err)
		return nil
	}
	s.Runtime.Hub.Kick()
	httpx.JSON(w, r, http.StatusOK, okResult())
	return nil
}

// machineCall is one of Herdr Core's machine.* calls.
func (s *Service) machineCall(method string, p *jsonx.Object, timeout time.Duration) (any, error) {
	if s.Runtime == nil || s.Runtime.CoreSource == nil {
		return nil, unavailable("Herdr Core is not running")
	}
	return s.Runtime.CoreSource.client.Call(method, p, timeout)
}

// machineFailed answers a machine.* call's error as it was given, with
// Herdr Core's hint.
func machineFailed(w http.ResponseWriter, r *http.Request, err error) {
	var e *RPCError
	var signIn *sshlogin.Error
	if errors.As(err, &signIn) {
		e = &RPCError{Code: signIn.Code, Message: signIn.Message}
	} else if !errors.As(err, &e) {
		e = unavailable(err.Error())
	}
	status := http.StatusUnprocessableEntity
	if e.Code == "herdr_unavailable" {
		status = http.StatusServiceUnavailable
	}
	o := obj("code", e.Code, "message", e.Message)
	if e.Hint != "" {
		o.Set("hint", e.Hint)
	}
	if signIn != nil && signIn.Key != nil {
		o.Set("host", signIn.Key.Host)
		o.Set("fingerprint", signIn.Key.Fingerprint)
	}
	httpx.JSON(w, r, status, obj("error", o))
}

// runMachineCLI runs herdr-core with args; a test stands in for it.
var runMachineCLI = func(ctx context.Context, bin string, args, env []string) (stdout, stderr []byte, err error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	cmd.WaitDelay = time.Second
	procAttr(cmd, true)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err = cmd.Run()
	return out.Bytes(), errs.Bytes(), err
}

// installMachine adds target with Herdr Core copied there first, which only
// its command does (`machine add --install`). It is run against the core
// Alma talks to.
func (s *Service) installMachine(ctx context.Context, target, name string) (any, error) {
	rt := s.Runtime
	if rt == nil || rt.CoreSource == nil || rt.coreCLI == nil {
		return nil, unavailable("Herdr Core is not running")
	}
	bin, env := rt.coreCLI()
	if bin == "" {
		return nil, unavailable("Herdr Core is not installed")
	}
	args := []string{"machine", "add", "--json", "--install"}
	if name != "" {
		args = append(args, "--name", name)
	}
	ctx, cancel := context.WithTimeout(ctx, machineInstallTimeout)
	defer cancel()
	stdout, stderr, err := runMachineCLI(ctx, bin, append(args, target), env)
	if err != nil {
		if e := cliError(stderr); e != nil {
			return nil, e
		}
		return nil, &RPCError{Code: "install_failed", Message: lastErrLine(stderr, err.Error())}
	}
	for _, line := range jsonLines(stdout) {
		if o := objOf(line); o != nil && o.Has("name") {
			return o, nil
		}
	}
	return obj("name", name, "target", target), nil
}

// jsonLines are out's lines that are JSON, the last first: the command says
// what it does in plain words between them.
func jsonLines(out []byte) []any {
	var l []any
	lines := bytes.Split(out, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		if line := bytes.TrimSpace(lines[i]); len(line) > 0 && line[0] == '{' {
			if v, err := jsonx.Parse(line); err == nil {
				l = append(l, v)
			}
		}
	}
	return l
}

// cliError is the error herdr-core's --json printed; nil for none.
func cliError(stderr []byte) *RPCError {
	for _, line := range bytes.Split(stderr, []byte("\n")) {
		var v struct {
			Error *struct{ Kind, Message, Hint string } `json:"error"`
		}
		if json.Unmarshal(line, &v) == nil && v.Error != nil && v.Error.Message != "" {
			return &RPCError{Code: v.Error.Kind, Message: v.Error.Message, Hint: v.Error.Hint}
		}
	}
	return nil
}

func lastErrLine(out []byte, or string) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return l
	}
	return or
}

// machineDirsScript prints home and the folder's own path there, then its
// subfolders (hidden ones left out, as here), each ended with a NUL.
func machineDirsScript(dir string) (string, bool) {
	line, ok := farFolderScript(dir)
	if !ok {
		return "", false
	}
	line = strings.TrimSuffix(line, "pwd\n")
	return line + `printf '%s\0%s\0' "$HOME" "$(pwd)"` + "\n" +
		`for f in *; do [ -d "$f" ] && printf '%s\0' "$f"; done | head -c 1048576` + "\n", true
}

// machineDirs is GET /api/herdr/machine/dirs?machine=&path=: GET
// /api/herdr/dirs of another computer.
func (s *Service) machineDirs(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q := r.URL.Query()
	l, derr := s.farDirs(q.Get("machine"), q.Get("path"))
	if derr != nil {
		derr.write(w, r)
		return nil
	}
	httpx.JSON(w, r, http.StatusOK, l.object())
	return nil
}

// farExec runs a line on machine for the folder routes.
func (s *Service) farExec(machine, line string) (MachineResult, *dirsErr) {
	if machine == "" {
		return MachineResult{}, &dirsErr{status: http.StatusBadRequest, msg: "machine is required"}
	}
	exec := s.Runtime.Router.machineExec()
	if exec == nil {
		return MachineResult{}, &dirsErr{status: http.StatusServiceUnavailable, msg: "Herdr Core is not running"}
	}
	res, err := exec(machine, line, 20)
	if err != nil {
		return MachineResult{}, &dirsErr{status: http.StatusBadGateway, msg: err.Error()}
	}
	return res, nil
}

func (s *Service) farDirs(machine, dir string) (*folderListing, *dirsErr) {
	dir = jsonx.TrimJS(dir)
	line, ok := machineDirsScript(dir)
	if !ok {
		return nil, &dirsErr{status: http.StatusBadRequest, msg: "absolute path required"}
	}
	res, derr := s.farExec(machine, line)
	if derr != nil {
		return nil, derr
	}
	recs := strings.Split(string(res.Stdout), "\x00")
	if res.Code == 3 || len(recs) < 3 || !strings.HasPrefix(recs[1], "/") {
		return nil, &dirsErr{status: http.StatusNotFound, msg: "ENOENT: no such file or directory, scandir '" + dir + "'", code: "ENOENT"}
	}
	// The last one is cut off when there are too many, or empty.
	l := &folderListing{home: recs[0], path: recs[1], dirs: append([]string{}, recs[2:len(recs)-1]...)}
	if !fsbrowse.SortNames(l.dirs) {
		fsbrowse.SortNamesLoose(l.dirs)
	}
	if up := path.Dir(l.path); up != l.path {
		l.parent = up
	}
	return l, nil
}

// machineMakeDir is POST /api/herdr/machine/dirs {machine, path, name}.
func (s *Service) machineMakeDir(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	machine, _ := b.Val("machine").(string)
	dir, _ := b.Val("path").(string)
	name, _ := b.Val("name").(string)
	name = jsonx.TrimJS(name)
	line, ok := farFolderScript(jsonx.TrimJS(dir))
	if !ok || name == "" || name == "." || name == ".." || badFolderName.MatchString(name) {
		(&dirsErr{status: http.StatusBadRequest, msg: "not a folder name"}).write(w, r)
		return nil
	}
	n := machineShq(name)
	line = strings.TrimSuffix(line, "pwd\n") + "[ -e " + n + " ] && exit 4\nmkdir -- " + n + " 2>/dev/null || exit 5\npwd\n"
	res, derr := s.farExec(machine, line)
	at := strings.TrimSuffix(string(res.Stdout), "\n")
	switch {
	case derr != nil:
	case res.Code == 3:
		derr = &dirsErr{status: http.StatusNotFound, msg: "ENOENT: no such file or directory, mkdir '" + name + "'", code: "ENOENT"}
	case res.Code == 4:
		derr = &dirsErr{status: http.StatusConflict, msg: "EEXIST: file already exists, mkdir '" + name + "'", code: "EEXIST"}
	case res.Code != 0 || !strings.HasPrefix(at, "/"):
		derr = &dirsErr{status: http.StatusForbidden, msg: "EACCES: permission denied, mkdir '" + name + "'", code: "EACCES"}
	}
	if derr != nil {
		derr.write(w, r)
		return nil
	}
	httpx.JSON(w, r, http.StatusOK, obj("path", path.Join(at, name)))
	return nil
}
