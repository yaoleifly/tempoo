package workspaces

// B63: the git routes that ask the tool model —
// POST /api/workspaces/:id/git/generate-commit-message (server.ts
// generateCommitMessage) and POST …/git/conflicts/resolve-ai and
// …/resolve-all-ai (resolveConflictWithAI / resolveAllConflictsWithAI and
// electron/conflictResolver.ts). The tool model is getEffectiveToolModel
// (toolmodel), the call getAIModelByProviderId + generateText (toolgen);
// a provider toolgen does not build (plugin providers, other types) is
// Node's, and so is the whole route.
//
// resolve-all-ai asks the model once per conflicted file before it writes
// any of them, as Node does; toolgen refuses a request it cannot send on
// the first one, so a deferral never repeats a call that already left.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// commitMessageLanguages is commitMessagePrompt.ts COMMIT_MESSAGE_LANGUAGES:
// the description's language is its own setting (Settings → Git →
// git.commitMessageLanguage), not the app's; English when unset or unknown.
var commitMessageLanguages = map[string]string{
	"en":    "English",
	"zh":    "Simplified Chinese",
	"zh-TW": "Traditional Chinese",
	"ja":    "Japanese",
	"ko":    "Korean",
}

// commitMessageLanguage is commitMessageLanguageFromSettingsJson over the
// stored settings row; "" when unset or unreadable.
func commitMessageLanguage(ctx context.Context, db *sql.DB) string {
	if db == nil {
		return ""
	}
	var raw sql.NullString
	if db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw) != nil || !raw.Valid || raw.String == "" {
		return ""
	}
	var v struct {
		Git *struct {
			CommitMessageLanguage any `json:"commitMessageLanguage"`
		} `json:"git"`
	}
	if json.Unmarshal([]byte(raw.String), &v) != nil || v.Git == nil {
		return ""
	}
	l, _ := v.Git.CommitMessageLanguage.(string)
	return l
}

// poweredByTrailer is commitMessagePrompt.ts POWERED_BY_TRAILER: a
// generated commit message ends with it while Settings → Git → Powered by
// Alma badge (git.poweredByAlma) is on (Discord: 周一凡).
const poweredByTrailer = "Powered-by: Alma <https://alma.now>"

// poweredByAlma is poweredByAlmaFromSettingsJson over the stored settings
// row: true only when git.poweredByAlma is true.
func poweredByAlma(ctx context.Context, db *sql.DB) bool {
	if db == nil {
		return false
	}
	var raw sql.NullString
	if db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw) != nil || !raw.Valid || raw.String == "" {
		return false
	}
	var v struct {
		Git *struct {
			PoweredByAlma any `json:"poweredByAlma"`
		} `json:"git"`
	}
	if json.Unmarshal([]byte(raw.String), &v) != nil || v.Git == nil {
		return false
	}
	on, _ := v.Git.PoweredByAlma.(bool)
	return on
}

// withPoweredBy is commitMessagePrompt.ts withPoweredBy.
func withPoweredBy(message string, on bool) string {
	if !on || message == "" || strings.Contains(message, poweredByTrailer) {
		return message
	}
	return message + "\n\n" + poweredByTrailer
}

// commitMessageInstructions is buildCommitMessageInstructions.
func commitMessageInstructions(language string) string {
	name := commitMessageLanguages[language]
	if name == "" {
		name = "English"
	}
	rule := "- Write the description in English"
	if name != "English" {
		rule = "- Write the description in " + name + `; keep the type and scope as the English keywords (e.g. "fix(auth): …" followed by ` + name + " text)"
	}
	return `You are a helpful assistant that generates concise git commit messages following the Conventional Commits specification.

Format: <type>(<optional scope>): <description>

Types: feat, fix, docs, style, refactor, perf, test, build, ci, chore, revert

Rules:
` + rule + `
- Use imperative mood ("add" not "added")
- Keep the first line under 72 characters
- Be specific but concise
- Do NOT include quotes around the message
- Do NOT include any explanation, just output the commit message directly
- If changes span multiple areas, focus on the most significant change`
}

