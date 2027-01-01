package bots

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/personal"
)

// BotRoomMemberView is a bot participating in a collaborative Room.
type BotRoomMemberView struct {
	BotID       string  `json:"botId"`
	Slug        string  `json:"slug"`
	Name        string  `json:"name"`
	Avatar      *string `json:"avatar,omitempty"`
	Color       string  `json:"color"`
	Description string  `json:"description"`
	Role        string  `json:"role"` // lead | member | reviewer
	Enabled     bool    `json:"enabled"`
	JoinedAt    string  `json:"joinedAt"`
}

// BotRoomRuntime is a Room's live state. Every member thinks on its own,
// so ThinkingBotIDs (oldest first) is everyone writing a reply right now;
// SpeakingBotIDs is the same list, and SpeakingBotID its first entry, for
// clients from before concurrent rooms. QueuedBotIDs is always empty.
type BotRoomRuntime struct {
	SpeakingBotID       *string  `json:"speakingBotId,omitempty"`
	ThinkingBotIDs      []string `json:"thinkingBotIds"`
	SpeakingBotIDs      []string `json:"speakingBotIds"`
	QueuedBotIDs        []string `json:"queuedBotIds"`
	ConsecutiveBotTurns int      `json:"consecutiveBotTurns"`
}

// BotRoomSummary is the wire shape returned by /api/rooms*.
type BotRoomSummary struct {
	ThreadID            string              `json:"threadId"`
	Title               string              `json:"title"`
	Description         string              `json:"description"`
	Mode                string              `json:"mode"` // group (old rooms: manual | lead | roundtable)
	LeadBotID           *string             `json:"leadBotId,omitempty"`
	MaxConsecutiveTurns int                 `json:"maxConsecutiveTurns"`
	BudgetUsd           *float64            `json:"budgetUsd,omitempty"`
	SpentUsd            float64             `json:"spentUsd"`
	Paused              bool                `json:"paused"`
	PauseReason         *string             `json:"pauseReason,omitempty"`
	ActiveGoalID        *string             `json:"activeGoalId,omitempty"`
	CreatedAt           string              `json:"createdAt"`
	UpdatedAt           string              `json:"updatedAt"`
	Members             []BotRoomMemberView `json:"members"`
	Goal                *BotGoal            `json:"goal,omitempty"`
	Runtime             BotRoomRuntime      `json:"runtime"`
}

// CreateRoomInput creates a new collaborative Bot Room bound 1:1 to a thread.
type CreateRoomInput struct {
	Title               string   `json:"title"`
	Description         string   `json:"description,omitempty"`
	Mode                string   `json:"mode,omitempty"`
	MemberBotIDs        []string `json:"memberBotIds,omitempty"`
	LeadBotID           string   `json:"leadBotId,omitempty"`
	ReviewerBotIDs      []string `json:"reviewerBotIds,omitempty"`
	MaxConsecutiveTurns int      `json:"maxConsecutiveTurns,omitempty"`
	BudgetUsd           *float64 `json:"budgetUsd,omitempty"`
	WorkspaceID         string   `json:"workspaceId,omitempty"`
}

// UpdateRoomInput patches room metadata and controls.
type UpdateRoomInput struct {
	Title               *string
	Description         *string
	Mode                *string
	LeadBotID           *string
	ClearLead           bool
	MaxConsecutiveTurns *int
	BudgetUsd           *float64
	ClearBudget         bool
	Paused              *bool
	PauseReason         *string
	ClearPauseReason    bool
	// KeepBotID, when Pausing is true, is the bot whose active turn in this
	// room called pause: other members are stopped while this bot finishes
	// and posts its current turn before the room stays paused.
	KeepBotID string
}

// StartBotTurnOpts launches one bot turn on a room or Team channel thread.
type StartBotTurnOpts struct {
	ThreadID         string
	Model            string
	BotID            string
	RoomThreadID     string
	Source           string // "bot-room" | "team-bot"
	EphemeralContext string
	// UserText, when set, is the turn's new user message (a room lane is
	// shown the room's new messages this way); else the turn continues the
	// thread as it stands.
	UserText  string
	FileParts []any
}

// DispatchGoalTaskInput requests a background run for one goal task.
type DispatchGoalTaskInput struct {
	Title          string
	Task           string
	BotID          string
	RoomThreadID   string
	GoalTaskID     string
	SourceThreadID string
	Model          string
}

// DispatchedRunInfo summarizes a dispatched background run.
type DispatchedRunInfo struct {
	ID       string
	ThreadID string
	Status   string
	Raw      any
}

// RoomHost decouples Orchestrator from server-go's concrete server/threads types.
type RoomHost interface {
	CreateRoomThread(ctx context.Context, title, model, workspaceID string) (string, error)
	RenameThread(ctx context.Context, threadID, title string) error
	DeleteThread(ctx context.Context, threadID string) error
	ThreadModel(ctx context.Context, threadID string) string
	DefaultModel(ctx context.Context) string
	IsGenerating(threadID string) bool
	StopGeneration(threadID string)
	StartBotTurn(ctx context.Context, opts StartBotTurnOpts) error
	PostRoomMessage(ctx context.Context, threadID, text string, botAuthor *BotAuthorMeta, personalMeta map[string]any, source string) string
	MessageText(ctx context.Context, messageID string) string
	RecentTranscript(ctx context.Context, threadID string, limit int) string
	// RoomLog returns the newest limit visible messages of a room, oldest
	// first, without hidden (held, passed, repeated) or empty rows.
	RoomLog(ctx context.Context, threadID string, limit int) []RoomLine
	RepeatOf(ctx context.Context, threadID, messageID string) string
	HideMessage(ctx context.Context, messageID, reason string)
	SmallText(ctx context.Context, system, prompt, model string) string
	CostOf(ctx context.Context, model string, usage map[string]any) float64
	Broadcast(ctx context.Context, typ string, data any)
	DispatchTask(ctx context.Context, in DispatchGoalTaskInput) (*DispatchedRunInfo, error)
	// RoomLanes is each member's hidden lane thread in a room (botID →
	// thread id); CreateRoomLane makes one.
	RoomLanes(ctx context.Context, roomThreadID string) map[string]string
	CreateRoomLane(ctx context.Context, roomThreadID, botID, title, model string) (string, error)
	ThreadMessageCount(ctx context.Context, threadID string) int
	// NotifyRoomReply tells the owner's devices a bot replied in a room.
	NotifyRoomReply(ctx context.Context, roomThreadID, messageID string)
}

type floorState struct {
	queue               []string
	speakingBotID       string
	consecutiveBotTurns int
	consecutivePasses   int
	pumping             bool
	kind                string // "team"
	maxTurns            int
	teamContext         string
}

