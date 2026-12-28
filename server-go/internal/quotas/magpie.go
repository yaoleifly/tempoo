package quotas

import (
	"context"
	"time"
)

// magpieEvery: Magpie answers from what it has kept and asks no vendor.
const magpieEvery = 2 * time.Minute

// Magpie reads the accounts of the Magpie gateways set up as providers.
// cards is providers.Service.MagpieQuotaCards.
func Magpie(cards func(ctx context.Context, refresh bool) ([]any, bool)) Source {
	return cardSource("magpie", magpieEvery, cards)
}

// cardSource turns a list of gateway-shaped account cards into a Source.
func cardSource(name string, every time.Duration, cards func(ctx context.Context, refresh bool) ([]any, bool)) Source {
	return Source{Name: name, Every: every, Read: func(ctx context.Context, refresh bool) ([]Account, bool) {
		list, ok := cards(ctx, refresh)
		if !ok {
			return nil, false
		}
		var out []Account
		for _, e := range list {
			c := obj(e)
			if c == nil {
				continue
			}
			a := Account{
				Provider: text(c, "provider"), Icon: text(c, "icon"), Name: text(c, "name"), Account: text(c, "account"),
				Plan: text(c, "plan"), Balance: text(c, "balance"), AsOf: text(c, "asOf"),
			}
			if a.Provider == "" {
				a.Provider = a.Name
			}
			ws, _ := c.Val("windows").([]any)
			for _, e := range ws {
				w := obj(e)
				used, _ := num(w, "used")
				a.Windows = append(a.Windows, Window{
					Name: text(w, "name"), Group: text(w, "group"), Used: used, Display: text(w, "display"),
					Text: text(w, "text"), Unlimited: w != nil && w.Val("unlimited") == true, ResetsAt: text(w, "resetsAt"),
				})
			}
			out = append(out, a)
		}
		return out, true
	}}
}
