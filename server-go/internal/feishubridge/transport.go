package feishubridge

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/cloudstt"
	"github.com/yetone/alma/server-go/internal/feishu"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/memplatform"
	"github.com/yetone/alma/server-go/internal/speechcfg"
)

// G21a: FeishuBot (electron/channels/feishu-bot.ts) here — the lark-cli
// event consumer (`event consume im.message.receive_v1`), its restart
// backoff and health check, the full-message fetch, the mention filter,
// the group history and skipped lines, and the downloads (images, files,
// voice with its transcription). With it the bot runs a whole turn
// without Node: see owned.go.
//
// ALMA_NODE_FS_EVENTS=1 (or any of the brain's G20 switches, or
// nodeChannel()) keeps the bot in Node.
const EnvNodeEvents = "ALMA_NODE_FS_EVENTS"

const (
	healthCheckInterval  = 60 * time.Second
	maxSilence           = 5 * time.Minute
	idleProbeInterval    = 30 * time.Minute
	consumerRestartFirst = 5 * time.Second
	consumerRestartMax   = 60 * time.Second
	skippedMax           = 20
)

// knobs the tests shorten.
var (
	healthEvery = healthCheckInterval
	killGrace   = 3 * time.Second
	whisperURL  = "https://api.openai.com/v1/audio/transcriptions"
)

// logDir is os.tmpdir()/alma-logs.
func logDir() string { return filepath.Join(os.TempDir(), "alma-logs") }

// fileLog is feishu-bot.ts's fileLog: `${ISO} ${msg} ${args…}\n` appended
// to the day's log (and the server log).
func (s *Service) fileLog(logName, msg string, args ...string) {
	now := time.Now().UTC()
	line := now.Format("2006-01-02T15:04:05.000Z") + " " + msg + " " + strings.Join(args, " ") + "\n"
	dir := logDir()
	if err := os.MkdirAll(dir, 0o755); err == nil {
		if f, err := os.OpenFile(filepath.Join(dir, logName+"-"+now.Format("2006-01-02")+".log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			_, _ = f.WriteString(line)
			_ = f.Close()
		}
	}
	if len(args) > 0 {
		s.cfg.Logf("%s %s", msg, strings.Join(args, " "))
	} else {
		s.cfg.Logf("%s", msg)
	}
}

// jsArg is a log argument as fileLog prints it: an object as JSON, the
// rest as String().
func jsArg(v any) string {
	switch v.(type) {
	case *jsonx.Object, []any:
		return jsonx.MarshalString(v)
	}
	return jsonx.ToString(v)
}

// tmpl is `${o[k]}` (undefined when absent).
func tmpl(o *jsonx.Object, k string) string {
	if o == nil {
		return "undefined"
	}
	v, ok := o.Get(k)
	if !ok {
		return "undefined"
	}
	return jsonx.ToString(v)
}

func orStr(v any, alt string) string {
	if jsonx.Truthy(v) {
		return jsonx.ToString(v)
	}
	return alt
}

// consumer is one `event consume` process.
type consumer struct {
	cmd      *exec.Cmd
	stdin    io.Closer
	detached atomic.Bool // stopEventConsumer took its handlers off
	exited   chan struct{}
}

// transport is FeishuBot.
type transport struct {
	b       *Bot
	logName string
	logTag  string

	mu             sync.Mutex
	running        bool
	startedAt      int64 // 0: null
	lastEventTime  int64
	consumer       *consumer
	restartTimer   *time.Timer
	restartDelay   time.Duration
	healthStop     chan struct{}
	failures       int
	lastProbe      int64
	botOpenID      string
	processed      map[string]bool
	processedOrder []string
	skipped        map[string][]*jsonx.Object
	skippedOrder   []string
	blocked        []*jsonx.Object // the allowlist's turned-away senders and groups, latest first
}

func newTransport(b *Bot) *transport {
	t := &transport{b: b, logName: "feishu-bot", logTag: "[FeishuBot]", restartDelay: consumerRestartFirst,
		processed: map[string]bool{}, skipped: map[string][]*jsonx.Object{}}
	if b.platform == "lark" {
		t.logName, t.logTag = "lark-bot", "[LarkBot]"
	}
	return t
}

func (t *transport) log(msg string, args ...string) { t.b.s.fileLog(t.logName, msg, args...) }

func errMsg(err error) string { return err.Error() }

// run is manager.run(args, {cwd, timeoutMs}) under the bot's profile.
func (t *transport) run(args []string, cwd string, timeout time.Duration) (feishu.Result, error) {
	return t.b.s.cfg.CLI.Run(t.b.ctx, append(append([]string{}, t.b.profile...), args...), timeout, cwd, nil)
}

// apiOut is api(method, path, {cwd, output}): the response goes to a file.
func (t *transport) apiOut(method, path, cwd, output string) error {
	res, err := t.run([]string{"api", method, path, "--as", "bot", "--output", output}, cwd, 60*time.Second)
	if err != nil {
		return err
	}
	if res.Code != 0 {
		out := res.Stderr
		if out == "" {
			out = res.Stdout
		}
		return errors.New("lark-cli api " + method + " " + path + " failed: " + chanops.Cut16Lossy(out, 300))
	}
	return nil
}

// apiTimeout is api(method, path, {timeoutMs}).
func (t *transport) apiTimeout(method, path string, timeout time.Duration) (any, error) {
	res, err := t.run([]string{"api", method, path, "--as", "bot"}, "", timeout)
	if err != nil {
		return nil, err
	}
	return feishu.APIResult(res, "api "+method+" "+path)
}

// shortcut is FeishuBot.shortcut.
func (t *transport) shortcut(args []string, cwd string) (any, error) {
	res, err := t.run(args, cwd, 120*time.Second)
	if err != nil {
		return nil, err
	}
	return feishu.APIResult(res, strings.Join(args[:min(2, len(args))], " "))
}

// ── lifecycle ──

// start is FeishuBot.start.
func (t *transport) start() {
	t.mu.Lock()
	if t.running && t.consumer != nil {
		t.mu.Unlock()
		return
	}
	t.running = true
	t.startedAt = nowMS()
	t.mu.Unlock()

	if data, err := t.apiTimeout("GET", "/open-apis/bot/v3/info", 30*time.Second); err != nil {
		t.log(t.logTag+" Failed to get bot info:", errMsg(err))
	} else {
		bot := get(data, "bot")
		if !jsonx.Truthy(bot) {
			bot = data
		}
		if id := get(bot, "open_id"); jsonx.Truthy(id) {
			t.mu.Lock()
			t.botOpenID = jsonx.ToString(id)
			t.mu.Unlock()
			t.log(t.logTag + " Bot info: " + orStr(get(bot, "app_name"), "") + " (open_id: " + jsonx.ToString(id) + ")")
		}
	}
	if t.b.ctx.Err() != nil {
		return
	}
	t.startConsumer()
	t.startHealthCheck()
	t.log(t.logTag + " Started via lark-cli event bus (health check enabled)")
}

// stop is FeishuBot.stop.
func (t *transport) stop() {
	t.mu.Lock()
	t.running = false
	if t.healthStop != nil {
		close(t.healthStop)
		t.healthStop = nil
	}
	t.mu.Unlock()
	<-t.stopConsumer()
	// The event bus daemon (one per app id) would otherwise linger ~30-60 s
	// after its last consumer, outliving Alma on quit (Node bd5050160).
	// Without --force lark-cli refuses while any consumer is still
	// attached, so a bus something else reads from stays up. The bot's
	// context may be cancelled by now: the command gets its own.
	if t.b.s.cfg.CLI != nil {
		ctx, cancel := context.WithTimeout(context.Background(), eventStopTimeout)
		_, _ = t.b.s.cfg.CLI.Run(ctx, append(append([]string{}, t.b.profile...), "event", "stop"), eventStopTimeout, "", nil)
		cancel()
	}
	t.log(t.logTag + " Stopped")
}

// eventStopTimeout is stop()'s `lark-cli event stop` timeoutMs.
const eventStopTimeout = 7 * time.Second

// consumerGiveUp is how long stopEventConsumer's promise waits for the
// consumer to exit before stop() goes on.
const consumerGiveUp = 3500 * time.Millisecond

func (t *transport) isRunning() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.running && (t.consumer != nil || t.restartTimer != nil)
}

