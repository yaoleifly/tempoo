package app

import (
	"archive/zip"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Data section (DataSettings.tsx): Cloud Sync, the backup export
// (with its section picker dialog) and import, then RearviewCard,
// CrystalCard and ThreadBriefCard (settings_data_cards.go).

func init() { settingsPages["data"] = (*App).settingsData }

// dataSExportKeys are the backup's sections, in the dialog's order, with
// their icons.
var dataSExportKeys = []struct {
	key  string
	icon *ui.SVG
}{
	{"settings", siDataSettings},
	{"providers", siDataBot},
	{"threads", siDataMessageSquare},
	{"promptApps", siDataSparkles},
	{"prompts", siDataFileText},
	{"workspaces", siDataFolderOpen},
	{"mcpServers", siDataPlug},
	{"customThemes", siDataPalette},
	{"memories", siDataBrain},
}

type dataSState struct {
	// Cloud Sync
	cloudLoaded, cloudLoading bool
	cloudKnown                bool // cloudSyncEnabled !== null
	cloudEnabled              bool
	cloudDir                  string
	cloudPick                 string // the folder picked while sync is off, sent with Enable
	cloudBusy                 bool

	// Export / import
	exportOpen bool
	exportPres presence
	exclude    map[string]bool // the sections switched off
	exporting  bool
	importing  bool

	// Rearview
	rvLoaded, rvLoading bool
	rvStatus            *api.RearviewStatus
	rvEntries           []api.RearviewEntry
	freezing            bool
	frozenPath          string

	// Crystal and ThreadBrief
	cards map[string]*dataSCfgCard
}

const dataSExportKey = "dataS-export"

// dataSDataState is the section's state; the export picker starts with
// everything selected.
func (a *App) dataSDataState() *dataSState {
	st := pageState[dataSState](&a.sw, "data")
	if st.exclude == nil {
		st.exclude = map[string]bool{}
	}
	if st.cards == nil {
		st.cards = map[string]*dataSCfgCard{}
	}
	return st
}

func (a *App) dataSLoadCloud(st *dataSState) {
	if a.client == nil {
		return
	}
	st.cloudLoading = true
	client := a.client
	go func() {
		s, err := client.CloudSyncState(a.ctx)
		a.update(func() {
			st.cloudLoading, st.cloudLoaded, st.cloudKnown = false, true, true
			if err != nil {
				st.cloudEnabled = false
				return
			}
			st.cloudEnabled = s.Enabled
			if s.Enabled {
				st.cloudPick = "" // the server's own now
			}
			st.cloudDir = ""
			if s.SyncDir != nil {
				st.cloudDir = *s.SyncDir
			}
		})
	}()
}

// dataSAlertBox is the renderer's alert(): a native message box over the
// Settings window.
func (a *App) dataSAlertBox(typ mygo.MessageType, msg string) {
	parent := a.sw.win
	go func() {
		_, _ = mygo.Dialog.Message(mygo.MessageOptions{Parent: parent, Type: typ, Message: msg,
			Buttons: []string{i18n.T("common.ok", "OK")}})
	}()
}

// dataSCloudAction runs the Cloud Sync buttons' steps in order, then
// re-reads the state; a failure is alerted.
func (a *App) dataSCloudAction(st *dataSState, steps ...string) {
	if a.client == nil {
		return
	}
	st.cloudBusy = true
	client, dir := a.client, st.cloudPick
	go func() {
		var err error
		for _, s := range steps {
			if s == "enable" {
				err = client.CloudSyncEnable(a.ctx, dir)
			} else {
				err = client.CloudSync(a.ctx, s)
			}
			if err != nil {
				break
			}
		}
		a.update(func() {
			st.cloudBusy = false
			if err != nil {
				a.dataSAlertBox(mygo.MessageError, "Error: "+err.Error())
			}
			a.dataSLoadCloud(st)
		})
	}()
}

// dataSCloudPicked puts the snapshot in dir: at once when sync is on, else
// with the next Enable.
func (a *App) dataSCloudPicked(st *dataSState, dir string) {
	st.cloudPick = dataSCloudFolder(dir)
	if st.cloudEnabled {
		a.dataSCloudAction(st, "enable", "push-snapshot")
	}
}

// dataSCloudFolder is dir, or AlmaSync in it when dir has a snapshot.json
// that isn't Alma's: the first snapshot would replace it.
func dataSCloudFolder(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "snapshot.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return dir
	}
	var snap struct {
		Version   float64        `json:"version"`
		CreatedAt string         `json:"createdAt"`
		Settings  map[string]any `json:"settings"`
	}
	if err != nil || json.Unmarshal(b, &snap) != nil || snap.Version == 0 || snap.CreatedAt == "" || snap.Settings == nil {
		return filepath.Join(dir, "AlmaSync")
	}
	return dir
}

