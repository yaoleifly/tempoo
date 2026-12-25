package activity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode"

	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/toolgen"
)

// B87b: ActivityAnalyzer.processSession (activityAnalyzer.ts), serving
// POST /api/activity-recorder/sessions/:id/analyze and Node's background
// loop (op "process" on the activity-node endpoint). Every defer comes
// before the first write; the memory push afterwards goes to Node, which
// owns the memory store and the local embedding model.

// Outcomes of processSession.
const (
	outcomeSkipped  = "skipped"
	outcomeAnalyzed = "analyzed"
	outcomeFailed   = "failed"
)

// analysis is setSessionAnalysis's payload. Text fields are u16 so a slice
// that cut a surrogate pair is written the way better-sqlite3 and
// JSON.stringify write it.
type analysis struct {
	status                      string
	title, description          *u16
	model, errMsg               *string
	worthMemory, worthKnowledge bool
	isMeeting                   bool
	entities                    any // *jsonx.Object of u16 values; nil is {}
	topics, highlights          []any
	project                     *u16
}

func textCol(u *u16) any {
	if u == nil {
		return nil
	}
	return u.sqlText()
}

func strCol(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func bit(b bool) int {
	if b {
		return 1
	}
	return 0
}

// jsonCols is JSON.stringify of entities, topics and highlights.
func (a *analysis) jsonCols() (ents, topics, highlights string) {
	e := a.entities
	if e == nil {
		e = jsonx.NewObject()
	}
	t, h := a.topics, a.highlights
	if t == nil {
		t = []any{}
	}
	if h == nil {
		h = []any{}
	}
	return stringifyJS(e), stringifyJS(t), stringifyJS(h)
}

// setSessionAnalysis is ActivityStore.setSessionAnalysis.
func setSessionAnalysis(db *sql.DB, id any, a *analysis, nowMs float64) error {
	ents, topics, highlights := a.jsonCols()
	t := sqlNum(nowMs)
	_, err := db.Exec(`UPDATE activity_sessions
                   SET analysis_status = ?,
                       analysis_title = ?,
                       analysis_description = ?,
                       analysis_model = ?,
                       analysis_error = ?,
                       analyzed_at = ?,
                       worth_memory = ?,
                       worth_knowledge = ?,
                       is_meeting = ?,
                       entities = ?,
                       topics = ?,
                       project = ?,
                       highlights = ?,
                       updated_at = ?
                 WHERE id = ?`,
		a.status, textCol(a.title), textCol(a.description), strCol(a.model), strCol(a.errMsg), t,
		bit(a.worthMemory), bit(a.worthKnowledge), bit(a.isMeeting), ents, topics, textCol(a.project), highlights, t, id)
	if err != nil {
		return fmt.Errorf("activity analysis write: %w", err)
	}
	return nil
}

// retryBaseDelayMs is DEFAULT_ANALYZER_CONFIG.retryBaseDelayMs: the wait
// before a failed session's first retry, which Node's analyzer loop runs.
const retryBaseDelayMs = 30 * 60 * 1000

// clearAnalysisRetry is ActivityStore.clearAnalysisRetry. Best effort: a
// database the retry columns have not reached yet has nothing to clear.
func clearAnalysisRetry(db *sql.DB, id string) {
	_, _ = db.Exec(`UPDATE activity_sessions SET analysis_attempts = 0, analysis_retry_at = NULL WHERE id = ?`, id)
}

// recordAnalysisFailure is ActivityStore.recordAnalysisFailure right after
// clearAnalysisRetry: the first attempt, its retry one base delay away.
func recordAnalysisFailure(db *sql.DB, id string, nowMs int64) {
	_, _ = db.Exec(`UPDATE activity_sessions SET analysis_attempts = analysis_attempts + 1, analysis_retry_at = ? WHERE id = ?`,
		nowMs+retryBaseDelayMs, id)
}

func u16p(s string) *u16 { u := toU16(s); return &u }

// asession is the part of a session row processSession reads.
type asession struct {
	session
	eventCount, snapshotCount float64
	project                   any
}

func toAnalyzerSession(rw row) (asession, error) {
	s, err := toDigestSession(rw)
	if err != nil {
		return asession{}, err
	}
	a := asession{session: s, project: s.obj.Val("project")}
	var ok bool
	if a.eventCount, ok = s.obj.Val("eventCount").(float64); !ok {
		return a, errDefer
	}
	if a.snapshotCount, ok = s.obj.Val("snapshotCount").(float64); !ok {
		return a, errDefer
	}
	return a, nil
}

// processed is what a processSession wrote: the JSON columns as written,
// for the read-back (see wellFormedRow).
type processed struct {
	outcome string
	wrote   *analysis
}

// processSession is ActivityAnalyzer.processSession.
func (s *Service) processSession(ctx context.Context, db *sql.DB, rw row) (processed, error) {
	sess, err := toAnalyzerSession(rw)
	if err != nil {
		return processed{}, err
	}
	write := func(outcome string, a *analysis) (processed, error) {
		if err := setSessionAnalysis(db, sess.id, a, float64(s.now().UnixMilli())); err != nil {
			return processed{}, err
		}
		return processed{outcome, a}, nil
	}
	dur := 0.0
	if sess.durationMs != nil {
		dur = *sess.durationMs
	}
	if dur < 30_000 && sess.eventCount < 20 && sess.snapshotCount < 3 {
		return write(outcomeSkipped, &analysis{status: "skipped", description: u16p("Below threshold — not analyzed.")})
	}
	model, err := toolModelString(db)
	if err != nil {
		return processed{}, err
	}
	if model == "" {
		return write(outcomeSkipped, &analysis{status: "skipped", description: u16p("No tool model configured.")})
	}
	providerID, modelID, ok := embeddings.ParseModelString(model)
	if !ok {
		return write(outcomeSkipped, &analysis{status: "skipped"})
	}
	if s.Tool == nil {
		return processed{}, errDefer
	}
	// getAIModelByProviderId: a null model is written before any prompt.
	m, err := s.Tool.Model(ctx, providerID, modelID, toolgen.Usage{})
	if err != nil {
		return processed{}, errDefer
	}
	if m == nil {
		return write(outcomeSkipped, &analysis{status: "skipped"})
	}
	prompt, err := analyzerPrompt(db, sess)
	if err != nil {
		return processed{}, err
	}
	text, ok, err := s.toolText(ctx, providerID, modelID, analyzerSystem, prompt)
	switch {
	case errors.Is(err, errDefer):
		return processed{}, err
	case err != nil:
		msg := err.Error()
		return write(outcomeFailed, &analysis{status: "failed", errMsg: &msg, model: &model})
	case !ok:
		// The provider went away between the two lookups.
		return write(outcomeSkipped, &analysis{status: "skipped"})
	}
	res, parsed, err := parseAnalysis(text)
	if err != nil {
		return processed{}, err
	}
	if !parsed {
		msg := "LLM did not return parseable JSON"
		return write(outcomeFailed, &analysis{status: "failed", errMsg: &msg, model: &model})
	}
	a := &analysis{
		model: &model, isMeeting: res.isMeeting, entities: res.entities,
		topics: res.topics, highlights: res.highlights, project: res.project,
	}
	if !res.worth {
		a.status = "not_worth"
		if len(res.title) > 0 {
			a.title = &res.title
		}
		if len(res.description) > 0 {
			a.description = &res.description
		}
		return write(outcomeAnalyzed, a)
	}
	a.status = "analyzed"
	a.title, a.description = &res.title, &res.description
	a.worthMemory, a.worthKnowledge = len(res.candidates) > 0, res.worthKnowledge
	out, err := write(outcomeAnalyzed, a)
	if err != nil {
		return out, err
	}
	if len(res.candidates) > 0 {
		s.pushMemory(ctx, sess, model, res.candidates)
	}
	return out, nil
}

// pushMemory is the fire-and-forget pushToMemory: Node owns memoryService
// and the local embedding model. session.project?.trim() of a non-string
// throws there before the first candidate, so nothing is sent.
func (s *Service) pushMemory(ctx context.Context, sess asession, model string, cands []candidate) {
	if s.MemoryPush == nil {
		return
	}
	var project any
	switch p := sess.project.(type) {
	case nil:
	case string:
		project = p
	default:
		return
	}
	body := jsonx.NewObject()
	body.Set("sessionId", sess.id)
	body.Set("project", project)
	body.Set("model", model)
	list := make([]any, len(cands))
	for i, c := range cands {
		o := jsonx.NewObject()
		o.Set("type", c.typ)
		o.Set("content", c.content)
		if c.why != nil {
			o.Set("why", *c.why)
		}
		list[i] = o
	}
	body.Set("candidates", list)
	raw := json.RawMessage(stringifyJS(body))
	go func() {
		_ = s.MemoryPush(context.WithoutCancel(ctx), raw)
	}()
}

// ---- prompt ---------------------------------------------------------------

func analyzerPrompt(db *sql.DB, sess asession) (string, error) {
	frames, err := listOCR(db, sess.id, 400)
	if err != nil {
		return "", err
	}
	texts := make([]string, 0, len(frames))
	for _, f := range frames {
		t, ok := f.text.(string)
		if !ok {
			return "", errDefer // raw.trim of a non-string
		}
		texts = append(texts, t)
	}
	ocrBody := strings.Join(dedupeOCR(texts), "\n---\n")
	if utf16Len(ocrBody) > 18000 {
		cut, ok := jsSlice(ocrBody, 18000)
		if !ok {
			return "", errDefer
		}
		ocrBody = cut + "\n… [truncated]"
	}
	events, err := listEventObjs(db, sess.id, 80)
	if err != nil {
		return "", err
	}
	eventSummary, err := summarizeEvents(events)
	if err != nil {
		return "", err
	}
	// By kind, not out of the 80 above: a busy session's first events are
	// app switches and input, which left visits and titles empty (#475).
	visitEvents, err := listEventObjs(db, sess.id, 400, "browser_visit")
	if err != nil {
		return "", err
	}
	visits, err := summarizeVisits(visitEvents)
	if err != nil {
		return "", err
	}
	titleEvents, err := listEventObjs(db, sess.id, 400, "window_title")
	if err != nil {
		return "", err
	}
	titles, err := summarizeTitles(titleEvents)
	if err != nil {
		return "", err
	}
	apps := "(unknown)"
	if len(sess.appNames) > 0 {
		apps = strings.Join(sess.appNames, ", ")
	}
	dur := 0.0
	if sess.durationMs != nil {
		dur = *sess.durationMs
	}
	started, ok := isoString(sess.startedAt)
	if !ok {
		return "", errDefer
	}
	var b strings.Builder
	b.WriteString("Session " + idKey(sess.id) + "\n")
	b.WriteString("Started: " + started + "\n")
	b.WriteString("Duration: " + num(jsRound(dur/1000)) + "s\n")
	b.WriteString("Apps: " + apps + "\n")
	b.WriteString("Events: " + num(sess.eventCount) + "  Snapshots: " + num(sess.snapshotCount) + "\n\n")
	b.WriteString("Event sample:\n" + eventSummary + "\n\n")
	if titles != "" {
		b.WriteString("Window titles (frontmost app state):\n" + titles + "\n\n")
	}
	if visits != "" {
		b.WriteString("Browser visits (URL + tab title):\n" + visits + "\n\n")
	}
	b.WriteString("OCR text (deduped across frames):\n")
	if ocrBody == "" {
		ocrBody = "(no OCR text)"
	}
	b.WriteString(ocrBody)
	return b.String(), nil
}

var tokenSplit = lazyre.New(`[^a-z0-9\x{4e00}-\x{9fff}]+`)

// tokenize is s.toLowerCase().split(/[^a-z0-9一-鿿]+/).filter(Boolean).
// Only a-z, 0-9 and CJK survive the split, so the case mappings where JS
// and Go differ (İ, final Σ) only ever produce separators.
func tokenize(s string) []string {
	parts := tokenSplit.Split(strings.Map(unicode.ToLower, s), -1)
	out := parts[:0]
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func jaccardText(a, b string) float64 {
	if a == "" || b == "" {
		return 0
	}
	set := func(s string) map[string]bool {
		m := map[string]bool{}
		for _, t := range tokenize(s) {
			m[t] = true
		}
		return m
	}
	return jaccardSets(set(a), set(b))
}

func dedupeOCR(texts []string) []string {
	var out []string
	prev := ""
	for _, raw := range texts {
		t := jsonx.TrimJS(raw)
		if t == "" || jaccardText(t, prev) > 0.9 {
			continue
		}
		out = append(out, t)
		prev = t
	}
	return out
}

func summarizeEvents(events []event) (string, error) {
	var lines []string
	for _, e := range events {
		iso, ok := isoString(e.timestamp)
		if !ok {
			return "", errDefer
		}
		t := iso[11:19]
		app := ""
		if e.appName != nil && *e.appName != "" {
			app = "[" + *e.appName + "]"
		}
		switch e.kind {
		case "click":
			lines = append(lines, t+" "+app+" click")
		case "keypress":
			lines = append(lines, t+" "+app+" key")
		case "app_focus":
			lines = append(lines, t+" "+app+" focus")
		case "browser_visit", "window_title":
		default:
			lines = append(lines, t+" "+app+" "+e.kind)
		}
	}
	if len(lines) > 40 {
		lines = lines[:40]
	}
	return strings.Join(lines, "\n"), nil
}

// trimSlice is typeof v === 'string' ? v.trim().slice(0, n) : ”.
func trimSlice(v any, n int) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", nil
	}
	out, ok := jsSlice(jsonx.TrimJS(s), n)
	if !ok {
		return "", errDefer
	}
	return out, nil
}

