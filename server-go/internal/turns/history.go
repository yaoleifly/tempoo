package turns

// go-bridge(turnhistory): a chat turn's history conversion —
// prepareTurnRequest's normalizeMessagesForConversion →
// rehydrateToolImagesForModel → convertToModelMessages (under
// runWithVisionInput) → withSanitizedModelMessages, as
// electron/turn-history.ts calls it. Node POSTs TurnHistoryRequest to
// HistoryPath and gets {"result": {"modelMessages": [...]}} or
// {"fallback": reason}; on a fallback Node converts itself.
//
// Go converts with Read's toModelOutput (read.ts) and the default output for
// every tool without one; Node never sends a history whose tools have any
// other toModelOutput (screenshots, browsers, MCP). Anything this port does
// not reproduce exactly falls back: an assistant output_text part, a string
// tool input (JSON.parse), a tool output over the 10M truncation limit,
// a file part whose URL `new URL()` would rewrite.
//
// What follows the conversion — saving the user's files
// (recordTurnAttachments, processFilePartsToText) and the vision relay
// (preprocessImagesWithVisionModel) — stays in Node: see PLAN.md.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	HistoryPath = "/__alma_go/turn/history"
	HistoryEnv  = "ALMA_GO_TURN_HISTORY_URL"
)

// HistoryChildEnv points the Node child at HistoryPath;
// ALMA_NODE_TURN_HISTORY=1 keeps the conversion in Node.
func HistoryChildEnv(env []string, url string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, HistoryEnv+"=") {
			out = append(out, kv)
		}
	}
	if os.Getenv("ALMA_NODE_TURN_HISTORY") != "1" {
		out = append(out, HistoryEnv+"="+url)
	}
	return out
}

// TurnHistoryRequest is the bridge body.
type TurnHistoryRequest struct {
	Messages []json.RawMessage `json:"messages"`
	// ReadTools names the selected tools whose toModelOutput is read.ts's.
	ReadTools []string `json:"readTools"`
	// MCPTools names the selected MCP tools Go calls, whose toModelOutput is
	// getMCPToolSet's (mcpModelOutput); Go's own field (G35), Node's wire has
	// none.
	MCPTools []string `json:"mcpTools,omitempty"`
	// ShotTools (G269) names the selected BrowserScreenshot /
	// ChromeRelayScreenshot tools whose replayed results Go converts
	// (shotModelOutput); Go's own field, Node's wire has none.
	ShotTools []string `json:"shotTools,omitempty"`
	// VisionInput is the turn's visionInput (null = unknown).
	VisionInput     *bool  `json:"visionInput"`
	GalleryCacheDir string `json:"galleryCacheDir"`
	// ImageOffloadAt and AttachmentsDir (R4b) are the old-image offload's
	// threshold and folder, for a history whose images Go's runner keeps.
	ImageOffloadAt *int   `json:"imageOffloadAt,omitempty"`
	AttachmentsDir string `json:"attachmentsDir,omitempty"`
	// Files (G247) is a history with gallery-cache file parts Go's runner
	// processes (history_files.go); RecordAttachments, that the turn's user
	// messages have files to record first.
	Files             bool `json:"files,omitempty"`
	RecordAttachments bool `json:"recordAttachments,omitempty"`
}

// errHistoryFallback marks an input Node converts itself.
type errHistoryFallback string

func (e errHistoryFallback) Error() string { return string(e) }

const maxToolOutputSize = 10_000_000

