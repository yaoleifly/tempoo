package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// btnGuardSkip are the files that draw on purpose in another style: the
// retro window themes and the games, which bevel their own buttons.
var btnGuardSkip = regexp.MustCompile(`(_test\.go$|^gwmine_|^lz_winxp|^wx_longhorn|^w3_retro|^sl_winscreen|^z6r)`)

// btnGuardFill is what a hand-rolled text button paints itself with.
var btnGuardFill = regexp.MustCompile(`p\.(Primary|Destructive)(\.Alpha\(|\.Mix\(|\))|Background\(p\.Muted\.Alpha|Border\(1, p\.(Border|Input)\)|hoverFill\(p\)|p\.Input\.Alpha|outlineSurface\(|g3OutlineLook\(|agOutlineLook\(|qwPaOutline\(|gwlOutline\(`)

// btnGuardAllow are ButtonBases that paint with those colours and are not
// text buttons (rows, segmented controls, chips, tabs) — "file.go:func".
var btnGuardAllow = map[string]bool{
	"hdc_swarm.go:hdcSwarmHead":                       true, // the panel's tabs
	"hds_by_computer.go:hdsComputerHead":              true,
	"lg_barracks.go:lgUnitRow":                        true,
	"lg_battle.go:lgMemberCard":                       true,
	"lg_battle.go:lgPerkDialog":                       true,
	"lg_battle.go:lgPill":                             true,
	"lg_page.go:lgSlotCard":                           true,
	"a1_main.go:a1MsgErrorBox":                        true,
	"a2_modelpick.go:a2PickGate":                      true,
	"ap_preview_office.go:apPptRail":                  true,
	"artifacts_browser.go:artBrowserBar":              true,
	"artifacts_diff.go:artDiffItem":                   true,
	"artifacts_files_preview.go:artPreviewHeader":     true,
	"artifacts_git_branch.go:artGBranchGroup":         true,
	"artifacts_git_detail.go:artGStatList":            true,
	"artifacts_git_sections.go:artGCommitItem":        true,
	"bd_page.go:bdAddCard":                            true,
	"bd_page.go:bdAgentChips":                         true,
	"bd_page.go:agentModelSelect":                     true,
	"bp_view.go:bpServerControls":                     true,
	"br_oa_providers.go:brOaCopAccountRow":            true,
	"c1_art_ppt.go:c1ArtPptLayerRow":                  true,
	"c1_art_ppt.go:c1ArtPptSub":                       true,
	"chatview_date.go:cvDateSections":                 true,
	"chatview_harness.go:cvHarnessAttemptCard":        true,
	"chatview_harness.go:cvHarnessSprint":             true,
	"chatview_indicators.go:cvGoalLoop":               true,
	"chatview_team.go:cvTeamGhostIcon":                true,
	"chatview_team.go:cvTeamHitRow":                   true,
	"chatview_team.go:cvTeamInviteBlock":              true,
	"chatview_title.go:cvMeta":                        true,
	"chatview_updater.go:cvUpdateBadgeButton":         true,
	"composer.go:cmpSubmitButton":                     true,
	"composer_caps.go:cmpSkillRow":                    true,
	"composer_caps.go:cmpToolCell":                    true,
	"composer_model.go:cmpModelRow":                   true,
	"composer_workspace.go:cmpWsRow":                  true,
	"d1_hds_browse.go:d1HdsFolderRow":                 true,
	"fa1_media.go:fa1DataDownload":                    true,
	"hdc_bars.go:hdcPromptOption":                     true,
	"hdc_rewind.go:hdcRewindList":                     true,
	"hdc_rewind.go:hdcRewindOptions":                  true,
	"hdc_subagents.go:hdcSubagentPrompt":              true,
	"hdc_subagents.go:hdcSubagentRow":                 true,
	"hds_accounts.go:hdsAccountChip":                  true,
	"hds_dialogs.go:hdsNewWorkspaceDialog":            true,
	"hds_dialogs.go:hdsSessionTitles":                 true,
	"hds_folder_browse.go:hdsBrowseBody":              true,
	"hds_folder_browse.go:hdsPathBar":                 true,
	"messages_row.go:msgCompaction":                   true,
	"messages_tool_text.go:msgArtifactIndicator":      true,
	"n1_team.go:n1TeamModelCombo":                     true,
	"n3a_herdrcards.go:n3aHerdrCard":                  true,
	"n3a_reply.go:n3aReplyQuote":                      true,
	"pj_crystal.go:pjCrystalDialog":                   true,
	"pj_crystal.go:pjDockRow":                         true,
	"pj_listpicker.go:pjSelect":                       true,
	"pj_snippet.go:pjBundleDialog":                    true,
	"quota_glance.go:quotaMarks":                      true,
	"qw_pa_editor.go:qwPaPlaceholderEditor":           true,
	"qw_pa_history.go:qwPaHistCard":                   true,
	"qw_pa_runner.go:tileChrome":                      true,
	"qw_pa_runner.go:uploader":                        true,
	"qw_share.go:qwShareRow":                          true,
	"rc_host.go:rcHostBar":                            true,
	"recovery_chip.go:msgRecovery":                    true,
	"settings_agents.go:agModelSelector":              true,
	"settings_appshots.go:g4SelectTrigger":            true,
	"settings_channels.go:chChannelCombo":             true,
	"settings_channels.go:chModelPopover":             true,
	"settings_channels.go:chSelect":                   true,
	"settings_channels.go:chTelegramDetected":         true,
	"settings_channels_email.go:chEmailInbox":         true,
	"settings_data.go:dataSExportOption":              true,
	"settings_general.go:appIconChoice":               true,
	"settings_general.go:modelSelector":               true,
	"settings_kit.go:sCheckbox":                       true,
	"settings_kit.go:sLink":                           true,
	"settings_mcp_dialogs.go:mcDialogs":               true,
	"settings_memory_embed.go:memEmbedPopover":        true,
	"settings_memory_embed.go:memEmbedSelector":       true,
	"settings_mobilerelay.go:mobileRelayLinkButton":   true,
	"settings_network.go:netSCheckRow":                true,
	"settings_plugins_dialogs.go:plDialogs":           true,
	"settings_plugins_view.go:plChip":                 true,
	"settings_plugins_view.go:plDetails":              true,
	"settings_plugins_view.go:plInstErrNote":          true,
	"settings_providers_detail.go:provTextLink":       true,
	"settings_providers_widgets.go:provIconPicker":    true,
	"settings_providers_widgets.go:provModelCombobox": true,
	"settings_providers_widgets.go:provPickList":      true,
	"settings_team.go:teamMembers":                    true,
	"settings_themeconfig_editor.go:colorPicker":      true,
	"settings_themeconfig_editor.go:tcColorGroup":     true,
	"settings_themeconfig_editor.go:tcSelect":         true,
	"settings_themeconfig_editor.go:tcSimpleMode":     true,
	"settings_ui_font.go:uiSFontCombo":                true,
	"sidebar.go:sbArmedDelete":                        true, // sized to a 28px row
	"sidebar_gtd.go:sbGtdHeader":                      true,
	"sidebar_gtd.go:sbGtdSelectHeader":                true,
	"sidebar_personal.go:sbPersonalCard":              true,
	"sidebar_project.go:sbPinnedRow":                  true,
	"sidebar_project.go:sbPluginBadge":                true,
	"sidebar_project.go:sbProjSelectRow":              true,
	"sidebar_sbmo.go:sbmoPluginBadge":                 true,
	"src_resources.go:srcResourcesTrigger":            true,
	"src_sources.go:srcSourcesList":                   true,
	"sz_handoff.go:szHoCheckbox":                      true,
	"t2_listpad.go:t2ShareCheckbox":                   true,
	"td_today.go:tdFileChip":                          true,
	"tk_quote.go:tkQuoteCardOf":                       true,
	"ux18_search.go:psList":                           true,
	"w5_resources.go:w5CardShell":                     true,
	"w6_tooloutput.go:w6Result":                       true,
}

