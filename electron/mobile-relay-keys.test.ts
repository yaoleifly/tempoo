import { describe, expect, it } from 'vitest';
import { relayKeysForMove } from './mobile-relay-keys';

const official = 'https://relay.alma.now';
const legacy = 'https://alma-relay.yetoneful.workers.dev';
const enc = (o: unknown) => Buffer.from(JSON.stringify(o)).toString('base64url');
const jwt = `${enc({ alg: 'none' })}.${enc({ email: 'me@x.test' })}.sig`;

// The same cases as server-go/internal/mobilerelay/relaykeys_test.go.
const cases: Array<
    [name: string, relay: { serverUrl?: string; registrationKey?: string; registrationKeys?: unknown }, to: string, given: string | undefined, key: string | undefined, away: Record<string, string> | undefined]
> = [
    ['same relay keeps its key', { serverUrl: 'https://a.test', registrationKey: 'ka' }, 'https://a.test', undefined, 'ka', undefined],
    ["the account's token stays with the official relay", { serverUrl: official, registrationKey: jwt }, 'https://a.test', undefined, undefined, { [official]: jwt }],
    ['a key given with the move wins', { serverUrl: official, registrationKey: jwt }, 'https://a.test', 'ka', 'ka', { [official]: jwt }],
    ['back to the official relay', { serverUrl: 'https://a.test', registrationKey: 'ka', registrationKeys: { [official]: jwt } }, official, undefined, jwt, { 'https://a.test': 'ka' }],
    ['a self-hosted key never goes to the official relay', { serverUrl: 'https://a.test', registrationKey: 'ka' }, official, undefined, undefined, { 'https://a.test': 'ka' }],
    ["the account's token, stored with a self-hosted relay before keys were kept apart", { serverUrl: 'https://a.test', registrationKey: jwt }, official, undefined, jwt, undefined],
    ['no address yet is the official relay', { registrationKey: jwt }, official, undefined, jwt, undefined],
    ['nor is the old address another relay', { serverUrl: legacy, registrationKey: jwt }, official, undefined, jwt, undefined],
    ['clearing the key', { serverUrl: 'https://a.test', registrationKey: 'ka' }, 'https://a.test', '', undefined, undefined],
    [
        'junk put away is dropped',
        { serverUrl: 'https://a.test', registrationKeys: { 'https://b.test': 7, 'https://c.test': '', 'https://d.test': 'kd' } },
        'https://a.test',
        undefined,
        undefined,
        { 'https://d.test': 'kd' },
    ],
    [
        'from one self-hosted relay to another',
        { serverUrl: 'https://a.test', registrationKey: 'ka', registrationKeys: { 'https://b.test': 'kb' } },
        'https://b.test',
        undefined,
        'kb',
        { 'https://a.test': 'ka' },
    ],
];

describe('relayKeysForMove', () => {
    it.each(cases)('%s', (_name, relay, to, given, key, away) => {
        expect(
            relayKeysForMove({
                from: relay.serverUrl ?? '',
                to,
                current: relay.registrationKey,
                given,
                stored: relay.registrationKeys,
                defaultUrl: official,
                legacyUrl: legacy,
            })
        ).toEqual({ registrationKey: key, registrationKeys: away });
    });
});
