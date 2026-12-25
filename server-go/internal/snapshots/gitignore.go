package snapshots

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/store"
)

// IgnoreMode is settings.git.snapshotIgnoreMode:
//   - "exclude" (default): write .alma-snapshots to <gitdir>/info/exclude
//   - "gitignore": append .alma-snapshots to <workspace>/.gitignore
//   - "off": never modify any Git ignore/exclude file
type IgnoreMode string

const (
	IgnoreModeExclude   IgnoreMode = "exclude"
	IgnoreModeGitignore IgnoreMode = "gitignore"
	IgnoreModeOff       IgnoreMode = "off"
)

// NormalizeIgnoreMode maps any settings value to a valid IgnoreMode, defaulting to "exclude".
func NormalizeIgnoreMode(v any) IgnoreMode {
	if s, ok := v.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case string(IgnoreModeExclude):
			return IgnoreModeExclude
		case string(IgnoreModeGitignore):
			return IgnoreModeGitignore
		case string(IgnoreModeOff):
			return IgnoreModeOff
		}
	}
	return IgnoreModeExclude
}

// IgnoreModeFromSettingsJSON extracts git.snapshotIgnoreMode from app_settings JSON.
func IgnoreModeFromSettingsJSON(raw string) IgnoreMode {
	if raw == "" {
		return IgnoreModeExclude
	}
	var v struct {
		Git *struct {
			SnapshotIgnoreMode any `json:"snapshotIgnoreMode"`
		} `json:"git"`
	}
	if json.Unmarshal([]byte(raw), &v) != nil || v.Git == nil {
		return IgnoreModeExclude
	}
	return NormalizeIgnoreMode(v.Git.SnapshotIgnoreMode)
}

var (
	ignoreModeMu     sync.RWMutex
	ignoreModeReader func() IgnoreMode
)

// SetIgnoreModeReader overrides how git.snapshotIgnoreMode is read (nil restores SQLite lookup).
func SetIgnoreModeReader(fn func() IgnoreMode) {
	ignoreModeMu.Lock()
	ignoreModeReader = fn
	ignoreModeMu.Unlock()
}

func readIgnoreMode() IgnoreMode {
	ignoreModeMu.RLock()
	fn := ignoreModeReader
	ignoreModeMu.RUnlock()
	if fn != nil {
		return NormalizeIgnoreMode(string(fn()))
	}
	return readIgnoreModeFromStore()
}

func readIgnoreModeFromStore() IgnoreMode {
	dbPath := filepath.Join(store.DataDir(), store.DBFile)
	if _, err := os.Stat(dbPath); err != nil {
		return IgnoreModeExclude
	}
	db, err := store.OpenReadOnly(dbPath)
	if err != nil {
		return IgnoreModeExclude
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var raw sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw); err != nil || !raw.Valid {
		return IgnoreModeExclude
	}
	return IgnoreModeFromSettingsJSON(raw.String)
}

var snapshotIgnorePatterns = map[string]bool{
	".alma-snapshots":       true,
	".alma-snapshots/":      true,
	"/.alma-snapshots":      true,
	"/.alma-snapshots/":     true,
	".alma-snapshots/*":     true,
	"/.alma-snapshots/*":    true,
	".alma-snapshots/**":    true,
	"/.alma-snapshots/**":   true,
	"**/.alma-snapshots":    true,
	"**/.alma-snapshots/":   true,
	"**/.alma-snapshots/*":  true,
	"**/.alma-snapshots/**": true,
}

// HasSnapshotIgnoreEntry reports whether content already contains an entry
// equivalent to ignoring .alma-snapshots.
func HasSnapshotIgnoreEntry(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		t := jsonx.TrimJS(line)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "!") {
			continue
		}
		if snapshotIgnorePatterns[t] {
			return true
		}
	}
	return false
}

var gitdirLineRe = lazyre.New(`(?m)^\s*gitdir:\s*(.+?)\s*$`)

type gitExecResult struct {
	exitCode   int
	stdout     string
	spawnError bool
}

