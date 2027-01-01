package app

// m2 beautiful-mermaid: the inline mermaid block draws what Electron's
// does, by running the same renderer. m2_bm.js.gz is beautiful-mermaid
// 1.1.3 (with elkjs, its layout) and Alma's mermaidRender.ts wrappers
// (normalizeStyleColorFunctions, ensureReadableStyleText,
// normalizeSubgraphIds, BEAUTIFUL_OPTIONS, renderStreamingMermaid), bundled
// by bun as one IIFE that defines m2BmRender(code, streaming) → SVG. It
// runs in goja, in a goroutine of its own: one layout takes ~100ms warm,
// the engine ~300ms to load; on the web in a thread of the browser's own
// engine, as goja there held the page up. m2_svg.go paints the SVG. While a layout
// runs, the block shows the native layout (merParse) and swaps when the
// SVG comes; a closed block waits for it briefly first, so that most
// diagrams never show the native one.
//
// Rebuild the bundle (on mac1, alma-server's node_modules linked in):
//
//	bun build m2_bm_entry.ts --target=browser --format=iife --minify \
//	  --banner="var __require=null;" --outfile=bm2.js && gzip -9 bm2.js

import (
	"strings"
	"sync"
	"time"
)

// m2BmEntry is the render of one source.
type m2BmEntry struct {
	code      string
	streaming bool
	started   bool // the worker has it
	overtaken bool // dropped from the queue: the same block, further on, came after it
	done      chan struct{}
	doc       *m2SvgDoc // nil when beautiful-mermaid could not render it
	ds        map[merColors]*merDiagram
	wakes     []func()
}

var m2Bm struct {
	mu      sync.Mutex
	cache   map[string]*m2BmEntry
	order   []string
	jobs    chan *m2BmEntry
	pending int
}

const m2BmCacheMax = 96

// m2BmErr is the last error of the engine, for tests.
var m2BmErr error

func m2BmKey(code string, streaming bool) string {
	if streaming {
		return "s\x00" + code
	}
	return "c\x00" + code
}

// m2BmPending is the number of beautiful-mermaid layouts still running.
func m2BmPending() int {
	m2Bm.mu.Lock()
	defer m2Bm.mu.Unlock()
	return m2Bm.pending
}

// m2BmRequest returns the entry of code, starting its render; wake runs
// when a render it started finishes.
func m2BmRequest(code string, streaming bool, wake func()) *m2BmEntry {
	m2Bm.mu.Lock()
	defer m2Bm.mu.Unlock()
	k := m2BmKey(code, streaming)
	if e := m2Bm.cache[k]; e != nil {
		select {
		case <-e.done:
		default:
			if wake != nil && len(e.wakes) < 4 {
				e.wakes = append(e.wakes, wake)
			}
		}
		return e
	}
	if m2Bm.cache == nil {
		m2Bm.cache = map[string]*m2BmEntry{}
		m2Bm.jobs = make(chan *m2BmEntry, 1024)
		go m2BmWorker(m2Bm.jobs)
	}
	e := &m2BmEntry{code: code, streaming: streaming, done: make(chan struct{}), ds: map[merColors]*merDiagram{}}
	if wake != nil {
		e.wakes = append(e.wakes, wake)
	}
	m2BmOvertake(e)
	m2Bm.cache[k] = e
	m2Bm.order = append(m2Bm.order, k)
	m2BmTrim()
	m2Bm.pending++
	select {
	case m2Bm.jobs <- e:
	default:
		// The queue is full: give up on this one.
		m2Bm.pending--
		close(e.done)
	}
	return e
}

// finished reports that e's render has ended, or never will come.
func (e *m2BmEntry) finished() bool {
	select {
	case <-e.done:
		return true
	default:
		return false
	}
}

// m2BmOvertake takes out of the queue the renders that e has overtaken: those
// of the same block, shorter, still being written, whose turn has not come. A
// block is asked for every 260ms while it is written, and a large diagram
// takes longer than that to lay out: without this they pile up, and the last
// one, the only one anybody will look at, waits behind all of them. Under the
// lock.
func m2BmOvertake(e *m2BmEntry) {
	kept := m2Bm.order[:0]
	for _, k := range m2Bm.order {
		o := m2Bm.cache[k]
		was := ""
		if o != nil {
			was = strings.TrimRight(o.code, " \t\r\n")
		}
		if was == "" || !o.streaming || o.started || o.finished() || !strings.HasPrefix(e.code, was) {
			kept = append(kept, k)
			continue
		}
		o.overtaken = true
		for _, w := range o.wakes {
			if len(e.wakes) < 4 {
				e.wakes = append(e.wakes, w)
			}
		}
		o.wakes = nil
		delete(m2Bm.cache, k)
		m2Bm.pending--
		close(o.done)
	}
	clear(m2Bm.order[len(kept):])
	m2Bm.order = kept
}

