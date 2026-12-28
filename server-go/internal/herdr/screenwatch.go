package herdr

// A ScreenStream on a pane that says when it changed (postmortem 649).
// The screen used to be read every 280 ms, so a spinner that turns every
// 80 ms showed one step in three, and a resting pane was read all day.
// With a CoreWatch the read comes when the program has drawn: at once
// after a key, up to 30 times a second otherwise, and not at all while
// nothing moves.

import (
	"errors"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	// screenSettle: a program draws one picture in several writes; the
	// screen is read this long after the last of them, and at the latest
	// screenSettleMax after the first.
	screenSettle    = 4 * time.Millisecond
	screenSettleMax = 12 * time.Millisecond
	// screenGap is the least time from read to read while the program draws
	// by itself; screenKeyGap that for screenKeyFor after input, when the
	// screen follows a finger or a wheel.
	screenGap    = 33 * time.Millisecond
	screenKeyGap = 8 * time.Millisecond
	screenKeyFor = 500 * time.Millisecond
	// screenWholeKeyFor: how long after input a view that takes only whole
	// screens gets them at nudgeGap instead of once an interval.
	screenWholeKeyFor = 200 * time.Millisecond
	// screenRest: a pane at rest is read again this often all the same.
	screenRest = 2240 * time.Millisecond
	// screenRate and screenKeyRate are the bytes a second screens are sent
	// at: a big one is followed by a longer pause.
	screenRate    = 128 * 1024
	screenKeyRate = 512 * 1024
	// A watch that failed is tried again after watchRetry, then after
	// twice as long each time, up to watchRetryMax; until then the pane is
	// read every interval.
	watchRetry    = 2 * time.Second
	watchRetryMax = 32 * time.Second
	// screenReadTimeout is pane.read's.
	screenReadTimeout = 5 * time.Second
)

// screenWatch is what a ScreenStream needs of a CoreWatch.
type screenWatch interface {
	Read(timeout time.Duration) (CoreScreenRead, error)
	Close()
}

// screenPace says when a watched pane is read next.
type screenPace struct {
	read   time.Time // when the last read began
	first  time.Time // the first output since, zero: none
	last   time.Time // the last output
	key    time.Time // the last input
	gap    time.Duration
	pause  time.Duration // the last screen's bytes, as time (screenRate)
	unsent bool          // the last screen was not taken
	forced []time.Time   // reads asked for
}

// due is when the next read comes.
func (p *screenPace) due(now time.Time, patches bool, interval time.Duration) time.Time {
	at := p.read.Add(screenRest)
	sooner := func(t time.Time) {
		if t.Before(at) {
			at = t
		}
	}
	if p.unsent {
		sooner(p.read.Add(interval))
	}
	for _, t := range p.forced {
		sooner(t)
	}
	if !p.first.IsZero() {
		gap, pause := p.gap, p.pause
		if since := now.Sub(p.key); patches && since < screenKeyFor {
			gap, pause = screenKeyGap, pause*screenRate/screenKeyRate
		} else if !patches && since < screenWholeKeyFor {
			gap, pause = nudgeGap, 0
		} else if !patches {
			gap, pause = interval, 0
		}
		t := p.last.Add(screenSettle)
		if most := p.first.Add(screenSettleMax); most.Before(t) {
			t = most
		}
		if next := p.read.Add(max(gap, pause)); next.After(t) {
			t = next
		}
		sooner(t)
	}
	return at
}

// begin is a read beginning now; it says whether output asked for it.
func (p *screenPace) begin(now time.Time) (output bool) {
	output = !p.first.IsZero()
	p.read, p.first = now, time.Time{}
	left := p.forced[:0]
	for _, t := range p.forced {
		if t.After(now) {
			left = append(left, t)
		}
	}
	p.forced = left
	return output
}

// done is the read's end: what it found, and the bytes sent of it. A
// program whose output changes nothing one can see is read less and less
// often, until something shows or input comes.
func (p *screenPace) done(output, changed, sent bool, bytes int, interval time.Duration) {
	p.unsent = changed && !sent
	p.pause = 0
	if sent {
		p.pause = time.Duration(bytes) * time.Second / screenRate
	}
	if changed {
		p.gap = screenGap
	} else if output {
		p.gap = min(2*p.gap, interval)
	}
}

// Watch has the stream read the pane when it says it changed, over a
// watch that open makes; without one that works it is read every
// interval. Before Start.
func (s *ScreenStream) Watch(open func(changed func()) screenWatch) { s.open = open }

// follow is Start's reads over a watch, until the stream stops or can do
// no better than reading every interval.
func (s *ScreenStream) follow() {
	wait := watchRetry
	for {
		began := time.Now()
		again := s.followWatch()
		if time.Since(began) > watchRetryMax {
			wait = watchRetry
		}
		if !s.pollFor(wait, again) {
			return
		}
		wait = min(2*wait, watchRetryMax)
	}
}

