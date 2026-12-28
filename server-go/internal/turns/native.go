package turns

// Native built-in tools: a Go turn runs Read, Write, Edit, Grep and Glob itself
// instead of sending them through /turn/tool, where Node would run
// read.ts / write.ts / edit.ts (str_replace mode) / grep.ts inside
// wrapToolExecute. Node marks them at prepare (TurnTool.Native) only for a
// local, non-Windows workspace with no plugin tool hooks and outside the
// personal agent's turns; Read only without hashline mode.
//
// Go handles the common success paths with Node's exact output. Anything
// else -- an image, a missing file, invalid UTF-8, a secret reference, an rg
// failure -- is not handled here: the call goes to Node as before, which
// produces its own result or error text.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/chromerelay"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/presentations"
	"github.com/yetone/alma/server-go/internal/userwait"
)

// browserKind: the Browser* tools native_browser.go runs.
func browserKind(kind string) bool {
	switch kind {
	case "BrowserOpen", "BrowserClick", "BrowserType", "BrowserEval", "BrowserBack", "BrowserForward",
		"BrowserReload", "BrowserClose", "BrowserRead", "BrowserReadDom", "BrowserScreenshot":
		return true
	}
	return false
}

// nativeNeedsRoot: the kinds that work in the turn's local workspace.
func nativeNeedsRoot(kind string) bool {
	switch kind {
	case "AttemptCompletion", "widgetRenderer", "pieChart", "barChart", "widgetReadme", "Skill", "ToolSearch", "AskUserQuestion", "TaskOutput", "Task",
		"PresentationListDesigns", "PresentationListLayouts", "PresentationListIcons", "run_script":
		return false
	}
	return !browserKind(kind) && !chromeRelayKind(kind)
}

// nativeKindOf: the kind Go runs a tool as ("" for none). The tag names the
// tool, except hashline mode's Edit, tagged EditHashline (native_hashline.go).
func nativeKindOf(def nodebridge.TurnTool) string {
	if def.Native == nil {
		return ""
	}
	if k := def.Native.Kind; k == def.Name || k == "EditHashline" && def.Name == "Edit" {
		return k
	}
	return ""
}

// errNativeFallback: the call goes to Node.
var errNativeFallback = errors.New("native tool: fall back to Node")

