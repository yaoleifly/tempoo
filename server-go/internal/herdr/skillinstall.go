package herdr

// The skills Node's registerHerdrRoutes installs at every boot (its
// setTimeout 0 after building HerdrService): alma-send-file
// (electron/herdr/send-skill.ts) and alma-swarm (electron/swarm/skill.ts),
// written into each installed agent's skills folder. A lazy boot that
// leaves Node down installs them here instead (herdr P1); a woken Node
// finds them current and writes nothing. TestSkillTextsMirrorNode keeps the
// texts in step with the TypeScript.

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/skills"
)

// SendSkillName is SEND_SKILL_NAME.
const SendSkillName = "alma-send-file"

// SwarmSkillName is SWARM_SKILL_NAME.
const SwarmSkillName = "alma-swarm"

// LeadSkillName is LEAD_SKILL_NAME (electron/lead/skill.ts).
const LeadSkillName = "alma-lead"

// LegionSkillName is LEGION_SKILL_NAME (electron/legion/skill.ts).
const LegionSkillName = "alma-legion"

// ComputerUseSkillName is CU_SKILL_NAME (electron/herdr/cu-skill.ts).
const ComputerUseSkillName = "alma-computer-use"

// ComputerUseSkillOn: alma-computer-use goes only where Alma's helper runs
// (cu-skill.ts, process.platform === 'darwin'). A variable for the tests.
var ComputerUseSkillOn = runtime.GOOS == "darwin"

// Marker is send-skill.ts MARKER: a copy without it is the user's own.
const Marker = "<!-- alma-managed-skill: Alma keeps this file up to date. Edit a copy under another name to keep your changes. -->"

// AgentSkillDirs is agentSkillDirs(home, env): the skills folders of the
// agents installed here, only those whose own folder exists.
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

// AgySkillDirs is agySkillDirs(home): the skills folders Antigravity (agy)
// has of its own, those that exist. It finds Alma's skills in
// ~/.agents/skills, so nothing is written here; but a folder linked to
// Claude Code's, or a copy agy's own migration made, brought Alma's swarm in
// beside agy's.
func AgySkillDirs(home string) []string {
	var dirs []string
	for _, sub := range [][]string{{"skills"}, {"config", "skills"}, {"antigravity-cli", "skills"}} {
		dir := filepath.Join(append([]string{home, ".gemini"}, sub...)...)
		if _, err := os.Stat(dir); err == nil {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

// BootSkillDirs is every folder Alma keeps in order: the agents'
// (AgentSkillDirs), and agy's own, for what must not be there.
func BootSkillDirs(home string, env func(string) string) []string {
	return append(AgentSkillDirs(home, env), AgySkillDirs(home)...)
}

// isAgyDir: dir is one of AgySkillDirs.
func isAgyDir(dir string) bool {
	if filepath.Base(dir) != "skills" {
		return false
	}
	up := filepath.Dir(dir)
	if b := filepath.Base(up); b == "config" || b == "antigravity-cli" {
		up = filepath.Dir(up)
	}
	return filepath.Base(up) == ".gemini"
}

// skillWrite: the file installManagedSkill writes for name in dir, ok=false
// when it is current, the user's own, or unreadable (a folder, say).
func skillWrite(dir, name, text string) (string, bool) {
	file := filepath.Join(dir, name, "SKILL.md")
	cur, err := os.ReadFile(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return file, true
	case err != nil:
		return "", false // readFileSync throws: the catch skips it
	case string(cur) == text:
		return "", false
	case !bytes.Contains(cur, []byte(Marker)):
		return "", false // the user's own now
	}
	return file, true
}

// SkillStaysOut is send-skill.ts skillStaysOut: Alma's swarm stays out of
// ~/.agents/skills. Antigravity (agy) reads that folder and has a /swarm of
// its own, so with Alma's there too a /swarm ran one or the other (X:
// @blankrezzz). The same goes for agy's own folders (AgySkillDirs). Claude
// Code, Codex, pi and omp have it in their own folders.
func SkillStaysOut(name, dir string) bool {
	return name == SwarmSkillName && (isAgyDir(dir) || filepath.Base(dir) == "skills" && filepath.Base(filepath.Dir(dir)) == ".agents")
}

// RealPlace is send-skill.ts realPlace: where a path really is, its links
// resolved as far as it exists (a file not made yet is under its folder's
// real place, a link to nothing where it points).
func RealPlace(p string) string { return realPlace(p, 0) }

func realPlace(p string, depth int) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		if a, err := filepath.Abs(r); err == nil {
			return a
		}
		return r
	}
	if fi, err := os.Lstat(p); err == nil && depth < 16 && fi.Mode()&fs.ModeSymlink != 0 {
		if t, err := os.Readlink(p); err == nil {
			if !filepath.IsAbs(t) {
				t = filepath.Join(filepath.Dir(p), t)
			}
			return realPlace(t, depth+1)
		}
	}
	parent := filepath.Dir(p)
	if parent == p {
		return p
	}
	return filepath.Join(realPlace(parent, depth), filepath.Base(p))
}

func placeWithin(p, dir string) bool {
	if p == dir {
		return true
	}
	if !strings.HasSuffix(dir, string(filepath.Separator)) {
		dir += string(filepath.Separator)
	}
	return strings.HasPrefix(p, dir)
}

// SkillLandsOut is send-skill.ts skillLandsOut: the skill written into dir
// would land, through a link, in a folder it stays out of (out, their real
// places): the agent's skills folder is ~/.agents/skills under another name
// (one links to the other), or its copy of the skill is a link to the one in
// ~/.agents/skills. Alma's swarm went there that way, and agy's /swarm was
// Alma's again (X: @InkCoalW).
func SkillLandsOut(name, dir string, out []string) bool {
	if len(out) == 0 {
		return false
	}
	place := RealPlace(filepath.Join(dir, name))
	for _, o := range out {
		if placeWithin(place, o) {
			return true
		}
	}
	return false
}

// stayOutPlaces: the real places of the dirs name stays out of.
func stayOutPlaces(name string, dirs []string) []string {
	var out []string
	for _, d := range dirs {
		if SkillStaysOut(name, d) {
			out = append(out, RealPlace(d))
		}
	}
	return out
}

// managedLink: skillDir is a link to a copy Alma wrote (Marker), or to
// nothing.
func managedLink(skillDir string) bool {
	fi, err := os.Lstat(skillDir)
	if err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		return false
	}
	if _, err := os.Stat(skillDir); err != nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	b, err := os.ReadFile(filepath.Join(skillDir, "SKILL.md"))
	return err == nil && bytes.Contains(b, []byte(Marker))
}

