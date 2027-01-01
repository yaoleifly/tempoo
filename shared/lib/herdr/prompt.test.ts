import fs from 'fs';
import path from 'path';
import { describe, expect, it } from 'vitest';
import { inputBoxShows, isFreeText, parsePrompt } from './prompt';

// Real agy screens, shared with every client (see its README).
const AGY = path.join(__dirname, '..', '..', '..', 'desktop-native', 'internal', 'herdr', 'testdata', 'agy-screens');
const agy = (name: string) => fs.readFileSync(path.join(AGY, name), 'utf8');

describe('a numbered list the agent wrote is no question', () => {
    // X: @Orz_C, 2026-12-08: idle agy's answer ended in "1. … 2. …" and the
    // phone showed the two items as choices to pick.
    it('reads no choice in idle agy whose answer ends in a numbered list', () => {
        for (const name of ['report-2026-12-08-idle-list.txt', 'idle-list.txt']) {
            expect(parsePrompt(agy(name)), name).toBeNull();
            expect(inputBoxShows(agy(name)), name).toBe(true);
        }
    });

    it('still reads agy approval and its question', () => {
        const approval = parsePrompt(agy('approval.txt'));
        expect(approval?.question).toBe('Run this command?');
        expect(approval?.options.map(o => o.label)).toEqual([
            'Yes, run command',
            "Yes, and always allow in this conversation for commands that start with 'date +%s > stamp.txt'",
            "Yes, and always allow for commands that start with 'date +%s > stamp.txt' (Persist to settings.json)",
            'No, cancel',
        ]);
        expect(approval?.cursor).toBe(0);
        const question = parsePrompt(agy('question.txt'));
        expect(question?.question).toBe('Question 1/1: Do you prefer red or blue?');
        expect(question?.options.map(o => o.label)).toEqual(['Red', 'Blue', 'Write-in...']);
        expect(question?.cursor).toBe(0);
        expect([0, 1, 2].map(i => isFreeText(question!, i))).toEqual([false, false, true]);
        for (const name of ['approval.txt', 'question.txt']) expect(inputBoxShows(agy(name)), name).toBe(false);
    });

    // X: @blankrezzz, 2026-12-13: agy 1.5.30 wraps a long choice back to the first column, or puts it all under
    // its number (Chinese). The choices read their first row only, or the keys line as one more.
    it("reads agy's wrapped choices whole", () => {
        const wrapped = parsePrompt(agy('question-wrapped.txt'));
        expect(wrapped?.question).toBe('Question 1/1: Which database would you like to use?');
        expect(wrapped?.options.map(o => o.label)).toEqual([
            '(Recommended) PostgreSQL - A powerful, open-source object-relational database system known for reliability, feature robustness, and ACID compliance.',
            'SQLite - A lightweight, serverless, self-contained SQL database engine ideal for local storage, embedded apps, and small-to-medium workloads.',
            'MySQL - A widely used open-source relational database management system optimized for high-read web applications and broad ecosystem support.',
            'DuckDB - An in-process analytical SQL database management system designed for fast OLAP queries on structured data.',
            'Write-in...',
        ]);
        const cjk = parsePrompt(agy('question-cjk.txt'));
        expect(cjk?.question).toBe('Question 1/1: 下一步先做哪件事？');
        expect(cjk?.options.map(o => o.label)).toEqual([
            '(Recommended) 梳理当前工作区与代码结构：先快速浏览项目目录、关键配置文件与最近提交记录，明确当前上下文与待办事项。',
            '编写或运行自动化测试：针对核心模块补充单元测试或集成测试，并在合适的测试环境上运行验证，确保现有功能稳定可靠。',
            '排查并修复已知问题或性能瓶颈：定位近期出现的报错、边界情况或性能退化点，量化基线后再进行针对性的修复与优化。',
            '整理文档与发布准备：更新接口说明、使用指南或变更日志，检查配置与依赖项是否完整，为后续交付或合并做好准备。',
            'Write-in...',
        ]);
        for (const p of [wrapped, cjk]) expect(p?.cursor).toBe(0);
    });

    // X: @_Orion0o, 2026-12-10: a subagent's call waits in agy's approval panel over the input box; the box
    // under it read as agy finished, and the push said so.
    it('reads no input box under agy\'s approval panel for a subagent', () => {
        expect(inputBoxShows(agy('subagent-approval.txt'))).toBe(false);
        expect(inputBoxShows(agy('file-permission.txt'))).toBe(false);
        const quoted = ['┃ ctrl+k approve · alt+j manage', 'that is what it said.', '─'.repeat(20), '> ', '─'.repeat(20), '? for shortcuts'].join('\n');
        expect(inputBoxShows(quoted)).toBe(true);
    });

    it('reads a list above an input box as the transcript, a cursor on it or not', () => {
        // A message sent as a list sits under a rule with a ">" before it, like a cursor.
        const screen = ['> 1. fix the build', '  2. ship it', '', '● Done.', '', '─'.repeat(40), '> ', '─'.repeat(40), '? for shortcuts'].join('\n');
        expect(parsePrompt(screen)).toBeNull();
    });

    it('wants a menu’s marks on a list with text under it', () => {
        const prose = ['Steps:', '1. Build', '2. Test', '', 'Both pass on CI.', '› Write tests for @filename', '  ⏎ send'].join('\n');
        expect(parsePrompt(prose)).toBeNull();
        // At the bottom of the screen, where the input box was, it stands.
        expect(parsePrompt(['Pick one:', '1. Build', '2. Test'].join('\n'))?.options).toHaveLength(2);
        // Its keys under it.
        expect(parsePrompt(['Pick one:', '1. Build', '2. Test', '', 'Note.', 'Enter to select · Esc to cancel'].join('\n'))?.options).toHaveLength(2);
    });

    it('sees agy input box over subagents, swarm, and overflow panels', () => {
        const rule = '─'.repeat(80);
        const screen = [
            '─'.repeat(60),
            '> 选A，但是你要调整一下。首先，整个场景的质感还是没有像那个原推中那个视频的质感。',
            '  一定的动感在的，比如说他抽完烟进入汽车，然后发动汽车把车开走。',
            '',
            '⣻ Calling MCP tool... 3s',
            rule,
            '>',
            rule,
            '  ● Swarm(Cards)  coordinator: @desktop-ui … · 9 posts',
            '  ● Agent(worker: ui)  Running command · 1m06s',
            '  ↓ 1 more',
            rule,
            'esc to cancel                                     accept-edits · Gemini Neon · xhigh',
        ].join('\n');
        expect(inputBoxShows(screen)).toBe(true);
        expect(parsePrompt(screen)).toBeNull();
    });
});

