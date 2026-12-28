package herdr

// One terminal drawn again and again over one connection, for a view that
// is open on it. Every draw is a watch-only attach, as Observe's is: what
// it sends first is the screen, and what follows is the program's output
// as it comes. Observe closes there; a CoreWatch leaves the attach open
// until the next draw, so the first byte of output says that the screen is
// no longer what was drawn. Nothing is asked of herdr-core while the
// terminal rests, and a change is known the moment it happens
// (postmortem 649).

import (
	"bytes"
	"encoding/binary"
	"io"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	// watchCredit: a screen's bytes are acknowledged this many at a time
	// (the core sends 256 KB before it waits).
	watchCredit = 64 * 1024
	// watchFlood: with this much output since the draw nothing more is
	// learned from reading on, so the attach is closed.
	watchFlood = 32 * 1024
	// watchNoEnd is how long a screen without the end marker is waited for.
	watchNoEnd = time.Second
	// watchNoMarker is the error's code then: Observe can still read it.
	watchNoMarker = "no_end_marker"
)

// CoreWatch is a terminal watched. Read is for one goroutine at a time;
// Close may come from any.
type CoreWatch struct {
	c       *CoreClient
	attach  []byte
	changed func()

	mu      sync.Mutex
	conn    io.ReadWriteCloser
	ready   bool // the core agreed to frames
	over    bool
	err     error
	channel uint32 // the open attach's, 0: none
	asked   bool   // an attach was sent and is not answered
	want    bool   // a Read waits
	answer  chan error

	screen     []byte // the draw's bytes
	cols, rows int
	credited   int
	drawn      bool // the draw is whole: what follows is output
	after      afterPaint
	live       int // bytes of output since the draw
}

// Watch watches terminal. changed runs (on the watch's goroutine, or in
// Read) whenever the terminal put something out after the last draw, and
// when the watch ended.
func (c *CoreClient) Watch(terminal string, changed func()) *CoreWatch {
	return &CoreWatch{c: c, attach: attachFrame(c, terminal, 80, 24, 0, true), changed: changed, answer: make(chan error, 1)}
}

