// Keep the settings read and write rules in sync with server-go/internal/gitprefs.
const MAX_NAME_BYTES = 100;
const MAX_INSTRUCTIONS = 4000;

function validName(s: string): boolean {
    if (!s || Buffer.byteLength(s) > MAX_NAME_BYTES || s === '@' || s.startsWith('-') || s.endsWith('.')) return false;
    if (s.includes('..') || s.includes('@{') || /[\p{Cc}\p{Cs} ~^:?*[\\]/u.test(s)) return false;
    return s.split('/').every(part => part && !part.startsWith('.') && !part.endsWith('.lock'));
}

function validPrefix(s: string): boolean {
    return !!s && validName(s + 'x');
}

function trimmed(value: unknown): string {
    return typeof value === 'string' ? value.trim() : '';
}

export function gitPrefs(settings: unknown) {
    const git = (settings as { git?: Record<string, unknown> } | null)?.git;
    const remote = trimmed(git?.defaultRemote);
    const base = trimmed(git?.defaultBaseBranch);
    const prefix = trimmed(git?.branchPrefix);
    return {
        defaultRemote: validName(remote) ? remote : '',
        defaultBaseBranch: base.toUpperCase() === 'HEAD' ? 'HEAD' : validName(base) ? base : '',
        branchPrefix: validPrefix(prefix) ? prefix : '',
        pushAfterCommit: git?.pushAfterCommit === true,
        commitInstructions: Array.from(trimmed(git?.commitInstructions)).slice(0, MAX_INSTRUCTIONS).join(''),
    };
}

export type GitPrefs = ReturnType<typeof gitPrefs>;

export function gitSettingsError(settings: unknown): string | undefined {
    const git = (settings as { git?: Record<string, unknown> } | null)?.git;
    if (git === undefined) return;
    if (!git || typeof git !== 'object' || Array.isArray(git)) return 'git must be an object';
    for (const [key, what, valid] of [
        ['defaultRemote', 'a remote name', validName],
        ['defaultBaseBranch', 'a branch name', validName],
        ['branchPrefix', 'the start of a branch name', validPrefix],
    ] as const) {
        if (key in git && typeof git[key] !== 'string') return `git.${key} must be a string`;
        const value = trimmed(git[key]);
        if (value && !valid(value)) return `git.${key} is not ${what} git accepts: ${git[key]}`;
    }
    if ('pushAfterCommit' in git && typeof git.pushAfterCommit !== 'boolean') return 'git.pushAfterCommit must be a boolean';
    if ('commitInstructions' in git && typeof git.commitInstructions !== 'string') return 'git.commitInstructions must be a string';
    if (Array.from(trimmed(git.commitInstructions)).length > MAX_INSTRUCTIONS) {
        return `git.commitInstructions is longer than ${MAX_INSTRUCTIONS} characters`;
    }
}
