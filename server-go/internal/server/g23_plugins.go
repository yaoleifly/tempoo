package server

// G23: the plugin POSTs (and the theme read) of a lazy Node child that is
// idle with no plugin enabled on disk, or only dormant ones (pluginsIdle,
// g22_plugins.go; execute-command only with none: G46). Such a
// child would hold no activated plugin: no pending UI request, command,
// progress task, sign-in prompt or theme, and themeManager's current theme
// is already null. So, after each route's own body check:
//
//   - POST /api/plugins/respond, /api/plugins/progress/cancel: {success:false};
//   - POST /api/plugins/execute-command: 404 "Command not found: <id>";
//   - POST /api/plugins/statusbar/execute: {success:true} (executeCommand's
//     failure is only logged);
//   - POST /api/plugin-sign-in/prompts/:id/complete: completeCallback's
//     "already finished or timed out", :id/cancel: {ok:false};
//   - GET /api/plugin-themes/:id and POST :id/apply: 404 "Theme not found"
//     (G361: a dormant plugin's manifest theme, read from Go, applied by
//     Node);
//   - POST /api/plugin-themes/clear: the plugin_theme_cleared broadcast and
//     {success:true};
//   - POST /api/hooks/app-will-quit: {hooks:0,cancel:false}, when hooks.json
//     (hooksManager's file hooks) names no app.willQuit rule.
//
// Kill switch ALMA_NODE_GEN_LAZY_PLUGINS=1, with the reads.

import (
	"net/http"
	"path/filepath"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/plugins"
	"github.com/yetone/alma/server-go/internal/pluginspath"
	"github.com/yetone/alma/server-go/internal/router"
)

func (s *Server) registerPluginsIdleG23(r *router.Registry) {
	r.Handle(http.MethodPost, "/api/plugins/respond", g22IdleGroup, true, s.pluginsIdlePost("requestId", func(string) (int, any) {
		return http.StatusOK, g23Rec("success", false)
	}))
	r.Handle(http.MethodPost, "/api/plugins/progress/cancel", g22IdleGroup, true, s.pluginsIdlePost("progressId", func(string) (int, any) {
		return http.StatusOK, g23Rec("success", false)
	}))
	r.Handle(http.MethodPost, "/api/plugins/execute-command", g22IdleGroup, true, s.pluginsNoneIdle(s.pluginsIdlePost("commandId", func(id string) (int, any) {
		return http.StatusNotFound, g23Rec("error", "Command not found: "+id)
	})))
	r.Handle(http.MethodPost, "/api/plugins/statusbar/execute", g22IdleGroup, true, s.pluginsIdlePost("command", func(string) (int, any) {
		return http.StatusOK, g23Rec("success", true)
	}))
	r.Handle(http.MethodPost, "/api/plugin-sign-in/prompts/:id/complete", g22IdleGroup, true, s.pluginsIdlePost("", func(string) (int, any) {
		o := jsonx.NewRecord(2)
		o.Set("ok", false)
		o.Set("error", "This sign-in has already finished or timed out.")
		return http.StatusBadRequest, o
	}))
	r.Handle(http.MethodPost, "/api/plugin-sign-in/prompts/:id/cancel", g22IdleGroup, true, s.pluginsIdlePost("", func(string) (int, any) {
		return http.StatusOK, g23Rec("ok", false)
	}))
	r.Handle(http.MethodGet, "/api/plugin-themes/:id", g22IdleGroup, false, s.pluginThemeIdle(false))
	r.Handle(http.MethodPost, "/api/plugin-themes/:id/apply", g22IdleGroup, true, s.pluginThemeIdle(true))
	r.Handle(http.MethodPost, "/api/plugin-themes/clear", g22IdleGroup, true, s.pluginsIdlePost("", func(string) (int, any) {
		msg := jsonx.NewRecord(2)
		msg.Set("type", "plugin_theme_cleared")
		msg.Set("data", jsonx.NewObject())
		s.syncBroadcast("settings", []byte(jsonx.MarshalString(msg)))
		return http.StatusOK, g23Rec("success", true)
	}))
	r.Handle(http.MethodPost, "/api/hooks/app-will-quit", g22IdleGroup, true, s.appWillQuitIdle)
}

