/**
 * The AGENTS.md files on the way down to a project's folder, for the system
 * prompt of Alma's own turns. ACP agents read theirs themselves.
 *
 * Go mirrors this in server-go/internal/workspaces/agentsmd.go: the two render
 * the same text, and the same fixture tests hold them to it.
 */
import { isUtf8 } from 'node:buffer';
import * as fs from 'node:fs';
import * as path from 'node:path';

const NAME = 'AGENTS.md';
/** What all the files together may take, as in Codex. */
const BUDGET = 32 * 1024;
/** A file above this is named, not read. */
const MAX_FILE = 1 << 20;
/** Less room than this shows nothing useful of a file. */
const MIN_CUT = 1024;

interface AgentsMdFile {
    path: string;
    text: string;
    /** text is only its beginning */
    cut?: boolean;
    /** nothing of it fits */
    left?: boolean;
}

const trimEnds = (s: string) => s.replace(/^[ \t\r\n]+/, '').replace(/[ \t\r\n]+$/, '');

/** One folder's AGENTS.md; null without one, and for one that is empty or not UTF-8. */
function readOne(dir: string): AgentsMdFile | null {
    const p = path.join(dir, NAME);
    try {
        const info = fs.statSync(p);
        if (!info.isFile() || info.size === 0) return null;
        if (info.size > MAX_FILE) return { path: p, text: '', left: true };
        let raw = fs.readFileSync(p);
        if (!isUtf8(raw)) return null;
        if (raw[0] === 0xef && raw[1] === 0xbb && raw[2] === 0xbf) raw = raw.subarray(3);
        const text = trimEnds(raw.toString('utf8').replaceAll('\r\n', '\n'))
            // The block ends where Alma ends it.
            .replaceAll('</project_instructions', '<\\/project_instructions');
        return text ? { path: p, text } : null;
    } catch {
        return null;
    }
}

/** A folder anyone may leave a file in (/tmp): what lies there is nobody's rule for the project under it. */
function sharedDir(dir: string): boolean {
    try {
        const { mode } = fs.statSync(dir);
        return (mode & 0o1000) !== 0 && (mode & 0o002) !== 0;
    } catch {
        return false;
    }
}

/** The beginning of text in at most n bytes, whole lines when it has any. */
function cutText(text: string, n: number): string {
    const raw = Buffer.from(text, 'utf8');
    const newline = raw.subarray(0, n).lastIndexOf(0x0a);
    if (newline > 0) return raw.subarray(0, newline).toString('utf8').replace(/[ \t\r\n]+$/, '');
    while (n > 0 && (raw[n]! & 0xc0) === 0x80) n--;
    return raw.subarray(0, n).toString('utf8');
}

/** The files from the outermost folder down to root. The nearest get their room first. */
function agentsMdFiles(root: string): AgentsMdFile[] {
    const files: AgentsMdFile[] = []; // nearest first
    let room = BUDGET;
    let dir = path.normalize(root);
    if (dir.length > 1 && dir.endsWith(path.sep) && path.dirname(dir) !== dir) dir = dir.slice(0, -1);
    for (let first = true; ; first = false) {
        const parent = path.dirname(dir);
        if (parent === dir) break; // the disk itself is no project
        const f = first || !sharedDir(dir) ? readOne(dir) : null;
        if (f && !files.some(g => !g.left && !g.cut && !f.left && g.text === f.text)) {
            const size = Buffer.byteLength(f.text, 'utf8');
            if (!f.left) {
                if (size <= room) {
                    room -= size;
                } else {
                    if (room >= MIN_CUT) {
                        f.text = cutText(f.text, room);
                        f.cut = true;
                    } else {
                        f.left = true;
                    }
                    room = 0;
                }
            }
            files.push(f);
        }
        dir = parent;
    }
    return files.reverse();
}

/** The <project_instructions> block; '' when no folder on the way has an AGENTS.md. */
export function renderAgentsMd(root: string | null | undefined): string {
    if (!root || !path.isAbsolute(root)) return '';
    const files = agentsMdFiles(root);
    if (!files.length) return '';
    const lines = [
        '<project_instructions>',
        'The user keeps instructions for work in this folder in AGENTS.md files. They are below, from the outermost folder down to the working directory. ' +
            'Follow them; where two disagree, the one further down wins, and what the user says in this conversation wins over all of them. ' +
            'A subfolder may have an AGENTS.md of its own: read it before you work there.',
    ];
    const left: string[] = [];
    for (const f of files) {
        if (f.left) {
            left.push(`- ${f.path}`);
            continue;
        }
        lines.push('', `# ${f.path}`, '', f.text);
        if (f.cut) lines.push('', '(Only its beginning is here. Read the file for the rest.)');
    }
    if (left.length) lines.push('', 'Too long to include. Read them before you change anything here:', ...left);
    lines.push('</project_instructions>');
    return lines.join('\n');
}