// unlinkManagedLink is send-skill.ts unlinkManagedLink: the link goes, what
// it pointed at stays.
func unlinkManagedLink(skillDir string) bool {
	return managedLink(skillDir) && os.Remove(skillDir) == nil
}

// InstallManagedSkill is installManagedSkill: writes text where it is
// missing or out of date and returns the files written. Where the skill
// stays out (SkillStaysOut), the copy Alma wrote before goes, and a folder
// that is that one through a link (SkillLandsOut) gets none: an agent whose
// skills folder is ~/.agents/skills goes without it, since agy reads that
// folder too. An agent's link to Alma's copy there gives way to a copy of
// its own. Any other skill goes to ~/.agents/skills first, and an agent that
// reads that folder beside its own (skills.HasInAgentsDir) has no second
// copy: the one Alma wrote before goes.
func InstallManagedSkill(name, text string, dirs []string) []string {
	var written []string
	out := stayOutPlaces(name, dirs)
	for _, dir := range skills.AgentsDirFirst(dirs) {
		if SkillStaysOut(name, dir) {
			RemoveManagedSkill(name, []string{dir})
			if isAgyDir(dir) {
				RemoveManagedSkill("swarm", []string{dir}) // copied in under its own name
			}
			continue
		}
		if isAgyDir(dir) {
			continue // agy has it from ~/.agents/skills
		}
		if len(out) == 0 && skills.InAgentsDir(name, dirs) != "" && skills.HasInAgentsDir(name, dir, dirs) {
			RemoveManagedSkill(name, []string{dir})
			continue
		}
		if SkillLandsOut(name, dir, out) && !unlinkManagedLink(filepath.Join(dir, name)) {
			continue
		}
		file, ok := skillWrite(dir, name, text)
		if !ok {
			continue
		}
		if os.MkdirAll(filepath.Dir(file), 0o777) != nil || os.WriteFile(file, []byte(text), 0o666) != nil {
			continue // a folder we may not write: the agent goes without
		}
		written = append(written, file)
	}
	return written
}

// bootSkills are the ones registerHerdrRoutes installs, in its order.
func bootSkills() [][2]string {
	s := [][2]string{{SendSkillName, SendSkill}, {SwarmSkillName, SwarmSkill}, {LeadSkillName, LeadSkill}, {LegionSkillName, LegionSkill}}
	if ComputerUseSkillOn {
		s = append(s, [2]string{ComputerUseSkillName, ComputerUseSkill})
	}
	return s
}

// AgentSkillNames are the skills Alma installs for coding agents, in
// Settings' order (send-skill.ts AGENT_SKILL_NAMES).
var AgentSkillNames = []string{SendSkillName, SwarmSkillName, LeadSkillName, LegionSkillName, ComputerUseSkillName}

// AgentSkillsOff is send-skill.ts agentSkillsOff: the skills turned off one
// by one under Settings → General → "Install Alma's skills for coding
// agents" (general.agentSkillsOff, their names). A skill there is not
// installed, and Alma's copy of it goes (Discord: royce).
func AgentSkillsOff(settings *jsonx.Object) []string {
	if settings == nil {
		return nil
	}
	gv, _ := settings.Get("general")
	g, ok := jsonx.AsObject(gv)
	if !ok {
		return nil
	}
	v, _ := g.Get("agentSkillsOff")
	list, _ := v.([]any)
	var out []string
	for _, n := range AgentSkillNames {
		for _, x := range list {
			if x == n {
				out = append(out, n)
				break
			}
		}
	}
	return out
}

func skillOff(name string, off []string) bool {
	for _, n := range off {
		if n == name {
			return true
		}
	}
	return false
}

// InstallBootSkills installs the skills not in off into AgentSkillDirs(home, env).
func InstallBootSkills(home string, env func(string) string, off []string) []string {
	dirs := BootSkillDirs(home, env)
	var out []string
	for _, s := range bootSkills() {
		if !skillOff(s[0], off) {
			out = append(out, InstallManagedSkill(s[0], s[1], dirs)...)
		}
	}
	return out
}

// BootSkillsPending lists the files InstallBootSkills would write.
func BootSkillsPending(home string, env func(string) string, off []string) []string {
	var out []string
	dirs := BootSkillDirs(home, env)
	for _, dir := range dirs {
		if isAgyDir(dir) {
			continue
		}
		for _, s := range bootSkills() {
			if SkillStaysOut(s[0], dir) || skillOff(s[0], off) {
				continue
			}
			if SkillLandsOut(s[0], dir, stayOutPlaces(s[0], dirs)) {
				if managedLink(filepath.Join(dir, s[0])) {
					out = append(out, filepath.Join(dir, s[0], "SKILL.md"))
				}
				continue
			}
			if inAgentsDir(s[0], s[1], dirs) && skills.HasInAgentsDir(s[0], dir, dirs) {
				continue
			}
			if f, ok := skillWrite(dir, s[0], s[1]); ok {
				out = append(out, f)
			}
		}
	}
	return out
}

// inAgentsDir: name is in ~/.agents/skills, or an install puts it there.
func inAgentsDir(name, text string, dirs []string) bool {
	for _, d := range dirs {
		if !skills.IsAgentsDir(d) || SkillStaysOut(name, d) {
			continue
		}
		if skills.InAgentsDir(name, dirs) != "" {
			return true
		}
		_, ok := skillWrite(d, name, text)
		return ok
	}
	return false
}

