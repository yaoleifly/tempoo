package app

// FilePreview.tsx: the header (path and actions) over the open file — the
// code view, markdown (preview, source, edit), images (zoom, rotate, pan)
// and the placeholder states.

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// artPreview is the preview column.
func (a *App) artPreview(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.files
	v := &st.view
	if v.path == "" {
		if s.explorerCollapsed {
			ui.Row(c.Key("art-pv-bar")).Height(26).Shrink(0).FillWidth().Padding(0, 6.5).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				if (artFIBtn{size: 19.5, radius: radiusSm, icon: 13, fg: p.MutedForeground, hoverFg: p.Foreground}).
					build(c.Key("pv-open-ex"), p, artFIPanelLeftOpen, i18n.T("artifactsUi.showExplorer", "Show explorer")).Clicked() {
					a.artSetExplorerCollapsed(s, false)
				}
			})
		}
		artCentered(c.Key("art-pv-empty"), func() {
			ui.Text(c, i18n.T("artifactsUi.selectFileToPreview", "Select a file to preview")).FontSize(textSm).
				LineHeight(lhSm).TextColor(p.MutedForeground).Unselectable()
		})
		return
	}
	a.c1ArtStreamView(s) // c1_art_stream.go: the text being written
	a.artPreviewHeader(c, p, s)
	switch {
	case v.missing:
		a.artMissing(c, p, s)
	case v.loading:
		artCentered(c.Key("art-pv-loading"), func() {
			ic := ui.Icon(c, artFILoader2).Size(19.5, 19.5).TextColor(p.MutedForeground)
			ic.TransformOrigin(0.5, 0.5).Spinning("spin", time.Second)
		})
	case v.err != "":
		artCentered(c.Key("art-pv-err"), func() {
			ui.Text(c, v.err).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).MaxWidth(280).TextAlign(ui.Center)
			b := mgBtn(c.Key("pv-retry"), p, btnOpt{V: btnOutline, Sm: true, Label: i18n.T("common.retry", "Retry")}).
				Margin(8.125, 0, 0, 0)
			if b.Clicked() {
				a.artLoadFile(s, v.path, v.unlimited)
			}
		})
	case v.kind == artKindImage && v.img != nil:
		a.artImageView(c, p, s)
	case v.kind == artKindText && v.tooLarge():
		a.artLargeFile(c, p, s)
	case v.kind == artKindText && v.content != nil:
		if v.content.Truncated {
			ui.Row(c.Key("art-pv-trunc")).Shrink(0).FillWidth().Padding(4.875, 9.75).
				Background(ui.Hex("#c8a986").Alpha(0.1)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				fg := ui.Hex("#b08b70")
				if p.Dark {
					fg = ui.Hex("#d3bf95")
				}
				ui.Text(c, w1TruncatedNotice(v.content.Size)).
					FontSize(11).LineHeight(1.4).TextColor(fg)
			})
		}
		modeKey := "code"
		switch {
		case st.editing:
			modeKey = "edit"
		case v.content.Content == "":
			modeKey = "empty"
		case artIsMarkdown(v.path) && !st.mdCode && !a.c1ArtViewStreaming(v):
			modeKey = "md"
		case artIsDelimited(v.path) && !st.mdCode && !a.c1ArtViewStreaming(v):
			modeKey = "csv"
		}
		pane := ui.Column(c.Key("art-pv-mode")).Grow(1).FillWidth().MinHeight(0)
		mcContentSwap(c, pane, v.path+"|"+modeKey)
		pane.Children(func() {
			switch modeKey {
			case "edit":
				a.artEditor(c, p, s)
			case "empty":
				artCentered(c.Key("art-pv-none"), func() {
					ui.Icon(c, artFIFileCode).Size(39, 39).TextColor(p.MutedForeground.Alpha(0.5)).Margin(0, 0, 6.5, 0)
					ui.Text(c, i18n.T("artifactsUi.noContent", "No content")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				})
			case "md":
				a.artMarkdownView(c, p, s)
			case "csv":
				a.ux23CsvView(c, p, s) // ux23_csv.go
			default:
				a.artCodeView(c, p, s)
			}
		})
	case a.apHasPreview(v.kind):
		a.apFilePreview(c, p, s) // ap_preview.go
	case v.kind == artKindDir:
		artCentered(c.Key("art-pv-dir"), func() {
			ui.Icon(c, artFIFolder).Size(39, 39).TextColor(p.MutedForeground.Alpha(0.5)).Margin(0, 0, 9.75, 0)
			ui.Text(c, i18n.T("artifactsUi.folderCannotPreview", "Folders can't be previewed here")).FontSize(textSm).FontWeight(500).
				LineHeight(lhSm).TextColor(p.MutedForeground)
			if !webFileUI && !a.artWorkspaceIsRemote(s) && w1ShowReveal(s, v, false) {
				b := mgBtn(c.Key("pv-open-dir"), p, btnOpt{V: btnOutline, Sm: true, Label: mxDirActionLabel(v.path)}).
					Margin(9.75, 0, 0, 0)
				if b.Clicked() {
					target := v.path
					if !c1ArtIsAbs(target) && s.wsPath != "" {
						target = filepath.Join(s.wsPath, filepath.FromSlash(target))
					}
					mxOpenDirOrReveal(target)
				}
			} else if !c1ArtIsAbs(v.path) {
				b := mgBtn(c.Key("pv-show-dir"), p, btnOpt{V: btnOutline, Sm: true, Label: i18n.T("artifactsUi.missingFileShowFiles", "Show files")}).
					Margin(9.75, 0, 0, 0)
				if b.Clicked() {
					a.artRevealPath(s, v.path)
				}
			}
		})
	case v.kind != artKindText && v.kind != artKindImage:
		artCentered(c.Key("art-pv-unsup"), func() {
			ui.Icon(c, artFIFileQuestion).Size(39, 39).TextColor(p.MutedForeground.Alpha(0.5)).Margin(0, 0, 9.75, 0)
			ui.Text(c, i18n.T("artifactsUi.previewUnavailable", "Preview unavailable")).FontSize(textSm).FontWeight(500).
				LineHeight(lhSm).TextColor(p.MutedForeground)
			base := path.Base(strings.ReplaceAll(v.path, "\\", "/"))
			if i := strings.LastIndexByte(base, '.'); i > 0 && i < len(base)-1 {
				ui.Text(c, i18n.T("artifactsUi.fileTypeNotSupported", "File type .{{extension}} is not supported", "extension", strings.ToLower(base[i+1:]))).
					FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(3.25, 0, 0, 0)
			}
			if webFileUI && !v.missing && v.path != "" {
				b := mgBtn(c.Key("pv-download-unsup"), p, btnOpt{V: btnOutline, Sm: true, Label: webDownloadLabel()}).
					Margin(9.75, 0, 0, 0)
				if b.Clicked() {
					a.webDownloadArtFile(s, v.path)
				}
			} else if a.artCanReveal(s) && w1ShowReveal(s, v, false) && (!a.artWorkspaceIsRemote(s) || !artIsBundleExt(v.path)) {
				b := mgBtn(c.Key("pv-reveal-unsup"), p, btnOpt{V: btnOutline, Sm: true, Label: artRevealLabel()}).
					Margin(9.75, 0, 0, 0)
				if b.Clicked() {
					a.c1ArtReveal(s, v.path)
				}
			}
		})
	}
	a.tkFileQuote(c, p, s) // QuotePopup over a selection (tk_quote.go)
}

