package lead

// handoff.go is lead.ts' links (what a chat view shows of leads and
// handoffs), targets and handoff.

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// linkOf is LinkRef.
func (s *Service) linkOf(ctx context.Context, ref, agent string, computer *Computer, title string, at int64) *jsonx.Object {
	kind := "alma"
	if p := ParseRef(ref); p != nil {
		kind = p.Kind
	}
	o := jsonx.NewObject()
	o.Set("ref", ref)
	o.Set("agent", agent)
	o.Set("kind", kind)
	o.Set("computer", computer.json())
	o.Set("title", s.followTitle(ctx, ref, title))
	o.Set("at", at)
	o.Set("open", openOf(ref, computer))
	return o
}

// Links is what a chat view shows: the lead it is, the lead it is in, and
// its handoffs.
func (s *Service) Links(ctx context.Context, q *jsonx.Object) (*jsonx.Object, error) {
	ref, _, err := s.ref(q.Val("ref"), "ref")
	if err != nil {
		return nil, err
	}
	s.lock()
	l := s.leads[ref]
	var ledBy *leadRec
	for _, k := range s.order {
		for _, c := range s.leads[k].Children {
			if c.Ref == ref && !c.Archived {
				ledBy = s.leads[k]
				break
			}
		}
		if ledBy != nil {
			break
		}
	}
	var from *handoffRec
	for i := len(s.handoffs) - 1; i >= 0; i-- {
		if s.handoffs[i].To == ref {
			from = s.handoffs[i]
			break
		}
	}
	body := jsonx.NewObject()
	body.Set("ref", ref)
	start := false
	if l != nil {
		s.seenLead(ref)
		body.Set("lead", s.info(ctx, l))
		body.Set("children", s.views(ctx, l.Children))
		for _, c := range l.Children {
			start = start || !c.Archived
		}
	} else {
		body.Set("lead", nil)
		body.Set("children", []any{})
	}
	if ledBy != nil {
		body.Set("ledBy", s.info(ctx, ledBy))
	} else {
		body.Set("ledBy", nil)
	}
	if from != nil {
		body.Set("handoffFrom", s.linkOf(ctx, from.From, from.FromAgent, s.remoteComputerOf(from.From), from.FromTitle, from.At))
	} else {
		body.Set("handoffFrom", nil)
	}
	to := []any{}
	for _, h := range s.handoffs {
		if h.From == ref {
			to = append(to, s.linkOf(ctx, h.To, h.Agent, h.Computer, h.Title, h.At))
		}
	}
	body.Set("handoffTo", to)
	s.mu.Unlock()
	// Times move every few seconds in nothing the client draws; the etag covers what it does.
	sum := sha1.Sum(jsonx.Marshal(body))
	etag := hex.EncodeToString(sum[:])[:16]
	if e, ok := q.Val("etag").(string); ok && e == etag {
		o := jsonx.NewObject()
		o.Set("unchanged", true)
		return o, nil
	}
	if start {
		s.Start()
	}
	out := jsonx.NewObject()
	out.Set("etag", etag)
	for _, k := range body.Keys() {
		out.Set(k, body.Val(k))
	}
	return out, nil
}

// fetchRemoteAgents reads GET /api/herdr/agents on a paired computer, cached
// for remoteAgentsTTL; ok is false when that computer did not answer with a
// valid {installed: ...} payload.
func (s *Service) fetchRemoteAgents(ctx context.Context, computerID string, timeout time.Duration) (*remoteAgentsCache, bool) {
	s.lock()
	if c := s.remoteAgents[computerID]; c != nil && s.now()-c.at < remoteAgentsTTL {
		s.mu.Unlock()
		return c, true
	}
	s.mu.Unlock()
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	status, body, err := s.host().Remote(rctx, computerID, "GET", "agents", nil)
	if err != nil || status != 200 {
		return nil, false
	}
	o, ok := body.(*jsonx.Object)
	if !ok || !o.Has("installed") {
		return nil, false
	}
	var rec *remoteAgentsCache
	if o.Val("installed") == nil {
		rec = &remoteAgentsCache{at: s.now(), all: true}
	} else if arr, ok := o.Val("installed").([]any); ok {
		found := map[string]bool{}
		for _, x := range arr {
			if a, ok := x.(string); ok {
				found[a] = true
			}
		}
		agents := make([]string, 0, len(found))
		for _, a := range CodingAgents {
			if found[a] {
				agents = append(agents, a)
			}
		}
		rec = &remoteAgentsCache{at: s.now(), agents: agents}
	} else {
		return nil, false
	}
	s.lock()
	s.remoteAgents[computerID] = rec
	s.mu.Unlock()
	return rec, true
}

