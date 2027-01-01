# Lead

A **lead** is a conversation that directs work instead of doing it. It
thinks, splits the goal, starts **threads** that do the pieces, sends them
follow-ups, waits for them, reads their results and reports to the person.
Each thread runs where its work is: an Alma chat on this server, or a coding
agent (Claude Code, Codex, pi, omp, Amp, OpenCode, Devin, Hermes, Antigravity, Grok
Build, CodeBuddy Code) in herdr on this computer or on another of the user's computers.

It follows the shape the agent products converged on in 2026 (Amp's Spaces
and Puck, Anthropic's Managed Agents "brain and hands", Cursor's
self-hosted workers):

| Idea | In Alma |
|---|---|
| Reasoning apart from execution | The lead keeps the plan and the conversation; it has no tools that touch files or run programs (its Bash runs only `alma` and text filters). The work runs in the threads, each with its own context window and working copy, on the machine that has the code. |
| One owner of each conversation's state | Every thread's transcript stays where it lives (Alma's database, the agent's session file). The lead holds **references** (`alma:<id>`, `herdr:<pane>`, `herdr:<computer>/<pane>`), never copies. |
| Context by reference | `alma lead read <thread>` reads any thread's latest messages on demand; a handoff brief names the source so the next agent can read more. |
| Live cards | Every client shows a lead's threads as live cards (state, last reply), the chat a thread belongs to, and where a conversation was handed off. |
| Report back | When a thread stops (done, needs the person, error) the lead is told, as a message, unless it was already waiting on it. |
| Evidence | A thread's report says what it ran and what that showed; the lead sends back one that does not. |
| One digest | The lead tells the person where all the threads stand in one message grouped by who has to act (needs you, finished, running), in place of its last one. |

## References

- `alma:<threadId>`: an Alma chat.
- `herdr:<pane>`: a herdr chat on this computer (`w2:p7`, `hc:…`).
- `herdr:<computerId>/<pane>`: a herdr chat on another computer (16 hex id, as `alma herdr computers` lists).
- In the CLI a lead's threads can also be named `#n` (their number in that lead).

A lead is any conversation: an Alma chat (`alma:<id>`) or a herdr chat
(`herdr:<pane>`, e.g. Claude Code leading Codex workers). Starting threads
does not change the conversation; **lead mode** (`active`) is a switch, for
Alma chats and herdr chats on this computer: the tool limits and the lead
instructions. Reports reach every lead, in lead mode or not.

## Storage

`<userData>/leads/leads.json` (one file, atomic writes):

```json
{
  "version": 2,
  "leads": { "<leadRef>": { "ref": "", "title": "", "goal": "", "active": true, "createdAt": 0, "updatedAt": 0,
                             "children": [ { "ref": "", "n": 1, "agent": "claude", "computer": null, "title": "", "origin": "spawn",
                                              "brief": "", "createdAt": 0, "archived": false, "lastState": "", "reportedState": "",
                                              "phase": "review", "pulls": [ { "url": "", "state": "OPEN" } ] } ] } },
  "handoffs": [ { "from": "<ref>", "to": "<ref>", "agent": "claude", "computer": null, "title": "", "note": "", "at": 0 } ]
}
```

Version 1 put every lead in lead mode; reading it takes herdr chats out
(herdr chats had no lead mode then).

## HTTP API (Node, `electron/lead/`; Go proxies, rows in `noderoutes.json`)

All bodies are JSON. Errors are `{error: string}` with 400/404/409/503.

### Types

