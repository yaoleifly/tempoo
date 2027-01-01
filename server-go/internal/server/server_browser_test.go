package server

import (
	"context"
	"slices"
	"testing"

	"github.com/yetone/alma/server-go/internal/iabchrome"
	"github.com/yetone/alma/server-go/internal/iabhost"
	"github.com/yetone/alma/server-go/internal/router"
)

func TestServerBrowserOn(t *testing.T) {
	system := !iabchrome.Off(func(string) string { return "" }) // not on Windows
	for _, c := range []struct {
		name, spec string
		env        []string
		want       bool
	}{
		{"a server of its own", "", nil, system},
		{"the desktop app's server", "", []string{"ALMA_NATIVE_BUNDLE=1"}, false},
		{"turned off", "", []string{"ALMA_SERVER_BROWSER=0"}, false},
		{"the last word counts", "", []string{"ALMA_SERVER_BROWSER=0", "ALMA_SERVER_BROWSER=1"}, system},
		{"without the routes", "all,-" + iabhost.Group, nil, false},
	} {
		if got := serverBrowserOn(router.New(c.spec), c.env); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// Node reads one word only, whatever the owner wrote.
func TestServerBrowserChildEnv(t *testing.T) {
	env := []string{"A=1", "ALMA_SERVER_BROWSER=yes", "B=2"}
	if got := serverBrowserChildEnv(env, true); !slices.Equal(got, []string{"A=1", "B=2", "ALMA_SERVER_BROWSER=1"}) {
		t.Error(got)
	}
	if got := serverBrowserChildEnv(env, false); !slices.Equal(got, []string{"A=1", "B=2"}) {
		t.Error(got)
	}
	if env[1] != "ALMA_SERVER_BROWSER=yes" {
		t.Error("the caller's list was changed")
	}
}

// With no app connected the tools reach the server's own browser.
func TestBrowserHostWithoutTheApp(t *testing.T) {
	h := browserHost{iabhost.New(iabhost.Config{}), iabchrome.New(iabchrome.Config{Dir: t.TempDir(), Env: func(string) string { return "" }})}
	defer h.own.Close()
	if !h.Connected() || len(h.Targets()) != 0 {
		t.Fatal("the server's own browser is not there")
	}
	if status, _ := h.Request(context.Background(), "nonsense", nil); status != 404 { // iabchrome's answer; the hub's is another
		t.Fatal(status)
	}
}
