package memories

// POST /api/memories/search (electron/server.ts searchMemories,
// rewriteQueryForMemorySearch; memory-service.ts searchMemories).
//
// The order is Node's: readiness, the query, getEmbeddingProvider (a probe
// through Embed), the optional LLM rewrite, the embedding, then the vector
// search and the access-count writes in one transaction. Everything that
// could defer is decided before the rewrite sends a request, so Node never
// runs a second rewrite for a request Go already rewrote, except when the
// embedding itself turns out to be Node's (a bridge error, an unusual
// vector).
//
// Scores come from sqlitevec.CosineFunc, which matches the native
// vec_distance_cosine Node loads bit for bit, so the threshold edge, the
// order of near ties and the rows whose access counts move are Node's.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/sqlitevec"
	"github.com/yetone/alma/server-go/internal/store"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// Rewriter is rewriteQueryForMemorySearch: the rewritten query, or the
// original one wherever Node falls back to it. httpx.ErrDefer means Node
// must decide, and nothing was sent.
type Rewriter func(ctx context.Context, query string) (string, error)

// rewriteInstructions is rewriteQueryForMemorySearch's instructions, verbatim.
const rewriteInstructions = `You are a query optimizer for semantic memory search. Turn the user's message into the words the wanted memory would be written in.

## Key Rules
1. Write in the language of the user's message. Memories are kept in the language they were said in, so never translate
2. Think: what stored facts would answer this question?
3. Memories are stored like: "User's name is John", "用户在用 Go 重写支付服务", "The team chose PostgreSQL over MongoDB on 2026-03-02"
4. Keep names, project names, file names, code identifiers, versions, error messages, numbers and dates exactly as written
5. Keep a time range as it was said: "最近一周" stays "最近一周", it is not "this week". Never add a time the message doesn't have
6. Only a broad question about the user as a person lists several attributes. Any other message keeps its own subject, with nothing narrowed and nothing added

## Examples

"我叫什么" → "用户的名字是"
"What's my job?" → "User works as occupation job"
"介绍一下我" → "用户的名字是，用户的工作是，用户喜欢，用户住在"
"What do you know about me?" → "User's name, User works, User lives, User likes, User prefers"
"最近一周我在做什么研发项目" → "用户最近一周在做的研发项目，研发进展"
"2026年3月2日至6日 支付服务进展" → "2026年3月2日至6日 支付服务进展"
"Why did we drop MongoDB?" → "decision to drop MongoDB, reason, what replaced it"
"上次那个 ERR_CONN_RESET 是怎么解决的" → "ERR_CONN_RESET 的原因和解决办法"
"What's left on parser-v2 since last month?" → "parser-v2 remaining work since last month"
"Help me with React" → "User React programming frontend"

## Output
One line, in the language of the user's message. Match the storage format. No quotes around output.`

// QueryRewriter builds the Rewriter on the memory tool model
// (getMemoryToolModel) and toolgen (getAIModelByProviderId + generateText).
//
// A model set on ctx by WithRewriteModel (retrieveMemoriesForContext's
// pre-resolved toolModelOverride) is used instead of getMemoryToolModel.
func QueryRewriter(db func() *sql.DB, gen *toolgen.Service) Rewriter {
	return func(ctx context.Context, query string) (string, error) {
		d := db()
		if d == nil || gen == nil {
			return "", httpx.ErrDefer
		}
		var model any
		if m, _ := ctx.Value(rewriteModelKey{}).(string); m != "" {
			model = m
		} else {
			res, err := toolmodel.Resolve(d, true)
			if err != nil {
				return "", httpx.ErrDefer
			}
			model = res.Val("model")
		}
		if !jsonx.Truthy(model) {
			return query, nil
		}
		s, ok := model.(string)
		if !ok {
			return "", httpx.ErrDefer // parseModelString on a non-string throws, or not
		}
		providerID, modelID, ok := embeddings.ParseModelString(s)
		if !ok {
			return query, nil
		}
		text, ok, err := gen.Text(ctx, providerID, modelID, rewriteInstructions, query, toolgen.Usage{MinReasoning: true})
		if errors.Is(err, toolgen.ErrNode) {
			return "", httpx.ErrDefer
		}
		if err != nil {
			log.Printf("[Memory] Query rewriting failed: %v", err)
			return query, nil
		}
		if !ok {
			return query, nil
		}
		if t := jsonx.TrimJS(text); t != "" {
			return t, nil
		}
		return query, nil
	}
}

