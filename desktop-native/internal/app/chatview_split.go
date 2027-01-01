package app

// chatview_split.go ports the renderer's split panes: ChatSplitHost.tsx
// (the routed conversation plus the panes split off it, nested in rows and
// columns, with dividers that resize them), lib/chatSplit.ts and
// lib/chatSplitTrees.ts (the tree model and its persistence), the pane
// drop zone of Chat.tsx / useThreadSplitDropZone.ts, and the helpers the
// sidebar rows use (ThreadSplitPartnerLine.tsx, ThreadRowEndButton.tsx).
//
// Each split pane is a full conversation: the same a.chat list and
// composer as the routed pane, over its own thread state entered through
// the same entry-fence + fetch path as openThread (CLAUDE.md rule 8; the
// ledger merges live writes, nothing replaces live state). The chat view's
// per-routed-thread UI state (a.cv, the composer's context-usage key, the
// model menu) is swapped per pane while it builds, as Electron gives each
// pane its own jotai store.

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	// cvSplitMinPane is MIN_PANE_PX (280px) in DIPs: no pane shrinks under
	// it along its split axis.
	cvSplitMinPane = 280 * 0.8125
	// cvSplitEdgeBand is EDGE_BAND: the share of a side that drops there.
	cvSplitEdgeBand = 0.3
	// cvSplitTreesKey is CHAT_SPLIT_TREES_STORAGE_KEY in cvLocal.
	cvSplitTreesKey = "alma:chat-split-trees"
	// The single-axis group list the trees replaced, and the
	// one-partner-per-thread map before that: read once and converted.
	cvSplitFlatKey   = "alma:chat-split-groups"
	cvSplitLegacyKey = "alma:chat-split-pairs"
	// cvSplitMaxVisible bounds the panes one branch shows (maxPanesFor at
	// any real window size is far below it).
	cvSplitMaxVisible = 16
	// cvSplitLift is how far the split host reaches up into the title
	// strip: Electron's panes start 39 DIPs down, under the TitleBar.
	cvSplitLift = topBarH - 39
)

// cvSplitDrag is the value a sidebar row drags (Element.Drag) to open its
// thread as a split: ThreadID for a thread row, NewThread (with the
// project's WorkspaceID, "" for none) for a project's "+".
type cvSplitDrag struct {
	ThreadID    string
	NewThread   bool
	WorkspaceID string
	// w8_dnd.go: the reference token a row or chip carries (a composer
	// takes it as an @ mention); URI "" for a new conversation.
	URI, Kind, Label string
}

// cvSplitNode is ChatSplitNode: a thread id (br nil) or a branch.
type cvSplitNode struct {
	id string
	br *cvSplitBranch
}

// cvSplitBranch is ChatSplitBranch. ratios always holds one normalized
// share per child, so frames read it without allocating.
type cvSplitBranch struct {
	axis     string // "row" | "column"
	children []cvSplitNode
	ratios   []float64

	// view state
	x, y     float32 // the branch's box last frame, in window DIPs
	w, h     float32
	drag     int       // the divider being dragged + 1; 0 = none
	dragAcc  float32   // pointer travel along the axis since the press
	dragFrom []float64 // the visible shares at the press
	live     []float64 // the visible shares while the divider moves
	vis      []float64 // scratch: the visible shares, normalized
}

// cvSplitPane is one thread's pane: the thread state it entered and the
// chat view state it owns while it is not the routed pane.
type cvSplitPane struct {
	ts *threadState

	cv            cvState
	ctxKey        string
	modelMenuOpen bool
	modelFilter   string
	modelMenuH    float32
	modelPres     presence
	// the composer's last entered thread (cmpEnter): shared, each pane's
	// build entered its own thread every frame, closing the model menu
	// and dropping a queued message's edit (Discord: wembyfmvp)
	cmpLastKey string
	// per-pane typing/retry/compaction state (y2Sync): shared, two visible
	// panes reset a.y2 every frame and spammed GET context-usage at 60-120Hz.
	y2 y2State

	// in is true while the pane's state is swapped in, and outer the pane
	// that was then (App.cvPane)
	in    bool
	outer *cvSplitPane
}

// cvSplitBranchKey keys a child slot holding a nested branch by its first
// pane, as childKey's `${leavesOf(node)[0]}/`.
type cvSplitBranchKey struct{ pane any }

type cvSplitPartner struct {
	ver    int
	sig    int
	title  string
	column bool
	ok     bool
}

// cvSplitState is the window's split trees (useChatSplitTrees) and panes.
type cvSplitState struct {
	loaded bool
	trees  []*cvSplitBranch
	ver    int // bumps on every change of trees
	panes  map[string]*cvSplitPane

	// prune signature: the thread list and tombstones last checked
	pruneThreads, pruneGone int
	pruneFirst              *api.Thread
	pruneVer                int
	pruneCur                string

	// the pane drop zone: which pane a split drag is over, and the side
	dropPane, dropZone string

	partners map[string]*cvSplitPartner
}

// ---- tree model (lib/chatSplit.ts, lib/chatSplitTrees.ts) ----

func cvSplitAxisOf(side string) string {
	if side == "left" || side == "right" {
		return "row"
	}
	return "column"
}

func cvSplitBefore(side string) bool { return side == "left" || side == "top" }

func cvSplitSideOK(side string) bool {
	return side == "left" || side == "right" || side == "top" || side == "bottom"
}

// cvSplitZoneAt is splitZoneAt over the sides allowed (left, right, top,
// bottom): the nearest edge within its band, or "".
func cvSplitZoneAt(x, y, w, h float32, allowed [4]bool) string {
	if w <= 0 || h <= 0 || x < 0 || y < 0 || x > w || y > h {
		return ""
	}
	dist := [4]float32{x, w - x, y, h - y}
	band := [4]float32{w * cvSplitEdgeBand, w * cvSplitEdgeBand, h * cvSplitEdgeBand, h * cvSplitEdgeBand}
	names := [4]string{"left", "right", "top", "bottom"}
	best := -1
	for i := range 4 {
		if !allowed[i] || dist[i] >= band[i] {
			continue
		}
		if best < 0 || dist[i] < dist[best] {
			best = i
		}
	}
	if best < 0 {
		return ""
	}
	return names[best]
}

