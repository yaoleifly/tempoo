import Database from 'better-sqlite3';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { HerdrService } from './index';

// opencode_session_test.go has the same cases.
describe.skipIf(process.platform === 'win32')('the OpenCode session a terminal shows', () => {
    let dir = '';
    let svc: any;
    let panes: unknown[] = [];

    beforeEach(() => {
        dir = fs.mkdtempSync(path.join(os.tmpdir(), 'herdr-ocs-'));
        vi.stubEnv('XDG_DATA_HOME', path.join(dir, 'share'));
        vi.stubEnv('ALMA_HERDR_SHARED_DIR', path.join(dir, 'shared'));
        fs.mkdirSync(path.join(dir, 'share', 'opencode'), { recursive: true });
        fs.mkdirSync(path.join(dir, 'shared'));
        svc = new HerdrService({ dataDir: dir });
        svc.hub.stop();
        svc.hub.rawSnapshot = () => ({ panes });
    });
    afterEach(() => {
        vi.unstubAllEnvs();
        fs.rmSync(dir, { recursive: true, force: true });
    });

    const pane = (id: string, cwd: string, title: string) => ({ pane_id: id, agent: 'opencode', cwd, terminal_title_stripped: title });

    it('is found by its title in any folder (X: @elespitter)', () => {
        const db = new Database(path.join(dir, 'share', 'opencode', 'opencode.db'));
        db.exec(`CREATE TABLE session_v2 (id text PRIMARY KEY, parent_id text, directory text NOT NULL, title text, time_updated integer NOT NULL, time_archived integer);
            INSERT INTO session_v2 VALUES
            ('ses_here', NULL, '/w', 'Fix the header', 900, NULL),
            ('ses_away', NULL, '/w2', 'Greeting', 100, NULL),
            ('ses_awaychild', 'ses_away', '/w2', 'Greeting', 950, NULL),
            ('ses_gone', NULL, '/w3', 'Greeting', 950, 960),
            ('ses_long', NULL, '/w2', 'Écris a very long title that OpenCode cuts', 120, NULL),
            ('ses_old', NULL, '/w2', 'Tidy up', 100, NULL),
            ('ses_new', NULL, '/w3', 'Tidy up', 700, NULL),
            ('ses_twin1', NULL, '/w2', 'Twins', 100, NULL),
            ('ses_twin2', NULL, '/w3', 'Twins', 110, NULL)`);
        const look = (title: string) => {
            panes = [pane('p1', '/w', title)];
            return svc.resolveOpencodeSession('p1', '/w', title, 500);
        };
        expect(look('OpenCode')).toBe('ses_here');
        expect(look('OC | Greeting')).toBe('ses_away');
        expect(look('OC | Greeting')).toBe('ses_away');
        expect(look('OC | Écris a very long title…')).toBe('ses_long');
        expect(look('OC | Tidy up')).toBe('ses_new'); // the one worked on since the tab opened
        expect(look('OC | Twins')).toBeNull(); // no telling which: not another chat
        expect(look('OC | Fix the header')).toBe('ses_here');

        // Its own folder's first, and a session another tab shows isn't taken.
        db.exec(`INSERT INTO session_v2 VALUES ('ses_mine', NULL, '/w', 'Greeting', 50, NULL)`);
        expect(look('OC | Greeting')).toBe('ses_mine');
        panes = [pane('p1', '/w', 'OC | Greeting'), pane('p2', '/w5', 'OC | Greeting')];
        expect(svc.resolveOpencodeSession('p2', '/w5', 'OC | Greeting', 500)).toBe('ses_away');

        // The chat stays when the title goes back to OpenCode's name, as a
        // session of the folder does.
        panes = [pane('p2', '/w5', 'OpenCode')];
        expect(svc.resolveOpencodeSession('p2', '/w5', 'OpenCode', 500)).toBe('ses_away');
        db.close();
    });
});
