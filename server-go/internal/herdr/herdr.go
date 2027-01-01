// Package herdr is the Go port of herdr's file routes (registerHerdrRoutes
// in electron/herdr/index.ts): POST /api/herdr/upload (the phone's images
// and files, whole or in parts), GET /api/herdr/file (an image an agent
// names by absolute path) and GET /api/herdr/image/:name (an image the
// transcript stored). They touch only files under <userData>/herdr and the
// image folders an agent may name.
//
// B33: POST /api/herdr/rpc checks the method here (400, and 403 for what
// the phone may not call) and has Node's herdr service make the call
// (rpc.go). The mutes are Go's since B77 (mutes.go); the herdr WebSockets
// belong to Node's hub.
//
// B83: GET /api/herdr/chat and /api/herdr/subagent read the session file
// here (chat.go, package herdrtranscript); Node only says which file a pane
// has (transcriptFor, the hub's snapshot).
//
// B100: the setup routes and open-url (b100.go).
//
// GET and POST /api/herdr/dirs list and make folders here (dirs.go).
//
// B88: info, workspaces, live-activity, task, follow, answer and
// restart-agent run here (b88.go, task.go, prompt.go, restart.go); Node
// keeps the hub's own state, one bridge op at a time.
//
// Handlers return httpx.ErrDefer for what they do not reproduce: repeated or
// malformed query keys, compressed or oversized upload bodies, a file system
// error, and Windows paths on the path-based GET routes.
package herdr

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/chatpic"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/smartclassify"
	"github.com/yetone/alma/server-go/internal/toolgroupsummary"
)

// Group is the route group's kill-switch name.
const Group = "herdr"

// uploadLimit is express.raw({limit: '30mb'}).
const uploadLimit = 30 * 1024 * 1024

