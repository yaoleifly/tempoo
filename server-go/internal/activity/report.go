package activity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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

// B87b: GET /api/activity-recorder/report/:dateKey — the daily work
// journal (electron/services/activityReport.ts generateActivityReport).
// Every read and the skeleton are checked before the narrative call; the
// cache write is the only write and comes last.

var dateKeyRe = lazyre.New(`^\d{4}-\d{2}-\d{2}$`)

func ymd(t time.Time) string {
	return fmt.Sprintf("%d-%02d-%02d", t.Year(), int(t.Month()), t.Day())
}

func (s *Service) report(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, err := parseQuery(r)
	if err != nil {
		return err
	}
	st, err := s.state(r, false)
	if err != nil {
		return err
	}
	if !st.Store {
		httpx.Error(w, r, http.StatusServiceUnavailable, "not initialized")
		return nil
	}
	now := s.now()
	dateKey := router.Param(r, "dateKey")
	switch dateKey {
	case "today":
		dateKey = ymd(now)
	case "yesterday":
		y, m, d := now.Date()
		dateKey = ymd(time.Date(y, m, d-1, now.Hour(), now.Minute(), now.Second(), now.Nanosecond(), now.Location()))
	}
	if !dateKeyRe.MatchString(dateKey) {
		httpx.Error(w, r, http.StatusBadRequest, `dateKey must be YYYY-MM-DD, "today", or "yesterday"`)
		return nil
	}
	flag := func(k string) bool { v, _ := q.get(k); return v == "1" || v == "true" }
	db, err := s.db()
	if err != nil {
		return err
	}
	res, err := s.generateReport(r.Context(), db, dateKey, flag("force"), flag("skeletonOnly"))
	if err != nil {
		return err
	}
	if v, _ := q.get("format"); v == "json" {
		httpx.JSON(w, r, http.StatusOK, res)
		return nil
	}
	md, _ := res.Val("markdown").(string)
	httpx.Send(w, r, http.StatusOK, "text/markdown; charset=utf-8", []byte(md))
	return nil
}

// ---- sessions -----------------------------------------------------------

type entityRef struct {
	label          string
	ref, repo, url *string
}

type entityPerson struct {
	handle string
	name   *string
}

// entities is ExtractedEntities; nil slices are absent keys.
type entities struct {
	prs, issues, commits                                  []entityRef
	people                                                []entityPerson
	identifiers, repos, versions, events, decisions, urls []string
}

type visit struct{ url, title string }

// rsession is an analyzed session as the report reads it, enriched.
type rsession struct {
	session
	title      string
	project    *string // nil for a falsy project
	topics     []string
	highlights []string
	ents       entities
	visits     []visit
}

func durationOf(s session) float64 {
	if s.durationMs != nil {
		return *s.durationMs
	}
	if s.endedAt != nil && *s.endedAt != 0 {
		return *s.endedAt - s.startedAt
	}
	return 0
}

func strList(v any) ([]string, bool) {
	arr, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		s, ok := x.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func optStr(v any) (*string, bool) {
	switch x := v.(type) {
	case nil:
		return nil, true
	case string:
		return &x, true
	}
	return nil, false
}

func toRefs(v any) ([]entityRef, bool) {
	arr, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]entityRef, 0, len(arr))
	for _, x := range arr {
		o, ok := jsonx.AsObject(x)
		if !ok {
			return nil, false
		}
		var r entityRef
		if r.label, ok = o.Val("label").(string); !ok {
			return nil, false
		}
		if r.ref, ok = optStr(o.Val("ref")); !ok {
			return nil, false
		}
		if r.repo, ok = optStr(o.Val("repo")); !ok {
			return nil, false
		}
		if r.url, ok = optStr(o.Val("url")); !ok {
			return nil, false
		}
		out = append(out, r)
	}
	return out, true
}

func toPeople(v any) ([]entityPerson, bool) {
	arr, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]entityPerson, 0, len(arr))
	for _, x := range arr {
		o, ok := jsonx.AsObject(x)
		if !ok {
			return nil, false
		}
		var p entityPerson
		if p.handle, ok = o.Val("handle").(string); !ok {
			return nil, false
		}
		if p.name, ok = optStr(o.Val("name")); !ok {
			return nil, false
		}
		out = append(out, p)
	}
	return out, true
}

