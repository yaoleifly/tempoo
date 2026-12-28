package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// artGMany is the Commit tab of a repository with a lot of changed files.
type artGMany struct {
	a    *App
	s    *artState
	tt   *ui.Tester
	st   api.ArtGitStatus
	list ui.Rect // where the list is in the window
	most int     // the most rows one build made since it was last cleared
}

// picture is the dock as it is drawn: next to it a caret blinks.
func (m *artGMany) picture() *image.RGBA {
	im := m.tt.Image()
	return im.SubImage(image.Rect(int(m.list.X)*im.Rect.Dx()/1300, 0, im.Rect.Max.X, im.Rect.Max.Y)).(*image.RGBA)
}

// samePicture reports whether two pictures of the dock are the same.
func samePicture(a, b *image.RGBA) bool {
	if a.Rect != b.Rect {
		return false
	}
	for y := a.Rect.Min.Y; y < a.Rect.Max.Y; y++ {
		p, q := a.PixOffset(a.Rect.Min.X, y), b.PixOffset(b.Rect.Min.X, y)
		if !bytes.Equal(a.Pix[p:p+4*a.Rect.Dx()], b.Pix[q:q+4*b.Rect.Dx()]) {
			return false
		}
	}
	return true
}

// artGManyStatus is a status with that many files in each section: folders
// some levels deep, as a build folder that isn't ignored has them.
func artGManyStatus(conflicted, staged, unstaged int) api.ArtGitStatus {
	b := "main"
	st := api.ArtGitStatus{IsGitRepo: true, Branch: &b}
	add := func(to *[]api.ArtGitChange, n int, dir string, staged bool) {
		for i := range n {
			c := api.ArtGitChange{Path: fmt.Sprintf("%s/pkg-%02d/src/module-%d/file-%d.min.js", dir, i%37, i%211, i), Status: "untracked", Staged: staged}
			if i%3 == 1 {
				c.Status = "modified"
			}
			*to = append(*to, c)
		}
	}
	add(&st.Conflicted, conflicted, "conflict", false)
	add(&st.Staged, staged, "dist", true)
	add(&st.Unstaged, unstaged, "build", false)
	return st
}

func newArtGMany(t *testing.T, st api.ArtGitStatus) *artGMany {
	t.Helper()
	m := &artGMany{st: st}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "/git/status"):
			json.NewEncoder(w).Encode(m.st)
		case strings.HasSuffix(p, "/git/log"):
			json.NewEncoder(w).Encode(map[string]any{"commits": []any{}})
		default:
			json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	t.Cleanup(srv.Close)
	m.a, _ = liveApp()
	m.a.client = api.NewClient(srv.URL)
	m.tt = ui.NewTester(func(c *ui.Context) {
		g := &m.a.artS().gitp
		g.rowsBuilt = 0
		m.a.View(c)
		m.list, m.most = g.sc.Bounds(c), max(m.most, g.rowsBuilt)
	}, 1300, 800)
	m.frames(3)
	m.s = m.a.artS()
	m.s.wsID, m.s.threadID = "w1", m.a.current
	m.a.artSetTab(artTabCommit)
	return m
}

func (m *artGMany) frames(n int) {
	for range n {
		m.tt.Advance(16 * time.Millisecond)
		m.tt.Frame()
	}
}

func (m *artGMany) open(t *testing.T) {
	t.Helper()
	m.a.artSetOpen(true)
	for end := time.Now().Add(60 * time.Second); m.s.gitp.status == nil || !m.s.gitp.histLoaded; m.frames(1) {
		if time.Now().After(end) {
			t.Fatal("no git status")
		}
		time.Sleep(2 * time.Millisecond)
	}
	m.frames(40)
}

// whole builds every row while do runs.
func (m *artGMany) whole(do func()) {
	was := artGWindowMin
	defer func() { artGWindowMin = was }()
	artGWindowMin = 1 << 30
	do()
}

