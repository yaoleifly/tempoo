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

// A task's Chat says where its runs work: a chat of their own each time,
// one conversation, or the main chat (Discord: QC; X: @Yan021631454338).
func TestCronEditChatChoice(t *testing.T) {
	now := time.Now()
	thread := func(b map[string]any) (any, bool) {
		v, ok := b["payload"].(map[string]any)["threadId"]
		return v, ok
	}

	// A new task: each run on its own unless told otherwise.
	f := cronNewForm(now)
	f.prompt = "write a digest"
	if b, ok := f.body(now); !ok || b["executionMode"] != "isolated" {
		t.Fatalf("new task: %v %v", ok, b["executionMode"])
	}
	f.chat = "th9"
	b, _ := f.body(now)
	if id, _ := thread(b); b["executionMode"] != "main" || id != "th9" {
		t.Fatalf("new task in a chat: %v %v", b["executionMode"], id)
	}
	f.chat = cronChatMain
	b, _ = f.body(now)
	if id, set := thread(b); b["executionMode"] != "main" || set {
		t.Fatalf("new task in the main chat: %v %v", b["executionMode"], id)
	}

	j := api.CronJob{Name: "check", ScheduleType: "every", ExecutionMode: "main"}
	j.Payload.SystemEvent, j.Payload.ThreadID = "check mail", "th1"
	j.Schedule = "30m"
	f = cronFormFor(j, now)
	if f.chat != "th1" {
		t.Fatalf("main job in th1 shows %q", f.chat)
	}
	b, _ = f.patch(now)
	if _, set := thread(b); b["executionMode"] != nil || set {
		t.Fatalf("an edit elsewhere moved the job: %v", b)
	}
	f.chat = cronChatNew
	b, _ = f.patch(now)
	if _, set := thread(b); b["executionMode"] != "isolated" || set {
		t.Fatalf("to a new chat each run: %v", b)
	}
	f.chat = cronChatMain
	b, _ = f.patch(now)
	if id, set := thread(b); b["executionMode"] != "main" || !set || id != nil {
		t.Fatalf("to the main chat: %v", b)
	}

	// On its own now, with the conversation it had to go back to.
	j.ExecutionMode = "isolated"
	f = cronFormFor(j, now)
	if f.chat != cronChatNew || f.had != "th1" {
		t.Fatalf("isolated job: %q, had %q", f.chat, f.had)
	}
	f.chat = "th1"
	b, _ = f.patch(now)
	if id, _ := thread(b); b["executionMode"] != "main" || id != "th1" {
		t.Fatalf("back to its conversation: %v", b)
	}

	// No conversation and not the main mode's: nothing to say.
	j.ExecutionMode, j.Payload.ThreadID = "main", ""
	if f = cronFormFor(j, now); f.chat != cronChatMain {
		t.Fatalf("main job with no chat shows %q", f.chat)
	}
}

// cronChatRig is the New task dialog over a server that records what it is
// asked; failJob makes POST /api/cron/jobs fail.
type cronChatRig struct {
	a    *App
	tt   *ui.Tester
	st   *cronState
	mu   sync.Mutex
	log  []string
	body map[string]any
}

func (r *cronChatRig) frames() {
	for i := 0; i < 30; i++ {
		time.Sleep(4 * time.Millisecond)
		r.tt.Advance(16 * time.Millisecond)
		r.tt.Frame()
	}
}

func (r *cronChatRig) calls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.log...)
}

func (r *cronChatRig) pick(t *testing.T, field, label string) {
	t.Helper()
	for _, s := range []string{field, label} {
		if err := r.tt.Click(s); err != nil {
			t.Fatalf("click %q: %v in %q", s, err, r.tt.Texts())
		}
		r.frames()
	}
}

func (r *cronChatRig) shot(name string) {
	if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
		r.tt.SetScale(2)
		var buf bytes.Buffer
		_ = png.Encode(&buf, r.tt.Image())
		_ = os.WriteFile(dir+"/"+name+".png", buf.Bytes(), 0o644)
	}
}

func newCronChatRig(t *testing.T, lang string, failJob bool) *cronChatRig {
	t.Helper()
	fxWithLang(t, lang)
	r := &cronChatRig{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Method != http.MethodGet {
			raw, _ := io.ReadAll(q.Body)
			r.mu.Lock()
			r.log = append(r.log, q.Method+" "+q.URL.Path)
			if q.URL.Path == "/api/cron/jobs" {
				r.body = nil
				_ = json.Unmarshal(raw, &r.body)
			}
			r.mu.Unlock()
		}
		switch {
		case q.Method == http.MethodPost && q.URL.Path == "/api/threads":
			w.Write([]byte(`{"id":"made1","title":"digest"}`))
		case q.Method == http.MethodPost && q.URL.Path == "/api/cron/jobs" && failJob:
			w.WriteHeader(400)
			w.Write([]byte(`{"error":"no"}`))
		case q.Method == http.MethodPost || q.Method == http.MethodDelete:
			w.Write([]byte(`{}`))
		default:
			w.Write([]byte(`[]`))
		}
	}))
	t.Cleanup(srv.Close)
	r.a = New()
	r.a.client = api.NewClient(srv.URL)
	r.a.settingsTree = map[string]any{"general": map[string]any{}}
	r.a.threads = []api.Thread{{ID: "t1", Title: "Trip to Kyoto"}, {ID: "t2", Title: "Weekly report"}}
	r.a.showSettings("cron", "")
	r.tt = ui.NewTester(r.a.SettingsView, 1000, 720)
	r.frames()
	r.st = pageState[cronState](&r.a.sw, "cron")
	r.a.cronEditOpen(r.st, nil)
	r.st.form.prompt, r.st.form.name = "write a digest", "digest"
	r.frames()
	return r
}

