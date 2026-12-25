package app

// BashOutput's card: a background shell's read as a terminal, not as its
// JSON (Discord, tangcuyu: "查看 shell 输出" showed bash_id and timeout,
// then {"exitCode": null, "running": true, "stderr": "", …}). One quiet
// status line — Running, Done, Exit code 1, Timed out, Killed by SIGTERM,
// and how long it ran — then stdout, with stderr in red.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// msgShellRead is BashOutput's result (electron/tools/bashOutput.ts).
type msgShellRead struct {
	Stdout          string  `json:"stdout"`
	Stderr          string  `json:"stderr"`
	StdoutTruncated bool    `json:"stdoutTruncated"`
	StderrTruncated bool    `json:"stderrTruncated"`
	Running         bool    `json:"running"`
	ExitCode        *int    `json:"exitCode"`
	Signal          *string `json:"signal"`
	StartedAt       string  `json:"startedAt"`
	FinishedAt      *string `json:"finishedAt"`
	TimedOut        bool    `json:"timedOut"`
}

var (
	// outputBudget.ts bufferOverflowNotice: the shell buffer dropped the head.
	msgShellOverflow = lazyre.New(`(?s)^\.\.\. \[this command has produced more than \d+ characters of (?:stdout|stderr);.*?\] \.\.\.\n*`)
	// outputBudget.ts clipOutputForModel: the middle was cut to fit the budget.
	msgShellElided = lazyre.New(`(?s)\n*\.\.\. \[\d+ characters \(\d+ lines\) elided from the middle of this output.*?\] \.\.\.\n*`)
)

// msgShellText is one stream as a person reads it: the notices written
// for the model become a quiet "…", colour codes go, and the trailing
// newline does not draw an empty line.
func msgShellText(s string) string {
	s = msgShellOverflow.ReplaceAllString(s, "")
	s = msgShellElided.ReplaceAllString(s, "\n…\n")
	s = y1ANSI.ReplaceAllString(s, "")
	return strings.TrimRight(s, "\r\n")
}

// msgShellReadOf decodes a BashOutput result; false for any other shape,
// which keeps the generic Arguments and Result view.
func msgShellReadOf(raw json.RawMessage) (msgShellRead, bool) {
	var r msgShellRead
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return r, false
	}
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &keys) != nil {
		return r, false
	}
	if _, ok := keys["running"]; !ok {
		return r, false
	}
	if _, ok := keys["stdout"]; !ok {
		return r, false
	}
	if json.Unmarshal(raw, &r) != nil {
		return r, false
	}
	r.Stdout, r.Stderr = msgShellText(r.Stdout), msgShellText(r.Stderr)
	return r, true
}

// msgShellDuration is a run's length: 0.4s, 12s, 3m 5s, 1h 2m.
func msgShellDuration(d time.Duration) string {
	switch {
	case d < 0:
		return ""
	case d < 10*time.Second:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
}

// msgShellElapsed is how long a finished shell ran; "" while it runs (the
// read is a snapshot, so a clock from its start to now would mislead).
func msgShellElapsed(r msgShellRead) string {
	if r.Running || r.FinishedAt == nil {
		return ""
	}
	start, err1 := time.Parse(time.RFC3339Nano, r.StartedAt)
	end, err2 := time.Parse(time.RFC3339Nano, *r.FinishedAt)
	if err1 != nil || err2 != nil {
		return ""
	}
	return msgShellDuration(end.Sub(start))
}

// msgShellStatus is the card's one line, and whether it reads as a failure.
func msgShellStatus(r msgShellRead) (string, bool) {
	var s string
	bad := false
	switch {
	case r.Running:
		s = i18n.T("toolBlock.shell.running", "Running")
	case r.TimedOut:
		s, bad = i18n.T("toolBlock.shell.timedOut", "Timed out"), true
	case r.Signal != nil && *r.Signal != "":
		s, bad = i18n.T("toolBlock.shell.killed", "Killed by {{signal}}", "signal", *r.Signal), true
	case r.ExitCode != nil && *r.ExitCode != 0:
		s, bad = i18n.T("toolBlock.shell.exitCode", "Exit code {{code}}", "code", fmt.Sprint(*r.ExitCode)), true
	default:
		s = i18n.T("toolBlock.shell.done", "Done")
	}
	if d := msgShellElapsed(r); d != "" {
		s += " · " + d
	}
	if r.Stdout == "" && r.Stderr == "" {
		s += " · " + i18n.T("toolBlock.noOutput", "No output")
	}
	return s, bad
}

// msgBashOutputBare draws BashOutput in msgBashBare's frame; false when
// the result is not a shell read.
func (a *App) msgBashOutputBare(c *ui.Context, p *theme.Palette, pt *api.Part) bool {
	r, ok := msgShellReadOf(pt.Output)
	if !ok && pt.ErrorText == "" && len(bytes.TrimSpace(pt.Output)) > 0 {
		return false
	}
	mono := func(s string, fg ui.Color) ui.Element {
		return ui.Text(c, s).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(fg).Selectable()
	}
	ui.Column(c).Margin(3.25, 0).Radius(radiusMd).Border(1, p.Border.Alpha(.6)).Background(p.Muted.Alpha(.3)).Clip().Children(func() {
		if pt.ErrorText != "" {
			ui.Column(c).Padding(6.5, 9.75).Children(func() { mono(pt.ErrorText, msgRed(p)) })
			return
		}
		if !ok {
			ui.Column(c).Padding(6.5, 9.75).Children(func() {
				mono(i18n.T("toolBlock.shell.waiting", "Waiting for output"), p.MutedForeground)
			})
			return
		}
		status, bad := msgShellStatus(r)
		fg := p.Foreground.Alpha(.9)
		if bad {
			fg = msgRed(p)
		}
		ui.Column(c).Padding(6.5, 9.75).Gap(3.25).Children(func() {
			if sh, ok := msgShellCmdOf(pt); ok && sh.command != "" { // msg_shellcmd.go
				cmd, _ := clipChars(sh.command, 400)
				mono("$ "+cmd, p.MutedForeground)
			}
			mono(status, fg)
		})
		if r.Stdout == "" && r.Stderr == "" {
			return
		}
		ui.Scroll(c).MaxHeight(234).BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(.5)).Children(func() {
			ui.Column(c).Padding(6.5, 9.75).Gap(3.25).Children(func() {
				if r.StdoutTruncated || r.StderrTruncated {
					mono(i18n.T("toolBlock.shell.partial", "… only part of the output is shown"), p.MutedForeground.Alpha(.7))
				}
				for _, s := range []struct {
					text string
					fg   ui.Color
				}{{r.Stdout, p.MutedForeground}, {r.Stderr, msgRed(p)}} {
					if s.text == "" {
						continue
					}
					shown, cut := msgBashTail(s.text)
					if cut > 0 {
						mono(i18n.T("toolBlock.earlierOutput", "… {{size}} earlier output not shown", "size", w6FormatBytes(cut)), p.MutedForeground.Alpha(.7))
					}
					monoLinked(c, p, shown, textXs, lhXs, s.fg) // codeurl.go
				}
			})
		})
	})
	return true
}
