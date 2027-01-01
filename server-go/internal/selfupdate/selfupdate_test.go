package selfupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

var idle = Busy{}

// release is a GitHub release object for version, both arches.
func release(version string, extra map[string]any, assetExtra map[string]any) any {
	var assets []any
	for _, arch := range []string{"x64", "arm64"} {
		a := map[string]any{
			"name":                 "alma-server-" + version + "-linux-" + arch + ".tar.gz",
			"browser_download_url": "https://example.invalid/alma-server-" + version + "-linux-" + arch + ".tar.gz",
			"size":                 1234.0,
			"state":                "uploaded",
			"digest":               "sha256:" + strings.Repeat("ab", 32),
		}
		for k, v := range assetExtra {
			a[k] = v
		}
		assets = append(assets, a)
	}
	r := map[string]any{"tag_name": "v" + version, "draft": false, "prerelease": false, "assets": assets}
	for k, v := range extra {
		r[k] = v
	}
	v, err := jsonx.Parse(jsonx.Marshal(r))
	if err != nil {
		panic(err)
	}
	return v
}

func TestVersions(t *testing.T) {
	if v, ok := ParseVersion("0.4.1212"); !ok || v != [3]float64{0, 4, 1212} {
		t.Error(v)
	}
	if v, ok := ParseVersion("v1.2.3"); !ok || v != [3]float64{1, 2, 3} {
		t.Error(v)
	}
	for _, bad := range []string{"1.2", "1.2.3-beta", "android-v5.01", ""} {
		if _, ok := ParseVersion(bad); ok {
			t.Error(bad)
		}
	}
	for _, c := range []struct {
		a, b string
		want int
	}{{"0.4.1212", "0.4.999", 1}, {"0.4.10", "0.5.0", -1}, {"v1.0.0", "1.0.0", 0}} {
		if got, ok := CompareVersions(c.a, c.b); !ok || got != c.want {
			t.Errorf("%s vs %s: %d", c.a, c.b, got)
		}
	}
	if _, ok := CompareVersions("1.0.0", "0.0.0-dev"); ok {
		t.Error("0.0.0-dev compared")
	}
}

func TestPickServerAsset(t *testing.T) {
	a := PickServerAsset(release("0.4.1300", nil, nil), "arm64")
	want := Asset{Version: "0.4.1300", Name: "alma-server-0.4.1300-linux-arm64.tar.gz", URL: "https://example.invalid/alma-server-0.4.1300-linux-arm64.tar.gz", Size: 1234, SHA256: strings.Repeat("ab", 32)}
	if a == nil || *a != want {
		t.Fatalf("%+v", a)
	}
	if a := PickServerAsset(release("0.4.1300", nil, map[string]any{"digest": nil}), "x64"); a == nil || a.SHA256 != "" {
		t.Errorf("no digest: %+v", a)
	}
	if a := PickServerAsset(release("0.4.1300", nil, map[string]any{"digest": "sha256:" + strings.Repeat("AB", 32)}), "x64"); a == nil || a.SHA256 != strings.Repeat("ab", 32) {
		t.Errorf("upper-case digest: %+v", a)
	}
	for name, r := range map[string]any{
		"draft":         release("0.4.1300", map[string]any{"draft": true}, nil),
		"prerelease":    release("0.4.1300", map[string]any{"prerelease": true}, nil),
		"android tag":   release("0.4.1300", map[string]any{"tag_name": "android-v5.01"}, nil),
		"no v":          release("0.4.1300", map[string]any{"tag_name": "0.4.1300"}, nil),
		"starter":       release("0.4.1300", nil, map[string]any{"state": "starter"}),
		"null state":    release("0.4.1300", nil, map[string]any{"state": nil}),
		"size 0":        release("0.4.1300", nil, map[string]any{"size": 0.0}),
		"no assets":     release("0.4.1300", map[string]any{"assets": []any{}}, nil),
		"no url":        release("0.4.1300", nil, map[string]any{"browser_download_url": nil}),
		"null":          nil,
		"not an object": "x",
	} {
		if a := PickServerAsset(r, "x64"); a != nil {
			t.Errorf("%s: %+v", name, a)
		}
	}
	if a := PickServerAsset(release("0.4.1300", nil, nil), "ia32"); a != nil {
		t.Error("ia32")
	}
	// No state at all is taken (only a present one must be uploaded).
	r := release("0.4.1300", nil, nil).(*jsonx.Object)
	for _, e := range r.Val("assets").([]any) {
		e.(*jsonx.Object).Delete("state")
	}
	if PickServerAsset(r, "x64") == nil {
		t.Error("no state: skipped")
	}
}

