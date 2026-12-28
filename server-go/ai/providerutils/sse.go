package providerutils

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"iter"
	"strings"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
)

// SSEEvent is one server-sent event (eventsource-parser semantics).
type SSEEvent struct {
	Event string
	ID    string
	Data  string
}

// ParseSSE yields events from r. A read error is yielded once and ends the
// sequence.
func ParseSSE(r io.Reader) iter.Seq2[SSEEvent, error] {
	return func(yield func(SSEEvent, error) bool) {
		br := bufio.NewReaderSize(r, 64*1024)
		var data strings.Builder
		hasData := false
		ev := SSEEvent{}
		first := true
		dispatch := func() bool {
			if !hasData {
				ev = SSEEvent{ID: ev.ID}
				return true
			}
			e := SSEEvent{Event: ev.Event, ID: ev.ID, Data: data.String()}
			data.Reset()
			hasData = false
			ev = SSEEvent{ID: ev.ID}
			return yield(e, nil)
		}
		for {
			line, err := readLine(br)
			if len(line) > 0 || err == nil {
				if first {
					line = strings.TrimPrefix(line, "\uFEFF")
					first = false
				}
				if line == "" {
					if !dispatch() {
						return
					}
				} else if !strings.HasPrefix(line, ":") {
					field, value := line, ""
					if i := strings.IndexByte(line, ':'); i >= 0 {
						field, value = line[:i], line[i+1:]
						value = strings.TrimPrefix(value, " ")
					}
					switch field {
					case "data":
						if hasData {
							data.WriteByte('\n')
						}
						data.WriteString(value)
						hasData = true
					case "event":
						ev.Event = value
					case "id":
						if !strings.Contains(value, "\x00") {
							ev.ID = value
						}
					}
				}
			}
			if err != nil {
				if err != io.EOF {
					yield(SSEEvent{}, err)
				}
				// eventsource-parser drops an incomplete trailing event.
				return
			}
		}
	}
}

// readLine reads a line terminated by \n, \r\n or \r.
func readLine(br *bufio.Reader) (string, error) {
	var buf bytes.Buffer
	for {
		b, err := br.ReadByte()
		if err != nil {
			if buf.Len() > 0 {
				return buf.String(), err
			}
			return "", err
		}
		if b == '\n' {
			return buf.String(), nil
		}
		if b == '\r' {
			if nb, err := br.Peek(1); err == nil && nb[0] == '\n' {
				br.ReadByte()
			}
			return buf.String(), nil
		}
		buf.WriteByte(b)
	}
}

// JSONEvent is a parsed SSE data payload (ParseResult).
type JSONEvent[T any] struct {
	Value    T
	RawValue any   // JS-like decoded value (nil on JSON failure)
	Err      error // JSONParseError / TypeValidationError / read error
}

// ParseJSONEventStream decodes each SSE data payload as JSON into T,
// skipping "[DONE]" (parseJsonEventStream).
func ParseJSONEventStream[T any](r io.Reader) iter.Seq[JSONEvent[T]] {
	return func(yield func(JSONEvent[T]) bool) {
		for ev, err := range ParseSSE(r) {
			if err != nil {
				var zero T
				yield(JSONEvent[T]{Value: zero, Err: err})
				return
			}
			if ev.Data == "[DONE]" {
				continue
			}
			if !yield(ParseJSONEvent[T](ev.Data)) {
				return
			}
		}
	}
}

// ParseJSONEvent decodes one JSON payload.
func ParseJSONEvent[T any](data string) JSONEvent[T] {
	var out JSONEvent[T]
	raw, err := jsjson.DecodeString(data)
	if err != nil {
		out.Err = &provider.JSONParseError{Text: data, Cause: err}
		return out
	}
	out.RawValue = raw
	if err := json.Unmarshal([]byte(data), &out.Value); err != nil {
		out.Err = &provider.TypeValidationError{Value: raw, Cause: err}
	}
	return out
}

// IsParsableJSON reports whether s is valid JSON.
func IsParsableJSON(s string) bool {
	_, err := jsjson.DecodeString(s)
	return err == nil
}
