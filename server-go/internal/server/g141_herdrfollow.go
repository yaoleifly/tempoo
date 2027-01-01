package server

// G141: followed tasks with herdr on Go. Node's herdr service was given
// these by server.ts (startHerdr's options): the personal agent's and bots'
// coding tasks are followed until they are over, every stop of one is handed
// to the owning agent with the conversation so far written to a file, and
// usage-limit / logged-out / banned / billing-exhausted failures automatically
// hand off to an available alternate account or coding agent.

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/bots"
	"github.com/yetone/alma/server-go/internal/cronops"
	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lead"
	"github.com/yetone/alma/server-go/internal/personal"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

// herdrStopTimeout bounds one stop's hand-off to the agent.
const herdrStopTimeout = 2 * time.Minute

// herdrFailoverTimeout bounds one automatic failover handoff.
const herdrFailoverTimeout = 90 * time.Second

// herdrFollow sets onTaskStopped, onFollowedChange, auto-failover hooks, and
// followerOf / followerMeta on the runtime's options, keeping any they already
// bring. The personal agent and bots are looked up when called: they are made
// and started after the runtime.
func (s *Server) herdrFollow(o *herdr.RuntimeOptions, hub *herdr.RuntimeHubOptions) {
	if o.OnTaskStopped == nil {
		o.OnTaskStopped = func(stop herdr.TaskStop) { go s.herdrTaskStopped(stop) }
	}
	if o.OnFollowedChange == nil {
		// personalAgent?.notifyChanged()
		o.OnFollowedChange = func() {
			if a := s.personalAgentNow(); a != nil {
				a.NotifyChanged()
			}
		}
	}
	if o.AutoFailover == nil {
		o.AutoFailover = s.herdrAutoFailover
	}
	if o.ListFailoverCandidates == nil {
		o.ListFailoverCandidates = s.herdrListFailoverCandidates
	}
	hub.Follows = o.OnTaskStopped != nil
	if hub.FollowerOf == nil {
		hub.FollowerOf = s.herdrFollowerOf
	}
	if hub.FollowerMeta == nil {
		hub.FollowerMeta = s.herdrFollowerMeta
	}
}

// personalAgentNow is this.personalAgent: nil until the agent is started.
func (s *Server) personalAgentNow() *personal.Agent {
	if s.Personal == nil {
		return nil
	}
	return s.Personal.Current()
}

