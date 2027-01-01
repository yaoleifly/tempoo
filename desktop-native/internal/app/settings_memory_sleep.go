package app

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// MemorySleepCard.tsx: the nightly consolidation settings, run / preview
// controls with live progress, the archive with restore, and snapshot
// export.

type memSleepProgress struct {
	stage                               string
	exact, expired, similarity, llmDone float64
}

type memSleep struct {
	status       *api.MemorySleepStatus
	runs         []api.MemorySleepRun
	archive      []api.MemoryArchiveEntry
	archiveTotal int
	archivePage  int
	chain        map[string]string
	archiveOpen  bool
	runsOpen     bool
	running      bool
	exporting    bool
	previewing   bool
	preview      *api.MemorySleepReport
	progress     *memSleepProgress
	errMsg       string
	notice       string

	timeText    string
	timeFocused bool
	ttl, keep   g3NumDraft
	batch       g3NumDraft
}

func memSleepDefaults() map[string]any {
	return map[string]any{
		"enabled": true, "dailyTime": "03:00", "temporaryTtlDays": float64(30), "archiveRetentionDays": float64(30),
		"similarityMergeThreshold": 0.95, "llmMergeLow": 0.75, "llmEnabled": true, "llmBatchSize": float64(20),
		"dedupAcrossUserIds": true,
	}
}

// memSleepGet is settings.memory.sleep ?? defaults.
func (a *App) memSleepGet() map[string]any {
	if m, ok := a.sw.get("memory.sleep").(map[string]any); ok {
		return m
	}
	return memSleepDefaults()
}

// memSleepSet is updateSleep: { ...sleep, ...patch }.
func (a *App) memSleepSet(key string, v any) {
	cur := a.memSleepGet()
	next := make(map[string]any, len(cur)+1)
	for k, x := range cur {
		next[k] = x
	}
	next[key] = v
	a.sw.set("memory.sleep", next)
}

func (a *App) memSleepFetchStatus(st *memState) {
	if client := a.client; client != nil {
		go func() {
			s, err := client.MemorySleepStatus(a.ctx)
			if err != nil {
				log.Printf("[MemorySleep] status fetch failed: %v", err)
				return
			}
			a.update(func() { st.sl.status = s })
		}()
	}
}

func (a *App) memSleepFetchRuns(st *memState) {
	if client := a.client; client != nil {
		go func() {
			r, err := client.MemorySleepRuns(a.ctx, 10)
			if err != nil {
				log.Printf("[MemorySleep] runs fetch failed: %v", err)
				return
			}
			a.update(func() { st.sl.runs = r })
		}()
	}
}

func (a *App) memSleepFetchArchive(st *memState, page int) {
	if client := a.client; client != nil {
		go func() {
			items, total, err := client.MemoryArchive(a.ctx, memArchivePage, page*memArchivePage)
			if err != nil {
				log.Printf("[MemorySleep] archive fetch failed: %v", err)
				return
			}
			a.update(func() { st.sl.archive, st.sl.archiveTotal, st.sl.archivePage = items, total, page })
		}()
	}
}

func (a *App) memSleepFetchChain(st *memState) {
	if client := a.client; client != nil {
		go func() {
			items, _, err := client.MemoryArchive(a.ctx, 100000, -1)
			if err != nil {
				log.Printf("[MemorySleep] chain map fetch failed: %v", err)
				return
			}
			m := map[string]string{}
			for _, e := range items {
				if e.MergedInto != "" {
					m[e.OriginalID] = e.MergedInto
				}
			}
			a.update(func() { st.sl.chain = m })
		}()
	}
}

func (a *App) memSleepMount(st *memState) {
	a.memSleepFetchStatus(st)
	a.memSleepFetchRuns(st)
}