// AgentSkillsOn is send-skill.ts agentSkillsOn: Settings → General →
// "Install Alma's skills for coding agents" is on unless
// general.installAgentSkills is false (a missing or odd general, on).
func AgentSkillsOn(settings *jsonx.Object) bool {
	if settings == nil {
		return true
	}
	gv, _ := settings.Get("general")
	g, ok := jsonx.AsObject(gv)
	if !ok {
		return true
	}
	v, _ := g.Get("installAgentSkills")
	return v != false
}

// Enabled is send-skill.ts herdrEnabledOn: Settings → General → "Use
// Herdr" is on unless general.herdrEnabled is false. Off, Alma does not
// start Herdr Core nor wake Node for herdr (Discord: OverStep).
func Enabled(settings *jsonx.Object) bool {
	if settings == nil {
		return true
	}
	gv, _ := settings.Get("general")
	g, ok := jsonx.AsObject(gv)
	if !ok {
		return true
	}
	v, _ := g.Get("herdrEnabled")
	return v != false
}

// RemoveManagedSkill is removeManagedSkill: takes away the copies of name
// Alma wrote (those with Marker) from each folder, and the skill's folder
// when that leaves it empty; the user's own copies stay. Returns the files
// removed.
func RemoveManagedSkill(name string, dirs []string) []string {
	var removed []string
	for _, dir := range dirs {
		skillDir := filepath.Join(dir, name)
		file := filepath.Join(skillDir, "SKILL.md")
		cur, err := os.ReadFile(file)
		if err != nil || !bytes.Contains(cur, []byte(Marker)) {
			continue // missing, unreadable or the user's own
		}
		// A link to Alma's copy elsewhere: the link goes, the copy is that
		// folder's to keep or take away.
		if fi, err := os.Lstat(skillDir); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
			if os.Remove(skillDir) == nil {
				removed = append(removed, file)
			}
			continue
		}
		if os.Remove(file) != nil {
			continue // a folder we may not write: left as it is
		}
		removed = append(removed, file)
		if ents, err := os.ReadDir(skillDir); err == nil && len(ents) == 0 {
			os.Remove(skillDir)
		}
	}
	return removed
}

// SyncAgentSkills is index.ts syncAgentSkills: on installs the skills
// (installSendSkill, then alma-swarm, then alma-lead) but those in off,
// whose copies go; off removes Alma's copies of them all.
func SyncAgentSkills(on bool, off []string, dirs []string) []string {
	var out []string
	for _, sk := range bootSkills() {
		if on && !skillOff(sk[0], off) {
			out = append(out, InstallManagedSkill(sk[0], sk[1], dirs)...)
		} else {
			out = append(out, RemoveManagedSkill(sk[0], dirs)...)
		}
	}
	if !on && !ComputerUseSkillOn {
		out = append(out, RemoveManagedSkill(ComputerUseSkillName, dirs)...)
	}
	return out
}

// SendSkill is send-skill.ts SEND_SKILL.
const SendSkill = "---\n" +
	"name: alma-send-file\n" +
	"description: \"Send a file to the user in the Alma chat when you run inside a Herdr pane (HERDR_ENV, HERDR_PANE_ID or HC_TERMINAL_ID is set). Use it whenever the user asks you to send, share, give or show them a file, or when you made something for them to have: a PDF, document, spreadsheet, slide deck, image, archive, audio or video. The file shows in their chat as a card they can open, on their computer or their phone. Never email the file, upload it somewhere, or only print its path instead. Also use it to show the user something live in their chat (a chart, a diagram, a small interactive tool) with `alma send widget`.\"\n" +
	"allowed-tools:\n" +
	"  - Bash\n" +
	"---\n" +
	"<!-- alma-managed-skill: Alma keeps this file up to date. Edit a copy under another name to keep your changes. -->\n" +
	"\n" +
	"# Send a file to the user\n" +
	"\n" +
	"You run in a Herdr pane, and the user follows your conversation in Alma's\n" +
	"chat, on this computer or on their phone. To hand them a file, run:\n" +
	"\n" +
	"```bash\n" +
	"alma send file \"/absolute/path/to/report.pdf\" \"Q3 sales by region, with the two outliers explained\"\n" +
	"```\n" +
	"\n" +
	"- Use the file's absolute path, quoted. Any file type works; pictures can\n" +
	"  go with `alma send photo`, which shows the picture itself.\n" +
	"- Say what the file is in the caption: one short sentence in the user's\n" +
	"  language, such as what is in it or what changed since the last one. It\n" +
	"  shows with the file in the chat, so don't write only the file's name.\n" +
	"- Send each file with its own command. Afterwards, tell the user in a line\n" +
	"  what you sent; there is no need to repeat the path.\n" +
	"- If `alma` is not found, run `~/.local/bin/alma` instead.\n" +
	"- Do not mail the file, upload it to a file host, or open it in Finder to\n" +
	"  deliver it: `alma send file` is how the user receives files here.\n" +
	"\n" +
	"## Show a live shareable card (widget)\n" +
	"\n" +
	"When a visual, report, mockup, or screenshot showcase explains it better than\n" +
	"words (a chart, a diagram, a screenshot with annotations, a small interactive\n" +
	"tool), write it as an HTML file and run:\n" +
	"\n" +
	"```bash\n" +
	"alma send widget \"/absolute/path/to/widget.html\" \"Title\"\n" +
	"```\n" +
	"\n" +
	"- The chat draws the page inline inside a shareable card frame (with header,\n" +
	"  open-in-browser, and one-click web share buttons), on desktop and mobile.\n" +
	"- You can reference local images/media next to the HTML file (e.g.\n" +
	"  `<img src=\"./screenshot.png\">`) instead of base64-inlining them; Alma\n" +
	"  serves and bundles companion assets safely when displaying or sharing.\n" +
	"- Write a fragment: no `<!DOCTYPE>`, `<html>`, `<head>` or `<body>`.\n" +
	"  Put styles in a `<style>` and code in a `<script>`.\n" +
	"- Let the content set the height, or give it in pixels. Never use `vh` or\n" +
	"  `dvh` (`height: 100vh`): inline, the page is as tall as what it holds.\n" +
	"- Take colours from the app so it fits light and dark: `var(--foreground)`,\n" +
	"  `var(--muted-foreground)`, `var(--background)`, `var(--card)`,\n" +
	"  `var(--border)`, `var(--primary)`, `var(--chart-1)` to\n" +
	"  `var(--chart-5)`, `var(--radius)`, `var(--font-sans)`, `var(--font-mono)`.\n" +
	"- Scripts may load libraries from cdnjs.cloudflare.com, cdn.jsdelivr.net,\n" +
	"  unpkg.com or esm.sh. Keep everything else in the file.\n" +
	"- A button can ask you for more: `sendPrompt(\"…\")` sends the text to you\n" +
	"  as the user's next message.\n" +
	"- Give each widget a new file name; the chat shows what the file holds now.\n"