// ConvertHistory is the conversion; a fallback error names why Node runs it.
func ConvertHistory(req *TurnHistoryRequest) ([]ai.ModelMessage, error) {
	msgs, err := historyUIMessages(req.Messages)
	if err != nil {
		return nil, err
	}
	msgs, err = normalizeMessagesForConversion(msgs)
	if err != nil {
		return nil, err
	}
	urls, err := historyFileURLs(msgs)
	if err != nil {
		return nil, err
	}
	ts := &ai.ToolSet{Tools: map[string]*ai.Tool{}}
	for _, name := range req.ReadTools {
		ts.Add(name, &ai.Tool{ToModelOutput: readToolModelOutput(req.VisionInput)})
	}
	for _, name := range req.MCPTools {
		ts.Add(name, &ai.Tool{ToModelOutput: func(o ai.ToModelOutputOptions) (provider.ToolResultOutput, error) {
			return mcpModelOutput(o.Output), nil
		}})
	}
	for _, name := range req.ShotTools {
		ts.Add(name, &ai.Tool{ToModelOutput: shotModelOutput(name, req.VisionInput)})
	}
	// Only rehydrate image_cache_file for tools that have a ToModelOutput
	// converter registered; otherwise ConvertToModelMessages would serialize
	// the restored image_base64 as raw JSON text into the prompt.
	rehydrateCachedToolImages(msgs, req.GalleryCacheDir, func(toolName string) bool {
		return ts.Tools[toolName] != nil
	})
	for i := range msgs {
		if msgs[i].Role != "assistant" {
			continue
		}
		for j := range msgs[i].Parts {
			if msgs[i].Parts[j].Type == "text" {
				msgs[i].Parts[j].Text = stripBrokenLeakTail(msgs[i].Parts[j].Text)
			}
		}
	}
	out, err := ai.ConvertToModelMessages(msgs, &ai.ConvertToModelMessagesOptions{Tools: ts})
	if err != nil {
		var fb errHistoryFallback
		if errors.As(err, &fb) {
			return nil, fb
		}
		return nil, errHistoryFallback("convertToModelMessages: " + err.Error())
	}
	for _, m := range out {
		for _, p := range m.Parts {
			if fd, ok := p.Data.(provider.FileData); ok && fd.Type == "url" && (p.Type == "file" || p.Type == "reasoning-file") && !urls[fd.URL] {
				return nil, errHistoryFallback("file URL new URL() would rewrite")
			}
		}
	}
	return sanitizeModelMessages(out), nil
}

// historyUIMessages decodes the messages, dropping the ones
// normalizeMessagesForConversion skips (`!message.role || !message.parts`).
func historyUIMessages(raws []json.RawMessage) ([]ai.UIMessage, error) {
	out := []ai.UIMessage{}
	for _, raw := range raws {
		v, err := jsjson.Decode(raw)
		if err != nil {
			return nil, errHistoryFallback("undecodable message")
		}
		o, ok := v.(*jsjson.Object)
		if !ok {
			return nil, errHistoryFallback("non-object message")
		}
		role, _ := o.Get("role")
		switch r := role.(type) {
		case nil:
			continue
		case string:
			if r == "" {
				continue
			}
		default:
			return nil, errHistoryFallback("non-string role")
		}
		parts, _ := o.Get("parts")
		switch parts.(type) {
		case nil:
			continue
		case []any:
		default:
			if jsjson.IsUndefined(parts) {
				continue
			}
			return nil, errHistoryFallback("non-array parts")
		}
		var m ai.UIMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, errHistoryFallback("message: " + err.Error())
		}
		if m.Parts == nil {
			m.Parts = []ai.UIMessagePart{}
		}
		out = append(out, m)
	}
	return out, nil
}

// overToolOutputLimit reports an output truncateToolOutput would cut.
// UTF-16 length never exceeds UTF-8 length, so only a long one is measured.
func overToolOutputLimit(v any) bool {
	switch x := v.(type) {
	case string:
		return len(x) > maxToolOutputSize && utf16Len(x) > maxToolOutputSize
	case *jsjson.Object, []any:
		b, err := jsjson.Marshal(x)
		return err != nil || len(b) > maxToolOutputSize
	}
	return false
}

