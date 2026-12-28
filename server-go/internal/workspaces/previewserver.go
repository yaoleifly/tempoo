package workspaces

// B73: POST preview/start, POST preview/stop, GET preview/status and the
// /ws/preview/:workspaceId status socket (PreviewServerManager in
// electron/previewServerManager.ts and its routes). Go owns every preview
// server now: the processes it spawns (the workspace's dev script under
// the bundled bun, or a remote workspace's dev server over an ssh port
// forward) and the built-in static file server, so status and stop answer
// for each one and Node starts none. A start defers only before anything
// changed: a body express.json() would inflate or reject, a folder whose
// project type Go cannot tell (a file name that is not UTF-8), or no
// answer from Node about the bundled bun.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/originguard"
	"github.com/yetone/alma/server-go/internal/remotehosts"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/wshub"
)

const (
	previewStartTimeout   = 60 * time.Second
	previewInstallTimeout = 120 * time.Second
	previewLogLimit       = 100_000
)

// previewInfo is a PreviewServerInfo. lastError and logOutput join the
// object in the order they were first set; a logOutput set to undefined
// keeps its place and drops out of the JSON.
type previewInfo struct {
	workspaceID, workspacePath string
	port                       int
	url, projectType, command  string
	pid                        int // 0: null
	status                     string
	lastError                  string
	logOutput                  *string
	late                       []string
}

func (i *previewInfo) addKey(k string) {
	for _, have := range i.late {
		if have == k {
			return
		}
	}
	i.late = append(i.late, k)
}

func (i *previewInfo) fail(msg string) {
	i.status = "error"
	i.lastError = msg
	i.addKey("lastError")
}

func (i *previewInfo) setLog(s *string) {
	i.logOutput = s
	i.addKey("logOutput")
}

func (i *previewInfo) appendLog(chunk string) {
	cur := ""
	if i.logOutput != nil {
		cur = *i.logOutput
	}
	s := appendPreviewLog(cur, chunk, previewLogLimit)
	i.setLog(&s)
}

func (i *previewInfo) object(o *jsonx.Object) *jsonx.Object {
	o.Set("workspaceId", i.workspaceID)
	o.Set("workspacePath", i.workspacePath)
	o.Set("port", float64(i.port))
	o.Set("url", i.url)
	o.Set("projectType", i.projectType)
	o.Set("command", i.command)
	if i.pid == 0 {
		o.Set("pid", nil)
	} else {
		o.Set("pid", float64(i.pid))
	}
	o.Set("status", i.status)
	for _, k := range i.late {
		switch k {
		case "lastError":
			o.Set("lastError", i.lastError)
		case "logOutput":
			if i.logOutput != nil {
				o.Set("logOutput", *i.logOutput)
			}
		}
	}
	return o
}

// appendPreviewLog is appendPreviewLog() in electron/previewLog.ts, in
// UTF-16 units as JS counts them.
func appendPreviewLog(existing, chunk string, limit int) string {
	combined := existing + chunk
	if len(combined) <= limit { // bytes >= UTF-16 units
		return combined
	}
	u := utf16.Encode([]rune(combined))
	if len(u) <= limit {
		return combined
	}
	return "[older preview output truncated]\n" + string(utf16.Decode(u[len(u)-(limit-33):]))
}

// jsSliceTail is s.slice(-n) in UTF-16 units.
func jsSliceTail(s string, n int) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s
	}
	return string(utf16.Decode(u[len(u)-n:]))
}

var ansiRE = lazyre.New("\x1B(?:[@-Z\\\\-_]|\\[[0-?]*[ -/]*[@-~])")

func stripAnsi(s string) string { return ansiRE.ReplaceAllString(s, "") }

type previewInstance struct {
	info   *previewInfo
	cmd    *exec.Cmd
	stdin  *os.File      // a local server's stdin pipe, open while it runs
	exited chan struct{} // closed once its exit was handled
	srv    *http.Server
	ready  bool
}

// previewManager is the PreviewServerManager singleton: the servers by
// workspace and the status sockets that follow each one.
type previewManager struct {
	mu      sync.Mutex
	servers map[string]*previewInstance
	subs    map[string]map[*wshub.Client]bool
}

var previews = &previewManager{servers: map[string]*previewInstance{}, subs: map[string]map[*wshub.Client]bool{}}

// notify is notifyCallbacks(info): each /ws/preview socket of that
// workspace gets {type:'preview_status', ...info}. Called with mu held.
func (pm *previewManager) notify(i *previewInfo) {
	subs := pm.subs[i.workspaceID]
	if len(subs) == 0 {
		return
	}
	o := jsonx.NewObject()
	o.Set("type", "preview_status")
	msg := []byte(jsonx.MarshalString(i.object(o)))
	for c := range subs {
		c.Send(msg)
	}
}

func (pm *previewManager) snapshot(i *previewInfo) *jsonx.Object {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	return i.object(jsonx.NewObject())
}

func (pm *previewManager) has(id string) bool {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	return pm.servers[id] != nil
}

