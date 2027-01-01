package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// EmailChannelSettings.tsx: the mailbox accounts card (with its add
// form) and the inbox card with its status filter, expandable items and
// draft confirm-send.

type chEmailForm struct {
	name, email, imapHost, imapPort, smtpHost, smtpPort, username, password string
	imapTLS, smtpTLS                                                        bool
	// What the address last filled in: a field still holding it follows
	// the address as it is typed, one the user changed is left alone
	// (Discord: Melvin — typing user@gmail.com froze the host at "imap.g").
	autoIMAP, autoSMTP, autoUser string
}

// chEmailFill fills username and hosts from the address. A field is
// filled while it is empty or still holds what the address filled in.
func (f *chEmailForm) chEmailFill() {
	at := strings.Index(f.email, "@")
	if at < 0 {
		return
	}
	domain := f.email[at+1:]
	if f.username == "" || f.username == f.autoUser {
		f.username, f.autoUser = f.email, f.email
	}
	if domain == "" {
		return
	}
	if f.imapHost == "" || f.imapHost == f.autoIMAP {
		f.imapHost, f.autoIMAP = "imap."+domain, "imap."+domain
	}
	if f.smtpHost == "" || f.smtpHost == f.autoSMTP {
		f.smtpHost, f.autoSMTP = "smtp."+domain, "smtp."+domain
	}
}

// chEmailFormOf is the form for editing a saved mailbox; the password
// stays empty and an empty one keeps the saved password.
func chEmailFormOf(acc api.CHEmailAccount) chEmailForm {
	port := func(n, def int) string {
		if n == 0 {
			n = def
		}
		return strconv.Itoa(n)
	}
	return chEmailForm{
		name: acc.Name, email: acc.Email, username: acc.Username,
		imapHost: acc.IMAPHost, imapPort: port(acc.IMAPPort, 993), imapTLS: acc.IMAPSecure,
		smtpHost: acc.SMTPHost, smtpPort: port(acc.SMTPPort, 465), smtpTLS: acc.SMTPSecure,
	}
}

// chEmailHostMsg names the host in a test failure ("IMAP: EOF" →
// "IMAP imap.g:993: EOF"), so a wrong host is plain to see.
func chEmailHostMsg(msg string, f chEmailForm) string {
	hp := func(h, p, def string) string {
		if p == "" {
			p = def
		}
		return strings.TrimSpace(h) + ":" + p
	}
	msg = strings.Replace(msg, "IMAP: ", "IMAP "+hp(f.imapHost, f.imapPort, "993")+": ", 1)
	return strings.Replace(msg, "SMTP: ", "SMTP "+hp(f.smtpHost, f.smtpPort, "465")+": ", 1)
}

func chNewEmailForm() chEmailForm {
	return chEmailForm{imapPort: "993", smtpPort: "465", imapTLS: true, smtpTLS: true}
}

type chEmailState struct {
	asked      bool
	accounts   []api.CHEmailAccount
	accLoading bool

	showAdd    bool
	editingID  string // the saved mailbox the form edits ("" adds one)
	form       chEmailForm
	formInit   bool
	formBusy   string // "", "test", "save"
	formError  string
	formResult string
	checkingID string

	filter       string
	inbox        []api.CHInboxItem
	inboxFor     string
	inboxLoading bool
	inboxAt      time.Time

	expanded  string
	detail    *api.CHInboxDetail
	itemBusy  string
	itemError string
}

func (a *App) chEmailLoadAccounts(em *chEmailState) {
	client := a.client
	if client == nil {
		return
	}
	go func() {
		list, err := client.CHEmailAccounts(a.ctx)
		a.update(func() {
			em.accLoading = false
			if err == nil {
				em.accounts = list
			}
		})
	}()
}

func (a *App) chEmailLoadInbox(em *chEmailState) {
	client := a.client
	if client == nil {
		return
	}
	status := em.filter
	em.inboxFor, em.inboxAt = status, time.Now()
	go func() {
		list, err := client.CHEmailInbox(a.ctx, status, 50)
		a.update(func() {
			if em.inboxFor != status {
				return
			}
			em.inboxLoading = false
			if err == nil {
				em.inbox = list
			}
		})
	}()
}

func (a *App) chEmailLoadDetail(em *chEmailState, id string) {
	client := a.client
	if client == nil {
		return
	}
	go func() {
		d, err := client.CHEmailItem(a.ctx, id)
		a.update(func() {
			if em.expanded != id {
				return
			}
			em.detail = d
			if err != nil {
				em.detail = nil
			}
		})
	}()
}

