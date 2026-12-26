package app

import (
	"errors"
	"slices"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// PromptsSettings.tsx: the /prompts:name snippets: a Card listing them
// (drag to reorder, edit, delete), an Add/Edit Dialog and a delete
// confirmation Dialog.

func init() { settingsPages["prompts"] = (*App).settingsPrompts }

type promptsState struct {
	asked, loaded bool
	list          []api.Prompt // usePrompts' sorted cache
	local         []api.Prompt // localPrompts, the drag's live order

	dialogOpen bool
	editing    *api.Prompt
	name       string
	content    string
	err        string
	dlg        presence

	deleteID string
	del      presence

	dragID  string
	initial []string
	// overID is the row the pointer was last over in this drag: the
	// dragged row moves only as the pointer enters another row. What is
	// under the pointer is only looked up as it moves, so after a move the
	// row it names has gone elsewhere, and moving on every frame swapped
	// the two back and forth (Discord: humorce).
	overID string
}

// promptsDrag is the row value a drag carries (dataTransfer's id).
type promptsDrag string

var promptsNameRe = lazyre.New(`^[a-zA-Z0-9_-]+$`)

// promptsLoad is useSWR('/api/prompts'): fetch, then keep sortOrder order.
func (a *App) promptsLoad(st *promptsState) {
	if a.client == nil {
		return
	}
	st.asked = true
	client := a.client
	go func() {
		list, err := client.Prompts(a.ctx)
		a.update(func() {
			st.loaded = true
			if err != nil {
				return
			}
			sort.SliceStable(list, func(i, j int) bool { return list[i].SortOrder < list[j].SortOrder })
			st.list = list
			if st.dragID == "" {
				st.local = slices.Clone(list)
			}
		})
	}()
}

// promptsSetList is a mutate(…, false): the cache and, outside a drag,
// localPrompts follow.
func promptsSetList(st *promptsState, list []api.Prompt) {
	sort.SliceStable(list, func(i, j int) bool { return list[i].SortOrder < list[j].SortOrder })
	st.list = list
	if st.dragID == "" {
		st.local = slices.Clone(list)
	}
}

func promptsErrText(err error) string {
	var ae *api.Error
	if errors.As(err, &ae) && ae.Message != "" {
		return ae.Message
	}
	if err != nil {
		return err.Error()
	}
	return "Failed to save prompt"
}

func (a *App) promptsOpen(st *promptsState, pr *api.Prompt) {
	if pr != nil {
		cp := *pr
		st.editing, st.name, st.content = &cp, pr.Name, pr.Content
		st.err = ""
	} else {
		st.name, st.content, st.err, st.editing = "", "", "", nil
	}
	st.dialogOpen = true
}

// promptsClose is handleCloseDialog: close and resetForm.
func promptsClose(st *promptsState) {
	st.dialogOpen = false
	st.name, st.content, st.err, st.editing = "", "", "", nil
}

func (a *App) promptsSave(st *promptsState) {
	T := i18n.T
	name, content := strings.TrimSpace(st.name), strings.TrimSpace(st.content)
	switch {
	case name == "":
		st.err = T("settings.prompts.nameRequired", "Name is required")
		return
	case content == "":
		st.err = T("settings.prompts.contentRequired", "Content is required")
		return
	case !promptsNameRe.MatchString(name):
		st.err = T("settings.prompts.nameFormatError", "Name can only contain letters, numbers, hyphens, and underscores")
		return
	}
	if a.client == nil {
		return
	}
	client, editing := a.client, st.editing
	go func() {
		var pr *api.Prompt
		var err error
		if editing != nil {
			pr, err = client.UpdatePrompt(a.ctx, editing.ID, name, content)
		} else {
			pr, err = client.CreatePrompt(a.ctx, name, content)
		}
		a.update(func() {
			if err != nil {
				st.err = promptsErrText(err)
				return
			}
			list := slices.Clone(st.list)
			if editing != nil {
				for i := range list {
					if list[i].ID == editing.ID {
						list[i] = *pr
					}
				}
			} else {
				list = append(list, *pr)
			}
			promptsSetList(st, list)
			promptsClose(st)
		})
	}()
}

func (a *App) promptsDelete(st *promptsState, id string) {
	if a.client == nil {
		return
	}
	client := a.client
	go func() {
		err := client.DeletePrompt(a.ctx, id)
		a.update(func() {
			if err != nil {
				return // console.error in the TSX; the dialog stays open
			}
			promptsSetList(st, slices.DeleteFunc(slices.Clone(st.list), func(p api.Prompt) bool { return p.ID == id }))
			st.deleteID = ""
		})
	}()
}

// promptsReorder is reorderPrompts: the cache takes the order (sortOrder
// = index) at once, the server next, then a revalidate.
func (a *App) promptsReorder(st *promptsState, ids []string) {
	byID := map[string]api.Prompt{}
	for _, p := range st.list {
		byID[p.ID] = p
	}
	var list []api.Prompt
	for i, id := range ids {
		if p, ok := byID[id]; ok {
			p.SortOrder = i
			list = append(list, p)
		}
	}
	promptsSetList(st, list)
	if a.client == nil {
		return
	}
	client := a.client
	go func() {
		_ = client.ReorderPrompts(a.ctx, ids)
		a.update(func() { a.promptsLoad(st) })
	}()
}

// promptsDragFinish is handleDrop / handleDragEnd.
func (a *App) promptsDragFinish(st *promptsState) {
	ids := make([]string, len(st.local))
	for i, p := range st.local {
		ids[i] = p.ID
	}
	changed := false
	for i, id := range st.initial {
		if i >= len(ids) || ids[i] != id {
			changed = true
		}
	}
	st.dragID, st.initial, st.overID = "", nil, ""
	if changed {
		a.promptsReorder(st, ids)
	}
}

func (a *App) settingsPrompts(c *ui.Context, p *theme.Palette) {
	st := pageState[promptsState](&a.sw, "prompts")
	T := i18n.T
	page := ui.Column(c.Key("prompts-page")).Gap(sgCardGap) // sgStack, kept for g3Mounted
	if g3Mounted(page) || !st.asked {
		a.promptsLoad(st)
	}
	page.Children(func() {
		if !st.loaded {
			sgBlock(c, func() {
				ui.Column(c).Padding(sgEmptyPadY, 0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
					ui.Text(c, T("common.loading", "Loading...")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				})
			})
			return
		}
		sCard(c.Key("prompts"), p, func() {
			ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(sgInlineX).Children(func() {
				ui.Column(c).Children(func() {
					sH3(c, p, T("settings.prompts.title", "Prompts"), 0)
					sDesc(c, p, T("settings.prompts.description", ""), 0).Margin(sgTight, 0, 0, 0)
				})
				if g3SmallIconButton(c, p, true, siPromptsPlus, 13, T("settings.prompts.add", "Add Prompt"), false).Clicked() {
					a.promptsOpen(st, nil)
				}
			})
			if len(st.local) == 0 {
				ui.Column(c).Padding(sgEmptyPadY, 0).AlignItems(ui.Center).Children(func() {
					ui.Text(c, T("settings.prompts.noPrompts", "No prompts yet")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
					ui.Text(c, T("settings.prompts.addFirst", "")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(sgTight, 0, 0, 0)
				})
			} else {
				a.promptsList(c, p, st)
			}
		})
	})
	a.promptsDialogs(c, p, st)
}

func (a *App) promptsList(c *ui.Context, p *theme.Palette, st *promptsState) {
	edge, hoverBg, dragBg := ui.Hex("#e5e7eb"), ui.Hex("#f9fafb"), ui.Hex("#f3f4f6")
	grip, gripHover, mono := ui.Hex("#99a1af"), ui.Hex("#4a5565"), ui.Hex("#99a1af")
	red, redHover, redBg := ui.Hex("#b37c77"), ui.Hex("#a46f67"), ui.Hex("#fef2f2")
	if p.Dark {
		edge, hoverBg, dragBg = ui.Hex("#404040"), ui.Hex("#262626").Alpha(0.5), ui.Hex("#262626")
		gripHover = ui.Hex("#d1d5dc")
		redBg = ui.Hex("#3e1f1c").Alpha(0.2)
	}
	anyDragging := false
	// over is the row the dragged one is over, moved to after the rows:
	// moving it inside the loop shifted the rows still to come, so one was
	// built twice under one key and the page fell over mid-drag, losing
	// the drag (Discord: humorce).
	over := ""
	ui.Column(c).Gap(sgIconX).Children(func() {
		for _, pr := range slices.Clone(st.local) {
			row := ui.Row(c.Key("prompt-"+pr.ID)).Gap(sgListItemPad).Padding(sgListItemPad).AlignItems(ui.Start).Radius(sgRadius).
				Border(sgRule, edge).Drag(promptsDrag(pr.ID)).Label(pr.Name)
			if row.Dragging() {
				anyDragging = true
				if st.dragID == "" {
					// handleDragStart
					st.dragID = pr.ID
					st.initial = st.initial[:0]
					for _, q := range st.local {
						st.initial = append(st.initial, q.ID)
					}
				}
			}
			// handleDragOver: the dragged row takes this row's place.
			if v, ok := ui.DragOver[promptsDrag](row); ok && st.dragID == string(v) {
				over = pr.ID
			}
			if _, ok := ui.Drop[promptsDrag](row); ok && st.dragID != "" {
				a.promptsDragFinish(st)
			}
			switch {
			case st.dragID == pr.ID:
				row.Background(dragBg).Opacity(0.5)
			case row.Hovered():
				row.Background(hoverBg)
			}
			row.Transition(colorFade(hoverDuration))
			pr := pr
			row.Children(func() {
				gb := ui.Box(c).Padding(sgTextY, 0, 0, 0).Shrink(0).Cursor(ui.CursorGrab)
				gc := grip
				if gb.Hovered() {
					gc = gripHover
				}
				gc = fadeColor(gb, fgKey{}, gc, hoverDuration)
				gb.Children(func() { ui.Icon(c, siPromptsGripVertical).Size(16, 16).TextColor(gc) })
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
					ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
						ui.Text(c, pr.Name).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
						ui.Text(c, "/prompts:"+pr.Name).FontSize(textXs).LineHeight(lhXs).Font(theme.FontMono).TextColor(mono)
					})
					ui.Text(c, oneLine(pr.Content)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
						Margin(sgTight, 0, 0, 0).MaxLines(2)
				})
				ui.Row(c).Gap(sgTight).AlignItems(ui.Center).Shrink(0).Children(func() {
					if g3GhostIcon(c, p, siPromptsPencil, 13, i18n.T("settings.prompts.edit", "Edit Prompt"), p.Foreground, p.Foreground, p.Muted.Alpha(0.5)).Clicked() {
						a.promptsOpen(st, &pr)
					}
					if g3GhostIcon(c, p, siPromptsTrash2, 13, i18n.T("settings.prompts.delete", "Delete Prompt"), red, redHover, redBg).Clicked() {
						st.deleteID = pr.ID
					}
				})
			})
		}
	})
	if st.dragID != "" && over != st.overID {
		st.overID = over
		at := func(id string) int { return slices.IndexFunc(st.local, func(q api.Prompt) bool { return q.ID == id }) }
		if cur, to := at(st.dragID), at(over); over != st.dragID && cur >= 0 && to >= 0 {
			moved := st.local[cur]
			st.local = slices.Insert(slices.Delete(st.local, cur, cur+1), to, moved)
			c.Invalidate()
		}
	}
	// handleDragEnd: released anywhere, a drop or not.
	if st.dragID != "" && !anyDragging {
		a.promptsDragFinish(st)
	}
}

