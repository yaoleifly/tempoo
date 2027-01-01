package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/sidecar"
)

// cmpAuto is AUTO_TOOL_SELECTION, the tools' marker for auto. cmpSkillAuto
// is AUTO_SKILL_SELECTION, the skills' own: the server picks skills for a
// chat only when it finds this one (postmortem 576).
const (
	cmpAuto      = "__auto__"
	cmpSkillAuto = "__auto_skill__"
)

// cmpState is everything the composer keeps between frames. Selections
// are keyed by thread id, "" being the new-chat composer on home, as
// Chat.tsx's per-thread session state and Main.tsx's local state.
type cmpState struct {
	ready bool

	expand cmpExpandState // the opened composers (composer_expand.go)
	// hdcEdit is the herdr composer editing a sent message that had the
	// keyboard last frame, for the window's Esc (hdc_resend.go).
	hdcEdit *hdcDraft

	marks cmpMarks // the draft's links (cmp_marks.go)

	// /api/models with capabilities (a.models only has the names).
	models        []api.CmpModel
	modelsSig     string
	modelsLoading bool

	queue      map[string][]*cmpQueued
	attUndo    []ux27Removed // ux27_attundo.go
	queueSeq   int
	editID     string
	editText   string
	dragID     string
	flushEntry map[string]bool
	sendAll    map[string]bool // send-now stopped the turn: the whole queue goes next
	lastKey    string
	flushing   map[string]bool

	ws    *cmpWsState    // the workspace selector (composer_workspace.go)
	slash *cmpSlashState // the slash picker (composer_slash.go)
	refs  *cmpRefState   // the @ reference picker (composer_refs.go)

	// the reference-token ranges for the text they were found in
	refText, refKey string
	refN            int
	refSegs         []cmpRefSeg
	refRanges       []ui.TextRange

	atts   map[string][]*cmpAtt
	attSeq int
	paste  cmpPasteMark // the last paste taken (cmp_paste_once.go)

	picks     map[string][]*pkItem // staged element picks (pk_stage.go)
	pickSeq   int
	pickFocus bool

	effort      map[string]string // explicit choices; "" key = home
	fast        map[string]*bool
	ultra       map[string]bool // Fast raised to Ultrafast; counts beside a choice in fast
	tools       map[string]*cmpSel
	skills      map[string]*cmpSel
	mcp         map[string][]string
	compactView map[string]*bool

	lastEffort string
	// effortUnsent: lastEffort was chosen here and the server has not taken
	// it yet (rc_effort.go).
	effortUnsent bool
	lastFast     *bool
	lastUltra    bool
	prefsRead    bool

	mcpServers   []api.MCServer
	skillList    []api.SKSkill
	prompts      []api.Prompt
	listsLoading bool
	listsAt      time.Time
	listsWs      string                 // the project path skillList was read from
	listsBy      map[string]cmpWsSkills // the skills of each project read so far, by its path

	compacting map[string]bool
	held       map[string]string // ux24_upload.go: sends waiting on uploads
	submitting bool
	paneDrop   bool // files dragged over the conversation, which takes them for this composer (mainpane.go)
	steerOnce  bool // ⌘↩ while the model answers: this submit does the other follow-up (ux15_keys.go)
	bgOnce     bool // ⌘⌥↩ in a new chat: start it without opening it (ux15_keys.go)

	// popovers
	modelOpen bool
	// modelFor is the composer (its thread key) the model menu opened in:
	// split panes build one composer each over this state, and the menu
	// shows in that one alone (Discord: wembyfmvp).
	modelFor  string
	modelQ    string
	modelHi   int
	modelPres presence
	modelH    float32
	modelKbd  bool           // the highlight moved by key: scroll it into view
	modelList ui.ListState   // the picker's rows: only those in view are built
	modelRows []cmpModelItem // what modelList shows, for its Key
	effortP   cmpHover
	effortIn  bool
	capsIn    bool
	aspectIn  bool
	capsP     cmpHover
	aspectP   cmpHover

	// The group whose models are open beside the picker (cmpCascade):
	// modelInSub says the keys move in it, at modelSubHi (X: @Xezn_w).
	modelSub     string
	modelInSub   bool
	modelSubHi   int
	modelSubKbd  bool
	modelSubPres presence
	modelSubList ui.ListState
	modelSubRows []*api.CmpModel
	modelCoyote  subCoyoteState

	// GoalLoopComposerAction: its popover, the two inputs, a request in
	// flight, and the goal parked for the next new chat (lib/pendingGoal)
	goalP         cmpHover
	goalSkipClick bool
	goalCond      string
	goalLoop      string
	goalBusy      bool
	goalPending   *cmpPendingGoal

	// composer_perm.go: the permission mode's card, the mode picked for the
	// next new chat, and which chats this server was asked about (true while
	// their + menu is open)
	permP         cmpHover
	permSkipClick bool
	permPending   string
	permSeen      map[string]bool
	permClient    *api.Client

	capsTab string
	capsQ   string

	// the Tools & Skills popover: the MCP section, its measured height,
	// and a refresh in flight
	capsMCPOpen bool
	capsMCPH    float32
	capsRefresh bool
	mcpTools    []api.CmpMCPTool

	// composer_more.go: the toolbar's + menu, a trigger click to
	// swallow after an outside press closed it, and Tools & Skills opened
	// from it (anchored to More, no hover trigger, until it closes)
	moreP         cmpHover
	moreSkipClick bool
	capsPinned    bool

	cards cmpCards // the bar the hover cards share (composer_cards.go)

	drag bool // files dragged over the composer area

	// the textarea: skill-token ranges for the text they were found in, and
	// a caret to put after an atomic token delete (-1: none)
	tokText   string
	tokRanges []ui.TextRange
	caret     int
	caretKey  string
	caretEnd  int     // past caret: select caret…caretEnd (a prompt's {{slot}})
	refFocus  *string // the composer a "Reference this" insert focuses

	sxEdit sxCmpEdit // the textarea's height around an edit (sx_composer.go)
}

// cmpSel is a tools or skills selection: auto, or the ids picked.
type cmpSel struct {
	auto bool
	ids  []string
}

// cmpQueued is QueuedMessage: a message typed while the model answers.
type cmpQueued struct {
	id      string
	content string
	atts    []*cmpAtt
}

// cmpAtt is an AttachmentDraft.
type cmpAtt struct {
	id        string
	name      string
	mediaType string
	size      int64
	dataURL   string // images: the uploaded http url; text files: a data: url
	filePath  string // non-image files on disk
	thumb     ui.ImageSource
	uploading bool
	failed    bool       // ux_attretry.go: its upload failed; the chip retries it
	retry     func()     // ux_attretry.go
	slices    []cmpSlice // a long image's parts, sent in its place (d1_image_slices.go)
}

