package threadshttp

// B97: the last thread routes Node answered alone.
//
//	POST /api/threads/:threadId/inject-test-message  (dev builds only)
//	POST /api/threads/:threadId/send-document
//	POST /api/threads/:threadId/send-photo
//	GET  /api/threads/:threadId/providers/:providerId/acp-commands
//	POST /api/threads/:id/compact
//
// Go checks every input, answers every refusal, and with ALMA_GO_TURNS=1
// (BeginWrite set) writes the new row itself: msgtree.Insert, one
// transaction with the parent read from the activePath and the path
// append (CLAUDE.md rule 9). Node then indexes the row and broadcasts it
// (threads-rt notice-added, or inject-added for the dev route, which
// broadcasts on /ws/memory as Node's broadcastToClients does).
//
// What stays Node's (PLAN.md "B97"):
//   - a send-document while the thread generates: the target is
//     inflightAssistantMessages' live message id;
//   - a send-photo naming a messageId while the thread generates: the
//     image is spliced into Node's in-flight message
//     (pendingMessagePartInjections);
//   - acp-commands for an ACP command that has slash commands while Node
//     owns the agents (G397: the Go ACP host answers when it owns them);
//   - compact past its 404: the effective-message view, the summary
//     model and the LLM call all run in Node's compaction service.
//
// GET /api/threads/:threadId/subagents/live has no Go handler here: it
// lists Node's in-memory subagent accumulators (server/runstatus.go
// answers [] while Node is idle).

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io/fs"
	"log"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/msgtree"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
)

// GroupB97 is the B97 routes' kill-switch name.
const GroupB97 = "threads-b97"

func registerB97(r *router.Registry, s *Service) {
	r.Handle(http.MethodPost, "/api/threads/:id/compact", GroupB97, true, s.compactB97)
	r.Handle(http.MethodPost, "/api/threads/:threadId/inject-test-message", GroupB97, true, s.injectTestMessage)
	r.Handle(http.MethodPost, "/api/threads/:threadId/send-document", GroupB97, true, s.sendDocument)
	r.Handle(http.MethodPost, "/api/threads/:threadId/send-photo", GroupB97, true, s.sendPhoto)
	r.Handle(http.MethodPost, "/api/threads/:threadId/send-widget", GroupB97, true, s.sendWidget)
	r.Handle(http.MethodGet, "/api/threads/:threadId/providers/:providerId/acp-commands", GroupB97, false, s.acpCommands)
}

