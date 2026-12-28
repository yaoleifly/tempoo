package memories

// Memories without vectors. Extraction used to need an embedding model just
// to keep what it learned: on a server with one custom provider and nothing
// else set, every turn was "extracted" and nothing was ever stored
// (Discord: fan). A memory is its text. It is stored either way, found by
// its words while it has no vector, and given one (fillVectors) as soon as
// something can embed it.

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"log"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/store"
)

const (
	// wordsThreshold is the least score a memory found by words needs. The
	// similarity setting is a cosine and says nothing about words.
	wordsThreshold = 0.05
	// wordsEnough: a long text (a whole conversation) is not expected to
	// share more than this much with one memory.
	wordsEnough = 4.0
	// wordsShared is the least a memory has to share: a word, a pair, or two
	// characters. One character in common is chance.
	wordsShared = 0.5
	// wordsLook is how many candidates are read before the filters.
	wordsLook = 400
	// cjkCharWeight: one shared character says little next to a pair.
	cjkCharWeight = 0.3
)

// stopWords carry no subject. "user" and 用户 open nearly every memory.
var stopWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`the a an and or but of to in on at by for from with without as is are was were be been being am do does did
		done have has had this that these those it its he she they them his her their we us our you your my me mine what which who whom how why
		when where there here can could will would should may might must shall not no yes if then than so too very just also about into over
		user users please ok okay
		用户 什么 怎么 这个 那个 一个 我们 你们 他们 可以 没有 不是 就是 还是 但是 因为 所以 如果 一下 知道 现在 时候
		ユーザー する です ます した して いる こと これ それ`) {
		m[w] = true
	}
	return m
}()

// stopChars never count on their own, nor does a pair made of two of them.
var stopChars = func() map[rune]bool {
	m := map[rune]bool{}
	for _, r := range "的了是在我你他她它们和与及或就都而也很不有这那个一上下来去到说要会着没好吗呢吧啊呀么什怎请把被让给对从为以用户のはがをにでとてもしたすいるんだなかられ" {
		m[r] = true
	}
	return m
}()

func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

// textWords is text's words, each with how much sharing it says: words of
// other scripts whole, runs of Chinese, Japanese and Korean by character
// pair, and by character for a little.
func textWords(text string) map[string]float64 {
	out := map[string]float64{}
	var run []rune
	cjk := false
	flush := func() {
		if len(run) == 0 {
			return
		}
		if !cjk {
			w := string(run)
			if !stopWords[w] && (len(run) > 1 || unicode.IsDigit(run[0])) {
				// A plural finds its singular.
				if n := len(w); n > 3 && w[n-1] == 's' && w[n-2] != 's' {
					w = w[:n-1]
				}
				out[w] = 1
			}
		} else if !stopWords[string(run)] {
			for i, r := range run {
				if !stopChars[r] {
					out[string(r)] = max(out[string(r)], cjkCharWeight)
				}
				if i == 0 {
					continue
				}
				pair := string(run[i-1 : i+1])
				switch a, b := stopChars[run[i-1]], stopChars[r]; {
				case stopWords[pair], a && b:
				case a, b:
					out[pair] = max(out[pair], 0.5)
				default:
					out[pair] = 1
				}
			}
		}
		run = run[:0]
	}
	for _, r := range strings.ToLower(text) {
		switch {
		case isCJK(r):
			if !cjk {
				flush()
			}
			cjk = true
			run = append(run, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r):
			if cjk {
				flush()
			}
			cjk = false
			run = append(run, r)
		default:
			flush()
		}
	}
	flush()
	return out
}

type wordRow struct {
	id, content string
}

