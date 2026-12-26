package skills

// G7 part 6c(b) group 2: skillsManager.goSkillsEnv in Go —
// resolveBundledSkillsDir over the Node child's path facts, then the
// one-time cleanupLegacyBundledSkills.

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// NodePaths are the Node process's facts the bundled dir candidates read.
type NodePaths struct {
	// ResourcesPath is process.resourcesPath ("" when unset).
	ResourcesPath string
	// Dirname is the bundle's __dirname; AppPath app.getAppPath().
	Dirname, AppPath string
}

// BundledCandidates is resolveBundledSkillsDir's list, in order.
func BundledCandidates(p NodePaths) []string {
	return []string{
		filepath.Join(p.ResourcesPath, "bundled-skills"),
		filepath.Join(p.Dirname, "bundled"),
		filepath.Join(p.Dirname, "..", "skills", "bundled"),
		filepath.Join(p.Dirname, "..", "..", "electron", "skills", "bundled"),
		filepath.Join(p.AppPath, "electron", "skills", "bundled"),
		filepath.Join(p.AppPath, "..", "electron", "skills", "bundled"),
	}
}

// ResolveBundledDir is resolveBundledSkillsDir: the first candidate that
// exists ("" for none). A relative candidate is Node's cwd's, which is ours.
func ResolveBundledDir(p NodePaths) string {
	for _, c := range BundledCandidates(p) {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

// migrationMarker is bundledMigrationMarkerPath's name.
const migrationMarker = ".bundled-skills-migrated"

var alwaysInjectLine = lazyre.New(`(?m)^always-inject:[^\n\r\x{2028}\x{2029}]*\n?`)

// stripFirst is String#replace with a non-global regex.
func stripFirst(re *lazyre.Regexp, s string) string {
	loc := re.FindStringIndex(s)
	if loc == nil {
		return s
	}
	return s[:loc[0]] + s[loc[1]:]
}

// CleanupLegacyBundled is cleanupLegacyBundledSkills(scan(bundledDir)):
// once (a marker in the personal dir), it removes the personal copies of
// bundled skills that are the bundled SKILL.md unchanged.
func (s *Service) CleanupLegacyBundled(bundledDir string) {
	home, err := s.home()
	if err != nil || home == "" {
		return
	}
	personal := filepath.Join(home, ".config", "alma", "skills")
	marker := filepath.Join(personal, migrationMarker)
	if _, err := os.Stat(marker); err == nil {
		return
	}
	var bundled []*jsonx.Object
	if bundledDir != "" {
		bundled = scanDir(bundledDir, "bundled")
	}
	byDir := map[string]string{}
	for _, sk := range bundled {
		p, _ := sk.Val("path").(string)
		byDir[strings.ToLower(filepath.Base(p))] = filepath.Join(p, "SKILL.md")
	}
	if len(byDir) == 0 {
		return // no marker: retried when the bundled dir is found
	}
	removed := 0
	if entries, err := os.ReadDir(personal); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			bmd, ok := byDir[strings.ToLower(e.Name())]
			if !ok {
				continue
			}
			pRaw, err1 := os.ReadFile(filepath.Join(personal, e.Name(), "SKILL.md"))
			bRaw, err2 := os.ReadFile(bmd)
			if err1 != nil || err2 != nil || !utf8.Valid(pRaw) || !utf8.Valid(bRaw) {
				continue // an unreadable (or undecodable) one is left alone
			}
			pt, bt := jsonx.TrimJS(string(pRaw)), jsonx.TrimJS(string(bRaw))
			legacy := pt == bt
			if !legacy {
				legacy = jsonx.TrimJS(stripFirst(alwaysInjectLine, pt)) == jsonx.TrimJS(stripFirst(alwaysInjectLine, bt))
			}
			if legacy {
				_ = os.RemoveAll(filepath.Join(personal, e.Name()))
				removed++
				log.Printf("[Skills] Removed legacy bundled skill copy: %s", e.Name())
			}
		}
	}
	if err := os.MkdirAll(personal, 0o755); err == nil {
		at := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
		if err := os.WriteFile(marker, []byte(fmt.Sprintf("Migration completed at %s\nRemoved %d legacy copies.\n", at, removed)), 0o644); err != nil {
			log.Printf("[Skills] Failed to write migration marker: %v", err)
		}
	}
}
