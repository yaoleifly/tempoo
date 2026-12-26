package refs

// The time-clue reads and seen receipts (B42): GET /api/refs/time-clues,
// GET /api/refs/time-clues/days and POST /api/refs/time-clues/seen, as
// electron/references/{api,timeClues,teamTimeClues,timeClueDays,
// scheduledTimeClues,scheduledDateSources}.ts and src/lib/references/
// dateRange.ts answer them.
//
// Only one-shot ('at') cron jobs reach these routes, so the projection
// needs no croner and no live interval phases: a due time is Date.parse of
// the job's schedule. Inputs whose JS meaning Go does not pin down exactly
// defer to Node: a time zone outside the IANA areas (Intl also takes
// offsets and case variants), dates outside 1970-2037 (LMT and far-future
// rules, where ICU and the zoneinfo files may differ), a schedule that is
// not a plain ISO date-time, a malformed jobs.json entry or clue row, and a
// chip repair (run before the first read) over a message Go cannot read.

import (
	"database/sql"
	"errors"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/botlane"
	"github.com/yetone/alma/server-go/internal/cron"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const dayMs = 86400000

// dateRange is DateReferenceRange; startAt/endAt are epoch ms.
type dateRange struct {
	startDate, endDate, timeZone string
	loc                          *time.Location
	startAt, endAt               int64
}

var rangeIDRe = lazyre.New(`^(\d{4}-\d{2}-\d{2})\.\.(\d{4}-\d{2}-\d{2})~(.+)$`)

var tzAreas = map[string]bool{
	"Africa": true, "America": true, "Antarctica": true, "Arctic": true, "Asia": true, "Atlantic": true,
	"Australia": true, "Europe": true, "Indian": true, "Pacific": true, "Etc": true,
}

var tzNameRe = lazyre.New(`^[A-Za-z]+(/[A-Za-z0-9_+\-]+){1,2}$`)

// zone is the Intl time zone Go can stand in for, or nil (ask Node).
func zone(name string) *time.Location {
	if name != "UTC" && (!tzNameRe.MatchString(name) || !tzAreas[name[:strings.IndexByte(name, '/')]]) {
		return nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil
	}
	return loc
}

// validDate is dateRange.ts's validDate (YYYY-MM-DD that round-trips).
func validDate(v string) (time.Time, bool) {
	if len(v) != 10 || v[4] != '-' || v[7] != '-' {
		return time.Time{}, false
	}
	t, err := time.Parse("2006-01-02", v)
	if err != nil || t.Format("2006-01-02") != v {
		return time.Time{}, false
	}
	return t, true
}

func inYears(t time.Time) bool { return t.Year() >= 1970 && t.Year() <= 2037 }

// midnight is dateRange.ts's midnight: Intl's local wall clock walked to
// the instant that reads 00:00:00 on day, in at most four steps.
func midnight(day time.Time, loc *time.Location) (int64, bool) {
	target := day.UnixMilli()
	guess := target
	for i := 0; i < 4; i++ {
		f := time.UnixMilli(guess).In(loc)
		observed := time.Date(f.Year(), f.Month(), f.Day(), f.Hour(), f.Minute(), f.Second(), 0, time.UTC).UnixMilli()
		if observed == target {
			return guess, true
		}
		guess += target - observed
	}
	return 0, false
}

// parseRangeID is parseDateRangeId. valid=false is its null; deferred
// means the answer depends on something only Node computes faithfully.
func parseRangeID(id string) (rng *dateRange, valid, deferred bool) {
	m := rangeIDRe.FindStringSubmatch(id)
	if m == nil {
		// JS `.` stops at \r,   and   too; Go's only at \n.
		return nil, false, false
	}
	a, okA := validDate(m[1])
	b, okB := validDate(m[2])
	if !okA || !okB || m[1] >= m[2] {
		return nil, false, false
	}
	loc := zone(m[3])
	if loc == nil || !inYears(a) || !inYears(b) {
		return nil, false, true
	}
	start, ok1 := midnight(a, loc)
	end, ok2 := midnight(b, loc)
	if !ok1 || !ok2 {
		return nil, false, false
	}
	return &dateRange{startDate: m[1], endDate: m[2], timeZone: m[3], loc: loc, startAt: start, endAt: end}, true, false
}

// today is naturalDateRange('today', now, tz): the local day and the next,
// or ok=false where that range is null.
func today(now time.Time, loc *time.Location) (start, end string, ok bool) {
	l := now.In(loc)
	d := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
	n := d.Add(24 * time.Hour)
	if !inYears(d) || !inYears(n) {
		return "", "", false
	}
	if _, ok := midnight(d, loc); !ok {
		return "", "", false
	}
	if _, ok := midnight(n, loc); !ok {
		return "", "", false
	}
	return d.Format("2006-01-02"), n.Format("2006-01-02"), true
}

// todayOr is `naturalDateRange('today', now, range.timeZone)?.startDate ?? range.startDate`.
func todayOr(now time.Time, rng *dateRange) string {
	if s, _, ok := today(now, rng.loc); ok {
		return s
	}
	return rng.startDate
}

// ---- one-shot cron jobs --------------------------------------------------

type occurrence struct {
	job           *jsonx.Object
	id            string
	dueAt         int64
	dueISO        string
	threadID      any // string or nil
	previouslyRun bool
}

// readJobs is readCronJobs: jobs.json as a list, [] on any read failure.
// ok=false defers (no directory known, or an entry Node would trip on).
func (s *Service) readJobs() ([]*jsonx.Object, bool) {
	if s.CronDir == nil {
		return nil, false
	}
	dir := s.CronDir()
	if dir == "" {
		return nil, false
	}
	raw, err := os.ReadFile(filepath.Join(dir, "jobs.json"))
	if err != nil {
		return nil, true // readCronJobs' catch: []
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		// JSON.parse and Go's decoder could disagree on what is malformed.
		return nil, false
	}
	arr, isArr := v.([]any)
	if !isArr {
		return nil, true
	}
	jobs := make([]*jsonx.Object, 0, len(arr))
	for _, e := range arr {
		o, ok := jsonx.AsObject(e)
		if !ok {
			return nil, false
		}
		jobs = append(jobs, o)
	}
	return jobs, true
}

// oneShots is scheduledDateSources over the 'at' jobs, with its cap.
func oneShots(jobs []*jsonx.Object, rng *dateRange, limit int) ([]occurrence, bool) {
	var out []occurrence
	for _, job := range jobs {
		if job.Val("scheduleType") != "at" {
			continue
		}
		rc := job.Val("runCount")
		if jsonx.Truthy(rc) {
			if _, isNum := rc.(float64); !isNum {
				return nil, false
			}
		}
		previouslyRun := !jsonx.Truthy(job.Val("enabled")) && jsonx.Truthy(rc) && rc.(float64) > 0
		if !jsonx.Truthy(job.Val("enabled")) && !previouslyRun {
			continue
		}
		id, okID := job.Val("id").(string)
		sched, okS := job.Val("schedule").(string)
		if !okID || !okS {
			return nil, false
		}
		ms, ok := cron.DateParseISO(sched)
		if !ok {
			return nil, false
		}
		t := int64(ms)
		if t < rng.startAt || t >= rng.endAt {
			continue
		}
		if len(out) >= limit {
			break // hasMore: the jobs after this one are not read
		}
		iso, err := cron.ISOString(ms)
		if err != nil {
			return nil, false
		}
		var thread any
		if p, ok := jsonx.AsObject(job.Val("payload")); ok {
			if tid, ok := p.Val("threadId").(string); ok {
				thread = tid
			}
		}
		out = append(out, occurrence{job: job, id: id, dueAt: t, dueISO: iso, threadID: thread, previouslyRun: previouslyRun})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].dueISO < out[j].dueISO })
	return out, true
}

