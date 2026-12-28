package acp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
)

func TestDisconnectRejectsRegistrationWhileDraining(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, w := io.Pipe()
		c := NewConnection(r, &bytes.Buffer{}, nil, nil)
		drain := make(chan rpcResult)
		c.mu.Lock()
		c.pending[0] = drain
		c.mu.Unlock()
		ctx, cancel := context.WithCancel(context.Background())
		defer func() { cancel(); <-drain; <-c.Done() }()
		_ = w.Close()
		<-c.ctx.Done()
		got := make(chan error, 1)
		go func() { _, err := c.SendRequest(ctx, "session/prompt", nil); got <- err }()
		synctest.Wait()
		select {
		case err := <-got:
			if !errors.Is(err, ErrConnectionClosed) {
				t.Fatalf("got %v, want closed connection", err)
			}
		default:
			t.Fatal("new request is stuck after the reader detached its pending requests")
		}
	})
}
