package app

import (
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// The model memories are extracted with fails: the app says so with the
// reason, and says when the chat's model did it (Discord: Freedom).
func TestMemoryExtractToast(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	a := New()
	say := func(data string) { a.handleEvent(api.Event{Type: "memory_extraction", Data: []byte(data)}) }

	say(`{"failing":true,"extraction":{"model":"p1:tool","error":"403 no access","inARow":1}}`)
	if len(a.toasts) != 1 {
		t.Fatalf("toasts %d, want 1", len(a.toasts))
	}
	it := a.toasts[0]
	if it.kind != toastError || it.title != "Memories could not be extracted" || it.desc != "tool: 403 no access" || it.onAction == nil {
		t.Fatalf("toast %v %q %q %q", it.kind, it.title, it.desc, it.action)
	}
	if title, desc := memExtractText(&api.MemoryExtraction{Model: "p1:tool", Error: "x", StoodIn: "p2:big"}); title != "Memory's model failed, so big was used" || desc != "tool: x" {
		t.Fatalf("stood in: %q %q", title, desc)
	}
	if say(`{"failing":false}`); a.memExtract != nil || len(a.toasts) != 1 {
		t.Fatalf("mended: %v, toasts %d", a.memExtract, len(a.toasts))
	}
}

// Settings → Memory shows it under the memory tool model while it lasts, and
// not once another model is picked.
func TestMemoryExtractPanel(t *testing.T) {
	var mended atomic.Bool
	a, ch := newUnloadedSettingsApp(t, "memory", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/settings":
			io.WriteString(w, `{"memory":{"enabled":true,"source":"builtin","toolModel":"p1:tool"}}`)
		case r.URL.Path == "/api/memories/stats" && !mended.Load():
			io.WriteString(w, `{"total":0,"bySource":{},"byThread":{},"extraction":{"model":"p1:tool","error":"403 no access","at":"2026-12-26T00:00:00Z","inARow":4}}`)
		case r.URL.Path == "/api/memories/stats":
			io.WriteString(w, `{"total":0,"bySource":{},"byThread":{}}`)
		case strings.HasPrefix(r.URL.Path, "/api/memories"):
			io.WriteString(w, `{"items":[],"total":0}`)
		default:
			io.WriteString(w, `{}`)
		}
	})
	tt := ui.NewTester(a.SettingsView, 980, 3000)
	wait := func(done func() bool) {
		t.Helper()
		pumpSettingsFrames(t, tt, ch, 5*time.Second, done)
	}
	const title = "Memories could not be extracted"
	wait(func() bool { return tt.HasText(title) && tt.HasText("tool: 403 no access") })

	a.sw.set("memory.toolModel", "p1:other")
	wait(func() bool { return !tt.HasText(title) })
	a.sw.set("memory.toolModel", "p1:tool")
	wait(func() bool { return tt.HasText(title) })
	mended.Store(true)
	a.memFetchStats(pageState[memState](&a.sw, "memory"))
	wait(func() bool { return !tt.HasText(title) })
}
