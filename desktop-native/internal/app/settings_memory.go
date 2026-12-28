package app

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// MemorySettings.tsx: the memory switches, retrieval knobs, the sleep
// card (settings_memory_sleep.go), the memory tool model, the embedding
// model with its rebuild / local-download panels, statistics, add,
// search, and the paginated memory list.

func init() {
	settingsPages["memory"] = (*App).settingsMemory
	// DEFAULT_SETTINGS.memory in settingsApiService.ts, plus ?? true.
	for k, v := range map[string]any{"memory.enabled": true, "memory.autoSummarize": true, "memory.autoRetrieve": true,
		"memory.maxRetrievedMemories": float64(5), "memory.similarityThreshold": 0.1, "memory.queryRewriting": true,
		"memory.activityInChats": true} {
		if _, ok := settingsDefaults[k]; !ok {
			settingsDefaults[k] = v
		}
	}
}

const (
	memPageSize    = 20
	memAutoHide    = 3 * time.Second
	memArchivePage = 25
)

type memState struct {
	memories   []api.Memory
	total      int
	page       int
	from       string // the list's filter: "", api.MemoryFromActivity or api.MemoryFromOther
	fromMCP    bool   // from was set by an MCP server being the source
	stats      *api.MemoryStats
	loaded     bool // !initialLoading
	refreshing bool
	threads    map[string]string
	listSeq    int
	fetchedOn  bool

	search    string
	results   []api.Memory
	rewritten string
	searching bool
	searchErr string

	newContent string
	adding     bool
	addErr     string

	editID, editText string

	rebuild         api.MemoryRebuildProgress
	rebuildDoneAt   time.Time
	needsRebuild    bool
	startingRebuild bool
	download        *api.MemoryEmbedProgress
	downloadDoneAt  time.Time

	embedDlg     bool
	embedPending string
	embedPres    presence
	clearDlg     bool
	clearPres    presence

	sock *api.Socket

	tool  modelPick
	embed memEmbed
	sl    memSleep

	// The connected MCP servers with a memory search tool, for Memory
	// source → MCP server (Discord: xinmm).
	mcpServers []string
	mcpLoading bool
	mcpLoaded  bool
}

// memSearchToolRe is mcpMemory.ts's pickMemorySearchTool.
var memSearchToolRe = lazyre.New(`(?i)memor(y|ies)[_-]?search|search[_-]?memor|^(recall|recall_memories|retrieve_memories)$`)

// memMCPServers lists, by name, the servers whose tools include a memory search.
func memMCPServers(tools []api.CmpMCPTool) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range tools {
		if !seen[t.ServerName] && memSearchToolRe.MatchString(t.Name) {
			seen[t.ServerName] = true
			out = append(out, t.ServerName)
		}
	}
	sort.Strings(out)
	return out
}

// memLoadMCP fetches the servers once per page mount.
func (a *App) memLoadMCP(st *memState) {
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
				st.mcpServers = memMCPServers(tools)
			}
		})
	}()
}

// memSourceRows is Memory source: Alma's own memory, or an MCP server's.
func (a *App) memSourceRows(c *ui.Context, p *theme.Palette, s *settingsWindow, st *memState) {
	T := i18n.T
	src := s.str("memory.source")
	if src != "mcp" {
		src = "builtin"
	}
	ui.Column(c.Key("mem-source")).Children(func() {
		sFieldLabel(c, p, T("settings.memory.source", "Memory Source"))
		opts := []selOpt{{"builtin", T("settings.memory.sourceBuiltin", "Alma")}, {"mcp", T("settings.memory.sourceMcp", "MCP server")}}
		if v, ok := s.sSelect(c, p, "memory-source", src, opts); ok {
			s.set("memory.source", v)
			if v == "mcp" && s.str("memory.mcpServer") == "" && len(st.mcpServers) > 0 {
				s.set("memory.mcpServer", st.mcpServers[0])
			}
		}
		if src != "mcp" {
			return
		}
		a.memLoadMCP(st)
		cur := s.str("memory.mcpServer")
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
				s.set("memory.mcpServer", cur)
			}
			ui.Box(c).Margin(sgFieldY, 0, 0, 0).Children(func() {
				if v, ok := s.sSelect(c, p, "memory-mcpServer", cur, sopts); ok {
					s.set("memory.mcpServer", v)
				}
			})
		} else if st.mcpLoaded {
			ui.Text(c, T("settings.memory.sourceMcpNone", "")).FontSize(textXs).LineHeight(lhXs).
				TextColor(p.Destructive).Margin(sgFieldY, 0, 0, 0)
		}
		sDesc(c, p, T("settings.memory.sourceMcpNote", ""), 0).Margin(sgFieldY, 0, 0, 0)
	})
}

// memWS is the /ws/memory socket both components open; one here.
func (a *App) memConnect(st *memState) {
	if st.sock != nil {
		st.sock.Close()
		st.sock = nil
	}
	if a.client == nil {
		return
	}
	sock := &api.Socket{URL: a.client.WSURL("/ws/memory")}
	sock.OnEvent = func(ev api.Event) { a.update(func() { a.memEvent(st, ev) }) }
	st.sock = sock
	go sock.Run(a.ctx)
}

func (a *App) memEvent(st *memState, ev api.Event) {
	switch ev.Type {
	case "memory-rebuild-progress":
		var d api.MemoryRebuildProgress
		if json.Unmarshal(ev.Data, &d) != nil {
			return
		}
		st.rebuild = d
		if d.Status == "completed" {
			st.needsRebuild = false
			st.rebuildDoneAt = time.Now()
		}
	case "local-embedding-progress":
		var d api.MemoryEmbedProgress
		if json.Unmarshal(ev.Data, &d) != nil {
			return
		}
		st.download = &d
		if d.Status == "ready" || d.Status == "error" {
			st.downloadDoneAt = time.Now()
		}
	default:
		a.memSleepEvent(st, ev)
	}
}

