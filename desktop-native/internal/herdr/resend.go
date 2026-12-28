package herdr

// Retry and Edit on a sent message, as Alma's own chat has them: the
// conversation goes back to before the message (Rewind, conversation
// only: the code stays as it is), and the message, as it was or as
// changed, goes to the agent again once it is back.

import (
	"context"
	"errors"
	"strings"
	"time"
)

// RewindError is a host's rewind refusal: its code, and the sentence for it.
type RewindError struct{ Code, Msg string }

func (e *RewindError) Error() string { return e.Msg }

// RewindBusy tells the refusal of a rewind while the agent works.
func RewindBusy(err error) bool {
	var re *RewindError
	return errors.As(err, &re) && re.Code == "agent_busy"
}

// AgentNotReady tells agent.prompt's answer from an agent still starting.
func AgentNotReady(err error) bool {
	var ae *ChatAgentError
	if !errors.As(err, &ae) {
		return false
	}
	return ae.Code == "agent_not_ready" || (ae.Code == "unavailable" || ae.Code == "") && strings.Contains(ae.Msg, "still starting")
}

// ResendWait is how long a resend waits for a stopped agent to settle,
// and for the reopened one to take a message.
var ResendWait = 15 * time.Second

// StopLooks is when, after an Esc, StopTurn looks whether the agent is
// still at work.
var StopLooks = []time.Duration{2500 * time.Millisecond, 2500 * time.Millisecond}

// StopTurn stops the agent's turn (Esc). The first Esc may go to something
// else on the screen (an open menu, vim's insert mode), so an agent whose
// screen still shows it at work gets it again. The error is the first
// one's: it never reached the computer.
func (b *ChatBackend) StopTurn(ctx context.Context, paneID string) error {
	if err := b.SendKeys(ctx, paneID, "esc"); err != nil {
		return err
	}
	for _, d := range StopLooks {
		if !resendSleep(ctx, d) {
			return nil
		}
		screen, err := b.Screen(ctx, paneID, false)
		if err != nil {
			return nil
		}
		if l := AgentStatusLineOf(screen); l == nil || !l.Live {
			return nil
		}
		_ = b.SendKeys(ctx, paneID, "esc")
	}
	return nil
}

// StopForSend's pace: how long it waits for the turn to end, how often it
// looks, and how long an Esc gets before it is pressed again.
var (
	StopSendWait  = 10 * time.Second
	StopSendLook  = 250 * time.Millisecond
	StopSendAgain = 2500 * time.Millisecond
)

// StopForSend stops the agent's turn (Esc) and returns once it has ended,
// so a message sent next starts a turn of its own instead of landing in
// the one that is still winding down. A fixed 300 ms was the wait before:
// an agent in the middle of a command takes longer (yetone/alma#393).
//
// An agent whose screen showed it at work has stopped when the screen no
// longer does, twice running: the host may not hear of a stop. One whose
// screen can't be read has stopped when the host says so. After
// StopSendWait the message goes anyway, and the agent queues it.
func (b *ChatBackend) StopForSend(ctx context.Context, paneID string) error {
	live := func() (bool, error) {
		screen, err := b.Screen(ctx, paneID, false)
		if err != nil {
			return false, err
		}
		l := AgentStatusLineOf(screen)
		return l != nil && l.Live, nil
	}
	seen, _ := live()
	if err := b.SendKeys(ctx, paneID, "esc"); err != nil {
		return err
	}
	pressed, escs, quiet := time.Now(), 1, 0
	for deadline := pressed.Add(StopSendWait); time.Now().Before(deadline); {
		if !resendSleep(ctx, StopSendLook) {
			return ctx.Err()
		}
		on, err := live()
		if err != nil {
			return nil // the send itself says what is wrong
		}
		if on {
			seen, quiet = true, 0
			if escs < 3 && time.Since(pressed) >= StopSendAgain {
				// The Esc went to a menu or vim's insert mode, as in StopTurn.
				_ = b.SendKeys(ctx, paneID, "esc")
				pressed, escs = time.Now(), escs+1
			}
			continue
		}
		if quiet++; seen && quiet >= 2 {
			return nil
		}
		if s := b.paneStatus(ctx, paneID); s != "" && s != "working" {
			return nil
		}
	}
	return nil
}

// paneStatus is the host's word on the pane's agent, "" when it has none.
func (b *ChatBackend) paneStatus(ctx context.Context, paneID string) string {
	res, err := b.RPC(ctx, "pane.get", map[string]any{"pane_id": paneID})
	if err != nil {
		return ""
	}
	s, _ := chatJmap(chatJmap(res)["pane"])["agent_status"].(string)
	return s
}

// RewindForResend rewinds the conversation to before messageID. With
// stop, the agent is working: Esc stops it first, and the rewind is asked
// again while the host still sees it working.
func (b *ChatBackend) RewindForResend(ctx context.Context, paneID, messageID string, stop bool) (RewindResult, error) {
	if stop {
		_ = b.SendKeys(ctx, paneID, "esc")
	}
	deadline := time.Now().Add(ResendWait)
	for {
		res, err := b.Rewind(ctx, paneID, messageID, RewindConversation)
		if err == nil || !RewindBusy(err) || time.Now().After(deadline) {
			return res, err
		}
		if !resendSleep(ctx, 500*time.Millisecond) {
			return res, err
		}
	}
}

// PromptWhenReady is Prompt to an agent just reopened: asked again while
// it isn't ready to take one yet.
func (b *ChatBackend) PromptWhenReady(ctx context.Context, paneID, text string) error {
	deadline := time.Now().Add(ResendWait)
	for {
		err := b.Prompt(ctx, paneID, text)
		if err == nil || !AgentNotReady(err) || time.Now().After(deadline) {
			return err
		}
		if !resendSleep(ctx, 500*time.Millisecond) {
			return err
		}
	}
}

func resendSleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
