package herdr

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/skills"
)

// tsTemplate evaluates `export const name = `…`;` in a TypeScript file:
// the escapes the skill texts use and ${NAME} from subs.
func tsTemplate(t *testing.T, path, name string, subs map[string]string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	head := "export const " + name + " = `"
	i := strings.Index(s, head)
	if i < 0 {
		t.Fatalf("%s: no %s", path, name)
	}
	var out strings.Builder
	for j := i + len(head); ; {
		if j >= len(s) {
			t.Fatalf("%s: %s not closed", path, name)
		}
		switch c := s[j]; {
		case c == '\\':
			n := s[j+1]
			if !strings.ContainsRune("`$\\", rune(n)) {
				t.Fatalf("%s: escape \\%c not handled here", path, n)
			}
			out.WriteByte(n)
			j += 2
		case c == '`':
			return out.String()
		case c == '$' && s[j+1] == '{':
			k := strings.IndexByte(s[j:], '}')
			v, ok := subs[s[j+2:j+k]]
			if !ok {
				t.Fatalf("%s: ${%s} not handled here", path, s[j+2:j+k])
			}
			out.WriteString(v)
			j += k + 1
		default:
			out.WriteByte(c)
			j++
		}
	}
}

// TestSkillTextsMirrorNode: the texts, names and marker are Node's.
func TestSkillTextsMirrorNode(t *testing.T) {
	root := filepath.Join("..", "..", "..", "electron")
	send, err := os.ReadFile(filepath.Join(root, "herdr", "send-skill.ts"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"export const SEND_SKILL_NAME = '" + SendSkillName + "';",
		"export const MARKER = '" + Marker + "';",
	} {
		if !strings.Contains(string(send), want) {
			t.Fatalf("send-skill.ts lost %q", want)
		}
	}
	swarm, err := os.ReadFile(filepath.Join(root, "swarm", "skill.ts"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(swarm), "export const SWARM_SKILL_NAME = '"+SwarmSkillName+"';") {
		t.Fatal("swarm/skill.ts lost SWARM_SKILL_NAME")
	}
	subs := map[string]string{"MARKER": Marker, "SEND_SKILL_NAME": SendSkillName}
	if got := tsTemplate(t, filepath.Join(root, "herdr", "send-skill.ts"), "SEND_SKILL", subs); got != SendSkill {
		t.Errorf("SendSkill differs from SEND_SKILL:\n%s", firstDiff(got, SendSkill))
	}
	if got := tsTemplate(t, filepath.Join(root, "swarm", "skill.ts"), "SWARM_SKILL", subs); got != SwarmSkill {
		t.Errorf("SwarmSkill differs from SWARM_SKILL:\n%s", firstDiff(got, SwarmSkill))
	}
	lead, err := os.ReadFile(filepath.Join(root, "lead", "skill.ts"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(lead), "export const LEAD_SKILL_NAME = '"+LeadSkillName+"';") {
		t.Fatal("lead/skill.ts lost LEAD_SKILL_NAME")
	}
	subs["LEAD_SKILL_BODY"] = tsTemplate(t, filepath.Join(root, "lead", "skill.ts"), "LEAD_SKILL_BODY", subs)
	if got := tsTemplate(t, filepath.Join(root, "lead", "skill.ts"), "LEAD_SKILL", subs); got != LeadSkill {
		t.Errorf("LeadSkill differs from LEAD_SKILL:\n%s", firstDiff(got, LeadSkill))
	}
	legion, err := os.ReadFile(filepath.Join(root, "legion", "skill.ts"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(legion), "export const LEGION_SKILL_NAME = '"+LegionSkillName+"';") {
		t.Fatal("legion/skill.ts lost LEGION_SKILL_NAME")
	}
	subs["LEGION_SKILL_BODY"] = tsTemplate(t, filepath.Join(root, "legion", "skill.ts"), "LEGION_SKILL_BODY", subs)
	if got := tsTemplate(t, filepath.Join(root, "legion", "skill.ts"), "LEGION_SKILL", subs); got != LegionSkill {
		t.Errorf("LegionSkill differs from LEGION_SKILL:\n%s", firstDiff(got, LegionSkill))
	}
	cu, err := os.ReadFile(filepath.Join(root, "herdr", "cu-skill.ts"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cu), "export const CU_SKILL_NAME = '"+ComputerUseSkillName+"';") {
		t.Fatal("cu-skill.ts lost CU_SKILL_NAME")
	}
	if got := tsTemplate(t, filepath.Join(root, "herdr", "cu-skill.ts"), "CU_SKILL", subs); got != ComputerUseSkill {
		t.Errorf("ComputerUseSkill differs from CU_SKILL:\n%s", firstDiff(got, ComputerUseSkill))
	}
	// agentSkillDirs' folders, in its order.
	for _, want := range []string{
		"add(env.CLAUDE_CONFIG_DIR || path.join(home, '.claude'), 'skills');",
		"add(env.CODEX_HOME || path.join(home, '.codex'), 'skills');",
		"add(path.join(home, '.agents'), 'skills');",
		"add(path.join(home, '.pi', 'agent'), 'skills');",
		"add(path.join(home, '.omp', 'agent'), 'skills');",
	} {
		if !strings.Contains(string(send), want) {
			t.Fatalf("agentSkillDirs changed: %q gone", want)
		}
	}
}

func firstDiff(node, goText string) string {
	n, g := strings.Split(node, "\n"), strings.Split(goText, "\n")
	for i := 0; i < len(n) || i < len(g); i++ {
		var a, b string
		if i < len(n) {
			a = n[i]
		}
		if i < len(g) {
			b = g[i]
		}
		if a != b {
			return "line " + strconv.Itoa(i+1) + ":\n node: " + a + "\n go:   " + b
		}
	}
	return "lengths differ"
}

// The cases of electron/herdr/send-skill.test.ts' installManagedSkill and
// agentSkillDirs, and what a boot writes.
func TestInstallBootSkills(t *testing.T) {
	cuSkill(t, false)
	home := t.TempDir()
	env := func(string) string { return "" }
	if d := AgentSkillDirs(home, env); len(d) != 0 {
		t.Fatalf("no agents, dirs %v", d)
	}
	for _, d := range []string{".claude", ".agents", ".pi/agent", ".omp/agent"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	codex := filepath.Join(home, "codexhome")
	if err := os.MkdirAll(codex, 0o755); err != nil {
		t.Fatal(err)
	}
	env = func(k string) string {
		if k == "CODEX_HOME" {
			return codex
		}
		return ""
	}
	wantDirs := []string{
		filepath.Join(home, ".claude", "skills"),
		filepath.Join(codex, "skills"),
		filepath.Join(home, ".agents", "skills"),
		filepath.Join(home, ".pi", "agent", "skills"),
		filepath.Join(home, ".omp", "agent", "skills"),
	}
	if d := AgentSkillDirs(home, env); !reflect.DeepEqual(d, wantDirs) {
		t.Fatalf("dirs %v, want %v", d, wantDirs)
	}
	// pi: the user's own swarm skill (no marker) stays; omp: an old managed copy goes.
	own := filepath.Join(home, ".pi", "agent", "skills", SwarmSkillName, "SKILL.md")
	old := filepath.Join(home, ".omp", "agent", "skills", SendSkillName, "SKILL.md")
	for f, text := range map[string]string{own: "my swarm\n", old: "old\n" + Marker + "\n"} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A folder where the file goes: readFileSync throws, it is skipped.
	blocked := filepath.Join(home, ".claude", "skills", LeadSkillName, "SKILL.md")
	if err := os.MkdirAll(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	// Alma's swarm stays out of ~/.agents/skills, where agy has its own
	// /swarm (X: @blankrezzz): the copy an older Alma wrote there goes.
	agy := filepath.Join(home, ".agents", "skills", SwarmSkillName, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(agy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agy, []byte("old\n"+Marker+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pending := BootSkillsPending(home, env, nil)
	written := InstallBootSkills(home, env, nil)
	// pi and omp read ~/.agents/skills: only the swarm, which stays out of
	// it, goes to their own folders (Discord: cheng).
	if len(written) != 11 || len(pending) != 11 {
		t.Fatalf("written %d %v, pending %d %v; want 11", len(written), written, len(pending), pending)
	}
	if _, err := os.Stat(filepath.Dir(agy)); err == nil {
		t.Fatal("Alma's swarm left in ~/.agents/skills")
	}
	for _, f := range written {
		if f == agy {
			t.Fatal("swarm written to ~/.agents/skills")
		}
	}
	for _, f := range written {
		b, _ := os.ReadFile(f)
		want := SendSkill
		if strings.Contains(f, SwarmSkillName) {
			want = SwarmSkill
		}
		if strings.Contains(f, LeadSkillName) {
			want = LeadSkill
		}
		if strings.Contains(f, LegionSkillName) {
			want = LegionSkill
		}
		if string(b) != want {
			t.Fatalf("%s: not the skill", f)
		}
	}
	if b, _ := os.ReadFile(own); string(b) != "my swarm\n" {
		t.Fatalf("the user's own skill changed: %q", b)
	}
	if exists(old) {
		t.Fatal("omp's old copy stayed beside the one in ~/.agents/skills")
	}
	if again := InstallBootSkills(home, env, nil); len(again) != 0 {
		t.Fatalf("a second boot wrote %v", again)
	}
	if p := BootSkillsPending(home, env, nil); len(p) != 0 {
		t.Fatalf("pending after install: %v", p)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex")); err == nil {
		t.Fatal("made ~/.codex")
	}
}

// send-skill.test.ts' agentSkillsOn cases, and the odd shapes Node's
// optional chaining reads as on.
func TestAgentSkillsOn(t *testing.T) {
	for in, want := range map[string]bool{
		`{}`:             true,
		`{"general":{}}`: true,
		`{"general":{"installAgentSkills":true}}`:    true,
		`{"general":{"installAgentSkills":false}}`:   false,
		`{"general":{"installAgentSkills":null}}`:    true,
		`{"general":{"installAgentSkills":0}}`:       true,
		`{"general":{"installAgentSkills":"false"}}`: true,
		`{"general":null}`:                           true,
		`{"general":"x"}`:                            true,
		`{"general":[false]}`:                        true,
	} {
		v, err := jsonx.Parse([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		o, _ := jsonx.AsObject(v)
		if got := AgentSkillsOn(o); got != want {
			t.Errorf("%s: %v, want %v", in, got, want)
		}
	}
	if !AgentSkillsOn(nil) {
		t.Error("nil (no row): off")
	}
}

// send-skill.test.ts "turned off, takes away the copies Alma wrote and
// leaves the user's own", and syncAgentSkills on → off → on.
func TestSyncAgentSkills(t *testing.T) {
	cuSkill(t, false)
	h := t.TempDir()
	for _, d := range []string{".claude", ".codex"} {
		if err := os.Mkdir(filepath.Join(h, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	dirs := AgentSkillDirs(h, func(string) string { return "" })
	written := InstallManagedSkill(SendSkillName, SendSkill, dirs)
	if len(written) != 2 {
		t.Fatalf("written %v", written)
	}
	claude, codex := written[0], written[1]
	mine := "---\nname: alma-send-file\n---\nmine"
	if err := os.WriteFile(codex, []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(filepath.Dir(claude), "notes.txt")
	if err := os.WriteFile(notes, []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := RemoveManagedSkill(SendSkillName, dirs); !reflect.DeepEqual(got, []string{claude}) {
		t.Fatalf("removed %v, want [%s]", got, claude)
	}
	if _, err := os.Stat(claude); err == nil {
		t.Fatal("Alma's copy stayed")
	}
	if _, err := os.Stat(notes); err != nil {
		t.Fatal("a folder with another file was removed")
	}
	if b, _ := os.ReadFile(codex); string(b) != mine {
		t.Fatalf("the user's own copy changed: %q", b)
	}
	if got := RemoveManagedSkill(SendSkillName, dirs); len(got) != 0 {
		t.Fatalf("second removal %v", got)
	}
	if err := os.Remove(notes); err != nil {
		t.Fatal(err)
	}

	// on: the skills where they are missing; the user's own stays.
	on := SyncAgentSkills(true, nil, dirs)
	wantOn := []string{
		claude,
		filepath.Join(dirs[0], SwarmSkillName, "SKILL.md"),
		filepath.Join(dirs[1], SwarmSkillName, "SKILL.md"),
		filepath.Join(dirs[0], LeadSkillName, "SKILL.md"),
		filepath.Join(dirs[1], LeadSkillName, "SKILL.md"),
		filepath.Join(dirs[0], LegionSkillName, "SKILL.md"),
		filepath.Join(dirs[1], LegionSkillName, "SKILL.md"),
	}
	if !reflect.DeepEqual(on, wantOn) {
		t.Fatalf("on: %v, want %v", on, wantOn)
	}
	// A folder where the file goes is skipped, as Node's catch does.
	blocked := filepath.Join(dirs[1], SwarmSkillName, "SKILL.md")
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	// off: Alma's copies go, empty skill folders with them.
	off := SyncAgentSkills(false, nil, dirs)
	wantOff := []string{claude, filepath.Join(dirs[0], SwarmSkillName, "SKILL.md"), filepath.Join(dirs[0], LeadSkillName, "SKILL.md"), filepath.Join(dirs[1], LeadSkillName, "SKILL.md"), filepath.Join(dirs[0], LegionSkillName, "SKILL.md"), filepath.Join(dirs[1], LegionSkillName, "SKILL.md")}
	if !reflect.DeepEqual(off, wantOff) {
		t.Fatalf("off: %v, want %v", off, wantOff)
	}
	for _, d := range []string{filepath.Dir(claude), filepath.Join(dirs[0], SwarmSkillName)} {
		if _, err := os.Stat(d); err == nil {
			t.Fatalf("empty folder %s stayed", d)
		}
	}
	if b, _ := os.ReadFile(codex); string(b) != mine {
		t.Fatalf("off changed the user's own copy: %q", b)
	}
	if fi, err := os.Stat(blocked); err != nil || !fi.IsDir() {
		t.Fatal("the folder in the file's place was touched")
	}
	if got := SyncAgentSkills(false, nil, dirs); len(got) != 0 {
		t.Fatalf("off again: %v", got)
	}
}

// send-skill.ts herdrEnabledOn: Settings → General → Use Herdr, on unless
// general.herdrEnabled is false (Discord: OverStep).
func TestEnabled(t *testing.T) {
	for in, want := range map[string]bool{
		`{}`:                                   true,
		`{"general":{}}`:                       true,
		`{"general":{"herdrEnabled":true}}`:    true,
		`{"general":{"herdrEnabled":false}}`:   false,
		`{"general":{"herdrEnabled":null}}`:    true,
		`{"general":{"herdrEnabled":"false"}}`: true,
		`{"general":null}`:                     true,
	} {
		v, err := jsonx.Parse([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		o, _ := jsonx.AsObject(v)
		if got := Enabled(o); got != want {
			t.Errorf("%s: %v, want %v", in, got, want)
		}
	}
	if !Enabled(nil) {
		t.Error("nil (no row): off")
	}
}

// send-skill.ts recapsOn: Settings → General → chat recaps, on unless
// general.herdrRecaps is false (Discord: Ian).
func TestRecapsOn(t *testing.T) {
	for in, want := range map[string]bool{
		`{}`:                                  true,
		`{"general":{"herdrRecaps":true}}`:    true,
		`{"general":{"herdrRecaps":false}}`:   false,
		`{"general":{"herdrRecaps":"false"}}`: true,
		`{"general":null}`:                    true,
	} {
		v, err := jsonx.Parse([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		o, _ := jsonx.AsObject(v)
		if got := RecapsOn(o); got != want {
			t.Errorf("%s: %v, want %v", in, got, want)
		}
	}
	if !RecapsOn(nil) {
		t.Error("nil (no row): off")
	}
}

func cuSkill(t *testing.T, on bool) {
	was := ComputerUseSkillOn
	ComputerUseSkillOn = on
	t.Cleanup(func() { ComputerUseSkillOn = was })
}

// alma-computer-use goes to the coding agents where Alma's helper runs and
// nowhere else; turned off, it goes like the others (Discord: royce).
func TestComputerUseSkill(t *testing.T) {
	h := t.TempDir()
	if err := os.Mkdir(filepath.Join(h, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	dirs := AgentSkillDirs(h, func(string) string { return "" })
	file := filepath.Join(h, ".claude", "skills", ComputerUseSkillName, "SKILL.md")
	cuSkill(t, false)
	SyncAgentSkills(true, nil, dirs)
	if _, err := os.Stat(file); err == nil {
		t.Fatal("written where Alma's helper does not run")
	}
	cuSkill(t, true)
	SyncAgentSkills(true, nil, dirs)
	if b, _ := os.ReadFile(file); string(b) != ComputerUseSkill {
		t.Fatal("not written on a Mac")
	}
	if p := BootSkillsPending(h, func(string) string { return "" }, nil); len(p) != 0 {
		t.Fatal("pending after install:", p)
	}
	SyncAgentSkills(false, nil, dirs)
	if _, err := os.Stat(file); err == nil {
		t.Fatal("left after turning the skills off")
	}
}

// A skill turned off on its own (general.agentSkillsOff) is not installed
// and Alma's copy of it goes; the others stay (Discord: royce).
func TestAgentSkillsOffOneByOne(t *testing.T) {
	cuSkill(t, true)
	set, err := jsonx.Parse([]byte(`{"general":{"agentSkillsOff":["alma-legion","nope",3,"alma-computer-use"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	so, _ := jsonx.AsObject(set)
	off := AgentSkillsOff(so)
	if strings.Join(off, ",") != "alma-legion,alma-computer-use" {
		t.Fatalf("off %v", off)
	}
	if AgentSkillsOff(nil) != nil {
		t.Fatal("nil settings")
	}
	h := t.TempDir()
	if err := os.Mkdir(filepath.Join(h, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := func(string) string { return "" }
	dirs := AgentSkillDirs(h, env)
	SyncAgentSkills(true, nil, dirs)
	has := func(name string) bool {
		_, err := os.Stat(filepath.Join(dirs[0], name, "SKILL.md"))
		return err == nil
	}
	if !has(LegionSkillName) || !has(ComputerUseSkillName) {
		t.Fatal("all on: not all installed")
	}
	SyncAgentSkills(true, off, dirs)
	if has(LegionSkillName) || has(ComputerUseSkillName) {
		t.Fatal("turned-off skills stayed")
	}
	if !has(SendSkillName) || !has(SwarmSkillName) || !has(LeadSkillName) {
		t.Fatal("the others went")
	}
	if p := BootSkillsPending(h, env, off); len(p) != 0 {
		t.Fatalf("pending with them off: %v", p)
	}
	if p := BootSkillsPending(h, env, nil); len(p) != 2 {
		t.Fatalf("pending with all on: %v", p)
	}
}

// skills (Settings → Skills, a built-in skill for the coding agents)
// spells out Marker and AgentSkillDirs, as it cannot import herdr.
func TestAgentCopyMirrorsHerdr(t *testing.T) {
	if skills.AgentMarker != Marker {
		t.Fatal("skills.AgentMarker differs from Marker")
	}
	h := t.TempDir()
	for _, d := range []string{".claude", ".codex", ".agents", ".pi/agent", ".omp/agent", "cc"} {
		if err := os.MkdirAll(filepath.Join(h, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, env := range []func(string) string{
		func(string) string { return "" },
		func(k string) string {
			if k == "CLAUDE_CONFIG_DIR" {
				return filepath.Join(h, "cc")
			}
			return ""
		},
	} {
		if a, b := skills.AgentSkillDirs(h, env), AgentSkillDirs(h, env); !reflect.DeepEqual(a, b) {
			t.Fatalf("skills %v, herdr %v", a, b)
		}
	}
}
