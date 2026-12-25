package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/sidecar"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// AgentCrewPanel: the "Crew N" pill in the title bar and its popover —
// the missions a thread's Task tool delegated work to, shown as a paired
// hierarchical delegation tree (handoff + spawned run unified per node),
// or HarnessTimelineView for sprint-harness missions (chatview_harness.go).
// It shows only when the open thread has missions; the timeline refetches
// on generation/subagent broadcasts.

const (
	cvCrewMinW      = 360 // CREW_PANEL_MIN_WIDTH
	cvCrewDefW      = 468
	cvCrewPillH     = 22.75 // h-7
	cvCrewThrottle  = 700 * time.Millisecond
	cvCrewDedupe    = time.Second // SWR dedupingInterval
	cvCrewText11    = 11          // text-[11px]
	cvCrewText10    = 10          // text-[10px]
	cvCrewLh11      = 15.4 / 11   // its inherited 1.4 line height
	cvCrewLh10      = 1.4
	cvCrewLh5       = 16.25 // leading-5
	cvCrewRadiusLg  = 8.125 // rounded-lg (--radius)
	cvCrewTrack     = 1.98  // tracking-[0.18em] at 11px
	cvCrewFade      = 500 * time.Millisecond
	cvCrewMaxIndent = 4
	cvCrewIndentW   = 16
	cvCrewRailX     = 7
	cvCrewElbowY    = 16
	cvCrewRowGap    = 6
	cvCrewFlowMax   = 6
)

// cvCrewPoll: while the timeline shows a run still going, it is read
// again this often. A stopped turn settles its subagent runs after the
// generation_stopped broadcast, and a background run ends with no
// broadcast on the thread at all, so the rows would keep spinning
// (Discord: tangcuyu).
var cvCrewPoll = 4 * time.Second

// cvCrewSpinStill holds every crew spinner at its first frame (the e2e
// shots compare against references paused there).
var cvCrewSpinStill bool

type (
	cvCrewSpinKey   struct{}
	cvCrewBarKey    struct{}
	cvCrewOpenKey   struct{}
	cvCrewRotKey    struct{}
	cvCrewFadeKey   struct{}
	cvCrewHandleKey struct{}
)

type cvCrewNodeKind uint8

const (
	cvCrewNodePaired cvCrewNodeKind = iota
	cvCrewNodeRun
	cvCrewNodeHandoff
)

// cvCrewData is one thread's timeline, prepared once per fetch so frames
// format nothing.
type cvCrewData struct {
	missions []cvCrewMV
	summary  string // "1 missions, 3 runs, 1 active"
	runs     string // the pill's count
	active   int    // runs not yet settled: the timeline is polled
}

type cvCrewMV struct {
	m            *api.CVCrewMission
	harness      bool
	defaultOpen  bool
	objective    string
	status       string
	nActive      string
	nDone        string
	nFailed      string
	nSteps       string
	flowFromLead bool
	flow         []cvCrewFlowChip
	flowMore     int
	rows         []cvCrewNode
	h            cvHarnessMV
}

// cvCrewFlowChip is one node in a mission's compact flow overview strip.
type cvCrewFlowChip struct {
	nodeID   string
	parentID string
	name     string
	status   string
	arrow    bool // true = direct parent->child edge (→), false = sibling/branch separator (·)
}

// cvCrewNode is one row in a mission's flattened delegation tree.
type cvCrewNode struct {
	key          string
	nodeID       string
	parentID     string
	kind         cvCrewNodeKind
	handoff      *api.CVCrewHandoff
	run          *api.CVCrewRun
	jump         *api.CVCrewRun // nil jumps to mission root
	depth        int
	visualDepth  int
	depthBadge   string // "L5", "L6" when depth > cvCrewMaxIndent
	isLast       bool
	hasChildren  bool
	hasChildRail bool   // vertical drop rail under this node's own icon
	railContinue bool   // immediate parent rail (col visualDepth-1) continues past elbow
	guides       []bool // length max(0, visualDepth-1): ancestor continuation rails

	fromLabel   string // parent agent name, localized "Lead", or "" for unhanded root run
	agentName   string
	mode        string
	writeBack   string
	rawStatus   string
	statusLabel string
	time        string
	goal        string // concise objective (handoff goal preferred, fallback run input)
	outcome     string // ONE deduplicated outcome/error (run output preferred, fallback handoff result)
	deliverable string
	inputDetail string // run input when distinct from goal (shown when expanded)
	model       string
	artifacts   string
	hasDetails  bool
}

// cvCrewJumpReq is crewJumpAtom: the thread to land in, the run's task and
// the mission root to fall back to.
type cvCrewJumpReq struct {
	thread, task, root string
	parent             string // the message hosting the task's card, once known
	resolved           bool   // the subagent lookup finished
	deadline           time.Time
}

// cvCrewState is the App's crew field.
type cvCrewState struct {
	thread    string
	cache     map[string]*cvCrewData
	seq       map[string]int
	fetchedAt map[string]time.Time

	open     bool
	pres     presence
	openedAt time.Time
	fresh    bool // the first frame of an open: bars mount at their width

	width       float32
	widthLoaded bool
	dragging    bool
	dragStart   float32
	dragAcc     float32

	lastRun  time.Time
	trailing *time.Timer
	poll     *time.Timer // cvCrewPoll's next read, while a run is active

	missionOpen map[string]bool
	nodeOpen    map[string]bool
	sprintOpen  map[string]bool
	attemptOpen map[string]int
	expandH     map[string]float32

	pillW float32
	jump  *cvCrewJumpReq
}

// ---- data ----

func (a *App) cvCrewFetch(id string) {
	cl := a.client
	if cl == nil || id == "" {
		return
	}
	s := &a.crew
	if s.seq == nil {
		s.seq, s.fetchedAt, s.cache = map[string]int{}, map[string]time.Time{}, map[string]*cvCrewData{}
	}
	s.seq[id]++
	seq := s.seq[id]
	s.fetchedAt[id] = time.Now()
	s.lastRun = time.Now()
	go func() {
		tl, err := cl.CVCrew(a.ctx, id)
		var d *cvCrewData
		if err == nil {
			d = cvCrewPrepare(tl)
		}
		a.update(func() {
			if a.crew.seq[id] != seq || err != nil {
				return
			}
			a.crew.cache[id] = d
			a.cvCrewArmPoll(id, d)
		})
	}()
}

// cvCrewArmPoll reads the timeline again in cvCrewPoll while it shows an
// active run of the open thread.
func (a *App) cvCrewArmPoll(id string, d *cvCrewData) {
	s := &a.crew
	if s.poll != nil {
		s.poll.Stop()
		s.poll = nil
	}
	if d == nil || d.active == 0 || s.thread != id {
		return
	}
	s.poll = time.AfterFunc(cvCrewPoll, func() {
		a.update(func() {
			a.crew.poll = nil
			if a.crew.thread == id && a.current == id {
				a.cvCrewFetch(id)
			}
		})
	})
}

// cvCrewSync fetches the open thread's crew when the thread changes (the
// SWR key), keeping what is cached on screen meanwhile.
func (a *App) cvCrewSync(c *ui.Context) {
	s := &a.crew
	if s.thread == a.current {
		return
	}
	s.thread = a.current
	s.missionOpen, s.nodeOpen = nil, nil
	if s.open {
		s.openedAt = c.Now()
		s.sprintOpen, s.attemptOpen = nil, nil
	}
	if a.current == "" {
		return
	}
	if t, ok := s.fetchedAt[a.current]; ok && time.Since(t) < cvCrewDedupe {
		return
	}
	a.cvCrewFetch(a.current)
}

