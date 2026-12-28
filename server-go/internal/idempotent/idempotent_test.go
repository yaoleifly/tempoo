package idempotent

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func keyed(method, path, key string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(`{"method":"agent.prompt"}`))
	if key != "" {
		r.Header.Set(Header, key)
	}
	return r
}

// A prompt sent, its tunnel dropped before the answer, and sent again on
// the next link: the agent gets it once and both calls get its answer.
func TestRetryReplaysFirstAnswer(t *testing.T) {
	c := New()
	var runs atomic.Int32
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		runs.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		_, _ = io.WriteString(w, `{"result":{"ok":true}}`)
	})
	first := httptest.NewRecorder()
	c.Serve(first, keyed("POST", "/api/herdr/rpc", "k1"), next)
	retry := httptest.NewRecorder()
	c.Serve(retry, keyed("POST", "/api/herdr/rpc", "k1"), next)
	if got := runs.Load(); got != 1 {
		t.Fatalf("handler ran %d times, want 1", got)
	}
	if retry.Code != 200 || retry.Body.String() != `{"result":{"ok":true}}` {
		t.Fatalf("replay = %d %q", retry.Code, retry.Body.String())
	}
	if retry.Header().Get(ReplayHeader) != "1" || first.Header().Get(ReplayHeader) != "" {
		t.Fatalf("replay header: first %q retry %q", first.Header().Get(ReplayHeader), retry.Header().Get(ReplayHeader))
	}
	if retry.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("replay lost headers: %v", retry.Header())
	}
	// Another key, or the same key on another route, runs.
	c.Serve(httptest.NewRecorder(), keyed("POST", "/api/herdr/rpc", "k2"), next)
	c.Serve(httptest.NewRecorder(), keyed("POST", "/api/other", "k1"), next)
	if got := runs.Load(); got != 3 {
		t.Fatalf("handler ran %d times, want 3", got)
	}
}

// The retry lands while the first run is still going (the Mac is slow to
// answer and the phone's link was switched): it waits and gets the same
// answer, and the first run is not cancelled by its caller going away.
func TestRetryWaitsForRunningFirst(t *testing.T) {
	c := New()
	release := make(chan struct{})
	started := make(chan struct{})
	var runs atomic.Int32
	var firstCtxErr atomic.Value
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		runs.Add(1)
		close(started)
		<-release
		if err := r.Context().Err(); err != nil {
			firstCtxErr.Store(err)
		}
		_, _ = io.WriteString(w, "done")
	})
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		c.Serve(httptest.NewRecorder(), keyed("POST", "/api/herdr/rpc", "k").WithContext(ctx), next)
	}()
	<-started
	cancel() // the tunnel that carried the first call dropped
	retry := httptest.NewRecorder()
	wg.Add(1)
	go func() {
		defer wg.Done()
		c.Serve(retry, keyed("POST", "/api/herdr/rpc", "k"), next)
	}()
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	if runs.Load() != 1 {
		t.Fatalf("handler ran %d times", runs.Load())
	}
	if firstCtxErr.Load() != nil {
		t.Fatalf("first run saw its caller's cancel: %v", firstCtxErr.Load())
	}
	if retry.Body.String() != "done" {
		t.Fatalf("retry got %q", retry.Body.String())
	}
}

func TestAppliesOnlyToKeyedWrites(t *testing.T) {
	if Applies(keyed("GET", "/api/x", "k")) {
		t.Fatal("GET applies")
	}
	if Applies(keyed("POST", "/api/x", "")) {
		t.Fatal("unkeyed applies")
	}
	if Applies(keyed("POST", "/api/x", strings.Repeat("k", maxKeyLen+1))) {
		t.Fatal("oversized key applies")
	}
	if !Applies(keyed("POST", "/api/x", "k")) {
		t.Fatal("keyed POST does not apply")
	}
}