var (
	// group is the human-like group chat every new room uses; lead,
	// roundtable and manual are kept only so old rooms read back unchanged.
	validRoomModes = map[string]bool{"group": true, "manual": true, "lead": true, "roundtable": true}
	validRoles     = map[string]bool{"lead": true, "member": true, "reviewer": true}
	jsonObjRE      = lazyre.New(`\{[\s\S]*\}`)
)

func clampTurnCap(n, fallback int) int {
	if n <= 0 {
		return fallback
	}
	if n > 20 {
		return 20
	}
	return n
}

// Orchestrator schedules multi-bot Rooms, Team-channel bots, and Goal DAG execution.
type Orchestrator struct {
	Registry *Registry
	Goals    *GoalBoard
	Tokens   *TurnTokenStore

	mu     sync.Mutex
	host   RoomHost
	floors map[string]*floorState // Team channels

	// Concurrent rooms (room_lanes.go).
	rooms      map[string]*roomLaneState
	laneOwners map[string]*roomRunner   // lane thread → its runner
	laneWaits  map[string]chan laneDone // lane thread → the run waiting for its turn to end
	laneLeft   map[string]bool          // lanes a stopped turn had not left in time
	laneSeen   map[string]time.Time     // lane thread → its turn's newest sign of life
	bigSem     roomSem
	triageSem  roomSem
	pacer      *adaptivePacer
}

// NewOrchestrator constructs an Orchestrator with its own GoalBoard and TurnTokenStore.
func NewOrchestrator(reg *Registry) *Orchestrator {
	o := &Orchestrator{
		Registry: reg,
		Goals:    NewGoalBoard(reg),
		Tokens:   NewTurnTokenStore(),
		floors:   make(map[string]*floorState),
	}
	o.laneInitLocked()
	o.Goals.SetOnChange(func(roomThreadID string) {
		o.emitRoomChanged(context.Background(), roomThreadID)
	})
	if reg != nil {
		reg.AddOnChange(func() {
			o.emitBotsChanged(context.Background())
		})
	}
	return o
}

// Attach connects the server host implementation.
func (o *Orchestrator) Attach(host RoomHost) {
	o.mu.Lock()
	o.host = host
	o.mu.Unlock()
}

func (o *Orchestrator) getHost() RoomHost {
	o.mu.Lock()
	h := o.host
	o.mu.Unlock()
	return h
}

// emitRoomChanged tells clients to reread the room. It carries the members
// thinking now, so a client can light them up without the reread (which
// may come back after the next change). o.mu must not be held.
func (o *Orchestrator) emitRoomChanged(ctx context.Context, threadID string) {
	if h := o.getHost(); h != nil {
		if threadID != "" {
			h.Broadcast(ctx, "room_state_changed", map[string]any{"threadId": threadID, "thinkingBotIds": o.roomRuntime(threadID).ThinkingBotIDs})
		} else {
			h.Broadcast(ctx, "room_state_changed", map[string]any{})
		}
	}
}

// emitBotsChanged tells clients to reread bots, proposals, and group
// memberships. o.mu must not be held.
func (o *Orchestrator) emitBotsChanged(ctx context.Context) {
	if h := o.getHost(); h != nil {
		h.Broadcast(ctx, "bot_state_changed", map[string]any{})
	}
}

// SpeakingBotID returns the currently speaking bot ID for threadID ("" if none).
func (o *Orchestrator) SpeakingBotID(threadID string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if fl := o.floors[threadID]; fl != nil {
		return fl.speakingBotID
	}
	return ""
}

// IsRoom reports whether threadID is a Bot Room.
func (o *Orchestrator) IsRoom(ctx context.Context, threadID string) bool {
	if threadID == "" {
		return false
	}
	db, err := o.Registry.db(ctx)
	if err != nil {
		return false
	}
	var one int
	return db.QueryRowContext(ctx, `SELECT 1 FROM bot_rooms WHERE thread_id = ? LIMIT 1`, threadID).Scan(&one) == nil
}

// ListRooms lists all Bot Rooms newest-updated first.
func (o *Orchestrator) ListRooms(ctx context.Context) ([]BotRoomSummary, error) {
	db, err := o.Registry.db(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT thread_id FROM bot_rooms ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]BotRoomSummary, 0, len(ids))
	for _, id := range ids {
		if r, err := o.GetRoom(ctx, id); err == nil && r != nil {
			out = append(out, *r)
		}
	}
	return out, nil
}

