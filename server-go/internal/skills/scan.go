package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/fsanswer"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// skillID is generateSkillId: sha256 of the skill directory, 16 hex digits.
func skillID(dir string) string {
	h := sha256.Sum256([]byte(dir))
	return hex.EncodeToString(h[:])[:16]
}

// splitFrontmatter is parseSkillMd's match in skillsManager.ts,
// /^---\n([\s\S]*?)\n---\n?([\s\S]*)$/, without a regexp: Go's ran
// over the whole body at 14 MB/s, about 0.85 ms for an average SKILL.md
// and every skill folder is read again once the list is 30 s old. It is
// the YAML up to the first "\n---" after the opening "---\n", and the
// rest after that and one optional newline.
func splitFrontmatter(s string) (yaml, rest string, ok bool) {
	if !strings.HasPrefix(s, "---\n") {
		return "", "", false
	}
	i := strings.Index(s[4:], "\n---")
	if i < 0 {
		return "", "", false
	}
	yaml, rest = s[4:4+i], s[4+i+4:]
	return yaml, strings.TrimPrefix(rest, "\n"), true
}

// parseSkillMd is SkillsManager.parseSkillMd: YAML frontmatter with a
// non-empty string name and description, and the trimmed markdown after it.
func parseSkillMd(content string) (meta *jsonx.Object, body string, ok bool) {
	norm := strings.ReplaceAll(content, "\r\n", "\n")
	yaml, rest, found := splitFrontmatter(norm)
	if !found {
		return nil, "", false
	}
	v, err := parseFrontmatter(yaml)
	if err != nil {
		return nil, "", false
	}
	meta, _ = jsonx.AsObject(v)
	if meta == nil {
		return nil, "", false
	}
	if s, _ := meta.Val("name").(string); s == "" {
		return nil, "", false
	}
	if s, _ := meta.Val("description").(string); s == "" {
		return nil, "", false
	}
	return meta, jsonx.TrimJS(rest), true
}

// fsSkill is a FileSystemSkill in Node's key order; keys whose value is
// undefined in Node are left out, and so are content and fullContent, the
// file's text: withText reads it where it is asked for.
func fsSkill(dir, source string, meta *jsonx.Object) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("id", skillID(dir))
	o.Set("name", meta.Val("name"))
	o.Set("description", meta.Val("description"))
	for _, k := range [][2]string{{"license", "license"}, {"allowedTools", "allowed-tools"}, {"alwaysInject", "always-inject"}, {"metadata", "metadata"}} {
		if v, ok := meta.Get(k[1]); ok {
			o.Set(k[0], v)
		}
	}
	// disable-model-invocation (Claude Code's field): skillsManager.ts's isManualOnly.
	if v := meta.Val("disable-model-invocation"); v == true {
		o.Set("manualOnly", true)
	} else if str, ok := v.(string); ok && strings.ToLower(jsonx.TrimJS(str)) == "true" {
		o.Set("manualOnly", true)
	}
	// description-zh / description-ja: the description in that language, for
	// the skill lists to show by the UI language (Discord: xiaoyumuxi). The
	// model still reads the plain description.
	if d := localizedDescriptions(meta); d != nil {
		o.Set("descriptions", d)
	}
	o.Set("path", dir)
	o.Set("source", source)
	return o
}

// FullContent is a skill's whole SKILL.md, "" where it can't be read.
func FullContent(sk *jsonx.Object) string {
	full, _ := withText(sk).Val("fullContent").(string)
	return full
}

// withText is a copy of sk with its SKILL.md's text, content and
// fullContent, where Node has them. The skills held have none: a few
// hundred came to 6 MB, for the one or two that are ever opened
// (postmortem/546). One that brings its text (a remote project's, scanned
// by Node) keeps it.
func withText(sk *jsonx.Object) *jsonx.Object {
	if sk.Has("fullContent") {
		return sk.Clone()
	}
	full := ""
	dir, _ := sk.Val("path").(string)
	if raw, err := os.ReadFile(filepath.Join(dir, "SKILL.md")); err == nil {
		full = decodeUTF8(raw)
	}
	_, body, _ := parseSkillMd(full)
	o := jsonx.NewObject()
	for _, k := range sk.Keys() {
		if k == "path" {
			o.Set("content", body)
			o.Set("fullContent", full)
		}
		o.Set(k, sk.Val(k))
	}
	return o
}

// descriptionLangs are the frontmatter's description-<lang> keys read.
var descriptionLangs = []string{"zh", "zh-TW", "ja"}

func localizedDescriptions(meta *jsonx.Object) *jsonx.Object {
	var d *jsonx.Object
	for _, l := range descriptionLangs {
		if s, _ := meta.Val("description-" + l).(string); strings.TrimSpace(s) != "" {
			if d == nil {
				d = jsonx.NewObject()
			}
			d.Set(l, strings.TrimSpace(s))
		}
	}
	return d
}

