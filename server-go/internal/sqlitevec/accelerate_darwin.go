//go:build darwin

package sqlitevec

import (
	"sync"

	"github.com/ebitengine/purego"
)

const (
	cblasRowMajor = 101
	cblasNoTrans  = 111
	cblasTrans    = 112
)

var (
	accelOnce  sync.Once
	accelReady bool
	cblasSgemm func(order, transA, transB, m, n, k int32, alpha float32, a *float32, lda int32, b *float32, ldb int32, beta float32, c *float32, ldc int32)
)

func initAccelerate() bool {
	accelOnce.Do(func() {
		lib, err := purego.Dlopen("/System/Library/Frameworks/Accelerate.framework/Accelerate", purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err != nil {
			return
		}
		sym, err := purego.Dlsym(lib, "cblas_sgemm")
		if err != nil {
			return
		}
		purego.RegisterFunc(&cblasSgemm, sym)
		accelReady = true
	})
	return accelReady
}

// sgemmSelfTranspose computes C = A * A^T where A is row-major (n x d) and C is
// row-major (n x n), using Apple Accelerate (AMX/NEON) via purego.
func sgemmSelfTranspose(a []float32, n, d int, c []float32) bool {
	if !initAccelerate() || n <= 0 || d <= 0 {
		return false
	}
	cblasSgemm(
		cblasRowMajor,
		cblasNoTrans,
		cblasTrans,
		int32(n),
		int32(n),
		int32(d),
		1.0,
		&a[0],
		int32(d),
		&a[0],
		int32(d),
		0.0,
		&c[0],
		int32(n),
	)
	return true
}