// GetRoom returns a single hydrated BotRoomSummary or nil.
func (o *Orchestrator) GetRoom(ctx context.Context, threadID string) (*BotRoomSummary, error) {
	if threadID == "" {
		return nil, nil
	}
	db, err := o.Registry.db(ctx)
	if err != nil {
		return nil, err
	}
	var r BotRoomSummary
	var leadID, pauseReason, activeGoal sql.NullString
	var budget sql.NullFloat64
	var paused int
	err = db.QueryRowContext(ctx, `
		SELECT thread_id, title, description, mode, lead_bot_id, max_consecutive_turns,
		       budget_usd, spent_usd, paused, pause_reason, active_goal_id, created_at, updated_at
		FROM bot_rooms WHERE thread_id = ? LIMIT 1`, threadID).Scan(
		&r.ThreadID, &r.Title, &r.Description, &r.Mode, &leadID, &r.MaxConsecutiveTurns,
		&budget, &r.SpentUsd, &paused, &pauseReason, &activeGoal, &r.CreatedAt, &r.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !validRoomModes[r.Mode] {
		r.Mode = "group"
	}
	r.Paused = paused != 0
	if leadID.Valid && leadID.String != "" {
		v := leadID.String
		r.LeadBotID = &v
	}
	if budget.Valid && !math.IsNaN(budget.Float64) {
		v := budget.Float64
		r.BudgetUsd = &v
	}
	if pauseReason.Valid && pauseReason.String != "" {
		v := pauseReason.String
		r.PauseReason = &v
	}
	if activeGoal.Valid && activeGoal.String != "" {
		v := activeGoal.String
		r.ActiveGoalID = &v
	}

	// The roster is read to the end and its rows closed before any bot is
	// looked up. Looking each bot up with the rows still open needs a second
	// connection while holding the first; every member of a room reads its
	// room at once, so a room of four or more took every connection in the
	// pool (store.Open: 4) and waited forever for one more, and the whole
	// server stopped answering (0.4.3004, six-member room).
	type memberRow struct{ botID, role, joinedAt string }
	var roster []memberRow
	mrows, err := db.QueryContext(ctx, `SELECT bot_id, role, joined_at FROM bot_room_members WHERE room_thread_id = ? ORDER BY joined_at ASC, rowid ASC`, threadID)
	if err != nil {
		return nil, err
	}
	for mrows.Next() {
		var m memberRow
		if err := mrows.Scan(&m.botID, &m.role, &m.joinedAt); err != nil {
			mrows.Close()
			return nil, err
		}
		roster = append(roster, m)
	}
	err = mrows.Err()
	mrows.Close()
	if err != nil {
		return nil, err
	}
	r.Members = []BotRoomMemberView{}
	for _, m := range roster {
		bot, _ := o.Registry.GetBot(ctx, m.botID)
		if bot == nil {
			continue
		}
		role := m.role
		if !validRoles[role] {
			role = "member"
		}
		r.Members = append(r.Members, BotRoomMemberView{
			BotID: bot.ID, Slug: bot.Slug, Name: bot.Name, Avatar: bot.Avatar,
			Color: bot.Color, Description: bot.Description, Role: role,
			Enabled: bot.Enabled, JoinedAt: m.joinedAt,
		})
	}
	r.Goal, _ = o.Goals.GetActiveGoal(ctx, threadID)

	r.Runtime = o.roomRuntime(threadID)
	return &r, nil
}

// CreateRoom creates a thread and binds a Bot Room + member roster to it.
func (o *Orchestrator) CreateRoom(ctx context.Context, in CreateRoomInput) (*BotRoomSummary, error) {
	host := o.getHost()
	if host == nil {
		return nil, berr(503, "Room orchestrator is not ready")
	}
	db, err := o.Registry.db(ctx)
	if err != nil {
		return nil, err
	}
	defBot, err := o.Registry.EnsureDefaultBot(ctx, "")
	if err != nil {
		return nil, err
	}

	title := strings.TrimSpace(in.Title)
	if len(title) > 120 {
		title = title[:120]
	}
	desc := strings.TrimSpace(in.Description)
	if len(desc) > 600 {
		desc = desc[:600]
	}
	// Every new room is a group chat; a mode sent by an old client is ignored.
	mode := "group"
	maxTurns := clampTurnCap(in.MaxConsecutiveTurns, 8)
	var budgetVal any
	if in.BudgetUsd != nil && !math.IsNaN(*in.BudgetUsd) && *in.BudgetUsd >= 0 {
		budgetVal = *in.BudgetUsd
	}

	reqIDs := in.MemberBotIDs
	if len(reqIDs) == 0 {
		reqIDs = []string{DefaultBotID}
	}
	var resolved []BotProfile
	seen := map[string]bool{}
	for _, ref := range reqIDs {
		b, err := o.Registry.GetBot(ctx, ref)
		if err != nil {
			return nil, err
		}
		if b == nil {
			return nil, berr(404, fmt.Sprintf("Unknown bot: %s", ref))
		}
		if !seen[b.ID] {
			seen[b.ID] = true
			resolved = append(resolved, *b)
		}
	}
	if len(resolved) == 0 && defBot != nil {
		resolved = append(resolved, *defBot)
	}

	// A group chat has no lead: every member is equal, the creator (the
	// human) is implicit, and a lead sent by an old client is ignored.
	reviewers := map[string]bool{}
	for _, ref := range in.ReviewerBotIDs {
		if rb, _ := o.Registry.GetBot(ctx, ref); rb != nil {
			reviewers[rb.ID] = true
		}
	}

	if title == "" {
		names := make([]string, 0, len(resolved))
		for _, b := range resolved {
			names = append(names, b.Name)
		}
		title = GroupRoomTitle(names)
		if len([]rune(title)) > 120 {
			title = string([]rune(title)[:120])
		}
		if title == "" {
			title = "Group"
		}
	}

	model := host.DefaultModel(ctx)
	for _, b := range resolved {
		if b.Model != nil && *b.Model != "" {
			model = *b.Model
			break
		}
	}
	wsID := in.WorkspaceID
	for _, b := range resolved {
		if wsID != "" {
			break
		}
		if b.WorkspaceID != nil {
			wsID = *b.WorkspaceID
		}
	}
	threadID, err := host.CreateRoomThread(ctx, title, model, wsID)
	if err != nil {
		return nil, err
	}

	if err := insertRoom(ctx, db, threadID, title, desc, mode, maxTurns, budgetVal, resolved, reviewers); err != nil {
		// Without its room the thread would stay in the list as an empty chat.
		if derr := host.DeleteThread(context.WithoutCancel(ctx), threadID); derr != nil {
			log.Printf("[Room] %s: thread of a room that was not created stays: %v", threadID, derr)
		}
		return nil, err
	}
	o.emitRoomChanged(ctx, threadID)
	return o.GetRoom(ctx, threadID)
}

// insertRoom stores a room with all of its members, or nothing.
func insertRoom(ctx context.Context, db *sql.DB, threadID, title, desc, mode string, maxTurns int, budget any, members []BotProfile, reviewers map[string]bool) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := nowISO()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO bot_rooms (
			thread_id, title, description, mode, lead_bot_id, max_consecutive_turns,
			budget_usd, spent_usd, paused, pause_reason, active_goal_id, created_at, updated_at
		) VALUES (?, ?, ?, ?, NULL, ?, ?, 0, 0, NULL, NULL, ?, ?)`,
		threadID, title, desc, mode, maxTurns, budget, now, now,
	); err != nil {
		return err
	}
	for _, b := range members {
		role := "member"
		if reviewers[b.ID] {
			role = "reviewer"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO bot_room_members (room_thread_id, bot_id, role, joined_at) VALUES (?, ?, ?, ?)`, threadID, b.ID, role, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpdateRoom patches room title, mode, limits, budget, lead, or pause state.
func (o *Orchestrator) UpdateRoom(ctx context.Context, threadID string, in UpdateRoomInput) (*BotRoomSummary, error) {
	db, err := o.Registry.db(ctx)
	if err != nil {
		return nil, err
	}
	existing, err := o.GetRoom(ctx, threadID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, berr(404, "Bot room not found")
	}

	title := existing.Title
	if in.Title != nil {
		t := strings.TrimSpace(*in.Title)
		if len(t) > 120 {
			t = t[:120]
		}
		if t == "" {
			return nil, berr(400, "Room title cannot be empty")
		}
		title = t
	}
	desc := existing.Description
	if in.Description != nil {
		d := strings.TrimSpace(*in.Description)
		if len(d) > 600 {
			d = d[:600]
		}
		desc = d
	}
	mode := existing.Mode
	if in.Mode != nil && validRoomModes[*in.Mode] {
		mode = *in.Mode
	}
	leadID := existing.LeadBotID
	if in.ClearLead || mode == "group" {
		leadID = nil
	} else if in.LeadBotID != nil {
		if *in.LeadBotID == "" {
			leadID = nil
		} else {
			lb, err := o.Registry.GetBot(ctx, *in.LeadBotID)
			if err != nil {
				return nil, err
			}
			if lb == nil {
				return nil, berr(404, fmt.Sprintf("Unknown lead bot: %s", *in.LeadBotID))
			}
			v := lb.ID
			leadID = &v
			if _, err := o.AddMember(ctx, threadID, lb.ID, "lead"); err != nil {
				return nil, err
			}
		}
	}
	maxTurns := existing.MaxConsecutiveTurns
	if in.MaxConsecutiveTurns != nil {
		maxTurns = clampTurnCap(*in.MaxConsecutiveTurns, existing.MaxConsecutiveTurns)
	}
	budget := existing.BudgetUsd
	if in.ClearBudget {
		budget = nil
	} else if in.BudgetUsd != nil && !math.IsNaN(*in.BudgetUsd) && *in.BudgetUsd >= 0 {
		v := *in.BudgetUsd
		budget = &v
	}
	paused := existing.Paused
	if in.Paused != nil {
		paused = *in.Paused
	}
	pauseReason := existing.PauseReason
	if in.ClearPauseReason {
		pauseReason = nil
	} else if in.PauseReason != nil {
		v := strings.TrimSpace(*in.PauseReason)
		if v == "" {
			pauseReason = nil
		} else {
			pauseReason = &v
		}
	} else if !paused {
		pauseReason = nil
	}

	var budgetVal any
	if budget != nil {
		budgetVal = *budget
	}
	now := nowISO()
	_, err = db.ExecContext(ctx, `
		UPDATE bot_rooms SET
			title = ?, description = ?, mode = ?, lead_bot_id = ?,
			max_consecutive_turns = ?, budget_usd = ?, paused = ?, pause_reason = ?, updated_at = ?
		WHERE thread_id = ?`,
		title, desc, mode, nullStrPtr(leadID), maxTurns, budgetVal, boolInt(paused), nullStrPtr(pauseReason), now, threadID,
	)
	if err != nil {
		return nil, err
	}
	var renameErr error
	if title != existing.Title {
		if h := o.getHost(); h != nil {
			renameErr = h.RenameThread(ctx, threadID, title)
		}
	}
	if paused {
		if !existing.Paused || (in.Paused != nil && *in.Paused) {
			if n := o.pauseRoomLanes(threadID, in.KeepBotID); n > 0 {
				log.Printf("[Room] %s paused: stopped %d thinking bot(s)", threadID, n)
			}
			o.syncRoomGenerating(threadID)
		} else {
			o.setRoomPaused(threadID, true)
		}
	} else {
		o.setRoomPaused(threadID, false)
	}
	o.emitRoomChanged(ctx, threadID)
	if renameErr != nil {
		return nil, renameErr
	}
	return o.GetRoom(ctx, threadID)
}

// DeleteRoom removes the room record and optionally the underlying chat thread.
func (o *Orchestrator) DeleteRoom(ctx context.Context, threadID string, deleteThread bool) error {
	db, err := o.Registry.db(ctx)
	if err != nil {
		return err
	}
	if !o.IsRoom(ctx, threadID) {
		return berr(404, "Bot room not found")
	}
	o.mu.Lock()
	delete(o.floors, threadID)
	o.mu.Unlock()
	o.dropRoomLanes(ctx, threadID, "")
	// The thread first: if it can't be deleted the room is still there to
	// delete again, not a chat left without its room.
	if deleteThread {
		if h := o.getHost(); h != nil {
			if err := h.DeleteThread(ctx, threadID); err != nil {
				return err
			}
		}
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM bot_rooms WHERE thread_id = ?`, threadID); err != nil {
		return err
	}
	o.emitRoomChanged(ctx, threadID)
	return nil
}

// roomMode is a room's stored mode, "" when it is not a room.
func (o *Orchestrator) roomMode(ctx context.Context, threadID string) string {
	db, err := o.Registry.db(ctx)
	if err != nil {
		return ""
	}
	var mode string
	_ = db.QueryRowContext(ctx, `SELECT mode FROM bot_rooms WHERE thread_id = ?`, threadID).Scan(&mode)
	return mode
}

// AddMember adds a bot to a room or updates its role.
func (o *Orchestrator) AddMember(ctx context.Context, threadID, botIDOrSlug, role string) (*BotRoomSummary, error) {
	db, err := o.Registry.db(ctx)
	if err != nil {
		return nil, err
	}
	if !o.IsRoom(ctx, threadID) {
		return nil, berr(404, "Bot room not found")
	}
	bot, err := o.Registry.GetBot(ctx, botIDOrSlug)
	if err != nil {
		return nil, err
	}
	if bot == nil {
		return nil, berr(404, fmt.Sprintf("Unknown bot: %s", botIDOrSlug))
	}
	if !validRoles[role] {
		role = "member"
	}
	if role == "lead" && o.roomMode(ctx, threadID) == "group" {
		role = "member"
	}
	// One transaction: a failure halfway must not leave a room with two
	// leads, or with one its members don't show.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := nowISO()
	var one int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM bot_room_members WHERE room_thread_id = ? AND bot_id = ?`, threadID, bot.ID).Scan(&one)
	if err == nil {
		_, err = tx.ExecContext(ctx, `UPDATE bot_room_members SET role = ? WHERE room_thread_id = ? AND bot_id = ?`, role, threadID, bot.ID)
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO bot_room_members (room_thread_id, bot_id, role, joined_at) VALUES (?, ?, ?, ?)`, threadID, bot.ID, role, now)
	}
	if err != nil {
		return nil, err
	}
	if role == "lead" {
		if _, err = tx.ExecContext(ctx, `UPDATE bot_room_members SET role = 'member' WHERE room_thread_id = ? AND bot_id != ? AND role = 'lead'`, threadID, bot.ID); err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE bot_rooms SET lead_bot_id = ?, updated_at = ? WHERE thread_id = ?`, bot.ID, now, threadID)
		}
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE bot_rooms SET updated_at = ? WHERE thread_id = ?`, now, threadID)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		return nil, err
	}
	o.emitRoomChanged(ctx, threadID)
	return o.GetRoom(ctx, threadID)
}

// RemoveMember removes a bot from a room.
func (o *Orchestrator) RemoveMember(ctx context.Context, threadID, botIDOrSlug string) (*BotRoomSummary, error) {
	db, err := o.Registry.db(ctx)
	if err != nil {
		return nil, err
	}
	room, err := o.GetRoom(ctx, threadID)
	if err != nil {
		return nil, err
	}
	if room == nil {
		return nil, berr(404, "Bot room not found")
	}
	targetID := botIDOrSlug
	if b, _ := o.Registry.GetBot(ctx, botIDOrSlug); b != nil {
		targetID = b.ID
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM bot_room_members WHERE room_thread_id = ? AND bot_id = ?`, threadID, targetID); err != nil {
		return nil, err
	}
	if room.LeadBotID != nil && *room.LeadBotID == targetID {
		var next any
		for _, m := range room.Members {
			if m.BotID != targetID {
				next = m.BotID
				break
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE bot_rooms SET lead_bot_id = ?, updated_at = ? WHERE thread_id = ?`, next, nowISO(), threadID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	o.dropRoomLanes(ctx, threadID, targetID)
	o.emitRoomChanged(ctx, threadID)
	return o.GetRoom(ctx, threadID)
}

// PauseRoom pauses floor progression in a room.
func (o *Orchestrator) PauseRoom(ctx context.Context, threadID, reason string) (*BotRoomSummary, error) {
	return o.pauseRoom(ctx, threadID, reason, "")
}

func (o *Orchestrator) pauseRoom(ctx context.Context, threadID, reason, keepBotID string) (*BotRoomSummary, error) {
	p := true
	r := strings.TrimSpace(reason)
	if r == "" {
		r = "Paused by user"
	}
	return o.UpdateRoom(ctx, threadID, UpdateRoomInput{Paused: &p, PauseReason: &r, KeepBotID: keepBotID})
}

// pauseCallerBotID returns the bot ID that should be exempted from lane
// cancellation when pausing roomID: only a verified turn token belonging to
// a turn executing inside roomID qualifies.
func (o *Orchestrator) pauseCallerBotID(roomID string, id *TurnTokenIdentity) string {
	if id == nil || id.BotID == "" || roomID == "" {
		return ""
	}
	if id.RoomThreadID == roomID {
		return id.BotID
	}
	if id.ThreadID != "" {
		if laneBot, laneRoom := o.LaneOf(id.ThreadID); laneRoom == roomID && laneBot == id.BotID {
			return id.BotID
		}
	}
	return ""
}

// ResumeRoom unpauses a room, resets its counters, and wakes the members
// (nextBotID, when given, alone).
func (o *Orchestrator) ResumeRoom(ctx context.Context, threadID, nextBotID string) (*BotRoomSummary, error) {
	p := false
	room, err := o.UpdateRoom(ctx, threadID, UpdateRoomInput{Paused: &p, ClearPauseReason: true})
	if err != nil {
		return nil, err
	}
	var only []string
	if nextBotID != "" {
		if b, _ := o.Registry.GetBot(ctx, nextBotID); b != nil {
			only = []string{b.ID}
		}
	}
	o.mu.Lock()
	st := o.roomStateLocked(threadID)
	st.botTurns = 0
	for _, r := range st.runners {
		r.held = 0
	}
	o.mu.Unlock()
	o.wakeRoomBots(ctx, room, "", only)
	return o.GetRoom(ctx, threadID)
}

// ── Floor Scheduling ────────────────────────────────────────────────────

func containsStr(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func botIDs(bs []BotProfile) []string {
	out := make([]string, len(bs))
	for i, b := range bs {
		out[i] = b.ID
	}
	return out
}

// OnUserMessage handles a human message in a Bot Room. It resets the
// room's counters and wakes the members at once: all of them, or only the
// ones it is meant for (routeRoomMessage). One still thinking about an
// earlier word begins again, goes on, or stops (ownerSpokeLocked). Each
// still decides for itself whether to speak. messageID is the saved
// message ("": the newest human one with that text).
func (o *Orchestrator) OnUserMessage(ctx context.Context, threadID, messageID, text string) error {
	room, err := o.GetRoom(ctx, threadID)
	if err != nil || room == nil {
		return err
	}
	host := o.getHost()
	if host == nil {
		return errRoomNotReady
	}
	// The room is at work from now until its members are idle again; a
	// client marked it generating when it sent, and is told when that ends
	// even if nobody is woken.
	o.mu.Lock()
	o.roomStateLocked(threadID).routing++
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		o.roomStateLocked(threadID).routing--
		o.mu.Unlock()
		o.syncRoomGenerating(threadID)
	}()
	o.syncRoomGenerating(threadID)
	members := o.memberProfiles(ctx, room)
	if len(members) == 0 {
		return nil
	}
	if room.Paused {
		p := false
		room, _ = o.UpdateRoom(ctx, threadID, UpdateRoomInput{Paused: &p, ClearPauseReason: true})
		if room == nil {
			return nil
		}
	}
	if host.IsGenerating(threadID) {
		// A turn on the room thread itself (from before concurrent rooms).
		host.StopGeneration(threadID)
	}
	// Routing is a model call: keep it off a caller that may be short-lived.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), roomRouteTimeout+2*time.Second)
	defer cancel()
	msg := roomHumanLine(host.RoomLog(rctx, threadID, 8), messageID, text)
	only := o.routeRoomMessage(rctx, host, room, members, text, msg)
	stop := roomStopRE.MatchString(roomNoMentions(text, members))
	o.mu.Lock()
	st := o.roomStateLocked(threadID)
	st.botTurns = 0
	st.spoke = nil
	st.humanAt = time.Now()
	stopped, kept := o.ownerSpokeLocked(threadID, members, only, stop)
	if id := msg.ID; id != "" && only != nil {
		if st.directed == nil {
			st.directed = map[string][]string{}
		}
		st.directed[id] = only
		if len(st.directed) > 32 {
			// Only the newest few matter: older ones are out of every
			// bot's unread long before.
			for k := range st.directed {
				if k != id {
					delete(st.directed, k)
					break
				}
			}
		}
	}
	o.mu.Unlock()
	log.Printf("[Room] owner spoke in %s: waking %s (%d began again, %d go on)", threadID, roomWakeList(members, only), stopped, kept)
	o.wakeRoomBots(rctx, room, "", only)
	o.emitRoomChanged(rctx, threadID)
	return nil
}

// roomHumanLine is the human line saved as id, or with no id the newest one
// with text; the zero line when log has none.
func roomHumanLine(log []RoomLine, id, text string) RoomLine {
	want := strings.TrimSpace(text)
	for _, l := range slices.Backward(log) {
		if l.Kind != "human" {
			continue
		}
		if l.ID == id || id == "" && strings.TrimSpace(l.Text) == want {
			return l
		}
	}
	return RoomLine{}
}

func roomWakeList(members []BotProfile, only []string) string {
	var out []string
	for _, b := range members {
		if only == nil || containsStr(only, b.ID) {
			out = append(out, b.Slug)
		}
	}
	if only == nil {
		return "everyone (" + strings.Join(out, ", ") + ")"
	}
	return strings.Join(out, ", ")
}

// OnBotPost posts an attributed update from a bot into a Room and wakes the
// other members, like any group-chat message.
func (o *Orchestrator) OnBotPost(ctx context.Context, roomThreadID, fromBotID, text string, noticeMeta map[string]any) (string, error) {
	host := o.getHost()
	if host == nil {
		return "", berr(503, "Room orchestrator is not ready")
	}
	room, err := o.GetRoom(ctx, roomThreadID)
	if err != nil {
		return "", err
	}
	if room == nil {
		return "", berr(404, "Bot room not found")
	}
	bot, err := o.Registry.GetBot(ctx, fromBotID)
	if err != nil {
		return "", err
	}
	if bot == nil {
		return "", berr(404, fmt.Sprintf("Unknown bot: %s", fromBotID))
	}
	clean := strings.TrimSpace(text)
	if clean == "" {
		return "", berr(400, "Message text is required")
	}
	author := o.Registry.AuthorOf(bot)
	msgID := host.PostRoomMessage(ctx, roomThreadID, clean, &author, noticeMeta, "room-post")
	o.wakeRoomBots(ctx, room, bot.ID, nil)
	return msgID, nil
}

// TeamChannelPostOpts describes an incoming Team channel post.
type TeamChannelPostOpts struct {
	ThreadID   string
	Text       string
	AuthorName string
	Quote      string
}

// HandleTeamChannelPost routes a Team channel post to bots joined to that channel.
// Returns (handled, chosenBots).
func (o *Orchestrator) HandleTeamChannelPost(ctx context.Context, opts TeamChannelPostOpts) (bool, []BotProfile) {
	entries, err := o.Registry.ListBotsInGroup(ctx, "team_channel", "team", opts.ThreadID)
	if err != nil || len(entries) == 0 {
		return false, nil
	}
	candidates := make([]BotProfile, len(entries))
	for i, e := range entries {
		candidates[i] = e.Bot
	}
	chosen := ExtractMentionedBots(opts.Text, candidates, "", 3, false)
	if len(chosen) == 0 {
		for _, e := range entries {
			if e.Membership.Mode == "active" {
				chosen = []BotProfile{e.Bot}
				break
			}
		}
	}
	if len(chosen) == 0 {
		return false, nil
	}
	lines := []string{
		"<team_channel>",
		"You are participating in a shared Alma Team channel.",
		"The latest post is from teammate: " + opts.AuthorName + ".",
	}
	if opts.Quote != "" {
		lines = append(lines, "They are replying to this quoted passage:\n\"\"\"\n"+opts.Quote+"\n\"\"\"")
	}
	lines = append(lines,
		`Reply concisely in character. Only @mention another bot in the channel if you genuinely need their specialty. If you have nothing to add, reply "(no output)".`,
		"</team_channel>",
	)
	o.mu.Lock()
	fl := o.floorForLocked(opts.ThreadID, "team", 3)
	fl.queue = nil
	fl.consecutiveBotTurns = 0
	fl.consecutivePasses = 0
	fl.teamContext = strings.Join(lines, "\n")
	for _, b := range chosen {
		enqueueLocked(fl, b.ID)
	}
	o.mu.Unlock()
	go o.pump(context.Background(), opts.ThreadID)
	return true, chosen
}

// ObserveThreadEvent watches /ws/threads broadcast frames to advance bot floors.
func (o *Orchestrator) ObserveThreadEvent(frame []byte) {
	v, err := jsonx.Parse(frame)
	if err != nil {
		return
	}
	top, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	typ, _ := top.Val("type").(string)
	if typ == "thread_updated" {
		o.observeRename(top)
		return
	}
	if typ != "generation_completed" && typ != "generation_stopped" && typ != "generation_error" {
		o.laneAlive(top)
		return
	}
	data, ok := jsonx.AsObject(top.Val("data"))
	if !ok || data == nil {
		return
	}
	threadID, _ := data.Val("threadId").(string)
	if threadID == "" {
		return
	}
	o.Tokens.RevokeByThread(threadID)
	if o.observeLane(threadID, typ, data) {
		return // a room lane: its run takes it from here
	}

	ctx := context.Background()
	o.mu.Lock()
	fl := o.floors[threadID]
	o.mu.Unlock()
	if fl == nil {
		return
	}
	if typ == "generation_stopped" || typ == "generation_error" {
		o.mu.Lock()
		fl.speakingBotID = ""
		fl.pumping = false
		if typ == "generation_stopped" {
			fl.queue = nil
		}
		o.mu.Unlock()
		return
	}
	go o.onTurnCompleted(ctx, threadID, data)
}

// observeRename gives a room the name its chat was given in the chat list:
// Settings, `alma room list` and the members kept the old one (Discord:
// jujuxia). Only a name a person typed counts (metadata.titleByUser).
func (o *Orchestrator) observeRename(top *jsonx.Object) {
	row, _ := jsonx.AsObject(top.Val("data"))
	if row == nil {
		return
	}
	id, _ := row.Val("id").(string)
	meta, _ := jsonx.AsObject(row.Val("metadata"))
	if id == "" || meta == nil || !jsonx.Truthy(meta.Val("botRoom")) || !jsonx.Truthy(meta.Val("titleByUser")) {
		return
	}
	go func() { // the sender may still hold the database's one connection
		ctx := context.Background()
		db, err := o.Registry.db(ctx)
		if err == nil && namesFromChats(ctx, db, id) > 0 {
			o.emitRoomChanged(ctx, id)
		}
	}()
}

// namesFromChats gives the room threadID, or every room for "", the name a
// person typed for its chat, and is how many had another one. A room renamed
// in Settings has given its chat that name already.
func namesFromChats(ctx context.Context, db *sql.DB, threadID string) int64 {
	res, err := db.ExecContext(ctx, `
		UPDATE bot_rooms
		SET title = (SELECT trim(t.title) FROM chat_threads t WHERE t.id = bot_rooms.thread_id), updated_at = ?
		WHERE (? = '' OR thread_id = ?) AND EXISTS (
			SELECT 1 FROM chat_threads t
			WHERE t.id = bot_rooms.thread_id AND trim(t.title) NOT IN ('', bot_rooms.title)
			  AND json_valid(t.metadata) AND json_extract(t.metadata, '$.titleByUser')
		)`, nowISO(), threadID, threadID)
	if err != nil {
		log.Printf("[Room] names from the chat list weren't read: %v", err)
		return 0
	}
	n, _ := res.RowsAffected()
	return n
}

func (o *Orchestrator) onTurnCompleted(ctx context.Context, threadID string, data *jsonx.Object) {
	host := o.getHost()
	if host == nil {
		return
	}
	o.mu.Lock()
	fl := o.floors[threadID]
	spokeBotID := ""
	if fl != nil {
		spokeBotID = fl.speakingBotID
		fl.speakingBotID = ""
		fl.pumping = false
	}
	o.mu.Unlock()
	if fl == nil {
		return
	}
	if cost := turnCost(ctx, host, data); cost > 0 && spokeBotID != "" {
		o.Registry.RecordSpend(spokeBotID, cost)
	}
	msgID, _ := data.Val("assistantMessageId").(string)
	text := ""
	if msgID != "" {
		text = host.MessageText(ctx, msgID)
	}
	o.onTeamTurnCompleted(ctx, host, fl, threadID, msgID, spokeBotID, text)
}

// onTeamTurnCompleted chains Team-channel bots by @mention, as before rooms
// became group chats.
func (o *Orchestrator) onTeamTurnCompleted(ctx context.Context, host RoomHost, fl *floorState, threadID, msgID, spokeBotID, text string) {
	if personal.IsQuietRunReply(text) {
		if msgID != "" {
			host.HideMessage(ctx, msgID, "pass")
		}
		o.mu.Lock()
		hasMore := false
		fl.consecutivePasses++
		if fl.consecutivePasses >= 2 {
			fl.queue = nil
		} else {
			hasMore = len(fl.queue) > 0
		}
		o.mu.Unlock()
		if hasMore {
			o.pump(ctx, threadID)
		}
		return
	}
	if msgID != "" {
		if dup := host.RepeatOf(ctx, threadID, msgID); dup != "" {
			host.HideMessage(ctx, msgID, dup)
			o.mu.Lock()
			fl.queue = nil
			o.mu.Unlock()
			return
		}
	}
	o.mu.Lock()
	fl.consecutivePasses = 0
	fl.consecutiveBotTurns++
	turns := fl.consecutiveBotTurns
	maxTeam := fl.maxTurns
	o.mu.Unlock()
	if text != "" && turns < maxTeam {
		entries, _ := o.Registry.ListBotsInGroup(ctx, "team_channel", "team", threadID)
		cands := make([]BotProfile, len(entries))
		for i, e := range entries {
			cands[i] = e.Bot
		}
		mentioned := ExtractMentionedBots(text, cands, spokeBotID, 2, false)
		o.mu.Lock()
		for _, b := range mentioned {
			enqueueLocked(fl, b.ID)
		}
		o.mu.Unlock()
	}
	o.mu.Lock()
	shouldPump := len(fl.queue) > 0 && turns < maxTeam
	if !shouldPump {
		fl.queue = nil
	}
	o.mu.Unlock()
	if shouldPump {
		o.pump(ctx, threadID)
	}
}

func (o *Orchestrator) pump(ctx context.Context, threadID string) {
	host := o.getHost()
	if host == nil {
		return
	}
	o.mu.Lock()
	fl := o.floors[threadID]
	if fl == nil || fl.pumping || len(fl.queue) == 0 {
		o.mu.Unlock()
		return
	}
	if host.IsGenerating(threadID) {
		o.mu.Unlock()
		return
	}
	// Claim the floor while candidates are checked, so a second pump cannot
	// start another turn on the same thread meanwhile.
	fl.pumping = true
	teamCtx := fl.teamContext
	o.mu.Unlock()
	release := func() {
		o.mu.Lock()
		fl.pumping = false
		fl.speakingBotID = ""
		o.mu.Unlock()
	}
	for {
		o.mu.Lock()
		if len(fl.queue) == 0 {
			o.mu.Unlock()
			release()
			return
		}
		nextBotID := fl.queue[0]
		fl.queue = fl.queue[1:]
		o.mu.Unlock()

		bot, _ := o.Registry.GetBot(ctx, nextBotID)
		if bot == nil || !bot.Enabled || o.Registry.IsOverBudget(bot) {
			continue
		}
		model := o.botTurnModel(ctx, host, bot, threadID)
		if model == "" {
			log.Printf("[Team] skipping %s in %s: no model configured", bot.Slug, threadID)
			continue
		}
		o.mu.Lock()
		fl.speakingBotID = bot.ID
		o.mu.Unlock()
		eph := teamCtx
		if eph == "" {
			eph = "<team_channel>Respond concisely in character.</team_channel>"
		}
		if err := host.StartBotTurn(ctx, StartBotTurnOpts{
			ThreadID:         threadID,
			Model:            model,
			BotID:            bot.ID,
			Source:           "team-bot",
			EphemeralContext: eph,
		}); err != nil {
			log.Printf("[Team] StartBotTurn failed for %s in %s: %v", bot.Slug, threadID, err)
			release()
		}
		return
	}
}

// botTurnModel is the model bot's turn in threadID runs on: its own, else the
// thread's, else the default.
func (o *Orchestrator) botTurnModel(ctx context.Context, host RoomHost, bot *BotProfile, threadID string) string {
	if bot.Model != nil && *bot.Model != "" {
		return *bot.Model
	}
	if m := host.ThreadModel(ctx, threadID); m != "" {
		return m
	}
	return host.DefaultModel(ctx)
}

// roomError tells the room's clients that a member could not start. Whether
// the room is still at work is syncRoomGenerating's to say: another member
// may well be thinking (postmortem 539).
func (o *Orchestrator) roomError(ctx context.Context, host RoomHost, threadID, errMsg string) {
	if host == nil || threadID == "" || errMsg == "" {
		return
	}
	host.Broadcast(ctx, "generation_error", map[string]any{"threadId": threadID, "error": errMsg})
}

// ── Goal Execution Automation ───────────────────────────────────────────

// ApproveAndStartGoal moves the active goal to executing and dispatches ready tasks.
func (o *Orchestrator) ApproveAndStartGoal(ctx context.Context, roomThreadID string) (*BotGoal, []DispatchedRunInfo, error) {
	goal, err := o.Goals.SetGoalStatus(ctx, roomThreadID, "executing")
	if err != nil {
		return nil, nil, err
	}
	dispatched := o.DispatchReadyGoalTasks(ctx, roomThreadID)
	fresh, _ := o.Goals.GetGoalByID(ctx, goal.ID)
	if fresh != nil {
		goal = fresh
	}
	return goal, dispatched, nil
}

// DispatchReadyGoalTasks launches background runs for all todo tasks whose deps are done.
func (o *Orchestrator) DispatchReadyGoalTasks(ctx context.Context, roomThreadID string) []DispatchedRunInfo {
	host := o.getHost()
	if host == nil {
		return nil
	}
	goal, err := o.Goals.GetActiveGoal(ctx, roomThreadID)
	if err != nil || goal == nil || goal.Status != "executing" {
		return nil
	}
	ready := o.Goals.FindReadyTasks(ctx, goal.ID)
	if len(ready) == 0 {
		return nil
	}
	room, _ := o.GetRoom(ctx, roomThreadID)
	allBots, _ := o.Registry.ListBots(ctx, true)
	botsByID := make(map[string]BotProfile, len(allBots))
	for _, b := range allBots {
		botsByID[b.ID] = b
	}
	goalBlock := o.Goals.FormatPromptBlock(ctx, roomThreadID, botsByID)

	var started []DispatchedRunInfo
	for _, task := range ready {
		owner, _ := o.Registry.GetBot(ctx, task.OwnerBotID)
		if owner == nil || !owner.Enabled {
			st := "failed"
			msg := fmt.Sprintf("Owner bot %q is unavailable", task.OwnerBotID)
			_, _ = o.Goals.UpdateTask(ctx, task.ID, UpdateGoalTaskInput{Status: &st, ResultSummary: &msg})
			continue
		}
		running := "running"
		_, _ = o.Goals.UpdateTask(ctx, task.ID, UpdateGoalTaskInput{Status: &running})
		roomTitle := roomThreadID
		if room != nil {
			roomTitle = room.Title
		}
		prompt := strings.Join([]string{
			"# Goal Task: " + task.Title,
			task.Description,
			"",
			goalBlock,
			"",
			fmt.Sprintf(`Room: "%s" (%s)`, roomTitle, roomThreadID),
			fmt.Sprintf(`When done, deliver a crisp result summary (and any file paths/URLs produced). You may also record artifacts via `+"`alma room task update %s --artifact \"label:uri\"`"+` or ask a peer in the room via `+"`alma room post \"@<slug> <question>\"`.", task.ID),
		}, "\n")
		title := owner.Name + ": " + task.Title
		if len(title) > 80 {
			title = title[:80]
		}
		model := ""
		if owner.Model != nil {
			model = *owner.Model
		}
		info, err := host.DispatchTask(ctx, DispatchGoalTaskInput{
			Title:          title,
			Task:           prompt,
			BotID:          owner.ID,
			RoomThreadID:   roomThreadID,
			GoalTaskID:     task.ID,
			SourceThreadID: roomThreadID,
			Model:          model,
		})
		if err != nil {
			st := "failed"
			msg := err.Error()
			_, _ = o.Goals.UpdateTask(ctx, task.ID, UpdateGoalTaskInput{Status: &st, ResultSummary: &msg})
			continue
		}
		if info != nil {
			var rid, rtid *string
			if info.ID != "" {
				v := info.ID
				rid = &v
			}
			if info.ThreadID != "" {
				v := info.ThreadID
				rtid = &v
			}
			_, _ = o.Goals.UpdateTask(ctx, task.ID, UpdateGoalTaskInput{RunID: rid, RunThreadID: rtid})
			started = append(started, *info)
		}
	}
	return started
}

