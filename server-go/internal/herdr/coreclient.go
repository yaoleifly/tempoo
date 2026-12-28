package herdr

// G72 (PLAN.md): core-client.ts HerdrCoreClient in Go. herdr-core's socket
// API, which the new Herdr.app runs on (`hc`): JSON-RPC 2.0, one message
// per line, or binary frames after `hello` asks for them. Like the old
// herdr client, every call dials afresh and an event subscription keeps
// its connection open. coreclient_test.go ports core.test.ts' client tests
// against a fake core that speaks both.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// A frame: channel (u32 LE), type, payload length (u32 LE), payload.
const (
	FrameData   = 0
	FrameCredit = 1
	FrameClose  = 2
	FrameResize = 3
	frameHeader = 9
	coreMaxLine = 64 * 1024 * 1024
	// paintCap is how long a redraw without the end marker may run once it has started.
	paintCap = 150 * time.Millisecond
	// paintQuiet: a redraw without the marker is one write; what follows
	// this closely is the program drawing on.
	paintQuiet = 15 * time.Millisecond
	// With history above it the redraw is many writes, sent as fast as the
	// credit for them comes back.
	historyCap   = 2 * time.Second
	historyQuiet = 120 * time.Millisecond
)

// paintEnd is what herdr-core writes right after an attach's redraw (its
// win32-input-mode report, `h` or `l`).
var paintEnd = []byte("\x1b[?9001")

// CoreFrame is one frame off herdr-core's framed stream.
type CoreFrame struct {
	Channel uint32
	Type    byte
	Payload []byte
}

// EncodeFrame is encodeFrame.
func EncodeFrame(channel uint32, typ byte, payload []byte) []byte {
	b := make([]byte, frameHeader+len(payload))
	binary.LittleEndian.PutUint32(b, channel)
	b[4] = typ
	binary.LittleEndian.PutUint32(b[5:], uint32(len(payload)))
	copy(b[frameHeader:], payload)
	return b
}

// DecodeFrames is decodeFrames: whole frames split off the front of buf;
// the rest waits for more bytes.
func DecodeFrames(buf []byte) (frames []CoreFrame, rest []byte) {
	at := 0
	for len(buf)-at >= frameHeader {
		n := int(binary.LittleEndian.Uint32(buf[at+5:]))
		if len(buf)-at-frameHeader < n {
			break
		}
		frames = append(frames, CoreFrame{
			Channel: binary.LittleEndian.Uint32(buf[at:]),
			Type:    buf[at+4],
			Payload: buf[at+frameHeader : at+frameHeader+n],
		})
		at += frameHeader + n
	}
	return frames, buf[at:]
}

// coreRPCError is rpcError: herdr-core's error as a HerdrRpcError, its
// kind the code.
func coreRPCError(e any) *RPCError {
	code, msg, hint := "error", "herdr-core error", ""
	if o := objOf(e); o != nil {
		if s, ok := o.Val("message").(string); ok {
			msg = s
		}
		if d := objOf(o.Val("data")); d != nil {
			if s, ok := d.Val("kind").(string); ok {
				code = s
			}
			hint, _ = strAt(d, "hint")
		}
	}
	return &RPCError{Code: code, Message: msg, Hint: hint}
}

func unavailable(msg string) *RPCError { return &RPCError{Code: "herdr_unavailable", Message: msg} }

// CoreClient is HerdrCoreClient.
type CoreClient struct {
	sockets func() []string
	goos    string
	dial    func(socket string, timeout time.Duration) (io.ReadWriteCloser, error)
	seq     atomic.Int64
	mu      sync.Mutex
	socket  string
	// sizes: each method's last answer size, so the next read's buffer is
	// made that big at once instead of doubling up to it.
	sizes map[string]int
}

// NewCoreClient is new HerdrCoreClient(sockets); fallback is the first of
// herdrCoreSocketCandidates([process.env]) for no candidates.
func NewCoreClient(sockets func() []string, fallback string) *CoreClient {
	c := &CoreClient{sockets: sockets, goos: runtime.GOOS, dial: ipcDial}
	if l := sockets(); len(l) > 0 {
		c.socket = l[0]
	} else {
		c.socket = fallback
	}
	return c
}