// status is getStatus().
func (t *transport) status() *jsonx.Object {
	t.mu.Lock()
	defer t.mu.Unlock()
	ms := func(v int64) any {
		if v == 0 {
			return nil
		}
		return v
	}
	return obj("running", t.running, "startedAt", ms(t.startedAt), "lastEventTime", ms(t.lastEventTime),
		"wsConnected", t.consumer != nil, "consecutiveHealthFailures", t.failures,
		"logFile", filepath.Join(logDir(), t.logName+"-"+time.Now().UTC().Format("2006-01-02")+".log"),
		"blocked", blockedList(t.blocked))
}

func blockedList(bs []*jsonx.Object) []any {
	out := make([]any, len(bs))
	for i, b := range bs {
		out[i] = b
	}
	return out
}

// blockedMax is how many turned-away senders and groups Settings is shown.
const blockedMax = 10

// allowlistAllows is feishuAllowlistAllows (feishu-bot.ts): always with
// allowlistOnly off; with it on, a direct message only from a user in
// allowedUserIds and a group message only in a chat in allowedChatIds
// (Discord: closedai777).
func allowlistAllows(brand any, isGroup bool, chatID, userID string) bool {
	if get(brand, "allowlistOnly") != true {
		return true
	}
	key, id := "allowedUserIds", userID
	if isGroup {
		key, id = "allowedChatIds", chatID
	}
	list, _ := get(brand, key).([]any)
	for _, v := range list {
		if s, ok := v.(string); ok && s == id {
			return true
		}
	}
	return false
}

var mentionPlaceholder = lazyre.New(`@_user_\d+|@_all`)