// Targets is where a conversation can be handed off to.
func (s *Service) Targets(ctx context.Context, q *jsonx.Object) *jsonx.Object {
	h := s.host()
	installed := map[string]bool{}
	if list, err := h.InstalledAgents(ctx); err == nil {
		for _, a := range list {
			installed[a] = true
		}
	}
	computers := s.computers(ctx)
	var computer, cwd, projectID any
	fromComp := ""
	if r, ok := q.Val("ref").(string); ok {
		if p := ParseRef(r); p != nil {
			d := s.describeRef(ctx, p)
			if p.Kind == "herdr" && p.ComputerID != "" {
				computer = p.ComputerID
				fromComp = p.ComputerID
			}
			cwd, projectID = nullIfEmpty(d.cwd), nullIfEmpty(d.projectID)
		}
	}
	reqComp := trimmed(q.Val("computer"))
	perComp := make([]*remoteAgentsCache, len(computers))
	var wg sync.WaitGroup
	for i, c := range computers {
		if c.ID != fromComp && c.ID != reqComp && c.State != "ready" && c.State != "online" && c.State != "" {
			continue
		}
		timeout := remoteAgentsOtherTimeout
		if c.ID == fromComp || c.ID == reqComp {
			timeout = remoteAgentsTimeout
		}
		wg.Add(1)
		go func(idx int, id string, to time.Duration) {
			defer wg.Done()
			if ra, ok := s.fetchRemoteAgents(ctx, id, to); ok {
				perComp[idx] = ra
			}
		}(i, c.ID, timeout)
	}
	wg.Wait()
	def := "alma"
	if d := h.DefaultAgent(ctx); IsAgent(d) && installed[d] {
		def = d
	}
	agent := func(id string, inst bool) *jsonx.Object {
		o := jsonx.NewObject()
		o.Set("id", id)
		o.Set("label", AgentLabel(id))
		o.Set("installed", inst)
		return o
	}
	agents := []any{agent("alma", true)}
	for _, a := range CodingAgents {
		agents = append(agents, agent(a, installed[a]))
	}
	comps := make([]any, len(computers))
	for i, c := range computers {
		o := jsonx.NewObject()
		o.Set("id", c.ID)
		o.Set("label", c.Label)
		o.Set("state", nullIfEmpty(c.State))
		if ra := perComp[i]; ra != nil {
			set := map[string]bool{}
			if !ra.all {
				for _, a := range ra.agents {
					set[a] = true
				}
			}
			cAgents := make([]any, 0, len(CodingAgents))
			for _, a := range CodingAgents {
				cAgents = append(cAgents, agent(a, ra.all || set[a]))
			}
			o.Set("agents", cAgents)
		}
		comps[i] = o
	}
	out := jsonx.NewObject()
	out.Set("agents", agents)
	out.Set("computers", comps)
	out.Set("computer", computer)
	out.Set("cwd", cwd)
	out.Set("projectId", projectID)
	out.Set("defaultAgent", def)
	return out
}