// memErr is error.message as the renderer shows it.
func memErr(err error) string { return err.Error() }

func (a *App) memFetchList(st *memState, refresh bool, page int) {
	client := a.client
	if client == nil {
		return
	}
	if refresh {
		st.refreshing = true
	}
	st.listSeq++
	seq, from := st.listSeq, st.from
	go func() {
		items, total, err := client.MemoryList(a.ctx, from, memPageSize, page*memPageSize)
		var names map[string]string
		if err == nil {
			// Fetch only the threads referenced by the loaded memories.
			seen := map[string]bool{}
			var ids []string
			for _, m := range items {
				if m.ThreadID != "" && !seen[m.ThreadID] {
					seen[m.ThreadID] = true
					ids = append(ids, m.ThreadID)
				}
			}
			names = map[string]string{}
			if len(ids) > 0 {
				if ts, terr := client.MemoryThreads(a.ctx, ids); terr == nil {
					for _, t := range ts {
						names[t.ID] = t.Title
					}
				}
			}
		} else {
			log.Printf("Failed to fetch memories: %v", err)
		}
		a.update(func() {
			st.refreshing = false
			st.loaded = true
			if err != nil || seq != st.listSeq {
				return
			}
			st.memories, st.total, st.threads = items, total, names
		})
	}()
}

func (a *App) memFetchStats(st *memState) {
	client := a.client
	if client == nil {
		return
	}
	go func() {
		s, err := client.MemoryStats(a.ctx)
		a.update(func() {
			if err == nil {
				st.stats = s
				a.memExtract = s.Extraction
				if s.Activity == 0 && st.from != "" {
					// The filter goes with the last of them.
					a.memSetFrom(st, "")
				}
			}
		})
	}()
}

// memSetFrom filters the list by where the memories came from.
func (a *App) memSetFrom(st *memState, from string) {
	st.from, st.page = from, 0
	a.memFetchList(st, false, 0)
}

// memHasActivity reports memories from screen activity: only then is there
// anything to tell apart.
func (st *memState) memHasActivity() bool { return st.stats != nil && st.stats.Activity > 0 }

// memRefresh is fetchMemories() + fetchStats() at the current page.
func (a *App) memRefresh(st *memState) {
	a.memFetchList(st, false, st.page)
	a.memFetchStats(st)
}

func (a *App) memSearch(st *memState) {
	q := st.search
	if a.client == nil || strings.TrimSpace(q) == "" {
		return
	}
	st.searching, st.searchErr, st.results, st.rewritten = true, "", nil, ""
	client := a.client
	go func() {
		res, rewritten, fail, err := client.MemorySearch(a.ctx, q)
		a.update(func() {
			st.searching = false
			switch {
			case err != nil:
				st.searchErr = memErr(err)
			case fail != "":
				st.searchErr = fail
			default:
				st.results, st.rewritten = res, rewritten
				a.gb1Track("memory_searched", map[string]any{"results_count": len(res)}) // gb1_analytics.go
			}
		})
	}()
}

func (a *App) memAdd(st *memState) {
	content := st.newContent
	if a.client == nil || strings.TrimSpace(content) == "" {
		return
	}
	st.adding, st.addErr = true, ""
	client := a.client
	go func() {
		fail, err := client.MemoryAdd(a.ctx, content)
		a.update(func() {
			st.adding = false
			switch {
			case err != nil:
				st.addErr = memErr(err)
			case fail != "":
				st.addErr = fail
			default:
				a.gb1Track("memory_added", map[string]any{"source": "manual"}) // gb1_analytics.go
				st.newContent = ""
				a.memRefresh(st)
			}
		})
	}()
}

func (a *App) memUpdate(st *memState, id string) {
	text := st.editText
	if a.client == nil || strings.TrimSpace(text) == "" {
		return
	}
	client := a.client
	go func() {
		err := client.MemoryUpdate(a.ctx, id, text)
		a.update(func() {
			if err != nil {
				log.Printf("Failed to update memory: %v", err)
				return
			}
			st.editID, st.editText = "", ""
			a.memFetchList(st, false, st.page)
		})
	}()
}

// memSetDurability moves a memory between Permanent and Temporary — the
// category the extractor guessed is not always the one the user means.
func (a *App) memSetDurability(st *memState, id, durability string) {
	client := a.client
	if client == nil {
		return
	}
	go func() {
		err := client.MemoryUpdateDurability(a.ctx, id, durability)
		a.update(func() {
			if err != nil {
				log.Printf("Failed to update memory: %v", err)
				a.showError(i18n.T("settings.memory.updateFailed", "Couldn't update the memory"))
				return
			}
			a.memFetchList(st, false, st.page)
		})
	}()
}

func (a *App) memDelete(st *memState, id string) {
	client := a.client
	if client == nil {
		return
	}
	go func() {
		err := client.MemoryDelete(a.ctx, id)
		a.update(func() {
			if err != nil {
				log.Printf("Failed to delete memory: %v", err)
				return
			}
			a.memRefresh(st)
		})
	}()
}

func (a *App) memClearAll(st *memState) {
	client := a.client
	if client == nil {
		return
	}
	from := st.from
	if a.sw.str("memory.source") == "mcp" {
		// The only ones the page shows then: never the hidden rest.
		from = api.MemoryFromActivity
	}
	go func() {
		err := client.MemoryClear(a.ctx, from)
		a.update(func() {
			if err != nil {
				log.Printf("Failed to clear memories: %v", err)
				a.showError(i18n.T("settings.memory.clearFailed", "Couldn't clear the memories"))
				return
			}
			st.page = 0
			a.memRefresh(st)
		})
	}()
}

