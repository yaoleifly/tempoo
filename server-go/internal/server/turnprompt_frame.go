package server

// Request build R7b3: the turn_prompt frame (threads/turnprompt.go) answers
// each section with the route Node used to call for it, run in process, so
// a section's answer is byte for byte the route's.

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/compaction"
	"github.com/yetone/alma/server-go/internal/contextimages"
	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/personal"
	"github.com/yetone/alma/server-go/internal/plugins"
	"github.com/yetone/alma/server-go/internal/pluginspath"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/threads"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/turnprep"
	"github.com/yetone/alma/server-go/internal/turnprompt"
	"github.com/yetone/alma/server-go/internal/turnrefs"
)

// turnPromptHandler is the route behind one turn_prompt section, or nil
// when Go does not serve it.
func (s *Server) turnPromptHandler(section string) http.HandlerFunc {
	switch section {
	case "prompt":
		return func(w http.ResponseWriter, r *http.Request) {
			s.openDB()
			(&turnprompt.Bridge{DB: s.DB, Bot: s.threadBotPrompt}).ServeHTTP(w, r)
		}
	case "skills":
		if s.Skills == nil {
			return nil
		}
		return s.Skills.ServeTurn
	case "guide":
		return func(w http.ResponseWriter, r *http.Request) {
			s.openDB()
			g := &turnprompt.Guide{}
			if s.Refs != nil {
				g.Clues = s.Refs.TodayCluePrompt
			}
			g.ServeHTTP(w, r)
		}
	case "channel":
		return turnprompt.ServeChannel
	case "project":
		if s.Workspaces == nil {
			return nil
		}
		return func(w http.ResponseWriter, r *http.Request) {
			s.openDB()
			s.Workspaces.ServeTurnProject(w, r)
		}
	case "refs":
		return func(w http.ResponseWriter, r *http.Request) {
			s.openDB()
			(&turnrefs.Service{DB: s.DB, Agents: s.Settings.ManagedAgents}).ServeHTTP(w, r)
		}
	}
	return nil
}

func turnPromptFallback(reason string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("fallback", reason)
	return o
}

// turnPromptSection runs one section's route on its body and returns the
// route's answer ({"result":…} or {"fallback":…}).
func (s *Server) turnPromptSection(ctx context.Context, section string, body any) *jsonx.Object {
	h := s.turnPromptHandler(section)
	if h == nil {
		return turnPromptFallback("off")
	}
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(jsonx.Marshal(body))).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusOK {
		return turnPromptFallback("HTTP " + strconv.Itoa(rec.Code) + ": " + strings.TrimSpace(rec.Body.String()))
	}
	v, err := jsonx.Parse(rec.Body.Bytes())
	o, ok := jsonx.AsObject(v)
	if err != nil || !ok {
		return turnPromptFallback("bad answer")
	}
	return o
}

// turnPrompt answers one turn_prompt frame's sections.
func (s *Server) turnPrompt(ctx context.Context, threadID string, in *jsonx.Object) *jsonx.Object {
	s.turnPromptBodies(threadID, in) // G7 part 6c(b)
	return s.turnPromptAnswer(ctx, threadID, in)
}

// turnPromptAnswer answers a turn_prompt frame's bodies (Node's, or the
// idle driver's) and composes the head from them.
func (s *Server) turnPromptAnswer(ctx context.Context, threadID string, in *jsonx.Object) *jsonx.Object {
	out := jsonx.NewObject()
	var done []string
	for _, k := range threads.TurnPromptSections {
		body := in.Val(k)
		if body == nil {
			continue
		}
		sec := s.turnPromptSection(ctx, k, body)
		out.Set(k, sec)
		if sec.Has("result") {
			done = append(done, k)
		} else {
			done = append(done, k+"(fallback)")
		}
	}
	log.Printf("[turn-prompt] %s prompt body in Go: %s", threadID, strings.Join(done, " "))
	s.turnPromptHead(threadID, in, out)
	return out
}

// turnPromptHead (G7a) composes the head of the system prompt from a
// turn_prompt answer Node tagged with a prepareId: at once when the guide
// rode in it, else once turn_tools brings the guide (turnToolsHead).
func (s *Server) turnPromptHead(threadID string, in, out *jsonx.Object) {
	id, _ := in.Val("prepareId").(string)
	if id == "" || !turnprep.Enabled() {
		return
	}
	s.turnPromptRequest(threadID, id, in) // G7c
	// G7 step 4.2i: the stream's start (beginStream) takes Go's message id.
	st := turnprep.MintStream(s.nodeGetenv("ALMA_NODE_TURN_TRACE") != "1")
	s.prepReqs.Update(id, func(q *turnprep.Request) {
		q.ThreadID = threadID
		q.UIMessageID, q.TraceByGo = st.UIMessageID, st.TraceByGo
		q.TurnID = st.TurnID // 4.3 step 3 part 3
	})
	out.Set("stream", st.Answer())
	ids, skillsWhy := turnprep.SkillsAnswer(out.Val("skills"))
	// First: it loads the turn's workspace's skills, which the names read (G244).
	natSkills, natSkillsWhy := s.turnNativeSkills(threadID, in.Val("skills"), ids, skillsWhy)
	var name func(string) string
	if skillsWhy == "" && len(ids) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		name = s.turnSkillNames(ctx)
		cancel()
	}
	s.prepReqs.Update(id, func(q *turnprep.Request) {
		q.SkillIDs, q.SkillsWhy, q.SkillName = ids, skillsWhy, name                        // G7 step 4.2c
		q.SkillsRequired = turnprep.SkillsRequired(out.Val("skills"))                      // group 3
		q.SkillsAutoTools, q.SkillsPickedTools = turnprep.SkillsAutoTools(out.Val("skills"))
		if q.Native != nil {
			q.Native.Skills, q.Native.SkillsWhy = natSkills, natSkillsWhy // G7 part 4
		}
	})
	if !in.Has("guide") {
		s.prepHeads.Put(id, out.Clone())
		return
	}
	g, _ := jsonx.AsObject(out.Val("guide"))
	h, why := turnprep.ComposeHead(out, g)
	out.Set("head", h.Answer(why))
	logHead(threadID, h, why)
	s.keepHead(id, out, h, why)
}

