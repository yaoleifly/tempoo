package herdr

// The HTTP side of one herdr host as the chat pane uses it: the parts of
// origin src/lib/herdr/backend.ts and agentsStore.ts (rpc, prompt, keys,
// screen, upload, restart) a conversation needs, plus the chat-only routes
// (commands, subagent). H1's store.go owns the host's own backend; this is a
// thin view over it (ChatBackendOf) with the chat's request shape.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// ChatBackend reaches one host: Base is http://127.0.0.1:port for this
// computer, or that plus /api/herdr-remote/<token>/<host> for another.
type ChatBackend struct {
	HostID string
	Base   string
	HTTP   *http.Client
}

// ChatBackendOf is the chat's view of the host store's backend: the same
// host, base and HTTP client, so each host has one backend.
func ChatBackendOf(b *Backend) *ChatBackend {
	if b == nil {
		return nil
	}
	hc := b.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	return &ChatBackend{HostID: b.HostID, Base: b.Base, HTTP: hc}
}

// NewChatBackend returns a backend for base.
func NewChatBackend(hostID, base string) *ChatBackend {
	return &ChatBackend{HostID: hostID, Base: strings.TrimRight(base, "/"), HTTP: &http.Client{Timeout: 60 * time.Second}}
}

// URL is the full URL of path.
func (b *ChatBackend) URL(path string) string { return b.Base + path }

// WSURL is the websocket URL of path.
func (b *ChatBackend) WSURL(path string) string {
	if strings.HasPrefix(b.Base, "http") {
		return "ws" + strings.TrimPrefix(b.Base, "http") + path
	}
	return b.Base + path
}

// ChatResponse is HerdrResponse: the status and the parsed JSON (nil when
// the body wasn't JSON).
type ChatResponse struct {
	Status int
	OK     bool
	JSON   any
}