func cvSplitMaxPanes(total, min float32) int {
	if total <= 0 || min <= 0 {
		return 2
	}
	return max(2, int(total/min))
}

func cvSplitVisibleRange(count, routed, capacity int) (int, int) {
	if count <= capacity {
		return 0, count
	}
	routed = min(max(routed, 0), count-1)
	start := max(0, routed-capacity+1)
	return start, min(count, start+capacity)
}

// cvSplitNormalize is normalizeRatios into dst (reused when it has room).
func cvSplitNormalize(dst, ratios []float64, count int) []float64 {
	dst = dst[:0]
	ok := len(ratios) == count
	sum := 0.0
	for _, r := range ratios {
		if !(r > 0) || r != r || r > 1e300 {
			ok = false
		}
		sum += r
	}
	if !ok || sum <= 0 {
		for range count {
			dst = append(dst, 1/float64(count))
		}
		return dst
	}
	for _, r := range ratios {
		dst = append(dst, r/sum)
	}
	return dst
}

// cvSplitResize is resizeSplitRatios into dst: only the pair around the
// divider moves, neither under min.
func cvSplitResize(dst, ratios []float64, index int, delta, total, minPx float32) []float64 {
	dst = append(dst[:0], ratios...)
	if index < 0 || index+1 >= len(ratios) {
		return dst
	}
	pair := ratios[index] + ratios[index+1]
	m := 0.0
	if total > 0 {
		m = float64(minPx / total)
	}
	if pair < m*2 {
		return dst
	}
	first := min(pair-m, max(m, ratios[index]+float64(delta)))
	dst[index], dst[index+1] = first, pair-first
	return dst
}

func cvSplitHas(n cvSplitNode, id string) bool {
	if n.br == nil {
		return n.id == id
	}
	for _, ch := range n.br.children {
		if cvSplitHas(ch, id) {
			return true
		}
	}
	return false
}

func cvSplitLeaves(n cvSplitNode, out []string) []string {
	if n.br == nil {
		return append(out, n.id)
	}
	for _, ch := range n.br.children {
		out = cvSplitLeaves(ch, out)
	}
	return out
}

func cvSplitFirstLeaf(n cvSplitNode) string {
	for n.br != nil {
		n = n.br.children[0]
	}
	return n.id
}

func cvSplitTreeOf(trees []*cvSplitBranch, id string) *cvSplitBranch {
	if id == "" {
		return nil
	}
	for _, t := range trees {
		if cvSplitHas(cvSplitNode{br: t}, id) {
			return t
		}
	}
	return nil
}

// cvSplitContainerOf is containerOf: the branch holding id, and where.
func cvSplitContainerOf(b *cvSplitBranch, id string) (*cvSplitBranch, int) {
	for i, ch := range b.children {
		if ch.br == nil {
			if ch.id == id {
				return b, i
			}
			continue
		}
		if found, j := cvSplitContainerOf(ch.br, id); found != nil {
			return found, j
		}
	}
	return nil, -1
}

func cvSplitPair(axis string, before bool, anchor, id string) *cvSplitBranch {
	ch := []cvSplitNode{{id: anchor}, {id: id}}
	if before {
		ch[0], ch[1] = ch[1], ch[0]
	}
	return &cvSplitBranch{axis: axis, children: ch, ratios: []float64{0.5, 0.5}}
}

// cvSplitInsert is insertPane: id beside anchor on side, nested next to
// it, moved there if it was elsewhere.
func cvSplitInsert(trees []*cvSplitBranch, anchor, id, side string) []*cvSplitBranch {
	if anchor == "" || id == "" || anchor == id || !cvSplitSideOK(side) {
		return trees
	}
	axis, before := cvSplitAxisOf(side), cvSplitBefore(side)
	if cur := cvSplitTreeOf(trees, anchor); cur != nil {
		if br, i := cvSplitContainerOf(cur, anchor); br != nil && br.axis == axis {
			j := i + 1
			if before {
				j = i - 1
			}
			if j >= 0 && j < len(br.children) && br.children[j].br == nil && br.children[j].id == id {
				return trees
			}
		}
	}
	base := cvSplitRemove(trees, id)
	tree := cvSplitTreeOf(base, anchor)
	if tree == nil {
		return append(base, cvSplitPair(axis, before, anchor, id))
	}
	br, i := cvSplitContainerOf(tree, anchor)
	if br == nil {
		return base
	}
	if br.axis == axis {
		at := i + 1
		if before {
			at = i
		}
		cvSplitWithChild(br, at, cvSplitNode{id: id})
	} else {
		br.children[i] = cvSplitNode{br: cvSplitPair(axis, before, anchor, id)}
	}
	// [...base.filter(t => t !== tree), next]
	out := make([]*cvSplitBranch, 0, len(base))
	for _, t := range base {
		if t != tree {
			out = append(out, t)
		}
	}
	return append(out, tree)
}

// cvSplitWithChild is withChild: the new child takes 1/n, the others
// scale down to make room.
func cvSplitWithChild(b *cvSplitBranch, at int, n cvSplitNode) {
	ratios := cvSplitNormalize(nil, b.ratios, len(b.children))
	b.children = append(b.children, cvSplitNode{})
	copy(b.children[at+1:], b.children[at:])
	b.children[at] = n
	share := 1 / float64(len(b.children))
	scaled := make([]float64, 0, len(b.children))
	for i, r := range ratios {
		if i == at {
			scaled = append(scaled, share)
		}
		scaled = append(scaled, r*(1-share))
	}
	if at == len(ratios) {
		scaled = append(scaled, share)
	}
	b.ratios = scaled
	b.drag, b.live = 0, nil
}

// cvSplitRemove is removePane: id leaves its tree; a branch left with one
// child collapses into its parent, and a tree left with one pane dissolves.
func cvSplitRemove(trees []*cvSplitBranch, id string) []*cvSplitBranch {
	tree := cvSplitTreeOf(trees, id)
	if tree == nil {
		return trees
	}
	out := make([]*cvSplitBranch, 0, len(trees))
	for _, t := range trees {
		if t != tree {
			out = append(out, t)
		}
	}
	if n, ok := cvSplitPrune(cvSplitNode{br: tree}, id); ok && n.br != nil {
		out = append(out, n.br)
	}
	return out
}

