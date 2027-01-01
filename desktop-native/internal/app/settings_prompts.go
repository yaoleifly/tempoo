package app

import (
	"errors"
	"slices"
	"sort"
	"strconv"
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
	count := ""
	if len(st.local) > 0 {
		count = strconv.Itoa(len(st.local))
	}
	page.Children(func() {
		sGroupActs(c.Key("prompts"), p, T("settings.prompts.title", "Prompts"), count, func() {
			if sActText(c.Key("prompts-add"), p, btnGhost, siPromptsPlus, T("settings.prompts.add", "Add prompt"), false) {
				a.promptsOpen(st, nil)
			}
		}, func() {
			switch {
			case !st.loaded:
				sLoadingRow(c, p)
			case len(st.local) == 0:
				sEmptyRow(c, p, T("settings.prompts.noPrompts", "No prompts yet"), T("settings.prompts.description", ""))
			default:
				a.promptsList(c, p, st)
			}
		})
	})
	a.promptsDialogs(c, p, st)
}

// promptsList is the prompts in the order the chat's / menu has them,
// which dragging a row by its grip changes.
func (a *App) promptsList(c *ui.Context, p *theme.Palette, st *promptsState) {
	anyDragging := false
	// over is the row the dragged one is over, moved to after the rows:
	// moving it inside the loop shifted the rows still to come, so one was
	// built twice under one key and the page fell over mid-drag, losing
	// the drag (Discord: humorce).
	over := ""
	for _, pr := range slices.Clone(st.local) {
		row := sItemRow(c, p, "prompt-"+pr.ID, sItem{
			lead: func() {
				ui.Box(c).Shrink(0).Cursor(ui.CursorGrab).Children(func() {
					ui.Icon(c, siPromptsGripVertical).Size(16, 16).TextColor(p.MutedForeground.Alpha(0.6))
				})
			},
			name: pr.Name, sub: oneLine(pr.Content),
			acts: func(op float32) {
				if sItemAct(c, p, siPromptsPencil, i18n.T("settings.prompts.edit", "Edit prompt"), op) {
					a.promptsOpen(st, &pr)
				}
				if sItemDel(c, p, siPromptsTrash2, i18n.T("settings.prompts.delete", "Delete prompt"), op) {
					st.deleteID = pr.ID
				}
			},
		}).Drag(promptsDrag(pr.ID)).Label(pr.Name)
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
		if st.dragID == pr.ID {
			row.Background(p.Muted).Opacity(0.5)
		}
	}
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
		title := T("settings.prompts.add", "Add prompt")
		if st.editing != nil {
			title = T("settings.prompts.edit", "Edit prompt")
		}
		g3DialogHeader(c, p, title)
		// A long prompt must not push Cancel and Save out of the window:
		// the content box stops growing at what the window leaves it and
		// scrolls inside (the caret stays in view), and the body between
		// the fixed header and footer scrolls when even that is too tall.
		_, wh := c.Size()
		lines := max(3, int((wh*0.9-promptsDialogChrome)/(textSm*lhSm)))
		ui.Scroll(c.Key("prompt-body")).Grow(1).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(sgStep6, sgDialogPad).Gap(sgStackY).Children(func() {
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
					ui.Text(c, st.err).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive)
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
		g3DialogHeader(c, p, T("settings.prompts.delete", "Delete prompt"))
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