// skillGroupDepth is SKILL_GROUP_DEPTH: a folder without a SKILL.md is a
// group whose subfolders are scanned too, down to this many levels below the
// root (hidden folders and node_modules excepted).
const skillGroupDepth = 3

// skillWait is how long a scan waits for a folder macOS guards. Somebody at
// the Mac who presses Allow later has its skills at the next scan.
const skillWait = 3 * time.Second

// scanDir is scanSkillsDirectory: every subdirectory (or symlink to one)
// with a SKILL.md that parses, in name order (libuv sorts scandir); a
// subdirectory with no SKILL.md is scanned the same way, depth first.
func scanDir(dir, source string) []*jsonx.Object {
	return scanDirDepth(dir, source, 0)
}

func scanDirDepth(dir, source string, depth int) []*jsonx.Object {
	if _, err := os.Stat(dir); err != nil {
		return nil
	}
	// A skill linked into Documents of a locked Mac: its open never returns,
	// and every turn waited for it (#584). Folders below are inside this
	// one, so only a link is asked about again.
	if depth == 0 && !fsanswer.Answers(dir, skillWait) {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []*jsonx.Object
	for _, e := range entries {
		skillDir := filepath.Join(dir, e.Name())
		isDir := e.IsDir()
		// A Windows junction (mklink /J, what Magpie links skills with) is
		// ModeIrregular since Go 1.23, not ModeSymlink: Node's readdir calls it
		// a link and follows it, so Go follows it too.
		if !isDir && e.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			st, err := os.Stat(skillDir)
			if err != nil {
				continue
			}
			isDir = st.IsDir()
			if isDir && !fsanswer.Answers(skillDir, skillWait) {
				continue
			}
		}
		if !isDir {
			continue
		}
		// electron/herdr/send-skill.ts and electron/swarm/skill.ts write
		// these for the agents in herdr panes; Alma's own is send-file.
		if e.Name() == "alma-send-file" || e.Name() == "alma-swarm" || e.Name() == "alma-computer-use" { // Alma's own: computer-use
			continue
		}
		md, ok := readSkillMd(filepath.Join(skillDir, "SKILL.md"))
		if !ok {
			if depth < skillGroupDepth && !strings.HasPrefix(e.Name(), ".") && e.Name() != "node_modules" {
				out = append(out, scanDirDepth(skillDir, source, depth+1)...)
			}
			continue
		}
		if md.meta == nil {
			continue
		}
		if routed := scanRouted(skillDir, source); len(routed) > 0 {
			out = append(out, routed...)
			continue
		}
		// Alma's copies of its built-in skills (agentcopy.go) are not skills
		// of their own: the built-in skill stands for them.
		if md.almas && (source == "claude-code" || source == "codex" || source == "agents") {
			continue
		}
		out = append(out, fsSkill(skillDir, source, jsonx.DeepClone(md.meta).(*jsonx.Object)))
	}
	return out
}

// scanRouted is the skills a router skill points to, each under its own
// name: Magpie's skill router is one skill (magpie-skills) whose SKILL.md
// lists the user's skills, kept in its .skills folder. Listed as the router,
// a skill typed as /name in the composer came up as /skills:magpie-skills
// (Discord: Blues); its skills are listed in its place instead.
func scanRouted(skillDir, source string) []*jsonx.Object {
	return scanDirDepth(filepath.Join(skillDir, ".skills"), source, skillGroupDepth)
}

// skillMd is a SKILL.md read and parsed: meta nil for one that doesn't
// parse, almas for a copy Alma wrote (agentcopy.go).
type skillMd struct {
	size  int64
	mtime time.Time
	meta  *jsonx.Object
	almas bool
}

// skillMds are the SKILL.md files read, by path, kept while their size and
// mtime stay: each load once the list is 30 s old read and parsed every
// one again (about 40 µs and 38 KB a 12 KB skill), where a stat is enough
// to see it is the same.
var skillMds = struct {
	sync.Mutex
	m map[string]*skillMd
}{m: map[string]*skillMd{}}

// skillMdsMax bounds skillMds: past it the cache starts again.
// skillMdSettled is how old an mtime must be for the file to be kept.
const (
	skillMdsMax    = 4096
	skillMdSettled = 2 * time.Second
)