// Socket is the socket in use: the first candidate herdr-core answered on.
func (c *CoreClient) Socket() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.socket
}

func (c *CoreClient) SetSocket(s string) {
	c.mu.Lock()
	c.socket = s
	c.mu.Unlock()
}

func (c *CoreClient) Sockets() []string { return c.sockets() }

func (c *CoreClient) request(id any, method string, params any) []byte {
	if params == nil {
		params = jsonx.NewObject()
	}
	o := jsonx.NewRecord(4)
	o.Set("jsonrpc", "2.0")
	o.Set("id", id)
	o.Set("method", method)
	o.Set("params", params)
	return []byte(jsonx.MarshalString(o))
}

// coreEvent is what a connection's reader passes on, in order: bytes, then
// the end (io.EOF for a close, else the error).
type coreEvent struct {
	b   []byte
	err error
}

// coreConn dials and reads on its own goroutine until stop closes.
func (c *CoreClient) open(timeout time.Duration, stop <-chan struct{}) (io.ReadWriteCloser, <-chan coreEvent, error) {
	conn, err := c.dial(IPCPath(c.Socket(), c.goos), timeout)
	if err != nil {
		return nil, nil, err
	}
	ch := make(chan coreEvent, 16)
	go func() {
		buf := make([]byte, 64*1024)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				select {
				case ch <- coreEvent{b: append([]byte(nil), buf[:n]...)}:
				case <-stop:
					return
				}
			}
			if err != nil {
				select {
				case ch <- coreEvent{err: err}:
				case <-stop:
				}
				return
			}
		}
	}()
	return conn, ch, nil
}

func closedMsg(err error, msg string) *RPCError {
	if errors.Is(err, io.EOF) {
		return unavailable(msg)
	}
	return unavailable(err.Error())
}

// Call is call(method, params, timeoutMs): one request, one answer;
// `timeout` bounds the whole exchange.
func (c *CoreClient) Call(method string, params any, timeout time.Duration) (any, error) {
	return c.callWith(method, params, timeout, jsonx.Parse)
}

// callWith is Call with its answer's line parsed by parse, which must not
// keep the line.
func (c *CoreClient) callWith(method string, params any, timeout time.Duration, parse func(line []byte) (any, error)) (any, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	type dialed struct {
		conn io.ReadWriteCloser
		err  error
	}
	dc := make(chan dialed, 1)
	go func() {
		conn, err := c.dial(IPCPath(c.Socket(), c.goos), timeout)
		dc <- dialed{conn, err}
	}()
	timedOut := &RPCError{Code: "timeout", Message: method + " timed out"}
	var d dialed
	select {
	case d = <-dc:
	case <-deadline.C:
		go func() {
			if d := <-dc; d.conn != nil {
				d.conn.Close()
			}
		}()
		return nil, timedOut
	}
	if d.err != nil {
		return nil, unavailable(d.err.Error())
	}
	defer d.conn.Close()
	if _, err := d.conn.Write(append(c.request(float64(c.seq.Add(1)), method, params), '\n')); err != nil {
		return nil, unavailable(err.Error())
	}
	answer := make(chan callAnswer, 1)
	go readCallLine(d.conn, answer, c.answerSize(method))
	take := func(a callAnswer) (any, error) {
		if a.buf != nil {
			defer putCallBuf(a.buf)
		}
		if a.err != nil {
			return nil, a.err
		}
		c.noteAnswerSize(method, len(a.line))
		v, err := parse(a.line)
		if err != nil {
			return nil, err
		}
		if v == nil {
			return nil, errors.New("Cannot read properties of null (reading 'error')")
		}
		resp := objOf(v)
		if resp == nil {
			return nil, nil
		}
		if e := resp.Val("error"); jsonx.Truthy(e) {
			return nil, coreRPCError(e)
		}
		return resp.Val("result"), nil
	}
	select {
	case a := <-answer:
		return take(a)
	case <-deadline.C:
		// An answer already in hand is read before this gives up.
		select {
		case a := <-answer:
			return take(a)
		default:
		}
		return nil, timedOut
	}
}

// callAnswer is what readCallLine found: the answer's line (in buf, which
// goes back to callBufs once it is parsed; Parse copies what it keeps),
// or why there is none.
type callAnswer struct {
	line []byte
	buf  *[]byte
	err  error
}