// Request sends one request. body is JSON-encoded unless it is []byte or an
// io.Reader, which go as they are with contentType.
func (b *ChatBackend) Request(ctx context.Context, method, path string, body any, contentType string) (ChatResponse, error) {
	var rd io.Reader
	switch x := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(x)
	case io.Reader:
		rd = x
	default:
		buf, err := json.Marshal(body)
		if err != nil {
			return ChatResponse{}, err
		}
		rd = bytes.NewReader(buf)
		contentType = "application/json"
	}
	req, err := http.NewRequestWithContext(ctx, method, b.URL(path), rd)
	if err != nil {
		return ChatResponse{}, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := b.HTTP.Do(req)
	if err != nil {
		return ChatResponse{}, err
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	out := ChatResponse{Status: res.StatusCode, OK: res.StatusCode >= 200 && res.StatusCode < 300}
	if len(data) > 0 {
		if j, err := ChatDecodeJSON(data); err == nil {
			out.JSON = j
		}
	}
	return out, nil
}

// Get is a GET.
func (b *ChatBackend) Get(ctx context.Context, path string) (ChatResponse, error) {
	return b.Request(ctx, "GET", path, nil, "")
}

// Post is a JSON POST.
func (b *ChatBackend) Post(ctx context.Context, path string, body any) (ChatResponse, error) {
	if body == nil {
		body = map[string]any{}
	}
	return b.Request(ctx, "POST", path, body, "")
}

// ChatAgentError is the TS ChatAgentError: a message for the user, and the
// server's code for it when it gave one.
type ChatAgentError struct{ Msg, Code string }

func (e *ChatAgentError) Error() string {
	if e.Code == "open_elsewhere" { // the server's words are English (X: @elespitter)
		return i18n.T("herdr.composer.openElsewhere", "This conversation is open in another app, such as ChatGPT on that computer, so Codex can't write to it here. Close it there, then send again.")
	}
	return e.Msg
}

func chatJmap(v any) map[string]any { m, _ := v.(map[string]any); return m }

// RPC is AgentsStore.rpc.
func (b *ChatBackend) RPC(ctx context.Context, method string, params map[string]any) (any, error) {
	if params == nil {
		params = map[string]any{}
	}
	r, err := b.Post(ctx, "/api/herdr/rpc", map[string]any{"method": method, "params": params})
	if err != nil {
		return nil, err
	}
	if e, ok := chatJmap(r.JSON)["error"]; ok && e != nil && e != false {
		msg, code := rpcErrText(e, method)
		return nil, &ChatAgentError{Msg: msg, Code: code}
	}
	if !r.OK {
		return nil, &ChatAgentError{Msg: fmt.Sprintf("The computer answered with HTTP %d.", r.Status)}
	}
	return chatJmap(r.JSON)["result"], nil
}

// composerSettle is how long a message from the chat's box waits for an
// agent herdr holds as still starting; composerRetry, between asks.
var (
	composerSettle = 8 * time.Second
	composerRetry  = 500 * time.Millisecond
)

// Prompt is AgentsStore.prompt, with the pi fallback. An agent herdr holds
// as still starting (its output has not settled: Codex redraws its spinner
// from the first moment) is asked again for a while, then the text is
// pasted, as a new tab's first prompt is (promptStarted). The box gave up
// at once, so a new Codex chat on Windows took no message from it until
// one was typed in its terminal (yetone/alma-releases#952).
func (b *ChatBackend) Prompt(ctx context.Context, paneID, text string) error {
	deadline := time.Now().Add(composerSettle)
	for {
		_, err := b.RPC(ctx, "agent.prompt", map[string]any{"target": paneID, "text": text})
		var ae *ChatAgentError
		if err == nil || !errors.As(err, &ae) {
			return err
		}
		starting := AgentNotReady(err)
		if starting && time.Now().Before(deadline) {
			if !resendSleep(ctx, composerRetry) {
				return ctx.Err()
			}
			continue
		}
		if !starting && !PromptNotReady(ae) {
			return err
		}
		if _, err := b.RPC(ctx, "pane.send_text", map[string]any{"pane_id": paneID, "text": "\x1b[200~" + text + "\x1b[201~"}); err != nil {
			return err
		}
		if !resendSleep(ctx, 150*time.Millisecond) {
			return ctx.Err()
		}
		_, err = b.RPC(ctx, "pane.send_keys", map[string]any{"pane_id": paneID, "keys": []string{"enter"}})
		return err
	}
}

// SendKeys is AgentsStore.sendKeys.
func (b *ChatBackend) SendKeys(ctx context.Context, paneID string, keys ...string) error {
	_, err := b.RPC(ctx, "pane.send_keys", map[string]any{"pane_id": paneID, "keys": keys})
	return err
}

// SendText is AgentsStore.sendText.
func (b *ChatBackend) SendText(ctx context.Context, paneID, text string) error {
	_, err := b.RPC(ctx, "pane.send_text", map[string]any{"pane_id": paneID, "text": text})
	return err
}

// Screen is AgentsStore.screen: the visible text, with colors when ansi.
func (b *ChatBackend) Screen(ctx context.Context, paneID string, ansi bool) (string, error) {
	f := "text"
	if ansi {
		f = "ansi"
	}
	res, err := b.RPC(ctx, "pane.read", map[string]any{"pane_id": paneID, "source": "visible", "format": f})
	if err != nil {
		return "", err
	}
	s, _ := chatJmap(chatJmap(res)["read"])["text"].(string)
	return s, nil
}

// Upload is AgentsStore.upload: puts an image, or any named file, on the
// host and returns its path there. A named file goes as octet-stream (a
// .json sent as application/json would be parsed by the host's JSON parser).
func (b *ChatBackend) Upload(ctx context.Context, data []byte, mimeType, name string) (string, error) {
	return b.UploadTo(ctx, data, mimeType, name, "")
}

// UploadTo is Upload targeted at an hc machine when machine is non-empty,
// so files attached to a chat on another machine land on that machine's disk.
func (b *ChatBackend) UploadTo(ctx context.Context, data []byte, mimeType, name, machine string) (string, error) {
	var params []string
	ct := mimeType
	if ct == "" {
		ct = "application/octet-stream"
	}
	if name != "" {
		params = append(params, "name="+chatEncodeURI(name))
		ct = "application/octet-stream"
	}
	if machine != "" {
		params = append(params, "machine="+chatEncodeURI(machine))
	}
	q := ""
	if len(params) > 0 {
		q = "?" + strings.Join(params, "&")
	}
	r, err := b.Request(ctx, "POST", "/api/herdr/upload"+q, data, ct)
	if err != nil {
		return "", err
	}
	if p, ok := chatJmap(r.JSON)["path"].(string); r.OK && ok {
		return p, nil
	}
	if r.Status == 415 && name != "" {
		return "", &ChatAgentError{Msg: "Update Alma on that computer to send files."}
	}
	if s, ok := chatJmap(r.JSON)["error"].(string); ok {
		return "", &ChatAgentError{Msg: s}
	}
	return "", &ChatAgentError{Msg: fmt.Sprintf("Upload failed (HTTP %d).", r.Status)}
}

// File is the bytes of a file on the agent's computer that its chat may show
// (MediaPath).
func (b *ChatBackend) File(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", b.URL(MediaPath(path)), nil)
	if err != nil {
		return nil, err
	}
	res, err := b.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return io.ReadAll(res.Body)
}

// RestartAgent is the request half of AgentsStore.restartAgent: one
// request that quits the agent, opens its session again and sends
// thenPrompt. It returns the user-facing error, if any; lost is true when
// the request itself was cut off (the host carries on).
func (b *ChatBackend) RestartAgent(ctx context.Context, paneID, thenPrompt, name string) (msg string, lost bool) {
	body := map[string]any{"pane_id": paneID}
	if thenPrompt != "" {
		body["then_prompt"] = thenPrompt
	}
	r, err := b.Post(ctx, "/api/herdr/restart-agent", body)
	if err != nil {
		return "", true
	}
	if r.Status == 404 {
		return "Update Alma on that computer to restart " + name + " from here.", false
	}
	if e := chatJmap(chatJmap(r.JSON)["error"]); e != nil {
		code, _ := e["code"].(string)
		detail, _ := e["message"].(string)
		return ChatRestartErrorMessage(code, detail, name), false
	}
	if !r.OK {
		return fmt.Sprintf("The computer answered with HTTP %d.", r.Status), false
	}
	return "", false
}

// ScheduleResume arms an automatic resume send ("Continue") on the server for
// a usage-limited pane at sendAtMs (Unix ms).
func (b *ChatBackend) ScheduleResume(ctx context.Context, paneID string, sendAtMs int64, text string) error {
	return b.ScheduleSnooze(ctx, paneID, sendAtMs, text, "usage_limit")
}

// ScheduleSnooze arms a server-side snooze or scheduled resume for paneID.
// reason is "usage_limit" (auto-sends text on wake) or "manual" (hides until wake).
func (b *ChatBackend) ScheduleSnooze(ctx context.Context, paneID string, sendAtMs int64, text, reason string) error {
	body := map[string]any{"pane_id": paneID, "send_at": sendAtMs}
	if text != "" {
		body["text"] = text
	}
	if reason != "" {
		body["reason"] = reason
	}
	r, err := b.Post(ctx, "/api/herdr/schedule-resume", body)
	if err != nil {
		return err
	}
	if !r.OK {
		if e := chatJmap(chatJmap(r.JSON)["error"]); e != nil {
			if m, _ := e["message"].(string); m != "" {
				return &ChatAgentError{Msg: m}
			}
		}
		return fmt.Errorf("HTTP %d", r.Status)
	}
	return nil
}

// CancelScheduledResume cancels a pending auto-resume or snooze for paneID.
func (b *ChatBackend) CancelScheduledResume(ctx context.Context, paneID string) error {
	r, err := b.Request(ctx, http.MethodDelete, "/api/herdr/schedule-resume?pane_id="+chatEncodeURI(paneID), nil, "")
	if err != nil {
		return err
	}
	if !r.OK {
		return fmt.Errorf("HTTP %d", r.Status)
	}
	return nil
}

// ResumeNow cancels any pending snooze for paneID and (when sendPrompt is true)
// immediately sends the continue prompt to wake and resume the pane.
func (b *ChatBackend) ResumeNow(ctx context.Context, paneID, text string, sendPrompt bool) error {
	body := map[string]any{"pane_id": paneID, "send": sendPrompt}
	if text != "" {
		body["text"] = text
	}
	r, err := b.Post(ctx, "/api/herdr/resume-now", body)
	if err != nil {
		return err
	}
	if !r.OK {
		if e := chatJmap(chatJmap(r.JSON)["error"]); e != nil {
			if m, _ := e["message"].(string); m != "" {
				code, _ := e["code"].(string)
				return &ChatAgentError{Code: code, Msg: m}
			}
		}
		return fmt.Errorf("HTTP %d", r.Status)
	}
	return nil
}

// Commands is GET /api/herdr/commands: the agent's own slash commands and
// skills (Composer's SWR fetch).
func (b *ChatBackend) Commands(ctx context.Context, paneID, agent string) []SlashCommand {
	return b.CommandsAt(ctx, paneID, "", agent)
}

// CommandsAt is Commands with an optional folder cwd for a lazy new chat
// whose pane does not exist yet (Discord: humorce).
func (b *ChatBackend) CommandsAt(ctx context.Context, paneID, cwd, agent string) []SlashCommand {
	q := "/api/herdr/commands?pane=" + chatEncodeURI(paneID) + "&agent=" + chatEncodeURI(agent)
	if cwd != "" {
		q += "&cwd=" + chatEncodeURI(cwd)
	}
	r, err := b.Get(ctx, q)
	if err != nil || !r.OK {
		return nil
	}
	return ParseSlashCommands(chatJmap(r.JSON)["commands"])
}

// Mentions is GET /api/herdr/commands?kind=mentions: what the agent's
// composer lists after its MentionSigil, codex's skills on "$" (Discord:
// xsw), Claude Code's subagents on "@" (X: @Michael25651150). nil for
// other agents.
func (b *ChatBackend) Mentions(ctx context.Context, paneID, agent string) []SlashCommand {
	return b.MentionsAt(ctx, paneID, "", agent)
}

// MentionsAt is Mentions with an optional folder cwd for a lazy new chat
// whose pane does not exist yet.
func (b *ChatBackend) MentionsAt(ctx context.Context, paneID, cwd, agent string) []SlashCommand {
	q := "/api/herdr/commands?kind=mentions&pane=" + chatEncodeURI(paneID) + "&agent=" + chatEncodeURI(agent)
	if cwd != "" {
		q += "&cwd=" + chatEncodeURI(cwd)
	}
	r, err := b.Get(ctx, q)
	if err != nil || !r.OK {
		return nil
	}
	return ParseSlashCommands(chatJmap(r.JSON)["commands"])
}

// SubagentResult is what GET /api/herdr/subagent says.
type SubagentResult struct {
	// Phase: ready | missing | outdated | failed.
	Phase    string
	Message  string
	Type     string
	Finished bool
	Items    []ChatItem
	// Done: stop asking (finished, or it will never be there).
	Done bool
	// Status: the HTTP status of a failed answer.
	Status int
}

// Subagent is one poll of GET /api/herdr/subagent?pane=&tool=&limit=400
// (SubagentDialog's loop body).
func (b *ChatBackend) Subagent(ctx context.Context, paneID, toolID string) SubagentResult {
	return b.SubagentTail(ctx, paneID, toolID, 400)
}

// SubagentTail is the last limit items of a subagent's transcript: enough
// to tell what it is doing now.
func (b *ChatBackend) SubagentTail(ctx context.Context, paneID, toolID string, limit int) SubagentResult {
	r, err := b.Get(ctx, "/api/herdr/subagent?pane="+chatEncodeURI(paneID)+"&tool="+chatEncodeURI(toolID)+"&limit="+strconv.Itoa(limit))
	if err != nil {
		return SubagentResult{Phase: "failed", Message: err.Error()}
	}
	j := chatJmap(r.JSON)
	if code, _ := chatJmap(j["error"])["code"].(string); code != "" {
		if code == "subagent_not_found" {
			return SubagentResult{Phase: "missing", Done: true}
		}
		return SubagentResult{Phase: "failed", Message: code}
	}
	page := ParseChatPage(j["page"])
	if page == nil {
		if r.Status == 404 {
			return SubagentResult{Phase: "outdated", Done: true}
		}
		// The UI words it (herdr.errors.http) from the status.
		return SubagentResult{Phase: "failed", Status: r.Status}
	}
	a := chatJmap(j["agent"])
	out := SubagentResult{Phase: "ready", Items: page.Items}
	out.Type, _ = a["type"].(string)
	out.Finished = a["finished"] == true
	out.Done = out.Finished
	return out
}

// reHcBlocked is herdr-core's own refusal, "t13 is blocked (permission)",
// from an Alma that passes it on without a code.
var reHcBlocked = lazyre.New(`^\S+ is blocked \([\w-]+\)$`)

// AgentBlocked: the message was refused because the agent waits on the
// person (agent_blocked; herdr-core's "is blocked (permission)"). Its words
// are herdr-core's, never the user's to read (X: @_Orion0o).
func AgentBlocked(err error) bool {
	var ae *ChatAgentError
	if !errors.As(err, &ae) {
		return false
	}
	return ae.Code == "agent_blocked" || ae.Code == "blocked" || reHcBlocked.MatchString(ae.Msg)
}
