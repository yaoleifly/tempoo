// Package acp is the Go port of the Agent Client Protocol client layer Alma
// uses: @agentclientprotocol/sdk's ClientSideConnection (newline-delimited
// JSON-RPC 2.0 over an agent's stdio) and @mcpc-tech/acp-ai-provider (the
// ACP agent as a provider.LanguageModel, the prompt conversion, and the tool
// proxy that exposes host tools to the agent as an MCP server).
package acp

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log"
	"math"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/ai/jsjson"
)

// logf is where the library's console.log / console.error lines go.
var (
	logMu sync.RWMutex
	logFn = log.Printf
)

// SetLogf replaces the logger (log.Printf by default); nil restores it.
func SetLogf(f func(format string, args ...any)) {
	logMu.Lock()
	defer logMu.Unlock()
	if f == nil {
		f = log.Printf
	}
	logFn = f
}

func logf(format string, args ...any) {
	logMu.RLock()
	f := logFn
	logMu.RUnlock()
	f(format, args...)
}

// RequestError is the SDK's RequestError: a JSON-RPC error object. Remote
// error responses are returned as *RequestError too.
type RequestError struct {
	Code    int
	Message string
	// Data is omitted from the wire when nil (JS undefined).
	Data any
}

func (e *RequestError) Error() string { return e.Message }

// Detail is acp-startup-error.ts's acpErrorMessage: the message, then what
// the agent put in data (a string, data.details, else data.message) when it
// says more. An agent's -32603 is "Internal error" with the cause only in
// data.details (issue #885: a missing node-pty build).
func (e *RequestError) Detail() string {
	var detail string
	switch d := e.Data.(type) {
	case string:
		detail = d
	case *jsjson.Object:
		if v, ok := d.Get("details"); ok {
			detail, _ = v.(string)
		}
		if detail == "" {
			if v, ok := d.Get("message"); ok {
				detail, _ = v.(string)
			}
		}
	}
	if detail != "" && detail != e.Message {
		return e.Message + ": " + detail
	}
	return e.Message
}

// Object is the {code, message, data} wire shape.
func (e *RequestError) Object() *jsjson.Object {
	o := jsjson.Obj("code", e.Code, "message", e.Message)
	if e.Data != nil {
		o.Set("data", e.Data)
	}
	return o
}

func suffix(additional string) string {
	if additional == "" {
		return ""
	}
	return ": " + additional
}

// ParseError is RequestError.parseError (-32700).
func ParseError(data any, additional string) *RequestError {
	return &RequestError{-32700, "Parse error" + suffix(additional), data}
}

// InvalidRequest is RequestError.invalidRequest (-32600).
func InvalidRequest(data any, additional string) *RequestError {
	return &RequestError{-32600, "Invalid request" + suffix(additional), data}
}

// MethodNotFound is RequestError.methodNotFound (-32601).
func MethodNotFound(method string) *RequestError {
	return &RequestError{-32601, `"Method not found": ` + method, jsjson.Obj("method", method)}
}

// InvalidParams is RequestError.invalidParams (-32602).
func InvalidParams(data any, additional string) *RequestError {
	return &RequestError{-32602, "Invalid params" + suffix(additional), data}
}

// InternalError is RequestError.internalError (-32603).
func InternalError(data any, additional string) *RequestError {
	return &RequestError{-32603, "Internal error" + suffix(additional), data}
}

// AuthRequired is RequestError.authRequired (-32000).
func AuthRequired(data any, additional string) *RequestError {
	return &RequestError{-32000, "Authentication required" + suffix(additional), data}
}

// ResourceNotFound is RequestError.resourceNotFound (-32002).
func ResourceNotFound(uri string) *RequestError {
	if uri == "" {
		return &RequestError{-32002, "Resource not found", nil}
	}
	return &RequestError{-32002, "Resource not found: " + uri, jsjson.Obj("uri", uri)}
}

