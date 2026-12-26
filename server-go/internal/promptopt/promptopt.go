// Package promptopt is POST /api/prompt/optimize in Go: server.ts
// optimizePrompt over electron/prompt-optimize.ts. Rewrites a composer
// draft prompt using the tool model (falling back to the request's model,
// thread model, default model, or first available chat model) with minimal
// thinking effort (respecting settings.toolModel.thinking).
package promptopt

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// Group is the route group's kill-switch name.
const Group = "prompt"

// MaxChars is PROMPT_OPTIMIZE_MAX_CHARS (UTF-16 code units, matching JS String.length).
const MaxChars = 24_000

const (
	noModelMessage = "No model configured. Please configure a model in settings."
	timeoutMessage = "The operation was aborted due to timeout"
)

// optimizeTimeout is PROMPT_OPTIMIZE_TIMEOUT_MS (a test seam).
var optimizeTimeout = 45 * time.Second

// Mode is the composer target mode ('chat' or 'herdr').
type Mode string

const (
	ModeChat  Mode = "chat"
	ModeHerdr Mode = "herdr"
)

const baseInstructions = `You are a prompt optimizer. Rewrite the user's draft prompt to make it clearer, better structured, more specific, and easier for an AI assistant to execute accurately, while faithfully preserving the user's original intent, requirements, and constraints.

Rules:
- Always output in the EXACT SAME LANGUAGE as the user's input (Chinese in → Chinese out, English in → English out; preserve mixed-language phrasing where natural).
- Preserve ALL special tokens, references, commands, code, and identifiers VERBATIM — never alter, translate, drop, or escape:
  - Alma inline reference tokens: @[label](alma://...)
  - Mentions and skills: @file, @path, @agent, $skill
  - Slash commands: /command and their arguments
  - File paths, URLs, code blocks, inline code, error messages, variable and symbol names
- Do NOT answer, fulfill, or converse with the prompt — only rewrite the prompt itself.
- Keep concise prompts concise: match the scope of the original draft and do NOT bloat a simple one-sentence question into a long essay.
- Add structure (bullet points, numbered steps, expected output format, or clarifying constraints) only when it genuinely improves clarity.
- Output ONLY the optimized prompt text — no preamble ("Sure, here is..."), no meta-commentary, no wrapping quotes, and no outer markdown code fence unless the original prompt itself starts with one.`

const herdrSuffix = `
- Target context: this prompt will be sent to a coding agent working in a repository workspace; keep instructions direct, concrete, and engineering-focused.`

// Instructions returns the system instructions for mode (matches promptOptimizeInstructions).
func Instructions(mode Mode) string {
	if mode == ModeHerdr {
		return baseInstructions + herdrSuffix
	}
	return baseInstructions
}

// Input is the validated request payload.
type Input struct {
	Prompt   string
	Model    string
	ThreadID string
	Mode     Mode
}

// loneSurrogate matches \uD8xx–\uDFxx escapes that Go strings cannot faithfully carry like JS.
var loneSurrogate = lazyre.New(`\\u[dD][89a-fA-F]`)

func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

// ParseInput mirrors promptOptimizeInput over a JSON object body.
// ok is false only when capping at MaxChars would split a UTF-16 surrogate pair.
func ParseInput(body *jsonx.Object) (Input, bool) {
	if body == nil {
		return Input{}, true
	}
	rawPrompt, isStr := body.Val("prompt").(string)
	if !isStr {
		return Input{}, true
	}
	trimmed := jsonx.TrimJS(rawPrompt)
	if trimmed == "" {
		return Input{}, true
	}
	if utf16Len(trimmed) > MaxChars {
		u := utf16.Encode([]rune(trimmed))
		if c := u[MaxChars-1]; c >= 0xD800 && c < 0xDC00 {
			return Input{}, false
		}
		trimmed = string(utf16.Decode(u[:MaxChars]))
	}
	in := Input{Prompt: trimmed, Mode: ModeChat}
	if m, ok := body.Val("model").(string); ok {
		in.Model = jsonx.TrimJS(m)
	}
	if tid, ok := body.Val("threadId").(string); ok {
		in.ThreadID = jsonx.TrimJS(tid)
	}
	if mode, ok := body.Val("mode").(string); ok && mode == string(ModeHerdr) {
		in.Mode = ModeHerdr
	}
	return in, true
}

var (
	outerFenceOpen  = lazyre.New("(?i)^```(?:markdown|md|text|txt|prompt)?[ \t]*\r?\n")
	outerFenceClose = lazyre.New("\r?\n```[ \t]*$")
	innerFenceLine  = lazyre.New("(?:^|\r?\n)```")
	quotePairs      = [][2]string{{`"`, `"`}, {"“", "”"}, {"「", "」"}, {"'", "'"}}
)

