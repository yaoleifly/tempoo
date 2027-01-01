package swarm

// actions.go is SwarmService's actions: what `alma swarm …` and the swarm
// panel call (swarm.ts, add … snapshot).

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// str is typeof v === 'string' ? v : "".
func str(v any) string {
	s, _ := v.(string)
	return s
}

// strOr is String(v ?? "").
func strOr(v any) string {
	if v == nil {
		return ""
	}
	return jsonx.ToString(v)
}

// lowerName is String(v ?? "").trim().toLowerCase().
func lowerName(v any) string { return strings.ToLower(jsonx.TrimJS(strOr(v))) }

func trimHash(s string) string { return strings.TrimPrefix(s, "#") }

var (
	// The error names the pane inside a `command`: the closing backtick is
	// not part of it.
	paneInErr = lazyre.New(`--pane ([^` + jsS + `\x60]+)`)
	modelRE   = lazyre.New(`^[A-Za-z0-9_./:@\[\]-]+$`)
	channelRE = NameRE
)

// Added is one started member.
type Added struct {
	Name string `json:"name"`
	Pane string `json:"pane"`
}

// AddResult is add's answer.
type AddResult struct {
	Swarm  string   `json:"swarm"`
	Title  string   `json:"title"`
	Added  []Added  `json:"added"`
	Errors []string `json:"errors"`
}

// Add adds workers. A chat in no swarm that adds one becomes the
// coordinator of a new swarm. n or tasks make a numbered group
// name-1…name-k, each with the brief (and its own task).
func (s *Service) Add(b *jsonx.Object) (*AddResult, error) {
	host, err := s.host()
	if err != nil {
		return nil, err
	}
	pane := jsonx.TrimJS(str(b.Val("pane")))
	if pane == "" {
		return nil, fail(400, "no_pane", "run `alma swarm add` inside a herdr chat (neither HERDR_PANE_ID nor HC_TERMINAL_ID is set)")
	}
	name := lowerName(b.Val("name"))
	if bad := ValidName(name); bad != "" {
		return nil, fail(400, "bad_name", bad)
	}
	brief := jsonx.TrimJS(str(b.Val("brief")))
	if brief == "" {
		return nil, fail(400, "no_brief", "a worker needs a brief: --brief \"<everything it needs to know>\"")
	}
	var tasks []string
	if arr, ok := b.Val("tasks").([]any); ok {
		for _, t := range arr {
			if x, ok := t.(string); ok && jsonx.TrimJS(x) != "" {
				tasks = append(tasks, jsonx.TrimJS(x))
			}
		}
	}
	n := len(tasks)
	if n == 0 {
		v := jsonx.ToNumber(b.Val("n"))
		if math.IsNaN(v) {
			v = 0
		}
		n = int(math.Max(0, math.Min(12, math.Trunc(v))))
	}
	panes := host.Panes()

	s.mu.Lock()
	st, adder := s.memberOf(pane)
	if st == nil {
		sp := panes[pane]
		if sp == nil {
			s.mu.Unlock()
			return nil, fail(404, "no_chat", "herdr has no chat "+pane)
		}
		now := isoOf(s.now())
		title := "Swarm"
		if t := jsonx.TrimJS(str(b.Val("title"))); t != "" {
			title = Slice16(t, 80)
		}
		agent := "claude"
		if sp.Agent != nil {
			agent = *sp.Agent
		}
		st = &State{ID: newID(), Title: title, CreatedAt: now, UpdatedAt: now, WorkspaceID: sp.WorkspaceID, Cwd: sp.Cwd, Channels: []Channel{{Name: Main}}, Monitor: &Monitor{}, NextSeq: 1}
		st.Members.Set(&Member{Name: Coordinator, Role: "coordinator", PaneID: pane, Agent: agent, Channels: []string{Main}, JoinedAt: now})
		adder = st.Members.Get(Coordinator)
	}
	res, started, err := s.addMembers(st, adder, b, name, brief, tasks, n)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}

	out := make([]startOutcome, len(started))
	var wg sync.WaitGroup
	for i, job := range started {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = s.startMember(host, st, job)
		}()
	}
	wg.Wait()

	s.mu.Lock()
	defer s.mu.Unlock()
	for i, job := range started {
		m := job.m
		if out[i].ok {
			res.Added = append(res.Added, Added{m.Name, m.PaneID})
		} else {
			res.Errors = append(res.Errors, out[i].error)
		}
	}
	s.save(st)
	if len(tasks) > 0 {
		plan := jsonx.NewObject()
		if p, ok := s.plans[st.ID].(*jsonx.Object); ok {
			plan = p.Clone()
		}
		ts := jsonx.NewObject()
		if t, ok := plan.Val("tasks").(*jsonx.Object); ok {
			ts = t.Clone()
		}
		plan.Set("tasks", ts)
		for i, job := range started {
			ts.Set(job.m.Name, tasks[i])
		}
		s.writePlan(st, plan)
	}
	res.Title = st.Title
	return res, nil
}

type startJob struct {
	m         *Member
	own       string
	workspace string
	cwd       string
	agent     string
	model     string
	adder     string
	briefSeq  int
}