// artCentered is a flex-1 column centring its children.
func artCentered(c *ui.Context, fn func()) {
	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).Padding(13).Children(fn)
}

// artPreviewHeader is the path row and its buttons.
func (a *App) artPreviewHeader(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.files
	v := &st.view
	md := (artIsMarkdown(v.path) || artIsDelimited(v.path)) && v.kind == artKindText && !a.c1ArtViewStreaming(v)
	btn := artFIBtn{size: 16.25, radius: radiusXs, icon: 11.375, fg: p.MutedForeground, hoverFg: p.Foreground}
	ui.Row(c.Key("art-pv-head")).Height(26).Shrink(0).FillWidth().Padding(0, 9.75).Gap(6.5).AlignItems(ui.Center).
		Background(a.c1ArtHeadBg(p, v)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Clip().Children(func() {
		if s.explorerCollapsed {
			if btn.build(c.Key("pv-open-ex"), p, artFIPanelLeftOpen, i18n.T("artifactsUi.showExplorer", "Show explorer")).Clicked() {
				a.artSetExplorerCollapsed(s, false)
			}
		}
		ui.Text(c, c1ArtShowPath(v.path)).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
			SingleLine().Grow(1).Shrink(1).MinWidth(0).Ellipsis("…").Tooltip(v.path)
		a.c1ArtHeadBadges(c, p, v) // c1_art_view.go: Writing, External
		ready := v.content != nil && !v.missing && !v.loading
		if md && ready && !st.editing {
			a.artMdSegment(c, p, s)
			if artIsMarkdown(v.path) && !st.mdCode {
				a.mdoButton(c, p, st, btn) // i955_outline.go
			}
		}
		if md && ready && s.wsID != "" && a.c1ArtEditable(v) {
			if st.editing {
				if st.saveErr != "" {
					ui.Text(c, st.saveErr).FontSize(11).TextColor(p.Destructive).MaxWidth(220).NoWrap().Ellipsis("…").Shrink(0)
				}
				cb := ui.ButtonBase(c.Key("pv-cancel")).Radius(radiusMd).Padding(1.625, 6.5).Shrink(0)
				cfg := p.MutedForeground
				if cb.Hovered() {
					cb.Background(rowHover(p))
					cfg = p.Foreground
				}
				cb.Children(func() {
					ui.Text(c, i18n.T("common.cancel", "Cancel")).FontSize(textXs).LineHeight(lhXs).TextColor(cfg)
				})
				if cb.Clicked() {
					st.editing, st.saveErr = false, ""
				}
				sb := ui.ButtonBase(c.Key("pv-save")).Radius(radiusMd).Padding(1.625, 6.5).Gap(3.25).AlignItems(ui.Center).
					Shrink(0).Background(p.Primary.Alpha(0.15)).Disabled(st.saving)
				sb.Children(func() {
					icon := artFISave
					if st.saving {
						icon = artFILoader2
					}
					ic := ui.Icon(c, icon).Size(9.75, 9.75).TextColor(p.Primary)
					if st.saving {
						ic.TransformOrigin(0.5, 0.5).Spinning("spin", time.Second)
					}
					ui.Text(c, i18n.T("artifactsUi.save", "Save")).FontSize(textXs).LineHeight(lhXs).TextColor(p.Primary)
				})
				if sb.Clicked() {
					a.artSaveDraft(s)
				}
			} else {
				eb := ui.ButtonBase(c.Key("pv-edit")).Height(18.25).Radius(radiusMd).Border(1, p.Border).Padding(0, 6.5).
					Gap(3.25).AlignItems(ui.Center).Shrink(0).Label(i18n.T("artifactsUi.edit", "Edit")).
					Tooltip(i18n.T("artifactsUi.editFile", "Edit this file (Cmd/Ctrl+S to save)"))
				efg := p.MutedForeground
				if eb.Hovered() {
					eb.Background(rowHover(p))
					efg = p.Foreground
				}
				eb.Children(func() {
					ui.Icon(c, artFIPencil).Size(9.75, 9.75).TextColor(efg)
					ui.Text(c, i18n.T("artifactsUi.edit", "Edit")).FontSize(textXs).LineHeight(lhXs).TextColor(efg).NoWrap()
				})
				if eb.Clicked() {
					st.editing, st.draft, st.saveErr = true, v.content.Content, ""
				}
			}
		}
		if !st.editing && !v.missing && a.c1ArtInWorkspace(v) {
			if btn.build(c.Key("pv-locate"), p, artFILocateFixed, i18n.T("artifactsUi.locateInExplorer", "Locate in file tree")).Clicked() {
				a.artRevealPath(s, v.path)
			}
		}
		showsSource := v.kind == artKindText && (!md || st.mdCode) && !st.editing
		if showsSource {
			w := btn
			w.active = st.wrap
			b := w.build(c.Key("pv-wrap"), p, artFIWrapText, w1WrapLabel())
			if b.Clicked() || b.Shortcut(ui.Alt, ui.KeyZ) {
				st.wrap = !st.wrap
				artPrefSet("alma.filePreview.wordWrap", st.wrap)
			}
		}
		if artIsHTML(v.path) && !st.editing && !v.missing && !a.c1ArtViewStreaming(v) && (!a.c1ArtInWorkspace(v) || s.wsID != "") {
			if btn.build(c.Key("pv-globe"), p, artFIGlobe, i18n.T("artifactsUi.openInBuiltInBrowser", "Open in built-in browser")).Clicked() {
				if !a.c1ArtInWorkspace(v) { // a page outside the workspace: its own folder served (Discord, Lifesign)
					a.artOpenAbsHTML(v.path)
				} else {
					a.artSetTab(artTabPreview)
					a.artBrowserOpenHTML(s, v.path)
				}
			}
		}
		if webFileUI && !st.editing && !v.missing && v.path != "" && v.kind != artKindDir {
			if btn.build(c.Key("pv-download"), p, apIDownload, webDownloadLabel()).Clicked() {
				a.webDownloadArtFile(s, v.path)
			}
		} else if a.artCanReveal(s) && w1ShowReveal(s, v, st.editing) && (!a.artWorkspaceIsRemote(s) || (v.kind != artKindDir && !artIsBundleExt(v.path))) { // FilePreview: revealTarget && !isEditing && !missing
			if btn.build(c.Key("pv-reveal"), p, artFIFolderOpen, artRevealLabel()).Clicked() {
				a.c1ArtReveal(s, v.path)
			}
		}
		if !st.editing {
			if btn.build(c.Key("pv-close"), p, artFIX, i18n.T("artifactsUi.closeFile", "Close file")).Clicked() {
				a.artUserCloseFile(s)
			}
		}
	})
}

// artMdSegment is markdown's Preview | Code.
func (a *App) artMdSegment(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.files
	row := ui.Row(c.Key("pv-seg")).Height(18.25).Shrink(0).Border(1, p.Border).Radius(radiusMd).Clip().AlignItems(ui.Stretch)
	pill := mcBeginPill(row, radiusMd-1, p.Muted, false)
	row.Children(func() {
		seg := func(key string, icon *ui.SVG, label string, on bool) bool {
			b := ui.ButtonBase(c.Key(key)).Padding(0, 6.5).Gap(3.25).AlignItems(ui.Center).Label(label)
			under := pill.item(b, on)
			fg := p.MutedForeground
			switch {
			case on:
				if !under {
					b.Background(p.Muted)
				}
				fg = p.Foreground
			case b.Hovered():
				b.Background(rowHover(p))
				fg = p.Foreground
			}
			fg = fadeColor(b, fgKey{}, fg, hoverDuration)
			b.Transition(colorFade(hoverDuration)).Children(func() {
				ui.Icon(c, icon).Size(9.75, 9.75).TextColor(fg)
				ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).NoWrap()
			})
			return b.Clicked()
		}
		if seg("seg-preview", artFIEye, i18n.T("artifactsUi.preview", "Preview"), !st.mdCode) {
			st.mdCode = false
		}
		if seg("seg-code", artFICode, i18n.T("artifactsUi.code", "Code"), st.mdCode) {
			st.mdCode = true
		}
	})
	pill.end(c, row)
}

