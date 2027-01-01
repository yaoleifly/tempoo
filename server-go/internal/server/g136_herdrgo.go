package server

// G136: herdr on Go (on by default since G150; ALMA_GO_HERDR=0 leaves it
// to Node, which then runs its own service). The herdr.Runtime is built
// here and becomes the Service's hooks, where Node's herdr service
// answered over the bridge before (herdrPhoneRpcForGo, herdrPaneCwdForGo,
// herdrTranscriptForGo, herdrB88ForGo, herdrPinsForGo); /ws/herdr and the
// chat and screen sockets are served here (index.ts handleHerdrSocket);
// Node, started with the same variable, builds no herdr service of its
// own (registerHerdrRoutes), so one runtime reads herdr. With the gate on,
// herdr on the machine wakes Node no more (no watchHerdr, no boot need):
// the runtime's hub watches herdr, and starts an installed Herdr Core
// that is offline at boot.
//
// Everything Node's service did is Go's now: the phone pushes (G137), the
// sleep sweep and agent exits (G138), the restore of auto-archived chats
// (G139), turn titles and recaps (G140), followed tasks (G141), the turn's
// files (G142, G146), Node's readers (G143, G144), the boards' host
// (G145), the windows and Chrome hooks (G147), the setup routes (G148) and
// the agent skills at boot (G149).

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/gitprefs"
	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/terminal"
	"github.com/yetone/alma/server-go/internal/worktreedir"
)

// herdrGoKey turns herdr on Go on, here and in the Node child.
const herdrGoKey = "ALMA_GO_HERDR"

// herdrGoOn: herdr is Go's unless the variable says 0 (G150). A test binary
// asks for it with 1, so a test's server never reads the real herdr.
func herdrGoOn(v string, inTest bool) bool {
	if inTest {
		return v == "1"
	}
	return v != "0"
}

// herdrScreenBuffered is serveScreenStream's 1 MB: a phone that can't keep
// up skips frames.
const herdrScreenBuffered = 1 << 20

// herdrGoSocketPaths are handleHerdrSocket's.
var herdrGoSocketPaths = map[string]bool{"/ws/herdr": true, "/ws/herdr/chat": true, "/ws/herdr/screen": true}