// The Commit tab with only the rows near the view built looks as it does
// with all of them, wherever it is scrolled and whichever sections are
// open, and builds a few screens of them at most.
func TestArtGitRowsNearTheView(t *testing.T) {
	m := newArtGMany(t, artGManyStatus(90, 500, 900))
	m.open(t)
	g := &m.s.gitp
	view := m.list.H
	if view < 200 || m.list.X < 300 {
		t.Fatalf("the list is at %v", m.list)
	}
	same := func(step string) {
		t.Helper()
		m.frames(3)
		m.tt.Advance(time.Second)
		m.frames(2)
		m.most = 0
		m.tt.Frame()
		built, few, maxY := m.most, m.picture(), g.sc.MaxY
		var all *image.RGBA
		m.whole(func() { m.frames(2); all = m.picture() })
		if g.sc.MaxY != maxY {
			t.Errorf("%s: goes down to %v, %v built whole", step, maxY, g.sc.MaxY)
		}
		if built == 0 {
			t.Errorf("%s: no rows", step)
		}
		if limit := 4 * (3*int(view/artGRowH) + 3); built > limit {
			t.Errorf("%s: %d rows built, want %d at most", step, built, limit)
		}
		if !samePicture(few, all) {
			t.Errorf("%s: not the picture of the list built whole", step)
		}
	}
	same("top")
	for _, y := range []float32{300, 1900, 2160 + 500, 90*artGRowH + 500*artGRowH - 100, 20000, 1e9, 9000, 0} {
		g.sc.Y = y
		same("at " + strconv.Itoa(int(y)))
	}
	// A step lands on its rows in that very frame.
	g.sc.Y = 15000
	m.tt.Frame()
	once := m.picture()
	m.whole(func() { m.frames(1) })
	if !samePicture(once, m.picture()) {
		t.Error("a jump shows its rows a frame late")
	}
	// What is above goes away at once: the rows are there a frame later.
	for _, closed := range []*bool{&g.conflictClosed, &g.stagedClosed} {
		g.sc.Y = 1500
		m.frames(2)
		*closed = true
		m.tt.Frame()
		m.tt.Frame()
		got := m.picture()
		m.whole(func() { m.frames(2) })
		if !samePicture(got, m.picture()) {
			t.Error("a section closed above: the rows are not there after two frames")
		}
		same("closed")
	}
}

// ALMA_GITP_BENCH=1: what the tab costs with this many files, built whole
// (before) and near the view (after).
func TestArtGitManyBench(t *testing.T) {
	if os.Getenv("ALMA_GITP_BENCH") == "" {
		t.Skip("ALMA_GITP_BENCH")
	}
	n, _ := strconv.Atoi(os.Getenv("ALMA_GITP_FILES"))
	if n == 0 {
		n = 29734
	}
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	run := func(label string) {
		m := newArtGMany(t, artGManyStatus(0, 0, n))
		var a, b runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&a)
		first := time.Duration(0)
		m.a.artSetOpen(true)
		for end := time.Now().Add(120 * time.Second); m.s.gitp.status == nil && time.Now().Before(end); {
			time.Sleep(2 * time.Millisecond)
			t0 := time.Now()
			m.frames(1)
			first = max(first, time.Since(t0))
		}
		for range 5 {
			t0 := time.Now()
			m.frames(1)
			first = max(first, time.Since(t0))
		}
		runtime.ReadMemStats(&b)
		openMB := float64(b.TotalAlloc-a.TotalAlloc) / 1e6
		m.frames(20)
		g := &m.s.gitp
		var ts []time.Duration
		runtime.GC()
		runtime.ReadMemStats(&a)
		const frames = 60
		for i := range frames {
			g.sc.Y = float32(i * 120)
			t0 := time.Now()
			m.frames(1)
			ts = append(ts, time.Since(t0))
		}
		runtime.ReadMemStats(&b)
		sort.Slice(ts, func(i, j int) bool { return ts[i] < ts[j] })
		mallocs, kb := (b.Mallocs-a.Mallocs)/frames, (b.TotalAlloc-a.TotalAlloc)/frames/1024
		runtime.GC()
		runtime.ReadMemStats(&b)
		fmt.Printf("GITP %s files=%d worst opening frame %.1f ms, opening allocates %.0f MB; scrolling: median %.2f ms, worst %.2f ms, %d allocations and %d KB a frame; held %.0f MB\n",
			label, n, ms(first), openMB, ms(ts[frames/2]), ms(ts[frames-1]), mallocs, kb, float64(b.HeapAlloc)/1e6)
	}
	if os.Getenv("ALMA_GITP_BENCH") == "whole" {
		artGWindowMin = 1 << 30
		run("whole")
		return
	}
	run("near")
}
