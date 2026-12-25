package modelcaps

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"
)

func linearExtract(keys []string, id string) string {
	l := jsLower(id)
	best := ""
	bestLen := 0
	for _, k := range keys {
		kl := jsLower(k)
		if len(kl) > bestLen && strings.Contains(l, kl) {
			best, bestLen = k, len(kl)
		}
	}
	return best
}

func packOf(keys []string) *pack {
	b := newPacker()
	for i, k := range keys {
		b.add(k, fmt.Sprintf(`{"n":%d}`, i%7))
	}
	return b.done()
}

// TestPackLongestIn checks the lookup by pieces against the scan it stands for.
func TestPackLongestIn(t *testing.T) {
	keys := []string{
		"",
		"bar",
		"GPT-4",
		"gpt-4",
		"ab",
		"abc",
		"bc",
		"a",
		"c",
		"claude-opus-4-5",
		"openai:gpt-4o",
		"gpt-4o-mini",
		"deepseek-r1",
		"deepseek-r1-0528",
		"模型-v1",
		"模型-v1-pro",
		"xyz",
		"wxy",
	}
	p := packOf(keys)
	queries := []string{
		"",
		"nope",
		"abcbar",  // equal-length tie at different positions: "bar" (idx 1) must beat "abc" (idx 5)
		"barabc",  // "bar" still wins
		"GPT-4-x", // case tie: "GPT-4" (idx 2) must beat "gpt-4" (idx 3)
		"wxyz",    // equal-length overlapping: "xyz" (idx 16) beats "wxy" (idx 17)
		"ab",
		"xabcy",
		"gemini-claude-opus-4-5-thinking",
		"proxy/openai:gpt-4o-mini-2024",
		"my-deepseek-r1-0528-turbo",
		"prefix-模型-v1-pro-fast",
		"prefix-模型-v1-lite",
	}
	for _, q := range queries {
		want := linearExtract(keys, q)
		got, _ := p.longestIn(jsLower(q))
		if got != want {
			t.Errorf("longestIn(%q) = %q, want %q", q, got, want)
		}
	}
	// Short keys over a small alphabet, in both cases and with letters whose
	// lowercase has another length: ties and overlaps everywhere.
	r := rand.New(rand.NewSource(1))
	letters := []rune("abAB-İé")
	word := func(n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			b.WriteRune(letters[r.Intn(len(letters))])
		}
		return b.String()
	}
	for round := 0; round < 300; round++ {
		seen := map[string]bool{}
		var ks []string
		for i := 0; i < 1+r.Intn(40); i++ {
			if k := word(1 + r.Intn(5)); !seen[k] {
				seen[k] = true
				ks = append(ks, k)
			}
		}
		p := packOf(ks)
		for i := 0; i < 20; i++ {
			q := word(r.Intn(12))
			want := linearExtract(ks, q)
			if got, _ := p.longestIn(jsLower(q)); got != want {
				t.Fatalf("keys %q: longestIn(%q) = %q, want %q", ks, q, got, want)
			}
		}
	}
}

