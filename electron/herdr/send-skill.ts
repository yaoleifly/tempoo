// The skill that tells an agent running in a herdr pane how to hand the
// user a file: `alma send file`, which the herdr chat in Alma (desktop and
// phone) shows as a file card, and `alma send widget`, an HTML page it
// draws inline as Alma's own chat draws widgetRenderer. Without it agents
// print a path, or mail the file. Alma writes it into each agent's skills
// folder on this
// computer and keeps it up to date; a copy the user changed (the marker
// line gone) is left alone.

import fs from 'fs';
import os from 'os';
import path from 'path';

export const SEND_SKILL_NAME = 'alma-send-file';
export const MARKER = '<!-- alma-managed-skill: Alma keeps this file up to date. Edit a copy under another name to keep your changes. -->';

export const SEND_SKILL = `---
name: ${SEND_SKILL_NAME}
description: "Send a file to the user in the Alma chat when you run inside a Herdr pane (HERDR_ENV, HERDR_PANE_ID or HC_TERMINAL_ID is set). Use it whenever the user asks you to send, share, give or show them a file, or when you made something for them to have: a PDF, document, spreadsheet, slide deck, image, archive, audio or video. The file shows in their chat as a card they can open, on their computer or their phone. Never email the file, upload it somewhere, or only print its path instead. Also use it to show the user something live in their chat (a chart, a diagram, a small interactive tool) with \`alma send widget\`."
allowed-tools:
  - Bash
---
${MARKER}

# Send a file to the user

You run in a Herdr pane, and the user follows your conversation in Alma's
chat, on this computer or on their phone. To hand them a file, run:

\`\`\`bash
alma send file "/absolute/path/to/report.pdf" "Q3 sales by region, with the two outliers explained"
\`\`\`

- Use the file's absolute path, quoted. Any file type works; pictures can
  go with \`alma send photo\`, which shows the picture itself.
- Say what the file is in the caption: one short sentence in the user's
  language, such as what is in it or what changed since the last one. It
  shows with the file in the chat, so don't write only the file's name.
- Send each file with its own command. Afterwards, tell the user in a line
  what you sent; there is no need to repeat the path.
- If \`alma\` is not found, run \`~/.local/bin/alma\` instead.
- Do not mail the file, upload it to a file host, or open it in Finder to
  deliver it: \`alma send file\` is how the user receives files here.

## Show a live shareable card (widget)

When a visual, report, mockup, or screenshot showcase explains it better than
words (a chart, a diagram, a screenshot with annotations, a small interactive
tool), write it as an HTML file and run:

\`\`\`bash
alma send widget "/absolute/path/to/widget.html" "Title"
\`\`\`

- The chat draws the page inline inside a shareable card frame (with header,
  open-in-browser, and one-click web share buttons), on desktop and mobile.
- You can reference local images/media next to the HTML file (e.g.
  \`<img src="./screenshot.png">\`) instead of base64-inlining them; Alma
  serves and bundles companion assets safely when displaying or sharing.
- Write a fragment: no \`<!DOCTYPE>\`, \`<html>\`, \`<head>\` or \`<body>\`.
  Put styles in a \`<style>\` and code in a \`<script>\`.
- Let the content set the height, or give it in pixels. Never use \`vh\` or
  \`dvh\` (\`height: 100vh\`): inline, the page is as tall as what it holds.
- Take colours from the app so it fits light and dark: \`var(--foreground)\`,
  \`var(--muted-foreground)\`, \`var(--background)\`, \`var(--card)\`,
  \`var(--border)\`, \`var(--primary)\`, \`var(--chart-1)\` to
  \`var(--chart-5)\`, \`var(--radius)\`, \`var(--font-sans)\`, \`var(--font-mono)\`.
- Scripts may load libraries from cdnjs.cloudflare.com, cdn.jsdelivr.net,
  unpkg.com or esm.sh. Keep everything else in the file.
- A button can ask you for more: \`sendPrompt("…")\` sends the text to you
  as the user's next message.
- Give each widget a new file name; the chat shows what the file holds now.
`;