// promptsDialogChrome is the edit dialog's height besides the content
// box: header, the Name field and its hint, the Content label, the error
// line, the footer and the paddings between them.
const promptsDialogChrome = 250

func (a *App) promptsDialogs(c *ui.Context, p *theme.Palette, st *promptsState) {
	T := i18n.T
	fg := g3DialogFg(p)
	label := func(s string) {
		ui.Text(c, s).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(fg).Margin(0, 0, sgFieldY, 0)
	}
	// Add/Edit: Escape and the backdrop only close it (onOpenChange);
	// Cancel and Save also reset the form.
	g3Dialog(c, p, "prompts-edit", &st.dlg, st.dialogOpen, func() { st.dialogOpen = false }, func() {
		title := T("settings.prompts.add", "Add Prompt")
		if st.editing != nil {
			title = T("settings.prompts.edit", "Edit Prompt")
		}
		g3DialogHeader(c, p, title)
		// A long prompt must not push Cancel and Save out of the window:
		// the content box stops growing at what the window leaves it and
		// scrolls inside (the caret stays in view), and the body between
		// the fixed header and footer scrolls when even that is too tall.
		_, wh := c.Size()
		lines := max(3, int((wh*0.9-promptsDialogChrome)/(textSm*lhSm)))
		ui.Scroll(c.Key("prompt-body")).Grow(1).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(0, sgDialogPad).Gap(sgStackY).Children(func() {
				ui.Column(c).Children(func() {
					label(T("settings.prompts.name", "Name"))
					before := st.name
					g3Input(c.Key("prompt-name"), p, &st.name, T("settings.prompts.namePlaceholder", "")).TextColor(fg)
					if st.name != before {
						st.err = ""
					}
					sDesc(c, p, T("settings.prompts.nameHint", ""), 0).Margin(sgHintY, 0, 0, 0)
				})
				ui.Column(c).Children(func() {
					label(T("settings.prompts.content", "Content"))
					before := st.content
					g3Textarea(c.Key("prompt-content"), p, &st.content, T("settings.prompts.contentPlaceholder", ""), lines).TextColor(fg)
					if st.content != before {
						st.err = ""
					}
				})
				if st.err != "" {
					ui.Text(c, st.err).FontSize(textSm).LineHeight(lhSm).TextColor(ui.Hex("#b37c77"))
				}
			})
		})
		g3DialogFooter(c, func() {
			if g3Button(c, p, false, T("common.cancel", "Cancel"), false).Clicked() {
				promptsClose(st)
			}
			if sButton(c, p, btnPrimary, T("common.save", "Save"), false).Clicked() {
				a.promptsSave(st)
			}
		})
	})

	g3Dialog(c, p, "prompts-delete", &st.del, st.deleteID != "", func() { st.deleteID = "" }, func() {
		g3DialogHeader(c, p, T("settings.prompts.delete", "Delete Prompt"))
		ui.Column(c).Padding(sgIconX, sgDialogPad).Children(func() {
			col := ui.Hex("#4a5565")
			if p.Dark {
				col = ui.Hex("#99a1af")
			}
			ui.Text(c, T("settings.prompts.deleteConfirm", "")).FontSize(textSm).LineHeight(lhSm).TextColor(col)
		})
		g3DialogFooter(c, func() {
			if g3Button(c, p, false, T("common.cancel", "Cancel"), false).Clicked() {
				st.deleteID = ""
			}
			if g3Button(c, p, true, T("common.delete", "Delete"), false).Clicked() && st.deleteID != "" {
				a.promptsDelete(st, st.deleteID)
			}
		})
	})
}
