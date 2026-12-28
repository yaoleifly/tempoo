import * as fs from 'fs';
import * as fsp from 'fs/promises';
import * as os from 'os';
import * as path from 'path';
import { app } from '../headless/electron-shim';
import { createHash } from 'crypto';
import { parseFrontmatter } from './frontmatter-repair';
import { agentPluginSkillDirs, agentPluginsDir } from '../agentPlugins';
import { fileAnswers, folderAnswers } from '../folder-answers';
import { fileURLToPath } from 'url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);

/** Bundled skills that no installed or project skill may shadow (see loadSkills). */
const PINNED_BUNDLED_SKILLS = new Set(['herdr']);

/** In a personal skill's folder: it stands in for the built-in skill of the same name (writableSkillDir). */
const OWN_COPY_FILE = '.replaces-built-in';

// Skill metadata from YAML frontmatter
export interface SkillMetadata {
    name: string;
    description: string;
    license?: string;
    'allowed-tools'?: string[];
    'always-inject'?: boolean;
    /** Claude Code's field: true makes the skill the user's to run (manualOnly). */
    'disable-model-invocation'?: unknown;
    metadata?: Record<string, unknown>;
}

/**
 * `disable-model-invocation: true` in SKILL.md (Claude Code's field): the
 * model never picks the skill itself; it runs only when the user names it in
 * a message (Discord: cgyy). Mirrored in Go's scan.go.
 */
export function isManualOnly(meta: SkillMetadata): boolean {
    const v = meta['disable-model-invocation'];
    return v === true || (typeof v === 'string' && v.trim().toLowerCase() === 'true');
}

// Skill source types
export type SkillSource = 'personal' | 'project' | 'claude-code' | 'codex' | 'agents' | 'marketplace' | 'bundled';

/**
 * The other tools' skill folders Alma reads by default. Someone who assigns
 * skills per agent elsewhere (magpie) turns a folder off as a whole instead of
 * disabling its skills one by one (Discord: sunset).
 */
export type ExternalSkillFolder = 'claudeCode' | 'codex' | 'agents' | 'claudePlugins';

// Claude Code installed plugins JSON structure
interface InstalledPluginsJson {
    version: number;
    plugins: Record<
        string,
        Array<{
            scope: string;
            installPath: string;
            version: string;
            installedAt: string;
            lastUpdated?: string;
            isLocal?: boolean;
        }>
    >;
}

// Full skill representation
export interface Skill {
    id: string;
    name: string;
    description: string;
    license?: string;
    allowedTools?: string[];
    alwaysInject?: boolean;
    metadata?: Record<string, unknown>;
    /** disable-model-invocation (isManualOnly): never offered, Skill loads it only when the user names it. */
    manualOnly?: boolean;
    content: string; // Markdown content (without frontmatter)
    fullContent: string; // Full SKILL.md content including frontmatter
    path: string; // Skill directory path
    source: SkillSource;
    enabled: boolean;
    sortOrder: number;
    updatedAt: string;
}

// Skill from filesystem (before merging with DB state)
export interface FileSystemSkill {
    id: string;
    name: string;
    description: string;
    license?: string;
    allowedTools?: string[];
    alwaysInject?: boolean;
    metadata?: Record<string, unknown>;
    manualOnly?: boolean;
    content: string;
    fullContent: string;
    path: string;
    source: SkillSource;
}

// Database skill state
export interface SkillDBState {
    id: string;
    path: string;
    enabled: boolean;
    sortOrder: number;
    updatedAt: string;
}

// Callback type for database operations
type GetSkillStatesCallback = () => Promise<SkillDBState[]>;
type SaveSkillStateCallback = (state: SkillDBState) => Promise<void>;

/** `<parent>/<dir>` of a skill path, split on either separator. */
function tail(skillPath: string): [string, string] {
    const parts = skillPath.split(/[\\/]+/).filter(Boolean);
    return [parts[parts.length - 2] ?? '', parts[parts.length - 1] ?? ''];
}

/**
 * A bundled skill's id hashes its absolute path, and that path is not stable:
 * a Linux AppImage mounts at a fresh /tmp/.mount_AlmaXXXXXX path on every
 * launch (and a moved or translocated app changes it too), so the id the
 * user's toggle was saved under is gone after an update or restart. Use the
 * newest saved state of the bundled skill in the same folder, the current
 * path's own state included: a state left under this exact path by an older
 * launch (a reorder, a stable install dir revisited) must not shadow a newer
 * choice the user made while the app ran from another path.
 */
function bundledStateByDir(states: Map<string, SkillDBState>, skillPath: string): SkillDBState | undefined {
    const [, dir] = tail(skillPath);
    let best: SkillDBState | undefined;
    for (const state of states.values()) {
        const [parent, stateDir] = tail(state.path);
        if (stateDir !== dir || (parent !== 'bundled-skills' && parent !== 'bundled')) continue;
        if (!best || state.updatedAt > best.updatedAt) best = state;
    }
    return best;
}

function newestBundledState(states: Map<string, SkillDBState>, skill: { id: string; path: string }): SkillDBState | undefined {
    const own = states.get(skill.id);
    const byDir = bundledStateByDir(states, skill.path);
    if (!own) return byDir;
    if (!byDir) return own;
    return byDir.updatedAt > own.updatedAt ? byDir : own;
}

/**
 * Whether each bundled skill that needs a Mac is offered on this platform:
 * screenshot runs screencapture, computer-use drives other Mac apps, and
 * voice runs Qwen3-TTS on Apple silicon. Elsewhere they stay enabled in
 * Settings but are not offered to a turn.
 */
export function platformSkillOffered(platform: string, arch: string): Record<string, boolean> {
    const mac = platform === 'darwin';
    return { screenshot: mac, 'computer-use': mac, voice: mac && arch === 'arm64' };
}

/** Skills that hand the work to other agents; a Task subagent is not offered them (subagentSplit). */
export const HANDOFF_SKILLS: ReadonlySet<string> = new Set(['herdr', 'lead', 'legion', 'board']);

/** How long a skill folder may take to answer (folder-answers.ts). */
const SKILL_WAIT_MS = 3000;

