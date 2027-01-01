import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { execFileSync } from 'node:child_process';
import Database from 'better-sqlite3';
import { DatabaseService } from './database-sqlite';

let db: DatabaseService;
let file: string;
let other: Database.Database | undefined;

beforeEach(() => {
    file = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'alma-immediate-etest-')), 'test.db');
    db = new DatabaseService();
    (db as unknown as { dbPath: string }).dbPath = file;
});
afterEach(() => {
    other?.close();
    other = undefined;
});

describe('two processes on one database', () => {
    it('a transaction that reads first still gets to write', async () => {
        await db.initialize();
        const thread = db.createThread('first');
        const neighbour = db.createThread('second');
        // The Go server's connection. It writes right after the first read of
        // the transaction: a deferred one could then not write any more
        // (SQLITE_BUSY at once, whatever the busy timeout).
        other = new Database(file, { timeout: 0 });
        const service = db as unknown as { getThreadById: (id: string) => unknown };
        const read = service.getThreadById.bind(db);
        let tried = 0;
        service.getThreadById = (id: string) => {
            const found = read(id);
            if (tried++ === 0) {
                expect(() => other!.prepare("UPDATE chat_threads SET title = 'x' WHERE id = ?").run(neighbour.id)).toThrow(/locked/);
            }
            return found;
        };
        expect(db.setThreadSidebarPin(thread.id, 1)?.thread.sidebarPinSlot).toBe(1);
        expect(tried).toBeGreaterThan(0);
    });

    it('no transaction of the server starts deferred', () => {
        const files = execFileSync('grep', ['-rlF', '.transaction(', 'electron', '--include=*.ts', '--exclude=*test.ts', '--exclude-dir=skills'], {
            encoding: 'utf8',
        })
            .trim()
            .split('\n');
        expect(files.length).toBeGreaterThan(5);
        for (const f of files) {
            const text = fs.readFileSync(f, 'utf8');
            expect([f, text.split('.immediate(').length], f).toEqual([f, text.split('.transaction(').length]);
        }
    });
});

describe('a database from before providers.type took any value', () => {
    it('has every later column after the first start', async () => {
        const old = new Database(file);
        old.exec(`
            CREATE TABLE providers (
                id TEXT PRIMARY KEY, name TEXT NOT NULL,
                type TEXT NOT NULL CHECK (type IN ('openai', 'anthropic', 'custom')),
                api_key TEXT NOT NULL, models TEXT NOT NULL, base_url TEXT,
                enabled BOOLEAN NOT NULL DEFAULT 1, created_at TEXT NOT NULL, updated_at TEXT NOT NULL
            );
            INSERT INTO providers VALUES ('p1', 'Mine', 'custom', 'k', '[]', 'https://example.com/v1', 1, 'x', 'x');
        `);
        old.close();
        await db.initialize();
        other = new Database(file, { readonly: true });
        expect(other.prepare("SELECT name, api_format, image_generation_mode, acp_command FROM providers WHERE id = 'p1'").get()).toEqual({
            name: 'Mine',
            api_format: 'openai-chat',
            image_generation_mode: 'sync',
            acp_command: null,
        });
    });
});
