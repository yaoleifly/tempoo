package herdr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func BenchmarkTailLines(b *testing.B) {
	p := filepath.Join(b.TempDir(), "session.jsonl")
	line := `{"type":"assistant","message":{"content":"` + strings.Repeat("words 你好 ", 60) + `"}}` + "\n"
	if err := os.WriteFile(p, []byte(strings.Repeat(line, 600)), 0o600); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if len(TailLines(p, 0)) < 200 {
			b.Fatal("lines missing")
		}
	}
}