func TestPackHoldsEveryEntry(t *testing.T) {
	seen := map[string]bool{}
	var keys []string
	for _, k := range append(makeSyntheticCatalogKeys(3000), "", "GPT-X", "gpt-x", "模型-v1") {
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	p := packOf(keys)
	if p.len() != len(keys) {
		t.Fatalf("%d entries, want %d", p.len(), len(keys))
	}
	for i, k := range keys {
		j := p.find(k)
		if j != i || p.key(j) != k || p.json(j) != fmt.Sprintf(`{"n":%d}`, i%7) {
			t.Fatalf("key %q is entry %d (%q)", k, j, p.json(max(j, 0)))
		}
	}
	for _, k := range []string{"nope", "Gpt-x", "openai:"} {
		if j := p.find(k); j != -1 {
			t.Errorf("find(%q) = %d", k, j)
		}
	}
	if len(p.capEnd) != 7 {
		t.Errorf("%d JSONs kept, want the 7 distinct ones", len(p.capEnd))
	}
	b := newPacker()
	b.add("a", "1")
	b.add("b", "2")
	b.add("a", "3")
	if p := b.done(); p.len() != 2 || p.key(0) != "a" || p.json(0) != "3" || p.json(1) != "2" {
		t.Error("a key added twice keeps its place and takes the later JSON")
	}
	if p := newPacker().done(); p.find("a") != -1 {
		t.Error("an empty catalog has no key")
	}
}

// TestPackJSONKeepsUndefined: a key with the value undefined keeps its place.
func TestPackJSONKeepsUndefined(t *testing.T) {
	o := newObject()
	o.Set("vision", true)
	o.Set("contextWindow", undef)
	o.Set("pricing", undef)
	o.Set("n", 1.5)
	v, ok := unpackJSON(packJSON(o))
	got, _ := v.(*object)
	if !ok || got == nil || strings.Join(got.Keys(), " ") != "vision contextWindow pricing n" ||
		got.Val("contextWindow") != undef || got.Val("pricing") != undef || got.Val("n") != 1.5 || got.Val("vision") != true {
		t.Fatalf("got %v from %q", v, packJSON(o))
	}
	if o.Val("pricing") != undef {
		t.Fatal("packJSON changed the entry")
	}
}

const twoModels = `{"openai":{"id":"openai","models":{"gpt-a":{"id":"gpt-a","tool_call":true,"limit":{"context":1000}},"gpt-b":{"id":"gpt-b"}}}}`

// TestRefreshUnchanged: a catalog models.dev still holds costs one request
// and one row; so does the same body from a proxy that drops the ETag.
func TestRefreshUnchanged(t *testing.T) {
	t.Setenv("ALMA_TEST_AUTH_BASE", "")
	db := openDB(t)
	now := time.Now().Truncate(time.Millisecond)
	body, sent, asked := twoModels, "e1", []string{}
	c := &Catalog{DB: func() *sql.DB { return db }, Now: func() time.Time { return now },
		FetchBody: func(_ context.Context, _, tag string) ([]byte, string, bool, error) {
			asked = append(asked, tag)
			if tag != "" && tag == sent {
				return nil, tag, true, nil
			}
			return []byte(body), sent, false, nil
		}}
	writes := func() int64 {
		var n int64
		if err := db.QueryRow(`SELECT total_changes()`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	db.SetMaxOpenConns(1) // total_changes is a connection's
	c.refresh()
	all := c.all
	if all == nil || all.len() != 4 || writes() != 4 {
		t.Fatalf("first refresh: %v entries, %d rows", all, writes())
	}
	step := func(what string, rows int64) {
		t.Helper()
		was := writes()
		now = now.Add(time.Hour)
		c.refresh()
		if !c.fetchedAt.Equal(now) || !c.lastFail.IsZero() {
			t.Fatalf("%s: fetched at %v, want %v", what, c.fetchedAt, now)
		}
		if n := writes() - was; n != rows {
			t.Fatalf("%s: %d rows written, want %d", what, n, rows)
		}
		fresh := &Catalog{DB: c.DB, Now: c.Now}
		fresh.loadDB()
		if !fresh.fetchedAt.Equal(now) || fresh.all.len() != c.all.len() {
			t.Fatalf("%s: the database says %v, %d entries", what, fresh.fetchedAt, fresh.all.len())
		}
	}
	step("304", 1)
	sent = ""
	step("same body, no ETag", 1)
	if c.all != all {
		t.Fatal("an unchanged catalog was built again")
	}
	body = strings.Replace(twoModels, "1000", "2000", 1)
	step("one model changed", 2) // openai:gpt-a and gpt-a
	if v, ok := c.memo("gpt-a"); !ok || v.(*object).Val("contextWindow") != 2000.0 {
		t.Fatalf("gpt-a is %v", v)
	}
	if fmt.Sprintf("%q", asked) != `["" "e1" "e1" ""]` {
		t.Errorf("asked with %q", asked)
	}
	// Rows of a week ago are written again, for the rotator.
	if _, err := db.Exec(`UPDATE model_capabilities_cache SET updated_at = '2026-01-01T00:00:00.000Z'`); err != nil {
		t.Fatal(err)
	}
	body = twoModels
	step("old rows", 4)
}

func TestRefreshFailureKeepsTheCatalog(t *testing.T) {
	t.Setenv("ALMA_TEST_AUTH_BASE", "")
	answer, fail := []byte(twoModels), error(nil)
	c := &Catalog{FetchBody: func(context.Context, string, string) ([]byte, string, bool, error) { return answer, "", false, fail }}
	c.refresh()
	all := c.all
	for _, bad := range []struct {
		body string
		err  error
	}{{"", errors.New("offline")}, {"<html>", nil}, {"null", nil}} {
		answer, fail = []byte(bad.body), bad.err
		c.lastFail = time.Time{}
		c.refresh()
		if c.all != all || c.lastFail.IsZero() {
			t.Errorf("%q %v: catalog %v, last failure %v", bad.body, bad.err, c.all == all, c.lastFail)
		}
	}
	answer, fail = []byte(twoModels), nil
	if c.refresh(); !c.lastFail.IsZero() {
		t.Error("the same catalog after a failure still counts as one")
	}
}

func TestLazyLoadDBAndInvalidation(t *testing.T) {
	db := openDB(t)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range [][2]string{
		{"claude-opus-4-5", `{"reasoning":true,"vision":true}`},
		{"gpt-4o-mini", `{"streaming":true,"functionCalling":true}`},
		{"bad-json", `{not valid`},
	} {
		if _, err := tx.Exec(`INSERT INTO model_capabilities_cache VALUES (?, ?, '2026-12-08T00:00:00.000Z', '', '')`, r[0], r[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	c := &Catalog{DB: func() *sql.DB { return db }}
	ctx := context.Background()
	c.mu.Lock()
	c.loadDB()
	if !c.hasCache() || c.all.len() != 3 || c.parsed != nil {
		c.mu.Unlock()
		t.Fatalf("expected 3 entries, none parsed")
	}
	if got := c.extractKnownModelID("gemini-claude-opus-4-5-thinking"); got != "claude-opus-4-5" {
		c.mu.Unlock()
		t.Fatalf("got %q, want claude-opus-4-5", got)
	}
	// Repeat hits memo.
	if got := c.extractKnownModelID("GEMINI-CLAUDE-OPUS-4-5-THINKING"); got != "claude-opus-4-5" {
		c.mu.Unlock()
		t.Fatalf("memo got %q, want claude-opus-4-5", got)
	}
	// Corrupt entry fails gracefully on lazy parse without breaking other rows.
	if _, ok := c.memo("bad-json"); ok {
		c.mu.Unlock()
		t.Fatalf("expected bad-json to return ok=false")
	}
	c.mu.Unlock()

	// Insert a longer model directly in DB; cached() must forget the answers so far.
	if _, err := db.Exec(`INSERT INTO model_capabilities_cache VALUES ('claude-opus-4-5-thinking', '{"reasoning":true}', '2026-12-08T00:00:00.000Z', '', '')`); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.cached(ctx, "claude-opus-4-5-thinking", ""); !ok {
		t.Fatal("expected cached() to load newly inserted row")
	}
	c.mu.Lock()
	got := c.extractKnownModelID("gemini-claude-opus-4-5-thinking-max")
	c.mu.Unlock()
	if got != "claude-opus-4-5-thinking" {
		t.Fatalf("after insert got %q, want claude-opus-4-5-thinking", got)
	}
}

func makeSyntheticCatalogKeys(n int) []string {
	providers := []string{"openai", "anthropic", "google", "deepseek", "openrouter", "together", "fireworks", "groq", "bedrock", "vertex", "privatemode-ai", "huggingface"}
	families := []string{"gpt-4o", "claude-opus-4-5", "claude-sonnet-4-5", "gemini-2.5-pro", "deepseek-r1-0528", "qwen3-235b-a22b", "llama-4-maverick", "mistral-large-2"}
	keys := make([]string, 0, n)
	for i := 0; i < n; i++ {
		p := providers[i%len(providers)]
		f := families[(i/len(providers))%len(families)]
		if i < len(families) {
			keys = append(keys, f)
		} else {
			keys = append(keys, fmt.Sprintf("%s:%s-v%d", p, f, i))
		}
	}
	return keys
}

func BenchmarkExtractKnownModelID_16k(b *testing.B) {
	keys := makeSyntheticCatalogKeys(16655)
	queries := []string{
		"gemini-claude-opus-4-5-thinking",
		"my-proxy/deepseek-r1-0528-turbo",
		"custom-openai/gpt-4o-mini-2024-07-18-fast",
		"completely-unknown-private-model-xyz-999",
		"openrouter-mirror/qwen3-235b-a22b-instruct",
	}
	b.Run("LinearScan", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = linearExtract(keys, queries[i%len(queries)])
		}
	})
	p := packOf(keys)
	b.Run("Pack", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, _ = p.longestIn(jsLower(queries[i%len(queries)]))
		}
	})
	c := &Catalog{all: p}
	for _, q := range queries {
		_ = c.extractKnownModelID(q)
	}
	b.Run("MemoHit", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = c.extractKnownModelID(queries[i%len(queries)])
		}
	})
}