func (t *turn) execNative(def nodebridge.TurnTool, input any, opts ai.ToolExecutionOptions) (out any, handled bool, err error) {
	nt := t.p.NativeTools
	if nt == nil || def.Native == nil {
		t.noteNodeWhy(opts.ToolCallID, "no native tools")
		return nil, false, nil
	}
	kind := nativeKindOf(def)
	if kind == "" {
		t.noteNodeWhy(opts.ToolCallID, "native kind mismatch")
		return nil, false, nil
	}
	webKind := kind == "WebFetch" || kind == "WebSearch"
	// A remote workspace's Skill is Node's (skill.ts): its project skills
	// are on the host, and a skill installed here gets the note that its
	// programs may not be there (X: @shenggxhz).
	if webKind && nt.Web == nil || kind == "Skill" && (nt.Skills == nil || nt.Remote != nil) ||
		kind == "SlashCommand" && nt.Slash == nil ||
		kind == "AskUserQuestion" && (nt.AskUser == nil || t.r.Questions == nil || t.p.ThreadID == "") ||
		kind == "TaskOutput" && (nt.TaskOutput == nil || !t.r.Tasks.Ready()) ||
		browserKind(kind) && nt.Browser == nil ||
		chromeRelayKind(kind) && (nt.ChromeRelay == nil || t.chromeRelayHost() == nil) ||
		kind == "EditHashline" && nt.Hashline == nil ||
		strings.HasPrefix(kind, "PresentationList") && nt.Presentation == nil ||
		kind == "PresentationValidate" && (nt.PresentationValidate == nil || !presentations.ValidateEnabled()) ||
		kind == "Task" && (nt.Task == nil || !t.r.Tasks.Ready() || t.r.DB == nil) ||
		kind == "run_script" && !t.runScriptReady() ||
		kind == "ToolSearch" && (nt.ToolSearch == nil || t.r.ToolText == nil || t.r.MCP == nil || t.r.DB == nil) {
		t.noteNodeWhy(opts.ToolCallID, t.runScriptNotReady(kind))
		return nil, false, nil
	}
	remote := nativeRemoteFor(nt, t.r.Remote, kind)
	remoteBash := nativeRemoteBashFor(nt, t.r.Remote, kind)
	if !webKind && nativeNeedsRoot(kind) && !filepath.IsAbs(nt.Root) && remote == nil && remoteBash == nil {
		t.noteNodeWhy(opts.ToolCallID, "no workspace root")
		return nil, false, nil
	}
	in, ok := input.(*jsjson.Object)
	if !ok || in == nil {
		t.noteNodeWhy(opts.ToolCallID, "input not an object")
		return nil, false, nil
	}
	ri, ok := nativeInputFor(def.Name, in) // G257: Go's references restored
	if !ok {
		t.noteNodeWhy(opts.ToolCallID, "input secret or surrogate")
		return nil, false, nil
	}
	in = ri.(*jsjson.Object)
	ctx := opts.Ctx
	if ctx == nil {
		ctx = t.ctx
	}
	name := def.Name
	nw := &nativeWorkspace{root: nt.Root, hashline: nt.Hashline != nil}
	if remote != nil {
		nw.root, nw.remote = remote.Root, &remoteWorkspace{fs: t.r.Remote, hostID: remote.HostID}
	}

	var run func(context.Context) (any, error)
	var lockPath string
	switch kind {
	case "Read":
		if why := readNodeWhy(in); why != "" { // G466
			t.noteNodeWhy(opts.ToolCallID, why)
			return nil, false, nil
		}
		if imageFileRe.MatchString(in.GetString("file_path")) {
			// wrapToolExecute's vision gate, before the tool runs (G414).
			if reason := readImageVisionBlock(t.p.TurnVisionInput); reason != "" {
				t.visit(name, rearviewFail)
				t.setModelOutput(opts.ToolCallID, provider.ToolResultOutput{Type: "text", Value: reason})
				return reason, true, nil
			}
		}
		vision := t.p.TurnVisionInput
		run = func(context.Context) (any, error) { return nw.read(in, vision) }
	case "Write":
		p, err := nw.resolve(in.GetString("file_path"))
		if err != nil {
			return nil, false, nil
		}
		lockPath = p
		run = func(context.Context) (any, error) { return nw.write(in, p) }
	case "Edit":
		p, err := nw.resolve(in.GetString("file_path"))
		if err != nil {
			return nil, false, nil
		}
		lockPath = p
		run = func(context.Context) (any, error) { return nw.edit(in, p) }
	case "EditHashline":
		p, err := nw.resolve(in.GetString("path"))
		if err != nil {
			return nil, false, nil
		}
		lockPath = p
		run = func(context.Context) (any, error) { return nw.editHashline(in, p) }
	case "Grep":
		run = func(c context.Context) (any, error) { return nw.grep(c, in) }
	case "Glob":
		if remote != nil {
			run = func(context.Context) (any, error) { return nw.remoteGlob(in) }
			break
		}
		run = func(c context.Context) (any, error) { return nw.glob(c, in) }
	case "Bash", "BashOutput", "KillShell":
		bb, ok := t.bridge().(BashBridge) // G28a: a Node-less turn's ops are Go's (localbash.go)
		if !ok || !bashNativeSupported {
			t.noteNodeWhy(opts.ToolCallID, "no bash bridge")
			return nil, false, nil
		}
		switch kind {
		case "Bash":
			if remoteBash != nil {
				spawn, ok := remoteBashSpawner(t.r.Remote, remoteBash)
				if !ok {
					t.noteNodeWhy(opts.ToolCallID, "remote shell")
					return nil, false, nil
				}
				root := remoteBash.Root
				run = func(c context.Context) (any, error) {
					return t.nativeBash(c, bb, nil, root, in, opts.ToolCallID, spawn)
				}
				break
			}
			cfg := nt.Bash
			if cfg == nil {
				t.noteNodeWhy(opts.ToolCallID, "no shell config")
				return nil, false, nil
			}
			if why := bashWinWhy(cfg, nt.Root, in.GetString("command"), t.bashExtraRoots(context.Background(), nt.Root)); why != "" {
				t.noteNodeWhy(opts.ToolCallID, "shell lookup: "+why)
				return nil, false, nil
			}
			run = func(c context.Context) (any, error) {
				return t.nativeBash(c, bb, cfg, nt.Root, in, opts.ToolCallID, nil)
			}
		case "BashOutput":
			if id := in.GetString("bash_id"); getBashShell(id) == nil {
				if !t.nodeHoldsNoShell() {
					t.noteNodeWhy(opts.ToolCallID, "shell not Go's")
					return nil, false, nil
				}
				run = func(context.Context) (any, error) { return nil, bashShellNotFound(id) }
				break
			}
			run = func(c context.Context) (any, error) { return t.nativeBashOutput(c, bb, in) }
		default:
			if id := in.GetString("shell_id"); getBashShell(id) == nil {
				if !t.nodeHoldsNoShell() {
					t.noteNodeWhy(opts.ToolCallID, "shell not Go's")
					return nil, false, nil
				}
				run = func(context.Context) (any, error) { return killShellNotFound(id), nil }
				break
			}
			run = func(context.Context) (any, error) { return nativeKillShell(in) }
		}
	case "AttemptCompletion", "widgetRenderer", "pieChart", "barChart", "widgetReadme":
		run = func(c context.Context) (any, error) { return genUIRun(kind, in) }
	case "PresentationListDesigns", "PresentationListLayouts", "PresentationListIcons":
		out, ok := presentationRun(kind, in)
		if !ok {
			return nil, false, nil
		}
		run = func(context.Context) (any, error) { return out, nil }
	case "PresentationValidate":
		if remote != nil {
			return nil, false, nil
		}
		out, ok := presentationValidateRun(nt.Root, in)
		if !ok {
			return nil, false, nil
		}
		run = func(context.Context) (any, error) { return out, nil }
	case "Skill":
		sk := nt.Skills
		run = func(c context.Context) (any, error) { return skillRun(sk, in) }
	case "ToolSearch":
		run = func(c context.Context) (any, error) { return t.nativeToolSearch(c, in) }
	case "SlashCommand":
		sc := nt.Slash
		var todos func() []any
		if get, tid := t.r.Todos, t.p.ThreadID; get != nil && tid != "" {
			todos = func() []any { return get(tid) }
		}
		run = func(context.Context) (any, error) { return slashRun(nw, sc, todos, in) }
	case "AskUserQuestion":
		questions, multi, items, ok := askUserItems(in)
		if !ok {
			return nil, false, nil
		}
		d, cfg, tid := t.r.Questions, nt.AskUser, t.p.ThreadID
		run = func(c context.Context) (any, error) {
			return askUserRun(c, d, cfg, tid, opts.ToolCallID, questions, multi, items)
		}
	case "TaskOutput":
		bb, _ := t.bridge().(BashBridge)
		m := t.r.Tasks
		steered := t.steerPending()
		run = func(c context.Context) (any, error) { return taskOutputRun(c, m, bb, in, steered) }
	case "run_script":
		if t.nodeLess() && (nt.RunScript.PTC == nil || t.r.PTC == nil || !nodeLessRunScriptInGo()) {
			// /turn/ptc holds Node's side of a bridged turn, which a
			// Node-less turn has none of ("unknown turn"): without Go's
			// sandbox setup and session host (G33) the call runs whole on
			// Node's tool shell (G31).
			switch {
			case nt.RunScript.PTC == nil:
				t.noteNodeWhy(opts.ToolCallID, "no sandbox config")
			case t.r.PTC == nil:
				t.noteNodeWhy(opts.ToolCallID, "no session host")
			default:
				t.noteNodeWhy(opts.ToolCallID, "switched off")
			}
			return nil, false, nil
		}
		pb, _ := t.r.Bridge.(PTCBridge)
		run = func(c context.Context) (any, error) { return t.nativeRunScript(c, pb, in, opts.ToolCallID) }
	case "Task":
		tb, _ := t.r.Bridge.(TaskBridge)
		if t.nodeLess() {
			if !nodeLessTaskInGo() {
				t.noteNodeWhy(opts.ToolCallID, "switched off")
				return nil, false, nil // as run_script (G31)
			}
			tb = localTaskBridge{t} // G32e (task_nodeless.go)
		}
		m := t.r.Tasks
		run = func(c context.Context) (any, error) { return t.nativeTask(c, tb, m, in, opts.ToolCallID) }
	case "BrowserOpen", "BrowserClick", "BrowserType", "BrowserEval", "BrowserBack", "BrowserForward",
		"BrowserReload", "BrowserClose", "BrowserRead", "BrowserReadDom", "BrowserScreenshot":
		b := t.nativeBrowserFor()
		if b == nil {
			return nil, false, nil
		}
		if kind == "BrowserScreenshot" {
			// wrapToolExecute's vision gate, before the tool runs.
			if reason := visionBlockReason(name, t.p.TurnVisionInput); reason != "" {
				t.visit(name, rearviewFail)
				t.setModelOutput(opts.ToolCallID, browserScreenshotModelOutput(reason, t.p.TurnVisionInput))
				return reason, true, nil
			}
		}
		run = func(c context.Context) (any, error) { return browserRun(c, b, kind, in) }
	case "ChromeRelayListTabs", "ChromeRelayNavigate", "ChromeRelayClick", "ChromeRelayType", "ChromeRelayScreenshot",
		"ChromeRelayRead", "ChromeRelayReadDom", "ChromeRelayEval", "ChromeRelayScroll", "ChromeRelayUpload",
		"ChromeRelayBack", "ChromeRelayForward", "ChromeRelayCloseTab":
		h := t.chromeRelayHost()
		if kind == "ChromeRelayScreenshot" {
			if reason := visionBlockReason(name, t.p.TurnVisionInput); reason != "" {
				t.visit(name, rearviewFail)
				t.setModelOutput(opts.ToolCallID, chromeRelayScreenshotModelOutput(reason))
				return reason, true, nil
			}
		}
		run = func(c context.Context) (any, error) {
			return chromeRelayRun(chromerelay.WithSession(c, t.p.ThreadID), h, kind, in)
		}
	case "WebFetch":
		if t.webViaNode(nt.Web) {
			return nil, false, nil
		}
		run = func(c context.Context) (any, error) { return t.nativeWebFetch(c, in) }
	case "WebSearch":
		web := nt.Web
		if t.webViaNode(web) {
			return nil, false, nil
		}
		run = func(c context.Context) (any, error) { return t.nativeWebSearch(c, in, web, opts.Messages) }
	default:
		return nil, false, nil
	}

	md := &nt.TurnMCPDirect
	timeoutMs := resolveToolTimeoutMs(name, input, md)
	// The call's own time: the approval card or question it waits on does
	// not count (Bash's timeout is the command's, not the user's).
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer userwait.AfterActive(time.Duration(timeoutMs)*time.Millisecond, t.userWait(), cancel)()

	if lockPath != "" && remote != nil {
		// Node's withFileLock is per process; this keeps a remote path's
		// key apart from a local one.
		lockPath = "remote\x00" + remote.HostID + "\x00" + lockPath
	}

	type outcome struct {
		v       any
		err     error
		release func() // set with errNativeFallback: the path lock, held until Node is done
	}
	done := make(chan outcome, 1)
	go func() {
		var unlock func()
		if lockPath != "" {
			unlock = nativeFileLocks.lock(lockPath)
		}
		v, err := run(callCtx)
		if errors.Is(err, errNativeFallback) && unlock != nil {
			// Node's run of this call must not interleave with a later Go
			// edit of the same file: keep the lock until it is done.
			done <- outcome{err: err, release: unlock}
			return
		}
		if unlock != nil {
			unlock()
		}
		done <- outcome{v: v, err: err}
	}()

	var o outcome
	select {
	case o = <-done:
	case <-callCtx.Done():
		go func() {
			if late := <-done; late.release != nil {
				late.release()
			}
		}()
		if ctx.Err() != nil {
			return nil, true, errors.New("Generation stopped")
		}
		t.visit(name, rearviewFail)
		return "Error: tool '" + name + "' timed out after " + formatToolDuration(timeoutMs) + " and was terminated. The tool may have hung or the operation is taking too long. Consider a narrower request, a shorter input, or splitting the work — then try again.", true, nil
	}
	if o.err != nil {
		if o.release != nil {
			defer o.release()
		}
		var te *nativeToolError
		if errors.As(o.err, &te) {
			// The tool's own error, as Node's throw inside wrapToolExecute.
			if te.Aborted {
				t.abort()
				return nil, true, errors.New("Generation stopped")
			}
			if ctx.Err() != nil {
				return nil, true, errors.New("Generation stopped")
			}
			t.visit(name, rearviewFail)
			return nil, true, errors.New(te.Msg)
		}
		if ctx.Err() != nil {
			return nil, true, errors.New("Generation stopped")
		}
		// Node runs it (and reports its own errors).
		t.noteNodeWhy(opts.ToolCallID, nodeWhyOf(o.err))
		v, err := t.execInNode(name, input, opts)
		return v, true, err
	}
	if ctx.Err() != nil {
		return nil, true, errors.New("Generation stopped")
	}
	t.visit(name, rearviewOK)

	mode := def.Native.SafetyMode
	if mode == "" {
		mode = toolResultSafetyMode(name)
	}
	if kind == "Bash" && nt.Bash != nil {
		if cmd := in.GetString("command"); rtkApply(nt.Bash.Rtk, cmd) != cmd {
			mode = "exact" // rtk already compacted it: only the secret check
		}
	}
	if raw, ok := o.v.(runScriptRaw); ok {
		return t.cleanJSONInNode(ctx, name, input, json.RawMessage(raw), opts.ToolCallID)
	}
	c := &resultCleaner{tool: name, dir: t.p.OverflowDir, spill: md.Overflow}
	cleaned := c.clean(o.v, mode)
	if c.fallback {
		return t.cleanInNode(ctx, name, input, o.v, opts.ToolCallID)
	}
	if kind == "BrowserScreenshot" {
		t.setModelOutput(opts.ToolCallID, browserScreenshotModelOutput(cleaned, t.p.TurnVisionInput))
	}
	if kind == "ChromeRelayScreenshot" {
		t.setModelOutput(opts.ToolCallID, chromeRelayScreenshotModelOutput(cleaned))
	}
	if kind == "Read" {
		// read.ts toModelOutput: text, or an image's text and file parts.
		mo, err := readToolModelOutput(t.p.TurnVisionInput)(ai.ToModelOutputOptions{ToolCallID: opts.ToolCallID, Input: input, Output: cleaned})
		if err != nil {
			content := ""
			if obj, ok := cleaned.(*jsjson.Object); ok {
				content = obj.GetString("content")
			}
			mo = provider.ToolResultOutput{Type: "text", Value: content}
		}
		t.setModelOutput(opts.ToolCallID, mo)
	}
	return cleaned, true, nil
}

