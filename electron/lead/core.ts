/**
 * Lead (docs/lead.md): the rules that need no I/O — references, states,
 * the lead's Bash gate, and the texts a lead and its threads are handed.
 */

export type LeadAgent = 'alma' | 'claude' | 'codex' | 'pi' | 'omp' | 'amp' | 'opencode' | 'devin' | 'hermes' | 'agy' | 'grok' | 'codebuddy';
export type ChildState = 'starting' | 'working' | 'needs_you' | 'done' | 'idle' | 'error' | 'stopped' | 'missing';
export type ChildOrigin = 'spawn' | 'handoff' | 'attach';
export interface LeadComputer {
    id: string;
    label: string;
}
export interface LeadOpen {
    threadId?: string;
    pane?: string;
    computer?: LeadComputer;
}

export const AGENTS: LeadAgent[] = ['alma', 'claude', 'codex', 'pi', 'omp', 'amp', 'opencode', 'devin', 'hermes', 'agy', 'grok', 'codebuddy'];
export const CODING_AGENTS: LeadAgent[] = ['claude', 'codex', 'pi', 'omp', 'amp', 'opencode', 'devin', 'hermes', 'agy', 'grok', 'codebuddy'];
export const AGENT_LABELS: Record<LeadAgent, string> = {
    alma: 'Alma',
    claude: 'Claude Code',
    codex: 'Codex',
    pi: 'pi',
    omp: 'omp',
    amp: 'Amp',
    opencode: 'OpenCode',
    devin: 'Devin',
    hermes: 'Hermes',
    agy: 'Antigravity',
    grok: 'Grok Build',
    codebuddy: 'CodeBuddy Code',
};
/** The states a thread stops in: the lead is told of each once. */
export const STOP_STATES: ChildState[] = ['done', 'needs_you', 'error', 'stopped', 'idle'];

export const isAgent = (v: unknown): v is LeadAgent => typeof v === 'string' && (AGENTS as string[]).includes(v);

export type ParsedRef = { kind: 'alma'; threadId: string } | { kind: 'herdr'; pane: string; computerId: string | null };

const HOST_ID = /^[a-f0-9]{16}$/;

