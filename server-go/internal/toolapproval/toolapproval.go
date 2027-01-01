// Package toolapproval is electron/tool-approval.ts in Go: the pending tool
// approvals (Bash commands, run_script, ACP agents' permission requests),
// their timeouts and the "Always Allow" grants. A turn asks; the card reaches
// the native app and the phones over /ws/handoff/tool-approvals;
// GET/POST /api/handoff/tool-approvals list and answer what is pending.
// Requests are keyed by requestId and may be pending concurrently.
//
// Node's tools ask through ServeNode (POST /__alma_go/tool-approvals-node,
// ALMA_GO_TOOL_APPROVAL_URL); Go's ACP agents call Request directly. A
// thread's grants are kept in tool_approval_grants as well, as Node's are,
// so they outlive a restart; threadless grants live in memory only.
package toolapproval

import (
	"context"
	"crypto/rand"
	"database/sql"
	"log"
	"maps"
	"math/big"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/userwait"
)

// Group is the router group that hands the approvals to Go. The kill switch
// ALMA_NODE_TOOL_APPROVAL=1 leaves them to Node as well (Enabled).
const Group = "tool-approvals"

// Enabled reports whether Go holds the approvals, given the router group's
// switch.
func Enabled(group bool) bool { return group && os.Getenv("ALMA_NODE_TOOL_APPROVAL") != "1" }

const (
	maxTimeout = 120 * time.Second
	// defaultTimeout is DEFAULT_APPROVAL_TIMEOUT_MS: a day, so a long task
	// waits for its user (the turn's clocks stop meanwhile, userwait).
	defaultTimeout = 24 * time.Hour
	maxReason      = 800 // UTF-16 code units
)

// Input is ToolApprovalRequestInput as JSON carries it: a nil field was
// undefined (absent). Aborted is an abortSignal that had already fired.
type Input struct {
	fields  *jsonx.Object
	Aborted bool
}

// InputFrom reads an input object as Node's request body carries it.
func InputFrom(o *jsonx.Object) Input {
	if o == nil {
		o = jsonx.NewObject()
	}
	return Input{fields: o}
}

func (in Input) val(k string) any {
	if in.fields == nil {
		return nil
	}
	return in.fields.Val(k)
}

func (in Input) has(k string) (any, bool) {
	if in.fields == nil {
		return nil, false
	}
	return in.fields.Get(k)
}

func (in Input) metadata() *jsonx.Object {
	m, _ := jsonx.AsObject(in.val("metadata"))
	return m
}

func (in Input) threadID() (string, bool) {
	s, ok := in.val("threadId").(string)
	return s, ok && s != ""
}

// Decision is ToolApprovalDecision.
type Decision struct {
	RequestID  string
	Approved   bool
	Reason     string // approved | rejected | timeout | no-window | aborted
	Action     string // allow_once | allow_always | deny | deny_with_reason
	DenyReason *string
}

// JSON is the decision as Node's object, key for key.
func (d Decision) JSON() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("requestId", d.RequestID)
	o.Set("approved", d.Approved)
	o.Set("reason", d.Reason)
	o.Set("action", d.Action)
	if d.DenyReason != nil {
		o.Set("denyReason", *d.DenyReason)
	}
	return o
}

type entry struct {
	seq     uint64
	request *jsonx.Object
	thread  string // the thread that asked, which a grant is kept on
	keys    []string
	done    chan Decision
	timer   *time.Timer
}

// Dispatcher holds the pending approvals and the grants.
type Dispatcher struct {
	// DB is the app database the skip checks read (settings, channel
	// mappings, cron threads); nil skips none of them.
	DB func() *sql.DB
	// OtherWaits is another card the "waiting" op counts (the server's
	// AskUserQuestion cards); nil counts only these.
	OtherWaits func(threadID string) bool
	// Phones is whether a phone is paired that can answer a card later
	// (its push opens the conversation): with no window or app listening
	// now, the card then waits for it instead of being denied at once — a
	// headless alma-server's only screen is the phone (Discord: dalek).
	// nil: no phone.
	Phones func() bool
	// ShownThread is the thread a card is shown under, where that is not
	// the thread that asked (a bot room member's hidden lane asks in its
	// room). nil: the thread that asked.
	ShownThread func(threadID string) string
	// Notify pushes a card that was just raised to the paired phones (the
	// phone's notification); it must not block. nil sends none.
	Notify func(request *jsonx.Object)

	mu        sync.Mutex
	pending   map[string]*entry
	grants    map[string]bool
	seq       uint64
	listeners map[uint64]func([]byte)
	nextL     uint64

	// emitMu orders a request's show before its resolved for every listener.
	emitMu sync.Mutex

	waits userwait.Tracker

	now func() time.Time
}

