// Package cloudsync is the Go port of the experimental cloud sync routes
// (GET /api/cloud-sync/state, POST /api/cloud-sync/{enable, disable,
// push-snapshot}: getCloudSyncState / enableCloudSync / disableCloudSync /
// pushCloudSyncSnapshot in electron/server.ts, over
// electron/cloud-sync/cloudSyncService.ts).
//
// The service's whole state is ~/.config/alma/cloud-sync.json; nothing else
// in Node reads it. Node's CloudSyncService re-reads that file on every
// call (it used to keep a boot-time copy), so the file is the single source
// of truth and a request Go defers sees what Go wrote. Go defers only before
// it has written anything: a config that is not a JSON object, values the
// TS would throw a TypeError on, a relative or NUL-carrying sync dir (Node
// resolves it against its own cwd), and filesystem errors, whose messages
// are Node's.
package cloudsync

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/mcpclient"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "cloud-sync"

// Register adds the group's Go routes, in Node's order.
func Register(r *router.Registry, db func() *sql.DB) {
	s := &service{db: db}
	r.Handle(http.MethodGet, "/api/cloud-sync/state", Group, false, s.state)
	r.Handle(http.MethodPost, "/api/cloud-sync/enable", Group, true, s.enable)
	r.Handle(http.MethodPost, "/api/cloud-sync/disable", Group, false, s.disable)
	r.Handle(http.MethodPost, "/api/cloud-sync/push-snapshot", Group, false, s.pushSnapshot)
}

type service struct {
	db func() *sql.DB
	mu sync.Mutex // one read-modify-write of the config at a time
}

// configPath is CLOUD_SYNC_CONFIG_PATH: os.homedir()/.config/alma/cloud-sync.json.
func configPath() (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", false
	}
	return filepath.Join(home, ".config", "alma", "cloud-sync.json"), true
}

// defaultSyncDir is getDefaultCloudSyncDir() (cloud-sync/constants.ts).
func defaultSyncDir(home string) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs", "Documents", "AlmaSync")
	}
	return filepath.Join(home, "Documents", "AlmaSync")
}

// A `\uD800`-style escape: Go's decoder turns a lone surrogate into U+FFFD
// where JSON.parse keeps it, so such files are Node's.
var surrogateEscape = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// readConfig is readConfig(): the parsed file, or the defaults when it is
// missing or does not parse. ok=false defers: a parsed value that is not an
// object (the TS would throw on it or write through a primitive).
func readConfig() (cfg *jsonx.Object, path string, ok bool) {
	path, ok = configPath()
	if !ok {
		return nil, "", false
	}
	if raw, err := os.ReadFile(path); err == nil {
		if surrogateEscape.Match(raw) {
			return nil, "", false
		}
		text := jsonx.DecodeUTF8(raw)
		if !strings.HasPrefix(text, "\uFEFF") {
			if v, err := jsonx.Parse([]byte(text)); err == nil {
				o, isObj := jsonx.AsObject(v)
				return o, path, isObj
			}
		}
	}
	home, _ := os.UserHomeDir()
	cfg = jsonx.NewObject()
	cfg.Set("enabled", false)
	cfg.Set("syncDir", defaultSyncDir(home))
	cfg.Set("lastSnapshotAt", nil)
	return cfg, path, true
}

// writeConfig is writeConfig(): mkdir -p, then JSON.stringify(config, null, 2).
func writeConfig(path string, cfg *jsonx.Object) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, mcpclient.Indent(cfg), 0o644)
}

// getState is CloudSyncService.getState(): undefined fields drop out.
func getState(cfg *jsonx.Object) *jsonx.Object {
	o := jsonx.NewObject()
	for _, k := range []string{"enabled", "syncDir", "lastSnapshotAt"} {
		if v, ok := cfg.Get(k); ok {
			o.Set(k, v)
		}
	}
	return o
}

func (s *service) state(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg, _, ok := readConfig()
	if !ok {
		return httpx.ErrDefer
	}
	httpx.JSON(w, r, http.StatusOK, getState(cfg))
	return nil
}

func (s *service) enable(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	var body *jsonx.Object
	if len(raw) == 0 && !over && r.Header.Get("Content-Encoding") == "" {
		body = jsonx.NewObject() // Express 4's empty req.body
	} else {
		o, ok := httpx.JSONBody(r, raw, over)
		if !ok {
			return httpx.ErrDefer
		}
		body = o
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg, path, ok := readConfig()
	if !ok {
		return httpx.ErrDefer
	}
	if dir, isStr := body.Val("syncDir").(string); isStr {
		if t := jsonx.TrimJS(dir); t != "" {
			cfg.Set("syncDir", t) // setSyncDir() writes; setEnabled() writes again
		}
	}
	return s.setEnabled(w, r, cfg, path, true)
}

func (s *service) disable(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg, path, ok := readConfig()
	if !ok {
		return httpx.ErrDefer
	}
	return s.setEnabled(w, r, cfg, path, false)
}

// setEnabled is setEnabled(): the flag, the write, the state.
func (s *service) setEnabled(w http.ResponseWriter, r *http.Request, cfg *jsonx.Object, path string, enabled bool) error {
	cfg.Set("enabled", enabled)
	if err := writeConfig(path, cfg); err != nil {
		return httpx.ErrDefer // Node repeats the write and answers with its own error
	}
	httpx.JSON(w, r, http.StatusOK, getState(cfg))
	return nil
}

// isoNow is new Date().toISOString().
func isoNow() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

// settingsValue is `settingsResult ? JSON.parse(settingsResult.settingsData) : null`.
func settingsValue(r *http.Request, db *sql.DB) (any, error) {
	var raw sql.NullString
	err := db.QueryRowContext(r.Context(), `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !raw.Valid {
		return nil, nil // JSON.parse(null) is null
	}
	if surrogateEscape.MatchString(raw.String) {
		return nil, errors.New("lone surrogate")
	}
	return jsonx.Parse([]byte(raw.String))
}

func (s *service) pushSnapshot(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg, path, ok := readConfig()
	if !ok {
		return httpx.ErrDefer
	}
	if !jsonx.Truthy(cfg.Val("enabled")) {
		httpx.Error(w, r, http.StatusInternalServerError, "Cloud sync is not enabled")
		return nil
	}
	syncDir, isStr := cfg.Val("syncDir").(string)
	if !isStr || !filepath.IsAbs(syncDir) || strings.ContainsRune(syncDir, 0) {
		return httpx.ErrDefer
	}
	if s.db == nil || s.db() == nil {
		return httpx.ErrDefer
	}
	settings, err := settingsValue(r, s.db())
	if err != nil {
		return httpx.ErrDefer // JSON.parse's SyntaxError text is V8's
	}
	if err := os.MkdirAll(syncDir, 0o755); err != nil {
		return httpx.ErrDefer
	}
	createdAt := isoNow()
	snap := jsonx.NewObject()
	snap.Set("version", float64(1))
	snap.Set("createdAt", createdAt)
	snap.Set("settings", settings)
	if err := os.WriteFile(filepath.Join(syncDir, "snapshot.json"), mcpclient.Indent(snap), 0o644); err != nil {
		return httpx.ErrDefer
	}
	cfg.Set("lastSnapshotAt", createdAt)
	if err := writeConfig(path, cfg); err != nil {
		return httpx.ErrDefer
	}
	httpx.JSON(w, r, http.StatusOK, successTrue())
	return nil
}

func successTrue() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("success", true)
	return o
}
