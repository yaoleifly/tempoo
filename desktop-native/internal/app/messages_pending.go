package app

// Pending tool approvals (the inline card ToolCallBlock draws under a tool
// waiting for permission, PendingApprovalCards for one with no tool part)
// and AskUserQuestion (the interactive card pinned above the composer, and
// AskUserQuestionResultCard at the tool call). The requests come from the
// server's /api/handoff routes and /ws/handoff sockets.

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type msgQDraft struct {
	idx    int
	sel    [][]string
	custom []string
	thread string // the thread whose composer gets the answers back (ux_qreturn.go)
	focus  bool   // Enter moved on from an own answer: the next field takes the keys
}

// msgQResolved is what the user submitted for a question, kept so the
// thread's summary card can show it (recordResolvedUserQuestion).
type msgQResolved struct {
	action    string
	questions []api.Question
	answers   []api.QuestionAnswer
}

type msgPendState struct {
	client *api.Client
	cancel context.CancelFunc

	approvals []api.ApprovalRequest
	questions []api.QuestionRequest

	optimistic map[string]api.ApprovalResponse // by toolCallId
	responding map[string]bool                 // by requestId
	reasonOpen map[string]bool
	reason     map[string]*string
	drafts     map[string]*msgQDraft
	resolved   map[string]*msgQResolved // by toolCallId
	summaryIdx map[string]int
	qErr       map[string]string
	firstSeen  map[string]time.Time // by requestId: when the card came up
	decidedAt  map[string]time.Time // by toolCallId: when it was answered here
	later      map[string]bool      // by requestId: a question folded to a line
}

var msgDupSuffix = lazyre.New(`_dup_\d+$`)

func msgCanonCallID(id string) string {
	if !strings.Contains(id, "_dup_") {
		return id // nearly all: asked for every call on every frame
	}
	return msgDupSuffix.ReplaceAllString(id, "")
}

// msgPending returns the pending state, (re)starting the watchers when the
// client changed.
func (a *App) msgPending() *msgPendState {
	s := a.msgPend
	if s == nil {
		s = &msgPendState{
			optimistic: map[string]api.ApprovalResponse{}, responding: map[string]bool{},
			reasonOpen: map[string]bool{}, reason: map[string]*string{}, drafts: map[string]*msgQDraft{},
			resolved: map[string]*msgQResolved{}, summaryIdx: map[string]int{}, qErr: map[string]string{},
			firstSeen: map[string]time.Time{}, decidedAt: map[string]time.Time{}, later: map[string]bool{},
		}
		a.msgPend = s
	}
	if s.firstSeen == nil {
		s.firstSeen, s.decidedAt, s.later = map[string]time.Time{}, map[string]time.Time{}, map[string]bool{}
	}
	if a.client != nil && s.client != a.client {
		if s.cancel != nil {
			s.cancel()
		}
		cl := a.client
		ctx, cancel := context.WithCancel(a.ctx)
		s.client, s.cancel = cl, cancel
		s.approvals, s.questions = nil, nil
		go cl.WatchHandoff(ctx, api.HandoffApprovalsWS, func() {
			a.cgLoad(cl, "") // chat_grants.go
			list, err := cl.HandoffApprovals(ctx)
			if err == nil {
				a.update(func() {
					if s.client == cl {
						s.approvals = list
						s.forgetStale()
						a.ux31Settle(s)
					}
				})
			}
		}, func(f api.HandoffFrame) {
			a.update(func() {
				if s.client == cl {
					a.w6ApprovalResolved(s, f) // w6_approvals.go
					if f.Type == "mode" && f.ThreadID != "" {
						a.cgMode(f.ThreadID, f.Mode) // chat_grants.go: set here, on a phone, by "Allow in This Chat"
					} else if f.Type == "mode" {
						a.cgDefault(cl, f.Mode) // the default changed in Settings
					}
					if f.Type == "show" {
						var r api.ApprovalRequest
						if json.Unmarshal(f.Request, &r) == nil {
							a.ux31ApprovalShown(s, r) // ux31_approval_notify.go
						}
					}
					s.approvals = msgHandoffApply(s.approvals, f, func(r api.ApprovalRequest) string { return r.RequestID })
					s.forgetStale()
					a.ux31Settle(s)
				}
			})
		})
		go cl.WatchHandoff(ctx, api.HandoffQuestionsWS, func() {
			list, err := cl.HandoffQuestions(ctx)
			if err == nil {
				a.update(func() {
					if s.client == cl {
						s.questions = list
						s.forgetStale()
						a.msgQReturnDrafts(s) // ux_qreturn.go
						a.ux31Settle(s)
					}
				})
			}
		}, func(f api.HandoffFrame) {
			a.update(func() {
				if s.client == cl {
					if f.Type == "show" {
						var q api.QuestionRequest
						if json.Unmarshal(f.Request, &q) == nil {
							a.ux31QuestionShown(s, q) // ux31_approval_notify.go
						}
					}
					s.questions = msgHandoffApply(s.questions, f, func(r api.QuestionRequest) string { return r.RequestID })
					s.forgetStale()
					a.msgQReturnDrafts(s) // ux_qreturn.go
					a.ux31Settle(s)
				}
			})
		})
	}
	return s
}

// forgetStale drops a local decision or answer whose tool call id is
// pending again: ids repeat across turns with some providers.
func (s *msgPendState) forgetStale() {
	for _, r := range s.approvals {
		if id := r.ToolCallID(); id != "" {
			delete(s.optimistic, id)
			delete(s.optimistic, msgCanonCallID(id))
		}
	}
	for _, r := range s.questions {
		if id := r.ToolCallID(); id != "" {
			delete(s.resolved, id)
			delete(s.resolved, msgCanonCallID(id))
		}
	}
}

// msgHandoffApply adds a shown request or drops a resolved one.
func msgHandoffApply[T any](list []T, f api.HandoffFrame, id func(T) string) []T {
	switch f.Type {
	case "show":
		var r T
		if json.Unmarshal(f.Request, &r) != nil || id(r) == "" {
			return list
		}
		for i := range list {
			if id(list[i]) == id(r) {
				list[i] = r
				return list
			}
		}
		return append(list, r)
	case "resolved":
		var d struct {
			RequestID string `json:"requestId"`
		}
		if json.Unmarshal(f.Decision, &d) != nil || d.RequestID == "" {
			return list
		}
		return msgDropReq(list, d.RequestID, id)
	}
	return list
}

func msgDropReq[T any](list []T, rid string, id func(T) string) []T {
	out := list[:0:0]
	for _, r := range list {
		if id(r) != rid {
			out = append(out, r)
		}
	}
	return out
}

// msgAnyApproval is whether any call waits for approval at all.
func (a *App) msgAnyApproval() bool { return a.msgPend != nil && len(a.msgPend.approvals) > 0 }

// msgApprovalFor is the pending approval of a tool call.
func (a *App) msgApprovalFor(toolCallID string) *api.ApprovalRequest {
	if !a.msgAnyApproval() || toolCallID == "" {
		return nil
	}
	canon := msgCanonCallID(toolCallID)
	for i := range a.msgPend.approvals {
		r := &a.msgPend.approvals[i]
		if id := r.ToolCallID(); id == toolCallID || id == canon {
			return r
		}
	}
	return nil
}

// msgDecision is the part's persisted approvalDecision, else the local one.
func (a *App) msgDecision(pt *api.Part) *api.ApprovalResponse {
	if d := msgDecisionOf(pt.Raw); d != nil {
		c := *d
		return &c
	}
	if a.msgPend != nil {
		if d, ok := a.msgPend.optimistic[pt.ToolCallID]; ok {
			return &d
		}
		if d, ok := a.msgPend.optimistic[msgCanonCallID(pt.ToolCallID)]; ok {
			return &d
		}
	}
	return nil
}

// msgApprovalBlock is what follows a tool's content: the approval card
// while it waits, the decision row once decided.
func (a *App) msgApprovalBlock(c *ui.Context, p *theme.Palette, pt *api.Part) {
	a.msgPending()
	if d := a.msgDecision(pt); d != nil {
		a.msgDecisionRow(c, p, d, pt.ToolCallID)
		return
	}
	if r := a.msgApprovalFor(pt.ToolCallID); r != nil {
		ui.Column(c.Key("appr")).Children(func() { a.msgApprovalCard(c, p, r) })
	}
}

