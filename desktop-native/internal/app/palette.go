package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/sidecar"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The command palette (Cmd+F) is CommandPalette.tsx over cmdk 1.1.1 and
// the ui/command.tsx skin: the registry it lists is palette_gen.go,
// generated from useCommandPaletteItems.ts.

type paletteNavItem struct {
	id, labelKey, label string // label is the English fallback
	keywords            []string
	icon                *ui.SVG
	tr                  string   // the label in the current language (palLocalize)
	kw                  []string // keywords + tr: what cmdk filters on
}

type paletteActionItem struct {
	id, labelKey, label string
	keywords            []string
	icon                *ui.SVG
	win98               bool // listed only under a retro theme (palRetro)
	needsWs             bool // listed only over a chat with a workspace
	needsThread         bool // listed only over an open thread
	tr                  string
	kw                  []string
}

type paletteToggleItem struct {
	id, labelKey, label string
	keywords            []string
	icon                *ui.SVG
	path                string            // the settings path, as "chat.streamResponse"
	cycle               []string          // the values a cycle toggle steps through; nil = boolean
	cycleLabels         map[string]string // a cycle value's English label
	cycleKeys           map[string]string // a cycle value's i18n key
	tr                  string
	kw                  []string
	cycleTr             map[string]string // a cycle value's label in the current language
}

type paletteDeepItem struct {
	id, labelKey, label           string
	keywords                      []string
	tab, anchor, tabKey, tabLabel string
	tr, tabTr                     string
	kw                            []string // keywords + tr + tabTr
}

// Geometry (CSS px at the compact density, from the Electron DOM).
const (
	palWidth      = 640
	palRadius     = 13    // rounded-2xl
	palInputH     = 39    // h-12
	palListMax    = 360   // max-h-[360px]
	palGroupPad   = 3.25  // p-1
	palItemH      = 26    // py-1.5 + text-sm
	palItemGap    = 1.625 // mb-0.5
	palThreadH    = 39
	palFooterPadY = 6.5
	palFooterPadX = 9.75
	palKbdH       = 17.3
	palFocusDelay = 50 * time.Millisecond
	palDebounce   = 300 * time.Millisecond
	palRecentMax  = 6
)

type palKind int

const (
	palRecent palKind = iota
	palAction
	palToggle
	palDeep
	palNav
	palThread
	palFileRow
	palPlugin
	palAgent   // palette_agents.go
	palSetting // palette_settings.go
)

type palThreadResult struct {
	id, title, snippet string
	matches            int
	at                 time.Time // last updated
	project            string    // threadProject, filled in when the row is built

	msg  string // the message the snippet is from; "" when only the title matched
	said bool   // that message holds the query as it was typed
}

// palRow is one cmdk item.
type palRow struct {
	value  string
	kind   palKind
	recent string
	act    *paletteActionItem
	tog    *paletteToggleItem
	deep   *paletteDeepItem
	nav    *paletteNavItem
	thread *palThreadResult
	file   *palFile
	plug   *api.TkPluginCommand
	agent  *palAgentHit
	hit    *settingsHit
}

type palGroup struct {
	heading string
	rows    []palRow
}

// paletteState is the palette's state on App.
type paletteState struct {
	snippets   palSnippetCache
	open, was  bool
	openedAt   time.Time
	focused    bool
	query      string
	prevQuery  string
	sel        string // the selected item's value
	touched    bool   // sel was picked by hand: rows arriving above leave it
	scroll     bool   // scroll the selection into view this frame
	order      []string
	groupOf    map[string]int
	rows       map[string]palRow
	recent     []string
	ptrX, ptrY float32
	ptrKnown   bool
	ptrMoved   bool
	ptrSettled bool   // the panel was settled last frame too
	pending    string // the query waiting out the debounce
	pendingAt  time.Time
	debounced  string
	seq        int
	cancel     context.CancelFunc
	results    []palThreadResult
	// recentThreads backs the empty palette's thread rows (ux6_palrecent.go).
	recentThreads []palThreadResult
	searching     bool
	searchFailed  bool // ux_palfail.go: the conversation search errored
	lastHovered   string
	agentAsk      palAgentAsk // palette_agents.go
	set           palSettings // palette_settings.go

	// The project files group (palette_files.go).
	files     []api.PalFileNode
	filesPath string // the workspace's folder
	filesKey  string // the workspace (and hidden-files flag) files is for
	fileHits  []palFile

	// groups is paletteGroups' answer for groupsKey; gen bumps whenever
	// an input outside the key changes (results, recents, files).
	gen       int
	groups    []palGroup
	groupsKey palGroupsKey
}

// palGroupsKey is everything paletteGroups reads.
type palGroupsKey struct {
	query, lang, current  string
	gen, agents, settings int
	loaded, retro         bool
}

type (
	palFadeKey  struct{}
	palRowBgKey struct{}
	palXKey     struct{}
)

// openPalette is Layout's setSearchOpen(true): opening an open palette
// does nothing.
func (a *App) openPalette() {
	if a.pal.open {
		return
	}
	a.pal.open = true
	a.pal.gen++ // the recent threads may have changed since (ux6_palrecent.go)
	a.tkPluginsLoad()
}

func (a *App) closePalette() {
	s := &a.pal
	s.open = false
	s.query, s.prevQuery, s.sel = "", "", ""
	s.pending, s.debounced = "", ""
	s.results, s.searching, s.touched = nil, false, false
	s.agentAsk = palAgentAsk{}
	s.seq++
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
}

// ---- recent queries (commandPaletteSearch.ts) ----

func recentPath() string {
	dir := sidecar.DataDir()
	if dir == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(d, "alma")
	}
	return filepath.Join(dir, "native-palette-recent.json")
}

