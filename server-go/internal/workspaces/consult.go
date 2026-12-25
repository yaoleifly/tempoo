package workspaces

// B72: the project-card consultant and the card draft —
// GET/POST/DELETE /api/workspaces/:id/project-card/consult
// (electron/projectCardConsult.ts) and POST …/project-card/draft
// (server.ts). The transcript file, the prompt, the model chain
// (resolveConsultModel), compaction and the draft's JSON reading run here;
// the model is toolgen's.
//
// Node keeps, through electron/go-b72-bridge.ts: resolving the @-pointers
// (buildReferencedSection — the reference providers are Node's) and a
// draft proposal Go's propose leaves to Node. The whole request is Node's
// for a model toolgen does not build, a draft or options value Node would
// String() or throw on, a transcript file Go does not read as JSON.parse
// does, and a cut that would split a surrogate pair. A request toolgen
// refuses after the question was written puts the file back first.

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/botlane"
	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/refs"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

const (
	consultFile       = "project-card-consult.json"
	consultCompactAt  = 24000
	consultKeepRecent = 6
	consultMaxQ       = 8000
	consultMaxRefs    = 10
)

const consultFieldGuide = `Fields of a project card and what each one is for:
- brief — one or two sentences on what this project IS: its long-term purpose. Stable; rarely changes.
- focus — one sentence on where the work currently stands or should start next. Changes as the project moves.
- resume — pointers (alma:// URIs) to the threads/messages/objects to reopen when picking the project back up. Chosen with the @ picker. What each pointer (and any @-mention typed into brief/focus or the question) actually contains is listed under REFERENCED OBJECTS — use it to judge whether it is the right place to resume from.
Run configuration (applies to every thread in this project):
- preferredAgents ("residents") — managed agent profiles the main agent should prefer delegating to. A preference, not a restriction.
- preferredSkills — skills to favour in this project. A preference, not a restriction.
- defaultModel — provider:model applied when a thread is opened in this project (the person can still switch per thread).
- defaultReasoningEffort — one of: off, low, medium, high, xhigh, max. Empty means the model's own default.
- restricted.tools / restricted.mcpServers / restricted.models / restricted.agents / restricted.skills — ALLOW-LISTS: when a list is non-empty, only the listed items may be used in this project; an empty list means unrestricted. Tools that accompany an allowed tool are allowed with it (Bash → BashOutput/KillShell, Task → TaskOutput). This is a capability boundary, NOT a filesystem sandbox — a shell can still leave the folder.
- completionTemplates — named {name, condition} pairs: what "done" means for recurring kinds of work in this project (e.g. name "PR ready", condition "tests pass and CHANGELOG has an entry").`

const consultRules = `You are the project-card consultant inside Alma, a desktop AI agent app. A person is filling in the project card next to you and asks you things while they type.

Hard rules:
1. You ONLY explain, suggest and offer wording. You CANNOT fill in, tick, select or save anything, and you have no tool to do so. Never say you changed, set or saved something; when you suggest a value, say the person can put it in themselves.
2. Ground every suggestion in the field guide and the AVAILABLE OPTIONS listed below. Never invent a model, agent, skill, tool or MCP server that is not listed. If the list is empty or something is missing, say so.
3. Distinguish SAVED from DRAFT. The saved card/config is what Alma currently applies; the draft is what the person has typed but not saved. Treat your own earlier suggestions as suggestions, not as decisions — only what appears in the saved or draft state has been decided by the person.
4. Answer what was asked, concisely, in the language the person writes in. When they ask for wording, give it verbatim (ready to paste) and keep it short. Do not review every field unprompted.
5. Be honest about limits: the boundary is a capability allow-list, not a sandbox; preferences are not enforced.`

const compactInstructions = `You condense a consultation about a project card (its brief, focus, resume pointers and run configuration). Write a compact summary in the language of the conversation that keeps: (1) every trade-off the person CONFIRMED and why; (2) suggestions that were made but NOT confirmed, marked as such; (3) open questions still to decide. Plain text, no preamble, no markdown headings.`

const draftInstructions = `You draft project cards. Reply with ONLY a JSON object {"brief": string, "focus": string} — brief: one or two sentences on what this project IS (its long-term purpose); focus: one sentence on where the work currently stands or should start. Write in the same language as the hint (else the consultation, else the thread titles). No markdown, no extra keys.`

// ---- transcript ---------------------------------------------------------

// consultPath is transcriptPath; ok=false for a relative folder (Node's
// existsSync reads it against its own cwd).
func (s *Service) consultPath(ws *workspace) (string, bool) {
	p := ws.Path()
	if p != "" {
		if !filepath.IsAbs(p) {
			return "", false
		}
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return filepath.Join(p, ".alma", consultFile), true
		}
	}
	if s.DataDir == "" {
		return "", false
	}
	return filepath.Join(s.DataDir, "project-consults", ws.ID()+".json"), true
}

// transcript is a ConsultTranscript as readConsultTranscript returns it:
// the stored messages (kept as written) and summary.
type transcript struct {
	messages []*jsonx.Object
	summary  *jsonx.Object // nil: undefined
}

