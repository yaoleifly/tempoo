package bots

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// BotGoalDecision is one recorded decision on a Room's Goal Blackboard.
type BotGoalDecision struct {
	ID      string `json:"id"`
	Text    string `json:"text"`
	ByBotID string `json:"byBotId"`
	At      string `json:"at"`
}

// BotGoalArtifact is a deliverable attached to a goal task.
type BotGoalArtifact struct {
	Label string `json:"label"`
	URI   string `json:"uri"`
}

// BotGoalTask is one task node in a room goal's dependency DAG.
type BotGoalTask struct {
	ID            string            `json:"id"`
	GoalID        string            `json:"goalId"`
	Title         string            `json:"title"`
	Description   string            `json:"description"`
	OwnerBotID    string            `json:"ownerBotId"`
	DependsOn     []string          `json:"dependsOn"`
	Status        string            `json:"status"` // todo | running | waiting_approval | review | done | failed | blocked
	RunID         *string           `json:"runId,omitempty"`
	RunThreadID   *string           `json:"runThreadId,omitempty"`
	HerdrPaneID   *string           `json:"herdrPaneId,omitempty"`
	ResultSummary *string           `json:"resultSummary,omitempty"`
	Artifacts     []BotGoalArtifact `json:"artifacts"`
	CreatedAt     string            `json:"createdAt"`
	UpdatedAt     string            `json:"updatedAt"`
	RoomThreadID  string            `json:"-"`
}

// BotGoal is a room's shared objective, acceptance criteria, decisions, and tasks.
type BotGoal struct {
	ID                 string            `json:"id"`
	RoomThreadID       string            `json:"roomThreadId"`
	Title              string            `json:"title"`
	Objective          string            `json:"objective"`
	AcceptanceCriteria []string          `json:"acceptanceCriteria"`
	Decisions          []BotGoalDecision `json:"decisions"`
	Status             string            `json:"status"` // planning | awaiting_plan_ok | executing | review | done | cancelled
	LeadBotID          *string           `json:"leadBotId,omitempty"`
	ApprovalID         *string           `json:"approvalId,omitempty"`
	CreatedAt          string            `json:"createdAt"`
	UpdatedAt          string            `json:"updatedAt"`
	Tasks              []BotGoalTask     `json:"tasks"`
}

// UpsertGoalInput creates or updates the active goal in a room.
type UpsertGoalInput struct {
	Title              string   `json:"title"`
	Objective          string   `json:"objective"`
	AcceptanceCriteria []string `json:"acceptanceCriteria,omitempty"`
	HasCriteria        bool     `json:"-"`
	Status             string   `json:"status,omitempty"`
	LeadBotID          string   `json:"leadBotId,omitempty"`
	RequireApproval    bool     `json:"requireApproval,omitempty"`
}

// AddGoalTaskInput adds a DAG task node to a room's active goal.
type AddGoalTaskInput struct {
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	OwnerBotID  string   `json:"ownerBotId"`
	DependsOn   []string `json:"dependsOn,omitempty"`
}

// UpdateGoalTaskInput patches a task node.
type UpdateGoalTaskInput struct {
	Title         *string
	Description   *string
	OwnerBotID    *string
	DependsOn     []string
	HasDependsOn  bool
	Status        *string
	RunID         *string
	ClearRunID    bool
	RunThreadID   *string
	ClearRunThID  bool
	HerdrPaneID   *string
	ClearHerdr    bool
	ResultSummary *string
	ClearSummary  bool
	Artifacts     []BotGoalArtifact
	HasArtifacts  bool
	AddArtifact   *BotGoalArtifact
}

var (
	validGoalStatuses = map[string]bool{
		"planning": true, "awaiting_plan_ok": true, "executing": true,
		"review": true, "done": true, "cancelled": true,
	}
	validTaskStatuses = map[string]bool{
		"todo": true, "running": true, "waiting_approval": true,
		"review": true, "done": true, "failed": true, "blocked": true,
	}
)

