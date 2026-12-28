/**
 * Shared vectors for electron/active-work.ts and its Go twin
 * (server-go/internal/compaction/activework.go). This test checks Node
 * against the committed JSON; ALMA_WRITE_ACTIVE_WORK_VECTORS=1 rewrites it.
 * Go's TestActiveWorkVectors reads the same file.
 */
import * as fs from 'node:fs';
import * as path from 'node:path';

import { describe, expect, it } from 'vitest';

import { activeWorkBlockOf, ensureActiveWork, extractHardFacts, persistedActiveWorkPrompt, resumeHint, userWords, type ActiveWorkSources } from './active-work';

const FILE = path.join(__dirname, '..', 'server-go', 'internal', 'compaction', 'testdata', 'active_work_vectors.json');

const ownBlock = [
    'Some preface the model wrote.',
    '',
    '## Active work',
    '- **Original request:** "修压缩后丢任务" — make it a mechanism',
    '- **Done:**',
    '  1. Node side, commit 8cbf7f224',
    '     with details',
    '  2. tests green',
    '- **In progress:** porting to Go',
    '- **Not done (priority order):**',
    '  1. Go port',
    '  2. release',
    '- **Promised, not yet delivered:** None',
    '- **Waiting on:** CI run 19876543210',
    '- **First next action:** `go test ./internal/compaction/`',
    '- **Hard facts (verbatim):**',
    '  - `branch active-work`',
    '  - worktree ~/dev/wt/alma-active-work',
    '',
    '## Conversation Summary',
    '',
    '### 1. Primary Request and Intent',
    'Fix it.',
].join('\n');

const transcript = [
    'USER:\n[Message sent-at: 2026-11-29 21:35]\n这个任务你 context 压缩之后，竟然就不做了吗？太过分了\n在 pane w2:p6K 里看',
    'ASSISTANT:\ngit worktree add -b active-work ~/dev/wt/alma-active-work origin/main\n[active-work 1a2b3c4] wip\nPushed 0123abcd to main, tag v0.4.1277; build 202611261442',
    'ASSISTANT:\nhttps://github.com/yetone/alma/actions/runs/19876543210 and Run ID: 1234567; 发版 0.4.1278; pane %12',
    'USER:\n<system-reminder>\nnot the user\n</system-reminder>',
].join('\n\n---\n\n');

type Case = { name: string; summary: string; src: ActiveWorkSources };

