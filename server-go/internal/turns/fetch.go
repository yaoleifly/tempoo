package turns

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/providerutils"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The fetch wrappers streamTurn's model has (server.ts getAIModel: the
// openaiNetworkFetch SSE sanitizer, and the SSE activity feed of the
// inactivity watchdog). getAIModel's custom case does not ask for streamed
// usage (that is ai-model.ts's, for utility calls), so neither does Go.

// withSSE sanitizes event streams and reports transport activity: every
// non-empty line that is not a keepalive (isKeepaliveSSELine) is activity; a
// data line holding non-object JSON becomes a
// comment, and a chat.completion.chunk without choices gets "choices": [].
//
// debug (optional) is the SSE debug stream: while it is active, every
// non-empty raw line goes to it before any change (emitSSEDebug(line, 'api')).
func withSSE(base providerutils.FetchFunc, onActivity func(), debug SSEDebugSink) providerutils.FetchFunc {
	return withSSECallbacks(base, onActivity, nil, debug)
}

// withSSECallbacks is withSSE with an optional onKeepalive callback notified
// ONLY when the transport sends an explicit keepalive line (`: keepalive`,
// `ping`, `keepalive`, `heartbeat`, or repeated `response.in_progress`).
// Keepalives never invoke onActivity (0140dcd95), and normal data lines never
// invoke onKeepalive.
func withSSECallbacks(base providerutils.FetchFunc, onActivity, onKeepalive func(), debug SSEDebugSink) providerutils.FetchFunc {
	return func(req *http.Request) (*http.Response, error) {
		resp, err := base(req)
		if err != nil || resp == nil || resp.Body == nil {
			return resp, err
		}
		if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
			resp.Body = &sseFix{src: resp.Body, br: bufio.NewReaderSize(resp.Body, 64*1024), onActivity: onActivity, onKeepalive: onKeepalive, debug: debug}
		}
		return resp, nil
	}
}

type sseFix struct {
	src         io.ReadCloser
	br          *bufio.Reader
	out         bytes.Buffer
	err         error
	onActivity  func()
	onKeepalive func()
	classifier  sseLineClassifier
	debug       SSEDebugSink
}

// SSEDebugSink is Node's SSE debug stream as Go reaches it (threads.Service).
type SSEDebugSink interface {
	SSEDebugActive() bool
	SSEDebug(lines []string)
}

func (s *sseFix) Read(p []byte) (int, error) {
	var debugLines []string
	debugOn := s.debug != nil && s.debug.SSEDebugActive()
	for s.out.Len() == 0 && s.err == nil || s.err == nil && s.lineBuffered() {
		line, err := s.br.ReadBytes('\n')
		if len(line) > 0 {
			// Node splits on "\n" and reports each complete, non-empty line.
			if debugOn && err == nil && len(line) > 1 {
				debugLines = append(debugLines, string(line[:len(line)-1]))
			}
			s.out.Write(fixSSELineWith(line, &s.classifier, s.onActivity, s.onKeepalive))
		}
		if err != nil {
			s.err = err
		}
	}
	if len(debugLines) > 0 {
		s.debug.SSEDebug(debugLines)
	}
	if s.out.Len() > 0 {
		return s.out.Read(p)
	}
	return 0, s.err
}

func (s *sseFix) Close() error { return s.src.Close() }

// lineBuffered: a whole line is already read from the network (more lines of
// the same chunk go out in the same debug batch).
func (s *sseFix) lineBuffered() bool {
	n := s.br.Buffered()
	if n == 0 {
		return false
	}
	b, _ := s.br.Peek(n)
	return bytes.IndexByte(b, '\n') >= 0
}

func fixSSELine(line []byte, onActivity func()) []byte {
	return fixSSELineWith(line, nil, onActivity, nil)
}