// SwarmSkill is electron/swarm/skill.ts SWARM_SKILL.
const SwarmSkill = "---\n" +
	"name: swarm\n" +
	"description: \"Run a swarm: several agents working in parallel on one task, each in its own herdr chat, collaborating through a shared message board that the user watches in Alma. Use when the user asks for a swarm (/swarm), or explicitly for several agents to work on something at once. Needs a Herdr pane (HERDR_PANE_ID or HC_TERMINAL_ID set). Also read this if your first message says you are a member of a swarm.\"\n" +
	"allowed-tools:\n" +
	"  - Bash\n" +
	"---\n" +
	"<!-- alma-managed-skill: Alma keeps this file up to date. Edit a copy under another name to keep your changes. -->\n" +
	"\n" +
	"# Swarm\n" +
	"\n" +
	"A swarm is a set of workers, each its own agent in its own herdr chat, that\n" +
	"collaborate by posting to one shared board. The user watches the board, the\n" +
	"members and the mention graph in Alma's Swarm panel and can post to it.\n" +
	"\n" +
	"Everything goes through `alma swarm` (`~/.local/bin/alma swarm` if `alma`\n" +
	"is not found). It knows who you are from `$HERDR_PANE_ID` (`$HC_TERMINAL_ID` in Herdr.app).\n" +
	"\n" +
	"| Command | What it is for |\n" +
	"|---|---|\n" +
	"| `alma swarm add <name> --brief \"…\"` | add a worker (the first add makes you the coordinator) |\n" +
	"| `alma swarm post \"@name …\"` | say something on the board; this is how work is assigned |\n" +
	"| `alma swarm read [--since N] [--mentions]` | read the board |\n" +
	"| `alma swarm wait [--since N] [--all] [--timeout S]` | sleep until a post names you (or anything, with --all) |\n" +
	"| `alma swarm status` | each member's state, agent, model and posts |\n" +
	"| `alma swarm title \"…\"` | name the swarm (coordinator) |\n" +
	"| `alma swarm plan '<json>'` | the plan the Overview shows (coordinator) |\n" +
	"| `alma swarm model <name> <model>` | switch a member's model, keeping its conversation |\n" +
	"| `alma swarm kill <name>` | close a member's chat for good |\n" +
	"| `alma swarm channel list\\|create\\|subscribe\\|unsubscribe\\|archive [name]` | channels |\n" +
	"\n" +
	"## If you are a worker\n" +
	"\n" +
	"Your first message says so and holds your brief. Do the piece yourself, in\n" +
	"your folder, with your own tools; the board is only for talking.\n" +
	"\n" +
	"- When your piece is finished, post `alma swarm post \"@<who added you> [done] <what you did, where it is, what is left>\"`, then end your turn.\n" +
	"- **Ending your turn parks you.** A post that names you arrives as a new\n" +
	"  message in your chat. Never loop on `read` or `wait` for a reply: end the\n" +
	"  turn instead.\n" +
	"- Post results, questions, blockers and decisions — short. No greetings,\n" +
	"  acknowledgements or \"working on it\".\n" +
	"- `@name` wakes that member, so name only whoever acts next. Refer to earlier\n" +
	"  posts by number (`#4`) instead of copying them.\n" +
	"- When your own piece splits, add helpers: `alma swarm add <name> --brief \"…\"`.\n" +
	"  They report to you; you integrate and report upward, and you may `kill`\n" +
	"  or `model` them.\n" +
	"\n" +
	"## If you coordinate\n" +
	"\n" +
	"### Do not do the work\n" +
	"\n" +
	"Technical work goes to the swarm. A coordinator writing code is a coordinator\n" +
	"not watching the swarm, and an unwatched swarm quietly stops. Reading is not\n" +
	"doing: read what comes back, judge it, decide what happens next — that is the\n" +
	"job. Investigations, research, builds, tests and review fixes go to workers\n" +
	"too. Keep your turns short — brief, reply, end the turn — so you stay free for\n" +
	"the user. When the user asks for something new mid-swarm, brief a worker.\n" +
	"\n" +
	"### Start it\n" +
	"\n" +
	"1. **Size the swarm, then split the task** into pieces that do not collide:\n" +
	"   one worker per file, target or question, and say who owns what before\n" +
	"   anyone starts. Two workers editing the same file is the failure to design\n" +
	"   out. Stay lean: every worker costs tokens and reads every post. Count the\n" +
	"   pieces that can truly proceed independently, add that many workers, plus a\n" +
	"   verifier for every two to four of them.\n" +
	"2. **Name the swarm**: `alma swarm title \"the parser rewrite\"` (after the\n" +
	"   first add, which creates it).\n" +
	"3. **Add a worker per piece**, named for its job:\n" +
	"\n" +
	"```bash\n" +
	"alma swarm add parser --brief \"You own src/parser.rs. Make the three failing cases in parser_test.rs pass without changing the test. Post [done] with the diff summary and the test output when they pass.\"\n" +
	"```\n" +
	"\n" +
	"   - **The brief is public**: `add` posts it as you, `@parser <brief>`, and it\n" +
	"     is the worker's first message, so it starts at once.\n" +
	"   - **The brief is everything the worker gets.** It has not seen this\n" +
	"     conversation. Say what it owns, what it must not touch, what it needs to\n" +
	"     know that it cannot easily find, and what \"done\" looks like.\n" +
	"   - Workers run your own agent and model unless the user asks otherwise\n" +
	"     (`--agent claude|codex|pi|codebuddy`, `--model <m>`). Never pick other models on\n" +
	"     your own initiative.\n" +
	"   - Many copies of one role: `--n 4` (or `--task \"slice 1\" --task \"slice 2\"`)\n" +
	"     makes `name-1`…`name-k`; `@name` and `kill name` address the group.\n" +
	"   - Authors editing at the same time get their own working copy:\n" +
	"     `--workspace share` (a git worktree on branch `swarm/<name>-…`) or\n" +
	"     `--workspace branch` (a local clone). Readers and verifiers stay in yours.\n" +
	"     Have each author commit in its copy, and land the branches yourself.\n" +
	"4. **Write the plan** for the Overview, one task line per worker:\n" +
	"\n" +
	"```bash\n" +
	"alma swarm plan '{\"goal\":{\"title\":\"Parser rewrite\",\"line\":\"New recursive-descent parser, old tests green\"},\"tasks\":{\"parser\":\"src/parser.rs\",\"lexer\":\"src/lexer.rs\",\"verifier\":\"runs the suite, reviews diffs\"},\"threads\":[{\"id\":\"core\",\"title\":\"Core\",\"tasks\":[\"parser\",\"lexer\"]},{\"id\":\"check\",\"title\":\"Checks\",\"tasks\":[\"verifier\"]}]}'\n" +
	"```\n" +
	"\n" +
	"5. Add every worker in the turn that creates the swarm, tell the user the\n" +
	"   swarm is running (they watch it in Alma's Swarm panel), and end the turn.\n" +
	"\n" +
	"Names are short, lowercase, unique, and never reused: a killed `parser` is\n" +
	"replaced by `parser-2`. `all`, `coordinator`, `you` and `monitor` are\n" +
	"reserved.\n" +
	"\n" +
	"### Keep it going\n" +
	"\n" +
	"Each member is exactly one of:\n" +
	"\n" +
	"- `waiting`: its turn is over, costing nothing. It wakes only for a post\n" +
	"  that names it — hand it work by name.\n" +
	"- `working`: in a turn. It sees a post naming it when the turn ends.\n" +
	"- `blocked`: its chat waits on a question or approval; the user answers it.\n" +
	"- `starting`: its chat is opening.\n" +
	"- `stopped`: its chat is gone. A post naming it opens a new chat for it.\n" +
	"- `killed`: gone for good. `add` a fresh worker if its work is unfinished.\n" +
	"\n" +
	"Posts that name you arrive as messages in your chat, so the loop is: judge\n" +
	"what came back — accept it, send it back, or pass it on, by name, citing\n" +
	"`#seq` — hand idle workers the next step, report to the user, end the turn.\n" +
	"Use `alma swarm wait` only when you must stay inside a turn.\n" +
	"\n" +
	"If every worker is `waiting` and the job is not done, nobody is coming: the\n" +
	"swarm waits on you. Alma's monitor posts `@coordinator [stall]` when the\n" +
	"whole swarm has been quiet for three minutes; act on it that turn — read the\n" +
	"posts it cites and hand out the next step. Do not reply to the monitor.\n" +
	"\n" +
	"### Addressing\n" +
	"\n" +
	"- `@name` for work for one worker (or a whole numbered group). Most posts.\n" +
	"- `@all` only for what is genuinely everyone's: a rule, a decision, an\n" +
	"  interface. It wakes every worker.\n" +
	"- `@#channel` wakes everyone in that channel.\n" +
	"- `@you` reaches the user in Alma (\"Needs you\"). Use it for decisions only\n" +
	"  they can make; otherwise talk to them in your own chat as usual.\n" +
	"- `@name` is a doorbell, never a CC: it costs that agent a turn. Tell workers\n" +
	"  to name only the peer who acts next, and `@coordinator` only for the final\n" +
	"  result, a blocker or a decision.\n" +
	"\n" +
	"### Channels\n" +
	"\n" +
	"With more than about eight workers, or two or more independent areas, give\n" +
	"each area a channel: `alma swarm channel create parser`, then\n" +
	"`alma swarm add lexer --channel parser --brief \"…\"`. Everyone is always in\n" +
	"`main`; a member sees `main` plus its channels. Post area talk with\n" +
	"`--channel parser`, and keep `main` for what crosses areas. A helper joins\n" +
	"its adder's channels. Archive an area when it is done.\n" +
	"\n" +
	"### Finish\n" +
	"\n" +
	"When you report the finished job to the user, first post one line\n" +
	"`alma swarm post \"[done] <summary>\"` with no `@` in it: the Swarm panel\n" +
	"marks the swarm done and the monitor goes quiet. Kill workers only when there\n" +
	"is nothing left for them; a waiting worker costs nothing.\n" +
	"\n" +
	"## Things that will bite\n" +
	"\n" +
	"- `kill` is permanent and closes the chat; it is never a pause.\n" +
	"- A switched model keeps the member's conversation; Codex can't be switched,\n" +
	"  kill and re-add it with `--model` instead. Switch only a waiting member.\n" +
	"- The board outlives every turn: `alma swarm read --since 0` if you lose\n" +
	"  your place.\n" +
	"- A member out of quota stays `waiting`; switch its model (`alma swarm model\n" +
	"  <name> <model>`) and tell the user which model ran out.\n"

