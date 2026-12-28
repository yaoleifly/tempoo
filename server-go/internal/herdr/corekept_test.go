package herdr

import (
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func keptLabels(t *testing.T, src *CoreSource) map[string]any {
	t.Helper()
	snap, err := src.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	for _, v := range asList(snap.Val("workspaces")) {
		out[ccStr(ccGet(v, "workspace_id"))] = v
	}
	return out
}

// Closing a workspace's last tab leaves the workspace listed, with no tabs,
// until it is closed itself (Discord: Ian); without keep_workspace it goes,
// as before.
func TestTabCloseKeepsWorkspace(t *testing.T) {
	call := func(src *CoreSource, method string, params *jsonx.Object) {
		t.Helper()
		if _, err := src.Call(method, params, 5*time.Second); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	rig := func() (*CoreSource, string) {
		dir := t.TempDir()
		h := &ccallHC{
			made:     100,
			machines: []any{obj("name", "mini", "target", "me@mini")},
			terminals: []any{
				obj("address", "t1", "state", "live", "cwd", dir),
				obj("address", "t2", "state", "live", "cwd", dir),
				obj("address", "mini/t3", "state", "live", "cwd", "/srv/app"),
			},
			doc: obj("version", 1.0, "value", obj("spaces", []any{
				obj("id", "s1", "folder", dir, "name", "one", "tabs", []any{lostTab("a", "t1")}),
				obj("id", "s2", "folder", dir, "name", "two", "tabs", []any{lostTab("b", "t2")}),
				obj("id", "s3", "folder", nil, "name", "far", "tabs", []any{lostTab("c", "mini/t3")}),
				obj("id", "s4", "folder", dir, "name", "never opened", "tabs", []any{}),
			})),
		}
		n := 0
		src := NewCoreSource(h, CoreSourceOptions{
			Home:       dir,
			AppRunning: func() bool { return false },
			Now:        func() float64 { return 1_000 },
			Hex:        func() string { n++; return string(rune('a' + n)) },
		})
		return src, dir
	}

	src, dir := rig()
	call(src, "tab.close", obj("tab_id", "hc:a", "keep_workspace", true))
	call(src, "tab.close", obj("tab_id", "hc:c", "keep_workspace", true))
	got := keptLabels(t, src)
	if len(got) != 3 {
		t.Fatalf("after closing two last tabs: %v", got)
	}
	one := got["hc:s1"]
	if ccGet(one, "label") != "one" || ccGet(one, "folder") != dir || ccGet(one, "tab_count") != 0.0 || ccGet(one, "machine") != nil {
		t.Errorf("s1: %s", js(one))
	}
	if far := got["hc:s3"]; ccGet(far, "machine") != "mini" || ccGet(far, "label") != "far" {
		t.Errorf("s3: %s", js(far))
	}
	far, cwd, isFar, _, _ := src.tabCreateTarget(mustSpace(t, src, "hc:s3"))
	if !isFar || far != "mini" || cwd != "/srv/app" {
		t.Errorf("a new tab in s3 opens on %q in %q (%v)", far, cwd, isFar)
	}

	// Another tab closing leaves the emptied ones alone.
	call(src, "tab.close", obj("tab_id", "hc:b"))
	if got := keptLabels(t, src); got["hc:s2"] != nil || got["hc:s1"] == nil || got["hc:s3"] == nil {
		t.Errorf("after closing s2's tab without keep_workspace: %v", got)
	}
	// A new tab opens in the workspace, and closing that one for good, or
	// the workspace itself, takes it off.
	call(src, "tab.create", obj("workspace_id", "hc:s1"))
	if one := keptLabels(t, src)["hc:s1"]; ccGet(one, "tab_count") != 1.0 {
		t.Fatalf("a new tab in s1: %s", js(one))
	}
	snap, _ := src.Snapshot()
	call(src, "tab.close", obj("tab_id", ccGet(asList(snap.Val("tabs"))[0], "tab_id")))
	call(src, "workspace.close", obj("workspace_id", "hc:s3"))
	if got := keptLabels(t, src); len(got) != 0 {
		t.Errorf("left: %v", got)
	}
}

// A tab only its terminal's label names (no window entry) keeps its
// workspace too.
func TestTabCloseKeepsLabeledWorkspace(t *testing.T) {
	dir := t.TempDir()
	h := &ccallHC{
		machines:  []any{},
		terminals: []any{obj("address", "t1", "state", "live", "cwd", dir, "labels", obj(SpaceLabel, "s9", TabLabel, "tb9"))},
		doc:       obj("version", 1.0, "value", obj("spaces", []any{})),
	}
	src := NewCoreSource(h, CoreSourceOptions{Home: "/home/me", AppRunning: func() bool { return false }, Now: func() float64 { return 1_000 }})
	if _, err := src.Call("tab.close", obj("tab_id", "hc:tb9", "keep_workspace", true), time.Second); err != nil {
		t.Fatal(err)
	}
	got := keptLabels(t, src)["hc:s9"]
	if got == nil || ccGet(got, "folder") != dir || ccGet(got, "tab_count") != 0.0 {
		t.Fatalf("s9: %s", js(got))
	}
}

// A workspace with no window entry and no name stays readable for Herdr.app:
// it parses name and folder as strings, so neither may be written as null.
func TestTabCloseKeepsLabeledWorkspaceNameIsAString(t *testing.T) {
	h := &ccallHC{
		machines:  []any{obj("name", "mini", "target", "me@mini")},
		terminals: []any{obj("address", "mini/t1", "state", "live", "cwd", "/srv/app", "labels", obj(SpaceLabel, "s9", TabLabel, "tb9"))},
		doc:       obj("version", 1.0, "value", obj("spaces", []any{})),
	}
	src := NewCoreSource(h, CoreSourceOptions{Home: "/home/me", AppRunning: func() bool { return false }, Now: func() float64 { return 1_000 }})
	if _, err := src.Call("tab.close", obj("tab_id", "hc:tb9", "keep_workspace", true), time.Second); err != nil {
		t.Fatal(err)
	}
	doc, err := src.Layout()
	if err != nil {
		t.Fatal(err)
	}
	sp := objOf(spacesOf(doc)[0])
	name, nameOK := val(sp, "name").(string)
	folder, folderOK := val(sp, "folder").(string)
	if !nameOK || name != "" || !folderOK || folder != "/srv/app" {
		t.Fatalf("Herdr.app cannot read this workspace: %s", js(sp))
	}
}

func mustSpace(t *testing.T, src *CoreSource, id string) *jsonx.Object {
	t.Helper()
	sp, err := src.findSpace(id)
	if err != nil {
		t.Fatal(err)
	}
	return sp
}
