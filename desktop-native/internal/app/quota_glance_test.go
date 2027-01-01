package app

import (
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func quotaAcct(id, provider string, w ...api.GatewayQuotaWindow) api.QuotaAccount {
	return api.QuotaAccount{ID: id, Provider: provider, GatewayQuotaCard: api.GatewayQuotaCard{Name: provider, Windows: w}}
}

func quotaWin(name string, used float64) api.GatewayQuotaWindow {
	return api.GatewayQuotaWindow{Name: name, Used: used}
}

// The account's figure is its tightest window: not one model's own, nor the
// words and the unlimited ones, and of groups the one with the most left.
func TestQuotaLeft(t *testing.T) {
	grouped := func(group, name string, used float64) api.GatewayQuotaWindow {
		return api.GatewayQuotaWindow{Name: name, Group: group, Used: used}
	}
	for _, x := range []struct {
		name string
		q    api.QuotaAccount
		want string
		by   string
		low  bool
	}{
		{"tightest", quotaAcct("a", "claude", quotaWin("5 hours", 20), quotaWin("7 days", 61.6)), "38%", "7 days", false},
		{"one model's", quotaAcct("a", "claude", quotaWin("5 hours", 20), quotaWin("7 days · Fable", 100)), "80%", "5 hours", false},
		{"only one model's", quotaAcct("a", "claude", quotaWin("7 days · Fable", 40)), "60%", "7 days · Fable", false},
		{"groups", quotaAcct("a", "agy", grouped("Claude", "5 hours", 100), grouped("Claude", "Weekly", 10), grouped("Gemini", "5 hours", 30), grouped("Gemini", "Weekly", 5)), "70%", "5 hours", false},
		{"Antigravity's own before what it lends", quotaAcct("a", "agy", grouped("Gemini Models", "Weekly", 84), grouped("Gemini Models", "5 hours", 16), grouped("Claude and GPT models", "Weekly", 66), grouped("Claude and GPT models", "5 hours", 0)), "16%", "Weekly", false},
		{"another's groups", quotaAcct("a", "x", grouped("Gemini", "Weekly", 84), grouped("Claude", "Weekly", 66)), "34%", "Weekly", false},
		{"words", quotaAcct("a", "x", api.GatewayQuotaWindow{Name: "Plan", Text: "Pro"}, api.GatewayQuotaWindow{Name: "Chat", Unlimited: true}, quotaWin("Month", 95)), "5%", "Month", true},
		{"over", quotaAcct("a", "x", quotaWin("Month", 130)), "0%", "Month", true},
	} {
		text, low := quotaFigure(&x.q)
		_, by, _ := quotaLeft(&x.q)
		if text != x.want || low != x.low || by.Name != x.by {
			t.Errorf("%s: %s by %s low %v, want %s by %s low %v", x.name, text, by.Name, low, x.want, x.by, x.low)
		}
	}
	bal := quotaAcct("a", "deepseek")
	bal.Balance = "$3.20"
	if text, _ := quotaFigure(&bal); text != "$3.20" {
		t.Errorf("a balance reads %q", text)
	}
}

// Without a choice the foot has each vendor's account with the most left,
// the agents' own first; a pinned account is shown instead.
func TestQuotaChosen(t *testing.T) {
	bal := quotaAcct("bal", "deepseek")
	bal.Balance = "$3.20"
	list := quotaOrder([]api.QuotaAccount{
		quotaAcct("kimi", "kimi", quotaWin("7 days", 10)),
		bal,
		quotaAcct("cx1", "codex", quotaWin("7 days", 90)),
		quotaAcct("cx2", "codex", quotaWin("7 days", 30)),
		quotaAcct("agy", "agy-tui", quotaWin("Weekly", 50)),
		quotaAcct("cc", "claude", quotaWin("5 hours", 1)),
	})
	ids := func(l []*api.QuotaAccount) string {
		var s []string
		for _, q := range l {
			s = append(s, q.ID)
		}
		return strings.Join(s, " ")
	}
	if got, want := ids(list), "cc cx1 cx2 agy kimi bal"; got != want {
		t.Errorf("listed %s, want %s", got, want)
	}
	if got, want := ids(quotaChosen(list, nil, nil)), "cc cx2 agy kimi"; got != want {
		t.Errorf("chosen %s, want %s", got, want)
	}
	if got, want := ids(quotaChosen(list, []string{"bal", "cx1", "gone"}, nil)), "cx1 bal"; got != want {
		t.Errorf("pinned %s, want %s", got, want)
	}
	if got, want := ids(quotaChosen(list, []string{"gone"}, nil)), "cc cx2 agy kimi"; got != want {
		t.Errorf("a signed-out account pinned: %s, want %s", got, want)
	}
	// Another computer's login stands behind this one's, even with more left.
	far := quotaAcct("far", "claude", quotaWin("5 hours", 0))
	far.Machine = "Ubuntu"
	if got, want := ids(quotaChosen(quotaOrder([]api.QuotaAccount{far, quotaAcct("cc", "claude", quotaWin("5 hours", 60))}), nil, nil)), "cc"; got != want {
		t.Errorf("here and on another computer: %s, want %s", got, want)
	}
	if got, want := ids(quotaChosen(quotaOrder([]api.QuotaAccount{far}), nil, nil)), "far"; got != want {
		t.Errorf("on another computer alone: %s, want %s", got, want)
	}
	// A window chosen brings its account in place of the vendor's own pick.
	if got, want := ids(quotaChosen(list, nil, map[string][]string{"cx1": {"|7 days"}})), "cc cx1 agy kimi"; got != want {
		t.Errorf("with a window chosen %s, want %s", got, want)
	}
}

// Short of room the accounts Alma picked go first, from the end, then the
// last of the figures someone chose.
func TestQuotaFit(t *testing.T) {
	for _, x := range []struct {
		room float32
		want string
	}{
		{200, "a1 b1 b2 c1"}, {130, "a1 b1 b2"}, {80, "b1 b2"}, {50, "b1"}, {20, ""}, {-10, ""},
	} {
		marks := []quotaShown{
			{figs: []quotaMark{{text: "a1"}}},
			{figs: []quotaMark{{text: "b1"}, {text: "b2"}}, chosen: true},
			{figs: []quotaMark{{text: "c1"}}},
		}
		var got []string
		for _, m := range quotaFit(marks, x.room, func(string) float32 { return 25 }) {
			for _, f := range m.figs {
				got = append(got, f.text)
			}
		}
		if s := strings.Join(got, " "); s != x.want {
			t.Errorf("room for %v: %q, want %q", x.room, s, x.want)
		}
	}
}

// An account's figures are the windows chosen for it, in the panel's order;
// without one that is still there, its tightest (X: @Gordo_Cheung).
func TestQuotaWindowsChosen(t *testing.T) {
	store, path := filepath.Join(t.TempDir(), "local.json"), cvLocalPath
	cvLocalPath = func() string { return store }
	t.Cleanup(func() { localFiles.flush(); cvLocalPath = path })
	q := quotaAcct("cx", "codex", quotaWin("5 hours", 20), quotaWin("7 days", 61.6), quotaWin("7 days · Fable", 95))
	g := &quotaGlance{}
	figures := func() string {
		var s []string
		for _, m := range quotaFigures(&q, g.windows()["cx"]) {
			s = append(s, m.text+" "+m.by.Name)
		}
		return strings.Join(s, ", ")
	}
	expect := func(when, want string) {
		t.Helper()
		if got := figures(); got != want {
			t.Errorf("%s: %q, want %q", when, got, want)
		}
	}
	expect("none chosen", "38% 7 days")
	g.toggleWindow("cx", "|7 days · Fable")
	expect("one model's chosen", "5% 7 days · Fable")
	g.toggleWindow("cx", "|5 hours")
	expect("two chosen", "80% 5 hours, 5% 7 days · Fable")
	if len(g.pinned()) != 0 {
		t.Errorf("choosing a window pinned %v: the other accounts would go", g.pinned())
	}
	localFiles.flush()
	g = &quotaGlance{}
	expect("read back", "80% 5 hours, 5% 7 days · Fable")

	// The first account pinned leaves those with a window chosen in the foot,
	// and one taken out goes with its windows.
	g.togglePin("cc")
	if got := strings.Join(g.pinned(), " "); got != "cx cc" {
		t.Errorf("pinned %q", got)
	}
	g.togglePin("cx")
	expect("account taken out", "38% 7 days")
	if got := strings.Join(g.pinned(), " "); got != "cc" {
		t.Errorf("pinned %q", got)
	}
	g.toggleWindow("cx", "|gone")
	if got := strings.Join(g.pinned(), " "); got != "cc cx" {
		t.Errorf("a window chosen beside pinned accounts: pinned %q", got)
	}
	expect("a window no longer reported", "38% 7 days")
}

// A gateway's icon or provider name finds the vendor's mark.
func TestQuotaBrand(t *testing.T) {
	for _, x := range []struct{ provider, icon, brand string }{
		{"deepseek", "deepseek-color", "DeepSeek"},
		{"copilot", "githubcopilot", "GithubCopilot"},
		{"kimi-code-cn", "", "Kimi"},
		{"openrouter", "file:abc.svg", "OpenRouter"},
	} {
		if got := quotaBrand(&api.QuotaAccount{Provider: x.provider, Icon: x.icon}); got != provBrand(x.brand) || got == nil {
			t.Errorf("%s (%s) is not %s's mark", x.provider, x.icon, x.brand)
		}
	}
	if got := quotaBrand(&api.QuotaAccount{Provider: "nobody"}); got != siProvBlocks {
		t.Error("an unknown vendor has no mark")
	}
}

func quotaTestReply(now time.Time) string {
	at := func(d time.Duration) string { return now.Add(d).UTC().Format(time.RFC3339) }
	return fmt.Sprintf(`{"accounts":[
	{"id":"codex:1","provider":"codex","name":"Codex","account":"me@example.com","plan":"Pro","windows":[{"name":"5 hours","used":12,"resetsAt":%q},{"name":"7 days","used":38,"resetsAt":%q}]},
	{"id":"codex:2","provider":"codex","name":"Codex","label":"Work","plan":"Plus","asOf":%q,"windows":[{"name":"7 days","used":94,"resetsAt":%q}]},
	{"id":"claude:1","provider":"claude","name":"Claude","account":"me@example.com","plan":"Max","windows":[{"name":"5 hours","used":76,"resetsAt":%q},{"name":"7 days","used":41,"resetsAt":%q},{"name":"7 days · Fable","used":100,"resetsAt":%q}]},
	{"id":"agy:1","provider":"agy","name":"Antigravity","windows":[{"name":"Weekly","group":"Gemini Models","used":4,"resetsAt":%q},{"name":"5 hours","group":"Gemini Models","used":2},{"name":"Weekly","group":"Claude and GPT Models","used":80,"resetsAt":%q}]},
	{"id":"deepseek:1","provider":"deepseek","icon":"deepseek-color","name":"DeepSeek","balance":"¥42.10","windows":[]}
	]}`, at(2*time.Hour), at(90*time.Hour), at(-26*time.Hour), at(50*time.Hour), at(time.Hour), at(70*time.Hour), at(70*time.Hour), at(100*time.Hour), at(100*time.Hour))
}

// The foot has a figure for each vendor on both sides of the sidebar; a
// click lists every account, a pin there puts one in the foot, and hiding
// the feature stops the asking.
func TestQuotaGlance(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage(prev) })
	var asked, refreshed atomic.Int32
	var saved atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/quotas":
			asked.Add(1)
		case "/api/quotas/refresh":
			refreshed.Add(1)
		case "/api/settings":
			if r.Method == http.MethodPut {
				b, _ := io.ReadAll(r.Body)
				saved.Store(string(b))
			}
			w.Write([]byte(`{}`))
			return
		default:
			w.Write([]byte(`{}`))
			return
		}
		w.Write([]byte(quotaTestReply(time.Now())))
	}))
	t.Cleanup(srv.Close)
	store, path := filepath.Join(t.TempDir(), "local.json"), cvLocalPath
	cvLocalPath = func() string { return store }
	t.Cleanup(func() { localFiles.flush(); cvLocalPath = path })
	env := newHdtLayoutHarness(t, 1200, &hdtLayoutHost{}, true, 260)
	a, tt := env.a, env.tt
	a.client = api.NewClient(srv.URL)
	frames := func(n int) {
		for range n {
			env.step(16 * time.Millisecond)
			tt.Frame()
			time.Sleep(time.Millisecond)
		}
	}
	shot := func(name string) {
		dir := os.Getenv("ALMA_SHOTS")
		if dir == "" {
			return
		}
		f, err := os.Create(filepath.Join(dir, "quota-"+name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	waitFor := func(what string, cond func() bool) {
		t.Helper()
		for i := 0; i < 400; i++ {
			frames(1)
			if cond() {
				return
			}
		}
		shot("failed")
		t.Fatalf("no %s; texts: %q", what, tt.Texts())
	}
	click := func(s string) {
		t.Helper()
		if err := tt.Click(s); err != nil {
			t.Fatal(err)
		}
		frames(20)
	}

	waitFor("figures in the foot", func() bool { return tt.HasText("24%") })
	for _, want := range []string{"62%", "96%"} { // Codex's account with the most left, agy's group with the most
		if !tt.HasText(want) {
			t.Errorf("the foot lacks %s", want)
		}
	}
	for _, not := range []string{"6%", "0%", "¥42.10"} { // whole texts: "96%" has a 6%
		if slices.Contains(tt.Texts(), not) {
			t.Errorf("the foot shows %s", not)
		}
	}
	foot, _ := tt.Find("24%")
	if foot.X+foot.W > 260 {
		t.Errorf("a figure past the sidebar's end: %+v", foot)
	}
	shot("foot")

	click("24%")
	for _, want := range []string{"Work · Plus", "7-day · Fable", "¥42.10", "Quota left"} {
		if !tt.HasText(want) {
			t.Errorf("the panel lacks %q; texts: %q", want, tt.Texts())
		}
	}
	// A group's models are named once, whole, above its windows
	// (Discord: manyu: "Gemini Models ·…" twice, with no window to read).
	named := 0
	for _, s := range tt.Texts() {
		if strings.Contains(s, "Models ·") && !strings.HasPrefix(s, "Quota left: ") { // the foot's own label
			t.Errorf("a window still named with its group: %q", s)
		}
		if s == "Gemini Models" || s == "Claude and GPT Models" {
			named++
		}
	}
	if named != 2 {
		t.Errorf("%d group names, want each of the two once; texts: %q", named, tt.Texts())
	}
	shot("panel")
	click("Refresh")
	waitFor("ask of the vendors", func() bool { return refreshed.Load() == 1 })

	// The balance is in the foot once pinned, and nothing else is.
	at, _ := tt.Find("¥42.10")
	tt.Move(at.X+at.W/2, at.Y+at.H/2)
	frames(5)
	click("Show in the sidebar")
	if got := a.sb.quota.pinned(); len(got) != 1 || got[0] != "deepseek:1" {
		t.Fatalf("pinned %v", got)
	}
	tt.Key(0, ui.KeyEscape)
	frames(40)
	if a.sb.quota.open || tt.HasText("Work · Plus") {
		t.Error("Escape leaves the panel open")
	}
	if !tt.HasText("¥42.10") || tt.HasText("24%") {
		t.Errorf("the foot does not show the pinned account alone; texts: %q", tt.Texts())
	}
	shot("pinned")
	if again := (&quotaGlance{}).pinned(); len(again) != 1 {
		t.Errorf("the choice is not kept: %v", again)
	}
	a.sb.quota.togglePin("deepseek:1")

	// Windows chosen in the panel are the account's figures, the others stay.
	frames(10)
	click("24%")
	click("Claude and GPT Models") // no window: nothing chosen
	line := func(group string, i int) {
		t.Helper()
		at, ok := tt.Find(group)
		if !ok {
			t.Fatalf("no %q", group)
		}
		y := at.Y + at.H/2 + float32(i)*19.5
		tt.Move(at.X+30, y)
		frames(5)
		tt.ClickAt(at.X+30, y)
		frames(20)
	}
	line("Gemini Models", 2)
	line("Claude and GPT Models", 1)
	shot("windows")
	if got := a.sb.quota.windows()["agy:1"]; !slices.Equal(got, []string{"Gemini Models|5 hours", "Claude and GPT Models|Weekly"}) {
		t.Errorf("windows chosen: %q", got)
	}
	tt.Key(0, ui.KeyEscape)
	frames(40)
	shot("windows-foot")
	foots := func(when string, want ...string) {
		t.Helper()
		var got []string
		for _, s := range tt.Texts() {
			if strings.HasSuffix(s, "%") {
				got = append(got, s)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s the foot has %q, want %q", when, got, want)
		}
	}
	// Room for three: the chosen ones stay, one that Alma picked goes.
	foots("narrow", "24%", "98%", "20%")
	a.sb.width = 320
	frames(60)
	foots("wide", "24%", "62%", "98%", "20%")
	shot("windows-foot-wide")
	a.sb.width = 260
	a.sb.quota.toggleWindow("agy:1", "Gemini Models|5 hours")
	a.sb.quota.toggleWindow("agy:1", "Claude and GPT Models|Weekly")
	frames(10)

	// A narrow sidebar has what fits, whole.
	a.sb.width = 200
	frames(10)
	n := 0
	for _, s := range []string{"24%", "62%", "96%"} {
		if r, ok := tt.Find(s); ok {
			n++
			if r.X+r.W > a.sb.width {
				t.Errorf("%s runs past the sidebar's end: %+v", s, r)
			}
		}
	}
	if n == 0 || n == 3 {
		t.Errorf("a sidebar %.0f wide shows %d figures", a.sb.width, n)
	}
	a.sb.width = 260
	frames(10)

	// The agents' side has them too, two beside Legion and the computer.
	click("Herdr")
	waitFor("figures on the agents' side", func() bool { return a.hdsSidebarOn() && tt.HasText("24%") && tt.HasText("62%") })
	shot("herdr")
	i18n.SetLanguage("zh")
	tt.SetDark(true)
	click("24%")
	if !tt.HasText("剩余额度") {
		t.Errorf("no Chinese title; texts: %q", tt.Texts())
	}
	shot("panel-zh-dark")
	tt.Key(0, ui.KeyEscape)
	frames(40)

	// Off is in the panel; the toast takes it back.
	i18n.SetLanguage("en")
	a.settingsTree = map[string]any{"general": map[string]any{"theme": "x", "hiddenFeatures": []any{"trash"}}}
	frames(3)
	click("24%")
	click("Turn off")
	hidden := func() []any {
		l, _ := a.settingsTree["general"].(map[string]any)["hiddenFeatures"].([]any)
		return l
	}
	if got := hidden(); !slices.Equal(got, []any{"trash", featQuota}) || a.sb.quota.open || tt.HasText("24%") {
		t.Errorf("turned off: hidden %v, open %v; texts: %q", got, a.sb.quota.open, tt.Texts())
	}
	shot("off")
	waitFor("the setting saved", func() bool {
		s, _ := saved.Load().(string)
		return strings.Contains(s, `"hiddenFeatures":["trash","quota"]`) && strings.Contains(s, `"theme":"x"`)
	})
	click("Undo")
	if got := hidden(); !slices.Equal(got, []any{"trash"}) || !tt.HasText("24%") {
		t.Errorf("taken back: hidden %v; texts: %q", got, tt.Texts())
	}

	a.settingsTree = map[string]any{"general": map[string]any{"hiddenFeatures": []any{featQuota}}}
	frames(3)
	was := asked.Load()
	a.sb.quota.from[""].at = time.Time{}
	frames(10)
	if tt.HasText("24%") || asked.Load() != was {
		t.Error("hidden, it still shows or asks")
	}
}

// With no room for a figure the foot has none, and does not keep drawing.
func TestQuotaNoRoom(t *testing.T) {
	a := New()
	f := &quotaFrom{accounts: []api.QuotaAccount{quotaAcct("cc", "claude", quotaWin("5 hours", 20))}}
	taken := float32(290)
	tt := ui.NewTester(func(c *ui.Context) {
		row := ui.Row(c).Width(300).Height(40)
		row.Children(func() { a.quotaMarks(c, a.palette(c), f, row.LayoutBounds().W, taken) })
	}, 320, 80)
	for range 5 {
		tt.Advance(16 * time.Millisecond)
	}
	if tt.HasText("80%") || tt.FramePending() {
		t.Errorf("no room: texts %q, a frame pending %v", tt.Texts(), tt.FramePending())
	}
	taken = 100
	tt.Frame()
	if !tt.HasText("80%") {
		t.Errorf("room for one: %q", tt.Texts())
	}
}

func TestQuotaResetTime(t *testing.T) {
	now := time.Date(2026, 12, 26, 20, 0, 0, 0, time.Local)
	for at, date := range map[time.Duration]bool{2 * time.Hour: false, 23 * time.Hour: false, 25 * time.Hour: true, 90 * time.Hour: true} {
		x := now.Add(at)
		want := fxSysTime(x)
		if date {
			want = fxSysMonthDay(x)
		}
		if got := quotaResetTime(x.Format(time.RFC3339), now); got != want {
			t.Errorf("in %v: %q, want %q", at, got, want)
		}
	}
}

// An older server has no such route: nothing shows, and it is not asked
// again.
func TestQuotaOldServer(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	posts := make(chan func(), 8)
	a := New()
	a.post = func(fn func()) { posts <- fn }
	a.client = api.NewClient(srv.URL)
	f := a.quotaHere()
	(<-posts)()
	f.at = time.Time{}
	if f = a.quotaHere(); !f.off || f.busy || f.armed || asked.Load() != 1 {
		t.Errorf("asked %d times, off %v busy %v armed %v", asked.Load(), f.off, f.busy, f.armed)
	}
}
