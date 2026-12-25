package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func agentEnv(t *testing.T) *env {
	t.Helper()
	e := setup(t)
	old := agentDirs
	agentDirs = func(home string) []string { return AgentSkillDirs(home, func(string) string { return "" }) }
	t.Cleanup(func() { agentDirs = old })
	return e
}

func bundledID(t *testing.T, e *env, name string) string {
	t.Helper()
	for _, x := range list(t, e, "/api/skills") {
		o := x.(*jsonx.Object)
		if o.Val("name") == name && o.Val("source") == "bundled" {
			return o.Val("id").(string)
		}
	}
	t.Fatalf("no bundled %s", name)
	return ""
}

// A built-in skill's "Coding agents" check copies its folder, SKILL.md
// marked, into each agent's skills folder; the copy is no skill of its own
// in Alma's list, keeps up with the built-in one, and goes when unchecked.
// The user's own folder of that name is never touched (Discord: royce).
func TestBuiltInSkillForCodingAgents(t *testing.T) {
	e := agentEnv(t)
	src := write(t, e.bundled, "weather", md("weather", "the weather", "", "# Weather\nv1\n"))
	os.MkdirAll(filepath.Join(src, "scripts"), 0o755)
	os.WriteFile(filepath.Join(src, "scripts", "w.sh"), []byte("echo sun\n"), 0o755)
	os.WriteFile(filepath.Join(src, "weather.test.ts"), []byte("test"), 0o644)
	write(t, e.bundled, "lead", md("lead", "lead", "", "x"))
	for _, a := range []string{".claude", ".codex"} {
		os.MkdirAll(filepath.Join(e.home, a), 0o755)
	}
	claude := filepath.Join(e.home, ".claude", "skills", "weather")
	codex := filepath.Join(e.home, ".codex", "skills", "weather")
	// The user's own folder by that name (a skill named otherwise: one named
	// weather would stand in for the built-in one, as Codex's skills do).
	write(t, filepath.Join(e.home, ".codex", "skills"), "weather", md("my-weather", "mine", "", "my own\n"))

	id := bundledID(t, e, "weather")
	got := routetest.Obj(t, e.reg, "PUT", "/api/skills/"+id, `{"agents":true}`, 200)
	if got.Val("agents") != true {
		t.Fatalf("agents: %v", got.Val("agents"))
	}
	b, _ := os.ReadFile(filepath.Join(claude, "SKILL.md"))
	if !strings.HasPrefix(string(b), "---\nname: weather\ndescription: the weather\n---\n"+AgentMarker+"\n# Weather\nv1\n") {
		t.Fatalf("claude copy:\n%s", b)
	}
	if s, _ := os.ReadFile(filepath.Join(claude, "scripts", "w.sh")); string(s) != "echo sun\n" {
		t.Fatal("scripts not copied")
	}
	if _, err := os.Stat(filepath.Join(claude, "weather.test.ts")); err == nil {
		t.Fatal("a test file was copied")
	}
	if b, _ := os.ReadFile(filepath.Join(codex, "SKILL.md")); !strings.Contains(string(b), "my own") {
		t.Fatal("the user's own codex skill was replaced")
	}

	// The copy is not listed on its own; the built-in one shows it is on.
	n := 0
	for _, x := range refresh(t, e, `{}`) {
		o := x.(*jsonx.Object)
		if o.Val("name") != "weather" {
			continue
		}
		n++
		if o.Val("source") == "bundled" && o.Val("agents") != true {
			t.Fatal("the built-in skill does not show it is on")
		}
	}
	if n != 1 {
		t.Fatalf("weather listed %d times", n)
	}

	// An Alma update reaches the copy at the next scan.
	write(t, e.bundled, "weather", md("weather", "the weather", "", "# Weather\nv2\n"))
	os.Remove(filepath.Join(src, "scripts", "w.sh"))
	refresh(t, e, `{}`)
	if b, _ := os.ReadFile(filepath.Join(claude, "SKILL.md")); !strings.Contains(string(b), "v2") {
		t.Fatalf("copy not updated:\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(claude, "scripts", "w.sh")); err == nil {
		t.Fatal("a file gone from the built-in skill stayed in the copy")
	}

	// Unchecked: Alma's copy goes, the user's stays.
	got = routetest.Obj(t, e.reg, "PUT", "/api/skills/"+id, `{"agents":false}`, 200)
	if got.Val("agents") != nil {
		t.Fatalf("agents after off: %v", got.Val("agents"))
	}
	if _, err := os.Stat(claude); err == nil {
		t.Fatal("Alma's copy stayed")
	}
	if _, err := os.Stat(filepath.Join(codex, "SKILL.md")); err != nil {
		t.Fatal("the user's own went")
	}

	// lead has its agent version in Settings → General: no check here.
	routetest.Obj(t, e.reg, "PUT", "/api/skills/"+bundledID(t, e, "lead"), `{"agents":true}`, 400)
	routetest.Obj(t, e.reg, "PUT", "/api/skills/"+id, `{"agents":"yes"}`, 400)
}

// With no coding agent installed there is nowhere to put it: 409.
func TestBuiltInSkillNoAgents(t *testing.T) {
	e := agentEnv(t)
	write(t, e.bundled, "weather", md("weather", "w", "", "x"))
	routetest.Obj(t, e.reg, "PUT", "/api/skills/"+bundledID(t, e, "weather"), `{"agents":true}`, 409)
}

func TestMarkedSkillMd(t *testing.T) {
	for in, want := range map[string]string{
		"---\nname: a\n---\nbody":    "---\nname: a\n---\n" + AgentMarker + "\nbody",
		"---\r\nname: a\r\n---\r\nb": "---\r\nname: a\r\n---\r\n" + AgentMarker + "\nb",
		"---\nname: a\n---":          "---\nname: a\n---\n" + AgentMarker + "\n",
		"plain":                      AgentMarker + "\nplain",
	} {
		if got := string(markedSkillMd([]byte(in))); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

// An agent that reads ~/.agents/skills beside its own folder has no copy of
// its own there: pi warned of a name collision for each (Discord: cheng).
func TestBuiltInSkillOnceForAgentsDirReaders(t *testing.T) {
	e := agentEnv(t)
	write(t, e.bundled, "weather", md("weather", "the weather", "", "# Weather\nv1\n"))
	at := func(agent string) string {
		return filepath.Join(e.home, filepath.FromSlash(agent), "skills", "weather", "SKILL.md")
	}
	there := func(agent string) bool { _, err := os.Stat(at(agent)); return err == nil }
	for _, a := range []string{".claude", ".codex", ".pi/agent"} {
		os.MkdirAll(filepath.Join(e.home, filepath.FromSlash(a)), 0o755)
	}
	id := bundledID(t, e, "weather")
	routetest.Obj(t, e.reg, "PUT", "/api/skills/"+id, `{"agents":true}`, 200)
	if !there(".claude") || !there(".codex") || !there(".pi/agent") {
		t.Fatal("without ~/.agents each agent has its own copy")
	}
	// ~/.agents comes later: nothing goes until the skill is there.
	os.MkdirAll(filepath.Join(e.home, ".agents"), 0o755)
	refresh(t, e, `{}`)
	if !there(".codex") || !there(".pi/agent") {
		t.Fatal("a copy went with nothing in ~/.agents/skills")
	}
	routetest.Obj(t, e.reg, "PUT", "/api/skills/"+id, `{"agents":true}`, 200)
	if !there(".claude") || !there(".agents") || there(".codex") || there(".pi/agent") {
		t.Fatalf("claude %v agents %v codex %v pi %v", there(".claude"), there(".agents"), there(".codex"), there(".pi/agent"))
	}
	// What an earlier Alma left goes at the next look; the user's own stays.
	b, _ := os.ReadFile(at(".agents"))
	os.MkdirAll(filepath.Dir(at(".pi/agent")), 0o755)
	os.WriteFile(at(".pi/agent"), b, 0o644)
	os.MkdirAll(filepath.Dir(at(".codex")), 0o755)
	os.WriteFile(at(".codex"), []byte(md("my-weather", "mine", "", "my own\n")), 0o644)
	refresh(t, e, `{}`)
	if there(".pi/agent") || !there(".codex") || !there(".agents") {
		t.Fatalf("agents %v codex %v pi %v", there(".agents"), there(".codex"), there(".pi/agent"))
	}
	routetest.Obj(t, e.reg, "PUT", "/api/skills/"+id, `{"agents":false}`, 200)
	if there(".claude") || there(".agents") || !there(".codex") {
		t.Fatal("turned off: Alma's copies go, the user's own stays")
	}
}