// threadFound is getThreadById(id) != undefined; an SQL error is err.
func (s *Service) threadFound(ctx context.Context, threadID string) (bool, error) {
	db, err := s.db()
	if err != nil {
		return false, err
	}
	var one int
	err = db.QueryRowContext(ctx, `SELECT 1 FROM "chat_threads" WHERE "id" = ?`, threadID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// generating is the thread's is_generating column, or Go's registry when
// it holds the thread; err when it cannot be read.
func (s *Service) generating(ctx context.Context, threadID string) (bool, error) {
	if s.Busy != nil && s.Busy(threadID) {
		return true, nil
	}
	db, err := s.db()
	if err != nil {
		return false, err
	}
	var gen sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT is_generating FROM chat_threads WHERE id = ?`, threadID).Scan(&gen); err != nil {
		return false, err
	}
	return gen.Valid && gen.Int64 != 0, nil
}

// ---- POST /api/threads/:id/compact ----------------------------------------

// compactB97 answers compactThread's 404, and (G454) a compaction the
// server makes in Go.
func (s *Service) compactB97(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	id := router.Param(r, "id")
	found, err := s.threadFound(r.Context(), id)
	switch {
	case err != nil:
		return httpx.DeferBecause("compact: thread unread")
	case !found:
		httpx.Error(w, r, http.StatusNotFound, "Thread not found")
		return nil
	case s.CompactManual == nil:
		return httpx.DeferBecause("compact: summary call in Node")
	}
	// G454: req.body?.model, a string or none (an empty body parses to {}).
	model := ""
	if len(body) > 0 || over {
		o, ok := httpx.JSONBody(r, body, over)
		if !ok {
			return httpx.DeferBecause("compact: bad body")
		}
		model, _ = o.Val("model").(string)
	}
	status, answer, why := s.CompactManual(r.Context(), id, model)
	if why != "" {
		return httpx.DeferBecause(why)
	}
	httpx.JSON(w, r, status, answer)
	return nil
}

// ---- GET .../acp-commands -------------------------------------------------

// acpCommands is getACPCommands up to its session: the provider checks and
// the commands-less agents' empty list.
func (s *Service) acpCommands(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	threadID, providerID := router.Param(r, "threadId"), router.Param(r, "providerId")
	p, err := providers.ByID(r.Context(), db, providerID)
	if err != nil {
		return httpx.ErrDefer // a row Drizzle would throw on, or an SQL error
	}
	if p == nil {
		httpx.Error(w, r, http.StatusNotFound, "Provider not found")
		return nil
	}
	if p.Val("type") != "acp" {
		httpx.Error(w, r, http.StatusBadRequest, "Provider is not an ACP provider")
		return nil
	}
	cmd := p.Val("acpCommand")
	if !jsonx.Truthy(cmd) {
		httpx.Error(w, r, http.StatusBadRequest, "ACP command is not configured")
		return nil
	}
	if cmd != "gemini" && cmd != "agy-acp" {
		// G397: the Go ACP host opens (or finds) the thread's agent and
		// answers with its commands (ALMA_NODE_ACP_COMMANDS=1: Node's).
		if s.ACPCommands == nil || os.Getenv("ALMA_NODE_ACP_COMMANDS") == "1" {
			return httpx.ErrDefer // acpSessionManager: Node's agent process
		}
		cmds, ok := s.ACPCommands(r.Context(), db, threadID, providerID, p)
		if !ok {
			return httpx.ErrDefer
		}
		o := jsonx.NewObject()
		o.Set("commands", cmds)
		o.Set("threadId", threadID)
		o.Set("providerId", providerID)
		httpx.JSON(w, r, http.StatusOK, o)
		return nil
	}
	log.Printf("[threads-b97] acp-commands %s: %v has no slash commands", providerID, cmd)
	o := jsonx.NewObject()
	o.Set("commands", []any{})
	o.Set("threadId", threadID)
	o.Set("providerId", providerID)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// ---- POST .../inject-test-message -----------------------------------------

// injectTestMessage is the dev route: Node registers it unless NODE_ENV is
// production (Go's environment is the Node child's).
func (s *Service) injectTestMessage(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if s.Production || s.BeginWrite == nil || s.Node == nil {
		return httpx.ErrDefer
	}
	threadID := router.Param(r, "threadId")
	in, ok := jsonBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	role := in.Val("role")
	if !jsonx.Truthy(role) {
		role = "assistant"
	}
	parts := in.Val("parts")
	if !jsonx.Truthy(parts) {
		parts = []any{}
	}
	end, ok := s.BeginWrite(threadID)
	if !ok {
		return httpx.ErrDefer // busy in Go: Node writes it, as it always did
	}
	defer end()
	now := time.Now()
	uiID := "test-" + strconv.FormatInt(now.UnixMilli(), 10) + "-" + base36(6)
	id := threadID + "--" + uiID
	msg := jsonx.NewObject()
	msg.Set("id", uiID)
	msg.Set("role", role)
	msg.Set("content", "")
	msg.Set("parts", parts)
	msg.Set("createdAt", now.UTC().Format(isoLayout))
	roleName, _ := role.(string)
	// isUserParticipation runs inside addMessage's transaction (a throw
	// there, parts.find on a non-array or a null part, is Node's 500).
	row := jsonx.NewObject()
	row.Set("message", msg)
	row.Set("metadata", jsonx.NewObject())
	userPart, err := userParticipation(row)
	if err != nil {
		return httpx.ErrDefer
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	err = msgtree.Insert(r.Context(), db, msgtree.Request{
		ThreadID:           threadID,
		Row:                msgtree.Row{ID: id, Message: jsonx.MarshalString(msg), Metadata: "{}", SlotID: id},
		AppendToActivePath: true,
		RequireIdle:        true,
		UserParticipation:  userPart,
		Role:               roleName,
	})
	if err != nil {
		log.Printf("[threads-b97] inject thread %s: Go deferred the write (%v)", threadID, err)
		return httpx.ErrDefer // nothing written (an unknown thread: Node's 500)
	}
	s.injectAdded(r.Context(), db, threadID, id, userPart)
	o := jsonx.NewObject()
	o.Set("success", true)
	o.Set("messageId", id)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// base36 is Math.random().toString(36).slice(2, 2+n) (n digits).
func base36(n int) string {
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	b := make([]byte, n)
	for i := range b {
		k, err := rand.Int(rand.Reader, big.NewInt(36))
		if err != nil {
			k = big.NewInt(int64(time.Now().UnixNano() % 36))
		}
		b[i] = digits[k.Int64()]
	}
	return string(b)
}

// ---- shared file checks ---------------------------------------------------

// resolvePath is path.resolve(p) for the absolute paths this port
// reproduces; ok=false (a relative path: Node's cwd) defers.
func resolvePath(p string) (string, bool) {
	if !filepath.IsAbs(p) {
		return "", false
	}
	if runtime.GOOS == "windows" && len(filepath.VolumeName(p)) != 2 {
		return "", false // UNC and device paths
	}
	return filepath.Clean(p), true
}

// extname is path.extname(p).
func extname(p string) string {
	base := filepath.Base(p)
	i := strings.LastIndexByte(base, '.')
	if i <= 0 {
		return ""
	}
	return base[i:]
}

// imageTypes is inferImageMediaTypeFromFilePath's table.
var imageTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".bmp":  "image/bmp",
	".avif": "image/avif",
	".svg":  "image/svg+xml",
	// `alma send video` in an Alma chat: the clip plays in the message
	// (Discord: NIZIX).
	".mp4":  "video/mp4",
	".m4v":  "video/mp4",
	".mov":  "video/quicktime",
	".webm": "video/webm",
}

// inlineVideoExtensions is server.ts InlineVideoExtensions.
var inlineVideoExtensions = map[string]string{
	"video/mp4":       "mp4",
	"video/quicktime": "mov",
	"video/webm":      "webm",
}

// attachmentImageExtensions is server.ts AttachmentImageExtensions.
var attachmentImageExtensions = map[string]string{
	"image/png":  "png",
	"image/jpeg": "jpg",
	"image/jpg":  "jpg",
	"image/webp": "webp",
	"image/gif":  "gif",
}

var nonAlnum = lazyre.New(`[^a-zA-Z0-9]`)

// cacheExt is persistBufferToCache's extension.
func cacheExt(mediaType string) string {
	if e := attachmentImageExtensions[strings.ToLower(mediaType)]; e != "" {
		return e
	}
	if e := inlineVideoExtensions[strings.ToLower(mediaType)]; e != "" {
		return e
	}
	if _, sub, ok := strings.Cut(mediaType, "/"); ok {
		sub = nonAlnum.ReplaceAllString(sub, "")
		if len(sub) > 8 {
			sub = sub[:8]
		}
		if sub != "" {
			return sub
		}
	}
	return "bin"
}

// persistBufferToCache writes buf into gallery_cache under its content
// hash (an existing file is kept) and returns Node's URL for it.
func (s *Service) persistBufferToCache(buf []byte, mediaType string) (string, error) {
	sum := sha256.Sum256(buf)
	name := "inline-" + hex.EncodeToString(sum[:])[:16] + "." + cacheExt(mediaType)
	dir := filepath.Join(s.DataDir, "gallery_cache")
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return "", err
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	switch {
	case errors.Is(err, fs.ErrExist):
	case err != nil:
		return "", err
	default:
		_, werr := f.Write(buf)
		cerr := f.Close()
		if werr != nil {
			return "", werr
		}
		if cerr != nil {
			return "", cerr
		}
	}
	return "http://localhost:" + strconv.Itoa(s.PublicPort) + "/api/gallery/cache/" + name, nil
}

// appendRow writes a new assistant row on the active path (parent = its
// tail, depth 0, slot = id) and has it indexed and broadcast (noticeAdded). done=false:
// nothing was written.
func (s *Service) appendRow(ctx context.Context, threadID string, parts []any, metadata *jsonx.Object, label string) (id string, done bool) {
	db, err := s.db()
	if err != nil {
		return "", false
	}
	uiID := dbrow.NewID()
	id = threadID + "--" + uiID
	msg := jsonx.NewObject()
	msg.Set("id", uiID)
	msg.Set("role", "assistant")
	msg.Set("parts", parts)
	meta := "{}"
	if metadata != nil {
		meta = jsonx.MarshalString(metadata)
	}
	err = msgtree.Insert(ctx, db, msgtree.Request{
		ThreadID:           threadID,
		Row:                msgtree.Row{ID: id, Message: jsonx.MarshalString(msg), Metadata: meta, SlotID: id},
		AppendToActivePath: true,
		ParentFromPath:     true,
		KeepDepth:          true,
		RequireIdle:        true,
		Role:               "assistant",
	})
	if err != nil {
		log.Printf("[threads-b97] %s thread %s: Go deferred the write (%v)", label, threadID, err)
		return "", false
	}
	log.Printf("[threads-b97] %s thread %s: Go wrote row %s", label, threadID, id)
	s.noticeAdded(ctx, db, threadID, id, "threads-b97 "+label)
	return id, true
}

// ---- POST .../send-document -----------------------------------------------

// jsLen is a string's JS length (UTF-16 units).
func jsLen(s string) int { return len(utf16.Encode([]rune(s))) }

func blankJS(s string) bool { return jsonx.TrimJS(s) == "" }

func (s *Service) sendDocument(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	ctx := r.Context()
	threadID := router.Param(r, "threadId")
	found, err := s.threadFound(ctx, threadID)
	if err != nil {
		return httpx.ErrDefer
	}
	if !found {
		httpx.Error(w, r, http.StatusNotFound, "Thread not found")
		return nil
	}
	in, ok := jsonBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	// parseThreadFileDelivery
	filePath, ok := in.Val("filePath").(string)
	if !ok || blankJS(filePath) || strings.ContainsRune(filePath, 0) {
		httpx.Error(w, r, http.StatusBadRequest, "filePath required")
		return nil
	}
	caption := ""
	if v, has := in.Get("caption"); has {
		c, ok := v.(string)
		if !ok || jsLen(c) > 2000 {
			httpx.Error(w, r, http.StatusBadRequest, "caption must be a string of at most 2000 characters")
			return nil
		}
		caption = c
	}
	requested := ""
	if v, has := in.Get("messageId"); has {
		m, ok := v.(string)
		if !ok || blankJS(m) {
			httpx.Error(w, r, http.StatusBadRequest, "Invalid messageId")
			return nil
		}
		requested = m
	}
	// prepareThreadFileResource
	resolved, ok := resolvePath(filePath)
	if !ok {
		return httpx.ErrDefer
	}
	st, err := os.Stat(resolved)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			httpx.Error(w, r, http.StatusNotFound, "File not found")
			return nil
		}
		return httpx.ErrDefer // Node's 500 'File delivery failed'
	}
	if !st.Mode().IsRegular() {
		httpx.Error(w, r, http.StatusBadRequest, "Not a file")
		return nil
	}
	resource := jsonx.NewObject()
	resource.Set("type", "file")
	resource.Set("path", resolved)
	resource.Set("title", filepath.Base(resolved))
	if d := jsonx.TrimJS(caption); d != "" {
		resource.Set("description", d)
	}
	// Re-read thread & generation ownership after filesystem validation.
	if found, err := s.threadFound(ctx, threadID); err != nil {
		return httpx.ErrDefer
	} else if !found {
		httpx.Error(w, r, http.StatusNotFound, "Thread not found")
		return nil
	}
	gen, err := s.generating(ctx, threadID)
	if err != nil {
		return httpx.DeferBecause("send-document: generation unread")
	}
	if gen {
		targetID, handled, err := s.resolveLiveDelivery(w, r, threadID, requested, "send-document")
		if err != nil || !handled {
			return err
		}
		if targetID == "" {
			return nil // 409 already written
		}
		return s.attachLiveMetadata(w, r, threadID, targetID, "File delivery message is unavailable", "send-document", func(meta *jsonx.Object) error {
			return mergeEndResourcesMeta(meta, resource)
		})
	}
	if requested != "" {
		httpx.Error(w, r, http.StatusConflict, "File delivery turn is no longer active")
		return nil
	}
	if s.BeginWrite == nil || s.Node == nil {
		return httpx.ErrDefer
	}
	end, ok := s.BeginWrite(threadID)
	if !ok {
		return httpx.ErrDefer
	}
	defer end()
	meta := jsonx.NewObject()
	meta.Set("endResources", []any{resource})
	id, done := s.appendRow(ctx, threadID, []any{}, meta, "send-document")
	if !done {
		return httpx.ErrDefer
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	o.Set("messageId", id)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// ---- POST .../send-photo --------------------------------------------------

func (s *Service) sendPhoto(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if s.DataDir == "" || s.PublicPort == 0 {
		return httpx.DeferBecause("send-photo: no gallery cache")
	}
	ctx := r.Context()
	threadID := router.Param(r, "threadId")
	in, ok := jsonBody(r, body, over)
	if !ok {
		return httpx.DeferBecause("send-photo: bad body")
	}
	rawPath := in.Val("filePath")
	if !jsonx.Truthy(rawPath) {
		httpx.Error(w, r, http.StatusBadRequest, "filePath required")
		return nil
	}
	filePath, ok := rawPath.(string)
	if !ok {
		return httpx.DeferBecause("send-photo: path not a string") // path.resolve's TypeError
	}
	caption := ""
	if c := in.Val("caption"); jsonx.Truthy(c) {
		cs, ok := c.(string)
		if !ok {
			return httpx.DeferBecause("send-photo: caption not a string") // caption.trim's TypeError
		}
		caption = cs
	}
	if jsonx.Truthy(in.Val("messageId")) {
		// tryInjectImageIntoInflightMessage: a live turn may take it.
		gen, err := s.generating(ctx, threadID)
		if err != nil {
			return httpx.DeferBecause("send-photo: generation unread")
		}
		if gen {
			storage, goTurn := "", false
			if s.NodeLessTurn != nil && s.InjectParts != nil {
				storage, goTurn = s.NodeLessTurn(threadID)
			}
			if !goTurn {
				return httpx.DeferBecause("send-photo: live turn not Go's")
			}
			// Node's inflight check: only the message the turn streams
			// takes it; any other id falls through to a message of its own.
			if mid, _ := in.Val("messageId").(string); mid != "" && mid == storage {
				return s.injectPhoto(w, r, threadID, mid, filePath, caption, in.Val("toolCallId"))
			}
		}
	}
	return s.sendPhotoAlone(w, r, threadID, filePath, caption)
}

// sendPhotoAlone is appendPhotoMessageToThread: the photo as a message of
// its own at the end of the active path.
func (s *Service) sendPhotoAlone(w http.ResponseWriter, r *http.Request, threadID, filePath, caption string) error {
	ctx := r.Context()
	found, err := s.threadFound(ctx, threadID)
	if err != nil {
		return httpx.DeferBecause("send-photo: thread unread")
	}
	if !found {
		httpx.Error(w, r, http.StatusNotFound, "Thread not found: "+threadID)
		return nil
	}
	resolved, ok := resolvePath(filePath)
	if !ok {
		return httpx.DeferBecause("send-photo: path unresolved")
	}
	st, err := os.Stat(resolved)
	if err != nil {
		httpx.Error(w, r, http.StatusNotFound, "File not found: "+resolved)
		return nil
	}
	if !st.Mode().IsRegular() {
		httpx.Error(w, r, http.StatusBadRequest, "Not a file: "+resolved)
		return nil
	}
	ext := extname(resolved)
	mediaType := imageTypes[strings.ToLower(ext)]
	if mediaType == "" {
		if ext == "" {
			ext = "unknown"
		}
		httpx.Error(w, r, http.StatusBadRequest, "Unsupported image type: "+ext)
		return nil
	}
	if s.BeginWrite == nil || s.Node == nil {
		return httpx.DeferBecause("send-photo: no Go write")
	}
	end, ok := s.BeginWrite(threadID)
	if !ok {
		return httpx.DeferBecause("send-photo: thread busy")
	}
	defer end()
	buf, err := os.ReadFile(resolved)
	if err != nil {
		return httpx.DeferBecause("send-photo: read error") // Node's 500 carries fs's message
	}
	url, err := s.persistBufferToCache(buf, mediaType)
	if err != nil {
		log.Printf("[threads-b97] send-photo thread %s: gallery cache: %v", threadID, err)
		return httpx.DeferBecause("send-photo: gallery cache")
	}
	part := jsonx.NewObject()
	part.Set("type", "file")
	part.Set("filename", filepath.Base(resolved))
	part.Set("mediaType", mediaType)
	part.Set("url", url)
	parts := []any{part}
	if c := jsonx.TrimJS(caption); c != "" {
		text := jsonx.NewObject()
		text.Set("type", "text")
		text.Set("text", c)
		parts = append(parts, text)
	}
	id, done := s.appendRow(ctx, threadID, parts, nil, "send-photo")
	if !done {
		return httpx.DeferBecause("send-photo: row not written")
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	o.Set("messageId", id)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// injectPhoto is tryInjectImageIntoInflightMessage for a Node-less Go turn
// (G453): the photo, then the trimmed caption, queued after the tool call
// that ran the command; the turn's next streaming row carries them. A turn
// that ended meanwhile leaves the photo to a message of its own.
func (s *Service) injectPhoto(w http.ResponseWriter, r *http.Request, threadID, messageID, filePath, caption string, toolCallID any) error {
	var anchor any // toolCallId || null
	if jsonx.Truthy(toolCallID) {
		id, ok := toolCallID.(string)
		if !ok {
			return httpx.DeferBecause("send-photo: tool call id not a string")
		}
		anchor = id
	}
	resolved, ok := resolvePath(filePath)
	if !ok {
		return httpx.DeferBecause("send-photo: path unresolved")
	}
	st, err := os.Stat(resolved)
	if err != nil || !st.Mode().IsRegular() {
		httpx.Error(w, r, http.StatusNotFound, "File not found: "+resolved)
		return nil
	}
	ext := extname(resolved)
	mediaType := imageTypes[strings.ToLower(ext)]
	if mediaType == "" {
		if ext == "" {
			ext = "unknown"
		}
		httpx.Error(w, r, http.StatusBadRequest, "Unsupported image type: "+ext)
		return nil
	}
	buf, err := os.ReadFile(resolved)
	if err != nil {
		return httpx.DeferBecause("send-photo: read error")
	}
	url, err := s.persistBufferToCache(buf, mediaType)
	if err != nil {
		log.Printf("[threads-b97] send-photo thread %s: gallery cache: %v", threadID, err)
		return httpx.DeferBecause("send-photo: gallery cache")
	}
	part := jsonx.NewObject()
	part.Set("type", "file")
	part.Set("filename", filepath.Base(resolved))
	part.Set("mediaType", mediaType)
	part.Set("url", url)
	entry := func(p *jsonx.Object) *jsonx.Object {
		e := jsonx.NewObject()
		e.Set("afterToolCallId", anchor)
		e.Set("part", p)
		return e
	}
	queued := []any{entry(part)}
	if c := jsonx.TrimJS(caption); c != "" {
		text := jsonx.NewObject()
		text.Set("type", "text")
		text.Set("text", c)
		queued = append(queued, entry(text))
	}
	if !s.InjectParts(threadID, messageID, jsonx.Marshal(queued)) {
		log.Printf("[threads-b97] send-photo thread %s: the Go turn ended first; a message of its own", threadID)
		return s.sendPhotoAlone(w, r, threadID, filePath, caption)
	}
	log.Printf("[threads-b97] send-photo thread %s: spliced into the Go turn's message %s", threadID, messageID)
	o := jsonx.NewObject()
	o.Set("ok", true)
	o.Set("messageId", messageID)
	o.Set("injected", true)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// ---- POST .../send-widget -------------------------------------------------

// sendWidget snapshots an HTML file and its companion local media assets into
// the local cards store, then splices a compatible tool-widgetRenderer part
// into the live assistant message (or appends a standalone assistant message
// when no live Go turn owns the thread).
func (s *Service) sendWidget(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if s.SnapshotWidget == nil {
		httpx.Error(w, r, http.StatusServiceUnavailable, "widget cards service not available")
		return nil
	}
	ctx := r.Context()
	threadID := router.Param(r, "threadId")
	found, err := s.threadFound(ctx, threadID)
	if err != nil {
		httpx.Error(w, r, http.StatusInternalServerError, "failed to read thread")
		return nil
	}
	if !found {
		httpx.Error(w, r, http.StatusNotFound, "Thread not found: "+threadID)
		return nil
	}
	in, ok := jsonBody(r, body, over)
	if !ok {
		httpx.Error(w, r, http.StatusBadRequest, "invalid JSON body")
		return nil
	}
	filePath, _ := in.Val("filePath").(string)
	if blankJS(filePath) || strings.ContainsRune(filePath, 0) {
		httpx.Error(w, r, http.StatusBadRequest, "filePath required")
		return nil
	}
	title, _ := in.Val("title").(string)
	if title == "" {
		title, _ = in.Val("caption").(string)
	}
	desc, _ := in.Val("description").(string)
	existingCardID, _ := in.Val("cardId").(string)
	var extraAssets []string
	if rawAssets, ok := in.Val("assets").([]any); ok {
		for _, it := range rawAssets {
			if str, ok := it.(string); ok && strings.TrimSpace(str) != "" {
				extraAssets = append(extraAssets, str)
			}
		}
	}

	resolved, ok := resolvePath(filePath)
	if !ok {
		httpx.Error(w, r, http.StatusBadRequest, "invalid filePath")
		return nil
	}
	cardID, version, finalTitle, finalDesc, rewrittenHTML, err := s.SnapshotWidget(ctx, threadID, existingCardID, resolved, title, desc, extraAssets)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		httpx.Error(w, r, status, err.Error())
		return nil
	}

	input := jsonx.NewObject()
	input.Set("title", finalTitle)
	input.Set("description", finalDesc)
	input.Set("html", rewrittenHTML)
	input.Set("cardId", cardID)
	input.Set("version", float64(version))

	output := jsonx.NewObject()
	output.Set("rendered", true)
	output.Set("cardId", cardID)
	output.Set("version", float64(version))

	part := jsonx.NewObject()
	part.Set("type", "tool-widgetRenderer")
	part.Set("toolCallId", cardID+"_v"+strconv.Itoa(version))
	part.Set("state", "output-available")
	part.Set("input", input)
	part.Set("output", output)

	// Prefer splicing into a live assistant message when the thread is
	// currently generating (both Node-less Go turns and Node-managed turns).
	mid, _ := in.Val("messageId").(string)
	var anchor any
	if tid, ok := in.Val("toolCallId").(string); ok && tid != "" {
		anchor = tid
	}
	if gen, err := s.generating(ctx, threadID); err == nil && gen {
		storage, goTurn := "", false
		if s.NodeLessTurn != nil && s.InjectParts != nil {
			storage, goTurn = s.NodeLessTurn(threadID)
		}
		if goTurn && storage != "" {
			if mid == "" || mid == storage {
				entry := jsonx.NewObject()
				entry.Set("afterToolCallId", anchor)
				entry.Set("part", part)
				if s.InjectParts(threadID, storage, jsonx.Marshal([]any{entry})) {
					o := jsonx.NewObject()
					o.Set("ok", true)
					o.Set("messageId", storage)
					o.Set("cardId", cardID)
					o.Set("version", float64(version))
					o.Set("injected", true)
					httpx.JSON(w, r, http.StatusOK, o)
					return nil
				}
			}
		} else if !goTurn && !(s.LocalGen != nil && s.LocalGen(threadID)) && s.Node != nil {
			// Node-managed (or Node-bridged) live turn: splice the pre-snapshotted
			// tool-widgetRenderer part into Node's pendingMessagePartInjections.
			res, rtErr := s.threadsRT(ctx, "inject-part",
				"threadId", threadID,
				"messageId", mid,
				"toolCallId", anchor,
				"part", part,
			)
			if rtErr == nil && res != nil {
				if res.Val("injected") == true {
					targetID, _ := res.Val("messageId").(string)
					if targetID == "" {
						targetID = mid
					}
					log.Printf("[threads-b97] send-widget thread %s: spliced into Node turn message %s (card %s v%d)", threadID, targetID, cardID, version)
					o := jsonx.NewObject()
					o.Set("ok", true)
					o.Set("messageId", targetID)
					o.Set("cardId", cardID)
					o.Set("version", float64(version))
					o.Set("injected", true)
					httpx.JSON(w, r, http.StatusOK, o)
					return nil
				}
				if res.Val("mismatch") == true {
					httpx.Error(w, r, http.StatusConflict, "Thread is currently generating")
					return nil
				}
			}
		}
	}

	// Standalone assistant message at the end of the active path.
	if s.BeginWrite != nil {
		end, ok := s.BeginWrite(threadID)
		if !ok {
			httpx.Error(w, r, http.StatusConflict, "Thread is currently generating")
			return nil
		}
		defer end()
	}
	id, done := s.appendRow(ctx, threadID, []any{part}, nil, "send-widget")
	if !done {
		if gen, err := s.generating(ctx, threadID); err == nil && gen {
			httpx.Error(w, r, http.StatusConflict, "Thread is currently generating")
			return nil
		}
		httpx.Error(w, r, http.StatusInternalServerError, "failed to persist widget card")
		return nil
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	o.Set("messageId", id)
	o.Set("cardId", cardID)
	o.Set("version", float64(version))
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}