func summarizeVisits(events []event) (string, error) {
	var visits []string
	prev := ""
	for _, e := range events {
		if e.kind != "browser_visit" {
			continue
		}
		url, _ := e.prop("url").(string)
		if url == "" || url == prev {
			continue
		}
		prev = url
		title, err := trimSlice(e.prop("title"), 140)
		if err != nil {
			return "", err
		}
		iso, ok := isoString(e.timestamp)
		if !ok {
			return "", errDefer
		}
		line := iso[11:16] + " " + url
		if title != "" {
			line += "  —  " + title
		}
		visits = append(visits, line)
		if len(visits) >= 30 {
			break
		}
	}
	return strings.Join(visits, "\n"), nil
}

func summarizeTitles(events []event) (string, error) {
	var titles []string
	prev := ""
	for _, e := range events {
		if e.kind != "window_title" {
			continue
		}
		title, err := trimSlice(e.prop("title"), 180)
		if err != nil {
			return "", err
		}
		if title == "" {
			continue
		}
		app := ""
		if e.appName != nil {
			app = *e.appName
		}
		key := app + "||" + title
		if key == prev {
			continue
		}
		prev = key
		iso, ok := isoString(e.timestamp)
		if !ok {
			return "", errDefer
		}
		shown := "?"
		if e.appName != nil {
			shown = *e.appName
		}
		titles = append(titles, iso[11:16]+" ["+shown+"] "+title)
		if len(titles) >= 40 {
			break
		}
	}
	return strings.Join(titles, "\n"), nil
}

