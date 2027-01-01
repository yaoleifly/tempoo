package workspaces

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/yetone/alma/server-go/internal/fswatch"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/remotehosts"
	"github.com/yetone/alma/server-go/internal/router"
)

const (
	treeMaxEntries   = 20_000
	textPreviewLimit = 2 * 1024 * 1024
	textPreviewCap   = 5 * 1024 * 1024
)

// ErrIsDir reports that a file-preview target is a directory (e.g. a folder
// or macOS .app bundle), answered as 400 rather than 500 EISDIR.
var ErrIsDir = errors.New("path is a directory")

// localWorkspace loads :id (404 when missing) and defers for a workspace
// whose files live on a remote host. ws is nil after a response was sent.
// The row's own host decides, not the first row with its path: Node scopes
// /api/workspaces/:id to that workspace's host (runWithWorkspaceHost), as
// /root/projects on hosts A, B and C are three workspaces (Discord: Notalk).
func (s *Service) localWorkspace(w http.ResponseWriter, r *http.Request, db *sql.DB) (*workspace, error) {
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return nil, err
	}
	if ws.RemoteHostID() != "" {
		return nil, httpx.DeferBecause("remote workspace") // G422
	}
	return ws, nil
}

// ---- tree -----------------------------------------------------------------

// treeCollators: a Collator keeps state between calls, so each tree
// build (HTTP requests and /ws/workspace connections run at once) takes
// its own.
var treeCollators = sync.Pool{New: func() any { return collate.New(language.Und) }}

var shadowRootNames = map[string]bool{"Users": true, "home": true, "private": true, "var": true, "tmp": true, "opt": true, "etc": true, "System": true, "Volumes": true, "usr": true}

var alwaysSkipped = map[string]bool{"node_modules": true, "dist": true, "build": true, ".next": true, ".cache": true, ".alma-snapshots": true, ".git": true}

type treeNode struct {
	name     string
	isDir    bool
	obj      *jsonx.Object
	children *[]*treeNode
}

func nodesJSON(ns []*treeNode) []any {
	out := make([]any, len(ns))
	for i, n := range ns {
		if n.isDir {
			n.obj.Set("children", nodesJSON(*n.children))
		}
		out[i] = n.obj
	}
	return out
}

// buildTree is fileWatcher.buildFileTree for a local workspace:
// breadth-first, capped at 20000 entries, directories first and then by
// localeCompare. ok=false when the root cannot be read (Node answers 500).
func buildTree(root string, showHidden bool, maxEntries int) ([]any, bool) {
	res, err := buildTreeWithOpts(root, "", treeOptions{
		showHidden:   showHidden,
		maxEntries:   maxEntries,
		maxDepth:     -1,
		skipFileStat: fswatch.IsUNCPath(root),
	})
	return res.nodes, err == nil
}

// buildTreeAt is buildFileTree(root, start, {maxDepth}): the tree below
// root/start, at most maxDepth levels (-1: all). Paths use / on every OS
// (#553). err is the start folder's read error.
func buildTreeAt(root, start string, showHidden bool, maxEntries, maxDepth int) ([]any, error) {
	unc := fswatch.IsUNCPath(root)
	budget := defaultTreeLocalBudget
	if unc {
		budget = defaultTreeUNCBudget
	}
	res, err := buildTreeWithOpts(root, start, treeOptions{
		showHidden:   showHidden,
		maxEntries:   maxEntries,
		maxDepth:     maxDepth,
		budget:       budget,
		skipFileStat: unc,
	})
	return res.nodes, err
}

func buildTreeWithOpts(root, start string, opts treeOptions) (treeResult, error) {
	readDir := opts.readDir
	if readDir == nil {
		readDir = os.ReadDir
	}
	nowFn := opts.now
	if nowFn == nil {
		nowFn = time.Now
	}
	var deadline time.Time
	if opts.budget > 0 {
		deadline = nowFn().Add(opts.budget)
	}
	top := []*treeNode{}
	type level struct {
		rel   string
		nodes *[]*treeNode
	}
	left := opts.maxEntries
	if left <= 0 {
		left = treeMaxEntries
	}
	maxDepth := opts.maxDepth
	truncated := false
	cur := []level{{start, &top}}
	for len(cur) > 0 && left > 0 && maxDepth != 0 {
		maxDepth--
		var next []level
		budgetExceeded := false
		for _, dir := range cur {
			if left <= 0 {
				truncated = true
				break
			}
			isRootLevel := dir.nodes == &top
			if opts.ctx != nil && opts.ctx.Err() != nil {
				if isRootLevel {
					return treeResult{}, opts.ctx.Err()
				}
				truncated = true
				budgetExceeded = true
				break
			}
			if !deadline.IsZero() && !isRootLevel && !nowFn().Before(deadline) {
				truncated = true
				budgetExceeded = true
				break
			}
			full := filepath.Join(root, dir.rel)
			entries, err := readDir(full)
			if err != nil {
				if isRootLevel {
					return treeResult{}, err
				}
				continue
			}
			for _, e := range entries {
				if left <= 0 {
					truncated = true
					break
				}
				// Check entry name before Type()/Info() so heavy ignored folders
				// (.git, node_modules, etc.) never trigger extra syscalls over 9p/UNC.
				name := e.Name()
				if !opts.showHidden && strings.HasPrefix(name, ".") {
					continue
				}
				if alwaysSkipped[name] {
					continue
				}
				t := e.Type()
				if t.IsDir() && dir.rel == "" && shadowRootNames[name] {
					continue
				}
				rel := name
				if dir.rel != "" {
					rel = dir.rel + "/" + name
				}
				switch {
				case t.IsDir():
					left--
					children := []*treeNode{}
					o := obj("name", name, "path", rel, "type", "directory")
					*dir.nodes = append(*dir.nodes, &treeNode{name: name, isDir: true, obj: o, children: &children})
					next = append(next, level{rel, &children})
				case t.IsRegular():
					left--
					o := obj("name", name, "path", rel, "type", "file")
					if !opts.skipFileStat {
						// DirEntry.Info() avoids extra Stat syscalls on Windows
						// where FindNextFile already populates size and modtime.
						if st, err := e.Info(); err == nil {
							o.Set("size", st.Size())
							o.Set("modifiedAt", st.ModTime().UTC().Format("2006-01-02T15:04:05.000Z"))
						}
					}
					*dir.nodes = append(*dir.nodes, &treeNode{name: name, obj: o})
				}
			}
			ns := *dir.nodes
			coll := treeCollators.Get().(*collate.Collator)
			sort.SliceStable(ns, func(i, j int) bool {
				if ns[i].isDir != ns[j].isDir {
					return ns[i].isDir
				}
				return coll.CompareString(ns[i].name, ns[j].name) < 0
			})
			treeCollators.Put(coll)
		}
		if budgetExceeded {
			break
		}
		cur = next
	}
	if left <= 0 && len(cur) > 0 {
		truncated = true
	}
	return treeResult{nodes: nodesJSON(top), truncated: truncated}, nil
}