```ts
type Agent = 'alma' | 'claude' | 'codex' | 'pi' | 'omp' | 'amp' | 'opencode' | 'devin' | 'hermes' | 'agy' | 'grok' | 'codebuddy';
type State = 'starting' | 'working' | 'needs_you' | 'done' | 'idle' | 'error' | 'stopped' | 'missing';
type Computer = { id: string; label: string } | null;           // null = this computer
type Open = { threadId?: string; pane?: string; computer?: Computer };  // what a client opens

type Child = {
  ref: string; n: number; agent: Agent; kind: 'alma' | 'herdr'; computer: Computer;
  title: string; origin: 'spawn' | 'handoff' | 'attach';
  state: State; lastReply: string | null;      // ≤ 600 chars, the thread's last answer
  updatedAt: number;                           // ms, last state change
  archived: boolean; open: Open;
  ask?: Ask;                                   // needs_you: what it waits for ("Needs you"); absent when it can't be told
  phase?: 'review' | 'merging' | 'settled' | 'ci_failed';  // where a stopped thread's work stands ("Pull requests"); absent when it isn't known
  pr?: PR;                                     // its own pull request
};
type Ask = {
  id: string;                                  // names this question: an answer to another one is refused
  source: 'question' | 'approval' | 'screen';  // AskUserQuestion, a tool approval, the choice on a coding agent's screen
  title: string; detail: string; code: string; // what it is about, why, the command or rows as they are; '' for none
  danger?: true;
  questions: { header: string; question: string; multi: boolean; custom: boolean; secret?: true;
    options: { label: string; description: string; kind?: 'allow_once' | 'allow_always' | 'deny' | 'text'; checked?: true }[] }[];
};
type PR = { number: number; url: string; title: string; state: 'OPEN' | 'MERGED' | 'CLOSED'; draft: boolean; branch: string; base: string;
  checks: 'pending' | 'success' | 'failure' | null; mergeable: string; review: string | null };
type LeadInfo = { ref: string; title: string; goal: string; active: boolean; createdAt: number; open: Open };
type LinkRef = { ref: string; agent: Agent; kind: 'alma' | 'herdr'; computer: Computer; title: string; at: number; open: Open };
```

### Endpoints

| Method | Path | Body / query | Answer |
|---|---|---|---|
| GET | `/api/lead/links` | `ref`, `etag?` | `{unchanged:true}` or `{etag, ref, lead: LeadInfo\|null, children: Child[], ledBy: LeadInfo\|null, handoffFrom: LinkRef\|null, handoffTo: LinkRef[]}` — everything a chat view shows. Poll every 2 s while the chat is open. `children` includes archived ones (clients hide them unless asked). |
| GET | `/api/lead/all` | | `{leads: [{ref, title, goal, active, open, counts:{total, working, needs_you, done}}]}` — `needs_you` counts `ci_failed` threads too. |
| POST | `/api/lead/start` | `{ref, goal?, title?, self?}` | `LeadInfo` (lead mode on, for an Alma chat or a herdr chat on this computer; 400 for one on another computer). A herdr chat is told (typed once it is idle) unless `self` (the chat switched itself, `alma lead start`). |
| POST | `/api/lead/stop` | `{ref, self?}` | `LeadInfo` (lead mode off; its threads stay listed and keep reporting) |
| POST | `/api/lead/gate` | header `x-lead-pane`, query `agent`, body: the agent's PreToolUse hook input | text: `allow`, or `deny` and the reason on the next lines. The herdr lead mode hook's question (below). |
| POST | `/api/lead/goal` | `{ref, goal}` | `LeadInfo` |
| POST | `/api/lead/spawn` | `{lead, agent?, title, brief, computer?, cwd?, workspace?, projectId?, model?}` | `Child` (201). `agent` defaults to the user's coding agent when a folder is given, else `alma`. |
| POST | `/api/lead/send` | `{child, text, lead?}` | `{ok:true, steered?:bool}`; 409 when the herdr chat is mid-turn. |
| POST | `/api/lead/wait` | `{children: string[], any?: bool, timeoutMs?: number ≤ 280000, lead?}` | `{children: Child[], timedOut: bool}` — returns when all (or, with `any`, one) of them stopped. Marks the returned states reported. A stopped child whose reply is longer than `lastReply` also has `report` (≤ 6000 chars, its start and its end). |
| GET | `/api/lead/read` | `child`, `limit?` (messages, default 20) | `{ref, title, state, text}` — plain text transcript excerpt, newest last. |
| GET | `/api/lead/detail` | `lead`, `child` | `{child: Child, says: string\|null, pr: PR\|null}` — a thread for the panel: its row, what it last said (≤ 6000 chars, its start and its end; its reply so far while it works) and its pull request, else the one of its branch. Poll every 2 s while it is open. `pr` is looked up in the background, so the first answer may not have it yet. |
| POST | `/api/lead/answer` | `{lead?, child, ask: string, answers: {selected?: number[], text?: string}[]}` | `Child` — the user's answer to the thread's `ask`: one entry a question, `selected` its options from 1, `text` words of their own where `custom`. 400 for an answer the question can't take, 409 when it asks something else by now or nothing, 501 where the server can't answer threads. |
| POST | `/api/lead/attach` | `{lead, child}` | `Child` (an existing thread joins the lead) |
| POST | `/api/lead/archive` | `{lead, child, archived?: bool=true}` | `Child` (hidden from the cards; nothing is stopped) |
| POST | `/api/lead/handoff` | `{from, to: {agent, computer?, cwd?, workspace?, projectId?, model?}, note?}` | `{target: LinkRef, child: Child\|null}` — starts the target with a brief made from the source and the note, records the handoff (source ↔ target), and when the source belongs to a lead, the target joins that lead (origin `handoff`). |
| GET | `/api/lead/targets` | `ref?`, `computer?` | `{agents: [{id: Agent, label, installed}], computers: [{id, label, state, agents?: [{id: Agent, label, installed}]}], computer: string\|null, cwd: string\|null, projectId: string\|null, defaultAgent: Agent}` — what the Hand off dialog offers, prefilled from the source (with per-computer installed coding agents when probed). |

