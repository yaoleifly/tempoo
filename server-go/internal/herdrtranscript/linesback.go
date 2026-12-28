package herdrtranscript

import (
	"bytes"
	"context"
	"os"
)

const (
	linesBackChunk = 2 * mb
	// linesSinceChunk is the least LinesSince reads at a time.
	linesSinceChunk = 64 * 1024
	// linesBackLine is the most LinesBack holds for one line: a longer one
	// is pictures or a huge result, and is passed over.
	linesBackLine = 32 * mb
)

// LinesBack gives each complete line of the file to fn, the last one
// first, until fn answers false, ctx ends, or about most bytes were read.
// cut is true when lines at the start of the file were not read. Only a
// stretch of the file is in memory at a time: a session can be larger than
// the computer's memory. line is only good until fn returns.
func (t *Transcript) LinesBack(ctx context.Context, most int64, fn func(line []byte) bool) (cut bool, err error) {
	return t.linesBack(ctx, most, linesBackChunk, linesBackLine, func(line []byte, _ int64) bool { return fn(line) })
}

// LinesBackAt is LinesBack that also tells fn where each line ends in the
// file: just after its newline, as ReadBefore takes it.
func (t *Transcript) LinesBackAt(ctx context.Context, most int64, fn func(line []byte, end int64) bool) (cut bool, err error) {
	return t.linesBack(ctx, most, linesBackChunk, linesBackLine, fn)
}

// LinesSince gives fn the complete lines that end past from, the last one
// first, until it answers false: what was written to a file that had from
// bytes. It reads little more than that.
func (t *Transcript) LinesSince(ctx context.Context, from int64, fn func(line []byte) bool) error {
	st, err := os.Stat(t.Path)
	if err != nil {
		return err
	}
	stretch := min(linesBackChunk, max(linesSinceChunk, st.Size()-from+1))
	_, err = t.linesBack(ctx, st.Size(), stretch, linesBackLine, func(line []byte, end int64) bool {
		return end > from && fn(line)
	})
	return err
}

func (t *Transcript) linesBack(ctx context.Context, most, stretch, longest int64, fn func(line []byte, end int64) bool) (cut bool, err error) {
	f, err := os.Open(t.Path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	end, err := size(f)
	if err != nil {
		return false, err
	}
	if end, err = completeLinesEnd(f, end); err != nil {
		return false, err
	}
	var buf []byte
	chunk, floor := stretch, max(0, end-most)
	over := false // the line that ends at end is too long, and is passed over
	for end > 0 {
		if ctx.Err() != nil || end <= floor {
			return true, nil
		}
		lo := max(0, end-chunk)
		if n := end - lo; int64(cap(buf)) < n {
			buf = make([]byte, n)
		}
		b := buf[:end-lo]
		if _, err := f.ReadAt(b, lo); err != nil {
			return false, err
		}
		if over {
			// Back to where the long line begins; the lines before it are read.
			i := bytes.LastIndexByte(b, '\n')
			over, end = i < 0, lo+int64(i+1)
			continue
		}
		// What stands before the first newline is the end of a line that
		// begins in the stretch before.
		first := 0
		if lo > 0 {
			i := bytes.IndexByte(b[:len(b)-1], '\n')
			if i < 0 {
				if chunk *= 4; chunk > longest {
					over, chunk, end = true, stretch, lo
				}
				continue
			}
			first = i + 1
		}
		for hi := len(b) - 1; hi >= first; {
			from := max(first, bytes.LastIndexByte(b[:hi], '\n')+1)
			if from < hi && !fn(b[from:hi], lo+int64(hi)+1) {
				return false, nil
			}
			hi = from - 1
		}
		end, chunk = lo+int64(first), stretch
	}
	return false, nil
}
