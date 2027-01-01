package store

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every connection of the pool deletes children with their parent, as Node's
// connection does.
func TestForeignKeysOnEveryConnection(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), DBFile))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i := range 2 {
		c, err := db.Conn(ctx) // held, so the next one is another connection
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		var on int
		if err := c.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&on); err != nil || on != 1 {
			t.Errorf("connection %d: foreign_keys %d %v", i, on, err)
		}
	}
}

// Six writers used to turn foreign keys on, write, and turn them OFF before
// they gave the connection back: from then on whoever got it next left rows
// behind (a deleted chat's pictures stayed in the gallery).
func TestNobodyTurnsForeignKeysOff(t *testing.T) {
	off := regexp.MustCompile(`(?i)foreign_keys\s*(=\s*|\()\s*(off|0|false|no)\b`)
	// The migration that rebuilds a table runs on its own connection before
	// the server opens the pool, and turns them on again.
	allowed := map[string]bool{filepath.Join("schema", "tables.go"): true}
	seen := 0
	for _, root := range []string{"..", filepath.Join("..", "..", "cmd")} {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			seen++
			rel, _ := filepath.Rel(root, p)
			if m := off.Find(b); m != nil && !allowed[rel] {
				t.Errorf("%s: %s on a pooled connection", p, m)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen < 500 {
		t.Fatalf("only %d files looked at", seen)
	}
}
