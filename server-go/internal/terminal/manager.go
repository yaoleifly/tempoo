package terminal

import (
	"context"
	"crypto/rand"
	"log"
	"math"
	"math/big"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// grid is a TerminalGrid. Values are what normalizeGrid made of a client's
// numbers: whole, but not bounded above, as in Node.
type grid struct{ cols, rows float64 }

// session is a TerminalSession. WorkspaceID, ThreadID and Name keep the
// JSON values the request carried (Node stores req.body's values as they
// are and compares them with ===).
type session struct {
	m           *Manager
	id          string
	workspaceID any
	threadID    any // nil is null
	name        any
	createdAt   string
	cols, rows  float64 // pty.cols / pty.rows
	proc        proc
	shellName   string // the local shell file's basename, "" for a remote session
	clients     map[*wsClient]bool
	sizes       map[*wsClient]grid
	sb          scrollback

	created chan struct{} // closed once Node knows the session (see Manager.create)
	// G22 (m.mu): Node's mirror has it (false: created while Node was idle).
	nodeKnows bool
	remote    bool
	writes    *writeQueue
}

// Manager is terminalManager, owned by the Go server.
type Manager struct {
	// Node runs one op of Node's side (POST /__alma_go/terminal).
	Node func(ctx context.Context, body any) (any, error)
	// G22: while Idle reports the lazy Node child idle, a session's
	// terminal_created / terminal_closed go out through Broadcast (Go's
	// thread sync) instead of Node's mirror, and Resync hands the mirror
	// what it missed once Node is up. IdleSpec answers the spec op in Go
	// (a nil o asks Node, why saying for the wake). All nil: Node is asked.
	Idle      func() bool
	Broadcast func(typ string, data any)
	IdleSpec  func(ctx context.Context, kind string, workspaceID, threadID any) (o *jsonx.Object, why string)
	pty       string // ptyKind, but in tests

	// resync orders Resync's created ops before a replayed session's ended.
	resync sync.RWMutex

	mu       sync.Mutex
	order    []*session
	byID     map[string]*session
	watchers map[*execWatch]bool
	phones   map[*wsClient]bool // phones' sockets (closePhones)
	shutdown bool
}

// NewManager returns an empty manager.
func NewManager(node func(ctx context.Context, body any) (any, error)) *Manager {
	return &Manager{Node: node, pty: ptyKind, byID: map[string]*session{}, watchers: map[*execWatch]bool{}, phones: map[*wsClient]bool{}}
}

// create is createSession: the PTY runs spec at 80x24. broadcast is the
// create route's terminal_created (exec's agent session has none).
func (m *Manager) create(spec Spec, workspaceID, threadID, name any, remote, broadcast bool) (*session, error) {
	return m.createAt(spec, workspaceID, threadID, name, remote, broadcast, defaultGrid)
}

// createAt is create with the PTY at g from its first byte. A client that
// opens a terminal knows the size it will draw it at: a shell that starts
// there prints its prompt once and is not resized under it (postmortem 670).
func (m *Manager) createAt(spec Spec, workspaceID, threadID, name any, remote, broadcast bool, g grid) (*session, error) {
	p, err := startProc(spec, toInt32(g.cols), toInt32(g.rows))
	if err != nil {
		return nil, err
	}
	stored := name
	if !jsonx.Truthy(name) {
		stored = ""
	}
	s := &session{
		m:           m,
		id:          generateID(),
		workspaceID: workspaceID,
		threadID:    threadID,
		name:        stored,
		createdAt:   time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		cols:        g.cols,
		rows:        g.rows,
		proc:        p,
		shellName:   shellNameOf(spec, remote),
		clients:     map[*wsClient]bool{},
		sizes:       map[*wsClient]grid{},
		created:     make(chan struct{}),
		sb:          scrollback{marks: []sizeMark{{0, g}}},
		writes:      newWriteQueue(p),
	}
	m.mu.Lock()
	m.order = append(m.order, s)
	m.byID[s.id] = s
	idle := m.Idle != nil && m.Broadcast != nil && m.Idle()
	s.nodeKnows, s.remote = !idle, remote
	m.mu.Unlock()
	go s.run()
	if idle {
		// G22: Node's broadcast, from Go; Resync tells Node later.
		if broadcast {
			ev := jsonx.NewObject()
			ev.Set("threadId", threadID)
			ev.Set("workspaceId", workspaceID)
			ev.Set("sessionId", s.id)
			ev.Set("name", name)
			ev.Set("remote", remote)
			m.Broadcast("terminal_created", ev)
		}
		close(s.created)
		return s, nil
	}
	// Node keeps a mirror of the session (for terminal_created/_closed and
	// deleteThreadCore) and broadcasts terminal_created here, before the
	// route answers, as it did.
	ev := jsonx.NewObject()
	ev.Set("op", "created")
	ev.Set("sessionId", s.id)
	ev.Set("workspaceId", workspaceID)
	ev.Set("threadId", threadID)
	ev.Set("name", name)
	ev.Set("remote", remote)
	ev.Set("broadcast", broadcast)
	m.notifyNode(ev)
	close(s.created)
	return s, nil
}

// shellNameOf is TerminalSession.shellName: empty for a remote session,
// else the shell file's basename (empty when it ends in a separator).
func shellNameOf(spec Spec, remote bool) string {
	if remote {
		return ""
	}
	file := spec.File
	if file == "" {
		file = "sh"
	}
	if i := strings.LastIndexAny(file, `\/`); i >= 0 {
		return file[i+1:]
	}
	return file
}

func (m *Manager) notifyNode(body any) {
	if m.Node == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := m.Node(ctx, body); err != nil {
		log.Printf("[terminal] Node bridge: %v", err)
	}
}

// ended is notifyEnded: Node drops its mirror entry and broadcasts
// terminal_closed when the session belonged to a thread.
func (m *Manager) ended(s *session) {
	<-s.created
	m.resync.RLock()
	defer m.resync.RUnlock()
	m.mu.Lock()
	down := m.shutdown
	known := s.nodeKnows
	if !known {
		s.nodeKnows = true // Resync skips it from now
	}
	m.mu.Unlock()
	if down {
		return
	}
	if !known {
		// G22: Node never mirrored it; its terminal_closed, from Go.
		if jsonx.Truthy(s.threadID) {
			ev := jsonx.NewObject()
			ev.Set("threadId", s.threadID)
			ev.Set("workspaceId", s.workspaceID)
			ev.Set("sessionId", s.id)
			m.Broadcast("terminal_closed", ev)
		}
		return
	}
	ev := jsonx.NewObject()
	ev.Set("op", "ended")
	ev.Set("sessionId", s.id)
	m.notifyNode(ev)
}

// run reads the PTY until it ends, then reports the exit.
func (s *session) run() {
	m := s.m
	chunks := make(chan struct{}, 1)
	eof := make(chan struct{})
	go func() {
		defer close(eof)
		var dec utf8Stream
		buf := make([]byte, 64*1024)
		for {
			n, err := s.proc.Read(buf)
			if n > 0 {
				if data := dec.Decode(buf[:n]); data != "" {
					m.output(s, data)
				}
				select {
				case chunks <- struct{}{}:
				default:
				}
			}
			if err != nil {
				if tail := dec.End(); tail != "" {
					m.output(s, tail)
				}
				return
			}
		}
	}()
	code := s.proc.Wait()
	// Output still in flight comes first (node-pty: the socket's close, at
	// most 200 ms; ConPTY: 1 s without data).
	t := time.NewTimer(time.Duration(drain.after) * time.Millisecond)
wait:
	for {
		select {
		case <-eof:
			break wait
		case <-chunks:
			if drain.quiet {
				if !t.Stop() {
					<-t.C
				}
				t.Reset(time.Duration(drain.after) * time.Millisecond)
			}
		case <-t.C:
			break wait
		}
	}
	t.Stop()
	m.exited(s, code)
	s.writes.stop()
	s.proc.Close()
}

// output is ptyProcess.onData.
func (m *Manager) output(s *session, data string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s.sb.append(data)
	msg := jsonx.NewObject()
	msg.Set("type", "terminal_output")
	msg.Set("data", data)
	frame := jsonx.Marshal(msg)
	for c := range s.clients {
		c.send(frame)
	}
	for w := range m.watchers {
		if w.sid == s.id {
			w.feed(data)
		}
	}
}

// exited is ptyProcess.onExit.
func (m *Manager) exited(s *session, code int) {
	log.Printf("Terminal session %s exited with code %d", s.id, code)
	m.mu.Lock()
	if m.byID[s.id] != s {
		m.mu.Unlock()
		return // a killed session already told its clients and listeners
	}
	msg := jsonx.NewObject()
	msg.Set("type", "terminal_exit")
	msg.Set("exitCode", float64(code))
	frame := jsonx.Marshal(msg)
	for c := range s.clients {
		c.send(frame)
	}
	m.remove(s)
	m.mu.Unlock()
	m.ended(s)
}

// remove drops s from the map (m.mu held).
func (m *Manager) remove(s *session) {
	delete(m.byID, s.id)
	for i, x := range m.order {
		if x == s {
			m.order = append(m.order[:i:i], m.order[i+1:]...)
			break
		}
	}
}

// get is getSession.
func (m *Manager) get(id string) *session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.byID[id]
}