func (a *App) memRebuild(st *memState) {
	a.gb1Track("memory_embedding_rebuild_clicked", nil) // gb1_analytics.go
	client := a.client
	if client == nil {
		return
	}
	st.startingRebuild = true
	go func() {
		err := client.MemoryRebuild(a.ctx)
		a.update(func() {
			st.startingRebuild = false
			if err != nil {
				log.Printf("Failed to start rebuild: %v", err)
			}
		})
	}()
}

func (a *App) memCancelRebuild() {
	if client := a.client; client != nil {
		go func() {
			if err := client.MemoryCancelRebuild(a.ctx); err != nil {
				log.Printf("Failed to cancel rebuild: %v", err)
			}
		}()
	}
}

// memSelectEmbedding is handleEmbeddingModelSelect.
func (a *App) memSelectEmbedding(st *memState, value string) {
	if value == a.sw.str("memory.embeddingModel") {
		return
	}
	if st.stats != nil && st.stats.Total > 0 {
		st.embedPending, st.embedDlg = value, true
		return
	}
	a.memSaveEmbedding(st, value)
}

// memSaveEmbedding is saveEmbeddingModel: set it locally and PUT the
// settings right away to learn whether a rebuild is needed.
func (a *App) memSaveEmbedding(st *memState, value string) {
	a.memNoticeClear()
	s := &a.sw
	if value == "" {
		s.set("memory.embeddingModel", "") // a2: saveEmbeddingModel stores an empty string
	} else {
		s.set("memory.embeddingModel", value)
	}
	client := a.client
	if client == nil {
		return
	}
	full, _ := deepCopy(s.local).(map[string]any)
	go func() {
		needs, err := client.MemorySaveSettings(a.ctx, full)
		a.update(func() {
			if err != nil {
				log.Printf("Failed to save embedding model setting: %v", err)
				return
			}
			st.needsRebuild = needs
			if needs {
				st.rebuild = api.MemoryRebuildProgress{Status: "idle"}
			}
		})
	}()
}

// ---- page ----