// herdrGoRuntime builds the runtime for the Service when the gate is on
// (nil otherwise). Nothing runs until herdrGoStart.
func (s *Server) herdrGoRuntime(o herdr.RuntimeOptions) *herdr.Runtime {
	if s.herdrSvc == nil || !herdrGoOn(os.Getenv(herdrGoKey), testing.Testing()) {
		return nil
	}
	if o.DataDir == "" {
		o.DataDir = filepath.Join(s.cfg.DataDir, "herdr")
	}
	if o.Getenv == nil {
		o.Getenv = s.nodeGetenv
	}
	if o.Home == "" {
		o.Home = s.nodeHome()
	}
	if o.Session == "" {
		o.Session = o.Getenv("ALMA_HERDR_SESSION")
	}
	if o.Checkpoints == nil {
		// index.ts: new HerdrCheckpoints(path.join(dataDir, 'checkpoints')).
		// Without them no code was snapshotted and every rewind deferred to
		// Node, which has no herdr routes here: a 404, read on the desktop
		// as "Update Alma on that computer to rewind its chats."
		o.Checkpoints = herdr.NewCheckpoints(filepath.Join(o.DataDir, "checkpoints"), nil, nil)
	}
	if o.Hub.Home == "" {
		o.Hub.Home = o.Home
	}
	o.Muted = s.herdrSvc.Muted
	o.TabsSeen, o.TabPrompted = s.herdrSvc.TabsSeen, s.herdrSvc.TabPrompted
	if o.OnAgentNeedsYou == nil {
		o.OnAgentNeedsYou = s.herdrAgentPush // G137
	}
	if o.OnLiveActivity == nil {
		o.OnLiveActivity = s.herdrActivityPush
	}
	if o.AutoResumeOn == nil {
		o.AutoResumeOn = func() bool { return autoResumeUsageLimitStored(context.Background(), s.DB()) }
	}
	// herdr counts a pane in the Worktree folder setting's folder as a worktree, as in ~/alma/worktrees.
	worktreedir.SetSettingSource(func() string { return worktreedir.Stored(context.Background(), s.DB()) })
	if o.WorktreesDir == nil { // Settings → Projects → "Worktree folder"
		o.WorktreesDir = func() string { return worktreedir.Override(worktreedir.Stored(context.Background(), s.DB())) }
	}
	if o.GitPrefs == nil {
		o.GitPrefs = func() gitprefs.Prefs { return gitprefs.Stored(context.Background(), s.DB()) }
	}
	s.herdrToolModel(&o) // G140: turn titles and recaps
	hub := herdr.RuntimeHubOptions{Host: func() any {
		if s.Health == nil {
			return nil
		}
		return s.Health.Name(context.Background())
	}}
	s.herdrFollow(&o, &hub)                      // G141: followed tasks
	hub.TurnAttachments = s.herdrTurnAttachments // G142: the turn's files
	hub.Windows = s.herdrScreenWindows           // G147: open-url's hooks
	hub.ChromeOpen = s.herdrChromeOpen
	rt := herdr.NewRuntime(o)
	s.herdrAgentSetup(rt) // G148: the agents a first setup installs
	// Node's herdr routes are off: what the transcript reader would have
	// left to Node (a lone surrogate, a value of an unexpected type) is
	// read here.
	herdrtranscript.SetLenient(true)
	if o.DataDir != "" {
		herdrtranscript.KeepScansIn(filepath.Join(o.DataDir, "scans"))
	}
	svc := s.herdrSvc
	svc.Runtime = rt
	rt.Router.Opencode = svc.OpencodeModels()
	svc.RPC = rt.PhoneRPC()
	svc.PaneCwd = rt.PaneCwd()
	svc.Transcript = rt.TranscriptFor()
	svc.MutesChanged = herdr.RuntimeMutes
	svc.PinsChanged = rt.RuntimePins()
	svc.GroupsChanged = rt.RuntimeGroups()
	svc.LaterChanged = rt.RuntimeLater()
	svc.DoneChanged = rt.RuntimeDone()
	svc.SmartCategoriesChanged = rt.RuntimeSmartCategories()
	svc.SmartCategories = s.newHerdrSmartClassify(rt)
	svc.MainChats = s.herdrMainChats
	svc.HandoffPane = s.herdrHandoffPane
	svc.QuotaAccounts = s.herdrQuotaAccounts
	svc.DefaultSignedIn = s.herdrDefaultSignedIn
	svc.OnPaneHandedOff = s.herdrPaneHandedOff
	svc.Hub = rt.RuntimeHub(hub)
	svc.Idle = nil // the runtime answers, offline or not
	// G138: the sleep settings changed, so the sweep runs now.
	svc.SweepSleep = func() { rt.Sweeper.Sweep() }
	return rt
}

// herdrMainChats is each swarm worker's and lead's thread's pane, with its
// main chat's: the rows every client nests under another.
func (s *Server) herdrMainChats() map[string]string {
	out := map[string]string{}
	if s.leads != nil {
		s.leads.HerdrPairs(out)
	}
	if s.swarms != nil {
		s.swarms.Workers(out)
	}
	return out
}

// herdrGoStart starts the runtime, and Herdr Core when it is installed,
// wanted and offline (index.ts: started once with Alma).
func (s *Server) herdrGoStart(ctx context.Context) {
	rt := s.herdrRT
	if rt == nil {
		return
	}
	go s.herdrGoSkills(ctx) // G149: Node's registerHerdrRoutes no longer does
	db := s.DB()
	if db != nil && !herdrEnabledStored(ctx, db) {
		// Use Herdr off ("Alma only"): nothing of herdr runs, not only its
		// tab hidden: no reads of herdr, no minute checks, no Herdr Core
		// (Discord: royce). herdrGoSettingsWritten starts it when turned on.
		return
	}
	s.herdrGoRun()
}