// scheduledClues is scheduledTimeClues.
func (s *Service) scheduledClues(db *sql.DB, r *http.Request, jobs []*jsonx.Object, rng *dateRange) ([]any, bool) {
	byID := map[string]*jsonx.Object{}
	for _, j := range jobs {
		id, ok := j.Val("id").(string)
		if !ok {
			return nil, false
		}
		byID[id] = j
	}
	occ, ok := oneShots(jobs, rng, 200)
	if !ok {
		return nil, false
	}
	out := []any{}
	for _, due := range occ {
		job := byID[due.id]
		threadID := due.threadID
		if p, ok := jsonx.AsObject(job.Val("payload")); ok {
			if src, ok := p.Val("sourceThreadId").(string); ok && src != "" {
				threadID = src
			}
		}
		var linked, title, threadURI any
		if tid, ok := threadID.(string); ok && tid != "" {
			var t sql.NullString
			var inc sql.NullInt64
			err := db.QueryRowContext(r.Context(), `SELECT title, is_incognito FROM chat_threads WHERE id=?`, tid).Scan(&t, &inc)
			switch {
			case err == sql.ErrNoRows:
			case err != nil || !t.Valid:
				return nil, false
			case inc.Int64 == 0:
				linked, title, threadURI = tid, t.String, FormatURI("thread", tid)
			}
		}
		local := time.UnixMilli(due.dueAt).In(rng.loc)
		c := obj("id", "cron:"+due.id, "jobId", due.id, "uri", FormatURI("cron", due.id))
		if name, has := job.Get("name"); has {
			c.Set("name", name)
		}
		c.Set("dueAt", due.dueISO)
		c.Set("date", local.Format("2006-01-02"))
		c.Set("endDate", nil)
		c.Set("time", local.Format("15:04"))
		c.Set("fired", due.previouslyRun)
		c.Set("threadId", linked)
		c.Set("threadTitle", title)
		c.Set("threadUri", threadURI)
		out = append(out, c)
	}
	return out, true
}

