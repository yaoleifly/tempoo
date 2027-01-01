package server

// G7 part 6c(b), group 1 (turnprep/body.go): the turn_prompt bodies of a
// send Go's entry took, built from the entry frame and Go's state and
// compared with the ones Node's prepare sent.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/plugins"
	"github.com/yetone/alma/server-go/internal/pluginspath"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/settings"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/toolmodel"
	"github.com/yetone/alma/server-go/internal/turnprep"
	"github.com/yetone/alma/server-go/internal/turnprompt"
	"github.com/yetone/alma/server-go/internal/turnrefs"
	"github.com/yetone/alma/server-go/internal/turns"
	"github.com/yetone/alma/server-go/internal/winshell"
	"github.com/yetone/alma/server-go/internal/workspaces"
)

// enteredSendTTL bounds how long an entered send waits for its
// turn_prompt (savedUserTTL's bound).
const enteredSendTTL = 2 * time.Minute

type enteredSend struct {
	send turnprep.EnteredSend
	at   time.Time
}

// enteredSends is the last claimed send of each thread that Go's entry
// took. A claimed send that stays in Node clears its thread's: that
// send's prepare is not the entered one's.
type enteredSends struct {
	mu sync.Mutex
	m  map[string]enteredSend
	// taken is each thread's last send take answered, for a retry
	// attempt of it (retake).
	taken map[string]enteredSend
}

// note is threads.Service.OnEntry.
func (e *enteredSends) note(threadID string, frame []byte, entered bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.taken, threadID) // a later send: no retry of the last goes on
	if !entered {
		delete(e.m, threadID)
		return
	}
	var f struct {
		Data struct {
			Model        string          `json:"model"`
			Effort       json.RawMessage `json:"reasoningEffort"`
			Tools        json.RawMessage `json:"tools"`
			EnabledMCP   json.RawMessage `json:"enabledMCPServerIds"`
			User         json.RawMessage `json:"userMessage"`
			Source       json.RawMessage `json:"source"`
			UserMeta     json.RawMessage `json:"userMessageMetadata"`
			RetryOf      json.RawMessage `json:"retryOfMessageId"`
			Replace      json.RawMessage `json:"replaceMessageId"`
			Regenerate   json.RawMessage `json:"regenerate"`
			Ephemeral    json.RawMessage `json:"ephemeralContext"`
			FastMode     json.RawMessage `json:"fastMode"`
			BotID        json.RawMessage `json:"botId"`
			RoomThreadID json.RawMessage `json:"roomThreadId"`
			StandIn      json.RawMessage `json:"standInModel"`
		} `json:"data"`
	}
	if json.Unmarshal(frame, &f) != nil {
		delete(e.m, threadID)
		return
	}
	raw := func(b json.RawMessage) any {
		if len(b) > 0 {
			if v, err := jsonx.Parse(b); err == nil {
				return v
			}
		}
		return nil
	}
	if e.m == nil {
		e.m = map[string]enteredSend{}
	}
	// Array.isArray(userMessage.parts) && parts.some(p => p?.type === 'text')
	hasText := false
	if um, ok := jsonx.AsObject(raw(f.Data.User)); ok {
		if parts, ok := um.Val("parts").([]any); ok {
			for _, p := range parts {
				if po, ok := jsonx.AsObject(p); ok && po != nil && po.Val("type") == "text" {
					hasText = true
				}
			}
		}
	}
	// G7 (c): opts.source and opts.userMessageMetadata?.cronRunId /
	// cronAttemptId, as the finish answer reads them.
	var facts nodebridge.TurnEnteredFacts
	facts.StandIn = raw(f.Data.StandIn) == true
	if len(f.Data.Source) > 0 {
		facts.Source, facts.HasSource = raw(f.Data.Source), true
	}
	var zone any
	if md, ok := jsonx.AsObject(raw(f.Data.UserMeta)); ok && md != nil {
		facts.CronRunID, facts.HasCronRunID = md.Get("cronRunId")
		facts.CronAttemptID, facts.HasCronAttemptID = md.Get("cronAttemptId")
		zone = md.Val("sentAtTimeZone") // the guide's sourceZone (group 4)
	}
	now := time.Now()
	// G26: a branch send (the idle driver's; G217: an edit with Node up).
	retryOf, _ := raw(f.Data.RetryOf).(string)
	replace, _ := raw(f.Data.Replace).(string)
	// G27 slice 5: a thread send's context (a non-string one stays in
	// Node: idleFrameWhy).
	eph, _ := raw(f.Data.Ephemeral).(string)
	botID, _ := raw(f.Data.BotID).(string)
	roomThreadID, _ := raw(f.Data.RoomThreadID).(string)
	e.m[threadID] = enteredSend{send: turnprep.EnteredSend{Model: f.Data.Model, Effort: raw(f.Data.Effort), ToolKeys: raw(f.Data.Tools),
		EnabledMCP: raw(f.Data.EnabledMCP), HasText: hasText, AtMs: now.UnixMilli(), Facts: facts, SentAtZone: zone,
		RetryOf: retryOf, Replace: replace, Regenerate: raw(f.Data.Regenerate) == true, NoUser: !jsonx.Truthy(raw(f.Data.User)),
		Ephemeral: eph, FastMode: raw(f.Data.FastMode), BotID: botID, RoomThreadID: roomThreadID}, at: now}
}

