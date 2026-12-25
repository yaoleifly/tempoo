// Package swarm is electron/swarm in Go: a coordinator agent in a herdr
// chat splits a job among worker agents, each in a chat of its own, and
// they talk on one board (docs/swarm.md). core.go is core.ts, the rules
// with no I/O: who a post is addressed to, a member's state from its herdr
// pane, the board's edges, and when the monitor calls a stall.
package swarm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	Coordinator = "coordinator"
	// You is the person, posting from the swarm panel; agents reach them with @you.
	You = "you"
	// Monitor is the stall monitor's posts.
	MonitorName = "monitor"
	All         = "all"
	Main        = "main"
)

// NameRE is herdr's agent names, and so ours.
var NameRE = lazyre.New(`^[a-z][a-z0-9_-]{0,23}$`)

var reserved = map[string]bool{Coordinator: true, You: true, MonitorName: true, All: true, "everyone": true, "swarm": true, "user": true, "me": true}

// MemberState is a member's state: starting, working, waiting, blocked,
// stopped or killed.
type MemberState = string

// Member is one agent of a swarm, as swarm.json keeps it.
type Member struct {
	Name        string   `json:"name"`
	Role        string   `json:"role"` // coordinator | worker
	PaneID      string   `json:"paneId"`
	Agent       string   `json:"agent"`
	Model       string   `json:"model,omitempty"`
	Parent      string   `json:"parent,omitempty"`
	Group       string   `json:"group,omitempty"`
	Channels    []string `json:"channels"`
	Killed      bool     `json:"killed,omitempty"`
	Done        bool     `json:"done,omitempty"`
	Brief       int      `json:"brief,omitempty"`
	LastReadSeq int      `json:"lastReadSeq"`
	WokeAt      *int     `json:"wokeAt,omitempty"`
	NudgedAt    *int     `json:"nudgedAt,omitempty"`
	Intro       string   `json:"intro,omitempty"`
	Workdir     string   `json:"workdir,omitempty"`
	JoinedAt    string   `json:"joinedAt"`

	// Answered: the last post up to which the person has answered this
	// member in its own chat, not on the board.
	Answered int `json:"answered,omitempty"`
}

// Post is one line of board.jsonl.
type Post struct {
	Seq     int      `json:"seq"`
	Agent   string   `json:"agent"`
	Text    string   `json:"text"`
	Time    string   `json:"time"`
	To      []string `json:"to"`
	All     bool     `json:"all,omitempty"`
	Channel string   `json:"channel,omitempty"`
	Kind    string   `json:"kind,omitempty"` // brief | done | stall | nudge | system
}

// Channel is a board channel.
type Channel struct {
	Name      string `json:"name"`
	Archived  bool   `json:"archived,omitempty"`
	CreatedBy string `json:"createdBy,omitempty"`
}

// Monitor is the stall monitor's state.
type Monitor struct {
	Alerts      int      `json:"alerts"`
	LastAlertAt *float64 `json:"lastAlertAt,omitempty"`
	// QuietSince: when everyone was last seen waiting with nothing to
	// deliver; unset while anyone works.
	QuietSince *float64 `json:"quietSince,omitempty"`
}

// Done is a finished swarm's mark.
type Done struct {
	Seq     int    `json:"seq"`
	At      string `json:"at"`
	Summary string `json:"summary"`
}

// State is swarm.json.
type State struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	CreatedAt   string    `json:"createdAt"`
	UpdatedAt   string    `json:"updatedAt"`
	WorkspaceID string    `json:"workspaceId"`
	Cwd         *string   `json:"cwd"`
	Members     Members   `json:"members"`
	Channels    []Channel `json:"channels"`
	Done        *Done     `json:"done,omitempty"`
	Monitor     *Monitor  `json:"monitor"`
	NextSeq     int       `json:"nextSeq"`
}

// Members is swarm.json's members object in its own order (a JS object's:
// a member's name starts with a letter, so insertion order).
type Members struct {
	list []*Member
}

// Get is s.members[name].
func (ms *Members) Get(name string) *Member {
	for _, m := range ms.list {
		if m.Name == name {
			return m
		}
	}
	return nil
}

// Values is Object.values(s.members).
func (ms *Members) Values() []*Member { return ms.list }