// artSaveDraft writes the draft back.
func (a *App) artSaveDraft(s *artState) {
	st := &s.files
	if st.saving || s.cl(a) == nil {
		return
	}
	st.saving, st.saveErr = true, ""
	c, id, pth, draft := s.cl(a), s.wsID, st.view.path, st.draft
	go func() {
		ctx, cancel := context.WithTimeout(artCtx(a), 30*time.Second)
		defer cancel()
		err := c.ArtSaveFile(ctx, id, pth, draft)
		a.update(func() {
			st.saving = false
			if err != nil {
				st.saveErr = err.Error()
				return
			}
			st.editing = false
			if st.view.path == pth && st.view.content != nil {
				cp := *st.view.content
				cp.Content = draft
				st.view.content = &cp
			}
		})
	}()
}

// artEditor is the markdown source editor: Cmd+S saves, Escape cancels.
func (a *App) artEditor(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.files
	ta := ui.TextAreaBase(c.Key("art-pv-editor"), &st.draft).Grow(1).FillWidth().MinHeight(0).Padding(13).
		Font(theme.FontMono).FontSize(textBody).LineHeight(1.5).TextColor(p.Foreground).Background(p.Background)
	ta.OnTextKey(func(k ui.TextKey) bool {
		switch {
		case k.Key == ui.KeyS && (k.Mods == ui.Super || k.Mods == ui.Ctrl):
			a.artSaveDraft(s)
			return true
		case k.Key == ui.KeyEscape && k.Mods == 0:
			st.editing, st.saveErr = false, ""
			return true
		}
		return false
	})
}

