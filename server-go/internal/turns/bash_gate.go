package turns

// bash_gate.go is bashApprovalGate (tools/bash.ts) in Go for a main turn's
// native Bash, with the rest of analyzeBashCommand (bash-analyzer.ts): the
// dangerous-command verdict, the AI analysis on the tool model (Runner.
// ToolText) and the approval card (Runner.Approvals). The part updates and
// the denial's stderr line still go out through Node (the bash op "part"),
// so they share the tool context's delta sequence with the command's output.
// Anything Go cannot reproduce exactly (a subagent's gate past the
// approve-without-asking peek, a plugin or
// unusual tool model, odd settings) is left to Node's gate, which asks the
// tool model itself. ALMA_NODE_BASH_GATE=1 keeps every gate in Node.

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/toolapproval"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// errBashGateNode: Node's gate decides this command.
var errBashGateNode = errors.New("bash gate: Node's")

// bashAnalysisTimeout is AI_ANALYSIS_TIMEOUT_MS, unless the user set a
// limit for the tool model (toolmodel.CallTimeout).
const bashAnalysisTimeout = 10 * time.Second

// bashGateInGo reports whether this turn's gate may run in Go.
func (t *turn) bashGateInGo() bool {
	return t.r != nil && t.r.Approvals != nil && t.p.NativeTools != nil && t.p.NativeTools.BashGate != nil &&
		os.Getenv("ALMA_NODE_BASH_GATE") != "1"
}

// bashAnalysis is BashAnalysisResult.
type bashAnalysis struct {
	needsPermission  bool
	description      string
	riskLevel        string
	mightModifyFiles bool
	// byModel: the tool model rated it (not a local rule or a fallback).
	byModel bool
}

// bashFileModifyRes is FILE_MODIFYING_PATTERNS (JS "." never matches a line
// terminator).
var bashFileModifyRes = jsRes(
	`^rm\s`, `^mv\s`, `^cp\s`, `^mkdir\s`, `^rmdir\s`, `^touch\s`, `^chmod\s`, `^chown\s`, `^ln\s`,
	`\bsed\b[^\n\r\x{2028}\x{2029}]*-i`, `\bperl\b[^\n\r\x{2028}\x{2029}]*-i`,
	`\s*>\s*`, `\s*>>\s*`,
	`^git\s+(add|commit|checkout|merge|rebase|reset|clean|stash|cherry-pick|revert|restore)\b`,
	`^(npm|pnpm|yarn|bun)\s+(install|add|remove|uninstall|update|ci)\b`,
	`^pip\s+(install|uninstall)\b`,
	`^cargo\s+(install|build)\b`,
	`^go\s+(install|build)\b`,
	`^(make|cmake|gcc|g\+\+|clang|rustc)\b`,
	`^(tar|unzip|gunzip|bunzip2)\b`,
	`^patch\b`,
)

// bashMightModifyFiles is mightModifyFilesLocal. The command must not hold
// U+0130, which JS lowercases to "i̇" and Go to "i" (bashAnalyze
// leaves such a command to Node).
func bashMightModifyFiles(command string) bool {
	lower := bashWithoutHarmlessRedirects(strings.ToLower(jsTrim(command)))
	for _, re := range bashFileModifyRes {
		if re.MatchString(lower) {
			return true
		}
	}
	return false
}

func bashDefaultAnalysis(command string) bashAnalysis {
	return bashAnalysis{needsPermission: true, description: "Execute command: " + command, riskLevel: "medium", mightModifyFiles: bashMightModifyFiles(command)}
}

// bashLocalAnalysis is quickLocalAnalysis; ok false when the AI decides.
func bashLocalAnalysis(command, root string, extra []string) (bashAnalysis, bool) {
	trimmed := jsTrim(command)
	switch bashLocalRule(command, root, extra) {
	case bashRuleRun:
		return bashAnalysis{description: "Execute: " + trimmed, riskLevel: "safe"}, true
	case bashRuleAsk:
		return bashAnalysis{needsPermission: true, description: "Execute: " + trimmed, riskLevel: "medium", mightModifyFiles: bashMightModifyFiles(trimmed)}, true
	}
	return bashAnalysis{}, false
}

// bashLanguageNames is LANGUAGE_NAMES.
var bashLanguageNames = map[string]string{"en": "English", "zh": "Chinese (Simplified)", "ja": "Japanese", "ko": "Korean"}

