// createTables mirrors DatabaseService.createTables() in
// electron/database-sqlite.ts statement for statement (G18b). It was
// generated from the TypeScript and hand-finished; keep it in step with
// Node: every CREATE, ALTER and migration there must be added here at the
// same place, or the schema golden (schema_test.go) goes red.

package schema

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// /["']?chat_messages_old["']?/g
var chatMessagesOldRe = lazyre.New(`["']?chat_messages_old["']?`)

func (m *migrator) createTables() {
	createThreadsTable := `
            CREATE TABLE IF NOT EXISTS chat_threads (
                id TEXT PRIMARY KEY,
                title TEXT NOT NULL,
                model TEXT,
                is_generating BOOLEAN DEFAULT FALSE,
                reasoning_effort TEXT DEFAULT 'medium',
                metadata TEXT DEFAULT '{}',
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	createMessagesTable := `
            CREATE TABLE IF NOT EXISTS chat_messages (
                id TEXT PRIMARY KEY,
                thread_id TEXT NOT NULL,
                parent_id TEXT,
                slot_id TEXT,
                depth INTEGER NOT NULL DEFAULT 0,
                message TEXT NOT NULL,
                timestamp TEXT NOT NULL,
                metadata TEXT DEFAULT '{}',
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL,
                FOREIGN KEY (thread_id) REFERENCES chat_threads(id) ON DELETE CASCADE
            )
        `
	createSettingsTable := `
            CREATE TABLE IF NOT EXISTS app_settings (
                id TEXT PRIMARY KEY DEFAULT 'default',
                settings_data TEXT NOT NULL,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	createAgentMissionsTable := `
            CREATE TABLE IF NOT EXISTS agent_missions (
                id TEXT PRIMARY KEY,
                thread_id TEXT NOT NULL REFERENCES chat_threads(id) ON DELETE CASCADE,
                root_message_id TEXT NOT NULL,
                title TEXT NOT NULL,
                objective TEXT NOT NULL,
                status TEXT NOT NULL DEFAULT 'running',
                shared_summary TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	createAgentRunsTable := `
            CREATE TABLE IF NOT EXISTS agent_runs (
                id TEXT PRIMARY KEY,
                mission_id TEXT NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
                task_id TEXT NOT NULL UNIQUE,
                agent_id TEXT NOT NULL,
                agent_name TEXT NOT NULL,
                parent_run_id TEXT,
                spawned_by_handoff_id TEXT,
                execution_mode TEXT NOT NULL,
                model TEXT,
                status TEXT NOT NULL DEFAULT 'queued',
                input_summary TEXT NOT NULL,
                output_summary TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	createAgentHandoffsTable := `
            CREATE TABLE IF NOT EXISTS agent_handoffs (
                id TEXT PRIMARY KEY,
                mission_id TEXT NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
                from_run_id TEXT,
                to_agent_id TEXT NOT NULL,
                to_agent_name TEXT NOT NULL,
                to_run_id TEXT,
                status TEXT NOT NULL DEFAULT 'created',
                packet TEXT NOT NULL,
                result_summary TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	createMissionSprintsTable := `
            CREATE TABLE IF NOT EXISTS mission_sprints (
                id TEXT PRIMARY KEY,
                mission_id TEXT NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
                sprint_number INTEGER NOT NULL,
                title TEXT NOT NULL,
                description TEXT NOT NULL,
                agent_id TEXT,
                status TEXT NOT NULL DEFAULT 'pending',
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	createSprintContractsTable := `
            CREATE TABLE IF NOT EXISTS sprint_contracts (
                id TEXT PRIMARY KEY,
                sprint_id TEXT NOT NULL REFERENCES mission_sprints(id) ON DELETE CASCADE,
                version INTEGER NOT NULL DEFAULT 1,
                criteria TEXT NOT NULL,
                negotiation_log TEXT,
                status TEXT NOT NULL DEFAULT 'draft',
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	createSprintEvaluationsTable := `
            CREATE TABLE IF NOT EXISTS sprint_evaluations (
                id TEXT PRIMARY KEY,
                sprint_id TEXT NOT NULL REFERENCES mission_sprints(id) ON DELETE CASCADE,
                contract_id TEXT NOT NULL REFERENCES sprint_contracts(id) ON DELETE CASCADE,
                attempt_number INTEGER NOT NULL DEFAULT 1,
                generator_run_id TEXT,
                evaluator_run_id TEXT,
                grades TEXT NOT NULL,
                overall_passed INTEGER NOT NULL DEFAULT 0,
                feedback_summary TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	createProvidersTable := `
            CREATE TABLE IF NOT EXISTS providers (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL,
                type TEXT NOT NULL,
                api_key TEXT NOT NULL,
                models TEXT NOT NULL,
                base_url TEXT,
                api_version TEXT,
                enabled BOOLEAN NOT NULL DEFAULT 1,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	createModelCapabilitiesCacheTable := `
            CREATE TABLE IF NOT EXISTS model_capabilities_cache (
                id TEXT PRIMARY KEY,
                capabilities TEXT NOT NULL,
                fetched_at TEXT NOT NULL,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	createProviderModelsCacheTable := `
            CREATE TABLE IF NOT EXISTS provider_models_cache (
                id TEXT PRIMARY KEY,
                provider_id TEXT NOT NULL,
                models TEXT NOT NULL,
                fetched_at TEXT NOT NULL,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	createThreadDiffStatsCacheTable := `
            CREATE TABLE IF NOT EXISTS thread_diff_stats_cache (
                id TEXT PRIMARY KEY,
                thread_updated_at TEXT NOT NULL,
                additions INTEGER NOT NULL DEFAULT 0,
                deletions INTEGER NOT NULL DEFAULT 0,
                files_changed INTEGER NOT NULL DEFAULT 0,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	createToolGroupSummariesTable := `
            CREATE TABLE IF NOT EXISTS tool_group_summaries (
                segment_key TEXT PRIMARY KEY,
                thread_id TEXT NOT NULL,
                message_id TEXT NOT NULL,
                tool_signature TEXT,
                summaries TEXT NOT NULL,
                model TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	createPromptAppsTable := `
            CREATE TABLE IF NOT EXISTS prompt_apps (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL,
                description TEXT,
                icon TEXT,
                prompt_template TEXT NOT NULL,
                placeholders TEXT NOT NULL DEFAULT '[]',
                model TEXT,
                enabled INTEGER NOT NULL DEFAULT 1,
                shortcut TEXT,
                sort_order INTEGER NOT NULL DEFAULT 0,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	createPromptAppExecutionsTable := `
            CREATE TABLE IF NOT EXISTS prompt_app_executions (
                id TEXT PRIMARY KEY,
                prompt_app_id TEXT NOT NULL,
                thread_id TEXT,
                input_values TEXT NOT NULL,
                generated_prompt TEXT NOT NULL,
                attachment_count INTEGER NOT NULL DEFAULT 0,
                created_at TEXT NOT NULL,
                FOREIGN KEY (prompt_app_id) REFERENCES prompt_apps(id) ON DELETE CASCADE,
                FOREIGN KEY (thread_id) REFERENCES chat_threads(id) ON DELETE SET NULL
            )
        `
	// Derived cache table for gallery images (assistant image parts).
	// Safe to rebuild at any time; no user-authored data is stored here.
	createGalleryImagesTable := `
            CREATE TABLE IF NOT EXISTS gallery_images (
                id TEXT PRIMARY KEY,
                message_id TEXT NOT NULL,
                thread_id TEXT NOT NULL,
                thread_title TEXT NOT NULL,
                part_index INTEGER NOT NULL,
                media_type TEXT NOT NULL,
                filename TEXT,
                width INTEGER,
                height INTEGER,
                aspect_ratio REAL,
                file_path TEXT,
                created_at TEXT NOT NULL,
                FOREIGN KEY (message_id) REFERENCES chat_messages(id) ON DELETE CASCADE
            )
        `
	// MCP servers table for storing installed MCP server configurations
	createMCPServersTable := `
            CREATE TABLE IF NOT EXISTS mcp_servers (
                id TEXT PRIMARY KEY,
                registry_id TEXT,
                name TEXT NOT NULL,
                description TEXT,
                config TEXT NOT NULL,
                enabled INTEGER NOT NULL DEFAULT 1,
                status TEXT NOT NULL DEFAULT 'disconnected',
                last_error TEXT,
                installed_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	// Workspaces table for tool execution context directories
	createWorkspacesTable := `
            CREATE TABLE IF NOT EXISTS workspaces (
                id TEXT PRIMARY KEY,
                path TEXT NOT NULL,
                name TEXT NOT NULL,
                is_temporary INTEGER NOT NULL DEFAULT 0,
                show_in_list INTEGER NOT NULL DEFAULT 1,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	// Remote hosts table for SSH-backed remote workspaces
	createRemoteHostsTable := `
            CREATE TABLE IF NOT EXISTS remote_hosts (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL,
                ssh_target TEXT NOT NULL,
                port INTEGER,
                identity_file TEXT,
                source TEXT NOT NULL DEFAULT 'manual',
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	// Email accounts (mailboxes connected as a Channel)
	createEmailAccountsTable := `
            CREATE TABLE IF NOT EXISTS email_accounts (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL,
                email TEXT NOT NULL,
                imap_host TEXT NOT NULL,
                imap_port INTEGER NOT NULL DEFAULT 993,
                imap_secure INTEGER NOT NULL DEFAULT 1,
                smtp_host TEXT NOT NULL,
                smtp_port INTEGER NOT NULL DEFAULT 465,
                smtp_secure INTEGER NOT NULL DEFAULT 1,
                username TEXT NOT NULL,
                password TEXT NOT NULL,
                enabled INTEGER NOT NULL DEFAULT 1,
                notify INTEGER NOT NULL DEFAULT 1,
                last_uid INTEGER NOT NULL DEFAULT 0,
                uid_validity TEXT,
                last_checked_at TEXT,
                status TEXT NOT NULL DEFAULT 'unknown',
                status_error TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	// Inbox items (原料仓) — ingested emails, processed via @-references
	createInboxItemsTable := `
            CREATE TABLE IF NOT EXISTS inbox_items (
                id TEXT PRIMARY KEY,
                account_id TEXT NOT NULL,
                uid INTEGER,
                message_id TEXT,
                subject TEXT,
                from_addr TEXT,
                to_addrs TEXT,
                cc_addrs TEXT,
                date TEXT,
                snippet TEXT,
                body_text TEXT,
                body_html TEXT,
                attachments TEXT,
                status TEXT NOT NULL DEFAULT 'pending',
                draft TEXT,
                sent_at TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	// Quick Prompts table for simple reusable prompts
	createPromptsTable := `
            CREATE TABLE IF NOT EXISTS prompts (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL UNIQUE,
                content TEXT NOT NULL,
                sort_order INTEGER NOT NULL DEFAULT 0,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	// Skills table for storing Claude Skills preferences
	createSkillsTable := `
            CREATE TABLE IF NOT EXISTS skills (
                id TEXT PRIMARY KEY,
                path TEXT NOT NULL,
                enabled INTEGER NOT NULL DEFAULT 1,
                sort_order INTEGER NOT NULL DEFAULT 0,
                updated_at TEXT NOT NULL
            )
        `
	// Plugins table for storing plugin installation states
	createPluginsTable := `
            CREATE TABLE IF NOT EXISTS plugins (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL,
                version TEXT NOT NULL,
                description TEXT NOT NULL,
                author TEXT NOT NULL,
                icon TEXT,
                source TEXT NOT NULL,
                source_path TEXT NOT NULL,
                install_url TEXT,
                manifest TEXT NOT NULL,
                enabled INTEGER NOT NULL DEFAULT 1,
                settings TEXT NOT NULL DEFAULT '{}',
                installed_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	// Plugin permissions table
	createPluginPermissionsTable := `
            CREATE TABLE IF NOT EXISTS plugin_permissions (
                id TEXT PRIMARY KEY,
                plugin_id TEXT NOT NULL REFERENCES plugins(id) ON DELETE CASCADE,
                permission TEXT NOT NULL,
                status TEXT NOT NULL DEFAULT 'pending',
                granted_at TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL,
                UNIQUE(plugin_id, permission)
            )
        `
	// MCP OAuth tokens table for storing OAuth credentials per MCP server
	// Note: No foreign key constraint because servers can come from config file (not just database)
	createMCPOAuthTokensTable := `
            CREATE TABLE IF NOT EXISTS mcp_oauth_tokens (
                id TEXT PRIMARY KEY,
                server_id TEXT NOT NULL,
                authorization_server_url TEXT,
                resource_url TEXT,
                client_id TEXT,
                client_secret TEXT,
                client_id_issued_at INTEGER,
                client_secret_expires_at INTEGER,
                access_token TEXT,
                refresh_token TEXT,
                token_type TEXT,
                expires_at INTEGER,
                scope TEXT,
                code_verifier TEXT,
                last_refresh_at TEXT,
                last_error_at TEXT,
                last_error TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	// Custom themes table for user-created base46 color themes
	createCustomThemesTable := `
            CREATE TABLE IF NOT EXISTS custom_themes (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL UNIQUE,
                display_name TEXT NOT NULL,
                type TEXT NOT NULL CHECK(type IN ('dark', 'light')),
                base_30 TEXT NOT NULL,
                base_16 TEXT NOT NULL,
                based_on TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	// Thread labels table for GTD sidebar mode
	createThreadLabelsTable := `
            CREATE TABLE IF NOT EXISTS thread_labels (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL,
                color TEXT NOT NULL,
                sort_order INTEGER NOT NULL DEFAULT 0,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	// Channel mappings table for Telegram/Discord integration
	createChannelMappingsTable := `
            CREATE TABLE IF NOT EXISTS channel_mappings (
                id TEXT PRIMARY KEY,
                platform TEXT NOT NULL,
                external_chat_id TEXT NOT NULL,
                external_user_id TEXT NOT NULL,
                thread_id TEXT NOT NULL REFERENCES chat_threads(id) ON DELETE CASCADE,
                is_active INTEGER DEFAULT 1,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	// Migrations tracking table
	createMigrationsTable := `
            CREATE TABLE IF NOT EXISTS migrations (
                name TEXT PRIMARY KEY,
                executed_at TEXT NOT NULL
            )
        `
	// Agent Operation Tracing: one Execution Snapshot per generation turn.
	// The op row is created the instant a generation starts (status 'running',
	// reason 'unrecorded'); per-step truth is written from onStepFinish. This is
	// a non-droppable side-effect of streaming, so a turn can never end with a
	// silently empty record (the bug this infra was built to kill).
	createAgentOpTracesTable := `
            CREATE TABLE IF NOT EXISTS agent_op_traces (
                id TEXT PRIMARY KEY,
                message_id TEXT NOT NULL,
                thread_id TEXT NOT NULL,
                surface TEXT NOT NULL DEFAULT 'chat',
                model TEXT,
                provider_id TEXT,
                status TEXT NOT NULL DEFAULT 'running',
                turn_end_reason TEXT NOT NULL DEFAULT 'unrecorded',
                turn_end_reason_normalized TEXT,
                turn_end_reason_source TEXT NOT NULL DEFAULT 'pending',
                step_count INTEGER NOT NULL DEFAULT 0,
                input_tokens INTEGER NOT NULL DEFAULT 0,
                output_tokens INTEGER NOT NULL DEFAULT 0,
                cached_input_tokens INTEGER NOT NULL DEFAULT 0,
                cache_write_input_tokens INTEGER NOT NULL DEFAULT 0,
                reasoning_tokens INTEGER NOT NULL DEFAULT 0,
                total_tokens INTEGER NOT NULL DEFAULT 0,
                context_tokens INTEGER NOT NULL DEFAULT 0,
                duration_ms INTEGER NOT NULL DEFAULT 0,
                error_name TEXT,
                error_message TEXT,
                provider_response_id TEXT,
                metadata TEXT,
                started_at TEXT NOT NULL,
                ended_at TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `
	createAgentOpTraceStepsTable := `
            CREATE TABLE IF NOT EXISTS agent_op_trace_steps (
                id TEXT PRIMARY KEY,
                op_id TEXT NOT NULL,
                message_id TEXT NOT NULL,
                thread_id TEXT NOT NULL,
                seq INTEGER NOT NULL,
                step_number INTEGER NOT NULL,
                step_type TEXT NOT NULL,
                raw_finish_reason TEXT,
                finish_reason TEXT,
                input_tokens INTEGER NOT NULL DEFAULT 0,
                output_tokens INTEGER NOT NULL DEFAULT 0,
                cached_input_tokens INTEGER NOT NULL DEFAULT 0,
                cache_write_input_tokens INTEGER NOT NULL DEFAULT 0,
                reasoning_tokens INTEGER NOT NULL DEFAULT 0,
                total_tokens INTEGER NOT NULL DEFAULT 0,
                tool_call_count INTEGER NOT NULL DEFAULT 0,
                tool_names TEXT,
                text_preview TEXT,
                warnings TEXT,
                provider_response_id TEXT,
                duration_ms INTEGER NOT NULL DEFAULT 0,
                metadata TEXT,
                created_at TEXT NOT NULL
            )
        `
	// Usage records table for optimized usage statistics queries
	createUsageRecordsTable := `
            CREATE TABLE IF NOT EXISTS usage_records (
                id TEXT PRIMARY KEY,
                message_id TEXT NOT NULL,
                thread_id TEXT NOT NULL,
                model TEXT,
                provider_id TEXT,
                date TEXT NOT NULL,
                input_tokens INTEGER DEFAULT 0,
                output_tokens INTEGER DEFAULT 0,
                cached_input_tokens INTEGER DEFAULT 0,
                cache_write_input_tokens INTEGER DEFAULT 0,
                reasoning_tokens INTEGER DEFAULT 0,
                total_tokens INTEGER DEFAULT 0,
                timestamp TEXT NOT NULL,
                created_at TEXT NOT NULL,
                FOREIGN KEY (message_id) REFERENCES chat_messages(id) ON DELETE CASCADE,
                FOREIGN KEY (thread_id) REFERENCES chat_threads(id) ON DELETE CASCADE
            )
        `
	// Token usage with no chat message of its own (tool model, subagents,
	// vision). FK-free on purpose: deleting a thread must not erase spend.
	createAuxUsageRecordsTable := `
            CREATE TABLE IF NOT EXISTS aux_usage_records (
                id TEXT PRIMARY KEY,
                purpose TEXT NOT NULL,
                model TEXT,
                provider_id TEXT,
                thread_id TEXT,
                date TEXT NOT NULL,
                input_tokens INTEGER DEFAULT 0,
                output_tokens INTEGER DEFAULT 0,
                cached_input_tokens INTEGER DEFAULT 0,
                cache_write_input_tokens INTEGER DEFAULT 0,
                reasoning_tokens INTEGER DEFAULT 0,
                total_tokens INTEGER DEFAULT 0,
                timestamp TEXT NOT NULL,
                created_at TEXT NOT NULL
            )
        `
	// Usage migration status table for tracking background migration progress
	createUsageMigrationStatusTable := `
            CREATE TABLE IF NOT EXISTS usage_migration_status (
                id INTEGER PRIMARY KEY CHECK (id = 1),
                status TEXT NOT NULL DEFAULT 'pending',
                total_count INTEGER DEFAULT 0,
                migrated_count INTEGER DEFAULT 0,
                last_migrated_id TEXT,
                started_at TEXT,
                completed_at TEXT,
                error_message TEXT
            )
        `
	// ── Activity Recorder tables ─────────────────────────────
	createActivitySessionsTable := `
            CREATE TABLE IF NOT EXISTS activity_sessions (
                id TEXT PRIMARY KEY,
                started_at INTEGER NOT NULL,
                ended_at INTEGER,
                duration_ms INTEGER,
                trigger_kind TEXT NOT NULL DEFAULT 'idle',
                app_names TEXT NOT NULL DEFAULT '[]',
                event_count INTEGER NOT NULL DEFAULT 0,
                snapshot_count INTEGER NOT NULL DEFAULT 0,
                total_bytes INTEGER NOT NULL DEFAULT 0,
                analysis_status TEXT NOT NULL DEFAULT 'pending',
                analysis_title TEXT,
                analysis_description TEXT,
                analysis_model TEXT,
                analysis_error TEXT,
                analyzed_at INTEGER,
                worth_memory INTEGER NOT NULL DEFAULT 0,
                worth_knowledge INTEGER NOT NULL DEFAULT 0,
                is_meeting INTEGER NOT NULL DEFAULT 0,
                storage_tier TEXT NOT NULL DEFAULT 'hot',
                entities TEXT NOT NULL DEFAULT '{}',
                topics TEXT NOT NULL DEFAULT '[]',
                project TEXT,
                highlights TEXT NOT NULL DEFAULT '[]',
                analysis_attempts INTEGER NOT NULL DEFAULT 0,
                analysis_retry_at INTEGER,
                created_at INTEGER NOT NULL,
                updated_at INTEGER NOT NULL
            )
        `
	createActivityEventsTable := `
            CREATE TABLE IF NOT EXISTS activity_events (
                id TEXT PRIMARY KEY,
                session_id TEXT NOT NULL,
                timestamp INTEGER NOT NULL,
                kind TEXT NOT NULL,
                app_name TEXT,
                data TEXT NOT NULL DEFAULT '{}',
                created_at INTEGER NOT NULL,
                FOREIGN KEY (session_id) REFERENCES activity_sessions(id) ON DELETE CASCADE
            )
        `
	createActivitySnapshotsTable := `
            CREATE TABLE IF NOT EXISTS activity_snapshots (
                id TEXT PRIMARY KEY,
                session_id TEXT NOT NULL,
                timestamp INTEGER NOT NULL,
                file_path TEXT NOT NULL,
                width INTEGER NOT NULL DEFAULT 0,
                height INTEGER NOT NULL DEFAULT 0,
                size_bytes INTEGER NOT NULL DEFAULT 0,
                trigger TEXT NOT NULL DEFAULT 'heartbeat',
                app_name TEXT,
                window_title TEXT,
                hash_hex TEXT,
                histogram TEXT,
                diff_pct REAL,
                storage_tier TEXT NOT NULL DEFAULT 'hot',
                created_at INTEGER NOT NULL,
                FOREIGN KEY (session_id) REFERENCES activity_sessions(id) ON DELETE CASCADE
            )
        `
	createActivityOcrFramesTable := `
            CREATE TABLE IF NOT EXISTS activity_ocr_frames (
                id TEXT PRIMARY KEY,
                snapshot_id TEXT NOT NULL,
                session_id TEXT NOT NULL,
                text TEXT NOT NULL,
                char_count INTEGER NOT NULL DEFAULT 0,
                token_count INTEGER NOT NULL DEFAULT 0,
                embedding BLOB,
                embedding_model TEXT,
                embedding_dim INTEGER,
                created_at INTEGER NOT NULL,
                FOREIGN KEY (snapshot_id) REFERENCES activity_snapshots(id) ON DELETE CASCADE,
                FOREIGN KEY (session_id) REFERENCES activity_sessions(id) ON DELETE CASCADE
            )
        `
	createActivitySummariesTable := `
            CREATE TABLE IF NOT EXISTS activity_summaries (
                id TEXT PRIMARY KEY,
                kind TEXT NOT NULL,
                date_key TEXT NOT NULL,
                summary TEXT,
                stats TEXT NOT NULL DEFAULT '{}',
                model TEXT,
                is_partial INTEGER NOT NULL DEFAULT 1,
                created_at INTEGER NOT NULL,
                updated_at INTEGER NOT NULL,
                UNIQUE(kind, date_key)
            )
        `
	// Base indexes that don't depend on migrations
	createBaseIndexes := []string{
		`CREATE INDEX IF NOT EXISTS idx_messages_thread_id ON chat_messages(thread_id)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_timestamp ON chat_messages(timestamp)`,
		// Covering index for versionInfo query - allows fetching id, slot_id, created_at without reading the main table (which contains large message JSON)
		`CREATE INDEX IF NOT EXISTS idx_messages_version_info ON chat_messages(thread_id, timestamp, id, slot_id, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_parent_id ON chat_messages(parent_id)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_slot_id ON chat_messages(slot_id)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_depth ON chat_messages(depth)`,
		`CREATE INDEX IF NOT EXISTS idx_threads_updated_at ON chat_threads(updated_at)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_agent_missions_thread_root ON agent_missions(thread_id, root_message_id)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_missions_thread_id ON agent_missions(thread_id)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_missions_updated_at ON agent_missions(updated_at)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_runs_mission_id ON agent_runs(mission_id)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_runs_parent_run_id ON agent_runs(parent_run_id)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_runs_status ON agent_runs(status)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_handoffs_mission_id ON agent_handoffs(mission_id)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_handoffs_from_run_id ON agent_handoffs(from_run_id)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_handoffs_to_run_id ON agent_handoffs(to_run_id)`,
		`CREATE INDEX IF NOT EXISTS idx_providers_type ON providers(type)`,
		`CREATE INDEX IF NOT EXISTS idx_providers_enabled ON providers(enabled)`,
		`CREATE INDEX IF NOT EXISTS idx_provider_models_cache_provider_id ON provider_models_cache(provider_id)`,
		`CREATE INDEX IF NOT EXISTS idx_prompt_apps_enabled ON prompt_apps(enabled)`,
		`CREATE INDEX IF NOT EXISTS idx_prompt_apps_sort_order ON prompt_apps(sort_order)`,
		`CREATE INDEX IF NOT EXISTS idx_prompt_app_executions_prompt_app_id ON prompt_app_executions(prompt_app_id)`,
		`CREATE INDEX IF NOT EXISTS idx_prompt_app_executions_thread_id ON prompt_app_executions(thread_id)`,
		`CREATE INDEX IF NOT EXISTS idx_prompt_app_executions_created_at ON prompt_app_executions(created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_gallery_created_at ON gallery_images(created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_gallery_message_id ON gallery_images(message_id)`,
		`CREATE INDEX IF NOT EXISTS idx_mcp_servers_enabled ON mcp_servers(enabled)`,
		`CREATE INDEX IF NOT EXISTS idx_mcp_servers_registry_id ON mcp_servers(registry_id)`,
		`CREATE INDEX IF NOT EXISTS idx_workspaces_is_temporary ON workspaces(is_temporary)`,
		`CREATE INDEX IF NOT EXISTS idx_workspaces_show_in_list ON workspaces(show_in_list)`,
		`CREATE INDEX IF NOT EXISTS idx_prompts_sort_order ON prompts(sort_order)`,
		`CREATE INDEX IF NOT EXISTS idx_prompts_name ON prompts(name)`,
		`CREATE INDEX IF NOT EXISTS idx_skills_enabled ON skills(enabled)`,
		`CREATE INDEX IF NOT EXISTS idx_skills_path ON skills(path)`,
		`CREATE INDEX IF NOT EXISTS idx_plugins_enabled ON plugins(enabled)`,
		`CREATE INDEX IF NOT EXISTS idx_plugins_source ON plugins(source)`,
		`CREATE INDEX IF NOT EXISTS idx_plugin_permissions_plugin_id ON plugin_permissions(plugin_id)`,
		`CREATE INDEX IF NOT EXISTS idx_mcp_oauth_tokens_server_id ON mcp_oauth_tokens(server_id)`,
		`CREATE INDEX IF NOT EXISTS idx_custom_themes_name ON custom_themes(name)`,
		`CREATE INDEX IF NOT EXISTS idx_custom_themes_type ON custom_themes(type)`,
		// Usage records indexes for fast aggregation queries
		`CREATE INDEX IF NOT EXISTS idx_usage_records_date ON usage_records(date)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_records_model_date ON usage_records(model, date)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_records_provider_date ON usage_records(provider_id, date)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_records_message_id ON usage_records(message_id)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_records_thread_id ON usage_records(thread_id)`,
		`CREATE INDEX IF NOT EXISTS idx_aux_usage_records_date ON aux_usage_records(date)`,
		`CREATE INDEX IF NOT EXISTS idx_aux_usage_records_model_date ON aux_usage_records(model, date)`,
		`CREATE INDEX IF NOT EXISTS idx_aux_usage_records_provider_date ON aux_usage_records(provider_id, date)`,
		// Agent operation tracing indexes
		`CREATE INDEX IF NOT EXISTS idx_agent_op_traces_message ON agent_op_traces(message_id)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_op_traces_thread ON agent_op_traces(thread_id, started_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_op_traces_status ON agent_op_traces(status)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_op_trace_steps_op ON agent_op_trace_steps(op_id, seq)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_op_trace_steps_thread ON agent_op_trace_steps(thread_id)`,
		// Activity Recorder indexes
		`CREATE INDEX IF NOT EXISTS idx_activity_sessions_started_at ON activity_sessions(started_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_activity_sessions_ended_at ON activity_sessions(ended_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_activity_sessions_analysis_status ON activity_sessions(analysis_status)`,
		`CREATE INDEX IF NOT EXISTS idx_activity_sessions_storage_tier ON activity_sessions(storage_tier)`,
		`CREATE INDEX IF NOT EXISTS idx_activity_events_session ON activity_events(session_id, timestamp)`,
		`CREATE INDEX IF NOT EXISTS idx_activity_events_kind ON activity_events(kind)`,
		`CREATE INDEX IF NOT EXISTS idx_activity_snapshots_session ON activity_snapshots(session_id, timestamp)`,
		`CREATE INDEX IF NOT EXISTS idx_activity_snapshots_storage_tier ON activity_snapshots(storage_tier)`,
		`CREATE INDEX IF NOT EXISTS idx_activity_ocr_frames_session ON activity_ocr_frames(session_id)`,
		`CREATE INDEX IF NOT EXISTS idx_activity_ocr_frames_snapshot ON activity_ocr_frames(snapshot_id)`,
		`CREATE INDEX IF NOT EXISTS idx_activity_ocr_frames_embedding_null ON activity_ocr_frames(session_id) WHERE embedding IS NULL`,
		`CREATE INDEX IF NOT EXISTS idx_activity_ocr_frames_embedding_created ON activity_ocr_frames(created_at DESC) WHERE embedding IS NOT NULL`,
		`CREATE INDEX IF NOT EXISTS idx_activity_summaries_date ON activity_summaries(kind, date_key)`,
		`CREATE INDEX IF NOT EXISTS idx_activity_sessions_project ON activity_sessions(project)`,
	}
	m.must(`
            CREATE TABLE IF NOT EXISTS secrets (
                name TEXT PRIMARY KEY,
                encrypted_value TEXT NOT NULL,
                note TEXT,
                env INTEGER NOT NULL DEFAULT 1,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `)
	m.must(createThreadsTable)
	m.must(createMessagesTable)
	m.must(createSettingsTable)
	m.must(createAgentMissionsTable)
	m.must(createAgentRunsTable)
	m.must(createAgentHandoffsTable)
	m.must(createMissionSprintsTable)
	m.must(createSprintContractsTable)
	m.must(createSprintEvaluationsTable)
	m.must(createProvidersTable)
	m.must(createModelCapabilitiesCacheTable)
	m.must(createProviderModelsCacheTable)
	m.must(createThreadDiffStatsCacheTable)
	m.must(createToolGroupSummariesTable)
	m.must(createPromptAppsTable)
	m.must(createPromptAppExecutionsTable)
	m.must(createGalleryImagesTable)
	m.must(createMCPServersTable)
	m.must(createWorkspacesTable)
	m.must(createRemoteHostsTable)
	m.must(createEmailAccountsTable)
	m.must(createInboxItemsTable)
	m.must(`CREATE INDEX IF NOT EXISTS idx_inbox_items_account_status ON inbox_items(account_id, status)`)
	m.must(`CREATE UNIQUE INDEX IF NOT EXISTS idx_inbox_items_message ON inbox_items(account_id, message_id)`)
	m.must(createPromptsTable)
	m.must(createSkillsTable)
	m.must(createPluginsTable)
	m.must(createPluginPermissionsTable)
	m.must(createMCPOAuthTokensTable)
	m.must(createCustomThemesTable)
	m.must(createThreadLabelsTable)
	m.must(createChannelMappingsTable)
	m.must(createMigrationsTable)
	m.must(createUsageRecordsTable)
	m.must(createAuxUsageRecordsTable)
	m.must(createUsageMigrationStatusTable)
	m.must(createActivitySessionsTable)
	m.must(createActivityEventsTable)
	m.must(createActivitySnapshotsTable)
	m.must(createActivityOcrFramesTable)
	m.must(createActivitySummariesTable)
	m.must(createAgentOpTracesTable)
	m.must(createAgentOpTraceStepsTable)
	// References (双链): who mentions what. Plain text columns, no foreign
	// keys on purpose (see postmortem/091) — rows are reaped explicitly in
	// deleteThread/deleteMessage. `to_uri` is the canonical alma:// form.
	m.must(`
            CREATE TABLE IF NOT EXISTS reference_links (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                from_uri TEXT NOT NULL,
                to_uri TEXT NOT NULL,
                to_kind TEXT NOT NULL,
                label TEXT,
                thread_id TEXT,
                message_id TEXT,
                slot_id TEXT,
                role TEXT,
                source TEXT NOT NULL DEFAULT 'message',
                created_at TEXT NOT NULL
            )
        `)
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_reference_links_to ON reference_links (to_uri, created_at)`)
	})
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_reference_links_from ON reference_links (from_uri)`)
	})
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_reference_links_message ON reference_links (message_id)`)
	})
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_reference_links_thread ON reference_links (thread_id)`)
	})
	// Migration: earlier builds had UNIQUE(from_uri, to_uri). Manual/body edges
	// can now share a from_uri with different sources, so the uniqueness key
	// grows a source column. Drop the old index first (no-op on fresh DBs).
	m.try(func() {
		m.must(`ALTER TABLE reference_links ADD COLUMN source TEXT NOT NULL DEFAULT 'message'`)
	})
	m.try(func() {
		m.must(`DROP INDEX IF EXISTS idx_reference_links_unique`)
	})
	m.try(func() {
		m.must(`CREATE UNIQUE INDEX IF NOT EXISTS idx_reference_links_unique ON reference_links (from_uri, to_uri, source)`)
	})
	// A snippet is a user-captured text selection from a message. It is a
	// first-class object so it can be @-mentioned, resolved and back-linked
	// even after the source message is edited (hash lets us flag drift).
	m.must(`
            CREATE TABLE IF NOT EXISTS reference_snippets (
                id TEXT PRIMARY KEY,
                thread_id TEXT NOT NULL,
                message_id TEXT,
                slot_id TEXT,
                text TEXT NOT NULL,
                text_hash TEXT NOT NULL,
                title TEXT,
                created_at TEXT NOT NULL
            )
        `)
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_reference_snippets_thread ON reference_snippets (thread_id, created_at)`)
	})
	// Temporary references (「加入参考」): see ScratchReferenceRow.
	m.must(`
            CREATE TABLE IF NOT EXISTS scratch_references (
                id TEXT PRIMARY KEY,
                kind TEXT NOT NULL,
                label TEXT NOT NULL,
                payload TEXT NOT NULL DEFAULT '{}',
                thread_id TEXT,
                workspace_id TEXT,
                created_at TEXT NOT NULL,
                expires_at TEXT,
                expired_at TEXT,
                reminded_at TEXT,
                promoted_uri TEXT,
                cited_at TEXT
            )
        `)
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_scratch_references_expires ON scratch_references (expired_at, expires_at)`)
	})
	// Migration: a scratch reference cited by a sent message keeps its content past expiry.
	m.try(func() {
		m.must(`ALTER TABLE scratch_references ADD COLUMN cited_at TEXT`)
	})
	// The context injected in front of each user message, replayed verbatim
	// on later turns so the prompt cache prefix holds (see turnContext.ts).
	m.must(`
            CREATE TABLE IF NOT EXISTS turn_contexts (
                message_id TEXT PRIMARY KEY,
                thread_id TEXT NOT NULL,
                memory TEXT NOT NULL,
                dynamic TEXT NOT NULL,
                created_at TEXT NOT NULL
            )
        `)
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_turn_contexts_thread ON turn_contexts (thread_id)`)
	})
	// Recently Deleted: a deleted chat's rows (the thread row, its
	// messages and side tables, as JSON in `payload`), restorable for
	// THREAD_TRASH_RETENTION_DAYS (threadshttp/trash.go).
	m.must(`
            CREATE TABLE IF NOT EXISTS thread_trash (
                thread_id TEXT PRIMARY KEY,
                title TEXT NOT NULL,
                workspace_id TEXT,
                artifact_workspace_id TEXT,
                message_count INTEGER NOT NULL DEFAULT 0,
                deleted_at TEXT NOT NULL,
                payload TEXT NOT NULL
            )
        `)
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_thread_trash_deleted ON thread_trash (deleted_at)`)
	})
	// 结晶 (crystallization): the pre-object stage of @-objects.
	// crystal_terms is the PASSIVE ledger — appellations the user keeps
	// using, counted with dispersion, NO object identity until nucleus.
	// crystals holds nuclei/seeds → candidates → formal objects (same id
	// through the whole lifecycle so trails survive the upgrade).
	m.must(`
            CREATE TABLE IF NOT EXISTS crystal_terms (
                id TEXT PRIMARY KEY,
                term TEXT NOT NULL,
                status TEXT NOT NULL DEFAULT 'latent',
                count INTEGER NOT NULL DEFAULT 0,
                turn_ids TEXT NOT NULL DEFAULT '[]',
                thread_ids TEXT NOT NULL DEFAULT '[]',
                days TEXT NOT NULL DEFAULT '[]',
                occurrences TEXT NOT NULL DEFAULT '[]',
                crystal_id TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `)
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_crystal_terms_status ON crystal_terms (status, updated_at)`)
	})
	m.must(`
            CREATE TABLE IF NOT EXISTS crystals (
                id TEXT PRIMARY KEY,
                origin TEXT NOT NULL,
                stage TEXT NOT NULL DEFAULT 'candidate',
                name TEXT NOT NULL,
                type TEXT,
                dormant INTEGER NOT NULL DEFAULT 0,
                slot INTEGER,
                term_id TEXT,
                checklist TEXT NOT NULL DEFAULT '{}',
                notified INTEGER NOT NULL DEFAULT 0,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL,
                formal_at TEXT
            )
        `)
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_crystals_stage ON crystals (stage, dormant, updated_at)`)
	})
	m.must(`
            CREATE TABLE IF NOT EXISTS crystal_bundles (
                id TEXT PRIMARY KEY,
                name TEXT,
                thread_id TEXT NOT NULL,
                anchor_ids TEXT NOT NULL,
                created_at TEXT NOT NULL
            )
        `)
	m.must(`
            CREATE TABLE IF NOT EXISTS crystal_materials (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                crystal_id TEXT NOT NULL,
                kind TEXT NOT NULL,
                ref TEXT NOT NULL,
                source TEXT NOT NULL,
                created_at TEXT NOT NULL
            )
        `)
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_crystal_materials_crystal ON crystal_materials (crystal_id, created_at)`)
	})
	m.try(func() {
		m.must(`CREATE UNIQUE INDEX IF NOT EXISTS idx_crystal_materials_unique ON crystal_materials (crystal_id, kind, ref)`)
	})
	m.must(`
            CREATE TABLE IF NOT EXISTS crystal_processed_anchors (
                anchor_id TEXT PRIMARY KEY,
                processed_at TEXT NOT NULL
            )
        `)
	// Thread briefs — the lightweight background summary of what a thread
	// is ABOUT (topic/goal/objects/conclusions), plus the one follow-up
	// commitment the user voiced. Written only at turn end, only when the
	// material actually grew; `content_hash` is what makes "no new content
	// → reuse, don't re-spend a model call" mechanical rather than a
	// heuristic. Everything downstream (GTD todo, project clustering)
	// reads these rows and never calls a model of its own.
	m.must(`
            CREATE TABLE IF NOT EXISTS thread_briefs (
                thread_id TEXT PRIMARY KEY,
                brief TEXT NOT NULL,
                content_hash TEXT NOT NULL,
                material_len INTEGER NOT NULL DEFAULT 0,
                user_turns INTEGER NOT NULL DEFAULT 0,
                model TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `)
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_thread_briefs_updated ON thread_briefs (updated_at)`)
	})
	// Small kv for the brief pipeline's own bookkeeping (same shape as
	// gallery_cache_meta). Holds `enabledAt`: threads created before the
	// user switched the feature on are never swept up automatically —
	// they come in only through an explicit backfill.
	m.must(`CREATE TABLE IF NOT EXISTS thread_brief_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`)
	// Project suggestions — a draft the USER judges, never an applied change.
	// `signature` is what the suggestion was computed from (the sorted thread
	// ids): a dismissed suggestion only comes back when that set actually
	// grew, so "no new evidence" means no repeat nagging.
	m.must(`
            CREATE TABLE IF NOT EXISTS project_suggestions (
                id TEXT PRIMARY KEY,
                kind TEXT NOT NULL,
                workspace_id TEXT,
                thread_ids TEXT NOT NULL DEFAULT '[]',
                draft TEXT NOT NULL,
                reason TEXT NOT NULL DEFAULT '',
                status TEXT NOT NULL DEFAULT 'open',
                signature TEXT NOT NULL,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `)
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_project_suggestions_status ON project_suggestions (status, updated_at)`)
	})
	// Phones that asked to be notified (APNs device tokens). Keyed by
	// token: the phone re-registers on every launch and the row simply
	// refreshes. `environment` says which APNs host the relay must use.
	m.must(`
            CREATE TABLE IF NOT EXISTS mobile_push_devices (
                token TEXT PRIMARY KEY,
                platform TEXT NOT NULL DEFAULT 'ios',
                environment TEXT NOT NULL DEFAULT 'production',
                device_name TEXT,
                app_version TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `)
	// Migration: the phone's own stable id. Rows were keyed by APNs token
	// alone, so a reinstall or a debug/TestFlight switch (new token) left
	// the old row behind and Settings listed one phone twice. When the
	// column is first added, merge those legacy duplicates once: rows
	// under the same name keep only the most recently seen.
	m.try(func() {
		m.must(`ALTER TABLE mobile_push_devices ADD COLUMN device_id TEXT`)
		m.must(`
                DELETE FROM mobile_push_devices
                WHERE device_name IS NOT NULL
                  AND EXISTS (
                    SELECT 1 FROM mobile_push_devices newer
                    WHERE newer.device_name = mobile_push_devices.device_name
                      AND newer.platform = mobile_push_devices.platform
                      AND (newer.updated_at > mobile_push_devices.updated_at
                        OR (newer.updated_at = mobile_push_devices.updated_at AND newer.token > mobile_push_devices.token))
                  )
            `)
	})
	// Migration: what the phone asked to be told (mobile-push-prefs.ts),
	// as JSON; null on rows from before it: everything, at once.
	m.try(func() { m.must(`ALTER TABLE mobile_push_devices ADD COLUMN notify_prefs TEXT`) })
	// Phones removed from Settings → Remote Access. `key` is
	// `device:<id>` (that phone is refused on every request) or
	// `token:<apns token>` (an old build: its token may not re-register).
	m.must(`
            CREATE TABLE IF NOT EXISTS mobile_revoked_devices (
                key TEXT PRIMARY KEY,
                device_name TEXT,
                revoked_at TEXT NOT NULL
            )
        `)
	// Tool approvals: a thread's "Always Allow" grants (tool-approval.ts
	// policy keys, e.g. `bash:thread:<id>:all`). Kept here so a long task
	// that spans an app restart is not asked again for what the user
	// already allowed in that thread. Threadless grants stay in memory.
	m.must(`
            CREATE TABLE IF NOT EXISTS tool_approval_grants (
                policy_key TEXT PRIMARY KEY,
                thread_id TEXT NOT NULL,
                granted_at TEXT NOT NULL
            )
        `)
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_tool_approval_grants_thread ON tool_approval_grants (thread_id)`)
	})
	// Computer Use: per-app approval gate. Matches Codex's
	// computer_use_mcp_app_approval_requested flow — the first time
	// a session targets a new app, the user must approve.
	m.must(`
            CREATE TABLE IF NOT EXISTS computer_use_app_approvals (
                bundle_id TEXT PRIMARY KEY,
                app_name TEXT,
                approved_at TEXT,
                revoked_at TEXT,
                use_count INTEGER NOT NULL DEFAULT 0,
                last_used_at TEXT
            )
        `)
	// Computer Use: opt-in action log for debugging / training traces.
	m.must(`
            CREATE TABLE IF NOT EXISTS computer_use_action_log (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                logged_at TEXT NOT NULL,
                tool_name TEXT NOT NULL,
                bundle_id TEXT,
                pid INTEGER,
                args_json TEXT NOT NULL,
                duration_ms INTEGER NOT NULL,
                screenshot_sha TEXT,
                error_code TEXT
            )
        `)
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_cu_action_log_bundle_time ON computer_use_action_log (bundle_id, logged_at)`)
	})
	// Migration: rename legacy "crystal_*" columns to "analysis_*" on
	// databases that were created with the older schema. SQLite 3.25+
	// supports RENAME COLUMN. Each statement is independently try-catched
	// because repeated startups would otherwise always throw.
	legacyActivityRenames := [][2]string{
		{"crystal_status", "analysis_status"},
		{"crystal_title", "analysis_title"},
		{"crystal_description", "analysis_description"},
		{"crystal_model", "analysis_model"},
		{"crystal_error", "analysis_error"},
		{"crystallized_at", "analyzed_at"},
	}
	for _, r := range legacyActivityRenames {
		m.try(func() {
			m.must("ALTER TABLE activity_sessions RENAME COLUMN " + r[0] + " TO " + r[1])
		})
		// already renamed on fresh installs — no-op
	}
	// Migration: also flip the literal status value.
	m.try(func() {
		m.must(`UPDATE activity_sessions SET analysis_status = 'analyzed' WHERE analysis_status = 'crystallized'`)
	})
	// Drop the old index name if it exists; the new one is created below.
	m.try(func() {
		m.must(`DROP INDEX IF EXISTS idx_activity_sessions_crystal_status`)
	})
	// Migration: add entity-extraction columns for rich activity reporting.
	// These are populated by activityAnalyzer with structured extraction
	// (PRs, people, identifiers, versions, URLs, decisions, project).
	m.try(func() {
		m.must(`ALTER TABLE activity_sessions ADD COLUMN entities TEXT NOT NULL DEFAULT '{}'`)
	})
	m.try(func() {
		m.must(`ALTER TABLE activity_sessions ADD COLUMN topics TEXT NOT NULL DEFAULT '[]'`)
	})
	// One-time repair of trace identity, so history groups the same way new
	// rows will. Reported: 136 grok rows carried a doubled `plugin-` prefix
	// and a `.chat` suffix from the AI SDK's own provider label, splitting one
	// provider into two rows in every GROUP BY; and the same finish reason
	// was written as both `tool-calls` and `tool_calls` depending on who sent
	// it. Both are now normalised on write; these fix what is already stored.
	m.try(func() {
		m.must(`
                UPDATE agent_op_traces
                SET provider_id = REPLACE(REPLACE(provider_id, 'plugin-plugin:', 'plugin:'), '.chat', '')
                WHERE provider_id LIKE 'plugin-plugin:%'
            `)
	})
	m.try(func() {
		m.must(`
                UPDATE agent_op_traces SET turn_end_reason = REPLACE(turn_end_reason, '_', '-')
                WHERE turn_end_reason LIKE '%!_%' ESCAPE '!'
            `)
	})
	m.try(func() {
		m.must(`
                UPDATE agent_op_traces SET turn_end_reason_normalized = REPLACE(turn_end_reason_normalized, '_', '-')
                WHERE turn_end_reason_normalized LIKE '%!_%' ESCAPE '!'
            `)
	})
	m.try(func() {
		m.must(`ALTER TABLE activity_sessions ADD COLUMN project TEXT`)
	})
	m.try(func() {
		m.must(`ALTER TABLE activity_sessions ADD COLUMN highlights TEXT NOT NULL DEFAULT '[]'`)
	})
	// A failed analysis is retried with a bounded backoff (alma-releases#620):
	// how many retries it has had, and when the next one is due.
	m.try(func() {
		m.must(`ALTER TABLE activity_sessions ADD COLUMN analysis_attempts INTEGER NOT NULL DEFAULT 0`)
	})
	m.try(func() {
		m.must(`ALTER TABLE activity_sessions ADD COLUMN analysis_retry_at INTEGER`)
	})
	for _, index := range createBaseIndexes {
		m.must(index)
	}
	// What the user removed from the Gallery: single images by id, and a
	// "Clear all" cutoff (gallery_cache_meta 'cleared_before', the newest
	// created_at cleared). gallery_images is derived and rebuilt, so the
	// removal has to live beside it, or a rebuild/re-sync brings it back.
	m.try(func() {
		m.must(`CREATE TABLE IF NOT EXISTS gallery_hidden (id TEXT PRIMARY KEY, hidden_at TEXT NOT NULL)`)
		m.must(`CREATE TABLE IF NOT EXISTS gallery_cache_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`)
	})
	// Migration: add thread_title to gallery_images if missing (derived data, safe to rebuild)
	m.try(func() {
		_, cols := m.columns("gallery_images")
		needsRebuild := false
		if !cols["thread_title"] {
			m.must(`ALTER TABLE gallery_images ADD COLUMN thread_title TEXT NOT NULL DEFAULT ''`)
			needsRebuild = true
		}
		if !cols["width"] {
			m.must(`ALTER TABLE gallery_images ADD COLUMN width INTEGER`)
			needsRebuild = true
		}
		if !cols["height"] {
			m.must(`ALTER TABLE gallery_images ADD COLUMN height INTEGER`)
			needsRebuild = true
		}
		if !cols["aspect_ratio"] {
			m.must(`ALTER TABLE gallery_images ADD COLUMN aspect_ratio REAL`)
			needsRebuild = true
		}
		if !cols["file_path"] {
			m.must(`ALTER TABLE gallery_images ADD COLUMN file_path TEXT`)
			needsRebuild = true
		}
		if needsRebuild {
			m.rebuildGalleryImagesCache()
		}
	})
	// Best-effort lightweight migrations for existing DBs
	// Fix dirty data: cron bug left NULL metadata/updated_at in chat_messages.
	// This used to be two whole-table UPDATEs here on every launch; it is
	// now fixNullMessageFieldsInRange(), run once per database in rowid
	// chunks after the server is listening (server.ts).
	// Clean up any leftover temp table from a previous failed migration attempt
	m.try(func() {
		m.must(`DROP TABLE IF EXISTS chat_messages_new`)
	})
	// Fix: if id column lost PRIMARY KEY from a prior migration, add index as workaround
	m.try(func() {
		m.must(`CREATE UNIQUE INDEX IF NOT EXISTS idx_chat_messages_id ON chat_messages(id)`)
	})
	// Multi-Bot Personal Agents, Collaborative Rooms, Goals & Group Memberships
	m.must(`
            CREATE TABLE IF NOT EXISTS bots (
                id TEXT PRIMARY KEY,
                slug TEXT NOT NULL UNIQUE,
                name TEXT NOT NULL,
                avatar TEXT,
                color TEXT NOT NULL DEFAULT '#6366f1',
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
            )
        `)
	m.must(`
            CREATE TABLE IF NOT EXISTS bot_rooms (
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
            )
        `)
	m.must(`
            CREATE TABLE IF NOT EXISTS bot_room_members (
                room_thread_id TEXT NOT NULL REFERENCES bot_rooms(thread_id) ON DELETE CASCADE,
                bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
                role TEXT NOT NULL DEFAULT 'member',
                joined_at TEXT NOT NULL,
                PRIMARY KEY (room_thread_id, bot_id)
            )
        `)
	m.must(`
            CREATE TABLE IF NOT EXISTS bot_goals (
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
            )
        `)
	m.must(`
            CREATE TABLE IF NOT EXISTS bot_goal_tasks (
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
            )
        `)
	m.must(`
            CREATE TABLE IF NOT EXISTS bot_group_memberships (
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
            )
        `)
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_bots_slug ON bots(slug)`)
		m.must(`CREATE INDEX IF NOT EXISTS idx_bots_dm_thread ON bots(dm_thread_id)`)
		m.must(`CREATE INDEX IF NOT EXISTS idx_bot_room_members_bot ON bot_room_members(bot_id)`)
		m.must(`CREATE INDEX IF NOT EXISTS idx_bot_goals_room ON bot_goals(room_thread_id)`)
		m.must(`CREATE INDEX IF NOT EXISTS idx_bot_goal_tasks_goal ON bot_goal_tasks(goal_id)`)
		m.must(`CREATE INDEX IF NOT EXISTS idx_bot_group_memberships_target ON bot_group_memberships(target_kind, platform, target_id)`)
		m.must(`CREATE INDEX IF NOT EXISTS idx_bot_group_memberships_bot ON bot_group_memberships(bot_id)`)
	})
	// Fix: prior metadata migration left FK references pointing to "chat_messages_old"
	// in gallery_images and usage_records tables. Recreate those tables with correct FK.
	m.tryCatch(func() {
		brokenFk := m.strings(`SELECT name FROM sqlite_master WHERE type='table' AND sql LIKE '%chat_messages_old%'`)
		if len(brokenFk) > 0 {
			m.must(`PRAGMA foreign_keys=OFF`)
			m.must(`BEGIN TRANSACTION`)
			for _, name := range brokenFk {
				orig := m.strings(`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, name)
				if len(orig) == 0 || orig[0] == "" {
					continue
				}
				fixedSQL := strings.Replace(chatMessagesOldRe.ReplaceAllString(orig[0], "chat_messages"), name, name+"_fk_fix", 1)
				cols := m.columnNames(name)
				colList := strings.Join(cols, ", ")
				m.must(fixedSQL)
				m.must("INSERT INTO " + name + "_fk_fix (" + colList + ") SELECT " + colList + " FROM " + name)
				m.must("DROP TABLE " + name)
				m.must("ALTER TABLE " + name + "_fk_fix RENAME TO " + name)
			}
			m.must(`COMMIT`)
			m.must(`PRAGMA foreign_keys=ON`)
			m.log("[DB] Fixed broken FK references in: " + strings.Join(brokenFk, ", "))
		}
	}, func() {
		m.try(func() { m.must(`ROLLBACK`) })
		m.try(func() { m.must(`PRAGMA foreign_keys=ON`) })
	})
	m.try(func() {
		m.must(`ALTER TABLE chat_messages ADD COLUMN parent_id TEXT`)
	})
	m.try(func() {
		m.must(`ALTER TABLE chat_messages ADD COLUMN slot_id TEXT`)
	})
	m.try(func() {
		m.must(`ALTER TABLE chat_messages ADD COLUMN depth INTEGER NOT NULL DEFAULT 0`)
	})
	// Migration: Add parent_tool_call_id for subagent message linking
	m.try(func() {
		m.must(`ALTER TABLE chat_messages ADD COLUMN parent_tool_call_id TEXT`)
	})
	// Depends on the migration above, including on a fresh database.
	// Date discovery must not scan the image/tool-heavy message table.
	m.must(`CREATE INDEX IF NOT EXISTS idx_messages_sent_time_sources ON chat_messages(created_at, thread_id, id, parent_tool_call_id)`)
	m.must(temporalIndexMigration)
	m.must(timeCluesMigration)
	m.must(teamTimeCluesMigration)
	// Migration: date spans (10月12日至10月14日) carry an inclusive end day.
	m.try(func() {
		m.must(`ALTER TABLE message_time_clues ADD COLUMN end_date TEXT`)
	})
	// Migration: clues the user dismissed stay indexed but never surface again.
	m.try(func() {
		m.must(`ALTER TABLE message_time_clues ADD COLUMN ignored INTEGER NOT NULL DEFAULT 0`)
	})
	m.try(func() {
		m.must(`ALTER TABLE chat_threads ADD COLUMN reasoning_effort TEXT DEFAULT 'medium'`)
	})
	// Migration: per-thread Fast mode (priority service tier)
	m.try(func() {
		m.must(`ALTER TABLE chat_threads ADD COLUMN fast_mode INTEGER`)
	})
	m.try(func() {
		m.must(`ALTER TABLE chat_threads ADD COLUMN prompt_app_id TEXT REFERENCES prompt_apps(id) ON DELETE SET NULL`)
	})
	// Migration: Add tools and reasoning_effort columns to prompt_apps
	m.try(func() {
		m.must(`ALTER TABLE prompt_apps ADD COLUMN tools TEXT`)
	})
	m.try(func() {
		m.must(`ALTER TABLE prompt_apps ADD COLUMN reasoning_effort TEXT`)
	})
	// Migration: Add expects_image_result column to prompt_apps
	m.try(func() {
		m.must(`ALTER TABLE prompt_apps ADD COLUMN expects_image_result INTEGER NOT NULL DEFAULT 0`)
	})
	// Migration: Add is_incognito column to prompt_apps
	m.try(func() {
		m.must(`ALTER TABLE prompt_apps ADD COLUMN is_incognito INTEGER NOT NULL DEFAULT 0`)
	})
	// Migration: Add shortcut column to prompt_apps for global hotkey
	m.try(func() {
		m.must(`ALTER TABLE prompt_apps ADD COLUMN shortcut TEXT`)
	})
	// Migration: Add window size and font size columns to prompt_apps
	m.try(func() {
		m.must(`ALTER TABLE prompt_apps ADD COLUMN window_width INTEGER`)
	})
	m.try(func() {
		m.must(`ALTER TABLE prompt_apps ADD COLUMN window_height INTEGER`)
	})
	m.try(func() {
		m.must(`ALTER TABLE prompt_apps ADD COLUMN font_size INTEGER`)
	})
	// Migration: Add tools column to chat_threads
	m.try(func() {
		m.must(`ALTER TABLE chat_threads ADD COLUMN tools TEXT`)
	})
	// Migration: Add is_favorited column to chat_threads
	m.try(func() {
		m.must(`ALTER TABLE chat_threads ADD COLUMN is_favorited INTEGER DEFAULT 0`)
	})
	// Migration: Add is_incognito column to chat_threads
	m.try(func() {
		m.must(`ALTER TABLE chat_threads ADD COLUMN is_incognito INTEGER DEFAULT 0`)
	})
	// Migration: Add pinned favorites columns to chat_threads
	m.try(func() {
		m.must(`ALTER TABLE chat_threads ADD COLUMN is_favorite_pinned INTEGER DEFAULT 0`)
	})
	m.try(func() {
		m.must(`ALTER TABLE chat_threads ADD COLUMN favorite_pinned_order INTEGER`)
	})
	// Independent from favorites/project-card stars: three stable slots for
	// cross-project shortcuts in the project sidebar.
	m.try(func() {
		m.must(`ALTER TABLE chat_threads ADD COLUMN sidebar_pin_slot INTEGER`)
	})
	// Migration: Add enable_artifacts column to chat_threads
	m.try(func() {
		m.must(`ALTER TABLE chat_threads ADD COLUMN enable_artifacts INTEGER DEFAULT 0`)
	})
	// Migration: Add workspace_id column to chat_threads
	m.try(func() {
		m.must(`ALTER TABLE chat_threads ADD COLUMN workspace_id TEXT REFERENCES workspaces(id) ON DELETE SET NULL`)
	})
	// Migration: Add artifact_workspace_id column to chat_threads for dedicated artifact workspaces
	m.try(func() {
		m.must(`ALTER TABLE chat_threads ADD COLUMN artifact_workspace_id TEXT REFERENCES workspaces(id) ON DELETE SET NULL`)
	})
	// Migration: Add skill_ids column to chat_threads for Claude Skills support
	m.try(func() {
		m.must(`ALTER TABLE chat_threads ADD COLUMN skill_ids TEXT`)
	})
	// Migration: Add tools_compact_view column to chat_threads for tool selector view preference
	m.try(func() {
		m.must(`ALTER TABLE chat_threads ADD COLUMN tools_compact_view INTEGER`)
	})
	// Migration: Add parent_thread_id for thread lineage tracking
	m.try(func() {
		m.must(`ALTER TABLE chat_threads ADD COLUMN parent_thread_id TEXT`)
	})
	// Migration: Create preview_servers table for artifact workspace live preview
	m.try(func() {
		m.must(`
                CREATE TABLE IF NOT EXISTS preview_servers (
                    id TEXT PRIMARY KEY,
                    workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
                    port INTEGER NOT NULL,
                    project_type TEXT NOT NULL,
                    command TEXT NOT NULL,
                    pid INTEGER,
                    status TEXT NOT NULL DEFAULT 'stopped',
                    last_error TEXT,
                    created_at TEXT NOT NULL,
                    updated_at TEXT NOT NULL
                )
            `)
	})
	// Migration: Add worktree support columns to workspaces table
	m.try(func() {
		m.must(`ALTER TABLE workspaces ADD COLUMN is_worktree INTEGER NOT NULL DEFAULT 0`)
	})
	m.try(func() {
		m.must(`ALTER TABLE workspaces ADD COLUMN parent_workspace_id TEXT`)
	})
	m.try(func() {
		m.must(`ALTER TABLE workspaces ADD COLUMN worktree_branch TEXT`)
	})
	m.try(func() {
		m.must(`ALTER TABLE workspaces ADD COLUMN auto_worktree INTEGER NOT NULL DEFAULT 0`)
	})
	// Migration: Add custom base branch for auto-created worktrees
	m.try(func() {
		m.must(`ALTER TABLE workspaces ADD COLUMN auto_worktree_base_branch TEXT`)
	})
	// Migration: Add PR tracking columns to workspaces for GitHub workflow integration
	m.try(func() {
		m.must(`ALTER TABLE workspaces ADD COLUMN pr_number INTEGER`)
	})
	m.try(func() {
		m.must(`ALTER TABLE workspaces ADD COLUMN pr_url TEXT`)
	})
	m.try(func() {
		m.must(`ALTER TABLE workspaces ADD COLUMN pr_state TEXT`)
	})
	m.try(func() {
		m.must(`ALTER TABLE workspaces ADD COLUMN pr_base_branch TEXT`)
	})
	// Migration: Add is_session column to workspaces (Codex-style per-chat session workspaces)
	m.try(func() {
		m.must(`ALTER TABLE workspaces ADD COLUMN is_session INTEGER NOT NULL DEFAULT 0`)
	})
	// Migration: Add api_version column to providers for Azure OpenAI
	m.try(func() {
		m.must(`ALTER TABLE providers ADD COLUMN api_version TEXT`)
	})
	// Migration: Add is_response_api column to providers for Azure OpenAI Responses API
	m.try(func() {
		m.must(`ALTER TABLE providers ADD COLUMN is_response_api INTEGER DEFAULT 0`)
	})
	// Migration: Add ACP (Agent Communication Protocol) provider columns
	m.try(func() {
		m.must(`ALTER TABLE providers ADD COLUMN acp_command TEXT`)
	})
	m.try(func() {
		m.must(`ALTER TABLE providers ADD COLUMN acp_args TEXT`)
	})
	m.try(func() {
		m.must(`ALTER TABLE providers ADD COLUMN acp_mcp_server_ids TEXT`)
	})
	m.try(func() {
		m.must(`ALTER TABLE providers ADD COLUMN acp_auth_method_id TEXT`)
	})
	// Migration: Add acp_api_provider_id column for ACP providers using external API provider
	m.try(func() {
		m.must(`ALTER TABLE providers ADD COLUMN acp_api_provider_id TEXT`)
	})
	// Migration: Add acp_model_mapping column for ACP model mapping configuration
	m.try(func() {
		m.must(`ALTER TABLE providers ADD COLUMN acp_model_mapping TEXT`)
	})
	// Migration: Add use_max_completion_tokens column for custom providers using newer OpenAI models
	m.try(func() {
		m.must(`ALTER TABLE providers ADD COLUMN use_max_completion_tokens INTEGER DEFAULT 0`)
	})
	// Migration: Add api_format column for custom providers to support different API protocols
	m.try(func() {
		m.must(`ALTER TABLE providers ADD COLUMN api_format TEXT`)
		// Migrate existing custom providers: isResponseAPI=1 → 'openai-responses', else → 'openai-chat'
		m.must(`UPDATE providers SET api_format = CASE WHEN is_response_api = 1 THEN 'openai-responses' ELSE 'openai-chat' END WHERE type = 'custom' AND api_format IS NULL`)
	})
	// Migration: Add custom_headers column for custom providers
	m.try(func() {
		m.must(`ALTER TABLE providers ADD COLUMN custom_headers TEXT`)
	})
	// Migration: Add copilot_account_id column for multi-account GitHub Copilot support
	m.try(func() {
		m.must(`ALTER TABLE providers ADD COLUMN copilot_account_id TEXT`)
	})
	// Migration: Add icon column for custom provider icon selection (@lobehub/icons id)
	m.try(func() {
		m.must(`ALTER TABLE providers ADD COLUMN icon TEXT`)
	})
	// Migration: per-model API keys (electron/provider-key-routes.ts; alma-releases#894)
	m.try(func() {
		m.must(`ALTER TABLE providers ADD COLUMN key_routes TEXT`)
	})
	// Migration: an ACP agent's own environment variables (acpUserEnv in electron/acp-launch.ts)
	m.try(func() {
		m.must(`ALTER TABLE providers ADD COLUMN acp_env TEXT`)
	})
	// Migration: Add install_url column to plugins table for update checks
	m.try(func() {
		m.must(`ALTER TABLE plugins ADD COLUMN install_url TEXT`)
	})
	// Migration: Recreate plugin_permissions table with new schema (TEXT id, created_at, updated_at)
	m.try(func() {
		// Check if table exists with old schema (INTEGER id, no created_at)
		if n, created := m.columns("plugin_permissions"); n > 0 && !created["created_at"] {
			// Drop old table and recreate with new schema
			m.must(`DROP TABLE IF EXISTS plugin_permissions`)
			m.must(`
                    CREATE TABLE IF NOT EXISTS plugin_permissions (
                        id TEXT PRIMARY KEY,
                        plugin_id TEXT NOT NULL REFERENCES plugins(id) ON DELETE CASCADE,
                        permission TEXT NOT NULL,
                        status TEXT NOT NULL DEFAULT 'pending',
                        granted_at TEXT,
                        created_at TEXT NOT NULL,
                        updated_at TEXT NOT NULL,
                        UNIQUE(plugin_id, permission)
                    )
                `)
			m.log("Migrated plugin_permissions table to new schema")
		}
	})
	// Migration: Add cache_write_input_tokens column to usage_records for tracking cache write tokens
	m.try(func() {
		m.must(`ALTER TABLE usage_records ADD COLUMN cache_write_input_tokens INTEGER DEFAULT 0`)
	})
	// Create indexes that depend on migrated columns
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_threads_prompt_app_id ON chat_threads(prompt_app_id)`)
	})
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_threads_workspace_id ON chat_threads(workspace_id)`)
	})
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_threads_artifact_workspace_id ON chat_threads(artifact_workspace_id)`)
	})
	m.try(func() {
		m.must(`CREATE INDEX IF NOT EXISTS idx_preview_servers_workspace_id ON preview_servers(workspace_id)`)
	})
	// Create FTS5 virtual table for full-text search on messages
	m.createFtsTable()
	// Migration: Remove CHECK constraint from providers.type to allow any provider type
	// This replaces the old deepseek/copilot specific migrations
	m.migrateProvidersTableRemoveTypeConstraint()
	// Custom image services may submit a task first and require status polling.
	// Run this after the legacy table recreation above so the column cannot be
	// dropped during that one-time migration.
	m.try(func() {
		m.must(`ALTER TABLE providers ADD COLUMN image_generation_mode TEXT DEFAULT 'sync'`)
	})
	// Migration: move only the old/implicit built-in AiHubMix endpoint to
	// the accessible backup domain. Preserve user-supplied proxy URLs.
	m.migrateAihubmixBackupDomain()
	// Migration: Fix duplicate predefined providers
	// This handles the bug where modifying baseURL caused new providers to be created
	m.migrateDuplicatePredefinedProviders()
	// Migration: Add available_models column and migrate data from provider_models_cache
	m.migrateProviderAvailableModels()
	// Migration: Convert models from StoredProviderModel[] to string[] (just IDs)
	m.migrateProviderModelsToIds()
	// Migration: Remove foreign key constraint from mcp_oauth_tokens table
	// Servers can come from config file (not just database), so we can't enforce referential integrity
	m.migrateMCPOAuthTokensRemoveForeignKey()
	// Migration: Rename 'capabilities' to 'capabilityOverrides' in availableModels
	// This clarifies that it stores user overrides, not full auto-detected capabilities
	m.migrateCapabilitiesToCapabilityOverrides()
	// Migration: Drop imageOutput that a bare "imagen" substring put on text models
	m.migrateUnboundedImagenImageOutput()
	// Migration: splice out the "（无输出）" bubbles background runs posted
	m.migrateRemoveNoOutputNotices()
	// Migration: Add harness columns to agent_missions
	m.try(func() {
		m.must(`ALTER TABLE agent_missions ADD COLUMN harness_mode TEXT`)
	})
	m.try(func() {
		m.must(`ALTER TABLE agent_missions ADD COLUMN spec_artifact_path TEXT`)
	})
	m.try(func() {
		m.must(`ALTER TABLE agent_missions ADD COLUMN max_iterations INTEGER`)
	})
	m.try(func() {
		m.must(`ALTER TABLE agent_missions ADD COLUMN current_phase TEXT`)
	})
	m.try(func() {
		m.must(`ALTER TABLE agent_missions ADD COLUMN current_sprint_id TEXT`)
	})
	// Migration: Add harness columns to agent_runs
	m.try(func() {
		m.must(`ALTER TABLE agent_runs ADD COLUMN harness_role TEXT`)
	})
	m.try(func() {
		m.must(`ALTER TABLE agent_runs ADD COLUMN sprint_id TEXT`)
	})
	m.try(func() {
		m.must(`ALTER TABLE agent_runs ADD COLUMN attempt_number INTEGER`)
	})
	// Migration: Add agent_id column to mission_sprints for managed agent routing
	m.try(func() {
		m.must(`ALTER TABLE mission_sprints ADD COLUMN agent_id TEXT`)
	})
	// Migration: Add remote_host_id to workspaces for SSH remote projects
	m.try(func() {
		m.must(`ALTER TABLE workspaces ADD COLUMN remote_host_id TEXT`)
	})
	// Migration: Add pinned_references to workspaces (双链 project scope)
	m.try(func() {
		m.must(`ALTER TABLE workspaces ADD COLUMN pinned_references TEXT`)
	})
	// Migration: project card + config (project-as-resumable-work-scene)
	m.try(func() {
		m.must(`ALTER TABLE workspaces ADD COLUMN project_card TEXT`)
	})
	m.try(func() {
		m.must(`ALTER TABLE workspaces ADD COLUMN project_config TEXT`)
	})
	// Migration: archived projects (removed from the sidebar, threads kept hidden)
	m.try(func() {
		m.must(`ALTER TABLE workspaces ADD COLUMN archived_at TEXT`)
	})
	// column already exists
	// Migration: user-picked project icon (emoji)
	m.try(func() {
		m.must(`ALTER TABLE workspaces ADD COLUMN icon TEXT`)
	})
	// column already exists
	// Migration: a project's additional folders (JSON array, projectFolders.ts)
	m.try(func() {
		m.must(`ALTER TABLE workspaces ADD COLUMN additional_paths TEXT`)
	})
	// column already exists
	// Migration: per-mailbox new-mail notification (on unless turned off)
	m.try(func() {
		m.must(`ALTER TABLE email_accounts ADD COLUMN notify INTEGER NOT NULL DEFAULT 1`)
	})
	// column already exists
	// Migration: a chat that /continue attached to a desktop thread (channel-continue.ts)
	m.try(func() {
		m.must(`ALTER TABLE channel_mappings ADD COLUMN attached INTEGER NOT NULL DEFAULT 0`)
	})
	// column already exists
	// Migration: the order the user arranged the bots in (null = never arranged)
	m.try(func() {
		m.must(`ALTER TABLE bots ADD COLUMN sort_order INTEGER`)
	})
	// column already exists
}
