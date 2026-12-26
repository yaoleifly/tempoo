package threadshttp

// GET /api/search/threads: server.ts searchThreads over
// databaseService.searchThreads (database-sqlite.ts), read-only.
//
// The query's tokens go to the same FTS5 MATCH and the title LIKE that Node
// runs, in one read transaction, and the result is built from the rows as
// Node builds it. A query with CJK text is segmented as tokenizeForSearch
// (= tokenizeForIndex) does, by internal/tokenizer's jieba port; it defers
// with ALMA_NODE_SEARCH_CJK=1 (or ALMA_NODE_JIEBA=1). A query or excerpt
// whose JS toLowerCase differs from a per-rune lowercase (İ, Σ) defers.

import (
	"context"
	"database/sql"
	"log"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/botlane"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/tokenizer"
)

// SearchGroup is the kill-switch name of GET /api/search/threads.
const SearchGroup = "search"

// SearchCJKEnv is the kill switch for CJK queries: set to 1, they go to
// Node's jieba-wasm again.
const SearchCJKEnv = "ALMA_NODE_SEARCH_CJK"

func registerSearch(r *router.Registry, s *Service) {
	r.Handle(http.MethodGet, "/api/search/threads", SearchGroup, false, s.search)
}

// cjk is tokenizer.ts CJK_REGEX.
var cjk = lazyre.New(`[\x{4e00}-\x{9fff}\x{3400}-\x{4dbf}\x{3040}-\x{309f}\x{30a0}-\x{30ff}\x{ac00}-\x{d7af}]`)

// jsLower is String.prototype.toLowerCase for text without İ (U+0130,
// which lowercases to two code points) or Σ (U+03A3, context-dependent);
// ok is false for those.
func jsLower(s string) (string, bool) {
	if strings.ContainsAny(s, "İΣ") {
		return "", false
	}
	return strings.Map(unicode.ToLower, s), true
}

// jsParseInt is Number.parseInt(s, 10) (NaN when there is no digit).
func jsParseInt(s string) float64 {
	s = strings.TrimLeftFunc(s, jsonx.IsJSSpace)
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg = s[0] == '-'
		s = s[1:]
	}
	n, digits := 0.0, 0
	for ; digits < len(s) && s[digits] >= '0' && s[digits] <= '9'; digits++ {
		n = n*10 + float64(s[digits]-'0')
	}
	if digits == 0 {
		return math.NaN()
	}
	if neg {
		return -n
	}
	return n
}

// splitJSSpace is s.split(/\s+/).filter(Boolean).
func splitJSSpace(s string) []string {
	return strings.FieldsFunc(s, jsonx.IsJSSpace)
}

// messageText is extractTextFromMessageObject: the text parts joined.
func messageText(m any) string {
	o, ok := jsonx.AsObject(m)
	if !ok {
		return ""
	}
	segs, ok := o.Val("parts").([]any)
	if !ok {
		if segs, ok = o.Val("content").([]any); !ok {
			return ""
		}
	}
	var out []string
	for _, p := range segs {
		po, ok := jsonx.AsObject(p)
		if !ok || po.Val("type") != "text" {
			continue
		}
		if t, ok := po.Val("text").(string); ok && t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, "\n")
}