func runGit(cwd string, args ...string) gitExecResult {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err := cmd.Run()
	if err == nil {
		return gitExecResult{exitCode: 0, stdout: stdout.String()}
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return gitExecResult{exitCode: exitErr.ExitCode(), stdout: stdout.String()}
	}
	return gitExecResult{exitCode: -1, stdout: stdout.String(), spawnError: true}
}

func resolveGitInfoExcludeFS(workspaceRoot string) string {
	dir, err := filepath.Abs(workspaceRoot)
	if err != nil {
		dir = workspaceRoot
	}
	for {
		dotGit := filepath.Join(dir, ".git")
		if st, err := os.Stat(dotGit); err == nil {
			if st.IsDir() {
				return filepath.Join(dotGit, "info", "exclude")
			}
			if st.Mode().IsRegular() {
				if b, err := os.ReadFile(dotGit); err == nil {
					if m := gitdirLineRe.FindSubmatch(b); len(m) == 2 {
						target := strings.TrimSpace(string(m[1]))
						if target != "" {
							gitDir := target
							if !filepath.IsAbs(gitDir) {
								gitDir = filepath.Join(dir, gitDir)
							}
							commonDir := gitDir
							if cb, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
								if cr := strings.TrimSpace(string(cb)); cr != "" {
									if filepath.IsAbs(cr) {
										commonDir = cr
									} else {
										commonDir = filepath.Join(gitDir, cr)
									}
								}
							}
							return filepath.Join(commonDir, "info", "exclude")
						}
					}
				}
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func resolveGitExcludePath(workspaceRoot string) (isRepo bool, excludePath string, gitAvailable bool) {
	res := runGit(workspaceRoot, "rev-parse", "--is-inside-work-tree", "--git-path", "info/exclude")
	if !res.spawnError {
		if res.exitCode != 0 {
			return false, "", true
		}
		var lines []string
		for _, l := range strings.Split(strings.ReplaceAll(res.stdout, "\r\n", "\n"), "\n") {
			if t := strings.TrimSpace(l); t != "" {
				lines = append(lines, t)
			}
		}
		if len(lines) < 2 || lines[0] != "true" {
			return false, "", true
		}
		p := lines[1]
		if !filepath.IsAbs(p) {
			p = filepath.Join(workspaceRoot, p)
		}
		return true, p, true
	}
	fallback := resolveGitInfoExcludeFS(workspaceRoot)
	return fallback != "", fallback, false
}

func (s *Service) ensureGitignore() {
	const entry = ".alma-snapshots"

	mode := readIgnoreMode()
	if mode == IgnoreModeOff {
		return
	}

	isRepo, excludePath, gitAvailable := resolveGitExcludePath(s.root)
	if !isRepo {
		return
	}

	if gitAvailable {
		check := runGit(s.root, "check-ignore", "--", entry, entry+"/__alma_ignore_probe__")
		if !check.spawnError && check.exitCode == 0 {
			return
		}
	} else {
		for _, candidate := range []string{filepath.Join(s.root, ".gitignore"), excludePath} {
			if candidate == "" {
				continue
			}
			if b, err := os.ReadFile(candidate); err == nil && HasSnapshotIgnoreEntry(jsonx.DecodeUTF8(b)) {
				return
			}
		}
	}

	targetPath := excludePath
	if mode == IgnoreModeGitignore {
		targetPath = filepath.Join(s.root, ".gitignore")
	}
	if targetPath == "" {
		return
	}

	content := ""
	if b, err := os.ReadFile(targetPath); err == nil {
		content = jsonx.DecodeUTF8(b)
	}
	if HasSnapshotIgnoreEntry(content) {
		return
	}

	if mode == IgnoreModeExclude {
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			log.Printf("Failed to update git ignore: %v", err)
			return
		}
	}

	var next string
	switch {
	case content == "":
		next = entry + "\n"
	case strings.HasSuffix(content, "\n"):
		next = content + entry + "\n"
	default:
		next = content + "\n" + entry + "\n"
	}
	if err := os.WriteFile(targetPath, []byte(next), 0o644); err != nil {
		log.Printf("Failed to update git ignore: %v", err)
	}
}
