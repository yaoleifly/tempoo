package screenlive

import (
	"context"
	"os/exec"
	"runtime"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The Mac's own "Require password after screen saver begins or display is
// turned off" setting (System Settings > Lock Screen), as `sysadminctl
// -screenLock status` reports it (screenLockSetting.ts). A Mac set to
// "Never" never locks by itself, so Alma must not lock it either when the
// phone that unlocked it goes away.

var (
	screenLockOffRe = lazyre.New(`(?i)screenLock is off\b`)
	screenLockOnRe  = lazyre.New(`(?i)screenLock delay is (immediate|\d+ seconds?)`)
)

// ParseScreenLockStatus is parseScreenLockStatus: sysadminctl writes its
// answer to stderr, timestamped like NSLog. "off", "on" or "unknown".
func ParseScreenLockStatus(output string) string {
	if screenLockOffRe.MatchString(output) {
		return "off"
	}
	if screenLockOnRe.MatchString(output) {
		return "on"
	}
	return "unknown"
}

// ReadScreenLockSetting is readScreenLockSetting(): run is sysadminctl's
// stdout and stderr together (nil: the real one, three seconds at most).
func ReadScreenLockSetting(ctx context.Context, goos string, run func(ctx context.Context) string) string {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos != "darwin" {
		return "unknown"
	}
	if run == nil {
		run = sysadminctlScreenLock
	}
	return ParseScreenLockStatus(run(ctx))
}

func sysadminctlScreenLock(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "/usr/sbin/sysadminctl", "-screenLock", "status").CombinedOutput()
	return string(out)
}
