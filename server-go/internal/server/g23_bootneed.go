package server

// Lazy-default readiness: what Node starts at boot on its own, with nobody
// asking, that lazyBootNeed did not cover yet (the background-at-boot
// audit). Each condition below wakes Node at boot with its reason, or Go
// does the boot work itself so the launch can stay lazy:
//
//   - herdr no longer wakes Node at boot (herdr P1b, P1c): with herdr
//     offline Node's service only waits, and the one thing it does, start
//     an installed Herdr Core that is not running (C1: ALMA_HERDR_AUTOSTART,
//     outside ALMA_HERDR_SESSION), Go does (watchHerdr), which also wakes
//     Node when herdr answers. ALMA_NODE_GEN_LAZY_HERDRCORE=1 wakes Node for
//     the autostart again, ALMA_NODE_GEN_LAZY_HERDRBOOT=1 for any herdr.
//   - interrupted tool calls to resume (C2): resetStuckGenerations also
//     resumes a thread that was not generating, written within 30 minutes,
//     whose last message is an assistant's with an interrupted tool call
//     (startupRecovery.ts shouldResumeAfterRestart). lazyResets counts only
//     the generating ones.
//   - plain secrets to seal (C4): encryptStoredSecrets seals "plain:" rows
//     once the keychain key (ALMA_SAFE_STORAGE_KEY) is there.
//   - a hooks.json app.ready rule (C7): Node fires app.ready at boot, and
//     hooksManager runs the file's commands for it.
//   - the legacy base64 image sweep (C6): 30 s after boot, while its marker
//     is missing, Node probes for rows to rewrite; Go probes the same way
//     (when Node is still idle then) and wakes it when there are any, or
//     marks the sweep done as Node does when there are none.
//
// Done by Go at a lazy boot instead (no wake):
//   - the alma-send-file, alma-swarm, alma-lead and alma-legion skills (herdr P1): Node's
//     registerHerdrRoutes installs them into the agents' skills folders at
//     every boot, herdr or not; Go installs them the same way
//     (herdr.InstallBootSkills), and a woken Node finds them current.
//   - the email runners (C3): Node's startRunners is a sync call to Go's
//     email.Manager; Go makes it itself.
//   - the computer-use MCP entry in mcp.json (C5): Node writes it before its
//     MCP initialize (registerComputerUseMCPServer); Go's initialize runs
//     at a lazy boot, so Go writes it first.

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/server-go/internal/botlane"
	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mcpclient"
	"github.com/yetone/alma/server-go/internal/secrets"
)

// bootNeedMore is the rest of lazyBootNeed: C1, C2, C4 and C7.
func (s *Server) bootNeedMore(ctx context.Context, db *sql.DB, now time.Time) string {
	if s.herdrRT != nil {
		// G136: herdr is Go's; its runtime watches herdr and starts the core.
	} else if !herdrEnabledStored(ctx, db) {
		// Use Herdr off: neither herdr on the machine nor its core wakes Node.
	} else if r := herdrBootNeed(s.nodeGetenv, s.nodeHome()); r != "" {
		return r
	}
	if r := s.herdrSkillsNeed(ctx, db); r != "" {
		return r
	}
	if s.recoveryInGo() {
		// G51: Go resumes them (recoveryIdle).
	} else if r := interruptedToolNeed(ctx, db, now); r != "" {
		return r
	}
	if r := plainSecretsNeed(ctx, db, s.nodeGetenv("ALMA_SAFE_STORAGE_KEY")); r != "" {
		return r
	}
	home := s.nodeHome()
	if home == "" { // os.homedir(): USERPROFILE on Windows
		return "hooks.json unknown (no HOME)"
	}
	hooksPath := filepath.Join(home, ".config", "alma", "hooks.json")
	if s.appReadyInGo() {
		// G52: Go runs hooks.json's app.ready rules (lazyBootWork).
	} else if hooksHas(hooksPath, "app.ready") {
		return "hooks.json app.ready"
	}
	if r := s.idleThreadHooksBootNeed(hooksPath); r != "" {
		return r
	}
	return ""
}