// filter returns the sessions, in creation order, that keep says to.
func (m *Manager) filter(keep func(*session) bool) []*session {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*session
	for _, s := range m.order {
		if keep(s) {
			out = append(out, s)
		}
	}
	return out
}

// byThread is getSessionsByThread (s.threadId === threadId).
func (m *Manager) byThread(threadID any) []*session {
	return m.filter(func(s *session) bool { return strictEq(s.threadID, threadID) })
}

// byWorkspace is getSessionsByWorkspace (s.workspaceId === workspaceId).
func (m *Manager) byWorkspace(workspaceID any) []*session {
	return m.filter(func(s *session) bool { return strictEq(s.workspaceID, workspaceID) })
}

// all is getAllSessions.
func (m *Manager) all() []*session { return m.filter(func(*session) bool { return true }) }

// kill is killSession: false when there is no such session; an error
// (the session stays) when the signal fails, as process.kill throws.
func (m *Manager) kill(id string) (bool, error) {
	m.mu.Lock()
	s := m.byID[id]
	if s == nil {
		m.mu.Unlock()
		return false, nil
	}
	if err := s.proc.Kill(); err != nil {
		m.mu.Unlock()
		return false, err
	}
	frame := []byte(`{"type":"terminal_killed"}`)
	for c := range s.clients {
		c.send(frame)
	}
	m.remove(s)
	m.mu.Unlock()
	log.Printf("Killed terminal session %s", id)
	m.ended(s)
	return true, nil
}

