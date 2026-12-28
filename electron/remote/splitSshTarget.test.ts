import { describe, expect, it } from 'vitest';
import { isSshFlag, splitSshTarget } from './sshConfig';

// An frp-mapped SSH written "user@host:port" reached ssh as one host name
// (Discord: Malpl3nalnk).
describe('splitSshTarget', () => {
    it.each([
        ['root@112.17.30.180:6022', 'root@112.17.30.180', 6022],
        ['me@frp-tip.com:20022', 'me@frp-tip.com', 20022],
        ['ssh://me@frp-tip.com:20022/', 'me@frp-tip.com', 20022],
        ['me@[2001:db8::1]:2222', 'me@2001:db8::1', 2222],
        ['me@2001:db8::1:22', 'me@2001:db8::1:22', undefined],
        ['me@host', 'me@host', undefined],
        ['my-alias', 'my-alias', undefined],
        ['me@host:99999', 'me@host:99999', undefined],
    ])('%s', (input, target, port) => {
        expect(splitSshTarget(input)).toEqual(port === undefined ? { target } : { target, port });
    });
});

describe('isSshFlag', () => {
    it.each(['-oProxyCommand=x', ' -Fconf', 'ssh://-oProxyCommand=x', '-J me@box'])('%s is no computer', t => {
        expect(isSshFlag(t)).toBe(true);
    });
    it.each(['box', 'me@my-box', 'my-box:2222', 'ssh://me@box/', 'me@[::1]:22'])('%s is one', t => {
        expect(isSshFlag(t)).toBe(false);
    });
});