// herdrBootNeed (C1): Herdr Core to start. With the kill switch
// (herdrGoWatches), any herdr on this machine wakes Node, as before herdr
// P1b.
func herdrBootNeed(env func(string) string, home string) string {
	if home == "" {
		return "herdr (no HOME)"
	}
	if !herdrGoWatches() {
		if herdr.IdleOffline(herdr.IdleEnv{Env: env, Home: home}) {
			return ""
		}
		return "herdr present"
	}
	// index.ts: `if (this.setup && ALMA_HERDR_AUTOSTART !== '0')`, then
	// ensureOnline when hub.check() is offline and setup.binary() is set.
	// Go starts the core itself (watchHerdr) unless herdrCoreKill is set.
	if os.Getenv(herdrCoreKill) == "1" && herdrAutostart(env) && herdr.CoreBinary(env, home, runtime.GOOS) != "" {
		return "herdr core autostart"
	}
	return ""
}

// interruptedToolWindow is INTERRUPTED_TOOL_WINDOW_MS (startupRecovery.ts).
const interruptedToolWindow = 30 * time.Minute

// interruptedToolNeed (C2): a listed thread written within the window
// whose last message is an assistant's with an interrupted tool call.
func interruptedToolNeed(ctx context.Context, db *sql.DB, now time.Time) string {
	rows, err := db.QueryContext(ctx, `SELECT id, updated_at FROM chat_threads WHERE prompt_app_id IS NULL AND `+botlane.NotLane(""))
	if err != nil {
		return "interrupted tool calls unreadable"
	}
	var recent []string
	for rows.Next() {
		var id string
		var updated sql.NullString
		if err := rows.Scan(&id, &updated); err != nil {
			rows.Close()
			return "interrupted tool calls unreadable"
		}
		// Node skips a thread when now - new Date(updatedAt) > the window;
		// an unparseable date is NaN, which is never skipped.
		if t, ok := jsDate(updated.String); !ok || now.Sub(t) <= interruptedToolWindow {
			recent = append(recent, id)
		}
	}
	rows.Close()
	if rows.Err() != nil {
		return "interrupted tool calls unreadable"
	}
	for _, id := range recent {
		var raw string
		err := db.QueryRowContext(ctx, `SELECT message FROM chat_messages WHERE thread_id = ? ORDER BY timestamp DESC LIMIT 1`, id).Scan(&raw)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return "interrupted tool calls unreadable"
		}
		if lastInterrupted(raw) {
			return "interrupted tool calls to resume"
		}
	}
	return ""
}

// jsDate parses what new Date() reads in the stored timestamps: ISO
// strings, and the SQLite "YYYY-MM-DD HH:MM:SS" form (local time).
func jsDate(s string) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, true
	}
	for _, layout := range []string{"2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999", "2006-01-02"} {
		loc := time.Local
		if layout == "2006-01-02" {
			loc = time.UTC // a date-only form is UTC
		}
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// lastInterrupted is shouldResumeAfterRestart for a thread that was not
// generating: an assistant message with an interrupted tool call
// (hasInterruptedToolCall).
func lastInterrupted(raw string) bool {
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return false
	}
	if str, ok := v.(string); ok { // stored as a JSON string: Node parses it again
		if v, err = jsonx.Parse([]byte(str)); err != nil {
			return false
		}
	}
	msg, ok := jsonx.AsObject(v)
	if !ok || msg.Val("role") != "assistant" {
		return false
	}
	parts, _ := msg.Val("parts").([]any)
	for _, pv := range parts {
		p, ok := jsonx.AsObject(pv)
		if !ok {
			continue
		}
		typ, _ := p.Val("type").(string)
		if !strings.HasPrefix(typ, "tool-") && typ != "dynamic-tool" {
			continue
		}
		switch p.Val("state") {
		case "input-available", "input-streaming":
			return true
		case "output-error":
			if p.Val("errorText") == "Interrupted (app restarted)" {
				return true
			}
		}
	}
	return false
}