// DepNode is a minimal DAG node for cycle detection.
type DepNode struct {
	ID        string
	DependsOn []string
}

// HasDependencyCycle returns true if any cycle exists in nodes.
func HasDependencyCycle(nodes []DepNode) bool {
	deps := make(map[string][]string, len(nodes))
	for _, n := range nodes {
		deps[n.ID] = n.DependsOn
	}
	state := make(map[string]uint8, len(nodes)) // 1 visiting, 2 visited
	var visit func(id string) bool
	visit = func(id string) bool {
		if state[id] == 1 {
			return true
		}
		if state[id] == 2 {
			return false
		}
		state[id] = 1
		for _, dep := range deps[id] {
			if _, exists := deps[dep]; exists && visit(dep) {
				return true
			}
		}
		state[id] = 2
		return false
	}
	for _, n := range nodes {
		if visit(n.ID) {
			return true
		}
	}
	return false
}

// GoalBoard manages shared room goals and task DAGs.
type GoalBoard struct {
	registry *Registry
	onChange func(roomThreadID string)
}

// NewGoalBoard constructs a GoalBoard backed by registry.
func NewGoalBoard(reg *Registry) *GoalBoard {
	return &GoalBoard{registry: reg}
}

// SetOnChange sets the room-changed callback.
func (g *GoalBoard) SetOnChange(fn func(roomThreadID string)) {
	g.onChange = fn
}

func (g *GoalBoard) emit(roomThreadID string) {
	if g.onChange != nil {
		g.onChange(roomThreadID)
	}
}