// ---- the clue index ------------------------------------------------------

const coversRange = `c.date<? AND COALESCE(c.end_date,c.date)>=?`
const coversDay = `c.date<=? AND COALESCE(c.end_date,c.date)>=?`

// clueObject is `{...JSON.parse(row.clue), ...}`'s base.
func clueObject(raw string) (*jsonx.Object, bool) {
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return nil, false
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, false
	}
	return o.Clone(), true
}

// readClues is readTimeClues.
func (s *Service) readClues(r *http.Request, db *sql.DB, rng *dateRange, threadID string, offset int64) (*jsonx.Object, bool) {
	ctx := r.Context()
	// repairChipClues re-reads old rows through the offline grammar once,
	// before the first read (Go's where it can; else Node's first read).
	var one int
	switch err := db.QueryRowContext(ctx, `SELECT 1 FROM time_clue_repairs WHERE name='chips'`).Scan(&one); {
	case errors.Is(err, sql.ErrNoRows):
		if !repairChipClues(ctx, db) {
			return nil, false
		}
	case err != nil:
		return nil, false
	}
	day := todayOr(s.now(), rng)
	rows, err := db.QueryContext(ctx, `SELECT c.id,c.thread_id,c.clue,m.id AS message_id,m.slot_id,m.created_at,m.metadata,t.title,
      EXISTS(SELECT 1 FROM time_clue_seen s WHERE s.day=? AND s.clue_id=c.id) AS seen
      FROM message_time_clues c JOIN chat_messages m ON m.id=c.message_id JOIN chat_threads t ON t.id=c.thread_id
      WHERE t.is_incognito=0 AND `+botlane.NotLane("t.")+` AND c.ignored=0 AND (`+coversRange+` OR c.thread_id=?)
      AND EXISTS(SELECT 1 FROM json_each(json_extract(t.metadata,'$.activePath')) p WHERE p.value=m.id)
      ORDER BY CASE WHEN `+coversRange+` THEN 0 ELSE 1 END,c.date IS NULL,c.date,m.created_at,c.id LIMIT 51 OFFSET ?`,
		day, rng.endDate, rng.startDate, threadID, rng.endDate, rng.startDate, offset)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	clues := []any{}
	n := 0
	for rows.Next() {
		var id, tid, clue, mid, created, title string
		var slot, meta sql.NullString
		var seen int64
		if err := rows.Scan(&id, &tid, &clue, &mid, &slot, &created, &meta, &title, &seen); err != nil {
			return nil, false
		}
		n++
		if n > 50 {
			continue
		}
		c, ok := clueObject(clue)
		if !ok {
			return nil, false
		}
		mraw := "{}"
		if meta.Valid && meta.String != "" {
			mraw = meta.String
		}
		mv, err := jsonx.Parse([]byte(mraw))
		mo, isObj := jsonx.AsObject(mv)
		if err != nil || !isObj {
			return nil, false
		}
		tz := mo.Val("sentAtTimeZone")
		if !jsonx.Truthy(tz) {
			tz = "unknown"
		}
		ref := mid
		if slot.Valid && slot.String != "" {
			ref = slot.String
		}
		c.Set("id", id)
		c.Set("threadId", tid)
		c.Set("threadTitle", title)
		c.Set("sourceUri", FormatURI("thread", tid, "message", ref))
		c.Set("threadUri", FormatURI("thread", tid))
		c.Set("originalSentAt", created)
		c.Set("originalTimeZone", tz)
		c.Set("seen", seen != 0)
		clues = append(clues, c)
	}
	if rows.Err() != nil {
		return nil, false
	}
	var unread int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) AS count FROM message_time_clues c
        JOIN chat_messages m ON m.id=c.message_id JOIN chat_threads t ON t.id=c.thread_id
        WHERE `+coversRange+` AND `+coversDay+` AND t.is_incognito=0 AND `+botlane.NotLane("t.")+` AND c.ignored=0
        AND EXISTS(SELECT 1 FROM json_each(json_extract(t.metadata,'$.activePath')) p WHERE p.value=m.id)
        AND NOT EXISTS(SELECT 1 FROM time_clue_seen s WHERE s.day=? AND s.clue_id=c.id)`,
		rng.endDate, rng.startDate, day, day, day).Scan(&unread); err != nil {
		return nil, false
	}
	if offset == 0 {
		team, teamUnread, ok := readTeamClues(r, db, rng, day)
		if !ok {
			return nil, false
		}
		clues = append(clues, team...)
		unread += teamUnread
	}
	var next any
	if n > 50 {
		next = offset + 50
	}
	return obj("clues", clues, "unread", unread, "hasMore", n > 50, "nextOffset", next,
		"coverage", "new-original-user-messages-tool-model-or-grammar", "allHistoryIndexed", false), true
}

// readTeamClues is readTeamTimeClues.
func readTeamClues(r *http.Request, db *sql.DB, rng *dateRange, day string) ([]any, int64, bool) {
	ctx := r.Context()
	rows, err := db.QueryContext(ctx, `SELECT c.id,c.thread_id,c.slot_id,c.channel_title,c.author,c.sent_at,c.time_zone,c.clue,
             EXISTS(SELECT 1 FROM time_clue_seen s WHERE s.day=? AND s.clue_id=c.id) AS seen
             FROM team_time_clues c WHERE c.ignored=0 AND `+coversRange+`
             ORDER BY c.date,c.sent_at,c.id LIMIT 200`, day, rng.endDate, rng.startDate)
	if err != nil {
		return nil, 0, false
	}
	defer rows.Close()
	out := []any{}
	for rows.Next() {
		var id, tid, channel, author, sent, clue string
		var slot, tz sql.NullString
		var seen int64
		if err := rows.Scan(&id, &tid, &slot, &channel, &author, &sent, &tz, &clue, &seen); err != nil {
			return nil, 0, false
		}
		c, ok := clueObject(clue)
		if !ok {
			return nil, 0, false
		}
		ref := id
		if slot.String != "" {
			ref = slot.String
		}
		zoneName := "unknown"
		if tz.String != "" {
			zoneName = tz.String
		}
		c.Set("id", id)
		c.Set("threadId", tid)
		c.Set("threadTitle", channel)
		c.Set("sourceUri", FormatURI("thread", tid, "message", ref))
		c.Set("threadUri", FormatURI("thread", tid))
		c.Set("originalSentAt", sent)
		c.Set("originalTimeZone", zoneName)
		c.Set("seen", seen != 0)
		c.Set("team", obj("threadId", tid, "slotId", slot.String, "channelTitle", channel, "author", author))
		out = append(out, c)
	}
	if rows.Err() != nil {
		return nil, 0, false
	}
	var unread int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) AS count FROM team_time_clues c WHERE c.ignored=0 AND `+coversRange+` AND `+coversDay+`
             AND NOT EXISTS(SELECT 1 FROM time_clue_seen s WHERE s.day=? AND s.clue_id=c.id)`,
		rng.endDate, rng.startDate, day, day, day).Scan(&unread); err != nil {
		return nil, 0, false
	}
	return out, unread, true
}

