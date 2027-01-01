package server

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/store"
)

func storedSettingsDB(tb testing.TB, raw string) *sql.DB {
	tb.Helper()
	db, err := store.Open(filepath.Join(tb.TempDir(), store.DBFile))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL)`); err != nil {
		tb.Fatal(err)
	}
	if raw != "" {
		if _, err := db.Exec(`INSERT INTO app_settings VALUES ('default', ?)`, raw); err != nil {
			tb.Fatal(err)
		}
	}
	return db
}

// TestStoredSettingSeesEveryChange: the settings are kept parsed, and a row
// written a moment ago, by whomever, is the one that counts.
func TestStoredSettingSeesEveryChange(t *testing.T) {
	ctx := context.Background()
	a := storedSettingsDB(t, `{"general":{"autoResumeUsageLimit":false}}`)
	b := storedSettingsDB(t, `{"general":{"autoResumeUsageLimit":true}}`)
	write := func(raw string) {
		t.Helper()
		if _, err := a.Exec(`UPDATE app_settings SET settings_data = ? WHERE id = 'default'`, raw); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		if autoResumeUsageLimitStored(ctx, a) || !autoResumeUsageLimitStored(ctx, b) {
			t.Fatal("the setting of another database")
		}
	}
	for i := 0; i < 3; i++ {
		write(`{"general":{"autoResumeUsageLimit":true}}`)
		if !autoResumeUsageLimitStored(ctx, a) {
			t.Fatal("still off after it was turned on")
		}
		write(`{"general":{"autoResumeUsageLimit":false}}`)
		if autoResumeUsageLimitStored(ctx, a) {
			t.Fatal("still on after it was turned off")
		}
	}
	// What can't be read leaves a setting at its default, on, and the kept
	// ones out of it.
	for _, raw := range []string{`{"general":`, `[1]`, `null`, ``} {
		write(raw)
		for i := 0; i < 2; i++ {
			if !autoResumeUsageLimitStored(ctx, a) {
				t.Fatalf("%q: off", raw)
			}
		}
	}
	write(`{"general":{"autoResumeUsageLimit":false}}`)
	if autoResumeUsageLimitStored(ctx, a) {
		t.Fatal("on after the row was whole again")
	}
	if _, err := a.Exec(`DELETE FROM app_settings`); err != nil {
		t.Fatal(err)
	}
	if !autoResumeUsageLimitStored(ctx, a) || !autoResumeUsageLimitStored(ctx, nil) {
		t.Fatal("off without a row")
	}
}

func benchStoredSetting(b *testing.B) {
	db := storedSettingsDB(b, `{"general":{"autoResumeUsageLimit":false},"x":[`+strings.Repeat(`{"name":"value \"quoted\"","n":1},`, 600)+`0]}`)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if storedSettingOn(ctx, db, func(o *jsonx.Object) bool { return o.Val("x") == nil }) {
			b.Fatal("not the settings stored")
		}
	}
}

func BenchmarkStoredSetting(b *testing.B) { benchStoredSetting(b) }

// TestStoredSettingUnchangedIsNotReadAgain: a pane at a usage limit asks
// several times a second.
func TestStoredSettingUnchangedIsNotReadAgain(t *testing.T) {
	if n := testing.Benchmark(benchStoredSetting).AllocedBytesPerOp(); n > 8*1024 {
		t.Fatalf("%d bytes for a look at settings that did not change", n)
	}
}