func (f *chEmailForm) payload() map[string]any {
	port := func(s string, def int) int {
		if n, err := strconv.Atoi(s); err == nil && n != 0 {
			return n
		}
		return def
	}
	m := map[string]any{
		"email": f.email, "imapHost": f.imapHost, "imapPort": port(f.imapPort, 993), "imapSecure": f.imapTLS,
		"smtpHost": f.smtpHost, "smtpPort": port(f.smtpPort, 465), "smtpSecure": f.smtpTLS, "password": f.password,
	}
	if f.name != "" {
		m["name"] = f.name
	}
	m["username"] = f.username
	if f.username == "" {
		m["username"] = f.email
	}
	return m
}

func (a *App) chEmail(c *ui.Context, p *theme.Palette, st *chState) {
	em := &st.em
	if !em.formInit {
		em.form, em.formInit, em.filter = chNewEmailForm(), true, "pending"
	}
	if !em.asked && a.client != nil {
		em.asked, em.accLoading, em.inboxLoading = true, true, true
		a.chEmailLoadAccounts(em)
		a.chEmailLoadInbox(em)
	}
	a.chEmailAccounts(c, p, em)
	if em.showAdd {
		a.chEmailForm(c, p, em)
	}
	if len(em.accounts)+len(em.inbox) > 0 {
		a.chEmailInbox(c.Key("em-inbox"), p, em)
	}
}

func (a *App) chEmailAccounts(c *ui.Context, p *theme.Palette, em *chEmailState) {
	T := i18n.T
	count := ""
	if n := len(em.accounts); n > 0 {
		count = fmt.Sprint(n)
	}
	sGroupActs(c.Key("em-acc"), p, T("channels.email.title", "Email accounts"), count, func() {
		if sActText(c.Key("add-acc"), p, btnGhost, siChPlus, T("channels.email.addAccount", "Add account"), false) {
			if em.showAdd && em.editingID == "" {
				em.showAdd = false
			} else {
				em.form, em.editingID, em.showAdd, em.formError, em.formResult = chNewEmailForm(), "", true, "", ""
			}
		}
	}, func() {
		switch {
		case em.accLoading || (a.client == nil && !em.asked):
			sLoadingRow(c, p)
		case len(em.accounts) == 0:
			sEmptyRow(c, p, T("channels.email.noAccounts", "No email accounts yet"), T("channels.email.description", ""))
		}
		for _, acc := range em.accounts {
			a.chEmailAccountRow(c, p, em, acc)
		}
	})
}

func (a *App) chEmailAccountRow(c *ui.Context, p *theme.Palette, em *chEmailState, acc api.CHEmailAccount) {
	T := i18n.T
	update := func(patch map[string]any) {
		client := a.client
		if client == nil {
			return
		}
		go func() {
			_ = client.CHEmailUpdate(a.ctx, acc.ID, patch)
			a.update(func() { a.chEmailLoadAccounts(em) })
		}()
	}
	dot := p.MutedForeground.Alpha(0.4)
	switch acc.Status {
	case "connected":
		dot = g5Green500
	case "error":
		dot = p.Destructive
	}
	tip := acc.StatusError
	if tip == "" {
		tip = acc.Status
	}
	name, under := acc.Name, []string{acc.Email}
	if name == "" || name == acc.Email {
		name, under = acc.Email, nil
	}
	if acc.StatusError != "" {
		if acc.Status == "error" && acc.IMAPHost != "" {
			under = append(under, acc.IMAPHost)
		}
		under = append(under, acc.StatusError)
	}
	line := strings.Join(under, " · ")
	checking := em.checkingID == acc.ID
	sItemRow(c, p, "acc-"+acc.ID, sItem{name: name, sub: line, subLines: 2, alert: acc.Status == "error", dim: !acc.Enabled, keep: checking,
		lead: func() { g5Dot(c, dot).Tooltip(tip) },
		badges: func() {
			if acc.PendingCount > 0 {
				mgBadge(c, p, T("channels.email.pendingBadge", "{{count}} pending", "count", fmt.Sprint(acc.PendingCount)), false)
			}
		},
		acts: func(op float32) {
			bell, label := siChBell, T("channels.email.notifyOn", "Notifications on")
			if !acc.Notify {
				bell, label = siChBellOff, T("channels.email.notifyOff", "Notifications off")
			}
			if sItemAct(c.Key("notify"), p, bell, label, op) {
				update(map[string]any{"notify": !acc.Notify})
			}
			if checking {
				box := ui.Box(c).Size(swControlH, swControlH)
				box.Children(func() { g2Spinner(c, box, 13, p.MutedForeground) })
			} else if sItemAct(c.Key("check"), p, siChRefreshCw, T("channels.email.checkNow", "Check for new mail"), op) {
				a.chEmailCheck(em, acc.ID)
			}
			if sItemAct(c.Key("edit"), p, artXIPencil, T("common.edit", "Edit"), op) {
				em.form, em.editingID, em.showAdd, em.formError, em.formResult = chEmailFormOf(acc), acc.ID, true, "", ""
			}
			if sItemDel(c.Key("delete"), p, siChTrash2, T("common.delete", "Delete"), op) {
				a.wsConfirm(T("channels.email.deleteConfirm", "Delete {{name}}?", "name", acc.Name), func() {
					client := a.client
					if client == nil {
						return
					}
					go func() {
						_ = client.CHEmailDelete(a.ctx, acc.ID)
						a.update(func() { a.chEmailLoadAccounts(em) })
					}()
				})
			}
		},
		tail: func() {
			if sSwitch(c, p, acc.Name, acc.Enabled) {
				update(map[string]any{"enabled": !acc.Enabled})
			}
		}})
}

