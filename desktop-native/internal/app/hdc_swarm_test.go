package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A snapshot as electron/swarm/swarm.ts snapshot() writes it.
const hdcSwarmFixture = `{
 "etag":"e1","me":"coordinator","total":5,
 "swarm":{"id":"s1","title":"Ship docs","createdAt":"2026-11-25T08:00:00.000Z","updatedAt":"2026-11-25T08:05:00.000Z","done":null,
  "counts":{"members":5,"working":2,"waiting":1,"blocked":1,"starting":0,"stopped":0,"done":1,"workers":4},"stalls":0},
 "members":[
  {"name":"coordinator","role":"coordinator","pane":"p0","state":"waiting","posts":2,"channels":["main"]},
  {"name":"writer","role":"worker","pane":"p1","parent":"coordinator","state":"working","posts":1,"activity":"Editing README.md","brief":"write docs"},
  {"name":"writer-h1","role":"worker","pane":"p3","parent":"writer","state":"blocked","posts":0},
  {"name":"tester","role":"worker","pane":"p2","parent":"coordinator","state":"waiting","done":true,"posts":2},
  {"name":"ghost","role":"worker","pane":"p4","parent":"coordinator","state":"killed","posts":0}
 ],
 "posts":[
  {"seq":1,"agent":"coordinator","text":"@writer write docs","time":"2026-11-25T08:00:01.000Z","to":["writer"],"kind":"brief","refs":[]},
  {"seq":2,"agent":"tester","text":"[done] tests pass, see #1","time":"2026-11-25T08:01:00.000Z","to":["coordinator"],"kind":"done","refs":[1]},
  {"seq":3,"agent":"coordinator","text":"@you which tone?","time":"2026-11-25T08:02:00.000Z","to":["you"],"refs":[]}
 ],
 "edges":[{"from":"coordinator","to":"writer","count":1,"last":1},{"from":"tester","to":"coordinator","count":1,"last":2}],
 "channels":[{"name":"main"},{"name":"ui"}],
 "plan":{"goal":{"title":"Docs","line":"Ship the docs"},"tasks":{"writer":"README"},"threads":[{"id":"t1","title":"Writing","goal":"","tasks":["@writer"]}]}
}`

func hdcSwarmTestSnap(t *testing.T) *hdcSwarmSnap {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(hdcSwarmFixture), &v); err != nil {
		t.Fatal(err)
	}
	s, ok := hdcSwarmDecode(v)
	if !ok || s.Swarm == nil {
		t.Fatal("snapshot did not decode")
	}
	return s
}

func TestHdcSwarmDecode(t *testing.T) {
	s := hdcSwarmTestSnap(t)
	if s.Swarm.Counts["working"] != 2 || len(s.Members) != 5 || s.Posts[1].Kind != "done" || s.Posts[1].Refs[0] != 1 {
		t.Fatalf("decoded %+v", s)
	}
	if s.Plan.Goal.Title != "Docs" || s.Plan.Tasks["writer"] != "README" {
		t.Fatalf("plan %+v", s.Plan)
	}
	if got := len(s.workers()); got != 3 {
		t.Fatalf("workers = %d, want 3 (the killed one out)", got)
	}
	posts, blocked := s.needsYou()
	if posts != 1 || blocked != 1 {
		t.Fatalf("needsYou = %d, %d", posts, blocked)
	}
	var none any
	_ = json.Unmarshal([]byte(`{"swarm":null}`), &none)
	if n, ok := hdcSwarmDecode(none); !ok || n.Swarm != nil {
		t.Fatal("no swarm should decode to a nil Swarm")
	}
}

func TestHdcSwarmNeedsYouClearsAfterYouPost(t *testing.T) {
	s := hdcSwarmTestSnap(t)
	s.Posts = append(s.Posts, hdcSwarmPost{Seq: 4, Agent: "you", Text: "formal"})
	if posts, _ := s.needsYou(); posts != 0 {
		t.Fatalf("posts = %d after the person answered", posts)
	}
}

// The server says which questions are still open: a post that names the
// person is not one by itself.
func TestHdcSwarmNeedsYouFollowsTheServersAsks(t *testing.T) {
	for _, c := range []struct {
		asks string
		want int
	}{{`[]`, 0}, {`[3]`, 1}, {`[2,3]`, 2}} {
		s := hdcSwarmTestSnap(t)
		if err := json.Unmarshal([]byte(`{"asks":`+c.asks+`}`), s.Swarm); err != nil {
			t.Fatal(err)
		}
		if posts, blocked := s.needsYou(); posts != c.want || blocked != 1 {
			t.Fatalf("asks %s: needsYou = %d, %d, want %d, 1", c.asks, posts, blocked, c.want)
		}
	}
}

