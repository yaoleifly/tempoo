package herdr

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// OpenCode's models (X: @elespitter). OpenCode 2's window is a client of a
// service that holds the sessions, and takes no --model: the model and its
// variant (the thinking level) belong to the session. So a new chat starts
// on a session made with them, and a running one is switched by telling the
// service; its window follows by itself. OpenCode 1's window takes --model
// and can't be switched from outside.

// opencodeSessionAPI is OpenCode 2's HTTP path of its sessions.
const opencodeSessionAPI = "/api/session"

var (
	reOpencodeVersion = regexp.MustCompile(`(\d+)\.\d+`)
	reOpencodeModelID = regexp.MustCompile(`^[^\s/]+/\S+$`)
	reOpencodeSession = regexp.MustCompile(`^ses_[A-Za-z0-9]+$`)
)

// opencodeOne says `opencode --version` is OpenCode 1's.
func opencodeOne(version string) bool {
	m := reOpencodeVersion.FindStringSubmatch(version)
	return m != nil && (m[1] == "0" || m[1] == "1")
}

// opencodeList is what OpenCode's list is parsed from, for a folder:
// OpenCode 2's /api/model, which has each model's variants, else the lines
// of `opencode models`.
func opencodeList(run func(args ...string) (string, error), dir string) (string, error) {
	version, err := run("--version")
	if err != nil {
		return "", err
	}
	if opencodeOne(version) {
		return run("models")
	}
	return opencodeLoaded(func() (string, bool, error) {
		out, err := run("api", "GET", "/api/model?"+url.QueryEscape("location[directory]")+"="+url.QueryEscape(dir))
		if err != nil {
			return "", false, err // what it printed is the error's
		}
		return out, len(OpencodeListedModels(out)) > 0, nil
	})
}

// opencodePause waits between two asks; tests don't.
var opencodePause = time.Sleep

// opencodeLoaded asks OpenCode until it has something to say, for some three
// seconds: it answers for a folder it has only just been told of before it
// has loaded that folder's models, with none.
func opencodeLoaded(ask func() (out string, some bool, err error)) (string, error) {
	for wait := 100 * time.Millisecond; ; wait *= 2 {
		out, some, err := ask()
		if some || err != nil || wait > 1600*time.Millisecond {
			return out, err
		}
		opencodePause(wait)
	}
}

// OpencodeListedModels is the models of opencodeList's answer. OpenCode 2's
// say which variants they have, none included; OpenCode 1's don't. The
// service's answer carries API keys in each model's settings: only the names
// are taken.
func OpencodeListedModels(text string) []AgentModel {
	models := []AgentModel{}
	seen := map[string]bool{}
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "{") {
		for _, line := range strings.Split(text, "\n") {
			id := strings.TrimSpace(line)
			if !reOpencodeModelID.MatchString(id) || seen[id] {
				continue
			}
			seen[id] = true
			group, name, _ := strings.Cut(id, "/")
			models = append(models, AgentModel{ID: id, Label: name, Group: group})
		}
		return models
	}
	var answer struct {
		Data []struct {
			ID         string `json:"id"`
			ProviderID string `json:"providerID"`
			Name       string `json:"name"`
			Enabled    *bool  `json:"enabled"`
			Variants   []struct {
				ID string `json:"id"`
			} `json:"variants"`
		} `json:"data"`
	}
	if json.Unmarshal([]byte(text), &answer) != nil {
		return models
	}
	for _, m := range answer.Data {
		id := m.ProviderID + "/" + m.ID
		if m.ProviderID == "" || m.ID == "" || (m.Enabled != nil && !*m.Enabled) || seen[id] {
			continue
		}
		seen[id] = true
		label := strings.TrimSpace(m.Name)
		if label == "" {
			label = m.ID
		}
		levels := []string{}
		for _, v := range m.Variants {
			if v.ID != "" && v.ID != "default" && !slices.Contains(levels, v.ID) {
				levels = append(levels, v.ID)
			}
		}
		models = append(models, AgentModel{ID: id, Label: label, Group: m.ProviderID, Efforts: OrderEfforts(levels), HasEfforts: true})
	}
	return models
}

// opencodeSwitches says the list is OpenCode 2's, whose sessions can be
// switched.
func opencodeSwitches(models []AgentModel) bool {
	return len(models) > 0 && models[0].HasEfforts
}