// addMembers checks the request and writes the brief and the members; a new
// swarm is kept only from there on, so a refused first `add` leaves no board
// behind (X: @ycyc0421). The lock is held.
func (s *Service) addMembers(st *State, adder *Member, b *jsonx.Object, name, brief string, tasks []string, n int) (*AddResult, []startJob, error) {
	names := []string{name}
	if n > 0 {
		names = make([]string, n)
		for i := range names {
			names[i] = fmt.Sprintf("%s-%d", name, i+1)
		}
	}
	for _, x := range names {
		if m := st.Members.Get(x); m != nil {
			if m.Killed {
				return nil, nil, fail(409, "name_taken", `"`+x+`" was killed; names are not reused, pick another`)
			}
			return nil, nil, fail(409, "name_taken", "there is already a @"+x)
		}
	}
	if st.Members.Len()+len(names) > membersMax {
		return nil, nil, fail(400, "too_many", fmt.Sprintf("a swarm has at most %d members", membersMax))
	}
	for _, x := range st.Members.Values() {
		if x.Name == name || x.Group == name {
			return nil, nil, fail(409, "name_taken", "there is already a @"+name)
		}
	}
	wanted := jsonx.TrimJS(str(b.Val("agent")))
	if wanted != "" && !contains(agents, wanted) {
		return nil, nil, fail(400, "bad_agent", "--agent is one of "+strings.Join(agents, ", "))
	}
	// Unset: the user's coding agent (Settings), which startHerdrTask picks.
	agent := wanted
	if agent == "" && contains(agents, adder.Agent) {
		agent = adder.Agent
	}
	model := jsonx.TrimJS(str(b.Val("model")))
	if model == "" && (wanted == "" || wanted == adder.Agent) {
		model = adder.Model
	}
	cwd := jsonx.TrimJS(str(b.Val("cwd")))
	if cwd == "" {
		if adder.Workdir != "" {
			cwd = adder.Workdir
		} else if st.Cwd != nil {
			cwd = *st.Cwd
		}
	}
	workspace := str(b.Val("workspace"))
	if workspace == "" {
		workspace = "inherit"
	}
	if workspace != "inherit" && workspace != "share" && workspace != "branch" {
		return nil, nil, fail(400, "bad_workspace", "--workspace is inherit, share or branch")
	}
	if workspace != "inherit" && cwd == "" {
		return nil, nil, fail(400, "no_cwd", "a separate working copy needs a folder; the coordinator has none")
	}
	// A helper joins its adder's channels unless told otherwise; #main
	// always.
	var asked []string
	if arr, ok := b.Val("channels").([]any); ok {
		for _, c := range arr {
			if x := strings.ToLower(trimHash(jsonx.ToString(c))); x != "" {
				asked = append(asked, x)
			}
		}
	}
	for _, c := range asked {
		if c != Main && !openChannel(st, c) {
			return nil, nil, fail(404, "no_channel", "no channel #"+c+"; create it first")
		}
	}
	from := asked
	if len(from) == 0 {
		from = LiveChannels(st, adder.Channels)
	}
	channels := []string{Main}
	for _, c := range from {
		if c != Main {
			channels = append(channels, c)
		}
	}
	home := ""
	if len(channels) > 1 {
		home = channels[1]
	}
	if s.swarms[st.ID] == nil {
		s.swarms[st.ID] = st
		s.order = append(s.order, st.ID)
		s.posts[st.ID] = []*Post{}
		s.save(st)
	}
	now := isoOf(s.now())
	l := s.liveOf(st.ID)

	// The brief is public: one post, `@name <brief>`, before anyone
	// starts.
	bp := s.append(st, adder.Name, "@"+name+" "+brief, home, "brief")
	var jobs []startJob
	for i, x := range names {
		w := bp.Seq
		m := &Member{Name: x, Role: "worker", Agent: agent, Model: model, Parent: adder.Name, Channels: append([]string(nil), channels...), Brief: bp.Seq, LastReadSeq: bp.Seq, WokeAt: &w, JoinedAt: now}
		if n > 0 {
			m.Group = name
		}
		st.Members.Set(m)
		l.startedAt[x] = s.now()
		own := brief
		if i < len(tasks) {
			own = fmt.Sprintf("%s\n\nYour own part (you are %s of %d): %s", brief, x, len(names), tasks[i])
		} else if n > 0 {
			own = fmt.Sprintf("%s\n\n(You are %s, one of %d doing this.)", brief, x, len(names))
		}
		jobs = append(jobs, startJob{m: m, own: own, workspace: workspace, cwd: cwd, agent: agent, model: model, adder: adder.Name, briefSeq: bp.Seq})
	}
	// The brief post was written before they existed: it names them now.
	bp.To = Recipients(st, adder.Name, ParseMentions(bp.Text))
	s.save(st)
	return &AddResult{Swarm: st.ID, Added: []Added{}, Errors: []string{}}, jobs, nil
}

func openChannel(st *State, name string) bool {
	for _, c := range st.Channels {
		if c.Name == name && !c.Archived {
			return true
		}
	}
	return false
}

// startMember makes a member's working copy and opens its chat; called
// without the lock.
type startOutcome struct {
	ok    bool
	pane  string
	error string
}