const cases: Case[] = [
    { name: 'no block, nothing known', summary: 'Just prose.', src: { previous: null, persisted: null, formatted: '', todos: [] } },
    { name: 'no block, transcript', summary: '## Conversation Summary\n\nStuff.', src: { previous: null, persisted: null, formatted: transcript, todos: [] } },
    { name: 'own block complete', summary: ownBlock, src: { previous: null, persisted: null, formatted: transcript, todos: [] } },
    {
        name: 'todos and persisted',
        summary: '## Active work\n- **Original request:** do X\n- **Not done:** None\n\n## Conversation Summary\nbody',
        src: {
            previous: null,
            persisted:
                '<!-- Alma -->\n## Active work\n- **Promised, not yet delivered:** reply on Discord\n- **Hard facts (verbatim):**\n  - `pane w9:pZ`\n  - None',
            formatted: transcript,
            todos: [
                { content: 'Port Go', status: 'in_progress' },
                { content: 'Release', status: 'pending' },
                { content: 'Node side', status: 'completed' },
                { content: '   ', status: 'pending' },
            ],
        },
    },
    {
        name: 'previous block, CJK labels, CR, kelvin',
        summary: '### ACTIVE   WORK\n * **用户诉求：** 继续\r\n- **下一步**: run tests\n- **K\u212Aelvin fact:** x\n# End\nafter',
        src: { previous: ownBlock, persisted: null, formatted: 'USER:\n' + 'é'.repeat(700), todos: [{ content: 'a\nb', status: 'pending' }] },
    },
    {
        name: 'the request is what the user wrote, not the context in front of it',
        summary: 'Just prose.',
        src: { previous: null, persisted: null, formatted: `USER:\n[Context: ${'rule '.repeat(300)}]\n\n[Message sent-at: x]\n把第三章改完`, todos: [] },
    },
    {
        name: 'fixed point input',
        summary: ensureActiveWork(ownBlock, { previous: null, persisted: null, formatted: transcript, todos: [{ content: 'Port Go', status: 'pending' }] }),
        src: { previous: null, persisted: null, formatted: transcript, todos: [{ content: 'Port Go', status: 'pending' }] },
    },
    {
        name: 'rewritten fact lines',
        summary:
            '## Active work\n- **Hard facts (verbatim):**\n  - 时间：2026-11-29T15:00:30.165Z, (UTC+08:00)；还有 2026-11-29T15:01:12.977Z\n  - see `/tmp/a b` and ver 1.2',
        src: {
            previous:
                '## Active work\n- **Hard facts (verbatim):**\n  - 时间：2026-11-29T15:00:30.165Z（UTC+08:00）\n  - `old wrapped 2026-11-29T15:00:30.165Z`\n  - see `/tmp/a b` (“x”)\n  - lost `/tmp/c` here\n  * plain words only\n  1. [v9.9.9] and 2026-01-01',
            persisted: null,
            formatted: '',
            todos: [],
        },
    },
    {
        name: 'a same-label line updates a prior fact only with a newer value of each identifier it lost',
        summary:
            '## Active work\n- **Hard facts (verbatim):**\n  - Worktrees: `~/dev/wt/alma-voice-fix`, `~/dev/wt/alma-composer-align`\n  - Desktop release: `0.4.1289`',
        src: {
            previous:
                '## Active work\n- **Hard facts (verbatim):**\n  - Worktrees: `~/dev/wt/alma-ticket-export`, `~/dev/wt/alma-composer-align`\n  - Desktop release: `0.4.1285`',
            persisted: null,
            formatted: '',
            todos: [],
        },
    },
    {
        name: 'many facts',
        summary: 'x',
        src: {
            previous: null,
            persisted: null,
            formatted: Array.from({ length: 50 }, (_, i) => `commit ${(0x1000000 + i).toString(16)}0 and w${i}:p${i}`).join('\n'),
            todos: [],
        },
    },
    {
        name: 'finished and retired facts skipped when carrying over or inheriting',
        summary: [
            '## Active work',
            '- **Original request:** finish pending branch',
            '- **Done:** Merged `feat/old-shipped` and retired `23011`',
            '- **In progress:** debugging `feat/live-now` on pane `w9:p1A`',
            '- **Hard facts (verbatim):**',
            '  - Branch: `feat/live-now`',
        ].join('\n'),
        src: {
            previous: [
                '## Active work',
                '- **Done:**',
                '  - Shipped `feat/ancient-done` (commit `1122334`)',
                '- **Hard facts (verbatim):**',
                '  - Branch: `feat/old-shipped` (commit `998877a`)',
                '  - Old port: `23011`',
                '  - Closed PR: `#404` (merged)',
                '  - Pane: `w9:p1A`',
                '  - Worktree: `~/dev/wt/alma-closed-tab`',
            ].join('\n'),
            persisted: null,
            formatted: 'ASSISTANT:\nPane `w9:p1A` still running. Worktree `~/dev/wt/alma-closed-tab` open.',
            todos: [],
        },
    },
    {
        name: 'multi-line label consolidation keeps open sibling and supersedes stale lines',
        summary: ['## Active work', '- **Original request:** release desktop', '- **Hard facts (verbatim):**', '  - Release: `0.4.1295`'].join('\n'),
        src: {
            previous: [
                '## Active work',
                '- **Hard facts (verbatim):**',
                '  - Release: `0.4.1285`',
                '  - Release: `0.4.1289` (still pending verification)',
            ].join('\n'),
            persisted: null,
            formatted: '',
            todos: [],
        },
    },
    {
        name: 'bounded facts pin open-work handles ahead of older unpinned facts',
        summary: [
            '## Active work',
            '- **Original request:** verify pinned handle',
            '- **In progress:** watching `~/dev/wt/alma-pin-me`',
            '- **Hard facts (verbatim):**',
            '  - Pinned worktree: `~/dev/wt/alma-pin-me` (port `23099`)',
            ...Array.from({ length: 34 }, (_, i) => `  - Item ${i}: \`handle-${String(i).padStart(2, '0')}\``),
        ].join('\n'),
        src: {
            previous: ['## Active work', '- **Hard facts (verbatim):**', '  - Unpinned old branch: `feat/very-old-00`'].join('\n'),
            persisted: null,
            formatted: '',
            todos: [],
        },
    },
];

