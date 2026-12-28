package app

// Artifact Card Frame for inline HTML widgets (widgetRenderer, alma send widget,
// Bot IM cards): a crisp rounded container with a compact header bar carrying
// the title, an "Open in browser" button (↗), and a one-click "Share" button
// that publishes to share.alma.now (or a self-hosted share-server) and reveals
// an inline management bar directly beneath the header (so it is never occluded
// by the native WebView below).

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var (
	bpgIcExternal = lucide(`<path d="M15 3h6v6"></path><path d="M10 14 21 3"></path><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"></path>`)
	bpgIcShare    = lucide(`<circle cx="18" cy="5" r="3"></circle><circle cx="6" cy="12" r="3"></circle><circle cx="18" cy="19" r="3"></circle><line x1="8.59" x2="15.42" y1="13.51" y2="17.49"></line><line x1="15.41" x2="8.59" y1="6.51" y2="10.49"></line>`)
	bpgIcCopy     = lucide(`<rect width="14" height="14" x="8" y="8" rx="2" ry="2"></rect><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"></path>`)
	bpgIcCheck    = lucide(`<path d="M20 6 9 17l-5-5"></path>`)
	bpgIcGlobe    = lucide(`<circle cx="12" cy="12" r="10"></circle><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"></path><path d="M2 12h20"></path>`)
	bpgIcRefresh  = lucide(`<path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8"></path><path d="M21 3v5h-5"></path><path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16"></path><path d="M8 16H3v5"></path>`)
	bpgIcDownload = lucide(`<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"></path><polyline points="7 10 12 15 17 10"></polyline><line x1="12" x2="12" y1="15" y2="3"></line>`)
	bpgIcTrash    = lucide(`<path d="M3 6h18"></path><path d="M19 6v14c0 1-1 2-2 2H7c-1 0-2-1-2-2V6"></path><path d="M8 6V4c0-1 1-2 2-2h4c1 0 2 1 2 2v2"></path>`)
)

// bpgCardMeta carries identity and backend routing for a card's header actions.
type bpgCardMeta struct {
	sourceKey string
	cardID    string
	version   int
	herdrPane string
	herdrPath string
	herdrBase string
	herdrHTTP *http.Client
	seamless  bool
}

type cardShareState struct {
	loaded      bool
	loading     bool
	shares      map[string]*api.CardShare
	list        []*api.CardShare
	serverURL   string
	busy        map[string]bool
	openKey     string
	errMsg      map[string]string
	copiedKey   string
	copiedAt    time.Time
	pendingCopy string
}

var cardShareStates = map[*App]*cardShareState{}

func (a *App) cardShares() *cardShareState {
	st := cardShareStates[a]
	if st == nil {
		st = &cardShareState{
			shares: map[string]*api.CardShare{},
			busy:   map[string]bool{},
			errMsg: map[string]string{},
		}
		cardShareStates[a] = st
	}
	return st
}

func (a *App) cardSharesEnsureLoaded() {
	st := a.cardShares()
	if st.loaded || st.loading || a.client == nil {
		return
	}
	a.cardSharesReload()
}

func (a *App) cardSharesReload() {
	if a.client == nil {
		return
	}
	st := a.cardShares()
	st.loading = true
	client := a.client
	ctx := a.ctx
	go func() {
		res, err := client.ListCardShares(ctx)
		a.update(func() {
			st.loading, st.loaded = false, true
			if err != nil || res == nil {
				return
			}
			st.shares = map[string]*api.CardShare{}
			st.list = res.Shares
			st.serverURL = res.ServerURL
			for _, s := range res.Shares {
				if s != nil {
					st.shares[s.SourceKey] = s
				}
			}
		})
	}()
}