// OnBackgroundRunFinished handles completion of a goal task's background run.
func (o *Orchestrator) OnBackgroundRunFinished(ctx context.Context, roomThreadID, goalTaskID, runID, runThreadID, status, summary, errText string) {
	if roomThreadID == "" || goalTaskID == "" {
		return
	}
	task, err := o.Goals.GetTaskByID(ctx, goalTaskID)
	if err != nil || task == nil {
		return
	}
	failed := status == "failed" || status == "skipped"
	st := "done"
	sum := strings.TrimSpace(summary)
	if failed {
		st = "failed"
		if errText != "" {
			sum = errText
		}
		if sum == "" {
			sum = "Task failed"
		}
	} else if sum == "" {
		sum = "Completed"
	}
	var ridPtr, rthPtr *string
	if runID != "" {
		ridPtr = &runID
	}
	if runThreadID != "" {
		rthPtr = &runThreadID
	}
	_, _ = o.Goals.UpdateTask(ctx, task.ID, UpdateGoalTaskInput{
		Status: &st, ResultSummary: &sum, RunID: ridPtr, RunThreadID: rthPtr,
	})

	owner, _ := o.Registry.GetBot(ctx, task.OwnerBotID)
	prefix := fmt.Sprintf(`Finished "%s":`, task.Title)
	if failed {
		prefix = fmt.Sprintf(`Task "%s" failed:`, task.Title)
	}
	var author *BotAuthorMeta
	if owner != nil {
		a := o.Registry.AuthorOf(owner)
		author = &a
	}
	if host := o.getHost(); host != nil {
		host.PostRoomMessage(ctx, roomThreadID, prefix+" "+sum, author, map[string]any{
			"type":     "report",
			"runId":    runID,
			"threadId": runThreadID,
			"status":   st,
			"title":    task.Title,
			"botId":    task.OwnerBotID,
		}, "goal-task")
	}

	// Cascade newly unblocked tasks.
	dispatched := o.DispatchReadyGoalTasks(ctx, roomThreadID)

	// Check if all tasks finished → move goal to review & wake lead/reviewer,
	// or wake room bots when remaining todo tasks are blocked on a failed dependency.
	goal, _ := o.Goals.GetActiveGoal(ctx, roomThreadID)
	if goal != nil && goal.Status == "executing" && len(goal.Tasks) > 0 {
		hasActive := false
		hasTodo := false
		for _, t := range goal.Tasks {
			switch t.Status {
			case "running", "waiting_approval":
				hasActive = true
			case "todo":
				hasTodo = true
			}
		}
		if !hasActive && len(dispatched) == 0 {
			if !hasTodo {
				_, _ = o.Goals.SetGoalStatus(ctx, roomThreadID, "review")
			}
			room, _ := o.GetRoom(ctx, roomThreadID)
			if room != nil && !room.Paused {
				o.wakeRoomBots(ctx, room, "", nil)
			}
		}
	}
}