func loadRecentQueries() []string {
	p := recentPath()
	if p == "" {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var raw []any
	if json.Unmarshal(b, &raw) != nil {
		return nil
	}
	var out []string
	for _, v := range raw {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	if len(out) > palRecentMax {
		out = out[:palRecentMax]
	}
	return out
}

func saveRecentQueries(qs []string) []string {
	if p := recentPath(); p != "" {
		if b, err := json.Marshal(qs); err == nil {
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, b, 0o644)
		}
	}
	return qs
}

// rememberQuery records a query the user acted on; case-insensitive
// duplicates move to the top.
func rememberQuery(query string) []string {
	q := strings.TrimSpace(query)
	if len([]rune(q)) < 2 {
		return loadRecentQueries()
	}
	out := []string{q}
	for _, r := range loadRecentQueries() {
		if strings.ToLower(r) != strings.ToLower(q) {
			out = append(out, r)
		}
	}
	if len(out) > palRecentMax {
		out = out[:palRecentMax]
	}
	return saveRecentQueries(out)
}

func forgetQuery(query string) []string {
	var out []string
	for _, r := range loadRecentQueries() {
		if r != query {
			out = append(out, r)
		}
	}
	return saveRecentQueries(out)
}

// ---- filtering ----

// palMatch is the palette's cmdk filter: thread and file results always
// pass; the rest match when every whitespace term of the search is in
// value + keywords.
func palMatch(value string, keywords []string, search string) bool {
	if search == "" || strings.HasPrefix(value, "thread:") || strings.HasPrefix(value, "file:") {
		return true
	}
	hay := strings.ToLower(value + " " + strings.Join(keywords, " "))
	if len(keywords) == 0 {
		hay = strings.ToLower(value)
	}
	for _, t := range strings.Fields(strings.ToLower(search)) {
		if !strings.Contains(hay, t) {
			return false
		}
	}
	return true
}

// ---- settings ----

// paletteDefaults are defaultSettings (settingsApiService.ts) at the
// toggles' paths: the renderer merges them over what the server stored.
var paletteDefaults = map[string]any{
	"general.theme":               "system",
	"chat.streamResponse":         true,
	"chat.showTokenUsage":         true,
	"chat.enableMarkdown":         true,
	"chat.infographicEnabled":     true,
	"chat.showNewChatSuggestions": false,
	"chat.soundEffects.enabled":   false,
	"ui.showLineNumbers":          false,
	"ui.wordWrap":                 true,
	"ui.useSystemCaret":           false,
	"advanced.debugMode":          false,
	"memory.enabled":              true,
	"whisper.enabled":             false,
}

func (a *App) settingAt(path string) any {
	var cur any = a.settingsTree
	rest, more := path, true
	if a.settingsTree == nil && a.launchUI != nil && strings.HasPrefix(path, "ui.") {
		cur, rest = a.launchUI, path[len("ui."):] // uiLocal
	} else if a.settingsTree == nil && a.launchTree != nil && strings.HasPrefix(path, "keybindings") {
		cur = a.launchTree // this computer's keys, a client-only one's too
	}
	// strings.Cut, not Split: this is read many times a frame.
	for more {
		var k string
		k, rest, more = strings.Cut(rest, ".")
		m, ok := cur.(map[string]any)
		if !ok {
			return paletteDefaults[path]
		}
		cur = m[k]
	}
	if cur == nil {
		return paletteDefaults[path]
	}
	return cur
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return x != ""
	}
	return true
}

// nestedUpdate is buildNestedUpdate: the patch that sets path to v,
// carrying each level's other fields.
func nestedUpdate(tree map[string]any, keys []string, v any) map[string]any {
	out := map[string]any{}
	if len(keys) == 1 {
		out[keys[0]] = v
		return out
	}
	sub, _ := tree[keys[0]].(map[string]any)
	merged := map[string]any{}
	for k, x := range sub {
		merged[k] = x
	}
	for k, x := range nestedUpdate(sub, keys[1:], v) {
		merged[k] = x
	}
	out[keys[0]] = merged
	return out
}

func (a *App) paletteToggle(it *paletteToggleItem) {
	tree := a.localTree()
	if tree == nil {
		return
	}
	inline := a.pal.set.borrowed && a.sw.local != nil // palette_settings.go
	cur := a.settingAt(it.path)
	if inline && it.cycle == nil {
		cur = a.sw.on(it.path)
	}
	var v any
	if it.cycle != nil {
		s, _ := cur.(string)
		i := -1
		for j, c := range it.cycle {
			if c == s {
				i = j
			}
		}
		v = it.cycle[(i+1)%len(it.cycle)]
	} else {
		v = !truthy(cur)
	}
	if inline {
		if sv, ok := v.(string); ok && it.path == "general.theme" {
			a.palPutTheme(sv)
		} else { // written with whatever else changed (palSettingsSave)
			a.sw.set(it.path, v)
		}
		return
	}
	patch := nestedUpdate(tree, strings.Split(it.path, "."), v)
	for k, x := range patch {
		a.localTreeSet(k, x)
	}
	if it.path == "general.theme" {
		a.themeSetting, _ = v.(string)
	}
	write := a.settingsWrite(patch)
	if write == nil {
		return
	}
	go func() {
		if err := write(); err != nil {
			a.update(func() { a.showError(err.Error()) })
		}
	}()
}

// ---- thread search ----