func (a *App) settingsMemory(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	s := &a.sw
	st := pageState[memState](s, "memory")
	enabled := s.on("memory.enabled")
	now := c.Now()

	page := ui.Column(c.Key("memory-page")).Gap(sgCardGap)
	if g3Mounted(page) {
		// A fresh mount, as React remounts the page.
		a.gb1Track("memory_settings_viewed", nil) // gb1_analytics.go
		if st.sock != nil {
			st.sock.Close()
		}
		*st = memState{}
		st.rebuild.Status = "idle"
		st.tool.path = "memory.toolModel"
		st.tool.placeholder = T("settings.toolModel.useDefault", "Use Default Tool Model")
		a.memConnect(st)
		if client := a.client; client != nil {
			go func() {
				needs, err := client.MemoryNeedsRebuild(a.ctx)
				if err != nil {
					log.Printf("Failed to check embedding rebuild status: %v", err)
					return
				}
				if needs {
					a.update(func() { st.needsRebuild = true })
				}
			}()
		}
		a.memSleepMount(st)
		a.memEmbedMount(st)
	}
	if enabled && !st.fetchedOn {
		st.fetchedOn = true
		a.memRefresh(st)
	} else if !enabled {
		st.fetchedOn = false
	}
	// The completed / ready banners hide themselves after 3s.
	if st.rebuild.Status == "completed" && !st.rebuildDoneAt.IsZero() {
		if left := memAutoHide - now.Sub(st.rebuildDoneAt); left <= 0 {
			st.rebuild = api.MemoryRebuildProgress{Status: "idle"}
			st.rebuildDoneAt = time.Time{}
		} else {
			c.After(left)
		}
	}
	if st.download != nil && !st.downloadDoneAt.IsZero() {
		if left := memAutoHide - now.Sub(st.downloadDoneAt); left <= 0 {
			st.download, st.downloadDoneAt = nil, time.Time{}
		} else {
			c.After(left)
		}
	}

	page.Children(func() {
		// Memory master toggle.
		sCard(c, p, func() {
			sH3(c, p, T("settings.memory.memoryFeature", "Memory Feature"), 0)
			memCheckRow(c, p, s, "memory.enabled", T("settings.memory.enableMemory", "Enable Memory"), T("settings.memory.enableMemoryDesc", ""))
			if enabled {
				ui.Box(c).Margin(sgCardGap, 0, 0, 0).Children(func() { a.memSourceRows(c, p, s, st) })
			}
		})
		if !enabled {
			return
		}
		// An MCP server as the memory: Alma's own retrieval tuning,
		// summarization, sleep and models don't apply (Discord: xinmm).
		mcp := s.str("memory.source") == "mcp"
		// What screen activity taught stays Alma's whatever the source is, and
		// is all of its own list that is left then (Discord: jym).
		if own := mcp && st.memHasActivity(); own && st.from != api.MemoryFromActivity {
			st.fromMCP = true
			a.memSetFrom(st, api.MemoryFromActivity)
		} else if !mcp && st.fromMCP {
			st.fromMCP = false
			a.memSetFrom(st, "")
		}
		activityRow := func() {
			if st.memHasActivity() || !s.on("memory.activityInChats") {
				on := s.on("memory.activityInChats")
				if sCheckbox(c.Key("activity"), p, T("settings.memory.activityInChats", "Include Memories from Screen Activity"), on, false) {
					s.set("memory.activityInChats", !on)
				}
			}
		}
		// Retrieval.
		sCard(c, p, func() {
			sH3(c, p, T("settings.memory.retrieval", "Memory Retrieval"), 0)
			sStack(c, sgCardGap, func() {
				memCheckRow(c, p, s, "memory.autoRetrieve", T("settings.memory.autoRetrieve", "Auto Retrieve Memories"), T("settings.memory.autoRetrieveDesc", ""))
				if !s.on("memory.autoRetrieve") {
					return
				}
				ui.Column(c).Gap(sgCardGap).Margin(0, 0, 0, sgIndentX).Children(func() {
					if mcp {
						activityRow()
						memMaxRow(c, p, s)
						return
					}
					memCheckRow(c, p, s, "memory.queryRewriting", T("settings.memory.queryRewriting", "Query Rewriting"), T("settings.memory.queryRewritingDesc", ""))
					activityRow()
					memMaxRow(c, p, s)
					ui.Column(c.Key("sim")).Children(func() {
						v := memNum(s.get("memory.similarityThreshold"), 0.1)
						sLabel(c, p, fmt.Sprintf("%s: %d%%", T("settings.memory.similarityThreshold", "Similarity Threshold"), int(math.Round(v*100)))).Margin(0, 0, sgIconX, 0)
						if nv, ok := memSlider(c, p, v, 0, 1, 0.05); ok {
							s.set("memory.similarityThreshold", nv)
						}
						ui.Row(c).Justify(ui.SpaceBetween).Margin(sgTextY, 0, 0, 0).Children(func() {
							sDesc(c, p, T("settings.memory.looseMatch", "Loose (0%)"), 0)
							sDesc(c, p, T("settings.memory.strictMatch", "Strict (100%)"), 0)
						})
						sDesc(c, p, T("settings.memory.similarityThresholdDesc", ""), 0).Margin(sgTextY, 0, 0, 0)
					})
				})
			})
		})
		if mcp {
			if st.memHasActivity() {
				a.memListCard(c, p, st, true)
			}
			return
		}
		// Summarization.
		sCard(c, p, func() {
			sH3(c, p, T("settings.memory.summarization", "Memory Summarization"), 0)
			memCheckRow(c, p, s, "memory.autoSummarize", T("settings.memory.autoSummarize", "Auto Summarize Conversations"), T("settings.memory.autoSummarizeDesc", ""))
		})
		a.memSleepCard(c, p, st)
		// Memory tool model.
		sCard(c, p, func() {
			ui.Row(c).Gap(sgRowGapX).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				sgHead(c, p, T("settings.toolModel.memoryToolModel", "Memory Tool Model"), T("settings.toolModel.memoryToolModelDesc", "")).Grow(1).Shrink(1).MinWidth(0)
				if reset := a.modelReset(st.tool.path); reset != nil && sResetButton(c.Key("memory-model-reset"), p).Clicked() {
					reset()
				}
			})
			a.modelSelector(c, p, &st.tool, false)
			a.memExtractPanel(c, p)
		})
		// Embedding model.
		sCard(c, p, func() {
			sgHead(c, p, T("settings.memory.embeddingModel", "Embedding Model"), T("settings.memory.embeddingModelDesc", ""))
			a.memEmbedSelector(c, p, st)
			a.memEmbedPanels(c, p, st)
		})
		if st.stats != nil {
			a.memStatsCard(c, p, st)
		}
		a.memAddCard(c, p, st)
		a.memSearchCard(c, p, st)
		a.memListCard(c, p, st, false)
	})

	// Embedding model change confirmation.
	cancelEmbed := func() { st.embedDlg, st.embedPending = false, "" }
	g3AlertDialog(c, p, "memory-embed-dlg", &st.embedPres, st.embedDlg, cancelEmbed,
		T("settings.memory.confirmEmbeddingChange", "Change Embedding Model?"), T("settings.memory.confirmEmbeddingChangeDesc", ""), func() {
			if g3AlertButton(c.Key("cancel"), p, false, T("common.cancel", "Cancel")).Clicked() {
				cancelEmbed()
			}
			if memAlertAction(c.Key("ok"), p, T("common.confirm", "Confirm")).Clicked() && st.embedDlg {
				v := st.embedPending
				st.embedDlg, st.embedPending = false, ""
				a.memSaveEmbedding(st, v)
			}
		})
	// Clear all (window.confirm in the renderer).
	cancelClear := func() { st.clearDlg = false }
	clearText := T("settings.memory.clearAllConfirm", "")
	switch st.from {
	case api.MemoryFromActivity:
		clearText = T("settings.memory.clearActivityConfirm", "")
	case api.MemoryFromOther:
		clearText = T("settings.memory.clearOtherConfirm", "")
	}
	g3AlertDialog(c, p, "memory-clear-dlg", &st.clearPres, st.clearDlg, cancelClear,
		T("settings.memory.clearAll", "Clear All"), clearText, func() {
			if g3AlertButton(c.Key("cancel"), p, false, T("common.cancel", "Cancel")).Clicked() {
				cancelClear()
			}
			if g3AlertButton(c.Key("ok"), p, true, T("settings.memory.clearAll", "Clear All")).Clicked() && st.clearDlg {
				st.clearDlg = false
				a.memClearAll(st)
			}
		})
}