// turnToolsHead (G7a) composes the head once turn_tools has answered the
// guide, from the turn_prompt answer kept under the same prepareId.
func (s *Server) turnToolsHead(in, out *jsonx.Object) {
	id, _ := in.Val("prepareId").(string)
	if id == "" || !turnprep.Enabled() {
		return
	}
	threadID, _ := in.Val("threadId").(string)
	s.turnToolsRequest(id, in, out) // G7c
	prompt := s.prepHeads.Take(id)
	if prompt == nil {
		out.Set("head", (*turnprep.Head)(nil).Answer("no turn_prompt"))
		logHead(threadID, nil, "no turn_prompt")
		return
	}
	g, _ := jsonx.AsObject(out.Val("guide"))
	h, why := turnprep.ComposeHead(prompt, g)
	out.Set("head", h.Answer(why))
	logHead(threadID, h, why)
	s.keepHead(id, prompt, h, why)
}

// keepHead (G7 step 4.2g) keeps the composed head and the prompt answer's
// file memory for the turn contexts.
func (s *Server) keepHead(id string, prompt *jsonx.Object, h *turnprep.Head, why string) {
	fm, ok := turnprep.FileMemoryAnswer(prompt)
	s.prepReqs.Update(id, func(q *turnprep.Request) {
		q.Head, q.HeadWhy = h, why
		q.FileMemory, q.FileMemoryOK = fm, ok
	})
}

func logHead(threadID string, h *turnprep.Head, why string) {
	if h == nil {
		log.Printf("[turn-prep] %s head not composed in Go: %s", threadID, why)
		return
	}
	log.Printf("[turn-prep] %s head composed in Go (%d bytes)", threadID, len(h.SystemPrompt))
}

// turnToolsGuide answers the guide that rides in a turn_tools frame (R7b3
// with R7b2): the guide's route on Node's body, with toolSearch read off the
// catalog Go just answered (ToolSearch among its tools), which Node checks
// against the catalog it built from that answer.
func (s *Server) turnToolsGuide(ctx context.Context, in, out *jsonx.Object) {
	g, ok := jsonx.AsObject(in.Val("guide"))
	if !ok {
		return
	}
	var res *jsonx.Object
	if cat, ok := jsonx.AsObject(out.Val("catalog")); ok {
		res, _ = jsonx.AsObject(cat.Val("result"))
	}
	if res == nil {
		out.Set("guide", turnPromptFallback("no catalog"))
		return
	}
	// Node's selectedTools are the catalog's tools (after the project
	// boundary), not its whole list.
	toolSearch := false
	names, _ := res.Val("tools").([]string)
	for _, n := range names {
		if n == "ToolSearch" {
			toolSearch = true
		}
	}
	// Tools picked by hand (toolKeys without "__auto__"): Node drops
	// ToolSearch from them (dropToolSearch, turn-tool-gate.ts).
	if keys, ok := in.Val("toolKeys").([]any); ok && !slices.Contains(keys, any("__auto__")) {
		toolSearch = false
	}
	// G279c: an ACP turn's tools are its MCP tools (no ToolSearch).
	if g.Val("acp") == true {
		toolSearch = false
	}
	body := g.Clone()
	body.Set("toolSearch", toolSearch)
	sec := s.turnPromptSection(ctx, "guide", body)
	sec.Set("toolSearch", toolSearch)
	out.Set("guide", sec)
}