// noteBlocked keeps the latest turned-away sender or group first, once each.
func (t *transport) noteBlocked(kind, id string, e *event) {
	if id == "" {
		return
	}
	preview := ""
	if typ := orStr(e.messageType, ""); typ == "text" {
		if p, err := jsonx.Parse([]byte(jsonx.ToString(e.content))); err == nil {
			preview = orStr(get(p, "text"), "")
		}
	} else if typ != "" {
		preview = "[" + typ + "]"
	}
	preview = chanops.Cut16Lossy(jsonx.TrimJS(mentionPlaceholder.ReplaceAllString(preview, "")), 60)
	t.mu.Lock()
	defer t.mu.Unlock()
	next := []*jsonx.Object{obj("kind", kind, "id", id, "preview", preview, "at", nowMS())}
	for _, b := range t.blocked {
		if b.Val("kind") == kind && b.Val("id") == id {
			continue
		}
		next = append(next, b)
	}
	if len(next) > blockedMax {
		next = next[:blockedMax]
	}
	t.blocked = next
}

// ── the event consumer ──

func (t *transport) startConsumer() {
	t.mu.Lock()
	running := t.running
	t.mu.Unlock()
	if !running {
		return
	}
	cli := ""
	if t.b.s.cfg.CLI != nil {
		cli = t.b.s.cfg.CLI.Find(t.b.ctx)
	}
	if cli == "" {
		t.log(t.logTag + " lark-cli not found, cannot consume events")
		return
	}
	t.stopConsumer()
	args := append(append([]string{}, t.b.profile...), "event", "consume", "im.message.receive_v1", "--as", "bot", "--quiet")
	cmd := exec.Command(cli, args...)
	isolateConsumer(cmd)
	cmd.Env = feishu.ChildEnv()
	stdin, err1 := cmd.StdinPipe()
	stdout, err2 := cmd.StdoutPipe()
	stderr, err3 := cmd.StderrPipe()
	if err := errors.Join(err1, err2, err3); err != nil {
		t.log(t.logTag+" consumer spawn error:", errMsg(err))
		t.scheduleRestart()
		return
	}
	if err := cmd.Start(); err != nil {
		t.log(t.logTag+" consumer spawn error:", errMsg(err))
		t.scheduleRestart()
		return
	}
	c := &consumer{cmd: cmd, stdin: stdin, exited: make(chan struct{})}
	t.mu.Lock()
	t.consumer = c
	t.mu.Unlock()

	var readers sync.WaitGroup
	readers.Add(2)
	go func() {
		defer readers.Done()
		r := bufio.NewReaderSize(stdout, 64<<10)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return // an unterminated tail is never handled, as in Node
			}
			if c.detached.Load() {
				continue
			}
			t.consumeLine(jsonx.TrimJS(jsonx.DecodeUTF8([]byte(line))))
		}
	}()
	go func() {
		defer readers.Done()
		buf := make([]byte, 64<<10)
		for {
			n, err := stderr.Read(buf)
			if n > 0 && !c.detached.Load() {
				if msg := jsonx.TrimJS(jsonx.DecodeUTF8(buf[:n])); msg != "" {
					t.log(t.logTag+" consumer stderr:", chanops.Cut16Lossy(msg, 500))
				}
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		readers.Wait()
		err := cmd.Wait()
		close(c.exited)
		if c.detached.Load() {
			return
		}
		t.mu.Lock()
		if t.consumer == c {
			t.consumer = nil
		}
		t.mu.Unlock()
		code := "null"
		var ee *exec.ExitError
		if err == nil {
			code = "0"
		} else if errors.As(err, &ee) && ee.ExitCode() >= 0 {
			code = strconv.Itoa(ee.ExitCode())
		}
		t.log(t.logTag + " Event consumer exited with code " + code)
		t.scheduleRestart()
	}()
	t.log(t.logTag + " Event consumer started (im.message.receive_v1)")
}

func (t *transport) consumeLine(line string) {
	if line == "" {
		return
	}
	ev, err := jsonx.Parse([]byte(line))
	if err != nil {
		t.log(t.logTag+" Non-JSON consumer line:", chanops.Cut16Lossy(line, 200))
		return
	}
	// A healthy stream resets the restart backoff.
	t.mu.Lock()
	t.restartDelay = consumerRestartFirst
	t.mu.Unlock()
	t.handleConsumeEvent(ev)
}

func (t *transport) scheduleRestart() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.running || t.restartTimer != nil {
		return
	}
	delay := t.restartDelay
	t.restartDelay = min(t.restartDelay*2, consumerRestartMax)
	t.b.s.fileLog(t.logName, t.logTag+" Restarting event consumer in "+strconv.FormatInt(delay.Milliseconds(), 10)+"ms")
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		t.mu.Lock()
		if t.restartTimer != timer {
			t.mu.Unlock()
			return
		}
		t.restartTimer = nil
		t.mu.Unlock()
		t.startConsumer()
	})
	t.restartTimer = timer
}

