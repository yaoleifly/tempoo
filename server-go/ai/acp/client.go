package acp

import (
	"context"
	"errors"
	"io"
	"sync"

	"github.com/yetone/alma/server-go/ai/jsjson"
)

// ProtocolVersion is the SDK's PROTOCOL_VERSION.
const ProtocolVersion = 1

// Agent methods (the SDK's AGENT_METHODS).
const (
	MethodAuthenticate           = "authenticate"
	MethodInitialize             = "initialize"
	MethodSessionCancel          = "session/cancel"
	MethodSessionClose           = "session/close"
	MethodSessionLoad            = "session/load"
	MethodSessionNew             = "session/new"
	MethodSessionPrompt          = "session/prompt"
	MethodSessionSetMode         = "session/set_mode"
	MethodSessionSetModel        = "session/set_model"
	MethodSessionSetConfigOption = "session/set_config_option"
	MethodSessionFork            = "session/fork"
	MethodSessionList            = "session/list"
	MethodSessionResume          = "session/resume"
)

// Client methods (the SDK's CLIENT_METHODS).
const (
	MethodFSReadTextFile           = "fs/read_text_file"
	MethodFSWriteTextFile          = "fs/write_text_file"
	MethodSessionRequestPermission = "session/request_permission"
	MethodSessionUpdate            = "session/update"
	MethodTerminalCreate           = "terminal/create"
	MethodTerminalOutput           = "terminal/output"
	MethodTerminalRelease          = "terminal/release"
	MethodTerminalWaitForExit      = "terminal/wait_for_exit"
	MethodTerminalKill             = "terminal/kill"
)

// Client is what the agent calls back into (the SDK's Client interface).
type Client interface {
	RequestPermission(ctx context.Context, params *jsjson.Object) (any, error)
	SessionUpdate(ctx context.Context, params *jsjson.Object) error
}

// FileSystemClient is the optional fs half of Client.
type FileSystemClient interface {
	WriteTextFile(ctx context.Context, params *jsjson.Object) (any, error)
	ReadTextFile(ctx context.Context, params *jsjson.Object) (any, error)
}

// TerminalClient is the optional terminal half of Client.
type TerminalClient interface {
	CreateTerminal(ctx context.Context, params *jsjson.Object) (any, error)
	TerminalOutput(ctx context.Context, params *jsjson.Object) (any, error)
	ReleaseTerminal(ctx context.Context, params *jsjson.Object) (any, error)
	WaitForTerminalExit(ctx context.Context, params *jsjson.Object) (any, error)
	KillTerminal(ctx context.Context, params *jsjson.Object) (any, error)
}

// ExtClient receives methods and notifications outside the protocol (e.g.
// elicitation/create). Without it they are methodNotFound.
type ExtClient interface {
	ExtMethod(ctx context.Context, method string, params any) (any, error)
	ExtNotification(ctx context.Context, method string, params any) error
}

func objParams(params any) (*jsjson.Object, error) {
	o, ok := params.(*jsjson.Object)
	if !ok || o == nil {
		return nil, InvalidParams(jsjson.Obj("_errors", []any{"Expected object"}), "")
	}
	return o, nil
}

// ClientSideConnection is the client end of an ACP connection to an agent.
type ClientSideConnection struct {
	conn           *Connection
	onConfigOption func(*jsjson.Object)
}

// NewClientSideConnection routes the agent's requests to client and starts
// reading r (the agent's stdout); w is the agent's stdin.
func NewClientSideConnection(client Client, r io.Reader, w io.Writer) *ClientSideConnection {
	onRequest := func(ctx context.Context, method string, params any) (any, error) {
		switch method {
		case MethodFSWriteTextFile, MethodFSReadTextFile:
			p, err := objParams(params)
			if err != nil {
				return nil, err
			}
			fs, ok := client.(FileSystemClient)
			if !ok {
				return nil, nil
			}
			if method == MethodFSWriteTextFile {
				return fs.WriteTextFile(ctx, p)
			}
			return fs.ReadTextFile(ctx, p)
		case MethodSessionRequestPermission:
			p, err := objParams(params)
			if err != nil {
				return nil, err
			}
			return client.RequestPermission(ctx, p)
		case MethodTerminalCreate, MethodTerminalOutput, MethodTerminalRelease, MethodTerminalWaitForExit, MethodTerminalKill:
			p, err := objParams(params)
			if err != nil {
				return nil, err
			}
			var res any
			if t, ok := client.(TerminalClient); ok {
				switch method {
				case MethodTerminalCreate:
					res, err = t.CreateTerminal(ctx, p)
				case MethodTerminalOutput:
					res, err = t.TerminalOutput(ctx, p)
				case MethodTerminalRelease:
					res, err = t.ReleaseTerminal(ctx, p)
				case MethodTerminalWaitForExit:
					res, err = t.WaitForTerminalExit(ctx, p)
				case MethodTerminalKill:
					res, err = t.KillTerminal(ctx, p)
				}
				if err != nil {
					return nil, err
				}
			}
			if res == nil && (method == MethodTerminalRelease || method == MethodTerminalKill) {
				res = jsjson.NewObject()
			}
			return res, nil
		}
		if ext, ok := client.(ExtClient); ok {
			return ext.ExtMethod(ctx, method, params)
		}
		return nil, MethodNotFound(method)
	}
	onNotification := func(ctx context.Context, method string, params any) error {
		if method == MethodSessionUpdate {
			p, err := objParams(params)
			if err != nil {
				return err
			}
			return client.SessionUpdate(ctx, p)
		}
		if ext, ok := client.(ExtClient); ok {
			return ext.ExtNotification(ctx, method, params)
		}
		return MethodNotFound(method)
	}
	return &ClientSideConnection{conn: NewConnection(r, w, onRequest, onNotification)}
}

