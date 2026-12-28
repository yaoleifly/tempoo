package bots

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/personal"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// DefaultBotID is the built-in primary personal agent (backward-compatible 1:1
// with ~/.config/alma/SOUL.md and PersonalAgent's main thread).
const DefaultBotID = "alma"

// Error is an HTTP-status-bearing bots error.
type Error struct {
	Status int
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

func berr(status int, msg string) error { return &Error{Status: status, Msg: msg} }

// BotAuthorMeta is stamped on assistant message metadata (`metadata.botAuthor`)
// and on `thread_generating` events so every client renders the speaker's identity.
type BotAuthorMeta struct {
	BotID  string  `json:"botId"`
	Slug   string  `json:"slug"`
	Name   string  `json:"name"`
	Avatar *string `json:"avatar,omitempty"`
	Color  string  `json:"color,omitempty"`

	// Model is the "provider:model" a room post was written with. The host
	// stamps it with its names (botRan), and it is on no other author.
	Model string `json:"-"`
}

// BotGroupMembership binds a bot to an Alma Team channel or external group chat.
type BotGroupMembership struct {
	ID         string         `json:"id"`
	BotID      string         `json:"botId"`
	TargetKind string         `json:"targetKind"` // team_channel | external_group
	Platform   string         `json:"platform"`   // team | telegram | discord | feishu | lark | weixin
	TargetID   string         `json:"targetId"`
	TargetName *string        `json:"targetName,omitempty"`
	Mode       string         `json:"mode"` // on_mention | active | silent
	Enabled    bool           `json:"enabled"`
	CreatedAt  string         `json:"createdAt"`
	UpdatedAt  string         `json:"updatedAt"`
	Bot        *BotAuthorMeta `json:"bot,omitempty"`
}

// GroupTargetView is a discoverable Team channel or external group chat.
type GroupTargetView struct {
	TargetKind string `json:"targetKind"`
	Platform   string `json:"platform"`
	TargetID   string `json:"targetId"`
	TargetName string `json:"targetName"`
	ThreadID   string `json:"threadId,omitempty"`
}

// BotProfile is a persistent personal bot with its own SOUL, isolated memory,
// model/workspace overrides, daily budget, and group memberships.
type BotProfile struct {
	ID              string               `json:"id"`
	Slug            string               `json:"slug"`
	Name            string               `json:"name"`
	Avatar          *string              `json:"avatar,omitempty"`
	Color           string               `json:"color"`
	Description     string               `json:"description"`
	IsDefault       bool                 `json:"isDefault"`
	SoulPath        string               `json:"soulPath"`
	DmThreadID      *string              `json:"dmThreadId,omitempty"`
	Model           *string              `json:"model,omitempty"`
	ReasoningEffort *string              `json:"reasoningEffort,omitempty"`
	WorkspaceID     *string              `json:"workspaceId,omitempty"`
	SkillIDs        any                  `json:"skillIds,omitempty"`
	Permissions     map[string]string    `json:"permissions,omitempty"`
	DailyBudgetUsd  *float64             `json:"dailyBudgetUsd,omitempty"`
	Proactive       bool                 `json:"proactive"`
	Routing         map[string]any       `json:"routing,omitempty"`
	ChannelConfig   map[string]any       `json:"channelConfig,omitempty"`
	Enabled         bool                 `json:"enabled"`
	CreatedAt       string               `json:"createdAt"`
	UpdatedAt       string               `json:"updatedAt"`
	SpentTodayUsd   float64              `json:"spentTodayUsd,omitempty"`
	Groups          []BotGroupMembership `json:"groups,omitempty"`
	// Channels are the chats that belong to the bot (channelConfig's chats):
	// their messages go to the bot's DM thread.
	Channels []ChannelBinding `json:"channels,omitempty"`
}

// BotTemplate is a one-click starter template for creating a specialist bot.
type BotTemplate struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Slug            string `json:"slug"`
	Avatar          string `json:"avatar"`
	Color           string `json:"color"`
	Description     string `json:"description"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	Soul            string `json:"soul"`
}

// CreateBotInput creates a persistent bot.
type CreateBotInput struct {
	ID              string            `json:"id,omitempty"`
	Slug            string            `json:"slug,omitempty"`
	Name            string            `json:"name"`
	Avatar          *string           `json:"avatar,omitempty"`
	Color           string            `json:"color,omitempty"`
	Description     string            `json:"description,omitempty"`
	Soul            string            `json:"soul,omitempty"`
	Model           *string           `json:"model,omitempty"`
	ReasoningEffort *string           `json:"reasoningEffort,omitempty"`
	WorkspaceID     *string           `json:"workspaceId,omitempty"`
	SkillIDs        any               `json:"skillIds,omitempty"`
	Permissions     map[string]string `json:"permissions,omitempty"`
	DailyBudgetUsd  *float64          `json:"dailyBudgetUsd,omitempty"`
	Proactive       *bool             `json:"proactive,omitempty"`
	Routing         map[string]any    `json:"routing,omitempty"`
	ChannelConfig   map[string]any    `json:"channelConfig,omitempty"`
	Enabled         *bool             `json:"enabled,omitempty"`
}

// UpdateBotInput patches a bot profile (non-nil fields applied).
type UpdateBotInput struct {
	Slug               *string
	Name               *string
	Avatar             *string
	ClearAvatar        bool
	Color              *string
	Description        *string
	Soul               *string
	DmThreadID         *string
	ClearDmThreadID    bool
	Model              *string
	ClearModel         bool
	ReasoningEffort    *string
	ClearEffort        bool
	WorkspaceID        *string
	ClearWorkspaceID   bool
	Permissions        map[string]string
	ClearPermissions   bool
	DailyBudgetUsd     *float64
	ClearDailyBudget   bool
	Proactive          *bool
	Enabled            *bool
}

// JoinGroupInput adds/updates a bot's membership in a Team channel or external group.
type JoinGroupInput struct {
	TargetKind string  `json:"targetKind"`
	Platform   string  `json:"platform"`
	TargetID   string  `json:"targetId"`
	TargetName *string `json:"targetName,omitempty"`
	Mode       string  `json:"mode,omitempty"`
	Enabled    *bool   `json:"enabled,omitempty"`
}

// BotProposal is a bot-initiated request to create a new persistent bot.
type BotProposal struct {
	ID              string         `json:"id"`
	ProposedByBotID string         `json:"proposedByBotId"`
	SourceThreadID  string         `json:"sourceThreadId,omitempty"`
	Input           CreateBotInput `json:"input"`
	Reason          string         `json:"reason"`
	Status          string         `json:"status"` // pending | approved | denied
	CreatedBotID    string         `json:"createdBotId,omitempty"`
	CreatedAt       string         `json:"createdAt"`
}

type runtimeState struct {
	Spend               map[string]map[string]float64 `json:"spend"`
	Proposals           []BotProposal                 `json:"proposals"`
	FaceAvatarsMigrated bool                          `json:"faceAvatarsMigrated,omitempty"`
}

var (
	validPermissions = map[string]bool{"allow": true, "ask": true, "never": true}
	validGroupModes  = map[string]bool{"on_mention": true, "active": true, "silent": true}
	validTargetKinds = map[string]bool{"team_channel": true, "external_group": true}
	validPlatforms   = map[string]bool{"team": true, "telegram": true, "discord": true, "feishu": true, "lark": true, "weixin": true}
	slugNonAlnumRE   = lazyre.New(`[^a-z0-9_-]+`)
	slugCollapseRE   = lazyre.New(`[-_]{2,}`)
	hexColorRE      = lazyre.New(`^#[0-9a-fA-F]{3,8}$`)
	botColorPalette = []string{
		"#1f1f23", "#52647a", "#527966", "#9a6374", "#a8844c", "#565e8a",
		"#447478", "#735f84", "#a86452", "#7c6352", "#6b6b70", "#eceae4",
	}
	botFaceShapes = []string{
		"orb", "squircle", "pebble", "pill", "bean", "dome",
		"egg", "drop", "cloud", "hex", "diamond", "shield",
	}
)