// opencodeModelsDir is the folder OpenCode's models are listed for: the one
// at or above cwd, up to its repository's root, with OpenCode settings of
// its own, else home. The list is long and mostly the same everywhere, so
// one is kept for all the folders that add nothing.
func opencodeModelsDir(cwd, home string) string {
	if !filepath.IsAbs(cwd) {
		return home
	}
	has := func(p string) bool { _, err := os.Stat(p); return err == nil }
	for d := filepath.Clean(cwd); d != home; {
		for _, name := range []string{"opencode.json", "opencode.jsonc", ".opencode"} {
			if has(filepath.Join(d, name)) {
				return d
			}
		}
		up := filepath.Dir(d)
		if up == d || has(filepath.Join(d, ".git")) {
			break
		}
		d = up
	}
	return home
}

// opencodeListArgs is what listedModels lists OpenCode's models by: the
// folder is left out when it is home (runListCommand).
func opencodeListArgs(roots AgentConfigRoots) []string {
	home := rootsHome(roots)
	if dir := opencodeModelsDir(roots.Cwd, home); dir != home {
		return []string{"models", dir}
	}
	return []string{"models"}
}

// opencodeProjectList says a list's cache key is one folder's own OpenCode
// list. Those stay in memory, and only while they are fresh: a project with
// OpenCode settings has a folder more with each worktree.
func opencodeProjectList(key string) bool {
	if strings.HasPrefix(key, "wsl:") { // wslListKey
		_, key, _ = strings.Cut(key, " ")
	}
	return strings.HasPrefix(key, "opencode models ")
}

// opencodeLaunch is how OpenCode is started on a model, by what its list
// says of its version (ok=false: no list). CallRouter.opencodeStart turns
// OpenCode 2's into a session.
func opencodeLaunch(models []AgentModel) (l agentLaunchSpec, ok bool) {
	if len(models) == 0 {
		return l, false
	}
	l.model = []string{"--model", "{model}"}
	if opencodeSwitches(models) {
		l.effort = []string{"--variant", "{effort}"}
	}
	return l, true
}

// OpencodeModels is what the call router asks OpenCode with.
type OpencodeModels struct {
	// Models is the list for a folder; again asks OpenCode anew, for a
	// model it has only just been given.
	Models func(dir string, again bool) []AgentModel
	// Problem is what OpenCode said when a folder's list came back empty.
	Problem func(dir string) string
	// Run is the opencode command, run in a folder.
	Run func(dir string, args ...string) (string, error)
}

// OpencodeModels is the service's: its kept lists and the real command.
func (s *Service) OpencodeModels() *OpencodeModels {
	return &OpencodeModels{
		Models: func(dir string, again bool) []AgentModel {
			rootsFn := liveConfigRoots
			if s.models.roots != nil {
				rootsFn = s.models.roots
			}
			args := opencodeListArgs(rootsFn(dir))
			if again {
				key := strings.Join(append([]string{"opencode"}, args...), " ")
				s.models.mu.Lock()
				run := s.startModelsRefreshLocked("", key, OpencodeListedModels, "opencode", args)
				s.models.mu.Unlock()
				<-run.done
				return run.models
			}
			models, _ := s.listedModels("", OpencodeListedModels, false, "opencode", args...)
			return models
		},
		Problem: func(dir string) string {
			rootsFn := liveConfigRoots
			if s.models.roots != nil {
				rootsFn = s.models.roots
			}
			if p := s.listProblem("opencode", rootsFn(dir)); p != nil {
				return p.Detail
			}
			return ""
		},
		Run: func(dir string, args ...string) (string, error) { return runAgentCommand(dir, "opencode", args...) },
	}
}

func opencodeRefused(message string) error {
	return &RPCError{Code: "opencode_model", Message: message}
}

// find is a model of the list by its id, asked for anew when the kept list
// lacks it. OpenCode takes any name and only fails at the next message, so
// one it doesn't have is refused here.
func (o *OpencodeModels) find(dir, id string) (*AgentModel, []AgentModel, error) {
	models := o.Models(dir, false)
	m := findAgentModel(models, id)
	if m == nil {
		if fresh := o.Models(dir, true); len(fresh) > 0 {
			models, m = fresh, findAgentModel(fresh, id)
		}
	}
	if len(models) == 0 {
		why := ""
		if o.Problem != nil {
			why = o.Problem(dir)
		}
		if why != "" {
			why = ": " + why
		}
		return nil, nil, opencodeRefused("OpenCode didn't list its models" + why)
	}
	if m == nil {
		return nil, models, opencodeRefused("OpenCode has no model " + id)
	}
	return m, models, nil
}