func cvSplitPrune(n cvSplitNode, id string) (cvSplitNode, bool) {
	if n.br == nil {
		return n, n.id != id
	}
	b := n.br
	ratios := cvSplitNormalize(nil, b.ratios, len(b.children))
	var kept []cvSplitNode
	var keptR []float64
	for i, ch := range b.children {
		next, ok := cvSplitPrune(ch, id)
		if !ok {
			continue
		}
		if next.br != nil && next.br.axis == b.axis {
			inner := cvSplitNormalize(nil, next.br.ratios, len(next.br.children))
			for j, g := range next.br.children {
				kept = append(kept, g)
				keptR = append(keptR, ratios[i]*inner[j])
			}
			continue
		}
		kept = append(kept, next)
		keptR = append(keptR, ratios[i])
	}
	switch len(kept) {
	case 0:
		return cvSplitNode{}, false
	case 1:
		return kept[0], true
	}
	return cvSplitNode{br: &cvSplitBranch{axis: b.axis, children: kept, ratios: cvSplitNormalize(nil, keptR, len(kept))}}, true
}

// ---- persistence (createChatSplitTreeStore over cvLocal) ----

func (n cvSplitNode) MarshalJSON() ([]byte, error) {
	if n.br == nil {
		return json.Marshal(n.id)
	}
	return json.Marshal(struct {
		Axis     string        `json:"axis"`
		Children []cvSplitNode `json:"children"`
		Ratios   []float64     `json:"ratios,omitempty"`
	}{n.br.axis, n.br.children, n.br.ratios})
}

// cvSplitParse is parseChatSplitTrees: valid branches (isBranch: an
// axis that turns at every level, two or more children, positive ratios)
// whose panes are unique across all trees.
func cvSplitParse(raw string) []*cvSplitBranch {
	var vals []json.RawMessage
	if raw == "" || json.Unmarshal([]byte(raw), &vals) != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []*cvSplitBranch
	for _, v := range vals {
		b := cvSplitParseBranch(v, "")
		if b == nil {
			continue
		}
		leaves := cvSplitLeaves(cvSplitNode{br: b}, nil)
		dup := false
		mine := map[string]bool{}
		for _, l := range leaves {
			if seen[l] || mine[l] {
				dup = true
			}
			mine[l] = true
		}
		if dup {
			continue
		}
		for _, l := range leaves {
			seen[l] = true
		}
		out = append(out, b)
	}
	return out
}

func cvSplitParseBranch(raw json.RawMessage, parentAxis string) *cvSplitBranch {
	var v struct {
		Axis     string            `json:"axis"`
		Children []json.RawMessage `json:"children"`
		Ratios   *[]any            `json:"ratios"`
	}
	if json.Unmarshal(raw, &v) != nil || (v.Axis != "row" && v.Axis != "column") || v.Axis == parentAxis || len(v.Children) < 2 {
		return nil
	}
	b := &cvSplitBranch{axis: v.Axis}
	for _, ch := range v.Children {
		var id string
		if json.Unmarshal(ch, &id) == nil {
			if id == "" {
				return nil
			}
			b.children = append(b.children, cvSplitNode{id: id})
			continue
		}
		inner := cvSplitParseBranch(ch, v.Axis)
		if inner == nil {
			return nil
		}
		b.children = append(b.children, cvSplitNode{br: inner})
	}
	var ratios []float64
	if v.Ratios != nil {
		if len(*v.Ratios) != len(b.children) {
			return nil
		}
		for _, r := range *v.Ratios {
			f, ok := r.(float64)
			if !ok || !(f > 0) || f > 1e300 {
				return nil
			}
			ratios = append(ratios, f)
		}
	}
	b.ratios = cvSplitNormalize(nil, ratios, len(b.children))
	return b
}

func (a *App) cvSplitLoad() {
	s := &a.cvs
	if s.loaded {
		return
	}
	s.loaded = true
	s.ver++
	// loadInitial: the current key wins; otherwise the older layouts are
	// converted once and removed.
	if raw, ok := cvLocalGet(cvSplitTreesKey); ok {
		s.trees = cvSplitParse(raw)
		return
	}
	flat, okFlat := cvLocalGet(cvSplitFlatKey)
	legacy, okLegacy := cvLocalGet(cvSplitLegacyKey)
	if !okFlat && !okLegacy {
		return
	}
	if okFlat {
		s.trees = cvSplitFromFlat(flat)
	} else {
		s.trees = cvSplitFromPairs(legacy)
	}
	if len(s.trees) > 0 {
		cvLocalSet(cvSplitTreesKey, cvSplitJSON(s.trees))
	}
	cvSplitLocalDel(cvSplitFlatKey, cvSplitLegacyKey)
}

// cvSplitFromFlat is treesFromFlatGroups: [{axis, panes, ratios?}] read
// as branches of that axis, through the same validation as the trees.
func cvSplitFromFlat(raw string) []*cvSplitBranch {
	var vals []json.RawMessage
	if raw == "" || json.Unmarshal([]byte(raw), &vals) != nil {
		return nil
	}
	conv := make([]json.RawMessage, 0, len(vals))
	for _, v := range vals {
		var m map[string]json.RawMessage
		if json.Unmarshal(v, &m) != nil || m == nil {
			continue
		}
		out := map[string]json.RawMessage{"axis": m["axis"], "children": m["panes"]}
		if r, ok := m["ratios"]; ok {
			out["ratios"] = r
		}
		if b, err := json.Marshal(out); err == nil {
			conv = append(conv, b)
		}
	}
	b, err := json.Marshal(conv)
	if err != nil {
		return nil
	}
	return cvSplitParse(string(b))
}

