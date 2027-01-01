package threadshttp

// G167: the personal agent's notices and the stamps it puts on its rows,
// written here as Node's personal-host lambdas write them (electron/
// personal/notice.ts postPersonalNotice; server.ts updateNoticeMeta,
// setReplyTo, hideRepeat), so a notice the agent posts while Node sleeps
// no longer wakes it. ErrCronPostDefer (nothing written): Node writes it.

import (
	"context"
	"database/sql"
	"errors"
	"log"

	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/msgtree"
)

// noticeKeyRe is noticeMessageId's check of a notice key.
var noticeKeyRe = lazyre.New(`^[A-Za-z0-9_-]{8,64}$`)

// NoticePost is postPersonalNotice: the agent's notice joins the thread as
// one assistant message at the end of its active path, indexed and
// broadcast (message_added). A keyed notice is saved under pn-<key>, so
// a retry of one already saved answers that message and posts nothing.
// The id is "" when the thread is gone or busy.
func (s *Service) NoticePost(ctx context.Context, threadID, text, noticeID string, meta *jsonx.Object, replyTo any,
	push func(ctx context.Context, typ string, data any) error) (string, error) {
	if s.Busy == nil || s.BeginWrite == nil || s.Reindex == nil || push == nil {
		return "", ErrCronPostDefer
	}
	db, err := s.db()
	if err != nil {
		return "", ErrCronPostDefer
	}
	uiID := ""
	if noticeKeyRe.MatchString(noticeID) {
		uiID = "pn-" + noticeID
		var id string
		switch err := db.QueryRowContext(ctx, `SELECT "id" FROM "chat_messages" WHERE "id" = ?`, threadID+"--"+uiID).Scan(&id); {
		case err == nil:
			return id, nil
		case !errors.Is(err, sql.ErrNoRows):
			return "", ErrCronPostDefer
		}
	}
	var one int
	switch err := db.QueryRowContext(ctx, `SELECT 1 FROM "chat_threads" WHERE "id" = ?`, threadID).Scan(&one); {
	case errors.Is(err, sql.ErrNoRows):
		return "", nil
	case err != nil:
		return "", ErrCronPostDefer
	}
	if s.Busy(threadID) {
		return "", nil
	}
	end, ok := s.BeginWrite(threadID)
	if !ok {
		return "", nil
	}
	defer end()

	if meta == nil {
		meta = jsonx.NewObject()
	}
	metadata := jsonx.NewObject()
	metadata.Set("personal", meta)
	if bid, _ := meta.Val("botId").(string); bid != "" && s.BotAuthorByID != nil {
		if ba := s.BotAuthorByID(ctx, bid); ba != nil {
			metadata.Set("botAuthor", ba)
		}
	} else if s.ThreadBotAuthor != nil {
		if ba := s.ThreadBotAuthor(ctx, threadID); ba != nil {
			metadata.Set("botAuthor", ba)
		}
	}
	quote, why := normalizeReplyTo(replyTo)
	if why != "" {
		return "", ErrCronPostDefer
	}
	if existingID, gen, matched := noticeBurstDuplicate(ctx, db, threadID, text); gen {
		return "", ErrCronPostDefer
	} else if matched {
		log.Printf("[personal-go] notice in thread %s: burst-deduplicated identical notice (existing row %s)", threadID, existingID)
		return existingID, nil
	}
	if quote != nil {
		metadata.Set("replyTo", quote)
	}
	if uiID == "" {
		uiID = dbrow.NewID()
	}
	id := threadID + "--" + uiID
	part := jsonx.NewObject()
	part.Set("type", "text")
	part.Set("text", text)
	msg := jsonx.NewObject()
	msg.Set("id", uiID)
	msg.Set("role", "assistant")
	msg.Set("parts", []any{part})
	if err := msgtree.Insert(ctx, db, msgtree.Request{
		ThreadID: threadID,
		Row: msgtree.Row{
			ID:       id,
			Message:  jsonx.MarshalString(msg),
			Metadata: jsonx.MarshalString(metadata),
			SlotID:   id,
		},
		AppendToActivePath: true,
		ParentFromPath:     true,
		KeepDepth:          true, // addMessage's default depth, 0
		// Node checks its registry alone; a thread whose column says
		// generating is left to it.
		RequireIdle: true,
		Role:        "assistant",
	}); err != nil {
		log.Printf("[personal-go] notice in thread %s: Go deferred the write (%v), Node posts", threadID, err)
		return "", ErrCronPostDefer
	}
	log.Printf("[personal-go] notice in thread %s: Go wrote row %s", threadID, id)
	if !s.cronPostIndexed(ctx, db, threadID, id, push) {
		if _, err := s.threadsRT(ctx, "notice-added", "threadId", threadID, "messageId", id); err != nil {
			log.Printf("[personal-go] notice in thread %s: Node's index and broadcast of %s did not answer: %v", threadID, id, err)
		}
	}
	return id, nil
}

// errStampKept: the row has the stamp already, nothing is written.
var errStampKept = errors.New("stamp kept")

// NoticeMeta is updateNoticeMeta: the notice's personal metadata replaced,
// message_updated broadcast. ErrCronPostDefer: Node writes it.
func (s *Service) NoticeMeta(ctx context.Context, messageID string, meta *jsonx.Object) error {
	if meta == nil {
		return ErrCronPostDefer
	}
	p := jsonx.NewObject()
	p.Set("personal", meta)
	return s.stamp(ctx, messageID, "", p)
}

// NoticeReplyTo is setReplyTo: the row quotes replyTo, unless it quotes
// something already (a reply someone chose is never overwritten).
func (s *Service) NoticeReplyTo(ctx context.Context, messageID string, replyTo any) error {
	quote, why := normalizeReplyTo(replyTo)
	if why != "" {
		return ErrCronPostDefer
	}
	if quote == nil {
		return nil
	}
	p := jsonx.NewObject()
	p.Set("replyTo", quote)
	return s.stamp(ctx, messageID, "replyTo", p)
}

// NoticeHideRepeat is hideRepeat: the reply is marked a repeat of ofID,
// unless it is marked already.
func (s *Service) NoticeHideRepeat(ctx context.Context, messageID, ofID string) error {
	p := jsonx.NewObject()
	p.Set("personalDuplicateOf", ofID)
	return s.stamp(ctx, messageID, "personalDuplicateOf", p)
}

// stamp merges patch into the row's metadata and broadcasts it; unless is
// a key whose truthy value keeps the row as it is.
func (s *Service) stamp(ctx context.Context, messageID, unless string, patch *jsonx.Object) error {
	_, err := s.UpdateMessageMetadataWith(ctx, messageID, func(cur any) (*jsonx.Object, error) {
		if o, ok := jsonx.AsObject(cur); ok && unless != "" && jsonx.Truthy(o.Val(unless)) {
			return nil, errStampKept
		}
		return patch, nil
	})
	switch {
	case err == nil, errors.Is(err, errStampKept):
		return nil
	}
	return ErrCronPostDefer
}