// artMissing is the deleted-file state.
func (a *App) artMissing(c *ui.Context, p *theme.Palette, s *artState) {
	artCentered(c.Key("art-pv-missing"), func() {
		ui.Icon(c, artFIFileX).Size(26, 26).TextColor(p.MutedForeground.Alpha(0.5)).Margin(0, 0, 4.875, 0)
		ui.Text(c, i18n.T("artifactsUi.missingFileTitle", "File no longer exists")).FontSize(textBody).FontWeight(500).
			TextColor(p.Foreground.Alpha(0.85))
		ui.Text(c, i18n.T("artifactsUi.missingFileHint", "It may have been moved, renamed or deleted.")).FontSize(textXs).
			LineHeight(lhXs).TextColor(p.MutedForeground).MaxWidth(280).TextAlign(ui.Center)
		b := mgBtn(c.Key("pv-show-files"), p, btnOpt{V: btnOutline, Sm: true, Label: i18n.T("artifactsUi.missingFileShowFiles", "Show files")}).
			Margin(8.125, 0, 0, 0)
		if b.Clicked() {
			a.artCloseFile(s)
			a.artSetExplorerCollapsed(s, false)
		}
	})
}

// artLargeFile is LargeFileWarning.
func (a *App) artLargeFile(c *ui.Context, p *theme.Palette, s *artState) {
	v := &s.files.view
	artCentered(c.Key("art-pv-large"), func() {
		ui.Icon(c, artFIFileWarning).Size(39, 39).TextColor(p.MutedForeground.Alpha(0.5)).Margin(0, 0, 9.75, 0)
		ui.Text(c, w1LargeTitle(v.content.Size)).FontSize(textSm).
			FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
		ui.Text(c, i18n.T("artifactsUi.largeFileHint", "Previewing it may be slow.")).FontSize(textXs).LineHeight(lhXs).
			TextColor(p.MutedForeground).MaxWidth(280).TextAlign(ui.Center).Margin(3.25, 0, 0, 0)
		b := mgBtn(c.Key("pv-load-anyway"), p, btnOpt{V: btnOutline, Sm: true, Label: i18n.T("artifactsUi.previewAnyway", "Preview anyway")}).
			Margin(9.75, 0, 0, 0)
		if b.Clicked() {
			v.content = nil
			a.artLoadFile(s, v.path, true)
		}
	})
}

func artSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return strconv.FormatInt(n, 10) + " B"
}

// ---- markdown ----

// artMdOptions is the preview's prose theme (13px at 1.4, github code).
func (a *App) artMdOptions(p *theme.Palette, s *artState) *markdown.Options {
	st := &s.files
	codeFont := a.uiCodeFont()
	if st.mdSet && st.mdDark == p.Dark && st.mdBg == p.Background && st.md.Theme != nil && st.md.Theme.CodeFont == codeFont && a.w1MdFresh(s) {
		return &st.md
	}
	st.mdSet, st.mdDark, st.mdBg = true, p.Dark, p.Background
	th := markdown.DefaultTheme(p.UI())
	th.FontSize = textBody
	th.CodeFont = codeFont
	th.LineHeight = 1.4
	th.CodeLineHeight = 16.25 / textSm
	th.Text, th.Muted, th.Link, th.Strong = p.Foreground, p.MutedForeground, p.Primary, p.Foreground
	th.StrongWeight = 600
	th.CodeSize = textSm / textBody
	th.BlockSpacing = 1
	th.ItemSpacing = 0
	th.InsideMarkers = true
	th.Marker = p.Foreground
	th.ListPadding = 0.5
	th.ListItemPadding = 0.25
	th.Headings[0] = markdown.HeadingStyle{Size: 1.875, Weight: 600, Top: 0, Bottom: 0.5}
	th.Headings[1] = markdown.HeadingStyle{Size: 1.5, Weight: 600, Top: 1.5, Bottom: 0.5}
	th.Headings[2] = markdown.HeadingStyle{Size: 1.25, Weight: 600, Top: 1.25, Bottom: 0.5}
	fb1StreamdownMd(th, p) // fb1_markdown.go
	st.md = markdown.Options{Theme: th}
	st.md.Visible = func() ui.Rect { return st.mdVis } // W.Y.: a long file scrolled a frame a second
	st.md.Around = a.mdoAround(st)                     // i955_outline.go: where each heading is
	dark := p.Dark
	st.md.CodeBlock = func(c *ui.Context, b *markdown.CodeBlockView) { a.artMdCodeBlock(c, b, s, dark) }
	a.w1ArtMdExtras(p, s, &st.md)        // w1_files.go: links, math, images, mermaid
	a.czFileMdTranslations(p, s, &st.md) // 「翻译」 in place (cz_quote.go)
	return &st.md
}