class SkillsManager {
    private skills: Map<string, Skill> = new Map();
    private personalSkillsPath: string;
    private claudeCodeSkillsPath: string;
    private codexSkillsPath: string;
    private agentSkillsPath: string;
    private claudePluginsPath: string;
    private getSkillStates: GetSkillStatesCallback | null = null;
    private saveSkillState: SaveSkillStateCallback | null = null;
    private getDisabledFolders: () => ExternalSkillFolder[] = () => [];
    /**
     * Skills that are only offered while something they drive is there
     * (by lowercase name), e.g. `herdr` only while herdr answers on this Mac.
     */
    private offerGates = new Map<string, () => boolean>();

    // Cache management: avoid re-scanning filesystem on every message
    private lastLoadTime = 0;
    private lastWorkspacePath: string | undefined = undefined;
    private lastDisabledFolders = '';
    private static readonly CACHE_TTL_MS = 30_000; // 30 seconds

    constructor() {
        // Personal skills location: ~/.config/alma/skills/
        this.personalSkillsPath = path.join(app.getPath('home'), '.config', 'alma', 'skills');
        // Claude Code skills location: ~/.claude/skills/
        this.claudeCodeSkillsPath = path.join(app.getPath('home'), '.claude', 'skills');
        // OpenAI Codex CLI skills location: ~/.codex/skills/
        this.codexSkillsPath = path.join(app.getPath('home'), '.codex', 'skills');
        // Agent skills location (skills.sh ecosystem): ~/.agents/skills/
        this.agentSkillsPath = path.join(app.getPath('home'), '.agents', 'skills');
        // Claude Code plugins location: ~/.claude/plugins/
        this.claudePluginsPath = path.join(app.getPath('home'), '.claude', 'plugins');
    }

    /**
     * Set database callbacks for persistence
     */
    setDBCallbacks(getStates: GetSkillStatesCallback, saveState: SaveSkillStateCallback): void {
        this.getSkillStates = getStates;
        this.saveSkillState = saveState;
    }

    /** Where to read which external skill folders are turned off. */
    setDisabledFoldersSource(getDisabled: () => ExternalSkillFolder[]): void {
        this.getDisabledFolders = getDisabled;
    }

    /**
     * Get personal skills directory path
     */
    getPersonalSkillsPath(): string {
        return this.personalSkillsPath;
    }

    /**
     * Get project skills directory path for a workspace.
     * This is the canonical location Alma *writes* project skills to.
     */
    getProjectSkillsPath(workspacePath: string): string {
        return path.join(workspacePath, '.alma', 'skills');
    }

    /**
     * Get every project-local directory skills are *read* from, in priority
     * order (later entries win). Besides Alma's own `.alma/skills`, a project
     * may ship skills in the cross-agent `.agents/skills` convention
     * (skills.sh ecosystem, same as ~/.agents/skills) or Claude Code's
     * `.claude/skills` (same as ~/.claude/skills, which is already read
     * globally — the project copy was the one convention left unscanned).
     */
    getProjectSkillsReadPaths(workspacePath: string): string[] {
        return [path.join(workspacePath, '.claude', 'skills'), path.join(workspacePath, '.agents', 'skills'), this.getProjectSkillsPath(workspacePath)];
    }

    /**
     * Get all skill root directories (for path validation)
     * Returns directories where skills can be loaded from
     */
    getAllSkillRootPaths(workspacePath?: string): string[] {
        const paths = [
            this.personalSkillsPath,
            this.claudeCodeSkillsPath,
            this.codexSkillsPath,
            this.agentSkillsPath,
            this.claudePluginsPath,
            agentPluginsDir(app.getPath('home')),
        ];
        if (workspacePath) {
            paths.push(...this.getProjectSkillsReadPaths(workspacePath));
        }
        return paths;
    }

    /**
     * Check if a path is inside any skill directory
     */
    isInsideSkillDirectory(targetPath: string, workspacePath?: string): boolean {
        const normalizedPath = path.resolve(targetPath);
        for (const skillRoot of this.getAllSkillRootPaths(workspacePath)) {
            const normalizedRoot = path.resolve(skillRoot);
            if (normalizedPath === normalizedRoot) {
                return true;
            }
            const rootWithSep = normalizedRoot.endsWith(path.sep) ? normalizedRoot : `${normalizedRoot}${path.sep}`;
            if (normalizedPath.startsWith(rootWithSep)) {
                return true;
            }
        }
        return false;
    }

    /**
     * Generate a unique ID for a skill based on its path
     */
    private generateSkillId(skillPath: string): string {
        return createHash('sha256').update(skillPath).digest('hex').substring(0, 16);
    }

    /**
     * Parse SKILL.md file content
     */
    private parseSkillMd(content: string): { metadata: SkillMetadata; content: string } | null {
        // Normalize CRLF to LF for cross-platform compatibility (Windows Git often uses CRLF)
        const normalizedContent = content.replace(/\r\n/g, '\n');

        // Check for YAML frontmatter
        const frontmatterMatch = normalizedContent.match(/^---\n([\s\S]*?)\n---\n?([\s\S]*)$/);

        if (!frontmatterMatch) {
            console.warn('[Skills] SKILL.md does not have valid YAML frontmatter');
            return null;
        }

        const [, yamlContent, markdownContent] = frontmatterMatch;

        try {
            const metadata = parseFrontmatter(yamlContent) as SkillMetadata;

            // Validate required fields
            if (!metadata.name || typeof metadata.name !== 'string') {
                console.warn('[Skills] SKILL.md missing required "name" field');
                return null;
            }
            if (!metadata.description || typeof metadata.description !== 'string') {
                console.warn('[Skills] SKILL.md missing required "description" field');
                return null;
            }

            return {
                metadata,
                content: markdownContent.trim(),
            };
        } catch (error) {
            console.error('[Skills] Failed to parse YAML frontmatter:', error);
            return null;
        }
    }

