/**
 * Tells a folder that can be read from one whose reads never return
 * (server-go/internal/fsanswer is the same in Go).
 *
 * macOS guards some places: Documents, Desktop, Downloads, iCloud Drive,
 * other disks. The first open in one asks the user, and that open does not
 * return until somebody answers. The server runs in the background, so on a
 * locked Mac used from a phone nobody sees the question. Node reads files on
 * four threads: four such opens, and no chat could read a file any more until
 * a restart (postmortem 691, #584, #585).
 *
 * So the folder is opened by another process first, with a time limit. While
 * that one waits nobody else does; once the question is answered, whichever
 * way, the folder is read as usual.
 */
import { spawn } from 'child_process';
import * as fsp from 'fs/promises';
import * as os from 'os';
import * as path from 'path';

/** How long an answer counts. */
const FRESH_MS = 60_000;
/** The wait for a folder beside one that is silent already. */
const KNOWN_MS = 500;
/** How many opens may be stuck at once in one guarded place. */
const MOST = 8;

type Open = (dir: string) => Promise<void>;

interface Try {
    place: string;
    done: Promise<void>;
    at?: number;
    late?: boolean;
}

/** Lists the folder in a process of its own; an error is an answer too. */
const openElsewhere: Open = dir =>
    new Promise(resolve => {
        try {
            // -f: no sorting, no look at each file.
            const child = spawn('/bin/ls', ['-f', '--', dir], { stdio: 'ignore' });
            child.unref();
            child.once('error', () => resolve());
            child.once('exit', () => resolve());
        } catch {
            resolve();
        }
    });

export function guardedPlaces(platform = process.platform, home = os.homedir()): string[] {
    if (platform !== 'darwin') return [];
    const mine = ['Documents', 'Desktop', 'Downloads', 'Library/Mobile Documents', 'Library/CloudStorage'];
    return ['/Volumes', ...mine.map(d => path.join(home, d))];
}

export class FolderAnswers {
    private tries = new Map<string, Try>();

    constructor(
        private places: string[] = guardedPlaces(),
        private open: Open = openElsewhere
    ) {}

    private place(real: string): string | undefined {
        const low = real.toLowerCase();
        return this.places.find(p => low === p.toLowerCase() || low.startsWith(p.toLowerCase() + '/'));
    }

    /**
     * True at once for a folder outside the guarded places, else once an open
     * of it returned (allowed or refused); false when none did within waitMs.
     */
    async answers(dir: string, waitMs: number): Promise<boolean> {
        if (this.places.length === 0 || !dir) return true;
        let real: string;
        try {
            // Follows links without opening what they point to.
            real = await fsp.realpath(dir);
        } catch {
            return true; // the caller sees the same error
        }
        const place = this.place(real);
        if (!place) return true;

        const now = Date.now();
        let stuck = 0;
        for (const [p, t] of this.tries) {
            if (t.at !== undefined && now - t.at > FRESH_MS) this.tries.delete(p);
            else if (t.at === undefined && t.late && t.place === place) stuck++;
        }
        let t = this.tries.get(real);
        if (!t) {
            if (stuck >= MOST) return false;
            const made: Try = { place, done: Promise.resolve() };
            made.done = this.open(real).then(() => {
                made.at = Date.now();
                if (made.late) console.log(`[Folders] ${place} answers again`);
            });
            this.tries.set(real, made);
            t = made;
        }
        if (t.at !== undefined) return true;
        if (t.late) return false;

        let timer: NodeJS.Timeout | undefined;
        const late = new Promise<false>(resolve => {
            timer = setTimeout(() => resolve(false), stuck > 0 ? Math.min(waitMs, KNOWN_MS) : waitMs);
        });
        const answered = await Promise.race([t.done.then(() => true as const), late]);
        clearTimeout(timer);
        if (answered || t.at !== undefined) return true;
        if (!t.late) {
            t.late = true;
            if (stuck === 0) {
                console.warn(`[Folders] ${place} does not answer: macOS is waiting for permission. Going on without it.`);
            }
        }
        return false;
    }
}

const folders = new FolderAnswers();

/** folderAnswers for the folder a linked file is in; a plain file is as good as its own folder. */
export async function fileAnswers(file: string, waitMs: number): Promise<boolean> {
    if (process.platform !== 'darwin') return true;
    try {
        if (!(await fsp.lstat(file)).isSymbolicLink()) return true;
        return await folders.answers(path.dirname(await fsp.realpath(file)), waitMs);
    } catch {
        return true;
    }
}

export function folderAnswers(dir: string, waitMs: number): Promise<boolean> {
    return folders.answers(dir, waitMs);
}

/** The generation_error of a turn whose folder never answers. */
export function silentFolderText(dir: string): string {
    return `macOS hasn't let Alma open this chat's folder: ${dir}\nOn the Mac, answer the question about folder access, or give Alma Full Disk Access in System Settings → Privacy & Security. Then send again.`;
}
