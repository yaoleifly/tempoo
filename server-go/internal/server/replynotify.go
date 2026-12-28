package server

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/yetone/alma/server-go/internal/mobilepush"
)

// replyNotifyWait bounds a Node-less turn's wait for Node to deliver its
// reply notification.
const replyNotifyWait = 2 * time.Minute

// replyNotify is a Node-less turn's fireBackgroundReplyNotification (G7 (d)
// step 4): what the headless server delivers of it is the phone push, so
// with no phone paired there is nothing to send and Node stays down;
// otherwise Go sends it while Node is idle (G37b), or Node is woken for it.
func (s *Server) replyNotify(threadID, messageID, overview string) {
	if s.Threads == nil {
		return
	}
	if s.isRoomLane(context.Background(), threadID) {
		// A room member's draft: the reply that passes the room's gate is
		// notified from the room (NotifyRoomReply).
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), replyNotifyWait)
		defer cancel()
		db := s.DB()
		if db == nil {
			return
		}
		phones, err := mobilepush.PairedPhones(ctx, db)
		if err != nil {
			log.Printf("[notifications] thread %s: paired phones: %v", threadID, err)
			return
		}
		if len(phones) == 0 {
			return
		}
		// G37b: built and sent here while Node is idle (push.go).
		if s.goPushes() {
			err := s.replyNotifyGo(ctx, db, threadID, messageID, overview)
			if !errors.Is(err, errReplyNotifyNode) {
				if err != nil {
					log.Printf("[notifications] thread %s: reply notification: %v", threadID, err)
				}
				return
			}
		}
		if err := s.needWait("reply notify")(ctx); err != nil {
			log.Printf("[notifications] thread %s: reply notification: Node: %v", threadID, err)
			return
		}
		// Node answers before the /ws/threads upstream is dialled.
		if err := s.Threads.Channel.WaitUpstream(ctx); err != nil {
			log.Printf("[notifications] thread %s: reply notification: threads upstream: %v", threadID, err)
			return
		}
		if err := s.Threads.PushReplyNotifyOverview(ctx, threadID, messageID, overview); err != nil {
			log.Printf("[notifications] thread %s: reply notification: %v", threadID, err)
		}
	}()
}
