// Package ptcstats is the Go port of GET /api/ptc/stats (electron/server.ts
// over tools/ptcStats.ts): the tokens run_script kept out of the model's
// context, from the ptc-stats.json Node's run_script appends to, and the
// record of a run whose session the Go server held (RecordRun, G3c step 4).
//
// Node keeps the parsed file in memory and writes it back synchronously on
// every run, so the file is what Node holds. Go reads the file and builds
// the answer as get() does: `{available: true, ...{...emptyData(),
// ...parsed, daily: parsed.daily ?? {}}, daily: values sorted by date
// descending}`. Node's own fallbacks defer, because their updatedAt is the
// moment Node first loaded the store, which Go cannot know: a missing or
// unreadable file, one that is not a JSON object, and one without
// updatedAt. So does a daily table get() would sort differently or throw
// on (a value that is not an object with a string date, or two equal
// dates).
package ptcstats

import (
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// surrogateEscape finds a \uD800-\uDFFF escape: JSON.parse keeps a lone
// one, which sorts as itself in JS and as U+FFFD here.
var surrogateEscape = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// Group is the route group's kill-switch name.
const Group = "ptc"

// Register adds the route.
func Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/ptc/stats", Group, false, get)
}

// statsPath is ptcStats.ts STATS_PATH: the platform data dir from
// os.homedir(), not ALMA_DATA_DIR.
func statsPath() (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", false
	}
	var dir string
	switch runtime.GOOS {
	case "darwin":
		dir = filepath.Join(home, "Library", "Application Support", "alma")
	case "windows":
		a := os.Getenv("APPDATA")
		if a == "" {
			a = filepath.Join(home, "AppData", "Roaming")
		}
		dir = filepath.Join(a, "alma")
	default:
		x := os.Getenv("XDG_DATA_HOME")
		if x == "" {
			x = filepath.Join(home, ".local", "share")
		}
		dir = filepath.Join(x, "alma")
	}
	return filepath.Join(dir, "ptc-stats.json"), true
}

func get(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	p, ok := statsPath()
	if !ok {
		return httpx.ErrDefer
	}
	fi, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		// G440: no file yet (run_script never ran): load()'s emptyData().
		httpx.JSON(w, r, http.StatusOK, emptyAnswer(jsonx.NewObject(), loadStamp(nil)))
		return nil
	}
	if err != nil {
		return httpx.ErrDefer
	}
	b, err := os.ReadFile(p)
	if err != nil || !utf8.Valid(b) || surrogateEscape.Match(b) {
		return httpx.ErrDefer
	}
	v, err := jsonx.Parse(b)
	if err != nil {
		return httpx.ErrDefer
	}
	if v == nil {
		// G440: JSON null throws on parsed.daily, and load() catches it.
		httpx.JSON(w, r, http.StatusOK, emptyAnswer(jsonx.NewObject(), loadStamp(fi)))
		return nil
	}
	parsed, ok := v.(*jsonx.Object)
	if !ok {
		return httpx.ErrDefer
	}
	stamp := any(nil)
	if !parsed.Has("updatedAt") {
		stamp = loadStamp(fi) // G440: emptyData()'s updatedAt, the spread keeps it
	}
	daily, ok := sortedDaily(parsed.Val("daily"))
	if !ok {
		return httpx.ErrDefer
	}
	out := emptyAnswer(parsed, stamp)
	out.Set("daily", daily)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

// emptyAnswer is `{available: true, ...emptyData(), ...parsed}` with
// emptyData's updatedAt as stamp; daily is [] until the caller sets it.
func emptyAnswer(parsed *jsonx.Object, stamp any) *jsonx.Object {
	out := jsonx.NewObject()
	out.Set("available", true)
	for _, k := range []string{"totalRuns", "totalToolCalls", "totalResultTokens", "totalStdoutTokens", "totalSavedTokens"} {
		out.Set(k, 0.0)
	}
	out.Set("daily", []any{})
	out.Set("updatedAt", stamp)
	for _, k := range parsed.Keys() {
		out.Set(k, parsed.Val(k))
	}
	return out
}

// G440: load() stamps emptyData() when it reads the file again, which is
// when the file's mtime (or its absence) changed; until then it answers
// from its cache with the same updatedAt. Go keeps that stamp the same way.
var (
	stampMu  sync.Mutex
	stampKey = "unset"
	stampAt  string
)

func loadStamp(fi os.FileInfo) string {
	key := "missing"
	if fi != nil {
		key = strconv.FormatInt(fi.ModTime().UnixNano(), 10)
	}
	stampMu.Lock()
	defer stampMu.Unlock()
	if key != stampKey {
		stampKey, stampAt = key, Now().UTC().Format("2006-01-02T15:04:05.000Z")
	}
	return stampAt
}

// sortedDaily is Object.values(parsed.daily ?? {}).sort((a, b) => a.date <
// b.date ? 1 : -1); ok is false where that would differ from a plain
// descending sort or throw.
func sortedDaily(v any) ([]any, bool) {
	out := []any{}
	if v == nil {
		return out, true
	}
	o, ok := v.(*jsonx.Object)
	if !ok {
		return nil, false
	}
	type day struct {
		date []uint16
		v    any
	}
	var days []day
	seen := map[string]bool{}
	for _, k := range o.Keys() {
		d, ok := o.Val(k).(*jsonx.Object)
		if !ok {
			return nil, false
		}
		date, ok := d.Val("date").(string)
		if !ok || seen[date] {
			return nil, false
		}
		seen[date] = true
		days = append(days, day{utf16.Encode([]rune(date)), d})
	}
	sort.Slice(days, func(i, j int) bool { return less16(days[j].date, days[i].date) })
	for _, d := range days {
		out = append(out, d.v)
	}
	return out, true
}