// ---- routes --------------------------------------------------------------

// GET /api/refs/time-clues
func (s *Service) timeClues(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, ok := query(r)
	if !ok {
		return errDefer
	}
	id, _ := qstr(q, "rangeId")
	rng, valid, deferred := parseRangeID(id)
	if deferred {
		return errDefer
	}
	offStr, _ := qstr(q, "offset")
	if offStr == "" {
		offStr = "0"
	}
	off := jsonx.StringToNumber(offStr)
	if !valid || math.IsNaN(off) || off != math.Trunc(off) || off < 0 || off > 1<<53-1 {
		httpx.Error(w, r, 400, "Valid range and offset required")
		return nil
	}
	db := s.db("message_time_clues", "team_time_clues", "time_clue_seen", "time_clue_repairs")
	if db == nil {
		return errDefer
	}
	offset := int64(off)
	scheduled := []any{}
	if offset == 0 {
		jobs, ok := s.readJobs()
		if !ok {
			return errDefer
		}
		if scheduled, ok = s.scheduledClues(db, r, jobs, rng); !ok {
			return errDefer
		}
	}
	thread, _ := qstr(q, "threadId")
	res, ok := s.readClues(r, db, rng, thread, offset)
	if !ok {
		return errDefer
	}
	res.Set("scheduled", scheduled)
	httpx.JSON(w, r, 200, res)
	return nil
}

