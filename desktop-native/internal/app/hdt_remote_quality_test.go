package app

import "testing"

// HD and Native stay sharp on a slow link, as the phone's do; the others
// are left to it (X: @ClanceyPang, blurry over the relay).
func TestHdtRemoteQualityHeld(t *testing.T) {
	held := map[string]bool{"hd": true, "native": true}
	for _, q := range hdtRemoteQualities {
		if got := hdtRemoteQuality(q.id).Hold; got != held[q.id] {
			t.Errorf("%s: held %v", q.id, got)
		}
	}
}
