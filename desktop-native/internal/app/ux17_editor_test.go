package app

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// ⌘O opens the chat's workspace in the chosen editor, the first found
// until one is chosen, and says why when there is nothing to open.
func TestUx17OpenEditor(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	t.Setenv("ALMA_DATA_DIR", t.TempDir())
	od, or := edDetect, edRun
	t.Cleanup(func() { edDetect, edRun = od, or })
	edDetect = func() []edApp { return []edApp{edApps[1], edApps[2]} } // VS Code, Zed
	var ran []string
	edRun = func(name string, args ...string) error {
		ran = append(ran, name+" "+strings.Join(args, " "))
		return nil
	}

	a, _ := liveApp()
	a.cmpInit()
	tt := ui.NewTester(a.View, 1100, 760)
	frames := func() {
		for i := 0; i < 3; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	tt.Key(ui.Cmd, ui.KeyO)
	frames()
	if len(ran) != 0 {
		t.Fatalf("opened %q with no workspace", ran)
	}

	dir := t.TempDir()
	a.cmpWs().list = []api.CmpWorkspace{{ID: "w1", Path: dir, Name: "proj"}}
	w1 := "w1"
	a.states["t1"].data.Thread.WorkspaceID = &w1
	tt.Key(ui.Cmd, ui.KeyO)
	frames()
	if len(ran) != 1 || !strings.Contains(ran[0], dir) {
		t.Fatalf("⌘O ran %q", ran)
	}
	if runtime.GOOS == "darwin" && !strings.Contains(ran[0], "Visual Studio Code") {
		t.Fatalf("not the first editor found: %q", ran[0])
	}
	if id, _ := a.edFavorite(); id != "vscode" {
		t.Fatalf("favorite = %q", id)
	}

	// The code icon beside the title's workspace opens it the same way.
	a.threads[0].WorkspaceID = &w1
	a.cv.ws = map[string]*cvWorkspace{"w1": {loaded: true, w: &api.CVWorkspace{ID: "w1", Name: "proj", Path: dir}}}
	frames()
	tip := "Open in VS Code"
	if runtime.GOOS == "darwin" {
		tip += "  ⌘O"
	} else {
		tip += "  Ctrl+O"
	}
	if err := tt.Click(tip); err != nil {
		t.Fatalf("no editor icon: %v; %q", err, tt.Texts())
	}
	frames()
	if len(ran) != 2 || !strings.Contains(ran[1], dir) {
		t.Fatalf("the icon ran %q", ran)
	}
	// Right-click picks another editor and makes it the favorite.
	_ = tt.RightClick(tip)
	tt.Frame()
	if got := tt.Menu(); !slices.Equal(got, []string{"VS Code", "Zed", edFilesName(), "Choose app…"}) {
		t.Fatalf("Open in menu: %q", got)
	}
	if err := tt.ChooseMenuItem("Zed"); err != nil {
		t.Fatal(err)
	}
	frames()
	if len(ran) != 3 || !strings.Contains(ran[2], dir) {
		t.Fatalf("the menu ran %q", ran)
	}
	if id, _ := a.edFavorite(); id != "zed" {
		t.Fatalf("chosen = %q", id)
	}
	artPrefSet(edPref, "sublime") // gone from this computer
	if id, _ := a.edFavorite(); id != "vscode" {
		t.Fatalf("missing editor: %q", id)
	}
	if opts := edOptions(); len(opts) != 4 || opts[2].value != edFiles || opts[3].value != edChoose {
		t.Fatalf("options = %v", opts)
	}

	remote := "h1"
	a.cmpWs().list[0].RemoteHostID = &remote
	ran = nil
	a.ux17OpenEditor()
	if len(ran) != 0 {
		t.Fatalf("opened a remote workspace: %q", ran)
	}
}