// cardSharesOnEvent keeps the client share cache synchronized across windows
// and devices when /ws/threads broadcasts card_share_updated.
func (a *App) cardSharesOnEvent(ev api.Event) {
	if ev.Type != "card_share_updated" {
		return
	}
	var payload struct {
		SourceKey string         `json:"sourceKey"`
		Slug      string         `json:"slug"`
		Revoked   bool           `json:"revoked"`
		Share     *api.CardShare `json:"share"`
	}
	if json.Unmarshal(ev.Data, &payload) != nil || payload.SourceKey == "" {
		return
	}
	st := a.cardShares()
	if payload.Revoked {
		delete(st.shares, payload.SourceKey)
		next := make([]*api.CardShare, 0, len(st.list))
		for _, s := range st.list {
			if s != nil && s.SourceKey != payload.SourceKey && (payload.Slug == "" || s.Slug != payload.Slug) {
				next = append(next, s)
			}
		}
		st.list = next
		if st.openKey == payload.SourceKey {
			st.openKey = ""
		}
		return
	}
	if payload.Share != nil {
		st.shares[payload.SourceKey] = payload.Share
		replaced := false
		for i, s := range st.list {
			if s != nil && s.SourceKey == payload.SourceKey {
				st.list[i] = payload.Share
				replaced = true
				break
			}
		}
		if !replaced {
			st.list = append([]*api.CardShare{payload.Share}, st.list...)
		}
	}
}

func (a *App) cardFlushClipboard(c *ui.Context) {
	st := a.cardShares()
	if st.pendingCopy != "" {
		txt := st.pendingCopy
		st.pendingCopy = ""
		c.WriteClipboard(txt)
	}
}

func (a *App) cardSourceKey(key string, meta bpgCardMeta) string {
	if meta.sourceKey != "" {
		return meta.sourceKey
	}
	if meta.cardID != "" {
		return "card:" + meta.cardID
	}
	return "widget:" + key
}

func (a *App) cardShareReq(key string, in *bpgInput, meta bpgCardMeta, dark bool, expiresInDays int) api.CardShareReq {
	return api.CardShareReq{
		SourceKey:     a.cardSourceKey(key, meta),
		CardID:        meta.cardID,
		Title:         in.title,
		Description:   in.desc,
		HTML:          in.html,
		HerdrPane:     meta.herdrPane,
		HerdrPath:     meta.herdrPath,
		Dark:          dark,
		ExpiresInDays: expiresInDays,
	}
}

func (a *App) cardOpenInBrowser(key string, in *bpgInput, meta bpgCardMeta, dark bool) {
	req := a.cardShareReq(key, in, meta, dark, 0)
	client := a.client
	ctx := a.ctx
	go func() {
		var u string
		var err error
		if meta.herdrBase != "" && meta.herdrHTTP != nil {
			var res api.CardPreviewResp
			err = api.CardHTTPDo(ctx, meta.herdrBase, meta.herdrHTTP, http.MethodPost, "/api/cards/preview", req, &res)
			if err == nil && res.Path != "" {
				u = strings.TrimRight(meta.herdrBase, "/") + res.Path
			}
		} else if client != nil {
			res, e := client.CreateCardPreview(ctx, req)
			err = e
			if res != nil {
				u = res.URL
			}
		}
		a.update(func() {
			if err != nil || u == "" {
				a.showToast(i18n.T("cards.openFailed", "Couldn't open card in browser"))
				return
			}
			openExternal(u)
		})
	}()
}