// drop is servers.delete(id) for this instance (a newer one stays).
func (pm *previewManager) drop(id string, inst *previewInstance) {
	if pm.servers[id] == inst {
		delete(pm.servers, id)
	}
}

// --- ports ---

func portFree(network, host string, port int) bool {
	ln, err := net.Listen(network, net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return false
	}
	ln.Close()
	return true
}

// findAvailablePort is findAvailablePort(start): free on 127.0.0.1, ::1
// (a host without IPv6 fails this, as Node's listen error does) and
// 0.0.0.0, within a hundred ports.
func findAvailablePort(start int) (int, error) {
	for p := start; p < start+100; p++ {
		if portFree("tcp4", "127.0.0.1", p) && portFree("tcp6", "::1", p) && portFree("tcp4", "0.0.0.0", p) {
			return p, nil
		}
	}
	return 0, errors.New("No available port found")
}

// decodeURIComponent is JS's: every %XX must be hex and the bytes UTF-8.
func decodeURIComponent(s string) (string, bool) {
	if !strings.Contains(s, "%") {
		return s, true
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			b.WriteByte(s[i])
			continue
		}
		if i+2 >= len(s) {
			return "", false
		}
		v, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
		if err != nil {
			return "", false
		}
		b.WriteByte(byte(v))
		i += 2
	}
	out := b.String()
	return out, utf8.ValidString(out)
}

