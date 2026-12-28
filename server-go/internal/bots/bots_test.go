package bots

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/llmsession"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/store"
)

func openTestDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS workspaces (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE IF NOT EXISTS chat_threads (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);
	`); err != nil {
		t.Fatal(err)
	}
	return db, dir
}

func TestRegistryCRUDTemplatesProposalsGroupsAndSpend(t *testing.T) {
	ctx := context.Background()
	db, dir := openTestDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)

	// Default Alma bot seeded automatically.
	alma, err := reg.EnsureDefaultBot(ctx, "th_main")
	if err != nil {
		t.Fatalf("EnsureDefaultBot: %v", err)
	}
	if alma.ID != DefaultBotID || alma.Slug != "alma" || !alma.IsDefault {
		t.Fatalf("unexpected default bot: %+v", alma)
	}
	if alma.DmThreadID == nil || *alma.DmThreadID != "th_main" {
		t.Fatalf("expected dmThreadId=th_main, got %v", alma.DmThreadID)
	}

	// Templates exist.
	tpls := reg.ListTemplates()
	if len(tpls) < 6 {
		t.Fatalf("expected >=6 templates, got %d", len(tpls))
	}

	// Create from template + SOUL isolation.
	designer, err := reg.CreateBotFromTemplate(ctx, "designer", CreateBotInput{})
	if err != nil {
		t.Fatalf("CreateBotFromTemplate: %v", err)
	}
	if designer.Slug != "designer" || !strings.Contains(designer.SoulPath, designer.ID) {
		t.Fatalf("unexpected designer: %+v", designer)
	}
	if _, err := os.Stat(designer.SoulPath); err != nil {
		t.Fatalf("expected SOUL.md at %s: %v", designer.SoulPath, err)
	}
	if err := reg.WriteSoul(designer, "# Custom Designer Soul"); err != nil {
		t.Fatalf("WriteSoul: %v", err)
	}
	if got := reg.ReadSoul(designer); got != "# Custom Designer Soul" {
		t.Fatalf("ReadSoul got %q", got)
	}

	// Explicit duplicate slug returns 409; auto-derived slug from Name suffixes -2.
	if _, err := reg.CreateBot(ctx, CreateBotInput{Name: "Designer", Slug: "designer"}); err == nil {
		t.Fatal("expected 409 on explicit duplicate slug")
	}
	designer2, err := reg.CreateBot(ctx, CreateBotInput{Name: "Designer"})
	if err != nil {
		t.Fatalf("CreateBot auto-derived slug: %v", err)
	}
	if designer2.Slug != "designer-2" {
		t.Fatalf("expected slug designer-2, got %q", designer2.Slug)
	}

	// Cannot delete default bot.
	if err := reg.DeleteBot(ctx, DefaultBotID); err == nil {
		t.Fatal("expected error deleting default bot")
	}

	// Proposals: bot proposes, user approves -> creates bot.
	prop, err := reg.ProposeBot(designer.ID, CreateBotInput{Name: "QA Lead", Slug: "qa"}, "Need verification", "th_room")
	if err != nil {
		t.Fatalf("ProposeBot: %v", err)
	}
	if prop.Status != "pending" {
		t.Fatalf("expected pending proposal, got %q", prop.Status)
	}
	decided, created, err := reg.DecideProposal(ctx, prop.ID, true)
	if err != nil {
		t.Fatalf("DecideProposal approve: %v", err)
	}
	if decided.Status != "approved" || created == nil || created.Slug != "qa" {
		t.Fatalf("unexpected proposal approval: %+v, %+v", decided, created)
	}

	// Spend & daily budget check.
	budget := 1.0
	designer, err = reg.UpdateBot(ctx, designer.ID, UpdateBotInput{DailyBudgetUsd: &budget})
	if err != nil {
		t.Fatalf("UpdateBot budget: %v", err)
	}
	reg.RecordSpend(designer.ID, 0.4)
	if reg.IsOverBudget(designer) || reg.SpentToday(designer.ID) < 0.39 {
		t.Fatalf("unexpected budget state: over=%v used=%v", reg.IsOverBudget(designer), reg.SpentToday(designer.ID))
	}
	reg.RecordSpend(designer.ID, 0.7)
	if !reg.IsOverBudget(designer) {
		t.Fatal("expected designer to be over daily budget")
	}

	// Group memberships & external routing.
	tName := "Product Chat"
	mem, err := reg.JoinGroup(ctx, designer.ID, JoinGroupInput{
		TargetKind: "external_group",
		Platform:   "telegram",
		TargetID:   "-100123",
		TargetName: &tName,
		Mode:       "on_mention",
	})
	if err != nil {
		t.Fatalf("JoinGroup: %v", err)
	}
	if mem.Mode != "on_mention" || mem.TargetID != "-100123" {
		t.Fatalf("unexpected membership: %+v", mem)
	}

	// Mention matching.
	triggered := reg.ResolveExternalGroupBots(ctx, "telegram", "-100123", "hey @designer review this mockup", "", 2)
	if len(triggered) != 1 || triggered[0].ID != designer.ID {
		t.Fatalf("expected designer triggered, got %+v", triggered)
	}
	formatted := FormatExternalBotReply(designer, "Looks clean!")
	if !strings.HasPrefix(formatted, "[Designer] ") {
		t.Fatalf("unexpected prefix for face avatar: %q", formatted)
	}
	guardEmoji := "🛡️"
	if got := FormatExternalBotReply(&BotProfile{Name: "Guard", Avatar: &guardEmoji}, "All clear."); got != "[🛡️ Guard] All clear." {
		t.Fatalf("unexpected prefix for emoji avatar: %q", got)
	}

	// Active mode triggers without mention.
	_, err = reg.JoinGroup(ctx, created.ID, JoinGroupInput{
		TargetKind: "external_group", Platform: "telegram", TargetID: "-100123", Mode: "active",
	})
	if err != nil {
		t.Fatalf("JoinGroup active: %v", err)
	}
	triggered2 := reg.ResolveExternalGroupBots(ctx, "telegram", "-100123", "anyone checking tests?", "", 2)
	if len(triggered2) != 1 || triggered2[0].ID != created.ID {
		t.Fatalf("expected active qa bot triggered, got %+v", triggered2)
	}

	// Mentioning @all triggers every member.
	allBots, err := reg.ListBots(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	mentioned := ExtractMentionedBots("@all check in", allBots, "", len(allBots), false)
	if len(mentioned) != len(allBots) {
		t.Fatalf("@all got %d, want %d", len(mentioned), len(allBots))
	}

	// Cleanup group & delete bot.
	if ok, err := reg.LeaveGroup(ctx, designer.ID, mem.ID); err != nil || !ok {
		t.Fatalf("LeaveGroup failed: ok=%v err=%v", ok, err)
	}
	if err := reg.DeleteBot(ctx, designer2.ID); err != nil {
		t.Fatalf("DeleteBot designer2: %v", err)
	}
}

func TestGoalBoardDAGAndCycleDetection(t *testing.T) {
	ctx := context.Background()
	db, dir := openTestDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	_, _ = reg.EnsureDefaultBot(ctx, "")
	dev, err := reg.CreateBotFromTemplate(ctx, "developer", CreateBotInput{})
	if err != nil {
		t.Fatal(err)
	}
	des, err := reg.CreateBotFromTemplate(ctx, "designer", CreateBotInput{})
	if err != nil {
		t.Fatal(err)
	}

	gb := NewGoalBoard(reg)
	roomID := "room_dag_1"
	_, _ = db.Exec(`INSERT INTO chat_threads (id, title, created_at, updated_at) VALUES (?, 'DAG Room', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, roomID)
	_, _ = db.Exec(`INSERT INTO bot_rooms (thread_id, title, mode, created_at, updated_at) VALUES (?, 'DAG Room', 'lead', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, roomID)

	goal, err := gb.UpsertGoal(ctx, roomID, UpsertGoalInput{
		Title:              "Ship Landing Page",
		Objective:          "Design and build responsive landing page",
		AcceptanceCriteria: []string{"Mobile responsive", "Lighthouse > 95"},
		HasCriteria:        true,
		Status:             "executing",
	})
	if err != nil {
		t.Fatalf("UpsertGoal: %v", err)
	}
	if goal.Status != "executing" || len(goal.AcceptanceCriteria) != 2 {
		t.Fatalf("unexpected goal: %+v", goal)
	}

	t1, err := gb.AddTask(ctx, roomID, AddGoalTaskInput{Title: "Design mockup", OwnerBotID: des.ID})
	if err != nil {
		t.Fatalf("AddTask t1: %v", err)
	}
	t2, err := gb.AddTask(ctx, roomID, AddGoalTaskInput{Title: "Build HTML", OwnerBotID: dev.ID, DependsOn: []string{t1.ID}})
	if err != nil {
		t.Fatalf("AddTask t2: %v", err)
	}
	t3, err := gb.AddTask(ctx, roomID, AddGoalTaskInput{Title: "Write copy", OwnerBotID: DefaultBotID})
	if err != nil {
		t.Fatalf("AddTask t3: %v", err)
	}

	// Cycle check: making t1 depend on t2 must fail.
	if _, err := gb.UpdateTask(ctx, t1.ID, UpdateGoalTaskInput{DependsOn: []string{t2.ID}, HasDependsOn: true}); err == nil {
		t.Fatal("expected cycle rejection when setting t1 -> t2")
	}

	// Ready tasks: t1 and t3 (not t2).
	ready := gb.FindReadyTasks(ctx, goal.ID)
	if len(ready) != 2 {
		t.Fatalf("expected 2 ready tasks, got %d (%+v)", len(ready), ready)
	}

	// Mark t1 done -> t2 becomes ready.
	done := "done"
	if _, err := gb.UpdateTask(ctx, t1.ID, UpdateGoalTaskInput{
		Status:      &done,
		AddArtifact: &BotGoalArtifact{Label: "Figma", URI: "https://figma.example/1"},
	}); err != nil {
		t.Fatal(err)
	}
	ready2 := gb.FindReadyTasks(ctx, goal.ID)
	if len(ready2) != 2 { // t2 and t3
		t.Fatalf("expected 2 ready tasks after t1 done, got %d", len(ready2))
	}

	// Decision & prompt formatting.
	_, err = gb.AddDecision(ctx, roomID, "Use Tailwind CSS", dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	allBots, _ := reg.ListBots(ctx, true)
	byID := map[string]BotProfile{}
	for _, b := range allBots {
		byID[b.ID] = b
	}
	block := gb.FormatPromptBlock(ctx, roomID, byID)
	if !strings.Contains(block, "Ship Landing Page") || !strings.Contains(block, "Use Tailwind CSS") || !strings.Contains(block, "Figma") {
		t.Fatalf("prompt block missing expected sections:\n%s", block)
	}

	// Deleting t1 strips it from t2.dependsOn.
	if ok, err := gb.DeleteTask(ctx, t1.ID); err != nil || !ok {
		t.Fatalf("DeleteTask: ok=%v err=%v", ok, err)
	}
	t2Fresh, err := gb.GetTaskByID(ctx, t2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(t2Fresh.DependsOn) != 0 {
		t.Fatalf("expected t2 dependsOn cleaned up, got %v", t2Fresh.DependsOn)
	}
	_ = t3
}

type fakeHost struct {
	mu           sync.Mutex
	threadErr    error // what RenameThread and DeleteThread fail with
	db           *sql.DB
	startedTurns []StartBotTurnOpts
	posted       []postedMsg
	dispatched   []DispatchGoalTaskInput
	msgTexts     map[string]string
	msgSeq       int
	nextCost     float64
	smallReply   string
	smallCalls   int
	smallPrompt  string
	smallSession string
	smallByModel map[string]string                 // replies when SmallText names a model
	smallModels  []string                          // the model each SmallText call named
	smallFn      func(prompt, model string) string // overrides both when set
	generating   bool
	stops        int
	hidden       map[string]string
	log          []RoomLine
	seq          int64

	// Room lanes: each member's hidden thread. A turn started in one runs
	// turnFn on its own goroutine and ends with the frame the thread
	// pipeline would broadcast; with no turnFn it waits for finishLane.
	orch      *Orchestrator
	lanes     map[string][2]string // lane → {room, bot}
	laneStops map[string]chan struct{}
	laneTexts map[string][]string // every user message a lane was given
	turnFn    func(opts StartBotTurnOpts, stop <-chan struct{}) (text, errText string)
	laneStopN int
	notified  []string
	// stopFn, when set, decides whether a stop of a lane's turn is carried
	// out (n: how many stops that lane has had, this one included).
	stopFn   func(lane string, n int) bool
	laneAsks map[string]int
	// startErr fails a lane's turn before it starts.
	startErr func(lane string) error
	// unstored: a turn's message is not in the lane yet when it is stopped.
	unstored bool

	// Every broadcast, under its own lock: the orchestrator may broadcast
	// while a test holds mu.
	evMu   sync.Mutex
	events []fakeEvent
}

type fakeEvent struct {
	typ  string
	data any
}

// roomGenerating is every thread_generating sent for threadID.
func (f *fakeHost) roomGenerating(threadID string) []map[string]any {
	f.evMu.Lock()
	defer f.evMu.Unlock()
	var out []map[string]any
	for _, e := range f.events {
		if m, ok := e.data.(map[string]any); ok && e.typ == "thread_generating" && m["id"] == threadID {
			out = append(out, m)
		}
	}
	return out
}

func (f *fakeHost) clearEvents() {
	f.evMu.Lock()
	f.events = nil
	f.evMu.Unlock()
}

// human appends a human message to the fake room log.
func (f *fakeHost) human(text string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgSeq++
	f.seq++
	id := "h_" + strconv.Itoa(f.msgSeq)
	f.log = append(f.log, RoomLine{ID: id, Kind: "human", Text: text, Seq: f.seq, At: time.Now()})
	return id
}

// say records a finished bot turn's reply under id, as the thread would.
func (f *fakeHost) say(id, botID, slug, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.msgTexts == nil {
		f.msgTexts = map[string]string{}
	}
	f.msgTexts[id] = text
	f.seq++
	f.log = append(f.log, RoomLine{ID: id, Kind: "bot", BotID: botID, Name: slug, Slug: slug, Text: text, Seq: f.seq, At: time.Now()})
}

type postedMsg struct {
	threadID string
	text     string
	botID    string
	source   string
	model    string // what the author says it was written with
}

func (f *fakeHost) CreateRoomThread(ctx context.Context, title, _, _ string) (string, error) {
	f.mu.Lock()
	f.msgSeq++
	id := "room_th_" + strconv.Itoa(f.msgSeq)
	f.mu.Unlock()
	_, err := f.db.ExecContext(ctx, `INSERT INTO chat_threads (id, title, created_at, updated_at) VALUES (?, ?, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, id, title)
	return id, err
}

func (f *fakeHost) RenameThread(_ context.Context, _, _ string) error { return f.threadErr }
func (f *fakeHost) DeleteThread(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.threadErr != nil {
		return f.threadErr
	}
	delete(f.lanes, id)
	return nil
}
func (f *fakeHost) ThreadModel(_ context.Context, _ string) string { return "p:m" }
func (f *fakeHost) DefaultModel(_ context.Context) string          { return "p:m" }
func (f *fakeHost) IsGenerating(threadID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, lane := f.lanes[threadID]; lane {
		return f.laneStops[threadID] != nil
	}
	return f.generating
}
func (f *fakeHost) StopGeneration(threadID string) {
	f.mu.Lock()
	stop, lane := f.laneStops[threadID]
	if lane && f.stopFn != nil {
		if f.laneAsks == nil {
			f.laneAsks = map[string]int{}
		}
		f.laneAsks[threadID]++
		if !f.stopFn(threadID, f.laneAsks[threadID]) {
			f.mu.Unlock()
			return // the turn runs on, as Node's did when the stop never got there
		}
	}
	if lane {
		delete(f.laneStops, threadID)
		close(stop)
		f.laneStopN++
	} else {
		f.stops++
		f.generating = false
	}
	orch := f.orch
	f.mu.Unlock()
	if lane && orch != nil {
		frame, _ := json.Marshal(map[string]any{"type": "generation_stopped", "data": map[string]any{"threadId": threadID}})
		orch.ObserveThreadEvent(frame)
	}
}
func (f *fakeHost) StartBotTurn(_ context.Context, opts StartBotTurnOpts) error {
	f.mu.Lock()
	_, lane := f.lanes[opts.ThreadID]
	if lane && f.startErr != nil {
		if err := f.startErr(opts.ThreadID); err != nil {
			f.mu.Unlock()
			return err
		}
	}
	if lane {
		if _, busy := f.laneStops[opts.ThreadID]; busy {
			f.mu.Unlock()
			return fmt.Errorf("thread %s is busy", opts.ThreadID)
		}
		if f.laneStops == nil {
			f.laneStops = map[string]chan struct{}{}
		}
		if f.laneTexts == nil {
			f.laneTexts = map[string][]string{}
		}
		f.laneStops[opts.ThreadID] = make(chan struct{})
		if !f.unstored {
			f.laneTexts[opts.ThreadID] = append(f.laneTexts[opts.ThreadID], opts.UserText)
		}
	}
	f.startedTurns = append(f.startedTurns, opts)
	fn := f.turnFn
	stop := f.laneStops[opts.ThreadID]
	f.mu.Unlock()
	if lane && fn != nil {
		go func() {
			text, errText := fn(opts, stop)
			f.endLane(opts.ThreadID, stop, text, errText)
		}()
	}
	return nil
}

// finishLane ends the turn running in botID's lane in room with text.
func (f *fakeHost) finishLane(room, botID, text string) bool {
	f.mu.Lock()
	lane := ""
	for id, rb := range f.lanes {
		if rb[0] == room && rb[1] == botID {
			lane = id
		}
	}
	stop := f.laneStops[lane]
	f.mu.Unlock()
	if stop == nil {
		return false
	}
	f.endLane(lane, stop, text, "")
	return true
}

// endLane is the lane thread's end of turn, unless it was stopped.
func (f *fakeHost) endLane(lane string, stop chan struct{}, text, errText string) {
	f.mu.Lock()
	if f.laneStops[lane] != stop {
		f.mu.Unlock()
		return // stopped: generation_stopped went out instead
	}
	delete(f.laneStops, lane)
	f.msgSeq++
	id := "lane_msg_" + strconv.Itoa(f.msgSeq)
	if f.msgTexts == nil {
		f.msgTexts = map[string]string{}
	}
	f.msgTexts[id] = text
	orch := f.orch
	f.mu.Unlock()
	typ := "generation_completed"
	data := map[string]any{"threadId": lane, "assistantMessageId": id, "model": "p:m", "usage": map[string]any{"inputTokens": 100, "outputTokens": 50}}
	if errText != "" {
		typ, data = "generation_error", map[string]any{"threadId": lane, "error": errText}
	}
	frame, _ := json.Marshal(map[string]any{"type": typ, "data": data})
	if orch != nil {
		orch.ObserveThreadEvent(frame)
	}
}

// laneOf is botID's lane thread in room ("" before its first turn).
func (f *fakeHost) laneOf(room, botID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, rb := range f.lanes {
		if rb[0] == room && rb[1] == botID {
			return id
		}
	}
	return ""
}

func (f *fakeHost) RoomLanes(_ context.Context, room string) map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for id, rb := range f.lanes {
		if rb[0] == room {
			out[rb[1]] = id
		}
	}
	return out
}

