package app

import (
	"encoding/json"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// qwNtServerBatches is set once the server has sent an inbox_mail_batch
// frame (server-patches/notify-events.patch): from then on the batch frame
// alone raises the new-mail notification, exactly once per ingest batch as
// notifyNewMail does, and the per-item 1.5s window is not used.
var qwNtServerBatches bool

// qwNtMailBatchEvent handles inbox_mail_batch
// {accountId, accountName, notify, mails:[{from, subject}]}. Runs on the UI
// thread.
func (a *App) qwNtMailBatchEvent(data json.RawMessage) {
	var d struct {
		AccountID   string `json:"accountId"`
		AccountName string `json:"accountName"`
		Notify      bool   `json:"notify"`
		Mails       []struct {
			From    string `json:"from"`
			Subject string `json:"subject"`
		} `json:"mails"`
	}
	if json.Unmarshal(data, &d) != nil || !a.qwNtClaim() {
		return
	}
	qwNtServerBatches = true
	// Items of this batch that arrived before the flag was set: the batch
	// frame replaces their window.
	if b := qwNtMail[d.AccountID]; b != nil {
		if b.timer != nil {
			b.timer.Stop()
		}
		delete(qwNtMail, d.AccountID)
	}
	if !d.Notify || len(d.Mails) == 0 {
		return
	}
	mails := make([][2]string, 0, len(d.Mails))
	for _, m := range d.Mails {
		mails = append(mails, [2]string{m.From, m.Subject})
	}
	title, msg, cta := qwNtMailCopy(i18n.Catalog(), d.AccountName, mails)
	a.qwNtNotify(qwNtNotification{
		Title: title, Message: msg, CTA: cta,
		OnClick: func() { a.openSettingsTab("channels", "email") },
	})
}