// checkVariant is an error when a model has no such variant.
func checkVariant(m *AgentModel, variant string) error {
	if variant != "" && !slices.Contains(m.Efforts, variant) {
		return opencodeRefused(m.ID + " has no variant " + variant)
	}
	return nil
}

// opencodeRef is a model as OpenCode's API takes it.
func opencodeRef(id, variant string) *jsonx.Object {
	provider, model, _ := strings.Cut(id, "/")
	ref := obj("id", model, "providerID", provider)
	if variant != "" {
		ref.Set("variant", variant)
	}
	return ref
}

// api is one request to OpenCode's service: the answer's data. An error
// carries what the service said of it.
func (o *OpencodeModels) api(dir, method, path string, body *jsonx.Object) (*jsonx.Object, error) {
	args := []string{"api", method, path}
	if body != nil {
		args = append(args, "-d", jsonx.MarshalString(body))
	}
	out, err := o.Run(dir, args...)
	var answer *jsonx.Object
	if v, perr := jsonx.Parse([]byte(strings.TrimSpace(out))); perr == nil {
		answer = objOf(v)
	}
	if err != nil {
		if answer != nil {
			if said, _ := answer.Val("message").(string); said != "" {
				return nil, opencodeRefused("OpenCode: " + said)
			}
		}
		said := err.Error()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if line := saidFirst(string(exit.Stderr)); line != "" {
				said = line
			}
		}
		return nil, opencodeRefused("OpenCode didn't answer: " + said)
	}
	if answer == nil {
		return nil, nil
	}
	return objOf(answer.Val("data")), nil
}

// newSession is a session made in a folder on a model.
func (o *OpencodeModels) newSession(dir, id, variant string) (string, error) {
	data, err := o.api(dir, "POST", opencodeSessionAPI, obj("location", obj("directory", dir), "model", opencodeRef(id, variant)))
	if err != nil {
		return "", err
	}
	if data != nil {
		if sid, _ := data.Val("id").(string); reOpencodeSession.MatchString(sid) {
			return sid, nil
		}
	}
	return "", opencodeRefused("OpenCode made no session")
}

// switchTo puts a session on a model, from its next message on.
func (o *OpencodeModels) switchTo(dir, session, id, variant string) error {
	_, err := o.api(dir, "POST", opencodeSessionAPI+"/"+url.PathEscape(session)+"/model", obj("model", opencodeRef(id, variant)))
	return err
}

// modelOf is a session's model and variant, the folder's default when none
// was chosen in it.
func (o *OpencodeModels) modelOf(dir, session string) (id, variant string, err error) {
	data, err := o.api(dir, "GET", opencodeSessionAPI+"/"+url.PathEscape(session), nil)
	if err != nil {
		return "", "", err
	}
	if data != nil {
		if m := objOf(data.Val("model")); m != nil {
			mid, _ := m.Val("id").(string)
			provider, _ := m.Val("providerID").(string)
			variant, _ = m.Val("variant").(string)
			if variant == "default" {
				variant = ""
			}
			if mid != "" && provider != "" {
				return provider + "/" + mid, variant, nil
			}
		}
	}
	id, err = o.defaultModel(dir)
	return id, "", err
}

// defaultModel is the model OpenCode starts a chat on in a folder.
func (o *OpencodeModels) defaultModel(dir string) (string, error) {
	id, err := opencodeLoaded(func() (string, bool, error) {
		data, err := o.api(dir, "GET", "/api/model/default?"+url.QueryEscape("location[directory]")+"="+url.QueryEscape(dir), nil)
		if err != nil || data == nil {
			return "", false, err
		}
		mid, _ := data.Val("id").(string)
		provider, _ := data.Val("providerID").(string)
		if mid == "" || provider == "" {
			return "", false, nil
		}
		return provider + "/" + mid, true, nil
	})
	if err == nil && id == "" {
		err = opencodeRefused("Choose a model first")
	}
	return id, err
}