// ErrConnectionClosed fails requests still waiting when the stream ends (the
// JS SDK leaves them pending forever).
var ErrConnectionClosed = errors.New("ACP connection closed")

// toRequestError is #tryCallRequestHandler's catch: a RequestError passes
// through; anything else is internalError with the message parsed as JSON
// when it is JSON, else {details}.
func toRequestError(err error) *RequestError {
	var re *RequestError
	if errors.As(err, &re) {
		return re
	}
	details := err.Error()
	if details == "" {
		return InternalError(jsjson.NewObject(), "")
	}
	if v, perr := jsjson.DecodeString(details); perr == nil {
		return InternalError(v, "")
	}
	return InternalError(jsjson.Obj("details", details), "")
}

// RequestHandler answers an incoming request; a nil result is sent as null.
type RequestHandler func(ctx context.Context, method string, params any) (any, error)

// NotificationHandler handles an incoming notification.
type NotificationHandler func(ctx context.Context, method string, params any) error

type rpcResult struct {
	result any
	err    error
}

// Connection is the SDK's Connection: JSON-RPC 2.0, one JSON value per line.
// Outgoing request ids count up from 0. Incoming requests are answered on
// their own goroutines (the SDK does not await them either); notifications
// are handled in arrival order on the read goroutine, so a handler must not
// block on the connection.
type Connection struct {
	w       io.Writer
	wmu     sync.Mutex
	mu      sync.Mutex
	nextID  int
	pending map[int]chan rpcResult
	onReq   RequestHandler
	onNote  NotificationHandler
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
}

// NewConnection starts reading r; w receives outgoing messages.
func NewConnection(r io.Reader, w io.Writer, onRequest RequestHandler, onNotification NotificationHandler) *Connection {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Connection{
		w: w, pending: map[int]chan rpcResult{},
		onReq: onRequest, onNote: onNotification,
		ctx: ctx, cancel: cancel, done: make(chan struct{}),
	}
	go c.receive(r)
	return c
}

// Done is closed when the incoming stream ends (the SDK's `closed`/`signal`).
func (c *Connection) Done() <-chan struct{} { return c.done }

func (c *Connection) receive(r io.Reader) {
	defer func() {
		c.cancel()
		c.mu.Lock()
		pending := c.pending
		c.pending = map[int]chan rpcResult{}
		c.mu.Unlock()
		for _, ch := range pending {
			ch <- rpcResult{err: ErrConnectionClosed}
		}
		close(c.done)
	}()
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			// ndJsonStream keeps an unterminated last line in its buffer and
			// drops it when the stream ends.
			return
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		v, perr := jsjson.DecodeString(trimmed)
		if perr != nil {
			logf("Failed to parse a line from the agent as JSON (%d bytes)", len(trimmed))
			continue
		}
		msg, ok := v.(*jsjson.Object)
		if !ok || msg == nil {
			logf("Invalid message from the agent (%d bytes)", len(trimmed))
			continue
		}
		c.process(msg, len(trimmed))
	}
}

// process handles one message of size bytes. The log gets what kind of
// message went wrong and how, never what it says: an agent's messages carry
// prompts, commands and reports, and people send their log with a bug report.
func (c *Connection) process(msg *jsjson.Object, size int) {
	method, hasMethod := msg.Get("method")
	id, hasID := msg.Get("id")
	params, _ := msg.Get("params")
	switch {
	case hasMethod && hasID:
		m, _ := method.(string)
		go func() {
			resp := jsjson.Obj("jsonrpc", "2.0", "id", id)
			result, err := c.callRequest(m, params)
			if err != nil {
				logf("Error handling request %.80q (%d bytes): %d", m, size, err.Code)
				resp.Set("error", err.Object())
			} else {
				resp.Set("result", result)
			}
			_ = c.write(resp)
		}()
	case hasMethod:
		m, _ := method.(string)
		if err := c.callNotification(m, params); err != nil {
			logf("Error handling notification %.80q (%d bytes): %d", m, size, err.Code)
		}
	case hasID:
		c.handleResponse(msg, id)
	default:
		logf("Invalid message from the agent (%d bytes)", size)
	}
}