func (f *fakeHost) CreateRoomLane(_ context.Context, room, botID, _, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lanes == nil {
		f.lanes = map[string][2]string{}
	}
	f.msgSeq++
	id := "lane_" + strconv.Itoa(f.msgSeq)
	f.lanes[id] = [2]string{room, botID}
	return id, nil
}

func (f *fakeHost) ThreadMessageCount(_ context.Context, threadID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.laneTexts[threadID])
}

func (f *fakeHost) NotifyRoomReply(_ context.Context, _, messageID string) {
	f.mu.Lock()
	f.notified = append(f.notified, messageID)
	f.mu.Unlock()
}

func (f *fakeHost) PostRoomMessage(_ context.Context, threadID, text string, author *BotAuthorMeta, _ map[string]any, source string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgSeq++
	bid, ran := "", ""
	if author != nil {
		bid, ran = author.BotID, author.Model
	}
	id := "msg_" + strconv.Itoa(f.msgSeq)
	f.posted = append(f.posted, postedMsg{threadID: threadID, text: text, botID: bid, source: source, model: ran})
	if f.msgTexts == nil {
		f.msgTexts = map[string]string{}
	}
	f.msgTexts[id] = text
	kind := "bot"
	if source == "room-system" {
		kind = "system"
	}
	slug := ""
	if author != nil {
		slug = author.Slug
	}
	f.seq++
	f.log = append(f.log, RoomLine{ID: id, Kind: kind, BotID: bid, Name: slug, Slug: slug, Text: text, Seq: f.seq, At: time.Now()})
	return id
}