    /**
     * Scan a directory for skill folders
     */
    /**
     * Scan a REMOTE workspace's project skill roots through the per-host daemon.
     * Same contract as scanSkillsDirectory; the skill's `path` is the remote
     * directory — scripts referenced by the skill run remotely via Bash anyway.
     */
    private async scanRemoteProjectSkills(hostId: string, workspacePath: string): Promise<FileSystemSkill[]> {
        const roots = [
            path.posix.join(workspacePath, '.claude', 'skills'),
            path.posix.join(workspacePath, '.agents', 'skills'),
            path.posix.join(workspacePath, '.alma', 'skills'),
        ];
        const byName = new Map<string, FileSystemSkill>();
        // Later roots win, matching getProjectSkillsReadPaths' priority order.
        for (const root of roots) {
            for (const skill of await this.scanRemoteSkillsDirectory(hostId, root)) {
                byName.set(skill.name.toLowerCase(), skill);
            }
        }
        return Array.from(byName.values());
    }

    private async scanRemoteSkillsDirectory(hostId: string, skillsRoot: string): Promise<FileSystemSkill[]> {
        const skills: FileSystemSkill[] = [];
        try {
            const { getRemoteDaemon } = await import('../remote/daemonManager');
            const daemon = getRemoteDaemon(hostId);
            let entries: Array<{ name: string; type: string }>;
            try {
                entries = await daemon.call<Array<{ name: string; type: string }>>('readdir', { path: skillsRoot });
            } catch {
                return skills; // no such skills directory on the host
            }
            for (const entry of entries) {
                if (entry.type !== 'directory' && entry.type !== 'symlink') continue;
                const skillDir = path.posix.join(skillsRoot, entry.name);
                try {
                    const file = await daemon.call<{ b64: string }>('readFile', { path: path.posix.join(skillDir, 'SKILL.md') });
                    const fullContent = Buffer.from(file.b64, 'base64').toString('utf8');
                    const parsed = this.parseSkillMd(fullContent);
                    if (!parsed) {
                        console.warn(`[Skills] Failed to parse remote skill: ${skillDir}`);
                        continue;
                    }
                    skills.push({
                        id: this.generateSkillId(skillDir),
                        name: parsed.metadata.name,
                        description: parsed.metadata.description,
                        license: parsed.metadata.license,
                        allowedTools: parsed.metadata['allowed-tools'],
                        alwaysInject: parsed.metadata['always-inject'],
                        metadata: parsed.metadata.metadata,
                        ...(isManualOnly(parsed.metadata) ? { manualOnly: true } : {}),
                        content: parsed.content,
                        fullContent,
                        path: skillDir,
                        source: 'project',
                    });
                } catch {
                    continue; // no SKILL.md in this entry
                }
            }
        } catch (error) {
            console.error(`[Skills] Error scanning remote project skills:`, error);
        }
        return skills;
    }

    /**
     * A folder under a skills root that has no SKILL.md of its own is a group
     * (e.g. ~/.agents/skills/pstack/<skill>/SKILL.md, as Codex reads them): its
     * subfolders are scanned too, down to this many levels below the root.
     * Hidden folders and node_modules are never groups, and a skill's own
     * subfolders are never scanned.
     */
    private static readonly SKILL_GROUP_DEPTH = 3;

    private async scanSkillsDirectory(dirPath: string, source: SkillSource, depth = 0): Promise<FileSystemSkill[]> {
        const skills: FileSystemSkill[] = [];

        try {
            await fsp.access(dirPath);
        } catch {
            return skills;
        }
        // A folder macOS holds back until somebody answers its question is left
        // out: reading it would never return, and no chat would (postmortem 691).
        if (depth === 0 && !(await folderAnswers(dirPath, SKILL_WAIT_MS))) return skills;

        try {
            const entries = await fsp.readdir(dirPath, { withFileTypes: true });

            for (const entry of entries) {
                const skillDir = path.join(dirPath, entry.name);

                // Check if entry is a directory or a symbolic link pointing to a directory
                let isDir = entry.isDirectory();
                if (!isDir && entry.isSymbolicLink()) {
                    try {
                        const stat = await fsp.stat(skillDir);
                        isDir = stat.isDirectory() && (await folderAnswers(skillDir, SKILL_WAIT_MS));
                    } catch {
                        // Broken symlink, skip it
                        continue;
                    }
                }
                if (!isDir) continue;
                // herdr/send-skill.ts: written for the agents in herdr panes; Alma's own is send-file.
                if (entry.name === 'alma-send-file' || entry.name === 'alma-swarm' || entry.name === 'alma-computer-use') continue; // Alma's own: computer-use
                const skillMdPath = path.join(skillDir, 'SKILL.md');

                try {
                    await fsp.access(skillMdPath);
                } catch {
                    if (depth < SkillsManager.SKILL_GROUP_DEPTH && !entry.name.startsWith('.') && entry.name !== 'node_modules') {
                        skills.push(...(await this.scanSkillsDirectory(skillDir, source, depth + 1)));
                    }
                    continue;
                }

                try {
                    if (!(await fileAnswers(skillMdPath, SKILL_WAIT_MS))) continue;
                    const fullContent = await fsp.readFile(skillMdPath, 'utf-8');
                    const parsed = this.parseSkillMd(fullContent);

                    if (!parsed) {
                        console.warn(`[Skills] Failed to parse skill: ${skillDir}`);
                        continue;
                    }

                    // A router skill (Magpie's magpie-skills) lists the user's
                    // skills, kept in its .skills folder: they are listed under
                    // their own names in its place (Discord: Blues).
                    const routed = await this.scanSkillsDirectory(path.join(skillDir, '.skills'), source, SkillsManager.SKILL_GROUP_DEPTH);
                    if (routed.length > 0) {
                        skills.push(...routed);
                        continue;
                    }

                    const skill: FileSystemSkill = {
                        id: this.generateSkillId(skillDir),
                        name: parsed.metadata.name,
                        description: parsed.metadata.description,
                        license: parsed.metadata.license,
                        allowedTools: parsed.metadata['allowed-tools'],
                        alwaysInject: parsed.metadata['always-inject'],
                        metadata: parsed.metadata.metadata,
                        ...(isManualOnly(parsed.metadata) ? { manualOnly: true } : {}),
                        content: parsed.content,
                        fullContent,
                        path: skillDir,
                        source,
                    };

                    skills.push(skill);
                } catch (error) {
                    console.error(`[Skills] Error reading skill ${skillDir}:`, error);
                }
            }
        } catch (error) {
            console.error(`[Skills] Error scanning directory ${dirPath}:`, error);
        }

        return skills;
    }

