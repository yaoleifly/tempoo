// Command almapack packages the native Alma app: the Go client built by
// mygo, with the Alma backend (the headless alma-server bundle, a Node
// runtime and the native modules built for it) inside, signed when an
// identity is configured, notarized when credentials are, and published as
// zips and electron-builder style update feeds on a channel of its own.
//
//	go run ./cmd/almapack -repo ~/alma -target darwin/arm64 -self-test
//
// See PACKAGING.md for the layout, the environment it reads, and the
// update channel.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type packer struct {
	wt       string // desktop-native module root
	repo     string // the Alma repo: bin/server.mjs, node_modules, resources
	goos     string
	goarch   string
	node     string // Node runtime to bundle
	version  string
	channel  string
	feedURL  string
	out      string
	identity string // macOS signing identity ("" = ad hoc)
	notes    string

	rebuildServer bool
	dmg           bool
	installer     bool
	selfTest      bool
	skipFeed      bool

	proj string // generated mygo project

	k2  k2Opts  // k2_main.go
	x4  x4Opts  // x4_*.go
	z1  z1Opts  // z1_electron.go
	gs1 gs1Opts // gs1_goserver.go
	m12 m12Opts // m12_macos12.go
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "almapack:", err)
		os.Exit(1)
	}
}

func run() error {
	p := &packer{}
	var target, notesFile, webOnly string
	flag.StringVar(&p.repo, "repo", os.Getenv("ALMA_REPO"), "the Alma repo with bin/server.mjs and node_modules (default $ALMA_REPO, else the parent of desktop-native)")
	flag.StringVar(&target, "target", runtime.GOOS+"/"+runtime.GOARCH, "GOOS/GOARCH to package")
	flag.StringVar(&p.node, "node", os.Getenv("ALMA_NODE"), "the Node binary to bundle (default $ALMA_NODE, else node on PATH); its ABI is the one the native modules are built for")
	flag.StringVar(&p.version, "version", os.Getenv("ALMA_NATIVE_VERSION"), "app version (default: the repo's package.json)")
	flag.StringVar(&p.channel, "channel", envOr("ALMA_UPDATE_CHANNEL", "latest"), "update channel: feeds are <channel>-mac.yml, <channel>.yml, <channel>-linux.yml")
	flag.StringVar(&p.feedURL, "feed-url", envOr("ALMA_UPDATE_URL", "https://github.com/yaoleifly/tempoo/releases/latest/download/"), "base URL of feeds and artifacts")
	flag.StringVar(&p.out, "out", "", "output directory (default <desktop-native>/build/package)")
	flag.StringVar(&notesFile, "notes", "", "release notes (Markdown file) for the feed")
	flag.BoolVar(&p.rebuildServer, "rebuild-server", false, "run `pnpm build:server` in the repo first (otherwise only when bin/server.mjs is missing)")
	flag.BoolVar(&p.dmg, "dmg", false, "also make a disk image (macOS)")
	flag.BoolVar(&p.installer, "installer", false, "also make the Windows installer (NSIS)")
	flag.BoolVar(&p.selfTest, "self-test", false, "run the packaged app's --self-test afterwards (host platform only)")
	flag.BoolVar(&p.skipFeed, "skip-feed", false, "do not write zips and feeds")
	flag.StringVar(&webOnly, "web-only", "", "only build the Web UI (the app for browsers) into this directory (web.go)")
	p.k2Flags()
	p.x4Flags()
	p.z1Flags()
	p.gs1Flags()
	p.m12Flags()
	flag.Parse()
	if done, err := p.k2Parsed(); done {
		return err
	}
	if done, err := p.x4Parsed(); done { // x4_sign.go
		return err
	}
	if done, err := p.m12Parsed(); done { // m12_macos12.go
		return err
	}

	var ok bool
	if p.goos, p.goarch, ok = strings.Cut(target, "/"); !ok {
		return fmt.Errorf("-target %q: want GOOS/GOARCH", target)
	}
	if p.goarch == "universal" {
		return errors.New("darwin/universal is not supported: the bundled Node and its native modules are per architecture; package arm64 and amd64 separately")
	}
	wt, err := moduleRoot()
	if err != nil {
		return err
	}
	p.wt = wt
	if p.repo == "" {
		p.repo = filepath.Dir(wt)
	}
	if p.repo, err = filepath.Abs(expandHome(p.repo)); err != nil {
		return err
	}
	if p.out == "" {
		p.out = filepath.Join(wt, "build", "package")
	}
	if p.out, err = filepath.Abs(p.out); err != nil {
		return err
	}
	if p.version == "" {
		if p.version, err = repoVersion(p.repo); err != nil {
			return err
		}
	}
	if webOnly != "" {
		dir, err := filepath.Abs(expandHome(webOnly))
		if err != nil {
			return err
		}
		return buildWeb(p.wt, dir, p.version) // web.go
	}
	if notesFile != "" {
		b, err := os.ReadFile(notesFile)
		if err != nil {
			return err
		}
		p.notes = string(b)
	}
	p.identity = firstEnv("ALMA_MAC_SIGN_IDENTITY", "CSC_NAME")
	if p.goos == "darwin" && p.identity == "" {
		logf("No ALMA_MAC_SIGN_IDENTITY: signing ad hoc (runs on this Mac only; no notarization)")
	}
	if err := p.x4SignPrepare(); err != nil { // x4_sign.go
		return err
	}
	if err := p.gb1RequireKey(); err != nil { // gb1_posthog.go
		return err
	}

	started := time.Now()
	if err := p.k2Prepare(); err != nil {
		return err
	}
	if err := p.ensureServer(); err != nil {
		return err
	}
	if err := p.stage(); err != nil {
		return err
	}
	app, err := p.build()
	if err != nil {
		return err
	}
	if err := p.k2CheckArch(app); err != nil {
		return err
	}
	if p.goos == "darwin" {
		if err := m12CheckApp(app); err != nil { // m12_macos12.go
			return err
		}
	}
	if p.goos == "darwin" {
		if err := p.notarize(app); err != nil {
			return err
		}
	}
	if !p.skipFeed {
		if err := p.release(app); err != nil {
			return err
		}
	}
	if p.selfTest {
		if err := p.runSelfTest(app); err != nil {
			return err
		}
	}
	logf("Packaged Alma %s for %s/%s in %s: %s", p.version, p.goos, p.goarch, time.Since(started).Round(time.Second), app)
	return nil
}

func logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "• "+format+"\n", args...)
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func expandHome(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return p
}

// moduleRoot finds desktop-native's go.mod above the working directory.
func moduleRoot() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for d := wd; ; d = filepath.Dir(d) {
		if b, err := os.ReadFile(filepath.Join(d, "go.mod")); err == nil && isAlmaModule(string(b)) {
			return d, nil
		}
		if filepath.Dir(d) == d {
			return "", errors.New("run almapack inside desktop-native")
		}
	}
}

// isAlmaModule reports whether a go.mod declares desktop-native's module. A
// Windows checkout has CRLF line ends (core.autocrlf), so lines are trimmed.
func isAlmaModule(gomod string) bool {
	for _, l := range strings.Split(gomod, "\n") {
		if strings.TrimSpace(l) == "module github.com/yetone/alma/desktop-native" {
			return true
		}
	}
	return false
}

func repoVersion(repo string) (string, error) {
	b, err := os.ReadFile(filepath.Join(repo, "package.json"))
	if err != nil {
		return "", fmt.Errorf("version: %w (pass -version)", err)
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(b, &pkg); err != nil || pkg.Version == "" {
		return "", fmt.Errorf("version: %s has none (pass -version)", filepath.Join(repo, "package.json"))
	}
	return pkg.Version, nil
}

// command runs name in dir, its output going to stderr.
func command(dir string, env []string, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", filepath.Base(name), strings.Join(args, " "), err)
	}
	return nil
}

func output(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w\n%s", filepath.Base(name), strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// build runs mygo on the generated project and returns the app: the .app
// bundle on macOS, the directory of the executable elsewhere.
func (p *packer) build() (string, error) {
	appOut := filepath.Join(p.out, "app")
	args := []string{"tool", "mygo", "build", "-platform", p.goos + "/" + p.goarch, "-skip-dmg", "-skip-notarize", "-o", appOut}
	if !p.installer {
		args = append(args, "-skip-installer")
	}
	if p.goos == "darwin" && p.identity != "" {
		args = append(args, "-sign", p.identity)
	}
	args = append(args, p.proj)
	logf("mygo build %s/%s", p.goos, p.goarch)
	env, gocmd := p.sr1Env()                                                                 // sr1_runtime.go: fewer wakeups at rest
	if err := command(p.wt, append(env, p.gb1PostHogEnv()...), gocmd, args...); err != nil { // gb1_posthog.go: the PostHog key
		return "", err
	}
	dir := filepath.Join(appOut, p.goos+"-"+p.goarch)
	if p.goos == "darwin" {
		app := filepath.Join(dir, envOr("TEMPOO_APP_NAME", "Tempoo")+".app")
		if !exists(app) {
			return "", fmt.Errorf("mygo made no %s", app)
		}
		return app, nil
	}
	return dir, nil
}

// exeIn is the app's executable.
func (p *packer) exeIn(app string) string {
	switch p.goos {
	case "darwin":
		return filepath.Join(app, "Contents", "MacOS", envOr("TEMPOO_APP_NAME", "Tempoo"))
	case "windows":
		return filepath.Join(app, "Alma.exe")
	}
	return filepath.Join(app, "alma")
}

func (p *packer) runSelfTest(app string) error {
	if p.goos != runtime.GOOS || p.goarch != runtime.GOARCH {
		logf("Skipping the self-test: %s/%s does not run here", p.goos, p.goarch)
		return nil
	}
	sandbox, err := os.MkdirTemp("", "almapack-selftest-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(sandbox)
	exe := p.exeIn(app)
	logf("%s --self-test (sandbox %s)", exe, sandbox)
	cmd := exec.Command(exe, "--self-test")
	cmd.Env = append(os.Environ(), "ALMA_SELFTEST_DATA_DIR="+sandbox, "ALMA_SELFTEST_REPORT="+filepath.Join(sandbox, "report.json"),
		"HOME="+filepath.Join(sandbox, "home"), "ALMA_PORT=", "ALMA_SERVER_CMD=", "ALMA_DATA_DIR=")
	os.MkdirAll(filepath.Join(sandbox, "home"), 0o755)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	err = cmd.Run()
	if b, rerr := os.ReadFile(filepath.Join(sandbox, "report.json")); rerr == nil && p.goos == "windows" {
		os.Stdout.Write(b) // a GUI executable has no console to print to
	}
	if err != nil {
		return fmt.Errorf("self-test: %w", err)
	}
	return nil
}
