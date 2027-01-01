/**
 * AskUserQuestion bridge for the ACP provider.
 *
 * Claude's `AskUserQuestion` tool (and Codex's `requestUserInput`) is not a plain
 * tool call over ACP — the agent (`acp-extension-claude`) surfaces it as an ACP
 * *form elicitation* (`elicitation/create`, mode `form`) once the client advertises
 * `clientCapabilities.elicitation.form`. Older agents / Codex instead attach the
 * questions to a `session/request_permission` under `_meta`.
 *
 * This module parses either shape into a single, UI-friendly structure
 * (`AskUserQuestionParsed`) and folds the collected answers back into the wire
 * response the agent expects. It is a faithful port of Lody's
 * `@lody/shared/src/acp/ask-user-question.ts`, adapted to Alma's loosely-typed
 * elicitation surface — Alma's bundled `@agentclientprotocol/sdk` (0.14.1) predates
 * elicitation, so we work off raw JSON-RPC params rather than SDK types.
 *
 * @see acp-extension-claude/dist/elicitation.js — the authoritative wire contract.
 */

export type AskUserQuestionSource = 'claude' | 'codex';

export interface AskUserQuestionOption {
    label: string;
    description?: string;
    preview?: string;
}

export interface AskUserQuestionItem {
    /** Short label shown as a chip/tag (schema `title`). */
    header: string;
    /** The full question prompt. */
    question: string;
    multiSelect: boolean;
    /** Whether the user may type a free-text answer instead of picking an option. */
    allowCustomAnswer: boolean;
    /** For codex `isSecret` questions the input is masked. */
    isSecret?: boolean;
    options: AskUserQuestionOption[];
}

/** Per-question answer collected from the UI, index-aligned with `questions`. */
export interface AskUserQuestionAnswer {
    /** Selected option labels (single-select uses the first entry). */
    selected: string[];
    /** Free-text custom answer; wins over `selected` when non-empty. */
    custom?: string;
}

/**
 * A parsed AskUserQuestion request, plus the private bookkeeping needed to fold
 * answers back into the originating wire shape.
 */
export interface AskUserQuestionParsed {
    source: AskUserQuestionSource;
    questions: AskUserQuestionItem[];
    /** Discriminates how {@link buildAskUserQuestionResponse} encodes the answers. */
    kind: 'elicitation' | 'permission';
    /** Elicitation: schema field key for each question's enum field (`question_<n>`). */
    fieldKeys: string[];
    /** Elicitation: sibling free-text field key (`question_<n>_custom`), or null. */
    customFieldKeys: (string | null)[];
    /** Permission (codex/old-claude): answer-map key for each question. */
    answerKeys: string[];
    /**
     * Elicitation: per question, the wire value (`const`) of each option whose
     * shown label is its `title` (MCP's oneOf shape: agy sends `{const: "1",
     * title: "Keep 2 decimals"}`). Options absent here are sent as labelled.
     */
    optionValues?: Record<string, string>[];
}

const isRecord = (value: unknown): value is Record<string, unknown> => typeof value === 'object' && value !== null && !Array.isArray(value);

const getBooleanField = (value: Record<string, unknown>, camelCaseKey: string, snakeCaseKey: string): boolean =>
    value[camelCaseKey] === true || value[snakeCaseKey] === true;

// ============================================================================
// Elicitation form parsing (Claude, acp-extension-claude >= 0.44)
// ============================================================================

/**
 * `_meta` key under which a bridged enum option carries its structured
 * `description`/`preview`, mirroring the agent's `askUserQuestionOptionMeta`.
 */
const OPTION_META_KEY = '_claude/askUserQuestionOption';

type EnumOptionLike = { const: string; title?: string; _meta?: Record<string, unknown> };

const isEnumOption = (value: unknown): value is EnumOptionLike => isRecord(value) && typeof value.const === 'string';

/**
 * The `{ const, title }` enum options for a form property, drawn from a
 * single-select `oneOf`/`enum` or a multi-select `items.anyOf`/`items.enum`.
 * Returns `null` when the property carries no enum (a free-text field, not a question).
 */
const getEnumOptionSource = (prop: Record<string, unknown>): unknown[] | null => {
    if (Array.isArray(prop.oneOf)) return prop.oneOf;
    if (Array.isArray(prop.enum)) return prop.enum;
    const items = prop.items;
    if (isRecord(items)) {
        if (Array.isArray(items.anyOf)) return items.anyOf;
        if (Array.isArray(items.enum)) return items.enum;
    }
    return null;
};

const isQuestionProperty = (prop: unknown): prop is Record<string, unknown> => isRecord(prop) && getEnumOptionSource(prop) !== null;