// cmpSlice is one uploaded part of a long image: one chip, several images.
type cmpSlice struct{ name, url, mediaType string } // mediaType "" is image/jpeg

func (a *App) cmpInit() {
	s := &a.cmp
	if s.ready {
		return
	}
	s.ready = true
	s.queue = map[string][]*cmpQueued{}
	s.flushEntry = map[string]bool{}
	s.flushing = map[string]bool{}
	s.atts = map[string][]*cmpAtt{}
	s.effort = map[string]string{}
	s.fast = map[string]*bool{}
	s.ultra = map[string]bool{}
	s.tools = map[string]*cmpSel{}
	s.skills = map[string]*cmpSel{}
	s.mcp = map[string][]string{}
	s.compactView = map[string]*bool{}
	s.compacting = map[string]bool{}
	s.capsTab = "tools"
	s.caret = -1
	a.cmpReadPrefs()
}

// ---- remembered choices (lastReasoningEffort.ts, lastFastMode.ts) ----

func cmpPrefsPath() string {
	dir := sidecar.DataDir()
	if dir == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(d, "alma")
	}
	return filepath.Join(dir, "native-composer.json")
}

type cmpPrefs struct {
	LastReasoningEffort string `json:"lastReasoningEffort,omitempty"`
	LastFastMode        *bool  `json:"lastFastMode,omitempty"`
	LastUltrafast       bool   `json:"lastUltrafast,omitempty"`
}

func (a *App) cmpReadPrefs() {
	s := &a.cmp
	s.prefsRead = true
	defer a.cmpReadPrefsDone()
	s.lastEffort = "medium"
	p := cmpPrefsPath()
	if p == "" {
		return
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var pr cmpPrefs
	if json.Unmarshal(b, &pr) != nil {
		return
	}
	for _, e := range cmpEffortOrder {
		if e == pr.LastReasoningEffort {
			s.lastEffort, s.effortUnsent = e, true // rc_effort.go: told to the server once
		}
	}
	s.lastFast = pr.LastFastMode
	s.lastUltra = pr.LastUltrafast
}

// cmpReadPrefs ends here for this computer; a remote chat then starts at
// its host's level (rc_effort.go).
func (a *App) cmpReadPrefsDone() {
	if a.rcRemote() && a.rc.hostEffort != "" {
		a.cmp.lastEffort = a.rc.hostEffort
	}
}

func (a *App) cmpWritePrefs() {
	p := cmpPrefsPath()
	if p == "" {
		return
	}
	eff := a.cmp.lastEffort
	if r := a.rcRoot(); r != a { // a remote chat's level is never this computer's default
		if !r.cmp.prefsRead {
			r.cmpReadPrefs()
		}
		eff = r.cmp.lastEffort
	}
	pr := cmpPrefs{LastReasoningEffort: eff, LastFastMode: a.cmp.lastFast, LastUltrafast: a.cmp.lastUltra}
	w := &cmpPrefsW
	w.Lock()
	w.seq++
	n := w.seq
	w.Unlock()
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		w.Lock()
		defer w.Unlock()
		if n != w.seq { // a later choice is on its way: an older one never lands last
			return
		}
		b, _ := json.Marshal(pr)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, b, 0o644)
	}()
}

// cmpPrefsW orders the prefs writes; tests wait on wg.
var cmpPrefsW struct {
	sync.Mutex
	seq int
	wg  sync.WaitGroup
}

// ---- models ----

// cmpModelsSig is what cmpLoadModels refetches on: the model list, and its
// load generation — a provider update can change only a model's capabilities
// (an ACP agent's thinking levels), not the list.
func (a *App) cmpModelsSig() string {
	sig := strconv.Itoa(a.modelsGen) + "/" + strconv.Itoa(len(a.models))
	if n := len(a.models); n > 0 {
		sig += a.models[0].Key() + a.models[n-1].Key()
	}
	return sig
}

// cmpLoadModels keeps the capability list in step with a.models, which the
// app refetches when providers change.
func (a *App) cmpLoadModels() {
	s := &a.cmp
	sig := a.cmpModelsSig()
	if sig == s.modelsSig || s.modelsLoading || a.client == nil {
		return
	}
	s.modelsLoading = true
	cl := a.client
	go func() {
		ms, err := cl.CmpModels(a.ctx)
		a.update(func() {
			s.modelsLoading = false
			s.modelsSig = sig
			if err == nil {
				s.models = ms
			}
		})
	}()
}

func (a *App) cmpModel(key string) *api.CmpModel {
	for i := range a.cmp.models {
		if a.cmp.models[i].Key() == key {
			return &a.cmp.models[i]
		}
	}
	return nil
}

// cmpSupportsTools is functionCalling || functionCallingViaXml. Unknown
// models (capabilities still loading) count as supporting, as the shell
// showed every button before.
func (a *App) cmpSupportsTools(m *api.CmpModel) bool {
	return m == nil || m.Capabilities.FunctionCalling || m.Capabilities.FunctionCallingViaXML
}

// An ACP model qualifies only once its agent has advertised a thinking-depth
// option (acpEffortLevels, stored by the server): the level then goes to the
// agent through session/set_config_option.
func (a *App) cmpSupportsReasoning(m *api.CmpModel) bool {
	if m == nil || !m.Capabilities.Reasoning {
		return false
	}
	return m.ProviderType != "acp" || len(m.Capabilities.AcpEffortLevels) > 0
}

// cmpSupportsFast: a model with the priority tier, or an ACP model whose
// agent has advertised a Fast switch (acpFastMode, stored by the server):
// the chat's fastMode then goes to the agent through session/set_config_option.
func (a *App) cmpSupportsFast(m *api.CmpModel) bool {
	if m == nil {
		return false
	}
	if m.ProviderType == "acp" && m.Capabilities.AcpFastMode {
		return true
	}
	for _, t := range m.Capabilities.ServiceTiers {
		if t == "priority" {
			return true
		}
	}
	return false
}

// ---- lists the pickers need ----

// cmpLoadLists fetches MCP servers, skills and prompts, at most every 5s
// (the SWR dedupingInterval) while a picker that reads them is open.
func (a *App) cmpLoadLists() { a.cmpLoadListsWithin(5 * time.Second) }

// cmpListsIdle is how old the lists may grow while no picker that reads
// them is open: the composer only marks the skills named in its text with
// them. Fetched on every build past 5s, the four lists cost an idle window
// a round of requests and a rebuild every few seconds.
const cmpListsIdle = time.Minute

// cmpWsSkills is one project's skills, and when they were read.
type cmpWsSkills struct {
	skills []api.SKSkill
	at     time.Time
}

