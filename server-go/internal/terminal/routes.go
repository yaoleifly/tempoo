// Package terminal is the Go owner of the terminal sessions
// (electron/terminalManager.ts and its routes and socket in
// electron/server.ts): the PTYs, their scrollback, their WebSocket clients
// and exec. Node keeps what reads its own state — thread and workspace
// rows, shell resolution, the terminal env and remote-host ssh args (the
// "spec" op) — and a mirror of the sessions for its thread broadcasts and
// deleteThreadCore. See server-go/PLAN.md "B14".
package terminal

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodepath"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "terminal"

// NodeBridgePath is where Node calls the Go manager (with the bridge
// secret): requests its own handlers received, thread deletion's kills,
// and a removed phone.
const NodeBridgePath = "/__alma_go/terminal-node"

// On reports whether Go owns the terminal sessions: the group is on and
// ALMA_NODE_WS_TERMINAL=1 (the kill switch) is not set. Off, Go registers
// none of the 6 routes, does not upgrade /ws/terminal/*, and does not pass
// ALMA_GO_TERMINAL_URL, so Node's terminalManager (node-pty) owns them.
func On(r *router.Registry) bool {
	return r.Enabled(Group) && os.Getenv("ALMA_NODE_WS_TERMINAL") != "1"
}

// WSPrefix is the terminal socket's path prefix.
const WSPrefix = "/ws/terminal/"

// Register adds the 6 /api/terminal routes, in Express's order.
func Register(r *router.Registry, m *Manager) {
	r.Handle(http.MethodPost, "/api/terminal/create", Group, true, m.direct("create"))
	r.Handle(http.MethodDelete, "/api/terminal/:id", Group, false, m.direct("kill"))
	r.Handle(http.MethodGet, "/api/terminal/sessions", Group, false, m.direct("sessions"))
	r.Handle(http.MethodPost, "/api/terminal/exec", Group, true, m.direct("exec"))
	r.Handle(http.MethodGet, "/api/terminal/:id/output", Group, false, m.direct("output"))
	r.Handle(http.MethodPost, "/api/terminal/:id/input", Group, true, m.direct("input"))
}

// request is what a route reads: req.params.id, req.query, req.body.
type request struct {
	id    string
	query map[string]any // string, or []any of strings for a repeated key
	body  any
}

func (m *Manager) direct(route string) router.Handler {
	return func(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
		in := request{id: router.Param(r, "id")}
		switch route {
		case "create", "exec", "input":
			b, err := reqBody(r, body, over)
			if err != nil {
				return err
			}
			in.body = b
		case "sessions", "output":
			q, ok := parseQuery(r.URL.RawQuery)
			if !ok {
				return httpx.ErrDefer
			}
			in.query = q
		}
		status, out := m.route(route, in)
		httpx.JSON(w, r, status, out)
		return nil
	}
}

// route runs one handler of electron/server.ts on the Go sessions.
func (m *Manager) route(route string, in request) (int, any) {
	switch route {
	case "create":
		return m.routeCreate(in.body)
	case "kill":
		return m.routeKill(in.id)
	case "sessions":
		return m.routeSessions(in.query)
	case "exec":
		return m.routeExec(in.body)
	case "output":
		return m.routeOutput(in.id, in.query)
	case "input":
		return m.routeInput(in.id, in.body)
	}
	return http.StatusNotFound, errBody("Not found")
}

func errBody(msg string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("error", msg)
	return o
}

// field is body[key] (undefined, here nil, for a missing key or a body that
// is not an object).
func field(body any, key string) any {
	if o, ok := jsonx.AsObject(body); ok {
		return o.Val(key)
	}
	return nil
}

func orNull(v any) any { return v } // `v ?? null`: undefined is nil already

// spec asks Node for the spawn of a workspace's terminal (see the "spec"
// op in electron/goTerminalBridge.ts).
func (m *Manager) spec(ctx context.Context, kind string, workspaceID, threadID any) (*jsonx.Object, error) {
	if m.IdleSpec != nil {
		o, why := m.IdleSpec(ctx, kind, workspaceID, threadID)
		if o != nil {
			return o, nil // G22: Go's answer while Node is idle
		}
		if why != "" { // G439: the wake says what Go could not answer
			ctx = httpx.WithDeferWhy(ctx, "terminal spec: "+why)
		}
	}
	if m.Node == nil {
		return nil, errors.New("Node bridge unavailable")
	}
	req := jsonx.NewObject()
	req.Set("op", "spec")
	req.Set("for", kind)
	req.Set("workspaceId", workspaceID)
	req.Set("threadId", threadID)
	v, err := m.Node(ctx, req)
	if err != nil {
		return nil, err
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, errors.New("bad spec answer")
	}
	return o, nil
}

