package api

import "encoding/json"

// DeltaEvent is the data of a message_delta event, or of a
// subagent_message_delta one, which names its message in Context.
type DeltaEvent struct {
	MessageID string             `json:"messageId"`
	ThreadID  string             `json:"threadId"`
	Deltas    []Delta            `json:"deltas"`
	Context   MsgSubagentContext `json:"context"`
}

// Read decodes the data of the events that carry messages or parts of them
// ahead, on the goroutine that took the event from the socket, so that
// applying it only looks at what was read: one with a megabyte of tool
// output held the UI thread for 20 ms (#581). Other events stay as they are.
func (e *Event) Read() {
	switch e.Type {
	case "message_delta", "subagent_message_delta":
		if d, err := DecodeDeltaEvent(e.Data); err == nil {
			e.delta = &d
		}
	case "message_added", "message_updated":
		var m Message
		if json.Unmarshal(e.Data, &m) == nil {
			e.message = &m
		}
	}
}

// Message is the data of a message_added or message_updated event.
func (e Event) Message() (Message, error) {
	if e.message != nil {
		return *e.message, nil
	}
	var m Message
	err := json.Unmarshal(e.Data, &m)
	return m, err
}

// Delta is the data of a message_delta or subagent_message_delta event.
func (e Event) Delta() (DeltaEvent, error) {
	if e.delta != nil {
		return *e.delta, nil
	}
	return DecodeDeltaEvent(e.Data)
}

// DecodeDeltaEvent reads the data of a message_delta event. A reply streams
// one every few milliseconds, and one can carry a whole tool output: Go's
// decoder goes over every byte of it two to three times a level, five levels
// deep. This finds the members in one pass and points outputs and inputs
// into data. data must be JSON json.Unmarshal took (Event.Data is).
func DecodeDeltaEvent(data []byte) (DeltaEvent, error) {
	if ev, ok := scanDeltaEvent(data); ok {
		return ev, nil
	}
	var ev DeltaEvent
	err := json.Unmarshal(data, &ev)
	return ev, err
}

var (
	deltaEventNames = []string{"messageId", "threadId", "deltas", "context"}
	deltaNames      = []string{"type", "messageId", "threadId", "streamEpoch", "seq", "partIndex", "partType", "text", "part",
		"toolCallId", "updates", "inputKey", "output", "state", "errorText", "input", "parentToolCallId", "asyncAgentLaunched",
		"stream", "metadata"}
)

func scanDeltaEvent(data []byte) (ev DeltaEvent, ok bool) {
	var buf [8]jsonMember
	ms, ok := jsonMembers(data, buf[:0])
	if !ok {
		return ev, false
	}
	for _, m := range ms {
		v := data[m.v0:m.v1:m.v1]
		switch m.name {
		case "messageId":
			ok = scanString(v, &ev.MessageID)
		case "threadId":
			ok = scanString(v, &ev.ThreadID)
		case "deltas":
			ok = scanDeltas(v, &ev.Deltas)
		case "context":
			ok = json.Unmarshal(v, &ev.Context) == nil
		default:
			ok = !foldsInto(m.name, deltaEventNames)
		}
		if !ok {
			return DeltaEvent{}, false
		}
	}
	return ev, true
}

func scanDeltas(b []byte, to *[]Delta) bool {
	if len(b) == 0 || b[0] != '[' {
		return false
	}
	ds := []Delta{}
	i := partSkipWS(b, 1)
	for i < len(b) && b[i] != ']' {
		if b[i] == ',' {
			i = partSkipWS(b, i+1)
		}
		end := partSkipValue(b, i)
		if end < 0 {
			return false
		}
		ds = append(ds, Delta{})
		if !scanDelta(b[i:end:end], &ds[len(ds)-1]) {
			return false
		}
		i = partSkipWS(b, end)
	}
	*to = ds
	return i < len(b)
}

func scanDelta(b []byte, d *Delta) bool {
	var buf [24]jsonMember
	ms, ok := jsonMembers(b, buf[:0])
	if !ok {
		return false
	}
	for _, m := range ms {
		v := b[m.v0:m.v1:m.v1]
		switch m.name {
		case "type":
			ok = scanString(v, &d.Type)
		case "messageId":
			ok = scanString(v, &d.MessageID)
		case "threadId":
			ok = scanString(v, &d.ThreadID)
		case "streamEpoch":
			ok = scanString(v, &d.StreamEpoch)
		case "partType":
			ok = scanString(v, &d.PartType)
		case "text":
			ok = scanString(v, &d.Text)
		case "toolCallId":
			ok = scanString(v, &d.ToolCallID)
		case "inputKey":
			ok = scanString(v, &d.InputKey)
		case "state":
			ok = scanString(v, &d.State)
		case "errorText":
			ok = scanString(v, &d.ErrorText)
		case "parentToolCallId":
			ok = scanString(v, &d.ParentToolCallID)
		case "output":
			d.Output = json.RawMessage(v)
		case "input":
			d.Input = json.RawMessage(v)
		case "partIndex":
			d.HasPartIndex = string(v) != "null"
			ok = json.Unmarshal(v, &d.PartIndex) == nil
		case "seq":
			ok = json.Unmarshal(v, &d.Seq) == nil
		case "part":
			ok = json.Unmarshal(v, &d.Part) == nil
		case "updates":
			ok = json.Unmarshal(v, &d.Updates) == nil
		case "asyncAgentLaunched":
			ok = json.Unmarshal(v, &d.AsyncAgentLaunched) == nil
		case "stream":
			ok = json.Unmarshal(v, &d.Stream) == nil
		case "metadata":
			ok = json.Unmarshal(v, &d.Metadata) == nil
		default:
			ok = !foldsInto(m.name, deltaNames)
		}
		if !ok {
			return false
		}
	}
	return true
}

func scanString(v []byte, to *string) bool {
	if len(v) >= 2 && v[0] == '"' {
		if s := v[1 : len(v)-1]; plainJSONBytes(s) {
			*to = string(s)
			return true
		}
	}
	return json.Unmarshal(v, to) == nil
}

func plainJSONBytes(s []byte) bool {
	for _, c := range s {
		if c < 0x20 || c == '\\' || c >= 0x80 {
			return false
		}
	}
	return true
}