// take is the thread's entered send, read once: the send's first
// turn_prompt is its own. A later prepare of the thread (a retry attempt,
// a steer's follow-up turn, a channel or cron turn Node starts with no
// client frame) has other inputs, so it gets none.
func (e *enteredSends) take(threadID string) (turnprep.EnteredSend, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.m[threadID]
	delete(e.m, threadID)
	if ok && time.Since(r.at) > enteredSendTTL {
		return turnprep.EnteredSend{}, false
	}
	if ok {
		if e.taken == nil {
			e.taken = map[string]enteredSend{}
		}
		e.taken[threadID] = r
	}
	return r.send, ok
}

// retake is turns.Runner.RetryAttempt: the next attempt Go's retry shell
// asks Node for is the taken send's again (Node's prepareTurnRequest on
// the same turn), going on from st.
func (e *enteredSends) retake(threadID string, st nodebridge.TurnRetryState) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.taken[threadID]
	if !ok {
		return
	}
	r.send.Retry, r.at = &st, time.Now()
	if e.m == nil {
		e.m = map[string]enteredSend{}
	}
	e.m[threadID] = r
}

// retarget replaces the thread's taken send with e (G26: a retry the idle
// driver read as a regenerate): its retry attempts are e's.
func (e *enteredSends) retarget(threadID string, send turnprep.EnteredSend) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if r, ok := e.taken[threadID]; ok {
		r.send = send
		e.taken[threadID] = r
	}
}

// recordKnown captures the message IDs present before attempt 1 ran, once per
// send, so retries only trim trailing unfinished prose written by failed
// attempts of this send.
func (e *enteredSends) recordKnown(threadID string, msgs []*jsonx.Object) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.taken[threadID]
	if !ok || r.send.KnownMessageIDs != nil {
		return
	}
	ids := make(map[string]bool, len(msgs))
	for _, m := range msgs {
		if m == nil {
			continue
		}
		if id, _ := m.Val("id").(string); id != "" {
			ids[id] = true
		}
	}
	r.send.KnownMessageIDs = ids
	e.taken[threadID] = r
}