// bashAnalysisLanguageName is LANGUAGE_NAMES[getUserLanguage()] || 'English'
// for the settings' general.language.
func bashAnalysisLanguageName(v any) (string, error) {
	if !jsonx.Truthy(v) {
		return "English", nil
	}
	switch x := v.(type) {
	case string:
		if jsObjectProtoKeys[x] { // LANGUAGE_NAMES[x] is Object.prototype's
			return "", errBashGateNode
		}
		if n, ok := bashLanguageNames[x]; ok {
			return n, nil
		}
		return "English", nil
	case []any:
		return "", errBashGateNode // String(array) could name a language
	}
	return "English", nil
}

// bashAnalysisPrompt is getBashAnalysisPrompt.
func bashAnalysisPrompt(languageName string) string {
	return strings.ReplaceAll(bashAnalysisPromptTemplate, "{{languageName}}", languageName)
}

const bashAnalysisPromptTemplate = `You are a security analyzer for shell commands. Your task is to analyze a bash command and determine:
1. Whether it needs user permission before execution
2. A brief description of what the command does (IMPORTANT: write the description in {{languageName}})
3. The risk level of the command
4. Whether the command might modify files in the workspace

Commands that are SAFE and do NOT need permission (return needsPermission: false):
- Read-only commands: ls, pwd, cat, head, tail, less, more, file, stat, wc, du, df, find (without -exec/-delete), locate, which, whereis, type, echo, printf
- Information commands: date, cal, uptime, whoami, id, groups, hostname, uname, env, printenv
- Text processing (read-only): grep, awk, sed (without -i), sort, uniq, cut, tr, diff, comm
- Git read commands: git status, git log, git diff, git branch, git show, git remote -v
- Package info: npm list, pip list, cargo --version, node --version, python --version
- Process info: ps, top (non-interactive), pgrep, jobs

Commands that NEED permission (return needsPermission: true):
- File modification: rm, mv, cp, mkdir, rmdir, touch, chmod, chown, ln
- File editing: sed -i, any editor commands
- Git write commands: git add, git commit, git push, git pull, git checkout, git merge, git rebase
- Package management: npm install, pip install, apt install, brew install, cargo install
- Process control: kill, killall, pkill, nohup, disown
- Network commands: curl (POST/PUT/DELETE), wget, ssh, scp, rsync
- System commands: sudo, su, systemctl, service, mount, umount
- Script execution: bash script.sh, ./script.sh, python script.py, node script.js
- Any command with pipes to write operations
- Any command with output redirection to a file (>, >>); 2>&1, >&2 and >/dev/null write no file and do not count
- Any unknown or complex commands

Commands that MIGHT MODIFY FILES (return mightModifyFiles: true):
- File operations: rm, mv, cp, mkdir, rmdir, touch, chmod, chown, ln
- In-place editing: sed -i, perl -i
- Output redirection to a file: >, >> (not 2>&1, >&2 or >/dev/null)
- Git operations that change working tree: checkout, reset, clean, merge, rebase, cherry-pick, restore, stash pop
- Package managers: npm install, yarn add, pnpm install, pip install, cargo install, go install
- Build tools: make, cmake, gcc, cargo build, go build
- Archive extraction: tar x, unzip, gunzip
- Patch: patch

Respond with JSON only:
{
  "needsPermission": boolean,
  "description": "Brief description of what this command does in {{languageName}}",
  "riskLevel": "safe" | "low" | "medium" | "high",
  "mightModifyFiles": boolean
}

Risk levels:
- safe: Read-only, no side effects
- low: Minor changes, easily reversible
- medium: Significant changes, may affect files or system state
- high: Destructive operations, system modifications, network access`

var bashAnalysisJSONRe = lazyre.New(`(?s)\{.*\}`)

// bashParseAnalysis is analyzeBashCommand's parse of the tool model's reply.
func bashParseAnalysis(text, command string) bashAnalysis {
	responseText := jsTrim(text)
	src := responseText
	if m := bashAnalysisJSONRe.FindString(responseText); m != "" {
		src = m
	}
	v, err := jsonx.Parse([]byte(src))
	if err != nil {
		return bashDefaultAnalysis(command)
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return bashDefaultAnalysis(command)
	}
	np, ok := o.Val("needsPermission").(bool)
	if !ok {
		return bashDefaultAnalysis(command)
	}
	a := bashAnalysis{needsPermission: np}
	a.description, _ = o.Val("description").(string)
	if a.description == "" {
		a.description = "Execute command: " + command
	}
	a.riskLevel, _ = o.Val("riskLevel").(string)
	switch a.riskLevel {
	case "safe", "low", "medium", "high":
	default:
		a.riskLevel = "medium"
	}
	if mm, ok := o.Val("mightModifyFiles").(bool); ok {
		a.mightModifyFiles = mm
	} else {
		a.mightModifyFiles = np && a.riskLevel != "safe"
	}
	a.byModel = true
	return a
}