// ---- parseAnalysis --------------------------------------------------------

type candidate struct {
	typ     string
	content u16
	why     *u16
}

type parsedAnalysis struct {
	worth, worthKnowledge, isMeeting bool
	title, description               u16
	project                          *u16
	topics, highlights               []any
	entities                         *jsonx.Object
	candidates                       []candidate
}

var fenceAll = lazyre.New("(?i)```(?:json)?")

// parseAnalysis is parseAnalysis(text); parsed is false for its null. An
// error defers: JSON.parse would take text jsonx does not.
func parseAnalysis(text string) (parsedAnalysis, bool, error) {
	var p parsedAnalysis
	if text == "" {
		return p, false, nil
	}
	stripped := jsonx.TrimJS(strings.ReplaceAll(fenceAll.ReplaceAllString(text, ""), "```", ""))
	first, last := strings.IndexByte(stripped, '{'), strings.LastIndexByte(stripped, '}')
	if first < 0 || last < 0 || last < first {
		return p, false, nil
	}
	src := stripped[first : last+1]
	v, err := jsonx.Parse([]byte(src))
	if err != nil {
		if json.Valid([]byte(src)) {
			return p, false, errDefer
		}
		return p, false, nil
	}
	var o *jsonx.Object
	switch x := v.(type) {
	case *jsonx.Object:
		o = x
	case []any:
		o = jsonx.NewObject() // an array: every field reads undefined
	default:
		return p, false, nil
	}
	p.worth = jsonx.Truthy(o.Val("worth"))
	if s, ok := o.Val("title").(string); ok {
		p.title = toU16(s).slice(160)
	}
	if s, ok := o.Val("description").(string); ok {
		p.description = toU16(s).slice(800)
	}
	p.worthKnowledge = jsonx.Truthy(o.Val("worthKnowledge"))
	p.isMeeting = jsonx.Truthy(o.Val("isMeeting"))
	if s, ok := o.Val("project").(string); ok {
		u := toU16(s).slice(120)
		p.project = &u
	}
	p.topics = sanitizeStrings(o.Val("topics"), 5, 40)
	p.highlights = sanitizeStrings(o.Val("highlights"), 3, 200)
	p.entities = sanitizeEntities(o.Val("entities"))
	p.candidates = sanitizeCandidates(o.Val("memoryCandidates"))
	return p, true, nil
}

