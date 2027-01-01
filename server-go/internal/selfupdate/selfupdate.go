// Package selfupdate is the Go port of electron/headless/self-update.ts
// (G182): a standalone alma-server started by its Linux package's launcher
// keeps itself up to date.
//
// The launcher (bin/alma-server, alma-server-launcher.sh) runs the newest
// valid copy of the server on the machine, its own or one this updater put
// in <data dir>/server/versions/<version>/, and starts it again when the
// server exits with RelaunchExitCode. It says where the versions go
// (ALMA_SERVER_VERSIONS) and which copy runs (ALMA_SERVER_HOME).
//
//   - Every 30 minutes (the first a minute after start) the updater asks
//     GitHub for the latest yetone/alma-releases release (not a draft or a
//     prerelease, a vX.Y.Z tag) and takes alma-server-X.Y.Z-linux-<arch>.tar.gz.
//   - It downloads it next to the versions, checks its size and the sha256
//     GitHub publishes for it, unpacks it, runs its --version, and moves it
//     into versions/<X.Y.Z> in one rename.
//   - With nobody to click Restart, it restarts into it once nothing would
//     be cut off: no reply running, no scheduled task due within two
//     minutes, no herdr agent at work.
//   - A version that ran for HealthyAfter is marked good (.ok); the
//     launcher marks one that failed before that bad (<version>.bad), and
//     the updater never takes a bad version again.
//
// Node ran it, so a launcher-started server kept Node awake for it; the Go
// server now runs it itself (server/g182_selfupdate.go).
//
// Known differences: a file-system error reads as Go's message, not
// Node's (EACCES: …), and a network failure reads "fetch failed" as
// undici's does, without its cause.
package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	RelaunchExitCode   = 75
	CheckEvery         = 30 * time.Minute
	FirstCheck         = time.Minute
	InstallTick        = 15 * time.Second
	CronMargin         = 2 * time.Minute
	HealthyAfter       = 30 * time.Second
	DefaultReleasesURL = "https://api.github.com/repos/yetone/alma-releases/releases/latest"

	// FeedURL is the same object from where the packages themselves are.
	// GitHub answers 60 requests an hour from one address, and servers
	// behind a shared one were told HTTP 403 (Discord: Zhu_Low_Key).
	FeedURL  = "https://updates.alma.now/latest-server.json"
	feedWait = 10 * time.Second
)

// Mode is AutoMode.
type Mode string

const (
	ModeInstall  Mode = "install"
	ModeDownload Mode = "download"
	ModeOff      Mode = "off"
)

// ModeOf is autoModeOf: ALMA_AUTO_UPDATE first, then the settings'
// general section.
func ModeOf(env string, general *jsonx.Object) Mode {
	switch strings.ToLower(jsonx.TrimJS(env)) {
	case "0", "off", "false", "no", "manual":
		return ModeOff
	case "download":
		return ModeDownload
	case "1", "on", "true", "yes", "install":
		return ModeInstall
	}
	if general != nil {
		if general.Val("updateSchedule") == "manual" {
			return ModeOff
		}
		if general.Val("autoRestartUpdates") == false {
			return ModeDownload
		}
	}
	return ModeInstall
}

var versionRe = lazyre.New(`^v?(\d+)\.(\d+)\.(\d+)$`)

// ParseVersion is parseVersion: X.Y.Z (a leading v allowed) as numbers.
func ParseVersion(v string) ([3]float64, bool) {
	var out [3]float64
	m := versionRe.FindStringSubmatch(jsonx.TrimJS(v))
	if m == nil {
		return out, false
	}
	for i := range out {
		out[i], _ = strconv.ParseFloat(m[i+1], 64) // Number(): ErrRange is Infinity
	}
	return out, true
}

