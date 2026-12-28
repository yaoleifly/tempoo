import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { MobilePushService, isUrgentPush, meshCollapseId, type MobilePushContent, type MobilePushDevice, type MobilePushFrame } from './mobile-push';
import { parsePushPrefs, readPushPrefs, writePushPrefs } from './mobile-push-prefs';

// X: @Orz_C — "希望能在手机客户端上选择通知的强度和频率，我今天被通知轰炸了一整天".
// The phone says how much it wants with its registration; the desktop
// applies it before anything leaves. The Go server checks the same goldens
// (server-go/internal/mobilepush/prefs_test.go).

const TOKA = 'a'.repeat(64);
const TOKB = 'b'.repeat(64);
const FCM = 'cXyZ12_-:APA91b' + 'Ab9'.repeat(45);

export const GOLDEN_QUIET_MESH =
    '[{"token":"TOKA","environment":"production","collapseId":"COLLAPSE","payload":{"aps":{"alert":{"title":"codex · api","body":"Finished"},"interruption-level":"passive","thread-id":"herdr:hc:box/t7","category":"herdr.done"},"alma":{"kind":"agent","threadId":"herdr:hc:box/t7","paneId":"hc:box/t7","mesh":"core-b|t7","quiet":"1"}}},' +
    '{"token":"FCM","environment":"production","platform":"android","collapseId":"COLLAPSE","payload":{"data":{"title":"codex · api","body":"Finished","category":"herdr.done","kind":"agent","threadId":"herdr:hc:box/t7","paneId":"hc:box/t7","mesh":"core-b|t7","quiet":"1"}}}]';
export const GOLDEN_DIGEST =
    '[{"token":"TOKA","environment":"production","collapseId":"digest","payload":{"aps":{"alert":{"title":"3 条更新","body":"codex · api · claude · web"},"sound":"alma-chime.wav","thread-id":"alma.digest"},"alma":{"kind":"agent","threadId":"herdr:t3","paneId":"t3","digest":"3"}}}]';

function harness() {
    const rows = new Map<string, MobilePushDevice>();
    const sent: MobilePushFrame[] = [];
    const store = {
        listMobilePushDevices: () => [...rows.values()],
        upsertMobilePushDevice: (d: MobilePushDevice) => void rows.set(d.token, d),
        deleteMobilePushDevice: (t: string) => void rows.delete(t),
        listRevokedMobileDevices: () => [],
        addRevokedMobileDevice: () => {},
    };
    const service = new MobilePushService(store, { send: f => (sent.push(f), true) }, () => new Date(Date.now()));
    return { rows, sent, service };
}

const done = (pane: string, title: string): MobilePushContent => ({
    threadId: `herdr:${pane}`,
    title,
    body: 'Finished',
    kind: 'agent',
    category: 'herdr.done',
    data: { paneId: pane },
});
const blocked = (pane: string): MobilePushContent => ({ threadId: `herdr:${pane}`, title: 'claude', body: 'Needs your input', kind: 'agent', data: { paneId: pane } });