func (f *fakeHost) MessageText(_ context.Context, messageID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.msgTexts[messageID]
}

func (f *fakeHost) RecentTranscript(_ context.Context, _ string, _ int) string { return "" }
func (f *fakeHost) RoomLog(_ context.Context, _ string, limit int) []RoomLine {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []RoomLine
	for _, l := range f.log {
		if _, gone := f.hidden[l.ID]; !gone {
			out = append(out, l)
		}
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}
func (f *fakeHost) RepeatOf(_ context.Context, _, _ string) string { return "" }
func (f *fakeHost) HideMessage(_ context.Context, id, reason string) {
	f.mu.Lock()
	if f.hidden == nil {
		f.hidden = map[string]string{}
	}
	f.hidden[id] = reason
	f.mu.Unlock()
}
func (f *fakeHost) SmallText(ctx context.Context, _, prompt, model string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.smallCalls++
	f.smallSession = llmsession.From(ctx)
	f.smallPrompt = prompt
	f.smallModels = append(f.smallModels, model)
	if f.smallFn != nil {
		return f.smallFn(prompt, model)
	}
	if model != "" {
		return f.smallByModel[model]
	}
	return f.smallReply
}
func (f *fakeHost) CostOf(_ context.Context, _ string, _ map[string]any) float64 {
	return f.nextCost
}
func (f *fakeHost) Broadcast(_ context.Context, typ string, data any) {
	f.evMu.Lock()
	f.events = append(f.events, fakeEvent{typ, data})
	f.evMu.Unlock()
}
func (f *fakeHost) DispatchTask(_ context.Context, in DispatchGoalTaskInput) (*DispatchedRunInfo, error) {
	f.mu.Lock()
	f.dispatched = append(f.dispatched, in)
	f.mu.Unlock()
	return &DispatchedRunInfo{ID: "run_" + in.GoalTaskID, ThreadID: "th_" + in.GoalTaskID, Status: "running"}, nil
}

func waitForCondition(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for condition")
}

func TestOrchestratorSchedulingMentionsCircuitBreakersAndGoalDispatch(t *testing.T) {
	ctx := context.Background()
	db, dir := openTestDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	_, _ = reg.EnsureDefaultBot(ctx, "")
	des, err := reg.CreateBotFromTemplate(ctx, "designer", CreateBotInput{})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := reg.CreateBotFromTemplate(ctx, "developer", CreateBotInput{})
	if err != nil {
		t.Fatal(err)
	}

	host := &fakeHost{db: db, nextCost: 0.25, msgTexts: map[string]string{}}
	orch := NewOrchestrator(reg)
	orch.Attach(host)

	budget := 0.50
	room, err := orch.CreateRoom(ctx, CreateRoomInput{
		Title:               "Launch War Room",
		Mode:                "lead", // ignored: new rooms are group chats
		MemberBotIDs:        []string{DefaultBotID, des.ID, dev.ID},
		LeadBotID:           DefaultBotID,
		MaxConsecutiveTurns: 2,
		BudgetUsd:           &budget,
	})
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	if len(room.Members) != 3 {
		t.Fatalf("expected 3 members, got %d", len(room.Members))
	}

	if room.Mode != "group" {
		t.Fatalf("new room mode = %q, want group", room.Mode)
	}

	// 1. A human message wakes every member at once: each thinks in a lane
	// of its own, so all three turns are running before any of them ends.
	fastRoomTiming(t, orch)
	host.mu.Lock()
	host.orch = orch
	release := make(chan struct{})
	host.turnFn = func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		select {
		case <-release:
		case <-stop:
			return "", ""
		}
		return "Plan from " + opts.BotID, ""
	}
	host.mu.Unlock()
	host.human("Let's plan the launch.")
	if err := orch.OnUserMessage(ctx, room.ThreadID, "", "Let's plan the launch."); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 2*time.Second, func() bool {
		host.mu.Lock()
		defer host.mu.Unlock()
		return len(host.startedTurns) == 3
	})
	host.mu.Lock()
	lanes := map[string]bool{}
	for _, st := range host.startedTurns {
		if st.ThreadID == room.ThreadID || st.RoomThreadID != room.ThreadID {
			t.Fatalf("turn ran on %s for room %s, want a lane of the room", st.ThreadID, st.RoomThreadID)
		}
		lanes[st.ThreadID] = true
	}
	host.mu.Unlock()
	if len(lanes) != 3 {
		t.Fatalf("turns shared lanes: %v", lanes)
	}
	if rt, _ := orch.GetRoom(ctx, room.ThreadID); rt == nil || len(rt.Runtime.ThinkingBotIDs) != 3 {
		t.Fatalf("runtime = %+v, want three thinking", rt.Runtime)
	}

	// 2-3. They finish; each turn costs 0.25 and the 0.50 budget is spent
	// by the second reply: the room pauses, and the rest is stopped.
	close(release)
	waitForCondition(t, 2*time.Second, func() bool {
		updated, err := orch.GetRoom(ctx, room.ThreadID)
		return err == nil && updated != nil && updated.Paused
	})
	waitForCondition(t, 2*time.Second, func() bool {
		r, _ := orch.GetRoom(ctx, room.ThreadID)
		return r != nil && len(r.Runtime.ThinkingBotIDs) == 0
	})

	// 4. Goal DAG parallel dispatch + completion cascade.
	_, err = orch.Goals.UpsertGoal(ctx, room.ThreadID, UpsertGoalInput{
		Title:           "Build Hero",
		Objective:       "Design then code hero",
		RequireApproval: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t1, err := orch.Goals.AddTask(ctx, room.ThreadID, AddGoalTaskInput{Title: "Mockup", OwnerBotID: des.ID})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := orch.Goals.AddTask(ctx, room.ThreadID, AddGoalTaskInput{Title: "Implement", OwnerBotID: dev.ID, DependsOn: []string{t1.ID}})
	if err != nil {
		t.Fatal(err)
	}
	goal, dispatched, err := orch.ApproveAndStartGoal(ctx, room.ThreadID)
	if err != nil {
		t.Fatalf("ApproveAndStartGoal: %v", err)
	}
	if goal.Status != "executing" || len(dispatched) != 1 {
		t.Fatalf("expected 1 task dispatched, got status=%s dispatched=%d", goal.Status, len(dispatched))
	}

	// Complete t1 -> automatically dispatches t2!
	orch.OnBackgroundRunFinished(ctx, room.ThreadID, t1.ID, "run_"+t1.ID, "th_"+t1.ID, "done", "Hero mockup exported", "")
	host.mu.Lock()
	if len(host.dispatched) != 2 || host.dispatched[1].GoalTaskID != t2.ID {
		t.Fatalf("expected t2 dispatched after t1 finished, got %+v", host.dispatched)
	}
	host.mu.Unlock()

	// Complete t2 -> goal moves to review!
	orch.OnBackgroundRunFinished(ctx, room.ThreadID, t2.ID, "run_"+t2.ID, "th_"+t2.ID, "done", "Hero implemented", "")
	gFinal, err := orch.Goals.GetActiveGoal(ctx, room.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if gFinal.Status != "review" {
		t.Fatalf("expected goal status=review once all tasks done, got %q", gFinal.Status)
	}
}

func TestGoalFailedDependencyWakesRoomBotsWhenBlocked(t *testing.T) {
	ctx := context.Background()
	db, dir := openTestDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	_, _ = reg.EnsureDefaultBot(ctx, "th_main")
	des, err := reg.CreateBot(ctx, CreateBotInput{Name: "Des", Slug: "des"})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := reg.CreateBot(ctx, CreateBotInput{Name: "Dev", Slug: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	orch := NewOrchestrator(reg)
	fastRoomTiming(t, orch)
	host := &fakeHost{db: db}
	orch.Attach(host)

	room, err := orch.CreateRoom(ctx, CreateRoomInput{
		Title:        "Blocked DAG Room",
		MemberBotIDs: []string{des.ID, dev.ID},
		LeadBotID:    des.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := orch.Goals.UpsertGoal(ctx, room.ThreadID, UpsertGoalInput{Title: "Ship", LeadBotID: des.ID}); err != nil {
		t.Fatal(err)
	}
	t1, err := orch.Goals.AddTask(ctx, room.ThreadID, AddGoalTaskInput{Title: "Design", OwnerBotID: des.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := orch.Goals.AddTask(ctx, room.ThreadID, AddGoalTaskInput{Title: "Build", OwnerBotID: dev.ID, DependsOn: []string{t1.ID}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := orch.ApproveAndStartGoal(ctx, room.ThreadID); err != nil {
		t.Fatal(err)
	}

	orch.OnBackgroundRunFinished(ctx, room.ThreadID, t1.ID, "run_"+t1.ID, "th_"+t1.ID, "failed", "", "Interrupted (Alma quit while it ran)")

	orch.mu.Lock()
	st := orch.rooms[room.ThreadID]
	woke := st != nil && st.activeLocked()
	orch.mu.Unlock()
	if !woke {
		t.Fatal("expected room bots to wake when remaining todo tasks are blocked on a failed dependency")
	}
}

func TestRoutesAndTurnTokenAntiSpoofing(t *testing.T) {
	ctx := context.Background()
	db, dir := openTestDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	_, _ = reg.EnsureDefaultBot(ctx, "th_main")
	orch := NewOrchestrator(reg)
	host := &fakeHost{db: db}
	orch.Attach(host)

	r := router.New("")
	Register(r, RoutesDeps{
		Orchestrator: orch,
		EnsureDMThread: func(_ context.Context, bot *BotProfile) (string, error) {
			tid := "dm_" + bot.ID
			_, _ = reg.UpdateBot(ctx, bot.ID, UpdateBotInput{DmThreadID: &tid})
			return tid, nil
		},
		MainThreadID: func(context.Context) string { return "th_main2" },
		NewDMThread: func(context.Context, *BotProfile) (string, string, bool, error) {
			return "dm_new", "dm_old", true, nil
		},
		PastDMThreads: func(context.Context, *BotProfile) ([]any, error) {
			return []any{map[string]any{"threadId": "dm_old"}}, nil
		},
		ConsultBot: func(_ context.Context, target *BotProfile, question, _ string) (string, error) {
			return "Answer from " + target.Slug + ": " + question, nil
		},
	})

	doReq := func(method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		var raw []byte
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
			raw = buf.Bytes()
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		rt := r.Lookup(req)
		if rt == nil {
			t.Fatalf("route not found: %s %s", method, path)
		}
		if err := rt.Handler(rec, req, raw, false); err != nil {
			t.Fatalf("handler error on %s %s: %v", method, path, err)
		}
		return rec
	}

	// User creates a bot from template -> 200.
	rec := doReq("POST", "/api/bots/from-template", map[string]any{"templateId": "designer"}, nil)
	if rec.Code != 200 {
		t.Fatalf("POST /api/bots/from-template: %d %s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	desID, _ := created["id"].(string)
	if desID == "" {
		t.Fatalf("expected created bot id, got %s", rec.Body.String())
	}

	// Issue a turn token for Alma.
	almaTok := orch.Tokens.Issue(TurnTokenIdentity{BotID: DefaultBotID, ThreadID: "th_1"})

	// Tool turn trying to create a bot -> 403!
	rec = doReq("POST", "/api/bots", map[string]any{"name": "Rogue"}, map[string]string{
		"X-Alma-Turn-Token": almaTok,
	})
	if rec.Code != 403 {
		t.Fatalf("expected 403 when bot tries to create bot, got %d %s", rec.Code, rec.Body.String())
	}

	// Tool turn trying to edit another bot's SOUL -> 403!
	rec = doReq("PUT", "/api/bots/"+desID+"/soul", map[string]any{"content": "hijacked"}, map[string]string{
		"X-Alma-Turn-Token": almaTok,
	})
	if rec.Code != 403 {
		t.Fatalf("expected 403 when alma edits designer SOUL, got %d %s", rec.Code, rec.Body.String())
	}

	// Starting over is the user's to do, not a turn's -> 403!
	rec = doReq("POST", "/api/bots/"+desID+"/dm/new", map[string]any{}, map[string]string{
		"X-Alma-Turn-Token": almaTok,
	})
	if rec.Code != 403 {
		t.Fatalf("expected 403 when a turn starts a bot's chat over, got %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq("POST", "/api/bots/"+desID+"/dm/new", map[string]any{}, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"threadId":"dm_new"`) || !strings.Contains(rec.Body.String(), `"previousThreadId":"dm_old"`) {
		t.Fatalf("new chat: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq("GET", "/api/bots/"+desID+"/dm/past", nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"threadId":"dm_old"`) {
		t.Fatalf("past chats: %d %s", rec.Code, rec.Body.String())
	}
	// The default bot's chat is Alma's main conversation, wherever that is now.
	if rec = doReq("GET", "/api/bots", nil, nil); !strings.Contains(rec.Body.String(), `"dmThreadId":"th_main2"`) {
		t.Fatalf("the default bot stayed in the chat left behind: %s", rec.Body.String())
	}

	// Designer editing its OWN SOUL with valid token -> 200!
	desTok := orch.Tokens.Issue(TurnTokenIdentity{BotID: desID, ThreadID: "th_2"})
	rec = doReq("PUT", "/api/bots/"+desID+"/soul", map[string]any{"content": "# Designer Evolved"}, map[string]string{
		"X-Alma-Turn-Token": desTok,
	})
	if rec.Code != 200 {
		t.Fatalf("expected 200 when designer edits own SOUL, got %d %s", rec.Code, rec.Body.String())
	}

	// Its own USER.md is the user's to write; saved blank it is gone.
	if rec = doReq("GET", "/api/bots/"+desID, nil, nil); !strings.Contains(rec.Body.String(), `"user":""`) {
		t.Fatalf("a bot says whether it has a USER.md of its own: %s", rec.Body.String())
	}
	if rec = doReq("PUT", "/api/bots/"+desID+"/user", map[string]any{"content": "x"}, map[string]string{"X-Alma-Turn-Token": desTok}); rec.Code != 403 {
		t.Fatalf("a turn rewrote who the bot talks with: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq("PUT", "/api/bots/"+desID+"/user", map[string]any{"content": "Sam, my partner"}, nil)
	if rec.Code != 200 {
		t.Fatalf("USER.md: %d %s", rec.Code, rec.Body.String())
	}
	if rec = doReq("GET", "/api/bots/"+desID, nil, nil); !strings.Contains(rec.Body.String(), `"user":"Sam, my partner"`) {
		t.Fatalf("USER.md didn't stay: %s", rec.Body.String())
	}
	if rec = doReq("PUT", "/api/bots/"+desID+"/user", map[string]any{"content": " \n"}, nil); rec.Code != 200 {
		t.Fatalf("blank USER.md: %d %s", rec.Code, rec.Body.String())
	}
	des, err := reg.GetBot(context.Background(), desID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(des.SoulPath), "USER.md")); !os.IsNotExist(err) {
		t.Fatalf("a blank USER.md was kept (%v)", err)
	}
	if rec = doReq("PUT", "/api/bots/"+DefaultBotID+"/user", map[string]any{"content": "x"}, nil); rec.Code != 400 {
		t.Fatalf("the default bot's USER.md is the shared one: %d %s", rec.Code, rec.Body.String())
	}
	if rec = doReq("GET", "/api/bots/"+DefaultBotID, nil, nil); strings.Contains(rec.Body.String(), `"user":`) {
		t.Fatalf("the default bot offers a USER.md of its own: %s", rec.Body.String())
	}

	// Forged/invalid token on tool call -> 401 on resolveCallerBotID!
	rec = doReq("POST", "/api/bots/proposals", map[string]any{"name": "Ghost"}, map[string]string{
		"X-Alma-Turn-Token": "invalid-token",
	})
	if rec.Code != 401 {
		t.Fatalf("expected 401 on invalid turn token, got %d %s", rec.Code, rec.Body.String())
	}

	// Valid token proposing a bot -> 200!
	rec = doReq("POST", "/api/bots/proposals", map[string]any{"name": "Copywriter", "reason": "Need docs"}, map[string]string{
		"X-Alma-Turn-Token": desTok,
	})
	if rec.Code != 200 {
		t.Fatalf("expected 200 on bot proposal, got %d %s", rec.Code, rec.Body.String())
	}

	// Consult endpoint -> 200.
	rec = doReq("POST", "/api/bots/"+desID+"/consult", map[string]any{"question": "Red or blue?"}, map[string]string{
		"X-Alma-Turn-Token": almaTok,
	})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Red or blue?") {
		t.Fatalf("consult failed: %d %s", rec.Code, rec.Body.String())
	}

	// Room creation accepts both memberBotIds and memberIds.
	rec = doReq("POST", "/api/rooms", map[string]any{
		"title":        "Design Sync",
		"mode":         "roundtable",
		"memberBotIds": []string{DefaultBotID, desID},
	}, nil)
	if rec.Code != 200 {
		t.Fatalf("POST /api/rooms failed: %d %s", rec.Code, rec.Body.String())
	}
	var roomResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &roomResp)
	roomID, _ := roomResp["threadId"].(string)
	if roomID == "" {
		t.Fatalf("expected room threadId, got %s", rec.Body.String())
	}

	// Tool turn trying to raise room budget -> 403!
	rec = doReq("PUT", "/api/rooms/"+roomID, map[string]any{"budgetUsd": 999}, map[string]string{
		"X-Alma-Turn-Token": desTok,
	})
	if rec.Code != 403 {
		t.Fatalf("expected 403 when bot changes room budget, got %d %s", rec.Code, rec.Body.String())
	}

	// Tool turn posting to room -> 200 with verified bot identity.
	rec = doReq("POST", "/api/rooms/"+roomID+"/post", map[string]any{"text": "Uploaded wireframes"}, map[string]string{
		"X-Alma-Turn-Token": desTok,
	})
	if rec.Code != 200 {
		t.Fatalf("expected 200 on room post, got %d %s", rec.Code, rec.Body.String())
	}
}

// A shell Node runs for a plain chat's turn has no turn token; `alma bot
// propose` from it speaks as Alma (Discord: jujuxia). A room, another bot's
// thread, an unknown thread or a wrong token is still refused.
func TestPlainChatToolCallSpeaksAsAlma(t *testing.T) {
	ctx := context.Background()
	db, dir := openTestDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	_, _ = reg.EnsureDefaultBot(ctx, "th_main")
	orch := NewOrchestrator(reg)
	orch.Attach(&fakeHost{db: db})
	threads := map[string][2]string{ // id → bot, room
		"th_plain": {"", ""},
		"th_alma":  {DefaultBotID, ""},
		"th_room":  {"", "room"},
		"th_other": {"b_designer", ""},
	}
	r := router.New("")
	Register(r, RoutesDeps{
		Orchestrator: orch,
		ThreadBot: func(_ context.Context, id string) (string, bool, bool) {
			v, ok := threads[id]
			return v[0], v[1] != "", ok
		},
	})
	propose := func(headers map[string]string) int {
		raw, _ := json.Marshal(map[string]any{"name": "Helper", "reason": "try"})
		req := httptest.NewRequest("POST", "/api/bots/proposals", bytes.NewReader(raw))
		req.Header.Set("X-Alma-Tool-Call-Id", "call_1")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		if err := r.Lookup(req).Handler(rec, req, raw, false); err != nil {
			t.Fatal(err)
		}
		return rec.Code
	}
	for _, c := range []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"plain chat", map[string]string{"X-Alma-Thread-Id": "th_plain"}, 200},
		{"Alma's chat", map[string]string{"X-Alma-Thread-Id": "th_alma"}, 200},
		{"no thread", nil, 401},
		{"unknown thread", map[string]string{"X-Alma-Thread-Id": "th_gone"}, 401},
		{"room", map[string]string{"X-Alma-Thread-Id": "th_room"}, 401},
		{"another bot's thread", map[string]string{"X-Alma-Thread-Id": "th_other"}, 401},
		{"wrong token", map[string]string{"X-Alma-Thread-Id": "th_plain", "X-Alma-Turn-Token": "forged"}, 401},
	} {
		if got := propose(c.headers); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}