// CompareVersions is compareVersions' sign: <0, 0, >0 as a is older, the
// same, newer than b; ok false when either is not X.Y.Z.
func CompareVersions(a, b string) (int, bool) {
	x, ok := ParseVersion(a)
	y, ok2 := ParseVersion(b)
	if !ok || !ok2 {
		return 0, false
	}
	for i := range x {
		if x[i] != y[i] {
			if x[i] < y[i] {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}

func versionString(v [3]float64) string {
	return jsonx.FormatNumber(v[0]) + "." + jsonx.FormatNumber(v[1]) + "." + jsonx.FormatNumber(v[2])
}

// Asset is ServerAsset.
type Asset struct {
	Version, Name, URL string
	Size               float64
	SHA256             string // hex, when the release says
}

var digestRe = lazyre.New(`(?i)^sha256:([0-9a-f]{64})$`)

// PickServerAsset is pickServerAsset: the server tarball for arch in a
// GitHub release object; nil when the release is a draft, a prerelease,
// not a vX.Y.Z tag, or has no such asset (yet).
func PickServerAsset(release any, arch string) *Asset {
	r, ok := jsonx.AsObject(release)
	if !ok {
		return nil
	}
	if r.Val("draft") == true || r.Val("prerelease") == true {
		return nil
	}
	tag, ok := r.Val("tag_name").(string)
	if !ok || !strings.HasPrefix(tag, "v") {
		return nil
	}
	v, ok := ParseVersion(tag)
	if !ok {
		return nil
	}
	version := versionString(v)
	name := "alma-server-" + version + "-linux-" + arch + ".tar.gz"
	assets, _ := r.Val("assets").([]any)
	var a *jsonx.Object
	for _, e := range assets {
		if o, ok := jsonx.AsObject(e); ok && o.Val("name") == name {
			a = o
			break
		}
	}
	if a == nil {
		return nil
	}
	url, ok := a.Val("browser_download_url").(string)
	if !ok {
		return nil
	}
	if st, has := a.Get("state"); has && st != "uploaded" {
		return nil
	}
	size, ok := a.Val("size").(float64)
	if !ok || !(size > 0) {
		return nil
	}
	out := &Asset{Version: version, Name: name, URL: url, Size: size}
	if d, ok := a.Val("digest").(string); ok {
		if m := digestRe.FindStringSubmatch(d); m != nil {
			out.SHA256 = strings.ToLower(m[1])
		}
	}
	return out
}

// Busy is what an automatic restart would cut off.
type Busy struct {
	Generating   int  // replies running, scheduled tasks' included
	CronSoon     bool // a scheduled task due within CronMargin
	HerdrWorking int  // herdr agents at work on this machine
}

// CanInstall is canInstall: whether an automatic restart may go now; why
// not otherwise.
func CanInstall(b Busy) (bool, string) {
	switch {
	case b.Generating > 0:
		return false, "a reply is running"
	case b.CronSoon:
		return false, "a scheduled task is due"
	case b.HerdrWorking > 0:
		return false, "an agent is working"
	}
	return true, ""
}

// required is REQUIRED: the files a copy of the server needs.
var required = []string{"VERSION", "bin/alma-server", "runtime/node", "lib/server.mjs"}

// IsInstalledCopy is isInstalledCopy: whether dir holds a complete copy of
// version.
func IsInstalledCopy(dir, version string) bool {
	for _, f := range required {
		fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f)))
		if err != nil || !fi.Mode().IsRegular() {
			return false
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "VERSION"))
	return err == nil && jsonx.TrimJS(string(b)) == version
}

// Result is ManualUpdateResult: {status, version?, message?}.
type Result struct{ Status, Version, Message string }

// Object is the result as the route answers it.
func (r Result) Object() *jsonx.Object {
	out := jsonx.NewObject()
	out.Set("status", r.Status)
	if r.Version != "" {
		out.Set("version", r.Version)
	}
	if r.Message != "" {
		out.Set("message", r.Message)
	}
	return out
}

// DownloadResult is download's {success, error?}.
type DownloadResult struct {
	Success bool
	Error   string
}

// Object is the result as the route answers it.
func (r DownloadResult) Object() *jsonx.Object {
	out := jsonx.NewObject()
	out.Set("success", r.Success)
	if r.Error != "" {
		out.Set("error", r.Error)
	}
	return out
}