// cvSplitFromPairs is treesFromLegacyPairs: {id: {partnerId, side,
// ratio?}} in key order, each unseen pair a two-pane branch on its side.
func cvSplitFromPairs(raw string) []*cvSplitBranch {
	d := json.NewDecoder(bytes.NewReader([]byte(raw)))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	seen := map[string]bool{}
	var out []*cvSplitBranch
	for d.More() {
		tok, err := d.Token()
		if err != nil {
			return out
		}
		id, _ := tok.(string)
		var pair struct {
			PartnerID any `json:"partnerId"`
			Side      any `json:"side"`
			Ratio     any `json:"ratio"`
		}
		if d.Decode(&pair) != nil {
			// A non-object value: skip it and carry on.
			continue
		}
		partner, _ := pair.PartnerID.(string)
		side, _ := pair.Side.(string)
		if seen[id] || partner == "" || partner == id || seen[partner] || !cvSplitSideOK(side) {
			continue
		}
		children := []cvSplitNode{{id: id}, {id: partner}}
		if cvSplitBefore(side) {
			children[0], children[1] = children[1], children[0]
		}
		var ratios []float64
		if own, ok := pair.Ratio.(float64); ok && own > 0 && own < 1 {
			if children[0].id == id {
				ratios = []float64{own, 1 - own}
			} else {
				ratios = []float64{1 - own, own}
			}
		}
		seen[id], seen[partner] = true, true
		out = append(out, &cvSplitBranch{axis: cvSplitAxisOf(side), children: children, ratios: cvSplitNormalize(nil, ratios, 2)})
	}
	return out
}

