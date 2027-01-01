package herdr

// G53 (PLAN.md): the herdr hub's snapshot rules, as Node's hub
// (electron/herdr/hub.ts) and core-snapshot.ts have them: Herdr Core's
// terminals and Herdr.app's layout doc made into the old herdr's snapshot
// (CoreSnapshot), the two herdrs side by side (MergeSnapshots), Alma's own
// fields on the panes and the tab roll-up (HubState.Decorate, RollUp), and
// the status changes between snapshots (HubState.Apply). Values are jsonx
// values throughout, so a snapshot Go sends is the JSON Node would send,
// key for key; testdata/hubsnap-golden.jsonl, which
// electron/herdr/hubsnap.golden.test.ts writes from the TypeScript code,
// holds them to that.

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/worktreedir"
)

// CorePrefix marks Herdr Core's ids (core-snapshot.ts CORE_PREFIX).
const CorePrefix = "hc:"

// Herdr.app's labels on the terminals it shows.
const (
	SpaceLabel = "herdr.space"
	TabLabel   = "herdr.tab"
)

var coreAgents = map[string]bool{}

func init() {
	for _, a := range []string{"claude", "codex", "pi", "opencode", "gemini", "amp", "droid", "cursor", "copilot", "kiro", "agy", "qodercli", "qwen", "kimi", "grok", "hermes", "mastracode", "devin", "cline", "kilo", "omp", "letta", "goose", "crush", "codebuddy"} {
		coreAgents[a] = true
	}
}

var coreAliases = map[string]string{
	"claude-code":     "claude",
	"github-copilot":  "copilot",
	"cursor-agent":    "cursor",
	"kiro-cli":        "kiro",
	"antigravity":     "agy",
	"antigravity-cli": "agy",
	"qoder":           "qodercli",
	"qoderclicn":      "qodercli",
	"kilo-code":       "kilo",
	"kilocode":        "kilo",
	"open-code":       "opencode",
	"open_code":       "opencode",
	"qwen-code":       "qwen",
	"gemini-cli":      "gemini",
	"kimi-cli":        "kimi",
	"grok-cli":        "grok",
	"grok-build":      "grok",
	"codebuddy-code":  "codebuddy",
	"cbc":             "codebuddy",
}

func agentNamed(name string) string {
	n := name
	if a, ok := coreAliases[name]; ok {
		n = a
	}
	if coreAgents[n] {
		return n
	}
	return ""
}

var (
	coreRuntimes  = map[string]bool{"node": true, "bun": true, "deno": true, "python": true, "python3": true}
	coreLaunchers = map[string]bool{"npx": true, "bunx": true, "pnpx": true, "pnpm": true, "yarn": true, "dlx": true, "exec": true, "x": true}
	corePackages  = map[string]string{
		"@anthropic-ai/claude-code":       "claude",
		"@openai/codex":                   "codex",
		"@tencent-ai/codebuddy-code":      "codebuddy",
		"@mariozechner/pi-coding-agent":   "pi",
		"@earendil-works/pi-coding-agent": "pi",
		"@oh-my-pi/pi-coding-agent":       "omp",
		"@google/gemini-cli":              "gemini",
		"opencode-ai":                     "opencode",
		"@sourcegraph/amp":                "amp",
		"happy-coder":                     "happy",
		"@musistudio/claude-code-router":  "ccr",
	}
	happyNone     = lazyre.New(`^(daemon|auth|doctor|notify|logout|connect|install|uninstall|help|version)$`)
	claudeNative  = lazyre.New(`[\\/]claude[\\/]versions[\\/][^\\/]+$`)
	grokNative    = lazyre.New(`^grok-\d+\.\d+`)
	happyLauncher = lazyre.New(`claude_(local|remote)_launcher\.cjs$`)
	nodeModule    = lazyre.New(`[\\/]node_modules[\\/]((?:@[^\\/]+[\\/])?[^\\/]+)[\\/]`)
	ccrScript     = lazyre.New(`[\\/]claude-code-router[\\/]`)
	scriptExt     = lazyre.New(`(?i)\.(js|mjs|cjs|exe)$`)
	appWord       = lazyre.New(`[-_ ]`)
)

