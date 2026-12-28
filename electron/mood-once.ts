/** Where mood-context.ts stops saying how Alma feels and starts saying what to do with it. */
const EMOTION_RULES_HEAD = '\n\nHOW TO USE (CRITICAL';

/**
 * How Alma feels right now, which every message says, and the rules about it,
 * which the conversation says once (turnContext.ts `once` blocks). The rules
 * are ~3,000 characters that stay the same for the whole conversation, and
 * every message of the user carried them again (#745).
 * Mirror: server-go/internal/turnprompt/moodonce.go.
 */
export function splitMood(emotion: string, fatigue: string, selfie: string): { state: string; once: string[] } {
    const once: string[] = [];
    const add = (tag: string, rules: string) => {
        const text = rules.trim();
        if (text) once.push(`<${tag}>\n${text}\n</${tag}>`);
    };
    // The last one: a mood's own words come before it and may say anything.
    const rules = emotion.lastIndexOf(EMOTION_RULES_HEAD);
    if (rules >= 0) {
        add('emotion_rules', emotion.slice(rules));
        emotion = emotion.slice(0, rules);
    }
    let level = fatigue.indexOf('/100)');
    if (level >= 0) {
        level += '/100)'.length;
        if (fatigue[level] === '.') level++;
        add('fatigue_rules', fatigue.slice(level));
        fatigue = fatigue.slice(0, level);
    }
    add('selfie_album', selfie);
    return { state: emotion + fatigue, once };
}