// cmpLoadListsWithin fetches the lists when they are older than fresh,
// redrawing only if they changed. The skills are kept per project: two
// composers can show at once (a side chat, split panes), and with one list
// between them, each asking for its own project's, every answer sent the
// other off to fetch again, so an open Tools & Skills card changed its list
// without end (Discord: Sen).
func (a *App) cmpLoadListsWithin(fresh time.Duration) {
	s := &a.cmp
	ws := a.cmpSkillsWorkspacePath()
	if ws != s.listsWs {
		if had, ok := s.listsBy[ws]; ok {
			s.listsWs, s.skillList, s.listsAt = ws, had.skills, had.at
		}
	}
	if s.listsLoading || a.client == nil || (ws == s.listsWs && time.Since(s.listsAt) < fresh) {
		return
	}
	s.listsLoading = true
	cl := a.client
	go func() {
		ms, errM := cl.MCList(a.ctx)
		// The project's own skills (<ws>/.claude, .agents and .alma/skills)
		// are offered to the model on every turn, so the pickers list them
		// too (useSkills(workspacePath)).
		sk, errS := cl.SzSkillsIn(a.ctx, ws)
		pr, errP := cl.Prompts(a.ctx)
		mt, errT := cl.CmpMCPTools(a.ctx)
		a.updateIf(func() bool {
			first := s.listsAt.IsZero()
			s.listsLoading = false
			changed := first
			if errM == nil && !reflect.DeepEqual(s.mcpServers, ms) {
				s.mcpServers, changed = ms, true
			}
			had, read := s.listsBy[ws]
			if errS != nil {
				sk = had.skills
			} else if !read || !reflect.DeepEqual(had.skills, sk) {
				changed = true
			}
			if errP == nil && !reflect.DeepEqual(s.prompts, pr) {
				s.prompts, changed = pr, true
			}
			if errT == nil && !reflect.DeepEqual(s.mcpTools, mt) {
				s.mcpTools, changed = mt, true
			}
			// listsAt also tells the slash menu to filter again
			// (composer_slash.go), at the next build, which only a
			// change asks for.
			if s.listsBy == nil {
				s.listsBy = map[string]cmpWsSkills{}
			}
			s.listsBy[ws] = cmpWsSkills{skills: sk, at: time.Now()}
			s.listsWs, s.skillList, s.listsAt = ws, sk, s.listsBy[ws].at
			return changed
		})
	}()
}

func (a *App) cmpEnabledMCP() []string {
	out := []string{}
	for _, m := range a.cmp.mcpServers {
		if m.Enabled {
			out = append(out, m.ID)
		}
	}
	return out
}

// cmpSkillsWorkspacePath is the path of the project the open composer
// sends to ("" when none, or not known yet).
func (a *App) cmpSkillsWorkspacePath() string {
	key := a.current
	if ref := a.ux34RefOf(key); ref != nil && ux34IsDraftKey(key) {
		if ref.Away {
			return ""
		}
		return ref.Cwd
	}
	if pid, ok := ux34DraftParent(key); ok {
		key = pid // a side chat not sent yet branches off its thread, project included
	}
	id := a.cmpWsSelection(key).id
	if id == "" {
		return ""
	}
	if w := a.sbWorkspace(id); w != nil {
		return w.Path
	}
	if w := a.cmpWsFind(id); w != nil {
		return w.Path
	}
	return ""
}

// ---- selections ----

func cmpParseSel(raw json.RawMessage) *cmpSel {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		// Chats made before the skills' marker was right hold the tools' one.
		if str == cmpAuto || str == cmpSkillAuto {
			return &cmpSel{auto: true}
		}
		return nil
	}
	var ids []string
	if json.Unmarshal(raw, &ids) == nil {
		return &cmpSel{ids: ids}
	}
	return nil
}

func (a *App) cmpThreadData(key string) *api.ThreadWithMessages {
	if key == "" {
		return nil
	}
	if ts := a.states[key]; ts != nil {
		return ts.data
	}
	return nil
}

// cmpTools is the tools selection: the explicit choice, the thread's
// persisted one, or settings.chat.defaultToolSelection.
func (a *App) cmpTools(key string) cmpSel {
	if s := a.cmp.tools[key]; s != nil {
		return *s
	}
	if base, ok := ux34DraftBase(key); ok {
		return a.cmpTools(base)
	}
	if d := a.cmpThreadData(key); d != nil {
		if s := cmpParseSel(d.Tools); s != nil {
			return *s
		}
	}
	return a.n1DefaultToolSel() // n1: getDefaultToolSelection, MCP tools included (d3c79dbc)
}

func (a *App) cmpSkills(key string) cmpSel {
	if s := a.cmp.skills[key]; s != nil {
		return *s
	}
	if base, ok := ux34DraftBase(key); ok {
		return a.cmpSkills(base)
	}
	if d := a.cmpThreadData(key); d != nil {
		if s := cmpParseSel(d.SkillIDs); s != nil {
			return *s
		}
	}
	return a.n1DefaultSkillSel()
}

// n1DefaultSkillSel is getDefaultSkillSelection: settings.chat.
// defaultSkillSelection "none" starts a chat with no skills (the setting's
// "plain chat" mode); anything else is auto.
func (a *App) n1DefaultSkillSel() cmpSel {
	if a.settingAt("chat.defaultSkillSelection") == "none" {
		return cmpSel{ids: []string{}}
	}
	return cmpSel{auto: true}
}

func (a *App) cmpCompactView(key string) bool {
	if v := a.cmp.compactView[key]; v != nil {
		return *v
	}
	if d := a.cmpThreadData(key); d != nil {
		return d.ToolsCompactView
	}
	return false
}

func cmpSelJSON(s cmpSel) any {
	if s.auto {
		return cmpAuto
	}
	if s.ids == nil {
		return []string{}
	}
	return s.ids
}

// cmpSkillSelJSON is a skills selection as a thread's skillIds holds it.
func cmpSkillSelJSON(s cmpSel) any {
	if s.auto {
		return cmpSkillAuto
	}
	return cmpSelJSON(s)
}

// cmpNewChatSkillIDs is the skillIds a new chat starts with. ok is false
// when it takes none: under the "all" default nothing was chosen, and the
// server goes by the setting.
func (a *App) cmpNewChatSkillIDs() (ids any, ok bool) {
	if a.cmp.skills[""] == nil && a.settingAt("chat.defaultSkillSelection") == "all" {
		return nil, false
	}
	return cmpSkillSelJSON(a.cmpSkills("")), true
}

func (a *App) cmpSetTools(key string, s cmpSel) {
	if !s.auto {
		var builtIn, mcp []string
		for _, t := range s.ids {
			if strings.Contains(t, "__") {
				mcp = append(mcp, t)
			} else {
				builtIn = append(builtIn, t)
			}
		}
		s.ids = append(cmpSortToolKeys(builtIn), mcp...)
	}
	a.cmp.tools[key] = &s
	a.cmpPatchThread(key, map[string]any{"tools": cmpSelJSON(s)})
}

func (a *App) cmpSetSkills(key string, s cmpSel) {
	a.cmp.skills[key] = &s
	a.cmpPatchThread(key, map[string]any{"skillIds": cmpSkillSelJSON(s)})
}

