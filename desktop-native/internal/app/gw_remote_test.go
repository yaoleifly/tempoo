package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func TestGwRemoteImageClient(t *testing.T) {
	a := New()
	a.ctx = context.Background()
	a.client = nil
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/picture" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte("picture"))
	}))
	defer srv.Close()
	u := srv.URL + "/api/picture"
	const key = "test-remote:pane"
	hdcLbChats[u] = key
	defer delete(hdcLbChats, u)
	a.hdcSt().panes[key] = &hdcPaneSt{sel: &hdcSel{Remote: true, Backend: &herdr.ChatBackend{Base: srv.URL, HTTP: srv.Client()}}}
	c := a.gwImageClient(u)
	if c == nil || c.HTTP != srv.Client() {
		t.Fatal("missing pane transport")
	}
	if b, err := gwFetchBytes(a, c, u); err != nil || string(b) != "picture" {
		t.Fatalf("%q %v", b, err)
	}
	if _, err := gwFetchBytes(a, nil, u); err == nil {
		t.Fatal("expected disconnected error")
	}
	if b, err := gwFetchBytes(a, nil, "data:image/png;base64,YQ=="); err != nil || string(b) != "a" {
		t.Fatalf("%q %v", b, err)
	}
}