// wrappedAgent is core-snapshot.ts wrappedAgent; ok false is undefined.
func wrappedAgent(wrapper, next string, hasNext bool) (agent string, ok bool) {
	if wrapper == "ccr" {
		if hasNext && next == "code" {
			return "claude", true
		}
		return "", true
	}
	if wrapper != "happy" {
		return "", false
	}
	if !hasNext || next == "" {
		return "claude", true
	}
	if n := agentNamed(next); n != "" {
		return n, true
	}
	if happyNone.MatchString(next) {
		return "", true
	}
	return "claude", true
}

// stripVersion is arg.replace(/(?<=.)@[^/@]*$/, ""): a package's @version.
func stripVersion(arg string) string {
	i := strings.LastIndexByte(arg, '@')
	if i > 0 && !strings.ContainsAny(arg[i+1:], "/@") {
		return arg[:i]
	}
	return arg
}

func strsOf(v any) []string {
	list, _ := v.([]any)
	return strsInto(make([]string, 0, len(list)), v)
}

// strsInto is strsOf appended to dst.
func strsInto(dst []string, v any) []string {
	list, _ := v.([]any)
	for _, x := range list {
		dst = append(dst, jsonx.ToString(x))
	}
	return dst
}

func objOf(v any) *jsonx.Object {
	o, _ := jsonx.AsObject(v)
	return o
}

// strAt is o?.[k] when it is a string.
func strAt(o *jsonx.Object, k string) (string, bool) {
	if o == nil {
		return "", false
	}
	s, ok := o.Val(k).(string)
	return s, ok
}