const isFreeTextProperty = (prop: unknown): boolean => isRecord(prop) && prop.type === 'string' && !Array.isArray(prop.oneOf) && !Array.isArray(prop.enum);

const isMultiSelectProperty = (prop: Record<string, unknown>): boolean => prop.type === 'array' || isRecord(prop.items);

function parseOptionMetaDetail(meta: unknown): { description?: string; preview?: string } {
    if (!isRecord(meta)) return {};
    const detail = meta[OPTION_META_KEY];
    if (!isRecord(detail)) return {};
    return {
        description: typeof detail.description === 'string' ? detail.description : undefined,
        preview: typeof detail.preview === 'string' ? detail.preview : undefined,
    };
}

function parseElicitationOptions(source: unknown[]): { options: AskUserQuestionOption[]; values: Record<string, string> } {
    const options: AskUserQuestionOption[] = [];
    const values: Record<string, string> = {};
    for (const entry of source) {
        if (typeof entry === 'string') {
            options.push({ label: entry });
            continue;
        }
        if (!isEnumOption(entry)) continue;
        const value = entry.const;
        const title = typeof entry.title === 'string' ? entry.title : '';
        const metaDetail = parseOptionMetaDetail(entry._meta);
        // Claude encodes an option's description as `${label} — ${description}` in
        // the enum title (bare label when there is no description); prefer its
        // structured `_meta` fields. Any other title is the option's display name,
        // as in MCP's oneOf, and the agent wants the `const` back: agy's are
        // "1", "2", … and anything else reads to it as "User Skipped" (Discord: tovelo).
        const separator = `${value} — `;
        let label = value;
        let description = metaDetail.description;
        if (title && title !== value) {
            if (title.startsWith(separator)) description ??= title.slice(separator.length);
            else if (metaDetail.description !== undefined) description ??= title;
            else if (!(title in values) && !options.some(o => o.label === title)) {
                label = title;
                values[title] = value;
            }
        }
        options.push({
            label,
            ...(description ? { description } : {}),
            ...(metaDetail.preview ? { preview: metaDetail.preview } : {}),
        });
    }
    return { options, values };
}

/**
 * agy-acp's question without options: a plain text field under a question's own
 * key (q0, q1, …), not the "other" beside one.
 */
const AGY_FREE_QUESTION = /^q\d+$/;

/** The free-text sibling of question field `key`: Claude's `_custom`, agy's `_other`. */
function customSiblingKey(key: string, freeTextKeys: Set<string>): string | null {
    for (const suffix of ['_custom', '_other']) {
        if (freeTextKeys.has(`${key}${suffix}`)) return `${key}${suffix}`;
    }
    return null;
}

/**
 * Parse an ACP form elicitation produced by Claude's AskUserQuestion tool. Returns
 * `null` for elicitations that are not AskUserQuestion-shaped (url mode, or a form
 * with neither a choice nor one of agy-acp's own text questions) so callers can
 * decline them.
 */
export function parseAskUserQuestionElicitation(request: unknown): AskUserQuestionParsed | null {
    if (!isRecord(request) || request.mode !== 'form') return null;

    const schema = request.requestedSchema;
    if (!isRecord(schema) || !isRecord(schema.properties)) return null;

    const entries = Object.entries(schema.properties);
    const isQuestion = ([key, prop]: [string, unknown]) => isQuestionProperty(prop) || (AGY_FREE_QUESTION.test(key) && isFreeTextProperty(prop));
    const questionEntries = entries.filter(isQuestion);
    if (questionEntries.length === 0) return null;

    const freeTextKeys = new Set(entries.filter(entry => !isQuestion(entry) && isFreeTextProperty(entry[1])).map(([key]) => key));
    const single = questionEntries.length === 1;
    const message = typeof request.message === 'string' ? request.message : '';

    const questions: AskUserQuestionItem[] = [];
    const fieldKeys: string[] = [];
    const customFieldKeys: (string | null)[] = [];
    const optionValues: Record<string, string>[] = [];

    for (const [key, prop] of questionEntries) {
        if (!isRecord(prop)) continue;
        const source = getEnumOptionSource(prop) ?? [];
        const title = typeof prop.title === 'string' ? prop.title : '';
        const description = typeof prop.description === 'string' ? prop.description : '';
        // Claude emits a sibling `${key}_custom` free-text field per question, agy `${key}_other`.
        const customKey = customSiblingKey(key, freeTextKeys);
        // agy titles each field with the whole question and puts only "The agent
        // has 2 questions." on the request; Claude titles it with a short header chip.
        const titleIsQuestion = customKey?.endsWith('_other') === true && !description;
        const chip = titleIsQuestion ? '' : title;
        // A single-question form carries the prompt on the request `message`;
        // multi-question forms carry each prompt in the field `description`.
        const question = titleIsQuestion ? title : single ? message || description || title : description || message || title;
        // agy-acp has the question both as the title and as the message
        // ("[Question 1/2] …" when there are several).
        const header = question === chip || question.endsWith(`] ${chip}`) ? '' : chip;
        const { options, values } = parseElicitationOptions(source);

        questions.push({
            header,
            question,
            multiSelect: isMultiSelectProperty(prop),
            allowCustomAnswer: customKey !== null || freeTextKeys.size > 0 || options.length === 0,
            options,
        });
        fieldKeys.push(key);
        customFieldKeys.push(customKey);
        optionValues.push(values);
    }

    if (questions.length === 0) return null;

    return {
        source: 'claude',
        kind: 'elicitation',
        questions,
        fieldKeys,
        customFieldKeys,
        answerKeys: fieldKeys.slice(),
        optionValues,
    };
}

