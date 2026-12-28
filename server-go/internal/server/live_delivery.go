package server

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/proxy"
)

// proxyLiveDeliveryThread extracts threadID from a POST to
// /api/threads/:threadId/send-voice or /api/threads/:threadId/send-document
// (matching Express's case-insensitive paths and optional trailing slash).
func proxyLiveDeliveryThread(r *http.Request) string {
	if r == nil || r.Method != http.MethodPost {
		return ""
	}
	p := r.URL.EscapedPath()
	if len(p) > 1 {
		p = strings.TrimSuffix(p, "/")
	}
	segs := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if len(segs) != 4 || !strings.EqualFold(segs[0], "api") || !strings.EqualFold(segs[1], "threads") || segs[2] == "" {
		return ""
	}
	if !strings.EqualFold(segs[3], "send-voice") && !strings.EqualFold(segs[3], "send-document") && !strings.EqualFold(segs[3], "send-widget") {
		return ""
	}
	tid, err := url.PathUnescape(segs[2])
	if err != nil || tid == "" {
		return ""
	}
	return tid
}

// proxyLiveDeliveryHeaders attaches the trusted bridge secret and the live
// Node-less Go turn's assistant message storage ID when a thread delivery
// request (e.g. on-device TTS send-voice or a relative path) defers to Node.
func (s *Server) proxyLiveDeliveryHeaders(r *http.Request) http.Header {
	if s == nil || s.turns == nil || s.Secret == "" {
		return nil
	}
	threadID := proxyLiveDeliveryThread(r)
	if threadID == "" {
		return nil
	}
	storage, ok := s.turns.NodeLessTurn(threadID)
	if !ok || storage == "" {
		return nil
	}
	s.turns.AwaitLiveRow(r.Context(), threadID, storage)
	return http.Header{
		nodebridge.SecretHeader: {s.Secret},
		proxy.LiveMessageHeader: {storage},
	}
}