// herdrGoRun starts the runtime's reads and checks, and Herdr Core when it
// is installed and offline (not without a database).
func (s *Server) herdrGoRun() {
	rt := s.herdrRT
	rt.Start()
	if rt.Setup == nil || !herdrAutostart(s.nodeGetenv) || s.DB() == nil {
		return
	}
	rt.EnableSessionRepair()
	go func() {
		online := rt.Hub.Check()
		if !online && rt.Setup.Binary() != "" {
			rt.EnsureOnline()
		} else if _, core := rt.Hub.Backends(); online && core {
			// A core left from before a macOS logout/login (bare uid) or started
			// over SSH in Background (no Keychain / Claude Code auth) is restarted
			// from Alma's Aqua session; mirror electron/herdr/index.ts.
			rt.RepairCoreSession()
		}
	}()
}

// herdrGoSettingsWritten follows Use Herdr while Alma runs: turned off,
// the runtime stops reading herdr; turned on, it starts as at launch.
func (s *Server) herdrGoSettingsWritten(previous, current *jsonx.Object) {
	if s.herdrRT == nil || current == nil {
		return
	}
	was, now := herdr.Enabled(previous), herdr.Enabled(current)
	switch {
	case now && !was:
		s.herdrGoRun()
	case was && !now:
		go s.herdrRT.Stop() // it waits for the queued messages
	}
}

// herdrGoNodeEnv tells the Node child to leave herdr to Go.
func (s *Server) herdrGoNodeEnv() []string {
	if s.herdrRT == nil {
		return nil
	}
	return append(append(append(append([]string{herdrGoKey + "=1"}, s.swarmGoNodeEnv()...), s.leadGoNodeEnv()...), s.legionGoNodeEnv()...), s.boardGoNodeEnv()...) // G158, G159, G160, G162
}

// herdrSocketGo serves handleHerdrSocket's sockets on the runtime; false:
// not one of them, or herdr is Node's.
func (s *Server) herdrSocketGo(w http.ResponseWriter, r *http.Request) bool {
	path := terminal.Pathname(r.RequestURI)
	if s.herdrRT == nil || !herdrGoSocketPaths[path] {
		return false
	}
	q, err := url.ParseQuery(rawQuery(r.RequestURI))
	if err != nil {
		return false // a query URLSearchParams reads its own way
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // like the ws package: any Origin
		CompressionMode:    websocket.CompressionDisabled,
	})
	if err != nil {
		return true
	}
	if s.revoked(r.Context(), r.Header) {
		_ = conn.Close(4403, "device_revoked")
		return true
	}
	if isPhoneRequest(r.Header) {
		s.Bridge.PhoneSeen()
	}
	conn.SetReadLimit(100 << 20) // ws's default maxPayload
	limit := 0                   // the chat stream sends while OPEN
	switch path {
	case "/ws/herdr":
		limit = -1 // the queue's own 4 MiB
	case "/ws/herdr/screen":
		limit = herdrScreenBuffered
	}
	sock := newHerdrSock(conn, limit)
	defer sock.end()
	var msgs chan string
	var serve func(ctx context.Context)
	switch path {
	case "/ws/herdr":
		leave := s.herdrRT.JoinEvents(herdr.EventsOptions{
			Phone:  q.Get("client") != "desktop",
			Deltas: q.Get("delta") == "1",
			Send:   sock.q.Send,
			Pins:             s.herdrSvc.PinnedTabs,
			PinnedWorkspaces: s.herdrSvc.PinnedWorkspaces,
			Groups:           s.herdrSvc.TabGroups,
			Later:            s.herdrSvc.LaterTabs,
			Done:             s.herdrSvc.DoneTabs,
			SmartCategories:  s.herdrSvc.SmartCategoriesObj,
		})
		defer leave()
	case "/ws/herdr/chat":
		serve = func(ctx context.Context) {
			s.herdrSvc.ServeChat(ctx, q.Get("pane"), q.Get("from"), herdrChatSock{sock})
		}
	default:
		msgs = make(chan string)
		serve = func(ctx context.Context) { s.herdrSvc.ServeScreen(ctx, q.Get("pane"), q.Get("patch") == "1", sock, msgs) }
	}
	if serve != nil {
		sock.wg.Add(1)
		go func() {
			defer sock.wg.Done()
			serve(sock.ctx)
		}()
	}
	sock.keepAlive()
	for {
		typ, data, err := conn.Read(sock.ctx)
		if err != nil {
			return true
		}
		// The screen's size and release requests; binary ones are ignored,
		// and the other sockets read nothing.
		if msgs != nil && typ == websocket.MessageText {
			select {
			case msgs <- string(data):
			case <-sock.ctx.Done():
				return true
			}
		}
	}
}