// ============================================================================
// Permission `_meta` parsing (old Claude + Codex requestUserInput)
// ============================================================================

const getClaudeCodeMeta = (meta: unknown): Record<string, unknown> | null => {
    if (!isRecord(meta)) return null;
    const claudeCode = meta.claudeCode;
    return isRecord(claudeCode) ? claudeCode : null;
};

const getCodexMeta = (meta: unknown): Record<string, unknown> | null => {
    if (!isRecord(meta)) return null;
    const codex = meta.codex;
    return isRecord(codex) ? codex : null;
};

const isUniqueNonEmpty = (
    questions: readonly { id?: string; question: string; header: string }[],
    value: string,
    getValue: (q: { id?: string; question: string; header: string }) => string
): boolean => value.trim().length > 0 && questions.filter(q => getValue(q) === value).length === 1;

/** Stable answer-map key for a permission-shaped question (id → question → header → index). */
function answerKeyFor(raw: { id?: string; question: string; header: string }[], index: number): string {
    const q = raw[index];
    if (!q) return String(index);
    if (q.id && isUniqueNonEmpty(raw, q.id, item => item.id ?? '')) return q.id;
    if (isUniqueNonEmpty(raw, q.question, item => item.question)) return q.question;
    if (isUniqueNonEmpty(raw, q.header, item => item.header)) return q.header;
    return String(index);
}

function parseClaudePermissionMeta(claudeCode: Record<string, unknown>): AskUserQuestionParsed | null {
    const raw = claudeCode.askUserQuestion;
    if (!isRecord(raw)) return null;
    const rawQuestions = raw.questions;
    if (!Array.isArray(rawQuestions) || rawQuestions.length === 0) return null;

    const collected: { id?: string; question: string; header: string; multiSelect: boolean; options: AskUserQuestionOption[] }[] = [];
    for (const rq of rawQuestions) {
        if (!isRecord(rq)) return null;
        if (typeof rq.question !== 'string' || typeof rq.header !== 'string' || !Array.isArray(rq.options)) return null;
        const options: AskUserQuestionOption[] = [];
        for (const ro of rq.options) {
            if (!isRecord(ro) || typeof ro.label !== 'string') return null;
            options.push({
                label: ro.label,
                ...(typeof ro.description === 'string' ? { description: ro.description } : {}),
                ...(typeof ro.preview === 'string' ? { preview: ro.preview } : {}),
            });
        }
        collected.push({ question: rq.question, header: rq.header, multiSelect: rq.multiSelect === true, options });
    }

    const allowCustomAnswer = raw.allowCustomAnswer === true;
    return {
        source: 'claude',
        kind: 'permission',
        questions: collected.map(q => ({ ...q, allowCustomAnswer })),
        fieldKeys: [],
        customFieldKeys: collected.map(() => null),
        answerKeys: collected.map((_, i) => answerKeyFor(collected, i)),
    };
}