func (s *Service) files(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	q, ok := query(r)
	if !ok {
		return errDefer
	}
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return err
	}
	if host := ws.RemoteHostID(); host != "" {
		return s.remoteFiles(w, r, ws, host, qtrue(q, "showHiddenFiles"))
	}
	maxDepth := -1
	for _, k := range []string{"depth", "maxDepth"} {
		if raw, present, rep := qone(q, k); present && !rep && raw != "" {
			if d, err := strconv.Atoi(raw); err == nil && d > 0 {
				maxDepth = d
				break
			}
		}
	}
	refresh := qtrue(q, "refresh")
	if !refresh {
		if raw, present, rep := qone(q, "refresh"); present && !rep && raw == "1" {
			refresh = true
		}
	}
	res, err := buildTreeCached(r.Context(), ws.Path(), qtrue(q, "showHiddenFiles"), treeMaxEntries, maxDepth, refresh)
	if err != nil {
		if r.Context().Err() != nil {
			return nil
		}
		return errDefer
	}
	out := obj("files", res.nodes, "workspacePath", ws.Path())
	if res.truncated {
		out.Set("truncated", true)
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

// remoteFiles is buildFileTree for a remote workspace (G379): the host's
// daemon walks the tree in one call, and a failure is the route's 500.
func (s *Service) remoteFiles(w http.ResponseWriter, r *http.Request, ws *workspace, host string, showHidden bool) error {
	if s.RemoteTree == nil || ws.Path() == "" || os.Getenv("ALMA_NODE_REMOTE_TREE") == "1" {
		return httpx.DeferBecause("remote workspace tree")
	}
	tree, err := s.RemoteTree(r.Context(), host, ws.Path(), showHidden)
	if err != nil {
		if r.Context().Err() != nil {
			return nil
		}
		httpx.Error(w, r, 500, "Failed to get workspace files: "+err.Error())
		return nil
	}
	httpx.JSON(w, r, 200, obj("files", tree, "workspacePath", ws.Path()))
	return nil
}

// ---- reads ----------------------------------------------------------------

var languages = map[string]string{
	".ts": "typescript", ".tsx": "tsx", ".js": "javascript", ".jsx": "jsx", ".json": "json",
	".html": "html", ".htm": "html", ".css": "css", ".scss": "scss", ".sass": "sass", ".less": "less",
	".md": "markdown", ".mdx": "mdx", ".py": "python", ".rb": "ruby", ".go": "go", ".rs": "rust",
	".java": "java", ".kt": "kotlin", ".swift": "swift", ".c": "c", ".cpp": "cpp", ".h": "c",
	".hpp": "cpp", ".cs": "csharp", ".php": "php", ".sql": "sql", ".sh": "bash", ".bash": "bash",
	".zsh": "bash", ".yaml": "yaml", ".yml": "yaml", ".toml": "toml", ".xml": "xml", ".svg": "svg",
	".vue": "vue", ".svelte": "svelte",
}

// extname is path.extname: the last '.' of the base name, unless the base
// starts with it.
func extname(p string) string {
	base := p
	if i := strings.LastIndexAny(p, `/`+string(filepath.Separator)); i >= 0 {
		base = p[i+1:]
	}
	i := strings.LastIndex(base, ".")
	if i <= 0 {
		return ""
	}
	return base[i:]
}

func detectLanguage(p string) string {
	if l, ok := languages[strings.ToLower(extname(p))]; ok {
		return l
	}
	return "plaintext"
}

// decodeUTF8 is Buffer.toString('utf8'): one U+FFFD per maximal subpart of
// an ill-formed sequence (WHATWG), and the BOM is kept.
func decodeUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	sb.Grow(len(b))
	for i := 0; i < len(b); {
		r, size := utf8.DecodeRune(b[i:])
		if r != utf8.RuneError || size > 1 {
			sb.Write(b[i : i+size])
			i += size
			continue
		}
		sb.WriteRune(utf8.RuneError)
		i += maximalSubpart(b[i:])
	}
	return sb.String()
}

// maximalSubpart is the length of the ill-formed prefix of b that WHATWG
// replaces with a single U+FFFD.
func maximalSubpart(b []byte) int {
	c := b[0]
	var need int
	lo, hi := byte(0x80), byte(0xBF)
	switch {
	case c >= 0xC2 && c <= 0xDF:
		need = 1
	case c == 0xE0:
		need, lo = 2, 0xA0
	case c >= 0xE1 && c <= 0xEC, c == 0xEE, c == 0xEF:
		need = 2
	case c == 0xED:
		need, hi = 2, 0x9F
	case c == 0xF0:
		need, lo = 3, 0x90
	case c >= 0xF1 && c <= 0xF3:
		need = 3
	case c == 0xF4:
		need, hi = 3, 0x8F
	default:
		return 1
	}
	n := 1
	for k := 0; k < need && n < len(b); k++ {
		x := b[n]
		if x < lo || x > hi {
			break
		}
		lo, hi = 0x80, 0xBF
		n++
	}
	return n
}

