package herdrtranscript

// Codex packs a rollout nothing was written to for some twelve days:
// rollout-….jsonl becomes rollout-….jsonl.zst, and its own list of threads
// goes on naming the .jsonl. It unpacks one in place when the session is
// resumed. What is read without resuming (looking into a past chat, the
// search in what was said) reads the packed file here.

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
)

const (
	// codexPacked is what Codex adds to a packed rollout's name.
	codexPacked = ".zst"
	// codexUnpackMost is the largest rollout unpacked to be looked into.
	codexUnpackMost = 2 << 30
	// codexUnpackedKept is how many unpacked ones are kept, and
	// codexUnpackedFor how long after they were last asked for.
	codexUnpackedKept = 6
	codexUnpackedFor  = 24 * time.Hour
)

var errCodexTooLarge = errors.New("this chat is too large to open")

func codexUnpacker(f io.Reader) (*zstd.Decoder, error) {
	return zstd.NewReader(f, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(128<<20))
}

// CodexUnpackedDir is where rollouts are unpacked to be looked into: a
// folder of this user's own, as they hold conversations.
func CodexUnpackedDir() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "alma", "codex-history")
}

var codexUnpacking sync.Mutex

// UnpackCodex is a plain copy in dir of the packed rollout file, made when
// it isn't there yet. Codex's own files are left as they are.
func UnpackCodex(file, dir string) (string, error) {
	if dir == "" {
		return "", errors.New("no folder to unpack the chat in")
	}
	st, err := os.Stat(file)
	if err != nil {
		return "", err
	}
	codexUnpacking.Lock()
	defer codexUnpacking.Unlock()
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%d", file, st.Size(), st.ModTime().UnixNano()))
	own := filepath.Join(dir, hex.EncodeToString(sum[:8]))
	out := filepath.Join(own, strings.TrimSuffix(filepath.Base(file), codexPacked))
	if !exists(out) {
		if err := os.MkdirAll(own, 0o700); err != nil {
			return "", err
		}
		if err := unpackCodexTo(file, out); err != nil {
			os.RemoveAll(own)
			return "", err
		}
	}
	now := time.Now()
	os.Chtimes(own, now, now)
	tidyCodexUnpacked(dir, now)
	return out, nil
}

func unpackCodexTo(file, out string) error {
	in, err := os.Open(file)
	if err != nil {
		return err
	}
	defer in.Close()
	z, err := codexUnpacker(in)
	if err != nil {
		return err
	}
	defer z.Close()
	tmp := out + "." + strconv.Itoa(os.Getpid()) + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(z, codexUnpackMost+1))
	if err == nil && n > codexUnpackMost {
		err = errCodexTooLarge
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(tmp, out)
	}
	return err
}

// tidyCodexUnpacked removes the copies nobody asked for lately.
func tidyCodexUnpacked(dir string, now time.Time) {
	type copied struct {
		path string
		used time.Time
	}
	var all []copied
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && e.IsDir() {
			all = append(all, copied{filepath.Join(dir, e.Name()), fi.ModTime()})
		}
	}
	slices.SortFunc(all, func(a, b copied) int {
		return cmp.Or(b.used.Compare(a.used), cmp.Compare(a.path, b.path))
	})
	for i, c := range all {
		if i >= codexUnpackedKept || now.Sub(c.used) > codexUnpackedFor {
			os.RemoveAll(c.path)
		}
	}
}

// PackedLines gives each complete line of the packed rollout file to fn,
// the first one first, until ctx ends or about most bytes were unpacked;
// cut is true when that left lines unread. Nothing is written, and only a
// line is in memory at a time; one longer than LinesBack takes is passed
// over. line is only good until fn returns.
func PackedLines(ctx context.Context, file string, most int64, fn func(line []byte)) (cut bool, err error) {
	f, err := os.Open(file)
	if err != nil {
		return false, err
	}
	defer f.Close()
	z, err := codexUnpacker(f)
	if err != nil {
		return false, err
	}
	defer z.Close()
	return packedLines(ctx, z, most, linesBackLine, fn)
}

func packedLines(ctx context.Context, from io.Reader, most, longest int64, fn func(line []byte)) (cut bool, err error) {
	r := bufio.NewReaderSize(from, 256*1024)
	var long []byte // a line larger than the reader's buffer, so far
	over, read := false, int64(0)
	for {
		if ctx.Err() != nil || read >= most {
			_, err := r.Peek(1)
			return err != io.EOF, nil
		}
		part, err := r.ReadSlice('\n')
		read += int64(len(part))
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			if over = over || int64(len(long)+len(part)) > longest; over {
				long = long[:0]
			} else {
				long = append(long, part...)
			}
			continue
		case errors.Is(err, io.EOF):
			return false, nil // a line without its end isn't complete
		case err != nil:
			return false, err
		}
		if !over {
			if len(long) > 0 {
				long = append(long, part...)
				part = long
			}
			if part = part[:len(part)-1]; len(part) > 0 {
				fn(part)
			}
		}
		over, long = false, long[:0]
	}
}
