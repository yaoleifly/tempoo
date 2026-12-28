// LAN-direct endpoint for the phone's E2E tunnel.
//
// Speaks exactly the protocol the relay bridges to MobileRelayClient: one
// WebSocket at /__alma_e2e__, handshake JSON as text messages, AEAD frames as
// binary. The handshake authenticates with the pairing connect code, so this
// listener exposes nothing to a LAN peer without the code. The phone learns
// where to find it by asking GET /__alma_lan__ over the relay tunnel.

import { execFile } from 'child_process';
import fs from 'fs';
import http from 'http';
import os from 'os';
import type { Duplex } from 'stream';
import WebSocket, { WebSocketServer } from 'ws';
import { relayLog } from './mobile-relay-log';
import { RelayE2EResponder } from './relay-e2e-responder';

export const LAN_DIRECT_PREFERRED_PORT = 23019;
const TUNNEL_PATH = '/__alma_e2e__';
const MAX_PAYLOAD = 64 * 1024 * 1024;
const MAX_CONNECTIONS = 16;
const PING_INTERVAL_MS = 20_000;
/** Same limit MobileRelayClient uses for E2E body chunks. */
const BACKPRESSURE_LIMIT = 256 * 1024;
/** "Try again later": over the connection cap. */
const CLOSE_TRY_AGAIN_LATER = 1013;

export interface LanCandidates {
    port: number;
    hosts: string[];
    /**
     * Tailscale addresses (100.64.0.0/10) and those of the user's other
     * virtual networks (EasyTier, ZeroTier, WireGuard), tried only when no
     * `hosts` entry answers: a phone away from home with Tailscale on reaches
     * the Mac straight through the tailnet, with nothing to type. Kept apart from
     * `hosts` because a proxy app on the phone (Surge, Clash) answers TCP for
     * any address; mixed in, a 100.x could win the probe race at home, fail
     * the handshake and leave the phone on the relay. Older phones ignore it.
     */
    tailnet?: string[];
}

function isPrivateIPv4(address: string): boolean {
    const [a, b] = address.split('.').map(Number);
    if (a === 10) return true;
    if (a === 172) return b >= 16 && b <= 31;
    if (a === 192) return b === 168;
    return false;
}

/**
 * Adapters a phone on the same Wi-Fi can never reach: VM host-only/NAT
 * networks, container bridges, VPN and proxy TUNs. Their addresses are
 * private too, and the phone takes the first host whose TCP probe answers; a
 * proxy app on the phone can answer for any address, so a VMware 192.168.x.1
 * won the race, its handshake failed and the phone fell back to the relay
 * while the PC sat on the same Wi-Fi (Discord: ethanhome, Windows 10).
 */
const VIRTUAL_ADAPTER =
    /vmware|vmnet|virtualbox|vboxnet|vethernet|hyper-v|wsl|docker|^br-|^veth|virbr|^lxc|^lxd|podman|cni|flannel|tailscale|zerotier|wireguard|^wg\d|mihomo|clash|^tun|^tap|^utun|easytier|^et_|^zt|^feth\d|netbird|^wt\d|nebula|bridge\d|parallels|vnic|npcap|loopback/i;

/**
 * The adapter of a network someone built to reach their own computers from
 * anywhere (EasyTier names its own et_1 on Windows, ZeroTier ztxxxx on Linux
 * and feth1234 on macOS).
 */
const MESH_ADAPTER = /tailscale|easytier|^et_|zerotier|^zt|^feth\d|netbird|^wt\d|nebula/i;

/**
 * Adapters whose name says tunnel and not whose. EasyTier is tun0 on Linux
 * and utun4 on macOS, and so are WireGuard, company VPNs and the TUN of a
 * proxy app.
 */
const TUNNEL_ADAPTER = /wireguard|^wg\d|^tun|^tap|^utun/i;

/**
 * A tunnel that carries a whole network, /24 or wider, has other computers on
 * it. A proxy's TUN is a /30 or /28 (sing-box's 172.19.0.1/30), a VPN to the
 * internet a /32.
 */