func (a *App) cardPublishShare(key string, in *bpgInput, meta bpgCardMeta, dark bool, expiresInDays int) {
	skey := a.cardSourceKey(key, meta)
	st := a.cardShares()
	if st.busy[skey] {
		return
	}
	st.busy[skey] = true
	delete(st.errMsg, skey)
	req := a.cardShareReq(key, in, meta, dark, expiresInDays)
	client := a.client
	ctx := a.ctx
	go func() {
		var res *api.CardShare
		var err error
		if meta.herdrBase != "" && meta.herdrHTTP != nil {
			var out api.CardShare
			err = api.CardHTTPDo(ctx, meta.herdrBase, meta.herdrHTTP, http.MethodPost, "/api/cards/share", req, &out)
			if err == nil {
				res = &out
			}
		} else if client != nil {
			res, err = client.ShareCard(ctx, req)
		} else {
			err = fmt.Errorf("server unavailable")
		}
		a.update(func() {
			delete(st.busy, skey)
			if err != nil || res == nil {
				msg := "Share failed"
				if err != nil {
					msg = err.Error()
				}
				st.errMsg[skey] = msg
				st.openKey = skey
				a.showToast(msg)
				return
			}
			st.shares[skey] = res
			st.openKey = skey
			st.pendingCopy = res.ShareURL
			st.copiedKey = skey
			st.copiedAt = time.Now()
			// Also sync local list immediately.
			replaced := false
			for i, s := range st.list {
				if s != nil && s.SourceKey == skey {
					st.list[i] = res
					replaced = true
					break
				}
			}
			if !replaced {
				st.list = append([]*api.CardShare{res}, st.list...)
			}
			if res.Updated {
				a.showToast(i18n.T("cards.shareUpdated", "Updated shared page · Link copied"))
			} else {
				a.showToast(i18n.T("cards.linkCopied", "Link copied to clipboard"))
			}
		})
	}()
}

func (a *App) cardUpdateExpiry(skey string, meta bpgCardMeta, days int) {
	st := a.cardShares()
	cur := st.shares[skey]
	if cur == nil || st.busy[skey] {
		return
	}
	st.busy[skey] = true
	delete(st.errMsg, skey)
	client := a.client
	ctx := a.ctx
	go func() {
		var res *api.CardShare
		var err error
		if meta.herdrBase != "" && meta.herdrHTTP != nil {
			var out api.CardShare
			err = api.CardHTTPDo(ctx, meta.herdrBase, meta.herdrHTTP, http.MethodPatch, "/api/cards/share", map[string]any{
				"sourceKey": skey, "slug": cur.Slug, "expiresInDays": days,
			}, &out)
			if err == nil {
				res = &out
			}
		} else if client != nil {
			res, err = client.UpdateCardShareExpiry(ctx, skey, cur.Slug, days)
		}
		a.update(func() {
			delete(st.busy, skey)
			if err != nil {
				st.errMsg[skey] = err.Error()
				return
			}
			if res != nil {
				st.shares[skey] = res
			}
			a.showToast(i18n.T("cards.expiryUpdated", "Link expiration updated"))
		})
	}()
}

func (a *App) cardStopShare(skey, slug string, meta bpgCardMeta) {
	st := a.cardShares()
	if st.busy[skey] {
		return
	}
	st.busy[skey] = true
	delete(st.errMsg, skey)
	client := a.client
	ctx := a.ctx
	go func() {
		var err error
		if meta.herdrBase != "" && meta.herdrHTTP != nil {
			q := url.Values{}
			if skey != "" {
				q.Set("sourceKey", skey)
			}
			if slug != "" {
				q.Set("slug", slug)
			}
			err = api.CardHTTPDo(ctx, meta.herdrBase, meta.herdrHTTP, http.MethodDelete, "/api/cards/share?"+q.Encode(), nil, nil)
		} else if client != nil {
			err = client.UnshareCard(ctx, skey, slug)
		}
		a.update(func() {
			delete(st.busy, skey)
			if err != nil {
				st.errMsg[skey] = err.Error()
				a.showToast(err.Error())
				return
			}
			delete(st.shares, skey)
			next := make([]*api.CardShare, 0, len(st.list))
			for _, s := range st.list {
				if s != nil && s.SourceKey != skey && (slug == "" || s.Slug != slug) {
					next = append(next, s)
				}
			}
			st.list = next
			if st.openKey == skey {
				st.openKey = ""
			}
			a.showToast(i18n.T("cards.unshared", "Stopped sharing"))
		})
	}()
}

func (a *App) cardExportOffline(in *bpgInput, meta bpgCardMeta, dark bool) {
	if a.client == nil {
		return
	}
	q := url.Values{}
	if meta.cardID != "" {
		q.Set("cardId", meta.cardID)
	} else if meta.herdrPane != "" && meta.herdrPath != "" {
		q.Set("pane", meta.herdrPane)
		q.Set("path", meta.herdrPath)
	} else {
		// Fall back to opening the standalone preview where user can Save Page As.
		a.cardOpenInBrowser("", in, meta, dark)
		return
	}
	if in.title != "" {
		q.Set("title", in.title)
	}
	if dark {
		q.Set("theme", "dark")
	}
	base := a.client.Base
	if meta.herdrBase != "" {
		base = strings.TrimRight(meta.herdrBase, "/")
	}
	openExternal(base + "/api/cards/export?" + q.Encode())
}