// trimmed is s.trim().slice(0, n) as u16.
func trimmed(s string, n int) u16 { return toU16(s).trim().slice(n) }

func sanitizeStrings(v any, maxItems, maxChars int) []any {
	arr, _ := v.([]any)
	out := []any{}
	for _, x := range arr {
		s, ok := x.(string)
		if !ok {
			continue
		}
		u := trimmed(s, maxChars)
		if len(u) == 0 {
			continue
		}
		out = append(out, u)
		if len(out) >= maxItems {
			break
		}
	}
	return out
}

var httpPrefix = lazyre.New(`^https?://`)

func sanitizeRefs(v any, maxItems int) []any {
	arr, _ := v.([]any)
	out := []any{}
	for _, x := range arr {
		o, ok := jsonx.AsObject(x)
		if !ok {
			continue // falsy, a primitive, or an array (whose .label is undefined)
		}
		ls, _ := o.Val("label").(string)
		label := trimmed(ls, 80)
		if len(label) == 0 {
			continue
		}
		r := jsonx.NewObject()
		r.Set("label", label)
		if s, ok := o.Val("ref").(string); ok && jsonx.TrimJS(s) != "" {
			r.Set("ref", trimmed(s, 80))
		}
		if s, ok := o.Val("repo").(string); ok && jsonx.TrimJS(s) != "" {
			r.Set("repo", trimmed(s, 120))
		}
		if s, ok := o.Val("url").(string); ok && httpPrefix.MatchString(s) {
			r.Set("url", toU16(s).slice(500))
		}
		out = append(out, r)
		if len(out) >= maxItems {
			break
		}
	}
	return out
}

