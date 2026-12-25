// B85: the project line (electron/threadBrief/projects.ts) — after a fresh
// brief, link the thread to a described project or propose a new one from a
// cluster of threads naming the same thing over several days — and
// POST /api/project-suggestions/:id/revise, the user talking back to a card.
package threadbriefs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"golang.org/x/text/unicode/norm"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// randomUUID is crypto.randomUUID().
func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func u16len(s string) int { return len(utf16.Encode([]rune(s))) }

// lossy is s.slice(0, n) for background text: a cut through a pair keeps
// the high half, which Go holds as U+FFFD.
func lossy(s string, n int) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s
	}
	return string(utf16.Decode(u[:n]))
}

// str is projects.ts's str(); ok false where the cut splits a pair.
func str(v any, max int) (string, bool) {
	s, isStr := v.(string)
	if !isStr {
		return "", true
	}
	return jsSlice(jsTrim(s), max)
}

// strBg is str() for background work.
func strBg(v any, max int) string {
	s, _ := v.(string)
	return lossy(jsTrim(s), max)
}

// ---- prefilter ------------------------------------------------------------

var (
	tokenJunk = lazyre.New(`[` + jsSpace + `_/\\.,:;!?'"()\[\]{}<>·、，。！？：；「」『』（）]+`)
	cardSplit = lazyre.New(`[` + jsSpace + `,、，。;；]+`)
)

var stopTokens = map[string]bool{"code": true, "app": true, "ui": true, "api": true, "bug": true, "test": true, "file": true, "project": true, "项目": true, "代码": true, "问题": true, "功能": true, "文件": true}

func tokenize(object string) string {
	return jsTrim(tokenJunk.ReplaceAllString(strings.ToLower(norm.NFKC.String(object)), ""))
}

func keepToken(t string) bool { return u16len(t) >= 2 && !stopTokens[t] }

// tokenSet keeps insertion order, as a JS Set iterates.
type tokenSet struct {
	order []string
	has   map[string]bool
}

func (t *tokenSet) add(s string) {
	if t.has == nil {
		t.has = map[string]bool{}
	}
	if !t.has[s] {
		t.has[s] = true
		t.order = append(t.order, s)
	}
}

func objectTokens(brief *jsonx.Object) *tokenSet {
	out := &tokenSet{}
	for _, obj := range strs(brief.Val("objects")) {
		if t := tokenize(obj); keepToken(t) {
			out.add(t)
		}
	}
	return out
}

type candidate struct {
	threadID, title, day string
	brief                *jsonx.Object
	tokens               *tokenSet
}

// isFiledUnderProject: a workspace that is neither a session scratch dir
// nor a temporary one.
func isFiledUnderProject(ctx context.Context, db *sql.DB, workspaceID any) (bool, error) {
	id, _ := workspaceID.(string)
	if id == "" {
		return false, nil
	}
	var session, temp sql.NullInt64
	err := db.QueryRowContext(ctx, `SELECT is_session, is_temporary FROM workspaces WHERE id = ?`, id).Scan(&session, &temp)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return session.Int64 == 0 && temp.Int64 == 0, nil
}

// candidateOf is a thread and its stored brief as the line sees them; nil
// when the thread is out (gone, incognito, filed) or the brief names nothing.
func (s *Service) candidateOf(ctx context.Context, db *sql.DB, t *jsonx.Object, rawBrief string) (*candidate, error) {
	if t == nil || jsonx.Truthy(t.Val("isIncognito")) {
		return nil, nil
	}
	if filed, err := isFiledUnderProject(ctx, db, t.Val("workspaceId")); err != nil || filed {
		return nil, err
	}
	b, err := parseBrief(rawBrief)
	if err != nil || b == nil {
		return nil, nil // a brief Go cannot read is left out
	}
	brief := b.(*jsonx.Object)
	tokens := objectTokens(brief)
	if len(tokens.order) == 0 {
		return nil, nil
	}
	created, _ := t.Val("createdAt").(string)
	id, _ := t.Val("id").(string)
	return &candidate{threadID: id, title: jsonx.ToString(t.Val("title")), day: lossy(created, 10), brief: brief, tokens: tokens}, nil
}