// Options is SelfUpdaterOptions; nil funcs take the defaults.
type Options struct {
	Current     string // the version running
	Arch        string // x64 or arm64
	Platform    string // process.platform (linux)
	VersionsDir string
	Home        string // the root of the copy running
	// Launcher is the launcher script supervising this process
	// (ParentLauncher when nil); Cleanup keeps its copy.
	Launcher func() string

	Mode          func() Mode
	LatestRelease func(ctx context.Context) (any, error)
	// Fetch GETs the tarball, following redirects.
	Fetch    func(ctx context.Context, url string) (*http.Response, error)
	Busy     func(ctx context.Context) (Busy, error)
	Relaunch func() // ends the process with RelaunchExitCode
	Paused   func() bool

	Extract   func(ctx context.Context, tarball, dir string) error
	Probe     func(ctx context.Context, root, version string) error
	FreeBytes func(dir string) (float64, bool)
	Log       func(string)
	Now       func() time.Time
	AfterFunc func(time.Duration, func()) (stop func())
	Every     func(time.Duration, func()) (stop func())
	Pid       int
}

type state struct {
	status, version, detail            string
	transferred, total, bytesPerSecond float64
	checkedAt                          int64 // ms; 0 = none
}

type flight[T any] struct {
	done chan struct{}
	res  T
}

// Updater is SelfUpdater.
type Updater struct {
	o Options

	mu          sync.Mutex
	st          state
	pending     *Asset
	checking    *flight[Result]
	downloading *flight[DownloadResult]
	relaunching bool
	ticking     bool
	waitWhy     string
	stops       []func()
}

// New fills the defaults in.
func New(o Options) *Updater {
	if o.Launcher == nil {
		o.Launcher = ParentLauncher
	}
	if o.Extract == nil {
		o.Extract = DefaultExtract
	}
	if o.Probe == nil {
		o.Probe = DefaultProbe
	}
	if o.FreeBytes == nil {
		o.FreeBytes = FreeBytes
	}
	if o.Log == nil {
		o.Log = func(string) {}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.AfterFunc == nil {
		o.AfterFunc = func(d time.Duration, f func()) func() {
			t := time.AfterFunc(d, f)
			return func() { t.Stop() }
		}
	}
	if o.Every == nil {
		o.Every = every
	}
	if o.Mode == nil {
		o.Mode = func() Mode { return ModeInstall }
	}
	if o.Pid == 0 {
		o.Pid = os.Getpid()
	}
	return &Updater{o: o, st: state{status: "idle"}}
}

// every is setInterval: fn runs on its own each time (a slow one does not
// hold the next back).
func every(d time.Duration, fn func()) func() {
	t := time.NewTicker(d)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-t.C:
				go fn()
			case <-done:
				return
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { t.Stop(); close(done) }) }
}

func (u *Updater) nowMS() int64 { return u.o.Now().UnixMilli() }

func (u *Updater) paused() bool { return u.o.Paused != nil && u.o.Paused() }

// AppInfo is appInfo: what GET /api/update/status answers.
func (u *Updater) AppInfo() *jsonx.Object {
	u.mu.Lock()
	s := u.st
	u.mu.Unlock()
	status := jsonx.NewObject()
	status.Set("status", s.status)
	if s.version != "" {
		status.Set("version", s.version)
	}
	if s.detail != "" && s.status != "idle" {
		status.Set("detail", s.detail)
	}
	if s.status == "downloading" {
		status.Set("transferred", s.transferred)
		status.Set("total", s.total)
		status.Set("bytesPerSecond", s.bytesPerSecond)
		if s.total != 0 {
			status.Set("percent", s.transferred*100/s.total)
		}
	}
	if s.checkedAt != 0 {
		status.Set("checkedAt", float64(s.checkedAt))
	}
	mode := u.o.Mode()
	out := jsonx.NewObject()
	out.Set("name", "Alma")
	out.Set("version", u.o.Current)
	out.Set("platform", u.o.Platform)
	out.Set("arch", u.o.Arch)
	out.Set("autoUpdateSupported", true)
	out.Set("autoUpdateStatus", status)
	out.Set("autoDownload", mode != ModeOff)
	out.Set("autoInstall", mode == ModeInstall)
	return out
}

// Start is start: the background checks, the automatic install and the
// good mark.
func (u *Updater) Start() {
	stops := []func(){
		u.o.AfterFunc(HealthyAfter, func() {
			u.MarkHealthy()
			u.Cleanup()
		}),
		u.o.AfterFunc(FirstCheck, u.backgroundCheck),
		u.o.Every(CheckEvery, u.backgroundCheck),
		u.o.Every(InstallTick, u.Tick),
	}
	u.mu.Lock()
	u.stops = append(u.stops, stops...)
	u.mu.Unlock()
}