// write is terminalManager.write with a string: false when there is no
// such session.
func (m *Manager) write(id string, data []byte) bool {
	s := m.get(id)
	if s == nil {
		return false
	}
	s.writes.push(data)
	return true
}

// scrollback is getScrollback; ok is false when there is no such session.
func (m *Manager) scrollback(id string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byID[id]
	if s == nil {
		return "", false
	}
	return s.sb.s, true
}

// agentSession is getOrCreateAgentSession.
func (m *Manager) agentSession(spec Spec, workspaceID, threadID any, remote bool) (string, error) {
	var existing []*session
	if jsonx.Truthy(threadID) {
		existing = m.byThread(threadID)
	} else {
		existing = m.byWorkspace(workspaceID)
	}
	if len(existing) > 0 {
		return existing[0].id, nil
	}
	s, err := m.create(spec, workspaceID, threadID, "agent", remote, false)
	if err != nil {
		return "", err
	}
	return s.id, nil
}

// ---- resize (tmux semantics) -------------------------------------------

// normalizeGrid: whole, finite, at least 2 cols x 1 row; ok false otherwise.
func normalizeGrid(cols, rows float64) (grid, bool) {
	c, r := math.Floor(cols), math.Floor(rows)
	if math.IsNaN(c) || math.IsInf(c, 0) || math.IsNaN(r) || math.IsInf(r, 0) || c < 2 || r < 1 {
		return grid{}, false
	}
	return grid{c, r}, true
}