func (t *transcript) value() *jsonx.Object {
	msgs := make([]any, len(t.messages))
	for i, m := range t.messages {
		msgs[i] = m
	}
	o := obj("version", float64(1), "messages", msgs)
	if t.summary != nil {
		o.Set("summary", t.summary)
	}
	return o
}

// readTranscript is readConsultTranscript; ok=false for a file Go does not
// read as Node does (bad UTF-8, an escaped lone surrogate).
func readTranscript(file string) (*transcript, bool) {
	t := &transcript{}
	raw, err := os.ReadFile(file)
	if err != nil {
		if os.IsNotExist(err) || errors.Is(err, os.ErrNotExist) {
			return t, true
		}
		if st, serr := os.Stat(file); serr == nil && st.IsDir() {
			return t, true // EISDIR: no transcript yet
		}
		return nil, false
	}
	if !utf8.Valid(raw) || escapedSurrogate.Match(raw) || bytes.HasPrefix(raw, []byte("\xef\xbb\xbf")) {
		return nil, false
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		return t, true
	}
	p, _ := jsonx.AsObject(v)
	if p == nil {
		return t, true
	}
	list, isArr := p.Val("messages").([]any)
	if !isArr {
		return t, true
	}
	for _, e := range list {
		m, ok := jsonx.AsObject(e)
		if !ok {
			continue
		}
		role, _ := m.Val("role").(string)
		if _, isStr := m.Val("content").(string); !isStr || role != "user" && role != "assistant" {
			continue
		}
		t.messages = append(t.messages, m)
	}
	if sm, ok := jsonx.AsObject(p.Val("summary")); ok {
		if _, isStr := sm.Val("text").(string); isStr {
			t.summary = sm
		}
	}
	return t, true
}

func writeTranscript(file string, t *transcript) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o777); err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, jsonx.MarshalIndent(t.value(), "  "), 0o666); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

func content(m *jsonx.Object) string { s, _ := m.Val("content").(string); return s }

// jsStrictEq is a === b for parsed JSON values; has says the key exists.
func jsStrictEq(a any, aHas bool, b any, bHas bool) bool {
	if !aHas || !bHas {
		return !aHas && !bHas
	}
	switch x := a.(type) {
	case nil:
		return b == nil
	case string, float64, bool:
		return a == b
	default:
		_ = x
		return false
	}
}

// retained is retained(): the messages after the summary's throughId.
func (t *transcript) retained() []*jsonx.Object {
	if t.summary == nil {
		return t.messages
	}
	through, has := t.summary.Val("throughId"), t.summary.Has("throughId")
	for i, m := range t.messages {
		if jsStrictEq(m.Val("id"), m.Has("id"), through, has) {
			return t.messages[i+1:]
		}
	}
	return t.messages
}

var base36 = big.NewInt(36)

// newConsultID is newId(): base-36 milliseconds and six random digits.
func newConsultID() string {
	var b strings.Builder
	b.WriteString(strconv.FormatInt(time.Now().UnixMilli(), 36))
	for i := 0; i < 6; i++ {
		n, err := rand.Int(rand.Reader, base36)
		if err != nil {
			n = big.NewInt(int64(time.Now().UnixNano() % 36))
		}
		b.WriteString(strconv.FormatInt(n.Int64(), 36))
	}
	return b.String()
}

// digest is consultDigestForDraft(ws) (maxChars 6000); ok=false for a cut
// that would split a surrogate pair.
func (t *transcript) digest() (string, bool) {
	const maxChars = 6000
	live := t.retained()
	body := ""
	for i := len(live) - 1; i >= 0; i-- {
		who := "Consultant"
		if live[i].Val("role") == "user" {
			who = "User"
		}
		line := who + ": " + content(live[i])
		if utf16Len(body)+utf16Len(line) > maxChars {
			break
		}
		body = line + "\n\n" + body
	}
	summary := ""
	if t.summary != nil {
		if text, _ := t.summary.Val("text").(string); text != "" {
			cut, ok := sliceUTF16(text, 1500)
			if !ok {
				return "", false
			}
			summary = "Earlier (summarized): " + cut + "\n\n"
		}
	}
	return jsonx.TrimJS(summary + body), true
}

// ---- prompt -------------------------------------------------------------

// errShape: a request value Node would String() differently or throw on.
var errShape = errDefer

// fmtValue is fmt(v).
func fmtValue(v any) string {
	switch x := v.(type) {
	case nil:
		return "(empty)"
	case string:
		if x == "" {
			return "(empty)"
		}
		return x
	case []any:
		if len(x) == 0 {
			return "(empty)"
		}
		parts := make([]string, len(x))
		for i, e := range x {
			if s, ok := e.(string); ok {
				parts[i] = s
			} else {
				parts[i] = jsonx.MarshalString(e)
			}
		}
		return strings.Join(parts, ", ")
	}
	return jsonx.MarshalString(v)
}

// templateString is `${v}` for the values allowed in a template here:
// strings, undefined and null.
func templateString(o *jsonx.Object, k string) (string, error) {
	if !o.Has(k) {
		return "undefined", nil
	}
	switch x := o.Val(k).(type) {
	case nil:
		return "null", nil
	case string:
		return x, nil
	}
	return "", errShape
}

