package board

// store.go is boards.json: { boards, cards }, written as Node writes it
// (JSON.stringify with a one-space indent, through a temp file).

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"strconv"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func joinDir(parts ...string) string { return filepath.Join(parts...) }

func dirOf(p string) string { return filepath.Dir(p) }

func removeDir(dir string) {
	if dir == "" {
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		log.Printf("[board] removing files failed: %v", err)
	}
}

func (b *Board) json() *jsonx.Object {
	o := jsonx.NewRecord(14)
	o.Set("id", b.ID)
	o.Set("name", b.Name)
	o.Set("parallel", b.Parallel)
	o.Set("follow", b.Follow)
	o.Set("createdAt", b.CreatedAt)
	o.Set("updatedAt", b.UpdatedAt)
	for _, f := range [][2]string{{"workspace", b.Workspace}, {"workspaceFolder", b.WorkspaceFolder}, {"cwd", b.Cwd}, {"agent", b.Agent}, {"model", b.Model}} {
		if f[1] != "" {
			o.Set(f[0], f[1])
		}
	}
	if b.ArchiveDone != nil {
		o.Set("archiveDone", *b.ArchiveDone)
	}
	if b.Worktrees != nil {
		o.Set("worktrees", *b.Worktrees)
	}
	for _, f := range [][2]string{{"worktreeBase", b.WorktreeBase}, {"followTarget", b.FollowTarget}, {"squadId", b.SquadID}} {
		if f[1] != "" {
			o.Set(f[0], f[1])
		}
	}
	if b.Verify != nil {
		o.Set("verify", toJSONValue(b.Verify))
	}
	if b.Autopilot != nil {
		o.Set("autopilot", toJSONValue(b.Autopilot))
	}
	if b.Pause != "" {
		o.Set("pause", b.Pause)
	}
	if b.ProjectDir != "" {
		o.Set("projectDir", b.ProjectDir)
	}
	if b.Issues != nil {
		o.Set("issues", b.Issues.json())
	}
	if b.IssuesError != "" {
		o.Set("issuesError", b.IssuesError)
	}
	if b.ProjectSync != nil {
		o.Set("projectSync", b.ProjectSync.json())
	}
	if b.ProjectSyncError != "" {
		o.Set("projectSyncError", b.ProjectSyncError)
	}
	if b.Gather != nil {
		g := jsonx.NewRecord(2)
		g.Set("paneId", b.Gather.PaneID)
		g.Set("at", b.Gather.At)
		o.Set("gather", g)
	}
	return o
}

func (c *Chat) json() *jsonx.Object {
	o := jsonx.NewRecord(6)
	o.Set("paneId", c.PaneID)
	o.Set("workspaceId", c.WorkspaceID)
	o.Set("workspace", c.Workspace)
	o.Set("agent", c.Agent)
	return o
}

func (e Event) json() *jsonx.Object {
	o := jsonx.NewRecord(6)
	o.Set("at", e.At)
	o.Set("event", e.Event)
	for _, f := range [][2]string{{"from", e.From}, {"to", e.To}, {"paneId", e.PaneID}, {"note", e.Note}} {
		if f[1] != "" {
			o.Set(f[0], f[1])
		}
	}
	return o
}

func (a Attachment) meta() *jsonx.Object {
	o := jsonx.NewRecord(7)
	o.Set("id", a.ID)
	o.Set("name", a.Name)
	o.Set("kind", a.Kind)
	o.Set("bytes", a.Bytes)
	if a.Mime != "" {
		o.Set("mime", a.Mime)
	}
	o.Set("addedAt", a.AddedAt)
	return o
}

func (a Attachment) json() *jsonx.Object {
	o := a.meta()
	o.Set("path", a.Path)
	return o
}

