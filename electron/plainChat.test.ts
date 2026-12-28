import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { describe, expect, it } from 'vitest';
import { isClaudeModel, isPlainChat } from './plainChat';

// The cases Go's TestPlainChat reads too.
const cases = JSON.parse(readFileSync(join(__dirname, '../server-go/internal/turnprep/testdata/plainchat.json'), 'utf8')) as {
    name: string;
    req: Parameters<typeof isPlainChat>[0];
    plain: boolean;
}[];

describe('isPlainChat', () => {
    it.each(cases.map(c => [c.name, c] as const))('%s', (_name, c) => {
        expect(isPlainChat(c.req)).toBe(c.plain);
    });
});

describe('isClaudeModel', () => {
    it.each([
        ['anthropic', '', 'any', true],
        ['claude-subscription', '', 'any', true],
        ['custom', 'anthropic', 'any', true],
        ['custom', 'openai-chat', 'qwen4', false],
        ['openrouter', '', 'anthropic/Claude-Sonnet-5', true],
        ['ollama', '', 'qwen4', false],
    ])('%s %s %s', (type, format, model, want) => {
        expect(isClaudeModel(type, format, model)).toBe(want);
    });
});
