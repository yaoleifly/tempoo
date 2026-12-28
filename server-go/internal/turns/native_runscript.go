package turns

// native_runscript.go is the run_script tool (tools/ptcExecutorTool.ts) in
// Go for a main turn: the approval card (Runner.Approvals), the Bun sandbox
// (Runner.Bun) and the result's shape. The PTC session the sandbox's
// almaTool() calls go through (/api/tools/invoke) is Go's (G3c step 4,
// internal/ptchost): Go opens it after the approval and closes it once the
// sandbox is done, recording the savings stats; each inner call still runs
// in Node, forwarded with the session's context. With the G3 kill switch
// (no NativeTools.RunScript.PTC) the session is Node's, through the
// bridge's ptc ops. ALMA_NODE_RUN_SCRIPT=1 keeps run_script in Node.
//
// G33: a Node-less turn's run_script runs here too when the setup is Go's
// (server/g33_ptc.go) and so is the session host; an inner call Go does
// not run natively goes to Node, whose live tool registry answers it (the
// turn has no tool snapshot there). ALMA_NODE_NODELESS_RUN_SCRIPT=1 sends
// it whole to Node's tool shell again (G31). G33d: so does a Node-less
// Task's run, with the turn's setup (task_setup.go).
//
// Unlike Node: a timeout or a stop kills the sandbox's whole process tree,
// and a tool timeout (the wrapper's) kills the sandbox too; a spawn that
// fails says "spawn <bun> ENOENT|EACCES" or Go's own text.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/bun"
	"github.com/yetone/alma/server-go/internal/htmlmd"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/ptchost"
	"github.com/yetone/alma/server-go/internal/toolapproval"
)

// BunHost is the Go server's Bun sandbox (*bun.Sandbox).
type BunHost interface {
	Path(ctx context.Context) (string, error)
	Run(ctx context.Context, cfg bun.RunConfig) (*jsonx.Object, error)
}

// PTCBridge is the Node side of the native run_script (*nodebridge.Client).
type PTCBridge interface {
	TurnPTC(ctx context.Context, req nodebridge.TurnPTCRequest) (*nodebridge.TurnPTCResponse, error)
}

// runScriptPreviewMax is the approval card's code preview cut (UTF-16 units).
const runScriptPreviewMax = 4000

// runScriptHardCapMax is hardCap's MAX (UTF-16 units).
const runScriptHardCapMax = 256_000

// nodeLessRunScriptInGo: G33's switch.
func nodeLessRunScriptInGo() bool { return os.Getenv("ALMA_NODE_NODELESS_RUN_SCRIPT") != "1" }

// runScriptReady reports whether this turn's run_script may run in Go.
func (t *turn) runScriptReady() bool {
	nt := t.p.NativeTools
	if nt == nil || nt.RunScript == nil || t.r == nil || t.r.Approvals == nil || t.r.Bun == nil || t.r.Bun() == nil {
		return false
	}
	_, ok := t.r.Bridge.(PTCBridge)
	return ok
}

// runScriptInput is the call's validated input; ok false: Node runs it.
type runScriptInput struct {
	code, language string
	timeout        float64
}

func runScriptReadInput(in *jsjson.Object) (runScriptInput, bool) {
	code, ok := in.Get("code")
	s, isStr := code.(string)
	if !ok || !isStr {
		return runScriptInput{}, false
	}
	r := runScriptInput{code: s, language: "typescript", timeout: 120_000}
	if v, ok := in.Get("language"); ok && !jsjson.IsUndefined(v) {
		l, isStr := v.(string)
		if !isStr {
			return runScriptInput{}, false
		}
		if l != "" {
			r.language = l
		}
	}
	if v, ok := in.Get("timeout_ms"); ok && v != nil && !jsjson.IsUndefined(v) {
		n, isNum := v.(float64)
		if !isNum {
			return runScriptInput{}, false
		}
		r.timeout = n
	}
	return r, true
}

