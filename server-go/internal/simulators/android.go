package simulators

// B96: an Android emulator's boot and shutdown (electron/android-emulator.ts
// bootAndroidEmulator / shutdownAndroidEmulator), Go's from end to end:
// the emulator process, its discovery file, and the gRPC calls to its
// EmulatorController (getStatus, setVmState) over plain HTTP/2.
//
// The one thing Go asks Node is the AVD's entry in the boot-in-progress map
// (`booting`), which the live view (/ws/simulator) shares: a boot already
// in progress there is joined, and while Go boots, the map holds a promise
// Go settles, so the live view never starts a second emulator.

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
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

// BootBridge is nodebridge.Client.AndroidBoot: op "join" (args name) and
// op "release" (args name, token, error).
type BootBridge func(ctx context.Context, op string, args *jsonx.Object) (*jsonx.Object, error)

// Timings are android-emulator.ts's (tests shorten them).
var (
	bootTimeoutAndroid = 240 * time.Second
	discoveryTimeout   = 60 * time.Second
	stopTimeout        = 30 * time.Second
	pollEvery          = 700 * time.Millisecond
	grpcDeadline       = 5 * time.Second
)

const (
	tooOld          = "This Android emulator is too old: update it in Android Studio’s SDK Manager"
	noController    = "The emulator’s gRPC description has no EmulatorController"
	grpcService     = "/android.emulation.control.EmulatorController/"
	statusBootedTag = 3 // EmulatorStatus.booted
	vmStateTag      = 1 // VmRunState.state
	vmShutdown      = 5 // VmRunState.RunState.SHUTDOWN
)

type running struct {
	pid      int
	avd      string
	grpcPort string // Number(grpc.port), as a JS string
	token    string
	serial   int // Number(port.serial) || 0: adb's emulator-<serial>
}

// runningEmulators is runningEmulators(): every live pid_<pid>.ini with an
// AVD name and a gRPC port.
func runningEmulators() []running {
	var out []running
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
			port := numberOr(gp, has, 0)
			if ini["avd.name"] == "" || port == 0 {
				continue
			}
			pid, _ := strconv.Atoi(m[1])
			sp, hasSP := ini["port.serial"]
			serial := int(numberOr(sp, hasSP, 0))
			out = append(out, running{pid: pid, avd: ini["avd.name"], grpcPort: jsonx.FormatNumber(port), token: ini["grpc.token"], serial: serial})
		}
	}
	return out
}

func runningAvd(name string) *running {
	for _, r := range runningEmulators() {
		if r.avd == name {
			return &r
		}
	}
	return nil
}

// avdExists is readAvd(name) !== null.
func avdExists(name string) bool {
	h := avdHome()
	pointer := readIni(filepath.Join(h, name+".ini"))
	dir := filepath.Join(h, name+".avd")
	if p := pointer["path"]; p != "" && exists(p) {
		dir = p
	}
	return exists(dir)
}

// waitFor is waitFor(): poll every pollEvery until poll answers, failed
// names a reason, or the time is up.
func waitFor(ctx context.Context, what string, timeout time.Duration, poll func() bool, failed func() string) error {
	until := time.Now().Add(timeout)
	for {
		if failed != nil {
			if why := failed(); why != "" {
				return errors.New(why)
			}
		}
		if poll() {
			return nil
		}
		if time.Now().After(until) {
			return errors.New("Timed out waiting for " + what)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollEvery):
		}
	}
}

var (
	errorLine   = lazyre.New(`(?i)ERROR|FATAL|error:`)
	errorPrefix = lazyre.New(`(?i)^[^\n\r\x{2028}\x{2029}]*?(ERROR|FATAL)[\t\n\v\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]*\|?[\t\n\v\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]*`)
)

// tail is tail(log): the last two error lines, joined, without the first
// one's "… ERROR | " prefix.
func tail(file string) string {
	data, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	var lines []string
	for _, l := range newline.Split(jsonx.DecodeUTF8(data), -1) {
		if errorLine.MatchString(l) {
			lines = append(lines, l)
		}
	}
	if len(lines) > 2 {
		lines = lines[len(lines)-2:]
	}
	// JS `.` stops at line terminators; after the split only U+2028/U+2029
	// are left, which errorPrefix's lazy prefix does not cross either.
	joined := strings.Join(lines, " ")
	if loc := errorPrefix.FindStringIndex(joined); loc != nil {
		joined = joined[loc[1]:]
	}
	return joined
}

// emulatorTmpdir is os.tmpdir().
func emulatorTmpdir() string {
	if goos == "windows" {
		return os.TempDir()
	}
	return nodeTmpdir()
}

// controller is connect(): the gRPC client of one running emulator.
type controller struct {
	hc    *http.Client
	base  string
	token string
}

var h2c = func() *http.Transport {
	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true)
	return &http.Transport{Protocols: p, Proxy: nil, DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext}
}()