// specOf reads {file, args, cwd, env} from Node's answer.
func specOf(o *jsonx.Object) Spec {
	s := Spec{}
	src, _ := jsonx.AsObject(o.Val("spec"))
	if src == nil {
		return s
	}
	s.File, _ = src.Val("file").(string)
	s.Cwd, _ = src.Val("cwd").(string)
	if a, ok := src.Val("args").([]any); ok {
		for _, x := range a {
			s.Args = append(s.Args, jsonx.ToString(x))
		}
	}
	if e, ok := src.Val("env").([]any); ok {
		for _, x := range e {
			s.Env = append(s.Env, jsonx.ToString(x))
		}
	}
	return s
}

func (m *Manager) routeCreate(body any) (int, any) {
	workspaceID, threadID, name := field(body, "workspaceId"), field(body, "threadId"), field(body, "name")
	if !jsonx.Truthy(workspaceID) {
		return http.StatusBadRequest, errBody("workspaceId is required")
	}
	fail := func(msg string) (int, any) {
		return http.StatusInternalServerError, errBody("Failed to create terminal: " + msg)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ans, err := m.spec(ctx, "create", workspaceID, threadID)
	if err != nil {
		return fail(err.Error())
	}
	if e, ok := ans.Get("error"); ok {
		return fail(jsonx.ToString(e))
	}
	if jsonx.Truthy(ans.Val("notFound")) {
		return http.StatusNotFound, errBody("Workspace not found")
	}
	remote := jsonx.Truthy(ans.Val("remote"))
	spec := specOf(ans)
	if !remote {
		// An optional cwd inside the workspace: a herdr chat's dock opens
		// its terminals in the chat's own folder.
		if cwd := cwdWithin(spec.Cwd, field(body, "cwd")); cwd != spec.Cwd {
			spec.Cwd = cwd
			spec.Env = withPWD(spec.Env, cwd)
		}
	}
	s, err := m.createAt(spec, workspaceID, orNull(threadID), name, remote, jsonx.Truthy(threadID),
		firstGrid(field(body, "cols"), field(body, "rows")))
	if err != nil {
		return fail(err.Error())
	}
	out := jsonx.NewObject()
	out.Set("sessionId", s.id)
	out.Set("workspaceId", workspaceID)
	out.Set("threadId", orNull(threadID))
	out.Set("surface", "dock Terminal tab (Artifact Sidebar)")
	return http.StatusOK, out
}

func (m *Manager) routeKill(id string) (int, any) {
	killed, err := m.kill(id)
	if err != nil {
		return http.StatusInternalServerError, errBody("Failed to kill terminal: " + err.Error())
	}
	if !killed {
		return http.StatusNotFound, errBody("Terminal session not found")
	}
	return http.StatusOK, successBody()
}

func successBody() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("success", true)
	return o
}

func (m *Manager) routeSessions(q map[string]any) (int, any) {
	var list []*session
	threadID, workspaceID := q["threadId"], q["workspaceId"]
	switch {
	case jsonx.Truthy(threadID):
		list = m.byThread(threadID)
	case jsonx.Truthy(workspaceID):
		list = m.byWorkspace(workspaceID)
	default:
		list = m.all()
	}
	m.mu.Lock()
	sessions := make([]any, 0, len(list))
	for _, s := range list {
		o := jsonx.NewObject()
		o.Set("id", s.id)
		o.Set("workspaceId", s.workspaceID)
		o.Set("threadId", s.threadID)
		o.Set("name", s.name)
		o.Set("createdAt", s.createdAt)
		o.Set("cols", s.cols)
		o.Set("rows", s.rows)
		// busy/process: what the close button asks about (T3Code #35305).
		// Left out where the terminal cannot say (Windows).
		if f, ok := s.proc.(interface {
			foreground(shellName string) (bool, string, bool)
		}); ok {
			if busy, name, known := f.foreground(s.shellName); known {
				o.Set("busy", busy)
				if name != "" {
					o.Set("process", name)
				}
			}
		}
		sessions = append(sessions, o)
	}
	m.mu.Unlock()
	out := jsonx.NewObject()
	out.Set("sessions", sessions)
	return http.StatusOK, out
}

