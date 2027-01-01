package api

// Legion (docs/legion.md): standing squads of agents with callsigns, ranks
// and a record, built on Lead. The server is electron/legion; these are its
// /api/legion routes as the desktop uses them.

import (
	"context"
	"net/http"
	"net/url"
)

type LegionStats struct {
	Ops     int     `json:"ops"`
	Wins    int     `json:"wins"`
	Reworks int     `json:"reworks"`
	Minutes float64 `json:"minutes"`
}

type LegionComputer struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// LegionUnit is a unit with its rank worked out.
type LegionUnit struct {
	ID        string          `json:"id"`
	Callsign  string          `json:"callsign"`
	Role      string          `json:"role"` // cmd, eng, rev, sco
	Agent     string          `json:"agent"`
	Model     string          `json:"model,omitempty"`
	Effort    string          `json:"effort,omitempty"` // its thinking effort, in its agent's terms; "" is the default
	Computer  *LegionComputer `json:"computer,omitempty"`
	Notes     []string        `json:"notes"`
	Stats     LegionStats     `json:"stats"`
	Rank      int             `json:"rank"`
	RankName  string          `json:"rankName"`
	Squads    []string        `json:"squads"`
	CreatedAt int64           `json:"createdAt"`

	Skills      []string        `json:"skills,omitempty"`
	Abilities   []LegionAbility `json:"abilities,omitempty"`
	Lessons     []LegionLesson  `json:"lessons,omitempty"`
	PendingPerk *LegionPerk     `json:"pendingPerk,omitempty"`
	History     []LegionService `json:"history,omitempty"`
	Origin      *LegionOrigin   `json:"origin,omitempty"`
	Record      LegionRecord    `json:"record"`
	Support     []LegionSupport `json:"support,omitempty"`
	Busy        bool            `json:"busy"`
}

type LegionAbility struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	Rank int    `json:"rank"`
	At   int64  `json:"at"`
	From string `json:"from"`
}

type LegionLesson struct {
	Text string `json:"text"`
	At   int64  `json:"at"`
	OpID string `json:"opId"`
}

type LegionPerkOption struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	From string `json:"from"`
}

// LegionPerk is a promotion's choice of two abilities, waiting for the user.
type LegionPerk struct {
	Rank    int                `json:"rank"`
	OpID    string             `json:"opId"`
	Options []LegionPerkOption `json:"options"`
}

// LegionService is one operation in a unit's record.
type LegionService struct {
	OpID    string   `json:"opId"`
	At      int64    `json:"at"`
	Won     bool     `json:"won"`
	Minutes float64  `json:"minutes"`
	Cost    float64  `json:"cost"`
	Reworks int      `json:"reworks"`
	With    []string `json:"with"`
}

type LegionOrigin struct {
	Ref   string `json:"ref"`
	Title string `json:"title"`
}

// LegionRecord is a unit's record at a glance: win rate, rework rate (0..1),
// median minutes and dollars per operation.
type LegionRecord struct {
	Rate          float64 `json:"rate"`
	ReworkRate    float64 `json:"reworkRate"`
	MedianMinutes float64 `json:"medianMinutes"`
	CostPerOp     float64 `json:"costPerOp"`
}

// LegionSupport is a unit it fought beside; Link is a strong pair.
type LegionSupport struct {
	Callsign string `json:"callsign"`
	Ops      int    `json:"ops"`
	Wins     int    `json:"wins"`
	Link     bool   `json:"link"`
}

type LegionSlot struct {
	UnitID  string      `json:"unitId"`
	Area    string      `json:"area,omitempty"`
	Why     string      `json:"why,omitempty"`
	Unit    *LegionUnit `json:"unit"`
	Recruit bool        `json:"recruit"`
}

type LegionObjective struct {
	Goal string `json:"goal,omitempty"`
	Cmd  string `json:"cmd,omitempty"`
	Dir  string `json:"dir,omitempty"`
}

type LegionOrders struct {
	Budget                float64 `json:"budget"`
	TimeLimit             int     `json:"timeLimit"`
	AskOnlyForPermissions bool    `json:"askOnlyForPermissions"`
	Worktrees             bool    `json:"worktrees"`
	NoPushMain            bool    `json:"noPushMain"`
	// Advanced.
	Base         string `json:"base,omitempty"`         // auto, here, or a computer id
	MaxRework    int    `json:"maxRework,omitempty"`    // times the reviewer may send work back
	OverBudget   string `json:"overBudget,omitempty"`   // pause, ask, continue
	Reports      string `json:"reports,omitempty"`      // rounds, all
	OnFail       string `json:"onFail,omitempty"`       // continue, halt
	ConfirmBrief *bool  `json:"confirmBrief,omitempty"` // nil = true
}

