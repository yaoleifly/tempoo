package skills

// go-bridge(turnskills): which skills a turn lists in <available_skills>
// and the text prepareTurnRequest appends for them (electron/turn-skills.ts).
// Node POSTs TurnRequest to TurnPath and gets {"result": TurnResult}, or
// {"fallback": reason} where Go does not pick the way Node would (its skill
// list differs from Node's cache, a remote workspace, a value Node iterates
// in its own way).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	TurnPath = "/__alma_go/turn/skills"
	TurnEnv  = "ALMA_GO_TURN_SKILLS_URL"
)

// TurnChildEnv points the Node child at TurnPath; ALMA_NODE_TURN_SKILLS=1
// keeps it in Node.
func TurnChildEnv(env []string, url string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, TurnEnv+"=") {
			out = append(out, kv)
		}
	}
	if os.Getenv("ALMA_NODE_TURN_SKILLS") != "1" {
		out = append(out, TurnEnv+"="+url)
	}
	return out
}

// TurnRequest is the bridge body.
type TurnRequest struct {
	ThreadID      string `json:"threadId"`
	WorkspacePath string `json:"workspacePath"`
	// HasThread: the thread row exists (currentThread).
	HasThread bool `json:"hasThread"`
	// Auto is useAutoSkillSelection.
	Auto bool `json:"auto"`
	// AnalysisSkillIDs is skillAnalysisResult?.skillIds (null: none).
	AnalysisSkillIDs []any `json:"analysisSkillIds"`
	// Presentation is shouldEnablePresentationSkill.
	Presentation bool `json:"presentation"`
	// ThreadSkillIDs is the thread's explicit selection, as stored.
	ThreadSkillIDs any `json:"threadSkillIds"`
	// DefaultSkillSelection is settings.chat.defaultSkillSelection ("auto",
	// "none"), for a thread that never chose (skillsChosenOff).
	DefaultSkillSelection string `json:"defaultSkillSelection"`
	// HideOtherSkills is settings.chat.listUnpickedSkills === false: auto
	// mode lists only its picks (no <other_skills>).
	HideOtherSkills bool `json:"hideOtherSkills"`
	// Allow is getSkillAllowList (lowercased names; null: unrestricted).
	Allow        []string `json:"allow"`
	ForceNoTools bool     `json:"forceNoTools"`
	ACP          bool     `json:"acp"`
	// EnabledIDs and UnofferedIDs are Node's cache: the enabled skills it
	// offers, and those an offer gate holds back (herdr absent).
	EnabledIDs   []string `json:"enabledIds"`
	UnofferedIDs []string `json:"unofferedIds"`
}

// TurnResult is what Node applies.
type TurnResult struct {
	SkillIDs []string `json:"skillIds"`
	// Prompt is appended to the system prompt ("" for none).
	Prompt string `json:"prompt"`
	// Picked is auto mode's <available_skills> of the picks, for the turn's
	// context: a thread's picks grow, and in the system prompt each new one
	// had the whole history billed again (Discord: xinmm). An ACP agent's
	// come here too, each with its path (postmortem 727). "" for none.
	Picked string `json:"picked"`
	// Names are the injected skills, for the log.
	Names []string `json:"names"`
	// AlwaysInject are the always-inject skill names, for the log.
	AlwaysInject []string `json:"alwaysInject"`
	// RequiredTools: Bash, Skill and each skill's allowed-tools (only
	// when SkillIDs is not empty, or auto mode lists <other_skills>).
	RequiredTools []string `json:"requiredTools"`
	// AutoRequiredTools are the tools in RequiredTools introduced solely by
	// auto-selected skills (not always-inject, group-chat, presentation, or
	// explicit selection). Omitted when empty.
	AutoRequiredTools []string `json:"autoRequiredTools,omitempty"`
	// PickedRequiredTools is the subset of AutoRequiredTools required by
	// this turn's newly auto-selected skills (AnalysisSkillIDs). Omitted when empty.
	PickedRequiredTools []string `json:"pickedRequiredTools,omitempty"`
}

var errTurnNode = errors.New("turnskills: node")

const acpSkillsText = "\n\nThere is no Skill tool here. To use a skill from <available_skills>, read the SKILL.md file at the path listed for it and follow its instructions. Use exactly that file: do not search the disk for a skill by name, since other skills with the same name (e.g. under ~/.agents/skills) are different and do not apply."