// runScriptCodePreview is codePreview; ok false when the cut would split a
// surrogate pair (JS keeps the lone half).
func runScriptCodePreview(code string) (string, bool) {
	if utf16Len(code) <= runScriptPreviewMax {
		return code, true
	}
	head, ok := htmlmd.UTF16Prefix(code, runScriptPreviewMax)
	if !ok {
		return "", false
	}
	return head + "\n…(truncated)", true
}

// runScriptDenialMessage is the ToolPermissionDeniedError run_script throws.
func runScriptDenialMessage(d toolapproval.Decision) string {
	switch d.Reason {
	case "aborted":
		return "[run_script] Generation was stopped while waiting for approval."
	case "timeout":
		return "[run_script] Approval timed out with no response. Denied automatically."
	}
	if d.DenyReason != nil && *d.DenyReason != "" {
		return "[run_script] Denied by user: " + *d.DenyReason
	}
	return "[run_script] Denied by user."
}

// runScriptPrepare checks what would send the call to Node before anything
// is asked: no usable bun, a preview Go cannot cut, no overflow dir.
//
// why is a fixed phrase for the wake reason when the call is Node's (G436).
func (t *turn) runScriptPrepare(ctx context.Context, in *jsjson.Object) (r runScriptInput, preview, why string) {
	r, ok := runScriptReadInput(in)
	if !ok {
		return r, "", "input"
	}
	preview, ok = runScriptCodePreview(r.code)
	if !ok {
		return r, "", "code preview"
	}
	if t.p.NativeTools.Overflow && t.p.OverflowDir == "" {
		return r, "", "no overflow dir" // hardCap's spill
	}
	p, err := t.r.Bun().Path(ctx)
	if err != nil || p == "" || !filepath.IsAbs(p) {
		// Node's own lookup (and its "not found" reason) decides.
		return r, "", "bun lookup"
	}
	return r, preview, ""
}