func TestModeOf(t *testing.T) {
	obj := func(s string) *jsonx.Object {
		v, _ := jsonx.Parse([]byte(s))
		o, _ := v.(*jsonx.Object)
		return o
	}
	for _, c := range []struct {
		env, general string
		want         Mode
	}{
		{"0", "", ModeOff}, {"off", "", ModeOff}, {" MANUAL ", "", ModeOff},
		{"download", "", ModeDownload},
		{"1", `{"updateSchedule":"manual"}`, ModeInstall},
		{"", "", ModeInstall}, {"", `{}`, ModeInstall},
		{"", `{"updateSchedule":"manual"}`, ModeOff},
		{"", `{"autoRestartUpdates":false}`, ModeDownload},
		{"", `{"updateSchedule":"daily"}`, ModeInstall},
		{"bogus", `{"autoRestartUpdates":false}`, ModeDownload},
	} {
		if got := ModeOf(c.env, obj(c.general)); got != c.want {
			t.Errorf("%q %s: %s", c.env, c.general, got)
		}
	}
}

func TestCanInstall(t *testing.T) {
	if ok, why := CanInstall(idle); !ok || why != "" {
		t.Error(why)
	}
	for b, want := range map[Busy]string{
		{Generating: 1}:   "a reply is running",
		{CronSoon: true}:  "a scheduled task is due",
		{HerdrWorking: 2}: "an agent is working",
	} {
		if ok, why := CanInstall(b); ok || why != want {
			t.Errorf("%+v: %v %q", b, ok, why)
		}
	}
}

// stagePackage writes a package tree for version (what
// build-server-package.ts stages).
func stagePackage(t *testing.T, root, version string) {
	t.Helper()
	for _, f := range []string{"bin/alma-server", "runtime/node", "lib/server.mjs"} {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "VERSION"), []byte(version+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// tarball is alma-server-<version>-linux-x64.tar.gz in memory.
func tarball(t *testing.T, version string) []byte {
	t.Helper()
	top := "alma-server-" + version + "-linux-x64/"
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	files := map[string]string{"VERSION": version + "\n", "bin/alma-server": "#!/bin/sh\n", "runtime/node": "#!/bin/sh\n", "lib/server.mjs": "#!/bin/sh\n"}
	for _, d := range []string{"", "bin/", "runtime/", "lib/"} {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: top + d, Mode: 0o755}); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: top + name, Mode: 0o755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// goExtract is tar -xzf in Go, so the tests need no tar on PATH.
func goExtract(_ context.Context, file, dir string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		p := filepath.Join(dir, filepath.FromSlash(h.Name))
		if h.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
			continue
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return err
		}
		if err := os.WriteFile(p, b, 0o755); err != nil {
			return err
		}
	}
}

func serve(body []byte) func(context.Context, string) (*http.Response, error) {
	return func(context.Context, string) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
	}
}

type harness struct {
	u           *Updater
	versionsDir string
	mu          sync.Mutex
	logs        []string
	relaunched  int
	timers      []func() // AfterFunc callbacks not yet run
}

func (h *harness) log() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.logs...)
}

// fire runs the pending AfterFunc callbacks (relaunch's 500ms).
func (h *harness) fire() {
	h.mu.Lock()
	ts := h.timers
	h.timers = nil
	h.mu.Unlock()
	for _, f := range ts {
		f()
	}
}

func newHarness(t *testing.T, latest any, mode Mode, set func(*Options)) *harness {
	tmp := t.TempDir()
	h := &harness{versionsDir: filepath.Join(tmp, "data", "server", "versions")}
	o := Options{
		Current:       "0.4.1200",
		Arch:          "x64",
		Platform:      "linux",
		VersionsDir:   h.versionsDir,
		Mode:          func() Mode { return mode },
		LatestRelease: func(context.Context) (any, error) { return latest, nil },
		Fetch: func(context.Context, string) (*http.Response, error) {
			return nil, errors.New("fetch failed")
		},
		Busy:      func(context.Context) (Busy, error) { return idle, nil },
		Relaunch:  func() { h.mu.Lock(); h.relaunched++; h.mu.Unlock() },
		Extract:   goExtract,
		Probe:     func(context.Context, string, string) error { return nil },
		FreeBytes: func(string) (float64, bool) { return 0, false },
		Log:       func(m string) { h.mu.Lock(); h.logs = append(h.logs, m); h.mu.Unlock() },
		Now:       func() time.Time { return time.Unix(1_800_000_000, 0) },
		AfterFunc: func(_ time.Duration, f func()) func() {
			h.mu.Lock()
			h.timers = append(h.timers, f)
			h.mu.Unlock()
			return func() {}
		},
		Every: func(time.Duration, func()) func() { return func() {} },
		Pid:   42,
	}
	if set != nil {
		set(&o)
	}
	h.u = New(o)
	t.Cleanup(h.u.Stop)
	return h
}