// connect is connect(root, r): it fails as loadController does when the
// SDK's emulator_controller.proto is missing or describes no
// EmulatorController. The field numbers are the proto's (wire-stable).
func connect(root string, r *running) (*controller, error) {
	lib := filepath.Join(root, "emulator", "lib")
	data, err := os.ReadFile(filepath.Join(lib, "emulator_controller.proto"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errors.New(tooOld)
		}
		return nil, err
	}
	if !protoPackage.Match(data) || !protoService.Match(data) {
		return nil, errors.New(noController)
	}
	return &controller{hc: &http.Client{Transport: h2c}, base: "http://127.0.0.1:" + r.grpcPort, token: r.token}, nil
}

var (
	protoPackage = lazyre.New(`(?m)^\s*package\s+android\.emulation\.control\s*;`)
	protoService = lazyre.New(`(?m)^\s*service\s+EmulatorController\s*\{`)
)

// grpcError is a call's failure: code is grpc-status (0 for a transport
// failure).
type grpcError struct {
	code int
	msg  string
}

func (e *grpcError) Error() string { return e.msg }

// call is one unary call with a deadline: msg is the encoded request.
func (c *controller) call(ctx context.Context, method string, msg []byte, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	frame := make([]byte, 5+len(msg))
	binary.BigEndian.PutUint32(frame[1:5], uint32(len(msg)))
	copy(frame[5:], msg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+grpcService+method, bytes.NewReader(frame))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	req.Header.Set("Grpc-Timeout", strconv.FormatInt(timeout.Milliseconds(), 10)+"m")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, &grpcError{msg: err.Error()}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, &grpcError{msg: err.Error()}
	}
	st := resp.Trailer.Get("Grpc-Status")
	gm := resp.Trailer.Get("Grpc-Message")
	if st == "" { // trailers-only
		st, gm = resp.Header.Get("Grpc-Status"), resp.Header.Get("Grpc-Message")
	}
	if resp.StatusCode != http.StatusOK || st != "0" {
		code, _ := strconv.Atoi(st)
		if gm == "" {
			gm = fmt.Sprintf("grpc status %s (http %d)", st, resp.StatusCode)
		}
		return nil, &grpcError{code: code, msg: gm}
	}
	if len(body) < 5 || int(binary.BigEndian.Uint32(body[1:5])) != len(body)-5 || body[0] != 0 {
		return nil, &grpcError{msg: "bad gRPC response"}
	}
	return body[5:], nil
}

// booted reads EmulatorStatus.booted from a getStatus answer.
func booted(msg []byte) (bool, error) {
	out := false
	for len(msg) > 0 {
		key, n := binary.Uvarint(msg)
		if n <= 0 {
			return false, errors.New("bad EmulatorStatus")
		}
		msg = msg[n:]
		tag, wire := key>>3, key&7
		switch wire {
		case 0:
			v, n := binary.Uvarint(msg)
			if n <= 0 {
				return false, errors.New("bad EmulatorStatus")
			}
			msg = msg[n:]
			if tag == statusBootedTag {
				out = v != 0
			}
		case 1, 5:
			w := 8
			if wire == 5 {
				w = 4
			}
			if len(msg) < w {
				return false, errors.New("bad EmulatorStatus")
			}
			msg = msg[w:]
		case 2:
			l, n := binary.Uvarint(msg)
			if n <= 0 || uint64(len(msg)-n) < l {
				return false, errors.New("bad EmulatorStatus")
			}
			msg = msg[n+int(l):]
		default:
			return false, errors.New("bad EmulatorStatus")
		}
	}
	return out, nil
}

// spawnEmulator starts `emulator -avd name …` detached, its output in log;
// exited reports the exit's reason once it has exited.
func spawnEmulator(root, name string) (exited func() string, err error) {
	log := filepath.Join(emulatorTmpdir(), "alma-emulator-"+name+".log")
	f, err := os.OpenFile(log, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(filepath.Join(root, "emulator", exe("emulator")),
		"-avd", name, "-no-window", "-no-audio", "-no-boot-anim", "-grpc-use-token", "-feature", "-Vulkan")
	env := []string{}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "ANDROID_SDK_ROOT=") && !strings.HasPrefix(kv, "ANDROID_HOME=") {
			env = append(env, kv)
		}
	}
	cmd.Env = append(env, "ANDROID_SDK_ROOT="+root, "ANDROID_HOME="+root)
	cmd.Stdout, cmd.Stderr = f, f
	detach(cmd)
	err = cmd.Start()
	f.Close()
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	why := ""
	go func() {
		cmd.Wait()
		code := "null" // killed by a signal
		if c := cmd.ProcessState.ExitCode(); c >= 0 {
			code = strconv.Itoa(c)
		}
		msg := tail(log)
		if msg == "" {
			msg = "The emulator exited with " + code
		}
		mu.Lock()
		why = msg
		mu.Unlock()
	}()
	return func() string { mu.Lock(); defer mu.Unlock(); return why }, nil
}