// stripPtcInnerCallDetailForModel is ptcResultShaping.ts's.
func stripPtcInnerCallDetailForModel(v any) any {
	o, ok := v.(*jsjson.Object)
	if !ok {
		return v
	}
	tcs, ok := o.Get("toolCalls")
	arr, isArr := tcs.([]any)
	if !ok || !isArr {
		return v
	}
	calls := make([]any, len(arr))
	for i, c := range arr {
		call, ok := c.(*jsjson.Object)
		if !ok {
			calls[i] = c
			continue
		}
		slim := jsjson.NewObject()
		for _, k := range []string{"name", "ok", "durationMs", "error"} {
			if e, has := call.Get(k); has && !jsjson.IsUndefined(e) {
				slim.Set(k, e)
			}
		}
		calls[i] = slim
	}
	next := o.Clone()
	next.Set("toolCalls", calls)
	return next
}

func isNullishUI(v any) bool { return v == nil || ai.IsJSNull(v) }

// normalizeMessagesForConversion is server.ts's (after the role/parts
// filter, which historyUIMessages applied).
func normalizeMessagesForConversion(msgs []ai.UIMessage) ([]ai.UIMessage, error) {
	used := map[string]bool{}
	dup := 0
	for mi := range msgs {
		m := &msgs[mi]
		if m.Role != "assistant" {
			continue
		}
		parts := make([]ai.UIMessagePart, 0, len(m.Parts))
		for _, p := range m.Parts {
			if p.Type == "output_text" {
				return nil, errHistoryFallback("output_text part")
			}
			if p.IsToolUIPart() {
				state := p.State
				if p.Type == "tool-run_script" && p.Output != nil {
					p.Output = stripPtcInnerCallDetailForModel(p.Output)
				}
				if overToolOutputLimit(p.Output) {
					return nil, errHistoryFallback("tool output over the truncation limit")
				}
				if p.Extra != nil {
					if r, ok := p.Extra.Get("result"); ok && overToolOutputLimit(r) {
						return nil, errHistoryFallback("tool result over the truncation limit")
					}
				}
				switch p.Input.(type) {
				case nil, *jsjson.Object:
				case string:
					return nil, errHistoryFallback("string tool input")
				default:
					p.Input = jsjson.NewObject()
				}
				if p.ToolCallID != "" {
					if used[p.ToolCallID] {
						dup++
						p.ToolCallID = fmt.Sprintf("%s_dup_%d", p.ToolCallID, dup)
					}
					used[p.ToolCallID] = true
				}
				switch {
				case state == ai.ToolStateInputStreaming || state == ai.ToolStateInputAvailable:
					p.State = ai.ToolStateOutputError
					msg := "Tool execution was interrupted"
					p.ErrorText = &msg
				case state != ai.ToolStateOutputAvailable && state != ai.ToolStateOutputError && state != ai.ToolStateOutputDenied &&
					(p.ProviderExecuted == nil || !*p.ProviderExecuted) && (p.Approval == nil || p.Approval.Approved == nil):
					if state == ai.ToolStateApprovalResponded && !isNullishUI(p.Output) {
						p.State = ai.ToolStateOutputAvailable
						break
					}
					p.State = ai.ToolStateOutputError
					if p.ErrorText == nil || *p.ErrorText == "" {
						msg := "Tool execution was interrupted"
						if state == "permission-denied" {
							msg = "Permission denied"
						}
						p.ErrorText = &msg
					}
				}
				parts = append(parts, p)
				continue
			}
			if p.Type == "text" && jsonx.TrimJS(p.Text) == "" {
				continue
			}
			parts = append(parts, p)
		}
		m.Parts = parts
	}
	// dropHollowAssistantUIMessages
	kept := msgs[:0:0]
	for _, m := range msgs {
		if m.Role == "assistant" && !hasAssistantContentUIParts(m.Parts) {
			continue
		}
		kept = append(kept, m)
	}
	return kept, nil
}

