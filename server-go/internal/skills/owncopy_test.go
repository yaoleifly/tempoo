package skills

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// What a chat taught a built-in skill goes into the user's copy of it, which
// stands in for the built-in one; the app's own folder is never written
// (Discord: jujuxia).
func TestBuiltInSkillEvolvesInTheUsersFolder(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	dir := write(t, e.bundled, "deck", md("deck", "built in", "", "make slides"))
	os.MkdirAll(filepath.Join(dir, "scripts"), 0o755)
	os.WriteFile(filepath.Join(dir, "scripts", "build.sh"), []byte("echo hi"), 0o755)

	find := func(name string) *jsonx.Object {
		t.Helper()
		in, _, err := e.svc.Cache(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out *jsonx.Object
		for _, sk := range in {
			if sk.Val("name") == name {
				if out != nil {
					t.Fatalf("%s is listed twice", name)
				}
				out = sk
			}
		}
		if out == nil {
			t.Fatalf("no %s", name)
		}
		return out
	}

	own, made, err := e.svc.Writable(ctx, dir)
	if want := filepath.Join(e.personal(), "deck"); err != nil || !made || own != want {
		t.Fatalf("own copy = %q made=%v err=%v, want %q", own, made, err, want)
	}
	if b, _ := os.ReadFile(filepath.Join(own, "scripts", "build.sh")); string(b) != "echo hi" {
		t.Fatalf("the skill's script didn't come along: %q", b)
	}
	os.WriteFile(filepath.Join(own, "SKILL.md"), []byte(md("deck", "taught", "", "make slides, short ones")), 0o644)
	if err := e.svc.Reload(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if sk := find("deck"); sk.Val("path") != own || sk.Val("source") != "personal" || sk.Val("description") != "taught" {
		t.Fatalf("the taught skill isn't the one in use: %v", sk)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "SKILL.md")); string(b) != md("deck", "built in", "", "make slides") {
		t.Fatalf("the app's own skill changed: %s", b)
	}

	// The next lesson goes into the same copy, whichever folder is asked for.
	for _, d := range []string{dir, own} {
		if again, made, err := e.svc.Writable(ctx, d); again != own || made || err != nil {
			t.Fatalf("Writable(%s) = %q made=%v err=%v", d, again, made, err)
		}
	}

	// Without it the built-in one is back.
	os.RemoveAll(own)
	if err := e.svc.Reload(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if sk := find("deck"); sk.Val("path") != dir {
		t.Fatalf("the built-in skill isn't back: %v", sk)
	}
}

func TestWritableLeavesOtherSkillsWhereTheyAre(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	built := write(t, e.bundled, "deck", md("deck", "built in", "", "a"))
	pin := write(t, e.bundled, "herdr", md("herdr", "built in", "", "b"))
	mine := write(t, e.personal(), "mine", md("mine", "personal", "", "c"))
	project := write(t, filepath.Join(t.TempDir(), ".alma", "skills"), "round", md("round", "project", "", "d"))
	for _, d := range []string{mine, project} {
		if own, made, err := e.svc.Writable(ctx, d); own != d || made || err != nil {
			t.Fatalf("Writable(%s) = %q made=%v err=%v", d, own, made, err)
		}
	}
	if _, _, err := e.svc.Writable(ctx, pin); !errors.Is(err, errPinned) {
		t.Fatalf("herdr got a copy: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.personal(), "herdr")); err == nil {
		t.Fatal("herdr was copied")
	}

	// A folder of the user's own by that name is left alone, and without the
	// mark it doesn't stand in for the built-in skill.
	old := write(t, e.personal(), "deck", md("deck", "an old copy", "", "e"))
	own, made, err := e.svc.Writable(ctx, built)
	if err != nil || !made || own != filepath.Join(e.personal(), "deck-2") {
		t.Fatalf("own copy = %q made=%v err=%v", own, made, err)
	}
	if b, _ := os.ReadFile(filepath.Join(old, "SKILL.md")); string(b) != md("deck", "an old copy", "", "e") {
		t.Fatalf("the user's own folder changed: %s", b)
	}
	os.RemoveAll(own)
	if err := e.svc.Reload(ctx, ""); err != nil {
		t.Fatal(err)
	}
	in, _, _ := e.svc.Cache(ctx)
	for _, sk := range in {
		if sk.Val("name") == "deck" && sk.Val("path") != built {
			t.Fatalf("an old copy stands in for the built-in skill: %v", sk)
		}
	}
}