describe('push prefs', () => {
    it('parses what the phone sends and defaults the rest', () => {
        expect(parsePushPrefs(undefined)).toBeNull();
        expect(parsePushPrefs('all')).toBeNull();
        expect(parsePushPrefs({})).toEqual({ level: 'all', sound: true, batch: 0, mirrors: [], lang: 'en' });
        expect(parsePushPrefs({ level: 'needs', sound: false, batch: 15, mirrors: ['a', 'a', 7, ''], lang: 'zh' })).toEqual({
            level: 'needs',
            sound: false,
            batch: 15,
            mirrors: ['a'],
            lang: 'zh',
        });
        expect(parsePushPrefs({ lang: 'ko' })).toMatchObject({ lang: 'ko' });
        expect(parsePushPrefs({ level: 'loud', batch: 7 })).toMatchObject({ level: 'all', batch: 0 });
        const p = parsePushPrefs({ level: 'off', batch: 60 });
        expect(writePushPrefs(p)).toBe('{"level":"off","sound":true,"batch":60,"mirrors":[],"lang":"en"}');
        expect(readPushPrefs(writePushPrefs(p))).toEqual(p);
        expect(readPushPrefs('{bad')).toMatchObject({ level: 'all' });
    });

    it('keeps the stored prefs when a registration sends none', () => {
        const { rows, service } = harness();
        service.registerDevice({ token: TOKA, deviceId: 'phone-0001', notify: { level: 'needs' } });
        service.registerDevice({ token: TOKA, deviceId: 'phone-0001' });
        expect(rows.get(TOKA)?.notify?.level).toBe('needs');
        // A new token for the same phone carries them over.
        service.registerDevice({ token: TOKB, deviceId: 'phone-0001' });
        expect(rows.has(TOKA)).toBe(false);
        expect(rows.get(TOKB)?.notify?.level).toBe('needs');
        service.registerDevice({ token: TOKB, deviceId: 'phone-0001', notify: { level: 'all', sound: false } });
        expect(rows.get(TOKB)?.notify).toMatchObject({ level: 'all', sound: false });
    });

    it('tells urgent pushes from the rest', () => {
        expect(isUrgentPush({ threadId: 't', title: '', body: 'x', kind: 'question' })).toBe(true);
        expect(isUrgentPush(blocked('t1'))).toBe(true);
        expect(isUrgentPush(done('t1', 'x'))).toBe(false);
        expect(isUrgentPush({ threadId: 't', title: '', body: 'x', kind: 'reply' })).toBe(false);
        expect(isUrgentPush({ threadId: 't', title: '', body: 'x', kind: 'legion', data: { legionOp: 'o' } })).toBe(false);
        expect(isUrgentPush({ threadId: 't', title: '', body: 'x', kind: 'legion', data: { legionAsk: 'a' } })).toBe(true);
    });

    it('sends nothing to a phone that turned them off, and only what waits on it under "needs"', () => {
        const { service, sent } = harness();
        service.registerDevice({ token: TOKA, notify: { level: 'off' } });
        service.registerDevice({ token: TOKB, notify: { level: 'needs' } });
        expect(service.notify(done('t1', 'codex'))).toBeNull();
        const f = service.notify(blocked('t1'));
        expect(f?.notifications.map(n => n.token)).toEqual([TOKB]);
        expect(sent).toHaveLength(1);
    });

    it('leaves a mesh terminal to the computer it lives on when the phone is paired with that one too', () => {
        const { service } = harness();
        service.registerDevice({ token: TOKA, notify: { mirrors: ['core-b'] } });
        service.registerDevice({ token: TOKB });
        const remote = { ...done('hc:box/t7', 'codex'), mesh: { core: 'core-b', key: 'core-b|t7', own: false } };
        expect(service.notify(remote)?.notifications.map(n => n.token)).toEqual([TOKB]);
        // Its own computer still tells it.
        const own = { ...done('hc:t7', 'codex'), mesh: { core: 'core-b', key: 'core-b|t7', own: true } };
        const f = service.notify(own);
        expect(f?.notifications.map(n => n.token)).toEqual([TOKA, TOKB]);
        // The two copies share one collapse id, so they replace each other.
        expect(f?.notifications[0].collapseId).toBe(meshCollapseId('core-b|t7'));
    });

    it('builds the quiet mesh golden prefs_test.go checks', () => {
        const { service } = harness();
        service.registerDevice({ token: TOKA, notify: { sound: false } });
        service.registerDevice({ token: FCM, platform: 'android', notify: { sound: false } });
        const f = service.notify({ ...done('hc:box/t7', 'codex · api'), mesh: { core: 'core-b', key: 'core-b|t7', own: false } });
        expect(meshCollapseId('core-b|t7')).toBe('agent:m:76df710577a4e435');
        expect(JSON.stringify(f?.notifications)).toBe(
            GOLDEN_QUIET_MESH.replace('TOKA', TOKA).replace('FCM', FCM).replaceAll('COLLAPSE', meshCollapseId('core-b|t7'))
        );
    });

    describe('a summary every few minutes', () => {
        beforeEach(() => {
            vi.useFakeTimers();
            vi.setSystemTime(new Date('2026-12-09T10:00:00Z'));
        });
        afterEach(() => vi.useRealTimers());

        it('sends the first at once, holds the rest of the window, then sends them as one', () => {
            const { service, sent } = harness();
            service.registerDevice({ token: TOKA, notify: { batch: 5, lang: 'zh' } });
            expect(service.notify(done('t0', 'first'))).not.toBeNull();
            vi.advanceTimersByTime(60_000);
            expect(service.notify(done('t1', 'claude · web'))).toBeNull();
            expect(service.notify(done('t2', 'codex · api'))).toBeNull();
            // What waits on the user never waits.
            expect(service.notify(blocked('t9'))).not.toBeNull();
            expect(service.notify(done('t3', 'codex · api'))).toBeNull();
            expect(sent).toHaveLength(2);
            vi.advanceTimersByTime(4 * 60_000 - 1);
            expect(sent).toHaveLength(2);
            vi.advanceTimersByTime(1);
            expect(sent).toHaveLength(3);
            expect(JSON.stringify(sent[2].notifications)).toBe(GOLDEN_DIGEST.replace('TOKA', TOKA));
            // The next one within the new window waits again; a lone one goes as itself.
            vi.advanceTimersByTime(60_000);
            expect(service.notify(done('t4', 'pi'))).toBeNull();
            vi.advanceTimersByTime(4 * 60_000);
            expect(sent).toHaveLength(4);
            expect(sent[3].notifications[0].collapseId).toBe('agent:herdr:t4');
            // A quiet window later, the first goes at once again.
            vi.advanceTimersByTime(10 * 60_000);
            expect(service.notify(done('t5', 'pi'))).not.toBeNull();
        });

        it('drops what the phone stopped wanting while it waited', () => {
            const { service, sent } = harness();
            service.registerDevice({ token: TOKA, notify: { batch: 15 } });
            service.notify(done('t0', 'a'));
            service.notify(done('t1', 'b'));
            service.registerDevice({ token: TOKA, notify: { batch: 15, level: 'needs' } });
            vi.advanceTimersByTime(15 * 60_000);
            expect(sent).toHaveLength(1);
        });

        it('leaves phones without a window alone', () => {
            const { service, sent } = harness();
            service.registerDevice({ token: TOKA });
            service.registerDevice({ token: TOKB, notify: { batch: 60 } });
            service.notify(done('t0', 'a'));
            const f = service.notify(done('t1', 'b'));
            expect(f?.notifications.map(n => n.token)).toEqual([TOKA]);
            expect(sent).toHaveLength(2);
        });
    });
});
