// Package health is GET /api/health: {status, timestamp, name}, where name
// is the "Device name" setting or else this computer's name
// (electron/mobile-identity.ts macDisplayName).
package health

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Group is the route group's kill-switch name.
const Group = "health"

const maxDeviceNameLength = 60

// GoReady reports whether readiness is Go's (G18): /api/health answers ok
// once the Node server has been up or Go has the database open, and stays
// ok while the Node child restarts. ALMA_NODE_GEN_HEALTH=1 (or OWNER /
// REGISTRY) keeps it tied to the Node child being up right now.
func GoReady() bool {
	return os.Getenv("ALMA_NODE_GEN_HEALTH") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// Ready is the readiness /api/health reports: nodeUp alone with the kill
// switch, else nodeUp or dbOpen.
func Ready(nodeUp, dbOpen func() bool) func() bool {
	if !GoReady() {
		return nodeUp
	}
	return func() bool { return nodeUp() || dbOpen() }
}

// Service answers /api/health.
type Service struct {
	DB           func() *sql.DB // nil until the database is open
	Ready        func() bool    // the server is ready (Ready)
	DataDir      string         // where chat_threads.db and the device id live
	Daemon       bool           // true when running as a background OS daemon (ALMA_DAEMON=1 / --daemon)
	Version      string         // server version (ALMA_VERSION or bundle VERSION / server.mjs header)
	BuildVersion string         // Go binary build version stamped via -ldflags -X main.buildVersion
	ExecPath     string         // resolved executable path, for daemon upgrade detection
	// Headless says this computer has no desktop to show (a server, a
	// container); nil or false: it has one, or that isn't known yet.
	Headless func() bool

	deviceID string

	mu        sync.Mutex
	auto      string
	stamp     string // app_settings.updated_at the cached custom name is from
	custom    string
	hasCustom bool
}

// Invalidate drops the cached names (after a settings write; Node re-reads
// the computer name then too).
func (s *Service) Invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.auto, s.stamp, s.hasCustom = "", "", false
}