func (s *Service) fileContent(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	q, ok := query(r)
	if !ok {
		return errDefer
	}
	filePath := router.Param(r, "filePath")
	if filePath == "" {
		httpx.Error(w, r, 400, "File path is required")
		return nil
	}
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return err
	}
	maxBytes, ok := maxBytesParam(q)
	if !ok {
		return errDefer
	}
	if host := ws.RemoteHostID(); host != "" {
		return s.remoteFileContent(w, r, ws, host, filePath, maxBytes)
	}
	if filepath.IsAbs(filePath) {
		// Node reads an absolute path as an external file; left to it.
		return errDefer
	}
	full, inside, unsure := containedPath(ws.Path(), filePath, false, followAll)
	if unsure {
		return errDefer
	}
	if !inside {
		httpx.Error(w, r, 403, "Access denied")
		return nil
	}
	return textPreview(w, r, full, filePath, maxBytes)
}

// remoteFileContent is getFileContent for a remote workspace (G380): stat
// and readFile through the host's daemon, with the local size limits. An
// absolute path is read as it is; a relative one must stay inside the
// workspace (posix paths, as the host's).
func (s *Service) remoteFileContent(w http.ResponseWriter, r *http.Request, ws *workspace, host, filePath string, maxBytes int) error {
	if s.RemoteCall == nil || ws.Path() == "" || strings.HasSuffix(filePath, "/") || os.Getenv("ALMA_NODE_REMOTE_FILES") == "1" {
		return httpx.DeferBecause("remote workspace file")
	}
	remotePath := filePath
	if !path.IsAbs(filePath) {
		remotePath = path.Join(ws.Path(), filePath)
		if !posixWithin(ws.Path(), remotePath) {
			httpx.Error(w, r, 403, "Access denied")
			return nil
		}
	}
	fail := func(err error) error {
		var de *remotehosts.DaemonError
		switch {
		case r.Context().Err() != nil:
		case errors.As(err, &de) && de.Code == "ENOENT":
			httpx.Error(w, r, 404, "File not found")
		case errors.As(err, &de) && de.Code == "EISDIR":
			httpx.Error(w, r, 400, "Path is a directory")
		default:
			httpx.Error(w, r, 500, "Failed to get file content: "+err.Error())
		}
		return nil
	}
	raw, err := s.RemoteCall(r.Context(), host, "stat", map[string]any{"path": remotePath}, 60*time.Second)
	if err != nil {
		return fail(err)
	}
	var st struct {
		Type string   `json:"type"`
		Size *float64 `json:"size"`
	}
	if json.Unmarshal(raw, &st) != nil {
		return httpx.DeferBecause("remote stat shape")
	}
	if st.Type == "directory" {
		httpx.Error(w, r, 400, "Path is a directory")
		return nil
	}
	if st.Size == nil || *st.Size < 0 || *st.Size > 1<<50 || *st.Size != float64(int64(*st.Size)) {
		return httpx.DeferBecause("remote stat shape")
	}
	size := int64(*st.Size)
	res := obj("content", "", "language", detectLanguage(filePath), "size", size, "tooLarge", false, "truncated", false)
	toRead := size
	if maxBytes < 0 {
		if size > textPreviewLimit {
			res.Set("tooLarge", true)
			res.Set("path", filePath)
			httpx.JSON(w, r, 200, res)
			return nil
		}
	} else {
		toRead = min(size, int64(maxBytes), textPreviewCap)
	}
	raw, err = s.RemoteCall(r.Context(), host, "readFile", map[string]any{"path": remotePath}, 60*time.Second)
	if err != nil {
		return fail(err)
	}
	var file struct {
		B64 *string `json:"b64"`
	}
	if json.Unmarshal(raw, &file) != nil || file.B64 == nil {
		return httpx.DeferBecause("remote read shape")
	}
	data, err := base64.StdEncoding.DecodeString(*file.B64)
	if err != nil {
		return httpx.DeferBecause("remote read shape")
	}
	if toRead < size {
		data = data[:min(int64(len(data)), toRead)]
		res.Set("truncated", true)
	}
	res.Set("content", decodeUTF8(data))
	res.Set("path", filePath)
	httpx.JSON(w, r, 200, res)
	return nil
}

// posixWithin is isPathWithin(root, target, path.posix). Both paths
// resolve against the same cwd, so a relative root compares as written.
func posixWithin(root, target string) bool {
	if !path.IsAbs(root) {
		root, target = "/"+root, "/"+target
	}
	root, target = path.Clean(root), path.Clean(target)
	return target == root || root == "/" || strings.HasPrefix(target, root+"/")
}

// maxBytesParam is Node's maxBytes: parseInt of a single string, used when
// finite (-1 when unset). ok=false for values Go does not reproduce.
func maxBytesParam(q url.Values) (int, bool) {
	maxBytes := -1
	if v, present, rep := qone(q, "maxBytes"); present && !rep {
		if f, ok := jsParseInt(v); ok {
			if f < 0 || f > 1<<50 {
				return 0, false
			}
			maxBytes = int(f)
		}
	}
	return maxBytes, true
}

// textPreview answers fileWatcher.getFileContent for the file at full, with
// filePath as the language source and the response's path.
func textPreview(w http.ResponseWriter, r *http.Request, full, filePath string, maxBytes int) error {
	res, missing, err := readPreview(full, filePath, maxBytes)
	if missing {
		httpx.Error(w, r, 404, "File not found")
		return nil
	}
	if errors.Is(err, ErrIsDir) {
		httpx.Error(w, r, 400, "Path is a directory")
		return nil
	}
	if err != nil {
		return errDefer
	}
	res.Set("path", filePath)
	httpx.JSON(w, r, 200, res)
	return nil
}

