/**
 * The web UI's WebAssembly and fonts (desktop-native built for browsers,
 * almapack -web-only), named by their content and kept by browsers for
 * good. Packages ship only their gzipped copies, which are sent as is; a
 * browser that takes no gzip gets them unzipped on the way. The plain copy was another 42 MB in
 * every update, the wasm changing with every release (Discord: tangcuyu).
 * Sent from root, like express.static: a web dir under a dot folder
 * (~/.something/web) is not refused as a dotfile, and a failure falls
 * through to the plain file, when there is one.
 */

import fs from 'fs';
import path from 'path';
import zlib from 'zlib';
import type { NextFunction, Request, Response } from 'express';

const IMMUTABLE = 'public, max-age=31536000, immutable';

const TYPES: Record<string, string> = { '.wasm': 'application/wasm', '.ttf': 'font/ttf' };

/** The paths webWasmHandler serves. */
export const WEB_PACKED = /^\/[\w.-]+\.(?:wasm|ttf)$/;

/** express.static's headers for the page's other files: those named by
 * their content (almapack: name.<hash>.ext) are kept for good, the shell
 * must pick up an upgrade. */
export function webFileHeaders(res: Response, filePath: string) {
    if (filePath.endsWith('.html')) res.setHeader('Cache-Control', 'no-cache');
    else if (/\.[0-9a-f]{12}\.\w+$/.test(filePath)) res.setHeader('Cache-Control', IMMUTABLE);
}

export function webWasmHandler(webDir: string) {
    return (req: Request, res: Response, next: NextFunction) => {
        const name = path.basename(req.path);
        const gz = name + '.gz';
        const type = TYPES[path.extname(name)] ?? 'application/octet-stream';
        if (!fs.existsSync(path.join(webDir, gz))) return next();
        const send = (headers: Record<string, string>) =>
            res.sendFile(gz, { root: webDir, acceptRanges: false, headers: { ...headers, 'Cache-Control': IMMUTABLE } }, err => {
                if (err && !res.headersSent) next();
            });
        // ?packed: the gzipped copy itself. Safari keeps no answer over 10 MB,
        // unzipped, so the page keeps the wasm in a store of its own there,
        // and that one is a quarter of the size (#164).
        if (req.query.packed !== undefined) return send({ 'Content-Type': 'application/octet-stream' });
        if (/\bgzip\b/.test(String(req.headers['accept-encoding'] ?? ''))) {
            send({ 'Content-Type': type, 'Content-Encoding': 'gzip', Vary: 'Accept-Encoding' });
            return;
        }
        if (fs.existsSync(path.join(webDir, name))) return next();
        res.setHeader('Content-Type', type);
        res.setHeader('Vary', 'Accept-Encoding');
        res.setHeader('Cache-Control', IMMUTABLE);
        const src = fs.createReadStream(path.join(webDir, gz));
        const gunzip = zlib.createGunzip();
        const fail = () => {
            src.destroy();
            if (!res.headersSent) res.status(500).end();
            else res.destroy();
        };
        src.on('error', fail);
        gunzip.on('error', fail);
        src.pipe(gunzip).pipe(res);
    };
}
