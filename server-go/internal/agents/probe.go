package agents

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// maxBuffer is execFile's default maxBuffer (1024 * 1024 bytes per stream).
const maxBuffer = 1024 * 1024

// capBuffer keeps at most maxBuffer bytes and remembers an overflow. Its
// buffer has a name on purpose: embedded, its ReadFrom would show, and
// os/exec copies with that and never calls Write (postmortem 750).
type capBuffer struct {
	buf  bytes.Buffer
	over bool
}

func (b *capBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > maxBuffer {
		b.over = true
		return len(p), nil
	}
	return b.buf.Write(p)
}

// probe is promisify(execFile)(name, args, { encoding: 'utf-8', timeout }):
// ok is false where execFile rejects (a spawn error, a non-zero exit, a
// signal, the timeout's SIGTERM); sure is false where its answer might
// differ (an overflowing stream, which Node kills the child over, or output
// that is not UTF-8, which Node decodes with U+FFFD).
func probe(ctx context.Context, name string, args []string, timeout time.Duration) (stdout []byte, ok, sure bool) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Cancel = func() error {
		if runtime.GOOS == "windows" {
			return cmd.Process.Kill() // libuv's SIGTERM is TerminateProcess there
		}
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	hideWindow(cmd)
	cmd.WaitDelay = 2 * time.Second
	var out, errOut capBuffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	err := cmd.Run()
	if out.over || errOut.over {
		return nil, false, false
	}
	if err != nil {
		return nil, false, true
	}
	if !utf8.Valid(out.buf.Bytes()) {
		return nil, false, false
	}
	return out.buf.Bytes(), true, true
}

// winSpawnTarget is the file execFile(p) starts on Windows (G305): a .bat
// or .cmd is refused (EINVAL, as Node has done since 18.20.2), and libuv's
// search_path tries p itself only when its name has an extension (a dot
// with something after the first one), then p.com and p.exe. ok is false
// where the spawn fails before any run.
func winSpawnTarget(p string) (string, bool) {
	name := filepath.Base(p)
	ext := strings.ToLower(filepath.Ext(strings.TrimRight(name, " \t.")))
	if ext == ".bat" || ext == ".cmd" {
		return "", false
	}
	var candidates []string
	if i := strings.IndexByte(name, '.'); i >= 0 && i < len(name)-1 {
		candidates = append(candidates, p)
	}
	candidates = append(candidates, p+".com", p+".exe")
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c, true
		}
	}
	return "", false
}
