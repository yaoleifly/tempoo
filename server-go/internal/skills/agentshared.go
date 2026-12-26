package skills

// ~/.agents/skills is read by more than one coding agent: pi, omp and Codex
// read it beside their own skills folder. With Alma's copy in both, pi
// warned of a name collision for each skill at every start, and Codex listed
// each one twice in its prompt (Discord: cheng). So an agent that reads
// ~/.agents/skills has no copy of its own while the skill is there.

import (
	"os"
	"path/filepath"
	"slices"
)

// IsAgentsDir: dir is ~/.agents/skills.
func IsAgentsDir(dir string) bool {
	return filepath.Base(dir) == "skills" && filepath.Base(filepath.Dir(dir)) == ".agents"
}

// readsAgentsDir: dir is the skills folder of an agent that reads
// ~/.agents/skills too: Codex, pi and omp (Claude Code does not). A Codex
// with a CODEX_HOME of another name is not told apart, and keeps its copy.
func readsAgentsDir(dir string) bool {
	if filepath.Base(dir) != "skills" {
		return false
	}
	own := filepath.Dir(dir)
	if filepath.Base(own) == ".codex" {
		return true
	}
	if filepath.Base(own) != "agent" {
		return false
	}
	base := filepath.Base(filepath.Dir(own))
	return base == ".pi" || base == ".omp"
}

// AgentsDirFirst is dirs with ~/.agents/skills first, so a skill is there
// before the copies it makes needless go.
func AgentsDirFirst(dirs []string) []string {
	i := slices.IndexFunc(dirs, IsAgentsDir)
	if i < 0 {
		return dirs
	}
	return slices.Concat(dirs[i:i+1], dirs[:i], dirs[i+1:])
}

// InAgentsDir is the SKILL.md of name in dirs' ~/.agents/skills, "" when
// none can be read there.
func InAgentsDir(name string, dirs []string) string {
	i := slices.IndexFunc(dirs, IsAgentsDir)
	if i < 0 {
		return ""
	}
	file := filepath.Join(dirs[i], name, "SKILL.md")
	if _, err := os.ReadFile(file); err != nil {
		return ""
	}
	return file
}

// HasInAgentsDir: with name in ~/.agents/skills, the agent whose skills
// folder is dir reads it there and needs no copy in dir. It says no where
// the copy in dir is that one, or one another agent reads, under another
// name (a skills folder, or the skill's, linked to the other): taking it
// away would take theirs.
func HasInAgentsDir(name, dir string, dirs []string) bool {
	if !readsAgentsDir(dir) {
		return false
	}
	here, err := os.Stat(filepath.Join(dir, name, "SKILL.md"))
	if err != nil {
		return true
	}
	for _, d := range dirs {
		if readsAgentsDir(d) {
			continue
		}
		// SameFile, not the paths: a junction on Windows resolves to itself.
		if fi, err := os.Stat(filepath.Join(d, name, "SKILL.md")); err == nil && os.SameFile(fi, here) {
			return false
		}
	}
	return true
}