func (a *App) cmpSetCompactView(key string, v bool) {
	a.cmp.compactView[key] = &v
	a.cmpPatchThread(key, map[string]any{"toolsCompactView": v})
}

// cmpSetMCP is handleSelectedMCPServersChange: MCP tools of servers no
// longer selected leave the tools selection (session state only).
func (a *App) cmpSetMCP(key string, ids []string) {
	a.cmp.mcp[key] = ids
	t := a.cmpTools(key)
	if t.auto {
		return
	}
	on := map[string]bool{}
	for _, id := range ids {
		on[id] = true
	}
	kept := t.ids[:0:0]
	for _, tool := range t.ids {
		if !strings.Contains(tool, "__") || on[strings.SplitN(tool, "__", 2)[0]] {
			kept = append(kept, tool)
		}
	}
	if len(kept) != len(t.ids) {
		a.cmpSetTools(key, cmpSel{ids: kept}) // n1: the chat sends tool ids, so persist the drop
	}
}

// cmpPatchThread persists a selection on a thread (home keeps it until
// the thread exists, see cmpAdopt).
func (a *App) cmpPatchThread(key string, patch map[string]any) {
	if key == "" || key == szPaToolsKey || ux34IsDraftKey(key) || a.client == nil {
		return
	}
	cl := a.client
	go func() {
		if _, err := cl.UpdateThread(a.ctx, key, patch); err != nil {
			a.update(func() { a.showError(err.Error()) })
		}
	}()
}

// ---- reasoning effort ----

var cmpEffortOrder = []string{"off", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}

var cmpDefaultEfforts = []string{"low", "medium", "high", "xhigh"}

// cmpLevelOrder is ChatComposer's EFFORT_ORDER: the levels besides Off.
var cmpLevelOrder = []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}

// cmpAllowedEfforts is availableEfforts: the model's reasoningLevels in
// EFFORT_ORDER, or the default four. Off is always offered on top.
func cmpAllowedEfforts(m *api.CmpModel) []string {
	if m == nil || len(m.Capabilities.ReasoningLevels) == 0 {
		return cmpDefaultEfforts
	}
	var out []string
	for _, e := range cmpLevelOrder {
		for _, l := range m.Capabilities.ReasoningLevels {
			if l == e {
				out = append(out, e)
				break
			}
		}
	}
	if len(out) == 0 {
		return cmpDefaultEfforts
	}
	return out
}

func cmpLevelRank(e string) int {
	for i, x := range cmpLevelOrder {
		if x == e {
			return i
		}
	}
	return -1
}

// cmpClampEffort is ChatComposer's clamp: Off stays; another level not
// allowed becomes the nearest allowed one above it, else the highest.
func cmpClampEffort(e string, allowed []string) string {
	if e == "off" {
		return e
	}
	for _, x := range allowed {
		if x == e {
			return e
		}
	}
	r := cmpLevelRank(e)
	for _, x := range cmpLevelOrder[r+1:] {
		for _, y := range allowed {
			if x == y {
				return x
			}
		}
	}
	if len(allowed) == 0 {
		return "medium"
	}
	return allowed[len(allowed)-1]
}

// cmpEffort is the level the composer shows and sends.
func (a *App) cmpEffort(key string, m *api.CmpModel) string {
	e, ok := a.cmp.effort[key]
	if !ok {
		if base, ok := ux34DraftBase(key); ok {
			return a.cmpEffort(base, m)
		}
		if key == "" {
			e = a.cmp.lastEffort
			if f := a.newChatEffort(); f != "" { // settings_newchat.go
				e = f
			}
		} else if d := a.cmpThreadData(key); d != nil && d.ReasoningEffort != "" {
			e = d.ReasoningEffort
		} else {
			e = "medium"
		}
	}
	return cmpClampEffort(e, cmpAllowedEfforts(m))
}

func (a *App) cmpSetEffort(key, e string) {
	a.cmp.effort[key] = e
	a.cmp.lastEffort, a.cmp.effortUnsent = e, true
	a.cmpWritePrefs()
	a.cmpPublishEffort()
	a.cmpPatchThread(key, map[string]any{"reasoningEffort": e})
}

// cmpFastSet is fastMode: nil until chosen (the thread's own flag, or the
// last choice on home).
func (a *App) cmpFastSet(key string) *bool {
	if v := a.cmp.fast[key]; v != nil {
		return v
	}
	if base, ok := ux34DraftBase(key); ok {
		return a.cmpFastSet(base)
	}
	if key == "" {
		return a.cmp.lastFast
	}
	if d := a.cmpThreadData(key); d != nil && d.FastMode != nil {
		v := *d.FastMode
		return &v
	}
	return nil
}

// cmpFast is effectiveFast: fastMode ?? defaultServiceTier == 'priority'.
func (a *App) cmpFast(key string, m *api.CmpModel) bool {
	if v := a.cmpFastSet(key); v != nil {
		return *v
	}
	return m != nil && m.Capabilities.DefaultServiceTier == "priority"
}

func (a *App) cmpSetFast(key string, v bool) { a.cmpSetSpeed(key, v, false) }

// ---- incognito ----

func (a *App) cmpIncognito(key string) bool {
	if key == "" {
		a.syncIncognitoDefault()
		return a.incognito
	}
	if d := a.cmpThreadData(key); d != nil {
		return d.IsIncognito
	}
	if t := a.threadByID(key); t != nil {
		return t.IsIncognito
	}
	return false
}

// syncIncognitoDefault starts home in incognito when Settings → Chat says
// new chats are (Discord: Alex): at launch, once the settings are read, and
// whenever the switch is flipped. The eye still turns it off for one chat.
//
// A remote chat follows its host's switch, not this computer's (Discord:
// Alex); until the host's settings are read it stays as it is.
func (a *App) syncIncognitoDefault() {
	v := truthy(a.settingAt("chat.incognitoByDefault"))
	if a.rc.parent != nil {
		if a.rc.hostIncognito == nil {
			return
		}
		v = *a.rc.hostIncognito
	}
	if a.incognitoDefault != nil && *a.incognitoDefault == v {
		return
	}
	a.incognitoDefault = &v
	a.setHomeIncognito(v)
}

// setHomeIncognito sets home's incognito. Each computer's chat keeps its
// own: a remote one starts from its host's settings, not this computer's.
func (a *App) setHomeIncognito(v bool) {
	a.incognito = v
}

// cmpSetIncognito is handleIncognitoChange: home keeps it for the create;
// a thread is updated in place (metadata only, never its messages).
func (a *App) cmpSetIncognito(key string, v bool) {
	if key == "" {
		a.setHomeIncognito(v)
		return
	}
	if ts := a.states[key]; ts != nil && ts.data != nil {
		next := *ts.data
		next.IsIncognito = v
		ts.data = &next
	}
	if t := a.threadByID(key); t != nil {
		t.IsIncognito = v
	}
	a.cmpPatchThread(key, map[string]any{"isIncognito": v})
}