// Stop is stop.
func (u *Updater) Stop() {
	u.mu.Lock()
	stops := u.stops
	u.stops = nil
	u.mu.Unlock()
	for _, f := range stops {
		f()
	}
}

func (u *Updater) backgroundCheck() {
	if u.o.Mode() == ModeOff || u.paused() {
		return
	}
	if r, _ := u.Check(context.Background()); r.Status == "error" {
		u.o.Log("check failed: " + r.Message)
	}
}

// Check is check (checkForUpdatesManually): what the latest release is,
// its download started when the mode allows. ok false: ctx ended first
// (the check goes on).
func (u *Updater) Check(ctx context.Context) (Result, bool) {
	u.mu.Lock()
	if u.downloading != nil {
		r := Result{Status: "update-available", Version: u.st.version}
		u.mu.Unlock()
		return r, true
	}
	if u.st.status == "update-downloaded" {
		r := Result{Status: "update-downloaded", Version: u.st.version}
		u.mu.Unlock()
		return r, true
	}
	f := u.checking
	if f == nil {
		f = &flight[Result]{done: make(chan struct{})}
		u.checking = f
		go func() {
			f.res = u.checkNow()
			u.mu.Lock()
			u.checking = nil
			u.mu.Unlock()
			close(f.done)
		}()
	}
	u.mu.Unlock()
	select {
	case <-f.done:
		return f.res, true
	case <-ctx.Done():
		return Result{}, false
	}
}