// Service serves the herdr file routes.
type Service struct {
	DataDir string // Electron's userData; herdr keeps its files in <DataDir>/herdr
	RPC     RPC    // the hub call for POST /api/herdr/rpc; nil leaves the route to Node
	// PaneCwd is a pane's folder (B62); nil leaves commands and files to Node.
	PaneCwd PaneCwd
	// RemoteTree is getRemoteDaemon(host).call('tree', {path, showHidden})
	// for a pane whose folder is a remote host's workspace (G312); nil
	// leaves that tree to Node.
	RemoteTree func(ctx context.Context, host, path string, showHidden bool) (any, error)
	DB         func() *sql.DB // workspaces, for the remote check of a pane's tree
	// MutesChanged tells Node's herdr service the new mute list (B77); nil
	// leaves the mutes routes to Node.
	MutesChanged MutesChanged
	// PinsChanged tells Node's herdr service the new pin list (pins.go);
	// nil leaves the pins routes to Node.
	PinsChanged PinsChanged
	// GroupsChanged tells Node's herdr service or the Go Runtime's hub the
	// updated tab→group map (groups.go); nil leaves the groups routes to Node.
	GroupsChanged GroupsChanged
	// LaterChanged tells Node's herdr service or the Go Runtime's hub the
	// updated tab→untilMs map (later.go); nil leaves the later routes to Node.
	LaterChanged LaterChanged
	// DoneChanged tells the Go Runtime's hub the updated tab→markedMs map
	// (done.go); nil: no Done here.
	DoneChanged DoneChanged
	// MainChats is the panes of swarms' workers and leads' threads, each
	// with its main chat's (tabwatch.go); nil: none.
	MainChats func() map[string]string
	// Crew ends the swarm the chat in pane coordinates and is its workers'
	// panes, whose chats are archived after it; nil: archived alone.
	Crew func(pane string) []string
	// Transcript is a pane's session file (B83); nil leaves chat and
	// subagent to Node.
	Transcript TranscriptFor
	// Hub is one op on Node's herdr service (B88, b88.go); nil leaves info,
	// workspaces, live-activity, task, follow, answer and restart-agent to
	// Node.
	Hub Hub
	// Idle (G22, g22idle.go) is the idle child's environment, for info and
	// setup on a machine with no herdr; nil leaves them to Node.
	Idle IdleFunc
	// Runtime is the Go herdr runtime, Hub its RuntimeHub; nil leaves the
	// archive routes to Node (archive_routes.go).
	Runtime *Runtime
	// SweepSleep is svc.sweepSleep, run after the sleep settings change
	// (nil: none yet).
	SweepSleep func()
	// SysInfo is sysInfo(macDisplayName()), GET /api/herdr/sysinfo; nil
	// leaves it to Node.
	SysInfo func(ctx context.Context) any
	// StepSummaries persists and generates human-readable step group titles
	// for Herdr chats (POST /api/herdr/step-summaries).
	StepSummaries *toolgroupsummary.Service
	// SmartCategories owns AI-driven semantic grouping for Herdr chats
	// (GET/PUT /api/herdr/smart-categories, POST /api/herdr/smart-categories/classify).
	SmartCategories *smartclassify.Service
	// SmartCategoriesChanged broadcasts smart category state changes on /ws/herdr.
	SmartCategoriesChanged func(ctx context.Context, state *jsonx.Object) error
	// HandoffPane runs a Herdr-to-Herdr handoff (wired to lead.Service.Handoff).
	HandoffPane HandoffPaneFunc
	// QuotaAccounts reads local agent quota snapshots for failover selection.
	QuotaAccounts func(ctx context.Context) []QuotaSnapshot
	// DefaultSignedIn reports agents whose default login is known to be signed in.
	DefaultSignedIn func(ctx context.Context) map[string]bool
	// OnPaneHandedOff is notified after a pane is handed off to a replacement pane
	// (used to update linked Bot Goal tasks, etc.).
	OnPaneHandedOff func(ctx context.Context, oldPane, newPane string)

	chatStreamsMu sync.Mutex
	chatStreams   map[*ChatStream]struct{}

	mutes  muteState
	pins   pinState
	groups groupState
	later  laterState
	done   doneState
	watch  tabWatch
	chat   chatState
	b88State
	launches launchState     // POST /api/herdr/launch (launch.go)
	prs      prCache         // GET /api/herdr/prs, POST /api/herdr/pr/merge (prs.go)
	landed   landedCache     // GET /api/herdr/landed (landed.go)
	pulls    pullCache       // one pull request by its address, for a lead (pull.go)
	sent     sentState       // GET /api/herdr/sent (sent.go)
	icons    iconState       // GET /api/herdr/workspace-icons (workspace_icons.go)
	custom   customIconState // PUT /api/herdr/workspace-icons (custom_icons.go)
	models   modelsState     // GET /api/herdr/models (agent_models.go)
	// uploadsPruned is when pruneUploads last ran (unix ms).
	uploadsPruned atomic.Int64

	now    func() time.Time       // tests
	launch func(url string) error // tests: open-url's system opener
}