// callBufs are Call's read buffers. herdr-core's terminal list is a few
// hundred KB at HQ's scale and was read in 64 KB chunks, each copied, then
// appended to a growing buffer: three times its size allocated per read.
//
// Two pools: in one, a terminal list drew a small call's 64 KB, put it back and
// made a big buffer of its own, and a small call then held that. The big ones
// piled up, ~20 of 340 KB with one in use (postmortem 680).
var callBufs, callBigBufs sync.Pool

const (
	// callBufSmall is the buffer of a call whose answer isn't known to be bigger.
	callBufSmall = 64 << 10
	// callBufKeep is the biggest buffer put back for the next call.
	callBufKeep = 4 << 20
)

// getCallBuf is an empty buffer with room for size, or a small one when size is
// more than is kept: that answer grows its own.
func getCallBuf(size int) *[]byte {
	pool, room := &callBufs, callBufSmall
	if size > callBufSmall && size <= callBufKeep {
		pool, room = &callBigBufs, size
	}
	if bp, _ := pool.Get().(*[]byte); bp != nil && cap(*bp) >= room {
		return bp
	}
	b := make([]byte, 0, room)
	return &b
}

func putCallBuf(bp *[]byte) {
	n := cap(*bp)
	*bp = (*bp)[:0]
	switch {
	case n > callBufKeep:
	case n > callBufSmall:
		callBigBufs.Put(bp)
	default:
		callBufs.Put(bp)
	}
}

// answerSize is room for method's next answer: its last one's size and an
// eighth more, 0 for a method not answered yet.
func (c *CoreClient) answerSize(method string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.sizes[method]
	return n + n/8
}

func (c *CoreClient) noteAnswerSize(method string, n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sizes == nil {
		c.sizes = map[string]int{}
	}
	c.sizes[method] = n + 1 // and its newline
}

// readCallLine reads conn into one buffer until its first line ends, the
// answer grows past coreMaxLine or the connection ends, and says which on
// out (room for one: it never blocks, and stops when Call closes conn).
func readCallLine(conn io.Reader, out chan<- callAnswer, size int) {
	bp := getCallBuf(size)
	b := *bp
	for {
		if len(b) == cap(b) {
			b = append(b, 0)[:len(b)]
		}
		n, err := conn.Read(b[len(b):cap(b)])
		if n > 0 {
			from := len(b)
			b = b[:from+n]
			*bp = b
			if len(b) > coreMaxLine {
				out <- callAnswer{buf: bp, err: &RPCError{Code: "too_large", Message: "herdr-core answer too large"}}
				return
			}
			if nl := bytes.IndexByte(b[from:], '\n'); nl >= 0 {
				out <- callAnswer{line: b[:from+nl], buf: bp}
				return
			}
		}
		if err != nil {
			out <- callAnswer{buf: bp, err: closedMsg(err, "herdr-core closed the connection")}
			return
		}
	}
}