// stopConsumer is stopEventConsumer: the pending restart is cancelled and
// the process loses its handlers before SIGTERM (SIGKILL 3 s later), so a
// lingering one cannot feed events in. The channel closes once the
// process exited, or after consumerGiveUp (Node bd5050160's promise: stop()
// awaits it, startEventConsumer does not).
func (t *transport) stopConsumer() <-chan struct{} {
	t.mu.Lock()
	if t.restartTimer != nil {
		t.restartTimer.Stop()
		t.restartTimer = nil
	}
	c := t.consumer
	t.consumer = nil
	t.mu.Unlock()
	done := make(chan struct{})
	if c == nil {
		close(done)
		return done
	}
	c.detached.Store(true)
	terminate(c.cmd.Process)
	go func() {
		select {
		case <-c.exited:
		case <-time.After(killGrace):
			_ = c.cmd.Process.Kill()
		}
		_ = c.stdin.Close()
	}()
	go func() {
		select {
		case <-c.exited:
		case <-time.After(consumerGiveUp):
		}
		close(done)
	}()
	return done
}

// ── health check ──

func (t *transport) startHealthCheck() {
	t.mu.Lock()
	if t.healthStop != nil {
		close(t.healthStop)
	}
	stop := make(chan struct{})
	t.healthStop = stop
	t.failures = 0
	t.mu.Unlock()
	go func() {
		tick := time.NewTicker(healthEvery)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.b.ctx.Done():
				return
			case <-tick.C:
				t.healthTick()
			}
		}
	}()
}

func (t *transport) healthTick() {
	t.mu.Lock()
	if !t.running {
		t.mu.Unlock()
		return
	}
	if t.consumer == nil && t.restartTimer == nil {
		t.mu.Unlock()
		t.log(t.logTag + " Event consumer not running, restarting...")
		t.startConsumer()
		return
	}
	now := nowMS()
	since := t.lastEventTime
	if since == 0 {
		since = t.startedAt
		if since == 0 {
			since = now
		}
	}
	silence := now - since
	if silence < maxSilence.Milliseconds() {
		t.failures = 0
		t.mu.Unlock()
		return
	}
	if t.failures == 0 && now-t.lastProbe < idleProbeInterval.Milliseconds() {
		t.mu.Unlock()
		return
	}
	t.lastProbe = now
	t.mu.Unlock()
	t.log(t.logTag + " No events for " + strconv.FormatInt(jsRound(float64(silence)/1000), 10) + "s, checking connectivity...")
	data, err := t.apiTimeout("GET", "/open-apis/bot/v3/info", 20*time.Second)
	t.mu.Lock()
	if err == nil && (jsonx.Truthy(get(data, "bot")) || jsonx.Truthy(data)) {
		t.failures = 0
		t.mu.Unlock()
		t.log(t.logTag + " Health check passed (API reachable, connection likely idle)")
		return
	}
	t.failures++
	n := t.failures
	t.mu.Unlock()
	if err != nil {
		t.log(t.logTag + " Health check failed: " + errMsg(err) + ", failures=" + strconv.Itoa(n))
	}
	if n >= 3 {
		t.log(t.logTag + " 3 consecutive health check failures, restarting event consumer...")
		t.mu.Lock()
		t.failures = 0
		t.mu.Unlock()
		t.startConsumer()
	}
}

// jsRound is Math.round for a non-negative value.
func jsRound(x float64) int64 { return int64(x + 0.5) }

// ── events ──

// handleConsumeEvent's synchronous half (the clock, the dedupe) runs on
// the reader, as the async function's first await comes after it; the
// rest runs on its own.
func (t *transport) handleConsumeEvent(v any) {
	t.mu.Lock()
	t.lastEventTime = nowMS()
	t.mu.Unlock()
	ev, ok := jsonx.AsObject(v)
	if !ok {
		if v == nil {
			t.log(t.logTag+" Event handling error:", "Cannot read properties of null (reading 'message_id')")
		}
		return
	}
	mid := ev.Val("message_id")
	if !jsonx.Truthy(mid) {
		mid = ev.Val("id")
	}
	if !jsonx.Truthy(mid) {
		return
	}
	messageID := jsonx.ToString(mid)
	eventID := ""
	if e := ev.Val("event_id"); jsonx.Truthy(e) {
		eventID = jsonx.ToString(e)
	} else {
		eventID = messageID + "_" + orStr(ev.Val("timestamp"), "")
	}
	t.mu.Lock()
	dup := t.processed[eventID]
	if !dup {
		t.processed[eventID] = true
		t.processedOrder = append(t.processedOrder, eventID)
		if len(t.processedOrder) > 1000 {
			keep := append([]string(nil), t.processedOrder[len(t.processedOrder)-500:]...)
			t.processed = map[string]bool{}
			for _, k := range keep {
				t.processed[k] = true
			}
			t.processedOrder = keep
		}
	}
	t.mu.Unlock()
	if dup {
		t.log(t.logTag+" Duplicate event ignored:", eventID)
		return
	}
	go t.b.recoverGo("consume event", func() { t.fetchAndHandle(ev, messageID) })
}

