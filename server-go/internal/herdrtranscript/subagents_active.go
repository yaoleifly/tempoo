package herdrtranscript

// Active subagent detection across coding agent transcripts (Claude Code,
// Codex, pi/omp, agy): determines whether a session whose main agent is
// currently idle/done still has one or more background subagents or teammates
// actively working, so the session stays in "Working" / "进行中".

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// PendingSubagent is a subagent or teammate launched by the main agent that
// has not yet reported completion in the transcript tail.
type PendingSubagent struct {
	Kind         string  // "claude_bg" | "claude_teammate" | "pi" | "agy" | "codex"
	CallID       string  // tool_use_id / call_id (if known)
	AgentID      string  // subagent id / conversation id / thread id (if known)
	Name         string  // teammate name (Claude agent teams)
	SessionFile  string  // explicit subagent transcript path (pi subagents:record)
	LaunchedAtMS float64 // ms since epoch (fallback when sub-transcript absent)
}

// SubagentCheckOpts supplies optional disk lookup callbacks for checking
// whether subagent transcripts outside the parent file are still alive.
type SubagentCheckOpts struct {
	AgyDirs                  func() []string
	CodexHomes               func() []string
	IsSubagentTranscriptDone func(agent, file string) bool
}

const (
	subagentStaleMS       = float64(SubagentStale / time.Millisecond)
	subagentLaunchGraceMS = float64(SubagentLaunchGrace / time.Millisecond)
)

var (
	reAgentIDText        = lazyre.New(`(?i)\bagentId\s*[:=]\s*([A-Za-z0-9_-]{1,128})`)
	reAgyConvIDJSON      = lazyre.New(`"conversation(?:Id|_id)"\s*:\s*"([A-Za-z0-9_-]{1,128})"`)
	reAgyConvIDText      = lazyre.New(`(?i)\bconversation(?:[ _]?id)\s*[:=]\s*([A-Za-z0-9_-]{1,128})`)
	reCodexSubagentNotif = lazyre.New(`(?s)<subagent_notification>(.*?)</subagent_notification>`)
)

// ParsePendingSubagents scans the tail lines of a session transcript and
// returns subagents / teammates launched by the main agent that have not yet
// completed in those lines.
func ParsePendingSubagents(agent string, lines []string, fallbackMS float64) []PendingSubagent {
	switch agent {
	case Claude:
		return parseClaudePendingSubagents(lines, fallbackMS)
	case Pi, "omp":
		return parsePiPendingSubagents(lines, fallbackMS)
	case Agy:
		return parseAgyPendingSubagents(lines, fallbackMS)
	case Codex:
		return parseCodexPendingSubagents(lines, fallbackMS)
	default:
		return nil
	}
}

func timestampMS(v any, fallback float64) float64 {
	if s, ok := v.(string); ok {
		if t, ok := parseISODate(s); ok {
			return t
		}
	}
	if f, ok := v.(float64); ok && !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0 {
		return f
	}
	return fallback
}

// ---- Claude Code ----

type claudeToolLaunch struct {
	name         string
	runInBg      bool
	teamName     string
	teammateName string
	recipient    string
	isShutdown   bool
	at           float64
}