describe('omp tool-approval dialog', () => {
    const OMP = path.join(__dirname, '..', '..', '..', 'desktop-native', 'internal', 'herdr', 'testdata', 'omp-approval-screens');
    const omp = (name: string) => fs.readFileSync(path.join(OMP, name), 'utf8');

    it('reads omp approval boxes cleanly without bleeding into tool frames above', () => {
        const shot = omp('bash-screenshot.txt');
        const p = parsePrompt(shot);
        expect(p?.question).toBe('Allow tool: bash');
        expect(p?.options.map(o => o.label)).toEqual(['Approve', 'Approve bash for this session', 'Deny']);
        expect(p?.cursor).toBe(0);
        expect(p?.context?.command).toBe('git log -n 15 --oneline; echo "---"; ls -la');
        expect(p?.context?.raw).toBeUndefined();
        expect(inputBoxShows(shot)).toBe(false);
        expect(inputBoxShows(omp('narrow-bash.txt'))).toBe(false);
    });

    it('supports grants, strict mode, drafting mode, ascii/nerd presets, and scrolled details', () => {
        const grants = parsePrompt(omp('grants.txt'));
        expect(grants?.options.map(o => o.label)).toEqual(['Remember across sessions', 'Approve Directory: ~/src', 'Approve File', 'Approve Once', 'Deny']);
        expect(grants?.options[0].checked).toBe(false);
        expect(grants?.cursor).toBe(3);

        const strict = parsePrompt(omp('strict.txt'));
        expect(strict?.cursor).toBeNull();
        expect(strict?.options[0].keys).toEqual([['ctrl+q']]);
        expect(strict?.options[1].keys).toEqual([['esc']]);
        expect(strict?.context?.notes).toEqual(['Critical command pattern matched']);

        const drafting = parsePrompt(omp('drafting.txt'));
        expect(drafting?.cursor).toBeNull();
        expect(drafting?.options[0].keys).toEqual([['ctrl+q']]);
        expect(drafting?.options[1].keys).toEqual([['enter']]);

        for (const name of ['ascii.txt', 'nerd.txt']) {
            const parsed = parsePrompt(omp(name));
            expect(parsed?.question, name).toBe('Allow tool: bash');
            expect(parsed?.context?.command, name).toBe('ls -la');
        }

        const scroll = parsePrompt(omp('scrollbar.txt'));
        expect(scroll?.context?.raw).not.toMatch(/[█│]/);
        expect(scroll?.context?.raw).toContain('Command:\n  ✓ step 1 (allowed: rule)');
    });
});
