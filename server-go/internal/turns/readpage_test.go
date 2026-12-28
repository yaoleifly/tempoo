package turns

// The page Read shows, read from the file in pieces: the same as the one cut
// from the whole text, whatever the text and wherever the pieces end.

import (
	"bytes"
	"io"
	"math/rand"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// readTextPage is readTextPageFrom over a text.
func readTextPage(text string, offset, limit int) string {
	s, _ := readTextPageFmt(text, offset, limit, nil)
	return s
}

func readTextPageFmt(text string, offset, limit int, format func(line string, n int) (string, bool)) (string, bool) {
	s, ok, err := readTextPageFrom(strings.NewReader(text), offset, limit, format)
	if err != nil {
		panic(err)
	}
	return s, ok
}

// wholeTextPage is readTextPage.ts as it stands there: the whole text split
// into lines. What readTextPageFrom must say, file by file.
func wholeTextPage(text string, offset, limit int, format func(line string, n int) (string, bool)) (string, bool) {
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines)-1; i++ {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	start := max(0, min(offset-1, len(lines)))
	end := min(len(lines), start+min(limit, maxTextReadLines))
	var out []string
	n := 0
	for i := start; i < end; i++ {
		line := lines[i]
		if format != nil {
			var ok bool
			if line, ok = format(line, i+1); !ok {
				return "", false
			}
		}
		next := n + len(line)
		if len(out) > 0 {
			next++
		}
		if next > maxTextReadBytes {
			if len(out) == 0 {
				return "[Line " + strconv.Itoa(i+1) + " exceeds " + strconv.Itoa(maxTextReadBytes/1024) + "KB. No source content returned: line-based Read cannot paginate inside this line. Use bounded byte-range or structured extraction via Bash; this is NOT end of file.]", true
			}
			break
		}
		out = append(out, line)
		n = next
	}
	shownEnd := start + len(out)
	content := strings.Join(out, "\n")
	if shownEnd < len(lines) {
		stopped := ""
		if shownEnd < end {
			stopped = " (stopped before byte limit; no partial line returned)"
		}
		content += "\n\n[Showing lines " + strconv.Itoa(start+1) + "-" + strconv.Itoa(shownEnd) + " of " + strconv.Itoa(len(lines)) + "." + stopped + " Use offset=" + strconv.Itoa(shownEnd+1) + " to continue.]"
	}
	return content, true
}

// pieces hands out a text in pieces of random length.
type pieces struct {
	rest string
	r    *rand.Rand
	most int
}

func (p *pieces) Read(b []byte) (int, error) {
	if p.rest == "" {
		return 0, io.EOF
	}
	n := copy(b[:min(len(b), 1+p.r.Intn(p.most))], p.rest)
	p.rest = p.rest[n:]
	if p.rest == "" && p.r.Intn(2) == 0 {
		return n, io.EOF // a reader may say both at once
	}
	return n, nil
}

func TestReadTextPageFrom(t *testing.T) {
	r := rand.New(rand.NewSource(749))
	budget := maxTextReadBytes
	bits := []string{"", "a", "\r", "\r\r", "x\ry", "日本語", "\xff", "\xe6\x97", "é\xc3", "\x00", "\ufeff", "  ",
		strings.Repeat("k", 900), strings.Repeat("w", budget/3), strings.Repeat("\xff", budget/6),
		strings.Repeat("m", budget-1), strings.Repeat("m", budget), strings.Repeat("m", budget+1),
		strings.Repeat("m", budget-1) + "\r", strings.Repeat("m", budget) + "\r", strings.Repeat("m", budget+1) + "\r"}
	number := func(line string, n int) (string, bool) { return strconv.Itoa(n) + "#" + line, true }
	refuses := func(line string, n int) (string, bool) { return line, !strings.Contains(line, "\ufffd") }
	for i := range 6000 {
		var b strings.Builder
		small := r.Intn(3) > 0
		for range r.Intn(12) {
			for range r.Intn(3) {
				k := len(bits)
				if small {
					k = 13
				}
				b.WriteString(bits[r.Intn(k)])
			}
			b.WriteString([]string{"\n", "\r\n", "\n\n"}[r.Intn(3)])
		}
		if r.Intn(2) == 0 {
			b.WriteString(bits[r.Intn(13)])
		}
		if r.Intn(40) == 0 {
			b.WriteString(strings.Repeat("line\n", 2100))
		}
		text := b.String()
		offset, limit := r.Intn(16)-2, 1+r.Intn(14)
		if r.Intn(2) == 0 {
			limit = 2000 + r.Intn(500)
		}
		var format func(string, int) (string, bool)
		if i%3 == 1 {
			format = number
		} else if i%3 == 2 {
			format = refuses
		}
		want, wantOK := wholeTextPage(jsonx.DecodeUTF8([]byte(text)), offset, limit, format)
		most := []int{1, 7, 4096, 1 << 20}[r.Intn(4)]
		if len(text) > 20_000 {
			most = max(most, 4096)
		}
		got, ok, err := readTextPageFrom(&pieces{text, r, most}, offset, limit, format)
		if err != nil {
			t.Fatal(err)
		}
		if !wantOK && ok {
			// The line it refuses is past the page's bytes either way, so it
			// wasn't asked about: Node, that formats any line, says the same.
			want, wantOK = wholeTextPage(jsonx.DecodeUTF8([]byte(text)), offset, limit, nil)
		}
		if ok != wantOK || (ok && got != want) {
			t.Fatalf("round %d: %d bytes, offset %d, limit %d, pieces of %d: ok %v want %v, %d bytes want %d\n%.80q\n%.80q",
				i, len(text), offset, limit, most, ok, wantOK, len(got), len(want), got, want)
		}
	}
}

// endlessLines is a file of so many lines that is never in memory whole.
type endlessLines struct{ left int }

func (e *endlessLines) Read(b []byte) (int, error) {
	if e.left == 0 {
		return 0, io.EOF
	}
	const line = "2026-12-28 11:30:00 a line of a long log\n"
	n := 0
	for ; e.left > 0 && len(b)-n >= len(line); e.left-- {
		n += copy(b[n:], line)
	}
	return n, nil
}

// A page of a 400 MB log takes the page's memory, not the log's.
func TestReadTextPageMemory(t *testing.T) {
	const all = 10_000_000
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	got, _, err := readTextPageFrom(&endlessLines{all}, all/2, 100, nil)
	runtime.ReadMemStats(&m1)
	if err != nil || !strings.Contains(got, "of "+strconv.Itoa(all+1)+". Use offset=") {
		t.Fatalf("%v %q", err, got[max(0, len(got)-90):])
	}
	if took := m1.TotalAlloc - m0.TotalAlloc; took > 2<<20 {
		t.Fatalf("%d bytes taken for a page of %d", took, len(got))
	}
}

func TestReadTextPageError(t *testing.T) {
	broken := io.MultiReader(bytes.NewReader([]byte("one\ntwo\n")), errReader{})
	if s, ok, err := readTextPageFrom(broken, 1, 10, nil); err == nil || ok || s != "" {
		t.Fatalf("%q %v %v", s, ok, err)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