// Register adds the group's Go routes.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/herdr/image/:name", Group, false, s.image)
	r.Handle(http.MethodGet, "/api/herdr/file", Group, false, s.file)
	r.Handle(http.MethodPost, "/api/herdr/upload", Group, true, s.upload)
	r.Handle(http.MethodGet, "/api/herdr/dirs", Group, false, s.listDirs)
	r.Handle(http.MethodPost, "/api/herdr/dirs", Group, true, s.makeDir)
	r.Handle(http.MethodPost, "/api/herdr/put", Group, true, s.put) // G23: no herdr, Node idle (g23put.go)
	if s.StepSummaries != nil {
		r.Handle(http.MethodPost, "/api/herdr/step-summaries", Group, true, s.stepSummariesRoute)
	}
	if s.SmartCategories != nil {
		s.SmartCategories.Register(r, Group, "/api/herdr/smart-categories")
	}
	if s.RPC != nil {
		r.Handle(http.MethodPost, "/api/herdr/rpc", Group, true, s.rpc)
		r.Handle(http.MethodPost, "/api/herdr/launch", Group, true, s.launchRoute)
	}
	if s.MutesChanged != nil {
		r.Handle(http.MethodGet, "/api/herdr/mutes", Group, false, s.getMutes)
		r.Handle(http.MethodPut, "/api/herdr/mutes", Group, true, s.putMutes)
	}
	if s.PinsChanged != nil {
		r.Handle(http.MethodGet, "/api/herdr/pins", Group, false, s.getPins)
		r.Handle(http.MethodPut, "/api/herdr/pins", Group, true, s.putPins)
	}
	if s.GroupsChanged != nil {
		r.Handle(http.MethodGet, "/api/herdr/groups", Group, false, s.getGroups)
		r.Handle(http.MethodPut, "/api/herdr/groups", Group, true, s.putGroups)
	}
	if s.LaterChanged != nil {
		r.Handle(http.MethodGet, "/api/herdr/later", Group, false, s.getLater)
		r.Handle(http.MethodPut, "/api/herdr/later", Group, true, s.putLater)
	}
	if s.DoneChanged != nil {
		r.Handle(http.MethodGet, "/api/herdr/done", Group, false, s.getDone)
		r.Handle(http.MethodPut, "/api/herdr/done", Group, true, s.putDone)
	}
	if s.PaneCwd != nil {
		r.Handle(http.MethodGet, "/api/herdr/commands", Group, false, s.commands)
		r.Handle(http.MethodGet, "/api/herdr/files", Group, false, s.paneFiles)
		r.Handle(http.MethodGet, "/api/herdr/files/content", Group, false, s.paneFileContent)
		r.Handle(http.MethodGet, "/api/herdr/files/binary", Group, false, s.paneFileBinary)
	}
	if s.SysInfo != nil {
		r.Handle(http.MethodGet, "/api/herdr/sysinfo", Group, false, s.sysInfo)
	}
	if s.Transcript != nil {
		r.Handle(http.MethodGet, "/api/herdr/chat", Group, false, s.chatPage)
		r.Handle(http.MethodGet, "/api/herdr/chat/context", Group, false, s.chatContext) // chat_context.go
		r.Handle(http.MethodGet, "/api/herdr/subagent", Group, false, s.subagentPage)
		r.Handle(http.MethodGet, "/api/herdr/sent", Group, false, s.sentFile) // sent.go
		s.registerChatLast(r)                                                 // chat_last.go
	}
	if s.Hub != nil {
		s.registerB88(r)
		s.registerB100(r)
		s.registerPRs(r) // ALMA_NODE_HERDR_PRS=1 keeps them in Node
		s.registerLanded(r)
		if s.Runtime != nil {
			s.registerRuntime(r)
		}
	}
}

func (s *Service) dir() string { return filepath.Join(s.DataDir, "herdr") }

func (s *Service) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// query is Express's "simple" (querystring) parser for the queries this
// port understands: ok=false for a repeated key or one url.ParseQuery or
// UTF-8 would read differently.
func query(r *http.Request) (map[string]string, bool) {
	vals, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, false
	}
	out := map[string]string{}
	for k, v := range vals {
		if len(v) != 1 || !utf8.ValidString(k) || !utf8.ValidString(v[0]) {
			return nil, false
		}
		out[k] = v[0]
	}
	return out, true
}

// end is res.status(status).end().
func end(w http.ResponseWriter, status int) {
	httpx.Common(w.Header())
	w.WriteHeader(status)
}

// text is res.status(status).send(msg).
func text(w http.ResponseWriter, r *http.Request, status int, msg string) {
	httpx.Send(w, r, status, "text/html; charset=utf-8", []byte(msg))
}

var noCacheDirective = lazyre.New(`(?:^|,)\s*?no-cache\s*?(?:,|$)`)

// serveStaticFile answers GET or HEAD for an already-opened regular file with
// Express send's weak size-mtime ETag and http.ServeContent for conditional
// and range requests. Under ALMA_GO_HERDR=1 (G136/G150) Node skips
// registerHerdrRoutes, so deferring those requests there returned 404.
func serveStaticFile(w http.ResponseWriter, r *http.Request, f *os.File, st os.FileInfo, contentType, cacheControl string) {
	h := w.Header()
	httpx.Common(h)
	h.Set("Cache-Control", cacheControl)
	h.Set("Accept-Ranges", "bytes")
	ms := statMs(st.ModTime())
	modTime := time.UnixMilli(ms).UTC()
	h.Set("Last-Modified", modTime.Format(http.TimeFormat))
	h.Set("ETag", `W/"`+hexInt(st.Size())+"-"+hexInt(ms)+`"`)
	h.Set("Content-Type", contentType)
	req := r
	if noCacheDirective.MatchString(r.Header.Get("Cache-Control")) &&
		(r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "") {
		cp := r.Clone(r.Context())
		cp.Header.Del("If-None-Match")
		cp.Header.Del("If-Modified-Since")
		req = cp
	}
	http.ServeContent(w, req, st.Name(), modTime, f)
}