func (a *App) memSleepEvent(st *memState, ev api.Event) {
	sl := &st.sl
	switch ev.Type {
	case "memory-sleep-started":
		sl.running, sl.progress, sl.errMsg = true, &memSleepProgress{stage: "exact"}, ""
	case "memory-sleep-progress":
		var d struct {
			Stage              string   `json:"stage"`
			Archived           *float64 `json:"archived"`
			ArchivedSimilarity *float64 `json:"archivedSimilarity"`
			ArchivedLlm        *float64 `json:"archivedLlm"`
		}
		if json.Unmarshal(ev.Data, &d) != nil {
			return
		}
		next := memSleepProgress{}
		if sl.progress != nil {
			next = *sl.progress
		}
		next.stage = d.Stage
		if d.Archived != nil && d.Stage == "exact" {
			next.exact = *d.Archived
		}
		if d.Archived != nil && d.Stage == "expired" {
			next.expired = *d.Archived
		}
		if d.ArchivedSimilarity != nil {
			next.similarity = *d.ArchivedSimilarity
		}
		if d.ArchivedLlm != nil {
			next.llmDone = *d.ArchivedLlm
		}
		sl.progress = &next
	case "memory-sleep-completed":
		sl.running, sl.progress = false, nil
		a.memSleepFetchStatus(st)
		a.memSleepFetchRuns(st)
		if sl.archiveOpen {
			a.memSleepFetchArchive(st, 0)
			a.memSleepFetchChain(st)
		}
	}
}

func (a *App) memSleepRunNow(st *memState) {
	T := i18n.T
	client := a.client
	if client == nil {
		return
	}
	st.sl.running, st.sl.errMsg = true, ""
	go func() {
		fail, err := client.MemorySleepRun(a.ctx)
		a.update(func() {
			switch {
			case err != nil:
				st.sl.errMsg = memErr(err)
			case fail == "\x00":
				st.sl.errMsg = T("settings.memory.sleep.genericFailure", "Sleep cycle failed")
			case fail != "":
				st.sl.errMsg = fail
			}
			st.sl.running = false
			a.memSleepFetchStatus(st)
			a.memSleepFetchRuns(st)
		})
	}()
}

func (a *App) memSleepPreview(st *memState) {
	T := i18n.T
	client := a.client
	if client == nil {
		return
	}
	st.sl.previewing, st.sl.errMsg = true, ""
	go func() {
		rep, fail, err := client.MemorySleepPreview(a.ctx)
		a.update(func() {
			st.sl.previewing = false
			switch {
			case err != nil:
				st.sl.errMsg = memErr(err)
			case fail == "\x00" || (fail == "" && rep == nil):
				st.sl.errMsg = T("settings.memory.sleep.genericFailure", "Sleep cycle failed")
			case fail != "":
				st.sl.errMsg = fail
			default:
				st.sl.preview = rep
			}
		})
	}()
}

func (a *App) memSleepRestore(st *memState, id string) {
	T := i18n.T
	client := a.client
	if client == nil {
		return
	}
	go func() {
		merged, fail, err := client.MemoryRestore(a.ctx, id)
		a.update(func() {
			switch {
			case err != nil:
				st.sl.errMsg = memErr(err)
				return
			case fail == "\x00":
				st.sl.errMsg = T("settings.memory.sleep.failedToRestore", "Restore failed")
				return
			case fail != "":
				st.sl.errMsg = fail
				return
			}
			if merged != "" {
				st.sl.notice = T("settings.memory.sleep.restoreMergedNotice", "", "content", merged)
			} else {
				st.sl.notice = ""
			}
			a.memSleepFetchArchive(st, st.sl.archivePage)
			a.memSleepFetchStatus(st)
		})
	}()
}

// memSleepExport writes the live + archived memories as JSON, through
// the native save dialog in place of the renderer's download link.
func (a *App) memSleepExport(st *memState) {
	T := i18n.T
	client := a.client
	if client == nil {
		return
	}
	st.sl.exporting, st.sl.errMsg = true, ""
	now := time.Now().UTC()
	win := a.sw.win
	go func() {
		fail := func(err error) {
			a.update(func() {
				st.sl.exporting = false
				msg := T("settings.memory.sleep.exportFailed", "Export failed")
				if err != nil {
					msg = d6ErrText(err)
				}
				st.sl.errMsg = msg
			})
		}
		mems, err := client.MemoryExportList(a.ctx)
		if err != nil {
			fail(err)
			return
		}
		arch, total, err := client.MemoryArchiveRaw(a.ctx)
		if err != nil {
			fail(err)
			return
		}
		if mems == nil {
			mems = []json.RawMessage{}
		}
		if arch == nil {
			arch = []json.RawMessage{}
		}
		data, err := json.MarshalIndent(map[string]any{
			"exportedAt":    now.Format("2006-01-02T15:04:05.000Z"),
			"schemaVersion": 1,
			"memories":      mems,
			"archive":       arch,
			"archiveTotal":  total,
		}, "", "  ")
		if err != nil {
			fail(err)
			return
		}
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      win,
			DefaultPath: "alma-memory-snapshot-" + now.Format("2006-01-02") + ".json",
			Filters:     []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
		})
		if err == nil && path != "" {
			err = os.WriteFile(path, data, 0o644)
		}
		a.update(func() {
			st.sl.exporting = false
			if err != nil {
				st.sl.errMsg = d6ErrText(err)
			}
		})
	}()
}

