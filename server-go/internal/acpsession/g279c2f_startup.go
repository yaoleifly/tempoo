package acpsession

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// G279c-2f: acpStartupErrorText and remoteAcpExitHint
// (acp-startup-error.ts, acp-remote-launch.ts).

var (
	ansiRE          = lazyre.New("\x1b\\[[0-9;?]*[ -/]*[@-~]")
	npmNoiseRE      = lazyre.New(`^npm (warn|notice|WARN|NOTICE)\b`)
	startupErrorRE  = lazyre.New(`(?i)\b(error|fatal|panic|exception|failed|unknown variant)\b`)
	startupMaxChars = 600
)

// StartupErrorText is acpStartupErrorText: the part of an agent's stderr
// worth showing — its error lines (or its last lines when it has none),
// npm's notices only when nothing else was said; "" for nothing.
func StartupErrorText(stderr string) string {
	var lines []string
	for _, l := range strings.Split(ansiRE.ReplaceAllString(stderr, ""), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	var own []string
	for _, l := range lines {
		if !npmNoiseRE.MatchString(l) {
			own = append(own, l)
		}
	}
	pool := lines
	if len(own) > 0 {
		pool = own
	}
	var errs []string
	for _, l := range pool {
		if startupErrorRE.MatchString(l) {
			errs = append(errs, l)
		}
	}
	if len(errs) > 0 {
		pool = errs
	}
	if len(pool) > 3 {
		pool = pool[len(pool)-3:]
	}
	picked := []rune(strings.Join(pool, "\n"))
	if len(picked) > startupMaxChars {
		return "…" + string(picked[len(picked)-startupMaxChars:])
	}
	return string(picked)
}

// RemoteExitHint is remoteAcpExitHint: what ssh's exit code says when an
// SSH project's agent ended before it answered ("" for nothing).
func RemoteExitHint(code int, command, target string) string {
	switch code {
	case 127:
		return `"` + command + `" was not found on ` + target + ". Install it there (an SSH project's agent runs on its host), or open the project locally."
	case 97:
		return "The project folder is not on " + target + "."
	case 255:
		return "ssh could not connect to " + target + "."
	}
	return ""
}