// LeadSkill is electron/lead/skill.ts LEAD_SKILL.
const LeadSkill = "---\n" +
	"name: lead\n" +
	"description: \"Lead: direct several threads — coding agents (Claude Code, Codex, pi, omp, Amp, OpenCode, Devin, Hermes, Antigravity, Grok Build) in herdr chats on this computer or another of the user's computers, and Alma chats — instead of doing the work yourself. Use when the user asks you to lead, coordinate or orchestrate work, to split a goal across agents or computers, to run pieces in parallel, or to hand this conversation off to another agent (/lead, /handoff). Also read it when a message carries <lead-report>.\"\n" +
	"allowed-tools:\n" +
	"  - Bash\n" +
	"---\n" +
	"<!-- alma-managed-skill: Alma keeps this file up to date. Edit a copy under another name to keep your changes. -->\n" +
	"\n" +
	"# Lead\n" +
	"\n" +
	"A **lead** is a conversation that directs work. It plans, splits the goal\n" +
	"into pieces that can run on their own, starts a **thread** for each, follows\n" +
	"them, checks their results and keeps the user informed. Each thread has its\n" +
	"own context and runs where its work is: an Alma chat, or a coding agent in a\n" +
	"herdr chat here or on another of the user's computers. The user sees the\n" +
	"threads as live cards under this conversation in Alma (Mac, iPhone, Android).\n" +
	"\n" +
	"Everything goes through `alma lead` (`~/.local/bin/alma lead` if `alma` is not\n" +
	"found). The lead is the conversation the command runs in (`$ALMA_THREAD_ID`\n" +
	"in Alma, `$HERDR_PANE_ID` / `$HC_TERMINAL_ID` in herdr).\n" +
	"\n" +
	"| Command | What it is for |\n" +
	"|---|---|\n" +
	"| `alma lead start [--goal \"…\"]` | This conversation leads. |\n" +
	"| `alma lead spawn [--agent alma\\|claude\\|codex\\|pi\\|omp\\|amp\\|opencode\\|devin\\|hermes\\|agy\\|grok\\|codebuddy] [--computer NAME] [--workspace WS] [--cwd DIR] [--new-workspace] [--model M] [--effort E] [--isolated] \"<title>\" --file -` | Start a thread; the brief comes on stdin. Prints `#n` and its ref. |\n" +
	"| `alma lead wait [<n> …] [--any] [--timeout 9m]` | Block until the threads stop; prints their last replies. |\n" +
	"| `alma lead send <n> [--effort E] \"<text>\"` | A follow-up or a correction (`--effort` applies to idle Alma threads). |\n" +
	"| `alma lead read <n> [--limit 40]` | The thread's conversation, when its last reply is not enough. |\n" +
	"| `alma lead status` | Every thread and its state. |\n" +
	"| `alma lead archive <n>` | Hide a thread that is finished with. |\n" +
	"| `alma lead attach <ref>` | An existing conversation (`alma:<id>`, `herdr:<pane>`) joins this lead. |\n" +
	"| `alma lead handoff --to claude [--computer NAME] [--workspace WS] [--cwd DIR] [--new-workspace] [--model M] [--effort E] \"<what to do next>\"` | Continue this conversation in another agent: it starts with a summary of this one. |\n" +
	"| `alma herdr computers --workspaces` | Every computer, this one too: online or not, and its workspaces — for `--computer` (or `--computer auto`). |\n" +
	"\n" +
	"## How to lead\n" +
	"\n" +
	"1. **Plan first.** Restate the goal, list the pieces, and say which run in\n" +
	"   parallel and which wait for another. Ask the user only what you cannot\n" +
	"   decide yourself.\n" +
	"2. **Brief each thread fully.** A thread knows nothing but its brief: the\n" +
	"   goal, the files and constraints, what done looks like, how to check it.\n" +
	"   Use a heredoc:\n" +
	"\n" +
	"   ```bash\n" +
	"   alma lead spawn --agent codex --cwd ~/code/app \"Fix the login race\" --file - <<'EOF'\n" +
	"   …the whole brief…\n" +
	"   EOF\n" +
	"   ```\n" +
	"\n" +
	"   In Windows PowerShell, pipe a here-string, with a UTF-8 pipe first, or\n" +
	"   every non-ASCII character of it reaches the thread as `?`:\n" +
	"\n" +
	"   ```powershell\n" +
	"   $OutputEncoding = [Text.UTF8Encoding]::new($false)\n" +
	"   @'\n" +
	"   …the whole brief…\n" +
	"   '@ | alma lead spawn --agent codex \"Fix the login race\" --file -\n" +
	"   ```\n" +
	"\n" +
	"   Coding work goes to a coding agent in an existing project workspace\n" +
	"   (`--workspace <name|id>`, optionally with `--cwd` for a subfolder or git\n" +
	"   worktree; default `--cwd` is this conversation's project folder, and git\n" +
	"   worktrees of an open workspace auto-fold into the main repo workspace).\n" +
	"   Implicit creation of a new herdr workspace from `--cwd` is disabled by\n" +
	"   default; pass `--new-workspace` only when intentionally opening a\n" +
	"   brand-new project workspace. Work runs on the computer that has its\n" +
	"   project: `alma herdr computers --workspaces` shows each computer's\n" +
	"   workspaces; pass `--computer <name>` when the project (or the machine the\n" +
	"   work needs: its GPU, its OS) is on another one, or `--computer auto` to let\n" +
	"   Alma pick it — it says why, and refuses rather than guess (tell the user\n" +
	"   that reason). One goal can span computers: pieces that depend on each\n" +
	"   other pass work through git (one thread pushes a branch; once it reports,\n" +
	"   a thread on the build box pulls it and builds). Research, writing and Alma's\n" +
	"   own tools go to an Alma chat (`--agent alma`). For blind review,\n" +
	"   adversarial/red-team critique, independent valuation, or competing\n" +
	"   proposals where prior conclusions or user holdings would bias the child,\n" +
	"   pass `--isolated` (Alma chats): the child receives only your brief and\n" +
	"   system safety rules, with no personal memory, user profile, project\n" +
	"   background, activity context, cross-session time clues, or parent thread\n" +
	"   title injected before its first turn.\n" +
	"3. **Run independent pieces at once**, then wait for them. In an Alma chat\n" +
	"   give Bash `timeout: 600000` for `alma lead wait`; or end your turn —\n" +
	"   threads that stop are reported to you in a `<lead-report>` message.\n" +
	"4. **Check, don't trust.** A report says what the thread ran and what that\n" +
	"   showed. Read it against the brief (`alma lead read <n>` when it is thin);\n" +
	"   send the thread back (`alma lead send <n>`) when the evidence is missing,\n" +
	"   does not cover the brief, or does not hold up.\n" +
	"5. **Tell the user in one digest** of all the threads, complete on its own,\n" +
	"   in place of your last one — not a message per thread. Group it by who has\n" +
	"   to act, leave out empty groups, and use a short table when there are\n" +
	"   several threads:\n" +
	"   - **Needs you**: the thread, what it asks (a permission prompt or a\n" +
	"     question in its chat), and what each answer leads to (\"yes: it merges\n" +
	"     and goes out\").\n" +
	"   - **Finished**: what came of it, and what shows that it works.\n" +
	"   - **Running**: what is still being done.\n" +
	"\n" +
	"   When nothing changed for the user, one line is enough.\n" +
	"\n" +
	"Do not do a thread's work yourself, and do not start a second thread for a\n" +
	"piece one is already doing.\n" +
	"\n" +
	"## Handing off\n" +
	"\n" +
	"`alma lead handoff --to <agent>` ends this conversation's work here and\n" +
	"continues it elsewhere: the new conversation starts with a summary of this\n" +
	"one and your note, and can read more with `alma lead read <ref>`. Use it when\n" +
	"the user asks, or when the rest of the work belongs in another agent or on\n" +
	"another computer. Tell the user where it continues.\n"

