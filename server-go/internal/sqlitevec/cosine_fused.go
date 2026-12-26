//go:build arm64

package sqlitevec

// sums on arm64 is the loop clang built for the npm darwin-arm64 vec0.dylib,
// inlined into vec_distance_cosine (otool -tV): two elements a step with
// every product rounded before its add, then, for an odd count, the last
// element through FMADDS. Go fuses c + x*y into FMADDS on arm64; the
// float32 conversions in the paired loop stop it there.
func sums(a, b []float32) (dot, aMag, bMag float32) {
	if len(a) == 0 {
		return 0, 0, 0
	}
	_ = b[len(a)-1]
	n := len(a) &^ 1
	for i := 0; i < n; i++ {
		x, y := a[i], b[i]
		dot += float32(x * y)
		aMag += float32(x * x)
		bMag += float32(y * y)
	}
	for i := n; i < len(a); i++ {
		x, y := a[i], b[i]
		dot += x * y
		aMag += x * x
		bMag += y * y
	}
	return
}
