package herdr

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// pi, omp and Codex read ~/.agents/skills beside their own folder: with
// Alma's copy in both, pi warned "alma-computer-use collision" at every
// start and Codex listed each skill twice (Discord: cheng).

type sharedHome struct {
	h    string
	dirs []string
}

func noEnv(string) string { return "" }

func newSharedHome(t *testing.T, agents ...string) sharedHome {
	t.Helper()
	h := t.TempDir()
	for _, a := range agents {
		mustMkdir(t, filepath.Join(h, filepath.FromSlash(a)))
	}
	return sharedHome{h, AgentSkillDirs(h, noEnv)}
}

func (s sharedHome) file(agent, name string) string {
	return filepath.Join(s.h, filepath.FromSlash(agent), "skills", name, "SKILL.md")
}

func TestSkillGoesOnceToAgentsThatReadAgentsDir(t *testing.T) {
	cuSkill(t, true)
	s := newSharedHome(t, ".claude", ".codex", ".agents", ".pi/agent", ".omp/agent")
	names := []string{SendSkillName, LeadSkillName, LegionSkillName, ComputerUseSkillName}
	readers := []string{".codex", ".pi/agent", ".omp/agent"}
	// As every Alma before this one left it: a copy everywhere, and a skill
	// of the user's own.
	for _, r := range readers {
		for _, n := range names {
			mustWrite(t, s.file(r, n), "old\n"+Marker+"\n")
		}
		mustWrite(t, s.file(r, "mine"), "mine\n")
	}
	pending := BootSkillsPending(s.h, noEnv, nil)
	written := InstallBootSkills(s.h, noEnv, nil)
	slices.Sort(pending)
	sorted := slices.Sorted(slices.Values(written))
	if !reflect.DeepEqual(sorted, pending) {
		t.Fatalf("written %v\npending %v", sorted, pending)
	}
	for _, n := range names {
		if !exists(s.file(".claude", n)) || !exists(s.file(".agents", n)) {
			t.Fatalf("%s: Claude Code or ~/.agents/skills goes without", n)
		}
		for _, r := range readers {
			if exists(filepath.Dir(s.file(r, n))) {
				t.Fatalf("%s is in %s as well as in ~/.agents/skills", n, r)
			}
		}
	}
	// The swarm stays out of ~/.agents/skills, so each has its own.
	for _, r := range append([]string{".claude"}, readers...) {
		if !exists(s.file(r, SwarmSkillName)) {
			t.Fatalf("%s has no swarm", r)
		}
	}
	for _, r := range readers {
		if b, _ := os.ReadFile(s.file(r, "mine")); string(b) != "mine\n" {
			t.Fatalf("the user's own skill in %s changed: %q", r, b)
		}
	}
	if p := BootSkillsPending(s.h, noEnv, nil); len(p) != 0 {
		t.Fatalf("pending after install: %v", p)
	}
	if w := InstallBootSkills(s.h, noEnv, nil); len(w) != 0 {
		t.Fatalf("a second boot wrote %v", w)
	}
}

func TestSkillStaysWithoutAgentsDir(t *testing.T) {
	s := newSharedHome(t, ".codex", ".pi/agent")
	want := []string{s.file(".codex", LeadSkillName), s.file(".pi/agent", LeadSkillName)}
	if got := InstallManagedSkill(LeadSkillName, LeadSkill, s.dirs); !reflect.DeepEqual(got, want) {
		t.Fatalf("written %v, want %v", got, want)
	}
	// One that cannot take the skill counts as none.
	mustMkdir(t, s.file(".agents", LeadSkillName))
	dirs := AgentSkillDirs(s.h, noEnv)
	if got := InstallManagedSkill(LeadSkillName, LeadSkill, dirs); len(got) != 0 || !exists(want[0]) || !exists(want[1]) {
		t.Fatalf("written %v; the agents' copies went with nothing in ~/.agents/skills", got)
	}
}

func TestUsersOwnCopiesStayBesideAgentsDir(t *testing.T) {
	s := newSharedHome(t, ".agents", ".codex", ".pi/agent")
	mustWrite(t, s.file(".pi/agent", LeadSkillName), "my lead\n")
	InstallManagedSkill(LeadSkillName, LeadSkill, s.dirs)
	if b, _ := os.ReadFile(s.file(".pi/agent", LeadSkillName)); string(b) != "my lead\n" {
		t.Fatalf("pi's own copy: %q", b)
	}
	// The user's own in ~/.agents/skills is the one these agents get.
	mustWrite(t, s.file(".agents", LegionSkillName), "my legion\n")
	mustWrite(t, s.file(".codex", LegionSkillName), LegionSkill)
	if got := InstallManagedSkill(LegionSkillName, LegionSkill, s.dirs); len(got) != 0 {
		t.Fatalf("written %v", got)
	}
	if b, _ := os.ReadFile(s.file(".agents", LegionSkillName)); string(b) != "my legion\n" {
		t.Fatalf("the user's own copy in ~/.agents/skills: %q", b)
	}
	if exists(s.file(".codex", LegionSkillName)) {
		t.Fatal("Alma's copy stayed beside the user's own")
	}
}

// Folders linked to each other are one copy: it must not go as the double
// of itself.
func TestLinkedSkillFoldersKeepTheirCopy(t *testing.T) {
	for _, tc := range []struct{ name, target, link string }{
		{"pi's folder links to ~/.agents/skills", ".agents/skills", ".pi/agent/skills"},
		{"~/.agents/skills links to pi's folder", ".pi/agent/skills", ".agents/skills"},
		{"pi's skill links to the one in ~/.agents/skills", ".agents/skills/alma-lead", ".pi/agent/skills/alma-lead"},
		{"the one in ~/.agents/skills links to pi's", ".pi/agent/skills/alma-lead", ".agents/skills/alma-lead"},
		{"Claude Code's folder links to pi's", ".pi/agent/skills", ".claude/skills"},
		{"Claude Code's skill links to pi's", ".pi/agent/skills/alma-lead", ".claude/skills/alma-lead"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSharedHome(t, ".claude", ".agents", ".pi/agent")
			target := filepath.Join(s.h, filepath.FromSlash(tc.target))
			link := filepath.Join(s.h, filepath.FromSlash(tc.link))
			mustMkdir(t, target)
			mustMkdir(t, filepath.Dir(link))
			mustLink(t, target, link)
			mustWrite(t, s.file(".pi/agent", LeadSkillName), "old\n"+Marker+"\n")
			for range 2 {
				InstallManagedSkill(LeadSkillName, LeadSkill, s.dirs)
				for _, a := range []string{".claude", ".agents", ".pi/agent"} {
					if a == ".pi/agent" && !exists(s.file(a, LeadSkillName)) {
						continue // it reads ~/.agents/skills
					}
					if b, _ := os.ReadFile(s.file(a, LeadSkillName)); string(b) != LeadSkill {
						t.Fatalf("%s: %q", a, b)
					}
				}
				if !isLink(link) {
					t.Fatal("the link went")
				}
			}
			if p := BootSkillsPending(s.h, noEnv, []string{SendSkillName, SwarmSkillName, LegionSkillName, ComputerUseSkillName}); len(p) != 0 {
				t.Fatalf("pending %v", p)
			}
		})
	}
}
