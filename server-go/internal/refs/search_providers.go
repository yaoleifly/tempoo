package refs

// B84: the reference providers' search (electron/references/providers.ts,
// scratch.ts), kind by kind. A provider returns errDefer where Node would do
// work Go does not (FTS, file trees, transcripts, plan snapshots) or where
// a value would not print the same.

import (
	_ "embed"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/botlane"
	"github.com/yetone/alma/server-go/internal/fileagents"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

type undef struct{}

// omitted is a subtitle that is undefined (the key is left out).
var omitted any = undef{}

func mk(kind, uri string, id, title, subtitle any, score float64, meta *jsonx.Object) candidate {
	o := obj("uri", uri, "kind", kind, "id", id, "title", title)
	if _, skip := subtitle.(undef); !skip {
		o.Set("subtitle", subtitle)
	}
	o.Set("score", score)
	if meta != nil {
		o.Set("meta", meta)
	}
	return o
}

// truthy is JS truthiness of a database value (rowsJSON gives int64).
func truthy(v any) bool {
	if n, ok := v.(int64); ok {
		return n != 0
	}
	return jsonx.Truthy(v)
}

// boolCol is a drizzle boolean-mode column (Number(v) === 1); ok=false for
// a value Go would read differently.
func boolCol(v any) (bool, bool) {
	switch x := v.(type) {
	case nil:
		return false, true
	case int64:
		if x == 0 || x == 1 {
			return x == 1, true
		}
	}
	return false, false
}

func strOf(o *jsonx.Object, k string) (string, error) {
	s, ok := o.Val(k).(string)
	if !ok {
		return "", errDefer
	}
	return s, nil
}

// or is `a || b` over strings.
func or(a any, b any) any {
	if truthy(a) {
		return a
	}
	return b
}

// tmpl is `${v}` for the values a template here meets.
func tmpl(v any) (string, error) {
	switch x := v.(type) {
	case string:
		return x, nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case nil:
		return "null", nil
	}
	return "", errDefer
}

func (c *searchCtx) fz(fields ...any) (float64, error) {
	f, ok := fuzzyScore(c.query, fields...)
	if !ok {
		return 0, errDefer
	}
	return f, nil
}

// score is `query ? fuzzyScore(query, ...fields) : 1`.
func (c *searchCtx) score(fields ...any) (float64, error) {
	if c.query == "" {
		return 1, nil
	}
	return c.fz(fields...)
}

// scoreOr1 is `query ? fuzzyScore(...) || 1 : 1`.
func (c *searchCtx) scoreOr1(fields ...any) (float64, error) {
	f, err := c.score(fields...)
	if err == nil && f == 0 {
		f = 1
	}
	return f, err
}

func cl(text any, max int) (string, error) {
	s, ok := clip(text, max)
	if !ok {
		return "", errDefer
	}
	return s, nil
}

// pick is `if (!query) return cand.slice(0, limit); return rankCandidates(cand, limit)`.
func (c *searchCtx) pick(cand []candidate) []candidate {
	if c.query == "" {
		return head(cand, c.limit)
	}
	return rankCandidates(cand, c.limit)
}

func (c *searchCtx) rows(tables []string, q string, args ...any) ([]*jsonx.Object, error) {
	if c.s.db(tables...) == nil {
		return nil, errDefer
	}
	rs, err := c.db.QueryContext(c.ctx, q, args...)
	if err != nil {
		return nil, errDefer
	}
	list, err := rowsJSON(rs)
	if err != nil {
		return nil, errDefer
	}
	out := make([]*jsonx.Object, len(list))
	for i, r := range list {
		out[i] = r.(*jsonx.Object)
	}
	return out, nil
}

func set(p *string) bool { return p != nil && *p != "" }

// ---- context workspace ---------------------------------------------------

func (c *searchCtx) workspaceByID(id string) (*jsonx.Object, error) {
	rows, err := c.rows([]string{"workspaces"}, `SELECT * FROM workspaces WHERE id = ?`, id)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// contextWorkspace is providers.ts contextWorkspace (nil: undefined).
func (c *searchCtx) contextWorkspace() (*jsonx.Object, error) {
	if set(c.workspaceID) {
		ws, err := c.workspaceByID(*c.workspaceID)
		if err != nil || ws != nil {
			return ws, err
		}
	}
	if !set(c.threadID) {
		return nil, nil
	}
	rows, err := c.rows([]string{"chat_threads"}, `SELECT workspace_id, artifact_workspace_id FROM chat_threads WHERE id = ?`, *c.threadID)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	wsID := or(rows[0].Val("artifact_workspace_id"), rows[0].Val("workspace_id"))
	if !truthy(wsID) {
		return nil, nil
	}
	id, ok := wsID.(string)
	if !ok {
		return nil, errDefer
	}
	return c.workspaceByID(id)
}

func (c *searchCtx) listedWorkspaces() ([]*jsonx.Object, error) {
	return c.rows([]string{"workspaces"}, `SELECT * FROM workspaces WHERE (is_worktree = 0 OR is_worktree IS NULL) AND show_in_list = 1 AND archived_at IS NULL ORDER BY created_at DESC`)
}

// ---- date ------------------------------------------------------------------

var weekDayRe = lazyre.New(`^([上本这下])周([一二三四五六日天])$`)

var (
	todayWords     = []string{"今天", "today"}
	tomorrowWords  = []string{"明天", "tomorrow"}
	yesterdayWords = []string{"昨天", "yesterday"}
	weekWords      = []string{"本周", "这周", "this week", "上周", "last week", "下周", "next week"}
	monthWords     = []string{"本月", "这个月", "this month", "下个月", "next month"}
	yearWords      = []string{"今年", "this year", "明年", "next year"}
)

func in(v string, list ...string) bool {
	for _, x := range list {
		if v == x {
			return true
		}
	}
	return false
}

// naturalRange is naturalDateRange(label, now, tz): (nil, nil) is its null.
func naturalRange(label string, now time.Time, tz string) (*dateRange, error) {
	value := strings.TrimPrefix(jsonx.TrimJS(label), "@")
	value, ok := jsLower(value)
	if !ok {
		return nil, errDefer
	}
	value = strings.NewReplacer("星期", "周", "礼拜", "周").Replace(value)
	loc := zone(tz)
	if loc == nil {
		return nil, errDefer
	}
	l := now.In(loc)
	start := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
	days := 1
	weekday := int(start.Weekday())
	if weekday == 0 {
		weekday = 7
	}
	day := 24 * time.Hour
	switch {
	case in(value, todayWords...):
	case in(value, tomorrowWords...):
		start = start.Add(day)
	case in(value, yesterdayWords...):
		start = start.Add(-day)
	case in(value, weekWords...):
		start = start.Add(-time.Duration(weekday-1) * day)
		if in(value, "上周", "last week") {
			start = start.Add(-7 * day)
		}
		if in(value, "下周", "next week") {
			start = start.Add(7 * day)
		}
		days = 7
	case in(value, monthWords...):
		m := start.Month()
		if in(value, "下个月", "next month") {
			m++
		}
		first := time.Date(start.Year(), m, 1, 0, 0, 0, 0, time.UTC)
		next := time.Date(start.Year(), m+1, 1, 0, 0, 0, 0, time.UTC)
		start, days = first, int(next.Sub(first)/day)
	case in(value, yearWords...):
		y := start.Year()
		if in(value, "明年", "next year") {
			y++
		}
		first := time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC)
		next := time.Date(y+1, 1, 1, 0, 0, 0, 0, time.UTC)
		start, days = first, int(next.Sub(first)/day)
	default:
		if m := weekDayRe.FindStringSubmatch(value); m != nil {
			off := 0
			if m[1] == "上" {
				off = -1
			} else if m[1] == "下" {
				off = 1
			}
			w := m[2]
			if w == "天" {
				w = "日"
			}
			idx := strings.Index("一二三四五六日", w) / len("一")
			start = start.Add(time.Duration(1-weekday+off*7+idx) * day)
		} else if d, ok := validDate(value); ok {
			start = d
		} else {
			return nil, nil
		}
	}
	end := start.Add(time.Duration(days) * day)
	if !inYears(start) || !inYears(end) {
		return nil, errDefer
	}
	rng, valid, deferred := parseRangeID(start.Format("2006-01-02") + ".." + end.Format("2006-01-02") + "~" + tz)
	if deferred {
		return nil, errDefer
	}
	if !valid {
		return nil, nil
	}
	return rng, nil
}

func (c *searchCtx) date() ([]candidate, error) {
	out := []candidate{}
	if c.fav {
		return out, nil
	}
	queries, labels := defaultDateQueries, make([]string, len(defaultDateQueries))
	for i := range labels {
		labels[i] = defaultDateName(c.lang, i)
	}
	if c.query != "" {
		queries, labels = []string{c.query}, []string{c.query}
	}
	var tz string
	if c.timeZone != nil {
		tz = *c.timeZone
	} else {
		tz, _ = c.rt.Val("timeZone").(string)
	}
	if tz == "" {
		return nil, errDefer
	}
	score := 1.0
	if c.query != "" {
		score = 100
	}
	for i, label := range labels {
		rng, err := naturalRange(queries[i], c.s.now(), tz)
		if err != nil {
			return nil, err
		}
		if rng == nil {
			continue
		}
		id := rng.startDate + ".." + rng.endDate + "~" + rng.timeZone
		title := label + " · " + rng.startDate
		if rng.endDate > rng.startDate {
			title += " → " + rng.endDate + exclusiveNote(c.lang)
		}
		meta := obj("startDate", rng.startDate, "endDate", rng.endDate, "timeZone", rng.timeZone,
			"startAt", isoTime(time.UnixMilli(rng.startAt)), "endAt", isoTime(time.UnixMilli(rng.endAt)))
		out = append(out, mk("date", FormatURI("date", id), id, title, rng.timeZone, score, meta))
	}
	return out, nil
}

// ---- thread-scoped kinds ---------------------------------------------------

func (c *searchCtx) thread() ([]candidate, error) {
	rows, err := c.rows([]string{"chat_threads"}, `SELECT id, title, model, is_incognito, is_favorited, updated_at FROM chat_threads WHERE prompt_app_id IS NULL AND `+botlane.NotLane("")+` ORDER BY is_favorited DESC, is_favorite_pinned DESC, favorite_pinned_order DESC, updated_at DESC`)
	if err != nil {
		return nil, err
	}
	var cand []candidate
	for _, t := range rows {
		inc, ok1 := boolCol(t.Val("is_incognito"))
		favd, ok2 := boolCol(t.Val("is_favorited"))
		id, err := strOf(t, "id")
		if !ok1 || !ok2 || err != nil {
			return nil, errDefer
		}
		if inc || (c.threadID != nil && id == *c.threadID) || (c.fav && !favd) {
			continue
		}
		if c.query == "" && len(cand) >= c.limit {
			break
		}
		score := 1.0
		if c.query != "" {
			if score, err = c.fz(t.Val("title")); err != nil {
				return nil, err
			}
		}
		sub := omitted
		if truthy(t.Val("model")) {
			sub = t.Val("model")
		}
		cand = append(cand, mk("thread", FormatURI("thread", id), id, t.Val("title"), sub, score, obj("updatedAt", t.Val("updated_at"))))
	}
	if c.query == "" {
		return cand, nil
	}
	hits := rankCandidates(cand, c.limit)
	if len(hits) >= c.limit || len16(c.query) < 3 {
		return hits, nil
	}
	return c.threadFTS(hits)
}

// threadFTS is the thread provider's top-up "FTS over message bodies for
// the remainder": databaseService.searchThreads(query, {limit: limit*2,
// maxMessagesPerThread: 1, contextSize: 80}) after its clamps, each new
// thread scored 10 with its first message's excerpt.
func (c *searchCtx) threadFTS(hits []candidate) ([]candidate, error) {
	if os.Getenv(ThreadFTSEnv) == "1" {
		return nil, errDefer
	}
	seen := map[any]bool{}
	for _, h := range hits {
		seen[h.Val("id")] = true
	}
	fts, err := threadshttp.SearchThreads(c.db, c.query, threadshttp.SearchOpts{
		Limit: max(1, min(50, c.limit*2)), ContextSize: 10, MaxPerThread: 21,
	})
	if err != nil {
		return nil, errDefer // Node's catch would keep the title hits; Go cannot tell why
	}
	for _, x := range fts {
		r := x.(*jsonx.Object)
		id, ok := r.Val("id").(string)
		if !ok {
			return nil, errDefer
		}
		if seen[id] || (c.threadID != nil && id == *c.threadID) {
			continue
		}
		sub := omitted
		if ms, _ := r.Val("messages").([]any); len(ms) > 0 {
			m, _ := jsonx.AsObject(ms[0])
			var msg any
			if m != nil {
				msg = m.Val("message")
			}
			ex, ok := messageExcerpt(msg, 80)
			if !ok {
				return nil, errDefer
			}
			sub = ex
		}
		hits = append(hits, mk("thread", FormatURI("thread", id), id, r.Val("title"), sub, 10, nil))
		if len(hits) >= c.limit {
			break
		}
	}
	return hits, nil
}

// ThreadFTSEnv set to 1 sends a reference search whose thread hits need the
// message FTS top-up to Node again.
const ThreadFTSEnv = "ALMA_NODE_REFS_THREAD_FTS"

// messageExcerpt is providers.ts messageExcerpt(message, max) for a UI
// message whose excerpt is a text block: the last non-blank text part
// (transcript.ts messageBlocks' reply), trimmed, its inline references
// stripped, clipped. ok is false where the excerpt would quote a tool or
// file block, or a part Go would read otherwise.
func messageExcerpt(message any, max int) (string, bool) {
	m, isObj := jsonx.AsObject(message)
	if !isObj {
		return "", true // no parts: no blocks
	}
	parts, isArr := m.Val("parts").([]any)
	if !isArr {
		return "", true
	}
	reply, other := "", false
	for _, raw := range parts {
		part, isObj := jsonx.AsObject(raw)
		if !isObj {
			if raw == nil {
				continue
			}
			return "", false
		}
		typ, isStr := part.Val("type").(string)
		if !isStr {
			if part.Val("type") != nil {
				return "", false
			}
		}
		switch {
		case typ == "text":
			t, isStr := part.Val("text").(string)
			if !isStr && part.Val("text") != nil {
				return "", false
			}
			if t = jsonx.TrimJS(t); t != "" {
				reply = t
			}
		case typ == "reasoning":
		case strings.HasPrefix(typ, "tool-") || typ == "dynamic-tool" || typ == "file":
			other = true
		}
	}
	if reply == "" {
		return "", !other
	}
	return clip(StripInline(reply), max)
}

// ---- snippet ---------------------------------------------------------------

// snippetRows is listReferenceSnippets.
func snippetRows(c *searchCtx, threadID, q string, limit int) ([]*jsonx.Object, error) {
	where, args := snippetWhere(threadID, q)
	return c.rows([]string{"reference_snippets"}, `SELECT * FROM reference_snippets `+where+` ORDER BY created_at DESC LIMIT ?`, append(args, limit)...)
}

func snippetWhere(threadID, q string) (string, []any) {
	var clauses []string
	var args []any
	if threadID != "" {
		clauses = append(clauses, "thread_id = ?")
		args = append(args, threadID)
	}
	if q != "" {
		clauses = append(clauses, "(text LIKE ? OR title LIKE ?)")
		like := "%" + strings.NewReplacer("%", "", "_", "").Replace(q) + "%"
		args = append(args, like, like)
	}
	if len(clauses) == 0 {
		return "", args
	}
	return "WHERE " + strings.Join(clauses, " AND "), args
}

func (c *searchCtx) snippet() ([]candidate, error) {
	var local []*jsonx.Object
	if set(c.threadID) {
		var err error
		if local, err = snippetRows(c, *c.threadID, c.query, c.limit); err != nil {
			return nil, err
		}
	}
	rows := local
	if len(local) < c.limit {
		global, err := snippetRows(c, "", c.query, c.limit)
		if err != nil {
			return nil, err
		}
		seen := map[any]bool{}
		for _, l := range local {
			seen[l.Val("id")] = true
		}
		for _, g := range global {
			if !seen[g.Val("id")] {
				rows = append(rows, g)
			}
		}
	}
	var out []candidate
	for _, s := range head(rows, c.limit) {
		id, err := strOf(s, "id")
		if err != nil {
			return nil, err
		}
		title := s.Val("title")
		if !truthy(title) {
			if title, err = cl(s.Val("text"), 60); err != nil {
				return nil, err
			}
		}
		sub, err := cl(s.Val("text"), 90)
		if err != nil {
			return nil, err
		}
		score, err := c.scoreOr1(s.Val("title"), s.Val("text"))
		if err != nil {
			return nil, err
		}
		out = append(out, mk("snippet", FormatURI("snippet", id), id, title, sub, score,
			obj("threadId", s.Val("thread_id"), "createdAt", s.Val("created_at"))))
	}
	return out, nil
}

// ---- file, project, host ---------------------------------------------------

func (c *searchCtx) project() ([]candidate, error) {
	all, err := c.listedWorkspaces()
	if err != nil {
		return nil, err
	}
	var cand []candidate
	for _, ws := range all {
		id, err1 := strOf(ws, "id")
		p, err2 := strOf(ws, "path")
		name, _ := ws.Val("name").(string)
		if err1 != nil || err2 != nil || name == "" {
			return nil, errDefer // path.basename stays Node's
		}
		sub := p
		if rh := ws.Val("remote_host_id"); truthy(rh) {
			label, err := c.hostLabel(rh)
			if err != nil {
				return nil, err
			}
			sub += " @ " + label
		}
		score, err := c.score(name, p)
		if err != nil {
			return nil, err
		}
		cand = append(cand, mk("project", FormatURI("project", id), id, name, sub, score,
			obj("path", p, "remoteHostId", ws.Val("remote_host_id"))))
	}
	return c.pick(cand), nil
}

func (c *searchCtx) hostLabel(remoteHostID any) (string, error) {
	id, ok := remoteHostID.(string)
	if !ok {
		return "", errDefer
	}
	rows, err := c.rows([]string{"remote_hosts"}, `SELECT name, ssh_target FROM remote_hosts WHERE id = ?`, id)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return id, nil
	}
	return tmpl(or(rows[0].Val("name"), rows[0].Val("ssh_target")))
}

