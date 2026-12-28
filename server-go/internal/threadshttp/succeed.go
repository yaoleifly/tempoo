package threadshttp

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// succeedKeys are the settings of a chat its successor starts with: what
// the person chose in its composer. The model and the workspace are given
// when the chat is made.
var succeedKeys = []string{"tools", "toolsCompactView", "reasoningEffort", "fastMode", "skillIds"}

// ThreadUnused is whether the chat has no message yet.
func ThreadUnused(ctx context.Context, db *sql.DB, threadID string) (bool, error) {
	var one int
	err := db.QueryRowContext(ctx, `SELECT 1 FROM "chat_messages" WHERE "thread_id" = ? LIMIT 1`, threadID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return false, err
}

// Succeed puts newID in oldID's place: the new chat takes the settings of
// the old one, and the old one goes to Archived with everything in it, its
// updated_at kept. A chat still called bareTitle (a bot's name, the same
// for each of its chats) is told apart there by what was first said in it.
func (s *Service) Succeed(ctx context.Context, oldID, newID, bareTitle string) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	said := ""
	if bareTitle != "" {
		said = firstSaid(ctx, db, oldID)
	}
	var oldRow, newRow *jsonx.Object
	err = writeTx(ctx, db, func(tx *sql.Tx) error {
		old, err := threadsTable.One(tx, `WHERE "id" = ?`, oldID)
		if err != nil || old == nil {
			return err
		}
		set := jsonx.NewObject()
		for _, k := range succeedKeys {
			if v := old.Val(k); v != nil {
				set.Set(k, v)
			}
		}
		if ultrafastOf(old.Val("metadata")) {
			m := jsonx.NewObject()
			m.Set(UltrafastKey, true)
			set.Set("metadata", m)
		}
		if len(set.Keys()) > 0 {
			if newRow, err = updateRow(tx, newID, set, true); err != nil {
				return err
			}
		}
		upd := jsonx.NewObject()
		if t, _ := old.Val("title").(string); said != "" && t == bareTitle {
			upd.Set("title", bareTitle+" · "+said)
		}
		if st := metaGtdStatus(old.Val("metadata")); st != "archived" {
			p := jsonx.NewObject()
			p.Set("gtdStatus", "archived")
			p.Set("archivedFrom", st)
			upd.Set("metadata", p)
		}
		if len(upd.Keys()) == 0 {
			return nil
		}
		oldRow, err = updateRow(tx, oldID, upd, true)
		return err
	})
	if err != nil {
		return err
	}
	for _, row := range []*jsonx.Object{newRow, oldRow} {
		if row != nil && s.ThreadSync != nil {
			s.broadcast(ctx, "thread_updated", row)
		}
	}
	return nil
}

// SetModel puts the chat on model and effort, as its composer would; "" is
// left as it is. A chat that is gone is no error.
func (s *Service) SetModel(ctx context.Context, threadID, model, effort string) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	set := jsonx.NewObject()
	if model != "" {
		set.Set("model", model)
	}
	if effort != "" {
		set.Set("reasoningEffort", effort)
	}
	if len(set.Keys()) == 0 {
		return nil
	}
	var row *jsonx.Object
	err = writeTx(ctx, db, func(tx *sql.Tx) error {
		row, err = updateRow(tx, threadID, set, true)
		return err
	})
	if err == nil && row != nil && s.ThreadSync != nil {
		s.broadcast(ctx, "thread_updated", row)
	}
	return err
}

// firstSaid is the start of the first thing the person said in the chat,
// on one line; "" when there is no text.
func firstSaid(ctx context.Context, db *sql.DB, threadID string) string {
	rows, err := db.QueryContext(ctx, `SELECT "message" FROM "chat_messages"
		WHERE "thread_id" = ? AND json_valid("message") AND json_extract("message", '$.role') = 'user'
		ORDER BY "timestamp", "depth" LIMIT 5`, threadID)
	if err != nil {
		log.Printf("[threads-http] thread %s: first message: %v", threadID, err)
		return ""
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil {
			continue
		}
		v, err := jsonx.Parse([]byte(raw))
		if err != nil {
			continue
		}
		m, ok := jsonx.AsObject(v)
		if !ok {
			continue
		}
		texts, _ := titleMessageText(m, true)
		if line := strings.Join(strings.Fields(strings.Join(texts, " ")), " "); line != "" {
			const most = 40
			if r := []rune(line); len(r) > most {
				line = strings.TrimSpace(string(r[:most])) + "…"
			}
			return line
		}
	}
	return ""
}

// PastBotChats is the bot's own chats before the current one, newest
// first, each {threadId, until, title}.
func PastBotChats(ctx context.Context, db *sql.DB, botID, currentID string, limit int) ([]any, error) {
	rows, err := db.QueryContext(ctx, `SELECT "id", "title", "updated_at" FROM "chat_threads"
		WHERE "id" != ? AND CASE WHEN json_valid("metadata") THEN json_extract("metadata", '$.botDm.botId') END = ?
		ORDER BY "updated_at" DESC LIMIT ?`, currentID, botID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []any{}
	for rows.Next() {
		var id, title, until string
		if err := rows.Scan(&id, &title, &until); err != nil {
			return nil, err
		}
		o := jsonx.NewObject()
		o.Set("threadId", id)
		o.Set("until", until)
		o.Set("title", title)
		out = append(out, o)
	}
	return out, rows.Err()
}