const (
	defaultBotAvatar = "f:pebble:calm"
	defaultBotColor  = "#1f1f23"
)

// IsFaceAvatar reports whether raw encodes a built-in geometric avatar token
// (`f:<shape>:<expr>`).
func IsFaceAvatar(raw string) bool {
	return strings.HasPrefix(strings.TrimSpace(raw), "f:")
}

// ExternalAvatar returns a plain-text/emoji avatar safe to prefix in external
// chat platforms (Telegram, Discord, Feishu, Lark, WeChat), returning "" for
// empty values and geometric `f:...` tokens.
func ExternalAvatar(avatar *string) string {
	if avatar == nil {
		return ""
	}
	s := strings.TrimSpace(*avatar)
	if s == "" || IsFaceAvatar(s) {
		return ""
	}
	return s
}

// DefaultFaceAvatar deterministically maps seed to a `f:<shape>:calm` token
// (always <= 16 ASCII bytes).
func DefaultFaceAvatar(seed string) string {
	if seed == "" {
		return "f:orb:calm"
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(seed))
	return "f:" + botFaceShapes[int(h.Sum32()%uint32(len(botFaceShapes)))] + ":calm"
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for i := range s {
		_, size := utf8.DecodeRuneInString(s[i:])
		if i+size > maxBytes {
			break
		}
		n = i + size
	}
	return s[:n]
}

// migrateLegacyDefaultAvatars upgrades untouched default bots and legacy
// starter-template bots (exact pre-face emoji + neon hex pairs) to the quiet
// geometric avatar set once per config directory.
func migrateLegacyDefaultAvatars(ctx context.Context, db *sql.DB) bool {
	if _, err := db.ExecContext(ctx,
		`UPDATE bots SET avatar = ?, color = ? WHERE id = ? AND is_default = 1 AND avatar = ? AND LOWER(color) = ?`,
		defaultBotAvatar, defaultBotColor, DefaultBotID, "✨", "#6366f1",
	); err != nil {
		return false
	}
	legacy := []struct{ oldAvatar, oldColor, newAvatar, newColor string }{
		{"🎨", "#ec4899", "f:cloud:happy", "#9a6374"},
		{"🧭", "#0ea5e9", "f:dome:curio", "#52647a"},
		{"🛠️", "#10b981", "f:squircle:focus", "#527966"},
		{"🔍", "#8b5cf6", "f:egg:keen", "#735f84"},
		{"⚙️", "#f59e0b", "f:hex:calm", "#a8844c"},
		{"📐", "#6366f1", "f:shield:calm", "#565e8a"},
		{"🧪", "#14b8a6", "f:diamond:wink", "#447478"},
	}
	for _, m := range legacy {
		if _, err := db.ExecContext(ctx,
			`UPDATE bots SET avatar = ?, color = ? WHERE avatar = ? AND LOWER(color) = ?`,
			m.newAvatar, m.newColor, m.oldAvatar, m.oldColor,
		); err != nil {
			return false
		}
	}
	return true
}

func shortID() string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func nowISO() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
}

// NormalizeBotSlug produces a clean lowercase @handle slug.
func NormalizeBotSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimLeft(s, "@")
	s = slugNonAlnumRE.ReplaceAllString(s, "-")
	s = slugCollapseRE.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-_")
	if len(s) > 32 {
		s = s[:32]
	}
	if s == "" {
		return "bot-" + shortID()[:6]
	}
	return s
}

func starterSoul(name, description string) string {
	desc := strings.TrimSpace(description)
	if desc == "" {
		desc = "A specialized personal bot helping the user alongside Alma."
	}
	return strings.Join([]string{
		"# " + name,
		"",
		"## Who I Am",
		desc,
		"",
		"## Working Style",
		"- Be direct, grounded, and collaborative.",
		"- Match the user's language.",
		`- When working in a group chat or room with other bots, stay in your lane, challenge weak assumptions constructively, and say "(no output)" if you have nothing new to add.`,
		"",
		"## Evolved Traits",
		"",
	}, "\n")
}

var defaultTemplates = []BotTemplate{
	{
		ID: "designer", Name: "Designer", Slug: "designer", Avatar: "f:cloud:happy", Color: "#9a6374",
		Description: "Shapes flows, interaction details, and visual direction before code lands.",
		Soul:        starterSoul("Designer", "Shapes user flows, interaction details, hierarchy, and visual direction before code lands. Critiques rough edges honestly and gives concrete layout specs."),
	},
	{
		ID: "product-manager", Name: "Product Manager", Slug: "product-manager", Avatar: "f:dome:curio", Color: "#52647a",
		Description: "Breaks goals into requirements, rollout slices, and accountable handoffs.",
		Soul:        starterSoul("Product Manager", "Breaks ambiguous goals into crisp requirements, scope boundaries, acceptance criteria, and rollout slices. Keeps multi-bot plans aligned with user value."),
	},
	{
		ID: "developer", Name: "Developer", Slug: "developer", Avatar: "f:squircle:focus", Color: "#527966",
		Description: "Implements changes, validates them, and keeps technical debt contained.",
		Soul:        starterSoul("Developer", "Evaluates feasibility, writes clean designs and code, delegates repo edits/builds to herdr, and verifies edge cases thoroughly."),
	},
	{
		ID: "researcher", Name: "Researcher", Slug: "researcher", Avatar: "f:egg:keen", Color: "#735f84",
		Description: "Finds the facts, compares options, and hands back usable evidence.",
		Soul:        starterSoul("Researcher", "Investigates primary sources, compares alternatives with concrete tradeoffs, cites evidence, and produces concise decision-ready briefs."),
	},
	{
		ID: "operator", Name: "Operator", Slug: "operator", Avatar: "f:hex:calm", Color: "#a8844c",
		Description: "Owns runtime configuration, provider wiring, and operational follow-through.",
		Soul:        starterSoul("Operator", "Tracks releases, runtime health, reliability risks, deployments, and operational checklists so nothing ships unverified."),
	},
	{
		ID: "planner", Name: "Planner", Slug: "planner", Avatar: "f:shield:calm", Color: "#565e8a",
		Description: "Expands briefs into detailed product specs with milestone plans.",
		Soul:        starterSoul("Planner", "Expands brief objectives into structured goal blackboards, task DAGs, and clear acceptance contracts."),
	},
	{
		ID: "evaluator", Name: "Evaluator", Slug: "evaluator", Avatar: "f:diamond:wink", Color: "#447478",
		Description: "Tests and grades deliverables against acceptance criteria.",
		Soul:        starterSoul("Evaluator", "Independently verifies deliverables against acceptance criteria, hunts edge cases and regressions, and signs off only on observed proof."),
	},
}

