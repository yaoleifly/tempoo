package bots

import (
	"context"
	"database/sql"
	"strings"
)

// EnsureTables creates the multi-bot personal agents, collaborative rooms,
// goal blackboards, and group membership tables and indexes if absent.
func EnsureTables(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return nil
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS bots (
			id TEXT PRIMARY KEY,
			slug TEXT NOT NULL UNIQUE,
			name TEXT NOT NULL,
			avatar TEXT,
			color TEXT NOT NULL DEFAULT '#1f1f23',
			description TEXT NOT NULL DEFAULT '',
			is_default INTEGER NOT NULL DEFAULT 0,
			soul_path TEXT NOT NULL,
			dm_thread_id TEXT,
			model TEXT,
			reasoning_effort TEXT,
			workspace_id TEXT REFERENCES workspaces(id) ON DELETE SET NULL,
			skill_ids TEXT,
			permissions TEXT,
			daily_budget_usd REAL,
			proactive INTEGER NOT NULL DEFAULT 0,
			routing TEXT,
			channel_config TEXT,
			enabled INTEGER NOT NULL DEFAULT 1,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS bot_rooms (
			thread_id TEXT PRIMARY KEY REFERENCES chat_threads(id) ON DELETE CASCADE,
			title TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			mode TEXT NOT NULL DEFAULT 'lead',
			lead_bot_id TEXT REFERENCES bots(id) ON DELETE SET NULL,
			max_consecutive_turns INTEGER NOT NULL DEFAULT 8,
			budget_usd REAL,
			spent_usd REAL NOT NULL DEFAULT 0,
			paused INTEGER NOT NULL DEFAULT 0,
			pause_reason TEXT,
			active_goal_id TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS bot_room_members (
			room_thread_id TEXT NOT NULL REFERENCES bot_rooms(thread_id) ON DELETE CASCADE,
			bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
			role TEXT NOT NULL DEFAULT 'member',
			joined_at TEXT NOT NULL,
			PRIMARY KEY (room_thread_id, bot_id)
		)`,
		`CREATE TABLE IF NOT EXISTS bot_goals (
			id TEXT PRIMARY KEY,
			room_thread_id TEXT NOT NULL REFERENCES bot_rooms(thread_id) ON DELETE CASCADE,
			title TEXT NOT NULL,
			objective TEXT NOT NULL,
			acceptance_criteria TEXT NOT NULL DEFAULT '[]',
			decisions TEXT NOT NULL DEFAULT '[]',
			status TEXT NOT NULL DEFAULT 'planning',
			lead_bot_id TEXT,
			approval_id TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS bot_goal_tasks (
			id TEXT PRIMARY KEY,
			goal_id TEXT NOT NULL REFERENCES bot_goals(id) ON DELETE CASCADE,
			title TEXT NOT NULL,
			description TEXT NOT NULL,
			owner_bot_id TEXT NOT NULL,
			depends_on TEXT NOT NULL DEFAULT '[]',
			status TEXT NOT NULL DEFAULT 'todo',
			run_id TEXT,
			run_thread_id TEXT,
			herdr_pane_id TEXT,
			result_summary TEXT,
			artifacts TEXT NOT NULL DEFAULT '[]',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS bot_group_memberships (
			id TEXT PRIMARY KEY,
			bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
			target_kind TEXT NOT NULL,
			platform TEXT NOT NULL,
			target_id TEXT NOT NULL,
			target_name TEXT,
			mode TEXT NOT NULL DEFAULT 'on_mention',
			enabled INTEGER NOT NULL DEFAULT 1,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			UNIQUE (bot_id, target_kind, platform, target_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_bots_slug ON bots(slug)`,
		`CREATE INDEX IF NOT EXISTS idx_bots_dm_thread ON bots(dm_thread_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_room_members_bot ON bot_room_members(bot_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_goals_room ON bot_goals(room_thread_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_goal_tasks_goal ON bot_goal_tasks(goal_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_group_memberships_target ON bot_group_memberships(target_kind, platform, target_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bot_group_memberships_bot ON bot_group_memberships(bot_id)`,
	}
	for _, q := range stmts {
		if _, err := db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	// The order a person arranged the bots in (OrderBots). Alma's own
	// migrations add the same column; whoever comes first wins.
	var has int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('bots') WHERE name = 'sort_order'`).Scan(&has); err != nil {
		return err
	}
	if has == 0 {
		if _, err := db.ExecContext(ctx, `ALTER TABLE bots ADD COLUMN sort_order INTEGER`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return err
		}
	}
	// A group chat has no lead. Group rooms made by 0.4.2855 got one anyway.
	for _, q := range []string{
		`UPDATE bot_room_members SET role = 'member' WHERE role = 'lead' AND room_thread_id IN (SELECT thread_id FROM bot_rooms WHERE mode = 'group')`,
		`UPDATE bot_rooms SET lead_bot_id = NULL WHERE mode = 'group' AND lead_bot_id IS NOT NULL`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}