// turnPromptRequest (G7c) builds the messages, the system tail and the
// provider options' database inputs from a tagged turn_prompt's history
// section, for the turn_run that follows (turnprep.Check).
func (s *Server) turnPromptRequest(threadID, id string, in *jsonx.Object) {
	h, ok := jsonx.AsObject(in.Val("history"))
	if !ok {
		s.prepReqs.Update(id, func(q *turnprep.Request) {
			q.ThreadID = threadID
			q.MessagesWhy, q.TailWhy, q.ProviderWhy = "no history section", "no history section", "no history section"
		})
		return
	}
	str := func(k string) string { v, _ := h.Val(k).(string); return v }
	quick := h.Val("quickChat") == true
	s.openDB()
	db := s.DB()
	if db == nil {
		s.prepReqs.Update(id, func(q *turnprep.Request) {
			q.ThreadID = threadID
			q.MessagesWhy, q.TailWhy, q.ProviderWhy = "no database", "no database", "no database"
		})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var snippet *string // G27 slice 4: an idle QuickChat send's, rendered in Go
	var isRetry bool
	var retryKnownIDs map[string]bool
	// A room or team bot's turn reads the thread as that bot: its own
	// replies as its own, its teammates' as attributed user messages.
	var persp turnprep.Perspective
	s.prepReqs.Peek(id, func(q *turnprep.Request) {
		if quick {
			snippet = q.QuickSnippet
		}
		isRetry = q.Retry != nil
		retryKnownIDs = q.RetryKnownIDs
		persp = q.Perspective
	})
	res, err := threadshttp.TurnMessages(ctx, db, threadID, threadshttp.TurnHistoryInput{
		RetryOf: str("retryOfMessageId"), Source: str("source"), Ephemeral: str("ephemeralContext"),
		QuickChat: quick, Snippet: snippet, HostZone: s.hostZone(),
		TrimUnfinishedTail: isRetry, RetryKnownIDs: retryKnownIDs,
		PerspectiveBotID: persp.BotID, OwnerName: persp.OwnerName, TagUserSpeaker: persp.TagUser,
	})
	tail := &nodebridge.TurnSystemTail{QuickChat: quick}
	if h.Val("activityRecorder") == true {
		tail.Activity = activityRecorderOn(ctx, db)
	}
	// G212: the activity part of the dynamic context, from Go's history.
	var activityPart, activityWhy string
	activityRead := false
	if tail.Activity && err == nil && res != nil {
		activityPart, activityWhy = s.turnActivityPart(ctx, db, res.Messages)
		activityRead = true
	}
	var provider *jsonx.Object
	providerWhy := ""
	if res == nil {
		providerWhy = "no thread row"
	} else if provider, providerWhy = turnProviderInputs(ctx, db, str("providerId"), str("modelId"), res.Thread); provider == nil && providerWhy == "" {
		providerWhy = "no provider"
	}
	var stream *jsonx.Object
	streamWhy := ""
	if res == nil {
		streamWhy = "no thread row"
	} else {
		stream, streamWhy = s.turnStreamInputs(ctx, db, str("providerId"), str("modelId"), res.Thread, h)
	}
	mcp := turnprep.MCPDirectLimits(os.Getenv)
	native, nativeWhy := s.turnNativeInputs(ctx, db, threadID, str("modelId"), h)
	compact := s.turnCompactInputs(ctx, db, threadID, str("providerId"), str("modelId"))   // G7 step 4.2d
	maxOut, maxOutWhy := s.turnMaxOutInputs(ctx, db, str("providerId"), str("modelId"))    // G7 step 4.2f
	vision, visionWhy := s.turnVisionInputs(ctx, db, str("providerId"), str("modelId"))    // G7 (d) step 1
	attempt, attemptWhy := s.turnAttemptInputs(ctx, db, str("providerId"), str("modelId")) // G7 step 4.2g
	var thread *jsonx.Object
	var effMsgs []any
	if res != nil {
		thread = res.Thread
		effMsgs = res.Messages
	}
	// G7 (d) step 1: the provider options request.
	provOpts, provOptsWhy := s.turnProviderOptsInputs(ctx, db, threadID, str("providerId"), str("modelId"), h, thread, provider, providerWhy, compact)
	presend, presendWhy := s.turnPresendInputs(ctx, db, threadID, str("model"), thread, effMsgs, compact) // G7 step 4.2h
	sumHas, sumTurn, sumWhy := turnSummaryInputs(ctx, db, str("model"), str("providerId"), str("modelId"), compact, s.acpSummaryWhy())
	modelWire := s.turnModelWireInputs(ctx, db, str("model"), h, thread)                                 // G7 4.3 step 3 parts 2-3
	offloadAt, offloadRead := imageOffloadSetting(ctx, db)                                               // G214
	savedUser := s.turnSavedUser(threadID, h.Val("userMessage"), str("retryOfMessageId"), str("source")) // part 3
	s.prepReqs.Update(id, func(q *turnprep.Request) {
		q.ThreadID = threadID
		if err != nil {
			q.MessagesWhy = err.Error()
		} else {
			q.Messages = res.Messages
		}
		q.Tail = tail
		q.ActivityExtra, q.ActivityWhy, q.ActivityRead = activityPart, activityWhy, activityRead
		q.Provider, q.ProviderWhy = provider, providerWhy
		q.Stream, q.StreamWhy = stream, streamWhy
		q.MCPDirect = &mcp
		q.Native, q.NativeWhy = native, nativeWhy
		q.Compact = compact
		q.RetryOf = str("retryOfMessageId")
		q.MaxOut, q.MaxOutWhy = maxOut, maxOutWhy
		q.Vision, q.VisionWhy, q.VisionRead = vision, visionWhy, true
		q.SummaryHas, q.SummaryIsTurn, q.SummaryWhy, q.SummaryRead = sumHas, sumTurn, sumWhy, true
		q.Attempt, q.AttemptWhy = attempt, attemptWhy
		q.ProvOpts, q.ProvOptsWhy = provOpts, provOptsWhy
		if thread != nil {
			// G184: the images the user took out of the context.
			q.ImageExclusions = contextimages.Exclusions(thread.Val("metadata"))
			a := jsonx.Truthy(thread.Val("enableArtifacts")) // gateChosenTools' artifacts
			q.Artifacts = &a
		}
		q.Presend, q.PresendWhy = presend, presendWhy
		q.RetryKnown = true
		q.Source = str("source")
		q.ModelWire = modelWire
		q.SavedUser = savedUser
		if s.cfg.DataDir != "" {
			q.GalleryDir = filepath.Join(s.cfg.DataDir, "gallery_cache") // galleryCacheDir
			q.AttachmentsDir = filepath.Join(s.cfg.DataDir, "attachments")
		}
		if offloadRead {
			q.ImageOffloadAt = &offloadAt
		}
	})
}

// nodeGetenv is process.env of the Node child (the last entry wins, as in
// exec); its entry (electron/headless/server-entry.ts) sets ALMA_HEADLESS.
func (s *Server) nodeGetenv(k string) string {
	if k == "ALMA_HEADLESS" {
		return "1"
	}
	for i := len(s.nodeEnv) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(s.nodeEnv[i], k+"="); ok {
			return v
		}
	}
	return ""
}

