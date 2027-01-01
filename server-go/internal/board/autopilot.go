package board

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/autopilot"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// AccountInfo describes one Herdr-managed account for optional rotation across tracks.
type AccountInfo struct {
	ID, Name, Agent, Dir string
}

// Optional extended Host capabilities (nil-safe so legacy test doubles stay unchanged).
type interruptHost interface {
	Interrupt(paneID string) error
}

type progressHost interface {
	PaneProgress(paneID string) *autopilot.ToolProgress
}

type accountsHost interface {
	Accounts(agent string) []AccountInfo
}

// ActiveAutopilotCount returns the number of currently running autopilot runs across all boards.
func (s *Service) ActiveAutopilotCount() int {
	if s.ap == nil {
		return 0
	}
	return s.ap.ActiveCount()
}

// boardAutopilotRunner implements autopilot.Runner backed by board.Service & its Host.
type boardAutopilotRunner struct {
	s *Service
}

func (r *boardAutopilotRunner) StartTrack(ctx context.Context, req autopilot.StartTrackReq) (autopilot.StartTrackRes, error) {
	h := r.s.host()
	if h == nil {
		return autopilot.StartTrackRes{}, errors.New("herdr is not set up on this computer")
	}
	h.EnsureOnline()
	if !h.Online() {
		return autopilot.StartTrackRes{}, errors.New("herdr is not running")
	}
	worktreePath := req.Cwd
	branch := ""
	useHerdrWorktree := req.Worktree
	if req.Worktree && req.Cwd != "" && req.ComputerID == "" {
		wtBaseDir := filepath.Join(os.TempDir(), "alma-autopilot-wt", req.BoardID)
		if r.s.filesDir != "" {
			wtBaseDir = filepath.Join(r.s.filesDir, req.BoardID, "worktrees")
		}
		brName := "alma/" + req.CardID + "-" + req.TrackID
		if wtPath, werr := autopilot.CreateTrackWorktree(ctx, req.Cwd, wtBaseDir, brName, req.WorktreeBase); werr == nil {
			worktreePath = wtPath
			branch = brName
			useHerdrWorktree = false
		}
	}

	body := jsonx.NewObject()
	body.Set("text", req.Prompt)
	if req.Workspace != "" {
		body.Set("workspace", req.Workspace)
	}
	if worktreePath != "" {
		body.Set("cwd", worktreePath)
	}
	body.Set("new_workspace", true)
	if useHerdrWorktree {
		body.Set("worktree", true)
		if req.WorktreeBase != "" {
			body.Set("worktreeBase", req.WorktreeBase)
		}
	}
	if req.Agent != "" {
		body.Set("agent", req.Agent)
	}
	if req.Model != "" {
		body.Set("args", []any{"--model", req.Model})
	}
	if req.Effort != "" {
		body.Set("reasoningEffort", req.Effort)
	}
	if req.AccountID != "" {
		body.Set("account", req.AccountID)
	}
	if len(req.Env) > 0 {
		eo := jsonx.NewRecord(len(req.Env))
		for k, v := range req.Env {
			eo.Set(k, v)
		}
		body.Set("env", eo)
	}
	body.Set("title", clip(req.Title, 60))

	st, err := h.Start(body, "")
	if err != nil {
		return autopilot.StartTrackRes{}, err
	}

	// Bind the primary chat on the card if it does not have one yet.
	r.s.lock()
	if c, cerr := r.s.findCard(req.CardID); cerr == nil {
		if c.Chat == nil {
			c.Chat = &Chat{
				PaneID:      st.PaneID,
				WorkspaceID: st.WorkspaceID,
				Workspace:   st.Workspace,
				Agent:       st.Agent,
			}
			r.s.save()
			r.s.changed(c.BoardID)
		}
	}
	r.s.unlock()

	if branch == "" {
		branch = st.Branch
	}
	if st.Cwd != "" && useHerdrWorktree {
		worktreePath = st.Cwd
	}

	return autopilot.StartTrackRes{
		PaneID:       st.PaneID,
		WorkspaceID:  st.WorkspaceID,
		Workspace:    st.Workspace,
		Agent:        st.Agent,
		WorktreePath: worktreePath,
		Branch:       branch,
	}, nil
}