// hasAssistantContentUIParts is assistant-content.ts's: a non-blank text,
// a file, or a tool part.
func hasAssistantContentUIParts(parts []ai.UIMessagePart) bool {
	for i := range parts {
		p := &parts[i]
		switch {
		case p.Type == "text":
			if jsonx.TrimJS(p.Text) != "" {
				return true
			}
		case p.Type == "file", p.IsToolUIPart():
			return true
		}
	}
	return false
}

// galleryCacheName is the rehydrate hook's `path.basename(f) === f` check.
func galleryCacheName(name string) bool {
	if name == "" || strings.Contains(name, "/") {
		return false
	}
	if runtime.GOOS == "windows" && strings.ContainsAny(name, `\:`) {
		return false
	}
	return true
}

// rehydrateCachedToolImages is rendererMessagePayload.ts's, reading
// gallery_cache like server.ts's rehydrateToolImagesForModel.
func rehydrateCachedToolImages(msgs []ai.UIMessage, dir string, shouldRehydrate func(toolName string) bool) {
	for mi := range msgs {
		for pi := range msgs[mi].Parts {
			p := &msgs[mi].Parts[pi]
			if !p.IsToolUIPart() || (p.State != "" && p.State != ai.ToolStateOutputAvailable) {
				continue
			}
			if shouldRehydrate != nil && !shouldRehydrate(p.GetToolName()) {
				continue
			}
			o, ok := p.Output.(*jsjson.Object)
			if !ok {
				continue
			}
			cf, _ := o.Get("image_cache_file")
			file, ok := cf.(string)
			if !ok || file == "" {
				continue
			}
			if b64, _ := o.Get("image_base64"); isString(b64) {
				continue
			}
			if dir == "" || !galleryCacheName(file) {
				continue
			}
			b, err := os.ReadFile(filepath.Join(dir, file))
			if err != nil || len(b) == 0 {
				continue
			}
			next := o.Clone()
			next.Delete("image_cache_file")
			next.Set("image_base64", base64.StdEncoding.EncodeToString(b))
			p.Output = next
		}
	}
}

var cleanReadBase64 = lazyre.New(`^[A-Za-z0-9+/]+={0,2}$`)

// readToolModelOutput is read.ts's toModelOutput under the turn's
// visionInput (modelCanSeeImages / imageNotLoadedNotice).
func readToolModelOutput(vision *bool) func(ai.ToModelOutputOptions) (provider.ToolResultOutput, error) {
	return func(o ai.ToModelOutputOptions) (provider.ToolResultOutput, error) {
		switch out := o.Output.(type) {
		case nil:
			return provider.ToolResultOutput{Type: "text", Value: ""}, nil
		case string:
			return provider.ToolResultOutput{Type: "text", Value: out}, nil
		case bool:
			if out {
				return provider.ToolResultOutput{Type: "text", Value: "true"}, nil
			}
			return provider.ToolResultOutput{Type: "text", Value: "false"}, nil
		case []any:
			return provider.ToolResultOutput{Type: "text", Value: ""}, nil
		case *jsjson.Object:
			content := ""
			if c, has := out.Get("content"); has {
				switch cv := c.(type) {
				case nil:
				case string:
					content = cv
				default:
					if !jsjson.IsUndefined(c) {
						return provider.ToolResultOutput{}, errHistoryFallback("Read output with non-string content")
					}
				}
			}
			isImage, err := readTruthy(out, "is_image")
			if err != nil {
				return provider.ToolResultOutput{}, err
			}
			b64v, _ := out.Get("image_base64")
			mtv, _ := out.Get("mime_type")
			if isImage {
				b64, okB := b64v.(string)
				mt, okM := mtv.(string)
				if (!okB && !isNullishJS(b64v)) || (!okM && !isNullishJS(mtv)) {
					return provider.ToolResultOutput{}, errHistoryFallback("Read output with odd image fields")
				}
				if b64 != "" && mt != "" {
					if !cleanReadBase64.MatchString(b64) {
						return provider.ToolResultOutput{Type: "text", Value: jsonx.TrimJS(content + "\n[image payload unavailable: stored data is corrupted; re-run Read on the file to view it]")}, nil
					}
					if vision == nil || !*vision {
						notice := toolImageNoticeUnconfirmed
						if vision != nil {
							notice = toolImageNoticeUnsupported
						}
						return provider.ToolResultOutput{Type: "text", Value: jsonx.TrimJS(content + "\n" + notice)}, nil
					}
					return provider.ToolResultOutput{Type: "content", Content: []provider.ToolResultContent{
						{Type: "text", Text: content},
						{Type: "file", Data: provider.FileData{Type: "data", Data: b64}, MediaType: mt},
					}}, nil
				}
			}
			return provider.ToolResultOutput{Type: "text", Value: content}, nil
		}
		return provider.ToolResultOutput{}, errHistoryFallback("Read output of an odd type")
	}
}