// toEntities checks the stored entities are the shapes the report's JS
// operates on (an absent or null key is `?? []`).
func toEntities(v any) (entities, bool) {
	var e entities
	o, ok := jsonx.AsObject(v)
	if !ok {
		return e, false
	}
	refs := func(k string, dst *[]entityRef) bool {
		x := o.Val(k)
		if x == nil {
			return true
		}
		*dst, ok = toRefs(x)
		return ok
	}
	strs := func(k string, dst *[]string) bool {
		x := o.Val(k)
		if x == nil {
			return true
		}
		*dst, ok = strList(x)
		return ok
	}
	if !refs("prs", &e.prs) || !refs("issues", &e.issues) || !refs("commits", &e.commits) {
		return e, false
	}
	if x := o.Val("people"); x != nil {
		if e.people, ok = toPeople(x); !ok {
			return e, false
		}
	}
	for _, f := range []struct {
		k   string
		dst *[]string
	}{{"identifiers", &e.identifiers}, {"repos", &e.repos}, {"versions", &e.versions}, {"events", &e.events}, {"decisions", &e.decisions}, {"urls", &e.urls}} {
		if !strs(f.k, f.dst) {
			return e, false
		}
	}
	return e, true
}

// enrich is toRSession plus enrichSession's reads (the OCR snippets and
// window titles it gathers are never rendered, but their reads can throw).
func enrich(db *sql.DB, s session) (rsession, error) {
	rs := rsession{session: s}
	o := s.obj
	var ok bool
	if rs.title, ok = o.Val("analysisTitle").(string); !ok {
		return rs, errDefer
	}
	switch p := o.Val("project").(type) {
	case string:
		if p != "" {
			rs.project = &p
		}
	default:
		if jsonx.Truthy(p) {
			return rs, errDefer
		}
	}
	if rs.topics, ok = strList(o.Val("topics")); !ok {
		return rs, errDefer
	}
	if h := o.Val("highlights"); h != nil {
		if rs.highlights, ok = strList(h); !ok {
			return rs, errDefer
		}
	}
	if rs.ents, ok = toEntities(o.Val("entities")); !ok {
		return rs, errDefer
	}
	frames, err := listOCR(db, s.id, 12)
	if err != nil {
		return rs, err
	}
	for _, f := range frames {
		if _, ok := f.text.(string); !ok {
			return rs, errDefer // .replace of a non-string
		}
	}
	evs, err := listEventObjs(db, s.id, 1000, "browser_visit", "window_title")
	if err != nil {
		return rs, err
	}
	seen := map[string]bool{}
	for _, e := range evs {
		if e.kind != "browser_visit" {
			continue
		}
		url, _ := e.prop("url").(string)
		if url == "" || seen[url] {
			continue
		}
		seen[url] = true
		title, _ := e.prop("title").(string)
		rs.visits = append(rs.visits, visit{url, title})
		if len(rs.visits) >= 40 {
			break
		}
	}
	return rs, nil
}

// event is a rowToEvent the analyzer and report read.
type event struct {
	timestamp float64
	kind      string
	appName   *string
	data      any // never nil: e.data.x on null throws, which defers
}

// prop is e.data[k] (undefined → nil for anything but an object).
func (e event) prop(k string) any {
	if o, ok := jsonx.AsObject(e.data); ok {
		return o.Val(k)
	}
	return nil
}

// listEventObjs is ActivityStore.listEvents(id, limit), or with kinds
// listEventsByKind(id, kinds, limit): browser visits and window titles are
// read by kind, as out of a LIMIT over all kinds a busy session had none (#475).
func listEventObjs(db *sql.DB, sid any, limit int, kinds ...string) ([]event, error) {
	q, args := `SELECT * FROM activity_events WHERE session_id = ?`, []any{sid}
	if len(kinds) > 0 {
		q += ` AND kind IN (?` + strings.Repeat(`, ?`, len(kinds)-1) + `)`
		for _, k := range kinds {
			args = append(args, k)
		}
	}
	rows, err := queryRows(db, q+` ORDER BY timestamp ASC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	out := make([]event, 0, len(rows))
	for _, rw := range rows {
		o, err := toEvent(rw)
		if err != nil {
			return nil, err
		}
		var e event
		var ok bool
		if e.timestamp, ok = o.Val("timestamp").(float64); !ok {
			return nil, errDefer
		}
		if e.kind, ok = o.Val("kind").(string); !ok {
			return nil, errDefer
		}
		switch a := o.Val("appName").(type) {
		case nil:
		case string:
			e.appName = &a
		default:
			return nil, errDefer
		}
		if e.data = o.Val("data"); e.data == nil {
			return nil, errDefer
		}
		out = append(out, e)
	}
	return out, nil
}

// ---- URL host -------------------------------------------------------------

var hostChars = lazyre.New(`^[A-Za-z0-9._~-]*$`)
var schemeRe = lazyre.New(`^[A-Za-z][A-Za-z0-9+.-]*:`)

// urlHost is new URL(raw).host for the URLs this port reproduces: valid is
// false where the constructor throws, ok is false for a URL whose WHATWG
// parse it does not reproduce (credentials, IP literals, IDNA, percent
// escapes, odd whitespace, file/ws/ftp authorities).
func urlHost(raw string) (host string, valid, ok bool) {
	for i := 0; i < len(raw); i++ {
		if raw[i] <= 0x20 || raw[i] >= 0x7f {
			return "", false, false
		}
	}
	m := schemeRe.FindString(raw)
	if m == "" {
		return "", false, true // no base: Invalid URL
	}
	scheme := strings.ToLower(m[:len(m)-1])
	rest := raw[len(m):]
	switch scheme {
	case "http", "https":
		rest = strings.TrimLeft(rest, `/\`)
		end := strings.IndexAny(rest, `/\?#`)
		if end < 0 {
			end = len(rest)
		}
		return authorityHost(rest[:end], true, map[string]string{"http": "80", "https": "443"}[scheme])
	case "file":
		if strings.HasPrefix(rest, "///") {
			return "", true, true
		}
		return "", false, false
	case "ws", "wss", "ftp":
		return "", false, false
	}
	if !strings.HasPrefix(rest, "//") {
		return "", true, true // an opaque path: no host
	}
	rest = rest[2:]
	end := strings.IndexAny(rest, `/?#`)
	if end < 0 {
		end = len(rest)
	}
	return authorityHost(rest[:end], false, "")
}