func parseClaudePendingSubagents(lines []string, fallbackMS float64) []PendingSubagent {
	launches := map[string]claudeToolLaunch{}
	bgByCall := map[string]*PendingSubagent{}
	var bgOrder []string
	teammates := map[string]*PendingSubagent{}
	var tmOrder []string

	removeBg := func(callID string) {
		if _, ok := bgByCall[callID]; !ok {
			return
		}
		delete(bgByCall, callID)
		for i, k := range bgOrder {
			if k == callID {
				bgOrder = append(bgOrder[:i], bgOrder[i+1:]...)
				break
			}
		}
	}
	setTeammate := func(name string, at float64) {
		if name == "" {
			return
		}
		if existing, ok := teammates[name]; ok {
			existing.LaunchedAtMS = at
			return
		}
		teammates[name] = &PendingSubagent{Kind: "claude_teammate", Name: name, LaunchedAtMS: at}
		tmOrder = append(tmOrder, name)
	}
	removeTeammate := func(name string) {
		if _, ok := teammates[name]; !ok {
			return
		}
		delete(teammates, name)
		for i, k := range tmOrder {
			if k == name {
				tmOrder = append(tmOrder[:i], tmOrder[i+1:]...)
				break
			}
		}
	}

	for _, raw := range lines {
		if !strings.Contains(raw, `"tool_use"`) && !strings.Contains(raw, `"tool_result"`) &&
			!strings.Contains(raw, "task-notification") && !strings.Contains(raw, "teammate-message") {
			continue
		}
		e, ok := parseJSONString(raw)
		if !ok || !isObj(e) || truthy(get(e, "isSidechain")) {
			continue
		}
		typ, _ := get(e, "type").(string)
		// A background task that ends while the turn is still going is told
		// in an attachment (`queued_command`), never as a user message: read
		// there too, or an agent that finished mid-turn reads as running and
		// keeps the chat "working" after the turn is over (Discord: Ian).
		attType, _ := get(get(e, "attachment"), "type").(string)
		queued := typ == "attachment" && attType == "queued_command"
		if typ != "assistant" && typ != "user" && !queued {
			continue
		}
		at := timestampMS(get(e, "timestamp"), fallbackMS)
		var blocks []any
		userTyp := typ
		if queued {
			blocks = blocksOf(get(get(e, "attachment"), "prompt"))
			userTyp = "user"
		} else {
			blocks = blocksOf(get(get(e, "message"), "content"))
		}
		var userTexts []string
		for _, b := range blocks {
			if !isObj(b) {
				continue
			}
			btype, _ := get(b, "type").(string)
			switch {
			case typ == "assistant" && btype == "tool_use":
				name, _ := get(b, "name").(string)
				callID, _ := get(b, "id").(string)
				if callID == "" {
					continue
				}
				in := get(b, "input")
				switch name {
				case "Agent", "Task":
					runInBg := get(in, "run_in_background") == true || get(in, "background") == true
					teamName, _ := get(in, "team_name").(string)
					tmName, _ := get(in, "name").(string)
					launches[callID] = claudeToolLaunch{
						name:         name,
						runInBg:      runInBg,
						teamName:     strings.TrimSpace(teamName),
						teammateName: strings.TrimSpace(tmName),
						at:           at,
					}
				case "SendMessage":
					rec, _ := get(in, "recipient").(string)
					if rec == "" {
						rec, _ = get(in, "to").(string)
					}
					msgType, _ := get(in, "type").(string)
					if msgType == "" {
						msgType, _ = get(get(in, "message"), "type").(string)
					}
					launches[callID] = claudeToolLaunch{
						name:       name,
						recipient:  strings.TrimSpace(rec),
						isShutdown: msgType == "shutdown_request",
						at:         at,
					}
				case "TeamDelete":
					launches[callID] = claudeToolLaunch{name: name, at: at}
				}
			case typ == "user" && btype == "tool_result":
				callID, _ := get(b, "tool_use_id").(string)
				if callID == "" {
					continue
				}
				isErr := get(b, "is_error") == true
				launch, hadLaunch := launches[callID]
				tr := get(e, "toolUseResult")
				trStatus, _ := get(tr, "status").(string)
				trAsync := get(tr, "isAsync") == true || trStatus == "async_launched"
				trTeammate := trStatus == "teammate_spawned"
				if isErr {
					continue
				}
				if hadLaunch && launch.name == "TeamDelete" {
					teammates = map[string]*PendingSubagent{}
					tmOrder = nil
					continue
				}
				if hadLaunch && launch.name == "SendMessage" {
					if launch.recipient != "" && !launch.isShutdown {
						setTeammate(launch.recipient, at)
					}
					continue
				}
				if trTeammate || (hadLaunch && (launch.name == "Agent" || launch.name == "Task") && launch.teamName != "" && launch.teammateName != "") {
					tmName := launch.teammateName
					if tmName == "" {
						tmName, _ = get(tr, "name").(string)
					}
					setTeammate(strings.TrimSpace(tmName), at)
					continue
				}
				if (!hadLaunch || launch.name == "Agent" || launch.name == "Task") && (trAsync || (hadLaunch && launch.runInBg)) {
					agentID, _ := get(tr, "agentId").(string)
					if agentID == "" {
						agentID = extractAgentIDFromContent(get(b, "content"))
					}
					if _, exists := bgByCall[callID]; !exists {
						bgOrder = append(bgOrder, callID)
					}
					launchAt := at
					if hadLaunch && launch.at > 0 && launchAt == 0 {
						launchAt = launch.at
					}
					bgByCall[callID] = &PendingSubagent{
						Kind:         "claude_bg",
						CallID:       callID,
						AgentID:      strings.TrimSpace(agentID),
						LaunchedAtMS: launchAt,
					}
				}
			case userTyp == "user" && btype == "text":
				if s, ok := get(b, "text").(string); ok && s != "" {
					userTexts = append(userTexts, s)
				}
			}
		}
		if len(userTexts) == 0 {
			continue
		}
		joined := strings.Join(userTexts, "\n")
		if strings.Contains(joined, "<task-notification>") {
			var notifToolUseID, notifTaskID, notifSummary, notifOut string
			if m := reToolUseID.FindStringSubmatch(joined); m != nil {
				notifToolUseID = m[1]
			}
			if m := reTaskID.FindStringSubmatch(joined); m != nil {
				notifTaskID = m[1]
			}
			if m := reTaskSummary.FindStringSubmatch(joined); m != nil {
				notifSummary = trim(unescapeXML(m[1]))
			}
			if m := reOutputFile.FindStringSubmatch(joined); m != nil {
				notifOut = m[1]
			}
			matched := false
			if notifToolUseID != "" {
				if _, ok := bgByCall[notifToolUseID]; ok {
					removeBg(notifToolUseID)
					matched = true
				}
			}
			if !matched && notifTaskID != "" {
				for _, cid := range append([]string(nil), bgOrder...) {
					p := bgByCall[cid]
					if p != nil && (p.AgentID == notifTaskID || p.CallID == notifTaskID) {
						removeBg(cid)
						matched = true
						break
					}
				}
			}
			if !matched && notifToolUseID == "" && isClaudeSubagentNotification(notifSummary, notifOut) {
				// Fallback for notifications without tool-use-id or known agentId:
				// retire the oldest tracked subagent without an agentId.
				for _, cid := range bgOrder {
					if p := bgByCall[cid]; p != nil && p.AgentID == "" {
						removeBg(cid)
						break
					}
				}
			}
		}
		if strings.Contains(joined, "<teammate-message") {
			for _, m := range reTeammate.FindAllStringSubmatch(joined, -1) {
				attrs := map[string]string{}
				for _, a := range reAttr.FindAllStringSubmatch(m[1], -1) {
					attrs[a[1]] = a[2]
				}
				body := trim(m[2])
				if !strings.HasPrefix(body, "{") {
					continue
				}
				v, ok := parseJSONString(body)
				if !ok {
					continue
				}
				mt, _ := get(v, "type").(string)
				if mt != "idle_notification" && mt != "shutdown_approved" && mt != "shutdown_response" {
					continue
				}
				from := trim(attrs["teammate_id"])
				if from == "" {
					if f, ok := get(v, "from").(string); ok {
						from = trim(f)
					}
				}
				removeTeammate(from)
			}
		}
	}

	out := make([]PendingSubagent, 0, len(bgOrder)+len(tmOrder))
	for _, cid := range bgOrder {
		if p := bgByCall[cid]; p != nil {
			out = append(out, *p)
		}
	}
	for _, name := range tmOrder {
		if p := teammates[name]; p != nil {
			out = append(out, *p)
		}
	}
	return out
}