// Get is GET /api/health.
func (s *Service) Get(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.Ready != nil && !s.Ready() {
		o := jsonx.NewObject()
		o.Set("status", "starting")
		httpx.JSON(w, r, http.StatusServiceUnavailable, o)
		return nil
	}
	o := jsonx.NewObject()
	o.Set("status", "ok")
	o.Set("timestamp", time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
	o.Set("name", s.name(r.Context()))
	if id := s.DeviceID(); id != "" {
		o.Set("deviceId", id)
	}
	if s.Headless != nil && s.Headless() {
		// Remote Desktop has nothing to show: the desktop and the phones
		// leave it out for this computer (Discord: Kayphoon).
		o.Set("display", false)
	}
	if uid := os.Getuid(); uid >= 0 { // -1 on Windows
		// Whose server this is: another user's desktop app on the same
		// computer must not attach to it (desktop sidecar fa6Claim).
		o.Set("uid", uid)
	}
	if s.Daemon {
		// Tells the desktop app (sidecar fa6Claim) this server is the user's
		// managed background daemon and must be attached to rather than killed.
		o.Set("daemon", true)
		if s.DataDir != "" {
			o.Set("dataDir", s.DataDir)
		}
		if s.ExecPath != "" {
			o.Set("execPath", s.ExecPath)
		}
	}
	if s.Version != "" {
		o.Set("version", s.Version)
	}
	if s.BuildVersion != "" {
		o.Set("goVersion", s.BuildVersion)
		if s.Version != "" && s.BuildVersion != s.Version {
			o.Set("versionMismatch", true)
		}
	}
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// DeviceIDFile is mobile-identity.ts DEVICE_ID_FILE.
const DeviceIDFile = "device-id"

var deviceIDRe = lazyre.New(`^[0-9a-fA-F-]{16,64}$`)

func readDeviceID(file string) string {
	b, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	if v := strings.TrimSpace(string(b)); deviceIDRe.MatchString(v) {
		return v
	}
	return ""
}

// DeviceID is stableDeviceId: this computer's random id, made once in
// DataDir (Node and Go share the file; whichever writes first wins), so a
// phone reaching it two ways keeps one row for it (Discord: Been). "" when
// it cannot be kept.
func (s *Service) DeviceID() string {
	if s.DataDir == "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deviceID != "" {
		return s.deviceID
	}
	file := filepath.Join(s.DataDir, DeviceIDFile)
	id := readDeviceID(file)
	if id == "" {
		var b [16]byte
		if _, err := rand.Read(b[:]); err == nil {
			b[6] = b[6]&0x0f | 0x40
			b[8] = b[8]&0x3f | 0x80
			if f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644); err == nil {
				_, _ = fmt.Fprintf(f, "%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
				_ = f.Close()
			}
		}
		id = readDeviceID(file)
	}
	s.deviceID = id
	return id
}

// Name is macDisplayName(): the device name setting, else the automatic
// one.
func (s *Service) Name(ctx context.Context) string { return s.name(ctx) }

func (s *Service) name(ctx context.Context) string {
	if c, ok := s.customName(ctx); ok {
		return c
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.auto == "" {
		s.auto = AutoDeviceName()
	}
	return s.auto
}

// customName reads settings.deviceName, re-parsing the row only when its
// updated_at moved.
func (s *Service) customName(ctx context.Context) (string, bool) {
	if s.DB == nil {
		return "", false
	}
	db := s.DB()
	if db == nil {
		return "", false
	}
	var stamp string
	if err := db.QueryRowContext(ctx, `SELECT updated_at FROM app_settings WHERE id = 'default'`).Scan(&stamp); err != nil {
		return "", false
	}
	s.mu.Lock()
	if stamp == s.stamp {
		c, ok := s.custom, s.hasCustom
		s.mu.Unlock()
		return c, ok
	}
	s.mu.Unlock()
	var raw string
	if err := db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw); err != nil {
		return "", false
	}
	custom := ""
	if v, err := jsonx.Parse([]byte(raw)); err == nil {
		if o, ok := jsonx.AsObject(v); ok {
			custom = ResolveDeviceName(o.Val("deviceName"), "")
		}
	}
	s.mu.Lock()
	s.stamp, s.custom, s.hasCustom = stamp, custom, custom != ""
	s.mu.Unlock()
	return custom, custom != ""
}

// ResolveDeviceName ports resolveDeviceName: whitespace runs collapsed,
// trimmed, cut to 60 UTF-16 units, trimmed again; auto when nothing is left.
func ResolveDeviceName(custom any, auto string) string {
	str, ok := custom.(string)
	if !ok {
		return auto
	}
	var b strings.Builder
	space := false
	for _, r := range str {
		if jsonx.IsJSSpace(r) {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(r)
	}
	t := jsonx.TrimJS(b.String())
	if u := utf16.Encode([]rune(t)); len(u) > maxDeviceNameLength {
		u = u[:maxDeviceNameLength]
		// A pair cut in half is a lone surrogate, which the JSON writer
		// turns into U+FFFD.
		if utf16.IsSurrogate(rune(u[len(u)-1])) {
			u[len(u)-1] = 0xFFFD
		}
		t = jsonx.TrimJS(string(utf16.Decode(u)))
	}
	if t == "" {
		return auto
	}
	return t
}

var localSuffix = lazyre.New(`(?i)\.(local|lan)$`)

// AutoDeviceName is mobile-identity.ts autoDeviceName, uncached.
func AutoDeviceName() string {
	name := ""
	if runtime.GOOS == "darwin" {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--get", "ComputerName").Output()
		cancel()
		if err == nil {
			name = jsonx.TrimJS(string(out))
		}
	}
	if name == "" {
		h, _ := os.Hostname()
		name = localSuffix.ReplaceAllString(h, "")
	}
	return name
}