func (a *App) artMarkdownView(c *ui.Context, p *theme.Palette, s *artState) {
	o := a.artMdOptions(p, s)
	st := &s.files
	row := ui.Row(c.Key("art-pv-md-row")).Grow(1).FillWidth().MinHeight(0)
	st.mdo.w = row.Bounds().W
	row.Children(func() {
		sc := ui.Scroll(c.Key("art-pv-md")).Grow(1).MinWidth(0).FillHeight().MinHeight(0).TrackScroll(&st.mdScroll)
		a.tkQuoteArea("md", sc.Bounds(), 0) // the quote popup (tk_quote.go)
		st.mdVis = sc.Bounds()
		st.mdo.topSeen = false
		sc.Children(func() {
			ui.Column(c).FillWidth().Padding(13).Children(func() {
				markdown.View(c, st.mdSource(), o) // md_frontmatter.go
			})
		})
		a.mdoTrack(st)
		if st.mdo.shown() {
			a.mdoPanel(c, p, st) // i955_outline.go
		}
	})
}

// github-light / github-dark, the prose code blocks' shiki themes, at
// their own strength: the muted file-view roles read as no colour at all.
func artGithubColor(r artRole, dark bool) ui.Color {
	switch r {
	case artRKeyword, artROperator:
		if dark {
			return ui.Hex("#f97583")
		}
		return ui.Hex("#d73a49")
	case artRDecl, artRNumber, artRConstant, artRProperty:
		if dark {
			return ui.Hex("#79b8ff")
		}
		return ui.Hex("#005cc5")
	case artRFunction, artRType:
		if dark {
			return ui.Hex("#b392f0")
		}
		return ui.Hex("#6f42c1")
	case artRString:
		if dark {
			return ui.Hex("#9ecbff")
		}
		return ui.Hex("#032f62")
	case artRComment:
		if dark {
			return ui.Hex("#6a737d")
		}
		return ui.Hex("#6a737d")
	}
	if dark {
		return ui.Hex("#e1e4e8")
	}
	return ui.Hex("#24292e")
}

