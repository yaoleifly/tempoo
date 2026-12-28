package bots

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A deleted bot left its folder (persona, memory, notes) behind for good
// (Discord: jujuxia). It goes to the trash; where that fails or there is
// none it is set aside, never erased.
func TestDeletedBotsFolderIsPutAway(t *testing.T) {
	for _, tc := range []struct {
		name  string
		trash func(gone *string) func(string) error
		aside bool
	}{
		{"trash", func(gone *string) func(string) error {
			return func(p string) error { *gone = p; return os.RemoveAll(p) }
		}, false},
		{"no trash", func(*string) func(string) error { return nil }, true},
		{"the trash refuses", func(*string) func(string) error {
			return func(string) error { return errors.New("no trash here") }
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db, dir := openTestDB(t)
			reg := NewRegistry(func() *sql.DB { return db }, dir)
			var gone string
			reg.Trash = tc.trash(&gone)
			if _, err := reg.EnsureDefaultBot(ctx, "th_main"); err != nil {
				t.Fatal(err)
			}
			bot, err := reg.CreateBot(ctx, CreateBotInput{Name: "Writer"})
			if err != nil {
				t.Fatal(err)
			}
			other, err := reg.CreateBot(ctx, CreateBotInput{Name: "Editor"})
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range []*BotProfile{bot, other} {
				if err := os.MkdirAll(reg.MemoryDir(b), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(reg.MemoryDir(b), "MEMORY.md"), []byte("likes short titles"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			folder := reg.MemoryDir(bot)
			if err := reg.DeleteBot(ctx, bot.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(folder); !os.IsNotExist(err) {
				t.Fatalf("the folder is still there: %v", err)
			}
			_, err = os.Stat(filepath.Join(dir, "bots", ".deleted", bot.ID, "MEMORY.md"))
			if (err == nil) != tc.aside {
				t.Fatalf("set aside: %v, want %v", err == nil, tc.aside)
			}
			if !tc.aside && gone != folder {
				t.Fatalf("the trash got %q, want %q", gone, folder)
			}
			if _, err := os.Stat(filepath.Join(reg.MemoryDir(other), "MEMORY.md")); err != nil {
				t.Fatalf("another bot's folder went with it: %v", err)
			}
		})
	}
}

// The default bot's folder is Alma's whole config folder, and a bot row with
// an id that points elsewhere must not take that place along.
func TestOnlyABotsOwnFolderIsPutAway(t *testing.T) {
	db, dir := openTestDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	reg.Trash = func(p string) error { t.Errorf("%s went to the trash", p); return nil }
	if err := os.MkdirAll(filepath.Join(dir, "bots", "b1", "people"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, b := range []*BotProfile{{ID: DefaultBotID, IsDefault: true}, {ID: ""}, {ID: ".."}, {ID: "b1/people"}, {ID: "never-had-one"}} {
		if err := reg.discardFolder(b); err != nil {
			t.Errorf("%q: %v", b.ID, err)
		}
	}
}
