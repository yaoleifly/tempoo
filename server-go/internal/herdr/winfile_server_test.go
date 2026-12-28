package herdr

import (
	"io/fs"
	"net/http"
	"testing"
)

// A picture on a computer none of the agents' places is on is refused
// before anything there is looked at.
func TestWinImageLeavesOtherServersAlone(t *testing.T) {
	var looked []string
	d := winFileDeps{
		home: `C:\Users\t`, cwd: `C:\srv`, uploads: `C:\data\herdr\uploads`,
		getenv: func(string) string { return `C:\Temp` },
		lstat: func(p string) (fs.FileInfo, error) {
			looked = append(looked, p)
			return nil, fs.ErrNotExist
		},
		eval: func(p string) (string, error) {
			looked = append(looked, p)
			return p, nil
		},
	}
	for _, p := range []string{`\\evil\share\a.png`, `//evil/share/a.png`, `\/evil\share\a.png`} {
		if a := winImage(p, d); a.status != http.StatusNotFound {
			t.Errorf("%s: %+v", p, a)
		}
	}
	if len(looked) != 0 {
		t.Fatalf("looked at %q", looked)
	}
	d.home = `\\NAS\homes\t` // a home folder on the company's server
	if winImage(`\\nas\homes\t\a.png`, d); len(looked) == 0 {
		t.Error("a picture in the user's own home was refused unseen")
	}
	looked = nil
	winImage(`\\wsl.localhost\Ubuntu\tmp\a.png`, d)
	if len(looked) == 0 {
		t.Error("this computer's Linux was refused unseen")
	}
}
