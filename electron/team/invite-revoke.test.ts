import { describe, expect, it, vi } from 'vitest';
import { DatabaseSync } from 'node:sqlite';

// The team tables on node:sqlite; better-sqlite3's transaction() is the
// only call it lacks.
const sqlite = new DatabaseSync(':memory:');
const shim = Object.assign(sqlite, { transaction: (fn: () => void) => ({ immediate: fn }) });
vi.mock('../database-sqlite', () => ({ databaseService: { getSqlite: () => shim } }));

import * as svc from './service';

describe('team invites (Discord: Lifesign)', () => {
    svc.ensureTeamTables();

    it('names each invite by its hash and takes back an open one', () => {
        const a = svc.createInvite('Ada');
        const b = svc.createInvite();
        expect(a.id).not.toBe(a.code);
        expect(svc.listInvites().map(i => i.id).sort()).toEqual([a.id, b.id].sort());
        expect(JSON.stringify(svc.listInvites())).not.toContain(a.code);

        expect(svc.revokeInvite(a.id)).toBe(true);
        expect(svc.listInvites().map(i => i.id)).toEqual([b.id]);
        expect(() => svc.redeemInvite(a.code, 'Ada')).toThrow('Invalid invite code');
        expect(svc.revokeInvite(a.id)).toBe(false);
    });

    it('leaves a used invite alone', () => {
        const c = svc.createInvite('Bo');
        const { member } = svc.redeemInvite(c.code, '');
        expect(member.name).toBe('Bo');
        expect(svc.revokeInvite(c.id)).toBe(false);
        expect(svc.listInvites().find(i => i.id === c.id)?.usedBy).toBe(member.id);
    });

    it('the joiner’s own name wins over the invite’s', () => {
        const d = svc.createInvite('From the organizer');
        expect(svc.redeemInvite(d.code, 'Chosen').member.name).toBe('Chosen');
    });
});
