// B53: GET /api/usage/stats in Go (electron/server.ts getUsageStats,
// database-sqlite.ts getUsageStatsFromTable, getAuxUsageStats and
// mergeAuxUsageStats).
//
// Go reads the period or the explicit dates, aggregates usage_records (plus
// aux_usage_records) by model and date, costs each row, groups by provider,
// model and date, and builds the year of activity. The price list
// (resolveModelPricing over models.dev, the provider's catalog and the
// user's overrides) and the plugin provider registry stay in Node, behind
// one narrow op (Pricer).
//
// Go keeps no 60-second answer cache: each request reads the tables, so a
// new record shows at once (Node replayed its cached answer for a minute).
//
// Node keeps: a migration that has not completed (its json_extract scan of
// chat_messages); a query string Go's parser could read differently; rows
// whose model is not text or whose date is not YYYY-MM-DD; prices that are
// not numbers; any database or bridge error (Node's 500 carries its text).
package usage

import (
	"context"
	"database/sql"
	"log"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/store"
)

// Pricer is the Node op: whether the price list is loaded, each model's
// pricing (nil when none) and each provider id's registered plugin-provider
// name (nil when it is not one).
type Pricer func(ctx context.Context, models, providerIDs []string) (ready bool, pricing, plugins []any, err error)

// RegisterStats adds GET /api/usage/stats; a nil pricer leaves it to Node.
func RegisterStats(r *router.Registry, db func() *sql.DB, pricer Pricer) {
	r.Handle(http.MethodGet, "/api/usage/stats", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		d := db()
		if d == nil || pricer == nil {
			return httpx.ErrDefer
		}
		out, err := Stats(r.Context(), d, r.URL.RawQuery, time.Now(), pricer)
		if err != nil {
			return httpx.ErrDefer
		}
		log.Printf("[usage-b53] stats in Go")
		httpx.JSON(w, r, 200, out)
		return nil
	})
}

// query is req.query under Express 5's "simple" parser (querystring).
// Inputs where Go's parser and querystring could disagree are left to Node.
func query(raw string) (url.Values, bool) {
	if strings.Count(raw, "&") >= 999 || strings.Contains(raw, ";") {
		return nil, false
	}
	v, err := url.ParseQuery(raw)
	if err != nil {
		return nil, false
	}
	for k, vs := range v {
		if !utf8.ValidString(k) {
			return nil, false
		}
		for _, s := range vs {
			if !utf8.ValidString(s) {
				return nil, false
			}
		}
	}
	return v, true
}

// qstr is req.query[k] when it is a single string ("" otherwise: absent, or
// an array, which `typeof … === 'string'` refuses).
func qstr(v url.Values, k string) string {
	if vs := v[k]; len(vs) == 1 {
		return vs[0]
	}
	return ""
}

