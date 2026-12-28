package app

// w4_open.go: openFileReferenceLive with an outcome, for callers that fall
// back to the system when the workspace sidebar can't show the file: the
// composer's document chip and a gallery-cached attachment card.

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// w4OpenFileRefLive opens raw in the dock's Files preview, re-reading the
// tree once when it lags; anything else ('no-workspace', 'not-found') runs
// fallback on the UI thread instead of the not-found toast.
func (a *App) w4OpenFileRefLive(raw string, fallback func()) {
	defer pathsPatient()() // slow_paths.go
	s := a.artS()
	if s.wsID == "" {
		if a.artSide(s).remote {
			if p := tsResolveFileRef(raw, nil, ""); p != "" && c1ArtIsAbs(p) {
				a.artOpenChatFile(p)
				a.artSetExplorerCollapsed(s, true)
				a.w5().res.foldOnOpen = s.files.pending
				return
			}
		}
		fallback()
		return
	}
	if _, dir := a.tsLocalPath(s, raw); dir {
		fallback()
		return
	}
	if p := tsResolveFileRef(raw, s.files.tree, s.wsPath); p != "" {
		a.tsOpenFile(s, p)
		return
	}
	c := s.cl(a)
	if c == nil {
		fallback()
		return
	}
	id := s.wsID
	go func() {
		ctx, cancel := context.WithTimeout(artCtx(a), 10*time.Second)
		defer cancel()
		files, _, err := c.ArtFiles(ctx, id, true) // ga1: hidden folders too (an agent's .scratch/…)
		a.update(func() {
			if err == nil && s.wsID == id {
				if s.wsHidden { // ga1: the tree the explorer shows only
					a.artSetTree(s, files)
				}
				if p := tsResolveFileRef(raw, files, s.wsPath); p != "" {
					a.tsOpenFile(s, p)
					return
				}
			}
			fallback()
		})
	}()
}

// w4OpenDocChip is the composer chip's openPreview: the sidebar preview,
// else the system viewer.
func (a *App) w4OpenDocChip(path string) {
	a.w4OpenFileRefLive(path, func() {
		if mygo.App.IsReady() {
			if hdcRunsWhenOpened(path) {
				a.rcReveal(path)
				return
			}
			_ = a.rcOpenPath(path) // rc_files.go
		}
	})
}

// w4IsGalleryAttachment is a file part whose URL is a gallery-cache file.
func w4IsGalleryAttachment(u string) bool {
	return strings.Contains(u, "/api/gallery/cache/")
}

// w4OpenAttachment is openAttachmentInSidebar: resolve the cache file's
// path, open it in the sidebar preview, else hand the URL to the system.
func (a *App) w4OpenAttachment(u string) {
	c := a.client
	full := c.Own(u)
	if strings.HasPrefix(full, "/") && c != nil {
		full = c.Base + full
	}
	external := func() { openExternal(full) }
	if c == nil {
		external()
		return
	}
	go func() {
		abs, err := c.SrcResolveAttachmentPath(a.ctx, u)
		a.update(func() {
			if err != nil || abs == "" {
				if !c.Remote { // another computer's localhost is not a page here
					external()
				}
				return
			}
			if c.Remote { // that computer's file, opened as this computer's copy (rc_files.go)
				external = func() { _ = a.rcOpenPath(abs) }
			}
			a.w4OpenFileRefLive(abs, external)
		})
	}()
}

// w4AttachmentCard wires a gallery-cache file card: pointer, the
// "Preview in sidebar" title, and the click. True while hovered
// (hover:bg-muted/60).
func (a *App) w4AttachmentCard(u string, card ui.Element) bool {
	card.Cursor(ui.CursorPointer).Tooltip(i18n.T("chat.endResource.reviewInSidebar", "Preview in sidebar"))
	if card.Clicked() {
		a.w4OpenAttachment(u)
	}
	return card.Hovered()
}
