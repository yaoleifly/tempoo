package herdr

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// treeText is a tree as text: folders end in "/", what is in them stands in.
func treeText(f *TreeFolder) string {
	var b strings.Builder
	var walk func(f *TreeFolder, in string)
	walk = func(f *TreeFolder, in string) {
		for _, k := range f.Folders {
			fmt.Fprintf(&b, "%s[%s]", in, k.Name)
			if k.Space != "" {
				fmt.Fprintf(&b, " @%s", k.Space)
			}
			fmt.Fprintf(&b, " %d\n", k.Count)
			walk(k, in+"  ")
		}
		for _, r := range f.Rows {
			b.WriteString(in + r + "\n")
		}
	}
	walk(f, "")
	return b.String()
}

// The same cases are in the phones' tests (FolderTreeTests.swift,
// FolderTreeTest.kt).
func TestFolderTree(t *testing.T) {
	for _, c := range []struct {
		name   string
		rows   []TreeRow
		spaces []TreeSpace
		byName bool
		want   string
	}{
		{name: "folders beside conversations, from where they part",
			rows: []TreeRow{
				{ID: "a", Dir: "/Users/me/code/app"},
				{ID: "b", Dir: "/Users/me/code/app/server"},
				{ID: "c", Dir: "/Users/me/code/site/"},
				{ID: "d", Dir: "/Users/me/code"},
			},
			spaces: []TreeSpace{{ID: "w1", Dir: "/Users/me/code/app"}, {ID: "w2", Dir: "/Users/me/code/site"}},
			// Everything is in ~/code, but one conversation is right in it.
			want: "[code] 4\n  [app] @w1 2\n    [server] 1\n      b\n    a\n  [site] @w2 1\n    c\n  d\n"},
		{name: "a shared way down is left out",
			rows: []TreeRow{{ID: "a", Dir: "/home/me/code/app"}, {ID: "b", Dir: "/home/me/code/site"}},
			want: "[app] 1\n  a\n[site] 1\n  b\n"},
		{name: "home is the top",
			rows: []TreeRow{{ID: "a", Dir: "/Users/me"}, {ID: "b", Dir: "/Users/me/code/app"}},
			want: "[code/app] 1\n  b\na\n"},
		{name: "folders outside home are named whole",
			rows: []TreeRow{{ID: "a", Dir: "/Users/me/code/app"}, {ID: "b", Dir: "/opt/tools/x"}, {ID: "c", Dir: "/Users/me/code/site"}},
			want: "[~/code] 2\n  [app] 1\n    a\n  [site] 1\n    c\n[/opt/tools/x] 1\n  b\n"},
		{name: "one folder keeps its name",
			rows: []TreeRow{{ID: "a", Dir: "/Users/me/code/app"}, {ID: "b", Dir: "/Users/me/code/app"}},
			want: "[app] 2\n  a\n  b\n"},
		{name: "by name",
			rows:   []TreeRow{{ID: "a", Dir: "/x/Zed"}, {ID: "b", Dir: "/x/alma"}},
			byName: true, want: "[alma] 1\n  b\n[Zed] 1\n  a\n"},
		{name: "a workspace with nothing in it stays",
			rows:   []TreeRow{{ID: "a", Dir: "/x/app"}},
			spaces: []TreeSpace{{ID: "w1", Dir: "/x/app"}, {ID: "w2", Dir: "/x/new", Empty: true}, {ID: "w3", Dir: "/x/gone"}},
			want:   "[app] @w1 1\n  a\n[new] @w2 0\n"},
		{name: "windows, whatever its slashes and capitals",
			rows: []TreeRow{{ID: "a", Dir: `C:\Users\Me\Code\App`}, {ID: "b", Dir: `c:/users/me/code/site`}, {ID: "c", Dir: `D:\work`}},
			want: "[~\\Code] 2\n  [App] 1\n    a\n  [site] 1\n    b\n[D:\\work] 1\n  c\n"},
		{name: "another machine is a row of its own",
			rows: []TreeRow{{ID: "r", Dir: "/home/me/app", Machine: "wsl-ubuntu"}, {ID: "a", Dir: "/x/app"}, {ID: "s", Machine: "wsl-ubuntu"}},
			want: "[app] 1\n  a\n[wsl-ubuntu] 2\n  [app] 1\n    r\n  s\n"},
		{name: "no folder known", rows: []TreeRow{{ID: "a"}, {ID: "b", Dir: "somewhere"}}, want: "a\nb\n"},
		{name: "nothing", want: ""},
	} {
		if got := treeText(FolderTree(c.rows, c.spaces, c.byName)); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", c.name, got, c.want)
		}
	}
}

func TestFolderTreeAround(t *testing.T) {
	f := FolderTree([]TreeRow{{ID: "a", Dir: "/x/app/server"}, {ID: "b", Dir: "/x/app"}, {ID: "c", Dir: "/x/site"}, {ID: "d"}}, nil, false)
	if got, want := f.Around("a"), []string{"|/x/app", "|/x/app/server"}; !slices.Equal(got, want) {
		t.Errorf("around a: %q, want %q", got, want)
	}
	if got := f.Around("d"); got == nil || len(got) != 0 {
		t.Errorf("around a conversation at the top: %q", got)
	}
	if got := f.Around("x"); got != nil {
		t.Errorf("around one that isn't there: %q", got)
	}
}
