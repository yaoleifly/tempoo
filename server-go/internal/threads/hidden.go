package threads

// The frames of a thread no client shows (HiddenThread: a bot room member's
// lane). The server itself hears every one of them (OnBroadcast: the bots'
// orchestrator waits for a lane's generation_completed; the turn-end
// bookkeeping), so they are dropped after it, where the frame would go out
// to the clients: localBroadcast while Node is idle, onUpstream while it is
// awake, and the ids of both generating snapshots.
//
// A client used to get them all, and a phone put the lane in its list on the
// first thread_updated (postmortem 450).

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// hiddenThread reports whether a frame about these ids stays in the server.
// thread_deleted goes out: a client that got hold of a lane before drops it.
func (s *Service) hiddenThread(typ string, ids ...string) bool {
	if s.HiddenThread == nil || typ == "thread_deleted" {
		return false
	}
	for _, id := range ids {
		if id != "" && s.HiddenThread(id) {
			return true
		}
	}
	return false
}

// hiddenFrame is hiddenThread for a frame as Node wrote it. It reads the
// frame only up to its thread's id, which every writer puts first: a
// streaming reply's frames carry whole messages behind it.
func (s *Service) hiddenFrame(msg []byte) bool {
	if s.HiddenThread == nil {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(msg))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return false
	}
	typ, skip := "", json.RawMessage(nil)
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return false
		}
		switch k {
		case "type":
			if dec.Decode(&typ) != nil {
				return false
			}
		case "data":
			t, err := dec.Token()
			if err != nil || t != json.Delim('{') {
				return false // no object: no thread
			}
			for dec.More() {
				k, err := dec.Token()
				if err != nil {
					return false
				}
				if k != "id" && k != "threadId" {
					if dec.Decode(&skip) != nil {
						return false
					}
					continue
				}
				var v any
				if dec.Decode(&v) != nil {
					return false
				}
				id, _ := v.(string)
				if s.hiddenThread(typ, id) {
					return true
				}
				if k == "threadId" {
					return false // the thread is known: the rest is content
				}
			}
			return false
		default:
			if dec.Decode(&skip) != nil {
				return false
			}
		}
	}
	return false
}

// shownIDs is ids without the hidden threads'.
func (s *Service) shownIDs(ids []string) []string {
	if s.HiddenThread == nil {
		return ids
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !s.HiddenThread(id) {
			out = append(out, id)
		}
	}
	return out
}

// shownSnapshot is a generating_snapshot frame without the hidden threads:
// the frame itself when it names none.
func (s *Service) shownSnapshot(frame []byte) []byte {
	if s.HiddenThread == nil || !bytes.HasPrefix(frame, []byte(`{"type":"generating_snapshot"`)) {
		return frame
	}
	v, err := jsonx.Parse(frame)
	if err != nil {
		return frame
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return frame
	}
	data, ok := jsonx.AsObject(o.Val("data"))
	if !ok {
		return frame
	}
	changed := false
	for _, k := range []string{"ids", "compacting", "subagents"} {
		arr, ok := data.Val(k).([]any)
		if !ok {
			continue
		}
		out := make([]any, 0, len(arr))
		for _, x := range arr {
			if id, ok := x.(string); ok && s.HiddenThread(id) {
				continue
			}
			out = append(out, x)
		}
		if len(out) != len(arr) {
			changed = true
			data.Set(k, out)
		}
	}
	if !changed {
		return frame
	}
	return jsonx.Marshal(o)
}

// unlisted reports a frame that is the row of a chat the clients open but do
// not list (UnlistedThread). Each of them puts a row it is sent into its
// list, phones that know nothing of such chats among them.
func (s *Service) unlisted(typ, id string) bool {
	return (typ == "thread_created" || typ == "thread_updated") && id != "" && s.UnlistedThread != nil && s.UnlistedThread(id)
}

// sendUnlisted tells the clients of an unlisted chat's change without its
// row: whoever has it open reads it again, as after thread_updated (an
// edit, a version switch); the others do nothing.
func (s *Service) sendUnlisted(typ, id string) {
	if typ != "thread_updated" {
		return
	}
	data := jsonx.NewObject()
	data.Set("threadId", id)
	frame := jsonx.NewObject()
	frame.Set("type", "thread_messages_reloaded")
	frame.Set("data", data)
	frame.Set("timestamp", time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
	s.Channel.Broadcast(jsonx.Marshal(frame), nil)
}

// rowFrame is the type and thread of a frame that is a thread's row, as Node
// wrote it; "" for any other.
func rowFrame(msg []byte) (typ, id string) {
	if !bytes.HasPrefix(msg, []byte(`{"type":"thread_created"`)) && !bytes.HasPrefix(msg, []byte(`{"type":"thread_updated"`)) {
		return "", ""
	}
	var f struct {
		Type string `json:"type"`
		Data struct {
			ID any `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(msg, &f) != nil {
		return "", ""
	}
	id, _ = f.Data.ID.(string)
	return f.Type, id
}