// Subscribe is subscribe: onEvent for every fact change (a terminal
// created, its status, title or labels, a doc written) until the returned
// function is called or the connection drops (onClose), with the event's
// params. The snapshot that opens the stream and the heartbeats are not
// events.
func (c *CoreClient) Subscribe(onEvent func(kind string, params *jsonx.Object), onClose func(error)) func() {
	stop := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	var conn io.ReadWriteCloser
	closed := false
	finish := func(err error, tell bool) {
		mu.Lock()
		if closed {
			mu.Unlock()
			return
		}
		closed = true
		once.Do(func() { close(stop) })
		if conn != nil {
			conn.Close()
		}
		mu.Unlock()
		if tell {
			onClose(err)
		}
	}
	line := append(c.request(float64(c.seq.Add(1)), "events.subscribe", nil), '\n')
	go func() {
		cn, ev, err := c.open(5*time.Second, stop)
		if err != nil {
			finish(err, true)
			return
		}
		mu.Lock()
		if closed {
			mu.Unlock()
			cn.Close()
			return
		}
		conn = cn
		mu.Unlock()
		if _, err := cn.Write(line); err != nil {
			finish(err, true)
			return
		}
		var buf []byte
		first := true
		for {
			var e coreEvent
			select {
			case e = <-ev:
			case <-stop:
				return
			}
			if e.err != nil {
				if errors.Is(e.err, io.EOF) {
					finish(errors.New("herdr-core closed the event stream"), true)
				} else {
					finish(e.err, true)
				}
				return
			}
			buf = append(buf, e.b...)
			for {
				nl := bytes.IndexByte(buf, '\n')
				if nl < 0 {
					break
				}
				l := buf[:nl]
				buf = buf[nl+1:]
				v, perr := jsonx.Parse(l)
				if perr != nil {
					continue // a malformed line is skipped
				}
				msg := objOf(v)
				if first {
					first = false
					if msg != nil && jsonx.Truthy(msg.Val("error")) {
						finish(coreRPCError(msg.Val("error")), true)
						return
					}
					continue
				}
				if msg == nil {
					continue
				}
				params := objOf(msg.Val("params"))
				kind, isStr := "", false
				if params != nil {
					kind, isStr = params.Val("type").(string)
				}
				if !isStr {
					kind, _ = msg.Val("method").(string)
				}
				if kind != "" && kind != "heartbeat" {
					mu.Lock()
					gone := closed
					mu.Unlock()
					if gone {
						return
					}
					onEvent(kind, params)
				}
			}
			if len(buf) > coreMaxLine {
				finish(errors.New("event line too large"), true)
				return
			}
		}
	}()
	return func() { finish(nil, false) }
}

// framedHello is a framed connection's start: the hello line, then frames.
type framedHello struct {
	done   bool
	lines  []byte
	frames []byte
}

// feed takes bytes off the connection. Until hello's answer is whole it
// collects the line; then it reports the answer (reply, or err for a
// malformed line) once, and every whole frame from there on.
func (h *framedHello) feed(b []byte) (reply *jsonx.Object, answered bool, err error, frames []CoreFrame) {
	if !h.done {
		h.lines = append(h.lines, b...)
		nl := bytes.IndexByte(h.lines, '\n')
		if nl < 0 {
			return nil, false, nil, nil
		}
		h.done = true
		v, perr := jsonx.Parse(h.lines[:nl])
		h.frames = append([]byte(nil), h.lines[nl+1:]...)
		h.lines = nil
		if perr != nil {
			return nil, true, perr, nil
		}
		reply = objOf(v)
		if reply == nil {
			reply = jsonx.NewObject()
		}
		answered = true
	} else {
		h.frames = append(h.frames, b...)
	}
	frames, rest := DecodeFrames(h.frames)
	h.frames = append([]byte(nil), rest...)
	return reply, answered, nil, frames
}

// framedOK: hello's answer agrees to frames; else the error to give.
func framedOK(reply *jsonx.Object) error {
	if e := reply.Val("error"); jsonx.Truthy(e) {
		return coreRPCError(e)
	}
	if r := objOf(reply.Val("result")); r == nil || !jsonx.Truthy(r.Val("framed")) {
		if e := reply.Val("error"); e != nil {
			return coreRPCError(e)
		}
		m := jsonx.NewObject()
		m.Set("message", "herdr-core would not frame")
		return coreRPCError(m)
	}
	return nil
}

func (c *CoreClient) helloLine() []byte {
	p := jsonx.NewRecord(2)
	p.Set("framed", true)
	p.Set("generation", float64(1))
	return append(c.request(float64(0), "hello", p), '\n')
}

func attachFrame(c *CoreClient, terminal string, cols, rows, history int, observe bool) []byte {
	p := jsonx.NewRecord(5)
	p.Set("terminal", terminal)
	p.Set("cols", float64(cols))
	p.Set("rows", float64(rows))
	p.Set("history", float64(history))
	p.Set("observe", observe)
	return EncodeFrame(0, FrameData, c.request(float64(1), "terminal.attach", p))
}

// creditFrame tells the core n bytes of channel were read, so it sends on.
func creditFrame(channel float64, n int) []byte {
	credit := make([]byte, 4)
	binary.LittleEndian.PutUint32(credit, uint32(n))
	return EncodeFrame(uint32(channel), FrameCredit, credit)
}