// cvSplitJSON is the stored form of trees.
func cvSplitJSON(trees []*cvSplitBranch) string {
	nodes := make([]cvSplitNode, len(trees))
	for i, t := range trees {
		nodes[i] = cvSplitNode{br: t}
	}
	b, err := json.Marshal(nodes)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// cvSplitLocalDel is storage.removeItem over cvLocal.
func cvSplitLocalDel(keys ...string) {
	cvLocalGet("") // loads
	cvLocal.mu.Lock()
	n := len(cvLocal.m)
	for _, k := range keys {
		delete(cvLocal.m, k)
	}
	n -= len(cvLocal.m)
	cvLocal.mu.Unlock()
	if n > 0 {
		cvLocalChanged()
	}
}

// cvSplitSet stores next and remembers it (store.set).
func (a *App) cvSplitSet(next []*cvSplitBranch) {
	a.cvSplitLoad()
	s := &a.cvs
	s.trees = next
	s.ver++
	// An empty layout removes the key, as the store does.
	if len(next) == 0 {
		cvSplitLocalDel(cvSplitTreesKey)
	} else {
		cvLocalSet(cvSplitTreesKey, cvSplitJSON(next))
	}
	if a.win != nil {
		a.win.Invalidate()
	}
}

// ---- actions ----

// cvOpenSplit opens threadID beside the routed thread, on side "left",
// "right", "bottom" (or "top"): the sidebar's drag source and its menu.
func (a *App) cvOpenSplit(threadID, side string) {
	a.cvSplitDrop(a.current, threadID, side)
}

// cvSplitCanOpen is canSplit for the routed pane: whether threadID fits
// on side of it.
func (a *App) cvSplitCanOpen(threadID, side string) bool {
	return a.cvSplitCan(a.current, side, threadID)
}

// cvSplitDrop is dropThread: threadID beside anchor.
func (a *App) cvSplitDrop(anchor, threadID, side string) {
	if anchor == "" || threadID == "" || anchor == threadID || !cvSplitSideOK(side) {
		return
	}
	a.cvSplitLoad()
	next := cvSplitInsert(a.cvs.trees, anchor, threadID, side)
	a.cvSplitSet(next)
}

// cvSplitClose is closePane: the pane leaves its group (a group of two
// dissolves); the thread itself stays. The sidebar row's ungroup.
func (a *App) cvSplitClose(threadID string) {
	a.cvSplitLoad()
	if cvSplitTreeOf(a.cvs.trees, threadID) == nil {
		return
	}
	a.cvSplitSet(cvSplitRemove(a.cvs.trees, threadID))
}

// cvSplitUngroupLabel is ThreadRowEndButton's: whether threadID opens in
// a split, and the button's label (leave a group of three or more,
// ungroup a pair).
func (a *App) cvSplitUngroupLabel(threadID string) (string, bool) {
	a.cvSplitLoad()
	t := cvSplitTreeOf(a.cvs.trees, threadID)
	if t == nil {
		return "", false
	}
	if cvSplitCount(cvSplitNode{br: t}) > 2 {
		return i18n.T("chat.splitPane.leaveGroup", "Leave split group"), true
	}
	return i18n.T("chat.splitPane.ungroup", "Ungroup split"), true
}

func cvSplitCount(n cvSplitNode) int {
	if n.br == nil {
		return 1
	}
	c := 0
	for _, ch := range n.br.children {
		c += cvSplitCount(ch)
	}
	return c
}

// cvSplitDropNew is openNewThreadBeside: a new conversation in the
// project, split beside anchor once it has joined the thread list.
func (a *App) cvSplitDropNew(anchor, workspaceID, side string) {
	c := a.client
	if c == nil || anchor == "" {
		return
	}
	body := map[string]any{"title": api.NewThreadTitle}
	if workspaceID != "" {
		body["workspaceId"] = workspaceID
	}
	if m := a.pickModel(); m != "" {
		body["model"] = m
	}
	go func() {
		t, err := c.CreateThread(a.ctx, body)
		a.update(func() {
			if err != nil {
				return // nothing was split; the pane stays as it was
			}
			a.mergeThreadMeta(*t)
			a.cvSplitDrop(anchor, t.ID, side)
		})
	}()
}

// cvSplitSend submits a pane's composer to its own thread: the composer
// keys by the thread it was built for, which in a split pane is not the
// routed one.
func (a *App) cvSplitSend(key, text string) {
	if key != "" && key != a.current && a.client != nil && a.socket != nil {
		a.sendTo(key, text)
		return
	}
	a.send(text)
}

// cvSplitCan is canSplit: room for threadID on side of anchor, one more
// pane along its container when they line up that way, else two panes'
// worth across it for the pair the anchor's slot would become.
func (a *App) cvSplitCan(anchor, side, threadID string) bool {
	if anchor == "" || threadID == anchor {
		return false
	}
	a.cvSplitLoad()
	return cvSplitRoom(a.cvs.trees, a.current, anchor, side, threadID)
}

// cvSplitRoom is cvSplitCan over trees, with current the routed pane.
func cvSplitRoom(trees []*cvSplitBranch, current, anchor, side, threadID string) bool {
	tree := cvSplitTreeOf(trees, current)
	if tree == nil {
		return true
	}
	br, _ := cvSplitContainerOf(tree, anchor)
	if br == nil {
		return true
	}
	axis := cvSplitAxisOf(side)
	along := br.h
	if axis == "row" {
		along = br.w
	}
	if br.axis != axis {
		return along >= 2*cvSplitMinPane
	}
	siblings := len(br.children)
	for _, ch := range br.children {
		if ch.br == nil && ch.id == threadID {
			siblings--
			break
		}
	}
	return siblings < cvSplitMaxPanes(along, cvSplitMinPane)
}

// cvSplitPrune closes members the window knows are gone: deleted threads
// (thread_deleted tombstones), and members of the routed tree the loaded
// thread list does not know. Only when the list, the tombstones, the
// trees or the route changed.
func (a *App) cvSplitPrune() {
	s := &a.cvs
	var first *api.Thread
	if len(a.threads) > 0 {
		first = &a.threads[0]
	}
	if s.pruneThreads == len(a.threads) && s.pruneFirst == first && s.pruneGone == len(a.goneThreads) &&
		s.pruneVer == s.ver && s.pruneCur == a.current {
		return
	}
	next := s.trees
	for {
		gone := ""
		for _, t := range next {
			for _, id := range cvSplitLeaves(cvSplitNode{br: t}, nil) {
				if a.goneThreads[id] {
					gone = id
				}
			}
		}
		if gone == "" {
			break
		}
		next = cvSplitRemove(next, gone)
	}
	if tree := cvSplitTreeOf(next, a.current); tree != nil && a.threadsReady && len(a.threads) > 0 {
		for _, id := range cvSplitLeaves(cvSplitNode{br: tree}, nil) {
			if a.threadByID(id) == nil {
				next = cvSplitRemove(next, id)
			}
		}
	}
	if len(next) != len(s.trees) || cvSplitChanged(next, s.trees) {
		a.cvSplitSet(next)
	}
	s.pruneThreads, s.pruneFirst, s.pruneGone, s.pruneVer, s.pruneCur = len(a.threads), first, len(a.goneThreads), s.ver, a.current
}

func cvSplitChanged(x, y []*cvSplitBranch) bool {
	for i := range x {
		if x[i] != y[i] {
			return true
		}
	}
	return false
}

// ---- host (ChatSplitHost) ----

func (a *App) cvSplitPaneOf(id string) *cvSplitPane {
	s := &a.cvs
	if s.panes == nil {
		s.panes = map[string]*cvSplitPane{}
	}
	pc := s.panes[id]
	if pc == nil {
		pc = &cvSplitPane{}
		s.panes[id] = pc
	}
	return pc
}

// cvSplitHost is the main pane under the title bar: the routed thread's
// tree when it has one (opening any member brings the whole layout back),
// else body alone. body builds one conversation: the list and composer
// for ts.
func (a *App) cvSplitHost(c *ui.Context, p *theme.Palette, body func(ts *threadState)) {
	a.cvSplitLoad()
	a.cvSplitPrune()
	tree := cvSplitTreeOf(a.cvs.trees, a.current)
	if tree == nil {
		body(a.state(a.current))
		a.cvSplitForget(nil)
		return
	}
	a.cvSplitForget(tree)
	// The host starts under Electron's 39px-high title row, 8 DIPs into
	// the native strip (topBarH); the routed pane pads that back.
	// Under QQ 2006 each split pane is its own independent floating window
	// sitting below the 30px top metallic tab strip with no lift overlap.
	lift := float32(cvSplitLift)
	if qq2006On() {
		lift = 0
	}
	ui.Column(c).Grow(1).FillWidth().Margin(lift*-1, 0, 0, 0).Children(func() {
		a.cvSplitBranch(c, p, tree, true, body)
	})
}

// cvSplitForget drops the panes of threads no longer in the shown tree.
func (a *App) cvSplitForget(tree *cvSplitBranch) {
	s := &a.cvs
	if len(s.panes) == 0 {
		return
	}
	for id := range s.panes {
		if tree == nil || !cvSplitHas(cvSplitNode{br: tree}, id) {
			delete(s.panes, id)
		}
	}
}

// cvSplitBranch is SplitBranchFrame: the branch's children in order with
// a divider between each pair. When more children than fit along the axis
// (MIN_PANE_PX each), only as many as fit show, the routed one among them.
func (a *App) cvSplitBranch(c *ui.Context, p *theme.Palette, b *cvSplitBranch, topRight bool, body func(ts *threadState)) {
	f := &splitFrame{
		current: a.current,
		lift:    cvSplitLift,
		top:     true,
		key:     func(id string) any { return a.cvSplitPaneOf(id) },
		store:   func() { a.cvSplitSet(a.cvs.trees) },
	}
	f.leaf = func(c *ui.Context, p *theme.Palette, id string, tr bool) { a.cvSplitLeaf(c, p, id, tr, f.top, body) }
	a.splitBranch(c, p, b, topRight, f)
	a.artAgentsSyncSplitFocus(false, f.leaves)
}

// cvSplitShowsThread reports whether threadID is visible in the currently
// shown split tree alongside a.current.
func (a *App) cvSplitShowsThread(threadID string) bool {
	if threadID == "" || a.current == "" {
		return false
	}
	tree := cvSplitTreeOf(a.cvs.trees, a.current)
	return tree != nil && cvSplitHas(cvSplitNode{br: tree}, threadID)
}

// splitLeafEl pairs a rendered split leaf's id with its container element
// so the Subagents dock can follow whichever pane is focused or clicked.
type splitLeafEl struct {
	id string
	el ui.Element
}

// splitFrame is what a split host hands splitBranch: the pane routed to
// (kept in view when not all fit), the key a pane's slot builds under, how
// a leaf builds, and what stores the trees after a divider moved. Alma's
// threads (cvSplitHost) and herdr's chats (hdc_split.go) share it.
type splitFrame struct {
	current string
	// lift is how far the host reaches up past the header's hairline;
	// dividers at the top start under it rather than poke through it.
	lift   float32
	top    bool // the branch or leaf being built touches the host's top
	key    func(id string) any
	leaf   func(c *ui.Context, p *theme.Palette, id string, topRight bool)
	store  func()
	leaves []splitLeafEl
}

// splitBranch builds b for f (cvSplitBranch).
func (a *App) splitBranch(c *ui.Context, p *theme.Palette, b *cvSplitBranch, topRight bool, f *splitFrame) {
	row := b.axis == "row"
	var box ui.Element
	if row {
		box = ui.Row(c)
	} else {
		box = ui.Column(c)
	}
	box.Fill().AlignItems(ui.Stretch)
	if r := box.Bounds(); r.W > 0 {
		b.x, b.y, b.w, b.h = r.X, r.Y, r.W, r.H
	}
	along := b.h
	if row {
		along = b.w
	}
	count := len(b.children)
	capacity := count
	if along > 0 {
		capacity = cvSplitMaxPanes(along, cvSplitMinPane)
	}
	routed := 0
	for i, ch := range b.children {
		if cvSplitHas(ch, f.current) {
			routed = i
			break
		}
	}
	start, end := cvSplitVisibleRange(count, routed, capacity)
	if end-start > cvSplitMaxVisible {
		end = start + cvSplitMaxVisible
	}
	ratios := b.ratios
	if start > 0 || end < count {
		b.vis = cvSplitNormalize(b.vis, b.ratios[start:end], end-start)
		ratios = b.vis
	}
	if b.drag > 0 && len(b.live) == end-start {
		ratios = b.live
	} else if b.drag > 0 {
		b.drag, b.live = 0, nil
	}
	n := end - start
	top := f.top
	var liftTop float32
	if top {
		liftTop = f.lift
	}
	box.Children(func() {
		var lines [cvSplitMaxVisible]ui.Element
		for k := range n {
			ch := b.children[start+k]
			if k > 0 {
				line := ui.Box(c).Shrink(0)
				if row {
					// Stretched by the row (not FillHeight), so a top
					// margin shortens it rather than pushing it down.
					line.Width(0.8125).Margin(liftTop, 0, 0, 0)
				} else {
					line.Height(0.8125).FillWidth()
				}
				lines[k] = line
			}
			// The top-right slot of a row is its last child; of a column, its first.
			tr := topRight && ((row && k == n-1) || (!row && k == 0))
			cell := ui.Box(c.Key(cvSplitBranchKey{f.key(cvSplitFirstLeaf(ch))}))
			if ch.br == nil {
				cell = ui.Box(c.Key(f.key(ch.id)))
			}
			cell.BasisPercent(float32(ratios[k] * 100)).Grow(0).Shrink(0).Clip()
			if row {
				cell.FillHeight().MinWidth(0)
			} else {
				cell.FillWidth().MinHeight(0)
			}
			cell.Children(func() {
				f.top = top && (row || k == 0)
				if ch.br != nil {
					a.splitBranch(c, p, ch.br, tr, f)
				} else {
					f.leaf(c, p, ch.id, tr)
				}
				f.top = top
			})
			if ch.br == nil {
				f.leaves = append(f.leaves, splitLeafEl{id: ch.id, el: cell})
			}
		}
		// The dividers' hit areas, wider than the hairlines they draw and
		// over both neighbours.
		cum := 0.0
		for k := 1; k < n; k++ {
			cum += ratios[k-1]
			hit := ui.Box(c).Absolute()
			off := float32(k-1)*0.8125 - 3.25
			if row {
				hit.Top(liftTop).Bottom(0).LeftPercent(float32(cum*100)).Width(0.8125+6.5).Translate(off, 0).Cursor(ui.CursorResizeColumn)
			} else {
				hit.Left(0).Right(0).TopPercent(float32(cum*100)).Height(0.8125+6.5).Translate(0, off).Cursor(ui.CursorResizeRow)
			}
			hovered := hit.Hovered()
			dx, dy, pressed := hit.Dragged()
			switch {
			case pressed && b.drag == 0:
				b.drag = k
				b.dragAcc = 0
				b.dragFrom = append(b.dragFrom[:0], ratios[:n]...)
				b.live = append(b.live[:0], ratios[:n]...)
			case pressed && b.drag == k:
				if row {
					b.dragAcc += dx
				} else {
					b.dragAcc += dy
				}
				b.live = cvSplitResize(b.live, b.dragFrom, k-1, b.dragAcc/along, along, cvSplitMinPane)
			case !pressed && b.drag == k:
				b.drag = 0
				if cvSplitSettle(b, start, end, b.live) {
					f.store()
				}
				b.live = nil
			}
			line := lines[k]
			switch {
			case b.drag > 0:
				line.Background(p.Primary.Alpha(0.6))
			case hovered:
				line.Background(p.Primary.Alpha(0.4)).Transition(colorFade(hoverDuration))
			case qq2006On():
				line.Background(ui.Transparent)
			default:
				line.Background(p.Border).Transition(colorFade(hoverDuration))
			}
		}
	})
}

// cvSplitSettle is settle: the visible children keep their combined share
// of the branch; only how they divide it changes.
func cvSplitSettle(b *cvSplitBranch, start, end int, settled []float64) bool {
	if len(settled) != end-start || end > len(b.ratios) {
		return false
	}
	share := 0.0
	for _, r := range b.ratios[start:end] {
		share += r
	}
	merged := make([]float64, len(b.ratios))
	for i, r := range b.ratios {
		if i >= start && i < end {
			merged[i] = settled[i-start] * share
		} else {
			merged[i] = r
		}
	}
	next := cvSplitNormalize(nil, merged, len(merged))
	same := true
	for i := range next {
		if next[i] != b.ratios[i] {
			same = false
		}
	}
	if same {
		return false
	}
	b.ratios = next
	return true
}

// cvSplitLeaf is renderLeaf: the routed thread renders as the window's
// own conversation; any other as a split pane under its slim title row.
// atTop is whether the pane touches the host's top, which reaches up past
// the header's hairline: a side pane's title row then starts under it.
func (a *App) cvSplitLeaf(c *ui.Context, p *theme.Palette, id string, underRail, atTop bool, body func(ts *threadState)) {
	if id == a.current {
		padTop := float32(cvSplitLift)
		if qq2006On() {
			padTop = 0
		}
		ui.Column(c).Fill().Padding(padTop, 0, 0, 0).Children(func() { body(a.state(a.current)) })
		return
	}
	pc := a.cvSplitPaneOf(id)
	// Enter the pane's thread as openThread does, without routing to it:
	// a new entry fence, then a fetch requested after it (rule 8). Again
	// whenever its live state was evicted.
	if pc.ts == nil || a.states[id] != pc.ts {
		ts := a.state(id)
		ts.raiseEntryFence()
		a.fetchThread(id)
		pc.ts = ts
	}
	ts := pc.ts
	ts.usedAt = nowMs()
	title := ""
	if t := a.threadByID(id); t != nil {
		title = t.Title
		if a.persThread(id) {
			title = persName()
		}
	}
	// SecondaryPaneFrame.
	if qq2006On() {
		// Under QQ 2006, qq2006ChatWindow inside body(ts) draws each split
		// pane's own glossy blue "与 <title> 聊天中" title bar and close button.
		ui.Column(c).Fill().Children(func() {
			routed := a.current
			a.cvSplitSwap(pc, id)
			prevRouted := a.routed
			a.routed = routed
			a.ux34Pane(ts)
			body(ts)
			a.routed = prevRouted
			moved := a.current
			a.cvSplitSwap(pc, routed)
			if moved != id {
				a.current = moved
			}
		})
		return
	}
	var lift float32
	if atTop {
		lift = cvSplitLift
	}
	ui.Column(c).Fill().Padding(lift, 0, 0, 0).Children(func() {
		// A pane under the floating artifact rail steps its close control
		// left of that strip (pr-12) instead of hiding beneath it.
		pr := float32(6.5)
		if underRail {
			pr = 39
		}
		ui.Row(c).Height(29.25).Shrink(0).AlignItems(ui.Center).Gap(6.5).Padding(0, pr, 0, 9.75).Children(func() {
			ui.Text(c, title).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).
				Grow(1).MinWidth(0).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
			a.ux34Header(c, p, id)         // ux34_side_chat.go: Bring back
			a.artAgentsPaneEntry(c, p, id) // dock_agents.go
			label := i18n.T("chat.splitPane.close", "Close split")
			x := ghostIcon{w: 19.5, radius: radiusMd, icon: 11.375, fg: p.Foreground, hoverBg: p.Muted.Alpha(0.5)}
			if x.build(c, p, luX, label).Clicked() {
				a.ux34Close(id) // a side chat nobody wrote in goes too
			}
		})
		// The pane's list keeps the same top inset as the routed one.
		ui.Column(c).Grow(1).MinHeight(0).Padding(cvSplitLift, 0, 0, 0).Children(func() {
			routed := a.current
			a.cvSplitSwap(pc, id)
			prevRouted := a.routed
			a.routed = routed
			a.ux34Pane(ts) // ux34_side_chat.go: a /side question goes once loaded
			body(ts)
			a.routed = prevRouted
			moved := a.current // a build that navigated (openThread) wins
			a.cvSplitSwap(pc, routed)
			if moved != id {
				a.current = moved
			}
		})
	})
}