func isNullishJS(v any) bool { return v == nil || jsjson.IsUndefined(v) }

// readTruthy is JS truthiness of o[k] for a bool / nullish value.
func readTruthy(o *jsjson.Object, k string) (bool, error) {
	v, _ := o.Get(k)
	switch x := v.(type) {
	case nil:
		return false, nil
	case bool:
		return x, nil
	}
	if jsjson.IsUndefined(v) {
		return false, nil
	}
	return false, errHistoryFallback("Read output with a non-boolean " + k)
}

var invalidBase64Char = lazyre.New(`[^A-Za-z0-9+/=\s]`)

const attachmentUnavailable = "[attachment unavailable: the stored payload is not valid base64 and was dropped so the request could be sent; re-run the tool to view it]"

// sanitizeModelMessages is modelMessageSanitizer.ts's.
func sanitizeModelMessages(msgs []ai.ModelMessage) []ai.ModelMessage {
	if cleaned, n := stripEmptyToolResultTexts(msgs); n > 0 {
		log.Printf("[modelMessageSanitizer] dropped %d empty text block(s) from tool result(s)", n)
		msgs = cleaned
	}
	filled := 0
	for mi := range msgs {
		m := &msgs[mi]
		switch m.Role {
		case "tool":
			for pi := range m.Parts {
				out := m.Parts[pi].Output
				if out == nil || out.Type != "content" {
					continue
				}
				for ci := range out.Content {
					c := &out.Content[ci]
					if c.Type != "file" && c.Type != "image-data" && c.Type != "file-data" {
						continue
					}
					if c.Data.Type != "data" || !invalidBase64Char.MatchString(c.Data.Data) {
						continue
					}
					*c = provider.ToolResultContent{Type: "text", Text: attachmentUnavailable}
				}
			}
		case "assistant":
			for pi := range m.Parts {
				p := &m.Parts[pi]
				if p.Type != "tool-call" {
					continue
				}
				if in := toolCallInputObject(p.Input); in != nil {
					p.Input = in
					filled++
				}
			}
		}
	}
	if filled > 0 {
		log.Printf("[modelMessageSanitizer] gave %d tool call(s) without an object input an object one", filled)
	}
	msgs = dropHollowAssistantModelMessages(msgs)
	// An ACP agent names a call by its title ("git status && git diff"),
	// which the stored part carries; replayed to an OpenAI-compatible model
	// it is function.name and every request after is HTTP 400 (Discord:
	// JohnWangggg). Providers only take [a-zA-Z0-9_-]{1,64}.
	renamed := 0
	for mi := range msgs {
		m := &msgs[mi]
		if m.Role != "assistant" && m.Role != "tool" {
			continue
		}
		for pi := range m.Parts {
			p := &m.Parts[pi]
			if p.Type != "tool-call" && p.Type != "tool-result" {
				continue
			}
			if n := providerToolName(p.ToolName); n != p.ToolName {
				p.ToolName = n
				if p.Type == "tool-call" {
					renamed++
				}
			}
		}
	}
	if renamed > 0 {
		log.Printf("[modelMessageSanitizer] renamed %d tool call(s) whose name a provider would reject", renamed)
	}
	return msgs
}