// bodySections is turnprep.BodyInputs.Sections: the section routes Node's
// process has (a section without its route has no body in Node's frame);
// the history section rides whenever any section does.
func (s *Server) bodySections() map[string]bool {
	on := func(k string) bool { return s.nodeGetenv(k) != "" }
	m := map[string]bool{
		"prompt":  on(turnprompt.Env),
		"project": on(workspaces.TurnProjectEnv),
		"refs":    on(turnrefs.Env),
	}
	m["skills"] = on("ALMA_GO_TURN_SKILLS_URL")
	m["history"] = m["prompt"] || m["project"] || m["refs"] || on("ALMA_GO_TURN_SKILLS_URL") || on("ALMA_GO_TURN_GUIDE_URL") ||
		on("ALMA_GO_TURN_CHANNEL_URL")
	return m
}

// turnPromptBodies compares group 1's bodies with a tagged turn_prompt's
// and answers each that agrees from Go's (in is changed in place).
func (s *Server) turnPromptBodies(threadID string, in *jsonx.Object) {
	if id, _ := in.Val("prepareId").(string); id == "" || !turnprep.Enabled() || !turnprep.BodyPromptInGo() {
		return
	}
	e, ok := s.entered.take(threadID)
	if !ok {
		log.Printf("[GoPrepare] thread %s: body not built in Go (not a send Go entered)", threadID)
		return
	}
	prepareID, _ := in.Val("prepareId").(string)
	s.noteEntered(prepareID, e)
	s.openDB()
	db := s.DB()
	if db == nil {
		log.Printf("[GoPrepare] thread %s: body not built in Go (no database)", threadID)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	e = s.enteredToolSelection(ctx, db, threadID, e) // G248
	b := s.buildPromptBodies(ctx, db, threadID, prepareID, e, in)
	s.prepReqs.Update(prepareID, func(q *turnprep.Request) { q.Drive.Frame("prompt") })
	for _, k := range promptBodyKeys {
		o := turnprep.CompareBody(threadID, k, b.bodies[k], in.Val(k))
		s.prepReqs.Update(prepareID, func(q *turnprep.Request) { q.Drive.Note(o) }) // the dry driver's verdict
		if o.Agrees {
			in.Set(k, b.bodies[k].Value)
		}
	}
}

// promptBodyKeys are the turn_prompt sections Go builds, in the order they
// are compared.
var promptBodyKeys = []string{"prompt", "channel", "project", "refs", "history", "skills"}

// noteEntered keeps the entered send's facts under prepareID.
func (s *Server) noteEntered(prepareID string, e turnprep.EnteredSend) {
	facts := e.Facts
	facts.Model = e.Model
	s.prepReqs.Update(prepareID, func(q *turnprep.Request) {
		q.Entered, q.Retry, q.RetryKnownIDs = &facts, e.Retry, e.KnownMessageIDs
		if e.QuickChat {
			snip := e.QuickSnippet
			q.QuickSnippet = &snip
		}
	})
}

// promptBuild is what groups 1-3 build in Go for an entered send: each
// turn_prompt section's body (promptBodyKeys), and the turn_tools frame's
// inputs (kept under the prepareId for that frame).
type promptBuild struct {
	bodies map[string]turnprep.Body
}

// buildPromptBodies builds an entered send's turn_prompt bodies. node is
// Node's frame, whose borrowed facts (the clock, the activity store, the
// ephemeral context) are checked and used; nil (the idle driver, idledrive.go)
// takes Go's own.
func (s *Server) buildPromptBodies(ctx context.Context, db *sql.DB, threadID, prepareID string, e turnprep.EnteredSend, node *jsonx.Object) promptBuild {
	bi := turnprep.BodyInputs{ThreadID: threadID, Windows: runtime.GOOS == "windows", Sections: s.bodySections(), Activity: false}
	if bi.Windows { // G292: getShellInfo in Go
		bi.WinShell, bi.WinShellWhy = s.winShellFact(ctx, db, winshell.FileExists)
	}
	bi.Workspace = turnWorkspace(ctx, db, threadID)
	bi.CrewCatalog, bi.Headless, bi.Isolated, bi.PromptWhy = s.turnPromptFacts(ctx, db, threadID)
	borrowedWhy := ""
	if node != nil {
		// The clock, the activity store and the ephemeral context are Node's
		// process facts: read in Go and checked against Node's (borrowed.go).
		s.turnBorrowed(ctx, db, threadID, e, node, &bi)
	} else {
		borrowedWhy = s.driveBorrowed(ctx, db, threadID, e, &bi)
	}
	bi.ACP = turnModelIsACP(ctx, db, e.Model)
	perspBotID, ownerName, tagUser := "", "", false
	if !bi.Isolated {
		bp := s.botPromptOverrides(ctx, threadID, e)
		perspBotID, ownerName, tagUser = bp.PerspectiveBotID, bp.OwnerName, bp.TagUser
		bi.SoulPath = bp.SoulPath
		bi.MemoryDir = bp.MemoryDir
		bi.BotIdentityPrompt = bp.IdentityPrompt
	}
	if prepareID != "" {
		s.prepReqs.Update(prepareID, func(q *turnprep.Request) {
			q.Perspective = turnprep.Perspective{BotID: perspBotID, OwnerName: ownerName, TagUser: tagUser}
		})
	}
	res, err := threadshttp.TurnMessages(ctx, db, threadID, threadshttp.TurnHistoryInput{
		RetryOf: e.RetryOf, Source: e.Source(), Ephemeral: bi.Ephemeral, HostZone: s.hostZone(),
		TrimUnfinishedTail: e.Retry != nil, RetryKnownIDs: e.KnownMessageIDs,
		PerspectiveBotID: perspBotID, OwnerName: ownerName, TagUserSpeaker: tagUser,
	})
	if err != nil {
		bi.MessagesWhy = err.Error()
		res = nil
	} else {
		if e.Retry == nil {
			s.entered.recordKnown(threadID, res.Prompt)
		}
		bi.Messages = res.Prompt
		if bi.PlainChat = s.turnPlainChat(ctx, db, threadID, e, bi, res); bi.PlainChat {
			bi.CrewCatalog = nil
		}
	}
	bodies := turnprep.PromptBodies(e, bi)
	// Group 2: the skills body.
	sk := turnprep.Body{Absent: true}
	if s.bodySections()["skills"] {
		if !turnprep.BodySkillsInGo() {
			sk = turnprep.Body{Why: "off (ALMA_NODE_GEN_BODY_SKILLS)"}
		} else {
			var nodeSkills any
			if node != nil {
				nodeSkills = node.Val("skills")
			}
			sk = s.turnSkillsBody(ctx, db, threadID, prepareID, e, bi, res, nodeSkills)
		}
	}
	bodies["skills"] = sk
	if borrowedWhy != "" {
		for _, k := range promptBodyKeys {
			if b := bodies[k]; !b.Absent && b.Why == "" {
				bodies[k] = turnprep.Body{Why: borrowedWhy}
			}
		}
	}
	// Group 3: the turn_tools sections' inputs, for the frame that follows.
	if turnprep.BodyToolsInGo() {
		tf, why := s.turnToolsFrameInputs(ctx, db, threadID, e, res)
		if tf != nil { // group 4: the guide the frame carries
			tf.ACP = turnModelIsACP(ctx, db, e.Model) // G279c
			tf.ForceNoTools = tf.ForceNoTools || bi.PlainChat
			tf.Guide = &turnprep.GuideInputs{On: s.nodeGetenv("ALMA_GO_TURN_GUIDE_URL") != "", NowMs: bi.NowMs,
				SentAtZone: e.SentAtZone, HostZone: s.hostZone(), Workspace: bi.Workspace, ACP: tf.ACP, Isolated: bi.Isolated}
			if res.Thread != nil {
				tf.Guide.Artifacts = jsonx.Truthy(res.Thread.Val("enableArtifacts"))
			}
		}
		s.prepReqs.Update(prepareID, func(q *turnprep.Request) { q.ToolsFrame, q.ToolsFrameWhy = tf, why })
	}
	return promptBuild{bodies: bodies}
}

// turnPlainChat reads turnprep.PlainChat's facts of the turn. One it cannot
// read counts as not a plain chat.
func (s *Server) turnPlainChat(ctx context.Context, db *sql.DB, threadID string, e turnprep.EnteredSend, bi turnprep.BodyInputs,
	res *threadshttp.TurnMessagesResult) bool {
	in := turnprep.PlainChatInputs{ToolKeys: e.ToolKeys, EnabledMCP: e.EnabledMCP, HasSource: jsonx.Truthy(e.SourceValue()),
		ACP: bi.ACP, Headless: bi.Headless, Isolated: bi.Isolated, Messages: res.Prompt,
		Lead: s.leads != nil && s.leads.IsLeadThread(threadID)}
	if !turnprep.PlainChat(in) { // before the reads below: most turns stop here
		return false
	}
	if t := res.Thread; t != nil {
		in.Artifacts = jsonx.Truthy(t.Val("enableArtifacts"))
		ids, err := s.turnSkillIDs(ctx, threadID, e, t)
		if err != nil {
			return false
		}
		in.ThreadSkillIDs = ids
		if in.Cron, err = threadshttp.IsCronThread(t); err != nil {
			return false
		}
	}
	providerID, modelID, ok := turnprep.SplitModel(e.Model)
	if !ok {
		return false
	}
	row, err := providers.ByID(ctx, db, providerID)
	if err != nil || row == nil {
		return false
	}
	typ, _ := row.Val("type").(string)
	format := ""
	switch typ {
	case "custom":
		stored, _ := row.Val("apiFormat").(string)
		format = providers.CustomAPIFormat(stored, jsonx.Truthy(row.Val("isResponseAPI")), row.Val("availableModels"), modelID)
	case "opencode-go":
		typ, format = "custom", turns.OpenCodeGoFormat(modelID, string(jsonx.Marshal(row.Val("availableModels"))))
	case "kimi-coding-plan":
		typ = "anthropic"
	}
	in.Claude = turnprep.ClaudeModel(typ, format, modelID)
	return turnprep.PlainChat(in)
}

// driveBorrowed is turnBorrowed with no Node frame: Go's clock, the recorder's
// switch and Go's ephemeral context. why != "": the ephemeral context is not Go's to read.
func (s *Server) driveBorrowed(ctx context.Context, db *sql.DB, threadID string, e turnprep.EnteredSend, bi *turnprep.BodyInputs) string {
	bi.NowMs = time.Now().UnixMilli()
	bi.Activity = !bi.Isolated && activityRecorderOn(ctx, db)
	eph, why := s.goEphemeral(ctx, db, threadID, e.HasText, e.Source(), e.Ephemeral)
	if why != "" {
		return "ephemeral context: " + why
	}
	bi.Ephemeral = eph
	return ""
}

// turnToolsFrameInputs (group 3) reads what the turn_tools sections take
// from the send, the thread, the settings and the messages; the MCP seq,
// the plugin tools and the answers are read when the frame comes.
func (s *Server) turnToolsFrameInputs(ctx context.Context, db *sql.DB, threadID string, e turnprep.EnteredSend,
	res *threadshttp.TurnMessagesResult) (*turnprep.ToolsFrameInputs, string) {
	if res == nil {
		return nil, "no messages read"
	}
	if s.Settings == nil {
		return nil, "no settings service"
	}
	_, modelID, ok := turnprep.SplitModel(e.Model)
	if !ok {
		return nil, "not a database provider's model"
	}
	tf := &turnprep.ToolsFrameInputs{ThreadID: threadID, ToolKeys: e.ToolKeys, EnabledMCP: e.EnabledMCP, HasThread: res.Thread != nil,
		ForceNoTools: settings.IsImageOnlyModelName(modelID)}
	if t := res.Thread; t != nil {
		v, err := s.turnSkillIDs(ctx, threadID, e, t)
		if err != nil {
			return nil, "thread skillIds: bad JSON"
		}
		tf.ThreadSkillIDs = v
		cron, err := threadshttp.IsCronThread(t)
		if err != nil {
			return nil, "cron check: the thread has no title"
		}
		tf.Cron = cron
	}
	st, err := s.Settings.Stored(ctx)
	if err != nil {
		return nil, "settings: " + err.Error()
	}
	tf.DefaultSelection = "auto" // parsedSettings?.chat?.defaultSkillSelection ?? 'auto'
	if st != nil {
		if chat, ok := jsonx.AsObject(st.Val("chat")); ok && chat.Val("defaultSkillSelection") != nil {
			tf.DefaultSelection = chat.Val("defaultSkillSelection")
		}
	}
	for _, m := range res.Prompt {
		tf.Messages = append(tf.Messages, m)
	}
	rawMsgs := res.RawPrompt
	if len(rawMsgs) == 0 {
		rawMsgs = res.Prompt
	}
	for i := len(rawMsgs) - 1; i >= 0; i-- {
		if m := rawMsgs[i]; m.Val("role") == "user" {
			tf.RawUserText = uiMessageText(m)
			break
		}
	}
	if r, err := toolmodel.Resolve(db, false); err == nil && r != nil {
		tf.NoToolModel = !jsonx.Truthy(r.Val("model"))
	}
	return tf, ""
}

// turnSkillsBody (group 2) is turnSkillsGoBody(turnSkillsRequest) from
// Go's state. herdr's and board's offer gate is Go's
// (offergate.go), compared with Node's body when there is one.
func (s *Server) turnSkillsBody(ctx context.Context, db *sql.DB, threadID, prepareID string, e turnprep.EnteredSend, bi turnprep.BodyInputs,
	res *threadshttp.TurnMessagesResult, node any) turnprep.Body {
	switch {
	case bi.Workspace == nil || bi.Workspace.Why != "":
		return turnprep.Body{Why: "no workspace read"}
	case res == nil:
		return turnprep.Body{Why: "messages: " + bi.MessagesWhy}
	case s.Settings == nil || s.Skills == nil || s.Workspaces == nil:
		return turnprep.Body{Why: "no settings, skills or workspaces service"}
	}
	_, modelID, ok := turnprep.SplitModel(e.Model)
	if !ok {
		return turnprep.Body{Why: "not a database provider's model"}
	}
	in := turnprep.SkillsBodyInputs{ThreadID: threadID, HasThread: res.Thread != nil, ForceNoTools: settings.IsImageOnlyModelName(modelID) || bi.PlainChat,
		ACP: turnModelIsACP(ctx, db, e.Model)} // G279c
	if bi.Workspace.Path != nil {
		in.WorkspacePath = *bi.Workspace.Path
	}
	if t := res.Thread; t != nil {
		v, err := s.turnSkillIDs(ctx, threadID, e, t)
		if err != nil {
			return turnprep.Body{Why: "thread skillIds: bad JSON"}
		}
		in.ThreadSkillIDs = v
		cron, err := threadshttp.IsCronThread(t)
		if err != nil {
			return turnprep.Body{Why: "cron check: the thread has no title"}
		}
		in.Cron = cron
	}
	st, err := s.Settings.Stored(ctx)
	if err != nil {
		return turnprep.Body{Why: "settings: " + err.Error()}
	}
	if st != nil {
		if chat, ok := jsonx.AsObject(st.Val("chat")); ok {
			in.DefaultSelection = chat.Val("defaultSkillSelection")
			in.HideOthers = chat.Val("listUnpickedSkills") == false
		}
	}
	_, list, err := s.Workspaces.SkillsBoundary(ctx, threadID)
	if err != nil {
		return turnprep.Body{Why: "skills boundary: " + err.Error()}
	}
	if in.Allow, ok = turnprep.AllowList(list); !ok {
		return turnprep.Body{Why: "a non-ASCII skill in the project boundary"}
	}
	rawMsgs := res.RawPrompt
	if len(rawMsgs) == 0 {
		rawMsgs = res.Prompt
	}
	for i := len(rawMsgs) - 1; i >= 0; i-- {
		if m := rawMsgs[i]; m.Val("role") == "user" {
			in.RawUserText, in.Parts = uiMessageText(m), m.Val("parts")
			break
		}
	}
	if prepareID != "" {
		s.prepReqs.Peek(prepareID, func(q *turnprep.Request) {
			if q.SkillsAnalysis != nil {
				a := *q.SkillsAnalysis
				in.Analysis = &a
			}
		})
	}
	in.NoToolModel = noSkillToolModel(db)
	all, err := s.Skills.TurnSkills(ctx, in.WorkspacePath)
	if err != nil {
		return turnprep.Body{Why: "skills: " + err.Error()}
	}
	nb, _ := jsonx.AsObject(node)
	nodeOffered := map[string]bool{}
	if nb != nil {
		if l, ok := nb.Val("enabledIds").([]any); ok {
			for _, v := range l {
				if id, ok := v.(string); ok {
					nodeOffered[id] = true
				}
			}
		}
	}
	for _, sk := range all {
		if sk.Val("enabled") != true {
			continue
		}
		id, _ := sk.Val("id").(string)
		name, _ := sk.Val("name").(string)
		o := turnprep.OfferedSkill{ID: id, Name: name, Offered: true}
		if offerGated[strings.ToLower(name)] {
			var why string
			if o.Offered, why = offerGate(threadID, name, nb != nil, nodeOffered[id], skillOfferGate(ctx, db, name)); why != "" {
				return turnprep.Body{Why: why}
			}
		}
		in.Enabled = append(in.Enabled, o)
	}
	return turnprep.SkillsBody(in)
}

// noSkillToolModel: getSkillToolModel's chat.skillModel is unset and
// getEffectiveToolModel has no model (false when Go cannot tell).
func noSkillToolModel(db *sql.DB) bool {
	if v, err := toolmodel.Setting(db, "chat", "skillModel"); err != nil {
		return false
	} else if m, ok := v.(string); ok && m != "" {
		return false
	}
	r, err := toolmodel.Resolve(db, false)
	if err != nil || r == nil {
		return false
	}
	return !jsonx.Truthy(r.Val("model"))
}

// uiMessageText is extractTextFromUIMessage: the text parts' text, joined
// with newlines.
func uiMessageText(m *jsonx.Object) string {
	parts, _ := m.Val("parts").([]any)
	var l []string
	for _, p := range parts {
		if o, ok := jsonx.AsObject(p); ok && o.Val("type") == "text" {
			if t, ok := o.Val("text").(string); ok {
				l = append(l, t)
			}
		}
	}
	return strings.Join(l, "\n")
}

// turnPromptFacts is the prompt body's crewCatalog, headless, and isolated: the
// settings' agents section and the thread's metadata.headless / metadata.isolated.
func (s *Server) turnPromptFacts(ctx context.Context, db *sql.DB, threadID string) (crew any, headless, isolated bool, why string) {
	if s.Settings == nil {
		return nil, false, false, "no settings service"
	}
	n, err := s.Settings.ManagedAgents(ctx)
	if err != nil {
		return nil, false, false, "agents settings: " + err.Error()
	}
	if crew, err = settings.CrewCatalog(n); err != nil {
		return nil, false, false, "crew catalog: " + err.Error()
	}
	var meta sql.NullString
	err = db.QueryRowContext(ctx, `SELECT "metadata" FROM "chat_threads" WHERE "id" = ?`, threadID).Scan(&meta)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, false, "no thread row"
	}
	if err != nil {
		return nil, false, false, "thread row: " + err.Error()
	}
	if meta.Valid && meta.String != "" {
		v, err := jsonx.Parse([]byte(meta.String))
		if err != nil {
			return nil, false, false, "thread metadata: bad JSON"
		}
		if o, ok := jsonx.AsObject(v); ok {
			headless = o.Val("headless") == true
			isolated = o.Val("isolated") == true
		}
	}
	if isolated {
		crew = nil
	}
	return crew, headless, isolated, ""
}

