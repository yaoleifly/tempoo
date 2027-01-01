package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// Tool approvals and AskUserQuestion requests a remote client answers
// (electron/handoffApprovalEndpoint.ts, handoffQuestionEndpoint.ts; the
// renderer's src/connected/approvalBridge.ts). The routes exist when the
// server runs headless (alma-server always does).

// ApprovalRequest is a pending tool approval (ToolApprovalRequest).
type ApprovalRequest struct {
	RequestID    string         `json:"requestId"`
	Source       string         `json:"source"`
	Title        string         `json:"title"`
	Message      string         `json:"message"`
	ConfirmLabel string         `json:"confirmLabel,omitempty"`
	CancelLabel  string         `json:"cancelLabel,omitempty"`
	Type         string         `json:"type,omitempty"` // info | warning | danger
	ThreadID     string         `json:"threadId,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
}

// ToolCallID returns metadata.toolCallId.
func (r ApprovalRequest) ToolCallID() string {
	s, _ := r.Metadata["toolCallId"].(string)
	return s
}

// ApprovalResponse is what the user picked: allow_once, allow_always, deny
// or deny_with_reason (with Reason).
type ApprovalResponse struct {
	Action string `json:"action"`
	Reason string `json:"reason,omitempty"`
}

// ApprovalDecision is a resolved approval.
type ApprovalDecision struct {
	RequestID  string `json:"requestId"`
	Approved   bool   `json:"approved"`
	Reason     string `json:"reason"`
	Action     string `json:"action"`
	DenyReason string `json:"denyReason,omitempty"`
}

// QuestionOption is one AskUserQuestion choice.
type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Preview     string `json:"preview,omitempty"`
}

// Question is one AskUserQuestion question.
type Question struct {
	Header            string           `json:"header,omitempty"`
	Question          string           `json:"question"`
	MultiSelect       bool             `json:"multiSelect,omitempty"`
	AllowCustomAnswer *bool            `json:"allowCustomAnswer,omitempty"`
	IsSecret          bool             `json:"isSecret,omitempty"`
	Options           []QuestionOption `json:"options"`
}

// CustomAllowed is allowCustomAnswer ?? true.
func (q Question) CustomAllowed() bool { return q.AllowCustomAnswer == nil || *q.AllowCustomAnswer }

// QuestionRequest is a pending AskUserQuestion.
type QuestionRequest struct {
	RequestID string         `json:"requestId"`
	Source    string         `json:"source,omitempty"`
	Questions []Question     `json:"questions"`
	ThreadID  string         `json:"threadId,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

// ToolCallID returns metadata.toolCallId.
func (r QuestionRequest) ToolCallID() string {
	s, _ := r.Metadata["toolCallId"].(string)
	return s
}

// QuestionAnswer is one question's answer.
type QuestionAnswer struct {
	Selected []string `json:"selected"`
	Custom   string   `json:"custom,omitempty"`
}

// QuestionResponse answers (accept) or dismisses (decline, cancel).
type QuestionResponse struct {
	Action  string           `json:"action"`
	Answers []QuestionAnswer `json:"answers,omitempty"`
}

// HandoffApprovals lists pending tool approvals.
func (c *Client) HandoffApprovals(ctx context.Context) ([]ApprovalRequest, error) {
	var out []ApprovalRequest
	err := c.do(ctx, "GET", "/api/handoff/tool-approvals", nil, &out)
	return out, err
}

// ToolGrants are the chats whose "Allow in This Chat" still stands, and each
// chat's permission mode where it has its own; every other chat is on
// DefaultMode ("" on a server without one: they ask). Modes is nil on a
// server that knows none. Asks is whether the tools of the chat
// asked about can show a card at all ("Auto-approve all tool requests", a
// trusted project, a routine's or a channel's chat: never).
type ToolGrants struct {
	ThreadIDs   []string          `json:"threadIds"`
	Modes       map[string]string `json:"modes"`
	DefaultMode string            `json:"defaultMode"`
	Asks        bool              `json:"asks"`
}

// ToolGrants reads them; threadID is the chat Asks is about, "" a new one.
func (c *Client) ToolGrants(ctx context.Context, threadID string) (ToolGrants, error) {
	var out ToolGrants
	path := "/api/handoff/tool-approvals/grants"
	if threadID != "" {
		path += "?threadId=" + url.QueryEscape(threadID)
	}
	err := c.do(ctx, "GET", path, nil, &out)
	return out, err
}

// SetToolMode sets a chat's permission mode: "ask", "auto" or "bypass".
func (c *Client) SetToolMode(ctx context.Context, threadID, mode string) error {
	return c.do(ctx, "PUT", "/api/handoff/tool-approvals/grants", map[string]any{"threadId": threadID, "mode": mode}, nil)
}

// RevokeToolGrants has a chat ask before its tools again.
func (c *Client) RevokeToolGrants(ctx context.Context, threadID string) error {
	return c.do(ctx, "DELETE", "/api/handoff/tool-approvals/grants?threadId="+url.QueryEscape(threadID), nil, nil)
}

// RespondApproval answers one approval.
func (c *Client) RespondApproval(ctx context.Context, requestID string, r ApprovalResponse) error {
	return c.do(ctx, "POST", "/api/handoff/tool-approvals", map[string]any{"requestId": requestID, "response": r}, nil)
}

// HandoffQuestions lists pending AskUserQuestion requests.
func (c *Client) HandoffQuestions(ctx context.Context) ([]QuestionRequest, error) {
	var out []QuestionRequest
	err := c.do(ctx, "GET", "/api/handoff/user-questions", nil, &out)
	return out, err
}

// RespondQuestion answers one question request.
func (c *Client) RespondQuestion(ctx context.Context, requestID string, r QuestionResponse) error {
	return c.do(ctx, "POST", "/api/handoff/user-questions", map[string]any{"requestId": requestID, "response": r}, nil)
}

// HandoffFrame is one /ws/handoff/* frame: {type:'show', request} or
// {type:'resolved', decision}; on the approvals' socket also {type:'mode',
// threadId, mode}, a chat's permission mode set.
type HandoffFrame struct {
	Type     string          `json:"type"`
	Request  json.RawMessage `json:"request,omitempty"`
	Decision json.RawMessage `json:"decision,omitempty"`
	ThreadID string          `json:"threadId,omitempty"`
	Mode     string          `json:"mode,omitempty"`
}

// HandoffApprovalsWS and HandoffQuestionsWS are the socket paths.
const (
	HandoffApprovalsWS = "/ws/handoff/tool-approvals"
	HandoffQuestionsWS = "/ws/handoff/user-questions"
)

// WatchHandoff keeps a /ws/handoff/* socket open with backoff (1s → 8s)
// until ctx ends. onConnect fires after every (re)connect so the caller can
// refetch the pending list; onFrame runs on the socket goroutine.
func (c *Client) WatchHandoff(ctx context.Context, path string, onConnect func(), onFrame func(HandoffFrame)) {
	url := "ws" + strings.TrimPrefix(c.Base, "http") + path
	backoff := time.Second
	for ctx.Err() == nil {
		dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		conn, _, err := websocket.Dial(dctx, url, nil)
		cancel()
		if err == nil {
			backoff = time.Second
			conn.SetReadLimit(4 << 20)
			if onConnect != nil {
				onConnect()
			}
			for {
				_, data, rerr := conn.Read(ctx)
				if rerr != nil {
					break
				}
				var f HandoffFrame
				if json.Unmarshal(data, &f) == nil && f.Type != "" && onFrame != nil {
					onFrame(f)
				}
			}
			conn.CloseNow()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 8*time.Second {
			backoff *= 2
		}
	}
}

// ---- message actions (chatApiClient, referencesApiClient, ttsSpeechApiClient) ----

// MsgAddScratchReference is addScratchReference: an image the user keeps
// as a reference for 30 minutes.
func (c *Client) MsgAddScratchReference(ctx context.Context, kind, label string, payload map[string]any, threadID string) error {
	body := map[string]any{"kind": kind, "label": label, "payload": payload}
	if threadID != "" {
		body["threadId"] = threadID
	}
	return c.do(ctx, "POST", "/api/refs/scratch", body, nil)
}

// MsgTrace is one turn's execution snapshot (AgentOpTraceResult).
type MsgTrace struct {
	Op struct {
		Model               string  `json:"model"`
		Status              string  `json:"status"`
		TurnEndReason       string  `json:"turnEndReason"`
		TurnEndReasonSource string  `json:"turnEndReasonSource"`
		StepCount           int     `json:"stepCount"`
		TotalTokens         int     `json:"totalTokens"`
		ContextTokens       int     `json:"contextTokens"`
		DurationMs          float64 `json:"durationMs"`
		ErrorMessage        string  `json:"errorMessage"`
	} `json:"op"`
	Steps []MsgTraceStep `json:"steps"`
}

// MsgTraceStep is one step of a turn.
type MsgTraceStep struct {
	ID              string   `json:"id"`
	Seq             int      `json:"seq"`
	StepType        string   `json:"stepType"`
	RawFinishReason string   `json:"rawFinishReason"`
	InputTokens     int      `json:"inputTokens"`
	OutputTokens    int      `json:"outputTokens"`
	DurationMs      float64  `json:"durationMs"`
	ToolNames       []string `json:"toolNames"`
	TextPreview     string   `json:"textPreview"`
}

// MsgGetTrace fetches the trace of an assistant message: nil when there
// is none.
func (c *Client) MsgGetTrace(ctx context.Context, messageID string) (*MsgTrace, error) {
	var out *MsgTrace
	if err := c.do(ctx, "GET", "/api/messages/"+url.PathEscape(messageID)+"/trace", nil, &out); err != nil {
		var e *Error
		if errors.As(err, &e) && e.Status == 404 {
			return nil, nil
		}
		return nil, err
	}
	return out, nil
}

// MsgRollback restores a message's snapshot: "files-only" or
// "files-and-messages" (the later messages go too, broadcast over the
// socket). A rollback reads every file of the workspace, so a big project
// takes longer than the client's usual minute: it waits up to ten.
func (c *Client) MsgRollback(ctx context.Context, messageID, mode string) error {
	var out struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	cc := c
	if c != nil {
		slow := *c
		h := http.Client{Timeout: 10 * time.Minute}
		if c.HTTP != nil {
			h.Transport = c.HTTP.Transport
		}
		slow.HTTP = &h
		cc = &slow
	}
	if err := cc.do(ctx, "POST", "/api/messages/"+url.PathEscape(messageID)+"/rollback", map[string]any{"mode": mode}, &out); err != nil {
		return err
	}
	if !out.Success {
		if out.Error == "" {
			out.Error = "rollback failed"
		}
		return errors.New(out.Error)
	}
	return nil
}