const MESH_PREFIX = 24;

type Interfaces = ReturnType<typeof os.networkInterfaces>;

/** `${hostname}.local` plus every private IPv4 of a real adapter, en0 first. Recomputed per call: DHCP moves addresses. */
export function lanHosts(hostname: string = os.hostname(), networkInterfaces: Interfaces = os.networkInterfaces()): string[] {
    const hosts: string[] = [];
    const name = hostname.replace(/\.local\.?$/i, '').split('.')[0];
    if (name) hosts.push(`${name}.local`);
    const interfaces = Object.entries(networkInterfaces).sort(([a], [b]) => (a === 'en0' ? -1 : b === 'en0' ? 1 : 0));
    const real: string[] = [];
    const virtual: string[] = [];
    for (const [adapter, addresses] of interfaces) {
        for (const info of addresses ?? []) {
            if (info.internal || info.family !== 'IPv4' || !isPrivateIPv4(info.address)) continue;
            (VIRTUAL_ADAPTER.test(adapter) ? virtual : real).push(info.address);
        }
    }
    // Only virtual adapters left (a machine on a bridged VM network): better them than nothing.
    for (const address of real.length ? real : virtual) if (!hosts.includes(address)) hosts.push(address);
    return hosts;
}

/** Tailscale's CGNAT range, 100.64.0.0/10: every tailnet node's IPv4 is in it. */
export function isTailnetIPv4(address: string): boolean {
    const [a, b] = address.split('.').map(Number);
    return a === 100 && b >= 64 && b <= 127;
}

/** This machine's tailnet IPv4 addresses, on whatever adapter carries them (utunN on macOS, tailscale0, "Tailscale"). */
export function tailnetHosts(networkInterfaces: Interfaces = os.networkInterfaces()): string[] {
    const hosts: string[] = [];
    for (const addresses of Object.values(networkInterfaces)) {
        for (const info of addresses ?? []) {
            if (info.internal || info.family !== 'IPv4' || !isTailnetIPv4(info.address)) continue;
            if (!hosts.includes(info.address)) hosts.push(info.address);
        }
    }
    return hosts;
}

/** The prefix length of a `cidr` ("10.0.0.5/24" is 24), 0 when there is none. */
function prefixOf(cidr: string | null | undefined): number {
    const bits = Number((cidr ?? '').split('/')[1] || 0);
    return Number.isInteger(bits) ? bits : 0;
}

/**
 * This computer's private addresses on the user's own virtual network
 * (EasyTier, ZeroTier, WireGuard). They are offered beside the tailnet ones,
 * for a phone on the same network through its VPN: tried only when nothing on
 * the LAN answers (X: databottle).
 */
export function meshHosts(networkInterfaces: Interfaces = os.networkInterfaces()): string[] {
    const hosts: string[] = [];
    for (const [adapter, addresses] of Object.entries(networkInterfaces)) {
        const mesh = MESH_ADAPTER.test(adapter);
        if (!mesh && !TUNNEL_ADAPTER.test(adapter)) continue;
        for (const info of addresses ?? []) {
            if (info.internal || info.family !== 'IPv4' || !isPrivateIPv4(info.address)) continue;
            const bits = prefixOf(info.cidr);
            if (!mesh && (bits < 1 || bits > MESH_PREFIX)) continue;
            if (!hosts.includes(info.address)) hosts.push(info.address);
        }
    }
    return hosts;
}

/** The tailnet addresses, then the other virtual networks' that aren't already among the LAN ones. */
export function farHosts(networkInterfaces: Interfaces = os.networkInterfaces(), lan: string[] = lanHosts(undefined, networkInterfaces)): string[] {
    return [...tailnetHosts(networkInterfaces), ...meshHosts(networkInterfaces).filter(host => !lan.includes(host))];
}

/**
 * `network.tailnetAddress`: the addresses this computer's tailnet reaches it
 * at, typed by hand, comma or space apart. A tailnet the system can't see
 * needs them: Tailscale run in user space by a proxy app (Loon, Surge) has no
 * 100.64.0.0/10 adapter to find (Discord: Wakkana). An IP or a name, never a
 * URL, a port or an IPv6 address.
 */