// Len is Object.keys(s.members).length.
func (ms *Members) Len() int { return len(ms.list) }

// Set is s.members[m.Name] = m: a new name goes last.
func (ms *Members) Set(m *Member) {
	for i, x := range ms.list {
		if x.Name == m.Name {
			ms.list[i] = m
			return
		}
	}
	ms.list = append(ms.list, m)
}

func (ms Members) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range ms.list {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := marshalJS(m.Name)
		b.Write(k)
		b.WriteByte(':')
		v, err := marshalJS(m)
		if err != nil {
			return nil, err
		}
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func (ms *Members) UnmarshalJSON(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	t, err := d.Token()
	if err != nil {
		return err
	}
	if t != json.Delim('{') {
		return errors.New("members is no object")
	}
	ms.list = nil
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return err
		}
		k, _ := t.(string)
		var m Member
		if err := d.Decode(&m); err != nil {
			return err
		}
		m.Name = k // s.members[k] is the member; its name is k
		ms.Set(&m)
	}
	_, err = d.Token()
	return err
}

// mentionRE is one `@word` at a word start: `@name`, `@all`, `@#channel`.
var mentionRE = lazyre.New(`(^|[^A-Za-z0-9_@#./-])@(#?)([A-Za-z][A-Za-z0-9_-]*)`)

// Mentions is what a post calls.
type Mentions struct {
	Names    []string
	Channels []string
	All      bool
}

var trailingPunct = lazyre.New(`[-_]+$`)

// ParseMentions is parseMentions.
func ParseMentions(text string) Mentions {
	out := Mentions{Names: []string{}, Channels: []string{}}
	for _, m := range mentionRE.FindAllStringSubmatch(text, -1) {
		word := trailingPunct.ReplaceAllString(strings.ToLower(m[3]), "")
		if word == "" {
			continue
		}
		switch {
		case m[2] != "":
			if !contains(out.Channels, word) {
				out.Channels = append(out.Channels, word)
			}
		case word == All || word == "everyone":
			out.All = true
		default:
			if !contains(out.Names, word) {
				out.Names = append(out.Names, word)
			}
		}
	}
	return out
}

var refsRE = lazyre.New(`(^|[^A-Za-z0-9_&#])#(\d{1,6})\b`)