func isoMillis(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// row is one byModelAndDate entry.
type row struct {
	model, date                                                   string
	input, output, cached, cacheWrite, reasoning, total, messages float64
}

var dateRe = lazyre.New(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

type filters struct{ from, to, provider, model string }

func (f filters) where() (string, []any) {
	var conds []string
	var args []any
	if f.from != "" {
		conds = append(conds, "timestamp >= ?")
		args = append(args, f.from)
	}
	if f.to != "" {
		conds = append(conds, "timestamp <= ?")
		args = append(args, f.to)
	}
	if f.provider != "" {
		conds = append(conds, "provider_id = ?")
		args = append(args, f.provider)
	}
	if f.model != "" {
		conds = append(conds, "(model LIKE '%:' || ? OR model = ?)")
		args = append(args, f.model, f.model)
	}
	if len(conds) == 0 {
		return "", nil
	}
	return "WHERE " + strings.Join(conds, " AND "), args
}

func sqlNum(v any) (float64, bool) {
	switch x := v.(type) {
	case int64:
		return float64(x), true
	case float64:
		return x, true
	}
	return 0, false
}

// localDay is a record's local calendar day; the stored UTC date when its
// timestamp doesn't parse. SQLite's localtime here is Go's time.Local.
const localDay = "COALESCE(date(timestamp, 'localtime'), date)"

// resolveMatchingModels uses a SQLite recursive CTE loose index scan over
// idx_*_model_date to expand `model LIKE '%:' || ? OR model = ?` into an exact
// `model IN (?, ...)` predicate that hits the index (~100x-500x faster).
func resolveMatchingModels(ctx context.Context, db *sql.DB, table, modelID string) ([]string, bool) {
	q := `WITH RECURSIVE dm(m) AS (
		SELECT MIN(model) FROM ` + table + ` WHERE model IS NOT NULL
		UNION ALL
		SELECT (SELECT MIN(model) FROM ` + table + ` WHERE model > dm.m) FROM dm WHERE dm.m IS NOT NULL
	) SELECT m FROM dm WHERE m IS NOT NULL`
	rs, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, false
	}
	defer rs.Close()
	suffix := ":" + modelID
	var matched []string
	for rs.Next() {
		var m string
		if err := rs.Scan(&m); err != nil {
			return nil, false
		}
		if m == modelID || strings.HasSuffix(m, suffix) {
			matched = append(matched, m)
		}
	}
	if rs.Err() != nil {
		return nil, false
	}
	return matched, true
}

func (f filters) whereFor(ctx context.Context, db *sql.DB, table string) (string, []any, bool) {
	var conds []string
	var args []any
	if f.from != "" {
		conds = append(conds, "timestamp >= ?")
		args = append(args, f.from)
	}
	if f.to != "" {
		conds = append(conds, "timestamp <= ?")
		args = append(args, f.to)
	}
	if f.provider != "" {
		conds = append(conds, "provider_id = ?")
		args = append(args, f.provider)
	}
	if f.model != "" {
		if matched, ok := resolveMatchingModels(ctx, db, table, f.model); ok {
			if len(matched) == 0 {
				return "", nil, true
			}
			marks := make([]string, len(matched))
			for i, m := range matched {
				marks[i] = "?"
				args = append(args, m)
			}
			conds = append(conds, "model IN ("+strings.Join(marks, ", ")+")")
		} else {
			conds = append(conds, "(model LIKE '%:' || ? OR model = ?)")
			args = append(args, f.model, f.model)
		}
	}
	if len(conds) == 0 {
		return "", nil, false
	}
	return "WHERE " + strings.Join(conds, " AND "), args, false
}

// aggregate is getUsageStatsFromTable's (or getAuxUsageStats') two queries
// over table: rows by model and date, and the past year's activity.
func aggregate(ctx context.Context, db *sql.DB, table string, f filters, oneYearAgo string, ordered bool) ([]*row, map[string]float64, []string, error) {
	where, args, empty := f.whereFor(ctx, db, table)
	order := ""
	if ordered {
		order = " ORDER BY day ASC, model ASC"
	}
	var rows []*row
	singlePass := !empty && f.to == "" && f.provider == "" && f.model == "" && (f.from == "" || f.from <= oneYearAgo)
	if singlePass {
		qArgs := make([]any, 0, len(args)+2)
		qArgs = append(qArgs, oneYearAgo, oneYearAgo)
		qArgs = append(qArgs, args...)
		rs, err := db.QueryContext(ctx, `SELECT COALESCE(model, 'unknown') as model, `+localDay+` as day,
                SUM(COALESCE(input_tokens, 0)), SUM(COALESCE(output_tokens, 0)), SUM(COALESCE(cached_input_tokens, 0)),
                SUM(COALESCE(cache_write_input_tokens, 0)), SUM(COALESCE(reasoning_tokens, 0)), SUM(COALESCE(total_tokens, 0)), COUNT(*),
                SUM(CASE WHEN timestamp >= ? THEN COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) ELSE 0 END),
                SUM(CASE WHEN timestamp >= ? THEN 1 ELSE 0 END)
            FROM `+table+` `+where+` GROUP BY model, day`+order, qArgs...)
		if err != nil {
			return nil, nil, nil, err
		}
		defer rs.Close()
		activity := map[string]float64{}
		var dates []string
		for rs.Next() {
			var model, date any
			var n [9]any
			if err := rs.Scan(&model, &date, &n[0], &n[1], &n[2], &n[3], &n[4], &n[5], &n[6], &n[7], &n[8]); err != nil {
				return nil, nil, nil, err
			}
			m, ok1 := model.(string)
			d, ok2 := date.(string)
			if !ok1 || !ok2 || !dateRe.MatchString(d) {
				return nil, nil, nil, httpx.ErrDefer
			}
			var vals [9]float64
			for i, v := range n {
				x, ok := sqlNum(v)
				if !ok {
					return nil, nil, nil, httpx.ErrDefer
				}
				vals[i] = x
			}
			rows = append(rows, &row{model: m, date: d, input: vals[0], output: vals[1], cached: vals[2], cacheWrite: vals[3], reasoning: vals[4], total: vals[5], messages: vals[6]})
			if vals[8] > 0 {
				if _, seen := activity[d]; !seen {
					dates = append(dates, d)
				}
				activity[d] += vals[7]
			}
		}
		if err := rs.Err(); err != nil {
			return nil, nil, nil, err
		}
		if !ordered {
			sort.Strings(dates)
		}
		return rows, activity, dates, nil
	}
	if !empty {
		// Days are the user's local days, the ones "Today" starts at (the
		// period's from is local midnight). The stored date column is the UTC
		// date, so east of UTC the morning's usage fell on "yesterday" and Today
		// showed two days.
		rs, err := db.QueryContext(ctx, `SELECT COALESCE(model, 'unknown') as model, `+localDay+` as day,
                SUM(COALESCE(input_tokens, 0)), SUM(COALESCE(output_tokens, 0)), SUM(COALESCE(cached_input_tokens, 0)),
                SUM(COALESCE(cache_write_input_tokens, 0)), SUM(COALESCE(reasoning_tokens, 0)), SUM(COALESCE(total_tokens, 0)), COUNT(*)
            FROM `+table+` `+where+` GROUP BY model, day`+order, args...)
		if err != nil {
			return nil, nil, nil, err
		}
		defer rs.Close()
		for rs.Next() {
			var model, date any
			var n [7]any
			if err := rs.Scan(&model, &date, &n[0], &n[1], &n[2], &n[3], &n[4], &n[5], &n[6]); err != nil {
				return nil, nil, nil, err
			}
			m, ok1 := model.(string)
			d, ok2 := date.(string)
			if !ok1 || !ok2 || !dateRe.MatchString(d) {
				return nil, nil, nil, httpx.ErrDefer
			}
			var vals [7]float64
			for i, v := range n {
				x, ok := sqlNum(v)
				if !ok {
					return nil, nil, nil, httpx.ErrDefer
				}
				vals[i] = x
			}
			rows = append(rows, &row{model: m, date: d, input: vals[0], output: vals[1], cached: vals[2], cacheWrite: vals[3], reasoning: vals[4], total: vals[5], messages: vals[6]})
		}
		if err := rs.Err(); err != nil {
			return nil, nil, nil, err
		}
	}
	act, err := db.QueryContext(ctx, `SELECT `+localDay+` as day, SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0)) FROM `+table+` WHERE timestamp >= ? GROUP BY day`, oneYearAgo)
	if err != nil {
		return nil, nil, nil, err
	}
	defer act.Close()
	activity := map[string]float64{}
	var dates []string
	for act.Next() {
		var date, n any
		if err := act.Scan(&date, &n); err != nil {
			return nil, nil, nil, err
		}
		d, ok := date.(string)
		x, ok2 := sqlNum(n)
		if !ok || !ok2 {
			return nil, nil, nil, httpx.ErrDefer
		}
		if _, seen := activity[d]; !seen {
			dates = append(dates, d)
		}
		activity[d] = x
	}
	return rows, activity, dates, act.Err()
}

func utf16Less(a, b string) bool {
	ua, ub := utf16.Encode([]rune(a)), utf16.Encode([]rune(b))
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			return ua[i] < ub[i]
		}
	}
	return len(ua) < len(ub)
}

