/**
 * The differential golden for the yes/no question a phone notification
 * can answer and for the line it shows (prompt.ts permissionPrompt and
 * alertAsk; server-go/internal/herdr's ParsePermissionPrompt and AlertAsk): every screen in
 * testdata/alert-cases.json, one JSON line each. `HERDR_GOLDEN_UPDATE=1`
 * writes alert-golden.jsonl; otherwise the output must equal it. The Go
 * test (TestPermissionPromptGolden) compares its own output to the same
 * file.
 */
import fs from 'fs';
import path from 'path';
import { describe, expect, it } from 'vitest';
import { alertAsk, permissionPrompt } from './prompt';

const TESTDATA = path.join(__dirname, '..', '..', 'server-go', 'internal', 'herdr', 'testdata');
const GOLDEN = path.join(TESTDATA, 'alert-golden.jsonl');

describe('permission prompt golden', () => {
    it('matches alert-golden.jsonl', () => {
        const cases = JSON.parse(fs.readFileSync(path.join(TESTDATA, 'alert-cases.json'), 'utf8')).cases as { name: string; screen: string }[];
        const lines = cases.map(c => JSON.stringify({ name: c.name, out: permissionPrompt(c.screen), ask: alertAsk(c.screen) }));
        if (process.env.HERDR_GOLDEN_UPDATE === '1') {
            fs.writeFileSync(GOLDEN, lines.join('\n') + '\n');
            return;
        }
        const want = fs.readFileSync(GOLDEN, 'utf8').trimEnd().split('\n');
        expect(lines.length).toBe(want.length);
        for (let i = 0; i < lines.length; i++) expect(lines[i], cases[i].name).toBe(want[i]);
    });

    // The words on the lock screen for the screens the agents really drew.
    it('says what every real screen asks', () => {
        const screens = JSON.parse(fs.readFileSync(path.join(TESTDATA, 'alertask-screens.json'), 'utf8')) as { file: string; ask: string; buttons: boolean }[];
        expect(screens.length).toBeGreaterThan(20);
        for (const { file, ask, buttons } of screens) {
            const screen = fs.readFileSync(path.join(__dirname, '..', '..', 'desktop-native', 'internal', 'herdr', 'testdata', file), 'utf8');
            expect(alertAsk(screen), file).toBe(ask);
            expect(!!permissionPrompt(screen), file).toBe(buttons);
        }
    });
});
