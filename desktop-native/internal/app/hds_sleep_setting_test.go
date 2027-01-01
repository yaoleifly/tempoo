package app

import (
	"bytes"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func hslValues(opts []selOpt) (vals, labels []string) {
	for _, o := range opts {
		vals = append(vals, o.value)
		labels = append(labels, o.label)
	}
	return vals, labels
}

// TestHerdrSleepChoices: Off and the offered times; a stored time Settings
// doesn't offer shows in its place, and a state that quits only task chats
// shows as such after Off.
func TestHerdrSleepChoices(t *testing.T) {
	def := api.HerdrSleep{SleepEnabled: true, SleepMinutes: 30, ReapEnabled: true, ReapMinutes: 10}
	if v := hslValue(def); v != "30" {
		t.Fatalf("default value = %q, want 30", v)
	}
	vals, labels := hslValues(hslOpts(def))
	if want := []string{"0", "15", "30", "60", "120", "240"}; !reflect.DeepEqual(vals, want) {
		t.Fatalf("values = %v, want %v", vals, want)
	}
	if want := []string{"Off", "15 min", "30 min", "1 h", "2 h", "4 h"}; !reflect.DeepEqual(labels, want) {
		t.Fatalf("labels = %v, want %v", labels, want)
	}

	odd := api.HerdrSleep{SleepEnabled: true, SleepMinutes: 45, ReapEnabled: true, ReapMinutes: 10}
	vals, labels = hslValues(hslOpts(odd))
	if want := []string{"0", "15", "30", "45", "60", "120", "240"}; !reflect.DeepEqual(vals, want) || labels[3] != "45 min" {
		t.Fatalf("45 min stored: values %v labels %v", vals, labels)
	}
	vals, labels = hslValues(hslOpts(api.HerdrSleep{SleepEnabled: true, SleepMinutes: 1440, ReapEnabled: true}))
	if vals[len(vals)-1] != "1440" || labels[len(labels)-1] != "24 h" {
		t.Fatalf("a day stored: values %v labels %v", vals, labels)
	}

	off := api.HerdrSleep{SleepMinutes: 30, ReapMinutes: 10}
	if v := hslValue(off); v != "0" {
		t.Fatalf("off value = %q, want 0", v)
	}
	tasks := api.HerdrSleep{SleepMinutes: 30, ReapEnabled: true, ReapMinutes: 10}
	if v := hslValue(tasks); v != hslTasksOnly {
		t.Fatalf("tasks-only value = %q", v)
	}
	vals, labels = hslValues(hslOpts(tasks))
	if vals[1] != hslTasksOnly || labels[1] != "Task chats only" || len(vals) != 7 {
		t.Fatalf("tasks-only: values %v labels %v", vals, labels)
	}

	if got, want := hslChange("0"), map[string]any{"sleep_enabled": false, "reap_enabled": false}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Off sends %v, want %v", got, want)
	}
	if got, want := hslChange("120"), map[string]any{"sleep_enabled": true, "sleep_minutes": 120, "reap_enabled": true, "reap_minutes": 120}; !reflect.DeepEqual(got, want) {
		t.Fatalf("2 h sends %v, want %v", got, want)
	}
}

// TestHerdrSleepRow: General → Advanced shows the computer's setting, and
// choosing Off there turns idle sleep and task chats' quitting off on the
// computer (X: @Orz_C).
func TestHerdrSleepRow(t *testing.T) {
	var mu sync.Mutex
	settings := map[string]any{"sleep_enabled": true, "sleep_minutes": 30, "reap_enabled": true, "reap_minutes": 10, "enabled": false}
	var puts []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/herdr/archive":
			_ = json.NewEncoder(w).Encode(map[string]any{"settings": settings, "chats": []any{}})
		case r.Method == http.MethodPut && r.URL.Path == "/api/herdr/archive/settings":
			b, _ := io.ReadAll(r.Body)
			var change map[string]any
			_ = json.Unmarshal(b, &change)
			puts = append(puts, change)
			for k, v := range change {
				settings[k] = v
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"settings": settings})
		default:
			w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	prevAdv, prevHsl := sAdvOpen["general"], hsl
	sAdvOpen["general"] = true
	hsl = hslState{}
	defer func() { sAdvOpen["general"], hsl = prevAdv, prevHsl }()

	a := New()
	a.client = api.NewClient(srv.URL)
	a.settingsTree = map[string]any{"general": map[string]any{"theme": "light"}}
	a.themeSetting = "light"
	a.showSettings("general", "")
	tt := ui.NewTester(a.SettingsView, 980, 3200)
	tt.SetScale(2)
	frames := func(n int) {
		for i := 0; i < n; i++ {
			time.Sleep(2 * time.Millisecond)
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
		}
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for i := 0; i < 300 && !ok(); i++ {
			frames(1)
		}
		if !ok() {
			t.Fatalf("waited for %s; texts: %q", what, tt.Texts())
		}
	}
	until("the row", func() bool { return tt.HasText("Put idle agents to sleep") && tt.HasText("30 min") })
	if err := tt.Click("30 min"); err != nil {
		t.Fatal(err)
	}
	frames(40)
	until("the list", func() bool { return tt.HasText("4 h") })
	if dir := os.Getenv("ALMA_SETTINGS_SHOTS"); dir != "" {
		var b bytes.Buffer
		_ = png.Encode(&b, tt.Image())
		_ = os.WriteFile(filepath.Join(dir, "agent-sleep-menu.png"), b.Bytes(), 0o644)
	}
	r, ok := tt.Find("4 h")
	if !ok {
		t.Fatal("no 4 h item")
	}
	// Off is the first item, one row above 15 min's row above 30 min's…
	// clicked by its own text in the list, under the trigger.
	offs := tt.FindAll("Off")
	var off ui.Rect
	for _, o := range offs {
		if o.X > r.X-40 && o.X < r.X+40 && o.Y < r.Y {
			off = o
		}
	}
	if off.W == 0 {
		t.Fatalf("no Off item near %+v among %+v", r, offs)
	}
	tt.ClickAt(off.X+off.W/2, off.Y+off.H/2)
	until("the PUT", func() bool { mu.Lock(); defer mu.Unlock(); return len(puts) == 1 })
	mu.Lock()
	got := puts[0]
	mu.Unlock()
	if want := map[string]any{"sleep_enabled": false, "reap_enabled": false}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Off sent %v, want %v", got, want)
	}
	frames(40)
	until("Off on the row", func() bool { return !tt.HasText("30 min") && hslValue(hsl.cur) == "0" })
	if dir := os.Getenv("ALMA_SETTINGS_SHOTS"); dir != "" {
		var b bytes.Buffer
		_ = png.Encode(&b, tt.Image())
		_ = os.WriteFile(filepath.Join(dir, "agent-sleep-off.png"), b.Bytes(), 0o644)
	}
}