// mapList is `v?.map(f)`: nil for undefined/null; errShape for a value
// without .map or an element f would String() from a non-string.
func mapList(v any, f func(*jsonx.Object) (string, error)) (any, error) {
	if v == nil {
		return nil, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, errShape
	}
	out := make([]any, len(list))
	for i, e := range list {
		o, ok := jsonx.AsObject(e)
		if !ok {
			return nil, errShape
		}
		s, err := f(o)
		if err != nil {
			return nil, err
		}
		out[i] = s
	}
	return out, nil
}

func describeConfig(cfg any) ([]string, error) {
	r := prop(cfg, "restricted")
	templates, err := mapList(prop(cfg, "completionTemplates"), func(tp *jsonx.Object) (string, error) {
		name, err := templateString(tp, "name")
		if err != nil {
			return "", err
		}
		cond, err := templateString(tp, "condition")
		return name + " — " + cond, err
	})
	if err != nil {
		return nil, err
	}
	return []string{
		"preferredAgents: " + fmtValue(prop(cfg, "preferredAgents")),
		"preferredSkills: " + fmtValue(prop(cfg, "preferredSkills")),
		"defaultModel: " + fmtValue(prop(cfg, "defaultModel")),
		"defaultReasoningEffort: " + fmtValue(prop(cfg, "defaultReasoningEffort")),
		"restricted.tools: " + fmtValue(prop(r, "tools")),
		"restricted.mcpServers: " + fmtValue(prop(r, "mcpServers")),
		"restricted.models: " + fmtValue(prop(r, "models")),
		"restricted.agents: " + fmtValue(prop(r, "agents")),
		"restricted.skills: " + fmtValue(prop(r, "skills")),
		"completionTemplates: " + fmtValue(templates),
	}, nil
}

func describeCard(card any) ([]string, error) {
	resume, err := mapList(prop(card, "resume"), func(p *jsonx.Object) (string, error) {
		label, err := templateString(p, "label")
		if err != nil {
			return "", err
		}
		uri, err := templateString(p, "uri")
		return label + " <" + uri + ">", err
	})
	if err != nil {
		return nil, err
	}
	return []string{"brief: " + fmtValue(prop(card, "brief")), "focus: " + fmtValue(prop(card, "focus")), "resume: " + fmtValue(resume)}, nil
}

func diffLines(saved, draft []string) []string {
	var out []string
	for i := range draft {
		if i >= len(saved) || saved[i] != draft[i] {
			out = append(out, strings.SplitN(draft[i], ":", 2)[0])
		}
	}
	return out
}

// listOptions is listOptions(label, opts, max).
func listOptions(label string, opts any, max int) (string, error) {
	if !jsonx.Truthy(opts) {
		return label + ": (none available)", nil
	}
	var list []any
	switch x := opts.(type) {
	case []any:
		list = x
	case *jsonx.Object:
		if x.Has("length") {
			return "", errShape // opts.slice of a non-array
		}
		return label + ": (none available)", nil // ({}).length is undefined
	case string:
		return "", errShape // "…".slice(…).map
	default:
		return label + ": (none available)", nil // (5).length, true.length
	}
	if len(list) == 0 {
		return label + ": (none available)", nil
	}
	n := len(list)
	if n > max {
		n = max
	}
	rows := make([]string, n)
	for i, e := range list[:n] {
		o, ok := jsonx.AsObject(e)
		if !ok {
			return "", errShape
		}
		var val, lab, hint string
		var hasVal bool
		for _, f := range []struct {
			k   string
			dst *string
			has *bool
		}{{"value", &val, &hasVal}, {"label", &lab, nil}, {"hint", &hint, nil}} {
			switch x := o.Val(f.k).(type) {
			case nil:
				if o.Has(f.k) {
					return "", errShape // null: `${null}` / null.slice
				}
			case string:
				*f.dst = x
				if f.has != nil {
					*f.has = true
				}
			default:
				return "", errShape
			}
		}
		name, undef := val, !hasVal
		if lab != "" && lab != val || lab != "" && !hasVal {
			v := val
			if !hasVal {
				v = "undefined"
			}
			name, undef = lab+" ["+v+"]", false
		}
		if hint != "" {
			cut, ok := sliceUTF16(hint, 80)
			if !ok {
				return "", errShape
			}
			if undef {
				name = "undefined"
			}
			rows[i] = name + " — " + cut
		} else {
			rows[i] = name // Array.join prints undefined as ""
		}
	}
	more := ""
	if len(list) > max {
		more = " … and " + strconv.Itoa(len(list)-max) + " more"
	}
	return label + " (" + strconv.Itoa(len(list)) + "): " + strings.Join(rows, "; ") + more, nil
}

