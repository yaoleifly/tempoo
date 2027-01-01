import { describe, expect, it } from 'vitest';
import { buildElicitationResponseContent, parseAskUserQuestionElicitation } from './acp-ask-user-question';

// agy acp's ask_question, as `agy acp` 1.5.22 sends it (Discord: tovelo).
const agyRequest = {
    mode: 'form',
    message: 'The agent has 2 questions.',
    requestedSchema: {
        type: 'object',
        properties: {
            q1: {
                type: 'string',
                title: '距离计算结果需要什么精度？',
                oneOf: [
                    { const: '1', title: '(Recommended) 保留 2 位小数' },
                    { const: '2', title: '保留 4 位小数' },
                ],
            },
            q1_other: { type: 'string', title: 'Other', description: 'Optional free-form answer to: 距离计算结果需要什么精度？' },
            q2: {
                type: 'string',
                title: '结果希望使用哪种输出格式？',
                oneOf: [
                    { const: '1', title: '纯数字文本' },
                    { const: '2', title: 'JSON 格式' },
                ],
            },
            q2_other: { type: 'string', title: 'Other', description: 'Optional free-form answer to: 结果希望使用哪种输出格式？' },
        },
    },
};

// acp-extension-claude's AskUserQuestion.
const claudeRequest = {
    mode: 'form',
    message: 'Which database?',
    requestedSchema: {
        type: 'object',
        properties: {
            question_0: {
                type: 'string',
                title: 'Database',
                oneOf: [
                    { const: 'SQLite', title: 'SQLite — embedded, one file' },
                    { const: 'Postgres', title: 'Postgres' },
                ],
            },
            question_0_custom: { type: 'string', title: 'Other' },
        },
    },
};

describe('agy ask_question elicitation', () => {
    it('shows each question and its options by their titles', () => {
        const parsed = parseAskUserQuestionElicitation(agyRequest)!;
        expect(parsed.questions.map(q => q.question)).toEqual(['距离计算结果需要什么精度？', '结果希望使用哪种输出格式？']);
        expect(parsed.questions.map(q => q.header)).toEqual(['', '']);
        expect(parsed.questions[0].options.map(o => o.label)).toEqual(['(Recommended) 保留 2 位小数', '保留 4 位小数']);
        expect(parsed.customFieldKeys).toEqual(['q1_other', 'q2_other']);
    });

    it("answers with the option's const, and a typed answer in the _other field", () => {
        const parsed = parseAskUserQuestionElicitation(agyRequest)!;
        const content = buildElicitationResponseContent(parsed, [{ selected: [], custom: '精度要 6 位小数' }, { selected: ['JSON 格式'] }]);
        // A typed answer in q1 is not one of its consts: agy records "User Skipped".
        expect(content).toEqual({ q1_other: '精度要 6 位小数', q2: '2' });
    });
});

// agy-acp 0.5.2's ask_question: a form a question, the question as title and message.
const agyAcp = (message: string, prop: Record<string, unknown>, key = 'q0') => ({
    mode: 'form',
    message,
    requestedSchema: { type: 'object', properties: { [key]: prop }, required: [key] },
});

describe('agy-acp ask_question elicitation', () => {
    it('shows the question once, with its options', () => {
        const oneOf = ['Yes', 'No'].map(o => ({ const: o, title: o }));
        const one = parseAskUserQuestionElicitation(agyAcp('Ship it?', { type: 'string', title: 'Ship it?', oneOf }))!;
        expect(one.questions[0]).toMatchObject({ header: '', question: 'Ship it?', allowCustomAnswer: false, multiSelect: false });
        expect(buildElicitationResponseContent(one, [{ selected: ['No'] }])).toEqual({ q0: 'No' });
        const second = parseAskUserQuestionElicitation(
            agyAcp('[Question 2/2] Which parts?', { type: 'array', title: 'Which parts?', items: { anyOf: oneOf } }, 'q1'),
        )!;
        expect(second.questions[0]).toMatchObject({ header: '', question: '[Question 2/2] Which parts?', multiSelect: true });
        expect(buildElicitationResponseContent(second, [{ selected: ['Yes', 'No'] }])).toEqual({ q1: ['Yes', 'No'] });
    });

    it('takes a question without options as one to type an answer to', () => {
        const parsed = parseAskUserQuestionElicitation(agyAcp('What name?', { type: 'string', title: 'What name?' }))!;
        expect(parsed.questions).toEqual([{ header: '', question: 'What name?', multiSelect: false, allowCustomAnswer: true, options: [] }]);
        expect(buildElicitationResponseContent(parsed, [{ selected: [], custom: 'alma' }])).toEqual({ q0: 'alma' });
    });

    it('still leaves a form of plain fields alone', () => {
        expect(parseAskUserQuestionElicitation(agyAcp('Sign in', { type: 'string', title: 'Password' }, 'password'))).toBeNull();
    });
});

describe('Claude AskUserQuestion elicitation', () => {
    it('keeps the const as the label and the titled description', () => {
        const parsed = parseAskUserQuestionElicitation(claudeRequest)!;
        expect(parsed.questions[0]).toMatchObject({ header: 'Database', question: 'Which database?' });
        expect(parsed.questions[0].options).toEqual([{ label: 'SQLite', description: 'embedded, one file' }, { label: 'Postgres' }]);
        expect(buildElicitationResponseContent(parsed, [{ selected: ['SQLite'] }])).toEqual({ question_0: 'SQLite' });
        expect(buildElicitationResponseContent(parsed, [{ selected: [], custom: 'DuckDB' }])).toEqual({ question_0_custom: 'DuckDB' });
    });
});
