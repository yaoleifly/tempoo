package herdr

// Rewind: Claude Code's /rewind, for every agent a chat can run. The host
// (electron/herdr/rewind.ts, checkpoints.ts) puts the conversation back to
// before one of the user's messages (a new session cut there), the code
// back to how it stood then (a snapshot of the worktree), or both; the
// message comes back for the composer.

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Rewind modes, as the host names them.
const (
	RewindBoth         = "both"
	RewindConversation = "conversation"
	RewindCode         = "code"
)

// RewindPoint is a message a chat can be rewound to before.
type RewindPoint struct {
	ID   string
	Text string
	Time time.Time
	// Modes: what it can be rewound by, best first; none, it can't be.
	Modes []string
}

// Can tells whether mode is one of the point's.
func (p RewindPoint) Can(mode string) bool {
	for _, m := range p.Modes {
		if m == mode {
			return true
		}
	}
	return false
}

// RewindInfo is GET /api/herdr/rewind/points.
type RewindInfo struct {
	Supported bool
	// Reason, when not: remote, unsupported_agent, transcript_not_found…
	Reason string
	Points []RewindPoint
}

// RewindChanges is what putting the code back would change.
type RewindChanges struct {
	Files, Insertions, Deletions int
	Paths                        []string
}

// RewindResult is a rewind done.
type RewindResult struct {
	Text  string
	Files int
	// Session is the one the agent goes on in, "" when it kept its own.
	Session string
}

// ErrRewindOld: the computer's Alma has no rewind yet.
var ErrRewindOld = errors.New("Update Alma on that computer to rewind its chats.")

// RewindPoints asks what the pane's chat can be rewound to.
func (b *ChatBackend) RewindPoints(ctx context.Context, paneID string) (RewindInfo, error) {
	r, err := b.Get(ctx, "/api/herdr/rewind/points?pane="+chatEncodeURI(paneID))
	if err != nil {
		return RewindInfo{}, err
	}
	if r.Status == 404 {
		return RewindInfo{}, ErrRewindOld
	}
	if !r.OK {
		return RewindInfo{}, fmt.Errorf("The computer answered with HTTP %d.", r.Status)
	}
	return ParseRewindInfo(r.JSON), nil
}

// ParseRewindInfo reads the points answer.
func ParseRewindInfo(v any) RewindInfo {
	m := chatJmap(v)
	info := RewindInfo{}
	info.Supported, _ = m["supported"].(bool)
	info.Reason, _ = m["reason"].(string)
	list, _ := m["points"].([]any)
	for _, x := range list {
		pm := chatJmap(x)
		if pm == nil {
			continue
		}
		pt := RewindPoint{}
		pt.ID, _ = pm["id"].(string)
		pt.Text, _ = pm["text"].(string)
		if s, ok := pm["time"].(string); ok {
			pt.Time, _ = time.Parse(time.RFC3339Nano, s)
		}
		modes, _ := pm["modes"].([]any)
		for _, md := range modes {
			if s, ok := md.(string); ok {
				pt.Modes = append(pt.Modes, s)
			}
		}
		if pt.ID != "" {
			info.Points = append(info.Points, pt)
		}
	}
	return info
}

// RewindPreview is what putting the code back to before messageID would
// change now; nil when there's no snapshot from then.
func (b *ChatBackend) RewindPreview(ctx context.Context, paneID, messageID string) (*RewindChanges, error) {
	r, err := b.Get(ctx, "/api/herdr/rewind/preview?pane="+chatEncodeURI(paneID)+"&message="+chatEncodeURI(messageID))
	if err != nil {
		return nil, err
	}
	if !r.OK {
		return nil, fmt.Errorf("The computer answered with HTTP %d.", r.Status)
	}
	return parseRewindChanges(chatJmap(r.JSON)["changes"]), nil
}

func parseRewindChanges(v any) *RewindChanges {
	m := chatJmap(v)
	if m == nil {
		return nil
	}
	num := func(k string) int { f, _ := m[k].(float64); return int(f) }
	c := &RewindChanges{Files: num("files"), Insertions: num("insertions"), Deletions: num("deletions")}
	list, _ := m["paths"].([]any)
	for _, x := range list {
		if s, ok := x.(string); ok {
			c.Paths = append(c.Paths, s)
		}
	}
	return c
}

// Rewind rewinds the pane's chat to before messageID by mode.
func (b *ChatBackend) Rewind(ctx context.Context, paneID, messageID, mode string) (RewindResult, error) {
	r, err := b.Post(ctx, "/api/herdr/rewind", map[string]string{"pane_id": paneID, "message_id": messageID, "mode": mode})
	if err != nil {
		return RewindResult{}, err
	}
	if r.Status == 404 {
		return RewindResult{}, ErrRewindOld
	}
	m := chatJmap(r.JSON)
	if e := chatJmap(m["error"]); e != nil {
		code, _ := e["code"].(string)
		msg, _ := e["message"].(string)
		return RewindResult{}, &RewindError{Code: code, Msg: RewindErrorMessage(code, msg)}
	}
	if !r.OK {
		return RewindResult{}, fmt.Errorf("The computer answered with HTTP %d.", r.Status)
	}
	out := RewindResult{}
	out.Text, _ = m["text"].(string)
	out.Session, _ = m["session_id"].(string)
	if f, ok := m["files"].(float64); ok {
		out.Files = int(f)
	}
	return out, nil
}

// RewindErrorMessage is a host's rewind error, as a sentence.
func RewindErrorMessage(code, detail string) string {
	switch code {
	case "agent_busy":
		return "The agent is working. Stop it, then rewind."
	case "no_checkpoint":
		return "There's no snapshot of the code from then."
	case "message_not_found":
		return "That message isn't in the chat any more."
	case "unsupported_agent":
		return "This agent's chats can't be rewound."
	case "unsupported":
		if detail != "" {
			return capitalize(detail) + "."
		}
		return "This chat can't be rewound."
	case "herdr_unavailable":
		return "Couldn't reach the agent's terminal."
	}
	if detail != "" {
		return capitalize(detail)
	}
	return "Couldn't rewind."
}
