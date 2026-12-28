/**
 * The instructions for "generate commit message" (Changes panel ✨ button).
 * The description's language is its own setting (Settings → Git → Commit
 * message language, `git.commitMessageLanguage`), not the app's language:
 * many people run a Chinese UI and keep English history, or the other way
 * round. Conventional Commits type/scope stay English keywords.
 */
export const COMMIT_MESSAGE_LANGUAGES: Record<string, string> = {
    en: 'English',
    zh: 'Simplified Chinese',
    'zh-TW': 'Traditional Chinese',
    ja: 'Japanese',
    ko: 'Korean',
};

/** The language commit messages are written in; English when unset or unknown. */
export function commitMessageLanguageName(language: unknown): string {
    if (typeof language !== 'string' || !language) return 'English';
    return COMMIT_MESSAGE_LANGUAGES[language] ?? 'English';
}

/** git.commitMessageLanguage from a stored settings JSON string. */
export function commitMessageLanguageFromSettingsJson(json: string | null | undefined): string | undefined {
    if (!json) return undefined;
    try {
        const v = (JSON.parse(json) as { git?: { commitMessageLanguage?: unknown } } | null)?.git?.commitMessageLanguage;
        return typeof v === 'string' && v ? v : undefined;
    } catch {
        return undefined;
    }
}

/**
 * Settings → Git → Powered by Alma badge (git.poweredByAlma, off by
 * default; Discord: 周一凡): a generated commit message ends with this
 * trailer, and the chat's prompt asks for the badge (turn-prompt.ts).
 */
export const POWERED_BY_TRAILER = 'Powered-by: Alma <https://alma.now>';

/** git.poweredByAlma from a stored settings JSON string; true only when set true. */
export function poweredByAlmaFromSettingsJson(json: string | null | undefined): boolean {
    if (!json) return false;
    try {
        return (JSON.parse(json) as { git?: { poweredByAlma?: unknown } } | null)?.git?.poweredByAlma === true;
    } catch {
        return false;
    }
}

/** message with the Powered-by trailer after a blank line, when on and not already there. */
export function withPoweredBy(message: string, on: boolean): string {
    if (!on || !message || message.includes(POWERED_BY_TRAILER)) return message;
    return `${message}\n\n${POWERED_BY_TRAILER}`;
}

export function buildCommitMessageInstructions(language: unknown, own = ''): string {
    const name = commitMessageLanguageName(language);
    const languageRule =
        name === 'English'
            ? '- Write the description in English'
            : `- Write the description in ${name}; keep the type and scope as the English keywords (e.g. "fix(auth): …" followed by ${name} text)`;
    const instructions = `You are a helpful assistant that generates concise git commit messages following the Conventional Commits specification.

Format: <type>(<optional scope>): <description>

Types: feat, fix, docs, style, refactor, perf, test, build, ci, chore, revert

Rules:
${languageRule}
- Use imperative mood ("add" not "added")
- Keep the first line under 72 characters
- Be specific but concise
- Do NOT include quotes around the message
- Do NOT include any explanation, just output the commit message directly
- If changes span multiple areas, focus on the most significant change`;
    if (!own) return instructions;
    return `${instructions}\n\nThe user's own instructions; where they disagree with the rules above, follow these, and still output only the commit message:\n${own}`;
}