// LegionSkill is electron/legion/skill.ts LEGION_SKILL.
const LegionSkill = "---\n" +
	"name: legion\n" +
	"description: \"Legion: the user's standing roster of agents with callsigns and ranks, grouped into squads per project. Use when the user mentions a legion, squad, roster or deploying a squad (/legion), or when a message carries <legion-op>.\"\n" +
	"allowed-tools:\n" +
	"  - Bash\n" +
	"---\n" +
	"<!-- alma-managed-skill: Alma keeps this file up to date. Edit a copy under another name to keep your changes. -->\n" +
	"\n" +
	"# Legion\n" +
	"\n" +
	"A **legion** is the user's standing roster of agents. Each **unit** has a\n" +
	"callsign (Alpha, Bravo …), a role (commander, engineer, reviewer, scout), an\n" +
	"agent and model, and a record: operations fought, won, sent back. Wins earn\n" +
	"ranks, so the units that deliver get picked first. A **squad** is a set of\n" +
	"units bound to one project, with a **formation** (how they fight), standing\n" +
	"**orders** (budget, time, worktrees, no push to main) and **objectives**:\n" +
	"test commands that decide whether an operation is won.\n" +
	"\n" +
	"An **operation** is a squad sent on a task. Its commander is a lead\n" +
	"conversation (the `lead` skill); the user watches it on a battle panel:\n" +
	"the board of the project's folders, each member's state, cost and progress,\n" +
	"and a feed of what happened, with their questions inline.\n" +
	"\n" +
	"Everything goes through `alma legion` (`~/.local/bin/alma legion` if `alma`\n" +
	"is not found).\n" +
	"\n" +
	"| Command | What it is for |\n" +
	"|---|---|\n" +
	"| `alma legion init [--template standard\\|light\\|assault] [--cwd DIR]` | One click: read the project and make a default squad for it (veterans first, recruits for the rest). |\n" +
	"| `alma legion undo [--squad S]` | Undo a fresh scaffold: the squad and its recruits go. |\n" +
	"| `alma legion squads` / `alma legion status [--squad S]` | The squads; one squad, its members and its operation. |\n" +
	"| `alma legion roster` | Every unit with its rank and record. |\n" +
	"| `alma legion deploy [--squad S] \"<task>\"` | This conversation commands the squad on the task; prints the orders. |\n" +
	"| `alma legion spawn <callsign> \"<its piece>\"` | Start a member with its own agent, model and computer, linked to the operation. |\n" +
	"| `alma legion scout --files N --dir DIR …` | Record what the scout read. |\n" +
	"| `alma legion plan --file -` | File the rounds and conflicts (JSON). After the go, file a changed plan the same way: started rounds stay, and it needs no second go. |\n" +
	"| `alma legion round` | Start the next round. |\n" +
	"| `alma legion go [--plan -]` | One call: file the plan (if given), start the next round and spawn all its members; a plan task's `\"brief\"` is its member's full piece. |\n" +
	"| `alma legion take <callsign> DIR --tests 38/38` | An area changed and its tests pass. |\n" +
	"| `alma legion report <callsign> \"<line>\" [--dir DIR --progress 0.5]` | Progress worth telling. |\n" +
	"| `alma legion ask <callsign\\|me> \"<question>\" --option \"<a>\" …` | A question only the user can answer; the answer comes back as a message. |\n" +
	"| `alma legion answered <id> \"<their answer>\"` | The user answered that question in the conversation: close it, or it goes on asking them. |\n" +
	"| `alma legion lesson <callsign> \"<text>\"` | A rework, and what the unit should do differently from now on. |\n" +
	"| `alma legion watch` | The operation as it stands. |\n" +
	"| `alma legion stop` / `alma legion resume` | Stop everybody, yourself too, when the user wants the operation stopped: nobody works, also after a restart, until `resume`. |\n" +
	"| `alma legion debrief [--rework CALLSIGN --why \"<lesson>\"] [--signoff] [--end \"<why>\" [--lost]]` | Run the objectives. All green ends it as won and updates ranks. `--end` stops it by hand (neither won nor lost); `--end … --lost` records a defeat. |\n" +
	"\n" +
	"## Commanding an operation\n" +
	"\n" +
	"1. `alma legion deploy \"<task>\"` in the folder of the project the task is for: its\n" +
	"   squad is the one sent. If that project has none, make one there with\n" +
	"   `alma legion init`; name another project's with `--squad` only when the\n" +
	"   user asks for it. Then follow the orders it prints, step by step: scout,\n" +
	"   plan, rounds, debrief. Messages wrapped in `<legion-op>` come from the\n" +
	"   battle panel: the user's go, their answers, swaps, reinforcements, pauses.\n" +
	"2. Start members only with `alma legion spawn`, never `alma lead spawn`, so\n" +
	"   each runs with exactly its unit's agent, model and computer. Give each a\n" +
	"   complete brief. Do not do a member's work yourself.\n" +
	"3. If a command answers that the squad is paused or the briefing is not\n" +
	"   confirmed, wait for the message that lifts it; start nobody meanwhile.\n" +
	"   When it was stopped and the user asks you to go on, `alma legion resume`.\n" +
	"4. When the work is in, `alma legion debrief`. Send each failure back to its\n" +
	"   owner with `alma lead send <n>` and record it (`alma legion lesson`), then\n" +
	"   debrief again. If the task cannot be done, `--end \"<why>\" --lost`; if the user\n" +
	"   calls it off or the plan changed, `--end \"<why>\"` alone.\n" +
	"5. Tell the user the result in two or three lines: won or lost, who did what,\n" +
	"   the MVP and any promotions (ended by hand: say it was stopped, not lost).\n" +
	"\n" +
	"When the user asks for a legion or a squad and has none for this project,\n" +
	"`alma legion init` makes one; show them the squad (`alma legion status`)\n" +
	"before deploying it.\n"

