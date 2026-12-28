package app

import (
	"reflect"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func TestBdPlaceItems(t *testing.T) {
	snap := herdr.Snapshot{
		Workspaces: []herdr.Workspace{{ID: "w1", Label: "alma"}, {ID: "w2", Label: "site"}, {ID: "w3", Label: "alma"}},
		Panes:      []herdr.Pane{{Cwd: "/u/code/alma"}, {Cwd: "/u/code/alma"}, {Cwd: "/u/code/site"}},
	}
	vals := func(items []tcSelItem) (out []string) {
		for _, it := range items {
			if it.header {
				out = append(out, "#"+it.label)
			} else {
				out = append(out, it.value)
			}
		}
		return out
	}
	eq := func(got, want []string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("got %q, want %q", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("got %q, want %q", got, want)
			}
		}
	}
	// A board: workspaces (deduped), then folders, busiest first.
	eq(vals(bdPlaceItems(snap, "", false, nil)), []string{"#Workspaces", "alma", "site", "#Folders", "/u/code/alma", "/u/code/site"})
	// A card starts with the board's place.
	eq(vals(bdPlaceItems(snap, "site", true, nil)), []string{"", "#Workspaces", "alma", "site", "#Folders", "/u/code/alma", "/u/code/site"})
	// A value set elsewhere stays listed in its group.
	eq(vals(bdPlaceItems(snap, "gone", false, nil)), []string{"#Workspaces", "gone", "alma", "site", "#Folders", "/u/code/alma", "/u/code/site"})
	eq(vals(bdPlaceItems(snap, "~/x", false, nil)), []string{"#Workspaces", "alma", "site", "#Folders", "~/x", "/u/code/alma", "/u/code/site"})
	// No herdr: only what is set.
	eq(vals(bdPlaceItems(herdr.Snapshot{}, "", false, nil)), nil)
	// Alma's projects follow herdr's folders, once each.
	eq(vals(bdPlaceItems(snap, "", false, []string{"/u/code/site", "/u/p"})), []string{"#Workspaces", "alma", "site", "#Folders", "/u/code/alma", "/u/code/site", "/u/p"})
	eq(vals(bdPlaceItems(herdr.Snapshot{}, "", false, []string{"/u/p"})), []string{"#Folders", "/u/p"})
}

// TestBdBoardHere: the Boards entry shows the board of the project the
// person is in, by workspace name, else by folder (Discord: Sloan).
func TestBdBoardHere(t *testing.T) {
	boards := []bdBoard{{ID: "b1", Workspace: "site"}, {ID: "b2", Cwd: "/u/code/alma/"}, {ID: "b3", Workspace: "alma", Cwd: "/u/x"}}
	for _, c := range []struct {
		h    bdHereAt
		want string
	}{
		{bdHereAt{ws: "site", cwd: "/u/code/site"}, "b1"},
		{bdHereAt{ws: "alma"}, "b3"},
		{bdHereAt{cwd: "/u/code/alma"}, "b2"},
		{bdHereAt{ws: "other", cwd: "/u/code/alma"}, "b2"},
		{bdHereAt{cwd: "/u/x"}, ""},
		{bdHereAt{}, ""},
	} {
		if got := bdBoardHere(boards, c.h); got != c.want {
			t.Errorf("bdBoardHere(%+v) = %q, want %q", c.h, got, c.want)
		}
	}
	if p := (bdHereAt{ws: "w", cwd: "/d"}).place(); p != "w" {
		t.Errorf("place = %q", p)
	}
	if p := (bdHereAt{cwd: "/d"}).place(); p != "/d" {
		t.Errorf("place = %q", p)
	}
}

// Two workspaces can share a name, and a board must keep to the one picked
// (X: @Gordo_Cheung): the value has the folder too, and the row shows it
// where the name alone would not tell.
func TestBdPlaceSameNames(t *testing.T) {
	snap := herdr.Snapshot{Workspaces: []herdr.Workspace{
		{ID: "w1", Label: "app", Folder: "/u/me/app"},
		{ID: "w2", Label: "app", Folder: "/u/work/app"},
		{ID: "w3", Label: "site", Folder: "/u/me/site"},
	}}
	var got [][2]string
	for _, it := range bdPlaceItems(snap, "site", false, nil) {
		if it.header && it.label == "Folders" {
			break
		}
		got = append(got, [2]string{it.label, it.value})
	}
	want := [][2]string{
		{"Workspaces", ""},
		{"app · /u/me/app", "app\n/u/me/app"},
		{"app · /u/work/app", "app\n/u/work/app"},
		{"site", "site\n/u/me/site"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("items = %q, want %q", got, want)
	}

	for _, c := range []struct{ place, now string }{
		{"site", "site\n/u/me/site"}, // set by name (the CLI, an older Alma)
		{"w2", "app\n/u/work/app"},
		{"app", "app"}, // which one isn't known
		{"gone", "gone"},
		{"site\n/u/old/site", "site\n/u/old/site"},
		{"/u/x", "/u/x"},
		{"", ""},
	} {
		if got := bdPlaceNow(snap, c.place); got != c.now {
			t.Errorf("bdPlaceNow(%q) = %q, want %q", c.place, got, c.now)
		}
	}
}

// What a form sends: the workspace with its folder, or a folder.
func TestBdPlaceSent(t *testing.T) {
	for _, c := range []struct {
		place string
		want  map[string]any
	}{
		{"", map[string]any{}},
		{"app", map[string]any{"workspace": "app"}},
		{"app\n/u/me/app", map[string]any{"workspace": "app", "workspaceFolder": "/u/me/app"}},
		{"/u/me/app", map[string]any{"cwd": "/u/me/app"}},
		{`C:\code\app`, map[string]any{"cwd": `C:\code\app`}},
	} {
		got := map[string]any{}
		bdPutPlace(got, c.place)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q sends %v, want %v", c.place, got, c.want)
		}
		ws, folder, cwd := bdPlace(c.place)
		if back := bdPlaceOf(ws, folder, cwd); back != c.place {
			t.Errorf("%q reads back as %q", c.place, back)
		}
	}
}

// A board of another project that has the same name isn't the board here.
func TestBdBoardHereOwnProject(t *testing.T) {
	boards := []bdBoard{
		{ID: "work", Workspace: "app", SpaceDir: "/u/work/app"},
		{ID: "mine", Workspace: "App", SpaceDir: "/u/me/app"}, // renamed since
		{ID: "site", Workspace: "site"},
	}
	for _, c := range []struct {
		h    bdHereAt
		want string
	}{
		{bdHereAt{ws: "app", dir: "/u/me/app"}, "mine"},
		{bdHereAt{ws: "app", dir: "/u/work/app/"}, "work"},
		{bdHereAt{ws: "app", dir: "/u/work/app/web"}, "work"}, // its terminals moved into a folder
		{bdHereAt{ws: "app", dir: "/u/other/app"}, ""},
		{bdHereAt{ws: "app"}, "work"}, // its folder isn't known
		{bdHereAt{ws: "site", dir: "/u/me/site"}, "site"},
	} {
		if got := bdBoardHere(boards, c.h); got != c.want {
			t.Errorf("bdBoardHere(%+v) = %q, want %q", c.h, got, c.want)
		}
	}
	// The dock's own pick is asked the same.
	at := bdHereAt{ws: "app", dir: "/u/me/app"}
	if got := bdDockPick(boards, "work", at); got != "mine" {
		t.Errorf("the dock keeps %q, another project's board", got)
	}
	if got := bdDockPick(boards, "site", at); got != "site" {
		t.Errorf("the dock dropped a board that was picked by hand: %q", got)
	}
}
