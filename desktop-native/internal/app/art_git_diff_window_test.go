package app

import (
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

// artGDiffText is the diff of files of that many lines, in hunks of 40,
// with a wide line, one in Chinese and tabs here and there.
func artGDiffText(lines ...int) string {
	var b strings.Builder
	for i, n := range lines {
		fmt.Fprintf(&b, "diff --git a/src/file-%d.go b/src/file-%d.go\nindex 1111111..2222222 100644\n--- a/src/file-%d.go\n+++ b/src/file-%d.go\n", i, i, i, i)
		at := 1
		for l := range n {
			if l%40 == 0 {
				size := min(40, n-l)
				fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@ func part%d(c *Context) error {\n", at, size, at, size, l/40)
				at += 100
			}
			switch {
			case l == n*2/3:
				fmt.Fprintf(&b, "+\t// line %d of file %d %s end\n", l, i, strings.Repeat("a long line ", 14))
			case l%17 == 5:
				fmt.Fprintf(&b, "-\told := \"第 %d 行，已经删掉\" // file %d\n", l, i)
			case l%5 == 1:
				fmt.Fprintf(&b, "+\tvalue%d := compute(%d, \"text\") // file %d\n", l, l, i)
			default:
				fmt.Fprintf(&b, " \treturn keep(%d) // file %d\n", l, i)
			}
		}
	}
	return b.String()
}

// artGDiffs is the Commit tab with a diff open.
type artGDiffs struct {
	a    *App
	s    *artState
	tt   *ui.Tester
	view ui.Rect // where the diff is in the window
	most int     // the most lines one build made since it was last cleared
}

func newArtGDiffs(t *testing.T, diff string) *artGDiffs {
	t.Helper()
	m := &artGDiffs{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		b := "main"
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "/git/status"):
			json.NewEncoder(w).Encode(api.ArtGitStatus{IsGitRepo: true, Branch: &b, Unstaged: []api.ArtGitChange{{Path: "src/file-0.go", Status: "modified"}}})
		case strings.HasSuffix(p, "/git/log"):
			json.NewEncoder(w).Encode(map[string]any{"commits": []any{}})
		case strings.HasSuffix(p, "/git/diff"):
			json.NewEncoder(w).Encode(map[string]any{"diff": diff})
		case strings.Contains(p, "/git/commit/"):
			d := api.ArtGitCommitDetail{Diff: diff, Body: "Why it was done.\n\nIn two paragraphs."}
			d.Hash, d.ShortHash, d.Message, d.Author, d.AuthorEmail, d.Date = "abc1234def", "abc1234", "A large commit", "Someone", "someone@example.com", "2026-01-02T03:04:05Z"
			json.NewEncoder(w).Encode(d)
		default:
			json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	t.Cleanup(srv.Close)
	m.a, _ = liveApp()
	m.a.client = api.NewClient(srv.URL)
	m.tt = ui.NewTester(func(c *ui.Context) {
		artGLinesBuilt = 0
		m.a.View(c)
		m.most = max(m.most, artGLinesBuilt)
		if g := &m.a.artS().gitp; g.selCommit != "" {
			m.view = g.detailSc.Bounds(c)
		} else {
			m.view = g.fileSc.Bounds(c)
		}
	}, 1300, 800)
	m.frames(3)
	m.s = m.a.artS()
	m.s.wsID, m.s.threadID = "w1", m.a.current
	m.a.artSetTab(artTabCommit)
	m.a.artSetOpen(true)
	m.until(t, func() bool { return m.s.gitp.status != nil && m.s.gitp.histLoaded })
	m.frames(40)
	return m
}

func (m *artGDiffs) frames(n int) {
	for range n {
		m.tt.Advance(16 * time.Millisecond)
		m.tt.Frame()
	}
}

func (m *artGDiffs) until(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(60 * time.Second); !ok(); m.frames(1) {
		if time.Now().After(end) {
			t.Fatal("timed out")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// openFile opens the changed file's diff, openCommit the commit.
func (m *artGDiffs) openFile(t *testing.T) *ui.ScrollState {
	t.Helper()
	g := &m.s.gitp
	g.selFile = &api.ArtGitChange{Path: "src/file-0.go", Status: "modified"}
	m.frames(1)
	m.until(t, func() bool { return !g.fileBusy2 })
	m.frames(3)
	return &g.fileSc
}

func (m *artGDiffs) openCommit(t *testing.T) *ui.ScrollState {
	t.Helper()
	g := &m.s.gitp
	g.selCommit = "abc1234def"
	m.frames(1)
	m.until(t, func() bool { return !g.detailBusy })
	m.frames(3)
	return &g.detailSc
}

// whole builds every line while do runs.
func (m *artGDiffs) whole(do func()) {
	was := artGDiffMin
	defer func() { artGDiffMin = was }()
	artGDiffMin = 1 << 30
	do()
}

// picture is the diff as it is drawn: elsewhere a caret blinks.
func (m *artGDiffs) picture() *image.RGBA {
	im := m.tt.Image()
	k := im.Rect.Dx() / 1300
	return im.SubImage(image.Rect(int(m.view.X)*k, int(m.view.Y)*k, int(m.view.X+m.view.W)*k, int(m.view.Y+m.view.H)*k)).(*image.RGBA)
}

// A diff with only the lines near the view built looks as it does with all
// of them and scrolls as far, wherever it is scrolled, and builds a few
// screens of them at most.
func TestArtGitDiffNearTheView(t *testing.T) {
	check := func(t *testing.T, m *artGDiffs, sc *ui.ScrollState) {
		t.Helper()
		at := func(x, y float32) {
			sc.X, sc.Y = x, y
			m.frames(1)
			m.most = 0
			m.frames(2)
			near, nx, ny := m.picture(), sc.MaxX, sc.MaxY
			if m.most > 170 {
				t.Errorf("at %v: %d lines built", y, m.most)
			}
			m.whole(func() {
				m.frames(2)
				if nx != sc.MaxX || ny != sc.MaxY {
					t.Errorf("at %v: scrolls to %v, %v; whole, to %v, %v", y, nx, ny, sc.MaxX, sc.MaxY)
				}
				if !samePicture(near, m.picture()) {
					t.Errorf("at %v, %v: looks other than built whole", x, y)
				}
			})
			m.frames(1)
		}
		end := sc.MaxY
		if end < 5000 {
			t.Fatalf("the diff scrolls %v only", end)
		}
		for _, y := range []float32{0, 137, 760.5, 1501, end * 0.37, end * 0.5, end * 0.77, end - 333, end} {
			at(0, y)
		}
		at(sc.MaxX, end*0.6)
		at(0, end*0.6)
		// Thrown a long way: the frame after builds what is there.
		sc.Y = 0
		m.frames(2)
		sc.Y = end * 0.9
		m.frames(1)
		near := m.picture()
		m.whole(func() {
			m.frames(2)
			if !samePicture(near, m.picture()) {
				t.Error("the first frame there looks other than built whole")
			}
		})
	}
	t.Run("file", func(t *testing.T) {
		m := newArtGDiffs(t, artGDiffText(1900))
		check(t, m, m.openFile(t))
	})
	t.Run("commit", func(t *testing.T) {
		m := newArtGDiffs(t, artGDiffText(480, 12, 0, 700, 300, 41, 5, 260, 420, 90, 900, 33))
		check(t, m, m.openCommit(t))
	})
	t.Run("commit of many files", func(t *testing.T) {
		n := make([]int, 400)
		for i := range n {
			n[i] = 1 + i%9
		}
		m := newArtGDiffs(t, artGDiffText(n...))
		check(t, m, m.openCommit(t))
	})
}

// A file in the commit's list scrolls to its diff, however far it is.
func TestArtGitDiffListJumps(t *testing.T) {
	n := make([]int, 40)
	for i := range n {
		n[i] = 30 + i%50
	}
	m := newArtGDiffs(t, artGDiffText(n...))
	sc := m.openCommit(t)
	for _, i := range []int{31, 2, 39, 0, 17} {
		sc.Y = 0
		m.frames(3)
		m.s.gitp.detailJump = fmt.Sprintf("src/file-%d.go", i)
		m.frames(3)
		near, y := m.picture(), sc.Y
		m.whole(func() {
			sc.Y = 0
			m.frames(3)
			m.s.gitp.detailJump = fmt.Sprintf("src/file-%d.go", i)
			m.frames(3)
			if y != sc.Y || y == 0 && i > 2 {
				t.Errorf("file %d: scrolled to %v; built whole, to %v", i, y, sc.Y)
			}
			if !samePicture(near, m.picture()) {
				t.Errorf("file %d: looks other than built whole", i)
			}
		})
	}
}

// Text selected in a diff stays selected, and is copied whole, with lines
// between its ends and the ends themselves scrolled out of view.
func TestArtGitDiffSelectsPastTheView(t *testing.T) {
	mod := ui.Cmd
	for _, kind := range []string{"file", "commit"} {
		t.Run(kind, func(t *testing.T) {
			// What it copies, near and whole.
			run := func(do func(m *artGDiffs, sc *ui.ScrollState)) string {
				m := newArtGDiffs(t, artGDiffText(480))
				sc := m.openFile(t)
				if kind == "commit" {
					m.s.gitp.selFile = nil
					sc = m.openCommit(t)
				}
				sc.Y = 300
				m.frames(3)
				do(m, sc)
				m.frames(2)
				m.tt.Key(mod, ui.KeyC)
				m.frames(1)
				return m.tt.Clipboard()
			}
			same := func(what string, least int, do func(m *artGDiffs, sc *ui.ScrollState)) {
				t.Helper()
				near := run(do)
				was := artGDiffMin
				artGDiffMin = 1 << 30
				whole := run(do)
				artGDiffMin = was
				if near != whole {
					t.Errorf("%s: copies %d lines, whole %d", what, strings.Count(near, "\n")+1, strings.Count(whole, "\n")+1)
					if d := os.Getenv("ALMA_DIFFW_OUT"); d != "" {
						os.WriteFile(d+"/near.txt", []byte(near), 0o600)
						os.WriteFile(d+"/whole.txt", []byte(whole), 0o600)
					}
				}
				if n := strings.Count(whole, "\n") + 1; n < least {
					t.Errorf("%s: copies only %d lines", what, n)
				}
				last := -1
				for _, l := range strings.Split(near, "\n") {
					if _, n, ok := strings.Cut(l, "return keep("); ok {
						n, _, _ = strings.Cut(n, ")")
						at, err := strconv.Atoi(n)
						if err != nil {
							continue // the selection starts or ends in it
						}
						if at <= last {
							t.Fatalf("%s: copies line %d after line %d", what, at, last)
						}
						last = at
					}
				}
			}
			spot := func(m *artGDiffs, down float32) (float32, float32) { return m.view.X + 80, m.view.Y + down }
			same("Shift and a click far below", 200, func(m *artGDiffs, sc *ui.ScrollState) {
				m.tt.ClickAt(spot(m, 200))
				m.frames(1)
				for range 40 {
					sc.Y += 110
					m.frames(1)
				}
				x, y := spot(m, 300)
				m.tt.ClickAtWith(ui.Shift, x, y)
			})
			same("a drag, then scrolled away", 5, func(m *artGDiffs, sc *ui.ScrollState) {
				x, y := spot(m, 200)
				m.tt.Press(x, y)
				m.tt.Move(x+60, y+60)
				m.tt.Move(x+90, y+130)
				m.tt.Release(x+90, y+130)
				m.frames(1)
				for range 40 {
					sc.Y += 110
					m.frames(1)
				}
			})
			same("Select All", 480, func(m *artGDiffs, sc *ui.ScrollState) {
				m.tt.ClickAt(spot(m, 200))
				m.frames(1)
				m.tt.Key(mod, ui.KeyA)
			})
		})
	}
}

// ALMA_DIFFW_BENCH=whole|near measures scrolling a diff of 1,900 lines.
func TestArtGitDiffWindowBench(t *testing.T) {
	how := os.Getenv("ALMA_DIFFW_BENCH")
	if how == "" {
		t.Skip("ALMA_DIFFW_BENCH")
	}
	if how == "whole" {
		artGDiffMin = 1 << 30
	}
	for _, kind := range []string{"file", "commit"} {
		diff := artGDiffText(1900)
		if kind == "commit" {
			diff = artGDiffText(480, 12, 0, 300, 41, 5, 260, 420, 90, 290, 33)
		}
		m := newArtGDiffs(t, diff)
		var ts []time.Duration
		first := time.Now()
		sc := (*ui.ScrollState)(nil)
		if kind == "file" {
			sc = m.openFile(t)
		} else {
			sc = m.openCommit(t)
		}
		open := time.Since(first)
		var a, b runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&a)
		const frames = 120
		for i := range frames {
			sc.Y = float32(i * 120)
			t0 := time.Now()
			m.frames(1)
			ts = append(ts, time.Since(t0))
		}
		runtime.ReadMemStats(&b)
		sort.Slice(ts, func(i, j int) bool { return ts[i] < ts[j] })
		ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
		fmt.Printf("DIFFW %s %s: opening %.0f ms; scrolling: median %.2f ms, worst %.2f ms, %d allocations and %d KB a frame\n",
			how, kind, ms(open), ms(ts[frames/2]), ms(ts[frames-1]), (b.Mallocs-a.Mallocs)/frames, (b.TotalAlloc-a.TotalAlloc)/frames/1024)
	}
}