var groupSkills = []string{"telegram", "send-file", "web-search", "web-fetch", "selfie", "image-gen"}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// sameEnabled: Go's enabled skills are Node's offered ones plus those it
// holds back.
func sameEnabled(all []*jsonx.Object, req TurnRequest) bool {
	want := map[string]bool{}
	for _, id := range req.EnabledIDs {
		want[id] = true
	}
	for _, id := range req.UnofferedIDs {
		want[id] = true
	}
	n := 0
	for _, sk := range all {
		if sk.Val("enabled") != true {
			continue
		}
		id, _ := sk.Val("id").(string)
		if !want[id] {
			return false
		}
		n++
	}
	return n == len(want)
}

// earlierPicks are the autoSelectedSkills of the thread's messages, in
// timestamp order, that are still offered.
func earlierPicks(ctx context.Context, db *sql.DB, threadID string, offered func(string) bool) ([]string, error) {
	rows, err := db.QueryContext(ctx, `select "id", "metadata" from "chat_messages" where "chat_messages"."thread_id" = ? order by "chat_messages"."timestamp" asc`, threadID)
	if err != nil {
		return nil, errTurnNode
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id, meta any
		if err := rows.Scan(&id, &meta); err != nil {
			return nil, errTurnNode
		}
		var raw []byte
		switch m := meta.(type) {
		case nil:
			continue
		case string:
			raw = []byte(m)
		case []byte:
			raw = m
		default:
			return nil, errTurnNode
		}
		v, err := jsonx.Parse(raw)
		if err != nil {
			return nil, errTurnNode // drizzle's JSON.parse throws
		}
		o, ok := v.(*jsonx.Object)
		if !ok {
			continue
		}
		picks := o.Val("autoSelectedSkills")
		if !jsonx.Truthy(picks) {
			continue
		}
		switch l := picks.(type) {
		case string:
			continue // a string iterates its characters: never an id
		case []any:
			for _, e := range l {
				if s, ok := e.(string); ok && offered(s) {
					out = append(out, s)
				}
			}
		default:
			return nil, errTurnNode // for…of throws
		}
	}
	if rows.Err() != nil {
		return nil, errTurnNode
	}
	return out, nil
}

func groupChat(ctx context.Context, db *sql.DB, threadID string) (bool, error) {
	var chat sql.NullString
	err := db.QueryRowContext(ctx, `SELECT external_chat_id FROM channel_mappings WHERE thread_id = ? AND is_active = 1 LIMIT 1`, threadID).Scan(&chat)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, errTurnNode
	}
	return chat.Valid && strings.HasPrefix(chat.String, "-"), nil
}

func appendNew(l []string, id string) []string {
	for _, x := range l {
		if x == id {
			return l
		}
	}
	return append(l, id)
}