// ---- submit ----

var cmpSkillToken = lazyre.New(`<([^>\n]+)>`)
var cmpHiddenCtx = lazyre.New(`(?s)<appshot\b[^>]*>.*?</appshot>|<picked-element\b[^>]*>.*?</picked-element>`)

// cmpSlashSkills is slashSelectedSkills: the enabled skills named by
// <name> tokens, in order, once each.
func (a *App) cmpSlashSkills(text string) []map[string]any {
	var out []map[string]any
	seen := map[string]bool{}
	for _, m := range cmpSkillToken.FindAllStringSubmatch(cmpHiddenCtx.ReplaceAllString(text, ""), -1) {
		name := strings.TrimSpace(m[1])
		if name == "" || seen[name] {
			continue
		}
		for _, sk := range a.cmp.skillList {
			if sk.Enabled && sk.Name == name {
				out = append(out, map[string]any{"id": sk.ID, "name": sk.Name})
				seen[name] = true
				break
			}
		}
	}
	return out
}

// cmpParts is buildMessageContentParts.
func cmpParts(text string, atts []*cmpAtt) []api.Part {
	var parts []api.Part
	if t := strings.TrimSpace(text); t != "" {
		parts = append(parts, api.Part{Type: "text", Text: t})
	}
	for _, at := range atts {
		mt := at.mediaType
		if mt == "" {
			mt = "application/octet-stream"
		}
		img := cmpBitmap(mt)
		if len(at.slices) > 0 {
			for _, sl := range at.slices {
				smt := sl.mediaType
				if smt == "" {
					smt = "image/jpeg"
				}
				parts = append(parts, api.Part{Type: "file", MediaType: smt, URL: sl.url, Filename: sl.name})
			}
			continue
		}
		switch {
		case img && at.dataURL != "":
			parts = append(parts, api.Part{Type: "file", MediaType: mt, URL: at.dataURL, Filename: at.name})
		case !img && at.filePath != "":
			parts = append(parts, api.Part{Type: "text", Text: at.filePath})
		case at.dataURL != "":
			if mt == "application/json" || strings.HasPrefix(mt, "text/") {
				mt = "text/plain"
			}
			parts = append(parts, api.Part{Type: "file", MediaType: mt, URL: at.dataURL, Filename: at.name})
		}
	}
	return parts
}

// cmpCanSubmit is canSubmit: text or attachments, a model, not submitting.
func (a *App) cmpCanSubmit(key, text string) bool {
	if a.cmp.submitting || a.pickModel() == "" {
		return false
	}
	if ux34IsDraftKey(key) && ux34Busy[key] {
		return false
	}
	if strings.TrimSpace(text) != "" || a.x1QuoteFor(key) { // a file quote sends alone (tk_quote.go); not from home (x1_quote.go)
		return true
	}
	if rt := a.n3aS().pending[key]; rt != nil && ctHasNotes(rt.allCites()) { // the replies under the quotes send alone (ct_cite.go)
		return true
	}
	if len(a.cmp.picks[key]) > 0 { // staged element picks send alone (pk_stage.go)
		return true
	}
	return len(a.cmp.atts[key]) > 0 // one still uploading holds the send (ux24_upload.go)
}

// cmpSubmit is handleSubmit for both composers: /compact, the queue while
// the model answers, a new thread from home, else a turn.
func (a *App) cmpSubmit(key, text string) bool {
	if parentID, ok := ux34DraftParent(key); ok {
		return a.ux34SubmitBlank(parentID, key, text) // ux34_side_chat.go
	}
	if a.attFailedBlocks(key) { // ux_attretry.go
		return false
	}
	if a.ux24Uploading(key) && strings.TrimSpace(strings.ToLower(text)) != "/compact" {
		a.ux24Hold(key, text) // ux24_upload.go: it goes when the uploads land
		return true
	}
	a.ux21OwnMove() // the thread goes to the top of the sidebar (ux21_shift.go)
	a.ux38Revive(key)
	if a.client == nil || a.socket == nil {
		a.showToast(i18n.T("chat.notConnectedYet", "Not connected to the Alma server yet"))
		return false
	}
	if on, ok := cmpFastCommand(text); ok && !a.cmpFastOwned(key) {
		a.cmpRunFastCommand(key, on) // composer_fast_cmd.go
		return true
	}
	if q, ok := ux34SideCommand(text); ok && key != "" {
		a.ux34Open(key, q) // ux34_side_chat.go
		return true
	}
	if rest, ok := cmpNewCommand(text); ok {
		if bot := a.botDMFor(key); bot != nil {
			a.botNewChat(bot.ID, rest) // bots_new_chat.go
			return true
		}
	}
	if key != "" && cmpForkCommand(text) && !a.cmpCmdOwned(key, "fork") {
		a.cmpFork(key) // composer_fork_cmd.go
		return true
	}
	if t, sel, changed, ok := a.cmpSkillCommand(key, text); ok {
		text = t
		if changed && key != "" {
			a.cmpSkillCommandSend(key, text, sel) // composer_fork_cmd.go
			return true
		}
		if changed {
			a.cmp.skills[key] = &sel // the new thread is made with it
		}
	}
	atts := a.cmpTakeReadyAtts(key, false)
	if strings.TrimSpace(strings.ToLower(text)) == "/compact" {
		if key == "" {
			a.showError(i18n.T("chat.compact.error", "Failed to compact conversation"))
			return true
		}
		a.cmpCompact(key)
		return true
	}
	if strings.TrimSpace(text) == "" && len(atts) == 0 && key != "" {
		if rt := a.n3aS().pending[key]; rt != nil && ctHasNotes(rt.allCites()) {
			text = ctNotesText(rt.allCites()) // ct_cite.go: the bubble shows them under their quotes
		}
	}
	picks := a.cmp.picks[key] // pk_stage.go: staged element picks
	if (strings.TrimSpace(text) == "" && len(atts) == 0 && len(picks) == 0 && !a.x1QuoteFor(key)) || a.pickModel() == "" {
		return false
	}
	delete(a.cmp.picks, key)
	text = a.cmpRefMaterialize(key, text)
	if a.x1QuoteFor(key) {
		text = a.tkQuoteSubmit(text) // formatQuoteForSubmission (tk_quote.go); Main.tsx's submit leaves the quote (x1_quote.go)
	}
	if len(picks) > 0 {
		text = pkWithText(pkBlock(picks), text) // the picks go with the typed words
	}
	a.cmpRefSent(key)
	a.artMentionsAfterSend() // p2: tabsAfterSend, only pins survive a send
	atts = a.cmpTakeReadyAtts(key, true)
	text = a.asInject(text, atts) // hidden <appshot> blocks (as_composer.go)
	a.n3aReplyTake(key)           // n3a_state.go: the pending reply rides this turn
	// A bot room has no one turn to steer or wait behind: its members
	// think at once and every one of them reads a new message, so it goes
	// straight out (server-go/internal/bots/room_lanes.go).
	if key != "" && a.botRoomFor(key) != nil {
		a.cmpSend(key, "generate_response", text, atts, nil)
		return true
	}
	// c2: QuickChat steers the running turn; elsewhere the follow-up
	// setting picks, and ⌘↩ does the other
	if key != "" && a.generating[key] && a.cmpFollowUpSteers() {
		a.cmpSend(key, "steer_generation", text, atts, nil)
		return true
	}
	if key != "" && (a.generating[key] || a.cmpCompacting(key)) {
		a.cmpEnqueue(key, text, atts)
		return true
	}
	if key == "" {
		a.cmpCreateAndSend(strings.TrimSpace(text), atts)
		return true
	}
	a.cmpSend(key, "generate_response", text, atts, nil)
	return true
}

