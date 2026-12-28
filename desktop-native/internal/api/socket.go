package api

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Event is one /ws/threads frame.
type Event struct {
	Type      string          `json:"type"`
	Data      json.RawMessage `json:"data"`
	Timestamp string          `json:"timestamp,omitempty"`
	// ThemeName is a /ws/settings theme_preview's top-level themeName.
	ThemeName json.RawMessage `json:"themeName,omitempty"`

	delta   *DeltaEvent // Read's
	message *Message
}

// ThreadID returns data.threadId ?? data.id.
func (e Event) ThreadID() string {
	if e.delta != nil {
		return e.delta.ThreadID
	}
	if e.message != nil && e.message.ThreadID != "" {
		return e.message.ThreadID
	}
	var d struct {
		ThreadID string `json:"threadId"`
		ID       string `json:"id"`
	}
	_ = json.Unmarshal(e.Data, &d)
	if d.ThreadID != "" {
		return d.ThreadID
	}
	return d.ID
}

// Socket keeps /ws/threads open with backoff (1s → 8s). OnEvent runs on the
// socket goroutine; OnConnect fires after every (re)connect so the caller can
// refetch (the server may drop streaming frames under backpressure).
type Socket struct {
	URL       string
	OnEvent   func(Event)
	OnConnect func()
	OnClose   func(error)

	mu     sync.Mutex
	conn   *websocket.Conn
	cancel context.CancelFunc
	kick   chan struct{}
	// sessions counts the connections made; Session reports the live one.
	sessions uint64

	running bool          // Run is at work
	up      chan struct{} // closed when the next connection is made
	line    chan struct{} // held by the SendWait whose turn it is
}

func (s *Socket) kickCh() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.kick == nil {
		s.kick = make(chan struct{}, 1)
	}
	return s.kick
}

// Kick wakes a disconnected socket out of its reconnect backoff immediately
// (and closes a wedged connection so the next dial runs at once).
func (s *Socket) Kick() {
	s.mu.Lock()
	c := s.conn
	s.mu.Unlock()
	if c != nil {
		c.CloseNow()
	}
	s.wake()
}

// wake ends the wait before the next dial.
func (s *Socket) wake() {
	select {
	case s.kickCh() <- struct{}{}:
	default:
	}
}

// Session is the live connection's number (0 while down). A frame written
// on a connection that is still up has reached the server: one that sees a
// later number went through a reconnect, where it may have been lost.
func (s *Socket) Session() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == nil {
		return 0
	}
	return s.sessions
}

// Run connects until ctx is done.
func (s *Socket) Run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.cancel, s.running = cancel, true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
	}()
	kick := s.kickCh()
	backoff := time.Second
	for ctx.Err() == nil {
		err := s.session(ctx)
		if s.OnClose != nil {
			s.OnClose(err)
		}
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-kick:
			backoff = time.Second
			continue
		case <-time.After(backoff):
		}
		if backoff < 8*time.Second {
			backoff *= 2
		}
	}
}

func (s *Socket) session(ctx context.Context) error {
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	c, _, err := websocket.Dial(dctx, s.URL, nil)
	cancel()
	if err != nil {
		return err
	}
	c.SetReadLimit(64 << 20)
	s.mu.Lock()
	s.conn = c
	s.sessions++
	if s.up != nil {
		close(s.up)
		s.up = nil
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.conn = nil
		s.mu.Unlock()
		c.CloseNow()
	}()
	if s.OnConnect != nil {
		s.OnConnect()
	}
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			return err
		}
		var ev Event
		if json.Unmarshal(data, &ev) != nil || ev.Type == "" {
			continue
		}
		if s.OnEvent != nil {
			s.OnEvent(ev)
		}
	}
}

// ErrNotConnected is returned by Send while the socket is down.
var ErrNotConnected = &Error{Status: 0, Message: "thread socket not connected"}

// Send writes {"type": typ, "data": data}.
func (s *Socket) Send(ctx context.Context, typ string, data any) error {
	if Gb1OnSend != nil {
		Gb1OnSend(s, typ, data)
	}
	b, err := json.Marshal(map[string]any{"type": typ, "data": data})
	if err != nil {
		return err
	}
	return s.write(ctx, b)
}