func authorityHost(auth string, special bool, defPort string) (string, bool, bool) {
	if strings.ContainsAny(auth, "@[]%") {
		return "", false, false
	}
	h, port, hasPort := auth, "", false
	if i := strings.IndexByte(auth, ':'); i >= 0 {
		h, port, hasPort = auth[:i], auth[i+1:], true
	}
	if !hostChars.MatchString(h) {
		return "", false, false
	}
	if h == "" {
		if special || hasPort {
			return "", false, true // a missing host throws
		}
		return "", true, true
	}
	if special {
		h = strings.ToLower(h)
		labels := strings.Split(strings.TrimSuffix(h, "."), ".")
		last := labels[len(labels)-1]
		if last != "" && (strings.Trim(last, "0123456789") == "" || strings.HasPrefix(last, "0x")) {
			return "", false, false // ends in a number: the IPv4 parser
		}
	}
	if !hasPort || port == "" {
		return h, true, true
	}
	if strings.Trim(port, "0123456789") != "" {
		return "", false, true
	}
	n, err := strconv.ParseUint(strings.TrimLeft(port, "0"), 10, 32)
	if strings.TrimLeft(port, "0") == "" {
		n, err = 0, nil
	}
	if err != nil || n > 65535 {
		return "", false, true
	}
	p := strconv.FormatUint(n, 10)
	if p == defPort {
		return h, true, true
	}
	return h + ":" + p, true, true
}

var genericHost = lazyre.New(`(?i)^(google\.com|bing\.com|duckduckgo\.com)$`)

// addHosts is signatureOf's visited-host keys.
func addHosts(sig map[string]bool, visits []visit) error {
	for _, v := range visits {
		host, valid, ok := urlHost(v.url)
		if !ok {
			return errDefer
		}
		if !valid {
			continue
		}
		host = strings.TrimPrefix(host, "www.")
		if !genericHost.MatchString(host) {
			sig["host:"+host] = true
		}
	}
	return nil
}

// ---- clustering ---------------------------------------------------------

type cluster struct {
	key      string
	project  *string
	sessions []*rsession
	ents     entities
	topics   []string
	totalMs  float64
}

func lower(s string) (string, error) {
	l, ok := jsLowerOK(s)
	if !ok {
		return "", errDefer
	}
	return l, nil
}

// sigBase is the entity, topic and project keys signatureOf and
// signatureOfCluster share.
func sigBase(sig map[string]bool, project *string, topics []string, e *entities) error {
	add := func(prefix, s string) error {
		l, err := lower(s)
		if err != nil {
			return err
		}
		sig[prefix+l] = true
		return nil
	}
	if project != nil {
		if err := add("proj:", *project); err != nil {
			return err
		}
	}
	for _, t := range topics {
		if err := add("topic:", t); err != nil {
			return err
		}
	}
	for _, r := range e.repos {
		if err := add("repo:", r); err != nil {
			return err
		}
	}
	for _, id := range e.identifiers {
		if err := add("id:", id); err != nil {
			return err
		}
	}
	for _, pr := range e.prs {
		if pr.repo != nil && *pr.repo != "" {
			if err := add("repo:", *pr.repo); err != nil {
				return err
			}
		}
	}
	for _, p := range e.people {
		if err := add("person:", p.handle); err != nil {
			return err
		}
	}
	return nil
}