// cutArg takes a flag and its value out of args ("" when it isn't there).
func cutArg(args []string, names ...string) (value string, rest []string) {
	for i := 0; i < len(args); i++ {
		if slices.Contains(names, args[i]) && i+1 < len(args) {
			value = args[i+1]
			i++
			continue
		}
		if name, v, ok := strings.Cut(args[i], "="); ok && slices.Contains(names, name) {
			value = v
			continue
		}
		rest = append(rest, args[i])
	}
	return strings.TrimSpace(value), rest
}

// stringList is a JSON list's values as strings.
func stringList(v any) []string {
	list, _ := v.([]any)
	out := make([]string, len(list))
	for i, a := range list {
		out[i] = jsonx.ToString(a)
	}
	return out
}

// opencodeStart is agent.start's arguments for OpenCode on a chosen model
// (changed=false: as they came).
func (r *CallRouter) opencodeStart(p *jsonx.Object) (args []string, changed bool, err error) {
	if kind, _ := strAt(p, "kind"); r.Opencode == nil || kind != "opencode" {
		return nil, false, nil
	}
	model, rest := cutArg(stringList(p.Val("args")), "--model", "-m")
	variant, rest := cutArg(rest, "--variant")
	if model == "" && variant == "" {
		return nil, false, nil
	}
	paneID, _ := strAt(p, "pane_id")
	dir := r.folderOfPane(paneID)
	if address := r.remoteAddress(paneID); address != "" {
		return r.opencodeStartOn(MachineOf(address), dir, model, variant, rest)
	}
	o := r.Opencode
	if dir == "" {
		dir = r.home()
	}
	if model == "" {
		if model, err = o.defaultModel(dir); err != nil {
			return nil, false, err
		}
	}
	m, models, err := o.find(dir, model)
	if err != nil {
		return nil, false, err
	}
	if !opencodeSwitches(models) { // OpenCode 1: its window takes --model, and no variant
		return append([]string{"--model", m.ID}, rest...), true, nil
	}
	if err := checkVariant(m, variant); err != nil {
		return nil, false, err
	}
	if session, _ := cutArg(rest, "--session", "-s"); session != "" {
		if err := o.switchTo(dir, session, m.ID, variant); err != nil {
			return nil, false, err
		}
		return rest, true, nil
	}
	session, err := o.newSession(dir, m.ID, variant)
	if err != nil {
		return nil, false, err
	}
	return append([]string{"--session", session}, rest...), true, nil
}

// opencodeStartOn is opencodeStart on another of Herdr Core's machines,
// where its own OpenCode makes the session.
func (r *CallRouter) opencodeStartOn(machine, dir, model, variant string, rest []string) ([]string, bool, error) {
	exec := r.machineExec()
	if exec == nil || model == "" {
		return nil, false, opencodeRefused("OpenCode's model can't be chosen on " + machine)
	}
	body := obj("model", opencodeRef(model, variant))
	at := ""
	if dir != "" {
		body.Set("location", obj("directory", dir))
		at = "cd " + machineShq(dir) + " && "
	}
	line := at + `v=$(opencode --version 2>/dev/null) || { echo alma:none; exit 0; }; ` +
		`opencode models 2>/dev/null | grep -qxF ` + machineShq(model) + ` || { echo alma:model; exit 0; }; ` +
		`case "${v##*[ v]}" in 0.*|1.*) echo alma:one;; *) opencode api POST ` + opencodeSessionAPI + ` -d ` + machineShq(jsonx.MarshalString(body)) + `;; esac`
	res, err := exec(machine, line, 30)
	if err != nil {
		return nil, false, err
	}
	out := strings.TrimSpace(string(res.Stdout))
	switch {
	case strings.HasSuffix(out, "alma:none"):
		return nil, false, opencodeRefused("OpenCode isn't installed on " + machine)
	case strings.HasSuffix(out, "alma:model"):
		return nil, false, opencodeRefused("OpenCode on " + machine + " has no model " + model)
	case strings.HasSuffix(out, "alma:one"):
		return append([]string{"--model", model}, rest...), true, nil
	}
	if i := strings.IndexByte(out, '{'); i >= 0 {
		if v, err := jsonx.Parse([]byte(out[i:])); err == nil {
			if sid, _ := routeField(v, "data", "id").(string); reOpencodeSession.MatchString(sid) {
				return append([]string{"--session", sid}, rest...), true, nil
			}
		}
	}
	return nil, false, opencodeRefused("OpenCode on " + machine + " made no session")
}

