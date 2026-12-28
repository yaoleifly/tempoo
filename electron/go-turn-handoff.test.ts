import { describe, expect, it, vi } from 'vitest';
import { handoffGoTurn } from './go-turn-handoff';

describe('prepared Go turn handoff after a bridge reconnect', () => {
    it('delivers on the replacement socket when compaction outlived the original socket', async () => {
        const source = { readyState: 3 };
        const replacement = { readyState: 1 };
        const send = vi.fn(() => true);
        const fail = vi.fn(async () => {});
        expect(await handoffGoTurn({ source, current: () => replacement, ownsTurn: () => true, send, fail })).toBe('sent');
        expect(send).toHaveBeenCalledExactlyOnceWith(replacement);
        expect(fail).not.toHaveBeenCalled();
    });

    it('keeps using a healthy original bridge', async () => {
        const source = { readyState: 1 };
        const send = vi.fn(() => true);
        const fail = vi.fn(async () => {});
        expect(await handoffGoTurn({ source, current: () => null, ownsTurn: () => true, send, fail })).toBe('sent');
        expect(send).toHaveBeenCalledExactlyOnceWith(source);
    });

    it('settles an owned turn with an error when no bridge can receive it', async () => {
        let generating = true;
        const fail = vi.fn(async () => {
            generating = false;
        });
        const send = vi.fn(() => true);
        expect(await handoffGoTurn({ source: { readyState: 3 }, current: () => null, ownsTurn: () => true, send, fail })).toBe('failed');
        expect(fail).toHaveBeenCalledOnce();
        expect(generating).toBe(false);
        expect(send).not.toHaveBeenCalled();
    });

    it('never launches or ends the replacement generation of a stopped turn', async () => {
        const send = vi.fn(() => true);
        const fail = vi.fn(async () => {});
        expect(await handoffGoTurn({ source: { readyState: 3 }, current: () => ({ readyState: 1 }), ownsTurn: () => false, send, fail })).toBe('superseded');
        expect(send).not.toHaveBeenCalled();
        expect(fail).not.toHaveBeenCalled();
    });

    it('settles send failures without replaying a possibly delivered turn', async () => {
        const fail = vi.fn(async () => {});
        const send = vi.fn(() => false);
        expect(await handoffGoTurn({ source: { readyState: 1 }, current: () => ({ readyState: 1 }), ownsTurn: () => true, send, fail })).toBe('failed');
        expect(send).toHaveBeenCalledOnce();
        expect(fail).toHaveBeenCalledOnce();
    });
});