func jaccardSets(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for x := range a {
		if b[x] {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func refKey(r entityRef) string {
	repo := ""
	if r.repo != nil {
		repo = *r.repo
	}
	ref := r.label
	if r.ref != nil {
		ref = *r.ref
	}
	return repo + "#" + ref
}

// mergeEntities is mergeEntities(target, add).
func mergeEntities(t *entities, add *entities) error {
	mergeRefs := func(tgt *[]entityRef, src []entityRef) {
		if *tgt == nil {
			*tgt = []entityRef{}
		}
		seen := map[string]bool{}
		for _, r := range *tgt {
			seen[refKey(r)] = true
		}
		for _, r := range src {
			k := refKey(r)
			if seen[k] {
				continue
			}
			seen[k] = true
			*tgt = append(*tgt, r)
		}
	}
	mergeRefs(&t.prs, add.prs)
	mergeRefs(&t.issues, add.issues)
	mergeRefs(&t.commits, add.commits)
	if t.people == nil {
		t.people = []entityPerson{}
	}
	seen := map[string]bool{}
	for _, p := range t.people {
		k, err := lower(p.handle)
		if err != nil {
			return err
		}
		seen[k] = true
	}
	for _, p := range add.people {
		k, err := lower(p.handle)
		if err != nil {
			return err
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		t.people = append(t.people, p)
	}
	mergeSet := func(tgt *[]string, src []string) error {
		if *tgt == nil {
			*tgt = []string{}
		}
		seen := map[string]bool{}
		for _, s := range *tgt {
			k, err := lower(s)
			if err != nil {
				return err
			}
			seen[k] = true
		}
		for _, s := range src {
			k, err := lower(s)
			if err != nil {
				return err
			}
			if seen[k] {
				continue
			}
			seen[k] = true
			*tgt = append(*tgt, s)
		}
		return nil
	}
	for _, p := range []struct {
		t *[]string
		a []string
	}{
		{&t.identifiers, add.identifiers}, {&t.repos, add.repos}, {&t.versions, add.versions},
		{&t.events, add.events}, {&t.decisions, add.decisions}, {&t.urls, add.urls},
	} {
		if err := mergeSet(p.t, p.a); err != nil {
			return err
		}
	}
	return nil
}

func addTopics(dst *[]string, src []string) {
	for _, t := range src {
		has := false
		for _, x := range *dst {
			if x == t {
				has = true
				break
			}
		}
		if !has {
			*dst = append(*dst, t)
		}
	}
}

func newCluster(key string, first *rsession) (*cluster, error) {
	c := &cluster{key: key, project: first.project, sessions: []*rsession{first}, topics: append([]string{}, first.topics...), totalMs: durationOf(first.session)}
	return c, mergeEntities(&c.ents, &first.ents)
}

func (c *cluster) absorb(s *rsession) error {
	c.sessions = append(c.sessions, s)
	if err := mergeEntities(&c.ents, &s.ents); err != nil {
		return err
	}
	addTopics(&c.topics, s.topics)
	c.totalMs += durationOf(s.session)
	return nil
}

func (c *cluster) signature() (map[string]bool, error) {
	sig := map[string]bool{}
	if err := sigBase(sig, c.project, c.topics, &c.ents); err != nil {
		return nil, err
	}
	for _, s := range c.sessions {
		if err := addHosts(sig, s.visits); err != nil {
			return nil, err
		}
	}
	return sig, nil
}

func idKey(id any) string {
	if f, ok := id.(float64); ok {
		return num(f)
	}
	if n, ok := id.(int64); ok {
		return strconv.FormatInt(n, 10)
	}
	s, _ := id.(string)
	return s
}

// clusterSessions is clusterSessions(enriched).
func clusterSessions(enriched []*rsession) ([]*cluster, error) {
	sorted := append([]*rsession{}, enriched...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].startedAt < sorted[j].startedAt })
	var clusters []*cluster
	for _, s := range sorted {
		sig := map[string]bool{}
		if err := sigBase(sig, s.project, s.topics, &s.ents); err != nil {
			return nil, err
		}
		if err := addHosts(sig, s.visits); err != nil {
			return nil, err
		}
		if s.project != nil {
			l, err := lower(*s.project)
			if err != nil {
				return nil, err
			}
			k := "proj:" + l
			var existing *cluster
			for _, c := range clusters {
				if c.key == k {
					existing = c
					break
				}
			}
			if existing != nil {
				if err := existing.absorb(s); err != nil {
					return nil, err
				}
				continue
			}
			c, err := newCluster(k, s)
			if err != nil {
				return nil, err
			}
			clusters = append(clusters, c)
			continue
		}
		var best *cluster
		bestScore := 0.0
		for _, c := range clusters {
			csig, err := c.signature()
			if err != nil {
				return nil, err
			}
			if score := jaccardSets(sig, csig); score > bestScore {
				bestScore, best = score, c
			}
		}
		if best != nil && bestScore >= 0.18 {
			if err := best.absorb(s); err != nil {
				return nil, err
			}
			continue
		}
		c, err := newCluster("sess:"+idKey(s.id), s)
		if err != nil {
			return nil, err
		}
		clusters = append(clusters, c)
	}
	return consolidateSingletons(clusters)
}

func consolidateSingletons(clusters []*cluster) ([]*cluster, error) {
	var big, tiny []*cluster
	for _, c := range clusters {
		citable := len(c.ents.prs)+len(c.ents.issues)+len(c.ents.decisions) > 0
		if len(c.sessions) == 1 && c.totalMs < 3*60_000 && !citable {
			tiny = append(tiny, c)
		} else {
			big = append(big, c)
		}
	}
	if len(tiny) <= 1 {
		return append(big, tiny...), nil
	}
	misc := &cluster{key: "misc"}
	for _, t := range tiny {
		misc.sessions = append(misc.sessions, t.sessions...)
		if err := mergeEntities(&misc.ents, &t.ents); err != nil {
			return nil, err
		}
		addTopics(&misc.topics, t.topics)
		misc.totalMs += t.totalMs
	}
	return append(big, misc), nil
}

// ---- skeleton -----------------------------------------------------------

func clusterHeading(c *cluster) (string, error) {
	if c.key == "misc" {
		return "其他零碎", nil
	}
	if c.project != nil {
		return *c.project, nil
	}
	if len(c.topics) > 0 && c.topics[0] != "" {
		return c.topics[0], nil
	}
	t, ok := jsSlice(c.sessions[0].title, 60)
	if !ok {
		return "", errDefer
	}
	if t == "" {
		return "未命名主题", nil
	}
	return t, nil
}

func refSpan(r entityRef) string {
	if r.url != nil && *r.url != "" {
		return "[" + r.label + "](" + *r.url + ")"
	}
	return r.label
}

func renderEntityBlock(e *entities) string {
	var lines []string
	refs := func(name string, rs []entityRef) {
		if len(rs) == 0 {
			return
		}
		parts := make([]string, len(rs))
		for i, r := range rs {
			parts[i] = refSpan(r)
		}
		lines = append(lines, "- **"+name+"**: "+strings.Join(parts, "、"))
	}
	refs("PRs", e.prs)
	refs("Issues", e.issues)
	refs("Commits", e.commits)
	if len(e.people) > 0 {
		parts := make([]string, len(e.people))
		for i, p := range e.people {
			if p.name != nil && *p.name != "" && *p.name != p.handle {
				parts[i] = *p.name + " (" + p.handle + ")"
			} else {
				parts[i] = p.handle
			}
		}
		lines = append(lines, "- **人**: "+strings.Join(parts, "、"))
	}
	code := func(xs []string) string {
		parts := make([]string, len(xs))
		for i, x := range xs {
			parts[i] = "`" + x + "`"
		}
		return strings.Join(parts, "、")
	}
	if len(e.versions) > 0 {
		lines = append(lines, "- **版本**: "+code(e.versions))
	}
	if len(e.identifiers) > 0 {
		ids := e.identifiers
		if len(ids) > 12 {
			ids = ids[:12]
		}
		lines = append(lines, "- **关键标识**: "+code(ids))
	}
	if len(e.decisions) > 0 {
		lines = append(lines, "- **决定/产出**:\n  - "+strings.Join(e.decisions, "\n  - "))
	}
	return strings.Join(lines, "\n")
}

// localClock is formatClock: HH:MM local.
func localClock(ms float64) (string, error) {
	t := math.Trunc(ms)
	if math.IsNaN(t) || math.Abs(t) > 8.64e15 {
		return "", errDefer // NaN:NaN
	}
	tm := time.UnixMilli(int64(t)).In(time.Local)
	return fmt.Sprintf("%02d:%02d", tm.Hour(), tm.Minute()), nil
}

type topApp struct {
	app     string
	minutes float64
}

type reportStats struct {
	sessionCount, analyzedCount, totalActiveMinutes, clusterCount float64
	topApps                                                       []topApp
}

func (st reportStats) object() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("sessionCount", st.sessionCount)
	o.Set("analyzedCount", st.analyzedCount)
	o.Set("totalActiveMinutes", st.totalActiveMinutes)
	o.Set("clusterCount", st.clusterCount)
	apps := make([]any, len(st.topApps))
	for i, a := range st.topApps {
		ao := jsonx.NewObject()
		ao.Set("app", a.app)
		ao.Set("minutes", a.minutes)
		apps[i] = ao
	}
	o.Set("topApps", apps)
	return o
}

var weekdayZh = []string{"日", "一", "二", "三", "四", "五", "六"}

// reportDateKey is new Date(y, m - 1, d) local, for the YYYY-MM-DD keys the
// route lets through; ok is false for a year under 100 (JS maps it to 19xx).
func reportDateKey(k string) (time.Time, bool) {
	y, _ := strconv.Atoi(k[0:4])
	m, _ := strconv.Atoi(k[5:7])
	d, _ := strconv.Atoi(k[8:10])
	if y < 100 {
		return time.Time{}, false
	}
	return time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.Local), true
}

