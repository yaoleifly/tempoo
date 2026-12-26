//go:build !darwin

package sqlitevec

func sgemmSelfTranspose(_ []float32, _, _ int, _ []float32) bool {
	return false
}