// cvCrewOnEvent is the panel's chatThreadManager listener: terminal
// generation events refetch at once, subagent streaming at most every
// 700ms with a trailing call.
func (a *App) cvCrewOnEvent(ev api.Event) {
	switch ev.Type {
	case "generation_completed", "generation_stopped", "generation_error", "error", "subagent_message_added", "subagent_message_completed":
	default:
		return
	}
	id := a.crew.thread
	if id == "" || id != a.current {
		return
	}
	var d struct {
		ThreadID string `json:"threadId"`
		Context  struct {
			ThreadID string `json:"threadId"`
		} `json:"context"`
	}
	_ = json.Unmarshal(ev.Data, &d)
	if d.ThreadID != id && d.Context.ThreadID != id {
		return
	}
	s := &a.crew
	if ev.Type == "subagent_message_added" || ev.Type == "subagent_message_completed" {
		el := time.Since(s.lastRun)
		if el < cvCrewThrottle {
			if s.trailing == nil {
				s.trailing = time.AfterFunc(cvCrewThrottle-el, func() {
					a.update(func() {
						a.crew.trailing = nil
						if a.crew.thread == id {
							a.cvCrewFetch(id)
						}
					})
				})
			}
			return
		}
	}
	if s.trailing != nil {
		s.trailing.Stop()
		s.trailing = nil
	}
	a.cvCrewFetch(id)
}

var (
	cvCrewReFence  = lazyre.New("```[\\s\\S]*?```")
	cvCrewReCode   = lazyre.New("`([^`]*)`")
	cvCrewReImg    = lazyre.New(`!\[[^\]]*\]\([^)]*\)`)
	cvCrewReLink   = lazyre.New(`\[([^\]]*)\]\([^)]*\)`)
	cvCrewReHead   = lazyre.New(`(?m)^\s{0,3}#{1,6}\s+`)
	cvCrewReQuote  = lazyre.New(`(?m)^\s{0,3}>\s?`)
	cvCrewReBullet = lazyre.New(`(?m)^\s{0,3}[-*+]\s+`)
	cvCrewReNum    = lazyre.New(`(?m)^\s{0,3}\d+\.\s+`)
	cvCrewReEmph   = lazyre.New(`\*\*|__|~~|\*|_`)
	cvCrewReSpace  = lazyre.New(`\s+`)
)

// cvCrewPreview is toPreviewText: markdown flattened to one line.
func cvCrewPreview(md string) string {
	s := cvCrewReFence.ReplaceAllString(md, " ")
	s = cvCrewReCode.ReplaceAllString(s, "$1")
	s = cvCrewReImg.ReplaceAllString(s, " ")
	s = cvCrewReLink.ReplaceAllString(s, "$1")
	s = cvCrewReHead.ReplaceAllString(s, "")
	s = cvCrewReQuote.ReplaceAllString(s, "")
	s = cvCrewReBullet.ReplaceAllString(s, "")
	s = cvCrewReNum.ReplaceAllString(s, "")
	s = cvCrewReEmph.ReplaceAllString(s, "")
	s = cvCrewReSpace.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// cvCrewCap is CSS capitalize: each word's first letter upper-cased.
func cvCrewCap(s string) string {
	b := []rune(s)
	start := true
	for i, r := range b {
		if start && unicode.IsLetter(r) {
			b[i] = unicode.ToUpper(r)
		}
		start = unicode.IsSpace(r)
	}
	return string(b)
}

// cvCrewMode is a run's agent type as a reader would write it: "coder" →
// "Coder", "general-purpose" → "General purpose". Spaced-out capitals at 11px
// were hard to read (Discord: Lifesign).
func cvCrewMode(s string) string {
	s = strings.TrimSpace(strings.NewReplacer("-", " ", "_", " ").Replace(s))
	if s == "" {
		return ""
	}
	b := []rune(strings.ToLower(s))
	b[0] = unicode.ToUpper(b[0])
	return string(b)
}

func cvCrewStatusLabel(status string) string {
	switch status {
	case "completed":
		return i18n.T("chat.crew.statusCompleted", "Completed")
	case "running":
		return i18n.T("chat.crew.running", "Running")
	case "failed":
		return i18n.T("chat.crew.failed", "Failed")
	case "cancelled":
		return i18n.T("chat.crew.cancelled", "Cancelled")
	case "queued":
		return i18n.T("chat.crew.queued", "Queued")
	case "blocked":
		return i18n.T("chat.crew.blocked", "Blocked")
	case "created":
		return i18n.T("chat.crew.statusPending", "Pending")
	case "accepted":
		return i18n.T("chat.crew.running", "Running")
	default:
		return cvCrewCap(status)
	}
}

// cvCrewTime is formatTimeLabel: Intl's short month, day, 2-digit time.
func cvCrewTime(ts string) string {
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return ""
	}
	return fxSysDayHM(t.Local(), false) // Intl.DateTimeFormat(undefined) (fx_sysdates.go)
}

func cvCrewParse(ts string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, ts)
	return t
}

func cvCrewMissionTime(m *api.CVCrewMission) time.Time {
	if t := cvCrewParse(m.UpdatedAt); !t.IsZero() {
		return t
	}
	return cvCrewParse(m.CreatedAt)
}

func cvCrewPrepare(tl *api.CVCrewTimeline) *cvCrewData {
	d := &cvCrewData{}
	if tl == nil {
		return d
	}
	latestIdx := 0
	var latestTime time.Time
	for i := range tl.Missions {
		t := cvCrewMissionTime(&tl.Missions[i])
		if i == 0 || (!t.IsZero() && (latestTime.IsZero() || t.After(latestTime))) {
			latestIdx = i
			latestTime = t
		}
	}
	var runs, active int
	multi := len(tl.Missions) > 1
	for i := range tl.Missions {
		m := &tl.Missions[i]
		runs += m.Summary.TotalRuns
		active += m.Summary.ActiveRuns
		harness := m.HarnessMode == "sprint-harness"
		defaultOpen := true
		if multi && !harness {
			isActive := m.Status == "running" || m.Summary.ActiveRuns > 0
			defaultOpen = isActive || i == latestIdx
		}
		mv := cvCrewMV{
			m:           m,
			harness:     harness,
			defaultOpen: defaultOpen,
			objective:   cvCrewPreview(m.Objective),
			status:      cvCrewStatusLabel(m.Status),
			nActive:     strconv.Itoa(m.Summary.ActiveRuns),
			nDone:       strconv.Itoa(m.Summary.CompletedRuns),
			nFailed:     strconv.Itoa(m.Summary.FailedRuns),
		}
		if harness {
			mv.h = cvHarnessPrepare(m)
		} else {
			mv.rows = cvCrewBuildTree(m)
			mv.nSteps = strconv.Itoa(len(mv.rows))
			mv.flowFromLead, mv.flow, mv.flowMore = cvCrewBuildFlow(mv.rows)
		}
		d.missions = append(d.missions, mv)
	}
	d.runs = strconv.Itoa(runs)
	d.active = active
	d.summary = i18n.T("chat.crew.summary", "{{missions}} missions, {{runs}} runs, {{active}} active",
		"missions", strconv.Itoa(len(tl.Missions)), "runs", d.runs, "active", strconv.Itoa(active))
	return d
}

// cvCrewTreeItem is the intermediate graph node used during pairing and tree assembly.
type cvCrewTreeItem struct {
	nodeID      string
	kind        cvCrewNodeKind
	handoff     *api.CVCrewHandoff
	run         *api.CVCrewRun
	parentRunID string
	sortTime    time.Time
	order       int
	parent      *cvCrewTreeItem
	children    []*cvCrewTreeItem
}