// jsBasename is path.basename.
func jsBasename(p string) string {
	seps := "/"
	if runtime.GOOS == "windows" {
		seps = `/\`
	}
	t := strings.TrimRight(p, seps)
	if t == "" {
		return ""
	}
	if i := strings.LastIndexAny(t, seps); i >= 0 {
		return t[i+1:]
	}
	return t
}

type consultPrompt struct {
	ws                  *workspace
	savedCard, savedCfg *jsonx.Object
	draft, options      any
	recentTitles        []string
	summary, referenced string
}

func (in *consultPrompt) system() (string, error) {
	lines := []string{consultRules, "", consultFieldGuide, ""}
	name := in.ws.Name()
	if name == "" {
		name = jsBasename(in.ws.Path())
	}
	lines = append(lines, "PROJECT: "+name+" — folder "+in.ws.Path())
	if len(in.recentTitles) > 0 {
		q := make([]string, len(in.recentTitles))
		for i, t := range in.recentTitles {
			q[i] = jsonx.MarshalString(t)
		}
		lines = append(lines, "Recent conversations in this project: "+strings.Join(q, ", "))
	}
	lines = append(lines, "")
	var savedCard, savedCfg any
	if in.savedCard != nil {
		savedCard = in.savedCard
	}
	if in.savedCfg != nil {
		savedCfg = in.savedCfg
	}
	cardLines, err := describeCard(savedCard)
	if err != nil {
		return "", err
	}
	cfgLines, err := describeConfig(savedCfg)
	if err != nil {
		return "", err
	}
	indent := func(ls []string) []string {
		out := make([]string, len(ls))
		for i, l := range ls {
			out[i] = "  " + l
		}
		return out
	}
	lines = append(lines, "SAVED CARD (what Alma currently applies):")
	lines = append(lines, indent(cardLines)...)
	if in.savedCard != nil {
		if pr, ok := jsonx.AsObject(in.savedCard.Val("proposal")); ok {
			p := dropUndef(obj("brief", pr.Val("brief"), "focus", pr.Val("focus"), "reason", pr.Val("reason")))
			lines = append(lines, "  pending agent proposal (NOT confirmed): "+fmtValue(p))
		}
	}
	lines = append(lines, "SAVED RUN CONFIG:")
	lines = append(lines, indent(cfgLines)...)
	lines = append(lines, "")
	differs := func(changed []string) string {
		if len(changed) > 0 {
			return "; differs from saved in: " + strings.Join(changed, ", ")
		}
		return "; identical to saved"
	}
	if dc := prop(in.draft, "card"); jsonx.Truthy(dc) && jsonx.Truthy(prop(in.draft, "cardDirty")) {
		dl, err := describeCard(dc)
		if err != nil {
			return "", err
		}
		lines = append(lines, "DRAFT CARD (typed, NOT saved yet"+differs(diffLines(cardLines, dl))+"):")
		lines = append(lines, indent(dl)...)
	} else {
		lines = append(lines, "DRAFT CARD: no unsaved edits — the card fields show the saved values.")
	}
	if dc := prop(in.draft, "config"); jsonx.Truthy(dc) {
		dl, err := describeConfig(dc)
		if err != nil {
			return "", err
		}
		lines = append(lines, "DRAFT RUN CONFIG (editor open, NOT saved yet"+differs(diffLines(cfgLines, dl))+"):")
		lines = append(lines, indent(dl)...)
	} else {
		lines = append(lines, "DRAFT RUN CONFIG: the run-config editor is closed — no unsaved config edits.")
	}
	lines = append(lines, "", "AVAILABLE OPTIONS (the only legal values):")
	for _, o := range []struct {
		label, key string
		max        int
	}{{"models (provider:model)", "models", 80}, {"agents", "agents", 80}, {"skills", "skills", 80}, {"tools", "tools", 120}, {"MCP servers", "mcpServers", 80}} {
		l, err := listOptions(o.label, prop(in.options, o.key), o.max)
		if err != nil {
			return "", err
		}
		lines = append(lines, "  "+l)
	}
	lines = append(lines, "  reasoning effort: off, low, medium, high, xhigh, max")
	if in.referenced != "" {
		lines = append(lines, "", in.referenced)
	}
	if in.summary != "" {
		lines = append(lines, "", "EARLIER IN THIS CONSULTATION (summary of the folded-away part — confirmed trade-offs, their reasons, open questions):", in.summary)
	}
	return strings.Join(lines, "\n"), nil
}

// collectReferenced is collectReferenced: [{uri, label}] in first-seen
// order, at most ten.
func collectReferenced(savedCard *jsonx.Object, draft any, question string) ([]any, error) {
	var order []string
	labels := map[string]string{}
	add := func(uri, label string) {
		if uri == "" {
			return
		}
		if _, seen := labels[uri]; seen {
			return
		}
		if label == "" {
			label = uri
		}
		order = append(order, uri)
		labels[uri] = label
	}
	text := func(v any) (string, error) {
		switch x := v.(type) {
		case nil:
			return "", nil
		case string:
			return x, nil
		}
		if !jsonx.Truthy(v) {
			return "", nil
		}
		return "", errShape // extractInlineReferences on a non-string
	}
	var cards []any
	cards = append(cards, prop(draft, "card"))
	if savedCard != nil {
		cards = append(cards, savedCard)
	} else {
		cards = append(cards, nil)
	}
	for _, card := range cards {
		if rs := prop(card, "resume"); rs != nil {
			list, ok := rs.([]any)
			if !ok {
				return nil, errShape // a non-array resume: for…of / .map
			}
			for _, e := range list {
				p, ok := jsonx.AsObject(e)
				if !ok {
					return nil, errShape
				}
				var uri, label string
				for _, f := range []struct {
					k   string
					dst *string
				}{{"uri", &uri}, {"label", &label}} {
					v := p.Val(f.k)
					if s, ok := v.(string); ok {
						*f.dst = s
					} else if jsonx.Truthy(v) {
						return nil, errShape
					}
				}
				add(uri, label)
			}
		}
		for _, k := range []string{"brief", "focus"} {
			t, err := text(prop(card, k))
			if err != nil {
				return nil, err
			}
			for _, r := range refs.ExtractInline(t) {
				add(r.URI, r.Label)
			}
		}
	}
	for _, r := range refs.ExtractInline(question) {
		add(r.URI, r.Label)
	}
	if len(order) > consultMaxRefs {
		order = order[:consultMaxRefs]
	}
	out := make([]any, len(order))
	for i, u := range order {
		out[i] = obj("uri", u, "label", labels[u])
	}
	return out, nil
}

// ---- model --------------------------------------------------------------

type consultModel struct {
	id    string
	model provider.LanguageModel
}

// candidateModels is resolveConsultModel's list, in its order.
func (s *Service) candidateModels(ctx context.Context, db *sql.DB, requested string, savedCfg *jsonx.Object) ([]string, error) {
	var out []string
	if requested != "" {
		out = append(out, requested)
	}
	if savedCfg != nil {
		if m, _ := savedCfg.Val("defaultModel").(string); m != "" {
			out = append(out, m)
		}
	}
	var raw sql.NullString
	err := db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, errDefer
	}
	if raw.Valid {
		if v, perr := jsonx.Parse([]byte(raw.String)); perr == nil {
			if m, _ := prop(prop(v, "chat"), "defaultModel").(string); m != "" {
				out = append(out, m)
			}
		}
	}
	tool, err := toolmodel.Resolve(db, false)
	if errors.Is(err, errDefer) && s.Bridge != nil {
		// No database provider decided: the plugin providers would. With
		// none registered, getAutoDetectedToolModel is null and nothing
		// can throw.
		if plugins, perr := s.Bridge.PluginProviders(ctx); perr == nil && len(plugins) == 0 {
			tool, err = jsonx.NewObject(), nil
		}
	}
	if err != nil {
		return nil, errDefer
	}
	if m := tool.Val("model"); jsonx.Truthy(m) {
		str, ok := m.(string)
		if !ok {
			return nil, errDefer
		}
		out = append(out, str)
	}
	rows, err := db.QueryContext(ctx, `SELECT id, type, enabled, models FROM providers ORDER BY created_at DESC`)
	if err != nil {
		return nil, errDefer
	}
	defer rows.Close()
	for rows.Next() {
		var id, typ string
		var enabled sql.NullInt64
		var models sql.NullString
		if err := rows.Scan(&id, &typ, &enabled, &models); err != nil {
			return nil, errDefer
		}
		var list any
		if models.Valid {
			v, perr := jsonx.Parse([]byte(models.String))
			if perr != nil {
				return nil, errDefer // drizzle's json column throws
			}
			list = v
		}
		if !enabled.Valid || enabled.Int64 == 0 || typ == "acp" {
			continue
		}
		arr, ok := list.([]any)
		if !ok || len(arr) == 0 || !jsonx.Truthy(arr[0]) {
			continue
		}
		first, ok := arr[0].(string)
		if !ok {
			return nil, errDefer // `${p.models[0]}` of a non-string
		}
		out = append(out, id+":"+first)
	}
	if rows.Err() != nil {
		return nil, errDefer
	}
	return out, nil
}

// resolveModel is resolveConsultModel; nil for Node's null.
func (s *Service) resolveModel(ctx context.Context, requested string, savedCfg *jsonx.Object) (*consultModel, error) {
	db := s.db()
	if db == nil || s.Gen == nil {
		return nil, errDefer
	}
	ids, err := s.candidateModels(ctx, db, requested, savedCfg)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		pid, mid, ok := embeddings.ParseModelString(id)
		if !ok {
			continue
		}
		m, err := s.Gen.Model(ctx, pid, mid, toolgen.Usage{Purpose: "tool"})
		if errors.Is(err, toolgen.ErrNode) {
			return nil, errDefer
		}
		if err != nil || m == nil {
			continue // .catch(() => null)
		}
		return &consultModel{id: id, model: m}, nil
	}
	return nil, nil
}

// emptyAnswerError is emptyAnswerError(modelId, finishReason, reasoningText).
func emptyAnswerError(modelID string, res *ai.GenerateTextResult) string {
	thought := ""
	if jsonx.TrimJS(res.FinalStep().ReasoningText()) != "" {
		thought = " (it only produced thinking)"
	}
	reason := res.FinishReason()
	if reason == "" {
		reason = "unknown"
	}
	return modelID + " returned no answer" + thought + ", finish reason: " + reason + ". Try again or pick another model."
}

func (s *Service) generate(ctx context.Context, m provider.LanguageModel, timeout time.Duration, p ai.PromptOptions) (*ai.GenerateTextResult, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	var internal ai.Internal
	if s.Gen != nil {
		internal = s.Gen.Internal
	}
	return ai.GenerateText(ctx, ai.GenerateTextOptions{Model: m, PromptOptions: p, Internal: internal})
}

// recentThreads is getThreadsByWorkspaceId(id).slice(0, 10): [id, title].
func recentThreads(ctx context.Context, db *sql.DB, id string) ([][2]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, title FROM chat_threads WHERE workspace_id = ? AND `+botlane.NotLane("")+` ORDER BY updated_at DESC`, id)
	if err != nil {
		return nil, errDefer
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var tid string
		var title sql.NullString
		if err := rows.Scan(&tid, &title); err != nil {
			return nil, errDefer
		}
		if !title.Valid {
			return nil, errDefer // NOT NULL in the schema
		}
		if len(out) < 10 {
			out = append(out, [2]string{tid, title.String})
		}
	}
	if rows.Err() != nil {
		return nil, errDefer
	}
	return out, nil
}