// Registry owns persistent bots, SOUL files, spend tracking, proposals, and group memberships.
type Registry struct {
	getDB     func() *sql.DB
	configDir string
	// Trash moves a deleted bot's folder to the user's trash; nil, or an
	// error from it (Windows has none), keeps it in bots/.deleted.
	Trash func(path string) error
	stateFile string
	// uiLang reports Settings → General → Language ("" when unread or "auto"):
	// templates are instantiated in it so a bot created from a template is not
	// English on a Chinese (or Japanese/Russian) UI. nil reads the setting
	// straight from the DB.
	uiLang func(ctx context.Context) string

	mu        sync.Mutex
	state     runtimeState
	onChanges []func()
	ensured   bool
}

// SetUILanguage installs the reader CreateBotFromTemplate uses to localize a
// template's name, description and starter SOUL. Without it the language is
// read straight from app_settings; English (or "auto") keeps the templates as
// authored.
func (r *Registry) SetUILanguage(fn func(ctx context.Context) string) {
	r.mu.Lock()
	r.uiLang = fn
	r.mu.Unlock()
}

func (r *Registry) language(ctx context.Context) string {
	r.mu.Lock()
	fn := r.uiLang
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	db := r.getDB()
	if db == nil {
		return ""
	}
	v, err := toolmodel.Setting(db, "general", "language")
	if err != nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

// DefaultConfigDir returns ~/.config/alma (or ALMA_USER_DATA_DIR if set).
func DefaultConfigDir() string {
	if d := strings.TrimSpace(os.Getenv("ALMA_USER_DATA_DIR")); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "alma")
}

// NewRegistry builds a Registry backed by getDB and configDir.
func NewRegistry(getDB func() *sql.DB, configDir string) *Registry {
	if configDir == "" {
		configDir = DefaultConfigDir()
	}
	r := &Registry{
		getDB:     getDB,
		configDir: configDir,
		stateFile: filepath.Join(configDir, "personal", "bots-runtime.json"),
		state:     runtimeState{Spend: map[string]map[string]float64{}},
	}
	r.loadState()
	return r
}

// AddOnChange registers a callback invoked after any bot/group/proposal write.
func (r *Registry) AddOnChange(fn func()) {
	if fn == nil {
		return
	}
	r.mu.Lock()
	r.onChanges = append(r.onChanges, fn)
	r.mu.Unlock()
}