// NewWorkspacesOnTui is send-skill.ts newWorkspacesOnTui: Settings →
// General → "New workspaces open in" (general.herdrNewWorkspacesOnTui) is
// Herdr Core unless it is true: then a new workspace opens in the herdr TUI
// while it runs, and chats stop moving into Herdr Core by themselves
// (Discord: xy).
func NewWorkspacesOnTui(settings *jsonx.Object) bool {
	if settings == nil {
		return false
	}
	gv, _ := settings.Get("general")
	g, ok := jsonx.AsObject(gv)
	if !ok {
		return false
	}
	v, _ := g.Get("herdrNewWorkspacesOnTui")
	return v == true
}

// RecapsOn is send-skill.ts recapsOn: Settings → General → "Recap a chat
// when you come back to it" is on unless general.herdrRecaps is false.
// Off, no recap is written or shown (Discord: Ian).
func RecapsOn(settings *jsonx.Object) bool {
	if settings == nil {
		return true
	}
	gv, _ := settings.Get("general")
	g, ok := jsonx.AsObject(gv)
	if !ok {
		return true
	}
	v, _ := g.Get("herdrRecaps")
	return v != false
}

// AutoResumeUsageLimitOn is send-skill.ts autoResumeUsageLimitOn:
// Settings → General → "Resume after usage limits" (general.autoResumeUsageLimit),
// on unless explicitly set to false (Discord: chumyin).
func AutoResumeUsageLimitOn(settings *jsonx.Object) bool {
	if settings == nil {
		return true
	}
	gv, _ := settings.Get("general")
	g, ok := jsonx.AsObject(gv)
	if !ok {
		return true
	}
	v, _ := g.Get("autoResumeUsageLimit")
	return v != false
}

