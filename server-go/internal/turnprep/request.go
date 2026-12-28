package turnprep

// G7c, the rest of the request: the messages (after the context and
// compaction transforms, threadshttp.TurnMessages), the system prompt's
// tail, the tool list and the provider options' database inputs. Go builds
// them when Node's turn_prompt and turn_tools frames come in (tagged with
// the prepareId G7a added), and compares them with what the turn_run that
// follows carries (its goPrepare names the same prepareId):
//
//	[GoPrepare] thread …: <part> agrees with Go
//	[GoPrepare] mismatch <part>, thread …: <first difference>
//	[GoPrepare] thread …: <part> not built in Go (<why>)
//
// A part that agrees is adopted: the runner converts Go's messages,
// appends Go's tail, sends Go's tool list and builds the provider options
// from Go's inputs (G7 step 4.1). Node's own edits after the build (a plugin's message
// hook, a pre-send compaction Node ran, a retry's fold) name themselves in
// goPrepare.edited and leave the messages Node's.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/turntools"
)

// Perspective is the bot a turn's history is read as ("" BotID: the
// thread as the default agent sees it).
type Perspective struct {
	BotID     string
	OwnerName string
	TagUser   bool
}

// Request is what Go built for one prepareId.
type Request struct {
	ThreadID string
	// QuickSnippet (G27 slice 4) is an idle QuickChat send's Hummingbird
	// context (nil: not one the idle driver rendered).
	QuickSnippet *string
	// Perspective: a room or team bot's view of the thread
	// (threadshttp.TurnHistoryInput's PerspectiveBotID, OwnerName,
	// TagUserSpeaker), set where the send's bot was resolved
	// (buildPromptBodies), so the messages the model gets are read as that
	// bot, like the prompt body's. Without it a Go-alone room turn gave
	// every bot Alma's history: Designer took Alma's 别 (and its tool call)
	// for its own and said 别 again, PM saw two of its own 别 and passed,
	// and the relay stopped (yetone, room "All").
	Perspective Perspective
	// NodeLedgerGone (G334): no Node process runs (an idle or parked lazy
	// child), so Node's in-memory thinking ledger is empty, as a woken
	// Node's is when it answers a Go turn's thinkingLedger.
	NodeLedgerGone bool
	// Messages (*jsonx.Object UIMessages), or MessagesWhy.
	Messages    []any
	MessagesWhy string
	// ImageExclusions (G184) is the thread's metadata.contextImageExclusions:
	// the history Go converts sends those images as a note
	// (withoutExcludedContextImages, convertTurnHistory's first step).
	ImageExclusions map[string]bool
	// Tail, or TailWhy.
	Tail    *nodebridge.TurnSystemTail
	TailWhy string
	// G212: with Tail.Activity, the dynamic context's activity part
	// (prepareTurnRequest's Activity Recorder injection: a greeting's digest
	// and hint, or the past activity Node's embedder found relevant), or
	// ActivityWhy; ActivityRead is false when nobody built it.
	ActivityExtra string
	ActivityWhy   string
	ActivityRead  bool
	// Tools are the catalog's names the turn sends, or ToolsWhy.
	Tools    []string
	ToolsWhy string
	// ACP (G279c) is an ACP provider's turn Go prepared: the agent's session
	// config and options, which the Go server's agent host runs. An ACP
	// turn has no tool gates (gateTurnToolSet returns before them), no
	// initialActiveTools and Node's model left unbuilt.
	ACP *nodebridge.TurnACP
	// Provider is the provider options' database inputs ({provider,
	// threadEffort}), or ProviderWhy.
	Provider    *jsonx.Object
	ProviderWhy string
	// Stream is the stream settings part (BuildStream), or StreamWhy.
	Stream    *jsonx.Object
	StreamWhy string
	// MCPDirect is the direct MCP limits (MCPDirectLimits).
	MCPDirect *nodebridge.TurnMCPDirect
	// Native is nativeTools' inputs (BuildNative; the workspace is the
	// turn_run's), or NativeWhy. NativeBorrowed lists the blocks an adopted
	// config took from Node's.
	Native         *NativeInputs
	NativeWhy      string
	NativeBorrowed []string
	// G7 step 4.2c (selections.go): Go's usedMemories (MemoryAnswer), skill
	// ids (SkillsAnswer, SkillName their names) and tool keys (KeysAnswer,
	// Auto: the turn's toolKeys had "__auto__"), each or its why.
	Memories    []any
	MemoriesWhy string
	SkillIDs    []string
	SkillsWhy   string
	SkillName   func(id string) string
	Keys        []string
	Auto        bool
	KeysWhy     string
	// ProvOpts is prepareTurnRequest's turnProviderOptionsRequest for a
	// database provider (G7 (d) step 1), or ProvOptsWhy.
	ProvOpts    *jsonx.Object
	ProvOptsWhy string
	// ActiveTools is the keys answer's initialActiveTools (nil: unset),
	// known when KeysWhy is "" (G7 (d) step 1). ActiveToolsWhy says why
	// Go leaves it and the keys to Node (tools picked by hand whose
	// gateChosenTools inputs Go could not read).
	ActiveTools    []string
	LaterTools     []string // the keys answer's laterTools, named in the turn context
	ActiveToolsWhy string
	// Chosen is gateChosenTools' inputs for tools picked by hand (nil:
	// not picked); Artifacts is the thread row's enableArtifacts (nil: no
	// row read).
	Chosen    *ChosenGate
	Artifacts *bool
	// Catalog is the resolved catalog's names before any gate (the skill
	// gate, turnCatalogForChosen, gateChosenTools): run_script's siblings
	// are its names before it (injectPtcExecutor in resolveTurnCatalog).
	Catalog []string
	// MCPDefs (G35) are the wire entries of the catalog's MCP tools Go can
	// write (getMCPToolSet's and the resource tools' toolSchemas entries,
	// without the safety mode); a missing name stays Node's. MCPDefsWhy says
	// why there are none.
	MCPDefs    map[string]nodebridge.TurnTool
	MCPDefsWhy string
	// chosenActive is gateChosenTools' active list and chosenGated whether
	// it ran (applyChosen); chosenWhy why Go could not run it.
	chosenActive []string
	chosenKeys   []string
	chosenGated  bool
	chosenWhy    string
	// Lead (G221) is a lead chat's turn: leadToolGate cuts its tools to
	// what a lead holds (gateLead, after every other gate).
	Lead      bool
	leadGated bool
	// Compact is autoCompactSettings and contextWindow (compact.go, 4.2d).
	Compact *Compact
	// RetryOf is the turn's retryOfMessageId; Insert its insertOptions,
	// read at turn_run (insert.go, 4.2e).
	RetryOf   string
	Insert    *jsonx.Object
	InsertWhy string
	// MaxOut is maxOutputTokensInGo (maxout.go, 4.2f).
	MaxOut    *jsonx.Object
	MaxOutWhy string
	// Vision is mergedModelCapabilities.vision (nil: undefined), read with
	// the history section (VisionRead) unless VisionWhy says why not.
	Vision     *bool
	VisionWhy  string
	VisionRead bool
	// SummaryHas is prepare's summaryAiModel resolved (hasSummaryModel) and
	// SummaryIsTurn its summaryIsTurnModel (compactSummaryInGo), read with
	// the history section (SummaryRead) unless SummaryWhy says why not.
	SummaryHas, SummaryIsTurn bool
	SummaryWhy                string
	SummaryRead               bool
	// G7 step 4.2g (contexts.go): the composed head (or HeadWhy), the
	// prompt answer's fileMemoryContext, the memory answer's context, and
	// the AttemptCompletion request (or AttemptWhy).
	Head            *Head
	HeadWhy         string
	FileMemory      string
	FileMemoryOK    bool
	MemoryContext   string
	MemoryContextOK bool
	Attempt         *jsonx.Object
	AttemptWhy      string
	// Presend is the pre-send wire's inputs (presend.go, 4.2h).
	Presend    *PresendInputs
	PresendWhy string
	// G7 step 4.2i (beginstream.go): the uiMessageId Go minted for the
	// stream's start, whether Node's trace op is Go's (traceByGo), and
	// whether RetryOf was read (the history section came).
	UIMessageID string
	TraceByGo   bool
	RetryKnown  bool
	// G7 4.3 step 3 part 2 (lifecycle.go): the send's source (the history
	// section's) and the model/provider group's inputs.
	Source    string
	ModelWire *ModelWireInputs
	// 4.3 step 3 part 3 (lifecycle.go): the turnId Go minted at
	// turn_prompt (Stream.TurnID), the send's user row as Go saved it, and
	// the workspace Go reads from the thread row at turn_run.
	TurnID    string
	SavedUser *SavedUserInputs
	Workspace *WorkspaceInputs
	// SkillsAnalysis is the turn_analyses skills answer (6c(b) group 2:
	// the skills body's analysisSkillIds).
	SkillsAnalysis *SkillsAnalysis
	// Group 3: the turn_analyses tools answer, the turn_tools sections'
	// inputs read at turn_prompt (ToolsFrame, or ToolsFrameWhy), and the
	// skills answer's requiredTools.
	ToolsAnalysis     *ToolsAnalysis
	ToolsFrame        *ToolsFrameInputs
	ToolsFrameWhy     string
	SkillsRequired    []string
	SkillsAutoTools   []string
	SkillsPickedTools []string
	// Entered (G7 (c)): the send Go entered (its finish answer's facts).
	Entered *nodebridge.TurnEnteredFacts
	// Retry is the entered send's retry counts when this prepare is a
	// retry attempt Go's shell started (EnteredSend.Retry): turn_run's
	// retry, which Node echoes from Go's call.
	Retry *nodebridge.TurnRetryState
	// RetryKnownIDs is EnteredSend.KnownMessageIDs for withoutUnfinishedReplyTail.
	RetryKnownIDs map[string]bool
	// GalleryDir (G7 (d) step 1) is galleryCacheDir() under Go's data dir,
	// the history wire's galleryCacheDir ("" with no data dir).
	GalleryDir string
	// ImageOffloadAt (R4b) is imageOffloadAt(settings.chat.imageOffloadAt)
	// (nil: the settings not read); AttachmentsDir is the attachments
	// folder under Go's data dir ("" with no data dir).
	ImageOffloadAt *int
	AttachmentsDir string
	// Drive (G7 (d) step 5, drive.go): the sections Go built for the
	// dry driver's verdict.
	Drive Drive

	at time.Time
}

