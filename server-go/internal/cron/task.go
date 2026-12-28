package cron

import (
	"sync"
	"time"
)

// The service mirrors a single-threaded JS event loop: s.mu is "the loop".
// Every macrotask (a timer firing, a WebSocket message, a route, a bridge
// op) runs holding it, and an async function gives it up only at its await
// points. A task is one async call chain.
//
// spawn is `void asyncFn()`: fn runs at once, under the caller's hold of the
// loop, until its first await; the caller then resumes (it still holds the
// loop) and fn continues later, re-taking the loop after each await. That
// keeps Node's order: the synchronous prefix of an async call happens before
// the caller's next statement.
type task struct {
	s       *Service
	yield   chan struct{}
	yielded bool
}

// run is one macrotask.
func (s *Service) run(fn func(*task)) {
	s.mu.Lock()
	t := &task{s: s, yielded: true}
	fn(t)
	s.mu.Unlock()
}

// spawn is `void fn()` from inside a task.
func (s *Service) spawn(fn func(*task)) {
	t := &task{s: s, yield: make(chan struct{})}
	s.flight.add()
	go func() {
		defer s.flight.done()
		fn(t)
		if t.yielded {
			s.mu.Unlock()
		} else {
			t.yielded = true
			close(t.yield)
		}
	}()
	<-t.yield
}

// await gives up the loop while f runs (nil: a bare yield) and takes it back.
func (t *task) await(f func()) {
	if !t.yielded {
		t.yielded = true
		close(t.yield) // the spawner continues, holding the loop
	} else {
		t.s.mu.Unlock()
	}
	if f != nil {
		f()
	}
	t.s.mu.Lock()
}

// sleep is `await new Promise(r => setTimeout(r, ms))`.
func (t *task) sleep(ms int64) {
	t.await(func() { time.Sleep(jsDelay(float64(ms))) })
}

// jsDelay is Node's timer delay: anything above 2^31-1 ms, below 1 or not a
// number becomes 1 ms.
func jsDelay(ms float64) time.Duration {
	if !(ms >= 1) || ms > maxTimerDelayMS {
		ms = 1
	}
	return time.Duration(ms * float64(time.Millisecond))
}

// jsTimer is a setTimeout/setInterval handle. clear() is final even when the
// timer already fired and its task waits for the loop.
type jsTimer struct {
	t       *time.Timer
	stop    chan struct{}
	cleared bool
}

func (j *jsTimer) clear() {
	if j == nil || j.cleared {
		return
	}
	j.cleared = true
	if j.t != nil {
		j.t.Stop()
	}
	if j.stop != nil {
		close(j.stop)
	}
}

// setTimeout runs fn as a macrotask after ms (Node's clamping).
func (s *Service) setTimeout(ms float64, fn func(*task)) *jsTimer {
	j := &jsTimer{}
	j.t = time.AfterFunc(jsDelay(ms), func() {
		s.flight.add()
		defer s.flight.done()
		s.run(func(t *task) {
			if j.cleared {
				return
			}
			j.cleared = true
			fn(t)
		})
	})
	return j
}

// setInterval runs fn every ms, each tick its own macrotask.
func (s *Service) setInterval(ms float64, fn func(*task)) *jsTimer {
	return s.setIntervalFrom(ms, ms, fn)
}

// setIntervalFrom waits first ms for the initial tick, then ticks every ms.
// One handle owns both phases so clear() cancels either one.
func (s *Service) setIntervalFrom(first, ms float64, fn func(*task)) *jsTimer {
	j := &jsTimer{stop: make(chan struct{})}
	d := jsDelay(ms)
	initial := jsDelay(first)
	go func() {
		tk := time.NewTicker(initial)
		defer tk.Stop()
		reset := initial != d
		for {
			select {
			case <-j.stop:
				return
			case <-tk.C:
				if reset {
					tk.Reset(d)
					reset = false
				}
				s.flight.add()
				go func() {
					defer s.flight.done()
					s.run(func(t *task) {
						if j.cleared {
							return
						}
						fn(t)
					})
				}()
			}
		}
	}()
	return j
}

// flight counts the service's goroutines that may still touch its files or
// call Node: spawned tasks (which resume after an await) and fired timers.
type flight struct {
	mu   sync.Mutex
	n    int
	zero chan struct{} // closed while n == 0
}

func (f *flight) add() {
	f.mu.Lock()
	if f.n == 0 {
		f.zero = make(chan struct{})
	}
	f.n++
	f.mu.Unlock()
}

func (f *flight) done() {
	f.mu.Lock()
	f.n--
	if f.n == 0 {
		close(f.zero)
	}
	f.mu.Unlock()
}

// wait returns once nothing is in flight, or false after d.
func (f *flight) wait(d time.Duration) bool {
	f.mu.Lock()
	if f.n == 0 {
		f.mu.Unlock()
		return true
	}
	z := f.zero
	f.mu.Unlock()
	select {
	case <-z:
		return true
	case <-time.After(d):
		return false
	}
}

// Drain waits (up to d) for tasks that were awaiting when Stop ran, so their
// last runs.json/jobs.json writes land before the caller closes the database
// or removes the directory. It reports whether everything finished.
func (s *Service) Drain(d time.Duration) bool { return s.flight.wait(d) }