func extractAgentIDFromContent(content any) string {
	switch c := content.(type) {
	case string:
		if m := reAgentIDText.FindStringSubmatch(c); m != nil {
			return m[1]
		}
	case []any:
		for _, b := range c {
			if s, ok := get(b, "text").(string); ok {
				if m := reAgentIDText.FindStringSubmatch(s); m != nil {
					return m[1]
				}
			}
		}
	}
	return ""
}

func isClaudeSubagentNotification(summary, outputFile string) bool {
	if strings.HasPrefix(summary, "Agent ") || strings.HasPrefix(summary, "Subagent ") {
		return true
	}
	norm := strings.ReplaceAll(outputFile, `\`, "/")
	return strings.Contains(norm, "/subagents/")
}

// ---- pi / omp ----

func parsePiPendingSubagents(lines []string, fallbackMS float64) []PendingSubagent {
	byID := map[string]*PendingSubagent{}
	var order []string
	upsert := func(id string, p *PendingSubagent) {
		if _, ok := byID[id]; !ok {
			order = append(order, id)
		}
		byID[id] = p
	}
	remove := func(id string) {
		if _, ok := byID[id]; !ok {
			return
		}
		delete(byID, id)
		for i, k := range order {
			if k == id {
				order = append(order[:i], order[i+1:]...)
				break
			}
		}
	}

	for _, raw := range lines {
		if !strings.Contains(raw, `"subagents:record"`) && !strings.Contains(raw, `"background"`) {
			continue
		}
		e, ok := parseJSONString(raw)
		if !ok || !isObj(e) {
			continue
		}
		at := timestampMS(get(e, "timestamp"), fallbackMS)
		if is(e, "type", "custom") && is(e, "customType", "subagents:record") {
			data := get(e, "data")
			id, _ := get(data, "id").(string)
			if id == "" {
				continue
			}
			status, _ := get(data, "status").(string)
			if status == "queued" || status == "running" {
				sf, _ := get(data, "sessionFile").(string)
				started := timestampMS(get(data, "startedAt"), at)
				upsert(id, &PendingSubagent{
					Kind:         "pi",
					AgentID:      id,
					SessionFile:  sf,
					LaunchedAtMS: started,
				})
			} else {
				remove(id)
			}
			continue
		}
		if is(e, "type", "message") {
			m := get(e, "message")
			if !is(m, "role", "toolResult") || get(m, "isError") == true {
				continue
			}
			details := get(m, "details")
			if !is(details, "status", "background") {
				continue
			}
			id, _ := get(details, "agentId").(string)
			callID, _ := get(m, "toolCallId").(string)
			if id == "" {
				id = callID
			}
			if id == "" {
				continue
			}
			msgAt := timestampMS(get(m, "timestamp"), at)
			upsert(id, &PendingSubagent{
				Kind:         "pi",
				CallID:       callID,
				AgentID:      id,
				LaunchedAtMS: msgAt,
			})
		}
	}

	out := make([]PendingSubagent, 0, len(order))
	for _, id := range order {
		if p := byID[id]; p != nil {
			out = append(out, *p)
		}
	}
	return out
}

// ---- agy ----

// agyIdle: agy's own word that an agent stopped without a message from it:
// canceled by the user, or gone idle with or without a report. The name is
// the agent's id, in quotes or among other words.
var agyIdle = lazyre.New(`Subagent ([^\n]{1,200}?) (?:has been explicitly cancell?ed|has gone idle|went idle)`)

type agyPendingCall struct {
	name      string
	recipient string
	action    string
	killIDs   []string
}

func parseAgyPendingSubagents(lines []string, fallbackMS float64) []PendingSubagent {
	// Keep only the active branch after rewinds (same monotonic step_index
	// filter as parse_agy.go / AgyTurn).
	type entry struct {
		step float64
		obj  any
	}
	var parsed []entry
	for _, raw := range lines {
		e, ok := parseJSONString(raw)
		if !ok || !isObj(e) {
			continue
		}
		si, isNum := get(e, "step_index").(float64)
		if !isNum || si < 0 {
			continue
		}
		parsed = append(parsed, entry{step: si, obj: e})
	}
	floor := math.Inf(1)
	keep := make([]bool, len(parsed))
	for i := len(parsed) - 1; i >= 0; i-- {
		keep[i] = parsed[i].step < floor
		floor = min(floor, parsed[i].step)
	}

	byID := map[string]*PendingSubagent{}
	var order []string
	upsert := func(id string, at float64) {
		if id == "" {
			return
		}
		if existing, ok := byID[id]; ok {
			existing.LaunchedAtMS = at
			return
		}
		byID[id] = &PendingSubagent{Kind: "agy", AgentID: id, LaunchedAtMS: at}
		order = append(order, id)
	}
	remove := func(id string) {
		if _, ok := byID[id]; !ok {
			return
		}
		delete(byID, id)
		for i, k := range order {
			if k == id {
				order = append(order[:i], order[i+1:]...)
				break
			}
		}
	}
	clearAll := func() {
		byID = map[string]*PendingSubagent{}
		order = nil
	}

	// The agent that launched this session wrote its first message: a report
	// to it ends the work, nothing is waited for.
	parent := ""

	var waiting []agyPendingCall
	for i, item := range parsed {
		if !keep[i] {
			continue
		}
		e := item.obj
		at := timestampMS(get(e, "created_at"), fallbackMS)
		switch get(e, "type") {
		case "PLANNER_RESPONSE":
			waiting = nil
			calls, _ := get(e, "tool_calls").([]any)
			for _, c := range calls {
				name, _ := get(c, "name").(string)
				args := get(c, "args")
				pc := agyPendingCall{name: name}
				switch name {
				// Each argument is JSON text (agyArg): a recipient read with
				// its quotes was an agent no message ever answered for, and
				// the chat said Working for half an hour (Discord: eon lee).
				case "send_message":
					pc.recipient, _ = agyArg(get(args, "Recipient")).(string)
				case "manage_subagents":
					pc.action, _ = agyArg(get(args, "Action")).(string)
					if list, ok := agyArg(get(args, "ConversationIds")).([]any); ok {
						for _, x := range list {
							if s, ok := x.(string); ok && s != "" {
								pc.killIDs = append(pc.killIDs, s)
							}
						}
					}
				}
				waiting = append(waiting, pc)
			}
		case "GENERIC":
			if len(waiting) == 0 {
				continue
			}
			pc := waiting[0]
			waiting = waiting[1:]
			if get(e, "status") == "ERROR" {
				continue
			}
			content, _ := get(e, "content").(string)
			switch pc.name {
			case "invoke_subagent":
				if cid := extractAgyConversationID(content); cid != "" {
					upsert(cid, at)
				}
			case "send_message":
				if pc.recipient != parent {
					upsert(pc.recipient, at)
				}
			case "manage_subagents":
				if pc.action == "kill_all" {
					clearAll()
				} else if pc.action == "kill" {
					for _, id := range pc.killIDs {
						remove(id)
					}
				}
			}
		case "SYSTEM_MESSAGE":
			content, _ := get(e, "content").(string)
			if content == "" {
				continue
			}
			if strings.Contains(content, agyRestarted) {
				clearAll()
				continue
			}
			for _, m := range agyMessage.FindAllStringSubmatch(content, -1) {
				remove(m[2])
				if item.step == 0 && m[2] != "system" {
					parent = m[2]
				}
			}
			for _, m := range agyIdle.FindAllStringSubmatch(content, -1) {
				for _, id := range slices.Clone(order) {
					if strings.Contains(m[1], id) {
						remove(id)
					}
				}
			}
		}
	}

	out := make([]PendingSubagent, 0, len(order))
	for _, id := range order {
		if p := byID[id]; p != nil {
			out = append(out, *p)
		}
	}
	return out
}

func extractAgyConversationID(content string) string {
	if m := reAgyConvIDJSON.FindStringSubmatch(content); m != nil {
		return m[1]
	}
	if m := reAgyConvIDText.FindStringSubmatch(content); m != nil {
		return m[1]
	}
	return ""
}

// ---- Codex ----

type codexCallKind struct {
	kind    string // "spawn" | "send" | "wait" | "close"
	agentID string
}

func parseCodexPendingSubagents(lines []string, fallbackMS float64) []PendingSubagent {
	calls := map[string]codexCallKind{}
	byID := map[string]*PendingSubagent{}
	var order []string
	upsert := func(id, callID string, at float64) {
		if id == "" {
			return
		}
		if existing, ok := byID[id]; ok {
			existing.LaunchedAtMS = at
			if callID != "" {
				existing.CallID = callID
			}
			return
		}
		byID[id] = &PendingSubagent{Kind: "codex", CallID: callID, AgentID: id, LaunchedAtMS: at}
		order = append(order, id)
	}
	remove := func(id string) {
		if _, ok := byID[id]; !ok {
			return
		}
		delete(byID, id)
		for i, k := range order {
			if k == id {
				order = append(order[:i], order[i+1:]...)
				break
			}
		}
	}

	for _, raw := range lines {
		if !strings.Contains(raw, `"response_item"`) {
			continue
		}
		if !strings.Contains(raw, "spawn_agent") && !strings.Contains(raw, "close_agent") &&
			!strings.Contains(raw, "send_input") && !strings.Contains(raw, "wait") &&
			!strings.Contains(raw, "subagent_notification") && !strings.Contains(raw, `"function_call_output"`) &&
			!strings.Contains(raw, `"custom_tool_call_output"`) {
			continue
		}
		e, ok := parseJSONString(raw)
		if !ok || !is(e, "type", "response_item") {
			continue
		}
		pl := get(e, "payload")
		if !isObj(pl) {
			continue
		}
		at := timestampMS(get(e, "timestamp"), fallbackMS)
		ptype, _ := get(pl, "type").(string)
		switch ptype {
		case "function_call", "custom_tool_call":
			name, _ := get(pl, "name").(string)
			callID, _ := get(pl, "call_id").(string)
			args := codexParseCallArgs(pl)
			switch name {
			case "spawn_agent":
				if callID != "" {
					calls[callID] = codexCallKind{kind: "spawn"}
				}
			case "close_agent":
				aid := codexAgentIDFromObj(args)
				if aid != "" {
					remove(aid)
				}
				if callID != "" {
					calls[callID] = codexCallKind{kind: "close", agentID: aid}
				}
			case "send_input":
				if callID != "" {
					calls[callID] = codexCallKind{kind: "send", agentID: codexAgentIDFromObj(args)}
				}
			case "wait", "wait_agent":
				if callID != "" {
					calls[callID] = codexCallKind{kind: "wait"}
				}
			}
		case "function_call_output", "custom_tool_call_output":
			callID, _ := get(pl, "call_id").(string)
			ck, ok := calls[callID]
			if !ok {
				continue
			}
			outStr := codexOutputText(get(pl, "output"))
			switch ck.kind {
			case "spawn":
				if v, ok := parseJSONString(outStr); ok {
					if aid := codexAgentIDFromObj(v); aid != "" {
						upsert(aid, callID, at)
					}
				}
			case "send":
				if ck.agentID != "" && !strings.Contains(strings.ToLower(outStr), `"error"`) {
					upsert(ck.agentID, callID, at)
				}
			case "close":
				if ck.agentID != "" {
					remove(ck.agentID)
				}
			case "wait":
				if v, ok := parseJSONString(outStr); ok {
					if statusMap, ok := get(v, "status").(interface{ Keys() []string }); ok {
						for _, aid := range statusMap.Keys() {
							if codexStatusTerminal(get(statusMap, aid)) {
								remove(aid)
							}
						}
					}
				}
			}
		case "message":
			if !is(pl, "role", "user") {
				continue
			}
			blocks, _ := get(pl, "content").([]any)
			text := codexText(blocks)
			if !strings.Contains(text, "<subagent_notification>") {
				continue
			}
			for _, m := range reCodexSubagentNotif.FindAllStringSubmatch(text, -1) {
				v, ok := parseJSONString(trim(m[1]))
				if !ok {
					continue
				}
				aid := codexAgentIDFromObj(v)
				if aid != "" && codexStatusTerminal(get(v, "status")) {
					remove(aid)
				}
			}
		}
	}

	out := make([]PendingSubagent, 0, len(order))
	for _, id := range order {
		if p := byID[id]; p != nil {
			out = append(out, *p)
		}
	}
	return out
}

func codexParseCallArgs(pl any) any {
	raw, _ := get(pl, "arguments").(string)
	if raw == "" {
		raw, _ = get(pl, "input").(string)
	}
	if raw == "" {
		return nil
	}
	v, ok := parseJSONString(raw)
	if !ok {
		return nil
	}
	return v
}

func codexAgentIDFromObj(v any) string {
	for _, k := range []string{"agent_id", "thread_id", "id"} {
		if s, ok := get(v, k).(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func codexOutputText(raw any) string {
	if s, ok := raw.(string); ok {
		return s
	}
	if blocks, ok := raw.([]any); ok {
		return codexText(blocks)
	}
	return ""
}

func codexStatusTerminal(st any) bool {
	switch s := st.(type) {
	case string:
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "completed", "done", "errored", "error", "failed", "shutdown", "interrupted", "not_found", "cancelled", "canceled":
			return true
		}
	case *jsonx.Object:
		if s != nil {
			for _, k := range []string{"completed", "errored", "failed", "shutdown", "interrupted", "not_found"} {
				if s.Has(k) {
					return true
				}
			}
		}
	}
	return false
}

// ---- Liveness check ----

// HasLivePendingSubagents reports whether at least one pending subagent in
// pending is still alive at nowMS, consulting sidecar meta/transcript files
// where present and bounding all entries by SubagentStale (30 min) so orphaned
// or killed subagents never pin a session in Working forever.
func HasLivePendingSubagents(agent, sessionFile string, pending []PendingSubagent, nowMS float64, opts SubagentCheckOpts) bool {
	if len(pending) == 0 {
		return false
	}

	// Lazily load Claude's <session>/subagents/ directory once per check.
	type claudeMeta struct {
		finished bool
		file     string
	}
	var (
		claudeLoaded bool
		claudeDirOK  bool
		claudeByUse  map[string]claudeMeta
		claudeByID   map[string]claudeMeta
		claudeDir    string
	)
	loadClaudeDir := func() {
		if claudeLoaded {
			return
		}
		claudeLoaded = true
		if sessionFile == "" {
			return
		}
		claudeDir = subagentsDir(sessionFile)
		entries, err := os.ReadDir(claudeDir)
		if err != nil {
			return
		}
		claudeDirOK = true
		claudeByUse = map[string]claudeMeta{}
		claudeByID = map[string]claudeMeta{}
		for _, ent := range entries {
			name := ent.Name()
			if !strings.HasSuffix(name, ".meta.json") {
				continue
			}
			m, ok := readMeta(filepath.Join(claudeDir, name))
			if !ok {
				continue
			}
			stem := strings.TrimSuffix(name, ".meta.json")
			cm := claudeMeta{
				finished: get(m, "finished") == true,
				file:     filepath.Join(claudeDir, stem+".jsonl"),
			}
			if id, ok := get(m, "toolUseId").(string); ok && id != "" {
				claudeByUse[id] = cm
			}
			if aid := strings.TrimPrefix(stem, "agent-"); aid != "" {
				claudeByID[aid] = cm
			}
		}
	}

	withinGrace := func(launchedMS float64) bool {
		if launchedMS <= 0 {
			return false
		}
		delta := nowMS - launchedMS
		return delta >= -5*60_000 && delta < subagentLaunchGraceMS
	}
	withinStale := func(atMS float64) bool {
		if atMS <= 0 {
			return false
		}
		return nowMS-atMS <= subagentStaleMS
	}

	for _, p := range pending {
		switch p.Kind {
		case "claude_bg":
			loadClaudeDir()
			if cm, ok := claudeByUse[p.CallID]; ok {
				if cm.finished {
					continue
				}
				if st, err := os.Stat(cm.file); err == nil {
					if withinStale(float64(st.ModTime().UnixNano()) / 1e6) {
						return true
					}
					continue
				}
				if withinGrace(p.LaunchedAtMS) {
					return true
				}
				continue
			}
			if p.AgentID != "" {
				if cm, ok := claudeByID[p.AgentID]; ok {
					if cm.finished {
						continue
					}
					if st, err := os.Stat(cm.file); err == nil {
						if withinStale(float64(st.ModTime().UnixNano()) / 1e6) {
							return true
						}
						continue
					}
					if withinGrace(p.LaunchedAtMS) {
						return true
					}
					continue
				}
				if claudeDirOK {
					candidate := filepath.Join(claudeDir, "agent-"+p.AgentID+".jsonl")
					if st, err := os.Stat(candidate); err == nil {
						if withinStale(float64(st.ModTime().UnixNano()) / 1e6) {
							return true
						}
						continue
					}
				}
			}
			if claudeDirOK {
				// subagents/ directory exists on disk, so a missing meta/jsonl
				// only counts as alive during the initial launch grace window.
				if withinGrace(p.LaunchedAtMS) {
					return true
				}
				continue
			}
			// No subagents/ directory exists yet: bounded by SubagentStale.
			if withinStale(p.LaunchedAtMS) {
				return true
			}

		case "claude_teammate":
			if withinStale(p.LaunchedAtMS) {
				return true
			}

		case "pi":
			if p.SessionFile != "" {
				if st, err := os.Stat(p.SessionFile); err == nil {
					if withinStale(float64(st.ModTime().UnixNano()) / 1e6) {
						return true
					}
					continue
				}
				if withinGrace(p.LaunchedAtMS) {
					return true
				}
				continue
			}
			if withinStale(p.LaunchedAtMS) {
				return true
			}

		case "agy":
			if p.AgentID != "" && opts.AgyDirs != nil {
				if subFile := FindAgyTranscript(p.AgentID, opts.AgyDirs()); subFile != "" {
					if st, err := os.Stat(subFile); err == nil {
						if !withinStale(float64(st.ModTime().UnixNano()) / 1e6) {
							continue
						}
						if opts.IsSubagentTranscriptDone != nil && opts.IsSubagentTranscriptDone(Agy, subFile) {
							continue
						}
						return true
					}
				}
			}
			if withinStale(p.LaunchedAtMS) {
				return true
			}

		case "codex":
			if p.AgentID != "" && opts.CodexHomes != nil {
				if subFile := FindCodexTranscript(p.AgentID, opts.CodexHomes()); subFile != "" {
					if st, err := os.Stat(subFile); err == nil {
						if !withinStale(float64(st.ModTime().UnixNano()) / 1e6) {
							continue
						}
						if opts.IsSubagentTranscriptDone != nil && opts.IsSubagentTranscriptDone(Codex, subFile) {
							continue
						}
						return true
					}
				}
			}
			if withinStale(p.LaunchedAtMS) {
				return true
			}
		}
	}
	return false
}
