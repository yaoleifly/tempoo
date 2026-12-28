package herdr

import (
	"context"
	"slices"
	"strings"
	"unicode"
)

// CodexEfforts are the reasoning levels Codex's /model takes as
// --reasoning=<level>, in its picker's order.
var CodexEfforts = []string{"low", "medium", "high", "xhigh"}

// AgentModelOption is one model GET /api/herdr/models lists: its ID (what
// /model and --model take), the name the agent shows for it, the group it is
// listed under (pi's provider), what its catalog says of it, and the
// thinking levels it takes where they are its own (HasEfforts; none is a
// model that doesn't think) with the one it starts on.
type AgentModelOption struct {
	ID, Label, Group, Description string
	Efforts                       []string
	HasEfforts                    bool
	DefaultEffort                 string
}

// Name is the label, else the ID.
func (m AgentModelOption) Name() string {
	if m.Label != "" {
		return m.Label
	}
	return m.ID
}

// AgentModels is GET /api/herdr/models?agent=: the models agent can run on
// (Codex's catalog for codex); nil when it can't say.
func (b *ChatBackend) AgentModels(ctx context.Context, agent string) []AgentModelOption {
	r, err := b.Get(ctx, "/api/herdr/models?agent="+chatEncodeURI(agent))
	if err != nil || !r.OK {
		return nil
	}
	return ParseAgentModels(chatJmap(r.JSON)["models"])
}

// ParseAgentModels reads the route's models list.
func ParseAgentModels(v any) []AgentModelOption {
	list, _ := v.([]any)
	var out []AgentModelOption
	for _, it := range list {
		m := chatJmap(it)
		id, _ := chatJstr(m["id"])
		if strings.TrimSpace(id) == "" || strings.ContainsAny(id, " \t\n") {
			continue
		}
		o := AgentModelOption{ID: id}
		o.Label, _ = chatJstr(m["label"])
		o.Group, _ = chatJstr(m["group"])
		o.Description, _ = chatJstr(m["description"])
		if l, ok := m["efforts"].([]any); ok {
			o.HasEfforts, o.Efforts = true, chatStrings(l)
		}
		o.DefaultEffort, _ = chatJstr(m["defaultEffort"])
		out = append(out, o)
	}
	return out
}