// attachReply reads a frame on channel 0: skip (not the attach's answer),
// or the channel it gave and the terminal, or an error.
func attachReply(f CoreFrame) (skip bool, channel float64, term *jsonx.Object, err error) {
	v, perr := jsonx.Parse(f.Payload)
	if perr != nil {
		return false, 0, nil, perr
	}
	reply := objOf(v)
	if id, ok := reply.Val("id").(float64); reply == nil || !ok || id != 1 {
		return true, 0, nil, nil
	}
	if e := reply.Val("error"); jsonx.Truthy(e) {
		return false, 0, nil, coreRPCError(e)
	}
	res := objOf(reply.Val("result"))
	if res != nil {
		channel = jsonx.ToNumber(res.Val("channel"))
		term = objOf(res.Val("terminal"))
	}
	if channel == 0 || math.IsNaN(channel) || res == nil {
		return false, 0, nil, &RPCError{Code: "error", Message: "herdr-core gave no channel"}
	}
	return false, channel, term, nil
}

// CoreScreenRead is observe's answer: the screen's bytes as drawn and the
// terminal's size.
type CoreScreenRead struct {
	Data       string
	Cols, Rows int
}

// Observe is observe(terminal, history, timeoutMs): the terminal's screen
// as it is drawn, colors and all: what a watch-only attach sends first
// (the screen redrawn, with `history` lines of scrollback above it), and
// the terminal's size. terminal.read gives the text alone.
func (c *CoreClient) Observe(terminal string, history int, timeout time.Duration) (CoreScreenRead, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	stop := make(chan struct{})
	defer close(stop)
	conn, ev, err := c.open(timeout, stop)
	if err != nil {
		return CoreScreenRead{}, unavailable(err.Error())
	}
	defer conn.Close()
	var channel float64
	size := CoreScreenRead{Cols: 80, Rows: 24}
	var screen []byte
	pushed := 0
	quietFor, capFor := paintQuiet, paintCap
	if history > 0 {
		quietFor, capFor = historyQuiet, historyCap
	}
	var quiet, capT <-chan time.Time
	var quietTimer, capTimer *time.Timer
	defer func() {
		if quietTimer != nil {
			quietTimer.Stop()
		}
		if capTimer != nil {
			capTimer.Stop()
		}
	}()
	finish := func(err error) (CoreScreenRead, error) {
		if channel != 0 {
			conn.Write(EncodeFrame(uint32(channel), FrameClose, nil))
		}
		if err != nil {
			return CoreScreenRead{}, err
		}
		size.Data = jsonx.DecodeUTF8(screen)
		return size, nil
	}
	if _, err := conn.Write(c.helloLine()); err != nil {
		return CoreScreenRead{}, unavailable(err.Error())
	}
	stage := "hello"
	var h framedHello
	for {
		select {
		case <-deadline.C:
			if pushed > 0 {
				return finish(nil)
			}
			return finish(&RPCError{Code: "timeout", Message: "reading the screen timed out"})
		case <-quiet:
			return finish(nil)
		case <-capT:
			return finish(nil)
		case e := <-ev:
			if e.err != nil {
				if !errors.Is(e.err, io.EOF) {
					return finish(unavailable(e.err.Error()))
				}
				if pushed > 0 {
					return finish(nil)
				}
				return finish(unavailable("herdr-core closed the connection"))
			}
			reply, answered, perr, frames := h.feed(e.b)
			if perr != nil {
				return finish(perr)
			}
			if answered {
				if err := framedOK(reply); err != nil {
					return finish(err)
				}
				stage = "attach"
				// Watch only: never types or resizes, so the size asked for doesn't matter.
				if _, err := conn.Write(attachFrame(c, terminal, 80, 24, history, true)); err != nil {
					return finish(unavailable(err.Error()))
				}
			}
			for _, f := range frames {
				if stage == "attach" && f.Channel == 0 && f.Type == FrameData {
					skip, ch, t, err := attachReply(f)
					if skip {
						continue
					}
					if err != nil {
						return finish(err)
					}
					channel = ch
					if t != nil {
						if n := jsonx.ToNumber(t.Val("cols")); n > 0 {
							size.Cols = int(n)
						}
						if n := jsonx.ToNumber(t.Val("rows")); n > 0 {
							size.Rows = int(n)
						}
					}
					stage = "screen"
				} else if stage == "screen" && float64(f.Channel) == channel {
					if f.Type == FrameClose {
						return finish(nil)
					}
					if f.Type != FrameData {
						continue
					}
					before := len(screen)
					screen = append(screen, f.Payload...)
					pushed++
					// The core sends 256 KB and then waits for credit: without
					// it a long history stopped there, its newest lines missing.
					if len(f.Payload) > 0 {
						conn.Write(creditFrame(channel, len(f.Payload)))
					}
					// herdr-core ends the redraw with a ?9001 mode report;
					// what comes after it is the program drawing on, so stop
					// there rather than wait for it to go quiet.
					from := max(0, before-len(paintEnd))
					if end := bytes.Index(screen[from:], paintEnd); end >= 0 {
						end += from
						if len(screen) > end+len(paintEnd) {
							screen = screen[:end+len(paintEnd)+1]
							return finish(nil)
						}
					}
					// Cores without the marker: the redraw is one write;
					// whatever follows closely is the program drawing on.
					if quietTimer != nil {
						quietTimer.Stop()
					}
					quietTimer = time.NewTimer(quietFor)
					quiet = quietTimer.C
					if capTimer == nil {
						capTimer = time.NewTimer(capFor)
						capT = capTimer.C
					}
				}
			}
		}
	}
}

