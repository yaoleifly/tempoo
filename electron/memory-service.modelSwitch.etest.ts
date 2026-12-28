import { beforeEach, describe, expect, it } from 'vitest';
import Database from 'better-sqlite3';
import { memoryService } from './memory-service';

/**
 * The first switch of embedding model, on memories never rebuilt, asks for a
 * rebuild too (server-go: TestFirstModelSwitchNeedsRebuild).
 */
let sqlite: Database.Database;

beforeEach(() => {
    sqlite = new Database(':memory:');
    sqlite.exec(`
        CREATE TABLE memory_metadata (key TEXT PRIMARY KEY, value TEXT NOT NULL);
        CREATE TABLE memory_embeddings (memory_id TEXT PRIMARY KEY, embedding BLOB);
    `);
    (memoryService as unknown as { sqlite: Database.Database }).sqlite = sqlite;
});

const addVector = () => sqlite.exec(`INSERT INTO memory_embeddings VALUES ('m1', x'00')`);

describe('noteEmbeddingModelSwitch', () => {
    it('writes down the model being left', () => {
        addVector();
        expect(memoryService.noteEmbeddingModelSwitch('e5', 'e5')).toBe(false);
        expect(memoryService.noteEmbeddingModelSwitch('e5', 'minilm')).toBe(true);
        expect(memoryService.hasEmbeddingModelChanged('minilm')).toBe(true);
        expect(memoryService.hasEmbeddingModelChanged('e5')).toBe(false);
    });

    it('takes no name for the default model', () => {
        addVector();
        expect(memoryService.noteEmbeddingModelSwitch('', 'text-embedding-3-small')).toBe(false);
        expect(memoryService.noteEmbeddingModelSwitch('', 'e5')).toBe(true);
    });

    it('leaves a store without vectors alone', () => {
        expect(memoryService.noteEmbeddingModelSwitch('e5', 'minilm')).toBe(false);
        expect(memoryService.getStoredEmbeddingModel()).toBeNull();
    });
});