// folderOfPane is a pane's folder ("": unknown), asked for when the pane is
// too new for the snapshot.
func (r *CallRouter) folderOfPane(paneID string) string {
	if p := r.paneNow(paneID); p != nil {
		if dir, _ := paneFolderOf(p).(string); dir != "" {
			return dir
		}
	}
	res, err := r.toBackend("pane.get", obj("pane_id", paneID), 5*time.Second)
	if err != nil {
		return ""
	}
	if p := objOf(routeField(res, "pane")); p != nil {
		dir, _ := paneFolderOf(p).(string)
		return dir
	}
	return ""
}

// paneNow is the decorated snapshot's pane.
func (r *CallRouter) paneNow(paneID string) *jsonx.Object {
	for _, x := range r.currentPanes() {
		if o := objOf(x); o != nil && paneID != "" && o.Val("pane_id") == paneID {
			return o
		}
	}
	return nil
}

// opencodePrompt is `/model <provider/model>` or `/effort <variant>` sent to
// an OpenCode 2 chat, which has no such commands: its session is switched
// instead (done=false: the message goes to the agent as typed).
func (r *CallRouter) opencodePrompt(p *jsonx.Object) (done bool, err error) {
	if r.Opencode == nil {
		return false, nil
	}
	text, _ := strAt(p, "text")
	words := strings.Fields(text)
	if len(words) != 2 || (words[0] != "/model" && words[0] != "/effort") {
		return false, nil
	}
	target, _ := strAt(p, "target")
	pane := r.paneNow(target)
	if pane == nil || (pane.Val("agent") != "opencode" && pane.Val("display_agent") != "opencode") {
		return false, nil
	}
	if address := r.remoteAddress(target); address != "" {
		return true, opencodeRefused("OpenCode's model can't be switched here on " + MachineOf(address) + ". Use /models in its terminal")
	}
	o := r.Opencode
	dir, _ := paneFolderOf(pane).(string)
	if dir == "" {
		dir = r.home()
	}
	if models := o.Models(dir, false); len(models) > 0 && !opencodeSwitches(models) {
		return false, nil // OpenCode 1
	}
	session, private := r.opencodeSessionOf(pane, target)
	if private {
		return true, opencodeRefused("This OpenCode runs on a server of its own. Use /models in its terminal")
	}
	if session == "" {
		return true, opencodeRefused("Send OpenCode a message first, then switch its model")
	}
	was, wasVariant, err := o.modelOf(dir, session)
	if words[0] == "/effort" {
		if err != nil {
			return true, err
		}
		m, _, err := o.find(dir, was)
		if err != nil {
			return true, err
		}
		variant := words[1]
		if variant == "default" {
			variant = ""
		}
		if err := checkVariant(m, variant); err != nil {
			return true, err
		}
		return true, o.switchTo(dir, session, m.ID, variant)
	}
	m, _, err := o.find(dir, words[1])
	if err != nil {
		return true, err
	}
	variant := ""
	if slices.Contains(m.Efforts, wasVariant) {
		variant = wasVariant // the level stays when the new model has it
	}
	return true, o.switchTo(dir, session, m.ID, variant)
}

// opencodeSessionOf is the session a pane shows, and whether its OpenCode
// runs on a server of its own (--standalone, --server), which the service
// can't switch.
func (r *CallRouter) opencodeSessionOf(pane *jsonx.Object, paneID string) (session string, private bool) {
	session, _ = routeField(pane, "agent_session", "value").(string)
	res, err := r.toBackend("pane.process_info", obj("pane_id", paneID), 3*time.Second)
	if err != nil {
		return session, false
	}
	procs, _ := routeField(res, "process_info", "foreground_processes").([]any)
	for _, x := range procs {
		args := stringList(routeField(x, "argv"))
		for _, a := range args {
			if a == "--standalone" || a == "--server" || strings.HasPrefix(a, "--server=") {
				private = true
			}
		}
		// A chat with no message yet may not be matched to its session.
		if sid, _ := cutArg(args, "--session", "-s"); session == "" && reOpencodeSession.MatchString(sid) {
			session = sid
		}
	}
	return session, private
}