func (it *cvCrewTreeItem) agentName() string {
	if it.run != nil {
		if s := strings.TrimSpace(it.run.AgentName); s != "" {
			return s
		}
		if s := strings.TrimSpace(it.run.AgentID); s != "" {
			return s
		}
	}
	if it.handoff != nil {
		if s := strings.TrimSpace(it.handoff.ToAgentName); s != "" {
			return s
		}
		if s := strings.TrimSpace(it.handoff.ToAgentID); s != "" {
			return s
		}
	}
	return i18n.T("chat.crew.run", "Run")
}

func cvCrewEarliestTime(h *api.CVCrewHandoff, r *api.CVCrewRun) time.Time {
	var ht, rt time.Time
	if h != nil {
		ht = cvCrewParse(h.CreatedAt)
	}
	if r != nil {
		rt = cvCrewParse(r.CreatedAt)
	}
	switch {
	case ht.IsZero():
		return rt
	case rt.IsZero():
		return ht
	case ht.Before(rt):
		return ht
	default:
		return rt
	}
}

func cvCrewAgentMatches(h *api.CVCrewHandoff, r *api.CVCrewRun) bool {
	if h.ToAgentID != "" && r.AgentID != "" && h.ToAgentID == r.AgentID {
		return true
	}
	if h.ToAgentName != "" && r.AgentName != "" && strings.EqualFold(strings.TrimSpace(h.ToAgentName), strings.TrimSpace(r.AgentName)) {
		return true
	}
	return false
}

func cvCrewCreatesCycle(par, child *cvCrewTreeItem) bool {
	for cur := par; cur != nil; cur = cur.parent {
		if cur == child {
			return true
		}
	}
	return false
}

// cvCrewBuildTree pairs handoffs with their spawned runs (eliminating duplicate
// entries), assembles a cycle-safe parent -> child delegation tree, and flattens
// it in DFS order with precomputed branch-connector geometry.
func cvCrewBuildTree(m *api.CVCrewMission) []cvCrewNode {
	if m == nil || (len(m.Runs) == 0 && len(m.Handoffs) == 0) {
		return nil
	}

	runIdxByID := make(map[string]int, len(m.Runs))
	for i := range m.Runs {
		if m.Runs[i].ID != "" {
			runIdxByID[m.Runs[i].ID] = i
		}
	}
	hIdxByID := make(map[string]int, len(m.Handoffs))
	for j := range m.Handoffs {
		if m.Handoffs[j].ID != "" {
			hIdxByID[m.Handoffs[j].ID] = j
		}
	}

	handoffForRun := make([]*api.CVCrewHandoff, len(m.Runs))
	handoffUsed := make([]bool, len(m.Handoffs))

	// Pass 1a: run.SpawnedByHandoffID == handoff.ID (strongest link).
	for i := range m.Runs {
		hid := m.Runs[i].SpawnedByHandoffID
		if hid == "" {
			continue
		}
		if j, ok := hIdxByID[hid]; ok && !handoffUsed[j] {
			handoffForRun[i] = &m.Handoffs[j]
			handoffUsed[j] = true
		}
	}

	// Pass 1b: handoff.ToRunID == run.ID.
	for j := range m.Handoffs {
		if handoffUsed[j] || m.Handoffs[j].ToRunID == "" {
			continue
		}
		if i, ok := runIdxByID[m.Handoffs[j].ToRunID]; ok && handoffForRun[i] == nil {
			handoffForRun[i] = &m.Handoffs[j]
			handoffUsed[j] = true
		}
	}

	// Pass 2: fallback pairing when neither side carries a foreign key
	// (same target agent, same parent run, close creation timestamps).
	for j := range m.Handoffs {
		if handoffUsed[j] || m.Handoffs[j].ToRunID != "" {
			continue
		}
		h := &m.Handoffs[j]
		ht := cvCrewParse(h.CreatedAt)
		bestIdx := -1
		var bestAbs time.Duration
		for i := range m.Runs {
			if handoffForRun[i] != nil || m.Runs[i].SpawnedByHandoffID != "" {
				continue
			}
			r := &m.Runs[i]
			if !cvCrewAgentMatches(h, r) || h.FromRunID != r.ParentRunID {
				continue
			}
			rt := cvCrewParse(r.CreatedAt)
			var absDelta time.Duration
			if !ht.IsZero() && !rt.IsZero() {
				delta := rt.Sub(ht)
				if delta < -5*time.Second || delta > 30*time.Second {
					continue
				}
				absDelta = delta
				if absDelta < 0 {
					absDelta = -absDelta
				}
			}
			if bestIdx < 0 || absDelta < bestAbs {
				bestIdx = i
				bestAbs = absDelta
			}
		}
		if bestIdx >= 0 {
			handoffForRun[bestIdx] = h
			handoffUsed[j] = true
		}
	}

	items := make([]*cvCrewTreeItem, 0, len(m.Runs)+len(m.Handoffs))
	byRunID := make(map[string]*cvCrewTreeItem, len(m.Runs))
	order := 0

	for i := range m.Runs {
		r := &m.Runs[i]
		h := handoffForRun[i]
		kind := cvCrewNodeRun
		if h != nil {
			kind = cvCrewNodePaired
		}
		parentRunID := r.ParentRunID
		if parentRunID == "" && h != nil {
			parentRunID = h.FromRunID
		}
		it := &cvCrewTreeItem{
			nodeID:      "r:" + r.ID,
			kind:        kind,
			handoff:     h,
			run:         r,
			parentRunID: parentRunID,
			sortTime:    cvCrewEarliestTime(h, r),
			order:       order,
		}
		order++
		items = append(items, it)
		if r.ID != "" {
			byRunID[r.ID] = it
		}
	}

	for j := range m.Handoffs {
		if handoffUsed[j] {
			continue
		}
		h := &m.Handoffs[j]
		it := &cvCrewTreeItem{
			nodeID:      "h:" + h.ID,
			kind:        cvCrewNodeHandoff,
			handoff:     h,
			parentRunID: h.FromRunID,
			sortTime:    cvCrewParse(h.CreatedAt),
			order:       order,
		}
		order++
		items = append(items, it)
	}

	cmpItems := func(a, b *cvCrewTreeItem) int {
		if c := a.sortTime.Compare(b.sortTime); c != 0 {
			return c
		}
		return a.order - b.order
	}
	slices.SortStableFunc(items, cmpItems)

	var roots []*cvCrewTreeItem
	for _, it := range items {
		if it.parentRunID != "" {
			if par := byRunID[it.parentRunID]; par != nil && par != it && !cvCrewCreatesCycle(par, it) {
				it.parent = par
				par.children = append(par.children, it)
				continue
			}
		}
		roots = append(roots, it)
	}
	slices.SortStableFunc(roots, cmpItems)
	for _, it := range items {
		if len(it.children) > 1 {
			slices.SortStableFunc(it.children, cmpItems)
		}
	}

	leadLabel := i18n.T("chat.crew.lead", "Lead")
	rows := make([]cvCrewNode, 0, len(items))

	var walk func(list []*cvCrewTreeItem, depth int, colActive [cvCrewMaxIndent]bool)
	walk = func(list []*cvCrewTreeItem, depth int, colActive [cvCrewMaxIndent]bool) {
		for i, it := range list {
			isLast := i == len(list)-1
			vd := min(depth, cvCrewMaxIndent)
			hasChildren := len(it.children) > 0
			hasChildRail := depth < cvCrewMaxIndent && hasChildren

			var guides []bool
			railContinue := false
			if vd > 0 {
				c := vd - 1
				if c > 0 {
					guides = make([]bool, c)
					for k := 0; k < c; k++ {
						guides[k] = colActive[k]
					}
				}
				railContinue = !isLast || (depth >= cvCrewMaxIndent && hasChildren) || (depth > cvCrewMaxIndent && colActive[c])
			}

			var depthBadge string
			if depth > cvCrewMaxIndent {
				depthBadge = "L" + strconv.Itoa(depth)
			}

			var parentID, fromLabel string
			if it.parent != nil {
				parentID = it.parent.nodeID
				fromLabel = it.parent.agentName()
			} else if it.handoff != nil {
				fromLabel = leadLabel
			}

			var rawStatus, ts, mode, writeBack, goal, outcome, deliverable, inputDetail, model, artifacts string
			if it.run != nil {
				rawStatus = it.run.Status
				mode = cvCrewMode(it.run.ExecutionMode)
				model = strings.TrimSpace(it.run.Model)
				ts = cvCrewTime(it.run.CreatedAt)
				outcome = cvCrewPreview(it.run.OutputSummary)
			}
			if it.handoff != nil {
				if rawStatus == "" {
					rawStatus = it.handoff.Status
				}
				if ht := cvCrewTime(it.handoff.CreatedAt); ht != "" {
					ts = ht
				}
				writeBack = strings.TrimSpace(it.handoff.Packet.WriteBack)
				goal = cvCrewPreview(it.handoff.Packet.Goal)
				deliverable = cvCrewPreview(it.handoff.Packet.Deliverable)
				if outcome == "" {
					outcome = cvCrewPreview(it.handoff.ResultSummary)
				}
				if len(it.handoff.Packet.ArtifactRefs) > 0 {
					artifacts = strings.Join(it.handoff.Packet.ArtifactRefs, ", ")
				}
			}
			if it.run != nil {
				runIn := cvCrewPreview(it.run.InputSummary)
				if goal == "" {
					goal = runIn
				} else if runIn != "" && !strings.EqualFold(runIn, goal) {
					inputDetail = runIn
				}
			}

			hasDetails := deliverable != "" || inputDetail != "" || model != "" || artifacts != "" ||
				utf8.RuneCountInString(goal) > 64 || utf8.RuneCountInString(outcome) > 64

			rows = append(rows, cvCrewNode{
				key:          it.nodeID,
				nodeID:       it.nodeID,
				parentID:     parentID,
				kind:         it.kind,
				handoff:      it.handoff,
				run:          it.run,
				jump:         it.run,
				depth:        depth,
				visualDepth:  vd,
				depthBadge:   depthBadge,
				isLast:       isLast,
				hasChildren:  hasChildren,
				hasChildRail: hasChildRail,
				railContinue: railContinue,
				guides:       guides,
				fromLabel:    fromLabel,
				agentName:    it.agentName(),
				mode:         mode,
				writeBack:    writeBack,
				rawStatus:    rawStatus,
				statusLabel:  cvCrewStatusLabel(rawStatus),
				time:         ts,
				goal:         goal,
				outcome:      outcome,
				deliverable:  deliverable,
				inputDetail:  inputDetail,
				model:        model,
				artifacts:    artifacts,
				hasDetails:   hasDetails,
			})

			if hasChildren {
				next := colActive
				if depth >= 1 && depth < cvCrewMaxIndent {
					next[depth-1] = !isLast
				} else if depth >= cvCrewMaxIndent {
					next[cvCrewMaxIndent-1] = colActive[cvCrewMaxIndent-1] || !isLast
				}
				walk(it.children, depth+1, next)
			}
		}
	}

	var emptyActive [cvCrewMaxIndent]bool
	walk(roots, 0, emptyActive)
	return rows
}