// toolCallInputObject is modelMessageSanitizer.ts's (G337): the input a
// replayed tool call can carry is an object. A call with none (stopped
// mid-stream) gets {}. A call whose arguments were never a JSON object (a
// model in function-calling mode now and then writes text, a truncated
// object or an array there, and the SDK keeps the raw value) went out as a
// JSON string, which strict OpenAI-compatible upstreams answer with HTTP
// 400 on every later request (Discord: zxg). A string holding an object is
// that object; anything else is {}. nil: it is an object already.
func toolCallInputObject(input any) any {
	if raw, ok := input.(json.RawMessage); ok {
		v, err := jsjson.Decode(raw)
		if err != nil {
			return jsjson.NewObject()
		}
		input = v
	}
	if jsjson.IsObjectLike(input) {
		return nil
	}
	if str, ok := input.(string); ok {
		if v, err := jsjson.DecodeString(str); err == nil && jsjson.IsObjectLike(v) {
			return v
		}
	}
	return jsjson.NewObject()
}

var (
	validToolName   = lazyre.New(`^[a-zA-Z0-9_-]{1,64}$`)
	invalidToolRune = lazyre.New(`[^a-zA-Z0-9_-]+`)
)

// providerToolName is modelMessageSanitizer.ts's: a tool name every provider
// accepts.
func providerToolName(name string) string {
	if validToolName.MatchString(name) {
		return name
	}
	s := strings.Trim(invalidToolRune.ReplaceAllString(name, "_"), "_")
	if len(s) > 64 {
		s = s[:64]
	}
	if s = strings.TrimRight(s, "_"); s == "" {
		return "tool"
	}
	return s
}

// historyFileURLs collects the file parts' URLs. Node only sends URLs that
// `new URL(u).href === u`; Go's conversion must leave each as it is (checked
// after converting), so Node's `new URL()` revival gives the same href. An
// empty filename (absent in Go's part) stays in Node.
func historyFileURLs(msgs []ai.UIMessage) (map[string]bool, error) {
	urls := map[string]bool{}
	for _, m := range msgs {
		for _, p := range m.Parts {
			if p.Type != "file" && p.Type != "reasoning-file" {
				continue
			}
			if p.Filename != nil && *p.Filename == "" {
				return nil, errHistoryFallback("file part with an empty filename")
			}
			if p.ProviderReference == nil {
				if !utf8.ValidString(p.URL) || strings.ContainsRune(p.URL, utf8.RuneError) {
					return nil, errHistoryFallback("file URL with odd characters")
				}
				urls[p.URL] = true
			}
		}
	}
	return urls, nil
}

// ServeHistory is the bridge.
func ServeHistory(w http.ResponseWriter, r *http.Request) {
	var req TurnHistoryRequest
	raw, err := io.ReadAll(r.Body)
	if err == nil {
		err = json.Unmarshal(raw, &req)
	}
	if err != nil {
		http.Error(w, `{"error":"bad turn history request"}`, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	var body *jsjson.Object
	msgs, err := ConvertHistory(&req)
	if err != nil {
		body = jsjson.Obj("fallback", "turnhistory: "+err.Error())
	} else {
		log.Printf("[turnhistory] converted %d model messages in Go", len(msgs))
		body = jsjson.Obj("result", jsjson.Obj("modelMessages", msgs))
	}
	b, err := jsjson.Marshal(body)
	if err != nil {
		b, _ = jsjson.Marshal(jsjson.Obj("fallback", "turnhistory: marshal: "+err.Error()))
	}
	_, _ = w.Write(b)
}