func (r *boardAutopilotRunner) SendPrompt(_ context.Context, paneID, text string) error {
	h := r.s.host()
	if h == nil {
		return errors.New("herdr is not set up on this computer")
	}
	body := jsonx.NewObject()
	body.Set("pane", paneID)
	body.Set("text", text)
	_, err := h.Start(body, "")
	return err
}

func (r *boardAutopilotRunner) Interrupt(_ context.Context, paneID string) error {
	if ih, ok := r.s.host().(interruptHost); ok {
		return ih.Interrupt(paneID)
	}
	return nil
}

func (r *boardAutopilotRunner) PaneStatus(paneID string) (string, bool) {
	h := r.s.host()
	if h == nil || !h.Online() {
		return "", false
	}
	panes := h.Panes()
	if panes == nil {
		return "", false
	}
	p := panes[paneID]
	if p == nil || p.Agent == "" {
		return "", false
	}
	return p.AgentStatus, true
}

func (r *boardAutopilotRunner) PaneProgress(paneID string) *autopilot.ToolProgress {
	if ph, ok := r.s.host().(progressHost); ok {
		return ph.PaneProgress(paneID)
	}
	return nil
}

func (r *boardAutopilotRunner) PickAccount(agent string, exclude []string) string {
	ah, ok := r.s.host().(accountsHost)
	if !ok {
		return ""
	}
	list := ah.Accounts(agent)
	for _, a := range list {
		if a.ID != "" && !contains(exclude, a.ID) {
			return a.ID
		}
	}
	if len(list) > 0 {
		return list[0].ID
	}
	return ""
}

func (r *boardAutopilotRunner) Review(ctx context.Context, systemPrompt, userPrompt, preferredModel string) (string, error) {
	if r.s.o.Review == nil {
		return "", nil
	}
	return r.s.o.Review(ctx, systemPrompt, userPrompt, preferredModel)
}

func (r *boardAutopilotRunner) Notify(ctx context.Context, boardID, cardID, title, body string, urgent bool) {
	if r.s.o.Notify != nil {
		r.s.o.Notify(ctx, boardID, cardID, title, body, urgent)
	}
}

func (r *boardAutopilotRunner) OnRunChanged(boardID, cardID, kind, etag string) {
	if r.s.o.RunChanged != nil {
		r.s.o.RunChanged(boardID, cardID, kind, etag)
	}
	if kind == "attempt" || kind == "done" || kind == "needs_you" {
		if r.s.o.Changed != nil {
			r.s.o.Changed(boardID)
		}
	}
}

func (r *boardAutopilotRunner) OnRunFinished(boardID, cardID, status, summary string) {
	r.s.lock()
	c, err := r.s.findCard(cardID)
	if err != nil {
		r.s.unlock()
		return
	}
	if status == "completed" && c.Column == "doing" {
		r.s.toReview(c, summary)
		r.s.log(c, Event{Event: "autopilot_done", Note: summary})
		r.s.save()
		r.s.changed(boardID)
		r.s.autoRun(boardID)
	} else {
		if summary != "" {
			s := clip(trim(summary), replyMax)
			c.LastReply = &s
		}
		r.s.log(c, Event{Event: "autopilot_" + status, Note: summary})
		r.s.save()
		r.s.changed(boardID)
	}
	r.s.unlock()
}