/** The skills folders of the agents installed here (only those whose own folder exists). */
export function agentSkillDirs(home = os.homedir(), env: Partial<NodeJS.ProcessEnv> = process.env): string[] {
    const dirs: string[] = [];
    const add = (agentDir: string, ...sub: string[]) => {
        if (fs.existsSync(agentDir)) dirs.push(path.join(agentDir, ...sub));
    };
    add(env.CLAUDE_CONFIG_DIR || path.join(home, '.claude'), 'skills');
    add(env.CODEX_HOME || path.join(home, '.codex'), 'skills');
    add(path.join(home, '.agents'), 'skills');
    add(path.join(home, '.pi', 'agent'), 'skills');
    add(path.join(home, '.omp', 'agent'), 'skills');
    return dirs;
}

/** Writes the skill into each folder where it is missing or out of date; returns the files written. */
export function installSendSkill(dirs = agentSkillDirs()): string[] {
    return installManagedSkill(SEND_SKILL_NAME, SEND_SKILL, dirs);
}

/**
 * The skills folders Antigravity (agy) has of its own, those that exist. It finds Alma's skills in
 * ~/.agents/skills, so nothing is written here; but a folder linked to Claude Code's, or a copy agy's own
 * migration made, brought Alma's swarm in beside agy's.
 */
export function agySkillDirs(home = os.homedir()): string[] {
    return [['skills'], ['config', 'skills'], ['antigravity-cli', 'skills']].map(sub => path.join(home, '.gemini', ...sub)).filter(dir => fs.existsSync(dir));
}

/** dir is one of agySkillDirs. */
function isAgyDir(dir: string): boolean {
    if (path.basename(dir) !== 'skills') return false;
    let up = path.dirname(dir);
    if (['config', 'antigravity-cli'].includes(path.basename(up))) up = path.dirname(up);
    return path.basename(up) === '.gemini';
}

/**
 * Alma's swarm stays out of ~/.agents/skills. Antigravity (agy) reads that folder and has a /swarm of its own,
 * so with Alma's there too a /swarm ran one or the other (X: @blankrezzz). The same goes for agy's own folders
 * (agySkillDirs). Claude Code, Codex, pi and omp have it in their own folders. 'alma-swarm' is SWARM_SKILL_NAME
 * (electron/swarm/skill.ts).
 */
export function skillStaysOut(name: string, dir: string): boolean {
    return name === 'alma-swarm' && (isAgyDir(dir) || (path.basename(dir) === 'skills' && path.basename(path.dirname(dir)) === '.agents'));
}

/**
 * Where a path really is: its links resolved as far as it exists (a file not made yet is under its folder's real
 * place, a link to nothing where it points).
 */
export function realPlace(p: string, depth = 0): string {
    try {
        return fs.realpathSync(p);
    } catch {
        // not there (yet)
    }
    try {
        if (depth < 16 && fs.lstatSync(p).isSymbolicLink()) return realPlace(path.resolve(path.dirname(p), fs.readlinkSync(p)), depth + 1);
    } catch {
        // not a link either
    }
    const parent = path.dirname(p);
    return parent === p ? p : path.join(realPlace(parent, depth), path.basename(p));
}

function within(p: string, dir: string): boolean {
    return p === dir || p.startsWith(dir.endsWith(path.sep) ? dir : dir + path.sep);
}

/**
 * The skill written into dir would land, through a link, in a folder it stays out of (out, their real places):
 * the agent's skills folder is ~/.agents/skills under another name (one links to the other), or its copy of the
 * skill is a link to the one in ~/.agents/skills. Alma's swarm went there that way, and agy's /swarm was Alma's
 * again (X: @InkCoalW).
 */
export function skillLandsOut(name: string, dir: string, out: readonly string[]): boolean {
    if (out.length === 0) return false;
    const real = realPlace(path.join(dir, name));
    return out.some(o => within(real, o));
}

