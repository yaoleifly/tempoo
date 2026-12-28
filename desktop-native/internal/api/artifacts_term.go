package api

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// ArtTermMsg is one /ws/terminal/:id frame from the server:
// terminal_output {data}, terminal_exit {exitCode}, terminal_killed,
// terminal_resize {cols, rows} or error {error}.
type ArtTermMsg struct {
	Type     string `json:"type"`
	Data     string `json:"data,omitempty"`
	ExitCode int    `json:"exitCode,omitempty"`
	Cols     int    `json:"cols,omitempty"`
	Rows     int    `json:"rows,omitempty"`
	Error    string `json:"error,omitempty"`

	// Pty, in the first terminal_resize, is "conpty" where Windows' console
	// draws the terminal. A terminal_output with a grid is history written
	// at that grid.
	Pty string `json:"pty,omitempty"`
}

// ArtTermConn is one terminal session's socket. Its callbacks run on the
// socket's goroutine.
type ArtTermConn struct {
	mu     sync.Mutex
	conn   *websocket.Conn
	cancel context.CancelFunc
	queue  [][]byte      // writes not yet sent, in order
	kick   chan struct{} // wakes the writer
	closed bool
}

// ArtTerminalDial connects to /ws/terminal/:id in the background: onOpen
// runs once it is open, onMsg for every frame and onClose when it ends
// (not after Close).
func (c *Client) ArtTerminalDial(ctx context.Context, id string, onOpen func(), onMsg func(ArtTermMsg), onClose func(error)) *ArtTermConn {
	ctx, cancel := context.WithCancel(ctx)
	t := &ArtTermConn{cancel: cancel, kick: make(chan struct{}, 1)}
	u := c.ArtTerminalWSURL(id)
	go func() {
		err := t.run(ctx, u, onOpen, onMsg)
		t.mu.Lock()
		closed := t.closed
		t.closed = true
		t.mu.Unlock()
		if !closed && onClose != nil {
			onClose(err)
		}
	}()
	return t
}

func (t *ArtTermConn) run(ctx context.Context, u string, onOpen func(), onMsg func(ArtTermMsg)) error {
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	c, _, err := websocket.Dial(dctx, u, nil)
	cancel()
	if err != nil {
		return err
	}
	c.SetReadLimit(64 << 20)
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		c.CloseNow()
		return nil
	}
	t.conn = c
	t.mu.Unlock()
	defer c.CloseNow()
	go t.writer(ctx, c)
	t.wake()
	if onOpen != nil {
		onOpen()
	}
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			return err
		}
		var m ArtTermMsg
		if json.Unmarshal(data, &m) != nil || m.Type == "" {
			continue
		}
		if onMsg != nil {
			onMsg(m)
		}
	}
}

// writer sends the queue in order, so keystrokes never reorder.
func (t *ArtTermConn) writer(ctx context.Context, c *websocket.Conn) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.kick:
		}
		for {
			t.mu.Lock()
			q := t.queue
			t.queue = nil
			t.mu.Unlock()
			if len(q) == 0 {
				break
			}
			for _, b := range q {
				wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				err := c.Write(wctx, websocket.MessageText, b)
				cancel()
				if err != nil {
					return
				}
			}
		}
	}
}

func (t *ArtTermConn) wake() {
	select {
	case t.kick <- struct{}{}:
	default:
	}
}

// send writes v as JSON, or queues it until the socket opens.
func (t *ArtTermConn) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	t.mu.Lock()
	if !t.closed {
		t.queue = append(t.queue, b)
	}
	t.mu.Unlock()
	t.wake()
	return nil
}

// Input sends {"type":"input","data":data}.
func (t *ArtTermConn) Input(data string) error {
	return t.send(map[string]any{"type": "input", "data": data})
}

// Resize sends {"type":"resize","cols":cols,"rows":rows}.
func (t *ArtTermConn) Resize(cols, rows int) error {
	return t.send(map[string]any{"type": "resize", "cols": cols, "rows": rows})
}

// Close ends the socket without calling onClose.
func (t *ArtTermConn) Close() {
	t.mu.Lock()
	t.closed = true
	c := t.conn
	t.mu.Unlock()
	t.cancel()
	if c != nil {
		c.Close(websocket.StatusNormalClosure, "")
	}
}
