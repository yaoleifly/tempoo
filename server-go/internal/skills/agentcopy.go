package skills

// Settings → Skills: a built-in skill's "Coding agents" check copies its
// folder into the coding agents' skill folders (Claude Code, Codex,
// ~/.agents, pi, omp: AgentSkillDirs), its SKILL.md carrying
// AgentMarker so Alma keeps the copy current and can take it back.
// Unchecked, Alma's copies go; a folder of the same name without the
// marker is the user's own and is never touched (Discord: royce).
//
// The copies are the state: a built-in skill is on for the agents when a
// marked copy of it is in one of their folders. A rescan brings marked
// copies up to date with the built-in skill, so an Alma update reaches
// them too.

import (
	"bytes"
	"database/sql"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// agentSkip are the built-in skills Settings → General already gives the
// agents as alma-send-file, alma-lead, alma-legion and alma-computer-use
// (their agent versions), so they get no check here.
var agentSkip = map[string]bool{"send-file": true, "lead": true, "legion": true, "computer-use": true}

// AgentMarker is herdr.Marker (send-skill.ts MARKER): a copy without it is
// the user's own. herdr imports this package, so it is spelt out here;
// herdr's TestAgentCopyMirrorsHerdr keeps the two the same.
const AgentMarker = "<!-- alma-managed-skill: Alma keeps this file up to date. Edit a copy under another name to keep your changes. -->"

// AgentSkillDirs is herdr.AgentSkillDirs: the skills folders of the coding
// agents installed here (their own folder exists).
func AgentSkillDirs(home string, env func(string) string) []string {
	var dirs []string
	add := func(agentDir string, sub ...string) {
		if _, err := os.Stat(agentDir); err == nil {
			dirs = append(dirs, filepath.Join(append([]string{agentDir}, sub...)...))
		}
	}
	or := func(v, fallback string) string {
		if v != "" {
			return v
		}
		return fallback
	}
	add(or(env("CLAUDE_CONFIG_DIR"), filepath.Join(home, ".claude")), "skills")
	add(or(env("CODEX_HOME"), filepath.Join(home, ".codex")), "skills")
	add(filepath.Join(home, ".agents"), "skills")
	add(filepath.Join(home, ".pi", "agent"), "skills")
	add(filepath.Join(home, ".omp", "agent"), "skills")
	return dirs
}

// agentDirs are the agents' skill folders (only agents installed here).
var agentDirs = func(home string) []string { return AgentSkillDirs(home, os.Getenv) }

// agentCopyable: a built-in skill the Skills page offers to the agents.
func agentCopyable(sk *jsonx.Object) (dir, name string, ok bool) {
	if sk == nil || sk.Val("source") != "bundled" {
		return "", "", false
	}
	dir, _ = sk.Val("path").(string)
	name = filepath.Base(dir)
	if dir == "" || name == "." || name == string(filepath.Separator) || agentSkip[name] {
		return "", "", false
	}
	return dir, name, true
}

// markedSkillMd is the SKILL.md with AgentMarker after its frontmatter
// (at the top when it has none).
func markedSkillMd(src []byte) []byte {
	s := string(src)
	if strings.Contains(s, AgentMarker) {
		return src
	}
	if strings.HasPrefix(s, "---\n") || strings.HasPrefix(s, "---\r\n") {
		rest := s[strings.Index(s, "\n")+1:]
		for off := 0; ; {
			i := strings.Index(rest[off:], "\n")
			line := rest[off:]
			if i >= 0 {
				line = rest[off : off+i]
			}
			if strings.TrimRight(line, "\r") == "---" {
				head, nl := len(s)-len(rest)+off+len(line), ""
				if i >= 0 {
					head++
				} else {
					nl = "\n"
				}
				return []byte(s[:head] + nl + AgentMarker + "\n" + s[head:])
			}
			if i < 0 {
				break
			}
			off += i + 1
		}
	}
	return []byte(AgentMarker + "\n" + s)
}

// isMarked: the file is one Alma wrote.
func isMarked(file string) bool {
	b, err := os.ReadFile(file)
	return err == nil && bytes.Contains(b, []byte(AgentMarker))
}

// agentCopyOn: a marked copy of name is in one of dirs.
func agentCopyOn(name string, dirs []string) bool {
	for _, d := range dirs {
		if isMarked(filepath.Join(d, name, "SKILL.md")) {
			return true
		}
	}
	return false
}

// skipAgentFile: what a built-in skill's folder holds for Alma's own
// tests, not for an agent.
func skipAgentFile(rel string) bool {
	b := filepath.Base(rel)
	return strings.HasPrefix(b, ".") || strings.Contains(b, ".test.") || b == "node_modules"
}

// agentCopyFiles is the built-in skill's files, by path under its folder,
// SKILL.md marked.
func agentCopyFiles(src string) (map[string][]byte, bool) {
	files := map[string][]byte{}
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if rel == "." {
			return nil
		}
		if skipAgentFile(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if rel == "SKILL.md" {
			b = markedSkillMd(b)
		}
		files[rel] = b
		return nil
	})
	if err != nil || files["SKILL.md"] == nil {
		return nil, false
	}
	return files, true
}