// artMdCodeBlock is the preview's CodeBlock: header (language, download,
// copy) over numbered lines.
func (a *App) artMdCodeBlock(c *ui.Context, b *markdown.CodeBlockView, s *artState, dark bool) {
	p := paletteLight
	if dark {
		p = paletteDark
	}
	code := b.Code()
	codeFont := a.uiCodeFont()
	lines := artTokenize(artFenceLang(b.Language), strings.TrimSuffix(code, "\n")) // no empty numbered line after the last
	ui.Column(c).FillWidth().Margin(13, 0).Border(1, p.Border).Radius(radiusXl).Clip().Children(func() {
		ui.Row(c).Height(40).Padding(0, 9.75).AlignItems(ui.Center).Background(p.Muted.Alpha(0.8)).Children(func() {
			ui.Text(c, b.Language).Font(codeFont).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
				MarginStart(3.25).Unselectable()
			ui.Spacer(c)
			o := artFIBtn{size: 20.5, radius: radiusSm, icon: 14, fg: p.MutedForeground, hoverFg: p.Foreground}
			if o.build(c.Key("dl"), p, artFIDownload, i18n.T("common.download", "Download")).Clicked() && !b.Open {
				a.w1SaveCodeBlock(b.Language, code)
			}
			key := fmt.Sprintf("artcode:%p:%d", s, b.Index)
			copied := !a.copiedAt[key].IsZero() && c.Now().Sub(a.copiedAt[key]) < 2*time.Second
			icon := artFICopy
			if copied {
				icon = artFICheck
			}
			if o.build(c.Key("cp"), p, icon, i18n.T("common.copy", "Copy")).Clicked() && !b.Open {
				c.WriteClipboard(strings.TrimSuffix(code, "\n"))
				a.copiedAt[key] = c.Now()
				c.After(2 * time.Second)
			}
		})
		ui.Scroll(c).FillWidth().BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
			ui.Column(c).Padding(13).Children(func() {
				for i, runs := range lines {
					spans := make([]ui.Span, 0, len(runs))
					for _, r := range runs {
						spans = append(spans, ui.Span{Text: r.text, Color: artGithubColor(r.role, dark), Italic: r.role == artRComment})
					}
					lc := c.Key(i)
					ui.Row(lc).AlignItems(ui.Start).Children(func() {
						ui.Text(lc, strconv.Itoa(i+1)).Font(codeFont).FontSize(textSm).LineHeight(lhSm).
							TextColor(p.MutedForeground.Alpha(0.5)).TextAlign(ui.End).Width(26).MarginEnd(13).Shrink(0).Unselectable()
						ui.RichText(lc, spans...).Font(codeFont).FontSize(textSm).LineHeight(lhSm).NoWrap().Selectable()
					})
				}
			})
		})
	})
}

// ---- image ----