// nativeInputNeedsNode: a {{alma-secret:…}} reference is restored by Node's
// process-local secret store; U+FFFD may stand for a lone surrogate that Go's
// JSON decoding replaced.
func nativeInputNeedsNode(v any) bool {
	switch x := v.(type) {
	case string:
		return strings.Contains(x, "alma-secret:") || strings.ContainsRune(x, utf8.RuneError)
	case []any:
		for _, e := range x {
			if nativeInputNeedsNode(e) {
				return true
			}
		}
	case *jsjson.Object:
		if x == nil {
			return false
		}
		for _, k := range x.Keys() {
			e, _ := x.Get(k)
			if nativeInputNeedsNode(k) || nativeInputNeedsNode(e) {
				return true
			}
		}
	}
	return false
}

// visionToolBlockReason's Read test (any vision setting: Node handles images).
var imageFileRe = lazyre.New(`(?i)\.(?:avif|bmp|gif|heic|heif|ico|jpe?g|png|svg|tiff?|webp)$`)

// read.ts IMAGE_EXTENSIONS.
var readImageExts = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".bmp": true, ".tif": true, ".tiff": true, ".heic": true}

// readNeedsNode: Node reads it. An image Go cannot decode (HEIC, TIFF) goes
// there only past the vision gate, which Go runs (visionToolBlockReason
// reads file_path whenever it is a string).
func readNeedsNode(in *jsjson.Object) bool { return readNodeWhy(in) != "" }