    /**
     * Scan Claude Code marketplace plugins for skills
     */
    private async scanMarketplacePlugins(): Promise<FileSystemSkill[]> {
        const skills: FileSystemSkill[] = [];
        const installedPluginsPath = path.join(this.claudePluginsPath, 'installed_plugins.json');

        try {
            await fsp.access(installedPluginsPath);
        } catch {
            console.log('[Skills] No installed_plugins.json found');
            return skills;
        }

        try {
            const content = await fsp.readFile(installedPluginsPath, 'utf-8');
            const installedPlugins: InstalledPluginsJson = JSON.parse(content);

            // Iterate over all installed plugins
            for (const [pluginKey, installations] of Object.entries(installedPlugins.plugins || {})) {
                for (const installation of installations) {
                    const skillsDir = path.join(installation.installPath, 'skills');

                    try {
                        await fsp.access(skillsDir);
                    } catch {
                        continue;
                    }

                    // Scan the skills directory within this plugin
                    const pluginSkills = await this.scanSkillsDirectory(skillsDir, 'marketplace');
                    console.log(`[Skills] Found ${pluginSkills.length} skills in marketplace plugin: ${pluginKey}`);
                    skills.push(...pluginSkills);
                }
            }
        } catch (error) {
            console.error('[Skills] Error scanning marketplace plugins:', error);
        }

        return skills;
    }

    /**
     * Load all skills from filesystem and merge with DB state
     */
    /**
     * Invalidate the skills cache so the next loadSkills() call will re-scan from disk.
     */
    invalidateCache(): void {
        this.lastLoadTime = 0;
    }

    async loadSkills(workspacePath?: string): Promise<Skill[]> {
        const disabled = new Set(this.getDisabledFolders());
        const disabledKey = [...disabled].sort().join(',');
        // Return cached skills if still valid (same workspace and folders, within TTL)
        if (
            this.skills.size > 0 &&
            Date.now() - this.lastLoadTime < SkillsManager.CACHE_TTL_MS &&
            workspacePath === this.lastWorkspacePath &&
            disabledKey === this.lastDisabledFolders
        ) {
            return Array.from(this.skills.values());
        }

        console.log('[Skills] Loading skills...', workspacePath ? `workspace: ${workspacePath}` : '(no workspace)');

        // Scan bundled skills directly from their source directory (read-only, always up to date)
        const bundledSkills = await this.scanBundledSkills();
        console.log(`[Skills] Found ${bundledSkills.length} bundled skills`);

        // Migration: remove old bundled skill copies from personal directory.
        // Previously bundled skills were copied into ~/.config/alma/skills/, which mixed
        // them with user skills and prevented bundled updates from taking effect.
        await this.cleanupLegacyBundledSkills(bundledSkills);

        // Scan personal skills
        const personalSkills = await this.scanSkillsDirectory(this.personalSkillsPath, 'personal');
        console.log(`[Skills] Found ${personalSkills.length} personal skills`);

        // Scan Claude Code skills
        const claudeCodeSkills = disabled.has('claudeCode') ? [] : await this.scanSkillsDirectory(this.claudeCodeSkillsPath, 'claude-code');
        console.log(`[Skills] Found ${claudeCodeSkills.length} Claude Code skills`);

        // Scan OpenAI Codex CLI skills (~/.codex/skills/)
        const codexSkills = disabled.has('codex') ? [] : await this.scanSkillsDirectory(this.codexSkillsPath, 'codex');
        console.log(`[Skills] Found ${codexSkills.length} Codex CLI skills`);

        // Scan agent skills (skills.sh ecosystem: ~/.agents/skills/)
        const agentSkills = disabled.has('agents') ? [] : await this.scanSkillsDirectory(this.agentSkillsPath, 'agents');
        // Agent Plugins in ~/.agents/plugins bring skills too (Discord: xsw).
        if (!disabled.has('agents')) {
            for (const dir of agentPluginSkillDirs(app.getPath('home'))) {
                agentSkills.push(...(await this.scanSkillsDirectory(dir, 'agents')));
            }
        }
        console.log(`[Skills] Found ${agentSkills.length} agent skills (skills.sh)`);

        // Scan marketplace plugins for skills
        const marketplaceSkills = disabled.has('claudePlugins') ? [] : await this.scanMarketplacePlugins();
        console.log(`[Skills] Found ${marketplaceSkills.length} marketplace skills`);

        // Scan project skills if workspace provided — <ws>/.claude/skills,
        // <ws>/.agents/skills and <ws>/.alma/skills (remote workspaces scan them on the host through
        // the daemon)
        let projectSkills: FileSystemSkill[] = [];
        if (workspacePath) {
            const { resolveHostIdForPath } = await import('../remote/remoteHostService');
            const remoteHostId = resolveHostIdForPath(workspacePath);
            if (remoteHostId) {
                projectSkills = await this.scanRemoteProjectSkills(remoteHostId, workspacePath);
            } else {
                const byName = new Map<string, FileSystemSkill>();
                // Later roots win: .alma/skills overrides .agents/skills overrides .claude/skills
                for (const projectPath of this.getProjectSkillsReadPaths(workspacePath)) {
                    for (const skill of await this.scanSkillsDirectory(projectPath, 'project')) {
                        byName.set(skill.name.toLowerCase(), skill);
                    }
                }
                projectSkills = Array.from(byName.values());
            }
            console.log(`[Skills] Found ${projectSkills.length} project skills`);
        }

        // Combine all filesystem skills (dedupe by name).
        // Bundled skills are authoritative against user-managed installs under
        // ~/.config/alma, ~/.claude (skills + plugins), and ~/.agents — these
        // sources cannot shadow a same-named bundled skill. Codex (~/.codex) and
        // project (<workspace>/.alma) skills can still override bundled.
        // Within the non-bundled tier the priority is:
        //   personal > claude-code > codex > agent > marketplace > project
        const bundledNames = new Set(bundledSkills.map(s => s.name.toLowerCase()));
        // Bundled skills no source may shadow. herdr installs its own `herdr`
        // skill into agent folders (~/.codex, projects…), written for an agent
        // inside a herdr pane: "requires HERDR_ENV=1, otherwise stop". Over
        // Alma's, the agent refused to drive herdr at all.
        const pinned = (name: string) => PINNED_BUNDLED_SKILLS.has(name) && bundledNames.has(name);
        const skillsByName = new Map<string, FileSystemSkill>();
        // Add in reverse priority order so higher priority overwrites
        for (const skill of projectSkills) {
            const key = skill.name.toLowerCase();
            if (pinned(key)) continue;
            skillsByName.set(key, skill);
        }
        for (const skill of marketplaceSkills) {
            const key = skill.name.toLowerCase();
            if (bundledNames.has(key)) continue;
            skillsByName.set(key, skill);
        }
        for (const skill of agentSkills) {
            const key = skill.name.toLowerCase();
            if (bundledNames.has(key)) continue;
            skillsByName.set(key, skill);
        }
        for (const skill of codexSkills) {
            const key = skill.name.toLowerCase();
            if (pinned(key)) continue;
            skillsByName.set(key, skill);
        }
        for (const skill of claudeCodeSkills) {
            const key = skill.name.toLowerCase();
            if (bundledNames.has(key)) continue;
            skillsByName.set(key, skill);
        }
        for (const skill of personalSkills) {
            const key = skill.name.toLowerCase();
            // The user's version of a built-in skill stands in for it.
            if (bundledNames.has(key) && (pinned(key) || !fs.existsSync(path.join(skill.path, OWN_COPY_FILE)))) continue;
            skillsByName.set(key, skill);
        }
        // Bundled skills fill any name not already taken by project/codex (the only
        // sources allowed to override bundled). Names from blocked sources were
        // already filtered out above, so bundled fills its slots here.
        for (const skill of bundledSkills) {
            const key = skill.name.toLowerCase();
            if (!skillsByName.has(key)) {
                skillsByName.set(key, skill);
            }
        }
        const allFsSkills = Array.from(skillsByName.values());

        // Get DB states if callback is available
        let dbStates: Map<string, SkillDBState> = new Map();
        if (this.getSkillStates) {
            try {
                const states = await this.getSkillStates();
                dbStates = new Map(states.map(s => [s.id, s]));
            } catch (error) {
                console.error('[Skills] Failed to get DB states:', error);
            }
        }

        // Merge filesystem skills with DB states
        const now = new Date().toISOString();
        const mergedSkills: Skill[] = allFsSkills.map((fsSkill, index) => {
            const dbState = fsSkill.source === 'bundled' ? newestBundledState(dbStates, fsSkill) : dbStates.get(fsSkill.id);
            return {
                ...fsSkill,
                enabled: dbState?.enabled ?? true,
                sortOrder: dbState?.sortOrder ?? index,
                updatedAt: dbState?.updatedAt ?? now,
            };
        });

        // Update internal cache
        this.skills.clear();
        for (const skill of mergedSkills) {
            this.skills.set(skill.id, skill);
        }

        // Update cache metadata
        this.lastLoadTime = Date.now();
        this.lastWorkspacePath = workspacePath;
        this.lastDisabledFolders = disabledKey;

        console.log(`[Skills] Loaded ${this.skills.size} total skills`);

        return mergedSkills;
    }

