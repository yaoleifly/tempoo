package herdrtranscript

// The folders of the person's further logins (herdr/accounts.go: a work and
// a private Claude Code or Codex). Each keeps its own sessions, so what
// looks for a session looks there too, whether or not an agent of that
// login runs right now.

import (
	"path/filepath"
	"sync"
)

var accountDirs struct {
	mu            sync.Mutex
	gen           uint64
	claude, codex []string
	names         map[string]string
}

// SetAccountDirs names the further Claude config folders and Codex homes.
func SetAccountDirs(claude, codex []string) {
	accountDirs.mu.Lock()
	defer accountDirs.mu.Unlock()
	accountDirs.gen++
	accountDirs.claude = append([]string(nil), claude...)
	accountDirs.codex = append([]string(nil), codex...)
}

// SetAccountNames tells what the person calls those logins, by folder.
func SetAccountNames(names map[string]string) {
	accountDirs.mu.Lock()
	defer accountDirs.mu.Unlock()
	accountDirs.names = names
}

// AccountName is what the person calls the login in dir, "" for one that is
// none of the further logins.
func AccountName(dir string) string {
	accountDirs.mu.Lock()
	defer accountDirs.mu.Unlock()
	return accountDirs.names[filepath.Clean(dir)]
}

// AccountDirsGen changes whenever SetAccountDirs was called, for those who
// keep a list with the folders in it.
func AccountDirsGen() uint64 {
	accountDirs.mu.Lock()
	defer accountDirs.mu.Unlock()
	return accountDirs.gen
}

// AccountClaudeDirs is a copy of the registered further Claude config folders.
func AccountClaudeDirs() []string {
	accountDirs.mu.Lock()
	defer accountDirs.mu.Unlock()
	return append([]string(nil), accountDirs.claude...)
}

func accountClaudeDirs() []string {
	accountDirs.mu.Lock()
	defer accountDirs.mu.Unlock()
	return accountDirs.claude
}

func accountCodexHomes() []string {
	accountDirs.mu.Lock()
	defer accountDirs.mu.Unlock()
	return accountDirs.codex
}