func (a *App) chEmailTest(em *chEmailState) {
	client := a.client
	if client == nil {
		return
	}
	T := i18n.T
	em.formBusy, em.formError, em.formResult = "test", "", ""
	payload, form := em.form.payload(), em.form
	if em.editingID != "" {
		payload["accountId"] = em.editingID
	}
	go func() {
		imap, smtp, msg, err := client.CHEmailTest(a.ctx, payload)
		a.update(func() {
			em.formBusy = ""
			switch {
			case err != nil:
				em.formError = d6ErrText(err)
			case imap && smtp:
				em.formResult = T("channels.email.testOk", "IMAP and SMTP work")
			case msg != "":
				em.formError = chEmailHostMsg(msg, form)
			default:
				em.formError = T("channels.email.testFailed", "Connection failed")
			}
		})
	}()
}

// chEmailSave tests the settings first and saves only when IMAP and SMTP
// both answer, so a mailbox that cannot connect is never stored and left
// retrying in [error] (Discord: Melvin).
func (a *App) chEmailSave(em *chEmailState) {
	client := a.client
	if client == nil {
		return
	}
	T := i18n.T
	em.formBusy, em.formError, em.formResult = "save", "", ""
	payload, form, id := em.form.payload(), em.form, em.editingID
	test := map[string]any{}
	for k, v := range payload {
		test[k] = v
	}
	if id != "" {
		test["accountId"] = id
	}
	go func() {
		imap, smtp, msg, err := client.CHEmailTest(a.ctx, test)
		if err == nil && imap && smtp {
			msg = ""
			if id != "" {
				err = client.CHEmailUpdate(a.ctx, id, payload)
			} else {
				err = client.CHEmailCreate(a.ctx, payload)
			}
		} else if err == nil {
			if msg == "" {
				msg = T("channels.email.testFailed", "Connection failed")
			}
			msg = chEmailHostMsg(msg, form)
		}
		a.update(func() {
			em.formBusy = ""
			switch {
			case err != nil:
				em.formError = d6ErrText(err)
			case msg != "":
				em.formError = msg
			default:
				em.form, em.editingID, em.showAdd, em.formResult = chNewEmailForm(), "", false, ""
				a.chEmailLoadAccounts(em)
			}
		})
	}()
}

func (a *App) chEmailCheck(em *chEmailState, id string) {
	client := a.client
	if client == nil {
		return
	}
	em.checkingID = id
	go func() {
		err := client.CHEmailCheck(a.ctx, id)
		a.update(func() {
			em.checkingID = ""
			if err != nil {
				return // w7: origin refreshes only on success (the status dot shows the failure)
			}
			a.chEmailLoadAccounts(em)
			a.chEmailLoadInbox(em)
		})
	}()
}

func (a *App) chEmailInbox(c *ui.Context, p *theme.Palette, em *chEmailState) {
	T := i18n.T
	sGroupActs(c, p, T("channels.email.inboxTitle", "Inbox"), "", func() {
		var opts []selOpt
		for _, f := range []string{"pending", "done", "dismissed"} {
			opts = append(opts, selOpt{f, T("channels.email.status_"+f, strings.ToUpper(f[:1])+f[1:])})
		}
		if f, ok := sSegmented(c, p, "em-filter", em.filter, opts); ok && f != em.filter {
			em.filter, em.inboxLoading = f, true
			a.chEmailLoadInbox(em)
		}
	}, func() {
		switch {
		case em.inboxLoading:
			sLoadingRow(c, p)
			return
		case len(em.inbox) == 0:
			sEmptyRow(c, p, T("channels.email.inboxEmpty", "Nothing here"), T("channels.email.inboxHint", ""))
		}
		for _, it := range em.inbox {
			a.chEmailItem(c, p, em, it)
		}
	})
}

