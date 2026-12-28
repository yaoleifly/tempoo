package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// A skill's text is read where it is asked for, never kept with the list
// (postmortem/546).
func TestSkillTextIsNotHeld(t *testing.T) {
	e := setup(t)
	dir := write(t, e.personal(), "a", md("a", "A", "", "the body"))
	id := skillID(dir)
	refresh(t, e, `{}`)
	inOrder, _, err := e.svc.Cache(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var held *jsonx.Object
	for _, sk := range inOrder {
		if strings.Contains(string(jsonx.Marshal(sk)), "the body") {
			t.Fatalf("%s holds its text", sk.Val("name"))
		}
		if sk.Val("id") == id {
			held = sk
		}
	}
	file := filepath.Join(dir, "SKILL.md")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if got := FullContent(held); got != string(raw) {
		t.Fatalf("FullContent = %q", got)
	}
	o := routetest.Obj(t, e.reg, "GET", "/api/skills/"+id, "", 200)
	if o.Val("content") != "the body" || o.Val("fullContent") != string(raw) {
		t.Fatalf("%s", jsonx.Marshal(o))
	}
	// Gone from the disk before the list is read again: no text, no failure.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if o = routetest.Obj(t, e.reg, "GET", "/api/skills/"+id, "", 200); o.Val("content") != "" || o.Val("fullContent") != "" {
		t.Fatalf("%s", jsonx.Marshal(o))
	}
	// One that came with its text (a remote project's) keeps it.
	sk := jsonx.NewObject()
	sk.Set("fullContent", "there")
	sk.Set("path", "/nowhere")
	if got := FullContent(sk); got != "there" {
		t.Fatalf("FullContent = %q", got)
	}
}