// Append the user's instructions without changing the default prompt when unset.
func withCommitInstructions(instructions, own string) string {
	if own == "" {
		return instructions
	}
	return instructions + "\n\nThe user's own instructions; where they disagree with the rules above, follow these, and still output only the commit message:\n" + own
}

const conflictInstructions = `You are an expert software engineer helping to resolve git merge conflicts.

Your task is to analyze the conflict and produce a resolved version that:
1. Preserves the intent of both changes when possible
2. Makes logical sense in the context of the codebase
3. Maintains code correctness and consistency
4. Follows the existing code style

IMPORTANT:
- Output ONLY the resolved file content, nothing else
- Do NOT include conflict markers (<<<<<<, ======, >>>>>>)
- Do NOT include any explanation in the output
- The output should be the exact content that should be written to the file

After the resolved content, on a new line starting with "---EXPLANATION---", provide:
1. A brief explanation of how you resolved the conflict
2. Your confidence level: HIGH (obvious resolution), MEDIUM (reasonable but review recommended), LOW (complex conflict, careful review needed)

Format:
[resolved file content here]
---EXPLANATION---
[your explanation]
CONFIDENCE: [HIGH|MEDIUM|LOW]`

// toolModelError is one of the errors Node throws (or answers 400 with)
// before any model is asked.
type toolModelError struct{ msg string }

func (e *toolModelError) Error() string { return e.msg }

// toolModel is getEffectiveToolModel + parseModelString: the provider and
// model, a *toolModelError, or errDefer.
func (s *Service) toolModel() (providerID, modelID string, err error) {
	db := s.DB()
	if db == nil {
		return "", "", errDefer
	}
	res, err := toolmodel.Resolve(db, false)
	if err != nil {
		return "", "", errDefer
	}
	m := res.Val("model")
	if !jsonx.Truthy(m) {
		return "", "", &toolModelError{"No tool model configured. Please configure a model in settings."}
	}
	str, ok := m.(string)
	if !ok {
		return "", "", errDefer // parseModelString on a non-string
	}
	providerID, modelID, ok = embeddings.ParseModelString(str)
	if !ok {
		return "", "", &toolModelError{"Invalid tool model format"}
	}
	return providerID, modelID, nil
}

const noToolProvider = "Tool model provider not found, disabled, or not authenticated"

// ask is getAIModelByProviderId + generateText: errDefer for a model Go
// does not build or a request it would not send.
func (s *Service) ask(ctx context.Context, providerID, modelID, instructions, prompt string, maxOutputTokens *int) (string, error) {
	if s.Gen == nil {
		return "", errDefer
	}
	text, ok, err := s.Gen.TextMax(context.WithoutCancel(ctx), providerID, modelID, instructions, prompt, maxOutputTokens, toolgen.Usage{})
	if errors.Is(err, toolgen.ErrNode) {
		return "", errDefer
	}
	if err != nil {
		return "", err
	}
	if !ok {
		return "", &toolModelError{noToolProvider}
	}
	return text, nil
}

// errorMessage is `error.message || fallback`.
func errorMessage(err error, fallback string) string {
	if m := err.Error(); m != "" {
		return m
	}
	return fallback
}

// stripQuotes is .replace(/^["']|["']$/g, ”).
func stripQuotes(s string) string {
	if s != "" && (s[0] == '"' || s[0] == '\'') {
		s = s[1:]
	}
	if s != "" && (s[len(s)-1] == '"' || s[len(s)-1] == '\'') {
		s = s[:len(s)-1]
	}
	return s
}