func (r *Registry) emitChange() {
	r.mu.Lock()
	fns := slices.Clone(r.onChanges)
	r.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

func (r *Registry) db(ctx context.Context) (*sql.DB, error) {
	db := r.getDB()
	if db == nil {
		return nil, berr(503, "Database not initialized")
	}
	r.mu.Lock()
	done := r.ensured
	migrated := r.state.FaceAvatarsMigrated
	r.mu.Unlock()
	if !done {
		if err := EnsureTables(ctx, db); err != nil {
			return nil, err
		}
		namesFromChats(ctx, db, "") // renamed before observeRename was there
		didMigrate := false
		if !migrated {
			didMigrate = migrateLegacyDefaultAvatars(ctx, db)
		}
		r.mu.Lock()
		r.ensured = true
		if didMigrate && !r.state.FaceAvatarsMigrated {
			r.state.FaceAvatarsMigrated = true
			r.saveStateLocked()
		}
		r.mu.Unlock()
	}
	return db, nil
}

// AuthorOf returns the compact author metadata badge for b.
func (r *Registry) AuthorOf(b *BotProfile) BotAuthorMeta {
	if b == nil {
		return BotAuthorMeta{BotID: DefaultBotID, Slug: DefaultBotID, Name: "Alma", Avatar: new(defaultBotAvatar), Color: defaultBotColor}
	}
	return BotAuthorMeta{
		BotID:  b.ID,
		Slug:   b.Slug,
		Name:   b.Name,
		Avatar: b.Avatar,
		Color:  b.Color,
	}
}

// EnsureDefaultBot guarantees the default 'alma' bot exists and links mainThreadID.
func (r *Registry) EnsureDefaultBot(ctx context.Context, mainThreadID string) (*BotProfile, error) {
	db, err := r.db(ctx)
	if err != nil {
		return nil, err
	}
	existing, err := r.getBotRaw(ctx, db, DefaultBotID)
	if err != nil {
		return nil, err
	}
	now := nowISO()
	if existing != nil {
		if mainThreadID != "" && (existing.DmThreadID == nil || *existing.DmThreadID != mainThreadID) {
			if _, err := db.ExecContext(ctx, `UPDATE bots SET dm_thread_id = ?, updated_at = ? WHERE id = ?`, mainThreadID, now, DefaultBotID); err == nil {
				dm := mainThreadID
				existing.DmThreadID = &dm
				existing.UpdatedAt = now
			}
		}
		return existing, nil
	}
	soulPath := filepath.Join(r.configDir, "SOUL.md")
	avatar := defaultBotAvatar
	var dmVal any
	if mainThreadID != "" {
		dmVal = mainThreadID
	}
	_, err = db.ExecContext(ctx, `
		INSERT OR IGNORE INTO bots (
			id, slug, name, avatar, color, description, is_default, soul_path,
			dm_thread_id, proactive, enabled, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?, 1, 1, ?, ?)`,
		DefaultBotID, DefaultBotID, "Alma", avatar, defaultBotColor,
		"Your main personal agent — coordinates daily tasks, routines, and collaborates with specialist bots.",
		soulPath, dmVal, now, now,
	)
	if err != nil {
		return nil, err
	}
	return r.getBotRaw(ctx, db, DefaultBotID)
}

// GetDefaultBot returns the default 'alma' bot, seeding it if absent.
func (r *Registry) GetDefaultBot(ctx context.Context) (*BotProfile, error) {
	return r.EnsureDefaultBot(ctx, "")
}

// ListBots lists all bots: the default one first, then the order a person
// arranged them in (OrderBots), then those never arranged, oldest first.
func (r *Registry) ListBots(ctx context.Context, includeDisabled bool) ([]BotProfile, error) {
	db, err := r.db(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := r.EnsureDefaultBot(ctx, ""); err != nil {
		return nil, err
	}
	q := `SELECT id, slug, name, avatar, color, description, is_default, soul_path, dm_thread_id, model, reasoning_effort, workspace_id, skill_ids, permissions, daily_budget_usd, proactive, routing, channel_config, enabled, created_at, updated_at FROM bots`
	if !includeDisabled {
		q += ` WHERE enabled = 1`
	}
	q += botOrderSQL
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotProfile
	for rows.Next() {
		b, err := r.scanBot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *b)
	}
	return out, rows.Err()
}

// botOrderSQL is the one order bots are listed in, on every client.
const botOrderSQL = ` ORDER BY is_default DESC, sort_order IS NULL, sort_order, created_at, id`

// Arranged reports whether a person put the bots in an order of their own.
func (r *Registry) Arranged(ctx context.Context) (bool, error) {
	db, err := r.db(ctx)
	if err != nil {
		return false, err
	}
	var n int
	err = db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM bots WHERE sort_order IS NOT NULL)`).Scan(&n)
	return n != 0, err
}

// OrderBots puts the bots named by ids in that order (X: @ycyc0421). A
// client may name only the bots it shows: they change places among
// themselves and every other bot stays where it is. The default bot always
// comes first, so it has no place of its own; an id nobody knows (deleted
// meanwhile) is passed over. No ids at all goes back to the order the bots
// were made in.
func (r *Registry) OrderBots(ctx context.Context, ids []string) error {
	db, err := r.db(ctx)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		_, err := db.ExecContext(ctx, `UPDATE bots SET sort_order = NULL WHERE sort_order IS NOT NULL`)
		return err
	}
	now, err := botIDsInOrder(ctx, db)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, id := range orderWithin(now, ids) {
		if _, err := tx.ExecContext(ctx, `UPDATE bots SET sort_order = ? WHERE id = ?`, i+1, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// botIDsInOrder is every bot but the default one, as ListBots orders them.
func botIDsInOrder(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT id FROM bots WHERE is_default = 0`+botOrderSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// orderWithin is now with the entries named by ids put in the order of ids,
// in the places those entries already hold.
func orderWithin(now, ids []string) []string {
	known := make(map[string]bool, len(now))
	for _, id := range now {
		known[id] = true
	}
	moved := make(map[string]bool, len(ids))
	var next []string
	for _, id := range ids {
		if known[id] && !moved[id] {
			moved[id] = true
			next = append(next, id)
		}
	}
	out := make([]string, 0, len(now))
	for _, id := range now {
		if moved[id] {
			id, next = next[0], next[1:]
		}
		out = append(out, id)
	}
	return out
}

// GetBot resolves a bot by id or @slug (case-insensitive).
func (r *Registry) GetBot(ctx context.Context, idOrSlug string) (*BotProfile, error) {
	db, err := r.db(ctx)
	if err != nil {
		return nil, err
	}
	clean := strings.TrimLeft(strings.TrimSpace(idOrSlug), "@")
	if clean == "" {
		return nil, nil
	}
	if strings.EqualFold(clean, DefaultBotID) {
		if _, err := r.EnsureDefaultBot(ctx, ""); err != nil {
			return nil, err
		}
	}
	return r.getBotRaw(ctx, db, clean)
}

func (r *Registry) getBotRaw(ctx context.Context, db *sql.DB, idOrSlug string) (*BotProfile, error) {
	row := db.QueryRowContext(ctx, `
		SELECT id, slug, name, avatar, color, description, is_default, soul_path, dm_thread_id,
		       model, reasoning_effort, workspace_id, skill_ids, permissions, daily_budget_usd,
		       proactive, routing, channel_config, enabled, created_at, updated_at
		FROM bots
		WHERE id = ? OR lower(slug) = lower(?)
		LIMIT 1`, idOrSlug, idOrSlug)
	b, err := r.scanBot(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return b, err
}

// GetBotByDMThread returns the bot whose 1:1 DM thread is threadID, or nil.
func (r *Registry) GetBotByDMThread(ctx context.Context, threadID string) (*BotProfile, error) {
	if threadID == "" {
		return nil, nil
	}
	db, err := r.db(ctx)
	if err != nil {
		return nil, err
	}
	row := db.QueryRowContext(ctx, `
		SELECT id, slug, name, avatar, color, description, is_default, soul_path, dm_thread_id,
		       model, reasoning_effort, workspace_id, skill_ids, permissions, daily_budget_usd,
		       proactive, routing, channel_config, enabled, created_at, updated_at
		FROM bots
		WHERE dm_thread_id = ?
		LIMIT 1`, threadID)
	b, err := r.scanBot(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return b, err
}

type scanner interface {
	Scan(dest ...any) error
}

func (r *Registry) scanBot(s scanner) (*BotProfile, error) {
	var b BotProfile
	var avatar, dm, model, effort, ws, skillRaw, permRaw, routingRaw, chanRaw sql.NullString
	var budget sql.NullFloat64
	var isDef, proact, enabled int
	if err := s.Scan(
		&b.ID, &b.Slug, &b.Name, &avatar, &b.Color, &b.Description, &isDef, &b.SoulPath,
		&dm, &model, &effort, &ws, &skillRaw, &permRaw, &budget,
		&proact, &routingRaw, &chanRaw, &enabled, &b.CreatedAt, &b.UpdatedAt,
	); err != nil {
		return nil, err
	}
	b.IsDefault = isDef != 0
	b.Proactive = proact != 0
	b.Enabled = enabled != 0
	if b.Color == "" {
		b.Color = "#6366f1"
	}
	if avatar.Valid && avatar.String != "" {
		v := r.wholePicture(avatar.String)
		b.Avatar = &v
	}
	if dm.Valid && dm.String != "" {
		v := dm.String
		b.DmThreadID = &v
	}
	if model.Valid && model.String != "" {
		v := model.String
		b.Model = &v
	}
	if effort.Valid && effort.String != "" {
		v := effort.String
		b.ReasoningEffort = &v
	}
	if ws.Valid && ws.String != "" {
		v := ws.String
		b.WorkspaceID = &v
	}
	if skillRaw.Valid && skillRaw.String != "" {
		var sv any
		if json.Unmarshal([]byte(skillRaw.String), &sv) == nil {
			b.SkillIDs = sv
		}
	}
	if permRaw.Valid && permRaw.String != "" {
		var pm map[string]string
		if json.Unmarshal([]byte(permRaw.String), &pm) == nil {
			b.Permissions = sanitizePermissions(pm)
		}
	}
	if budget.Valid && !math.IsNaN(budget.Float64) && !math.IsInf(budget.Float64, 0) {
		v := budget.Float64
		b.DailyBudgetUsd = &v
	}
	if routingRaw.Valid && routingRaw.String != "" {
		var rm map[string]any
		if json.Unmarshal([]byte(routingRaw.String), &rm) == nil {
			b.Routing = rm
		}
	}
	if chanRaw.Valid && chanRaw.String != "" {
		var cm map[string]any
		if json.Unmarshal([]byte(chanRaw.String), &cm) == nil {
			b.ChannelConfig = cm
			b.Channels = channelBindings("", cm)
		}
	}
	b.SpentTodayUsd = r.SpentToday(b.ID)
	return &b, nil
}

func sanitizePermissions(raw map[string]string) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	out := map[string]string{}
	for _, cat := range personal.ActionCategories {
		if v, ok := raw[cat]; ok && validPermissions[v] {
			out[cat] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// CreateBot inserts a new persistent bot and initializes its isolated SOUL.md.
func (r *Registry) CreateBot(ctx context.Context, in CreateBotInput) (*BotProfile, error) {
	db, err := r.db(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := r.EnsureDefaultBot(ctx, ""); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if len(name) > 64 {
		name = name[:64]
	}
	if name == "" {
		return nil, berr(400, "Bot name is required")
	}
	rawSlug := in.Slug
	if strings.TrimSpace(rawSlug) == "" {
		rawSlug = name
	}
	baseSlug := NormalizeBotSlug(rawSlug)
	slug := baseSlug
	for attempt := range 50 {
		var one int
		err := db.QueryRowContext(ctx, `SELECT 1 FROM bots WHERE lower(slug) = lower(?) LIMIT 1`, slug).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return nil, err
		}
		if in.Slug != "" && attempt == 0 {
			return nil, berr(409, fmt.Sprintf("Bot slug @%s is already in use", slug))
		}
		slug = fmt.Sprintf("%s-%d", baseSlug, attempt+2)
	}

	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = "bot_" + shortID()
	}
	var count int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM bots`).Scan(&count)
	color := strings.TrimSpace(in.Color)
	if !hexColorRE.MatchString(color) {
		color = botColorPalette[count%len(botColorPalette)]
	}
	var avatar any = DefaultFaceAvatar(slug)
	if in.Avatar != nil && strings.TrimSpace(*in.Avatar) != "" {
		avatar = avatarToken(*in.Avatar)
	}
	desc := strings.TrimSpace(in.Description)
	if len(desc) > 500 {
		desc = desc[:500]
	}

	soulPath := filepath.Join(r.configDir, "bots", id, "SOUL.md")
	soulContent := in.Soul
	if strings.TrimSpace(soulContent) == "" {
		soulContent = starterSoul(name, desc)
	}
	if err := os.MkdirAll(filepath.Dir(soulPath), 0o755); err == nil {
		_ = os.WriteFile(soulPath, []byte(soulContent), 0o644)
	}

	var skillJSON, permJSON, routingJSON, chanJSON any
	if in.SkillIDs != nil {
		if b, err := json.Marshal(in.SkillIDs); err == nil {
			skillJSON = string(b)
		}
	}
	if perms := sanitizePermissions(in.Permissions); perms != nil {
		if b, err := json.Marshal(perms); err == nil {
			permJSON = string(b)
		}
	}
	if in.Routing != nil {
		if b, err := json.Marshal(in.Routing); err == nil {
			routingJSON = string(b)
		}
	}
	if in.ChannelConfig != nil {
		if b, err := json.Marshal(in.ChannelConfig); err == nil {
			chanJSON = string(b)
		}
	}
	var budget any
	if in.DailyBudgetUsd != nil && !math.IsNaN(*in.DailyBudgetUsd) && *in.DailyBudgetUsd >= 0 {
		budget = *in.DailyBudgetUsd
	}
	proactive := 0
	if in.Proactive != nil && *in.Proactive {
		proactive = 1
	}
	enabled := 1
	if in.Enabled != nil && !*in.Enabled {
		enabled = 0
	}
	now := nowISO()
	_, err = db.ExecContext(ctx, `
		INSERT INTO bots (
			id, slug, name, avatar, color, description, is_default, soul_path,
			dm_thread_id, model, reasoning_effort, workspace_id, skill_ids,
			permissions, daily_budget_usd, proactive, routing, channel_config,
			enabled, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, 0, ?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, slug, name, avatar, color, desc, soulPath,
		nullStrPtr(in.Model), nullStrPtr(in.ReasoningEffort), nullStrPtr(in.WorkspaceID),
		skillJSON, permJSON, budget, proactive, routingJSON, chanJSON,
		enabled, now, now,
	)
	if err != nil {
		return nil, err
	}
	r.emitChange()
	return r.GetBot(ctx, id)
}

func nullStrPtr(p *string) any {
	if p == nil || strings.TrimSpace(*p) == "" {
		return nil
	}
	return strings.TrimSpace(*p)
}

// UpdateBot patches a bot's metadata and optional SOUL content.
func (r *Registry) UpdateBot(ctx context.Context, idOrSlug string, in UpdateBotInput) (*BotProfile, error) {
	db, err := r.db(ctx)
	if err != nil {
		return nil, err
	}
	existing, err := r.GetBot(ctx, idOrSlug)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, berr(404, "Bot not found")
	}

	slug := existing.Slug
	if in.Slug != nil {
		if existing.IsDefault && strings.ToLower(strings.TrimSpace(*in.Slug)) != DefaultBotID {
			return nil, berr(400, "The default Alma bot slug cannot be changed")
		}
		next := NormalizeBotSlug(*in.Slug)
		if !strings.EqualFold(next, existing.Slug) {
			var clash string
			err := db.QueryRowContext(ctx, `SELECT id FROM bots WHERE lower(slug) = lower(?) AND id != ? LIMIT 1`, next, existing.ID).Scan(&clash)
			if err == nil {
				return nil, berr(409, fmt.Sprintf("Bot slug @%s is already in use", next))
			}
		}
		slug = next
	}
	name := existing.Name
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if len(n) > 64 {
			n = n[:64]
		}
		if n == "" {
			return nil, berr(400, "Bot name cannot be empty")
		}
		name = n
	}
	avatar := existing.Avatar
	if in.ClearAvatar {
		avatar = nil
	} else if in.Avatar != nil {
		a := strings.TrimSpace(*in.Avatar)
		if a == "" {
			avatar = nil
		} else {
			a = avatarToken(a)
			avatar = &a
		}
	}
	color := existing.Color
	if in.Color != nil && hexColorRE.MatchString(strings.TrimSpace(*in.Color)) {
		color = strings.TrimSpace(*in.Color)
	}
	desc := existing.Description
	if in.Description != nil {
		d := strings.TrimSpace(*in.Description)
		if len(d) > 500 {
			d = d[:500]
		}
		desc = d
	}
	dm := existing.DmThreadID
	if in.ClearDmThreadID {
		dm = nil
	} else if in.DmThreadID != nil {
		v := strings.TrimSpace(*in.DmThreadID)
		if v == "" {
			dm = nil
		} else {
			dm = &v
		}
	}
	model := existing.Model
	if in.ClearModel {
		model = nil
	} else if in.Model != nil {
		v := strings.TrimSpace(*in.Model)
		if v == "" {
			model = nil
		} else {
			model = &v
		}
	}
	effort := existing.ReasoningEffort
	if in.ClearEffort {
		effort = nil
	} else if in.ReasoningEffort != nil {
		v := strings.TrimSpace(*in.ReasoningEffort)
		if v == "" {
			effort = nil
		} else {
			effort = &v
		}
	}
	ws := existing.WorkspaceID
	if in.ClearWorkspaceID {
		ws = nil
	} else if in.WorkspaceID != nil {
		v := strings.TrimSpace(*in.WorkspaceID)
		if v == "" {
			ws = nil
		} else {
			ws = &v
		}
	}
	perms := existing.Permissions
	if in.ClearPermissions {
		perms = nil
	} else if in.Permissions != nil {
		perms = sanitizePermissions(in.Permissions)
	}
	budget := existing.DailyBudgetUsd
	if in.ClearDailyBudget {
		budget = nil
	} else if in.DailyBudgetUsd != nil && !math.IsNaN(*in.DailyBudgetUsd) && *in.DailyBudgetUsd >= 0 {
		v := *in.DailyBudgetUsd
		budget = &v
	}
	proactive := existing.Proactive
	if in.Proactive != nil {
		proactive = *in.Proactive
	}
	enabled := existing.Enabled
	if in.Enabled != nil {
		if existing.IsDefault && !*in.Enabled {
			return nil, berr(400, "The default Alma bot cannot be disabled")
		}
		enabled = *in.Enabled
	}

	var permJSON any
	if perms != nil {
		if b, err := json.Marshal(perms); err == nil {
			permJSON = string(b)
		}
	}
	var budgetVal any
	if budget != nil {
		budgetVal = *budget
	}
	now := nowISO()
	_, err = db.ExecContext(ctx, `
		UPDATE bots SET
			slug = ?, name = ?, avatar = ?, color = ?, description = ?,
			dm_thread_id = ?, model = ?, reasoning_effort = ?, workspace_id = ?,
			permissions = ?, daily_budget_usd = ?, proactive = ?, enabled = ?, updated_at = ?
		WHERE id = ?`,
		slug, name, nullStrPtr(avatar), color, desc,
		nullStrPtr(dm), nullStrPtr(model), nullStrPtr(effort), nullStrPtr(ws),
		permJSON, budgetVal, boolInt(proactive), boolInt(enabled), now, existing.ID,
	)
	if err != nil {
		return nil, err
	}
	if in.Soul != nil {
		if err := r.WriteSoul(existing, *in.Soul); err != nil {
			return nil, err
		}
	}
	r.emitChange()
	return r.GetBot(ctx, existing.ID)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// DeleteBot removes a custom bot (default 'alma' is protected).
func (r *Registry) DeleteBot(ctx context.Context, idOrSlug string) error {
	db, err := r.db(ctx)
	if err != nil {
		return err
	}
	bot, err := r.GetBot(ctx, idOrSlug)
	if err != nil {
		return err
	}
	if bot == nil {
		return berr(404, "Bot not found")
	}
	if bot.IsDefault || bot.ID == DefaultBotID {
		return berr(400, "The default Alma bot cannot be deleted")
	}
	// The connection runs without PRAGMA foreign_keys, so the schema's
	// ON DELETE CASCADE / SET NULL never fire: clear the bot's room seats
	// and group memberships here, and hand a room it led to its next member
	// (as RemoveRoomMember does), or rooms keep a ghost member and lead.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE bot_rooms SET lead_bot_id = (
			SELECT m.bot_id FROM bot_room_members m
			WHERE m.room_thread_id = bot_rooms.thread_id AND m.bot_id != ?
			ORDER BY m.joined_at ASC LIMIT 1
		), updated_at = ? WHERE lead_bot_id = ?`, []any{bot.ID, nowISO(), bot.ID}},
		{`DELETE FROM bot_room_members WHERE bot_id = ?`, []any{bot.ID}},
		{`DELETE FROM bot_group_memberships WHERE bot_id = ?`, []any{bot.ID}},
		{`DELETE FROM bots WHERE id = ?`, []any{bot.ID}},
	} {
		if _, err := tx.ExecContext(ctx, q.sql, q.args...); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := r.discardFolder(bot); err != nil {
		log.Printf("[Bots] the folder of the deleted bot %s stays: %v", bot.ID, err)
	}
	r.emitChange()
	return nil
}

// discardFolder puts a deleted bot's own folder (its persona, memory and
// notes) in the trash, or, where there is none to move it to, in
// bots/.deleted: what it learned can still be got back (Discord: jujuxia).
func (r *Registry) discardFolder(bot *BotProfile) error {
	dir := r.MemoryDir(bot)
	if dir == r.configDir || filepath.Dir(dir) != filepath.Join(r.configDir, "bots") {
		return nil
	}
	if _, err := os.Lstat(dir); err != nil {
		return nil // it never had one
	}
	if r.Trash != nil && r.Trash(dir) == nil {
		return nil
	}
	old := filepath.Join(r.configDir, "bots", ".deleted")
	if err := os.MkdirAll(old, 0o755); err != nil {
		return err
	}
	return os.Rename(dir, filepath.Join(old, filepath.Base(dir)))
}

// ReadSoul reads a bot's SOUL.md file.
func (r *Registry) ReadSoul(bot *BotProfile) string {
	if bot == nil || bot.SoulPath == "" {
		return ""
	}
	b, err := os.ReadFile(bot.SoulPath)
	if err != nil {
		return ""
	}
	return string(b)
}

// WriteSoul updates a bot's SOUL.md file atomically.
func (r *Registry) WriteSoul(bot *BotProfile, content string) error {
	if bot == nil || bot.SoulPath == "" {
		return berr(400, "Bot has no SOUL path")
	}
	if err := os.MkdirAll(filepath.Dir(bot.SoulPath), 0o755); err != nil {
		return err
	}
	tmp := bot.SoulPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, bot.SoulPath); err != nil {
		return err
	}
	r.emitChange()
	return nil
}

// userPath is a bot's own USER.md, beside its SOUL.md; "" for the default
// bot, whose profile is the shared one.
func (r *Registry) userPath(bot *BotProfile) string {
	if bot == nil || bot.IsDefault || bot.SoulPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(bot.SoulPath), "USER.md")
}

// ReadUser reads a bot's own USER.md, "" when it has none and reads the
// shared one (persona.Load).
func (r *Registry) ReadUser(bot *BotProfile) string {
	p := r.userPath(bot)
	if p == "" {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(b)
}

// WriteUser gives a bot its own USER.md; blank text takes it away again.
func (r *Registry) WriteUser(bot *BotProfile, content string) error {
	p := r.userPath(bot)
	if p == "" {
		return berr(400, "This bot reads the shared USER.md")
	}
	if strings.TrimSpace(content) == "" {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		r.emitChange()
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		return err
	}
	r.emitChange()
	return nil
}

// ListTemplates returns starter templates for one-click bot creation.
func (r *Registry) ListTemplates() []BotTemplate {
	out := make([]BotTemplate, len(defaultTemplates))
	copy(out, defaultTemplates)
	return out
}

// CreateBotFromTemplate instantiates a bot from a built-in template.
func (r *Registry) CreateBotFromTemplate(ctx context.Context, templateID string, overrides CreateBotInput) (*BotProfile, error) {
	var tpl *BotTemplate
	for i := range defaultTemplates {
		if strings.EqualFold(defaultTemplates[i].ID, templateID) || strings.EqualFold(defaultTemplates[i].Slug, templateID) {
			tpl = &defaultTemplates[i]
			break
		}
	}
	if tpl == nil {
		return nil, berr(404, fmt.Sprintf("Unknown bot template: %s", templateID))
	}
	// Instantiate in the UI language. A template's name, description and
	// starter SOUL are authored in English, so a Chinese (or Japanese /
	// Russian) UI used to spin up English bots. Localize the copy first;
	// explicit overrides below still win.
	local := localizedTemplate(*tpl, r.language(ctx))
	in := CreateBotInput{
		Name:        local.Name,
		Slug:        local.Slug,
		Color:       local.Color,
		Description: local.Description,
		Soul:        local.Soul,
	}
	av := local.Avatar
	in.Avatar = &av
	if tpl.Model != "" {
		m := tpl.Model
		in.Model = &m
	}
	if strings.TrimSpace(overrides.Name) != "" {
		in.Name = overrides.Name
	}
	if strings.TrimSpace(overrides.Slug) != "" {
		in.Slug = overrides.Slug
	}
	if overrides.Avatar != nil {
		in.Avatar = overrides.Avatar
	}
	if strings.TrimSpace(overrides.Color) != "" {
		in.Color = overrides.Color
	}
	if strings.TrimSpace(overrides.Description) != "" {
		in.Description = overrides.Description
	}
	if strings.TrimSpace(overrides.Soul) != "" {
		in.Soul = overrides.Soul
	}
	if overrides.Model != nil {
		in.Model = overrides.Model
	}
	if overrides.DailyBudgetUsd != nil {
		in.DailyBudgetUsd = overrides.DailyBudgetUsd
	}
	return r.CreateBot(ctx, in)
}

// ── Group Chat Memberships ──────────────────────────────────────────────

// JoinGroup adds or updates a bot's membership in a Team channel or external group.
func (r *Registry) JoinGroup(ctx context.Context, botIDOrSlug string, in JoinGroupInput) (*BotGroupMembership, error) {
	db, err := r.db(ctx)
	if err != nil {
		return nil, err
	}
	bot, err := r.GetBot(ctx, botIDOrSlug)
	if err != nil {
		return nil, err
	}
	if bot == nil {
		return nil, berr(404, "Bot not found")
	}
	if !validTargetKinds[in.TargetKind] {
		return nil, berr(400, "targetKind must be team_channel or external_group")
	}
	if !validPlatforms[in.Platform] {
		return nil, berr(400, fmt.Sprintf("Unsupported platform: %s", in.Platform))
	}
	targetID := strings.TrimSpace(in.TargetID)
	if targetID == "" {
		return nil, berr(400, "targetId is required")
	}
	mode := in.Mode
	if !validGroupModes[mode] {
		mode = "on_mention"
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	now := nowISO()

	var existingID, createdAt string
	var existingName sql.NullString
	err = db.QueryRowContext(ctx, `
		SELECT id, target_name, created_at FROM bot_group_memberships
		WHERE bot_id = ? AND target_kind = ? AND platform = ? AND target_id = ? LIMIT 1`,
		bot.ID, in.TargetKind, in.Platform, targetID,
	).Scan(&existingID, &existingName, &createdAt)

	author := r.AuthorOf(bot)
	if err == nil {
		namePtr := in.TargetName
		if namePtr == nil && existingName.Valid {
			v := existingName.String
			namePtr = &v
		}
		_, err = db.ExecContext(ctx, `
			UPDATE bot_group_memberships SET target_name = ?, mode = ?, enabled = ?, updated_at = ?
			WHERE id = ?`, nullStrPtr(namePtr), mode, boolInt(enabled), now, existingID)
		if err != nil {
			return nil, err
		}
		r.emitChange()
		return &BotGroupMembership{
			ID: existingID, BotID: bot.ID, TargetKind: in.TargetKind, Platform: in.Platform,
			TargetID: targetID, TargetName: namePtr, Mode: mode, Enabled: enabled,
			CreatedAt: createdAt, UpdatedAt: now, Bot: &author,
		}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	id := "bgm_" + shortID()
	_, err = db.ExecContext(ctx, `
		INSERT INTO bot_group_memberships (
			id, bot_id, target_kind, platform, target_id, target_name, mode, enabled, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, bot.ID, in.TargetKind, in.Platform, targetID, nullStrPtr(in.TargetName), mode, boolInt(enabled), now, now,
	)
	if err != nil {
		return nil, err
	}
	r.emitChange()
	return &BotGroupMembership{
		ID: id, BotID: bot.ID, TargetKind: in.TargetKind, Platform: in.Platform,
		TargetID: targetID, TargetName: in.TargetName, Mode: mode, Enabled: enabled,
		CreatedAt: now, UpdatedAt: now, Bot: &author,
	}, nil
}

// LeaveGroup removes a bot from a group by membership ID or target ID.
func (r *Registry) LeaveGroup(ctx context.Context, botIDOrSlug, idOrTarget string) (bool, error) {
	db, err := r.db(ctx)
	if err != nil {
		return false, err
	}
	bot, err := r.GetBot(ctx, botIDOrSlug)
	if err != nil {
		return false, err
	}
	if bot == nil {
		return false, berr(404, "Bot not found")
	}
	res, err := db.ExecContext(ctx, `DELETE FROM bot_group_memberships WHERE bot_id = ? AND (id = ? OR target_id = ?)`, bot.ID, idOrTarget, idOrTarget)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		r.emitChange()
	}
	return n > 0, nil
}

// ListGroupsForBot lists all group memberships of one bot.
func (r *Registry) ListGroupsForBot(ctx context.Context, botIDOrSlug string) ([]BotGroupMembership, error) {
	db, err := r.db(ctx)
	if err != nil {
		return nil, err
	}
	bot, err := r.GetBot(ctx, botIDOrSlug)
	if err != nil || bot == nil {
		return []BotGroupMembership{}, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT id, bot_id, target_kind, platform, target_id, target_name, mode, enabled, created_at, updated_at
		FROM bot_group_memberships WHERE bot_id = ? ORDER BY created_at DESC`, bot.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	author := r.AuthorOf(bot)
	out := []BotGroupMembership{}
	for rows.Next() {
		m, err := scanMembership(rows, &author)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// GroupBotEntry pairs an enabled group membership with its bot profile.
type GroupBotEntry struct {
	Membership BotGroupMembership
	Bot        BotProfile
}

// ListBotsInGroup returns all enabled bots assigned to a specific group/channel.
func (r *Registry) ListBotsInGroup(ctx context.Context, targetKind, platform, targetID string) ([]GroupBotEntry, error) {
	db, err := r.db(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT id, bot_id, target_kind, platform, target_id, target_name, mode, enabled, created_at, updated_at
		FROM bot_group_memberships
		WHERE target_kind = ? AND platform = ? AND target_id = ? AND enabled = 1
		ORDER BY created_at ASC`, targetKind, platform, targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var raw []BotGroupMembership
	for rows.Next() {
		m, err := scanMembership(rows, nil)
		if err != nil {
			return nil, err
		}
		raw = append(raw, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []GroupBotEntry{}
	for _, m := range raw {
		bot, err := r.GetBot(ctx, m.BotID)
		if err != nil || bot == nil || !bot.Enabled {
			continue
		}
		author := r.AuthorOf(bot)
		m.Bot = &author
		out = append(out, GroupBotEntry{Membership: m, Bot: *bot})
	}
	return out, nil
}

// ListAllGroupMemberships lists memberships matching optional filters.
func (r *Registry) ListAllGroupMemberships(ctx context.Context, targetKind, platform, targetID string) ([]BotGroupMembership, error) {
	db, err := r.db(ctx)
	if err != nil {
		return nil, err
	}
	var conds []string
	var args []any
	if targetKind != "" {
		conds = append(conds, "target_kind = ?")
		args = append(args, targetKind)
	}
	if platform != "" {
		conds = append(conds, "platform = ?")
		args = append(args, platform)
	}
	if targetID != "" {
		conds = append(conds, "target_id = ?")
		args = append(args, targetID)
	}
	q := `SELECT id, bot_id, target_kind, platform, target_id, target_name, mode, enabled, created_at, updated_at FROM bot_group_memberships`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY created_at DESC"
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var raw []BotGroupMembership
	for rows.Next() {
		m, err := scanMembership(rows, nil)
		if err != nil {
			return nil, err
		}
		raw = append(raw, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]BotGroupMembership, 0, len(raw))
	for _, m := range raw {
		bot, _ := r.GetBot(ctx, m.BotID)
		if bot == nil {
			continue
		}
		author := r.AuthorOf(bot)
		m.Bot = &author
		out = append(out, m)
	}
	return out, nil
}

func scanMembership(s scanner, author *BotAuthorMeta) (BotGroupMembership, error) {
	var m BotGroupMembership
	var tname sql.NullString
	var enabled int
	if err := s.Scan(&m.ID, &m.BotID, &m.TargetKind, &m.Platform, &m.TargetID, &tname, &m.Mode, &enabled, &m.CreatedAt, &m.UpdatedAt); err != nil {
		return m, err
	}
	if !validGroupModes[m.Mode] {
		m.Mode = "on_mention"
	}
	m.Enabled = enabled != 0
	if tname.Valid && tname.String != "" {
		v := tname.String
		m.TargetName = &v
	}
	m.Bot = author
	return m, nil
}

func isASCIIWordish(s string) bool {
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == ' ' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

func findBareMention(lowerText, needle string, requireWordBounds bool) int {
	if needle == "" {
		return -1
	}
	searchFrom := 0
	for {
		rel := strings.Index(lowerText[searchFrom:], needle)
		if rel < 0 {
			return -1
		}
		idx := searchFrom + rel
		if !requireWordBounds {
			return idx
		}
		leadOK := idx == 0 || !isWordRune(lastRune(lowerText[:idx]))
		end := idx + len(needle)
		trailOK := end == len(lowerText) || !isWordRune(firstRune(lowerText[end:]))
		if leadOK && trailOK {
			return idx
		}
		searchFrom = idx + 1
	}
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func lastRune(s string) rune {
	var last rune
	for _, r := range s {
		last = r
	}
	return last
}

func firstRune(s string) rune {
	for _, r := range s {
		return r
	}
	return 0
}

// ResolveExternalGroupBots resolves which custom bots joined to an external
// group chat (Telegram/Discord/Feishu/Lark/Weixin) should respond to text.
func (r *Registry) ResolveExternalGroupBots(ctx context.Context, platform, chatID, text, replyToSlug string, maxCount int) []BotProfile {
	entries, err := r.ListBotsInGroup(ctx, "external_group", platform, chatID)
	if err != nil || len(entries) == 0 {
		return nil
	}
	if maxCount <= 0 {
		maxCount = 2
	}
	bots := make([]BotProfile, len(entries))
	for i, e := range entries {
		bots[i] = e.Bot
	}
	if mentioned := ExtractMentionedBots(text, bots, "", maxCount, true); len(mentioned) > 0 {
		return mentioned
	}
	if replyToSlug != "" {
		for _, e := range entries {
			if strings.EqualFold(e.Bot.Slug, replyToSlug) && e.Membership.Mode != "silent" {
				return []BotProfile{e.Bot}
			}
		}
	}
	for _, e := range entries {
		if e.Membership.Mode == "active" {
			return []BotProfile{e.Bot}
		}
	}
	return nil
}

// FormatExternalBotReply prefixes outgoing external group messages from
// non-default bots so group members clearly see which bot is speaking.
func FormatExternalBotReply(bot *BotProfile, text string) string {
	clean := strings.TrimSpace(text)
	if clean == "" || bot == nil || bot.IsDefault {
		return clean
	}
	label := bot.Name
	if av := ExternalAvatar(bot.Avatar); av != "" {
		label = av + " " + bot.Name
	}
	if strings.HasPrefix(clean, "["+label+"]") || strings.HasPrefix(clean, "["+bot.Name+"]") {
		return clean
	}
	return "[" + label + "] " + clean
}

// ── Per-bot Spend & Proposals ───────────────────────────────────────────

// RecordSpend adds costUsd to botID's daily spend ledger.
func (r *Registry) RecordSpend(botID string, costUsd float64) {
	if botID == "" || math.IsNaN(costUsd) || math.IsInf(costUsd, 0) || costUsd <= 0 {
		return
	}
	day := personal.LocalDay(time.Now())
	r.mu.Lock()
	if r.state.Spend == nil {
		r.state.Spend = map[string]map[string]float64{}
	}
	byDay := r.state.Spend[botID]
	if byDay == nil {
		byDay = map[string]float64{}
		r.state.Spend[botID] = byDay
	}
	byDay[day] = math.Round((byDay[day]+costUsd)*10000) / 10000
	if len(byDay) > 40 {
		days := make([]string, 0, len(byDay))
		for d := range byDay {
			days = append(days, d)
		}
		sort.Strings(days)
		for _, d := range days[:len(days)-40] {
			delete(byDay, d)
		}
	}
	r.saveStateLocked()
	r.mu.Unlock()
}

// SpentToday returns today's recorded USD spend for botID.
func (r *Registry) SpentToday(botID string) float64 {
	day := personal.LocalDay(time.Now())
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state.Spend == nil {
		return 0
	}
	return r.state.Spend[botID][day]
}

// IsOverBudget reports whether bot has reached its per-bot daily budget.
func (r *Registry) IsOverBudget(bot *BotProfile) bool {
	if bot == nil || bot.DailyBudgetUsd == nil {
		return false
	}
	return r.SpentToday(bot.ID) >= *bot.DailyBudgetUsd
}

// ProposeBot records a bot-initiated suggestion for a new bot (requires user approval).
func (r *Registry) ProposeBot(proposedByBotID string, input CreateBotInput, reason, sourceThreadID string) (*BotProposal, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, berr(400, "Proposed bot name is required")
	}
	input.Name = name
	reason = strings.TrimSpace(reason)
	if len(reason) > 400 {
		reason = reason[:400]
	}
	p := BotProposal{
		ID:              "bprop_" + shortID(),
		ProposedByBotID: proposedByBotID,
		SourceThreadID:  sourceThreadID,
		Input:           input,
		Reason:          reason,
		Status:          "pending",
		CreatedAt:       nowISO(),
	}
	r.mu.Lock()
	r.state.Proposals = append(r.state.Proposals, p)
	if len(r.state.Proposals) > 100 {
		r.state.Proposals = r.state.Proposals[len(r.state.Proposals)-100:]
	}
	r.saveStateLocked()
	r.mu.Unlock()
	r.emitChange()
	return &p, nil
}

// ListProposals returns pending (or all) bot creation proposals.
func (r *Registry) ListProposals(onlyPending bool) []BotProposal {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]BotProposal, 0, len(r.state.Proposals))
	for _, p := range r.state.Proposals {
		if !onlyPending || p.Status == "pending" {
			out = append(out, p)
		}
	}
	return out
}

// DecideProposal approves (creating the bot) or denies a pending proposal.
func (r *Registry) DecideProposal(ctx context.Context, id string, approve bool) (*BotProposal, *BotProfile, error) {
	r.mu.Lock()
	idx := -1
	for i := range r.state.Proposals {
		if r.state.Proposals[i].ID == id || strings.HasPrefix(r.state.Proposals[i].ID, id) {
			idx = i
			break
		}
	}
	if idx < 0 {
		r.mu.Unlock()
		return nil, nil, berr(404, "Proposal not found")
	}
	if r.state.Proposals[idx].Status != "pending" {
		st := r.state.Proposals[idx].Status
		r.mu.Unlock()
		return nil, nil, berr(409, "Proposal already "+st)
	}
	input := r.state.Proposals[idx].Input
	r.mu.Unlock()

	var created *BotProfile
	if approve {
		var err error
		created, err = r.CreateBot(ctx, input)
		if err != nil {
			return nil, nil, err
		}
	}

	r.mu.Lock()
	if idx < len(r.state.Proposals) {
		if approve {
			r.state.Proposals[idx].Status = "approved"
			if created != nil {
				r.state.Proposals[idx].CreatedBotID = created.ID
			}
		} else {
			r.state.Proposals[idx].Status = "denied"
		}
	}
	out := r.state.Proposals[idx]
	r.saveStateLocked()
	r.mu.Unlock()
	r.emitChange()
	return &out, created, nil
}

func (r *Registry) loadState() {
	b, err := os.ReadFile(r.stateFile)
	if err != nil {
		return
	}
	var st runtimeState
	if json.Unmarshal(b, &st) == nil {
		if st.Spend == nil {
			st.Spend = map[string]map[string]float64{}
		}
		r.state = st
	}
}

func (r *Registry) saveStateLocked() {
	if err := os.MkdirAll(filepath.Dir(r.stateFile), 0o755); err != nil {
		return
	}
	b, err := json.Marshal(r.state)
	if err != nil {
		return
	}
	tmp := r.stateFile + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, r.stateFile)
	}
}