func (c *Connection) callRequest(method string, params any) (result any, rerr *RequestError) {
	defer func() {
		if p := recover(); p != nil {
			rerr = InternalError(jsjson.Obj("details", panicText(p)), "")
		}
	}()
	if c.onReq == nil {
		return nil, MethodNotFound(method)
	}
	res, err := c.onReq(c.ctx, method, params)
	if err != nil {
		return nil, toRequestError(err)
	}
	return res, nil
}

func (c *Connection) callNotification(method string, params any) (rerr *RequestError) {
	defer func() {
		if p := recover(); p != nil {
			rerr = InternalError(jsjson.Obj("details", panicText(p)), "")
		}
	}()
	if c.onNote == nil {
		return MethodNotFound(method)
	}
	if err := c.onNote(c.ctx, method, params); err != nil {
		return toRequestError(err)
	}
	return nil
}

func panicText(p any) string {
	if e, ok := p.(error); ok {
		return e.Error()
	}
	if s, ok := p.(string); ok {
		return s
	}
	return jsjson.MarshalString(p)
}

func (c *Connection) handleResponse(msg *jsjson.Object, id any) {
	n, ok := id.(float64)
	key := int(n)
	c.mu.Lock()
	var ch chan rpcResult
	if ok && n == math.Trunc(n) {
		ch = c.pending[key]
		delete(c.pending, key)
	}
	c.mu.Unlock()
	if ch == nil {
		logf("Got response to unknown request %s", jsjson.MarshalString(id))
		return
	}
	if res, ok := msg.Get("result"); ok {
		ch <- rpcResult{result: res}
		return
	}
	if e, ok := msg.Get("error"); ok {
		ch <- rpcResult{err: remoteError(e)}
		return
	}
	ch <- rpcResult{}
}

// remoteError is the {code, message, data} an agent answered with.
func remoteError(e any) *RequestError {
	o, _ := e.(*jsjson.Object)
	re := &RequestError{}
	if o == nil {
		re.Message = jsjson.MarshalString(e)
		return re
	}
	if code, ok := o.Get("code"); ok {
		if f, ok := code.(float64); ok {
			re.Code = int(f)
		}
	}
	re.Message = o.GetString("message")
	if d, ok := o.Get("data"); ok {
		re.Data = d
	}
	return re
}

func (c *Connection) write(msg *jsjson.Object) error {
	b, err := jsjson.Marshal(msg)
	if err != nil {
		logf("ACP write error: %v", err)
		return err
	}
	b = append(b, '\n')
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if _, err := c.w.Write(b); err != nil {
		logf("ACP write error: %v", err)
		return err
	}
	return nil
}

// SendRequest sends method(params) and waits for the answer. A nil params is
// left off the message (JS undefined). The request is abandoned (but not
// cancelled on the wire) when ctx ends; it fails with ErrConnectionClosed when
// the stream ends first.
func (c *Connection) SendRequest(ctx context.Context, method string, params any) (any, error) {
	ch := make(chan rpcResult, 1)
	c.mu.Lock()
	// receive cancels its context before detaching pending requests. Done
	// closes only after draining them, too late to guard registration.
	if c.ctx.Err() != nil {
		c.mu.Unlock()
		return nil, ErrConnectionClosed
	}
	id := c.nextID
	c.nextID++
	c.pending[id] = ch
	c.mu.Unlock()
	msg := jsjson.Obj("jsonrpc", "2.0", "id", id, "method", method)
	if params != nil {
		msg.Set("params", params)
	}
	if err := c.write(msg); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}
	select {
	case r := <-ch:
		return r.result, r.err
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}

// SendNotification sends a notification.
func (c *Connection) SendNotification(method string, params any) error {
	msg := jsjson.Obj("jsonrpc", "2.0", "method", method)
	if params != nil {
		msg.Set("params", params)
	}
	return c.write(msg)
}
