package memories

import (
	"cmp"
	"database/sql"
	"encoding/binary"
	"math"
	"slices"

	"github.com/yetone/alma/server-go/internal/sqlitevec"
)

// manyIDs is where reading every id at once beats one lookup a hit.
const manyIDs = 64

// scanEmbeddings is the memories whose embedding scores at least threshold
// against query, best first, at most limit of them (negative: all):
//
//	SELECT memory_id, 1 - distance(embedding, query) AS score
//	FROM memory_embeddings WHERE score >= threshold ORDER BY score DESC LIMIT limit
//
// It reads the chunks vec0 keeps the vectors in, a thousand to a row, where
// the query above has the virtual table look every vector up by itself and
// calls back into Go for each. Nothing is kept between searches. false: the
// table is not laid out as expected, and the query is to be used.
func scanEmbeddings(tx *sql.Tx, query []float32, threshold float64, limit int64) ([]scored, bool) {
	if len(query) == 0 {
		return nil, false
	}
	type chunk struct {
		id, size         int64
		validity, rowids []byte
	}
	var chunks []chunk
	rows, err := tx.Query(`SELECT chunk_id, size, validity, rowids FROM memory_embeddings_chunks ORDER BY chunk_id`)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	for rows.Next() {
		var c chunk
		if rows.Scan(&c.id, &c.size, &c.validity, &c.rowids) != nil ||
			c.size <= 0 || int64(len(c.validity))*8 < c.size || int64(len(c.rowids)) != 8*c.size {
			return nil, false
		}
		chunks = append(chunks, c)
	}
	if rows.Err() != nil || rows.Close() != nil {
		return nil, false
	}
	type hit struct {
		row   int64
		score float64
	}
	var hits []hit
	vec := make([]float32, len(query))
	width := 4 * len(query)
	// The vectors' own table has a column named rowid, which is not its key.
	read := func(c chunk) bool {
		rows, err := tx.Query(`SELECT vectors FROM memory_embeddings_vector_chunks00 WHERE rowid = ?`, c.id)
		if err != nil {
			return false
		}
		defer rows.Close()
		var all sql.RawBytes // a megabyte or two, looked at in place
		if !rows.Next() || rows.Scan(&all) != nil || int64(len(all)) != c.size*int64(width) {
			return false
		}
		for i := range int(c.size) {
			if c.validity[i/8]&(1<<(i%8)) == 0 {
				continue
			}
			b := all[i*width : (i+1)*width]
			for j := range vec {
				vec[j] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*j:]))
			}
			// The distance is a float32, taken from 1 as a double. A zero
			// vector's is NaN, SQL's NULL: no score, so never a hit.
			if score := 1 - float64(sqlitevec.Cosine(vec, query)); score >= threshold {
				hits = append(hits, hit{int64(binary.LittleEndian.Uint64(c.rowids[8*i:])), score})
			}
		}
		return rows.Err() == nil
	}
	for _, c := range chunks {
		if !read(c) {
			return nil, false
		}
	}
	// Equals stay in the table's order, as SQLite's sort leaves them.
	slices.SortStableFunc(hits, func(a, b hit) int { return cmp.Compare(b.score, a.score) })
	if limit >= 0 && int64(len(hits)) > limit {
		hits = hits[:limit]
	}
	out := make([]scored, len(hits))
	if len(hits) > manyIDs {
		at := make(map[int64]int, len(hits))
		for i, h := range hits {
			at[h.row], out[i].score = i, h.score
		}
		rows, err := tx.Query(`SELECT rowid, id FROM memory_embeddings_rowids`)
		if err != nil {
			return nil, false
		}
		defer rows.Close()
		named := 0
		for rows.Next() {
			var row int64
			var id string
			if rows.Scan(&row, &id) != nil {
				return nil, false
			}
			if i, ok := at[row]; ok {
				out[i].id = id
				named++
			}
		}
		return out, rows.Err() == nil && named == len(hits)
	}
	for i, h := range hits {
		out[i].score = h.score
		if tx.QueryRow(`SELECT id FROM memory_embeddings_rowids WHERE rowid = ?`, h.row).Scan(&out[i].id) != nil {
			return nil, false
		}
	}
	return out, true
}
