package acp

import (
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"
)

func TestSendRequestDuringDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, w := io.Pipe()
		c := NewConnection(r, io.Discard, nil, nil)
		// Hold the reader in its drain loop after it has taken the pending
		// map. A request added to the replacement map can never get a reply.
		draining := make(chan rpcResult)
		c.mu.Lock()
		c.pending[-1] = draining
		c.mu.Unlock()
		w.Close()
		synctest.Wait()

		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, err := c.SendRequest(ctx, MethodSessionPrompt, nil)
		if !errors.Is(err, ErrConnectionClosed) {
			t.Errorf("request during disconnect: got %v, want ErrConnectionClosed", err)
		}
		if result := <-draining; !errors.Is(result.err, ErrConnectionClosed) {
			t.Errorf("pending request: %v", result.err)
		}
		<-c.Done()
	})
}
