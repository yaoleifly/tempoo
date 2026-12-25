package herdr

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// IsAgentsPath is a route of the Herdr side: /agents or below it.
func IsAgentsPath(path string) bool { return path == "/agents" || strings.HasPrefix(path, "/agents/") }

var (
	agentsRouteRe  = lazyre.New(`^/agents/([^/]+)/([^/]+)/?$`)
	archiveRouteRe = lazyre.New(`^/agents/([^/]+)/archive/([^/]+)/?$`)
)

// AgentsRoute is the host and pane a route shows (/agents/<host>/<pane>).
func AgentsRoute(path string) (host, pane string, ok bool) {
	m := agentsRouteRe.FindStringSubmatch(path)
	if m == nil {
		return "", "", false
	}
	h, err1 := url.PathUnescape(m[1])
	p, err2 := url.PathUnescape(m[2])
	if err1 != nil || err2 != nil {
		return "", "", false
	}
	return h, p, true
}

// ArchivePreviewRoute splits an /agents/<host>/archive/<id> route.
func ArchivePreviewRoute(path string) (host, id string, ok bool) {
	m := archiveRouteRe.FindStringSubmatch(path)
	if m == nil {
		return "", "", false
	}
	h, err1 := url.PathUnescape(m[1])
	id, err2 := url.PathUnescape(m[2])
	if err1 != nil || err2 != nil || h == "" || id == "" {
		return "", "", false
	}
	return h, id, true
}

// encodeURIComponent as JS has it.
func encodeURIComponent(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// PaneRoute is the route that shows a pane.
func PaneRoute(host, pane string) string {
	return "/agents/" + encodeURIComponent(host) + "/" + encodeURIComponent(pane)
}

// ArchiveRoute is the route that shows an archived chat's read-only preview.
func ArchiveRoute(host, id string) string {
	return "/agents/" + encodeURIComponent(host) + "/archive/" + encodeURIComponent(id)
}

// ScreenRoute is a remote computer's whole screen.
func ScreenRoute(host string) string { return "/agents/" + encodeURIComponent(host) + "/screen" }

// NeedsYouBetween is the panes whose agent went to asking, or from working
// to done, between two snapshots. Snoozed panes do not alert while snoozed.
func NeedsYouBetween(before map[string]AgentStatus, s Snapshot) []Pane {
	nowMs := time.Now().UnixMilli()
	var out []Pane
	for _, p := range s.Panes {
		was, ok := before[p.ID]
		if p.Agent == "" || !ok || was == p.AgentStatus || p.IsSnoozed(nowMs) {
			continue
		}
		if p.AgentStatus == StatusBlocked || (p.AgentStatus == StatusDone && was == StatusWorking) {
			out = append(out, p)
		}
	}
	return out
}

// AlertWords is the words of a toast.
type AlertWords struct {
	Title string
	// Subtitle is the tab (when the latest task named the toast), the space
	// (unless the tab is the title) and the computer.
	Subtitle string
	// Status is what happened: finished, or waiting on the user.
	Status string
}

func joinNonEmpty(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " · ")
}

// AlertWordsFor is alertWords: the latest task (else the tab), where it is,
// and what happened.
func AlertWordsFor(s Snapshot, p Pane, hostLabel string) AlertWords {
	tab := s.FindTab(p.TabID)
	workspace := ""
	if w := s.FindWorkspace(p.WorkspaceID); w != nil {
		workspace = w.Label
	}
	tabName := ""
	if tab != nil {
		tabName = tab.Label
		if tabName == "" {
			tabName = i18n.T("herdr.notify.tab", "Tab {{n}}", "n", strconv.Itoa(tab.Number))
		}
	}
	status := i18n.T("herdr.notify.finished", "Finished")
	if p.AgentStatus == StatusBlocked {
		status = i18n.T("herdr.notify.needsYou", "Needs your input")
	}
	// A pane someone named in herdr goes by that name, as in the list (X: @Orz_C).
	if name := strings.TrimSpace(p.Label); name != "" {
		return AlertWords{Title: name, Subtitle: joinNonEmpty(strings.TrimSpace(p.TurnTitle), hostLabel), Status: status}
	}
	if task := strings.TrimSpace(p.TurnTitle); task != "" {
		return AlertWords{Title: task, Subtitle: joinNonEmpty(tabName, workspace, hostLabel), Status: status}
	}
	title := tabName
	if title == "" {
		title = workspace
	}
	if title == "" {
		title = p.Agent
	}
	if title == "" {
		title = "herdr"
	}
	ws := ""
	if tabName != "" {
		ws = workspace
	}
	return AlertWords{Title: title, Subtitle: joinNonEmpty(ws, hostLabel), Status: status}
}