// ---- routes -------------------------------------------------------------

// consultWorkspace is wsOf plus the saved card and config.
func (s *Service) consultWorkspace(w http.ResponseWriter, r *http.Request) (ws *workspace, card, cfg *jsonx.Object, file string, err error) {
	ws, err = s.cardWorkspace(w, r)
	if err != nil || ws == nil {
		return nil, nil, nil, "", err
	}
	if card, err = parseCard(ws.obj.Val("projectCard"), nowISO()); err != nil {
		return nil, nil, nil, "", err
	}
	p, _, err := storedJSON(ws.obj.Val("projectConfig"))
	if err != nil {
		return nil, nil, nil, "", err
	}
	if cfg, err = parseConfig(p); err != nil {
		return nil, nil, nil, "", err
	}
	f, ok := s.consultPath(ws)
	if !ok {
		return nil, nil, nil, "", errDefer
	}
	return ws, card, cfg, f, nil
}

// GET /api/workspaces/:id/project-card/consult
func (s *Service) getConsult(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ws, err := s.cardWorkspace(w, r)
	if err != nil || ws == nil {
		return err
	}
	file, ok := s.consultPath(ws)
	if !ok {
		return errDefer
	}
	t, ok := readTranscript(file)
	if !ok {
		return errDefer
	}
	httpx.JSON(w, r, 200, obj("transcript", t.value(), "file", file))
	return nil
}

