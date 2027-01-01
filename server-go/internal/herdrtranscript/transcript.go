// Package herdrtranscript is the Go port of electron/herdr/transcript.ts
// (B83): the chat a phone draws for an agent pane, read from the agent's
// session file (Claude Code's, pi's or Codex's), the messages still in
// Claude Code's queue, the model and effort the session runs on, the
// subagent transcripts beside it, and (models.go) the models the Claude
// process is configured with. Its JSON is written in the key order the
// TypeScript objects are built in.
//
// What it does not reproduce comes back as ErrUnsure (see items.go), and a
// file system error as itself; the routes leave both to Node.
package herdrtranscript

import (
	"bytes"
	"io"
	"iter"
	"math"
	"os"
	"slices"
	"sync"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	mb = 1 << 20
	// queueTail is how much of the file's end PendingQueue replays.
	queueTail = 512 * 1024
	// settingsTail is how much of the file's end AgentSettings reads.
	settingsTail = 2 * mb
)

// Formats of session file.
const (
	Claude = "claude"
	Pi     = "pi"
	Codex  = "codex"
	// Agy (parse_agy.go) is Antigravity's.

	// OpenCode, Grok and CodeBuddy are the copies of an opencode, Grok Build or
	// CodeBuddy Code session written as Claude Code's lines (opencodehistory.go,
	// grok's, codebuddyhistory.go), read as Claude Code's; only their settings
	// take the branch from the folder.
	OpenCode  = "opencode"
	Grok      = "grok"
	CodeBuddy = "codebuddy"
)

// Transcript is HerdrTranscript: one session file.
type Transcript struct {
	Path string
	// Format is Claude, Pi, Codex, Agy, OpenCode or Grok; "" is Claude.
	Format string
	// Sidechain: a subagent's own file, where every line is a sidechain line.
	Sidechain bool
	Images    *ImageStore // nil stores no images
	// noJobs: a background task's notice comes without its job (Words,
	// WithoutJobs).
	noJobs bool
}

// Words is t read for what was said alone: its items are the same, but a
// picture is only noted, not stored, and a background task's notice comes
// without its job, whose call is looked for back through the file.
func (t *Transcript) Words() *Transcript {
	w := t.WithoutJobs()
	if w.Images != nil {
		w.Images = notedImages
	}
	return w
}

// WithoutJobs is t read without what each background task ran and printed,
// for a pass over a whole session that does not show it: every job is a look
// back through the file.
func (t *Transcript) WithoutJobs() *Transcript {
	w := *t
	w.noJobs = true
	return &w
}

func (t *Transcript) format() string {
	if t.Format == "" {
		return Claude
	}
	return t.Format
}

// Page is HerdrChatPage.
type Page struct {
	Items      []*Item
	Start, End int64
}

// JS is the page as res.json writes it.
func (p *Page) JS() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("items", ItemsJS(p.Items))
	o.Set("start", p.Start)
	o.Set("end", p.End)
	return o
}

func readAt(f *os.File, pos, n int64) ([]byte, error) { return readInto(f, make([]byte, n), pos) }

// sized is scratch's memory as n bytes, grown when it is too small.
func sized(scratch *[]byte, n int64) []byte {
	*scratch = slices.Grow((*scratch)[:0], int(n))
	return (*scratch)[:n]
}