// ── Internals ───────────────────────────────────────────────────────────

func (o *Orchestrator) floorForLocked(threadID, kind string, maxTurns int) *floorState {
	fl := o.floors[threadID]
	if fl == nil {
		fl = &floorState{kind: kind, maxTurns: maxTurns}
		o.floors[threadID] = fl
	}
	fl.maxTurns = maxTurns
	return fl
}

func enqueueLocked(fl *floorState, botID string) {
	if botID == "" || fl.speakingBotID == botID {
		return
	}
	for _, existing := range fl.queue {
		if existing == botID {
			return
		}
	}
	fl.queue = append(fl.queue, botID)
}

func (o *Orchestrator) memberProfiles(ctx context.Context, room *BotRoomSummary) []BotProfile {
	var out []BotProfile
	for _, m := range room.Members {
		if !m.Enabled {
			continue
		}
		if b, _ := o.Registry.GetBot(ctx, m.BotID); b != nil && b.Enabled {
			out = append(out, *b)
		}
	}
	return out
}

func (o *Orchestrator) recordRoomSpend(ctx context.Context, threadID string, costUsd float64) {
	db, err := o.Registry.db(ctx)
	if err != nil {
		return
	}
	if _, err := db.ExecContext(ctx, `UPDATE bot_rooms SET spent_usd = ROUND(spent_usd + ?, 4), updated_at = ? WHERE thread_id = ?`, costUsd, nowISO(), threadID); err != nil {
		log.Printf("[Room] %s: $%.4f not added to the room's spend: %v", threadID, costUsd, err)
	}
}