State mapping:

- Alma chat: run-status `running` → `working` (`starting` before its first reply), `done` → `done`, `idle` → `idle`, `error` → `error`, `stopped` → `stopped`; a pending tool approval or AskUserQuestion → `needs_you`.
- herdr chat: `working` → `working`, `blocked` → `needs_you`, `done` → `done`, `idle` → `idle` (or `starting` right after spawn), pane gone → `missing`.

### Needs you

A thread that waits for the user says what it waits for in `ask`: an Alma chat's
AskUserQuestion or tool approval, or the choice on a coding agent's screen,
all in one shape, so a client draws one card for the three and the user
answers from the lead's panel without leaving it. The report to the lead and
`alma lead status` / `wait` carry the question too.

- The answer is the user's. There is no `alma lead` command for it, and the
  skill says so: a lead tells the user what its threads ask.
- The thread is looked at again before an answer goes in, and an answer to a
  question that is no longer there is refused (409), so a tap never lands on
  the next question.
- A client labels `allow_once`, `allow_always` and `deny` in its own words.
- `ask`, `detail` and `answer` are the Go server's (`server-go/internal/lead/ask.go`).
  The Node server has none of them; a client then shows the thread without
  the question, and Open.

### Pull requests

"Done" says that a thread stopped, not where its work is. A stopped thread
says that too, in `phase`:

- `review`: its pull request is open;
- `merging`: and GitHub merges it once its checks pass (auto-merge is on);
- `settled`: it was merged or closed, or the thread opened none and the
  commits it named are in the default branch;
- `ci_failed`: its CI fails and the thread could not fix it. Clients show and
  count it as needing the user.

A draft has no phase. A thread's pull requests are the ones it names in its
messages: opened since the thread began, or the one its folder's branch has.
One that several threads name belongs to the thread that opened it. They are
looked up when a thread stops, every 20 s while someone looks at the lead,
every minute while the lead is in use, else every 5 minutes, and never again
once merged.