func addDay(day string, n int) (string, bool) {
	t, ok := validDate(day)
	if !ok {
		return "", false
	}
	return t.AddDate(0, 0, n).Format("2006-01-02"), true
}

// GET /api/refs/time-clues/days
func (s *Service) timeClueDays(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, ok := query(r)
	if !ok {
		return errDefer
	}
	id, _ := qstr(q, "rangeId")
	rng, valid, deferred := parseRangeID(id)
	if deferred {
		return errDefer
	}
	if !valid || rng.endAt-rng.startAt > 62*dayMs {
		httpx.Error(w, r, 400, "Valid range of at most 62 days required")
		return nil
	}
	db := s.db("message_time_clues")
	if db == nil {
		return errDefer
	}
	jobs, ok := s.readJobs()
	if !ok {
		return errDefer
	}
	type span struct{ date, end sql.NullString }
	var spans []span
	read := func(query string) bool {
		rows, err := db.QueryContext(r.Context(), query, rng.endDate, rng.startDate)
		if err != nil {
			return false
		}
		defer rows.Close()
		for rows.Next() {
			var sp span
			if rows.Scan(&sp.date, &sp.end) != nil {
				return false
			}
			spans = append(spans, sp)
		}
		return rows.Err() == nil
	}
	if !read(`SELECT c.date,c.end_date FROM message_time_clues c JOIN chat_messages m ON m.id=c.message_id JOIN chat_threads t ON t.id=c.thread_id
             WHERE t.is_incognito=0 AND ` + botlane.NotLane("t.") + ` AND c.ignored=0 AND c.date<? AND COALESCE(c.end_date,c.date)>=?
             AND EXISTS(SELECT 1 FROM json_each(json_extract(t.metadata,'$.activePath')) p WHERE p.value=m.id)`) {
		return errDefer
	}
	if s.db("team_time_clues") != nil { // no team ledger yet: none, as Node's catch
		if !read(`SELECT c.date,c.end_date FROM team_time_clues c WHERE c.ignored=0 AND c.date<? AND COALESCE(c.end_date,c.date)>=?`) {
			return errDefer
		}
	}
	lastDay, _ := addDay(rng.endDate, -1)
	clueDays := map[string]bool{}
	for _, sp := range spans {
		from := sp.date.String
		to := from
		if sp.end.String != "" {
			to = sp.end.String
		}
		// addDays would throw a RangeError on a malformed day: Node's 422.
		if _, ok := validDate(from); !ok {
			return errDefer
		}
		day := from
		if from < rng.startDate {
			day = rng.startDate
		}
		last := to
		if to >= rng.endDate {
			last = lastDay
		}
		for i := 0; day <= last && i < 400; i++ {
			clueDays[day] = true
			day, _ = addDay(day, 1)
		}
	}
	occ, ok := oneShots(jobs, rng, 500)
	if !ok {
		return errDefer
	}
	cronDays := map[string]bool{}
	for _, o := range occ {
		cronDays[time.UnixMilli(o.dueAt).In(rng.loc).Format("2006-01-02")] = true
	}
	sorted := func(m map[string]bool) []any {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]any, len(keys))
		for i, k := range keys {
			out[i] = k
		}
		return out
	}
	httpx.JSON(w, r, 200, obj("clueDays", sorted(clueDays), "cronDays", sorted(cronDays)))
	return nil
}

