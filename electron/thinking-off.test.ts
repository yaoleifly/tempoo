import { describe, expect, it } from 'vitest';
import { thinkingOffFields } from './thinking-off';

const DISABLED = { thinking: { type: 'disabled' } };
const QWEN = { enable_thinking: false };

// The same table as server-go/internal/turns/thinkingoff_test.go.
describe('thinkingOffFields (X: @wonderfulvvorld)', () => {
    it.each([
        ['deepseek-v4.1-flash', DISABLED],
        ['workbuddy-ai/deepseek-v4.1-flash', DISABLED],
        ['DeepSeek-V3.2', DISABLED],
        ['deepseek-reasoner', undefined],
        ['deepseek-r1', undefined],
        ['deepseek-r1-distill-qwen3-8b', undefined],
        ['glm-4.5-air', DISABLED],
        ['glm-5', DISABLED],
        ['z-ai/glm-5.2', DISABLED],
        ['glm-5-2-260617', DISABLED],
        ['glm-5p1', DISABLED],
        ['glm-5.3-flash', undefined],
        ['glm-5-4-260901', undefined],
        ['glm-6', undefined],
        ['glm-4-9b-chat', undefined],
        ['glm-4-0520', undefined],
        ['chatglm3-6b', undefined],
        ['doubao-seed-2-1-pro-260715', DISABLED],
        ['doubao-seed-1-6-thinking-250715', undefined],
        ['doubao-1-5-pro-32k', undefined],
        ['qwen3.8-plus', QWEN],
        ['Qwen/Qwen3-32B', QWEN],
        ['qwen-plus-latest', QWEN],
        ['qwen3-next-80b-a3b-thinking', undefined],
        ['qwq-32b', undefined],
        ['qwen2.5-72b-instruct', undefined],
        ['kimi-k3', undefined],
        ['minimax-m3', undefined],
        ['gpt-5.2', undefined],
        ['claude-opus-5-6', undefined],
        ['', undefined],
    ])('%s', (model, want) => {
        expect(thinkingOffFields(model)).toEqual(want);
    });
});