func TestEntriesExpire(t *testing.T) {
	c := New()
	now := time.Unix(1000, 0)
	c.Now = func() time.Time { return now }
	var runs atomic.Int32
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { runs.Add(1) })
	c.Serve(httptest.NewRecorder(), keyed("POST", "/p", "k"), next)
	now = now.Add(c.TTL + time.Second)
	c.Serve(httptest.NewRecorder(), keyed("POST", "/p", "k"), next)
	if runs.Load() != 2 {
		t.Fatalf("expired key replayed: runs %d", runs.Load())
	}
	c.Max = 2
	for _, k := range []string{"a", "b", "c", "d"} {
		c.Serve(httptest.NewRecorder(), keyed("POST", "/p", k), next)
	}
	c.mu.Lock()
	n := len(c.m)
	c.mu.Unlock()
	if n > 3 { // the cap is enforced on the next sweep
		t.Fatalf("cache holds %d entries over cap 2", n)
	}
}

// A handler that panics still releases the retries waiting on it.
func TestPanicReleasesWaiters(t *testing.T) {
	c := New()
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { panic("boom") })
	func() {
		defer func() { _ = recover() }()
		c.Serve(httptest.NewRecorder(), keyed("POST", "/p", "k"), next)
	}()
	done := make(chan *httptest.ResponseRecorder)
	go func() {
		rec := httptest.NewRecorder()
		c.Serve(rec, keyed("POST", "/p", "k"), next)
		done <- rec
	}()
	select {
	case rec := <-done:
		if rec.Code != 500 {
			t.Fatalf("retry after panic = %d", rec.Code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("retry hung after the first run panicked")
	}
}

// A keyed SSE request (reverse-proxied or streamed directly) must stream its
// headers and first bytes to the caller as they are produced, cancel the
// upstream work when the caller disconnects, and not stay cached as an
// unfinished or replayable response.
func TestSSEStreamFlushesLiveAndCancelsUpstream(t *testing.T) {
	upstreamCancelled := make(chan struct{}, 1)
	sseUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		f := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: first\n\n")
		f.Flush()
		select {
		case <-r.Context().Done():
			upstreamCancelled <- struct{}{}
		case <-time.After(2 * time.Second):
		}
	}))
	defer sseUpstream.Close()

	target, _ := url.Parse(sseUpstream.URL)
	proxy := httputil.NewSingleHostReverseProxy(target)

	c := New()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.Serve(w, r, proxy)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/proxy/p/responses", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(Header, "sse-key")

	type respResult struct {
		resp *http.Response
		err  error
	}
	resCh := make(chan respResult, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		resCh <- respResult{resp, err}
	}()

	var resp *http.Response
	select {
	case out := <-resCh:
		if out.err != nil {
			t.Fatalf("stream request failed before headers arrived: %v", out.err)
		}
		resp = out.resp
	case <-time.After(1 * time.Second):
		t.Fatal("headers were not streamed to the caller while the stream was open")
	}
	defer resp.Body.Close()

	// First SSE frame arrives before the upstream finishes.
	frameCh := make(chan string, 1)
	go func() {
		br := bufio.NewReader(resp.Body)
		line, _ := br.ReadString('\n')
		frameCh <- line
	}()
	select {
	case line := <-frameCh:
		if strings.TrimSpace(line) != "data: first" {
			t.Fatalf("first streamed frame = %q", line)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("first SSE frame was buffered instead of flushed live")
	}

	// Client disconnects: upstream proxy request must be cancelled.
	cancel()
	select {
	case <-upstreamCancelled:
	case <-time.After(1 * time.Second):
		t.Fatal("client disconnect did not cancel the upstream stream")
	}

	// The stream is not cached for replay: a later retry with the same key
	// starts a fresh run instead of replaying or hanging on a stale entry.
	deadline := time.Now().Add(time.Second)
	for {
		c.mu.Lock()
		e := c.m["POST /proxy/p/responses sse-key"]
		finished := e != nil && !e.at.IsZero()
		kept := e != nil && e.kept
		c.mu.Unlock()
		if finished {
			if kept {
				t.Fatal("an SSE stream was marked replayable")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("cancelled stream entry stayed unfinished")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A retry of a first run that never finishes gets a gateway timeout after
// Wait rather than blocking forever.
func TestRetryTimesOutWhenFirstRunNeverFinishes(t *testing.T) {
	c := New()
	c.Wait = 50 * time.Millisecond
	release := make(chan struct{})
	defer close(release)
	started := make(chan struct{})
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "late")
	})
	go c.Serve(httptest.NewRecorder(), keyed("POST", "/p", "slow"), next)
	<-started

	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Serve(rec, keyed("POST", "/p", "slow"), next)
	}()
	select {
	case <-done:
		if rec.Code != http.StatusGatewayTimeout {
			t.Fatalf("timeout status = %d, want 504", rec.Code)
		}
	case <-time.After(time.Second):
		t.Fatal("retry blocked past Wait on a never-finishing first run")
	}
}

