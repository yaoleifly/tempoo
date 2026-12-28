package threadshttp

// G5c-3: the messages finalizeTurn hands summarizeAndStoreMemories —
// buildEffectiveMessages(getMessagesByThreadId(threadId)), every row of the
// thread in timestamp order (not only the active path).

import (
	"context"
	"database/sql"
	"strings"

	"github.com/yetone/alma/server-go/internal/contextimages"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// EffectiveMessage is one buildEffectiveMessages UIMessage, as far as the
// memory step reads it.
type EffectiveMessage struct {
	Role string
	// ID is message.id (any JSON value; nil for none).
	ID any
	// Parts are the parts sent, the sent-at line first on a user row.
	Parts []any
	// Summary: a compaction summary (metadata {isCompactionSummary: true},
	// no sentAt).
	Summary bool
	// SentAt is metadata.sentAt (the row's createdAt), Zone its
	// sentAtTimeZone ("" for none).
	SentAt, Zone string
	// Others: somebody else's words, not the owner's (othersWords). The
	// last user message is Others too when it is the summary that a
	// compaction put in the place of such a row.
	Others bool
}

// othersWords reports a row that carries what somebody else sent: a turn
// the personal agent routed here (a notification, an email, a webhook's
// message), a webhook's own turn, or a notice about one. Such a turn is
// stored as a user row, and memory took a chat group's messages for what the
// owner said (X: @0x0000001b). A copy is in electron/personal/othersWords.ts.
func othersWords(row effRow) bool {
	if row.role != "user" {
		p, ok := jsonx.AsObject(row.meta.Val("personal"))
		return ok && p.Val("kind") == "inbound"
	}
	if jsonx.Truthy(row.meta.Val("webhook")) {
		return true
	}
	if !jsonx.Truthy(row.meta.Val("personalRunId")) {
		return false
	}
	// A task the owner handed out has a personalRunId as well.
	for _, p := range row.parts {
		if o, ok := jsonx.AsObject(p); ok && o.Val("type") == "text" {
			text, _ := o.Val("text").(string)
			return strings.HasPrefix(text, "[Incoming ")
		}
	}
	return false
}

// EffectiveMessages reads the thread's rows and builds the effective list.
// hostZone is Node's default zone for a row without sentAtTimeZone. An
// error (errDefer included) leaves the step to Node.
func EffectiveMessages(ctx context.Context, db *sql.DB, threadID, hostZone string) ([]EffectiveMessage, error) {
	rows, err := messagesTable.All(db, `WHERE "thread_id" = ? ORDER BY "timestamp" ASC`, threadID)
	if err != nil {
		return nil, err
	}
	for _, v := range rows {
		o, ok := v.(*jsonx.Object)
		if !ok {
			return nil, errDefer
		}
		// getMessagesByThreadId's metadata may be null: row.metadata?.x.
		if o.Val("metadata") == nil {
			o.Set("metadata", jsonx.NewObject())
		}
	}
	eff, err := effRows(rows)
	if err != nil {
		return nil, err
	}
	built, err := buildEffective(eff, hostZone)
	if err != nil {
		return nil, err
	}
	out := make([]EffectiveMessage, len(built))
	for i, m := range built {
		out[i] = EffectiveMessage{Role: m.role, ID: m.id, Parts: m.parts, Summary: m.summary, SentAt: m.sentAt, Zone: m.zone, Others: m.others}
	}
	for i := len(eff) - 1; i >= 0; i-- {
		if eff[i].role != "user" {
			continue
		}
		for j := len(out) - 1; j >= 0 && othersWords(eff[i]); j-- {
			if out[j].Role == "user" {
				out[j].Others = true
				break
			}
		}
		break
	}
	return out, nil
}

// EstimateTurnContextTokens (G7 (d) step 4) is finalizeTurn's fallback
// gauge for a turn without usage: estimateTotalContextTokens(systemPrompt,
// buildEffectiveMessages(getMessagesByThreadId(threadId))). An error
// (errDefer included) leaves the usage unbuilt.
func EstimateTurnContextTokens(ctx context.Context, db *sql.DB, threadID, hostZone, systemPrompt string) (float64, error) {
	rows, err := messagesTable.All(db, `WHERE "thread_id" = ? ORDER BY "timestamp" ASC`, threadID)
	if err != nil {
		return 0, err
	}
	for _, v := range rows {
		o, ok := v.(*jsonx.Object)
		if !ok {
			return 0, errDefer
		}
		if o.Val("metadata") == nil {
			o.Set("metadata", jsonx.NewObject())
		}
	}
	eff, err := effRows(rows)
	if err != nil {
		return 0, err
	}
	built, err := buildEffective(eff, hostZone)
	if err != nil {
		return 0, err
	}
	var metaRaw sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT metadata FROM chat_threads WHERE id = ?`, threadID).Scan(&metaRaw); err == nil && metaRaw.Valid && metaRaw.String != "" {
		built = withoutExcludedEff(built, contextimages.Exclusions(jsonx.Raw(metaRaw.String)))
	}
	n, err := estimate(built)
	if err != nil {
		return 0, err
	}
	return float64(textTokens(systemPrompt) + n), nil
}
