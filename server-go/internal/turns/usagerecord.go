// go-bridge(turn-finish): a Go turn's usage_records row is written in Go.
//
// finalizeTurn (server.ts) ends with a deferred databaseService.saveUsageRecord
// when the turn's postGenMetadata.usage was written: setImmediate, after the
// message_updated / generation_completed broadcasts. A Go turn now tells Node
// (outcome.usageRecordByGo) that it writes that row itself, and does so once
// /turn/finish answers: finalize has run (an `aborted` answer means it did
// not, and Node writes nothing then either). The row is saveUsageRecord's:
// id usage_<messageId>, provider from "providerId:modelId", the date from the
// assistant row's timestamp, missing counts 0, totalTokens ?? in + out, and
// an upsert of the counts on a re-save. ALMA_NODE_USAGE_RECORD=1 keeps it in
// Node.
package turns

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// usageRecordInGo reports whether Go writes the turn's usage row (kill
// switch ALMA_NODE_USAGE_RECORD=1).
func usageRecordInGo() bool { return os.Getenv("ALMA_NODE_USAGE_RECORD") != "1" }

// turnUsage is the AI SDK LanguageModelUsage fields saveUsageRecord reads.
type turnUsage struct {
	InputTokens       *float64 `json:"inputTokens"`
	OutputTokens      *float64 `json:"outputTokens"`
	TotalTokens       *float64 `json:"totalTokens"`
	InputTokenDetails struct {
		CacheReadTokens *float64 `json:"cacheReadTokens"`
	} `json:"inputTokenDetails"`
	OutputTokenDetails struct {
		ReasoningTokens *float64 `json:"reasoningTokens"`
	} `json:"outputTokenDetails"`
}

// usageRecordOwed is finalizeTurn's condition for the deferred save:
// totalUsage is there and postGenMetadata.usage was set (a usage number, or
// a first-token / last-stream time to derive a duration from).
func usageRecordOwed(o *nodebridge.TurnOutcome) (*turnUsage, bool) {
	if o == nil || o.MessageStorageID == "" || len(o.TotalUsage) == 0 || string(o.TotalUsage) == "null" {
		return nil, false
	}
	var u turnUsage
	if err := json.Unmarshal(o.TotalUsage, &u); err != nil {
		return nil, false
	}
	nums := u.InputTokens != nil || u.OutputTokens != nil || u.TotalTokens != nil ||
		u.OutputTokenDetails.ReasoningTokens != nil || u.InputTokenDetails.CacheReadTokens != nil || o.CacheWriteInputTokens != nil
	return &u, nums || o.FirstTokenAtMs != nil || o.LastStreamAtMs != nil
}

func orZero(v *float64) float64 {
	if v == nil {
		return 0
	}
	return *v
}