// memFollowChain walks originalId → mergedInto up to 10 hops.
func memFollowChain(chain map[string]string, start string) (string, int) {
	cur, depth := start, 0
	seen := map[string]bool{}
	for depth < 10 && !seen[cur] {
		next, ok := chain[cur]
		if !ok {
			break
		}
		seen[cur] = true
		cur = next
		depth++
	}
	return cur, depth
}

// memTimeLabel is the time input's "03:00 AM" rendering of HH:MM.
func memTimeLabel(v string) string {
	if s, ok := fxMemTimeLabel(v); ok { // fx_locale.go: in the system locale
		return s
	}
	t, err := time.Parse("15:04", v)
	if err != nil {
		return v
	}
	return t.Format("03:04 PM")
}

// memParseTime reads HH:MM, H:MM AM/PM, or HHMM back into HH:MM.
func memParseTime(s string) (string, bool) {
	if v, ok := fxMemParseTime(s); ok { // fx_locale.go: the label as shown
		return v, true
	}
	s = strings.ToUpper(strings.TrimSpace(s))
	for _, f := range []string{"15:04", "3:04 PM", "03:04 PM", "3:04PM", "03:04PM", "3 PM", "3PM", "1504"} {
		if t, err := time.Parse(f, s); err == nil {
			return t.Format("15:04"), true
		}
	}
	return "", false
}

// memSleepCard is Memory Sleep, the nightly tidying of the memories. What
// it merges and how long it keeps things is in the page's Advanced fold.
func (a *App) memSleepCard(c *ui.Context, p *theme.Palette, st *memState) {
	T := i18n.T
	sl := &st.sl
	sleep := a.memSleepGet()
	on := truthy(sleep["enabled"])
	daily, _ := sleep["dailyTime"].(string)
	note := ""
	if on && sl.status != nil {
		note = T("settings.memory.sleep.summary", "", "archived", g3FormatNum(sl.status.ArchiveCount), "date", sl.status.NextRunDate, "time", daily)
	}
	sGroupNote(c.Key("mem-sleep"), p, T("settings.memory.sleep.title", "Memory sleep"), note, func() {
		if sSwitchRow(c.Key("sleep-on"), p, T("settings.memory.sleep.enable", "Tidy memories every day"), T("settings.memory.sleep.enableDesc", ""), on, false) {
			a.memSleepSet("enabled", !on)
		}
		if !on {
			return
		}
		sRow(c.Key("sleep-time"), p, T("settings.memory.sleep.time", "Sleep time"), "", func() { a.memTimeInput(c, p, sl, daily) })
		a.memSleepRun(c, p, st)
		if rep := sl.preview; rep != nil {
			a.memSleepPreviewBox(c, p, st, rep)
		}
		if sl.archiveTotal > 0 || sl.status != nil && sl.status.ArchiveCount > 0 {
			a.memSleepFold(c, p, "arch", T("settings.memory.sleep.archiveSection", "", "total", strconv.Itoa(sl.archiveTotal)), &sl.archiveOpen, func() {
				a.memSleepFetchArchive(st, 0)
				a.memSleepFetchChain(st)
			}, func() { a.memSleepArchive(c, p, st) })
		}
		if len(sl.runs) > 0 {
			a.memSleepFold(c, p, "runs", T("settings.memory.sleep.recentRuns", "", "count", strconv.Itoa(len(sl.runs))), &sl.runsOpen, nil, func() {
				for _, r := range sl.runs {
					n := r.ArchivedExact + r.ArchivedExpired + r.ArchivedSimilarity + r.ArchivedLlm
					status, trigger := memSleepWords(&r)
					memSmall(c.Key(r.ID), p, memDate(r.StartedAt)+" · "+status+" · "+trigger+" · "+T("settings.memory.sleep.runArchived", "", "count", g3FormatNum(n)))
				}
			})
		}
	})
}