// rankByWords scores rows against query, best first; the newer of two equal
// ones (rows come newest first). A word few memories hold counts for more.
func rankByWords(query string, rows []wordRow) []scored {
	q := textWords(query)
	if len(q) == 0 || len(rows) == 0 {
		return nil
	}
	held := make([]map[string]float64, len(rows))
	in := map[string]int{}
	for i, r := range rows {
		held[i] = textWords(r.content)
		for w := range held[i] {
			if _, ok := q[w]; ok {
				in[w]++
			}
		}
	}
	least := 0.0
	for _, base := range q {
		least += base
	}
	least = min(least, wordsShared)
	n := float64(len(rows))
	weight := make(map[string]float64, len(q))
	total := 0.0
	for w, base := range q {
		weight[w] = base
		if df := in[w]; df > 0 {
			weight[w] = base * math.Log(1+n/float64(df)) / math.Log(1+n)
		}
		total += weight[w]
	}
	total = min(total, wordsEnough)
	var hits []scored
	for i, r := range rows {
		sum, shared := 0.0, 0.0
		for w := range held[i] {
			sum += weight[w]
			shared += q[w]
		}
		if score := min(sum/total, 1); shared >= least && score >= wordsThreshold {
			hits = append(hits, scored{r.id, score})
		}
	}
	slices.SortStableFunc(hits, func(a, b scored) int { return cmp.Compare(b.score, a.score) })
	return hits
}