// paletteSearch is the hook's debounced thread search: 2+ characters,
// 300ms after the last keystroke; results stay until the next answer.
func (a *App) paletteSearch(c *ui.Context) {
	s := &a.pal
	trimmed := strings.TrimSpace(s.query)
	if s.query != s.prevQuery {
		if len([]rune(trimmed)) < 2 {
			s.pending = ""
			a.paletteFetch("")
		} else {
			s.pending, s.pendingAt = trimmed, c.Now().Add(palDebounce)
		}
	}
	if s.pending == "" {
		return
	}
	if left := s.pendingAt.Sub(c.Now()); left > 0 {
		c.After(left)
		return
	}
	q := s.pending
	s.pending = ""
	if q != s.debounced {
		a.paletteFetch(q)
	}
}

func (a *App) paletteFetch(q string) {
	s := &a.pal
	if q == s.debounced && q == "" {
		return
	}
	s.debounced = q
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.seq++
	id := s.seq
	base := a.ctx
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithCancel(base)
	s.cancel = cancel
	a.palAskAgents(ctx, q, id)
	if q == "" {
		s.results, s.searching, s.searchFailed = nil, false, false
		s.gen++
		return
	}
	cl := a.client
	if cl == nil {
		return
	}
	s.searching = true
	go func() {
		res, err := cl.SearchThreads(ctx, q)
		a.update(func() {
			if a.pal.seq != id {
				return
			}
			if err == nil {
				out := make([]palThreadResult, 0, len(res))
				for i := range res {
					r := &res[i]
					row := palThreadResult{id: r.ID, title: a.persTitle(r.ID, r.Title), matches: r.MatchCount, at: sbParseTime(r.UpdatedAt)}
					row.snippet, row.msg, row.said = palFound(r, q)
					out = append(out, row)
				}
				a.pal.results, a.pal.searchFailed = out, false
			} else if ctx.Err() == nil {
				a.pal.results, a.pal.searchFailed = nil, true
			}
			a.pal.searching = false
			a.pal.gen++
		})
	}()
}

// palFound is what a result's row shows and the message it is from: ±40
// characters around the first message holding the query as typed (said),
// else the server's best match, whose words can stand apart, else (the
// title matched) the first message's first 120 and no message.
func palFound(r *api.ThreadSearchResult, query string) (snippet, msg string, said bool) {
	if len(r.Messages) == 0 {
		return "", "", false
	}
	needle := []rune(strings.ToLower(query))
	for i := range r.Messages {
		text := []rune(messageText(&r.Messages[i]))
		if len(text) == 0 {
			continue
		}
		lower := []rune(strings.ToLower(string(text)))
		if len(lower) != len(text) {
			lower = text
		}
		idx := runeIndex(lower, needle)
		if idx < 0 {
			continue
		}
		start := max(0, idx-40)
		end := min(len(text), idx+len(needle)+40)
		out := string(text[start:end])
		if start > 0 {
			out = "…" + out
		}
		if end < len(text) {
			out += "…"
		}
		return out, r.Messages[i].ID, true
	}
	for _, h := range r.Hits {
		for i := range r.Messages {
			if m := &r.Messages[i]; m.ID == h.MessageID || m.Message.ID == h.MessageID {
				return h.Snippet, m.ID, false
			}
		}
	}
	t := []rune(messageText(&r.Messages[0]))
	return string(t[:min(len(t), 120)]), "", false
}

func runeIndex(hay, needle []rune) int {
	if len(needle) == 0 {
		return 0
	}
outer:
	for i := 0; i+len(needle) <= len(hay); i++ {
		for j, r := range needle {
			if hay[i+j] != r {
				continue outer
			}
		}
		return i
	}
	return -1
}

// ---- items ----

func (a *App) paletteGroups(retro bool) []palGroup {
	s := &a.pal
	palLocalize()
	key := palGroupsKey{query: s.query, lang: palLang, current: a.current, gen: s.gen, agents: a.palAgentCount(), settings: a.palSettingsN(), loaded: a.settingsTree != nil, retro: retro}
	if s.groups != nil && key == s.groupsKey {
		return s.groups
	}
	s.groupsKey = key
	s.groups = a.paletteGroupsBuild(retro)
	if s.groups == nil {
		s.groups = []palGroup{}
	}
	a.paletteIndex()
	return s.groups
}

// paletteIndex is the cmdk item order and lookups for the cached groups.
func (a *App) paletteIndex() {
	s := &a.pal
	s.order = s.order[:0]
	s.groupOf = map[string]int{}
	s.rows = map[string]palRow{}
	for gi, g := range s.groups {
		for _, r := range g.rows {
			s.order = append(s.order, r.value)
			s.groupOf[r.value] = gi
			s.rows[r.value] = r
		}
	}
}