// turnNativeInputs (G7 step 4.2b) is what the nativeTools host function
// reads: mcpDirectAllowed (Go's plugin set for the hooks, the personal
// agent), the turn's source, the settings' hashline mode and search engine,
// DEFAULT_WORKSPACE_ROOT.
func (s *Server) turnNativeInputs(ctx context.Context, db *sql.DB, threadID, modelID string, h *jsonx.Object) (*turnprep.NativeInputs, string) {
	in := &turnprep.NativeInputs{Getenv: s.nodeGetenv, GOOS: runtime.GOOS, Allowed: true, Engine: "google"}
	if s.hooksHasAny(toolHookNames...) {
		return nil, "hooks.json tool hooks"
	}
	if dir, ok := pluginspath.Dir(); !ok || plugins.ReadSet(ctx, db, dir).TouchesTurn(modelID) {
		return nil, "plugins may take part"
	}
	if s.Personal != nil && !s.Registry.Enabled(personal.Group) {
		return nil, "the personal agent is Node's"
	}
	if v, ok := h.Val("source").(string); ok {
		in.Source = &v
	}
	if s.Personal != nil {
		// G178: Go acks and gates each call (personalGate), so the main
		// thread's and background runs' tools may run in Go too.
		in.PersonalGate = &nodebridge.TurnPersonalGate{Source: in.Source}
	}
	var raw string
	switch err := db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return nil, "settings row: " + err.Error()
	default:
		v, err := jsonx.Parse([]byte(raw))
		if err != nil {
			return nil, "settings row: bad JSON"
		}
		o, _ := jsonx.AsObject(v)
		if t, ok := jsonx.AsObject(o.Val("tools")); ok {
			in.Hashline = t.Val("hashlineEdit") == true
		}
		if w, ok := jsonx.AsObject(o.Val("webSearch")); ok && jsonx.Truthy(w.Val("engine")) {
			e, ok := w.Val("engine").(string)
			if !ok {
				return nil, "a search engine that is not a string"
			}
			in.Engine = e
		}
	}
	in.DefaultRoot = s.defaultWorkspaceRoot()
	return in, ""
}

// turnStreamInputs (G7 step 4.2) builds goTurnStreamSettings' part for a
// turn on a provider row: the thread's cron flag, the network settings'
// streamIdleTimeout and prepareTurnRequest's modelSupportsReasoning (the
// row's capabilityOverrides / capabilities, then the capability table).
func (s *Server) turnStreamInputs(ctx context.Context, db *sql.DB, providerID, modelID string, thread, history *jsonx.Object) (*jsonx.Object, string) {
	if modelID == "" {
		return nil, "no modelId"
	}
	if providerID == "" {
		return nil, "no providerId"
	}
	row, err := providers.ByID(ctx, db, providerID)
	if err != nil {
		return nil, "provider row: " + err.Error()
	}
	if row == nil {
		return nil, "no provider row (a plugin or built-in provider)"
	}
	cron, err := threadshttp.IsCronThread(thread)
	if err != nil {
		return nil, "thread title"
	}
	in := turnprep.StreamInputs{ModelID: modelID, Cron: cron, ACP: jsonx.ToString(row.Val("type")) == "acp", OverflowDir: turnprep.OverflowDir()}
	var raw string
	switch err := db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return nil, "settings row: " + err.Error()
	default:
		v, err := jsonx.Parse([]byte(raw))
		if err != nil {
			return nil, "settings row: bad JSON"
		}
		o, _ := jsonx.AsObject(v)
		in.IdleTimeout = turnprep.StreamIdleTimeout(o)
	}
	// G410: a gateway model's service tiers, and Fast's tier hint for it.
	tiers, why := modelTiers(row, modelID)
	if why != "" {
		return nil, why
	}
	in.ServiceTiers = tiers
	if slices.Contains(tiers, "priority") {
		// turn.opts.fastMode ?? thread.fastMode; a frame without the send's
		// choice (Node's) cannot tell it.
		if !history.Has("fastMode") {
			return nil, "a model with service tiers (no fastMode in the frame)"
		}
		in.Fast = turnprep.FastChoice(history.Val("fastMode"))
		if in.Fast == nil && thread != nil {
			in.Fast = turnprep.FastChoice(thread.Val("fastMode"))
		}
	}
	if in.Reasoning, why = s.modelCap(ctx, row, modelID, "reasoning"); why != "" {
		return nil, why
	}
	return turnprep.BuildStream(in), ""
}