// startAutopilotCardLocked starts an autopilot run for card c (lock held on entry and return).
func (s *Service) startAutopilotCardLocked(c *Card, b *Board, to target, verifyOverride *autopilot.VerifySpec, policyOverride *autopilot.Policy) (*autopilot.RunState, error) {
	if s.ap == nil {
		return nil, errors.New("autopilot manager not initialized")
	}

	repoDir := FolderPath(to.cwd)
	if repoDir == "" && b != nil {
		if d, err := s.projectDirOf(b); err == nil {
			repoDir = d
		}
	}
	if repoDir == "" {
		repoDir = FolderPath(c.Cwd)
	}
	if repoDir == "" && b != nil {
		repoDir = FolderPath(b.Cwd)
	}
	if repoDir == "" {
		return nil, bad("a project folder is required for autopilot verification")
	}

	v := verifyOverride
	if v == nil {
		v = effectiveVerify(c, b)
	}
	if v == nil || strings.TrimSpace(v.Command) == "" {
		// Automatically resolve and dry-run verify command via LLM + repo signals (zero manual input!).
		cardTitle, cardBody := c.Title, c.Body
		userGoal := ""
		if v != nil {
			userGoal = v.Goal
		}
		userPrefs := v
		ask := s.llmAskFunc()
		s.unlock()
		resolved := autopilot.ResolveVerify(context.Background(), autopilot.ResolveVerifyInput{
			Dir:       repoDir,
			Goal:      userGoal,
			CardTitle: cardTitle,
			CardBody:  cardBody,
			Ask:       ask,
			DryRun:    true,
		})
		s.lock()
		merged := resolved.Verify
		if userPrefs != nil {
			if userPrefs.Goal != "" && merged.Goal == "" {
				merged.Goal = userPrefs.Goal
			}
			if userPrefs.ReviewGate != nil && userPrefs.ReviewGate.Enabled {
				rg := *userPrefs.ReviewGate
				if rg.Criteria == "" && merged.Goal != "" {
					rg.Criteria = merged.Goal
				}
				merged.ReviewGate = &rg
			}
			if len(userPrefs.FrozenPaths) > 0 {
				merged.FrozenPaths = userPrefs.FrozenPaths
			}
			if userPrefs.Metric != nil && strings.TrimSpace(userPrefs.Metric.Name) != "" {
				merged.Metric = userPrefs.Metric
			}
			if userPrefs.SimplicityBias {
				merged.SimplicityBias = true
			}
		}
		v = &merged
	}
	pol := policyOverride
	if pol == nil {
		pol = effectiveAutopilot(c, b)
	}
	var effPol autopilot.Policy
	if pol != nil {
		effPol = *pol
	}
	effPol.Enabled = true

	wtBase := c.WorktreeBase
	if wtBase == "" && b != nil {
		wtBase = b.WorktreeBase
	}
	agent := c.Agent
	if agent == "" && b != nil {
		agent = b.Agent
	}
	model := CardModel(c, b)

	in := autopilot.StartInput{
		BoardID:      c.BoardID,
		CardID:       c.ID,
		CardTitle:    c.Title,
		CardBody:     c.Body,
		Workspace:    to.workspace,
		RepoRoot:     repoDir,
		WorktreeBase: wtBase,
		DefaultAgent: agent,
		DefaultModel: model,
		Effort:       c.ReasoningEffort,
		AccountID:    c.AccountID,
		ComputerID:   c.ComputerID,
		Verify:       *v,
		Policy:       effPol,
	}

	s.unlock()
	run, err := s.ap.StartRun(context.Background(), in)
	s.lock()
	if err != nil {
		return nil, err
	}

	if c.Column != "doing" {
		s.place(c, "doing", -1)
	}
	c.Error = nil
	c.LastReply = nil
	c.FinishedAt = ""
	c.StartedAt = s.nowIso()
	c.UpdatedAt = c.StartedAt
	s.log(c, Event{Event: "autopilot_started", Note: v.Command})
	delete(s.missing, c.ID)
	s.save()
	s.changed(c.BoardID)
	return run, nil
}

// ── REST Service Methods for Runs, Overview, Verify Detection & Import ──