// mergeAux is mergeAuxUsageStats: same (model, date) rows summed, new rows
// appended, everything re-sorted by date then model. An aux error leaves
// the main stats as they are.
func mergeAux(ctx context.Context, db *sql.DB, rows []*row, activity map[string]float64, f filters, oneYearAgo string) []*row {
	if ok, err := store.TableExists(db, "aux_usage_records"); err != nil || !ok {
		log.Printf("[usage-b53] aux usage stats: no aux_usage_records table (%v)", err)
		return rows
	}
	aux, auxAct, auxDates, err := aggregate(ctx, db, "aux_usage_records", f, oneYearAgo, false)
	if err != nil {
		log.Printf("[usage-b53] aux usage stats: %v", err)
		return rows
	}
	if len(aux) == 0 && len(auxAct) == 0 {
		return rows
	}
	byKey := map[string]*row{}
	var merged []*row
	for _, r := range rows {
		c := *r
		byKey[r.model+"\x00"+r.date] = &c
		merged = append(merged, &c)
	}
	for _, r := range aux {
		k := r.model + "\x00" + r.date
		p, ok := byKey[k]
		if !ok {
			c := *r
			byKey[k] = &c
			merged = append(merged, &c)
			continue
		}
		p.input += r.input
		p.output += r.output
		p.cached += r.cached
		p.cacheWrite += r.cacheWrite
		p.reasoning += r.reasoning
		p.total += r.total
		p.messages += r.messages
	}
	sort.SliceStable(merged, func(i, j int) bool {
		a, b := merged[i], merged[j]
		if a.date != b.date {
			return utf16Less(a.date, b.date)
		}
		return utf16Less(a.model, b.model)
	})
	for _, d := range auxDates {
		activity[d] += auxAct[d]
	}
	return merged
}

