package screenlive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The Mac's menu bar and Dock, shown or hidden from the phone (the Session
// sheet's 菜单栏 / 程序坞; screen-mac-chrome.ts). Hidden is macOS's own
// "automatically hide and show": they slide in when the pointer reaches
// their edge. The Mac's own settings are noted before the first change and
// put back when the last phone leaves.

// MacChrome: what stays on screen (not auto-hidden).
type MacChrome struct{ MenuBar, Dock bool }

// MacChromeWant: what the phone asked for; nil leaves it.
type MacChromeWant struct{ MenuBar, Dock *bool }

// ParseChrome reads "true, false" (auto-hide menu bar, auto-hide Dock).
func ParseChrome(out string) *MacChrome {
	parts := strings.Split(out, ",")
	if len(parts) != 2 {
		return nil
	}
	for i := range parts {
		parts[i] = strings.ToLower(strings.TrimSpace(parts[i]))
		if parts[i] != "true" && parts[i] != "false" {
			return nil
		}
	}
	return &MacChrome{MenuBar: parts[0] != "true", Dock: parts[1] != "true"}
}

// ChromeScript is the AppleScript that sets want ("" when nothing is asked).
func ChromeScript(want MacChromeWant) string {
	var sets []string
	if want.MenuBar != nil {
		sets = append(sets, fmt.Sprintf("set autohide menu bar to %t", !*want.MenuBar))
	}
	if want.Dock != nil {
		sets = append(sets, fmt.Sprintf("set autohide to %t", !*want.Dock))
	}
	if len(sets) == 0 {
		return ""
	}
	return "tell application \"System Events\" to tell dock preferences\n" + strings.Join(sets, "\n") + "\nend tell"
}

func chromeWant(c MacChrome) MacChromeWant {
	m, d := c.MenuBar, c.Dock
	return MacChromeWant{MenuBar: &m, Dock: &d}
}

var defaultsTrue = lazyre.New(`(?i)^(1|true|yes)$`)

func helperEnv(base []string) []string {
	out := make([]string, 0, len(base))
	for _, kv := range base {
		if !strings.HasPrefix(kv, "__CFBundleIdentifier=") {
			out = append(out, kv)
		}
	}
	return out
}

func osascript(ctx context.Context, script string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var stderr strings.Builder
	cmd := exec.CommandContext(ctx, "osascript", "-e", script)
	cmd.Env = helperEnv(os.Environ())
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(err.Error())
		}
		return "", errors.New(msg)
	}
	return strings.TrimSpace(string(out)), nil
}

// readDefaultsBool: one defaults key as a boolean; unset is false.
func readDefaultsBool(ctx context.Context, domain, key string) bool {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "defaults", "read", domain, key).Output()
	return err == nil && defaultsTrue.MatchString(strings.TrimSpace(string(out)))
}

// readChromeDefaults reads the preferences themselves, not through System
// Events: asking System Events needs the Automation permission, and a
// phone only opening the screen must never put that prompt on the Mac.
func readChromeDefaults(ctx context.Context) *MacChrome {
	var menuHidden, dockHidden bool
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); menuHidden = readDefaultsBool(ctx, "NSGlobalDomain", "_HIHideMenuBar") }()
	go func() { defer wg.Done(); dockHidden = readDefaultsBool(ctx, "com.apple.dock", "autohide") }()
	wg.Wait()
	return &MacChrome{MenuBar: !menuHidden, Dock: !dockHidden}
}

type MacChromeControl struct {
	run     func(ctx context.Context, script string) (string, error)
	readNow func(ctx context.Context) *MacChrome
	chain   opChain

	mu sync.Mutex
	// original: the Mac's own settings, from before the first phone changed them.
	original *MacChrome
	// file keeps original on disk while it is changed ("": memory only), so
	// a quit or crash mid-session is put right at the next start
	// (RestoreLeftover) instead of leaving the Dock and menu bar pinned
	// (#969).
	file string
}