// m2BmTrim forgets the oldest renders beyond m2BmCacheMax. One that is still
// to come is kept, and the cache is larger for it meanwhile: this goes over
// the list once and never waits for a render, which needs the lock held here
// to end. Under the lock.
func m2BmTrim() {
	over := len(m2Bm.order) - m2BmCacheMax
	if over <= 0 {
		return
	}
	kept := m2Bm.order[:0]
	for _, k := range m2Bm.order {
		if o := m2Bm.cache[k]; over > 0 && (o == nil || o.finished()) {
			delete(m2Bm.cache, k)
			over--
			continue
		}
		kept = append(kept, k)
	}
	clear(m2Bm.order[len(kept):])
	m2Bm.order = kept
}

// m2BmEngine runs the renderer: in goja (m2_bm_vm.go), in a page in a
// thread of the browser's (m2_bm_js.go).
type m2BmEngine interface {
	// render returns the SVG of code. A broken engine is not used again.
	render(code string, streaming bool) (svg string, err error, broken bool)
}

// m2BmWorker renders the queued sources in one engine.
func m2BmWorker(jobs chan *m2BmEntry) {
	var eng m2BmEngine
	for e := range jobs {
		m2Bm.mu.Lock()
		e.started = !e.overtaken
		m2Bm.mu.Unlock()
		if !e.started {
			continue
		}
		svg := ""
		if eng == nil {
			var err error
			if eng, err = m2BmLoad(); err != nil {
				m2BmErr = err
				eng = nil
			}
		}
		if eng != nil {
			s, err, broken := eng.render(m2BmLinks(e.code), e.streaming)
			if err != nil {
				m2BmErr = err
			}
			if broken {
				eng = nil // another next time
			}
			svg = s
		}
		var doc *m2SvgDoc
		if svg != "" {
			doc, _ = m2SvgParse(svg)
		}
		m2Bm.mu.Lock()
		e.doc = doc
		wakes := e.wakes
		e.wakes = nil
		m2Bm.pending--
		close(e.done)
		m2Bm.mu.Unlock()
		for _, w := range wakes {
			w()
		}
	}
}

// diagram is the entry's diagram in col, or nil.
func (e *m2BmEntry) diagram(col merColors) *merDiagram {
	m2Bm.mu.Lock()
	defer m2Bm.mu.Unlock()
	if e.doc == nil {
		return nil
	}
	d := e.ds[col]
	if d == nil {
		d = m2SvgDiagram(e.doc, col)
		e.ds[col] = d
		w5MerRegister(d, e.doc, col) // w5_mermaid_morph.go
	}
	return d
}

// m2MerParse is merParse through beautiful-mermaid: its diagram once
// rendered, the native one meanwhile (a closed block waits up to 150ms
// for it first), the native one too for what beautiful-mermaid cannot
// render. A streaming block keeps what it shows until the render comes.
func (a *App) m2MerParse(code string, col merColors, open bool) (*merDiagram, bool) {
	wake := func() {
		go a.update(func() {})
		time.AfterFunc(300*time.Millisecond, func() { a.update(func() {}) })
	}
	e := m2BmRequest(code, open, wake)
	ready := false
	select {
	case <-e.done:
		ready = true
	default:
		if !open && m2BmPatience > 0 {
			select {
			case <-e.done:
				ready = true
			case <-time.After(m2BmPatience):
			}
		}
	}
	if ready {
		if d := e.diagram(col); d != nil {
			return d, true
		}
		return merParse(code, col)
	}
	if open {
		return nil, false
	}
	return merParse(code, col)
}

// m2BmStale reports that the block showing d for code should lay out
// again: the render of code has come and d is not it.
func m2BmStale(d *merDiagram, code string, open bool) bool {
	m2Bm.mu.Lock()
	defer m2Bm.mu.Unlock()
	e := m2Bm.cache[m2BmKey(code, open)]
	if e == nil || e.doc == nil {
		return false
	}
	select {
	case <-e.done:
	default:
		return false
	}
	for _, x := range e.ds {
		if x == d {
			return false
		}
	}
	return true
}