// Done is closed when the agent's output ends.
func (c *ClientSideConnection) Done() <-chan struct{} { return c.conn.Done() }

// Connection is the underlying JSON-RPC connection.
func (c *ClientSideConnection) Connection() *Connection { return c.conn }

func asObject(v any) *jsjson.Object {
	o, _ := v.(*jsjson.Object)
	return o
}

func (c *ClientSideConnection) request(ctx context.Context, method string, params any, orEmpty bool) (*jsjson.Object, error) {
	res, err := c.conn.SendRequest(ctx, method, params)
	if err != nil {
		return nil, err
	}
	o := asObject(res)
	if o == nil && orEmpty && res == nil {
		o = jsjson.NewObject()
	}
	return o, nil
}

// Initialize sends initialize.
func (c *ClientSideConnection) Initialize(ctx context.Context, params any) (*jsjson.Object, error) {
	return c.request(ctx, MethodInitialize, params, false)
}

// NewSession sends session/new.
func (c *ClientSideConnection) NewSession(ctx context.Context, params any) (*jsjson.Object, error) {
	return c.request(ctx, MethodSessionNew, params, false)
}

// LoadSession sends session/load (a null answer is {}).
func (c *ClientSideConnection) LoadSession(ctx context.Context, params any) (*jsjson.Object, error) {
	return c.request(ctx, MethodSessionLoad, params, true)
}

// ForkSession sends session/fork (unstable).
func (c *ClientSideConnection) ForkSession(ctx context.Context, params any) (*jsjson.Object, error) {
	return c.request(ctx, MethodSessionFork, params, false)
}

// ListSessions sends session/list (unstable).
func (c *ClientSideConnection) ListSessions(ctx context.Context, params any) (*jsjson.Object, error) {
	return c.request(ctx, MethodSessionList, params, false)
}

// ResumeSession sends session/resume (unstable).
func (c *ClientSideConnection) ResumeSession(ctx context.Context, params any) (*jsjson.Object, error) {
	return c.request(ctx, MethodSessionResume, params, false)
}

// SetSessionMode sends session/set_mode (a null answer is {}).
func (c *ClientSideConnection) SetSessionMode(ctx context.Context, params any) (*jsjson.Object, error) {
	return c.request(ctx, MethodSessionSetMode, params, true)
}

// SetSessionModel sends session/set_model (unstable_setSessionModel; a null
// answer is {}).
func (c *ClientSideConnection) SetSessionModel(ctx context.Context, params any) (*jsjson.Object, error) {
	return c.request(ctx, MethodSessionSetModel, params, true)
}

// SetSessionConfigOption sends session/set_config_option.
func (c *ClientSideConnection) SetSessionConfigOption(ctx context.Context, params any) (*jsjson.Object, error) {
	resp, err := c.request(ctx, MethodSessionSetConfigOption, params, false)
	if err == nil && c.onConfigOption != nil {
		c.onConfigOption(asObject(params))
	}
	return resp, err
}

// Authenticate sends authenticate (a null answer is {}).
func (c *ClientSideConnection) Authenticate(ctx context.Context, params any) (*jsjson.Object, error) {
	return c.request(ctx, MethodAuthenticate, params, true)
}

// Prompt sends session/prompt and waits for the turn to end.
func (c *ClientSideConnection) Prompt(ctx context.Context, params any) (*jsjson.Object, error) {
	return c.request(ctx, MethodSessionPrompt, params, false)
}

// Cancel sends the session/cancel notification.
func (c *ClientSideConnection) Cancel(params any) error {
	return c.conn.SendNotification(MethodSessionCancel, params)
}