// localHostTitle is LOCAL_HOST_TITLE.
func localHostTitle() string {
	switch runtime.GOOS {
	case "darwin":
		return "This Mac (local)"
	case "windows":
		return "This PC (local)"
	}
	return "This computer (local)"
}

func (c *searchCtx) host() ([]candidate, error) {
	hosts, err := c.rows([]string{"remote_hosts"}, `SELECT * FROM remote_hosts ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	title := localHostTitle()
	score, err := c.score("local", title, "localhost")
	if err != nil {
		return nil, err
	}
	cand := []candidate{mk("host", FormatURI("host", "local"), "local", title, "Runs on the machine Alma is installed on", score, nil)}
	for _, h := range hosts {
		id, err1 := strOf(h, "id")
		target, err2 := strOf(h, "ssh_target")
		if err1 != nil || err2 != nil {
			return nil, errDefer
		}
		sub := "ssh " + target
		if port := h.Val("port"); truthy(port) {
			ps, err := tmpl(port)
			if err != nil {
				return nil, err
			}
			sub += " -p " + ps
		}
		score, err := c.score(h.Val("name"), target)
		if err != nil {
			return nil, err
		}
		cand = append(cand, mk("host", FormatURI("host", id), id, or(h.Val("name"), target), sub, score,
			obj("sshTarget", target, "port", h.Val("port"))))
	}
	return c.pick(cand), nil
}

// ---- skill, agent, mcp (Node's process state) ------------------------------

func rtList(rt *jsonx.Object, k string) ([]*jsonx.Object, error) {
	list, _ := rt.Val(k).([]any)
	out := make([]*jsonx.Object, 0, len(list))
	for _, v := range list {
		o, _ := jsonx.AsObject(v)
		if o == nil {
			return nil, errDefer
		}
		out = append(out, o)
	}
	return out, nil
}

func (c *searchCtx) skill() ([]candidate, error) {
	skills, err := rtList(c.rt, "skills")
	if err != nil {
		return nil, err
	}
	var cand []candidate
	for _, s := range skills {
		name, err := strOf(s, "name")
		if err != nil {
			return nil, err
		}
		sub, err := cl(s.Val("description"), 90)
		if err != nil {
			return nil, err
		}
		score, err := c.score(name, s.Val("description"))
		if err != nil {
			return nil, err
		}
		cand = append(cand, mk("skill", FormatURI("skill", name), name, name, sub, score, obj("source", s.Val("source"))))
	}
	return c.pick(cand), nil
}

func (c *searchCtx) localWorkspacePath() (string, error) {
	ws, err := c.contextWorkspace()
	if err != nil || ws == nil {
		return "", err
	}
	if truthy(ws.Val("remote_host_id")) {
		return "", nil
	}
	p, _ := ws.Val("path").(string)
	if p == "" || !filepath.IsAbs(p) {
		return "", nil
	}
	return p, nil
}

func (c *searchCtx) agent() ([]candidate, error) {
	var profiles []*jsonx.Object
	subagentsOn := true
	if c.s.AgentsSettings != nil {
		n, err := c.s.AgentsSettings(c.ctx)
		if err != nil || n == nil {
			return nil, errDefer
		}
		if v, ok := n.Val("subagents").(bool); ok {
			subagentsOn = v
		}
		list, ok := n.Val("profiles").([]any)
		if !ok {
			return nil, errDefer
		}
		profiles = make([]*jsonx.Object, 0, len(list))
		for _, v := range list {
			o, ok := jsonx.AsObject(v)
			if !ok {
				return nil, errDefer
			}
			profiles = append(profiles, o)
		}
	} else if c.s.Agents != nil {
		var err error
		profiles, err = c.s.Agents(c.ctx)
		if err != nil {
			return nil, errDefer
		}
	} else {
		return nil, errDefer
	}

	eff, hadPrefix := fileagents.StripMentionPrefix(c.query)
	aliasHit := fileagents.IsAliasQuery(c.query)
	scoreFor := func(enabled bool, fields ...any) (float64, error) {
		mult := 1.0
		if !enabled {
			mult = 0.5
		}
		if c.query == "" {
			return mult, nil
		}
		if hadPrefix && eff == "" {
			return 80 * mult, nil
		}
		s, ok := fuzzyScore(eff, fields...)
		if !ok {
			return 0, errDefer
		}
		if aliasHit && s < 60 {
			s = 60
		}
		return s * mult, nil
	}

	seen := map[string]bool{}
	var cand []candidate
	for _, p := range profiles {
		id, err := strOf(p, "id")
		if err != nil {
			return nil, err
		}
		seen[strings.ToLower(id)] = true
		enabled, isBool := p.Val("enabled").(bool)
		if !isBool {
			return nil, errDefer
		}
		effEnabled := enabled && subagentsOn
		sub, err := cl(p.Val("summary"), 90)
		if err != nil {
			return nil, err
		}
		fields := []any{p.Val("name"), id, p.Val("summary"), p.Val("executionMode")}
		focus, _ := p.Val("focus").([]any)
		fields = append(fields, focus...)
		score, err := scoreFor(effEnabled, fields...)
		if err != nil {
			return nil, err
		}
		meta := obj("enabled", effEnabled, "executionMode", p.Val("executionMode"))
		if col, has := p.Get("color"); has {
			meta.Set("color", col)
		}
		cand = append(cand, mk("agent", FormatURI("agent", id), id, p.Val("name"), sub, score, meta))
	}

	wsPath, err := c.localWorkspacePath()
	if err != nil {
		return nil, err
	}
	for _, f := range fileagents.Discover(fileagents.Roots{WorkspacePath: wsPath}) {
		key := strings.ToLower(f.Name)
		if seen[key] {
			continue
		}
		seen[key] = true
		sub, err := cl(f.Description, 90)
		if err != nil {
			return nil, err
		}
		score, err := scoreFor(subagentsOn, f.Name, f.Description, f.Source)
		if err != nil {
			return nil, err
		}
		meta := obj("enabled", subagentsOn, "source", f.Source, "filePath", f.FilePath)
		cand = append(cand, mk("agent", FormatURI("agent", f.Name), f.Name, f.Name, sub, score, meta))
	}

	for _, b := range fileagents.BuiltinDefs {
		key := strings.ToLower(b.ID)
		if seen[key] {
			continue
		}
		seen[key] = true
		sub, err := cl(b.Description, 90)
		if err != nil {
			return nil, err
		}
		score, err := scoreFor(subagentsOn, b.ID, b.Label, b.Description)
		if err != nil {
			return nil, err
		}
		meta := obj("enabled", subagentsOn, "executionMode", b.ID, "builtInType", true)
		cand = append(cand, mk("agent", FormatURI("agent", b.ID), b.ID, b.ID, sub, score, meta))
	}

	return c.pick(cand), nil
}

func (c *searchCtx) mcp() ([]candidate, error) {
	servers, err := rtList(c.rt, "mcp")
	if err != nil {
		return nil, err
	}
	var cand []candidate
	for _, s := range servers {
		id, err1 := strOf(s, "id")
		status, err2 := strOf(s, "status")
		enabled, isBool := s.Val("enabled").(bool)
		if err1 != nil || err2 != nil || !isBool {
			return nil, errDefer
		}
		sub := status
		if d := s.Val("description"); truthy(d) {
			cd, err := cl(d, 70)
			if err != nil {
				return nil, err
			}
			sub += " · " + cd
		}
		score, err := c.score(s.Val("name"), s.Val("description"))
		if err != nil {
			return nil, err
		}
		if !enabled {
			score *= 0.5
		}
		cand = append(cand, mk("mcp", FormatURI("mcp", id), id, s.Val("name"), sub, score, obj("status", status, "enabled", enabled)))
	}
	if c.query != "" {
		for _, s := range servers {
			id, _ := strOf(s, "id")
			name, err := tmpl(s.Val("name"))
			if err != nil {
				return nil, err
			}
			tools, err := rtList(s, "tools")
			if err != nil {
				return nil, err
			}
			for _, t := range tools {
				tn, err := strOf(t, "name")
				if err != nil {
					return nil, err
				}
				score, err := c.fz(tn, t.Val("description"))
				if err != nil {
					return nil, err
				}
				cand = append(cand, mk("mcp", FormatURI("mcp", id, tn), id+"/"+tn, tn, "tool on "+name, score, nil))
			}
		}
	}
	return c.pick(cand), nil
}

// ---- mission, plan, prompt ---------------------------------------------------

func (c *searchCtx) mission() ([]candidate, error) {
	rows, err := c.rows([]string{"agent_missions"}, `SELECT * FROM agent_missions ORDER BY updated_at DESC LIMIT 400`)
	if err != nil {
		return nil, err
	}
	if q, _ := jsLower(c.query); c.query != "" {
		if strings.ContainsAny(c.query, "İΣ") {
			return nil, errDefer
		}
		var kept []*jsonx.Object
		for _, m := range rows {
			title, err1 := strOf(m, "title")
			objective, err2 := strOf(m, "objective")
			lt, ok1 := jsLower(title)
			lo, ok2 := jsLower(objective)
			if err1 != nil || err2 != nil || !ok1 || !ok2 {
				return nil, errDefer
			}
			if strings.Contains(lt, q) || strings.Contains(lo, q) || m.Val("id") == c.query {
				kept = append(kept, m)
			}
		}
		rows = kept
	}
	if set(c.threadID) {
		pref := *c.threadID
		var first, rest []*jsonx.Object
		for _, m := range rows {
			if m.Val("thread_id") == pref {
				first = append(first, m)
			} else {
				rest = append(rest, m)
			}
		}
		rows = append(first, rest...)
	}
	rows = head(head(rows, c.limit*2), c.limit)
	var out []candidate
	for _, m := range rows {
		id, err := strOf(m, "id")
		if err != nil {
			return nil, err
		}
		status, err := tmpl(m.Val("status"))
		if err != nil {
			return nil, err
		}
		co, err := cl(m.Val("objective"), 80)
		if err != nil {
			return nil, err
		}
		score, err := c.scoreOr1(m.Val("title"), m.Val("objective"))
		if err != nil {
			return nil, err
		}
		out = append(out, mk("mission", FormatURI("mission", id), id, m.Val("title"), status+" · "+co, score,
			obj("status", m.Val("status"), "threadId", m.Val("thread_id"))))
	}
	return out, nil
}

// plan: a workspace with a plan reads its snapshot (Node's); none has one → [].
func (c *searchCtx) plan() ([]candidate, error) {
	if c.s.HasPlan == nil {
		return nil, errDefer
	}
	ws, err := c.contextWorkspace()
	if err != nil {
		return nil, err
	}
	list := []*jsonx.Object{ws}
	if ws == nil {
		all, err := c.listedWorkspaces()
		if err != nil {
			return nil, err
		}
		list = head(all, 12)
	}
	for _, w := range list {
		if truthy(w.Val("remote_host_id")) {
			continue
		}
		p, err := strOf(w, "path")
		if err != nil {
			return nil, err
		}
		found, ok := c.s.HasPlan(p)
		if !ok || found {
			return nil, errDefer
		}
	}
	return []candidate{}, nil
}

func (c *searchCtx) prompt() ([]candidate, error) {
	rows, err := c.rows([]string{"prompts"}, `SELECT * FROM prompts ORDER BY sort_order ASC, created_at DESC`)
	if err != nil {
		return nil, err
	}
	var cand []candidate
	for _, p := range rows {
		id, err := strOf(p, "id")
		if err != nil {
			return nil, err
		}
		sub, err := cl(p.Val("content"), 90)
		if err != nil {
			return nil, err
		}
		score, err := c.score(p.Val("name"), p.Val("content"))
		if err != nil {
			return nil, err
		}
		cand = append(cand, mk("prompt", FormatURI("prompt", id), id, p.Val("name"), sub, score, nil))
	}
	return c.pick(cand), nil
}

// ---- model, provider -------------------------------------------------------

func (c *searchCtx) providerRows() ([]*jsonx.Object, error) {
	return c.rows([]string{"providers"}, `SELECT id, name, type, models, enabled FROM providers ORDER BY created_at DESC`)
}

func (c *searchCtx) model() ([]candidate, error) {
	rows, err := c.providerRows()
	if err != nil {
		return nil, err
	}
	var cand []candidate
	for _, p := range rows {
		enabled, ok := boolCol(p.Val("enabled"))
		if !ok {
			return nil, errDefer
		}
		if !enabled {
			continue
		}
		pid, err1 := strOf(p, "id")
		name, err2 := tmpl(p.Val("name"))
		raw, err3 := strOf(p, "models")
		if err1 != nil || err2 != nil || err3 != nil {
			return nil, errDefer
		}
		models, err := jsonx.Parse([]byte(raw))
		if err != nil {
			return nil, errDefer
		}
		var list []any
		switch x := models.(type) {
		case []any:
			list = x
		case nil:
		default:
			if truthy(x) {
				return nil, errDefer
			}
		}
		for _, m := range list {
			var mid any = m
			if o, isObj := jsonx.AsObject(m); isObj && o != nil {
				mid = o.Val("id")
			} else if _, isStr := m.(string); !isStr {
				mid = nil
			}
			if !truthy(mid) {
				continue
			}
			ms, isStr := mid.(string)
			if !isStr {
				return nil, errDefer
			}
			score, err := c.score(ms, p.Val("name"), name+" "+ms)
			if err != nil {
				return nil, err
			}
			cand = append(cand, mk("model", FormatURI("model", append([]string{pid}, strings.Split(ms, "/")...)...), pid+":"+ms, ms, p.Val("name"), score,
				obj("providerId", pid, "providerType", p.Val("type"))))
		}
	}
	return c.pick(cand), nil
}

func (c *searchCtx) provider() ([]candidate, error) {
	rows, err := c.providerRows()
	if err != nil {
		return nil, err
	}
	var cand []candidate
	for _, p := range rows {
		enabled, ok := boolCol(p.Val("enabled"))
		id, err1 := strOf(p, "id")
		typ, err2 := tmpl(p.Val("type"))
		if !ok || err1 != nil || err2 != nil {
			return nil, errDefer
		}
		sub := typ
		if !enabled {
			sub += " (disabled)"
		}
		score, err := c.score(p.Val("name"), p.Val("type"))
		if err != nil {
			return nil, err
		}
		if !enabled {
			score *= 0.6
		}
		cand = append(cand, mk("provider", FormatURI("provider", id), id, p.Val("name"), sub, score, nil))
	}
	return c.pick(cand), nil
}

// ---- memory, task ------------------------------------------------------------

func (c *searchCtx) memory() ([]candidate, error) {
	if up, _ := c.rt.Val("memory").(bool); !up {
		return []candidate{}, nil
	}
	rows, err := c.rows([]string{"memories"}, `SELECT id, content, created_at FROM memories ORDER BY updated_at DESC LIMIT 400`)
	if err != nil {
		return nil, err
	}
	var cand []candidate
	for _, m := range rows {
		id, err1 := strOf(m, "id")
		content, err2 := strOf(m, "content")
		if err1 != nil || err2 != nil {
			return nil, errDefer
		}
		first, _, _ := strings.Cut(content, "\n")
		title, err := cl(first, 60)
		if err != nil {
			return nil, err
		}
		sub, err := cl(content, 90)
		if err != nil {
			return nil, err
		}
		score, err := c.score(content)
		if err != nil {
			return nil, err
		}
		cand = append(cand, mk("memory", FormatURI("memory", id), id, title, sub, score, obj("createdAt", m.Val("created_at"))))
	}
	return c.pick(cand), nil
}

func (c *searchCtx) task() ([]candidate, error) {
	runs, err := c.rows([]string{"agent_runs"}, `SELECT * FROM agent_runs ORDER BY updated_at DESC LIMIT 300`)
	if err != nil {
		return nil, err
	}
	if c.query != "" {
		q, ok := jsLower(c.query)
		if !ok {
			return nil, errDefer
		}
		var kept []*jsonx.Object
		for _, r := range runs {
			an, err1 := strOf(r, "agent_name")
			is, err2 := strOf(r, "input_summary")
			la, ok1 := jsLower(an)
			li, ok2 := jsLower(is)
			if err1 != nil || err2 != nil || !ok1 || !ok2 {
				return nil, errDefer
			}
			if strings.Contains(la, q) || strings.Contains(li, q) || r.Val("task_id") == c.query || r.Val("id") == c.query {
				kept = append(kept, r)
			}
		}
		runs = kept
	}
	runs = head(runs, c.limit)
	seen := map[string]bool{}
	var persisted []candidate
	for _, r := range runs {
		tid, err := strOf(r, "task_id")
		if err != nil {
			return nil, err
		}
		status, err := tmpl(r.Val("status"))
		if err != nil {
			return nil, err
		}
		ci, err := cl(r.Val("input_summary"), 70)
		if err != nil {
			return nil, err
		}
		score, err := c.scoreOr1(r.Val("agent_name"), r.Val("input_summary"))
		if err != nil {
			return nil, err
		}
		seen[tid] = true
		persisted = append(persisted, mk("task", FormatURI("task", tid), tid, or(r.Val("agent_name"), "subagent"), status+" · "+ci, score, nil))
	}
	if len(persisted) >= c.limit {
		return persisted, nil
	}
	if c.s.Tasks == nil {
		return nil, errDefer
	}
	text, err := c.s.Tasks(c.ctx)
	if err != nil {
		return nil, errDefer
	}
	parsed, err := jsonx.Parse([]byte(text))
	list, isList := parsed.([]any)
	if err != nil || !isList {
		return nil, errDefer
	}
	var live []candidate
	for _, v := range list {
		t, _ := jsonx.AsObject(v)
		if t == nil {
			return nil, errDefer
		}
		id, err := strOf(t, "id")
		if err != nil {
			return nil, err
		}
		if seen[id] {
			continue
		}
		title := or(or(t.Val("agentProfileName"), t.Val("subagentType")), "subagent")
		if _, isStr := title.(string); !isStr {
			return nil, errDefer
		}
		status, err := tmpl(t.Val("status"))
		if err != nil {
			return nil, err
		}
		cd, err := cl(t.Val("description"), 70)
		if err != nil {
			return nil, err
		}
		score, err := c.scoreOr1(t.Val("agentProfileName"), t.Val("subagentType"), t.Val("description"))
		if err != nil {
			return nil, err
		}
		live = append(live, mk("task", FormatURI("task", id), id, title, status+" · "+cd, score, nil))
	}
	if c.query != "" {
		live = rankCandidates(live, c.limit)
	}
	return head(append(persisted, live...), c.limit), nil
}

// ---- cron, module, mail ------------------------------------------------------

func (c *searchCtx) cron() ([]candidate, error) {
	jobs, ok := c.s.readJobs()
	if !ok {
		return nil, errDefer
	}
	var cand []candidate
	for _, j := range jobs {
		id, err1 := strOf(j, "id")
		schedule, err2 := tmpl(j.Val("schedule"))
		if err1 != nil || err2 != nil {
			return nil, errDefer
		}
		sub := schedule
		if !jsonx.Truthy(j.Val("enabled")) {
			sub += " · disabled"
		}
		score := 1.0
		if c.query != "" {
			var prompt any
			if p, _ := jsonx.AsObject(j.Val("payload")); p != nil {
				prompt = p.Val("prompt")
			} else if j.Val("payload") != nil {
				return nil, errDefer
			}
			var err error
			if score, err = c.fz(j.Val("name"), j.Val("schedule"), prompt); err != nil {
				return nil, err
			}
		}
		cand = append(cand, mk("cron", FormatURI("cron", id), id, j.Val("name"), sub, score, nil))
	}
	return c.pick(cand), nil
}

type moduleEntry struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Keywords    string `json:"keywords"`
	Description string `json:"description"`
	Subtitle    string `json:"subtitle"` // actions[0]
}

//go:embed modules.json
var modulesJSON []byte

// moduleCatalog is MODULE_CATALOG (go-b84-bridge.test.ts keeps it in step).
var moduleCatalog = func() []moduleEntry {
	var m []moduleEntry
	if err := json.Unmarshal(modulesJSON, &m); err != nil {
		panic(err)
	}
	return m
}()

func (c *searchCtx) module() ([]candidate, error) {
	var cand []candidate
	for _, m := range moduleCatalog {
		score, err := c.score(m.Title, m.Keywords, m.Description)
		if err != nil {
			return nil, err
		}
		cand = append(cand, mk("module", FormatURI("module", m.ID), m.ID, m.Title, m.Subtitle, score, nil))
	}
	return c.pick(cand), nil
}

func (c *searchCtx) mail() ([]candidate, error) {
	items, err := c.rows([]string{"inbox_items", "email_accounts"}, `SELECT id, account_id, subject, from_addr, snippet, status FROM inbox_items ORDER BY created_at DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	accts, err := c.rows([]string{"email_accounts"}, `SELECT id, name FROM email_accounts ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	names := map[any]any{}
	for _, a := range accts {
		names[a.Val("id")] = a.Val("name")
	}
	var cand []candidate
	for _, it := range items {
		id, err1 := strOf(it, "id")
		from, err2 := tmpl(or(it.Val("from_addr"), "?"))
		acct, err3 := tmpl(or(names[it.Val("account_id")], it.Val("account_id")))
		status, err4 := tmpl(it.Val("status"))
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			return nil, errDefer
		}
		sub := from + " · " + acct
		if status != "pending" {
			sub += " · " + status
		}
		score, err := c.score(it.Val("subject"), it.Val("from_addr"), it.Val("snippet"))
		if err != nil {
			return nil, err
		}
		cand = append(cand, mk("mail", FormatURI("mail", id), id, or(it.Val("subject"), "(no subject)"), sub, score, nil))
	}
	return c.pick(cand), nil
}

// ---- rearview, crystal, bundle, scratch ----------------------------------

func (c *searchCtx) rearview() ([]candidate, error) {
	if c.s.Rearview == nil {
		return nil, errDefer
	}
	entries, err := c.s.Rearview(c.ctx, 200)
	if err != nil {
		return nil, errDefer
	}
	var cand []candidate
	for _, e := range entries {
		id, err1 := strOf(e, "i")
		cs, err2 := strOf(e, "c")
		m, err3 := strOf(e, "m")
		t, err4 := strOf(e, "t")
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			return nil, errDefer
		}
		score, err := c.score(cs, m, t)
		if err != nil {
			return nil, err
		}
		cand = append(cand, mk("rearview", FormatURI("rearview", id), id, cs+" "+m, t, score, nil))
	}
	return c.pick(cand), nil
}

func (c *searchCtx) crystal() ([]candidate, error) {
	rows, err := c.rows([]string{"crystals"}, `SELECT id, name, type, stage, origin, dormant FROM crystals ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	var cand []candidate
	for _, r := range rows {
		stage := r.Val("stage")
		if stage != "formal" && stage != "candidate" {
			continue
		}
		id, err := strOf(r, "id")
		if err != nil {
			return nil, err
		}
		words := crystalLabels[c.lang]
		label := words.nucleus
		if stage == "formal" {
			label = words.formal
		} else if r.Val("origin") == "seed" {
			label = words.seed
		}
		sub := label
		if typ := r.Val("type"); truthy(typ) {
			ts, err := tmpl(typ)
			if err != nil {
				return nil, err
			}
			if t, ok := words.types[ts]; ok {
				ts = t
			}
			sub += " · " + ts
		}
		if truthy(r.Val("dormant")) {
			sub += " · " + words.dormant
		}
		score := 0.8
		if stage == "formal" {
			score = 1
		}
		if c.query != "" {
			typ := r.Val("type")
			if typ == nil {
				typ = ""
			}
			if score, err = c.fz(r.Val("name"), typ, stage); err != nil {
				return nil, err
			}
		}
		cand = append(cand, mk("crystal", FormatURI("crystal", id), id, r.Val("name"), sub, score, nil))
	}
	return c.pick(cand), nil
}

func (c *searchCtx) bundle() ([]candidate, error) {
	const cols = `SELECT id, name, anchor_ids, created_at FROM crystal_bundles`
	var rows []*jsonx.Object
	var err error
	if set(c.threadID) {
		if rows, err = c.rows([]string{"crystal_bundles"}, cols+` WHERE thread_id = ? ORDER BY created_at DESC`, *c.threadID); err != nil {
			return nil, err
		}
	}
	if len(rows) == 0 {
		if rows, err = c.rows([]string{"crystal_bundles"}, cols+` ORDER BY created_at DESC LIMIT 200`); err != nil {
			return nil, err
		}
	}
	var cand []candidate
	for _, b := range rows {
		id, err1 := strOf(b, "id")
		raw, err2 := strOf(b, "anchor_ids")
		created, err3 := strOf(b, "created_at")
		if err1 != nil || err2 != nil || err3 != nil {
			return nil, errDefer
		}
		parsed, err := jsonx.Parse([]byte(raw))
		anchors, isList := parsed.([]any)
		day, cut := slice16(created, 10)
		if err != nil || !isList || cut {
			return nil, errDefer
		}
		n := strconv.Itoa(len(anchors))
		name := b.Val("name")
		if name == nil {
			name = ""
		}
		score, err := c.score(name, id)
		if err != nil {
			return nil, err
		}
		cand = append(cand, mk("bundle", FormatURI("bundle", id), id, or(b.Val("name"), n+" turns"), n+" turns · "+day, score, nil))
	}
	return c.pick(cand), nil
}

var scratchWord = map[string]string{"text": "passage", "file": "file", "image": "image", "web": "web page", "media": "media file"}

func (c *searchCtx) scratch() ([]candidate, error) {
	db := c.s.scratchDB()
	if db == nil {
		return nil, errDefer
	}
	rows, err := listScratchRows(c.ctx, db)
	if err != nil {
		return nil, errDefer
	}
	now := c.s.now().UnixMilli()
	var cand []candidate
	for _, row := range rows {
		r, ok := toScratch(row)
		if !ok {
			return nil, errDefer
		}
		kind, _ := r.Val("kind").(string)
		word, known := scratchWord[kind]
		if !known {
			return nil, errDefer
		}
		sub := word + " · kept"
		if exp := r.Val("expiresAt"); truthy(exp) {
			es, isStr := exp.(string)
			if !isStr {
				return nil, errDefer
			}
			t, err := time.Parse("2006-01-02T15:04:05.000Z", es)
			if err != nil {
				return nil, errDefer
			}
			left := (t.UnixMilli() - now + 59_999) / 60_000 // Math.ceil of a whole-ms difference
			if t.UnixMilli()-now <= 0 {
				left = 0
			}
			sub = word + " · " + strconv.FormatInt(left, 10) + " min left"
		}
		p := r.Val("payload")
		score, err := c.score(r.Val("label"), payloadField(p, "text"), payloadField(p, "url"))
		if err != nil {
			return nil, err
		}
		uri, _ := r.Val("uri").(string)
		cand = append(cand, mk("scratch", uri, r.Val("id"), r.Val("label"), sub, score,
			obj("scratchKind", kind, "expiresAt", r.Val("expiresAt"))))
	}
	return c.pick(cand), nil
}