// DELETE /api/workspaces/:id/project-card/consult
func (s *Service) deleteConsult(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ws, err := s.cardWorkspace(w, r)
	if err != nil || ws == nil {
		return err
	}
	file, ok := s.consultPath(ws)
	if !ok {
		return errDefer
	}
	// rmSync(force): a folder is an error Node swallows.
	if st, err := os.Lstat(file); err == nil && !st.IsDir() {
		_ = os.Remove(file)
	}
	httpx.JSON(w, r, 200, obj("transcript", obj("version", float64(1), "messages", []any{})))
	return nil
}

// POST /api/workspaces/:id/project-card/consult
func (s *Service) postConsult(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := cardBody(r, raw, over)
	if !ok {
		return errDefer
	}
	ws, savedCard, savedCfg, file, err := s.consultWorkspace(w, r)
	if err != nil || ws == nil {
		return err
	}
	question := ""
	if q, isStr := b.Val("question").(string); isStr {
		if question, ok = sliceUTF16(jsonx.TrimJS(q), consultMaxQ); !ok {
			return errDefer
		}
	}
	if question == "" {
		httpx.Error(w, r, 400, "question is required")
		return nil
	}
	var draft, options any = jsonx.NewObject(), jsonx.NewObject()
	if d := b.Val("draft"); isJSObject(d) {
		draft = d
	}
	if o := b.Val("options"); isJSObject(o) {
		options = o
	}
	requested, _ := b.Val("model").(string)

	ctx := r.Context()
	resolved, err := s.resolveModel(ctx, requested, savedCfg)
	if err != nil {
		return err
	}
	if resolved == nil {
		httpx.Error(w, r, 503, "No model available to consult — pick a default model for the project or configure a tool model in Settings → General.")
		return nil
	}
	t, ok := readTranscript(file)
	if !ok {
		return errDefer
	}
	// Everything Node could throw on or that Node resolves comes before the
	// question is written, so a deferral leaves nothing behind.
	refList, err := collectReferenced(savedCard, draft, question)
	if err != nil {
		return err
	}
	prompt := &consultPrompt{ws: ws, savedCard: savedCard, savedCfg: savedCfg, draft: draft, options: options}
	if _, err := prompt.system(); err != nil {
		return err
	}
	db := s.db()
	if db == nil {
		return errDefer
	}
	threads, err := recentThreads(ctx, db, ws.ID())
	if err != nil {
		return err
	}
	for _, th := range threads {
		if th[1] != "" {
			prompt.recentTitles = append(prompt.recentTitles, th[1])
		}
	}
	if len(refList) > 0 {
		if s.Bridge == nil {
			return errDefer
		}
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		section, err := s.Bridge.ConsultReferences(rctx, refList, ws.ID())
		cancel()
		if err != nil {
			return errDefer
		}
		prompt.referenced = section
	}

	// Persist the question first so a model failure never loses it.
	before, readErr := os.ReadFile(file)
	restore := func() {
		if readErr != nil {
			_ = os.Remove(file)
		} else {
			_ = os.WriteFile(file, before, 0o666)
		}
	}
	userMsg := obj("id", newConsultID(), "role", "user", "content", question, "at", nowISO())
	t.messages = append(append([]*jsonx.Object{}, t.messages...), userMsg)
	if err := writeTranscript(file, t); err != nil {
		return err
	}

	t, err = s.maybeCompact(ctx, t, resolved.model)
	if errors.Is(err, errDefer) {
		restore()
		return errDefer
	}
	live := t.retained()
	budget := consultCompactAt * 3 / 2
	var window []*jsonx.Object
	for i := len(live) - 1; i >= 0; i-- {
		budget -= utf16Len(content(live[i]))
		if budget < 0 && len(window) >= 2 {
			break
		}
		window = append([]*jsonx.Object{live[i]}, window...)
	}
	if t.summary != nil {
		prompt.summary, _ = t.summary.Val("text").(string)
	}
	system, err := prompt.system()
	if err != nil {
		restore()
		return err
	}
	msgs := make([]ai.ModelMessage, len(window))
	for i, m := range window {
		msgs[i] = ai.ModelMessage{Role: m.Val("role").(string), Content: content(m)}
	}
	res, err := s.generate(ctx, resolved.model, 120*time.Second, ai.PromptOptions{System: ai.InstructionsText(system), Messages: msgs})
	if errors.Is(err, toolgen.ErrNode) {
		restore()
		return errDefer
	}
	if err != nil {
		// Keep the summary if compaction ran; the question is already on disk.
		if werr := writeTranscript(file, t); werr != nil {
			return werr
		}
		httpx.JSON(w, r, 502, obj("error", err.Error(), "transcript", t.value()))
		return nil
	}
	text := jsonx.TrimJS(res.Text())
	if text == "" {
		httpx.JSON(w, r, 502, obj("error", emptyAnswerError(resolved.id, res), "transcript", t.value()))
		return nil
	}
	answer := obj("id", newConsultID(), "role", "assistant", "content", text, "at", nowISO(), "model", resolved.id)
	t.messages = append(append([]*jsonx.Object{}, t.messages...), answer)
	if err := writeTranscript(file, t); err != nil {
		return err
	}
	log.Printf("[workspaces-b72] consult on %s in Go", ws.str("id"))
	httpx.JSON(w, r, 200, obj("answer", answer, "transcript", t.value()))
	return nil
}

