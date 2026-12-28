package api

import (
	"context"
	"encoding/base64"
	"net/url"
)

// Multi-bot personal agents, collaborative Rooms, Goal Blackboard, and group
// chat memberships (electron/personal/botRoutes.ts).

// BotAuthorMeta is metadata.botAuthor on an assistant message.
type BotAuthorMeta struct {
	BotID  string  `json:"botId"`
	Slug   string  `json:"slug"`
	Name   string  `json:"name"`
	Avatar *string `json:"avatar,omitempty"`
	Color  *string `json:"color,omitempty"`

	// What the reply was written with, on a message whose turn is known:
	// "provider:model", that model's name, and the harness it ran in.
	Model     string `json:"model,omitempty"`
	ModelName string `json:"modelName,omitempty"`
	Harness   string `json:"harness,omitempty"`
}

// BotGroupMembership binds a persistent bot to a Team channel or external group.
type BotGroupMembership struct {
	ID         string         `json:"id"`
	BotID      string         `json:"botId"`
	TargetKind string         `json:"targetKind"` // team_channel | external_group
	Platform   string         `json:"platform"`   // team | telegram | discord | feishu | lark | weixin
	TargetID   string         `json:"targetId"`
	TargetName *string        `json:"targetName,omitempty"`
	Mode       string         `json:"mode"` // on_mention | active | silent
	Enabled    bool           `json:"enabled"`
	Bot        *BotAuthorMeta `json:"bot,omitempty"`
}

// GroupTarget is a discoverable Team channel or external group chat.
type GroupTarget struct {
	TargetKind string `json:"targetKind"`
	Platform   string `json:"platform"`
	TargetID   string `json:"targetId"`
	TargetName string `json:"targetName"`
	ThreadID   string `json:"threadId,omitempty"`
}

// BotProfile is a persistent personal bot.
type BotProfile struct {
	ID              string               `json:"id"`
	Slug            string               `json:"slug"`
	Name            string               `json:"name"`
	Avatar          *string              `json:"avatar,omitempty"`
	Color           string               `json:"color"`
	Description     string               `json:"description"`
	IsDefault       bool                 `json:"isDefault"`
	SoulPath        string               `json:"soulPath"`
	DmThreadID      *string              `json:"dmThreadId,omitempty"`
	Model           *string              `json:"model,omitempty"`
	ReasoningEffort *string              `json:"reasoningEffort,omitempty"`
	WorkspaceID     *string              `json:"workspaceId,omitempty"`
	DailyBudgetUsd  *float64             `json:"dailyBudgetUsd,omitempty"`
	SpentTodayUsd   float64              `json:"spentTodayUsd,omitempty"`
	Proactive       bool                 `json:"proactive"`
	Enabled         bool                 `json:"enabled"`
	Soul            string               `json:"soul,omitempty"`
	Groups          []BotGroupMembership `json:"groups,omitempty"`
	Channels        []BotChannelBinding  `json:"channels,omitempty"`
}

// BotChannelBinding is a chat (Telegram/Discord/Feishu/Lark/WeChat) that
// belongs to a bot: its messages continue the bot's DM thread.
type BotChannelBinding struct {
	Platform string `json:"platform"`
	ChatID   string `json:"chatId"`
	Name     string `json:"name,omitempty"`
	BotID    string `json:"botId,omitempty"`
}

// BotTemplate is a managed-agent-derived starter template for creating a bot.
type BotTemplate struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	Avatar      string `json:"avatar"`
	Color       string `json:"color"`
	Description string `json:"description"`
	Model       string `json:"model,omitempty"`
}

// BotProposal is a bot-initiated suggestion to create a new persistent bot.
type BotProposal struct {
	ID              string `json:"id"`
	ProposedByBotID string `json:"proposedByBotId"`
	Reason          string `json:"reason"`
	Status          string `json:"status"`
	Input           struct {
		Name        string `json:"name"`
		Slug        string `json:"slug,omitempty"`
		Avatar      string `json:"avatar,omitempty"`
		Description string `json:"description,omitempty"`
	} `json:"input"`
}