// WordsItem is the part of a transcript item LastWords reads (a minimal
// mirror of H2's chat item).
type WordsItem struct {
	Kind        string
	Text        string
	ToolName    string
	ToolSummary string
	// HasTool and ToolDone describe item.tool.
	HasTool  bool
	ToolDone bool
}

// ParseWordsItems reads page.items of a /api/herdr/chat answer.
func ParseWordsItems(page any) []WordsItem {
	items, _ := jobj(page)["items"].([]any)
	out := make([]WordsItem, 0, len(items))
	for _, v := range items {
		j := jobj(v)
		kind := jstr(j, "kind")
		if jstr(j, "id") == "" || kind == "" {
			continue
		}
		it := WordsItem{Kind: kind, Text: jstr(j, "text")}
		if t := jobj(j["tool"]); t != nil && jstr(t, "id") != "" && jstr(t, "name") != "" {
			it.HasTool = true
			it.ToolName = jstr(t, "name")
			it.ToolSummary = jstr(t, "summary")
			it.ToolDone = t["done"] == true
		}
		out = append(out, it)
	}
	return out
}

var (
	mdFence   = lazyre.New("(?s)```.*?(```|$)")
	mdCode    = lazyre.New("`([^`]*)`")
	mdLink    = lazyre.New(`!?\[([^\]]*)\]\([^)]*\)`)
	mdLead    = lazyre.New(`(?m)^\s{0,3}(#{1,6}|>|[-*+]|\d+[.)])\s+`)
	mdSpace   = lazyre.New(`\s+`)
	mdEmphRes = []*lazyre.Regexp{
		lazyre.New(`\*\*(.+?)\*\*`),
		lazyre.New(`__(.+?)__`),
		lazyre.New(`~~(.+?)~~`),
	}
)

// LastWords is what the agent last said, flattened to plain text: the reply
// it finished on, or what it wants to run when it waits on a permission.
// "" when there is none.
func LastWords(items []WordsItem) string {
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		// A teammate's message starts a lead turn just as the user's does.
		if it.Kind == "user" || it.Kind == "teammate" {
			return ""
		}
		if it.Kind == "tool" && it.HasTool && !it.ToolDone {
			if what := strings.TrimSpace(it.ToolSummary); what != "" {
				return it.ToolName + ": " + what
			}
			return it.ToolName
		}
		if it.Kind != "assistant" || strings.TrimSpace(it.Text) == "" {
			continue
		}
		t := mdFence.ReplaceAllString(it.Text, " ")
		t = mdCode.ReplaceAllString(t, "$1")
		t = mdLink.ReplaceAllString(t, "$1")
		t = mdLead.ReplaceAllString(t, "")
		for _, re := range mdEmphRes {
			t = re.ReplaceAllString(t, "$1")
		}
		t = strings.ReplaceAll(t, "|", " ")
		t = strings.TrimSpace(mdSpace.ReplaceAllString(t, " "))
		if t == "" {
			continue
		}
		if utf8.RuneCountInString(t) > 400 {
			r := []rune(t)
			// JS slices UTF-16 units; runes are close enough here.
			return strings.TrimRightFunc(string(r[:399]), func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' }) + "…"
		}
		return t
	}
	return ""
}