// Subscribe adds a transport listener; it receives each event's JSON and
// must not block. The return removes it.
func (d *Dispatcher) Subscribe(fn func(event []byte)) func() {
	d.mu.Lock()
	if d.listeners == nil {
		d.listeners = map[uint64]func([]byte){}
	}
	d.nextL++
	id := d.nextL
	d.listeners[id] = fn
	d.mu.Unlock()
	return func() {
		d.mu.Lock()
		delete(d.listeners, id)
		d.mu.Unlock()
	}
}

// SubscribeWithSnapshot adds a transport listener and returns the show
// events of the requests pending at that moment, oldest first. Both happen
// under one lock: a request raised after the snapshot reaches the listener,
// a resolved one is in neither. A request raised just before the snapshot
// can be in both, which clients keyed by requestId take as an update.
func (d *Dispatcher) SubscribeWithSnapshot(fn func(event []byte)) (snapshot [][]byte, unsub func()) {
	d.mu.Lock()
	if d.listeners == nil {
		d.listeners = map[uint64]func([]byte){}
	}
	d.nextL++
	id := d.nextL
	d.listeners[id] = fn
	es := make([]*entry, 0, len(d.pending))
	for _, e := range d.pending {
		es = append(es, e)
	}
	sort.Slice(es, func(i, j int) bool { return es[i].seq < es[j].seq })
	snapshot = make([][]byte, 0, len(es))
	for _, e := range es {
		ev := jsonx.NewObject()
		ev.Set("type", "show")
		ev.Set("request", e.request)
		snapshot = append(snapshot, jsonx.Marshal(ev))
	}
	d.mu.Unlock()
	return snapshot, func() {
		d.mu.Lock()
		delete(d.listeners, id)
		d.mu.Unlock()
	}
}

