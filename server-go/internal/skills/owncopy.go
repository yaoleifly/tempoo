package skills

// The user's own version of a built-in skill. What a chat taught a built-in
// skill was written into Alma's own folder, inside the app: the next update of
// Alma took it away, and where the app can't be written to it failed (Discord:
// jujuxia). Now the skill's folder is copied to the personal skills first, and
// the copy, marked with ownCopyFile, stands in for the built-in one. A personal
// skill without the mark still doesn't: copies of built-in skills that early
// versions of Alma left there would come back in place of today's.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// ownCopyFile, in a personal skill's folder, says it stands in for the built-in
// skill of the same name (skillsManager.ts reads and writes it too).
const ownCopyFile = ".replaces-built-in"

// errPinned: the built-in skill has no user's version (pinned).
var errPinned = errors.New("skills: this built-in skill can't be changed")

// Pinned: name is a built-in skill nothing may stand in for.
func Pinned(name string) bool { return pinned[strings.ToLower(name)] }

// replacesBuiltIn: sk, a personal skill, stands in for a built-in one.
func replacesBuiltIn(sk *jsonx.Object) bool {
	dir, _ := sk.Val("path").(string)
	if dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, ownCopyFile))
	return err == nil
}

// Writable is the folder an update of the skill in dir is written to: dir, or
// for a built-in skill the user's copy of it, made now (made) when there is none.
func (s *Service) Writable(ctx context.Context, dir string) (own string, made bool, err error) {
	db := s.db()
	if db == nil {
		return "", false, errNoDB
	}
	s.mu.Lock()
	err = s.ensureLoaded(ctx, db)
	bundled := s.bundledDir
	s.mu.Unlock()
	if err != nil {
		return "", false, err
	}
	if bundled == "" {
		return dir, false, nil
	}
	name, err := filepath.Rel(bundled, dir)
	if err != nil || name == "." || strings.HasPrefix(name, "..") || filepath.IsAbs(name) {
		return dir, false, nil
	}
	if Pinned(name) {
		return "", false, errPinned
	}
	personal, err := s.PersonalDir()
	if err != nil {
		return "", false, err
	}
	// A folder of that name without the mark is a skill of the user's own.
	for i := 1; i < 100; i++ {
		own = filepath.Join(personal, name)
		if i > 1 {
			own += fmt.Sprintf("-%d", i)
		}
		if _, err := os.Stat(filepath.Join(own, ownCopyFile)); err == nil {
			return own, false, nil
		}
		if _, err := os.Lstat(own); err == nil {
			continue
		}
		err := os.CopyFS(own, os.DirFS(dir))
		if err == nil {
			err = os.WriteFile(filepath.Join(own, ownCopyFile), []byte(name+"\n"), 0o666)
		}
		if err != nil {
			_ = os.RemoveAll(own)
			return "", false, err
		}
		return own, true, nil
	}
	return "", false, fmt.Errorf("skills: no folder for a copy of %s", name)
}