// modelTiers is prepareTurnRequest's modelServiceTiers for a database
// provider: the stored model's capabilityOverrides.serviceTiers ??
// capabilities.serviceTiers (a gateway's service_tiers). why != "": a list
// Go cannot read as names.
func modelTiers(row *jsonx.Object, modelID string) ([]string, string) {
	models, _ := row.Val("availableModels").([]any)
	for _, m := range models {
		mo, ok := jsonx.AsObject(m)
		if !ok || mo.Val("id") != modelID {
			continue
		}
		for _, k := range []string{"capabilityOverrides", "capabilities"} {
			c, ok := jsonx.AsObject(mo.Val(k))
			if !ok || c.Val("serviceTiers") == nil {
				continue
			}
			list, ok := c.Val("serviceTiers").([]any)
			if !ok {
				return nil, "service tiers not a list"
			}
			out := make([]string, 0, len(list))
			for _, t := range list {
				name, ok := t.(string)
				if !ok {
					return nil, "service tiers not a list of names"
				}
				out = append(out, name)
			}
			return out, ""
		}
		return nil, ""
	}
	return nil, ""
}

// modelCap is prepareTurnRequest's capability read for a database provider
// (key "reasoning" / "imageOutput"): the stored model's capabilityOverrides,
// then its capabilities, then supportsReasoning / supportsImageOutput under
// the provider's type (openai when unset).
func (s *Server) modelCap(ctx context.Context, row *jsonx.Object, modelID, key string) (bool, string) {
	v := any(nil)
	if models, ok := row.Val("availableModels").([]any); ok {
		for _, m := range models {
			mo, ok := jsonx.AsObject(m)
			if !ok || mo.Val("id") != modelID {
				continue
			}
			ov, _ := jsonx.AsObject(mo.Val("capabilityOverrides"))
			caps, _ := jsonx.AsObject(mo.Val("capabilities"))
			if ov != nil && ov.Has(key) {
				v = ov.Val(key)
			} else if caps != nil && caps.Has(key) {
				v = caps.Val(key)
			}
			break
		}
	}
	got := false
	if v != nil {
		b, ok := v.(bool)
		if !ok {
			return false, "a capability override that is not a boolean"
		}
		got = b
	}
	if got {
		return true, ""
	}
	if s.Caps == nil {
		return false, "no capability table"
	}
	pt, _ := row.Val("type").(string)
	if pt == "" {
		pt = "openai"
	}
	got, err := s.Caps.Is(ctx, modelID, pt, key)
	if err != nil {
		return false, "capabilities: " + err.Error()
	}
	return got, ""
}

// turnPresendInputs (G7 step 4.2h) reads the pre-send wire's inputs: the
// active path's rows, the turn's model string, and the archive as Node's
// compactionArchiveRoot() / compactionArchiveEnabled() read them (the
// child's HOME and ALMA_COMPACTION_ARCHIVE).
func (s *Server) turnPresendInputs(ctx context.Context, db *sql.DB, threadID, model string, thread *jsonx.Object, effMsgs []any, compact *turnprep.Compact) (*turnprep.PresendInputs, string) {
	if model == "" {
		return nil, "no model in the history section"
	}
	home := s.nodeHome()
	if home == "" {
		return nil, "no HOME for the archive root"
	}
	rows, err := threadshttp.PresendRows(ctx, db, threadID)
	if err != nil {
		return nil, "rows: " + err.Error()
	}
	in := &turnprep.PresendInputs{Rows: rows, Model: model,
		ArchiveRoot: turnprep.ArchiveRoot(home), ArchiveEnabled: s.nodeGetenv("ALMA_COMPACTION_ARCHIVE") != "0"}
	// G7 4.3 step 3: the stored wire ratio and the summary block.
	if thread == nil {
		in.WireWhy = "no thread row"
	} else {
		in.StoredWireRatio = turnprep.StoredWireRatio(thread)
		prevModel, _ := thread.Val("model").(string)
		in.CrossModelFamily = turnprep.CrossModelFamily(prevModel, model)
		if baseID, baseEx, ok := contextimages.UsageBaseline(thread.Val("metadata")); ok {
			if usageMsgID := threadshttp.LatestUsageMessageIDFromPresendRows(rows); usageMsgID != "" && baseID == usageMsgID {
				ciMsgs := make([]contextimages.Message, 0, len(effMsgs))
				for _, mv := range effMsgs {
					o, ok := jsonx.AsObject(mv)
					if !ok {
						continue
					}
					parts, ok := o.Val("parts").([]any)
					if !ok {
						continue
					}
					role, _ := o.Val("role").(string)
					ciMsgs = append(ciMsgs, contextimages.Message{ID: o.Val("id"), Role: role, Parts: parts})
				}
				delta := contextimages.Delta(ciMsgs, baseEx, contextimages.Exclusions(thread.Val("metadata")))
				in.ExcludedImageTokenDelta = delta * compaction.NativeImageTokenEstimate
			}
		}
	}
	var ahm func(string) bool
	if s.Caps != nil { // G370
		ahm = func(id string) bool { return s.Caps.AihubmixResponses(ctx, id) }
	}
	in.Summary, in.SummaryWhy = presendSummaryInputs(ctx, db, model, compact, ahm)
	if in.SummaryWhy == "" {
		in.Summary, in.SummaryWhy = s.acpSummaryBlock(ctx, db, threadID, in.Summary) // G279c-2c
	}
	return in, ""
}

// summaryModelTypes are the provider types getAIModel builds a model for
// without a throw or a side effect (acp spawns its agent; azure without a
// base URL throws).
var summaryModelTypes = map[string]bool{
	"openai": true, "anthropic": true, "google": true, "aihubmix": true, "openrouter": true,
	"deepseek": true, "moonshot": true, "volcengine": true, "copilot": true,
	"claude-subscription": true, "azure": true, "zai-coding-plan": true, "kimi-coding-plan": true,
	"opencode-go": true, "cloudflare-ai-gateway": true, "ollama": true, "custom": true,
}

