package herdr

// B88: restarting the agent in a pane (electron/herdr/restart.ts): quit it,
// then open the same session again with the flags it was started with.

import (
	"log"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

type flagTable struct {
	value, variadic, boolean, dropBool, dropValue, dropSub []string
}

var restartFlags = map[string]flagTable{
	"claude": {
		value:     []string{"--model", "--permission-mode", "--settings", "--agent", "--agents", "--append-system-prompt", "--system-prompt", "--fallback-model", "--setting-sources", "--plugin-dir", "--output-format", "--input-format", "--max-turns", "--name"},
		variadic:  []string{"--add-dir", "--mcp-config", "--allowedTools", "--allowed-tools", "--disallowedTools", "--disallowed-tools", "--betas", "--tools"},
		boolean:   []string{"--dangerously-skip-permissions", "--allow-dangerously-skip-permissions", "--verbose", "--ide", "--chrome", "--no-chrome", "--strict-mcp-config", "--debug"},
		dropBool:  []string{"-c", "--continue", "--fork-session", "-p", "--print"},
		dropValue: []string{"--session-id"},
	},
	"codex": {
		value:     []string{"-m", "--model", "-c", "--config", "-p", "--profile", "-s", "--sandbox", "-a", "--ask-for-approval", "-C", "--cd", "--local-provider", "--add-dir", "--enable", "--disable", "--env", "--remote", "--remote-auth-token-env"},
		variadic:  []string{"-i", "--image"},
		boolean:   []string{"--yolo", "--dangerously-bypass-approvals-and-sandbox", "--full-auto", "--search", "--oss", "--no-alt-screen", "--no-daemon", "--approve-for-me", "--dangerously-bypass-hook-trust", "--strict-config", "--cloud"},
		dropBool:  []string{"--last", "--all", "--include-non-interactive", "--worktree"}, // resume refuses --worktree
		dropValue: []string{},
		dropSub:   []string{"resume", "fork"},
	},
	"pi": {
		value:     []string{"--provider", "--model", "--api-key", "--system-prompt", "--append-system-prompt", "--thinking", "--session-dir", "--mode", "-n", "--name", "--tools", "--extension", "-e"},
		variadic:  []string{"--models"},
		boolean:   []string{"--no-tools", "--no-extensions", "--offline", "--verbose", "--approve", "-a", "--no-approve", "-na"},
		dropBool:  []string{"-c", "--continue", "--no-session"},
		dropValue: []string{"--session", "--session-id", "--fork"},
	},
	"omp": {
		value: []string{
			"--model", "--smol", "--slow", "--plan", "--prewalk-into", "--plan-yolo-into", "--provider", "--api-key", "--system-prompt",
			"--system-prompt-template", "--append-system-prompt", "--profile", "--cwd", "--mode", "--config", "--add-dir", "--session-dir",
			"--models", "--tools", "--thinking", "--service-tier", "--hook", "-e", "--extension", "--skills", "--spinner-interval", "--max-fps",
			"--motion", "--max-time", "--warn-cost", "--max-cost", "--approval-mode",
		},
		variadic: []string{},
		boolean: []string{
			"--prewalk", "--no-prewalk", "--plan-yolo", "--allow-home", "--no-tools", "--no-judge", "--no-spotlight", "--offline", "--no-lsp",
			"--no-pty", "--hide-thinking", "--advisor", "--external-thinking", "--no-extensions", "--no-skills", "--no-rules",
			"--no-context-files", "--no-title", "--no-ui", "--auto-approve", "--yolo",
		},
		// --goal starts a fresh session and refuses an explicit resume.
		dropBool:  []string{"-c", "--continue", "--no-session", "-p", "--print", "--from-claude", "--from-codex"},
		dropValue: []string{"--restore", "--goal", "--export", "--alias"},
	},
	// agy opens a conversation again with --resume <id> (#901).
	"agy": {
		value:     []string{"--agent", "--effort", "--mode", "--model", "--project", "--settings", "--log-file", "--input-format", "--output-format", "--json-schema", "--print-timeout"},
		variadic:  []string{"--add-dir"},
		boolean:   []string{"--dangerously-skip-permissions", "--sandbox", "--remote-agent", "--remote-control", "--disable-slash-commands"},
		dropBool:  []string{"-c", "--continue", "-p", "--print", "--prompt", "--new-project"},
		dropValue: []string{"--conversation", "-i", "--prompt-interactive"},
	},
}

// extraRestartFlags holds flag tables for agents that support per-pane
// permission switching (and live flag-preserving restart) without changing
// isResumable's archive/sleep/rewind scope.
var extraRestartFlags = map[string]flagTable{
	"opencode": {
		value:     []string{"--server", "--log-level"},
		boolean:   []string{"--auto", "--standalone", "--print-logs"},
		dropBool:  []string{"-c", "--continue"},
		dropValue: []string{"-s", "--session", "-p", "--prompt"},
	},
	"grok": {
		value:     []string{"-m", "--model", "--reasoning-effort", "--effort", "--permission-mode", "--sandbox", "--agent", "--agents", "--cwd", "--leader-socket", "--max-turns", "--output-format", "--system-prompt", "--system-prompt-file", "--system-prompt-override", "--rules", "--debug-file", "--json-schema"},
		variadic:  []string{"--add-dir", "--allow", "--allowedTools", "--allowed-tools", "--deny", "--disallowedTools", "--disallowed-tools", "--tools"},
		boolean:   []string{"--always-approve", "--debug", "--disable-web-search", "--fullscreen", "--minimal", "--no-alt-screen", "--no-memory", "--no-plan", "--no-subagents", "--oauth", "--verbatim", "--restore-code"},
		dropBool:  []string{"-c", "--continue", "--fork-session"},
		dropValue: []string{"-s", "--session-id", "-p", "--single", "--prompt-file", "--prompt-json"},
	},
	"codebuddy": {
		value: []string{"--model", "--effort", "--permission-mode", "--permission-mode-before-plan", "--subagent-permission-mode", "--context-window", "--autocompact",
			"--append-system-prompt", "--system-prompt", "--system-prompt-file", "--prompt-vars-file", "--settings", "--setting-sources", "--agent", "--agents", "--tools",
			"--tool-mode", "--text-to-image-model", "--image-to-image-model", "--channels", "--max-turns", "--port", "--host"},
		variadic:  []string{"--add-dir", "--mcp-config", "--allowedTools", "--disallowedTools", "--plugin-dir", "-H", "--header"},
		boolean:   []string{"-y", "--dangerously-skip-permissions", "--verbose", "--ide", "--strict-mcp-config", "--brief", "--multitask", "--swarm"},
		dropBool:  []string{"-c", "--continue", "-p", "--print", "--fork-session", "--resume-create-missing", "--worktree", "-w"},
		dropValue: []string{"--session-id", "--worktree-branch"},
	},
	"devin": {
		value:     []string{"--model", "--permission-mode", "--config", "--process-model", "--verbosity", "--respect-workspace-trust"},
		boolean:   []string{"--sandbox", "--cloud"},
		dropBool:  []string{"-c", "--continue"},
		dropValue: []string{"-p", "--print", "--prompt-file", "--export"},
	},
	"amp": {
		value:     []string{"--visibility", "--settings-file", "--log-level", "--log-file", "--mcp-config", "-m", "--mode", "--features", "--executor", "--runner-dir", "--project", "--orb-size", "-l", "--label"},
		boolean:   []string{"--dangerously-allow-all", "--notifications", "--no-notifications", "--color", "--no-color", "--ide", "--no-ide", "--fast", "--remote-control-terminal", "--no-remote-control-terminal"},
		dropBool:  []string{"--last", "--pick"},
		dropValue: []string{"-x", "--execute", "--title"},
		dropSub:   []string{"threads", "thread", "t", "last", "l"},
	},
	"gemini": {
		value:     []string{"-m", "--model", "--approval-mode", "-o", "--output-format"},
		variadic:  []string{"--policy", "--admin-policy", "--allowed-mcp-server-names", "--allowed-tools", "-e", "--extensions", "--include-directories"},
		boolean:   []string{"-y", "--yolo", "-s", "--sandbox", "--skip-trust", "-d", "--debug", "--screen-reader", "--raw-output", "--accept-raw-output-risk"},
		dropBool:  []string{},
		dropValue: []string{"-p", "--prompt", "-i", "--prompt-interactive", "--session-file", "--session-id"},
	},
}

// programNames are the names an agent's program goes by.
var programNames = map[string][]string{"agy": {"agy", "antigravity", "antigravity-cli"}}

// programAt is where argv names the agent's program, -1 for nowhere: by its
// name, as a path of either kind and with Windows's or a script's extension
// (`C:\Users\me\AppData\Local\agy\agy.exe`: read as the POSIX path it isn't,
// it named nothing, and an agent woken on Windows came back without the flags
// it was started with, GitHub: #242), else by the package its script is in
// (`node …\@anthropic-ai\claude-code\cli.js`, which npm's launchers run on
// Windows).
func programAt(agent string, argv []string) int {
	names, ok := programNames[agent]
	if !ok {
		names = []string{agent}
	}
	for i, a := range argv {
		if slices.Contains(names, strings.ToLower(trimScriptExt(lastSegment(a)))) {
			return i
		}
		if i >= 6 {
			continue
		}
		if m := nodeModule.FindStringSubmatch(a); m != nil && corePackages[strings.ReplaceAll(m[1], `\`, "/")] == agent {
			return i
		}
		if agent == "claude" && claudeNative.MatchString(a) {
			return i
		}
	}
	return -1
}

func isResumable(agent string) bool { _, ok := restartFlags[agent]; return ok }

// canRestart is whether an agent is started again in its pane on the session
// it has: a CodeBuddy too, whose chats can't be slept or archived yet.
func canRestart(agent string) bool { return isResumable(agent) || agent == "codebuddy" }

// keptFlags is the command line's flags but the session it opened and a
// first prompt.
func keptFlags(agent string, argv []string) []string {
	t, ok := restartFlags[agent]
	if !ok {
		t = extraRestartFlags[agent]
	}
	self := programAt(agent, argv)
	var words []string
	if self >= 0 {
		words = argv[self+1:]
	}
	out := []string{}
	isFlag := func(w string) bool { return strings.HasPrefix(w, "-") && w != "-" }
	// A word that can be a flag's value though the flag isn't known to take
	// one (or how many): never the subcommand that opens a session. `codex
	// --no-daemon resume <id>` kept "resume" as --no-daemon's value, and the
	// next start ran `codex --no-daemon resume resume <id>` (X: @Xiao_mig).
	value := func(i int) bool {
		return i < len(words) && !isFlag(words[i]) && !slices.Contains(t.dropSub, words[i])
	}
	for i := 0; i < len(words); i++ {
		w := words[i]
		if w == "--" {
			break
		}
		if !isFlag(w) {
			if slices.Contains(t.dropSub, w) {
				for i+1 < len(words) && !isFlag(words[i+1]) {
					i++
				}
			}
			continue
		}
		name, inline := w, false
		if k := strings.IndexByte(w, '='); k >= 0 {
			name, inline = w[:k], true
		}
		if name == "-r" || name == "--resume" {
			if !inline && i+1 < len(words) && !isFlag(words[i+1]) {
				i++
			}
			continue
		}
		if slices.Contains(t.dropBool, name) {
			continue
		}
		if slices.Contains(t.dropValue, name) {
			if !inline {
				i++
			}
			continue
		}
		out = append(out, w)
		if inline || slices.Contains(t.boolean, name) {
			continue
		}
		if slices.Contains(t.variadic, name) {
			for value(i + 1) {
				i++
				out = append(out, words[i])
			}
		} else if slices.Contains(t.value, name) || value(i+1) {
			if i+1 < len(words) {
				i++
				out = append(out, words[i])
			}
		}
	}
	return out
}

// resumeArgs is the arguments that open session again. The flags may have
// been kept by an earlier Alma, with a "resume" in them (keptFlags), in the
// record of an agent put to sleep or archived: they are read once more.
func resumeArgs(agent string, flags []string, session string) []string {
	if agent == "codex" {
		// Codex brings back the chat's own folders, and refuses --add-dir on
		// resume, so the chat would not open (openai/codex#69148).
		kept := keptFlags(agent, append([]string{agent}, flags...))
		out := make([]string, 0, len(kept)+2)
		for i, arg := range kept {
			if arg == "--add-dir" || strings.HasPrefix(arg, "--add-dir=") || (i > 0 && kept[i-1] == "--add-dir") {
				continue
			}
			out = append(out, arg)
		}
		return append(out, "resume", session)
	}
	out := append([]string{}, flags...)
	switch agent {
	case "pi", "opencode":
		return append(out, "--session", session)
	case "amp":
		return append(out, "threads", "continue", session)
	}
	return append(out, "--resume", session)
}

// paneInfo is pane.get's pane. A nil string is null or undefined.
type paneInfo struct {
	agent, sessionAgent, session, foregroundCwd *string
}

type procEntry struct {
	pid  float64
	argv []string
	cwd  string
}

// procInfo is pane.process_info's answer; a nil number is undefined.
type procInfo struct {
	shell, group *float64
	procs        []procEntry
}

func strPtr(v any) (*string, bool) {
	switch x := v.(type) {
	case nil:
		return nil, true
	case string:
		return &x, true
	}
	return nil, false
}

// parsePane is `r?.pane` of pane.get; strict says the shape must be the one
// restart.ts expects (ok false otherwise), else other types read as absent.
func parsePane(v any, strict bool) (p *paneInfo, ok bool) {
	o, isObj := jsonx.AsObject(v)
	if !isObj {
		return nil, v == nil || !strict || isPrimitive(v)
	}
	pv := o.Val("pane")
	if pv == nil {
		return nil, true
	}
	po, isObj := jsonx.AsObject(pv)
	if !isObj {
		return nil, !strict
	}
	p = &paneInfo{}
	good := true
	get := func(o *jsonx.Object, k string) *string {
		s, ok := strPtr(o.Val(k))
		if !ok {
			good = false
		}
		return s
	}
	p.agent = get(po, "agent")
	p.foregroundCwd = get(po, "foreground_cwd")
	switch as := po.Val("agent_session").(type) {
	case nil:
	case *jsonx.Object:
		p.sessionAgent = get(as, "agent")
		p.session = get(as, "value")
	default:
		good = false
	}
	return p, good || !strict
}

func isPrimitive(v any) bool {
	switch v.(type) {
	case string, float64, bool:
		return true
	}
	return false
}

func numPtr(o *jsonx.Object, k string) (*float64, bool) {
	v, has := o.Get(k)
	if !has {
		return nil, true
	}
	if n, ok := v.(float64); ok {
		return &n, true
	}
	return nil, false
}

// parseProc is `r?.process_info` of pane.process_info, as parsePane.
func parseProc(v any, strict bool) (*procInfo, bool) {
	o, isObj := jsonx.AsObject(v)
	if !isObj {
		return nil, v == nil || !strict || isPrimitive(v)
	}
	pv, has := o.Get("process_info")
	if !has {
		return nil, true
	}
	po, isObj := jsonx.AsObject(pv)
	if !isObj {
		return nil, (pv == nil || isPrimitive(pv)) || !strict
	}
	p := &procInfo{}
	var ok1, ok2 bool
	p.shell, ok1 = numPtr(po, "shell_pid")
	p.group, ok2 = numPtr(po, "foreground_process_group_id")
	good := ok1 && ok2
	switch fp := po.Val("foreground_processes").(type) {
	case nil:
	case []any:
		for _, e := range fp {
			eo, isObj := jsonx.AsObject(e)
			if !isObj {
				good = false
				continue
			}
			var pe procEntry
			if n, ok := eo.Val("pid").(float64); ok {
				pe.pid = n
			} else {
				good = false
				pe.pid = math.NaN()
			}
			switch a := eo.Val("argv").(type) {
			case nil:
			case []any:
				for _, w := range a {
					if s, ok := w.(string); ok {
						pe.argv = append(pe.argv, s)
					} else {
						good = false
					}
				}
			default:
				good = false
			}
			switch c := eo.Val("cwd").(type) {
			case nil:
			case string:
				pe.cwd = c
			default:
				good = false
			}
			p.procs = append(p.procs, pe)
		}
	default:
		good = false
	}
	return p, good || !strict
}

func eqNum(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

const (
	quitGraceMS    = 5_000
	killGraceMS    = 3_000
	pollMS         = 250
	startTimeoutMS = 60_000
	settleMS       = 5_000
)

func (h *hubSession) paneGet(pane string, strict bool) (*paneInfo, error) {
	v, _, err := h.call("pane.get", paneParams(pane, "pane_id", pane), 0)
	if err != nil {
		return nil, err
	}
	p, ok := parsePane(v, strict)
	if !ok {
		return nil, errHubDefer
	}
	return p, nil
}

func (h *hubSession) processInfo(pane string, strict bool) (*procInfo, error) {
	v, _, err := h.call("pane.process_info", paneParams(pane, "pane_id", pane), 0)
	if err != nil {
		return nil, err
	}
	p, ok := parseProc(v, strict)
	if !ok {
		return nil, errHubDefer
	}
	return p, nil
}

// restartAgent quits the agent in pane and opens its session again, then
// sends thenPrompt ("" for none). The session id is what it answers.
func (h *hubSession) restartAgent(paneID, thenPrompt string) (string, error) {
	return h.restartAgentWithFallback(paneID, thenPrompt, "", "")
}

func (h *hubSession) restartAgentWithFallback(paneID, thenPrompt, fallbackAgent, fallbackSession string) (string, error) {
	return h.restartAgentWithOptions(paneID, thenPrompt, fallbackAgent, fallbackSession, "")
}

func (h *hubSession) restartAgentWithOptions(paneID, thenPrompt, fallbackAgent, fallbackSession, permissionMode string) (string, error) {
	pane, err := h.paneGet(paneID, true)
	if err != nil {
		return "", err
	}
	if pane == nil {
		return "", rpcErr("pane_not_found", "no such pane")
	}
	agentPtr := pane.sessionAgent
	if agentPtr == nil {
		agentPtr = pane.agent
	}
	// omp's session file goes out as pi's (ompSessionAsPi); omp opens it.
	if pane.agent != nil && *pane.agent == "omp" {
		agentPtr = pane.agent
	}
	// Fallback for a disconnected/exited pane that returned to a bare shell
	// (Discord: Taichi94): resume using the disconnected agent + session_id.
	if (agentPtr == nil || *agentPtr == "") && fallbackAgent != "" {
		fa := fallbackAgent
		agentPtr = &fa
	}
	if permissionMode != "" {
		if agentPtr == nil || !SupportsPermissionMode(*agentPtr) {
			name := "this agent"
			if agentPtr != nil {
				name = *agentPtr
			}
			return "", rpcErr("unsupported_agent", name+" does not support per-pane permission modes")
		}
	} else if agentPtr == nil || !canRestart(*agentPtr) {
		name := "this agent"
		if agentPtr != nil {
			name = *agentPtr
		}
		return "", rpcErr("unsupported_agent", name+" can't be restarted from here")
	}
	agent := *agentPtr
	session := ""
	if agent == "agy" && h.s.Runtime != nil {
		if permissionMode != "" {
			session = h.s.Runtime.AgySessionOf(paneID)
		} else {
			// Only the conversation agy itself holds open: one guessed from
			// the folder could bring another chat back in this pane.
			session = h.s.Runtime.heldAgySession(paneID)
		}
	}
	if session == "" && pane.session != nil && *pane.session != "" {
		session = *pane.session
	}
	if session == "" && fallbackSession != "" {
		session = fallbackSession
	}
	hasLiveAgent := pane.agent != nil && *pane.agent != ""
	if session == "" && (permissionMode == "" || !hasLiveAgent) {
		return "", rpcErr("no_agent_session", "the agent has no session to open again")
	}
	proc, err := h.processInfo(paneID, hasLiveAgent)
	if err != nil && hasLiveAgent {
		return "", err
	}
	var group, shell *float64
	var leader *procEntry
	if proc != nil {
		group, shell = proc.group, proc.shell
		for i := range proc.procs {
			if group != nil && proc.procs[i].pid == *group {
				leader = &proc.procs[i]
				break
			}
		}
	}
	var argv []string
	cwd := ""
	pid := "?"
	if leader != nil {
		argv, cwd, pid = leader.argv, leader.cwd, jsonx.FormatNumber(leader.pid)
	}
	flags := keptFlags(agent, argv)
	if permissionMode != "" {
		flags = ApplyPermissionMode(agent, flags, permissionMode)
		if agent == "claude" && permissionMode == PermissionModeAsk && !HasExplicitPermissionFlag("claude", flags) && h.s.Runtime != nil && h.s.Runtime.CoreSource != nil && (h.s.Runtime.Sources == nil || h.s.Runtime.Sources.RemoteAddress(paneID) == "") {
			settingsCwd := cwd
			if settingsCwd == "" && pane.foregroundCwd != nil {
				settingsCwd = *pane.foregroundCwd
			}
			if sm := h.s.Runtime.CoreSource.ClaudeSettingsPerm(settingsCwd, h.s.Runtime.CoreSource.PaneAccount(paneID)); sm == PermissionModeAuto || sm == PermissionModeBypass {
				flags = append([]string{"--permission-mode", "default"}, flags...)
			}
		}
		if agent == "pi" {
			WritePiPermissionMode("", paneID, permissionMode)
		}
	}
	log.Printf("[herdr] restart %s: %s %s pid=%s flags=%s", paneID, agent, session, pid, jsonx.MarshalString(strs(flags)))
	if group != nil && *group != 0 && !eqNum(group, shell) {
		if err := h.quit(paneID, *group, shell); err != nil {
			return "", err
		}
	}

	var now *paneInfo
	for waited := 0; ; waited += pollMS {
		if now, err = h.paneGet(paneID, false); err != nil {
			return "", err
		}
		if now == nil || now.agent == nil || *now.agent == "" || waited >= settleMS {
			break
		}
		h.s.pause(pollMS)
	}
	if cwd != "" && now != nil && now.foregroundCwd != nil && *now.foregroundCwd != "" && *now.foregroundCwd != cwd {
		cd := "cd -- '" + strings.ReplaceAll(cwd, "'", `'\''`) + "'"
		if _, _, err := h.call("pane.send_text", paneParams(paneID, "text", cd), 0); err != nil {
			return "", err
		}
		if _, _, err := h.call("pane.send_keys", paneParams(paneID, "keys", keysOf("enter")), 0); err != nil {
			return "", err
		}
	}

	name := agent + "-" + h.s.randHex()
	start := jsonx.NewObject()
	start.Set("name", name)
	start.Set("kind", agent)
	start.Set("pane_id", paneID)
	if session != "" {
		start.Set("args", strs(resumeArgs(agent, flags, session)))
	} else if len(flags) > 0 {
		start.Set("args", strs(flags))
	}
	if permissionMode != "" {
		start.Set("permission_mode", permissionMode)
	}
	// A chat with a session comes back on the account that has it; one
	// from before its first message only its terminal can tell.
	if rt := h.s.Runtime; rt != nil && rt.CoreSource != nil && isCoreID(paneID) {
		if x := rt.CoreSource.PaneAccount(paneID); x.Agent == agent {
			start.Set("account", x.ID)
		}
	}
	start.Set("timeout_ms", float64(startTimeoutMS))
	for attempt := 1; ; attempt++ {
		_, _, err := h.call("agent.start", start, startTimeoutMS+10_000)
		if err == nil {
			break
		}
		e, js := err.(*hubError)
		if !js {
			return "", err
		}
		if attempt < 4 && notAvailableShell.MatchString(e.message) {
			h.s.pause(1000)
			continue
		}
		return "", rpcErr("start_failed", e.message)
	}
	log.Printf("[herdr] restart %s: %s is back", paneID, agent)

	if thenPrompt != "" {
		if agent == "agy" && h.inputBox(paneID) {
			return "", rpcErr("agent_asks_first", AgentAsksFirst)
		}
		for waited := 0; ; waited += 500 {
			p := jsonx.NewObject()
			p.Set("target", name)
			p.Set("text", thenPrompt)
			_, _, err := h.call("agent.prompt", p, 0)
			if err == nil {
				break
			}
			e, js := err.(*hubError)
			if js && strings.Contains(e.message, "unknown variant") {
				// A herdr before 0.7.5 has no agent.prompt: type it in and press Enter.
				if err := h.paste(paneID, thenPrompt); err != nil {
					return "", err
				}
				break
			}
			if !js || !e.isCode("agent_not_ready") || waited >= settleMS {
				return "", err
			}
			h.s.pause(500)
		}
	}
	after, err := h.paneGet(paneID, false)
	if err != nil {
		return "", err
	}
	if after != nil && after.session != nil {
		return *after.session, nil
	}
	return session, nil
}

// inputBox waits for agy's input box in the pane, as a new chat does
// (waitInputBox); true when a question of agy's stands in its place.
func (h *hubSession) inputBox(pane string) (asks bool) {
	return waitInputBox(func() (any, bool) {
		r, _, err := h.call("pane.read", paneRead(pane), 3000)
		return r, err == nil
	}, func(d time.Duration) { h.s.pause(int(d / time.Millisecond)) }, h.s.inputBoxWait())
}

// quit is Esc, then Ctrl-C twice (how Claude, Codex and pi all quit), and
// the process group killed if it won't.
func (h *hubSession) quit(pane string, group float64, shell *float64) error {
	gone := func() (bool, error) {
		p, err := h.processInfo(pane, false)
		if err != nil {
			if _, js := err.(*hubError); js {
				return false, nil
			}
			return false, err
		}
		if p == nil {
			return false, nil
		}
		sh := p.shell
		if sh == nil {
			sh = shell
		}
		return eqNum(p.group, sh) || p.group == nil || *p.group != group, nil
	}
	waitGone := func(ms int) (bool, error) {
		for waited := 0; waited < ms; waited += pollMS {
			if g, err := gone(); err != nil || g {
				return g, err
			}
			h.s.pause(pollMS)
		}
		return gone()
	}
	keys := func(k string) error {
		_, _, err := h.call("pane.send_keys", paneParams(pane, "keys", keysOf(k)), 0)
		if _, js := err.(*hubError); js {
			return nil
		}
		return err
	}
	steps := []func() error{
		func() error { return keys("esc") },
		func() error { h.s.pause(300); return keys("ctrl+c") },
		func() error { h.s.pause(200); return keys("ctrl+c") },
	}
	for _, st := range steps {
		if err := st(); err != nil {
			return err
		}
	}
	if g, err := waitGone(quitGraceMS / 2); err != nil || g {
		return err
	}
	if err := keys("ctrl+c"); err != nil {
		return err
	}
	h.s.pause(200)
	if err := keys("ctrl+c"); err != nil {
		return err
	}
	if g, err := waitGone(quitGraceMS / 2); err != nil || g {
		return err
	}
	for _, sig := range []string{"SIGTERM", "SIGKILL"} {
		h.s.killGroup(group, sig)
		if g, err := waitGone(killGraceMS); err != nil || g {
			return err
		}
	}
	return rpcErr("quit_timeout", "the agent didn't quit")
}
