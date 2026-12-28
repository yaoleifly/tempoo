import dns from 'node:dns';
import { BlockList, isIP } from 'node:net';
import os from 'node:os';
import { networkFetch } from '../network';

/**
 * The web tools (WebFetch, WebSearch) open addresses a page or a search
 * result can have suggested, and nobody is asked first. So their requests
 * never go to one of Alma's own servers (its API answers every program here,
 * API keys included) or to a link-local address (cloud machines hand out
 * credentials there), and a page on the internet cannot redirect one to this
 * computer or the local network. A development server or a page on the local
 * network still opens by its own address. The Go side is
 * server-go/internal/providers/webguard.go, which also looks at the address
 * a connection really goes to; both run its testdata/web_guard.json.
 */
export const WEB_OWN = "This address is Alma's own server on this computer. The web tools do not open it.";
export const WEB_META = 'This is a link-local address, where cloud machines keep their credentials. The web tools do not open it.';
export const WEB_REDIRECT = 'The page redirects to an address on this computer or the local network. The web tools do not follow that.';

const MAX_REDIRECTS = 20;

const list = (entries: string[]) => {
    const l = new BlockList();
    for (const e of entries) {
        const [addr, bits] = e.split('/');
        const family = isIP(addr) === 6 ? 'ipv6' : 'ipv4';
        if (bits) l.addSubnet(addr, Number(bits), family);
        else l.addAddress(addr, family);
    }
    return l;
};
const META = list(['169.254.0.0/16', 'fe80::/10', 'fd00:ec2::254', 'fd20:ce::254', '100.100.100.200', '192.0.0.192', '168.63.129.16']);
const LOCAL = list(['127.0.0.0/8', '::1', '0.0.0.0', '::', '10.0.0.0/8', '172.16.0.0/12', '192.168.0.0/16', 'fc00::/7', '169.254.0.0/16', 'fe80::/10', '100.64.0.0/10']);
const SELF = list(['127.0.0.0/8', '::1', '0.0.0.0', '::']);
const META_NAMES = new Set(['metadata.google.internal', 'metadata', 'instance-data']);

/** An address without its zone, and an IPv4 one written as IPv6 as IPv4. */
const plain = (addr: string) => {
    const a = addr.split('%')[0].toLowerCase();
    const mapped = /^::ffff:(?:(\d+\.\d+\.\d+\.\d+)|([0-9a-f]{1,4}):([0-9a-f]{1,4}))$/.exec(a);
    if (!mapped) return a;
    if (mapped[1]) return mapped[1];
    const n = (parseInt(mapped[2], 16) << 16) | parseInt(mapped[3], 16);
    return [n >>> 24, (n >>> 16) & 255, (n >>> 8) & 255, n & 255].join('.');
};
const inList = (l: BlockList, addr: string) => {
    const a = plain(addr);
    return isIP(a) !== 0 && l.check(a, isIP(a) === 6 ? 'ipv6' : 'ipv4');
};

const isSelf = (addr: string) =>
    inList(SELF, addr) || Object.values(os.networkInterfaces()).some(all => all?.some(i => plain(i.address) === plain(addr)));

const portOf = (u: URL) => u.port || (u.protocol === 'https:' ? '443' : '80');

function ownPort(port: string): boolean {
    if (port === process.env.ALMA_PORT || port === process.env.ALMA_LISTEN_PORT) return true;
    try {
        return new URL(process.env.ALMA_API_URL ?? '').port === port;
    } catch {
        return false;
    }
}

export type WebLookup = (host: string) => Promise<string[]>;

/** The addresses of a name; none when nobody here knows it (a proxy may). */
const lookup: WebLookup = async host => {
    let timer: NodeJS.Timeout | undefined;
    const late = new Promise<string[]>(done => {
        timer = setTimeout(() => done([]), 3000);
    });
    const found = dns.promises.lookup(host, { all: true }).then(
        all => all.map(a => a.address),
        () => [],
    );
    return Promise.race([found, late]).finally(() => clearTimeout(timer));
};

const hostOf = (u: URL) => u.hostname.replace(/^\[|\]$/g, '').toLowerCase().replace(/\.$/, '');

async function addresses(host: string, resolve: WebLookup): Promise<string[]> {
    if (isIP(host)) return [host];
    if (host === 'localhost' || host.endsWith('.localhost')) return ['::1'];
    return resolve(host);
}

const allLocal = (all: string[]) => all.length > 0 && all.every(a => inList(LOCAL, a));

/** Why a request to u may not go out; fromPublic: a page on the internet sent it there. */
export async function webRefusal(u: URL, fromPublic: boolean, resolve: WebLookup = lookup): Promise<string | null> {
    const host = hostOf(u);
    if (META_NAMES.has(host)) return WEB_META;
    const own = ownPort(portOf(u));
    const all = await addresses(host, resolve);
    if (all.some(a => inList(META, a))) return WEB_META;
    if (own && (!all.length || all.some(isSelf))) return WEB_OWN; // unknown here: a proxy may know it as this computer
    return fromPublic && allLocal(all) ? WEB_REDIRECT : null;
}

/** Whether a page is on the internet, as far as this computer can tell. */
export const isPublicPage = async (u: URL, resolve: WebLookup = lookup) => !allLocal(await addresses(hostOf(u), resolve));

type WebInit = { headers?: Record<string, string>; redirect?: 'follow' | 'manual'; signal?: AbortSignal };

/** networkFetch for the web tools: every address, redirects included, is looked at first. */
export async function webToolFetch(url: string, init: WebInit = {}, resolve: WebLookup = lookup): Promise<Response> {
    let at = new URL(url);
    let fromPublic = false;
    let headers = init.headers;
    for (let hops = 0; ; hops++) {
        const why = await webRefusal(at, fromPublic, resolve);
        if (why) throw new Error(why);
        const response = await networkFetch(at.toString(), { ...init, headers, redirect: 'manual' });
        const location = response.status >= 300 && response.status < 400 ? response.headers.get('location') : null;
        if (init.redirect === 'manual' || !location) return response;
        await response.body?.cancel().catch(() => undefined);
        if (hops >= MAX_REDIRECTS) throw new Error('Too many redirects');
        const next = new URL(location, at);
        if (next.protocol !== 'http:' && next.protocol !== 'https:') throw new Error(`Unsupported redirect to ${next.protocol}`);
        fromPublic ||= await isPublicPage(at, resolve);
        if (next.origin !== at.origin && headers) {
            headers = Object.fromEntries(Object.entries(headers).filter(([k]) => !/^(cookie|authorization)$/i.test(k)));
        }
        at = next;
    }
}