// Requests keeps Go's builds by prepareId until their turn_run.
type Requests struct {
	mu sync.Mutex
	m  map[string]*Request
}

// Update runs fn on prepareID's build (made when new).
func (r *Requests) Update(prepareID string, fn func(*Request)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	if r.m == nil {
		r.m = map[string]*Request{}
	}
	for k, v := range r.m {
		if now.Sub(v.at) > headsTTL {
			delete(r.m, k)
		}
	}
	q := r.m[prepareID]
	if q == nil {
		q = &Request{at: now}
		r.m[prepareID] = q
	}
	fn(q)
}

// Peek runs fn on prepareID's build, when there is one, keeping it.
func (r *Requests) Peek(prepareID string, fn func(*Request)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if q := r.m[prepareID]; q != nil {
		fn(q)
	}
}

// Take returns and forgets prepareID's build.
func (r *Requests) Take(prepareID string) *Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	q := r.m[prepareID]
	delete(r.m, prepareID)
	return q
}

// Outcome is one part's comparison.
type Outcome struct {
	Part   string
	Agrees bool
	// Diff is the first difference of a mismatch; Why why a part was not
	// compared ("" when it was).
	Diff, Why string
}

func (o Outcome) log(threadID string) {
	switch {
	case o.Why != "":
		log.Printf("[GoPrepare] thread %s: %s not built in Go (%s)", threadID, o.Part, o.Why)
	case o.Agrees:
		log.Printf("[GoPrepare] thread %s: %s agrees with Go", threadID, o.Part)
	default:
		log.Printf("[GoPrepare] mismatch %s, thread %s: %s", o.Part, threadID, o.Diff)
	}
}

