// Package sysclip is system-clipboard.ts headless: the computer's
// clipboard text through the platform's own tools (pbcopy/pbpaste,
// PowerShell's Get/Set-Clipboard, wl-copy/wl-paste or xclip), for Remote
// Screen.
package sysclip

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// ToolTimeout is TOOL_TIMEOUT_MS.
const ToolTimeout = 3 * time.Second

// Tool is the reader's and the writer's command lines.
type Tool struct{ Read, Write []string }

// ToolFor is clipboardTool(platform, env).
func ToolFor(goos string, getenv func(string) string) Tool {
	switch goos {
	case "darwin":
		return Tool{Read: []string{"pbpaste"}, Write: []string{"pbcopy"}}
	case "windows":
		ps := func(script string) []string {
			return []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script}
		}
		return Tool{
			Read:  ps("[Console]::OutputEncoding=[Text.Encoding]::UTF8; $t=Get-Clipboard -Raw; if ($t) { [Console]::Out.Write($t) }"),
			Write: ps("[Console]::InputEncoding=[Text.Encoding]::UTF8; Set-Clipboard -Value ([Console]::In.ReadToEnd())"),
		}
	}
	if getenv("WAYLAND_DISPLAY") != "" {
		return Tool{Read: []string{"wl-paste", "--no-newline", "--type", "text"}, Write: []string{"wl-copy", "--type", "text/plain;charset=utf-8"}}
	}
	return Tool{Read: []string{"xclip", "-selection", "clipboard", "-o"}, Write: []string{"xclip", "-selection", "clipboard", "-i"}}
}

var utf8Re = lazyre.New(`(?i)utf-?8`)

// ToolEnv is toolEnv(): pbcopy and pbpaste read and write the locale's
// encoding, and a launchd start has no LANG, so without a UTF-8 locale
// LC_ALL is set to one.
func ToolEnv(environ []string) []string {
	get := func(k string) string {
		for i := len(environ) - 1; i >= 0; i-- {
			if v, ok := strings.CutPrefix(environ[i], k+"="); ok {
				return v
			}
		}
		return ""
	}
	// env.LC_ALL || env.LC_CTYPE || env.LANG: the first that is set.
	locale := get("LC_ALL")
	if locale == "" {
		locale = get("LC_CTYPE")
	}
	if locale == "" {
		locale = get("LANG")
	}
	out := append([]string(nil), environ...)
	if !utf8Re.MatchString(locale) {
		out = append(out, "LC_ALL=en_US.UTF-8")
	}
	return out
}

// Runner runs argv with env; input nil: the reader (stdin shut, stdout
// read), else the writer (input on stdin, stdout shut).
type Runner func(ctx context.Context, argv []string, env []string, input *string) (string, error)

// Clipboard is the computer's clipboard text.
type Clipboard struct {
	GOOS    string              // "" is runtime.GOOS
	Getenv  func(string) string // nil is os.Getenv
	Environ func() []string     // nil is os.Environ
	Run     Runner              // nil runs the tool
	Timeout time.Duration       // 0 is ToolTimeout
}

func (c *Clipboard) tool() Tool {
	goos, getenv := c.GOOS, c.Getenv
	if goos == "" {
		goos = runtime.GOOS
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	return ToolFor(goos, getenv)
}

func (c *Clipboard) run(ctx context.Context, argv []string, input *string) (string, error) {
	environ := os.Environ
	if c.Environ != nil {
		environ = c.Environ
	}
	run := c.Run
	if run == nil {
		run = runTool
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = ToolTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return run(ctx, argv, ToolEnv(environ()), input)
}

// Read is readClipboardText(): the text ("" when it holds none); false
// when it can't be read.
func (c *Clipboard) Read(ctx context.Context) (string, bool) {
	out, err := c.run(ctx, c.tool().Read, nil)
	if err != nil {
		return "", false
	}
	return out, true
}

// Write is writeClipboardText(text).
func (c *Clipboard) Write(ctx context.Context, text string) error {
	_, err := c.run(ctx, c.tool().Write, &text)
	return err
}

// runTool runs one tool. A writer's stdout stays shut: xclip and wl-copy
// leave a child behind to serve the selection, and it must not hold a
// pipe open.
func runTool(ctx context.Context, argv []string, env []string, input *string) (string, error) {
	if len(argv) == 0 {
		return "", errors.New("no clipboard tool")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = env
	hideWindow(cmd)
	var out bytes.Buffer
	if input != nil {
		cmd.Stdin = strings.NewReader(*input)
	} else {
		cmd.Stdout = &out
	}
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return "", fmt.Errorf("%s timed out", argv[0])
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return "", fmt.Errorf("%s exited with %d", argv[0], ee.ExitCode())
		}
		return "", err
	}
	return out.String(), nil
}