// answersUnaddressed is feishuAnswersUnaddressed (feishu-bot.ts): a group in
// noMentionChatIds has every message answered, @ or not (Discord:
// immaculate_moose_46947). The allowlist has already been applied.
func answersUnaddressed(brand any, chatID string) bool {
	list, _ := get(brand, "noMentionChatIds").([]any)
	for _, v := range list {
		if s, ok := v.(string); ok && s == chatID {
			return true
		}
	}
	return false
}

// feishuAtAll is how a group message's text carries @所有人.
const feishuAtAll = "@_all"

// groupAddressed reports whether a group message is for the bot: it @s the
// bot, names Alma, or @s everyone. @所有人 arrives as the bare "@_all"
// placeholder with no entry in mentions, and it includes the bot.
func groupAddressed(ms []mention, botOpenID, text string) bool {
	for _, m := range ms {
		if (botOpenID != "" && m.openID == botOpenID) || m.name == "Alma" {
			return true
		}
	}
	return strings.Contains(strings.ToLower(text), "alma") || strings.Contains(text, feishuAtAll)
}

// mention is one of the message's mentions.
type mention struct {
	key    any // undefined → nil
	hasKey bool
	openID any
	name   any
}

// event is the {sender, message} handleMessageEvent reads.
type event struct {
	senderType  any
	openID      string
	messageID   string
	chatID      any
	chatType    any
	hasChatType bool
	messageType any
	hasType     bool
	content     any
	mentions    []mention
	parentID    any
	rootID      any
	threadID    any
}

func (t *transport) fetchAndHandle(ev *jsonx.Object, messageID string) {
	var e *event
	data, err := t.b.api("GET", "/open-apis/im/v1/messages/"+messageID, nil, nil)
	if err != nil {
		t.log(t.logTag+" Failed to fetch full message, using flattened event:", errMsg(err))
	} else if items, ok := get(data, "items").([]any); ok && len(items) > 0 && jsonx.Truthy(items[0]) {
		item, _ := jsonx.AsObject(items[0])
		e = &event{
			senderType: get(item, "sender", "sender_type"),
			openID:     orStr(get(item, "sender", "id"), orStr(ev.Val("sender_id"), "")),
			messageID:  orStr(item.Val("message_id"), messageID),
			chatID:     ev.Val("chat_id"),
		}
		if c := item.Val("chat_id"); jsonx.Truthy(c) {
			e.chatID = c
		}
		e.chatType, e.hasChatType = ev.Get("chat_type")
		if mt := item.Val("msg_type"); jsonx.Truthy(mt) {
			e.messageType, e.hasType = mt, true
		} else {
			e.messageType, e.hasType = ev.Get("message_type")
		}
		e.content = get(item, "body", "content")
		if e.content == nil {
			e.content = ""
		}
		if ms, ok := item.Val("mentions").([]any); ok {
			for _, m := range ms {
				mo, _ := jsonx.AsObject(m)
				var x mention
				if mo != nil {
					x.key, x.hasKey = mo.Get("key")
					x.openID = mo.Val("id")
					x.name = mo.Val("name")
				}
				e.mentions = append(e.mentions, x)
			}
		}
		e.parentID = item.Val("parent_id")
		e.rootID = item.Val("root_id")
		e.threadID = item.Val("thread_id")
		if !jsonx.Truthy(e.threadID) {
			e.threadID = ev.Val("thread_id")
		}
	}
	if e == nil {
		e = &event{senderType: "user", openID: orStr(ev.Val("sender_id"), ""), messageID: messageID, chatID: ev.Val("chat_id"),
			threadID: ev.Val("thread_id")}
		e.chatType, e.hasChatType = ev.Get("chat_type")
		e.messageType, e.hasType = ev.Get("message_type")
		e.content = ev.Val("content")
		if e.content == nil {
			e.content = ""
		}
	}
	t.handleMessageEvent(e)
}

var fileExtRe = lazyre.New(`^[a-z0-9]{1,8}$`)

func undef(v any, present bool) string {
	if !present {
		return "undefined"
	}
	return jsonx.ToString(v)
}