// msgOK is the receipt's quiet green.
func msgOK(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#7da991")
	}
	return ui.Hex("#3f9168")
}

// msgDecisionRow is the receipt a decided approval leaves under its tool,
// one line: ✓ Approved · 12s ago, or ⊘ Denied · the reason.
func (a *App) msgDecisionRow(c *ui.Context, p *theme.Palette, d *api.ApprovalResponse, tcid string) {
	var at time.Time
	if s := a.msgPend; s != nil {
		if at = s.decidedAt[tcid]; at.IsZero() {
			at = s.decidedAt[msgCanonCallID(tcid)]
		}
	}
	denied := d.Action == "deny" || d.Action == "deny_with_reason"
	row := ui.Row(c.Key("decision")).Gap(6).Padding(5, 6).AlignItems(ui.Center)
	if !at.IsZero() {
		uxApplyImpactRim(c, p, row, time.Since(at), radiusSm)
	}
	row.Children(func() {
		ic, col := msgIcCircleCheck, msgOK(p)
		if denied {
			ic, col = msgIcCircleX, p.Destructive
		}
		ui.Icon(c, ic).Size(12.5, 12.5).TextColor(col).Shrink(0)
		ui.Text(c, msgDecisionLabel(d.Action)).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(col).Shrink(0)
		if d.Reason != "" {
			ui.Text(c, "· "+d.Reason).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…")
		}
		if !at.IsZero() {
			msgAgoTick(c, at)
			ui.Text(c, msgAgo(time.Since(at))).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground.Alpha(.8)).Shrink(0)
		}
	})
}

func msgDecisionLabel(action string) string {
	switch action {
	case "allow_always":
		return i18n.T("chat.toolPermission.approvedInChat", "Approved for this chat")
	case "allow_once":
		return i18n.T("chat.toolPermission.approved", "Approved")
	case "deny_with_reason", "deny":
		return i18n.T("chat.toolPermission.denied", "Denied")
	}
	return action
}

// msgAgo is how long ago, as the cards say it: just now, 12s ago, 3m ago.
func msgAgo(d time.Duration) string {
	switch {
	case d < 5*time.Second:
		return i18n.T("chat.toolPermission.justNow", "just now")
	case d < time.Minute:
		return i18n.T("chat.toolPermission.secondsAgo", "{{n}}s ago", "n", int(d/time.Second))
	case d < time.Hour:
		return i18n.T("chat.toolPermission.minutesAgo", "{{n}}m ago", "n", int(d/time.Minute))
	}
	return i18n.T("chat.toolPermission.hoursAgo", "{{n}}h ago", "n", int(d/time.Hour))
}

// msgAgoTick rebuilds when msgAgo's words next change: each second for the
// first minute, then on the minute.
func msgAgoTick(c *ui.Context, since time.Time) {
	el := time.Since(since)
	if el < time.Minute {
		hdcTick(c, since)
		return
	}
	c.After(time.Minute - el%time.Minute + 5*time.Millisecond)
}

func (a *App) msgRespondApproval(r *api.ApprovalRequest, resp api.ApprovalResponse) {
	s := a.msgPending()
	if s.responding[r.RequestID] || s.client == nil {
		return
	}
	s.responding[r.RequestID] = true
	reqCopy := *r
	rid, tcid, cl := r.RequestID, r.ToolCallID(), s.client
	a.uxCommitHaptic()

	commitOptimistic := func() {
		if s.client != cl {
			return
		}
		if tcid != "" {
			s.optimistic[tcid] = resp
			s.decidedAt[tcid] = time.Now()
		}
		delete(s.reasonOpen, rid)
		delete(s.reason, rid)
		delete(s.firstSeen, rid)
		s.approvals = msgDropReq(s.approvals, rid, func(r api.ApprovalRequest) string { return r.RequestID })
		a.ux31Settle(s)
	}

	// Hitstop (45ms tactile beat) before collapsing the card into its
	// optimistic decision row (0ms headless/tests).
	if a.win != nil {
		time.AfterFunc(uxHitstopDur, func() {
			a.update(func() {
				if s.responding[rid] {
					commitOptimistic()
				}
			})
		})
	} else {
		commitOptimistic()
	}

	go func() {
		// Liveness: bounded timeout so s.responding[rid] can never stick.
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 15*time.Second)
		defer cancel()
		err := cl.RespondApproval(ctx, rid, resp)
		a.update(func() {
			delete(s.responding, rid)
			if s.client != cl {
				return
			}
			if err != nil {
				// Optimistic rollback (prevents agent approval deadlock):
				// put the card back if the server rejected or timed out.
				if tcid != "" {
					delete(s.optimistic, tcid)
					delete(s.decidedAt, tcid)
				}
				found := false
				for _, cur := range s.approvals {
					if cur.RequestID == rid {
						found = true
						break
					}
				}
				if !found {
					s.approvals = append(s.approvals, reqCopy)
				}
				a.ux31Settle(s)
				a.pushToast(toastError, i18n.T("chat.toolPermission.respondFailed", "Couldn't send your decision"), err.Error())
				return
			}
			if resp.Action == "allow_always" {
				a.cgLoad(cl, "") // chat_grants.go
			}
			// Ensure settled if RPC finished faster than the hitstop window.
			if tcid != "" {
				if _, ok := s.optimistic[tcid]; !ok {
					s.optimistic[tcid] = resp
					s.decidedAt[tcid] = time.Now()
				}
			}
			s.approvals = msgDropReq(s.approvals, rid, func(r api.ApprovalRequest) string { return r.RequestID })
			a.ux31Settle(s)
		})
	}()
}

// msgApprovalToolShortLimit is the longest single-line ACP toolName or
// fallback title shown verbatim in the card's bold header; anything multi-line
// or longer is summarized in the header and shown in the scrollable detail box
// so it cannot push Deny / Allow off screen (GitHub: #318).
const msgApprovalToolShortLimit = 64

func msgApprovalSingleLineShort(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, "\r\n") {
		return false
	}
	return utf8.RuneCountInString(s) <= msgApprovalToolShortLimit
}

// msgApprovalAction is what the card says the agent wants to do: the
// server's titles are questions ("Allow Bash Command?") that don't follow
// "Alma wants to", so the known sources say it as an action.
func msgApprovalAction(r *api.ApprovalRequest) string {
	switch r.Source {
	case "bash":
		return i18n.T("chat.toolPermission.actRunCommand", "Run a command")
	case "ptc":
		return i18n.T("chat.toolPermission.actRunScript", "Run a script")
	case "acp":
		toolName, _ := r.Metadata["toolName"].(string)
		toolName = strings.TrimSpace(toolName)
		if msgApprovalSingleLineShort(toolName) {
			return i18n.T("chat.toolPermission.actUseTool", "Use {{tool}}", "tool", toolName)
		}
		if kind, _ := r.Metadata["kind"].(string); msgApprovalSingleLineShort(kind) {
			kind = strings.TrimSpace(kind)
			if strings.EqualFold(kind, "execute") {
				return i18n.T("chat.toolPermission.actRunCommand", "Run a command")
			}
			return i18n.T("chat.toolPermission.actUseTool", "Use {{tool}}", "tool", kind)
		}
		if toolName != "" {
			return i18n.T("chat.toolPermission.toolPermissionRequired", "Tool permission required")
		}
	}
	if t := strings.TrimSpace(r.Title); msgApprovalSingleLineShort(t) {
		return t
	}
	return i18n.T("chat.toolPermission.toolPermissionRequired", "Tool permission required")
}

// msgApprovalBody returns the text for the card's scrollable, selectable
// monospace box. When a multi-line or long ACP toolName (or fallback title)
// was kept out of the compact header, ensure the full text appears here
// without duplicating it when r.Message already carries it.
func msgApprovalBody(r *api.ApprovalRequest, why *msgApprovalWhy) string {
	if why != nil {
		return why.command
	}
	body := strings.TrimSpace(r.Message)
	extra := ""
	switch r.Source {
	case "acp":
		if t, _ := r.Metadata["toolName"].(string); strings.TrimSpace(t) != "" && !msgApprovalSingleLineShort(t) {
			extra = strings.TrimSpace(t)
		}
	case "bash", "ptc":
	default:
		if t := strings.TrimSpace(r.Title); t != "" && !msgApprovalSingleLineShort(t) {
			extra = t
		}
	}
	if extra == "" {
		return body
	}
	if body == "" {
		return extra
	}
	if strings.Contains(body, extra) {
		return body
	}
	return extra + "\n\n" + body
}

