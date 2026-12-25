// Package simulators serves GET /api/simulators and POST
// /api/simulators/:udid/:action (B60): electron/simulator-live.ts
// listAllSimulators (simctl's iOS simulators, then the Android SDK's
// AVDs) and the iOS simulator boot/shutdown. B96: an Android emulator's
// boot and shutdown too (android.go); Node keeps only the boot-in-progress
// map it shares with the live view (/ws/simulator), through BootBridge.
package simulators

import (
	"bytes"
	"context"
	"errors"
	"math"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the routes' kill-switch name.
const Group = "simulators"

// Register adds the two routes. A nil booting leaves an Android
// emulator's boot and shutdown to Node.
func Register(r *router.Registry, booting BootBridge) {
	r.Handle(http.MethodGet, "/api/simulators", Group, false, list)
	r.Handle(http.MethodPost, "/api/simulators/:udid/:action", Group, false, func(w http.ResponseWriter, req *http.Request, body []byte, over bool) error {
		return act(w, req, booting)
	})
}

var (
	simulatorID = lazyre.New(`^(?:[0-9A-Fa-f-]{36}|android:[A-Za-z0-9._-]{1,128})$`)
	avdName     = lazyre.New(`^[A-Za-z0-9._-]{1,128}$`)
	iosRuntime  = lazyre.New(`SimRuntime\.iOS-(\d+)-(\d+)`)
	apiLevel    = lazyre.New(`android-(\d+)`)
	pidFile     = lazyre.New(`^pid_(\d+)\.ini$`)
	iPad        = lazyre.New(`(?i)iPad`)
	iPhone      = lazyre.New(`(?i)iPhone`)
	alreadyUp   = lazyre.New(`(?i)current state: Booted|Unable to boot device in current state: Booting`)
	alreadyDown = lazyre.New(`(?i)current state: Shutdown`)
)

const xcodeDeveloperDir = "/Applications/Xcode.app/Contents/Developer"

// goos is runtime.GOOS (tests swap it).
var goos = runtime.GOOS

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// simctlEnv: the Command Line Tools have no simulators, so an inherited
// DEVELOPER_DIR without them is replaced (or dropped).
func simctlEnv() []string {
	env := os.Environ()
	dir := os.Getenv("DEVELOPER_DIR")
	if dir != "" && exists(filepath.Join(dir, "Platforms", "iPhoneSimulator.platform")) {
		return env
	}
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, "DEVELOPER_DIR=") {
			out = append(out, kv)
		}
	}
	if exists(xcodeDeveloperDir) {
		out = append(out, "DEVELOPER_DIR="+xcodeDeveloperDir)
	}
	return out
}

// simctl is execFile('xcrun', ['simctl', …]): a failure is its stderr,
// else the error's message, trimmed.
func simctl(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	return simctlRun(ctx, timeout, nil, args...)
}

// simctlRun runs it, with input on its stdin when not nil (tests swap it).
var simctlRun = runSimctl