const factTexts = [
    transcript,
    ownBlock,
    'checkout -b feat/x then switch -c y; worktree add ../a b c -B z\nOn branch main\nbranch: dev',
    '/Users/me/dev/wt/foo /home/u/.worktrees/bar /Volumes/D/r/worktrees/baz ~/wt/q',
    '版本0.1.2 Version: 1.2.3 releases v4.5.6 tags 7.8.9 tag=v1.0.0 x发版 2.0.0',
    '[main abcdef1] msg\n[x/y 1234567] m\ncommitted: deadbeef cherry-picked cafebabe1 Merged abc',
    '202613011200 202611301260 202611302400 2026113012599',
];

/** What the model was sent for one message: the turn's context, then the user's own words. */
const withContext = (words: string) =>
    `[Context: <reminder>date</reminder>\n\nEMOTION SYSTEM — ${'rule '.repeat(300)}]\n\n[Message sent-at: 2026-12-28 03:00:00 Mon]\n${words}`;

const messageTexts = [
    withContext('把第三章改完\n再跑一遍测试'),
    withContext(''),
    '[Context: x]\n\n[Message sent-at: x]',
    'plain ask',
    'I see "[Message sent-at: x]" in the log\nwhy?',
    '[Message sent-at: a]\none\n[Message sent-at: b]\ntwo',
    '',
];

function build() {
    return {
        words: messageTexts.map(text => ({ text, out: userWords(text) })),
        ensure: cases.map(c => ({ ...c, out: ensureActiveWork(c.summary, c.src) })),
        facts: factTexts.map(text => ({ text, out: extractHardFacts(text) })),
        blocks: [
            ownBlock,
            cases[4].summary,
            '',
            'no block',
            '## Active wor\u212A\n- **Done:** x',
            '## active work\n- **Done:** a\u2028b\n- **Next step:** n',
        ].map(text => ({ text, out: activeWorkBlockOf(text) })),
        hints: [
            { block: '', objective: '', out: resumeHint('', '') },
            { block: activeWorkBlockOf(ownBlock), objective: '继续', out: resumeHint(activeWorkBlockOf(ownBlock), '继续') },
        ],
        persisted: [
            { persisted: '', todos: [], out: persistedActiveWorkPrompt('', []) },
            {
                persisted: ownBlock,
                todos: [{ content: 'A', status: 'pending' }],
                out: persistedActiveWorkPrompt(ownBlock, [{ content: 'A', status: 'pending' }]),
            },
            { persisted: '', todos: [{ content: 'B', status: 'completed' }], out: persistedActiveWorkPrompt('', [{ content: 'B', status: 'completed' }]) },
        ],
    };
}

describe('active work vectors (shared with Go)', () => {
    it('match the committed testdata', () => {
        const vectors = build();
        const text = `${JSON.stringify(vectors, null, 2)}\n`;
        if (process.env.ALMA_WRITE_ACTIVE_WORK_VECTORS === '1') fs.writeFileSync(FILE, text);
        expect(fs.readFileSync(FILE, 'utf8')).toBe(text);
    });

    it('ensureActiveWork is a fixed point on every vector', () => {
        for (const c of build().ensure) expect(ensureActiveWork(c.out, c.src)).toBe(c.out);
    });
});
