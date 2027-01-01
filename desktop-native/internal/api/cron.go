package api

import (
	"context"
	"fmt"
	"net/url"
)

// CronJob is a scheduled task (electron/services/cronService.ts
// CronJobRecord), as Settings → Scheduled Tasks lists it.
type CronJob struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	ScheduleType  string         `json:"scheduleType"` // at | every | cron
	Schedule      any            `json:"schedule"`     // a string, or {every} from older jobs
	ExecutionMode string         `json:"executionMode"`
	Payload       CronJobPayload `json:"payload"`
	Enabled       bool           `json:"enabled"`
	CreatedAt     string         `json:"createdAt"`
	LastRunAt     *string        `json:"lastRunAt"`
	LastRunResult *string        `json:"lastRunResult"`
	RunCount      int            `json:"runCount"`
	NextRunAt     *string        `json:"nextRunAt"` // when the server knows it
}

type CronJobPayload struct {
	// BotID is the bot a routine wakes (a bot's own routine); empty is
	// the default Alma agent.
	BotID          string `json:"botId,omitempty"`
	SystemEvent    string `json:"systemEvent,omitempty"`
	AgentTurn      string `json:"agentTurn,omitempty"`
	ThreadID       string `json:"threadId,omitempty"`
	SourceThreadID string `json:"sourceThreadId,omitempty"`
	Timezone       string `json:"timezone,omitempty"`
	// Model is the task's own model (providerId:modelId); empty runs it on
	// its chat's model, else the default one.
	Model string `json:"model,omitempty"`
	// ReasoningEffort is the task's thinking depth (off|low|medium|high|xhigh|max|ultra|persistent);
	// empty runs with the chat's thinking depth (main mode) or the default.
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	// MCPServerIDs are the MCP servers the task's runs may use; none
	// gives a run no MCP tool (Discord: dcca233).
	MCPServerIDs []string `json:"mcpServerIds,omitempty"`
	// DeliverTo is an external chat the result is sent to, on
	// DeliveryPlatform (telegram when empty, discord or weixin).
	DeliverTo        string `json:"deliverTo,omitempty"`
	DeliveryPlatform string `json:"deliveryPlatform,omitempty"`
}

// CronUpdate is PUT /api/cron/jobs/:id; the server merges a payload
// patch into the job's payload.
func (c *Client) CronUpdate(ctx context.Context, id string, patch map[string]any) error {
	return c.do(ctx, "PUT", "/api/cron/jobs/"+url.PathEscape(id), patch, nil)
}

// CronCreate is POST /api/cron/jobs: a task made by hand in Settings
// rather than by asking the agent (Discord: SongRenShuo).
func (c *Client) CronCreate(ctx context.Context, body map[string]any) (CronJob, error) {
	var r CronJob
	err := c.do(ctx, "POST", "/api/cron/jobs", body, &r)
	return r, err
}

// CronJobs is GET /api/cron/jobs.
func (c *Client) CronJobs(ctx context.Context) ([]CronJob, error) {
	var r []CronJob
	err := c.do(ctx, "GET", "/api/cron/jobs", nil, &r)
	return r, err
}

// CronToggle is POST /api/cron/jobs/:id/toggle.
func (c *Client) CronToggle(ctx context.Context, id string, enabled bool) error {
	return c.do(ctx, "POST", "/api/cron/jobs/"+url.PathEscape(id)+"/toggle", map[string]any{"enabled": enabled}, nil)
}

// CronRun is POST /api/cron/jobs/:id/run: the job now, as well as on time.
func (c *Client) CronRun(ctx context.Context, id string) error {
	return c.do(ctx, "POST", "/api/cron/jobs/"+url.PathEscape(id)+"/run", nil, nil)
}

// CronDelete is DELETE /api/cron/jobs/:id.
func (c *Client) CronDelete(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", "/api/cron/jobs/"+url.PathEscape(id), nil, nil)
}

// ScheduleText is the schedule as a string: an interval ("5m"), a cron
// expression, or an ISO time.
func (j CronJob) ScheduleText() string {
	switch v := j.Schedule.(type) {
	case string:
		return v
	case map[string]any:
		for _, k := range []string{"every", "cron", "at"} {
			if s, ok := v[k].(string); ok {
				return s
			}
		}
	case nil:
		return ""
	}
	return fmt.Sprint(j.Schedule)
}

// CronRunRecord is one run of a job (CronJobRunRecord).
type CronRunRecord struct {
	ID          string  `json:"id"`
	JobID       string  `json:"jobId"`
	StartedAt   string  `json:"startedAt"`
	CompletedAt *string `json:"completedAt"`
	Result      *string `json:"result"`
	Error       *string `json:"error"`
	ThreadID    string  `json:"threadId,omitempty"` // the conversation the run was written in
}

// CronHistory is GET /api/cron/jobs/:id/runs, newest first.
func (c *Client) CronHistory(ctx context.Context, id string, limit int) ([]CronRunRecord, error) {
	var r []CronRunRecord
	err := c.do(ctx, "GET", fmt.Sprintf("/api/cron/jobs/%s/runs?limit=%d", url.PathEscape(id), limit), nil, &r)
	return r, err
}

// CronPosted is where a run's reply was sent: the conversation, and the
// message it became there. Already says it had been sent before.
type CronPosted struct {
	ThreadID  string `json:"threadId"`
	MessageID string `json:"messageId"`
	Already   bool   `json:"already"`
}

// CronPostBack sends a reply written in a routine's run to the conversation
// the routine belongs to.
func (c *Client) CronPostBack(ctx context.Context, messageID string) (*CronPosted, error) {
	var r CronPosted
	if err := c.do(ctx, "POST", "/api/cron/post-back", map[string]any{"messageId": messageID}, &r); err != nil {
		return nil, err
	}
	return &r, nil
}