// ---- GET /api/herdr/image/:name ------------------------------------------

var imageName = lazyre.New(`^[0-9a-f]{32}\.(png|jpg|gif|webp)$`)

var imageTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp"}

func (s *Service) image(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) || s.DataDir == "" {
		return httpx.ErrDefer
	}
	name := router.Param(r, "name")
	if !imageName.MatchString(name) {
		end(w, http.StatusNotFound)
		return nil
	}
	file := filepath.Join(s.dir(), "images", name)
	st, err := os.Stat(file)
	if errors.Is(err, fs.ErrNotExist) {
		end(w, http.StatusNotFound)
		return nil
	}
	// The data folder may be below a dot folder (~/.local/share/alma), so the
	// path isn't checked for one: the name is, above.
	if err != nil || !st.Mode().IsRegular() {
		return httpx.ErrDefer
	}
	const forGood = "private, max-age=31536000, immutable"
	if chatpic.Serve(w, r, file, forGood) {
		return nil
	}
	f, err := os.Open(file)
	if err != nil {
		return httpx.ErrDefer
	}
	defer f.Close()
	if st, err = f.Stat(); err != nil || !st.Mode().IsRegular() {
		return httpx.ErrDefer
	}
	serveStaticFile(w, r, f, st, imageTypes[filepath.Ext(name)], forGood)
	return nil
}

func hexInt(n int64) string { return strconv.FormatInt(n, 16) }

func decInt(n int64) string { return strconv.FormatInt(n, 10) }

// ---- GET /api/herdr/file -------------------------------------------------

var fileTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".heic": "image/heic",
	".bmp":  "image/bmp",
	".tiff": "image/tiff",
	".svg":  "image/svg+xml",
}

// extname is Node's posix path.extname.
func extname(p string) string {
	p = strings.TrimRight(p, "/")
	base := p[strings.LastIndex(p, "/")+1:]
	i := strings.LastIndex(base, ".")
	if i <= 0 || base == ".." {
		return ""
	}
	return base[i:]
}

// tmpDir is Node's os.tmpdir() on POSIX.
func tmpDir() string {
	p := os.Getenv("TMPDIR")
	if p == "" {
		p = os.Getenv("TMP")
	}
	if p == "" {
		p = os.Getenv("TEMP")
	}
	if p == "" {
		p = "/tmp"
	}
	if len(p) > 1 && strings.HasSuffix(p, "/") {
		p = p[:len(p)-1]
	}
	return p
}

// realOr is fs.realpathSync(dir), or dir when it fails.
func realOr(dir string) string {
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		if a, err := filepath.Abs(r); err == nil {
			return a
		}
	}
	return dir
}

// imagePathAllowed is imagePathAllowed in electron/herdr/index.ts.
func imagePathAllowed(p, home, tmp string, extraAllowed ...string) bool {
	inside := func(dir string) bool {
		if !strings.HasSuffix(dir, "/") {
			dir += "/"
		}
		return strings.HasPrefix(p, dir)
	}
	for _, d := range extraAllowed {
		if d != "" && inside(realOr(d)) {
			return true
		}
	}
	h := realOr(home)
	if inside(h) {
		return !inside(filepath.Join(h, "Library"))
	}
	for _, d := range []string{tmp, "/tmp", "/private/tmp", "/private/var/folders"} {
		if inside(realOr(d)) {
			return true
		}
	}
	return false
}

