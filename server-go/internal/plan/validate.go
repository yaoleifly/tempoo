package plan

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

var idPattern = lazyre.New(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// detectCycle is plan-weave's: the first cycle found by a DFS over ids in
// order, as the path closing on its first node.
func detectCycle(ids []string, depsOf func(string) []string) []string {
	visiting := map[string]bool{}
	done := map[string]bool{}
	var stack []string
	var visit func(id string) []string
	visit = func(id string) []string {
		if done[id] {
			return nil
		}
		if visiting[id] {
			for i, s := range stack {
				if s == id {
					return append(append([]string{}, stack[i:]...), id)
				}
			}
			return []string{id} // unreachable: visiting ids are on the stack
		}
		visiting[id] = true
		stack = append(stack, id)
		for _, d := range depsOf(id) {
			if c := visit(d); c != nil {
				return c
			}
		}
		stack = stack[:len(stack)-1]
		delete(visiting, id)
		done[id] = true
		return nil
	}
	for _, id := range ids {
		if c := visit(id); c != nil {
			return c
		}
	}
	return nil
}

// jsStr is `${v}` for a value validateManifest interpolates; ok=false for
// an object or array, whose String() this port does not reproduce.
func jsStr(v any, present bool) (string, bool) {
	if !present {
		return "undefined", true
	}
	switch v.(type) {
	case *jsonx.Object, []any:
		return "", false
	}
	return jsonx.ToString(v), true
}

// iterable is `x ?? []` used in for…of: ok=false for a value for…of
// would throw on or walk differently (a string iterates its characters).
func iterable(o *jsonx.Object, k string) ([]any, bool) {
	if o == nil {
		return nil, true
	}
	v, ok := o.Get(k)
	if !ok || v == nil {
		return nil, true
	}
	a, ok := v.([]any)
	return a, ok
}

// prop is `x?.k` / `x.k` on a JSON value that is not null: only objects
// have own properties (arrays and primitives give undefined for these
// keys).
func prop(v any, k string) (any, bool) {
	if o, ok := jsonx.AsObject(v); ok {
		return o.Get(k)
	}
	return nil, false
}

// validateManifest is plan-weave's validateManifest. The result is the
// new manifest {version, title, goal, createdAt, updatedAt, tasks} with
// the input's task objects as they came. errDefer for input Node would
// throw a TypeError on, or stringify in a way not reproduced here.
func validateManifest(input any, now string) (*jsonx.Object, error) {
	var errs []string
	m, _ := jsonx.AsObject(input)
	if m == nil {
		m = jsonx.NewObject()
	}
	title, goal := m.Val("title"), m.Val("goal")
	if t, ok := title.(string); !ok || t == "" {
		errs = append(errs, "plan.title is required (short name for the plan)")
	}
	if g, ok := goal.(string); !ok || g == "" {
		errs = append(errs, `plan.goal is required (what "done" means overall)`)
	}
	tasks, _ := m.Val("tasks").([]any)
	if len(tasks) == 0 {
		errs = append(errs, "plan.tasks must be a non-empty array")
	}
	for _, t := range tasks {
		if t == nil {
			return nil, errDefer // detectCycle's tasks.find(t => t.id …) throws on null
		}
	}

	var taskIDs []string
	hasTask := map[string]bool{}
	for _, tv := range tasks {
		task, _ := jsonx.AsObject(tv)
		tid, _ := func() (string, bool) { v, _ := prop(tv, "id"); s, ok := v.(string); return s, ok }()
		if tid == "" || !idPattern.MatchString(tid) {
			errs = append(errs, `task id "`+tid+`" is invalid — use letters/digits/-/_ (e.g. "T1")`)
			continue
		}
		if hasTask[tid] {
			errs = append(errs, `duplicate task id "`+tid+`"`)
		} else {
			hasTask[tid] = true
			taskIDs = append(taskIDs, tid)
		}
		if s, ok := task.Val("title").(string); !ok || s == "" {
			errs = append(errs, "task "+tid+": title is required")
		}
		blocks, _ := task.Val("blocks").([]any)
		if len(blocks) == 0 {
			errs = append(errs, "task "+tid+": needs at least one block")
			continue
		}
		for _, b := range blocks {
			if b == nil {
				return nil, errDefer // block.deps on null throws
			}
		}
		var blockIDs []string
		hasBlock := map[string]bool{}
		hasImpl := false
		for _, bv := range blocks {
			v, _ := prop(bv, "id")
			bid, _ := v.(string)
			if bid == "" || !idPattern.MatchString(bid) {
				errs = append(errs, "task "+tid+`: block id "`+bid+`" is invalid`)
				continue
			}
			block, _ := jsonx.AsObject(bv)
			if hasBlock[bid] {
				errs = append(errs, "task "+tid+`: duplicate block id "`+bid+`"`)
			} else {
				hasBlock[bid] = true
				blockIDs = append(blockIDs, bid)
			}
			ty := block.Val("type")
			if ty != "implementation" && ty != "review" {
				errs = append(errs, "block "+tid+":"+bid+`: type must be "implementation" or "review"`)
			}
			if ty == "implementation" {
				hasImpl = true
			}
			if s, ok := block.Val("title").(string); !ok || s == "" {
				errs = append(errs, "block "+tid+":"+bid+": title is required")
			}
			if s, ok := block.Val("instructions").(string); !ok || s == "" {
				errs = append(errs, "block "+tid+":"+bid+": instructions are required (what the agent must do)")
			}
			deps, ok := iterable(block, "deps")
			if !ok {
				return nil, errDefer
			}
			for _, d := range deps {
				if d == bid {
					errs = append(errs, "block "+tid+":"+bid+": depends on itself")
				}
			}
		}
		for _, bv := range blocks {
			block, _ := jsonx.AsObject(bv)
			deps, ok := iterable(block, "deps")
			if !ok {
				return nil, errDefer
			}
			for _, d := range deps {
				if ds, isS := d.(string); isS && hasBlock[ds] {
					continue
				}
				idv, has := prop(bv, "id")
				id, ok1 := jsStr(idv, has)
				dep, ok2 := jsStr(d, true)
				if !ok1 || !ok2 {
					return nil, errDefer
				}
				errs = append(errs, "block "+tid+":"+id+`: unknown dep "`+dep+`" (block deps reference block ids within the same task)`)
			}
		}
		if !hasImpl {
			errs = append(errs, "task "+tid+": needs at least one implementation block")
		}
		if c := detectCycle(blockIDs, func(id string) []string {
			for _, bv := range blocks {
				if v, _ := prop(bv, "id"); v == id {
					deps, _ := iterable(bv.(*jsonx.Object), "deps")
					return knownStrings(deps, hasBlock)
				}
			}
			return nil
		}); c != nil {
			errs = append(errs, "task "+tid+": block dependency cycle: "+strings.Join(c, " → "))
		}
	}

	for _, tv := range tasks {
		task, _ := jsonx.AsObject(tv)
		deps, ok := iterable(task, "deps")
		if !ok {
			return nil, errDefer
		}
		for _, d := range deps {
			if ds, isS := d.(string); isS && hasTask[ds] {
				continue
			}
			idv, has := prop(tv, "id")
			id, ok1 := jsStr(idv, has)
			dep, ok2 := jsStr(d, true)
			if !ok1 || !ok2 {
				return nil, errDefer
			}
			errs = append(errs, "task "+id+`: unknown dep "`+dep+`"`)
		}
	}
	if c := detectCycle(taskIDs, func(id string) []string {
		for _, tv := range tasks {
			if v, _ := prop(tv, "id"); v == id {
				deps, _ := iterable(tv.(*jsonx.Object), "deps")
				return knownStrings(deps, hasTask)
			}
		}
		return nil
	}); c != nil {
		errs = append(errs, "task dependency cycle: "+strings.Join(c, " → "))
	}

	if len(errs) > 0 {
		return nil, werr("Invalid plan:\n- "+strings.Join(errs, "\n- "), 400)
	}

	out := jsonx.NewObject()
	out.Set("version", "alma-plan/v1")
	out.Set("title", title)
	out.Set("goal", goal)
	if c, ok := m.Val("createdAt").(string); ok {
		out.Set("createdAt", c)
	} else {
		out.Set("createdAt", now)
	}
	out.Set("updatedAt", now)
	out.Set("tasks", tasks)
	return out, nil
}

func knownStrings(deps []any, known map[string]bool) []string {
	var out []string
	for _, d := range deps {
		if s, ok := d.(string); ok && known[s] {
			out = append(out, s)
		}
	}
	return out
}