func check(t *testing.T, u *Updater) Result {
	t.Helper()
	r, ok := u.Check(context.Background())
	if !ok {
		t.Fatal("check: no answer")
	}
	return r
}

func download(t *testing.T, u *Updater) DownloadResult {
	t.Helper()
	r, ok := u.Download(context.Background())
	if !ok {
		t.Fatal("download: no answer")
	}
	return r
}

func status(u *Updater) *jsonx.Object {
	return u.AppInfo().Val("autoUpdateStatus").(*jsonx.Object)
}

func readDir(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range es {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

func TestAppInfo(t *testing.T) {
	h := newHarness(t, nil, ModeDownload, nil)
	want := `{"name":"Alma","version":"0.4.1200","platform":"linux","arch":"x64","autoUpdateSupported":true,"autoUpdateStatus":{"status":"idle"},"autoDownload":true,"autoInstall":false}`
	if got := string(jsonx.Marshal(h.u.AppInfo())); got != want {
		t.Errorf("%s", got)
	}
}

func TestUpToDate(t *testing.T) {
	h := newHarness(t, release("0.4.1200", nil, nil), ModeInstall, nil)
	if r := check(t, h.u); r != (Result{Status: "update-not-available"}) {
		t.Errorf("%+v", r)
	}
	if got := string(jsonx.Marshal(status(h.u))); got != `{"status":"update-not-available","checkedAt":1800000000000}` {
		t.Errorf("%s", got)
	}
	// No release at all (404): the same.
	h = newHarness(t, nil, ModeInstall, nil)
	if r := check(t, h.u); r.Status != "update-not-available" {
		t.Errorf("%+v", r)
	}
}

func TestCheckError(t *testing.T) {
	h := newHarness(t, nil, ModeInstall, func(o *Options) {
		o.LatestRelease = func(context.Context) (any, error) { return nil, errors.New("HTTP 403") }
	})
	if r := check(t, h.u); r != (Result{Status: "error", Message: "HTTP 403"}) {
		t.Errorf("%+v", r)
	}
	if got := string(jsonx.Marshal(status(h.u))); got != `{"status":"error","detail":"HTTP 403","checkedAt":1800000000000}` {
		t.Errorf("%s", got)
	}
}

func TestDownloadVerifyUnpack(t *testing.T) {
	body := tarball(t, "0.4.1300")
	sum := sha256.Sum256(body)
	latest := release("0.4.1300", nil, map[string]any{"size": float64(len(body)), "digest": "sha256:" + hex.EncodeToString(sum[:])})
	var dl []string
	h := newHarness(t, latest, ModeOff, func(o *Options) {
		o.Fetch = func(ctx context.Context, url string) (*http.Response, error) {
			dl = append(dl, url)
			return serve(body)(ctx, url)
		}
	})
	if r := check(t, h.u); r != (Result{Status: "update-available", Version: "0.4.1300"}) {
		t.Fatalf("%+v", r)
	}
	// Mode off: nothing downloads on its own.
	if st := status(h.u); st.Val("status") != "update-available" || st.Val("version") != "0.4.1300" || len(dl) != 0 {
		t.Fatalf("%s %v", jsonx.Marshal(st), dl)
	}
	if r := download(t, h.u); r != (DownloadResult{Success: true}) {
		t.Fatalf("%+v", r)
	}
	if len(dl) != 1 || dl[0] != "https://example.invalid/alma-server-0.4.1300-linux-x64.tar.gz" {
		t.Errorf("fetched %v", dl)
	}
	if !IsInstalledCopy(filepath.Join(h.versionsDir, "0.4.1300"), "0.4.1300") {
		t.Error("not installed")
	}
	if got := readDir(t, h.versionsDir); strings.Join(got, ",") != "0.4.1300" {
		t.Errorf("left %v", got)
	}
	if st := status(h.u); st.Val("status") != "update-downloaded" || st.Val("version") != "0.4.1300" {
		t.Errorf("%s", jsonx.Marshal(st))
	}
	if !strings.Contains(strings.Join(h.log(), "\n"), "Alma 0.4.1300 is ready in ") {
		t.Errorf("logs %v", h.log())
	}
	// Asking again doesn't download it again.
	if r := check(t, h.u); r != (Result{Status: "update-downloaded", Version: "0.4.1300"}) || len(dl) != 1 {
		t.Errorf("%+v %v", r, dl)
	}
	if r := download(t, h.u); !r.Success || len(dl) != 1 {
		t.Errorf("%+v", r)
	}
}

func TestCheckStartsDownload(t *testing.T) {
	body := tarball(t, "0.4.1300")
	latest := release("0.4.1300", nil, map[string]any{"size": float64(len(body)), "digest": nil})
	gate := make(chan struct{})
	h := newHarness(t, latest, ModeDownload, func(o *Options) {
		o.Fetch = func(ctx context.Context, url string) (*http.Response, error) {
			<-gate
			return serve(body)(ctx, url)
		}
	})
	if r := check(t, h.u); r.Status != "update-available" {
		t.Fatalf("%+v", r)
	}
	// While it downloads: progress, and a check answers update-available.
	st := status(h.u)
	if got := string(jsonx.Marshal(st)); got != `{"status":"downloading","version":"0.4.1300","transferred":0,"total":`+jsonx.FormatNumber(float64(len(body)))+`,"bytesPerSecond":0,"percent":0,"checkedAt":1800000000000}` {
		t.Errorf("%s", got)
	}
	if r := check(t, h.u); r != (Result{Status: "update-available", Version: "0.4.1300"}) {
		t.Errorf("%+v", r)
	}
	// A request that goes away leaves the download going.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := h.u.Download(ctx); ok {
		t.Error("answered a gone request")
	}
	close(gate)
	if r := download(t, h.u); !r.Success { // joins the one the check started
		t.Fatalf("%+v", r)
	}
	if !IsInstalledCopy(filepath.Join(h.versionsDir, "0.4.1300"), "0.4.1300") {
		t.Error("not installed")
	}
}

func TestRefusesSizeOrSHA(t *testing.T) {
	body := tarball(t, "0.4.1300")
	n := float64(len(body))
	for i, c := range []struct {
		extra map[string]any
		want  string
	}{
		{map[string]any{"size": n}, "Download's sha256 is "},
		{map[string]any{"size": n + 1, "digest": nil}, "Download is " + jsonx.FormatNumber(n) + " bytes, the release lists " + jsonx.FormatNumber(n+1) + "."},
		{map[string]any{"size": n - 1, "digest": nil}, "Download is larger than the " + jsonx.FormatNumber(n-1) + " bytes the release lists."},
	} {
		h := newHarness(t, release("0.4.1300", nil, c.extra), ModeOff, func(o *Options) { o.Fetch = serve(body) })
		check(t, h.u)
		r := download(t, h.u)
		if r.Success || !strings.HasPrefix(r.Error, c.want) {
			t.Errorf("%d: %+v", i, r)
		}
		if st := status(h.u); st.Val("status") != "error" || st.Val("detail") != r.Error || st.Val("version") != "0.4.1300" {
			t.Errorf("%d: %s", i, jsonx.Marshal(st))
		}
		if got := readDir(t, h.versionsDir); len(got) != 0 {
			t.Errorf("%d: left %v", i, got)
		}
		if logs := h.log(); len(logs) != 1 || logs[0] != "download of 0.4.1300 failed: "+r.Error {
			t.Errorf("%d: logs %v", i, logs)
		}
	}
	// HTTP errors, and a check is needed first.
	h := newHarness(t, release("0.4.1300", nil, nil), ModeOff, func(o *Options) {
		o.Fetch = func(context.Context, string) (*http.Response, error) {
			return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
	})
	if r := download(t, h.u); r != (DownloadResult{Error: "No update available. Check for updates first."}) {
		t.Errorf("%+v", r)
	}
	check(t, h.u)
	if r := download(t, h.u); r.Error != "Download failed: HTTP 404" {
		t.Errorf("%+v", r)
	}
	// Not enough room: nothing fetched.
	fetched := 0
	h = newHarness(t, release("0.4.1300", nil, map[string]any{"size": 100e6}), ModeOff, func(o *Options) {
		o.FreeBytes = func(string) (float64, bool) { return 300e6, true }
		o.Fetch = func(context.Context, string) (*http.Response, error) { fetched++; return nil, errors.New("x") }
	})
	check(t, h.u)
	if r := download(t, h.u); r.Error != "Not enough disk space in "+h.versionsDir+" (300 MB free, about 500 MB needed)." || fetched != 0 {
		t.Errorf("%+v %d", r, fetched)
	}
}

func TestRefusesIncompleteOrBroken(t *testing.T) {
	body := tarball(t, "0.4.1301") // a different version inside
	h := newHarness(t, release("0.4.1300", nil, map[string]any{"size": float64(len(body)), "digest": nil}), ModeOff, func(o *Options) { o.Fetch = serve(body) })
	check(t, h.u)
	if r := download(t, h.u); r.Error != "alma-server-0.4.1300-linux-x64.tar.gz does not hold a complete alma-server 0.4.1300." {
		t.Errorf("%+v", r)
	}
	if got := readDir(t, h.versionsDir); len(got) != 0 {
		t.Errorf("left %v", got)
	}

	good := tarball(t, "0.4.1300")
	h = newHarness(t, release("0.4.1300", nil, map[string]any{"size": float64(len(good)), "digest": nil}), ModeOff, func(o *Options) {
		o.Fetch = serve(good)
		o.Probe = func(context.Context, string, string) error { return errors.New("exec format error") }
	})
	check(t, h.u)
	if r := download(t, h.u); r != (DownloadResult{Error: "exec format error"}) {
		t.Errorf("%+v", r)
	}
	if got := readDir(t, h.versionsDir); len(got) != 0 {
		t.Errorf("left %v", got)
	}
}

func TestBadMarker(t *testing.T) {
	h := newHarness(t, release("0.4.1300", nil, nil), ModeInstall, nil)
	os.MkdirAll(h.versionsDir, 0o755)
	os.WriteFile(filepath.Join(h.versionsDir, "0.4.1300.bad"), []byte("exit 1\n"), 0o644)
	r := check(t, h.u)
	if r != (Result{Status: "update-not-available", Message: "Alma 0.4.1300 did not start on this machine; staying on 0.4.1200."}) {
		t.Errorf("%+v", r)
	}
	if st := status(h.u); st.Val("detail") != r.Message {
		t.Errorf("%s", jsonx.Marshal(st))
	}
}

func TestInstallAsked(t *testing.T) {
	h := newHarness(t, release("0.4.1300", nil, nil), ModeOff, nil)
	if got := h.u.Install(); got != "not-ready" {
		t.Error(got)
	}
	stagePackage(t, filepath.Join(h.versionsDir, "0.4.1300"), "0.4.1300")
	if r := check(t, h.u); r != (Result{Status: "update-downloaded", Version: "0.4.1300"}) {
		t.Fatalf("%+v", r)
	}
	if got := h.u.Install(); got != "installing" {
		t.Error(got)
	}
	if h.relaunched != 0 {
		t.Error("relaunched before the answer went out")
	}
	h.fire()
	h.u.Install() // once
	h.fire()
	if h.relaunched != 1 {
		t.Errorf("relaunched %d", h.relaunched)
	}
	if logs := h.log(); len(logs) != 1 || logs[0] != "restarting into 0.4.1300 (asked)" {
		t.Errorf("logs %v", logs)
	}
}

func TestAutoInstall(t *testing.T) {
	busy := Busy{Generating: 1}
	h := newHarness(t, release("0.4.1300", nil, nil), ModeInstall, func(o *Options) {
		o.Busy = func(context.Context) (Busy, error) { return busy, nil }
	})
	stagePackage(t, filepath.Join(h.versionsDir, "0.4.1300"), "0.4.1300")
	check(t, h.u)
	h.u.Tick()
	h.u.Tick()
	count := func(s string) (n int) {
		for _, l := range h.log() {
			if strings.Contains(l, s) {
				n++
			}
		}
		return
	}
	if count("restart into 0.4.1300 waits: a reply is running") != 1 {
		t.Errorf("logs %v", h.log())
	}
	busy = Busy{HerdrWorking: 1}
	h.u.Tick()
	if count("waits: an agent is working") != 1 {
		t.Errorf("logs %v", h.log())
	}
	h.fire()
	if h.relaunched != 0 {
		t.Fatal("relaunched while busy")
	}
	busy = idle
	h.u.Tick()
	h.fire()
	if h.relaunched != 1 || count("restarting into 0.4.1300 (automatic, nothing running)") != 1 {
		t.Errorf("relaunched %d, logs %v", h.relaunched, h.log())
	}

	// Download mode, paused, or a busy error: no restart.
	for name, set := range map[string]func(*Options){
		"download": func(o *Options) { o.Mode = func() Mode { return ModeDownload } },
		"paused":   func(o *Options) { o.Paused = func() bool { return true } },
		"busy error": func(o *Options) {
			o.Busy = func(context.Context) (Busy, error) { return Busy{}, errors.New("cron is down") }
		},
	} {
		h := newHarness(t, release("0.4.1300", nil, nil), ModeInstall, set)
		stagePackage(t, filepath.Join(h.versionsDir, "0.4.1300"), "0.4.1300")
		check(t, h.u)
		h.u.Tick()
		h.fire()
		if h.relaunched != 0 {
			t.Errorf("%s: relaunched", name)
		}
		if name == "busy error" && strings.Join(h.log(), "") != "could not tell whether anything is running: cron is down" {
			t.Errorf("%s: logs %v", name, h.log())
		}
	}
}

func TestBackgroundCheck(t *testing.T) {
	calls := 0
	latest := func(context.Context) (any, error) { calls++; return release("0.4.1300", nil, nil), nil }
	newHarness(t, nil, ModeOff, func(o *Options) { o.LatestRelease = latest }).u.backgroundCheck()
	newHarness(t, nil, ModeInstall, func(o *Options) { o.LatestRelease = latest; o.Paused = func() bool { return true } }).u.backgroundCheck()
	if calls != 0 {
		t.Errorf("checked %d times", calls)
	}
	h := newHarness(t, nil, ModeInstall, func(o *Options) {
		o.LatestRelease = func(context.Context) (any, error) { return nil, errors.New("fetch failed") }
	})
	h.u.backgroundCheck()
	if logs := h.log(); len(logs) != 1 || logs[0] != "check failed: fetch failed" {
		t.Errorf("logs %v", logs)
	}
}

func TestStartTimers(t *testing.T) {
	var after, every []time.Duration
	stopped := 0
	h := newHarness(t, nil, ModeInstall, func(o *Options) {
		o.AfterFunc = func(d time.Duration, _ func()) func() { after = append(after, d); return func() { stopped++ } }
		o.Every = func(d time.Duration, _ func()) func() { every = append(every, d); return func() { stopped++ } }
	})
	h.u.Start()
	if len(after) != 2 || after[0] != HealthyAfter || after[1] != FirstCheck || len(every) != 2 || every[0] != CheckEvery || every[1] != InstallTick {
		t.Errorf("after %v every %v", after, every)
	}
	h.u.Stop()
	h.u.Stop()
	if stopped != 4 {
		t.Errorf("stopped %d", stopped)
	}
}

func TestMarkHealthyCleanup(t *testing.T) {
	tmp := t.TempDir()
	versionsDir := filepath.Join(tmp, "data", "server", "versions")
	home := filepath.Join(versionsDir, "0.4.1200")
	h := newHarness(t, nil, ModeInstall, func(o *Options) { o.VersionsDir = versionsDir; o.Home = home })
	for _, v := range []string{"0.4.1100", "0.4.1200", "0.4.1300", "0.4.1400"} {
		stagePackage(t, filepath.Join(versionsDir, v), v)
	}
	os.WriteFile(filepath.Join(versionsDir, "0.4.1400.bad"), nil, 0o644)
	os.Mkdir(filepath.Join(versionsDir, ".tmp-0.4.1300-1-2"), 0o755)
	os.WriteFile(filepath.Join(versionsDir, ".download-0.4.1300-1-2.tar.gz"), nil, 0o644)
	h.u.MarkHealthy()
	h.u.Cleanup()
	if b, err := os.ReadFile(filepath.Join(home, ".ok")); err != nil || string(b) != "2027-01-15T08:00:00.000Z\n" {
		t.Errorf("%q %v", b, err)
	}
	// The bad mark stays: the updater must not fetch that version again.
	if got := strings.Join(readDir(t, versionsDir), ","); got != "0.4.1200,0.4.1300,0.4.1400.bad" {
		t.Errorf("left %s", got)
	}
}

// A service's ExecStart may name a downloaded copy: Cleanup keeps it, or
// the service's next start finds no file (systemd: 203/EXEC).
func TestCleanupKeepsLauncher(t *testing.T) {
	tmp := t.TempDir()
	versionsDir := filepath.Join(tmp, "data", "server", "versions")
	started := filepath.Join(versionsDir, "0.4.1100", "bin", "alma-server")
	bin := filepath.Join(tmp, "alma-server")
	if err := os.Symlink(started, bin); err != nil {
		t.Skip(err)
	}
	for _, launcher := range []string{started, bin} {
		for _, v := range []string{"0.4.1000", "0.4.1100", "0.4.1200"} {
			stagePackage(t, filepath.Join(versionsDir, v), v)
		}
		newHarness(t, nil, ModeInstall, func(o *Options) {
			o.VersionsDir, o.Home = versionsDir, filepath.Join(versionsDir, "0.4.1200")
			o.Launcher = func() string { return launcher }
		}).u.Cleanup()
		if got := strings.Join(readDir(t, versionsDir), ","); got != "0.4.1100,0.4.1200" {
			t.Errorf("%s: left %s", launcher, got)
		}
	}
}

// A copy an older Cleanup removed leads to the one running again.
func TestCleanupLinksLostLauncher(t *testing.T) {
	tmp := t.TempDir()
	versionsDir := filepath.Join(tmp, "data", "server", "versions")
	started := filepath.Join(versionsDir, "0.4.1100", "bin", "alma-server")
	link := filepath.Join(versionsDir, "0.4.1100")
	if err := os.Symlink("x", filepath.Join(tmp, "l")); err != nil {
		t.Skip(err)
	}
	at := func(version string) *harness {
		stagePackage(t, filepath.Join(versionsDir, version), version)
		return newHarness(t, nil, ModeInstall, func(o *Options) {
			o.Current, o.VersionsDir, o.Home = version, versionsDir, filepath.Join(versionsDir, version)
			o.Launcher = func() string { return started }
		})
	}
	first := at("0.4.1200")
	first.u.Cleanup()
	if to, _ := os.Readlink(link); to != "0.4.1200" || !exists(started) || !strings.Contains(strings.Join(first.log(), ""), "linked it to 0.4.1200") {
		t.Fatalf("link %q %v", to, first.log())
	}
	// The next version leaves the link and the copy it leads to.
	next := at("0.4.1300")
	next.u.Cleanup()
	if got := strings.Join(readDir(t, versionsDir), ","); got != "0.4.1100,0.4.1200,0.4.1300" || len(next.log()) != 0 {
		t.Errorf("left %s %v", got, next.log())
	}
	// A link that leads nowhere is made again.
	os.RemoveAll(filepath.Join(versionsDir, "0.4.1200"))
	next.u.Cleanup()
	if to, _ := os.Readlink(link); to != "0.4.1300" {
		t.Errorf("link %q", to)
	}
	// A package that is gone is not ours to put back.
	next.u.o.Launcher = func() string { return filepath.Join(tmp, "opt", "bin", "alma-server") }
	next.u.Cleanup()
	if exists(filepath.Join(tmp, "opt")) {
		t.Error("package linked")
	}
}

func TestLauncherOf(t *testing.T) {
	tmp := t.TempDir()
	proc := filepath.Join(tmp, "proc")
	if err := os.Symlink("x", filepath.Join(tmp, "l")); err != nil {
		t.Skip(err)
	}
	pid := func(n int, args ...string) {
		dir := filepath.Join(proc, strconv.Itoa(n))
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, "cmdline"), []byte(strings.Join(args, "\x00")+"\x00"), 0o644)
		os.Symlink(tmp, filepath.Join(dir, "cwd"))
	}
	os.Mkdir(filepath.Join(tmp, "bin"), 0o755)
	os.Symlink(filepath.Join("..", "gone", "bin", "alma-server"), filepath.Join(tmp, "bin", "alma-server"))
	pid(1, "/bin/sh", filepath.Join(tmp, "x", "bin", "alma-server"), "serve")
	pid(2, "/bin/sh", filepath.Join("bin", "alma-server"))
	pid(3, "/usr/lib/systemd/systemd", "--user")
	pid(4, "/sbin/init")
	for n, want := range map[int]string{1: filepath.Join(tmp, "x", "bin", "alma-server"), 2: filepath.Join(tmp, "gone", "bin", "alma-server"), 3: "", 4: "", 5: ""} {
		if got := launcherOf(proc, n); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
}

func TestPackageCopyUnmarked(t *testing.T) {
	tmp := t.TempDir()
	pkg := filepath.Join(tmp, "opt", "alma-server")
	stagePackage(t, pkg, "0.4.1200")
	newHarness(t, nil, ModeInstall, func(o *Options) { o.Home = pkg }).u.MarkHealthy()
	if _, err := os.Stat(filepath.Join(pkg, ".ok")); err == nil {
		t.Error("package copy marked")
	}
	// The versions dir itself is not a copy either.
	h := newHarness(t, nil, ModeInstall, nil)
	os.MkdirAll(h.versionsDir, 0o755)
	h.u.o.Home = h.versionsDir
	h.u.MarkHealthy()
	if _, err := os.Stat(filepath.Join(h.versionsDir, ".ok")); err == nil {
		t.Error("versions dir marked")
	}
}

func TestReleaseFetcher(t *testing.T) {
	var hdr http.Header
	code, body := 200, `{"tag_name":"v0.4.1300"}`
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		hdr = r.Header
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	f := ReleaseFetcher("https://example.invalid/latest", client)
	v, err := f(context.Background())
	if err != nil || string(jsonx.Marshal(v)) != body {
		t.Fatalf("%v %v", v, err)
	}
	if hdr.Get("Accept") != "application/vnd.github+json" || hdr.Get("User-Agent") != "alma-server" {
		t.Errorf("%v", hdr)
	}
	code = 404
	if v, err := f(context.Background()); v != nil || err != nil {
		t.Errorf("404: %v %v", v, err)
	}
	code = 403
	if _, err := f(context.Background()); err == nil || err.Error() != "Update check failed: HTTP 403" {
		t.Errorf("403: %v", err)
	}
	down := ReleaseFetcher("https://example.invalid/latest", &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial tcp: no such host")
	})})
	if _, err := down(context.Background()); err == nil || err.Error() != "fetch failed" {
		t.Errorf("down: %v", err)
	}
}