// msgApprovalBodyMaxH bounds the scrollable detail area so a multi-line
// command remains readable while the card's Deny / Allow footer stays above
// the composer.
func msgApprovalBodyMaxH(c *ui.Context) float32 {
	_, wh := c.Size()
	if wh <= 0 {
		return 117
	}
	return max(96, min(wh*.22, 220))
}

// msgPendingApprovalsMaxH bounds standalone stacked approval containers
// outside a virtualized message list (such as botIMApprovals).
func msgPendingApprovalsMaxH(c *ui.Context) float32 {
	_, wh := c.Size()
	if wh <= 0 {
		return 360
	}
	return max(220, min(wh-240, wh*.55))
}

// msgWho is "Alma wants to" with the name in the foreground.
func msgWho(c *ui.Context, p *theme.Palette, who string) {
	tpl := i18n.T("chat.toolPermission.wantsTo", "{{who}} wants to")
	pre, post, ok := strings.Cut(tpl, "{{who}}")
	if !ok {
		pre, post = "", " "+tpl
	}
	ui.RichText(c,
		ui.Span{Text: pre, Color: p.MutedForeground},
		ui.Span{Text: who, Weight: 500, Color: p.Foreground.Alpha(.85)},
		ui.Span{Text: post, Color: p.MutedForeground},
	).FontSize(textSm).LineHeight(lhSm).MaxLines(1).Ellipsis("…")
}

// msgRiskPill is "• High risk": a dot and the level, red when high.
func msgRiskPill(c *ui.Context, p *theme.Palette, level, label string) {
	col, bg := p.MutedForeground, p.Muted
	if level == "high" {
		col, bg = p.Destructive, p.Destructive.Alpha(.09)
	}
	ui.Row(c.Key("risk")).Gap(5).Padding(1.5, 7).Radius(999).Background(bg).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Column(c).Size(5, 5).Radius(999).Background(col)
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(col)
	})
}

// msgApprovalCard is a tool waiting for permission: who wants to do what
// and since when, the command itself, and the answers. One white card on a
// hairline, the answers under a rule; no gradient and no shadow.
func (a *App) msgApprovalCard(c *ui.Context, p *theme.Palette, r *api.ApprovalRequest) {
	s := a.msgPending()
	rid := r.RequestID
	danger := r.Type == "danger"
	busy := s.responding[rid]
	seen, ok := s.firstSeen[rid]
	if !ok {
		seen = time.Now()
		s.firstSeen[rid] = seen
	}
	why := msgApprovalWhyOf(r)
	ui.Column(c.Key("card" + rid)).Children(func() {
		ui.Column(c.Key("box")).Radius(mgCardRadius).Border(1, p.Border).Background(p.Card).Children(func() {
			ui.Column(c.Key("body")).Padding(12, 14, 13, 14).Children(func() {
				ui.Row(c).Gap(10).AlignItems(ui.Start).Children(func() {
					tint, tile := p.Foreground.Alpha(.7), p.Muted
					if danger || (why != nil && why.level == "high") {
						tint, tile = p.Destructive, p.Destructive.Alpha(.09)
					}
					ui.Column(c).Size(30, 30).Shrink(0).Radius(8).Background(tile).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						ui.Icon(c, msgIcShieldAlert).Size(14, 14).TextColor(tint)
					})
					ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() { msgWho(c, p, "Tempoo") })
							msgAgoTick(c, seen)
							ui.Text(c, msgAgo(time.Since(seen))).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground.Alpha(.8)).Shrink(0)
						})
						ui.Text(c, msgApprovalAction(r)).FontSize(14).LineHeight(1.35).FontWeight(600).TextColor(p.Foreground).Margin(1, 0, 0, 0).MaxLines(2).Ellipsis("…")
					})
				})
				// Why it asks, apart from what it runs (a Bash card that
				// carries the analysis); else the request's own message (plus
				// any multi-line/long ACP toolName kept out of the header).
				body := msgApprovalBody(r, why)
				if why != nil {
					ui.Text(c, why.reason).FontSize(textSm).LineHeight(1.5).TextColor(p.MutedForeground).Margin(10, 0, 0, 0).Selectable()
					if why.risk != "" {
						ui.Row(c).Margin(8, 0, 0, 0).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
							lv, rest := msgRiskSplit(why)
							if lv != "" {
								msgRiskPill(c, p, why.level, lv)
							}
							if rest != "" {
								ui.Text(c, rest).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
							}
						})
					}
				}
				if strings.TrimSpace(body) != "" {
					ui.Scroll(c.Key("body-scroll")).Margin(10, 0, 0, 0).MaxHeight(msgApprovalBodyMaxH(c)).Radius(8).Border(1, lineSoft(p)).Background(p.Muted.Alpha(.55)).Children(func() {
						ui.Text(c, body).Font(theme.FontMono).FontSize(12).LineHeight(1.6).TextColor(p.Foreground.Alpha(.88)).
							Padding(8, 11).Selectable()
					})
				}
				if s.reasonOpen[rid] {
					v := s.reason[rid]
					if v == nil {
						v = new(string)
						s.reason[rid] = v
					}
					ph := i18n.T("chat.denialReasonPlaceholder", "Enter denial reason...")
					in := ui.TextInputBase(c.Key("reason"), v).Placeholder(ph).Label(ph).AutoFocus().
						PlaceholderColor(p.MutedForeground.Alpha(.8)).TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).
						Margin(10, 0, 0, 0).Height(32).Radius(8).Background(p.Card).Padding(0, 11)
					bd := p.Border
					if in.Focused() {
						bd = p.Foreground.Alpha(.45)
					}
					in.Border(1, fadeColor(in, "bd", bd, hoverDuration))
					if busy {
						in.Disabled(true)
					}
					if in.Submitted() && strings.TrimSpace(*v) != "" {
						a.msgRespondApproval(r, api.ApprovalResponse{Action: "deny_with_reason", Reason: strings.TrimSpace(*v)})
					}
				}
			})
			ui.Column(c).Height(1).Background(lineSoft(p))
			a.msgApprovalFooter(c, p, r, busy)
		})
		a.msgApproveAllLink(c, p, r, busy)
	})
}

// msgRiskSplit is the risk line as its level ("High risk") and the rest
// ("May modify files").
func msgRiskSplit(w *msgApprovalWhy) (level, rest string) {
	parts := strings.Split(w.risk, " · ")
	if w.level == "low" || w.level == "medium" || w.level == "high" {
		return parts[0], strings.Join(parts[1:], " · ")
	}
	return "", w.risk
}

// msgApprovalFooter: deny with a reason, quiet on the left; Deny, the
// chat-wide grant and Allow on the right, Allow the one filled button.
func (a *App) msgApprovalFooter(c *ui.Context, p *theme.Palette, r *api.ApprovalRequest, busy bool) {
	s := a.msgPending()
	rid := r.RequestID
	open := s.reasonOpen[rid]
	reasonText := ""
	if v := s.reason[rid]; v != nil {
		reasonText = strings.TrimSpace(*v)
	}
	ui.Row(c.Key("foot")).Padding(9, 10, 9, 14).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			label := i18n.T("chat.toolPermission.denyWithReason", "Deny With Reason")
			if open {
				label = i18n.T("common.cancel", "Cancel")
			}
			b := ui.ButtonBase(c.Key("reason-link")).Label(label).Padding(4, 0)
			fg := mgCtlFg(p)
			if b.Hovered() && !busy {
				fg = p.Foreground
			}
			if busy {
				b.Disabled(true)
			}
			b.Children(func() {
				ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(fadeColor(b, "fg", fg, hoverDuration)).NoWrap()
			})
			if b.Clicked() && !busy {
				if open {
					delete(s.reasonOpen, rid)
				} else {
					s.reasonOpen[rid] = true
				}
			}
		})
		if open {
			if a.msgApprBtn(c, p, "submit-reason", "deny", i18n.T("chat.toolPermission.submitDenyReason", "Submit Deny Reason"), busy || reasonText == "").Clicked() && reasonText != "" {
				a.msgRespondApproval(r, api.ApprovalResponse{Action: "deny_with_reason", Reason: reasonText})
			}
			return
		}
		cancel := r.CancelLabel
		if cancel == "" {
			cancel = i18n.T("chat.toolPermission.deny", "Deny")
		}
		if a.msgApprBtn(c, p, "deny", "deny", cancel, busy).Clicked() {
			a.msgRespondApproval(r, api.ApprovalResponse{Action: "deny"})
		}
		if a.msgApprBtn(c, p, "always", "outline", msgAlwaysAllowLabel(r), busy).Clicked() {
			a.msgRespondApproval(r, api.ApprovalResponse{Action: "allow_always"})
		}
		confirm := r.ConfirmLabel
		if confirm == "" {
			confirm = i18n.T("chat.toolPermission.allow", "Allow")
		}
		k := "allow"
		if r.Type == "danger" {
			k = "danger"
		}
		if a.msgApprBtn(c, p, "allow", k, confirm, busy).Clicked() {
			a.msgRespondApproval(r, api.ApprovalResponse{Action: "allow_once"})
		}
	})
}