func (d *Dispatcher) emit(event *jsonx.Object, still func() bool) {
	d.emitMu.Lock()
	defer d.emitMu.Unlock()
	d.mu.Lock()
	if still != nil && !still() {
		d.mu.Unlock()
		return
	}
	ids := make([]uint64, 0, len(d.listeners))
	for id := range d.listeners {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	fns := make([]func([]byte), 0, len(ids))
	for _, id := range ids {
		fns = append(fns, d.listeners[id])
	}
	d.mu.Unlock()
	b := jsonx.Marshal(event)
	for _, fn := range fns {
		fn(b)
	}
}

func (d *Dispatcher) clock() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

const base36 = "0123456789abcdefghijklmnopqrstuvwxyz"

// newRequestID is createRequestId: tool-approval-<ms>-<8 base36 chars>.
func (d *Dispatcher) newRequestID() string {
	var sb strings.Builder
	sb.WriteString("tool-approval-")
	sb.WriteString(strconv.FormatInt(d.clock().UnixMilli(), 10))
	sb.WriteByte('-')
	for i := 0; i < 8; i++ {
		n, err := rand.Int(rand.Reader, big.NewInt(36))
		if err != nil {
			sb.WriteByte('0')
			continue
		}
		sb.WriteByte(base36[n.Int64()])
	}
	return sb.String()
}

// timeoutOf is normalizeTimeoutMs.
func timeoutOf(v any) time.Duration {
	f, ok := v.(float64)
	if !ok || f != f || f <= 0 || f > 1e300 {
		return defaultTimeout
	}
	t := time.Duration(f * float64(time.Millisecond))
	if t > maxTimeout {
		return maxTimeout
	}
	return t
}

// utf16Prefix is s.slice(0, n) counted in UTF-16 code units. A cut inside a
// surrogate pair keeps the whole character out (JS keeps a lone surrogate,
// which JSON would carry as U+FFFD).
func utf16Prefix(s string, n int) string {
	units := 0
	for i, r := range s {
		w := 1
		if r >= 0x10000 {
			w = 2
		}
		if units+w > n {
			return s[:i]
		}
		units += w
	}
	return s
}

// sanitizeReason is sanitizeReasonText: nil when there is none.
func sanitizeReason(v any) *string {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	s = jsonx.TrimJS(s)
	if s == "" {
		return nil
	}
	s = utf16Prefix(s, maxReason)
	return &s
}

// jsLower is String.prototype.toLowerCase where it matters for comparing
// with ASCII: JS turns U+0130 into "i̇", Go into "i".
func jsLower(s string) string {
	if strings.ContainsRune(s, 'İ') {
		s = strings.ReplaceAll(s, "İ", "i̇")
	}
	return strings.ToLower(s)
}

// destructiveBashRes is DESTRUCTIVE_BASH: commands a thread's Always Allow
// never covers (Discord: flydreamu2).
var destructiveBashRes = []*lazyre.Regexp{
	lazyre.New(`\brm\s+(?:[^;&|\n]*\s)?(?:-[a-zA-Z]*[rRf]|--recursive|--force)`),
	lazyre.New(`\bfind\b[^;&|\n]*\s-delete\b`),
	lazyre.New(`\bgit\s+(?:[^;&|\n]*\s)?(?:reset\s+(?:[^;&|\n]*\s)?--hard|clean\s+(?:[^;&|\n]*\s)?-[a-zA-Z]*[fdxX]|push\s+(?:[^;&|\n]*\s)?(?:--force|-f\b)|branch\s+(?:[^;&|\n]*\s)?-D\b)`),
	lazyre.New(`\b(?:sudo|shred|mkfs(?:\.[a-z0-9]+)?)\b`),
	lazyre.New(`\bdd\s+[^;&|\n]*\bof=`),
	lazyre.New(`\b(?:rmtree|rimraf)\b`),
}

// destructiveBash is isDestructiveBashCommand.
func destructiveBash(command string) bool {
	for _, re := range destructiveBashRes {
		if re.MatchString(command) {
			return true
		}
	}
	return false
}

// policyKeys is buildAlwaysAllowPolicyKeys.
func policyKeys(in Input) []string {
	scope := "thread:global"
	if t := in.val("threadId"); jsonx.Truthy(t) {
		scope = "thread:" + jsonx.ToString(t)
	}
	source, _ := in.val("source").(string)
	meta := in.metadata()
	str := func(k string) string {
		if meta == nil {
			return ""
		}
		s, _ := meta.Val(k).(string)
		return jsonx.TrimJS(s)
	}
	var keys []string
	switch source {
	case "bash":
		c := str("command")
		if c != "" {
			keys = append(keys, source+":"+scope+":command:"+c)
		}
		if !destructiveBash(c) {
			keys = append(keys, source+":"+scope+":all")
		}
	case "acp":
		s := str("kind")
		if s == "" {
			s = str("toolName")
		}
		if s != "" {
			keys = append(keys, source+":"+scope+":tool:"+s)
		}
		keys = append(keys, source+":"+scope+":all")
	case "ptc":
		keys = append(keys, source+":"+scope+":all")
	}
	return keys
}

// skipsForChannelSource is shouldSkipApprovalForChannelSource.
func skipsForChannelSource(in Input) bool {
	meta := in.metadata()
	if meta == nil {
		return false
	}
	s, _ := meta.Val("source").(string)
	s = jsonx.TrimJS(jsLower(s))
	switch {
	case s == "":
		return false
	case strings.HasPrefix(s, "telegram"):
		return true
	}
	switch s {
	case "discord", "feishu", "lark", "dingtalk", "weixin", "cron", "heartbeat", "dispatch", "routed":
		return true
	}
	return false
}

func channelPlatform(p string) bool {
	switch p {
	case "telegram", "discord", "feishu", "lark", "dingtalk", "weixin":
		return true
	}
	return false
}

// skipsGlobally is shouldSkipApprovalGlobally: settings
// security.autoApproveToolRequests === true.
func skipsGlobally(db *sql.DB) bool { return AutoApproveOn(storedSettings(db)) }

// storedSettings is the settings object in the database, nil without one.
func storedSettings(db *sql.DB) *jsonx.Object {
	if db == nil {
		return nil
	}
	var data string
	if err := db.QueryRow(`SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&data); err != nil {
		return nil
	}
	v, err := jsonx.Parse([]byte(data))
	if err != nil {
		return nil
	}
	s, _ := jsonx.AsObject(v)
	return s
}

// skipsForTrustedWorkspace is shouldSkipApprovalForTrustedWorkspace: the
// thread's project, or the project its worktree came from, is in
// security.trustedWorkspaceIds (X: @fukui_wuzhi).
func skipsForTrustedWorkspace(db *sql.DB, tid string) bool {
	var data string
	if err := db.QueryRow(`SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&data); err != nil {
		return false
	}
	v, err := jsonx.Parse([]byte(data))
	if err != nil {
		return false
	}
	s, ok := jsonx.AsObject(v)
	if !ok {
		return false
	}
	sec, ok := jsonx.AsObject(s.Val("security"))
	if !ok {
		return false
	}
	ids, ok := sec.Val("trustedWorkspaceIds").([]any)
	if !ok || len(ids) == 0 {
		return false
	}
	trusted := map[string]bool{}
	for _, id := range ids {
		if s, ok := id.(string); ok && s != "" {
			trusted[s] = true
		}
	}
	var ws, parent sql.NullString
	if err := db.QueryRow(`SELECT workspace_id FROM chat_threads WHERE id = ?`, tid).Scan(&ws); err != nil || !ws.Valid || ws.String == "" {
		return false
	}
	if trusted[ws.String] {
		return true
	}
	if err := db.QueryRow(`SELECT parent_workspace_id FROM workspaces WHERE id = ?`, ws.String).Scan(&parent); err != nil {
		return false
	}
	return parent.Valid && trusted[parent.String]
}

// skipsForThread is shouldSkipApprovalForThread: the thread's active
// channel mapping decides; without one, any mapping (inactive included).
func skipsForThread(db *sql.DB, tid string) bool {
	var p string
	err := db.QueryRow(`SELECT platform FROM channel_mappings WHERE thread_id = ? AND is_active = 1 AND COALESCE(attached, 0) = 0 LIMIT 1`, tid).Scan(&p)
	if err == nil {
		return channelPlatform(p)
	}
	if err != sql.ErrNoRows {
		return false
	}
	if err := db.QueryRow(`SELECT platform FROM channel_mappings WHERE thread_id = ? AND COALESCE(attached, 0) = 0 LIMIT 1`, tid).Scan(&p); err != nil {
		return false
	}
	return channelPlatform(p)
}

// skipsForCronThread is shouldSkipApprovalForCronThread. drizzle parses the
// thread's JSON columns, and one that does not parse throws (false).
func skipsForCronThread(db *sql.DB, tid string) bool {
	var title, tools, skills, meta sql.NullString
	if err := db.QueryRow(`SELECT title, tools, skill_ids, metadata FROM chat_threads WHERE id = ?`, tid).Scan(&title, &tools, &skills, &meta); err != nil {
		return false
	}
	var m any
	for i, c := range []sql.NullString{tools, skills, meta} {
		if !c.Valid {
			continue
		}
		b := []byte(c.String)
		if !utf8.Valid(b) {
			b = []byte(jsonx.DecodeUTF8(b))
		}
		v, err := jsonx.Parse(b)
		if err != nil {
			return false
		}
		if i == 2 {
			m = v
		}
	}
	if o, ok := jsonx.AsObject(m); ok && jsonx.Truthy(o.Val("isCron")) {
		return true
	}
	return title.Valid && strings.HasPrefix(title.String, "⏰ Cron:")
}

// headlessPolicy is the headless server's ALMA_TOOL_APPROVAL: auto (the
// default) approves, deny refuses, ask falls through to the cards. The Go
// server always runs headless.
func headlessPolicy() string {
	if p := os.Getenv("ALMA_TOOL_APPROVAL"); p != "" {
		return p
	}
	return "auto"
}

// Decide is approvalWithoutAsking: the decision a request gets without
// a card (the headless policy, the skips, a grant), ok false when someone
// would be asked.
func (d *Dispatcher) Decide(in Input) (Decision, bool) {
	quick := func(approved bool, reason, action string) (Decision, bool) {
		return Decision{RequestID: d.newRequestID(), Approved: approved, Reason: reason, Action: action}, true
	}
	if p := headlessPolicy(); p != "ask" {
		if p == "deny" {
			return quick(false, "rejected", "deny")
		}
		return quick(true, "approved", "allow_once")
	}
	var db *sql.DB
	if d.DB != nil {
		db = d.DB()
	}
	tid, hasTID := in.threadID()
	meta := in.metadata()
	switch {
	case db != nil && skipsGlobally(db),
		meta != nil && meta.Val("isSubagent") == true,
		skipsForChannelSource(in),
		db != nil && hasTID && skipsThread(db, tid):
		return quick(true, "approved", "allow_once")
	}
	keys := policyKeys(in)
	// A request of no chat has no mode of its own: the default is its mode.
	if !hasTID && defaultMode(db) == ModeBypass {
		return quick(true, "approved", "allow_once")
	}
	// The chat's own permission mode (mode.go), then what it was allowed.
	if hasTID && d.modeAllows(db, tid, keys) {
		return quick(true, "approved", "allow_once")
	}
	if d.granted(db, hasTID, keys) {
		return quick(true, "approved", "allow_always")
	}
	return Decision{}, false
}

// skipsThread is whether a thread's tools never ask whatever they are: a
// channel's, a routine's, a trusted project's.
func skipsThread(db *sql.DB, tid string) bool {
	return skipsForThread(db, tid) || skipsForCronThread(db, tid) || skipsForTrustedWorkspace(db, tid)
}

// granted is hasGrant: a grant in memory, else one a thread kept in the
// database (then remembered).
func (d *Dispatcher) granted(db *sql.DB, hasTID bool, keys []string) bool {
	d.mu.Lock()
	for _, k := range keys {
		if d.grants[k] {
			d.mu.Unlock()
			return true
		}
	}
	d.mu.Unlock()
	if db == nil || !hasTID || len(keys) == 0 {
		return false
	}
	q := `SELECT 1 FROM tool_approval_grants WHERE policy_key IN (?` + strings.Repeat(", ?", len(keys)-1) + `) LIMIT 1`
	args := make([]any, len(keys))
	for i, k := range keys {
		args[i] = k
	}
	var one int
	if err := db.QueryRow(q, args...).Scan(&one); err != nil {
		return false
	}
	d.mu.Lock()
	if d.grants == nil {
		d.grants = map[string]bool{}
	}
	for _, k := range keys {
		d.grants[k] = true
	}
	d.mu.Unlock()
	return true
}

// persistGrants is persistGrants: a thread's Always Allow outlives the
// server, so a long task that spans a restart is not asked again.
func (d *Dispatcher) persistGrants(threadID string, keys []string) {
	if threadID == "" || len(keys) == 0 || d.DB == nil {
		return
	}
	db := d.DB()
	if db == nil {
		return
	}
	now := d.clock().UTC().Format("2006-01-02T15:04:05.000Z")
	for _, k := range keys {
		if _, err := db.Exec(`INSERT OR IGNORE INTO tool_approval_grants (policy_key, thread_id, granted_at) VALUES (?, ?, ?)`, k, threadID, now); err != nil {
			log.Printf("[ToolApproval] Failed to persist Always Allow grant: %v", err)
			return
		}
	}
}

// grantThread is the thread a policy key belongs to ("" for a threadless one).
func grantThread(key string) string {
	_, rest, _ := strings.Cut(key, ":thread:")
	id, _, _ := strings.Cut(rest, ":")
	if id == "global" {
		return ""
	}
	return id
}

// GrantedThreads are the threads whose "Allow in This Chat" still stands,
// sorted: their menu offers to ask again.
func (d *Dispatcher) GrantedThreads() []string {
	set := map[string]bool{}
	d.mu.Lock()
	for k := range d.grants {
		if id := grantThread(k); id != "" && k != askKey(id) {
			set[id] = true
		}
	}
	d.mu.Unlock()
	if d.DB != nil {
		if db := d.DB(); db != nil {
			// A database without the table (an older Node made it) keeps none.
			if rows, err := db.Query(`SELECT DISTINCT thread_id FROM tool_approval_grants WHERE policy_key NOT LIKE 'mode:thread:%'`); err == nil {
				defer rows.Close()
				for rows.Next() {
					var id string
					if rows.Scan(&id) == nil && id != "" {
						set[id] = true
					}
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(set))
}

// Revoke takes back a thread's "Allow in This Chat": its next tool asks
// again. There was no way to (Discord: humorce).
func (d *Dispatcher) Revoke(threadID string) error {
	if threadID == "" {
		return nil
	}
	if d.DB != nil {
		if db := d.DB(); db != nil {
			if _, err := db.Exec(`DELETE FROM tool_approval_grants WHERE thread_id = ?`, threadID); err != nil && !strings.Contains(err.Error(), "no such table") {
				return err
			}
		}
	}
	d.mu.Lock()
	for k := range d.grants {
		if grantThread(k) == threadID {
			delete(d.grants, k)
		}
	}
	d.mu.Unlock()
	return nil
}

// Request is requestToolApproval: it shows the card and waits for the
// answer, the timeout, or ctx (the caller's abortSignal).
func (d *Dispatcher) Request(ctx context.Context, in Input) Decision {
	if dec, ok := d.Decide(in); ok {
		return dec
	}
	if in.Aborted || ctx.Err() != nil {
		return Decision{RequestID: d.newRequestID(), Approved: false, Reason: "aborted", Action: "deny"}
	}
	keys := policyKeys(in)

	requestID := d.newRequestID()
	req := jsonx.NewObject()
	req.Set("requestId", requestID)
	for _, k := range []string{"source", "title", "message", "confirmLabel", "cancelLabel"} {
		if v, has := in.has(k); has {
			req.Set(k, v)
		}
	}
	if t := in.val("type"); t != nil {
		req.Set("type", t)
	} else {
		req.Set("type", "warning")
	}
	for _, k := range []string{"threadId", "metadata"} {
		if v, has := in.has(k); has {
			req.Set(k, v)
		}
	}

	tid, asked := in.threadID()
	if asked && d.ShownThread != nil {
		req.Set("threadId", d.ShownThread(tid))
	}

	e := &entry{request: req, thread: tid, keys: keys, done: make(chan Decision, 1)}
	d.mu.Lock()
	if d.pending == nil {
		d.pending = map[string]*entry{}
	}
	d.seq++
	e.seq = d.seq
	d.pending[requestID] = e
	listeners := len(d.listeners)
	d.mu.Unlock()
	e.timer = time.AfterFunc(timeoutOf(in.val("timeoutMs")), func() {
		d.finalize(requestID, Decision{Reason: "timeout", Action: "deny"})
	})
	stop := context.AfterFunc(ctx, func() { d.finalize(requestID, Decision{Reason: "aborted", Action: "deny"}) })
	defer stop()
	if listeners == 0 && (d.Phones == nil || !d.Phones()) {
		// No window, no handoff client and no phone: nobody can answer.
		d.finalize(requestID, Decision{Reason: "no-window", Action: "deny"})
		return <-e.done
	}
	if d.Notify != nil {
		d.Notify(req)
	}
	// The thread's turn clocks stop while the card waits (WaitState).
	endWait := d.waits.Begin(tid)
	defer endWait()
	ev := jsonx.NewObject()
	ev.Set("type", "show")
	ev.Set("request", req)
	d.emit(ev, func() bool { return d.pending[requestID] == e })
	return <-e.done
}

// WaitState is whether a card of threadID waits for an answer now, and the
// time its cards have waited in all: the turn's clocks leave it out
// (userwait.AfterActive), so a long task is not failed while its user is
// away.
func (d *Dispatcher) WaitState(threadID string) (bool, time.Duration) {
	return d.waits.State(threadID)
}

func (d *Dispatcher) finalize(requestID string, out Decision) bool {
	return d.settle(requestID, out, nil)
}

// settle resolves a pending request; locked runs under the lock as it is
// taken off the list (the grants, so that they land with the answer).
func (d *Dispatcher) settle(requestID string, out Decision, locked func(*entry)) bool {
	d.mu.Lock()
	e := d.pending[requestID]
	if e == nil {
		d.mu.Unlock()
		return false
	}
	delete(d.pending, requestID)
	if locked != nil {
		locked(e)
	}
	d.mu.Unlock()
	if e.timer != nil {
		e.timer.Stop()
	}
	out.RequestID = requestID
	e.done <- out
	ev := jsonx.NewObject()
	ev.Set("type", "resolved")
	ev.Set("decision", out.JSON())
	d.emit(ev, nil)
	return true
}

// normalizeResponse is normalizeDialogResponse: the action and the
// sanitized reason.
func normalizeResponse(v any) (string, *string) {
	switch x := v.(type) {
	case bool:
		if x {
			return "allow_once", nil
		}
		return "deny", nil
	}
	if o, ok := jsonx.AsObject(v); ok {
		switch a, _ := o.Val("action").(string); a {
		case "allow_once", "allow_always", "deny", "deny_with_reason":
			return a, sanitizeReason(o.Val("reason"))
		}
	}
	return "deny", nil
}

// Respond is respondToToolApproval: response is a boolean or
// {action, reason?}. False when nothing is pending under requestID.
func (d *Dispatcher) Respond(requestID string, response any) bool {
	action, reason := normalizeResponse(response)
	approved := action == "allow_once" || action == "allow_always"
	out := Decision{Approved: approved, Reason: "rejected", Action: action}
	if approved {
		out.Reason = "approved"
	}
	if action == "deny_with_reason" {
		out.DenyReason = reason
	}
	var siblings []string
	var grantThread string
	var grantKeys []string
	ok := d.settle(requestID, out, func(e *entry) {
		if action != "allow_always" {
			return
		}
		grantThread = e.thread
		grantKeys = e.keys
		if d.grants == nil {
			d.grants = map[string]bool{}
		}
		for _, k := range e.keys {
			d.grants[k] = true
		}
		// "Always Allow" covers the requests already waiting under a granted
		// key too: parallel tool calls raise one card each at once.
		for id, other := range d.pending {
			for _, k := range other.keys {
				if d.grants[k] {
					siblings = append(siblings, id)
					break
				}
			}
		}
	})
	d.persistGrants(grantThread, grantKeys)
	for _, id := range siblings {
		d.finalize(id, Decision{Approved: true, Reason: "approved", Action: "allow_always"})
	}
	// "Allow in This Chat" is the chat's auto mode for that kind of tool
	// (mode.go): the other windows and the phones show it.
	for _, k := range grantKeys {
		if grantThread != "" && keyMode(k) == ModeAuto {
			d.emitMode(grantThread, ModeAuto)
			break
		}
	}
	return ok
}

// ApproveWaiting is approveWaitingRequests: Settings → "Auto-approve all
// tool requests" just turned on, and the cards already waiting are
// approved too. Only new requests read the setting, so a run that was
// waiting kept asking (Discord: Miracle-). The number approved.
func (d *Dispatcher) ApproveWaiting() int {
	d.mu.Lock()
	ids := make([]string, 0, len(d.pending))
	for id := range d.pending {
		ids = append(ids, id)
	}
	d.mu.Unlock()
	n := 0
	for _, id := range ids {
		if d.finalize(id, Decision{Approved: true, Reason: "approved", Action: "allow_once"}) {
			n++
		}
	}
	return n
}

// AutoApproveOn is security.autoApproveToolRequests === true in a
// settings object, as skipsGlobally reads the stored one.
func AutoApproveOn(settings *jsonx.Object) bool {
	if settings == nil {
		return false
	}
	sec, ok := jsonx.AsObject(settings.Val("security"))
	return ok && sec.Val("autoApproveToolRequests") == true
}

// Pending is getPendingToolApprovals, oldest first.
func (d *Dispatcher) Pending() []any {
	d.mu.Lock()
	es := make([]*entry, 0, len(d.pending))
	for _, e := range d.pending {
		es = append(es, e)
	}
	d.mu.Unlock()
	sort.Slice(es, func(i, j int) bool { return es[i].seq < es[j].seq })
	out := make([]any, len(es))
	for i, e := range es {
		out[i] = e.request
	}
	return out
}