func cvCrewBuildFlow(rows []cvCrewNode) (fromLead bool, chips []cvCrewFlowChip, more int) {
	if len(rows) == 0 {
		return false, nil, 0
	}
	for i := range rows {
		if rows[i].depth == 0 && rows[i].fromLabel != "" {
			fromLead = true
			break
		}
	}
	n := len(rows)
	if n > cvCrewFlowMax {
		more = n - cvCrewFlowMax
		n = cvCrewFlowMax
	}
	chips = make([]cvCrewFlowChip, 0, n)
	for i := 0; i < n; i++ {
		r := &rows[i]
		arrow := false
		if i == 0 {
			arrow = fromLead
		} else {
			arrow = r.parentID != "" && r.parentID == rows[i-1].nodeID
		}
		chips = append(chips, cvCrewFlowChip{
			nodeID:   r.nodeID,
			parentID: r.parentID,
			name:     r.agentName,
			status:   r.rawStatus,
			arrow:    arrow,
		})
	}
	return fromLead, chips, more
}

// ---- width persistence (localStorage agent-crew-panel-width) ----

func cvCrewWidthPath() string {
	dir := sidecar.DataDir()
	if dir == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(d, "alma")
	}
	return filepath.Join(dir, "native-crew-panel-width.json")
}

func (a *App) cvCrewLoadWidth() {
	s := &a.crew
	if s.widthLoaded {
		return
	}
	s.widthLoaded, s.width = true, cvCrewDefW
	if p := cvCrewWidthPath(); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			var w float64
			if json.Unmarshal(b, &w) == nil && w >= cvCrewMinW {
				s.width = float32(w)
			}
		}
	}
}

func (a *App) cvCrewSaveWidth() {
	w := a.crew.width
	go func() {
		p := cvCrewWidthPath()
		if p == "" {
			return
		}
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte(strconv.FormatFloat(float64(w), 'f', -1, 32)), 0o644)
	}()
}

// ---- jump (crewJumpAtom + Chat.tsx's consumer) ----

// cvCrewJump lands in the mission's thread at the run's work: the message
// hosting its subagent card, else the mission root. The panel stays open.
// View-only: it moves the list, never the thread's messages.
func (a *App) cvCrewJump(m *api.CVCrewMission, run *api.CVCrewRun) {
	j := &cvCrewJumpReq{thread: m.ThreadID, root: m.RootMessageID, deadline: time.Now().Add(5 * time.Second)}
	if run != nil {
		j.task = run.TaskID
	}
	a.crew.jump = j
	if j.task == "" {
		j.resolved = true
	} else if cl := a.client; cl != nil {
		go func() {
			subs, _ := cl.CVCrewSubagents(a.ctx, j.thread)
			a.update(func() {
				for i := len(subs) - 1; i >= 0; i-- {
					if subs[i].Metadata.SubagentTaskID == j.task && subs[i].Metadata.SubagentParentMessageID != "" {
						j.parent = subs[i].Metadata.SubagentParentMessageID
						break
					}
				}
				j.resolved = true
			})
		}()
	} else {
		j.resolved = true
	}
	if a.current != m.ThreadID {
		a.navigate(m.ThreadID)
	}
}

// cvCrewJumpTick scrolls once the thread's messages hold a candidate,
// retrying while they load; with no candidate it drops the jump.
func (a *App) cvCrewJumpTick(c *ui.Context) {
	j := a.crew.jump
	if j == nil {
		return
	}
	if j.parent == "" && j.root == "" && j.resolved {
		a.crew.jump = nil
		return
	}
	if time.Now().After(j.deadline) || a.current != j.thread {
		a.crew.jump = nil
		return
	}
	ts := a.states[j.thread]
	if !j.resolved || ts == nil || ts.data == nil {
		c.After(50 * time.Millisecond)
		return
	}
	msgs := ts.data.Messages
	for _, want := range [2]string{j.parent, j.root} {
		if want == "" {
			continue
		}
		for i := range msgs {
			if msgs[i].ID == want {
				ts.list.ScrollTo(i, ui.Start)
				a.w6CardJumpStart(ts, j.task) // w6_cardjump.go: land on the Task card
				a.crew.jump = nil
				return
			}
		}
	}
	c.After(50 * time.Millisecond)
}

