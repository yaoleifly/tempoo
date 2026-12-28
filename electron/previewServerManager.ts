import { spawn, ChildProcess } from 'node:child_process';
import { isPathWithin, realPathWithin } from './pathContainment';
import { previewRequest } from './origin-guard';
import fs from 'node:fs';
import path from 'node:path';
import net from 'node:net';
import http from 'node:http';
import type { PreviewProjectType, PreviewServerStatus } from './database-schema';
import { bunUnsupportedReason, resolveBunPath } from './bunPath';
import { execOnHost, buildSshArgs, getRemoteHost } from './remote/remoteHostService';
import { shq, remoteCdExpr } from './remote/sshConfig';
import { appendPreviewLog } from './previewLog';

const DEPENDENCY_INSTALL_TIMEOUT_MS = 120_000;

// Strip ANSI escape codes from string
function stripAnsi(str: string): string {
    // eslint-disable-next-line no-control-regex
    return str.replace(/\x1B(?:[@-Z\\-_]|\[[0-?]*[ -/]*[@-~])/g, '');
}

export interface ProjectConfig {
    type: PreviewProjectType;
    command: string;
    args: string[];
    readyPattern: RegExp;
    defaultPort: number;
    /** If true, use built-in server instead of spawning external process */
    useBuiltIn?: boolean;
    /** If true, requires Bun runtime (will auto-install if not found) */
    needsBun?: boolean;
    /** Available HTML files for static projects */
    htmlFiles?: string[];
}

export interface PreviewServerInfo {
    workspaceId: string;
    workspacePath: string;
    port: number;
    url: string;
    projectType: PreviewProjectType;
    command: string;
    pid: number | null;
    status: PreviewServerStatus;
    lastError?: string;
    /** Real-time log output during install/start */
    logOutput?: string;
}

type PreviewServerCallback = (info: PreviewServerInfo) => void;

interface ServerInstance {
    process?: ChildProcess;
    httpServer?: http.Server;
    info: PreviewServerInfo;
}

export class PreviewServerManager {
    private servers = new Map<string, ServerInstance>();
    private callbacks = new Set<PreviewServerCallback>();

    /**
     * Recursively find all HTML files in a directory
     */
    private findHtmlFiles(dirPath: string, basePath: string = dirPath, maxDepth: number = 3): string[] {
        const htmlFiles: string[] = [];
        const currentDepth = dirPath.split(path.sep).length - basePath.split(path.sep).length;

        if (currentDepth >= maxDepth) return htmlFiles;

        try {
            const entries = fs.readdirSync(dirPath, { withFileTypes: true });
            for (const entry of entries) {
                const fullPath = path.join(dirPath, entry.name);
                if (entry.isDirectory() && !entry.name.startsWith('.') && entry.name !== 'node_modules') {
                    htmlFiles.push(...this.findHtmlFiles(fullPath, basePath, maxDepth));
                } else if (entry.isFile() && (entry.name.endsWith('.html') || entry.name.endsWith('.htm'))) {
                    // Return relative path from workspace root
                    const relativePath = path.relative(basePath, fullPath);
                    htmlFiles.push(relativePath);
                }
            }
        } catch (e) {
            console.error(`Error reading directory ${dirPath}:`, e);
        }

        return htmlFiles;
    }

    detectProjectType(workspacePath: string): ProjectConfig {
        const packageJsonPath = path.join(workspacePath, 'package.json');

        // Check package.json for project type (bun will be auto-installed if needed)
        if (fs.existsSync(packageJsonPath)) {
            try {
                const packageJson = JSON.parse(fs.readFileSync(packageJsonPath, 'utf8'));
                const deps = { ...packageJson.dependencies, ...packageJson.devDependencies };

                // Check for Vite - use Bun to run it
                if (deps?.vite) {
                    return {
                        type: 'bun-vite',
                        command: 'bun', // Will be resolved to actual path later
                        args: ['run', 'vite', '--port'],
                        readyPattern: /Local:\s+http:\/\/localhost:(\d+)/,
                        defaultPort: 5173,
                        needsBun: true,
                    };
                }

                // Check for generic dev script - use Bun to run it
                if (packageJson.scripts?.dev) {
                    return {
                        type: 'bun-dev',
                        command: 'bun', // Will be resolved to actual path later
                        args: ['run', 'dev', '--port'],
                        readyPattern: /localhost:(\d+)|http:\/\/[\w.]+:(\d+)/,
                        defaultPort: 3000,
                        needsBun: true,
                    };
                }
            } catch (e) {
                console.error('Failed to parse package.json:', e);
            }
        }

        // Check for static HTML - use built-in server
        // Find all HTML files in workspace
        const htmlFiles = this.findHtmlFiles(workspacePath);
        const hasIndexHtml = fs.existsSync(path.join(workspacePath, 'index.html'));

        if (hasIndexHtml || htmlFiles.length > 0) {
            return {
                type: 'static',
                command: '',
                args: [],
                readyPattern: /^$/,
                defaultPort: 3000,
                useBuiltIn: true,
                htmlFiles,
            };
        }

        return {
            type: 'unknown',
            command: '',
            args: [],
            readyPattern: /^$/,
            defaultPort: 3000,
        };
    }

    async findAvailablePort(startPort: number): Promise<number> {
        // Check if port is available on a specific host
        const isPortAvailableOnHost = (port: number, host: string): Promise<boolean> => {
            return new Promise(resolve => {
                const server = net.createServer();
                server.once('error', () => resolve(false));
                server.once('listening', () => {
                    server.close();
                    resolve(true);
                });
                server.listen(port, host);
            });
        };

        // Check both IPv4 and IPv6 to avoid conflicts
        const isPortAvailable = async (port: number): Promise<boolean> => {
            // Check IPv4 loopback
            const ipv4Available = await isPortAvailableOnHost(port, '127.0.0.1');
            if (!ipv4Available) return false;

            // Check IPv6 loopback (if supported)
            try {
                const ipv6Available = await isPortAvailableOnHost(port, '::1');
                if (!ipv6Available) return false;
            } catch {
                // IPv6 might not be supported, that's OK
            }

            // Also check 0.0.0.0 (all IPv4 interfaces) to catch processes binding to all interfaces
            const allInterfacesAvailable = await isPortAvailableOnHost(port, '0.0.0.0');
            if (!allInterfacesAvailable) return false;

            return true;
        };

        let port = startPort;
        while (port < startPort + 100) {
            if (await isPortAvailable(port)) {
                return port;
            }
            port++;
        }
        throw new Error('No available port found');
    }

    /**
     * Script to inject into HTML files to prevent arrow key scrolling (for games)
     */
    private static readonly ANTI_SCROLL_SCRIPT = `<script>
(function(){
    var keys={ArrowUp:1,ArrowDown:1,ArrowLeft:1,ArrowRight:1,' ':1};
    window.addEventListener('keydown',function(e){
        if(keys[e.key]&&!e.ctrlKey&&!e.metaKey&&!e.altKey){
            var t=e.target;
            if(t.tagName!=='INPUT'&&t.tagName!=='TEXTAREA'&&!t.isContentEditable){
                e.preventDefault();
            }
        }
    },{capture:true});
})();
</script>`;

    /**
     * Inject anti-scroll script into HTML content
     */
    private injectAntiScrollScript(html: string): string {
        // Try to inject before </head>
        if (html.includes('</head>')) {
            return html.replace('</head>', PreviewServerManager.ANTI_SCROLL_SCRIPT + '</head>');
        }
        // Fallback: inject at the beginning of <body>
        if (html.includes('<body')) {
            return html.replace(/<body([^>]*)>/, '<body$1>' + PreviewServerManager.ANTI_SCROLL_SCRIPT);
        }
        // Last resort: prepend to the document
        return PreviewServerManager.ANTI_SCROLL_SCRIPT + html;
    }

    /**
     * Built-in static file server using Node.js http module
     * No external dependencies required
     * @param entryFile Optional entry file path (relative to workspace) to use instead of index.html
     */
    private startBuiltInStaticServer(workspaceId: string, workspacePath: string, port: number, entryFile?: string): Promise<PreviewServerInfo> {
        const info: PreviewServerInfo = {
            workspaceId,
            workspacePath,
            port,
            // Open the entry at its own path, not at "/": a page in a subfolder
            // links its stylesheets and scripts relative to that folder.
            url: entryFile ? `http://localhost:${port}/${entryFile.split('/').map(encodeURIComponent).join('/')}` : `http://localhost:${port}`,
            projectType: 'static',
            command: 'built-in static server',
            pid: null,
            status: 'starting',
        };

        this.notifyCallbacks(info);

        return new Promise((resolve, reject) => {
            const mimeTypes: Record<string, string> = {
                '.html': 'text/html',
                '.htm': 'text/html',
                '.css': 'text/css',
                '.js': 'text/javascript',
                '.mjs': 'text/javascript',
                '.json': 'application/json',
                '.png': 'image/png',
                '.jpg': 'image/jpeg',
                '.jpeg': 'image/jpeg',
                '.gif': 'image/gif',
                '.svg': 'image/svg+xml',
                '.ico': 'image/x-icon',
                '.webp': 'image/webp',
                '.woff': 'font/woff',
                '.woff2': 'font/woff2',
                '.ttf': 'font/ttf',
                '.eot': 'application/vnd.ms-fontobject',
                '.otf': 'font/otf',
                '.mp4': 'video/mp4',
                '.webm': 'video/webm',
                '.mp3': 'audio/mpeg',
                '.wav': 'audio/wav',
                '.pdf': 'application/pdf',
                '.txt': 'text/plain',
                '.xml': 'application/xml',
                '.wasm': 'application/wasm',
            };

            const server = http.createServer((req, res) => {
                // Only a page on this computer may read the folder
                const { ok, cors } = previewRequest(req.headers);
                if (!ok) {
                    res.writeHead(403);
                    res.end('Forbidden');
                    return;
                }
                res.setHeader('Vary', 'Origin');
                if (cors) {
                    res.setHeader('Access-Control-Allow-Origin', cors);
                    res.setHeader('Access-Control-Allow-Methods', 'GET, HEAD, OPTIONS');
                    res.setHeader('Access-Control-Allow-Headers', '*');
                }

                // Handle preflight
                if (req.method === 'OPTIONS') {
                    res.writeHead(204);
                    res.end();
                    return;
                }

                try {
                    let urlPath = req.url || '/';

                    // Remove query string
                    const queryIndex = urlPath.indexOf('?');
                    if (queryIndex !== -1) {
                        urlPath = urlPath.substring(0, queryIndex);
                    }

                    // Decode URL and normalize path
                    try {
                        urlPath = decodeURIComponent(urlPath);
                    } catch {
                        res.writeHead(400);
                        res.end('Bad Request');
                        return;
                    }

                    if (urlPath === '/') {
                        urlPath = entryFile ? `/${entryFile}` : '/index.html';
                    }

                    // Security: prevent directory traversal
                    const safePath = path.normalize(urlPath).replace(/^(\.\.(\/|\\|$))+/, '');
                    const filePath = path.join(workspacePath, safePath);

                    // Ensure the file is within the workspace
                    const resolvedWorkspace = path.resolve(workspacePath);
                    const resolvedFile = path.resolve(filePath);
                    // ...and that no link in it leads out
                    if (
                        !isPathWithin(resolvedWorkspace, resolvedFile) ||
                        (!filePath.includes('\0') && !realPathWithin(resolvedWorkspace, resolvedFile))
                    ) {
                        res.writeHead(403);
                        res.end('Forbidden');
                        return;
                    }

                    fs.stat(filePath, (err, stats) => {
                        if (err || !stats.isFile()) {
                            // Try entry file or index.html for SPA support
                            const fallbackFile = entryFile || 'index.html';
                            const indexPath = path.join(workspacePath, fallbackFile);
                            if (!realPathWithin(resolvedWorkspace, path.resolve(indexPath))) {
                                res.writeHead(403);
                                res.end('Forbidden');
                                return;
                            }
                            fs.readFile(indexPath, 'utf-8', (indexErr, data) => {
                                if (indexErr) {
                                    res.writeHead(404, { 'Content-Type': 'text/plain' });
                                    res.end('Not Found');
                                } else {
                                    // Inject anti-scroll script into HTML
                                    const injectedHtml = this.injectAntiScrollScript(data);
                                    res.writeHead(200, {
                                        'Content-Type': 'text/html; charset=utf-8',
                                        'Cache-Control': 'no-cache',
                                    });
                                    res.end(injectedHtml);
                                }
                            });
                            return;
                        }

                        const ext = path.extname(filePath).toLowerCase();
                        const contentType = mimeTypes[ext] || 'application/octet-stream';
                        const isHtml = ext === '.html' || ext === '.htm';

                        fs.readFile(filePath, isHtml ? 'utf-8' : undefined, (readErr, data) => {
                            if (readErr) {
                                res.writeHead(500, { 'Content-Type': 'text/plain' });
                                res.end('Internal Server Error');
                                return;
                            }

                            // Inject anti-scroll script into HTML files
                            const responseData = isHtml ? this.injectAntiScrollScript(data as string) : data;

                            res.writeHead(200, {
                                'Content-Type': contentType,
                                'Cache-Control': 'no-cache',
                            });
                            res.end(responseData);
                        });
                    });
                } catch (e) {
                    console.error(`[Preview ${workspaceId}] Request error:`, e);
                    res.writeHead(500, { 'Content-Type': 'text/plain' });
                    res.end('Internal Server Error');
                }
            });

            server.on('error', (error: NodeJS.ErrnoException) => {
                console.error(`[Preview ${workspaceId}] Server error:`, error);
                info.status = 'error';
                info.lastError = error.message;
                this.notifyCallbacks(info);
                reject(error);
            });

            // Keep track of active connections for debugging
            server.on('connection', socket => {
                console.log(`[Preview ${workspaceId}] New connection from ${socket.remoteAddress}`);
            });

            // Use 127.0.0.1 explicitly to ensure IPv4 (consistent with findAvailablePort)
            server.listen(port, '127.0.0.1', () => {
                const address = server.address();
                console.log(`[Preview ${workspaceId}] Server listening on:`, address);
                console.log(`[Preview ${workspaceId}] Serving files from: ${workspacePath}`);

                // Verify entry file exists
                const targetFile = entryFile || 'index.html';
                const indexPath = path.join(workspacePath, targetFile);
                if (fs.existsSync(indexPath)) {
                    console.log(`[Preview ${workspaceId}] ${targetFile} found at: ${indexPath}`);
                } else {
                    console.warn(`[Preview ${workspaceId}] Warning: ${targetFile} not found at: ${indexPath}`);
                }

                info.status = 'running';
                this.servers.set(workspaceId, { httpServer: server, info });
                this.notifyCallbacks(info);
                console.log(`[Preview ${workspaceId}] Built-in static server running at http://localhost:${port}`);
                resolve(info);
            });
        });
    }

    /**
     * Ensure bundled Bun binary is available
     */
    private ensureBunInstalled(): string {
        const bunPath = resolveBunPath();
        if (!bunPath) {
            throw new Error(bunUnsupportedReason() ?? 'Bundled Bun binary not found');
        }
        return bunPath;
    }

    /**
     * Run bun install to ensure dependencies are up-to-date
     */
    private async ensureDependenciesInstalled(workspaceId: string, workspacePath: string, info: PreviewServerInfo): Promise<void> {
        const packageJsonPath = path.join(workspacePath, 'package.json');

        // Run bun install if package.json exists (always run to ensure deps are up-to-date)
        if (fs.existsSync(packageJsonPath)) {
            const bunPath = this.ensureBunInstalled();

            console.log(`[Preview ${workspaceId}] Installing dependencies with bun...`);

            // Update status to installing
            info.status = 'installing';
            info.logOutput = 'Installing dependencies...\n';
            this.notifyCallbacks(info);

            return new Promise((resolve, reject) => {
                const child = spawn(bunPath, ['install'], {
                    cwd: workspacePath,
                    stdio: ['pipe', 'pipe', 'pipe'],
                });

                let stderr = '';
                let settled = false;
                const finish = (error?: Error) => {
                    if (settled) return;
                    settled = true;
                    clearTimeout(timeout);
                    if (error) reject(error);
                    else resolve();
                };
                const timeout = setTimeout(() => {
                    child.kill('SIGTERM');
                    finish(new Error(`Dependency installation timed out after ${DEPENDENCY_INSTALL_TIMEOUT_MS / 1000}s`));
                }, DEPENDENCY_INSTALL_TIMEOUT_MS);

                child.stdout?.on('data', (data: Buffer) => {
                    const output = data.toString();
                    console.log(`[Preview ${workspaceId}] bun install:`, output.trim());
                    info.logOutput = appendPreviewLog(info.logOutput, output);
                    this.notifyCallbacks(info);
                });

                child.stderr?.on('data', (data: Buffer) => {
                    const output = data.toString();
                    stderr = appendPreviewLog(stderr, output, 4_000);
                    console.log(`[Preview ${workspaceId}] bun install stderr:`, output.trim());
                    info.logOutput = appendPreviewLog(info.logOutput, output);
                    this.notifyCallbacks(info);
                });

                child.on('error', error => {
                    finish(new Error(`Failed to run bun install: ${error.message}`));
                });

                child.on('exit', code => {
                    if (code === 0) {
                        console.log(`[Preview ${workspaceId}] Dependencies installed successfully`);
                        info.logOutput = appendPreviewLog(info.logOutput, '\nDependencies installed successfully!\n');
                        this.notifyCallbacks(info);
                        finish();
                    } else {
                        finish(new Error(`bun install failed with code ${code}: ${stderr.slice(-4_000)}`));
                    }
                });
            });
        }
    }

    /**
     * Get available HTML files for a workspace
     */
    getHtmlFiles(workspacePath: string): string[] {
        return this.findHtmlFiles(workspacePath);
    }

    /**
     * Probe a REMOTE workspace for its project type in one ssh round trip:
     * package.json (vite / dev script), index.html (static via python3), and
     * which package manager's lockfile is present.
     */
    async detectRemoteProjectType(
        hostId: string,
        workspacePath: string,
        options: { entryFile?: string; staticOnly?: boolean } = {}
    ): Promise<ProjectConfig & { remoteCommand?: string }> {
        const probeScript = [
            `${remoteCdExpr(workspacePath)} || exit 96`,
            `if [ -f package.json ]; then echo __ALMA_PKG__; cat package.json; echo __ALMA_PKG_END__; fi`,
            `[ -f index.html ] && echo __ALMA_INDEX__`,
            `[ -f pnpm-lock.yaml ] && echo __ALMA_PM_pnpm__`,
            `[ -f yarn.lock ] && echo __ALMA_PM_yarn__`,
            `{ [ -f bun.lockb ] || [ -f bun.lock ]; } && echo __ALMA_PM_bun__`,
            `command -v python3 >/dev/null 2>&1 && echo __ALMA_PY3__`,
            `exit 0`,
        ].join('\n');
        const probe = await execOnHost(hostId, probeScript, { timeoutMs: 20_000 });
        if (probe.exitCode === 96) {
            throw new Error(`Workspace directory not found on remote host: ${workspacePath}`);
        }
        const out = probe.stdout;
        const pm = out.includes('__ALMA_PM_pnpm__') ? 'pnpm' : out.includes('__ALMA_PM_yarn__') ? 'yarn' : out.includes('__ALMA_PM_bun__') ? 'bun' : 'npm';

        let pkg: { dependencies?: Record<string, string>; devDependencies?: Record<string, string>; scripts?: Record<string, string> } | null = null;
        const pkgMatch = out.match(/__ALMA_PKG__\n([\s\S]*?)\n?__ALMA_PKG_END__/);
        if (pkgMatch) {
            try {
                pkg = JSON.parse(pkgMatch[1]);
            } catch {
                /* malformed package.json — fall through */
            }
        }

        const staticServer: ProjectConfig & { remoteCommand?: string } = {
            type: 'static',
            command: 'python3 -m http.server',
            args: [],
            readyPattern: /Serving HTTP/,
            defaultPort: 3000,
            remoteCommand: 'python3 -u -m http.server __PORT__ --bind 127.0.0.1',
        };
        const hasPy3 = out.includes('__ALMA_PY3__');
        // A chosen HTML file is previewable on its own: python3 serves the
        // workspace and the tab opens that file, no root index.html needed.
        if (options.staticOnly && hasPy3) return staticServer;

        const deps = { ...pkg?.dependencies, ...pkg?.devDependencies };
        if (deps?.vite) {
            const runner = pm === 'pnpm' ? 'pnpm exec vite' : pm === 'yarn' ? 'yarn vite' : pm === 'bun' ? 'bun x vite' : 'npx --no-install vite';
            return {
                type: 'bun-vite',
                command: runner,
                args: [],
                readyPattern: /Local:\s+http:\/\/localhost:(\d+)|Local:\s+http:\/\/127\.0\.0\.1:(\d+)/,
                defaultPort: 5173,
                remoteCommand: `${runner} --port __PORT__ --host 127.0.0.1`,
            };
        }
        if (pkg?.scripts?.dev) {
            const runCmd = pm === 'yarn' ? 'yarn dev --port __PORT__' : pm === 'bun' ? 'bun run dev --port __PORT__' : `${pm} run dev -- --port __PORT__`;
            return {
                type: 'bun-dev',
                command: runCmd,
                args: [],
                readyPattern: /localhost:(\d+)|http:\/\/[\w.]+:(\d+)/,
                defaultPort: 3000,
                remoteCommand: runCmd,
            };
        }
        if ((out.includes('__ALMA_INDEX__') || options.entryFile) && hasPy3) return staticServer;
        return {
            type: 'unknown',
            command: '',
            args: [],
            readyPattern: /^$/,
            defaultPort: 3000,
        };
    }

    /**
     * Start a preview for a REMOTE workspace: the dev server runs ON the host,
     * and the same `ssh` child that launched it carries a `-L` port forward, so
     * the local Preview tab talks to http://localhost:<port> exactly like a
     * local project. `-tt` forces a remote tty so killing the local ssh HUPs
     * the remote server instead of orphaning it.
     */
    async startRemoteServer(
        workspaceId: string,
        workspacePath: string,
        hostId: string,
        entryFile?: string,
        options: { staticOnly?: boolean } = {}
    ): Promise<PreviewServerInfo> {
        if (this.servers.has(workspaceId)) {
            await this.stopServer(workspaceId);
        }

        const host = getRemoteHost(hostId);
        const config = await this.detectRemoteProjectType(hostId, workspacePath, { entryFile, staticOnly: options.staticOnly });

        if (config.type === 'unknown' || !config.remoteCommand) {
            const info: PreviewServerInfo = {
                workspaceId,
                workspacePath,
                port: 0,
                url: '',
                projectType: 'unknown',
                command: '',
                pid: null,
                status: 'error',
                lastError:
                    'Could not detect a previewable project on the remote host. Needs a package.json with vite / a dev script (dependencies installed), or an HTML file plus python3.',
            };
            this.notifyCallbacks(info);
            throw new Error(info.lastError);
        }

        const localPort = await this.findAvailablePort(config.defaultPort);
        // The remote port only needs to dodge collisions on the host; a random
        // high port is fine — a bind failure surfaces in the streamed log.
        const remotePort = 20000 + Math.floor(Math.random() * 20000);
        const remoteCommand = config.remoteCommand.split('__PORT__').join(String(remotePort));

        const info: PreviewServerInfo = {
            workspaceId,
            workspacePath,
            port: localPort,
            // A static server opens the chosen file at its own path, as the
            // local built-in server does.
            url:
                config.type === 'static' && entryFile
                    ? `http://localhost:${localPort}/${entryFile.split('/').map(encodeURIComponent).join('/')}`
                    : `http://localhost:${localPort}`,
            projectType: config.type,
            command: `${remoteCommand} (on ${host.name}, forwarded ${localPort} ← ${remotePort})`,
            pid: null,
            status: 'starting',
        };
        this.notifyCallbacks(info);

        const remoteScript = `export PORT=${remotePort} CI=true BROWSER=none; ${remoteCdExpr(workspacePath)} || { echo "workspace missing" >&2; exit 96; }; exec sh -lc ${shq(remoteCommand)}`;

        return new Promise((resolve, reject) => {
            const child = spawn(
                'ssh',
                [...buildSshArgs(host), '-tt', '-L', `${localPort}:127.0.0.1:${remotePort}`, host.sshTarget, `sh -c ${shq(remoteScript)}`],
                {
                    stdio: ['pipe', 'pipe', 'pipe'],
                    windowsHide: true,
                    detached: process.platform !== 'win32',
                }
            );
            child.stdin?.end();

            info.pid = child.pid || null;
            this.servers.set(workspaceId, { process: child, info });

            const timeout = setTimeout(() => {
                if (serverReady) return;
                info.status = 'error';
                info.lastError = 'Server start timeout (60s)';
                this.notifyCallbacks(info);
                try {
                    if (child.pid && process.platform !== 'win32') process.kill(-child.pid, 'SIGTERM');
                } catch {
                    child.kill('SIGTERM');
                }
                this.servers.delete(workspaceId);
                reject(new Error(info.lastError));
            }, 60000);

            let serverReady = false;

            const checkOutput = (data: Buffer) => {
                const cleanOutput = stripAnsi(data.toString()).replace(/\r/g, '');
                console.log(`[Preview ${workspaceId} @${host.name}]`, cleanOutput);

                if (!serverReady) {
                    info.logOutput = appendPreviewLog(info.logOutput, cleanOutput);
                    this.notifyCallbacks(info);
                }

                // Ready when the pattern matches — but the URL stays the LOCAL
                // forwarded port; the port in the remote output is the host's.
                if (!serverReady && config.readyPattern.test(cleanOutput)) {
                    serverReady = true;
                    clearTimeout(timeout);
                    info.status = 'running';
                    info.logOutput = undefined;
                    this.notifyCallbacks(info);
                    resolve(info);
                }
            };

            child.stdout?.on('data', checkOutput);
            child.stderr?.on('data', checkOutput);

            child.on('error', error => {
                clearTimeout(timeout);
                info.status = 'error';
                info.lastError = error.message;
                this.notifyCallbacks(info);
                reject(error);
            });

            child.on('exit', code => {
                clearTimeout(timeout);
                if (info.status !== 'running') {
                    info.status = 'error';
                    info.lastError = `Remote preview exited with code ${code}${info.logOutput ? `\n${info.logOutput.slice(-500)}` : ''}`;
                    this.notifyCallbacks(info);
                    reject(new Error(info.lastError));
                } else {
                    info.status = 'stopped';
                    this.notifyCallbacks(info);
                }
                this.servers.delete(workspaceId);
            });
        });
    }

    async startServer(workspaceId: string, workspacePath: string, entryFile?: string, options: { staticOnly?: boolean } = {}): Promise<PreviewServerInfo> {
        // Stop existing server if any
        if (this.servers.has(workspaceId)) {
            await this.stopServer(workspaceId);
        }

        // One HTML file opened from the file preview: serve the folder as-is,
        // whatever kind of project it sits in (a dev server would ignore the entry).
        if (options.staticOnly && entryFile) {
            const port = await this.findAvailablePort(3000);
            return this.startBuiltInStaticServer(workspaceId, workspacePath, port, entryFile);
        }

        const config = this.detectProjectType(workspacePath);

        if (config.type === 'unknown') {
            const info: PreviewServerInfo = {
                workspaceId,
                workspacePath,
                port: 0,
                url: '',
                projectType: 'unknown',
                command: '',
                pid: null,
                status: 'error',
                lastError: 'Could not detect project type. Ensure you have a package.json with dependencies installed, or an index.html file.',
            };
            this.notifyCallbacks(info);
            throw new Error(info.lastError);
        }

        const port = await this.findAvailablePort(config.defaultPort);

        // Use built-in server for static files
        if (config.useBuiltIn) {
            return this.startBuiltInStaticServer(workspaceId, workspacePath, port, entryFile);
        }

        const fullArgs = [...config.args, String(port)];

        // Resolve actual command (bun path if needsBun)
        let actualCommand = config.command;

        const info: PreviewServerInfo = {
            workspaceId,
            workspacePath,
            port,
            url: `http://localhost:${port}`,
            projectType: config.type,
            command: `${config.command} ${fullArgs.join(' ')}`,
            pid: null,
            status: 'starting',
        };

        // Ensure Bun is installed if project needs it
        if (config.needsBun) {
            try {
                actualCommand = this.ensureBunInstalled();
                info.command = `${actualCommand} ${fullArgs.join(' ')}`;
            } catch (error) {
                info.status = 'error';
                info.lastError = error instanceof Error ? error.message : 'Failed to install Bun';
                this.notifyCallbacks(info);
                throw error;
            }
        }

        // Auto-install dependencies if needed (for bun-vite, bun-dev projects)
        try {
            await this.ensureDependenciesInstalled(workspaceId, workspacePath, info);
        } catch (error) {
            info.status = 'error';
            info.lastError = error instanceof Error ? error.message : 'Failed to install dependencies';
            this.notifyCallbacks(info);
            throw error;
        }

        this.notifyCallbacks(info);

        return new Promise((resolve, reject) => {
            const env = {
                ...process.env,
                PORT: String(port),
                BROWSER: 'none', // Prevent CRA from opening browser
                CI: 'true', // Suppress some prompts
            };

            const child = spawn(actualCommand, fullArgs, {
                cwd: workspacePath,
                env,
                shell: true,
                stdio: ['pipe', 'pipe', 'pipe'],
                detached: process.platform !== 'win32', // Create process group on Unix for proper cleanup
            });

            info.pid = child.pid || null;
            this.servers.set(workspaceId, { process: child, info });

            const timeout = setTimeout(() => {
                if (serverReady) return;
                info.status = 'error';
                info.lastError = 'Server start timeout (60s)';
                this.notifyCallbacks(info);
                try {
                    if (child.pid && process.platform !== 'win32') process.kill(-child.pid, 'SIGTERM');
                } catch {
                    child.kill('SIGTERM');
                }
                this.servers.delete(workspaceId);
                reject(new Error(info.lastError));
            }, 60000);

            let serverReady = false;

            const checkOutput = (data: Buffer) => {
                const output = data.toString();
                const cleanOutput = stripAnsi(output);
                console.log(`[Preview ${workspaceId}]`, cleanOutput);

                // Update log output and notify (only during startup)
                if (!serverReady) {
                    info.logOutput = appendPreviewLog(info.logOutput, cleanOutput);
                    this.notifyCallbacks(info);
                }

                // Check if server is ready (match against clean output without ANSI codes)
                const match = cleanOutput.match(config.readyPattern);
                if (match && !serverReady) {
                    serverReady = true;
                    clearTimeout(timeout);
                    // Extract port from regex match if available
                    const matchedPort = match[1] || match[2];
                    if (matchedPort) {
                        info.port = parseInt(matchedPort, 10);
                        info.url = `http://localhost:${info.port}`;
                    }
                    info.status = 'running';
                    info.logOutput = undefined; // Clear log output once running
                    this.notifyCallbacks(info);
                    resolve(info);
                }
            };

            child.stdout?.on('data', checkOutput);
            child.stderr?.on('data', checkOutput);

            child.on('error', error => {
                clearTimeout(timeout);
                info.status = 'error';
                info.lastError = error.message;
                this.notifyCallbacks(info);
                reject(error);
            });

            child.on('exit', code => {
                clearTimeout(timeout);
                if (info.status !== 'running') {
                    info.status = 'error';
                    info.lastError = `Process exited with code ${code}`;
                    this.notifyCallbacks(info);
                    reject(new Error(info.lastError));
                } else {
                    info.status = 'stopped';
                    this.notifyCallbacks(info);
                }
                this.servers.delete(workspaceId);
            });
        });
    }

    async stopServer(workspaceId: string): Promise<boolean> {
        const server = this.servers.get(workspaceId);
        if (!server) {
            return false;
        }

        const { process: child, httpServer, info } = server;

        // Handle built-in HTTP server
        if (httpServer) {
            return new Promise(resolve => {
                httpServer.close(() => {
                    info.status = 'stopped';
                    this.notifyCallbacks(info);
                    this.servers.delete(workspaceId);
                    console.log(`[Preview ${workspaceId}] Built-in static server stopped`);
                    resolve(true);
                });
            });
        }

        // Handle spawned process
        if (child) {
            return new Promise(resolve => {
                // Kill the process tree
                if (child.pid) {
                    try {
                        // On Windows, use taskkill; on Unix, kill the process group
                        if (process.platform === 'win32') {
                            spawn('taskkill', ['/pid', String(child.pid), '/f', '/t']);
                        } else {
                            process.kill(-child.pid, 'SIGTERM');
                        }
                    } catch (e) {
                        // Process might already be dead
                        console.error('Error killing preview server:', e);
                    }
                }

                child.kill('SIGTERM');

                // Force kill after timeout
                const forceKillTimeout = setTimeout(() => {
                    child.kill('SIGKILL');
                }, 5000);

                child.once('exit', () => {
                    clearTimeout(forceKillTimeout);
                    info.status = 'stopped';
                    info.pid = null;
                    this.notifyCallbacks(info);
                    this.servers.delete(workspaceId);
                    resolve(true);
                });
            });
        }

        return false;
    }

    getServerInfo(workspaceId: string): PreviewServerInfo | undefined {
        return this.servers.get(workspaceId)?.info;
    }

    getServerStatus(workspaceId: string): PreviewServerStatus {
        return this.servers.get(workspaceId)?.info.status || 'stopped';
    }

    isRunning(workspaceId: string): boolean {
        const server = this.servers.get(workspaceId);
        return server?.info.status === 'running';
    }

    onStatusChange(callback: PreviewServerCallback): () => void {
        this.callbacks.add(callback);
        return () => this.callbacks.delete(callback);
    }

    private notifyCallbacks(info: PreviewServerInfo): void {
        this.callbacks.forEach(cb => cb(info));
    }

    async stopAll(): Promise<void> {
        const promises = Array.from(this.servers.keys()).map(id => this.stopServer(id));
        await Promise.all(promises);
    }
}

// Singleton instance
export const previewServerManager = new PreviewServerManager();