// plainSecretsNeed (C4): a "plain:" secret Node's loadCache would seal
// with the keychain key it was given (takeKey: 32 bytes of base64).
func plainSecretsNeed(ctx context.Context, db *sql.DB, key string) string {
	if !safeStorageKey(key) {
		return ""
	}
	if secrets.ValuesInGo() { // G332: Go seals them itself
		n, err := secrets.SealPlain(ctx, db, secrets.Key(key))
		if err == nil {
			if n > 0 {
				log.Printf("[secrets-g332] sealed %d stored secret(s) in Go", n)
			}
			return ""
		}
	}
	var one int
	switch err := db.QueryRowContext(ctx, `SELECT 1 FROM secrets WHERE substr(encrypted_value, 1, 6) = 'plain:' AND length(encrypted_value) > 6 LIMIT 1`).Scan(&one); err {
	case nil:
		return "secrets to seal"
	case sql.ErrNoRows:
		return ""
	default:
		if strings.Contains(err.Error(), "no such table") {
			return ""
		}
		return "secrets unreadable"
	}
}

// safeStorageKey is takeKey's test: Buffer.from(v, 'base64') is 32 bytes.
// Node's decoder skips what is not in either base64 alphabet and stops at
// "=", so the length is the count of those characters before it, times 3/4.
func safeStorageKey(v string) bool {
	n := 0
	for _, c := range v {
		if c == '=' {
			break
		}
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.ContainsRune("+/-_", c) {
			n++
		}
	}
	return n*3/4 == 32
}

// hooksHas: hooks.json may register a rule for hook (true also when the
// file can't be read or parsed here, which leaves it to Node).
func hooksHas(path, hook string) bool {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return true
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return true
	}
	h, ok := o.Get("hooks")
	if !ok || h == nil {
		return false
	}
	ho, ok := jsonx.AsObject(h)
	return !ok || ho.Has(hook)
}

// lazyBootWork is the boot work Go does itself on a launch that stays lazy
// (lazyBoot's no-wake branch): C3, C5 and the C6 probe.
func (s *Server) lazyBootWork(ctx context.Context, db *sql.DB) {
	s.appReadyFire() // G52
	if s.Email != nil && os.Getenv("ALMA_NODE_GEN_LAZY_EMAILBOOT") != "1" {
		go func() { // emailChannelManager.startRunners()
			if err := s.Email.Sync(context.WithoutCancel(ctx)); err != nil {
				log.Printf("[GoLazy] email runners: %v", err)
			}
		}()
	}
	s.registerComputerUse()
	s.installHerdrSkills(ctx, db)
	if herdrEnabledStored(ctx, db) { // Use Herdr off: no core start, no wake for herdr
		go s.watchHerdr(ctx)
	}
	if os.Getenv("ALMA_NODE_GEN_LAZY_IMAGESWEEP") != "1" {
		go s.legacyImageProbe(ctx, db, legacyImageDelay)
	}
}

// legacyImageSweepDone is LEGACY_IMAGE_SWEEP_DONE (server.ts).
const legacyImageSweepDone = "legacy_base64_image_sweep_done_v1"

// legacyImageDelay is the legacyImageTimer step's 30 s.
var legacyImageDelay = 30 * time.Second

// legacyImageProbe is runLegacyImageMigrationOnce's probe for a Node that
// is still idle when its timer would fire: rows to rewrite wake Node (its
// own timer then sweeps them), none marks the sweep done as Node does.
func (s *Server) legacyImageProbe(ctx context.Context, db *sql.DB, delay time.Duration) {
	var one int
	if db.QueryRowContext(ctx, `SELECT 1 FROM migrations WHERE name = ?`, legacyImageSweepDone).Scan(&one) == nil {
		return
	}
	select {
	case <-ctx.Done():
		return
	case <-time.After(delay):
	}
	if !s.nodeIdle() {
		return // a woken Node runs its own sweep
	}
	switch legacyImageRows(ctx, db) {
	case 1:
		s.need("legacy image sweep")
	case 0:
		if _, err := db.ExecContext(ctx, `INSERT OR REPLACE INTO migrations (name, executed_at) VALUES (?, ?)`,
			legacyImageSweepDone, time.Now().UTC().Format("2006-01-02T15:04:05.000Z")); err != nil {
			log.Printf("[GoLazy] legacy image sweep marker: %v", err)
		} else {
			log.Printf("[ImageMigration] no legacy base64 image rows remaining")
		}
	}
}

