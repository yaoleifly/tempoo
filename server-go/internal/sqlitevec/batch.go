package sqlitevec

import "math"

// CosinePair is one candidate pair (I < J) returned by CosinePairsAbove along
// with its float32 Gram matrix dot product Sim.
type CosinePair struct {
	I   int
	J   int
	Sim float32
}

// CosinePairsAbove computes all pairs (i < j) whose unit-normalized dot product
// is >= threshold (typically passed with a small safety margin like low-1e-4 so
// callers only need exact verification on borderline pairs within ±1e-4 of low).
//
// On darwin/arm64 it delegates the N x D matrix self-multiply to Apple
// Accelerate's cblas_sgemm (AMX/NEON) via purego (zero CGO). Returns ok=false
// if Accelerate is unavailable or input dimensions are not uniform.
func CosinePairsAbove(vecs [][]float32, threshold float64) (pairs []CosinePair, ok bool) {
	n := len(vecs)
	if n < 2 {
		return nil, true
	}
	d := 0
	for _, v := range vecs {
		if len(v) == 0 {
			continue
		}
		if d == 0 {
			d = len(v)
		} else if len(v) != d {
			return nil, false
		}
	}
	if d == 0 {
		return nil, true
	}
	if int64(n)*int64(n)*4 > 128<<20 {
		return nil, false
	}

	mat := make([]float32, n*d)
	valid := make([]bool, n)
	for i, raw := range vecs {
		if len(raw) != d {
			continue
		}
		var normSq float64
		for _, v := range raw {
			f := float64(v)
			normSq += f * f
		}
		if normSq == 0 || math.IsNaN(normSq) || math.IsInf(normSq, 0) {
			continue
		}
		inv := float32(1 / math.Sqrt(normSq))
		dst := mat[i*d : (i+1)*d]
		for k, v := range raw {
			dst[k] = v * inv
		}
		valid[i] = true
	}

	gram := make([]float32, n*n)
	if !sgemmSelfTranspose(mat, n, d, gram) {
		return nil, false
	}

	th := float32(threshold)
	for i := 0; i < n; i++ {
		if !valid[i] {
			continue
		}
		row := gram[i*n : (i+1)*n]
		for j := i + 1; j < n; j++ {
			if valid[j] && row[j] >= th {
				pairs = append(pairs, CosinePair{I: i, J: j, Sim: row[j]})
			}
		}
	}
	return pairs, true
}