// fields is the card as JSON: for a client (view: attachments always,
// its chat left to cardView) or for boards.json.
func (c *Card) fields(view bool) *jsonx.Object {
	o := jsonx.NewRecord(21)
	o.Set("id", c.ID)
	o.Set("boardId", c.BoardID)
	o.Set("title", c.Title)
	o.Set("body", c.Body)
	o.Set("column", c.Column)
	o.Set("order", c.Order)
	o.Set("createdAt", c.CreatedAt)
	o.Set("updatedAt", c.UpdatedAt)
	for _, f := range [][2]string{
		{"workspace", c.Workspace}, {"workspaceFolder", c.WorkspaceFolder}, {"cwd", c.Cwd},
		{"agent", c.Agent}, {"model", c.Model}, {"reasoningEffort", c.ReasoningEffort},
		{"worktreeMode", c.WorktreeMode}, {"worktreePath", c.WorktreePath}, {"worktreeBase", c.WorktreeBase},
		{"accountId", c.AccountID}, {"computerId", c.ComputerID},
	} {
		if f[1] != "" {
			o.Set(f[0], f[1])
		}
	}
	if c.Verify != nil {
		o.Set("verify", toJSONValue(c.Verify))
	}
	if c.Autopilot != nil {
		o.Set("autopilot", toJSONValue(c.Autopilot))
	}
	if len(c.History) > 0 {
		h := make([]any, len(c.History))
		for i, e := range c.History {
			h[i] = e.json()
		}
		o.Set("history", h)
	}
	if len(c.Attachments) > 0 || view {
		as := make([]any, len(c.Attachments))
		for i, a := range c.Attachments {
			as[i] = a.json()
		}
		o.Set("attachments", as)
	}
	if !view && c.Chat != nil {
		o.Set("chat", c.Chat.json())
	}
	if c.LastReply != nil {
		o.Set("lastReply", *c.LastReply)
	}
	if c.Error != nil {
		o.Set("error", *c.Error)
	}
	if c.StartedAt != "" {
		o.Set("startedAt", c.StartedAt)
	}
	if c.FinishedAt != "" {
		o.Set("finishedAt", c.FinishedAt)
	}
	if c.Issue != nil {
		o.Set("issue", c.Issue.json())
	}
	if c.Item != nil {
		o.Set("item", c.Item.json())
	}
	if c.Tracked {
		o.Set("tracked", true)
	}
	return o
}

func str(o *jsonx.Object, k string) string {
	s, _ := o.Val(k).(string)
	return s
}

func num(o *jsonx.Object, k string) float64 {
	n, _ := o.Val(k).(float64)
	return n
}

func strPtr(o *jsonx.Object, k string) *string {
	if s, ok := o.Val(k).(string); ok {
		return &s
	}
	return nil
}

func parseAttachment(o *jsonx.Object) Attachment {
	return Attachment{ID: str(o, "id"), Name: str(o, "name"), Kind: str(o, "kind"), Bytes: int64(num(o, "bytes")), Mime: str(o, "mime"), AddedAt: str(o, "addedAt"), Path: str(o, "path")}
}