func indexU16(h, n []uint16) int {
	for i := 0; i+len(n) <= len(h); i++ {
		match := true
		for j := range n {
			if h[i+j] != n[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

// sliceU16 is flat.slice(a, b). A cut through a surrogate pair leaves a
// lone half, which Node's res.json (wellFormedJsonStringify) writes as
// U+FFFD, as utf16.Decode does here.
func sliceU16(u []uint16, a, b int) string {
	return string(utf16.Decode(u[a:b]))
}

// hitSnippet is database-sqlite.ts searchHitSnippet(text, query) (before
// 60, after 140); ok=false defers.
func hitSnippet(text, query string) (string, bool) {
	const before, after = 60, 140
	flat := strings.TrimFunc(strings.Join(splitJSSpaceKeep(text), " "), jsonx.IsJSSpace)
	lower, ok := jsLower(flat)
	if !ok {
		return "", false
	}
	q := jsonx.TrimJS(query)
	terms := append([]string{q}, splitJSSpaceAll(q)...)
	fu := utf16.Encode([]rune(flat))
	lu := utf16.Encode([]rune(lower))
	if len(fu) != len(lu) {
		return "", false
	}
	at := -1
	for _, term := range terms {
		lt, ok := jsLower(term)
		if !ok {
			return "", false
		}
		if lt == "" {
			continue
		}
		if at = indexU16(lu, utf16.Encode([]rune(lt))); at >= 0 {
			break
		}
	}
	if at < 0 {
		if len(fu) > before+after {
			return sliceU16(fu, 0, before+after) + "…", true
		}
		return flat, true
	}
	start := max(0, at-before)
	end := min(len(fu), at+after)
	s := sliceU16(fu, start, end)
	if start > 0 {
		s = "…" + s
	}
	if end < len(fu) {
		s += "…"
	}
	return s, true
}

// splitJSSpaceKeep is text.split(/\s+/) keeping the empty ends, so that
// joining with " " is text.replace(/\s+/g, ' ').
func splitJSSpaceKeep(s string) []string {
	var out []string
	cur := strings.Builder{}
	inSpace := false
	for _, r := range s {
		if jsonx.IsJSSpace(r) {
			if !inSpace {
				out = append(out, cur.String())
				cur.Reset()
				inSpace = true
			}
			continue
		}
		inSpace = false
		cur.WriteRune(r)
	}
	return append(out, cur.String())
}

// splitJSSpaceAll is q.split(/\s+/) (q is trimmed, so no empty ends unless
// q is empty: [""]).
func splitJSSpaceAll(q string) []string {
	if q == "" {
		return []string{""}
	}
	return splitJSSpace(q)
}

type searchResult struct {
	obj        *jsonx.Object
	matchCount int
	updatedMs  int64
}

func (s *Service) search(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	q, ok := query(r)
	if !ok {
		return errDefer
	}
	keyword := jsonx.TrimJS(q["q"])
	if keyword == "" {
		httpx.Error(w, r, http.StatusBadRequest, `Query parameter "q" is required`)
		return nil
	}
	limit := 20.0
	if v := q["limit"]; v != "" {
		if n := jsParseInt(v); !math.IsNaN(n) && !math.IsInf(n, 0) {
			limit = n
		}
	}
	limit = math.Max(1, math.Min(50, limit))
	hitCount := 0.0
	if n := jsParseInt(q["hits"]); !math.IsNaN(n) {
		hitCount = math.Max(0, math.Min(5, n))
	}
	out, err := SearchThreads(db, keyword, SearchOpts{
		Limit: int(limit), ContextSize: 3, MaxPerThread: 50,
		WorkspaceID: q["workspaceId"], MetadataOnly: q["metadataOnly"] == "1", Hits: int(hitCount), Raw: true,
	})
	if err != nil {
		return err
	}
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

func quoteFtsTrigram(q string) string {
	return `"` + strings.ReplaceAll(q, `"`, `""`) + `"`
}

func useThreadTitleFts(q interface {
	QueryRow(string, ...any) *sql.Row
}, term string) bool {
	if os.Getenv("ALMA_NO_THREAD_TITLE_FTS") == "1" {
		return false
	}
	if len([]rune(term)) < 3 || strings.ContainsAny(term, "%_") {
		return false
	}
	var ready string
	return q.QueryRow(`SELECT value FROM fts_metadata WHERE key = 'threads_title_fts_trigram'`).Scan(&ready) == nil && ready == "1"
}

// SearchOpts are databaseService.searchThreads's options after its clamps
// (limit 1–50, contextSize 0–10, maxMessagesPerThread
// max(2*contextSize+1, min(200, n)), hits 0–5); an empty WorkspaceID is no
// scope. Raw keeps the messages' canonical JSON columns as jsonx.Raw, for a
// caller that only marshals the result.
type SearchOpts struct {
	Limit, ContextSize, MaxPerThread, Hits int
	WorkspaceID                            string
	MetadataOnly, Raw                      bool
}

// parseStrictISOMilli parses a strict UTC ISO-8601 timestamp
// ("YYYY-MM-DDTHH:MM:SS.mmmZ") without regex or allocations.
func parseStrictISOMilli(s string) (int64, bool) {
	if len(s) != 24 || s[4] != '-' || s[7] != '-' || s[10] != 'T' || s[13] != ':' || s[16] != ':' || s[19] != '.' || s[23] != 'Z' {
		return 0, false
	}
	d2 := func(i int) (int, bool) {
		a, b := s[i]-'0', s[i+1]-'0'
		if a > 9 || b > 9 {
			return 0, false
		}
		return int(a)*10 + int(b), true
	}
	yHi, ok1 := d2(0)
	yLo, ok2 := d2(2)
	mo, ok3 := d2(5)
	day, ok4 := d2(8)
	hr, ok5 := d2(11)
	mi, ok6 := d2(14)
	sec, ok7 := d2(17)
	msHi, ok8 := d2(20)
	msLo := s[22] - '0'
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || !ok7 || !ok8 || msLo > 9 {
		return 0, false
	}
	year := yHi*100 + yLo
	ms := msHi*10 + int(msLo)
	if mo < 1 || mo > 12 || day < 1 || day > 31 || hr > 23 || mi > 59 || sec > 59 {
		return 0, false
	}
	t := time.Date(year, time.Month(mo), day, hr, mi, sec, ms*1_000_000, time.UTC)
	if t.Year() != year || int(t.Month()) != mo || t.Day() != day {
		return 0, false
	}
	return t.UnixMilli(), true
}

// SearchThreads is databaseService.searchThreads(keyword, o) over a trimmed,
// non-empty keyword; httpx.ErrDefer where Node would answer otherwise.
func SearchThreads(db *sql.DB, keyword string, o SearchOpts) ([]any, error) {
	workspaceID, scoped := o.WorkspaceID, o.WorkspaceID != ""
	metadataOnly := o.MetadataOnly
	hitCount := o.Hits
	contextSize, maxPerThread := o.ContextSize, o.MaxPerThread
	var ok bool

	tokenized := keyword // tokenizeForSearch(query)
	if cjk.MatchString(keyword) {
		if os.Getenv(SearchCJKEnv) == "1" {
			log.Printf("[search] CJK query deferred to Node (%s)", SearchCJKEnv)
			return nil, errDefer
		}
		if tokenized, ok = tokenizer.ForIndex(keyword); !ok {
			log.Printf("[search] CJK query deferred to Node (tokenizer)")
			return nil, errDefer
		}
	}
	lowerQuery, ok := jsLower(keyword)
	if !ok {
		return nil, errDefer
	}
	var quoted []string
	for _, t := range splitJSSpace(tokenized) {
		quoted = append(quoted, `"`+strings.ReplaceAll(t, `"`, `""`)+`"`)
	}
	ftsQuery := strings.Join(quoted, " ")

	var results []searchResult
	err := readTx(context.Background(), db, func(tx dbtx) error {
		var order []string
		matches := map[string][]string{}
		seen := map[string]map[string]bool{}
		add := func(tid any) (string, bool) {
			id, ok := tid.(string)
			if !ok {
				return "", false
			}
			if _, has := matches[id]; !has {
				matches[id] = []string{}
				seen[id] = map[string]bool{}
				order = append(order, id)
			}
			return id, true
		}

		var contentlessFlag string
		contentless := tx.QueryRow(`SELECT value FROM fts_metadata WHERE key = 'messages_fts_contentless'`).Scan(&contentlessFlag) == nil && contentlessFlag == "1"

		var ftsSQL string
		args := []any{ftsQuery}
		if contentless {
			ftsSQL = `
            SELECT m.thread_id, m.message_id
            FROM messages_fts
            JOIN messages_fts_map m ON m.fts_rowid = messages_fts.rowid
            WHERE messages_fts MATCH ? AND m.thread_id NOT IN (` + botlane.IDs + `)`
			if scoped {
				ftsSQL += ` AND m.thread_id IN (SELECT id FROM chat_threads WHERE workspace_id = ?)`
				args = append(args, workspaceID)
			}
			ftsSQL += `
            ORDER BY messages_fts.rank
            LIMIT 1000
        `
		} else {
			ftsSQL = `
            SELECT thread_id, message_id
            FROM messages_fts
            WHERE messages_fts MATCH ? AND thread_id NOT IN (` + botlane.IDs + `)`
			if scoped {
				ftsSQL += ` AND thread_id IN (SELECT id FROM chat_threads WHERE workspace_id = ?)`
				args = append(args, workspaceID)
			}
			ftsSQL += `
            ORDER BY rank
            LIMIT 1000
        `
		}
		rows, err := tx.Query(ftsSQL, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var tid, mid any
			if err := rows.Scan(&tid, &mid); err != nil {
				rows.Close()
				return err
			}
			id, ok := add(tid)
			m, ok2 := mid.(string)
			if !ok || !ok2 {
				rows.Close()
				return errDefer
			}
			if !seen[id][m] {
				seen[id][m] = true
				matches[id] = append(matches[id], m)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		titleSQL := `
            SELECT id FROM chat_threads
            WHERE LOWER(title) LIKE ? AND ` + botlane.NotLane("")
		args = []any{"%" + lowerQuery + "%"}
		if useThreadTitleFts(tx, lowerQuery) {
			titleSQL = `
            SELECT t.id FROM chat_threads_title_fts f
            JOIN chat_threads t ON t.rowid = f.rowid
            WHERE chat_threads_title_fts MATCH ? AND LOWER(t.title) LIKE ? AND ` + botlane.NotLane("t.")
			args = []any{quoteFtsTrigram(lowerQuery), "%" + lowerQuery + "%"}
		}
		if scoped {
			titleSQL += ` AND workspace_id = ?`
			args = append(args, workspaceID)
		}
		titleSQL += `
            LIMIT 100
        `
		rows, err = tx.Query(titleSQL, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var tid any
			if err := rows.Scan(&tid); err != nil {
				rows.Close()
				return err
			}
			if _, ok := add(tid); !ok {
				rows.Close()
				return errDefer
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		type threadLite struct {
			id           string
			title        any
			workspaceID  any
			model        any
			isGenerating any
			createdAt    any
			updatedAt    string
			updatedMs    int64
		}
		liteByID := make(map[string]threadLite, len(order))
		const chunk = 500
		for start := 0; start < len(order); start += chunk {
			end := min(len(order), start+chunk)
			slice := order[start:end]
			marks := strings.Repeat("?,", len(slice))
			marks = marks[:len(marks)-1]
			qArgs := make([]any, len(slice))
			for i, id := range slice {
				qArgs[i] = id
			}
			trows, err := tx.Query(`SELECT "id", "title", "workspace_id", "model", "is_generating", "created_at", "updated_at" FROM "chat_threads" WHERE "id" IN (`+marks+`)`, qArgs...)
			if err != nil {
				return err
			}
			for trows.Next() {
				var idRaw, title, wsID, model, isGen, createdAt, updatedRaw any
				if err := trows.Scan(&idRaw, &title, &wsID, &model, &isGen, &createdAt, &updatedRaw); err != nil {
					trows.Close()
					return err
				}
				tid, ok := idRaw.(string)
				if !ok {
					trows.Close()
					return errDefer
				}
				if _, isInt := isGen.(int64); isInt {
					isGen = isGen.(int64) != 0
				}
				if n, ok := title.(int64); ok {
					title = float64(n)
				}
				if n, ok := wsID.(int64); ok {
					wsID = float64(n)
				}
				if n, ok := model.(int64); ok {
					model = float64(n)
				}
				if n, ok := createdAt.(int64); ok {
					createdAt = float64(n)
				}
				updatedAt, ok := updatedRaw.(string)
				if !ok {
					trows.Close()
					return errDefer // new Date(updatedAt) in the sort
				}
				updatedMs, ok := parseStrictISOMilli(updatedAt)
				if !ok {
					trows.Close()
					return errDefer
				}
				liteByID[tid] = threadLite{
					id: tid, title: title, workspaceID: wsID, model: model,
					isGenerating: isGen, createdAt: createdAt, updatedAt: updatedAt, updatedMs: updatedMs,
				}
			}
			trows.Close()
			if err := trows.Err(); err != nil {
				return err
			}
		}

		type searchCand struct {
			t          threadLite
			matched    []string
			matchCount int
		}
		cands := make([]searchCand, 0, len(order))
		for _, threadID := range order {
			t, ok := liteByID[threadID]
			if !ok {
				continue
			}
			if scoped && t.workspaceID != workspaceID {
				continue
			}
			matched := matches[threadID]
			cands = append(cands, searchCand{t: t, matched: matched, matchCount: max(1, len(matched))})
		}
		sort.SliceStable(cands, func(i, j int) bool {
			if cands[i].matchCount != cands[j].matchCount {
				return cands[i].matchCount > cands[j].matchCount
			}
			return cands[i].t.updatedMs > cands[j].t.updatedMs
		})

		// Batch-fetch workspace names for the top candidate window to avoid N+1
		// queries across the WASM SQLite boundary.
		wsNameCache := map[any]any{}
		if o.Limit > 0 {
			wsIDs := make([]any, 0, min(len(cands), o.Limit))
			wsSeen := make(map[any]bool, min(len(cands), o.Limit))
			for i := 0; i < len(cands) && i < o.Limit*2; i++ {
				wsID := cands[i].t.workspaceID
				if jsonx.Truthy(wsID) && !wsSeen[wsID] {
					wsSeen[wsID] = true
					wsIDs = append(wsIDs, wsID)
				}
			}
			if len(wsIDs) > 0 {
				marks := strings.Repeat("?,", len(wsIDs))
				marks = marks[:len(marks)-1]
				wrows, werr := tx.Query(`SELECT "id", "name" FROM "workspaces" WHERE "id" IN (`+marks+`)`, wsIDs...)
				if werr != nil {
					return werr
				}
				for wrows.Next() {
					var wid, name any
					if serr := wrows.Scan(&wid, &name); serr != nil {
						wrows.Close()
						return serr
					}
					switch x := name.(type) {
					case string:
						wsNameCache[wid] = x
					case int64:
						wsNameCache[wid] = float64(x)
					case float64:
						wsNameCache[wid] = x
					case nil:
						wsNameCache[wid] = nil
					default:
						wrows.Close()
						return errDefer
					}
				}
				wrows.Close()
				if werr := wrows.Err(); werr != nil {
					return werr
				}
				for _, wid := range wsIDs {
					if _, exists := wsNameCache[wid]; !exists {
						wsNameCache[wid] = nil
					}
				}
			}
		}
		for _, cand := range cands {
			if len(results) >= o.Limit {
				break
			}
			t := cand.t
			matched := cand.matched
			subset := []any{}
			if !metadataOnly {
				var empty bool
				if subset, empty, err = searchWindow(tx, t.id, seen[t.id], contextSize, maxPerThread, o.Raw); err != nil {
					return err
				}
				if empty && len(matched) == 0 {
					continue
				}
			}

			var wsName any
			if wsID := t.workspaceID; jsonx.Truthy(wsID) {
				if cached, hit := wsNameCache[wsID]; hit {
					wsName = cached
				} else {
					var name any
					switch err := tx.QueryRow(`SELECT "name" FROM "workspaces" WHERE "id" = ?`, wsID).Scan(&name); err {
					case nil:
						switch x := name.(type) {
						case string:
							wsName = x
						case int64:
							wsName = float64(x)
						case float64:
							wsName = x
						case nil:
						default:
							return errDefer
						}
					case sql.ErrNoRows:
					default:
						return err
					}
					wsNameCache[wsID] = wsName
				}
			}

			obj := jsonx.NewObject()
			obj.Set("id", t.id)
			obj.Set("title", t.title)
			obj.Set("workspaceId", t.workspaceID)
			obj.Set("workspaceName", wsName)
			obj.Set("model", t.model)
			obj.Set("isGenerating", jsonx.Truthy(t.isGenerating))
			obj.Set("createdAt", t.createdAt)
			obj.Set("updatedAt", t.updatedAt)
			obj.Set("matchCount", float64(cand.matchCount))
			obj.Set("messages", subset)
			if hitCount > 0 {
				ids := matched[:min(len(matched), hitCount)]
				hits, err := searchHits(tx, ids, keyword)
				if err != nil {
					return err
				}
				obj.Set("hits", hits)
			}
			results = append(results, searchResult{obj: obj, matchCount: cand.matchCount, updatedMs: t.updatedMs})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]any, 0, len(results))
	for _, r := range results {
		out = append(out, r.obj)
	}
	return out, nil
}

// searchWindow is the messages a search result shows for thread id:
// every message (timestamp order) within contextSize of a matched one, up
// to maxPerThread, else the first three. Only the ids are read in order
// (the same index walk as the full read, so ties keep their order); the
// rows shown are read after (raw: AllRaw's). empty is a thread with no
// messages.
func searchWindow(tx dbtx, id string, isMatched map[string]bool, contextSize, maxPerThread int, raw bool) (subset []any, empty bool, err error) {
	rows, err := tx.Query(`SELECT "id" FROM "chat_messages" WHERE "thread_id" = ? ORDER BY "timestamp" ASC`, id)
	if err != nil {
		return nil, false, err
	}
	var ids []string
	for rows.Next() {
		var mid sql.NullString
		if err := rows.Scan(&mid); err != nil {
			rows.Close()
			return nil, false, err
		}
		ids = append(ids, mid.String)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(ids) == 0 {
		return []any{}, true, nil
	}
	included := map[int]bool{}
outer:
	for i, mid := range ids {
		if !isMatched[mid] {
			continue
		}
		for j := max(0, i-contextSize); j <= min(len(ids)-1, i+contextSize); j++ {
			included[j] = true
			if len(included) >= maxPerThread {
				break outer
			}
		}
	}
	if len(included) == 0 {
		for i := 0; i < min(3, len(ids)); i++ {
			included[i] = true
		}
	}
	idx := make([]int, 0, len(included))
	for i := range included {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	// The shown rows by id (unique); a null or repeated id reads the
	// thread whole, as before.
	want := make(map[string]int, len(idx))
	args := make([]any, 0, len(idx)+1)
	args = append(args, id)
	for _, i := range idx {
		if _, dup := want[ids[i]]; dup || ids[i] == "" {
			return searchWindowAll(tx, id, idx, raw)
		}
		want[ids[i]] = i
		args = append(args, ids[i])
	}
	read := messagesTable.All
	if raw {
		read = messagesTable.AllRaw
	}
	got, err := read(tx, `WHERE "thread_id" = ? AND "id" IN (?`+strings.Repeat(",?", len(idx)-1)+`)`, args...)
	if err != nil {
		return nil, false, err
	}
	byID := make(map[string]any, len(got))
	for _, m := range got {
		mid, _ := m.(*jsonx.Object).Val("id").(string)
		if _, dup := byID[mid]; dup {
			return searchWindowAll(tx, id, idx, raw)
		}
		byID[mid] = m
	}
	subset = make([]any, 0, len(idx))
	for _, i := range idx {
		m, ok := byID[ids[i]]
		if !ok { // written between the reads
			return searchWindowAll(tx, id, idx, raw)
		}
		subset = append(subset, m)
	}
	return subset, false, nil
}

// searchWindowAll is searchWindow's rows read with the whole thread.
func searchWindowAll(tx dbtx, id string, idx []int, raw bool) ([]any, bool, error) {
	read := messagesTable.All
	if raw {
		read = messagesTable.AllRaw
	}
	messages, err := read(tx, `WHERE "thread_id" = ? ORDER BY "timestamp" ASC`, id)
	if err != nil {
		return nil, false, err
	}
	subset := make([]any, 0, len(idx))
	for _, i := range idx {
		if i < len(messages) {
			subset = append(subset, messages[i])
		}
	}
	return subset, len(messages) == 0, nil
}

// searchHits is database-sqlite.ts searchHits.
func searchHits(tx dbtx, ids []string, query string) ([]any, error) {
	hits := []any{}
	if len(ids) == 0 {
		return hits, nil
	}
	// Batch-fetch matching message payloads in chunks instead of N per-row WASM
	// SQLite round-trips, then emit hits in the caller's rank order.
	rawByID := make(map[string]any, len(ids))
	const chunkSize = 500
	for start := 0; start < len(ids); start += chunkSize {
		end := min(start+chunkSize, len(ids))
		batch := ids[start:end]
		args := make([]any, len(batch))
		var sb strings.Builder
		sb.WriteString(`SELECT id, message FROM chat_messages WHERE id IN (`)
		for i, mid := range batch {
			if i > 0 {
				sb.WriteByte(',')
			}
			sb.WriteByte('?')
			args[i] = mid
		}
		sb.WriteByte(')')
		rows, err := tx.Query(sb.String(), args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var rid string
			var raw any
			if err := rows.Scan(&rid, &raw); err != nil {
				rows.Close()
				return nil, err
			}
			rawByID[rid] = raw
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	for _, mid := range ids {
		raw, found := rawByID[mid]
		if !found || raw == nil {
			continue
		}
		msg, ok := raw.(string)
		if !ok {
			return nil, errDefer
		}
		if msg == "" {
			continue
		}
		parsed, err := jsonx.Parse([]byte(msg))
		if err != nil {
			continue // extractTextFromMessageJson's catch: ''
		}
		text := messageText(parsed)
		if text == "" {
			continue
		}
		id := mid
		if i := strings.Index(mid, "--"); i >= 0 {
			id = mid[i+2:]
		}
		role := "unknown"
		if o, ok := jsonx.AsObject(parsed); ok {
			if s, ok := o.Val("id").(string); ok && s != "" {
				id = s
			}
			if s, ok := o.Val("role").(string); ok {
				role = s
			}
		}
		snippet, ok := hitSnippet(text, query)
		if !ok {
			return nil, errDefer
		}
		h := jsonx.NewObject()
		h.Set("messageId", id)
		h.Set("role", role)
		h.Set("snippet", snippet)
		hits = append(hits, h)
	}
	return hits, nil
}