// pricing is a ModelPricing; has* is false for an absent or null field.
type pricing struct {
	input, output, cacheRead, cacheWrite float64
	hasIn, hasOut, hasRead, hasWrite     bool
}

func parsePricing(v any) (*pricing, bool) {
	if v == nil {
		return nil, true
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, false
	}
	p := &pricing{}
	for _, f := range []struct {
		k   string
		val *float64
		has *bool
	}{{"input", &p.input, &p.hasIn}, {"output", &p.output, &p.hasOut}, {"cacheRead", &p.cacheRead, &p.hasRead}, {"cacheWrite", &p.cacheWrite, &p.hasWrite}} {
		switch x := o.Val(f.k).(type) {
		case nil:
		case float64:
			*f.val, *f.has = x, true
		default:
			return nil, false // JS arithmetic would coerce it
		}
	}
	return p, true
}

// status is pricingStatusOf.
func (p *pricing) status() string {
	if p == nil || !(p.hasIn || p.hasOut || p.hasRead || p.hasWrite) {
		return "unknown"
	}
	if p.input > 0 || p.output > 0 || p.cacheRead > 0 || p.cacheWrite > 0 {
		return "priced"
	}
	return "included"
}

// cost is calculateCost(…).totalCost.
func (p *pricing) cost(r *row) float64 {
	if p == nil {
		return 0
	}
	var in, out, read, write float64
	if p.input != 0 {
		in = r.input / 1_000_000 * p.input
	}
	if p.output != 0 {
		out = r.output / 1_000_000 * p.output
	}
	if p.cacheRead != 0 && r.cached != 0 {
		read = r.cached / 1_000_000 * p.cacheRead
	}
	if p.cacheWrite != 0 && r.cacheWrite != 0 {
		write = r.cacheWrite / 1_000_000 * p.cacheWrite
	}
	return in + out + read + write
}

type group struct {
	o                                                               *jsonx.Object // the leading fields
	input, output, cached, cacheWrite, reasoning, total, cost, msgs float64
	status                                                          string
}

func (g *group) add(r *row, cost float64) {
	g.input += r.input
	g.output += r.output
	g.cached += r.cached
	g.cacheWrite += r.cacheWrite
	g.reasoning += r.reasoning
	g.total += r.total
	g.cost += cost
	g.msgs += r.messages
}

func (g *group) json(withStatus bool) *jsonx.Object {
	o := g.o.Clone()
	o.Set("inputTokens", g.input)
	o.Set("outputTokens", g.output)
	o.Set("cachedTokens", g.cached)
	o.Set("cacheWriteTokens", g.cacheWrite)
	o.Set("reasoningTokens", g.reasoning)
	o.Set("totalTokens", g.total)
	o.Set("cost", g.cost)
	o.Set("messageCount", g.msgs)
	if withStatus {
		o.Set("pricingStatus", g.status)
	}
	return o
}

// groups keeps entries in a JS object's key order (array-index keys first).
type groups struct {
	keys *jsonx.Object
	m    map[string]*group
}

func newGroups() *groups { return &groups{keys: jsonx.NewObject(), m: map[string]*group{}} }

func (gs *groups) get(k string) *group { return gs.m[k] }

func (gs *groups) put(k string, g *group) {
	gs.keys.Set(k, true)
	gs.m[k] = g
}