func (a *App) paletteGroupsBuild(retro bool) []palGroup {
	s := &a.pal
	tx := palT()
	search := s.query
	hasQuery := strings.TrimSpace(search) != ""
	showThreads := len([]rune(strings.TrimSpace(search))) >= 2
	var groups []palGroup
	add := func(heading string, rows []palRow) {
		if len(rows) > 0 {
			groups = append(groups, palGroup{heading, rows})
		}
	}
	herdrSide := a.palHerdrSide()
	agents, agentsSaid := a.palAgentRows(search) // palette_agents.go
	if herdrSide {
		add(palAgentsHeading(), agents)
	}
	if !hasQuery {
		if herdrSide {
			add(palRecentAgentsHeading(), a.palRecentAgents())
		} else {
			add(ux6RecentHeading(), a.ux6RecentRows())
		}
		var rows []palRow
		for _, q := range s.recent {
			v := "recent:" + q
			if palMatch(v, nil, search) {
				rows = append(rows, palRow{value: v, kind: palRecent, recent: q})
			}
		}
		add(tx.recent, rows)
	}
	var acts []palRow
	var actSc []int
	wsID, _ := a.palWorkspace()
	for i := range paletteActions {
		it := &paletteActions[i]
		if it.win98 && !retro || it.needsWs && wsID == "" || it.needsThread && a.current == "" && (it.id != "action:side-chat" || a.ux34Parent() == "") {
			continue
		}
		if it.id == "action:retry-turn" && a.retryTurnKind(a.current) == retryTurnNone {
			continue // nothing was cut off
		}
		if sc := palHit(it.id, it.tr, it.kw, search); sc >= 0 { // ux27_palrank.go
			acts = append(acts, palRow{value: it.id, kind: palAction, act: it})
			actSc = append(actSc, sc)
		}
	}
	add(tx.actions, palRanked(acts, actSc))
	add(palPluginsHeading(), a.palPluginRows(search)) // palette_plugins.go
	var toggles []palRow
	var setSc []int
	if a.settingsTree != nil {
		for i := range paletteToggles {
			it := &paletteToggles[i]
			if sc := palHit(it.id, it.tr, it.kw, search); sc >= 0 {
				toggles = append(toggles, palRow{value: it.id, kind: palToggle, tog: it})
				setSc = append(setSc, sc)
			}
		}
	}
	if !hasQuery {
		add(tx.quickActions, toggles)
	} else {
		rows := toggles
		named := map[string]bool{} // settings a toggle stands for
		for _, r := range toggles {
			named[palToggleAnchor[r.tog.path]] = true
		}
		for i := range paletteDeep {
			it := &paletteDeep[i]
			if at := deepAnchor(*it); at != "" && named[at] {
				continue
			}
			if sc := palHit(it.id, it.tr, it.kw, search); sc >= 0 {
				rows = append(rows, palRow{value: it.id, kind: palDeep, deep: it})
				setSc = append(setSc, sc)
			}
		}
		for i := range paletteNav {
			it := &paletteNav[i]
			v := "settings:" + it.id
			if sc := palHit(v, it.tr, it.kw, search); sc >= 0 {
				rows = append(rows, palRow{value: v, kind: palNav, nav: it})
				setSc = append(setSc, sc)
			}
		}
		more, moreSc := a.palSettingRows(search, rows) // palette_settings.go
		add(tx.settings, palRanked(append(rows, more...), append(setSc, moreSc...)))
	}
	// CommandSeparators render only with an empty search, and the files
	// and threads groups only with one, so no separator ever shows.
	s.fileHits = nil
	if len(s.files) > 0 && a.current != "" && len([]rune(strings.TrimSpace(search))) >= 2 {
		s.fileHits = palMatchFiles(s.files, strings.TrimSpace(search), 8)
	}
	if len(s.fileHits) > 0 {
		heading := tx.projectFiles
		if name := palProjectName(s.filesPath); name != "" {
			heading = strings.ReplaceAll(tx.filesIn, "{{name}}", name)
		}
		rows := make([]palRow, 0, len(s.fileHits))
		for i := range s.fileHits {
			f := &s.fileHits[i]
			rows = append(rows, palRow{value: "file:" + f.path, kind: palFileRow, file: f})
		}
		add(heading, rows)
	}
	if showThreads && len(s.results) > 0 {
		var rows []palRow
		for i := range s.results {
			r := &s.results[i]
			r.project = a.threadProject(r.id)
			rows = append(rows, palRow{value: "thread:" + r.id, kind: palThread, thread: r})
		}
		add(tx.threads, rows)
	}
	if !herdrSide {
		add(palAgentsHeading(), agents)
	}
	add(palAgentsSaidHeading(), agentsSaid)
	return groups
}

// paletteMove is cmdk's keyboard selection: no wrapping.
func (a *App) paletteMove(delta int) {
	s := &a.pal
	if len(s.order) == 0 {
		return
	}
	i := 0
	for j, v := range s.order {
		if v == s.sel {
			i = j
		}
	}
	i = max(0, min(len(s.order)-1, i+delta))
	s.sel, s.scroll, s.touched = s.order[i], true, true
}

func (a *App) paletteTo(i int) {
	s := &a.pal
	if len(s.order) == 0 {
		return
	}
	if i < 0 {
		i = len(s.order) - 1
	}
	s.sel, s.scroll, s.touched = s.order[i], true, true
}

// paletteGroupMove is Alt+arrow: the first item of the next or previous
// group.
func (a *App) paletteGroupMove(dir int) {
	s := &a.pal
	if len(s.order) == 0 {
		return
	}
	g := s.groupOf[s.sel]
	for i, v := range s.order {
		gi := s.groupOf[v]
		if dir > 0 && gi > g {
			s.sel, s.scroll, s.touched = s.order[i], true, true
			return
		}
	}
	if dir < 0 {
		// The first item of the previous group.
		target := -1
		for _, v := range s.order {
			if gi := s.groupOf[v]; gi < g {
				target = gi
			}
		}
		if target < 0 {
			return
		}
		for _, v := range s.order {
			if s.groupOf[v] == target {
				s.sel, s.scroll, s.touched = v, true, true
				return
			}
		}
	}
}