/** `alma:<id>`, `herdr:<pane>` or `herdr:<computerId>/<pane>`; null for anything else. */
export function parseRef(ref: unknown): ParsedRef | null {
    if (typeof ref !== 'string') return null;
    const r = ref.trim();
    if (r.startsWith('alma:')) {
        const id = r.slice(5).replace(/^\/\/thread\//, '');
        return id && !/\s/.test(id) ? { kind: 'alma', threadId: id } : null;
    }
    if (r.startsWith('herdr:')) {
        const rest = r.slice(6);
        const slash = rest.indexOf('/');
        if (slash > 0 && HOST_ID.test(rest.slice(0, slash))) {
            const pane = rest.slice(slash + 1);
            return pane && !/\s/.test(pane) ? { kind: 'herdr', pane, computerId: rest.slice(0, slash) } : null;
        }
        return rest && !/\s/.test(rest) ? { kind: 'herdr', pane: rest, computerId: null } : null;
    }
    return null;
}

export const almaRef = (threadId: string) => `alma:${threadId}`;
export const herdrRef = (pane: string, computerId?: string | null) => (computerId ? `herdr:${computerId}/${pane}` : `herdr:${pane}`);

/** What a client opens for a reference. */
export function openOf(ref: string, computer: LeadComputer | null): LeadOpen {
    const p = parseRef(ref);
    if (!p) return {};
    if (p.kind === 'alma') return { threadId: p.threadId };
    return { pane: p.pane, ...(p.computerId ? { computer: computer ?? { id: p.computerId, label: p.computerId } } : {}) };
}

/** An Alma chat's run-status state (threadFanout.ts) as a thread state. */
export function almaState(runState: string | null | undefined, opts: { waitsOnUser: boolean; answered: boolean; missing?: boolean }): ChildState {
    if (opts.missing) return 'missing';
    if (opts.waitsOnUser) return 'needs_you';
    switch (runState) {
        case 'running':
            return opts.answered ? 'working' : 'starting';
        case 'done':
            return 'done';
        case 'error':
            return 'error';
        case 'stopped':
            return 'stopped';
        default:
            return 'idle';
    }
}

/** A herdr chat's status as a thread state; `fresh` = asked to start a short while ago. */
export function herdrState(pane: { agent?: string | null; status?: string | null } | null | undefined, opts: { online: boolean; fresh: boolean }): ChildState {
    if (!opts.online) return opts.fresh ? 'starting' : 'idle';
    if (!pane) return opts.fresh ? 'starting' : 'missing';
    if (!pane.agent) return opts.fresh ? 'starting' : 'stopped';
    switch (pane.status) {
        case 'working':
            return 'working';
        case 'blocked':
            return 'needs_you';
        case 'done':
            // Asked again a moment ago: the done is the turn before's.
            return opts.fresh ? 'starting' : 'done';
        case 'idle':
            return opts.fresh ? 'starting' : 'idle';
        default:
            return opts.fresh ? 'starting' : 'idle';
    }
}

export const isStopped = (s: ChildState) => s !== 'working' && s !== 'starting';

// ── The lead's Bash gate ─────────────────────────────────────────────

/** Programs a lead runs: Alma's CLI and filters that read and print. */
const LEAD_PROGRAMS = new Set([
    'alma',
    'head',
    'tail',
    'grep',
    'egrep',
    'jq',
    'wc',
    'sort',
    'uniq',
    'cut',
    'tr',
    'cat',
    'echo',
    'printf',
    'sed',
    'date',
    'sleep',
    'true',
    'column',
    'nl',
    'fold',
]);

/**
 * PowerShell's read-only cmdlets a lead on Windows may pipe through (as the
 * filters above), lower-cased: PowerShell does not mind the case. None may
 * take a script block (`{ … }`), which runs code.
 */
const LEAD_PS_PROGRAMS = new Set([
    'get-content',
    'gc',
    'select-string',
    'sls',
    'select-object',
    'select',
    'measure-object',
    'measure',
    'convertfrom-json',
    'out-string',
    'out-null',
    'write-output',
    'start-sleep',
    'get-date',
    'format-list',
    'format-table',
]);

/** Redirections that write nothing. */
const HARMLESS_REDIRECT = /^(\d?>&\d|\d?>\s*\/dev\/null|&>\s*\/dev\/null|\d?>\s*\$null\b)/i;

/**
 * Heredoc bodies out of a command: what is fed in, not what runs. In
 * PowerShell (`ps`) a literal here-string (`@'` … `'@`) is one too: its
 * markers go with it, so `'@ | alma lead spawn "t" --file -` is checked as
 * the pipe it is.
 */
export function stripHeredocs(command: string, ps = false): string {
    const lines = command.split('\n');
    const out: string[] = [];
    let end: string | null = null;
    let here = false;
    for (const line of lines) {
        if (here) {
            if (line.startsWith("'@")) {
                here = false;
                out.push(line.slice(2));
            }
            continue;
        }
        if (end !== null) {
            if (line.trim() === end) end = null;
            continue;
        }
        if (ps && /(^|[\s=(])@'\s*$/.test(line)) {
            out.push(line.replace(/@'\s*$/, ''));
            here = true;
            continue;
        }
        out.push(line);
        const m = /<<-?\s*(['"]?)([A-Za-z_][A-Za-z0-9_]*)\1/.exec(line);
        if (m) end = m[2];
    }
    return out.join('\n');
}

interface Scan {
    segments: string[];
    substitutions: string[];
    writes: boolean;
    backtick: boolean;
}

/**
 * Splits a command into simple commands at top-level `| ; && || & \n`,
 * keeping quotes. In PowerShell (`ps`) a backslash escapes nothing:
 * `"C:\dir\"` ends at its last quote.
 */
function scan(cmd: string, ps = false): Scan {
    const out: Scan = { segments: [], substitutions: [], writes: false, backtick: false };
    let cur = '';
    let q: '"' | "'" | null = null;
    for (let i = 0; i < cmd.length; i++) {
        const c = cmd[i];
        if (q === "'") {
            cur += c;
            if (c === "'") q = null;
            continue;
        }
        if (c === '\\' && !ps && i + 1 < cmd.length) {
            cur += c + cmd[i + 1];
            i++;
            continue;
        }
        if (c === '`') {
            out.backtick = true;
            cur += c;
            continue;
        }
        // $( … ), and in PowerShell a bare ( … ) or @( … ) outside quotes,
        // which runs too: balanced, its inside checked as a command of its own.
        const paren = c === '$' && cmd[i + 1] === '(' ? i + 1 : ps && q === null && c === '(' ? i : -1;
        if (paren >= 0) {
            let depth = 0;
            let j = paren;
            let iq: '"' | "'" | null = null;
            for (; j < cmd.length; j++) {
                const d = cmd[j];
                if (iq) {
                    if (d === iq) iq = null;
                    continue;
                }
                if (d === '"' || d === "'") iq = d;
                else if (d === '(') depth++;
                else if (d === ')' && --depth === 0) break;
            }
            out.substitutions.push(cmd.slice(paren + 1, j));
            cur += 'SUBST';
            i = j;
            continue;
        }
        if (q === '"') {
            cur += c;
            if (c === '"') q = null;
            continue;
        }
        if (c === '"' || c === "'") {
            q = c;
            cur += c;
            continue;
        }
        if (c === '>') {
            const rest = cmd.slice(i - (/\d|&/.test(cmd[i - 1] ?? '') ? 1 : 0));
            if (!HARMLESS_REDIRECT.test(rest)) out.writes = true;
            cur += c;
            continue;
        }
        if (c === '|' || c === ';' || c === '\n' || c === '&') {
            if (c === '&' && cmd[i - 1] === '>') {
                cur += c;
                continue;
            }
            if (cur.trim()) out.segments.push(cur.trim());
            cur = '';
            if ((c === '|' || c === '&') && cmd[i + 1] === c) i++;
            continue;
        }
        cur += c;
    }
    if (cur.trim()) out.segments.push(cur.trim());
    return out;
}

/**
 * The program a simple command runs, past `VAR=x` assignments, and what it
 * is given; '' for none. A Windows path or launcher counts as its name
 * (`C:\Users\me\.local\bin\alma.cmd`, `.\alma.exe`).
 */
function commandOf(segment: string): { prog: string; args: string } {
    const words = segment.split(/\s+/);
    let k = 0;
    while (k < words.length && /^[A-Za-z_][A-Za-z0-9_]*=/.test(words[k])) k++;
    const w = (words[k] ?? '').replace(/^['"]|['"]$/g, '');
    return { prog: (w.split(/[\\/]/).pop() ?? '').replace(/\.(exe|cmd)$/i, ''), args: words.slice(k + 1).join(' ') };
}

/**
 * A PowerShell statement that sets the pipe's (or console's) text encoding
 * to UTF-8, a whole statement between ; or newlines.
 */
const PS_UTF8_STATEMENT =
    /(^|[;\n])[ \t]*(?:(?:\$OutputEncoding|\[(?:System\.)?Console\]::(?:Output|Input)Encoding)[ \t]*=[ \t]*)+(?:\[(?:System\.)?Text\.UTF8Encoding\]::new\([ \t]*(?:\$(?:false|true))?[ \t]*\)|\[(?:System\.)?Text\.Encoding\]::UTF8|New-Object[ \t]+(?:System\.)?Text\.UTF8Encoding(?:[ \t]+\$(?:false|true))?)[ \t\r]*(;|\n|$)/gi;

/**
 * A PowerShell command without the statements that make its pipe UTF-8.
 * Windows PowerShell pipes text to a program (`@'…'@ | alma lead spawn "t"
 * --file -`) in ASCII unless $OutputEncoding says otherwise, and every
 * Chinese character of a brief reached the thread as '?'; the lead's own
 * fix was refused (X: @lingran7031).
 */
export function stripUtf8Encoding(command: string): string {
    for (;;) {
        const next = command.replace(PS_UTF8_STATEMENT, '$1$2');
        if (next === command) return command;
        command = next;
    }
}

/**
 * Whether a lead may run this Bash command (a PowerShell one with `ps`):
 * null when it may, else why not. A lead directs; its threads do the work
 * (docs/lead.md, "Lead mode").
 */
export function leadBashRefusal(command: string, depth = 0, ps = false): string | null {
    if (depth > 4) return 'too deeply nested';
    if (ps) command = stripUtf8Encoding(command);
    const s = scan(stripHeredocs(command, ps), ps);
    if (s.backtick) return 'backticks are not allowed in a lead; use $( … )';
    if (s.writes) return 'a lead does not write files (no > redirection)';
    for (const seg of s.segments) {
        if (/^(\(|\{|if |for |while |until |case |function )/.test(seg)) return 'shell blocks are not allowed in a lead';
        const { prog, args } = commandOf(seg);
        if (!prog) continue;
        if (LEAD_PS_PROGRAMS.has(prog.toLowerCase())) {
            if (seg.includes('{')) return 'a lead does not run script blocks';
            continue;
        }
        if (!LEAD_PROGRAMS.has(prog)) return `\`${prog}\` is not available to a lead`;
        if (prog === 'sed' && (/(^|\s)-[a-zA-Z]*i/.test(seg) || !/(^|\s)-[a-zA-Z]*n/.test(seg))) return 'a lead runs sed only as `sed -n` (no -i)';
        if (prog === 'alma' && /^(run|exec|shell|computer|browser (click|type|eval))\b/.test(args))
            return 'a lead does not run that alma command; hand the work to a thread';
    }
    for (const sub of s.substitutions) {
        const why = leadBashRefusal(sub, depth + 1, ps);
        if (why) return why;
    }
    return null;
}

export function leadBashDenial(why: string): string {
    return (
        `Refused: ${why}. This conversation is a lead: it plans, starts threads and follows them, and does not do the work itself. ` +
        'Start a thread for it: `alma lead spawn [--agent claude|codex|alma] [--workspace WS] [--cwd DIR] "<title>" "<everything it needs>"`, ' +
        'or read a thread with `alma lead read <n>`.'
    );
}

// ── Texts ───────────────────────────────────────────────────────────

/** A long text by its start and, twice as much, its end, where a report says what was checked and a chat what it asks. */
export function clipEnds(s: string, n: number): string {
    const t = s.trim();
    if (t.length <= n) return t;
    const mark = '\n[…]\n';
    let head = Math.floor((n - mark.length) / 3);
    let tail = t.length - (n - mark.length - head);
    // Not through a character of two units.
    if ((t.charCodeAt(head - 1) & 0xfc00) === 0xd800) head--;
    if ((t.charCodeAt(tail) & 0xfc00) === 0xdc00) tail++;
    return t.slice(0, head).trimEnd() + mark + t.slice(tail).trim();
}

export const clip = (s: string | null | undefined, n: number) => {
    const t = (s ?? '').trim();
    return t.length > n ? `${t.slice(0, n - 1).trimEnd()}…` : t;
};

export interface ReportItem {
    n: number;
    title: string;
    agent: LeadAgent;
    computer: string | null;
    state: ChildState;
    lastReply: string | null;
}

const STATE_WORDS: Record<ChildState, string> = {
    starting: 'is starting',
    working: 'is working',
    needs_you: 'needs the user (a permission prompt or a question)',
    done: 'finished',
    idle: 'stopped',
    error: 'stopped with an error',
    stopped: 'was stopped',
    missing: 'is gone (its chat was closed)',
};

/** How much of each thread's last reply goes in one report to the lead. */
export function reportShare(threads: number): number {
    return Math.max(1_200, Math.min(3_000, Math.floor(12_000 / Math.max(threads, 1))));
}

/** The message a lead gets when threads stop. */
export function reportText(items: ReportItem[], remaining: number): string {
    const lines = [`<lead-report> ${items.length === 1 ? 'A thread' : `${items.length} threads`} of yours stopped.`];
    for (const it of items) {
        const where = it.agent === 'alma' ? 'Alma' : `${AGENT_LABELS[it.agent]}${it.computer ? ` on ${it.computer}` : ''}`;
        lines.push('', `#${it.n} "${it.title}" (${where}) ${STATE_WORDS[it.state]}.`);
        if (it.lastReply) lines.push(`Its last reply:\n${clipEnds(it.lastReply, reportShare(items.length))}`);
    }
    lines.push(
        '',
        remaining > 0
            ? `${remaining} other thread${remaining === 1 ? ' is' : 's are'} still working.`
            : 'No other thread is working.',
        'Decide what comes next. A thread that says it is done without saying what it ran and what that showed goes back (`alma lead send <n>`). Otherwise follow up, start more threads, read one in full (`alma lead read <n>`), or tell the user where things stand: one digest of all the threads, in place of your last one; one line when nothing changed for them. </lead-report>'
    );
    return lines.join('\n');
}

/** The first message of a thread a lead starts. */
export function childBrief(input: { leadTitle: string; leadRef: string; title: string; brief: string; n: number; isolated?: boolean }): string {
    if (input.isolated) {
        return [
            input.brief.trim(),
            '',
            `---`,
            `You are an isolated blind-review thread (#${input.n}: "${input.title}"). ` +
                'Work strictly from the prompt and materials provided in this conversation. ' +
                'Do NOT look up past conversations, memories, user background, or external project context. ' +
                'When finished, end with a concise report of your findings, your reasoning, what each finding rests on (the passage, the figure, the calculation), and any caveats — the coordinator reads your last reply. ' +
                'If you need a decision only the user can make, end with the question, its options and what each one leads to, and stop.',
        ].join('\n');
    }
    return [
        input.brief.trim(),
        '',
        `---`,
        `You are thread #${input.n} ("${input.title}") of the lead "${input.leadTitle}" (${input.leadRef}). ` +
            'Do this piece as scoped, and check it before you call it done. End with a short report — the lead reads your last reply: what you changed (files, branch, commits, pull request); what you checked, as each command or step you ran and what it showed; what you did not check, and why; anything left open. The lead sends back a report that does not say what was checked. ' +
            'If you need a decision only the user can make, end with the question, its options and what each one leads to, and stop.',
    ].join('\n');
}

/**
 * A folder as another computer should read it: one under this computer's
 * home goes as `~/…`, which that computer's Alma takes as its own home
 * (herdr task.ts). A path of this computer only (/Users/me/…) would name a
 * folder the other one does not have, and herdr's shell would not start in it.
 */
export function remoteCwd(cwd: string, home: string): string {
    const h = home.replace(/[\\/]+$/, '');
    if (!h) return cwd;
    const same = (a: string, b: string) => (/^[A-Za-z]:/.test(h) ? a.toLowerCase() === b.toLowerCase() : a === b);
    if (same(cwd.replace(/[\\/]+$/, ''), h)) return '~';
    const head = cwd.slice(0, h.length);
    const sep = cwd[h.length];
    if (same(head, h) && (sep === '/' || sep === '\\')) return '~/' + cwd.slice(h.length + 1).replace(/\\/g, '/').replace(/\/+$/, '');
    return cwd;
}

/** The first message of a conversation handed off. */
export function handoffBrief(input: {
    fromRef: string;
    fromTitle: string;
    fromAgent: LeadAgent;
    summary: string;
    note: string;
    readCommand: string;
    /** The earlier session's file (Claude Code's `<session>.jsonl`, Codex's rollout, …); null for an Alma chat. */
    sessionFile?: string | null;
    /** The computer that file is on, when it is not the one the next agent runs on. */
    sessionFileOn?: string | null;
}): string {
    const out = [
        `This conversation continues one handed off from ${input.fromAgent === 'alma' ? 'an Alma chat' : AGENT_LABELS[input.fromAgent]}: "${input.fromTitle}" (${input.fromRef}).`,
    ];
    if (input.sessionFile) out.push(`Its full session file: \`${input.sessionFile}\`${input.sessionFileOn ? ` (on ${input.sessionFileOn})` : ''}`);
    out.push('', '## Where it stands', input.summary.trim());
    if (input.note.trim()) out.push('', '## What to do now', input.note.trim());
    const more = input.sessionFile && !input.sessionFileOn ? `in that session file, or with \`${input.readCommand}\`,` : `with \`${input.readCommand}\``;
    out.push('', `Read more of the earlier conversation ${more} when you need a detail it does not give here.`);
    return out.join('\n');
}

/** The handoff's summary without a model: the conversation's last messages, clipped. */
export function excerptSummary(messages: { role: string; text: string }[], max = 6000): string {
    const out: string[] = [];
    let used = 0;
    for (let i = messages.length - 1; i >= 0; i--) {
        const m = messages[i];
        const line = `**${m.role === 'user' ? 'User' : 'Assistant'}:** ${clip(m.text, 1500)}`;
        if (used + line.length > max && out.length) break;
        out.unshift(line);
        used += line.length;
    }
    return out.join('\n\n') || '(the earlier conversation had no messages)';
}

export function transcriptText(messages: { role: string; text: string }[]): string {
    return messages.map(m => `${m.role === 'user' ? 'User' : m.role === 'assistant' ? 'Assistant' : m.role}: ${m.text.trim()}`).join('\n\n');
}

/** The lead's standing instructions, given with each of its turns. */
export function leadContext(input: {
    ref: string;
    title: string;
    goal: string;
    children: { n: number; title: string; agent: LeadAgent; computer: string | null; state: ChildState; archived: boolean; isolated?: boolean }[];
}): string {
    const live = input.children.filter(c => !c.archived);
    const roster = live.length
        ? live
              .map(
                  c =>
                      `  #${c.n} ${c.title} — ${c.agent === 'alma' ? 'Alma' : AGENT_LABELS[c.agent]}${c.computer ? ` on ${c.computer}` : ''}${c.isolated ? ', isolated' : ''}, ${c.state.replace('_', ' ')}`
              )
              .join('\n')
        : '  (none yet)';
    return `<lead-mode>
You are the lead of this conversation (${input.ref}). You direct the work; threads do it. You plan, split the goal into pieces that can run on their own, start a thread for each, follow them, check their results, and keep the user informed. You never edit files, run builds or tests, or browse yourself — your Bash runs only \`alma …\` and read-only text filters.
${input.goal.trim() ? `\nGoal: ${input.goal.trim()}\n` : ''}
Threads:
${roster}

How:
- \`alma lead spawn [--agent alma|claude|codex|pi|omp|amp|opencode|devin|hermes|agy|grok|codebuddy] [--computer NAME] [--workspace WS] [--cwd DIR] [--new-workspace] [--model M] [--effort E] [--isolated] "<title>" --file - <<'EOF'\` … \`EOF\`: a thread with its own context. Give it everything it needs: the goal, the files and constraints, what done looks like, how to check it. A coding agent (claude, codex, pi, omp, amp, opencode, devin, hermes, agy, grok) works in an existing project workspace (\`--workspace <name|id>\`, plus optional \`--cwd\` for a subfolder or git worktree; default \`--cwd\` is this chat's project folder, and git worktrees of an open workspace auto-fold into the main repo workspace; pass \`--new-workspace\` only when intentionally opening a brand-new workspace); \`--computer <name>\` runs it on another of the user's computers, the one that has the project (\`alma herdr computers --workspaces\` lists each computer's workspaces; \`--computer auto\` picks it and says why, or refuses with the reason — tell the user). \`alma\` is an Alma chat (research, writing, tools). Pass \`--isolated\` (Alma chats) for blind review, adversarial/red-team critique, independent valuation, or competing proposals: it starts in a clean context with no personal memory, user profile, project background, activity context, cross-session time clues, or parent thread title — only your brief and system safety rules.
- \`alma lead wait [<n> …] [--any] [--timeout 9m]\`: block until threads stop; prints each one's last reply. Run it with Bash's \`timeout_ms\` set to 600000. You do not have to wait: end your turn once the threads are running, and the ones that stop are reported to you in a <lead-report> message.
- \`alma lead send <n> "<text>"\`: a follow-up or correction to a thread.
- \`alma lead read <n> [--limit 40]\`: a thread's conversation, when its last reply is not enough.
- \`alma lead status\`: every thread and its state.
- \`alma lead archive <n>\`: hide a thread that is finished with.
Run independent pieces in parallel (spawn them all, then wait). A piece is done when its report says what was run and what that showed, and that covers the brief; when it does not, send the thread back (\`alma lead send <n>\`) before you tell the user it is done.
Before you start another round of work or widen the scope, hold it against the goal and the user's latest instructions: what would it change for them? When what the threads found already answers the goal, stop and report it instead of refining one piece further. That never drops something the user asked for, or a real problem that is still open. Make this check silently, unless the direction really changes or the choice is the user's.
What you tell the user is one digest of all the threads, complete on its own, in place of your last one — not a message per thread. Group it by who has to act, leave out empty groups, and use a short table when there are several threads:
- Needs you: the thread, what it asks (a permission prompt or a question in its chat), and what each answer leads to ("yes: it merges and goes out").
- Finished: what came of it, and what shows that it works.
- Running: what is still being done.
When nothing changed for the user, one line is enough.
</lead-mode>`;
}

/** The handoff summary prompt for the tool model. */
export const HANDOFF_SUMMARY_SYSTEM = `You write the handoff note for a conversation that another agent will continue.
From the conversation, write in Markdown, in the conversation's language:
- the goal, and what has been decided;
- what is done (files, branches, commits, commands, results);
- what is open or was about to happen next;
- the facts the next agent needs that are not obvious (paths, names, constraints the user gave, things that failed).
Be specific and brief (at most ~400 words). Do not invent anything the conversation does not say. No preamble.`;