// Overview returns cross-project active boards/cards/runs (#1141).
func (s *Service) Overview() *jsonx.Object {
	s.lock()
	defer s.unlock()
	s.syncProjects()
	panes := s.panes()

	activeCards := []any{}
	needsYouCards := []any{}
	boards := []any{}
	totalDoing, totalNeedsYou, totalReview := 0, 0, 0

	for _, b := range s.boards {
		if s.absent[b.ID] {
			continue
		}
		bv := s.boardView(b, panes)
		boards = append(boards, bv)
		for _, c := range s.cardsOf(b.ID, "") {
			if c.Column == "doing" {
				totalDoing++
				cv := s.cardView(c, panes)
				cv.Set("boardName", b.Name)
				activeCards = append(activeCards, cv)
				if s.needsYou(c, panes) {
					totalNeedsYou++
					needsYouCards = append(needsYouCards, cv)
				}
			} else if c.Column == "review" {
				totalReview++
			}
		}
	}

	var runs []autopilot.RunSummary
	activeRuns := 0
	if s.ap != nil {
		runs = s.ap.AllSummaries()
		for _, r := range runs {
			if r.Status == "running" || r.Status == "paused" {
				activeRuns++
			}
		}
	}

	out := jsonx.NewRecord(8)
	out.Set("boards", boards)
	out.Set("activeCards", activeCards)
	out.Set("needsYouCards", needsYouCards)
	out.Set("runs", toJSONValue(runs))
	counts := jsonx.NewRecord(4)
	counts.Set("doing", totalDoing)
	counts.Set("needsYou", totalNeedsYou)
	counts.Set("review", totalReview)
	counts.Set("activeRuns", activeRuns)
	out.Set("counts", counts)
	return out
}

func (s *Service) llmAskFunc() autopilot.LLMAskFn {
	if s.o.Review == nil {
		return nil
	}
	return func(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
		return s.o.Review(ctx, systemPrompt, userPrompt, "")
	}
}

// DetectVerify suggests ready-to-use verification presets for a folder or board.
func (s *Service) DetectVerify(dir, boardIDOrName string) (*jsonx.Object, error) {
	resolved := FolderPath(dir)
	if resolved == "" && boardIDOrName != "" {
		s.lock()
		s.syncProjects()
		if b, err := s.findBoard(boardIDOrName); err == nil {
			if d, derr := s.projectDirOf(b); derr == nil {
				resolved = d
			} else {
				resolved = FolderPath(b.Cwd)
			}
		}
		s.unlock()
	}
	presets := autopilot.DetectVerifyPresets(resolved)
	if presets == nil {
		presets = []autopilot.VerifyPreset{}
	}
	out := jsonx.NewRecord(2)
	out.Set("dir", resolved)
	out.Set("presets", toJSONValue(presets))
	return out, nil
}