// searchWordsTx is searchTx without vectors: the memories that share words
// with query, under the same filters and ranking.
func searchWordsTx(tx *sql.Tx, query string, o searchOpts) ([]any, error) {
	where := "1"
	switch {
	case o.onlyActivity:
		where = activityWhere
	case o.skipActivity:
		where = `NOT (` + activityWhere + `)`
	}
	hidden, args := o.hides()
	if hidden != "" {
		where += ` AND NOT (` + hidden + `)`
	}
	rs, err := tx.Query(`SELECT "id", "content" FROM "memories" WHERE `+where+` ORDER BY "created_at" DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var rows []wordRow
	for rs.Next() {
		var r wordRow
		if err := rs.Scan(&r.id, &r.content); err != nil {
			return nil, err
		}
		rows = append(rows, r)
	}
	if err := rs.Err(); err != nil {
		return nil, err
	}
	rs.Close()
	hits := rankByWords(query, rows)
	if len(hits) > wordsLook {
		hits = hits[:wordsLook]
	}
	return resultsTx(tx, hits, o, max(o.limit, 0))
}

func (s *Service) searchWords(ctx context.Context, db *sql.DB, query string, o searchOpts) (results []any, err error) {
	err = writeTx(ctx, db, func(tx *sql.Tx) (err error) {
		results, err = searchWordsTx(tx, query, o)
		return err
	})
	return results, err
}

// searchText finds the memories nearest to query, and by its words where
// they can't be compared: nothing embeds, or none has a vector.
func (s *Service) searchText(ctx context.Context, db *sql.DB, query string, o searchOpts) (results []any, err error) {
	var one int
	if db.QueryRowContext(ctx, `SELECT 1 FROM memory_embeddings LIMIT 1`).Scan(&one) != nil {
		return s.searchWords(ctx, db, query, o)
	}
	emb, err := s.embed(ctx, query)
	if err != nil {
		return nil, err
	}
	if emb.NoProvider || emb.Failed {
		return s.searchWords(ctx, db, query, o)
	}
	vec, ok := queryVector(emb.JSON)
	if !ok || len(vec) != emb.Dims {
		return nil, errors.New("the embedding can't be read")
	}
	var mismatch *errDimMismatch
	err = writeTx(ctx, db, func(tx *sql.Tx) error {
		err := store.WithScanCache(tx, func() (err error) {
			results, err = searchTx(db, tx, vec, o)
			return err
		})
		errors.As(err, &mismatch)
		return err
	})
	if mismatch != nil {
		return s.searchWords(ctx, db, query, o)
	}
	return results, err
}

// anyMemory reports whether anything is stored, with a vector or without.
func anyMemory(ctx context.Context, db *sql.DB) bool {
	var one int
	return db.QueryRowContext(ctx, `SELECT 1 FROM "memories" LIMIT 1`).Scan(&one) == nil
}

const (
	// fillBatch bounds one round of fillVectors, fillRest how long a round
	// that failed waits: a provider that cannot embed is not asked every turn.
	fillBatch = 200
	fillRest  = 10 * time.Minute
	// fillFor is the longest one round takes; the next goes on from there.
	fillFor = 30 * time.Second
)

// vectorFill is fillVectors' state, one per Service.
type vectorFill struct {
	mu    sync.Mutex
	after time.Time
}

// fillVectors embeds the memories that have no vector, newest first. It
// stops at the second failure in a row, while the embeddings are being
// rebuilt, and when the stored vectors are another model's.
func (s *Service) fillVectors(ctx context.Context) {
	if s.Embed == nil || !s.fill.mu.TryLock() {
		return
	}
	defer s.fill.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, fillFor)
	defer cancel()
	if time.Now().Before(s.fill.after) || s.Rebuild.running() {
		return
	}
	db, err := s.writeDB(ctx)
	if err != nil {
		return
	}
	rows, err := withoutVectors(ctx, db)
	if err != nil {
		log.Printf("[Memory] memories without a vector: %v", err)
		return
	}
	if len(rows) == 0 {
		return
	}
	filled, failed := 0, 0
	for _, r := range rows {
		emb, err := s.Embed(ctx, &r.content)
		if err == nil && emb.NoProvider {
			break
		}
		if err != nil || emb.Failed || emb.Unusual || emb.Dims <= 0 {
			if ctx.Err() != nil {
				break
			}
			if failed++; failed > 1 {
				s.fill.after = time.Now().Add(fillRest)
				break
			}
			continue
		}
		failed = 0
		added, err := s.addVector(ctx, db, r, emb)
		if err != nil {
			log.Printf("[Memory] Adding a vector to a memory stored without one: %v", err)
			s.fill.after = time.Now().Add(fillRest)
			break
		}
		if added {
			filled++
		}
	}
	if filled > 0 {
		log.Printf("[Memory] Added vectors to %d memories stored without one", filled)
	}
}

func withoutVectors(ctx context.Context, db *sql.DB) ([]wordRow, error) {
	rs, err := db.QueryContext(ctx, `SELECT "id", "content" FROM "memories" WHERE "id" NOT IN (SELECT memory_id FROM memory_embeddings) ORDER BY "created_at" DESC LIMIT ?`, fillBatch)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var rows []wordRow
	for rs.Next() {
		var r wordRow
		if err := rs.Scan(&r.id, &r.content); err != nil {
			return nil, err
		}
		rows = append(rows, r)
	}
	return rows, rs.Err()
}

// addVector gives r its vector, unless r changed, went away or has one by now.
func (s *Service) addVector(ctx context.Context, db *sql.DB, r wordRow, emb *nodebridge.MemoryEmbedding) (added bool, err error) {
	err = writeTx(ctx, db, func(tx *sql.Tx) error {
		if s.Rebuild.running() {
			return errors.New("the embeddings are being rebuilt")
		}
		var content string
		switch err := tx.QueryRow(`SELECT "content" FROM "memories" WHERE "id" = ?`, r.id).Scan(&content); {
		case errors.Is(err, sql.ErrNoRows):
			return nil
		case err != nil:
			return err
		case content != r.content:
			return nil
		}
		var one int
		switch err := tx.QueryRow(`SELECT 1 FROM memory_embeddings WHERE memory_id = ?`, r.id).Scan(&one); {
		case err == nil:
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		if err := ensureVectorTableDimensions(tx, emb.Dims); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO memory_embeddings (memory_id, embedding) VALUES (?, ?)`, r.id, emb.JSON); err != nil {
			return err
		}
		invalidateEmbedCache()
		added = true
		return nil
	})
	return added && err == nil, err
}

// running reports a rebuild under way, or one that is Node's to know about.
func (rb *Rebuild) running() bool {
	if rb == nil {
		return false
	}
	rb.mu.Lock()
	defer rb.mu.Unlock()
	return rb.nodeOwned || rb.status == "rebuilding"
}
