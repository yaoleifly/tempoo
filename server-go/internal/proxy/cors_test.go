package proxy

import (
	"net/http"
	"testing"
)

// TestOneCORSHeader: Node names an allowed page too, and two headers are
// none to a browser. The caller (originguard) sets the one that counts.
func TestOneCORSHeader(t *testing.T) {
	_, front := newPair(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "https://tools.example")
	}))
	res, err := http.Get(front.URL + "/x")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if v := res.Header.Values("Access-Control-Allow-Origin"); len(v) != 0 {
		t.Fatal(v)
	}
}

// TestOneSeal: Node seals its API answers as originguard does; the caller's
// headers are the ones that reach the browser, and once.
func TestOneSeal(t *testing.T) {
	_, front := newPair(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'")
	}))
	for path, want := range map[string]int{"/api/x": 0, "/x": 1} {
		res, err := http.Get(front.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		for _, k := range []string{"X-Content-Type-Options", "Content-Security-Policy"} {
			if v := res.Header.Values(k); len(v) != want {
				t.Errorf("%s %s: %q", path, k, v)
			}
		}
	}
}