// memSleepPreviewBox is what the next cycle would do, a row until it is
// closed.
func (a *App) memSleepPreviewBox(c *ui.Context, p *theme.Palette, st *memState, rep *api.MemorySleepReport) {
	T := i18n.T
	sgRowFree(c.Key("sleep-preview"), p, func() {
		sLabel(c, p, T("settings.memory.sleep.previewCycle", "Next run"))
		if rep.Skipped != "" {
			memSmall(c, p, T("settings.memory.sleep.previewSkipped", "", "reason", rep.Skipped))
			return
		}
		memSmall(c, p, T("settings.memory.sleep.previewArchive", "", "count", strconv.Itoa(len(rep.ArchiveProposed)))+" · "+
			T("settings.memory.sleep.previewSynthesize", "", "count", strconv.Itoa(len(rep.SynthesisProposed))))
		if rep.InputTokens > 0 || rep.OutputTokens > 0 {
			memSmall(c, p, T("settings.memory.sleep.tokensUsed", "", "input", g3FormatNum(rep.InputTokens), "output", g3FormatNum(rep.OutputTokens)))
		}
		for i, s := range rep.SynthesisProposed {
			memSmall(c.Key(fmt.Sprint("syn", i)), p, "+ "+s.Content).TextColor(p.Foreground)
		}
	}, func() {
		x := g3GhostIcon(c.Key("preview-x"), p, siMemX, 13, T("settings.memory.sleep.previewClose", "Dismiss preview"), p.MutedForeground, p.Foreground, p.Muted)
		if x.Clicked() {
			st.sl.preview = nil
		}
	})
}

// memTimeInput is <Input type="time" className="w-32">: shown as
// "03:00 AM" with the picker's clock glyph; typing HH:MM or h:mm AM/PM
// and pressing Enter (or leaving) applies it.
func (a *App) memTimeInput(c *ui.Context, p *theme.Palette, sl *memSleep, daily string) {
	a.x2MemTimeInput(c, p, sl, daily) // x2_timeinput.go: Chromium's segmented time field + picker
}

// memNumberRow is one of Memory Sleep's numbers as a row.
func (a *App) memNumberRow(c *ui.Context, p *theme.Palette, d *g3NumDraft, sleep map[string]any, field string, def, lo, hi float64, unit, label, desc string) {
	if nv, ok := sNumberRow(c.Key(field), p, d, label, desc, unit, memNum(sleep[field], def), lo, hi, false, false); ok {
		a.memSleepSet(field, nv)
	}
}

