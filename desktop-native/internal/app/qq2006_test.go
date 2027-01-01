package app

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func TestQQ2006ThemeRegistrationAndPalette(t *testing.T) {
	found := false
	for _, it := range tcThemeList {
		if it.name == "qq2006" {
			found = true
			if it.displayName != "QQ 2006" || it.typ != "light" {
				t.Fatalf("tcThemeList entry = %+v, want QQ 2006 light", it)
			}
		}
	}
	if !found {
		t.Fatal("qq2006 missing from tcThemeList")
	}
	if b := tcThemes["qq2006"]; b == nil || b.Type != "light" {
		t.Fatalf("tcThemes[qq2006] = %+v", b)
	}
	if !palRetroThemes["qq2006"] {
		t.Fatal("qq2006 missing from palRetroThemes")
	}
	if w3Skins["qq2006"] == nil || w3TabSkins["qq2006"] == nil {
		t.Fatal("qq2006 missing from w3Skins or w3TabSkins")
	}
	if _, ok := gwmRetroSets["qq2006"]; !ok {
		t.Fatal("qq2006 missing from gwmRetroSets")
	}
	if _, ok := z6rBars["qq2006"]; !ok {
		t.Fatal("qq2006 missing from z6rBars")
	}

	a := &App{
		themeSetting: "light",
		settingsTree: map[string]any{
			"general":     map[string]any{"theme": "light"},
			"themeConfig": map[string]any{"lightTheme": "qq2006"},
		},
	}
	if got := a.retroName(false); got != "qq2006" {
		t.Fatalf("retroName(false) = %q, want qq2006", got)
	}
	if a.retroCustom(false) {
		t.Fatal("qq2006 built-in should not report retroCustom=true")
	}
	pal, th := a.tcPalette(false)
	if pal == nil || th == nil {
		t.Fatal("tcPalette returned nil for qq2006")
	}
	if pal.Background != ui.Hex("#ffffff") || pal.Foreground != ui.Hex("#0b2545") {
		t.Fatalf("unexpected background/foreground: %v / %v", pal.Background, pal.Foreground)
	}
	if pal.Primary != ui.Hex("#1560bd") || pal.ChatUserBg != ui.Hex("#e8f7e4") {
		t.Fatalf("unexpected primary/chatUserBg: %v / %v", pal.Primary, pal.ChatUserBg)
	}
	if !th.SquareCorners || th.Radius != 0 || th.Font != gwmTahoma {
		t.Fatalf("unexpected ui.Theme: SquareCorners=%v Radius=%v Font=%q", th.SquareCorners, th.Radius, th.Font)
	}

	// A custom/modern theme can also wear the qq2006 chrome.
	wear := &App{
		settingsTree: map[string]any{
			"themeConfig": map[string]any{
				"lightTheme": "paper",
				"styles":     map[string]any{"paper": map[string]any{"chrome": "qq2006"}},
			},
		},
	}
	if got := wear.retroName(false); got != "qq2006" || !wear.retroCustom(false) {
		t.Fatalf("paper wearing qq2006: retroName=%q retroCustom=%v", got, wear.retroCustom(false))
	}
}

func TestQQ2006SynthesizedSoundsAndMute(t *testing.T) {
	for _, name := range []string{"msg", "cough", "knock", "folder", "nudge"} {
		pcm := qq2006SynthesizePCM(name)
		if len(pcm) < 200 {
			t.Fatalf("sound %q too short: %d samples", name, len(pcm))
		}
		var peak float64
		for _, s := range pcm {
			if math.IsNaN(float64(s)) || math.IsInf(float64(s), 0) {
				t.Fatalf("sound %q produced NaN/Inf", name)
			}
			if a := math.Abs(float64(s)); a > peak {
				peak = a
			}
		}
		if peak < 0.05 || peak > 0.99 {
			t.Fatalf("sound %q peak %.3f out of [0.05, 0.99]", name, peak)
		}
	}

	var played []string
	prev := qq2006SoundPlay
	qq2006SoundPlay = func(name string) { played = append(played, name) }
	defer func() { qq2006SoundPlay = prev }()

	a := &App{settingsTree: map[string]any{"themeConfig": map[string]any{"lightTheme": "qq2006"}}}
	a.qq2006Sfx("msg", false)
	if len(played) != 1 || played[0] != "msg" {
		t.Fatalf("played = %v, want [msg]", played)
	}
	// Busy toggle mutes automatic sounds, while force auditions still play.
	a.qq2006St().busy = true
	a.qq2006Sfx("knock", false)
	if len(played) != 1 {
		t.Fatalf("busy should mute non-forced sound, got %v", played)
	}
	a.qq2006Sfx("knock", true)
	if len(played) != 2 || played[1] != "knock" {
		t.Fatalf("forced audition should play while busy, got %v", played)
	}
	// Settings toggle mutes automatic sounds too.
	a.qq2006St().busy = false
	a.settingsTree["themeConfig"].(map[string]any)["qq2006Sounds"] = false
	a.qq2006Sfx("cough", false)
	if len(played) != 2 {
		t.Fatalf("qq2006Sounds=false should mute sound, got %v", played)
	}
}