// turnToolsBodies (group 3) compares the turn_tools sections Go builds
// with a tagged frame's and answers each that agrees from Go's (in is
// changed in place).
func (s *Server) turnToolsBodies(ctx context.Context, threadID string, in *jsonx.Object) {
	id, _ := in.Val("prepareId").(string)
	if id == "" || !turnprep.Enabled() || !turnprep.BodyToolsInGo() {
		return
	}
	bodies, why := s.toolsFrameBodies(ctx, threadID, id)
	if bodies == nil {
		log.Printf("[GoPrepare] thread %s: tools frame not built in Go (%s)", threadID, why)
		return
	}
	var outs []turnprep.Outcome
	for _, k := range toolsBodyKeys {
		b := bodies[k]
		o := turnprep.CompareBody(threadID, "tools-"+k, b, in.Val(k))
		outs = append(outs, o)
		if o.Agrees {
			in.Set(k, b.Value)
		}
	}
	s.prepReqs.Update(id, func(q *turnprep.Request) { // the dry driver's verdict
		q.Drive.Frame("tools")
		for _, o := range outs {
			q.Drive.Note(o)
		}
	})
}

// toolsBodyKeys are the turn_tools sections Go builds.
var toolsBodyKeys = []string{"catalog", "keys", "dropSkill", "toolKeys", "guide"}