// pollFor reads every interval for d, or with again false for good; false
// once the stream stopped.
func (s *ScreenStream) pollFor(d time.Duration, again bool) bool {
	s.Poll()
	t := time.NewTicker(s.interval)
	defer t.Stop()
	var over <-chan time.Time
	if again {
		end := time.NewTimer(d)
		defer end.Stop()
		over = end.C
	}
	for {
		select {
		case <-s.stop:
			return false
		case <-over:
			return true
		case <-t.C:
			s.Poll()
		}
	}
}

// followWatch reads over one watch until it fails or the stream stops;
// again is whether another try could go better.
func (s *ScreenStream) followWatch() (again bool) {
	w := s.open(s.output)
	defer w.Close()
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return true
	}
	s.watch = w
	s.pace = screenPace{gap: screenGap, key: s.pace.key}
	s.next = time.NewTimer(0)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.next.Stop()
		s.watch, s.next = nil, nil
		s.mu.Unlock()
	}()
	for {
		s.mu.Lock()
		if s.stopped {
			s.mu.Unlock()
			return true
		}
		now := time.Now()
		if s.setNext(now) {
			next := s.next.C
			s.mu.Unlock()
			select {
			case <-s.stop:
				return true
			case <-next:
			}
			continue
		}
		output := s.pace.begin(now)
		s.mu.Unlock()
		r, err := w.Read(screenReadTimeout)
		if err != nil {
			var e *RPCError
			return !errors.As(err, &e) || e.Code != watchNoMarker
		}
		drawn, err := RenderRepaintScreen(r.Data, r.Cols, r.Rows, 0)
		if err != nil {
			return true
		}
		read := obj("pane_id", s.pane)
		setScreen(read, drawn)
		s.mu.Lock()
		s.cols, s.rows = float64(r.Cols), float64(r.Rows)
		changed, sent, n := s.take(read)
		s.pace.done(output, changed, sent, n, s.interval)
		s.mu.Unlock()
	}
}

// setNext sets the timer to the next read; false when that is now. The
// goroutine that hears of the output or the input sets it, so the one that
// reads is woken once a read. Holding mu.
func (s *ScreenStream) setNext(now time.Time) bool {
	wait := s.pace.due(now, s.patches, s.interval).Sub(now)
	if wait <= 0 {
		return false
	}
	s.next.Reset(wait)
	return true
}

// output is the watch saying that the pane put something out.
func (s *ScreenStream) output() {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	first := s.pace.first.IsZero()
	if first {
		s.pace.first = now
	}
	s.pace.last = now
	if first {
		s.hurry(now)
	}
}

// hurry has the read come when it is due now. Holding mu.
func (s *ScreenStream) hurry(now time.Time) {
	if s.next != nil && !s.setNext(now) {
		s.next.Reset(0)
	}
}

// setScreen puts a drawn screen in a pane.read answer (paneRead).
func setScreen(read *jsonx.Object, drawn RepaintScreen) {
	j := drawn.JSON()
	read.Set("text", drawn.Text)
	for _, k := range []string{"cursor", "mouse"} {
		if v := j.Val(k); v != nil {
			read.Set(k, v)
		}
	}
	if drawn.Alt {
		read.Set("alt", true)
	}
}

// screenPatch is a screen's rows as the ones before are turned into them:
// a row as a string, or `[start, n]` for n rows of the screen before from
// start on. bytes is about how long it is written out.
func screenPatch(before, now string) (rows []any, bytes int) {
	old, cur := strings.Split(before, "\n"), strings.Split(now, "\n")
	var at map[string]int // where a row was, made when the screen scrolled
	copyRows := func(start, n int) {
		rows = append(rows, []any{float64(start), float64(n)})
		bytes += 8
	}
	for i := 0; i < len(cur); {
		from := i
		if i >= len(old) || old[i] != cur[i] {
			if at == nil {
				at = make(map[string]int, len(old))
				for k := len(old) - 1; k >= 0; k-- {
					at[old[k]] = k
				}
			}
			k, ok := at[cur[i]]
			if !ok {
				rows = append(rows, cur[i])
				bytes += len(cur[i]) + 3
				i++
				continue
			}
			from = k
		}
		n := 1
		for i+n < len(cur) && from+n < len(old) && old[from+n] == cur[i+n] {
			n++
		}
		copyRows(from, n)
		i += n
	}
	return rows, bytes
}

// ScreenPatched is the text a patch makes of the one before; ok is false
// for a patch that doesn't fit it.
func ScreenPatched(before string, patch []any) (text string, ok bool) {
	old := strings.Split(before, "\n")
	var out []string
	for _, p := range patch {
		switch p := p.(type) {
		case string:
			out = append(out, p)
		case []any:
			if len(p) != 2 {
				return "", false
			}
			start, okS := p[0].(float64)
			n, okN := p[1].(float64)
			if !okS || !okN || start < 0 || n < 0 || int(start)+int(n) > len(old) {
				return "", false
			}
			out = append(out, old[int(start):int(start)+int(n)]...)
		default:
			return "", false
		}
	}
	return strings.Join(out, "\n"), true
}