// The New task dialog offers the choice itself: a new chat for each run,
// one chat for all of them (made on Save), or a chat picked from the list
// (X: @Yan021631454338).
func TestCronNewTaskChoosesChat(t *testing.T) {
	r := newCronChatRig(t, "en", false)
	r.shot("cron-new-1")
	if err := r.tt.Click("New chat for each run"); err != nil {
		t.Fatalf("the dialog has no Chat choice: %v %q", err, r.tt.Texts())
	}
	r.frames()
	r.shot("cron-new-2")
	for _, s := range []string{"One chat for all runs", "Choose a chat…"} {
		if !r.tt.HasText(s) {
			t.Errorf("no %q: %q", s, r.tt.Texts())
		}
	}
	if err := r.tt.Click("Choose a chat…"); err != nil {
		t.Fatal(err)
	}
	r.frames()
	r.shot("cron-new-3")
	if !r.st.form.picking {
		t.Fatal("the list did not open")
	}
	r.a.cronEditSave(r.st) // nothing chosen yet
	r.frames()
	if c := r.calls(); len(c) != 0 {
		t.Fatalf("saved with no chat chosen: %q", c)
	}
	if err := r.tt.Click("Weekly report"); err != nil {
		t.Fatalf("%v %q", err, r.tt.Texts())
	}
	r.frames()
	r.shot("cron-new-4")
	if r.st.form.chat != "t2" || r.st.form.picking {
		t.Fatalf("picked %q, list open %v", r.st.form.chat, r.st.form.picking)
	}
	r.a.cronEditSave(r.st)
	r.frames()
	if c := r.calls(); len(c) != 1 || c[0] != "POST /api/cron/jobs" {
		t.Fatalf("saved with %q", c)
	}
	if pl, _ := r.body["payload"].(map[string]any); r.body["executionMode"] != "main" || pl["threadId"] != "t2" {
		t.Fatalf("job %v", r.body)
	}
}

func TestCronNewTaskOneChatForAllRuns(t *testing.T) {
	r := newCronChatRig(t, "en", false)
	r.pick(t, "New chat for each run", "One chat for all runs")
	r.a.cronEditSave(r.st)
	r.frames()
	if c := strings.Join(r.calls(), ", "); c != "POST /api/threads, POST /api/cron/jobs" {
		t.Fatalf("saved with %s", c)
	}
	if pl, _ := r.body["payload"].(map[string]any); r.body["executionMode"] != "main" || pl["threadId"] != "made1" {
		t.Fatalf("job %v", r.body)
	}
	if r.st.edit.open {
		t.Fatal("the dialog stayed open")
	}

	// A task that could not be saved leaves no empty chat behind.
	r = newCronChatRig(t, "en", true)
	r.st.form.chat = cronChatOwn
	r.a.cronEditSave(r.st)
	r.frames()
	if c := strings.Join(r.calls(), ", "); c != "POST /api/threads, POST /api/cron/jobs, DELETE /api/threads/made1" {
		t.Fatalf("failed save: %s", c)
	}
}

func TestCronNewTaskChineseShot(t *testing.T) {
	if os.Getenv("ALMA_SHOTS") == "" {
		t.Skip("no ALMA_SHOTS")
	}
	r := newCronChatRig(t, "zh", false)
	r.shot("cron-zh-1")
	if err := r.tt.Click("每次新建对话"); err != nil {
		t.Fatal(err)
	}
	r.frames()
	r.shot("cron-zh-2")
}

// With a heartbeat conversation every job can post in it, and a long
// prompt keeps the dialog inside the window: its fields scroll between
// the fixed title and buttons (Discord: QC).
func TestCronEditLongPromptAndHeartbeat(t *testing.T) {
	fxWithLang(t, "en")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	a := New()
	a.client = api.NewClient(srv.URL)
	a.settingsTree = map[string]any{"heartbeat": map[string]any{"threadId": "hb1"}}
	a.showSettings("cron", "")
	tt := ui.NewTester(a.SettingsView, 900, 420)
	frames := func() {
		for i := 0; i < 40; i++ {
			time.Sleep(5 * time.Millisecond)
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	st := pageState[cronState](&a.sw, "cron")
	j := api.CronJob{ID: "j1", Name: "digest", ScheduleType: "cron", Schedule: "0 9 * * *", ExecutionMode: "isolated"}
	j.Payload.AgentTurn = "检查 https://example.com/a/very/long/path/without/any/spaces/that/keeps/going/and/going/and/going/forever/and/ever/index.html 的更新" + strings.Repeat("每天读一遍未读邮件并写一份简短的摘要。", 40)
	a.cronEditOpen(st, &j)
	main := false
	for _, o := range a.cronChatOpts(&st.form) {
		main = main || o.value == cronChatMain
	}
	if !main {
		t.Fatal("a job without its own conversation cannot post in the heartbeat's")
	}
	frames()
	if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
		var buf bytes.Buffer
		_ = png.Encode(&buf, tt.Image())
		_ = os.WriteFile(dir+"/cron-long.png", buf.Bytes(), 0o644)
	}
	for _, s := range []string{"Edit scheduled task", "Save", "Cancel"} {
		el, ok := tt.Find(s)
		if !ok {
			t.Fatalf("no %q: %q", s, tt.Texts())
		}
		if el.Y < 0 || el.Y+el.H > 420 {
			t.Fatalf("%q at y %v..%v, outside the 420px window", s, el.Y, el.Y+el.H)
		}
	}
}
