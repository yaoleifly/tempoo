import type { JSONObject } from '@ai-sdk/provider';

/**
 * How a model behind an OpenAI-style endpoint is told not to think. These
 * families think unless the request says otherwise, so leaving the effort out,
 * which is what Off used to do, left them thinking at the vendor's default
 * (X: @wonderfulvvorld, DeepSeek behind a gateway).
 *
 * Only families whose vendor documents an off switch are here. A model that
 * always reasons (GLM-5.3 and later, Kimi K3, DeepSeek R1, a "-thinking" id)
 * refuses the switch, and is sent nothing, as before.
 *
 * Mirrors server-go/internal/turns/thinkingoff.go.
 */

const THINKING_ONLY_RE = /thinking|reasoner|distill|(?:^|[^a-z0-9])(?:r1|qwq)(?:$|[^a-z0-9])/i;
const GLM_VERSION_RE = /(?:^|[^a-z0-9])glm[-_]?(\d+)(?:[.\-_p](\d{1,2}))?(?:$|[^\d.b])/i;
const DOUBAO_SEED_RE = /doubao-seed/i;
const QWEN_HYBRID_RE = /(?:^|[^a-z0-9])qwen-?(?:[3-9]|plus|flash|turbo)/i;

/** The Chat Completions fields that turn the model's thinking off, or undefined when there are none to send. */
export function thinkingOffFields(modelId: string): JSONObject | undefined {
    if (THINKING_ONLY_RE.test(modelId)) return undefined;
    if (/deepseek/i.test(modelId) || DOUBAO_SEED_RE.test(modelId)) return { thinking: { type: 'disabled' } };
    if (QWEN_HYBRID_RE.test(modelId)) return { enable_thinking: false };
    const glm = GLM_VERSION_RE.exec(modelId);
    if (glm) {
        // glm-5.2, glm-5-2-260617 → 502
        const version = Number(glm[1]) * 100 + Number(glm[2] ?? 0);
        if (version >= 405 && version <= 502) return { thinking: { type: 'disabled' } };
    }
    return undefined;
}
