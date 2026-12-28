package herdr

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func TestHerdrLaterCRUDPersistAndExpiry(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	var events []map[string]int64

	baseNow := time.Date(2026, 12, 25, 19, 0, 0, 0, time.UTC)
	now := baseNow
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	setNow := func(ts time.Time) {
		mu.Lock()
		now = ts
		mu.Unlock()
	}

	svc := &Service{
		DataDir: dir,
		now:     nowFn,
		LaterChanged: func(_ context.Context, tabs map[string]int64) error {
			mu.Lock()
			events = append(events, cloneLaterMap(tabs))
			mu.Unlock()
			return nil
		},
	}
	t.Cleanup(svc.StopLaterTimer)
	mustJSON := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	reg := router.New("")
	svc.Register(reg)

	// Empty initially.
	got := routetest.Obj(t, reg, http.MethodGet, "/api/herdr/later", "", http.StatusOK)
	if len(got.Val("tabs").(*jsonx.Object).Keys()) != 0 {
		t.Fatalf("expected empty tabs, got %s", got.String())
	}

	// Bad requests.
	routetest.Obj(t, reg, http.MethodPut, "/api/herdr/later", `{}`, http.StatusBadRequest)
	routetest.Obj(t, reg, http.MethodPut, "/api/herdr/later", `{"tabs":[]}`, http.StatusBadRequest)
	routetest.Obj(t, reg, http.MethodPut, "/api/herdr/later", `{"tab":"t1","until":"bad"}`, http.StatusBadRequest)

	// Set t1 and t2.
	u1 := baseNow.Add(1 * time.Hour).UnixMilli()
	u2 := baseNow.Add(14 * time.Hour).UnixMilli()
	res := routetest.Obj(t, reg, http.MethodPut, "/api/herdr/later", mustJSON(map[string]any{"tab": "t1", "until": u1}), http.StatusOK)
	if tabs := res.Val("tabs").(*jsonx.Object); tabs.Val("t1") != float64(u1) {
		t.Fatalf("put t1: %s", res.String())
	}
	res = routetest.Obj(t, reg, http.MethodPut, "/api/herdr/later", mustJSON(map[string]any{"tab": "t2", "until": u2}), http.StatusOK)
	if tabs := res.Val("tabs").(*jsonx.Object); tabs.Val("t2") != float64(u2) {
		t.Fatalf("put t2: %s", res.String())
	}

	// Verify file on disk (<DataDir>/herdr/later-tabs.json).
	raw, err := os.ReadFile(filepath.Join(dir, "herdr", "later-tabs.json"))
	if err != nil {
		t.Fatalf("read later-tabs.json: %v", err)
	}
	var onDisk map[string]int64
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatalf("unmarshal later-tabs.json: %v", err)
	}
	if onDisk["t1"] != u1 || onDisk["t2"] != u2 {
		t.Fatalf("on disk = %v, want t1=%d t2=%d", onDisk, u1, u2)
	}

	// Restart persistence: fresh Service reads the file.
	svc2 := &Service{
		DataDir:      dir,
		now:          nowFn,
		LaterChanged: func(context.Context, map[string]int64) error { return nil },
	}
	t.Cleanup(svc2.StopLaterTimer)
	reg2 := router.New("")
	svc2.Register(reg2)
	got2 := routetest.Obj(t, reg2, http.MethodGet, "/api/herdr/later", "", http.StatusOK)
	if tabs := got2.Val("tabs").(*jsonx.Object); tabs.Val("t1") != float64(u1) || tabs.Val("t2") != float64(u2) {
		t.Fatalf("after restart: %s", got2.String())
	}

	// Expiry pruning when clock advances past u1 (but before u2).
	setNow(baseNow.Add(2 * time.Hour))
	got3 := routetest.Obj(t, reg2, http.MethodGet, "/api/herdr/later", "", http.StatusOK)
	tabs3 := got3.Val("tabs").(*jsonx.Object)
	if _, hasT1 := tabs3.Get("t1"); hasT1 {
		t.Fatalf("t1 should have expired: %s", got3.String())
	}
	if tabs3.Val("t2") != float64(u2) {
		t.Fatalf("t2 should remain: %s", got3.String())
	}

	// Cancel t2 via until: null.
	got4 := routetest.Obj(t, reg2, http.MethodPut, "/api/herdr/later", `{"tab":"t2","until":null}`, http.StatusOK)
	if len(got4.Val("tabs").(*jsonx.Object).Keys()) != 0 {
		t.Fatalf("after cancel: %s", got4.String())
	}

	// Replace whole map via tabs object (drops expired entries).
	u3 := baseNow.Add(5 * time.Hour).UnixMilli()
	past := baseNow.Add(1 * time.Hour).UnixMilli()
	got5 := routetest.Obj(t, reg2, http.MethodPut, "/api/herdr/later", mustJSON(map[string]any{
		"tabs": map[string]any{"t3": u3, "tOld": past, "": u3},
	}), http.StatusOK)
	tabs5 := got5.Val("tabs").(*jsonx.Object)
	if len(tabs5.Keys()) != 1 || tabs5.Val("t3") != float64(u3) {
		t.Fatalf("replace tabs: %s", got5.String())
	}
}

func TestHerdrLaterExpiryTimerBroadcasts(t *testing.T) {
	dir := t.TempDir()
	ch := make(chan map[string]int64, 4)
	svc := &Service{
		DataDir: dir,
		LaterChanged: func(_ context.Context, tabs map[string]int64) error {
			ch <- cloneLaterMap(tabs)
			return nil
		},
	}
	t.Cleanup(svc.StopLaterTimer)
	reg := router.New("")
	svc.Register(reg)

	soon := time.Now().Add(120 * time.Millisecond).UnixMilli()
	b, _ := json.Marshal(map[string]any{"tab": "t-soon", "until": soon})
	routetest.Obj(t, reg, http.MethodPut, "/api/herdr/later", string(b), http.StatusOK)

	// First broadcast is the PUT itself.
	first := <-ch
	if first["t-soon"] != soon {
		t.Fatalf("first event = %v, want t-soon=%d", first, soon)
	}
	// Second broadcast arrives automatically when the expiry timer fires.
	select {
	case second := <-ch:
		if len(second) != 0 {
			t.Fatalf("after expiry expected empty map, got %v", second)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for later expiry broadcast")
	}
}