// ---- view ----

// cvCrewPillRight is the pill's right inset in the main pane's title row:
// right-14 beside a bare corner (macOS, or a tiling WM that hides the
// window controls: TitleBar.tsx's bareCorner), else right-[116px] clear of
// the window controls — both from the Electron pane's right edge, which
// sits cvCrewPaneInset in from the native title row's.
func (a *App) cvCrewPillRight() float32 {
	return a.titleCornerRight(45.5) + cvCrewPaneInset
}

// titleCornerRight is how far in from the title row's right end a control
// sits: bare beside a bare corner, else clear of the window controls'
// 116. Those are at the window's edge, so a panel right of main (Lead,
// artifact, dock) has them over itself: held clear of them all the same,
// the row's controls stood in its middle, over the breadcrumb and the
// meta (Discord: saber_er_48191).
func (a *App) titleCornerRight(bare float32) float32 {
	if gwmBareCorner() {
		if a.gwmRetroName(gwmDarkNow(a)) == "" {
			return bare
		}
		// A retro theme's cluster is there on macOS too: it lay over the
		// strip's last tools.
		return max(bare, gwmRetroControlsRoom+4-a.pc.rightNow)
	}
	return max(bare, 116-a.pc.rightNow)
}

const cvCrewPaneInset = 7.5

// titleLineTop is the top that centres an h-high control on the title
// strip's line, where the strip's 26-high buttons sit (the top bar row's
// padding). The crew pill (8.1) and Outputs & Sources (chromeTop-.725) sat
// 3.3 and 2.35 over it, out of line with the buttons beside them
// (Discord: Luka).
func titleLineTop(h float32) float32 {
	return w3Num(chromeTop, 3.625) + (iconBtn-h)/2
}

// cvCrewReserve is the room the pill takes at the title row's end, 0 when
// it is hidden (the centered title can stop short of it).
func (a *App) cvCrewReserve() float32 {
	d := a.crew.cache[a.current]
	if a.current == "" || d == nil || len(d.missions) == 0 {
		return 0
	}
	return a.crew.pillW + a.cvCrewPillRight() + 8
}

func cvCrewGreen(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#8fbca5")
	}
	return ui.Hex("#648c79")
}

func cvCrewRed(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#c2918e")
	}
	return ui.Hex("#a16e67")
}

// cvCrewTone is missionStatusTone / runStatusTone.
func cvCrewTone(p *theme.Palette, status string) ui.Color {
	switch status {
	case "completed":
		return cvCrewGreen(p)
	case "failed", "cancelled":
		return cvCrewRed(p)
	case "running", "accepted":
		return p.Foreground.Alpha(0.85)
	}
	return p.MutedForeground
}

func cvCrewStatusIcon(p *theme.Palette, status string, standaloneHandoff bool) (*ui.SVG, ui.Color, bool) {
	if standaloneHandoff {
		return cvciGitBranch, cvCrewTone(p, status), false
	}
	switch status {
	case "completed":
		return cvciCheckCircle2, cvCrewGreen(p), false
	case "failed", "cancelled":
		return cvciXCircle, cvCrewRed(p), false
	case "running", "accepted":
		return cvciLoader2, p.Foreground.Alpha(0.8), true
	default:
		return cvciClock3, p.MutedForeground.Alpha(0.75), false
	}
}

// cvCrewSpin turns a Loader2 as animate-spin does.
func cvCrewSpin(ic ui.Element) {
	if cvCrewSpinStill {
		return
	}
	ic.Spinning(cvCrewSpinKey{}, time.Second)
}

// cvCrewFadeIn is FadeSlideIn: opacity 0 -> 1 over 500ms ease-out, delay
// after the panel's content mounted.
func (a *App) cvCrewFadeIn(c *ui.Context, e ui.Element, delay time.Duration) {
	el := c.Now().Sub(a.crew.openedAt) - delay
	if el >= cvCrewFade {
		return
	}
	if el < 0 {
		e.Opacity(0)
		c.After(-el)
		return
	}
	e.Opacity(twEaseOut(float32(el) / float32(cvCrewFade)))
	c.AnimationFrame()
}

func (a *App) cvCrewMissionOpen(mv *cvCrewMV) bool {
	if a.crew.missionOpen != nil {
		if v, ok := a.crew.missionOpen[mv.m.ID]; ok {
			return v
		}
	}
	return mv.defaultOpen
}

func (a *App) cvCrewToggleMission(mv *cvCrewMV) {
	if a.crew.missionOpen == nil {
		a.crew.missionOpen = map[string]bool{}
	}
	a.crew.missionOpen[mv.m.ID] = !a.cvCrewMissionOpen(mv)
}

func (a *App) cvCrewNodeOpen(key string) bool {
	if a.crew.nodeOpen == nil {
		return false
	}
	return a.crew.nodeOpen[key]
}

func (a *App) cvCrewToggleNode(key string) {
	if a.crew.nodeOpen == nil {
		a.crew.nodeOpen = map[string]bool{}
	}
	a.crew.nodeOpen[key] = !a.crew.nodeOpen[key]
}