func (t *transport) handleMessageEvent(e *event) {
	t.mu.Lock()
	t.lastEventTime = nowMS()
	botOpenID := t.botOpenID
	t.mu.Unlock()

	content := jsonx.ToString(e.content)
	t.log(t.logTag + " Received message: type=" + undef(e.messageType, e.hasType) + ", chatType=" + undef(e.chatType, e.hasChatType) +
		", chatId=" + undef(e.chatID, e.chatID != nil) + ", content=" + chanops.Cut16Lossy(content, 200))
	if e.senderType == "app" {
		return
	}
	userID := e.openID
	chatID := ""
	if e.chatID != nil {
		chatID = jsonx.ToString(e.chatID)
	}
	messageID := e.messageID
	isGroup := e.chatType == "group"

	// The allowlist turns a message away before anything of it is
	// downloaded or kept in the group's history.
	if !allowlistAllows(get(t.b.settings(), t.b.platform), isGroup, chatID, userID) {
		kind, id := "user", userID
		if isGroup {
			kind, id = "group", chatID
		}
		t.noteBlocked(kind, id, e)
		t.log(t.logTag + " Not on the allowlist, ignored: " + kind + " " + id)
		return
	}

	text := ""
	var imagePaths []string
	raw := content
	if !jsonx.Truthy(e.content) {
		raw = "{}"
	}
	parsed, perr := jsonx.Parse([]byte(raw))
	c, isObj := jsonx.AsObject(parsed)
	if perr != nil || parsed == nil {
		text = orStr(e.content, "")
	} else {
		if !isObj {
			c = jsonx.NewObject()
		}
		switch e.messageType {
		case "text":
			text = orStr(c.Val("text"), "")
		case "image":
			key := c.Val("image_key")
			t.log(t.logTag + " Image message received, image_key=" + tmpl(c, "image_key"))
			if jsonx.Truthy(key) {
				p := t.download(jsonx.ToString(key), messageID, "image", "jpg")
				t.log(t.logTag + " Image downloaded: " + nullStr(p))
				if p != "" {
					imagePaths = append(imagePaths, p)
				}
			}
			text = "[图片]"
		case "file":
			key := c.Val("file_key")
			orig := orStr(c.Val("file_name"), "file")
			t.log(t.logTag + " File message received, file_key=" + tmpl(c, "file_key") + ", name=" + orig)
			ext := ""
			if strings.Contains(orig, ".") {
				ext = strings.ToLower(orig[strings.LastIndex(orig, ".")+1:])
			}
			if ext == "" || !fileExtRe.MatchString(ext) {
				ext = "bin"
			}
			p := ""
			if jsonx.Truthy(key) {
				p = t.download(jsonx.ToString(key), messageID, "file", ext)
				t.log(t.logTag + " File downloaded: " + nullStr(p))
			}
			if p != "" {
				text = "[用户发来一个文件「" + orig + "」，已保存到本地: " + p + "（可用工具读取/分析其内容）]"
			} else {
				text = "[文件: " + orig + "]"
			}
		case "audio":
			key := c.Val("file_key")
			t.log(t.logTag + " Audio message received, file_key=" + tmpl(c, "file_key") + ", duration=" + tmpl(c, "duration"))
			p, transcript := "", ""
			if jsonx.Truthy(key) {
				p = t.download(jsonx.ToString(key), messageID, "file", "opus")
				if p != "" {
					transcript = t.transcribe(p)
					shown := "(failed)"
					if transcript != "" {
						shown = chanops.Cut16Lossy(transcript, 100)
					}
					t.log(t.logTag + " Audio transcription: " + shown)
				}
			}
			switch {
			case transcript != "":
				text = "[语音] " + transcript
			case p != "":
				text = "[用户发来一条语音消息，音频已保存到本地: " + p + "（whisper 转写不可用，可用工具自行转写分析）]"
			default:
				text = "[语音消息（音频下载失败）]"
			}
		case "post":
			pt, keys := extractPostContent(c)
			text = pt
			for _, k := range keys {
				t.log(t.logTag + " Post image found, image_key=" + k)
				p := t.download(k, messageID, "image", "jpg")
				t.log(t.logTag + " Post image downloaded: " + nullStr(p))
				if p != "" {
					imagePaths = append(imagePaths, p)
				}
			}
			if text == "" && len(imagePaths) > 0 {
				text = "[图片]"
			}
		default:
			text = "[" + undef(e.messageType, e.hasType) + "]"
		}
	}

	topicID := ""
	if s, ok := e.threadID.(string); ok {
		topicID = s
	}
	if isGroup {
		addressed := groupAddressed(e.mentions, botOpenID, text) || answersUnaddressed(get(t.b.settings(), t.b.platform), chatID)
		if !addressed && text != "" && t.b.s.cfg.ResolveGroupBot != nil {
			if _, _, _, ok := t.b.s.cfg.ResolveGroupBot(t.b.ctx, t.b.platform, chatID, text); ok {
				addressed = true
			}
		}
		for _, m := range e.mentions {
			text = jsonx.TrimJS(strings.Replace(text, undef(m.key, m.hasKey), "", 1))
		}
		if strings.Contains(text, feishuAtAll) {
			text = jsonx.TrimJS(strings.ReplaceAll(text, feishuAtAll, ""))
		}
		senderName := userID
		for _, m := range e.mentions {
			if s, ok := m.openID.(string); ok && s == userID {
				if jsonx.Truthy(m.name) {
					senderName = jsonx.ToString(m.name)
				}
				break
			}
		}
		line := text
		if line == "" {
			line = "[media]"
		}
		t.b.ledger.add(chatID, obj("from", senderName, "text", chanops.Cut16Lossy(line, 500), "isBot", false, "messageId", messageID, "userId", userID))
		if !addressed {
			t.mu.Lock()
			if _, ok := t.skipped[chatID]; !ok {
				t.skippedOrder = append(t.skippedOrder, chatID)
			}
			list := append(t.skipped[chatID], obj("from", senderName, "text", line, "isBot", false, "timestamp", nowMS()))
			if len(list) > skippedMax {
				list = list[len(list)-skippedMax:]
			}
			t.skipped[chatID] = list
			t.mu.Unlock()
			return
		}
		text = "[From: " + memplatform.SenderName(senderName) + " [id:" + userID + "] [msg:" + messageID + "]] " + text
	} else {
		text = "[msg:" + messageID + "] " + text
	}

	if strings.HasPrefix(text, "/") || strings.HasPrefix(text, "!") {
		cmd := jsonx.TrimJS(cmdPrefixRe.ReplaceAllString(text, ""))
		if strings.HasPrefix(cmd, "/") || strings.HasPrefix(cmd, "!") {
			rest := cmd[1:]
			command, args := rest, ""
			if i := strings.Index(rest, " "); i > 0 {
				command, args = rest[:i], jsonx.TrimJS(rest[i+1:])
			}
			t.b.handleCommand(chatID, userID, strings.ToLower(command), args, isGroup)
			return
		}
	}

	replyTo := ""
	if jsonx.Truthy(e.parentID) {
		replyTo = jsonx.ToString(e.parentID)
	} else if jsonx.Truthy(e.rootID) {
		replyTo = jsonx.ToString(e.rootID)
	}
	if replyTo != "" {
		for _, m := range t.b.ledger.recent(chatID, groupHistoryMax) {
			if m.Val("messageId") != replyTo {
				continue
			}
			if v := m.Val("text"); jsonx.Truthy(v) {
				text = text + "\n\n[Replying to " + tmpl(m, "from") + "'s message: \"" + jsonx.ToString(v) + "\"]"
			}
			break
		}
	}
	var paths any
	if len(imagePaths) > 0 {
		paths = imagePaths
	}
	if !isGroup {
		topicID = ""
	}
	t.b.handleMessage(inboundMessage{
		chatID: chatID, userID: userID, text: text, userMessageID: messageID, imagePaths: paths,
		isGroup: isGroup, replyToMessageID: replyTo, topicID: topicID,
	})
}