// firstDiff is where a and b part (as electron/go-prepare.ts reports it).
func firstDiff(a, b []byte) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	clip := func(s []byte) string {
		end := min(len(s), i+60)
		return string(s[i:end])
	}
	return fmt.Sprintf("at %d: go %q, node %q", i, clip(a), clip(b))
}

// Check compares q (nil: nothing was built) with p, logs each part and
// adopts the parts that agree. It returns the outcomes.
func Check(q *Request, p *nodebridge.TurnPrepareResponse) []Outcome {
	if q == nil {
		o := Outcome{Part: "request", Why: "no build for prepareId " + p.GoPrepare.ID}
		o.log(p.ThreadID)
		return []Outcome{o}
	}
	q.applyChosen()
	outs := []Outcome{checkMessages(q, p), checkTail(q, p), checkTools(q, p), checkProvider(q, p), checkStream(q, p)}
	if p.MCPDirect != nil {
		outs = append(outs, checkMCPDirect(q, p))
	}
	if o, ok := checkSafety(p); ok {
		outs = append(outs, o)
	}
	outs = append(outs, checkNative(q, p)...)
	sel := []Outcome{checkMemories(q, p), checkSkillIDs(q, p), checkToolKeys(q, p)}
	outs = append(outs, sel...)
	if p.FinalizeWindow != nil {
		outs = append(outs, checkSelections(q, p, sel))
	}
	outs = append(outs, checkAutoCompact(q, p)...)
	outs = append(outs, checkInsert(q, p), checkMaxOut(q, p))
	if p.TurnContexts != nil {
		outs = append(outs, checkContexts(q, p))
	}
	if len(p.AttemptCompletionInGo) > 0 {
		outs = append(outs, checkAttempt(q, p))
	}
	if len(p.PresendInGo) > 0 {
		outs = append(outs, checkPresend(q, p))
	}
	if p.CompactOverhead != nil {
		outs = append(outs, checkOverhead(q, p)) // 4.3 step 3
	}
	if o, ok := checkSystemCache(p); ok {
		outs = append(outs, o)
	}
	outs = append(outs, checkBeginStream(q, p))
	outs = append(outs, checkLifecycle(q, p), checkModelWire(q, p)) // 4.3 step 3 part 2
	for _, o := range outs {
		o.log(p.ThreadID)
	}
	return outs
}

