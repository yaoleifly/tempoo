// Package board is electron/board on Go (G162): coding tasks on a kanban
// board, each started in its own herdr chat and moved by what that chat
// does (docs/board.md).
//
// The person writes cards, moves them and accepts the results; the
// service opens the chats and keeps the board current:
//   - a card moved into doing with no live chat is started;
//   - its chat starts working: doing; it stops (held SettleTime): review,
//     with the chat's last words; a closed chat in doing goes to review too;
//   - a board with parallel > 0 (new boards: DefaultParallel) keeps that
//     many cards in doing, starting the top todo card whenever there is
//     room, except in its pause hours (local time), when it starts none.
//
// State is boards.json; herdr is reached through Host.
package board

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/autopilot"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Columns is board.ts COLUMNS, in order.
var Columns = []string{"todo", "doing", "review", "done"}

var agents = []string{
	"claude", "codex", "pi", "omp", "amp", "opencode",
	"devin", "hermes", "agy", "grok", "codebuddy", "alma",
}

func isValidAgent(s string) bool {
	if contains(agents, s) {
		return true
	}
	return strings.HasPrefix(s, "acp:") && len(s) > 4 && !hasSpace(s)
}

const (
	// DefaultParallel: auto-run is on for a new board; clients show it as
	// a switch, so this is the cap.
	DefaultParallel = 5
	// SettleTime: a stop must hold this long to move a card.
	SettleTime = 4 * time.Second
	goneTicks  = 2
	tickTime   = 10 * time.Second
	replyMax   = 1500
	titleMax   = 200
	nameWait   = 20 * time.Second
	nameFbMax  = 60
	historyMax = 40
	modelMax   = 100
	siblingMax = 15
	// AttachMax files a card holds, each at most AttachMaxBytes.
	AttachMax      = 30
	AttachMaxBytes = 50 * 1024 * 1024
	stagingTTL     = 24 * time.Hour
)

// Board is one board as boards.json keeps it.
type Board struct {
	ID          string
	Name        string
	Workspace   string
	Cwd         string
	Agent       string
	Model       string
	Parallel    int
	Pause       string
	Follow      bool
	ArchiveDone *bool
	// Worktrees: each card starts in a git worktree and branch of its own.
	Worktrees *bool
	// WorktreeBase is the optional base git ref for new card worktrees (e.g. origin/main).
	WorktreeBase string
	// FollowTarget is an optional chat thread/group id to report progress into when Follow is on.
	FollowTarget string
	// SquadID optionally binds the board to a Legion squad for multi-track autopilot.
	SquadID string
	// Verify is the default host-enforced verification spec inherited by cards.
	Verify *autopilot.VerifySpec
	// Autopilot is the default unattended iteration / multi-track policy inherited by cards.
	Autopilot *autopilot.Policy
	// WorkspaceFolder is the folder Workspace had when it was picked: it
	// tells which workspace is meant (place.go).
	WorkspaceFolder string
	// ProjectDir is the project folder whose .alma/boards.json keeps the
	// board too (project.go); "" = only boards.json.
	ProjectDir string
	// Issues: its repo's issues come in as cards, and cards reaching Done
	// close them (issues.go); nil = off.
	Issues *IssueSync
	// IssuesError is why the last issue sync failed, with the command that
	// fixes it.
	IssuesError string
	// ProjectSync is the GitHub Project or Gitea project board its columns
	// follow (projects.go); nil = off.
	ProjectSync *ProjectLink
	// ProjectSyncError is why the last project sync failed, with the
	// command that fixes it.
	ProjectSyncError string
	// Gather is the chat last sent to fill the board in from the agents'
	// work (gather.go); this computer's only.
	Gather    *Gather
	CreatedAt string
	UpdatedAt string
}

// Gather is the chat Gather sent last, and when.
type Gather struct {
	PaneID, At string
}

