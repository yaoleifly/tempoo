import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { acpAlmaEffortLevels, acpEffortCapabilities, sameAcpEffortLevels } from './acp-session-model';

/**
 * Codex's own model catalog: `model_catalog_json` from Codex's `config.toml`
 * (user `$CODEX_HOME/config.toml` and optional project `<cwd>/.codex/config.toml`,
 * honoring `[profiles.<name>]`), falling back to `$CODEX_HOME/models_cache.json`.
 * codex-acp shows its Fast switch ("fast-mode") only for the session's current
 * model, so a model the user has not run yet had no recorded Fast and /fast
 * refused it (Discord: Sloan). The catalog lists every model's speed tiers up front.
 */
function expandCodexHome(raw: string, home: string): string {
    if (raw === '~') return home;
    if (raw.startsWith('~/') || raw.startsWith('~\\')) return path.join(home, raw.slice(2));
    return raw;
}

function parseTomlKeyStrings(text: string): Map<string, Map<string, string>> {
    const tables = new Map<string, Map<string, string>>([['', new Map()]]);
    let table = '';
    for (const raw of text.split(/\r?\n/)) {
        const line = raw.trim();
        if (!line || line.startsWith('#')) continue;
        if (line.startsWith('[[')) {
            table = '\u0000';
            continue;
        }
        const th = /^\[\s*(.+?)\s*\]\s*(?:#.*)?$/.exec(line);
        if (th && !th[1].startsWith('[')) {
            const parts = th[1]
                .split('.')
                .map(s => s.trim().replace(/^["']|["']$/g, ''));
            table = parts.join('.');
            if (!tables.has(table)) tables.set(table, new Map());
            continue;
        }
        if (line.startsWith('[')) {
            table = '\u0000';
            continue;
        }
        if (table === '\u0000') continue;
        const kv = /^([A-Za-z0-9_-]+)\s*=\s*(?:"((?:[^"\\]|\\.)*)"|'([^']*)')\s*(?:#.*)?$/.exec(line);
        if (!kv) continue;
        const val = kv[2] !== undefined ? kv[2].replace(/\\(.)/g, '$1') : (kv[3] ?? '');
        tables.get(table)!.set(kv[1], val);
    }
    return tables;
}

function codexHomeDir(env: NodeJS.ProcessEnv | { CODEX_HOME?: string }, home: string): string {
    const raw = env.CODEX_HOME?.trim();
    return raw ? expandCodexHome(raw, home) : path.join(home, '.codex');
}

/**
 * Candidate catalog files in precedence order: configured `model_catalog_json`
 * (from user and optional project `config.toml`, honoring active `profile`),
 * followed by `$CODEX_HOME/models_cache.json`.
 */
export function codexCatalogCandidates(
    env: NodeJS.ProcessEnv | { CODEX_HOME?: string } = process.env,
    home: string = os.homedir(),
    cwd?: string | null
): string[] {
    const cHome = codexHomeDir(env, home);
    const fallback = path.join(cHome, 'models_cache.json');
    const files = [path.join(cHome, 'config.toml')];
    if (cwd) files.push(path.join(cwd, '.codex', 'config.toml'));
    const merged = new Map<string, Map<string, { value: string; baseDir: string }>>();
    for (const f of files) {
        let text: string;
        try {
            text = fs.readFileSync(f, 'utf8');
        } catch {
            continue;
        }
        const baseDir = path.dirname(f);
        for (const [table, kv] of parseTomlKeyStrings(text)) {
            const into = merged.get(table) ?? new Map<string, { value: string; baseDir: string }>();
            for (const [k, v] of kv) into.set(k, { value: v, baseDir });
            merged.set(table, into);
        }
    }
    const top = merged.get('');
    const profile = top?.get('profile')?.value.trim();
    const prof = profile ? merged.get(`profiles.${profile}`) : undefined;
    const entry = prof?.get('model_catalog_json') ?? top?.get('model_catalog_json');
    const raw = entry?.value.trim();
    if (raw) {
        const expanded = expandCodexHome(raw, home);
        const custom = path.isAbsolute(expanded) ? expanded : path.resolve(entry!.baseDir, expanded);
        if (custom !== fallback) return [custom, fallback];
    }
    return [fallback];
}

export function codexCatalogPath(
    env: NodeJS.ProcessEnv | { CODEX_HOME?: string } = process.env,
    home: string = os.homedir(),
    cwd?: string | null
): string {
    const candidates = codexCatalogCandidates(env, home, cwd);
    if (candidates.length > 1) {
        if (fs.existsSync(candidates[0])) return candidates[0];
        if (fs.existsSync(candidates[1])) return candidates[1];
    }
    return candidates[0];
}

/**
 * What the catalog says of each model: which have a fast speed tier, and the
 * thinking-depth values each takes (`supported_reasoning_levels`). codex-acp
 * shows its thinking-depth option for the session's current model only, so
 * any other model had no Reasoning picker until it had run a turn (X: @wzseng).
 */
export interface CodexCatalog {
    fast: Set<string>;
    /** Ultrafast above Fast */
    ultra: Set<string>;
    effort: Map<string, string[]>;
}

/** The catalog, empty when there is no readable one. */
export function readCodexCatalog(file?: string): CodexCatalog {
    const out: CodexCatalog = { fast: new Set(), ultra: new Set(), effort: new Map() };
    const candidates = file !== undefined ? [file] : codexCatalogCandidates();
    let data: unknown;
    let parsed = false;
    for (const f of candidates) {
        try {
            data = JSON.parse(fs.readFileSync(f, 'utf8'));
            parsed = true;
            break;
        } catch {
            /* try next candidate */
        }
    }
    if (!parsed) return out;
    const models = (data as { models?: unknown })?.models;
    if (!Array.isArray(models)) return out;
    for (const m of models) {
        if (!m || typeof m !== 'object') continue;
        const o = m as { slug?: unknown; additional_speed_tiers?: unknown; service_tiers?: unknown; supported_reasoning_levels?: unknown };
        if (typeof o.slug !== 'string' || !o.slug) continue;
        const speed = Array.isArray(o.additional_speed_tiers) && o.additional_speed_tiers.includes('fast');
        const tiers =
            Array.isArray(o.service_tiers) &&
            o.service_tiers.some(t => t && typeof t === 'object' && (t as { id?: unknown }).id === 'priority');
        if (speed || tiers) {
            out.fast.add(o.slug);
            const ultra =
                (Array.isArray(o.additional_speed_tiers) && o.additional_speed_tiers.includes('ultrafast')) ||
                (Array.isArray(o.service_tiers) &&
                    o.service_tiers.some(t => t && typeof t === 'object' && (t as { id?: unknown }).id === 'ultrafast'));
            if (ultra) out.ultra.add(o.slug);
        }
        if (Array.isArray(o.supported_reasoning_levels)) {
            const values = o.supported_reasoning_levels
                .map(l => (typeof l === 'string' ? l : l && typeof l === 'object' ? (l as { effort?: unknown }).effort : undefined))
                .filter((v): v is string => typeof v === 'string' && v.length > 0);
            if (values.length > 0) out.effort.set(o.slug, values);
        }
    }
    return out;
}

/** The slugs the catalog gives a fast speed tier; empty when there is no readable catalog. */
export function codexFastModelIds(file: string = codexCatalogPath()): Set<string> {
    return readCodexCatalog(file).fast;
}

/** Whether an ACP provider row runs Codex's adapter (the built-in preset or a command naming it). */
export function isCodexAcpCommand(acpCommand: string | null | undefined, acpArgs?: readonly string[] | null): boolean {
    if (!acpCommand) return false;
    if (acpCommand === 'codex-acp') return true;
    return [acpCommand, ...(acpArgs ?? [])].some(a => typeof a === 'string' && /codex-acp/i.test(a));
}

type StoredModel = { id?: unknown; capabilities?: Record<string, unknown> | null };

/**
 * Mark Fast and the thinking-depth levels the catalog gives a model, where
 * nothing is known yet: a model that has run a turn carries acpEffortLevels,
 * and what the live session showed then stays the truth. Returns null when
 * nothing changed.
 */
export function withCodexCatalog<T extends StoredModel>(models: readonly T[], catalog: CodexCatalog): T[] | null {
    if (catalog.fast.size === 0 && catalog.effort.size === 0) return null;
    let changed = false;
    const next = models.map(m => {
        if (!m || typeof m.id !== 'string') return m;
        let caps = m.capabilities ?? {};
        if (caps.acpEffortLevels) {
            // A model that ran before Alma knew Ultrafast has no word on it yet: the
            // catalog's stands until its next session answers.
            if (catalog.ultra.has(m.id) && caps.acpFastMode && caps.acpUltrafast === undefined) {
                changed = true;
                caps = { ...caps, acpUltrafast: true };
                m = { ...m, capabilities: caps };
            }
            // Re-derive reasoningLevels when an already-recorded raw list holds a newly supported level (e.g. persistent).
            if (catalog.effort.size > 0 && Array.isArray(caps.acpEffortLevels) && Array.isArray(caps.reasoningLevels)) {
                const rawLevels = caps.acpEffortLevels.filter((v): v is string => typeof v === 'string');
                const recomputed = acpAlmaEffortLevels(rawLevels);
                if (recomputed.length > 0 && !sameAcpEffortLevels(caps.reasoningLevels as readonly string[], recomputed)) {
                    changed = true;
                    return { ...m, capabilities: { ...caps, reasoning: true, reasoningLevels: recomputed } };
                }
            }
            return m;
        }
        const add: Record<string, unknown> = {};
        if (catalog.fast.has(m.id) && !caps.acpFastMode) add.acpFastMode = true;
        if (catalog.ultra.has(m.id) && caps.acpUltrafast === undefined) add.acpUltrafast = true;
        const values = catalog.effort.get(m.id);
        if (values) Object.assign(add, acpEffortCapabilities(values));
        if (Object.keys(add).length === 0) return m;
        changed = true;
        return { ...m, capabilities: { ...caps, ...add } };
    });
    return changed ? next : null;
}

/** Fast only (see withCodexCatalog). */
export function withCodexCatalogFast<T extends StoredModel>(models: readonly T[], fastIds: ReadonlySet<string>): T[] | null {
    return withCodexCatalog(models, { fast: new Set(fastIds), ultra: new Set(), effort: new Map() });
}
