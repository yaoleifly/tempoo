package crystal

import (
	"context"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// The routes of electron/crystal/api.ts that write or compose the
// lifecycle (B21). Every check that could make Node throw runs before the
// first write, so a deferred request has changed nothing.

// clientErrors is CLIENT_ERRORS.
var clientErrors = map[string]int{
	"crystal not found":                404,
	"invalid slot":                     400,
	"only seeds occupy slots":          400,
	"unknown crystal type":             400,
	"field not in this type checklist": 400,
}

// svcErr is a service.ts throw that fail() answers.
type svcErr struct {
	msg, code  string
	validation any
}

func errNotFound() *svcErr { return &svcErr{msg: "crystal not found"} }

// fail is fail(res, err).
func fail(w http.ResponseWriter, r *http.Request, e *svcErr) error {
	status := 500
	if e.code == "slots_full" || e.code == "not_ready" {
		status = 409
	} else if s, ok := clientErrors[e.msg]; ok {
		status = s
	}
	o := jsonx.NewObject()
	o.Set("error", e.msg)
	if e.code != "" {
		o.Set("code", e.code)
	}
	if e.validation != nil {
		o.Set("validation", e.validation)
	}
	httpx.JSON(w, r, status, o)
	return nil
}

func plain(w http.ResponseWriter, r *http.Request, status int, msg string) error {
	httpx.Error(w, r, status, msg)
	return nil
}

func hasSurrogateEscape(body []byte) bool {
	s := strings.ToLower(string(body))
	for _, p := range []string{`\ud8`, `\ud9`, `\uda`, `\udb`, `\udc`, `\udd`, `\ude`, `\udf`} {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

// bodyOf is req.body: nil when there is none (undefined, or the {}
// express.json makes of an empty JSON body; every route reads it through
// `?.` or `?? {}`). A body Go does not parse the same way defers.
func bodyOf(r *http.Request, body []byte, over bool) (*jsonx.Object, error) {
	if len(body) == 0 && !over {
		return nil, nil
	}
	if hasSurrogateEscape(body) {
		return nil, httpx.ErrDefer
	}
	o, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return nil, httpx.ErrDefer
	}
	return o, nil
}

// prop is req.body?.[k] (undefined: present false).
func prop(b *jsonx.Object, k string) (any, bool) {
	if b == nil || !b.Has(k) {
		return nil, false
	}
	return b.Val(k), true
}

// dbErr turns a store error into the handler's answer: an odd stored row
// defers (nothing was written yet when it is read).
func dbErr(err error) error {
	if errors.Is(err, errOdd) {
		return httpx.ErrDefer
	}
	return err
}

func (s *Service) load(ctx context.Context, id string) (*crystalRow, error) {
	db, err := s.db()
	if err != nil {
		return nil, err
	}
	c, err := getCrystal(ctx, db, id)
	return c, dbErr(err)
}

func rowList(l []*crystalRow) []any {
	out := []any{}
	for _, c := range l {
		out = append(out, c.object())
	}
	return out
}

func (s *Service) overview(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	all, err := listCrystals(r.Context(), db)
	if err != nil {
		return dbErr(err)
	}
	n, err := countContours(r.Context(), db)
	if err != nil {
		return err
	}
	var backpack, formal []*crystalRow
	for _, c := range all {
		if c.Stage == "candidate" && (c.Dormant != 0 || (c.Origin == "seed" && c.Slot == nil) || c.Origin == "nucleus") {
			backpack = append(backpack, c)
		}
		if c.Stage == "formal" {
			formal = append(formal, c)
		}
	}
	o := jsonx.NewObject()
	o.Set("contourCount", float64(n))
	o.Set("slots", rowList(activeSeeds(all)))
	o.Set("slotCapacity", float64(seedSlots))
	o.Set("backpack", rowList(backpack))
	o.Set("formal", rowList(formal))
	o.Set("types", strList(crystalTypes))
	httpx.JSON(w, r, 200, o)
	return nil
}

func (s *Service) putConfig(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, err := bodyOf(r, body, over)
	if err != nil {
		return err
	}
	var in any
	if b != nil {
		in = b
	}
	next := normalizeConfig(in)
	if next == nil || s.Settings == nil {
		return httpx.ErrDefer
	}
	if _, err := s.Settings.Mutate(r.Context(), func(st *jsonx.Object) error {
		st.Set("crystal", next)
		return nil
	}); err != nil {
		return err
	}
	s.broadcast(r.Context())("crystal_config_changed", next)
	out := jsonx.NewObject()
	out.Set("config", next)
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *Service) postBundle(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, err := bodyOf(r, body, over)
	if err != nil {
		return err
	}
	tv, _ := prop(b, "threadId")
	av, _ := prop(b, "anchorIds")
	nv, _ := prop(b, "name")
	threadID, ok := tv.(string)
	anchors, isArr := av.([]any)
	if !ok || !isArr || len(anchors) == 0 {
		return plain(w, r, 400, "threadId and anchorIds are required")
	}
	ids := make([]any, len(anchors))
	for i, a := range anchors {
		ids[i] = jsonx.ToString(a)
	}
	var name *string
	if ns, ok := nv.(string); ok {
		if t := jsonx.TrimJS(ns); t != "" {
			name = &t
		}
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	id := newID("bun")
	if err := insertBundle(r.Context(), db, id, name, threadID, jsonx.MarshalString(ids), now()); err != nil {
		return err
	}
	out := jsonx.NewObject()
	out.Set("id", id)
	httpx.JSON(w, r, 200, out)
	return nil
}

func stringsOf(v any) ([]string, bool) {
	a, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, len(a))
	for i, x := range a {
		out[i] = jsonx.ToString(x)
	}
	return out, true
}

func (s *Service) postSeed(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, err := bodyOf(r, body, over)
	if err != nil {
		return err
	}
	nv, _ := prop(b, "name")
	name, ok := nv.(string)
	if !ok || jsonx.TrimJS(name) == "" {
		return plain(w, r, 400, "name is required")
	}
	tv, _ := prop(b, "threadId")
	var threadID any // opts.threadId ?? null
	if t, ok := tv.(string); ok {
		threadID = t
	}
	bv, _ := prop(b, "bundleIds")
	av, _ := prop(b, "anchorIds")
	bundleIDs, _ := stringsOf(bv)
	anchorIDs, _ := stringsOf(av)
	db, err := s.db()
	if err != nil {
		return err
	}
	ctx := r.Context()
	s.mu.Lock()
	defer s.mu.Unlock()
	used, err := loadActiveSeeds(ctx, db)
	if err != nil {
		return dbErr(err)
	}
	if len(used) >= seedSlots {
		return fail(w, r, &svcErr{msg: "slots_full", code: "slots_full"})
	}
	slot := int64(1)
	for slices.ContainsFunc(used, func(u *crystalRow) bool { return *u.Slot == slot }) {
		slot++
	}
	c := &crystalRow{ID: newID("cry"), Origin: "seed", Stage: "candidate", Name: jsonx.TrimJS(name), Slot: &slot, Checklist: "{}", CreatedAt: now(), UpdatedAt: now()}
	if err := putCrystal(ctx, db, c); err != nil {
		return err
	}
	for _, id := range bundleIDs {
		if _, err := addMaterial(ctx, db, c.ID, "bundle", jsonx.MarshalString(event("bundleId", id)), "user"); err != nil {
			return err
		}
	}
	for _, id := range anchorIDs {
		if _, err := addMaterial(ctx, db, c.ID, "turn", jsonx.MarshalString(event("threadId", threadID, "anchorId", id)), "user"); err != nil {
			return err
		}
	}
	s.broadcast(ctx)("crystal_seed_created", event("id", c.ID, "name", c.Name, "slot", float64(slot)))
	httpx.JSON(w, r, 200, c.object())
	return nil
}

func (s *Service) get(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ctx := r.Context()
	db, err := s.db()
	if err != nil {
		return err
	}
	c, err := s.load(ctx, router.Param(r, "id"))
	if err != nil {
		return err
	}
	if c == nil {
		return plain(w, r, 404, "not found")
	}
	cl, ok := checklistOf(c)
	if !ok {
		return httpx.ErrDefer
	}
	ms, err := listMaterials(ctx, db, c.ID)
	if err != nil {
		return dbErr(err)
	}
	materials := []any{}
	for _, m := range ms {
		ref, err := jsonx.Parse([]byte(m.Ref))
		if err != nil {
			return httpx.ErrDefer
		}
		o := event("id", float64(m.ID), "crystal_id", m.CrystalID, "kind", m.Kind, "ref", ref, "source", m.Source, "created_at", m.CreatedAt)
		if p := materialPreview(ctx, db, m.Kind, ref); p != "" {
			o.Set("preview", p)
		}
		materials = append(materials, o)
	}
	var term *termRow
	if c.TermID != nil && *c.TermID != "" {
		if term, err = getTerm(ctx, db, *c.TermID); err != nil {
			return dbErr(err)
		}
	}
	var validation any
	if v, ok := validateRow(c); ok {
		validation = v
	} else if c.Type != nil && protoKeys[*c.Type] {
		return httpx.ErrDefer
	}
	o := c.object()
	o.Set("checklist", cl)
	o.Set("materials", materials)
	o.Set("validation", validation)
	if c.Type == nil || *c.Type == "" {
		o.Set("checklistSpec", nil)
	} else if spec, known, proto := specOf(*c.Type); known {
		o.Set("checklistSpec", strList(spec))
	} else if proto {
		return httpx.ErrDefer
	} // an unknown type: CHECKLIST_SPECS[type] is undefined, and the key is dropped
	related, err := relatedCrystals(ctx, db, c.ID)
	if err != nil {
		return dbErr(err)
	}
	o.Set("related", related)
	if term == nil {
		o.Set("termStats", nil)
	} else {
		ts := jsonx.NewObject()
		ts.Set("count", float64(term.Count))
		for _, f := range []struct{ k, v string }{{"turns", term.TurnIDs}, {"threads", term.ThreadIDs}, {"days", term.Days}} {
			a, ok := parseArray(f.v)
			if !ok {
				return httpx.ErrDefer
			}
			ts.Set(f.k, float64(len(a)))
		}
		o.Set("termStats", ts)
	}
	httpx.JSON(w, r, 200, o)
	return nil
}

func (s *Service) postSlot(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, err := bodyOf(r, body, over)
	if err != nil {
		return err
	}
	v, present := prop(b, "slot")
	var slot *float64
	if present && v != nil {
		n := jsonx.ToNumber(v)
		slot = &n
	}
	ctx := r.Context()
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.load(ctx, router.Param(r, "id"))
	if err != nil {
		return err
	}
	if c == nil {
		return fail(w, r, errNotFound())
	}
	if c.Origin != "seed" && slot != nil {
		return fail(w, r, &svcErr{msg: "only seeds occupy slots"})
	}
	db, _ := s.db()
	if slot != nil {
		n := *slot
		if math.IsNaN(n) || math.IsInf(n, 0) || n != math.Trunc(n) || n < 1 || n > seedSlots {
			return fail(w, r, &svcErr{msg: "invalid slot"})
		}
		seeds, err := loadActiveSeeds(ctx, db)
		if err != nil {
			return dbErr(err)
		}
		for _, sd := range seeds {
			if float64(*sd.Slot) == n && sd.ID != c.ID {
				return fail(w, r, &svcErr{msg: "slots_full", code: "slots_full"})
			}
		}
		c.Dormant = 0
		i := int64(n)
		c.Slot = &i
	} else {
		c.Slot = nil
		if c.Origin == "seed" {
			c.Dormant = 1
		}
	}
	c.UpdatedAt = now()
	if err := putCrystal(ctx, db, c); err != nil {
		return err
	}
	httpx.JSON(w, r, 200, c.object())
	return nil
}

func (s *Service) postDormant(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, err := bodyOf(r, body, over)
	if err != nil {
		return err
	}
	v, _ := prop(b, "dormant")
	ctx := r.Context()
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.load(ctx, router.Param(r, "id"))
	if err != nil {
		return err
	}
	if c == nil {
		return fail(w, r, errNotFound())
	}
	c.Dormant = 0
	if jsonx.Truthy(v) {
		c.Dormant = 1
		c.Slot = nil
	}
	c.UpdatedAt = now()
	db, _ := s.db()
	if err := putCrystal(ctx, db, c); err != nil {
		return err
	}
	httpx.JSON(w, r, 200, c.object())
	return nil
}

func (s *Service) postType(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, err := bodyOf(r, body, over)
	if err != nil {
		return err
	}
	v, present := prop(b, "type")
	key := "undefined"
	if present {
		key = jsonx.ToString(v)
	}
	spec, known, proto := specOf(key)
	if proto {
		return httpx.ErrDefer
	}
	if !known {
		return fail(w, r, &svcErr{msg: "unknown crystal type"})
	}
	if _, isStr := v.(string); !isStr {
		return httpx.ErrDefer // an array naming a type: better-sqlite3 cannot bind it
	}
	ctx := r.Context()
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.load(ctx, router.Param(r, "id"))
	if err != nil {
		return err
	}
	if c == nil {
		return fail(w, r, errNotFound())
	}
	old, ok := checklistOf(c)
	if !ok || old == nil {
		return httpx.ErrDefer
	}
	next := jsonx.NewObject()
	for _, f := range spec {
		if e, has := entryOf(old, f); has && jsonx.Truthy(e) {
			next.Set(f, e)
		}
	}
	c.Type = &key
	c.Checklist = jsonx.MarshalString(next)
	c.Notified = 0
	c.UpdatedAt = now()
	db, _ := s.db()
	if err := putCrystal(ctx, db, c); err != nil {
		return err
	}
	httpx.JSON(w, r, 200, c.object())
	return nil
}

// typeSpec is a stored type's checklist; ok false (defer) for a prototype
// name, where Node calls a function's .includes.
func typeSpec(c *crystalRow) (spec []string, ok bool) {
	if c.Type == nil || *c.Type == "" {
		return nil, true
	}
	spec, _, proto := specOf(*c.Type)
	return spec, !proto
}

func (s *Service) putChecklist(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, err := bodyOf(r, body, over)
	if err != nil {
		return err
	}
	fv, _ := prop(b, "field")
	field, ok := fv.(string)
	if !ok {
		return plain(w, r, 400, "field is required")
	}
	value, _ := prop(b, "value")
	sources, _ := prop(b, "sources")
	conflict, _ := prop(b, "conflict")
	ctx := r.Context()
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.load(ctx, router.Param(r, "id"))
	if err != nil {
		return err
	}
	if c == nil {
		return fail(w, r, errNotFound())
	}
	spec, ok := typeSpec(c)
	if !ok {
		return httpx.ErrDefer
	}
	if !contains(spec, field) {
		return fail(w, r, &svcErr{msg: "field not in this type checklist"})
	}
	clv, ok := checklistOf(c)
	cl, isObj := jsonx.AsObject(clv)
	if !ok || !isObj {
		return httpx.ErrDefer // assigning onto a primitive throws; onto an array is lost
	}
	var entry *jsonx.Object
	switch e := cl.Val(field).(type) {
	case nil:
		entry = jsonx.NewObject()
		entry.Set("value", "")
		entry.Set("sources", []any{})
	case *jsonx.Object:
		entry = e
	default:
		return httpx.ErrDefer
	}
	if v, ok := value.(string); ok {
		entry.Set("value", v)
	}
	if l, ok := stringsOf(sources); ok {
		entry.Set("sources", strList(l))
	}
	if v, ok := conflict.(bool); ok {
		entry.Set("conflict", v)
	}
	cl.Set(field, entry)
	if c.Stage == "candidate" && c.Notified == 0 {
		if _, ok := validateChecklist(c.Type, cl); !ok {
			return httpx.ErrDefer // maybeNotifyReady would throw after the write
		}
	}
	c.Checklist = jsonx.MarshalString(cl)
	c.UpdatedAt = now()
	db, _ := s.db()
	if err := putCrystal(ctx, db, c); err != nil {
		return err
	}
	if err := maybeNotifyReady(ctx, db, c.ID, s.broadcast(ctx)); err != nil {
		return err
	}
	o := c.object()
	parsed, _ := jsonx.Parse([]byte(c.Checklist))
	o.Set("checklist", parsed)
	httpx.JSON(w, r, 200, o)
	return nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func (s *Service) postMaterial(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, err := bodyOf(r, body, over)
	if err != nil {
		return err
	}
	kv, _ := prop(b, "kind")
	ref, _ := prop(b, "ref")
	kind, _ := kv.(string)
	if (kind != "turn" && kind != "bundle" && kind != "note") || !jsonx.IsJSObject(ref) {
		return plain(w, r, 400, "kind (turn|bundle|note) and ref are required")
	}
	ctx := r.Context()
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.load(ctx, router.Param(r, "id"))
	if err != nil {
		return err
	}
	if c == nil {
		return plain(w, r, 404, "not found")
	}
	db, _ := s.db()
	added, err := addMaterial(ctx, db, c.ID, kind, jsonx.MarshalString(ref), "user")
	if err != nil {
		return err
	}
	if added {
		c.Notified = 0
		c.UpdatedAt = now()
		if err := putCrystal(ctx, db, c); err != nil {
			return err
		}
	}
	out := jsonx.NewObject()
	out.Set("added", added)
	httpx.JSON(w, r, 200, out)
	return nil
}

// materialPreview is Node's preview: a turn material's message text, its
// whitespace collapsed, cut at 200 UTF-16 units.
func materialPreview(ctx context.Context, db querier, kind string, ref any) string {
	if kind != "turn" {
		return ""
	}
	o, _ := jsonx.AsObject(ref)
	if o == nil {
		return ""
	}
	anchor, _ := o.Val("anchorId").(string)
	if anchor == "" {
		return ""
	}
	text, _, ok := getMessageText(ctx, db, anchor)
	if !ok {
		return ""
	}
	return slice16(jsonx.TrimJS(wsRun.ReplaceAllString(text, " ")), 200)
}

var wsRun = lazyre.New(`\s+`)

// deleteMaterial removes a material the user judged unrelated.
func (s *Service) deleteMaterial(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ctx := r.Context()
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.load(ctx, router.Param(r, "id"))
	if err != nil {
		return err
	}
	if c == nil {
		return plain(w, r, 404, "not found")
	}
	mid, err := strconv.ParseInt(router.Param(r, "mid"), 10, 64)
	if err != nil {
		return plain(w, r, 400, "bad material id")
	}
	db, _ := s.db()
	removed, err := removeMaterial(ctx, db, c.ID, mid)
	if err != nil {
		return err
	}
	if removed {
		c.UpdatedAt = now()
		if err := putCrystal(ctx, db, c); err != nil {
			return err
		}
	}
	out := jsonx.NewObject()
	out.Set("removed", removed)
	httpx.JSON(w, r, 200, out)
	return nil
}

const prefillSystemTail = "每个待填字段输出 {\"value\": \"...\", \"sources\": [\"tag\", ...]}，键必须使用给出的英文字段名，sources 必须引用给出的材料 tag（不要带方括号，例如 \"turn:...\" 或 \"note:...\"），且只引用真正支持该 value 的材料。\n" +
	"可以从材料与已填字段的上下文归纳（例如根据对象在材料中的用途与属性总结一句话定义、由定义推出排除边界、由材料出处写来源），但必须有材料依据；材料里完全没有相关内容的字段才输出 null，绝不编造。\n" +
	"只输出一个 JSON 对象，键为字段名。不要任何解释。"

// prefillTagSuffix strips a trailing "（记录于 ...）" / "(...)" note if the model copied it.
var prefillTagNoteRe = lazyre.New(`[\s（(].*$`)

// normalizePrefillTag resolves a model-emitted source tag against valid tags:
// strips surrounding brackets/whitespace/notes and resolves unambiguous bare IDs.
func normalizePrefillTag(raw string, valid map[string]bool, bare map[string]string) string {
	t := strings.TrimSpace(raw)
	if valid[t] {
		return t
	}
	t = strings.TrimSpace(strings.TrimPrefix(t, "["))
	if i := strings.IndexByte(t, ']'); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}
	t = strings.TrimSpace(prefillTagNoteRe.ReplaceAllString(t, ""))
	if valid[t] {
		return t
	}
	if canonical, ok := bare[t]; ok && canonical != "" {
		return canonical
	}
	return ""
}

// prefillFieldLabel extracts the Chinese label prefix from fieldHints[field]
// (e.g. "definition" -> "定义"), used as a fallback if the model replies with
// localized keys instead of English canonical keys.
func prefillFieldLabel(field string) string {
	h := fieldHints[field]
	if h == "" {
		return ""
	}
	if i := strings.Index(h, "——"); i > 0 {
		return strings.TrimSpace(h[:i])
	}
	return strings.TrimSpace(h)
}

// unwrapPrefillObject handles models that wrap fields inside {"checklist": {...}}
// or {"fields": {...}}.
func unwrapPrefillObject(parsed *jsonx.Object, empty []string) *jsonx.Object {
	for _, f := range empty {
		if lookupPrefillEntry(parsed, f) != nil {
			return parsed
		}
	}
	for _, wrapper := range []string{"checklist", "fields", "data", "result"} {
		if inner, ok := jsonx.AsObject(parsed.Val(wrapper)); ok && inner != nil {
			for _, f := range empty {
				if lookupPrefillEntry(inner, f) != nil {
					return inner
				}
			}
		}
	}
	return parsed
}

// lookupPrefillEntry finds field f in parsed: exact key first, then
// case-insensitive, Chinese field label, or "<field>（...）" / "<field>(...)".
func lookupPrefillEntry(parsed *jsonx.Object, f string) *jsonx.Object {
	if eo, ok := jsonx.AsObject(parsed.Val(f)); ok && eo != nil {
		return eo
	}
	wantLower := strings.ToLower(f)
	wantLabel := prefillFieldLabel(f)
	for _, k := range parsed.Keys() {
		kt := strings.TrimSpace(k)
		kl := strings.ToLower(kt)
		matched := kl == wantLower ||
			(wantLabel != "" && kt == wantLabel) ||
			strings.HasPrefix(kl, wantLower+"（") ||
			strings.HasPrefix(kl, wantLower+"(") ||
			strings.HasPrefix(kl, wantLower+"：") ||
			strings.HasPrefix(kl, wantLower+":")
		if !matched {
			continue
		}
		if eo, ok := jsonx.AsObject(parsed.Val(k)); ok && eo != nil {
			return eo
		}
	}
	return nil
}

// source is a material in the clerk's prompt; at is when it was said or
// written, so an entity's 时间 has something to go on (Discord: tangcuyu).
type source struct{ tag, text, at string }

// localStamp is an ISO time as local "2026-12-01 14:03", "" when unreadable.
func localStamp(iso string) string {
	t, err := time.Parse(time.RFC3339Nano, iso)
	if err != nil {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04")
}

// recordedAt is a material's line prefix: "（记录于 2026-12-01 14:03）".
func recordedAt(iso string) string {
	if t := localStamp(iso); t != "" {
		return "（记录于 " + t + "）"
	}
	return ""
}

// timeSpan is the 时间 field drawn from the materials: their day, or first
// to last day.
func timeSpan(sources []source) string {
	var days []string
	for _, s := range sources {
		if t := localStamp(s.at); t != "" {
			days = append(days, t[:10])
		}
	}
	if len(days) == 0 {
		return ""
	}
	slices.Sort(days)
	if days[0] == days[len(days)-1] {
		return days[0]
	}
	return days[0] + " 至 " + days[len(days)-1]
}

// sourceSummary is the 来源 field drawn from the materials: "2 段对话、1 条笔记".
func sourceSummary(sources []source) string {
	turns, notes := 0, 0
	for _, s := range sources {
		switch {
		case strings.HasPrefix(s.tag, "turn:"):
			turns++
		case strings.HasPrefix(s.tag, "note:"):
			notes++
		}
	}
	var parts []string
	if turns > 0 {
		parts = append(parts, strconv.Itoa(turns)+" 段对话")
	}
	if notes > 0 {
		parts = append(parts, strconv.Itoa(notes)+" 条笔记")
	}
	return "来自 " + strings.Join(parts, "、")
}

func (s *Service) prefill(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ctx := r.Context()
	c, err := s.load(ctx, router.Param(r, "id"))
	if err != nil {
		return err
	}
	if c == nil {
		return plain(w, r, 404, "not found")
	}
	if c.Type == nil || *c.Type == "" {
		return plain(w, r, 409, "set a type first")
	}
	fields, known, _ := specOf(*c.Type)
	if !known {
		return httpx.ErrDefer // fields.filter of undefined throws
	}
	db, _ := s.db()
	materials, err := listMaterials(ctx, db, c.ID)
	if err != nil {
		return dbErr(err)
	}
	if len(materials) == 0 {
		return plain(w, r, 409, "no materials to draw from")
	}
	var sources []source
	for i, m := range materials {
		if i == 30 {
			break
		}
		rv, err := jsonx.Parse([]byte(m.Ref))
		if err != nil || rv == nil {
			return httpx.ErrDefer
		}
		ref, _ := jsonx.AsObject(rv) // a primitive's or an array's props are undefined
		get := func(k string) any {
			if ref == nil {
				return nil
			}
			return ref.Val(k)
		}
		switch {
		case m.Kind == "note" && jsonx.Truthy(get("text")):
			t, ok := get("text").(string)
			if !ok {
				return httpx.ErrDefer
			}
			sources = append(sources, source{"note:" + jsonx.FormatNumber(float64(m.ID)), slice16(t, 800), m.CreatedAt})
		case m.Kind == "turn" && jsonx.Truthy(get("threadId")) && jsonx.Truthy(get("anchorId")):
			anchor, ok := get("anchorId").(string)
			if !ok {
				return httpx.ErrDefer
			}
			text, _, ok := getMessageText(ctx, db, anchor)
			if !ok {
				return httpx.ErrDefer
			}
			if jsonx.TrimJS(text) != "" {
				at := getMessageTime(ctx, db, anchor)
				if at == "" {
					at = m.CreatedAt
				}
				sources = append(sources, source{"turn:" + anchor, slice16(text, 800), at})
			}
		}
	}
	if len(sources) == 0 {
		return plain(w, r, 409, "materials have no readable text")
	}
	clv, ok := checklistOf(c)
	if !ok || clv == nil {
		return httpx.ErrDefer
	}
	var empty []string
	var existing []string
	for _, f := range fields {
		e, _ := entryOf(clv, f)
		if e == nil {
			empty = append(empty, f)
			continue
		}
		v, _, ok := entryValue(e)
		if !ok {
			return httpx.ErrDefer
		}
		trimmed := jsonx.TrimJS(v)
		if trimmed == "" {
			empty = append(empty, f)
		} else {
			label := f
			if lbl := prefillFieldLabel(f); lbl != "" {
				label += "（" + lbl + "）"
			}
			existing = append(existing, "- "+label+"："+slice16(trimmed, 300))
		}
	}
	if len(empty) == 0 {
		out := jsonx.NewObject()
		out.Set("checklist", clv)
		out.Set("filled", []any{})
		httpx.JSON(w, r, 200, out)
		return nil
	}
	cl, isObj := jsonx.AsObject(clv)
	if !isObj || s.Bridge == nil {
		return httpx.ErrDefer
	}
	system := "你是一个资料整理员。根据来源材料，为对象「" + c.Name + "」预填清单字段。\n" + prefillSystemTail
	lines := []string{"待填字段:"}
	for _, f := range empty {
		if h := fieldHints[f]; h != "" {
			lines = append(lines, "- "+f+"："+h)
		} else {
			lines = append(lines, "- "+f)
		}
	}
	if len(existing) > 0 {
		lines = append(lines, "", "已填字段（供参考，勿重复输出）:")
		lines = append(lines, existing...)
	}
	lines = append(lines, "", "材料:")
	for _, src := range sources {
		lines = append(lines, "["+src.tag+"]"+recordedAt(src.at)+" "+src.text)
	}
	raw, got, err := s.Bridge.CrystalSmallText(ctx, system, strings.Join(lines, "\n"))
	if err != nil || !got || raw == "" {
		return plain(w, r, 503, "no model available for prefill")
	}
	parsed := parsePrefillJSON(raw)
	if parsed == nil {
		return plain(w, r, 502, "model gave no usable answer")
	}
	parsed = unwrapPrefillObject(parsed, empty)
	valid := map[string]bool{}
	bare := map[string]string{}
	bareAmbig := map[string]bool{}
	for _, src := range sources {
		valid[src.tag] = true
		if i := strings.IndexByte(src.tag, ':'); i >= 0 && i+1 < len(src.tag) {
			b := src.tag[i+1:]
			if prev, exists := bare[b]; exists && prev != src.tag {
				bareAmbig[b] = true
				delete(bare, b)
			} else if !bareAmbig[b] {
				bare[b] = src.tag
			}
		}
	}
	type fill struct {
		field, value string
		srcs         []any
	}
	var fills []fill
	for _, f := range empty {
		eo := lookupPrefillEntry(parsed, f)
		if eo == nil {
			continue // !entry, or a primitive's/array's .value is not a string
		}
		v, ok := eo.Val("value").(string)
		if !ok || jsonx.TrimJS(v) == "" {
			continue
		}
		var list []any
		switch x := eo.Val("sources").(type) {
		case nil:
		case string:
			list = []any{x}
		case []any:
			list = x
		default:
			// (entry.sources ?? []).filter is not a function: defer to Node parity.
			return httpx.ErrDefer
		}
		seen := map[string]bool{}
		srcs := []any{}
		for _, x := range list {
			if t := normalizePrefillTag(jsonx.ToString(x), valid, bare); t != "" && !seen[t] {
				seen[t] = true
				srcs = append(srcs, t)
			}
		}
		if len(srcs) == 0 {
			continue
		}
		fills = append(fills, fill{f, jsonx.TrimJS(v), srcs})
	}
	filled := []any{}
	for _, f := range fills {
		cl.Set(f.field, event("value", f.value, "sources", f.srcs))
		filled = append(filled, f.field)
	}
	// 来源 is where the materials came from: when the clerk leaves it empty,
	// the materials themselves are its value (Discord: tangcuyu).
	if slices.Contains(empty, "source") && !slices.Contains(filled, any("source")) {
		tags := make([]any, len(sources))
		for i, src := range sources {
			tags[i] = src.tag
		}
		cl.Set("source", event("value", sourceSummary(sources), "sources", tags))
		filled = append(filled, "source")
	}
	// 时间 likewise: when the materials were said or written.
	if slices.Contains(empty, "time") && !slices.Contains(filled, any("time")) {
		if span := timeSpan(sources); span != "" {
			tags := make([]any, len(sources))
			for i, src := range sources {
				tags[i] = src.tag
			}
			cl.Set("time", event("value", span, "sources", tags))
			filled = append(filled, "time")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c.Checklist = jsonx.MarshalString(cl)
	c.UpdatedAt = now()
	if err := putCrystal(ctx, db, c); err != nil {
		return err
	}
	if err := maybeNotifyReady(ctx, db, c.ID, s.broadcast(ctx)); err != nil {
		return err
	}
	out := jsonx.NewObject()
	out.Set("checklist", cl)
	out.Set("filled", filled)
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *Service) validate(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	c, err := s.load(r.Context(), router.Param(r, "id"))
	if err != nil {
		return err
	}
	if c == nil {
		return fail(w, r, errNotFound())
	}
	v, ok := validateRow(c)
	if !ok {
		return httpx.ErrDefer
	}
	httpx.JSON(w, r, 200, v)
	return nil
}

func (s *Service) confirm(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, err := bodyOf(r, body, over)
	if err != nil {
		return err
	}
	nv, _ := prop(b, "name")
	cv, _ := prop(b, "checklist")
	name, _ := nv.(string)
	var editCl *jsonx.Object
	switch x := cv.(type) {
	case *jsonx.Object:
		editCl = x
	case []any:
		return httpx.ErrDefer // an array checklist: stored as JSON text Go would not validate the same way
	}
	ctx := r.Context()
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.load(ctx, router.Param(r, "id"))
	if err != nil {
		return err
	}
	if c == nil {
		return fail(w, r, errNotFound())
	}
	db, _ := s.db()
	if c.Stage != "formal" {
		if t := jsonx.TrimJS(name); t != "" {
			c.Name = t
		}
		if editCl != nil {
			c.Checklist = jsonx.MarshalString(editCl)
		}
		v, ok := validateRow(c)
		if !ok {
			return httpx.ErrDefer // validateCrystal would throw after the write
		}
		if err := putCrystal(ctx, db, c); err != nil {
			return err
		}
		if v.Val("ready") != true {
			return fail(w, r, &svcErr{msg: "checklist incomplete", code: "not_ready", validation: v})
		}
		c.Stage = "formal"
		ts := now()
		c.FormalAt = &ts
		c.Slot = nil
		c.Dormant = 0
		c.UpdatedAt = now()
		if err := putCrystal(ctx, db, c); err != nil {
			return err
		}
	}
	s.broadcast(ctx)("crystal_formalized", event("id", c.ID, "name", c.Name, "type", strOrNull(c.Type)))
	httpx.JSON(w, r, 200, c.object())
	return nil
}

func (s *Service) cancel(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, err := bodyOf(r, body, over)
	if err != nil {
		return err
	}
	kv, _ := prop(b, "keepObserving")
	keep := kv != false
	ctx := r.Context()
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.load(ctx, router.Param(r, "id"))
	if err != nil {
		return err
	}
	if c == nil {
		return fail(w, r, errNotFound())
	}
	c.Notified = 1
	if c.Origin == "nucleus" || !keep {
		c.Dormant = 1
		c.Slot = nil
	}
	c.UpdatedAt = now()
	db, _ := s.db()
	if err := putCrystal(ctx, db, c); err != nil {
		return err
	}
	httpx.JSON(w, r, 200, c.object())
	return nil
}

// parsePrefillJSON is Node's: the answer bare or fenced, else its outermost
// {...} (tool models often wrap the JSON in a sentence). nil: no object.
func parsePrefillJSON(raw string) *jsonx.Object {
	cleaned := stripFence(raw)
	if v, err := jsonx.Parse([]byte(cleaned)); err == nil {
		o, _ := jsonx.AsObject(v)
		return o
	}
	a, b := strings.Index(cleaned, "{"), strings.LastIndex(cleaned, "}")
	if a >= 0 && b > a {
		if v, err := jsonx.Parse([]byte(cleaned[a : b+1])); err == nil {
			o, _ := jsonx.AsObject(v)
			return o
		}
	}
	return nil
}
