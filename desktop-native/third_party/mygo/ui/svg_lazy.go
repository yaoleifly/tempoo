package ui

import (
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"weak"

	"github.com/egoist/mygo/internal/svg"
)

// lazySVG is the source of an SVG of LazySVG and what parsing it once told.
type lazySVG struct {
	source func() string
	mu     sync.Mutex
	// doc is the document parsed last, for as long as the collector leaves
	// it: a drawn icon stays in the text system's atlas, and its shapes are
	// wanted again only at another size or angle.
	doc      weak.Pointer[svg.Doc]
	measured atomic.Bool
	current  bool // UsesCurrentColor
}

// parseLazySVGs makes LazySVG parse at once, as MustParseSVG does: in tests,
// so that an SVG in error fails them whether or not one of them shows it.
var parseLazySVGs = len(os.Args) > 0 && strings.HasSuffix(strings.TrimSuffix(os.Args[0], ".exe"), ".test")

// LazySVG is MustParseSVG for the many icons a program has of which few
// show: source gives the document when it is first shown, or measured, and
// again after what was parsed of it was let go, so it returns the same
// text every time. It panics then when the document is in error; in the
// binary of a test, at once. (alma patch)
//
// Parsing takes some ten microseconds and leaves some three kilobytes for an
// icon: nothing for one that shows, but a program's thousand icons, parsed
// as its variables are set, take their share of its start.
func LazySVG(source func() string) *SVG {
	s := &SVG{id: lastSVG.Add(1), lazy: &lazySVG{source: source}}
	if parseLazySVGs {
		s.Size()
	}
	return s
}

// document returns the parsed document of s.
func (s *SVG) document() *svg.Doc {
	if s.lazy == nil {
		return s.doc
	}
	s.lazy.mu.Lock()
	defer s.lazy.mu.Unlock()
	return s.lazy.parse(s)
}

// usesCurrentColor is document().UsesCurrentColor(), known without the
// document once it was parsed.
func (s *SVG) usesCurrentColor() bool {
	if s.lazy == nil {
		return s.doc.UsesCurrentColor()
	}
	s.lazy.measure(s)
	return s.lazy.current
}

// measure sets the size of s, parsing the document the first time.
func (l *lazySVG) measure(s *SVG) {
	if l.measured.Load() {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.measured.Load() {
		l.parse(s)
	}
}

// parse returns the document, parsed again if it went. l.mu is held.
func (l *lazySVG) parse(s *SVG) *svg.Doc {
	if d := l.doc.Value(); d != nil {
		return d
	}
	d, err := svg.Parse([]byte(l.source()))
	if err != nil {
		panic("ui: " + err.Error())
	}
	l.doc = weak.Make(d)
	if !l.measured.Load() {
		w, h := d.Size()
		s.w, s.h, l.current = float32(w), float32(h), d.UsesCurrentColor()
		l.measured.Store(true)
	}
	return d
}
