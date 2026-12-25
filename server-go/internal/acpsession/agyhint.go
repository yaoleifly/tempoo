package acpsession

import (
	"errors"
	"strings"

	"github.com/yetone/alma/server-go/ai/acp"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

var fileNotFoundRE = lazyre.New(`(?m)\bFile not found:[ \t]*(.*)$`)

// AgyAcpMissingCliHint is acp-startup-error.ts's agyAcpMissingCliHint: what
// to do when the agy-acp adapter's PTY spawn of the Antigravity CLI fails
// ("Internal error: File not found: " — node-pty's Windows ConPTY, X:
// @involvements); "" for any other command or message.
func AgyAcpMissingCliHint(command, message string) string {
	if shimExtRE.ReplaceAllString(lastPathSegment(command), "") != "agy-acp" {
		return ""
	}
	m := fileNotFoundRE.FindStringSubmatch(message)
	if m == nil {
		return ""
	}
	where := " (agy.exe)"
	if file := strings.TrimSpace(m[1]); file != "" {
		where = ` at "` + file + `"`
	}
	return "The agy-acp adapter could not find the Antigravity CLI" + where + ". Install it from https://antigravity.google/cli and run `agy` once to sign in, or set AGY_BIN to the full path of agy.exe."
}

type hintedError struct {
	error
	msg string
}

func (e *hintedError) Error() string { return e.msg }
func (e *hintedError) Unwrap() error { return e.error }

// WithAgyAcpHint is acpStreamError's hint half: an agy-acp turn that could not
// find the CLI says how to fix it. An agent's JSON-RPC error keeps its code,
// its message now the full detail plus the hint; anything else is returned
// as is.
func WithAgyAcpHint(err error, command string) error {
	if err == nil {
		return nil
	}
	var re *acp.RequestError
	if errors.As(err, &re) {
		detail := re.Detail()
		if hint := AgyAcpMissingCliHint(command, detail); hint != "" {
			return &acp.RequestError{Code: re.Code, Message: strings.TrimRight(detail, " \t\r\n") + "\n" + hint}
		}
		return err
	}
	if hint := AgyAcpMissingCliHint(command, err.Error()); hint != "" {
		return &hintedError{err, strings.TrimRight(err.Error(), " \t\r\n") + "\n" + hint}
	}
	return err
}