var cmdPrefixRe = lazyre.New(`^\[.*?\]` + "[" + jsSpace + "]*")

func nullStr(p string) string {
	if p == "" {
		return "null"
	}
	return p
}

// extractPostContent is the rich-text post's text and image keys.
func extractPostContent(c *jsonx.Object) (string, []string) {
	var parts, keys []string
	if v := c.Val("title"); jsonx.Truthy(v) {
		parts = append(parts, jsonx.ToString(v))
	}
	if lines, ok := c.Val("content").([]any); ok {
		for _, line := range lines {
			items, ok := line.([]any)
			if !ok {
				continue
			}
			for _, it := range items {
				o, _ := jsonx.AsObject(it)
				if o == nil {
					continue
				}
				switch o.Val("tag") {
				case "text", "a":
					if v := o.Val("text"); jsonx.Truthy(v) {
						parts = append(parts, jsonx.ToString(v))
					}
				case "at":
					if o.Val("user_id") == "all" {
						parts = append(parts, feishuAtAll)
					} else if v := o.Val("user_name"); jsonx.Truthy(v) {
						parts = append(parts, "@"+jsonx.ToString(v))
					}
				case "img":
					if v := o.Val("image_key"); jsonx.Truthy(v) {
						keys = append(keys, jsonx.ToString(v))
					}
				}
			}
		}
	}
	return jsonx.TrimJS(strings.Join(parts, " ")), keys
}

// ── media ──

func mediaDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "alma", "groups", "media"), nil
}