// memSleepAdvanced is Memory Sleep's part of the Advanced fold.
func (a *App) memSleepAdvanced(c *ui.Context, p *theme.Palette, st *memState, sleep map[string]any) {
	T := i18n.T
	s := &st.sl
	days := T("settings.memory.sleep.days", "days")
	slider := func(key, label, desc string, def, lo, hi float64) {
		if nv, ok := sSliderRow(c.Key(key), p, label, desc, memNum(sleep[key], def), lo, hi, 0.01, sPercent); ok {
			a.memSleepSet(key, nv)
		}
	}
	a.memNumberRow(c, p, &s.ttl, sleep, "temporaryTtlDays", 30, 1, 365, days,
		T("settings.memory.sleep.temporaryTtl", "Keep temporary memories"), T("settings.memory.sleep.temporaryTtlDesc", ""))
	a.memNumberRow(c, p, &s.keep, sleep, "archiveRetentionDays", 30, 1, 365, days,
		T("settings.memory.sleep.archiveRetention", "Keep archived memories"), T("settings.memory.sleep.archiveRetentionDesc", ""))
	slider("similarityMergeThreshold", T("settings.memory.sleep.similarityLabel", "Merge threshold"), T("settings.memory.sleep.similarityDesc", ""), 0.95, 0.8, 1)
	llm := truthy(sleep["llmEnabled"])
	if sSwitchRow(c.Key("llmEnabled"), p, T("settings.memory.sleep.useLlm", "Merge borderline duplicates with a model"), "", llm, false) {
		a.memSleepSet("llmEnabled", !llm)
	}
	if llm {
		slider("llmMergeLow", T("settings.memory.sleep.llmLowLabel", "Ask the model from"), T("settings.memory.sleep.llmLowDesc", ""), 0.75, 0.7, 0.99)
		a.memNumberRow(c, p, &s.batch, sleep, "llmBatchSize", 20, 2, 50, "",
			T("settings.memory.sleep.llmBatchSize", "Memories per call"), "")
	}
	dedup := true
	if v, ok := sleep["dedupAcrossUserIds"]; ok && v != nil {
		dedup = truthy(v)
	}
	if sSwitchRow(c.Key("dedupAcrossUserIds"), p, T("settings.memory.sleep.dedupAcrossUserIds", "Remove duplicates across channels"), T("settings.memory.sleep.dedupAcrossUserIdsDesc", ""), dedup, false) {
		a.memSleepSet("dedupAcrossUserIds", !dedup)
	}
}

func (a *App) memSleepArchive(c *ui.Context, p *theme.Palette, st *memState) {
	T := i18n.T
	sl := &st.sl
	if len(sl.archive) == 0 {
		memSmall(c, p, T("settings.memory.sleep.noArchive", "No archived memories."))
		return
	}
	for i, e := range sl.archive {
		ui.Row(c.Key("a"+e.ID)).Gap(sgRowGapX).Justify(ui.SpaceBetween).AlignItems(ui.Center).Padding(sgStep4, 0).Children(func() {
			ui.Column(c).Gap(sgTextY).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, e.Content).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
				ui.Row(c).Wrap().GapX(sgIconX).AlignItems(ui.Center).Children(func() {
					memSmall(c, p, T("settings.memory.sleep.reason."+e.ArchivedReason, e.ArchivedReason)+" · "+memDate(e.ArchivedAt))
					if e.MergedInto != "" {
						final, depth := memFollowChain(sl.chain, e.MergedInto)
						label := "#" + memLast(final, 6)
						if depth <= 1 {
							memSmall(c, p, "→ "+label).Font(theme.FontMono)
						} else {
							t := T("settings.memory.sleep.archiveChain", "", "visible", label, "depth", strconv.Itoa(depth))
							memSmall(c, p, t).Font(theme.FontMono).Tooltip(t)
						}
					}
				})
			})
			if memButton(c.Key("restore"), p, memBtnOutline, memBtnSm, nil, 0, false, T("settings.memory.sleep.restore", "Restore"), false).Clicked() {
				a.memSleepRestore(st, e.ID)
			}
		})
		if i < len(sl.archive)-1 {
			ui.Box(c.Key("ar" + e.ID)).Height(1).Background(p.Border.Alpha(0.6))
		}
	}
	if sl.archiveTotal > memArchivePage {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			memSmall(c, p, T("settings.memory.sleep.archivePage", "", "start", strconv.Itoa(sl.archivePage*memArchivePage+1),
				"end", strconv.Itoa(min((sl.archivePage+1)*memArchivePage, sl.archiveTotal)), "total", strconv.Itoa(sl.archiveTotal)))
			ui.Row(c).Gap(sgIconX).Children(func() {
				if memButton(c.Key("prev"), p, memBtnOutline, memBtnSm, nil, 0, false, "←", sl.archivePage == 0).Clicked() {
					a.memSleepFetchArchive(st, sl.archivePage-1)
				}
				if memButton(c.Key("next"), p, memBtnOutline, memBtnSm, nil, 0, false, "→", (sl.archivePage+1)*memArchivePage >= sl.archiveTotal).Clicked() {
					a.memSleepFetchArchive(st, sl.archivePage+1)
				}
			})
		})
	}
}

// memSleepWords is how a run went and what started it, in words.
func memSleepWords(r *api.MemorySleepRun) (status, trigger string) {
	return i18n.T("settings.memory.sleep.status."+r.Status, r.Status), i18n.T("settings.memory.sleep.trigger."+r.Trigger, r.Trigger)
}