// cmpFollowUpSteers reports whether a submit while a reply runs steers
// it rather than queueing: chat.followUpBehavior ("queue" by default) for
// the send key, its opposite for ⌘↩, always steer in QuickChat.
func (a *App) cmpFollowUpSteers() bool {
	if a.qwQuickChat() {
		return true
	}
	return a.followUpSteerDefault() != a.cmp.steerOnce
}

// followUpSteerDefault is whether the send key steers a running reply.
func (a *App) followUpSteerDefault() bool {
	v, _ := a.settingAt("chat.followUpBehavior").(string)
	return v == "steer"
}

// cmpTakeReadyAtts returns the attachments that finished processing,
// removing them from the draft when take is set.
func (a *App) cmpTakeReadyAtts(key string, take bool) []*cmpAtt {
	var ready, rest []*cmpAtt
	for _, at := range a.cmp.atts[key] {
		if at.uploading || at.failed {
			rest = append(rest, at)
		} else {
			ready = append(ready, at)
		}
	}
	if take {
		a.ux27Forget(key) // ux27_attundo.go: sent, no longer the draft's
		if len(rest) == 0 {
			delete(a.cmp.atts, key)
		} else {
			a.cmp.atts[key] = rest
		}
	}
	return ready
}

// cmpCompacting reports whether key has an in-flight context compaction
// (either triggered locally via HTTP or reported by the server via WS).
func (a *App) cmpCompacting(key string) bool {
	return key != "" && (a.cv.compactingIDs[key] || a.cmp.compacting[key])
}

func (a *App) cmpCompact(key string) {
	if a.cmp.compacting == nil {
		a.cmp.compacting = map[string]bool{}
	}
	a.cmp.compacting[key] = true
	cl := a.client
	model := a.pickModel()
	go func() {
		res, err := cl.CmpCompact(a.ctx, key, model)
		a.update(func() {
			delete(a.cmp.compacting, key)
			msg := i18n.T("chat.compact.error", "Failed to compact conversation")
			switch {
			case err != nil:
				a.showError(err.Error())
			case !res.Success:
				if res.Error != "" {
					msg = res.Error
				}
				a.showError(msg)
			default:
				a.fetchThread(key)
			}
			a.cmpTurnFinished(key)
		})
	}()
}

// cmpPayload is the generate_response / steer_generation body with the
// composer's selections (Chat.tsx sendMessage).
func (a *App) cmpPayload(key string, parts []api.Part, meta map[string]any) map[string]any {
	m := a.cmpModel(a.pickModelFor(key))
	tools := a.cmpTools(key)
	var toolsAPI any = []string{cmpAuto}
	mcp := a.cmp.mcp[key]
	if tools.auto {
		mcp = a.cmpEnabledMCP()
	} else {
		toolsAPI = cmpSelJSON(tools)
	}
	if mcp == nil {
		mcp = []string{}
	}
	payload := map[string]any{
		"threadId":            key,
		"tools":               toolsAPI,
		"enabledMCPServerIds": mcp,
		"model":               a.pickModelFor(key),
		"userMessage":         map[string]any{"role": "user", "parts": parts},
		"userMessageMetadata": meta,
		"fromQuickChat":       a.qwQuickChat(),
	}
	if a.cmpSupportsReasoning(m) {
		payload["reasoningEffort"] = a.cmpEffort(key, m)
	}
	if v := a.cmpFastSet(key); v != nil {
		payload["fastMode"] = *v
	}
	a.ux34Restrict(key, payload) // ux34_side_agent.go: a side question reads
	return payload
}

// cmpSend sends one turn (or a steer) with an optimistic bubble reconciled
// through the ledger by its exact id. onErr runs on the main thread when
// the socket write fails, after the bubble is gone again, with why.
func (a *App) cmpSend(key, typ, text string, atts []*cmpAtt, onErr func(error)) {
	parts := cmpParts(text, atts)
	if len(parts) == 0 {
		return
	}
	ts := a.state(key)
	oid := nextOptimisticID()
	depth := 0
	if ts.data != nil {
		depth = len(ts.data.Messages)
	}
	meta := map[string]any{"sentAtTimeZone": ianaZone(), "optimisticId": oid}
	if sk := a.cmpSlashSkills(text); len(sk) > 0 {
		meta["slashSelectedSkills"] = sk
	}
	opt := api.Message{
		ID: oid, ThreadID: key,
		Message:   api.UIMessage{ID: oid, Role: "user", Parts: parts},
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Metadata:  api.Meta{Depth: &depth, OptimisticID: oid},
	}
	if sk, ok := meta["slashSelectedSkills"]; ok {
		b, _ := json.Marshal(sk)
		opt.Metadata.Extra = map[string]json.RawMessage{"slashSelectedSkills": b}
	}
	// n1: 93e4024b steering mark and bottom pin
	n1SteerSend(ts, typ, &opt)
	a.n3aReplyAttach(key, meta, &opt) // n3a_state.go
	a.writeLive(ts, opt)
	ts.lastError = ""
	ts.errDetailOpen = false
	payload := a.cmpPayload(key, parts, meta)
	a.hbPayload(typ, payload) // hb_chip.go
	sock := a.socket
	if sock == nil {
		return
	}
	wasGenerating := a.generating[key]
	if !wasGenerating && typ == "generate_response" {
		if a.generating == nil {
			a.generating = map[string]bool{}
		}
		a.generating[key] = true
		ux50Since[key] = time.Now() // the server's echo finds it generating already
		ts.lastStreamAt = time.Now()
	}
	send := a.ux34Sender(key, sock, typ, payload) // ux34_side_agent.go
	go func() {
		if err := send(); err != nil {
			a.update(func() {
				// The bubble never reached the server: removal with proof.
				a.removeMessages(ts, []string{oid}, "rollback")
				if !wasGenerating && typ == "generate_response" {
					delete(a.generating, key)
					delete(ux50Since, key)
				}
				if onErr != nil {
					onErr(err)
					return
				}
				// The words go back into the composer unless something new
				// is being written there (T3Code #35102): a failed send
				// never loses what was typed.
				if key != "" && strings.TrimSpace(a.draft[key]) == "" && len(a.cmp.atts[key]) == 0 {
					if a.draft == nil {
						a.draft = map[string]string{}
					}
					a.draft[key] = text
					if a.cmp.atts == nil {
						a.cmp.atts = map[string][]*cmpAtt{}
					}
					a.cmp.atts[key] = append([]*cmpAtt(nil), atts...)
				}
				a.sendFailedToast(err)
			})
			return
		}
		a.confirmOptimistic(sock, key, oid, typ, payload)
	}()
}