func checkMessages(q *Request, p *nodebridge.TurnPrepareResponse) Outcome {
	o := Outcome{Part: "messages"}
	switch {
	case q.MessagesWhy != "":
		o.Why = q.MessagesWhy
		return o
	case p.GoPrepare.Edited != "":
		o.Why = "Node changed them after the build: " + p.GoPrepare.Edited
		return o
	case len(p.HistoryInGo) == 0:
		o.Why = "the history is Node's"
		return o
	}
	v, err := jsonx.Parse(p.HistoryInGo)
	h, ok := jsonx.AsObject(v)
	if err != nil || !ok {
		o.Why = "bad historyInGo"
		return o
	}
	node, _ := h.Val("messages").([]any)
	goBytes, nodeBytes := jsonx.Marshal(q.Messages), jsonx.Marshal(node)
	if !bytes.Equal(goBytes, nodeBytes) {
		o.Diff = fmt.Sprintf("%d messages in Go, %d in Node; %s", len(q.Messages), len(node), firstDiff(goBytes, nodeBytes))
		return o
	}
	o.Agrees = true
	h.Set("messages", q.Messages) // adopted: the runner converts Go's
	p.HistoryInGo = json.RawMessage(jsonx.Marshal(h))
	return o
}

func checkTail(q *Request, p *nodebridge.TurnPrepareResponse) Outcome {
	o := Outcome{Part: "system tail"}
	switch {
	case q.TailWhy != "":
		o.Why = q.TailWhy
		return o
	case q.Tail == nil:
		o.Why = "no history section"
		return o
	case p.SystemTailInGo == nil:
		o.Why = "the tail is Node's"
		return o
	}
	if *q.Tail != *p.SystemTailInGo {
		o.Diff = fmt.Sprintf("go %+v, node %+v", *q.Tail, *p.SystemTailInGo)
		return o
	}
	o.Agrees = true
	t := *q.Tail
	p.SystemTailInGo = &t // adopted
	return o
}

func checkTools(q *Request, p *nodebridge.TurnPrepareResponse) Outcome {
	o := Outcome{Part: "tools"}
	if q.ToolsWhy != "" {
		o.Why = q.ToolsWhy
		return o
	}
	if q.Tools == nil {
		o.Why = "no turn_tools"
		return o
	}
	node := make([]string, len(p.Tools))
	for i, t := range p.Tools {
		node[i] = t.Name
	}
	a, b := jsonx.Marshal(stringsAny(q.Tools)), jsonx.Marshal(stringsAny(node))
	if !bytes.Equal(a, b) {
		o.Diff = firstDiff(a, b)
		return o
	}
	o.Agrees = true
	p.Tools = adoptTools(q.Tools, p.Tools)
	return o
}

// adoptTools (G7 step 4.1) is the turn's tool list as Go built it: Go's
// names, in Go's order, each with Node's wire entry of that name (the
// catalog key FillBuiltinTools fills in, and the native and MCP tags,
// which follow the nativeTools and mcpDirect configs Node still composes).
func adoptTools(names []string, node []nodebridge.TurnTool) []nodebridge.TurnTool {
	byName := make(map[string]nodebridge.TurnTool, len(node))
	for _, t := range node {
		byName[t.Name] = t
	}
	out := make([]nodebridge.TurnTool, 0, len(names))
	for _, n := range names {
		out = append(out, byName[n])
	}
	return out
}