// nativeRunScript is run_script's execute; the result is the raw tool
// output (execNative cleans it). A *jsjson.Object, or runScriptRaw when
// the result holds a lone surrogate's escape.
func (t *turn) nativeRunScript(ctx context.Context, b PTCBridge, in *jsjson.Object, toolCallID string) (any, error) {
	r, preview, why := t.runScriptPrepare(ctx, in)
	if why != "" {
		return nil, fallbackBecause(why)
	}

	// --- approval ---
	md := jsonx.NewObject()
	md.Set("toolCallId", toolCallID)
	// A subagent's run_script skips the card like its Bash calls
	// (bash_gate.go's isSubagent): Decide approves a subagent's request
	// without asking, so no grant or pending approval is left behind.
	md.Set("isSubagent", t.bashCtx != nil)
	if src := t.p.NativeTools.RunScript.Source; src != nil {
		md.Set("source", *src)
	}
	req := jsonx.NewObject()
	req.Set("source", "ptc")
	req.Set("title", "Allow run_script (programmatic tool calling)?")
	req.Set("message", strings.Join([]string{"This will run code that can call your tools:", "", preview}, "\n"))
	req.Set("confirmLabel", "Allow")
	req.Set("cancelLabel", "Deny")
	req.Set("type", "warning")
	if t.p.ThreadID != "" {
		req.Set("threadId", t.p.ThreadID)
	}
	req.Set("metadata", md)
	d := t.r.Approvals.Request(ctx, toolapproval.InputFrom(req))
	if !d.Approved {
		return nil, &nativeToolError{Msg: runScriptDenialMessage(d)}
	}

	// --- session ---
	open, host, err := t.runScriptOpen(ctx, b, toolCallID)
	if err != nil {
		return nil, err
	}
	// The session outlives a stop: closing it is what records the run.
	bg := context.WithoutCancel(ctx)

	res, err := t.r.Bun().Run(ctx, bun.RunConfig{
		Code:     open.Preamble + "\n" + r.code + "\n",
		Language: r.language,
		Timeout:  r.timeout,
		WorkDir:  open.WorkingDirectory,
		Env: map[string]string{
			"ALMA_API_URL":     open.APIBaseURL,
			"ALMA_PTC_SESSION": open.Session,
			"ALMA_PTC_TOKEN":   open.Token,
			"ALMA_BIN":         open.AlmaBin,
		},
	})
	if err != nil || res == nil {
		if host != nil {
			host.Discard(open.Session)
		} else {
			_, _ = b.TurnPTC(bg, nodebridge.TurnPTCRequest{Op: "discard", Session: open.Session})
		}
		msg := "run_script: the sandbox did not start"
		if errors.Is(err, bun.ErrNoBun) {
			msg = err.Error()
		}
		return nil, &nativeToolError{Msg: msg}
	}
	stdout, _ := res.Val("stdout").(string)
	stderr, _ := res.Val("stderr").(string)
	var closed *nodebridge.TurnPTCResponse
	if host != nil {
		c := host.Close(open.Session, estimateTextTokens(stdout))
		closed = &nodebridge.TurnPTCResponse{ToolCalls: c.ToolCalls, SavedTokens: c.SavedTokens, Note: c.Note}
	} else {
		closed, err = b.TurnPTC(bg, nodebridge.TurnPTCRequest{Op: "close", Session: open.Session, StdoutTokens: float64(estimateTextTokens(stdout))})
		if err != nil {
			return nil, &nativeToolError{Msg: err.Error()}
		}
		if closed.Error != "" {
			return nil, &nativeToolError{Msg: closed.Error}
		}
	}

	c := &resultCleaner{tool: "run_script", dir: t.p.OverflowDir, spill: t.p.NativeTools.Overflow}
	var buf bytes.Buffer
	buf.WriteByte('{')
	field := func(k string, raw []byte) {
		if buf.Len() > 1 {
			buf.WriteByte(',')
		}
		buf.Write(jsjson.MustMarshal(k))
		buf.WriteByte(':')
		buf.Write(raw)
	}
	success, _ := res.Val("success").(bool)
	field("success", jsjson.MustMarshal(success))
	field("stdout", runScriptHardCap(c, stdout, "stdout"))
	if stderr != "" { // result.stderr || undefined
		field("stderr", runScriptHardCap(c, stderr, "stderr"))
	}
	field("exitCode", jsjson.MustMarshal(res.Val("exitCode")))
	if e, ok := res.Get("error"); ok {
		field("error", jsjson.MustMarshal(e))
	}
	if len(closed.ToolCalls) > 0 {
		field("toolCalls", closed.ToolCalls)
	}
	field("savedTokens", jsjson.MustMarshal(closed.SavedTokens))
	field("note", jsjson.MustMarshal(closed.Note))
	buf.WriteByte('}')
	if c.fallback {
		return nil, &nativeToolError{Msg: "run_script: the overflow store is not available"}
	}
	if hasSurrogateEscape(buf.Bytes()) {
		return runScriptRaw(append([]byte(nil), buf.Bytes()...)), nil
	}
	v, err := jsjson.Decode(buf.Bytes())
	if err != nil {
		return nil, &nativeToolError{Msg: err.Error()}
	}
	return v, nil
}

// PTCHost is the run_script session in Go (*ptchost.Host).
type PTCHost interface {
	Open(c ptchost.Context) (id, token string)
	Close(id string, stdoutTokens int) ptchost.Closed
	Discard(id string)
}