func chatStrings(l []any) []string {
	out := []string{}
	for _, v := range l {
		if s, ok := chatJstr(v); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

// AgentLaunch is what GET /api/herdr/models says of starting an agent on a
// model and a thinking level: the models, the levels the agent takes, and
// the arguments that pick them ({model}, {effort} stand for the picks). A
// host that doesn't say (an older one, or an agent with no flag for it)
// leaves ModelArgs empty, and a new chat offers no pickers.
// CurrentModel and CurrentEffort are what the agent starts on with no
// flags, as its own config says ("" where it doesn't, or the host is older).
type AgentLaunch struct {
	Models                      []AgentModelOption
	Efforts                     []string
	ModelArgs, EffortArgs       []string
	CurrentModel, CurrentEffort string
	// DefaultPermissionMode is the host's default permission mode ("ask" | "bypass")
	// for Claude Code and Codex new chats; "" from older servers or other agents.
	DefaultPermissionMode string
	// Loading is true when a fast=1 request returned `current` immediately while
	// a cold CLI model listing (e.g. `agy models`) is still running in the background.
	Loading bool
	// Switch is whether OpenCode's running chats can be put on another model
	// too: the host's Alma does it through OpenCode 2's service (an older
	// host, and OpenCode 1, can't).
	Switch bool

	// Problem is why the agent's own command listed no models; nil when it
	// did, or when the server doesn't say.
	Problem *LaunchProblem
}

// LaunchProblem is an empty list's reason: Code is "missing", "timeout",
// "failed" or "empty", Command what the server ran and Detail what it said.
type LaunchProblem struct{ Code, Command, Detail string }

// CanPick is whether the agent can be started on a model of the person's choosing.
func (l AgentLaunch) CanPick() bool { return len(l.ModelArgs) > 0 }

// Model is the listed model id, or nil.
func (l AgentLaunch) Model(id string) *AgentModelOption {
	for i := range l.Models {
		if l.Models[i].ID == id {
			return &l.Models[i]
		}
	}
	return nil
}

// Listed is the listed model id names, matched as the agent does (case
// aside), or nil.
func (l AgentLaunch) Listed(id string) *AgentModelOption {
	if m := l.Model(id); m != nil {
		return m
	}
	for i := range l.Models {
		if id != "" && strings.EqualFold(l.Models[i].ID, id) {
			return &l.Models[i]
		}
	}
	return nil
}

// ModelName is how a picker names model: the list's name for it where the
// host lists it, else its display name ("claude-opus-5-5" → "Opus 5.5").
func (l AgentLaunch) ModelName(id string) string {
	if m := l.Listed(id); m != nil {
		return m.Name()
	}
	return ModelDisplayName(id)
}

// StartModel is the model the agent starts on with model picked ("" =
// none): the pick, else what its config says; "" when nothing is known.
func (l AgentLaunch) StartModel(model string) string {
	if model != "" {
		return model
	}
	return l.CurrentModel
}

// StartEffort is the level the agent starts on with model and effort
// picked ("" = none): the pick, else its config's level where the model
// takes it, else the level the model starts on by itself; "" when nothing
// is known.
func (l AgentLaunch) StartEffort(model, effort string) string {
	if effort != "" {
		return effort
	}
	m := l.Listed(l.StartModel(model))
	if e := l.CurrentEffort; e != "" {
		if m == nil || !m.HasEfforts || slices.Contains(m.Efforts, e) {
			return e
		}
	}
	if m != nil {
		return m.DefaultEffort
	}
	return ""
}

// Levels is the levels model takes as a running agent switches between
// them: its own where the host lists them, else the agent's, else
// fallback (what the agent's own command takes).
func (l AgentLaunch) Levels(model string, fallback []string) []string {
	if m := l.Listed(model); m != nil && m.HasEfforts {
		return m.Efforts
	}
	if len(l.Efforts) > 0 {
		return l.Efforts
	}
	return fallback
}

// EffortsFor is the levels model takes ("" = the agent's default model):
// its own where the host lists them, else the agent's; none when the agent
// can't be started on one.
func (l AgentLaunch) EffortsFor(model string) []string {
	if len(l.EffortArgs) == 0 {
		return nil
	}
	if m := l.Listed(l.StartModel(model)); m != nil && m.HasEfforts {
		return m.Efforts
	}
	return l.Efforts
}

// ValidLaunchModel is whether id can go on the agent's command line as one
// word, and not be read as a flag.
func ValidLaunchModel(id string) bool {
	return id != "" && len(id) <= 200 && !strings.HasPrefix(id, "-") && strings.IndexFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

// Args is the arguments that start the agent on model at effort ("" = its
// default), to follow StartArgs; a level the model doesn't take is left out.
func (l AgentLaunch) Args(model, effort string) []string {
	var out []string
	fill := func(tpl []string, key, v string) {
		for _, a := range tpl {
			out = append(out, strings.ReplaceAll(a, key, v))
		}
	}
	if model != "" && len(l.ModelArgs) > 0 && ValidLaunchModel(model) {
		fill(l.ModelArgs, "{model}", model)
	}
	if effort != "" && slices.Contains(l.EffortsFor(model), effort) {
		fill(l.EffortArgs, "{effort}", effort)
	}
	return out
}

// AgentLaunchOf is GET /api/herdr/models?agent= read whole; ok is false when
// the host couldn't be asked. cwd ("" = none) is the folder the agent runs
// in, so its project settings count in what it says the agent starts on.
func (b *ChatBackend) AgentLaunchOf(ctx context.Context, agent, cwd, account string) (AgentLaunch, bool) {
	return b.agentLaunchOf(ctx, agent, cwd, account, false)
}

// AgentLaunchOfFast asks GET /api/herdr/models?agent=&fast=1 so a cold CLI
// model listing returns `current` + Loading=true immediately instead of
// blocking the composer pickers.
func (b *ChatBackend) AgentLaunchOfFast(ctx context.Context, agent, cwd, account string) (AgentLaunch, bool) {
	return b.agentLaunchOf(ctx, agent, cwd, account, true)
}

func (b *ChatBackend) agentLaunchOf(ctx context.Context, agent, cwd, account string, fast bool) (AgentLaunch, bool) {
	path := "/api/herdr/models?agent=" + chatEncodeURI(agent)
	if cwd != "" {
		path += "&cwd=" + chatEncodeURI(cwd)
	}
	if account != "" {
		path += "&account=" + chatEncodeURI(account)
	}
	if fast {
		path += "&fast=1"
	}
	r, err := b.Get(ctx, path)
	if err != nil || !r.OK {
		return AgentLaunch{}, false
	}
	return ParseAgentLaunch(r.JSON), true
}

// ParseAgentLaunch reads the route's answer.
func ParseAgentLaunch(v any) AgentLaunch {
	m := chatJmap(v)
	l := AgentLaunch{Models: ParseAgentModels(m["models"]), Loading: m["loading"] == true, Switch: m["switch"] == true}
	if e, ok := m["efforts"].([]any); ok {
		l.Efforts = chatStrings(e)
	}
	if p := chatJmap(m["problem"]); p != nil && len(l.Models) == 0 && !l.Loading {
		code, _ := chatJstr(p["code"])
		command, _ := chatJstr(p["command"])
		detail, _ := chatJstr(p["detail"])
		if code != "" && command != "" {
			l.Problem = &LaunchProblem{Code: code, Command: command, Detail: detail}
		}
	}
	launch := chatJmap(m["launch"])
	if t, ok := launch["model"].([]any); ok {
		l.ModelArgs = chatStrings(t)
	}
	if t, ok := launch["effort"].([]any); ok {
		l.EffortArgs = chatStrings(t)
	}
	cur := chatJmap(m["current"])
	if s, ok := chatJstr(cur["model"]); ok {
		l.CurrentModel = strings.TrimSpace(s)
	}
	if s, ok := chatJstr(cur["effort"]); ok {
		l.CurrentEffort = strings.ToLower(strings.TrimSpace(s))
	}
	if s, ok := chatJstr(m["defaultPermissionMode"]); ok {
		if pm := strings.ToLower(strings.TrimSpace(s)); pm == PermissionModeAsk || pm == PermissionModeBypass {
			l.DefaultPermissionMode = pm
		}
	}
	if !slices.ContainsFunc(l.ModelArgs, func(a string) bool { return strings.Contains(a, "{model}") }) {
		l.ModelArgs = nil
	}
	if !slices.ContainsFunc(l.EffortArgs, func(a string) bool { return strings.Contains(a, "{effort}") }) {
		l.EffortArgs = nil
	}
	return l
}

// CodexModelCommand is the /model line that switches a Codex session to
// model, at effort when one is given: codex takes "/model <slug>
// --reasoning=<level>" (0.172), and with no level sets the model's default.
func CodexModelCommand(model, effort string) string {
	cmd := "/model " + model
	if effort != "" {
		cmd += " --reasoning=" + effort
	}
	return cmd
}

// CodexModelNotices counts codex's "Model changed to …" notices on screen.
func CodexModelNotices(screen string) int {
	return strings.Count(PromptStripAnsi(screen), "Model changed to")
}

// CodexModelSwitched reports, from the screen before a /model line was sent
// and after, whether codex took it: one more "Model changed to …" notice.
// An older codex that takes no argument says "Unexpected argument" instead,
// and so does anything else it refuses: false.
func CodexModelSwitched(before, after string) bool {
	return CodexModelNotices(after) > CodexModelNotices(before)
}