// cvSplitSwap exchanges the routed pane's per-thread chat view state with
// the pane's, and sets the thread the builders treat as current. A second
// call puts both back.
func (a *App) cvSplitSwap(pc *cvSplitPane, current string) {
	if pc.in {
		a.cvPane, pc.outer = pc.outer, nil
	} else {
		pc.outer, a.cvPane = a.cvPane, pc
	}
	pc.in = !pc.in
	a.current = current
	a.cv, pc.cv = pc.cv, a.cv
	a.ctxKey, pc.ctxKey = pc.ctxKey, a.ctxKey
	a.modelMenuOpen, pc.modelMenuOpen = pc.modelMenuOpen, a.modelMenuOpen
	a.modelFilter, pc.modelFilter = pc.modelFilter, a.modelFilter
	a.modelMenuH, pc.modelMenuH = pc.modelMenuH, a.modelMenuH
	a.modelPres, pc.modelPres = pc.modelPres, a.modelPres
	a.cmp.lastKey, pc.cmpLastKey = pc.cmpLastKey, a.cmp.lastKey
	a.y2, pc.y2 = pc.y2, a.y2
}

// cvHere remembers the chat view state in use now, a pane's while the pane is
// built, and gives the way back to it: an answer that comes later is handled
// between builds, where a.cv is the routed chat's. Compact now, pressed in a
// split, put its end into the main chat, and the split's gauge pulsed with its
// button dead until the pane was closed.
func (a *App) cvHere() func(fn func()) {
	pc, id := a.cvPane, a.current
	if pc == nil {
		return func(fn func()) { fn() }
	}
	return func(fn func()) {
		if pc.in {
			fn()
			return
		}
		routed := a.current
		a.cvSplitSwap(pc, id)
		defer a.cvSplitSwap(pc, routed)
		fn()
	}
}