// legacyImageRows is findMessageIdsWithLegacyBase64ImagesInRange's test
// over the whole table: 1 rows, 0 none, -1 unreadable.
// Walks chat_messages in bounded rowid slices so an unmigrated multi-hundred-MB
// table doesn't stall with one uninterrupted scan (~511 ms). Rollback:
// ALMA_NO_BATCH_LEGACY_PROBES=1.
func legacyImageRows(ctx context.Context, db *sql.DB) int {
	if os.Getenv("ALMA_NO_BATCH_LEGACY_PROBES") == "1" {
		var one int
		switch err := db.QueryRowContext(ctx, `SELECT 1 FROM chat_messages WHERE message LIKE '%;base64,%' OR message LIKE '%"image_base64"%' LIMIT 1`).Scan(&one); err {
		case nil:
			return 1
		case sql.ErrNoRows:
			return 0
		default:
			log.Printf("[GoLazy] legacy image probe: %v", err)
			return -1
		}
	}
	const batch = int64(2000)
	var minID, maxID int64
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MIN(rowid), 0), COALESCE(MAX(rowid), 0) FROM chat_messages`).Scan(&minID, &maxID); err != nil {
		log.Printf("[GoLazy] legacy image probe bounds: %v", err)
		return -1
	}
	if maxID == 0 {
		return 0
	}
	for lo := minID; lo <= maxID; lo += batch {
		if ctx.Err() != nil {
			return -1
		}
		hi := min(maxID, lo+batch-1)
		var one int
		err := db.QueryRowContext(ctx,
			`SELECT 1 FROM chat_messages WHERE rowid BETWEEN ? AND ? AND (message LIKE '%;base64,%' OR message LIKE '%"image_base64"%') LIMIT 1`,
			lo, hi).Scan(&one)
		if err == nil {
			return 1
		}
		if !errors.Is(err, sql.ErrNoRows) {
			log.Printf("[GoLazy] legacy image probe: %v", err)
			return -1
		}
		runtime.Gosched()
	}
	return 0
}

// registerComputerUse (C5) is registerComputerUseMCPServer for the native
// app's server on macOS. Kill switch ALMA_NODE_GEN_LAZY_CUREG=1.
func (s *Server) registerComputerUse() {
	if runtime.GOOS != "darwin" || !s.nodeEnvOn("ALMA_NATIVE_BUNDLE") || os.Getenv("ALMA_NODE_GEN_LAZY_CUREG") == "1" {
		return
	}
	p, ok := s.nodePaths()
	if !ok {
		return
	}
	script := computerUseScript(p.ResourcesPath, p.Dirname, p.AppPath)
	if script == "" {
		log.Printf("[computer-use-register] MCP server script not found")
		return
	}
	home := s.nodeHome()
	if home == "" {
		return
	}
	bin := s.nodeGetenv("ALMA_NODE_BIN")
	if bin == "" {
		bin = "node"
	}
	command, ok := execPath(bin)
	if !ok {
		return
	}
	computerUseEntry(filepath.Join(home, ".config", "alma", "mcp.json"), command, script)
}

// execPath is the child's process.execPath: the binary's real path.
func execPath(bin string) (string, bool) {
	p, err := exec.LookPath(bin)
	if err != nil {
		return "", false
	}
	if p, err = filepath.Abs(p); err != nil {
		return "", false
	}
	if p, err = filepath.EvalSymlinks(p); err != nil {
		return "", false
	}
	return p, true
}

const computerUseScriptName = "alma-computer-use-mcp.mjs"

// computerUseScript is resolveBundledScript: the first candidate there.
func computerUseScript(resources, dirname, appPath string) string {
	var c []string
	if resources != "" {
		c = append(c, filepath.Join(resources, "cli", computerUseScriptName),
			filepath.Join(resources, "bin", computerUseScriptName),
			filepath.Join(resources, "app.asar.unpacked", "bin", computerUseScriptName))
	}
	for up := 0; up < 6; up++ {
		parts := []string{dirname}
		for i := 0; i < up; i++ {
			parts = append(parts, "..")
		}
		c = append(c, filepath.Join(append(parts, "bin", computerUseScriptName)...))
	}
	if appPath != "" {
		c = append(c, filepath.Join(appPath, "bin", computerUseScriptName), filepath.Join(appPath, "..", "bin", computerUseScriptName))
	}
	for _, p := range c {
		if _, err := os.Stat(p); err == nil {
			if abs, err := filepath.Abs(p); err == nil {
				return abs
			}
		}
	}
	return ""
}

// computerUseEntry writes mcpServers["computer-use"] = {command, args:
// [script]} unless the entry is that already or is the user's own (it
// points at no alma-computer-use-mcp.mjs). A file this cannot read the way
// Node does is left alone (Node would replace it).
func computerUseEntry(path, command, script string) {
	defer mcpclient.LockConfig()()
	config, err := mcpclient.ReadConfig(path)
	if err != nil {
		log.Printf("[computer-use-register] mcp.json not read here; left as is")
		return
	}
	servers, _ := jsonx.AsObject(config.Val("mcpServers"))
	if existing, ok := jsonx.AsObject(servers.Val("computer-use")); ok {
		if computerUseSame(existing, command, script) || !computerUseOurs(existing, script) {
			return
		}
	}
	entry := jsonx.NewObject()
	entry.Set("command", command)
	entry.Set("args", []any{script})
	servers.Set("computer-use", entry)
	if err := mcpclient.SaveConfig(path, config); err != nil {
		log.Printf("[computer-use-register] failed to write mcp.json: %v", err)
		return
	}
	log.Printf("[computer-use-register] wrote computer-use entry to %s", path)
}

// computerUseOurs is pointsAtOurScript.
func computerUseOurs(e *jsonx.Object, script string) bool {
	args, _ := e.Val("args").([]any)
	for _, a := range args {
		if s, ok := a.(string); ok && (strings.HasSuffix(s, computerUseScriptName) || s == script) {
			return true
		}
	}
	return false
}

// computerUseSame is sameEntry against {command, args: [script]}.
func computerUseSame(e *jsonx.Object, command, script string) bool {
	if c, ok := e.Val("command").(string); !ok || c != command {
		return false
	}
	args, _ := e.Val("args").([]any)
	if len(args) != 1 {
		return false
	}
	if a, ok := args[0].(string); !ok || a != script {
		return false
	}
	return computerUseOurs(e, script)
}

// herdrSkillsKill leaves the boot's skill installs to Node.
const herdrSkillsKill = "ALMA_NODE_GEN_LAZY_HERDRSKILLS"

// nodeHome is os.homedir() in the Node child: HOME, USERPROFILE on Windows.
func (s *Server) nodeHome() string {
	if runtime.GOOS == "windows" {
		return s.nodeGetenv("USERPROFILE")
	}
	return s.nodeGetenv("HOME")
}

// agentSkillsStored is registerHerdrRoutes' agentSkills option,
// agentSkillsOn(parseStoredSettings(getSettings())): on when there is no
// row, and when the row can't be read or isn't a JSON object (its catch).
func agentSkillsStored(ctx context.Context, db *sql.DB) bool {
	return storedSettingOn(ctx, db, herdr.AgentSkillsOn)
}

// agentSkillsOffStored is the agentSkillsOff option: the skills turned off
// one by one (herdr.AgentSkillsOff of the stored settings); none when the
// row can't be read.
func agentSkillsOffStored(ctx context.Context, db *sql.DB) []string {
	var off []string
	storedSettingOn(ctx, db, func(o *jsonx.Object) bool {
		off = herdr.AgentSkillsOff(o)
		return true
	})
	return off
}

// herdrEnabledStored is the herdrEnabled option, herdrEnabledOn of the
// stored settings, on in the same cases.
func herdrEnabledStored(ctx context.Context, db *sql.DB) bool {
	return storedSettingOn(ctx, db, herdr.Enabled)
}

// autoResumeUsageLimitStored is Settings → General → "Resume after usage
// limits" (general.autoResumeUsageLimit), on unless explicitly set to false.
func autoResumeUsageLimitStored(ctx context.Context, db *sql.DB) bool {
	return storedSettingOn(ctx, db, herdr.AutoResumeUsageLimitOn)
}

// on only reads what it is given: it is shared by everyone who asks.
func storedSettingOn(ctx context.Context, db *sql.DB, on func(*jsonx.Object) bool) bool {
	if db == nil {
		return true
	}
	o := storedSettings(ctx, db)
	if o == nil {
		return true
	}
	return on(o)
}

// keptSettings are the stored settings as last read, and their text. A pane
// at a usage limit asks for one of them several times a second, and the row
// is tens of kilobytes.
var keptSettings atomic.Pointer[settingsKept]

type settingsKept struct {
	text string
	o    *jsonx.Object // nil: not an object, or not JSON
}

// storedSettings are the stored settings, nil when they can't be read. The
// row is compared with the kept text inside SQLite, and only a changed one
// comes out and is parsed.
func storedSettings(ctx context.Context, db *sql.DB) *jsonx.Object {
	kept := keptSettings.Load()
	if kept == nil {
		kept = &settingsKept{}
	}
	var same bool
	var text sql.NullString
	if db.QueryRowContext(ctx, `SELECT settings_data = ?1, CASE WHEN settings_data = ?1 THEN NULL ELSE settings_data END
		FROM app_settings WHERE id = 'default'`, kept.text).Scan(&same, &text) != nil {
		return nil
	}
	if same {
		return kept.o
	}
	now := &settingsKept{text: text.String}
	if v, err := jsonx.ParseString(now.text); err == nil {
		if o, ok := jsonx.AsObject(v); ok {
			jsonx.Share(o)
			now.o = o
		}
	}
	keptSettings.Store(now)
	return now.o
}

// herdrSkillsNeed: with the kill switch set, a skill file Node's boot would
// write wakes it at boot. Node's boot writes nothing with the setting off.
func (s *Server) herdrSkillsNeed(ctx context.Context, db *sql.DB) string {
	if os.Getenv(herdrSkillsKill) != "1" {
		return ""
	}
	home := s.nodeHome()
	if home == "" {
		return "herdr skills (no HOME)"
	}
	if !agentSkillsStored(ctx, db) {
		return ""
	}
	if len(herdr.BootSkillsPending(home, s.nodeGetenv, agentSkillsOffStored(ctx, db))) > 0 {
		return "herdr skills to install"
	}
	return ""
}

// installHerdrSkills is registerHerdrRoutes' boot sync for a lazy boot:
// syncAgentSkills(true) when the setting is on; off, the boot removes
// nothing (only turning it off does, herdrSkillsWritten).
func (s *Server) installHerdrSkills(ctx context.Context, db *sql.DB) {
	if os.Getenv(herdrSkillsKill) == "1" {
		return
	}
	home := s.nodeHome()
	if home == "" || !agentSkillsStored(ctx, db) {
		return
	}
	for _, f := range herdrSyncSkills(true, agentSkillsOffStored(ctx, db), home, s.nodeGetenv) { // G149: pi's extension too
		log.Printf("[GoLazy] herdr skill written: %s", f)
	}
}

// herdrSkillsWritten is restartSettingsDependents' skills part for a
// settings write while Node is idle: when general.installAgentSkills
// flipped, syncAgentSkills(on) installs or removes Alma's copies. With the
// kill switch set Node does it: it is woken and handed the write.
func (s *Server) herdrSkillsWritten(previous, current *jsonx.Object) {
	on := herdr.AgentSkillsOn(current)
	off := herdr.AgentSkillsOff(current)
	if herdr.AgentSkillsOn(previous) == on && slices.Equal(herdr.AgentSkillsOff(previous), off) {
		return
	}
	if os.Getenv(herdrSkillsKill) == "1" {
		if !s.lazy() || s.Bridge == nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			if err := s.needWait("settings agent skills")(ctx); err != nil {
				log.Printf("[GoLazy] agent skills setting: %v", err)
				return
			}
			if err := s.Bridge.SettingsWritten(ctx, previous, current); err != nil {
				log.Printf("[GoLazy] agent skills setting: %v", err)
			}
		}()
		return
	}
	home := s.nodeHome()
	if home == "" {
		return
	}
	for _, f := range herdrSyncSkills(on, off, home, s.nodeGetenv) {
		if on {
			log.Printf("[GoLazy] herdr skill written: %s", f)
		} else {
			log.Printf("[GoLazy] herdr skill removed: %s", f)
		}
	}
}