A pull request whose CI fails goes back to its thread, with the failed run to
read, once every check has finished and the lead has heard of the stop: up to
3 times, and not again when the thread stops without a new run (it said why).
Then the lead is told, and the thread is `ci_failed` until somebody sends it
on or the checks pass. Only for a conversation in lead mode; a failure older
than a day is left alone. Settings → Git (`git.leadFixCI`, on by default)
switches it off.

All of it is the Go server's (`server-go/internal/lead/pull.go`, looked up
with `gh` and `git`); with the Node server a thread is just done.

### Report back

A monitor checks every lead's unarchived threads every 5 s. When one
moves into `done`, `needs_you`, `error` or `stopped` and that state was not
already handed to the lead (by `wait`), the lead gets one message listing the
threads that stopped and their last replies (several stops within 8 s go in
one message):

- an Alma lead: a turn started with that message (`alma thread send`'s path, `fromThreadId` the thread), only while the lead is not mid-turn;
- a herdr lead: typed into its chat once it is idle.

A long reply goes in by its start and its end (up to 3000 chars, less when
many threads stop at once): the end is where a report says what was checked
and where a chat asks its question.

What makes a piece done is in the prompts (`childBrief`, `leadContext`,
`reportText`, the `lead` skill): the thread ends with what it changed, what
it checked (each command or step and what it showed), what it did not check
and why. The lead reads that against the brief and sends the thread back
when it is missing. To the person it writes one digest, complete on its own;
a question comes with what each answer leads to.

## CLI: `alma lead`

```
alma lead start [--goal <text>]                 # this conversation leads (ALMA_THREAD_ID or HERDR_PANE_ID)
alma lead spawn [--agent alma|claude|codex|pi|omp|amp|opencode|devin|hermes|agy|grok|codebuddy] [--computer <name>] [--cwd <dir>|--workspace <ws>|--project <id>]
                [--model <m>] [--effort <e>] [--isolated] <title> (<brief> | --file <path|->)  # prints the thread's ref
alma lead send <thread> [--effort <e>] (<text> | --file <path|->)
alma lead wait [<thread>...] [--any] [--timeout 30m]                  # all unfinished threads by default
alma lead status [--json]
alma lead read <thread> [--limit 20]
alma lead attach <ref> | archive <thread>
alma lead handoff [--to alma|claude|codex|pi|omp|amp|opencode|devin|hermes|agy|grok|codebuddy] [--computer <name>] [--cwd <dir>] [--model <m>] [--effort <e>] [<note>]   # hand this conversation off
```

`<thread>` is a ref or `#n`. The lead is the calling conversation unless
`--lead <ref>` is given.

## Lead mode (Alma chats)

- Tools: `Bash` (only `alma …` and text filters: `head tail grep jq wc sort cat echo printf sed -n date sleep`; no redirection into files), `Skill`, `WebSearch`, `WebFetch`, `AskUserQuestion`. Everything else is off for the lead's turns.
- The `lead` skill is always loaded; it tells the model to plan, delegate, follow up and report, never to do the work itself.
- Its threads start in the lead's project (folder) unless told otherwise.

## Lead mode (herdr chats)

Alma cannot take tools away from Claude Code or Codex, so lead mode there is
a note plus a gate (`electron/lead/hook.ts`):

- **Note.** Switching it from a client types a short note into the chat once
  it is idle: lead mode on (start threads with `alma lead spawn`, follow
  up, report; do not edit files or run programs) or off. A switch and its
  undo before the chat heard either send nothing.
- **Gate.** `<userData>/leads/lead-gate.sh` (`<userData>/leads/lead-gate.ps1`
  via PowerShell on Windows) is registered once as a PreToolUse hook
  (`matcher: "*"`) in `~/.claude/settings.json` and `~/.codex/hooks.json`,
  when those agents are set up. Grok Build runs the hooks in
  `~/.claude/settings.json` too, with its own tool names and camelCase keys
  (`toolName`, `toolInput`, alongside `tool_name`, `tool_input`). It is inert in every
  chat but those in lead mode: it finds the chat's pane (`HERDR_PANE_ID`,
  or `hc:$HC_TERMINAL_ID`), looks for `<userData>/leads/panes/<pane>` (the
  pane id with bytes outside `[A-Za-z0-9._-]` as `_`, holding this Alma's
  URL) and exits 0 at once when there is none. Otherwise it asks
  `/api/lead/gate`; on `deny` it prints the reason and exits 2, which
  refuses the call. Alma unreachable → allowed (a chat is never stuck).