func (u *Updater) versionDir(v string) string { return filepath.Join(u.o.VersionsDir, v) }
func (u *Updater) badMarker(v string) string  { return filepath.Join(u.o.VersionsDir, v+".bad") }

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func (u *Updater) checkNow() Result {
	u.mu.Lock()
	u.st = state{status: "checking", checkedAt: u.st.checkedAt}
	u.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	release, err := u.o.LatestRelease(ctx)
	cancel()
	if err != nil {
		msg := err.Error()
		u.mu.Lock()
		u.st = state{status: "error", detail: msg, checkedAt: u.nowMS()}
		u.mu.Unlock()
		return Result{Status: "error", Message: msg}
	}
	checkedAt := u.nowMS()
	asset := PickServerAsset(release, u.o.Arch)
	cmp, ok := 0, false
	if asset != nil {
		cmp, ok = CompareVersions(asset.Version, u.o.Current)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if asset == nil || !ok || cmp <= 0 {
		u.pending = nil
		u.st = state{status: "update-not-available", checkedAt: checkedAt}
		return Result{Status: "update-not-available"}
	}
	if exists(u.badMarker(asset.Version)) {
		u.pending = nil
		detail := "Alma " + asset.Version + " did not start on this machine; staying on " + u.o.Current + "."
		u.st = state{status: "update-not-available", detail: detail, checkedAt: checkedAt}
		return Result{Status: "update-not-available", Message: detail}
	}
	if IsInstalledCopy(u.versionDir(asset.Version), asset.Version) {
		u.pending = nil
		u.st = state{status: "update-downloaded", version: asset.Version, checkedAt: checkedAt}
		return Result{Status: "update-downloaded", Version: asset.Version}
	}
	u.pending = asset
	u.st = state{status: "update-available", version: asset.Version, checkedAt: checkedAt}
	if u.o.Mode() != ModeOff {
		u.startDownloadLocked()
	}
	return Result{Status: "update-available", Version: asset.Version}
}

// Download is download (downloadUpdate): answers once the new version is
// in place, or failed. ok false: ctx ended first (the download goes on).
func (u *Updater) Download(ctx context.Context) (DownloadResult, bool) {
	u.mu.Lock()
	f, now := u.startDownloadLocked()
	u.mu.Unlock()
	if f == nil {
		return now, true
	}
	select {
	case <-f.done:
		return f.res, true
	case <-ctx.Done():
		return DownloadResult{}, false
	}
}

// startDownloadLocked starts a download, or joins the one running; a nil
// flight is an answer now.
func (u *Updater) startDownloadLocked() (*flight[DownloadResult], DownloadResult) {
	if u.st.status == "update-downloaded" {
		return nil, DownloadResult{Success: true}
	}
	if u.downloading != nil {
		return u.downloading, DownloadResult{}
	}
	asset := u.pending
	if asset == nil {
		return nil, DownloadResult{Error: "No update available. Check for updates first."}
	}
	f := &flight[DownloadResult]{done: make(chan struct{})}
	u.downloading = f
	checkedAt := u.st.checkedAt
	u.st = state{status: "downloading", version: asset.Version, total: asset.Size, checkedAt: checkedAt}
	go func() {
		f.res = u.downloadNow(asset, checkedAt)
		u.mu.Lock()
		u.downloading = nil
		u.mu.Unlock()
		close(f.done)
	}()
	return f, DownloadResult{}
}

// jsRound is Math.round.
func jsRound(x float64) float64 { return math.Floor(x + 0.5) }

func (u *Updater) downloadNow(asset *Asset, checkedAt int64) DownloadResult {
	dir := u.o.VersionsDir
	stamp := fmt.Sprintf("%s-%d-%d", asset.Version, u.o.Pid, u.nowMS())
	tarball := filepath.Join(dir, ".download-"+stamp+".tar.gz")
	unpack := filepath.Join(dir, ".tmp-"+stamp)
	defer func() {
		os.Remove(tarball)
		os.RemoveAll(unpack)
	}()
	ctx := context.Background()
	dest := u.versionDir(asset.Version)
	err := func() error {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		// The tarball, and the copy it unpacks to (about three times its size).
		if free, ok := u.o.FreeBytes(dir); ok && free < asset.Size*5 {
			return fmt.Errorf("Not enough disk space in %s (%s MB free, about %s MB needed).", dir,
				jsonx.FormatNumber(jsRound(free/1e6)), jsonx.FormatNumber(jsRound(asset.Size*5/1e6)))
		}
		if err := u.fetchTo(asset, tarball); err != nil {
			return err
		}
		if err := os.Mkdir(unpack, 0o777); err != nil {
			return err
		}
		if err := u.o.Extract(ctx, tarball, unpack); err != nil {
			return err
		}
		os.Remove(tarball)
		top := filepath.Join(unpack, "alma-server-"+asset.Version+"-linux-"+u.o.Arch)
		if !IsInstalledCopy(top, asset.Version) {
			return fmt.Errorf("%s does not hold a complete alma-server %s.", asset.Name, asset.Version)
		}
		if err := u.o.Probe(ctx, top, asset.Version); err != nil {
			return err
		}
		if err := os.RemoveAll(dest); err != nil {
			return err
		}
		return os.Rename(top, dest)
	}()
	if err != nil {
		msg := err.Error()
		u.o.Log("download of " + asset.Version + " failed: " + msg)
		u.mu.Lock()
		u.st = state{status: "error", version: asset.Version, detail: msg, checkedAt: checkedAt}
		u.mu.Unlock()
		return DownloadResult{Error: msg}
	}
	u.mu.Lock()
	u.pending = nil
	u.st = state{status: "update-downloaded", version: asset.Version, checkedAt: checkedAt}
	u.mu.Unlock()
	u.o.Log("Alma " + asset.Version + " is ready in " + dest)
	return DownloadResult{Success: true}
}

func (u *Updater) fetchTo(asset *Asset, file string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()
	res, err := u.o.Fetch(ctx, asset.URL)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("Download failed: HTTP %d", res.StatusCode)
	}
	out, err := os.Create(file)
	if err != nil {
		return err
	}
	h := sha256.New()
	started := u.o.Now()
	var got float64
	buf := make([]byte, 256<<10)
	for {
		n, rerr := res.Body.Read(buf)
		if n > 0 {
			got += float64(n)
			if got > asset.Size {
				err = fmt.Errorf("Download is larger than the %s bytes the release lists.", jsonx.FormatNumber(asset.Size))
				break
			}
			h.Write(buf[:n])
			if _, err = out.Write(buf[:n]); err != nil {
				break
			}
			secs := math.Max(float64(u.o.Now().Sub(started).Milliseconds())/1000, 0.001)
			u.mu.Lock()
			u.st.transferred = got
			u.st.bytesPerSecond = jsRound(got / secs)
			u.mu.Unlock()
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			err = fetchError(ctx, rerr)
			break
		}
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if got != asset.Size {
		return fmt.Errorf("Download is %s bytes, the release lists %s.", jsonx.FormatNumber(got), jsonx.FormatNumber(asset.Size))
	}
	if sum := hex.EncodeToString(h.Sum(nil)); asset.SHA256 != "" && sum != asset.SHA256 {
		return fmt.Errorf("Download's sha256 is %s, the release lists %s.", sum, asset.SHA256)
	}
	return nil
}

// Install is install (quitAndInstall): restarts into the downloaded
// version now; "installing" or "not-ready".
func (u *Updater) Install() string {
	u.mu.Lock()
	if u.st.status != "update-downloaded" {
		u.mu.Unlock()
		return "not-ready"
	}
	v := u.st.version
	u.mu.Unlock()
	u.relaunchInto(v, "asked")
	return "installing"
}

// Tick is tick: the automatic install, once a version is downloaded and
// nothing would be cut off.
func (u *Updater) Tick() {
	u.mu.Lock()
	if u.ticking || u.relaunching || u.st.status != "update-downloaded" {
		u.mu.Unlock()
		return
	}
	u.mu.Unlock()
	if u.o.Mode() != ModeInstall || u.paused() {
		return
	}
	u.mu.Lock()
	if u.ticking {
		u.mu.Unlock()
		return
	}
	u.ticking = true
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		u.ticking = false
		u.mu.Unlock()
	}()
	b, err := u.o.Busy(context.Background())
	if err != nil {
		u.o.Log("could not tell whether anything is running: " + err.Error())
		return
	}
	ok, why := CanInstall(b)
	u.mu.Lock()
	if !ok {
		v, changed := u.st.version, why != u.waitWhy
		u.waitWhy = why
		u.mu.Unlock()
		if changed {
			u.o.Log("restart into " + v + " waits: " + why)
		}
		return
	}
	v, ready := u.st.version, u.st.status == "update-downloaded"
	u.mu.Unlock()
	if ready {
		u.relaunchInto(v, "automatic, nothing running")
	}
}