func (s *Service) file(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return httpx.ErrDefer
	}
	if runtime.GOOS == "windows" {
		return s.winFile(w, r) // winfile.go
	}
	q, ok := query(r)
	if !ok {
		return httpx.ErrDefer
	}
	p := q["path"]
	home, err := os.UserHomeDir()
	if err != nil {
		return httpx.ErrDefer
	}
	if strings.HasPrefix(p, "~/") {
		// path.join keeps a trailing slash, which the realpath below
		// turns into a 403 or 404 depending on what is there.
		if strings.HasSuffix(p, "/") || strings.HasSuffix(p, "/.") || strings.HasSuffix(p, "/..") {
			return httpx.ErrDefer
		}
		p = filepath.Join(home, p[2:])
	}
	if !strings.HasPrefix(p, "/") {
		text(w, r, http.StatusBadRequest, "absolute path required")
		return nil
	}
	if strings.HasSuffix(p, "/") || strings.ContainsRune(p, 0) {
		return httpx.ErrDefer
	}
	p = filepath.Clean(p)
	typ := fileTypes[strings.ToLower(extname(p))]
	if typ == "" {
		text(w, r, http.StatusForbidden, "only images are served")
		return nil
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		end(w, http.StatusNotFound)
		return nil
	}
	var uploadsDir string
	if s.DataDir != "" {
		uploadsDir = filepath.Join(s.dir(), "uploads")
	}
	if !imagePathAllowed(real, home, tmpDir(), uploadsDir) {
		text(w, r, http.StatusForbidden, "not a place agents keep images")
		return nil
	}
	return serveImage(w, r, real, typ)
}

// serveImage is the route's end: 404 for what is not a file of at most
// 50 MB, else the file as typ, or the small copy of it a phone's chat asks
// for.
func serveImage(w http.ResponseWriter, r *http.Request, real, typ string) error {
	st, err := os.Stat(real)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 50*1024*1024 {
		end(w, http.StatusNotFound)
		return nil
	}
	const aMinute = "private, max-age=60"
	if chatpic.Serve(w, r, real, aMinute) {
		return nil
	}
	f, err := os.Open(real)
	if err != nil {
		return httpx.ErrDefer // Node's read stream fails after the headers
	}
	defer f.Close()
	h := w.Header()
	httpx.Common(h)
	h.Set("Content-Type", typ)
	h.Set("Cache-Control", aMinute)
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return nil
	}
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush() // a piped stream: chunked, no Content-Length
	}
	_, _ = io.Copy(w, f)
	return nil
}

// ---- POST /api/herdr/upload ----------------------------------------------

var uploadTypes = map[string]string{
	"image/png":  ".png",
	"image/jpeg": ".jpg",
	"image/heic": ".heic",
	"image/gif":  ".gif",
	"image/webp": ".webp",
}

var nameUnsafe = lazyre.New(`[\x00-\x1f<>:"|?*]`)

// uploadName is uploadName in electron/herdr/index.ts, path.basename on
// the server's own OS.
func uploadName(v string, present bool) string {
	return uploadNameFor(v, present, runtime.GOOS == "windows")
}