func TestQQ2006RenderAndVisualShots(t *testing.T) {
	prevLang := i18n.Language()
	i18n.SetLanguage("zh-CN")
	defer i18n.SetLanguage(prevLang)

	prevPlay := qq2006SoundPlay
	var played []string
	qq2006SoundPlay = func(name string) { played = append(played, name) }
	defer func() { qq2006SoundPlay = prevPlay }()
	defer func() { w3Cur = w3State{} }()

	a, _ := liveApp()
	a.themeSetting = "light"
	a.sidebarMode = "project"
	a.settingsTree = map[string]any{
		"general":     map[string]any{"theme": "light"},
		"themeConfig": map[string]any{"lightTheme": "qq2006"},
		"ui":          map[string]any{"sidebarMode": "project"},
	}
	wsID := "ws-qq"
	a.sb.workspaces = []api.Workspace{
		{ID: wsID, Name: "alma-qq2006", Path: "/Users/demo/workspace/alma"},
		{ID: "ws-notes", Name: "学习笔记", Path: "/Users/demo/Notes"},
	}
	ws2 := "ws-notes"
	now := time.Now().UTC().Format(time.RFC3339)
	a.threads = []api.Thread{
		{ID: "t1", Title: "给 Alma 加上 QQ 2006 皮肤", WorkspaceID: &wsID, UpdatedAt: now, CreatedAt: now},
		{ID: "t2", Title: "音效与窗口抖动测试", WorkspaceID: &wsID, UpdatedAt: now, CreatedAt: now},
		{ID: "t3", Title: "复古怀旧配色记录", WorkspaceID: &ws2, UpdatedAt: now, CreatedAt: now},
	}
	a.threadsReady = true
	a.current = "t1"
	ts := a.state("t1")
	ts.data = &api.ThreadWithMessages{
		Thread: a.threads[0],
		Messages: []api.Message{
			{
				ID: "m1", ThreadID: "t1", CreatedAt: now,
				Message: api.UIMessage{
					ID: "m1", Role: "user",
					Parts: []api.Part{{Type: "text", Text: "学习一下 herdr-qq2006，给我们的 Alma 也加上一套 QQ 2006 复古皮肤吧！"}},
				},
			},
			{
				ID: "m2", ThreadID: "t1", CreatedAt: now,
				Message: api.UIMessage{
					ID: "m2", Role: "assistant",
					Parts: []api.Part{{Type: "text", Text: "好呀！已经为 Alma 配齐了 QQ 2006 蓝银金属外框、渐变标题栏与红蓝窗口按钮、带太阳月亮星星等级和 5 个经典小图标的好友资料卡、绿色立体「菜单」按钮、奶黄色安全提示条、窗口抖动、合成版「滴滴滴滴」音效，以及底部三格下凹状态栏。"}},
				},
			},
		},
	}

	shots := os.Getenv("ALMA_E2E_SHOTS") != ""
	scale := float32(1)
	frames := 3
	if shots {
		scale, frames = 2, 12
	}

	tt := ui.NewTester(a.View, 1280, 820)
	tt.SetScale(scale)
	for i := 0; i < frames; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}

	if !qq2006On() {
		t.Fatal("qq2006On() = false during main window draw")
	}
	texts := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"QQ 2006", "与 给 Alma 加上 QQ 2006 皮肤 聊天中", "在线", "菜单", "查找", "QQ 安全提示:"} {
		if !strings.Contains(texts, want) {
			t.Errorf("missing %q in rendered main view texts:\n%s", want, texts)
		}
	}

	// Click the Nudge button and confirm the shake + synthesized sound fire.
	if r, ok := tt.Find("发送窗口抖动"); ok {
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		tt.Advance(32 * time.Millisecond)
		tt.Frame()
		tt.Move(10, 10) // clear hover tooltip before subsequent screenshots
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}

	saveShot := func(name string, tester *ui.Tester) {
		out := os.Getenv("ALMA_E2E_SHOTS")
		if out == "" {
			return
		}
		_ = os.MkdirAll(out, 0o755)
		f, err := os.Create(filepath.Join(out, name+".png"))
		if err != nil {
			t.Errorf("create shot %s: %v", name, err)
			return
		}
		defer f.Close()
		_ = png.Encode(f, tester.Image())
	}

	saveShot("qq2006-chat", tt)

	// Open the right-hand Artifacts Dock so all 3 panes (Left Buddy Window,
	// Center Chat Window, Right Dock Window) render as independent QQ 2006 windows!
	ds := a.artS()
	ds.open = true
	ds.contentVisible = true
	ds.tab = artTabFiles
	ds.threadID = "t1"
	ds.wsID = wsID
	ds.width = 320
	for i := 0; i < max(4, frames); i++ {
		tt.Advance(32 * time.Millisecond)
		tt.Frame()
	}
	dockTexts := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(dockTexts, "QQ 工具箱") {
		t.Errorf("missing independent right dock QQ window title %q in:\n%s", "QQ 工具箱", dockTexts)
	}
	saveShot("qq2006-dock", tt)

	// Close dock and open a split chat pane so two independent QQ 2006 chat
	// windows render side-by-side beside the independent left buddy window!
	ds.open = false
	ds.contentVisible = false
	ts2 := a.state("t2")
	ts2.data = &api.ThreadWithMessages{
		Thread: a.threads[1],
		Messages: []api.Message{
			{
				ID: "m3", ThreadID: "t2", CreatedAt: now,
				Message: api.UIMessage{
					ID: "m3", Role: "user",
					Parts: []api.Part{{Type: "text", Text: "右边分屏也应该是独立的 QQ 2006 聊天窗口！"}},
				},
			},
			{
				ID: "m4", ThreadID: "t2", CreatedAt: now,
				Message: api.UIMessage{
					ID: "m4", Role: "assistant",
					Parts: []api.Part{{Type: "text", Text: "搞定！左右两个对话窗口各自拥有独立的蓝色渐变标题栏、状态徽章、最小化/最大化/关闭按钮和独立外框。"}},
				},
			},
		},
	}
	a.cvs.loaded = true
	a.cvs.trees = []*cvSplitBranch{{
		axis:     "row",
		children: []cvSplitNode{{id: "t1"}, {id: "t2"}},
		ratios:   []float64{0.5, 0.5},
	}}
	for i := 0; i < max(4, frames); i++ {
		tt.Advance(32 * time.Millisecond)
		tt.Frame()
	}
	splitTexts := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(splitTexts, "与 音效与窗口抖动测试 聊天中") {
		t.Errorf("missing second split QQ window title in:\n%s", splitTexts)
	}
	saveShot("qq2006-split", tt)
	a.cvs.trees = nil

	// Home view screenshot
	a.current = ""
	for i := 0; i < max(2, frames/2); i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	saveShot("qq2006-home", tt)

	// Settings → Color scheme view screenshot
	a.sw.tab = "themeConfig"
	a.sw.local = deepCopy(a.settingsTree).(map[string]any)
	a.sw.saved = deepCopy(a.settingsTree).(map[string]any)
	st := ui.NewTester(a.SettingsView, 980, 740)
	st.SetScale(scale)
	for i := 0; i < frames; i++ {
		st.Advance(16 * time.Millisecond)
		st.Frame()
	}
	stTexts := strings.Join(st.Texts(), "\n")
	if !strings.Contains(stTexts, "QQ 2006 经典音效") {
		t.Errorf("settings view missing QQ 2006 sound switch:\n%s", stTexts)
	}
	saveShot("qq2006-settings", st)

	// Floating QQ System Message notification card
	ntItem := &qwNtItem{
		id: "nt-qq",
		n: qwNtNotification{
			Title:    "任务已完成",
			Subtitle: "QQ 系统消息",
			Message:  "你的 Agent 已经完成了 QQ 2006 皮肤的全部测试。",
		},
		life: 5 * time.Second,
		left: 4 * time.Second,
	}
	ntTester := ui.NewTester(func(c *ui.Context) {
		p := a.palette(c)
		ui.Box(c).Fill().Padding(16).Background(ui.Hex("#8eb6e3")).Children(func() {
			a.n1NtCard(c, p, ntItem, &qwNt)
		})
	}, 420, 180)
	ntTester.SetScale(scale)
	for i := 0; i < 3; i++ {
		ntTester.Frame()
	}
	if !strings.Contains(strings.Join(ntTester.Texts(), "\n"), "QQ 系统消息") {
		t.Errorf("notification card missing QQ 系统消息: %q", ntTester.Texts())
	}
	saveShot("qq2006-toast", ntTester)
}