// ResolveVerifyAPI runs LLM-driven verification selection + optional host dry-run
// for a folder, board, or specific card (POST /api/boards/detect-verify).
func (s *Service) ResolveVerifyAPI(ctx context.Context, in *jsonx.Object) (*jsonx.Object, error) {
	dir := trim(str(in, "dir"))
	boardID := trim(str(in, "boardId"))
	cardID := trim(str(in, "cardId"))
	goal := trim(str(in, "goal"))
	title := trim(str(in, "title"))
	body := trim(str(in, "body"))
	dryRun := true
	if in.Has("dryRun") {
		if b, ok := in.Val("dryRun").(bool); ok {
			dryRun = b
		}
	}

	resolved := FolderPath(dir)
	if cardID != "" || (resolved == "" && boardID != "") {
		s.lock()
		s.syncProjects()
		var b *Board
		if cardID != "" {
			if c, err := s.findCard(cardID); err == nil {
				b = s.boardOf(c)
				if title == "" {
					title = c.Title
				}
				if body == "" {
					body = c.Body
				}
				if resolved == "" {
					resolved = FolderPath(c.Cwd)
				}
			}
		}
		if b == nil && boardID != "" {
			b, _ = s.findBoard(boardID)
		}
		if resolved == "" && b != nil {
			if d, derr := s.projectDirOf(b); derr == nil {
				resolved = d
			} else {
				resolved = FolderPath(b.Cwd)
			}
		}
		s.unlock()
	}
	if resolved == "" {
		return nil, bad("a project folder is required to detect verification")
	}

	res := autopilot.ResolveVerify(ctx, autopilot.ResolveVerifyInput{
		Dir:       resolved,
		Goal:      goal,
		CardTitle: title,
		CardBody:  body,
		Ask:       s.llmAskFunc(),
		DryRun:    dryRun,
	})
	out := jsonx.NewRecord(8)
	out.Set("dir", resolved)
	out.Set("verify", toJSONValue(res.Verify))
	out.Set("presets", toJSONValue(res.Presets))
	out.Set("source", res.Source)
	out.Set("dryRunRan", res.DryRunRan)
	out.Set("dryRunExit", res.DryRunExit)
	out.Set("dryRunDurationMs", res.DryRunDurationMs)
	if res.DryRunTail != "" {
		out.Set("dryRunTail", res.DryRunTail)
	}
	if res.Repaired {
		out.Set("repaired", true)
	}
	return out, nil
}

// BoardRuns returns aggregate morning stats + per-card RunSummaries for one board.
func (s *Service) BoardRuns(boardIDOrName string) (*jsonx.Object, error) {
	s.lock()
	s.syncProjects()
	b, err := s.findBoard(boardIDOrName)
	if err != nil {
		s.unlock()
		return nil, err
	}
	bid := b.ID
	s.unlock()

	var ov autopilot.BoardRunsOverview
	if s.ap != nil {
		ov = s.ap.BoardOverview(bid)
	} else {
		ov = autopilot.BoardRunsOverview{BoardID: bid, Runs: []autopilot.RunSummary{}}
	}
	v, _ := jsonx.AsObject(toJSONValue(ov))
	return v, nil
}

// CardRun returns full RunDetail for cardID (supporting ?etag= & ?limit=).
func (s *Service) CardRun(cardID, etag string, limit int) (*jsonx.Object, error) {
	s.lock()
	s.syncProjects()
	c, err := s.findCard(cardID)
	s.unlock()
	if err != nil {
		return nil, err
	}
	if s.ap == nil {
		out := jsonx.NewRecord(2)
		out.Set("run", nil)
		out.Set("attempts", []any{})
		return out, nil
	}
	detail, err := s.ap.GetRun(c.ID, etag, limit)
	if err != nil {
		return nil, err
	}
	if detail == nil {
		out := jsonx.NewRecord(2)
		out.Set("run", nil)
		out.Set("attempts", []any{})
		return out, nil
	}
	v, _ := jsonx.AsObject(toJSONValue(detail))
	return v, nil
}

// StartCardRun starts or restarts an Autopilot run on cardID.
func (s *Service) StartCardRun(cardID string, in *jsonx.Object) (*jsonx.Object, error) {
	s.lock()
	defer s.unlock()
	s.syncProjects()
	c, err := s.findCard(cardID)
	if err != nil {
		return nil, err
	}
	b := s.boardOf(c)

	var vSpec *autopilot.VerifySpec
	if in.Has("verify") {
		if vSpec, err = parseVerify(in.Val("verify")); err != nil {
			return nil, err
		}
		if vSpec != nil {
			c.Verify = vSpec
		}
	}
	var pol *autopilot.Policy
	if in.Has("autopilot") {
		if pol, err = parseAutopilot(in.Val("autopilot")); err != nil {
			return nil, err
		}
		if pol != nil {
			c.Autopilot = pol
		}
	} else if in.Has("policy") {
		if pol, err = parseAutopilot(in.Val("policy")); err != nil {
			return nil, err
		}
		if pol != nil {
			c.Autopilot = pol
		}
	}

	var to target
	all := s.workspaces()
	if t, terr := placeOf(c, b, all).target(all); terr == nil {
		to = t
	}
	run, err := s.startAutopilotCardLocked(c, b, to, vSpec, pol)
	if err != nil {
		return nil, err
	}
	out := jsonx.NewRecord(2)
	out.Set("run", toJSONValue(run))
	out.Set("card", s.cardView(c, s.panes()))
	return out, nil
}