// toolsFrameBodies builds the turn_tools sections from the inputs the
// turn_prompt build kept under id (nil and why when there are none).
func (s *Server) toolsFrameBodies(ctx context.Context, threadID, id string) (map[string]turnprep.Body, string) {
	var tf *turnprep.ToolsFrameInputs
	why := "no turn_prompt inputs"
	s.prepReqs.Peek(id, func(q *turnprep.Request) {
		if q.ToolsFrame == nil {
			if q.ToolsFrameWhy != "" {
				why = q.ToolsFrameWhy
			}
			return
		}
		c := *q.ToolsFrame
		c.SkillIDs, c.SkillsWhy, c.RequiredTools = q.SkillIDs, q.SkillsWhy, q.SkillsRequired
		c.AutoRequiredTools, c.PickedRequiredTools = q.SkillsAutoTools, q.SkillsPickedTools
		if q.ToolsAnalysis != nil {
			a := *q.ToolsAnalysis
			c.Analysis = &a
		}
		tf = &c
	})
	if tf == nil {
		return nil, why
	}
	// mcpClientManager.goStateSeq(): the state Go last handed Node.
	tf.MCPSeq = -1
	if s.MCP != nil {
		tf.MCPSeq = s.MCP.View().Seq
	}
	// Object.keys(getPluginToolsForAISDK()): none when no plugin has tools.
	if s.DB() == nil {
		tf.PluginToolsWhy = "no database"
	} else if dir, ok := pluginspath.Dir(); !ok {
		tf.PluginToolsWhy = "no plugins directory"
	} else if set := plugins.ReadSet(ctx, s.DB(), dir); !set.Known || set.Tools {
		tf.PluginToolsWhy = "a plugin may have tools (Node's)"
	}
	bodies := turnprep.ToolsFrameBodies(*tf)
	bodies["guide"] = turnprep.GuideBody(tf.Guide, tf.GuideWhy) // group 4
	return bodies, ""
}
