import { describe, expect, it } from 'vitest';
import { naturalDateRange } from '../../shared/lib/references/dateRange';
import { crystalSubtitle, DEFAULT_DATE_QUERIES, defaultDateName, exclusiveNote, pickerLang } from './pickerLabels';

describe('@ picker labels follow the UI language (Discord: humorce)', () => {
    it('reads the language tag', () => {
        expect(pickerLang('en-US')).toBe('en');
        expect(pickerLang('zh_Hans')).toBe('zh');
        expect(pickerLang('ja')).toBe('ja');
        expect(pickerLang('ko-KR')).toBe('ko');
        expect(pickerLang('fr')).toBe('');
        expect(pickerLang(undefined)).toBe('');
    });

    it('names the default date rows in English but still resolves them', () => {
        expect(DEFAULT_DATE_QUERIES.map((_, i) => defaultDateName('en', i))).toEqual(['Today', 'This week', 'Next Monday']);
        expect(DEFAULT_DATE_QUERIES.map((_, i) => defaultDateName('', i))).toEqual(['今天', '本周', '下周一']);
        for (const q of DEFAULT_DATE_QUERIES) expect(naturalDateRange(q, new Date('2026-12-07T12:00:00Z'), 'UTC')).not.toBeNull();
        expect(exclusiveNote('en')).toBe(' (exclusive)');
        expect(exclusiveNote('zh')).toBe('（不含）');
    });

    it('words a crystal row in the UI language', () => {
        expect(crystalSubtitle('en', { stage: 'formal', type: 'concept', dormant: 1 })).toBe('Formal · Concept · Dormant');
        expect(crystalSubtitle('en', { stage: 'candidate', origin: 'seed' })).toBe('Seed');
        expect(crystalSubtitle('ja', { stage: 'candidate', origin: 'term', type: 'rule' })).toBe('晶核 · ルール');
        expect(crystalSubtitle('ko', { stage: 'formal', type: 'concept', dormant: 1 })).toBe('정식 · 개념 · 휴면');
        expect(crystalSubtitle('', { stage: 'formal', type: 'concept', dormant: 1 })).toBe('正式 · concept · 休眠');
    });
});
