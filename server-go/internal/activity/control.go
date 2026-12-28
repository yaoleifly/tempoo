package activity

// B87a: the recorder's control routes. Go merges and normalizes the config
// (ActivityRecorderService.updateConfig / normalizeConfig), deletes
// sessions, answers the permission routes off macOS and opens System
// Settings itself; Node keeps the recorder's native half (installing a
// config, start, stop, Electron's systemPreferences) behind POST
// /__alma_go/activity/control.

import (
	"context"
	"database/sql"
	"log"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

func (s *Service) goos() string {
	if s.GOOS != "" {
		return s.GOOS
	}
	return runtime.GOOS
}

// platform is process.platform.
func (s *Service) platform() string {
	if g := s.goos(); g != "windows" {
		return g
	}
	return "win32"
}

// control asks Node; a bridge failure or ensureError defers (nothing ran).
func (s *Service) control(r *http.Request, op string, set func(*jsonx.Object)) (*jsonx.Object, error) {
	if s.Control == nil {
		return nil, errDefer
	}
	req := jsonx.NewObject()
	req.Set("op", op)
	if set != nil {
		set(req)
	}
	o, err := s.Control(r.Context(), req)
	if err != nil || o.Val("ensureError") != nil {
		return nil, errDefer
	}
	return o, nil
}

// opError writes the op's own throw as Express's catch would.
func opError(w http.ResponseWriter, r *http.Request, o *jsonx.Object) bool {
	if e, ok := o.Val("error").(string); ok {
		httpx.Error(w, r, http.StatusInternalServerError, e)
		return true
	}
	return false
}

func (s *Service) recorderConfig(r *http.Request) (*jsonx.Object, error) {
	st, err := s.state(r, true)
	if err != nil {
		return nil, err
	}
	if st.Recorder == nil {
		return nil, errDefer
	}
	cfg, ok := jsonx.AsObject(st.Recorder.Val("config"))
	if !ok {
		return nil, errDefer
	}
	return cfg, nil
}

func (s *Service) getConfig(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.IdleConfig != nil {
		if cfg, ok := s.IdleConfig(r.Context()); ok {
			httpx.JSON(w, r, http.StatusOK, cfg)
			return nil
		}
	}
	cfg, err := s.recorderConfig(r)
	if err != nil {
		return err
	}
	httpx.JSON(w, r, http.StatusOK, cfg)
	return nil
}

// configDefaults are DEFAULT_CONFIG's values that normalizeConfig falls
// back to.
var configDefaults = map[string]float64{
	"snapshotDebounceMs": 8_000, "heartbeatIntervalMs": 120_000, "typingPauseMs": 1_200, "ocrEveryN": 3, "jpegQuality": 55,
}

// normalizeConfig is activityRecorderService.ts normalizeConfig over a
// merged config. A value JS would coerce (a truthy non-number under ||)
// defers.
func normalizeConfig(c *jsonx.Object) (*jsonx.Object, error) {
	c = c.Clone()
	orDefault := func(k string) (float64, error) {
		v := c.Val(k)
		if !jsonx.Truthy(v) {
			return configDefaults[k], nil
		}
		f, ok := v.(float64)
		if !ok {
			return 0, errDefer
		}
		return f, nil
	}
	minOrZero := func(k string, min float64) float64 {
		f, ok := c.Val(k).(float64) // Number.isFinite does not coerce
		if !ok || math.IsInf(f, 0) || math.IsNaN(f) || f <= 0 {
			return 0
		}
		return math.Max(min, f)
	}
	type step struct {
		k  string
		fn func(float64) float64
	}
	for _, st := range []step{
		{"snapshotDebounceMs", func(v float64) float64 { return math.Max(3_000, v) }},
		{"heartbeatIntervalMs", func(v float64) float64 { return math.Max(60_000, v) }},
		{"typingPauseMs", func(v float64) float64 { return math.Max(800, v) }},
	} {
		v, err := orDefault(st.k)
		if err != nil {
			return nil, err
		}
		c.Set(st.k, st.fn(v))
	}
	c.Set("visualCheckIntervalMs", minOrZero("visualCheckIntervalMs", 10_000))
	c.Set("browserPollIntervalMs", minOrZero("browserPollIntervalMs", 10_000))
	ocr, err := orDefault("ocrEveryN")
	if err != nil {
		return nil, err
	}
	c.Set("ocrEveryN", math.Max(1, jsRound(ocr)))
	jq, err := orDefault("jpegQuality")
	if err != nil {
		return nil, err
	}
	c.Set("jpegQuality", math.Max(30, math.Min(95, jsRound(jq))))
	if list, ok := c.Val("sensitiveApps").([]any); ok {
		c.Set("sensitiveApps", upgradeSensitiveApps(list))
	} else {
		c.Set("sensitiveApps", defaultSensitiveApps())
	}
	rules := []any{}
	if list, ok := c.Val("ocrRedactRules").([]any); ok {
		for _, x := range list {
			if _, ok := x.(string); ok {
				rules = append(rules, x)
			}
		}
	}
	c.Set("ocrRedactRules", rules)
	return c, nil
}

// putConfig is saveActivityRecorderConfig(req.body) and getConfig(): the
// body goes to the op as sent (Node spreads it over the stored section,
// keeps the strings of its sensitive apps and upgrades them, and the
// recorder follows the section), and the answer is the recorder's config
// after the op.
func (s *Service) putConfig(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	cur, err := s.recorderConfig(r)
	if err != nil {
		return err
	}
	p, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return errDefer // no body, another type, or a non-object: Node's spread
	}
	merged := cur.Clone()
	for _, k := range p.Keys() {
		if k == "__proto__" {
			return errDefer
		}
		merged.Set(k, p.Val(k))
	}
	if _, err := normalizeConfig(merged); err != nil {
		return err // a value Node's Math.max would coerce
	}
	o, err := s.control(r, "update-config", func(q *jsonx.Object) { q.Set("config", p) })
	if err != nil {
		return err
	}
	if opError(w, r, o) {
		return nil
	}
	cfg, err := s.recorderConfig(r)
	if err != nil {
		return err // the op is idempotent: Node's route saves nothing new
	}
	httpx.JSON(w, r, http.StatusOK, cfg)
	return nil
}

