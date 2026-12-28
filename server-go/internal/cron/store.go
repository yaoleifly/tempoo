package cron

import (
	"database/sql"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strconv"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// jobs.json and runs.json, as cronService.ts keeps them: written whole with
// JSON.stringify(v, null, 2) straight into the file (no temp file, as
// Node's writeFileSync), re-read before each job mutation.

func (s *Service) jobsFile() string { return filepath.Join(s.dir, "jobs.json") }
func (s *Service) runsFile() string { return filepath.Join(s.dir, "runs.json") }

func (s *Service) ensureDir() error { return os.MkdirAll(s.dir, 0o777) }

func (s *Service) saveJobs() error {
	if err := s.ensureDir(); err != nil {
		return err
	}
	if err := os.WriteFile(s.jobsFile(), indent(s.jobs), 0o666); err != nil {
		return err
	}
	s.notify()
	return nil
}

// readArray parses a JSON file. A parsed value that is not an array keeps
// Node's behaviour where it can: Node would hold that value and fail on its
// first .find; here it reads as no entries (documented in PLAN.md).
func readArray(path string) ([]any, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, true, err
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return nil, true, err
	}
	a, _ := v.([]any)
	if a == nil {
		a = []any{}
	}
	return a, true, nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// reloadJobs is reloadJobsFromFile.
func (s *Service) reloadJobs() {
	if !exists(s.jobsFile()) {
		return
	}
	a, _, err := readArray(s.jobsFile())
	if err != nil {
		log.Printf("[CronService] Failed to reload jobs.json, keeping in-memory state")
		return
	}
	s.jobs = a
}

// jsGreater is `a > b` for the startedAt values the run sort compares.
func jsGreater(a, b any) bool {
	as, aok := a.(string)
	bs, bok := b.(string)
	if aok && bok {
		return compareUTF16(as, bs) > 0
	}
	x, y := jsonx.ToNumber(primitive(a)), jsonx.ToNumber(primitive(b))
	return x > y
}

func primitive(v any) any {
	if isUndef(v) {
		return nil // ToNumber(undefined) is NaN; nil→0 differs only for hand-edited runs
	}
	return v
}

func compareUTF16(a, b string) int {
	ua, ub := utf16Units(a), utf16Units(b)
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			if ua[i] < ub[i] {
				return -1
			}
			return 1
		}
	}
	return len(ua) - len(ub)
}

// newestFirst is (a, b) => (b.startedAt > a.startedAt ? 1 : -1).
func newestFirst(a, b any) int {
	if jsGreater(get(b, "startedAt"), get(a, "startedAt")) {
		return 1
	}
	return -1
}

// v8Sort sorts like V8's Array.prototype.sort (TimSort): exactly for arrays
// below 64 elements, where it is binary insertion sort over one run, which
// is what decides the order of ties under this comparator. Longer arrays
// merge two runs stably.
func v8Sort(a []any, cmp func(x, y any) int) {
	n := len(a)
	if n < 2 {
		return
	}
	minRun := n
	r := 0
	for minRun >= 64 {
		r |= minRun & 1
		minRun >>= 1
	}
	minRun += r
	var runs [][2]int
	low, remaining := 0, n
	for remaining != 0 {
		cur := countAndMakeRun(a, low, low+remaining, cmp)
		if cur < minRun {
			forced := min(minRun, remaining)
			binaryInsertionSort(a, low, low+cur, low+forced, cmp)
			cur = forced
		}
		runs = append(runs, [2]int{low, cur})
		low += cur
		remaining -= cur
	}
	// Merge the runs left to right, stably (V8 gallops; equal results for
	// a consistent comparator).
	for len(runs) > 1 {
		l, rr := runs[0], runs[1]
		merged := make([]any, 0, l[1]+rr[1])
		i, j := l[0], rr[0]
		for i < l[0]+l[1] && j < rr[0]+rr[1] {
			if cmp(a[j], a[i]) < 0 {
				merged = append(merged, a[j])
				j++
			} else {
				merged = append(merged, a[i])
				i++
			}
		}
		merged = append(merged, a[i:l[0]+l[1]]...)
		merged = append(merged, a[j:rr[0]+rr[1]]...)
		copy(a[l[0]:], merged)
		runs = append([][2]int{{l[0], l[1] + rr[1]}}, runs[2:]...)
	}
}

func countAndMakeRun(a []any, low, high int, cmp func(x, y any) int) int {
	if low+1 == high {
		return 1
	}
	runLength := 2
	desc := cmp(a[low+1], a[low]) < 0
	prev := a[low+1]
	for i := low + 2; i < high; i++ {
		o := cmp(a[i], prev)
		if desc {
			if o >= 0 {
				break
			}
		} else if o < 0 {
			break
		}
		prev = a[i]
		runLength++
	}
	if desc {
		for i, j := low, low+runLength-1; i < j; i, j = i+1, j-1 {
			a[i], a[j] = a[j], a[i]
		}
	}
	return runLength
}

