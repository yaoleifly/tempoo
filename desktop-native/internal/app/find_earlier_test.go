package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
)

// earlierRig opens a thread of 1,000 messages, held from m700 on, whose
// m350 and m900 say "pelican"; m350 says "harbour" in another place.
func earlierRig(t *testing.T) (a *App, ts *threadState, frames func(what string, cond func() bool)) {
	t.Helper()
	all := ltMsgs(0, 1000)
	all[350] = mustMsg("m350", "user", "a pelican sat by the old harbour", 350)
	all[900] = mustMsg("m900", "user", "another pelican", 900)
	srv := ltServer(t, all)
	a, ts = liveApp()
	ts.data = nil
	ch := make(chan func(), 64)
	a.post = func(fn func()) { ch <- fn }
	a.client = api.NewClient(srv.URL)
	tt := ui.NewTester(a.View, 1200, 800)
	frames = func(what string, cond func() bool) {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for !cond() {
			select {
			case fn := <-ch:
				fn()
			case <-time.After(5 * time.Millisecond):
			case <-deadline:
				t.Fatalf("timed out: %s (held %d, earlier %d, find %q %d hits)", what, len(ts.data.Messages), ts.lt.earlier, a.find.query, len(a.find.hits))
			}
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	a.openThread("t1")
	frames("the tail", func() bool { return ts.data != nil && len(ts.data.Messages) == ltTail })
	return a, ts, frames
}

func (a *App) pickFound(q string, r palThreadResult) {
	a.openPalette()
	a.pal.query = q
	r.id, r.matches = "t1", 1
	a.paletteSelect(palRow{kind: palThread, thread: &r}, false)
}

func rowInView(ts *threadState, id string) bool {
	row := indexOf(ts.data.Messages, id)
	first, last := ts.list.Visible()
	return row >= 0 && first <= row && row <= last
}

// A search result from far back in the open conversation did nothing: find
// looked only through the messages held (Discord: 云悠悠).
func TestFoundMessageFurtherBackIsFetched(t *testing.T) {
	a, ts, frames := earlierRig(t)
	a.pickFound("pelican", palThreadResult{msg: "m350", said: true})
	frames("m350 in view", func() bool { return rowInView(ts, "m350") })
	if n := len(a.find.hits); !a.find.open || n != 2 || a.find.hits[a.find.idx].id != "m350" || a.find.seek != "" {
		t.Fatalf("find open %v, %d hits at %d, still looking for %q", a.find.open, n, a.find.idx, a.find.seek)
	}
	if ts.lt.earlier != 300 {
		t.Errorf("fetched on past the message: %d left", ts.lt.earlier)
	}
	// The next one is the match in the tail.
	a.findStep(ts, 1)
	frames("m900 in view", func() bool { return rowInView(ts, "m900") })
}

// Words that stand apart in a message are nothing find could mark: the
// conversation scrolls to the message.
func TestFoundWordsApartScrollToTheMessage(t *testing.T) {
	a, ts, frames := earlierRig(t)
	a.pickFound("harbour pelican", palThreadResult{msg: "m350"})
	frames("m350 in view", func() bool { return a.td.jump == nil && rowInView(ts, "m350") })
	if a.find.open {
		t.Error("find opened on words it cannot find")
	}
	if f := a.n3aS().flash; f == nil || f.id != "m350" {
		t.Errorf("the message does not flash: %+v", f)
	}
}

// A message that is not on the conversation's path (another branch's) ends
// the search at the top, on the matches there are.
func TestFoundMessageOnAnotherBranch(t *testing.T) {
	a, ts, frames := earlierRig(t)
	a.pickFound("pelican", palThreadResult{msg: "gone", said: true})
	frames("the end of it", func() bool { return a.find.seek == "" && len(a.find.hits) > 0 })
	if ts.lt.earlier != 0 || len(a.find.hits) != 2 || a.find.idx != 0 {
		t.Errorf("earlier %d, %d hits at %d", ts.lt.earlier, len(a.find.hits), a.find.idx)
	}
	frames("m350 in view", func() bool { return rowInView(ts, "m350") })
}

// Closing find, or typing other words, ends the fetching.
func TestFoundMessageSearchStops(t *testing.T) {
	a, ts, frames := earlierRig(t)
	a.pickFound("pelican", palThreadResult{msg: "gone", said: true})
	frames("the first page", func() bool { return ts.lt.earlier == 500 })
	a.find.query = "message 95"
	frames("the typed words", func() bool { return len(a.find.hits) == 10 && !ts.lt.loading })
	if a.find.seek != "" || ts.lt.earlier < 300 {
		t.Errorf("still looking for %q, earlier %d", a.find.seek, ts.lt.earlier)
	}

	a, ts, frames = earlierRig(t)
	a.pickFound("pelican", palThreadResult{msg: "gone", said: true})
	frames("the first page", func() bool { return ts.lt.earlier == 500 })
	a.findClose()
	n := 0
	frames("a while", func() bool { n++; return n > 40 && !ts.lt.loading })
	if ts.lt.earlier < 300 {
		t.Errorf("a closed find fetched on: %d left", ts.lt.earlier)
	}
}
