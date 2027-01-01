package app

import (
	"encoding/json"
	"image"
	"image/png"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The sidebar's groups — Bots, Rooms, Pinned, smart categories, projects,
// GTD lists — are one list, so their headers keep one grid. These tests look
// at what is drawn: where the arrow's ink stands, where the name starts,
// where the counts and buttons end (user feedback: 「这里都没有靠左对齐呀」).

// shgApp is one sidebar with every kind of group in it, in the given mode.
func shgApp(t *testing.T, mode string) *App {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", t.TempDir()+"/ui-prefs.json")
	smart := api.SmartCategoriesState{Version: 1,
		Categories: []api.SmartCategory{{ID: "c1", Name: "Web work", Icon: "code", Order: 0}, {ID: "c2", Name: "Misc tasks", Icon: "sparkles", Order: 1}},
		Assignments: map[string]api.SmartAssignment{
			"t1": {CategoryID: "c1"}, "t2": {CategoryID: "c1"}, "t3": {CategoryID: "c2"},
		}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "smart-categories") {
			_ = json.NewEncoder(w).Encode(smart)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	a, _ := liveApp()
	a.client = api.NewClient(srv.URL)
	a.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", hdmRemote(), hdsPrefs{})
	a.sidebarMode, a.sidebarShown = mode, true
	a.sbInit()
	now := time.Now().UTC()
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	ws := func(id, name string) api.Workspace {
		return api.Workspace{ID: id, Name: name, Path: "/src/" + name, ShowInList: true, CreatedAt: at(0), UpdatedAt: at(0)}
	}
	a.sb.workspaces = []api.Workspace{ws("p1", "Lantern"), ws("p2", "Harbor")}
	a.sb.lp.labels.list = []api.UISThreadLabel{{ID: "l1", Name: "Weekend", Color: "#ef4444"}}
	for _, k := range []string{"favorites", "inbox", "label:l1"} {
		a.sb.gtdOpen[k] = true
	}
	a.threads = nil
	slot := 1
	for i, r := range []struct {
		title, status, ws string
		fav               bool
		pin               *int
		labels            []string
	}{
		{"Fix the hero animation", "inbox", "p1", true, nil, []string{"l1"}},
		{"Ship the pricing page", "inbox", "p1", false, nil, nil},
		{"Cart totals round wrong", "in_progress", "p2", false, nil, nil},
		{"Release notes", "inbox", "", false, &slot, nil},
		{"Backup cron", "inbox", "p2", false, nil, nil},
	} {
		meta, _ := json.Marshal(map[string]any{"gtdStatus": r.status, "labelIds": r.labels})
		x := api.Thread{ID: "t" + itoa(i+1), Title: r.title, UpdatedAt: at(time.Duration(i) * time.Minute), IsFavorited: r.fav, SidebarPinSlot: r.pin, Metadata: meta}
		if r.ws != "" {
			w := r.ws
			x.WorkspaceID = &w
		}
		a.threads = append(a.threads, x)
	}
	a.current = "t1"
	a.state("t1").data = &api.ThreadWithMessages{Thread: a.threads[0]}
	a.sb.projCollapsed = map[string]bool{"p2": true}
	a.sb.proj.rev++

	dm := "t1"
	a.bots.loaded = true
	a.bots.bots = []api.BotProfile{{ID: "b1", Slug: "alma", Name: "Mochi", Color: "#8b7cf6", IsDefault: true, Enabled: true, DmThreadID: &dm}}
	a.bots.rooms = []api.BotRoom{{ThreadID: "room1", Title: "Design room"}}
	uiSet := map[string]any{sbBotsUIKey: map[string]any{"bots": true, "rooms": false}}
	a.rcRoot().settingsTree = map[string]any{"ui": uiSet}
	if mode == "simple" { // a chat group, and a chat at work
		for i := range a.threads {
			if id := a.threads[i].ID; id == "t3" || id == "t5" {
				a.threads[i].Metadata = json.RawMessage(`{"threadGroup":{"id":"grp1","name":"Web shop"}}`)
			}
		}
		a.generating["t2"] = true
		prev := inbox
		inbox = inboxState{read: true, open: true}
		t.Cleanup(func() { inbox = prev })
	}

	sm := &a.sb.smart
	sm.loaded = true
	sm.state = smart
	sm.collapsed = map[string]bool{"c2": true, sbUncat: true}
	sm.rev++
	a.sbTouch()
	return a
}

// shgSet puts one group of settings into the app's tree.
func shgSet(a *App, key string, v map[string]any) {
	tree := a.rcRoot().settingsTree
	cur, _ := tree[key].(map[string]any)
	if cur == nil {
		cur = map[string]any{}
	}
	maps.Copy(cur, v)
	tree[key] = cur
}

// shgHerdr is the whole window with a herdr behind it: its side in the given
// look, or ("merged") its agents in Alma's own list.
func shgHerdr(t *testing.T, look string, dark bool) (*App, *ui.Tester) {
	t.Helper()
	var snap struct {
		Version    string           `json:"version"`
		Workspaces []map[string]any `json:"workspaces"`
		Tabs       []map[string]any `json:"tabs"`
		Panes      []map[string]any `json:"panes"`
	}
	snap.Version = "1"
	for _, w := range []string{"alma", "site"} {
		snap.Workspaces = append(snap.Workspaces, map[string]any{"workspace_id": "w-" + w, "label": w, "tab_count": 2})
	}
	for i, x := range [][3]string{
		{"alma", "/Users/me/code/alma", "Plan the release"}, {"alma", "/Users/me/code/alma/server", "Move the queue to SQLite"},
		{"site", "/Users/me/code/site", "Rewrite the pricing page"}, {"site", "/Users/me/code/site", "Compare the two mock-ups"},
	} {
		n := itoa(i + 1)
		snap.Tabs = append(snap.Tabs, map[string]any{"tab_id": "h" + n, "workspace_id": "w-" + x[0], "number": i + 1, "label": ""})
		snap.Panes = append(snap.Panes, map[string]any{"pane_id": "p" + n, "tab_id": "h" + n, "workspace_id": "w-" + x[0], "cwd": x[1],
			"agent": "claude", "agent_status": "idle", "terminal_title_stripped": x[2]})
	}
	js := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/herdr/info":
			js(w, map[string]any{"online": true})
		case "/api/herdr/groups":
			g := map[string]any{"id": "grp1", "name": "Web shop"}
			js(w, map[string]any{"groups": map[string]any{"h3": g, "h4": g}})
		case "/api/herdr/smart-categories", "/api/herdr/smart-categories/classify":
			js(w, herdr.SmartCategoriesState{Version: 1,
				Categories: []herdr.SmartCategory{{ID: "c1", Name: "Releases", Icon: "rocket"}, {ID: "c2", Name: "Design work", Icon: "palette", Order: 1}},
				Assignments: map[string]herdr.SmartAssignment{
					"h1": {CategoryID: "c1"}, "h3": {CategoryID: "c2"}, "h4": {CategoryID: "c2"},
				}})
		case "/ws/herdr":
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.CloseNow()
			for _, m := range []any{map[string]any{"type": "herdr", "online": true}, map[string]any{"type": "snapshot", "snapshot": snap}} {
				b, _ := json.Marshal(m)
				_ = c.Write(r.Context(), websocket.MessageText, b)
			}
			for {
				if _, _, err := c.Read(r.Context()); err != nil {
					return
				}
			}
		default:
			js(w, map[string]any{})
		}
	}))
	t.Cleanup(srv.Close)

	a := shgApp(t, "simple")
	a.hds.reg = nil
	posts := make(chan func(), 1024)
	a.post = func(fn func()) {
		select {
		case posts <- fn:
		default:
		}
	}
	drain := func() {
		for {
			select {
			case fn := <-posts:
				fn()
			default:
				return
			}
		}
	}
	a.hdsConnect(srv.URL)
	(<-posts)()
	t.Cleanup(a.hds.reg.Close)
	a.hds.foldedRead, a.hds.wsStyle = true, hdsWsFilter
	switch look {
	case "smart":
		a.hds.bySmart = true
	case "workspace":
		a.hds.byWorkspace = true
	case "tree":
		a.hds.wsStyle = hdsWsTree
	case "merged":
		shgSet(a, "ui", map[string]any{"sidebarMergeAgents": true})
	}
	if look != "merged" {
		a.navigate(a.hdsSidePath(true))
	}
	tt := ui.NewTester(a.View, 1100, 860)
	tt.SetScale(2)
	tt.SetDark(dark)
	ready := func() bool {
		st := a.hdsSelected().State
		return st.HerdrOnline && len(st.Snapshot.Tabs) == 4 && len(st.Groups) == 2 && (st.SmartCategories != nil || look != "smart")
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		drain()
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		drain()
		if ready() {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the fake herdr never came online: %+v", a.hdsSelected().State)
		}
	}
	for range 40 {
		drain()
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	drain()
	return a, tt
}