// msgApprovalWhy is a Bash card's reason, risk and command, read from the
// analysis the server puts in its metadata (description, riskLevel,
// mightModifyFiles, basis).
type msgApprovalWhy struct {
	reason, risk, level, command string
}

// msgApprovalWhyOf is nil for a card without that analysis (run_script,
// ACP, an older server): those show their message as it is.
func msgApprovalWhyOf(r *api.ApprovalRequest) *msgApprovalWhy {
	if r.Source != "bash" || r.Metadata == nil {
		return nil
	}
	command, _ := r.Metadata["command"].(string)
	basis, _ := r.Metadata["basis"].(string)
	if strings.TrimSpace(command) == "" || basis == "" {
		return nil
	}
	w := &msgApprovalWhy{command: command}
	desc, _ := r.Metadata["description"].(string)
	switch {
	case basis == "model" && strings.TrimSpace(desc) != "":
		w.reason = strings.TrimSpace(desc)
	case basis == "rule":
		w.reason = i18n.T("chat.toolPermission.reasonRule", "Commands like this can delete or overwrite files, change the repository, or install software.")
	default:
		w.reason = i18n.T("chat.toolPermission.reasonUnchecked", "Alma couldn't check this command (no tool model, or the check failed), so it asks first.")
	}
	w.level, _ = r.Metadata["riskLevel"].(string)
	var bits []string
	switch w.level {
	case "low":
		bits = append(bits, i18n.T("chat.toolPermission.riskLow", "Low risk"))
	case "medium":
		bits = append(bits, i18n.T("chat.toolPermission.riskMedium", "Medium risk"))
	case "high":
		bits = append(bits, i18n.T("chat.toolPermission.riskHigh", "High risk"))
	}
	if m, _ := r.Metadata["mightModifyFiles"].(bool); m {
		bits = append(bits, i18n.T("chat.toolPermission.mayModifyFiles", "May modify files"))
	}
	w.risk = strings.Join(bits, " · ")
	return w
}

func msgRiskColor(p *theme.Palette, level string) ui.Color {
	if level == "high" {
		return p.Destructive
	}
	return p.MutedForeground
}

// msgAlwaysAllowLabel says what Always Allow covers: the grant is kept for
// this chat (toolapproval's policy keys are thread-scoped), so a long
// task is asked once, not at every step or after a restart; the chat's menu
// takes it back (chat_grants.go).
func msgAlwaysAllowLabel(r *api.ApprovalRequest) string {
	if r.ThreadID == "" {
		return i18n.T("chat.toolPermission.alwaysAllow", "Always Allow")
	}
	return i18n.T("chat.toolPermission.alwaysAllowChat", "Allow in This Chat")
}

// msgApprBtn is one of the card's buttons, drawn by mgBtn. kind:
// outline, deny (an outline whose label turns red under the pointer, on
// mgBtn's frame), allow (primary), danger (filled destructive).
func (a *App) msgApprBtn(c *ui.Context, p *theme.Palette, key, kind, label string, disabled bool) ui.Element {
	switch kind {
	case "allow":
		return mgBtn(c.Key("btn"+key), p, btnOpt{V: btnPrimary, Label: label, Disabled: disabled}).Shrink(0)
	case "danger":
		return mgBtn(c.Key("btn"+key), p, btnOpt{V: btnDestructive, Label: label, Disabled: disabled}).Shrink(0)
	case "deny":
		b, fg := mgBtnShell(c.Key("btn"+key), p, btnOutline, false, disabled, label)
		if b.Hovered() && !disabled {
			fg = p.Destructive
		}
		fg = fadeColor(b, "fg", fg, hoverDuration)
		return b.Shrink(0).Children(func() {
			ui.Text(c, label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(fg).MaxLines(1)
		})
	}
	return mgBtn(c.Key("btn"+key), p, btnOpt{V: btnOutline, Label: label, Disabled: disabled}).Shrink(0)
}

// msgPendingFooter is PendingApprovalCards: approvals of this thread no
// tool part shows.
func (a *App) msgPendingFooter(c *ui.Context, p *theme.Palette, ts *threadState) {
	s := a.msgPending()
	if len(s.approvals) == 0 || ts.data == nil {
		return
	}
	ids := map[string]bool{}
	for _, m := range ts.data.Messages {
		for _, pt := range m.Message.Parts {
			if pt.ToolCallID != "" {
				ids[pt.ToolCallID] = true
				ids[msgCanonCallID(pt.ToolCallID)] = true
			}
		}
	}
	var list []*api.ApprovalRequest
	for i := range s.approvals {
		r := &s.approvals[i]
		if r.ThreadID != ts.id {
			continue
		}
		if id := r.ToolCallID(); id == "" || !ids[id] {
			list = append(list, r)
		}
	}
	if len(list) == 0 {
		return
	}
	ui.Column(c.Key("pending-approvals")).Gap(9.75).Padding(0, 39, 13, 19.5+7.75).Children(func() {
		for _, r := range list {
			ui.Column(c.Key(r.RequestID)).MaxWidth(468).MinWidth(300).Children(func() { a.msgApprovalCard(c, p, r) })
		}
	})
}

// ---- AskUserQuestion ----

func msgQAnswered(d *msgQDraft, i int) bool {
	return len(d.sel[i]) > 0 || strings.TrimSpace(d.custom[i]) != ""
}

// msgQAdvance is Enter on an answered question: on to the next one, or,
// on the last, back to one left unanswered, else the answers go. It
// reports whether Enter did anything.
func (a *App) msgQAdvance(q *api.QuestionRequest, d *msgQDraft) bool {
	if a.msgPending().responding[q.RequestID] || !msgQAnswered(d, d.idx) {
		return false
	}
	defer a.update(func() {})
	if d.idx < len(q.Questions)-1 {
		d.idx++
		return true
	}
	for j := range q.Questions {
		if !msgQAnswered(d, j) {
			d.idx = j
			return true
		}
	}
	a.msgRespondQuestion(q, "accept", d)
	return true
}

// msgQCustomEnter is Enter in a question's own-answer field (Discord:
// chasezhang.): text is the field's, as typed so far. Shift+Enter breaks
// the line instead.
func (a *App) msgQCustomEnter(rid string, i int, text string) bool {
	s := a.msgPending()
	d := s.drafts[rid]
	if d == nil || i >= len(d.custom) || d.idx != i {
		return false
	}
	for k := range s.questions {
		q := &s.questions[k]
		if q.RequestID != rid || len(q.Questions) != len(d.custom) {
			continue
		}
		if d.custom[i] != text {
			d.custom[i], d.sel[i] = text, nil
		}
		if !msgQAnswered(d, i) {
			return true // nothing written: Enter adds no empty line either
		}
		if a.msgQAdvance(q, d) && d.idx != i {
			d.focus = true
		}
		return true
	}
	return false
}

func msgQTitle(q api.Question) string {
	if t := strings.TrimSpace(q.Question); t != "" {
		return t
	}
	if t := strings.TrimSpace(q.Header); t != "" {
		return t
	}
	return i18n.T("askUserQuestion.fallbackTitle", "Your input is needed")
}

// msgQuestionCards is PendingUserQuestionCards, pinned above the composer:
// `flex flex-col gap-3 pb-4 pl-3`.
func (a *App) msgQuestionCards(c *ui.Context, p *theme.Palette, ts *threadState) {
	s := a.msgPending()
	var list []*api.QuestionRequest
	for i := range s.questions {
		if q := &s.questions[i]; q.ThreadID == ts.id && len(q.Questions) > 0 {
			list = append(list, q)
		}
	}
	if len(list) == 0 {
		return
	}
	ui.Column(c.Key("pending-questions")).Gap(9.75).Padding(0, 0, 10, 0).Children(func() {
		for _, q := range list {
			ui.Row(c.Key(q.RequestID)).AlignItems(ui.Stretch).Children(func() { a.msgQuestionCard(c, p, q) })
		}
	})
}

func (a *App) msgRespondQuestion(q *api.QuestionRequest, action string, d *msgQDraft) {
	s := a.msgPending()
	if s.responding[q.RequestID] || s.client == nil {
		return
	}
	s.responding[q.RequestID] = true
	delete(s.qErr, q.RequestID)
	answers := make([]api.QuestionAnswer, len(q.Questions))
	for i := range answers {
		answers[i] = api.QuestionAnswer{Selected: []string{}}
		if d != nil {
			answers[i] = api.QuestionAnswer{Selected: append([]string{}, d.sel[i]...), Custom: strings.TrimSpace(d.custom[i])}
		}
	}
	resp := api.QuestionResponse{Action: action}
	if d != nil {
		resp.Answers = answers
	}
	qCopy := *q
	var draftCopy *msgQDraft
	if d != nil {
		cp := *d
		draftCopy = &cp
	}
	rid, tcid, cl, qs := q.RequestID, q.ToolCallID(), s.client, q.Questions
	a.uxCommitHaptic()
	commitOptimistic := func() {
		if s.client != cl {
			return
		}
		if tcid != "" {
			s.resolved[tcid] = &msgQResolved{action: action, questions: qs, answers: answers}
		}
		delete(s.drafts, rid)
		s.questions = msgDropReq(s.questions, rid, func(r api.QuestionRequest) string { return r.RequestID })
		a.ux31Settle(s)
	}
	if a.win != nil {
		time.AfterFunc(uxHitstopDur, func() {
			a.update(func() {
				if s.responding[rid] {
					commitOptimistic()
				}
			})
		})
	} else {
		commitOptimistic()
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 15*time.Second)
		defer cancel()
		err := cl.RespondQuestion(ctx, rid, resp)
		a.update(func() {
			delete(s.responding, rid)
			if s.client != cl {
				return
			}
			if err != nil {
				if tcid != "" {
					delete(s.resolved, tcid)
				}
				if draftCopy != nil {
					s.drafts[rid] = draftCopy
				}
				found := false
				for _, cur := range s.questions {
					if cur.RequestID == rid {
						found = true
						break
					}
				}
				if !found {
					s.questions = append(s.questions, qCopy)
				}
				s.qErr[rid] = i18n.T("askUserQuestion.responseFailed", "Could not submit your answer. Please reconnect and try again.")
				a.ux31Settle(s)
				return
			}
			if tcid != "" && s.resolved[tcid] == nil {
				s.resolved[tcid] = &msgQResolved{action: action, questions: qs, answers: answers}
			}
			delete(s.drafts, rid)
			s.questions = msgDropReq(s.questions, rid, func(r api.QuestionRequest) string { return r.RequestID })
			a.ux31Settle(s)
		})
	}()
}

