package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Lead (docs/lead.md): a conversation that directs threads. Refs are
// alma:<threadId>, herdr:<pane> (this computer) and
// herdr:<computerId>/<pane> (another of the user's computers).

// LeadComputer is where a thread runs; nil is this computer.
type LeadComputer struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// LeadOpen is what a client opens for a ref: an Alma thread, or a herdr
// pane on a computer (nil = this one).
type LeadOpen struct {
	ThreadID string        `json:"threadId,omitempty"`
	Pane     string        `json:"pane,omitempty"`
	Computer *LeadComputer `json:"computer,omitempty"`
}

// LeadChild is one thread a lead directs.
type LeadChild struct {
	Ref       string        `json:"ref"`
	N         int           `json:"n"`
	Agent     string        `json:"agent"` // alma | claude | codex | pi | omp | amp | opencode | devin | hermes | agy | grok
	Kind      string        `json:"kind"`  // alma | herdr
	Computer  *LeadComputer `json:"computer"`
	Title     string        `json:"title"`
	Origin    string        `json:"origin"` // spawn | handoff | attach
	State     string        `json:"state"`  // starting | working | needs_you | done | idle | error | stopped | missing
	LastReply *string       `json:"lastReply"`
	UpdatedAt int64         `json:"updatedAt"` // ms
	Archived  bool          `json:"archived"`
	Deletable bool          `json:"deletable"` // the server has POST /api/lead/delete
	Open      LeadOpen      `json:"open"`
	// Ask is what it waits for the user for (needs_you); nil when the
	// server can't tell, or is an older one.
	Ask *LeadAsk `json:"ask,omitempty"`
	// Phase is where a stopped thread's work stands: review | merging |
	// settled | ci_failed; "" when it isn't known. PR is its pull request.
	Phase string  `json:"phase,omitempty"`
	PR    *LeadPR `json:"pr,omitempty"`
}

// LeadAsk is a thread's question, a tool it wants allowed, or the choice
// on a coding agent's screen, in one shape.
type LeadAsk struct {
	ID        string            `json:"id"`
	Source    string            `json:"source"` // question | approval | screen
	Title     string            `json:"title"`
	Detail    string            `json:"detail"`
	Code      string            `json:"code"`
	Danger    bool              `json:"danger"`
	Questions []LeadAskQuestion `json:"questions"`
}

// LeadAskQuestion is one question of an ask.
type LeadAskQuestion struct {
	Header   string          `json:"header"`
	Question string          `json:"question"`
	Multi    bool            `json:"multi"`
	Custom   bool            `json:"custom"` // takes words of the user's own
	Secret   bool            `json:"secret"`
	Options  []LeadAskOption `json:"options"`
}

// LeadAskOption is one choice.
type LeadAskOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
	Kind        string `json:"kind"` // allow_once | allow_always | deny | text | ""
	Checked     bool   `json:"checked"`
}

// LeadAnswer answers one question: Selected are its options from 1.
type LeadAnswer struct {
	Selected []int  `json:"selected"`
	Text     string `json:"text,omitempty"`
}

// LeadPR is the pull request of a thread's branch.
type LeadPR struct {
	Number    int    `json:"number"`
	URL       string `json:"url"`
	Title     string `json:"title"`
	State     string `json:"state"` // OPEN | MERGED | CLOSED
	Draft     bool   `json:"draft"`
	Branch    string `json:"branch"`
	Base      string `json:"base"`
	Checks    string `json:"checks"` // pending | success | failure | ""
	Mergeable string `json:"mergeable"`
}

// LeadDetail is GET /api/lead/detail: a thread for the panel. Says is what
// it last said, whole where LeadChild.LastReply is its start.
type LeadDetail struct {
	Child LeadChild `json:"child"`
	Says  *string   `json:"says"`
	PR    *LeadPR   `json:"pr"`
}

// LeadInfo is a lead conversation.
type LeadInfo struct {
	Ref       string   `json:"ref"`
	Title     string   `json:"title"`
	Goal      string   `json:"goal"`
	Active    bool     `json:"active"`
	CreatedAt int64    `json:"createdAt"`
	Open      LeadOpen `json:"open"`
}