// memSmall is a line of a row's small print.
func memSmall(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
}

// memSleepRun is the row of the cycle itself: how the last one went, or
// how far the running one is, and the buttons to preview or start one.
func (a *App) memSleepRun(c *ui.Context, p *theme.Palette, st *memState) {
	T := i18n.T
	sl := &st.sl
	busy := sl.running || sl.previewing
	bad := func(s string) {
		ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive)
	}
	sgRowFree(c.Key("sleep-run"), p, func() {
		var lr *api.MemorySleepRun
		if sl.status != nil {
			lr = sl.status.LastRun
		}
		switch pr := sl.progress; {
		case sl.running && pr != nil:
			sLabel(c, p, T("settings.memory.sleep.progressTitle", "Running sleep cycle"))
			memSmall(c, p, T("settings.memory.sleep.stage."+pr.stage, pr.stage))
			memSmall(c, p, T("settings.memory.sleep.progressArchived", "", "exact", g3FormatNum(pr.exact), "expired", g3FormatNum(pr.expired),
				"similarity", g3FormatNum(pr.similarity), "llm", g3FormatNum(pr.llmDone)))
		case lr != nil:
			status, trigger := memSleepWords(lr)
			sLabel(c, p, T("settings.memory.sleep.lastCycle", "", "status", status, "trigger", trigger))
			memSmall(c, p, memDate(lr.StartedAt)+" · "+T("settings.memory.sleep.examined", "", "examined", g3FormatNum(lr.Examined), "exact", g3FormatNum(lr.ArchivedExact),
				"expired", g3FormatNum(lr.ArchivedExpired), "similarity", g3FormatNum(lr.ArchivedSimilarity), "llm", g3FormatNum(lr.ArchivedLlm)))
			if lr.InputTokens > 0 || lr.OutputTokens > 0 {
				memSmall(c, p, T("settings.memory.sleep.tokensUsed", "", "input", g3FormatNum(lr.InputTokens), "output", g3FormatNum(lr.OutputTokens)))
			}
			if lr.Error != "" {
				bad(T("settings.memory.sleep.errorPrefix", "", "message", lr.Error))
			}
		default:
			sLabel(c, p, T("settings.memory.sleep.never", "Hasn't run yet"))
		}
		if sl.errMsg != "" {
			bad(sl.errMsg)
		}
		if sl.notice != "" {
			ui.Row(c).Wrap().GapX(sgIconX).AlignItems(ui.Center).Children(func() {
				memSmall(c, p, sl.notice)
				if g5TextLink(c.Key("notice-x"), p, T("common.dismiss", "Dismiss")).Clicked() {
					sl.notice = ""
				}
			})
		}
	}, func() {
		label := T("settings.memory.sleep.preview", "Preview")
		if sl.previewing {
			label = T("settings.memory.sleep.previewing", "Previewing…")
		}
		if memButton(c.Key("preview"), p, memBtnGhost, memBtnSm, nil, 0, false, label, busy).Clicked() {
			a.memSleepPreview(st)
		}
		if sl.running {
			if sButton(c.Key("cancel"), p, btnOutlineSm, T("settings.memory.sleep.cancel", "Cancel"), false).Clicked() {
				if client := a.client; client != nil {
					go func() { _ = client.MemorySleepCancel(a.ctx) }()
				}
			}
			return
		}
		if sButton(c.Key("run"), p, btnOutlineSm, T("settings.memory.sleep.runNow", "Run now"), busy).Clicked() {
			a.memSleepRunNow(st)
		}
	})
}

// memSleepFold is a row that opens onto more: the archive, the past runs.
func (a *App) memSleepFold(c *ui.Context, p *theme.Palette, key, label string, open *bool, onOpen, fn func()) {
	sBlock(c.Key("sleep-"+key), p, func() {
		if sFoldLabel(c.Key(key), p, label, *open, 0) {
			*open = !*open
			if *open && onOpen != nil {
				onOpen()
			}
		}
		if *open {
			ui.Column(c.Key(key + "-body")).Gap(sgStep4).Children(fn)
		}
	}).Gap(sgStep8)
}