type LegionScan struct {
	Name       string   `json:"name"`
	Regions    int      `json:"regions"`
	Agents     []string `json:"agents"`
	Computers  int      `json:"computers"`
	Objectives int      `json:"objectives"`
}

// LegionScaffold is set while a squad is a fresh scaffold: it can still be
// re-templated or undone.
type LegionScaffold struct {
	Template string     `json:"template"`
	Recruits []string   `json:"recruits"`
	Scan     LegionScan `json:"scan"`
}

type LegionRun struct {
	Goal string `json:"goal,omitempty"`
	Cmd  string `json:"cmd"`
	Dir  string `json:"dir"`
	OK   bool   `json:"ok"`
	Code *int   `json:"code"`
	Ms   int64  `json:"ms"`
	Tail string `json:"tail"`
}

type LegionDebrief struct {
	At   int64       `json:"at"`
	Runs []LegionRun `json:"runs"`
}

type LegionOp struct {
	ID         string          `json:"id"`
	SquadID    string          `json:"squadId"`
	Task       string          `json:"task"`
	Lead       string          `json:"lead"`
	State      string          `json:"state"` // active, won, lost
	StartedAt  int64           `json:"startedAt"`
	EndedAt    int64           `json:"endedAt,omitempty"`
	Debriefs   []LegionDebrief `json:"debriefs"`
	Reworks    map[string]int  `json:"reworks"`
	Promotions map[string]int  `json:"promotions,omitempty"`
	MVP        string          `json:"mvp,omitempty"`
	Summary    string          `json:"summary,omitempty"`

	// The battle (absent on operations from before it).
	Phase     string           `json:"phase,omitempty"` // briefing, battle
	ScoutOnly bool             `json:"scoutOnly,omitempty"`
	Board     *LegionBoard     `json:"board,omitempty"`
	Members   []LegionMember   `json:"members,omitempty"`
	Rounds    []LegionRound    `json:"rounds,omitempty"`
	Round     int              `json:"round,omitempty"`
	Conflicts []LegionConflict `json:"conflicts,omitempty"`
	Asks      []LegionAsk      `json:"asks,omitempty"`
	Feed      []LegionFeedItem `json:"feed,omitempty"`
	Paused    bool             `json:"paused,omitempty"`
	PausedWhy string           `json:"pausedWhy,omitempty"` // "stop": the user stopped everybody
	Estimate  *LegionEstimate  `json:"estimate,omitempty"`
	Cost      float64          `json:"cost,omitempty"`
	Scouting  *LegionScouting  `json:"scouting,omitempty"`
	MVPWhy    []string         `json:"mvpWhy,omitempty"`
	Changes   *LegionChanges   `json:"changes,omitempty"`
	SignedOff bool             `json:"signedOff,omitempty"`
	LeadCost  float64          `json:"leadCost,omitempty"`
}

type LegionCell struct {
	Q int `json:"q"`
	R int `json:"r"`
}

type LegionRegion struct {
	Dir       string       `json:"dir"`
	Kind      string       `json:"kind"`
	Churn     float64      `json:"churn"`
	Cells     []LegionCell `json:"cells"`
	Scouted   bool         `json:"scouted"`
	Owner     string       `json:"owner,omitempty"`
	State     string       `json:"state"` // idle, active, taken
	Progress  float64      `json:"progress"`
	Objective string       `json:"objective,omitempty"`
	Tests     string       `json:"tests,omitempty"`
}

type LegionBoard struct {
	Regions []LegionRegion `json:"regions"`
}

type LegionSegment struct {
	Kind string `json:"kind"` // work, wait, rework
	From int64  `json:"from"`
	To   int64  `json:"to,omitempty"`
}

type LegionMember struct {
	Callsign   string          `json:"callsign"`
	UnitID     string          `json:"unitId"`
	Role       string          `json:"role"`
	Agent      string          `json:"agent"`
	Model      string          `json:"model,omitempty"`
	Effort     string          `json:"effort,omitempty"`
	Ref        string          `json:"ref,omitempty"`
	N          int             `json:"n,omitempty"`
	State      string          `json:"state"`
	Area       string          `json:"area,omitempty"`
	Base       string          `json:"base,omitempty"`
	Round      int             `json:"round,omitempty"`
	Segments   []LegionSegment `json:"segments"`
	Cost       float64         `json:"cost"`
	Reworking  bool            `json:"reworking,omitempty"`
	Reworked   bool            `json:"reworked,omitempty"`
	Reinforces string          `json:"reinforces,omitempty"`
}