// paletteSelect runs an item's onSelect.
func (a *App) paletteSelect(r palRow, beside bool) {
	s := &a.pal
	switch r.kind {
	case palRecent:
		s.query = r.recent
	case palToggle:
		if _, anchor := palSettingAt(r); beside && anchor != "" {
			a.palSettingOpen(r)
			return
		}
		a.paletteToggle(r.tog)
	case palAction:
		rememberQuery(s.query)
		a.closePalette()
		a.paletteAction(r.act)
	case palDeep, palSetting:
		a.palSettingSelect(r, beside) // palette_settings.go
	case palNav:
		rememberQuery(s.query)
		a.closePalette()
		a.openSettingsTab(r.nav.id, "")
	case palPlugin:
		rememberQuery(s.query)
		a.closePalette()
		a.palRunPlugin(r.plug)
	case palFileRow:
		rememberQuery(s.query)
		a.closePalette()
		if palOpenProjectFile != nil {
			palOpenProjectFile(a, r.file.path)
		} else {
			// Stub: the workspace dock is the artifacts-panel area's.
			a.showToast(r.file.name + " opens in the Electron build for now")
		}
	case palAgent:
		q := s.query
		rememberQuery(q)
		a.closePalette()
		a.palOpenAgent(r.agent, q)
	case palThread:
		id := r.thread.id
		if beside && a.current != "" && id != a.current {
			rememberQuery(s.query)
			a.closePalette()
			// insertPane(..., 'right'): split view belongs to the chat
			// chrome area; it registers "open-beside".
			if fn := palOpenBeside; fn != nil {
				fn(a, id)
			} else {
				a.showToast(palT().openBeside + " opens in the Electron build for now")
			}
			return
		}
		rememberQuery(s.query)
		q := strings.TrimSpace(s.query)
		a.closePalette()
		a.navigate(id)
		a.sbReveal(id, false)      // sb_reveal.go: in Projects, the tree shows where it lives
		a.palGoTo(id, q, r.thread) // ux12_find.go
	}
}

func (a *App) openSettingsTab(tab, anchor string) {
	a.showSettings(tab, anchor)
}

func (a *App) paletteAction(it *paletteActionItem) {
	switch it.id {
	case "action:new-chat":
		a.newChat()
	case "action:check-updates":
		a.openSettingsTab("about", "")
		// The action checks, as its name says, instead of leaving the
		// button to press (after T3Code #31957).
		st, u := pageState[aboutPage](&a.sw, "about"), &aboutUpd
		if aboutUpdatesEnabled() && !st.checking && !u.downloading && u.status != "update-downloaded" {
			a.aboutCheck(st)
		}
	case "action:reset-layout":
		a.cvResetLayout()
	case "action:capture-window":
		a.palRun("open-window-capture", it.tr)
	case "action:time-clues":
		a.palRun("open-time-clues", it.tr)
	case "action:references":
		a.palRun("open-references", it.tr)
	case "action:prompt-apps":
		a.palRun("open-prompt-apps-manager", it.tr)
	case "action:find-file":
		a.ux17FilePicker()
	case "action:project-search":
		a.ux18ToggleSearch()
	case "action:regenerate-title":
		a.ux23RegenTitle(a.current) // ux23_title.go
	case "action:previous-turn":
		a.ux28StepTurn(-1) // ux28_turnnav.go
	case "action:next-turn":
		a.ux28StepTurn(1)
	case "action:retry-turn":
		a.retryTurn(a.current, time.Now())
	case "action:choose-theme":
		a.th.req = true // themePicker opens it, knowing the mode
	case "action:minesweeper":
		a.palRun("open-minesweeper", it.tr)
	case "action:quick-chat":
		a.palRun("toggle-quick-chat", it.tr)
	case "action:gallery":
		a.palRun("open-gallery", it.tr)
	case "action:live-coding":
		a.palRun("open-live-coding", it.tr)
	case "action:legion":
		a.lgOpen() // lg_page.go
	default:
		a.palRun(it.id, it.tr)
	}
}

// T3Code's palette lists its file picker and project search; these are
// native only, so not in palette_gen.go.
func init() {
	paletteActions = append(paletteActions,
		paletteActionItem{id: "action:find-file", labelKey: "settings.keybindings.filePicker.label", label: "Find file",
			keywords: []string{"file", "open", "find", "go to", "picker"}, icon: piFileCode, needsWs: true},
		paletteActionItem{id: "action:project-search", labelKey: "settings.keybindings.projectSearch.label", label: "Search in project",
			keywords: []string{"search", "grep", "find", "contents", "project", "text"}, icon: piSearch, needsWs: true},
		paletteActionItem{id: "action:regenerate-title", labelKey: "settings.keybindings.regenerateTitle.label", label: "Regenerate title",
			keywords: []string{"title", "rename", "name", "regenerate", "thread"}, icon: piSparkles, needsThread: true},
		paletteActionItem{id: "action:previous-turn", labelKey: "settings.keybindings.previousTurn.label", label: "Previous turn",
			keywords: []string{"previous", "turn", "prompt", "message", "up", "jump", "timeline"}, icon: piChevronUp, needsThread: true},
		paletteActionItem{id: "action:next-turn", labelKey: "settings.keybindings.nextTurn.label", label: "Next turn",
			keywords: []string{"next", "turn", "prompt", "message", "down", "jump", "timeline"}, icon: piChevronDown, needsThread: true},
		paletteActionItem{id: "action:retry-turn", labelKey: "settings.keybindings.retryTurn.label", label: "Retry interrupted turn",
			keywords: []string{"retry", "resend", "again", "continue", "resume", "regenerate", "interrupted", "failed", "f5"}, icon: luRotateCcw, needsThread: true},
		paletteActionItem{id: "action:choose-theme", labelKey: "settings.keybindings.themePicker.label", label: "Choose theme",
			keywords: []string{"theme", "color", "scheme", "appearance"}, icon: piPalette},
		paletteActionItem{id: "action:legion", labelKey: "legion.title", label: "Legion",
			keywords: []string{"legion", "squad", "team", "agents", "deploy", "orchestrate", "军团", "部队"}, icon: lgIFlag},
	)
}

// palOpenBeside opens a thread as a split pane right of the current one.
var palOpenBeside func(a *App, threadID string)

// ---- view ----