func encodeURIComponent(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

// entryURL is `http://localhost:${port}/${entry.split('/').map(encodeURIComponent).join('/')}`.
func entryURL(port int, entry string) string {
	parts := strings.Split(entry, "/")
	for i, p := range parts {
		parts[i] = encodeURIComponent(p)
	}
	return "http://localhost:" + strconv.Itoa(port) + "/" + strings.Join(parts, "/")
}

// entryArg is the body's entryFile: truthy, and the string a truthy
// non-string would have to be (entryFile.split is not a function).
type entryArg struct {
	v any
}

func (e entryArg) truthy() bool { return jsonx.Truthy(e.v) }

func (e entryArg) str() (string, error) {
	if !e.truthy() {
		return "", nil
	}
	s, ok := e.v.(string)
	if !ok {
		return "", errors.New("entryFile.split is not a function")
	}
	return s, nil
}

// --- the built-in static server ---

const antiScrollScript = `<script>
(function(){
    var keys={ArrowUp:1,ArrowDown:1,ArrowLeft:1,ArrowRight:1,' ':1};
    window.addEventListener('keydown',function(e){
        if(keys[e.key]&&!e.ctrlKey&&!e.metaKey&&!e.altKey){
            var t=e.target;
            if(t.tagName!=='INPUT'&&t.tagName!=='TEXTAREA'&&!t.isContentEditable){
                e.preventDefault();
            }
        }
    },{capture:true});
})();
</script>`

var bodyTagRE = lazyre.New(`<body([^>]*)>`)

func injectAntiScrollScript(html string) string {
	if strings.Contains(html, "</head>") {
		return strings.Replace(html, "</head>", antiScrollScript+"</head>", 1)
	}
	if strings.Contains(html, "<body") {
		m := bodyTagRE.FindStringSubmatchIndex(html)
		if m == nil {
			return html
		}
		return html[:m[0]] + "<body" + html[m[2]:m[3]] + ">" + antiScrollScript + html[m[1]:]
	}
	return antiScrollScript + html
}

var previewMime = map[string]string{
	".html": "text/html", ".htm": "text/html", ".css": "text/css", ".js": "text/javascript", ".mjs": "text/javascript",
	".json": "application/json", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".svg": "image/svg+xml", ".ico": "image/x-icon", ".webp": "image/webp", ".woff": "font/woff", ".woff2": "font/woff2",
	".ttf": "font/ttf", ".eot": "application/vnd.ms-fontobject", ".otf": "font/otf", ".mp4": "video/mp4", ".webm": "video/webm",
	".mp3": "audio/mpeg", ".wav": "audio/wav", ".pdf": "application/pdf", ".txt": "text/plain", ".xml": "application/xml",
	".wasm": "application/wasm",
}

// jsExtname is path.extname: from the basename's last dot, unless that dot
// leads the name (".htaccess" has none).
func jsExtname(p string) string {
	base := p
	if i := strings.LastIndexAny(p, previewSeps()); i >= 0 {
		base = p[i+1:]
	}
	i := strings.LastIndexByte(base, '.')
	if i <= 0 {
		return ""
	}
	return base[i:]
}

func previewSeps() string {
	if runtime.GOOS == "windows" {
		return `/\`
	}
	return "/"
}

// staticHandler is the request handler of startBuiltInStaticServer.
func staticHandler(root, entry string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		bare := func(code int, body string) {
			h["Content-Type"] = nil // writeHead(code) names none
			w.WriteHeader(code)
			if body != "" {
				_, _ = w.Write([]byte(body))
			}
		}
		text := func(code int, body string) {
			h.Set("Content-Type", "text/plain")
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		}
		html := func(ct, page string) {
			h.Set("Content-Type", ct)
			h.Set("Cache-Control", "no-cache")
			w.WriteHeader(200)
			_, _ = w.Write([]byte(injectAntiScrollScript(page)))
		}
		ok, cors := originguard.Preview(r)
		if !ok {
			bare(403, "Forbidden")
			return
		}
		h.Set("Vary", "Origin")
		if cors != "" {
			h.Set("Access-Control-Allow-Origin", cors)
			h.Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "*")
		}
		if r.Method == http.MethodOptions {
			bare(204, "")
			return
		}
		u := r.RequestURI
		if u == "" {
			u = "/"
		}
		if i := strings.IndexByte(u, '?'); i >= 0 {
			u = u[:i]
		}
		u, ok = decodeURIComponent(u)
		if !ok {
			bare(400, "Bad Request")
			return
		}
		if u == "/" {
			if entry != "" {
				u = "/" + entry
			} else {
				u = "/index.html"
			}
		}
		file, dirLike, inside := previewJoin(root, u)
		if !inside {
			bare(403, "Forbidden")
			return
		}
		if strings.ContainsRune(file, 0) { // fs.stat throws: the catch-all
			text(500, "Internal Server Error")
			return
		}
		data, err := previewRead(root, file)
		if errors.Is(err, errPreviewOutside) {
			bare(403, "Forbidden")
			return
		}
		if dirLike || errors.Is(err, errPreviewNoFile) {
			fallback := entry
			if fallback == "" {
				fallback = "index.html"
			}
			data, err := previewRead(root, filepath.Join(root, filepath.FromSlash(fallback)))
			switch {
			case errors.Is(err, errPreviewOutside):
				bare(403, "Forbidden")
			case err != nil:
				text(404, "Not Found")
			default:
				html("text/html; charset=utf-8", jsonx.DecodeUTF8(data))
			}
			return
		}
		ext := strings.ToLower(jsExtname(file))
		ct, known := previewMime[ext]
		if !known {
			ct = "application/octet-stream"
		}
		if err != nil {
			text(500, "Internal Server Error")
			return
		}
		if ext == ".html" || ext == ".htm" {
			html(ct, jsonx.DecodeUTF8(data))
			return
		}
		h.Set("Content-Type", ct)
		h.Set("Cache-Control", "no-cache")
		w.WriteHeader(200)
		_, _ = w.Write(data)
	})
}

var (
	errPreviewOutside = errors.New("outside the previewed folder")
	errPreviewNoFile  = errors.New("no such file")
)

// previewRead reads file, a path under root. A link in the folder is
// followed as long as what it leads to is in the folder too (pnpm's
// node_modules); one that leads out is errPreviewOutside, whether or not
// anything is there. The file is opened through an os.Root, so a link put in
// place after the look is not followed out either.
func previewRead(root, file string) ([]byte, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, errPreviewNoFile
	}
	real, err := realish(file)
	if err != nil {
		// A drive EvalSymlinks cannot read (Windows): the path as it is,
		// which os.Root checks on its own.
		realRoot, real = filepath.Clean(root), filepath.Clean(file)
	}
	if !within(realRoot, real) {
		return nil, errPreviewOutside
	}
	rel, err := filepath.Rel(realRoot, real)
	if err != nil {
		return nil, errPreviewOutside
	}
	dir, err := os.OpenRoot(realRoot)
	if err != nil {
		return nil, errPreviewNoFile
	}
	defer dir.Close()
	st, err := dir.Stat(rel)
	if err != nil || !st.Mode().IsRegular() {
		return nil, errPreviewNoFile
	}
	return dir.ReadFile(rel)
}

// previewJoin is path.join(root, path.normalize(u)) with isPathWithin:
// dirLike when the joined path keeps a trailing separator (fs.stat of it
// fails on a file, so the fallback page answers).
func previewJoin(root, u string) (file string, dirLike, inside bool) {
	if runtime.GOOS == "windows" {
		u = strings.ReplaceAll(u, "/", `\`)
		dirLike = strings.HasSuffix(u, `\`)
		// Rooted, as path.normalize keeps it: ".." stops at the top. One
		// leading separator, or Clean reads a UNC volume.
		file = filepath.Join(root, filepath.Clean(`\`+strings.TrimLeft(u, `\`)))
	} else {
		dirLike = strings.HasSuffix(u, "/")
		file = path.Join(root, path.Clean("/"+u))
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(file))
	inside = err == nil && (rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
	return file, dirLike, inside
}

func listenError(err error, port int) string {
	if errors.Is(err, syscall.EADDRINUSE) {
		return fmt.Sprintf("listen EADDRINUSE: address already in use 127.0.0.1:%d", port)
	}
	if errors.Is(err, syscall.EACCES) {
		return fmt.Sprintf("listen EACCES: permission denied 127.0.0.1:%d", port)
	}
	return err.Error()
}

// startStatic is startBuiltInStaticServer.
func (pm *previewManager) startStatic(id, root string, port int, e entryArg) (*jsonx.Object, error) {
	entry, err := e.str()
	if err != nil {
		return nil, err
	}
	info := &previewInfo{workspaceID: id, workspacePath: root, port: port, projectType: "static", command: "built-in static server", status: "starting"}
	info.url = "http://localhost:" + strconv.Itoa(port)
	if entry != "" {
		info.url = entryURL(port, entry)
	}
	pm.mu.Lock()
	pm.notify(info)
	pm.mu.Unlock()
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		pm.mu.Lock()
		info.fail(listenError(err, port))
		pm.notify(info)
		pm.mu.Unlock()
		return nil, errors.New(info.lastError)
	}
	srv := &http.Server{Handler: staticHandler(root, entry), ReadHeaderTimeout: 60 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	pm.mu.Lock()
	defer pm.mu.Unlock()
	info.status = "running"
	pm.servers[id] = &previewInstance{info: info, srv: srv}
	pm.notify(info)
	log.Printf("[workspaces-b73] static preview for %s on %d in Go", id, port)
	return info.object(jsonx.NewObject()), nil
}

// --- spawned servers ---

type spawnSpec struct {
	cmd      *exec.Cmd
	stdin    bool // keep a stdin pipe open (a local server's 'pipe')
	clean    func(string) string
	ready    func(string) (bool, string) // matched, the port it names
	exitText func(code string, info *previewInfo) string
	label    string
}

// run spawns spec.cmd for info and waits until the server is ready, exits
// or times out: startServer's promise (and startRemoteServer's).
func (pm *previewManager) run(id string, info *previewInfo, sp spawnSpec) (*jsonx.Object, error) {
	cmd := sp.cmd
	setProcessGroup(cmd)
	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = outW, outW
	var stdinW *os.File
	if sp.stdin {
		r, w, err := os.Pipe()
		if err != nil {
			outR.Close()
			outW.Close()
			return nil, err
		}
		cmd.Stdin, stdinW = r, w
		defer r.Close()
	}
	inst := &previewInstance{info: info, cmd: cmd, stdin: stdinW, exited: make(chan struct{})}
	type result struct {
		obj *jsonx.Object
		err error
	}
	done := make(chan result, 1)
	var once sync.Once
	settle := func(o *jsonx.Object, err error) { once.Do(func() { done <- result{o, err} }) }

	startErr := cmd.Start()
	outW.Close()
	pm.mu.Lock()
	if startErr == nil {
		info.pid = cmd.Process.Pid
	}
	pm.servers[id] = inst
	var timer *time.Timer
	timer = time.AfterFunc(previewStartTimeout, func() {
		pm.mu.Lock()
		defer pm.mu.Unlock()
		if inst.ready {
			return
		}
		info.fail("Server start timeout (60s)")
		pm.notify(info)
		if cmd.Process != nil {
			killGroup(cmd.Process.Pid)
			_ = cmd.Process.Signal(syscall.SIGTERM)
		}
		pm.drop(id, inst)
		settle(nil, errors.New(info.lastError))
	})
	if startErr != nil {
		// The child's 'error' event: no 'exit' follows, the entry stays until
		// the start timeout clears it.
		msg := startErr.Error()
		if errors.Is(startErr, exec.ErrNotFound) || errors.Is(startErr, os.ErrNotExist) {
			msg = "spawn " + filepath.Base(cmd.Path) + " ENOENT"
		}
		info.fail(msg)
		pm.notify(info)
		close(inst.exited)
		pm.mu.Unlock()
		outR.Close()
		if stdinW != nil {
			stdinW.Close()
		}
		return nil, errors.New(msg)
	}
	pm.mu.Unlock()

	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 64<<10)
		for {
			n, err := outR.Read(buf)
			if n > 0 {
				chunk := sp.clean(jsonx.DecodeUTF8(buf[:n]))
				pm.mu.Lock()
				if !inst.ready {
					info.appendLog(chunk)
					pm.notify(info)
					if ok, port := sp.ready(chunk); ok {
						inst.ready = true
						timer.Stop()
						if port != "" {
							if p, err := strconv.Atoi(port); err == nil {
								info.port = p
								info.url = "http://localhost:" + strconv.Itoa(p)
							}
						}
						info.status = "running"
						info.setLog(nil)
						pm.notify(info)
						settle(info.object(jsonx.NewObject()), nil)
					}
				}
				pm.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		_ = cmd.Wait()
		// What the server printed before it went comes first, as Node's data
		// events usually do; a grandchild holding the pipe is not waited for.
		select {
		case <-readDone:
		case <-time.After(200 * time.Millisecond):
		}
		code := "null"
		if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && !ws.Signaled() {
			code = strconv.Itoa(ws.ExitStatus())
		} else if !ok {
			code = strconv.Itoa(cmd.ProcessState.ExitCode())
		}
		pm.mu.Lock()
		timer.Stop()
		if info.status != "running" {
			info.fail(sp.exitText(code, info))
			pm.notify(info)
			settle(nil, errors.New(info.lastError))
		} else {
			info.status = "stopped"
			pm.notify(info)
		}
		pm.drop(id, inst)
		pm.mu.Unlock()
		if stdinW != nil {
			stdinW.Close()
		}
		close(inst.exited)
		go func() { <-readDone; outR.Close() }()
	}()
	res := <-done
	if res.err == nil {
		log.Printf("[workspaces-b73] %s preview for %s running in Go", sp.label, id)
	}
	return res.obj, res.err
}

// stop is stopServer(id): false when there is none.
func (pm *previewManager) stop(id string) bool {
	pm.mu.Lock()
	inst := pm.servers[id]
	if inst == nil {
		pm.mu.Unlock()
		return false
	}
	info := inst.info
	if inst.srv != nil {
		pm.mu.Unlock()
		_ = inst.srv.Shutdown(context.Background())
		pm.mu.Lock()
		info.status = "stopped"
		pm.notify(info)
		pm.drop(id, inst)
		pm.mu.Unlock()
		log.Printf("[workspaces-b73] static preview for %s stopped in Go", id)
		return true
	}
	if inst.cmd == nil {
		pm.mu.Unlock()
		return false
	}
	p := inst.cmd.Process
	pm.mu.Unlock()
	if p != nil {
		killGroup(p.Pid)
		_ = p.Signal(syscall.SIGTERM)
		force := time.AfterFunc(5*time.Second, func() { _ = p.Kill() })
		<-inst.exited
		force.Stop()
	}
	pm.mu.Lock()
	info.status = "stopped"
	info.pid = 0
	pm.notify(info)
	pm.drop(id, inst)
	pm.mu.Unlock()
	log.Printf("[workspaces-b73] preview for %s stopped in Go", id)
	return true
}

// installDeps is ensureDependenciesInstalled: `bun install` in the folder
// when it has a package.json.
func (pm *previewManager) installDeps(id, root, bun string, info *previewInfo) error {
	if !exists(filepath.Join(root, "package.json")) {
		return nil
	}
	if bun == "" {
		return errors.New("Bundled Bun binary not found")
	}
	pm.mu.Lock()
	info.status = "installing"
	s := "Installing dependencies...\n"
	info.setLog(&s)
	pm.notify(info)
	pm.mu.Unlock()

	cmd := exec.Command(bun, "install")
	cmd.Dir = root
	outR, outW, err := os.Pipe()
	if err != nil {
		return err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		return err
	}
	cmd.Stdout, cmd.Stderr = outW, errW
	inR, inW, _ := os.Pipe()
	cmd.Stdin = inR
	err = cmd.Start()
	outW.Close()
	errW.Close()
	inR.Close()
	defer inW.Close()
	if err != nil {
		outR.Close()
		errR.Close()
		msg := err.Error()
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			msg = "spawn " + bun + " ENOENT"
		}
		return errors.New("Failed to run bun install: " + msg)
	}
	var stderr string
	var wg sync.WaitGroup
	read := func(r *os.File, isErr bool) {
		defer wg.Done()
		defer r.Close()
		buf := make([]byte, 64<<10)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				chunk := jsonx.DecodeUTF8(buf[:n])
				pm.mu.Lock()
				if isErr {
					stderr = appendPreviewLog(stderr, chunk, 4000)
				}
				info.appendLog(chunk)
				pm.notify(info)
				pm.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}
	wg.Add(2)
	go read(outR, false)
	go read(errR, true)
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	select {
	case <-exited:
	case <-time.After(previewInstallTimeout):
		_ = cmd.Process.Signal(syscall.SIGTERM)
		return fmt.Errorf("Dependency installation timed out after %ds", int(previewInstallTimeout/time.Second))
	}
	readsDone := make(chan struct{})
	go func() { wg.Wait(); close(readsDone) }()
	select {
	case <-readsDone:
	case <-time.After(200 * time.Millisecond):
	}
	ws, _ := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if cmd.ProcessState.ExitCode() == 0 {
		pm.mu.Lock()
		info.appendLog("\nDependencies installed successfully!\n")
		pm.notify(info)
		pm.mu.Unlock()
		return nil
	}
	code := strconv.Itoa(cmd.ProcessState.ExitCode())
	if runtime.GOOS != "windows" && ws.Signaled() {
		code = "null"
	}
	pm.mu.Lock()
	tail := jsSliceTail(stderr, 4000)
	pm.mu.Unlock()
	return fmt.Errorf("bun install failed with code %s: %s", code, tail)
}

var (
	viteReadyRE       = lazyre.New(`Local:\s+http://localhost:(\d+)`)
	devReadyRE        = lazyre.New(`localhost:(\d+)|http://[\w.]+:(\d+)`)
	remoteViteReadyRE = lazyre.New(`Local:\s+http://localhost:(\d+)|Local:\s+http://127\.0\.0\.1:(\d+)`)
	staticReadyRE     = lazyre.New(`Serving HTTP`)
)

func matchPort(re *lazyre.Regexp) func(string) (bool, string) {
	return func(s string) (bool, string) {
		m := re.FindStringSubmatch(s)
		if m == nil {
			return false, ""
		}
		for _, g := range m[1:] {
			if g != "" {
				return true, g
			}
		}
		return true, ""
	}
}

// startLocal is startServer for a project whose type typ was detected
// (staticOnly with an entry skips detection). bun is resolveBunPath().
func (pm *previewManager) startLocal(id, root string, e entryArg, staticOnly bool, typ string, defPort int, bun string) (*jsonx.Object, error) {
	if pm.has(id) {
		pm.stop(id)
	}
	if staticOnly && e.truthy() {
		port, err := findAvailablePort(3000)
		if err != nil {
			return nil, err
		}
		return pm.startStatic(id, root, port, e)
	}
	if typ == "unknown" {
		info := &previewInfo{workspaceID: id, workspacePath: root, projectType: "unknown", status: "error"}
		info.fail("Could not detect project type. Ensure you have a package.json with dependencies installed, or an index.html file.")
		pm.mu.Lock()
		pm.notify(info)
		pm.mu.Unlock()
		return nil, errors.New(info.lastError)
	}
	port, err := findAvailablePort(defPort)
	if err != nil {
		return nil, err
	}
	if typ == "static" {
		return pm.startStatic(id, root, port, e)
	}
	args := []string{"run", "vite", "--port", strconv.Itoa(port)}
	ready := matchPort(viteReadyRE)
	if typ == "bun-dev" {
		args[1] = "dev"
		ready = matchPort(devReadyRE)
	}
	info := &previewInfo{workspaceID: id, workspacePath: root, port: port, url: "http://localhost:" + strconv.Itoa(port),
		projectType: typ, command: "bun " + strings.Join(args, " "), status: "starting"}
	fail := func(msg string) (*jsonx.Object, error) {
		pm.mu.Lock()
		info.fail(msg)
		pm.notify(info)
		pm.mu.Unlock()
		return nil, errors.New(msg)
	}
	if bun == "" {
		return fail("Bundled Bun binary not found")
	}
	line := bun + " " + strings.Join(args, " ")
	info.command = line
	if err := pm.installDeps(id, root, bun, info); err != nil {
		return fail(err.Error())
	}
	pm.mu.Lock()
	pm.notify(info)
	pm.mu.Unlock()
	cmd := shellCommand(line)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PORT="+strconv.Itoa(port), "BROWSER=none", "CI=true")
	return pm.run(id, info, spawnSpec{cmd: cmd, stdin: true, clean: stripAnsi, ready: ready, label: typ,
		exitText: func(code string, _ *previewInfo) string { return "Process exited with code " + code }})
}

// remoteConfig is detectRemoteProjectType's answer.
type remoteConfig struct {
	typ, remoteCommand string
	ready              func(string) (bool, string)
	defPort            int
}

func viteOrDev(pkg any) (vite, dev bool) {
	p, ok := jsonx.AsObject(pkg)
	if !ok {
		return false, false
	}
	var v any
	if d, ok := jsonx.AsObject(p.Val("dependencies")); ok && d.Has("vite") {
		v = d.Val("vite")
	}
	if d, ok := jsonx.AsObject(p.Val("devDependencies")); ok && d.Has("vite") {
		v = d.Val("vite")
	}
	if jsonx.Truthy(v) {
		return true, false
	}
	sc, ok := jsonx.AsObject(p.Val("scripts"))
	return false, ok && jsonx.Truthy(sc.Val("dev"))
}

var pkgProbeRE = lazyre.New(`(?s)__ALMA_PKG__\n(.*?)\n?__ALMA_PKG_END__`)

func parseRemoteProbe(out string, e entryArg, staticOnly bool) remoteConfig {
	pm := "npm"
	switch {
	case strings.Contains(out, "__ALMA_PM_pnpm__"):
		pm = "pnpm"
	case strings.Contains(out, "__ALMA_PM_yarn__"):
		pm = "yarn"
	case strings.Contains(out, "__ALMA_PM_bun__"):
		pm = "bun"
	}
	var pkg any
	if m := pkgProbeRE.FindStringSubmatch(out); m != nil {
		if v, err := jsonx.Parse([]byte(m[1])); err == nil {
			pkg = v
		}
	}
	static := remoteConfig{typ: "static", remoteCommand: "python3 -u -m http.server __PORT__ --bind 127.0.0.1", ready: matchPort(staticReadyRE), defPort: 3000}
	hasPy3 := strings.Contains(out, "__ALMA_PY3__")
	if staticOnly && hasPy3 {
		return static
	}
	vite, dev := viteOrDev(pkg)
	if vite {
		runner := map[string]string{"pnpm": "pnpm exec vite", "yarn": "yarn vite", "bun": "bun x vite"}[pm]
		if runner == "" {
			runner = "npx --no-install vite"
		}
		return remoteConfig{typ: "bun-vite", remoteCommand: runner + " --port __PORT__ --host 127.0.0.1", ready: matchPort(remoteViteReadyRE), defPort: 5173}
	}
	if dev {
		run := pm + " run dev -- --port __PORT__"
		switch pm {
		case "yarn":
			run = "yarn dev --port __PORT__"
		case "bun":
			run = "bun run dev --port __PORT__"
		}
		return remoteConfig{typ: "bun-dev", remoteCommand: run, ready: matchPort(devReadyRE), defPort: 3000}
	}
	if (strings.Contains(out, "__ALMA_INDEX__") || e.truthy()) && hasPy3 {
		return static
	}
	return remoteConfig{typ: "unknown", defPort: 3000}
}

const remoteProbeScript = `if [ -f package.json ]; then echo __ALMA_PKG__; cat package.json; echo __ALMA_PKG_END__; fi
[ -f index.html ] && echo __ALMA_INDEX__
[ -f pnpm-lock.yaml ] && echo __ALMA_PM_pnpm__
[ -f yarn.lock ] && echo __ALMA_PM_yarn__
{ [ -f bun.lockb ] || [ -f bun.lock ]; } && echo __ALMA_PM_bun__
command -v python3 >/dev/null 2>&1 && echo __ALMA_PY3__
exit 0`

// startRemote is startRemoteServer. report replays the probe's
// markStatus calls on Node's remoteHostService.
func (pm *previewManager) startRemote(id, root, hostID string, host *remotehosts.Host, e entryArg, staticOnly bool, report func(marks []any)) (*jsonx.Object, error) {
	if pm.has(id) {
		pm.stop(id)
	}
	if host == nil {
		return nil, fmt.Errorf("Remote host not found: %s. It may have been deleted — reselect the project's host in settings.", hostID)
	}
	out, code, marks, err := host.Exec(remotehosts.RemoteCdExpr(root)+" || exit 96\n"+remoteProbeScript, 20*time.Second)
	report(marks)
	if err != nil {
		return nil, err
	}
	if code == 96 {
		return nil, errors.New("Workspace directory not found on remote host: " + root)
	}
	cfg := parseRemoteProbe(out, e, staticOnly)
	if cfg.typ == "unknown" {
		info := &previewInfo{workspaceID: id, workspacePath: root, projectType: "unknown", status: "error"}
		info.fail("Could not detect a previewable project on the remote host. Needs a package.json with vite / a dev script (dependencies installed), or an HTML file plus python3.")
		pm.mu.Lock()
		pm.notify(info)
		pm.mu.Unlock()
		return nil, errors.New(info.lastError)
	}
	localPort, err := findAvailablePort(cfg.defPort)
	if err != nil {
		return nil, err
	}
	remotePort := 20000 + rand.Intn(20000)
	remoteCommand := strings.ReplaceAll(cfg.remoteCommand, "__PORT__", strconv.Itoa(remotePort))
	info := &previewInfo{workspaceID: id, workspacePath: root, port: localPort, url: "http://localhost:" + strconv.Itoa(localPort), projectType: cfg.typ,
		command: fmt.Sprintf("%s (on %s, forwarded %d ← %d)", remoteCommand, host.Name(), localPort, remotePort), status: "starting"}
	if cfg.typ == "static" && e.truthy() {
		entry, err := e.str()
		if err != nil {
			return nil, err
		}
		info.url = entryURL(localPort, entry)
	}
	pm.mu.Lock()
	pm.notify(info)
	pm.mu.Unlock()
	script := fmt.Sprintf(`export PORT=%d CI=true BROWSER=none; %s || { echo "workspace missing" >&2; exit 96; }; exec sh -lc %s`,
		remotePort, remotehosts.RemoteCdExpr(root), remotehosts.Shq(remoteCommand))
	args := append(host.SSHArgs(), "-tt", "-L", fmt.Sprintf("%d:127.0.0.1:%d", localPort, remotePort), host.Target(), "sh -c "+remotehosts.Shq(script))
	cmd := exec.Command("ssh", args...)
	return pm.run(id, info, spawnSpec{cmd: cmd, label: "remote " + cfg.typ,
		clean: func(s string) string { return strings.ReplaceAll(stripAnsi(s), "\r", "") },
		ready: func(s string) (bool, string) { ok, _ := cfg.ready(s); return ok, "" },
		exitText: func(code string, i *previewInfo) string {
			msg := "Remote preview exited with code " + code
			if i.logOutput != nil && *i.logOutput != "" {
				msg += "\n" + jsSliceTail(*i.logOutput, 500)
			}
			return msg
		}})
}

// --- routes ---

var loneSurrogateRE = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// previewBody is `req.body || {}` for start: nil when express.json()
// would not hand the handler a parsed body Go reads the same way.
func previewBody(r *http.Request, raw []byte, over bool) (*jsonx.Object, bool) {
	if len(raw) == 0 {
		return jsonx.NewObject(), !over
	}
	if over || r.Header.Get("Content-Encoding") != "" {
		return nil, false
	}
	mt, params, _ := strings.Cut(strings.ToLower(r.Header.Get("Content-Type")), ";")
	if strings.TrimSpace(mt) != "application/json" {
		return jsonx.NewObject(), true // express.json() skips it: req.body is unset
	}
	for _, p := range strings.Split(params, ";") {
		k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
		if k == "charset" && strings.Trim(v, `"`) != "utf-8" {
			return nil, false
		}
	}
	if loneSurrogateRE.Match(raw) || !utf8.Valid(raw) {
		return nil, false
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		return nil, false
	}
	if o, ok := jsonx.AsObject(v); ok {
		return o, true
	}
	if _, isArr := v.([]any); isArr {
		return jsonx.NewObject(), true
	}
	return nil, false // a strict parser's 400
}

func (s *Service) previewStart(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	b, ok := previewBody(r, raw, over)
	if !ok {
		return errDefer
	}
	e := entryArg{b.Val("entryFile")}
	_, badEntry := e.str()
	staticOnly := b.Val("staticOnly") == true
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return err
	}
	id := router.Param(r, "id")
	var info *jsonx.Object
	if hostID := ws.RemoteHostID(); hostID != "" {
		host, err := remotehosts.LookupHost(db, hostID)
		if err != nil {
			return err
		}
		info, err = previews.startRemote(id, ws.Path(), hostID, host, e, staticOnly, func(marks []any) {
			if len(marks) == 0 || s.Bridge == nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := s.Bridge.RemoteHostReport(ctx, hostID, marks, nil); err != nil {
				log.Printf("[workspaces-b73] host status report: %v", err)
			}
		})
		return previewAnswer(w, r, info, err)
	}
	// What startServer decides before it changes anything: the project type
	// (staticOnly with an entry skips it) and the bundled bun.
	typ, defPort := "", 0
	bun := ""
	if !(staticOnly && e.truthy()) {
		var ok bool
		typ, _, defPort, ok = detectProjectType(ws.Path())
		if !ok {
			return errDefer
		}
	}
	if badEntry != nil && (staticOnly || typ == "static") {
		// A non-string entry reaches the static server's URL, where Node
		// throws a TypeError naming its bundle's variable: stop what Go runs
		// (startServer's first step) and let Node answer.
		previews.stop(id)
		return errDefer
	}
	if typ == "bun-vite" || typ == "bun-dev" {
		bunPath := s.BunPath
		if bunPath == nil && s.Bridge != nil {
			bunPath = s.Bridge.BunPath
		}
		if bunPath == nil {
			return errDefer
		}
		p, err := bunPath(r.Context())
		if err != nil {
			return errDefer
		}
		bun = p
	}
	info, err = previews.startLocal(id, ws.Path(), e, staticOnly, typ, defPort, bun)
	return previewAnswer(w, r, info, err)
}

func previewAnswer(w http.ResponseWriter, r *http.Request, info *jsonx.Object, err error) error {
	if err != nil {
		msg := err.Error()
		if msg == "" {
			msg = "Failed to start preview server"
		}
		httpx.Error(w, r, 500, msg)
		return nil
	}
	httpx.JSON(w, r, 200, info)
	return nil
}

func (s *Service) previewStop(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	id := router.Param(r, "id")
	if !previews.stop(id) {
		// Stop first, so a server left over from a deleted workspace can
		// still be stopped; only then tell an unknown id apart.
		db := s.db()
		if db == nil {
			return errDefer
		}
		ws, err := byID(r.Context(), db, id)
		if err != nil {
			return err
		}
		if ws == nil {
			httpx.Error(w, r, 404, "Workspace not found")
			return nil
		}
		httpx.Error(w, r, 404, "No preview server running for this workspace")
		return nil
	}
	httpx.JSON(w, r, 200, obj("success", true))
	return nil
}

func (s *Service) previewStatus(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	id := router.Param(r, "id")
	previews.mu.Lock()
	inst := previews.servers[id]
	var o *jsonx.Object
	if inst != nil {
		o = inst.info.object(jsonx.NewObject())
	}
	previews.mu.Unlock()
	if o == nil {
		o = obj("status", "stopped")
	}
	httpx.JSON(w, r, 200, o)
	return nil
}

// PreviewSocket is /ws/preview/:workspaceId: the current info on connect,
// then each status change of that workspace.
func PreviewSocket(admit func(*wshub.Client) bool) *wshub.Channel {
	ch := &wshub.Channel{Name: "preview", Admit: admit, ManualJoin: true}
	ch.OnClientOpen = func(c *wshub.Client) error {
		id := strings.TrimPrefix(c.Request.URL.EscapedPath(), "/ws/preview/")
		previews.mu.Lock()
		defer previews.mu.Unlock()
		if inst := previews.servers[id]; inst != nil {
			o := jsonx.NewObject()
			o.Set("type", "preview_status")
			c.Send([]byte(jsonx.MarshalString(inst.info.object(o))))
		}
		if previews.subs[id] == nil {
			previews.subs[id] = map[*wshub.Client]bool{}
		}
		previews.subs[id][c] = true
		log.Printf("[workspaces-b73] preview status socket for %s in Go", id)
		return nil
	}
	ch.OnClientClose = func(c *wshub.Client) {
		id := strings.TrimPrefix(c.Request.URL.EscapedPath(), "/ws/preview/")
		previews.mu.Lock()
		defer previews.mu.Unlock()
		delete(previews.subs[id], c)
		if len(previews.subs[id]) == 0 {
			delete(previews.subs, id)
		}
	}
	return ch
}
