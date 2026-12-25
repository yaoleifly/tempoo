package activity

// B87a: POST summary/daily/:dateKey and summary/weekly/:endDateKey
// (electron/services/activitySummary.ts generateDailySummary /
// generateWeeklySummary): the day's sessions aggregated, the tool model's
// optional narrative, and the activity_summaries upsert. The recorder's own
// day-rollover summary (maybeGenerateYesterdaysSummary) reaches this code
// through ServeNode when ALMA_GO_ACTIVITY_URL is set.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// TextGen is the tool model's generateText (toolgen.Service).
type TextGen interface {
	Text(ctx context.Context, providerID, modelID, instructions, prompt string, u toolgen.Usage) (string, bool, error)
}

// strictDateKey is what Go parses the way parseDateKey does. Other keys
// (Number() of a part, Date's 0–99 year mapping, Invalid Date) defer.
var strictDateKey = lazyre.New(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

func parseDateKey(s string) (y, m, d int, ok bool) {
	if !strictDateKey.MatchString(s) {
		return 0, 0, 0, false
	}
	y, _ = strconv.Atoi(s[:4])
	m, _ = strconv.Atoi(s[5:7])
	d, _ = strconv.Atoi(s[8:])
	if y < 100 {
		return 0, 0, 0, false
	}
	return y, m, d, true
}

func pad2(n int) string {
	if n < 10 && n >= 0 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// yyyyMmDd is `${getFullYear()}-${pad2(month)}-${pad2(date)}` in local time.
func yyyyMmDd(t time.Time) string {
	return strconv.Itoa(t.Year()) + "-" + pad2(int(t.Month())) + "-" + pad2(t.Day())
}

func localDay(y, m, d int) time.Time { return time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.Local) }

// weekKeyOf is activitySummary.ts weekKeyOf (its ISO-week approximation).
func weekKeyOf(t time.Time) string {
	date := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	dayNum := (int(date.Weekday()) + 6) % 7
	date = date.AddDate(0, 0, 3-dayNum)
	first := time.Date(date.Year(), 1, 4, 0, 0, 0, 0, time.UTC)
	diff := float64(date.UnixMilli()-first.UnixMilli()) / 86400000
	week := 1 + jsRound((diff-float64((int(first.Weekday())+6)%7))/7)
	return strconv.Itoa(date.Year()) + "-W" + pad2(int(week))
}

// localHour is new Date(ms).getHours(); ok false for an Invalid Date.
func localHour(ms float64) (int, bool) {
	if math.Abs(ms) > 8.64e15 {
		return 0, false
	}
	return time.UnixMilli(int64(math.Trunc(ms))).In(time.Local).Hour(), true
}

type appTotal struct {
	app string
	ms  float64
}

// topApps is [...map].map(round).sort(desc).slice(0, 10).
func topApps(a *appDurations) []appTotal {
	out := make([]appTotal, 0, len(a.keys))
	for _, k := range a.keys {
		out = append(out, appTotal{k, jsRound(a.m[k])})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ms > out[j].ms })
	if len(out) > 10 {
		out = out[:10]
	}
	return out
}

func appsJSON(apps []appTotal) []any {
	out := make([]any, len(apps))
	for i, a := range apps {
		o := jsonx.NewObject()
		o.Set("app", a.app)
		o.Set("durationMs", a.ms)
		out[i] = o
	}
	return out
}

type keyMoment struct {
	id         any
	title      string
	startedAt  float64
	durationMs float64
}

type dailyStats struct {
	dateKey             string
	sessionCount        int
	totalActiveMs       float64
	analyzed, notWorth  int
	snapshots, ocrChars float64
	apps                []appTotal
	hours               [24]int
	moments             []keyMoment
}

func (d *dailyStats) json() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("dateKey", d.dateKey)
	o.Set("sessionCount", float64(d.sessionCount))
	o.Set("totalActiveMs", d.totalActiveMs)
	o.Set("analyzedCount", float64(d.analyzed))
	o.Set("notWorthCount", float64(d.notWorth))
	o.Set("snapshotCount", d.snapshots)
	o.Set("ocrCharCount", d.ocrChars)
	o.Set("apps", appsJSON(d.apps))
	hours := make([]any, 24)
	for h, c := range d.hours {
		ho := jsonx.NewObject()
		ho.Set("hour", float64(h))
		ho.Set("count", float64(c))
		hours[h] = ho
	}
	o.Set("hours", hours)
	moments := make([]any, len(d.moments))
	for i, m := range d.moments {
		mo := jsonx.NewObject()
		mo.Set("sessionId", m.id)
		mo.Set("title", m.title)
		mo.Set("startedAt", m.startedAt)
		mo.Set("durationMs", m.durationMs)
		moments[i] = mo
	}
	o.Set("keyMoments", moments)
	return o
}