// defaultGrid is a session's size until a client says its own.
var defaultGrid = grid{80, 24}

// maxFirstGrid bounds the size a create may ask for: past it the numbers
// are not a window's, and Windows' COORD holds no more than an int16.
const maxFirstGrid = 1000

// firstGrid is the size a create asked for (cols, rows of its body), or
// defaultGrid: a client that predates the fields sends none.
func firstGrid(cols, rows any) grid {
	c, okC := cols.(float64)
	r, okR := rows.(float64)
	if !okC || !okR {
		return defaultGrid
	}
	g, ok := normalizeGrid(c, r)
	if !ok || g.cols > maxFirstGrid || g.rows > maxFirstGrid {
		return defaultGrid
	}
	return g
}

// resize is terminalManager.resize; ws is nil for internal callers.
func (m *Manager) resize(id string, cols, rows float64, ws *wsClient) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byID[id]
	if s == nil {
		return false
	}
	g, ok := normalizeGrid(cols, rows)
	if !ok {
		return false
	}
	if ws != nil {
		s.sizes[ws] = g
	}
	broadcast := s.applyEffectiveSize(&g)
	if ws != nil && !broadcast && (s.cols != g.cols || s.rows != g.rows) {
		ws.send(resizeFrame(s.cols, s.rows))
	}
	return true
}

func resizeFrame(cols, rows float64) []byte {
	o := jsonx.NewObject()
	o.Set("type", "terminal_resize")
	o.Set("cols", cols)
	o.Set("rows", rows)
	return jsonx.Marshal(o)
}

// effectiveSize is the smallest grid over attached clients that reported one.
func (s *session) effectiveSize() (grid, bool) {
	var out grid
	found := false
	for c, g := range s.sizes {
		if !s.clients[c] {
			continue
		}
		if !found {
			out, found = g, true
			continue
		}
		out = grid{math.Min(out.cols, g.cols), math.Min(out.rows, g.rows)}
	}
	return out, found
}

// applyEffectiveSize runs the PTY at the effective grid (or fallback) and
// tells every client; it reports whether the grid changed (m.mu held).
func (s *session) applyEffectiveSize(fallback *grid) bool {
	size, ok := s.effectiveSize()
	if !ok {
		if fallback == nil {
			return false
		}
		size = *fallback
	}
	if s.cols == size.cols && s.rows == size.rows {
		return false
	}
	if err := s.proc.Resize(toInt32(size.cols), toInt32(size.rows)); err != nil {
		log.Printf("Terminal %s: resize to %sx%s failed: %v", s.id, jsonx.FormatNumber(size.cols), jsonx.FormatNumber(size.rows), err)
		return false
	}
	s.cols, s.rows = size.cols, size.rows
	s.sb.sized(size)
	frame := resizeFrame(size.cols, size.rows)
	for c := range s.clients {
		c.send(frame)
	}
	return true
}

// toInt32 is V8's Int32Value (ToInt32) of a whole number.
func toInt32(f float64) int32 {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	f = math.Mod(math.Trunc(f), 4294967296)
	if f < 0 {
		f += 4294967296
	}
	return int32(uint32(f))
}

// attach is addClient followed by the socket's opening frames (the grid,
// then the scrollback), atomically with respect to output. From ConPTY, a
// scrollback written at other grids than today's goes out in stretches, each
// with the grid it was written at, and the grid again after them.
func (m *Manager) attach(id string, c *wsClient) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byID[id]
	if s == nil {
		return false
	}
	s.clients[c] = true
	first := jsonx.NewObject()
	first.Set("type", "terminal_resize")
	first.Set("cols", s.cols)
	first.Set("rows", s.rows)
	if m.pty != "" {
		first.Set("pty", m.pty)
	}
	c.send(jsonx.Marshal(first))
	now := grid{s.cols, s.rows}
	parts := s.sb.parts()
	replayed := m.pty == "conpty" && (len(parts) > 1 || len(parts) == 1 && parts[0].grid != now)
	if !replayed && s.sb.s != "" {
		parts = []sizedPart{{s.sb.s, now}}
	}
	for _, p := range parts {
		o := jsonx.NewObject()
		o.Set("type", "terminal_output")
		o.Set("data", wtf8String(p.s))
		if replayed {
			o.Set("cols", p.grid.cols)
			o.Set("rows", p.grid.rows)
		}
		c.send(jsonx.Marshal(o))
	}
	if replayed {
		c.send(resizeFrame(s.cols, s.rows))
	}
	return true
}

