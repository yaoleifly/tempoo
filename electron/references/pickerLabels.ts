/**
 * The @ picker's words that are not the user's own — the default date rows
 * and a crystal's stage, type and dormancy — in the client's UI language
 * (`?lang=` on /api/refs/search). Without a language they stay as they
 * always were (Chinese date names, Chinese crystal stages, raw type keys),
 * which older clients and the Go mirror's contract tests expect.
 * An English UI showed 今天 / 本周 / 下周一 and 正式 / 休眠 (Discord: humorce).
 * Mirrored by server-go/internal/refs/picker_labels.go.
 */

export type PickerLang = 'en' | 'zh' | 'ja' | 'ko' | '';

export function pickerLang(tag: unknown): PickerLang {
    if (typeof tag !== 'string') return '';
    const l = tag.trim().toLowerCase().replace(/_/g, '-');
    if (l === 'en' || l.startsWith('en-')) return 'en';
    if (l === 'zh' || l.startsWith('zh-')) return 'zh';
    if (l === 'ja' || l.startsWith('ja-')) return 'ja';
    if (l === 'ko' || l.startsWith('ko-')) return 'ko';
    return '';
}

/** The default date rows: the query naturalDateRange reads, and the name shown. */
export const DEFAULT_DATE_QUERIES = ['今天', '本周', '下周一'] as const;

const DATE_NAMES: Record<Exclude<PickerLang, ''>, readonly [string, string, string]> = {
    en: ['Today', 'This week', 'Next Monday'],
    zh: ['今天', '本周', '下周一'],
    ja: ['今日', '今週', '来週の月曜日'],
    ko: ['오늘', '이번 주', '다음 주 월요일'],
};

export function defaultDateName(lang: PickerLang, i: number): string {
    return lang ? DATE_NAMES[lang][i] : DEFAULT_DATE_QUERIES[i];
}

/** The note after an end date, which the range does not include. */
export function exclusiveNote(lang: PickerLang): string {
    switch (lang) {
        case 'zh':
            return '（不含）';
        case 'ja':
            return '（含まず）';
        case 'ko':
            return ' (미포함)';
        default:
            return ' (exclusive)';
    }
}

const CRYSTAL: Record<Exclude<PickerLang, ''>, { formal: string; seed: string; nucleus: string; dormant: string; types: Record<string, string> }> = {
    en: {
        formal: 'Formal',
        seed: 'Seed',
        nucleus: 'Nucleus',
        dormant: 'Dormant',
        types: { entity: 'Entity/Event', concept: 'Concept', claim: 'Claim', process: 'Process', rule: 'Rule', project: 'Project' },
    },
    zh: {
        formal: '正式',
        seed: '晶种',
        nucleus: '晶核',
        dormant: '休眠',
        types: { entity: '实体／事件', concept: '概念', claim: '主张／论证', process: '流程', rule: '规则', project: '项目／成果' },
    },
    ja: {
        formal: '正式',
        seed: '晶種',
        nucleus: '晶核',
        dormant: '休眠',
        types: { entity: '実体／イベント', concept: '概念', claim: '主張', process: 'プロセス', rule: 'ルール', project: 'プロジェクト' },
    },
    ko: {
        formal: '정식',
        seed: '시드',
        nucleus: '핵',
        dormant: '휴면',
        types: { entity: '대상/사건', concept: '개념', claim: '주장', process: '절차', rule: '규칙', project: '프로젝트' },
    },
};

/** A crystal row's subtitle: stage, then type, then dormancy. */
export function crystalSubtitle(lang: PickerLang, c: { stage: string; origin?: string | null; type?: string | null; dormant?: unknown }): string {
    const stageKey = c.stage === 'formal' ? 'formal' : c.origin === 'seed' ? 'seed' : 'nucleus';
    if (!lang) {
        const stage = stageKey === 'formal' ? '正式' : stageKey === 'seed' ? '晶种' : '晶核';
        return `${stage}${c.type ? ` · ${c.type}` : ''}${c.dormant ? ' · 休眠' : ''}`;
    }
    const t = CRYSTAL[lang];
    const type = c.type ? (t.types[c.type] ?? c.type) : '';
    return `${t[stageKey]}${type ? ` · ${type}` : ''}${c.dormant ? ` · ${t.dormant}` : ''}`;
}