// memMaxRow is the Max Retrieved Memories slider.
func memMaxRow(c *ui.Context, p *theme.Palette, s *settingsWindow) {
	T := i18n.T
	ui.Column(c.Key("max")).Children(func() {
		n := memNum(s.get("memory.maxRetrievedMemories"), 5)
		sLabel(c, p, T("settings.memory.maxRetrievedMemories", "Max Retrieved Memories")+": "+g3FormatNum(n)).Margin(0, 0, sgIconX, 0)
		if v, ok := memSlider(c, p, n, 1, 20, 1); ok {
			s.set("memory.maxRetrievedMemories", v)
		}
		sDesc(c, p, T("settings.memory.maxRetrievedMemoriesDesc", ""), 0).Margin(sgTextY, 0, 0, 0)
	})
}

// memCheckRow is the space-y-4 label-with-Checkbox over its ml-7 hint.
func memCheckRow(c *ui.Context, p *theme.Palette, s *settingsWindow, path, label, desc string) {
	ui.Column(c.Key(path)).Gap(sgStackY).Children(func() {
		on := s.on(path)
		if sCheckbox(c, p, label, on, false) {
			s.set(path, !on)
		}
		sHint(c, p, desc, 0)
	})
}

// memFailPanel is the red panel under a picker; retry nil leaves its button
// out.
func memFailPanel(c *ui.Context, p *theme.Palette, title, detail string, retry func()) {
	memPanel(c, memRed.c500.Alpha(0.1), memRed.c500.Alpha(0.3), func() {
		ui.Row(c).Gap(sgCardListGap).AlignItems(ui.Start).Children(func() {
			ui.Icon(c, siMemTriangleAlert).Size(16.25, 16.25).Shrink(0).Margin(sgChipPadY, 0, 0, 0).TextColor(memRed.c500)
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
				ui.Text(c, title).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(memRed.text600(p))
				if detail != "" {
					ui.Text(c, detail).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(sgTextY, 0, 0, 0)
				}
				if retry != nil {
					b := memButton(c.Key("retry"), p, memBtnOutline, memBtnSm, siMemRefreshCw, sgIconX-sgTight, false, i18n.T("settings.memory.retry", "Retry"), false).
						Margin(sgListItemPad, 0, 0, 0).AlignSelf(ui.Start)
					if b.Clicked() {
						retry()
					}
				}
			})
		})
	})
}

// memEmbedPanels are the download / rebuild panels under the picker.
func (a *App) memEmbedPanels(c *ui.Context, p *theme.Palette, st *memState) {
	T := i18n.T
	muted := p.MutedForeground
	xs := func(s string, col ui.Color) ui.Element {
		return ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(col)
	}
	primaryPanel := func(fn func()) { memPanel(c, p.Primary.Alpha(0.05), p.Primary.Alpha(0.2), fn) }
	okPanel := func(label string) {
		memPanel(c, memEmerald.c500.Alpha(0.05), memEmerald.c500.Alpha(0.2), func() {
			ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, siMemCheck).Size(16.25, 16.25).Shrink(0).TextColor(memEmerald.text600(p).Alpha(0.7))
				ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(memEmerald.text700(p).Alpha(0.8))
			})
		})
	}
	failPanel := func(title, detail string, retry bool) {
		var again func()
		if retry {
			again = func() { a.memRebuild(st) }
		}
		memFailPanel(c, p, title, detail, again)
	}
	rebuildBtn := func(extra func(ui.Element)) {
		icon, label := siMemRefreshCw, T("settings.memory.rebuildEmbeddings", "Rebuild Embeddings")
		if st.startingRebuild {
			icon, label = siMemLoader2, T("settings.memory.starting", "Starting...")
		}
		b := memButton(c.Key("rebuild"), p, memBtnOutline, memBtnSm, icon, sgIconX-sgTight, st.startingRebuild, label, st.startingRebuild)
		if extra != nil {
			extra(b)
		}
		if b.Clicked() && !st.startingRebuild {
			a.memRebuild(st)
		}
	}

	if title, detail := a.memNoticeText(); title != "" {
		failPanel(title, detail, false)
	}
	if d := st.download; d != nil {
		switch d.Status {
		case "downloading":
			primaryPanel(func() {
				ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Margin(0, 0, sgIconX, 0).Children(func() {
					ui.Row(c).Gap(sgTight).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, siMemDownload).Size(13, 13).TextColor(p.Primary.Alpha(0.8))
						ui.Text(c, T("settings.memory.downloadingModel", "Downloading model…")).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Primary.Alpha(0.8))
					})
					t := g3FormatNum(d.Progress) + "%"
					if d.Speed != nil && *d.Speed > 0 {
						t += " · " + activityBytes(*d.Speed) + "/s"
					}
					xs(t, muted)
				})
				memProgress(c, p, d.Progress)
				if d.LoadedBytes != nil && d.TotalBytes != nil && *d.TotalBytes > 0 {
					xs(activityBytes(*d.LoadedBytes)+" / "+activityBytes(*d.TotalBytes), muted).Margin(sgTight, 0, 0, 0)
				}
			})
		case "loading":
			primaryPanel(func() {
				ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
					memSpinner(c, 13, p.Primary.Alpha(0.7))
					ui.Text(c, T("settings.memory.loadingModel", "Loading model into memory…")).FontSize(textSm).LineHeight(lhSm).TextColor(p.Primary.Alpha(0.8))
				})
			})
		case "ready":
			okPanel(T("settings.memory.modelReady", "Local model ready"))
		case "error":
			failPanel(T("settings.memory.downloadFailed", "Model download failed"), d.Error, false)
		}
	}

	idle := st.rebuild.Status == "idle" || st.rebuild.Status == ""
	switch {
	case st.needsRebuild && idle:
		memPanel(c, memYellow.c500.Alpha(0.1), memYellow.c500.Alpha(0.3), func() {
			ui.Row(c).Gap(sgCardListGap).AlignItems(ui.Start).Children(func() {
				ui.Icon(c, siMemTriangleAlert).Size(16.25, 16.25).Shrink(0).Margin(sgChipPadY, 0, 0, 0).TextColor(memYellow.c500)
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
					ui.Text(c, T("settings.memory.embeddingModelChanged", "Embedding model has changed")).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(memYellow.text600(p))
					xs(T("settings.memory.rebuildRequired", ""), muted).Margin(sgTextY, 0, 0, 0)
					rebuildBtn(func(b ui.Element) {
						b.Margin(sgListItemPad, 0, 0, 0).AlignSelf(ui.Start)
						if b.Hovered() && !st.startingRebuild {
							b.Background(memYellow.c500.Alpha(0.1)).Border(1, memYellow.c500.Alpha(0.5))
						}
					})
				})
			})
		})
	case !st.needsRebuild && idle && st.stats != nil && st.stats.Total > 0:
		ui.Row(c).Margin(sgStackY, 0, 0, 0).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(sgIconX).Children(func() {
			xs(T("settings.memory.manualRebuildDesc", ""), muted).Shrink(1).MinWidth(0)
			rebuildBtn(nil)
		})
	}
	switch st.rebuild.Status {
	case "rebuilding":
		primaryPanel(func() {
			ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Margin(0, 0, sgIconX, 0).Children(func() {
				ui.Text(c, T("settings.memory.rebuilding", "Rebuilding embeddings...")).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Primary.Alpha(0.8))
				xs(fmt.Sprintf("%s / %s", g3FormatNum(st.rebuild.Current), g3FormatNum(st.rebuild.Total)), muted)
			})
			pct := float64(0)
			if st.rebuild.Total > 0 {
				pct = st.rebuild.Current / st.rebuild.Total * 100
			}
			memProgress(c, p, pct)
			ui.Row(c).Justify(ui.End).Margin(sgIconX, 0, 0, 0).Children(func() {
				if memButton(c.Key("cancel"), p, memBtnGhost, memBtnSm, siMemX, sgTextY-sgTight, false, T("settings.memory.cancel", "Cancel"), false).Clicked() {
					a.memCancelRebuild()
				}
			})
		})
	case "completed":
		okPanel(T("settings.memory.rebuildCompleted", "Embedding rebuild completed successfully!"))
	case "error":
		failPanel(T("settings.memory.rebuildFailed", "Embedding rebuild failed"), st.rebuild.Error, true)
	}
}

