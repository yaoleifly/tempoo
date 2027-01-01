package herdrtranscript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func modeOf(t *testing.T, dir string) any {
	t.Helper()
	layers := SettingsLayers(dir, "", "")
	if len(layers) == 0 {
		return nil
	}
	o, _ := jsonx.AsObject(layers[0])
	return o.Val("mode")
}

// TestSettingsFileKeptSeesEveryChange: a settings file is parsed once while
// it stays the same, and whatever is written to it counts at the next look.
func TestSettingsFileKeptSeesEveryChange(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "settings.json")
	old := time.Now().Add(-time.Hour)
	write := func(path, text string, at time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if !at.IsZero() {
			if err := os.Chtimes(path, at, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	look := func(want any, when string) {
		t.Helper()
		for i := 0; i < 2; i++ {
			if got := modeOf(t, dir); got != want {
				t.Fatalf("%s: %v, want %v", when, got, want)
			}
		}
	}
	look(nil, "no file")
	write(file, `{"mode":"a"}`, old)
	look("a", "an old file")
	write(file, `{"mode":"b"}`, old.Add(time.Second))
	look("b", "as long, a second newer")
	write(file, `{"mode":"cc"}`, old.Add(time.Second))
	look("cc", "as old, longer")
	write(file, `{"mode":`, old.Add(2*time.Second))
	look(nil, "broken")
	write(file, `{"mode":"d"}`, old.Add(3*time.Second))
	look("d", "whole again")
	// Another file in its place, of the same size and time.
	other := filepath.Join(dir, "other.json")
	write(other, `{"mode":"e"}`, old.Add(3*time.Second))
	if err := os.Rename(other, file); err != nil {
		t.Fatal(err)
	}
	look("e", "another file in its place")
	// Written now: twice within one tick of the clock is seen too.
	now := time.Now()
	write(file, `{"mode":"f"}`, now)
	look("f", "written now")
	write(file, `{"mode":"g"}`, now)
	look("g", "written again in the same tick")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	look(nil, "removed")
}

func benchSettingsLayers(b *testing.B) {
	dir := b.TempDir()
	file := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(file, []byte(`{"mode":"a","hooks":[`+strings.Repeat(`{"matcher":"x","command":"say \"hi\""},`, 700)+`0]}`), 0o600); err != nil {
		b.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(file, old, old); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if len(SettingsLayers(dir, "", "")) != 1 {
			b.Fatal("no settings")
		}
	}
}

func BenchmarkSettingsLayers(b *testing.B) { benchSettingsLayers(b) }

func TestSettingsFileUnchangedIsNotParsedAgain(t *testing.T) {
	if n := testing.Benchmark(benchSettingsLayers).AllocedBytesPerOp(); n > 4*1024 {
		t.Fatalf("%d bytes for a look at a file that did not change", n)
	}
}