// msgQuestionCard is the decision card: who asks and how far along, the
// question, its options as numbered cards on a thin rail (the recommended
// one marked, each with what it costs), a line of your own, and Later /
// Next. A white card on a hairline, no shadow.
func (a *App) msgQuestionCard(c *ui.Context, p *theme.Palette, q *api.QuestionRequest) {
	s := a.msgPending()
	rid := q.RequestID
	d := s.drafts[rid]
	if d == nil || len(d.sel) != len(q.Questions) {
		d = &msgQDraft{sel: make([][]string, len(q.Questions)), custom: make([]string, len(q.Questions)), thread: q.ThreadID}
		s.drafts[rid] = d
	}
	total := len(q.Questions)
	d.idx = min(max(d.idx, 0), total-1)
	cur := q.Questions[d.idx]
	if s.later[rid] {
		a.msgQFolded(c, p, q, d)
		return
	}
	busy := s.responding[rid]
	isLast := d.idx == total-1
	answered := msgQAnswered(d, d.idx)
	all := true
	for i := range q.Questions {
		all = all && msgQAnswered(d, i)
	}
	// As wide as the composer under it, the options' descriptions beside
	// their labels: a card 468 wide left the composer's right half empty
	// and stood tall over the conversation (Discord: chdwf).
	card := ui.Column(c.Key("qcard")).Grow(1).MinWidth(320).Shrink(1).Radius(mgCardRadius).Border(1, p.Border).Background(p.Card)
	card.Children(func() {
		ui.Row(c.Key("qhead")).Padding(9, 8, 9, 14).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Size(22, 22).Shrink(0).Radius(6).Background(p.Muted).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				ui.Icon(c, msgIcMessageSquareQuote).Size(12, 12).TextColor(p.Foreground.Alpha(.7))
			})
			spans := []ui.Span{{Text: "Tempoo", Weight: 500, Color: p.Foreground.Alpha(.85)}}
			if h := strings.TrimSpace(cur.Header); h != "" && h != msgQTitle(cur) {
				spans = append(spans, ui.Span{Text: "  ·  " + h, Color: p.MutedForeground})
			}
			ui.RichText(c, spans...).FontSize(textSm).LineHeight(lhSm).MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			if total > 1 {
				ui.Text(c, itoa(d.idx+1)+"/"+itoa(total)).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground).Shrink(0)
			}
			x := ui.ButtonBase(c.Key("qclose")).Size(24, 24).Radius(6).AlignItems(ui.Center).Justify(ui.Center).Label(i18n.T("common.cancel", "Cancel"))
			fg, bg := p.MutedForeground, p.Muted.Alpha(0)
			if x.Hovered() && !busy {
				fg, bg = p.Foreground, p.Muted
			}
			if busy {
				x.Disabled(true) // disabled:opacity-50: Disabled fades by half
			}
			x.Background(fadeColor(x, "bg", bg, hoverDuration))
			x.Children(func() { ui.Icon(c, msgIcX).Size(13, 13).TextColor(fadeColor(x, "fg", fg, hoverDuration)) })
			if x.Clicked() {
				a.msgRespondQuestion(q, "cancel", nil)
			}
		})
		ui.Column(c).Height(1).Background(lineSoft(p))
		ui.Column(c.Key("qbody")).Padding(11, 14, 0, 14).Children(func() {
			ui.Text(c, msgQTitle(cur)).FontSize(15).LineHeight(1.4).FontWeight(600).TextColor(p.Foreground).Selectable()
			if e := s.qErr[rid]; e != "" {
				ui.Text(c, e).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).Margin(6, 0, 0, 0)
			}
			rows := len(cur.Options)
			if cur.CustomAllowed() {
				rows++
			}
			rail := p.Border
			// Many options ran the card past the window's bottom, Submit and
			// Next with it (Discord: minori): the options scroll inside what
			// the window leaves over the title bar, the composer and the
			// card's own head and foot.
			ui.Scroll(c.Key("qopts"+itoa(d.idx))).Margin(10, 0, 0, 0).MaxHeight(msgQOptsMaxH(c)).Shrink(1).MinHeight(0).Children(func() {
				for n, o := range cur.Options {
					checked := false
					for _, l := range d.sel[d.idx] {
						checked = checked || l == o.Label
					}
					last := n == rows-1
					msgQRailRow(c, "w"+itoa(n), rail, last, func() {
						if a.msgQOption(c, p, o, cur.MultiSelect, checked, busy, n+1).Clicked() && !busy {
							msgQPick(d, cur, o.Label)
						}
					})
				}
				if cur.CustomAllowed() {
					msgQRailRow(c, "wcustom", rail, true, func() { a.msgQOther(c, p, q, d, cur, rows, busy) })
				}
			})
		})
		ui.Row(c.Key("qfoot")).Padding(10, 10, 8, 8).Gap(6).AlignItems(ui.Center).Children(func() {
			lb := i18n.T("askUserQuestion.later", "Later")
			later := mgBtn(c.Key("later"), p, btnOpt{V: btnGhost, Icon: cmpClock, Label: lb})
			if later.Clicked() {
				s.later[rid] = true
			}
			ui.Column(c).Grow(1)
			if d.idx > 0 && a.msgQNav(c, p, "prev", !busy).Clicked() {
				d.idx--
			}
			enabled := !busy && answered && (!isLast || all)
			label := i18n.T("askUserQuestion.next", "Next")
			if isLast {
				label = i18n.T("askUserQuestion.submit", "Submit")
			}
			b, fg := mgBtnShell(c.Key("primary"), p, btnPrimary, false, !enabled, label) // mgBtn plus the ↵ chip
			b.Padding(0, 6, 0, sgButtonX)
			b.Children(func() {
				ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(fg)
				// Enter from an empty composer does the same (ux1_keys.go).
				ui.Column(c).Height(17).MinWidth(17).Padding(0, 4).Radius(4).Background(fg.Alpha(.14)).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Text(c, "↵").FontSize(11).LineHeight(1).TextColor(fg.Alpha(.85))
				})
			})
			if b.Clicked() && enabled {
				if !isLast {
					d.idx++
				} else {
					a.msgRespondQuestion(q, "accept", d)
				}
			}
		})
	})
}

