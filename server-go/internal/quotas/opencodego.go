package quotas

import (
	"context"
	"time"
)

// openCodeGoEvery: nothing here tells when the plan was used, so the vendor
// is asked on the clock.
const openCodeGoEvery = 5 * time.Minute

// OpenCodeGo reads the plan usage of the opencode-go providers set up here
// (5-hour, weekly and monthly meters). cards is
// providers.Service.OpenCodeGoQuotaCards.
func OpenCodeGo(cards func(ctx context.Context, refresh bool) ([]any, bool)) Source {
	return cardSource("opencode-go", openCodeGoEvery, cards)
}
