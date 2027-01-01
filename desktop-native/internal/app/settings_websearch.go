package app

import (
	"slices"
	"sort"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// WebSearchSettings.tsx: the engine Select (Google / Xiaohongshu), the
// Google and Xiaohongshu settings cards with Xiaohongshu's cookie
// export/import/clear, and the WebFetch browser launcher.
//
// The debug windows are gw_web.go's; the cookie buttons are
// br_cookies.go's (native sessions plus the server's tool cookie jar).

func init() {
	settingsPages["websearch"] = (*App).settingsWebSearch
	settingsDefaults["webSearch.engine"] = "google"
}

type webSearchStatus int

const (
	webSearchIdle webSearchStatus = iota
	webSearchSuccess
	webSearchError
)

type webSearchState struct {
	url       string
	urlInit   bool
	status    webSearchStatus
	message   string
	statusGen int
	busy      bool // a cookie action is running (cookieStatus === 'loading')

	// The connected MCP servers that have a web search tool, for the
	// MCP server engine (Discord: xinmm).
	mcpServers []string
	mcpLoading bool
	mcpLoaded  bool
}

// wsSearchToolRe and wsPlainSearchRe are mcpWeb.ts's pickSearchTool: a
// server qualifies with web_search, or a plain search tool; a memory
// search never does.
var (
	wsSearchToolRe  = lazyre.New(`(?i)web[_-]?search`)
	wsPlainSearchRe = lazyre.New(`(?i)^(search|google_search|bing_search|search_web)$`)
	wsMemoryRe      = lazyre.New(`(?i)memor`)
)

// wsSearchServers lists, by name, the servers whose tools include a search tool.
func wsSearchServers(tools []api.CmpMCPTool) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range tools {
		if seen[t.ServerName] || wsMemoryRe.MatchString(t.Name) {
			continue
		}
		if wsSearchToolRe.MatchString(t.Name) || wsPlainSearchRe.MatchString(t.Name) {
			seen[t.ServerName] = true
			out = append(out, t.ServerName)
		}
	}
	sort.Strings(out)
	return out
}

// webSearchLoadMCP fetches the servers once per settings window.
func (a *App) webSearchLoadMCP(st *webSearchState) {
	if st.mcpLoaded || st.mcpLoading || a.client == nil {
		return
	}
	st.mcpLoading = true
	cl := a.client
	go func() {
		tools, err := cl.CmpMCPTools(a.ctx)
		a.update(func() {
			st.mcpLoading, st.mcpLoaded = false, true
			if err == nil {
				st.mcpServers = wsSearchServers(tools)
			}
		})
	}()
}

// webSearchShow is showStatus: the message clears after 3s.
func (a *App) webSearchShow(st *webSearchState, status webSearchStatus, msg string) {
	st.status, st.message = status, msg
	st.statusGen++
	gen := st.statusGen
	time.AfterFunc(3*time.Second, func() {
		a.update(func() {
			if st.statusGen == gen {
				st.status, st.message = webSearchIdle, ""
			}
		})
	})
}

func (a *App) settingsWebSearch(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[webSearchState](s, "websearch")
	if !st.urlInit {
		st.url, st.urlInit = "https://", true
	}
	T := i18n.T
	engine := s.str("webSearch.engine")
	if engine == "" {
		engine = "google"
	}
	sgStack(c, func() {
		sGroup(c.Key("ws-engine"), p, "", func() {
			a.webSearchEngineRows(c, p, st, engine)
			if engine != "xiaohongshu" { // the others fall back to Google
				sRow(c.Key("ws-google"), p, T("settings.webSearch.googleSettings", "Google settings"), T("settings.webSearch.googleSettingsDesc", ""), func() {
					if sButton(c.Key("ws-google-open"), p, btnOutlineSm, T("settings.webSearch.openGoogleSettings", "Open…"), false).Clicked() {
						a.gwOpenWebSearchGoogle()
					}
				})
			}
		})
		// Sites whose pages need an account: a browser window to sign in
		// with, whose cookies the tools then use.
		sGroup(c.Key("ws-signin"), p, T("settings.webSearch.signIn", "Sign in to sites"), func() {
			sRow(c.Key("ws-xhs"), p, T("settings.webSearch.xiaohongshu", "Xiaohongshu (RED)"), "", func() {
				if sButton(c.Key("ws-xhs-open"), p, btnOutlineSm, T("settings.webSearch.openXiaohongshuSettings", "Sign in…"), false).Clicked() {
					a.gwOpenWebSearchXiaohongshu()
				}
			})
			sRow(c.Key("ws-fetch"), p, T("settings.webSearch.webFetchBrowser", "Another site"), T("settings.webSearch.webFetchBrowserDesc", ""), func() {
				open := g2Input(c.Key("ws-url"), p, &st.url, "https://example.com", 0).Width(sTextW).Submitted()
				if sButton(c.Key("ws-url-open"), p, btnOutlineSm, T("settings.webSearch.openWebFetchBrowser", "Sign in…"), false).Clicked() || open {
					// window.webFetch.openBrowser(url): the sign-in window.
					a.gwOpenWebFetchBrowser(st.url)
				}
			})
		})
		sAdvanced(c, p, "websearch", nil, func() {
			a.webSearchCookieRow(c, p, st)
			// Alma's own search and fetch through a proxy of their own, not
			// Settings → Network's (Discord: xinmm; server-go webSearchProxy).
			sRowOf(c.Key("ws-proxy"), p, sRowSpec{
				title: T("settings.webSearch.proxy", "Search proxy"),
				desc:  T("settings.webSearch.proxyDesc", ""),
				control: func() {
					ui.Column(c).Width(sTextW).Children(func() {
						s.netSInput(c, p, "webSearch.proxy", "http://127.0.0.1:7890", false, true)
					})
				}})
		})
	})
}

