package iabchrome

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
)

// conn is a DevTools connection over the two pipes of
// --remote-debugging-pipe: JSON messages, each ended by a NUL byte. A pipe
// and not a port: a port would hand this browser, with every site it is
// signed in to, to any other user or page on the computer.
type conn struct {
	r io.ReadCloser
	w io.WriteCloser

	wmu sync.Mutex // one message at a time

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan reply
	err     error
	done    chan struct{}

	evMu sync.Mutex
	evs  []event
	evIn chan struct{} // one slot: "there are events"
}

type reply struct {
	result json.RawMessage
	err    error
}

type event struct {
	session, method string
	params          json.RawMessage
}

type message struct {
	ID        int64           `json:"id"`
	SessionID string          `json:"sessionId"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params"`
	Result    json.RawMessage `json:"result"`
	Error     *struct {
		Message string `json:"message"`
		Data    string `json:"data"`
	} `json:"error"`
}

var errGone = errors.New("the browser closed")

func newConn(r io.ReadCloser, w io.WriteCloser, on func(event)) *conn {
	c := &conn{r: r, w: w, pending: map[int64]chan reply{}, done: make(chan struct{}), evIn: make(chan struct{}, 1)}
	go c.read()
	go c.dispatch(on)
	return c
}

func (c *conn) read() {
	br := bufio.NewReaderSize(c.r, 64<<10)
	for {
		b, err := br.ReadBytes(0)
		if err != nil {
			c.fail(errGone)
			return
		}
		var m message
		if json.Unmarshal(b[:len(b)-1], &m) != nil {
			continue
		}
		if m.ID == 0 {
			c.evMu.Lock()
			c.evs = append(c.evs, event{m.SessionID, m.Method, m.Params})
			c.evMu.Unlock()
			select {
			case c.evIn <- struct{}{}:
			default:
			}
			continue
		}
		c.mu.Lock()
		ch := c.pending[m.ID]
		delete(c.pending, m.ID)
		c.mu.Unlock()
		if ch == nil {
			continue
		}
		rep := reply{result: m.Result}
		if m.Error != nil {
			msg := m.Error.Message
			if m.Error.Data != "" {
				msg += ": " + m.Error.Data
			}
			rep.err = errors.New(msg)
		}
		ch <- rep
	}
}

// dispatch hands the events over in order, away from the reader: a handler
// may ask the browser something and wait for the answer.
func (c *conn) dispatch(on func(event)) {
	for {
		select {
		case <-c.evIn:
		case <-c.done:
			return
		}
		for {
			c.evMu.Lock()
			evs := c.evs
			c.evs = nil
			c.evMu.Unlock()
			if len(evs) == 0 {
				break
			}
			for _, e := range evs {
				on(e)
			}
		}
	}
}

func (c *conn) fail(err error) {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	waiting := c.pending
	c.pending = map[int64]chan reply{}
	close(c.done)
	c.mu.Unlock()
	for _, ch := range waiting {
		ch <- reply{err: err}
	}
	_ = c.w.Close()
	_ = c.r.Close()
}

// start sends a command and gives the channel its answer comes on (one
// slot, so nobody has to read it).
func (c *conn) start(session, method string, params any) (int64, chan reply) {
	ch := make(chan reply, 1)
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		ch <- reply{err: err}
		return 0, ch
	}
	c.nextID++
	id := c.nextID
	c.pending[id] = ch
	c.mu.Unlock()
	msg := map[string]any{"id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if session != "" {
		msg["sessionId"] = session
	}
	b, err := json.Marshal(msg)
	if err == nil {
		c.wmu.Lock()
		_, err = c.w.Write(append(b, 0))
		c.wmu.Unlock()
	}
	if err != nil {
		c.forget(id)
		select {
		case ch <- reply{err: err}:
		default:
		}
	}
	return id, ch
}

func (c *conn) alive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err == nil
}

func (c *conn) forget(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func (c *conn) call(ctx context.Context, session, method string, params any) (json.RawMessage, error) {
	id, ch := c.start(session, method, params)
	select {
	case r := <-ch:
		return r.result, r.err
	case <-ctx.Done():
		c.forget(id)
		return nil, ctx.Err()
	}
}