// Handoff continues a conversation in a new one (another agent, or
// another computer) with a brief of where it stands.
func (s *Service) Handoff(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
	fromRef, fromP, err := s.ref(b.Val("from"), "from")
	if err != nil {
		return nil, err
	}
	to, ok := b.Val("to").(*jsonx.Object)
	if !ok {
		to = jsonx.NewObject()
	}
	if !IsAgent(to.Val("agent")) {
		return nil, errf(400, "to.agent is alma, claude, codex, pi, omp, amp, opencode, devin, hermes, agy, grok or codebuddy")
	}
	agent := to.Val("agent").(string)
	computer, err := s.findComputer(ctx, to.Val("computer"))
	if err != nil {
		return nil, err
	}
	if agent == "alma" && computer != nil {
		return nil, errf(400, "an Alma chat runs on this computer")
	}
	effort := trimmed(to.Val("effort"))
	if effort == "" {
		effort = trimmed(to.Val("reasoningEffort"))
	}
	if effort == "" {
		effort = trimmed(b.Val("effort"))
	}
	if effort == "" {
		effort = trimmed(b.Val("reasoningEffort"))
	}
	herdrEffortArgs, err := resolveLeadEffort(agent, effort)
	if err != nil {
		return nil, err
	}
	note := ""
	if n, ok := b.Val("note").(string); ok {
		note = slice16(jsonx.TrimJS(n), 8000)
	}
	d := s.describeRef(ctx, fromP)
	s.lock()
	var fromComputer *Computer
	if fromP.Kind == "herdr" && fromP.ComputerID != "" {
		fromComputer = s.computerLabel(fromP.ComputerID)
	}
	s.mu.Unlock()
	fromAgent, fromTitle := d.agent, d.title
	conv, err := s.conversationOf(ctx, fromP, 60)
	if err != nil {
		conv = nil
	}
	var messages []Message
	if conv != nil {
		messages = conv.messages
	}
	if len(messages) == 0 && note == "" {
		return nil, errf(400, "nothing to hand off: the conversation is empty and there is no note")
	}
	summary := ""
	if len(messages) > 0 {
		clipped := make([]Message, len(messages))
		for i, m := range messages {
			clipped[i] = Message{Role: m.Role, Text: clip(m.Text, 4000)}
		}
		if sm, err := s.host().Summarize(ctx, clip(transcriptText(clipped), 60_000)); err == nil {
			summary = sm
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if summary == "" {
		summary = excerptSummary(messages, 6000)
	}
	// The session file is read where it lies: named with its computer when the next agent runs on another.
	fromCompID, toCompID := "", ""
	if fromP.Kind == "herdr" {
		fromCompID = fromP.ComputerID
	}
	if computer != nil {
		toCompID = computer.ID
	}
	sameComputer := fromCompID == toCompID
	sessionFileOn := ""
	if !sameComputer {
		sessionFileOn = "the computer it was handed off from"
		if fromComputer != nil {
			sessionFileOn = fromComputer.Label
		}
	}
	file := ""
	if conv != nil {
		file = conv.file
	}
	brief := handoffBrief(fromRef, fromTitle, fromAgent, summary, note, "alma lead read "+fromRef+" --limit 40", file, sessionFileOn)
	title := clip(fromTitle, 120)
	model := trimmed(to.Val("model"))
	var toRef string
	if agent == "alma" {
		projectID := trimmed(to.Val("projectId"))
		if projectID == "" {
			projectID = d.projectID
		}
		if projectID == "" && d.cwd != "" && fromP.Kind == "herdr" && fromP.ComputerID == "" {
			// The task's own folder, not the default workspace (Discord: 毛丁).
			if fp, ok := s.host().(FolderProjector); ok {
				projectID = fp.ProjectForFolder(ctx, d.cwd)
			}
		}
		threadID, err := s.host().CreateThread(ctx, title, projectID, model, effort)
		if err != nil {
			return nil, err
		}
		toRef = AlmaRef(threadID)
		status, body := s.host().SendAlma(ctx, threadID, brief, "", model, effort)
		if status >= 400 {
			return nil, errf(status, "%s", orHTTP(errorOf(body), status))
		}
		s.lock()
		s.live[toRef] = &liveRec{State: "starting", Updated: s.now()}
		s.mu.Unlock()
	} else {
		cwd := trimmed(to.Val("cwd"))
		if cwd == "" && sameComputer {
			cwd = d.cwd
		}
		workspace := trimmed(to.Val("workspace"))
		newWorkspace := to.Val("newWorkspace") == true || to.Val("new_workspace") == true || b.Val("newWorkspace") == true || b.Val("new_workspace") == true
		if computer != nil && cwd == "" && workspace == "" {
			return nil, errf(400, "a folder on %s is needed (cwd)", computer.Label)
		}
		hb := jsonx.NewObject()
		hb.Set("text", brief)
		hb.Set("agent", agent)
		hb.Set("title", title)
		if account := trimmed(to.Val("account")); account != "" {
			hb.Set("account", account)
		}
		if cwd != "" {
			hb.Set("cwd", cwd)
		}
		if workspace != "" {
			hb.Set("workspace", workspace)
		}
		if sameComputer && d.workspaceID != "" {
			hb.Set("caller_workspace", d.workspaceID)
		}
		if newWorkspace {
			hb.Set("new_workspace", true)
		}
		var args []any
		if model != "" {
			args = append(args, "--model", model)
		}
		for _, ea := range herdrEffortArgs {
			args = append(args, ea)
		}
		if len(args) > 0 {
			hb.Set("args", args)
		}
		pane, err := s.startHerdr(ctx, computer, hb, !sameComputer)
		if err != nil {
			return nil, err
		}
		toRef = HerdrRef(pane, toCompID)
		s.lock()
		s.freshAt[toRef] = s.now()
		s.live[toRef] = &liveRec{State: "starting", Updated: s.now()}
		s.mu.Unlock()
	}
	s.lock()
	at := s.now()
	s.handoffs = append(s.handoffs, &handoffRec{From: fromRef, To: toRef, Agent: agent, FromAgent: fromAgent, Computer: computer,
		Title: title, FromTitle: fromTitle, Note: clip(note, 500), At: at})
	if n := len(s.handoffs); n > handoffsMax {
		s.handoffs = append([]*handoffRec(nil), s.handoffs[n-handoffsMax:]...)
	}
	// A thread of a lead hands its work on inside that lead.
	var child any
	var lead *leadRec
	for _, k := range s.order {
		for _, c := range s.leads[k].Children {
			if c.Ref == fromRef {
				lead = s.leads[k]
				break
			}
		}
		if lead != nil {
			break
		}
	}
	var linkLeadID, linkChildID string
	if lead != nil {
		rec, err := s.addChild(lead, &childRec{Ref: toRef, Agent: agent, Computer: computer, Title: title, Origin: "handoff", Brief: note}, "")
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		for _, c := range lead.Children {
			if c.Ref == fromRef {
				c.Archived = true
				break
			}
		}
		if lp, tp := ParseRef(lead.Ref), ParseRef(toRef); lp != nil && lp.Kind == "alma" && tp != nil && tp.Kind == "alma" {
			linkLeadID, linkChildID = lp.ThreadID, tp.ThreadID
		}
		child = s.view(ctx, rec)
	}
	s.save()
	s.mu.Unlock()
	if linkLeadID != "" && linkChildID != "" {
		if linker, ok := s.host().(ChildLinker); ok {
			linker.LinkLeadChild(ctx, linkChildID, linkLeadID)
		}
	}
	if fromP.Kind == "alma" {
		where := "another Alma chat"
		if agent != "alma" {
			where = AgentLabel(agent)
			if computer != nil {
				where += " on " + computer.Label
			}
		}
		s.host().Notice(ctx, fromP.ThreadID, "Handed off to "+where+" ("+toRef+").")
	}
	refs := []string{fromRef, toRef}
	if lead != nil {
		refs = append(refs, lead.Ref)
	}
	s.changed(refs...)
	out := jsonx.NewObject()
	out.Set("target", s.linkOf(ctx, toRef, agent, computer, title, at))
	out.Set("child", child)
	return out, nil
}