// Every text button draws through mgBtn (settings_kit.go). The About
// page's Downloading… sat beside Check for updates with another corner
// radius and grey because it was a hand-rolled copy the redesign never
// reached; a new ButtonBase that fills itself and holds a label fails here
// until it uses mgBtn, or is listed above as not a text button.
func TestButtonsDrawThroughMgBtn(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	fs := token.NewFileSet()
	seen := map[string]bool{}
	var bad []string
	for _, f := range files {
		if btnGuardSkip.MatchString(f) {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		af, err := parser.ParseFile(fs, f, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			body := string(src[fs.Position(fd.Body.Pos()).Offset:fs.Position(fd.Body.End()).Offset])
			for i := 0; ; {
				j := strings.Index(body[i:], "ButtonBase(")
				if j < 0 {
					break
				}
				k := i + j
				end := min(k+900, len(body))
				if chain := body[k:end]; btnGuardFill.MatchString(chain) && strings.Contains(chain, "Text(") {
					key := f + ":" + fd.Name.Name
					seen[key] = true
					if !btnGuardAllow[key] {
						bad = append(bad, key)
					}
					break
				}
				i = k + len("ButtonBase(")
			}
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("hand-rolled text buttons (draw them with mgBtn/sButton/sButtonIcon, or allow-list what is not a text button):\n  %s", strings.Join(bad, "\n  "))
	}
	for k := range btnGuardAllow {
		if !seen[k] {
			t.Errorf("btnGuardAllow lists %s, which no longer paints a button: drop it", k)
		}
	}
}
