package herdr

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// An agy pane lists Antigravity's skills and workflows: the project's
// customization folders up to the repository's top, ~/.gemini/config and
// ~/.agents/skills; the project's wins a name (yetone/alma-releases#956).
func TestAgyListsSkills(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	repo := filepath.Join(base, "outside", "repo")
	write := func(f, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/main\n")
	write(filepath.Join(repo, ".agents", "skills", "deploy", "SKILL.md"), "---\nname: deploy\ndescription: The project's deploy\n---\n")
	write(filepath.Join(repo, "pkg", "_agents", "skills", "nested", "SKILL.md"), "---\ndescription: Nested\n---\n")
	write(filepath.Join(repo, ".agent", "workflows", "release.md"), "---\ndescription: Release steps\n---\n")
	write(filepath.Join(home, ".gemini", "config", "skills", "deploy", "SKILL.md"), "---\nname: deploy\ndescription: Global deploy\n---\n")
	write(filepath.Join(home, ".gemini", "config", "skills", "triage", "SKILL.md"), "---\ndescription: Triage\n---\n")
	write(filepath.Join(home, ".gemini", "config", "global_workflows", "standup.md"), "---\ndescription: Standup\n---\n")
	write(filepath.Join(home, ".agents", "skills", "shared", "SKILL.md"), "---\ndescription: Shared\n---\n")
	write(filepath.Join(base, "outside", ".agents", "skills", "beyond", "SKILL.md"), "---\ndescription: Beyond the repo\n---\n")

	list, ok := listAgentCommands("agy", commandRoots{home: home, cwd: filepath.Join(repo, "pkg")})
	if !ok {
		t.Fatal("not answered")
	}
	got := map[string]agentCommand{}
	for _, c := range list {
		got[c.name] = c
	}
	for n, want := range map[string]string{"deploy": "skill", "nested": "skill", "release": "command", "triage": "skill", "standup": "command", "shared": "skill"} {
		if got[n].source != want {
			t.Fatalf("%s: %+v, want source %s; all %v", n, got[n], want, got)
		}
	}
	if d := got["deploy"].description; d != "The project's deploy" {
		t.Fatalf("deploy from the global folder won over the project's: %q", d)
	}
	if _, ok := got["beyond"]; ok {
		t.Fatalf("a skill above the repository's top listed: %v", got)
	}
}

func TestAgyPluginSkills(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	config := filepath.Join(home, ".gemini", "config")
	plugins := filepath.Join(config, "plugins")
	outside := filepath.Join(base, "outside-skill")
	write := func(f, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Flat default layout with plugin.json (no skills field), manifest name overriding dir name.
	write(filepath.Join(plugins, "flat-dir", "plugin.json"), `{"name":"pstack"}`)
	write(filepath.Join(plugins, "flat-dir", "skills", "poteto-mode", "SKILL.md"), "---\nname: poteto-mode\ndescription: Poteto workflow\n---\n")
	write(filepath.Join(plugins, "flat-dir", "skills", "fallback-dir", "SKILL.md"), "Fallback body\n")

	// Manifest-declared nested layout: direct skill dir + parent dir + duplicate + unlisted sibling.
	write(filepath.Join(plugins, "nested-pack", "plugin.json"), `{
		"name": "nested-pack",
		"skills": [
			"./skills/engineering/tdd",
			"./skills/engineering",
			"./skills/productivity",
			"./skills/missing"
		]
	}`)
	write(filepath.Join(plugins, "nested-pack", "skills", "engineering", "tdd", "SKILL.md"), "---\nname: tdd\ndescription: Direct TDD\n---\n")
	write(filepath.Join(plugins, "nested-pack", "skills", "engineering", "review", "SKILL.md"), "---\ndescription: Code review\n---\n")
	write(filepath.Join(plugins, "nested-pack", "skills", "productivity", "grill", "SKILL.md"), "---\ndescription: Grill\n---\n")
	write(filepath.Join(plugins, "nested-pack", "skills", "in-progress", "wip", "SKILL.md"), "---\ndescription: Should not be listed\n---\n")

	// .claude-plugin/plugin.json fallback with string-form skills field.
	write(filepath.Join(plugins, "claude-compat", ".claude-plugin", "plugin.json"), `{"name":"compat","skills":"./custom-skills"}`)
	write(filepath.Join(plugins, "claude-compat", "custom-skills", "hello", "SKILL.md"), "---\ndescription: Hello\n---\n")

	// Explicit empty skills array does not fall back to default skills/.
	write(filepath.Join(plugins, "empty-declared", "plugin.json"), `{"name":"empty-declared","skills":[]}`)
	write(filepath.Join(plugins, "empty-declared", "skills", "ignored", "SKILL.md"), "---\ndescription: Ignored\n---\n")

	// Disabled plugins and config.json precedence.
	write(filepath.Join(plugins, "off-in-config", "plugin.json"), `{"name":"off-in-config"}`)
	write(filepath.Join(plugins, "off-in-config", "skills", "nope", "SKILL.md"), "---\ndescription: Disabled in config\n---\n")
	write(filepath.Join(plugins, "off-in-manifest", "plugin.json"), `{"name":"off-in-manifest","disabled":true}`)
	write(filepath.Join(plugins, "off-in-manifest", "skills", "nope", "SKILL.md"), "---\ndescription: Disabled in manifest\n---\n")
	write(filepath.Join(plugins, "re-enabled", "plugin.json"), `{"name":"re-enabled","disabled":true}`)
	write(filepath.Join(plugins, "re-enabled", "skills", "alive", "SKILL.md"), "---\ndescription: Re-enabled by config\n---\n")
	write(filepath.Join(config, "config.json"), `{
		"plugins": {
			"off-in-config": {"enabled": false},
			"re-enabled": {"enabled": true}
		}
	}`)

	// Non-directory entries and hidden folders are skipped.
	write(filepath.Join(plugins, "README.md"), "not a plugin dir")
	write(filepath.Join(plugins, ".hidden", "skills", "secret", "SKILL.md"), "---\ndescription: Hidden\n---\n")

	// Malformed manifest falls back safely to dir name and default skills/.
	write(filepath.Join(plugins, "broken-json", "plugin.json"), `{not valid json`)
	write(filepath.Join(plugins, "broken-json", "skills", "rescued", "SKILL.md"), "---\ndescription: Rescued\n---\n")

	// Path-traversal and symlink escape guards.
	write(filepath.Join(outside, "SKILL.md"), "---\ndescription: Outside\n---\n")
	write(filepath.Join(plugins, "escape-test", "plugin.json"), `{
		"name": "escape-test",
		"skills": [
			"../outside-skill",
			"../../../../outside-skill",
			"`+strings.ReplaceAll(outside, `\`, `\\`)+`",
			"./skills/../../outside-skill",
			"./link-escape",
			"./skills/safe"
		]
	}`)
	write(filepath.Join(plugins, "escape-test", "skills", "safe", "SKILL.md"), "---\ndescription: Safe\n---\n")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outside, filepath.Join(plugins, "escape-test", "link-escape")); err != nil {
			t.Fatal(err)
		}
	}

	// Global skill with the same name wins over a plugin skill.
	write(filepath.Join(config, "skills", "override", "SKILL.md"), "---\nname: pstack:poteto-mode\ndescription: Global override\n---\n")

	list, ok := listAgentCommands("agy", commandRoots{home: home})
	if !ok {
		t.Fatal("not answered")
	}
	got := map[string]agentCommand{}
	counts := map[string]int{}
	for _, c := range list {
		counts[c.name]++
		got[c.name] = c
	}

	for _, wantName := range []string{
		"pstack:poteto-mode",
		"pstack:fallback-dir",
		"nested-pack:tdd",
		"nested-pack:review",
		"nested-pack:grill",
		"compat:hello",
		"re-enabled:alive",
		"broken-json:rescued",
		"escape-test:safe",
	} {
		c, exists := got[wantName]
		if !exists {
			t.Fatalf("missing expected plugin skill %q; got %v", wantName, got)
		}
		if c.source != "skill" {
			t.Fatalf("%q: source = %q, want skill", wantName, c.source)
		}
		if counts[wantName] != 1 {
			t.Fatalf("%q: appeared %d times, want 1", wantName, counts[wantName])
		}
	}
	if d := got["pstack:poteto-mode"].description; d != "Global override" {
		t.Fatalf("global skill did not win over plugin skill: %q", d)
	}

	for _, forbidden := range []string{
		"nested-pack:wip",
		"empty-declared:ignored",
		"off-in-config:nope",
		"off-in-manifest:nope",
		".hidden:secret",
		"escape-test:outside-skill",
		"escape-test:link-escape",
	} {
		if _, exists := got[forbidden]; exists {
			t.Fatalf("unexpected plugin skill %q listed; got %v", forbidden, got)
		}
	}
}