func binaryInsertionSort(a []any, low, start, high int, cmp func(x, y any) int) {
	if low == start {
		start++
	}
	for ; start < high; start++ {
		pivot := a[start]
		left, right := low, start
		for left < right {
			mid := left + ((right - left) >> 1)
			if cmp(pivot, a[mid]) < 0 {
				right = mid
			} else {
				left = mid + 1
			}
		}
		copy(a[left+1:start+1], a[left:start])
		a[left] = pivot
	}
}

// saveRuns is saveRunsSync: 100 newest runs per job, grouped in first-seen
// job order.
func (s *Service) saveRuns() error {
	if err := s.ensureDir(); err != nil {
		return err
	}
	var order []string
	groups := map[string][]any{}
	for _, run := range s.runs {
		k := mapKey(get(run, "jobId"))
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], run)
	}
	trimmed := []any{}
	for _, k := range order {
		arr := groups[k]
		v8Sort(arr, newestFirst)
		if len(arr) > 100 {
			arr = arr[:100]
		}
		trimmed = append(trimmed, arr...)
	}
	s.runs = trimmed
	if err := os.WriteFile(s.runsFile(), indent(s.runs), 0o666); err != nil {
		return err
	}
	s.notify()
	return nil
}

// mapKey is a JS Map key: SameValueZero identity of a primitive. Objects as
// keys (hand-edited files only) are keyed by their JSON.
func mapKey(v any) string {
	switch x := v.(type) {
	case undefinedT:
		return "u"
	case nil:
		return "n"
	case string:
		return "s" + x
	case float64:
		if x == 0 {
			return "f0"
		}
		return "f" + jsonx.FormatNumber(x)
	case bool:
		if x {
			return "bt"
		}
		return "bf"
	}
	return "o" + jsonx.MarshalString(v)
}

// keptError is a run's error as it is kept: one longer than maxResultLength
// by its beginning and its end. A model's error can quote the whole request,
// and a run history keeps a hundred of them a job: routines that kept
// failing had made it 16 MB, held in memory and written out again at
// every step of every run (postmortem/546).
func keptError(e string) string {
	const most = maxResultLength + 64 // one shortened already, its note included
	if len(e) <= most {               // no more UTF-16 units than bytes
		return e
	}
	u := utf16Units(e)
	if len(u) <= most {
		return e
	}
	const tail = maxResultLength / 4
	const head = maxResultLength - tail
	return fromUnits(u[:head]) + "\n… (" + strconv.Itoa(len(u)-head-tail) + " characters left out) …\n" + fromUnits(u[len(u)-tail:])
}

// shortenErrors brings the errors of an older history down to keptError's,
// and says whether there were any.
func (s *Service) shortenErrors() bool {
	changed := false
	for _, r := range s.runs {
		o, ok := jsonx.AsObject(r)
		if !ok {
			continue
		}
		e, _ := o.Val("error").(string)
		if short := keptError(e); short != e {
			o.Set("error", short)
			changed = true
		}
	}
	return changed
}

// loadFromFile reads both files, migrating from SQLite when a file is
// missing, and closes runs a previous backend left open.
func (s *Service) loadFromFile() {
	_ = s.ensureDir()
	if exists(s.jobsFile()) {
		a, _, err := readArray(s.jobsFile())
		if err != nil {
			log.Printf("[CronService] Failed to parse jobs.json, starting fresh")
			a = []any{}
		}
		s.jobs = a
	} else {
		s.jobs = s.migrateJobs()
		if err := s.saveJobs(); err != nil {
			log.Printf("[CronService] save jobs: %v", err)
		}
	}
	shortened := false
	if exists(s.runsFile()) {
		a, _, err := readArray(s.runsFile())
		if err != nil {
			log.Printf("[CronService] Failed to parse runs.json, starting fresh")
			a = []any{}
		}
		s.runs = a
		shortened = s.shortenErrors()
	} else {
		s.runs = s.migrateRuns()
		if err := s.saveRuns(); err != nil {
			log.Printf("[CronService] save runs: %v", err)
		}
	}
	if s.adoptRestartedRuns() || shortened {
		if err := s.saveRuns(); err != nil {
			log.Printf("[CronService] save runs: %v", err)
		}
	}
	log.Printf("[CronService] Loaded %d jobs, %d runs from JSON", len(s.jobs), len(s.runs))
}

func (s *Service) sqlite() *sql.DB {
	if s.DB == nil {
		return nil
	}
	return s.DB()
}

func tableExists(db *sql.DB, name string) bool {
	var n string
	return db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name=?", name).Scan(&n) == nil
}