// cvUpdate is update with the state kept by cvHere.
func (a *App) cvUpdate() func(fn func()) {
	here := a.cvHere()
	return func(fn func()) { a.update(func() { here(fn) }) }
}

// cvRouted is the routed chat's view state, also while a pane is built.
func (a *App) cvRouted() *cvState {
	cv := &a.cv
	for pc := a.cvPane; pc != nil; pc = pc.outer {
		cv = &pc.cv
	}
	return cv
}

// cvPanes calls fn with every pane there is: the splits', the side chats' and
// a team chat's private one.
func (a *App) cvPanes(fn func(id string, pc *cvSplitPane)) {
	for id, pc := range a.cvs.panes {
		fn(id, pc)
	}
	for id, pc := range a.ux34S().panes {
		fn(id, pc)
	}
	if st := cvTeamStates[a]; st != nil && st.pane.thread != "" {
		fn(st.pane.thread, &st.pane.pc)
	}
}

// cvPanesAsk has the gauges of thread id's panes, every pane's for "", ask
// for their numbers again.
func (a *App) cvPanesAsk(id string) {
	a.cvPanes(func(pane string, pc *cvSplitPane) {
		if id == "" || pane == id {
			pc.ctxKey = ""
		}
	})
}

// ---- the pane drop zone (Chat.tsx, useThreadSplitDropZone.ts) ----