// readSkillMd is the SKILL.md at file read and parsed, as when it was
// last read if its size and mtime are the same; ok false where reading it
// fails.
func readSkillMd(file string) (md *skillMd, ok bool) {
	st, err := os.Stat(file)
	if err == nil && st.Mode().IsRegular() {
		skillMds.Lock()
		md = skillMds.m[file]
		skillMds.Unlock()
		if md != nil && md.size == st.Size() && md.mtime.Equal(st.ModTime()) {
			return md, true
		}
	}
	if l, err := os.Lstat(file); err == nil && l.Mode()&os.ModeSymlink != 0 {
		if real, err := filepath.EvalSymlinks(file); err == nil && !fsanswer.Answers(filepath.Dir(real), skillWait) {
			return nil, false
		}
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, false
	}
	full := decodeUTF8(raw)
	md = &skillMd{almas: strings.Contains(full, AgentMarker)}
	if meta, _, ok := parseSkillMd(full); ok {
		md.meta = meta
	}
	// Kept only when the stat before the read saw the file as it was read
	// (one written in between is read again next time), and not while its
	// mtime is recent: a rewrite of the same size within the clock's step
	// would keep that mtime (git's racy entries).
	keep := false
	if st != nil && st.Mode().IsRegular() && st.Size() == int64(len(raw)) && time.Since(st.ModTime()) > skillMdSettled {
		st2, err := os.Stat(file)
		keep = err == nil && st2.Size() == st.Size() && st2.ModTime().Equal(st.ModTime())
	}
	skillMds.Lock()
	if keep {
		md.size, md.mtime = st.Size(), st.ModTime()
		if len(skillMds.m) >= skillMdsMax {
			skillMds.m = map[string]*skillMd{}
		}
		skillMds.m[file] = md
	} else {
		delete(skillMds.m, file)
	}
	skillMds.Unlock()
	return md, true
}

// scanMarketplace is scanMarketplacePlugins: the skills/ folder of every
// installation listed in ~/.claude/plugins/installed_plugins.json. Where
// Node's loop throws (a malformed entry), the scan stops with what it has.
func scanMarketplace(pluginsDir string) []*jsonx.Object {
	raw, err := os.ReadFile(filepath.Join(pluginsDir, "installed_plugins.json"))
	if err != nil {
		return nil
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		return nil
	}
	root, ok := jsonx.AsObject(v)
	if !ok {
		return nil // null.plugins throws; a number or array has no plugins
	}
	var lists []any
	switch p := root.Val("plugins").(type) {
	case *jsonx.Object:
		for _, k := range p.Keys() {
			lists = append(lists, p.Val(k))
		}
	case []any:
		lists = p
	case string:
		if p != "" {
			return nil // Object.entries gives characters: installation.installPath is undefined
		}
	}
	var out []*jsonx.Object
	for _, l := range lists {
		var insts []any
		switch x := l.(type) {
		case []any:
			insts = x
		case string:
			if x != "" {
				return out
			}
		default:
			return out // not iterable
		}
		for _, inst := range insts {
			o, _ := jsonx.AsObject(inst)
			if o == nil {
				return out
			}
			p, ok := o.Val("installPath").(string)
			if !ok {
				return out // path.join throws
			}
			skillsDir := filepath.Join(p, "skills")
			if _, err := os.Stat(skillsDir); err != nil {
				continue
			}
			out = append(out, scanDir(skillsDir, "marketplace")...)
		}
	}
	return out
}

// decodeUTF8 is Buffer.toString('utf8'): one U+FFFD per maximal subpart of
// an ill-formed sequence (WHATWG), and the BOM is kept.
func decodeUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	sb.Grow(len(b))
	for i := 0; i < len(b); {
		r, size := utf8.DecodeRune(b[i:])
		if r != utf8.RuneError || size > 1 {
			sb.Write(b[i : i+size])
			i += size
			continue
		}
		sb.WriteRune(utf8.RuneError)
		i += maximalSubpart(b[i:])
	}
	return sb.String()
}

// maximalSubpart is the length of the ill-formed prefix of b that WHATWG
// replaces with a single U+FFFD.
func maximalSubpart(b []byte) int {
	c := b[0]
	var need int
	lo, hi := byte(0x80), byte(0xBF)
	switch {
	case c >= 0xC2 && c <= 0xDF:
		need = 1
	case c == 0xE0:
		need, lo = 2, 0xA0
	case c >= 0xE1 && c <= 0xEC, c == 0xEE, c == 0xEF:
		need = 2
	case c == 0xED:
		need, hi = 2, 0x9F
	case c == 0xF0:
		need, lo = 3, 0x90
	case c >= 0xF1 && c <= 0xF3:
		need = 3
	case c == 0xF4:
		need, hi = 3, 0x8F
	default:
		return 1
	}
	n := 1
	for k := 0; k < need && n < len(b); k++ {
		x := b[n]
		if x < lo || x > hi {
			break
		}
		lo, hi = 0x80, 0xBF
		n++
	}
	return n
}

// SkillBody is a skill's content as the scan reads it: the trimmed markdown
// after the frontmatter of dir/SKILL.md. ok is false where the scan would
// skip the folder.
func SkillBody(dir string) (body string, ok bool) {
	raw, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return "", false
	}
	_, body, ok = parseSkillMd(decodeUTF8(raw))
	return body, ok
}