function parseCodexPermissionMeta(codex: Record<string, unknown>): AskUserQuestionParsed | null {
    const raw = codex.requestUserInput;
    if (!isRecord(raw)) return null;
    const rawQuestions = raw.questions;
    if (!Array.isArray(rawQuestions) || rawQuestions.length === 0) return null;

    const collected: { id?: string; question: string; header: string; allowCustomAnswer: boolean; isSecret: boolean; options: AskUserQuestionOption[] }[] = [];
    for (const rq of rawQuestions) {
        if (!isRecord(rq)) return null;
        if (typeof rq.id !== 'string' || typeof rq.question !== 'string' || typeof rq.header !== 'string') return null;
        const options: AskUserQuestionOption[] = [];
        if (rq.options !== undefined) {
            if (!Array.isArray(rq.options)) return null;
            for (const ro of rq.options) {
                if (!isRecord(ro) || typeof ro.label !== 'string') return null;
                options.push({ label: ro.label, ...(typeof ro.description === 'string' ? { description: ro.description } : {}) });
            }
        }
        collected.push({
            id: rq.id,
            question: rq.question,
            header: rq.header,
            allowCustomAnswer: getBooleanField(rq, 'isOther', 'is_other'),
            isSecret: getBooleanField(rq, 'isSecret', 'is_secret'),
            options,
        });
    }

    return {
        source: 'codex',
        kind: 'permission',
        questions: collected.map(q => ({
            header: q.header,
            question: q.question,
            multiSelect: false,
            allowCustomAnswer: q.allowCustomAnswer,
            isSecret: q.isSecret,
            options: q.options,
        })),
        fieldKeys: [],
        customFieldKeys: collected.map(() => null),
        answerKeys: collected.map((_, i) => answerKeyFor(collected, i)),
    };
}

/** Parse an AskUserQuestion-shaped permission `_meta` (old Claude or Codex), else null. */
export function parseAskUserQuestionPermissionMeta(meta: unknown): AskUserQuestionParsed | null {
    const claudeCode = getClaudeCodeMeta(meta);
    if (claudeCode) {
        const parsed = parseClaudePermissionMeta(claudeCode);
        if (parsed) return parsed;
    }
    const codex = getCodexMeta(meta);
    if (codex) {
        const parsed = parseCodexPermissionMeta(codex);
        if (parsed) return parsed;
    }
    return null;
}

// ============================================================================
// Answer folding
// ============================================================================

function normalizedAnswerValue(question: AskUserQuestionItem, answer: AskUserQuestionAnswer | undefined): string | string[] | null {
    if (!answer) return null;
    const custom = typeof answer.custom === 'string' ? answer.custom.trim() : '';
    if (custom) return custom;
    const selected = Array.isArray(answer.selected) ? answer.selected.filter(s => typeof s === 'string' && s) : [];
    if (selected.length === 0) return null;
    return question.multiSelect ? selected : selected[0];
}

/**
 * Build the `content` map for an `elicitation/create` accept response. A non-empty
 * per-question custom answer is written into its dedicated `_custom` field (which
 * the agent reads first); otherwise the selection goes into the main enum field.
 */
export function buildElicitationResponseContent(parsed: AskUserQuestionParsed, answers: readonly AskUserQuestionAnswer[]): Record<string, unknown> {
    const content: Record<string, unknown> = {};
    parsed.questions.forEach((question, index) => {
        const answer = answers[index];
        const custom = typeof answer?.custom === 'string' ? answer.custom.trim() : '';
        const fieldKey = parsed.fieldKeys[index];
        const customKey = parsed.customFieldKeys[index];
        if (custom) {
            if (customKey) content[customKey] = custom;
            else if (fieldKey) content[fieldKey] = custom;
            return;
        }
        const value = normalizedAnswerValue(question, answer);
        if (value === null || !fieldKey) return;
        const values = parsed.optionValues?.[index] ?? {};
        const wire = (label: string) => values[label] ?? label;
        content[fieldKey] = Array.isArray(value) ? value.map(wire) : wire(value);
    });
    return content;
}

/**
 * Build the answers map embedded in a permission outcome's `_meta` for the
 * permission-shaped path (old Claude / Codex). Codex nests each answer as
 * `{ answers: string[] }`; Claude stores the raw string/array.
 */
export function buildPermissionOutcomeMeta(parsed: AskUserQuestionParsed, answers: readonly AskUserQuestionAnswer[]): Record<string, unknown> {
    if (parsed.source === 'codex') {
        const codexAnswers: Record<string, { answers: string[] }> = {};
        parsed.questions.forEach((question, index) => {
            const value = normalizedAnswerValue(question, answers[index]);
            if (value === null) return;
            codexAnswers[parsed.answerKeys[index]] = { answers: Array.isArray(value) ? value : [value] };
        });
        return { codex: { requestUserInput: { answers: codexAnswers } } };
    }

    const claudeAnswers: Record<string, string | string[]> = {};
    parsed.questions.forEach((question, index) => {
        const value = normalizedAnswerValue(question, answers[index]);
        if (value === null) return;
        claudeAnswers[parsed.answerKeys[index]] = value;
    });
    return { claudeCode: { askUserQuestion: { answers: claudeAnswers } } };
}