func renderSkeleton(clusters []*cluster, dateKey string, st reportStats) (string, error) {
	date, ok := reportDateKey(dateKey)
	if !ok {
		return "", errDefer
	}
	lines := []string{"# " + dateKey + " 周" + weekdayZh[date.Weekday()] + " 打工日记", ""}
	head := "活跃 " + num(st.totalActiveMinutes) + " 分钟，共 " + num(st.sessionCount) + " 个 session（已分析 " + num(st.analyzedCount) + "），分到 " + num(st.clusterCount) + " 个主题。"
	if len(st.topApps) > 0 {
		parts := make([]string, len(st.topApps))
		for i, a := range st.topApps {
			parts[i] = a.app + " (" + num(a.minutes) + "m)"
		}
		head += " 主用：" + strings.Join(parts, "、") + "。"
	}
	lines = append(lines, head, "")
	sorted := append([]*cluster{}, clusters...)
	cite := func(c *cluster) int { return len(c.ents.prs) + len(c.ents.issues) }
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if cite(a) != cite(b) {
			return cite(a) > cite(b)
		}
		return b.totalMs < a.totalMs
	})
	for _, c := range sorted {
		heading, err := clusterHeading(c)
		if err != nil {
			return "", err
		}
		lines = append(lines, "## "+heading, "_"+num(jsRound(c.totalMs/60_000))+" 分钟 · "+strconv.Itoa(len(c.sessions))+" 个 session_", "")
		var highlights []string
		for _, s := range c.sessions {
			addTopics(&highlights, s.highlights)
		}
		if len(highlights) > 0 {
			lines = append(lines, "**做了什么：**")
			if len(highlights) > 6 {
				highlights = highlights[:6]
			}
			for _, h := range highlights {
				lines = append(lines, "- "+h)
			}
			lines = append(lines, "")
		}
		if block := renderEntityBlock(&c.ents); block != "" {
			lines = append(lines, "**关键信息：**", block, "")
		}
		lines = append(lines, "**时间线：**")
		for _, s := range c.sessions {
			t, err := localClock(s.startedAt)
			if err != nil {
				return "", err
			}
			d := math.Max(1, jsRound(durationOf(s.session)/60_000))
			lines = append(lines, "- "+t+" · "+num(d)+"m — "+s.title)
			if s.description != nil && *s.description != "" {
				desc, ok := jsSlice(collapse(*s.description), 240)
				if !ok {
					return "", errDefer
				}
				lines = append(lines, "  "+desc)
			}
		}
		lines = append(lines, "")
	}
	return jsonx.TrimJS(strings.Join(lines, "\n")), nil
}