// Chat is the herdr chat a card started.
type Chat struct {
	PaneID      string
	WorkspaceID string
	Workspace   string
	Agent       string
}

// Event is one thing that happened to a card.
type Event struct {
	At, Event, From, To, PaneID, Note string
}

// Attachment is a file the person added to a card; Path is absolute.
type Attachment struct {
	ID, Name, Kind string
	Bytes          int64
	Mime           string
	AddedAt        string
	Path           string
}

// Card is one card as boards.json keeps it.
type Card struct {
	ID              string
	BoardID         string
	Title           string
	Body            string
	Column          string
	Order           int
	Workspace       string
	WorkspaceFolder string // as Board's
	Cwd             string
	Agent           string
	Model           string
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	WorktreeMode    string // "" (inherit), "new", "reuse", "none"
	WorktreePath    string
	WorktreeBase    string
	AccountID       string
	ComputerID      string
	Verify          *autopilot.VerifySpec
	Autopilot       *autopilot.Policy
	Chat            *Chat
	LastReply       *string
	Error           *string
	CreatedAt       string
	UpdatedAt       string
	StartedAt       string
	FinishedAt      string
	History         []Event
	Attachments     []Attachment
	// Issue is the GitHub or Gitea issue the card stands for.
	Issue *IssueRef
	// Item is the item of the board's project the card stands for.
	Item *ItemRef
	// Tracked: put on the board from an agent chat that was already running
	// (Gather), not started by it.
	Tracked bool
}

// Error is BoardError: the HTTP status, a code and the message.
type Error struct {
	Status        int
	Code, Message string
}

func (e *Error) Error() string { return e.Message }

func bad(msg string) *Error { return &Error{400, "bad_request", msg} }

// RPCError is HerdrRpcError, what the host's calls fail with.
type RPCError struct{ Code, Message string }

func (e *RPCError) Error() string { return e.Message }

func colIndex(c string) int {
	for i, x := range Columns {
		if x == c {
			return i
		}
	}
	return -1
}

// ── JS strings ──────────────────────────────────────────────────────

func len16(s string) int { return len(utf16.Encode([]rune(s))) }

func slice16(s string, n int) string {
	u := utf16.Encode([]rune(s))
	if n >= len(u) {
		return s
	}
	return string(utf16.Decode(u[:max(n, 0)]))
}

// clip is board.ts clip: s cut to n UTF-16 units with an ellipsis.
func clip(s string, n int) string {
	if len16(s) > n {
		return slice16(s, n-1) + "…"
	}
	return s
}

func trim(s string) string { return jsonx.TrimJS(s) }

func trimEnd(s string) string {
	return strings.TrimRightFunc(s, jsonx.IsJSSpace)
}

func hasSpace(s string) bool { return strings.IndexFunc(s, jsonx.IsJSSpace) >= 0 }

// collapse is s.replace(/\s+/g, ' ').
func collapse(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		if jsonx.IsJSSpace(r) {
			if !in {
				b.WriteByte(' ')
			}
			in = true
			continue
		}
		in = false
		b.WriteRune(r)
	}
	return b.String()
}

func newID(prefix string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	s := strconv.FormatUint(uint64(binary.BigEndian.Uint32(b[:])), 36)
	for len(s) < 6 {
		s = "0" + s
	}
	return prefix + "_" + s[len(s)-6:]
}

