import { afterEach, describe, expect, it } from 'vitest';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { DatabaseService } from './database-sqlite';
import { MemoryService } from './memory-service';

let db: DatabaseService | undefined;
afterEach(() => db?.close());

async function open() {
    db = new DatabaseService();
    (db as unknown as { dbPath: string }).dbPath = join(mkdtempSync(join(tmpdir(), 'alma-memory-owners-')), 'test.db');
    await db.initialize();
    const service = new MemoryService();
    await service.initialize(db.getSqlite()!);
    return service;
}
const at = (cos: number) => Array.from({ length: 384 }, (_, i) => (i === 0 ? cos : i === 1 ? Math.sqrt(1 - cos * cos) : 0));
const low = { importance: 0.1 };
const top = { importance: 1 };

describe("whose memory it is (mirrors server-go's whose_memory_test.go)", () => {
    it("keeps the owner's copy, and one for each other person", async () => {
        const s = await open();
        const add = (content: string, userId: string | undefined, metadata: object) => s.addMemory(content, at(1), { userId, metadata });
        const owner = await add('gate', undefined, low);
        const guest = await add('gate', 'telegram:9', top);
        await add('lamp', 'telegram:8', top);
        await add('lamp', 'telegram:9', top);
        const first = await add('door', 'telegram:1', top);
        const second = await add('door', 'discord:2', low);
        await add('soon', undefined, { ...top, durability: 'temporary' });
        await add('soon', 'telegram:9', { ...low, durability: 'permanent' });
        const personOf = (id: string) => (id === 'discord:2' ? 'telegram:1' : id);
        const groups = s.findExactDuplicateGroups({ personOf }).map(g => [g.survivor.id, ...g.duplicates.map(d => d.id)]);
        expect(groups).toEqual([
            [owner.id, guest.id],
            [first.id, second.id],
        ]);
        expect(s.findExactDuplicateGroups({ crossNamespace: false, personOf })).toEqual([]);
        // '' is the owner's own, not everybody's.
        expect(
            s
                .getAllEmbeddings({ userId: '' })
                .map(e => e.memoryId)
                .includes(guest.id)
        ).toBe(false);
        expect(s.getAllEmbeddings({ userId: '' })).toHaveLength(2);
    });

    it("counts only what the asker sees towards the limit, and leaves the owner's out when told", async () => {
        const s = await open();
        const mine = await s.addMemory('mine', at(0.8), { userId: 'telegram:1' });
        const owner = await s.addMemory("the owner's", at(0.7));
        for (let i = 0; i < 6; i++) await s.addMemory(`theirs ${i}`, at(1), { userId: 'telegram:9' });
        const found = async (o: object) => (await s.searchMemories(at(1), { threshold: 0, limit: 3, userIds: ['telegram:1'], ...o })).map(m => m.id);
        expect(await found({})).toEqual([mine.id, owner.id]);
        expect(await found({ ownOnly: true })).toEqual([mine.id]);
    });

    it('brings an archived memory back as it was, for good', async () => {
        const s = await open();
        const kept = await s.addMemory('gate', at(1), { metadata: top });
        const old = await s.addMemory('gate', at(1), { metadata: low });
        s.archiveMemories([old.id], 'exact_dup', 'run', kept.id);
        const entry = s.listArchive().find(a => a.originalId === old.id)!;
        const back = await s.restoreFromArchive(entry.id, at(1));
        expect(back).toMatchObject({ id: old.id, createdAt: old.createdAt, updatedAt: old.updatedAt });
        expect(s.findExactDuplicateGroups()).toEqual([]);
    });
});