    /**
     * Refresh skills from filesystem
     */
    async refresh(workspacePath?: string): Promise<Skill[]> {
        this.invalidateCache();
        return this.loadSkills(workspacePath);
    }

    /**
     * Get all loaded skills (from last loadSkills call)
     */
    getAllSkills(): Skill[] {
        return Array.from(this.skills.values()).sort((a, b) => a.sortOrder - b.sortOrder);
    }

    /**
     * Get enabled skills only
     */
    getEnabledSkills(): Skill[] {
        return this.getAllSkills().filter(s => s.enabled && this.offered(s));
    }

    /**
     * Get enabled skills that have always-inject flag set
     */
    getAlwaysInjectSkills(): Skill[] {
        return this.getAllSkills().filter(s => s.enabled && s.alwaysInject && this.offered(s));
    }

    /** The enabled skills' ids: those offered, and those an offer gate holds back. */
    offerSplit(): { enabled: string[]; unoffered: string[] } {
        const out = { enabled: [] as string[], unoffered: [] as string[] };
        for (const s of this.getAllSkills()) if (s.enabled) (this.offered(s) ? out.enabled : out.unoffered).push(s.id);
        return out;
    }

    /**
     * offerSplit() for a Task subagent: the skills that hand work to other
     * agents (HANDOFF_SKILLS) go with the unoffered ones. The subagent was
     * handed its task already; offered herdr ("use whenever the user asks for
     * a coding task"), a coder subagent loads it first and hands the same task
     * off again (Discord: Okamitimo233). Mirrored in Go's task_template.go.
     */
    subagentSplit(): { enabled: string[]; unoffered: string[] } {
        const split = this.offerSplit();
        const enabled: string[] = [];
        for (const id of split.enabled) {
            const name = this.skills.get(id)?.name.toLowerCase().trim() ?? '';
            (HANDOFF_SKILLS.has(name) ? split.unoffered : enabled).push(id);
        }
        return { enabled, unoffered: split.unoffered };
    }

    /**
     * Offer the skill named `name` only while `offered()` is true. A skill
     * that drives something absent (herdr not installed) would otherwise be
     * picked and send the model to a tool that isn't there.
     */
    setOfferGate(name: string, offered: () => boolean): void {
        this.offerGates.set(name.toLowerCase().trim(), offered);
    }

    private offered(skill: Skill): boolean {
        if (skill.manualOnly) return false; // the user's to run (isManualOnly)
        const gate = this.offerGates.get(skill.name.toLowerCase());
        if (!gate) return true;
        try {
            return gate();
        } catch {
            return true;
        }
    }

    /**
     * Get a skill by ID
     */
    getSkillById(id: string): Skill | undefined {
        return this.skills.get(id);
    }

    /**
     * Get a skill by name
     */
    getSkillByName(name: string): Skill | undefined {
        const normalizedName = name.toLowerCase().trim();
        return Array.from(this.skills.values()).find(s => s.name.toLowerCase() === normalizedName);
    }