// cvCrewPill is the title bar's AgentCrewPanel: the pill and its popover.
func (a *App) cvCrewPill(c *ui.Context, p *theme.Palette) {
	a.cvCrewSync(c)
	a.cvCrewJumpTick(c)
	s := &a.crew
	d := s.cache[a.current]
	if a.current == "" || d == nil || len(d.missions) == 0 {
		s.open = false
		s.pres = presence{}
		return
	}
	a.cvCrewLoadWidth()
	label := i18n.T("chat.crew.title", "Crew")
	b := ui.ButtonBase(c.Key("cv-crew-pill")).Absolute().Top(titleLineTop(cvCrewPillH)).Right(a.cvCrewPillRight()).Height(cvCrewPillH).
		Padding(0, 8.125).Gap(4.875).AlignItems(ui.Center).Radius(cvCrewPillH/2).Label(label).
		Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.1)).Shadow(0, 1, 2, -1, ui.RGBA(0, 0, 0, 0.1))
	// Button variant="outline": in dark its dark:bg-input/30 and
	// dark:border-input win over the pill's own bg and border classes.
	hov := b.Hovered()
	switch {
	case p.Dark && hov:
		b.Border(1, p.Input).Background(p.Input.Alpha(0.5))
	case p.Dark:
		b.Border(1, p.Input).Background(p.Input.Alpha(0.3))
	case hov:
		b.Border(1, p.Border.Alpha(0.6)).Background(p.Muted.Alpha(0.6))
	default:
		b.Border(1, p.Border.Alpha(0.6)).Background(p.Background.Alpha(0.45))
	}
	b.Transition(colorFade(hoverDuration))
	b.BackdropBlur(8) // backdrop-blur
	b.Children(func() {
		ui.Icon(c, cvciUsers).Size(11.375, 11.375).TextColor(p.MutedForeground)
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Foreground.Alpha(0.9))
		ui.Text(c, d.runs).FontSize(11).LineHeight(14.6667 / 11).FontWeight(600).FontFeatures("tnum").
			TextColor(p.Foreground.Alpha(0.9)).Opacity(0.7)
	})
	s.pillW = b.Bounds().W
	if b.Clicked() {
		s.open = !s.open
	}
	open := s.open
	shown := s.pres.shown(open)
	if !shown {
		return
	}
	if s.pres.entering {
		s.openedAt = c.Now()
		s.sprintOpen, s.attemptOpen = nil, nil
	}
	s.fresh = s.pres.entering
	ww, wh := c.Size()
	w := min(s.width, max(cvCrewMinW, ww-32), ww-26)
	ui.PopoverBase(c, b, &shown, func(panel ui.Element) {
		panel.AttachTo(b, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(8, 0, 0, 0)
		// p2: Radix's transformOrigin middleware with no <Arrow> takes the
		// align edge (bottom-end → "100% 0"), not the trigger's centre;
		// Electron's open-50/100 frames put the panel 0.74 px further right.
		s.pres.radix(panel, open, 0, -slide, 1, 0)
		popShadow(panel.Width(w).Radius(28).Background(p.Popover).Border(1, p.Border).Clip(), p)
		panel.Children(func() {
			ui.Column(c).Padding(13, 16.25).BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.6)).Children(func() {
				ui.Text(c, label).FontSize(textBody).LineHeight(1.5).FontWeight(600).TextColor(p.Foreground)
				ui.Text(c, d.summary).FontSize(textXs).LineHeight(cvCrewLh5/textXs).TextColor(p.MutedForeground).Margin(3.25, 0, 0, 0)
			})
			ui.Scroll(c.Key("cv-crew-body")).MaxHeight(0.7 * wh).Padding(13).Children(func() {
				for i := range d.missions {
					mv := &d.missions[i]
					sec := ui.Column(c.Key(mv.m.ID))
					top, bot := float32(11), float32(11)
					if i == 0 {
						top = 0
					} else {
						sec.BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(0.5))
					}
					if i == len(d.missions)-1 {
						bot = 0
					}
					if mv.harness {
						// HarnessTimelineView is a bare <section>: no padding, no rule.
						top, bot = 0, 0
						sec.BorderWidth(0)
					}
					sec.Padding(top, 0, bot, 0).Children(func() {
						if mv.harness {
							a.cvHarnessView(c, p, mv)
						} else {
							a.cvCrewMission(c, p, mv)
						}
					})
				}
			})
			a.cvCrewHandle(c, p, ww)
		})
	})
	if open && !shown {
		s.open = false
	}
}

// cvCrewHandle is the left-edge resize handle: dragging left widens the
// right-anchored panel.
func (a *App) cvCrewHandle(c *ui.Context, p *theme.Palette, ww float32) {
	s := &a.crew
	h := ui.Box(c.Key(cvCrewHandleKey{})).Absolute().Left(0).Top(0).Bottom(0).Width(6.5).
		Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorResizeEW).
		Tooltip(i18n.T("common.dragToResize", "Drag to resize"))
	if dx, _, ok := h.Dragged(); ok {
		if !s.dragging {
			s.dragging, s.dragStart, s.dragAcc = true, s.width, 0
		}
		s.dragAcc += dx
		s.width = min(max(cvCrewMinW, ww-32), max(cvCrewMinW, s.dragStart-s.dragAcc))
	} else if s.dragging {
		s.dragging = false
		a.cvCrewSaveWidth()
	}
	col := p.Border.Alpha(0.7)
	if h.Hovered() || s.dragging {
		col = p.Primary.Alpha(0.6)
	}
	h.Children(func() {
		ui.Box(c).Size(3.25, 32.5).Radius(1.625).Background(col).Transition(colorFade(hoverDuration))
	})
}

// cvCrewIconBtn is the ghost size-icon jump button (rounded-xl), muted at
// alpha a, foreground on hover.
func cvCrewIconBtn(c *ui.Context, p *theme.Palette, size, icon, alpha float32, label string) ui.Element {
	b := ui.ButtonBase(c).Size(size, size).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Label(label).Tooltip(label)
	hov := b.Hovered()
	fg := p.MutedForeground.Alpha(alpha)
	if hov {
		fg = p.Foreground
		b.Background(p.Muted.Alpha(0.55))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() {
		ic := ui.Icon(c, cvciArrowUpRight).Size(icon, icon)
		ic.TextColor(fadeColor(ic, fgKey{}, fg, hoverDuration))
	})
	return b
}

func cvCrewStatusPill(c *ui.Context, p *theme.Palette, rawStatus, label string) {
	tone := cvCrewTone(p, rawStatus)
	borderCol := p.Border.Alpha(0.55)
	bgCol := p.Muted.Alpha(0.35)
	if rawStatus == "failed" || rawStatus == "cancelled" {
		borderCol = cvCrewRed(p).Alpha(0.35)
		bgCol = cvCrewRed(p).Alpha(0.08)
	} else if rawStatus == "completed" {
		borderCol = cvCrewGreen(p).Alpha(0.35)
		bgCol = cvCrewGreen(p).Alpha(0.08)
	}
	ui.Row(c).Shrink(0).AlignItems(ui.Center).Padding(1.5, 6).Radius(9.5).
		Background(bgCol).Border(1, borderCol).Children(func() {
		ui.Text(c, label).FontSize(cvCrewText10).LineHeight(cvCrewLh10).FontWeight(600).TextColor(tone).NoWrap()
	})
}

// cvCrewMission renders a non-harness mission with a collapsible header,
// 1-line flow overview strip, and hierarchical delegation tree.
func (a *App) cvCrewMission(c *ui.Context, p *theme.Palette, mv *cvCrewMV) {
	m := mv.m
	expanded := a.cvCrewMissionOpen(mv)
	jumpLabel := i18n.T("chat.crew.jumpToWork", "View in thread")
	toggleLabel := i18n.T("chat.crew.collapseMission", "Collapse mission")
	if !expanded {
		toggleLabel = i18n.T("chat.crew.expandMission", "Expand mission")
	}

	hb := ui.ButtonBase(c.Key("mh-"+m.ID)).AlignItems(ui.Center).Gap(6).Padding(4, 5).Margin(0, -5, 0, -5).
		Radius(cvCrewRadiusLg).Label(toggleLabel)
	if hb.Hovered() {
		hb.Background(rowHover(p))
	}
	hb.Transition(colorFade(hoverDuration))
	var jump ui.Element
	hb.Children(func() {
		ch := ui.Icon(c, cvciChevronDown).Size(12, 12).TextColor(p.MutedForeground.Alpha(0.7)).Shrink(0)
		ch.Rotate(ch.AnimateWith(cvCrewRotKey{}, -90*(1-boolf(expanded)), cvHarnessRotate, twDefault))
		ui.Text(c, m.Title).FontSize(textSm).LineHeight(lhSm).FontWeight(600).TextColor(p.Foreground).
			Grow(1).Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…")
		ui.Row(c).Shrink(0).Gap(4).AlignItems(ui.Center).Children(func() {
			jump = cvCrewIconBtn(c, p, 22, 11, 0.6, jumpLabel)
			cvCrewStatusPill(c, p, m.Status, mv.status)
		})
	})
	switch {
	case jump.Valid() && jump.Clicked():
		a.cvCrewJump(m, nil)
	case hb.Clicked():
		a.cvCrewToggleMission(mv)
	}

	// Compact mission flow overview strip stays visible in both collapsed and expanded states.
	if len(mv.flow) > 0 {
		cvCrewFlowStrip(c, p, mv)
	}

	a.cvHarnessCollapse(c, "m:"+m.ID, expanded, func() {
		ui.Column(c).Padding(4, 0, 0, 0).Children(func() {
			if mv.objective != "" {
				ui.Text(c, mv.objective).FontSize(textXs).LineHeight(cvCrewLh5/textXs).TextColor(p.MutedForeground).
					MaxLines(2).Ellipsis("…").Margin(2, 0, 0, 0)
			}
			cvCrewMissionStats(c, p, mv)
			if len(mv.rows) > 0 {
				ui.Column(c).Gap(cvCrewRowGap).Margin(8, 0, 0, 0).Children(func() {
					for i := range mv.rows {
						a.cvCrewTreeRow(c, p, mv, &mv.rows[i], jumpLabel)
					}
				})
			}
		})
	})
}

