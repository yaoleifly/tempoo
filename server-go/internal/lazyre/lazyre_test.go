package lazyre

import (
	"regexp"
	"sync"
	"testing"
)

func TestCompiledOnce(t *testing.T) {
	old := inTest
	inTest = false
	defer func() { inTest = old }()
	r := New(`(?P<a>\w+)-(\d+)`)
	if r.rx != nil {
		t.Fatal("compiled before the first use")
	}
	var wg sync.WaitGroup
	got := make([]*regexp.Regexp, 8)
	for i := range got {
		wg.Go(func() { got[i] = r.Std() })
	}
	wg.Wait()
	for _, g := range got {
		if g == nil || g != got[0] {
			t.Fatal("more than one compiled pattern")
		}
	}
}

func TestSameAnswers(t *testing.T) {
	const src, in = `(?P<a>\w+)-(\d+)`, "ab-12 cd-3, x"
	r, std := New(src), regexp.MustCompile(src)
	if !r.MatchString(in) || r.String() != std.String() || r.SubexpIndex("a") != 1 {
		t.Fatal("not the pattern asked for")
	}
	if a, b := r.ReplaceAllString(in, "$2"), std.ReplaceAllString(in, "$2"); a != b {
		t.Fatalf("%q, want %q", a, b)
	}
	if a, b := r.FindAllStringSubmatch(in, -1), std.FindAllStringSubmatch(in, -1); len(a) != len(b) || a[1][2] != b[1][2] {
		t.Fatalf("%q, want %q", a, b)
	}
}

func TestAWrongPatternPanicsInTests(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("a wrong pattern went unnoticed")
		}
	}()
	New(`(`)
}