/** skillDir is a link to a copy Alma wrote (MARKER), or to nothing: the link goes, what it pointed at stays. */
function unlinkManagedLink(skillDir: string): boolean {
    try {
        if (!fs.lstatSync(skillDir).isSymbolicLink()) return false;
        const file = path.join(skillDir, 'SKILL.md');
        if (fs.existsSync(skillDir) && !(fs.existsSync(file) && fs.readFileSync(file, 'utf8').includes(MARKER))) return false;
        fs.unlinkSync(skillDir);
        return true;
    } catch {
        return false;
    }
}

function isAgentsDir(dir: string): boolean {
    return path.basename(dir) === 'skills' && path.basename(path.dirname(dir)) === '.agents';
}

/** dir is the skills folder of an agent that reads ~/.agents/skills too: Codex, pi and omp (Claude Code does not). */
function readsAgentsDir(dir: string): boolean {
    if (path.basename(dir) !== 'skills') return false;
    const own = path.dirname(dir);
    if (path.basename(own) === '.codex') return true;
    return path.basename(own) === 'agent' && ['.pi', '.omp'].includes(path.basename(path.dirname(own)));
}

/** ~/.agents/skills holds a SKILL.md of this name. */
function inAgentsDir(name: string, dirs: readonly string[]): boolean {
    const dir = dirs.find(isAgentsDir);
    try {
        return dir !== undefined && fs.statSync(path.join(dir, name, 'SKILL.md')).isFile();
    } catch {
        return false;
    }
}

/**
 * With the skill in ~/.agents/skills, the agent whose skills folder is dir reads it there and needs no copy in dir:
 * with both, pi warned of a name collision at every start and Codex listed the skill twice (Discord: cheng). Not
 * where the copy in dir is that one, or one another agent reads, under another name (a folder linked to the other):
 * taking it away would take theirs. As server-go's skills.HasInAgentsDir.
 */
function hasInAgentsDir(name: string, dir: string, dirs: readonly string[]): boolean {
    if (!readsAgentsDir(dir)) return false;
    const at = (d: string) => fs.statSync(path.join(d, name, 'SKILL.md'), { bigint: true, throwIfNoEntry: false });
    try {
        const here = at(dir);
        if (!here) return true;
        return !dirs.some(d => {
            if (readsAgentsDir(d)) return false;
            const there = at(d);
            return there !== undefined && there.ino === here.ino && there.dev === here.dev;
        });
    } catch {
        return false;
    }
}

/**
 * Writes a skill Alma keeps (its text carries MARKER) into each folder; a copy without the marker is the user's
 * and stays. Where the skill stays out (skillStaysOut), the copy Alma wrote before goes, and a folder that is that
 * one through a link (skillLandsOut) gets none: an agent whose skills folder is ~/.agents/skills goes without it,
 * since agy reads that folder too. An agent's link to Alma's copy there gives way to a copy of its own. Any other
 * skill goes to ~/.agents/skills first, and an agent that reads that folder beside its own (hasInAgentsDir) has no
 * second copy: the one Alma wrote before goes.
 */
export function installManagedSkill(name: string, text: string, dirs = agentSkillDirs()): string[] {
    const written: string[] = [];
    const out = dirs.filter(d => skillStaysOut(name, d)).map(realPlace);
    for (const dir of [...dirs.filter(isAgentsDir), ...dirs.filter(d => !isAgentsDir(d))]) {
        if (skillStaysOut(name, dir)) {
            removeManagedSkill(name, [dir]);
            if (isAgyDir(dir)) removeManagedSkill('swarm', [dir]); // copied in under its own name
            continue;
        }
        if (isAgyDir(dir)) continue; // agy has it from ~/.agents/skills
        if (out.length === 0 && inAgentsDir(name, dirs) && hasInAgentsDir(name, dir, dirs)) {
            removeManagedSkill(name, [dir]);
            continue;
        }
        if (skillLandsOut(name, dir, out) && !unlinkManagedLink(path.join(dir, name))) continue;
        const file = path.join(dir, name, 'SKILL.md');
        try {
            const cur = fs.existsSync(file) ? fs.readFileSync(file, 'utf8') : null;
            if (cur === text) continue;
            if (cur !== null && !cur.includes(MARKER)) continue; // the user's own now
            fs.mkdirSync(path.dirname(file), { recursive: true });
            fs.writeFileSync(file, text);
            written.push(file);
        } catch {
            // a folder we may not write: the agent goes without
        }
    }
    return written;
}