func cvCrewFlowStrip(c *ui.Context, p *theme.Palette, mv *cvCrewMV) {
	ui.Row(c).Margin(6, 0, 0, 0).Padding(4.5, 7).Radius(radiusSm).
		Background(p.Muted.Alpha(0.28)).Border(1, p.Border.Alpha(0.35)).
		AlignItems(ui.Center).Wrap().GapX(4).GapY(3).Children(func() {
		if mv.flowFromLead {
			ui.Text(c, i18n.T("chat.crew.lead", "Lead")).FontSize(cvCrewText10).LineHeight(cvCrewLh10).
				FontWeight(600).TextColor(p.MutedForeground).NoWrap()
		}
		for i := range mv.flow {
			chip := &mv.flow[i]
			if i > 0 || mv.flowFromLead {
				if chip.arrow {
					ui.Icon(c, cvciArrowRight).Size(9.5, 9.5).TextColor(p.MutedForeground.Alpha(0.65)).Shrink(0)
				} else {
					ui.Text(c, "·").FontSize(cvCrewText11).LineHeight(cvCrewLh11).FontWeight(600).TextColor(p.MutedForeground.Alpha(0.7)).NoWrap()
				}
			}
			icSVG, icCol, spin := cvCrewStatusIcon(p, chip.status, false)
			ui.Row(c).AlignItems(ui.Center).Gap(3).Shrink(0).Children(func() {
				ic := ui.Icon(c, icSVG).Size(9.5, 9.5).TextColor(icCol).Shrink(0)
				if spin {
					cvCrewSpin(ic)
				}
				nameCol := p.Foreground.Alpha(0.88)
				if chip.status == "failed" || chip.status == "cancelled" {
					nameCol = cvCrewRed(p)
				}
				ui.Text(c, chip.name).FontSize(cvCrewText11).LineHeight(cvCrewLh11).FontWeight(500).
					TextColor(nameCol).MaxLines(1).Ellipsis("…").MaxWidth(120)
			})
		}
		if mv.flowMore > 0 {
			ui.Text(c, "+"+strconv.Itoa(mv.flowMore)).FontSize(cvCrewText10).LineHeight(cvCrewLh10).
				FontWeight(600).FontFeatures("tnum").TextColor(p.MutedForeground).NoWrap()
		}
	})
}

func cvCrewMissionStats(c *ui.Context, p *theme.Palette, mv *cvCrewMV) {
	m := mv.m
	ui.Row(c).Gap(10).Margin(6, 0, 0, 0).AlignItems(ui.Center).Wrap().Children(func() {
		if m.Summary.ActiveRuns > 0 {
			cvCrewCount(c, p, mv.nActive, i18n.T("chat.crew.running", "Running"), p.Foreground)
		}
		if m.Summary.CompletedRuns > 0 || (m.Summary.ActiveRuns == 0 && m.Summary.FailedRuns == 0) {
			cvCrewCount(c, p, mv.nDone, i18n.T("chat.crew.completed", "Done"), p.Foreground)
		}
		if m.Summary.FailedRuns > 0 {
			cvCrewCount(c, p, mv.nFailed, i18n.T("chat.crew.failed", "Failed"), cvCrewRed(p))
		}
		if len(mv.rows) > 0 {
			cvCrewCount(c, p, mv.nSteps, i18n.T("chat.crew.run", "Run"), p.MutedForeground)
		}
	})
}

func cvCrewCount(c *ui.Context, p *theme.Palette, n, label string, numCol ui.Color) {
	ui.Row(c).Gap(2.71).AlignItems(ui.Baseline).Children(func() {
		ui.Text(c, n).FontSize(textXs).LineHeight(lhXs).FontWeight(600).FontFeatures("tnum").TextColor(numCol)
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
	})
}

// cvCrewTreeRow draws one node in the delegation tree with quiet monochrome
// vertical/horizontal branch connectors on the left and a unified card on the right.
func (a *App) cvCrewTreeRow(c *ui.Context, p *theme.Palette, mv *cvCrewMV, row *cvCrewNode, jumpLabel string) {
	railCol := p.Border.Alpha(0.85)
	ui.Row(c.Key(row.key)).AlignItems(ui.Stretch).Children(func() {
		// Ancestor guide columns (0 .. visualDepth-2) + immediate elbow column (visualDepth-1).
		for k := 0; k < row.visualDepth; k++ {
			col := ui.Box(c).Width(cvCrewIndentW).Shrink(0)
			if k < row.visualDepth-1 {
				if k < len(row.guides) && row.guides[k] {
					col.Children(func() {
						ui.Box(c).Absolute().Left(cvCrewRailX).Top(0).Bottom(-cvCrewRowGap).Width(1).Background(railCol)
					})
				}
			} else {
				col.Children(func() {
					v := ui.Box(c).Absolute().Left(cvCrewRailX).Top(0).Width(1).Background(railCol)
					if row.railContinue {
						v.Bottom(-cvCrewRowGap)
					} else {
						v.Height(cvCrewElbowY + 0.5)
					}
					ui.Box(c).Absolute().Left(cvCrewRailX).Top(cvCrewElbowY).Width(cvCrewIndentW - cvCrewRailX).Height(1).Background(railCol)
				})
			}
		}

		// Node's own status icon column + child drop rail when this node has nested children.
		ui.Box(c).Width(cvCrewIndentW).Shrink(0).Children(func() {
			icSVG, icCol, spin := cvCrewStatusIcon(p, row.rawStatus, row.kind == cvCrewNodeHandoff)
			ic := ui.Icon(c, icSVG).Size(12, 12).TextColor(icCol).Absolute().Left(1.5).Top(cvCrewElbowY - 6)
			if spin {
				cvCrewSpin(ic)
			}
			if row.hasChildRail {
				ui.Box(c).Absolute().Left(cvCrewRailX).Top(cvCrewElbowY + 8).Bottom(-cvCrewRowGap).Width(1).Background(railCol)
			}
		})

		a.cvCrewNodeCard(c, p, mv, row, jumpLabel)
	})
}