func sanitizePeople(v any, maxItems int) []any {
	arr, _ := v.([]any)
	out := []any{}
	for _, x := range arr {
		o, ok := jsonx.AsObject(x)
		if !ok {
			continue
		}
		hs, _ := o.Val("handle").(string)
		handle := trimmed(hs, 80)
		if len(handle) == 0 {
			continue
		}
		r := jsonx.NewObject()
		r.Set("handle", handle)
		if s, ok := o.Val("name").(string); ok && jsonx.TrimJS(s) != "" {
			r.Set("name", trimmed(s, 80))
		}
		out = append(out, r)
		if len(out) >= maxItems {
			break
		}
	}
	return out
}

func sanitizeEntities(v any) *jsonx.Object {
	out := jsonx.NewObject()
	var o *jsonx.Object
	switch x := v.(type) {
	case *jsonx.Object:
		o = x
	case []any:
		o = jsonx.NewObject() // typeof [] === 'object': every key reads undefined
	default:
		return out // !v || typeof v !== 'object' → {}
	}
	out.Set("prs", sanitizeRefs(o.Val("prs"), 20))
	out.Set("issues", sanitizeRefs(o.Val("issues"), 20))
	out.Set("commits", sanitizeRefs(o.Val("commits"), 20))
	out.Set("people", sanitizePeople(o.Val("people"), 20))
	out.Set("identifiers", sanitizeStrings(o.Val("identifiers"), 30, 120))
	out.Set("repos", sanitizeStrings(o.Val("repos"), 10, 120))
	out.Set("versions", sanitizeStrings(o.Val("versions"), 10, 40))
	out.Set("events", sanitizeStrings(o.Val("events"), 10, 80))
	out.Set("decisions", sanitizeStrings(o.Val("decisions"), 10, 200))
	urls := []any{}
	for _, u := range sanitizeStrings(o.Val("urls"), 30, 500) {
		if httpPrefix.MatchString(u.(u16).String()) {
			urls = append(urls, u)
		}
	}
	out.Set("urls", urls)
	return out
}