    /**
     * Whether the user turned the skill named `name` off in Settings → Skills.
     * False for a skill that isn't loaded (yet): nothing says it is off.
     */
    isTurnedOff(name: string): boolean {
        const skill = this.getSkillByName(name);
        return !!skill && !skill.enabled;
    }

    /**
     * Update skill enabled state
     */
    async updateSkillEnabled(id: string, enabled: boolean): Promise<Skill | null> {
        const skill = this.skills.get(id);
        if (!skill) return null;

        skill.enabled = enabled;
        skill.updatedAt = new Date().toISOString();
        this.invalidateCache();

        // Persist to DB if callback available
        if (this.saveSkillState) {
            await this.saveSkillState({
                id: skill.id,
                path: skill.path,
                enabled: skill.enabled,
                sortOrder: skill.sortOrder,
                updatedAt: skill.updatedAt,
            });
        }

        return skill;
    }

    /**
     * Update skill sort order
     */
    async updateSkillSortOrder(id: string, sortOrder: number): Promise<Skill | null> {
        const skill = this.skills.get(id);
        if (!skill) return null;

        skill.sortOrder = sortOrder;
        skill.updatedAt = new Date().toISOString();

        // Persist to DB if callback available
        if (this.saveSkillState) {
            await this.saveSkillState({
                id: skill.id,
                path: skill.path,
                enabled: skill.enabled,
                sortOrder: skill.sortOrder,
                updatedAt: skill.updatedAt,
            });
        }

        return skill;
    }

    /**
     * Build skills context for system prompt injection
     * Only includes metadata - AI should call Skill tool to get full content.
     * `withPaths` adds each skill's SKILL.md absolute path, for agents that have
     * no Skill tool (ACP): without it they search the disk by name and can land
     * on an unrelated same-name skill (e.g. herdr's own ~/.agents/skills/herdr).
     */
    buildSkillsContext(skillIds?: string[], opts?: { withPaths?: boolean; namesOnly?: boolean; brief?: boolean }): string {
        let skillsToInclude: Skill[];

        if (skillIds && skillIds.length > 0) {
            // Include only specified skills
            skillsToInclude = skillIds.map(id => this.skills.get(id)).filter((s): s is Skill => s !== undefined && s.enabled && this.offered(s));
        } else {
            // Include all enabled skills
            skillsToInclude = this.getEnabledSkills();
        }

        if (skillsToInclude.length === 0) {
            return '';
        }

        // Names only (the skills auto selection did not pick): one line of
        // names, or with paths one line each — the descriptions are what the
        // router keeps out of the prompt.
        if (opts?.namesOnly) {
            if (opts.withPaths) return skillsToInclude.map(skill => `- "${skill.name}" (read: ${path.join(skill.path, 'SKILL.md')})`).join('\n');
            return skillsToInclude.map(skill => `"${skill.name}"`).join(', ');
        }

        // Build skills list with metadata only (brief: the description's
        // first line, at most 90 characters — the skills auto selection did
        // not pick, see turn-skills.ts otherSkillsText).
        const skillsList = skillsToInclude
            .map(skill => {
                const description = opts?.brief ? briefSkillDescription(skill.description) : skill.description;
                const line = description ? `- "${skill.name}": ${description}` : `- "${skill.name}"`;
                return opts?.withPaths ? `${line} (read: ${path.join(skill.path, 'SKILL.md')})` : line;
            })
            .join('\n');

        return skillsList;
    }

    /**
     * Build full skill content for AI context
     * Returns the markdown content of a skill
     */
    getSkillContent(skillId: string): string | null {
        const skill = this.skills.get(skillId);
        if (!skill) return null;

        // Always read fresh from disk
        const skillPath = path.join(skill.path, 'SKILL.md');
        if (!fs.existsSync(skillPath)) return null;

        const raw = fs.readFileSync(skillPath, 'utf-8');
        const fmMatch = raw.match(/^---\n[\s\S]*?\n---\n?([\s\S]*)$/);
        const content = fmMatch ? fmMatch[1].trim() : raw.trim();
        return `# ${skill.name}\n\n${content}`;
    }

    /**
     * Get skills for a specific thread based on thread's skill IDs
     */
    getSkillsForThread(skillIds: string[]): Skill[] {
        return skillIds.map(id => this.skills.get(id)).filter((s): s is Skill => s !== undefined && s.enabled && this.offered(s));
    }

    /**
     * Ensure the personal skills directory exists
     */
    ensurePersonalSkillsDir(): void {
        if (!fs.existsSync(this.personalSkillsPath)) {
            fs.mkdirSync(this.personalSkillsPath, { recursive: true });
            console.log(`[Skills] Created personal skills directory: ${this.personalSkillsPath}`);
        }
    }

    /**
     * Resolve the bundled skills directory path.
     * Bundled skills are read-only and always up to date with the app version.
     */
    private async resolveBundledSkillsDir(): Promise<string | null> {
        const bundledPaths = [
            // Production: extraResources path (electron-builder copies here)
            path.join(process.resourcesPath || '', 'bundled-skills'),
            // Dev: relative to __dirname (out/main/) → source
            path.join(__dirname, 'bundled'),
            path.join(__dirname, '..', 'skills', 'bundled'),
            path.join(__dirname, '..', '..', 'electron', 'skills', 'bundled'),
            path.join(app.getAppPath(), 'electron', 'skills', 'bundled'),
            path.join(app.getAppPath(), '..', 'electron', 'skills', 'bundled'),
        ];

        for (const p of bundledPaths) {
            try {
                await fsp.access(p);
                return p;
            } catch {
                // not found, try next
            }
        }
        return null;
    }

