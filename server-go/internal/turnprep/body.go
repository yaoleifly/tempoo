package turnprep

// G7 part 6c(b), group 1: the turn_prompt frame's bodies as Go builds them
// for a send Go's entry took (threads/entry.go), from the entry frame and
// Go's own state instead of prepareTurnRequestInSession's. Node still sends
// its bodies; Go compares each with its own, byte for byte, and answers
// from its own only when the two agree:
//
//	[GoPrepare] thread …: body <section> agrees with Go
//	[GoPrepare] mismatch body <section>, thread …: <first difference>
//	[GoPrepare] thread …: body <section> not built in Go (<why>)
//
// A clock cannot agree byte for byte: the prompt body's nowMs is borrowed
// from Node's body in the compare (Go stamps its own where Node is not in
// the turn), as the lifecycle part borrowed turnStartedAtMs. So are the
// history section's activityRecorder (whether Node's activity store was
// opened) and the ephemeral context prepareTurn folds into an entered send
// (BodyInputs.Ephemeral): facts of Node's process.
//
// Group 1 covers prompt, channel, project, refs and history; the skills
// body (group 2), the guide and the tools frame (group 3) stay Node's.
// Kill switch ALMA_NODE_GEN_BODY_PROMPT=1 (OWNER and REGISTRY imply it).