// msgQOptsMaxH is how tall the options may stand: the window less the
// title bar, the composer, the card's head, question and foot, and a band
// of the conversation, at most about a third of the window so the
// conversation stays in sight; never below a few rows.
func msgQOptsMaxH(c *ui.Context) float32 {
	_, wh := c.Size()
	if wh <= 0 {
		return 320
	}
	return max(132, min(wh-430, wh*.36))
}

// msgQRailRow is one option on the rail: the thin line down the left
// with a tick into the option's first line; the last one ends the line.
func msgQRailRow(c *ui.Context, key string, col ui.Color, last bool, body func()) {
	gap := float32(4)
	if last {
		gap = 0
	}
	ui.Row(c.Key(key)).AlignItems(ui.Stretch).Padding(0, 0, gap, 0).Children(func() {
		ui.Column(c.Key("rail")).Width(14).Shrink(0).Children(func() {
			ui.Column(c).Margin(0, 0, 0, 2).Width(1).Height(16).Background(col)
			ui.Column(c).Margin(0, 0, 0, 2).Width(10).Height(1).Background(col)
			if !last {
				ui.Column(c).Margin(0, 0, 0, 2).Width(1).Grow(1).Background(col)
			}
		})
		body()
	})
}

// msgQRecommended reads the tool's "(Recommended)" mark off an option's
// label (askUserQuestion.ts asks for it on the one the agent would pick):
// the label to show, and whether it is marked. The answer keeps the label
// as the agent wrote it.
func msgQRecommended(label string) (string, bool) {
	t := strings.TrimSpace(label)
	for _, m := range []string{"(Recommended)", "(recommended)", "（推荐）", "(推荐)", "（推薦）", "（おすすめ）", "(おすすめ)"} {
		if strings.HasSuffix(t, m) {
			return strings.TrimSpace(strings.TrimSuffix(t, m)), true
		}
	}
	return label, false
}

// msgQChip is the option's number in a little box (the digit that picks it
// from the composer, ux1_keys.go), filled when chosen; a chosen option of
// a multi-select shows a check instead.
func msgQChip(c *ui.Context, p *theme.Palette, n int, multi, checked bool) {
	ch := ui.Column(c.Key("chip")).Size(18, 18).Shrink(0).Radius(5).AlignItems(ui.Center).Justify(ui.Center)
	if checked {
		ch.Background(p.Foreground).Children(func() {
			if multi {
				ui.Icon(c, msgIc3Check).Size(10, 10).TextColor(p.Card)
			} else {
				ui.Text(c, itoa(n)).FontSize(11).LineHeight(1).FontWeight(600).FontFeatures("tnum").TextColor(p.Card)
			}
		})
		return
	}
	ch.Border(1, p.Border).Children(func() {
		ui.Text(c, itoa(n)).FontSize(11).LineHeight(1).FontFeatures("tnum").TextColor(p.MutedForeground)
	})
}

// msgQDesc is an option's description, on the label's line after it:
// what it does and what it costs, its lines (bullets too) run together
// with " · ", two lines at most, the whole of it on hover.
func msgQDesc(c *ui.Context, p *theme.Palette, desc string) {
	var parts []string
	for _, ln := range strings.Split(desc, "\n") {
		ln = strings.TrimSpace(ln)
		for _, b := range []string{"- ", "• ", "* ", "· "} {
			if strings.HasPrefix(ln, b) {
				ln = strings.TrimSpace(ln[len(b):])
				break
			}
		}
		if ln != "" {
			parts = append(parts, ln)
		}
	}
	if len(parts) == 0 {
		return
	}
	ui.Text(c.Key("desc"), strings.Join(parts, " · ")).FontSize(textSm).LineHeight(1.456).TextColor(p.MutedForeground).
		Grow(1).Shrink(1).MinWidth(0).MaxLines(2).Ellipsis("…").Tooltip(desc)
}

// msgQOption is one option of the decision card: number, label, the
// Recommended mark, and its description; the chosen one on a dark rim.
func (a *App) msgQOption(c *ui.Context, p *theme.Palette, o api.QuestionOption, multi, checked, disabled bool, n int) ui.Element {
	label, rec := msgQRecommended(o.Label)
	b := ui.ButtonBase(c.Key("opt"+o.Label)).Padding(7, 10).Radius(10).Background(p.Card).Label(label).Grow(1).Shrink(1).MinWidth(0)
	hov := b.Hovered() && !disabled
	border := p.Border
	switch {
	case checked:
		border = p.Foreground.Alpha(.8)
	case hov:
		border = p.Foreground.Alpha(.3)
	}
	b.Border(1, fadeColor(b, "bd", border, hoverDuration))
	if disabled {
		// disabled + opacity-60: 0.6 in all, which Disabled's half would
		// halve again; the caller drops its clicks.
		b.Opacity(.6).Cursor(ui.CursorNotAllowed)
	}
	b.Children(func() {
		desc := strings.TrimSpace(o.Description)
		ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Column(c).Height(18.2).Shrink(0).Justify(ui.Center).Children(func() { msgQChip(c, p, n, multi, checked) })
			lt := ui.Text(c, label).FontSize(13).LineHeight(1.4).FontWeight(500).TextColor(p.Foreground).MinWidth(0).MaxLines(2).Ellipsis("…")
			if desc == "" {
				lt.Grow(1).Shrink(1)
			} else {
				lt.Shrink(0).MaxWidth(260)
			}
			if rec || o.Preview != "" {
				ui.Row(c).Height(18.2).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
					if rec {
						ui.Row(c.Key("rec")).Shrink(0).Gap(4).Padding(1.5, 7).Radius(999).Background(p.Muted).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, msgIcSparkles).Size(10, 10).TextColor(mgCtlFg(p))
							ui.Text(c, i18n.T("askUserQuestion.recommended", "Recommended")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(mgCtlFg(p))
						})
					}
					if o.Preview != "" {
						info := ui.Column(c.Key("info")).Shrink(0).Tooltip(o.Preview)
						fg := p.MutedForeground.Alpha(.6)
						if info.Hovered() {
							fg = p.MutedForeground
						}
						info.Children(func() { ui.Icon(c, msgIcInfo).Size(12, 12).TextColor(fg) })
					}
				})
			}
			if desc != "" {
				msgQDesc(c, p, desc)
			}
		})
	})
	return b
}

