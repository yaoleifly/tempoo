package snapshots

import (
	"bytes"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// eachHash finds what the regular expression found, in the same order.
func TestEachHashIsTheRegexp(t *testing.T) {
	re := regexp.MustCompile(`"([0-9a-f]{64})"`)
	h := strings.Repeat("0123456789abcdef", 4)
	cases := []string{
		"", `"`, `"` + h, h + `"`, `"` + h + `"`, `"` + h + `""` + h + `"`, `"` + h + `"` + h + `"`,
		`""` + h + `"`, `"` + h + `0"`, `"` + h[1:] + `"`, `"` + strings.ToUpper(h) + `"`,
		`{"a": "` + h + `", "b": "` + h[:63] + `g", "` + h + `": "` + h + `"}`,
	}
	rnd := rand.New(rand.NewSource(1))
	parts := []string{h, h[:63], `"`, `"`, `"`, "g", ": ", "é", h[:32], "\n"}
	for range 3000 {
		var b strings.Builder
		for range rnd.Intn(12) {
			b.WriteString(parts[rnd.Intn(len(parts))])
		}
		cases = append(cases, b.String())
	}
	for _, c := range cases {
		var want, got [][]byte
		for _, m := range re.FindAllSubmatch([]byte(c), -1) {
			want = append(want, m[1])
		}
		eachHash([]byte(c), func(x []byte) { got = append(got, bytes.Clone(x)) })
		if len(got) != len(want) || !bytes.Equal(bytes.Join(got, nil), bytes.Join(want, nil)) {
			t.Fatalf("%q: %d hashes, want %d", c, len(got), len(want))
		}
	}
}

// A shorter file after a longer one must not show the longer one's end.
func TestHashReaderStartsEachFileAfresh(t *testing.T) {
	dir := t.TempDir()
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	long, short := filepath.Join(dir, "long"), filepath.Join(dir, "short")
	_ = os.WriteFile(long, []byte(`"`+a+`", "`+a+`"`), 0o644)
	_ = os.WriteFile(short, []byte(`"`+b+`"`), 0o644)
	var r hashReader
	for _, c := range []struct{ p, want string }{{long, a + a}, {short, b}, {filepath.Join(dir, "none"), ""}} {
		got := ""
		r.each(c.p, func(h []byte) { got += string(h) })
		if got != c.want {
			t.Fatalf("%s: %q", c.p, got)
		}
	}
}

// Once a day holds over a restart of the server.
func TestPruneIsNotDueAgainAfterARestart(t *testing.T) {
	s := Get(t.TempDir())
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if !s.pruneDue(now) {
		t.Fatal("never pruned: not due")
	}
	if err := os.WriteFile(s.prunedFile(), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	at := func(when time.Time) bool {
		if err := os.Chtimes(s.prunedFile(), when, when); err != nil {
			t.Fatal(err)
		}
		s.prune.last.Store(0) // the server started again
		return s.pruneDue(now)
	}
	if at(now.Add(-time.Hour)) {
		t.Fatal("due an hour after the last prune")
	}
	if !at(now.Add(-25 * time.Hour)) {
		t.Fatal("not due a day after the last prune")
	}
	if !at(now.Add(time.Hour)) {
		t.Fatal("a time still to come put the prune off")
	}
}

// A snapshot's prune is noted on disk by the time it is taken, once: the next
// one that day does not touch the note. history.json is replaced whole.
func TestPruneIsNotedOnDisk(t *testing.T) {
	root := t.TempDir()
	s := Get(root)
	write := func(text string) {
		if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Create("turn"); err != nil {
			t.Fatal(err)
		}
	}
	write("one")
	st, err := os.Stat(s.prunedFile())
	if err != nil {
		t.Fatal(err)
	}
	old := st.ModTime().Add(-time.Hour)
	if err := os.Chtimes(s.prunedFile(), old, old); err != nil {
		t.Fatal(err)
	}
	s.prune.last.Store(0) // the server started again
	write("another")
	if st, err = os.Stat(s.prunedFile()); err != nil || !st.ModTime().Equal(old) {
		t.Fatalf("pruned again an hour later: %v %v", st, err)
	}
	if _, err := os.Stat(s.history + ".tmp"); err == nil {
		t.Fatal("history.json.tmp left behind")
	}
	if h := s.historyEntries(); len(h) != 2 {
		t.Fatalf("history has %d", len(h))
	}
}