// herdrSock is one herdr socket's sending side: what is sent waits in a
// queue (bufferedAmount) that one writer empties, in turn.
type herdrSock struct {
	conn   *websocket.Conn
	q      *herdr.EventQueue
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu     sync.Mutex
	code   websocket.StatusCode
	reason string
	closed bool
}

// newHerdrSock starts the writer; limit is the bytes waiting past which a
// message is skipped (0: never; -1: the events socket's 4 MiB).
func newHerdrSock(conn *websocket.Conn, limit int) *herdrSock {
	q := herdr.NewEventQueue()
	if limit >= 0 {
		q = herdr.NewEventQueueLimit(limit)
	}
	ctx, cancel := context.WithCancel(context.Background())
	k := &herdrSock{conn: conn, q: q, ctx: ctx, cancel: cancel}
	k.wg.Add(1)
	go k.write()
	return k
}

func (k *herdrSock) write() {
	defer k.wg.Done()
	for {
		raw, err := k.q.Next(k.ctx)
		if err != nil {
			break
		}
		if k.conn.Write(k.ctx, websocket.MessageText, raw) != nil {
			k.cancel()
			_ = k.conn.CloseNow()
			return
		}
	}
	k.mu.Lock()
	code, reason, closed := k.code, k.reason, k.closed
	k.mu.Unlock()
	if closed && k.ctx.Err() == nil {
		_ = k.conn.Close(code, reason)
	}
	k.cancel()
}

// Send is ws.send (false: skipped).
func (k *herdrSock) Send(msg []byte) bool { return k.q.Send(msg) }

// Close is ws.close: what was sent before goes out first.
func (k *herdrSock) Close(code int, reason string) {
	k.mu.Lock()
	if !k.closed {
		k.closed, k.code, k.reason = true, websocket.StatusCode(code), reason
	}
	k.mu.Unlock()
	k.q.Drain()
}

// keepAlive is index.ts keepAlive: a client that misses a pong is dropped.
func (k *herdrSock) keepAlive() {
	go func() {
		t := time.NewTicker(herdrWSPing)
		defer t.Stop()
		for {
			select {
			case <-k.ctx.Done():
				return
			case <-t.C:
			}
			pctx, pcancel := context.WithTimeout(k.ctx, herdrWSPing)
			err := k.conn.Ping(pctx)
			pcancel()
			if err != nil && k.ctx.Err() == nil {
				k.cancel()
				_ = k.conn.CloseNow()
				return
			}
		}
	}()
}

// end is the socket gone: the stream stops and the writer with it.
func (k *herdrSock) end() {
	k.mu.Lock()
	closing := k.closed
	k.mu.Unlock()
	if !closing {
		k.cancel()
		_ = k.conn.CloseNow()
	}
	k.wg.Wait()
	k.cancel()
	k.q.Close()
}

// herdrChatSock is the chat stream's conn: it sends while OPEN, unskipped.
type herdrChatSock struct{ *herdrSock }

func (c herdrChatSock) Send(msg []byte) { c.herdrSock.Send(msg) }
