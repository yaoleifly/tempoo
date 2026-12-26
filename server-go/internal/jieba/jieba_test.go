package jieba

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"testing"
)

// Corpus is the differential corpus: inputs.jsonl (gen-inputs.py) and,
// line for line, jieba-wasm's output in expected.jsonl.gz (gen.mjs).
type Corpus struct {
	In  string
	Cut []string
	Tok string
}

func LoadCorpus(t testing.TB, dir string) []Corpus {
	t.Helper()
	in, err := os.Open(dir + "/inputs.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	gz, err := os.Open(dir + "/expected.jsonl.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	zr, err := gzip.NewReader(gz)
	if err != nil {
		t.Fatal(err)
	}
	a, b := bufio.NewScanner(in), bufio.NewScanner(zr)
	a.Buffer(nil, 1<<22)
	b.Buffer(nil, 1<<22)
	var out []Corpus
	for a.Scan() {
		if !b.Scan() {
			t.Fatal("expected.jsonl.gz is shorter than inputs.jsonl")
		}
		var c Corpus
		if err := json.Unmarshal(a.Bytes(), &c.In); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	if b.Scan() {
		t.Fatal("expected.jsonl.gz is longer than inputs.jsonl")
	}
	if len(out) < 4000 {
		t.Fatalf("corpus has %d lines", len(out))
	}
	return out
}

func TestCutCorpus(t *testing.T) {
	bad := 0
	for i, c := range LoadCorpus(t, "testdata") {
		got := Cut(c.In)
		if c.Cut == nil {
			c.Cut = []string{}
		}
		if !reflect.DeepEqual(got, c.Cut) {
			if bad++; bad <= 10 {
				t.Errorf("line %d %q:\n got %q\nwant %q", i+1, c.In, got, c.Cut)
			}
		}
	}
	if bad > 0 {
		t.Errorf("%d lines differ from jieba-wasm", bad)
	}
}

func TestCut(t *testing.T) {
	for in, want := range map[string][]string{
		"中华人民共和国武汉市长江大桥":  {"中华人民共和国", "武汉市", "长江大桥"},
		"小明硕士毕业于中国科学院计算所": {"小明", "硕士", "毕业", "于", "中国科学院", "计算所"},
		"我们中出了一个叛徒":       {"我们", "中出", "了", "一个", "叛徒"},
		"":                {},
		"a b\r\nc":        {"a", " ", "b", "\r\n", "c"},
	} {
		if got := Cut(in); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// TestLn checks ln against the wasm's own log, for every frequency in the
// dictionary and its total.
func TestLn(t *testing.T) {
	raw, err := os.ReadFile("testdata/log.json")
	if err != nil {
		t.Fatal(err)
	}
	var lj struct {
		JiebaWasm string
		Total     uint64
		Logs      map[string]string
	}
	if err := json.Unmarshal(raw, &lj); err != nil {
		t.Fatal(err)
	}
	if lj.JiebaWasm != "2.4.0" {
		t.Errorf("log.json is from jieba-wasm %s", lj.JiebaWasm)
	}
	dict := load().dict
	if want := ln(float64(lj.Total)); dict.logTotal != want {
		t.Errorf("dict total: ln %v, want ln(%d)", dict.logTotal, lj.Total)
	}
	seen := map[uint32]bool{}
	for _, f := range dict.freq {
		seen[f] = true
	}
	if len(lj.Logs) < len(seen) {
		t.Errorf("log.json has %d values, dict has %d frequencies", len(lj.Logs), len(seen))
	}
	for n, h := range lj.Logs {
		x, _ := strconv.ParseFloat(n, 64)
		if got := fmt.Sprintf("%x", math.Float64bits(ln(x))); got != h {
			t.Errorf("ln(%s) = %s, want %s", n, got, h)
		}
	}
}

func TestCutConcurrent(t *testing.T) {
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := Cut("南京市长江大桥"); len(got) == 0 {
				t.Error("empty")
			}
		}()
	}
	wg.Wait()
}

// TestCutAfterDrop: the tables go when idle and come back the same.
func TestCutAfterDrop(t *testing.T) {
	const s = "我们中出了一个叛徒，小明硕士毕业于中国科学院计算所"
	want := Cut(s)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 3 {
				if got := Cut(s); !slices.Equal(got, want) {
					t.Errorf("cut %q, want %q", got, want)
				}
				drop()
			}
		}()
	}
	wg.Wait()
	drop()
	if heldMu.Lock(); held != nil {
		t.Error("still held")
	}
	heldMu.Unlock()
}
