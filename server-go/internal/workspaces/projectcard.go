package workspaces

// B48: the project card and run configuration routes of
// electron/projectCard.ts in Go — GET and PUT /api/workspaces/:id/
// project-card, POST …/project-card/propose and …/resolve-proposal, PUT
// …/project-config. parseProjectCard, parseProjectConfig, cleanText,
// cleanStringList and cleanResume are ported as written; the write is
// updateWorkspace (the column plus updatedAt) and the workspace_updated
// broadcast.
//
// G23: nameResumePointers runs here too for the thread, message and snippet
// kinds Go resolves (Service.Resolve, turnrefs.Resolve).
//
// Node keeps: a raw-labelled pointer of another kind (its provider runs in
// Node), a body or stored value holding a lone surrogate, a text cut that
// would split a surrogate pair, a stored column that is not text, a body
// that is not a JSON object.

import (
	"context"
	"log"
	"net/http"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/refs"
)

const (
	cardMaxText = 2000
	cardMaxList = 32
)

// errNaming: a pointer nameResumePointers would resolve in Node, or a value
// Go does not read as Node does.
var errNaming = errDefer

var escapedSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// cleanText is projectCard.ts cleanText.
func cleanText(v any, max int) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", nil
	}
	out, ok := sliceUTF16(jsonx.TrimJS(s), max)
	if !ok {
		return "", errDefer
	}
	return out, nil
}

