//go:build linux && (amd64 || arm64)

package linux

import "testing"

func TestPreferDarkFor(t *testing.T) {
	for _, c := range []struct {
		scheme   uint32
		dark, ok bool
	}{
		{0, false, false},
		{1, true, true},
		{2, false, true},
		{3, false, false},
	} {
		dark, ok := preferDarkFor(c.scheme)
		if dark != c.dark || ok != c.ok {
			t.Errorf("preferDarkFor(%d) = (%v, %v), want (%v, %v)", c.scheme, dark, ok, c.dark, c.ok)
		}
	}
}