// POST /api/refs/time-clues/seen
func (s *Service) timeCluesSeen(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if hasSurrogateEscape(body) {
		return errDefer
	}
	b, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return errDefer
	}
	var rng *dateRange
	valid := false
	if id, isStr := b.Val("rangeId").(string); isStr {
		var deferred bool
		if rng, valid, deferred = parseRangeID(id); deferred {
			return errDefer
		}
	}
	ids, isArr := b.Val("ids").([]any)
	good := valid && isArr && len(ids) <= 50
	var list []string
	for _, v := range ids {
		id, isStr := v.(string)
		if !isStr || utf16Len(id) > 64 {
			good = false
			break
		}
		list = append(list, id)
	}
	if !good {
		httpx.Error(w, r, 400, "Valid range and up to 50 clue IDs required")
		return nil
	}
	start, end, ok := today(s.now(), rng.loc)
	if !ok || rng.startDate != start || rng.endDate != end {
		httpx.Error(w, r, 400, "Seen receipts require the current local day, not past or future dates")
		return nil
	}
	db := s.db("message_time_clues", "team_time_clues", "time_clue_seen")
	if db == nil {
		return errDefer
	}
	day := rng.startDate
	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		return errDefer
	}
	defer tx.Rollback()
	for _, table := range []string{"message_time_clues", "team_time_clues"} {
		for _, id := range list {
			if _, err := tx.ExecContext(r.Context(), `INSERT OR IGNORE INTO time_clue_seen(day,clue_id) SELECT ?,id FROM `+table+` c WHERE id=? AND `+coversDay, day, id, day, day); err != nil {
				return errDefer
			}
		}
	}
	if _, err := tx.ExecContext(r.Context(), `DELETE FROM time_clue_seen WHERE day<?`, day); err != nil {
		return errDefer
	}
	if tx.Commit() != nil {
		return errDefer
	}
	s.effect(nil, "time_clues_seen", obj("day", day))
	httpx.JSON(w, r, 200, obj("ok", true))
	return nil
}

// TodayCluePrompt is prepareTurnRequest's TODAY'S TIME-CLUE REFERENCES
// section (electron/turn-guide.ts timeCluePrompt) for naturalDateRange('today',
// now, zoneName): "" when today has no clue, ok=false where Node must read.
func (s *Service) TodayCluePrompt(r *http.Request, zoneName string, now time.Time) (string, bool) {
	loc := zone(zoneName)
	if loc == nil {
		return "", false
	}
	start, end, ok := today(now, loc)
	if !ok {
		return "", false
	}
	rng, valid, deferred := parseRangeID(start + ".." + end + "~" + zoneName)
	if !valid || deferred {
		return "", false
	}
	db := s.db("message_time_clues", "team_time_clues", "time_clue_seen", "time_clue_repairs")
	if db == nil {
		return "", false
	}
	res, ok := s.readClues(r, db, rng, "", 0)
	if !ok {
		return "", false
	}
	clues, _ := res.Val("clues").([]any)
	if len(clues) == 0 {
		return "", true
	}
	if len(clues) > 8 {
		clues = clues[:8]
	}
	return "\n\nTODAY'S TIME-CLUE REFERENCES (temporary, not this user's current message): " + jsonx.MarshalString(clues) +
		"\nOriginal-human date-expression candidates only, not proof of incomplete work, overdue status, completion or reminder creation. Inspect original sources and later context before use. Unsupported expressions and unindexed history are not covered; this is not all history. Use only relevant sources within the user's requested scope. More candidates: resolve date " +
		rng.startDate + " in " + rng.timeZone + ".", true
}