type rewriteModelKey struct{}

// WithRewriteModel makes the Rewriter on ctx use model (a "provider:model"
// string; "" keeps getMemoryToolModel).
func WithRewriteModel(ctx context.Context, model string) context.Context {
	return context.WithValue(ctx, rewriteModelKey{}, model)
}

// searchOpts is MemorySearchOptions after Node's `|| default`s.
type searchOpts struct {
	limit     int64
	threshold float64
	threadID  string // "" = no filter
	tags      []string
	userIDs   []string // options.userIds: these users' memories and the global ones
	// botScoped keeps to one agent's memories: botID's (metadata.botId),
	// or with botID "" the default agent's (no botId).
	botScoped bool
	botID     string
	// project is the turn's project (project.go): its memories rank first,
	// another project's lower, and both are labelled.
	project memProject
	// onlyProject keeps to one project's memories (an id or a name).
	onlyProject string
	// skipActivity leaves out what screen activity taught (activitymem.go).
	skipActivity bool
	// onlyActivity keeps to it (activityBeside).
	onlyActivity bool
	// ownOnly leaves out the memories of no user too: with userIDs, those a
	// channel user may change (extract.go's guest).
	ownOnly bool
}

// hides is the SQL condition for the memories userIDs and ownOnly leave out,
// "" when they leave out none.
func (o searchOpts) hides() (string, []any) {
	if len(o.userIDs) == 0 {
		return "", nil
	}
	args := make([]any, len(o.userIDs))
	for i, id := range o.userIDs {
		args[i] = id
	}
	others := `COALESCE("user_id", '') NOT IN (` + strings.Repeat("?, ", len(args)-1) + "?"
	if o.ownOnly {
		return others + ")", args
	}
	return others + ", '')", args
}

// memoryBotID is the bot a memory belongs to: metadata.botId, "" for the
// default Alma agent's.
func memoryBotID(m *jsonx.Object) string {
	meta, ok := jsonx.AsObject(m.Val("metadata"))
	if !ok || meta == nil {
		return ""
	}
	id, _ := meta.Val("botId").(string)
	if id == "alma" {
		return ""
	}
	return id
}

// parseSearchOpts reads limit, threshold, threadId and tags the way
// searchMemories uses them; ok=false for the inputs Go leaves to Node.
func parseSearchOpts(in *jsonx.Object) (o searchOpts, ok bool) {
	o.limit = 10
	if v := in.Val("limit"); jsonx.Truthy(v) {
		f, isNum := v.(float64)
		// LIMIT binds the JS number: a fraction is SQLite's datatype mismatch.
		if !isNum || f != math.Trunc(f) || math.Abs(f) > 1<<53 {
			return o, false
		}
		o.limit = int64(f)
	}
	if v := in.Val("threshold"); jsonx.Truthy(v) {
		f, isNum := v.(float64)
		if !isNum {
			return o, false
		}
		o.threshold = f
	}
	if v := in.Val("threadId"); jsonx.Truthy(v) {
		s, isStr := v.(string)
		if !isStr {
			return o, false
		}
		o.threadID = s
	}
	switch v := in.Val("tags").(type) {
	case nil:
	case []any:
		for _, t := range v {
			s, isStr := t.(string)
			if !isStr {
				return o, false
			}
			o.tags = append(o.tags, s)
		}
	default:
		// `tags.length > 0` then `.some` on a non-array: Node's own answer.
		if jsonx.Truthy(v) {
			return o, false
		}
	}
	return o, true
}

// shouldRewrite is `rewriteQuery ?? getMemorySettings().queryRewriting`.
func shouldRewrite(db *sql.DB, v any) (bool, error) {
	if v != nil {
		return jsonx.Truthy(v), nil
	}
	set, err := toolmodel.Setting(db, "memory", "queryRewriting")
	if err != nil {
		return false, httpx.ErrDefer
	}
	if set == nil {
		return true, nil
	}
	return jsonx.Truthy(set), nil
}