func stringField(in *jsjson.Object, k string) (string, bool) {
	v, ok := in.Get(k)
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

func boolField(in *jsjson.Object, k string, def bool) (bool, bool) {
	v, ok := in.Get(k)
	if !ok || v == nil || jsjson.IsUndefined(v) {
		return def, true
	}
	b, ok := v.(bool)
	return b, ok
}

// intField: a validated integer (absent: has=false).
func intField(in *jsjson.Object, k string) (n int, has, ok bool) {
	v, present := in.Get(k)
	if !present || v == nil || jsjson.IsUndefined(v) {
		return 0, false, true
	}
	f, isNum := v.(float64)
	if !isNum || f != float64(int64(f)) || f < 0 || f > 1<<31 {
		return 0, true, false
	}
	return int(f), true, true
}

// ---- workspace paths (tools/utils.ts, local workspace) ----

type nativeWorkspace struct {
	root     string
	hashline bool             // Read prefixes LINE#HASH (native_hashline.go)
	remote   *remoteWorkspace // a remote workspace (native_remote.go); nil: local
}

// resolve and rel are resolveWorkspacePath and relativeToWorkspace:
// native_path_other.go (POSIX) and native_path_windows.go (win32).

// ---- Read (read.ts + readTextPage.ts, text files) ----

const (
	maxTextReadLines = 2000
	maxTextReadBytes = 50 * 1024
)

func (w *nativeWorkspace) read(in *jsjson.Object, vision *bool) (any, error) {
	fp, _ := stringField(in, "file_path")
	offset, has, ok := intField(in, "offset")
	if !ok {
		return nil, fallbackBecause("read offset not an integer")
	}
	if !has {
		offset = 1
	}
	limit, has, ok := intField(in, "limit")
	if !ok || (has && limit <= 0) {
		return nil, fallbackBecause("read limit not a positive integer")
	}
	if !has {
		limit = maxTextReadLines
	}
	if w.remote != nil && remoteReadsLocalArchive(fp) {
		return nil, fallbackBecause("read remote archive")
	}
	resolved, err := w.resolve(fp)
	if err != nil {
		return nil, err
	}
	if w.remote == nil {
		// assertFileExists (and the archive branch's stat) runs before the
		// extension routing: a missing path is the tool's own error, and a
		// directory outside the archives is "Target path is not a file.".
		// Any other stat error stays with Node, which rethrows it.
		st, err := os.Stat(resolved)
		switch {
		case err != nil && errors.Is(err, fs.ErrNotExist):
			return nil, &nativeToolError{Msg: "File does not exist."}
		case err == nil && st.IsDir() && !remoteReadsLocalArchive(fp):
			return nil, &nativeToolError{Msg: "Target path is not a file."}
		}
	}
	if ext := strings.ToLower(nodeExtname(resolved)); readImageExts[ext] {
		if w.remote != nil || !readImageInGo(ext) {
			return nil, fallbackBecause("read image not Go's")
		}
		return readImageForModel(resolved, readImageMimes[ext], vision)
	}
	if !w.isRegularFile(resolved) {
		return nil, fallbackBecause("read not a regular file")
	}
	src, err := w.openRead(resolved)
	if err != nil {
		return nil, fallbackBecause("read failed")
	}
	defer src.Close()
	var format func(string, int) (string, bool)
	if w.hashline {
		format = hashLineTag
	}
	content, ok, err := readTextPageFrom(src, offset, limit, format)
	if err != nil {
		return nil, fallbackBecause("read failed")
	}
	if !ok {
		return nil, fallbackBecause("read hashline code point")
	}
	return jsjson.Obj("content", content), nil
}

// nodeExtname is path.extname: a leading dot of the base name starts no extension.
func nodeExtname(p string) string {
	base := filepath.Base(p)
	i := strings.LastIndexByte(base, '.')
	if i <= 0 || strings.Trim(base, ".") == "" {
		return ""
	}
	return base[i:]
}

// readPageBufs are the buffers a file is read through for Read.
var readPageBufs = sync.Pool{New: func() any { return new([128 << 10]byte) }}

// readTextPageFrom is readTextPage.ts over a file it never holds whole: the
// page's own lines are kept, the rest are only counted, so a page of a log
// costs the same however long the log is (postmortem 750). format is
// formatLine (ok=false: Node formats it). Bytes that aren't UTF-8 come out as
// buffer.toString('utf8') has them, a U+FFFD for each ill-formed part (G466: a
// GBK or binary file went to Node): a newline is never part of one, so a
// line decoded on its own reads as it does in the whole.
func readTextPageFrom(src io.Reader, offset, limit int, format func(line string, n int) (string, bool)) (content string, ok bool, err error) {
	buf := readPageBufs.Get().(*[128 << 10]byte)
	defer readPageBufs.Put(buf)
	start := max(0, offset-1)
	end := start + min(limit, maxTextReadLines)
	line := 0 // the one being read, from 0
	shown := 0
	full := false // the page's bytes are used up
	var page strings.Builder
	var cur []byte // the start of a page line that goes on in the next chunk
	const (
		took = iota
		tooLong
		notOurs
	)
	take := func(raw []byte, newline bool) int {
		if newline {
			raw = bytes.TrimSuffix(raw, []byte{'\r'})
		}
		text := jsonx.DecodeUTF8(raw)
		if format != nil {
			if text, ok = format(text, line+1); !ok {
				return notOurs
			}
		}
		next := page.Len() + len(text)
		if shown > 0 {
			next++
		}
		if next > maxTextReadBytes {
			if shown == 0 {
				return tooLong
			}
			full = true
			return took
		}
		if shown > 0 {
			page.WriteByte('\n')
		}
		page.WriteString(text)
		shown++
		return took
	}
	lineTooLong := func() string {
		return "[Line " + strconv.Itoa(line+1) + " exceeds " + strconv.Itoa(maxTextReadBytes/1024) + "KB. No source content returned: line-based Read cannot paginate inside this line. Use bounded byte-range or structured extraction via Bash; this is NOT end of file.]"
	}
	for more := true; more; {
		n, err := src.Read(buf[:])
		if err == io.EOF {
			more = false
		} else if err != nil {
			return "", false, err
		}
		for b := buf[:n]; len(b) > 0; {
			if line < start || line >= end || full {
				if k := bytes.Count(b, []byte{'\n'}); line >= start || line+k < start {
					line += k
					break
				}
				b = b[bytes.IndexByte(b, '\n')+1:]
				line++
				continue
			}
			i := bytes.IndexByte(b, '\n')
			if i < 0 {
				cur = append(cur, b...)
				if len(cur) > maxTextReadBytes+1 { // its \r aside; decoding never makes it shorter
					if shown == 0 {
						return lineTooLong(), true, nil
					}
					full = true
				}
				break
			}
			raw := b[:i]
			if len(cur) > 0 {
				cur = append(cur, raw...)
				raw = cur
			}
			switch take(raw, true) {
			case tooLong:
				return lineTooLong(), true, nil
			case notOurs:
				return "", false, nil
			}
			cur = cur[:0]
			line++
			b = b[i+1:]
		}
	}
	if line >= start && line < end && !full { // the last line has no newline
		switch take(cur, false) {
		case tooLong:
			return lineTooLong(), true, nil
		case notOurs:
			return "", false, nil
		}
	}
	total := line + 1
	start = min(start, total)
	shownEnd := start + shown
	if shownEnd < total {
		stopped := ""
		if shownEnd < min(total, end) {
			stopped = " (stopped before byte limit; no partial line returned)"
		}
		page.WriteString("\n\n[Showing lines " + strconv.Itoa(start+1) + "-" + strconv.Itoa(shownEnd) + " of " + strconv.Itoa(total) + "." + stopped + " Use offset=" + strconv.Itoa(shownEnd+1) + " to continue.]")
	}
	return page.String(), true, nil
}

// ---- Write (write.ts) ----

func (w *nativeWorkspace) write(in *jsjson.Object, resolved string) (any, error) {
	content, ok := stringField(in, "content")
	if !ok {
		return nil, errNativeFallback
	}
	mkdirp, ok := boolField(in, "create_directories", true)
	if !ok {
		return nil, errNativeFallback
	}
	if err := w.writeAll(resolved, []byte(content), mkdirp); err != nil {
		return nil, errNativeFallback
	}
	return jsjson.Obj(
		"file_path", w.rel(resolved),
		"bytes_written", float64(len(content)),
		"updatedAt", time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
	), nil
}

// ---- Edit (edit.ts strReplaceTool) ----

func (w *nativeWorkspace) edit(in *jsjson.Object, resolved string) (any, error) {
	oldStr, ok := stringField(in, "old_string")
	if !ok || oldStr == "" {
		return nil, errNativeFallback
	}
	newStr := ""
	if v, present := in.Get("new_string"); present && v != nil && !jsjson.IsUndefined(v) {
		if newStr, ok = v.(string); !ok {
			return nil, errNativeFallback
		}
	}
	replaceAll, ok := boolField(in, "replace_all", false)
	if !ok {
		return nil, errNativeFallback
	}
	if !w.isRegularFile(resolved) {
		return nil, errNativeFallback
	}
	data, err := w.readAll(resolved)
	if err != nil || !utf8.Valid(data) {
		return nil, errNativeFallback
	}
	r, err := strReplace(string(data), oldStr, newStr, replaceAll)
	if err != nil {
		return nil, err
	}
	if r.write {
		if err := w.writeAll(resolved, []byte(r.updated), false); err != nil {
			return nil, errNativeFallback
		}
	}
	out := jsjson.Obj("file_path", w.rel(resolved), "replacements", float64(r.replacements), "changed", r.write, "preview", r.preview)
	if r.startLine > 0 {
		out.Set("start_line", float64(r.startLine))
	}
	return out, nil
}

type strReplaceResult struct {
	updated      string
	write        bool
	replacements int
	preview      string
	startLine    int // 0: none
}

func normalizeLineEndings(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

func convertLineEndings(s, le string) string {
	n := normalizeLineEndings(s)
	if le == "\r\n" {
		return strings.ReplaceAll(n, "\n", "\r\n")
	}
	return n
}

// strReplace is strReplaceTool's execute after the file is read; offsets
// are UTF-16, as in JS.
func strReplace(original, oldStr, newStr string, replaceAll bool) (strReplaceResult, error) {
	occurrences := strings.Count(original, oldStr)
	normalizedOld := oldStr
	useNormalized := false
	if occurrences == 0 {
		normalizedOld = normalizeLineEndings(oldStr)
		occurrences = strings.Count(normalizeLineEndings(original), normalizedOld)
		useNormalized = occurrences > 0
	}
	le := "\n"
	if strings.Contains(original, "\r\n") {
		le = "\r\n"
	}

	if occurrences == 0 {
		originalLines := strings.Split(normalizeLineEndings(original), "\n")
		targetLines := strings.Split(normalizeLineEndings(oldStr), "\n")
		startLine, endLine, ok := fuzzyMatch(originalLines, targetLines)
		if !ok {
			return strReplaceResult{preview: u16Slice(utf16.Encode([]rune(original)), 0, 400)}, nil
		}
		newLines := strings.Split(normalizeLineEndings(newStr), "\n")
		for i, l := range newLines {
			newLines[i] = strings.TrimRightFunc(l, isJSSpace)
		}
		before := originalLines[:startLine]
		after := originalLines[endLine+1:]
		all := make([]string, 0, len(before)+len(newLines)+len(after))
		all = append(append(append(all, before...), newLines...), after...)
		updated := strings.Join(all, "\n")
		if le == "\r\n" {
			updated = strings.ReplaceAll(updated, "\n", "\r\n")
		}
		changeIndex := utf16Len(strings.Join(before, "\n"))
		if len(before) > 0 {
			changeIndex++
		}
		anchor := changeIndex
		if newStr != "" {
			if i := strings.Index(updated, newLines[0]); i >= 0 {
				anchor = utf16Len(updated[:i])
			}
		}
		return strReplaceResult{updated: updated, write: true, replacements: 1, preview: previewAround(updated, anchor), startLine: startLine + 1}, nil
	}

	search := oldStr
	working := original
	repl := convertLineEndings(newStr, le)
	if useNormalized {
		search = normalizedOld
		working = normalizeLineEndings(original)
		repl = normalizeLineEndings(newStr)
	}
	ci := strings.Index(working, search)
	changeIndex := utf16Len(working[:ci])
	startLine := strings.Count(working[:ci], "\n") + 1
	var updated string
	replacements := 1
	if replaceAll {
		updated = strings.ReplaceAll(working, search, repl)
		replacements = occurrences
		if repl != "" {
			changeIndex = utf16Len(updated[:strings.Index(updated, repl)])
		}
	} else {
		updated = working[:ci] + repl + working[ci+len(search):]
	}
	if useNormalized && le == "\r\n" {
		updated = strings.ReplaceAll(updated, "\n", "\r\n")
	}
	anchor := changeIndex
	if final := convertLineEndings(newStr, le); final != "" {
		if i := strings.Index(updated, final); i >= 0 {
			anchor = utf16Len(updated[:i])
		}
	}
	return strReplaceResult{updated: updated, write: true, replacements: replacements, preview: previewAround(updated, anchor), startLine: startLine}, nil
}

// previewAround is updated.slice(max(0, anchor-200), +400).
func previewAround(s string, anchor int) string {
	start := max(0, anchor-200)
	return u16Slice(utf16.Encode([]rune(s)), start, start+400)
}

// u16Slice is String.prototype.slice in UTF-16 units; a cut surrogate pair
// half becomes U+FFFD (JS would keep the lone surrogate).
func u16Slice(u []uint16, a, b int) string {
	a = min(max(a, 0), len(u))
	b = min(max(b, a), len(u))
	return string(utf16.Decode(u[a:b]))
}

func fuzzyMatch(orig, target []string) (int, int, bool) {
	cmps := []func(a, b string) bool{
		func(a, b string) bool { return a == b },
		func(a, b string) bool { return trimTrailingSpace(a) == trimTrailingSpace(b) },
		func(a, b string) bool { return trimAllSpace(a) == trimAllSpace(b) },
		func(a, b string) bool { return a == trimEscapes(b) },
		func(a, b string) bool { return trimAllSpace(a) == trimAllSpace(trimEscapes(b)) },
	}
	for _, cmp := range cmps {
		if s, e, ok := tryFindMatch(orig, target, cmp); ok {
			return s, e, true
		}
	}
	return 0, 0, false
}

func tryFindMatch(orig, target []string, cmp func(a, b string) bool) (int, int, bool) {
	if len(target) == 0 || len(orig) < len(target) {
		return 0, 0, false
	}
	for i := 0; i <= len(orig)-len(target); i++ {
		match := true
		for j := range target {
			if !cmp(orig[i+j], target[j]) {
				match = false
				break
			}
		}
		if match {
			return i, i + len(target) - 1, true
		}
	}
	return 0, 0, false
}

// trimTrailingSpace is str.replace(/[ \t\r]+$/, "").
func trimTrailingSpace(s string) string { return strings.TrimRight(s, " \t\r") }

// trimAllSpace is str.replace(/\s+/g, "").
func trimAllSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if isJSSpace(r) {
			return -1
		}
		return r
	}, s)
}

