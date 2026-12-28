package app

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/sidecar"
)

// electron/remoteLaunch.test.ts, case for case.

var gd1TestHosts = []gd1HostRef{{ID: "mac", Label: "Office Mac"}, {ID: "pc", Label: "Home PC"}}

func gd1Settings(f func(*gd1RemoteLaunch)) gd1RemoteLaunch {
	s := gd1DefaultRemoteLaunch
	if f != nil {
		f(&s)
	}
	return s
}

func gd1Eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestGd1DecideLaunchTarget(t *testing.T) {
	t.Run("reopens the host the user was last in by default", func(t *testing.T) {
		gd1Eq(t, gd1DecideLaunchTarget(gd1Settings(func(s *gd1RemoteLaunch) { s.LastWindow, s.LastHostID = "remote", "pc" }), gd1TestHosts, false),
			gd1Target{Kind: "remote", HostID: "pc"})
	})
	t.Run("opens this computer when the last window was local", func(t *testing.T) {
		gd1Eq(t, gd1DecideLaunchTarget(gd1Settings(func(s *gd1RemoteLaunch) { s.LastWindow, s.LastHostID = "local", "pc" }), gd1TestHosts, false),
			gd1Target{Kind: "local"})
	})
	t.Run("opens this computer when the last host was forgotten", func(t *testing.T) {
		gd1Eq(t, gd1DecideLaunchTarget(gd1Settings(func(s *gd1RemoteLaunch) { s.LastWindow, s.LastHostID = "remote", "gone" }), gd1TestHosts, false),
			gd1Target{Kind: "local"})
	})
	t.Run(`honours "local" even after a host session`, func(t *testing.T) {
		gd1Eq(t, gd1DecideLaunchTarget(gd1Settings(func(s *gd1RemoteLaunch) { s.OpenOnLaunch, s.LastWindow, s.LastHostID = gd1OpenLocal, "remote", "mac" }), gd1TestHosts, false),
			gd1Target{Kind: "local"})
	})
	t.Run("asks with every remembered host", func(t *testing.T) {
		gd1Eq(t, gd1DecideLaunchTarget(gd1Settings(func(s *gd1RemoteLaunch) { s.OpenOnLaunch = gd1OpenAsk }), gd1TestHosts, false),
			gd1Target{Kind: "ask", Hosts: gd1TestHosts})
	})
	t.Run("never asks or goes remote without a remembered host", func(t *testing.T) {
		gd1Eq(t, gd1DecideLaunchTarget(gd1Settings(func(s *gd1RemoteLaunch) { s.OpenOnLaunch = gd1OpenAsk }), nil, false), gd1Target{Kind: "local"})
		gd1Eq(t, gd1DecideLaunchTarget(gd1Settings(func(s *gd1RemoteLaunch) { s.LastWindow, s.LastHostID = "remote", "mac" }), nil, false), gd1Target{Kind: "local"})
	})
	t.Run("client-only goes to the last host, else the most recent one, regardless of openOnLaunch", func(t *testing.T) {
		gd1Eq(t, gd1DecideLaunchTarget(gd1Settings(func(s *gd1RemoteLaunch) { s.OpenOnLaunch, s.LastHostID = gd1OpenLocal, "pc" }), gd1TestHosts, true),
			gd1Target{Kind: "remote", HostID: "pc"})
		gd1Eq(t, gd1DecideLaunchTarget(gd1Settings(func(s *gd1RemoteLaunch) { s.OpenOnLaunch = gd1OpenLocal }), gd1TestHosts, true),
			gd1Target{Kind: "remote", HostID: "mac"})
	})
	t.Run("client-only with no host asks (the dialog that can leave client-only)", func(t *testing.T) {
		gd1Eq(t, gd1DecideLaunchTarget(gd1Settings(nil), nil, true), gd1Target{Kind: "ask", Hosts: []gd1HostRef{}})
	})
}

