package remotehosts

// The remote daemon's client (electron/remote/daemonManager.ts), for the
// file tools a Go turn runs in a remote workspace (turns/native_remote.go).
// Go keeps its own daemon process per host, next to Node's: the same
// alma-remote-daemon.mjs (embedded here, pinned to electron/remote by
// TestDaemonSourceMatchesNode, so both upload one file under one version),
// the same ssh flags and ControlMaster, the same newline-delimited JSON-RPC
// over ssh stdio. The status transitions daemonManager reports
// (reportHostStatus) are replayed on Node's remoteHostService (Report).

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

//go:embed alma-remote-daemon.mjs
var daemonSource []byte

// daemonVersion is DAEMON_VERSION: the first 12 hex digits of the source's sha256.
var daemonVersion = func() string {
	sum := sha256.Sum256(daemonSource)
	return hex.EncodeToString(sum[:])[:12]
}()

// remoteDaemonPath is REMOTE_DAEMON_PATH.
func remoteDaemonPath() string {
	return `"$HOME"/.cache/alma/alma-remote-daemon-` + daemonVersion + `.mjs`
}

// DaemonCallTimeout is CALL_TIMEOUT_MS.
const DaemonCallTimeout = 60 * time.Second

const noRuntimeMarker = "__ALMA_NO_RUNTIME__"

// findRuntime is FIND_RUNTIME (electron/remote/findRuntime.ts, which says
// why each step is there; TestFindRuntimeMatchesNode keeps the two equal):
// PATH, then the usual install places, then the user's own shell
// (interactive, then interactive-login) running node for its execPath.
const findRuntime = `RUNTIME=$(command -v node || command -v nodejs || command -v bun); if [ -z "$RUNTIME" ]; then for c in "$HOME"/.cache/alma/node/bin/node /usr/local/bin/node /opt/homebrew/bin/node /home/linuxbrew/.linuxbrew/bin/node /snap/bin/node "$HOME"/.linuxbrew/bin/node "$HOME"/.local/bin/node "$HOME"/n/bin/node "$HOME"/.volta/bin/node "$HOME"/.bun/bin/bun "$HOME"/.nodenv/shims/node "$HOME"/.asdf/shims/node "$HOME"/.local/share/mise/shims/node "$HOME"/.asdf/installs/nodejs/*/bin/node "$HOME"/.local/share/mise/installs/node/*/bin/node "$HOME"/.local/share/fnm/node-versions/*/installation/bin/node "$HOME"/.fnm/node-versions/*/installation/bin/node "$HOME"/.config/nvm/versions/node/*/bin/node "$HOME"/.nvm/versions/node/*/bin/node; do [ -x "$c" ] && RUNTIME=$c; done; fi; if [ -z "$RUNTIME" ] && [ -n "$SHELL" ]; then for f in -ic -lic; do RUNTIME=$("$SHELL" $f 'printf __ALMA_RT__; node -p process.execPath || bun -p process.execPath' </dev/null 2>/dev/null | sed -n 's/^.*__ALMA_RT__//p' | tail -n 1); case "$RUNTIME" in /*) [ -x "$RUNTIME" ] && break ;; esac; RUNTIME=; done; fi`

// provisionRuntime is PROVISION_RUNTIME (electron/remote/findRuntime.ts says
// why; TestProvisionRuntimeMatchesNode keeps the two equal): a private Node in
// ~/.cache/alma/node for a host that has none.
const provisionRuntime = `D="$HOME"/.cache/alma; "$D"/node/bin/node -v >/dev/null 2>&1 && exit 0; case "$(uname -s)-$(uname -m)" in Linux-x86_64) P=linux-x64 ;; Linux-aarch64|Linux-arm64) P=linux-arm64 ;; Darwin-arm64) P=darwin-arm64 ;; Darwin-x86_64) P=darwin-x64 ;; *) exit 96 ;; esac; mkdir -p "$D" || exit 97; T="$D"/node.tmp.$$; for V in v22.12.0 v16.20.2; do for B in https://nodejs.org/dist https://npmmirror.com/mirrors/node; do U=$B/$V/node-$V-$P.tar.gz; rm -rf "$T"; mkdir -p "$T"; if { curl -fsSL --connect-timeout 15 --max-time 240 "$U" 2>/dev/null || wget -qO- -T 60 "$U" 2>/dev/null; } | tar -xzf - -C "$T" --strip-components=1 2>/dev/null && "$T"/bin/node -v >/dev/null 2>&1; then rm -rf "$D"/node; mv "$T" "$D"/node && exit 0; fi; done; done; rm -rf "$T"; exit 97`

