package board

import (
	"sort"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// GatherTitle is gatherTitle: the title of the chat Gather sends.
func GatherTitle(b *Board) string {
	return clip("Sync “"+b.Name+"” from agents", 60)
}

// GatherCard is one card the chat Gather sends is told to fill in.
type GatherCard struct {
	ID, PaneID, Agent, Status string
}

// GatherPrompt is gatherPrompt: what the chat Gather sends is told.
func GatherPrompt(b *Board, cards []GatherCard) string {
	lines := []string{
		`Fill in the board "` + trim(collapse(b.Name)) + `" (` + b.ID + `) with what every coding agent on this computer is working on.`,
		"",
		"Alma has put each agent chat on the board as one card, in the column of its state (In progress: working, or waiting on the user; Review: stopped). Make each of these cards say what its chat is doing:",
	}
	for _, c := range cards {
		lines = append(lines, "- "+c.ID+"  chat "+c.PaneID+" ("+c.Agent+", "+c.Status+")")
	}
	lines = append(lines,
		"",
		"For each card: read its chat with `alma herdr read --pane <chat> --lines 200`, then run",
		"`alma board edit <card> --title \"<its task, 3-8 words>\" --body \"<2-4 short lines: what it is doing, where it stands, what it waits on>\"`.",
		"Write both in the language the user writes to that chat in. (If `alma` is not found, it is `~/.local/bin/alma`.)",
		"",
		"Only edit these cards: do not add, move or delete cards, and send nothing to the chats. Running this again edits the same cards. When done, answer with one line: how many cards you filled in.",
	)
	return strings.Join(lines, "\n")
}

// Gather is gather: every agent chat no card holds becomes a card on the
// board, in the column of its state, followed like a card's own chat; then
// a chat is sent to read the chats and word their cards. Again later: no
// chat gets a second card, and the chat sent before is used again (left
// alone while it works).
func (s *Service) Gather(idOrName string, from From) (*jsonx.Object, error) {
	s.lock()
	defer s.unlock()
	s.syncProjects()
	b, err := s.findBoard(idOrName)
	if err != nil {
		return nil, err
	}
	h := s.host()
	if h == nil {
		return nil, &Error{502, "herdr_unavailable", "herdr is not set up on this computer"}
	}
	s.unlock()
	h.EnsureOnline()
	s.lock()
	if !h.Online() {
		return nil, &Error{502, "herdr_unavailable", "herdr is not running"}
	}
	all := h.Panes()
	var panes []*Pane
	for _, p := range all {
		if p.Agent != "" {
			panes = append(panes, p)
		}
	}
	sort.Slice(panes, func(i, j int) bool { return lessJS(panes[i].PaneID, panes[j].PaneID) })
	held := map[string]bool{}
	for _, c := range s.cards {
		if c.Chat != nil {
			held[c.Chat.PaneID] = true
		}
	}
	for _, x := range s.boards {
		if x.Gather != nil {
			held[x.Gather.PaneID] = true
		}
	}
	added := 0
	here, wrong := boardPlace(b).spaces(s.workspaces())
	for _, p := range panes {
		if held[p.PaneID] || wrong != nil || here != nil && !here[p.WorkspaceID] {
			continue
		}
		status := p.AgentStatus
		if status == "" {
			status = "unknown"
		}
		column := "review"
		if status == "working" || status == "blocked" {
			column = "doing"
		}
		workspace := p.Workspace
		if workspace == "" {
			workspace = p.WorkspaceID
		}
		title := p.TurnTitle
		if title == "" {
			title = p.TerminalTitleStripped
		}
		if title == "" {
			where := workspace
			if where == "" {
				where = "herdr"
			}
			title = p.Agent + " in " + where
		}
		at := s.nowIso()
		c := &Card{
			ID: newID("c"), BoardID: b.ID, Title: clip(trim(collapse(title)), titleMax), Column: column,
			Order: len(s.cardsOf(b.ID, column)), Chat: &Chat{PaneID: p.PaneID, WorkspaceID: p.WorkspaceID, Workspace: workspace, Agent: p.Agent},
			Tracked: true, CreatedAt: at, UpdatedAt: at, StartedAt: at,
		}
		if column == "review" {
			c.FinishedAt = at
		}
		s.log(c, Event{Event: "created", To: column, PaneID: p.PaneID, Note: "from its " + p.Agent + " chat"})
		s.cards = append(s.cards, c)
		held[p.PaneID] = true
		added++
	}
	if added > 0 {
		s.save()
		s.changed(b.ID)
	}
	var cards []GatherCard
	for _, c := range s.cardsOf(b.ID, "") {
		if !c.Tracked || c.Chat == nil || all[c.Chat.PaneID] == nil || all[c.Chat.PaneID].Agent == "" {
			continue
		}
		st := all[c.Chat.PaneID].AgentStatus
		if st == "" {
			st = "unknown"
		}
		cards = append(cards, GatherCard{ID: c.ID, PaneID: c.Chat.PaneID, Agent: c.Chat.Agent, Status: st})
	}
	done := func(paneID, errMsg string) *jsonx.Object {
		o := jsonx.NewRecord(6)
		o.Set("board", s.boardView(b, s.panes()))
		o.Set("added", added)
		ids := make([]any, len(cards))
		for i, c := range cards {
			ids[i] = c.ID
		}
		o.Set("cards", ids)
		if paneID != "" {
			o.Set("paneId", paneID)
		}
		if errMsg != "" {
			o.Set("error", errMsg)
		}
		return o
	}
	if len(cards) == 0 {
		if wrong != nil {
			return done("", wrong.Error()), nil
		}
		return done("", ""), nil
	}
	// The chat sent before, still open: busy, it is left to finish; else it
	// is sent the board again.
	var before *Pane
	if b.Gather != nil {
		if p := all[b.Gather.PaneID]; p != nil && p.Agent != "" {
			before = p
		}
	}
	if before != nil && (before.AgentStatus == "working" || before.AgentStatus == "blocked") {
		return done(before.PaneID, ""), nil
	}
	if before == nil && boardPlace(b).empty() {
		return done("", "Say where it runs: set the board’s workspace or folder."), nil
	}
	body := jsonx.NewObject()
	body.Set("text", GatherPrompt(b, cards))
	if before != nil {
		body.Set("pane", before.PaneID)
	} else {
		to, err := boardPlace(b).target(s.workspaces())
		if err != nil {
			return done("", err.Error()), nil
		}
		if to.workspace != "" {
			body.Set("workspace", to.workspace)
		}
		if to.cwd != "" {
			body.Set("cwd", to.cwd)
		}
		if to.fresh {
			body.Set("new_workspace", true)
		}
		if b.Agent != "" {
			body.Set("agent", b.Agent)
		}
		body.Set("title", GatherTitle(b))
		if b.Model != "" {
			body.Set("args", []any{"--model", b.Model})
		}
	}
	if from.ThreadID != "" {
		body.Set("thread_id", from.ThreadID)
	}
	s.unlock()
	res, err := h.Start(body, "")
	s.lock()
	if err != nil {
		return done("", err.Error()), nil
	}
	if s.findBoardByID(b.ID) == nil {
		return done(res.PaneID, ""), nil
	}
	b.Gather = &Gather{PaneID: res.PaneID, At: s.nowIso()}
	s.save()
	s.changed(b.ID)
	return done(res.PaneID, ""), nil
}

// findBoardByID is the board with this id, still here (nil once deleted).
func (s *Service) findBoardByID(id string) *Board {
	for _, b := range s.boards {
		if b.ID == id {
			return b
		}
	}
	return nil
}
