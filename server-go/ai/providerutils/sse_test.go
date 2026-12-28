package providerutils

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

type sseTestOutcome struct {
	event SSEEvent
	err   error
}

func collectSSETestOutcomes(r io.Reader) []sseTestOutcome {
	var got []sseTestOutcome
	for ev, err := range ParseSSE(r) {
		got = append(got, sseTestOutcome{event: ev, err: err})
	}
	return got
}

type sseTestPayload struct {
	OK bool `json:"ok"`
	N  int  `json:"n"`
}

func collectJSONTestEvents[T any](r io.Reader) []JSONEvent[T] {
	var got []JSONEvent[T]
	for ev := range ParseJSONEventStream[T](r) {
		got = append(got, ev)
	}
	return got
}

func TestParseSSEPartialReadError(t *testing.T) {
	t.Run("half line then ErrUnexpectedEOF", func(t *testing.T) {
		r := io.MultiReader(strings.NewReader("data: partial"), iotest.ErrReader(io.ErrUnexpectedEOF))
		got := collectSSETestOutcomes(r)
		if len(got) != 1 {
			t.Fatalf("got %d outcomes %+v, want 1 error matching %v", len(got), got, io.ErrUnexpectedEOF)
		}
		if !errors.Is(got[0].err, io.ErrUnexpectedEOF) {
			t.Fatalf("got err %v, want %v", got[0].err, io.ErrUnexpectedEOF)
		}
		if got[0].event != (SSEEvent{}) {
			t.Fatalf("got event %+v with error, want zero event", got[0].event)
		}
	})

	t.Run("complete event then half line then ErrUnexpectedEOF", func(t *testing.T) {
		r := io.MultiReader(
			strings.NewReader("data: {\"ok\":true}\n\ndata: partial"),
			iotest.ErrReader(io.ErrUnexpectedEOF),
		)
		got := collectSSETestOutcomes(r)
		wantFirst := SSEEvent{Data: `{"ok":true}`}
		if len(got) == 0 || got[0].err != nil || got[0].event != wantFirst {
			t.Fatalf("got outcomes %+v, want first event %+v with nil error", got, wantFirst)
		}
		if len(got) != 2 {
			t.Fatalf("got %d outcomes %+v, want first event then exactly 1 read error", len(got), got)
		}
		if !errors.Is(got[1].err, io.ErrUnexpectedEOF) {
			t.Fatalf("got err %v, want %v", got[1].err, io.ErrUnexpectedEOF)
		}
		if got[1].event != (SSEEvent{}) {
			t.Fatalf("got event %+v with error, want zero event", got[1].event)
		}
	})

	t.Run("custom sentinel error after half line", func(t *testing.T) {
		sentinel := errors.New("custom partial read failure")
		r := io.MultiReader(strings.NewReader("data: partial"), iotest.ErrReader(sentinel))
		got := collectSSETestOutcomes(r)
		if len(got) != 1 {
			t.Fatalf("got %d outcomes %+v, want 1 error matching %v", len(got), got, sentinel)
		}
		if !errors.Is(got[0].err, sentinel) {
			t.Fatalf("got err %v, want %v", got[0].err, sentinel)
		}
		if got[0].event != (SSEEvent{}) {
			t.Fatalf("got event %+v with error, want zero event", got[0].event)
		}
	})

	t.Run("control read error between complete lines", func(t *testing.T) {
		r := io.MultiReader(strings.NewReader("data: {\"ok\":true}\n"), iotest.ErrReader(io.ErrUnexpectedEOF))
		got := collectSSETestOutcomes(r)
		if len(got) != 1 {
			t.Fatalf("got %d outcomes %+v, want 1 read error", len(got), got)
		}
		if !errors.Is(got[0].err, io.ErrUnexpectedEOF) {
			t.Fatalf("got err %v, want %v", got[0].err, io.ErrUnexpectedEOF)
		}
		if got[0].event != (SSEEvent{}) {
			t.Fatalf("got event %+v with error, want zero event", got[0].event)
		}
	})
}