func (s *Service) loadCandidates(ctx context.Context, db *sql.DB) ([]*candidate, error) {
	rows, err := db.QueryContext(ctx, `SELECT thread_id, brief FROM thread_briefs ORDER BY updated_at DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	type pair struct{ id, brief string }
	var all []pair
	for rows.Next() {
		var id, brief sql.NullString
		if err := rows.Scan(&id, &brief); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, pair{id.String, brief.String})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []*candidate
	for _, p := range all {
		t, err := s.Brief.ThreadRow(ctx, p.id)
		if err != nil {
			return nil, err
		}
		c, err := s.candidateOf(ctx, db, t, p.brief)
		if err != nil {
			return nil, err
		}
		if c != nil {
			out = append(out, c)
		}
	}
	return out, nil
}

func findCluster(seed *candidate, pool []*candidate, threads, spread float64) []*candidate {
	var best []*candidate
	for _, token := range seed.tokens.order {
		members := []*candidate{seed}
		for _, c := range pool {
			if c.threadID != seed.threadID && c.tokens.has[token] {
				members = append(members, c)
			}
		}
		if float64(len(members)) < threads {
			continue
		}
		days := map[string]bool{}
		for _, m := range members {
			days[m.day] = true
		}
		if float64(len(days)) < spread {
			continue
		}
		if best == nil || len(members) > len(best) {
			best = members
		}
	}
	return best
}

// ---- prompts --------------------------------------------------------------

var createSystem = strings.Join([]string{
	"You are given several separate conversations a user had with an AI assistant. Decide ONE thing: are they the same concrete undertaking — one goal or problem the user keeps pushing forward — or merely related topics?",
	"",
	"Return ONLY a JSON object, no prose, no code fence:",
	`{"sameThing": true|false, "members": [1,2,...], "name": "...", "brief": "...", "focus": "...", "reason": "..."}`,
	"",
	"sameThing is false — and that is the common, correct answer — when the conversations merely share a subject area, a tool, a technology or a vocabulary. Shared words are not a shared goal. Two conversations that both mention the same system but pursue unrelated ends are NOT one project.",
	`sameThing is true only when a reader would say "these are all part of the same effort", and that effort is concrete enough to name.`,
	"",
	"members: the 1-based numbers of the conversations that actually belong to that effort. Leave out the ones that only looked related. If fewer than three remain, prefer sameThing:false.",
	"name: a short project name, in the language the user writes in. No generic labels.",
	"brief: what this project IS, two or three sentences, specific about the goal.",
	"focus: where the work currently stands, one line, based on the most recent conversation.",
	"reason: one line the user will read, saying what these conversations have in common. Be concrete; name the shared goal, not the shared keyword.",
}, "\n")

var linkSystem = strings.Join([]string{
	"You are given a description of an existing project, and one conversation the user had with an AI assistant. Decide ONE thing: is this conversation part of that project?",
	"",
	"Return ONLY a JSON object, no prose, no code fence:",
	`{"belongs": true|false, "reason": "..."}`,
	"",
	"belongs is false when the conversation merely mentions the same system, tool or vocabulary. Shared words are not shared work. Say true only when the conversation is plainly a piece of that project's effort.",
	"reason: one line the user will read, naming the concrete overlap.",
}, "\n")

var reviseSystem = strings.Join([]string{
	"You drafted a project card from several of a user's conversations. The user is now correcting you. Apply their correction faithfully.",
	"",
	"Return ONLY a JSON object, no prose, no code fence:",
	`{"name": "...", "brief": "...", "focus": "...", "drop": [thread numbers to remove], "reason": "..."}`,
	"",
	"The user is the authority on what this project is. If they say two conversations are not the same thing, drop the ones they mean. If they say the understanding is off or a goal is missing, rewrite brief and focus to match what they said — do not defend the previous wording.",
	"Keep the language the user writes in. Return the FULL revised text, not a diff.",
	"drop: 1-based numbers of conversations to remove; empty array when none.",
}, "\n")

func renderCandidate(c *candidate, index int) string {
	b := c.brief
	lines := []string{fmt.Sprintf("### Conversation %d: %s", index, c.title), "date: " + c.day, "topic: " + sval(b, "topic")}
	if g := sval(b, "goal"); g != "" {
		lines = append(lines, "goal: "+g)
	}
	if objs := strs(b.Val("objects")); len(objs) > 0 {
		lines = append(lines, "things named: "+strings.Join(objs, ", "))
	}
	if cs := strs(b.Val("conclusions")); len(cs) > 0 {
		lines = append(lines, "settled:\n"+bullets(cs))
	}
	return strings.Join(lines, "\n")
}

// jsonFence is parseJsonObject's fence strip (no trim, unlike parseBrief).
var jsonFence = lazyre.New("^```(?:json)?[" + jsSpace + "]*|[" + jsSpace + "]*```$")

// parseJSONObject is projects.ts's parseJsonObject: nil for no object;
// ErrDefer for a lone surrogate. A JSON array or scalar in braces cannot
// happen: {…} is an object or a parse error.
func parseJSONObject(raw string) (*jsonx.Object, error) {
	if raw == "" {
		return nil, nil
	}
	m := braces.FindString(jsonFence.ReplaceAllString(raw, ""))
	if m == "" {
		return nil, nil
	}
	v, ok, err := parseJS(m)
	if err != nil || !ok {
		return nil, err
	}
	o, _ := jsonx.AsObject(v)
	return o, nil
}

// ---- suggestions ----------------------------------------------------------

func signatureOf(kind string, ids []string, workspaceID string) string {
	if kind == "link" {
		return "link:" + workspaceID + ":" + ids[0]
	}
	sorted := append([]string(nil), ids...)
	sort.Slice(sorted, func(i, j int) bool { return jsLess(sorted[i], sorted[j]) })
	return "create:" + strings.Join(sorted, ",")
}

// jsLess is Array.prototype.sort's default order: UTF-16 code units.
func jsLess(a, b string) bool {
	ua, ub := utf16.Encode([]rune(a)), utf16.Encode([]rune(b))
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			return ua[i] < ub[i]
		}
	}
	return len(ua) < len(ub)
}

func alreadyAnswered(ctx context.Context, db *sql.DB, signature string) (bool, error) {
	var one int
	err := db.QueryRowContext(ctx, `SELECT 1 FROM project_suggestions WHERE signature = ? LIMIT 1`, signature).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

func anyList(ids []string) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}

func newSuggestion(kind string, workspaceID any, ids []string, draft *jsonx.Object, reason, status string) *jsonx.Object {
	now := nowISO()
	o := jsonx.NewObject()
	o.Set("id", randomUUID())
	o.Set("kind", kind)
	o.Set("workspaceId", workspaceID)
	o.Set("threadIds", anyList(ids))
	o.Set("draft", draft)
	o.Set("reason", reason)
	o.Set("status", status)
	o.Set("createdAt", now)
	o.Set("updatedAt", now)
	return o
}

func draftOf(name, brief, focus string, threads []any, conclusions []any, location string) *jsonx.Object {
	d := jsonx.NewObject()
	d.Set("name", name)
	d.Set("brief", brief)
	d.Set("focus", focus)
	d.Set("threads", threads)
	d.Set("conclusions", conclusions)
	d.Set("location", location)
	return d
}

func recordRejection(ctx context.Context, db *sql.DB, kind string, ids []string, workspaceID any, reason string) error {
	ws, _ := workspaceID.(string)
	sug := newSuggestion(kind, workspaceID, ids, draftOf("", "", "", []any{}, []any{}, ""), reason, "rejected")
	return persist(ctx, db, sug, signatureOf(kind, ids, ws))
}

func draftThread(c *candidate) *jsonx.Object {
	t := jsonx.NewObject()
	t.Set("id", c.threadID)
	t.Set("title", c.title)
	t.Set("topic", sval(c.brief, "topic"))
	return t
}

// evaluateProjectAffinity is projects.ts's: link first, then create.
func (s *Service) evaluateProjectAffinity(ctx context.Context, threadID string) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	cfg, err := storedConfig(ctx, db)
	if err != nil {
		return err
	}
	if cfg.Val("enabled") != true || cfg.Val("projectSuggestions") != true {
		return nil
	}
	t, err := s.Brief.ThreadRow(ctx, threadID)
	if err != nil {
		return err
	}
	var raw sql.NullString
	err = db.QueryRowContext(ctx, `SELECT brief FROM thread_briefs WHERE thread_id = ?`, threadID).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	self, err := s.candidateOf(ctx, db, t, raw.String)
	if err != nil || self == nil {
		return err
	}
	self.threadID = threadID
	if linked, err := s.tryLink(ctx, db, self); err != nil || linked {
		return err
	}
	pool, err := s.loadCandidates(ctx, db)
	if err != nil {
		return err
	}
	cl, _ := jsonx.AsObject(cfg.Val("cluster"))
	threads, spread := num(cl.Val("threads")), num(cl.Val("spread"))
	cluster := findCluster(self, pool, threads, spread)
	if cluster == nil {
		return nil
	}
	return s.tryCreate(ctx, db, cluster, threads)
}

func (s *Service) tryLink(ctx context.Context, db *sql.DB, self *candidate) (bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, name, path, is_temporary, is_worktree, is_session, project_card FROM workspaces
		WHERE (is_worktree = 0 OR is_worktree IS NULL) AND show_in_list = 1 AND archived_at IS NULL ORDER BY created_at DESC`)
	if err != nil {
		return false, err
	}
	type ws struct {
		id, name, path string
		temp, wt, sess bool
		card           sql.NullString
	}
	var list []ws
	for rows.Next() {
		var w ws
		var temp, wt, sess sql.NullInt64
		if err := rows.Scan(&w.id, &w.name, &w.path, &temp, &wt, &sess, &w.card); err != nil {
			rows.Close()
			return false, err
		}
		w.temp, w.wt, w.sess = temp.Int64 != 0, wt.Int64 != 0, sess.Int64 != 0
		list = append(list, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, w := range list {
		if w.temp || w.wt || w.sess || w.card.String == "" {
			continue
		}
		v, ok, _ := parseJS(w.card.String)
		card, isObj := jsonx.AsObject(v)
		if !ok || !isObj {
			continue
		}
		brief, _ := card.Val("brief").(string)
		if brief == "" {
			continue // an unwritten card gives the model nothing to judge
		}
		focus, _ := card.Val("focus").(string)
		cardTokens := map[string]bool{}
		for _, part := range cardSplit.Split(w.name+" "+brief+" "+focus, -1) {
			if t := tokenize(part); keepToken(t) {
				cardTokens[t] = true
			}
		}
		shared := false
		for _, t := range self.tokens.order {
			if cardTokens[t] {
				shared = true
				break
			}
		}
		if !shared {
			continue
		}
		ids := []string{self.threadID}
		signature := signatureOf("link", ids, w.id)
		if done, err := alreadyAnswered(ctx, db, signature); err != nil || done {
			if err != nil {
				return false, err
			}
			continue
		}
		parts := []string{"### Project: " + w.name, brief}
		if focus != "" {
			parts = append(parts, "Currently: "+focus)
		}
		parts = append(parts, renderCandidate(self, 1)) // '' entries are filtered out
		out, ok, err := s.Brief.SmallText(ctx, linkSystem, strings.Join(parts, "\n"))
		if err != nil {
			return false, err
		}
		if !ok {
			continue
		}
		parsed, err := parseJSONObject(out)
		if err != nil || parsed == nil {
			continue
		}
		reason := strBg(parsed.Val("reason"), 400)
		if parsed.Val("belongs") != true {
			if err := recordRejection(ctx, db, "link", ids, w.id, reason); err != nil {
				return false, err
			}
			continue
		}
		d := draftOf(w.name, brief, focus, []any{draftThread(self)}, strsAny(self.brief.Val("conclusions")), w.path)
		d.Set("workspaceName", w.name)
		sug := newSuggestion("link", w.id, ids, d, reason, "open")
		if err := persist(ctx, db, sug, signature); err != nil {
			return false, err
		}
		s.sync(ctx, "project_suggestion", sug)
		return true, nil
	}
	return false, nil
}

func strsAny(v any) []any { return anyList(strs(v)) }

func (s *Service) tryCreate(ctx context.Context, db *sql.DB, cluster []*candidate, minThreads float64) error {
	ids := make([]string, len(cluster))
	prompts := make([]string, len(cluster))
	for i, c := range cluster {
		ids[i] = c.threadID
		prompts[i] = renderCandidate(c, i+1)
	}
	signature := signatureOf("create", ids, "")
	if done, err := alreadyAnswered(ctx, db, signature); err != nil || done {
		return err
	}
	out, ok, err := s.Brief.SmallText(ctx, createSystem, strings.Join(prompts, "\n\n"))
	if err != nil || !ok {
		return err
	}
	parsed, err := parseJSONObject(out)
	if err != nil || parsed == nil {
		return err
	}
	reason := strBg(parsed.Val("reason"), 400)
	members := cluster
	if arr, isArr := parsed.Val("members").([]any); isArr {
		members = nil
		for _, n := range arr {
			if f := jsRound(jsonx.ToNumber(n)) - 1; f >= 0 && f < float64(len(cluster)) {
				members = append(members, cluster[int(f)])
			}
		}
	}
	var unique []*candidate
	seen := map[string]bool{}
	for _, m := range members {
		if !seen[m.threadID] {
			seen[m.threadID] = true
			unique = append(unique, m)
		}
	}
	name := strBg(parsed.Val("name"), 120)
	if parsed.Val("sameThing") != true || float64(len(unique)) < minThreads || name == "" {
		return recordRejection(ctx, db, "create", ids, nil, reason)
	}
	if len(unique) != len(cluster) {
		if err := recordRejection(ctx, db, "create", ids, nil, reason); err != nil {
			return err
		}
	}
	memberIDs := make([]string, len(unique))
	threads := make([]any, len(unique))
	for i, c := range unique {
		memberIDs[i] = c.threadID
		threads[i] = draftThread(c)
	}
	memberSignature := signatureOf("create", memberIDs, "")
	if len(unique) != len(cluster) {
		if done, err := alreadyAnswered(ctx, db, memberSignature); err != nil || done {
			return err
		}
	}
	conclusions := []any{}
	have := map[string]bool{}
	for _, c := range unique {
		for _, line := range strs(c.brief.Val("conclusions")) {
			if len(conclusions) < 12 && !have[line] {
				have[line] = true
				conclusions = append(conclusions, line)
			}
		}
	}
	location, err := s.defaultProjectLocation(ctx, db, name)
	if err != nil {
		return err
	}
	d := draftOf(name, strBg(parsed.Val("brief"), 2000), strBg(parsed.Val("focus"), 500), threads, conclusions, location)
	sug := newSuggestion("create", nil, memberIDs, d, reason, "open")
	if err := persist(ctx, db, sug, memberSignature); err != nil {
		return err
	}
	s.sync(ctx, "project_suggestion", sug)
	return nil
}

// ---- default location -----------------------------------------------------

var (
	jsSpaces   = lazyre.New(`[` + jsSpace + `]+`)
	fsIllegal  = lazyre.New(`[\\/:*?"<>|]+`)
	dashes     = lazyre.New(`-+`)
	edgeDashes = lazyre.New(`^-+|-+$`)
	tailDashes = lazyre.New(`-+$`)
)

// slugifySessionName is database-sqlite.ts's.
func slugifySessionName(hint string) string {
	raw := jsTrim(jsSpaces.ReplaceAllString(hint, " "))
	slug := fsIllegal.ReplaceAllString(raw, " ")
	slug = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, slug)
	slug = jsSpaces.ReplaceAllString(slug, "-")
	slug = dashes.ReplaceAllString(slug, "-")
	slug = strings.ToLower(edgeDashes.ReplaceAllString(slug, ""))
	if cps := []rune(slug); len(cps) > 40 {
		slug = tailDashes.ReplaceAllString(string(cps[:40]), "")
	}
	return slug
}

// workspaceRoot is getSessionWorkspaceRoot.
func (s *Service) workspaceRoot(ctx context.Context, db *sql.DB) (string, error) {
	home := os.UserHomeDir
	if s.Brief.Home != nil {
		home = s.Brief.Home
	}
	h, err := home()
	if err != nil {
		return "", err
	}
	var raw sql.NullString
	err = db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw)
	if err != nil && err != sql.ErrNoRows {
		return "", err
	}
	if raw.Valid {
		v, ok, _ := parseJS(raw.String)
		if ok {
			g, _ := field(v, "general")
			custom, _ := field(g, "sessionWorkspaceRoot")
			if c, isStr := custom.(string); isStr && jsTrim(c) != "" {
				c = jsTrim(c)
				if c == "~" || strings.HasPrefix(c, "~/") || strings.HasPrefix(c, `~\`) {
					c = h + c[1:]
				}
				return c, nil
			}
		}
	}
	return filepath.Join(h, "Documents", "Alma"), nil
}

func (s *Service) defaultProjectLocation(ctx context.Context, db *sql.DB, name string) (string, error) {
	root, err := s.workspaceRoot(ctx, db)
	if err != nil {
		return "", err
	}
	slug := slugifySessionName(name)
	if slug == "" {
		slug = "project"
	}
	candidate := filepath.Join(root, slug)
	for n := 2; n < 50; n++ {
		if _, err := os.Stat(candidate); err != nil {
			break
		}
		candidate = filepath.Join(root, fmt.Sprintf("%s-%d", slug, n))
	}
	return candidate, nil
}

// ---- POST /api/project-suggestions/:id/revise -----------------------------

func (s *Service) revise(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	db, err := s.suggestionWrites()
	if err != nil {
		return err
	}
	in, ok := reqBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	feedback := ""
	if f, isStr := in.Val("feedback").(string); isStr {
		feedback = jsTrim(f)
	}
	if feedback == "" {
		httpx.Error(w, r, 400, "feedback is required")
		return nil
	}
	fb2000, ok1 := jsSlice(feedback, 2000)
	fb500, ok2 := jsSlice(feedback, 500)
	if !ok1 || !ok2 {
		return httpx.ErrDefer
	}
	ctx := r.Context()
	conflict := func() error {
		httpx.Error(w, r, 409, "could not revise this suggestion")
		return nil
	}
	st, err := loadSuggestion(ctx, db, router.Param(r, "id"))
	if err != nil {
		return err
	}
	if st == nil || st.status != "open" {
		return conflict()
	}
	sug := st.sug
	draft, isObj := jsonx.AsObject(sug.Val("draft"))
	if !isObj {
		return httpx.ErrDefer
	}
	dstr := func(k string) (string, bool) { v, ok := draft.Val(k).(string); return v, ok }
	dName, okN := dstr("name")
	dBrief, okB := dstr("brief")
	dFocus, okF := dstr("focus")
	threads, okT := draft.Val("threads").([]any)
	if !okN || !okB || !okF || !okT {
		return httpx.ErrDefer // template coercion, or a .map that throws
	}
	lines := []string{"### Current draft", "name: " + dName, "brief: " + dBrief, "focus: " + dFocus, "", "### Conversations in the draft"}
	for i, t := range threads {
		to, isObj := jsonx.AsObject(t)
		if !isObj {
			return httpx.ErrDefer
		}
		title, ok1 := to.Val("title").(string)
		topic, ok2 := to.Val("topic").(string)
		if !ok1 || !ok2 {
			return httpx.ErrDefer
		}
		lines = append(lines, fmt.Sprintf("%d. %s — %s", i+1, title, topic))
	}
	var revisions []any
	switch rv := draft.Val("revisions").(type) {
	case nil:
	case []any:
		revisions = rv
	default:
		return httpx.ErrDefer
	}
	lines = append(lines, "", "### The user says", fb2000)

	out, ok, err := s.Brief.SmallText(ctx, reviseSystem, strings.Join(lines, "\n"))
	if err != nil || !ok {
		return conflict()
	}
	parsed, err := parseJSONObject(out)
	if err != nil {
		return err
	}
	if parsed == nil {
		return conflict()
	}
	drop := map[int]bool{}
	if arr, isArr := parsed.Val("drop").([]any); isArr {
		for _, n := range arr {
			f := jsRound(jsonx.ToNumber(n)) - 1
			if f >= 0 && f < float64(len(threads)) { // NaN fails both
				drop[int(f)] = true
			}
		}
	}
	var kept []any
	for i, t := range threads {
		if !drop[i] {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		kept = threads
	}
	name, ok1 := str(parsed.Val("name"), 120)
	brief, ok2 := str(parsed.Val("brief"), 2000)
	focus, ok3 := str(parsed.Val("focus"), 500)
	reason, ok4 := str(parsed.Val("reason"), 400)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return httpx.ErrDefer
	}
	changed := len(kept) != len(threads) || (name != "" && name != dName) || (brief != "" && brief != dBrief) || (focus != "" && focus != dFocus)
	if !changed {
		return conflict()
	}
	or := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	nd := draft.Clone()
	nd.Set("name", or(name, dName))
	nd.Set("brief", or(brief, dBrief))
	nd.Set("focus", or(focus, dFocus))
	nd.Set("threads", kept)
	rec := jsonx.NewObject()
	rec.Set("at", nowISO())
	rec.Set("feedback", fb500)
	revs := append(append([]any{}, revisions...), rec)
	if len(revs) > 10 {
		revs = revs[len(revs)-10:]
	}
	nd.Set("revisions", revs)
	if sug.Val("kind") == "create" && nd.Val("name") != dName {
		loc, err := s.defaultProjectLocation(ctx, db, nd.Val("name").(string))
		if err != nil {
			return err
		}
		nd.Set("location", loc)
	}
	ids := make([]any, len(kept))
	for i, t := range kept {
		to, _ := jsonx.AsObject(t)
		ids[i] = to.Val("id")
	}
	revised := sug.Clone()
	revised.Set("threadIds", ids)
	revised.Set("draft", nd)
	revised.Set("reason", or(reason, jsonx.ToString(sug.Val("reason"))))
	revised.Set("updatedAt", nowISO())
	if err := persist(ctx, db, revised, st.signature); err != nil {
		httpx.Error(w, r, 500, err.Error())
		return nil
	}
	s.sync(ctx, "project_suggestion_updated", revised)
	httpx.JSON(w, r, 200, revised)
	return nil
}