    /**
     * The folder an update of the skill in dir is written to: dir, or for a
     * built-in skill the user's copy of it, made now when there is none
     * (Discord: jujuxia — it was written into the app itself, and gone with the
     * next update). server-go/internal/skills/owncopy.go does the same.
     */
    async writableSkillDir(dir: string): Promise<{ dir: string; made: boolean }> {
        const bundledDir = await this.resolveBundledSkillsDir();
        const name = bundledDir ? path.relative(bundledDir, dir) : '';
        if (!name || name.startsWith('..') || path.isAbsolute(name)) return { dir, made: false };
        if (PINNED_BUNDLED_SKILLS.has(name.toLowerCase())) throw new Error(`The built-in skill ${name} can't be changed`);
        this.ensurePersonalSkillsDir();
        for (let i = 1; i < 100; i++) {
            const own = path.join(this.personalSkillsPath, i === 1 ? name : `${name}-${i}`);
            if (fs.existsSync(path.join(own, OWN_COPY_FILE))) return { dir: own, made: false };
            // A folder of that name without the mark is a skill of the user's own.
            if (fs.lstatSync(own, { throwIfNoEntry: false })) continue;
            try {
                fs.cpSync(dir, own, { recursive: true });
                fs.writeFileSync(path.join(own, OWN_COPY_FILE), `${name}\n`, 'utf-8');
            } catch (error) {
                fs.rmSync(own, { recursive: true, force: true });
                throw error;
            }
            return { dir: own, made: true };
        }
        throw new Error(`No folder for a copy of ${name}`);
    }

    /**
     * Scan bundled skills directly from their source directory.
     * These are read-only and always reflect the current app version. Bundled
     * skills are authoritative against same-named skills in ~/.config/alma,
     * ~/.claude (skills + plugins), and ~/.agents — those sources cannot
     * shadow a bundled skill, except the user's version of one (OWN_COPY_FILE).
     * Project (<workspace>/.alma) and Codex (~/.codex)
     * skills can still override.
     */
    private async scanBundledSkills(): Promise<FileSystemSkill[]> {
        const bundledDir = await this.resolveBundledSkillsDir();
        if (!bundledDir) {
            console.log('[Skills] No bundled skills directory found');
            return [];
        }
        return this.scanSkillsDirectory(bundledDir, 'bundled');
    }

    /** Marker file path for the one-time bundled skills migration. */
    private get bundledMigrationMarkerPath(): string {
        return path.join(this.personalSkillsPath, '.bundled-skills-migrated');
    }

    /**
     * ONE-TIME migration: remove old bundled skill copies from the personal directory.
     *
     * Safety guarantees:
     * - Runs at most ONCE. A marker file is written on completion; subsequent calls are no-ops.
     * - Only examines personal skills whose **directory name** exactly matches a known
     *   bundled skill's directory name (case-insensitive).
     * - Only deletes if the personal SKILL.md content is **byte-for-byte identical** to the
     *   bundled SKILL.md (after trimming whitespace), OR identical after stripping the legacy
     *   `always-inject:` line that old copies may contain.
     * - If the content differs in any other way, the skill is assumed to be user-customized
     *   and is left untouched.
     */
    private async cleanupLegacyBundledSkills(bundledSkills: FileSystemSkill[]): Promise<void> {
        // Check marker — never run twice
        try {
            await fsp.access(this.bundledMigrationMarkerPath);
            return; // Already migrated
        } catch {
            // Marker doesn't exist — proceed with migration
        }

        // Build a map of bundled directory-name → bundled SKILL.md path
        const bundledByDirName = new Map<string, string>();
        for (const skill of bundledSkills) {
            const dirName = path.basename(skill.path).toLowerCase();
            bundledByDirName.set(dirName, path.join(skill.path, 'SKILL.md'));
        }
        if (bundledByDirName.size === 0) {
            // No bundled skills found (path resolution issue?) — do NOT write marker,
            // so migration can retry next time when bundled dir is available.
            return;
        }

        let removed = 0;
        try {
            const entries = await fsp.readdir(this.personalSkillsPath, { withFileTypes: true });
            for (const entry of entries) {
                if (!entry.isDirectory()) continue;
                const dirName = entry.name.toLowerCase();

                // Only look at directories that exactly match a bundled skill name
                const bundledSkillMdPath = bundledByDirName.get(dirName);
                if (!bundledSkillMdPath) continue;

                const personalSkillMdPath = path.join(this.personalSkillsPath, entry.name, 'SKILL.md');
                try {
                    const [personalContent, bundledContent] = await Promise.all([
                        fsp.readFile(personalSkillMdPath, 'utf-8'),
                        fsp.readFile(bundledSkillMdPath, 'utf-8'),
                    ]);

                    const pTrimmed = personalContent.trim();
                    const bTrimmed = bundledContent.trim();

                    // Exact match → safe to remove
                    let isLegacyCopy = pTrimmed === bTrimmed;

                    // Also match if the only difference is a legacy `always-inject:` line
                    if (!isLegacyCopy) {
                        const stripAlwaysInject = (s: string) => s.replace(/^always-inject:.*\n?/m, '').trim();
                        isLegacyCopy = stripAlwaysInject(pTrimmed) === stripAlwaysInject(bTrimmed);
                    }

                    if (isLegacyCopy) {
                        const dirToRemove = path.join(this.personalSkillsPath, entry.name);
                        fs.rmSync(dirToRemove, { recursive: true, force: true });
                        removed++;
                        console.log(`[Skills] Removed legacy bundled skill copy: ${entry.name}`);
                    }
                } catch {
                    // Can't read one of the files — skip this skill, don't risk it
                }
            }
        } catch {
            // Personal dir doesn't exist — nothing to clean
        }

        // Write marker so this never runs again
        try {
            this.ensurePersonalSkillsDir();
            await fsp.writeFile(this.bundledMigrationMarkerPath, `Migration completed at ${new Date().toISOString()}\nRemoved ${removed} legacy copies.\n`);
        } catch (error) {
            console.error('[Skills] Failed to write migration marker:', error);
        }

        if (removed > 0) {
            console.log(`[Skills] One-time migration: cleaned up ${removed} legacy bundled skill copies`);
        } else {
            console.log('[Skills] One-time migration: no legacy copies to clean up');
        }
    }