// Read draws the terminal's screen. After an error the watch is of no more
// use, but for an answer of the core's own (the terminal ended).
func (w *CoreWatch) Read(timeout time.Duration) (CoreScreenRead, error) {
	w.mu.Lock()
	if w.over {
		err := w.err
		w.mu.Unlock()
		return CoreScreenRead{}, err
	}
	select {
	case <-w.answer:
	default:
	}
	w.want = true
	if w.conn == nil {
		w.mu.Unlock()
		conn, err := w.c.dial(IPCPath(w.c.Socket(), w.c.goos), timeout)
		w.mu.Lock()
		if err != nil {
			w.want = false
			w.mu.Unlock()
			return CoreScreenRead{}, unavailable(err.Error())
		}
		if w.over {
			w.mu.Unlock()
			conn.Close()
			return CoreScreenRead{}, w.err
		}
		w.conn = conn
		go w.run(conn)
		_, _ = conn.Write(w.c.helloLine())
	} else if w.ready {
		w.draw()
	}
	w.mu.Unlock()

	t := time.NewTimer(min(timeout, watchNoEnd))
	defer t.Stop()
	var err error
	select {
	case err = <-w.answer:
	case <-t.C:
		w.mu.Lock()
		err = &RPCError{Code: "timeout", Message: "reading the screen timed out"}
		if len(w.screen) > 0 && !w.drawn {
			err = &RPCError{Code: watchNoMarker, Message: "this herdr-core doesn't say where a screen ends"}
		}
		w.endLocked(err)
		w.mu.Unlock()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.want = false
	if err != nil {
		return CoreScreenRead{}, err
	}
	return CoreScreenRead{Data: jsonx.DecodeUTF8(w.screen), Cols: w.cols, Rows: w.rows}, nil
}

// draw attaches anew, and lets the attach before go. Holding mu.
func (w *CoreWatch) draw() {
	b := make([]byte, 0, frameHeader+len(w.attach))
	if w.channel != 0 {
		b = append(b, EncodeFrame(w.channel, FrameClose, nil)...)
		w.channel = 0
	}
	w.screen = w.screen[:0]
	w.cols, w.rows = 80, 24
	w.credited, w.live, w.drawn, w.after = 0, 0, false, afterPaint{}
	w.asked = true
	// A write that fails is the connection closing, which run hears of.
	_, _ = w.conn.Write(append(b, w.attach...))
}

// Close ends the watch.
func (w *CoreWatch) Close() { w.end(unavailable("the watch was closed")) }

func (w *CoreWatch) end(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.endLocked(err)
}

func (w *CoreWatch) endLocked(err error) {
	if w.over {
		return
	}
	w.over, w.err = true, err
	w.tell(err)
	if w.conn != nil {
		w.conn.Close()
	}
}

// tell answers the Read that waits. Holding mu.
func (w *CoreWatch) tell(err error) {
	if w.want {
		w.want = false
		w.answer <- err
	}
}

// run reads the connection until it closes.
func (w *CoreWatch) run(conn io.Reader) {
	buf := make([]byte, 16*1024)
	in := 0 // bytes in buf not yet taken
	for {
		if in == len(buf) {
			buf = append(buf, make([]byte, len(buf))...)
		}
		n, err := conn.Read(buf[in:])
		in += n
		w.mu.Lock()
		if w.over {
			w.mu.Unlock()
			return
		}
		used, news, ferr := w.feed(buf[:in])
		if ferr == nil && err != nil {
			ferr = closedMsg(err, "herdr-core closed the connection")
		}
		if ferr != nil {
			w.endLocked(ferr)
			news = true
		}
		w.mu.Unlock()
		if news {
			w.changed()
		}
		if ferr != nil {
			return
		}
		in = copy(buf, buf[used:in])
	}
}

// feed takes what came: how much of it is done with, and whether the
// terminal put something out since the draw. Holding mu.
func (w *CoreWatch) feed(b []byte) (used int, news bool, err error) {
	if !w.ready {
		nl := bytes.IndexByte(b, '\n')
		if nl < 0 {
			return 0, false, nil
		}
		v, perr := jsonx.Parse(b[:nl])
		if perr != nil {
			return 0, false, perr
		}
		reply := objOf(v)
		if reply == nil {
			reply = jsonx.NewObject()
		}
		if err := framedOK(reply); err != nil {
			return 0, false, err
		}
		used = nl + 1
		w.ready = true
		if w.want {
			w.draw()
		}
	}
	for len(b)-used >= frameHeader {
		n := int(binary.LittleEndian.Uint32(b[used+5:]))
		if len(b)-used-frameHeader < n {
			break
		}
		f := CoreFrame{Channel: binary.LittleEndian.Uint32(b[used:]), Type: b[used+4], Payload: b[used+frameHeader : used+frameHeader+n]}
		used += frameHeader + n
		if w.frame(f) {
			news = true
		}
	}
	return used, news, nil
}

func (w *CoreWatch) frame(f CoreFrame) (news bool) {
	if f.Channel == 0 {
		if !w.asked || f.Type != FrameData {
			return false
		}
		skip, channel, term, err := attachReply(f)
		if skip {
			return false
		}
		w.asked = false
		if err != nil {
			w.tell(err)
			return false
		}
		w.channel = uint32(channel)
		if n := jsonx.ToNumber(term.Val("cols")); n > 0 {
			w.cols = int(n)
		}
		if n := jsonx.ToNumber(term.Val("rows")); n > 0 {
			w.rows = int(n)
		}
		return false
	}
	if f.Channel != w.channel {
		return false // an attach let go of
	}
	if f.Type == FrameClose {
		// The terminal ended.
		w.channel = 0
		if !w.drawn {
			w.drawn = true
			w.tell(nil)
		}
		return true
	}
	if f.Type != FrameData {
		return false
	}
	if w.drawn {
		return w.output(f.Payload)
	}
	from := max(0, len(w.screen)-len(paintEnd))
	w.screen = append(w.screen, f.Payload...)
	if n := len(w.screen) - w.credited; n >= watchCredit {
		w.credited = len(w.screen)
		_, _ = w.conn.Write(creditFrame(float64(w.channel), n))
	}
	end := bytes.Index(w.screen[from:], paintEnd)
	if end < 0 {
		return false
	}
	end += from + len(paintEnd) + 1
	if len(w.screen) < end {
		return false
	}
	w.drawn = true
	rest := w.screen[end:]
	w.screen = w.screen[:end]
	w.tell(nil)
	return w.output(rest)
}

// output is bytes after the draw.
func (w *CoreWatch) output(b []byte) bool {
	if !w.after.output(b) {
		return false
	}
	w.live += len(b)
	if w.live > watchFlood && w.channel != 0 {
		_, _ = w.conn.Write(EncodeFrame(w.channel, FrameClose, nil))
		w.channel = 0
	}
	return true
}

// afterPaint tells output from the end of a draw: past its end marker the
// core still writes the status records it keeps for the terminal
// (`OSC 7501`), which change nothing on the screen. at is how far into
// one, or -1 once output came.
type afterPaint struct {
	at  int
	esc bool
}

const statusOpen = "\x1b]7501;"

func (a *afterPaint) output(b []byte) bool {
	for _, c := range b {
		switch {
		case a.at < 0:
			return true
		case a.at < len(statusOpen):
			if c != statusOpen[a.at] {
				a.at = -1
				return true
			}
			a.at++
		case c == 0x07 || a.esc && c == '\\':
			a.at, a.esc = 0, false
		default:
			a.esc = c == 0x1b
		}
	}
	return a.at < 0
}
