package memories

import (
	"database/sql"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/yetone/alma/server-go/internal/sqlitevec"
	"github.com/yetone/alma/server-go/internal/store"
)

func scanTable(t testing.TB, dim, n int) *sql.DB {
	t.Helper()
	db, err := store.Open(t.TempDir() + "/m.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(fmt.Sprintf(`CREATE VIRTUAL TABLE memory_embeddings USING vec0(memory_id TEXT PRIMARY KEY, embedding FLOAT[%d])`, dim)); err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewPCG(1, 2))
	var last []float32
	for i := range n {
		v := make([]float32, dim)
		for j := range v {
			v[j] = float32(r.NormFloat64()) + 0.3
		}
		switch i % 50 {
		case 7: // the same as the one before it: a tie
			copy(v, last)
		case 9: // no direction, so no score
			clear(v)
		}
		last = v
		if _, err := tx.Exec(`INSERT INTO memory_embeddings (memory_id, embedding) VALUES (?, ?)`, fmt.Sprint("m", i), sqlitevec.Blob(v)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return db
}

func scanQuery(dim int) []float32 {
	q := make([]float32, dim)
	for i := range q {
		q[i] = float32(math.Sin(float64(i))) + 0.4
	}
	return q
}

func scanBySQL(t testing.TB, tx *sql.Tx, q []float32, threshold float64, limit int64) []scored {
	t.Helper()
	rows, err := tx.Query(`SELECT memory_id, 1 - `+sqlitevec.CosineFunc+`(embedding, ?) as score FROM memory_embeddings
		WHERE score >= ? ORDER BY score DESC LIMIT ?`, sqlitevec.Blob(q), threshold, limit)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []scored{}
	for rows.Next() {
		var h scored
		if err := rows.Scan(&h.id, &h.score); err != nil {
			t.Fatal(err)
		}
		out = append(out, h)
	}
	return out
}

// The chunks give the query's own answer, bit for bit and in its order, also
// after deletes, over more than one chunk, and inside an open write.
func TestScanEmbeddingsMatchesSQL(t *testing.T) {
	const dim = 16
	db := scanTable(t, dim, 2300)
	q := scanQuery(dim)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	same := func(when string) {
		t.Helper()
		for _, threshold := range []float64{-2, 0, 0.3, 0.99} {
			for _, limit := range []int64{-1, 0, 1, 10, manyIDs, manyIDs + 1, 5000, math.MaxInt64} {
				got, ok := scanEmbeddings(tx, q, threshold, limit)
				if want := scanBySQL(t, tx, q, threshold, limit); !ok || !slices.Equal(got, want) {
					t.Fatalf("%s, threshold %v, limit %d: ok %v, %d hits, SQL has %d", when, threshold, limit, ok, len(got), len(want))
				}
			}
		}
	}
	same("as written")
	if _, err := tx.Exec(`DELETE FROM memory_embeddings WHERE memory_id IN ('m0', 'm56', 'm1023', 'm1024', 'm2299')`); err != nil {
		t.Fatal(err)
	}
	same("after deletes")
	if _, err := tx.Exec(`INSERT INTO memory_embeddings (memory_id, embedding) VALUES ('new', ?)`, sqlitevec.Blob(q)); err != nil {
		t.Fatal(err)
	}
	same("after an insert")
	if got, _ := scanEmbeddings(tx, q, 0.99, 10); len(got) != 1 || got[0].id != "new" {
		t.Fatalf("the row just written: %v", got)
	}
	if _, ok := scanEmbeddings(tx, q[:8], 0, 10); ok {
		t.Fatal("a query of another size is the SQL's to refuse")
	}
}

func BenchmarkSearchEmbeddings(b *testing.B) {
	db := scanTable(b, 384, 1855) // a real memory's size
	q := scanQuery(384)
	for _, limit := range []int64{10, 1000} {
		run := func(name string, f func(tx *sql.Tx)) {
			b.Run(fmt.Sprint(name, "/", limit), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					tx, err := db.Begin()
					if err != nil {
						b.Fatal(err)
					}
					f(tx)
					tx.Rollback()
				}
			})
		}
		run("sql", func(tx *sql.Tx) { scanBySQL(b, tx, q, 0, limit) })
		run("chunks", func(tx *sql.Tx) {
			if _, ok := scanEmbeddings(tx, q, 0, limit); !ok {
				b.Fatal("not read")
			}
		})
	}
}

func BenchmarkEnsureVectorTable(b *testing.B) {
	db := scanTable(b, 384, 1855)
	for b.Loop() {
		tx, err := db.Begin()
		if err != nil {
			b.Fatal(err)
		}
		if err := ensureVectorTableDimensions(tx, 384); err != nil {
			b.Fatal(err)
		}
		tx.Rollback()
	}
}