// ParseRefs is parseRefs: the `#12` references in a post.
func ParseRefs(text string) []int {
	out := []int{}
	for _, m := range refsRE.FindAllStringSubmatch(text, -1) {
		n, _ := strconv.Atoi(m[2])
		if !containsInt(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// jsS is JS `\s` as a class body.
const jsS = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

// No (?i): Go folds k and s to the Kelvin sign and the long s, JS (no u
// flag) does not; [dD]… is /i for ASCII.
var (
	donePostRE  = lazyre.New(`^[` + jsS + `]*(?:@#?[A-Za-z][A-Za-z0-9_-]*[` + jsS + `,:]*)*\[[dD][oO][nN][eE]\]`)
	swarmDoneRE = lazyre.New(`^[` + jsS + `]*\[[dD][oO][nN][eE]\]`)
	doneHeadRE  = lazyre.New(`^[` + jsS + `]*\[[dD][oO][nN][eE]\][` + jsS + `]*`)
	groupNumRE  = lazyre.New(`-\d+$`)
	spacesRE    = lazyre.New(`[` + jsS + `]+`)
)

// IsDonePost is isDonePost: `[done]`, after any leading @mentions.
func IsDonePost(text string) bool { return donePostRE.MatchString(text) }

// IsSwarmDone is isSwarmDone: `[done]` with nobody named before it.
func IsSwarmDone(text string) bool { return swarmDoneRE.MatchString(text) }

// DoneSummary is body.replace(/^\s*\[done\]\s*/i, ”).
func DoneSummary(text string) string { return doneHeadRE.ReplaceAllString(text, "") }

// Recipients is recipients: the members a post rings.
func Recipients(s *State, from string, m Mentions) []string {
	var out []string
	add := func(n string) {
		if !contains(out, n) {
			out = append(out, n)
		}
	}
	var live []*Member
	for _, x := range s.Members.Values() {
		if !x.Killed {
			live = append(live, x)
		}
	}
	for _, n := range m.Names {
		if n == You {
			add(You)
			continue
		}
		if d := s.Members.Get(n); d != nil && !d.Killed {
			add(n)
		}
		for _, x := range live {
			if x.Group == n {
				add(x.Name)
			}
		}
	}
	for _, c := range m.Channels {
		for _, x := range live {
			if contains(x.Channels, c) {
				add(x.Name)
			}
		}
	}
	if m.All {
		for _, x := range live {
			add(x.Name)
		}
	}
	res := []string{}
	for _, n := range out {
		if n != from {
			res = append(res, n)
		}
	}
	return res
}

// ValidName is validName: "" for a good name, else why not.
func ValidName(name string) string {
	if !NameRE.MatchString(name) {
		return "a name is lowercase letters, digits, - and _, starting with a letter (at most 24)"
	}
	if reserved[name] {
		return `"` + name + `" is reserved`
	}
	if groupNumRE.MatchString(name) {
		return "a name ending in -<number> belongs to a numbered group; use --n"
	}
	return ""
}

// Pane is the part of a herdr snapshot pane the swarm reads.
type Pane struct {
	PaneID                string
	TabID                 string
	WorkspaceID           string
	Agent                 *string // nil: null or missing
	AgentStatus           string
	Cwd                   *string
	TurnTitle             string
	TerminalTitleStripped string

	// BlockedKind says what a blocked pane waits for: ask, approve,
	// usage_limit, disconnected, or "" when herdr doesn't know.
	BlockedKind string
}

// waitsForReply reports whether a blocked pane waits for the person's
// word. At a usage limit, or cut off, there is no question to answer.
func (p *Pane) waitsForReply() bool {
	return p == nil || (p.BlockedKind != "usage_limit" && p.BlockedKind != "disconnected")
}

// StateOf is memberState: a member's state from its pane (herdr offline:
// unknown, so waiting).
func StateOf(m *Member, pane *Pane, herdrOnline, startedRecently bool) MemberState {
	if m.Killed {
		return "killed"
	}
	if !herdrOnline {
		return "waiting"
	}
	if pane == nil || pane.Agent == nil || *pane.Agent == "" {
		if startedRecently {
			return "starting"
		}
		return "stopped"
	}
	switch pane.AgentStatus {
	case "working":
		return "working"
	case "blocked":
		return "blocked"
	case "idle", "done":
		return "waiting"
	}
	if startedRecently {
		return "starting"
	}
	return "waiting"
}

// PendingFor is pendingFor: the posts not handed to m yet that ring it.
func PendingFor(m *Member, posts []*Post) []*Post {
	var out []*Post
	for _, p := range posts {
		if p.Seq > m.LastReadSeq && p.Agent != m.Name && contains(p.To, m.Name) {
			out = append(out, p)
		}
	}
	return out
}

// OpenAsks are the posts that still wait for the person's word, by seq: a
// question to @you from a member that stopped after it. It is over once the
// person posts on the board, answers in the asker's or the coordinator's
// chat (Member.Answered), or, for a worker's, once somebody else in the
// swarm writes back to it. Reports and the service's own posts ask nothing.
func OpenAsks(st *State, posts []*Post, states []NamedState) []int {
	out := []int{}
	if st.Done != nil {
		return out
	}
	coordAnswered := 0
	if c := st.Members.Get(Coordinator); c != nil {
		coordAnswered = c.Answered
	}
	writtenTo := map[string]bool{}
	for i := len(posts) - 1; i >= 0; i-- {
		p := posts[i]
		if p.Agent == You {
			break
		}
		m := st.Members.Get(p.Agent)
		if p.Kind == "" && contains(p.To, You) && m != nil && !m.Killed && !m.Done &&
			p.Seq > m.Answered && p.Seq > coordAnswered &&
			(m.Role != "worker" || !writtenTo[m.Name]) {
			if s := stateOf(states, m.Name); s != "working" && s != "starting" {
				out = append(out, p.Seq)
			}
		}
		for _, to := range p.To {
			if to != p.Agent {
				writtenTo[to] = true
			}
		}
	}
	slices.Reverse(out)
	return out
}

// Edge is who wrote to whom.
type Edge struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Count int    `json:"count"`
	Last  int    `json:"last"`
}

// Edges is edges: weighted by posts (a post to @all counts once per
// member it rang).
func Edges(posts []*Post) []*Edge {
	idx := map[string]*Edge{}
	out := []*Edge{}
	for _, p := range posts {
		for _, to := range p.To {
			k := p.Agent + "\x00" + to
			e := idx[k]
			if e == nil {
				e = &Edge{From: p.Agent, To: to}
				idx[k] = e
				out = append(out, e)
			}
			e.Count++
			e.Last = p.Seq
		}
	}
	return out
}

const (
	StallMS       = 3 * 60_000
	StallRepeatMS = 10 * 60_000
	StallMax      = 3
)

// NamedState is one entry of Object.entries(states).
type NamedState struct {
	Name  string
	State MemberState
}

// StallInput is stallTick's input.
type StallInput struct {
	States  []NamedState
	Pending map[string]int
	Now     float64
	Monitor Monitor
	Done    bool
}

// StallTick is stallTick: one monitor tick, the quiet clock and whether
// to alert.
func StallTick(i StallInput) (Monitor, bool) {
	m := i.Monitor
	var live []NamedState
	for _, e := range i.States {
		if e.State != "killed" && e.State != "stopped" {
			live = append(live, e)
		}
	}
	working, delivering := false, false
	for _, e := range live {
		if e.State == "working" || e.State == "starting" {
			working = true
		}
		if e.State == "waiting" && i.Pending[e.Name] > 0 {
			delivering = true
		}
	}
	if i.Done || len(live) == 0 {
		m.QuietSince = nil
		return m, false
	}
	if working {
		return Monitor{Alerts: 0, LastAlertAt: m.LastAlertAt}, false
	}
	if delivering {
		m.QuietSince = nil
		return m, false
	}
	if m.QuietSince == nil {
		now := i.Now
		m.QuietSince = &now
		return m, false
	}
	if i.Now-*m.QuietSince < StallMS {
		return m, false
	}
	if m.Alerts >= StallMax {
		return m, false
	}
	if m.LastAlertAt != nil && i.Now-*m.LastAlertAt < StallRepeatMS {
		return m, false
	}
	now := i.Now
	return Monitor{Alerts: m.Alerts + 1, LastAlertAt: &now, QuietSince: m.QuietSince}, true
}

// SameMonitor is JSON.stringify(a) === JSON.stringify(b).
func SameMonitor(a, b *Monitor) bool {
	x, _ := marshalJS(a)
	y, _ := marshalJS(b)
	return bytes.Equal(x, y)
}

// marshalJS is JSON.stringify(v): no HTML escaping, no newline.
func marshalJS(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// Len16 is a JS string's length.
func Len16(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// Slice16 is s.slice(0, n) in UTF-16 units; a pair it would cut in half
// is left out (Go strings hold no lone surrogate).
func Slice16(s string, n int) string {
	if n <= 0 {
		return ""
	}
	u := 0
	for i, r := range s {
		w := 1
		if r >= 0x10000 {
			w = 2
		}
		if u+w > n {
			return s[:i]
		}
		u += w
	}
	return s
}

func clipLine(s string, n int) string {
	one := jsonx.TrimJS(spacesRE.ReplaceAllString(s, " "))
	if Len16(one) > n {
		return Slice16(one, n-1) + "…"
	}
	return one
}

// PostLine is postLine: how a post reads in a delivered message or
// `alma swarm read`.
func PostLine(p *Post, max int) string {
	to := ""
	if p.All {
		to = " → @all"
	} else if len(p.To) > 0 {
		at := make([]string, len(p.To))
		for i, t := range p.To {
			at[i] = "@" + t
		}
		to = " → " + strings.Join(at, " ")
	}
	ch := ""
	if p.Channel != "" && p.Channel != Main {
		ch = " [#" + p.Channel + "]"
	}
	body := p.Text
	if Len16(body) > max {
		body = Slice16(body, max-1) + "…"
	}
	return fmt.Sprintf("#%d %s%s%s: %s", p.Seq, p.Agent, to, ch, body)
}

// StallText is stallText.
func StallText(s *State, states []NamedState, posts []*Post) string {
	var waiting []string
	for _, e := range states {
		if e.Name == Coordinator || (e.State != "waiting" && e.State != "blocked") {
			continue
		}
		if e.State == "blocked" {
			waiting = append(waiting, e.Name+" (waiting on the user)")
		} else {
			waiting = append(waiting, e.Name)
		}
	}
	var recent []string
	for _, p := range posts[max(0, len(posts)-3):] {
		recent = append(recent, "#"+strconv.Itoa(p.Seq))
	}
	var open []string
	for _, m := range s.Members.Values() {
		if m.Role == "worker" && !m.Killed && !m.Done {
			open = append(open, m.Name)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "@%s [stall] Nobody has worked for %d minutes. ", Coordinator, int(math.Round(StallMS/60_000)))
	if len(waiting) > 0 {
		b.WriteString("Waiting: " + strings.Join(waiting, ", ") + ". ")
	}
	if len(open) > 0 {
		b.WriteString("Not done yet: " + strings.Join(open, ", ") + ". ")
	}
	if len(recent) > 0 {
		b.WriteString("Last posts: " + strings.Join(recent, " ") + ". ")
	}
	b.WriteString(`Ping who should go on, or post "[done] <summary>" if the job is finished.`)
	return b.String()
}

// WakeText is wakeText: the message that wakes a member with what it was
// handed.
func WakeText(m *Member, posts []*Post, title string) string {
	lines := make([]string, len(posts))
	for i, p := range posts {
		lines[i] = PostLine(p, 3000)
	}
	return fmt.Sprintf("[swarm \"%s\"] New on the board for @%s:\n\n%s\n\n", clipLine(title, 60), m.Name, strings.Join(lines, "\n\n")) +
		"Answer with `alma swarm post \"@<name> …\"`; `alma swarm read` shows the whole board."
}

// NudgeText is nudgeText.
func NudgeText(m *Member, parent string) string {
	return fmt.Sprintf("[swarm] @%s, your turn ended with nothing on the board, so nobody knows what you found. ", m.Name) +
		fmt.Sprintf("Post your result or your question now: `alma swarm post \"@%s [done] <result>\"` when your piece is finished, ", parent) +
		fmt.Sprintf("or `alma swarm post \"@%s <question>\"`.", parent)
}

// WorkerPrompt is workerPrompt: a worker's first message.
func WorkerPrompt(s *State, m *Member, briefSeq int, brief, adder string) string {
	var others []string
	for _, x := range s.Members.Values() {
		if !x.Killed && x.Name != m.Name {
			others = append(others, "@"+x.Name)
		}
	}
	o := strings.Join(others, " ")
	if o == "" {
		o = "@" + adder
	}
	return "You are @" + m.Name + `, a member of the swarm "` + s.Title + `". @` + adder + " added you; the swarm's board is shared by: " + o + `.

Your brief (#` + strconv.Itoa(briefSeq) + ", from @" + adder + `) — it is everything you get, so read it closely:

` + brief + `

How the swarm works (the ` + "`swarm`" + ` skill has the details):
- Do the work in this folder yourself, with your own tools. The board is only for talking.
- ` + "`alma swarm post \"@<name> <text>\"`" + ` writes to the board; @name wakes that member, @all every member (only for rules and decisions everyone needs). Refer to earlier posts as #<seq>.
- When your piece is finished, post the result: ` + "`alma swarm post \"@" + adder + " [done] <what you did, where it is, what is left>\"`" + `, then end your turn.
- Ending your turn parks you; a post that names you wakes you with it. Never loop on ` + "`alma swarm read`" + ` waiting for replies.
- No greetings, acks or status chatter: post results, questions and decisions, short.
- When your work splits, add helpers of your own: ` + "`alma swarm add <name> --brief \"<self-contained brief>\"`" + `.`
}

// LiveChannels is liveChannels: the member's channels still open.
func LiveChannels(s *State, chans []string) []string {
	out := []string{}
	for _, c := range chans {
		if c == Main {
			out = append(out, c)
			continue
		}
		for _, x := range s.Channels {
			if x.Name == c && !x.Archived {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

// MemberArgs is memberArgs: a member's launch flags.
func MemberArgs(agent, model string, noDaemon bool) []string {
	var args []string
	if agent == "codex" && noDaemon {
		args = append(args, "--no-daemon")
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	return args
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func containsInt(xs []int, x int) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
