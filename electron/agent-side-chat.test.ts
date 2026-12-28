import { describe, expect, it } from 'vitest';

import { askedSideChat, isAgentSideChat } from './agent-side-chat';

describe('side chats', () => {
    it('reads what a branch request asks for', () => {
        expect(askedSideChat(true)).toEqual({ run: false });
        expect(askedSideChat({})).toEqual({ run: false });
        expect(askedSideChat({ run: true })).toEqual({ run: true });
        expect(askedSideChat({ run: 'yes' })).toEqual({ run: false });
        for (const no of [undefined, null, false, 0, 'true', [], [true]]) expect(askedSideChat(no)).toBeUndefined();
    });

    it('keeps only an agent session’s side chat out of the list', () => {
        expect(isAgentSideChat({ metadata: { sideChat: { pane: 'p1' } } })).toBe(true);
        expect(isAgentSideChat({ metadata: { side: { parent: 't', base: 2, run: false } } })).toBe(false);
        expect(isAgentSideChat({ metadata: null })).toBe(false);
    });
});