// isJSObject is `v && typeof v === 'object'` (arrays included).
func isJSObject(v any) bool {
	switch x := v.(type) {
	case *jsonx.Object:
		return x != nil
	case []any:
		return true
	}
	return false
}

// maybeCompact is maybeCompact; errDefer when toolgen refuses the call.
func (s *Service) maybeCompact(ctx context.Context, t *transcript, m provider.LanguageModel) (*transcript, error) {
	live := t.retained()
	chars := 0
	for _, msg := range live {
		chars += utf16Len(content(msg))
	}
	if chars <= consultCompactAt || len(live) <= consultKeepRecent+2 {
		return t, nil
	}
	fold := live[:len(live)-consultKeepRecent]
	var count float64
	if t.summary != nil && t.summary.Val("count") != nil {
		c, ok := t.summary.Val("count").(float64)
		if !ok {
			return nil, errDefer // `count ?? 0` + n on a non-number
		}
		count = c
	}
	parts := []string{"Turns to summarise:"}
	if t.summary != nil {
		text, _ := t.summary.Val("text").(string)
		parts[0] = "Existing summary of even earlier turns:\n" + text + "\n\nNewer turns to fold in:"
	}
	for _, msg := range fold {
		who := "CONSULTANT"
		if msg.Val("role") == "user" {
			who = "PERSON"
		}
		parts = append(parts, who+": "+content(msg))
	}
	prompt := strings.Join(parts, "\n\n")
	res, err := s.generate(ctx, m, 60*time.Second, ai.PromptOptions{System: ai.InstructionsText(compactInstructions), Prompt: &prompt})
	if errors.Is(err, toolgen.ErrNode) {
		return nil, errDefer
	}
	if err != nil {
		return t, nil
	}
	text := jsonx.TrimJS(res.Text())
	if text == "" {
		return t, nil
	}
	last := fold[len(fold)-1]
	sum := obj("text", text)
	if last.Has("id") {
		sum.Set("throughId", last.Val("id"))
	}
	sum.Set("count", count+float64(len(fold)))
	sum.Set("at", nowISO())
	return &transcript{messages: t.messages, summary: sum}, nil
}

var draftObject = lazyre.New(`\{[\s\S]*\}`)