    /**
     * Import a skill from a ZIP file or directory
     */
    async importSkill(sourcePath: string, destination: 'personal' | 'project', workspacePath?: string): Promise<Skill | null> {
        // Determine destination directory
        let destDir: string;
        if (destination === 'personal') {
            this.ensurePersonalSkillsDir();
            destDir = this.personalSkillsPath;
        } else if (destination === 'project' && workspacePath) {
            destDir = this.getProjectSkillsPath(workspacePath);
            if (!fs.existsSync(destDir)) {
                fs.mkdirSync(destDir, { recursive: true });
            }
        } else {
            console.error('[Skills] Invalid destination or missing workspace path');
            return null;
        }

        // Handle ZIP files - extract to temp directory first
        let tempDir: string | null = null;
        if (sourcePath.endsWith('.zip')) {
            tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'skill-import-'));
            try {
                const AdmZip = (await import('adm-zip')).default;
                const zip = new AdmZip(sourcePath);
                zip.extractAllTo(tempDir, true);
                console.log(`[Skills] Extracted ZIP to temp directory: ${tempDir}`);

                // Find SKILL.md - could be at root or inside a single subdirectory
                if (fs.existsSync(path.join(tempDir, 'SKILL.md'))) {
                    sourcePath = tempDir;
                } else {
                    // Check for a single subdirectory containing SKILL.md
                    const entries = fs.readdirSync(tempDir).filter(e => fs.statSync(path.join(tempDir!, e)).isDirectory());
                    const subDir = entries.length === 1 ? path.join(tempDir, entries[0]) : null;
                    if (subDir && fs.existsSync(path.join(subDir, 'SKILL.md'))) {
                        sourcePath = subDir;
                    } else {
                        console.error('[Skills] ZIP does not contain SKILL.md at root or in a single subdirectory');
                        fs.rmSync(tempDir, { recursive: true, force: true });
                        return null;
                    }
                }
            } catch (error) {
                console.error('[Skills] Failed to extract ZIP:', error);
                fs.rmSync(tempDir, { recursive: true, force: true });
                return null;
            }
        }

        try {
            // Verify source is a valid skill directory
            const sourceSkillMd = path.join(sourcePath, 'SKILL.md');
            if (!fs.existsSync(sourceSkillMd)) {
                console.error('[Skills] Source directory does not contain SKILL.md');
                return null;
            }

            // Get skill name from SKILL.md
            const content = fs.readFileSync(sourceSkillMd, 'utf-8');
            const parsed = this.parseSkillMd(content);
            if (!parsed) {
                console.error('[Skills] Failed to parse source SKILL.md');
                return null;
            }

            // Create destination directory
            const skillDirName = parsed.metadata.name.toLowerCase().replace(/\s+/g, '-');
            const skillDestPath = path.join(destDir, skillDirName);

            // Copy skill directory
            if (fs.existsSync(skillDestPath)) {
                console.error(`[Skills] Skill already exists at: ${skillDestPath}`);
                return null;
            }

            fs.cpSync(sourcePath, skillDestPath, { recursive: true });
            console.log(`[Skills] Imported skill to: ${skillDestPath}`);

            // Reload skills and return the new one
            await this.refresh(workspacePath);
            const newSkillId = this.generateSkillId(skillDestPath);
            return this.skills.get(newSkillId) || null;
        } finally {
            // Clean up temp directory from ZIP extraction
            if (tempDir) {
                try {
                    fs.rmSync(tempDir, { recursive: true, force: true });
                    console.log(`[Skills] Cleaned up temp directory: ${tempDir}`);
                } catch (cleanupError) {
                    console.error('[Skills] Failed to clean up temp directory:', cleanupError);
                }
            }
        }
    }

    /**
     * Delete a skill (only for personal skills)
     */
    async deleteSkill(id: string): Promise<boolean> {
        const skill = this.skills.get(id);
        if (!skill) {
            console.error(`[Skills] Skill not found: ${id}`);
            return false;
        }

        // Only allow deleting personal skills
        if (skill.source !== 'personal') {
            console.error('[Skills] Can only delete personal skills');
            return false;
        }

        try {
            // Remove from filesystem
            fs.rmSync(skill.path, { recursive: true, force: true });

            // Remove from cache
            this.skills.delete(id);
            this.invalidateCache();

            console.log(`[Skills] Deleted skill: ${skill.name}`);
            return true;
        } catch (error) {
            console.error(`[Skills] Failed to delete skill:`, error);
            return false;
        }
    }

    // Cache methods removed — skills always loaded fresh from disk

    // go-bridge(skills): the Go server serves /api/skills and writes the
    // skills table; these are its views into what only this process knows,
    // and how its writes reach this cache (read by generation and tools).
    /** Where the bundled skills live (null: none), after the one-time legacy cleanup. */
    async goSkillsEnv(): Promise<{ bundledDir: string | null }> {
        const bundledDir = await this.resolveBundledSkillsDir();
        await this.cleanupLegacyBundledSkills(bundledDir ? await this.scanSkillsDirectory(bundledDir, 'bundled') : []);
        return { bundledDir };
    }

    /** A remote workspace's project skills, scanned through the host's daemon. */
    goScanRemoteProjectSkills(hostId: string, workspacePath: string): Promise<FileSystemSkill[]> {
        return this.scanRemoteProjectSkills(hostId, workspacePath);
    }

    /** Mirror a Go write into the cache: a skill's new state, or a deleted skill. */
    applyGoWrite(write: { patch?: { id: string; enabled: boolean; sortOrder: number; updatedAt: string }; remove?: string }): void {
        const p = write.patch;
        const skill = p ? this.skills.get(p.id) : undefined;
        if (p && skill) {
            skill.enabled = p.enabled;
            skill.sortOrder = p.sortOrder;
            skill.updatedAt = p.updatedAt;
        }
        if (write.remove) this.skills.delete(write.remove);
    }
    // end go-bridge(skills)
}
// Singleton instance
export const skillsManager = new SkillsManager();

/**
 * A skill's description cut for <other_skills>: its first non-empty line,
 * whitespace collapsed, at most 90 characters (code points) with an ellipsis.
 * server-go/internal/skills/turn.go briefDescription is the twin.
 */
export function briefSkillDescription(description: unknown): string {
    if (typeof description !== 'string') return '';
    const line = description.split('\n').map(l => l.replace(/\s+/g, ' ').trim()).find(l => l !== '') ?? '';
    const chars = Array.from(line);
    return chars.length > 90 ? `${chars.slice(0, 89).join('').trimEnd()}…` : line;
}