// queryVector is sqlite-vec's JSON parse of JSON.stringify(embedding):
// strtod, then a cast to f32. Values strtod reports as out of range, and
// ones that overflow f32, are Node's.
func queryVector(text string) ([]float32, bool) {
	v, err := jsonx.Parse([]byte(text))
	if err != nil {
		return nil, false
	}
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return nil, false
	}
	out := make([]float32, len(arr))
	for i, e := range arr {
		f, ok := e.(float64)
		if !ok || math.IsInf(f, 0) || math.IsNaN(f) || math.Abs(f) > math.MaxFloat32 {
			return nil, false
		}
		if f != 0 && math.Abs(f) < 0x1p-1022 {
			return nil, false // ERANGE on underflow
		}
		out[i] = float32(f)
	}
	return out, true
}

type scored struct {
	id    string
	score float64
}

// errDimMismatch is vec_distance_cosine's error when the stored vectors and
// the query differ in length: better-sqlite3 throws it, Node answers 500.
type errDimMismatch struct{ stored, query int }

func (e *errDimMismatch) Error() string {
	return fmt.Sprintf("Vector dimension mistmatch. First vector has %d dimensions, while the second has %d dimensions.", e.stored, e.query)
}

// searchTx is memoryService.searchMemories inside tx.
func searchTx(db *sql.DB, tx *sql.Tx, vec []float32, o searchOpts) ([]any, error) {
	if err := ensureVectorTableDimensions(tx, len(vec)); err != nil {
		return nil, err
	}
	var stored []byte
	err := tx.QueryRow(`SELECT embedding FROM memory_embeddings LIMIT 1`).Scan(&stored)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil && len(stored) != 4*len(vec) {
		if len(stored)%4 != 0 {
			return nil, errDefer
		}
		return nil, &errDimMismatch{stored: len(stored) / 4, query: len(vec)}
	}
	fetch := o.limit
	narrowed := o.botScoped || o.byProject()
	if narrowed && fetch > 0 {
		// Other agents' memories are dropped below, or other projects'
		// ranked down: look further.
		fetch *= 4
	}
	// As many more as could be left out, so the rest still fill the limit.
	want := fetch
	var drop func(scored) bool
	if o.onlyActivity {
		only, err := activityMemoryIDs(tx)
		if err != nil {
			return nil, err
		}
		if len(only) == 0 {
			return []any{}, nil
		}
		// Any of the rest may come before them.
		fetch = math.MaxInt64
		drop = func(h scored) bool { return !only[h.id] }
	} else {
		left := map[string]bool{}
		if o.skipActivity {
			if left, err = activityMemoryIDs(tx); err != nil {
				return nil, err
			}
		}
		// Nor may other people's memories use up the limit, or a busy group
		// would leave a chat with nothing of its own.
		if cond, args := o.hides(); cond != "" {
			if err := memoryIDs(tx, left, cond, args...); err != nil {
				return nil, err
			}
		}
		if fetch > 0 {
			fetch += int64(len(left))
		}
		if len(left) > 0 {
			drop = func(h scored) bool { return left[h.id] }
		}
	}
	hits, cacheOK := searchCachedEmbeddings(db, tx, vec, o.threshold, fetch)
	if !cacheOK {
		rows, err := tx.Query(`
            SELECT
                memory_id,
                1 - `+sqlitevec.CosineFunc+`(embedding, ?) as score
            FROM memory_embeddings
            WHERE score >= ?
            ORDER BY score DESC
            LIMIT ?
        `, sqlitevec.Blob(vec), o.threshold, fetch)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var h scored
			if err := rows.Scan(&h.id, &h.score); err != nil {
				rows.Close()
				return nil, err
			}
			hits = append(hits, h)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	if drop != nil {
		hits = slices.DeleteFunc(slices.Clone(hits), drop)
		if want > 0 && int64(len(hits)) > want {
			hits = hits[:want]
		}
	}
	limit := int64(0)
	if narrowed {
		limit = o.limit // the further look, taken back
	}
	return resultsTx(tx, hits, o, limit)
}

// byProject: the search ranks by project, or keeps to one.
func (o searchOpts) byProject() bool { return o.project.id != "" || o.onlyProject != "" }

// resultsTx is the memories behind hits: those o lets through, best first,
// at most limit of them (0 = all), each counted as accessed.
func resultsTx(tx *sql.Tx, hits []scored, o searchOpts, limit int64) ([]any, error) {
	if len(hits) == 0 {
		return []any{}, nil
	}
	var ranker *projectRanker
	if o.byProject() {
		ranker = &projectRanker{q: tx, byThrd: map[string]memProject{}, current: o.project}
	}
	scores := make(map[string]float64, len(hits))
	marks := make([]string, len(hits))
	args := make([]any, len(hits))
	for i, h := range hits {
		scores[h.id] = h.score
		marks[i] = "?"
		args[i] = h.id
	}
	all, err := memoriesTable.All(tx, `WHERE "memories"."id" IN (`+strings.Join(marks, ", ")+`)`, args...)
	if err != nil {
		return nil, err
	}
	results := make([]*jsonx.Object, 0, len(all))
	ranks := map[*jsonx.Object]float64{}
	for _, r := range all {
		m := r.(*jsonx.Object)
		if o.threadID != "" {
			if t, _ := m.Val("threadId").(string); t != o.threadID {
				continue
			}
		}
		if len(o.userIDs) > 0 {
			if u, _ := m.Val("userId").(string); (u != "" || o.ownOnly) && !slices.Contains(o.userIDs, u) {
				continue
			}
		}
		if o.botScoped && memoryBotID(m) != o.botID {
			continue
		}
		if len(o.tags) > 0 {
			meta, ok := jsonx.AsObject(m.Val("metadata"))
			if !ok {
				return nil, errDefer // `.tags` of null, or of an array
			}
			var have []any
			switch t := meta.Val("tags").(type) {
			case []any:
				have = t
			default:
				if jsonx.Truthy(t) {
					return nil, errDefer // String#includes, or a TypeError
				}
			}
			if !slices.ContainsFunc(o.tags, func(tag string) bool {
				return slices.ContainsFunc(have, func(h any) bool { s, ok := h.(string); return ok && s == tag })
			}) {
				continue
			}
		}
		var p memProject
		if ranker != nil {
			p = ranker.of(m)
			if o.onlyProject != "" && p.id != o.onlyProject && !strings.EqualFold(p.name, o.onlyProject) {
				continue
			}
		}
		out := m.Clone()
		score := scores[m.Val("id").(string)]
		out.Set("score", score)
		if ranker != nil && o.project.id != "" && p.id != "" {
			out.Set("projectName", p.name)
			out.Set("projectSame", p.id == o.project.id)
			out.Set("currentProject", o.project.name)
			ranks[out] = score + ranker.adjust(p)
		}
		results = append(results, out)
	}
	rank := func(m *jsonx.Object) float64 {
		if v, ok := ranks[m]; ok {
			return v
		}
		return m.Val("score").(float64)
	}
	slices.SortStableFunc(results, func(a, b *jsonx.Object) int {
		x, y := rank(a), rank(b)
		switch {
		case y > x:
			return 1
		case y < x:
			return -1
		}
		return 0
	})
	if limit > 0 && int64(len(results)) > limit {
		results = results[:limit]
	}
	now := dbrow.Now()
	for _, m := range results {
		meta, ok := jsonx.AsObject(m.Val("metadata"))
		if !ok {
			return nil, errDefer
		}
		count := 0.0
		if c := meta.Val("accessCount"); jsonx.Truthy(c) {
			f, isNum := c.(float64)
			if !isNum {
				return nil, errDefer // `"3" + 1`
			}
			count = f
		}
		next := meta.Clone()
		next.Set("lastAccessedAt", now)
		next.Set("accessCount", count+1)
		if _, err := tx.Exec(`UPDATE "memories" SET "metadata" = ?, "updated_at" = ? WHERE "memories"."id" = ?`,
			string(jsonx.Marshal(next)), now, m.Val("id")); err != nil {
			return nil, err
		}
	}
	out := make([]any, len(results))
	for i, m := range results {
		out[i] = m
	}
	return out, nil
}

// search ports searchMemories.
func (s *Service) search(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	ctx := context.WithoutCancel(r.Context())
	db, err := s.writeDB(ctx)
	if err != nil {
		return err
	}
	if s.Rewrite == nil {
		return httpx.ErrDefer
	}
	in, ok := jsonBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	query, isStr := in.Val("query").(string)
	if !isStr || jsonx.TrimJS(query) == "" {
		httpx.Error(w, r, 400, "Query is required")
		return nil
	}
	opts, ok := parseSearchOpts(in)
	if !ok {
		return httpx.ErrDefer
	}
	if b, isStr := in.Val("botId").(string); isStr && strings.TrimSpace(b) != "" {
		// One agent's memories: a bot's own, or "alma" for the default's.
		opts.botScoped, opts.botID = true, strings.TrimSpace(b)
		if opts.botID == "alma" {
			opts.botID = ""
		}
	}
	// `alma memory search` from a turn: rank by that thread's project;
	// --project keeps to one project.
	if t, isStr := in.Val("contextThreadId").(string); isStr && t != "" {
		opts.project, _ = threadProject(db, t) // none on an error: ranked as before
	}
	if p, isStr := in.Val("projectId").(string); isStr {
		opts.onlyProject = strings.TrimSpace(p)
		// A worktree's id stands for its parent's project.
		if wp, err := workspaceProject(db, opts.onlyProject); err == nil && wp.id != "" {
			opts.onlyProject = wp.id
		}
	}
	probe, err := s.Embed(ctx, nil)
	if err != nil {
		return httpx.ErrDefer
	}
	if probe.NoProvider {
		if !anyMemory(ctx, db) {
			httpx.Error(w, r, 400, noProviderMsg)
			return nil
		}
		// Kept without vectors (words.go): found by their words.
		results, err := s.searchWords(ctx, db, jsonx.TrimJS(query), opts)
		if err != nil {
			return err
		}
		out := jsonx.NewObject()
		out.Set("results", results)
		out.Set("originalQuery", jsonx.TrimJS(query))
		out.Set("byWords", true)
		httpx.JSON(w, r, 200, out)
		return nil
	}
	rewrite, err := shouldRewrite(db, in.Val("rewriteQuery"))
	if err != nil {
		return err
	}
	searchQuery := jsonx.TrimJS(query)
	var rewritten *string
	if rewrite {
		q, err := s.Rewrite(ctx, searchQuery)
		if err != nil {
			return httpx.ErrDefer
		}
		rewritten, searchQuery = &q, q
	}
	emb, err := s.embed(ctx, searchQuery)
	if err != nil {
		return err
	}
	if emb.NoProvider {
		return httpx.ErrDefer
	}
	if emb.Failed {
		out := jsonx.NewObject()
		out.Set("error", "Failed to search memories")
		out.Set("details", emb.Details)
		httpx.JSON(w, r, 500, out)
		return nil
	}
	vec, ok := queryVector(emb.JSON)
	if !ok || len(vec) != emb.Dims {
		return httpx.ErrDefer
	}
	var results []any
	var mismatch *errDimMismatch
	err = writeTx(ctx, db, func(tx *sql.Tx) error {
		err := store.WithScanCache(tx, func() (err error) {
			results, err = searchTx(db, tx, vec, opts)
			return err
		})
		if errors.As(err, &mismatch) {
			return errDefer
		}
		return err
	})
	if mismatch != nil {
		out := jsonx.NewObject()
		out.Set("error", "Failed to search memories")
		out.Set("details", mismatch.Error())
		httpx.JSON(w, r, 500, out)
		return nil
	}
	if err != nil {
		return err
	}
	out := jsonx.NewObject()
	out.Set("results", results)
	out.Set("originalQuery", jsonx.TrimJS(query))
	if rewritten != nil {
		out.Set("rewrittenQuery", *rewritten)
	}
	httpx.JSON(w, r, 200, out)
	return nil
}