func shgTester(a *App, dark bool) *ui.Tester {
	tt := ui.NewTester(a.View, 1100, 860)
	tt.SetScale(2)
	tt.SetDark(dark)
	shgSettle(tt)
	return tt
}

func shgSettle(tt *ui.Tester) {
	for range 40 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
}

// shgShot keeps the whole window as a picture when ALMA_HEAD_SHOTS names a
// folder.
func shgShot(t *testing.T, img image.Image, name string) {
	t.Helper()
	dir := os.Getenv("ALMA_HEAD_SHOTS")
	if dir == "" {
		return
	}
	f, err := os.Create(dir + "/" + name + ".png")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func TestSbHeadShots(t *testing.T) {
	if os.Getenv("ALMA_HEAD_SHOTS") == "" {
		t.Skip("ALMA_HEAD_SHOTS not set")
	}
	for _, dark := range []bool{true, false} {
		tail := "-light"
		if dark {
			tail = "-dark"
		}
		for _, mode := range []string{"smart", "project", "gtd", "simple"} {
			shgShot(t, shgTester(shgApp(t, mode), dark).Image(), mode+tail)
		}
		for _, look := range []string{"smart", "workspace", "tree"} {
			_, tt := shgHerdr(t, look, dark)
			shgShot(t, tt.Image(), "herdr-"+look+tail)
		}
		_, tt := shgHerdr(t, "merged", dark)
		shgShot(t, tt.Image(), "merged"+tail)
		shgShot(t, newHdsComputersRig(t, dark).tt.Image(), "computers"+tail)
		a := shgApp(t, "smart")
		shgSet(a, "themeConfig", map[string]any{"lightTheme": "win98", "darkTheme": "longhorn-dark"})
		shgShot(t, shgTester(a, dark).Image(), "retro"+tail)
	}
}

// shgHead is one group's header as drawn, measured from its own left and
// right edges.
type shgHead struct {
	x, w, h float32 // its box in the window
	arrow   float32 // the middle of the arrow's ink
	text    float32 // where the name starts
	end     float32 // from what ends it to the right edge
}

// shgWant names a header and the words at its end ("" for none).
type shgWant struct {
	name, end string
	bare      bool // no icon: the name stands in the icon column
}

// shgIn is the innermost thing by that name within row: the words, not the
// button around them.
func shgIn(tt *ui.Tester, s string, row ui.Rect) (in ui.Rect, ok bool) {
	for _, r := range tt.FindAll(s) {
		if r.X >= row.X && r.X+r.W <= row.X+row.W+.1 && r.Y >= row.Y-1 && r.Y+r.H <= row.Y+row.H+1 && (!ok || r.W*r.H < in.W*in.H) {
			in, ok = r, true
		}
	}
	return in, ok
}

// shgRow is the header's box: the widest thing by that name. Bots' and Rooms'
// is only the part that folds them, up to what stands at their end.
func shgRow(tt *ui.Tester, name string) (row ui.Rect, ok bool) {
	for _, r := range tt.FindAll(name) {
		if r.W > row.W && r.H < 60 {
			row, ok = r, true
		}
	}
	return row, ok
}

// shgInk is the first and last inked X between x0 and x1 of row (window
// pixels at scale 2), against the row's own ground.
func shgInk(img image.Image, row ui.Rect, x0, x1 float32) (lo, hi float32, ok bool) {
	base := func() [3]int {
		r, g, b, _ := img.At(int((row.X+2)*2), int((row.Y+row.H/2)*2)).RGBA()
		return [3]int{int(r >> 8), int(g >> 8), int(b >> 8)}
	}()
	first, last := -1, -1
	for px := int(x0 * 2); px < int(x1*2); px++ {
		for py := int((row.Y + 5) * 2); py < int((row.Y+row.H-5)*2); py++ {
			r, g, b, _ := img.At(px, py).RGBA()
			d := 0
			for i, v := range [3]int{int(r >> 8), int(g >> 8), int(b >> 8)} {
				d += max(v-base[i], base[i]-v)
			}
			if d > 60 {
				if first < 0 {
					first = px
				}
				last = px
				break
			}
		}
	}
	return float32(first) / 2, float32(last+1) / 2, first >= 0
}

func shgMeasure(t *testing.T, tt *ui.Tester, img image.Image, w shgWant, right float32) shgHead {
	t.Helper()
	row, ok := shgRow(tt, w.name)
	if !ok {
		t.Fatalf("no header %q in %q", w.name, tt.Texts())
	}
	if shgFolder[w.name] {
		row.W = right - row.X
	}
	name, ok := shgIn(tt, w.name, row)
	if !ok {
		t.Fatalf("%s: no name in its header %v: %v", w.name, row, tt.FindAll(w.name))
	}
	h := shgHead{x: row.X, w: row.W, h: row.H, text: name.X - row.X, end: -1}
	lo, hi, ok := shgInk(img, row, row.X+3, row.X+20)
	if !ok {
		t.Errorf("%s: no arrow in the arrow column", w.name)
	}
	h.arrow = (lo+hi)/2 - row.X
	if w.end != "" {
		end, ok := shgIn(tt, w.end, row)
		if !ok {
			t.Fatalf("%s: no %q in its header: %v", w.name, w.end, tt.FindAll(w.end))
		}
		h.end = row.X + row.W - end.X - end.W
	}
	return h
}

// shgFolder are the headers whose labelled box is not the whole row.
var shgFolder = map[string]bool{"Bots": true, "Rooms": true}

// shgRight is the edge the sidebar's headers end on.
func shgRight(tt *ui.Tester, want []shgWant) (right float32) {
	for _, w := range want {
		if row, ok := shgRow(tt, w.name); ok && !shgFolder[w.name] {
			right = max(right, row.X+row.W)
		}
	}
	return right
}

// shgSame checks a sidebar's headers against one another and against the
// grid's numbers.
func shgSame(t *testing.T, tt *ui.Tester, want []shgWant) {
	t.Helper()
	height, arrow, icon, text := float32(30), float32(10.5), float32(24), float32(47)
	if w3On() {
		height, arrow, text = 23.5, 12, 48
	}
	near := func(a, b, tol float32) bool { return a-b <= tol && b-a <= tol }
	img, right := tt.Image(), shgRight(tt, want)
	var first shgHead
	for i, w := range want {
		h := shgMeasure(t, tt, img, w, right)
		if i == 0 {
			first = h
		}
		if h.x != first.x || h.w != first.w {
			t.Errorf("%s: its box is %v..%v, %s's %v..%v", w.name, h.x, h.x+h.w, want[0].name, first.x, first.x+first.w)
		}
		if !near(h.h, height, .01) {
			t.Errorf("%s: %v high, want %v", w.name, h.h, height)
		}
		if !near(h.arrow, arrow, .51) || !near(h.arrow, first.arrow, .51) { // half a pixel at 2x each way
			t.Errorf("%s: the arrow's middle is at %v, want %v (%s: %v)", w.name, h.arrow, arrow, want[0].name, first.arrow)
		}
		wantText := text
		if w.bare {
			wantText = icon
		}
		if !near(h.text, wantText, .26) {
			t.Errorf("%s: the name starts at %v, want %v", w.name, h.text, wantText)
		}
		if w.end != "" && !near(h.end, 8, .26) {
			t.Errorf("%s: %q ends %v from the edge, want 8", w.name, w.end, h.end)
		}
	}
}

// shgHover puts the pointer on a header and looks at the button that comes:
// its box 4 from the edge, so its 12px icon ends 8 from it.
func shgHover(t *testing.T, tt *ui.Tester, name, button string) {
	t.Helper()
	row, ok := shgRow(tt, name)
	if !ok {
		t.Fatalf("no header %q", name)
	}
	if shgFolder[name] {
		row.W = shgRight(tt, []shgWant{{name: "Misc tasks"}, {name: "Harbor"}}) - row.X
	}
	tt.Move(row.X+60, row.Y+row.H/2)
	shgSettle(tt)
	b, ok := shgIn(tt, button, row)
	if !ok {
		t.Fatalf("%s under the pointer: no %q (%q)", name, button, tt.Texts())
	}
	if got := row.X + row.W - b.X - b.W; got < 3.7 || got > 4.3 {
		t.Errorf("%s: %q ends %v from the edge, want 4", name, button, got)
	}
	if b.W != 20 || b.H != 20 {
		t.Errorf("%s: %q is %v by %v, want 20 by 20", name, button, b.W, b.H)
	}
	if up, down := b.Y-row.Y, row.Y+row.H-b.Y-b.H; !w3On() && (up < 4 || down < 4) {
		t.Errorf("%s: %q has %v over and %v under it, want 4 or more", name, button, up, down)
	}
	tt.Move(900, 500)
	shgSettle(tt)
}

// shgRowText checks where a row under a header puts its first words: in the
// icon column, or under the group's name behind a mark.
func shgRowText(t *testing.T, tt *ui.Tester, head, title string, want float32) {
	t.Helper()
	h, ok := shgRow(tt, head)
	if !ok {
		t.Fatalf("no header %q", head)
	}
	for _, r := range tt.FindAll(title) {
		if r.Y > h.Y && r.H < 22 { // the words, not the row's box
			if got := r.X - h.X; got < want-.26 || got > want+.26 {
				t.Errorf("%q under %s starts at %v, want %v", title, head, got, want)
			}
			return
		}
	}
	t.Errorf("no %q under %s: %v", title, head, tt.FindAll(title))
}

var shgModes = map[string][]shgWant{
	"smart":   {{name: "Bots", end: "Manage"}, {name: "Rooms"}, {name: "Pinned"}, {name: "Web work", end: "2"}, {name: "Misc tasks", end: "1"}, {name: "Uncategorized", end: "2"}},
	"project": {{name: "Bots", end: "Manage"}, {name: "Rooms"}, {name: "Pinned"}, {name: "Harbor"}, {name: "Lantern"}, {name: "Chats"}},
	"gtd":     {{name: "Bots", end: "Manage"}, {name: "Rooms"}, {name: "Favorites", end: "1"}, {name: "Inbox", end: "4"}, {name: "In Progress", end: "1"}, {name: "Weekend", end: "1"}},
	"simple":  {{name: "Bots", end: "Manage"}, {name: "Rooms"}, {name: "Working", end: "1"}, {name: "Web shop", end: "2", bare: true}},
}

// Every group of a sidebar stands on one grid, in each mode, dark and light:
// arrows over one another, names over one another, one height, one right edge.
func TestSbHeadsShareOneGrid(t *testing.T) {
	for mode, want := range shgModes {
		for _, dark := range []bool{true, false} {
			t.Run(mode+map[bool]string{true: "/dark", false: "/light"}[dark], func(t *testing.T) {
				tt := shgTester(shgApp(t, mode), dark)
				shgSame(t, tt, want)
				shgRowText(t, tt, "Bots", "Mochi", 47)
				switch mode {
				case "smart":
					shgRowText(t, tt, "Web work", "Fix the hero animation", 47) // behind its star
					shgRowText(t, tt, "Web work", "Ship the pricing page", 24)
					shgRowText(t, tt, "Pinned", "Release notes", 47)
				case "project":
					shgRowText(t, tt, "Lantern", "Fix the hero animation", 47)
					shgRowText(t, tt, "Lantern", "Ship the pricing page", 24)
				case "gtd":
					shgRowText(t, tt, "Inbox", "Fix the hero animation", 47)
					shgRowText(t, tt, "Inbox", "Ship the pricing page", 24)
				case "simple":
					shgRowText(t, tt, "Working", "Ship the pricing page", 24)
					shgRowText(t, tt, "Web shop", "Backup cron", 24)
				}
			})
		}
	}
}

// The bar over the smart categories keeps to the same lines: its mark in the
// arrow column, its words in the icon column, Reclassify's end on the counts'.
func TestSbSmartBarOnTheGrid(t *testing.T) {
	tt := shgTester(shgApp(t, "smart"), true)
	head, _ := shgRow(tt, "Misc tasks")
	img := tt.Image()
	word, ok := tt.Find("Smart categories")
	if !ok {
		t.Fatalf("no bar: %q", tt.Texts())
	}
	if got := word.X - head.X; got < 23.7 || got > 24.3 {
		t.Errorf("its words start at %v, want 24", got)
	}
	bar := ui.Rect{X: head.X, Y: word.Y + word.H/2 - 15, W: head.W, H: 30}
	if lo, hi, ok := shgInk(img, bar, head.X, head.X+20); !ok || (lo+hi)/2-head.X < 9.9 || (lo+hi)/2-head.X > 11.1 {
		t.Errorf("its mark is at %v..%v, want its middle on the arrows' 10.5", lo-head.X, hi-head.X)
	}
	all := tt.FindAll("Reclassify")
	if len(all) < 2 {
		t.Fatalf("Reclassify: %v", all)
	}
	btn, words := all[0], all[len(all)-1]
	if got := head.X + head.W - words.X - words.W; got < 7.7 || got > 8.3 {
		t.Errorf("Reclassify ends %v from the edge, want 8", got)
	}
	if got := head.X + head.W - btn.X - btn.W; got < 3.7 || got > 4.3 {
		t.Errorf("its button ends %v from the edge, want 4", got)
	}
}

// What comes under the pointer ends on the same line as what it replaces.
func TestSbHeadButtonsOnTheGrid(t *testing.T) {
	tt := shgTester(shgApp(t, "smart"), true)
	shgHover(t, tt, "Rooms", "New room")
	shgHover(t, tt, "Misc tasks", "Category options")
	tt = shgTester(shgApp(t, "project"), true)
	shgHover(t, tt, "Rooms", "New room")
	shgHover(t, tt, "Harbor", i18n.T("chat.newChatDragHint", "New chat (drag onto a chat to split)"))
	tt = shgTester(shgApp(t, "simple"), true)
	shgHover(t, tt, "Web shop", "Group options")
}

// A density changes the rows' height, never the headers' grid.
func TestSbHeadGridKeepsAtEveryDensity(t *testing.T) {
	prev, _ := polDensity.Load().(string)
	t.Cleanup(func() { polDensity.Store(prev) })
	for _, d := range []string{"compact", "comfortable", "spacious"} {
		for mode, want := range shgModes {
			t.Run(d+"/"+mode, func(t *testing.T) {
				a := shgApp(t, mode)
				shgSet(a, "ui", map[string]any{"density": d})
				tt := shgTester(a, false)
				if got, _ := polDensity.Load().(string); got != d {
					t.Fatalf("density %q, want %q", got, d)
				}
				shgSame(t, tt, want)
			})
		}
	}
}

// Retro themes draw a [+] box for the arrow and a tree's rail; their headers
// share one grid too.
func TestSbHeadGridInRetroThemes(t *testing.T) {
	t.Cleanup(func() { w3Cur = w3State{} })
	for _, theme := range []string{"win98", "winxp", "longhorn"} {
		for mode, want := range shgModes {
			t.Run(theme+"/"+mode, func(t *testing.T) {
				a := shgApp(t, mode)
				shgSet(a, "themeConfig", map[string]any{"lightTheme": theme})
				tt := shgTester(a, false)
				if !w3On() {
					t.Fatalf("%s is not on", theme)
				}
				shgSame(t, tt, want)
			})
		}
	}
}

// Herdr's side: its smart categories, chat groups, folders and computers,
// and its agents' fold in Alma's own list.
func TestHdsHeadsShareOneGrid(t *testing.T) {
	for _, dark := range []bool{true, false} {
		_, tt := shgHerdr(t, "smart", dark)
		shgSame(t, tt, []shgWant{{name: "Releases", end: "1"}, {name: "Design work", end: "2"}, {name: "Uncategorized", end: "1"}})
		shgHover(t, tt, "Releases", "Category options")
		_, tt = shgHerdr(t, "merged", dark)
		shgSame(t, tt, append([]shgWant{{name: "Bots", end: "Manage"}, {name: "Rooms"}, {name: "Herdr"}}, shgModes["simple"][2:3]...))
		_, tt = shgHerdr(t, "workspace", dark)
		shgSame(t, tt, []shgWant{{name: "Web shop", end: "2", bare: true}})
		shgSame(t, newHdsTreeRig(t, dark).tt, []shgWant{{name: "alma"}, {name: "site"}})
		shgSame(t, newHdsComputersRig(t, dark).tt, []shgWant{{name: hdsHostName(nil)}, {name: "build-box"}})
	}
}
