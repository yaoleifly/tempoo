#!/usr/bin/env node
// Writes website/_redirects, the short addresses of alma.now.
//
// The APK's address changes with every Android release. The apps and the docs
// hand out alma.now/android instead, and this script points it at the APK
// website/index.html links, so an Android release has one place to update.
// Run by wrangler before it uploads website/ (wrangler.toml); the output is
// not committed.

import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const html = fs.readFileSync(path.join(root, 'website', 'index.html'), 'utf8');

const links = html.match(/https:\/\/github\.com\/yetone\/alma-releases\/releases\/download\/android-v[0-9.]+\/[A-Za-z0-9._-]+\.apk/g) ?? [];
const apks = [...new Set(links)];
if (apks.length !== 1) {
    throw new Error(`build-website-redirects: index.html links ${apks.length} different APKs, expected one: ${apks.join(', ')}`);
}

const out = path.join(root, 'website', '_redirects');
fs.writeFileSync(out, `/android ${apks[0]} 302\n`);
console.log(`build-website-redirects: /android → ${apks[0]}`);