type LegionTask struct {
	Callsign string `json:"callsign"`
	What     string `json:"what"`
	Area     string `json:"area,omitempty"`
	Base     string `json:"base,omitempty"`
	Est      int    `json:"est,omitempty"`
}

type LegionRound struct {
	Title     string       `json:"title"`
	Tasks     []LegionTask `json:"tasks"`
	MaxRework int          `json:"maxRework,omitempty"`
	StartedAt int64        `json:"startedAt,omitempty"`
	EndedAt   int64        `json:"endedAt,omitempty"`
}

// LegionConflict is a path several members will touch; Choice is
// owner:<callsign>, first:<callsign> or ignore.
type LegionConflict struct {
	ID        string   `json:"id"`
	Path      string   `json:"path"`
	Callsigns []string `json:"callsigns"`
	Choice    string   `json:"choice,omitempty"`
}

type LegionAsk struct {
	ID         string   `json:"id"`
	From       string   `json:"from"`
	Text       string   `json:"text"`
	Options    []string `json:"options"`
	At         int64    `json:"at"`
	Answer     string   `json:"answer,omitempty"`
	AnsweredAt int64    `json:"answeredAt,omitempty"`
	Auto       bool     `json:"auto,omitempty"`
	Kind       string   `json:"kind,omitempty"` // budget, rework, stall
}

// Open reports a question still waiting for the user. By when it was
// closed, not by its answer: one that closed itself has none.
func (q LegionAsk) Open() bool { return q.AnsweredAt == 0 }

type LegionFeedItem struct {
	At   int64          `json:"at"`
	Kind string         `json:"kind"`
	Who  string         `json:"who,omitempty"`
	Text string         `json:"text"`
	Ask  string         `json:"ask,omitempty"`
	Data map[string]any `json:"data,omitempty"`
}

type LegionEstimate struct {
	Minutes float64 `json:"minutes"`
	Cost    float64 `json:"cost"`
	Spread  float64 `json:"spread"`
}

type LegionScouting struct {
	Files int    `json:"files"`
	Ms    int64  `json:"ms"`
	At    int64  `json:"at"`
	By    string `json:"by"`
}

type LegionChanges struct {
	Files    int      `json:"files"`
	Branches []string `json:"branches"`
}

// LegionOpSquad is the squad around an operation.
type LegionOpSquad struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Formation  string            `json:"formation"`
	Cwd        string            `json:"cwd"`
	Orders     LegionOrders      `json:"orders"`
	Signoff    bool              `json:"signoff"`
	Objectives []LegionObjective `json:"objectives"`
}

// LegionOpView is an operation with what a battle panel needs around it.
type LegionOpView struct {
	Op       LegionOp           `json:"op"`
	Squad    LegionOpSquad      `json:"squad"`
	Progress map[string]float64 `json:"progress"`
}

// LegionBase is a computer members can run on.
type LegionBase struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	State    string   `json:"state"`
	Local    bool     `json:"local"`
	Cores    int      `json:"cores,omitempty"`
	Load     float64  `json:"load,omitempty"`
	MemUsed  float64  `json:"memUsed,omitempty"`
	MemTotal float64  `json:"memTotal,omitempty"`
	Tools    []string `json:"tools,omitempty"`
	Slots    int      `json:"slots"`
	Busy     int      `json:"busy"`
}

type LegionBaseOp struct {
	ID    string   `json:"id"`
	Task  string   `json:"task"`
	State string   `json:"state"`
	At    int64    `json:"at"`
	Bases []string `json:"bases"`
	Cost  float64  `json:"cost"`
}

type LegionBases struct {
	Bases    []LegionBase   `json:"bases"`
	WeekCost float64        `json:"weekCost"`
	Ops      []LegionBaseOp `json:"ops"`
}

type LegionSquad struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Cwd        string            `json:"cwd"`
	ProjectID  *string           `json:"projectId,omitempty"`
	Formation  string            `json:"formation"` // relay, pincer, race, cover
	Slots      []LegionSlot      `json:"slots"`
	Orders     LegionOrders      `json:"orders"`
	Objectives []LegionObjective `json:"objectives"`
	Signoff    bool              `json:"signoff,omitempty"`
	Scaffold   *LegionScaffold   `json:"scaffold,omitempty"`
	ActiveOp   *LegionOp         `json:"activeOp"`
	LastOp     *LegionOp         `json:"lastOp"`
	CreatedAt  int64             `json:"createdAt"`
	UpdatedAt  int64             `json:"updatedAt"`
	Record     struct {
		Wins   int    `json:"wins"`
		Losses int    `json:"losses"`
		Last   *int64 `json:"last"`
	} `json:"record"`
	// Links are support links between neighbouring slots i and i+1.
	Links []int `json:"links,omitempty"`
}

