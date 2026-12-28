package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"
)

// sr1: the desktop app's Go runtime lets go of the main thread's slot sooner
// (postmortem 660).
//
// The window's main thread lives in the system's run loop, for Go a system
// call that never ends. Whenever the thread did something in Go, a frame, a
// timer, an answer handed to it, it goes back into the run loop still holding
// its processor (P). The runtime's monitor thread takes the P back from there
// after 10 ms, and until then it may not sleep: it wakes every 20 µs, then
// every 40, 80, …, some 58 times for each of those little pieces of work.
// A resting window woke the computer 340 times a second that way, nearly all
// of it the monitor's.
//
// Nothing in the runtime's settings changes those 10 ms, so the build replaces
// the one line that has them. Only when is changed: a P is taken back that way
// after 20 µs already, as soon as another goroutine waits for one.

// sr1Old is the line's condition in Go's src/runtime/proc.go, sr1New ours.
const (
	sr1Old = "pd.syscallwhen+10*1000*1000 > now"
	sr1New = "pd.syscallwhen+100*1000 > now"
)

// sr1Patch returns proc.go with the shorter wait, false when it does not have
// the line just once: another Go, to be looked at again.
func sr1Patch(proc []byte) ([]byte, bool) {
	if bytes.Count(proc, []byte(sr1Old)) != 1 {
		return nil, false
	}
	return bytes.Replace(proc, []byte(sr1Old), []byte(sr1New), 1), true
}

// sr1Env returns the environment that builds the app with the patched runtime
// (go build's -overlay), and the go to run. The build is the plain one, with a
// line in the log, when that cannot be: the app works the same, it only wakes
// the computer more.
func (p *packer) sr1Env() (env []string, gocmd string) {
	env, gocmd, err := sr1Overlay(p.wt, filepath.Join(p.out, "runtime"))
	if err != nil {
		logf("Warning: the app is built with Go's own runtime: %v", err)
		return nil, "go"
	}
	logf("The app's Go runtime frees the main thread's processor after 100 µs")
	return env, gocmd
}

func sr1Overlay(proj, dir string) (env []string, gocmd string, err error) {
	cmd := exec.Command("go", "env", "-json", "GOROOT", "GOMODCACHE", "GOFLAGS")
	cmd.Dir = proj
	out, err := cmd.Output()
	if err != nil {
		return nil, "", err
	}
	var vars struct{ GOROOT, GOMODCACHE, GOFLAGS string }
	if err := json.Unmarshal(out, &vars); err != nil {
		return nil, "", err
	}
	goroot, modcache, flags := vars.GOROOT, vars.GOMODCACHE, vars.GOFLAGS
	proc, err := os.ReadFile(filepath.Join(goroot, "src", "runtime", "proc.go"))
	if err != nil {
		return nil, "", err
	}
	patched, ok := sr1Patch(proc)
	if !ok {
		return nil, "", fmt.Errorf("%s has no line %q to replace", filepath.Join(goroot, "src", "runtime", "proc.go"), sr1Old)
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return nil, "", err
	}
	if strings.ContainsFunc(dir, unicode.IsSpace) { // GOFLAGS cannot quote
		return nil, "", fmt.Errorf("%q has a space", dir)
	}
	if err := os.RemoveAll(dir); err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, "", err
	}
	gocmd = "go"
	if rel, err := filepath.Rel(modcache, goroot); err == nil && modcache != "" && filepath.IsLocal(rel) {
		// A toolchain go fetched by itself, among the modules, whose files go
		// refuses to replace: it is taken through a link that lies outside.
		link := filepath.Join(dir, "go")
		if err := os.Symlink(goroot, link); err != nil {
			return nil, "", err
		}
		goroot, gocmd = link, filepath.Join(link, "bin", "go")
		env = append(env, "GOROOT="+link, "GOTOOLCHAIN=local",
			"PATH="+filepath.Join(link, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	src := filepath.Join(dir, "proc.go")
	if err := os.WriteFile(src, patched, 0o644); err != nil {
		return nil, "", err
	}
	list, err := json.Marshal(map[string]any{"Replace": map[string]string{
		filepath.Join(goroot, "src", "runtime", "proc.go"): src,
	}})
	if err != nil {
		return nil, "", err
	}
	overlay := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(overlay, list, 0o644); err != nil {
		return nil, "", err
	}
	return append(env, "GOFLAGS="+strings.TrimSpace(flags+" -overlay="+overlay)), gocmd, nil
}