func (m *Manager) routeOutput(id string, q map[string]any) (int, any) {
	raw, ok := m.scrollback(id)
	if !ok {
		return http.StatusNotFound, errBody("Terminal session not found")
	}
	output := raw
	if v, _ := q["raw"].(string); v != "1" {
		output = readableOutput(raw)
	}
	out := jsonx.NewObject()
	out.Set("sessionId", id)
	out.Set("output", wtf8String(output))
	return http.StatusOK, out
}

func (m *Manager) routeInput(id string, body any) (int, any) {
	data, ok := field(body, "data").(string)
	if !ok {
		return http.StatusBadRequest, errBody("data (string) is required")
	}
	if !m.write(id, jsUTF8(data)) {
		return http.StatusNotFound, errBody("Terminal session not found")
	}
	return http.StatusOK, successBody()
}

func (m *Manager) routeExec(body any) (int, any) {
	command, ok := field(body, "command").(string)
	if !ok || jsonx.TrimJS(command) == "" {
		return http.StatusBadRequest, errBody("command (string) is required")
	}
	sessionID, threadID := field(body, "sessionId"), field(body, "threadId")
	fail := func(msg string) (int, any) {
		return http.StatusInternalServerError, errBody("Failed to exec in terminal: " + msg)
	}
	var target string
	if jsonx.Truthy(sessionID) {
		id, isStr := sessionID.(string)
		if !isStr || m.get(id) == nil {
			return http.StatusNotFound, errBody("Terminal session " + jsonx.ToString(sessionID) + " not found")
		}
		target = id
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		ans, err := m.spec(ctx, "exec", field(body, "workspaceId"), threadID)
		cancel()
		if err != nil {
			return fail(err.Error())
		}
		if e, ok := ans.Get("error"); ok {
			return fail(jsonx.ToString(e))
		}
		if st, ok := ans.Val("status").(float64); ok {
			return int(st), ans.Val("body")
		}
		id, err := m.agentSession(specOf(ans), ans.Val("workspaceId"), orNull(threadID), jsonx.Truthy(ans.Val("remote")))
		if err != nil {
			return fail(err.Error())
		}
		target = id
	}
	var timeout *float64
	if t, ok := field(body, "timeout").(float64); ok {
		timeout = &t
	}
	res, found := m.execAndWait(target, command, timeout)
	if !found {
		return http.StatusNotFound, errBody("Terminal session not found")
	}
	out := jsonx.NewObject()
	out.Set("sessionId", target)
	out.Set("output", res.output)
	if res.timedOut {
		out.Set("exitCode", nil)
	} else {
		out.Set("exitCode", res.exitCode)
	}
	out.Set("timedOut", res.timedOut)
	return http.StatusOK, out
}

// reqBody is req.body after the app's parsers (express.json, then
// express.urlencoded, then `req.body ?? {}`): the parsed JSON object or
// array, {} for no body or another content type. A urlencoded form, or
// what body-parser rejects or decodes itself, defers to Node.
func reqBody(r *http.Request, body []byte, over bool) (any, error) {
	hasBody := len(r.TransferEncoding) > 0
	if cl := r.Header.Get("Content-Length"); cl != "" {
		hasBody = true
	}
	if !hasBody {
		return jsonx.NewObject(), nil
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	mt, params, _ := strings.Cut(ct, ";")
	mt = strings.TrimSpace(mt)
	switch mt {
	case "application/x-www-form-urlencoded":
		return nil, httpx.ErrDefer
	case "application/json":
	default:
		return jsonx.NewObject(), nil
	}
	if over {
		return nil, httpx.ErrDefer
	}
	if enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))); enc != "" && enc != "identity" {
		return nil, httpx.ErrDefer
	}
	for _, p := range strings.Split(params, ";") {
		k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
		if k == "charset" && !strings.HasPrefix(strings.Trim(v, `"`), "utf-8") {
			return nil, httpx.ErrDefer
		}
	}
	if len(body) == 0 {
		return jsonx.NewObject(), nil
	}
	trimmed := strings.TrimLeft(string(body), " \t\n\r")
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, httpx.ErrDefer
	}
	v, err := jsonx.Parse(body)
	if err != nil {
		return nil, httpx.ErrDefer
	}
	return v, nil
}