// DaemonError is a daemon method's own error: message and .code.
type DaemonError struct {
	Code, Message string
}

func (e *DaemonError) Error() string { return e.Message }

// Daemons holds one daemon per host (getRemoteDaemon / disposeRemoteDaemon).
type Daemons struct {
	DB func() *sql.DB
	// Report is the nodebridge's RemoteHostReport (Service.Report).
	Report func(ctx context.Context, id string, marks []any, info any) error

	mu sync.Mutex
	m  map[string]*daemon
}

type daemon struct {
	ds *Daemons
	id string

	mu       sync.Mutex
	proc     *daemonProc
	starting chan struct{} // closed when the start in flight ends
	startErr error
}

type daemonReply struct {
	result json.RawMessage
	err    error
}

type daemonProc struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	wmu   sync.Mutex

	pmu     sync.Mutex
	pending map[int]chan daemonReply
	nextID  int
	tail    string // stderrTail
	ready   chan struct{}
	readyOK bool
	retired error

	closed   chan struct{}
	exitCode int
}

func (p *daemonProc) stderrTail() string {
	p.pmu.Lock()
	defer p.pmu.Unlock()
	return p.tail
}

func (ds *Daemons) get(id string) *daemon {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if ds.m == nil {
		ds.m = map[string]*daemon{}
	}
	d := ds.m[id]
	if d == nil {
		d = &daemon{ds: ds, id: id}
		ds.m[id] = d
	}
	return d
}

func (ds *Daemons) host(id string) (*host, error) {
	if ds.DB == nil {
		return nil, errors.New("remotehosts: no database")
	}
	h, err := lookupHost(ds.DB(), id)
	if err != nil {
		return nil, err
	}
	if h == nil {
		return nil, fmt.Errorf("Remote host not found: %s. It may have been deleted — reselect the project's host in settings.", id)
	}
	return h, nil
}

func (ds *Daemons) report(id string, st marks) {
	if len(st) == 0 || ds.Report == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := ds.Report(ctx, id, []any(st), nil); err != nil {
		log.Printf("[Remote] host status report for %s failed: %v", id, err)
	}
}

// Call is getRemoteDaemon(hostId).call(method, params, timeout).
func (ds *Daemons) Call(ctx context.Context, hostID, method string, params map[string]any, timeout time.Duration) (json.RawMessage, error) {
	d := ds.get(hostID)
	p, err := d.ensureStarted()
	if err != nil {
		return nil, err
	}
	if method == "tree" {
		copy := make(map[string]any, len(params)+1)
		for k, v := range params {
			copy[k] = v
		}
		copy["compression"] = "gzip"
		params = copy
	}
	raw, err := d.call(ctx, p, method, params, timeout)
	if err == nil && method == "tree" {
		return decodeDaemonTree(raw)
	}
	return raw, err
}