func (a *App) settingsData(c *ui.Context, p *theme.Palette) {
	st := a.dataSDataState()
	if !st.cloudLoaded && !st.cloudLoading {
		a.dataSLoadCloud(st)
	}
	sgStack(c, func() {
		a.dataSCloudCard(c, p, st)
		a.dataSSharedCardsCard(c, p, st)
		a.dataSManageCard(c, p, st)
		a.dataSRearviewCard(c, p, st)
		a.dataSConfigCard(c, p, st, dataSCrystalSpec)
		a.dataSConfigCard(c, p, st, dataSBriefSpec)
	})
	a.dataSExportDialog(c, p, st)
	a.dataSToaster(c, p)
}

// ---- Cloud Sync ----

func (a *App) dataSCloudCard(c *ui.Context, p *theme.Palette, st *dataSState) {
	T := i18n.T
	sCard(c, p, func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Start).Gap(sgRowGapX).Children(func() {
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, siDataCloud).Size(16.25, 16.25).TextColor(p.Foreground)
					ui.Text(c, T("settings.data.cloudSync", "Cloud Sync")).FontSize(swTitleSize).FontWeight(500).
						LineHeight(swTitleLH / swTitleSize).TextColor(p.Foreground)
				})
				ui.Text(c, T("settings.data.enableCloudSyncDesc", "")).FontSize(textSm).LineHeight(lhSm).
					TextColor(p.MutedForeground).Margin(sgTextY, 0, 0, 0)
				if dir := cmp.Or(st.cloudPick, st.cloudDir); dir != "" {
					ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Margin(sgFieldY, 0, 0, 0).Children(func() {
						ui.Text(c, dir).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(1).MinWidth(0)
						if a.rcRemote() { // another computer's folder isn't one of this one's
							return
						}
						if mgBtn(c.Key("dataS-cloud-dir"), p, btnOpt{V: btnGhost, Icon: siWsFolder, IconOnly: true, Disabled: st.cloudBusy || !st.cloudKnown,
							Label: T("workspace.worktreesDirChoose", "Choose folder…")}).Clicked() {
							a.pickFolder(func(dir string) { a.dataSCloudPicked(st, dir) })
						}
					})
				}
				ui.Text(c, "⚠️ "+T("settings.data.experimentalFeature", "Experimental Feature")).FontSize(textXs).LineHeight(lhXs).
					TextColor(p.MutedForeground).Margin(sgFieldY, 0, 0, 0)
			})
			ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Shrink(0).Children(func() {
				label := T("settings.data.enableCloudSync", "Enable Cloud Sync")
				v := dataSBtnPrimary
				if st.cloudEnabled {
					label, v = T("common.disable", "Disable"), dataSBtnSecondary
				}
				var icon *ui.SVG
				if st.cloudBusy {
					icon = siDataLoader2
				}
				if dataSBtn(c.Key("dataS-cloud-toggle"), p, dataSBtnOpts{v: v, label: label, icon: icon, iconSize: 13, spin: st.cloudBusy,
					disabled: st.cloudBusy || !st.cloudKnown}).Clicked() {
					if st.cloudEnabled {
						a.dataSCloudAction(st, "disable")
					} else {
						a.dataSCloudAction(st, "enable", "push-snapshot")
					}
				}
				if dataSBtn(c.Key("dataS-cloud-refresh"), p, dataSBtnOpts{v: dataSBtnOutline, label: T("common.refresh", "Refresh"),
					disabled: st.cloudBusy || !st.cloudEnabled}).Clicked() {
					a.dataSCloudAction(st, "push-snapshot")
				}
			})
		})
	})
}

