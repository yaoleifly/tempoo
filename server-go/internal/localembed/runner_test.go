package localembed

import (
	"context"
	"crypto/sha256"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/embedrun"
)

const e5 = "Xenova/multilingual-e5-small"

// place puts embedrun's tiny test model where transformers.js keeps hfID,
// standing in for the downloaded model.
func place(t *testing.T, cache, hfID string) string {
	t.Helper()
	src := filepath.Join("..", "embedrun", "testdata")
	dir := filepath.Join(cache, filepath.FromSlash(hfID))
	for from, to := range map[string]string{
		"tiny.onnx":                     embedrun.ModelFile,
		"tinytok/tokenizer.json":        "tokenizer.json",
		"tinytok/tokenizer_config.json": "tokenizer_config.json",
	} {
		b, err := os.ReadFile(filepath.Join(src, filepath.FromSlash(from)))
		if err != nil {
			t.Fatal(err)
		}
		mkdir(t, filepath.Dir(filepath.Join(dir, to)))
		if err := os.WriteFile(filepath.Join(dir, to), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

type clock struct {
	now   time.Time
	armed []time.Duration
	fire  func()
}

func (c *clock) runner(cache string) *Runner {
	return &Runner{
		CacheDir: cache,
		Now:      func() time.Time { return c.now },
		After: func(d time.Duration, f func()) {
			c.armed = append(c.armed, d)
			c.fire = f
		},
	}
}

func TestRunnerRunsTheDownloadedModel(t *testing.T) {
	t.Setenv("ALMA_NODE_LOCAL_EMBED", "")
	cache := t.TempDir()
	c := &clock{now: time.Unix(1e9, 0)}
	r := c.runner(cache)
	ctx := context.Background()
	if _, err := r.Embed(ctx, "multilingual-e5-small", "hello"); !errors.Is(err, ErrNode) {
		t.Fatal("not downloaded yet: Node downloads it", err)
	}
	if r.Runs(e5) {
		t.Fatal("runs what is not downloaded")
	}
	place(t, cache, e5)
	if !r.Runs("multilingual-e5-small") || r.Runs("") || r.Loaded(e5) {
		t.Fatal("Runs/Loaded before a load")
	}
	// MiniLM (the default) is Go's but not downloaded; BGE is downloaded
	// but Node's.
	place(t, cache, "Xenova/bge-small-en-v1.5")
	for _, m := range []string{"", "all-MiniLM-L6-v2", "Xenova/bge-small-en-v1.5", "../x"} {
		if _, err := r.Embed(ctx, m, "hello"); !errors.Is(err, ErrNode) {
			t.Fatalf("%q: %v", m, err)
		}
	}
	if r.Ready() {
		t.Fatal("ready with nothing loaded")
	}
	for _, m := range []string{"multilingual-e5-small", e5} {
		v, err := r.Embed(ctx, m, "hello world")
		if err != nil || len(v) != 16 {
			t.Fatal(m, v, err)
		}
		var n float64
		for _, x := range v {
			n += float64(x) * float64(x)
		}
		if math.Abs(n-1) > 1e-5 {
			t.Fatal("not normalized", n)
		}
	}
	if !r.Ready() || !r.Loaded("multilingual-e5-small") || len(c.armed) != 1 || c.armed[0] != 3*time.Minute {
		t.Fatal(r.Ready(), c.armed)
	}
	// Used a minute later: the sweep at three minutes keeps it and wakes
	// again when that use expires.
	c.now = c.now.Add(time.Minute)
	if _, err := r.Embed(ctx, e5, "x"); err != nil {
		t.Fatal(err)
	}
	c.now = c.now.Add(2 * time.Minute)
	c.fire()
	if !r.Ready() || len(c.armed) != 2 || c.armed[1] != time.Minute {
		t.Fatal(r.Ready(), c.armed)
	}
	c.now = c.now.Add(time.Minute)
	c.fire()
	if r.Ready() || len(c.armed) != 2 {
		t.Fatal("idle model kept", c.armed)
	}
	t.Setenv("ALMA_NODE_LOCAL_EMBED", "1")
	if _, err := r.Embed(ctx, e5, "x"); !errors.Is(err, ErrNode) || r.Ready() || r.Runs(e5) {
		t.Fatal("kill switch", err)
	}
}

func TestRunnerLeavesWhatItCannotLoadToNode(t *testing.T) {
	t.Setenv("ALMA_NODE_LOCAL_EMBED", "")
	cache := t.TempDir()
	c := &clock{now: time.Unix(1e9, 0)}
	r := c.runner(cache)
	dir := place(t, cache, e5)
	file := filepath.Join(dir, embedrun.ModelFile)
	if err := os.WriteFile(file, []byte("not a model"), 0o644); err != nil {
		t.Fatal(err)
	}
	loads := 0
	r.Load = func(d string) (*embedrun.Model, error) { loads++; return embedrun.Load(d) }
	for range 3 {
		if _, err := r.Embed(context.Background(), e5, "x"); !errors.Is(err, ErrNode) {
			t.Fatal(err)
		}
	}
	if loads != 1 || r.Runs(e5) {
		t.Fatalf("the same broken file read %d times", loads)
	}
	// A new download is tried again.
	place(t, cache, e5)
	if err := os.Chtimes(file, time.Now(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if !r.Runs(e5) {
		t.Fatal("a new file is tried")
	}
	if _, err := r.Embed(context.Background(), e5, "x"); err != nil || loads != 2 {
		t.Fatal(err, loads)
	}
	r.Release(e5)
	if r.Ready() {
		t.Fatal("released model kept")
	}
	var nilRunner *Runner
	if _, err := nilRunner.Embed(context.Background(), e5, "x"); !errors.Is(err, ErrNode) || nilRunner.Ready() {
		t.Fatal(err)
	}
	nilRunner.Release(e5)
}

// At most two models stay loaded; the least recently used goes.
func TestRunnerEvicts(t *testing.T) {
	t.Setenv("ALMA_NODE_LOCAL_EMBED", "")
	cache := t.TempDir()
	ids := []string{e5, "Xenova/a", "Xenova/b"}
	for _, id := range ids[1:] {
		GoModels[id] = true
	}
	t.Cleanup(func() { delete(GoModels, "Xenova/a"); delete(GoModels, "Xenova/b") })
	c := &clock{now: time.Unix(1e9, 0)}
	r := c.runner(cache)
	for i, id := range ids {
		place(t, cache, id)
		c.now = c.now.Add(time.Second)
		if _, err := r.Embed(context.Background(), id, "x"); err != nil {
			t.Fatal(i, err)
		}
		if i == 1 {
			c.now = c.now.Add(time.Second)
			if _, err := r.Embed(context.Background(), e5, "x"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(r.loaded) != 2 || r.loaded[e5] == nil || r.loaded["Xenova/b"] == nil {
		t.Fatal(r.loaded)
	}
}

// Warm loads a model whose files are here, once, and leaves it to the idle
// sweep; a model that is not downloaded is left alone.
func TestRunnerWarm(t *testing.T) {
	t.Setenv("ALMA_NODE_LOCAL_EMBED", "")
	cache := t.TempDir()
	c := &clock{now: time.Unix(1e9, 0)}
	r := c.runner(cache)
	r.Warm(e5)
	if r.Loaded(e5) || len(r.failed) != 0 {
		t.Fatal("a model with no files")
	}
	place(t, cache, e5)
	r.Warm(e5)
	gm := r.loaded[e5]
	if gm == nil || !r.armed {
		t.Fatalf("loaded %v, sweep armed %v", r.loaded, r.armed)
	}
	if _, err := r.Embed(context.Background(), e5, "x"); err != nil || r.loaded[e5] != gm {
		t.Fatalf("loaded again: %v", err)
	}
}

// A text the loaded model has just embedded is answered from memory, also
// to one that waited while it was embedded; the answer is the caller's own.
func TestRunnerKeepsItsLatestAnswers(t *testing.T) {
	t.Setenv("ALMA_NODE_LOCAL_EMBED", "")
	cache := t.TempDir()
	c := &clock{now: time.Unix(1e9, 0)}
	r := c.runner(cache)
	place(t, cache, e5)
	ctx := context.Background()
	embed := func(text string) []float32 {
		t.Helper()
		v, err := r.Embed(ctx, e5, text)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	first := embed("hello world")
	want := slices.Clone(first)
	clear(first)

	gm := r.loaded[e5]
	gm.run.Lock() // nothing can run now
	c.now = c.now.Add(time.Minute)
	if got := embed("hello world"); !slices.Equal(got, want) {
		t.Fatal(got, want)
	}
	if !gm.last.Equal(c.now) {
		t.Fatal("an answer from memory is a use of the model")
	}
	// One that waits for the run finds what that run left.
	got := make(chan []float32)
	go func() {
		v, _ := r.Embed(ctx, e5, "later")
		got <- v
	}()
	time.Sleep(20 * time.Millisecond)
	mark := slices.Repeat([]float32{7}, 16)
	gm.kept.put(sha256.Sum256([]byte("later")), mark)
	gm.run.Unlock()
	if v := <-got; !slices.Equal(v, mark) {
		t.Fatal("embedded again after waiting", v)
	}

	// The oldest go first, and all of them with the model.
	for i := range maxKept - 1 {
		embed("t" + strconv.Itoa(i))
	}
	if k := &gm.kept; len(k.by) != maxKept || len(k.order) != maxKept ||
		k.get(sha256.Sum256([]byte("hello world"))) != nil || k.get(sha256.Sum256([]byte("later"))) == nil {
		t.Fatal(len(k.by), len(k.order))
	}
	if got := embed("hello world"); !slices.Equal(got, want) {
		t.Fatal(got, want)
	}
	r.Release(e5)
	embed("x")
	if n := len(r.loaded[e5].kept.by); n != 1 {
		t.Fatal(n)
	}
}

// A run given up is neither an answer nor a failure of the model.
func TestRunnerStopsWithItsContext(t *testing.T) {
	t.Setenv("ALMA_NODE_LOCAL_EMBED", "")
	cache := t.TempDir()
	c := &clock{now: time.Unix(1e9, 0)}
	r := c.runner(cache)
	place(t, cache, e5)
	if _, err := r.Embed(context.Background(), e5, "x"); err != nil {
		t.Fatal(err)
	}
	var logged []string
	r.Logf = func(f string, _ ...any) { logged = append(logged, f) }
	for n := range 4 {
		v, err := r.Embed(&endsAfter{Context: context.Background(), left: n}, e5, "hello")
		if v != nil || !errors.Is(err, context.Canceled) || errors.Is(err, ErrNode) {
			t.Fatal(n, v, err)
		}
	}
	if len(logged) != 0 || len(r.loaded[e5].kept.by) != 1 {
		t.Fatal(logged, len(r.loaded[e5].kept.by))
	}
	if _, err := r.Embed(context.Background(), e5, "hello"); err != nil {
		t.Fatal(err)
	}
}

// endsAfter is a context that ends after it has been asked left times.
type endsAfter struct {
	context.Context
	left int
}

func (c *endsAfter) Err() error {
	if c.left--; c.left < 0 {
		return context.Canceled
	}
	return nil
}