// parseQuery is req.query under Express 5's "simple" parser
// (querystring): a repeated key is an array. Inputs where Go's parser and
// querystring could disagree are left to Node.
func parseQuery(raw string) (map[string]any, bool) {
	if strings.Count(raw, "&") >= 999 || strings.Contains(raw, ";") {
		return nil, false
	}
	v, err := url.ParseQuery(raw)
	if err != nil {
		return nil, false
	}
	out := map[string]any{}
	for k, vs := range v {
		if !utf8.ValidString(k) {
			return nil, false
		}
		for _, s := range vs {
			if !utf8.ValidString(s) {
				return nil, false
			}
		}
		if len(vs) == 1 {
			out[k] = vs[0]
		} else {
			arr := make([]any, len(vs))
			for i, s := range vs {
				arr[i] = s
			}
			out[k] = arr
		}
	}
	return out, true
}

// KillThread is killSessionsByThread: the thread's sessions die with it.
// By Go's own list, so sessions Node's mirror lost (a restarted Node) die
// with their thread too.
func (m *Manager) KillThread(threadID string) { m.killThread(threadID) }

// killThread matches threadId as Node's === does (the op's value as sent).
func (m *Manager) killThread(threadID any) {
	for _, s := range m.byThread(threadID) {
		// A failed kill leaves the session until its process exits, as
		// when killSession threw in Node.
		_, _ = m.kill(s.id)
	}
}

// ServeNode answers Node (NodeBridgePath, secret already checked):
//
//	{op:"route", route, id, query, body} → {status, body}: a request
//	                                       Node's handler received
//	{op:"kill-thread", threadId}         → {}: deleteThreadCore's kills
//	{op:"close-phones", code, reason}    → {}: a paired phone was removed
func (m *Manager) ServeNode(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, httpx.BodyLimit+1<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	op, _ := field(v, "op").(string)
	out := jsonx.NewObject()
	switch op {
	case "route":
		route, _ := field(v, "route").(string)
		in := request{body: field(v, "body"), query: map[string]any{}}
		in.id, _ = field(v, "id").(string)
		if q, ok := jsonx.AsObject(field(v, "query")); ok {
			for _, k := range q.Keys() {
				in.query[k] = q.Val(k)
			}
		}
		if in.body == nil {
			in.body = jsonx.NewObject()
		}
		status, body := m.route(route, in)
		out.Set("status", float64(status))
		out.Set("body", body)
	case "kill-thread":
		m.killThread(field(v, "threadId"))
	case "close-phones":
		code := 4001.0
		if c, ok := field(v, "code").(float64); ok {
			code = c
		}
		reason, _ := field(v, "reason").(string)
		m.closePhones(int(code), reason)
	default:
		http.Error(w, "unknown op", http.StatusBadRequest)
		return
	}
	httpx.JSON(w, r, http.StatusOK, out)
}

// cwdWithin is where a terminal of the workspace at root starts: raw when
// it is root or a folder inside it, else root (terminalCwdWithin in
// electron/workspaceResolvePath.ts).
func cwdWithin(root string, raw any) string {
	p, ok := raw.(string)
	if !ok || root == "" {
		return root
	}
	p = strings.TrimSpace(p)
	if p == "" || strings.ContainsRune(p, 0) || !nodepath.IsAbs(p) {
		return root
	}
	p = nodepath.Resolve(p)
	rel, err := filepath.Rel(nodepath.Resolve(root), p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || nodepath.IsAbs(rel) {
		return root
	}
	if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
		return root
	}
	return p
}

// withPWD points the spec's PWD at cwd: node-pty's spawn on Unix sets
// env.PWD to the cwd it is given (goTerminalBridge's spec mirrors that for
// the workspace's folder), so a terminal opened in a subfolder gets that
// PWD and the shell keeps its spelling (a symlinked folder stays as
// written). Windows' node-pty leaves the env as it is, and so does a spec
// without an env (the child inherits the server's).
func withPWD(env []string, cwd string) []string {
	if runtime.GOOS == "windows" || len(env) == 0 {
		return env
	}
	out := make([]string, 0, len(env)+1)
	set := false
	for _, e := range env {
		if strings.HasPrefix(e, "PWD=") {
			e, set = "PWD="+cwd, true
		}
		out = append(out, e)
	}
	if !set { // env.PWD = cwd
		out = append(out, "PWD="+cwd)
	}
	return out
}
