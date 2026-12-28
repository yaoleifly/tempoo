package afterturn

// G12: analyzeAndExtractSkill past its gate (server.ts) with
// electron/skill-extraction.ts's analyzeConversationForSkill,
// generateSkillContent, saveExtractedSkill and buildConversationSummary,
// for a Go turn. Everything Go cannot read as Node does (a row with a lone
// surrogate, a part Node's summary would throw on or stringify, a summary
// cut that splits a surrogate pair, the skills cache, the tool model) is
// checked before the first log line, frame or request, and sends the step
// to Node (errNode). After that, a failure takes the path Node's catch
// takes: the analyzed stamp is written and nothing else.
//
// Known divergences: the analysis prompt's existing skills are Go's skills
// cache (internal/skills: its last load, refreshed without a workspace
// after a save), which stands in for Node's; Node's cache is refreshed
// through the skills bridge after a save (its refresh effect also reindexes
// the skill bodies). A model answer escaping a lone surrogate parses to
// U+FFFD.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/skills"
	"github.com/yetone/alma/server-go/internal/toolgen"
)

var errSkillNode = errors.New("Node runs it")

// extractSkill is analyzeAndExtractSkill from its "Starting analysis" log
// on; an error means nothing was logged, sent or written.
func (s *Service) extractSkill(ctx context.Context, threadID, messageID string, g gate) error {
	start := time.Now()
	db := s.DB()
	if db == nil {
		return errSkillNode
	}
	messages, err := threadMessages(ctx, db, threadID)
	if err != nil {
		return fmt.Errorf("messages: %w", err)
	}
	summary, ok := buildConversationSummary(messages)
	if !ok {
		return errors.New("summary")
	}
	inOrder, sorted, err := s.Skills.Cache(ctx)
	if err != nil {
		return fmt.Errorf("cache: %w", err)
	}
	// The tool model as analyzeConversationForSkill will read it, silently:
	// a provider Go cannot build is Node's before anything happens.
	if _, _, _, err := s.toolModel(ctx, db, toolModelSkips{}); err != nil {
		return errors.New("tool model")
	}

	log.Printf("[SkillExtraction] Starting analysis for thread %s (%d cumulative tool calls, %s since last analysis)",
		threadID, g.total, jsNum(float64(g.total)-g.last))
	analyzedAt := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")

	progress := func(stage, message string, extracted *jsonx.Object) {
		data := jsonx.NewObject()
		data.Set("threadId", threadID)
		data.Set("messageId", messageID)
		data.Set("stage", stage)
		data.Set("message", message)
		if extracted != nil {
			data.Set("extractedSkill", extracted)
		}
		if err := s.Broadcast(ctx, "skill_extraction_progress", data); err != nil {
			log.Printf("[after-turn] skill_extraction_progress: %v", err)
		}
	}
	analysisMetadata := func() *jsonx.Object {
		m := jsonx.NewObject()
		m.Set("skillExtractionAnalyzed", true)
		m.Set("skillExtractionAnalyzedAt", analyzedAt)
		m.Set("skillExtractionToolCallCount", float64(g.total))
		return m
	}
	stamp := func() { s.writeQuiet(ctx, threadID, messageID, analysisMetadata()) }

	// Phase 1: the analysis.
	analysis, err := s.analyzeForSkill(ctx, db, summary, g.total, sorted, progress)
	if err != nil {
		// The provider's request is Node's (toolgen.ErrNode): nothing was
		// sent; Node runs the step again from its gate.
		return err
	}
	if analysis == nil || !jsonx.Truthy(analysis.Val("worthy")) {
		why := "analysis failed"
		if analysis != nil && jsonx.Truthy(analysis.Val("reasoning")) {
			why = jsonx.ToString(analysis.Val("reasoning"))
		}
		log.Printf("[SkillExtraction] Not worthy: %s", why)
		progress("skipped", "No reusable patterns found", nil)
		stamp()
		return nil
	}

	// Phase 2: an existing skill to update.
	var existingContent, existingPath string
	if u := analysis.Val("existingSkillToUpdate"); jsonx.Truthy(u) {
		name, isStr := u.(string)
		if !isStr {
			log.Printf("[SkillExtraction] Failed: TypeError: name.toLowerCase is not a function")
			stamp()
			return nil
		}
		want := jsonx.TrimJS(jsLower(name))
		for _, sk := range inOrder {
			if n, _ := sk.Val("name").(string); jsLower(n) == want {
				if sk.Val("source") == "bundled" && skills.Pinned(n) {
					log.Printf("[SkillExtraction] Not worthy: %s is a built-in skill that stays as it is", n)
					progress("skipped", "No reusable patterns found", nil)
					stamp()
					return nil
				}
				existingContent = skills.FullContent(sk)
				existingPath, _ = sk.Val("path").(string)
				break
			}
		}
	}

	// Phase 3: the SKILL.md content.
	content := s.generateSkillContent(ctx, db, summary, analysis, existingContent, progress)
	if content == "" {
		log.Print("[SkillExtraction] Failed to generate skill content")
		stamp()
		return nil
	}

	// Phase 4, unless the user saves extracted skills automatically
	// (skillExtraction.autoSave): a suggestion on the message, which its
	// card creates or dismisses (POST /api/skill-suggestions/:id); nothing
	// is written to the skills folder until then (Discord: Lifesign — the
	// skill was created behind the user's back).
	if !skillAutoSave(db) {
		sug := jsonx.NewObject()
		sug.Set("suggested", true)
		sug.Set("name", tmpl(analysis, "skillName"))
		sug.Set("description", tmpl(analysis, "skillDescription"))
		sug.Set("content", content)
		sug.Set("existingPath", existingPath)
		action := "created"
		if existingPath != "" {
			action = "updated"
		}
		sug.Set("action", action)
		patch := analysisMetadata()
		patch.Set("extractedSkill", sug.Clone())
		// The card's Create reads the suggestion back from the row, so a
		// card is shown only for one that is stored: a row Go hands to Node
		// for the broadcast (an image or file part) is written quietly here
		// when Node is not there to write it (Discord: tangcuyu — Create
		// answered 409 "No skill suggestion on this message").
		if !s.write(ctx, threadID, messageID, patch) && !s.storeQuiet(ctx, messageID, patch) {
			log.Printf("[SkillExtraction] Suggestion for message %s not stored", messageID)
			progress("skipped", "No reusable patterns found", nil)
			return nil
		}
		progress("suggested", "Suggested skill: "+tmpl(analysis, "skillName"), sug)
		log.Printf("[SkillExtraction] Suggested skill \"%s\"", tmpl(analysis, "skillName"))
		return nil
	}

	// Phase 4: the save.
	extracted := s.saveExtractedSkill(ctx, analysis, content, existingPath, threadSkillsWorkspace(ctx, db, threadID), progress)
	if extracted == nil {
		stamp()
		return nil
	}
	log.Printf("[SkillExtraction] Successfully %s skill \"%s\" in %.2fs",
		jsonx.ToString(extracted.Val("action")), tmpl(extracted, "name"), time.Since(start).Seconds())
	patch := analysisMetadata()
	patch.Set("extractedSkill", extracted.Clone())
	s.write(ctx, threadID, messageID, patch)
	s.Skills.BroadcastRefreshed()
	return nil
}

