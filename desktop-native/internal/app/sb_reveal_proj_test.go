package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// A folder added as a project is shown in the list, scrolled to and lit,
// also when it was a project before, folded away with the empty ones or
// left out by the list's filter (X: @Gordo_Cheung: a project just added has
// no chat, stays out of sight, and gets added again and again).
func TestProjectAddedIsShown(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)
	chIsolateLocal(t)
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	ux39Scope, ux39Loaded, ux72Active, ux72Loaded = "", true, "", true
	t.Cleanup(func() { ux39Scope, ux39Loaded, ux72Active, ux72Loaded = "", false, "", false })

	for _, dark := range []bool{false, true} {
		root := t.TempDir()
		now := time.Now().UTC()
		at := func(ago time.Duration) string { return now.Add(-ago).Format(time.RFC3339) }
		type ws struct {
			ID         string `json:"id"`
			Name       string `json:"name"`
			Path       string `json:"path"`
			ShowInList bool   `json:"showInList"`
			CreatedAt  string `json:"createdAt"`
		}
		var mu sync.Mutex
		var list []ws
		var threads []map[string]any
		add := func(id, name string, ago time.Duration) {
			dir := filepath.Join(root, name)
			os.MkdirAll(dir, 0o755)
			list = append(list, ws{id, name, dir, true, at(ago)})
		}
		// Fourteen projects at work, and three empty ones from last week.
		for i := range 14 {
			id := fmt.Sprintf("w%d", i)
			add(id, fmt.Sprintf("project-%02d", i), 200*time.Hour)
			for k := range 3 {
				threads = append(threads, map[string]any{"id": fmt.Sprintf("%s-t%d", id, k), "title": fmt.Sprintf("Chat %d of %02d", k, i), "workspaceId": id, "createdAt": at(time.Hour), "updatedAt": at(time.Hour)})
			}
		}
		for _, n := range []string{"alpha-empty", "quiet-empty", "zeta-empty"} {
			add(n, n, 200*time.Hour)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case r.URL.Path == "/api/workspaces" && r.Method == http.MethodPost:
				var b struct{ Path, Name string }
				json.NewDecoder(r.Body).Decode(&b)
				for _, x := range list {
					if x.Path == b.Path {
						w.WriteHeader(http.StatusConflict)
						json.NewEncoder(w).Encode(map[string]any{"error": "Workspace with this path already exists", "workspace": x})
						return
					}
				}
				x := ws{"new-" + b.Name, b.Name, b.Path, true, at(0)}
				list = append(list, x)
				w.WriteHeader(http.StatusCreated)
				json.NewEncoder(w).Encode(x)
			case r.URL.Path == "/api/workspaces":
				json.NewEncoder(w).Encode(list)
			case r.URL.Path == "/api/threads":
				json.NewEncoder(w).Encode(threads)
			default:
				w.Write([]byte(`{}`))
			}
		}))
		defer srv.Close()

		ch := make(chan func(), 256)
		a, _ := liveApp()
		a.settingsTree = map[string]any{}
		a.client = api.NewClient(srv.URL)
		a.post = func(fn func()) { ch <- fn }
		a.connected = true
		a.sidebarMode = "project"
		a.sidebarShown = true
		a.threads = nil
		raw, _ := json.Marshal(threads)
		json.Unmarshal(raw, &a.threads)
		raw, _ = json.Marshal(list)
		json.Unmarshal(raw, &a.sb.workspaces)
		a.sb.wsLoaded = true
		a.current = "w0-t0"
		tt := ui.NewTester(a.View, 1100, 720)
		tt.SetDark(dark)
		drain := func() {
			for {
				select {
				case fn := <-ch:
					fn()
				default:
					return
				}
			}
		}
		frames := func(n int) {
			for range n {
				drain()
				tt.Advance(16 * time.Millisecond)
				tt.Frame()
			}
		}
		seen := func(name string) bool {
			for _, r := range tt.FindAll(name) {
				if r.X < 300 && r.Y > 60 && r.Y+r.H < 700 {
					return true
				}
			}
			return false
		}
		// drop adds root/name as the pointer does and waits until id is lit.
		drop := func(name, id string) {
			t.Helper()
			dir := filepath.Join(root, name)
			os.MkdirAll(dir, 0o755)
			a.sb.mo.hlProj = ""
			if !tt.DropFiles(120, 500, dir) {
				t.Fatal("the sidebar didn't take the drop")
			}
			for end := time.Now().Add(20 * time.Second); a.sb.mo.hlProj != id; {
				if time.Now().After(end) {
					t.Fatalf("%s: lit %q, want %q; %q", name, a.sb.mo.hlProj, id, tt.Texts())
				}
				time.Sleep(2 * time.Millisecond)
				drain()
				tt.Frame()
			}
			frames(16)
			if !seen(name) {
				t.Fatalf("%s isn't in sight: %v in %q", name, tt.FindAll(name), tt.Texts())
			}
		}
		mode := map[bool]string{false: "light", true: "dark"}[dark]

		frames(20)
		if seen("project-13") || tt.HasText("quiet-empty") {
			t.Fatal("the rig's list shows its end at once: too short for this test")
		}
		drop("saturn-new", "new-saturn-new")
		artThumbShot(t, tt, "proj-added-new-"+mode)
		frames(140)
		if a.sb.mo.hlProj != "" {
			t.Fatal("the header stays lit")
		}
		drop("project-00", "w0") // one there before, scrolled past
		drop("quiet-empty", "quiet-empty")
		if !a.sb.projIdleShown {
			t.Fatal("the empty projects stay folded")
		}
		artThumbShot(t, tt, "proj-added-folded-"+mode)

		// Kept to one project: the filter goes.
		a.ux39SetAll([]string{"w1"})
		frames(4)
		if tt.HasText("project-05") {
			t.Fatal("the filter isn't on")
		}
		drop("project-05", "w5")
		if a.ux39ScopeKey() != "" {
			t.Fatalf("the filter is still %q", a.ux39ScopeKey())
		}

		// In a workspace: a new project joins it, one that sits in another
		// takes the list there.
		one := a.ux72Create("One")
		a.ux72Move("w3", one)
		two := a.ux72Create("Two")
		a.ux72Move("w7", two)
		frames(4)
		drop("triton-new", "new-triton-new")
		if sp := a.ux72SpaceOf("new-triton-new"); sp != two {
			t.Fatalf("the new project is in workspace %q, want %q", sp, two)
		}
		drop("project-03", "w3")
		if sp := a.ux72Cur(); sp == nil || sp.ID != one {
			t.Fatalf("the list is on workspace %+v, want One", sp)
		}
		a.ux72Select("")
	}
}