func runSimctl(ctx context.Context, timeout time.Duration, input *string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	full := append([]string{"simctl"}, args...)
	cmd := exec.CommandContext(ctx, "xcrun", full...)
	cmd.Cancel = func() error { return terminate(cmd.Process) }
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = simctlEnv()
	hideWindow(cmd)
	if input != nil {
		cmd.Stdin = strings.NewReader(*input)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &capped{w: &stdout, n: 16 * 1024 * 1024}
	cmd.Stderr = &capped{w: &stderr, n: 16 * 1024 * 1024}
	err := cmd.Run()
	if err == nil {
		return jsonx.DecodeUTF8(stdout.Bytes()), nil
	}
	msg := jsonx.DecodeUTF8(stderr.Bytes())
	if msg == "" {
		var ee *exec.ExitError
		switch {
		case errors.Is(err, exec.ErrNotFound):
			msg = "spawn xcrun ENOENT"
		case errors.As(err, &ee) || ctx.Err() != nil:
			msg = "Command failed: xcrun " + strings.Join(full, " ") + "\n"
		default:
			msg = err.Error()
		}
	}
	return "", errors.New(jsonx.TrimJS(msg))
}

// capped is execFile's maxBuffer: past it the call fails.
type capped struct {
	w *bytes.Buffer
	n int
}

func (c *capped) Write(p []byte) (int, error) {
	if len(p) > c.n {
		return 0, errors.New("maxBuffer length exceeded")
	}
	c.n -= len(p)
	return c.w.Write(p)
}

type device struct {
	obj     *jsonx.Object
	booted  bool
	version float64
	name    string
}

var collator = collate.New(language.Und)

func family(name, typeID string) string {
	switch {
	case iPad.MatchString(name) || iPad.MatchString(typeID):
		return "iPad"
	case iPhone.MatchString(name) || iPhone.MatchString(typeID):
		return "iPhone"
	}
	return "other"
}

// listIOS is listSimulators; ok=false is a rejection (which the list
// route drops).
func listIOS(ctx context.Context) ([]device, bool) {
	devs, err := listIOSErr(ctx)
	return devs, err == nil
}

// errSimctlList is a simctl list answer listSimulators throws on (a
// TypeError or JSON.parse's SyntaxError in Node).
var errSimctlList = errors.New("simctl list: unexpected output")

// listIOSErr is listSimulators with what it rejects with.
func listIOSErr(ctx context.Context) ([]device, error) {
	if goos != "darwin" {
		return nil, nil
	}
	out, err := simctl(ctx, 30*time.Second, "list", "-j", "devices", "available")
	if err != nil {
		return nil, err
	}
	v, err := jsonx.Parse([]byte(out))
	if err != nil {
		return nil, errSimctlList
	}
	root, ok := jsonx.AsObject(v)
	if !ok {
		return nil, errSimctlList
	}
	byRuntime, ok := jsonx.AsObject(root.Val("devices"))
	if !ok {
		return nil, errSimctlList
	}
	var devs []device
	for _, rid := range byRuntime.Keys() {
		m := iosRuntime.FindStringSubmatch(rid)
		if m == nil {
			continue
		}
		arr, isArr := byRuntime.Val(rid).([]any)
		if !isArr {
			return nil, errSimctlList
		}
		rt := "iOS " + m[1] + "." + m[2]
		for _, el := range arr {
			d, isObj := jsonx.AsObject(el)
			if !isObj {
				return nil, errSimctlList
			}
			name, isStr := d.Val("name").(string)
			if !isStr {
				return nil, errSimctlList // a.name.localeCompare would throw
			}
			typeID := ""
			if t, has := d.Get("deviceTypeIdentifier"); has && t != nil {
				typeID = jsonx.ToString(t)
			}
			o := jsonx.NewObject()
			if u, has := d.Get("udid"); has {
				o.Set("udid", u)
			}
			o.Set("name", name)
			state, has := d.Get("state")
			if has {
				o.Set("state", state)
			}
			o.Set("runtime", rt)
			o.Set("family", family(name, typeID))
			o.Set("platform", "ios")
			devs = append(devs, device{obj: o, booted: state == "Booted", version: versionOf(m[1], m[2]), name: name})
		}
	}
	sort.SliceStable(devs, func(i, j int) bool {
		a, b := devs[i], devs[j]
		if a.booted != b.booted {
			return a.booted
		}
		if a.version != b.version {
			return a.version > b.version
		}
		return collator.CompareString(a.name, b.name) < 0
	})
	return devs, nil
}

// versionOf is `iOS a.b` → a*100+b, the way the reduce adds them.
func versionOf(a, b string) float64 {
	return jsonx.StringToNumber(a)*100 + jsonx.StringToNumber(b)
}

// ---- Android ----

var androidVersions = map[float64]string{
	21: "5.0", 22: "5.1", 23: "6", 24: "7.0", 25: "7.1", 26: "8.0", 27: "8.1", 28: "9",
	29: "10", 30: "11", 31: "12", 32: "12L", 33: "13", 34: "14", 35: "15", 36: "16", 37: "17",
}

func home() string {
	h, _ := os.UserHomeDir()
	return h
}

func exe(name string) string {
	if goos == "windows" {
		return name + ".exe"
	}
	return name
}

func localAppData() string {
	if v := os.Getenv("LOCALAPPDATA"); v != "" {
		return v
	}
	return filepath.Join(home(), "AppData", "Local")
}

func sdkRoot() string {
	var list []string
	for _, k := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if v := os.Getenv(k); v != "" {
			list = append(list, v)
		}
	}
	switch goos {
	case "darwin":
		list = append(list, filepath.Join(home(), "Library", "Android", "sdk"))
	case "windows":
		list = append(list, filepath.Join(localAppData(), "Android", "Sdk"))
	default:
		list = append(list, filepath.Join(home(), "Android", "Sdk"), filepath.Join(home(), "Android", "sdk"))
	}
	for _, root := range list {
		if exists(filepath.Join(root, "emulator", exe("emulator"))) {
			return root
		}
	}
	return ""
}