// commandPalette draws the palette while open. It has no exit: closing
// unmounts it.
func (a *App) commandPalette(c *ui.Context, p *theme.Palette) {
	s := &a.pal
	if !s.open {
		s.was = false
		a.palSettingsRest() // palette_settings.go
		return
	}
	defer a.palLists()()
	sPops, s.set.over = 0, false
	menu, tab := a.palMenu() != nil, a.sw.tab
	entering := !s.was
	s.was = true
	if entering {
		s.openedAt = c.Now()
		s.focused = false
		s.recent = loadRecentQueries()
		s.ptrKnown, s.ptrMoved, s.ptrSettled = false, false, false
		s.lastHovered = ""
		s.gen++
		a.palLoadFiles()
	}
	a.paletteSearch(c)
	// cmdk: the first item is selected on mount and whenever the search
	// changes; an item that went away hands the selection to the first.
	groups := a.paletteGroups(a.palRetro(p.Dark))
	first := ""
	if len(s.order) > 0 {
		first = s.order[0]
	}
	if s.query != s.prevQuery || entering {
		s.sel, s.touched = first, false
		s.prevQuery = s.query
	} else if _, ok := s.rows[s.sel]; !ok || !s.touched {
		s.sel = first // rows that came late lead when nothing was picked
	}

	ww, wh := c.Size()
	pw := min(float32(palWidth), ww*0.9)
	dark := p.Dark
	ui.Overlay(c, func() {
		root := ui.Box(c.Key("command-palette")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Modal()
		if entering {
			root.Jump(palFadeKey{}, 0)
		}
		v := root.AnimateWith(palFadeKey{}, 1, dialogDuration, twDefault)
		if v < 1 && !frPalFrostRamp {
			root.Opacity(v)
		}
		if esc := root.OverlayShortcut(0, ui.KeyEscape); esc && menu {
			a.palMenuKey(ui.TextKey{Key: ui.KeyEscape})
		} else if esc || a.ux15PaletteToggle(root) { // ⌘K toggles it (ux15_keys.go)
			a.closePalette()
		}
		// While the container is translucent it is a backdrop root: the
		// blurs see nothing under it and show their tints alone.
		settled := v >= 1
		root.Children(func() {
			back := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)
			frPalFrost(back, v, settled, 2, ui.RGBA(0, 0, 0, 0.4)) // fr_palette.go
			a.palBackdrop(back)
			a.palSettingsRead(c, p, groups)
			panel := ui.Column(c).Absolute().Left((ww-pw)/2).Top(wh*0.15).Width(pw).Radius(palRadius).Clip().
				Border(1, frPalAlpha(ui.RGBA(255, 255, 255, 0.2), v)).Shadow(0, 25, 50, -12, frPalAlpha(ui.RGBA(0, 0, 0, 0.25), v)). // fr_palette.go
				TransformOrigin(0.5, 0.5)
			if v < 1 {
				sc := .95 + .05*v
				panel.Scale(sc, sc).Translate(0, -6.5*(1-v))
			}
			// The pointer is read in the panel's own (scaled) space, so only
			// once the zoom has settled: a still pointer under a growing
			// panel is not a pointermove. The position is read from the last
			// frame's layout, so the zoom must have settled a frame ago.
			if x, y, over := panel.PointerPosition(); over && settled && s.ptrSettled {
				s.ptrMoved = s.ptrKnown && (x != s.ptrX || y != s.ptrY)
				s.ptrX, s.ptrY, s.ptrKnown = x, y, true
			} else {
				s.ptrMoved, s.ptrKnown = false, false
			}
			s.ptrSettled = settled
			tint := ui.RGBA(255, 255, 255, 0.7)
			if dark {
				tint = ui.Hex("#171717").Alpha(0.7)
			}
			frPalFrost(panel, v, settled, 24, tint) // fr_palette.go
			panel.Children(func() {
				frPalContent(ui.Column(c), v).Width(pw - 2).Radius(radiusMd).Background(p.Popover).Clip().TextColor(p.PopoverForeground).Children(func() {
					a.paletteInput(c, p)
					a.paletteList(c, p, groups)
					a.paletteFooter(c, p)
				})
			})
		})
	})
	s.scroll = false
	a.palPops(c)
	a.palSettingsSave(c, tab)
}

func (a *App) paletteInput(c *ui.Context, p *theme.Palette) {
	s := &a.pal
	ui.Row(c).Height(palInputH+1).Padding(0, 9.75).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		ui.Icon(c, piSearch).Size(iconSize, iconSize).TextColor(p.PopoverForeground).Opacity(0.5).Margin(0, 6.5, 0, 0).Shrink(0)
		in := ui.TextInputBase(c, &s.query).PlainSelection().Placeholder(palT().placeholder).PlaceholderColor(p.MutedForeground).
			TextColor(p.PopoverForeground).FontSize(textBody).LineHeight(1.5).Grow(1).Height(palInputH).
			Padding(0).Background(ui.Transparent).BorderWidth(0)
		// Chromium draws this h-12 py-3 input's text 1 DIP below its centred line box
		// (ref ink rows 278–302 @2x vs 276–300); same outer 39.
		in.Padding(2, 0, 0, 0)
		// The input takes focus 50ms after the palette mounts.
		if !s.focused {
			if left := palFocusDelay - c.Now().Sub(s.openedAt); left > 0 {
				c.After(left)
			} else {
				in.Focus()
				s.focused = true
			}
		} else if s.set.refocus {
			in.Focus()
		}
		s.set.refocus = false
		in.OnTextKey(func(k ui.TextKey) bool {
			ctrl := k.Mods == ui.Ctrl
			if a.palMenuKey(k) {
				return true
			}
			switch {
			case k.Key == ui.KeyEscape:
				a.closePalette()
			case k.Key == ui.KeyDown && k.Mods == ui.Super:
				a.paletteTo(-1)
			case k.Key == ui.KeyUp && k.Mods == ui.Super:
				a.paletteTo(0)
			case k.Key == ui.KeyDown && k.Mods == ui.Alt:
				a.paletteGroupMove(1)
			case k.Key == ui.KeyUp && k.Mods == ui.Alt:
				a.paletteGroupMove(-1)
			case k.Key == ui.KeyDown && k.Mods == 0, ctrl && (k.Key == ui.KeyN || k.Key == ui.KeyJ):
				a.paletteMove(1)
			case k.Key == ui.KeyUp && k.Mods == 0, ctrl && (k.Key == ui.KeyP || k.Key == ui.KeyK):
				a.paletteMove(-1)
			case k.Key == ui.KeyHome && k.Mods == 0:
				a.paletteTo(0)
			case k.Key == ui.KeyEnd && k.Mods == 0:
				a.paletteTo(-1)
			case k.Key == ui.KeyEnter && k.Mods == ui.Cmd, ctrl && k.Key == ui.KeyM, k.Key == ui.KeyEnter && k.Mods == 0:
				if r, ok := s.rows[s.sel]; ok {
					a.paletteSelect(r, k.Key == ui.KeyEnter && k.Mods == ui.Cmd)
				}
			default:
				return false
			}
			return true
		})
	})
}