var escapeTrimmer = []struct{ from, to string }{
	{"//n", "/n"}, {"//r", "/r"}, {"//t", "/t"}, {`/"`, `"`}, {`\"`, `"`}, {`\n`, "\n"}, {`\r`, "\r"}, {`\t`, "\t"},
}

func trimEscapes(s string) string {
	for _, r := range escapeTrimmer {
		s = strings.ReplaceAll(s, r.from, r.to)
	}
	return s
}

// ---- Grep (grep.ts, local ripgrep) ----

func (w *nativeWorkspace) grep(ctx context.Context, in *jsjson.Object) (any, error) {
	pattern, ok := stringField(in, "pattern")
	if !ok || pattern == "" {
		return nil, fallbackBecause("grep: pattern")
	}
	target := "."
	if v, present := in.Get("path"); present && v != nil && !jsjson.IsUndefined(v) {
		if target, ok = v.(string); !ok {
			return nil, fallbackBecause("grep: path not a string")
		}
	}
	mode := "files_with_matches"
	if v, present := in.Get("output_mode"); present && v != nil && !jsjson.IsUndefined(v) {
		mode, _ = v.(string)
	}
	if mode != "files_with_matches" && mode != "count" && mode != "content" {
		return nil, fallbackBecause("grep: output mode")
	}
	resolved, err := w.resolve(target)
	if err != nil {
		return nil, err
	}
	if w.remote == nil {
		// G443: a path that is not there, or is neither a file nor a
		// folder, is the tool's error as grep.ts throws it.
		if _, err := os.Stat(resolved); errors.Is(err, fs.ErrNotExist) {
			return nil, &nativeToolError{Msg: `Path "` + target + `" does not exist.`}
		}
	}
	stKind, ok := w.statKind(resolved)
	if !ok {
		return nil, fallbackBecause("grep: stat")
	}
	cwd, searchTarget := resolved, "."
	switch stKind {
	case "file":
		if w.remote != nil {
			cwd, searchTarget = path.Dir(resolved), path.Base(resolved)
		} else {
			cwd, searchTarget = filepath.Dir(resolved), filepath.Base(resolved)
		}
	case "directory":
	default:
		if w.remote == nil {
			return nil, &nativeToolError{Msg: `Path "` + target + `" is neither a file nor a directory.`}
		}
		return nil, fallbackBecause("grep: remote path kind")
	}
	var grepRemote remoteGrepOpts

	args := []string{"--color", "never"}
	optBool := func(k string) (bool, bool) {
		v, present := in.Get(k)
		if !present || v == nil || jsjson.IsUndefined(v) {
			return false, false
		}
		b, _ := v.(bool)
		return b, true
	}
	if b, _ := optBool("-i"); b {
		args = append(args, "-i")
		grepRemote.ignoreCase = true
	}
	if b, has := optBool("-n"); (has && b) || (!has && mode == "content") {
		args = append(args, "-n")
	}
	grepRemote.lineNumbers, grepRemote.hasLineNumbers = optBool("-n")
	for _, k := range []string{"-A", "-B", "-C"} {
		n, has, ok := intField(in, k)
		if !ok {
			return nil, fallbackBecause("grep: context lines")
		}
		if has {
			args = append(args, k, strconv.Itoa(n))
			grepRemote.context = append(grepRemote.context, k, strconv.Itoa(n))
		}
	}
	if b, _ := optBool("multiline"); b {
		args = append(args, "-U")
		grepRemote.rgOnly = true
	}
	for _, f := range []struct{ key, flag string }{{"glob", "--glob"}, {"type", "-t"}} {
		if v, present := in.Get(f.key); present && v != nil && !jsjson.IsUndefined(v) {
			s, ok := v.(string)
			if !ok {
				return nil, fallbackBecause("grep: " + f.key + " not a string")
			}
			if s != "" {
				args = append(args, f.flag, s)
				if f.key == "glob" {
					grepRemote.glob = s
				} else {
					grepRemote.rgOnly = true
				}
			}
		}
	}
	headLimit, _, ok := intField(in, "head_limit")
	if !ok {
		return nil, fallbackBecause("grep: head limit")
	}
	if headLimit > 0 {
		args = append(args, "-m", strconv.Itoa(headLimit))
	}
	grepRemote.headLimit = headLimit
	offset, _, ok := intField(in, "offset")
	if !ok {
		return nil, fallbackBecause("grep: offset")
	}
	switch mode {
	case "files_with_matches":
		args = append(args, "-l")
	case "count":
		args = append(args, "-c")
	}
	args = append(args, pattern, searchTarget)

	// head_limit caps the whole answer (rg's -m only caps each file), and
	// no answer is bigger than grepMaxBytes: rg stops once there is enough
	// (grep.ts grepCut; Discord: tangcuyu, a 432 MB answer).
	maxLines := headLimit
	if headLimit > 0 && mode == "content" {
		maxLines += offset
	}
	var stdout bytes.Buffer
	if w.remote != nil {
		grepRemote.mode, grepRemote.pattern, grepRemote.searchTarget = mode, pattern, searchTarget
		out, ok := w.remoteRg(cwd, args, grepRemote)
		if !ok {
			return nil, fallbackBecause("grep: remote rg")
		}
		stdout.Write(out)
	} else {
		rctx, stop := context.WithCancel(ctx)
		defer stop()
		cmd := exec.CommandContext(rctx, "rg", args...)
		cmd.Dir = cwd
		var stderr bytes.Buffer
		sink := &grepSink{buf: &stdout, maxLines: maxLines, stop: stop}
		cmd.Stdout, cmd.Stderr = sink, &stderr
		if err := cmd.Run(); err != nil && !(sink.stopped && ctx.Err() == nil) {
			var ee *exec.ExitError
			switch {
			case !errors.As(err, &ee) || ee.ExitCode() < 1:
				return nil, fallbackBecause("grep: rg did not run")
			case ee.ExitCode() > 1:
				// G443: rg's own error (a bad pattern, an unreadable
				// file), as grep.ts throws it.
				if !utf8.Valid(stderr.Bytes()) {
					return nil, fallbackBecause("grep: rg error not utf-8")
				}
				msg := stderr.String()
				if msg == "" {
					msg = "ripgrep failed to execute"
				}
				return nil, &nativeToolError{Msg: msg}
			}
		}
	}
	kept, truncated := grepCut(stdout.Bytes(), maxLines)
	if !utf8.Valid(kept) {
		return nil, fallbackBecause("grep: output not utf-8")
	}
	out := string(kept)
	resolveIn := func(p string) string {
		if w.remote != nil {
			if strings.HasPrefix(p, "/") {
				return w.rel(path.Clean(p))
			}
			return w.rel(path.Join(cwd, p))
		}
		if filepath.IsAbs(p) {
			return w.rel(filepath.Clean(p))
		}
		return w.rel(filepath.Join(cwd, p))
	}
	res := jsjson.Obj("cwd", w.rel(cwd), "pattern", pattern, "mode", mode)
	switch mode {
	case "files_with_matches":
		files := []any{}
		for _, l := range strings.Split(out, "\n") {
			if l = jsTrim(l); l != "" {
				files = append(files, resolveIn(l))
			}
		}
		res.Set("files", files)
	case "count":
		counts := []any{}
		for _, l := range strings.Split(out, "\n") {
			if l = jsTrim(l); l == "" {
				continue
			}
			parts := strings.Split(l, ":")
			countStr := "0"
			if len(parts) > 1 {
				countStr = parts[1]
			}
			n, kind := jsNumber(countStr)
			if kind != jsNumFinite {
				return nil, fallbackBecause("grep: count")
			}
			counts = append(counts, jsjson.Obj("file", resolveIn(parts[0]), "count", n))
		}
		res.Set("counts", counts)
	default:
		var parsed []any
		for _, l := range strings.Split(out, "\n") {
			if jsTrim(l) == "" {
				continue
			}
			ci := strings.IndexByte(l, ':')
			if ci < 0 {
				continue
			}
			file, rest := l[:ci], l[ci+1:]
			si := strings.IndexByte(rest, ':')
			if si < 0 {
				continue
			}
			n, kind := jsNumber(rest[:si])
			switch kind {
			case jsNumNaN:
				continue
			case jsNumOther:
				return nil, fallbackBecause("grep: line number")
			}
			parsed = append(parsed, jsjson.Obj("file", resolveIn(file), "line", n, "preview", jsTrim(rest[si+1:])))
		}
		matches := []any{}
		if offset < len(parsed) {
			matches = append(matches, parsed[offset:]...)
		}
		res.Set("matches", matches)
		res.Set("rawOutput", out)
	}
	if truncated {
		res.Set("truncated", true)
	}
	res.Set("engine", "ripgrep")
	return res, nil
}