// storeQuiet is Go's quiet write alone: whether patch is now in the row.
func (s *Service) storeQuiet(ctx context.Context, messageID string, patch *jsonx.Object) bool {
	if s.WriteQuiet == nil {
		return false
	}
	ok, err := s.WriteQuiet(ctx, messageID, patch)
	return err == nil && ok
}

// writeQuiet is databaseService.updateMessageMetadata alone, in Go or (an
// after-turn-write with quiet) in Node.
func (s *Service) writeQuiet(ctx context.Context, threadID, messageID string, patch *jsonx.Object) {
	if _, err := s.WriteQuiet(ctx, messageID, patch); err == nil {
		return
	}
	body := jsonx.NewObject()
	body.Set("op", "after-turn-write")
	body.Set("threadId", threadID)
	body.Set("messageId", messageID)
	body.Set("patch", patch)
	body.Set("quiet", true)
	if _, err := s.Node(ctx, body); err != nil {
		log.Printf("[after-turn] message %s: Node's write failed: %v", messageID, err)
		return
	}
	log.Printf("[after-turn] message %s: written by Node", messageID)
}

// threadMessages is getMessagesByThreadId(threadId).map(m => m.message).
func threadMessages(ctx context.Context, db *sql.DB, threadID string) ([]*jsonx.Object, error) {
	rows, err := db.QueryContext(ctx, `SELECT "message" FROM "chat_messages" WHERE "thread_id" = ? ORDER BY "timestamp" ASC`, threadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*jsonx.Object
	for rows.Next() {
		var text sql.NullString
		if err := rows.Scan(&text); err != nil {
			return nil, err
		}
		if !text.Valid || loneEscape.MatchString(text.String) {
			return nil, errSkillNode
		}
		v, err := jsonx.Parse([]byte(text.String))
		if err != nil {
			return nil, err
		}
		o, ok := jsonx.AsObject(v)
		if !ok {
			return nil, errSkillNode
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// summaryLine is one part's line: kind "text" (with its role) or "tool".
type summaryLine struct {
	kind, role, text string
}

// summaryParts reads a message's parts as buildConversationSummary does;
// ok false where Node would throw (a null part) or stringify a non-string.
func summaryParts(msg *jsonx.Object) ([]summaryLine, bool) {
	parts := msg.Val("parts")
	if !jsonx.Truthy(parts) {
		return nil, true
	}
	list, ok := parts.([]any)
	if !ok {
		return nil, false
	}
	role := "Assistant"
	if msg.Val("role") == "user" {
		role = "User"
	}
	var out []summaryLine
	for _, p := range list {
		po, ok := jsonx.AsObject(p)
		if !ok {
			if p == nil {
				return nil, false // part.type of null throws
			}
			continue // a number's or a string's .type is undefined
		}
		if po.Val("type") == "text" && jsonx.Truthy(po.Val("text")) {
			t, ok := po.Val("text").(string)
			if !ok {
				return nil, false
			}
			out = append(out, summaryLine{"text", role, t})
			continue
		}
		if !isToolCallPart(po) {
			continue
		}
		name, ok := toolCallPartName(po)
		if !ok {
			return nil, false
		}
		if name != "" {
			out = append(out, summaryLine{"tool", role, name})
		}
	}
	return out, true
}

// toolCallPartName is skill-extraction.ts's toolCallPartName; ok false for
// a non-string name Node would stringify.
func toolCallPartName(po *jsonx.Object) (string, bool) {
	t, _ := po.Val("type").(string)
	pick := func(vs ...any) (string, bool) {
		for _, v := range vs {
			if jsonx.Truthy(v) {
				s, ok := v.(string)
				return s, ok
			}
		}
		return "", true
	}
	switch t {
	case "tool-invocation":
		var inv any
		if o, ok := jsonx.AsObject(po.Val("toolInvocation")); ok {
			inv = o.Val("toolName")
		}
		return pick(inv, po.Val("toolName"))
	case "dynamic-tool":
		return pick(po.Val("toolName"))
	}
	return strings.TrimPrefix(t, "tool-"), true
}

// cutU16 is s.length > n ? s.substring(0, n) + tail : s.
func cutU16(s string, n int, tail string) (string, bool) {
	if len(u16(s)) <= n {
		return s, true
	}
	head, ok := u16head(s, n)
	return head + tail, ok
}

// buildConversationSummary is skill-extraction.ts's: the last 8 messages in
// full, the earlier ones condensed; ok false where Node would throw or
// keep a lone surrogate.
func buildConversationSummary(messages []*jsonx.Object) (string, bool) {
	const recentCount = 8
	splitAt := len(messages) - recentCount
	if splitAt < 0 {
		splitAt = 0
	}
	earlier, recent := messages[:splitAt], messages[splitAt:]
	var sections []string
	if len(earlier) > 0 {
		var lines []string
		for _, m := range earlier {
			ps, ok := summaryParts(m)
			if !ok {
				return "", false
			}
			for _, p := range ps {
				if p.kind == "tool" {
					lines = append(lines, "[Tool: "+p.text+"]")
					continue
				}
				t, ok := cutU16(p.text, 300, "...")
				if !ok {
					return "", false
				}
				lines = append(lines, p.role+": "+t)
			}
		}
		if len(lines) > 0 {
			capped, ok := cutU16(strings.Join(lines, "\n"), 3000, "\n...")
			if !ok {
				return "", false
			}
			sections = append(sections, fmt.Sprintf("## Earlier Context (%d messages, condensed)\n\n%s", len(earlier), capped))
		}
	}
	if len(recent) > 0 {
		var lines []string
		for _, m := range recent {
			ps, ok := summaryParts(m)
			if !ok {
				return "", false
			}
			for _, p := range ps {
				if p.kind == "tool" {
					lines = append(lines, "**Tool:** "+p.text)
					continue
				}
				t, ok := cutU16(p.text, 3000, "...")
				if !ok {
					return "", false
				}
				lines = append(lines, "**"+p.role+":** "+t)
			}
		}
		sections = append(sections, fmt.Sprintf("## Recent Conversation (%d messages)\n\n%s", len(recent), strings.Join(lines, "\n\n")))
	}
	return cutU16(strings.Join(sections, "\n\n---\n\n"), 18000, "\n\n...(truncated)")
}

// tmpl is `${o[k]}`: String() of the value, "undefined" when missing.
func tmpl(o *jsonx.Object, k string) string {
	v, has := o.Get(k)
	if !has {
		return "undefined"
	}
	return jsonx.ToString(v)
}

// jsReplaceFirst is String.prototype.replace(pattern, replacement) with a
// string pattern: the first match, and the replacement's $$, $&, $` and $'.
func jsReplaceFirst(s, pattern, repl string) string {
	i := strings.Index(s, pattern)
	if i < 0 {
		return s
	}
	var b strings.Builder
	b.WriteString(s[:i])
	for j := 0; j < len(repl); j++ {
		if repl[j] != '$' || j+1 >= len(repl) {
			b.WriteByte(repl[j])
			continue
		}
		switch repl[j+1] {
		case '$':
			b.WriteByte('$')
		case '&':
			b.WriteString(pattern)
		case '`':
			b.WriteString(s[:i])
		case '\'':
			b.WriteString(s[i+len(pattern):])
		default:
			b.WriteByte('$')
			continue
		}
		j++
	}
	b.WriteString(s[i+len(pattern):])
	return b.String()
}

// analyzeForSkill is analyzeConversationForSkill: the parsed analysis, or
// nil where Node returns null; errSkillNode where the request is Node's.
func (s *Service) analyzeForSkill(ctx context.Context, db *sql.DB, summary string, toolCalls int, existing []*jsonx.Object, progress func(string, string, *jsonx.Object)) (*jsonx.Object, error) {
	pid, mid, ok, err := s.toolModel(ctx, db, toolModelSkips{
		"[SkillExtraction] No tool model available",
		"[SkillExtraction] Invalid tool model format",
		"[SkillExtraction] Tool model provider not available",
	})
	if err != nil || !ok {
		return nil, nil
	}
	progress("analyzing", "Analyzing conversation for reusable patterns...", nil)
	list := "(none)"
	if len(existing) > 0 {
		lines := make([]string, len(existing))
		for i, sk := range existing {
			lines[i] = "- " + tmpl(sk, "name") + ": " + tmpl(sk, "description")
		}
		list = strings.Join(lines, "\n")
	}
	system := jsReplaceFirst(skillAnalysisPrompt, "{existingSkills}", list)
	user := fmt.Sprintf("The following conversation involved %d tool calls. Analyze whether it contains a reusable workflow worth extracting as a skill.\n\n## Conversation:\n\n%s\n\nRespond with JSON only.", toolCalls, summary)
	text, ok, err := s.Gen.Text(ctx, pid, mid, system, user, toolgen.Usage{})
	if errors.Is(err, toolgen.ErrNode) || (err == nil && !ok) {
		return nil, errSkillNode
	}
	if err != nil {
		log.Printf("[SkillExtraction] Analysis failed: %v", err)
		return nil, nil
	}
	src, found := braceSpan(text)
	if !found {
		log.Print("[SkillExtraction] Failed to parse analysis response")
		return nil, nil
	}
	v, err := jsonx.Parse([]byte(src))
	if err != nil {
		log.Printf("[SkillExtraction] Analysis failed: SyntaxError: %v", err)
		return nil, nil
	}
	analysis, _ := jsonx.AsObject(v)
	if analysis == nil {
		return nil, nil
	}
	log.Printf("[SkillExtraction] Analysis: worthy=%s, name=\"%s\", reason=\"%s\"",
		tmpl(analysis, "worthy"), tmpl(analysis, "skillName"), tmpl(analysis, "reasoning"))
	return analysis, nil
}

func errOr(err error, fallback string) any {
	if err != nil {
		return err
	}
	return fallback
}

// braceSpan is text.match(/\{[\s\S]*\}/): from the first '{' to the last
// '}' after it.
func braceSpan(text string) (string, bool) {
	i := strings.IndexByte(text, '{')
	if i < 0 {
		return "", false
	}
	j := strings.LastIndexByte(text, '}')
	if j < i {
		return "", false
	}
	return text[i : j+1], true
}

var (
	fenceOpen  = lazyre.New("^```(?:markdown|md)?\n?")
	fenceClose = lazyre.New("\n?```$")
)

// generateSkillContent is skill-extraction.ts's: the SKILL.md text, or ""
// where Node returns null.
func (s *Service) generateSkillContent(ctx context.Context, db *sql.DB, summary string, analysis *jsonx.Object, existingContent string, progress func(string, string, *jsonx.Object)) string {
	pid, mid, ok, err := s.toolModel(ctx, db, toolModelSkips{})
	if err != nil || !ok {
		return ""
	}
	progress("extracting", "Crafting skill: "+tmpl(analysis, "skillName")+"...", nil)
	var user string
	if existingContent != "" && jsonx.Truthy(analysis.Val("existingSkillToUpdate")) {
		user = "Based on this conversation, UPDATE the existing skill \"" + tmpl(analysis, "existingSkillToUpdate") + "\".\n\n## Existing Skill Content:\n" +
			existingContent + "\n\n## New Conversation (contains improvements/additions):\n" + summary +
			"\n\n## Skill Details:\n- Name: " + tmpl(analysis, "skillName") + "\n- Description: " + tmpl(analysis, "skillDescription") +
			"\n\nGenerate the complete updated SKILL.md content. Merge the new knowledge with the existing skill, keeping what's still valid and adding what's new."
	} else {
		user = "Based on this conversation, create a new skill.\n\n## Conversation:\n" + summary +
			"\n\n## Skill Details:\n- Name: " + tmpl(analysis, "skillName") + "\n- Description: " + tmpl(analysis, "skillDescription") +
			"\n\nGenerate the complete SKILL.md content."
	}
	text, ok, err := s.Gen.Text(ctx, pid, mid, skillGenerationPrompt, user, toolgen.Usage{})
	if err != nil || !ok {
		log.Printf("[SkillExtraction] Content generation failed: %v", errOr(err, "the tool model went away"))
		return ""
	}
	content := jsonx.TrimJS(text)
	if strings.HasPrefix(content, "```") {
		content = fenceOpen.ReplaceAllString(content, "")
		if loc := fenceClose.FindStringIndex(content); loc != nil {
			content = content[:loc[0]]
		}
	}
	if !strings.HasPrefix(content, "---") {
		log.Print("[SkillExtraction] Generated content missing frontmatter")
		return ""
	}
	return content
}

// nodeJoin is path.join(dir, name): filepath.Join, keeping a trailing
// separator of name as Node's normalize does.
func nodeJoin(dir, name string) string {
	p := filepath.Join(dir, name)
	if name != "" && os.IsPathSeparator(name[len(name)-1]) && !os.IsPathSeparator(p[len(p)-1]) {
		p += string(filepath.Separator)
	}
	return p
}

// saveExtractedSkill is skill-extraction.ts's: the extractedSkill object,
// or nil where Node returns null.
func (s *Service) saveExtractedSkill(ctx context.Context, analysis *jsonx.Object, content, existingPath, workspacePath string, progress func(string, string, *jsonx.Object)) *jsonx.Object {
	progress("saving", "Saving skill: "+tmpl(analysis, "skillName")+"...", nil)
	fail := func(err any) *jsonx.Object {
		log.Printf("[SkillExtraction] Failed to save skill: %v", err)
		return nil
	}
	var dir, action string
	var copied bool // dir is a copy of a built-in skill made here
	if existingPath != "" && exists(existingPath) {
		var err error
		if dir, copied, err = s.Skills.Writable(ctx, existingPath); err != nil {
			return fail(err)
		}
		action = "updated"
	} else {
		personal, err := s.Skills.PersonalDir()
		if err != nil {
			return fail(err)
		}
		name, isStr := analysis.Val("skillName").(string)
		if !isStr {
			return fail(`TypeError [ERR_INVALID_ARG_TYPE]: The "path" argument must be of type string`)
		}
		dir = nodeJoin(personal, name)
		if exists(dir) {
			action = "updated"
		} else {
			if err := os.MkdirAll(dir, 0o777); err != nil {
				return fail(err)
			}
			action = "created"
		}
	}
	file := filepath.Join(dir, "SKILL.md")
	// A description holding ": " (its "Trigger: …" list) is quoted, so the
	// file reads as YAML everywhere (alma-releases#730).
	var previous []byte
	if action == "updated" {
		previous, _ = os.ReadFile(file)
	}
	if err := os.WriteFile(file, []byte(skills.SanitizeSkillMd(content)), 0o666); err != nil {
		if copied {
			_ = os.RemoveAll(dir)
		}
		return fail(err)
	}
	log.Printf("[SkillExtraction] %s skill at: %s", action, file)
	if err := s.Skills.Reload(ctx, workspacePath); err != nil {
		return fail(err)
	}
	_, sorted, err := s.Skills.Cache(ctx)
	if err != nil {
		return fail(err)
	}
	var saved *jsonx.Object
	for _, sk := range sorted {
		if p, _ := sk.Val("path").(string); p == dir || (p != "" && samePath(p, dir)) {
			saved = sk
			break
		}
	}
	if saved == nil {
		// A skill that doesn't load isn't left behind to fail every
		// reload: a new one goes, an update gets its old file back.
		log.Print("[SkillExtraction] Saved skill not found after refresh")
		if action == "created" || copied {
			_ = os.RemoveAll(dir)
		} else if previous != nil {
			_ = os.WriteFile(file, previous, 0o666)
		}
		_ = s.Skills.Reload(ctx, workspacePath)
		return nil
	}
	out := jsonx.NewObject()
	for _, k := range []string{"id", "name", "description"} {
		if v, has := saved.Get(k); has {
			out.Set(k, v)
		}
	}
	out.Set("path", dir)
	out.Set("action", action)
	msg := "Skill updated: " + tmpl(saved, "name")
	if action == "created" {
		msg = "New skill created: " + tmpl(saved, "name")
	}
	progress("done", msg, out)
	return out
}

// samePath: two spellings of one folder (a trailing separator, "/" against
// "\\" or a drive letter's case on Windows).
func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if a == b {
		return true
	}
	if filepath.Separator == '\\' {
		return strings.EqualFold(a, b)
	}
	return false
}

// threadSkillsWorkspace is the chat's workspace folder, which its turns
// load project skills from (prepareTurn's workspacePath); "" for none.
func threadSkillsWorkspace(ctx context.Context, db *sql.DB, threadID string) string {
	if db == nil || threadID == "" {
		return ""
	}
	var p sql.NullString
	err := db.QueryRowContext(ctx, `SELECT w."path" FROM "chat_threads" t JOIN "workspaces" w ON w."id" = t."workspace_id" WHERE t."id" = ? LIMIT 1`, threadID).Scan(&p)
	if err != nil || !p.Valid {
		return ""
	}
	return p.String
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