// write puts one frame on the live connection.
func (s *Socket) write(ctx context.Context, b []byte) error {
	s.mu.Lock()
	c := s.conn
	s.mu.Unlock()
	if c == nil {
		return ErrNotConnected
	}
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return c.Write(wctx, websocket.MessageText, b)
}

// SendWaitFor is how long SendWait waits for a connection: the server ending
// and starting again takes a few seconds, half a minute at the worst (a var
// for tests).
var SendWaitFor = 30 * time.Second

// ErrTakenBack is SendWait's answer for a message taken back while it waited.
var ErrTakenBack = &Error{Status: 0, Message: "message taken back"}

// SendWait is Send for a person's own message: while the socket is down it
// waits for the next connection, redialing every second meanwhile, instead of
// failing at once, and a write that fails goes out once more on the next
// connection. Messages leave in the order they came. Closing back (nil for
// never) takes the message back while it waits. A socket nobody runs fails
// as Send does.
func (s *Socket) SendWait(ctx context.Context, back <-chan struct{}, typ string, data any) error {
	b, err := json.Marshal(map[string]any{"type": typ, "data": data})
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.line == nil {
		s.line = make(chan struct{}, 1)
	}
	line := s.line
	s.mu.Unlock()
	wait, cancel := context.WithTimeout(ctx, SendWaitFor)
	defer cancel()
	select {
	case line <- struct{}{}:
		defer func() { <-line }()
	case <-back:
		return ErrTakenBack
	case <-wait.Done():
		return ErrNotConnected
	}
	if Gb1OnSend != nil {
		Gb1OnSend(s, typ, data)
	}
	lost := uint64(0) // the connection a write failed on
	for {
		if err := s.waitUp(wait, back, lost); err != nil {
			return err
		}
		n := s.Session()
		err := s.write(ctx, b)
		switch {
		case err == nil || ctx.Err() != nil:
			return err
		case err == ErrNotConnected:
			if !s.isRunning() {
				return err
			}
			continue // it dropped just now
		case lost != 0:
			return err
		}
		lost = n
		s.drop(n)
	}
}

// drop ends connection n, if it is still the live one.
func (s *Socket) drop(n uint64) {
	s.mu.Lock()
	c := s.conn
	if s.sessions != n {
		c = nil
	}
	s.mu.Unlock()
	if c != nil {
		c.CloseNow()
	}
}

func (s *Socket) isRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// waitUp waits for a connection other than lost.
func (s *Socket) waitUp(ctx context.Context, back <-chan struct{}, lost uint64) error {
	for {
		select {
		case <-back:
			return ErrTakenBack
		default:
		}
		up := s.nextUp(lost)
		if up == nil {
			return nil
		}
		s.wake()
		select {
		case <-up:
		case <-time.After(time.Second):
		case <-back:
			return ErrTakenBack
		case <-ctx.Done():
			return ErrNotConnected
		}
	}
}

// nextUp is closed when the socket connects; nil when it is connected
// already (on another connection than lost), or nobody runs it.
func (s *Socket) nextUp(lost uint64) <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != nil && s.sessions != lost || !s.running {
		return nil
	}
	if s.up == nil {
		s.up = make(chan struct{})
	}
	return s.up
}

// WaitLater waits up to d for a connection later than number n (Session) and
// reports whether there is one.
func (s *Socket) WaitLater(ctx context.Context, n uint64, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		if now := s.Session(); now != 0 && now != n {
			return true
		}
		// nil: nobody runs it, or it connected just now (the next look sees it).
		up := s.nextUp(n)
		if up == nil && s.isRunning() {
			continue
		}
		select {
		case <-up:
		case <-t.C:
			return false
		case <-ctx.Done():
			return false
		}
	}
}

// SendRaw writes v as is (frames whose fields are not under "data").
func (s *Socket) SendRaw(ctx context.Context, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.write(ctx, b)
}

// Close stops the socket.
func (s *Socket) Close() {
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
}