func avdHome() string {
	if v := os.Getenv("ANDROID_AVD_HOME"); v != "" {
		return v
	}
	u := os.Getenv("ANDROID_USER_HOME")
	if u == "" {
		u = os.Getenv("ANDROID_EMULATOR_HOME")
	}
	if u == "" {
		u = filepath.Join(home(), ".android")
	}
	return filepath.Join(u, "avd")
}

var newline = lazyre.New(`\r?\n`)

func readIni(file string) map[string]string {
	out := map[string]string{}
	data, err := os.ReadFile(file)
	if err != nil {
		return out
	}
	for _, line := range newline.Split(jsonx.DecodeUTF8(data), -1) {
		if i := strings.IndexByte(line, '='); i > 0 {
			out[jsonx.TrimJS(line[:i])] = jsonx.TrimJS(line[i+1:])
		}
	}
	return out
}

// numberOr is `Number(s) || def`.
func numberOr(s string, has bool, def float64) float64 {
	if !has {
		return def
	}
	n := jsonx.StringToNumber(s)
	if n == 0 || math.IsNaN(n) {
		return def
	}
	return n
}

func listAndroid() []device {
	if sdkRoot() == "" {
		return nil
	}
	running := map[string]bool{}
	for _, dir := range discoveryDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			m := pidFile.FindStringSubmatch(e.Name())
			if m == nil || !alive(m[1]) {
				continue
			}
			ini := readIni(filepath.Join(dir, e.Name()))
			gp, has := ini["grpc.port"]
			if ini["avd.name"] == "" || numberOr(gp, has, 0) == 0 {
				continue
			}
			running[ini["avd.name"]] = true
		}
	}
	h := avdHome()
	entries, err := os.ReadDir(h)
	if err != nil {
		return nil
	}
	var devs []device
	for _, e := range entries { // readdirSync: sorted by name, as ReadDir
		n := e.Name()
		if !strings.HasSuffix(n, ".ini") {
			continue
		}
		n = n[:len(n)-4]
		if !avdName.MatchString(n) {
			continue
		}
		pointer := readIni(filepath.Join(h, n+".ini"))
		dir := filepath.Join(h, n+".avd")
		if p := pointer["path"]; p != "" && exists(p) {
			dir = p
		}
		if !exists(dir) {
			continue
		}
		cfg := readIni(filepath.Join(dir, "config.ini"))
		src, has := cfg["image.sysdir.1"]
		if !has {
			src = pointer["target"]
		}
		var api float64
		if m := apiLevel.FindStringSubmatch(src); m != nil {
			api = jsonx.StringToNumber(m[1])
		}
		w, hasW := cfg["hw.lcd.width"]
		ht, hasH := cfg["hw.lcd.height"]
		den, hasD := cfg["hw.lcd.density"]
		width, height := numberOr(w, hasW, 1080), numberOr(ht, hasH, 2400)
		density := numberOr(den, hasD, 420)
		display := cfg["avd.ini.displayname"]
		if display == "" {
			display = strings.ReplaceAll(n, "_", " ")
		}
		rt := "Android"
		if api != 0 {
			if v, ok := androidVersions[api]; ok {
				rt += " " + v
			} else {
				rt += " API " + jsonx.FormatNumber(api)
			}
		}
		state := "Shutdown"
		if running[n] {
			state = "Booted"
		}
		o := jsonx.NewObject()
		o.Set("udid", "android:"+n)
		o.Set("name", display)
		o.Set("state", state)
		o.Set("runtime", rt)
		o.Set("family", "Android")
		o.Set("platform", "android")
		o.Set("tablet", math.Min(width, height)/density*160 >= 600)
		devs = append(devs, device{obj: o, booted: running[n], name: display})
	}
	sort.SliceStable(devs, func(i, j int) bool {
		a, b := devs[i], devs[j]
		if a.booted != b.booted {
			return a.booted
		}
		return collator.CompareString(a.name, b.name) < 0
	})
	return devs
}