// turnSummaryInputs (G7 (d) step 1) is prepare's summary model
// (generateChatResponse's "Pre-initialize summary model"): whether
// summaryAiModel resolves, and whether it is the turn's own model
// (summaryIsTurnModel). A why where Node's answer is not Go's to know: a
// plugin provider (its authentication and model are Node's), a type
// getAIModel would throw on or spawn an agent for.
func turnSummaryInputs(ctx context.Context, db *sql.DB, model, providerID, modelID string, compact *turnprep.Compact, acpWhy string) (has, isTurn bool, why string) {
	switch {
	case compact == nil:
		return false, false, "no compaction inputs"
	case compact.SettingsWhy != "":
		return false, false, compact.SettingsWhy
	case !jsonx.Truthy(compact.Settings.Val("enabled")):
		return false, false, ""
	case compact.WindowWhy != "":
		return false, false, compact.WindowWhy
	case compact.Window == nil || !(*compact.Window > 0):
		return false, false, ""
	}
	sm := model
	switch v := compact.Settings.Val("summaryModel").(type) {
	case string:
		if v != "" {
			sm = v
		}
	case nil:
	default:
		if jsonx.Truthy(v) {
			return false, false, "a summary model that is not a string"
		}
	}
	pid, mid, ok := embeddings.ParseModelString(sm)
	if !ok {
		return false, false, ""
	}
	if strings.HasPrefix(pid, "plugin:") {
		return false, false, "plugin summary provider"
	}
	row, err := providers.ByID(ctx, db, pid)
	if err != nil {
		return false, false, "summary provider row: " + err.Error()
	}
	if row == nil || !jsonx.Truthy(row.Val("enabled")) {
		return false, false, ""
	}
	pt, _ := row.Val("type").(string)
	switch {
	case pt == "acp" && acpWhy != "":
		return false, false, acpWhy
	case pt == "acp":
		// G279c-2c: the Go ACP host's per-call sessions (acpSummaryBlock),
		// never the turn's own model: go-turn-bridge.ts makes no ACP turn's
		// summary call itself.
		return true, false, ""
	case !summaryModelTypes[pt]:
		return false, false, "summary provider type " + strconv.Quote(pt)
	case pt == "azure" && !jsonx.Truthy(row.Val("baseURL")):
		return false, false, "an azure summary provider without a base URL"
	}
	return true, pid == providerID && mid == modelID, ""
}

// presendSummaryInputs is goPresendSpec's summary block: the summary model
// (autoCompactSettings.summaryModel || model) on its database provider.
func presendSummaryInputs(ctx context.Context, db *sql.DB, model string, compact *turnprep.Compact, aihubmixResponses func(string) bool) (*jsonx.Object, string) {
	if compact == nil || compact.Settings == nil {
		return nil, "auto compact settings not built"
	}
	sm, _ := compact.Settings.Val("summaryModel").(string)
	if sm == "" {
		sm = model
	}
	pid, mid, ok := embeddings.ParseModelString(sm)
	if !ok {
		return nil, "summary model not parsed"
	}
	if strings.HasPrefix(pid, "plugin:") {
		return nil, "plugin summary provider"
	}
	row, err := providers.ByID(ctx, db, pid)
	if err != nil {
		return nil, "summary provider row: " + err.Error()
	}
	return turnprep.PresendSummary(pid, mid, row, aihubmixResponses)
}

// turnAttemptInputs (G7 step 4.2g) is prepareTurnRequest's AttemptCompletion
// request ({modelId, providerType, imageOutput}) for a database provider.
func (s *Server) turnAttemptInputs(ctx context.Context, db *sql.DB, providerID, modelID string) (*jsonx.Object, string) {
	if modelID == "" || providerID == "" {
		return nil, "no modelId or providerId"
	}
	row, err := providers.ByID(ctx, db, providerID)
	if err != nil {
		return nil, "provider row: " + err.Error()
	}
	if row == nil {
		return nil, "no provider row (a plugin or built-in provider)"
	}
	pt, ok := row.Val("type").(string)
	if !ok {
		return nil, "a provider type that is not a string"
	}
	img, why := s.modelCap(ctx, row, modelID, "imageOutput")
	if why != "" {
		return nil, why
	}
	return turnprep.AttemptRequest(modelID, pt, img), ""
}

// activityRecorderOn is activityContextOn (electron/services/
// activityRecorderPolicy.ts): a turn carries the recorder's context when the
// person switched the recorder on, and at no other time. Whether the recorder
// or its store is up right now doesn't count: that changes under a
// conversation, and with it the system prompt and its cache (Discord: xinmm).
func activityRecorderOn(ctx context.Context, db *sql.DB) bool {
	if db == nil {
		return false
	}
	var raw string
	if err := db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw); err != nil {
		return false
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return false
	}
	o, _ := jsonx.AsObject(v)
	ar, _ := jsonx.AsObject(field(o, "activityRecorder"))
	return field(ar, "enabled") == true
}

