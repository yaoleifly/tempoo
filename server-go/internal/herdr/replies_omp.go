package herdr

// omp writes the next message it expects of the user itself (its
// composer.predictions setting, on by default): the ghost text in its own
// composer. It has read the whole conversation where Alma's tool model reads
// the last question and answer, and it is already paid for, so an omp chat
// takes omp's prediction first (X: @eiyuuzaki2333) and the tool model's only
// when omp has none for the turn.
//
// omp keeps each prediction in the session file as a row after the turn's
// last message:
//
//	{"type":"model_usage","purpose":"composer-prediction","stopReason":"stop",
//	 "completion":{"reply":"Run the tests","offered":true}, …}

import (
	"context"
	"os"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	ompPredictionPurpose = "composer-prediction"
	ompPredictionSkip    = "NO_PREDICTION" // what the model answers to offer nothing
	ompPredictionMaxLen  = 500
	// ompPredictionTurns is how many of the user's messages may pass without
	// a prediction before omp is taken not to write any (it is switched off,
	// the model can't do it, or something is typed in its own composer).
	ompPredictionTurns = 2
	// ompPredictionWait is how long after the turn's end omp may still be at
	// it: it gives up at 15 s.
	ompPredictionWait = 16 * time.Second
	ompPredictionPoll = 300 * time.Millisecond
)

var (
	ompPredictionQuotes = lazyre.New("^(?:\"([^\"]*)\"|“([^“”]*)”|`([^`]*)`)$")
	ompPredictionMark   = lazyre.New(`^\s*(?:[-*•]|\d{1,2}[.)])\s+`)
)

// OmpPrediction is what an omp session file says about the turn it ends with.
type OmpPrediction struct {
	// Replies are omp's own, none when it offered nothing.
	Replies []string
	// Row is whether omp left a row for the turn, offered or not.
	Row bool
	// Pending is a finished turn omp has not answered for yet, in a session
	// where it does predict. Unknown is one in a session that does not show
	// whether it does (its first turn, or one too long to look past).
	Pending, Unknown bool
	// At is when the pending or unknown turn ended (ms).
	At float64
}

// ReadOmpPrediction reads lines, the end of an omp session file. The rows
// after the last message are looked at as omp's restore() does: a declined,
// failed or late prediction, or a compaction, leaves none.
func ReadOmpPrediction(lines []string) OmpPrediction {
	ended := false
	var at float64
	asked := 0
	for i := len(lines) - 1; i >= 0; i-- {
		v, err := jsonx.Parse([]byte(lines[i]))
		if err != nil {
			continue
		}
		o, ok := jsonx.AsObject(v)
		if !ok {
			continue
		}
		kind, _ := o.Val("type").(string)
		purpose, _ := o.Val("purpose").(string)
		predicted := kind == "model_usage" && purpose == ompPredictionPurpose
		if ended {
			// The turn has none yet: is omp writing them at all?
			if predicted {
				return OmpPrediction{Pending: true, At: at}
			}
			if kind == "message" && ompRole(o) == "user" {
				if asked++; asked > ompPredictionTurns {
					return OmpPrediction{}
				}
			}
			continue
		}
		switch {
		case predicted:
			return OmpPrediction{Replies: ompPredictionReplies(o), Row: true}
		case kind == "compaction" || kind == "branch_summary" || kind == "reset_boundary":
			return OmpPrediction{}
		case kind == "custom_message":
			if t, _ := o.Val("customType").(string); !ompAside(t) && !jsonx.Truthy(o.Val("excludeFromContext")) {
				return OmpPrediction{}
			}
		case kind == "message":
			m, _ := jsonx.AsObject(o.Val("message"))
			if m == nil || jsonx.Truthy(m.Val("excludeFromContext")) {
				continue
			}
			role, _ := m.Val("role").(string)
			if t, _ := m.Val("customType").(string); role == "custom" && ompAside(t) {
				continue
			}
			if stop, _ := m.Val("stopReason").(string); role != "assistant" || stop != "stop" {
				return OmpPrediction{} // at work, or stopped: nothing is coming
			}
			ts, _ := o.Val("timestamp").(string)
			t, err := time.Parse(time.RFC3339Nano, ts)
			if err != nil {
				return OmpPrediction{}
			}
			ended, at = true, float64(t.UnixMilli())
		}
	}
	return OmpPrediction{Unknown: ended, At: at}
}

func ompRole(o *jsonx.Object) string {
	m, _ := jsonx.AsObject(o.Val("message"))
	if m == nil {
		return ""
	}
	role, _ := m.Val("role").(string)
	return role
}

// ompAside is a row that belongs to no turn, so it may follow a finished one.
func ompAside(customType string) bool {
	return customType == "advisor" || customType == "eval-state-context"
}

// ompPredictionReplies is a prediction row's text as omp shows it: one line,
// or one reply a line when it was asked for alternatives.
func ompPredictionReplies(o *jsonx.Object) []string {
	c, _ := jsonx.AsObject(o.Val("completion"))
	if stop, _ := o.Val("stopReason").(string); c == nil || stop != "stop" || o.Val("activeLeafId") != nil || c.Val("offered") == false {
		return nil
	}
	text, _ := c.Val("reply").(string)
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	var out []string
	seen := map[string]bool{}
	for i, l := range lines {
		if len(out) == RepliesMax {
			break
		}
		if len(lines) > 1 {
			l = ompPredictionMark.ReplaceAllString(l, "")
		}
		l = strings.Join(strings.Fields(l), " ")
		if m := ompPredictionQuotes.FindStringSubmatch(l); m != nil {
			l = strings.TrimSpace(m[1] + m[2] + m[3])
		}
		if strings.Contains(l, ompPredictionSkip) {
			if len(out) == 0 {
				return nil
			}
			continue
		}
		if l == "" || utf8.RuneCountInString(l) > ompPredictionMaxLen || i == 0 && len(lines) > 1 && strings.HasSuffix(l, ":") {
			continue
		}
		if k := strings.ToLower(l); !seen[k] {
			seen[k] = true
			out = append(out, l)
		}
	}
	return out
}

// OmpReplies is omp's own prediction for the turn file ends with, waited for
// while omp may still be writing it; none when it offers nothing. predicts is
// what the sessions read before said, for one that can't tell by itself.
func OmpReplies(ctx context.Context, file string, predicts *atomic.Bool) []string {
	size := int64(-1)
	var got OmpPrediction
	for {
		if st, err := os.Stat(file); err != nil {
			return nil
		} else if st.Size() != size {
			size = st.Size()
			got = ReadOmpPrediction(TailLines(file, 0))
		}
		if got.Row {
			predicts.Store(true)
			return got.Replies
		}
		if !got.Pending && !(got.Unknown && predicts.Load()) {
			return nil
		}
		if float64(time.Now().UnixMilli())-got.At > float64(ompPredictionWait.Milliseconds()) {
			if got.Unknown {
				predicts.Store(false)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(ompPredictionPoll):
		}
	}
}

// ompReplies are OmpReplies of the pane's session, for an omp pane on this
// machine.
func (r *Runtime) ompReplies(ctx context.Context, paneID, agent string) []string {
	if agent != "omp" || paneID == "" || r.Transcripts == nil || r.Router.remoteAddress(paneID) != "" {
		return nil
	}
	found, _, ok := r.ongoingTranscript(paneID, agent)
	if !ok {
		return nil
	}
	return OmpReplies(ctx, found.Path, &r.ompPredicts)
}