// threadMetadataForFollow reads a thread's metadata object from Personal.Node
// when available, else directly from SQLite.
func (s *Server) threadMetadataForFollow(ctx context.Context, thread string) *jsonx.Object {
	if s.Personal != nil && s.Personal.Node != nil {
		if m := s.Personal.Node.ThreadMetadata(ctx, thread); m != nil {
			return m
		}
	}
	db := s.DB()
	if db == nil {
		return nil
	}
	var raw sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT "metadata" FROM "chat_threads" WHERE "id" = ?`, thread).Scan(&raw); err != nil || !raw.Valid || raw.String == "" {
		return nil
	}
	v, err := jsonx.Parse([]byte(raw.String))
	if err != nil {
		return nil
	}
	o, _ := jsonx.AsObject(v)
	return o
}

// herdrFollowerOf is followerOf: the main conversation and non-default bots
// (DMs, Bot Rooms, and dispatched runs) follow their herdr tasks.
func (s *Server) herdrFollowerOf(thread string) (string, bool) {
	f, _, _, ok := s.herdrFollowerMeta(thread)
	return f, ok
}

// herdrFollowerMeta resolves which conversation follows a Herdr chat launched
// from thread, plus optional owning botId and roomThreadId for non-default Bots
// and Bot Rooms.
func (s *Server) herdrFollowerMeta(thread string) (follower, botID, roomThreadID string, ok bool) {
	if thread == "" {
		return "", "", "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	main := ""
	if a := s.personalAgentNow(); a != nil {
		main = a.MainThreadID(ctx)
		if main != "" && thread == main {
			return main, "", "", true
		}
	}

	resolveBotDM := func(bid string) string {
		if s.Bots == nil || bid == "" {
			return ""
		}
		b, _ := s.Bots.Registry.GetBot(ctx, bid)
		if b == nil {
			return ""
		}
		if b.DmThreadID != nil && *b.DmThreadID != "" {
			return *b.DmThreadID
		}
		dm, err := s.ensureBotDMThread(ctx, b)
		if err != nil {
			return ""
		}
		return dm
	}

	if m := s.threadMetadataForFollow(ctx, thread); m != nil {
		// 1. Bot Room lane: a member bot speaking in a Bot Room.
		if ln, ok := jsonx.AsObject(m.Val("botLane")); ok && ln != nil {
			bid, _ := ln.Val("botId").(string)
			rid, _ := ln.Val("roomThreadId").(string)
			if bid != "" && rid != "" {
				return rid, bid, rid, true
			}
		}
		// 2. Dispatched background run (Personal Agent or Bot / Bot Room).
		if run := m.Val("personalRun"); jsonx.Truthy(run) {
			ro, _ := jsonx.AsObject(run)
			var parent any
			var bid, rid string
			if ro != nil {
				parent = ro.Val("parentThreadId")
				bid, _ = ro.Val("botId").(string)
				rid, _ = ro.Val("roomThreadId").(string)
			}
			if bid != "" && bid != bots.DefaultBotID {
				if rid != "" {
					return rid, bid, rid, true
				}
				if p, ok := parent.(string); ok && p != "" {
					return p, bid, "", true
				}
				if dm := resolveBotDM(bid); dm != "" {
					return dm, bid, "", true
				}
			} else if rid != "" {
				// Default Alma speaking inside a Bot Room.
				return rid, bots.DefaultBotID, rid, true
			} else if main != "" {
				if parent == nil {
					return main, "", "", true
				}
				if p, ok := parent.(string); ok && p == main {
					return main, "", "", true
				}
			}
		}
		// 3. Dedicated non-default Bot 1:1 DM or branched bot chat.
		for _, key := range []string{"botDm", "botChat"} {
			if dm, ok := jsonx.AsObject(m.Val(key)); ok && dm != nil {
				if bid, _ := dm.Val("botId").(string); bid != "" && bid != bots.DefaultBotID {
					return thread, bid, "", true
				}
			}
		}
		// 4. Bot cron routine: reports back to the bot's DM thread.
		if br, ok := jsonx.AsObject(m.Val("botRoutine")); ok && br != nil {
			if bid, _ := br.Val("botId").(string); bid != "" && bid != bots.DefaultBotID {
				if dm := resolveBotDM(bid); dm != "" {
					return dm, bid, "", true
				}
			}
		}
	}

	// 5. Fallback: registered DM thread of a non-default bot.
	if s.Bots != nil {
		if dmBot, _ := s.Bots.Registry.GetBotByDMThread(ctx, thread); dmBot != nil && !dmBot.IsDefault {
			return thread, dmBot.ID, "", true
		}
	}

	return "", "", "", false
}

// herdrTaskStopped is onTaskStopped: the conversation is written for the
// agent to read, and the stop is handed to the Personal Agent or owning Bot.
func (s *Server) herdrTaskStopped(stop herdr.TaskStop) {
	if stop.Watch == nil {
		return
	}
	w := stop.Watch
	str := func(k string) string {
		v, _ := w.Val(k).(string)
		return v
	}
	botID := str("botId")
	roomThreadID := str("roomThreadId")
	a := s.personalAgentNow()
	if a == nil && (botID != "" || roomThreadID != "") {
		a = s.ensurePersonalAgentForBots()
	}
	if a == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), herdrStopTimeout)
	defer cancel()
	thread := str("threadId")
	file := s.herdrContextFile(ctx, thread)
	started, _ := w.Val("startedAt").(float64)

	botName := ""
	botModel := ""
	if botID != "" && s.Bots != nil {
		if b, _ := s.Bots.Registry.GetBot(ctx, botID); b != nil {
			botName = b.Name
			if b.Model != nil && *b.Model != "" {
				botModel = *b.Model
			}
		}
	}

	a.HerdrStopped(ctx, herdr.StopBrief(stop), personal.HerdrWatch{
		ThreadID:     thread,
		PaneID:       str("paneId"),
		WorkspaceID:  str("workspaceId"),
		Workspace:    str("workspace"),
		Task:         str("task"),
		StartedAt:    started,
		ProjectID:    str("projectId"),
		BotID:        botID,
		BotName:      botName,
		RoomThreadID: roomThreadID,
		Model:        botModel,
	}, file)
}

// herdrAutoFailover executes an automatic Herdr-to-Herdr handoff when a
// watched chat stops due to usage limit (>15m / weekly / monthly / unknown),
// logout/auth failure, account ban/suspension, or billing exhaustion.
func (s *Server) herdrAutoFailover(watch *jsonx.Object, sig *herdr.FailoverSignal) (string, error) {
	if s.herdrSvc == nil || watch == nil {
		return "", errors.New("herdr service is not ready")
	}
	pane, _ := watch.Val("paneId").(string)
	if pane == "" {
		return "", errors.New("missing paneId")
	}
	ctx, cancel := context.WithTimeout(context.Background(), herdrFailoverTimeout)
	defer cancel()
	reason := "failover"
	if sig != nil && sig.Kind != "" {
		reason = sig.Kind
	}
	out, _, err := s.herdrSvc.HandoffAndTransferWatch(ctx, pane, "", "", "", "", "", reason, sig)
	if err != nil {
		return "", err
	}
	return out.PaneID, nil
}

// herdrListFailoverCandidates computes viable and skipped failover candidates
// for StopBrief when automatic failover did not run.
func (s *Server) herdrListFailoverCandidates(paneID string) ([]herdr.FailoverCandidate, []herdr.FailoverCandidate) {
	if s.herdrSvc == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _, viable, skipped := s.herdrSvc.FailoverCandidates(ctx, paneID, "", "")
	return viable, skipped
}

// herdrHandoffPane bridges herdr.Service.HandoffPane to lead.Service.Handoff.
func (s *Server) herdrHandoffPane(ctx context.Context, in herdr.HandoffPaneInput) (*herdr.HandoffPaneOutput, error) {
	if s.leads == nil {
		return nil, errors.New("lead service is not ready")
	}
	b := jsonx.NewObject()
	b.Set("from", lead.HerdrRef(in.FromPane, ""))
	to := jsonx.NewObject()
	to.Set("agent", in.ToAgent)
	if in.ToAccountID != "" {
		to.Set("account", in.ToAccountID)
	}
	if in.Model != "" {
		to.Set("model", in.Model)
	}
	if in.Effort != "" {
		to.Set("effort", in.Effort)
	}
	b.Set("to", to)
	if in.Note != "" {
		b.Set("note", in.Note)
	}
	res, err := s.leads.Handoff(ctx, b)
	if err != nil {
		return nil, err
	}
	target, _ := res.Val("target").(*jsonx.Object)
	ref := ""
	if target != nil {
		ref, _ = target.Val("ref").(string)
	}
	parsed := lead.ParseRef(ref)
	if parsed == nil || parsed.Kind != "herdr" || parsed.Pane == "" {
		return nil, errors.New("handoff did not return a herdr pane")
	}
	out := &herdr.HandoffPaneOutput{
		PaneID:    parsed.Pane,
		Agent:     in.ToAgent,
		AccountID: in.ToAccountID,
	}
	// Resolve workspace label/id and cwd from snapshot (new pane first, else old pane).
	if s.herdrRT != nil {
		snap := s.herdrRT.Hub.CurrentSnapshot()
		fillPane := func(pid string) {
			if p := s.herdrRT.PaneSession(pid); p != nil {
				if out.WorkspaceID == "" {
					out.WorkspaceID, _ = p.Val("workspace_id").(string)
				}
				if out.Cwd == "" {
					if c, _ := p.Val("foreground_cwd").(string); c != "" {
						out.Cwd = c
					} else if c, _ := p.Val("cwd").(string); c != "" {
						out.Cwd = c
					}
				}
				if out.AccountName == "" {
					if acc, _ := p.Val("account").(*jsonx.Object); acc != nil {
						out.AccountName, _ = acc.Val("name").(string)
					}
				}
			}
		}
		fillPane(out.PaneID)
		fillPane(in.FromPane)
		if out.WorkspaceID != "" && snap != nil {
			if so, _ := jsonx.AsObject(snap); so != nil {
				if wss, _ := so.Val("workspaces").([]any); wss != nil {
					for _, raw := range wss {
						if wo, _ := jsonx.AsObject(raw); wo != nil {
							if id, _ := wo.Val("workspace_id").(string); id == out.WorkspaceID {
								out.Workspace, _ = wo.Val("label").(string)
								break
							}
						}
					}
				}
			}
		}
		if out.Workspace == "" {
			out.Workspace = out.WorkspaceID
		}
	}
	return out, nil
}

// herdrQuotaAccounts converts local quotas.Service agent accounts into
// herdr.QuotaSnapshot entries for failover selection.
func (s *Server) herdrQuotaAccounts(ctx context.Context) []herdr.QuotaSnapshot {
	if s.quotasSvc == nil {
		return nil
	}
	accounts := s.quotasSvc.LocalAgentAccounts(ctx)
	out := make([]herdr.QuotaSnapshot, 0, len(accounts))
	for _, a := range accounts {
		if a.Machine() != "" {
			continue
		}
		snap := herdr.QuotaSnapshot{
			Provider:       a.Provider,
			Label:          a.Label,
			MinLeftPercent: 100,
		}
		hasNumeric := false
		allUnlimited := true
		for _, w := range a.Windows {
			if w.Text != "" {
				continue
			}
			hasNumeric = true
			if w.Unlimited {
				continue
			}
			allUnlimited = false
			left := math.Max(0, 100-w.Used)
			if left < snap.MinLeftPercent {
				snap.MinLeftPercent = left
				if w.ResetsAt != "" {
					snap.ResetsAt = w.ResetsAt
				}
			}
			if w.Used >= 99 {
				snap.Exhausted = true
				if w.ResetsAt != "" {
					snap.ResetsAt = w.ResetsAt
				}
			}
		}
		if !hasNumeric {
			continue
		}
		if allUnlimited {
			snap.Unlimited = true
			snap.MinLeftPercent = 100
			snap.Exhausted = false
		}
		out = append(out, snap)
	}
	return out
}

// herdrDefaultSignedIn reports coding agents whose default login is known to
// be authenticated on this machine.
func (s *Server) herdrDefaultSignedIn(_ context.Context) map[string]bool {
	m := map[string]bool{}
	if s.ClaudeSub != nil && s.ClaudeSub.IsAuthenticated() {
		m["claude"] = true
	}
	return m
}

// herdrPaneHandedOff updates any Bot Room Goal Blackboard task bound to oldPane
// so it tracks the replacement pane after failover.
func (s *Server) herdrPaneHandedOff(ctx context.Context, oldPane, newPane string) {
	if s.Bots != nil && s.Bots.Goals != nil {
		s.Bots.Goals.ReplaceHerdrPane(ctx, oldPane, newPane)
	}
}

// herdrContextFile is writeConversationFile(conversationSnapshotDir(),
// threadId, getActivePathMessages(threadId)): written here, or by Node
// where its masking is wanted (a credential in the text) or the thread is
// not read as Node would. "" is null.
func (s *Server) herdrContextFile(ctx context.Context, thread string) string {
	if file, ok := s.herdrContextFileGo(ctx, thread, ""); ok {
		return file
	}
	if s.Personal != nil && s.Personal.Node != nil {
		return s.Personal.Node.ConversationFile(ctx, thread, "")
	}
	return ""
}

// herdrContextFileGo writes it under name (conversationFile's), "" for
// <thread>-<now>; ok false leaves it to Node.
func (s *Server) herdrContextFileGo(ctx context.Context, thread, name string) (string, bool) {
	db := s.DB()
	if db == nil || s.cfg.DataDir == "" {
		return "", false
	}
	th, err := threadshttp.ReadThreadRepaired(ctx, db, thread)
	if err != nil {
		return "", false // a repair or a read only Node makes
	}
	if th == nil {
		return "", true // no messages: nothing to write
	}
	messages, _ := th.Val("messages").([]any)
	body, ok := cronops.ConversationTranscript(messages)
	if !ok {
		return "", false
	}
	if body == "" {
		return "", true
	}
	file, err := cronops.WriteConversationFileAs(filepath.Join(s.cfg.DataDir, "conversation-snapshots"), thread, name, body, time.Now())
	if err != nil {
		log.Printf("[conversationFile] write failed: %v", err)
		return "", true // context is a courtesy, never a reason to fail the run
	}
	return file, true
}

// trimBlank is a small local helper.
var _ = strings.TrimSpace
