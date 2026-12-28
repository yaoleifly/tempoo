import { describe, expect, it } from 'vitest';

import { hexDist, isConflictChoice, layoutBoard, mvpFrom, parsePlan, PlanError, pickBase, regionFor, slotsFor, stepMember, minutesIn, type Base, type Member } from './battle';

const member = (callsign: string, extra: Partial<Member> = {}): Member => ({ callsign, unitId: `u_${callsign}`, role: 'eng', agent: 'claude', state: 'pending', segments: [], cost: 0, ...extra });

describe('conflict choices', () => {
    it('name a member in any language', () => {
        const c = { id: 'c1', path: 'a.ts', callsigns: ['小明', 'たろう'] };
        expect(['owner:小明', 'first:たろう', 'ignore', 'owner:小红', 'owner:小明:x'].map(v => isConflictChoice(v, c as never))).toEqual([true, true, true, false, false]);
    });
});

describe('the board', () => {
    const regions = [
        { dir: 'server', kind: 'go' as const, churn: 40, files: 0 },
        { dir: 'web', kind: 'node' as const, churn: 10, files: 0 },
        { dir: '', kind: 'dir' as const, churn: 3, files: 0 },
    ];
    it('lays regions out as hexes that never overlap, the busiest at the centre', () => {
        const b = layoutBoard(regions as never, [{ cmd: 'go test ./...', dir: 'server' }]);
        expect(b.regions.map(r => r.dir)).toEqual(['server', 'web']);
        const all = b.regions.flatMap(r => r.cells.map(c => `${c.q},${c.r}`));
        expect(new Set(all).size).toBe(all.length);
        expect(b.regions[0].cells.length).toBeGreaterThan(b.regions[1].cells.length);
        expect(Math.min(...b.regions[0].cells.map(hexDist))).toBe(0);
        expect(b.regions[0].objective).toBe('go test ./...');
        expect(b.regions.every(r => r.scouted)).toBe(true);
        expect(layoutBoard(regions as never, [], false).regions.every(r => !r.scouted)).toBe(true);
    });
    it('finds a path’s region, the deepest one first', () => {
        const b = layoutBoard([...regions, { dir: 'server/api', kind: 'go', churn: 5, files: 0 }] as never);
        expect(regionFor(b, './server/api/x.go')?.dir).toBe('server/api');
        expect(regionFor(b, 'server/main.go')?.dir).toBe('server');
        expect(regionFor(b, 'docs/x.md')).toBeUndefined();
    });
});

describe('the plan', () => {
    it('keeps rounds and conflicts between squad members', () => {
        const p = parsePlan(
            { rounds: [{ title: 'One', tasks: [{ callsign: 'Bravo', what: 'types', est: 12.4 }] }], conflicts: [{ path: 'a.ts', callsigns: ['bravo', 'charlie'] }, { path: 'b.ts', callsigns: ['bravo'] }] },
            ['bravo', 'charlie']
        );
        expect(p.rounds).toEqual([{ title: 'One', tasks: [{ callsign: 'bravo', what: 'types', est: 12 }] }]);
        expect(p.conflicts).toEqual([{ id: 'c1', path: 'a.ts', callsigns: ['bravo', 'charlie'] }]);
    });
    it('refuses strangers and empty plans', () => {
        expect(() => parsePlan({ rounds: [{ tasks: [{ callsign: 'zulu', what: 'x' }] }] }, ['bravo'])).toThrow(PlanError);
        expect(() => parsePlan({}, ['bravo'])).toThrow(/rounds/);
    });
});

describe('members', () => {
    it('keeps a timeline: work, wait, rework', () => {
        const m = member('bravo');
        stepMember(m, 'working', 0);
        stepMember(m, 'needs_you', 60_000);
        m.reworking = true;
        stepMember(m, 'working', 120_000);
        stepMember(m, 'done', 240_000);
        expect(m.segments.map(s => s.kind)).toEqual(['work', 'wait', 'rework']);
        expect(minutesIn(m, 240_000)).toBe(3);
        expect(minutesIn(m, 240_000, ['wait'])).toBe(1);
    });
    it('the MVP is the first-pass, fastest engineer', () => {
        const a = member('alpha', { segments: [{ kind: 'work', from: 0, to: 600_000 }], cost: 2 });
        const b = member('bravo', { segments: [{ kind: 'work', from: 0, to: 300_000 }], cost: 1 });
        const c = member('charlie', { segments: [{ kind: 'work', from: 0, to: 100_000 }], cost: 0.5, reworked: true });
        const mvp = mvpFrom([a, b, c], 1_000_000)!;
        expect(mvp.callsign).toBe('bravo');
        expect(mvp.why).toContain('first_pass');
        expect(mvpFrom([], 0)).toBeUndefined();
    });
});

describe('bases', () => {
    const base = (id: string, extra: Partial<Base>): Base => ({ id, label: id, state: 'online', local: false, slots: 4, busy: 0, ...extra });
    it('sends Xcode work only where Xcode is, the rest to the idlest', () => {
        const hq = base('', { local: true, load: 0.9, tools: ['go', 'node'] });
        const mac1 = base('mac1', { load: 0.1, tools: ['go', 'node', 'xcode'] });
        expect(pickBase('xcode', [hq, mac1])?.id).toBe('mac1');
        expect(pickBase('xcode', [hq])).toBeNull();
        expect(pickBase('go', [hq, mac1])?.id).toBe('mac1');
        expect(pickBase('go', [hq, { ...mac1, busy: 4 }])?.id).toBe('');
        expect(pickBase('go', [hq, mac1], new Map([['mac1', 4]]))?.id).toBe('');
    });
    it('slots follow the cores', () => {
        expect(slotsFor(4)).toBe(2);
        expect(slotsFor(18)).toBe(8);
        expect(slotsFor()).toBe(4);
    });
});