// bootAndroid is bootAndroidEmulator(name) without the booting map
// (bootShared adds it).
func bootAndroid(ctx context.Context, name string) (*running, error) {
	root := sdkRoot()
	if root == "" {
		return nil, errors.New("No Android SDK with an emulator on this computer")
	}
	if !avdExists(name) {
		return nil, errors.New("No Android Virtual Device named " + name)
	}
	r := runningAvd(name)
	exited := func() string { return "" }
	if r == nil {
		var err error
		if exited, err = spawnEmulator(root, name); err != nil {
			return nil, err
		}
		if err := waitFor(ctx, "the emulator to start", discoveryTimeout, func() bool {
			r = runningAvd(name)
			return r != nil
		}, exited); err != nil {
			return nil, err
		}
	}
	c, err := connect(root, r)
	if err != nil {
		return nil, err
	}
	pid := strconv.Itoa(r.pid)
	return r, waitFor(ctx, "Android to boot", bootTimeoutAndroid, func() bool {
		msg, err := c.call(ctx, "getStatus", nil, grpcDeadline)
		if err != nil {
			return false
		}
		ok, err := booted(msg)
		return err == nil && ok
	}, func() string {
		if why := exited(); why != "" {
			return why
		}
		if alive(pid) {
			return ""
		}
		return "The emulator exited"
	})
}

// shutdownAndroid is shutdownAndroidEmulator(name).
func shutdownAndroid(ctx context.Context, name string) error {
	r := runningAvd(name)
	root := sdkRoot()
	if r == nil || root == "" {
		return nil
	}
	c, err := connect(root, r)
	if err != nil {
		return err
	}
	if _, err := c.call(ctx, "setVmState", []byte{vmStateTag << 3, vmShutdown}, grpcDeadline); err != nil {
		if err := signal(r.pid, false); err != nil {
			return err
		}
	}
	pid := strconv.Itoa(r.pid)
	if waitFor(ctx, "the emulator to stop", stopTimeout, func() bool { return !alive(pid) }, nil) != nil {
		signal(r.pid, true)
	}
	return nil
}

// actAndroid serves POST /api/simulators/android:<name>/:action. ok=false
// leaves the request to Node (the bridge failed before anything ran).
func actAndroid(ctx context.Context, bridge BootBridge, name, action string) (bool, error) {
	if action == "shutdown" {
		return true, shutdownAndroid(ctx, name)
	}
	args := jsonx.NewObject()
	args.Set("name", name)
	j, err := bridge(ctx, "join", args)
	if err != nil {
		return false, nil
	}
	if threw, ok := j.Val("threw").(string); ok {
		return true, errors.New(threw)
	}
	if j.Val("joined") == true {
		if msg, ok := j.Val("error").(string); ok {
			return true, errors.New(msg)
		}
		return true, nil
	}
	token, _ := j.Val("token").(string)
	_, bootErr := bootAndroid(ctx, name)
	rel := jsonx.NewObject()
	rel.Set("name", name)
	rel.Set("token", token)
	if bootErr != nil {
		rel.Set("error", bootErr.Error())
	} else {
		rel.Set("error", nil)
	}
	// A release that fails leaves the entry to its own timeout.
	bridge(context.WithoutCancel(ctx), "release", rel)
	return true, bootErr
}

// booting is android-emulator.ts's booting map once it is Go's (the live
// view is Go's too): one boot per AVD, joined by whoever asks meanwhile.
var (
	bootingMu sync.Mutex
	booting   = map[string]*bootRun{}
)

type bootRun struct {
	done chan struct{}
	r    *running
	err  error
}

func isBooting(name string) bool {
	bootingMu.Lock()
	defer bootingMu.Unlock()
	return booting[name] != nil
}

// bootShared is bootAndroidEmulator(name): the boot runs on its own, so a
// caller that stops waiting leaves it to the others (tests swap it).
var bootShared = func(ctx context.Context, name string) (*running, error) {
	bootingMu.Lock()
	b := booting[name]
	if b == nil {
		b = &bootRun{done: make(chan struct{})}
		booting[name] = b
		go func() {
			r, err := bootAndroid(context.Background(), name)
			bootingMu.Lock()
			b.r, b.err = r, err
			delete(booting, name)
			bootingMu.Unlock()
			close(b.done)
		}()
	}
	bootingMu.Unlock()
	select {
	case <-b.done:
		if b.err != nil {
			return nil, b.err
		}
		return b.r, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// OwnBoot is the BootBridge once the live view is Go's: "join" runs (or
// joins) Go's own boot and answers as a joined one; "release" has nothing
// to settle.
func OwnBoot(ctx context.Context, op string, args *jsonx.Object) (*jsonx.Object, error) {
	out := jsonx.NewObject()
	if op != "join" {
		return out, nil
	}
	name, _ := args.Val("name").(string)
	out.Set("joined", true)
	if _, err := bootShared(ctx, name); err != nil {
		out.Set("error", err.Error())
	}
	return out, nil
}