// ---- narrative ----------------------------------------------------------

const reportNarrativeSystem = `You are writing a first-person work journal for the user, based on a structured activity skeleton they give you.

Hard rules:
- Write in the same language the skeleton is in (日本語 / 中文 / English). Mirror the user's voice — terse, concrete, a little wry. Do not add greetings or meta commentary.
- NEVER invent facts. Every PR number, person handle, version, identifier, URL, and decision in your output must come verbatim from the skeleton. If something isn't in the skeleton, do not add it.
- Keep the markdown structure: one top-level "# " heading, one "## " per theme, bullets for artifacts. But feel free to tighten wording, merge redundant bullets, and add 1-2 sentences of connective prose under each heading.
- Preserve every markdown link and code-span the skeleton provides — do not rewrite [label](url) as plain text.
- Prefer "shipped / decided / discussed / reviewed" over "looked at / browsed / opened". If the skeleton only has vague activity with no PR/decision/version, keep it a single short line — don't pad.
- Drop the "时间线" / "Timeline" bullets in your output unless they add information the theme-level summary loses. The journal is about what got done, not what minute it happened.
- Order themes by importance (PRs/issues/decisions first, detours last). Keep "其他零碎" / "Misc" at the end.
- Total length budget: ~500-900 words for a normal day. Don't pad.`

