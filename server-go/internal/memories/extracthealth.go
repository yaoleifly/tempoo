package memories

// A memory model that can't be asked says so (Discord: Freedom). Its tool
// model was not open to the account; every extraction failed for days with
// nothing but a line in the log, and the turns were marked as extracted.
// Now the model the chat runs on does it instead, a turn nobody could read
// is not marked, and the failure is kept here: Settings → Memory shows it
// (GET /api/memories/stats, only while it lasts) and the clients hear of it
// once a streak.

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// extractTellAfter is the failures in a row before one that may pass by
// itself (a rate limit, a timeout, a 5xx) is told; a refusal is told at once.
const extractTellAfter = 3

// extractHealth is the streak of failures of the model extraction asks
// first; the zero value is a healthy one.
type extractHealth struct {
	mu      sync.Mutex
	failure *jsonx.Object
	// chosen is the tool model Settings named then ("" for none): the
	// failure is not shown once another is picked.
	chosen string
	model  string
	inARow int
	told   bool
}

// errModelGone: a provider that was there when the model was looked up.
var errModelGone = errors.New("tool model unavailable")

// errNotExtracted: no model could read the turn; it is not marked.
var errNotExtracted = errors.New("no model extracted the memories")

// extractFailed notes that model failed with err and that stoodIn ("" when
// none did) read the turn in its place.
func (s *Service) extractFailed(chosen, model, stoodIn string, err error) {
	h := &s.health
	h.mu.Lock()
	if h.failure == nil || h.model != model {
		h.inARow, h.told = 0, false
	}
	h.model, h.chosen = model, chosen
	h.inARow++
	f := jsonx.NewObject()
	f.Set("model", model)
	f.Set("error", extractReason(err))
	f.Set("at", dbrow.Now())
	f.Set("inARow", float64(h.inARow))
	if stoodIn != "" {
		f.Set("stoodIn", stoodIn)
	}
	h.failure = f
	tell := !h.told && (extractRefused(err) || h.inARow >= extractTellAfter)
	if tell {
		h.told = true
	}
	h.mu.Unlock()
	if tell && s.Failing != nil {
		s.Failing(f)
	}
}

// extractWorked ends the streak; clients that were told hear that too.
func (s *Service) extractWorked() {
	h := &s.health
	h.mu.Lock()
	told := h.told
	h.failure, h.model, h.chosen, h.inARow, h.told = nil, "", "", 0, false
	h.mu.Unlock()
	if told && s.Failing != nil {
		s.Failing(nil)
	}
}

// extractFailure is the failure to show, nil when the last extraction worked
// or Settings names another tool model by now.
func (s *Service) extractFailure(db *sql.DB) *jsonx.Object {
	h := &s.health
	h.mu.Lock()
	f, chosen := h.failure, h.chosen
	h.mu.Unlock()
	if f == nil || chosenToolModel(db) != chosen {
		return nil
	}
	return f
}

func chosenToolModel(db *sql.DB) string {
	res, err := toolmodel.Resolve(db, true)
	if err != nil {
		return ""
	}
	m, _ := res.Val("model").(string)
	return m
}

// extractRefused is a failure that asking again won't mend.
func extractRefused(err error) bool {
	if errors.Is(err, errModelGone) {
		return true
	}
	var api *provider.APICallError
	return errors.As(err, &api) && api.StatusCode >= 400 && !api.IsRetryable
}

// urlQuery is what may hold a key in an address an error quotes.
var urlQuery = lazyre.New(`(https?://[^\s"'?]+)\?[^\s"']*`)

const extractReasonMax = 200

// extractReason is err on one short line, its HTTP status in front.
func extractReason(err error) string {
	text := err.Error()
	var api *provider.APICallError
	if errors.As(err, &api) {
		if api.Message != "" {
			text = api.Message
		}
		if api.StatusCode != 0 && !strings.Contains(text, strconv.Itoa(api.StatusCode)) {
			text = strconv.Itoa(api.StatusCode) + " " + text
		}
	}
	text = strings.Join(strings.Fields(urlQuery.ReplaceAllString(text, "$1")), " ")
	if r := []rune(text); len(r) > extractReasonMax {
		text = strings.TrimSpace(string(r[:extractReasonMax])) + "…"
	}
	return text
}