// agentCopyCurrent: the copy at dst holds exactly files.
func agentCopyCurrent(dst string, files map[string][]byte) bool {
	n := 0
	err := filepath.WalkDir(dst, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dst, p)
		want, ok := files[rel]
		if !ok {
			return fs.ErrExist
		}
		got, err := os.ReadFile(p)
		if err != nil || !bytes.Equal(got, want) {
			return fs.ErrExist
		}
		n++
		return nil
	})
	return err == nil && n == len(files)
}

// writeAgentCopy puts files at dst, in place of Alma's earlier copy.
func writeAgentCopy(dst string, files map[string][]byte) bool {
	if _, err := os.Stat(dst); err == nil {
		if os.RemoveAll(dst) != nil {
			return false
		}
	}
	for rel, b := range files {
		f := filepath.Join(dst, rel)
		if os.MkdirAll(filepath.Dir(f), 0o777) != nil || os.WriteFile(f, b, 0o666) != nil {
			return false
		}
	}
	return true
}

// setAgentCopy installs (on) or takes back Alma's copies of the built-in
// skill in src as name in dirs. A folder there that is not Alma's (no
// marked SKILL.md) is the user's: left as it is. ok is false when nothing
// could be written while on.
func setAgentCopy(src, name string, on bool, dirs []string) (ok bool) {
	var files map[string][]byte
	if on {
		if files, ok = agentCopyFiles(src); !ok {
			return false
		}
		ok = false
	}
	for _, d := range AgentsDirFirst(dirs) {
		dst := filepath.Join(d, name)
		_, err := os.Stat(dst)
		mine := err == nil && isMarked(filepath.Join(dst, "SKILL.md"))
		if err == nil && !mine {
			continue // the user's own
		}
		if !on {
			if mine {
				os.RemoveAll(dst)
			}
			continue
		}
		if InAgentsDir(name, dirs) != "" && HasInAgentsDir(name, d, dirs) {
			if mine {
				os.RemoveAll(dst) // its agent reads the one in ~/.agents/skills
			}
			continue
		}
		if (mine && agentCopyCurrent(dst, files)) || writeAgentCopy(dst, files) {
			ok = true
		}
	}
	return ok || !on
}

// refreshAgentCopies brings Alma's copies of the built-in skills in
// bundled up to date and marks each skill "agents" when a copy is there.
func refreshAgentCopies(bundled []*jsonx.Object, dirs []string) {
	for _, sk := range bundled {
		src, name, ok := agentCopyable(sk)
		if !ok {
			continue
		}
		var files map[string][]byte
		on := false
		for _, d := range AgentsDirFirst(dirs) {
			dst := filepath.Join(d, name)
			if !isMarked(filepath.Join(dst, "SKILL.md")) {
				continue
			}
			if InAgentsDir(name, dirs) != "" && HasInAgentsDir(name, d, dirs) {
				os.RemoveAll(dst) // its agent reads the one in ~/.agents/skills
				continue
			}
			on = true
			if files == nil {
				if files, ok = agentCopyFiles(src); !ok {
					break
				}
			}
			if !agentCopyCurrent(dst, files) {
				writeAgentCopy(dst, files)
			}
		}
		setAgentsFlag(sk, on)
	}
}

// setAgentsFlag: "agents" is there only when on, so the list reads as
// Node's for everyone who never checks one.
func setAgentsFlag(sk *jsonx.Object, on bool) {
	if on {
		sk.Set("agents", true)
	} else {
		sk.Delete("agents")
	}
}

// dropAlmaCopies is l without the skills whose SKILL.md Alma wrote.
func dropAlmaCopies(l []*jsonx.Object) []*jsonx.Object {
	out := l[:0:0]
	for _, sk := range l {
		if full, _ := sk.Val("fullContent").(string); strings.Contains(full, AgentMarker) {
			continue
		}
		out = append(out, sk)
	}
	return out
}

// updateAgents is PUT /api/skills/:id {agents}: the built-in skill copied
// into the coding agents' skill folders, or Alma's copies taken back.
func (s *Service) updateAgents(w http.ResponseWriter, r *http.Request, db *sql.DB, v any) error {
	on, ok := v.(bool)
	if !ok {
		httpx.Error(w, r, 400, "agents must be a boolean")
		return nil
	}
	home, err := s.home()
	if err != nil || home == "" {
		return errDefer
	}
	id := router.Param(r, "id")
	s.mu.Lock()
	if err := s.ensureLoaded(r.Context(), db); err != nil {
		s.mu.Unlock()
		return errDefer
	}
	sk := s.byID[id]
	if sk == nil {
		s.mu.Unlock()
		httpx.Error(w, r, 404, "Skill not found")
		return nil
	}
	src, name, ok := agentCopyable(sk)
	if !ok {
		s.mu.Unlock()
		httpx.Error(w, r, 400, "Only built-in skills can be given to coding agents")
		return nil
	}
	dirs := agentDirs(home)
	if !setAgentCopy(src, name, on, dirs) {
		s.mu.Unlock()
		httpx.Error(w, r, 409, "No coding agent's skills folder could take it")
		return nil
	}
	setAgentsFlag(sk, agentCopyOn(name, dirs))
	snap := sk.Clone()
	s.mu.Unlock()
	if s.Broadcast != nil {
		s.Broadcast("skill_updated", snap)
	}
	httpx.JSON(w, r, 200, snap)
	return nil
}