// numOr0 is `row.x ?? 0` read as a number; anything else defers (JS would
// concatenate or coerce).
func numOr0(v any) (float64, error) {
	switch x := v.(type) {
	case nil:
		return 0, nil
	case float64:
		return x, nil
	}
	return 0, errDefer
}

// aggregateDaily is activitySummary.ts aggregateDaily.
func aggregateDaily(db *sql.DB, y, m, d int, dateKey string, now float64) (*dailyStats, error) {
	start := localDay(y, m, d)
	end := localDay(y, m, d+1)
	since, until := float64(start.UnixMilli()), float64(end.UnixMilli())
	sessions, err := sessionRows(listSessions(db, 1000, 0, &since, &until, ""))
	if err != nil {
		return nil, err
	}
	st := &dailyStats{dateKey: dateKey, sessionCount: len(sessions)}
	apps := &appDurations{}
	for _, s := range sessions {
		duration := 0.0
		switch {
		case s.durationMs != nil:
			duration = *s.durationMs
		case s.endedAt != nil && *s.endedAt != 0:
			duration = *s.endedAt - s.startedAt
		}
		st.totalActiveMs += math.Max(0, duration)
		sc, err := numOr0(s.obj.Val("snapshotCount"))
		if err != nil {
			return nil, err
		}
		st.snapshots += sc
		if s.status == "analyzed" {
			st.analyzed++
		}
		if s.status == "not_worth" {
			st.notWorth++
		}
		per, err := perAppSession(db, s, now)
		if err != nil {
			return nil, err
		}
		for _, k := range per.keys {
			apps.add(k, per.m[k])
		}
		if h, ok := localHour(s.startedAt); ok {
			st.hours[h]++
		}
		if s.status == "analyzed" && jsonx.Truthy(s.title) {
			title, ok := s.title.(string)
			if !ok {
				return nil, errDefer // a non-string title, stored as is
			}
			st.moments = append(st.moments, keyMoment{s.id, title, s.startedAt, duration})
		}
		frames, err := listOCR(db, s.id, 500)
		if err != nil {
			return nil, err
		}
		for _, f := range frames {
			c, err := numOr0(f.r.get("char_count"))
			if err != nil {
				return nil, err
			}
			st.ocrChars += c
		}
	}
	sort.SliceStable(st.moments, func(i, j int) bool { return st.moments[i].durationMs > st.moments[j].durationMs })
	if len(st.moments) > 10 {
		st.moments = st.moments[:10]
	}
	st.apps = topApps(apps)
	return st, nil
}

type dayTotal struct {
	key      string
	activeMs float64
	sessions int
}

type weeklyStats struct {
	weekKey, startDate, endDate string
	totalActiveMs               float64
	sessionCount                int
	apps                        []appTotal
	daily                       []dayTotal
}

func (w *weeklyStats) json() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("weekKey", w.weekKey)
	o.Set("startDate", w.startDate)
	o.Set("endDate", w.endDate)
	o.Set("totalActiveMs", w.totalActiveMs)
	o.Set("sessionCount", float64(w.sessionCount))
	o.Set("apps", appsJSON(w.apps))
	daily := make([]any, len(w.daily))
	for i, d := range w.daily {
		do := jsonx.NewObject()
		do.Set("dateKey", d.key)
		do.Set("activeMs", d.activeMs)
		do.Set("sessionCount", float64(d.sessions))
		daily[i] = do
	}
	o.Set("daily", daily)
	return o
}