// LegionDeployed is POST /api/legion/deploy's answer: the operation and its
// commander (lead ref; threadId when that is a new Alma chat).
type LegionDeployed struct {
	Op       LegionOp `json:"op"`
	Lead     string   `json:"lead"`
	ThreadID string   `json:"threadId,omitempty"`
}

type LegionDebriefed struct {
	Op   LegionOp    `json:"op"`
	Runs []LegionRun `json:"runs"`
	Text string      `json:"text"`
}

func (c *Client) LegionSquads(ctx context.Context) ([]LegionSquad, error) {
	var out struct {
		Squads []LegionSquad `json:"squads"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/legion/squads", nil, &out); err != nil {
		return nil, err
	}
	return out.Squads, nil
}

func (c *Client) LegionRoster(ctx context.Context) ([]LegionUnit, error) {
	var out struct {
		Units []LegionUnit `json:"units"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/legion/roster", nil, &out); err != nil {
		return nil, err
	}
	return out.Units, nil
}

func (c *Client) LegionOps(ctx context.Context, squad string) ([]LegionOp, error) {
	var out struct {
		Ops []LegionOp `json:"ops"`
	}
	path := "/api/legion/ops"
	if squad != "" {
		path += "?" + url.Values{"squad": {squad}}.Encode()
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out.Ops, nil
}

// LegionScaffold assembles a squad for a project (or a folder) from the
// template; with squad set it re-templates that fresh scaffold.
func (c *Client) LegionScaffold(ctx context.Context, projectID, cwd, squad, template string) (*LegionSquad, error) {
	body := map[string]any{}
	for k, v := range map[string]string{"projectId": projectID, "cwd": cwd, "squad": squad, "template": template} {
		if v != "" {
			body[k] = v
		}
	}
	var out LegionSquad
	if err := c.do(ctx, http.MethodPost, "/api/legion/scaffold", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LegionCreateSquad makes an empty squad for a project (or a folder).
func (c *Client) LegionCreateSquad(ctx context.Context, projectID, cwd string) (*LegionSquad, error) {
	body := map[string]any{}
	if projectID != "" {
		body["projectId"] = projectID
	}
	if cwd != "" {
		body["cwd"] = cwd
	}
	var out LegionSquad
	if err := c.do(ctx, http.MethodPost, "/api/legion/squad/create", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LegionUpdateSquad changes what body names (name, formation, orders,
// objectives, slots).
func (c *Client) LegionUpdateSquad(ctx context.Context, squad string, body map[string]any) (*LegionSquad, error) {
	b := map[string]any{"squad": squad}
	for k, v := range body {
		b[k] = v
	}
	var out LegionSquad
	if err := c.do(ctx, http.MethodPost, "/api/legion/squad/update", b, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LegionUndo takes back a fresh scaffold and the recruits it brought.
func (c *Client) LegionUndo(ctx context.Context, squad string) error {
	return c.do(ctx, http.MethodPost, "/api/legion/undo", map[string]any{"squad": squad}, nil)
}

func (c *Client) LegionDeleteSquad(ctx context.Context, squad string) error {
	return c.do(ctx, http.MethodPost, "/api/legion/squad/delete", map[string]any{"squad": squad}, nil)
}

// LegionDeploy starts an operation: a new commander chat briefed with the
// squad.
func (c *Client) LegionDeploy(ctx context.Context, squad, task string, scoutOnly bool) (*LegionDeployed, error) {
	var out LegionDeployed
	body := map[string]any{"squad": squad, "task": task}
	if scoutOnly {
		body["scoutOnly"] = true
	}
	if err := c.do(ctx, http.MethodPost, "/api/legion/deploy", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LegionDebrief runs the operation's objectives; end closes it as lost.
func (c *Client) LegionDebrief(ctx context.Context, op string, signoff, end bool) (*LegionDebriefed, error) {
	body := map[string]any{"op": op}
	if signoff {
		body["signoff"] = true
	}
	if end {
		body["end"] = true
	}
	var out LegionDebriefed
	if err := c.do(ctx, http.MethodPost, "/api/legion/debrief", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ---- the battle ----

// LegionOpFor is the operation a conversation commands or fights in (a lead
// ref: alma:<thread>, herdr:<pane>); a 404 *Error when there is none.
func (c *Client) LegionOpFor(ctx context.Context, ref string) (*LegionOpView, error) {
	var out LegionOpView
	if err := c.do(ctx, http.MethodGet, "/api/legion/op?"+url.Values{"ref": {ref}}.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) LegionOpByID(ctx context.Context, op string) (*LegionOpView, error) {
	var out LegionOpView
	if err := c.do(ctx, http.MethodGet, "/api/legion/op?"+url.Values{"op": {op}}.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LegionActive is every operation in progress.
func (c *Client) LegionActive(ctx context.Context) ([]LegionOpView, error) {
	var out struct {
		Ops []LegionOpView `json:"ops"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/legion/active", nil, &out); err != nil {
		return nil, err
	}
	return out.Ops, nil
}

func (c *Client) LegionBases(ctx context.Context) (*LegionBases, error) {
	var out LegionBases
	if err := c.do(ctx, http.MethodGet, "/api/legion/bases", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Stopped: the user stopped the operation; nobody in it works until it is
// resumed.
func (o *LegionOp) Stopped() bool { return o.Paused && o.PausedWhy == "stop" }

// LegionOpAction posts a user action on an operation (confirm, resolve,
// answer, order, swap, reinforce, withdraw, pause, stop, retry) and answers the
// operation as it is after it.
func (c *Client) LegionOpAction(ctx context.Context, action, op string, body map[string]any) (*LegionOpView, error) {
	b := map[string]any{"op": op}
	for k, v := range body {
		b[k] = v
	}
	var out LegionOpView
	if err := c.do(ctx, http.MethodPost, "/api/legion/"+action, b, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LegionFollowup asks the commander to land the branches (merge) or for a
// retrospective (retro).
func (c *Client) LegionFollowup(ctx context.Context, op, kind string) error {
	return c.do(ctx, http.MethodPost, "/api/legion/followup", map[string]any{"op": op, "kind": kind}, nil)
}

// LegionPerk picks a promotion's ability (an option id, or skip).
func (c *Client) LegionPerk(ctx context.Context, unit, choice string) (*LegionUnit, error) {
	var out LegionUnit
	if err := c.do(ctx, http.MethodPost, "/api/legion/perk", map[string]any{"unit": unit, "choice": choice}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LegionRecruit adds a unit: body names role, agent, model, callsign,
// squad, area, fromRef, fromTitle.
func (c *Client) LegionRecruit(ctx context.Context, body map[string]any) (*LegionUnit, error) {
	var out LegionUnit
	if err := c.do(ctx, http.MethodPost, "/api/legion/unit/recruit", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LegionUpdateUnit changes what body names (role, agent, model, skills, notes).
func (c *Client) LegionUpdateUnit(ctx context.Context, unit string, body map[string]any) (*LegionUnit, error) {
	b := map[string]any{"unit": unit}
	for k, v := range body {
		b[k] = v
	}
	var out LegionUnit
	if err := c.do(ctx, http.MethodPost, "/api/legion/unit/update", b, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) LegionDismiss(ctx context.Context, unit string) error {
	return c.do(ctx, http.MethodPost, "/api/legion/unit/dismiss", map[string]any{"unit": unit}, nil)
}

// LegionExportUnit is the unit as a file (JSON).
func (c *Client) LegionExportUnit(ctx context.Context, unit string) (map[string]any, error) {
	var out map[string]any
	if err := c.do(ctx, http.MethodPost, "/api/legion/unit/export", map[string]any{"unit": unit}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) LegionImportUnit(ctx context.Context, file map[string]any) (*LegionUnit, error) {
	var out LegionUnit
	if err := c.do(ctx, http.MethodPost, "/api/legion/unit/import", map[string]any{"unit": file}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// HerdrAgentModels is GET /api/herdr/models?agent=&cwd=: the models a CLI
// agent started in cwd ("": anywhere) starts on and the thinking efforts each
// takes, raw, for herdr.ParseAgentLaunch. A folder inside WSL has the
// distro's agents, not Windows'.
func (c *Client) HerdrAgentModels(ctx context.Context, agent, cwd string) (any, error) {
	path := "/api/herdr/models?agent=" + url.QueryEscape(agent)
	if cwd != "" {
		path += "&cwd=" + url.QueryEscape(cwd)
	}
	var raw any
	err := c.do(ctx, "GET", path, nil, &raw)
	return raw, err
}