// runScriptOpen opens the run's session: in Go (host non-nil) when the
// Go server holds the sessions and Node sent the sandbox's setup
// (NativeTools.RunScript.PTC), else Node's `open`.
func (t *turn) runScriptOpen(ctx context.Context, b PTCBridge, toolCallID string) (*nodebridge.TurnPTCResponse, PTCHost, error) {
	if tpl := t.p.NativeTools.RunScript.PTC; tpl != nil && t.r.PTC != nil {
		if ctx.Err() != nil {
			return nil, nil, &nativeToolError{Msg: "Generation stopped", Aborted: true}
		}
		// ptcOpenSession: toolHooksContext's threadId and messageId, 'ptc'
		// when empty.
		c := ptchost.Context{ThreadID: t.p.ThreadID, MessageID: t.messageStorageID(), Source: "ptc-sandbox", ParentToolCallID: toolCallID, TurnID: t.p.TurnID}
		if c.ThreadID == "" {
			c.ThreadID = "ptc"
		}
		if c.MessageID == "" {
			c.MessageID = "ptc"
		}
		c.Native = t.ptcNative(c)
		c.List = func(ctx context.Context) ([]byte, bool) { return t.ptcList(ctx, t.p.ThreadID) }
		id, token := t.r.PTC.Open(c)
		return &nodebridge.TurnPTCResponse{Preamble: tpl.Preamble, APIBaseURL: tpl.APIBaseURL, AlmaBin: tpl.AlmaBin,
			WorkingDirectory: tpl.WorkingDirectory, Session: id, Token: token}, t.r.PTC, nil
	}
	open, err := b.TurnPTC(ctx, nodebridge.TurnPTCRequest{Op: "open", TurnID: t.p.TurnID, ToolCallID: toolCallID})
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, &nativeToolError{Msg: "Generation stopped", Aborted: true}
		}
		return nil, nil, &nativeToolError{Msg: err.Error()}
	}
	if open.Aborted {
		return nil, nil, &nativeToolError{Msg: "Generation stopped", Aborted: true}
	}
	if open.Error != "" || open.Session == "" {
		msg := open.Error
		if msg == "" {
			msg = "run_script: no session"
		}
		return nil, nil, &nativeToolError{Msg: msg}
	}
	return open, nil, nil
}

// runScriptRaw is a result Go cannot hold as a value: Node cleans it.
type runScriptRaw json.RawMessage

// hasSurrogateEscape: JSON.stringify escapes only lone surrogates, so a
// \uD800–\uDFFF escape in Node's JSON is one (a literal "\\ud8" in the text
// may match too; Node then cleans a result Go could have, which is the same).
func hasSurrogateEscape(b []byte) bool {
	for i := 0; i+3 < len(b); i++ {
		if b[i] == '\\' && (b[i+1] == 'u' || b[i+1] == 'U') && (b[i+2] == 'd' || b[i+2] == 'D') {
			switch b[i+3] {
			case '8', '9', 'a', 'b', 'c', 'd', 'e', 'f', 'A', 'B', 'C', 'D', 'E', 'F':
				return true
			}
		}
	}
	return false
}

// runScriptHardCap is hardCap, as JSON: a cut inside a surrogate pair keeps
// the lone high half, as JS's slice does.
func runScriptHardCap(c *resultCleaner, value, fieldKey string) []byte {
	n := utf16Len(value)
	if n <= runScriptHardCapMax {
		return jsjson.MustMarshal(value)
	}
	pointer := ""
	if spill := c.spillOverflow(fieldKey, value, n); spill != nil {
		pointer = "; full output saved to " + spill.path + " — read it with Read offset/limit or grep"
	}
	tail := fmt.Sprintf("\n...[run_script %s hard-capped: %d chars%s]", fieldKey, n, pointer)
	head, ok := htmlmd.UTF16Prefix(value, runScriptHardCapMax)
	if ok {
		return jsjson.MustMarshal(head + tail)
	}
	// The rune after head is split: JS keeps its high surrogate.
	r, _ := utf8.DecodeRuneInString(value[len(head):])
	hi := 0xD800 + ((r - 0x10000) >> 10)
	h := jsjson.MustMarshal(head)
	t := jsjson.MustMarshal(tail)
	out := append([]byte(nil), h[:len(h)-1]...)
	out = append(out, fmt.Sprintf(`\u%04x`, hi)...)
	return append(out, t[1:]...)
}