// A previous helper may ignore compression and return the original array.
// Bound expansion even when the remote host sends a corrupt/oversized payload.
func decodeDaemonTree(raw json.RawMessage) (json.RawMessage, error) {
	var envelope struct {
		Encoding string `json:"encoding"`
		B64      string `json:"b64"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Encoding != "gzip" {
		return raw, nil
	}
	z, err := gzip.NewReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(envelope.B64)))
	if err != nil {
		return nil, fmt.Errorf("Invalid compressed remote file tree: %w", err)
	}
	defer z.Close()
	const max = 32 * 1024 * 1024
	data, err := io.ReadAll(io.LimitReader(z, max+1))
	if err != nil {
		return nil, fmt.Errorf("Invalid compressed remote file tree: %w", err)
	}
	if len(data) > max {
		return nil, errors.New("Remote file tree exceeds response size limit")
	}
	if trimmed := bytes.TrimSpace(data); len(trimmed) == 0 || trimmed[0] != '[' || !json.Valid(data) {
		return nil, errors.New("Invalid remote file tree")
	}
	return data, nil
}

// Exec is execOnHost(hostId, script, {timeoutMs}), with the raw output bytes.
func (ds *Daemons) Exec(hostID, script string, timeout time.Duration) (stdout, stderr []byte, code int, err error) {
	h, err := ds.host(hostID)
	if err != nil {
		return nil, nil, 0, err
	}
	var st marks
	stdout, stderr, code, err = execOnHostRaw(*h, script, nil, timeout, &st, sshOptions{independent: true})
	ds.report(hostID, st)
	return stdout, stderr, code, err
}

// Dispose is disposeRemoteDaemon(hostId).
func (ds *Daemons) Dispose(hostID string) {
	ds.mu.Lock()
	d := ds.m[hostID]
	delete(ds.m, hostID)
	ds.mu.Unlock()
	if d == nil {
		return
	}
	d.mu.Lock()
	p := d.proc
	d.proc = nil
	d.mu.Unlock()
	if p != nil && p.cmd.Process != nil {
		p.cmd.Process.Signal(syscall.SIGTERM)
	}
	if h, err := ds.host(hostID); err == nil {
		go resetControlMaster(*h)
	}
}

func (d *daemon) alive() *daemonProc {
	if d.proc == nil {
		return nil
	}
	select {
	case <-d.proc.closed:
		return nil
	default:
		return d.proc
	}
}

// ensureStarted: one start at a time; callers that arrive meanwhile share it.
func (d *daemon) ensureStarted() (*daemonProc, error) {
	d.mu.Lock()
	if p := d.alive(); p != nil {
		d.mu.Unlock()
		return p, nil
	}
	if ch := d.starting; ch != nil {
		d.mu.Unlock()
		<-ch
		d.mu.Lock()
		p, err := d.alive(), d.startErr
		d.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if p == nil {
			return nil, errors.New("Remote daemon is not running")
		}
		return p, nil
	}
	ch := make(chan struct{})
	d.starting = ch
	d.mu.Unlock()

	err := d.start()

	d.mu.Lock()
	d.starting = nil
	d.startErr = err
	p := d.alive()
	d.mu.Unlock()
	close(ch)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errors.New("Remote daemon is not running")
	}
	return p, nil
}

func (d *daemon) dropProc(p *daemonProc, reason ...error) {
	d.mu.Lock()
	if d.proc == p {
		d.proc = nil
	}
	d.mu.Unlock()
	if p != nil {
		err := errors.New("Remote file helper restarted; retry the file operation.")
		if len(reason) > 0 {
			err = reason[0]
		}
		p.rejectPending(err)
	}
	if p != nil && p.cmd.Process != nil {
		p.cmd.Process.Kill()
	}
}

// Retire requests before a replacement starts. Late readers/timers of the old
// process must never close the new helper or leave its peers waiting.
func (p *daemonProc) rejectPending(err error) {
	p.pmu.Lock()
	if p.retired == nil {
		p.retired = err
	}
	pend := p.pending
	p.pending = map[int]chan daemonReply{}
	p.pmu.Unlock()
	for _, ch := range pend {
		ch <- daemonReply{err: err}
	}
}

// start is start(): one retry on a connection of its own, unless the host has
// no runtime. The shared one may be dead, but it may also carry live chats, so
// it is left alone.
func (d *daemon) start() error {
	err := d.startOnce(false)
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "no Node.js or Bun runtime") {
		// A private Node in ~/.cache/alma (provisionRuntime) and one more
		// start; when that cannot be done the no-runtime message stands.
		if !d.provision() {
			return err
		}
		d.mu.Lock()
		p := d.proc
		d.mu.Unlock()
		d.dropProc(p)
		return d.startOnce(false)
	}
	d.mu.Lock()
	p := d.proc
	d.mu.Unlock()
	d.dropProc(p)
	log.Printf("[Remote] Daemon start failed (%v) — retrying with a fresh SSH connection", err)
	return d.startOnce(true)
}

// provision runs provisionRuntime on the host: true when a Node is there now.
func (d *daemon) provision() bool {
	h, err := d.ds.host(d.id)
	if err != nil {
		return false
	}
	log.Printf("[Remote] %q has no Node.js or Bun — installing a private Node into ~/.cache/alma/node", h.name)
	var st marks
	defer func() { d.ds.report(d.id, st) }()
	_, _, code, err := execOnHostRaw(*h, provisionRuntime, nil, 10*time.Minute, &st, sshOptions{independent: true})
	if err != nil {
		log.Printf("[Remote] Could not install Node on %q: %v", h.name, err)
		return false
	}
	if code != 0 {
		log.Printf("[Remote] Could not install Node on %q (exit %d)", h.name, code)
		return false
	}
	return true
}

func (d *daemon) ensureUploaded(h host, o sshOptions) error {
	var st marks
	defer func() { d.ds.report(d.id, st) }()
	path := remoteDaemonPath()
	out, _, _, err := execOnHostRaw(h, "[ -f "+path+" ] && echo __ALMA_PRESENT__ || echo __ALMA_MISSING__", nil, 20*time.Second, &st, o)
	if err != nil {
		return err
	}
	if strings.Contains(jsonx.DecodeUTF8(out), "__ALMA_PRESENT__") {
		return nil
	}
	_, errb, code, err := execOnHostRaw(h, `mkdir -p "$HOME"/.cache/alma && cat > `+path+`.tmp && mv `+path+`.tmp `+path, daemonSource, 30*time.Second, &st, o)
	if err != nil {
		return err
	}
	if code != 0 {
		msg := jsonx.TrimJS(jsonx.DecodeUTF8(errb))
		if msg == "" {
			msg = fmt.Sprintf("exit %d", code)
		}
		return errors.New("Failed to upload the remote helper: " + msg)
	}
	return nil
}

func noRuntimeMessage(name string) string {
	return `Remote host "` + name + `" has no Node.js or Bun runtime — file tools need one (Bash commands still work). Install node on the host to enable file editing.`
}

func (d *daemon) startOnce(alone bool) error {
	h, err := d.ds.host(d.id)
	if err != nil {
		return err
	}
	o := sshOptions{independent: true, alone: alone}
	if err := d.ensureUploaded(*h, o); err != nil {
		return err
	}
	runScript := findRuntime + `; [ -n "$RUNTIME" ] || { echo ` + noRuntimeMarker + ` >&2; exit 95; }; exec "$RUNTIME" ` + remoteDaemonPath() + ` --stdio`
	cmd := exec.Command(sshBin(), append(buildSshArgs(*h, o), h.target, "sh -lc "+shq(runScript))...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("Failed to start remote helper on %q: %v", h.name, err)
	}
	p := &daemonProc{cmd: cmd, stdin: stdin, pending: map[int]chan daemonReply{}, nextID: 1, ready: make(chan struct{}), closed: make(chan struct{})}
	d.mu.Lock()
	d.proc = p
	d.mu.Unlock()

	var readers sync.WaitGroup
	readers.Add(2)
	go func() {
		defer readers.Done()
		buf := make([]byte, 4096)
		for {
			n, err := stderr.Read(buf)
			if n > 0 {
				p.pmu.Lock()
				t := p.tail + jsonx.DecodeUTF8(buf[:n])
				if r := []rune(t); len(r) > 2000 {
					// .slice(-2000) counts UTF-16 units; this tail is only
					// shown in messages, so runes are close enough.
					t = string(r[len(r)-2000:])
				}
				p.tail = t
				p.pmu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer readers.Done()
		r := bufio.NewReader(stdout)
		for {
			line, err := r.ReadBytes('\n')
			if len(line) > 0 {
				p.handleLine(line)
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		readers.Wait()
		cmd.Wait()
		p.exitCode = cmd.ProcessState.ExitCode()
		d.mu.Lock()
		current := d.proc == p
		if current {
			d.proc = nil
		}
		d.mu.Unlock()
		p.pmu.Lock()
		tail := p.tail
		pendingCount := len(p.pending)
		p.pmu.Unlock()
		close(p.closed)
		var reason string
		if strings.Contains(tail, noRuntimeMarker) {
			reason = noRuntimeMessage(h.name)
		} else {
			reason = `SSH connection to "` + h.name + `" dropped`
			if t := jsonx.TrimJS(tail); t != "" {
				reason += ": " + classifySshError(t)
			}
		}
		// A superseded process (killed before a retry replaced it) reports
		// nothing; a drop with calls in flight is a real disconnect.
		if current && pendingCount > 0 {
			var st marks
			st.fail(reason)
			d.ds.report(d.id, st)
		}
		p.rejectPending(errors.New(reason))
	}()

	// Wait for the ready event (or an early exit).
	select {
	case <-p.ready:
	case <-p.closed:
		tail := p.stderrTail()
		if strings.Contains(tail, noRuntimeMarker) || p.exitCode == 95 {
			return errors.New(noRuntimeMessage(h.name))
		}
		msg := jsonx.TrimJS(tail)
		if msg == "" {
			msg = fmt.Sprintf("ssh exited with code %d", p.exitCode)
		}
		return fmt.Errorf("Failed to start remote helper on %q: %s", h.name, classifySshError(msg))
	case <-time.After(30 * time.Second):
		cmd.Process.Kill()
		return fmt.Errorf("Timed out starting the remote helper on %q.", h.name)
	}

	raw, err := d.call(context.Background(), p, "hello", map[string]any{}, 15*time.Second)
	if err != nil {
		return err
	}
	var hello struct{ Home, Platform string }
	_ = json.Unmarshal(raw, &hello)
	var st marks
	st.add("connected", nil)
	d.ds.report(d.id, st)
	return nil
}

func (p *daemonProc) handleLine(line []byte) {
	if strings.TrimSpace(string(line)) == "" {
		return
	}
	var msg struct {
		ID     *float64        `json:"id"`
		Event  string          `json:"event"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    any `json:"code"`
			Message any `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(line, &msg) != nil {
		return
	}
	if msg.Event == "ready" {
		p.pmu.Lock()
		if !p.readyOK {
			p.readyOK = true
			close(p.ready)
		}
		p.pmu.Unlock()
		return
	}
	if msg.ID == nil {
		return
	}
	id := int(*msg.ID)
	if float64(id) != *msg.ID {
		return
	}
	p.pmu.Lock()
	ch := p.pending[id]
	delete(p.pending, id)
	p.pmu.Unlock()
	if ch == nil {
		return
	}
	if msg.Error != nil {
		m, _ := msg.Error.Message.(string)
		if m == "" {
			m = "Remote file operation failed"
		}
		c, _ := msg.Error.Code.(string)
		ch <- daemonReply{err: &DaemonError{Code: c, Message: m}}
		return
	}
	ch <- daemonReply{result: msg.Result}
}

// call is RemoteDaemon.call on a running process.
func (d *daemon) call(ctx context.Context, p *daemonProc, method string, params map[string]any, timeout time.Duration) (json.RawMessage, error) {
	req, err := json.Marshal(map[string]any{"method": method, "params": params})
	if err != nil {
		return nil, err
	}
	ch := make(chan daemonReply, 1)
	p.pmu.Lock()
	if p.retired != nil {
		err := p.retired
		p.pmu.Unlock()
		return nil, err
	}
	id := p.nextID
	p.nextID++
	p.pending[id] = ch
	p.pmu.Unlock()
	// {"id":N,...}: the id first, as JSON.stringify({id, method, params}).
	line := append([]byte(`{"id":`+fmt.Sprint(id)+`,`), req[1:]...)
	line = append(line, '\n')
	forget := func() {
		p.pmu.Lock()
		delete(p.pending, id)
		p.pmu.Unlock()
	}
	p.wmu.Lock()
	_, werr := p.stdin.Write(line)
	p.wmu.Unlock()
	if werr != nil {
		forget()
		select {
		case r := <-ch: // the close handler got there first
			return r.result, r.err
		default:
		}
		return nil, werr
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.result, r.err
	case <-timer.C:
		forget()
		err := fmt.Errorf("Remote file operation timed out (%s). The file helper will restart on the next file operation; chat connections were left open.", method)
		d.dropProc(p, err)
		return nil, err
	case <-ctx.Done():
		forget()
		return nil, ctx.Err()
	}
}