// detach is removeClient.
func (m *Manager) detach(id string, c *wsClient) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byID[id]
	if s == nil {
		return
	}
	delete(s.clients, c)
	if _, ok := s.sizes[c]; ok {
		delete(s.sizes, c)
		s.applyEffectiveSize(nil)
	}
}

// Shutdown kills every session without telling anyone (the server is
// going away; node-pty's children died with Node the same way).
func (m *Manager) Shutdown() {
	m.mu.Lock()
	m.shutdown = true
	sessions := append([]*session(nil), m.order...)
	m.mu.Unlock()
	for _, s := range sessions {
		_ = s.proc.Kill()
	}
}

// ---- exec ---------------------------------------------------------------

type execResult struct {
	output   string
	exitCode any // float64, or nil on timeout
	timedOut bool
}

type execWatch struct {
	sid                  string
	buf                  string
	startMarker, endMark string
	endRe                *regexp.Regexp
	done                 chan execResult
	finished             bool
}

func (w *execWatch) feed(data string) {
	if w.finished {
		return
	}
	w.buf += data
	out, code, ok := execParse(w.buf, w.startMarker, w.endMark, w.endRe)
	if !ok {
		return
	}
	w.finished = true
	w.done <- execResult{output: out, exitCode: code}
}

// defaultExecTimeout is execAndWait's default (ms).
const defaultExecTimeout = 120_000

// execAndWait runs command in the session's shell between markers and
// waits for its end marker; ok is false when there is no such session.
// timeoutMS is setTimeout's delay as given (nil for the default).
func (m *Manager) execAndWait(id, command string, timeoutMS *float64) (execResult, bool) {
	t := float64(defaultExecTimeout)
	if timeoutMS != nil {
		t = *timeoutMS
	}
	// setTimeout: a delay outside [1, 2^31-1] (or NaN) is 1.
	if !(t >= 1 && t <= 2147483647) {
		t = 1
	}
	nonce := strconv.FormatInt(time.Now().UnixMilli(), 36) + randBase36(6)
	w := &execWatch{
		startMarker: "__ALMA_S_" + nonce + "__",
		endMark:     "__ALMA_E_" + nonce + "__",
		done:        make(chan execResult, 1),
	}
	w.endRe = regexp.MustCompile(regexp.QuoteMeta(w.endMark) + `:(-?[0-9]+)`)
	m.mu.Lock()
	s := m.byID[id]
	if s == nil {
		m.mu.Unlock()
		return execResult{}, false
	}
	w.sid = id
	m.watchers[w] = true
	m.mu.Unlock()
	timer := time.NewTimer(time.Duration(t * float64(time.Millisecond)))
	defer timer.Stop()
	s.writes.push(jsUTF8("printf '%s\\n' " + w.startMarker + "; " + command + "; printf '%s:%s\\n' " + w.endMark + " \"$?\"\n"))
	select {
	case r := <-w.done:
		m.mu.Lock()
		delete(m.watchers, w)
		m.mu.Unlock()
		return r, true
	case <-timer.C:
		m.mu.Lock()
		delete(m.watchers, w)
		if w.finished {
			m.mu.Unlock()
			return <-w.done, true
		}
		w.finished = true
		buf := w.buf
		m.mu.Unlock()
		return execResult{output: normalizeNewlines(StripANSI(buf)), timedOut: true}, true
	}
}

// ---- helpers --------------------------------------------------------------