func (a *App) chEmailItem(c *ui.Context, p *theme.Palette, em *chEmailState, it api.CHInboxItem) {
	T := i18n.T
	open := em.expanded == it.ID
	name, from := it.Subject, it.From
	if name == "" {
		name = T("channels.email.noSubject", "(no subject)")
	}
	if from == "" {
		from = "?"
	}
	if it.Snippet != "" {
		from += " · " + it.Snippet
	}
	row := sItem{keep: open, body: func() {
		if sItemOpener(c.Key("head"), p, name, open, sItem{name: name, sub: from, badges: func() {
			if it.HasDraft && it.SentAt == "" {
				mgBadge(c, p, T("channels.email.draftBadge", "Draft"), false)
			}
			if it.AttachmentCount > 0 {
				ui.Row(c).Gap(sgTextY).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Icon(c, siChPaperclip).Size(10, 10).TextColor(p.MutedForeground)
					ui.Text(c, fmt.Sprint(it.AttachmentCount)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				})
			}
		}}) {
			if open {
				em.expanded, em.detail = "", nil
			} else {
				em.expanded, em.detail = it.ID, nil
				a.chEmailLoadDetail(em, it.ID)
			}
		}
	}}
	if open {
		row.below = func() { a.chEmailDetail(c.Key("detail"), p, em, it.ID) }
	}
	sItemRow(c, p, "item-"+it.ID, row)
}

func (a *App) chEmailItemAction(em *chEmailState, id string, fn func() error) {
	em.itemBusy, em.itemError = id, ""
	go func() {
		err := fn()
		a.update(func() {
			em.itemBusy = ""
			if err != nil {
				em.itemError = d6ErrText(err)
				return // w7: origin refreshes only after a successful action
			}
			a.chEmailLoadInbox(em)
			if em.expanded != "" {
				a.chEmailLoadDetail(em, em.expanded)
			}
		})
	}()
}

// chEmailDetail is the open mail: its text, what came with it, the draft
// that waits to be sent, and what to do with it.
func (a *App) chEmailDetail(c *ui.Context, p *theme.Palette, em *chEmailState, id string) {
	T := i18n.T
	client := a.client
	d := em.detail
	busy := em.itemBusy == id
	if d == nil {
		sgSpinner(c, p, 13)
		return
	}
	quiet := func(s string) ui.Element {
		return ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
	}
	mail := func(key, text string, h float32) {
		ui.Scroll(c.Key(key)).MaxHeight(h).Children(func() {
			ui.Text(c, text).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).Wrap()
		})
	}
	ui.Column(c).Gap(sgInlineX).Children(func() {
		quiet(d.FromAddr + " → " + strings.Join(d.ToAddrs, ", ") + " · " + d.Date)
		ui.Box(c).Padding(sgNestPad).Radius(sgNestRadius).Background(p.Muted.Alpha(0.5)).Children(func() { mail("body", d.BodyText, 200) })
		for _, at := range d.Attachments {
			ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Tooltip(at.Path).Children(func() {
				ui.Icon(c, siChPaperclip).Size(11, 11).Shrink(0).TextColor(p.MutedForeground)
				quiet(at.Filename).MaxLines(1).Ellipsis("…")
			})
		}
		if d.Draft != nil && d.SentAt == "" {
			ui.Column(c.Key("draft")).Gap(sgInlineX).Padding(sgNestPad).Radius(sgNestRadius).Border(1, p.Border).Children(func() {
				ui.Text(c, T("channels.email.draftTo", "To: {{to}}", "to", strings.Join(d.Draft.To, ", "))+" · "+d.Draft.Subject).
					FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Foreground)
				mail("draft-body", d.Draft.Body, 140)
				ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
					if wsButton(c.Key("send"), p, btnPrimary, nil, sgTight, T("channels.email.confirmSend", "Confirm & send"), swControlH, busy, busy).Clicked() && !busy && client != nil {
						a.chEmailItemAction(em, id, func() error { return client.CHEmailSendDraft(a.ctx, id) })
					}
					if sButton(c.Key("discard"), p, btnGhost, T("channels.email.discardDraft", "Discard draft"), busy).Clicked() && !busy && client != nil {
						a.chEmailItemAction(em, id, func() error { return client.CHEmailClearDraft(a.ctx, id) })
					}
				})
			})
		}
		if d.SentAt != "" {
			quiet(T("channels.email.sentAt", "Sent {{at}}", "at", d.SentAt))
		}
		ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
			set := func(key, label, status string, v btnVariant) {
				if sButton(c.Key(key), p, v, label, busy).Clicked() && client != nil && !busy {
					a.chEmailItemAction(em, id, func() error { return client.CHEmailSetStatus(a.ctx, id, status) })
				}
			}
			if d.Status != "done" {
				set("done", T("channels.email.markDone", "Mark done"), "done", btnOutline)
			}
			if d.Status == "pending" {
				set("dismiss", T("channels.email.dismiss", "Dismiss"), "dismissed", btnGhost)
			} else {
				set("reopen", T("channels.email.reopen", "Reopen"), "pending", btnGhost)
			}
			if em.itemError != "" && em.itemBusy == "" {
				quiet(em.itemError).TextColor(p.Destructive)
			}
		})
	})
}