// ComputerUseSkill is cu-skill.ts CU_SKILL.
const ComputerUseSkill = "---\n" +
	"name: alma-computer-use\n" +
	"description: \"Operate the user's Mac apps through Alma's computer-use helper: read an app's window (accessibility tree and a screenshot), click, type, press keys, scroll and drag, without moving the user's cursor or bringing the app to the front. Use it when the user asks you to do something in a desktop app (Music, Notes, Finder, Settings, a browser, a chat app) rather than in files or a terminal.\"\n" +
	"allowed-tools:\n" +
	"  - Bash\n" +
	"---\n" +
	"<!-- alma-managed-skill: Alma keeps this file up to date. Edit a copy under another name to keep your changes. -->\n" +
	"\n" +
	"# Computer use through Alma\n" +
	"\n" +
	"Alma's signed helper drives macOS apps by their accessibility tree, in the\n" +
	"background: the user's frontmost app, cursor and Space stay as they are.\n" +
	"Everything goes through `alma cu` (`~/.local/bin/alma cu` if `alma` is not\n" +
	"found). Alma must be running.\n" +
	"\n" +
	"## Each turn\n" +
	"\n" +
	"1. `alma cu get_app_state <bundle|pid>` prints the window's elements with\n" +
	"   refs (`e7`) and the path of a screenshot. Read the screenshot when the tree\n" +
	"   is thin. A closed app is launched in the background.\n" +
	"2. Act on a ref, or on pixels from the screenshot when there is no ref:\n" +
	"\n" +
	"```bash\n" +
	"alma cu list_apps                          # running and recent apps, with bundle ids\n" +
	"alma cu get_app_state com.apple.Music\n" +
	"alma cu click e7                           # --clicks=2 for a double click\n" +
	"alma cu click --pixel 820 420 --pid=4521\n" +
	"alma cu type e12 \"hello\"                   # replace a field's text (--append to add)\n" +
	"alma cu type_text \"hello\" --pid=4521       # keystrokes into the focused field\n" +
	"alma cu press_key cmd+s --pid=4521\n" +
	"alma cu scroll e3 down --pages=2\n" +
	"alma cu set_value e9 0.5                   # sliders, steppers\n" +
	"alma cu perform_secondary_action e4        # context menu\n" +
	"alma cu drag 100 200 400 200 --pid=4521\n" +
	"```\n" +
	"\n" +
	"3. Call `get_app_state` again to see the result: refs go stale after an\n" +
	"   action, so never reuse them across turns.\n" +
	"\n" +
	"## Rules\n" +
	"\n" +
	"- Never `open -a`/`open -b` an app or `alma cu raise` it: that takes the\n" +
	"  screen from the user. `alma cu launch_app <bundle>` opens one in the\n" +
	"  background.\n" +
	"- `ax_not_granted` or `sc_not_granted`: run `alma cu doctor`, then\n" +
	"  `alma cu grant`, and ask the user to allow \"Alma Computer Use\" under\n" +
	"  Accessibility (and Screen & System Audio Recording for screenshots).\n" +
	"- Ask the user before anything that sends, buys, deletes or posts.\n" +
	"- `alma cu help` lists every verb.\n"