func (a *App) memStatsCard(c *ui.Context, p *theme.Palette, st *memState) {
	T := i18n.T
	sCard(c, p, func() {
		sH3(c, p, T("settings.memory.statistics", "Statistics"), 0)
		ui.Row(c).Gap(sgStackY).Children(func() {
			box := func(v float64, label string) {
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Padding(sgStackY).Radius(swCardRadius).Border(1, p.Border.Alpha(0.4)).AlignItems(ui.Center).Children(func() {
					ui.Text(c, g3FormatNum(v)).FontSize(19.5).FontWeight(500).LineHeight(26.0 / 19.5).TextColor(p.Foreground)
					ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(sgTextY, 0, 0, 0).TextAlign(ui.Center)
				})
			}
			box(st.stats.Total, T("settings.memory.totalMemories", "Total Memories"))
			box(st.stats.BySource["auto"], T("settings.memory.autoGenerated", "Auto Generated"))
			box(st.stats.BySource["manual"], T("settings.memory.manuallyAdded", "Manually Added"))
		})
	})
}

func (a *App) memAddCard(c *ui.Context, p *theme.Palette, st *memState) {
	T := i18n.T
	sCard(c, p, func() {
		sH3(c, p, T("settings.memory.addMemory", "Add Memory"), 0)
		sStack(c, sgStackY, func() {
			g3Textarea(c.Key("add"), p, &st.newContent, T("settings.memory.addMemoryPlaceholder", "Enter a memory you want the AI to remember..."), 0).
				MinHeight(100).Radius(swCardRadius)
			if st.addErr != "" {
				memErrorBox(c, p, st.addErr)
			}
			label := T("settings.memory.addMemoryButton", "Add Memory")
			if st.adding {
				label = T("settings.memory.adding", "Adding...")
			}
			b := memButton(c.Key("add-btn"), p, memBtnPrimary, memBtnDefault, siMemPlus, sgIconX, false, label, st.adding || strings.TrimSpace(st.newContent) == "").FillWidth()
			if b.Clicked() {
				a.memAdd(st)
			}
		})
	})
}