func (s *Service) startMember(host Host, st *State, j startJob) (o startOutcome) {
	m := j.m
	intro := ""
	failWith := func(err error) {
		msg := err.Error()
		s.mu.Lock()
		// A chat that opened but stopped at its trust screen is still a
		// member: its first message goes once the user answers the screen
		// and the agent waits.
		if x := paneInErr.FindStringSubmatch(msg); x != nil {
			m.PaneID = x[1]
			m.Intro = intro
		} else {
			m.Killed = true
		}
		s.mu.Unlock()
		o.error = m.Name + ": " + msg
	}
	var workdir, branch string
	if j.workspace != "inherit" {
		var err error
		workdir, branch, err = s.workingCopy(st.ID, m.Name, j.cwd, j.workspace)
		if err != nil {
			failWith(err)
			return o
		}
	}
	s.mu.Lock()
	where := ""
	if workdir != "" {
		m.Workdir = workdir
		kind := "clone"
		if j.workspace == "share" {
			kind = "git worktree"
		}
		where = fmt.Sprintf("\n\nYou work in your own %s of the repository, %s (branch %s). Commit your change there; @%s lands it.", kind, workdir, branch, j.adder)
	}
	intro = WorkerPrompt(st, m, j.briefSeq, j.own+where, j.adder)
	body := jsonx.NewObject()
	body.Set("text", intro)
	if st.WorkspaceID != "" {
		body.Set("workspace", st.WorkspaceID)
	}
	if dir := firstNonEmpty(workdir, j.cwd); dir != "" {
		body.Set("cwd", dir)
	}
	if j.agent != "" {
		body.Set("agent", j.agent)
	}
	body.Set("title", m.Name)
	if args := MemberArgs(j.agent, j.model, false); len(args) > 0 {
		body.Set("args", stringsAny(args))
	}
	s.mu.Unlock()
	r, err := host.Start(body)
	if err != nil {
		failWith(err)
		return o
	}
	s.mu.Lock()
	m.PaneID = r.PaneID
	if r.Agent != "" {
		m.Agent = r.Agent
	}
	if st.WorkspaceID == "" {
		st.WorkspaceID = r.WorkspaceID
	}
	s.mu.Unlock()
	o.ok, o.pane = true, r.PaneID
	return o
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

// WaitResult is wait's answer.
type WaitResult struct {
	Text     string `json:"text"`
	Last     any    `json:"last"`
	TimedOut bool   `json:"timedOut"`
}

// Wait is `alma swarm wait`: until a post (one naming the caller, unless
// mentions is false) comes after since, or the timeout.
func (s *Service) Wait(ctx context.Context, q *jsonx.Object) (*WaitResult, error) {
	s.mu.Lock()
	st, m, err := s.caller(q.Val("pane"))
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	since := float64(m.LastReadSeq)
	if v := q.Val("since"); v != nil {
		since = jsonx.ToNumber(v)
	}
	mv := q.Val("mentions")
	mentionsOnly := !(mv == false || mv == "0" || mv == "false")
	// Under 300 s: Node's fetch (undici) gives up on a response whose
	// headers take 300 s, so `alma swarm wait` would die instead of timing
	// out.
	secs := jsonx.ToNumber(q.Val("timeout"))
	if math.IsNaN(secs) || secs == 0 {
		secs = 240
	}
	secs = math.Min(math.Max(secs, 5), 280)
	hit := func() []*Post {
		var out []*Post
		for _, p := range s.posts[st.ID] {
			if float64(p.Seq) > since && p.Agent != m.Name && (contains(p.To, m.Name) || !mentionsOnly && (p.Channel == "" || contains(m.Channels, p.Channel))) {
				out = append(out, p)
			}
		}
		return out
	}
	found := hit()
	timedOut := false
	if len(found) == 0 {
		c := make(chan struct{}, 1)
		id := s.nextW
		s.nextW++
		s.waiters[id] = c
		s.mu.Unlock()
		timer := time.NewTimer(time.Duration(secs * float64(time.Second)))
	loop:
		for {
			select {
			case <-c:
				s.mu.Lock()
				ok := len(hit()) > 0
				s.mu.Unlock()
				if ok {
					break loop
				}
			case <-timer.C:
				timedOut = true
				break loop
			case <-ctx.Done():
				break loop
			}
		}
		timer.Stop()
		s.mu.Lock()
		delete(s.waiters, id)
		found = hit()
	}
	defer s.mu.Unlock()
	var last any = since
	if math.IsNaN(since) {
		last = nil
	}
	if len(found) > 0 {
		seq := found[len(found)-1].Seq
		last = seq
		if seq > m.LastReadSeq {
			m.LastReadSeq = seq
			s.save(st)
		}
	} else if f, ok := last.(float64); ok && f == math.Trunc(f) && math.Abs(f) < 1<<53 {
		last = int(f)
	}
	text := "(nothing after #" + jsonx.ToString(since) + ")"
	if len(found) > 0 {
		lines := make([]string, len(found))
		for i, p := range found {
			lines[i] = PostLine(p, 4000)
		}
		text = strings.Join(lines, "\n\n")
	}
	return &WaitResult{text, last, timedOut}, nil
}

// PostOf is post's answer.
type PostOf struct {
	Post *Post `json:"post"`
}

// PostText is post: a post on the board, from a member or the person.
func (s *Service) PostText(b *jsonx.Object) (*PostOf, error) {
	text := jsonx.TrimJS(str(b.Val("text")))
	if text == "" {
		return nil, fail(400, "empty", "the post is empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, from, err := s.actor(b)
	if err != nil {
		return nil, err
	}
	channel := strings.ToLower(trimHash(jsonx.TrimJS(str(b.Val("channel")))))
	if channel != "" && channel != Main && !openChannel(st, channel) {
		return nil, fail(404, "no_channel", "no channel #"+channel+"; `alma swarm channel create "+channel+"`")
	}
	return &PostOf{s.append(st, from, text, channel, "")}, nil
}

// TextOf is read's answer.
type TextOf struct {
	Text string `json:"text"`
	Last int    `json:"last"`
}

// Read is the board as text for an agent: what came after since (default:
// what it has not read), in its channels.
func (s *Service) Read(q *jsonx.Object) (*TextOf, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, m, err := s.caller(q.Val("pane"))
	if err != nil {
		return nil, err
	}
	posts := s.posts[st.ID]
	sv := q.Val("since")
	hasSince := sv != nil && sv != ""
	since := jsonx.ToNumber(sv)
	mv := q.Val("mentions")
	mentions := mv == true || mv == "1" || mv == "true"
	var list []*Post
	for _, p := range posts {
		if p.Channel == "" || contains(m.Channels, p.Channel) || contains(p.To, m.Name) {
			list = append(list, p)
		}
	}
	if hasSince && !math.IsNaN(since) && !math.IsInf(since, 0) {
		var after []*Post
		for _, p := range list {
			if float64(p.Seq) > since {
				after = append(after, p)
			}
		}
		list = after
	} else if len(list) > 40 {
		list = list[len(list)-40:]
	}
	if mentions {
		var mine []*Post
		for _, p := range list {
			if contains(p.To, m.Name) {
				mine = append(mine, p)
			}
		}
		list = mine
	}
	last := 0
	if len(posts) > 0 {
		last = posts[len(posts)-1].Seq
	}
	if m.LastReadSeq < last {
		m.LastReadSeq = last
		s.save(st)
	}
	lines := []string{fmt.Sprintf("Swarm \"%s\" — you are @%s. %s", st.Title, m.Name, s.statusLine(st)), ""}
	if len(list) == 0 {
		lines = append(lines, "(nothing new)")
	}
	for _, p := range list {
		lines = append(lines, PostLine(p, 4000))
	}
	return &TextOf{strings.Join(lines, "\n"), last}, nil
}

func (s *Service) statusLine(st *State) string {
	var keys []string
	counts := map[string]int{}
	for _, e := range s.states(st, s.panes()) {
		if _, ok := counts[e.State]; !ok {
			keys = append(keys, e.State)
		}
		counts[e.State]++
	}
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%d %s", counts[k], k)
	}
	return strings.Join(parts, ", ")
}

// StatusOf is status' answer.
type StatusOf struct {
	Text string `json:"text"`
}

// Status is `alma swarm status`.
func (s *Service) Status(q *jsonx.Object) (*StatusOf, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, m, err := s.caller(q.Val("pane"))
	if err != nil {
		return nil, err
	}
	states := s.states(st, s.panes())
	posts := s.posts[st.ID]
	var tasks *jsonx.Object
	if p, ok := s.plans[st.ID].(*jsonx.Object); ok {
		tasks, _ = p.Val("tasks").(*jsonx.Object)
	}
	done := ""
	if st.Done != nil {
		done = " — done"
	}
	lines := []string{fmt.Sprintf("Swarm \"%s\" (%s)%s", st.Title, st.ID, done)}
	for _, x := range st.Members.Values() {
		n := 0
		for _, p := range posts {
			if p.Agent == x.Name {
				n++
			}
		}
		tag := stateOf(states, x.Name)
		if x.Done {
			tag = "done"
		}
		var b strings.Builder
		b.WriteString("@" + x.Name)
		if x.Name == m.Name {
			b.WriteString(" (you)")
		}
		b.WriteString(": " + tag + ", " + x.Agent)
		if x.Model != "" {
			b.WriteString(" " + x.Model)
		}
		fmt.Fprintf(&b, ", %d posts", n)
		if x.Parent != "" && x.Parent != Coordinator {
			b.WriteString(", helper of @" + x.Parent)
		}
		// An archived channel is gone from the member's line too; its posts
		// stay readable.
		var ch []string
		for _, c := range LiveChannels(st, x.Channels) {
			if c != Main {
				ch = append(ch, "#"+c)
			}
		}
		if len(ch) > 0 {
			b.WriteString(", in " + strings.Join(ch, " "))
		}
		if x.Workdir != "" {
			b.WriteString(", works in " + x.Workdir)
		}
		if tasks != nil {
			if v := tasks.Val(x.Name); jsonx.Truthy(v) {
				b.WriteString(" — " + jsonx.ToString(v))
			}
		}
		lines = append(lines, b.String())
	}
	var ch []string
	for _, c := range st.Channels {
		if !c.Archived {
			ch = append(ch, "#"+c.Name)
		}
	}
	last := 0
	if len(posts) > 0 {
		last = posts[len(posts)-1].Seq
	}
	lines = append(lines, "Channels: "+strings.Join(ch, " "), fmt.Sprintf("Board: %d posts, last #%d", len(posts), last))
	return &StatusOf{strings.Join(lines, "\n")}, nil
}

// mayManage: the coordinator kills anyone; a worker only its own helpers.
// The person kills anyone.
func (s *Service) mayManage(st *State, by string, target *Member) bool {
	if by == Coordinator || by == You {
		return true
	}
	seen := map[*Member]bool{}
	for cur := target; cur != nil && cur.Parent != "" && !seen[cur]; cur = st.Members.Get(cur.Parent) {
		seen[cur] = true
		if cur.Parent == by {
			return true
		}
	}
	return false
}

// Killed is kill's answer.
type Killed struct {
	Killed []string `json:"killed"`
}

// Kill ends a member (or a group) and closes its chat.
func (s *Service) Kill(b *jsonx.Object) (*Killed, error) {
	s.mu.Lock()
	st, by, err := s.actor(b)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	name := lowerName(b.Val("name"))
	var targets []*Member
	for _, m := range st.Members.Values() {
		if !m.Killed && (m.Name == name || m.Group == name) {
			targets = append(targets, m)
		}
	}
	if len(targets) == 0 {
		s.mu.Unlock()
		return nil, fail(404, "no_member", "no live @"+name)
	}
	for _, t := range targets {
		if t.Role == "coordinator" {
			s.mu.Unlock()
			return nil, fail(400, "coordinator", "the coordinator is not killed; close its chat instead")
		}
	}
	for _, t := range targets {
		if !s.mayManage(st, by, t) {
			s.mu.Unlock()
			return nil, fail(403, "not_yours", "@"+t.Name+" is not your helper")
		}
	}
	names := make([]string, len(targets))
	var close []string
	for i, t := range targets {
		t.Killed = true
		names[i] = t.Name
		if t.PaneID != "" {
			close = append(close, t.PaneID)
		}
	}
	s.mu.Unlock()
	if h := s.hostOrNil(); h != nil {
		for _, p := range close {
			s.closePane(h, p)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.append(st, by, "Killed "+strings.Join(names, ", ")+".", "", "system")
	return &Killed{names}, nil
}

// OK is {ok: true}.
type OK struct {
	OK bool `json:"ok"`
}

// Model moves a live member to another model, keeping its conversation
// (/model in its chat).
func (s *Service) Model(b *jsonx.Object) (*OK, error) {
	s.mu.Lock()
	st, by, err := s.actor(b)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	name := lowerName(b.Val("name"))
	model := jsonx.TrimJS(strOr(b.Val("model")))
	if model == "" || !modelRE.MatchString(model) {
		s.mu.Unlock()
		return nil, fail(400, "bad_model", "say which model: --model <name>")
	}
	t := st.Members.Get(name)
	if t == nil || t.Killed {
		s.mu.Unlock()
		return nil, fail(404, "no_member", "no live @"+name)
	}
	if t.Name != by && !s.mayManage(st, by, t) {
		s.mu.Unlock()
		return nil, fail(403, "not_yours", "@"+t.Name+" is not your helper")
	}
	if t.Agent == "codex" {
		s.mu.Unlock()
		return nil, fail(400, "unsupported", "Codex changes model only from its own /model menu; kill and add the member with --model instead")
	}
	if stateOf(s.states(st, s.panes()), name) == "working" {
		s.mu.Unlock()
		return nil, fail(409, "busy", "@"+name+" is in the middle of a turn; try when it waits")
	}
	pane := t.PaneID
	s.liveOf(st.ID).promptedAt[t.Name] = s.now()
	s.mu.Unlock()
	h, err := s.host()
	if err != nil {
		return nil, err
	}
	body := jsonx.NewObject()
	body.Set("text", "/model "+model)
	body.Set("pane", pane)
	if _, err := h.Start(body); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Model = model
	s.save(st)
	return &OK{true}, nil
}

// TitleOf is title's answer.
type TitleOf struct {
	Title string `json:"title"`
}

// Title names the swarm (the coordinator or the person).
func (s *Service) Title(b *jsonx.Object) (*TitleOf, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, by, err := s.actor(b)
	if err != nil {
		return nil, err
	}
	if by != Coordinator && by != You {
		return nil, fail(403, "coordinator_only", "only the coordinator names the swarm")
	}
	t := Slice16(jsonx.TrimJS(strOr(b.Val("title"))), 80)
	if t == "" {
		return nil, fail(400, "empty", "the title is empty")
	}
	st.Title = t
	s.save(st)
	return &TitleOf{t}, nil
}

// Plan writes the swarm's plan {goal, tasks, threads}.
func (s *Service) Plan(b *jsonx.Object) (*OK, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, by, err := s.actor(b)
	if err != nil {
		return nil, err
	}
	if by != Coordinator && by != You {
		return nil, fail(403, "coordinator_only", "only the coordinator writes the plan")
	}
	p := b.Val("plan")
	if raw, ok := p.(string); ok {
		v, err := jsonx.Parse([]byte(raw))
		if err != nil {
			return nil, fail(400, "bad_json", err.Error())
		}
		p = v
	}
	var po *jsonx.Object
	switch x := p.(type) {
	case *jsonx.Object:
		po = x
	case []any:
		po = jsonx.NewObject() // an array has no goal, tasks or threads
	default:
		return nil, fail(400, "bad_plan", "the plan is a JSON object {goal, tasks, threads}")
	}
	clean := jsonx.NewObject()
	goalTitle := ""
	if g := po.Val("goal"); jsonx.Truthy(g) {
		if _, isStr := g.(string); !isStr && !isNumBool(g) {
			goal := jsonx.NewObject()
			gt, gl := field(g, "title"), field(g, "line")
			if t := Slice16(strOr(gt), 120); t != "" {
				goal.Set("title", t)
				goalTitle = t
			}
			if l := Slice16(strOr(gl), 400); l != "" {
				goal.Set("line", l)
			}
			clean.Set("goal", goal)
		}
	}
	if t := po.Val("tasks"); jsonx.Truthy(t) {
		tasks := jsonx.NewObject()
		switch x := t.(type) {
		case *jsonx.Object:
			for _, k := range x.Keys() {
				tasks.Set(strings.ToLower(k), Slice16(jsonx.ToString(x.Val(k)), 400))
			}
			clean.Set("tasks", tasks)
		case []any:
			for i, v := range x {
				tasks.Set(fmt.Sprint(i), Slice16(jsonx.ToString(v), 400))
			}
			clean.Set("tasks", tasks)
		}
	}
	if arr, ok := po.Val("threads").([]any); ok {
		threads := []any{}
		for i, t := range arr {
			if i >= 12 {
				break
			}
			th := jsonx.NewObject()
			id := field(t, "id")
			if id == nil {
				th.Set("id", fmt.Sprintf("t%d", i+1))
			} else {
				th.Set("id", jsonx.ToString(id))
			}
			th.Set("title", Slice16(strOr(field(t, "title")), 120))
			if g := Slice16(strOr(field(t, "goal")), 400); g != "" {
				th.Set("goal", g)
			}
			ts := []any{}
			if xs, ok := field(t, "tasks").([]any); ok {
				for _, x := range xs {
					ts = append(ts, strings.ToLower(jsonx.ToString(x)))
				}
			}
			th.Set("tasks", ts)
			threads = append(threads, th)
		}
		clean.Set("threads", threads)
	}
	s.writePlan(st, clean)
	if goalTitle != "" && st.Title == "Swarm" {
		st.Title = Slice16(goalTitle, 80)
		s.save(st)
	}
	return &OK{true}, nil
}

func isNumBool(v any) bool {
	switch v.(type) {
	case float64, bool:
		return true
	}
	return false
}

// field is v?.[k] for a JSON value.
func field(v any, k string) any {
	if o, ok := v.(*jsonx.Object); ok {
		return o.Val(k)
	}
	return nil
}

// writePlan keeps a plan and writes plan.json; the lock is held.
func (s *Service) writePlan(st *State, p *jsonx.Object) {
	s.plans[st.ID] = p
	if err := os.MkdirAll(s.dirOf(st.ID), 0o755); err == nil {
		_ = os.WriteFile(filepath.Join(s.dirOf(st.ID), "plan.json"), jsonx.MarshalIndent(p, "  "), 0o644)
	}
	s.save(st)
}

// ChannelsOf is channel's answer.
type ChannelsOf struct {
	Channels []Channel `json:"channels"`
	Yours    []string  `json:"yours"`
}

// ChannelOp lists, creates, joins, leaves or archives a channel.
func (s *Service) ChannelOp(b *jsonx.Object) (*ChannelsOf, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, by, err := s.actor(b)
	if err != nil {
		return nil, err
	}
	op := "list"
	if v := b.Val("op"); v != nil {
		op = jsonx.ToString(v)
	}
	name := strings.ToLower(trimHash(jsonx.TrimJS(strOr(b.Val("name")))))
	me := st.Members.Get(by)
	need := func() error {
		if !channelRE.MatchString(name) {
			return fail(400, "bad_name", "a channel name is lowercase letters, digits, - and _")
		}
		return nil
	}
	switch op {
	case "list":
	case "create":
		if err := need(); err != nil {
			return nil, err
		}
		found := false
		for i := range st.Channels {
			if st.Channels[i].Name == name {
				st.Channels[i].Archived = false
				found = true
				break
			}
		}
		if !found {
			st.Channels = append(st.Channels, Channel{Name: name, CreatedBy: by})
		}
		if me != nil && !contains(me.Channels, name) {
			me.Channels = append(me.Channels, name)
		}
		if arr, ok := b.Val("members").([]any); ok {
			for _, who := range arr {
				if m := st.Members.Get(strings.ToLower(jsonx.ToString(who))); m != nil && !contains(m.Channels, name) {
					m.Channels = append(m.Channels, name)
				}
			}
		}
	case "subscribe", "unsubscribe":
		if err := need(); err != nil {
			return nil, err
		}
		if name == Main {
			return nil, fail(400, "main", "everyone is always in #main")
		}
		who := me
		if x := str(b.Val("member")); x != "" {
			who = st.Members.Get(strings.ToLower(x))
		}
		if who == nil {
			return nil, fail(404, "no_member", "no such member")
		}
		if !openChannel(st, name) {
			return nil, fail(404, "no_channel", "no channel #"+name)
		}
		if op == "subscribe" && !contains(who.Channels, name) {
			who.Channels = append(who.Channels, name)
		}
		if op == "unsubscribe" {
			kept := []string{}
			for _, c := range who.Channels {
				if c != name {
					kept = append(kept, c)
				}
			}
			who.Channels = kept
		}
	case "archive":
		if err := need(); err != nil {
			return nil, err
		}
		if name == Main {
			return nil, fail(400, "main", "#main stays")
		}
		found := false
		for i := range st.Channels {
			if st.Channels[i].Name == name {
				st.Channels[i].Archived = true
				found = true
				break
			}
		}
		if !found {
			return nil, fail(404, "no_channel", "no channel #"+name)
		}
	default:
		return nil, fail(400, "bad_op", "channel ops: list, create, subscribe, unsubscribe, archive")
	}
	if op != "list" {
		s.save(st)
	}
	yours := []string{Main}
	if me != nil {
		yours = LiveChannels(st, me.Channels)
	}
	return &ChannelsOf{append([]Channel{}, st.Channels...), yours}, nil
}

// End: the person ends a swarm from the panel; it is marked done, its
// chats stay open.
func (s *Service) End(b *jsonx.Object) (*OK, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.forYou(b)
	if err != nil {
		return nil, err
	}
	if st.Done == nil {
		s.finish(st, "Ended from the swarm panel.")
	}
	return &OK{true}, nil
}

// finish marks st done, by the person. Call with s.mu held.
func (s *Service) finish(st *State, why string) {
	s.append(st, You, "[done] "+why, "", "system")
	if st.Done != nil {
		return
	}
	seq := 0
	if ps := s.posts[st.ID]; len(ps) > 0 {
		seq = ps[len(ps)-1].Seq
	}
	st.Done = &Done{Seq: seq, At: isoOf(s.now()), Summary: why}
	s.save(st)
}

// Retire: the chat in pane was archived. A swarm it coordinates is over:
// marked done, its workers out of it (a post naming one would otherwise
// start it again). Returns the panes the workers were in, for their chats
// to be archived too.
func (s *Service) Retire(pane string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var panes []string
	for _, id := range s.order {
		st := s.swarms[id]
		if c := st.Members.Get(Coordinator); pane == "" || c == nil || c.PaneID != pane {
			continue
		}
		out := false
		for _, m := range st.Members.Values() {
			if m.Role == "coordinator" || m.Killed {
				continue
			}
			m.Killed, out = true, true
			if m.PaneID != "" {
				panes = append(panes, m.PaneID)
			}
		}
		if st.Done == nil {
			s.finish(st, "The coordinator's chat was archived.")
		} else if out {
			s.save(st)
		}
	}
	return panes
}

// ── For the apps ───────────────────────────────────────────────

// Counts are a swarm's members by state.
type Counts struct {
	Members  int `json:"members"`
	Working  int `json:"working"`
	Waiting  int `json:"waiting"`
	Blocked  int `json:"blocked"`
	Starting int `json:"starting"`
	Stopped  int `json:"stopped"`
	Done     int `json:"done"`
	Workers  int `json:"workers"`
}

func (s *Service) counts(st *State, states []NamedState) Counts {
	var c Counts
	for _, m := range st.Members.Values() {
		if m.Killed {
			continue
		}
		c.Members++
		if m.Role == "worker" {
			c.Workers++
			if m.Done {
				c.Done++
			}
		}
		switch stateOf(states, m.Name) {
		case "members":
			c.Members++
		case "working":
			c.Working++
		case "waiting":
			c.Waiting++
		case "blocked":
			c.Blocked++
		case "starting":
			c.Starting++
		case "stopped":
			c.Stopped++
		case "done":
			c.Done++
		case "workers":
			c.Workers++
		}
	}
	return c
}

// ListItem is one swarm in list.
type ListItem struct {
	ID              string   `json:"id"`
	Title           string   `json:"title"`
	Done            bool     `json:"done"`
	UpdatedAt       string   `json:"updatedAt"`
	Panes           []string `json:"panes"`
	CoordinatorPane string   `json:"coordinatorPane"`
	Counts          Counts   `json:"counts"`
}

// Workers puts each worker's pane in out with its coordinator's.
func (s *Service) Workers(out map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.order {
		st := s.swarms[id]
		c := st.Members.Get(Coordinator)
		if c == nil || c.PaneID == "" {
			continue
		}
		for _, m := range st.Members.Values() {
			if !m.Killed && m.PaneID != "" && m.PaneID != c.PaneID {
				out[m.PaneID] = c.PaneID
			}
		}
	}
}

// ListOf is list's answer.
type ListOf struct {
	Swarms []ListItem `json:"swarms"`
}

// List is the swarms, newest first (50).
func (s *Service) List() *ListOf {
	panes := s.panes()
	s.mu.Lock()
	defer s.mu.Unlock()
	all := make([]*State, 0, len(s.order))
	for _, id := range s.order {
		all = append(all, s.swarms[id])
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].UpdatedAt > all[j].UpdatedAt })
	if len(all) > 50 {
		all = all[:50]
	}
	out := &ListOf{Swarms: []ListItem{}}
	for _, st := range all {
		ps := []string{}
		for _, m := range st.Members.Values() {
			if !m.Killed && m.PaneID != "" {
				ps = append(ps, m.PaneID)
			}
		}
		cp := ""
		if c := st.Members.Get(Coordinator); c != nil {
			cp = c.PaneID
		}
		out.Swarms = append(out.Swarms, ListItem{st.ID, st.Title, st.Done != nil, st.UpdatedAt, ps, cp, s.counts(st, s.states(st, panes))})
	}
	return out
}

type postRefs struct {
	*Post
	Refs []int `json:"refs"`
}

// Snapshot is everything the panel draws, for a swarm id or any member's
// pane: members with their live state, the board's tail, the @mention
// graph, the plan. etag unchanged → {unchanged: true}.
func (s *Service) Snapshot(q *jsonx.Object) *jsonx.Object {
	panes := s.panes()
	s.mu.Lock()
	defer s.mu.Unlock()
	var st *State
	if id := str(q.Val("id")); id != "" {
		st = s.swarms[id]
	} else if pane := str(q.Val("pane")); pane != "" {
		st, _ = s.memberOf(pane)
	}
	out := jsonx.NewObject()
	if st == nil {
		out.Set("swarm", nil)
		return out
	}
	states := s.states(st, panes)
	posts := s.posts[st.ID]
	asks := OpenAsks(st, posts, states)
	// A chat at its usage limit, or cut off, has stopped; it asks nothing.
	for i, e := range states {
		if e.State == "blocked" && !panes[st.Members.Get(e.Name).PaneID].waitsForReply() {
			states[i].State = "stopped"
		}
	}
	last := 0
	if len(posts) > 0 {
		last = posts[len(posts)-1].Seq
	}
	parts := make([]string, len(states))
	for i, e := range states {
		tt := ""
		if p := panes[st.Members.Get(e.Name).PaneID]; p != nil {
			tt = p.TurnTitle
		}
		parts[i] = e.Name + ":" + e.State + ":" + tt
	}
	etag := fmt.Sprintf("%s|%d|%s", st.UpdatedAt, last, strings.Join(parts, ","))
	if q.Val("etag") == etag {
		out.Set("unchanged", true)
		out.Set("etag", etag)
		return out
	}
	var me any
	if pane, ok := q.Val("pane").(string); ok {
		for _, m := range st.Members.Values() {
			if m.PaneID == pane {
				me = m.Name
				break
			}
		}
	}
	members := []any{}
	for _, m := range st.Members.Values() {
		var pane *Pane
		if m.PaneID != "" {
			pane = panes[m.PaneID]
		}
		mine := 0
		var lastAt any
		for _, p := range posts {
			if p.Agent == m.Name {
				mine++
				lastAt = p.Time
			}
		}
		var brief any
		if m.Brief != 0 {
			if p := postIn(posts, m.Brief); p != nil {
				brief = briefText(p.Text)
			}
		}
		var tab, activity any
		if pane != nil {
			tab = pane.TabID
			a := pane.TurnTitle
			if a == "" {
				a = pane.TerminalTitleStripped
			}
			if a = Slice16(a, 200); a != "" {
				activity = a
			}
		}
		o := jsonx.NewObject()
		o.Set("name", m.Name)
		o.Set("role", m.Role)
		o.Set("pane", m.PaneID)
		o.Set("tab", tab)
		o.Set("agent", m.Agent)
		o.Set("model", orNil(m.Model))
		o.Set("parent", orNil(m.Parent))
		o.Set("group", orNil(m.Group))
		o.Set("state", stateOf(states, m.Name))
		o.Set("done", m.Done)
		o.Set("posts", mine)
		o.Set("lastPostAt", lastAt)
		o.Set("activity", activity)
		o.Set("unread", len(PendingFor(m, posts)))
		o.Set("brief", brief)
		o.Set("channels", LiveChannels(st, m.Channels))
		o.Set("workdir", orNil(m.Workdir))
		o.Set("joinedAt", m.JoinedAt)
		members = append(members, o)
	}
	sw := jsonx.NewObject()
	sw.Set("id", st.ID)
	sw.Set("title", st.Title)
	sw.Set("createdAt", st.CreatedAt)
	sw.Set("updatedAt", st.UpdatedAt)
	sw.Set("workspaceId", st.WorkspaceID)
	if st.Done != nil {
		sw.Set("done", *st.Done)
	} else {
		sw.Set("done", nil)
	}
	sw.Set("counts", s.counts(st, states))
	sw.Set("stalls", st.Monitor.Alerts)
	sw.Set("asks", asks)
	tail := posts[max(0, len(posts)-snapshotPosts):]
	withRefs := make([]any, len(tail))
	for i, p := range tail {
		refs := ParseRefs(p.Text)
		if refs == nil {
			refs = []int{}
		}
		withRefs[i] = postRefs{p, refs}
	}
	edges := Edges(posts)
	if edges == nil {
		edges = []*Edge{}
	}
	out.Set("etag", etag)
	out.Set("me", me)
	out.Set("swarm", sw)
	out.Set("members", members)
	out.Set("posts", withRefs)
	out.Set("total", len(posts))
	out.Set("edges", edges)
	out.Set("channels", append([]Channel{}, st.Channels...))
	out.Set("plan", s.plans[st.ID])
	return out
}

func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func postIn(posts []*Post, seq int) *Post {
	for _, p := range posts {
		if p.Seq == seq {
			return p
		}
	}
	return nil
}