// BotRoomMember is a bot participating in a collaborative Bot Room.
type BotRoomMember struct {
	BotID       string  `json:"botId"`
	Slug        string  `json:"slug"`
	Name        string  `json:"name"`
	Avatar      *string `json:"avatar,omitempty"`
	Color       string  `json:"color"`
	Description string  `json:"description"`
	Role        string  `json:"role"` // lead | member | reviewer
	Enabled     bool    `json:"enabled"`
}

// BotGoalDecision is one key decision logged on the room's Goal Blackboard.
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
}

// BotGoal is a room's shared objective & task board.
type BotGoal struct {
	ID                 string            `json:"id"`
	RoomThreadID       string            `json:"roomThreadId"`
	Title              string            `json:"title"`
	Objective          string            `json:"objective"`
	AcceptanceCriteria []string          `json:"acceptanceCriteria"`
	Decisions          []BotGoalDecision `json:"decisions"`
	Status             string            `json:"status"` // planning | awaiting_plan_ok | executing | review | done | cancelled
	LeadBotID          *string           `json:"leadBotId,omitempty"`
	Tasks              []BotGoalTask     `json:"tasks"`
}

// BotRoom is a multi-bot collaborative room bound 1:1 to a chat thread.
type BotRoom struct {
	ThreadID            string          `json:"threadId"`
	Title               string          `json:"title"`
	Description         string          `json:"description"`
	Mode                string          `json:"mode"` // group (old rooms: manual | lead | roundtable)
	LeadBotID           *string         `json:"leadBotId,omitempty"`
	MaxConsecutiveTurns int             `json:"maxConsecutiveTurns"`
	BudgetUsd           *float64        `json:"budgetUsd,omitempty"`
	SpentUsd            float64         `json:"spentUsd"`
	Paused              bool            `json:"paused"`
	PauseReason         *string         `json:"pauseReason,omitempty"`
	Members             []BotRoomMember `json:"members"`
	Goal                *BotGoal        `json:"goal,omitempty"`
	Runtime             struct {
		SpeakingBotID *string  `json:"speakingBotId,omitempty"`
		QueuedBotIDs  []string `json:"queuedBotIds"`
		// ThinkingBotIDs: every member thinking now, longest first (the
		// members think at once). nil from a server before concurrent
		// rooms, which only has SpeakingBotID.
		ThinkingBotIDs      []string `json:"thinkingBotIds"`
		SpeakingBotIDs      []string `json:"speakingBotIds"`
		ConsecutiveBotTurns int      `json:"consecutiveBotTurns"`
	} `json:"runtime"`
}

type BotsListResponse struct {
	Bots      []BotProfile  `json:"bots"`
	Proposals []BotProposal `json:"proposals"`
	// Arranged reports whether a person put the bots in an order of their
	// own; nil from a server that keeps none (older than 0.4.3101).
	Arranged *bool `json:"arranged"`
}

type GroupTargetsResponse struct {
	Targets     []GroupTarget        `json:"targets"`
	Memberships []BotGroupMembership `json:"memberships"`
	Bindings    []BotChannelBinding  `json:"bindings"`
}