func TestHdcSwarmTree(t *testing.T) {
	s := hdcSwarmTestSnap(t)
	rows, depth := hdcSwarmTree(s)
	var names []string
	for _, m := range rows {
		names = append(names, m.Name)
	}
	if got := strings.Join(names, ","); got != "coordinator,writer,writer-h1,tester,ghost" {
		t.Fatalf("order %s", got)
	}
	if depth["coordinator"] != 0 || depth["writer"] != 1 || depth["writer-h1"] != 2 || depth["tester"] != 1 {
		t.Fatalf("depth %v", depth)
	}
}

func TestHdcSwarmSections(t *testing.T) {
	s := hdcSwarmTestSnap(t)
	secs := hdcSwarmSections(s)
	if len(secs) != 2 || secs[0].title != "Writing" || secs[0].members[0].Name != "writer" {
		t.Fatalf("sections %+v", secs)
	}
	var rest []string
	for _, m := range secs[1].members {
		rest = append(rest, m.Name)
	}
	if strings.Join(rest, ",") != "writer-h1,tester" {
		t.Fatalf("rest %v", rest)
	}
}

func TestHdcSwarmSpans(t *testing.T) {
	p := theme.Light()
	sp := hdcSwarmSpans(p, "[done] @writer ping @you about #12 and @#ui", "coordinator")
	var txt []string
	for _, s := range sp {
		txt = append(txt, s.Text)
	}
	if got := strings.Join(txt, "|"); got != "@writer| ping |@you| about |#12| and |@#ui" {
		t.Fatalf("spans %q", got)
	}
	if sp[2].Color != p.Primary || sp[0].Color == p.Primary {
		t.Fatal("only the mention of the person takes the primary color")
	}
	if sp[4].Color != p.MutedForeground {
		t.Fatal("a ref is muted")
	}
}

func TestHdcSwarmLayout(t *testing.T) {
	s := hdcSwarmTestSnap(t)
	r := ui.Rect{X: 0, Y: 0, W: 800, H: 560}
	n := hdcSwarmLayout(s, r)
	if n["ghost"] != nil {
		t.Fatal("a killed member is off the graph")
	}
	for _, k := range []string{"coordinator", "writer", "writer-h1", "tester", "you"} {
		if n[k] == nil {
			t.Fatalf("%s missing", k)
		}
		if n[k].x < r.X || n[k].x > r.X+r.W || n[k].y < r.Y || n[k].y > r.Y+r.H {
			t.Fatalf("%s outside the canvas: %v,%v", k, n[k].x, n[k].y)
		}
	}
	c := n["coordinator"]
	d := func(a *hdcSwarmNode) float32 { dx, dy := a.x-c.x, a.y-c.y; return dx*dx + dy*dy }
	if d(n["writer-h1"]) <= d(n["writer"]) {
		t.Fatal("a helper sits outside its worker's ring")
	}
	for a, x := range n {
		for b, y := range n {
			if a < b {
				dx, dy := x.x-y.x, x.y-y.y
				if dx*dx+dy*dy < (x.r+y.r)*(x.r+y.r) {
					t.Fatalf("%s and %s overlap", a, b)
				}
			}
		}
	}
}

func TestHdcSwarmApplyMarksArrivals(t *testing.T) {
	st := &hdcSwarmSt{}
	s := hdcSwarmTestSnap(t)
	hdcSwarmApply(st, s)
	if len(st.arrived) != 0 || st.seen != 3 || !st.jump {
		t.Fatalf("first load: arrived %v seen %d", st.arrived, st.seen)
	}
	s2 := hdcSwarmTestSnap(t)
	s2.Posts = append(s2.Posts, hdcSwarmPost{Seq: 4, Agent: "writer", To: []string{"coordinator"}})
	hdcSwarmApply(st, s2)
	if at, ok := st.arrived[4]; !ok || time.Since(at) > time.Second || len(st.arrived) != 1 {
		t.Fatalf("arrived %v", st.arrived)
	}
}