func (a *App) paletteList(c *ui.Context, p *theme.Palette, groups []palGroup) {
	s := &a.pal
	selBg := p.Primary.Alpha(0.15)
	if p.Dark {
		selBg = p.Primary.Alpha(0.25)
	}
	ui.Scroll(c.Key("palette-list")).MaxHeight(palListMax).Children(func() {
		if len(s.order) == 0 {
			// CommandEmpty: py-8 px-4 text-center text-sm.
			ui.Row(c).Padding(26, 13).Justify(ui.Center).AlignItems(ui.Center).Gap(6.5).Children(func() {
				if s.searching || s.agentAsk.left > 0 {
					ui.Spinner(c).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
					ui.Text(c, palT().searching).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				} else if s.searchFailed {
					ui.Text(c, palT().searchFailed).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive)
				} else {
					ui.Text(c, palT().noResults).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				}
			})
			return
		}
		defer a.palFailNote(c, p) // ux_palfail.go
		for gi, g := range groups {
			ui.Column(c.Key(g.heading)).Padding(palGroupPad).TextColor(p.Foreground).Children(func() {
				head := ui.Text(c, g.heading).FontSize(textXs).LineHeight(lhXs).FontWeight(500).
					TextColor(p.MutedForeground).Padding(4.875, 6.5)
				for i, r := range g.rows {
					selected := r.value == s.sel
					if selected && s.scroll {
						if i == 0 {
							head.ScrollIntoView()
						}
					}
					a.paletteRow(c, p, r, selected, selBg, i == len(g.rows)-1, i != 0)
				}
				_ = gi
			})
		}
	})
}

func (a *App) paletteRow(c *ui.Context, p *theme.Palette, r palRow, selected bool, selBg ui.Color, last, scrollSelf bool) {
	s := &a.pal
	h := float32(palItemH)
	if r.kind == palThread && r.thread.snippet != "" || r.kind == palAgent && r.agent.sub != "" {
		h = palThreadH
	} else if s.query != "" && (r.kind == palToggle || r.kind == palDeep || r.kind == palNav || r.kind == palSetting) {
		h = palSetH // palette_settings.go
	}
	row := ui.Row(c.Key(r.value)).Height(h).Padding(0, 6.5).Gap(6.5).AlignItems(ui.Center).Radius(radiusSm)
	if !last {
		row.Margin(0, 0, palItemGap, 0)
	}
	hovered := row.Hovered()
	// cmdk selects on pointermove, not on a list scrolling under a still
	// pointer.
	if hovered && s.ptrMoved && !selected {
		s.sel, s.touched, selected = r.value, true, true
	}
	if selected {
		row.Background(selBg)
		if s.scroll && scrollSelf {
			row.ScrollIntoView()
		}
	}
	row.Transition(colorFade(hoverDuration))
	clicked := row.Clicked()
	muted := p.MutedForeground
	label := func(text string) {
		ui.Text(c, text).Grow(1).Shrink(1).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).
			TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
	}
	chevron := func() {
		ui.Icon(c, piChevronRight).Size(11.375, 11.375).TextColor(muted.Alpha(0.5)).Shrink(0)
	}
	besideClicked := false
	row.Children(func() {
		switch r.kind {
		case palRecent:
			ui.Icon(c, piHistory).Size(iconSize, iconSize).TextColor(muted).Shrink(0)
			label(r.recent)
			b := ghostIcon{w: 19.5, radius: radiusMd, icon: 11.375, fg: muted, hoverBg: p.Muted.Alpha(0.5)}.
				build(c, p, piX, palT().removeRecent)
			reveal(b, hovered || selected)
			if b.Clicked() {
				besideClicked = true
				s.recent = forgetQuery(r.recent)
				s.gen++
			}
		case palAction:
			ui.Icon(c, r.act.icon).Size(iconSize, iconSize).TextColor(muted).Shrink(0)
			label(r.act.tr)
			if id := palKeyOf[r.act.id]; id != "" {
				a.kbKeycap(c, p, id) // ux20_keylabel.go
			}
			chevron()
		case palToggle:
			it := r.tog
			ui.Icon(c, it.icon).Size(iconSize, iconSize).TextColor(muted).Shrink(0)
			label(it.tr)
			if id := palKeyOf[it.path]; id != "" {
				a.kbKeycap(c, p, id)
			}
			cur := a.settingAt(it.path)
			if a.sw.local != nil && s.set.borrowed && it.cycle == nil {
				cur = a.sw.on(it.path)
			}
			switch {
			case it.cycle != nil && s.query != "": // the cards below say it (palThemeCards)
			case it.cycle != nil:
				sv, _ := cur.(string)
				l := sv
				if x, ok := it.cycleTr[sv]; ok {
					l = x
				}
				if _, ok := cur.(string); !ok {
					l = ""
				}
				palWord(c, p, l, true)
			default:
				sWords = true
				hit := sSwitch(c.Key("switch"), p, it.tr, truthy(cur))
				sWords = false
				if hit {
					besideClicked = true
					a.paletteToggle(it)
				}
			}
		case palDeep:
			besideClicked = a.palSettingRow(c, p, r, r.deep.tr) // palette_settings.go
		case palSetting:
			besideClicked = a.palSettingRow(c, p, r, r.hit.title)
		case palNav:
			ui.Icon(c, r.nav.icon).Size(iconSize, iconSize).TextColor(muted).Shrink(0)
			label(r.nav.tr)
			if id := palKeyOf[r.nav.id]; id != "" {
				a.kbKeycap(c, p, id)
			}
			chevron()
		case palPlugin:
			a.palPluginRow(c, p, r.plug, label)
		case palFileRow:
			f := r.file
			ui.Icon(c, piFileText).Size(iconSize, iconSize).TextColor(muted).Shrink(0)
			ui.Text(c, f.name).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).
				MaxLines(1).Ellipsis("…").Shrink(0).MaxWidthPercent(60)
			ui.Text(c, f.dir).Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).FontSize(textXs).LineHeight(lhXs).
				TextColor(muted.Alpha(0.7)).MaxLines(1).Ellipsis("…")
		case palAgent:
			a.palAgentRowView(c, p, r.agent, selected)
		case palThread:
			t := r.thread
			ui.Icon(c, piMessageSquare).Size(iconSize, iconSize).TextColor(muted).Shrink(0)
			ui.Column(c).Grow(1).Shrink(1).Children(func() {
				ui.Text(c, t.title).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
				if t.snippet != "" {
					a.palSnippet(c, p, t.snippet, strings.TrimSpace(s.query)) // palette_agents.go
				}
			})
			palFrom(c, p, t.project)
			if t.matches > 0 {
				ui.Textf(c, "%d matches", t.matches).FontSize(10).LineHeight(1.0 / 0.7).TextColor(muted.Alpha(0.6)).Shrink(0)
			}
			palAgo(c, p, t.at)
			if a.current != "" && t.id != a.current {
				b := ghostIcon{w: 19.5, radius: radiusMd, icon: 11.375, fg: muted, hoverBg: p.Muted.Alpha(0.5)}.
					build(c, p, piColumns2, palT().openBeside)
				reveal(b, hovered || selected)
				if b.Clicked() {
					besideClicked = true
					a.paletteSelect(r, true)
				}
			}
		}
	})
	s.set.over = s.set.over || besideClicked || row.Hovered()
	a.palSettingBelow(c, p, r)
	if clicked && !besideClicked && a.pal.open {
		a.paletteSelect(r, false)
	}
}