// macChromeFile is the shape of the file original is kept in.
type macChromeFile struct {
	MenuBar bool `json:"menuBar"`
	Dock    bool `json:"dock"`
}

// KeepIn makes the control keep the Mac's own settings in path while a
// phone has them changed.
func (m *MacChromeControl) KeepIn(path string) *MacChromeControl {
	m.file = path
	return m
}

func (m *MacChromeControl) writeFile(was MacChrome) {
	if m.file == "" {
		return
	}
	b, _ := json.Marshal(macChromeFile(was))
	if err := os.MkdirAll(filepath.Dir(m.file), 0o755); err == nil {
		tmp := m.file + ".tmp"
		if err = os.WriteFile(tmp, b, 0o644); err == nil {
			err = os.Rename(tmp, m.file)
		}
		if err == nil {
			return
		}
		log.Printf("[screen-live] menu bar and Dock: keeping the Mac's own settings: %v", err)
	}
}

func (m *MacChromeControl) removeFile() {
	if m.file != "" {
		if err := os.Remove(m.file); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("[screen-live] menu bar and Dock: %v", err)
		}
	}
}

// RestoreLeftover puts back settings a phone changed before Alma last
// went without putting them back (a quit or crash mid-session). Nothing
// runs when there is no such file.
func (m *MacChromeControl) RestoreLeftover() error {
	if m.file == "" {
		return nil
	}
	var err error
	m.chain.run(func() {
		m.mu.Lock()
		live := m.original != nil
		m.mu.Unlock()
		if live {
			return // a phone has them now; its Restore puts them back
		}
		b, rerr := os.ReadFile(m.file)
		if rerr != nil {
			return
		}
		var was macChromeFile
		if json.Unmarshal(b, &was) != nil {
			m.removeFile()
			return
		}
		if _, err = m.run(context.Background(), ChromeScript(chromeWant(MacChrome(was)))); err != nil {
			return // kept: the next start tries again
		}
		log.Printf("[screen-live] menu bar and Dock: the Mac's own settings put back (a phone had them changed when Alma last quit)")
		m.removeFile()
	})
	return err
}

// NewMacChromeControl: nil run and readNow are osascript and defaults.
func NewMacChromeControl(run func(context.Context, string) (string, error), readNow func(context.Context) *MacChrome) *MacChromeControl {
	if run == nil {
		run = osascript
	}
	if readNow == nil {
		readNow = readChromeDefaults
	}
	return &MacChromeControl{run: run, readNow: readNow}
}

func (m *MacChromeControl) Read() *MacChrome {
	var out *MacChrome
	m.chain.run(func() { out = m.readNow(context.Background()) })
	return out
}

// Set sets what the phone asked for; the answer is the state after.
func (m *MacChromeControl) Set(want MacChromeWant) (*MacChrome, error) {
	var out *MacChrome
	var err error
	m.chain.run(func() {
		script := ChromeScript(want)
		before := m.readNow(context.Background())
		out = before
		if script == "" || before == nil {
			return
		}
		m.mu.Lock()
		first := m.original == nil
		if first {
			was := *before
			m.original = &was
		}
		m.mu.Unlock()
		if first {
			m.writeFile(*before)
		}
		if _, err = m.run(context.Background(), script); err != nil {
			out = nil
			return
		}
		after := *before
		if want.MenuBar != nil {
			after.MenuBar = *want.MenuBar
		}
		if want.Dock != nil {
			after.Dock = *want.Dock
		}
		out = &after
	})
	return out, err
}

// Restore: the phone left, the Mac's own settings again.
func (m *MacChromeControl) Restore() error {
	var err error
	m.chain.run(func() {
		m.mu.Lock()
		was := m.original
		m.original = nil
		m.mu.Unlock()
		if was == nil {
			return
		}
		if _, err = m.run(context.Background(), ChromeScript(chromeWant(*was))); err == nil {
			m.removeFile()
		}
	})
	return err
}

func (m *MacChromeControl) Changed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.original != nil
}