func TestGd1SettingsRoundTrip(t *testing.T) {
	t.Run("normalizes junk to defaults", func(t *testing.T) {
		gd1Eq(t, gd1NormalizeRemoteLaunch(nil), gd1DefaultRemoteLaunch)
		gd1Eq(t, gd1NormalizeRemoteLaunch(map[string]any{"openOnLaunch": "x", "clientOnly": "yes", "lastHostId": 3.0, "lastWindow": "y"}), gd1DefaultRemoteLaunch)
		gd1Eq(t, gd1RemoteLaunchFromJSON("{not json"), gd1DefaultRemoteLaunch)
	})
	t.Run("patches only remoteLaunch and keeps every other section", func(t *testing.T) {
		js := `{"general":{"language":"zh"},"remoteLaunch":{"openOnLaunch":"ask","clientOnly":false}}`
		var next any
		if err := json.Unmarshal([]byte(gd1PatchRemoteLaunchJSON(js, map[string]any{"lastWindow": "remote", "lastHostId": "mac"})), &next); err != nil {
			t.Fatal(err)
		}
		gd1Eq(t, next, map[string]any{
			"general":      map[string]any{"language": "zh"},
			"remoteLaunch": map[string]any{"openOnLaunch": "ask", "clientOnly": false, "lastWindow": "remote", "lastHostId": "mac"},
		})
		gd1Eq(t, gd1LanguageFromJSON(js), "zh")
		gd1Eq(t, gd1LanguageFromJSON(`{"general":{"language":"system"}}`), "")
		gd1Eq(t, gd1LanguageFromJSON(`{"general":{"language":"auto"}}`), "")
	})
	t.Run("a renderer save cannot roll back the host the user was last in", func(t *testing.T) {
		stored := map[string]any{"remoteLaunch": map[string]any{"openOnLaunch": "lastRemote", "clientOnly": false, "lastWindow": "remote", "lastHostId": "pc"}}
		incoming := map[string]any{"remoteLaunch": map[string]any{"openOnLaunch": "ask", "clientOnly": true, "lastWindow": "local", "lastHostId": "mac"}}
		gd1KeepServerOwned(incoming, stored)
		gd1Eq(t, incoming["remoteLaunch"], map[string]any{"openOnLaunch": "ask", "clientOnly": true, "lastWindow": "remote", "lastHostId": "pc"})

		fresh := map[string]any{"remoteLaunch": map[string]any{"openOnLaunch": "local", "clientOnly": false, "lastWindow": "remote"}}
		gd1KeepServerOwned(fresh, map[string]any{})
		gd1Eq(t, fresh["remoteLaunch"], map[string]any{"openOnLaunch": "local", "clientOnly": false})
	})
	t.Run("--client-only works for one launch without the setting", func(t *testing.T) {
		gd1Eq(t, gd1ClientOnlyRequested([]string{"/Applications/Alma.app", "--client-only"}, gd1Settings(nil)), true)
		gd1Eq(t, gd1ClientOnlyRequested([]string{"/Applications/Alma.app"}, gd1Settings(func(s *gd1RemoteLaunch) { s.ClientOnly = true })), true)
		gd1Eq(t, gd1ClientOnlyRequested([]string{"/Applications/Alma.app"}, gd1Settings(nil)), false)
	})
}

func TestGd1WithTimeout(t *testing.T) {
	err := gd1WithTimeout(context.Background(), 20*time.Millisecond, func(ctx context.Context) error {
		select {} // never settles
	})
	if err == nil || !regexp.MustCompile(`Timed out`).MatchString(err.Error()) {
		t.Fatalf("never-settling probe: %v", err)
	}
	if err := gd1WithTimeout(context.Background(), 20*time.Millisecond, func(context.Context) error { return nil }); err != nil {
		t.Fatalf("settled probe: %v", err)
	}
}