// grepMaxBytes is the most rg output one Grep keeps (grep.ts GREP_MAX_BYTES).
const grepMaxBytes = 128 << 10

// grepCut is grep.ts grepCut: the first maxLines lines (0: all), then at
// most grepMaxBytes, cut at a line's end (inside one long line, at a
// character's start); cut says something was left out.
func grepCut(out []byte, maxLines int) ([]byte, bool) {
	cut := false
	if maxLines > 0 {
		i := 0
		for n := 0; n < maxLines && i < len(out); n++ {
			j := bytes.IndexByte(out[i:], '\n')
			if j < 0 {
				i = len(out)
				break
			}
			i += j + 1
		}
		if i < len(out) {
			out, cut = out[:i], true
		}
	}
	if len(out) > grepMaxBytes {
		end := bytes.LastIndexByte(out[:grepMaxBytes], '\n') + 1
		if end == 0 {
			end = grepMaxBytes
			for end > 0 && !utf8.RuneStart(out[end]) {
				end--
			}
		}
		out, cut = out[:end], true
	}
	return out, cut
}

// grepSink keeps rg's output and stops rg once grepCut would cut it.
type grepSink struct {
	buf      *bytes.Buffer
	lines    int
	maxLines int
	stop     func()
	stopped  bool
}

func (s *grepSink) Write(p []byte) (int, error) {
	if s.stopped {
		return len(p), nil
	}
	s.buf.Write(p)
	if s.maxLines > 0 {
		s.lines += bytes.Count(p, []byte{'\n'})
	}
	if s.buf.Len() > grepMaxBytes || (s.maxLines > 0 && s.lines > s.maxLines) {
		s.stopped = true
		s.stop()
	}
	return len(p), nil
}