// readPreview is getFileContent's result for the file at full, with
// langPath as the language source. missing reports a file that is not
// there; err any other failure (ErrIsDir for a directory, or errDefer for
// other non-regular files).
func readPreview(full, langPath string, maxBytes int) (res *jsonx.Object, missing bool, err error) {
	st, err := os.Stat(full)
	if isNotExist(err) {
		return nil, true, err
	}
	if err != nil {
		return nil, false, err
	}
	if st.IsDir() {
		return nil, false, ErrIsDir
	}
	if !st.Mode().IsRegular() {
		return nil, false, errDefer
	}
	size := st.Size()
	res = obj("content", "", "language", detectLanguage(langPath), "size", size, "tooLarge", false, "truncated", false)
	toRead := size
	if maxBytes < 0 {
		if size > textPreviewLimit {
			res.Set("tooLarge", true)
			return res, false, nil
		}
	} else {
		toRead = min(size, int64(maxBytes), textPreviewCap)
	}
	f, err := os.Open(full)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	var data []byte
	if toRead >= size {
		data, err = io.ReadAll(f)
	} else {
		data = make([]byte, toRead)
		var n int
		n, err = io.ReadFull(f, data)
		data = data[:n]
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			err = nil
		}
		res.Set("truncated", true)
	}
	if err != nil {
		return nil, false, err
	}
	res.Set("content", decodeUTF8(data))
	return res, false, nil
}

var mimeTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".svg": "image/svg+xml", ".ico": "image/x-icon", ".bmp": "image/bmp",
	".avif": "image/avif", ".pdf": "application/pdf", ".mp4": "video/mp4", ".webm": "video/webm",
	".mov": "video/quicktime", ".avi": "video/x-msvideo", ".mkv": "video/x-matroska",
	".m4v": "video/x-m4v", ".ogv": "video/ogg", ".mp3": "audio/mpeg", ".wav": "audio/wav",
	".ogg": "audio/ogg", ".m4a": "audio/mp4", ".flac": "audio/flac", ".aac": "audio/aac",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".xls":  "application/vnd.ms-excel",
}

var rangeRe = lazyre.New(`^bytes=(\d{1,15})-(\d{0,15})$`)

func (s *Service) fileBinary(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return errDefer
	}
	db := s.db()
	if db == nil {
		return errDefer
	}
	filePath := router.Param(r, "filePath")
	if filePath == "" {
		httpx.Error(w, r, 400, "File path is required")
		return nil
	}
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return err
	}
	if host := ws.RemoteHostID(); host != "" {
		return s.remoteFileBinary(w, r, ws, host, filePath)
	}
	full, inside, unsure := containedPath(ws.Path(), filePath, false, followAll)
	if unsure {
		return errDefer
	}
	if !inside {
		httpx.Error(w, r, 403, "Access denied")
		return nil
	}
	return serveBytes(w, r, full, filePath)
}

// remoteFileBinary is getWorkspaceFileBinary for a remote workspace (G382):
// the bytes come from the host daemon's readFile and are served as a local
// file's. The path is always posix-joined to the workspace, as Node.
func (s *Service) remoteFileBinary(w http.ResponseWriter, r *http.Request, ws *workspace, host, filePath string) error {
	if s.RemoteCall == nil || ws.Path() == "" || strings.HasSuffix(filePath, "/") || os.Getenv("ALMA_NODE_REMOTE_FILES") == "1" {
		return httpx.DeferBecause("remote workspace file")
	}
	remotePath := path.Join(ws.Path(), filePath)
	if !posixWithin(ws.Path(), remotePath) {
		httpx.Error(w, r, 403, "Access denied")
		return nil
	}
	raw, err := s.RemoteCall(r.Context(), host, "readFile", map[string]any{"path": remotePath}, 60*time.Second)
	if err != nil {
		var de *remotehosts.DaemonError
		switch {
		case r.Context().Err() != nil:
		case errors.As(err, &de) && de.Code == "ENOENT":
			httpx.Error(w, r, 404, "File not found")
		case errors.As(err, &de) && de.Code == "EISDIR":
			httpx.Error(w, r, 400, "Path is a directory")
		default:
			httpx.Error(w, r, 500, "Failed to get file content: "+err.Error())
		}
		return nil
	}
	var file struct {
		B64 *string `json:"b64"`
	}
	if json.Unmarshal(raw, &file) != nil || file.B64 == nil {
		return httpx.DeferBecause("remote read shape")
	}
	data, err := base64.StdEncoding.DecodeString(*file.B64)
	if err != nil {
		return httpx.DeferBecause("remote read shape")
	}
	return serveContent(w, r, bytes.NewReader(data), int64(len(data)), time.Time{}, filePath)
}

// serveBytes is Node's serveFileBytes after a 404 check for a missing file;
// namePath picks the MIME type.
func serveBytes(w http.ResponseWriter, r *http.Request, full, filePath string) error {
	st, err := os.Stat(full)
	if isNotExist(err) {
		httpx.Error(w, r, 404, "File not found")
		return nil
	}
	if err == nil && st.IsDir() {
		httpx.Error(w, r, 400, "Path is a directory")
		return nil
	}
	if err != nil || !st.Mode().IsRegular() {
		return errDefer
	}
	f, err := os.Open(full)
	if err != nil {
		return errDefer
	}
	defer f.Close()
	return serveContent(w, r, f, st.Size(), st.ModTime(), filePath)
}

