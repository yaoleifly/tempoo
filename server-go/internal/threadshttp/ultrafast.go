package threadshttp

import "github.com/yetone/alma/server-go/internal/jsonx"

// UltrafastKey is the thread metadata key that raises the chat's Fast to
// Ultrafast (codex-acp's step above fast, metadata.ultrafast). It counts only
// while fastMode is on, so a client that doesn't know it still shows Fast.
const UltrafastKey = "ultrafast"

// ultrafastOf is whether a thread's metadata asks for Ultrafast.
func ultrafastOf(metadata any) bool {
	m, ok := jsonx.AsObject(metadata)
	return ok && m != nil && m.Val(UltrafastKey) == true
}

// plainFast makes a choice of Fast that says nothing of Ultrafast (a client
// that doesn't know it) mean just that: Ultrafast uses the plan up faster,
// so a choice made earlier must not come back with it.
func plainFast(existing, updates *jsonx.Object) {
	if !updates.Has("fastMode") || !ultrafastOf(existing.Val("metadata")) {
		return
	}
	v, given := updates.Get("metadata")
	m, ok := jsonx.AsObject(v)
	if given && !ok || ok && m.Has(UltrafastKey) {
		return
	}
	if ok {
		m = m.Clone()
	} else {
		m = jsonx.NewObject()
	}
	m.Set(UltrafastKey, false)
	updates.Set("metadata", m)
}