- **Allowed** in lead mode: the shell, for `alma …` and text filters (as
  for an Alma lead), reading (`Read`, `Grep`, `Glob`, `LS`: the shell's
  `cat` could anyway, and the lead reads its skill), `Skill`, `WebSearch`,
  `WebFetch`, `AskUserQuestion`, `TodoWrite`, `Task*`, `ToolSearch`, plan
  mode; Codex's `shell` / `exec_command` (checked the same way),
  `web_search`, `update_plan`; Grok Build's `run_terminal_command`
  (checked), `read_file`, `grep`, `list_dir`, `web_*`, `todo_write`,
  `ask_user_question`, its command-output tools and plan mode.
  Everything else (edits, writes, MCP tools, subagents) is refused.
- **PowerShell.** Claude Code's `PowerShell`, a Codex argv
  `["powershell.exe", …, "-Command", "<script>"]`, and on Windows Grok's
  `run_terminal_command` and Codex's `shell_command` are checked as
  PowerShell: a backslash escapes nothing (`--cwd "C:\dir\"`), an
  `@'…'@` here-string is a brief fed in, `2>$null` is harmless, `alma.cmd`
  / `alma.exe` / `& "…\alma.cmd"` are alma, and `Select-Object`,
  `Select-String`, `Get-Content` and the like are text filters (no script
  blocks).
- Agents read their hooks when a session starts: a chat already running
  when the hook is first installed has only the note until it restarts.
  Codex runs a new hook once the user trusts it (its `/hooks` review);
  Alma does not trust it for them. pi and agy get the note only.

## Clients

All three clients (desktop `desktop-native`, iOS, Android) show the same:

1. **Lead strip** over the composer of a chat that leads threads (Alma chat
   or herdr chat): a dot per unarchived thread (working ones breathe,
   needs-you in the primary color, done a small check), then
   `3 threads · 1 needs you`. Click opens the Lead panel.
2. **Lead panel** (desktop: the right panel; mobile: a sheet): the goal
   (editable), Lead mode switch (Alma chats and herdr chats on this
   computer), then one card per thread:
   agent mark and title; `agent · computer · state · 3m`; the last reply in
   two muted lines. Click opens the thread; menu: Open, Archive. Archived
   ones fold under "Archived (n)".
3. **Banners** at the top of a conversation, one line each, muted:
   `Led by <lead title>` (opens the lead), `Continued from <title>`,
   `Continued in <title> · Claude Code on Mac mini`.
4. **Hand off…** in the conversation menu of Alma chats and herdr chats: a
   real modal with Agent (Alma and every installed Herdr coding agent on the
   selected computer: Claude Code, Codex, pi, omp, Amp, OpenCode, Devin,
   Hermes, Antigravity, Grok Build, CodeBuddy Code), Computer (this one and the paired ones), Folder
   (prefilled; only for coding agents), and a note. Hand off opens the new
   conversation.
5. **New lead**: in the new-chat menu (Alma chats), and **Lead mode** in
   the menu of an Alma chat and of a herdr chat on this computer. A chat in
   lead mode has the composer placeholder "Describe the goal — the lead
   splits it into threads".

Monochrome; the primary color only for what is about the person (needs you).