// Alert is one desktop toast (HerdrDesktopAlert).
type Alert struct {
	// Key is one change of one pane.
	Key      string
	Title    string
	Subtitle string
	Body     string
	// StatusLabel and Tone ("attention" or "done") say what happened when
	// Body is the agent's own words; "" otherwise.
	StatusLabel string
	Tone        string
	CTA         string
	// Path is the route that shows the agent.
	Path string
	// HostID and PaneID are the agent's; NeedsYou is a stop on the user
	// (blocked), not a finished turn.
	HostID, PaneID string
	NeedsYou       bool
}

// doneSettle is how long a pane must stay done before it is told as
// finished; a variable so tests can shorten it.
var doneSettle = 2500 * time.Millisecond

// stillStatus tells whether pane id in s is still status.
func stillStatus(s Snapshot, id string, status AgentStatus) bool {
	for _, p := range s.Panes {
		if p.ID == id {
			return p.AgentStatus == status
		}
	}
	return false
}

func fetchLastWords(b *Backend, paneID string) string {
	// The transcript lands a moment after the status turns.
	time.Sleep(700 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	r, err := b.Get(ctx, "/api/herdr/chat?"+url.Values{"pane": {paneID}, "limit": {"12"}}.Encode())
	if err != nil {
		return ""
	}
	page := jobj(r.JSON)["page"]
	if jobj(page) == nil {
		return ""
	}
	return LastWords(ParseWordsItems(page))
}

// Notifier watches every computer's agents for the life of the window and
// tells the user when one asks something or finishes (notifier.ts).
type Notifier struct {
	reg *Registry
	// Alert shows a toast; called on a background goroutine.
	alert func(Alert)
	// Badge sets the Dock count; called on whatever goroutine changed it.
	badge func(int)

	mu      sync.Mutex
	watched map[string]func()
	stores  map[string]*Store
	last    int
}

// StartNotifier watches reg's hosts, calling alert and badge (either may be
// nil). Stop it with Stop.
func StartNotifier(reg *Registry, alert func(Alert), badge func(int)) *Notifier {
	n := &Notifier{reg: reg, alert: alert, badge: badge, watched: map[string]func(){}, stores: map[string]*Store{}, last: -1}
	n.watched["\x00reg"] = reg.Subscribe(n.sync)
	n.sync()
	return n
}

// Stop ends the watch.
func (n *Notifier) Stop() {
	n.mu.Lock()
	ws := n.watched
	n.watched = map[string]func(){}
	n.mu.Unlock()
	for _, stop := range ws {
		stop()
	}
}

func (n *Notifier) countBadge() {
	n.mu.Lock()
	stores := make(map[string]*Store, len(n.stores))
	for k, v := range n.stores {
		stores[k] = v
	}
	n.mu.Unlock()
	total := 0
	for id, s := range stores {
		a := n.reg.Activity(id).State()
		total += AttentionCount(s.State().Snapshot, &a)
	}
	n.mu.Lock()
	changed := total != n.last
	n.last = total
	n.mu.Unlock()
	if changed && n.badge != nil {
		n.badge(total)
	}
}

func (n *Notifier) watch(hostID string, store *Store) func() {
	var (
		mu       sync.Mutex
		statuses map[string]AgentStatus
		lastSeq  uint64
		seenAny  bool
	)
	check := func() {
		s := store.State()
		mu.Lock()
		// Back from a dropped link: what changed meanwhile is old news.
		if !s.Connected {
			statuses = nil
		}
		if !s.Live || (seenAny && s.Seq == lastSeq) {
			mu.Unlock()
			return
		}
		seenAny, lastSeq = true, s.Seq
		var fire []Pane
		if statuses != nil {
			for _, p := range NeedsYouBetween(statuses, s.Snapshot) {
				if s.Muted[p.WorkspaceID] || s.MutedTabs[p.TabID] {
					continue
				}
				fire = append(fire, p)
			}
		}
		statuses = make(map[string]AgentStatus, len(s.Snapshot.Panes))
		for _, p := range s.Snapshot.Panes {
			statuses[p.ID] = p.AgentStatus
		}
		mu.Unlock()
		for _, p := range fire {
			label := ""
			for _, h := range n.reg.State().Hosts {
				if h.ID == hostID && h.Remote {
					label = h.Label
				}
			}
			words := AlertWordsFor(s.Snapshot, p, label)
			tone := "done"
			if p.AgentStatus == StatusBlocked {
				tone = "attention"
			}
			go func(p Pane) {
				// A turn's done only once it stays done: between two tool
				// calls an agent can read as done for a moment and go back
				// to working, and the toast and its chime came mid-turn
				// (Discord: edc). Asking is told at once, if still asked.
				if p.AgentStatus == StatusDone {
					time.Sleep(doneSettle)
				}
				if !stillStatus(store.State().Snapshot, p.ID, p.AgentStatus) {
					return
				}
				said := fetchLastWords(store.Backend, p.ID)
				if !stillStatus(store.State().Snapshot, p.ID, p.AgentStatus) {
					return
				}
				a := Alert{
					Key: hostID + ":" + p.ID + ":" + string(p.AgentStatus), Title: words.Title, Subtitle: words.Subtitle,
					Body: words.Status, CTA: i18n.T("herdr.notify.open", "Open"), Path: PaneRoute(hostID, p.ID),
					HostID: hostID, PaneID: p.ID, NeedsYou: p.AgentStatus != StatusDone,
				}
				if said != "" {
					a.Body, a.StatusLabel, a.Tone = said, words.Status, tone
				}
				if n.alert != nil {
					n.alert(a)
				}
			}(p)
		}
		n.countBadge()
	}
	offStore := store.Subscribe(check)
	offActivity := n.reg.Activity(hostID).Subscribe(n.countBadge)
	check()
	return func() { offStore(); offActivity() }
}

func (n *Notifier) sync() {
	st := n.reg.State()
	if !st.Ready {
		return
	}
	for _, h := range st.Hosts {
		n.mu.Lock()
		_, ok := n.watched[h.ID]
		n.mu.Unlock()
		if ok {
			continue
		}
		store := n.reg.Store(h.ID)
		n.mu.Lock()
		n.stores[h.ID] = store
		n.watched[h.ID] = func() {}
		n.mu.Unlock()
		stop := n.watch(h.ID, store)
		n.mu.Lock()
		n.watched[h.ID] = stop
		n.mu.Unlock()
	}
	n.mu.Lock()
	var stops []func()
	for id, stop := range n.watched {
		if id == "\x00reg" {
			continue
		}
		found := false
		for _, h := range st.Hosts {
			found = found || h.ID == id
		}
		if !found {
			stops = append(stops, stop)
			delete(n.watched, id)
			delete(n.stores, id)
		}
	}
	n.mu.Unlock()
	for _, s := range stops {
		s()
	}
	n.countBadge()
}

// AlertGate dedupes alerts the way desktop-alerts.ts does: one key once in
// 5s, the same pane saying the same thing once in 2min, and none for the
// agent the focused window already shows.
type AlertGate struct {
	mu    sync.Mutex
	shown map[string]time.Time
	// said is the same pane saying the same thing again within two
	// minutes (a status that flaps, a late background report): one event.
	said map[string]time.Time
	// Now is the clock (time.Now when nil); tests set it.
	Now func() time.Time
}

// Allow reports whether to show a; focusedPath is the route the focused
// window shows ("" when none is focused).
func (g *AlertGate) Allow(a Alert, focusedPath string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if g.Now != nil {
		now = g.Now()
	}
	if g.shown == nil {
		g.shown = map[string]time.Time{}
	}
	for k, at := range g.shown {
		if now.Sub(at) > 5*time.Second {
			delete(g.shown, k)
		}
	}
	if g.said == nil {
		g.said = map[string]time.Time{}
	}
	for k, at := range g.said {
		if now.Sub(at) > 2*time.Minute {
			delete(g.said, k)
		}
	}
	saidKey := a.Key + "\n" + a.StatusLabel + "\n" + a.Body
	if _, ok := g.shown[a.Key]; ok {
		return false
	}
	if _, ok := g.said[saidKey]; ok {
		return false
	}
	if focusedPath != "" && focusedPath == a.Path {
		return false
	}
	g.shown[a.Key] = now
	g.said[saidKey] = now
	return true
}