// less16 compares as JS strings do, by UTF-16 code unit.
func less16(a, b []uint16) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return len(a) < len(b)
}

// G3c step 4: the run_script run Go closed (internal/ptchost) is recorded
// here, as recordRun does: Node reloads the file when it changed
// (ptcStats.ts), so both servers write it. The file is replaced whole
// (temp file + rename), as Node's persist now does too, so neither reads
// the other's half-written copy.

var recordMu sync.Mutex

// Now is the clock RecordRun stamps (tests replace it).
var Now = time.Now

// RecordRun is PtcStatsStore.recordRun: the run's totals and today's row
// (UTC), and updatedAt. A file that is missing or is not a JSON object
// starts from emptyData(), as load() does; a counter that is not a number
// counts from 0 (Node would concatenate or yield NaN). It reports whether
// the file was written.
func RecordRun(toolCalls, resultTokens, stdoutTokens int) bool {
	p, ok := statsPath()
	if !ok {
		return false
	}
	recordMu.Lock()
	defer recordMu.Unlock()
	now := Now().UTC()
	stamp := now.Format("2006-01-02T15:04:05.000Z")
	data := jsonx.NewObject()
	for _, k := range []string{"totalRuns", "totalToolCalls", "totalResultTokens", "totalStdoutTokens", "totalSavedTokens"} {
		data.Set(k, 0.0)
	}
	data.Set("daily", jsonx.NewObject())
	data.Set("updatedAt", stamp)
	if b, err := os.ReadFile(p); err == nil {
		if v, err := jsonx.Parse(b); err == nil {
			if parsed, ok := v.(*jsonx.Object); ok {
				for _, k := range parsed.Keys() {
					data.Set(k, parsed.Val(k))
				}
				if d := parsed.Val("daily"); d == nil {
					data.Set("daily", jsonx.NewObject())
				}
			}
		}
	}
	saved := resultTokens - stdoutTokens
	if saved < 0 {
		saved = 0
	}
	add := func(o *jsonx.Object, k string, n int) {
		f, _ := o.Val(k).(float64)
		o.Set(k, f+float64(n))
	}
	add(data, "totalRuns", 1)
	add(data, "totalToolCalls", toolCalls)
	add(data, "totalResultTokens", resultTokens)
	add(data, "totalStdoutTokens", stdoutTokens)
	add(data, "totalSavedTokens", saved)
	daily, ok := data.Val("daily").(*jsonx.Object)
	if !ok {
		daily = jsonx.NewObject()
		data.Set("daily", daily)
	}
	date := stamp[:10]
	day, ok := daily.Val(date).(*jsonx.Object)
	if !ok {
		day = jsonx.NewObject()
		day.Set("date", date)
		day.Set("runs", 0.0)
		day.Set("toolCalls", 0.0)
		day.Set("savedTokens", 0.0)
	}
	add(day, "runs", 1)
	add(day, "toolCalls", toolCalls)
	add(day, "savedTokens", saved)
	daily.Set(date, day)
	data.Set("updatedAt", stamp)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		log.Printf("[PTC] Failed to persist stats: %v", err)
		return false
	}
	tmp := p + ".tmp-" + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(tmp, jsonx.Marshal(data), 0o644); err != nil {
		log.Printf("[PTC] Failed to persist stats: %v", err)
		return false
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		log.Printf("[PTC] Failed to persist stats: %v", err)
		return false
	}
	return true
}

// Node's runs (a session Node holds: the kill switch, a Node-run turn) are
// recorded here too, so this process is the file's only writer (G3c step
// 4b): ptcStats.ts recordRun posts {toolCalls, resultTokens, stdoutTokens}
// to RecordPath when RecordEnv is set, and writes the file itself only
// when it is not (no Go server, ALMA_NODE_PTC_STATS=1) or the post failed.
const (
	RecordPath = "/__alma_go/ptc/record"
	RecordEnv  = "ALMA_GO_PTC_STATS_URL"
)

// RecordChildEnv sets RecordEnv to base+RecordPath (drops it under
// ALMA_NODE_PTC_STATS=1).
func RecordChildEnv(env []string, base string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if len(kv) <= len(RecordEnv) || kv[:len(RecordEnv)+1] != RecordEnv+"=" {
			out = append(out, kv)
		}
	}
	if os.Getenv("ALMA_NODE_PTC_STATS") != "1" && base != "" {
		for len(base) > 0 && base[len(base)-1] == '/' {
			base = base[:len(base)-1]
		}
		out = append(out, RecordEnv+"="+base+RecordPath)
	}
	return out
}

// ServeRecord records one Node run. 204 when it was written; anything else
// tells Node to write it itself.
func ServeRecord(w http.ResponseWriter, r *http.Request) {
	body, over, err := httpx.ReadBody(r, 1<<16)
	if err != nil || over {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	o, ok := httpx.JSONBody(r, body, false)
	if !ok {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	var n [3]int
	for i, k := range []string{"toolCalls", "resultTokens", "stdoutTokens"} {
		f, ok := o.Val(k).(float64)
		if !ok || f < 0 || f != float64(int(f)) {
			http.Error(w, "bad "+k, http.StatusBadRequest)
			return
		}
		n[i] = int(f)
	}
	if !RecordRun(n[0], n[1], n[2]) {
		http.Error(w, "not written", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