var candidateTypes = map[string]bool{"project": true, "feedback": true, "reference": true, "user": true}

func sanitizeCandidates(v any) []candidate {
	arr, _ := v.([]any)
	var out []candidate
	for _, x := range arr {
		o, ok := jsonx.AsObject(x)
		if !ok {
			continue
		}
		ts, ok := o.Val("type").(string)
		if !ok {
			continue
		}
		// toLowerCase: every allowed type is ASCII, and only K (U+212A)
		// lowercases into ASCII outside A-Z in both JS and Go.
		typ := strings.Map(unicode.ToLower, jsonx.TrimJS(ts))
		if !candidateTypes[typ] {
			continue
		}
		cs, _ := o.Val("content").(string)
		content := trimmed(cs, 240)
		if len(content) == 0 {
			continue
		}
		c := candidate{typ: typ, content: content}
		if s, ok := o.Val("why").(string); ok && jsonx.TrimJS(s) != "" {
			w := trimmed(s, 200)
			c.why = &w
		}
		out = append(out, c)
		if len(out) >= 5 {
			break
		}
	}
	return out
}

// ---- the route ------------------------------------------------------------

func (s *Service) analyze(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	st, err := s.state(r, true) // ensureActivityServices() runs outside the try
	if err != nil {
		return err
	}
	if !st.Store {
		return errDefer
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	id := router.Param(r, "id")
	rw, err := getSession(db, id)
	if err != nil {
		return err
	}
	var done *processed
	if rw != nil {
		// A re-analyze asked for by hand starts the retry budget over
		// (ActivityAnalyzer.analyzeSession, alma-releases#620).
		clearAnalysisRetry(db, id)
		p, err := s.processSession(r.Context(), db, rw)
		if err != nil {
			return err
		}
		if p.outcome == outcomeFailed {
			recordAnalysisFailure(db, id, s.now().UnixMilli())
		}
		done = &p
	}
	after, err := getSession(db, id)
	if err != nil {
		return afterWrite(done, err)
	}
	if after == nil {
		httpx.JSON(w, r, http.StatusOK, nil)
		return nil
	}
	o, err := toSession(wellFormedRow(after, done))
	if err != nil {
		return afterWrite(done, err)
	}
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// afterWrite keeps a read error after processSession wrote from deferring,
// which would run the analysis a second time in Node.
func afterWrite(done *processed, err error) error {
	if done != nil && errors.Is(err, errDefer) {
		return errors.New("activity analysis: read back failed")
	}
	return err
}

// wellFormedRow swaps each JSON column this request just wrote (still
// holding exactly that text) for its well-formed spelling: a \udxxx
// escape JSON.stringify left for a cut surrogate pair parses to a lone
// surrogate that res.json sends as U+FFFD, which is what the well-formed
// text parses to.
func wellFormedRow(rw row, done *processed) row {
	if done == nil || done.wrote == nil {
		return rw
	}
	a := done.wrote
	ents, topics, highlights := a.jsonCols()
	e, t, h := a.entities, any(a.topics), any(a.highlights)
	if e == nil {
		e = jsonx.NewObject()
	}
	if a.topics == nil {
		t = []any{}
	}
	if a.highlights == nil {
		h = []any{}
	}
	out := row{}
	for k, v := range rw {
		out[k] = v
	}
	for _, c := range []struct {
		col, written string
		v            any
	}{{"entities", ents, e}, {"topics", topics, t}, {"highlights", highlights, h}} {
		if s, ok := rw.get(c.col).(string); ok && s == c.written {
			out[c.col] = jsonx.MarshalString(wellFormed(c.v))
		}
	}
	return out
}

// ---- Node's loop ----------------------------------------------------------

// NodeBridgePath is where Node's recorder and analyzer loop call Go
// (ALMA_GO_ACTIVITY_URL): op "daily-summary" (B87a, summarygen.go) and op
// "process" (B87b).
const NodeBridgePath = "/__alma_go/activity-node"

// ServeNode dispatches NodeBridgePath by op.
func (s *Service) ServeNode(w http.ResponseWriter, r *http.Request) {
	body, _, err := httpx.ReadBody(r, 1<<20)
	if err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "bad body")
		return
	}
	v, err := jsonx.Parse(body)
	o, ok := jsonx.AsObject(v)
	if err != nil || !ok {
		httpx.Error(w, r, http.StatusBadRequest, "bad op")
		return
	}
	switch o.Val("op") {
	case "daily-summary":
		s.serveDailySummary(w, r, body)
	case "process":
		s.serveProcess(w, r, o)
	default:
		httpx.Error(w, r, http.StatusBadRequest, "bad op")
	}
}

// serveProcess answers {op: "process", sessionId}: {result} with
// processSession's outcome, {defer: true} when Node should run it itself
// (nothing was written), or {error} for a failure after a write.
func (s *Service) serveProcess(w http.ResponseWriter, r *http.Request, o *jsonx.Object) {
	id, ok := o.Val("sessionId").(string)
	if !ok {
		httpx.Error(w, r, http.StatusBadRequest, "bad sessionId")
		return
	}
	reply := jsonx.NewObject()
	outcome, err := s.processByID(r.Context(), id)
	switch {
	case errors.Is(err, errDefer):
		reply.Set("defer", true)
	case err != nil:
		reply.Set("error", err.Error())
	default:
		reply.Set("result", outcome)
	}
	httpx.JSON(w, r, http.StatusOK, reply)
}

// processByID runs processSession on the session row with exactly this id
// (the loop passes the row it listed).
func (s *Service) processByID(ctx context.Context, id string) (string, error) {
	db, err := s.db()
	if err != nil {
		return "", err
	}
	rows, err := queryRows(db, `SELECT * FROM activity_sessions WHERE id = ?`, id)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "", errDefer
	}
	p, err := s.processSession(ctx, db, rows[0])
	return p.outcome, err
}