// orUndef is `x || undefined`: nil (dropped by JSON.stringify) for "".
func orUndef(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// cleanStringList is cleanStringList; nil for undefined.
func cleanStringList(v any) any {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := []any{}
	for _, x := range list {
		s, ok := x.(string)
		if !ok || jsonx.TrimJS(s) == "" {
			continue
		}
		if len(out) == cardMaxList {
			break
		}
		out = append(out, jsonx.TrimJS(s))
	}
	return out
}

// prop is `v.key` for any parsed JSON value: undefined on a primitive or
// an array (none of the keys read here is an array's or a string's own).
func prop(v any, k string) any {
	if o, ok := jsonx.AsObject(v); ok {
		return o.Val(k)
	}
	return nil
}

// cleanResume is cleanResume.
func cleanResume(v any) ([]any, error) {
	list, ok := v.([]any)
	out := []any{}
	if !ok {
		return out, nil
	}
	if len(list) > cardMaxList {
		list = list[:cardMaxList]
	}
	for _, p := range list {
		raw, _ := prop(p, "uri").(string)
		uri, _, ok := refs.ParseURI(jsonx.TrimJS(raw))
		if !ok {
			continue
		}
		label, err := cleanText(prop(p, "label"), 200)
		if err != nil {
			return nil, err
		}
		if label == "" {
			label = uri
		}
		note, err := cleanText(prop(p, "note"), 500)
		if err != nil {
			return nil, err
		}
		o := jsonx.NewObject()
		o.Set("uri", uri)
		o.Set("label", label)
		if note != "" {
			o.Set("note", note)
		}
		out = append(out, o)
	}
	return out, nil
}

// rawLabel is isRawResumeLabel: no name given, or the URI (or a pasted
// `@kind/id`) standing in for one.
func rawLabel(uri, label string) bool {
	label = jsonx.TrimJS(label)
	return label == "" || label == uri || strings.HasPrefix(label, "alma://") || label == strings.Replace(uri, "alma://", "@", 1) && strings.HasPrefix(uri, "alma://")
}

// named is nameResumePointers: a pointer with a raw label takes the
// resolved title (cleanText, 200) of an object that exists; anything else
// keeps its label. Node's catch, which keeps the label on a throw, is not
// followed: a resolve Go cannot make defers.
func (s *Service) named(ctx context.Context, pointers []any) ([]any, error) {
	out := make([]any, len(pointers))
	for i, v := range pointers {
		p := v.(*jsonx.Object)
		out[i] = p
		uri, _ := p.Val("uri").(string)
		label, _ := p.Val("label").(string)
		if !rawLabel(uri, label) {
			continue
		}
		if s.Resolve == nil {
			return nil, errNaming
		}
		c, found, err := s.Resolve(ctx, uri, false)
		if err != nil {
			log.Printf("[workspaces] project card: naming %s is Node's (%v)", uri, err)
			return nil, errNaming
		}
		if !found || c.Val("exists") != true {
			continue
		}
		title, err := cleanText(c.Val("title"), 200)
		if err != nil {
			log.Printf("[workspaces] project card: the title of %s is Node's (%v)", uri, err)
			return nil, err
		}
		if title == "" {
			continue
		}
		q := p.Clone()
		q.Set("label", title)
		out[i] = q
	}
	return out, nil
}

// storedJSON reads a project_card / project_config column the way
// `if (!raw) return null; JSON.parse(raw)` does: absent=true for null, "",
// a parse failure and a JSON null (whose property read throws in the try).
func storedJSON(v any) (val any, absent bool, err error) {
	switch s := v.(type) {
	case nil:
		return nil, true, nil
	case string:
		if s == "" {
			return nil, true, nil
		}
		if escapedSurrogate.MatchString(s) {
			return nil, false, errDefer
		}
		p, perr := jsonx.Parse([]byte(s))
		if perr != nil || p == nil {
			return nil, true, nil
		}
		return p, false, nil
	}
	return nil, false, errDefer // a number or a blob: Drizzle hands JSON.parse something else
}

// parseCard is parseProjectCard; nil for null.
func parseCard(v any, now string) (*jsonx.Object, error) {
	p, absent, err := storedJSON(v)
	if err != nil || absent {
		return nil, err
	}
	card := jsonx.NewObject()
	for _, k := range []string{"brief", "focus"} {
		s, err := cleanText(prop(p, k), cardMaxText)
		if err != nil {
			return nil, err
		}
		card.Set(k, s)
	}
	res, err := cleanResume(prop(p, "resume"))
	if err != nil {
		return nil, err
	}
	card.Set("resume", res)
	for _, k := range []string{"updatedAt", "confirmedAt"} {
		s, err := cleanText(prop(p, k), 40)
		if err != nil {
			return nil, err
		}
		card.Set(k, orUndef(s))
	}
	pr := prop(p, "proposal")
	_, isObj := jsonx.AsObject(pr)
	_, isArr := pr.([]any)
	if !isObj && !isArr {
		return card, nil
	}
	out := jsonx.NewObject()
	for _, f := range []struct {
		k   string
		max int
	}{{"brief", cardMaxText}, {"focus", cardMaxText}} {
		s, err := cleanText(prop(pr, f.k), f.max)
		if err != nil {
			return nil, err
		}
		out.Set(f.k, orUndef(s))
	}
	if list, ok := prop(pr, "resume").([]any); ok {
		res, err := cleanResume(list)
		if err != nil {
			return nil, err
		}
		out.Set("resume", res)
	} else {
		out.Set("resume", nil)
	}
	reason, err := cleanText(prop(pr, "reason"), 500)
	if err != nil {
		return nil, err
	}
	out.Set("reason", reason)
	at, err := cleanText(prop(pr, "proposedAt"), 40)
	if err != nil {
		return nil, err
	}
	if at == "" {
		at = now
	}
	out.Set("proposedAt", at)
	src, err := cleanText(prop(pr, "source"), 100)
	if err != nil {
		return nil, err
	}
	out.Set("source", orUndef(src))
	card.Set("proposal", out)
	return card, nil
}

// parseConfig is parseProjectConfig over a parsed value; nil for null.
func parseConfig(p any) (*jsonx.Object, error) {
	if p == nil {
		return nil, nil
	}
	restricted := prop(p, "restricted")
	var templates any
	if list, ok := prop(p, "completionTemplates").([]any); ok {
		out := []any{}
		for _, t := range list {
			name, err := cleanText(prop(t, "name"), 100)
			if err != nil {
				return nil, err
			}
			cond, err := cleanText(prop(t, "condition"), 1000)
			if err != nil {
				return nil, err
			}
			if name == "" || cond == "" || len(out) == cardMaxList {
				continue
			}
			o := jsonx.NewObject()
			o.Set("name", name)
			o.Set("condition", cond)
			out = append(out, o)
		}
		templates = out
	}
	cfg := jsonx.NewObject()
	cfg.Set("preferredAgents", cleanStringList(prop(p, "preferredAgents")))
	cfg.Set("preferredSkills", cleanStringList(prop(p, "preferredSkills")))
	for _, f := range []struct {
		k   string
		max int
	}{{"defaultModel", 200}, {"defaultReasoningEffort", 20}} {
		s, err := cleanText(prop(p, f.k), f.max)
		if err != nil {
			return nil, err
		}
		cfg.Set(f.k, orUndef(s))
	}
	// defaultFastMode: true, or undefined (Discord: Lifesign).
	if prop(p, "defaultFastMode") == true {
		cfg.Set("defaultFastMode", true)
	} else {
		cfg.Set("defaultFastMode", nil)
	}
	rs := jsonx.NewObject()
	for _, k := range []string{"tools", "mcpServers", "models", "agents", "skills"} {
		rs.Set(k, cleanStringList(prop(restricted, k)))
	}
	cfg.Set("restricted", rs)
	cfg.Set("completionTemplates", templates)
	at, err := cleanText(prop(p, "updatedAt"), 40)
	if err != nil {
		return nil, err
	}
	cfg.Set("updatedAt", orUndef(at))
	return cfg, nil
}

// dropUndef is JSON.stringify's view of the parsed objects: nil fields go.
func dropUndef(v any) any {
	switch x := v.(type) {
	case *jsonx.Object:
		out := jsonx.NewObject()
		for _, k := range x.Keys() {
			if val := x.Val(k); val != nil {
				out.Set(k, dropUndef(val))
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = dropUndef(e)
		}
		return out
	}
	return v
}

// cardBody is req.body for these routes: {} when there is none.
func cardBody(r *http.Request, b []byte, over bool) (*jsonx.Object, bool) {
	if len(b) == 0 && !over && r.Header.Get("Content-Encoding") == "" {
		return jsonx.NewObject(), true
	}
	if escapedSurrogate.Match(b) {
		return nil, false
	}
	return body(r, b, over)
}

// writeCard is updateWorkspace(id, {[col]: JSON.stringify(v)}) and notify.
func (s *Service) writeCard(w http.ResponseWriter, r *http.Request, id, col string, v any, reply *jsonx.Object) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	ws, err := updateRow(r.Context(), db, id, []string{col}, []any{string(jsonx.Marshal(v))})
	if err != nil {
		return err
	}
	if ws == nil {
		return errDefer // deleted in between: Node's updateWorkspace returns undefined
	}
	log.Printf("[workspaces-b48] %s %s on %s in Go", r.Method, col, id)
	s.effect("workspace_updated", ws.obj)
	httpx.JSON(w, r, 200, reply)
	return nil
}

func (s *Service) cardWorkspace(w http.ResponseWriter, r *http.Request) (*workspace, error) {
	db := s.db()
	if db == nil {
		return nil, errDefer
	}
	return s.lookup(w, r, db)
}

// GET /api/workspaces/:id/project-card
func (s *Service) getCard(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ws, err := s.cardWorkspace(w, r)
	if err != nil || ws == nil {
		return err
	}
	card, err := parseCard(ws.obj.Val("projectCard"), nowISO())
	if err != nil {
		return err
	}
	var outCard any
	if card != nil {
		res, err := s.named(r.Context(), card.Val("resume").([]any))
		if err != nil {
			return err
		}
		card.Set("resume", res)
		if pr, ok := jsonx.AsObject(card.Val("proposal")); ok {
			if list, ok := pr.Val("resume").([]any); ok {
				list, err := s.named(r.Context(), list)
				if err != nil {
					return err
				}
				pr = pr.Clone()
				pr.Set("resume", list)
				card.Set("proposal", pr)
			}
		}
		outCard = dropUndef(card)
	}
	p, _, err := storedJSON(ws.obj.Val("projectConfig"))
	if err != nil {
		return err
	}
	cfg, err := parseConfig(p)
	if err != nil {
		return err
	}
	var outCfg any
	if cfg != nil {
		outCfg = dropUndef(cfg)
	}
	httpx.JSON(w, r, 200, obj("card", outCard, "config", outCfg))
	return nil
}

// PUT /api/workspaces/:id/project-card
func (s *Service) putCard(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := cardBody(r, raw, over)
	if !ok {
		return errDefer
	}
	ws, err := s.cardWorkspace(w, r)
	if err != nil || ws == nil {
		return err
	}
	now := nowISO()
	card := jsonx.NewObject()
	for _, k := range []string{"brief", "focus"} {
		v, err := cleanText(b.Val(k), cardMaxText)
		if err != nil {
			return err
		}
		card.Set(k, v)
	}
	res, err := cleanResume(b.Val("resume"))
	if err != nil {
		return err
	}
	if res, err = s.named(r.Context(), res); err != nil {
		return err
	}
	card.Set("resume", res)
	card.Set("updatedAt", now)
	card.Set("confirmedAt", now)
	return s.writeCard(w, r, ws.ID(), "project_card", card, obj("card", card))
}

// POST /api/workspaces/:id/project-card/propose
func (s *Service) proposeCard(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := cardBody(r, raw, over)
	if !ok {
		return errDefer
	}
	ws, err := s.cardWorkspace(w, r)
	if err != nil || ws == nil {
		return err
	}
	now := nowISO()
	existing, err := parseCard(ws.obj.Val("projectCard"), now)
	if err != nil {
		return err
	}
	if existing == nil {
		existing = obj("brief", "", "focus", "", "resume", []any{})
	}
	pr := jsonx.NewObject()
	for _, k := range []string{"brief", "focus"} {
		v, err := cleanText(b.Val(k), cardMaxText)
		if err != nil {
			return err
		}
		pr.Set(k, orUndef(v))
	}
	pr.Set("resume", nil)
	if b.Has("resume") {
		res, err := cleanResume(b.Val("resume"))
		if err != nil {
			return err
		}
		if res, err = s.named(r.Context(), res); err != nil {
			return err
		}
		pr.Set("resume", res)
	}
	reason, err := cleanText(b.Val("reason"), 500)
	if err != nil {
		return err
	}
	if reason == "" {
		reason = "proposed update"
	}
	pr.Set("reason", reason)
	pr.Set("proposedAt", now)
	src, err := cleanText(b.Val("source"), 100)
	if err != nil {
		return err
	}
	pr.Set("source", orUndef(src))
	if pr.Val("brief") == nil && pr.Val("focus") == nil && !b.Has("resume") {
		httpx.Error(w, r, 400, "A proposal needs at least one of brief/focus/resume")
		return nil
	}
	next := existing.Clone()
	next.Set("proposal", pr)
	out := dropUndef(next)
	return s.writeCard(w, r, ws.ID(), "project_card", out, obj("card", out))
}

// POST /api/workspaces/:id/project-card/resolve-proposal
func (s *Service) resolveProposal(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := cardBody(r, raw, over)
	if !ok {
		return errDefer
	}
	ws, err := s.cardWorkspace(w, r)
	if err != nil || ws == nil {
		return err
	}
	now := nowISO()
	existing, err := parseCard(ws.obj.Val("projectCard"), now)
	if err != nil {
		return err
	}
	var pr *jsonx.Object
	if existing != nil {
		pr, _ = jsonx.AsObject(existing.Val("proposal"))
	}
	if pr == nil {
		httpx.Error(w, r, 404, "No pending proposal")
		return nil
	}
	var next *jsonx.Object
	if b.Val("accept") == true {
		pick := func(k string) any {
			if v := pr.Val(k); v != nil {
				return v
			}
			return existing.Val(k)
		}
		res, err := s.named(r.Context(), pick("resume").([]any))
		if err != nil {
			return err
		}
		next = obj("brief", pick("brief"), "focus", pick("focus"), "resume", res, "updatedAt", now, "confirmedAt", now)
	} else {
		next = existing.Clone()
		next.Set("proposal", nil)
	}
	out := dropUndef(next)
	return s.writeCard(w, r, ws.ID(), "project_card", out, obj("card", out))
}

// PUT /api/workspaces/:id/project-config
func (s *Service) putConfig(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := cardBody(r, raw, over)
	if !ok {
		return errDefer
	}
	ws, err := s.cardWorkspace(w, r)
	if err != nil || ws == nil {
		return err
	}
	cfg, err := parseConfig(b)
	if err != nil {
		return err
	}
	cfg.Set("updatedAt", nowISO())
	out := dropUndef(cfg)
	return s.writeCard(w, r, ws.ID(), "project_config", out, obj("config", out))
}