func TestParseSSENormalEOF(t *testing.T) {
	t.Run("complete event then clean EOF", func(t *testing.T) {
		got := collectSSETestOutcomes(strings.NewReader("data: {\"ok\":true}\n\n"))
		if len(got) != 1 {
			t.Fatalf("got %d outcomes %+v, want 1 event and no error", len(got), got)
		}
		if got[0].err != nil {
			t.Fatalf("got err %v, want nil", got[0].err)
		}
		if want := (SSEEvent{Data: `{"ok":true}`}); got[0].event != want {
			t.Fatalf("got event %+v, want %+v", got[0].event, want)
		}
	})

	t.Run("incomplete trailing event without newline at EOF", func(t *testing.T) {
		got := collectSSETestOutcomes(strings.NewReader("data: partial"))
		if len(got) != 0 {
			t.Fatalf("got %d outcomes %+v, want none", len(got), got)
		}
	})

	t.Run("incomplete trailing event without blank line at EOF", func(t *testing.T) {
		got := collectSSETestOutcomes(strings.NewReader("data: x\n"))
		if len(got) != 0 {
			t.Fatalf("got %d outcomes %+v, want none", len(got), got)
		}
	})
}

func TestParseSSEConsumerStopsEarly(t *testing.T) {
	r := strings.NewReader("data: first\n\ndata: second\n\n")
	var got []SSEEvent
	for ev, err := range ParseSSE(r) {
		if err != nil {
			t.Fatalf("got err %v, want nil", err)
		}
		got = append(got, ev)
		break
	}
	if len(got) != 1 {
		t.Fatalf("got %d events %+v, want 1", len(got), got)
	}
	if want := (SSEEvent{Data: "first"}); got[0] != want {
		t.Fatalf("got event %+v, want %+v", got[0], want)
	}
}

func TestParseJSONEventStreamPartialReadError(t *testing.T) {
	r := io.MultiReader(
		strings.NewReader("data: {\"ok\":true}\n\ndata: partial"),
		iotest.ErrReader(io.ErrUnexpectedEOF),
	)
	got := collectJSONTestEvents[sseTestPayload](r)
	if len(got) == 0 {
		t.Fatalf("got no JSON events, want first value %+v with nil error", sseTestPayload{OK: true})
	}
	if got[0].Err != nil || got[0].Value != (sseTestPayload{OK: true}) {
		t.Fatalf("first JSON event Value=%+v Err=%v, want Value=%+v Err=<nil>", got[0].Value, got[0].Err, sseTestPayload{OK: true})
	}
	if len(got) != 2 {
		t.Fatalf("got %d JSON events, want 2 (first value + one read error)", len(got))
	}
	if !errors.Is(got[1].Err, io.ErrUnexpectedEOF) {
		t.Fatalf("got Err %v, want %v", got[1].Err, io.ErrUnexpectedEOF)
	}
}

func TestParseJSONEventStreamDONE(t *testing.T) {
	t.Run("DONE between JSON events", func(t *testing.T) {
		r := strings.NewReader("data: {\"n\":1}\n\ndata: [DONE]\n\ndata: {\"n\":2}\n\n")
		got := collectJSONTestEvents[sseTestPayload](r)
		want := []sseTestPayload{{N: 1}, {N: 2}}
		if len(got) != len(want) {
			t.Fatalf("got %d JSON events, want %d", len(got), len(want))
		}
		for i := range want {
			if got[i].Err != nil || got[i].Value != want[i] {
				t.Fatalf("JSONEvent[%d] Value=%+v Err=%v, want Value=%+v Err=<nil>", i, got[i].Value, got[i].Err, want[i])
			}
		}
	})

	t.Run("DONE after JSON event", func(t *testing.T) {
		r := strings.NewReader("data: {\"n\":1}\n\ndata: [DONE]\n\n")
		got := collectJSONTestEvents[sseTestPayload](r)
		if len(got) != 1 {
			t.Fatalf("got %d JSON events, want 1", len(got))
		}
		if want := (sseTestPayload{N: 1}); got[0].Err != nil || got[0].Value != want {
			t.Fatalf("JSONEvent Value=%+v Err=%v, want Value=%+v Err=<nil>", got[0].Value, got[0].Err, want)
		}
	})

	t.Run("DONE then partial line read error", func(t *testing.T) {
		r := io.MultiReader(
			strings.NewReader("data: [DONE]\n\ndata: partial"),
			iotest.ErrReader(io.ErrUnexpectedEOF),
		)
		got := collectJSONTestEvents[sseTestPayload](r)
		if len(got) != 1 {
			t.Fatalf("got %d JSON events, want 1 read error after [DONE]", len(got))
		}
		if !errors.Is(got[0].Err, io.ErrUnexpectedEOF) {
			t.Fatalf("got Err %v, want %v", got[0].Err, io.ErrUnexpectedEOF)
		}
	})
}