// ---- Data Management ----

func (a *App) dataSManageCard(c *ui.Context, p *theme.Palette, st *dataSState) {
	T := i18n.T
	sCard(c, p, func() {
		sH3(c, p, T("settings.data.dataManagement", "Data Management"), 0)
		ui.Row(c).Gap(sgStackY).Children(func() {
			big := func(key string, icon *ui.SVG, label string, busy bool) bool {
				if busy {
					icon = siDataLoader2
				}
				return dataSBtn(c.Key(key), p, dataSBtnOpts{v: dataSBtnOutline, label: label, icon: icon, iconSize: 16.25, spin: busy,
					disabled: busy, col: true}).Grow(1).Basis(0).Clicked()
			}
			if big("dataS-export-btn", siDataDownload, T("settings.data.exportData", "Export Data"), st.exporting) {
				st.exportOpen = true
			}
			if big("dataS-import-btn", siDataUpload, T("settings.data.importData", "Import Data"), st.importing) {
				a.dataSImport(st)
			}
		})
		a.ux25Reclaim(c, p) // ux25_reclaim.go
	})
}

// ---- Export ----

func (a *App) dataSExportDialog(c *ui.Context, p *theme.Palette, st *dataSState) {
	T := i18n.T
	selected := 0
	for _, k := range dataSExportKeys {
		if !st.exclude[k.key] {
			selected++
		}
	}
	closeFn := func() { st.exportOpen = false }
	a.dataSDialog(c, p, dataSExportKey, &st.exportPres, st.exportOpen, 416,
		T("settings.data.selectExportData", "Select Data to Export"), 16.25, 22.75,
		T("settings.data.selectExportDataDesc", ""), closeFn,
		func() {
			ui.Column(c).Padding(sgStep6, sgDialogPad).MinHeight(0).Shrink(1).Children(func() {
				ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Margin(0, 0, sgStep12, 0).Children(func() {
					ui.Text(c, fmt.Sprintf("%d / %d %s", selected, len(dataSExportKeys), T("settings.data.selected", "selected"))).
						FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
					ui.Row(c).Gap(sgStep6).Children(func() {
						small := dataSBtnOpts{v: dataSBtnGhost, h: 26, px: sgStep10, fs: textXs, lh: lhXs}
						small.label = T("settings.data.selectAll", "Select All")
						if dataSBtn(c.Key("dataS-all"), p, small).Clicked() {
							st.exclude = map[string]bool{}
						}
						small.label = T("settings.data.selectNone", "Select None")
						if dataSBtn(c.Key("dataS-none"), p, small).Clicked() {
							for _, k := range dataSExportKeys {
								st.exclude[k.key] = true
							}
						}
					})
				})
				ui.Scroll(c.Key("dataS-export-list")).MaxHeight(360).Shrink(1).Children(func() {
					ui.Column(c).Gap(sgStep6).Children(func() {
						for _, k := range dataSExportKeys {
							if dataSExportOption(c.Key("opt-"+k.key), p, k.icon,
								T("settings.data.exportOption."+k.key, k.key),
								T("settings.data.exportOptionDesc."+k.key, ""), !st.exclude[k.key]).Clicked() {
								st.exclude[k.key] = !st.exclude[k.key]
							}
						}
					})
				})
			})
		},
		func() {
			if dataSBtn(c.Key("dataS-export-cancel"), p, dataSBtnOpts{v: dataSBtnOutline, label: T("common.cancel", "Cancel")}).Clicked() && st.exportOpen {
				closeFn()
			}
			if dataSBtn(c.Key("dataS-export-go"), p, dataSBtnOpts{v: dataSBtnPrimary, label: T("settings.data.export", "Export"),
				icon: siDataDownload, iconSize: 13, disabled: selected == 0}).Clicked() && st.exportOpen {
				a.dataSExport(st)
			}
		})
}

type dataSOptBgKey struct{}

