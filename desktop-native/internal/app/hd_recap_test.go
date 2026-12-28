package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func hdRecapJSON(t *testing.T, s string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestHdRecapParse(t *testing.T) {
	session, recaps, ok := hdRecapParse(hdRecapJSON(t, `{"session_id":"s1","made":true,"recaps":[
		{"id":"r1","text":" Fixed the build. ","time":"2026-12-09T10:00:00.123Z","after":"a2"},
		{"id":"r2","text":"","time":"2026-12-09T10:01:00Z","after":"a3"},
		{"id":"r3","text":"No anchor","time":"2026-12-09T10:02:00Z"},
		{"id":"r4","text":"Then the tests.","time":"2026-12-09T10:05:00Z","after":"a4"}]}`))
	if !ok || session != "s1" || len(recaps) != 2 {
		t.Fatalf("ok=%v session=%q recaps=%+v", ok, session, recaps)
	}
	if r := recaps[0]; r.ID != "r1" || r.Text != "Fixed the build." || r.After != "a2" || r.Time.IsZero() {
		t.Fatalf("first: %+v", r)
	}
	if _, _, ok := hdRecapParse(hdRecapJSON(t, `{"error":{"code":"x"}}`)); ok {
		t.Fatal("an error parsed")
	}
	if _, _, ok := hdRecapParse(hdRecapJSON(t, `{"recaps":"nope"}`)); ok {
		t.Fatal("a bad list parsed")
	}
	if s, r, ok := hdRecapParse(hdRecapJSON(t, `{"session_id":"s2","recaps":[],"made":false,"reason":"recent"}`)); !ok || s != "s2" || len(r) != 0 {
		t.Fatalf("empty: %v %q %v", ok, s, r)
	}
}

func hdRecapIDs(items []herdr.ChatItem) []string {
	var ids []string
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	return ids
}

func TestHdRecapMerge(t *testing.T) {
	items := []herdr.ChatItem{{ID: "u1", Kind: herdr.KindUser}, {ID: "a1", Kind: herdr.KindAssistant}, {ID: "u2", Kind: herdr.KindUser}, {ID: "a2", Kind: herdr.KindAssistant}}
	at := func(s string) hdRecap {
		r := hdRecap{After: "a1"}
		r.ID, r.Text = s, s
		return r
	}
	eq := func(t *testing.T, got []herdr.ChatItem, want ...string) {
		t.Helper()
		ids := hdRecapIDs(got)
		if len(ids) != len(want) {
			t.Fatalf("got %v, want %v", ids, want)
		}
		for i := range ids {
			if ids[i] != want[i] {
				t.Fatalf("got %v, want %v", ids, want)
			}
		}
	}

	t.Run("anchor found", func(t *testing.T) {
		got := hdRecapMerge(items, []hdRecap{at("r1")})
		eq(t, got, "u1", "a1", "recap:r1", "u2", "a2")
		if got[2].Kind != herdr.KindRecap || got[2].Text != "r1" {
			t.Fatalf("recap item: %+v", got[2])
		}
		asked := at("r1")
		asked.Ask = "Fix the flicker"
		if got := hdRecapMerge(items, []hdRecap{asked}); got[2].Ask != "Fix the flicker" {
			t.Fatalf("recap item: %+v", got[2])
		}
		eq(t, items, "u1", "a1", "u2", "a2") // the store's list is untouched
	})
	t.Run("anchor at the end", func(t *testing.T) {
		r := at("r1")
		r.After = "a2"
		eq(t, hdRecapMerge(items, []hdRecap{r}), "u1", "a1", "u2", "a2", "recap:r1")
	})
	t.Run("anchor not loaded", func(t *testing.T) {
		r := at("r1")
		r.After = "gone"
		got := hdRecapMerge(items, []hdRecap{r})
		eq(t, got, "u1", "a1", "u2", "a2")
	})
	t.Run("duplicate anchors: newest wins", func(t *testing.T) {
		old, mid, newer := at("old"), at("mid"), at("new")
		old.Time = mustTime(t, "2026-12-09T10:00:00Z")
		mid.Time = mustTime(t, "2026-12-09T10:10:00Z")
		newer.Time = mustTime(t, "2026-12-09T10:20:00Z")
		eq(t, hdRecapMerge(items, []hdRecap{old, newer, mid}), "u1", "a1", "recap:new", "u2", "a2")
		// Without times, the later in the list (oldest first) wins.
		eq(t, hdRecapMerge(items, []hdRecap{at("x"), at("y")}), "u1", "a1", "recap:y", "u2", "a2")
	})
	t.Run("two anchors", func(t *testing.T) {
		r2 := at("r2")
		r2.After = "a2"
		eq(t, hdRecapMerge(items, []hdRecap{at("r1"), r2}), "u1", "a1", "recap:r1", "u2", "a2", "recap:r2")
	})
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