func (s *Service) load() {
	if s.o.File == "" {
		return
	}
	raw, err := os.ReadFile(s.o.File)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("[board] reading boards failed: %v", err)
		}
		return
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		log.Printf("[board] reading boards failed: %v", err)
		return
	}
	root, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	ids := map[string]bool{}
	list, _ := root.Val("boards").([]any)
	for _, x := range list {
		o, ok := jsonx.AsObject(x)
		if !ok || str(o, "id") == "" || str(o, "name") == "" {
			continue
		}
		b := &Board{
			ID: str(o, "id"), Name: str(o, "name"), Workspace: str(o, "workspace"), WorkspaceFolder: str(o, "workspaceFolder"), Cwd: str(o, "cwd"), Agent: str(o, "agent"),
			Model: str(o, "model"), Parallel: int(num(o, "parallel")), Pause: str(o, "pause"), Follow: o.Val("follow") == true,
			CreatedAt: str(o, "createdAt"), UpdatedAt: str(o, "updatedAt"), ProjectDir: str(o, "projectDir"),
		}
		if a, ok := o.Val("archiveDone").(bool); ok {
			b.ArchiveDone = &a
		}
		if w, ok := o.Val("worktrees").(bool); ok {
			b.Worktrees = &w
		}
		b.WorktreeBase = str(o, "worktreeBase")
		b.FollowTarget = str(o, "followTarget")
		b.SquadID = str(o, "squadId")
		b.Verify = verifyFromAny(o.Val("verify"))
		b.Autopilot = autopilotFromAny(o.Val("autopilot"))
		b.Issues = IssueSyncFrom(o.Val("issues"))
		if b.Issues != nil {
			b.IssuesError = str(o, "issuesError")
		}
		b.ProjectSync = ProjectLinkFrom(o.Val("projectSync"))
		if b.ProjectSync != nil {
			b.ProjectSyncError = str(o, "projectSyncError")
		}
		if g, ok := jsonx.AsObject(o.Val("gather")); ok && str(g, "paneId") != "" {
			b.Gather = &Gather{PaneID: str(g, "paneId"), At: str(g, "at")}
		}
		ids[b.ID] = true
		s.boards = append(s.boards, b)
	}
	list, _ = root.Val("cards").([]any)
	for _, x := range list {
		o, ok := jsonx.AsObject(x)
		if !ok || str(o, "id") == "" || !ids[str(o, "boardId")] || colIndex(str(o, "column")) < 0 {
			continue
		}
		c := &Card{
			ID: str(o, "id"), BoardID: str(o, "boardId"), Title: str(o, "title"), Body: str(o, "body"), Column: str(o, "column"),
			Order: int(num(o, "order")), Workspace: str(o, "workspace"), WorkspaceFolder: str(o, "workspaceFolder"), Cwd: str(o, "cwd"), Agent: str(o, "agent"), Model: str(o, "model"),
			ReasoningEffort: str(o, "reasoningEffort"),
			WorktreeMode:    str(o, "worktreeMode"),
			WorktreePath:    str(o, "worktreePath"),
			WorktreeBase:    str(o, "worktreeBase"),
			AccountID:       str(o, "accountId"),
			ComputerID:      str(o, "computerId"),
			Verify:          verifyFromAny(o.Val("verify")),
			Autopilot:       autopilotFromAny(o.Val("autopilot")),
			LastReply:       strPtr(o, "lastReply"), Error: strPtr(o, "error"), CreatedAt: str(o, "createdAt"), UpdatedAt: str(o, "updatedAt"),
			StartedAt: str(o, "startedAt"), FinishedAt: str(o, "finishedAt"),
		}
		c.Issue = IssueRefFrom(o.Val("issue"))
		c.Item = ItemRefFrom(o.Val("item"))
		c.Tracked = o.Val("tracked") == true
		if ch, ok := jsonx.AsObject(o.Val("chat")); ok {
			c.Chat = &Chat{PaneID: str(ch, "paneId"), WorkspaceID: str(ch, "workspaceId"), Workspace: str(ch, "workspace"), Agent: str(ch, "agent")}
		}
		hs, _ := o.Val("history").([]any)
		for _, h := range hs {
			if e, ok := jsonx.AsObject(h); ok {
				c.History = append(c.History, Event{At: str(e, "at"), Event: str(e, "event"), From: str(e, "from"), To: str(e, "to"), PaneID: str(e, "paneId"), Note: str(e, "note")})
			}
		}
		as, _ := o.Val("attachments").([]any)
		for _, a := range as {
			if ao, ok := jsonx.AsObject(a); ok && str(ao, "id") != "" && str(ao, "name") != "" && str(ao, "path") != "" {
				c.Attachments = append(c.Attachments, parseAttachment(ao))
			}
		}
		s.cards = append(s.cards, c)
	}
}

// save writes boards.json (every board and card, with what only this
// computer knows) and the project files; the project folders it could not
// write, with why.
func (s *Service) save() map[string]string {
	file := s.o.File
	if file == "" {
		return s.saveProjects()
	}
	boards := make([]any, len(s.boards))
	for i, b := range s.boards {
		boards[i] = b.json()
	}
	cards := make([]any, len(s.cards))
	for i, c := range s.cards {
		cards[i] = c.fields(false)
	}
	root := jsonx.NewRecord(2)
	root.Set("boards", boards)
	root.Set("cards", cards)
	err := os.MkdirAll(filepath.Dir(file), 0o777)
	if err == nil {
		tmp := file + "." + strconv.Itoa(os.Getpid()) + ".tmp"
		if err = os.WriteFile(tmp, jsonx.MarshalIndent(root, " "), 0o666); err == nil {
			err = os.Rename(tmp, file)
		}
	}
	if err != nil {
		log.Printf("[board] saving boards failed: %v", err)
	}
	return s.saveProjects()
}