// cvSplitDropTarget makes a conversation's list area (pane) take thread
// rows dragged out of the sidebar: over an edge's band the half the
// thread would open in lights up; over the neutral middle only the frame
// shows. An edge with no room for one more pane that way goes quiet.
func (a *App) cvSplitDropTarget(c *ui.Context, p *theme.Palette, ts *threadState, pane ui.Element) {
	s := &a.cvs
	if d, ok := ui.Drop[cvSplitDrag](pane); ok {
		side := ""
		if s.dropPane == ts.id {
			side = s.dropZone
		}
		s.dropPane, s.dropZone = "", ""
		switch {
		case side == "":
		case d.NewThread:
			a.cvSplitDropNew(ts.id, d.WorkspaceID, side)
		case d.ThreadID != "":
			a.cvSplitDrop(ts.id, d.ThreadID, side)
		}
		return
	}
	d, over := ui.DragOver[cvSplitDrag](pane)
	if !over {
		if s.dropPane == ts.id {
			s.dropPane, s.dropZone = "", ""
		}
		return
	}
	var allowed [4]bool
	if d.NewThread || d.ThreadID != "" {
		dragged := d.ThreadID
		if d.NewThread {
			dragged = ""
		}
		for i, side := range [4]string{"left", "right", "top", "bottom"} {
			allowed[i] = a.cvSplitCan(ts.id, side, dragged)
		}
	}
	x, y, _ := pane.PointerPosition()
	r := pane.Bounds()
	zone := cvSplitZoneAt(x, y, r.W, r.H, allowed)
	s.dropPane, s.dropZone = ts.id, zone

	var l, t, rr, bb float32 // insets, as fractions of the pane
	switch zone {
	case "left":
		rr = 0.5
	case "right":
		l = 0.5
	case "bottom":
		t = 0.5
	case "top":
		bb = 0.5
	}
	o := ui.Box(c.Key("cv-split-drop")).Absolute().PassThrough().Radius(radiusMd).Border(1, p.Primary)
	d150 := hoverDuration
	l = fadeValue(o, cvSplitInsetKey{0}, l, d150)
	t = fadeValue(o, cvSplitInsetKey{1}, t, d150)
	rr = fadeValue(o, cvSplitInsetKey{2}, rr, d150)
	bb = fadeValue(o, cvSplitInsetKey{3}, bb, d150)
	o.LeftPercent(l * 100).TopPercent(t * 100).RightPercent(rr * 100).BottomPercent(bb * 100)
	bg := ui.Transparent
	if zone != "" {
		bg = p.Primary.Alpha(0.08)
	}
	o.Background(bg).Transition(colorFade(d150))
}

type cvSplitInsetKey struct{ i int }

// ---- sidebar helpers (ThreadSplitPartnerLine.tsx) ----

// cvSplitPartners is the partner line's text: the other threads sharing
// threadID's window, in their order, joined by " · ", and whether it sits
// on top of its nearest neighbours (Rows2) rather than beside them
// (Columns2). ok is false for a thread in no split.
func (a *App) cvSplitPartners(threadID string) (title string, column, ok bool) {
	a.cvSplitLoad()
	s := &a.cvs
	if s.partners == nil {
		s.partners = map[string]*cvSplitPartner{}
	}
	pc := s.partners[threadID]
	if pc == nil {
		pc = &cvSplitPartner{ver: -1}
		s.partners[threadID] = pc
	}
	sig := len(a.threads)
	if pc.ver == s.ver && pc.sig == sig {
		return pc.title, pc.column, pc.ok
	}
	pc.ver, pc.sig, pc.title, pc.column, pc.ok = s.ver, sig, "", false, false
	tree := cvSplitTreeOf(s.trees, threadID)
	if tree == nil {
		return "", false, false
	}
	var names []string
	for _, id := range cvSplitLeaves(cvSplitNode{br: tree}, nil) {
		if id == threadID {
			continue
		}
		if t := a.threadByID(id); t != nil {
			name := t.Title
			if a.persThread(id) {
				name = persName()
			}
			if name == api.NewThreadTitle {
				name = i18n.T("chat.newChat", "New Chat")
			}
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return "", false, false
	}
	br, _ := cvSplitContainerOf(tree, threadID)
	pc.title, pc.column, pc.ok = strings.Join(names, " · "), br != nil && br.axis == "column", true
	return pc.title, pc.column, true
}

// cvSplitPartnerLine draws ThreadSplitPartnerLine under a sidebar row:
// mt-px, a 10px Columns2 / Rows2 and the partners at text-[10px] in
// muted-foreground/60, with chat.splitPane.pairedWith as its tooltip.
func (a *App) cvSplitPartnerLine(c *ui.Context, p *theme.Palette, threadID string) {
	title, column, ok := a.cvSplitPartners(threadID)
	if !ok {
		return
	}
	icon := cvsiColumns2
	if column {
		icon = cvsiRows2
	}
	fg := p.MutedForeground.Alpha(0.6)
	ui.Row(c).Margin(0.8125, 0, 0, 0).Gap(3.25).AlignItems(ui.Center).MinWidth(0).
		Tooltip(i18n.T("chat.splitPane.pairedWith", "Opens in a split with “{{title}}”", "title", title)).Children(func() {
		ui.Icon(c, icon).Size(10, 10).Shrink(0).TextColor(fg)
		ui.Text(c, title).FontSize(10).LineHeight(1.4286). /* text-[10px] is fixed px */ TextColor(fg).MinWidth(0).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
	})
}

// cvSplitUngroupButton is ThreadRowEndButton's split branch: the Ungroup
// icon the row shows (rowHovered) for a thread that opens in a split.
// It reports whether the thread is in one (the row then shows no delete).
func (a *App) cvSplitUngroupButton(c *ui.Context, p *theme.Palette, threadID string, rowHovered bool, iconSize float32) bool {
	label, ok := a.cvSplitUngroupLabel(threadID)
	if !ok {
		return false
	}
	g := ghostIcon{w: iconSize + 6.5, h: iconSize + 6.5, radius: radiusMd, icon: iconSize, fg: p.MutedForeground.Alpha(0.4),
		hoverFg: p.Foreground.Alpha(0.75), hoverBg: ui.Transparent, dur: rowDuration}
	if !rowHovered {
		g.dim = 0.001
	}
	if g.build(c, p, cvsiUngroup, label).Clicked() {
		a.cvSplitClose(threadID)
	}
	return true
}