// msgQOther is the last row: an answer of your own, numbered after the
// options, "Other… tell Alma what to do" until written in.
func (a *App) msgQOther(c *ui.Context, p *theme.Palette, q *api.QuestionRequest, d *msgQDraft, cur api.Question, n int, busy bool) {
	rid, i := q.RequestID, d.idx
	before := d.custom[i]
	written := strings.TrimSpace(d.custom[i]) != ""
	var in ui.Element
	box := ui.Row(c.Key("other")).Grow(1).Shrink(1).MinWidth(0).Gap(8).Padding(0, 11).Radius(10).Background(p.Card).AlignItems(ui.Start)
	box.Children(func() {
		ui.Column(c).Padding(7, 0, 0, 0).Shrink(0).Children(func() { msgQChip(c, p, n, false, written) })
		// Enter answers and moves on (submits on the last question);
		// Shift+Enter breaks the line. A secret stays on one line.
		if cur.IsSecret {
			in = ui.TextInputBase(c.Key("custom"), &d.custom[i]).Password().Height(32).Padding(0, 0)
		} else {
			in = ui.TextAreaBase(c.Key("custom"), &d.custom[i]).Lines(1, 6).MinHeight(32).Padding(7, 0).
				OnTextKey(func(k ui.TextKey) bool {
					// Enter while an input method composes commits the word.
					return k.Key == ui.KeyEnter && k.Mods == 0 && !k.Composing() && a.msgQCustomEnter(rid, i, k.Text())
				})
		}
		ph := i18n.T("askUserQuestion.otherPlaceholder", "Other… tell {{who}} what to do", "who", "Tempoo")
		in.Placeholder(ph).Label(ph).Grow(1).Shrink(1).MinWidth(0).
			PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).FontSize(13).LineHeight(1.4)
		if d.focus {
			in.AutoFocus()
			d.focus = false
		}
		if cur.IsSecret && in.Submitted() && !busy {
			a.msgQCustomEnter(rid, i, d.custom[i])
		}
		if busy {
			in.Disabled(true)
		}
	})
	border := p.Border
	switch {
	case written:
		border = p.Foreground.Alpha(.8)
	case in.Focused():
		border = p.Foreground.Alpha(.45)
	case box.Hovered():
		border = p.Foreground.Alpha(.3)
	}
	box.Border(1, fadeColor(box, "bd", border, hoverDuration))
	if d.custom[i] != before {
		d.sel[i] = nil
	}
}

// msgQFolded is a question put off with Later: one line that opens it
// again. The composer's digits leave it alone meanwhile (ux1_keys.go).
func (a *App) msgQFolded(c *ui.Context, p *theme.Palette, q *api.QuestionRequest, d *msgQDraft) {
	s := a.msgPending()
	title := msgQTitle(q.Questions[d.idx])
	b := ui.ButtonBase(c.Key("qfold")).Grow(1).MinWidth(320).Shrink(1).Height(40).Padding(0, 10, 0, 9).Gap(8).
		Radius(mgCardRadius).Background(p.Card).AlignItems(ui.Center).Label(title)
	bd := p.Border
	if b.Hovered() {
		bd = p.Foreground.Alpha(.3)
	}
	b.Border(1, fadeColor(b, "bd", bd, hoverDuration))
	b.Children(func() {
		ui.Column(c).Size(22, 22).Shrink(0).Radius(6).Background(p.Muted).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Icon(c, msgIcMessageSquareQuote).Size(12, 12).TextColor(p.Foreground.Alpha(.7))
		})
		ui.Text(c, title).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).Grow(1).Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…")
		if n := len(q.Questions); n > 1 {
			ui.Text(c, itoa(d.idx+1)+"/"+itoa(n)).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground).Shrink(0)
		}
		ui.Icon(c, cviiChevronUp).Size(14, 14).TextColor(p.MutedForeground).Shrink(0)
	})
	if b.Clicked() {
		delete(s.later, q.RequestID)
	}
}

// msgQNav is the footer's Previous / Next text button (`flex items-center
// gap-1 text-xs font-medium text-muted-foreground`), invisible when off.
func (a *App) msgQNav(c *ui.Context, p *theme.Palette, which string, on bool) ui.Element {
	label := i18n.T("askUserQuestion.previous", "Previous")
	if which == "next" {
		label = i18n.T("askUserQuestion.next", "Next")
	}
	b := ui.ButtonBase(c.Key("nav" + which)).Gap(3.25).AlignItems(ui.Center).Label(label)
	fg := p.MutedForeground
	if b.Hovered() && on {
		fg = p.Foreground
	}
	fg = fadeColor(b, "fg", fg, hoverDuration)
	if !on {
		b.Opacity(0).Disabled(true)
	}
	b.Children(func() {
		if which == "prev" {
			ui.Icon(c, msgIcChevronLeft).Size(11.375, 11.375).TextColor(fg)
		}
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg)
		if which == "next" {
			ui.Icon(c, msgIcChevronRight).Size(11.375, 11.375).TextColor(fg)
		}
	})
	return b
}

// msgQPick picks (or, in a multi-select, toggles) an option of the current
// question.
func msgQPick(d *msgQDraft, cur api.Question, label string) {
	i := d.idx
	if cur.MultiSelect {
		for k, l := range d.sel[i] {
			if l == label {
				d.sel[i] = append(append([]string{}, d.sel[i][:k]...), d.sel[i][k+1:]...)
				d.custom[i] = ""
				return
			}
		}
		d.sel[i] = append(d.sel[i], label)
	} else {
		d.sel[i] = []string{label}
	}
	d.custom[i] = ""
}

// ---- AskUserQuestionResultCard ----

type msgQSummaryRow struct {
	q        api.Question
	selected []string
	custom   string
}

func msgParseQuestions(pt *api.Part) []api.Question {
	var root struct {
		Questions []api.Question `json:"questions"`
		RawInput  *struct {
			Questions []api.Question `json:"questions"`
		} `json:"rawInput"`
	}
	if json.Unmarshal(pt.Input, &root) != nil {
		return nil
	}
	qs := root.Questions
	if len(qs) == 0 && root.RawInput != nil {
		qs = root.RawInput.Questions
	}
	return qs
}

// msgQSummary is the answered summary: the resolved answers, else parsed
// from the tool output `{answers: {question: value}, skipped}`.
func (a *App) msgQSummary(pt *api.Part) (rows []msgQSummaryRow, dismissed, ok bool) {
	var res *msgQResolved
	if a.msgPend != nil {
		res = a.msgPend.resolved[pt.ToolCallID]
		if res == nil {
			res = a.msgPend.resolved[msgCanonCallID(pt.ToolCallID)]
		}
	}
	action := ""
	if res != nil {
		for i, q := range res.questions {
			r := msgQSummaryRow{q: q}
			if i < len(res.answers) {
				if r.custom = strings.TrimSpace(res.answers[i].Custom); r.custom == "" {
					r.selected = res.answers[i].Selected
				}
			}
			rows = append(rows, r)
		}
		action = res.action
	} else {
		qs := msgParseQuestions(pt)
		var out struct {
			Answers map[string]any `json:"answers"`
			Skipped bool           `json:"skipped"`
		}
		if len(qs) == 0 || len(pt.Output) == 0 || json.Unmarshal(pt.Output, &out) != nil || out.Answers == nil {
			return nil, false, false
		}
		has := false
		for _, q := range qs {
			v := ""
			switch t := out.Answers[q.Question].(type) {
			case string:
				v = t
			case []any:
				var ss []string
				for _, x := range t {
					if s, ok := x.(string); ok {
						ss = append(ss, s)
					}
				}
				v = strings.Join(ss, ", ")
			}
			r := msgQSummaryRow{q: q}
			if v != "" {
				parts := []string{v}
				if q.MultiSelect {
					parts = nil
					for _, s := range strings.Split(v, ",") {
						if s = strings.TrimSpace(s); s != "" {
							parts = append(parts, s)
						}
					}
				}
				labels := map[string]bool{}
				for _, o := range q.Options {
					labels[o.Label] = true
				}
				var custom []string
				for _, s := range parts {
					if labels[s] {
						r.selected = append(r.selected, s)
					} else {
						custom = append(custom, s)
					}
				}
				r.custom = strings.Join(custom, ", ")
			}
			has = has || len(r.selected) > 0 || r.custom != ""
			rows = append(rows, r)
		}
		action = "accept"
		if out.Skipped || !has {
			action = "decline"
		}
	}
	skipped := action != "accept"
	if !skipped {
		skipped = true
		for _, r := range rows {
			if len(r.selected) > 0 || r.custom != "" {
				skipped = false
			}
		}
	}
	return rows, skipped, len(rows) > 0
}

// msgAskResultCard is AskUserQuestionResultCard.
func (a *App) msgAskResultCard(c *ui.Context, p *theme.Palette, pt *api.Part) {
	a.msgPending()
	if rows, dismissed, ok := a.msgQSummary(pt); ok {
		a.msgQSummaryCard(c, p, pt.ToolCallID, rows, dismissed)
		return
	}
	qs := msgParseQuestions(pt)
	errored := pt.State == "output-error"
	if errored && len(qs) > 0 {
		rows := make([]msgQSummaryRow, len(qs))
		for i, q := range qs {
			rows[i] = msgQSummaryRow{q: q}
		}
		a.msgQSummaryCard(c, p, pt.ToolCallID, rows, true)
		return
	}
	title := i18n.T("askUserQuestion.fallbackTitle", "Your input is needed")
	if len(qs) > 0 {
		title = msgQTitle(qs[0])
	}
	ui.Column(c.Key("askph")).FillWidth().MinWidth(300).Radius(mgCardRadius).Border(1, p.Border).Background(p.Card).Padding(12, 14).Children(func() {
		ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
			if !errored {
				dot := ui.Column(c).Size(6.5, 6.5).Shrink(0).Radius(999).Background(p.Primary.Alpha(.7))
				g5PaintPulse(dot) // d4: animate-pulse's curve, cubic-bezier(.4,0,.6,1)
			}
			ui.Text(c, title).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground.Alpha(.8)).Grow(1).Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…")
		})
		sub := i18n.T("askUserQuestion.waiting", "Waiting for your answer…")
		if errored {
			sub = i18n.T("askUserQuestion.dismissed", "Dismissed")
		}
		ui.Text(c, sub).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(.7)).Margin(4.875, 0, 0, 0)
	})
}