// CoreAgentOf is core-snapshot.ts coreAgentOf: the coding agent a terminal
// runs, "" for none.
func CoreAgentOf(t *jsonx.Object) string {
	if app, _ := strAt(objOf(t.Val("status")), "app"); app != "" {
		app = strings.ToLower(app)
		if strings.HasPrefix(app, "claude") {
			return "claude"
		}
		if n := agentNamed(app); n != "" {
			return n
		}
		if n := agentNamed(firstAppWord(app)); n != "" {
			return n
		}
	}
	// On the stack for the usual few words: this runs for every terminal,
	// several times a read.
	var argvBuf [16]string
	argv := strsInto(argvBuf[:0], val(objOf(t.Val("foreground")), "argv"))
	if len(argv) == 0 {
		argv = strsInto(argvBuf[:0], t.Val("argv"))
	}
	n := len(argv)
	if n > 6 {
		n = 6
	}
	for i, arg := range argv[:n] {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if i > 0 && hermesCode(argv[i-1], arg) {
			return "hermes"
		}
		if claudeNative.MatchString(arg) || happyLauncher.MatchString(arg) {
			return "claude"
		}
		pkg := stripVersion(arg)
		var base string
		if b, ok := corePackages[pkg]; ok {
			base = b
		} else if m := nodeModule.FindStringSubmatch(arg); m != nil && corePackages[strings.ReplaceAll(m[1], `\`, "/")] != "" {
			base = corePackages[strings.ReplaceAll(m[1], `\`, "/")]
		} else if ccrScript.MatchString(arg) {
			base = "ccr"
		} else {
			base = strings.ToLower(trimScriptExt(lastSegment(arg)))
		}
		if named := agentNamed(base); named != "" {
			return named
		}
		if grokNative.MatchString(base) {
			return "grok"
		}
		next, hasNext := "", false
		for _, a := range argv[firstIndex(argv, arg)+1:] {
			if !strings.HasPrefix(a, "-") {
				next, hasNext = a, true
				break
			}
		}
		if w, ok := wrappedAgent(base, next, hasNext); ok {
			return w
		}
		if !coreRuntimes[base] && !coreLaunchers[base] {
			break
		}
	}
	return ""
}

// hermesCode is core-snapshot.ts hermesCode: whether a runtime's `-c` code or
// `-m` module is Hermes. Its launcher is Python run with the code that imports
// its CLI (`python3 -I -c '… from hermes_cli.main import main …' <args>`), so
// no word of the command is called hermes.
func hermesCode(flag, arg string) bool {
	switch flag {
	case "-c":
		return strings.Contains(arg, "hermes_cli")
	case "-m":
		return arg == "hermes_cli" || strings.HasPrefix(arg, "hermes_cli.")
	}
	return false
}

// trimScriptExt is scriptExt.ReplaceAllString(s, ""), without the regexp
// (it ran for every argv word of every terminal, every read).
func trimScriptExt(s string) string {
	i := strings.LastIndexByte(s, '.')
	if i < 0 {
		return s
	}
	switch ext := s[i+1:]; {
	case strings.EqualFold(ext, "js"), strings.EqualFold(ext, "mjs"),
		strings.EqualFold(ext, "cjs"), strings.EqualFold(ext, "exe"):
		return s[:i]
	}
	return s
}

// firstAppWord is appWord.Split(app, 2)[0]: app up to its first -, _ or
// space.
func firstAppWord(app string) string {
	if i := strings.IndexAny(app, "-_ "); i >= 0 {
		return app[:i]
	}
	return app
}

// val is o?.[k].
func val(o *jsonx.Object, k string) any {
	if o == nil {
		return nil
	}
	return o.Val(k)
}

// lastSegment is s.split(/[\\/]/).pop().
func lastSegment(s string) string {
	return s[strings.LastIndexAny(s, `/\`)+1:]
}

func firstIndex(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return -1
}

// CoreStatusOf is core-snapshot.ts coreStatusOf.
func CoreStatusOf(t *jsonx.Object, agent string, seen bool) string {
	state, _ := strAt(objOf(t.Val("status")), "state")
	switch state {
	case "blocked":
		return "blocked"
	case "working":
		return "working"
	case "done", "error":
		if seen {
			return "idle"
		}
		return "done"
	case "idle":
		return "idle"
	}
	if agent != "" {
		return "idle"
	}
	return "unknown"
}

// titleMark is TITLE_MARKS' and spinnerless' set, without \s.
func titleMark(r rune) bool {
	if r >= 0x2800 && r <= 0x28ff {
		return true
	}
	return strings.ContainsRune("·✢✳✶✻✽*•⏺◐◓◑◒○●✦✧", r)
}

// stripTitleMarks is title.replace(TITLE_MARKS, "").trim().
func stripTitleMarks(title string) string {
	s := strings.TrimLeftFunc(title, func(r rune) bool { return jsonx.IsJSSpace(r) || titleMark(r) })
	return jsonx.TrimJS(s)
}

// Spinnerless is hub.ts spinnerless: a title without its spinner frames.
func Spinnerless(title string) string {
	var b strings.Builder
	space := false
	for _, r := range title {
		if titleMark(r) {
			continue
		}
		if jsonx.IsJSSpace(r) {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

var statusRank = map[string]int{"blocked": 0, "done": 1, "working": 2, "idle": 3, "unknown": 4}

func rankOf(s string) int {
	if r, ok := statusRank[s]; ok {
		return r
	}
	return -1
}

func mostUrgent(list []string) string {
	a := "unknown"
	for _, b := range list {
		if rankOf(b) >= 0 && (rankOf(a) < 0 || rankOf(b) < rankOf(a)) {
			a = b
		}
	}
	return a
}

// paneNamesIn is core-snapshot.ts paneNamesIn: the names people gave the
// panes of a layout (Herdr.app's pane.rename, the block's title), by
// terminal.
func paneNamesIn(node any, out map[string]string) {
	o := objOf(node)
	if o == nil {
		return
	}
	name := ""
	if s, ok := o.Val("title").(string); ok {
		name = jsonx.TrimJS(s)
	}
	if c := objOf(o.Val("content")); c != nil && name != "" {
		if t := c.Val("terminal"); jsonx.Truthy(t) {
			out[jsonx.ToString(t)] = name
		}
	}
	children, _ := o.Val("children").([]any)
	for _, ch := range children {
		paneNamesIn(ch, out)
	}
}

// terminalsIn is core-snapshot.ts terminalsIn.
func terminalsIn(node any, out []string) []string {
	o := objOf(node)
	if o == nil {
		return out
	}
	if c := objOf(o.Val("content")); c != nil {
		if t := c.Val("terminal"); jsonx.Truthy(t) {
			out = append(out, jsonx.ToString(t))
		}
	}
	children, _ := o.Val("children").([]any)
	for _, ch := range children {
		out = terminalsIn(ch, out)
	}
	return out
}

var (
	wslUncPrefixRe  = lazyre.New(`(?i)^([\\/]{2}(?:wsl\.localhost|wsl\$)[\\/][^\\/]+)([\\/].*)?$`)
	winDriveRootRe  = lazyre.New(`^[A-Za-z]:/?$`)
	winDrivePathRe  = lazyre.New(`^[A-Za-z]:/`)
	unixHomeDirRe   = lazyre.New(`^/(?:Users|home)/[^/]+$`)
	winHomeDirRe    = lazyre.New(`(?i)^[a-z]:/users/[^/]+$`)
)

func splitWslUnc(dir string) (prefix, posix string, ok bool) {
	m := wslUncPrefixRe.FindStringSubmatch(dir)
	if m == nil {
		return "", "", false
	}
	p := m[2]
	if p == "" {
		p = "/"
	}
	return m[1], strings.ReplaceAll(p, `\`, "/"), true
}

func normSnapPath(dir string) string {
	s := strings.ReplaceAll(dir, `\`, "/")
	if s == "/private/tmp" || strings.HasPrefix(s, "/private/tmp/") || s == "/private/var" || strings.HasPrefix(s, "/private/var/") {
		s = s[len("/private"):]
	}
	if s == "/" {
		return "/"
	}
	if winDriveRootRe.MatchString(s) {
		return strings.ToLower(s[:1]) + ":/"
	}
	trimmed := strings.TrimRight(s, "/")
	if winDrivePathRe.MatchString(trimmed) {
		return strings.ToLower(trimmed[:1]) + trimmed[1:]
	}
	return trimmed
}

func sameSnapPath(a, b string) bool {
	return normSnapPath(a) == normSnapPath(b)
}

func isStrictSubdirPath(child, parent string) bool {
	c := normSnapPath(child)
	p := normSnapPath(parent)
	if c == p {
		return false
	}
	if strings.HasSuffix(p, "/") {
		return strings.HasPrefix(c, p)
	}
	return strings.HasPrefix(c, p+"/")
}

func isHomeOrRootPath(dir, home string) bool {
	d := normSnapPath(dir)
	if d == "~" || d == "/" || (len(d) == 3 && d[1] == ':' && d[2] == '/' && d[0] >= 'a' && d[0] <= 'z') {
		return true
	}
	if home != "" && d == normSnapPath(home) {
		return true
	}
	if d == "/root" || unixHomeDirRe.MatchString(d) {
		return true
	}
	return winHomeDirRe.MatchString(d)
}

// isManagedWorktreePath is core-snapshot.ts isManagedWorktreeDir: under
// ~/alma/worktrees, or the Worktree folder setting's folder or
// $ALMA_WORKTREES_DIR (worktreedir.ManagedDirs).
func isManagedWorktreePath(dir string) bool {
	d := strings.ToLower(normSnapPath(dir))
	if strings.Contains(d, "/alma/worktrees/") || strings.Contains(d, "/.alma/worktrees/") {
		return true
	}
	for _, b := range worktreedir.ManagedDirs() {
		if nb := strings.ToLower(normSnapPath(b)); !strings.HasSuffix(nb, "/") && strings.HasPrefix(d, nb+"/") {
			return true
		}
	}
	return false
}

func isAtOrInsideRootPath(dir, root, home string) bool {
	return sameSnapPath(dir, root) || (!isHomeOrRootPath(root, home) && isStrictSubdirPath(dir, root))
}

// coreTerminalFolder is core-snapshot.ts coreTerminalFolder: live foreground
// cwd unless the foreground process is only in a subdirectory of the
// terminal's own non-home/non-root spawn folder (Discord: humorce). Moving
// outside the spawn folder — or out of home `~` — follows the live cwd as
// Herdr.app does (Discord: rocdeng).
func coreTerminalFolder(t *jsonx.Object, home string) string {
	if t == nil {
		return ""
	}
	spawn, _ := strAt(t, "cwd")
	live, _ := strAt(objOf(t.Val("foreground")), "cwd")
	if live == "" {
		return spawn
	}
	if spawn == "" {
		return live
	}
	if sameSnapPath(live, spawn) {
		return spawn
	}
	if !isHomeOrRootPath(spawn, home) && isStrictSubdirPath(live, spawn) {
		return spawn
	}
	return live
}

// resolveSpaceFolder is core-snapshot.ts resolveSpaceFolder.
func resolveSpaceFolder(space *jsonx.Object, terms []*jsonx.Object, home string) (folder, firstCwd string) {
	if space != nil {
		folder, _ = space.Val("folder").(string)
	}
	if len(terms) > 0 {
		firstCwd = coreTerminalFolder(terms[0], home)
	}
	if folder == "" {
		return "", firstCwd
	}
	if len(terms) == 0 || firstCwd == "" {
		return folder, firstCwd
	}

	wslPrefix, wslPosix, isWsl := splitWslUnc(folder)
	compareSpaceFolder := folder
	if isWsl && strings.HasPrefix(firstCwd, "/") {
		compareSpaceFolder = wslPosix
	}
	firstInSpaceFolder := isAtOrInsideRootPath(firstCwd, compareSpaceFolder, home)
	firstSpawn, _ := strAt(terms[0], "cwd")
	firstLive, _ := strAt(objOf(terms[0].Val("foreground")), "cwd")
	firstSubdirDrifted := firstSpawn != "" && firstLive != "" && !isHomeOrRootPath(firstSpawn, home) && isStrictSubdirPath(firstLive, firstSpawn)
	named := space != nil && jsonx.Truthy(space.Val("name"))
	keepSpaceFolder := firstInSpaceFolder ||
		isManagedWorktreePath(firstCwd) ||
		(named && !isHomeOrRootPath(compareSpaceFolder, home)) ||
		(firstSpawn != "" && !sameSnapPath(firstSpawn, compareSpaceFolder) && firstSubdirDrifted)
	if keepSpaceFolder {
		return folder, firstCwd
	}

	moved := firstCwd
	if isWsl && strings.HasPrefix(firstCwd, "/") {
		if strings.Contains(wslPrefix, `\`) {
			moved = wslPrefix + strings.ReplaceAll(firstCwd, "/", `\`)
		} else {
			moved = wslPrefix + firstCwd
		}
	}
	return moved, firstCwd
}

// winPlace is a folder of a Windows computer: a drive's or a share's.
var winPlace = lazyre.New(`^(?:[A-Za-z]:[\\/]|\\\\)`)

// placeName is core-snapshot.ts placeName: path.basename, by the folder's
// own kind of path. A Windows computer's workspace went by its whole path
// (Discord: kars).
func placeName(dir any, home string) string {
	d, _ := dir.(string)
	if d == "" {
		return ""
	}
	if d == home {
		return "~"
	}
	seps := "/"
	if winPlace.MatchString(d) {
		seps = `\/`
	}
	d = strings.TrimRight(d, seps)
	if i := strings.LastIndexAny(d, seps); i >= 0 {
		return d[i+1:]
	}
	return d
}

// termMap is a JS Map of terminals by address: first position, last value.
type termMap struct {
	order []string
	by    map[string]*jsonx.Object
}

func (m *termMap) has(a string) bool { _, ok := m.by[a]; return ok }

// parentIn is core-snapshot.ts parentIn: walks up finished intermediate
// parents in all to find the nearest live ancestor (X: @Orz_C).
func parentIn(t *jsonx.Object, live, all *termMap) string {
	if all == nil {
		all = live
	}
	addr, _ := t.Val("address").(string)
	visited := map[string]bool{addr: true}
	cur := t
	for hops := 0; hops < 16 && cur != nil; hops++ {
		p, _ := cur.Val("parent").(string)
		caddr, _ := cur.Val("address").(string)
		if p == "" || p == caddr {
			return ""
		}
		resolved := p
		if slash := strings.LastIndexByte(caddr, '/'); slash > 0 && !strings.Contains(p, "/") {
			cand := caddr[:slash+1] + p
			if live.has(cand) || all.has(cand) {
				resolved = cand
			}
		}
		if visited[resolved] {
			return ""
		}
		visited[resolved] = true
		if live.has(resolved) {
			return resolved
		}
		cur = all.by[resolved]
	}
	return ""
}

// CoreSnap is coreSnapshot's answer.
type CoreSnap struct {
	Workspaces, Tabs, Panes, Layouts []any
}

// CoreSnapshot is core-snapshot.ts coreSnapshot. sessionOf gives a pane's
// agent_session (nil: null); agentOf nil is CoreAgentOf.
func CoreSnapshot(terminals []any, layout any, sessionOf func(t *jsonx.Object, agent string) any, home string, seen map[string]bool, agentOf func(*jsonx.Object) string, wslMachines ...map[string]bool) CoreSnap {
	if agentOf == nil {
		agentOf = CoreAgentOf
	}
	allByAddr := &termMap{by: make(map[string]*jsonx.Object, len(terminals))}
	live := &termMap{by: make(map[string]*jsonx.Object, len(terminals))}
	for _, v := range terminals {
		t := objOf(v)
		if t == nil {
			continue
		}
		a, _ := t.Val("address").(string)
		if !allByAddr.has(a) {
			allByAddr.order = append(allByAddr.order, a)
		}
		allByAddr.by[a] = t
		if st, has := t.Get("state"); has && st != "live" {
			continue
		}
		if !live.has(a) {
			live.order = append(live.order, a)
		}
		live.by[a] = t
	}
	labelOf := func(t *jsonx.Object, k string) (string, bool) { return strAt(objOf(t.Val("labels")), k) }
	addrOf := func(t *jsonx.Object) string { a, _ := t.Val("address").(string); return a }

	var spaces []*jsonx.Object
	if l := objOf(layout); l != nil {
		list, _ := l.Val("spaces").([]any)
		for _, s := range list {
			if o := objOf(s); o != nil {
				spaces = append(spaces, o)
			}
		}
	}
	for _, a := range live.order {
		t := live.by[a]
		space, _ := labelOf(t, SpaceLabel)
		if space == "" {
			continue
		}
		found := false
		for _, s := range spaces {
			if s.Val("id") == space {
				found = true
				break
			}
		}
		if !found {
			o := jsonx.NewObject()
			o.Set("id", space)
			o.Set("folder", t.Val("cwd"))
			o.Set("name", nil)
			o.Set("tabs", []any{})
			spaces = append(spaces, o)
		}
	}

	tabsOf := func(s *jsonx.Object) []*jsonx.Object {
		list, _ := s.Val("tabs").([]any)
		var out []*jsonx.Object
		for _, t := range list {
			if o := objOf(t); o != nil {
				out = append(out, o)
			}
		}
		return out
	}
	laidOut := make(map[string]bool, len(live.order))
	for _, s := range spaces {
		for _, tab := range tabsOf(s) {
			for _, a := range terminalsIn(tab.Val("root"), nil) {
				laidOut[a] = true
			}
		}
	}
	// A pane someone named in Herdr.app goes by that name, as in Herdr.app
	// and its notifications: label, as the old herdr's pane rename gives it
	// (X: @Orz_C).
	paneNames := map[string]string{}
	for _, s := range spaces {
		for _, tab := range tabsOf(s) {
			paneNamesIn(tab.Val("root"), paneNames)
		}
	}
	helpers := map[string][]string{}
	for _, a := range live.order {
		t := live.by[a]
		if sp, _ := labelOf(t, SpaceLabel); laidOut[addrOf(t)] || sp != "" {
			continue
		}
		if parent := parentIn(t, live, allByAddr); parent != "" {
			helpers[parent] = append(helpers[parent], addrOf(t))
		}
	}
	withHelpers := func(addresses []string) []string {
		out := append([]string(nil), addresses...)
		for i := 0; i < len(out); i++ {
			for _, h := range helpers[out[i]] {
				if firstIndex(out, h) < 0 {
					out = append(out, h)
				}
			}
		}
		return out
	}

	snap := CoreSnap{Workspaces: []any{}, Tabs: []any{}, Panes: []any{}, Layouts: []any{}}
	placed := make(map[string]bool, len(live.order))
	type pendingParent struct {
		pane   *jsonx.Object
		parent string
	}
	var pendingParents []pendingParent
	type stab struct {
		id        string
		name      any
		addresses []string
	}
	for _, space := range spaces {
		spaceID := jsonx.ToString(space.Val("id"))
		wsID := CorePrefix + spaceID
		var spaceTabs []*stab
		for _, tab := range tabsOf(space) {
			spaceTabs = append(spaceTabs, &stab{id: jsonx.ToString(tab.Val("id")), name: tab.Val("name"), addresses: terminalsIn(tab.Val("root"), nil)})
		}
		for _, a := range live.order {
			t := live.by[a]
			if sp, ok := labelOf(t, SpaceLabel); !ok || sp != spaceID || space.Val("id") != any(spaceID) {
				continue
			}
			inTab := false
			for _, tab := range spaceTabs {
				if firstIndex(tab.addresses, a) >= 0 {
					inTab = true
					break
				}
			}
			if inTab {
				continue
			}
			tabID, hasTab := labelOf(t, TabLabel)
			var tab *stab
			if tabID != "" {
				for _, x := range spaceTabs {
					if x.id == tabID {
						tab = x
						break
					}
				}
			}
			if tab != nil {
				tab.addresses = append(tab.addresses, a)
			} else {
				id := tabID
				if !hasTab {
					id = "new-" + a
				}
				spaceTabs = append(spaceTabs, &stab{id: id, addresses: []string{a}})
			}
		}

		var wsStatuses []string
		wsPanes := 0
		var wsTerms []*jsonx.Object
		// The machines its terminals run on ("" for this one).
		machines := map[string]bool{}
		machine := ""
		for i, tab := range spaceTabs {
			tabID := CorePrefix + tab.id
			var statuses, tabPanes []string
			for _, address := range withHelpers(tab.addresses) {
				t := live.by[address]
				if t == nil || placed[address] {
					continue
				}
				placed[address] = true
				wsTerms = append(wsTerms, t)
				m := ""
				if k := strings.IndexByte(address, '/'); k > 0 {
					m = address[:k]
				}
				// A WSL distro is a machine to hc, but its folders are this
				// computer's (\\wsl.localhost): the dock, browser, Changes and
				// commits work on it as here (Discord: Ray).
				for _, w := range wslMachines {
					if w[m] {
						m = ""
					}
				}
				if !machines[m] {
					machines[m] = true
					machine = m
				}
				agent := agentOf(t)
				status := CoreStatusOf(t, agent, seen[address])
				var cwd any
				if c, _ := strAt(objOf(t.Val("foreground")), "cwd"); c != "" {
					cwd = c
				} else if jsonx.Truthy(t.Val("cwd")) {
					cwd = t.Val("cwd")
				}
				title := ""
				if tv := t.Val("title"); tv != nil {
					title = jsonx.ToString(tv)
				}
				paneID := CorePrefix + address
				parent := parentIn(t, live, allByAddr)
				p := jsonx.NewRecord(15)
				p.Set("pane_id", paneID)
				p.Set("terminal_id", address)
				p.Set("workspace_id", wsID)
				p.Set("tab_id", tabID)
				p.Set("focused", false)
				p.Set("cwd", cwd)
				p.Set("foreground_cwd", cwd)
				if agent != "" {
					p.Set("agent", agent)
				} else {
					p.Set("agent", nil)
				}
				if tv := t.Val("title"); tv != nil {
					p.Set("terminal_title", tv)
				} else {
					p.Set("terminal_title", "")
				}
				p.Set("terminal_title_stripped", stripTitleMarks(title))
				if name, ok := paneNames[address]; ok {
					p.Set("label", name)
				}
				p.Set("agent_status", status)
				if status == "blocked" {
					if k, _ := strAt(objOf(t.Val("status")), "kind"); k == "ask" {
						p.Set("blocked_kind", "ask")
					} else {
						p.Set("blocked_kind", "approve")
					}
					if objOf(t.Val("status")).Val("screen") == true {
						p.Set("screen_ask", true)
					}
				}
				var sess any
				if sessionOf != nil {
					sess = sessionOf(t, agent)
				}
				p.Set("agent_session", sess)
				if parent != "" {
					if placed[parent] {
						p.Set("parent_pane_id", CorePrefix+parent)
					} else {
						pendingParents = append(pendingParents, pendingParent{pane: p, parent: parent})
					}
				}
				snap.Panes = append(snap.Panes, p)
				statuses = append(statuses, status)
				tabPanes = append(tabPanes, paneID)
			}
			if len(tabPanes) == 0 {
				continue
			}
			wsStatuses = append(wsStatuses, statuses...)
			wsPanes += len(tabPanes)
			to := jsonx.NewRecord(7)
			to.Set("tab_id", tabID)
			to.Set("workspace_id", wsID)
			to.Set("number", float64(i+1))
			if tab.name != nil {
				to.Set("label", tab.name)
			} else {
				to.Set("label", "")
			}
			to.Set("focused", false)
			to.Set("pane_count", float64(len(tabPanes)))
			to.Set("agent_status", mostUrgent(statuses))
			snap.Tabs = append(snap.Tabs, to)
			lo := jsonx.NewRecord(6)
			lo.Set("workspace_id", wsID)
			lo.Set("tab_id", tabID)
			lo.Set("zoomed", false)
			lo.Set("focused_pane_id", tabPanes[0])
			lp := make([]any, 0, len(tabPanes))
			for k, id := range tabPanes {
				t := live.by[strings.TrimPrefix(id, CorePrefix)]
				w, h := any(float64(80)), any(float64(24))
				if t != nil {
					if v := t.Val("cols"); v != nil {
						w = v
					}
					if v := t.Val("rows"); v != nil {
						h = v
					}
				}
				rect := jsonx.NewRecord(4)
				rect.Set("x", float64(0))
				rect.Set("y", float64(0))
				rect.Set("width", w)
				rect.Set("height", h)
				e := jsonx.NewRecord(3)
				e.Set("pane_id", id)
				e.Set("focused", k == 0)
				e.Set("rect", rect)
				lp = append(lp, e)
			}
			lo.Set("panes", lp)
			lo.Set("splits", []any{})
			snap.Layouts = append(snap.Layouts, lo)
		}
		if wsPanes == 0 && !keptEmpty(space) {
			continue
		}
		folder, firstCwd := resolveSpaceFolder(space, wsTerms, home)
		label := space.Val("name")
		if !jsonx.Truthy(label) {
			dir := folder
			if dir == "" {
				dir = firstCwd
			}
			label = placeName(dir, home)
		}
		tabCount := 0
		for _, t := range snap.Tabs {
			if t.(*jsonx.Object).Val("workspace_id") == wsID {
				tabCount++
			}
		}
		w := jsonx.NewRecord(9)
		w.Set("workspace_id", wsID)
		w.Set("number", float64(len(snap.Workspaces)+1))
		w.Set("label", label)
		w.Set("focused", false)
		w.Set("pane_count", float64(wsPanes))
		w.Set("tab_count", float64(tabCount))
		w.Set("agent_status", mostUrgent(wsStatuses))
		if folder != "" {
			w.Set("folder", folder)
		}
		// The other machine (`hc machine`) the workspace is on, all of it,
		// for the lists to tell it from this computer's; absent for this
		// computer's.
		if len(machines) == 1 && machine != "" {
			w.Set("machine", machine)
		} else if m, _ := keptMachine(space); wsPanes == 0 && m != "" {
			w.Set("machine", m)
		}
		snap.Workspaces = append(snap.Workspaces, w)
	}
	// Emit parent_pane_id for children placed before their parent tab/space (X: @Orz_C).
	for _, pp := range pendingParents {
		if placed[pp.parent] {
			pp.pane.Set("parent_pane_id", CorePrefix+pp.parent)
		}
	}
	return snap
}

// Object is the snapshot as an object, after `version` (HerdrCoreSource
// snapshot: { version: 'herdr-core', ...coreSnapshot() }).
func (c CoreSnap) Object() *jsonx.Object {
	o := jsonx.NewRecord(5)
	o.Set("version", "herdr-core")
	o.Set("workspaces", c.Workspaces)
	o.Set("tabs", c.Tabs)
	o.Set("panes", c.Panes)
	o.Set("layouts", c.Layouts)
	return o
}

// MergeSnapshots is core-snapshot.ts mergeSnapshots; core is a
// HerdrCoreSource snapshot (with its version), either may be nil.
func MergeSnapshots(old, core *jsonx.Object) *jsonx.Object {
	if core == nil {
		if old == nil {
			return jsonx.NewObject()
		}
		return old
	}
	if old == nil {
		o := jsonx.NewObject()
		o.Set("version", "herdr-core")
		for _, k := range core.Keys() {
			o.Set(k, core.Val(k))
		}
		return o
	}
	out := old.Clone()
	for _, k := range []string{"workspaces", "tabs", "panes", "layouts"} {
		a, _ := old.Val(k).([]any)
		b, _ := core.Val(k).([]any)
		out.Set(k, append(append([]any{}, a...), b...))
	}
	return out
}

// SeenTerminals is core-source.ts seenTerminals: view.json's attention
// entries with seen === true.
func SeenTerminals(view any) map[string]bool {
	out := map[string]bool{}
	att := objOf(val(objOf(view), "attention"))
	if att == nil {
		return out
	}
	for _, k := range att.Keys() {
		if a := objOf(att.Val(k)); a != nil && a.Val("seen") == true {
			out[k] = true
		}
	}
	return out
}