// toolModelString is (await getEffectiveToolModel()).model: "" when falsy;
// a non-string model defers (parseModelString would throw).
func toolModelString(db *sql.DB) (string, error) {
	res, err := toolmodel.Resolve(db, false)
	if err != nil {
		return "", httpx.DeferBecause("tool model setting")
	}
	m := res.Val("model")
	if !jsonx.Truthy(m) {
		return "", nil
	}
	str, ok := m.(string)
	if !ok {
		return "", httpx.DeferBecause("tool model not a string")
	}
	return str, nil
}

// toolText is generateText({ model, instructions, prompt, maxRetries: 1 })
// with the tool model: ok is false for a null model; an ErrNode defers.
func (s *Service) toolText(ctx context.Context, providerID, modelID, instructions, prompt string) (string, bool, error) {
	if s.Tool == nil {
		return "", false, httpx.DeferBecause("no tool model")
	}
	text, ok, err := s.Tool.TextRetries(context.WithoutCancel(ctx), providerID, modelID, instructions, prompt, 1, toolgen.Usage{})
	if errors.Is(err, toolgen.ErrNode) {
		why := toolgen.NodeWhy(err)
		if why == "" {
			return "", false, httpx.DeferBecause("tool model")
		}
		return "", false, httpx.DeferBecause("tool model: " + why) // G349
	}
	return text, ok, err
}

// ---- generateActivityReport --------------------------------------------

func (s *Service) generateReport(ctx context.Context, db *sql.DB, dateKey string, force, skeletonOnly bool) (*jsonx.Object, error) {
	now := s.now()
	today := ymd(now)
	isToday := dateKey == today
	isPartial := dateKey >= today
	result := func(md string, model any, generatedAt any, stats any) *jsonx.Object {
		o := jsonx.NewObject()
		o.Set("dateKey", dateKey)
		o.Set("markdown", md)
		o.Set("isPartial", isPartial)
		o.Set("model", model)
		o.Set("generatedAt", generatedAt)
		o.Set("stats", stats)
		return o
	}
	if !force {
		hit, err := readReportCache(db, dateKey)
		if err != nil {
			return nil, err
		}
		if hit != nil {
			stale := false
			if isToday {
				var g float64
				switch x := hit.generatedAt.(type) {
				case float64:
					g = x
				case nil:
				default:
					return nil, errDefer
				}
				stale = float64(s.now().UnixMilli())-g > 10*60_000
			}
			if !stale {
				return result(hit.markdown, nil, hit.generatedAt, hit.stats), nil
			}
		}
	}
	date, ok := reportDateKey(dateKey)
	if !ok {
		return nil, errDefer
	}
	start := float64(date.UnixMilli())
	end := float64(time.Date(date.Year(), date.Month(), date.Day()+1, 0, 0, 0, 0, time.Local).UnixMilli())
	all, err := sessionRows(listSessions(db, 1000, 0, &start, &end, ""))
	if err != nil {
		return nil, err
	}
	var enriched []*rsession
	for _, se := range all {
		if se.status != "analyzed" || !jsonx.Truthy(se.title) {
			continue
		}
		rs, err := enrich(db, se)
		if err != nil {
			return nil, err
		}
		enriched = append(enriched, &rs)
	}
	clusters, err := clusterSessions(enriched)
	if err != nil {
		return nil, err
	}
	totalMs := 0.0
	apps := &appDurations{}
	nowMs := float64(s.now().UnixMilli())
	for _, se := range all {
		totalMs += durationOf(se)
		per, err := perAppSession(db, se, nowMs)
		if err != nil {
			return nil, err
		}
		for _, k := range per.keys {
			apps.add(k, per.m[k])
		}
	}
	keys := append([]string{}, apps.keys...)
	sort.SliceStable(keys, func(i, j int) bool { return apps.m[keys[j]] < apps.m[keys[i]] })
	if len(keys) > 5 {
		keys = keys[:5]
	}
	st := reportStats{
		sessionCount:       float64(len(all)),
		analyzedCount:      float64(len(enriched)),
		totalActiveMinutes: jsRound(totalMs / 60_000),
		clusterCount:       float64(len(clusters)),
	}
	for _, k := range keys {
		st.topApps = append(st.topApps, topApp{k, jsRound(apps.m[k] / 60_000)})
	}
	write := func(md string, model any) (*jsonx.Object, error) {
		if err := writeReportCache(db, dateKey, md, st, model, isPartial, float64(s.now().UnixMilli())); err != nil {
			return nil, err
		}
		return result(md, model, float64(s.now().UnixMilli()), st.object()), nil
	}
	if len(clusters) == 0 {
		return write("# "+dateKey+" 打工日记\n\n今天没有可分析的活动记录。", nil)
	}
	skeleton, err := renderSkeleton(clusters, dateKey, st)
	if err != nil {
		return nil, err
	}
	if skeletonOnly {
		return write(skeleton, nil)
	}
	model, err := toolModelString(db)
	if err != nil {
		return nil, err
	}
	if model == "" {
		return write(skeleton, nil)
	}
	// runNarrativePass
	var narrative string
	var modelUsed any
	if p, m, ok := embeddings.ParseModelString(model); ok {
		text, ok, err := s.toolText(ctx, p, m, reportNarrativeSystem, "Here is the structured skeleton. Rewrite it into the final journal, following all rules.\n\n"+skeleton)
		switch {
		case errors.Is(err, errDefer):
			return nil, err
		case err != nil:
			modelUsed = model // the call threw: { text: null, modelUsed: model }
		case ok:
			narrative, modelUsed = jsonx.TrimJS(text), model
		}
	}
	md := skeleton
	if utf16Len(narrative) > 80 {
		md = narrative
	}
	return write(md, modelUsed)
}