func jsISO(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// writeUsageRecord is saveUsageRecord for the turn's assistant row.
func writeUsageRecord(ctx context.Context, db *sql.DB, threadID, providerID, modelID, msgID string, u *turnUsage, cacheWrite *float64, now time.Time) error {
	// updatedMessage?.timestamp || new Date().toISOString()
	var ts sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT timestamp FROM chat_messages WHERE id = ?`, msgID).Scan(&ts); err != nil && err != sql.ErrNoRows {
		return err
	}
	stamp := ts.String
	if stamp == "" {
		stamp = jsISO(now)
	}
	// modelId ? `${providerId}:${modelId}` : null
	var model, provider any
	if modelID != "" {
		m := providerID + ":" + modelID
		model = m
		if strings.Contains(m, ":") {
			provider = strings.SplitN(m, ":", 2)[0]
		}
	}
	date, _, _ := strings.Cut(stamp, "T")
	in, out := orZero(u.InputTokens), orZero(u.OutputTokens)
	total := in + out
	if u.TotalTokens != nil {
		total = *u.TotalTokens
	}
	_, err := db.ExecContext(ctx, `INSERT INTO usage_records (
		id, message_id, thread_id, model, provider_id, date,
		input_tokens, output_tokens, cached_input_tokens, cache_write_input_tokens,
		reasoning_tokens, total_tokens, timestamp, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT (id) DO UPDATE SET
		input_tokens = excluded.input_tokens, output_tokens = excluded.output_tokens,
		cached_input_tokens = excluded.cached_input_tokens, cache_write_input_tokens = excluded.cache_write_input_tokens,
		reasoning_tokens = excluded.reasoning_tokens, total_tokens = excluded.total_tokens`,
		"usage_"+msgID, msgID, threadID, model, provider, date,
		in, out, orZero(u.InputTokenDetails.CacheReadTokens), orZero(cacheWrite),
		orZero(u.OutputTokenDetails.ReasoningTokens), total, stamp, jsISO(now))
	return err
}

// turnSpend is what a turn's model calls used: every finished step's usage,
// kept across its continuations (steering, a retry in the stream, a nudge).
// The outcome's totalUsage is the last step's only, the size of the context
// the reply ended with; written as the turn's row, a reply that ran forty
// tools counted one of its forty-one requests, and the Usage page read a
// tenth of what the gateway had billed (Discord: xiaoyumuxi; postmortem/413).
type turnSpend struct {
	steps                                            int
	in, out, cacheRead, cacheWrite, reasoning, total float64
}

// addSpend counts a finished step.
func (t *turn) addSpend(s *ai.StepResult) {
	n := func(p *int) float64 {
		if p == nil {
			return 0
		}
		return float64(*p)
	}
	u := s.Usage.Spent()
	in, out := n(u.InputTokens), n(u.OutputTokens)
	total := in + out
	if u.TotalTokens != nil {
		total = n(u.TotalTokens)
	}
	if total <= 0 {
		return // the provider told nothing
	}
	cacheWrite := n(u.InputTokenDetails.CacheWriteTokens)
	if cacheWrite == 0 {
		cacheWrite = orZero(cacheWriteTokens(s.ProviderMetadata))
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.spend.steps++
	t.spend.in += in
	t.spend.out += out
	t.spend.cacheRead += n(u.InputTokenDetails.CacheReadTokens)
	t.spend.cacheWrite += cacheWrite
	t.spend.reasoning += n(u.OutputTokenDetails.ReasoningTokens)
	t.spend.total += total
}

// usage is the spend in the row's fields.
func (s turnSpend) usage() *turnUsage {
	u := &turnUsage{InputTokens: &s.in, OutputTokens: &s.out, TotalTokens: &s.total}
	u.InputTokenDetails.CacheReadTokens = &s.cacheRead
	u.OutputTokenDetails.ReasoningTokens = &s.reasoning
	return u
}

// finishUsageRecord writes what the turn used after /turn/finish ran
// finalize: on its reply's row, or, for a turn that was stopped, failed or
// goes on in another attempt, as spend of its own (aux_usage_records).
func (t *turn) finishUsageRecord(o *nodebridge.TurnOutcome, resp *nodebridge.TurnFinishResponse, err error) {
	if !usageRecordInGo() || t.r.DB == nil {
		return
	}
	db := t.r.DB()
	if db == nil {
		return
	}
	t.mu.Lock()
	spend := t.spend
	t.spend = turnSpend{}
	t.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
	defer cancel()
	if o != nil && o.UsageRecordByGo && err == nil && resp != nil && !resp.Aborted {
		if u, owed := usageRecordOwed(o); owed {
			cacheWrite := o.CacheWriteInputTokens
			if spend.steps > 0 {
				u, cacheWrite = spend.usage(), &spend.cacheWrite
			}
			werr := writeUsageRecord(ctx, db, t.p.ThreadID, t.p.ProviderID, t.p.ModelID, o.MessageStorageID, u, cacheWrite, time.Now())
			if werr == nil {
				log.Printf("[turn-finish] thread %s: usage record %s written in Go", t.p.ThreadID, o.MessageStorageID)
				return
			}
			log.Printf("[PostGen] usage record for %s failed: %v", o.MessageStorageID, werr)
		}
	}
	if spend.steps == 0 {
		return
	}
	if werr := writeTurnSpend(ctx, db, t.p.ThreadID, t.p.ProviderID, t.p.ModelID, spend, time.Now()); werr != nil {
		log.Printf("[PostGen] usage of the cut-short turn %s failed: %v", t.p.TurnID, werr)
	}
}

// writeTurnSpend keeps the spend of a turn that ended with no reply's row.
func writeTurnSpend(ctx context.Context, db *sql.DB, threadID, providerID, modelID string, s turnSpend, now time.Time) error {
	ts := jsISO(now)
	_, err := db.ExecContext(ctx, `INSERT INTO aux_usage_records (id, purpose, model, provider_id, thread_id, date,
		input_tokens, output_tokens, cached_input_tokens, cache_write_input_tokens, reasoning_tokens, total_tokens, timestamp, created_at)
		VALUES (?, 'turn', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"aux_"+strconv.FormatInt(now.UnixMilli(), 36)+"_"+auxRandBase36(8), providerID+":"+modelID, providerID, threadID, ts[:10],
		s.in, s.out, s.cacheRead, s.cacheWrite, s.reasoning, s.total, ts, ts)
	return err
}