func iso(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// ── Input ───────────────────────────────────────────────────────────

// text is board.ts text(): absent passes (ok false), a non-string is a
// 400, a long one is cut to max.
func text(in *jsonx.Object, field string, max int) (string, bool, error) {
	if !in.Has(field) {
		return "", false, nil
	}
	s, ok := in.Val(field).(string)
	if !ok {
		return "", false, bad(field + " is a string")
	}
	return slice16(s, max), true, nil
}

// opt is an optional place/agent field: set (a value), clear, or absent.
// flagOf is a true-or-false field: nil when it is not given.
func flagOf(in *jsonx.Object, field string) (*bool, error) {
	if !in.Has(field) {
		return nil, nil
	}
	f, ok := in.Val(field).(bool)
	if !ok {
		return nil, bad(field + " is true or false")
	}
	return &f, nil
}

type opt struct {
	set   bool
	clear bool
	v     string
}

func optional(in *jsonx.Object, field string) (opt, error) {
	if !in.Has(field) {
		return opt{}, nil
	}
	v := in.Val(field)
	if v == nil || v == "" {
		return opt{clear: true}, nil
	}
	s, ok := v.(string)
	if !ok {
		return opt{}, bad(field + " is a string")
	}
	if t := trim(s); t != "" {
		return opt{set: true, v: t}, nil
	}
	return opt{clear: true}, nil
}

func agentOf(in *jsonx.Object) (opt, error) {
	a, err := optional(in, "agent")
	if err == nil && a.set && !isValidAgent(a.v) {
		err = bad("agent is claude, codex, pi, omp, amp, opencode, devin, hermes, agy, grok, codebuddy, alma or acp:<name>")
	}
	return a, err
}

func worktreeModeOf(in *jsonx.Object) (opt, error) {
	m, err := optional(in, "worktreeMode")
	if err == nil && m.set {
		m.v = strings.ToLower(m.v)
		if !contains([]string{"new", "reuse", "none"}, m.v) {
			err = bad("worktreeMode is new, reuse or none")
		}
	}
	return m, err
}

func toJSONValue(v any) any {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	parsed, err := jsonx.Parse(raw)
	if err != nil {
		return nil
	}
	return parsed
}

func parseVerify(v any) (*autopilot.VerifySpec, error) {
	if v == nil {
		return nil, nil
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, bad("verify is an object")
	}
	var spec autopilot.VerifySpec
	if err := json.Unmarshal(jsonx.Marshal(o), &spec); err != nil {
		return nil, bad("invalid verify: " + err.Error())
	}
	spec.Command = trim(spec.Command)
	spec.Goal = trim(spec.Goal)
	hasExtra := spec.Goal != "" ||
		(spec.ReviewGate != nil && spec.ReviewGate.Enabled) ||
		len(spec.FrozenPaths) > 0 ||
		(spec.Metric != nil && trim(spec.Metric.Name) != "") ||
		spec.SimplicityBias ||
		spec.AutoGenerated
	if spec.Command == "" && !hasExtra {
		return nil, nil
	}
	if spec.TimeoutSec < 0 || spec.TimeoutSec > autopilot.MaxVerifyTimeoutSec {
		return nil, bad("verify.timeoutSec must be between 0 and 3600")
	}
	if spec.Metric != nil {
		spec.Metric.Name = trim(spec.Metric.Name)
		spec.Metric.Direction = strings.ToLower(trim(spec.Metric.Direction))
		if spec.Metric.Direction == "" {
			spec.Metric.Direction = "lower"
		}
		if spec.Metric.Direction != "lower" && spec.Metric.Direction != "higher" {
			return nil, bad("verify.metric.direction is lower or higher")
		}
		if spec.Metric.Parser == "" {
			spec.Metric.Parser = "regex"
		}
	}
	return &spec, nil
}

func parseAutopilot(v any) (*autopilot.Policy, error) {
	if v == nil {
		return nil, nil
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, bad("autopilot is an object")
	}
	var pol autopilot.Policy
	if err := json.Unmarshal(jsonx.Marshal(o), &pol); err != nil {
		return nil, bad("invalid autopilot: " + err.Error())
	}
	if pol.SyncMode != "" && pol.SyncMode != "independent" && pol.SyncMode != "evolve" {
		return nil, bad("autopilot.syncMode is independent or evolve")
	}
	if pol.NotifyMode != "" && pol.NotifyMode != "digest" && pol.NotifyMode != "breakthrough" && pol.NotifyMode != "quiet" {
		return nil, bad("autopilot.notifyMode is digest, breakthrough or quiet")
	}
	if pol.MaxAttempts < 0 || pol.MaxAttempts > autopilot.HardMaxAttempts {
		return nil, bad("autopilot.maxAttempts must be between 0 and 500")
	}
	for i := range pol.Tracks {
		if ag := trim(pol.Tracks[i].Agent); ag != "" && !isValidAgent(ag) {
			return nil, bad("autopilot.tracks[" + strconv.Itoa(i) + "].agent is not supported")
		}
	}
	return &pol, nil
}

func verifyFromAny(v any) *autopilot.VerifySpec {
	spec, err := parseVerify(v)
	if err != nil {
		return nil
	}
	return spec
}

func autopilotFromAny(v any) *autopilot.Policy {
	pol, err := parseAutopilot(v)
	if err != nil {
		return nil
	}
	return pol
}

func sameJSON(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	ba, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return string(ba) == string(bb)
}

func effectiveVerify(c *Card, b *Board) *autopilot.VerifySpec {
	var cv, bv *autopilot.VerifySpec
	if c != nil {
		cv = c.Verify
	}
	if b != nil {
		bv = b.Verify
	}
	if cv == nil {
		return bv
	}
	if bv == nil {
		return cv
	}
	if strings.TrimSpace(cv.Command) != "" {
		return cv
	}
	// Card only overrode policy details (e.g. reviewGate / frozenPaths); inherit board's command.
	merged := *cv
	merged.Command = bv.Command
	if merged.Goal == "" {
		merged.Goal = bv.Goal
	}
	if merged.Cwd == "" {
		merged.Cwd = bv.Cwd
	}
	if merged.Metric == nil {
		merged.Metric = bv.Metric
	}
	if len(merged.FrozenPaths) == 0 {
		merged.FrozenPaths = bv.FrozenPaths
	}
	if merged.ReviewGate == nil {
		merged.ReviewGate = bv.ReviewGate
	}
	return &merged
}

func effectiveAutopilot(c *Card, b *Board) *autopilot.Policy {
	if c != nil && c.Autopilot != nil {
		return c.Autopilot
	}
	if b != nil && b.Autopilot != nil {
		return b.Autopilot
	}
	return nil
}

func modelOf(in *jsonx.Object) (opt, error) {
	m, err := optional(in, "model")
	if err == nil && m.set && (len16(m.v) > modelMax || hasSpace(m.v)) {
		err = bad("model is one name, such as opus or gpt-5.5")
	}
	return m, err
}

func reasoningEffortOf(in *jsonx.Object) (opt, error) {
	e, err := optional(in, "reasoningEffort")
	if err == nil && e.set {
		e.v = strings.ToLower(e.v)
		if len16(e.v) > modelMax || hasSpace(e.v) {
			err = bad("reasoningEffort is one level, such as low, medium or high")
		}
	}
	return e, err
}

func (o opt) apply(p *string) {
	if o.clear {
		*p = ""
	} else if o.set {
		*p = o.v
	}
}

func columnOf(in *jsonx.Object) (string, error) {
	if !in.Has("column") {
		return "", nil
	}
	s, ok := in.Val("column").(string)
	if !ok || colIndex(s) < 0 {
		return "", bad("column is one of " + strings.Join(Columns, ", "))
	}
	return s, nil
}

// idList is a list of attachment ids: trimmed, blank ones dropped, once
// each.
func idList(in *jsonx.Object, field string) ([]string, error) {
	v := in.Val(field)
	if v == nil {
		return nil, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, bad(field + " is a list of attachment ids")
	}
	var out []string
	seen := map[string]bool{}
	for _, x := range arr {
		s, ok := x.(string)
		if !ok {
			return nil, bad(field + " is a list of attachment ids")
		}
		if s = trim(s); s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// CardModel is cardModel: the card's model, else the board's while the
// card runs the board's agent.
func CardModel(c *Card, b *Board) string {
	if c.Model != "" {
		return c.Model
	}
	ba := ""
	if b != nil {
		ba = b.Agent
	}
	if c.Agent != "" && c.Agent != ba {
		return ""
	}
	if b == nil {
		return ""
	}
	return b.Model
}

// ── Text for the chats ──────────────────────────────────────────────

// SizeText is "2.4 MB": a size as people read it.
func SizeText(bytes int64) string {
	if bytes < 1024 {
		return strconv.FormatInt(bytes, 10) + " B"
	}
	units := []string{"KB", "MB", "GB"}
	n := float64(bytes) / 1024
	i := 0
	for n >= 1024 && i < len(units)-1 {
		n /= 1024
		i++
	}
	if n >= 10 {
		return jsonx.ToString(math.Floor(n+0.5)) + " " + units[i]
	}
	// toFixed(1) rounds a tie up.
	return strconv.FormatFloat(math.Floor(n*10+0.5)/10, 'f', 1, 64) + " " + units[i]
}

// AttachmentsText is the card's files, one per line by absolute path.
func AttachmentsText(list []Attachment) string {
	if len(list) == 0 {
		return ""
	}
	lines := make([]string, len(list))
	img := false
	for i, a := range list {
		kind := "file"
		if a.Kind == "image" {
			kind, img = "image", true
		}
		lines[i] = "- `" + a.Path + "` (" + kind + ", " + SizeText(a.Bytes) + ")"
	}
	look := ""
	if img {
		look = "; look at the images"
	}
	return fmt.Sprintf("Attached files (%d) — open each by its absolute path%s:\n%s", len(list), look, strings.Join(lines, "\n"))
}

// TaskText is the card as the person wrote it, with its files.
func TaskText(c *Card) string {
	var parts []string
	for _, p := range []string{trim(c.Title), trim(c.Body), AttachmentsText(c.Attachments)} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, "\n\n")
}

// ContextMarker opens the block Alma adds under the person's task.
const ContextMarker = "\n\n---\n[Board context]"

var columnNames = map[string]string{"todo": "To do", "doing": "In progress", "review": "Review", "done": "Done"}

// ColumnPlace is a column by name and by place.
func ColumnPlace(col string) string {
	names := make([]string, len(Columns))
	for i, c := range Columns {
		names[i] = columnNames[c]
	}
	return fmt.Sprintf("%s (%s), column %d of %d (%s)", columnNames[col], col, colIndex(col)+1, len(Columns), strings.Join(names, " → "))
}

// Run is where a card's chat runs, over the card's and the board's; a
// set field (even "") wins.
type Run struct {
	Workspace, Cwd, Agent, Model *string
	// Worktree: it runs in a git worktree of its own (Board.Worktrees).
	Worktree bool
}

func pick(run *string, vals ...string) string {
	if run != nil {
		return *run
	}
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// CardPrompt is what a card's chat is told: the task, then under
// ContextMarker its board, column, the cards beside it, where it runs and
// the `alma board` commands. cards is the board's cards in order.
func CardPrompt(c *Card, b *Board, cards []*Card, column string, run Run) string {
	q := func(s string) string { return `"` + trim(collapse(s)) + `"` }
	lines := []string{
		"Added by Alma; the task is everything above the line.",
		fmt.Sprintf("You are the chat of card %s %s on the board %s (%s); when this chat started, the card stood in %s.", c.ID, q(c.Title), q(b.Name), b.ID, ColumnPlace(column)),
		"The card moves while you work — Alma moves it to Review when this chat stops, and the user moves cards too — so when asked where it is now, run `alma board card` first and answer from that.",
	}
	at := placeOf(c, b, nil)
	workspace := pick(run.Workspace, at.workspace)
	cwd := pick(run.Cwd, at.cwd)
	agent := pick(run.Agent, c.Agent, b.Agent)
	model := pick(run.Model, CardModel(c, b))
	var where []string
	for _, w := range [][2]string{{"workspace ", workspace}, {"folder ", cwd}, {"agent ", agent}, {"model ", model}} {
		if w[1] != "" {
			where = append(where, w[0]+w[1])
		}
	}
	if len(where) > 0 {
		lines = append(lines, "It runs in: "+strings.Join(where, ", ")+".")
	}
	if run.Worktree {
		lines = append(lines, "This chat has a git worktree and branch of its own, made from that folder for this card: work and commit in the folder you are in, not in the one named above, and say in your last message which branch the change is on.")
	}
	if v := effectiveVerify(c, b); v != nil && v.Command != "" {
		vLine := "Verification check for this task: `" + v.Command + "`"
		if len(v.FrozenPaths) > 0 {
			vLine += " (do NOT modify frozen paths: " + strings.Join(v.FrozenPaths, ", ") + ")"
		}
		lines = append(lines, vLine+".")
	}
	var others []*Card
	for _, o := range cards {
		if o.ID != c.ID && o.Column != "done" {
			others = append(others, o)
		}
	}
	if len(others) > 0 {
		lines = append(lines, "Other open cards on this board:")
		for _, col := range []string{"todo", "doing", "review"} {
			var these []*Card
			for _, o := range others {
				if o.Column == col {
					these = append(these, o)
				}
			}
			if len(these) == 0 {
				continue
			}
			var shown []string
			for i, o := range these {
				if i == siblingMax {
					break
				}
				shown = append(shown, o.ID+" "+q(clip(o.Title, 80)))
			}
			if len(these) > len(shown) {
				shown = append(shown, fmt.Sprintf("… %d more", len(these)-len(shown)))
			}
			lines = append(lines, "- "+columnNames[col]+": "+strings.Join(shown, "; "))
		}
	} else {
		lines = append(lines, "No other open cards on this board.")
	}
	auto := ""
	if b.Parallel > 0 {
		auto = " (auto-run is on: it may start at once in a chat of its own)"
	}
	lines = append(lines,
		"The board, through the `alma board` CLI (run it in your shell; if `alma` is not found, `~/.local/bin/alma`):",
		"- `alma board card "+c.ID+"` — this card: its board, column, chat and history (`alma board card` alone works from this chat too)",
		"- `alma board show "+b.ID+"` — the whole board",
		"- `alma board move "+c.ID+" review` — when your work is done, move this card to Review (Alma also does it when this chat stops)",
		"- `alma board add "+b.ID+" \"<title>\" --body \"<what to do, and what done means>\"` — split off a sub-task as its own card"+auto,
		"- `alma board edit <card> --body \"…\"`, `alma board send <card> \"<more work>\"` — other cards; leave Done to the user.",
	)
	return TaskText(c) + ContextMarker + " " + strings.Join(lines, "\n")
}

// SendText is a follow-up for a card's live chat: the note, then one line
// of board context under the same marker.
func SendText(c *Card, b *Board, note string) string {
	on := ""
	if b != nil {
		on = fmt.Sprintf(` on the board "%s" (%s)`, b.Name, b.ID)
	}
	return fmt.Sprintf("%s%s Card %s \"%s\"%s is back in %s. `alma board card %s` shows where it is now; `alma board move %s review` when done.", note, ContextMarker, c.ID, c.Title, on, ColumnPlace("doing"), c.ID, c.ID)
}

// ── Pause hours ─────────────────────────────────────────────────────

// MinuteRange is [from, to) in minutes into the day; to < from runs past
// midnight.
type MinuteRange [2]int

func isDigit(r rune) bool { return r >= '0' && r <= '9' }

func isColon(r rune) bool { return r == ':' || r == '：' }

func isDash(r rune) bool { return strings.ContainsRune("-–—~～到至", r) }

// rangeStart reports whether rs[i:] starts \d{1,2}(?:[:：]\d{2})?\s*[-–—~～到至].
func rangeStart(rs []rune, i int) bool {
	j := i
	for j < len(rs) && j-i < 2 && isDigit(rs[j]) {
		j++
	}
	if j == i {
		return false
	}
	try := func(k int) bool {
		for k < len(rs) && jsonx.IsJSSpace(rs[k]) {
			k++
		}
		return k < len(rs) && isDash(rs[k])
	}
	for n := j; n > i; n-- { // backtracking over \d{1,2}
		if n+2 < len(rs) && isColon(rs[n]) && isDigit(rs[n+1]) && isDigit(rs[n+2]) && try(n+3) {
			return true
		}
		if try(n) {
			return true
		}
	}
	return false
}

// splitRanges is p.split(/\s+(?=\d{1,2}(?:[:：]\d{2})?\s*[-–—~～到至])/).
func splitRanges(p string) []string {
	rs := []rune(p)
	var out []string
	last := 0
	for i := 0; i < len(rs); {
		if !jsonx.IsJSSpace(rs[i]) {
			i++
			continue
		}
		j := i
		for j < len(rs) && jsonx.IsJSSpace(rs[j]) {
			j++
		}
		// \s+ is greedy, then backtracks: the split takes the run up to a
		// place the lookahead holds.
		k := j
		for ; k > i; k-- {
			if rangeStart(rs, k) {
				break
			}
		}
		if k > i {
			out = append(out, string(rs[last:i]))
			last = k
		}
		i = j
	}
	return append(out, string(rs[last:]))
}

// parseRange is RANGE_RE: ^(\d{1,2})(?:[:：](\d{2}))?\s*[-–—~～到至]\s*(\d{1,2})(?:[:：](\d{2}))?$.
func parseRange(s string) (h1, m1, h2, m2 int, ok bool) {
	rs := []rune(s)
	i := 0
	num := func(min, max int) (int, bool) {
		j := i
		for j < len(rs) && j-i < max && isDigit(rs[j]) {
			j++
		}
		if j-i < min {
			return 0, false
		}
		n, _ := strconv.Atoi(string(rs[i:j]))
		i = j
		return n, true
	}
	clock := func() (int, int, bool) {
		h, ok := num(1, 2)
		if !ok {
			return 0, 0, false
		}
		m := 0
		if i < len(rs) && isColon(rs[i]) {
			save := i
			i++
			if v, ok := num(2, 2); ok {
				m = v
			} else {
				i = save
			}
		}
		return h, m, true
	}
	if h1, m1, ok = clock(); !ok {
		return
	}
	for i < len(rs) && jsonx.IsJSSpace(rs[i]) {
		i++
	}
	if i >= len(rs) || !isDash(rs[i]) {
		return 0, 0, 0, 0, false
	}
	i++
	for i < len(rs) && jsonx.IsJSSpace(rs[i]) {
		i++
	}
	if h2, m2, ok = clock(); !ok || i != len(rs) {
		return 0, 0, 0, 0, false
	}
	return h1, m1, h2, m2, true
}

func isPauseSep(r rune) bool { return strings.ContainsRune(",，;；、\n", r) }

// ParsePause reads pause hours: ranges like "14:00-18:00" or "20-2",
// split by commas, semicolons or spaces between ranges; "" is none. ok is
// false when one is not a range.
func ParsePause(raw string) ([]MinuteRange, bool) {
	var parts []string
	for _, p := range strings.FieldsFunc(raw, isPauseSep) {
		if p = trim(p); p != "" {
			parts = append(parts, splitRanges(p)...)
		}
	}
	out := []MinuteRange{}
	for _, part := range parts {
		h1, m1, h2, m2, ok := parseRange(trim(part))
		if !ok || h1 > 24 || h2 > 24 || m1 > 59 || m2 > 59 {
			return nil, false
		}
		from, to := (h1*60+m1)%1440, (h2*60+m2)%1440
		if from == to {
			return nil, false
		}
		out = append(out, MinuteRange{from, to})
	}
	if len(out) > 24 {
		return nil, false
	}
	return out, true
}

func formatRange(r MinuteRange) string {
	return fmt.Sprintf("%02d:%02d-%02d:%02d", r[0]/60, r[0]%60, r[1]/60, r[1]%60)
}

// PausedAt reports whether at (local time) falls in the pause hours.
func PausedAt(pause string, at time.Time) bool {
	if pause == "" {
		return false
	}
	ranges, ok := ParsePause(pause)
	if !ok {
		return false
	}
	now := at.Hour()*60 + at.Minute()
	for _, r := range ranges {
		if r[0] < r[1] {
			if now >= r[0] && now < r[1] {
				return true
			}
		} else if now >= r[0] || now < r[1] {
			return true
		}
	}
	return false
}

// ── Files ───────────────────────────────────────────────────────────

var imageTypes = map[string]string{
	"png": "image/png", "jpg": "image/jpeg", "jpeg": "image/jpeg", "gif": "image/gif", "webp": "image/webp",
	"heic": "image/heic", "heif": "image/heif", "bmp": "image/bmp", "tif": "image/tiff", "tiff": "image/tiff",
	"svg": "image/svg+xml",
}

var fileTypes = map[string]string{
	"pdf": "application/pdf", "txt": "text/plain; charset=utf-8", "md": "text/markdown; charset=utf-8",
	"log": "text/plain; charset=utf-8", "csv": "text/csv; charset=utf-8", "json": "application/json",
	"html": "text/html; charset=utf-8", "zip": "application/zip", "mp4": "video/mp4", "mov": "video/quicktime",
	"mp3": "audio/mpeg", "wav": "audio/wav",
}

// SniffImage is what an image's first bytes say it is, or "".
func SniffImage(head []byte) string {
	n := len(head)
	switch {
	case n >= 8 && string(head[:4]) == "\x89PNG":
		return "png"
	case n >= 3 && head[0] == 0xff && head[1] == 0xd8 && head[2] == 0xff:
		return "jpg"
	case n >= 6 && (string(head[:6]) == "GIF87a" || string(head[:6]) == "GIF89a"):
		return "gif"
	case n >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		return "webp"
	case n >= 12 && string(head[4:8]) == "ftyp" && contains([]string{"heic", "heix", "hevc", "mif1", "msf1"}, string(head[8:12])):
		return "heic"
	}
	return ""
}

// extname is path.extname: the last dot's part of the base name, "" for
// a dotfile (and for ".." alone).
func extname(name string) string {
	base := name
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	i := strings.LastIndexByte(base, '.')
	if i <= 0 || base == ".." {
		return ""
	}
	return base[i:]
}

func extOf(name string) string { return strings.ToLower(strings.TrimPrefix(extname(name), ".")) }

// AttachmentName is a file name that stays one plain name in the card's
// folder: no folders, no control characters, an image's extension when
// it lacks one.
func AttachmentName(raw, sniffed string) string {
	name := strings.ReplaceAll(raw, `\`, "/")
	name = name[strings.LastIndexByte(name, '/')+1:]
	name = trim(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name))
	if name == "" || name == "." || name == ".." {
		name = "file"
		if sniffed != "" {
			name = "image"
		}
	}
	if sniffed != "" && imageTypes[extOf(name)] == "" {
		name += "." + sniffed
	}
	if len16(name) > 120 {
		ext := slice16(extname(name), 16)
		name = slice16(name, 120-len16(ext)) + ext
	}
	return name
}

// mimeLike is /^[\w.+-]+\/[\w.+-]+/.
func mimeLike(s string) bool {
	word := func(i int) int {
		j := i
		for j < len(s) {
			c := s[j]
			if c == '_' || c == '.' || c == '+' || c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
				j++
				continue
			}
			break
		}
		return j
	}
	i := word(0)
	if i == 0 || i >= len(s) || s[i] != '/' {
		return false
	}
	return word(i+1) > i+1
}