// dataSExportOption is one section of the picker: an icon tile, the
// label over its truncated description and the round check.
func dataSExportOption(c *ui.Context, p *theme.Palette, icon *ui.SVG, label, desc string, on bool) ui.Element {
	b := ui.ButtonBase(c).Padding(sgStep10).Gap(sgStep10).AlignItems(ui.Center).Radius(8.125).Label(label)
	bg, border := p.Background, p.Border
	if on {
		border = p.Primary
		if p.Dark {
			bg = p.Primary.Alpha(0.1)
		} else {
			bg = p.Primary.Alpha(0.05)
		}
	}
	if b.Hovered() {
		bg = p.Muted.Alpha(0.5)
	}
	b.Border(1, border).Background(bg).Transition(colorFade(hoverDuration))
	return b.Children(func() {
		tile := ui.Box(c).Size(26, 26).Radius(6.125).Justify(ui.Center).AlignItems(ui.Center).Shrink(0)
		fg := p.MutedForeground
		if on {
			tile.Background(p.Primary)
			fg = p.PrimaryForeground
		} else {
			tile.Background(p.Muted)
		}
		tile.Children(func() { ui.Icon(c, icon).Size(13, 13).TextColor(fg) })
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Start)
			ui.Text(c, desc).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
		})
		dot := ui.Box(c).Size(16.25, 16.25).Radius(8.125).Justify(ui.Center).AlignItems(ui.Center).Shrink(0)
		if on {
			dot.Border(2, p.Primary).Background(p.Primary)
		} else {
			dot.Border(2, p.MutedForeground.Alpha(0.3))
		}
		dot.Children(func() {
			if on {
				ui.Icon(c, siData3Check).Size(9.75, 9.75).TextColor(p.PrimaryForeground)
			}
		})
	})
}

// dataSExport is handleExportData: the dialog closes, the ZIP of the
// selected sections downloads and a save panel names where it goes.
func (a *App) dataSExport(st *dataSState) {
	if a.client == nil {
		return
	}
	var include []string
	for _, k := range dataSExportKeys {
		if !st.exclude[k.key] {
			include = append(include, k.key)
		}
	}
	st.exportOpen, st.exporting = false, true
	client, parent := a.client, a.sw.win
	go func() {
		data, err := client.ExportData(a.ctx, include)
		if err == nil {
			var path string
			path, err = mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: parent,
				DefaultPath: "alma-backup-" + time.Now().UTC().Format("2006-01-02") + ".zip",
				Filters:     []mygo.FileFilter{{Name: "ZIP", Extensions: []string{"zip"}}}})
			if err == nil && path != "" {
				err = os.WriteFile(path, data, 0o644)
			}
		}
		a.update(func() {
			st.exporting = false
			if err != nil {
				a.dataSAlertBox(mygo.MessageError, i18n.T("settings.data.exportFailed", "Export failed")+": "+err.Error())
			}
		})
	}()
}

// ---- Import ----

// dataSImportFiles are the sections a backup ZIP holds as <name>.json.
var dataSImportFiles = []string{"providers", "threads", "promptApps", "prompts", "workspaces", "mcpServers", "customThemes", "memories", "settings"}

// dataSReadBackup turns a backup file into the import body: a ZIP's
// manifest version and section files, or a legacy JSON backup as is.
func dataSReadBackup(path string, raw []byte) (map[string]any, error) {
	if !strings.HasSuffix(strings.ToLower(path), ".zip") {
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			return nil, err
		}
		return body, nil
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, err
	}
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	read := func(name string) (any, bool, error) {
		f := files[name]
		if f == nil {
			return nil, false, nil
		}
		r, err := f.Open()
		if err != nil {
			return nil, false, err
		}
		defer r.Close()
		b, err := io.ReadAll(r)
		if err != nil {
			return nil, false, err
		}
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			return nil, false, err
		}
		return v, true, nil
	}
	data := map[string]any{}
	body := map[string]any{"version": 1, "data": data}
	if m, ok, err := read("manifest.json"); err != nil {
		return nil, err
	} else if ok {
		if mm, _ := m.(map[string]any); mm != nil {
			body["version"] = mm["version"]
		}
	}
	for _, name := range dataSImportFiles {
		v, ok, err := read(name + ".json")
		if err != nil {
			return nil, err
		}
		if ok {
			data[name] = v
		}
	}
	return body, nil
}

