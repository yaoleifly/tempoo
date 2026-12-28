package workspaces

import (
	"reflect"
	"slices"
	"testing"
	"unicode/utf16"
)

func TestWinLongPath(t *testing.T) {
	for in, want := range map[string]string{
		`\\?\UNC\wsl.localhost\Ubuntu\home\u`: `\\wsl.localhost\Ubuntu\home\u`,
		`\\?\C:\Users\u\proj`:                 `C:\Users\u\proj`,
		`C:\x`:                                `C:\x`,
		`/home/u`:                             `/home/u`,
	} {
		if got := winLongPath(in); got != want {
			t.Errorf("winLongPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPosixFolder(t *testing.T) {
	for in, want := range map[string]string{
		"/home/u/proj/": "/home/u/proj",
		" /home/u/../v": "/home/v",
		"/":             "/",
		`C:\x`:          "",
		"//server/x":    "",
		"rel/x":         "",
	} {
		if got := posixFolder(in); got != want {
			t.Errorf("posixFolder(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRemoteRowFor(t *testing.T) {
	row := func(id, host, p string, archived any) *workspace {
		return &workspace{obj: obj("id", id, "remoteHostId", host, "path", p, "archivedAt", archived)}
	}
	rows := []*workspace{
		row("local", "", "/home/u/proj", nil),
		row("wsl", "h1", "/home/u", nil),
		row("deep", "h1", "/home/u/proj", nil),
		row("old", "h2", "/srv/app", "2026-01-01"),
		row("srv", "h3", "/srv", nil),
		row("a", "h4", "/opt/x", nil),
		row("b", "h5", "/opt/x", nil),
	}
	for dir, want := range map[string]string{
		"/home/u/proj/src": "deep", // the deepest
		"/home/u/other":    "wsl",
		"/home/uu":         "", // a sibling is not inside
		"/srv/app/web":     "old",
		"/opt/x":           "", // two computers: can't tell
		"/etc":             "",
	} {
		got := ""
		if ws := remoteRowFor(dir, rows); ws != nil {
			got = ws.ID()
		}
		if got != want {
			t.Errorf("remoteRowFor(%q) = %q, want %q", dir, got, want)
		}
	}
	// A live row wins over an archived one at the same folder.
	two := []*workspace{row("gone", "h1", "/w", "2026-01-01"), row("here", "h1", "/w", nil)}
	if ws := remoteRowFor("/w", two); ws == nil || ws.ID() != "here" {
		t.Errorf("archived row won: %v", ws)
	}
}

func TestParseWslList(t *testing.T) {
	text := "  NAME              STATE           VERSION\r\n  magpie-fedora     Stopped         2\r\n* Ubuntu-24.04      Running         2\r\n  docker-desktop    Stopped         2\r\n"
	u := utf16.Encode([]rune(text))
	b := []byte{0xff, 0xfe}
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	want := []string{"Ubuntu-24.04", "magpie-fedora", "docker-desktop"}
	if got := parseWslList(b); !reflect.DeepEqual(got, want) {
		t.Errorf("utf-16 list = %q, want %q", got, want)
	}
	if got := parseWslList([]byte(text)); !reflect.DeepEqual(got, want) {
		t.Errorf("utf-8 list = %q, want %q", got, want)
	}
	if got := parseWslList(nil); len(got) != 0 {
		t.Errorf("no wsl = %q", got)
	}
}

func TestWslUNCAndGitEnv(t *testing.T) {
	dirs := wslUNCDirs("/home/u/proj", []string{"Ubuntu"})
	if !reflect.DeepEqual(dirs, []string{`\\wsl.localhost\Ubuntu\home\u\proj`, `\\wsl$\Ubuntu\home\u\proj`}) {
		t.Errorf("dirs = %q", dirs)
	}
	for _, d := range dirs {
		if !isWslUNC(d) {
			t.Errorf("%q is not read as WSL", d)
		}
	}
	if isWslUNC(`\\server\share\x`) || isWslUNC(`C:\x`) {
		t.Error("a plain share read as WSL")
	}
	if env := wslGitEnv(`C:\x`, []string{"A=1"}); !reflect.DeepEqual(env, []string{"A=1"}) {
		t.Errorf("local env = %q", env)
	}
	env := wslGitEnv(dirs[0], []string{"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=a.b"})
	for _, kv := range []string{"GIT_CONFIG_COUNT=3", "GIT_CONFIG_KEY_2=safe.directory", "GIT_CONFIG_VALUE_2=*"} {
		if !slices.Contains(env, kv) {
			t.Errorf("env %q lacks %q", env, kv)
		}
	}
}

func TestWslHostFolder(t *testing.T) {
	has := map[string]bool{`\\wsl.localhost\Debian\home\u\app`: true, `\\wsl$\Ubuntu\home\u\old`: true, `\\wsl.localhost\Ubuntu\`: true}
	isDir := func(p string) bool { return has[p] }
	distros := []string{"Ubuntu", "Debian"}
	for _, c := range []struct{ in, want string }{
		{"/home/u/app", `\\wsl.localhost\Debian\home\u\app`},
		{"/home/u/app/", `\\wsl.localhost\Debian\home\u\app`},
		{"/home/u/old", `\\wsl$\Ubuntu\home\u\old`},
		{"/", `\\wsl.localhost\Ubuntu\`},
		{"/home/u/none", ""},
		{`C:\home\u\app`, ""},
		{"//server/share", ""},
		{"~/app", ""},
	} {
		if got := wslHostFolder(c.in, distros, isDir); got != c.want {
			t.Errorf("%q: %q, want %q", c.in, got, c.want)
		}
	}
}

// The distros a folder picker lists beside the drives, without Docker
// Desktop's own (Discord: Ray).
func TestWslRoots(t *testing.T) {
	got := wslRoots([]string{"Ubuntu", "docker-desktop", "Debian", "docker-desktop-data"})
	if want := []string{`\\wsl.localhost\Ubuntu\`, `\\wsl.localhost\Debian\`}; !reflect.DeepEqual(got, want) {
		t.Fatalf("%q, want %q", got, want)
	}
	if got := wslRoots(nil); got != nil {
		t.Fatalf("no distros: %q", got)
	}
}

// A share that lost a backslash on its way here is still that share, not
// C:\wsl.localhost (alma-releases #1087: krin).
func TestWholeWslShare(t *testing.T) {
	for in, want := range map[string]string{
		`\wsl.localhost\Ubuntu\home\u\app`:  `\\wsl.localhost\Ubuntu\home\u\app`,
		`/wsl.localhost/Ubuntu/home/u/app`:  `\\wsl.localhost\Ubuntu\home\u\app`,
		`\WSL$\Ubuntu\home`:                 `\\WSL$\Ubuntu\home`,
		`\\wsl.localhost\Ubuntu\home\u\app`: `\\wsl.localhost\Ubuntu\home\u\app`,
		`//wsl.localhost/Ubuntu/home`:       `//wsl.localhost/Ubuntu/home`,
		`\wsl.localhosts\x`:                 `\wsl.localhosts\x`,
		`C:\wsl.localhost\x`:                `C:\wsl.localhost\x`,
		`/home/u/wsl.localhost/x`:           `/home/u/wsl.localhost/x`,
	} {
		if got := wholeWslShare(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}