// webSearchEngineRows is the engine, and the MCP server it means.
func (a *App) webSearchEngineRows(c *ui.Context, p *theme.Palette, st *webSearchState, engine string) {
	s, T := &a.sw, i18n.T
	row := sRowSpec{title: T("settings.webSearch.searchEngine", "Search engine")}
	switch engine {
	case "xiaohongshu":
		row.alert = T("settings.webSearch.xiaohongshuWarning", "")
	case "deepseek":
		// Search and WebFetch go through DeepSeek's APIs with the DeepSeek provider's key (Discord: me9rez).
		row.desc = T("settings.webSearch.deepseekNote", "")
	case "mcp":
		row.desc = T("settings.webSearch.mcpNote", "")
	}
	row.control = func() {
		opts := []selOpt{{"google", "Google"}, {"xiaohongshu", T("settings.webSearch.xiaohongshu", "Xiaohongshu (RED)")}, {"deepseek", "DeepSeek"}, {"mcp", T("settings.webSearch.mcp", "MCP server")}}
		if v, ok := s.rowSelect(c, p, "webSearch-engine", engine, opts); ok {
			s.set("webSearch.engine", v)
			if v == "mcp" && s.str("webSearch.mcpServer") == "" && len(st.mcpServers) > 0 {
				s.set("webSearch.mcpServer", st.mcpServers[0])
			}
		}
	}
	sRowOf(c, p, row)
	if engine != "mcp" {
		return
	}
	// WebSearch and WebFetch go through the chosen server's own tools (Discord: xinmm).
	a.webSearchLoadMCP(st)
	cur := s.str("webSearch.mcpServer")
	var opts []selOpt
	for _, n := range st.mcpServers {
		opts = append(opts, selOpt{n, n})
	}
	if cur != "" && !slices.Contains(st.mcpServers, cur) {
		opts = append(opts, selOpt{cur, cur})
	}
	server := sRowSpec{title: T("settings.webSearch.mcp", "MCP server")}
	if len(opts) > 0 {
		if cur == "" {
			cur = opts[0].value
			s.set("webSearch.mcpServer", cur)
		}
		server.control = func() {
			if v, ok := s.rowSelect(c, p, "webSearch-mcpServer", cur, opts); ok {
				s.set("webSearch.mcpServer", v)
			}
		}
	} else if st.mcpLoaded {
		server.alert = T("settings.webSearch.mcpNone", "")
		server.control = func() {
			if sButton(c.Key("ws-mcp-add"), p, btnOutlineSm, T("settings.webSearch.mcpOpen", "Open MCP servers"), false).Clicked() {
				a.openSettingsTab("mcp", "")
			}
		}
	}
	sRowOf(c.Key("ws-mcp"), p, server)
}

// webSearchCookieRow carries Xiaohongshu's cookies through the clipboard.
func (a *App) webSearchCookieRow(c *ui.Context, p *theme.Palette, st *webSearchState) {
	T := i18n.T
	row := sRowSpec{
		title: T("settings.webSearch.cookieManagement", "Xiaohongshu cookies"),
		desc:  T("settings.webSearch.cookieManagementDesc", ""),
	}
	if st.message != "" {
		if row.desc = st.message; st.status == webSearchError {
			row.desc, row.alert = "", st.message
		}
	}
	row.control = func() {
		if sButton(c.Key("ws-export"), p, btnOutlineSm, T("settings.webSearch.exportCookies", "Export"), st.busy).Clicked() && !st.busy {
			a.brCkExport(st)
		}
		if sButton(c.Key("ws-import"), p, btnOutlineSm, T("settings.webSearch.importCookies", "Import"), st.busy).Clicked() && !st.busy {
			a.brCkImport(st, c.ReadClipboard())
		}
		if sButton(c.Key("ws-clear"), p, btnDanger, T("settings.webSearch.clearCookies", "Clear"), st.busy).Clicked() && !st.busy {
			a.brCkClear(st)
		}
	}
	sRowOf(c.Key("ws-cookies"), p, row)
}