func (c *Client) ListBots(ctx context.Context, includeDisabled bool) (*BotsListResponse, error) {
	path := "/api/bots"
	if includeDisabled {
		path += "?all=1"
	}
	var out BotsListResponse
	if err := c.do(ctx, "GET", path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListBotTemplates(ctx context.Context) ([]BotTemplate, error) {
	var out struct {
		Templates []BotTemplate `json:"templates"`
	}
	if err := c.do(ctx, "GET", "/api/bots/templates", nil, &out); err != nil {
		return nil, err
	}
	return out.Templates, nil
}

func (c *Client) CreateBot(ctx context.Context, body map[string]any) (*BotProfile, error) {
	var out BotProfile
	if err := c.do(ctx, "POST", "/api/bots", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateBotFromTemplate(ctx context.Context, templateID string) (*BotProfile, error) {
	var out BotProfile
	if err := c.do(ctx, "POST", "/api/bots/from-template", map[string]any{"templateId": templateID}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateBot(ctx context.Context, id string, patch map[string]any) (*BotProfile, error) {
	var out BotProfile
	if err := c.do(ctx, "PUT", "/api/bots/"+url.PathEscape(id), patch, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// OrderBots has the server list the bots in this order; no ids puts back
// the order they were made in.
func (c *Client) OrderBots(ctx context.Context, ids []string) error {
	if ids == nil {
		ids = []string{}
	}
	return c.do(ctx, "PUT", "/api/bots/order", map[string]any{"ids": ids}, nil)
}

// SaveBotPicture keeps a bot's picture on the server and returns its id.
func (c *Client) SaveBotPicture(ctx context.Context, raw []byte) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	err := c.do(ctx, "POST", "/api/bots/pictures", map[string]any{"data": base64.StdEncoding.EncodeToString(raw)}, &out)
	return out.ID, err
}

// BotPictureURL is where the server gives picture id.
func (c *Client) BotPictureURL(id string) string {
	return c.Base + "/api/bots/pictures/" + url.PathEscape(id)
}

func (c *Client) DeleteBot(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", "/api/bots/"+url.PathEscape(id), nil, nil)
}

func (c *Client) GetBotSoul(ctx context.Context, id string) (string, error) {
	var out struct {
		Content string `json:"content"`
	}
	if err := c.do(ctx, "GET", "/api/bots/"+url.PathEscape(id)+"/soul", nil, &out); err != nil {
		return "", err
	}
	return out.Content, nil
}

func (c *Client) UpdateBotSoul(ctx context.Context, id, content string) error {
	return c.do(ctx, "PUT", "/api/bots/"+url.PathEscape(id)+"/soul", map[string]any{"content": content}, nil)
}

// BotUser is a bot's own USER.md: "" when it reads the owner's, nil when
// it can't have one (the default bot, or a server older than 0.4.3068).
func (c *Client) BotUser(ctx context.Context, id string) (*string, error) {
	var out struct {
		User *string `json:"user"`
	}
	if err := c.do(ctx, "GET", "/api/bots/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return out.User, nil
}

// UpdateBotUser writes a bot's own USER.md; blank takes it away.
func (c *Client) UpdateBotUser(ctx context.Context, id, content string) error {
	return c.do(ctx, "PUT", "/api/bots/"+url.PathEscape(id)+"/user", map[string]any{"content": content}, nil)
}

func (c *Client) OpenBotDM(ctx context.Context, id string) (string, error) {
	var out struct {
		ThreadID string `json:"threadId"`
	}
	if err := c.do(ctx, "POST", "/api/bots/"+url.PathEscape(id)+"/dm", map[string]any{}, &out); err != nil {
		return "", err
	}
	return out.ThreadID, nil
}

// NewBotDM puts a fresh chat in the place of the bot's current one, which
// goes to Archived (POST /api/bots/:id/dm/new). When the current one is
// still empty it stays, and its id comes back.
func (c *Client) NewBotDM(ctx context.Context, id string) (string, error) {
	var out struct {
		ThreadID string `json:"threadId"`
	}
	if err := c.do(ctx, "POST", "/api/bots/"+url.PathEscape(id)+"/dm/new", map[string]any{}, &out); err != nil {
		return "", err
	}
	return out.ThreadID, nil
}

func (c *Client) DecideBotProposal(ctx context.Context, id, decision string) error {
	return c.do(ctx, "POST", "/api/bots/proposals/"+url.PathEscape(id), map[string]any{"decision": decision}, nil)
}

func (c *Client) ListGroupTargets(ctx context.Context) (*GroupTargetsResponse, error) {
	var out GroupTargetsResponse
	if err := c.do(ctx, "GET", "/api/groups/targets", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) JoinBotGroup(ctx context.Context, botID string, body map[string]any) (*BotGroupMembership, error) {
	var out BotGroupMembership
	if err := c.do(ctx, "POST", "/api/bots/"+url.PathEscape(botID)+"/groups", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// BindBotChannel makes a chat belong to the bot (taking it from any other).
func (c *Client) BindBotChannel(ctx context.Context, botID, platform, chatID, name string) (*BotProfile, error) {
	var out BotProfile
	body := map[string]any{"platform": platform, "chatId": chatID, "name": name}
	if err := c.do(ctx, "POST", "/api/bots/"+url.PathEscape(botID)+"/channels", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UnbindBotChannel lets the chat go back to a thread of its own.
func (c *Client) UnbindBotChannel(ctx context.Context, botID, platform, chatID string) error {
	q := url.Values{"platform": {platform}, "chatId": {chatID}}
	return c.do(ctx, "DELETE", "/api/bots/"+url.PathEscape(botID)+"/channels?"+q.Encode(), nil, nil)
}

func (c *Client) LeaveBotGroup(ctx context.Context, botID, membershipID string) error {
	return c.do(ctx, "DELETE", "/api/bots/"+url.PathEscape(botID)+"/groups/"+url.PathEscape(membershipID), nil, nil)
}

func (c *Client) ListRooms(ctx context.Context) ([]BotRoom, error) {
	var out struct {
		Rooms []BotRoom `json:"rooms"`
	}
	if err := c.do(ctx, "GET", "/api/rooms", nil, &out); err != nil {
		return nil, err
	}
	return out.Rooms, nil
}

func (c *Client) GetRoom(ctx context.Context, threadID string) (*BotRoom, error) {
	var out BotRoom
	if err := c.do(ctx, "GET", "/api/rooms/"+url.PathEscape(threadID), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CreateRoom(ctx context.Context, body map[string]any) (*BotRoom, error) {
	var out BotRoom
	if err := c.do(ctx, "POST", "/api/rooms", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateRoom(ctx context.Context, threadID string, patch map[string]any) (*BotRoom, error) {
	var out BotRoom
	if err := c.do(ctx, "PUT", "/api/rooms/"+url.PathEscape(threadID), patch, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteRoom(ctx context.Context, threadID string, deleteThread bool) error {
	path := "/api/rooms/" + url.PathEscape(threadID)
	if deleteThread {
		path += "?deleteThread=1"
	}
	return c.do(ctx, "DELETE", path, nil, nil)
}

func (c *Client) AddRoomMember(ctx context.Context, threadID, botID, role string) (*BotRoom, error) {
	var out BotRoom
	if err := c.do(ctx, "POST", "/api/rooms/"+url.PathEscape(threadID)+"/members", map[string]any{"botId": botID, "role": role}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) RemoveRoomMember(ctx context.Context, threadID, botID string) (*BotRoom, error) {
	var out BotRoom
	if err := c.do(ctx, "DELETE", "/api/rooms/"+url.PathEscape(threadID)+"/members/"+url.PathEscape(botID), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) PauseRoom(ctx context.Context, threadID, reason string) (*BotRoom, error) {
	var out BotRoom
	if err := c.do(ctx, "POST", "/api/rooms/"+url.PathEscape(threadID)+"/pause", map[string]any{"reason": reason}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ResumeRoom(ctx context.Context, threadID string) (*BotRoom, error) {
	var out BotRoom
	if err := c.do(ctx, "POST", "/api/rooms/"+url.PathEscape(threadID)+"/resume", map[string]any{}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpsertRoomGoal(ctx context.Context, threadID string, body map[string]any) (*BotGoal, error) {
	var out BotGoal
	if err := c.do(ctx, "PUT", "/api/rooms/"+url.PathEscape(threadID)+"/goal", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) StartRoomGoal(ctx context.Context, threadID string) error {
	return c.do(ctx, "POST", "/api/rooms/"+url.PathEscape(threadID)+"/goal/start", map[string]any{}, nil)
}

func (c *Client) SetRoomGoalStatus(ctx context.Context, threadID, status string) error {
	return c.do(ctx, "POST", "/api/rooms/"+url.PathEscape(threadID)+"/goal/status", map[string]any{"status": status}, nil)
}

func (c *Client) AddRoomTask(ctx context.Context, threadID string, body map[string]any) (*BotGoalTask, error) {
	var out BotGoalTask
	if err := c.do(ctx, "POST", "/api/rooms/"+url.PathEscape(threadID)+"/goal/tasks", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