// readInto reads buf full from pos, or up to the file's end.
func readInto(f *os.File, buf []byte, pos int64) ([]byte, error) {
	read := 0
	for read < len(buf) {
		k, err := f.ReadAt(buf[read:], pos+int64(read))
		read += k
		if err == io.EOF || (err == nil && k == 0) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	return buf[:read], nil
}

func size(f *os.File) (int64, error) {
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

// completeLinesEnd moves end back to just after the last newline.
func completeLinesEnd(f *os.File, end int64) (int64, error) {
	const step = 64 * 1024
	hi := end
	for hi > 0 && end-hi < 64*mb {
		lo := max(0, hi-step)
		buf, err := readAt(f, lo, hi-lo)
		if err != nil {
			return 0, err
		}
		if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
			return lo + int64(i) + 1, nil
		}
		hi = lo
	}
	return end, nil
}

// ReadBefore is readBefore: at least want items (when the file has them)
// from the lines ending at or before end; end < 0 is the end of the file.
func (t *Transcript) ReadBefore(end int64, want int) (page *Page, err error) {
	defer guard(&err)
	return t.readBefore(end, want)
}

// firstChunk is readBefore's first read, sized to what was asked for and
// then grown: a fixed 2 MB made a one-item read (the activity times, for
// every pane of a computer watched through the relay) send up to 2 MB of
// history each.
func firstChunk(want int) int64 {
	if want >= 256 {
		return 2 * mb
	}
	return min(2*mb, max(64*1024, int64(want)*8*1024))
}

func (t *Transcript) readBefore(end int64, want int) (*Page, error) {
	f, err := os.Open(t.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sz, err := size(f)
	if err != nil {
		return nil, err
	}
	if end < 0 || end > sz {
		end = sz
	}
	if end, err = completeLinesEnd(f, end); err != nil {
		return nil, err
	}
	chunk := firstChunk(want)
	whole := false
	for {
		start, err := lineStart(f, max(0, end-chunk), end)
		if err != nil {
			return nil, err
		}
		// The window is parsed as it is read, a stretch at a time.
		src := &span{f: f, off: start, n: end - start}
		items := t.parseSpan(src, nil, start)
		if src.err != nil {
			return nil, src.err
		}
		if t.format() == Agy && want <= math.MaxInt/2 && len(items) > 2*want {
			page, err := t.agyTrim(src, start, end, want, len(items))
			if err != nil {
				return nil, err
			}
			if page != nil {
				return page, nil
			}
		}
		if start == 0 && t.format() == Agy {
			head, err := t.agyHead()
			if err != nil {
				return nil, err
			}
			items = append(head, items...)
		}
		// Once: a record that names no summary here won't further back either.
		cut := !whole && start > 0 && t.codexCutSummary(items)
		whole = whole || cut
		if len(items) >= want && !cut || start == 0 || chunk >= 256*mb {
			return &Page{Items: items, Start: start, End: end}, nil
		}
		chunk *= 4
	}
}

const readHeadMaxBytes int64 = 4 * mb

// ReadHead is readHead: opening items from the start of the file (at least
// want, within 4 MB), for finding the original user ask of a long session
// whose tail holds only tool output or short follow-up nudges.
func (t *Transcript) ReadHead(want int) (items []*Item, err error) {
	defer guard(&err)
	return t.readHead(want, readHeadMaxBytes)
}

// ReadHeadMax is readHead(want, maxBytes): ReadHead with its own limit.
func (t *Transcript) ReadHeadMax(want int, maxBytes int64) (items []*Item, err error) {
	defer guard(&err)
	return t.readHead(want, maxBytes)
}

func (t *Transcript) readHead(want int, maxBytes int64) ([]*Item, error) {
	f, err := os.Open(t.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sz, err := size(f)
	if err != nil {
		return nil, err
	}
	chunk := min(maxBytes, firstChunk(want))
	for {
		end := min(sz, chunk)
		buf, err := readAt(f, 0, end)
		if err != nil {
			return nil, err
		}
		if end < sz {
			if i := bytes.LastIndexByte(buf, '\n'); i < 0 {
				buf = nil
			} else {
				buf = buf[:i+1]
			}
		}
		items := t.parseAt(buf, nil, 0)
		if t.format() == Agy {
			head, err := t.agyHead()
			if err != nil {
				return nil, err
			}
			items = append(head, items...)
		}
		if len(items) >= want || end >= sz || chunk >= maxBytes {
			return items, nil
		}
		chunk = min(maxBytes, chunk*4)
	}
}

// ReadFrom is readFrom: the items in complete lines after offset, and the
// offset to continue from; tools carries the calls seen earlier.
func (t *Transcript) ReadFrom(offset int64, tools map[string]*Item) (items []*Item, next int64, err error) {
	defer guard(&err)
	f, err := os.Open(t.Path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	sz, err := size(f)
	if err != nil {
		return nil, 0, err
	}
	if sz < offset {
		offset = 0
	}
	if sz == offset {
		return []*Item{}, offset, nil
	}
	buf, err := readAt(f, offset, sz-offset)
	if err != nil {
		return nil, 0, err
	}
	i := bytes.LastIndexByte(buf, '\n')
	if i < 0 {
		return []*Item{}, offset, nil
	}
	complete := buf[:i+1]
	if t.format() == Agy {
		complete = complete[:t.agyWaitFull(complete, offset)]
	}
	return t.parseAt(complete, tools, offset), offset + int64(len(complete)), nil
}

// ReadFromEach reads what ReadFrom would, a stretch of about chunk bytes
// of whole lines at a time (a longer line whole), handing each stretch's
// items to fold, and returns the offset to continue from. A call whose
// result lands in a later stretch is handed over again with it, as
// ReadFrom does across reads, so it suits callers that gather from the
// items (a set) rather than show them. A Claude Code session runs to
// gigabytes: read whole, the first read held the file and every item in
// it at once. Agy's lines are read at once, as ReadFrom does (a step may
// wait for its whole copy).
func (t *Transcript) ReadFromEach(offset int64, tools map[string]*Item, chunk int64, fold func([]*Item)) (next int64, err error) {
	if t.format() == Agy {
		items, next, err := t.ReadFrom(offset, tools)
		if err == nil {
			fold(items)
		}
		return next, err
	}
	defer guard(&err)
	f, err := os.Open(t.Path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	sz, err := size(f)
	if err != nil {
		return 0, err
	}
	if sz < offset {
		offset = 0
	}
	chunk = max(chunk, 64*1024)
	buf := make([]byte, min(chunk, sz-offset))
	for pos := offset; pos < sz; {
		n := min(chunk, sz-pos)
		var b []byte
		for {
			if int64(cap(buf)) < n {
				buf = make([]byte, n)
			}
			k, err := f.ReadAt(buf[:n], pos)
			if err != nil && err != io.EOF {
				return 0, err
			}
			b = buf[:k]
			if bytes.IndexByte(b, '\n') >= 0 || pos+int64(k) >= sz || int64(k) < n {
				break
			}
			n = min(n*2, sz-pos) // one line longer than chunk: read it whole
		}
		i := bytes.LastIndexByte(b, '\n')
		if i < 0 {
			return pos, nil
		}
		complete := b[:i+1]
		fold(t.parseAt(complete, tools, pos))
		pos += int64(len(complete))
		offset = pos
	}
	return offset, nil
}

// ReadSince is readSince: everything after since up to the end of the
// file's complete lines; nil when since is not a line start here or more
// than maxItems/maxBytes came meanwhile.
func (t *Transcript) ReadSince(since int64, maxItems int, maxBytes int64) (page *Page, err error) {
	defer guard(&err)
	if since < 0 {
		return nil, nil
	}
	buf, end, ok, err := func() ([]byte, int64, bool, error) {
		f, err := os.Open(t.Path)
		if err != nil {
			return nil, 0, false, err
		}
		defer f.Close()
		sz, err := size(f)
		if err != nil {
			return nil, 0, false, err
		}
		if since > sz {
			return nil, 0, false, nil
		}
		if since > 0 {
			b, err := readAt(f, since-1, 1)
			if err != nil {
				return nil, 0, false, err
			}
			if len(b) == 0 || b[0] != '\n' {
				return nil, 0, false, nil
			}
		}
		end, err := completeLinesEnd(f, sz)
		if err != nil {
			return nil, 0, false, err
		}
		if end < since || end-since > maxBytes {
			return nil, 0, false, nil
		}
		buf, err := readAt(f, since, end-since)
		return buf, end, err == nil, err
	}()
	if err != nil || !ok {
		return nil, err
	}
	tools := map[string]*Item{}
	if since > 0 {
		before, err := t.readBefore(since, 40)
		if err != nil {
			return nil, err
		}
		for _, item := range before.Items {
			if item.Tool != nil && !item.Tool.Done() {
				tools[item.Tool.ID()] = item
			}
		}
		t.KeepSaid(tools, before.Items)
	}
	// A rewind among the lines since, or an index-only rewind ceiling active
	// on this file: what the client holds is the abandoned branch, which
	// merging can't take away.
	if t.format() == Agy {
		if after, err := t.AgyRewindAfter(since); err != nil || after {
			return nil, err
		}
		if has, err := t.AgyHasCeiling(); err != nil || has {
			return nil, err
		}
	}
	items := t.parseAt(buf, tools, since)
	if since == 0 && t.format() == Agy {
		head, err := t.agyHead()
		if err != nil {
			return nil, err
		}
		items = append(head, items...)
	}
	if len(items) > maxItems {
		return nil, nil
	}
	return &Page{Items: items, Start: since, End: end}, nil
}

// tail is the file's last n bytes from a line start.
func (t *Transcript) tail(n int64) ([]byte, error) {
	buf, _, err := t.tailAt(n)
	return buf, err
}

// tailAt is tail with the byte offset in the file where the returned slice starts.
func (t *Transcript) tailAt(n int64) ([]byte, int64, error) { return t.tailInto(nil, n) }

// tailInto is tailAt, read into scratch when there is one (it grows to fit
// and stays the caller's: what is returned points into it).
func (t *Transcript) tailInto(scratch *[]byte, n int64) ([]byte, int64, error) {
	f, err := os.Open(t.Path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	sz, err := size(f)
	if err != nil {
		return nil, 0, err
	}
	start := max(0, sz-n)
	var buf []byte
	if scratch == nil {
		buf = make([]byte, sz-start)
	} else {
		buf = sized(scratch, sz-start)
	}
	buf, err = readInto(f, buf, start)
	if err != nil {
		return nil, 0, err
	}
	if start > 0 {
		if i := bytes.IndexByte(buf, '\n'); i < 0 {
			return nil, sz, nil
		} else {
			buf = buf[i+1:]
			start += int64(i + 1)
		}
	}
	return buf, start, nil
}

// PendingQueue is pendingQueue: the messages still waiting in Claude
// Code's queue, oldest first.
func (t *Transcript) PendingQueue() (q []QueuedMessage, err error) {
	defer guard(&err)
	if t.format() != Claude {
		return []QueuedMessage{}, nil
	}
	buf, err := t.tail(queueTail)
	if err != nil {
		return nil, err
	}
	return replayQueue(buf), nil
}

// settingsBufs are what AgentSettings reads the end of a transcript (up to
// 2 MB) and its opening lines into, each time an open chat's transcript grows.
var settingsBufs = sync.Pool{New: func() any { return new(struct{ tail, head []byte }) }}

// AgentSettings is agentSettings: what the session runs on now.
func (t *Transcript) AgentSettings() (s *Settings, err error) {
	defer guard(&err)
	f := t.format()
	if f != Claude && f != Pi && f != Codex && f != OpenCode && f != Grok && f != CodeBuddy && f != Agy {
		return &Settings{}, nil
	}
	// Nothing in the settings points into what was read.
	scratch := settingsBufs.Get().(*struct{ tail, head []byte })
	defer settingsBufs.Put(scratch)
	buf, _, err := t.tailInto(&scratch.tail, settingsTail)
	if err != nil {
		return nil, err
	}
	if f == Claude {
		return readAgentSettings(buf), nil
	}
	// What agy runs on now is in its process's log; the transcript says what the latest turn ran on.
	if f == Agy {
		return withAgyLive(readAgySettings(buf), AgyLiveSettings(t.Path)), nil
	}
	if f == OpenCode || f == Grok || f == CodeBuddy {
		s = readAgentSettings(buf)
	} else if head, err := t.head(&scratch.head); err != nil {
		return nil, err
	} else if f == Pi {
		s = readPiSettings(buf, head)
	} else {
		s = readCodexSettings(buf, head)
	}
	// None records the branch as it is now: the folder's checkout says.
	if s.Cwd != nil {
		if b := gitBranchOf(*s.Cwd); b != "" {
			s.GitBranch = ptr(b)
		}
	}
	return s, nil
}

// Parse is parse, for tests: the items of buf.
func (t *Transcript) Parse(buf []byte, tools map[string]*Item) (items []*Item, err error) {
	defer guard(&err)
	return t.parse(buf, tools), nil
}

func (t *Transcript) parse(buf []byte, tools map[string]*Item) []*Item {
	return t.parseAt(buf, tools, -1)
}

// parseAt is parse with base, where buf starts in the file (-1: not
// known), which agy's cut needs.
func (t *Transcript) parseAt(buf []byte, tools map[string]*Item, base int64) []*Item {
	return t.parseSpan(memSpan(buf), tools, base)
}

// parseSpan is parseAt of what src reads; the caller checks src.err.
func (t *Transcript) parseSpan(src *span, tools map[string]*Item, base int64) []*Item {
	switch t.format() {
	case Agy:
		var cut func(int, float64) bool
		var onMiss func(int, []byte, any, *Item)
		if base >= 0 {
			cut = t.agyCut(base)
			onMiss = func(rel int, raw []byte, e any, toolItem *Item) {
				t.agyNotePending(base+int64(rel), raw, e, toolItem)
			}
		}
		return parseAgySpan(src, tools, cut, func(e any) any { return agyFullStep(t.Path, e) }, onMiss)
	case Pi:
		return t.parsePi(src, tools)
	case Codex:
		return t.parseCodex(src, tools)
	}
	return t.parseClaude(src, tools, base)
}

// lines is the parsers' loop: every line up to each newline, and the last
// one when the buffer does not end in one.
func lines(buf []byte, fn func(line []byte)) {
	linesAt(buf, func(line []byte, _ int) { fn(line) })
}

// span is what a parse reads: a buffer, or n bytes of a file from off,
// read spanChunk bytes of whole lines at a time. readBefore's window grows
// to 512 MB: read whole, it held the window, and everything parsed from it,
// at once (a branch, agy's rewind and the agents-list search over a long
// session reached a gigabyte of heap).
type span struct {
	buf    []byte
	f      *os.File
	off, n int64
	// err is the first read that failed; the lines stop there.
	err error
}

func memSpan(buf []byte) *span { return &span{buf: buf} }

// spanChunk is how much of a file a span reads at a time (a line longer
// than it whole). A variable for tests.
var spanChunk int64 = 8 * mb

// spanReused is called with a span's buffer before it is read into again;
// tests scribble on it, so a parser that kept a line's bytes shows.
var spanReused func([]byte)

// lines yields the lines as linesAt does, each with where it starts in
// the span. A line's bytes are good only until the next one: the buffer
// is read into again.
func (s *span) lines() iter.Seq2[int, []byte] {
	return func(yield func(int, []byte) bool) {
		if s.f == nil {
			pos := 0
			for pos < len(s.buf) {
				nl := bytes.IndexByte(s.buf[pos:], '\n')
				if nl < 0 {
					nl = len(s.buf)
				} else {
					nl += pos
				}
				if !yield(pos, s.buf[pos:nl]) {
					return
				}
				pos = nl + 1
			}
			return
		}
		chunk := max(spanChunk, 1)
		var buf []byte
		for pos := int64(0); pos < s.n; {
			want := min(chunk, s.n-pos)
			var b []byte
			last := false
			for {
				if int64(cap(buf)) < want {
					buf = make([]byte, want)
				} else if spanReused != nil {
					spanReused(buf[:cap(buf)])
				}
				k, err := readFull(s.f, buf[:want], s.off+pos)
				if err != nil {
					s.err = err
					return
				}
				b = buf[:k]
				// The span's end, or the file's (cut short meanwhile):
				// the rest is lines, the last one without its newline.
				if pos+int64(k) >= s.n || int64(k) < want {
					last = true
					break
				}
				if bytes.IndexByte(b, '\n') >= 0 {
					break
				}
				want = min(want*2, s.n-pos) // a line longer than chunk: read it whole
			}
			if !last {
				b = b[:bytes.LastIndexByte(b, '\n')+1]
			}
			for at := 0; at < len(b); {
				nl := bytes.IndexByte(b[at:], '\n')
				if nl < 0 {
					nl = len(b)
				} else {
					nl += at
				}
				if !yield(int(pos)+at, b[at:nl]) {
					return
				}
				at = nl + 1
			}
			if last {
				return
			}
			pos += int64(len(b))
		}
	}
}

// each is lines for a parser's loop.
func (s *span) each(fn func(line []byte, pos int)) {
	for pos, line := range s.lines() {
		fn(line, pos)
	}
}

// readFull is readAt into buf: the bytes read, fewer at the file's end.
func readFull(f *os.File, buf []byte, pos int64) (int, error) {
	read := 0
	for read < len(buf) {
		k, err := f.ReadAt(buf[read:], pos+int64(read))
		read += k
		if err == io.EOF || (err == nil && k == 0) {
			break
		}
		if err != nil {
			return 0, err
		}
	}
	return read, nil
}

// lineStart is readBefore's cut of a window that starts at at, inside a
// line: just past the first newline at or after at (0 when at is 0), end
// when there is none before end.
func lineStart(f *os.File, at, end int64) (int64, error) {
	if at <= 0 {
		return 0, nil
	}
	const step = 64 * 1024
	buf := make([]byte, min(step, end-at))
	for lo := at; lo < end; lo += int64(len(buf)) {
		n := min(int64(len(buf)), end-lo)
		k, err := readFull(f, buf[:n], lo)
		if err != nil {
			return 0, err
		}
		if i := bytes.IndexByte(buf[:k], '\n'); i >= 0 {
			return lo + int64(i) + 1, nil
		}
		if int64(k) < n {
			break
		}
	}
	return end, nil
}

// linesAt is lines, with where in buf each line starts.
func linesAt(buf []byte, fn func(line []byte, pos int)) {
	pos := 0
	for pos < len(buf) {
		nl := bytes.IndexByte(buf[pos:], '\n')
		if nl < 0 {
			nl = len(buf)
		} else {
			nl += pos
		}
		fn(buf[pos:nl], pos)
		pos = nl + 1
	}
}

// parser holds one parse's state: the items so far, the tool calls seen in
// this buffer, and the earlier calls whose results came here.
type parser struct {
	t       *Transcript
	out     []*Item
	local   map[string]*Item
	emitted map[string]bool
	tools   map[string]*Item
}

func (t *Transcript) newParser(tools map[string]*Item) *parser {
	return &parser{t: t, local: map[string]*Item{}, emitted: map[string]bool{}, tools: tools}
}

func (p *parser) push(items ...*Item) { p.out = append(p.out, items...) }

// call is the tool call a result names: this buffer's, else an earlier
// read's, which is emitted again (once) with the result.
func (p *parser) call(key string) *Item {
	item := p.local[key]
	if item == nil && p.tools != nil {
		item = p.tools[key]
		if item != nil && !p.emitted[item.ID] {
			p.emitted[item.ID] = true
			p.out = append(p.out, item)
		}
	}
	return item
}

// done hands the calls on and returns copies, so later results don't
// change items already sent.
func (p *parser) done() []*Item {
	if p.tools != nil {
		for k, v := range p.local {
			p.tools[k] = v
		}
	}
	out := make([]*Item, len(p.out))
	for i, it := range p.out {
		out[i] = it.clone()
	}
	return out
}

// setResult writes a call's result the way all three parsers do.
func setResult(tool *Tool, text string, images []Image, isError any) {
	tool.set("result", orUndef(truncateResult(text, 6000)))
	if len(images) > 0 {
		tool.set("result_images", images)
	} else {
		tool.set("result_images", undef)
	}
	tool.set("is_error", isError)
	tool.set("done", true)
}

// orFalsy is `v || undefined` for a value passed on as is.
func orFalsy(v any) any {
	if jsonx.Truthy(v) {
		return v
	}
	return undef
}

func truthy(v any) bool { return jsonx.Truthy(v) }

// blocksOf is `typeof c === 'string' ? [{type:'text', text:c}] : Array.isArray(c) ? c : []`.
func blocksOf(c any) []any {
	switch x := c.(type) {
	case string:
		return []any{obj("type", "text", "text", x)}
	case []any:
		return x
	}
	return nil
}

func join(parts []string, sep string) string {
	var b bytes.Buffer
	for i, s := range parts {
		if i > 0 {
			b.WriteString(sep)
		}
		b.WriteString(s)
	}
	return b.String()
}