// msgQSummaryCard is the decision card once answered, at the tool call:
// the question and its options, the chosen ones on the dark rim, and a
// green check (or Dismissed). It spans the conversation's width, as the
// card it was asked in spanned the composer's: 468 wide, it shrank in
// place once answered (Discord: WuSix).
func (a *App) msgQSummaryCard(c *ui.Context, p *theme.Palette, key string, rows []msgQSummaryRow, dismissed bool) {
	s := a.msgPending()
	total := len(rows)
	idx := min(max(s.summaryIdx[key], 0), total-1)
	row := rows[idx]
	sel := map[string]bool{}
	for _, l := range row.selected {
		sel[l] = true
	}
	ui.Column(c.Key("asksum")).FillWidth().MinWidth(320).Radius(mgCardRadius).Border(1, p.Border).Background(p.Card).Padding(12, 14).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Start).Children(func() {
			ui.Text(c, msgQTitle(row.q)).FontSize(13.5).LineHeight(1.4).FontWeight(600).TextColor(p.Foreground).Grow(1).Shrink(1).MinWidth(0)
			ui.Row(c).Shrink(0).Gap(6).AlignItems(ui.Center).Height(19).Children(func() {
				if total > 1 {
					ui.Text(c, itoa(idx+1)+"/"+itoa(total)).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground)
				}
				if dismissed {
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, msgIcCircleX).Size(12, 12).TextColor(p.MutedForeground)
						ui.Text(c, i18n.T("askUserQuestion.dismissed", "Dismissed")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground)
					})
				} else {
					ui.Icon(c, msgIcCircleCheck).Size(13, 13).TextColor(msgOK(p))
				}
			})
		})
		ui.Column(c.Key(itoa(idx))).Margin(10, 0, 0, 0).Gap(5).Children(func() {
			for n, o := range row.q.Options {
				ck := sel[o.Label]
				label, _ := msgQRecommended(o.Label)
				border, fg, wt := lineSoft(p), p.MutedForeground, 400
				if ck {
					border, fg, wt = p.Foreground.Alpha(.8), p.Foreground, 500
				}
				ui.Row(c.Key("o"+o.Label)).Gap(8).Padding(7, 10).Radius(10).Border(1, border).AlignItems(ui.Center).Children(func() {
					msgQChip(c, p, n+1, row.q.MultiSelect, ck)
					ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).FontWeight(wt).TextColor(fg).Grow(1).Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…")
				})
			}
			if row.custom != "" {
				ui.Row(c.Key("custom")).Gap(8).Padding(7, 10).Radius(10).Border(1, p.Foreground.Alpha(.8)).AlignItems(ui.Center).Children(func() {
					msgQChip(c, p, len(row.q.Options)+1, false, true)
					t := row.custom
					if row.q.IsSecret {
						t = "••••••"
					}
					ui.Text(c, t).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).Grow(1).Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…")
				})
			}
			if len(row.q.Options) == 0 && row.custom == "" {
				ui.Text(c, "—").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(.6))
			}
		})
		if total > 1 {
			ui.Row(c).Margin(10, 0, 0, 0).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				if a.msgQNav(c, p, "prev", idx > 0).Clicked() && idx > 0 {
					s.summaryIdx[key] = idx - 1
				}
				ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(func() {
					for i := range rows {
						dot := ui.ButtonBase(c.Key("dot"+itoa(i))).Padding(4.875, 0).Label(i18n.T("askUserQuestion.goToQuestion", "Go to question {{index}}", "index", i+1))
						col, w := p.MutedForeground.Alpha(.3), float32(4.875)
						if i == idx {
							col, w = p.MutedForeground.Alpha(.8), 13
						} else if dot.Hovered() {
							col = p.MutedForeground.Alpha(.55)
						}
						dot.Children(func() {
							ui.Column(c).Height(4.875).Width(fadeValue(dot, "w", w, hoverDuration)).Radius(999).Background(fadeColor(dot, "c", col, hoverDuration))
						})
						if dot.Clicked() {
							s.summaryIdx[key] = i
						}
					}
				})
				if a.msgQNav(c, p, "next", idx < total-1).Clicked() && idx < total-1 {
					s.summaryIdx[key] = idx + 1
				}
			})
		}
	})
}

// msgDecisionOf is the approvalDecision persisted in a part's raw JSON,
// decoded once per part (lt_decodememo.go): the raw part holds its whole
// output, and this is asked every frame.
func msgDecisionOf(raw json.RawMessage) *api.ApprovalResponse {
	if len(raw) == 0 || !bytes.Contains(raw, []byte(`"approvalDecision"`)) {
		return nil
	}
	return ltDecodeOnce(raw, "decision", func() *api.ApprovalResponse {
		var v struct {
			D *api.ApprovalResponse `json:"approvalDecision"`
		}
		if json.Unmarshal(raw, &v) != nil || v.D == nil {
			return nil
		}
		switch v.D.Action {
		case "allow_once", "allow_always", "deny", "deny_with_reason":
			v.D.Reason = strings.TrimSpace(v.D.Reason)
			return v.D
		}
		return nil
	})
}

// msgApproveAllLink turns on Settings › General › "Auto-approve all tool
// requests" from the card that asks, and allows this request: the switch
// was there, but people asked at every step never found it (X:
// @qsx08148863). Off again in Settings.
func (a *App) msgApproveAllLink(c *ui.Context, p *theme.Palette, r *api.ApprovalRequest, busy bool) {
	link := func(key, label string) bool {
		b := ui.ButtonBase(c.Key(key)).Label(label).Padding(1.625, 1.625).Transition(colorFade(150 * time.Millisecond))
		fg := p.MutedForeground.Alpha(.8)
		if b.Hovered() && !busy {
			fg = p.Foreground
		}
		if busy {
			b.Opacity(.6).Cursor(ui.CursorNotAllowed)
		}
		b.Children(func() {
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
		})
		return b.Clicked() && !busy
	}
	ui.Row(c).Margin(6.5, 0, 0, 0).Justify(ui.End).Gap(13).Wrap().Children(func() {
		// trust_project.go: this project only (X: @fukui_wuzhi).
		if ws := a.tpProjectOf(r.ThreadID); ws != nil {
			if link("trust-project", i18n.T("chat.toolPermission.trustProject", "Trust this project — stop asking for its tools")) {
				a.tpSet(ws.ID, true)
				a.msgRespondApproval(r, api.ApprovalResponse{Action: "allow_once"})
			}
		}
		if link("approve-all", i18n.T("chat.toolPermission.allowAllTools", "Run every tool without asking from now on")) {
			a.msgSetAutoApprove()
			a.msgRespondApproval(r, api.ApprovalResponse{Action: "allow_once"})
		}
	})
}

// msgSetAutoApprove writes security.autoApproveToolRequests: here at once,
// and to the server, whose settings_updated brings the Settings window
// along (bpPipSetChat's way).
func (a *App) msgSetAutoApprove() {
	next, _ := deepCopy(a.settingsTree).(map[string]any)
	if next == nil {
		next = map[string]any{}
	}
	sec, _ := next["security"].(map[string]any)
	if sec == nil {
		sec = map[string]any{}
		next["security"] = sec
	}
	sec["autoApproveToolRequests"] = true
	a.settingsTree = next
	c := a.client
	if c == nil {
		return
	}
	go func() {
		if err := c.UpdateSettings(a.ctx, map[string]any{"security": map[string]any{"autoApproveToolRequests": true}}); err != nil {
			a.update(func() { a.showToast(err.Error()) })
		}
	}()
}