// aggregateWeekly is aggregateWeekly over the 7 days ending on y-m-d.
func aggregateWeekly(db *sql.DB, y, m, d int, now float64) (*weeklyStats, error) {
	endDate := localDay(y, m, d)
	startDate := localDay(y, m, d-6)
	w := &weeklyStats{weekKey: weekKeyOf(endDate), startDate: yyyyMmDd(startDate), endDate: yyyyMmDd(endDate)}
	apps := &appDurations{}
	for i := 0; i < 7; i++ {
		day := localDay(startDate.Year(), int(startDate.Month()), startDate.Day()+i)
		key := yyyyMmDd(day)
		st, err := aggregateDaily(db, day.Year(), int(day.Month()), day.Day(), key, now)
		if err != nil {
			return nil, err
		}
		w.daily = append(w.daily, dayTotal{key, st.totalActiveMs, st.sessionCount})
		w.totalActiveMs += st.totalActiveMs
		w.sessionCount += st.sessionCount
		for _, a := range st.apps {
			apps.add(a.app, a.ms)
		}
	}
	w.apps = topApps(apps)
	return w, nil
}

func minutes(ms float64) string { return num(jsRound(ms / 60000)) }

func topAppsLine(apps []appTotal) string {
	var parts []string
	for i, a := range apps {
		if i == 5 {
			break
		}
		parts = append(parts, a.app+" ("+minutes(a.ms)+"m)")
	}
	if len(parts) == 0 {
		return "(none)"
	}
	return strings.Join(parts, ", ")
}

func describeDaily(s *dailyStats) string {
	var moments []string
	for i, m := range s.moments {
		if i == 5 {
			break
		}
		moments = append(moments, "• "+m.title)
	}
	ml := strings.Join(moments, "\n")
	if ml == "" {
		ml = "(none)"
	}
	return "Date: " + s.dateKey + "\n" +
		"Active time: " + minutes(s.totalActiveMs) + " minutes across " + strconv.Itoa(s.sessionCount) + " sessions\n" +
		"Analyzed: " + strconv.Itoa(s.analyzed) + "   Not worth: " + strconv.Itoa(s.notWorth) + "\n" +
		"Top apps: " + topAppsLine(s.apps) + "\n\nNotable sessions:\n" + ml
}

func describeWeekly(w *weeklyStats) string {
	var daily []string
	for _, d := range w.daily {
		daily = append(daily, d.key+": "+minutes(d.activeMs)+"m ("+strconv.Itoa(d.sessions)+" sessions)")
	}
	return "Week " + w.weekKey + " (" + w.startDate + " … " + w.endDate + ")\n" +
		"Total active time: " + minutes(w.totalActiveMs) + " minutes across " + strconv.Itoa(w.sessionCount) + " sessions\n" +
		"Top apps: " + topAppsLine(w.apps) + "\n\nDaily breakdown:\n" + strings.Join(daily, "\n")
}

const narrativeSystem = `You write short narrative summaries of the user's computing activity. 3-6 sentences. Neutral, factual, avoid speculation or value judgements. Write in the same language the apps/OCR text are in (default English).`

// narrative is generateNarrative: (text, model), each nil when absent;
// errDefer when the tool model is Node's to build or resolve.
func (s *Service) narrative(ctx context.Context, db *sql.DB, body string) (text, model any, err error) {
	res, err := toolmodel.Resolve(db, false)
	if err != nil {
		return nil, nil, errDefer
	}
	m := res.Val("model")
	if !jsonx.Truthy(m) {
		return nil, nil, nil
	}
	str, ok := m.(string)
	if !ok {
		return nil, nil, errDefer
	}
	pid, mid, ok := embeddings.ParseModelString(str)
	if !ok {
		return nil, nil, nil
	}
	if s.Gen == nil {
		return nil, nil, errDefer
	}
	out, ok, err := s.Gen.Text(context.WithoutCancel(ctx), pid, mid, narrativeSystem, body, toolgen.Usage{})
	if errors.Is(err, toolgen.ErrNode) {
		return nil, nil, errDefer
	}
	if err == nil && !ok {
		return nil, nil, nil // getAIModelByProviderId → null
	}
	if err != nil {
		log.Printf("[ActivitySummary] narrative generation failed: %v", err)
		return nil, str, nil
	}
	return jsonx.TrimJS(out), str, nil
}