func (s *Service) generateCommitMessage(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	// A remote workspace's staged diff is read on its host over ssh, as
	// Node's runWithWorkspaceHost scope does (G387).
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return err
	}
	providerID, modelID, err := s.toolModel()
	var tme *toolModelError
	if errors.As(err, &tme) {
		httpx.Error(w, r, 400, tme.msg)
		return nil
	}
	if err != nil {
		return err
	}
	// getAIModelByProviderId builds the model before the diff is read; a
	// missing provider is answered before git runs.
	if s.Gen == nil {
		return errDefer
	}
	if m, err := s.Gen.Model(r.Context(), providerID, modelID, toolgen.Usage{Off: true}); err != nil {
		return errDefer
	} else if m == nil {
		httpx.Error(w, r, 400, noToolProvider)
		return nil
	}
	_, g, err := s.gitReadWorkspace(w, r, db)
	if err != nil || g == nil {
		return err
	}
	diff, err := g.diff("", true)
	if err != nil {
		if errors.Is(err, errSpawn) {
			return errDefer
		}
		httpx.Error(w, r, 500, errorMessage(err, "Failed to generate commit message"))
		return nil
	}
	if jsonx.TrimJS(diff) == "" {
		httpx.Error(w, r, 400, "No staged changes to generate commit message for")
		return nil
	}
	const maxDiffLength = 8000
	if utf16Len(diff) > maxDiffLength {
		cut, ok := sliceUTF16(diff, maxDiffLength)
		if !ok {
			return errDefer
		}
		diff = cut + "\n\n... (diff truncated)"
	}
	instructions := withCommitInstructions(commitMessageInstructions(commitMessageLanguage(r.Context(), db)), g.settings().CommitInstructions)
	text, err := s.ask(r.Context(), providerID, modelID, instructions,
		"Generate a conventional commit message for these staged changes:\n\n"+diff, nil)
	if errors.Is(err, errDefer) {
		return errDefer
	}
	if err != nil {
		httpx.Error(w, r, 500, errorMessage(err, "Failed to generate commit message"))
		return nil
	}
	httpx.JSON(w, r, 200, obj("message", withPoweredBy(stripQuotes(jsonx.TrimJS(text)), poweredByAlma(r.Context(), db))))
	return nil
}

// conflictContext is `{ ...context, branchName: workspace.worktreeBranch ||
// undefined }` as conflictResolver reads it; ok=false for a value Go would
// not print as a template literal does.
type conflictContext struct {
	branch, target, prTitle, prDescription string
}

func readConflictContext(v any, worktreeBranch string) (conflictContext, bool) {
	c := conflictContext{branch: worktreeBranch}
	if c.branch == "" {
		c.branch = "unknown"
	}
	c.target = "main"
	o, isObj := jsonx.AsObject(v)
	if !isObj {
		// Spreading null, a primitive or an array leaves none of these keys.
		return c, true
	}
	field := func(k string) (string, bool) {
		x := o.Val(k)
		if !jsonx.Truthy(x) {
			return "", true
		}
		s, ok := x.(string)
		return s, ok
	}
	var ok bool
	var t string
	if t, ok = field("targetBranch"); !ok {
		return c, false
	}
	if t != "" {
		c.target = t
	}
	if c.prTitle, ok = field("prTitle"); !ok {
		return c, false
	}
	if c.prDescription, ok = field("prDescription"); !ok {
		return c, false
	}
	return c, true
}

func (c conflictContext) info() string {
	var title, desc string
	if c.prTitle != "" {
		title = "- PR Title: " + c.prTitle
	}
	if c.prDescription != "" {
		desc = "- PR Description: " + c.prDescription
	}
	return "\nContext:\n- Branch: " + c.branch + "\n- Target: " + c.target + "\n" + title + "\n" + desc + "\n"
}

// truncateConflict is truncate() in conflictResolver.ts.
func truncateConflict(s string) (string, bool) {
	const maxContentLength = 4000
	if utf16Len(s) <= maxContentLength {
		return s, true
	}
	cut, ok := sliceUTF16(s, maxContentLength)
	return cut + "\n... (content truncated)", ok
}