// ExtMethod sends an arbitrary request.
func (c *ClientSideConnection) ExtMethod(ctx context.Context, method string, params any) (any, error) {
	return c.conn.SendRequest(ctx, method, params)
}

// ExtNotification sends an arbitrary notification.
func (c *ClientSideConnection) ExtNotification(method string, params any) error {
	return c.conn.SendNotification(method, params)
}

// SessionUpdateHandler receives session/update notifications.
type SessionUpdateHandler func(notification *jsjson.Object)

// PermissionRequestHandler answers session/request_permission.
type PermissionRequestHandler func(ctx context.Context, params *jsjson.Object) (any, error)

// ExtMethodHandler answers a method outside the protocol.
type ExtMethodHandler func(ctx context.Context, method string, params any) (any, error)

// ExtNotificationHandler receives a notification outside the protocol.
type ExtNotificationHandler func(ctx context.Context, method string, params any) error

// errFileOps is what ACPAISDKClient's fs methods throw.
var errFileOps = errors.New("File operations not implemented in language model client")

// AISDKClient is acp-ai-provider's ACPAISDKClient: session updates go to the
// current handler (set per stream), permission requests to the permission
// handler (else the first option, or "allow"), fs requests fail, terminals
// are absent. ExtMethod/ExtNotification handlers stand in for patching
// client.extMethod / client.extNotification.
type AISDKClient struct {
	mu              sync.Mutex
	onSessionUpdate SessionUpdateHandler
	onPermission    PermissionRequestHandler
	extMethod       ExtMethodHandler
	extNotification ExtNotificationHandler
}

// SetSessionUpdateHandler replaces the session update handler.
func (c *AISDKClient) SetSessionUpdateHandler(h SessionUpdateHandler) {
	c.mu.Lock()
	c.onSessionUpdate = h
	c.mu.Unlock()
}

// SetPermissionRequestHandler replaces the permission handler.
func (c *AISDKClient) SetPermissionRequestHandler(h PermissionRequestHandler) {
	c.mu.Lock()
	c.onPermission = h
	c.mu.Unlock()
}

// SetExtMethodHandler sets the handler for unknown agent→client methods.
func (c *AISDKClient) SetExtMethodHandler(h ExtMethodHandler) {
	c.mu.Lock()
	c.extMethod = h
	c.mu.Unlock()
}

// SetExtNotificationHandler sets the handler for unknown notifications.
func (c *AISDKClient) SetExtNotificationHandler(h ExtNotificationHandler) {
	c.mu.Lock()
	c.extNotification = h
	c.mu.Unlock()
}

// SessionUpdate implements Client.
func (c *AISDKClient) SessionUpdate(_ context.Context, params *jsjson.Object) error {
	c.mu.Lock()
	h := c.onSessionUpdate
	c.mu.Unlock()
	if h != nil {
		h(params)
	}
	return nil
}

// RequestPermission implements Client.
func (c *AISDKClient) RequestPermission(ctx context.Context, params *jsjson.Object) (any, error) {
	c.mu.Lock()
	h := c.onPermission
	c.mu.Unlock()
	if h != nil {
		return h(ctx, params)
	}
	return DefaultPermissionResponse(params), nil
}

// DefaultPermissionResponse selects the first option (or "allow").
func DefaultPermissionResponse(params *jsjson.Object) *jsjson.Object {
	optionID := ""
	if opts, ok := params.Get("options"); ok {
		if arr, ok := opts.([]any); ok && len(arr) > 0 {
			if o, ok := arr[0].(*jsjson.Object); ok {
				optionID = o.GetString("optionId")
			}
		}
	}
	if optionID == "" {
		optionID = "allow"
	}
	return jsjson.Obj("outcome", jsjson.Obj("outcome", "selected", "optionId", optionID))
}

// WriteTextFile implements FileSystemClient (always an error).
func (c *AISDKClient) WriteTextFile(context.Context, *jsjson.Object) (any, error) {
	return nil, errFileOps
}

// ReadTextFile implements FileSystemClient (always an error).
func (c *AISDKClient) ReadTextFile(context.Context, *jsjson.Object) (any, error) {
	return nil, errFileOps
}

// ExtMethod implements ExtClient.
func (c *AISDKClient) ExtMethod(ctx context.Context, method string, params any) (any, error) {
	c.mu.Lock()
	h := c.extMethod
	c.mu.Unlock()
	if h == nil {
		return nil, MethodNotFound(method)
	}
	return h(ctx, method, params)
}

// ExtNotification implements ExtClient.
func (c *AISDKClient) ExtNotification(ctx context.Context, method string, params any) error {
	c.mu.Lock()
	h := c.extNotification
	c.mu.Unlock()
	if h == nil {
		return MethodNotFound(method)
	}
	return h(ctx, method, params)
}