func (u *Updater) relaunchInto(version, why string) {
	u.mu.Lock()
	if u.relaunching {
		u.mu.Unlock()
		return
	}
	u.relaunching = true
	u.mu.Unlock()
	u.o.Log("restarting into " + version + " (" + why + ")")
	// The answer to the request that asked goes out first.
	u.o.AfterFunc(500*time.Millisecond, u.o.Relaunch)
}

// runningCopy is the running copy, when it is one of the downloaded
// versions; "" otherwise.
func (u *Updater) runningCopy() string {
	if u.o.Home == "" {
		return ""
	}
	vd, err := filepath.Abs(u.o.VersionsDir)
	if err != nil {
		return ""
	}
	home, err := filepath.Abs(u.o.Home)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(vd, home)
	if err != nil || rel == "" || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) || strings.ContainsRune(rel, filepath.Separator) {
		return ""
	}
	return home
}

// MarkHealthy is markHealthy: this version started and stayed up, so the
// launcher won't take it for a bad one.
func (u *Updater) MarkHealthy() {
	c := u.runningCopy()
	if c == "" {
		return
	}
	stamp := u.o.Now().UTC().Format("2006-01-02T15:04:05.000Z") + "\n"
	if err := os.WriteFile(filepath.Join(c, ".ok"), []byte(stamp), 0o644); err != nil {
		u.o.Log("could not mark " + c + " good: " + err.Error())
	}
}

// ParentLauncher is the script this process's parent, the launcher, was
// started as, links followed: "/bin/sh <script> <args>" is its process.
// "" when the parent runs no script.
func ParentLauncher() string { return launcherOf("/proc", os.Getppid()) }