// nodeTmpdir is os.tmpdir() off Windows.
func nodeTmpdir() string {
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		if v := os.Getenv(k); v != "" {
			if len(v) > 1 && strings.HasSuffix(v, "/") {
				v = v[:len(v)-1]
			}
			return v
		}
	}
	return "/tmp"
}

// discoveryDirs is where each running emulator leaves its pid_<pid>.ini.
func discoveryDirs() []string {
	switch goos {
	case "darwin":
		return []string{filepath.Join(home(), "Library", "Caches", "TemporaryItems", "avd", "running")}
	case "windows":
		return []string{filepath.Join(localAppData(), "Temp", "avd", "running")}
	}
	var dirs []string
	if v := os.Getenv("XDG_RUNTIME_DIR"); v != "" {
		dirs = append(dirs, filepath.Join(v, "avd", "running"))
	}
	name := ""
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	return append(dirs, filepath.Join(nodeTmpdir(), "android-"+name, "avd", "running"))
}

func list(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ios, _ := listIOS(r.Context())
	all := append(ios, listAndroid()...)
	arr := make([]any, 0, len(all))
	for _, d := range all {
		arr = append(arr, d.obj)
	}
	o := jsonx.NewObject()
	o.Set("devices", arr)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

const bootTimeout = 120 * time.Second

func act(w http.ResponseWriter, r *http.Request, booting BootBridge) error {
	udid, action := router.Param(r, "udid"), router.Param(r, "action")
	if !simulatorID.MatchString(udid) || (action != "boot" && action != "shutdown") {
		httpx.Error(w, r, http.StatusBadRequest, "bad request")
		return nil
	}
	ctx := context.WithoutCancel(r.Context())
	var err error
	if name, ok := strings.CutPrefix(udid, "android:"); ok {
		if booting == nil {
			return httpx.ErrDefer
		}
		var served bool
		if served, err = actAndroid(ctx, booting, name, action); !served {
			return httpx.ErrDefer // the bridge failed before anything ran
		}
	} else if action == "boot" {
		if _, err = simctl(ctx, 30*time.Second, "boot", udid); err != nil && alreadyUp.MatchString(err.Error()) {
			err = nil
		}
		if err == nil {
			_, err = simctl(ctx, bootTimeout, "bootstatus", udid, "-b")
		}
	} else if _, err = simctl(ctx, 30*time.Second, "shutdown", udid); err != nil && alreadyDown.MatchString(err.Error()) {
		err = nil
	}
	if err != nil {
		msg := err.Error()
		if msg == "" {
			msg = action + " failed"
		}
		httpx.Error(w, r, http.StatusInternalServerError, msg)
		return nil
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}