const (
	jsNumFinite = iota
	jsNumNaN
	jsNumOther // ±Infinity, or a 0x / 0o / 0b literal: Node handles it
)

var jsDecimalRe = lazyre.New(`^[+-]?(?:[0-9]+\.?[0-9]*|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)

// jsNumber is Number(string).
func jsNumber(s string) (float64, int) {
	t := jsTrim(s)
	if t == "" {
		return 0, jsNumFinite
	}
	if jsDecimalRe.MatchString(t) {
		f, err := strconv.ParseFloat(t, 64)
		if err != nil {
			return 0, jsNumOther
		}
		return f, jsNumFinite
	}
	switch strings.TrimLeft(t, "+-") {
	case "Infinity":
		return 0, jsNumOther
	}
	if len(t) > 2 && t[0] == '0' && strings.ContainsRune("xXoObB", rune(t[1])) {
		return 0, jsNumOther
	}
	return 0, jsNumNaN
}

// ---- fileLock.ts ----

type keyedLocks struct {
	mu    sync.Mutex
	locks map[string]*keyedLock
}

type keyedLock struct {
	mu   sync.Mutex
	refs int
}

var nativeFileLocks = &keyedLocks{locks: map[string]*keyedLock{}}

func (k *keyedLocks) lock(key string) func() {
	k.mu.Lock()
	l := k.locks[key]
	if l == nil {
		l = &keyedLock{}
		k.locks[key] = l
	}
	l.refs++
	k.mu.Unlock()
	l.mu.Lock()
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Unlock()
			k.mu.Lock()
			if l.refs--; l.refs == 0 {
				delete(k.locks, key)
			}
			k.mu.Unlock()
		})
	}
}

// webViaNode: Settings → Web Search → DeepSeek sends WebSearch and WebFetch
// to DeepSeek's Search and Fetch APIs, in Go (native_deepseekweb.go) unless
// ALMA_NODE_WEB_DEEPSEEK=1. → MCP server asks that server's own
// search and fetch tools (Discord: xinmm), in Go when the turn's MCP servers
// are Go's (native_mcpweb.go), else in Node (mcpWeb.ts).
func (t *turn) webViaNode(web *nodebridge.TurnNativeWeb) bool {
	if web == nil {
		return false
	}
	return web.Engine == "deepseek" && !webDeepSeekInGo() || web.Engine == "mcp" && !webMCPInGo(t.mcpHost())
}
