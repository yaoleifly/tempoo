package sidecar

import (
	"context"
	"log"
	"strings"
)

// resolveLaunch is Resolve; tests override it to start a bundled server
// without changing the test binary's location.
var resolveLaunch = Resolve

// Problem is what an update left undone in the bundled server. The zero
// value is a whole install.
type Problem struct {
	// Stale is the running Go server's version when the update left an
	// older one behind (on Windows a server still running is a locked file).
	Stale string
	// Missing: the bundle has no Go server, so Node runs alone, without
	// bots, rooms and the rest only the Go server has.
	Missing bool
}

// checkServerVersion checks the newly started server's /api/health metadata
// (and the bundle's VERSION / lib/server.mjs headers) against the expected app
// version, and reports a partial update. The server stays as it is: a Go
// server of an earlier version still answers for everything it knows, and
// Node alone, which used to take its place, has no bots, no rooms and none of
// the Go server's other routes (postmortem 562).
func (s *Server) checkServerVersion(ctx context.Context, l *Launch, opts Options) Problem {
	if l == nil {
		return Problem{}
	}
	expected := strings.TrimSpace(opts.AppVersion)
	bundleVer := ""
	scriptVer := ""
	if l.Bundled && l.BundleDir != "" {
		bundleVer = BundleVersion(l.BundleDir)
		scriptVer = ServerScriptVersion(l.BundleDir)
		if expected == "" {
			expected = bundleVer
		}
		if opts.AppVersion != "" && bundleVer != "" && bundleVer != expected {
			log.Printf("backend: ERROR: bundle VERSION %q does not match app version %q (bundle=%q); partial or stale install detected",
				bundleVer, expected, l.BundleDir)
		}
		if expected != "" && scriptVer != "" && scriptVer != expected {
			log.Printf("backend: ERROR: bundle lib/server.mjs version %q does not match expected version %q (bundle=%q); partial or stale install detected",
				scriptVer, expected, l.BundleDir)
		}
	}

	if l.GoMissing {
		log.Printf("backend: ERROR: the bundle has no Go server (%q); Node runs alone, without bots, rooms and the rest of the Go server's routes", l.BundleDir)
		return Problem{Missing: true}
	}

	h, ok := ProbeHealth(ctx, s.base())
	if !ok {
		return Problem{}
	}

	goMismatch := h.VersionMismatch || (expected != "" && h.GoVersion != "" && h.GoVersion != expected)
	if goMismatch && bundleVer != "" && h.GoVersion == bundleVer && (scriptVer == "" || scriptVer == bundleVer) {
		// The install was replaced under the running app (a package manager,
		// or an update waiting for the app to quit): the server is whole, it
		// is the app that is older. Node alone has no bots or rooms.
		log.Printf("backend: the installed server is %s, this app is still %s; it takes over at the next start", bundleVer, expected)
		return Problem{}
	}
	if goMismatch {
		log.Printf("backend: ERROR: Go server binary version %q does not match expected version %q (health version=%q, versionMismatch=%v, binary=%q); partial or stale install detected",
			h.GoVersion, expected, h.Version, h.VersionMismatch, l.Name)
		if l.GoServer && h.GoVersion != "" {
			return Problem{Stale: h.GoVersion}
		}
		return Problem{}
	}

	if l.Bundled && l.GoServer && expected != "" && h.GoVersion == "" {
		log.Printf("backend: WARNING: bundled Go server %q did not report goVersion in /api/health (expected %q, health version=%q); binary may be from an older release or an unstamped build",
			l.Name, expected, h.Version)
		return Problem{}
	}

	if h.GoVersion != "" {
		log.Printf("backend: alma-server ready on %s (version=%q, goVersion=%q)", s.base(), h.Version, h.GoVersion)
	}
	return Problem{}
}
