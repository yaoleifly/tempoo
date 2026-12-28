import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { TelegramGroupGate, type GateMessage } from './telegram-group-gate';

const bot = { id: 99, username: 'AlmaBot' };
const trusted = (id: number) => id === 7 || id === 8;
const msg = (chat: number, from: number, rest: Partial<GateMessage>): GateMessage => ({ chat: { id: chat }, from: { id: from }, ...rest });
const joins = { new_chat_members: [{ id: 99 }] };

describe('TelegramGroupGate', () => {
    let dir: string;
    let file: string;
    beforeEach(() => {
        dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-gate-'));
        file = path.join(dir, 'groups', 'allowed.json');
    });
    afterEach(() => fs.rmSync(dir, { recursive: true, force: true }));

    it('serves a group only once the owner or a listed user let the bot in', () => {
        const gate = new TelegramGroupGate(file);
        expect(gate.admits(msg(-200, 9, joins), bot, trusted)).toBe(false);
        expect(gate.admits(msg(-200, 9, { text: '@AlmaBot hi' }), bot, trusted)).toBe(false);
        expect(gate.admits(msg(-200, 8, { text: 'alma is a nice name' }), bot, trusted)).toBe(false);
        expect(gate.admits(msg(-200, 8, { text: '@almabot hi' }), bot, trusted)).toBe(true);
        expect(gate.admits(msg(-200, 9, { text: 'me too' }), bot, trusted)).toBe(true);
        expect(gate.admits(msg(-300, 7, joins), bot, trusted)).toBe(true);
        expect(gate.admits(msg(-400, 7, { text: 'yes', reply_to_message: { from: { id: 99 } } }), bot, trusted)).toBe(true);
    });

    it("follows the last inviter, a supergroup's new id, and a restart", () => {
        const gate = new TelegramGroupGate(file);
        gate.admits(msg(-200, 7, joins), bot, trusted);
        gate.admits(msg(-200, 7, { migrate_to_chat_id: -1200 }), bot, trusted);
        expect(gate.admits(msg(-1200, 9, { text: 'hi' }), bot, trusted)).toBe(true);
        expect(gate.admits(msg(-200, 9, joins), bot, trusted)).toBe(false);
        const again = new TelegramGroupGate(file);
        expect(again.has(-1200)).toBe(true);
        expect(again.has(-200)).toBe(false);
    });

    it("keeps Go's seeded mark", () => {
        fs.mkdirSync(path.dirname(file), { recursive: true });
        fs.writeFileSync(file, '{"seeded":true,"groups":[-1]}');
        new TelegramGroupGate(file).set(-2, true);
        expect(JSON.parse(fs.readFileSync(file, 'utf-8'))).toEqual({ seeded: true, groups: [-1, -2] });
    });
});
