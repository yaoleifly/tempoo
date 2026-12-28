package turns

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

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
	src          io.ReadCloser
	br           *bufio.Reader
	out          bytes.Buffer
	pendingEvent []byte
	err          error
	onActivity   func()
	onKeepalive  func()
	classifier   sseLineClassifier
	responses    responsesSSEFixer
	debug        SSEDebugSink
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
			s.processLine(line)
		}
		if err != nil {
			if len(s.pendingEvent) > 0 {
				s.out.Write(s.pendingEvent)
				s.pendingEvent = nil
			}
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

func dispatchSSEActivity(content []byte, cls *sseLineClassifier, onActivity, onKeepalive func()) {
	// A gateway's keepalive is not model output: Magpie sends one every few
	// seconds while its upstream is quiet, so counting it as activity kept
	// a turn whose upstream had hung "thinking" until restart (0140dcd95).
	// Keepalives are reported separately via onKeepalive so the watchdog can
	// track socket liveness without slashing streamMs on normal data lines.
	if len(bytes.TrimSpace(content)) == 0 {
		return
	}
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

func (s *sseFix) processLine(line []byte) {
	content := bytes.TrimRight(line, "\r\n")
	dispatchSSEActivity(content, &s.classifier, s.onActivity, s.onKeepalive)
	if bytes.HasPrefix(content, []byte("event:")) {
		if len(s.pendingEvent) > 0 {
			s.out.Write(s.pendingEvent)
		}
		s.pendingEvent = append(s.pendingEvent[:0], line...)
		return
	}
	var evHeader []byte
	if len(s.pendingEvent) > 0 {
		evHeader = append([]byte(nil), s.pendingEvent...)
		s.pendingEvent = s.pendingEvent[:0]
	}
	s.out.Write(transformSSEDataLine(line, content, line[len(content):], evHeader, &s.responses))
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
	content := bytes.TrimRight(line, "\r\n")
	dispatchSSEActivity(content, nil, onActivity, nil)
	return transformSSEDataLine(line, content, line[len(content):], nil, nil)
}

func transformSSEDataLine(line, content, ending, evHeader []byte, responses *responsesSSEFixer) []byte {
	withHeader := func(b []byte) []byte {
		if len(evHeader) == 0 {
			return b
		}
		out := make([]byte, 0, len(evHeader)+len(b))
		out = append(out, evHeader...)
		out = append(out, b...)
		return out
	}
	if !bytes.HasPrefix(content, []byte("data:")) {
		return withHeader(line)
	}
	payload := bytes.TrimSpace(content[len("data:"):])
	if len(payload) == 0 {
		return withHeader(line)
	}
	v, err := jsjson.Decode(payload)
	if err != nil {
		return withHeader(line) // [DONE] and malformed lines are the parser's business
	}
	o, ok := v.(*jsjson.Object)
	if !ok || o == nil {
		return append([]byte(": dropped non-object data"), ending...)
	}
	var modified bool
	var prepend []*jsjson.Object
	if responses != nil {
		modified, prepend = responses.fix(o)
	} else {
		modified = fixStatelessSSEObject(o)
	}
	if !modified && len(prepend) == 0 {
		return withHeader(line)
	}
	var buf bytes.Buffer
	if len(prepend) > 0 {
		lineSep := "\n"
		sep := "\n\n"
		if bytes.Equal(ending, []byte("\r\n")) || bytes.Equal(ending, []byte("\r")) {
			lineSep = "\r\n"
			sep = "\r\n\r\n"
		}
		for _, ev := range prepend {
			eb, merr := jsjson.Marshal(ev)
			if merr != nil {
				continue
			}
			if len(evHeader) > 0 {
				if evType := ev.GetString("type"); evType != "" {
					buf.WriteString("event: ")
					buf.WriteString(evType)
					buf.WriteString(lineSep)
				}
			}
			buf.WriteString("data: ")
			buf.Write(eb)
			buf.WriteString(sep)
		}
	}
	if len(evHeader) > 0 {
		buf.Write(evHeader)
	}
	if modified {
		b, err := jsjson.Marshal(o)
		if err != nil {
			buf.Write(line)
			return buf.Bytes()
		}
		buf.WriteString("data: ")
		buf.Write(b)
		buf.Write(ending)
		return buf.Bytes()
	}
	buf.Write(line)
	return buf.Bytes()
}

func isFiniteJSONNumber(v any) (float64, bool) {
	f, ok := v.(float64)
	return f, ok && !math.IsNaN(f) && !math.IsInf(f, 0)
}

func asJSONIndex(v any) (int, bool) {
	f, ok := isFiniteJSONNumber(v)
	if !ok || f < 0 {
		return 0, false
	}
	n := int(f)
	return n, float64(n) == f
}

func fixStatelessSSEObject(o *jsjson.Object) bool {
	modified := false
	if obj, _ := o.Get("object"); obj == "chat.completion.chunk" && !o.Has("choices") {
		o.Set("choices", []any{})
		modified = true
	}
	if o.GetString("type") == "response.created" {
		if rv, _ := o.Get("response"); rv != nil {
			if resp, ok := rv.(*jsjson.Object); ok && resp != nil && resp.GetString("id") != "" {
				if cv, hasC := resp.Get("created_at"); !hasC {
					resp.Set("created_at", float64(time.Now().Unix()))
					modified = true
				} else if _, ok := isFiniteJSONNumber(cv); !ok {
					resp.Set("created_at", float64(time.Now().Unix()))
					modified = true
				}
				if mv, hasM := resp.Get("model"); !hasM {
					resp.Set("model", "")
					modified = true
				} else if _, ok := mv.(string); !ok {
					resp.Set("model", "")
					modified = true
				}
			}
		}
	}
	return modified
}

var responsesChunkExpectedItemType = map[string]string{
	"response.output_text.delta":                     "message",
	"response.reasoning_summary_part.added":          "reasoning",
	"response.reasoning_summary_text.delta":          "reasoning",
	"response.reasoning_summary_part.done":           "reasoning",
	"response.function_call_arguments.delta":         "function_call",
	"response.function_call_arguments.done":          "function_call",
	"response.custom_tool_call_input.delta":          "custom_tool_call",
	"response.image_generation_call.partial_image":   "image_generation_call",
	"response.code_interpreter_call_code.delta":      "code_interpreter_call",
	"response.code_interpreter_call_code.done":       "code_interpreter_call",
	"response.apply_patch_call_operation_diff.delta": "apply_patch_call",
	"response.apply_patch_call_operation_diff.done":  "apply_patch_call",
}

type openResponsesItem struct {
	hasOutputIndex    bool
	outputIndex       int
	id                string
	typ               string
	textDeltaParts    map[int]bool
	sawUnindexedDelta bool
}

type responsesSSEFixer struct {
	openItems        []*openResponsesItem
	emittedTextItems map[string]bool
}

func (r *responsesSSEFixer) markEmittedText(id string) {
	if id == "" {
		return
	}
	if r.emittedTextItems == nil {
		r.emittedTextItems = map[string]bool{}
	}
	r.emittedTextItems[id] = true
}

func (r *responsesSSEFixer) resolveOpenItem(outputIndexVal any, expectedType string) *openResponsesItem {
	if idx, ok := asJSONIndex(outputIndexVal); ok {
		for i := len(r.openItems) - 1; i >= 0; i-- {
			it := r.openItems[i]
			if it.hasOutputIndex && it.outputIndex == idx && (expectedType == "" || it.typ == expectedType) {
				return it
			}
		}
	}
	if expectedType != "" {
		for i := len(r.openItems) - 1; i >= 0; i-- {
			if r.openItems[i].typ == expectedType {
				return r.openItems[i]
			}
		}
	}
	return nil
}

func (r *responsesSSEFixer) findOpenItem(itemID string, outputIndexVal any, expectedType string) *openResponsesItem {
	if itemID != "" {
		for i := len(r.openItems) - 1; i >= 0; i-- {
			it := r.openItems[i]
			if it.id == itemID && (expectedType == "" || it.typ == expectedType) {
				return it
			}
		}
		return nil
	}
	return r.resolveOpenItem(outputIndexVal, expectedType)
}

func (r *responsesSSEFixer) removeOpenItem(target *openResponsesItem) {
	for i := len(r.openItems) - 1; i >= 0; i-- {
		if r.openItems[i] == target {
			r.openItems = append(r.openItems[:i], r.openItems[i+1:]...)
			return
		}
	}
}

func makeTextDeltaEvent(itemID string, hasOutIdx bool, outIdx, contentIdx int, delta string) *jsjson.Object {
	ev := jsjson.NewObject()
	ev.Set("type", "response.output_text.delta")
	ev.Set("item_id", itemID)
	if hasOutIdx {
		ev.Set("output_index", float64(outIdx))
	}
	ev.Set("content_index", float64(contentIdx))
	ev.Set("delta", delta)
	return ev
}

func (r *responsesSSEFixer) fix(o *jsjson.Object) (bool, []*jsjson.Object) {
	modified := fixStatelessSSEObject(o)
	typ := o.GetString("type")
	if typ == "" {
		return modified, nil
	}

	if typ == "response.created" {
		r.openItems = nil
		r.emittedTextItems = nil
		return modified, nil
	}

	if typ == "response.output_item.added" {
		iv, _ := o.Get("item")
		if item, ok := iv.(*jsjson.Object); ok && item != nil {
			id, ityp := item.GetString("id"), item.GetString("type")
			if id != "" && ityp != "" {
				ov, _ := o.Get("output_index")
				idx, hasIdx := asJSONIndex(ov)
				var prevParts map[int]bool
				var prevSawUnindexed bool
				kept := r.openItems[:0]
				for _, cur := range r.openItems {
					if cur.id == id && prevParts == nil {
						prevParts = cur.textDeltaParts
						prevSawUnindexed = cur.sawUnindexedDelta
					}
					if (hasIdx && cur.hasOutputIndex && cur.outputIndex == idx) || cur.id == id {
						continue
					}
					kept = append(kept, cur)
				}
				if prevParts == nil {
					prevParts = map[int]bool{}
				}
				r.openItems = append(kept, &openResponsesItem{
					hasOutputIndex:    hasIdx,
					outputIndex:       idx,
					id:                id,
					typ:               ityp,
					textDeltaParts:    prevParts,
					sawUnindexedDelta: prevSawUnindexed,
				})
			}
		}
		return modified, nil
	}

	if expectedType, ok := responsesChunkExpectedItemType[typ]; ok {
		ov, hasOutProp := o.Get("output_index")
		entry := r.findOpenItem(o.GetString("item_id"), ov, expectedType)
		if entry != nil {
			if o.GetString("item_id") == "" {
				o.Set("item_id", entry.id)
				modified = true
			}
			if strings.HasPrefix(typ, "response.reasoning_summary_") {
				sv, _ := o.Get("summary_index")
				if _, ok := asJSONIndex(sv); !ok {
					o.Set("summary_index", float64(0))
					modified = true
				}
				if entry.hasOutputIndex && hasOutProp {
					if curIdx, ok := asJSONIndex(ov); !ok || curIdx != entry.outputIndex {
						o.Set("output_index", float64(entry.outputIndex))
						modified = true
					}
				}
			} else if entry.hasOutputIndex {
				if curIdx, ok := asJSONIndex(ov); !ok || curIdx != entry.outputIndex {
					o.Set("output_index", float64(entry.outputIndex))
					modified = true
				}
			}
		}
		if typ == "response.output_text.delta" && o.GetString("delta") != "" {
			cv, _ := o.Get("content_index")
			cIdx, hasCIdx := asJSONIndex(cv)
			if entry != nil {
				if !hasCIdx {
					entry.sawUnindexedDelta = true
					entry.textDeltaParts[0] = true
				} else {
					entry.textDeltaParts[cIdx] = true
				}
				r.markEmittedText(entry.id)
			} else if itemID := o.GetString("item_id"); itemID != "" {
				r.markEmittedText(itemID)
				// Copilot gives every event another id: the text still belongs
				// to the open message, whose done events must not repeat it.
				if open := r.resolveOpenItem(ov, "message"); open != nil {
					open.textDeltaParts[cIdx] = true
					if !hasCIdx {
						open.sawUnindexedDelta = true
					}
				}
			}
		}
		return modified, nil
	}

	if typ == "response.output_text.done" {
		ov, _ := o.Get("output_index")
		entry := r.findOpenItem(o.GetString("item_id"), ov, "message")
		cv, _ := o.Get("content_index")
		cIdx := 0
		if n, ok := asJSONIndex(cv); ok {
			cIdx = n
		}
		if entry != nil {
			if o.GetString("item_id") == "" {
				o.Set("item_id", entry.id)
				modified = true
			}
			if entry.hasOutputIndex {
				if curIdx, ok := asJSONIndex(ov); !ok || curIdx != entry.outputIndex {
					o.Set("output_index", float64(entry.outputIndex))
					modified = true
				}
			}
			text := o.GetString("text")
			if !entry.sawUnindexedDelta && !entry.textDeltaParts[cIdx] && text != "" {
				entry.textDeltaParts[cIdx] = true
				r.markEmittedText(entry.id)
				outIdx, hasOutIdx := asJSONIndex(ov)
				if entry.hasOutputIndex {
					outIdx, hasOutIdx = entry.outputIndex, true
				}
				return modified, []*jsjson.Object{makeTextDeltaEvent(entry.id, hasOutIdx, outIdx, cIdx, text)}
			}
		}
		return modified, nil
	}

	if typ == "response.output_item.done" {
		ov, _ := o.Get("output_index")
		idx, hasIdx := asJSONIndex(ov)
		iv, _ := o.Get("item")
		item, _ := iv.(*jsjson.Object)
		itemID, itemType := "", ""
		if item != nil {
			itemID = item.GetString("id")
			itemType = item.GetString("type")
		}
		entry := r.findOpenItem(itemID, ov, itemType)
		var prepend []*jsjson.Object
		if entry != nil {
			if item != nil && item.GetString("id") == "" {
				item.Set("id", entry.id)
				modified = true
			}
			if entry.hasOutputIndex && (!hasIdx || idx != entry.outputIndex) {
				o.Set("output_index", float64(entry.outputIndex))
				idx, hasIdx = entry.outputIndex, true
				modified = true
			}
			if entry.typ == "message" && !entry.sawUnindexedDelta && item != nil {
				if cv, _ := item.Get("content"); cv != nil {
					if content, ok := cv.([]any); ok {
						outIdx, hasOutIdx := idx, hasIdx
						if entry.hasOutputIndex {
							outIdx, hasOutIdx = entry.outputIndex, true
						}
						for cIdx, rawPart := range content {
							part, ok := rawPart.(*jsjson.Object)
							if !ok || part == nil || part.GetString("type") != "output_text" {
								continue
							}
							text := part.GetString("text")
							if text != "" && !entry.textDeltaParts[cIdx] {
								entry.textDeltaParts[cIdx] = true
								r.markEmittedText(entry.id)
								prepend = append(prepend, makeTextDeltaEvent(entry.id, hasOutIdx, outIdx, cIdx, text))
							}
						}
					}
				}
			}
			r.removeOpenItem(entry)
		}
		return modified, prepend
	}

	if typ == "response.completed" || typ == "response.incomplete" {
		rv, _ := o.Get("response")
		resp, _ := rv.(*jsjson.Object)
		if resp == nil {
			return modified, nil
		}
		ov, _ := resp.Get("output")
		output, ok := ov.([]any)
		if !ok {
			return modified, nil
		}
		// Text went out under an id the final output does not have: ids are not
		// stable here (Copilot), and nothing says which item was shown.
		final := map[string]bool{}
		for _, raw := range output {
			if it, ok := raw.(*jsjson.Object); ok && it != nil {
				final[it.GetString("id")] = true
			}
		}
		for id := range r.emittedTextItems {
			if !final[id] {
				return modified, nil
			}
		}
		var prepend []*jsjson.Object
		for outIdx, rawItem := range output {
			item, ok := rawItem.(*jsjson.Object)
			if !ok || item == nil || item.GetString("type") != "message" {
				continue
			}
			cv, _ := item.Get("content")
			content, ok := cv.([]any)
			if !ok {
				continue
			}
			type textPart struct {
				cIdx int
				text string
			}
			var parts []textPart
			for cIdx, rawPart := range content {
				part, ok := rawPart.(*jsjson.Object)
				if !ok || part == nil || part.GetString("type") != "output_text" {
					continue
				}
				if text := part.GetString("text"); text != "" {
					parts = append(parts, textPart{cIdx: cIdx, text: text})
				}
			}
			if len(parts) == 0 {
				continue
			}
			openEntry := r.findOpenItem(item.GetString("id"), float64(outIdx), "message")
			msgID := item.GetString("id")
			if openEntry != nil {
				msgID = openEntry.id
			} else if msgID == "" {
				msgID = "msg_" + strconv.Itoa(outIdx)
			}
			if r.emittedTextItems != nil && r.emittedTextItems[msgID] {
				if openEntry != nil {
					r.removeOpenItem(openEntry)
				}
				continue
			}
			synthIdx := outIdx
			if openEntry != nil && openEntry.hasOutputIndex {
				synthIdx = openEntry.outputIndex
			}
			phase := item.GetString("phase")
			hasPhase := phase == "commentary" || phase == "final_answer"
			makeMsgObj := func() *jsjson.Object {
				m := jsjson.Obj("type", "message", "id", msgID)
				if hasPhase {
					m.Set("phase", phase)
				}
				return m
			}
			if openEntry == nil {
				prepend = append(prepend, jsjson.Obj("type", "response.output_item.added", "output_index", float64(synthIdx), "item", makeMsgObj()))
			}
			for _, p := range parts {
				prepend = append(prepend, makeTextDeltaEvent(msgID, true, synthIdx, p.cIdx, p.text))
			}
			prepend = append(prepend, jsjson.Obj("type", "response.output_item.done", "output_index", float64(synthIdx), "item", makeMsgObj()))
			if openEntry != nil {
				r.removeOpenItem(openEntry)
			}
			r.markEmittedText(msgID)
		}
		return modified, prepend
	}

	return modified, nil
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