// uploadNameFor is uploadName with path.win32.basename when win, which
// drops a drive prefix ("C:x.pdf" is x.pdf). slice(0, 120) can split a
// surrogate pair: its half is U+FFFD, as Node writes it to disk (G313).
func uploadNameFor(v string, present, win bool) string {
	if !present {
		return ""
	}
	v = strings.ReplaceAll(v, `\`, "/")
	if win && len(v) >= 2 && v[1] == ':' && (v[0] >= 'A' && v[0] <= 'Z' || v[0] >= 'a' && v[0] <= 'z') {
		v = v[2:]
	}
	v = strings.TrimRight(v, "/")
	v = v[strings.LastIndex(v, "/")+1:]
	v = nameUnsafe.ReplaceAllString(v, "_")
	v = strings.TrimLeft(v, ".")
	v = jsonx.TrimJS(v)
	if u := utf16.Encode([]rune(v)); len(u) > 120 {
		v = string(utf16.Decode(u[:120]))
	}
	return v
}

func (s *Service) stamp() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return s.clock().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b[:])
}

var uploadID = lazyre.New(`^[A-Za-z0-9-]{8,64}$`)

func (s *Service) upload(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	// express.json skips only this exact path; any other spelling of it is
	// parsed as JSON first. The raw parser inflates compressed bodies and
	// answers 413 past its limit.
	if r.URL.EscapedPath() != "/api/herdr/upload" || s.DataDir == "" || over ||
		r.Header.Get("Content-Encoding") != "" || len(body) > uploadLimit {
		return httpx.ErrDefer
	}
	q, ok := query(r)
	if !ok {
		return httpx.ErrDefer
	}
	rawName, hasName := q["name"]
	name := uploadName(rawName, hasName)
	machine := strings.TrimSpace(q["machine"])
	var machineCall coreCallFn
	if machine != "" {
		if s.Runtime == nil || s.Runtime.CoreSource == nil || s.Runtime.CoreSource.client == nil {
			text(w, r, http.StatusServiceUnavailable, "herdr-core is not running")
			return nil
		}
		machineCall = s.Runtime.CoreSource.client.Call
	}
	data := s.dir()
	if now := s.clock(); now.UnixMilli()-s.uploadsPruned.Load() >= 3_600_000 {
		s.uploadsPruned.Store(now.UnixMilli())
		pruneUploads(data, now)
	}
	if id, parts := q["upload"]; parts {
		if name == "" {
			text(w, r, http.StatusBadRequest, "a file in parts needs a name")
			return nil
		}
		if !hasBody(r) {
			text(w, r, http.StatusBadRequest, "empty upload") // req.body is not a Buffer
			return nil
		}
		offset := math.NaN()
		if o, has := q["offset"]; has {
			offset = jsonx.StringToNumber(o)
		}
		file, size, status, msg, err := appendPart(data, id, offset, body, s.clock())
		if err != nil {
			return uploadFail(w, r, err)
		}
		if status != 0 {
			httpx.Error(w, r, status, msg)
			return nil
		}
		if q["done"] != "1" {
			o := jsonx.NewObject()
			o.Set("received", float64(size))
			httpx.JSON(w, r, http.StatusOK, o)
			return nil
		}
		if machine != "" {
			f, err := os.Open(file)
			if err != nil {
				_ = os.Remove(file)
				return uploadFail(w, r, err)
			}
			dest, err := uploadRemoteMachineFile(machineCall, machine, s.stamp(), name, "", f)
			_ = f.Close()
			_ = os.Remove(file)
			if err != nil {
				return uploadFail(w, r, err)
			}
			return pathAnswer(w, r, dest)
		}
		dir := filepath.Join(data, "uploads", s.stamp())
		dest := filepath.Join(dir, name)
		if err := uploadMkdir(dir); err != nil {
			return uploadFail(w, r, err)
		}
		if err := os.Rename(file, dest); err != nil {
			return uploadFail(w, r, err)
		}
		return pathAnswer(w, r, dest)
	}
	ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
	ext := uploadTypes[jsonx.TrimJS(ct)]
	if ext == "" && name == "" {
		text(w, r, http.StatusUnsupportedMediaType, "unsupported image type")
		return nil
	}
	if len(body) == 0 {
		text(w, r, http.StatusBadRequest, "empty upload")
		return nil
	}
	base := s.stamp()
	if machine != "" {
		dest, err := uploadRemoteMachineFile(machineCall, machine, base, name, ext, bytes.NewReader(body))
		if err != nil {
			return uploadFail(w, r, err)
		}
		return pathAnswer(w, r, dest)
	}
	dir := filepath.Join(data, "uploads")
	file := filepath.Join(dir, base+ext)
	if name != "" {
		dir = filepath.Join(dir, base)
		file = filepath.Join(dir, name)
	}
	if err := uploadMkdir(dir); err != nil {
		return uploadFail(w, r, err)
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return uploadFail(w, r, err)
	}
	_, werr := f.Write(body)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(file)
		return uploadFail(w, r, werr)
	}
	return pathAnswer(w, r, file)
}

// hasBody is type-is hasBody: a Content-Length or Transfer-Encoding, so
// express.raw reads a Buffer, an empty one too.
func hasBody(r *http.Request) bool {
	return r.ContentLength > 0 || r.Header.Get("Content-Length") != "" || len(r.TransferEncoding) > 0
}

// uploadFail is the upload's res.status(500).send(err.message) for an fs
// error, in Node's words.
func uploadFail(w http.ResponseWriter, r *http.Request, err error) error {
	msg := err.Error()
	var le *os.LinkError
	var pe *fs.PathError
	var me mkdirMsg
	switch {
	case errors.As(err, &me):
		msg = string(me)
	case errors.As(err, &le):
		msg = nodeFSError(le.Err, "rename", le.Old).msg + " -> '" + le.New + "'"
	case errors.As(err, &pe) && (pe.Op == "write" || pe.Op == "close"):
		msg = strings.TrimSuffix(nodeFSError(pe.Err, "write", "").msg, " ''")
	case errors.As(err, &pe):
		msg = nodeFSError(pe.Err, pe.Op, pe.Path).msg
	}
	text(w, r, http.StatusInternalServerError, msg)
	return nil
}

// mkdirMsg is a failed recursive mkdir as Node words it.
type mkdirMsg string

func (m mkdirMsg) Error() string { return string(m) }

// uploadMkdir is fs.mkdirSync(dir, {recursive: true, mode: 0o700}), failing
// as Node's mkdirp does on every OS: the error names dir itself, a file
// where dir goes is EEXIST and a file above it ENOTDIR.
func uploadMkdir(dir string) error {
	err := os.MkdirAll(dir, 0o700)
	if err == nil {
		return nil
	}
	tail := ", mkdir '" + dir + "'"
	if st, e := os.Stat(dir); e == nil && !st.IsDir() {
		return mkdirMsg("EEXIST: file already exists" + tail)
	}
	for p := filepath.Dir(dir); ; p = filepath.Dir(p) {
		if st, e := os.Stat(p); e == nil {
			if !st.IsDir() {
				return mkdirMsg("ENOTDIR: not a directory" + tail)
			}
			break
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return mkdirMsg(nodeFSError(pe.Err, "mkdir", dir).msg)
	}
	return err
}

func pathAnswer(w http.ResponseWriter, r *http.Request, file string) error {
	o := jsonx.NewObject()
	o.Set("path", file)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// uploadKeep is UPLOAD_KEEP_MS in electron/herdr/index.ts.
const uploadKeep = 14 * 24 * time.Hour

// pruneUploads is pruneUploads in electron/herdr/index.ts (its hourly gate
// in upload): what the phone sent more than uploadKeep ago goes, so the
// folder doesn't grow for good (Discord: yukiho); .partial keeps its own day.
func pruneUploads(data string, now time.Time) int {
	dir := filepath.Join(data, "uploads")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, e := range entries {
		if e.Name() == ".partial" {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if st, err := os.Lstat(p); err == nil && now.Sub(st.ModTime()) > uploadKeep {
			if os.RemoveAll(p) == nil {
				removed++
			}
		}
	}
	return removed
}

// appendPart is appendUploadPart in electron/herdr/index.ts: status != 0
// is its {error, status} answer; err is a file system failure.
func appendPart(data, id string, offset float64, body []byte, now time.Time) (file string, size int64, status int, msg string, err error) {
	if !uploadID.MatchString(id) {
		return "", 0, http.StatusBadRequest, "bad upload id", nil
	}
	if offset != math.Trunc(offset) || math.Abs(offset) > 1<<53-1 || offset < 0 {
		return "", 0, http.StatusBadRequest, "bad offset", nil
	}
	dir := filepath.Join(data, "uploads", ".partial")
	file = filepath.Join(dir, id)
	if err = uploadMkdir(dir); err != nil {
		return
	}
	if offset == 0 {
		// An upload the phone gave up on is left behind; a day on, it goes.
		if entries, rerr := os.ReadDir(dir); rerr == nil {
			for _, e := range entries {
				p := filepath.Join(dir, e.Name())
				// rmSync without recursive leaves a folder alone.
				if st, serr := os.Stat(p); serr == nil && !st.IsDir() && now.Sub(st.ModTime()) > 24*time.Hour {
					_ = os.Remove(p)
				}
			}
		} else {
			return "", 0, 0, "", rerr
		}
		if err = os.WriteFile(file, body, 0o600); err != nil {
			return
		}
		return file, int64(len(body)), 0, "", nil
	}
	st, serr := os.Stat(file)
	if serr != nil {
		return "", 0, http.StatusConflict, "unknown upload", nil
	}
	if float64(st.Size()) != offset {
		return "", 0, http.StatusConflict, "expected offset " + decInt(st.Size()), nil
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return
	}
	_, err = f.Write(body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return
	}
	return file, st.Size() + int64(len(body)), 0, "", nil
}

// statMs is fs.Stats#mtime.getTime(): Node computes mtimeMs as the double
// sec*1e3 + nsec/1e6 and builds the Date from Math.round of it, so the
// millisecond rounds to nearest (and can carry into the next second).
func statMs(t time.Time) int64 {
	ms := float64(t.Unix())*1e3 + float64(t.Nanosecond())/1e6
	return int64(math.Floor(ms + 0.5))
}
