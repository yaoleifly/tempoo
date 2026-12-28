package mobilerelay

// What the relay in use can do beyond carrying the phone (Discord:
// ianjoyce_). A self-hosted relay has neither push keys nor TURN unless its
// owner set them, and nothing said so: notifications never arrived, and the
// live screen failed on networks that need TURN.

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// pushAnswerWait: how long the relay has to say whether it can push.
const pushAnswerWait = 3 * time.Second

// relayCaps is what one relay connection has said about itself; a new
// connection asks again (its owner may have added a key and restarted it).
type relayCaps struct {
	askID    string
	askedAt  time.Time
	answered chan struct{} // closed with the first answer
	known    bool
	canPush  bool
}

// CanPush asks the relay whether it can deliver notifications: a push frame
// with none in it, which every relay answers with `unsupported` when it has
// no push key. known is false while it hasn't answered (or there is no
// connection). It is asked once per connection.
func (c *Client) CanPush(ctx context.Context) (can, known bool) {
	c.mu.Lock()
	rc := c.conn
	if c.state != "connected" || rc == nil || !rc.open.Load() {
		c.mu.Unlock()
		return false, false
	}
	if c.caps.known {
		defer c.mu.Unlock()
		return c.caps.canPush, true
	}
	if c.caps.answered == nil {
		now := time.Now()
		c.caps.askID = "can-push-" + strconv.FormatInt(now.UnixNano(), 36)
		c.caps.askedAt = now
		c.caps.answered = make(chan struct{})
		c.sendLocked(frameOf("t", "push", "id", c.caps.askID, "notifications", []any{}))
	}
	answered, left := c.caps.answered, pushAnswerWait-time.Since(c.caps.askedAt)
	c.mu.Unlock()
	if left > 0 {
		t := time.NewTimer(left)
		defer t.Stop()
		select {
		case <-answered:
		case <-t.C:
		case <-ctx.Done():
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.caps.canPush, c.caps.known
}

// notePushed reads a `pushed` frame; true when it answers CanPush's own
// question and is nobody else's.
func (c *Client) notePushed(frame *jsonx.Object) (own bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.caps.known = true
	c.caps.canPush = !jsonx.Truthy(frame.Val("unsupported"))
	if c.caps.answered != nil {
		select {
		case <-c.caps.answered:
		default:
			close(c.caps.answered)
		}
	}
	return c.caps.askID != "" && jsField(frame, "id") == c.caps.askID
}

// CanPush is the main client's.
func (rt *Runtime) CanPush(ctx context.Context) (can, known bool) {
	rt.mu.Lock()
	c := rt.main
	rt.mu.Unlock()
	if c == nil {
		return false, false
	}
	return c.CanPush(ctx)
}

// probePush is the probe's push row: nil without a connection to ask on.
func probePush(ctx context.Context, rt *Runtime) *jsonx.Object {
	if rt.Status().State != "connected" {
		return nil
	}
	out := jsonx.NewObject()
	can, known := rt.CanPush(ctx)
	if !known {
		out.Set("error", "the relay did not answer in 3s")
		return out
	}
	out.Set("ok", can)
	return out
}

// probeTurn asks the relay for TURN credentials, as the live screen does:
// ok true with some, ok false without TURN set up, an error otherwise.
func probeTurn(ctx context.Context, hc *http.Client, serverURL, key string) *jsonx.Object {
	out := jsonx.NewObject()
	target, err := relayEndpoint(serverURL, "/turn")
	if err != nil {
		out.Set("error", err.Error())
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, probeHealthzTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, http.NoBody)
	if err != nil {
		out.Set("error", err.Error())
		return out
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if hc == nil {
		hc = http.DefaultClient
	}
	res, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			err = errors.New("no answer in 10s")
		}
		out.Set("error", err.Error())
		return out
	}
	_ = res.Body.Close()
	switch {
	case res.StatusCode >= 200 && res.StatusCode < 300:
		out.Set("ok", true)
	case res.StatusCode == http.StatusNotFound:
		out.Set("ok", false)
	default:
		out.Set("error", "HTTP "+res.Status)
	}
	return out
}