// byCost is Object.values(…).sort((a, b) => b.cost - a.cost || b.totalTokens - a.totalTokens).
func (gs *groups) byCost() []any {
	list := make([]*group, 0, len(gs.m))
	for _, k := range gs.keys.Keys() {
		list = append(list, gs.m[k])
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if d := b.cost - a.cost; d != 0 {
			return d < 0
		}
		return b.total-a.total < 0
	})
	out := make([]any, len(list))
	for i, g := range list {
		out[i] = g.json(true)
	}
	return out
}

var statusRank = map[string]int{"unknown": 0, "included": 1, "priced": 2}

// Stats is getUsageStats' answer for rawQuery at now.
func Stats(ctx context.Context, db *sql.DB, rawQuery string, now time.Time, pricer Pricer) (*jsonx.Object, error) {
	q, ok := query(rawQuery)
	if !ok {
		return nil, httpx.ErrDefer
	}
	var mig any
	err := db.QueryRowContext(ctx, `SELECT status FROM usage_migration_status WHERE id = 1`).Scan(&mig)
	if err != nil || mig != "completed" {
		return nil, httpx.ErrDefer // getUsageStatsAggregated's json_extract scan stays in Node
	}

	now = now.Local()
	f := filters{from: qstr(q, "startDate"), to: qstr(q, "endDate"), provider: qstr(q, "providerId"), model: qstr(q, "modelId")}
	if f.from == "" {
		switch qstr(q, "period") {
		case "day":
			f.from = isoMillis(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local))
		case "week":
			f.from = isoMillis(now.Add(-7 * 24 * time.Hour))
		case "month":
			f.from = isoMillis(time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local))
		case "year":
			f.from = isoMillis(time.Date(now.Year(), 1, 1, 0, 0, 0, 0, time.Local))
		}
	}
	yearAgo := now.AddDate(-1, 0, 0)
	yearAgoStr := isoMillis(time.Date(yearAgo.Year(), yearAgo.Month(), yearAgo.Day(), 0, 0, 0, 0, time.Local))

	rows, activity, _, err := aggregate(ctx, db, "usage_records", f, yearAgoStr, true)
	if err != nil {
		return nil, httpx.ErrDefer
	}
	rows = mergeAux(ctx, db, rows, activity, f, yearAgoStr)

	// Providers (getAllProviders: name and type).
	type prov struct{ name, typ string }
	provs := map[string]prov{}
	prs, err := db.QueryContext(ctx, `SELECT id, name, type FROM providers`)
	if err != nil {
		return nil, httpx.ErrDefer
	}
	for prs.Next() {
		var id, name, typ any
		if err := prs.Scan(&id, &name, &typ); err != nil {
			prs.Close()
			return nil, httpx.ErrDefer
		}
		ids, ok := id.(string)
		var p prov
		for _, c := range []struct {
			v   any
			dst *string
		}{{name, &p.name}, {typ, &p.typ}} {
			switch x := c.v.(type) {
			case nil:
			case string:
				*c.dst = x
			default:
				ok = false
			}
		}
		if !ok {
			prs.Close()
			return nil, httpx.ErrDefer
		}
		provs[ids] = p
	}
	prs.Close()
	if prs.Err() != nil {
		return nil, httpx.ErrDefer
	}

	// One Node lookup for every model and provider id.
	type parsed struct{ provider, model string }
	parse := map[string]parsed{}
	var models, providerIDs []string
	seenModel, seenProv := map[string]bool{}, map[string]bool{}
	for _, r := range rows {
		if _, ok := parse[r.model]; !ok {
			pid, mid, ok := embeddings.ParseModelString(r.model)
			if !ok {
				pid, mid = "", r.model
			}
			parse[r.model] = parsed{pid, mid}
		}
		if r.model != "" && !seenModel[r.model] {
			seenModel[r.model] = true
			models = append(models, r.model)
		}
		if pid := parse[r.model].provider; pid != "" && !seenProv[pid] {
			seenProv[pid] = true
			providerIDs = append(providerIDs, pid)
		}
	}
	ready, priceList, pluginList, err := pricer(ctx, models, providerIDs)
	if err != nil {
		return nil, httpx.ErrDefer
	}
	prices := map[string]*pricing{}
	for i, m := range models {
		p, ok := parsePricing(priceList[i])
		if !ok {
			return nil, httpx.ErrDefer
		}
		if ready {
			prices[m] = p
		}
	}
	plugins := map[string]string{}
	for i, id := range providerIDs {
		switch x := pluginList[i].(type) {
		case nil:
		case string:
			plugins[id] = x
		default:
			return nil, httpx.ErrDefer
		}
	}

	var sumIn, sumOut, sumCached, sumWrite, sumReason, sumTotal, sumCost, sumMsgs, included, unknown float64
	byProvider, byModel, byDate := newGroups(), newGroups(), newGroups()
	for _, r := range rows {
		pm := parse[r.model]
		p := prices[r.model]
		cost := p.cost(r)
		status := "unknown"
		if ready {
			status = p.status()
		}
		sumIn += r.input
		sumOut += r.output
		sumCached += r.cached
		sumWrite += r.cacheWrite
		sumReason += r.reasoning
		sumTotal += r.total
		sumCost += cost
		sumMsgs += r.messages

		dbp, hasDB := provs[pm.provider]
		providerName, providerType := dbp.name, dbp.typ
		if providerName == "" {
			providerName = pm.provider
		}
		if providerName == "" {
			providerName = "unknown"
		}
		if !hasDB || providerType == "" {
			providerType = "unknown"
		}
		if name, ok := plugins[pm.provider]; ok {
			providerName, providerType = name, "plugin"
		}

		if pm.provider != "" {
			g := byProvider.get(pm.provider)
			if g == nil {
				o := jsonx.NewObject()
				o.Set("providerId", pm.provider)
				o.Set("providerName", providerName)
				o.Set("providerType", providerType)
				g = &group{o: o, status: status}
				byProvider.put(pm.provider, g)
			} else if statusRank[status] > statusRank[g.status] {
				g.status = status // a number wins over a label, "included" over unknown
			}
			g.add(r, cost)
		}

		key := r.model
		if key == "" {
			key = "unknown"
		}
		g := byModel.get(key)
		if g == nil {
			mid := pm.model
			if mid == "" {
				mid = "unknown"
			}
			o := jsonx.NewObject()
			o.Set("modelId", mid)
			o.Set("providerId", pm.provider)
			o.Set("providerName", providerName)
			g = &group{o: o, status: status}
			byModel.put(key, g)
			switch status {
			case "included":
				included++
			case "unknown":
				unknown++
			}
		}
		g.add(r, cost)

		g = byDate.get(r.date)
		if g == nil {
			o := jsonx.NewObject()
			o.Set("date", r.date)
			g = &group{o: o}
			byDate.put(r.date, g)
		}
		g.add(r, cost)
	}

	maxCount := 1.0
	for _, v := range activity {
		maxCount = math.Max(maxCount, v)
	}
	var activityData []any
	for d := yearAgo; !d.After(now); d = d.AddDate(0, 0, 1) {
		key := d.Format("2006-01-02")
		count := activity[key]
		level := 0.0
		if count != 0 {
			level = math.Min(4, math.Ceil(count/maxCount*4))
		}
		e := jsonx.NewObject()
		e.Set("date", key)
		e.Set("count", count)
		e.Set("level", level)
		activityData = append(activityData, e)
	}

	dates := byDate.keys.Keys()
	sort.Strings(dates) // YYYY-MM-DD: localeCompare is byte order
	dateList := make([]any, len(dates))
	for i, k := range dates {
		dateList[i] = byDate.m[k].json(false)
	}

	summary := jsonx.NewObject()
	summary.Set("totalInputTokens", sumIn)
	summary.Set("totalOutputTokens", sumOut)
	summary.Set("totalCachedTokens", sumCached)
	summary.Set("totalCacheWriteTokens", sumWrite)
	summary.Set("totalReasoningTokens", sumReason)
	summary.Set("totalTokens", sumTotal)
	summary.Set("totalCost", sumCost)
	summary.Set("messageCount", sumMsgs)
	summary.Set("includedModelCount", included)
	summary.Set("unknownPricingModelCount", unknown)

	out := jsonx.NewObject()
	out.Set("summary", summary)
	out.Set("byProvider", byProvider.byCost())
	out.Set("byModel", byModel.byCost())
	out.Set("byDate", dateList)
	if activityData == nil {
		activityData = []any{}
	}
	out.Set("activityData", activityData)
	out.Set("pricingReady", ready)
	return out, nil
}