// bashSkipsCardForRisk is skipsCardForRisk: with
// security.askOnlyForHighRiskCommands, a command the tool model rated low or
// medium runs without a card; a local danger rule, a "high" and every
// fallback still ask.
func bashSkipsCardForRisk(a bashAnalysis, highRiskOnly bool) bool {
	return highRiskOnly && a.byModel && a.riskLevel != "high"
}

func (t *turn) bashAskOnlyForHighRisk() bool {
	if t.r.DB == nil {
		return false
	}
	db := t.r.DB()
	if db == nil {
		return false
	}
	v, err := toolmodel.Setting(db, "security", "askOnlyForHighRiskCommands")
	return err == nil && v == true
}

// bashAnalyze is analyzeBashCommand; errBashGateNode leaves the gate to Node
// before anything was sent.
func (t *turn) bashAnalyze(ctx context.Context, command, root string) (bashAnalysis, error) {
	if strings.ContainsRune(command, 'İ') {
		return bashAnalysis{}, gateNodeBecause("dotted capital I")
	}
	if a, ok := bashLocalAnalysis(command, root, t.bashExtraRoots(ctx, root)); ok {
		return a, nil
	}
	if t.r.DB == nil || t.r.ToolText == nil {
		return bashAnalysis{}, gateNodeBecause("no tool model service")
	}
	db := t.r.DB()
	if db == nil {
		return bashAnalysis{}, gateNodeBecause("no database")
	}
	res, err := toolmodel.Resolve(db, false)
	if err != nil {
		return bashAnalysis{}, gateNodeBecause("tool model unresolved")
	}
	model := res.Val("model")
	if !jsonx.Truthy(model) {
		return bashDefaultAnalysis(command), nil
	}
	modelStr, ok := model.(string)
	if !ok {
		return bashAnalysis{}, gateNodeBecause("tool model not a string") // parseModelString throws
	}
	providerID, modelID, ok := embeddings.ParseModelString(modelStr)
	if !ok {
		return bashDefaultAnalysis(command), nil
	}
	lang, err := toolmodel.Setting(db, "general", "language")
	if err != nil {
		return bashAnalysis{}, gateNodeBecause("language setting")
	}
	languageName, err := bashAnalysisLanguageName(lang)
	if err != nil {
		return bashAnalysis{}, gateNodeBecause("language name")
	}
	// Only the timeout aborts the call, not the turn's stop.
	tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), toolmodel.CallTimeout(db, bashAnalysisTimeout))
	defer cancel()
	text, ok, err := t.r.ToolText(tctx, providerID, modelID, bashAnalysisPrompt(languageName), "Analyze this bash command: "+command)
	if errors.Is(err, ErrToolTextNode) {
		return bashAnalysis{}, gateNodeBecause(nodeWhyOf(err))
	}
	if err != nil || !ok {
		return bashDefaultAnalysis(command), nil
	}
	return bashParseAnalysis(text, command), nil
}