// GetActiveGoal returns the active (or latest) goal for a room.
func (g *GoalBoard) GetActiveGoal(ctx context.Context, roomThreadID string) (*BotGoal, error) {
	db, err := g.registry.db(ctx)
	if err != nil {
		return nil, err
	}
	var activeID sql.NullString
	_ = db.QueryRowContext(ctx, `SELECT active_goal_id FROM bot_rooms WHERE thread_id = ?`, roomThreadID).Scan(&activeID)
	if activeID.Valid && activeID.String != "" {
		goal, err := g.GetGoalByID(ctx, activeID.String)
		if err == nil && goal != nil {
			return goal, nil
		}
	}
	var goalID string
	err = db.QueryRowContext(ctx, `SELECT id FROM bot_goals WHERE room_thread_id = ? ORDER BY updated_at DESC LIMIT 1`, roomThreadID).Scan(&goalID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return g.GetGoalByID(ctx, goalID)
}

// GetGoalByID loads a goal and its ordered tasks.
func (g *GoalBoard) GetGoalByID(ctx context.Context, goalID string) (*BotGoal, error) {
	db, err := g.registry.db(ctx)
	if err != nil {
		return nil, err
	}
	var goal BotGoal
	var critRaw, decRaw string
	var leadID, appID sql.NullString
	err = db.QueryRowContext(ctx, `
		SELECT id, room_thread_id, title, objective, acceptance_criteria, decisions,
		       status, lead_bot_id, approval_id, created_at, updated_at
		FROM bot_goals WHERE id = ? LIMIT 1`, goalID).Scan(
		&goal.ID, &goal.RoomThreadID, &goal.Title, &goal.Objective, &critRaw, &decRaw,
		&goal.Status, &leadID, &appID, &goal.CreatedAt, &goal.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !validGoalStatuses[goal.Status] {
		goal.Status = "planning"
	}
	if leadID.Valid && leadID.String != "" {
		v := leadID.String
		goal.LeadBotID = &v
	}
	if appID.Valid && appID.String != "" {
		v := appID.String
		goal.ApprovalID = &v
	}
	goal.AcceptanceCriteria = []string{}
	_ = json.Unmarshal([]byte(critRaw), &goal.AcceptanceCriteria)
	goal.Decisions = []BotGoalDecision{}
	_ = json.Unmarshal([]byte(decRaw), &goal.Decisions)

	rows, err := db.QueryContext(ctx, `
		SELECT id, goal_id, title, description, owner_bot_id, depends_on, status,
		       run_id, run_thread_id, herdr_pane_id, result_summary, artifacts, created_at, updated_at
		FROM bot_goal_tasks WHERE goal_id = ? ORDER BY created_at ASC`, goal.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	goal.Tasks = []BotGoalTask{}
	for rows.Next() {
		t, err := scanTask(rows, goal.RoomThreadID)
		if err != nil {
			return nil, err
		}
		goal.Tasks = append(goal.Tasks, t)
	}
	return &goal, rows.Err()
}

// GetTaskByID loads one goal task along with its RoomThreadID.
func (g *GoalBoard) GetTaskByID(ctx context.Context, taskID string) (*BotGoalTask, error) {
	db, err := g.registry.db(ctx)
	if err != nil {
		return nil, err
	}
	var roomID string
	var t BotGoalTask
	var depsRaw, artRaw string
	var runID, runTh, herdr, summary sql.NullString
	err = db.QueryRowContext(ctx, `
		SELECT t.id, t.goal_id, t.title, t.description, t.owner_bot_id, t.depends_on, t.status,
		       t.run_id, t.run_thread_id, t.herdr_pane_id, t.result_summary, t.artifacts,
		       t.created_at, t.updated_at, g.room_thread_id
		FROM bot_goal_tasks t
		JOIN bot_goals g ON g.id = t.goal_id
		WHERE t.id = ? LIMIT 1`, taskID).Scan(
		&t.ID, &t.GoalID, &t.Title, &t.Description, &t.OwnerBotID, &depsRaw, &t.Status,
		&runID, &runTh, &herdr, &summary, &artRaw, &t.CreatedAt, &t.UpdatedAt, &roomID,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	hydrateTask(&t, depsRaw, artRaw, runID, runTh, herdr, summary, roomID)
	return &t, nil
}

func scanTask(s scanner, roomThreadID string) (BotGoalTask, error) {
	var t BotGoalTask
	var depsRaw, artRaw string
	var runID, runTh, herdr, summary sql.NullString
	if err := s.Scan(
		&t.ID, &t.GoalID, &t.Title, &t.Description, &t.OwnerBotID, &depsRaw, &t.Status,
		&runID, &runTh, &herdr, &summary, &artRaw, &t.CreatedAt, &t.UpdatedAt,
	); err != nil {
		return t, err
	}
	hydrateTask(&t, depsRaw, artRaw, runID, runTh, herdr, summary, roomThreadID)
	return t, nil
}

func hydrateTask(t *BotGoalTask, depsRaw, artRaw string, runID, runTh, herdr, summary sql.NullString, roomID string) {
	if !validTaskStatuses[t.Status] {
		t.Status = "todo"
	}
	t.DependsOn = []string{}
	_ = json.Unmarshal([]byte(depsRaw), &t.DependsOn)
	t.Artifacts = []BotGoalArtifact{}
	_ = json.Unmarshal([]byte(artRaw), &t.Artifacts)
	if runID.Valid && runID.String != "" {
		v := runID.String
		t.RunID = &v
	}
	if runTh.Valid && runTh.String != "" {
		v := runTh.String
		t.RunThreadID = &v
	}
	if herdr.Valid && herdr.String != "" {
		v := herdr.String
		t.HerdrPaneID = &v
	}
	if summary.Valid && summary.String != "" {
		v := summary.String
		t.ResultSummary = &v
	}
	t.RoomThreadID = roomID
}

// UpsertGoal creates a new goal or updates the room's active non-terminal goal.
func (g *GoalBoard) UpsertGoal(ctx context.Context, roomThreadID string, in UpsertGoalInput) (*BotGoal, error) {
	db, err := g.registry.db(ctx)
	if err != nil {
		return nil, err
	}
	var leadCol sql.NullString
	err = db.QueryRowContext(ctx, `SELECT lead_bot_id FROM bot_rooms WHERE thread_id = ?`, roomThreadID).Scan(&leadCol)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, berr(404, "Bot room not found")
	}
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(in.Title)
	if len(title) > 140 {
		title = title[:140]
	}
	objective := strings.TrimSpace(in.Objective)
	if len(objective) > 4000 {
		objective = objective[:4000]
	}
	if title == "" {
		return nil, berr(400, "Goal title is required")
	}
	if objective == "" {
		objective = title
	}
	var criteria []string
	for _, c := range in.AcceptanceCriteria {
		if s := strings.TrimSpace(c); s != "" {
			if len(s) > 300 {
				s = s[:300]
			}
			criteria = append(criteria, s)
			if len(criteria) >= 20 {
				break
			}
		}
	}
	if criteria == nil {
		criteria = []string{}
	}
	reqStatus := ""
	if validGoalStatuses[in.Status] {
		reqStatus = in.Status
	}
	status := reqStatus
	if status == "" {
		if in.RequireApproval {
			status = "awaiting_plan_ok"
		} else {
			status = "planning"
		}
	}
	var leadBotID any
	if in.LeadBotID != "" {
		if b, _ := g.registry.GetBot(ctx, in.LeadBotID); b != nil {
			leadBotID = b.ID
		}
	}
	if leadBotID == nil && leadCol.Valid && leadCol.String != "" {
		leadBotID = leadCol.String
	}
	now := nowISO()

	existing, _ := g.GetActiveGoal(ctx, roomThreadID)
	if existing != nil && existing.Status != "done" && existing.Status != "cancelled" {
		useCrit := existing.AcceptanceCriteria
		if in.HasCriteria || len(in.AcceptanceCriteria) > 0 {
			useCrit = criteria
		}
		useStatus := existing.Status
		if reqStatus != "" {
			useStatus = reqStatus
		}
		critBytes, _ := json.Marshal(useCrit)
		_, err = db.ExecContext(ctx, `
			UPDATE bot_goals SET title = ?, objective = ?, acceptance_criteria = ?, status = ?, lead_bot_id = ?, updated_at = ?
			WHERE id = ?`, title, objective, string(critBytes), useStatus, leadBotID, now, existing.ID)
		if err != nil {
			return nil, err
		}
		g.emit(roomThreadID)
		return g.GetGoalByID(ctx, existing.ID)
	}

	id := "goal_" + shortID()
	critBytes, _ := json.Marshal(criteria)
	_, err = db.ExecContext(ctx, `
		INSERT INTO bot_goals (
			id, room_thread_id, title, objective, acceptance_criteria, decisions,
			status, lead_bot_id, approval_id, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, '[]', ?, ?, NULL, ?, ?)`,
		id, roomThreadID, title, objective, string(critBytes), status, leadBotID, now, now,
	)
	if err != nil {
		return nil, err
	}
	_, _ = db.ExecContext(ctx, `UPDATE bot_rooms SET active_goal_id = ?, updated_at = ? WHERE thread_id = ?`, id, now, roomThreadID)
	g.emit(roomThreadID)
	return g.GetGoalByID(ctx, id)
}

// SetGoalStatus updates the room's active goal status.
func (g *GoalBoard) SetGoalStatus(ctx context.Context, roomThreadID, status string) (*BotGoal, error) {
	db, err := g.registry.db(ctx)
	if err != nil {
		return nil, err
	}
	if !validGoalStatuses[status] {
		return nil, berr(400, fmt.Sprintf("Invalid goal status: %s", status))
	}
	goal, err := g.GetActiveGoal(ctx, roomThreadID)
	if err != nil {
		return nil, err
	}
	if goal == nil {
		return nil, berr(404, "No active goal in this room")
	}
	now := nowISO()
	_, err = db.ExecContext(ctx, `UPDATE bot_goals SET status = ?, updated_at = ? WHERE id = ?`, status, now, goal.ID)
	if err != nil {
		return nil, err
	}
	g.emit(roomThreadID)
	return g.GetGoalByID(ctx, goal.ID)
}

// AddDecision appends a decision record to the active goal.
func (g *GoalBoard) AddDecision(ctx context.Context, roomThreadID, text, byBotID string) (*BotGoal, error) {
	db, err := g.registry.db(ctx)
	if err != nil {
		return nil, err
	}
	goal, err := g.GetActiveGoal(ctx, roomThreadID)
	if err != nil {
		return nil, err
	}
	if goal == nil {
		return nil, berr(404, "No active goal in this room")
	}
	clean := strings.TrimSpace(text)
	if len(clean) > 600 {
		clean = clean[:600]
	}
	if clean == "" {
		return nil, berr(400, "Decision text is required")
	}
	next := append(goal.Decisions, BotGoalDecision{
		ID: "dec_" + shortID(), Text: clean, ByBotID: byBotID, At: nowISO(),
	})
	if len(next) > 50 {
		next = next[len(next)-50:]
	}
	raw, _ := json.Marshal(next)
	now := nowISO()
	_, err = db.ExecContext(ctx, `UPDATE bot_goals SET decisions = ?, updated_at = ? WHERE id = ?`, string(raw), now, goal.ID)
	if err != nil {
		return nil, err
	}
	g.emit(roomThreadID)
	return g.GetGoalByID(ctx, goal.ID)
}

// AddTask inserts a DAG-validated task node on the room's active goal.
func (g *GoalBoard) AddTask(ctx context.Context, roomThreadID string, in AddGoalTaskInput) (*BotGoalTask, error) {
	db, err := g.registry.db(ctx)
	if err != nil {
		return nil, err
	}
	goal, err := g.GetActiveGoal(ctx, roomThreadID)
	if err != nil {
		return nil, err
	}
	if goal == nil {
		return nil, berr(404, "No active goal in this room; create one first")
	}
	title := strings.TrimSpace(in.Title)
	if len(title) > 160 {
		title = title[:160]
	}
	if title == "" {
		return nil, berr(400, "Task title is required")
	}
	desc := strings.TrimSpace(in.Description)
	if len(desc) > 4000 {
		desc = desc[:4000]
	}
	if desc == "" {
		desc = title
	}
	ownerRef := in.OwnerBotID
	if strings.TrimSpace(ownerRef) == "" {
		ownerRef = DefaultBotID
	}
	owner, err := g.registry.GetBot(ctx, ownerRef)
	if err != nil {
		return nil, err
	}
	if owner == nil {
		return nil, berr(404, fmt.Sprintf("Unknown owner bot: %s", ownerRef))
	}

	existingIDs := map[string]bool{}
	for _, t := range goal.Tasks {
		existingIDs[t.ID] = true
	}
	deps := dedupNonEmpty(in.DependsOn)
	for _, d := range deps {
		if !existingIDs[d] {
			return nil, berr(400, fmt.Sprintf("Unknown dependency task id: %s", d))
		}
	}
	id := "gtask_" + shortID()
	nodes := make([]DepNode, 0, len(goal.Tasks)+1)
	for _, t := range goal.Tasks {
		nodes = append(nodes, DepNode{ID: t.ID, DependsOn: t.DependsOn})
	}
	nodes = append(nodes, DepNode{ID: id, DependsOn: deps})
	if HasDependencyCycle(nodes) {
		return nil, berr(400, "Task dependencies cannot form a cycle")
	}

	depsBytes, _ := json.Marshal(deps)
	now := nowISO()
	_, err = db.ExecContext(ctx, `
		INSERT INTO bot_goal_tasks (
			id, goal_id, title, description, owner_bot_id, depends_on,
			status, run_id, run_thread_id, herdr_pane_id, result_summary,
			artifacts, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, 'todo', NULL, NULL, NULL, NULL, '[]', ?, ?)`,
		id, goal.ID, title, desc, owner.ID, string(depsBytes), now, now,
	)
	if err != nil {
		return nil, err
	}
	_, _ = db.ExecContext(ctx, `UPDATE bot_goals SET updated_at = ? WHERE id = ?`, now, goal.ID)
	g.emit(roomThreadID)
	return g.GetTaskByID(ctx, id)
}

// UpdateTask patches an existing goal task and validates DAG acyclicity.
func (g *GoalBoard) UpdateTask(ctx context.Context, taskID string, in UpdateGoalTaskInput) (*BotGoalTask, error) {
	db, err := g.registry.db(ctx)
	if err != nil {
		return nil, err
	}
	existing, err := g.GetTaskByID(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, berr(404, "Goal task not found")
	}
	goal, err := g.GetGoalByID(ctx, existing.GoalID)
	if err != nil || goal == nil {
		return nil, berr(404, "Parent goal not found")
	}

	title := existing.Title
	if in.Title != nil {
		t := strings.TrimSpace(*in.Title)
		if len(t) > 160 {
			t = t[:160]
		}
		if t == "" {
			return nil, berr(400, "Task title cannot be empty")
		}
		title = t
	}
	desc := existing.Description
	if in.Description != nil {
		d := strings.TrimSpace(*in.Description)
		if len(d) > 4000 {
			d = d[:4000]
		}
		desc = d
	}
	ownerBotID := existing.OwnerBotID
	if in.OwnerBotID != nil {
		owner, err := g.registry.GetBot(ctx, *in.OwnerBotID)
		if err != nil {
			return nil, err
		}
		if owner == nil {
			return nil, berr(404, fmt.Sprintf("Unknown owner bot: %s", *in.OwnerBotID))
		}
		ownerBotID = owner.ID
	}
	deps := existing.DependsOn
	if in.HasDependsOn {
		siblings := map[string]bool{}
		for _, t := range goal.Tasks {
			if t.ID != taskID {
				siblings[t.ID] = true
			}
		}
		var filtered []string
		for _, d := range dedupNonEmpty(in.DependsOn) {
			if siblings[d] {
				filtered = append(filtered, d)
			}
		}
		if filtered == nil {
			filtered = []string{}
		}
		nodes := make([]DepNode, 0, len(goal.Tasks))
		for _, t := range goal.Tasks {
			d := t.DependsOn
			if t.ID == taskID {
				d = filtered
			}
			nodes = append(nodes, DepNode{ID: t.ID, DependsOn: d})
		}
		if HasDependencyCycle(nodes) {
			return nil, berr(400, "Task dependencies cannot form a cycle")
		}
		deps = filtered
	}
	status := existing.Status
	if in.Status != nil && validTaskStatuses[*in.Status] {
		status = *in.Status
	}
	runID := existing.RunID
	if in.ClearRunID {
		runID = nil
	} else if in.RunID != nil {
		runID = in.RunID
	}
	runTh := existing.RunThreadID
	if in.ClearRunThID {
		runTh = nil
	} else if in.RunThreadID != nil {
		runTh = in.RunThreadID
	}
	herdr := existing.HerdrPaneID
	if in.ClearHerdr {
		herdr = nil
	} else if in.HerdrPaneID != nil {
		herdr = in.HerdrPaneID
	}
	summary := existing.ResultSummary
	if in.ClearSummary {
		summary = nil
	} else if in.ResultSummary != nil {
		s := *in.ResultSummary
		if len(s) > 2000 {
			s = s[:2000]
		}
		summary = &s
	}
	arts := existing.Artifacts
	if in.HasArtifacts {
		arts = in.Artifacts
		if arts == nil {
			arts = []BotGoalArtifact{}
		}
	}
	if in.AddArtifact != nil && strings.TrimSpace(in.AddArtifact.URI) != "" {
		uri := strings.TrimSpace(in.AddArtifact.URI)
		if len(uri) > 500 {
			uri = uri[:500]
		}
		label := strings.TrimSpace(in.AddArtifact.Label)
		if label == "" {
			label = uri
		}
		if len(label) > 120 {
			label = label[:120]
		}
		dup := false
		for _, a := range arts {
			if a.URI == uri {
				dup = true
				break
			}
		}
		if !dup {
			arts = append(arts, BotGoalArtifact{Label: label, URI: uri})
			if len(arts) > 20 {
				arts = arts[len(arts)-20:]
			}
		}
	}

	depsBytes, _ := json.Marshal(deps)
	artsBytes, _ := json.Marshal(arts)
	now := nowISO()
	_, err = db.ExecContext(ctx, `
		UPDATE bot_goal_tasks SET
			title = ?, description = ?, owner_bot_id = ?, depends_on = ?,
			status = ?, run_id = ?, run_thread_id = ?, herdr_pane_id = ?,
			result_summary = ?, artifacts = ?, updated_at = ?
		WHERE id = ?`,
		title, desc, ownerBotID, string(depsBytes),
		status, nullStrPtr(runID), nullStrPtr(runTh), nullStrPtr(herdr),
		nullStrPtr(summary), string(artsBytes), now, taskID,
	)
	if err != nil {
		return nil, err
	}
	_, _ = db.ExecContext(ctx, `UPDATE bot_goals SET updated_at = ? WHERE id = ?`, now, goal.ID)
	g.emit(existing.RoomThreadID)
	return g.GetTaskByID(ctx, taskID)
}

// DeleteTask deletes a task and prunes dangling dependency pointers on sibling tasks.
func (g *GoalBoard) DeleteTask(ctx context.Context, taskID string) (bool, error) {
	db, err := g.registry.db(ctx)
	if err != nil {
		return false, err
	}
	existing, err := g.GetTaskByID(ctx, taskID)
	if err != nil || existing == nil {
		return false, err
	}
	goal, _ := g.GetGoalByID(ctx, existing.GoalID)
	if _, err := db.ExecContext(ctx, `DELETE FROM bot_goal_tasks WHERE id = ?`, taskID); err != nil {
		return false, err
	}
	if goal != nil {
		now := nowISO()
		for _, t := range goal.Tasks {
			if t.ID == taskID {
				continue
			}
			var next []string
			changed := false
			for _, d := range t.DependsOn {
				if d == taskID {
					changed = true
				} else {
					next = append(next, d)
				}
			}
			if changed {
				if next == nil {
					next = []string{}
				}
				b, _ := json.Marshal(next)
				_, _ = db.ExecContext(ctx, `UPDATE bot_goal_tasks SET depends_on = ?, updated_at = ? WHERE id = ?`, string(b), now, t.ID)
			}
		}
		_, _ = db.ExecContext(ctx, `UPDATE bot_goals SET updated_at = ? WHERE id = ?`, now, goal.ID)
	}
	g.emit(existing.RoomThreadID)
	return true, nil
}

// FindReadyTasks returns todo tasks whose dependencies are all done (when goal is executing).
func (g *GoalBoard) FindReadyTasks(ctx context.Context, goalID string) []BotGoalTask {
	goal, err := g.GetGoalByID(ctx, goalID)
	if err != nil || goal == nil || goal.Status != "executing" {
		return nil
	}
	statusByID := make(map[string]string, len(goal.Tasks))
	for _, t := range goal.Tasks {
		statusByID[t.ID] = t.Status
	}
	var ready []BotGoalTask
	for _, t := range goal.Tasks {
		if t.Status != "todo" {
			continue
		}
		allDone := true
		for _, dep := range t.DependsOn {
			if statusByID[dep] != "done" {
				allDone = false
				break
			}
		}
		if allDone {
			ready = append(ready, t)
		}
	}
	return ready
}

// ReplaceHerdrPane updates any goal task bound to oldPane to point at newPane
// after a Herdr failover handoff, emitting room updates for affected rooms.
func (g *GoalBoard) ReplaceHerdrPane(ctx context.Context, oldPane, newPane string) {
	if g == nil || oldPane == "" || newPane == "" || oldPane == newPane {
		return
	}
	db, err := g.registry.db(ctx)
	if err != nil {
		return
	}
	rows, err := db.QueryContext(ctx, `
		SELECT DISTINCT g.room_thread_id
		FROM bot_goal_tasks t
		JOIN bot_goals g ON g.id = t.goal_id
		WHERE t.herdr_pane_id = ?`, oldPane)
	if err != nil {
		return
	}
	var rooms []string
	for rows.Next() {
		var r string
		if rows.Scan(&r) == nil && r != "" {
			rooms = append(rooms, r)
		}
	}
	rows.Close()
	if len(rooms) == 0 {
		return
	}
	now := nowISO()
	if _, err := db.ExecContext(ctx, `UPDATE bot_goal_tasks SET herdr_pane_id = ?, updated_at = ? WHERE herdr_pane_id = ?`, newPane, now, oldPane); err != nil {
		return
	}
	for _, r := range rooms {
		g.emit(r)
	}
}

// FormatPromptBlock formats the active goal blackboard concisely for bot prompts.
func (g *GoalBoard) FormatPromptBlock(ctx context.Context, roomThreadID string, botsByID map[string]BotProfile) string {
	goal, err := g.GetActiveGoal(ctx, roomThreadID)
	if err != nil || goal == nil || goal.Status == "cancelled" {
		return ""
	}
	lines := []string{
		fmt.Sprintf(`<room_goal id="%s" status="%s">`, goal.ID, goal.Status),
		"Title: " + goal.Title,
		"Objective: " + goal.Objective,
	}
	if len(goal.AcceptanceCriteria) > 0 {
		lines = append(lines, "Acceptance Criteria:")
		for i, c := range goal.AcceptanceCriteria {
			lines = append(lines, fmt.Sprintf("  %d. %s", i+1, c))
		}
	}
	if len(goal.Decisions) > 0 {
		lines = append(lines, "Key Decisions:")
		start := 0
		if len(goal.Decisions) > 10 {
			start = len(goal.Decisions) - 10
		}
		for _, d := range goal.Decisions[start:] {
			who := d.ByBotID
			if b, ok := botsByID[d.ByBotID]; ok {
				who = b.Slug
			}
			lines = append(lines, fmt.Sprintf("  - [%s] %s", who, d.Text))
		}
	}
	if len(goal.Tasks) > 0 {
		lines = append(lines, "Tasks:")
		for _, t := range goal.Tasks {
			owner := t.OwnerBotID
			if b, ok := botsByID[t.OwnerBotID]; ok {
				owner = b.Slug
			}
			deps := ""
			if len(t.DependsOn) > 0 {
				deps = " deps:[" + strings.Join(t.DependsOn, ",") + "]"
			}
			sum := ""
			if t.ResultSummary != nil && *t.ResultSummary != "" {
				s := *t.ResultSummary
				if len(s) > 160 {
					s = s[:160]
				}
				sum = " — " + s
			}
			arts := ""
			if len(t.Artifacts) > 0 {
				var ps []string
				for _, a := range t.Artifacts {
					ps = append(ps, a.Label+":"+a.URI)
				}
				arts = " artifacts:[" + strings.Join(ps, ", ") + "]"
			}
			lines = append(lines, fmt.Sprintf("  - %s [%s] @%s%s: %s%s%s", t.ID, t.Status, owner, deps, t.Title, sum, arts))
		}
	}
	lines = append(lines, "</room_goal>")
	return strings.Join(lines, "\n")
}

func dedupNonEmpty(xs []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, x := range xs {
		s := strings.TrimSpace(x)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