func (a *App) memSearchCard(c *ui.Context, p *theme.Palette, st *memState) {
	T := i18n.T
	sCard(c, p, func() {
		sH3(c, p, T("settings.memory.searchMemories", "Search Memories"), 0)
		sStack(c, sgStackY, func() {
			ui.Row(c).Gap(sgIconX).Children(func() {
				in := g3ShellInput(c.Key("search"), p, &st.search, T("settings.memory.searchPlaceholder", "Search by semantic similarity...")).Grow(1).MinWidth(0)
				if in.Submitted() {
					a.memSearch(st)
				}
				icon := siMemSearch
				if st.searching {
					icon = siMemLoader2
				}
				b := memButton(c.Key("search-btn"), p, memBtnPrimary, memBtnDefault, icon, 0, st.searching, "", st.searching || strings.TrimSpace(st.search) == "").Padding(0, sgInlineX)
				b.Label(T("settings.memory.searchMemories", "Search Memories"))
				if b.Clicked() {
					a.memSearch(st)
				}
			})
			if st.searchErr != "" {
				memErrorBox(c, p, st.searchErr)
			}
			if st.rewritten != "" {
				ui.Box(c).Padding(sgListItemPad).Radius(swCardRadius).Border(1, p.Border.Alpha(0.4)).Background(p.Muted.Alpha(0.3)).Children(func() {
					ui.Row(c).Wrap().Children(func() {
						ui.Text(c, T("settings.memory.rewrittenAs", "Searched as:")+" ").FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.MutedForeground)
						ui.Text(c, "\""+st.rewritten+"\"").FontSize(textXs).LineHeight(lhXs).Italic().TextColor(p.MutedForeground)
					})
				})
			}
			if len(st.results) > 0 {
				ui.Column(c).Gap(sgIconX).Margin(sgStackY, 0, 0, 0).Children(func() {
					ui.Text(c, fmt.Sprintf("%s (%d)", T("settings.memory.searchResults", "Search Results"), len(st.results))).
						FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.MutedForeground)
					for _, m := range st.results {
						ui.Row(c.Key("r"+m.ID)).Padding(sgListItemPad).Radius(swCardRadius).Border(1, p.Border.Alpha(0.6)).Justify(ui.SpaceBetween).AlignItems(ui.Start).Children(func() {
							ui.Text(c, m.Content).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).Grow(1).Basis(0).MinWidth(0)
							ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Margin(0, 0, 0, sgIconX).Shrink(0).Children(func() {
								memDurabilityChip(c, p, m.Metadata.Durability, "", 4.875)
								ui.Text(c, fmt.Sprintf("%d%% %s", int(math.Round(m.Score*100)), T("settings.memory.match", "match"))).
									FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1)
							})
						})
					}
				})
			}
		})
	})
}

// memDurabilityChip is the temporary / permanent chip, drawn like the chips
// beside it: the icon and the word tell the two apart, not a colour.
func memDurabilityChip(c *ui.Context, p *theme.Palette, durability, label string, px float32) ui.Element {
	icon := siMemInfinity
	if durability == "temporary" {
		icon = siMemClock
	}
	chip := ui.Row(c).Gap(sgTextY).AlignItems(ui.Center).Padding(sgChipPadY, px).Radius(4).Border(1, p.Border.Alpha(0.6))
	chip.Children(func() {
		ui.Icon(c, icon).Size(9.75, 9.75).Shrink(0).TextColor(p.MutedForeground)
		if label != "" {
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1)
		}
	})
	return chip
}

// memListCard is the memories; activityOnly is what's left of them beside an
// MCP server's own: those from screen activity.
func (a *App) memListCard(c *ui.Context, p *theme.Palette, st *memState, activityOnly bool) {
	T := i18n.T
	muted := p.MutedForeground
	sCard(c, p, func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			title := T("settings.memory.memoryList", "Memory List")
			if activityOnly {
				title = T("settings.memory.activityList", "Screen Activity Memories")
			}
			sH3(c, p, title, 0)
			ui.Row(c).Gap(sgIconX).Children(func() {
				r := memButton(c.Key("refresh"), p, memBtnOutline, memBtnSm, siMemRefreshCw, 0, st.refreshing, "", st.refreshing)
				r.Label("Refresh")
				if r.Clicked() {
					a.memFetchList(st, true, st.page)
				}
				cl := memButton(c.Key("clear"), p, memBtnDestructive, memBtnSm, siMemTrash2, sgTextY, false, T("settings.memory.clearAll", "Clear All"), len(st.memories) == 0)
				if cl.Clicked() {
					st.clearDlg = true
				}
			})
		})
		if st.memHasActivity() && !activityOnly {
			ui.Row(c).Children(func() {
				if v, ok := sSegmented(c, p, "memory-from", st.from, []selOpt{
					{"", T("settings.memory.fromAll", "All")},
					{api.MemoryFromActivity, T("settings.memory.fromActivity", "Screen Activity")},
					{api.MemoryFromOther, T("settings.memory.fromOther", "Other")},
				}); ok {
					a.memSetFrom(st, v)
				}
			})
		}
		switch {
		case !st.loaded:
			ui.Text(c, T("settings.memory.loading", "Loading memories...")).Padding(sgEmptyPadY, 0).TextAlign(ui.Center).FontSize(13).LineHeight(czDenLH()).TextColor(muted)
		case len(st.memories) == 0:
			ui.Column(c).Padding(sgEmptyPadY, 0).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, siMemBrain).Size(39, 39).TextColor(muted.Alpha(0.5)).Margin(0, 0, sgListItemPad, 0)
				ui.Text(c, T("settings.memory.noMemories", "")).FontSize(13).LineHeight(czDenLH()).TextAlign(ui.Center).TextColor(muted)
			})
		default:
			ui.Column(c).Gap(sgCardListGap).Children(func() {
				for _, m := range st.memories {
					a.memItem(c, p, st, m)
				}
			})
			if st.total > memPageSize {
				a.memPagination(c, p, st)
			}
		}
	})
}