// The feed answers first; GitHub is asked only while the feed can't say, and
// its hourly limit is named.
func TestLatestRelease(t *testing.T) {
	var asked []string
	answers := map[string]*http.Response{}
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		asked = append(asked, r.URL.Host)
		res := answers[r.URL.Host]
		if res == nil {
			return nil, errors.New("dial tcp: no such host")
		}
		res.Request = r
		return res, nil
	})}
	say := func(code int, body string, h ...string) *http.Response {
		res := &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
		for i := 0; i+1 < len(h); i += 2 {
			res.Header.Set(h[i], h[i+1])
		}
		return res
	}
	const feed, github = "updates.alma.now", "api.github.com"
	for _, c := range []struct {
		name           string
		feed, github   *http.Response
		want, err, ask string
	}{
		{"feed", say(200, `{"tag_name":"v2.0.0"}`), nil, `{"tag_name":"v2.0.0"}`, "", feed},
		{"no feed yet", say(404, "not found"), say(200, `{"tag_name":"v1.0.0"}`), `{"tag_name":"v1.0.0"}`, "", feed + " " + github},
		{"feed is a page", say(200, "<html>"), say(200, `{"tag_name":"v1.0.0"}`), `{"tag_name":"v1.0.0"}`, "", feed + " " + github},
		{"feed down, limit used up", nil, say(403, "{}", "X-RateLimit-Remaining", "0"), "",
			"Update check failed: too many requests to GitHub from this network, try again in an hour (HTTP 403)", feed + " " + github},
		{"both down", nil, nil, "", "fetch failed", feed + " " + github},
	} {
		asked = nil
		answers[feed], answers[github] = c.feed, c.github
		v, err := LatestRelease("", client)(context.Background())
		got, msg := "", ""
		if v != nil {
			got = string(jsonx.Marshal(v))
		}
		if err != nil {
			msg = err.Error()
		}
		if got != c.want || msg != c.err || strings.Join(asked, " ") != c.ask {
			t.Errorf("%s: %q %q, asked %v", c.name, got, msg, asked)
		}
	}
	asked = nil
	answers["mirror.invalid"] = say(200, `{"tag_name":"v3.0.0"}`)
	if v, err := LatestRelease("https://mirror.invalid/x", client)(context.Background()); err != nil || v == nil || len(asked) != 1 {
		t.Errorf("given address: %v %v, asked %v", v, err, asked)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// DefaultExtract and DefaultProbe run the real tar and the copy's own
// node; here a tar on PATH and a stand-in script.
func TestDefaultExtractProbe(t *testing.T) {
	if _, err := exec.LookPath("tar"); err != nil {
		t.Skip("no tar")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "a.tar.gz")
	os.WriteFile(file, tarball(t, "0.4.1300"), 0o644)
	out := filepath.Join(dir, "out")
	os.Mkdir(out, 0o755)
	if err := DefaultExtract(context.Background(), file, out); err != nil {
		t.Fatal(err)
	}
	if !IsInstalledCopy(filepath.Join(out, "alma-server-0.4.1300-linux-x64"), "0.4.1300") {
		t.Error("not extracted")
	}
	err := DefaultExtract(context.Background(), filepath.Join(dir, "missing.tar.gz"), out)
	if err == nil || !strings.HasPrefix(err.Error(), "tar -xzf: ") {
		t.Errorf("%v", err)
	}
	if err := DefaultProbe(context.Background(), filepath.Join(dir, "nowhere"), "0.4.1300"); err == nil || !strings.HasPrefix(err.Error(), "node "+filepath.Join(dir, "nowhere", "lib", "server.mjs")+": ") {
		t.Errorf("%v", err)
	}
}

func TestAnswers(t *testing.T) {
	h := newHarness(t, release("0.4.1300", nil, nil), ModeOff, nil)
	if got := string(jsonx.Marshal(h.u.InstallAnswer())); got != `{"status":"not-ready"}` {
		t.Error(got)
	}
	stagePackage(t, filepath.Join(h.versionsDir, "0.4.1300"), "0.4.1300")
	if o, ok := h.u.CheckAnswer(context.Background()); !ok || string(jsonx.Marshal(o)) != `{"status":"update-downloaded","version":"0.4.1300"}` {
		t.Error(o)
	}
	if o, ok := h.u.DownloadAnswer(context.Background()); !ok || string(jsonx.Marshal(o)) != `{"success":true}` {
		t.Error(o)
	}
	if got := string(jsonx.Marshal(h.u.InstallAnswer())); got != `{"status":"installing"}` {
		t.Error(got)
	}
}