func launcherOf(proc string, pid int) string {
	dir := filepath.Join(proc, strconv.Itoa(pid))
	b, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
	args := strings.Split(string(b), "\x00")
	if len(args) < 2 || args[1] == "" || strings.HasPrefix(args[1], "-") {
		return ""
	}
	p := args[1]
	if !filepath.IsAbs(p) {
		cwd, err := os.Readlink(filepath.Join(dir, "cwd"))
		if err != nil {
			return ""
		}
		p = filepath.Join(cwd, p)
	}
	for range 16 { // not EvalSymlinks: the file may be gone
		to, err := os.Readlink(p)
		if err != nil {
			break
		}
		if !filepath.IsAbs(to) {
			to = filepath.Join(filepath.Dir(p), to)
		}
		p = to
	}
	return p
}

// launcherCopy is the downloaded copy the launcher runs from; "" when it
// runs from elsewhere (the package). A service may start one of those: the
// server then runs a newer version, but the service's next start needs that
// file (systemd fails with 203/EXEC without it). An older Cleanup removed
// it; its place then gets a link to the copy running.
func (u *Updater) launcherCopy() string {
	p := u.o.Launcher()
	vd, err := filepath.Abs(u.o.VersionsDir)
	if p == "" || err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		root := filepath.Dir(filepath.Dir(real))
		if v, err := filepath.EvalSymlinks(vd); err != nil || filepath.Dir(root) != v {
			return ""
		}
		return filepath.Join(vd, filepath.Base(root))
	}
	root := filepath.Dir(filepath.Dir(p))
	running := u.runningCopy()
	_, version := CompareVersions(filepath.Base(root), u.o.Current)
	if running == "" || running == root || !version || p != filepath.Join(vd, filepath.Base(root), "bin", "alma-server") {
		return ""
	}
	if st, err := os.Lstat(root); err == nil {
		if st.Mode()&os.ModeSymlink == 0 {
			return ""
		}
		os.Remove(root)
	}
	if err := os.Symlink(filepath.Base(running), root); err != nil {
		u.o.Log("could not link " + root + ": " + err.Error())
		return ""
	}
	u.o.Log("the service starts " + p + ", which was gone; linked it to " + filepath.Base(running))
	return ""
}

// Cleanup is cleanup: drops versions older than the one running, bad
// ones, and the leftovers of an interrupted download. The launcher's own
// copy stays, and a link to a copy that stays.
func (u *Updater) Cleanup() {
	launcher := u.launcherCopy()
	entries, err := os.ReadDir(u.o.VersionsDir)
	if err != nil {
		return
	}
	running := u.runningCopy()
	u.mu.Lock()
	downloading := u.downloading != nil
	u.mu.Unlock()
	for _, e := range entries {
		name := e.Name()
		full := filepath.Join(u.o.VersionsDir, name)
		if full == running || full == launcher || linked(full) {
			continue
		}
		leftover := (strings.HasPrefix(name, ".download-") || strings.HasPrefix(name, ".tmp-")) && !downloading
		cmp, ok := CompareVersions(name, u.o.Current)
		stale := ok && (cmp < 0 || exists(u.badMarker(name)))
		if !leftover && !stale {
			continue
		}
		if err := os.RemoveAll(full); err != nil {
			u.o.Log("could not remove " + full + ": " + err.Error())
		}
	}
}

// linked: p is launcherCopy's link, to a copy that is there.
func linked(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && st.Mode()&os.ModeSymlink != 0 && exists(filepath.Join(p, "bin", "alma-server"))
}

// fetchError is undici's rejection message: a timeout's abort, else
// "fetch failed".
func fetchError(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errors.New("The operation was aborted due to timeout")
	}
	if ctx.Err() != nil {
		return errors.New("This operation was aborted")
	}
	return errors.New("fetch failed")
}

// LatestRelease is latestRelease: url's release when the server was given
// one, else the feed's, and GitHub's while the feed has none to say.
func LatestRelease(url string, client *http.Client) func(ctx context.Context) (any, error) {
	if url != "" {
		return ReleaseFetcher(url, client)
	}
	feed, github := ReleaseFetcher(FeedURL, client), ReleaseFetcher(DefaultReleasesURL, client)
	return func(ctx context.Context) (any, error) {
		fctx, cancel := context.WithTimeout(ctx, feedWait)
		r, err := feed(fctx)
		cancel()
		if err == nil && r != nil {
			return r, nil
		}
		return github(ctx)
	}
}

