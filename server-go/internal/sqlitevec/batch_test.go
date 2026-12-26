package sqlitevec_test

import (
	"math"
	"testing"

	"github.com/yetone/alma/server-go/internal/sqlitevec"
)

func TestCosinePairsAboveMatchesScalar(t *testing.T) {
	const N, D = 200, 384
	vecs := make([][]float32, N)
	for i := range N {
		v := make([]float32, D)
		for d := range D {
			v[d] = float32(math.Sin(float64(i)*0.1 + float64(d)*0.01))
		}
		vecs[i] = v
	}
	vecs[17] = make([]float32, D)

	const low = 0.95
	const eps = 1e-4
	pairs, ok := sqlitevec.CosinePairsAbove(vecs, low-eps)
	if !ok {
		t.Skip("Accelerate sgemm unavailable on this platform")
	}
	got := make(map[[2]int]bool, len(pairs))
	for _, p := range pairs {
		if float64(p.Sim) >= low+eps || 1-float64(sqlitevec.Cosine(vecs[p.I], vecs[p.J])) >= low {
			got[[2]int{p.I, p.J}] = true
		}
	}
	wantCount := 0
	for i := range N {
		for j := i + 1; j < N; j++ {
			d := sqlitevec.Cosine(vecs[i], vecs[j])
			if d != d {
				continue
			}
			if 1-float64(d) >= low {
				wantCount++
				if !got[[2]int{i, j}] {
					t.Fatalf("missing pair (%d, %d) with sim=%.6f", i, j, 1-float64(d))
				}
			}
		}
	}
	if len(got) != wantCount {
		t.Fatalf("got %d verified pairs, want %d", len(got), wantCount)
	}
}
