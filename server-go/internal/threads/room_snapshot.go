package threads

import (
	"bytes"
	"slices"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// addLiveRooms is ids, then the bot rooms at work that it lacks. A client
// puts the snapshot in place of all it knew, so a room left out of it looks
// idle until its next thread_generating, which comes only when another
// member takes the lead or the round ends (postmortem 539).
func (s *Service) addLiveRooms(ids []string) []string {
	if s.LiveRooms == nil {
		return ids
	}
	for _, id := range s.LiveRooms() {
		if !slices.Contains(ids, id) {
			ids = append(slices.Clip(ids), id)
		}
	}
	return ids
}

// withLiveRooms does the same for a snapshot frame built with Node awake
// (snapshotFrame), after it was compared with Node's own.
func (s *Service) withLiveRooms(frame []byte) []byte {
	if s.LiveRooms == nil || !bytes.HasPrefix(frame, []byte(`{"type":"generating_snapshot"`)) {
		return frame
	}
	rooms := s.LiveRooms()
	if len(rooms) == 0 {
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
	ids, ok := mergeSnapshotIDs(data.Val("ids"), rooms)
	if !ok {
		return frame
	}
	data.Set("ids", ids)
	return jsonx.Marshal(out)
}