// Output mirrors promptOptimizeOutput: unwraps an outer wrapper fence or quote pair
// only when the original did not use it and unwrapping cannot corrupt inner blocks.
func Output(answer, original string) string {
	text := jsonx.TrimJS(answer)
	origTrimmed := jsonx.TrimJS(original)

	if !strings.HasPrefix(origTrimmed, "```") {
		openLoc := outerFenceOpen.FindStringIndex(text)
		closeLoc := outerFenceClose.FindStringIndex(text)
		if openLoc != nil && closeLoc != nil && openLoc[1] <= closeLoc[0] {
			inner := text[openLoc[1]:closeLoc[0]]
			if !innerFenceLine.MatchString(inner) {
				text = jsonx.TrimJS(inner)
			}
		}
	}

	for _, p := range quotePairs {
		if utf16Len(text) >= 2 && strings.HasPrefix(text, p[0]) && strings.HasSuffix(text, p[1]) && !strings.HasPrefix(origTrimmed, p[0]) {
			inner := text[len(p[0]) : len(text)-len(p[1])]
			if !strings.Contains(inner, p[1]) {
				text = jsonx.TrimJS(inner)
			}
		}
	}

	if text == "" {
		return original
	}
	return text
}

// Service answers POST /api/prompt/optimize.
type Service struct {
	DB            func() *sql.DB
	Gen           *toolgen.Service
	FallbackModel func(ctx context.Context, threadID, preferred string) (model string, deferWhy string)
}

// Register adds POST /api/prompt/optimize.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodPost, "/api/prompt/optimize", Group, true, s.optimize)
}

func (s *Service) resolveModel(ctx context.Context, db *sql.DB, in Input) (providerID, modelID string, deferNode bool) {
	tried := map[string]bool{}
	tryCandidate := func(raw string) (string, string, bool, bool) {
		cand := jsonx.TrimJS(raw)
		if cand == "" || tried[cand] {
			return "", "", false, false
		}
		tried[cand] = true
		pid, mid, ok := embeddings.ParseModelString(cand)
		if !ok {
			return "", "", false, false
		}
		m, err := s.Gen.Model(ctx, pid, mid, toolgen.Usage{Off: true})
		if err != nil {
			// Provider type handled in Node (e.g. plugin provider or ACP).
			return "", "", false, true
		}
		if m == nil {
			return "", "", false, false
		}
		return pid, mid, true, false
	}

	// 1. Effective tool model (configured or auto-detected).
	res, err := toolmodel.Resolve(db, false)
	if err != nil {
		return "", "", true
	}
	if tm := res.Val("model"); jsonx.Truthy(tm) {
		str, isStr := tm.(string)
		if !isStr {
			return "", "", true
		}
		if pid, mid, ok, deferIt := tryCandidate(str); deferIt {
			return "", "", true
		} else if ok {
			return pid, mid, false
		}
	}

	// 2. Request's explicit model.
	if in.Model != "" {
		if pid, mid, ok, deferIt := tryCandidate(in.Model); deferIt {
			return "", "", true
		} else if ok {
			return pid, mid, false
		}
	}

	// 3. Automated turn fallback chain (preferred / thread model / defaultModel / recent / first enabled).
	if s.FallbackModel != nil {
		fb, why := s.FallbackModel(ctx, in.ThreadID, in.Model)
		if why != "" {
			return "", "", true
		}
		if fb != "" {
			if pid, mid, ok, deferIt := tryCandidate(fb); deferIt {
				return "", "", true
			} else if ok {
				return pid, mid, false
			}
		}
	}

	return "", "", false
}

func (s *Service) optimize(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	var body *jsonx.Object
	if len(raw) > 0 || over {
		b, ok := httpx.JSONBody(r, raw, over)
		if !ok || loneSurrogate.Match(raw) {
			return httpx.ErrDefer
		}
		body = b
	}
	in, ok := ParseInput(body)
	if !ok {
		return httpx.ErrDefer
	}
	if in.Prompt == "" {
		httpx.Error(w, r, http.StatusBadRequest, "prompt is required")
		return nil
	}
	var db *sql.DB
	if s.DB != nil {
		db = s.DB()
	}
	if db == nil || s.Gen == nil {
		return httpx.ErrDefer
	}

	providerID, modelID, deferNode := s.resolveModel(r.Context(), db, in)
	if deferNode {
		return httpx.ErrDefer
	}
	if providerID == "" || modelID == "" {
		httpx.Error(w, r, http.StatusBadRequest, noModelMessage)
		return nil
	}

	ctx, cancel := context.WithTimeout(r.Context(), optimizeTimeout)
	defer cancel()

	var threadID *string
	if in.ThreadID != "" {
		tid := in.ThreadID
		threadID = &tid
	}
	answer, ok, err := s.Gen.Text(ctx, providerID, modelID, Instructions(in.Mode), in.Prompt, toolgen.Usage{
		Purpose:      "tool",
		ThreadID:     threadID,
		MinReasoning: true,
	})
	if errors.Is(err, toolgen.ErrNode) {
		return httpx.ErrDefer
	}
	if err != nil {
		if errors.Is(r.Context().Err(), context.Canceled) {
			httpx.Error(w, r, 499, "Request cancelled")
			return nil
		}
		msg := err.Error()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			msg = timeoutMessage
		}
		if msg == "" {
			msg = "Failed to optimize prompt"
		}
		httpx.Error(w, r, http.StatusInternalServerError, msg)
		return nil
	}
	if !ok {
		httpx.Error(w, r, http.StatusBadRequest, noModelMessage)
		return nil
	}

	out := jsonx.NewObject()
	out.Set("prompt", Output(answer, in.Prompt))
	out.Set("model", providerID+":"+modelID)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}