// ReleaseFetcher is releaseFetcher: GitHub's latest release (or url's
// object of the same shape) through client; nil when there is none yet.
func ReleaseFetcher(url string, client *http.Client) func(ctx context.Context) (any, error) {
	return func(ctx context.Context) (any, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, errors.New("Failed to parse URL from " + url)
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", "alma-server")
		res, err := client.Do(req)
		if err != nil {
			return nil, fetchError(ctx, err)
		}
		defer res.Body.Close()
		if res.StatusCode == http.StatusNotFound {
			return nil, nil
		}
		if res.StatusCode < 200 || res.StatusCode > 299 {
			if res.Header.Get("X-RateLimit-Remaining") == "0" {
				return nil, fmt.Errorf("Update check failed: too many requests to GitHub from this network, try again in an hour (HTTP %d)", res.StatusCode)
			}
			return nil, fmt.Errorf("Update check failed: HTTP %d", res.StatusCode)
		}
		b, err := io.ReadAll(res.Body)
		if err != nil {
			return nil, fetchError(ctx, err)
		}
		v, err := jsonx.Parse(b)
		if err != nil {
			return nil, fmt.Errorf("Unexpected token in JSON: %v", err)
		}
		return v, nil
	}
}

// Fetcher is the download's fetch(url, {redirect: 'follow'}) through
// client.
func Fetcher(client *http.Client) func(ctx context.Context, url string) (*http.Response, error) {
	return func(ctx context.Context, url string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, errors.New("Failed to parse URL from " + url)
		}
		res, err := client.Do(req)
		if err != nil {
			return nil, fetchError(ctx, err)
		}
		return res, nil
	}
}

// probeEnv is the environment a probe runs in: none of this server's own
// wiring.
func probeEnv() []string {
	drop := map[string]bool{"ALMA_STDIN_WATCHDOG": true, "ALMA_LISTEN_PORT": true, "ALMA_SERVER_HOME": true, "ALMA_SERVER_VERSIONS": true, "ALMA_SERVER_SUPERVISED": true}
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if !drop[k] {
			out = append(out, kv)
		}
	}
	return out
}

// run is execFile with a timeout; its error names the file, the first
// argument and stderr (or the error), as run in self-update.ts.
func run(ctx context.Context, file string, args []string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, file, args...)
	cmd.Env = probeEnv()
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := stderr.String()
		if msg == "" {
			msg = err.Error()
		}
		msg = strings.TrimSpace(msg)
		if len(msg) > 500 {
			msg = msg[:500]
		}
		first := ""
		if len(args) > 0 {
			first = args[0]
		}
		return "", errors.New(filepath.Base(file) + " " + first + ": " + msg)
	}
	return stdout.String(), nil
}

// DefaultExtract unpacks tarball into dir with tar -xzf.
func DefaultExtract(ctx context.Context, tarball, dir string) error {
	_, err := run(ctx, "tar", []string{"-xzf", tarball, "-C", dir}, 10*time.Minute)
	return err
}

// DefaultProbe proves an unpacked copy runs: its --version.
func DefaultProbe(ctx context.Context, root, version string) error {
	out, err := run(ctx, filepath.Join(root, "runtime", "node"), []string{filepath.Join(root, "lib", "server.mjs"), "--version"}, time.Minute)
	if err != nil {
		return err
	}
	if got := strings.TrimSpace(out); got != version {
		r := []rune(got)
		if len(r) > 40 {
			r = r[:40]
		}
		return fmt.Errorf("the new server says it is %s, not %s", jsonx.MarshalString(string(r)), version)
	}
	return nil
}

// CheckAnswer is POST /api/update/check's answer (updatehost.SelfUpdater).
func (u *Updater) CheckAnswer(ctx context.Context) (*jsonx.Object, bool) {
	r, ok := u.Check(ctx)
	if !ok {
		return nil, false
	}
	return r.Object(), true
}

// DownloadAnswer is POST /api/update/download's answer.
func (u *Updater) DownloadAnswer(ctx context.Context) (*jsonx.Object, bool) {
	r, ok := u.Download(ctx)
	if !ok {
		return nil, false
	}
	return r.Object(), true
}

// InstallAnswer is POST /api/update/install's answer: {status}.
func (u *Updater) InstallAnswer() *jsonx.Object {
	out := jsonx.NewObject()
	out.Set("status", u.Install())
	return out
}