// bashApprovalMessage is the card's message.
func bashApprovalMessage(a bashAnalysis, command string) string {
	desc := a.description
	if desc == "" {
		desc = "This Bash command may have side effects."
	}
	lines := []string{desc, "", "Command:", command, "", "Risk level: " + strings.ToUpper(a.riskLevel)}
	if a.mightModifyFiles {
		lines = append(lines, "This command may modify files.")
	}
	out := lines[:0]
	for _, l := range lines {
		if l != "" { // .filter(Boolean)
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// bashAnalysisBasis is the card's metadata.basis: "model" when the tool
// model rated the command, "rule" when a local rule did, else "unchecked"
// (no tool model, or its analysis failed).
func bashAnalysisBasis(a bashAnalysis, command, root string) string {
	if a.byModel {
		return "model"
	}
	if _, ok := bashLocalAnalysis(command, root, nil); ok { // quickLocalAnalysis(command, cwd): no extra folders
		return "rule"
	}
	return "unchecked"
}

// bashDenialMessage is the denial's errorText.
func bashDenialMessage(d toolapproval.Decision) string {
	switch {
	case d.Reason == "timeout":
		return "[Bash Permission] Approval timed out. Command denied automatically."
	case d.Reason == "no-window":
		return "[Bash Permission] No active window available for approval. Command denied automatically."
	case d.DenyReason != nil && *d.DenyReason != "":
		return "[Bash Permission] Command denied by user: " + *d.DenyReason
	}
	return "[Bash Permission] Command denied by user."
}

// bashPersistedDecision is toPersistedApprovalDecision.
func bashPersistedDecision(d toolapproval.Decision, now time.Time) *jsjson.Object {
	o := jsjson.NewObject()
	o.Set("action", d.Action)
	if d.DenyReason != nil {
		o.Set("reason", *d.DenyReason)
	}
	o.Set("decidedAt", float64(now.UnixMilli()))
	return o
}

// bashPart has Node broadcast one tool-part update (and a stderr line), as
// bashApprovalGate's streamingInfo calls do; a stop does not hold it back.
func (t *turn) bashPart(ctx context.Context, b BashBridge, toolCallID string, updates *jsjson.Object, stderr string) {
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), bridgeCallTimeout)
	defer cancel()
	_, _ = b.TurnBash(c, nodebridge.TurnBashRequest{Op: "part", TurnID: t.p.TurnID, ToolCallID: toolCallID, Updates: updates, Stderr: stderr})
}

// bashGateGo is bashApprovalGate; errBashGateNode leaves it to Node's.
func (t *turn) bashGateGo(ctx context.Context, b BashBridge, command, root, toolCallID string) error {
	if t.isAborted() {
		return &nativeToolError{Msg: "Generation stopped", Aborted: true}
	}
	// A subagent's gate (bashCtx set) sees executeAgent's tool context: its
	// thread, and isSubagent true, which decideWithoutAsking approves unless
	// a headless policy denies; whatever it does not approve goes to Node's
	// gate, which analyzes and asks inside the subagent's streaming context
	// (a Node-less run's, bashCtx.Local, is Go's: the card is the subagent
	// message's, through the run's bash_part events).
	sub := t.bashCtx != nil
	threadID := t.p.ThreadID
	if sub {
		threadID = t.bashCtx.ThreadID
	}
	meta := func() *jsonx.Object {
		m := jsonx.NewObject()
		m.Set("toolCallId", toolCallID)
		m.Set("command", command)
		m.Set("isSubagent", sub)
		if src := t.p.NativeTools.BashGate.Source; src != nil {
			m.Set("source", *src)
		}
		return m
	}
	peek := jsonx.NewObject()
	peek.Set("source", "bash")
	peek.Set("threadId", threadID)
	peek.Set("metadata", meta())
	peek.Set("title", "")
	peek.Set("message", "")
	if d, ok := t.r.Approvals.Decide(toolapproval.InputFrom(peek)); ok && d.Approved {
		return nil
	}
	if sub && !t.bashCtx.Local {
		return gateNodeBecause("subagent")
	}
	a, err := t.bashAnalyze(ctx, command, root)
	if err != nil {
		if errors.Is(err, errBashGateNode) {
			return err
		}
		return gateNodeBecause("analysis")
	}
	if !a.needsPermission || bashSkipsCardForRisk(a, t.bashAskOnlyForHighRisk()) {
		return nil
	}
	t.bashPart(ctx, b, toolCallID, jsjson.Obj("state", "approval-requested"), "")

	typ := "warning"
	if a.riskLevel == "high" {
		typ = "danger"
	}
	md := meta()
	md.Set("riskLevel", a.riskLevel)
	// Why the card asks (bashApprovalGate's metadata): the tool model's
	// description, a local rule for risky commands, or no check at all.
	md.Set("description", a.description)
	md.Set("mightModifyFiles", a.mightModifyFiles)
	md.Set("basis", bashAnalysisBasis(a, command, root))
	in := jsonx.NewObject()
	in.Set("source", "bash")
	in.Set("title", "Allow Bash Command?")
	in.Set("message", bashApprovalMessage(a, command))
	in.Set("confirmLabel", "Allow")
	in.Set("cancelLabel", "Deny")
	in.Set("type", typ)
	in.Set("threadId", threadID)
	in.Set("metadata", md)
	d := t.r.Approvals.Request(ctx, toolapproval.InputFrom(in))
	pd := bashPersistedDecision(d, time.Now())
	var denied *nativeToolError
	if d.Approved {
		t.bashPart(ctx, b, toolCallID, jsjson.Obj("state", "approval-responded", "approvalDecision", pd), "")
	} else {
		msg := bashDenialMessage(d)
		t.bashPart(ctx, b, toolCallID, jsjson.Obj("state", "permission-denied", "errorText", msg, "approvalDecision", pd), msg+"\n")
		denied = &nativeToolError{Msg: msg}
	}
	if t.isAborted() {
		return &nativeToolError{Msg: "Generation stopped", Aborted: true}
	}
	t.mu.Lock()
	t.approvals[toolCallID] = pd.Clone()
	t.mu.Unlock()
	if denied != nil {
		return denied
	}
	return nil
}
