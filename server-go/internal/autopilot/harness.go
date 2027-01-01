package autopilot

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// VerifyOutput captures the structured result of one host-side verification run.
type VerifyOutput struct {
	ExitCode   int
	TimedOut   bool
	DurationMs int64
	LogTail    string
	FullOutput string
	LogPath    string
}

// RunVerify runs spec.Command inside worktreeDir (or its safe relative spec.Cwd),
// writes capped output to logPath, and hard-kills the process group on timeout.
func RunVerify(ctx context.Context, worktreeDir string, spec VerifySpec, extraEnv map[string]string, logPath string) (VerifyOutput, error) {
	if strings.TrimSpace(spec.Command) == "" {
		return VerifyOutput{}, errors.New("verify command is empty")
	}
	runDir := worktreeDir
	if rel := strings.TrimSpace(spec.Cwd); rel != "" {
		clean := filepath.Clean(rel)
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return VerifyOutput{}, errors.New("verify cwd must stay inside the repository")
		}
		runDir = filepath.Join(worktreeDir, clean)
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("cmd", "/C", spec.Command)
	} else {
		cmd = exec.Command("sh", "-c", spec.Command)
	}
	cmd.Dir = runDir
	env := append([]string(nil), os.Environ()...)
	for k, v := range extraEnv {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	setProcGroup(cmd)

	buf := &cappedBuffer{max: MaxLogBytes, head: 512 * 1024}
	cmd.Stdout = buf
	cmd.Stderr = buf

	start := time.Now()
	timedOut, runErr := waitCmdWithTimeout(ctx, cmd, spec.EffectiveTimeout())
	dur := time.Since(start).Milliseconds()

	raw := buf.Bytes()
	if logPath != "" {
		_ = os.MkdirAll(filepath.Dir(logPath), 0o755)
		_ = os.WriteFile(logPath, raw, 0o644)
	}

	exitCode := 0
	if timedOut {
		exitCode = 124
	} else if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			exitCode = ee.ExitCode()
		} else {
			exitCode = 1
		}
	}

	text := string(raw)
	return VerifyOutput{
		ExitCode:   exitCode,
		TimedOut:   timedOut,
		DurationMs: dur,
		LogTail:    tailLines(text, 35),
		FullOutput: text,
		LogPath:    logPath,
	}, nil
}

// cappedBuffer retains up to max bytes: first `head` bytes + rolling tail of remaining bytes.
type cappedBuffer struct {
	max, head int
	prefix    bytes.Buffer
	tail      []byte
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if !c.truncated && c.prefix.Len()+len(p) <= c.max {
		c.prefix.Write(p)
		return n, nil
	}
	if !c.truncated {
		all := append(c.prefix.Bytes(), p...)
		c.prefix.Reset()
		c.prefix.Write(all[:min(c.head, len(all))])
		tailCap := max(1024, c.max-c.head)
		if len(all) > tailCap {
			c.tail = append([]byte(nil), all[len(all)-tailCap:]...)
		} else {
			c.tail = append([]byte(nil), all...)
		}
		c.truncated = true
		return n, nil
	}
	tailCap := max(1024, c.max-c.head)
	c.tail = append(c.tail, p...)
	if len(c.tail) > tailCap {
		c.tail = c.tail[len(c.tail)-tailCap:]
	}
	return n, nil
}

func (c *cappedBuffer) Bytes() []byte {
	if !c.truncated {
		return c.prefix.Bytes()
	}
	var out bytes.Buffer
	out.Write(c.prefix.Bytes())
	out.WriteString("\n... [log truncated by Alma Autopilot] ...\n")
	out.Write(c.tail)
	return out.Bytes()
}

func tailLines(s string, maxLines int) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var clean []string
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			clean = append(clean, l)
		}
	}
	if len(clean) > maxLines {
		clean = clean[len(clean)-maxLines:]
	}
	return strings.Join(clean, "\n")
}
