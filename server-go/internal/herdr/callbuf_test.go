package herdr

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

// chunkReader hands out r's bytes n at a time.
type chunkReader struct {
	r io.Reader
	n int
}

func (c chunkReader) Read(p []byte) (int, error) {
	if len(p) > c.n {
		p = p[:c.n]
	}
	return c.r.Read(p)
}

// TestReadCallLineWhateverItsSize: the first line comes back whole whether
// the buffer made for it is too small, about right or too big, read in
// small or large pieces, and with what follows it left out.
func TestReadCallLineWhateverItsSize(t *testing.T) {
	for _, n := range []int{10, 1000, 70_000, 300_000} {
		line := strings.Repeat("x", n)
		for _, size := range []int{0, 16, n / 2, n + n/8, 4 * n, callBufKeep + 1} {
			for _, chunk := range []int{7, 4096, 1 << 20} {
				out := make(chan callAnswer, 1)
				readCallLine(chunkReader{strings.NewReader(line + "\n{\"next\":1}\n"), chunk}, out, size)
				a := <-out
				if a.err != nil || !bytes.Equal(a.line, []byte(line)) {
					t.Fatalf("n=%d size=%d chunk=%d: %d bytes, %v", n, size, chunk, len(a.line), a.err)
				}
				putCallBuf(a.buf)
			}
		}
	}
	out := make(chan callAnswer, 1)
	readCallLine(strings.NewReader("no newline"), out, 1024)
	if a := <-out; a.err == nil {
		t.Fatal("an answer cut short is no answer")
	}
}

// TestBigBuffersAreForBigAnswers: a small call never takes a big buffer, which
// left the next big one to make another (postmortem 680).
func TestBigBuffersAreForBigAnswers(t *testing.T) {
	const big = 300_000
	for range 20 {
		b := make([]byte, 0, big)
		putCallBuf(&b)
	}
	for _, size := range []int{0, 100, callBufSmall, callBufKeep + 1} {
		if bp := getCallBuf(size); cap(*bp) != callBufSmall {
			t.Fatalf("a call for %d bytes got a buffer of %d", size, cap(*bp))
		}
	}
	for _, size := range []int{callBufSmall + 1, big, big + 1, callBufKeep} {
		bp := getCallBuf(size)
		if cap(*bp) < size || len(*bp) != 0 {
			t.Fatalf("a call for %d bytes got a buffer of %d, %d used", size, cap(*bp), len(*bp))
		}
		putCallBuf(bp)
	}
}

// TestAnswerSizeFollowsTheLastAnswer: a method's buffer is sized from its
// last answer, and no other method's.
func TestAnswerSizeFollowsTheLastAnswer(t *testing.T) {
	c := &CoreClient{}
	if c.answerSize("terminal.list") != 0 {
		t.Fatal("a method never answered has no size")
	}
	c.noteAnswerSize("terminal.list", 800)
	c.noteAnswerSize("doc.get", 10)
	if got := c.answerSize("terminal.list"); got != 801+801/8 {
		t.Fatalf("terminal.list: %d", got)
	}
	c.noteAnswerSize("terminal.list", 80)
	if got := c.answerSize("terminal.list"); got != 81+81/8 {
		t.Fatalf("terminal.list after a smaller answer: %d", got)
	}
}