import (
	"os"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// BodyPromptInGo: Go builds group 1's bodies.
func BodyPromptInGo() bool {
	return os.Getenv("ALMA_NODE_GEN_BODY_PROMPT") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// BodySkillsInGo: Go builds group 2's skills body (with group 1 on).
func BodySkillsInGo() bool {
	return BodyPromptInGo() && os.Getenv("ALMA_NODE_GEN_BODY_SKILLS") != "1"
}

// EnteredSend is what Go's entry knew of a send it took: the frame's model
// string and effort. An entered send has no ephemeral fields, nor QuickChat
// context unless the idle driver took it (G27 slice 4); a retry, an edit or a regenerate, or a source
// (threads.IdleSource), only when the idle driver took it (G26, G27).
type EnteredSend struct {
	Model  string
	Effort any // data.reasoningEffort as the frame had it (nil: none)
	// ToolKeys and EnabledMCP are data.tools and data.enabledMCPServerIds
	// (nil: absent; group 3's turn_tools sections).
	ToolKeys   any
	EnabledMCP any
	// HasText: the user message has a text part (prepareTurn's fold-in
	// gate); AtMs is when Go's entry took the send (the borrowed clock's
	// check).
	HasText bool
	AtMs    int64
	// Facts (G7 (c)): data.source and the user message metadata's cron
	// ids, as finalizeTurn reads them from the turn's opts.
	Facts nodebridge.TurnEnteredFacts
	// SentAtZone is userMessageMetadata.sentAtTimeZone (nil: absent).
	SentAtZone any
	// Retry (G7 (d) step 5) is the counts a retry attempt Go's shell
	// started goes on from (nil: the send's first attempt).
	Retry *nodebridge.TurnRetryState
	// KnownMessageIDs is the set of UIMessage IDs present before this send's
	// first attempt ran, so retries only trim trailing unfinished prose from
	// assistant messages created during this send (withoutUnfinishedReplyTail).
	KnownMessageIDs map[string]bool
	// G26, a branch send the idle driver took: RetryOf is
	// opts.retryOfMessageId (the row the reply replaces), Replace
	// opts.replaceMessageId (an edit: the user row's slot), Regenerate
	// opts.regenerate; NoUser: the send has no user message (a retry or a
	// regenerate: turn.withUserMessage is false).
	RetryOf    string
	Replace    string
	Regenerate bool
	NoUser     bool
	// G27 slice 4, a QuickChat send the idle driver took: QuickChat is
	// opts.fromQuickChat; QuickSnippet the Hummingbird context prepareTurn
	// prepends to the last user message ("" none: the injection is off, or
	// nothing rendered).
	QuickChat    bool
	QuickSnippet string
	// G27 slice 5: Ephemeral is opts.ephemeralContext as the send carried it
	// (alma thread send's note naming the coordinating thread), which
	// prepareTurn's fold-ins append to and the personal context prepends to.
	Ephemeral string
	// FastMode is data.fastMode (nil: absent; an ACP agent's Fast choice,
	// G279c).
	FastMode any
	// Multi-bot fields carried on generate_response (optional).
	BotID        string
	RoomThreadID string
}

// SplitModel is parseModelString for a database provider's model string
// (the first colon); ok false for a plugin model or one without a colon.
func SplitModel(model string) (providerID, modelID string, ok bool) {
	if strings.HasPrefix(model, "plugin:") {
		return "", "", false
	}
	p, m, found := strings.Cut(model, ":")
	if !found || p == "" || m == "" {
		return "", "", false
	}
	return p, m, true
}

// SourceValue is opts.source ?? null: the frame's source as sent.
func (e EnteredSend) SourceValue() any {
	if !e.Facts.HasSource {
		return nil
	}
	return e.Facts.Source
}

// Source is the send's source string ("" none or not a string).
func (e EnteredSend) Source() string {
	s, _ := e.SourceValue().(string)
	return s
}

// Sourced: the send has a source (Node's `source` truthy), which skips the
// WS handler's pickerless tool resolution.
func (e EnteredSend) Sourced() bool { return jsonx.Truthy(e.SourceValue()) }

// ChannelSource is turn-channel.ts CHANNEL_SOURCES.
func ChannelSource(s string) bool {
	switch s {
	case "telegram", "telegram-group", "discord", "weixin":
		return true
	}
	return false
}

// BodyInputs is what group 1's bodies read besides the send.
type BodyInputs struct {
	ThreadID string
	// NowMs: the turn clock (Node's, borrowed in the compare).
	NowMs any
	// Workspace: turnWorkspace's answer (Why set: not built).
	Workspace *WorkspaceInputs
	// CrewCatalog: nil (sub-agents off) or the catalog text.
	CrewCatalog any
	// Headless: the thread's metadata.headless === true.
	Headless bool
	// Isolated: the thread's metadata.isolated === true (blind-review mode).
	Isolated bool
	// ACP: the send's model is an ACP agent's (turn-prompt.ts acp).
	ACP bool
	// PlainChat: the user switched every tool off for this chat (PlainChat).
	PlainChat bool
	// PromptWhy: why the prompt body's inputs were not read ("" = read).
	PromptWhy string
	// Windows: the host is Windows; its prompt body carries WinShell,
	// turn-prompt.ts shellFact() ({type, path, pwsh}, G292), or not built
	// (WinShellWhy) when nil.
	Windows     bool
	WinShell    *jsonx.Object
	WinShellWhy string
	// Messages: the turn's messages as Node's turn.messages holds them at
	// the frame (threadshttp.TurnMessagesResult.Prompt), nil with MessagesWhy.
	Messages    []*jsonx.Object
	MessagesWhy string
	// Activity: the history section's activityRecorder (borrowed).
	Activity any
	// Ephemeral: the ephemeral context prepareTurn folded into the send
	// ("" none), borrowed from Node's history section: the personal
	// agent's role text, a background run's completions, a resumable
	// harness notice (Node's process state). Messages carry it too.
	Ephemeral string
	// Sections: which section routes Node's process has (its
	// ALMA_GO_TURN_*_URL): a section without one is not in Node's frame.
	Sections map[string]bool
	// Multi-bot overrides for the prompt section (empty for default Alma).
	SoulPath          string
	MemoryDir         string
	BotIdentityPrompt string
}

// Body is one section's body, or why Go did not build it. Absent: Node's
// frame has no such section (the section's route is off, or the send has
// nothing for it).
type Body struct {
	Value  any // a section's JSON value (an object, a list, true)
	Absent bool
	Why    string
}

// PromptBodies builds group 1's bodies for an entered send.
func PromptBodies(e EnteredSend, in BodyInputs) map[string]Body {
	out := map[string]Body{}
	section := func(k string, build func() Body) {
		if !in.Sections[k] {
			out[k] = Body{Absent: true}
			return
		}
		out[k] = build()
	}
	section("prompt", func() Body {
		switch {
		case in.PromptWhy != "":
			return Body{Why: in.PromptWhy}
		case in.Windows && in.WinShell == nil:
			return Body{Why: orWhy(in.WinShellWhy, "the shell fact on Windows")}
		case in.Workspace == nil:
			return Body{Why: "no workspace read"}
		case in.Workspace.Why != "":
			return Body{Why: "workspace: " + in.Workspace.Why}
		}
		b := jsonx.NewObject()
		b.Set("threadId", in.ThreadID)
		path, host := "", ""
		if in.Workspace.Path != nil {
			path = *in.Workspace.Path
		}
		if in.Workspace.HostID != nil {
			host = *in.Workspace.HostID
		}
		b.Set("workspacePath", path)
		b.Set("workspaceHostId", host)
		b.Set("nowMs", in.NowMs)
		b.Set("crewCatalog", in.CrewCatalog)
		if in.Windows {
			b.Set("shell", in.WinShell)
		} else {
			b.Set("shell", nil)
		}
		b.Set("headless", in.Headless)
		b.Set("acp", in.ACP)
		if in.Isolated {
			b.Set("isolated", true)
		}
		if in.PlainChat {
			b.Set("plainChat", true)
		}
		if in.SoulPath != "" {
			b.Set("soulPath", in.SoulPath)
		}
		if in.MemoryDir != "" {
			b.Set("memoryDir", in.MemoryDir)
		}
		if in.BotIdentityPrompt != "" {
			b.Set("botIdentityPrompt", in.BotIdentityPrompt)
		}
		return Body{Value: b}
	})
	// turnChannelGoBody: a body only for a channel source (G220: an idle
	// channel send's, threads.IdleSource).
	if ChannelSource(e.Source()) {
		b := jsonx.NewObject()
		b.Set("source", e.Source())
		out["channel"] = Body{Value: b}
	} else {
		out["channel"] = Body{Absent: true}
	}
	section("project", func() Body {
		b := jsonx.NewObject()
		b.Set("threadId", in.ThreadID)
		return Body{Value: b}
	})
	section("refs", func() Body {
		if in.Messages == nil {
			why := in.MessagesWhy
			if why == "" {
				why = "no messages"
			}
			return Body{Why: "messages: " + why}
		}
		b := jsonx.NewObject()
		b.Set("threadId", in.ThreadID)
		b.Set("messages", RefsMessages(in.Messages))
		return Body{Value: b}
	})
	providerID, modelID, ok := SplitModel(e.Model)
	if !in.Sections["history"] {
		out["history"] = Body{Absent: true}
	} else if !ok {
		out["history"] = Body{Why: "model " + e.Model}
	} else {
		h := jsonx.NewObject()
		if e.RetryOf != "" {
			h.Set("retryOfMessageId", e.RetryOf)
		} else {
			h.Set("retryOfMessageId", nil)
		}
		// opts.source ?? null (G27: an idle sourced send's).
		h.Set("source", e.SourceValue())
		if in.Ephemeral != "" {
			h.Set("ephemeralContext", in.Ephemeral)
		} else {
			h.Set("ephemeralContext", nil)
		}
		h.Set("quickChat", e.QuickChat) // opts.fromQuickChat === true (G27 slice 4: the idle driver's)
		h.Set("activityRecorder", in.Activity)
		h.Set("providerId", providerID)
		h.Set("modelId", modelID)
		h.Set("model", e.Model)
		h.Set("reasoningEffort", e.Effort)
		h.Set("userMessage", !e.NoUser)
		h.Set("fastMode", FastChoice(e.FastMode)) // G410: turn.opts.fastMode
		out["history"] = Body{Value: h}
	}
	return out
}

// RefsMessages is turnRefsGoBody's slim of the messages: each message's
// role and its text parts as {type, text} (parts null when not an array).
func RefsMessages(msgs []*jsonx.Object) []any {
	slim := make([]any, 0, len(msgs))
	for _, m := range msgs {
		o := jsonx.NewObject()
		if r, ok := m.Get("role"); ok {
			o.Set("role", r)
		}
		parts, isList := m.Val("parts").([]any)
		if !isList {
			o.Set("parts", nil)
			slim = append(slim, o)
			continue
		}
		texts := []any{}
		for _, p := range parts {
			po, ok := jsonx.AsObject(p)
			if !ok || po.Val("type") != "text" {
				continue
			}
			t := jsonx.NewObject()
			t.Set("type", "text")
			if v, ok := po.Get("text"); ok {
				t.Set("text", v)
			}
			texts = append(texts, t)
		}
		o.Set("parts", texts)
		slim = append(slim, o)
	}
	return slim
}

// CompareBody compares Go's body for a section with Node's (nil: the frame
// has none) and logs the outcome. It returns the outcome.
func CompareBody(threadID, section string, b Body, node any) Outcome {
	o := Outcome{Part: "body " + section}
	switch {
	case b.Why != "":
		o.Why = b.Why
	case b.Absent && node == nil:
		return o // neither has the section: nothing to say
	case b.Absent:
		o.Diff = "Node's frame has the section, Go's would not"
	case node == nil:
		o.Diff = "Go's frame would have the section, Node's does not"
	default:
		g, n := jsonx.Marshal(b.Value), jsonx.Marshal(node)
		if string(g) == string(n) {
			o.Agrees = true
		} else {
			o.Diff = firstDiff(g, n)
		}
	}
	o.log(threadID)
	return o
}