// LeadLinkRef is the other end of a handoff.
type LeadLinkRef struct {
	Ref      string        `json:"ref"`
	Agent    string        `json:"agent"`
	Kind     string        `json:"kind"`
	Computer *LeadComputer `json:"computer"`
	Title    string        `json:"title"`
	At       int64         `json:"at"`
	Open     LeadOpen      `json:"open"`
}

// LeadLinks is everything a chat view shows about a ref. Unchanged: the
// etag sent still holds and nothing else is set.
type LeadLinks struct {
	Unchanged   bool          `json:"unchanged"`
	Etag        string        `json:"etag"`
	Ref         string        `json:"ref"`
	Lead        *LeadInfo     `json:"lead"`
	Children    []LeadChild   `json:"children"`
	LedBy       *LeadInfo     `json:"ledBy"`
	HandoffFrom *LeadLinkRef  `json:"handoffFrom"`
	HandoffTo   []LeadLinkRef `json:"handoffTo"`
}

// LeadCounts are a lead's thread counts in GET /api/lead/all.
type LeadCounts struct {
	Total    int `json:"total"`
	Working  int `json:"working"`
	NeedsYou int `json:"needs_you"`
	Done     int `json:"done"`
}

// LeadSummaryChild is a lightweight summary of one thread under a lead in
// GET /api/lead/all, used by sidebars to build two-level Legion trees.
type LeadSummaryChild struct {
	Ref   string   `json:"ref"`
	N     int      `json:"n"`
	Agent string   `json:"agent"`
	Kind  string   `json:"kind"`
	Title string   `json:"title"`
	State string   `json:"state"`
	Open  LeadOpen `json:"open"`
	Phase string   `json:"phase,omitempty"` // as LeadChild has it
}

// LeadSummary is one lead in GET /api/lead/all.
type LeadSummary struct {
	Ref    string     `json:"ref"`
	Title  string     `json:"title"`
	Goal   string     `json:"goal"`
	Active bool       `json:"active"`
	Open   LeadOpen   `json:"open"`
	Counts LeadCounts `json:"counts"`
	// Children are its threads' refs (not archived), oldest first; an
	// older server leaves them out.
	Children   []string           `json:"children"`
	ChildItems []LeadSummaryChild `json:"childItems,omitempty"`
}

// LeadTargetAgent is an agent the Hand off dialog offers.
type LeadTargetAgent struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Installed bool   `json:"installed"`
}

// LeadTargetComputer is a computer the Hand off dialog offers.
type LeadTargetComputer struct {
	ID     string            `json:"id"`
	Label  string            `json:"label"`
	State  string            `json:"state"`
	Agents []LeadTargetAgent `json:"agents,omitempty"`
}

// LeadTargets is GET /api/lead/targets: the Hand off dialog's choices,
// prefilled from the source.
type LeadTargets struct {
	Agents       []LeadTargetAgent    `json:"agents"`
	Computers    []LeadTargetComputer `json:"computers"`
	Computer     *string              `json:"computer"`
	Cwd          *string              `json:"cwd"`
	ProjectID    *string              `json:"projectId"`
	DefaultAgent string               `json:"defaultAgent"`
}

// LeadTo is where a handoff (or a spawn) goes.
type LeadTo struct {
	Agent     string `json:"agent"`
	Computer  string `json:"computer,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	ProjectID string `json:"projectId,omitempty"`
	Model     string `json:"model,omitempty"`
}

// LeadHandoffResult is POST /api/lead/handoff's answer.
type LeadHandoffResult struct {
	Target LeadLinkRef `json:"target"`
	Child  *LeadChild  `json:"child"`
}

// LeadSpawn is POST /api/lead/spawn's body.
type LeadSpawn struct {
	Lead      string `json:"lead"`
	Agent     string `json:"agent,omitempty"`
	Title     string `json:"title"`
	Brief     string `json:"brief"`
	Computer  string `json:"computer,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	ProjectID string `json:"projectId,omitempty"`
	Model     string `json:"model,omitempty"`
}