// upsertSummary is ActivityStore.upsertSummary, then getSummary.
func upsertSummary(ctx context.Context, db *sql.DB, kind, key string, summary any, stats *jsonx.Object, model any, partial bool, t float64) (*jsonx.Object, error) {
	p := 0
	if partial {
		p = 1
	}
	statsJSON := jsonx.MarshalString(stats)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck
	var one int
	switch err := tx.QueryRowContext(ctx, `SELECT 1 FROM activity_summaries WHERE kind = ? AND date_key = ?`, kind, key).Scan(&one); {
	case err == nil:
		_, err = tx.ExecContext(ctx, `UPDATE activity_summaries
                       SET summary = ?, stats = ?, model = ?, is_partial = ?, updated_at = ?
                     WHERE kind = ? AND date_key = ?`, summary, statsJSON, model, p, sqlNum(t), kind, key)
		if err != nil {
			return nil, err
		}
	case errors.Is(err, sql.ErrNoRows):
		_, err = tx.ExecContext(ctx, `INSERT INTO activity_summaries (id, kind, date_key, summary, stats, model, is_partial, created_at, updated_at)
                     VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, kind+":"+key, kind, key, summary, statsJSON, model, p, sqlNum(t), sqlNum(t))
		if err != nil {
			return nil, err
		}
	default:
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	rows, err := queryRows(db, `SELECT * FROM activity_summaries WHERE kind = ? AND date_key = ?`, kind, key)
	if err != nil || len(rows) == 0 {
		return nil, errDefer
	}
	return toSummary(rows[0])
}

// generate is generateDailySummary / generateWeeklySummary.
func (s *Service) generate(ctx context.Context, kind, key string, withNarrative bool) (*jsonx.Object, error) {
	db, err := s.db()
	if err != nil {
		return nil, err
	}
	y, m, d, ok := parseDateKey(key)
	if !ok {
		return nil, errDefer
	}
	now := s.now()
	nowMs := float64(now.UnixMilli())
	partial := key >= yyyyMmDd(now)
	var stats *jsonx.Object
	var body, storeKey string
	if kind == "daily" {
		st, err := aggregateDaily(db, y, m, d, key, nowMs)
		if err != nil {
			return nil, err
		}
		stats, body, storeKey = st.json(), describeDaily(st), key
	} else {
		w, err := aggregateWeekly(db, y, m, d, nowMs)
		if err != nil {
			return nil, err
		}
		stats, body, storeKey = w.json(), describeWeekly(w), w.weekKey
	}
	var text, model any
	if withNarrative {
		if text, model, err = s.narrative(ctx, db, body); err != nil {
			return nil, err
		}
	}
	return upsertSummary(ctx, db, kind, storeKey, text, stats, model, partial, float64(s.now().UnixMilli()))
}

func (s *Service) generateRoute(kind string) router.Handler {
	param := "dateKey"
	if kind == "weekly" {
		param = "weekKey" // Node names it endDateKey; one name per path segment here
	}
	return func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		q, err := parseQuery(r)
		if err != nil {
			return err
		}
		if _, err := s.state(r, true); err != nil {
			return err
		}
		narr, _ := q.get("narrative")
		out, err := s.generate(r.Context(), kind, router.Param(r, param), narr == "true")
		if err != nil {
			if errors.Is(err, errDefer) {
				return err
			}
			httpx.Error(w, r, http.StatusInternalServerError, err.Error())
			return nil
		}
		httpx.JSON(w, r, http.StatusOK, out)
		return nil
	}
}

// serveDailySummary answers {op: 'daily-summary', dateKey} on
// NodeBridgePath: generateDailySummary with the narrative. {ok: true}, or
// {defer: true} when Go would not serve it (Node then runs its own), or a
// 500 {error}.
func (s *Service) serveDailySummary(w http.ResponseWriter, r *http.Request, body []byte) {
	var req struct {
		Op      string `json:"op"`
		DateKey string `json:"dateKey"`
	}
	if err := json.Unmarshal(body, &req); err != nil || req.Op != "daily-summary" {
		httpx.Error(w, r, http.StatusBadRequest, "bad request")
		return
	}
	o := jsonx.NewObject()
	if _, err := s.generate(r.Context(), "daily", req.DateKey, true); err != nil {
		if errors.Is(err, errDefer) {
			o.Set("defer", true)
			httpx.JSON(w, r, http.StatusOK, o)
			return
		}
		httpx.Error(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	o.Set("ok", true)
	httpx.JSON(w, r, http.StatusOK, o)
}

// DailySummary is the recorder's day-rollover summary (G24: the recorder
// runs in Go): generateDailySummary(key, {withNarrative: true}).
// ErrDeferred: only Node can generate it now.
func (s *Service) DailySummary(ctx context.Context, key string) error {
	_, err := s.generate(ctx, "daily", key, true)
	if errors.Is(err, errDefer) {
		return ErrDeferred
	}
	return err
}

// ErrDeferred is an answer Go handed back to Node.
var ErrDeferred = errDefer