// conflictPrompt is resolveConflictWithAI's userPrompt.
func conflictPrompt(f *jsonx.Object, ctx conflictContext) (string, bool) {
	ok := true
	tr := func(k string) string {
		v, _ := f.Val(k).(string)
		t, good := truncateConflict(v)
		ok = ok && good
		return t
	}
	path, _ := f.Val("path").(string)
	base := ""
	if b, _ := f.Val("baseContent").(string); b != "" {
		base = "=== BASE VERSION (common ancestor) ===\n" + tr("baseContent")
	}
	p := "Resolve this merge conflict in file: " + path + "\n\n" + ctx.info() +
		"\n\n=== OURS VERSION (current branch) ===\n" + tr("oursContent") +
		"\n\n=== THEIRS VERSION (incoming changes) ===\n" + tr("theirsContent") +
		"\n\n" + base +
		"\n\n=== FILE WITH CONFLICT MARKERS ===\n" + tr("conflictMarkers") +
		"\n\nPlease resolve this conflict and output the complete resolved file content."
	return p, ok
}

// matchConfidence is explanation.match(/CONFIDENCE:\s*(HIGH|MEDIUM|LOW)/i):
// the match's byte range and the level, lowercased.
func matchConfidence(s string) (start, end int, level string, ok bool) {
	const key = "confidence:"
	for i := 0; i+len(key) <= len(s); i++ {
		if !asciiFoldPrefix(s[i:], key) {
			continue
		}
		j := i + len(key)
		for j < len(s) {
			r, size := utf8.DecodeRuneInString(s[j:])
			if !jsonx.IsJSSpace(r) {
				break
			}
			j += size
		}
		for _, l := range []string{"high", "medium", "low"} {
			if asciiFoldPrefix(s[j:], l) {
				return i, j + len(l), l, true
			}
		}
	}
	return 0, 0, "", false
}

// asciiFoldPrefix is a case-insensitive prefix test as a non-unicode /i
// regex makes it (ASCII letters only).
func asciiFoldPrefix(s, lowerPrefix string) bool {
	if len(s) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		c := s[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerPrefix[i] {
			return false
		}
	}
	return true
}

// parseResolution is the response parsing in resolveConflictWithAI.
func parseResolution(path, text string) *jsonx.Object {
	const sep = "---EXPLANATION---"
	resolved := ""
	explanation := "AI resolved the conflict"
	confidence := "medium"
	if i := strings.Index(text, sep); i >= 0 {
		resolved = jsonx.TrimJS(text[:i])
		part := jsonx.TrimJS(text[i+len(sep):])
		if a, b, level, ok := matchConfidence(part); ok {
			confidence = level
			explanation = jsonx.TrimJS(part[:a] + part[b:])
		} else {
			explanation = part
		}
	} else {
		resolved = jsonx.TrimJS(text)
	}
	return obj("filePath", path, "resolvedContent", resolved, "explanation", explanation, "confidence", confidence)
}

// resolveOne is resolveConflictWithAI(file, context).
func (s *Service) resolveOne(ctx context.Context, f *jsonx.Object, cc conflictContext) (*jsonx.Object, error) {
	providerID, modelID, err := s.toolModel()
	if err != nil {
		return nil, err
	}
	prompt, ok := conflictPrompt(f, cc)
	if !ok {
		return nil, errDefer
	}
	maxTokens := 8000
	text, err := s.ask(ctx, providerID, modelID, conflictInstructions, prompt, &maxTokens)
	if err != nil {
		return nil, err
	}
	path, _ := f.Val("path").(string)
	return parseResolution(path, text), nil
}

// conflictTargets checks, before anything is asked, that each file's
// resolution can be written the way Node's resolveConflict would decide.
func conflictTargets(root string, files []any) bool {
	for _, f := range files {
		p, _ := f.(*jsonx.Object).Val("path").(string)
		if _, _, unsure := containedPath(root, p, false, followAll); unsure {
			return false
		}
	}
	return true
}

// applyResolution is gitService.resolveConflict; the error is Node's
// thrown message.
func applyResolution(g *git, root, filePath, content string) (error, bool) {
	if g.rfs != nil {
		// A remote workspace (G389): written through its host daemon.
		full, ok := remoteEntry(root, filePath, false)
		if !ok {
			return errors.New("Access denied: path traversal detected"), true
		}
		if err := g.rfs.writeFile(full, []byte(content)); err != nil {
			return err, true
		}
		if _, err := g.run("add", "--", filePath); err != nil {
			return err, true
		}
		return nil, true
	}
	full, inside, unsure := containedPath(root, filePath, false, followAll)
	if unsure {
		return nil, false
	}
	if !inside || isRoot(root, full) {
		return errors.New("Access denied: path traversal detected"), true
	}
	if err := os.WriteFile(full, []byte(content), 0o666); err != nil {
		return errors.New(nodeErr(err, "open", full)), true
	}
	if _, err := g.run("add", "--", filePath); err != nil {
		return err, true
	}
	return nil, true
}

