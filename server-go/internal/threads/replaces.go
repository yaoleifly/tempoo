package threads

import (
	"bytes"
	"encoding/json"
	"sync"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// A retry's new reply is written seconds after its turn began, when the model
// starts to answer; until then the thread's messages still hold the old one.
// So the event that says the turn began names it (replacesMessageId), and a
// client that connects in between is told by its snapshot (replacing: thread
// id -> message id). Every client takes that reply off the screen, whichever
// of them the retry was pressed on (postmortem/803).

// replaceLog is the reply each running retry is to replace, by thread.
type replaceLog struct {
	mu sync.Mutex
	m  map[string]string
}

// onThreadEvent follows thread_generating. A turn says it more than once, and
// not each time what it replaces: only its end ends that.
func (l *replaceLog) onThreadEvent(typ string, data *jsonx.Object) {
	if typ != "thread_generating" || data == nil {
		return
	}
	id, _ := data.Val("id").(string)
	msg, _ := data.Val("replacesMessageId").(string)
	on, _ := data.Val("isGenerating").(bool)
	l.set(id, msg, on)
}

func (l *replaceLog) set(threadID, messageID string, on bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case !on:
		delete(l.m, threadID)
	case messageID != "" && threadID != "":
		if l.m == nil {
			l.m = map[string]string{}
		}
		l.m[threadID] = messageID
	}
}

var generatingPrefix = []byte(`{"type":"thread_generating"`)

// onFrame is onThreadEvent for a broadcast that came over Node's bridge.
func (l *replaceLog) onFrame(frame []byte) {
	if !bytes.HasPrefix(frame, generatingPrefix) {
		return
	}
	var f struct {
		Data struct {
			ID       string `json:"id"`
			On       bool   `json:"isGenerating"`
			Replaces string `json:"replacesMessageId"`
		} `json:"data"`
	}
	if json.Unmarshal(frame, &f) == nil {
		l.set(f.Data.ID, f.Data.Replaces, f.Data.On)
	}
}

// among is what the threads ids replace, in their order; nil for nothing.
func (l *replaceLog) among(ids []string) *jsonx.Object {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out *jsonx.Object
	for _, id := range ids {
		if msg := l.m[id]; msg != "" {
			if out == nil {
				out = jsonx.NewObject()
			}
			out.Set(id, msg)
		}
	}
	return out
}

// withReplaces adds it to a snapshot frame built with Node awake, after the
// frame was compared with Node's own and the hidden threads left it.
func (s *Service) withReplaces(frame []byte) []byte {
	s.replaces.mu.Lock()
	none := len(s.replaces.m) == 0
	s.replaces.mu.Unlock()
	if none || !bytes.HasPrefix(frame, []byte(`{"type":"generating_snapshot"`)) {
		return frame
	}
	v, err := jsonx.Parse(frame)
	if err != nil {
		return frame
	}
	out, ok := jsonx.AsObject(v)
	if !ok {
		return frame
	}
	data, ok := jsonx.AsObject(out.Val("data"))
	if !ok {
		return frame
	}
	arr, _ := data.Val("ids").([]any)
	ids := make([]string, 0, len(arr))
	for _, x := range arr {
		if id, ok := x.(string); ok {
			ids = append(ids, id)
		}
	}
	r := s.replaces.among(ids)
	if r == nil {
		return frame
	}
	data.Set("replacing", r)
	return jsonx.Marshal(out)
}