func dataSImportSummary(r *api.ImportResults) string {
	line := func(name string, n api.ImportCount) string {
		return fmt.Sprintf("%s: %d imported, %d skipped", name, n.Imported, n.Skipped)
	}
	settings := "not imported"
	if r.Settings.Imported {
		settings = "imported"
	}
	return strings.Join([]string{
		line("Providers", r.Providers),
		line("Threads", r.Threads),
		line("Prompt Apps", r.PromptApps),
		line("Prompts", r.Prompts),
		line("Workspaces", r.Workspaces),
		line("MCP Servers", r.MCPServers),
		line("Custom Themes", r.CustomThemes),
		line("Memories", r.Memories),
		"Settings: " + settings,
	}, "\n")
}

// dataSImport is handleImportData: an open panel for a .zip or .json
// backup, the import, then its summary (or the failure) in a message box.
func (a *App) dataSImport(st *dataSState) {
	if a.client == nil || st.importing {
		return
	}
	client, parent := a.client, a.sw.win
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: parent,
			Filters: []mygo.FileFilter{{Name: "Backup Files", Extensions: []string{"zip", "json"}}}})
		if err != nil || len(paths) == 0 {
			return // cancelled
		}
		a.update(func() { st.importing = true })
		var res *api.ImportResults
		raw, err := os.ReadFile(paths[0])
		if err == nil {
			var body map[string]any
			if body, err = dataSReadBackup(paths[0], raw); err == nil {
				res, err = client.ImportData(a.ctx, body)
			}
		}
		a.update(func() {
			st.importing = false
			if err != nil {
				a.dataSAlertBox(mygo.MessageError, i18n.T("settings.data.importFailed", "Import failed")+": "+err.Error())
				return
			}
			a.dataSAlertBox(mygo.MessageInfo, i18n.T("settings.data.importSuccess", "Import successful")+"\n\n"+dataSImportSummary(res))
			st.rvLoaded, st.cloudLoaded = false, false
		})
	}()
}

// ---- Buttons ----

type dataSBtnVariant int

const (
	dataSBtnPrimary dataSBtnVariant = iota
	dataSBtnSecondary
	dataSBtnOutline
	dataSBtnGhost
)

// dataSBtnOpts is an mgBtn with an optional leading icon (h ≤26.5 is the
// small size), or with col the tall icon-over-label tile. The other
// geometry fields are kept for old call sites and ignored: a text button
// has one shape.
type dataSBtnOpts struct {
	v            dataSBtnVariant
	label        string
	icon         *ui.SVG
	iconSize     float32
	spin         bool
	disabled     bool
	h, px, gap   float32
	fs, lh       float32
	fg           ui.Color
	hasFg        bool
	col          bool
	weight       int
	iconGapExtra float32 // the icon's own mr-*
}

func dataSBtn(c *ui.Context, p *theme.Palette, o dataSBtnOpts) ui.Element {
	v := btnOutline
	switch o.v {
	case dataSBtnPrimary:
		v = btnPrimary
	case dataSBtnGhost:
		v = btnGhost
	}
	if !o.col { // a text button: mgBtn, like every other
		return mgBtn(c, p, btnOpt{V: v, Sm: o.h > 0 && o.h <= 26.5, Icon: o.icon, Spin: o.spin, Label: o.label, Disabled: o.disabled})
	}
	// "h-auto py-4 flex-col": an icon tile over its label, in mgBtn's
	// fills and corners.
	b := ui.ButtonBase(c).Column().Padding(sgStep6, sgButtonX).Gap(sgStep6).Radius(radiusSm).Justify(ui.Center).AlignItems(ui.Center).
		Label(o.label).Disabled(o.disabled)
	hovered := b.Hovered() && !o.disabled
	bg, fg := btnColors(p, v, hovered)
	b.Background(bg)
	mgPress(b, .98, b.Pressed() && !o.disabled)
	b.Transition(colorFade(hoverDuration))
	return b.Children(func() {
		if o.icon != nil {
			ic := ui.Icon(c, o.icon).Size(o.iconSize, o.iconSize).TextColor(fg).Shrink(0)
			if o.spin {
				ic.SpinningOf(b, "spin", 900*time.Millisecond)
			}
		}
		ui.Text(c, o.label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(fg).MaxLines(1)
	})
}