// LeadSendResult is POST /api/lead/send's answer.
type LeadSendResult struct {
	OK      bool `json:"ok"`
	Steered bool `json:"steered"`
}

// LeadWaitResult is POST /api/lead/wait's answer.
type LeadWaitResult struct {
	Children []LeadChild `json:"children"`
	TimedOut bool        `json:"timedOut"`
}

// LeadReadResult is GET /api/lead/read's answer.
type LeadReadResult struct {
	Ref   string `json:"ref"`
	Title string `json:"title"`
	State string `json:"state"`
	Text  string `json:"text"`
}

// LeadLinks is GET /api/lead/links; with the last etag an unchanged
// answer comes back as {Unchanged: true}.
func (c *Client) LeadLinks(ctx context.Context, ref, etag string) (*LeadLinks, error) {
	q := url.Values{"ref": {ref}}
	if etag != "" {
		q.Set("etag", etag)
	}
	var out LeadLinks
	if err := c.do(ctx, http.MethodGet, "/api/lead/links?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LeadAll lists every lead with its thread counts, and the id of every Alma
// chat a lead has started, put away ones too (nil from an older Alma).
func (c *Client) LeadAll(ctx context.Context) ([]LeadSummary, []string, error) {
	var out struct {
		Leads        []LeadSummary `json:"leads"`
		ChildThreads []string      `json:"childThreads"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/lead/all", nil, &out); err != nil {
		return nil, nil, err
	}
	return out.Leads, out.ChildThreads, nil
}

func (c *Client) leadInfo(ctx context.Context, path string, body any) (*LeadInfo, error) {
	var out LeadInfo
	if err := c.do(ctx, http.MethodPost, path, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LeadStart makes ref a lead (lead mode on for an Alma chat); goal and
// title are left out when empty.
func (c *Client) LeadStart(ctx context.Context, ref, goal, title string) (*LeadInfo, error) {
	body := map[string]any{"ref": ref}
	if goal != "" {
		body["goal"] = goal
	}
	if title != "" {
		body["title"] = title
	}
	return c.leadInfo(ctx, "/api/lead/start", body)
}

// LeadStop turns lead mode off; the threads stay listed.
func (c *Client) LeadStop(ctx context.Context, ref string) (*LeadInfo, error) {
	return c.leadInfo(ctx, "/api/lead/stop", map[string]any{"ref": ref})
}

// LeadGoal sets a lead's goal.
func (c *Client) LeadGoal(ctx context.Context, ref, goal string) (*LeadInfo, error) {
	return c.leadInfo(ctx, "/api/lead/goal", map[string]any{"ref": ref, "goal": goal})
}

// LeadSpawn starts a thread for a lead.
func (c *Client) LeadSpawn(ctx context.Context, s LeadSpawn) (*LeadChild, error) {
	var out LeadChild
	if err := c.do(ctx, http.MethodPost, "/api/lead/spawn", s, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LeadSend sends a thread a follow-up; a herdr chat mid-turn answers 409.
func (c *Client) LeadSend(ctx context.Context, child, text, lead string) (*LeadSendResult, error) {
	body := map[string]any{"child": child, "text": text}
	if lead != "" {
		body["lead"] = lead
	}
	var out LeadSendResult
	if err := c.do(ctx, http.MethodPost, "/api/lead/send", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LeadWait waits for all (or, with any, one) of children to stop, up to
// timeout (0 = the server's default; at most 280 s).
func (c *Client) LeadWait(ctx context.Context, children []string, anyOne bool, timeout time.Duration, lead string) (*LeadWaitResult, error) {
	body := map[string]any{"children": children}
	if anyOne {
		body["any"] = true
	}
	if timeout > 0 {
		body["timeoutMs"] = timeout.Milliseconds()
	}
	if lead != "" {
		body["lead"] = lead
	}
	// The wait outlives the client's own 60 s timeout.
	cc := *c
	if c.HTTP != nil {
		h := *c.HTTP
		h.Timeout = 0
		cc.HTTP = &h
	}
	var out LeadWaitResult
	if err := cc.do(ctx, http.MethodPost, "/api/lead/wait", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LeadRead reads a thread's latest messages as plain text (limit 0 = the
// server's 20).
func (c *Client) LeadRead(ctx context.Context, child string, limit int) (*LeadReadResult, error) {
	q := url.Values{"child": {child}}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out LeadReadResult
	if err := c.do(ctx, http.MethodGet, "/api/lead/read?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LeadAttach adds an existing thread to a lead.
func (c *Client) LeadAttach(ctx context.Context, lead, child string) (*LeadChild, error) {
	var out LeadChild
	if err := c.do(ctx, http.MethodPost, "/api/lead/attach", map[string]any{"lead": lead, "child": child}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LeadArchive hides (or, archived false, shows again) a lead's thread.
func (c *Client) LeadArchive(ctx context.Context, lead, child string, archived bool) (*LeadChild, error) {
	var out LeadChild
	if err := c.do(ctx, http.MethodPost, "/api/lead/archive", map[string]any{"lead": lead, "child": child, "archived": archived}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LeadDelete deletes a lead's thread with its chat.
func (c *Client) LeadDelete(ctx context.Context, lead, child string) error {
	return c.do(ctx, http.MethodPost, "/api/lead/delete", map[string]any{"lead": lead, "child": child}, nil)
}

// leadHandoffTimeout bounds POST /api/lead/handoff, which can run a tool-model
// summary (up to 45 s) followed by starting a local or remote coding agent
// (up to 55 s+) and therefore outlives the client's 60 s default timeout.
var leadHandoffTimeout = 3 * time.Minute

// LeadHandoff hands the conversation from off to another agent, with an
// optional note.
func (c *Client) LeadHandoff(ctx context.Context, from string, to LeadTo, note string) (*LeadHandoffResult, error) {
	body := map[string]any{"from": from, "to": to}
	if note != "" {
		body["note"] = note
	}
	ctx, cancel := context.WithTimeout(ctx, leadHandoffTimeout)
	defer cancel()
	cc := *c
	if c.HTTP != nil {
		h := *c.HTTP
		h.Timeout = 0
		cc.HTTP = &h
	}
	var out LeadHandoffResult
	if err := cc.do(ctx, http.MethodPost, "/api/lead/handoff", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LeadTargets is what the Hand off dialog offers for ref ("" = none).
func (c *Client) LeadTargets(ctx context.Context, ref string) (*LeadTargets, error) {
	return c.LeadTargetsFor(ctx, ref, "")
}

// LeadTargetsFor is LeadTargets, optionally probing installed agents on a
// specific paired computer ("" = default probing).
func (c *Client) LeadTargetsFor(ctx context.Context, ref, computer string) (*LeadTargets, error) {
	q := url.Values{}
	if ref != "" {
		q.Set("ref", ref)
	}
	if computer != "" {
		q.Set("computer", computer)
	}
	p := "/api/lead/targets"
	if enc := q.Encode(); enc != "" {
		p += "?" + enc
	}
	var out LeadTargets
	if err := c.do(ctx, http.MethodGet, p, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LeadDetail is one thread of a lead, for the panel.
func (c *Client) LeadDetail(ctx context.Context, lead, child string) (*LeadDetail, error) {
	var out LeadDetail
	if err := c.do(ctx, http.MethodGet, "/api/lead/detail?"+url.Values{"lead": {lead}, "child": {child}}.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LeadAnswer sends the user's answers to a thread's ask, one a question;
// the thread's row as it is after. A 409: it asks something else by now.
func (c *Client) LeadAnswer(ctx context.Context, lead, child, ask string, answers []LeadAnswer) (*LeadChild, error) {
	for i := range answers {
		if answers[i].Selected == nil {
			answers[i].Selected = []int{}
		}
	}
	var out LeadChild
	if err := c.do(ctx, http.MethodPost, "/api/lead/answer", map[string]any{"lead": lead, "child": child, "ask": ask, "answers": answers}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
