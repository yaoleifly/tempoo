package threadshttp

import (
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// Ultrafast is chosen with Fast in one request. A later choice of Fast alone,
// by a client that doesn't know Ultrafast, is plain Fast.
func TestUltrafastGoesWithAPlainFast(t *testing.T) {
	db, reg, _ := setup(t)
	thread(t, db, "t", "T", `{"keep":1}`)
	for _, step := range []struct{ put, meta string }{
		{`{"fastMode":true,"metadata":{"ultrafast":true}}`, `{"keep":1,"ultrafast":true}`},
		{`{"reasoningEffort":"high"}`, `{"keep":1,"ultrafast":true}`},
		{`{"metadata":{"z":1}}`, `{"keep":1,"ultrafast":true,"z":1}`},
		{`{"fastMode":true}`, `{"keep":1,"ultrafast":false,"z":1}`},
		{`{"fastMode":true,"metadata":{"ultrafast":true}}`, `{"keep":1,"ultrafast":true,"z":1}`},
		{`{"fastMode":false,"metadata":{"z":2}}`, `{"keep":1,"ultrafast":false,"z":2}`},
		{`{"fastMode":true}`, `{"keep":1,"ultrafast":false,"z":2}`},
	} {
		row := routetest.Obj(t, reg, "PUT", "/api/threads/t", step.put, 200)
		if got := string(jsonx.Marshal(row.Val("metadata"))); got != step.meta {
			t.Fatalf("%s: metadata %s, want %s", step.put, got, step.meta)
		}
	}
}