// turnProviderInputs is the provider options request's database inputs:
// the provider block (a provider row's) and the thread's reasoningEffort.
// A custom provider's model the gateway passes Responses through for
// carries apiFormat "openai-responses" (resolveCustomApiFormat), as the
// model built for the turn does.
func turnProviderInputs(ctx context.Context, db *sql.DB, providerID, modelID string, thread *jsonx.Object) (*jsonx.Object, string) {
	if providerID == "" {
		return nil, "no providerId"
	}
	row, err := providers.ByID(ctx, db, providerID)
	if err != nil {
		return nil, "provider row: " + err.Error()
	}
	if row == nil {
		return nil, "no provider row (a plugin or built-in provider)"
	}
	orNull := func(k string) any { return row.Val(k) }
	b := jsonx.NewObject()
	b.Set("type", row.Val("type"))
	b.Set("baseURL", orNull("baseURL"))
	if row.Val("type") == "custom" {
		format, _ := row.Val("apiFormat").(string)
		if providers.CustomAPIFormat(format, jsonx.Truthy(row.Val("isResponseAPI")), row.Val("availableModels"), modelID) == "openai-responses" {
			b.Set("apiFormat", "openai-responses")
		} else {
			b.Set("apiFormat", orNull("apiFormat"))
		}
	} else {
		b.Set("apiFormat", orNull("apiFormat"))
	}
	b.Set("isResponseAPI", jsonx.Truthy(row.Val("isResponseAPI")))
	b.Set("name", orNull("name"))
	if row.Val("type") == "opencode-go" {
		b.Set("availableModels", orNull("availableModels"))
	} else {
		b.Set("availableModels", nil)
	}
	out := jsonx.NewObject()
	out.Set("provider", b)
	out.Set("threadEffort", thread.Val("reasoningEffort"))
	return out, ""
}

// turnToolsRequest (G7c) keeps the tool names a tagged turn_tools answer
// leaves the turn: the catalog's, less Skill when Node gates it off. Tools
// picked by hand (toolsChosen) are gateChosenTools' cut of that catalog
// without ToolSearch, made at turn_run (turnprep applyChosen).
func (s *Server) turnToolsRequest(id string, in, out *jsonx.Object) {
	var names []string
	why := ""
	var res *jsonx.Object
	if cat, ok := jsonx.AsObject(out.Val("catalog")); ok {
		res, _ = jsonx.AsObject(cat.Val("result"))
	}
	chosen, isChosen := in.Val("toolKeys").([]any)
	isChosen = isChosen && !slices.Contains(chosen, any("__auto__"))
	if res == nil {
		why = "no catalog"
	} else if isChosen {
		why = "tools chosen by hand: no gate inputs" // applyChosen's, once chosenGateInputs reads them
	} else {
		all, _ := res.Val("tools").([]string)
		names = []string{}
		for _, n := range all {
			if n == "Skill" && in.Val("dropSkill") == true {
				continue
			}
			names = append(names, n)
		}
	}
	// G7 step 4.2: getMCPToolSet's safety overrides, from the servers Go holds.
	if s.MCP != nil {
		turnprep.MCPSafety.Update(s.MCP.View())
	}
	keys, auto, keysWhy := turnprep.KeysAnswer(out.Val("keys"), in.Val("toolKeys"))
	mcpDefs, mcpDefsWhy := s.turnMCPDefs(in, res) // G35
	tid, _ := in.Val("threadId").(string)
	lead := tid != "" && leadThread(tid) // G221: leadToolGate
	if kb, _ := jsonx.AsObject(in.Val("keys")); kb != nil && kb.Val("acp") == true {
		// G279c: an ACP turn has no catalog, gate or lead gate.
		names, why = acpTurnTools(kb, keys, keysWhy, mcpDefs, mcpDefsWhy)
		isChosen, lead = false, false
	}
	s.prepReqs.Update(id, func(q *turnprep.Request) {
		q.Tools, q.ToolsWhy = names, why
		q.Lead = lead
		q.MCPDefs, q.MCPDefsWhy = mcpDefs, mcpDefsWhy
		q.Catalog = nil
		if res != nil {
			q.Catalog, _ = res.Val("tools").([]string)
		}
		q.Keys, q.Auto, q.KeysWhy = keys, auto, keysWhy // G7 step 4.2c
		// G7 (d) step 1: a hand-picked list goes through gateChosenTools
		// after the keys (turn-tool-set.ts); Compose runs it.
		q.ActiveTools, q.ActiveToolsWhy, q.Chosen = turnprep.ActiveToolsAnswer(out.Val("keys")), "", nil
		if q.LaterTools = turnprep.LaterToolsAnswer(out.Val("keys")); lead || isChosen {
			q.LaterTools = nil // the gate decides these turns' tools
		}
		if isChosen && res != nil {
			q.Chosen, q.ActiveToolsWhy = chosenGateInputs(in, res, chosen)
			if q.ActiveToolsWhy != "" {
				q.ToolsWhy = "tools chosen by hand: " + q.ActiveToolsWhy
			}
		}
	})
}

// acpTurnTools is prepareTurnRequest's ACP branch: the keys' MCP tools
// (serverName__toolName) the MCP tool set has, in key order, which the
// runner hands the agent through acpTools; none (no tools, or no MCP tool
// among the keys) leaves the agent its own tools only.
func acpTurnTools(keysBody *jsonx.Object, keys []string, keysWhy string, mcpDefs map[string]nodebridge.TurnTool, mcpDefsWhy string) ([]string, string) {
	if keysBody.Val("noTools") == true {
		return []string{}, ""
	}
	if keysWhy != "" {
		return nil, keysWhy
	}
	if keys == nil {
		return nil, "no keys answer"
	}
	names := []string{}
	for _, k := range keys {
		if !strings.Contains(k, "__") {
			continue
		}
		if mcpDefsWhy != "" {
			return nil, "an ACP turn's MCP tools: " + mcpDefsWhy
		}
		if _, ok := mcpDefs[k]; ok && !slices.Contains(names, k) {
			names = append(names, k)
		}
	}
	return names, ""
}