// Type is type(terminal, data, size, timeoutMs): data typed into a
// terminal as a person at a keyboard would (raw bytes, no Enter added, any
// script). hc's own terminal.send always presses Enter and terminal.keys
// takes key names only, so this attaches for a moment at the terminal's
// own size (so nothing resizes) and writes on the stream.
func (c *CoreClient) Type(terminal, data string, cols, rows int, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	stop := make(chan struct{})
	defer close(stop)
	conn, ev, err := c.open(timeout, stop)
	if err != nil {
		return unavailable(err.Error())
	}
	defer conn.Close()
	if _, err := conn.Write(c.helloLine()); err != nil {
		return unavailable(err.Error())
	}
	stage := "hello"
	var channel float64
	var h framedHello
	for {
		select {
		case <-deadline.C:
			if stage == "closing" {
				return nil
			}
			return &RPCError{Code: "timeout", Message: "typing into the terminal timed out"}
		case e := <-ev:
			if e.err != nil {
				// An error is an error even once closing; a close then is the end.
				if !errors.Is(e.err, io.EOF) {
					return unavailable(e.err.Error())
				}
				if stage == "closing" {
					return nil
				}
				return unavailable("herdr-core closed the connection")
			}
			reply, answered, perr, frames := h.feed(e.b)
			if perr != nil {
				return perr
			}
			if answered {
				if err := framedOK(reply); err != nil {
					return err
				}
				stage = "attach"
				if _, err := conn.Write(attachFrame(c, terminal, cols, rows, 0, false)); err != nil {
					return unavailable(err.Error())
				}
			}
			for _, f := range frames {
				if stage == "attach" && f.Channel == 0 && f.Type == FrameData {
					skip, ch, _, err := attachReply(f)
					if skip {
						continue
					}
					if err != nil {
						return err
					}
					channel = ch
					stage = "closing"
					conn.Write(EncodeFrame(uint32(channel), FrameData, []byte(data)))
					conn.Write(EncodeFrame(uint32(channel), FrameClose, nil))
				} else if stage == "closing" && float64(f.Channel) == channel && f.Type == FrameClose {
					return nil
				}
			}
		}
	}
}

// CoreHold is HerdrCoreHold: a terminal held at a viewer's size.
type CoreHold struct {
	mu      sync.Mutex
	stage   string
	conn    io.ReadWriteCloser
	channel float64
	want    [2]int
	sent    [2]int
	stop    chan struct{}
	onEnd   func(error)
}

func (h *CoreHold) resizeFrame() []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint16(b, uint16(h.want[0]))
	binary.LittleEndian.PutUint16(b[2:], uint16(h.want[1]))
	h.sent = h.want
	return EncodeFrame(uint32(h.channel), FrameResize, b)
}