// strictEq is === between two JSON values (objects and arrays are never
// the same object here: each request parses its own).
func strictEq(a, b any) bool {
	switch x := a.(type) {
	case nil:
		return b == nil
	case string:
		y, ok := b.(string)
		return ok && x == y
	case float64:
		y, ok := b.(float64)
		return ok && x == y
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	}
	return false
}

const base36 = "0123456789abcdefghijklmnopqrstuvwxyz"

func randBase36(n int) string {
	b := make([]byte, n)
	for i := range b {
		k, err := rand.Int(rand.Reader, big.NewInt(36))
		if err != nil {
			k = big.NewInt(time.Now().UnixNano() % 36)
		}
		b[i] = base36[k.Int64()]
	}
	return string(b)
}

// generateID is `term_${Date.now()}_${Math.random().toString(36).substring(2, 9)}`.
func generateID() string {
	return "term_" + strconv.FormatInt(time.Now().UnixMilli(), 10) + "_" + randBase36(7)
}

// jsUTF8 is Buffer.from(s, 'utf8'): a lone surrogate (WTF-8) is U+FFFD.
func jsUTF8(s string) []byte {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); {
		if isSurrogate(s, i) {
			out = append(out, 0xEF, 0xBF, 0xBD)
			i += 3
			continue
		}
		out = append(out, s[i])
		i++
	}
	return out
}

// ---- write queue ----------------------------------------------------------

// writeQueue is node-pty's asynchronous, ordered write queue.
type writeQueue struct {
	mu      sync.Mutex
	cond    *sync.Cond
	items   [][]byte
	stopped bool
}

func newWriteQueue(p proc) *writeQueue {
	q := &writeQueue{}
	q.cond = sync.NewCond(&q.mu)
	go func() {
		for {
			q.mu.Lock()
			for len(q.items) == 0 && !q.stopped {
				q.cond.Wait()
			}
			if q.stopped {
				q.mu.Unlock()
				return
			}
			b := q.items[0]
			q.items = q.items[1:]
			q.mu.Unlock()
			if err := p.Write(b); err != nil {
				log.Printf("[terminal] write: %v", err)
			}
		}
	}()
	return q
}

func (q *writeQueue) push(b []byte) {
	if len(b) == 0 {
		return
	}
	q.mu.Lock()
	if !q.stopped {
		q.items = append(q.items, b)
		q.cond.Signal()
	}
	q.mu.Unlock()
}

func (q *writeQueue) stop() {
	q.mu.Lock()
	q.stopped = true
	q.items = nil
	q.cond.Signal()
	q.mu.Unlock()
}

// Parked (G238): the lazy Node child was parked, its mirror gone with it.
// Every live session is unknown to Node again, as if opened while Node was
// idle: its end broadcasts terminal_closed from Go (no wake), and the next
// wake's Resync gives Node its entry. Kill switch ALMA_NODE_PARK_REARM=1.
func (m *Manager) Parked() {
	if os.Getenv("ALMA_NODE_PARK_REARM") == "1" || m.Idle == nil || m.Broadcast == nil {
		return
	}
	m.resync.Lock()
	defer m.resync.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.shutdown {
		return
	}
	for _, s := range m.order {
		s.nodeKnows = false
	}
}

// Resync (G22) gives a Node child that just came up the mirror entries of
// the sessions it never saw, created while it was idle (no broadcast:
// their terminal_created went out from Go).
func (m *Manager) Resync() {
	m.resync.Lock()
	defer m.resync.Unlock()
	m.mu.Lock()
	var missed []*session
	for _, s := range m.order {
		if !s.nodeKnows {
			s.nodeKnows = true
			missed = append(missed, s)
		}
	}
	m.mu.Unlock()
	for _, s := range missed {
		ev := jsonx.NewObject()
		ev.Set("op", "created")
		ev.Set("sessionId", s.id)
		ev.Set("workspaceId", s.workspaceID)
		ev.Set("threadId", s.threadID)
		ev.Set("name", s.name)
		ev.Set("remote", s.remote)
		ev.Set("broadcast", false)
		m.notifyNode(ev)
	}
}