// cmpCreateAndSend is Main.tsx submit: create the thread, carry the home
// composer's choices onto it (updateThread), then send the first turn.
func (a *App) cmpCreateAndSend(text string, atts []*cmpAtt) {
	c := a.client
	model := a.pickModel()
	m := a.cmpModel(model)
	patch := map[string]any{
		"isIncognito":      a.incognito,
		"tools":            cmpSelJSON(a.cmpTools("")),
		"toolsCompactView": a.cmpCompactView(""),
		"reasoningEffort":  a.cmpEffort("", m),
	}
	if ids, ok := a.cmpNewChatSkillIDs(); ok {
		patch["skillIds"] = ids
	}
	if v := a.cmpFastSet(""); v != nil {
		patch["fastMode"] = *v
	}
	ultra := a.cmpUltra("", m)
	home := cmpHome{tools: a.cmpTools(""), skills: a.cmpSkills(""), mcp: a.cmp.mcp[""], effort: a.cmp.effort[""], fast: a.cmp.fast[""], ultra: a.cmp.ultra[""], cv: a.cmp.compactView[""]}
	if !a.qwQuickChat() { // QuickChat leaves the default alone
		a.rememberNewChatModel(model)
	}
	body := map[string]any{"title": api.NewThreadTitle}
	if model != "" {
		body["model"] = model
	}
	a.cmpWsCreateFields(body, patch)
	if ultra {
		cmpUltraPatch(patch)
	}
	a.cmp.submitting = true
	// A goal/loop set before this chat existed is consumed here and
	// attached before the first message, so the first turn is governed
	// by it; a failure never blocks the send.
	pg := a.cmp.goalPending
	a.cmp.goalPending = nil
	// So is a permission mode; a chat that did not get it asks as ever.
	pm := a.cmp.permPending
	a.cmp.permPending = ""
	bg := a.cmp.bgOnce
	from := a.current
	go func() {
		// Liveness: bound thread creation so a.cmp.submitting can never wedge
		// the composer disabled forever on a hung backend or relay.
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 20*time.Second)
		defer cancel()
		t, err := c.CreateThread(ctx, body)
		if err == nil {
			if u, err2 := c.UpdateThread(ctx, t.ID, patch); err2 == nil && u != nil {
				t = u
			}
			if pg != nil {
				gm := pg.model
				if gm == "" {
					gm = model
				}
				_ = cmpApplyGoal(a, c, t.ID, pg.kind, pg.text, gm)
			}
			if pm != "" && c.SetToolMode(ctx, t.ID, pm) != nil {
				pm = ""
			}
		}
		a.update(func() {
			a.cmp.submitting = false
			if err != nil {
				a.showError(i18n.T("errors.startChat", "Couldn't start the chat: {{error}}", "error", err.Error())) // n1: cb04d19b
				a.draft[""] = text
				a.cmp.atts[""] = append(atts, a.cmp.atts[""]...)
				a.cmp.permPending = pm
				return
			}
			if pm != "" {
				a.cgMode(t.ID, pm)
			}
			a.mergeThreadMeta(*t)
			a.newChatReset() // the next new chat starts at the fixed defaults
			// What was sent from the new chat's box is this chat's history
			// now: Up in it brings back its first message (composer_history.go).
			cmpHistory.Rename("", t.ID)
			a.ux72Adopt(t) // ux72_spaces.go: into the workspace it was started in
			a.cmpWsHomeReset()
			a.n1NewChatDraftSent()
			ts := a.state(t.ID)
			ts.data = &api.ThreadWithMessages{Thread: *t}
			// Opened another chat while this one was being created: it
			// starts in the background rather than pulling the user back.
			if !bg && a.current != from {
				bg = true
			}
			if bg {
				a.showToast(i18n.T("chat.startedInBackground", "Started in the background"))
			} else {
				a.pushNav(t.ID)
				a.current = t.ID
				// The chat a first send creates is already where the user
				// looks; the sidebar keeps its scroll instead of jumping to
				// the new row (after T3Code #37557).
				a.sb.revealed = t.ID
				a.setHomeIncognito(false)
			}
			ts.entryFence = nowMs()
			// The home composer's session choices move to the new thread
			// (window.__pendingThreadState) and home starts fresh.
			a.cmp.tools[t.ID] = &home.tools
			a.cmp.skills[t.ID] = &home.skills
			if home.mcp != nil {
				a.cmp.mcp[t.ID] = home.mcp
			}
			if home.effort != "" {
				a.cmp.effort[t.ID] = home.effort
			}
			if home.fast != nil {
				a.cmp.fast[t.ID] = home.fast
				a.cmp.ultra[t.ID] = home.ultra
			}
			if home.cv != nil {
				a.cmp.compactView[t.ID] = home.cv
			}
			delete(a.cmp.tools, "")
			delete(a.cmp.skills, "")
			delete(a.cmp.mcp, "")
			delete(a.cmp.compactView, "")
			if !bg {
				a.cmp.lastKey = t.ID
			}
			a.cmpSend(t.ID, "generate_response", text, atts, nil)
		})
	}()
}

type cmpHome struct {
	tools, skills cmpSel
	mcp           []string
	effort        string
	fast          *bool
	ultra         bool
	cv            *bool
}

// ---- queue ----

func (a *App) cmpEnqueue(key, text string, atts []*cmpAtt) {
	a.cmp.queueSeq++
	a.cmp.queue[key] = append(a.cmp.queue[key], &cmpQueued{
		id:      "queued-" + strconv.FormatInt(nowMs(), 10) + "-" + strconv.Itoa(a.cmp.queueSeq),
		content: text,
		atts:    atts,
	})
	a.n3aReplyQueued(key) // n3a_state.go
}

func (a *App) cmpQueueRemove(key, id string) {
	q := a.cmp.queue[key]
	for i, m := range q {
		if m.id == id {
			a.cmp.queue[key] = append(q[:i:i], q[i+1:]...)
			break
		}
	}
	if len(a.cmp.queue[key]) == 0 {
		delete(a.cmp.queue, key)
		delete(a.cmp.sendAll, key)
	}
}