// frosted is a backdrop-blur under a translucent background: the blur,
// then the tint over it, both under the element's children.
type frosted struct {
	blur glass.Blur
	tint ui.Color
}

func (f frosted) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	f.blur.PaintMaterial(p, box, radii)
	p.Fill(box, f.tint, radii[0])
}

// frost gives e bg-*/N backdrop-blur-*: the tint alone while an ancestor
// is translucent (a backdrop root, where Chrome's blur sees nothing).
func frost(e ui.Element, blur bool, radius float32, tint ui.Color) {
	tint = lightScrim(tint)
	if blur {
		e.Material(frosted{glass.Blur{Radius: radius}, tint})
	} else {
		e.Background(tint)
	}
}

// reveal is opacity-0 group-hover:opacity-100
// group-data-[selected=true]:opacity-100 with transition-opacity.
func reveal(b ui.Element, show bool) {
	o := float32(0)
	if show {
		o = 1
	}
	if o = fadeValue(b, palXKey{}, o, hoverDuration); o < 1 {
		b.Opacity(o)
	}
}

// oneLine is truncate's single line: CSS collapses the newlines.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// paletteFooter is the hint strip.
func (a *App) paletteFooter(c *ui.Context, p *theme.Palette) {
	s := &a.pal
	tx := palT()
	edge := ui.RGBA(0, 0, 0, 0.05)
	if p.Dark {
		edge = ui.RGBA(255, 255, 255, 0.1)
	}
	fg := p.MutedForeground.Alpha(0.7)
	hint := func(key string, kw float32, text string) {
		ui.Row(c).Height(15.4).AlignItems(ui.Start).Children(func() {
			ui.Box(c).Width(kw).Height(palKbdH).Margin(-0.65, 0, 0, 0).Radius(radiusXs).Border(1, p.Border.Alpha(0.5)).
				Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ui.Text(c, key).Font(theme.FontMono).FontSize(10).LineHeight(1.4).TextColor(fg)
			})
			ui.Text(c, " "+text).FontSize(11).LineHeight(1.4).TextColor(fg)
		})
	}
	ui.Row(c).Padding(palFooterPadY, palFooterPadX).Gap(9.75).AlignItems(ui.Center).
		BorderWidth(1, 0, 0, 0).BorderColor(edge).Children(func() {
		hint("↑↓", 32.5, tx.hintNavigate)
		hint("↵", 20.5, tx.hintSelect)
		// Open beside works on any thread row, the recent ones too.
		if r, ok := s.rows[s.sel]; ok && r.kind == palThread && a.current != "" && r.thread.id != a.current {
			k := ux3Mod() + "↵"
			hint(k, 20.5+float32(len([]rune(k))-1)*12, tx.hintOpenBeside)
		}
		hint("esc", 26.5, tx.hintClose)
	})
}