// end is end(err, tell); h.mu is held, and released.
func (h *CoreHold) end(err error, tell bool) {
	if h.stage == "over" {
		h.mu.Unlock()
		return
	}
	h.stage = "over"
	close(h.stop)
	conn := h.conn
	if tell {
		if conn != nil {
			conn.Close()
		}
		h.mu.Unlock()
		h.onEnd(err)
		return
	}
	if conn != nil {
		if h.channel != 0 {
			conn.Write(EncodeFrame(uint32(h.channel), FrameClose, nil))
		}
		if cw, ok := conn.(interface{ CloseWrite() error }); ok {
			cw.CloseWrite()
		}
		time.AfterFunc(time.Second, func() { conn.Close() })
	}
	h.mu.Unlock()
}

// Resize changes the size and claims it back from another viewer.
func (h *CoreHold) Resize(cols, rows int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stage == "over" {
		return
	}
	h.want = [2]int{cols, rows}
	// Sent even when unchanged: a resize makes this the active viewer again.
	if h.stage == "held" {
		h.conn.Write(h.resizeFrame())
	}
}

// Close lets go: the terminal goes back to the size of the viewer before.
func (h *CoreHold) Close() {
	h.mu.Lock()
	h.end(nil, false)
}

// Ended: the hold is over.
func (h *CoreHold) Ended() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stage == "over"
}

// Size is the size it holds the terminal at.
func (h *CoreHold) Size() (cols, rows int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.want[0], h.want[1]
}

// Hold is hold(terminal, size, onEnd): an attach that is not watch-only,
// so herdr-core sizes the terminal to the size given (the last active
// viewer sets it) and keeps it there while held. With no viewer at all a
// terminal is 200×120, taller than any view, and a full-screen program
// draws its bottom rows (Claude Code's input box) out of sight. The
// stream's bytes are read and dropped (the screen is read elsewhere), with
// credit so the core keeps sending. onEnd runs once when the hold ends
// without Close: the terminal ended, or the core went.
func (c *CoreClient) Hold(terminal string, cols, rows int, onEnd func(error)) *CoreHold {
	if onEnd == nil {
		onEnd = func(error) {}
	}
	h := &CoreHold{stage: "hello", want: [2]int{cols, rows}, stop: make(chan struct{}), onEnd: onEnd}
	go func() {
		conn, ev, err := c.open(10*time.Second, h.stop)
		h.mu.Lock()
		if err != nil {
			h.end(unavailable(err.Error()), true)
			return
		}
		if h.stage == "over" {
			h.mu.Unlock()
			conn.Close()
			return
		}
		h.conn = conn
		_, werr := conn.Write(c.helloLine())
		if werr != nil {
			h.end(unavailable(werr.Error()), true)
			return
		}
		h.mu.Unlock()
		var fh framedHello
		for {
			var e coreEvent
			select {
			case e = <-ev:
			case <-h.stop:
				return
			}
			h.mu.Lock()
			if h.stage == "over" {
				h.mu.Unlock()
				return
			}
			if e.err != nil {
				h.end(closedMsg(e.err, "herdr-core closed the connection"), true)
				return
			}
			reply, answered, perr, frames := fh.feed(e.b)
			if perr != nil {
				h.end(perr, true)
				return
			}
			if answered {
				if err := framedOK(reply); err != nil {
					h.end(err, true)
					return
				}
				h.stage = "attach"
				h.sent = h.want
				conn.Write(attachFrame(c, terminal, h.want[0], h.want[1], 0, false))
			}
			for _, f := range frames {
				if h.stage == "attach" && f.Channel == 0 && f.Type == FrameData {
					skip, ch, _, err := attachReply(f)
					if skip || (err != nil && !isRPC(err)) {
						continue
					}
					if err != nil {
						h.end(err, true)
						return
					}
					h.channel = ch
					h.stage = "held"
					// Resized while the attach was on its way.
					if h.want != h.sent {
						conn.Write(h.resizeFrame())
					}
				} else if h.channel != 0 && float64(f.Channel) == h.channel {
					if f.Type == FrameClose {
						h.end(nil, true)
						return
					}
					if f.Type == FrameData && len(f.Payload) > 0 {
						conn.Write(creditFrame(h.channel, len(f.Payload)))
					}
				}
			}
			h.mu.Unlock()
		}
	}()
	return h
}

func isRPC(err error) bool {
	var r *RPCError
	return errors.As(err, &r)
}
