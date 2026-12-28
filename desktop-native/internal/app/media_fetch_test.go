package app

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The welcome film and its music come beside each other: one that hangs
// doesn't hold the other back, and gives up by itself (#720).
func TestMediaFilesDoNotWaitForEachOther(t *testing.T) {
	stuck := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".mp4") {
			w.Header().Set("Content-Length", "100")
			w.Write([]byte("begun"))
			w.(http.Flusher).Flush()
			<-stuck
			return
		}
		w.Write([]byte("music"))
	}))
	defer srv.Close()
	defer close(stuck)
	dir := t.TempDir()

	film := make(chan error, 1)
	go func() {
		_, err := mediaFile(dir, srv.URL+"/film.mp4", 400*time.Millisecond)
		film <- err
	}()
	time.Sleep(50 * time.Millisecond) // the film holds its connection now
	began := time.Now()
	p, err := mediaFile(dir, srv.URL+"/song.m4a", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 300*time.Millisecond {
		t.Errorf("the music waited %v for the film", took)
	}
	if b, _ := os.ReadFile(p); string(b) != "music" {
		t.Errorf("kept %q", b)
	}
	select {
	case err := <-film:
		if !errors.Is(err, errMediaStalled) {
			t.Errorf("the stuck film ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stuck film never gave up")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) != 1 {
		t.Errorf("left behind: %v", left)
	}
}

// Slow isn't stuck: a download that keeps bringing something may take far
// longer than the limit.
func TestMediaFileSlowButComing(t *testing.T) {
	asks := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asks++
		for range 8 {
			w.Write([]byte("x"))
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	for range 2 { // the second one is the kept file
		p, err := mediaFile(dir, srv.URL+"/film.mp4", 400*time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(p); string(b) != "xxxxxxxx" {
			t.Errorf("kept %q", b)
		}
	}
	if asks != 1 {
		t.Errorf("asked %d times", asks)
	}
}

// A download that breaks off is not kept, and what a quit app left is swept.
func TestMediaFileBrokenOff(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.Write([]byte("half"))
	}))
	defer srv.Close()
	dir := t.TempDir()
	if _, err := mediaFile(dir, srv.URL+"/film.mp4", time.Second); err == nil {
		t.Fatal("half a film was taken for a whole one")
	}
	left, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
	sum := mediaSum(srv.URL + "/film.mp4")
	old, fresh := filepath.Join(dir, sum+".mp4.part"), filepath.Join(dir, sum+".mp4.1.part")
	for _, p := range []string{old, fresh} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-2 * mediaPartOld)
	os.Chtimes(old, past, past)
	mediaFile(dir, srv.URL+"/film.mp4", time.Second)
	if _, err := os.Stat(old); err == nil {
		t.Error("the old unfinished file is still there")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("another download's file was taken away")
	}
}

func TestAvatarBytes(t *testing.T) {
	size, stuck := 100, make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/stuck" {
			<-stuck
			return
		}
		if r.URL.Path == "/none" {
			http.NotFound(w, r)
			return
		}
		w.Write(make([]byte, size))
	}))
	defer srv.Close()
	defer close(stuck)
	if n := len(avatarBytes(srv.URL, time.Second)); n != size {
		t.Errorf("got %d bytes", n)
	}
	size = avatarMax + 1
	if avatarBytes(srv.URL, 5*time.Second) != nil {
		t.Error("an endless picture was kept")
	}
	if avatarBytes(srv.URL+"/none", time.Second) != nil {
		t.Error("a missing picture was kept")
	}
	began := time.Now()
	if avatarBytes(srv.URL+"/stuck", 200*time.Millisecond) != nil || time.Since(began) > 2*time.Second {
		t.Error("the stuck avatar was waited for")
	}
}