func stringIDs(v []any) ([]string, bool) {
	out := make([]string, 0, len(v))
	for _, e := range v {
		s, ok := e.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// Turn picks the turn's skills. The caller holds s.mu.
func (s *Service) turn(ctx context.Context, db *sql.DB, req TurnRequest) (TurnResult, error) {
	ws := wsKey{}
	if req.WorkspacePath != "" {
		ws = wsKey{kind: 2, s: req.WorkspacePath}
	}
	all, err := s.load(ctx, db, ws, false)
	if err == nil && !sameEnabled(all, req) {
		all, err = s.load(ctx, db, ws, true)
	}
	if err != nil || !sameEnabled(all, req) {
		return TurnResult{}, errTurnNode
	}
	held := map[string]bool{}
	for _, id := range req.UnofferedIDs {
		held[id] = true
	}
	sorted := s.sorted()
	var allow map[string]bool
	if req.Allow != nil {
		allow = map[string]bool{}
		for _, n := range req.Allow {
			allow[n] = true
		}
	}
	name := func(sk *jsonx.Object) (string, bool) {
		n, _ := sk.Val("name").(string)
		if allow != nil && !isASCII(n) {
			return "", false // String#toLowerCase is not strings.ToLower everywhere
		}
		return n, true
	}
	isOffered := func(sk *jsonx.Object) bool {
		id, _ := sk.Val("id").(string)
		return sk.Val("enabled") == true && !held[id]
	}

	var ids []string
	var enabled []*jsonx.Object
	eagerIDs := map[string]bool{}
	currentIDs := map[string]bool{}
	if req.Auto {
		for _, sk := range sorted {
			if !isOffered(sk) {
				continue
			}
			n, ok := name(sk)
			if !ok {
				return TurnResult{}, errTurnNode
			}
			if allow == nil || allow[strings.ToLower(n)] {
				enabled = append(enabled, sk)
			}
		}
		enabledID := map[string]bool{}
		for _, sk := range enabled {
			id, _ := sk.Val("id").(string)
			enabledID[id] = true
		}
		earlier, err := earlierPicks(ctx, db, req.ThreadID, func(id string) bool { return enabledID[id] })
		if err != nil {
			return TurnResult{}, err
		}
		current, ok := stringIDs(req.AnalysisSkillIDs)
		if !ok {
			return TurnResult{}, errTurnNode
		}
		for _, id := range current {
			currentIDs[id] = true
		}
		for _, id := range append(earlier, current...) {
			ids = appendNew(ids, id)
		}
		if req.HasThread {
			group, err := groupChat(ctx, db, req.ThreadID)
			if err != nil {
				return TurnResult{}, err
			}
			if group {
				for _, want := range groupSkills {
					for _, sk := range enabled {
						if sk.Val("name") == want {
							id, _ := sk.Val("id").(string)
							eagerIDs[id] = true
							ids = appendNew(ids, id)
							break
						}
					}
				}
			}
		}
		if req.Presentation {
			for _, sk := range enabled {
				n, _ := sk.Val("name").(string)
				if !isASCII(n) {
					return TurnResult{}, errTurnNode
				}
				if strings.ToLower(n) == "presentations" {
					id, _ := sk.Val("id").(string)
					eagerIDs[id] = true
					ids = appendNew(ids, id)
					break
				}
			}
		}
	} else if l, ok := req.ThreadSkillIDs.([]any); ok && len(l) > 0 {
		sl, ok := stringIDs(l)
		if !ok {
			return TurnResult{}, errTurnNode
		}
		ids = sl // as stored, duplicates included
	}

	if allow != nil {
		kept := ids[:0:0]
		for _, id := range ids {
			sk := s.byID[id]
			if sk == nil {
				continue
			}
			n, ok := name(sk)
			if !ok {
				return TurnResult{}, errTurnNode
			}
			if allow[strings.ToLower(n)] {
				kept = append(kept, id)
			}
		}
		ids = kept
	}

	res := TurnResult{}
	// A chat whose skills the user turned off gets none, the always-inject
	// ones included: image-gen is always-inject, so "Generate an SVG of a
	// pelican" with every skill cleared still listed it and let Skill load
	// it (Discord: Lifesign).
	off := !req.Auto && skillsChosenOff(req.ThreadSkillIDs, req.DefaultSkillSelection)
	var always []string
	for _, sk := range sorted {
		if !off && isOffered(sk) && jsonx.Truthy(sk.Val("alwaysInject")) {
			id, _ := sk.Val("id").(string)
			eagerIDs[id] = true
			ids = appendNew(ids, id)
			always = appendNew(always, id)
			n, _ := sk.Val("name").(string)
			res.AlwaysInject = append(res.AlwaysInject, n)
		}
	}
	if req.ForceNoTools {
		ids = nil
	}
	res.SkillIDs = ids
	if res.SkillIDs == nil {
		res.SkillIDs = []string{}
	}
	if len(ids) == 0 {
		// Auto mode with no always-inject skills enabled and no picks yet:
		// still emit <other_skills> and the baseline Bash/Skill tools on turn 1
		// so the first auto-picked skill on a later turn does not mutate the
		// system prompt or tool list and drop the prompt cache.
		if req.Auto && !req.ForceNoTools && len(enabled) > 0 {
			other := otherSkillsText(req, enabled, nil, isOffered)
			if other != "" || req.ACP {
				res.Prompt = other
				if req.ACP {
					res.Prompt += acpSkillsText
				}
			}
			res.RequiredTools = []string{"Bash", "Skill"}
		}
		return res, nil
	}

	listed := func(l []string) string {
		var lines []string
		for _, id := range l {
			if sk := s.byID[id]; sk != nil && isOffered(sk) {
				lines = append(lines, skillLine(sk, req.ACP))
			}
		}
		if len(lines) == 0 {
			return ""
		}
		return "<available_skills>\n" + strings.Join(lines, "\n") + "\n</available_skills>"
	}
	inPrompt := ids
	if req.Auto {
		inPrompt = always
		var picks []string
		for _, id := range ids {
			if !slices.Contains(always, id) {
				picks = append(picks, id)
			}
		}
		res.Picked = listed(picks)
	}
	head := listed(inPrompt)
	other := otherSkillsText(req, enabled, inPrompt, isOffered)
	if head != "" || res.Picked != "" || other != "" {
		if head != "" {
			res.Prompt = "\n\n" + head
		}
		res.Prompt += other
		if req.ACP {
			res.Prompt += acpSkillsText
		}
		if head != "" || res.Picked != "" {
			for _, id := range ids {
				if sk := s.byID[id]; sk != nil && isOffered(sk) {
					n, _ := sk.Val("name").(string)
					res.Names = append(res.Names, n)
				}
			}
		}
	} else if req.Auto && !req.ForceNoTools && req.ACP && len(enabled) > 0 {
		res.Prompt = acpSkillsText
	}

	res.RequiredTools = []string{"Bash", "Skill"}
	eagerTools := map[string]bool{"Bash": true, "Skill": true}
	currentAllowed := map[string]bool{}
	for _, id := range ids {
		sk := s.byID[id]
		if sk == nil {
			continue
		}
		v, has := sk.Get("allowedTools")
		if !has || !jsonx.Truthy(v) {
			continue
		}
		l, ok := v.([]any)
		if !ok {
			return TurnResult{}, errTurnNode // for…of over a string or a throw
		}
		tools, ok := stringIDs(l)
		if !ok {
			return TurnResult{}, errTurnNode
		}
		isEager := !req.Auto || eagerIDs[id]
		isCurrent := req.Auto && currentIDs[id]
		for _, t := range tools {
			res.RequiredTools = appendNew(res.RequiredTools, t)
			if isEager {
				eagerTools[t] = true
			}
			if isCurrent {
				currentAllowed[t] = true
			}
		}
	}
	if req.Auto {
		for _, t := range res.RequiredTools {
			if !eagerTools[t] {
				res.AutoRequiredTools = append(res.AutoRequiredTools, t)
				if currentAllowed[t] {
					res.PickedRequiredTools = append(res.PickedRequiredTools, t)
				}
			}
		}
	}
	return res, nil
}

// skillLine is buildSkillsContext's line for one skill.
func skillLine(sk *jsonx.Object, acp bool) string {
	n, _ := sk.Val("name").(string)
	d, _ := sk.Val("description").(string)
	line := `- "` + n + `": ` + d
	if acp {
		p, _ := sk.Val("path").(string)
		line += " (read: " + filepath.Join(p, "SKILL.md") + ")"
	}
	return line
}

const (
	otherSkillsIntro    = "Also installed and enabled: whenever the task, or a step of it, needs one of these (also when the way you are trying does not work), load it with the Skill tool by name."
	otherSkillsIntroACP = "Also installed and enabled: whenever the task, or a step of it, needs one of these (also when the way you are trying does not work), read the SKILL.md at the path listed for it."
)

// otherSkillsText is turn-skills.ts's: under auto selection the enabled
// skills the prompt's <available_skills> does not list (ids; all but the
// always-inject ones, whatever is picked) follow it, each with the first line
// of its description cut to 90 characters, so one the tool model missed can
// still be loaded (Discord: Appl). Names alone did not say what a skill was
// for, so a task that needed one halfway through never reached for it until
// the user named it (Discord: fan).
func otherSkillsText(req TurnRequest, enabled []*jsonx.Object, ids []string, offered func(*jsonx.Object) bool) string {
	if !req.Auto || req.ForceNoTools || req.HideOtherSkills {
		return ""
	}
	listed := map[string]bool{}
	for _, id := range ids {
		listed[id] = true
	}
	var lines []string
	for _, sk := range enabled {
		id, _ := sk.Val("id").(string)
		if listed[id] || !offered(sk) {
			continue
		}
		n, _ := sk.Val("name").(string)
		line := `- "` + n + `"`
		if d := briefDescription(sk.Val("description")); d != "" {
			line += ": " + d
		}
		if req.ACP {
			p, _ := sk.Val("path").(string)
			line += " (read: " + filepath.Join(p, "SKILL.md") + ")"
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return ""
	}
	intro := otherSkillsIntro
	if req.ACP {
		intro = otherSkillsIntroACP
	}
	return "\n\n<other_skills>\n" + intro + "\n" + strings.Join(lines, "\n") + "\n</other_skills>"
}

// briefDescription is briefSkillDescription (electron/skills/skillsManager.ts):
// the first non-empty line, whitespace collapsed, at most 90 code points
// (89 and an ellipsis).
func briefDescription(v any) string {
	d, _ := v.(string)
	line := ""
	for _, l := range strings.Split(d, "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			line = l
			break
		}
	}
	if r := []rune(line); len(r) > 90 {
		return strings.TrimRightFunc(string(r[:89]), unicode.IsSpace) + "…"
	}
	return line
}

// skillsChosenOff is turn-skill-gate.ts's: the thread's own choice is "no
// skills" — an empty selection, or none stored and the default "none".
func skillsChosenOff(threadSkillIDs any, defaultSelection string) bool {
	if l, ok := threadSkillIDs.([]any); ok {
		return len(l) == 0
	}
	return threadSkillIDs == nil && defaultSelection == "none"
}

// ServeTurn is the bridge.
func (s *Service) ServeTurn(w http.ResponseWriter, r *http.Request) {
	var req TurnRequest
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err == nil {
		err = json.Unmarshal(raw, &req)
	}
	if err != nil {
		http.Error(w, `{"error":"bad turn skills request"}`, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	res, err := func() (TurnResult, error) {
		db := s.db()
		if db == nil {
			return TurnResult{}, errTurnNode
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.turn(r.Context(), db, req)
	}()
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]string{"fallback": errTurnNode.Error()})
		return
	}
	// Node's own reading always answers arrays; a nil slice would be null,
	// and Node reads .length off each list.
	for _, l := range []*[]string{&res.SkillIDs, &res.Names, &res.AlwaysInject, &res.RequiredTools} {
		if *l == nil {
			*l = []string{}
		}
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{"result": res})
}

// SubagentContext is agentExecutor.ts executeAgent's
// skillsManager.buildSkillsContext() for a Task subagent: the enabled,
// offered skills' "- "name": description" lines in getAllSkills order.
// enabledIDs and unofferedIDs are Node's cache (offerSplit); Go's own list
// must match them id for id and in order, or the text is Node's
// (errTurnNode).
func (s *Service) SubagentContext(ctx context.Context, workspacePath string, enabledIDs, unofferedIDs []string) (string, error) {
	if len(enabledIDs) == 0 {
		return "", nil // getEnabledSkills() is empty: no block
	}
	db := s.db()
	if db == nil {
		return "", errTurnNode
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ws := wsKey{}
	if workspacePath != "" {
		ws = wsKey{kind: 2, s: workspacePath}
	}
	req := TurnRequest{EnabledIDs: enabledIDs, UnofferedIDs: unofferedIDs}
	held := map[string]bool{}
	for _, id := range unofferedIDs {
		held[id] = true
	}
	same := func() bool {
		if !sameEnabled(s.sorted(), req) {
			return false
		}
		i := 0
		for _, sk := range s.sorted() {
			id, _ := sk.Val("id").(string)
			if sk.Val("enabled") != true || held[id] {
				continue
			}
			if i >= len(enabledIDs) || enabledIDs[i] != id {
				return false
			}
			i++
		}
		return i == len(enabledIDs)
	}
	_, err := s.load(ctx, db, ws, false)
	if err == nil && !same() {
		_, err = s.load(ctx, db, ws, true)
	}
	if err != nil || !same() {
		return "", errTurnNode
	}
	lines := make([]string, 0, len(enabledIDs))
	for _, id := range enabledIDs {
		sk := s.byID[id]
		n, ok1 := sk.Val("name").(string)
		d, ok2 := sk.Val("description").(string)
		if !ok1 || !ok2 {
			return "", errTurnNode // `${skill.description}` of a non-string
		}
		lines = append(lines, `- "`+n+`": `+d)
	}
	return strings.Join(lines, "\n"), nil
}