// A post reads from the top: its author's avatar stands beside the name
// however long the post is, not halfway down it (the row centred its
// children, so a long brief had its avatar in the middle of the text).
func TestHdcSwarmPostAvatarAtTheTop(t *testing.T) {
	p := canvasPalette(theme.Dark())
	ps := &hdcPaneSt{}
	ps.swarm.postW = 700
	long := strings.TrimSpace(strings.Repeat("Read the brief first, then take the upload limit from end to end. ", 40))
	s := &hdcSwarmSnap{Me: "coordinator"}
	posts := []*hdcSwarmPost{
		{Seq: 1, Agent: "coordinator", Kind: "brief", Text: long, Time: "2026-11-25T08:00:01.000Z"},
		{Seq: 2, Agent: "tester", Text: "short", Time: "2026-11-25T08:09:01.000Z"},
	}
	var a *App
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c.Key("col")).FillWidth().Children(func() {
			for _, pp := range posts {
				ui.Column(c.Key("p" + pp.Agent)).FillWidth().Children(func() { a.hdcSwarmPostRow(c, p, ps, s, pp, false) })
			}
		})
	}, 700, 1400)
	tt.Frame()
	level := func(initial, name string) {
		t.Helper()
		av, ok1 := tt.Find(initial)
		n, ok2 := tt.Find(name)
		if !ok1 || !ok2 {
			t.Fatalf("%s: avatar %v, name %v; texts %q", name, ok1, ok2, tt.Texts())
		}
		if d := (av.Y + av.H/2) - (n.Y + n.H/2); d < -6 || d > 6 {
			t.Errorf("%s: the avatar's letter is %.1f below its name, want it level", name, d)
		}
	}
	level("C", "coordinator")
	level("T", "tester")
	// The long one is cut short, and opens and closes in place.
	before, _ := tt.Find("tester")
	if err := tt.Click("More"); err != nil {
		t.Fatal(err)
	}
	after, _ := tt.Find("tester")
	if after.Y <= before.Y+20 {
		t.Errorf("More moved the next post from %.1f to %.1f, want it well down", before.Y, after.Y)
	}
	level("C", "coordinator")
	if err := tt.Click("Show less"); err != nil {
		t.Fatal(err)
	}
	if back, _ := tt.Find("tester"); back.Y != before.Y {
		t.Errorf("Show less left the next post at %.1f, want %.1f", back.Y, before.Y)
	}
}

func TestHdcSwarmGrouped(t *testing.T) {
	at := func(agent, kind, tm string) *hdcSwarmPost {
		return &hdcSwarmPost{Agent: agent, Kind: kind, Time: "2026-11-25T08:" + tm + ".000Z"}
	}
	first := at("coordinator", "brief", "00:00")
	for _, c := range []struct {
		name string
		prev *hdcSwarmPost
		pp   *hdcSwarmPost
		want bool
	}{
		{"the first post", nil, first, false},
		{"a round of briefs", first, at("coordinator", "brief", "01:00"), true},
		{"later", first, at("coordinator", "brief", "02:30"), false},
		{"someone else", first, at("api", "brief", "00:10"), false},
		{"a brief, then talk", first, at("coordinator", "", "00:10"), false},
		{"talk", at("api", "", "00:00"), at("api", "", "00:10"), true},
		{"two done posts", at("api", "done", "00:00"), at("api", "done", "00:10"), false},
	} {
		if got := hdcSwarmGrouped(c.prev, c.pp); got != c.want {
			t.Errorf("%s: grouped = %v, want %v", c.name, got, c.want)
		}
	}
}

// The names in the graph keep off the other members and each other, and off
// the lines wherever there is a side without one.
func TestHdcSwarmLabelSpots(t *testing.T) {
	s := hdcSwarmTestSnap(t)
	r := ui.Rect{W: 860, H: 560}
	nodes := hdcSwarmLayout(s, r)
	width := func(name string) float32 { return float32(len(name)) * 7 }
	spots := hdcSwarmLabelSpots(nodes, s.Edges, r, width)
	if len(spots) != len(nodes) {
		t.Fatalf("%d names for %d members", len(spots), len(nodes))
	}
	for k, at := range spots {
		if at.crossed {
			t.Errorf("a line runs through %s at %+v", k, at.Rect)
		}
		if at.X < r.X || at.Y < r.Y || at.X+at.W > r.X+r.W || at.Y+at.H > r.Y+r.H {
			t.Errorf("%s is out of the panel: %+v", k, at.Rect)
		}
		for o, n := range nodes {
			ex, ey := max(at.X-n.x, 0, n.x-at.X-at.W), max(at.Y-n.y, 0, n.y-at.Y-at.H)
			if ex*ex+ey*ey < n.r*n.r {
				t.Errorf("%s's name is on %s's circle", k, o)
			}
			if b := spots[o]; o != k && at.X < b.X+b.W && b.X < at.X+at.W && at.Y < b.Y+b.H && b.Y < at.Y+at.H {
				t.Errorf("the names %s and %s overlap", k, o)
			}
		}
	}
}

// The members' dots and the graph's breathe, and hold still for someone who
// asked for less motion.
func TestHdcSwarmStillUnderReduceMotion(t *testing.T) {
	p := canvasPalette(theme.Dark())
	s := hdcSwarmTestSnap(t)
	for _, still := range []bool{false, true} {
		st := &hdcSwarmSt{}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() { hdcSwarmGraph(c, p, st, s) })
		}, 860, 560)
		tt.SetPreferences(ui.Preferences{ReduceMotion: still})
		tt.Frame()
		if tt.FramePending() == still {
			t.Errorf("reduce motion %v: frame pending %v", still, !still)
		}
	}
}