// chEmailForm is a new account, or the one being edited. The servers are
// worked out from the address, so they wait under Advanced.
func (a *App) chEmailForm(c *ui.Context, p *theme.Palette, em *chEmailState) {
	T := i18n.T
	f := &em.form
	title, saveLabel := T("channels.email.newAccount", "New account"), T("channels.email.save", "Connect")
	if em.editingID != "" {
		title, saveLabel = T("channels.email.editAccount", "Edit account"), T("common.save", "Save")
	}
	field := func(title, desc string, v *string, ph string, more func(in ui.Element)) {
		sRow(c.Key("f-"+title), p, title, desc, func() {
			in := g2Input(c.Key("in"), p, v, ph, 0).Width(sTextW).Label(title)
			if more != nil {
				more(in)
			}
		})
	}
	sGroup(c.Key("em-form"), p, title, func() {
		prev := f.email
		field(T("channels.email.address", "Email address"), "", &f.email, "you@example.com", func(in ui.Element) {
			if in.Changed() && f.email != prev {
				f.chEmailFill()
			}
		})
		field(T("channels.email.password", "Password"), T("channels.email.passwordHint", ""), &f.password, "", func(in ui.Element) { in.Password() })
		field(T("channels.email.accountName", "Name"), "", &f.name, f.email, nil)
		sBlock(c.Key("go"), p, func() {
			busy := em.formBusy != ""
			noPass := f.password == "" && em.editingID == ""
			ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Justify(ui.End).Children(func() {
				msg, fg := em.formResult, p.MutedForeground
				if em.formError != "" {
					msg, fg = em.formError, p.Destructive
				}
				ui.Box(c).Grow(1).MinWidth(0).Children(func() {
					if msg != "" {
						ui.Text(c, msg).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
					}
				})
				if sButton(c.Key("cancel"), p, btnGhost, T("common.cancel", "Cancel"), busy).Clicked() {
					em.form, em.editingID, em.showAdd, em.formError, em.formResult = chNewEmailForm(), "", false, "", ""
				}
				if wsButton(c.Key("test"), p, btnOutline, nil, sgTight, T("channels.email.test", "Test"), swControlH,
					busy || f.email == "" || noPass, em.formBusy == "test").Clicked() {
					a.chEmailTest(em)
				}
				if wsButton(c.Key("save"), p, btnPrimary, nil, sgTight, saveLabel, swControlH,
					busy || f.email == "" || noPass || f.imapHost == "" || f.smtpHost == "", em.formBusy == "save").Clicked() {
					a.chEmailSave(em)
				}
			})
		})
	})
	sAdvanced(c, p, "ch-email-form", nil, func() {
		field(T("channels.email.username", "Username"), "", &f.username, f.email, nil)
		host := func(key, title string, host, port *string, hostPh, portPh string, tls *bool) {
			sRow(c.Key(key), p, title, "", func() {
				ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
					g2Input(c.Key("host"), p, host, hostPh, 0).Width(sTextW).Label(title)
					g2Input(c.Key("port"), p, port, portPh, 0).Width(56).Label(title + " · " + T("channels.email.port", "Port"))
					ui.Text(c, "TLS").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					if sSwitch(c, p, key+" TLS", *tls) {
						*tls = !*tls
					}
				})
			})
		}
		host("imap", T("channels.email.imap", "IMAP server"), &f.imapHost, &f.imapPort, "imap.example.com", "993", &f.imapTLS)
		host("smtp", T("channels.email.smtp", "SMTP server"), &f.smtpHost, &f.smtpPort, "smtp.example.com", "465", &f.smtpTLS)
	})
}