// POST /api/workspaces/:id/project-card/draft
func (s *Service) draftCard(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := cardBody(r, raw, over)
	if !ok {
		return errDefer
	}
	ws, savedCard, savedCfg, file, err := s.consultWorkspace(w, r)
	if err != nil || ws == nil {
		return err
	}
	hint := ""
	if h, isStr := b.Val("hint").(string); isStr {
		if hint, ok = sliceUTF16(jsonx.TrimJS(h), 500); !ok {
			return errDefer
		}
	}
	consult := ""
	if b.Val("fromConsult") == true {
		t, ok := readTranscript(file)
		if !ok {
			return errDefer
		}
		if consult, ok = t.digest(); !ok {
			return errDefer
		}
	}
	ctx := r.Context()
	resolved, err := s.resolveModel(ctx, "", savedCfg)
	if err != nil {
		return err
	}
	if resolved == nil {
		httpx.Error(w, r, 503, "No model available to draft — set a default chat model or a tool model in Settings.")
		return nil
	}
	db := s.db()
	if db == nil {
		return errDefer
	}
	threads, err := recentThreads(ctx, db, ws.ID())
	if err != nil {
		return err
	}
	name := ws.Name()
	if name == "" {
		name = jsBasename(ws.Path())
	}
	lines := []string{"Project name: " + name, "Folder: " + ws.Path()}
	if hint != "" {
		lines = append(lines, "The user says this folder is for: "+hint)
	}
	if consult != "" {
		lines = append(lines, "The user's conversation with the project-card consultant (follow what they settled on there):\n"+consult)
	}
	if len(threads) > 0 {
		q := make([]string, len(threads))
		for i, th := range threads {
			q[i] = jsonx.MarshalString(th[1])
		}
		lines = append(lines, "Recent thread titles: "+strings.Join(q, ", "))
	} else {
		lines = append(lines, "No threads yet.")
	}
	prompt := strings.Join(lines, "\n")
	res, err := s.generate(ctx, resolved.model, 120*time.Second, ai.PromptOptions{System: ai.InstructionsText(draftInstructions), Prompt: &prompt})
	if errors.Is(err, toolgen.ErrNode) {
		return errDefer
	}
	if err != nil {
		httpx.Error(w, r, 500, err.Error())
		return nil
	}
	text := res.Text()
	if jsonx.TrimJS(text) == "" {
		httpx.Error(w, r, 502, emptyAnswerError(resolved.id, res))
		return nil
	}
	js := text
	if m := draftObject.FindString(text); m != "" {
		js = m
	}
	parsed, perr := jsonx.Parse([]byte(js))
	if perr != nil {
		httpx.Error(w, r, 502, resolved.id+" returned unparseable output — try again.")
		return nil
	}
	if parsed == nil {
		httpx.Error(w, r, 500, "Cannot read properties of null (reading 'brief')")
		return nil
	}
	brief, focus := prop(parsed, "brief"), prop(parsed, "focus")
	if !jsonx.Truthy(brief) && !jsonx.Truthy(focus) {
		httpx.Error(w, r, 502, "Draft came back empty — try again.")
		return nil
	}
	// JSON.stringify keeps a null brief/focus and drops an undefined one.
	pb := jsonx.NewObject()
	if po, isObj := jsonx.AsObject(parsed); isObj {
		for _, k := range []string{"brief", "focus"} {
			if po.Has(k) {
				pb.Set(k, po.Val(k))
			}
		}
	}
	var savedResume []any
	if savedCard != nil {
		savedResume, _ = savedCard.Val("resume").([]any)
	}
	if len(savedResume) == 0 && len(threads) > 0 {
		label := threads[0][1]
		if label == "" {
			label = threads[0][0]
		}
		pb.Set("resume", []any{obj("uri", "alma://thread/"+threads[0][0], "label", label)})
	}
	switch {
	case consult != "":
		pb.Set("reason", "Drafted from your consultation")
	case hint != "":
		pb.Set("reason", `Drafted from your hint: "`+hint+`"`)
	default:
		pb.Set("reason", "Drafted from the project folder and recent threads")
	}
	pb.Set("source", "draft")
	return s.relayPropose(w, r, ws.ID(), pb)
}

// relayPropose is the draft's POST to …/project-card/propose and
// `res.status(proposeRes.status).json(payload)`: Go's propose, or Node's
// through the bridge when Go's leaves the proposal to Node (the model has
// answered by now, so the request itself can no longer defer).
func (s *Service) relayPropose(w http.ResponseWriter, r *http.Request, id string, pb *jsonx.Object) error {
	log.Printf("[workspaces-b72] draft on %s in Go", id)
	body := jsonx.Marshal(pb)
	r2 := r.Clone(r.Context())
	r2.Header = http.Header{"Content-Type": {"application/json"}}
	r2.Body = io.NopCloser(bytes.NewReader(body))
	r2.ContentLength = int64(len(body))
	rec := httptest.NewRecorder()
	err := s.proposeCard(rec, r2, body, false)
	if err == nil {
		payload, perr := jsonx.Parse(rec.Body.Bytes())
		if perr != nil {
			return perr
		}
		httpx.JSON(w, r, rec.Code, payload)
		return nil
	}
	if !errors.Is(err, errDefer) {
		return err
	}
	if s.Bridge == nil {
		return errors.New("project-card draft: no Node bridge for the proposal")
	}
	status, payload, err := s.Bridge.ProjectCardPropose(context.WithoutCancel(r.Context()), id, pb)
	if err != nil {
		httpx.Error(w, r, 500, err.Error())
		return nil
	}
	httpx.JSON(w, r, status, payload)
	return nil
}
