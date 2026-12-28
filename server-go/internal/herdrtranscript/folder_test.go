package herdrtranscript

import "testing"

func TestSameFolder(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"/home/me/app", "/home/me/app", true},
		{"/home/me/app", "/home/me/App", false},
		{`C:\work\app`, `c:\Work\app`, true},
		{`C:\work\app`, `C:/work/app/`, true},
		{`C:\work\app`, `\\?\C:\work\app`, true},
		{`\\box\share\app`, `\\?\UNC\box\share\app`, true},
		{`C:\work\app`, `C:\work\other`, false},
		{`C:\`, `c:/`, true},
		{"", `C:\work`, false},
	} {
		if got := sameFolder(c.a, c.b); got != c.want {
			t.Errorf("sameFolder(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestCodexFolder(t *testing.T) {
	for _, c := range []struct {
		cwd  string
		argv []string
		want string
	}{
		{"/home/me", []string{"codex"}, "/home/me"},
		{"/home/me", []string{"codex", "-C", "app"}, "/home/me/app"},
		{"/home/me", []string{"codex", "--cd=/srv/app"}, "/srv/app"},
		{"/home/me", []string{"codex", "--cd", "../you"}, "/home/you"},
		{"/home/me", []string{"codex", "--", "-C", "app"}, "/home/me"},
		{`C:\work`, []string{"codex.exe", "-C", `app/web`}, `C:\work\app\web`},
		{`C:\work`, []string{"codex.exe", "-C", `..`}, `C:\`},
		{`C:\work`, []string{"codex.exe", "-C", `D:\app`}, `D:\app`},
		{"", []string{"codex", "-C", "app"}, ""},
	} {
		if got := CodexFolder(c.cwd, c.argv); got != c.want {
			t.Errorf("CodexFolder(%q, %q) = %q, want %q", c.cwd, c.argv, got, c.want)
		}
	}
}