// Past maxBodyBytes the recorder stops buffering bytes in memory rather than
// growing its buffer without bound for a large or endless response.
func TestRecorderStopsBufferingPastLimit(t *testing.T) {
	c := New()
	c.Serve(httptest.NewRecorder(), keyed("POST", "/big", "k"), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		chunk := make([]byte, 256<<10)
		for i := 0; i < 16; i++ { // 4 MB total
			_, _ = w.Write(chunk)
		}
	}))
	c.mu.Lock()
	e := c.m["POST /big k"]
	c.mu.Unlock()
	if e == nil || e.kept {
		t.Fatal("4 MB response should not be kept for replay")
	}
	if len(e.body) != 0 {
		t.Fatalf("overflow response kept %d bytes in cache", len(e.body))
	}
}

// deadWriter is a caller whose link died: every write to it fails.
type deadWriter struct{ h http.Header }

func (d deadWriter) Header() http.Header       { return d.h }
func (d deadWriter) WriteHeader(int)           {}
func (d deadWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// The link drops before the answer is out: the retry gets that answer, and
// the prompt isn't sent to the agent twice.
func TestAnswerIsKeptWhenTheCallerIsGone(t *testing.T) {
	c := New()
	runs := 0
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		runs++
		for _, part := range []string{`{"ok"`, `:true}`} {
			if _, err := io.WriteString(w, part); err != nil {
				return
			}
		}
	})
	c.Serve(deadWriter{http.Header{}}, keyed("POST", "/p", "k"), next)
	rec := httptest.NewRecorder()
	c.Serve(rec, keyed("POST", "/p", "k"), next)
	if runs != 1 || rec.Body.String() != `{"ok":true}` || rec.Header().Get(ReplayHeader) != "1" {
		t.Fatalf("runs = %d, retry = %q %v", runs, rec.Body.String(), rec.Header())
	}
}

// Many short requests don't push out one that is still running.
func TestRunningEntryOutlivesTheCap(t *testing.T) {
	c := New()
	c.Max = 4
	started, release := make(chan struct{}), make(chan struct{})
	runs := 0
	slow := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		runs++
		close(started)
		<-release
		_, _ = io.WriteString(w, "done")
	})
	first := make(chan struct{})
	go func() {
		defer close(first)
		c.Serve(httptest.NewRecorder(), keyed("POST", "/p", "slow"), slow)
	}()
	<-started
	for i := 0; i < 3*c.Max; i++ {
		c.Serve(httptest.NewRecorder(), keyed("POST", "/key", strings.Repeat("k", i+1)), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, "ok")
		}))
	}
	close(release)
	<-first
	rec := httptest.NewRecorder()
	c.Serve(rec, keyed("POST", "/p", "slow"), slow)
	if runs != 1 || rec.Body.String() != "done" {
		t.Fatalf("runs = %d, retry = %q", runs, rec.Body.String())
	}
}