// pluginsNoneIdle defers h to Node while an enabled plugin is on disk
// (G46: a dormant plugin's command is run by the Node it wakes).
func (s *Server) pluginsNoneIdle(h router.Handler) router.Handler {
	return func(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
		dir, ok := pluginspath.Dir()
		if !ok || !plugins.ReadSet(r.Context(), s.DB(), dir).Empty() {
			return httpx.ErrDefer
		}
		return h(w, r, b, over)
	}
}

// pluginThemeIdle is GET /api/plugin-themes/:id (apply false) and POST
// :id/apply while pluginsIdle: a dormant plugin's manifest theme (G361),
// whose apply is Node's (it holds the current theme), else 404 "Theme not
// found".
func (s *Server) pluginThemeIdle(apply bool) router.Handler {
	return func(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
		if apply && surrogateEscape.Match(b) {
			return httpx.ErrDefer
		}
		themes, ok := s.dormantThemes(r.Context())
		if !ok {
			return httpx.ErrDefer
		}
		id := router.Param(r, "id")
		for _, t := range themes {
			if t.Val("id") != id {
				continue
			}
			if apply {
				return httpx.DeferBecause("plugin theme apply") // G360: the wake says why
			}
			httpx.JSON(w, r, http.StatusOK, t)
			return nil
		}
		if apply {
			if _, ok := pipBody(r, b, over); !ok {
				return httpx.ErrDefer
			}
		}
		httpx.JSON(w, r, http.StatusNotFound, g23Rec("error", "Theme not found"))
		return nil
	}
}

func g23Rec(k string, v any) *jsonx.Object {
	o := jsonx.NewRecord(1)
	o.Set(k, v)
	return o
}

// surrogateEscape: a \uD8xx–\uDFxx escape, which jsonx may not keep as
// JSON.parse does; such a body is Node's.
var surrogateEscape = lazyre.New(`\\[uU][dD][89a-fA-F]`)

// pluginsIdlePost answers with answer(<field>) while pluginsIdle; field ""
// skips the check, else a missing or empty string field is Node's 400
// "<field> is required". A body express.json would read differently is
// Node's.
func (s *Server) pluginsIdlePost(field string, answer func(string) (int, any)) router.Handler {
	return func(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
		if !s.pluginsIdle(r.Context()) || surrogateEscape.Match(b) {
			return httpx.ErrDefer
		}
		body, ok := pipBody(r, b, over)
		if !ok {
			return httpx.ErrDefer
		}
		v := ""
		if field != "" {
			v, _ = body.Val(field).(string)
			if v == "" {
				httpx.JSON(w, r, http.StatusBadRequest, g23Rec("error", field+" is required"))
				return nil
			}
		}
		status, o := answer(v)
		httpx.JSON(w, r, status, o)
		return nil
	}
}

// appWillQuitIdle is POST /api/hooks/app-will-quit with no hook to run: no
// plugin, and no app.willQuit entry in hooks.json (any such entry, or a
// file this cannot read, is Node's).
func (s *Server) appWillQuitIdle(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	if !s.pluginsIdle(r.Context()) {
		return httpx.ErrDefer
	}
	if _, ok := pipBody(r, b, over); !ok {
		return httpx.ErrDefer
	}
	home := s.nodeHome()
	if home == "" {
		return httpx.ErrDefer
	}
	if hooksWillQuit(filepath.Join(home, ".config", "alma", "hooks.json")) {
		return httpx.ErrDefer
	}
	o := jsonx.NewRecord(2)
	o.Set("hooks", 0.0)
	o.Set("cancel", false)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// hooksWillQuit: hooks.json may register an app.willQuit hook (true also
// when the file can't be read or parsed here).
func hooksWillQuit(path string) bool { return hooksHas(path, "app.willQuit") }