// TestGd1Store runs the direct store (remoteLaunchStore.ts) against a real
// settings row with the backend's own better-sqlite3: the same file and
// format the Electron app reads and writes. It needs Node and an Alma
// server tree (GD1_SERVER_ENTRY, default ~/alma-srv-o7/bin/server.mjs).
func TestGd1Store(t *testing.T) {
	entry := os.Getenv("GD1_SERVER_ENTRY")
	if entry == "" {
		home, _ := os.UserHomeDir()
		entry = filepath.Join(home, "alma-srv-o7", "bin", "server.mjs")
	}
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node")
	}
	if _, err := os.Stat(entry); err != nil {
		t.Skip("no server tree: " + entry)
	}
	node := func() (*sidecar.Gd1Node, error) { return &sidecar.Gd1Node{Name: nodeBin, Require: entry}, nil }
	dir := t.TempDir()
	db := gd1SettingsDBPath(dir)
	s := &gd1Store{dbPath: db, node: node}

	// A fresh install: nothing to read, nothing patched, no file created.
	if js := s.readJSON(); js != "" {
		t.Fatalf("missing db read %q", js)
	}
	if s.patch(map[string]any{"clientOnly": false}) {
		t.Fatal("missing db patched")
	}
	if _, err := os.Stat(db); err == nil {
		t.Fatal("patch created the database")
	}

	// The backend's table (database-sqlite.ts), with no row yet.
	mk := `const D = require('module').createRequire(process.argv[1])('better-sqlite3');
const db = new D(process.argv[2]);
db.exec("CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)");
if (process.argv[3]) db.prepare("INSERT INTO app_settings VALUES ('default', ?, 'c', 'u')").run(process.argv[3]);
db.close();`
	if out, err := exec.Command(nodeBin, "-e", mk, entry, db).CombinedOutput(); err != nil {
		t.Fatalf("create: %v %s", err, out)
	}
	if s.patch(map[string]any{"clientOnly": true}) {
		t.Fatal("patched without a settings row")
	}
	if js := s.readJSON(); js != "" {
		t.Fatalf("no row read %q", js)
	}
	_ = os.Remove(db)

	stored := `{"general":{"language":"ja"},"remoteLaunch":{"openOnLaunch":"ask","clientOnly":false},"zeta":1}`
	if out, err := exec.Command(nodeBin, "-e", mk, entry, db, stored).CombinedOutput(); err != nil {
		t.Fatalf("create: %v %s", err, out)
	}
	if js := s.readJSON(); js != stored {
		t.Fatalf("read %q", js)
	}
	if !s.patch(map[string]any{"lastWindow": "remote", "lastHostId": "mac"}) {
		t.Fatal("patch failed")
	}
	// JSON.stringify of the patched object: the stored keys keep their
	// order, the patch's new keys follow it.
	want := `{"general":{"language":"ja"},"remoteLaunch":{"openOnLaunch":"ask","clientOnly":false,"lastHostId":"mac","lastWindow":"remote"},"zeta":1}`
	js := s.readJSON()
	if js != want {
		t.Fatalf("after patch %q", js)
	}
	got := gd1RemoteLaunchFromJSON(js)
	gd1Eq(t, got, gd1RemoteLaunch{OpenOnLaunch: gd1OpenAsk, LastWindow: "remote", LastHostID: "mac"})
	gd1Eq(t, gd1LanguageFromJSON(js), "ja")
	if !s.patch(map[string]any{"lastHostId": nil, "lastWindow": "local"}) {
		t.Fatal("second patch failed")
	}
	gd1Eq(t, gd1RemoteLaunchFromJSON(s.readJSON()), gd1RemoteLaunch{OpenOnLaunch: gd1OpenAsk, LastWindow: "local"})

	// merge is PUT /api/settings' deepMerge: objects key by key, the rest
	// replaced, what the patch doesn't name left alone.
	patch := map[string]any{
		"general": map[string]any{"theme": "dark"},
		"ui":      map[string]any{"fontSize": 16, "sections": map[string]any{"a": true}},
		"zeta":    []any{"中", nil},
	}
	if ok, err := s.merge(patch); !ok || err != nil {
		t.Fatalf("merge: %v %v", ok, err)
	}
	if ok, err := s.merge(map[string]any{"ui": map[string]any{"sections": map[string]any{"b": false}}}); !ok || err != nil {
		t.Fatalf("second merge: %v %v", ok, err)
	}
	want = `{"general":{"language":"ja","theme":"dark"},"remoteLaunch":{"openOnLaunch":"ask","clientOnly":false,"lastHostId":null,"lastWindow":"local"},"zeta":["中",null],"ui":{"fontSize":16,"sections":{"a":true,"b":false}}}`
	if js := s.readJSON(); js != want {
		t.Fatalf("after merge %q", js)
	}
	// Without a row there is nothing to merge into, and none is made.
	_ = os.Remove(db)
	if ok, err := s.merge(patch); ok || err != nil {
		t.Fatalf("merge without a database: %v %v", ok, err)
	}
	if out, err := exec.Command(nodeBin, "-e", mk, entry, db, "{broken").CombinedOutput(); err != nil {
		t.Fatalf("create: %v %s", err, out)
	}
	if ok, err := s.merge(patch); ok || err == nil {
		t.Fatalf("merged into a row that can't be read: %v %v", ok, err)
	}
}

// TestGd1RunLocallyOpensLocal: a client-only computer that was in a host
// (lastWindow "remote", openOnLaunch the default "lastRemote") and chooses
// "Run Alma locally" restarts into this computer's window. It used to only
// turn clientOnly off, so the restart opened the host again with this
// computer's window hidden, and there was no way back to it.
func TestGd1RunLocallyOpensLocal(t *testing.T) {
	row := `{"remoteLaunch":{"openOnLaunch":"lastRemote","clientOnly":true,"lastHostId":"pc","lastWindow":"remote"}}`
	var relaunched []string
	prevPatch, prevArgv := gd1PatchDirect, gd1Argv
	gd1PatchDirect = func(p map[string]any) bool { row = gd1PatchRemoteLaunchJSON(row, p); return true }
	gd1Argv = func() []string { return []string{"alma", gd1ClientOnlyFlag, "--x"} }
	t.Cleanup(func() { gd1PatchDirect, gd1Argv = prevPatch, prevArgv })
	a := &App{}
	a.gd1.relaunchFn = func(args []string) { relaunched = args }

	a.gd1RunLocally()

	gd1Eq(t, relaunched, []string{"--x"})
	s := gd1RemoteLaunchFromJSON(row)
	if gd1ClientOnlyRequested([]string{"alma", "--x"}, s) {
		t.Fatalf("still client-only: %s", row)
	}
	gd1Eq(t, gd1DecideLaunchTarget(s, gd1TestHosts, false), gd1Target{Kind: "local"})
	// The host stays remembered as the last one (client-only again goes there).
	gd1Eq(t, s.LastHostID, "pc")
}