// PauseCardRun pauses or resumes an Autopilot run.
func (s *Service) PauseCardRun(cardID string, in *jsonx.Object) (*jsonx.Object, error) {
	s.lock()
	c, err := s.findCard(cardID)
	s.unlock()
	if err != nil {
		return nil, err
	}
	if s.ap == nil {
		return nil, bad("autopilot not initialized")
	}
	resume := in.Val("resume") == true || str(in, "action") == "resume"
	var run *autopilot.RunState
	if resume {
		run, err = s.ap.ResumeRun(context.Background(), c.ID)
	} else {
		run, err = s.ap.PauseRun(c.ID)
	}
	if err != nil {
		return nil, bad(err.Error())
	}
	out := jsonx.NewRecord(1)
	out.Set("run", toJSONValue(run))
	return out, nil
}

// StopCardRun stops an Autopilot run gracefully.
func (s *Service) StopCardRun(cardID string, in *jsonx.Object) (*jsonx.Object, error) {
	s.lock()
	c, err := s.findCard(cardID)
	s.unlock()
	if err != nil {
		return nil, err
	}
	if s.ap == nil {
		return nil, bad("autopilot not initialized")
	}
	cleanWorktrees := in.Val("cleanWorktrees") == true
	run, err := s.ap.StopRun(context.Background(), c.ID, cleanWorktrees)
	if err != nil {
		return nil, bad(err.Error())
	}
	out := jsonx.NewRecord(1)
	out.Set("run", toJSONValue(run))
	return out, nil
}

// CheckCardRun triggers an immediate verify-and-keep checkpoint (called by `alma board check` or UI).
func (s *Service) CheckCardRun(cardID string, in *jsonx.Object) (*jsonx.Object, error) {
	s.lock()
	c, err := s.findCard(cardID)
	s.unlock()
	if err != nil {
		return nil, err
	}
	if s.ap == nil {
		return nil, bad("autopilot not initialized")
	}
	trackID := trim(str(in, "trackId"))
	hypo := trim(str(in, "hypothesis"))
	tag := trim(str(in, "tag"))
	att, err := s.ap.CheckNow(context.Background(), c.ID, trackID, hypo, tag)
	if err != nil {
		return nil, bad(err.Error())
	}
	out := jsonx.NewRecord(1)
	out.Set("attempt", toJSONValue(att))
	return out, nil
}

// QueueCardRun adds or removes an idea in a run's Next queue.
func (s *Service) QueueCardRun(cardID string, in *jsonx.Object) (*jsonx.Object, error) {
	s.lock()
	c, err := s.findCard(cardID)
	s.unlock()
	if err != nil {
		return nil, err
	}
	if s.ap == nil {
		return nil, bad("autopilot not initialized")
	}
	if rem := trim(str(in, "removeId")); rem != "" {
		run, err := s.ap.RemoveQueueIdea(c.ID, rem)
		if err != nil {
			return nil, bad(err.Error())
		}
		out := jsonx.NewRecord(2)
		out.Set("ok", true)
		out.Set("run", toJSONValue(run))
		return out, nil
	}
	ideaText := trim(str(in, "text"))
	tag := trim(str(in, "tag"))
	source := trim(str(in, "source"))
	run, err := s.ap.AddQueueIdea(c.ID, ideaText, tag, source)
	if err != nil {
		return nil, bad(err.Error())
	}
	out := jsonx.NewRecord(1)
	out.Set("run", toJSONValue(run))
	return out, nil
}