// cvCrewNodeCard is one unified paired (handoff+run), standalone-run, or
// standalone-handoff card: header/summary jumps to the subagent card in chat
// while the chevron toggles full details inline without closing or jumping.
func (a *App) cvCrewNodeCard(c *ui.Context, p *theme.Palette, mv *cvCrewMV, row *cvCrewNode, jumpLabel string) {
	expanded := a.cvCrewNodeOpen(row.key)

	borderCol := p.Border.Alpha(0.45)
	if row.rawStatus == "failed" || row.rawStatus == "cancelled" {
		borderCol = cvCrewRed(p).Alpha(0.32)
	} else if row.rawStatus == "running" || row.rawStatus == "accepted" {
		borderCol = p.Foreground.Alpha(0.22)
	}

	frame := ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Margin(0, 0, 0, 2).
		Radius(cvCrewRadiusLg).Background(p.Muted.Alpha(0.18)).Border(1, borderCol).Clip()

	frame.Children(func() {
		head := ui.Column(c.Key("hd-"+row.key)).Padding(6, 8).Label(jumpLabel).Cursor(ui.CursorPointer)
		if head.Hovered() {
			head.Background(rowHover(p))
		}
		head.Transition(colorFade(hoverDuration))

		var jumpBtn, toggleBtn ui.Element
		head.Children(func() {
			// Row 1: [Handoff tag] [From →] AgentName [L5]   ...   Status  [↗]  [▸]
			ui.Row(c).Height(20).AlignItems(ui.Center).Gap(5).Children(func() {
				ui.Row(c).Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Center).Gap(4).Children(func() {
					if row.kind == cvCrewNodeHandoff {
						cvCrewTag(c, p, i18n.T("chat.crew.handoff", "Handoff"), false)
					}
					if row.fromLabel != "" {
						ui.Text(c, row.fromLabel).FontSize(cvCrewText11).LineHeight(cvCrewLh11).
							TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
						ui.Icon(c, cvciArrowRight).Size(10, 10).TextColor(p.MutedForeground.Alpha(0.65)).Shrink(0)
					}
					ui.Text(c, row.agentName).FontSize(textSm).LineHeight(lhSm).FontWeight(600).
						TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
					if row.depthBadge != "" {
						cvCrewTag(c, p, row.depthBadge, true)
					}
				})

				ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(3).Children(func() {
					ui.Text(c, row.statusLabel).FontSize(cvCrewText10).LineHeight(cvCrewLh10).
						FontWeight(500).TextColor(cvCrewTone(p, row.rawStatus)).NoWrap()
					jumpBtn = cvCrewIconBtn(c, p, 20, 10.5, 0.55, jumpLabel)
					if row.hasDetails {
						lbl := i18n.T("chat.crew.showDetails", "Show details")
						if expanded {
							lbl = i18n.T("chat.crew.hideDetails", "Hide details")
						}
						tb := ui.ButtonBase(c.Key("tg-"+row.key)).Size(20, 20).Radius(radiusMd).
							Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Label(lbl).Tooltip(lbl)
						fg := p.MutedForeground.Alpha(0.6)
						if tb.Hovered() {
							fg = p.Foreground
							tb.Background(p.Muted.Alpha(0.55))
						}
						tb.Transition(colorFade(hoverDuration))
						tb.Children(func() {
							ch := ui.Icon(c, cvciChevronRight).Size(10.5, 10.5).TextColor(fg)
							ch.Rotate(ch.AnimateWith(cvCrewRotKey{}, 90*boolf(expanded), cvHarnessRotate, twDefault))
						})
						toggleBtn = tb
					}
				})
			})

			// Row 2: Mode · [writeBack]   <spacer>   Timestamp
			if row.mode != "" || row.writeBack != "" || row.time != "" {
				ui.Row(c).AlignItems(ui.Center).Gap(5).Margin(2.5, 0, 0, 0).Children(func() {
					ui.Row(c).Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Center).Gap(5).Children(func() {
						if row.mode != "" {
							ui.Text(c, row.mode).FontSize(cvCrewText10).LineHeight(cvCrewLh10).
								TextColor(p.MutedForeground.Alpha(0.85)).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
						}
						if row.writeBack != "" {
							cvCrewTag(c, p, row.writeBack, true)
						}
					})
					if row.time != "" {
						ui.Text(c, row.time).FontSize(cvCrewText10).LineHeight(cvCrewLh10).
							FontFeatures("tnum").TextColor(p.MutedForeground.Alpha(0.65)).Shrink(0).NoWrap()
					}
				})
			}

			// Row 3: ONE concise goal/objective line (unclamped when expanded).
			if row.goal != "" {
				cvCrewPreviewText(c, row.goal, textXs, expanded, 2, p.MutedForeground, 4.5)
			}

			// Row 4: ONE deduplicated outcome/error preview with subtle left accent bar.
			if row.outcome != "" {
				barCol := p.Border.Alpha(0.9)
				outCol := p.Foreground.Alpha(0.84)
				switch row.rawStatus {
				case "completed":
					barCol = cvCrewGreen(p).Alpha(0.55)
				case "failed", "cancelled":
					barCol = cvCrewRed(p).Alpha(0.7)
					outCol = cvCrewRed(p)
				}
				ui.Column(c).Margin(4.5, 0, 0, 0).Padding(1, 0, 1, 7).
					BorderWidth(0, 0, 0, 2).BorderColor(barCol).Children(func() {
					cvCrewPreviewText(c, row.outcome, cvCrewText11, expanded, 2, outCol, 0)
				})
			}
		})

		switch {
		case toggleBtn.Valid() && toggleBtn.Clicked():
			a.cvCrewToggleNode(row.key)
		case jumpBtn.Valid() && jumpBtn.Clicked():
			a.cvCrewJump(mv.m, row.jump)
		case head.Clicked():
			a.cvCrewJump(mv.m, row.jump)
		}

		// Expanded details drawer: extra fields only (deliverable, distinct input, model, artifacts).
		hasDrawer := row.deliverable != "" || row.inputDetail != "" || row.model != "" || row.artifacts != ""
		if hasDrawer {
			a.cvHarnessCollapse(c, "nd:"+row.key, expanded, func() {
				ui.Column(c).Padding(6, 8, 7, 8).Gap(5).
					BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(0.4)).Children(func() {
					if row.deliverable != "" {
						cvCrewDetailField(c, p, i18n.T("chat.crew.deliverable", "Deliverable"), row.deliverable, false)
					}
					if row.inputDetail != "" {
						cvCrewDetailField(c, p, i18n.T("chat.crew.input", "Input"), row.inputDetail, false)
					}
					if row.artifacts != "" {
						cvCrewDetailField(c, p, i18n.T("chat.crew.artifacts", "Artifacts"), row.artifacts, true)
					}
					if row.model != "" {
						cvCrewDetailField(c, p, i18n.T("chat.crew.model", "Model"), row.model, true)
					}
				})
			})
		}
	})
}

func cvCrewTag(c *ui.Context, p *theme.Palette, text string, mono bool) {
	ui.Row(c).Shrink(0).Padding(1, 4.5).Radius(radiusXs).Background(p.Muted.Alpha(0.55)).Children(func() {
		t := ui.Text(c, text).FontSize(cvCrewText10).LineHeight(cvCrewLh10).FontWeight(500).
			TextColor(p.MutedForeground).NoWrap()
		if mono {
			t.Font(theme.FontMono)
		}
	})
}

func cvCrewDetailField(c *ui.Context, p *theme.Palette, label, val string, mono bool) {
	ui.Column(c).Gap(1.5).Children(func() {
		ui.Text(c, label).FontSize(cvCrewText10).LineHeight(cvCrewLh10).FontWeight(600).
			TextColor(p.MutedForeground.Alpha(0.75))
		t := ui.Text(c, val).FontSize(cvCrewText11).LineHeight(cvCrewLh5 / cvCrewText11).
			TextColor(p.Foreground.Alpha(0.82)).Wrap()
		if mono {
			t.Font(theme.FontMono)
		}
	})
}

func cvCrewPreviewText(c *ui.Context, s string, size float32, expanded bool, maxLines int, col ui.Color, mt float32) {
	if s == "" {
		return
	}
	t := ui.Text(c, s).FontSize(size).LineHeight(cvCrewLh5/size).TextColor(col).Margin(mt, 0, 0, 0)
	if expanded {
		t.Wrap()
	} else {
		t.MaxLines(maxLines).Ellipsis("…")
	}
}

// cvCrewTrim is a string's first n runes (grade.feedback.slice(0, 100)).
func cvCrewTrim(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}