func stringsAny(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

func checkProvider(q *Request, p *nodebridge.TurnPrepareResponse) Outcome {
	o := Outcome{Part: "provider options"}
	switch {
	case q.ProviderWhy != "":
		o.Why = q.ProviderWhy
		return o
	case q.Provider == nil:
		o.Why = "no history section"
		return o
	case len(p.ProviderOptionsInGo) == 0:
		o.Why = "the provider options are Node's"
		return o
	}
	v, err := jsonx.Parse(p.ProviderOptionsInGo)
	req, ok := jsonx.AsObject(v)
	if err != nil || !ok {
		o.Why = "bad providerOptionsInGo"
		return o
	}
	node := jsonx.NewObject()
	node.Set("provider", req.Val("provider"))
	effort := any(nil)
	if r, ok := jsonx.AsObject(req.Val("reasoning")); ok {
		effort = r.Val("threadEffort")
	}
	node.Set("threadEffort", effort)
	a, b := jsonx.Marshal(q.Provider), jsonx.Marshal(node)
	if !bytes.Equal(a, b) {
		o.Diff = firstDiff(a, b)
		return o
	}
	o.Agrees = true
	// Adopted (G7 step 4.1): the provider options are built from Go's
	// provider block and thread effort.
	req.Set("provider", q.Provider.Val("provider"))
	if r, ok := jsonx.AsObject(req.Val("reasoning")); ok {
		r.Set("threadEffort", q.Provider.Val("threadEffort"))
	}
	p.ProviderOptionsInGo = json.RawMessage(jsonx.Marshal(req))
	return o
}

// ChosenGate is what gateChosenTools reads (turn-tool-set.ts): the catalog
// Node's turn holds (Go's names less ToolSearch and a gated Skill), the
// picked keys and the turn's skills' tools.
type ChosenGate struct {
	Catalog, ToolKeys, SkillRequired []string
}

// effectiveKeys are the turn's effectiveToolKeys: the keys answer's, cut
// by gateChosenTools for tools picked by hand (applyChosen).
func (q *Request) effectiveKeys() []string {
	if q.chosenGated {
		return q.chosenKeys
	}
	if q.leadGated && q.Keys != nil {
		return keptIn(q.Keys, q.Tools)
	}
	return q.Keys
}

// applyChosen is gateTurnToolSet's picked-tools gate (turn-tool-set.ts)
// for a turn whose tools were picked by hand: Tools become the gated
// catalog (Chosen.Catalog is turnCatalogForChosen's, no ToolSearch) and
// chosenActive the gated active list; with no initialActiveTools (no
// tools) there is no gate and Tools are that catalog. Recomputed from
// Chosen on each call: the turn_prompt's provider and row may come later.
func (q *Request) applyChosen() {
	defer q.gateLead()
	q.leadGated = false
	g := q.Chosen
	if g == nil {
		return
	}
	q.chosenActive, q.chosenKeys, q.chosenGated, q.chosenWhy = nil, nil, false, ""
	switch {
	case q.Provider == nil:
		q.chosenWhy = orWhy(q.ProviderWhy, "no provider (an ACP turn skips gateChosenTools)")
	case q.Provider.Val("type") == "acp":
		q.chosenWhy = "an ACP turn has no picked-tools gate"
	case q.Artifacts == nil:
		q.chosenWhy = "no thread row (gateChosenTools' artifacts)"
	case q.KeysWhy != "" || q.Keys == nil:
		q.chosenWhy = orWhy(q.KeysWhy, "no keys answer (the gate needs initialActiveTools)")
	case q.ActiveTools != nil:
		q.Tools, q.chosenActive = turntools.GateChosenTools(g.Catalog, q.ActiveTools, g.ToolKeys, g.SkillRequired, *q.Artifacts)
		q.chosenGated = true
		// effectiveToolKeys.filter(name => name in gated)
		q.chosenKeys = []string{}
		for _, k := range q.Keys {
			if slices.Contains(q.Tools, k) {
				q.chosenKeys = append(q.chosenKeys, k)
			}
		}
	default:
		q.Tools = append([]string{}, g.Catalog...)
	}
	if q.chosenWhy != "" {
		q.Tools, q.ToolsWhy = nil, q.chosenWhy
	} else {
		q.ToolsWhy = ""
	}
}