// AttemptDetail returns one attempt with its full Git diff and log tail.
func (s *Service) AttemptDetail(cardID, attemptID string) (*jsonx.Object, error) {
	s.lock()
	c, err := s.findCard(cardID)
	s.unlock()
	if err != nil {
		return nil, err
	}
	if s.ap == nil {
		return nil, &Error{404, "not_found", "no autopilot run"}
	}
	detail, err := s.ap.GetAttemptDetail(context.Background(), c.ID, attemptID)
	if err != nil {
		return nil, &Error{404, "not_found", err.Error()}
	}
	v, _ := jsonx.AsObject(toJSONValue(detail))
	return v, nil
}

// LandCardRun merges, cherry-picks, or opens a PR from the winning track branch.
func (s *Service) LandCardRun(cardID string, in *jsonx.Object) (*jsonx.Object, error) {
	s.lock()
	c, err := s.findCard(cardID)
	s.unlock()
	if err != nil {
		return nil, err
	}
	if s.ap == nil {
		return nil, bad("autopilot not initialized")
	}
	trackID := trim(str(in, "trackId"))
	strategy := strings.ToLower(trim(str(in, "strategy")))
	if strategy == "" {
		strategy = "merge"
	}
	cleanOthers := in.Val("cleanOthers") != false
	res, err := s.ap.LandRun(context.Background(), c.ID, trackID, strategy, cleanOthers)
	if err != nil {
		return nil, bad(err.Error())
	}
	// Mark card Done when merged/cherry-picked if requested.
	if in.Val("markDone") == true {
		s.lock()
		if cc, cerr := s.findCard(c.ID); cerr == nil && cc.Column != "done" {
			s.place(cc, "done", -1)
			cc.FinishedAt = s.nowIso()
			cc.UpdatedAt = cc.FinishedAt
			s.save()
			s.changed(cc.BoardID)
		}
		s.unlock()
	}
	v, _ := jsonx.AsObject(toJSONValue(res))
	return v, nil
}

// ImportProgram parses a program.md file (or raw text) and creates a configured Autopilot card on boardID.
func (s *Service) ImportProgram(boardIDOrName string, in *jsonx.Object, from From) (*jsonx.Object, error) {
	s.lock()
	s.syncProjects()
	b, err := s.findBoard(boardIDOrName)
	if err != nil {
		s.unlock()
		return nil, err
	}
	bid := b.ID
	defaultDir, _ := s.projectDirOf(b)
	if defaultDir == "" {
		defaultDir = FolderPath(b.Cwd)
	}
	s.unlock()

	content := str(in, "content")
	if trim(content) == "" {
		filePath := trim(str(in, "path"))
		if filePath == "" && defaultDir != "" {
			filePath = filepath.Join(defaultDir, "program.md")
		}
		if filePath == "" {
			return nil, bad("provide path to program.md or content")
		}
		raw, rerr := os.ReadFile(filePath)
		if rerr != nil {
			return nil, bad("could not read " + filePath + ": " + rerr.Error())
		}
		content = string(raw)
	}
	vSpec, pol, title := autopilot.ParseProgramMD(content)
	if vSpec == nil {
		return nil, bad("program.md is empty or could not be parsed")
	}
	if custom := trim(str(in, "title")); custom != "" {
		title = custom
	}
	cardIn := jsonx.NewObject()
	cardIn.Set("title", title)
	cardIn.Set("body", content)
	cardIn.Set("verify", toJSONValue(vSpec))
	if pol != nil {
		cardIn.Set("autopilot", toJSONValue(pol))
	}
	if in.Val("start") == true {
		cardIn.Set("column", "doing")
	}
	return s.AddCard(context.Background(), bid, cardIn, from)
}