func (s *Service) resolveConflictAI(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	b, ok := reqBody(r, raw, over)
	if !ok {
		return errDefer
	}
	ws, g, err := s.gitFilesWorkspace(w, r, db) // G389: a remote one too
	if err != nil || g == nil {
		return err
	}
	cc, ok := readConflictContext(b.Val("context"), ws.str("worktreeBranch"))
	if !ok {
		return errDefer
	}
	list, err := g.conflicts()
	if err != nil {
		return errDefer // a git that could not start
	}
	filePath, isStr := b.Val("filePath").(string)
	var file *jsonx.Object
	for _, c := range list {
		if o := c.(*jsonx.Object); isStr && o.Val("path") == filePath {
			file = o
			break
		}
	}
	if file == nil {
		httpx.Error(w, r, 404, "Conflict not found for the specified file")
		return nil
	}
	if g.rfs == nil && !conflictTargets(g.cwd, []any{file}) {
		return errDefer
	}
	res, err := s.resolveOne(r.Context(), file, cc)
	if errors.Is(err, errDefer) {
		return errDefer
	}
	if err != nil {
		httpx.Error(w, r, 500, errorMessage(err, "Failed to resolve conflict with AI"))
		return nil
	}
	content, _ := res.Val("resolvedContent").(string)
	if err, ok := applyResolution(g, ws.Path(), filePath, content); !ok {
		return errDefer
	} else if err != nil {
		httpx.Error(w, r, 500, errorMessage(err, "Failed to resolve conflict with AI"))
		return nil
	}
	httpx.JSON(w, r, 200, res)
	return nil
}

func (s *Service) resolveAllConflictsAI(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db("remote_hosts")
	if db == nil {
		return errDefer
	}
	b, ok := reqBody(r, raw, over)
	if !ok {
		return errDefer
	}
	ws, g, err := s.gitFilesWorkspace(w, r, db) // G389: a remote one too
	if err != nil || g == nil {
		return err
	}
	list, err := g.conflicts()
	if err != nil {
		return errDefer
	}
	if len(list) == 0 {
		httpx.JSON(w, r, 200, obj("results", []any{}, "message", "No conflicts to resolve"))
		return nil
	}
	cc, ok := readConflictContext(b.Val("context"), ws.str("worktreeBranch"))
	if !ok || (g.rfs == nil && !conflictTargets(g.cwd, list)) {
		return errDefer
	}
	results := make([]any, 0, len(list))
	for _, c := range list {
		f := c.(*jsonx.Object)
		res, err := s.resolveOne(r.Context(), f, cc)
		if errors.Is(err, errDefer) {
			return errDefer
		}
		if err != nil {
			path, _ := f.Val("path").(string)
			markers, _ := f.Val("conflictMarkers").(string)
			res = obj("filePath", path, "resolvedContent", markers, "explanation", "Failed to resolve: "+err.Error(), "confidence", "low")
		}
		results = append(results, res)
	}
	for _, x := range results {
		res := x.(*jsonx.Object)
		content, _ := res.Val("resolvedContent").(string)
		if res.Val("confidence") == "low" && strings.Contains(content, "<<<<<<<") {
			continue
		}
		path, _ := res.Val("filePath").(string)
		if err, ok := applyResolution(g, ws.Path(), path, content); !ok {
			return errDefer
		} else if err != nil {
			httpx.Error(w, r, 500, errorMessage(err, "Failed to resolve conflicts with AI"))
			return nil
		}
	}
	httpx.JSON(w, r, 200, obj("results", results))
	return nil
}
