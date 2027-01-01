package server

import (
	"context"
	"log"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/iabchrome"
	"github.com/yetone/alma/server-go/internal/iabhost"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/turns"
)

// serverBrowserOn: this is a server of its own, not the one the desktop app
// starts (whose browser is the app's), and it may run a Chromium for its
// agents. ALMA_SERVER_BROWSER=0 turns that off.
func serverBrowserOn(r *router.Registry, childEnv []string) bool {
	get := func(k string) string {
		v := ""
		for _, kv := range childEnv {
			if w, ok := strings.CutPrefix(kv, k+"="); ok {
				v = w // the last one wins, as in exec
			}
		}
		return v
	}
	return r.Enabled(iabhost.Group) && get("ALMA_NATIVE_BUNDLE") != "1" && !iabchrome.Off(get)
}

// serverBrowserChildEnv tells Node, and through it the turns, that the
// Browser* tools have a browser here.
func serverBrowserChildEnv(env []string, on bool) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, iabchrome.EnvOn+"=") {
			out = append(out, kv)
		}
	}
	if on {
		out = append(out, iabchrome.EnvOn+"=1")
	}
	return out
}

// newServerBrowser makes the server's own browser; it starts with the first
// page an agent opens. nil: none here.
func (s *Server) newServerBrowser(dataDir string) *iabchrome.Browser {
	if !s.nodeEnvOn(iabchrome.EnvOn) || dataDir == "" {
		return nil
	}
	return iabchrome.New(iabchrome.Config{
		Dir:    filepath.Join(dataDir, "server-browser"),
		Env:    s.nodeGetenv,
		Engine: iabhost.PageEngine(),
		Proxy: func(ctx context.Context) (string, string) {
			p := providers.ChildProxyURL(ctx, s.DB, s.systemProxy, "https://www.google.com/")
			if p == "" {
				return "", ""
			}
			return p, providers.ChildNoProxy(ctx, s.DB)
		},
		Logf: log.Printf,
	})
}

func (s *Server) serverBrowserClose() {
	if s.browser != nil {
		s.browser.Close()
	}
}

// browserHost is where the Browser* tools go: the desktop app's browser
// while an app is connected, else the server's own.
type browserHost struct {
	app *iabhost.Hub
	own *iabchrome.Browser
}

func (h browserHost) Connected() bool { return true }

func (h browserHost) Targets() []any {
	if h.app.Connected() {
		return h.app.Targets()
	}
	return h.own.Targets()
}

func (h browserHost) Request(ctx context.Context, op string, body any) (int, any) {
	if h.app.Connected() {
		return h.app.Request(ctx, op, body)
	}
	return h.own.Request(ctx, op, body)
}

func (s *Server) turnBrowser() turns.IABHost {
	switch {
	case s.Iab == nil:
		return nil
	case s.browser == nil:
		return s.Iab
	}
	return browserHost{s.Iab, s.browser}
}