export function manualTailnetHosts(raw: unknown): string[] {
    if (typeof raw !== 'string') return [];
    const hosts: string[] = [];
    for (let f of raw.split(/[,;，\s]+/)) {
        f = f.replace(/^\[+|\]+$/g, '').replace(/\.$/, '');
        if (f && /^[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?$/.test(f) && !hosts.includes(f)) hosts.push(f);
    }
    return hosts;
}

export type LinuxFirewall = 'ufw' | 'firewalld';

/** `ENABLED=yes` in ufw.conf: the file is world-readable, `ufw status` needs root. */
export function ufwEnabled(conf: string): boolean {
    return /^\s*ENABLED\s*=\s*"?yes"?\s*$/im.test(conf);
}

/**
 * A Linux firewall that drops inbound connections by default, which keeps the
 * phone's LAN probe from ever reaching our port: it falls back to the relay
 * on the same Wi-Fi. Only detected, never touched: opening a port needs root.
 */
export async function detectLinuxFirewall(): Promise<LinuxFirewall | null> {
    if (process.platform !== 'linux') return null;
    try {
        if (ufwEnabled(fs.readFileSync('/etc/ufw/ufw.conf', 'utf8'))) return 'ufw';
    } catch {
        /* no ufw */
    }
    const firewalld = await new Promise<boolean>(resolve =>
        execFile('systemctl', ['is-active', '--quiet', 'firewalld'], { timeout: 3000 }, error => resolve(!error))
    );
    return firewalld ? 'firewalld' : null;
}

/** The Windows rule this app adds when the user asks to allow the phone in. */
export const WINDOWS_RULE_NAME = 'Alma LAN direct';

function psString(value: string): string {
    return `'${value.replace(/'/g, "''")}'`;
}

/**
 * PowerShell that prints `blocked` when Windows Defender Firewall drops an
 * inbound TCP connect to `port` from the current network, `unknown` when it
 * may not read the rules (only `blocked` shows the hint), `stale` when the
 * LAN gets through but our own "Alma LAN direct" rule predates the tailnet
 * (LocalSubnet only) and this machine is on one, `ok` otherwise.
 * Home Wi-Fi is often a Public network, where the default is to block, and
 * the first-run "allow access" prompt only covers Private networks (a
 * dismissed prompt even adds Block rules for the app).
 */
export function windowsFirewallCheckScript(exe: string, port: number): string {
    return `$ErrorActionPreference = 'SilentlyContinue'
$exe = ${psString(exe)}
$port = '${port}'
$cats = @(Get-NetConnectionProfile | ForEach-Object { $c = "$($_.NetworkCategory)"; if ($c -eq 'DomainAuthenticated') { 'Domain' } else { $c } })
$on = @(Get-NetFirewallProfile -PolicyStore ActiveStore | Where-Object { "$($_.Enabled)" -eq 'True' -and "$($_.DefaultInboundAction)" -ne 'Allow' } | ForEach-Object { "$($_.Name)" })
$need = @($cats | Where-Object { $on -contains $_ } | Select-Object -Unique)
if ($need.Count -eq 0) { 'ok'; exit 0 }
# Without admin rights some Windows builds deny reading the rules ("Access is
# denied"); silently that would look like "no Allow rule". Say we can't tell.
try { $null = Get-NetFirewallRule -PolicyStore ActiveStore -ErrorAction Stop | Select-Object -First 1 } catch { 'unknown'; exit 0 }
$cand = @(Get-NetFirewallApplicationFilter -PolicyStore ActiveStore | Where-Object { $_.Program -ieq $exe } | Get-NetFirewallRule -PolicyStore ActiveStore)
$cand += @(Get-NetFirewallPortFilter -PolicyStore ActiveStore | Where-Object { @($_.LocalPort) -contains $port } | Get-NetFirewallRule -PolicyStore ActiveStore)
$rules = @()
foreach ($r in $cand) {
    if ("$($r.Enabled)" -ne 'True' -or "$($r.Direction)" -ne 'Inbound') { continue }
    $pf = $r | Get-NetFirewallPortFilter
    $af = $r | Get-NetFirewallApplicationFilter
    if (@('TCP', 'Any') -notcontains "$($pf.Protocol)") { continue }
    $lp = @($pf.LocalPort)
    if ($lp -notcontains 'Any' -and $lp -notcontains $port) { continue }
    if ("$($af.Program)" -ne 'Any' -and $af.Program -ine $exe) { continue }
    $rules += $r
}
foreach ($p in $need) {
    $hit = @($rules | Where-Object { $s = "$($_.Profile)"; $s -eq 'Any' -or $s -match $p })
    $allow = @($hit | Where-Object { "$($_.Action)" -eq 'Allow' })
    $block = @($hit | Where-Object { "$($_.Action)" -eq 'Block' })
    if ($allow.Count -eq 0 -or $block.Count -gt 0) { 'blocked'; exit 0 }
}
# Our own rule from before it took the tailnet in: LocalSubnet only, so a
# phone on this Mac's tailnet is dropped while the LAN gets through.
$ts = @(Get-NetIPAddress -AddressFamily IPv4 | Where-Object { "$($_.IPAddress)" -match '^100[.](6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7])[.]' })
$own = @($rules | Where-Object { "$($_.DisplayName)" -eq ${psString(WINDOWS_RULE_NAME)} -and "$($_.Action)" -eq 'Allow' })
if ($ts.Count -gt 0 -and $own.Count -gt 0) {
    $ra = @($rules | Where-Object { "$($_.Action)" -eq 'Allow' } | Get-NetFirewallAddressFilter | ForEach-Object { @($_.RemoteAddress) })
    if (-not @($ra | Where-Object { "$_" -eq 'Any' -or "$_" -like '100.64.0.0/*' })) { 'stale'; exit 0 }
}
'ok'
`;
}

/**
 * Elevated PowerShell that lets the LAN reach Alma's port: turns off the
 * Block rules a dismissed first-run prompt left for the app and adds one
 * Allow rule, limited to TCP `port` from the local subnet and the tailnet
 * (100.64.0.0/10), on every profile.
 */
export function windowsFirewallAllowScript(exe: string, port: number): string {
    return `$ErrorActionPreference = 'Stop'
$exe = ${psString(exe)}
Get-NetFirewallApplicationFilter | Where-Object { $_.Program -ieq $exe } | Get-NetFirewallRule | Where-Object { "$($_.Direction)" -eq 'Inbound' -and "$($_.Action)" -eq 'Block' } | Disable-NetFirewallRule
Get-NetFirewallRule -DisplayName ${psString(WINDOWS_RULE_NAME)} -ErrorAction SilentlyContinue | Remove-NetFirewallRule
New-NetFirewallRule -DisplayName ${psString(WINDOWS_RULE_NAME)} -Direction Inbound -Action Allow -Protocol TCP -LocalPort ${port} -Program $exe -Profile Any -RemoteAddress LocalSubnet,100.64.0.0/10 | Out-Null
`;
}

/** The unelevated PowerShell that runs the allow script through a UAC prompt. */
export function windowsFirewallUacScript(exe: string, port: number): string {
    const inner = encodePowerShell(windowsFirewallAllowScript(exe, port));
    // Declining UAC throws in Start-Process; its message is localized, so mark it ourselves.
    return `try { $p = Start-Process -FilePath powershell.exe -Verb RunAs -Wait -PassThru -WindowStyle Hidden -ErrorAction Stop -ArgumentList '-NoProfile','-NonInteractive','-ExecutionPolicy','Bypass','-EncodedCommand','${inner}' } catch { 'ALMA_UAC_DECLINED'; exit 2 }
exit $p.ExitCode
`;
}

function encodePowerShell(script: string): string {
    return Buffer.from(script, 'utf16le').toString('base64');
}

function runPowerShell(script: string, timeoutMs: number): Promise<{ ok: boolean; stdout: string; stderr: string }> {
    return new Promise(resolve =>
        execFile(
            'powershell.exe',
            ['-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-EncodedCommand', encodePowerShell(script)],
            { timeout: timeoutMs, windowsHide: true },
            (error, stdout, stderr) => resolve({ ok: !error, stdout: String(stdout), stderr: String(stderr) })
        )
    );
}

export type WindowsFirewallState = 'ok' | 'blocked' | 'stale' | 'unknown';

export async function windowsFirewallState(exe: string, port: number): Promise<WindowsFirewallState> {
    if (process.platform !== 'win32') return 'ok';
    const result = await runPowerShell(windowsFirewallCheckScript(exe, port), 30_000);
    const last = result.stdout.trim().split(/\s+/).pop();
    return last === 'blocked' || last === 'stale' || last === 'unknown' ? last : 'ok';
}

export async function detectWindowsFirewall(exe: string, port: number): Promise<boolean> {
    return (await windowsFirewallState(exe, port)) === 'blocked';
}

/** Shows the UAC prompt; rejects when the user declines it or the rule fails. */
export async function allowThroughWindowsFirewall(exe: string, port: number): Promise<void> {
    if (process.platform !== 'win32') throw new Error('Windows only');
    const result = await runPowerShell(windowsFirewallUacScript(exe, port), 5 * 60_000);
    if (result.stdout.includes('ALMA_UAC_DECLINED')) throw new Error('cancelled');
    if (!result.ok) throw new Error('Could not add the Windows Firewall rule');
}

export type LanFirewall = LinuxFirewall | 'windows';

/** One automatic rule upgrade per process, however often LAN direct restarts. */
let staleRuleUpgradeTried = false;

/**
 * A rule from before 0.4.778 lets the LAN in but not the tailnet. It was
 * approved once already, so bring it up to date at start — one UAC prompt,
 * nothing to find in Settings. A declined prompt is remembered in
 * `declinedPath` and never asked again; the phone then keeps the relay when
 * it is away from home, as before.
 */
export async function upgradeStaleWindowsRule(
    exe: string,
    port: number,
    declinedPath: string | undefined,
    allow: (exe: string, port: number) => Promise<void> = allowThroughWindowsFirewall
): Promise<boolean> {
    if (staleRuleUpgradeTried) return false;
    staleRuleUpgradeTried = true;
    if (declinedPath && fs.existsSync(declinedPath)) return false;
    try {
        await allow(exe, port);
        console.log('[LanDirect] updated the Windows Firewall rule to let the tailnet in');
        return true;
    } catch (error) {
        console.warn('[LanDirect] could not update the Windows Firewall rule for the tailnet:', (error as Error).message);
        if ((error as Error).message === 'cancelled' && declinedPath) {
            try {
                fs.writeFileSync(declinedPath, `${new Date().toISOString()}\n`);
            } catch {
                // unwritable userData: asked again next launch, as with no marker
            }
        }
        return false;
    }
}

/** Test hook: let upgradeStaleWindowsRule run again. */
export function resetStaleRuleUpgradeForTests(): void {
    staleRuleUpgradeTried = false;
}

async function detectFirewall(port: number, declinedPath?: string): Promise<LanFirewall | null> {
    if (process.platform !== 'win32') return detectLinuxFirewall();
    let state = await windowsFirewallState(process.execPath, port);
    if (state === 'stale' && (await upgradeStaleWindowsRule(process.execPath, port, declinedPath))) {
        state = await windowsFirewallState(process.execPath, port);
    }
    return state === 'blocked' ? 'windows' : null;
}

export class LanDirectServer {
    private code: string;
    private localPort: number;
    private phoneProof: string | undefined;
    private server: http.Server | null = null;
    private wss: WebSocketServer | null = null;
    private pingTimer: ReturnType<typeof setInterval> | null = null;
    private alive = new WeakSet<WebSocket>();
    private listeningPort: number | null = null;
    private firewallFound: LanFirewall | null = null;
    /** Counts started servers: which one a go-bridge(b96) recheck was for. */
    private serverSeq = 0;

    /** Where a declined tailnet rule upgrade is remembered (upgradeStaleWindowsRule). */
    private firewallDeclinedPath: string | undefined;

    /** The tailnet addresses typed in Settings (manualTailnetHosts), offered ahead of the adapters'. */
    private typedTailnet: (() => string[]) | undefined;

    constructor(opts: { code: string; localPort: number; firewallDeclinedPath?: string; phoneProof?: string; tailnet?: () => string[] }) {
        this.code = opts.code;
        this.typedTailnet = opts.tailnet;
        this.phoneProof = opts.phoneProof;
        this.localPort = opts.localPort;
        this.firewallDeclinedPath = opts.firewallDeclinedPath;
    }

    get port(): number | null {
        return this.listeningPort;
    }

    /** The firewall seen at start, which likely blocks the phone. */
    get firewall(): LanFirewall | null {
        return this.listeningPort === null ? null : this.firewallFound;
    }

    candidates(): LanCandidates | null {
        if (this.listeningPort === null) return null;
        const hosts = lanHosts();
        const tailnet = [...(this.typedTailnet?.() ?? [])];
        for (const host of farHosts(undefined, hosts)) if (!tailnet.includes(host)) tailnet.push(host);
        return tailnet.length ? { port: this.listeningPort, hosts, tailnet } : { port: this.listeningPort, hosts };
    }

    async start(): Promise<void> {
        if (this.server) return;
        const server = http.createServer((_req, res) => {
            res.writeHead(404, { 'content-length': '0' });
            res.end();
        });
        const wss = new WebSocketServer({ noServer: true, maxPayload: MAX_PAYLOAD });
        server.on('upgrade', (req: http.IncomingMessage, socket: Duplex, head: Buffer) => {
            const path = (req.url || '').split('?')[0];
            if (path !== TUNNEL_PATH) {
                socket.destroy();
                return;
            }
            const from = req.socket.remoteAddress ?? '?';
            // ws closes on a socket error without saying which: a bare 1006
            // hid that the phone itself reset the link (iOS aborts a frozen
            // app's sockets), not the LAN or the Mac.
            const ended = { error: '' };
            socket.once('error', (error: NodeJS.ErrnoException) => (ended.error = error.code ?? error.message));
            wss.handleUpgrade(req, socket, head, ws => this.onConnection(ws, from, ended));
        });
        this.server = server;
        this.wss = wss;
        this.serverSeq += 1;

        try {
            await this.listen(server, LAN_DIRECT_PREFERRED_PORT);
        } catch (error) {
            if ((error as NodeJS.ErrnoException).code !== 'EADDRINUSE' || this.server !== server) {
                if (this.server === server) this.stop();
                throw error;
            }
            await this.listen(server, 0);
        }
        if (this.server !== server) {
            // stop() ran while we were binding.
            server.close();
            return;
        }
        const address = server.address();
        this.listeningPort = address && typeof address === 'object' ? address.port : null;
        relayLog('log', `LAN direct listening on tcp/${this.listeningPort} (${[...lanHosts(), ...farHosts()].join(', ') || 'no LAN address'})`);

        this.pingTimer = setInterval(() => {
            for (const ws of wss.clients) {
                if (!this.alive.has(ws)) {
                    ws.terminate();
                    continue;
                }
                this.alive.delete(ws);
                ws.ping();
            }
        }, PING_INTERVAL_MS);
        this.pingTimer.unref?.();

        void this.recheckFirewall();
    }

    async recheckFirewall(): Promise<LanFirewall | null> {
        const server = this.server;
        const port = this.listeningPort;
        if (!server || port === null) return null;
        const found = await detectFirewall(port, this.firewallDeclinedPath).catch(() => null);
        if (this.server !== server) return null;
        this.firewallFound = found;
        if (found) console.warn(`[LanDirect] ${found} firewall is on; the phone reaches tcp/${port} only if it is allowed`);
        return found;
    }

    /**
     * go-bridge(b96): what the Go server's lan-firewall/allow needs to run
     * allowThroughFirewall itself — the port and which server it is for.
     */
    firewallTarget(): { port: number; instance: number } | null {
        if (!this.server || this.listeningPort === null) return null;
        return { port: this.listeningPort, instance: this.serverSeq };
    }

    /** go-bridge(b96): recheckFirewall's store, for the server Go checked. */
    storeFirewall(instance: number, found: LanFirewall | null): boolean {
        if (!this.server || this.listeningPort === null || instance !== this.serverSeq) return false;
        this.firewallFound = found;
        if (found) console.warn(`[LanDirect] ${found} firewall is on; the phone reaches tcp/${this.listeningPort} only if it is allowed`);
        return true;
    }

    /** Windows: add the Allow rule (UAC prompt), then look again. */
    async allowThroughFirewall(): Promise<LanFirewall | null> {
        const port = this.listeningPort;
        if (port === null) throw new Error('LAN direct is not running');
        await allowThroughWindowsFirewall(process.execPath, port);
        return this.recheckFirewall();
    }

    stop(): void {
        if (this.pingTimer) clearInterval(this.pingTimer);
        this.pingTimer = null;
        for (const ws of this.wss?.clients ?? []) ws.terminate();
        this.wss?.close();
        this.server?.close();
        this.wss = null;
        this.server = null;
        this.listeningPort = null;
    }

    private listen(server: http.Server, port: number): Promise<void> {
        return new Promise((resolve, reject) => {
            const onError = (error: Error) => {
                server.off('listening', onListening);
                reject(error);
            };
            const onListening = () => {
                server.off('error', onError);
                resolve();
            };
            server.once('error', onError);
            server.once('listening', onListening);
            server.listen(port, '0.0.0.0');
        });
    }

    private onConnection(ws: WebSocket, from: string, ended: { error: string } = { error: '' }): void {
        // wss.clients already includes this socket.
        if ((this.wss?.clients.size ?? 0) > MAX_CONNECTIONS) {
            ws.close(CLOSE_TRY_AGAIN_LATER, 'Too many connections');
            return;
        }
        // Each phone that comes the direct road, and how long it stayed: the
        // phone's own log has its side, this one says whether it got here.
        const openedAt = Date.now();
        relayLog('log', `LAN direct: phone connected from ${from}`);
        ws.on('close', (code: number) => {
            const why = ended.error ? `, ${ended.error === 'ECONNRESET' ? 'reset by the phone' : ended.error}` : '';
            relayLog('log', `LAN direct: phone ${from} left after ${Math.round((Date.now() - openedAt) / 1000)}s (code ${code}${why})`);
        });
        this.alive.add(ws);
        ws.on('pong', () => this.alive.add(ws));

        const responder = new RelayE2EResponder({
            code: this.code,
            localPort: this.localPort,
            phoneProof: this.phoneProof,
            lan: () => this.candidates(),
            send: data => {
                if (ws.readyState !== WebSocket.OPEN) return;
                ws.send(typeof data === 'string' ? data : Buffer.from(data.buffer, data.byteOffset, data.byteLength), { binary: typeof data !== 'string' });
            },
            drain: async () => {
                while (ws.readyState === WebSocket.OPEN && ws.bufferedAmount > BACKPRESSURE_LIMIT) {
                    await new Promise(resolve => setTimeout(resolve, 10));
                }
            },
            onError: message => {
                console.error('[LanDirect] E2E tunnel error:', message);
                ws.close();
            },
        });
        ws.on('message', (data: WebSocket.RawData, isBinary: boolean) => {
            if (!isBinary) {
                responder.onMessage(data.toString());
                return;
            }
            const buffer = Array.isArray(data) ? Buffer.concat(data) : Buffer.isBuffer(data) ? data : Buffer.from(data);
            responder.onMessage(new Uint8Array(buffer.buffer, buffer.byteOffset, buffer.byteLength));
        });
        ws.on('close', () => responder.destroy());
        ws.on('error', () => responder.destroy());
    }
}