// serveContent is the body of serveFileBytes: the whole file or one
// satisfiable Range of it, typed by filePath. mod is when the file was last
// written (zero: not known, and then nothing is said about it).
func serveContent(w http.ResponseWriter, r *http.Request, f io.ReadSeeker, size int64, mod time.Time, filePath string) error {
	ct := mimeTypes[strings.ToLower(extname(filePath))]
	if ct == "" {
		ct = "application/octet-stream"
	}
	h := w.Header()
	if notModified(r, size, mod) {
		httpx.Common(h)
		setValidators(h, size, mod)
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	rangeHdr := r.Header.Values("Range")
	if len(rangeHdr) > 1 {
		return errDefer
	}
	if len(rangeHdr) == 1 && rangeHdr[0] != "" && rangeStands(r, size, mod) {
		m := rangeRe.FindStringSubmatch(rangeHdr[0])
		if m == nil {
			return errDefer
		}
		start, _ := strconv.ParseInt(m[1], 10, 64)
		end := size - 1
		if m[2] != "" {
			end, _ = strconv.ParseInt(m[2], 10, 64)
		}
		if start > end || end >= size {
			return errDefer
		}
		httpx.Common(h)
		setValidators(h, size, mod)
		h.Set("Accept-Ranges", "bytes")
		h.Set("Content-Range", "bytes "+strconv.FormatInt(start, 10)+"-"+strconv.FormatInt(end, 10)+"/"+strconv.FormatInt(size, 10))
		h.Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		h.Set("Content-Type", ct)
		w.WriteHeader(http.StatusPartialContent)
		if r.Method != http.MethodHead {
			if _, err := f.Seek(start, io.SeekStart); err == nil {
				io.CopyN(w, f, end-start+1) //nolint:errcheck
			}
		}
		return nil
	}
	httpx.Common(h)
	setValidators(h, size, mod)
	h.Set("Accept-Ranges", "bytes")
	h.Set("Content-Type", ct)
	h.Set("Content-Length", strconv.FormatInt(size, 10))
	if dl := r.URL.Query().Get("download"); dl == "1" || dl == "true" {
		h.Set("Content-Disposition", attachmentDisposition(filePath))
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		io.CopyN(w, f, size) //nolint:errcheck
	}
	return nil
}

// attachmentDisposition builds an RFC 6266 / RFC 5987 Content-Disposition
// header for downloading filePath in a browser, preserving non-ASCII names.
func attachmentDisposition(filePath string) string {
	name := strings.ReplaceAll(filePath, `\`, "/")
	name = strings.TrimRight(name, "/")
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." {
		name = "download"
	}
	var ascii strings.Builder
	for _, r := range name {
		switch {
		case r == '"' || r == '\\':
			ascii.WriteByte('_')
		case r >= 0x20 && r <= 0x7e:
			ascii.WriteRune(r)
		default:
			ascii.WriteByte('_')
		}
	}
	fallback := ascii.String()
	if strings.Trim(fallback, "._ ") == "" {
		fallback = "download"
	}
	encoded := strings.ReplaceAll(url.PathEscape(name), "+", "%20")
	return `attachment; filename="` + fallback + `"; filename*=UTF-8''` + encoded
}

// ---- writes ---------------------------------------------------------------

// remoteSaveFile is writeTextFile for a remote workspace (G383): the host
// daemon's writeFile with mkdirp. An absolute path stays absolute and must
// be inside the root, as Node. A relative root would be resolved against
// Node's own cwd there, so it stays Node's.
func (s *Service) remoteSaveFile(w http.ResponseWriter, r *http.Request, ws *workspace, host, filePath, content string) error {
	if !s.remoteWritable(ws) {
		return httpx.DeferBecause("remote workspace file")
	}
	remotePath, inside := remoteResolve(ws.Path(), filePath)
	if !inside {
		httpx.Error(w, r, 403, "Access denied")
		return nil
	}
	params := map[string]any{"path": remotePath, "b64": base64.StdEncoding.EncodeToString([]byte(content)), "mkdirp": true}
	if _, err := s.RemoteCall(r.Context(), host, "writeFile", params, 60*time.Second); err != nil {
		if r.Context().Err() == nil {
			httpx.Error(w, r, 500, "Failed to save file: "+err.Error())
		}
		return nil
	}
	httpx.JSON(w, r, 200, obj("success", true, "bytes", len(content)))
	return nil
}

// remoteWritable: Go answers a remote workspace's file operation when it
// can reach the host daemon and the root is absolute (a relative root is
// resolved against Node's own cwd there).
func (s *Service) remoteWritable(ws *workspace) bool {
	return s.RemoteCall != nil && path.IsAbs(ws.Path()) && os.Getenv("ALMA_NODE_REMOTE_FILES") != "1"
}

// remoteResolve is writeTextFile/touchFile's remote path: path.posix.resolve
// of the root and p, where an absolute p stays absolute; it must be the
// root or inside it.
func remoteResolve(root, p string) (string, bool) {
	root = path.Clean(root)
	full := path.Join(root, p)
	if path.IsAbs(p) {
		full = path.Clean(p)
	}
	return full, full == root || root == "/" || strings.HasPrefix(full, root+"/")
}

// remoteEntry is resolveWorkspaceEntry for a remote workspace: rel joined
// under the root (an absolute rel is folded in), POSIX rules, and the root
// itself only when allowRoot.
func remoteEntry(root, rel string, allowRoot bool) (string, bool) {
	if rel == "" || strings.ContainsRune(rel, 0) {
		return "", false
	}
	root = path.Clean(root)
	full := path.Join(root, rel)
	if !posixWithin(root, full) || (!allowRoot && full == root) {
		return "", false
	}
	return full, true
}

// remoteStatus is a daemon error code a Node route answers with its own
// status and message.
type remoteStatus struct {
	code int
	msg  string
}

// remoteFail answers a failed daemon call as the Node route catch does: a
// code it names (ENOENT, EEXIST) has its own status, anything else is 500.
func remoteFail(w http.ResponseWriter, r *http.Request, err error, prefix string, codes map[string]remoteStatus) error {
	if r.Context().Err() != nil {
		return nil
	}
	var de *remotehosts.DaemonError
	if errors.As(err, &de) {
		if c, ok := codes[de.Code]; ok {
			httpx.Error(w, r, c.code, c.msg)
			return nil
		}
	}
	httpx.Error(w, r, 500, prefix+err.Error())
	return nil
}

// remoteTouch is touchFile for a remote workspace (G384): one exclusive
// create through the daemon; created unless it says created false.
func (s *Service) remoteTouch(w http.ResponseWriter, r *http.Request, ws *workspace, host, filePath string) error {
	if !s.remoteWritable(ws) {
		return httpx.DeferBecause("remote workspace file")
	}
	remotePath, inside := remoteResolve(ws.Path(), filePath)
	if !inside {
		httpx.Error(w, r, 403, "Access denied")
		return nil
	}
	out, err := s.RemoteCall(r.Context(), host, "writeFile", map[string]any{"path": remotePath, "b64": "", "mkdirp": true, "exclusive": true}, 60*time.Second)
	if err != nil {
		return remoteFail(w, r, err, "Failed to create file: ", nil)
	}
	var res map[string]any
	_ = json.Unmarshal(out, &res)
	httpx.JSON(w, r, 200, obj("created", res["created"] != false))
	return nil
}

// remoteMkdir is createWorkspaceDirectory's remote branch (G384).
func (s *Service) remoteMkdir(w http.ResponseWriter, r *http.Request, ws *workspace, host, dirPath string) error {
	if !s.remoteWritable(ws) {
		return httpx.DeferBecause("remote workspace file")
	}
	full, ok := remoteEntry(ws.Path(), dirPath, true)
	if !ok {
		httpx.Error(w, r, 403, "Access denied: path traversal detected")
		return nil
	}
	if _, err := s.RemoteCall(r.Context(), host, "mkdir", map[string]any{"path": full, "recursive": true}, 60*time.Second); err != nil {
		return remoteFail(w, r, err, "Failed to create directory: ", map[string]remoteStatus{"EEXIST": {409, "Directory already exists"}})
	}
	httpx.JSON(w, r, 200, obj("success", true, "path", dirPath))
	return nil
}

// remoteRename is renameWorkspaceFile's remote branch (G384): newName is
// joined to the old entry's folder and must stay in it and in the root.
func (s *Service) remoteRename(w http.ResponseWriter, r *http.Request, ws *workspace, host, oldPath, newName string) error {
	if !s.remoteWritable(ws) {
		return httpx.DeferBecause("remote workspace file")
	}
	root := path.Clean(ws.Path())
	oldFull, ok := remoteEntry(root, oldPath, false)
	newFull := ""
	if ok && !strings.ContainsRune(newName, 0) {
		newFull = path.Join(path.Dir(oldFull), newName)
		if !posixWithin(path.Dir(oldFull), newFull) {
			newFull = ""
		}
	}
	if !ok || newFull == "" || !posixWithin(root, newFull) || newFull == root {
		httpx.Error(w, r, 403, "Access denied: path traversal detected")
		return nil
	}
	if _, err := s.RemoteCall(r.Context(), host, "rename", map[string]any{"from": oldFull, "to": newFull}, 60*time.Second); err != nil {
		return remoteFail(w, r, err, "Failed to rename file: ", map[string]remoteStatus{"ENOENT": {404, "File not found"}})
	}
	rel := strings.TrimPrefix(strings.TrimPrefix(newFull, root), "/")
	httpx.JSON(w, r, 200, obj("success", true, "newPath", rel))
	return nil
}

// remoteCopyMove is copyWorkspaceFile/moveWorkspaceFile's remote branch
// (G384): a move is the daemon's rename; a copy reads the file and writes
// it at the destination, and a folder is refused as Node refuses it.
func (s *Service) remoteCopyMove(w http.ResponseWriter, r *http.Request, ws *workspace, host, src, dst string, move bool) error {
	if !s.remoteWritable(ws) {
		return httpx.DeferBecause("remote workspace file")
	}
	srcFull, ok1 := remoteEntry(ws.Path(), src, false)
	dstFull, ok2 := remoteEntry(ws.Path(), dst, false)
	if !ok1 || !ok2 {
		httpx.Error(w, r, 403, "Access denied: path traversal detected")
		return nil
	}
	codes := map[string]remoteStatus{"ENOENT": {404, "Source file not found"}}
	ctx := r.Context()
	if move {
		if _, err := s.RemoteCall(ctx, host, "rename", map[string]any{"from": srcFull, "to": dstFull}, 60*time.Second); err != nil {
			return remoteFail(w, r, err, "Failed to move file: ", codes)
		}
		httpx.JSON(w, r, 200, obj("success", true, "destinationPath", dst))
		return nil
	}
	out, err := s.RemoteCall(ctx, host, "stat", map[string]any{"path": srcFull}, 60*time.Second)
	if err != nil {
		return remoteFail(w, r, err, "Failed to copy file: ", codes)
	}
	var st struct {
		Type any `json:"type"`
	}
	if json.Unmarshal(out, &st) != nil {
		return httpx.DeferBecause("remote stat shape")
	}
	if st.Type == "directory" {
		httpx.Error(w, r, 400, "Copying directories is not supported on remote workspaces yet")
		return nil
	}
	out, err = s.RemoteCall(ctx, host, "readFile", map[string]any{"path": srcFull}, 60*time.Second)
	if err != nil {
		return remoteFail(w, r, err, "Failed to copy file: ", codes)
	}
	var file struct {
		B64 *string `json:"b64"`
	}
	if json.Unmarshal(out, &file) != nil || file.B64 == nil {
		return httpx.DeferBecause("remote read shape")
	}
	if _, err := s.RemoteCall(ctx, host, "writeFile", map[string]any{"path": dstFull, "b64": *file.B64, "mkdirp": true}, 60*time.Second); err != nil {
		return remoteFail(w, r, err, "Failed to copy file: ", codes)
	}
	httpx.JSON(w, r, 200, obj("success", true, "destinationPath", dst))
	return nil
}

// remoteDelete is deleteWorkspaceFile's remote branch (G384).
func (s *Service) remoteDelete(w http.ResponseWriter, r *http.Request, ws *workspace, host, filePath string) error {
	if !s.remoteWritable(ws) {
		return httpx.DeferBecause("remote workspace file")
	}
	full, ok := remoteEntry(ws.Path(), filePath, false)
	if !ok {
		httpx.Error(w, r, 403, "Access denied: path traversal detected")
		return nil
	}
	if _, err := s.RemoteCall(r.Context(), host, "rm", map[string]any{"path": full, "recursive": true}, 60*time.Second); err != nil {
		return remoteFail(w, r, err, "Failed to delete file: ", map[string]remoteStatus{"ENOENT": {404, "File not found"}})
	}
	httpx.JSON(w, r, 200, obj("success", true))
	return nil
}

// strField reads a body field the handler passes to path functions: absent
// or falsy values report present=false; a truthy non-string defers.
func strField(b *jsonx.Object, k string) (s string, truthy bool, ok bool) {
	v := b.Val(k)
	if !jsonx.Truthy(v) {
		return "", false, true
	}
	str, isStr := v.(string)
	if !isStr {
		return "", true, false
	}
	return str, true, true
}

func (s *Service) saveFile(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	b, ok := body(r, raw, over)
	if !ok {
		return errDefer
	}
	filePath := router.Param(r, "filePath")
	if filePath == "" {
		httpx.Error(w, r, 400, "File path is required")
		return nil
	}
	content, isStr := b.Val("content").(string)
	if !isStr {
		httpx.Error(w, r, 400, "content must be a string")
		return nil
	}
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return err
	}
	if strings.Contains(filePath, "%") {
		// decodeURIComponent of the already-decoded path: left to Node.
		return errDefer
	}
	if host := ws.RemoteHostID(); host != "" {
		return s.remoteSaveFile(w, r, ws, host, filePath, content)
	}
	full, inside, unsure := containedPath(ws.Path(), filePath, true, followAll)
	if unsure {
		return errDefer
	}
	if !inside {
		httpx.Error(w, r, 403, "Access denied")
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
		httpx.Error(w, r, 500, "Failed to save file: "+nodeErr(err, "mkdir", filepath.Dir(full)))
		return nil
	}
	if err := os.WriteFile(full, []byte(content), 0o666); err != nil {
		httpx.Error(w, r, 500, "Failed to save file: "+nodeErr(err, "open", full))
		return nil
	}
	InvalidateTreeCache(ws.Path())
	httpx.JSON(w, r, 200, obj("success", true, "bytes", len(content)))
	return nil
}

func (s *Service) touch(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	b, ok := body(r, raw, over)
	if !ok {
		return errDefer
	}
	filePath, truthy, ok := strField(b, "filePath")
	if !truthy {
		httpx.Error(w, r, 400, "File path is required")
		return nil
	}
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return err
	}
	if !ok {
		return errDefer
	}
	if host := ws.RemoteHostID(); host != "" {
		return s.remoteTouch(w, r, ws, host, filePath)
	}
	full, inside, unsure := containedPath(ws.Path(), filePath, true, followAll)
	if unsure {
		return errDefer
	}
	if !inside {
		httpx.Error(w, r, 403, "Access denied")
		return nil
	}
	if _, err := os.Stat(full); err == nil {
		httpx.JSON(w, r, 200, obj("created", false))
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
		httpx.Error(w, r, 500, "Failed to create file: "+nodeErr(err, "mkdir", filepath.Dir(full)))
		return nil
	}
	f, err := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		if isExist(err) {
			httpx.JSON(w, r, 200, obj("created", false))
			return nil
		}
		httpx.Error(w, r, 500, "Failed to create file: "+nodeErr(err, "open", full))
		return nil
	}
	f.Close()
	InvalidateTreeCache(ws.Path())
	httpx.JSON(w, r, 200, obj("created", true))
	return nil
}

func (s *Service) mkdir(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	b, ok := body(r, raw, over)
	if !ok {
		return errDefer
	}
	dirPath, truthy, ok := strField(b, "dirPath")
	if !truthy {
		httpx.Error(w, r, 400, "Directory path is required")
		return nil
	}
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return err
	}
	if !ok {
		return errDefer
	}
	if host := ws.RemoteHostID(); host != "" {
		return s.remoteMkdir(w, r, ws, host, dirPath)
	}
	full, inside, unsure := containedPath(ws.Path(), dirPath, false, followAll)
	if unsure {
		return errDefer
	}
	if !inside {
		httpx.Error(w, r, 403, "Access denied: path traversal detected")
		return nil
	}
	if st, err := os.Stat(full); err == nil && !st.IsDir() {
		httpx.Error(w, r, 409, "Directory already exists")
		return nil
	}
	if err := os.MkdirAll(full, 0o777); err != nil {
		if isExist(err) {
			httpx.Error(w, r, 409, "Directory already exists")
			return nil
		}
		httpx.Error(w, r, 500, "Failed to create directory: "+nodeErr(err, "mkdir", full))
		return nil
	}
	InvalidateTreeCache(ws.Path())
	httpx.JSON(w, r, 200, obj("success", true, "path", dirPath))
	return nil
}

func (s *Service) rename(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	b, ok := body(r, raw, over)
	if !ok {
		return errDefer
	}
	oldPath, t1, ok1 := strField(b, "oldPath")
	newName, t2, ok2 := strField(b, "newName")
	if !t1 || !t2 {
		httpx.Error(w, r, 400, "Old path and new name are required")
		return nil
	}
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return err
	}
	if !ok1 || !ok2 {
		return errDefer
	}
	if host := ws.RemoteHostID(); host != "" {
		return s.remoteRename(w, r, ws, host, oldPath, newName)
	}
	root := ws.Path()
	oldFull, in1, u1 := containedPath(root, oldPath, false, leafAsIs)
	if u1 {
		return errDefer
	}
	// newName is joined to the old entry's directory, as Node does, and
	// must stay in it (joinWithin(dirname(old), newName)).
	newJoined := filepath.Join(filepath.Dir(oldFull), newName)
	if !within(filepath.Dir(oldFull), newJoined) {
		httpx.Error(w, r, 403, "Access denied: path traversal detected")
		return nil
	}
	newRel, err := filepath.Rel(mustAbs(root), newJoined)
	if err != nil {
		return errDefer
	}
	// A rename replaces the entry at the destination (a link is replaced,
	// not followed), so only its parent is resolved.
	newFull, in2, u2 := containedPath(root, newRel, false, leafAsIs)
	if u2 {
		return errDefer
	}
	if !in1 || !in2 || isRoot(root, oldFull) || isRoot(root, newFull) {
		httpx.Error(w, r, 403, "Access denied: path traversal detected")
		return nil
	}
	if err := os.Rename(oldFull, newFull); err != nil {
		if isNotExist(err) {
			httpx.Error(w, r, 404, "File not found")
			return nil
		}
		httpx.Error(w, r, 500, "Failed to rename file: "+nodeErr(err, "rename", oldFull, newFull))
		return nil
	}
	rel, err := filepath.Rel(root, newFull)
	if err != nil {
		rel = newFull
	}
	InvalidateTreeCache(root)
	httpx.JSON(w, r, 200, obj("success", true, "newPath", rel))
	return nil
}

func mustAbs(p string) string {
	a, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return a
}

func (s *Service) copyOrMove(move bool) router.Handler {
	return func(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
		db := s.db()
		if db == nil {
			return errDefer
		}
		b, ok := body(r, raw, over)
		if !ok {
			return errDefer
		}
		src, t1, ok1 := strField(b, "sourcePath")
		dst, t2, ok2 := strField(b, "destinationPath")
		if !t1 || !t2 {
			httpx.Error(w, r, 400, "Source and destination paths are required")
			return nil
		}
		ws, err := s.lookup(w, r, db)
		if err != nil || ws == nil {
			return err
		}
		if !ok1 || !ok2 {
			return errDefer
		}
		if host := ws.RemoteHostID(); host != "" {
			return s.remoteCopyMove(w, r, ws, host, src, dst, move)
		}
		root := ws.Path()
		srcMode, dstMode := followAll, followAll
		if move {
			srcMode, dstMode = leafAsIs, leafAsIs
		}
		srcFull, in1, u1 := containedPath(root, src, false, srcMode)
		dstFull, in2, u2 := containedPath(root, dst, false, dstMode)
		if u1 || u2 {
			return errDefer
		}
		if !in1 || !in2 || isRoot(root, srcFull) || isRoot(root, dstFull) {
			httpx.Error(w, r, 403, "Access denied: path traversal detected")
			return nil
		}
		prefix, notFound := "Failed to copy file: ", "Source file not found"
		if move {
			prefix = "Failed to move file: "
			if err := os.Rename(srcFull, dstFull); err != nil {
				if isNotExist(err) {
					httpx.Error(w, r, 404, notFound)
					return nil
				}
				httpx.Error(w, r, 500, prefix+nodeErr(err, "rename", srcFull, dstFull))
				return nil
			}
			InvalidateTreeCache(root)
			httpx.JSON(w, r, 200, obj("success", true, "destinationPath", dst))
			return nil
		}
		st, err := os.Stat(srcFull)
		if isNotExist(err) {
			httpx.Error(w, r, 404, notFound)
			return nil
		}
		if err != nil {
			return errDefer
		}
		if st.IsDir() {
			if err := checkTreeCopy(srcFull, dstFull); err != nil {
				return errDefer
			}
			if err := copyTree(srcFull, dstFull); err != nil {
				if isNotExist(err) {
					httpx.Error(w, r, 404, notFound)
					return nil
				}
				httpx.Error(w, r, 500, prefix+err.Error())
				return nil
			}
		} else {
			if !st.Mode().IsRegular() {
				return errDefer
			}
			if dst, err := os.Stat(dstFull); err == nil && dst.IsDir() {
				return errDefer
			}
			if err := copyFile(srcFull, dstFull, st.Mode().Perm()); err != nil {
				if isNotExist(err) {
					httpx.Error(w, r, 404, notFound)
					return nil
				}
				httpx.Error(w, r, 500, prefix+nodeErr(err, "copyfile", srcFull, dstFull))
				return nil
			}
		}
		InvalidateTreeCache(root)
		httpx.JSON(w, r, 200, obj("success", true, "destinationPath", dst))
		return nil
	}
}

func copyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chmod(dst, perm)
}

var errUnsupportedCopy = errors.New("unsupported copy")

// checkTreeCopy refuses (so Node answers) what fs.cp handles in ways this
// port does not reproduce: a destination inside the source, symlinks and
// special files in the source, and destination entries of another kind.
func checkTreeCopy(src, dst string) error {
	if within(src, dst) {
		return errUnsupportedCopy
	}
	if fi, err := os.Lstat(src); err != nil || fi.Mode()&fs.ModeSymlink != 0 {
		return errUnsupportedCopy
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		t := d.Type()
		if !t.IsDir() && !t.IsRegular() {
			return errUnsupportedCopy
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		fi, err := os.Lstat(target)
		if err == nil {
			if fi.Mode()&fs.ModeSymlink != 0 || fi.IsDir() != t.IsDir() || (!fi.IsDir() && !fi.Mode().IsRegular()) {
				return errUnsupportedCopy
			}
		} else if !isNotExist(err) {
			return errUnsupportedCopy
		}
		return nil
	})
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			if err := os.Mkdir(target, info.Mode().Perm()); err != nil && !isExist(err) {
				return errors.New(nodeErr(err, "mkdir", target))
			}
			return nil
		}
		if err := copyFile(p, target, info.Mode().Perm()); err != nil {
			return errors.New(nodeErr(err, "copyfile", p, target))
		}
		return nil
	})
}

func (s *Service) deleteFile(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	filePath := router.Param(r, "filePath")
	if filePath == "" {
		httpx.Error(w, r, 400, "File path is required")
		return nil
	}
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return err
	}
	if host := ws.RemoteHostID(); host != "" {
		return s.remoteDelete(w, r, ws, host, filePath)
	}
	root := ws.Path()
	full, inside, unsure := containedPath(root, filePath, false, leafAsIs)
	if unsure {
		return errDefer
	}
	if !inside || isRoot(root, full) {
		httpx.Error(w, r, 403, "Access denied: path traversal detected")
		return nil
	}
	li, err := os.Lstat(full)
	if isNotExist(err) {
		httpx.Error(w, r, 404, "File not found")
		return nil
	}
	if err != nil || li.Mode()&fs.ModeSymlink != 0 {
		return errDefer
	}
	if li.IsDir() {
		err = os.RemoveAll(full)
		if err != nil {
			httpx.Error(w, r, 500, "Failed to delete file: "+nodeErr(err, "rm", full))
			return nil
		}
	} else if err := os.Remove(full); err != nil {
		if isNotExist(err) {
			httpx.Error(w, r, 404, "File not found")
			return nil
		}
		httpx.Error(w, r, 500, "Failed to delete file: "+nodeErr(err, "unlink", full))
		return nil
	}
	InvalidateTreeCache(root)
	httpx.JSON(w, r, 200, obj("success", true))
	return nil
}
