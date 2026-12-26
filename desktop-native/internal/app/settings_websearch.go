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
		sgSection(c.Key("ws-engine"), p, T("settings.webSearch.searchEngine", "Search Engine"), func() {
			sCard(c, p, func() {
				ui.Column(c).Children(func() {
					sFieldLabel(c, p, T("settings.webSearch.selectEngine", "Select Search Engine"))
					opts := []selOpt{{"google", "Google"}, {"xiaohongshu", T("settings.webSearch.xiaohongshu", "Xiaohongshu (RED)")}, {"deepseek", "DeepSeek"}, {"mcp", T("settings.webSearch.mcp", "MCP server")}}
					if v, ok := s.sSelect(c, p, "webSearch-engine", engine, opts); ok {
						s.set("webSearch.engine", v)
						if v == "mcp" && s.str("webSearch.mcpServer") == "" && len(st.mcpServers) > 0 {
							s.set("webSearch.mcpServer", st.mcpServers[0])
						}
					}
					if engine == "mcp" {
						// WebSearch and WebFetch go through the chosen server's own tools (Discord: xinmm).
						a.webSearchLoadMCP(st)
						cur := s.str("webSearch.mcpServer")
						var sopts []selOpt
						for _, n := range st.mcpServers {
							sopts = append(sopts, selOpt{n, n})
						}
						if cur != "" && !slices.Contains(st.mcpServers, cur) {
							sopts = append(sopts, selOpt{cur, cur})
						}
						if len(sopts) > 0 {
							if cur == "" {
								cur = sopts[0].value
								s.set("webSearch.mcpServer", cur)
							}
							ui.Box(c).Margin(sgFieldY, 0, 0, 0).Children(func() {
								if v, ok := s.sSelect(c, p, "webSearch-mcpServer", cur, sopts); ok {
									s.set("webSearch.mcpServer", v)
								}
							})
						} else if st.mcpLoaded {
							ui.Text(c, T("settings.webSearch.mcpNone", "")).FontSize(textXs).LineHeight(lhXs).
								TextColor(p.Destructive).Margin(sgFieldY, 0, 0, 0)
						}
					}
					if engine == "xiaohongshu" {
						ui.Text(c, T("settings.webSearch.xiaohongshuWarning", "")).FontSize(textXs).LineHeight(lhXs).
							TextColor(p.Destructive).Margin(sgFieldY, 0, 0, 0)
					}
					if engine == "deepseek" {
						// Search and WebFetch go through DeepSeek's APIs with the DeepSeek provider's key (Discord: me9rez).
						sDesc(c, p, T("settings.webSearch.deepseekNote", ""), 0).Margin(sgFieldY, 0, 0, 0)
					} else if engine == "mcp" {
						sDesc(c, p, T("settings.webSearch.mcpNote", ""), 0).Margin(sgFieldY, 0, 0, 0)
					} else {
						sDesc(c, p, T("settings.webSearch.engineDescription", ""), 0).Margin(sgFieldY, 0, 0, 0)
					}
				})
			})
		})
		sgSection(c.Key("ws-google"), p, T("settings.webSearch.googleSettings", "Google Search Settings"), func() {
			sCard(c, p, func() {
				webSearchText(c, p, T("settings.webSearch.googleSettingsDesc", ""))
				ui.Row(c).Children(func() {
					if g5Button(c.Key("ws-google-open"), p, g5Btn{v: g5Outline}, T("settings.webSearch.openGoogleSettings", "Open Google Settings")).Clicked() {
						a.gwOpenWebSearchGoogle()
					}
				})
			})
		})
		sgSection(c.Key("ws-xhs"), p, T("settings.webSearch.xiaohongshuSettings", "Xiaohongshu Settings"), func() {
			sCard(c, p, func() {
				webSearchText(c, p, T("settings.webSearch.xiaohongshuSettingsDesc", ""))
				ui.Row(c).Children(func() {
					if g5Button(c.Key("ws-xhs-open"), p, g5Btn{v: g5Outline}, T("settings.webSearch.openXiaohongshuSettings", "Open Xiaohongshu Settings")).Clicked() {
						a.gwOpenWebSearchXiaohongshu()
					}
				})
				// border-t: the hairline between a card's rows, edge to edge.
				sgRuleLine(c, p).Margin(0, -sgCardPadX)
				ui.Column(c).Gap(sgFieldY).Children(func() {
					ui.Column(c).Gap(sgTextY).Children(func() {
						ui.Text(c, T("settings.webSearch.cookieManagement", "Cookie Management")).FontSize(textSm).FontWeight(500).
							LineHeight(lhSm).TextColor(p.Foreground)
						sDesc(c, p, T("settings.webSearch.cookieManagementDesc", ""), 0)
					})
					ui.Row(c).Wrap().Gap(sgInlineX).Children(func() {
						btn := func(key string, v g5Variant, icon *ui.SVG, label string) bool {
							return g5Button(c.Key(key), p, g5Btn{v: v, sm: true, icon: icon, iconGap: 4.875, disabled: st.busy}, label).Clicked() && !st.busy
						}
						if btn("ws-export", g5Outline, siWebSearchDownload, T("settings.webSearch.exportCookies", "Export")) {
							a.brCkExport(st)
						}
						if btn("ws-import", g5Outline, siWebSearchUpload, T("settings.webSearch.importCookies", "Import")) {
							a.brCkImport(st, c.ReadClipboard())
						}
						if btn("ws-clear", g5DestructiveOutline, siWebSearchTrash2, T("settings.webSearch.clearCookies", "Clear")) {
							a.brCkClear(st)
						}
					})
					if st.message != "" {
						fg := p.Foreground
						icon := (*ui.SVG)(nil)
						switch st.status {
						case webSearchSuccess:
							fg, icon = g5Green600, siWebSearchCircleCheck
							if p.Dark {
								fg = g5Green400
							}
						case webSearchError:
							fg, icon = ui.Hex("#a46f67"), siWebSearchCircleAlert
							if p.Dark {
								fg = ui.Hex("#c28e8b")
							}
						}
						ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
							if icon != nil {
								ui.Icon(c, icon).Size(13, 13).TextColor(fg).Shrink(0)
							}
							ui.Text(c, st.message).FontSize(textSm).LineHeight(lhSm).TextColor(fg)
						})
					}
				})
			})
		})
		sgSection(c.Key("ws-fetch"), p, T("settings.webSearch.webFetchBrowser", "WebFetch Browser"), func() {
			sCard(c, p, func() {
				webSearchText(c, p, T("settings.webSearch.webFetchBrowserDesc", ""))
				ui.Row(c).Gap(sgInlineX).Children(func() {
					in := g5Input(c.Key("ws-url"), p, &st.url, "https://example.com").Grow(1)
					open := in.Submitted()
					if g5Button(c.Key("ws-url-open"), p, g5Btn{v: g5Outline}, T("settings.webSearch.openWebFetchBrowser", "Open Browser")).Clicked() {
						open = true
					}
					if open {
						// window.webFetch.openBrowser(url): the sign-in window.
						a.gwOpenWebFetchBrowser(st.url)
					}
				})
			})
		})
		// Alma's own search and fetch through a proxy of their own, not
		// Settings → Network's (Discord: xinmm; server-go webSearchProxy).
		sAdvanced(c, p, "websearch", nil, func() {
			sRowOf(c.Key("ws-proxy"), p, sRowSpec{
				title: T("settings.webSearch.proxy", "Search proxy"),
				desc:  T("settings.webSearch.proxyDesc", ""),
				below: func() {
					s.netSInput(c, p, "webSearch.proxy", "http://127.0.0.1:7890", false, true)
				}})
		})
	})
}

// webSearchText is p text-sm text-muted-foreground.
func webSearchText(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Text(c, s).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
}
