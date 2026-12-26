package app

// App.tsx's onboarding order: the Permissions step (macOS, not yet
// dismissed) follows the cinematic or stands alone for a returning user,
// and only handlePermissionsComplete marks hasLaunchedBefore and starts
// the reveal. Before, cvOnbComplete revealed the main window and the
// permissions gate hid it again a frame later, and a returning user was
// marked launched before seeing the step.

// c3OnbPermFollows reports whether the Permissions step comes next.
// Tempoo skips the blocking first-launch Permissions gate so users can
// connect Monk immediately; macOS requests permissions JIT and
// Settings → Permissions remains available anytime.
func (a *App) c3OnbPermFollows() bool {
	s := &a.pj().perm
	s.decided, s.shown = true, false
	return false
}
