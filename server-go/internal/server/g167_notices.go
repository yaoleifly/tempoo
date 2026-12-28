package server

// G167: the personal agent's notices (postNotice) and the stamps it puts on
// its rows (updateNoticeMeta, setReplyTo, hideRepeat) are written here
// (threadshttp's g167notice.go), so a routed notification no longer wakes
// Node to post it. Anything Go is not sure of still goes to Node.
// ALMA_NODE_PERSONAL_NOTICES=1 leaves them all to Node.
//
// G168: repeatOf too, the check of whether a reply restates the one before
// it (cronops.RepeatedReply over the thread's active path).

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"

	"github.com/yetone/alma/server-go/internal/cronops"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/personal"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

const personalNoticesNodeKey = "ALMA_NODE_PERSONAL_NOTICES"

func (s *Server) personalNoticesGo(h *personal.NodeHost, ths *threadshttp.Service) {
	s.personalPushPhoneGo(h)    // G171: g171_pushphone.go
	s.personalCostGo(h)         // G172: g172_costof.go
	s.personalCreateThreadGo(h) // G173: g173_createthread.go
	s.personalAttachTaskGo(h)   // G175: g175_attachtask.go
	s.personalStartTurnGo(h)    // G179: g179_personalstart.go
	h.GoBackgroundTasks = s.runStatusTasks
	if os.Getenv(personalNoticesNodeKey) != "1" {
		h.GoConversationFile = s.herdrContextFileGo // G176: g141_herdrfollow.go
	}
	// A dispatch report posted after the main conversation already gave
	// the same answer is marked a repeat of it (yetone/alma#9).
	h.GoReportRepeatOf = func(ctx context.Context, threadID, messageID string) (string, bool) {
		path, ok := s.personalActivePath(ctx, threadID)
		if !ok {
			return "", false
		}
		return cronops.ReportRepeatsEarlier(path, messageID)
	}
	if ths == nil || ths.Reindex == nil || s.Threads == nil || os.Getenv(personalNoticesNodeKey) == "1" {
		return
	}
	push := func(ctx context.Context, typ string, data any) error {
		return s.Threads.Broadcast(ctx, typ, json.RawMessage(jsonx.Marshal(data)), nil)
	}
	done := func(op string, err error) bool {
		if err == nil {
			return true
		}
		if !errors.Is(err, threadshttp.ErrCronPostDefer) {
			log.Printf("[personal-go] %s: %v, Node writes it", op, err)
		}
		return false
	}
	h.GoPostNotice = func(ctx context.Context, threadID, text, noticeID string, meta *jsonx.Object, replyTo any) (string, bool) {
		id, err := ths.NoticePost(ctx, threadID, text, noticeID, meta, replyTo, push)
		return id, done("postNotice", err)
	}
	h.GoNoticeMeta = func(ctx context.Context, messageID string, meta *jsonx.Object) bool {
		return done("updateNoticeMeta", ths.NoticeMeta(ctx, messageID, meta))
	}
	h.GoSetReplyTo = func(ctx context.Context, messageID string, replyTo any) bool {
		return done("setReplyTo", ths.NoticeReplyTo(ctx, messageID, replyTo))
	}
	h.GoHideRepeat = func(ctx context.Context, messageID, ofID string) bool {
		return done("hideRepeat", ths.NoticeHideRepeat(ctx, messageID, ofID))
	}
	h.GoAckMessage = func(ctx context.Context, messageID, emoji string) (bool, string) { // G174
		acked, err := ths.NoticeAck(ctx, messageID, emoji)
		if done("ackMessage", err) {
			return acked, ""
		}
		if why := httpx.DeferWhy(err); why != "" {
			return false, why // G375: the wake says why
		}
		return false, "ack not written in Go"
	}
	h.GoRepeatOf = func(ctx context.Context, threadID, messageID string) (string, bool) {
		path, ok := s.personalActivePath(ctx, threadID)
		if !ok {
			return "", false
		}
		return cronops.RepeatedReply(path, messageID)
	}
	// G169: the quote a reply carries and the user's latest words, read
	// off the same path.
	h.GoReplyTarget = func(ctx context.Context, threadID string, opts *jsonx.Object) (*jsonx.Object, bool) {
		var to, before string
		always := false
		if opts != nil {
			var ok bool
			if to, ok = optString(opts.Val("to")); !ok {
				return nil, false
			}
			if before, ok = optString(opts.Val("before")); !ok {
				return nil, false
			}
			always = jsonx.Truthy(opts.Val("always"))
		}
		path, ok := s.personalActivePath(ctx, threadID)
		if !ok {
			return nil, false
		}
		r, err := cronops.PickReplyTargetTo(path, threadID, to, before, always)
		if err != nil {
			return nil, false
		}
		return r, true
	}
	h.GoRecentUserText = func(ctx context.Context, threadID string) (string, bool) {
		path, ok := s.personalActivePath(ctx, threadID)
		if !ok {
			return "", false
		}
		return cronops.LatestUserText(path)
	}
}

// optString is an option Node tests for truthiness and then compares as a
// string: "" for a falsy one, ok=false for a truthy non-string.
func optString(v any) (string, bool) {
	if str, ok := v.(string); ok {
		return str, true
	}
	return "", !jsonx.Truthy(v)
}

// personalActivePath is databaseService.getActivePathMessages(threadId)
// (an empty path for no thread), ok=false where it could not be read.
func (s *Server) personalActivePath(ctx context.Context, threadID string) ([]any, bool) {
	db := s.DB()
	if db == nil {
		return nil, false
	}
	th, err := threadshttp.ReadThreadRepaired(ctx, db, threadID)
	if err != nil {
		return nil, false
	}
	var path []any
	if th != nil {
		path, _ = th.Val("messages").([]any)
	}
	return path, true
}