// turnAnalysesDone (G7 step 4.2c) keeps Go's memory answer to a tagged
// turn_analyses for the turn_run (usedMemories, the selections).
func (s *Server) turnAnalysesDone(id, threadID string, out *jsonx.Object) {
	if !turnprep.Enabled() {
		return
	}
	mem, why := turnprep.MemoryAnswer(out.Val("memory"))
	mc, mcOK := turnprep.MemoryContextAnswer(out.Val("memory"))
	s.prepReqs.Update(id, func(q *turnprep.Request) {
		q.ThreadID = threadID
		q.Memories, q.MemoriesWhy = mem, why
		q.MemoryContext, q.MemoryContextOK = mc, mcOK // G7 step 4.2g
		// 6c(b) group 2: the skills body's analysisSkillIds.
		q.SkillsAnalysis = &turnprep.SkillsAnalysis{Asked: out.Has("skills"), Answer: out.Val("skills")}
		// Group 3: the turn_tools keys body's analysisTools.
		q.ToolsAnalysis = &turnprep.ToolsAnalysis{Asked: out.Has("tools"), Answer: out.Val("tools")}
	})
}

// turnNativeSkills (G7 part 4) builds goNativeSkillsConfig from Go's skills
// cache, the turn_prompt skills section's body and Go's answer (ids), and
// the project's skills boundary.
func (s *Server) turnNativeSkills(threadID string, body any, ids []string, skillsWhy string) (*nodebridge.TurnNativeSkills, string) {
	req, ok := jsonx.AsObject(body)
	switch {
	case !ok:
		return nil, "no skills section"
	case skillsWhy != "":
		return nil, "skills: " + skillsWhy
	case s.Skills == nil || s.Workspaces == nil:
		return nil, "no skills or workspaces service"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// G244: the turn's own workspace's skills (prepareTurn's loadSkills), not
	// whatever the cache last loaded: a turn of another workspace in between
	// (cron jobs fire together) left its list here, and Node's differed.
	sorted, err := s.turnNativeSkillList(ctx, req)
	if err != nil {
		return nil, "skills cache: " + err.Error()
	}
	name, list, err := s.Workspaces.SkillsBoundary(ctx, threadID)
	if err != nil {
		return nil, "skills boundary: " + err.Error()
	}
	return turnprep.NativeSkills(sorted, req, ids, name, list)
}

// turnNativeSkillList is the skills list goNativeSkillsConfig reads: the
// skills section's workspace loaded (G244); ALMA_NODE_NATIVE_SKILLS_CACHE=1
// reads the cache as it was.
func (s *Server) turnNativeSkillList(ctx context.Context, req *jsonx.Object) ([]*jsonx.Object, error) {
	if s.nodeGetenv("ALMA_NODE_NATIVE_SKILLS_CACHE") == "1" {
		_, sorted, err := s.Skills.Cache(ctx)
		return sorted, err
	}
	ws, _ := req.Val("workspacePath").(string)
	return s.Skills.TurnSkills(ctx, ws)
}

// turnSkillNames is skillsManager.getSkillById(id)?.name over Go's skills
// cache ("" when not found or not loaded).
func (s *Server) turnSkillNames(ctx context.Context) func(id string) string {
	names := map[string]string{}
	if s.Skills != nil {
		if inOrder, _, err := s.Skills.Cache(ctx); err == nil {
			for _, sk := range inOrder {
				id, _ := sk.Val("id").(string)
				if n, ok := sk.Val("name").(string); ok {
					if _, dup := names[id]; !dup {
						names[id] = n
					}
				}
			}
		}
	}
	return func(id string) string { return names[id] }
}

// chosenGateInputs (G7 (d) step 1) is what gateChosenTools reads for tools
// picked by hand: Node's catalog is Go's names less ToolSearch
// (turnCatalogForChosen) and a gated Skill (gateSkillTool), the keys
// section's skillRequiredTools.
func chosenGateInputs(in, res *jsonx.Object, keys []any) (*turnprep.ChosenGate, string) {
	if res == nil {
		return nil, "no catalog"
	}
	ks, _ := jsonx.AsObject(in.Val("keys"))
	if ks == nil {
		return nil, "no keys section"
	}
	g := &turnprep.ChosenGate{Catalog: []string{}, ToolKeys: []string{}, SkillRequired: []string{}}
	all, _ := res.Val("tools").([]string)
	for _, n := range all {
		if n == "ToolSearch" || (n == "Skill" && in.Val("dropSkill") == true) {
			continue
		}
		g.Catalog = append(g.Catalog, n)
	}
	for _, k := range keys {
		s, ok := k.(string)
		if !ok {
			return nil, "a toolKeys entry is not a string"
		}
		g.ToolKeys = append(g.ToolKeys, s)
	}
	req, ok := ks.Val("skillRequiredTools").([]any)
	if !ok {
		return nil, "no skillRequiredTools"
	}
	for _, k := range req {
		s, ok := k.(string)
		if !ok {
			return nil, "a skillRequiredTools entry is not a string"
		}
		g.SkillRequired = append(g.SkillRequired, s)
	}
	return g, ""
}