// cmpQueueMove is moveQueuedMessage.
func (a *App) cmpQueueMove(key, dragID, overID string, after bool) {
	if dragID == overID {
		return
	}
	q := a.cmp.queue[key]
	from, over := -1, -1
	for i, m := range q {
		if m.id == dragID {
			from = i
		}
		if m.id == overID {
			over = i
		}
	}
	if from < 0 || over < 0 {
		return
	}
	target := over
	if after {
		target++
	}
	if from < target {
		target--
	}
	if target == from {
		return
	}
	moved := q[from]
	q = append(q[:from:from], q[from+1:]...)
	q = append(q[:target], append([]*cmpQueued{moved}, q[target:]...)...)
	a.cmp.queue[key] = q
}

// cmpFlush sends the first queued row as a turn of its own; the rest wait
// for that one's end, as on the phones. They all went as one message, and
// the model answered three questions in one breath (Discord: 毛丁).
// A send-now that had to stop the turn first still means all of them.
func (a *App) cmpFlush(key string) {
	if a.cmp.sendAll[key] {
		a.cmpFlushAll(key)
		return
	}
	a.cmpFlushN(key, 1)
}

// cmpFlushAll is the queue header's send-now: every row, as one turn.
func (a *App) cmpFlushAll(key string) { a.cmpFlushN(key, len(a.cmp.queue[key])) }

func (a *App) cmpFlushN(key string, n int) {
	n = min(n, len(a.cmp.queue[key]))
	if n == 0 || a.pickModelFor(key) == "" || a.socket == nil {
		return
	}
	rows := append([]*cmpQueued(nil), a.cmp.queue[key][:n]...)
	delete(a.cmp.sendAll, key)
	var texts []string
	var atts []*cmpAtt
	for _, m := range rows {
		a.cmpQueueRemove(key, m.id)
		if a.cmp.editID == m.id {
			a.cmp.editID = ""
		}
		if strings.TrimSpace(m.content) != "" {
			texts = append(texts, m.content)
		}
		atts = append(atts, m.atts...)
	}
	a.n3aReplyFromQueue(key, rows) // n3a_state.go
	a.cmpSend(key, "generate_response", strings.Join(texts, "\n\n"), atts, func(err error) {
		// Not sent: back at the head of the line, where it is still seen.
		a.cmp.queue[key] = append(rows, a.cmp.queue[key]...)
		a.sendFailedToast(err)
	})
}

// cmpSteer is steerQueuedMessage: one row into the running generation,
// put back at its place if the steer fails.
func (a *App) cmpSteer(key, id string) {
	q := a.cmp.queue[key]
	idx := -1
	for i, m := range q {
		if m.id == id {
			idx = i
		}
	}
	if idx < 0 || a.pickModelFor(key) == "" {
		return
	}
	row := q[idx]
	if len(cmpParts(row.content, row.atts)) == 0 {
		return
	}
	a.cmpQueueRemove(key, id)
	a.n3aReplyFromQueue(key, []*cmpQueued{row}) // n3a_state.go
	a.cmpSend(key, "steer_generation", row.content, row.atts, func(err error) {
		cur := a.cmp.queue[key]
		for _, m := range cur {
			if m.id == id {
				return
			}
		}
		i := min(idx, len(cur))
		a.cmp.queue[key] = append(cur[:i:i], append([]*cmpQueued{row}, cur[i:]...)...)
		if errors.Is(err, api.ErrTakenBack) {
			return
		}
		// Why, too (after T3Code #31283): "the connection closed" tells
		// what to do next; the bare failure did not.
		a.pushToast(toastError, i18n.T("chat.queuedMessages.steerError", "Failed to steer the generation. The message is back in the queue."), sendWhy(err))
	})
}

// cmpSendNow is the queue header's send-now: stop the turn, then flush as
// the generation ends.
func (a *App) cmpSendNow(key string) {
	if a.generating[key] {
		if a.cmp.sendAll == nil {
			a.cmp.sendAll = map[string]bool{}
		}
		a.cmp.sendAll[key] = true
		a.stopWith(key, true)
		return // the generating→false transition flushes
	}
	if a.cmpCompacting(key) {
		return // compaction completion flushes the queue
	}
	a.cmpFlushAll(key)
}

// cmpTurnFinished runs on a real generating→false transition (never a
// reset sync, postmortem/012): the queue flushes 100ms later — in the
// background too, as T3Code's, so a queued follow-up never waits for a
// visit. Only a thread whose messages were never loaded waits for one.
func (a *App) cmpTurnFinished(threadID string) {
	if !a.cmp.ready || len(a.cmp.queue[threadID]) == 0 {
		return
	}
	if ts := a.states[threadID]; threadID != a.current && (ts == nil || ts.data == nil) {
		a.cmp.flushEntry[threadID] = true
		return
	}
	time.AfterFunc(100*time.Millisecond, func() {
		a.update(func() {
			ts := a.states[threadID]
			if a.generating[threadID] || a.cmpCompacting(threadID) || ts == nil || ts.data == nil {
				return
			}
			a.cmpFlush(threadID)
		})
	})
}

// cmpEnter flushes a queue restored on entering a thread that finished
// while the user was away.
func (a *App) cmpEnter(key string) {
	a.n1SeedMCPServers(key) // n1: show the servers whose tools the selection carries
	if key == a.cmp.lastKey {
		return
	}
	a.cmp.lastKey = key
	a.cmp.editID = ""
	a.cmp.modelOpen = false
	if key == "" || len(a.cmp.queue[key]) == 0 {
		return
	}
	if a.generating[key] || a.cmpCompacting(key) {
		delete(a.cmp.flushEntry, key)
		return
	}
	delete(a.cmp.flushEntry, key)
	k := key
	a.post0(func() {
		if k == a.current && !a.generating[k] && !a.cmpCompacting(k) {
			a.cmpFlush(k)
		}
	})
}

// post0 runs fn after the frame being built.
func (a *App) post0(fn func()) {
	go a.update(fn)
}

// rememberNewChatModel makes model the next New Chat's: the one a chat was
// started with, or switched to later. Picking a model in a chat that was
// already going left the next one on the old default, so each new chat
// needed the model picked again (Discord: xiaoyumuxi). A model the
// new-chat box already holds follows it too.
func (a *App) rememberNewChatModel(model string) {
	if model == "" {
		return
	}
	if a.draftModel != "" {
		a.draftModel = model
	}
	if model == a.defaultModel {
		return
	}
	a.defaultModel = model
	chat := map[string]any{}
	if cur, ok := a.settingsTree["chat"].(map[string]any); ok {
		for k, v := range cur {
			chat[k] = v
		}
	}
	chat["defaultModel"] = model
	c := a.client
	if c == nil {
		return
	}
	go func() { _ = c.UpdateSettings(a.ctx, map[string]any{"chat": chat}) }()
}
