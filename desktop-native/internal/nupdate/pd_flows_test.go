package nupdate

import (
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// The pieces of a download go over connections of their own even when the
// server speaks HTTP/2 and the client had already set up a connection of
// it, and a worker keeps its connection from piece to piece.
func TestPDPiecesHaveTheirOwnConnections(t *testing.T) {
	pdSmall(t)
	data := c3Random(11, 8<<20) // 32 pieces
	var mu sync.Mutex
	conns, protos, busy, peak := map[string]bool{}, map[string]int{}, map[string]bool{}, 0
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/feed" {
			w.Write([]byte(r.Proto))
			return
		}
		mu.Lock()
		conns[r.RemoteAddr], busy[r.RemoteAddr] = true, true
		protos[r.Proto]++
		peak = max(peak, len(busy))
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
		mu.Lock()
		delete(busy, r.RemoteAddr)
		mu.Unlock()
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	c := srv.Client()
	resp, err := c.Get(srv.URL + "/feed")
	must(t, err)
	resp.Body.Close()
	if resp.ProtoMajor != 2 {
		t.Fatalf("the test's client speaks %s, HTTP/2 is what this is about", resp.Proto)
	}

	sum := sha512.Sum512(data)
	up := &Update{URL: srv.URL + "/a.zip", File: File{URL: "a.zip", Size: int64(len(data)), SHA512: base64.StdEncoding.EncodeToString(sum[:])}}
	dst := filepath.Join(t.TempDir(), "a.zip")
	must(t, (&Updater{Client: c}).download(context.Background(), up, dst, nil))
	if got, _ := os.ReadFile(dst); !bytes.Equal(got, data) {
		t.Fatal("downloaded file differs")
	}
	if len(protos) != 1 || protos["HTTP/1.1"] != 32 {
		t.Errorf("pieces by protocol %v, want 32 over HTTP/1.1", protos)
	}
	if peak != pdWorkers || len(conns) != pdWorkers {
		t.Errorf("%d connections, %d at once, want %d workers with one each", len(conns), peak, pdWorkers)
	}
}