// rowsAsObjects reads every row as column → value (JS row object).
func rowsAsObjects(db *sql.DB, q string) ([]map[string]any, error) {
	rows, err := db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		m := map[string]any{}
		for i, c := range cols {
			m[c] = sqlValue(vals[i])
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func sqlValue(v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case int64:
		return float64(x)
	case float64:
		return x
	case []byte:
		return string(x)
	case string:
		return x
	case bool:
		if x {
			return float64(1)
		}
		return float64(0)
	}
	return jsonx.ToString(v)
}

func col(m map[string]any, k string) any {
	if v, ok := m[k]; ok {
		return v
	}
	return undefined
}

func (s *Service) migrateJobs() []any {
	db := s.sqlite()
	if db == nil || !tableExists(db, "cron_jobs") {
		return []any{}
	}
	rows, err := rowsAsObjects(db, "SELECT * FROM cron_jobs ORDER BY created_at DESC")
	if err != nil {
		log.Printf("[CronService] SQLite migration failed: %v", err)
		return []any{}
	}
	out := []any{}
	for _, r := range rows {
		payloadSrc := col(r, "payload")
		if !truthy(payloadSrc) {
			payloadSrc = "{}"
		}
		payload, err := jsonx.Parse([]byte(toStr(payloadSrc)))
		if err != nil {
			log.Printf("[CronService] SQLite migration failed: %v", err)
			return []any{}
		}
		j := jsonx.NewObject()
		set(j, "id", col(r, "id"))
		set(j, "name", col(r, "name"))
		set(j, "scheduleType", col(r, "schedule_type"))
		set(j, "schedule", col(r, "schedule"))
		set(j, "executionMode", col(r, "execution_mode"))
		set(j, "payload", payload)
		j.Set("enabled", truthy(col(r, "enabled")))
		set(j, "createdAt", col(r, "created_at"))
		set(j, "updatedAt", col(r, "updated_at"))
		set(j, "lastRunAt", col(r, "last_run_at"))
		set(j, "lastRunResult", col(r, "last_run_result"))
		rc := col(r, "run_count")
		if !truthy(rc) {
			rc = float64(0)
		}
		j.Set("runCount", rc)
		out = append(out, j)
	}
	if len(out) > 0 {
		log.Printf("[CronService] Migrated %d jobs from SQLite", len(out))
	}
	return out
}

func (s *Service) migrateRuns() []any {
	db := s.sqlite()
	if db == nil || !tableExists(db, "cron_job_runs") {
		return []any{}
	}
	rows, err := rowsAsObjects(db, "SELECT * FROM cron_job_runs ORDER BY started_at DESC")
	if err != nil {
		return []any{}
	}
	out := []any{}
	for _, r := range rows {
		o := jsonx.NewObject()
		set(o, "id", col(r, "id"))
		set(o, "jobId", col(r, "job_id"))
		set(o, "startedAt", col(r, "started_at"))
		set(o, "completedAt", col(r, "completed_at"))
		set(o, "result", col(r, "result"))
		set(o, "error", col(r, "error"))
		out = append(out, o)
	}
	if len(out) > 0 {
		log.Printf("[CronService] Migrated %d runs from SQLite", len(out))
	}
	return out
}

// restartedRunError is recorded on a run whose backend restarted and whose
// turn was never resumed.
const restartedRunError = "Backend restarted before completion was verified"

// adoptRestartedRuns handles the runs a backend that stopped mid-run left
// open. One that had started its turn is kept open and follows its thread:
// startup recovery resumes that thread (source "recovery"), and the recovery
// turn's end closes the run with its result, delivered as usual. The
// watchdog closes it as restarted when no turn resumes. A run that never
// reached its thread is closed as restarted at once. It reports whether
// runs changed.
func (s *Service) adoptRestartedRuns() bool {
	changed := false
	now := s.nowMS()
	// Newest first: a job has one run in flight, the rest are leftovers.
	for i := len(s.runs) - 1; i >= 0; i-- {
		run := s.runs[i]
		o, ok := jsonx.AsObject(run)
		if !ok || truthy(get(run, "completedAt")) {
			continue
		}
		changed = true
		jobID := get(run, "jobId")
		threadID, _ := get(run, "threadId").(string)
		runID, _ := get(run, "id").(string)
		exists, cronFor := false, ""
		if threadID != "" {
			exists, cronFor = s.threadCronFor(threadID)
		}
		k := mapKey(jobID)
		if s.findJob(jobID) == nil || !exists || runID == "" || s.active[k] != nil {
			o.Set("completedAt", s.nowISO())
			o.Set("error", restartedRunError)
			continue
		}
		o.Set("resumedAfterRestart", true)
		s.active[k] = &activeGen{threadID: threadID, deliverThreadID: cronFor, jobID: jobID, startedAt: now, lastActivityAt: now, runID: runID, recovering: true}
		s.runThreads[runID] = threadID
		log.Printf("[CronService] Run %s of job %q was cut off by a restart; following its thread %s for the resumed turn", runID, toStr(get(s.findJob(jobID), "name")), threadID)
	}
	return changed
}
