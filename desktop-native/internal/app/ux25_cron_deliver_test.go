package app

import (
	"bytes"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// A scheduled task's results can go to a Telegram, Discord or WeChat chat
// picked in Settings, not only by asking the agent (Discord: Chicring).
func TestCronDeliverDialog(t *testing.T) {
	fxWithLang(t, "en")
	var mu sync.Mutex
	var put map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/cron/jobs":
			w.Write([]byte(`[{"id":"j1","name":"Inbox digest","scheduleType":"every","schedule":"30m","executionMode":"isolated","payload":{},"enabled":true,"runCount":0},
{"id":"j2","name":"News","scheduleType":"every","schedule":"1h","executionMode":"isolated","payload":{"deliverTo":"-100777","deliveryPlatform":"telegram"},"enabled":true,"runCount":0}]`))
		case r.Method == "GET" && r.URL.Path == "/api/channels/telegram":
			w.Write([]byte(`{"channels":[{"externalChatId":"-100555","label":"Family group","lastActive":"2026-12-01T00:00:00Z"}]}`))
		case r.Method == "PUT" && r.URL.Path == "/api/cron/jobs/j1":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			json.Unmarshal(b, &put)
			mu.Unlock()
			w.Write([]byte(`{}`))
		default:
			w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()
	a := New()
	a.client = api.NewClient(srv.URL)
	a.settingsTree = map[string]any{}
	a.showSettings("cron", "")
	tt := ui.NewTester(a.SettingsView, 1000, 1400)
	frames := func() {
		for i := 0; i < 30; i++ {
			time.Sleep(5 * time.Millisecond)
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	if all := strings.Join(tt.Texts(), "|"); !strings.Contains(all, "→ Telegram -100777") {
		t.Fatalf("a delivering job does not say where: %q", all)
	}
	// It sits with the task's other seldom done things, in the opened row.
	for _, name := range []string{"Inbox digest", "News"} {
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
		frames()
	}
	btns := tt.FindAll("Deliver results to")
	if len(btns) != 2*2 { // its label and its text
		t.Fatalf("want a deliver button per job, got %d", len(btns))
	}
	b := btns[0]
	tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
	frames()
	if !tt.HasText("Results stay in the task's chat.") {
		t.Fatalf("a job with no target opens on Alma: %q", tt.Texts())
	}
	cronPickPlat(t, tt, "Alma", "Feishu", frames) // Discord: _hyvex_a
	cronPickPlat(t, tt, "Feishu", "Lark", frames)
	cronPickPlat(t, tt, "Lark", "Telegram", frames)
	if err := tt.Click("Family group"); err != nil {
		t.Fatalf("no known chat: %v %q", err, tt.Texts())
	}
	frames()
	if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
		var buf bytes.Buffer
		_ = png.Encode(&buf, tt.Image())
		_ = os.WriteFile(dir+"/cron-deliver.png", buf.Bytes(), 0o644)
	}
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	frames()
	mu.Lock()
	defer mu.Unlock()
	pl, _ := put["payload"].(map[string]any)
	if pl["deliveryPlatform"] != "telegram" || pl["deliverTo"] != "-100555" {
		t.Fatalf("PUT %v, want telegram -100555", put)
	}
}

// Back to Alma clears the target; a blank chat id is no target.
func TestCronDeliverPatch(t *testing.T) {
	for _, c := range []struct{ plat, to, want string }{
		{"", "", `{"payload":{"deliverTo":""}}`},
		{"discord", "  ", `{"payload":{"deliverTo":""}}`},
		{"weixin", " wx1 ", `{"payload":{"deliverTo":"wx1","deliveryPlatform":"weixin"}}`},
		{"lark", "oc_1", `{"payload":{"deliverTo":"oc_1","deliveryPlatform":"lark"}}`},
	} {
		b, _ := json.Marshal(cronDeliverPatch(c.plat, c.to))
		if string(b) != c.want {
			t.Fatalf("%q %q: %s, want %s", c.plat, c.to, b, c.want)
		}
	}
}

// cronPickPlat chooses where results go in the open dialog's list.
func cronPickPlat(t *testing.T, tt *ui.Tester, from, to string, frames func()) {
	t.Helper()
	boxes := tt.FindAll(from)
	if len(boxes) == 0 {
		t.Fatalf("no list on %q: %q", from, tt.Texts())
	}
	b := boxes[len(boxes)-1]
	tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
	frames()
	if err := tt.Click(to); err != nil {
		t.Fatalf("no %s choice: %v %q", to, err, tt.Texts())
	}
	for range 3 {
		frames()
	}
}

// A plugin's network (QQ, …) is a place for results like the built-in ones,
// with the chats allowed on it, and no id to type in (yetone/alma#512).
func TestCronDeliverToAPluginChat(t *testing.T) {
	fxWithLang(t, "en")
	var mu sync.Mutex
	var put map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/cron/jobs":
			w.Write([]byte(`[{"id":"j1","name":"Inbox digest","scheduleType":"every","schedule":"30m","executionMode":"isolated","payload":{},"enabled":true,"runCount":0},
{"id":"j2","name":"News","scheduleType":"every","schedule":"1h","executionMode":"isolated","payload":{"deliverTo":"10001/42","deliveryPlatform":"plugin:onebot:qq"},"enabled":true,"runCount":0},
{"id":"j3","name":"Gone","scheduleType":"every","schedule":"1h","executionMode":"isolated","payload":{"deliverTo":"7","deliveryPlatform":"plugin:old:irc"},"enabled":true,"runCount":0}]`))
		case r.Method == "GET" && r.URL.Path == "/api/plugin-channels":
			w.Write([]byte(`{"channels":[{"key":"plugin:onebot:qq","plugin":"onebot","name":"QQ","accepts":["image"],"chats":[{"chat":"10001/42","address":"plugin:onebot:qq/10001/42","name":"Family","kind":"group"}],"waiting":[{"chat":"10001/99","name":"Stranger","kind":"private"}]},
{"key":"plugin:line:line","plugin":"line","name":"LINE","chats":[],"waiting":[]}]}`))
		case r.Method == "PUT" && r.URL.Path == "/api/cron/jobs/j1":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			json.Unmarshal(b, &put)
			mu.Unlock()
			w.Write([]byte(`{}`))
		default:
			w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()
	a := New()
	a.client = api.NewClient(srv.URL)
	a.settingsTree = map[string]any{}
	a.showSettings("cron", "")
	tt := ui.NewTester(a.SettingsView, 1000, 1400)
	tt.SetScale(2)
	frames := func() {
		for i := 0; i < 30; i++ {
			time.Sleep(5 * time.Millisecond)
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
		}
	}
	shot := func(name string) {
		if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
			var buf bytes.Buffer
			_ = png.Encode(&buf, tt.Image())
			_ = os.WriteFile(dir+"/"+name+".png", buf.Bytes(), 0o644)
		}
	}
	frames()
	all := strings.Join(tt.Texts(), "|")
	for _, want := range []string{"→ QQ Family", "→ irc 7"} {
		if !strings.Contains(all, want) {
			t.Fatalf("no %q: %q", want, all)
		}
	}
	if err := tt.Click("Inbox digest"); err != nil {
		t.Fatal(err)
	}
	frames()
	b := tt.FindAll("Deliver results to")[0]
	tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
	frames()
	cronPickPlat(t, tt, "Alma", "LINE", frames)
	if !tt.HasText("No chat is allowed yet") {
		t.Fatalf("nothing says why there is no chat to pick: %q", tt.Texts())
	}
	cronPickPlat(t, tt, "LINE", "QQ", frames)
	if tt.HasText("Stranger") {
		t.Fatal("a chat nobody allowed is offered")
	}
	if err := tt.Click("Family"); err != nil {
		t.Fatalf("no allowed chat: %v %q", err, tt.Texts())
	}
	frames()
	shot("cron-deliver-plugin")
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	frames()
	mu.Lock()
	defer mu.Unlock()
	pl, _ := put["payload"].(map[string]any)
	if pl["deliveryPlatform"] != "plugin:onebot:qq" || pl["deliverTo"] != "10001/42" {
		t.Fatalf("PUT %v, want the QQ chat", put)
	}
}