// bpgRewriteCardAssets replaces relative `./assets/<name>` with absolute loopback
// URLs so inline native WebViews load local companion images cleanly.
var bpgAssetRe = regexp.MustCompile(`\./assets/([a-zA-Z0-9._-]+)`)

func (a *App) bpgRewriteCardAssets(html, cardID string) string {
	if cardID == "" || a.client == nil || !strings.Contains(html, "./assets/") {
		return html
	}
	base := a.client.Own("/api/cards/" + url.PathEscape(cardID) + "/assets")
	return bpgAssetRe.ReplaceAllStringFunc(html, func(m string) string {
		name := strings.TrimPrefix(m, "./assets/")
		return base + "/" + url.PathEscape(name)
	})
}

// bpCardFrame draws the rounded Artifact Card shell around a widget WebView:
// compact header bar (title, version/shared badge, ↗ Open in browser, Share),
// optional inline Share Management Bar (never occluded by native WebView), and
// the widget body.
func (a *App) bpCardFrame(c *ui.Context, p *theme.Palette, key string, in *bpgInput, meta bpgCardMeta, streaming bool, body func()) {
	a.cardSharesEnsureLoaded()
	a.cardFlushClipboard(c)

	if meta.seamless {
		ui.Column(c).Margin(9.75, 0).Children(func() {
			if in.title != "" || in.desc != "" {
				ui.Column(c).Margin(0, 0, 12, 0).Padding(0, 3.25).Children(func() {
					if in.title != "" {
						ui.Text(c, in.title).FontSize(13).LineHeight(19.5 / 13).FontWeight(600).TextColor(p.Foreground)
					}
					if in.desc != "" {
						ui.Text(c, in.desc).Margin(4, 0, 0, 0).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
					}
				})
			}
			body()
		})
		return
	}

	T := i18n.T
	skey := a.cardSourceKey(key, meta)
	st := a.cardShares()
	share := st.shares[skey]
	busy := st.busy[skey]
	expanded := st.openKey == skey
	errText := st.errMsg[skey]
	title := strings.TrimSpace(in.title)
	if title == "" {
		title = T("cards.untitled", "Interactive Card")
	}

	ui.Column(c.Key("card-" + key)).Margin(9.75, 0).Radius(12).
		Border(1, p.Border.Alpha(0.75)).Background(p.Card).Clip().Children(func() {
		// ── Header Bar ──────────────────────────────────────────────
		ui.Row(c.Key("hdr")).Height(38).Padding(0, 10, 0, 14).Gap(8).
			AlignItems(ui.Center).Justify(ui.SpaceBetween).
			Background(p.Muted.Alpha(0.32)).Children(func() {
			// Left: Title + optional version / shared pill
			ui.Row(c.Key("hdr-l")).Grow(1).Shrink(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(13).LineHeight(1.35).FontWeight(500).
					TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
				if meta.version > 1 {
					ui.Row(c).Padding(1.5, 6).Radius(999).Background(p.Secondary.Alpha(0.8)).Shrink(0).Children(func() {
						ui.Text(c, "v"+strconv.Itoa(meta.version)).FontSize(11).FontWeight(500).TextColor(p.MutedForeground).NoWrap()
					})
				}
				if share != nil {
					pill := ui.ButtonBase(c.Key("shared-pill")).Padding(2, 7).Radius(999).Gap(4).
						AlignItems(ui.Center).Shrink(0).Background(ui.Hex("#10b981").Alpha(0.14)).Cursor(ui.CursorPointer)
					if pill.Hovered() {
						pill.Background(ui.Hex("#10b981").Alpha(0.22))
					}
					pill.Children(func() {
						ui.Box(c).Size(6, 6).Radius(3).Background(ui.Hex("#10b981")).Shrink(0)
						ui.Text(c, T("cards.shared", "Shared")).FontSize(11).FontWeight(500).TextColor(ui.Hex("#10b981")).NoWrap()
					})
					if pill.Clicked() {
						if expanded {
							st.openKey = ""
						} else {
							st.openKey = skey
						}
					}
				}
			})

			// Right: Open in Browser (↗) + Share button
			if !streaming && in.html != "" {
				ui.Row(c.Key("hdr-r")).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
					// Open in browser button
					openBtn := ui.ButtonBase(c.Key("open-btn")).Size(28, 28).Radius(6).
						AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).
						Label(T("cards.openInBrowser", "Open in browser"))
					fg := p.MutedForeground
					if openBtn.Hovered() {
						openBtn.Background(p.Accent.Alpha(0.8))
						fg = p.Foreground
					}
					openBtn.Children(func() {
						ui.Icon(c, bpgIcExternal).Size(14, 14).TextColor(fg)
					})
					if openBtn.Clicked() {
						a.cardOpenInBrowser(key, in, meta, p.Dark)
					}

					// Share button
					shareTip := T("cards.shareWebPage", "Share as web page")
					if share != nil {
						shareTip = T("cards.manageShare", "Manage shared link")
					}
					shareBtn := ui.ButtonBase(c.Key("share-btn")).Size(28, 28).Radius(6).
						AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).
						Label(shareTip)
					sfg := p.MutedForeground
					if share != nil {
						sfg = p.Primary
					}
					if expanded {
						shareBtn.Background(p.Accent.Alpha(0.9))
						sfg = p.Foreground
					} else if shareBtn.Hovered() {
						shareBtn.Background(p.Accent.Alpha(0.8))
						sfg = p.Foreground
					}
					shareBtn.Children(func() {
						if busy {
							ic := ui.Icon(c, bpgLoader2).Size(14, 14).TextColor(p.Primary)
							ic.TransformOrigin(0.5, 0.5).Spinning("spin", time.Second)
						} else {
							ui.Icon(c, bpgIcShare).Size(14, 14).TextColor(sfg)
						}
					})
					if shareBtn.Clicked() && !busy {
						if share == nil {
							a.cardPublishShare(key, in, meta, p.Dark, 0)
						} else if expanded {
							st.openKey = ""
						} else {
							st.openKey = skey
						}
					}
				})
			}
		})
		ui.Box(c.Key("hdr-sep")).Height(1).FillWidth().Background(p.Border.Alpha(0.55))

		// ── Inline Share Management Bar (below header, above WebView) ──
		if expanded && (share != nil || errText != "") {
			ui.Column(c.Key("share-bar")).Padding(10, 14).Gap(8).
				Background(p.Muted.Alpha(0.2)).Children(func() {
				if errText != "" {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
						ui.Text(c, errText).FontSize(12).TextColor(p.Destructive).Shrink(1).MinWidth(0)
						expBtn := bpCardMiniBtn(c.Key("offline-err"), p, bpgIcDownload, T("cards.saveHtml", "Save HTML"), false)
						if expBtn.Clicked() {
							a.cardExportOffline(in, meta, p.Dark)
						}
					})
				}
				if share != nil {
					// Row 1: URL + Copy + Open + Update
					ui.Row(c.Key("sb-r1")).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, bpgIcGlobe).Size(13, 13).TextColor(p.MutedForeground).Shrink(0)
						ui.Text(c, share.ShareURL).Font(theme.FontMono).FontSize(11.5).TextColor(p.Foreground).
							MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0).Selectable()

						justCopied := st.copiedKey == skey && time.Since(st.copiedAt) < 2*time.Second
						cpIcon, cpLabel := bpgIcCopy, T("common.copy", "Copy")
						if justCopied {
							cpIcon, cpLabel = bpgIcCheck, T("common.copied", "Copied")
						}
						if bpCardMiniBtn(c.Key("sb-copy"), p, cpIcon, cpLabel, false).Clicked() {
							c.WriteClipboard(share.ShareURL)
							st.copiedKey, st.copiedAt = skey, time.Now()
							a.showToast(T("cards.linkCopied", "Link copied to clipboard"))
						}
						if bpCardMiniBtn(c.Key("sb-open"), p, bpgIcExternal, T("common.open", "Open"), false).Clicked() {
							openExternal(share.ShareURL)
						}
						if bpCardMiniBtn(c.Key("sb-upd"), p, bpgIcRefresh, T("cards.updateShare", "Update"), false).Clicked() && !busy {
							a.cardPublishShare(key, in, meta, p.Dark, 0)
						}
					})

					// Row 2: Expiry choices + Save HTML + Stop sharing
					ui.Row(c.Key("sb-r2")).Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
						ui.Row(c.Key("sb-exp")).Gap(4).AlignItems(ui.Center).Children(func() {
							expLabel := T("cards.expiresNever", "Never expires")
							if share.ExpiresAt != "" {
								if ts, err := time.Parse(time.RFC3339, share.ExpiresAt); err == nil {
									expLabel = T("cards.expiresOn", "Expires {{date}}", "date", ts.Local().Format("2006-01-02"))
								}
							}
							ui.Text(c, expLabel).FontSize(11.5).TextColor(p.MutedForeground).NoWrap()
							for _, opt := range []struct {
								days  int
								label string
							}{
								{0, T("cards.ttlNever", "Never")},
								{7, "7d"},
								{30, "30d"},
							} {
								b := ui.ButtonBase(c.Key("ttl-"+strconv.Itoa(opt.days))).Padding(2, 7).Radius(5).
									Border(1, p.Border.Alpha(0.6)).Cursor(ui.CursorPointer)
								if b.Hovered() {
									b.Background(p.Accent.Alpha(0.7))
								}
								b.Children(func() {
									ui.Text(c, opt.label).FontSize(11).TextColor(p.MutedForeground).NoWrap()
								})
								if b.Clicked() && !busy {
									a.cardUpdateExpiry(skey, meta, opt.days)
								}
							}
						})
						ui.Row(c.Key("sb-act")).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							if bpCardMiniBtn(c.Key("sb-dl"), p, bpgIcDownload, T("cards.saveHtml", "Save HTML"), false).Clicked() {
								a.cardExportOffline(in, meta, p.Dark)
							}
							if bpCardMiniBtn(c.Key("sb-stop"), p, bpgIcTrash, T("cards.stopSharing", "Stop sharing"), true).Clicked() && !busy {
								a.cardStopShare(skey, share.Slug, meta)
							}
						})
					})
				}
			})
			ui.Box(c.Key("sb-sep")).Height(1).FillWidth().Background(p.Border.Alpha(0.5))
		}

		// ── Optional Subtitle / Description ─────────────────────────
		if strings.TrimSpace(in.desc) != "" {
			ui.Column(c.Key("card-desc")).Padding(8, 14, 2, 14).Children(func() {
				ui.Text(c, in.desc).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			})
		}

		// ── Widget Body ─────────────────────────────────────────────
		ui.Column(c.Key("card-body")).Padding(8, 10, 10, 10).Children(body)
	})
}

func bpCardMiniBtn(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, destructive bool) ui.Element {
	fg := p.Foreground
	bg := p.Background
	bd := p.Border.Alpha(0.7)
	if destructive {
		fg = p.Destructive
		bd = p.Destructive.Alpha(0.35)
	}
	b := ui.ButtonBase(c).Height(24).Padding(0, 8).Gap(4).Radius(6).
		AlignItems(ui.Center).Border(1, bd).Background(bg).Shrink(0).Cursor(ui.CursorPointer)
	if b.Hovered() {
		if destructive {
			b.Background(p.Destructive.Alpha(0.1))
		} else {
			b.Background(p.Accent.Alpha(0.8))
		}
	}
	b.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(12, 12).TextColor(fg).Shrink(0)
		}
		ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(fg).NoWrap()
	})
	return b
}