// download is downloadMessageResource: the message's resource through
// lark-cli, an image falling back to the image API ("" for none).
func (t *transport) download(fileKey, messageID, typ, ext string) string {
	dir, err := mediaDir()
	if err == nil {
		err = os.MkdirAll(dir, 0o755)
	}
	if err != nil {
		t.log(t.logTag+" Resource download error:", errMsg(err))
		return ""
	}
	name := t.b.platform + "_" + strconv.FormatInt(nowMS(), 10) + "_" + fileKey + "." + ext
	local := filepath.Join(dir, name)
	if messageID != "" {
		_, err := t.shortcut([]string{"im", "+messages-resources-download", "--message-id", messageID, "--file-key", fileKey,
			"--type", typ, "--output", name, "--as", "bot"}, dir)
		if err != nil {
			t.log(t.logTag+" message-resource download failed:", errMsg(err))
		} else if exists(local) {
			return local
		}
	}
	if typ == "image" {
		if err := t.apiOut("GET", "/open-apis/im/v1/images/"+fileKey, dir, name); err != nil {
			t.log(t.logTag+" Resource download error:", errMsg(err))
			return ""
		}
		if exists(local) {
			return local
		}
	}
	return ""
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// transcribe is transcribeAudio: the local whisper model when one is
// downloaded (Node's, through the bridge: whisper runs in its process),
// else OpenAI's whisper-1 with the first OpenAI provider's key ("" for
// none).
func (t *transport) transcribe(audioPath string) string {
	if !exists(audioPath) {
		return ""
	}
	if text := t.transcribeLocal(audioPath); text != "" {
		return text
	}
	key := t.b.whisperKey()
	if key == "" || t.b.s.cfg.Fetch == nil {
		return ""
	}
	audio, err := os.ReadFile(audioPath)
	if err != nil {
		t.log(t.logTag+" transcribeAudio error:", errMsg(err))
		return ""
	}
	body, ctype := multipartWhisper(audio)
	ctx, cancel := context.WithTimeout(t.b.ctx, 5*time.Minute)
	defer cancel()
	status, resp, err := t.b.s.cfg.Fetch(ctx, whisperURL, [][2]string{{"Authorization", "Bearer " + key}, {"Content-Type", ctype}}, body)
	if err != nil {
		t.log(t.logTag+" transcribeAudio error:", errMsg(err))
		return ""
	}
	if status < 200 || status > 299 {
		return ""
	}
	v, err := jsonx.Parse(resp)
	if err != nil {
		t.log(t.logTag+" transcribeAudio error:", "Unexpected token in JSON")
		return ""
	}
	if s, ok := get(v, "text").(string); ok {
		return jsonx.TrimJS(s)
	}
	return ""
}

// transcribeLocal asks Node's whisper when the settings' model is
// downloaded (whisper.cpp lives in Node's process), or when a cloud speech
// provider is picked, which Node's transcribe-local runs first.
func (t *transport) transcribeLocal(audioPath string) string {
	model := "base"
	st := t.b.settings()
	if st != nil {
		if m := get(st, "whisper", "model"); jsonx.Truthy(m) {
			model = jsonx.ToString(m)
		}
	}
	cloud := speechcfg.CloudSTT(st) != ""
	args := obj("path", audioPath)
	if cloud && t.b.s.cfg.STT != nil {
		// The cloud speech provider runs here unless this port does not run
		// it; past it, Node's step is only the local whisper.
		ctx, cancel := context.WithTimeout(t.b.ctx, 5*time.Minute)
		out, err := t.b.s.cfg.STT.TranscribeFile(ctx, audioPath)
		cancel()
		switch {
		case errors.Is(err, cloudstt.ErrDefer):
		case err != nil:
			t.log(t.logTag+" Speech provider failed, falling back:", errMsg(err))
			fallthrough
		default:
			if out != nil && out.Text != "" {
				return out.Text
			}
			cloud = false
			args.Set("skipCloud", true)
		}
	}
	if !cloud && (t.b.s.cfg.DataDir == "" || !exists(filepath.Join(t.b.s.cfg.DataDir, "whisper_models", "ggml-"+model+".bin"))) {
		return ""
	}
	v, err := t.b.call("transcribe-local", args)
	if err != nil {
		t.log(t.logTag+" Local STT failed, trying remote:", errMsg(err))
		return ""
	}
	s, _ := get(v, "text").(string)
	return s
}

// ── group status (the heartbeat's patrol) ──

// groupStatus is getGroupChatStatus().
func (t *transport) groupStatus() []any {
	view := t.b.ledger.view("", false)
	hist := map[string][]any{}
	var order []string
	seen := map[string]bool{}
	if hs, ok := view.Val("history").([]any); ok {
		for _, e := range hs {
			pair, _ := e.([]any)
			if len(pair) == 2 {
				id := jsonx.ToString(pair[0])
				msgs, _ := pair[1].([]any)
				hist[id] = msgs
				if !seen[id] {
					seen[id] = true
					order = append(order, id)
				}
			}
		}
	}
	last := map[string]any{}
	if rs, ok := view.Val("lastBotReply").([]any); ok {
		for _, e := range rs {
			if pair, _ := e.([]any); len(pair) == 2 {
				last[jsonx.ToString(pair[0])] = pair[1]
			}
		}
	}
	t.mu.Lock()
	skipped := map[string]int{}
	for _, id := range t.skippedOrder {
		if list, ok := t.skipped[id]; ok {
			skipped[id] = len(list)
			if !seen[id] {
				seen[id] = true
				order = append(order, id)
			}
		}
	}
	t.mu.Unlock()
	now := float64(nowMS())
	out := []any{}
	for _, id := range order {
		h := hist[id]
		recent := h
		if len(recent) > 10 {
			recent = recent[len(recent)-10:]
		}
		var lastReply any
		if r := last[id]; jsonx.Truthy(r) {
			lastReply = r
		}
		var lastMsg any
		if len(h) > 0 {
			lastMsg = get(h[len(h)-1], "timestamp")
		}
		mins := func(v any) any {
			if !jsonx.Truthy(v) {
				return nil
			}
			return int64((now - jsonx.ToNumber(v)) / 60000)
		}
		out = append(out, obj("chatId", id, "platform", t.b.platform, "skippedCount", skipped[id],
			"recentMessages", append([]any{}, recent...), "lastBotReply", lastReply,
			"minutesSinceLastBotReply", mins(lastReply), "minutesSinceLastMessage", mins(lastMsg)))
	}
	return out
}

// clearSkipped is clearSkippedMessages.
func (t *transport) clearSkipped(chatID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.skipped[chatID]; !ok {
		return
	}
	delete(t.skipped, chatID)
	for i, id := range t.skippedOrder {
		if id == chatID {
			t.skippedOrder = append(t.skippedOrder[:i:i], t.skippedOrder[i+1:]...)
			break
		}
	}
}