func fixSSELineWith(line []byte, cls *sseLineClassifier, onActivity, onKeepalive func()) []byte {
	content := bytes.TrimRight(line, "\r\n")
	ending := line[len(content):]
	// A gateway's keepalive is not model output: Magpie sends one every few
	// seconds while its upstream is quiet, so counting it as activity kept
	// a turn whose upstream had hung "thinking" until restart (0140dcd95).
	// Keepalives are reported separately via onKeepalive so the watchdog can
	// track socket liveness without slashing streamMs on normal data lines.
	if len(bytes.TrimSpace(content)) > 0 {
		switch cls.classify(content) {
		case sseLineData:
			if onActivity != nil {
				onActivity()
			}
		case sseLineKeepalive:
			if onKeepalive != nil {
				onKeepalive()
			}
		}
	}
	if !bytes.HasPrefix(content, []byte("data:")) {
		return line
	}
	payload := bytes.TrimSpace(content[len("data:"):])
	if len(payload) == 0 {
		return line
	}
	v, err := jsjson.Decode(payload)
	if err != nil {
		return line // [DONE] and malformed lines are the parser's business
	}
	o, ok := v.(*jsjson.Object)
	if !ok || o == nil {
		return append([]byte(": dropped non-object data"), ending...)
	}
	if obj, _ := o.Get("object"); obj == "chat.completion.chunk" && !o.Has("choices") {
		o.Set("choices", []any{})
		b, err := jsjson.Marshal(o)
		if err != nil {
			return line
		}
		out := append([]byte("data: "), b...)
		return append(out, ending...)
	}
	return line
}

type sseLineKind uint8

const (
	sseLineLifecycle sseLineKind = iota
	sseLineData
	sseLineKeepalive
)

// sseLineClassifier tells model output lines from explicit transport keepalives
// and one-shot stream-open lifecycle events (response.created, the opening
// response.in_progress). A repeated response.in_progress within the same
// response stream is treated as a keepalive.
type sseLineClassifier struct {
	inProgressDataSeen int
}

// keepaliveSSETypes are network.ts KEEPALIVE_SSE_TYPES: event types that only
// say the connection is open, never that the model produced anything.
var keepaliveSSETypes = map[string]bool{"ping": true, "keepalive": true, "keep-alive": true, "heartbeat": true, "response.created": true, "response.in_progress": true}

// transportKeepaliveSSETypes are explicit periodic transport keepalive types.
var transportKeepaliveSSETypes = map[string]bool{"ping": true, "keepalive": true, "keep-alive": true, "heartbeat": true}

var keepaliveTypeRe = lazyre.New(`"type"\s*:\s*"(?:ping|keepalive|keep-alive|heartbeat|response\.created|response\.in_progress)"`)

func sseKeepaliveEventType(line []byte) (typ string, isData bool, ok bool) {
	switch {
	case bytes.HasPrefix(line, []byte("event:")):
		t := strings.TrimSpace(string(line[len("event:"):]))
		return t, false, keepaliveSSETypes[t]
	case !bytes.HasPrefix(line, []byte("data:")):
		return "", false, false
	}
	data := bytes.TrimSpace(line[len("data:"):])
	// Every Responses delta has a "type": parse only lines that name a keepalive one.
	if !bytes.HasPrefix(data, []byte("{")) || !keepaliveTypeRe.Match(data) {
		return "", true, false
	}
	var v struct {
		Type any `json:"type"`
	}
	if json.Unmarshal(data, &v) != nil {
		return "", true, false
	}
	t, ok := v.Type.(string)
	return t, true, ok && keepaliveSSETypes[t]
}

func (c *sseLineClassifier) classify(line []byte) sseLineKind {
	if bytes.HasPrefix(line, []byte(":")) {
		return sseLineKeepalive
	}
	typ, isData, isKA := sseKeepaliveEventType(line)
	if !isKA {
		return sseLineData
	}
	if transportKeepaliveSSETypes[typ] {
		return sseLineKeepalive
	}
	if typ == "response.in_progress" && c != nil {
		if isData {
			if c.inProgressDataSeen > 0 {
				c.inProgressDataSeen++
				return sseLineKeepalive
			}
			c.inProgressDataSeen++
			return sseLineLifecycle
		}
		if c.inProgressDataSeen > 0 {
			return sseLineKeepalive
		}
	}
	return sseLineLifecycle
}

// isKeepaliveSSELine is network.ts isKeepaliveSSELine: a comment
// (`: keepalive`), or the event:/data: line of a ping (Anthropic's ping, the
// Responses API's repeated response.in_progress).
func isKeepaliveSSELine(line []byte) bool {
	if bytes.HasPrefix(line, []byte(":")) {
		return true
	}
	_, _, ok := sseKeepaliveEventType(line)
	return ok
}

// SSESanitizer is openaiNetworkFetch's event-stream fix with no activity
// feed and no SSE debug stream (the tool model's fetch, internal/toolgen).
func SSESanitizer(base providerutils.FetchFunc) providerutils.FetchFunc {
	return withSSE(base, nil, nil)
}