func (a *App) artImageView(c *ui.Context, p *theme.Palette, s *artState) {
	v := &s.files.view
	ghost := artFIBtn{size: 22.75, radius: radiusXl, icon: 11.375, fg: p.Foreground}
	ui.Row(c.Key("art-img-bar")).Shrink(0).FillWidth().Padding(6.5).Gap(6.5).Justify(ui.Center).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.5)).Children(func() {
		if ghost.build(c.Key("zo"), p, artFIZoomOut, i18n.T("imagePreview.zoomOut", "Zoom out")).Clicked() {
			v.zoom = max(0.1, v.imgZoom()-0.25)
		}
		ui.Text(c, strconv.Itoa(int(v.imgZoom()*100+0.5))+"%").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
			Width(39).Shrink(0).TextAlign(ui.Center)
		if ghost.build(c.Key("zi"), p, artFIZoomIn, i18n.T("imagePreview.zoomIn", "Zoom in")).Clicked() {
			v.zoom = min(10, v.imgZoom()+0.25)
		}
		if ghost.build(c.Key("rot"), p, artFIRotateCcw, i18n.T("imagePreview.reset", "Reset")).Clicked() {
			v.zoom, v.panX, v.panY = 0, 0, 0
		}
		canAnnotate := s.threadID != "" && !s.hd && a.client != nil // the dock has a thread
		if canAnnotate || s.hd {                                    // a herdr chat's: shown, with why it can't (art_conv.go)
			ui.Box(c).Width(1).Height(13).Margin(0, 3.25).Background(p.Border.Alpha(0.5)).Shrink(0)
			an := ui.ButtonBase(c.Key("annotate")).Height(26).Padding(0, 9.75).Gap(4.875).AlignItems(ui.Center).Radius(radiusMd).
				Shrink(0)
			polDenBtn(an, 26, false) // ui.density, size sm (cz)
			if canAnnotate {
				an.Tooltip(i18n.T("chat.imageAnnotate.buttonTitle", "Mark up the image and let AI edit it"))
				if an.Hovered() {
					an.Background(p.Muted)
				}
			} else {
				_, why := a.artConvOf(s).supports(artActAnnotate)
				a.artUnsupported(an, why)
			}
			an.Children(func() {
				ui.Icon(c, artFIWandSparkles).Size(11.375, 11.375).TextColor(p.Foreground)
				ui.Text(c, i18n.T("chat.imageAnnotate.button", "Annotate & Edit")).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).NoWrap()
			})
			if canAnnotate && an.Clicked() {
				a.w1AnnotateImage(c, s) // w1_files.go
			}
		}
		// ml-2 flex gap-1: squeezed in the narrow dock, the text wraps.
		ui.Row(c).MarginStart(6.5).Gap(3.25).AlignItems(ui.Center).Width(48.4).Shrink(0).Children(func() {
			fg := p.MutedForeground.Alpha(0.5)
			ui.Icon(c, artFIMove).Size(9.75, 9.75).TextColor(fg).Shrink(0)
			ui.Text(c, i18n.T("imagePreview.dragToPan", "Drag to pan")).FontSize(textXs).LineHeight(lhXs).TextColor(fg).Grow(1).MinWidth(0)
		})
	})
	area := ui.Box(c.Key("art-img-area")).Grow(1).FillWidth().MinHeight(0).Clip().Justify(ui.Center).AlignItems(ui.Center).
		Cursor(ui.CursorGrab)
	if bd := area.Bounds(); bd.W > 0 {
		v.fitFor = [2]float32{bd.W, bd.H}
	}
	a.c1ArtImageZoomInput(area, v) // c1_art_view.go: Ctrl/Cmd+wheel, pinch
	z := v.imgZoom()
	if dx, dy, ok := area.Dragged(); ok {
		v.panX += dx
		v.panY += dy
	}
	area.Children(func() {
		movingImage(c, v.img, v.imgPlay).Size(v.imgW*z, v.imgH*z).Shrink(0).Translate(v.panX, v.panY)
	})
}

// imgZoom is the zoom shown: the user's, or the fit until they zoom.
func (v *artFileView) imgZoom() float32 {
	if v.zoom > 0 {
		return v.zoom
	}
	if v.fitFor[0] > 0 && v.imgW > 0 && v.imgH > 0 {
		return max(0.1, min((v.fitFor[0]-20)/v.imgW, (v.fitFor[1]-20)/v.imgH, 1))
	}
	return 1
}

// artFenceAlias is a fence's language name as the file extension
// editor.LanguageFor knows it (```typescript, ```shell, ```golang).
var artFenceAlias = map[string]string{
	"typescript": "ts", "javascript": "js", "node": "js", "python": "py", "python3": "py",
	"shell": "sh", "bash": "sh", "zsh": "sh", "console": "sh", "shellscript": "sh", "sh-session": "sh",
	"golang": "go", "rust": "rs", "ruby": "rb", "kotlin": "kt", "csharp": "cs", "c#": "cs",
	"c++": "cpp", "objective-c": "m", "objc": "m", "yml": "yaml", "jsonc": "json", "json5": "json",
	"markdown": "md", "powershell": "ps1", "pwsh": "ps1", "docker": "dockerfile", "make": "makefile",
	"html5": "html", "xml": "html", "svg": "html", "vue": "html", "svelte": "html", "plaintext": "txt", "text": "txt",
}

// artFenceLang is the language of a fenced code block's info word.
func artFenceLang(name string) *editor.Language {
	n := strings.ToLower(strings.TrimSpace(name))
	if i := strings.IndexAny(n, " {"); i >= 0 {
		n = n[:i]
	}
	if n == "" {
		return nil
	}
	if l := editor.LanguageFor("x." + n); l != nil {
		return l
	}
	if ext, ok := artFenceAlias[n]; ok {
		if l := editor.LanguageFor("x." + ext); l != nil {
			return l
		}
	}
	switch n { // file names, not extensions
	case "dockerfile", "makefile":
		return editor.LanguageFor(map[string]string{"dockerfile": "Dockerfile", "makefile": "Makefile"}[n])
	}
	return nil
}
