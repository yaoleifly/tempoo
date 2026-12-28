package herdr

import (
	"context"
	"errors"
	"fmt"
)

// ErrQueueTaken: the agent took the queued messages in before they could be
// taken back.
var ErrQueueTaken = errors.New("the agent has taken the message in already")

// TakenQueue is what an agent gave back out of its queue: the words of the
// messages, and the files sent with them, by their paths on its computer.
type TakenQueue struct {
	Text  string
	Files []string
}

// TakeQueued has the pane's agent give back the messages that wait in its
// queue.
func (b *ChatBackend) TakeQueued(ctx context.Context, paneID string) (TakenQueue, error) {
	r, err := b.Post(ctx, "/api/herdr/queue/take", map[string]string{"pane_id": paneID})
	if err != nil {
		return TakenQueue{}, err
	}
	m := chatJmap(r.JSON)
	if e := chatJmap(m["error"]); e != nil {
		if e["code"] == "queue_empty" {
			return TakenQueue{}, ErrQueueTaken
		}
		if msg, _ := e["message"].(string); msg != "" {
			return TakenQueue{}, errors.New(msg)
		}
	}
	text, ok := m["text"].(string)
	if !r.OK || !ok {
		return TakenQueue{}, fmt.Errorf("The computer answered with HTTP %d.", r.Status)
	}
	back := TakenQueue{Text: text}
	files, _ := m["attachments"].([]any)
	for _, f := range files {
		if p, _ := f.(string); p != "" {
			back.Files = append(back.Files, p)
		}
	}
	return back, nil
}