func (s *Service) start(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	o, err := s.control(r, "start", nil)
	if err != nil {
		return err
	}
	if opError(w, r, o) {
		return nil
	}
	st, err := s.State(r.Context(), false)
	if err != nil || st.Recorder == nil {
		httpx.Error(w, r, http.StatusInternalServerError, "activity recorder state unavailable")
		return nil
	}
	out, err := s.fullStatus(st)
	if err != nil {
		httpx.Error(w, r, http.StatusInternalServerError, err.Error())
		return nil
	}
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

func (s *Service) stop(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	o, err := s.control(r, "stop", nil)
	if err != nil {
		return err
	}
	if opError(w, r, o) {
		return nil
	}
	out := jsonx.NewObject()
	out.Set("running", false)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

func (s *Service) permissions(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	out := jsonx.NewObject()
	if s.goos() != "darwin" {
		out.Set("platform", s.platform())
		out.Set("screenRecording", "granted")
		out.Set("accessibility", true)
		out.Set("openSettingsCapable", false)
		httpx.JSON(w, r, http.StatusOK, out)
		return nil
	}
	o, err := s.control(r, "permissions", nil)
	if err != nil {
		return err
	}
	if opError(w, r, o) {
		return nil
	}
	out.Set("platform", "darwin")
	out.Set("screenRecording", o.Val("screen"))
	out.Set("accessibility", o.Val("accessibility"))
	out.Set("openSettingsCapable", true)
	out.Set("_shell", true)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

var settingsURLs = map[string]string{
	"screen":        "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture",
	"accessibility": "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility",
}

// objectProtoKeys are the names `urls[which]` finds on Object.prototype.
var objectProtoKeys = map[string]bool{
	"constructor": true, "__proto__": true, "hasOwnProperty": true, "isPrototypeOf": true, "propertyIsEnumerable": true,
	"toLocaleString": true, "toString": true, "valueOf": true, "__defineGetter__": true, "__defineSetter__": true,
	"__lookupGetter__": true, "__lookupSetter__": true,
}

// OpenExternal is shell.openExternal on macOS.
func OpenExternal(ctx context.Context, url string) error {
	return exec.CommandContext(ctx, "open", url).Run()
}

func (s *Service) openPermissions(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, err := parseQuery(r)
	if err != nil {
		return err
	}
	which, ok := q.get("which")
	if !ok {
		which = "screen"
	}
	out := jsonx.NewObject()
	if s.goos() != "darwin" {
		out.Set("ok", false)
		out.Set("reason", "not darwin")
		httpx.JSON(w, r, http.StatusOK, out)
		return nil
	}
	if objectProtoKeys[which] {
		return errDefer
	}
	u, ok := settingsURLs[which]
	if !ok {
		u = settingsURLs["screen"]
	}
	if s.OpenURL == nil {
		return errDefer
	}
	if err := s.OpenURL(r.Context(), u); err != nil {
		httpx.Error(w, r, http.StatusInternalServerError, err.Error())
		return nil
	}
	out.Set("ok", true)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

// deleteSession is ActivityStore.deleteSession on a foreign_keys=ON
// connection, as Node's: events, snapshots and OCR frames cascade.
func (s *Service) deleteSession(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	st, err := s.state(r, false)
	if err != nil {
		return err
	}
	if !st.Store {
		httpx.Error(w, r, http.StatusNotFound, "not initialized")
		return nil
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	id := router.Param(r, "id")
	paths, err := deleteRow(r.Context(), db, id)
	if err != nil {
		return err
	}
	invalidatePerAppCache(db, id)
	removeSessionSnapshotFiles(st.Recorder, paths)
	out := jsonx.NewObject()
	out.Set("ok", true)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

func removeSessionSnapshotFiles(rec *jsonx.Object, paths []string) {
	if len(paths) == 0 {
		return
	}
	var root string
	if rec != nil {
		if cfg, ok := jsonx.AsObject(rec.Val("config")); ok {
			root, _ = cfg.Val("outputDir").(string)
		}
	}
	if root == "" {
		if home, err := os.UserHomeDir(); err == nil {
			root = filepath.Join(home, ".alma", "activity-records")
		}
	}
	if root == "" || !nodeAbs(root) {
		return
	}
	cleanRoot := filepath.Clean(root)
	for _, file := range paths {
		if file == "" || !nodeAbs(file) {
			continue
		}
		resolved, ok, err := realPathWithin(cleanRoot, file)
		if err != nil {
			log.Printf("[ActivityStore] session snapshot path check failed for %s: %v", file, err)
			continue
		}
		if !ok || resolved == cleanRoot {
			continue
		}
		if err := os.Remove(resolved); err != nil {
			if !os.IsNotExist(err) {
				log.Printf("[ActivityStore] snapshot delete error for %s: %v", resolved, err)
			}
			continue
		}
		if dir := filepath.Dir(resolved); dir != cleanRoot {
			if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
				_ = os.Remove(dir)
			}
		}
	}
}

func deleteRow(ctx context.Context, db *sql.DB, id string) ([]string, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		return nil, err
	}
	defer conn.ExecContext(context.Background(), `PRAGMA foreign_keys = OFF`) //nolint:errcheck
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
		}
	}()
	var paths []string
	if rows, err := conn.QueryContext(ctx, `SELECT file_path FROM activity_snapshots WHERE session_id = ?`, id); err == nil {
		for rows.Next() {
			var p sql.NullString
			if err := rows.Scan(&p); err != nil {
				rows.Close()
				return nil, err
			}
			if p.Valid && p.String != "" {
				paths = append(paths, p.String)
			}
		}
		err := rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	var ready string
	if conn.QueryRowContext(ctx, `SELECT value FROM fts_metadata WHERE key = 'ocr_fts_trigram'`).Scan(&ready) == nil && ready == "1" {
		var hasFrame int
		if conn.QueryRowContext(ctx, `SELECT 1 FROM activity_ocr_frames WHERE session_id = ? LIMIT 1`, id).Scan(&hasFrame) == nil {
			_, _ = conn.ExecContext(ctx, `DELETE FROM activity_ocr_fts WHERE frame_id IN (SELECT id FROM activity_ocr_frames WHERE session_id = ?)`, id)
		}
	}
	if _, err = conn.ExecContext(ctx, `DELETE FROM activity_sessions WHERE id = ?`, id); err != nil {
		return nil, err
	}
	if _, err = conn.ExecContext(ctx, `COMMIT`); err != nil {
		return nil, err
	}
	committed = true
	return paths, nil
}