// ---- cache --------------------------------------------------------------

type cachedReport struct {
	markdown    string
	generatedAt any
	stats       any
}

// reportKind is the journal report's activity_summaries kind. It shared
// "daily" with the stats summary once, and each overwrote the other (#475);
// a report from then is still read from its "daily" row.
const reportKind = "daily_report"

func readReportCache(db *sql.DB, dateKey string) (*cachedReport, error) {
	for _, kind := range []string{reportKind, "daily"} {
		if c, err := readReportCacheKind(db, kind, dateKey); c != nil || err != nil {
			return c, err
		}
	}
	return nil, nil
}

func readReportCacheKind(db *sql.DB, kind, dateKey string) (*cachedReport, error) {
	rows, err := queryRows(db, `SELECT * FROM activity_summaries WHERE kind = ? AND date_key = ?`, kind, dateKey)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	o, err := toSummary(rows[0])
	if err != nil {
		return nil, err
	}
	stats, ok := jsonx.AsObject(o.Val("stats"))
	if !ok {
		return nil, nil
	}
	md, ok := stats.Val("report").(string)
	if !ok {
		return nil, nil
	}
	c := &cachedReport{markdown: md, generatedAt: o.Val("updatedAt"), stats: stats.Val("reportStats")}
	if g, ok := stats.Val("reportGeneratedAt").(float64); ok {
		c.generatedAt = g
	}
	if c.stats == nil {
		c.stats = reportStats{}.object()
	}
	return c, nil
}

// writeReportCache is writeCache → ActivityStore.upsertSummary.
func writeReportCache(db *sql.DB, dateKey, md string, st reportStats, model any, isPartial bool, nowMs float64) error {
	var preview any
	for _, l := range strings.Split(md, "\n") {
		l = jsonx.TrimJS(l)
		if l != "" && !strings.HasPrefix(l, "#") {
			preview = l
			break
		}
	}
	stats := jsonx.NewObject()
	stats.Set("report", md)
	stats.Set("reportGeneratedAt", nowMs)
	stats.Set("reportStats", st.object())
	return upsertReportSummary(db, dateKey, preview, jsonx.MarshalString(stats), model, isPartial, nowMs)
}

func upsertReportSummary(db *sql.DB, dateKey string, summary any, stats string, model any, isPartial bool, nowMs float64) error {
	partial := 0
	if isPartial {
		partial = 1
	}
	t := sqlNum(nowMs)
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var one int
	err = tx.QueryRow(`SELECT 1 FROM activity_summaries WHERE kind = ? AND date_key = ?`, reportKind, dateKey).Scan(&one)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, err = tx.Exec(`INSERT INTO activity_summaries (id, kind, date_key, summary, stats, model, is_partial, created_at, updated_at)
                     VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, reportKind+":"+dateKey, reportKind, dateKey, summary, stats, model, partial, t, t)
	case err == nil:
		_, err = tx.Exec(`UPDATE activity_summaries
                       SET summary = ?, stats = ?, model = ?, is_partial = ?, updated_at = ?
                     WHERE kind = ? AND date_key = ?`, summary, stats, model, partial, t, reportKind, dateKey)
	}
	if err != nil {
		return fmt.Errorf("activity report cache: %w", err)
	}
	return tx.Commit()
}