func (a *App) memItem(c *ui.Context, p *theme.Palette, st *memState, m api.Memory) {
	T := i18n.T
	muted := p.MutedForeground
	// The card's own colour shows through, as in the search results and the
	// statistics above.
	ui.Column(c.Key("m"+m.ID)).Padding(sgStackY).Radius(swCardRadius).Border(1, p.Border.Alpha(0.6)).Children(func() {
		if st.editID == m.ID {
			sStack(c, sgCardListGap, func() {
				g3Textarea(c.Key("edit"), p, &st.editText, "", 0).MinHeight(80).Radius(swCardRadius)
				ui.Row(c).Gap(sgIconX).Justify(ui.End).Children(func() {
					x := memButton(c.Key("x"), p, memBtnGhost, memBtnSm, siMemX, 0, false, "", false)
					x.Label(T("common.cancel", "Cancel"))
					if x.Clicked() {
						st.editID, st.editText = "", ""
					}
					ok := memButton(c.Key("ok"), p, memBtnPrimary, memBtnSm, siMemCheck, 0, false, "", false)
					ok.Label(T("common.save", "Save"))
					if ok.Clicked() {
						a.memUpdate(st, m.ID)
					}
				})
			})
			return
		}
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Start).Margin(0, 0, sgIconX, 0).Children(func() {
			ui.Text(c, m.Content).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).Grow(1).Basis(0).MinWidth(0).Padding(0, sgStackY, 0, 0)
			ui.Row(c).Gap(sgTextY).Shrink(0).Children(func() {
				if g3GhostIcon(c.Key("edit"), p, siMemEdit2, 13, "Edit", muted, p.Foreground, p.Muted.Alpha(0.5)).Clicked() {
					st.editID, st.editText = m.ID, m.Content
				}
				if g3GhostIcon(c.Key("del"), p, siMemTrash2, 13, "Delete", muted, p.Destructive, p.Muted.Alpha(0.5)).Clicked() {
					a.memDelete(st, m.ID)
				}
			})
		})
		ui.Row(c).Wrap().Gap(sgIconX).AlignItems(ui.Center).Children(func() {
			src := T("settings.memory.manual", "Manual")
			if m.Metadata.Source == "auto" {
				src = T("settings.memory.auto", "Auto")
			}
			if m.Metadata.ActivitySource != "" {
				src = T("settings.memory.fromActivity", "Screen Activity")
			}
			ui.Box(c).Padding(sgChipPadY, sgIconX).Radius(4).Border(1, p.Border.Alpha(0.6)).Children(func() {
				ui.Text(c, src).FontSize(textXs).LineHeight(lhXs).TextColor(muted)
			})
			durLabel, durTip, other := T("settings.memory.permanent", "Permanent"), T("settings.memory.permanentDesc", ""), "temporary"
			if m.Metadata.Durability == "temporary" {
				durLabel, durTip, other = T("settings.memory.temporary", "Temporary"), T("settings.memory.temporaryDesc", ""), "permanent"
			}
			// Clicking the chip moves the memory to the other category.
			dur := ui.ButtonBase(c.Key("dur")).Radius(4).Label(durLabel).
				Tooltip(durTip + "\n" + T("settings.memory.durabilitySwitch", "Click to switch"))
			dur.Children(func() { memDurabilityChip(c, p, m.Metadata.Durability, durLabel, 6.5) })
			if dur.Clicked() {
				a.memSetDurability(st, m.ID, other)
			}
			ui.Text(c, memDate(m.CreatedAt)).FontSize(textXs).LineHeight(lhXs).TextColor(muted)
			if m.Metadata.AccessCount > 0 {
				ui.Text(c, T("settings.memory.accessedTimes", "Accessed {{count}} times", "count", g3FormatNum(m.Metadata.AccessCount))).
					FontSize(textXs).LineHeight(lhXs).TextColor(muted)
			}
			if m.ThreadID != "" || m.MessageID != "" {
				var tip []string
				if m.ThreadID != "" {
					title := st.threads[m.ThreadID]
					if title == "" {
						title = m.ThreadID
					}
					tip = append(tip, "Thread: "+title)
				}
				if m.MessageID != "" {
					tip = append(tip, "Message: #"+memLast(m.MessageID, 8))
				}
				chip := ui.ButtonBase(c.Key("chat")).Gap(sgTextY).AlignItems(ui.Center).Padding(sgChipPadY, sgIconX).Radius(4).Border(1, p.Border.Alpha(0.6)).
					Label(T("settings.memory.fromChat", "From chat")).Tooltip(strings.Join(tip, "\n"))
				chip.Children(func() {
					ui.Icon(c, siMemMessageSquare).Size(9.75, 9.75).Shrink(0).TextColor(muted)
					ui.Text(c, T("settings.memory.fromChat", "From chat")).FontSize(textXs).LineHeight(lhXs).TextColor(muted)
					if m.ThreadID != "" {
						ui.Text(c, "#"+memLast(m.ThreadID, 6)).Font(theme.FontMono).FontSize(8.125).LineHeight(lhXs).TextColor(muted).Opacity(0.7)
					}
				})
				if chip.Clicked() && m.ThreadID != "" {
					a.openThread(m.ThreadID)
				}
			}
		})
	})
}

func (a *App) memPagination(c *ui.Context, p *theme.Palette, st *memState) {
	totalPages := (st.total + memPageSize - 1) / memPageSize
	start := st.page*memPageSize + 1
	end := min((st.page+1)*memPageSize, st.total)
	go2 := func(n int) {
		st.page = n
		a.memFetchList(st, false, n)
	}
	ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Padding(sgStackY, sgTextY, 0, sgTextY).Children(func() {
		ui.Text(c, fmt.Sprintf("%d-%d of %d", start, end, st.total)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		ui.Row(c).Gap(sgTextY).Children(func() {
			if memButton(c.Key("prev"), p, memBtnOutline, memBtnSm, nil, 0, false, "←", st.page == 0).Clicked() {
				go2(st.page - 1)
			}
			ui.Text(c, fmt.Sprintf("%d / %d", st.page+1, totalPages)).Padding(0, sgListItemPad).AlignSelf(ui.Center).
				FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			if memButton(c.Key("next"), p, memBtnOutline, memBtnSm, nil, 0, false, "→", st.page+1 >= totalPages).Clicked() {
				go2(st.page + 1)
			}
		})
	})
}