/** Settings → General → "Use Herdr" (general.herdrEnabled), on unless turned off: off, Alma does not start Herdr Core. */
export function herdrEnabledOn(settings: unknown): boolean {
    const general = (settings as { general?: { herdrEnabled?: unknown } } | null | undefined)?.general;
    return general?.herdrEnabled !== false;
}

/**
 * Settings → General → "New workspaces open in" (general.herdrNewWorkspacesOnTui):
 * on, a new workspace opens in the herdr TUI while it runs (Herdr Core when it
 * doesn't), and chats stop moving into Herdr Core by themselves; off, as
 * before, Herdr Core whenever it runs (Discord: xy).
 */
export function newWorkspacesOnTui(settings: unknown): boolean {
    const general = (settings as { general?: { herdrNewWorkspacesOnTui?: unknown } } | null | undefined)?.general;
    return general?.herdrNewWorkspacesOnTui === true;
}

/** Settings → General → "Recap a chat when you come back to it" (general.herdrRecaps), on unless turned off (Discord: Ian). */
export function recapsOn(settings: unknown): boolean {
    const general = (settings as { general?: { herdrRecaps?: unknown } } | null | undefined)?.general;
    return general?.herdrRecaps !== false;
}

/** Settings → General → "Resume after usage limits" (general.autoResumeUsageLimit), on unless turned off (Discord: chumyin). */
export function autoResumeUsageLimitOn(settings: unknown): boolean {
    const general = (settings as { general?: { autoResumeUsageLimit?: unknown } } | null | undefined)?.general;
    return general?.autoResumeUsageLimit !== false;
}

/** Settings → General → "Install Alma's skills for coding agents" (general.installAgentSkills), on unless turned off. */
export function agentSkillsOn(settings: unknown): boolean {
    const general = (settings as { general?: { installAgentSkills?: unknown } } | null | undefined)?.general;
    return general?.installAgentSkills !== false;
}

/** The skills Alma installs for coding agents, in Settings' order. */
export const AGENT_SKILL_NAMES = ['alma-send-file', 'alma-swarm', 'alma-lead', 'alma-legion', 'alma-computer-use'] as const;

/** Settings → General: the skills turned off one by one (general.agentSkillsOff, their names); not installed, and Alma's copies go (Discord: royce). */
export function agentSkillsOff(settings: unknown): string[] {
    const list = (settings as { general?: { agentSkillsOff?: unknown } } | null | undefined)?.general?.agentSkillsOff;
    if (!Array.isArray(list)) return [];
    return AGENT_SKILL_NAMES.filter(n => list.includes(n));
}

/** Takes away the copies Alma wrote (MARKER) from each folder; the user's own copies stay. Returns the files removed. */
export function removeManagedSkill(name: string, dirs = agentSkillDirs()): string[] {
    const removed: string[] = [];
    for (const dir of dirs) {
        const skillDir = path.join(dir, name);
        const file = path.join(skillDir, 'SKILL.md');
        try {
            if (!fs.existsSync(file) || !fs.readFileSync(file, 'utf8').includes(MARKER)) continue;
            // A link to Alma's copy elsewhere: the link goes, the copy is that folder's to keep or take away.
            if (fs.lstatSync(skillDir).isSymbolicLink()) {
                fs.unlinkSync(skillDir);
                removed.push(file);
                continue;
            }
            fs.rmSync(file);
            removed.push(file);
            if (fs.readdirSync(skillDir).length === 0) fs.rmdirSync(skillDir);
        } catch {
            // a folder we may not write: left as it is
        }
    }
    return removed;
}
