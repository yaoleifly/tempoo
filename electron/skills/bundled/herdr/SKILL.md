---
name: herdr
description: Hand coding work to the user's coding agents (Claude Code, Codex, pi) running in herdr, Alma's terminal workspaces, through `alma herdr` — on this computer or on another of the user's computers (`--computer`). Use whenever the user asks for a coding task — fix a bug, build a feature, refactor, review or debug code in one of their projects — instead of writing the code yourself, and whenever the user asks to open, list or check herdr workspaces and chats, and when they want work run on another of their machines or say this one is too slow. Finds the project's herdr workspace, continues a free chat there or opens a new one, and sends it the task.
allowed-tools:
  - Bash
description-zh: "把编程任务交给你在 herdr 里的编程助手（Claude Code、Codex、pi），本机或你的其他电脑"
description-ja: "コーディング作業を herdr のコーディングエージェント（Claude Code、Codex、pi）に任せる。このコンピューターでも他のコンピューターでも"
---

# herdr: coding work goes to the user's coding agents

Alma is a herdr client. The user's coding agents run in herdr: one **workspace** per project (a folder, usually a git repo), and in it **chats**, each a tab with an agent (Claude Code, Codex, pi or agy). The user follows and answers those chats in Alma, on the Mac and on the phone.

So when the user asks you for coding work, don't write the code yourself, and don't dispatch it to a work thread. Hand it to a herdr chat in the right workspace. The chat does the work where the code is, with the user's own agent setup.

Drive herdr only with `alma herdr`. It works from here, from any conversation, on the Mac or from the phone. Don't use the raw `herdr` CLI: its help and its `herdr --skill` are written for an agent running inside a herdr pane ("requires HERDR_ENV=1, otherwise stop"), which you are not, and that rule doesn't apply to `alma herdr`. Don't open the herdr app through computer use or the GUI either, and don't go looking at model or provider settings: `alma herdr` is the whole way in.

## Rule: every herdr chat you mention gets its card

Whenever a reply of yours mentions a herdr chat — you handed it work, you asked how it is doing, you report what it did or that it finished, or you only name its pane id — the same turn must give the user that chat's card. The user can't see what a pane id like `w2:p7` points to: an id without its card tells them nothing and they can't tap it.

- `alma herdr new`, `alma herdr send`, and `alma herdr handoff` already print the card for the chat they used. For any other chat you mention, run `alma herdr card --pane <pane>` (add `--computer <name>` for a chat on another computer) in the same turn, before you reply.
- One card per chat. Mention three chats, give three cards; a chat whose card this turn already printed needs no second one.
- `alma herdr card` only prints the card. It sends nothing to the chat and doesn't touch it, so it works while the chat is `working` or `blocked`. A busy chat is never a reason to skip its card.
- If `card` says the chat is gone (`not_found`: it was closed), say in words that it was closed. Don't give its bare pane id instead.

## 1. Find the workspace

```bash
alma herdr workspaces          # id, "label", folder, how many chats it has and how many are free
alma herdr chats <workspace>   # its chats: pane id, agent, status, tab — what each was last doing
alma herdr computers --workspaces   # every computer, this one first: online or not, and the workspaces open on each
```

Match the project the user named (or the one the conversation is about) to a workspace by its label or folder. When the user has other computers (`alma herdr computers` lists any), look on all of them with `alma herdr computers --workspaces`: a project open only on another computer goes there (see "On another computer"). If none fits anywhere, ask which project they mean. Only if they named a folder that intentionally needs a brand-new workspace, open one there with `--cwd <folder> --new-workspace` (step 2).

## 2. Continue a chat or open a new one

Continue an existing chat only when the task carries on what that chat was doing: the same feature, the same bug, a follow-up to its last result. Its status must be `idle` or `done`, not `working` (mid-turn) or `blocked` (waiting on the user). A `working` chat refuses the task (`busy`): wait for it, or open a new chat; to only tell the user where it is, use `alma herdr card` (step 3).

```bash
alma herdr send --pane w2:p7 "Also cover the empty-list case in the test you just added."
```

Otherwise open a new chat. That is the usual case for a new task:

```bash
alma herdr new --workspace alma --title "Fix login timeout" "The login form on the desktop app times out after 5s on slow networks. Find where the timeout is set, make it 30s, and add a test. Commit when the tests pass."
alma herdr new --workspace alma --cwd ~/alma/worktrees/alma/fix-login --title "Fix login" "…"   # open a tab in an existing workspace at a worktree
alma herdr new --cwd ~/code/blog --new-workspace --title "RSS feed" "Add an RSS feed at /feed.xml …"   # intentionally open a brand-new workspace
```

- When opening a tab in an existing project (including a git worktree), pass `--workspace <name|id>` (and optionally `--cwd <worktree-dir>`). Git worktrees of an open workspace also auto-fold into the main repo workspace. Implicit creation of a new herdr workspace from `--cwd` is disabled by default; pass `--new-workspace` only when intentionally opening a brand-new project workspace.
- When the user only asks to open a workspace or a chat for a project, with no task yet, leave the task out: `alma herdr new --cwd ~/code/LightHub --new-workspace --title LightHub` opens a new workspace with the agent waiting for the user (omit `--new-workspace` when the workspace is already open). Find the folder first if they named only the project (`alma herdr workspaces`, then `ls ~`, `ls ~/code`…, or ask).
- Leave `--agent` out: a new chat opens the coding agent the user picked in Alma's settings; when none is picked, Claude Code, or the agent this computer has (Codex, pi or agy) when it has no Claude Code. Don't add `--agent claude` on your own: the user may not have it. Add `--agent <kind>` only when the user asked for a specific agent for this task: claude, codex, pi, omp, amp, opencode, devin, hermes, agy or grok (the ones herdr's New Tab menu offers).
- Leave `--model` out too: the agent starts on its own default. Add `--model <name>` (passed to the agent as its `--model`, e.g. `opus`, `gpt-5.5`) only when the user named a model for this chat. A chat that is already open keeps its model; `send` takes no `--model`.
- Write the task so it stands on its own. The agent there does not see this conversation. Say what to change, where if you know, the constraints the user gave, and what "done" looks like (tests pass, committed, a PR opened…). Keep the user's own words where they are precise.
- Send one task per chat. Don't send the same task twice.
- Several tasks at once, or work the user wants to track as cards: use a board instead (the `board` skill, `alma board`). Each card gets its own chat and moves by itself as the chat works and stops.

## 3. Tell the user

The command prints a line like this as its first and its last line:

```
✅ Herdr chat started: <pane> [<agent>] in "<workspace>"
```

Alma shows it in this conversation as a card that opens the chat. Tell the user in one short line where the task went (the workspace, and whether the chat is new or the one they already had), then stop. Don't wait for it and don't poll it.

### A chat that's busy: still send the card

When you only need to show the user where a chat is — it is mid-turn (`working`), waiting on them (`blocked`), or `send` just refused it as busy — don't fall back to typing its pane id in plain text: the user can't tap that. Print its card:

```bash
alma herdr card --pane w2:p7      # busy or not; sends nothing to the chat
```

It prints the same kind of line (`✅ Herdr chat: <pane> [<agent>] in "<workspace>" — <tab>`), and Alma shows it as the same card that opens the chat. Add `--computer <name>` for a chat on another computer. Use it whenever you point the user at an existing chat: "it's still running there", "that's the chat that has it", the result of `alma herdr chats` they asked about, a chat you report on. That is the rule at the top: every chat a reply mentions gets its card.

If the command also says you'll be told when it stops (the personal agent's and bots' tasks), you follow the chat: each time it stops you get its last reply and anything waiting on its screen. A chat that stops has not necessarily finished: it may be asking a question or waiting for a go-ahead. Don't tell the user it's done unless the task is done the way the user counts it: for code, merged (not a branch, not an open PR), and released with the release checked when the user ships their work. Until then, send the chat its next step. Answer it for the user when you can; ask the user only what only they can decide.

### Failover & Handoff when an agent hits a limit, logs out, or is banned

When a followed herdr chat cannot continue because its coding agent hit a long usage limit (weekly/monthly, unknown reset, or >15 min wait), was logged out (`Not logged in`), was banned/suspended, or ran out of billing credits, Alma automatically hands the task off to the best available backup login (same agent's alternate account first, then other installed coding agents with remaining quota) and transfers the watch silently so the task finishes instead of stalling. Short resettable limits (≤15 min with auto-resume enabled) wait for auto-resume first.

You can also inspect backup candidates or trigger a handoff yourself:

```bash
alma herdr candidates --pane w2:p7                                       # ranked available backup agents/accounts & remaining quota
alma herdr handoff --pane w2:p7                                          # auto-pick the top available backup and transfer the watch
alma herdr handoff --pane w2:p7 --to codex [--account <id|name>] "…"     # hand off to a specific agent/account
```

`alma herdr handoff` summarizes the old chat's progress, opens the replacement chat in the same workspace/folder, transfers the active follow watch (cancelling any pending usage-limit retry on the old pane), and prints the new chat's card.

The chat stays followed until you run `alma herdr follow --pane <pane> --stop` once it is over; one that sits still after a stop is checked on again. A chat you didn't start with `alma herdr new`/`send` (one that already had the work) is followed only after `alma herdr follow --pane <pane> "<the task, and what done means>"`. `alma herdr chats` marks followed chats `[followed]`.

Otherwise the agent's progress, its questions and its result show in that herdr chat, and herdr notifies the user when it needs them or is done.

If the user later asks how it is going, `alma herdr chats <workspace>` shows each chat's status and what it is doing; answer with `alma herdr card --pane <pane>` for each chat you talk about.

## On another computer

herdr also runs on the user's other computers that Alma knows (the ones in the agents sidebar: a desktop at home, a build box, another Mac). Work runs where its project is. This computer is the default; the task goes to another computer's herdr when the project's workspace or folder is there (and not here), when the files the task needs are on it, when it needs that machine (its GPU, its OS), when the user names it ("on the PC", "on the home machine"), or when they say this one is too slow or busy:

```bash
alma herdr computers --workspaces                     # each computer: id, "name", online or not, its workspaces and folders
alma herdr where game                                 # which computer has the project, and why (starts nothing)
alma herdr new --computer auto --workspace game --title "Bake lightmaps" "…"   # Alma picks the computer
alma herdr new --computer "Home PC" --workspace game --title "Bake lightmaps" "…"
alma herdr new --computer "Home PC" --cwd '~/code/game' --new-workspace "…"
```

- `--computer auto` (on `alma herdr new` and `alma lead spawn`) picks: this computer when the project is open in herdr here; else the one other computer that has it open; else this computer when the folder is on this disk. It prints `Computer: <which> — <why>` first; pass that on to the user in your one line.
- When it can't pick — the project is open on two other computers, it is nowhere, or a computer that may have it can't be reached — it refuses and says why. Tell the user that reason in a line and ask which computer (or offer this one). Never open it here instead without saying so: a project that isn't on this computer can't be worked on here.

- Add `--computer <name>` to every command for that chat (`chats`, `new`, `send`, `card`, `answer`, `close`); `~` in `--cwd` is that computer's home; a name, a unique part of one, or the id. Without it you are on this computer, where pane ids mean other chats.
- Its folders are its own: find the workspace with `alma herdr workspaces --computer …` first, and quote a `~` path (`'~/code/game'`) so it is that computer's home.
- The task goes alone: the agent there can't read this conversation's files or this computer's disk. Put what it needs in the task text, or point it at the repo it can pull.
- A computer that isn't connected yet is dialled on the first call. If it can't be reached, say so in a line and offer to run it here; don't retry in a loop.
- The card line ends in `on "<name>" (<id>)`, and the card opens the chat on that computer. You don't follow a chat on another computer (`follow` refuses): its herdr tells the user there when it needs them or is done.

### Several computers in one task

One task can use several computers: the code changed on the Mac and built on the Windows box, tests run on the Linux machine while another chat keeps coding. Give each computer its own chat, with `--computer` on each:

- Pieces that don't depend on each other start together, one chat per computer.
- A piece that needs another's result waits for it. The computers share no disk, so git carries the work: the first chat commits and pushes a branch; once it reports, the next one (`--computer "Build box"`) gets the branch name and what to build or check, and what to report.
- For a chain like that, or anything you need to wait on and check, lead it with the `lead` skill: `alma lead spawn --computer <name|auto> …` for each piece, then `alma lead wait`. Lead follows chats on other computers too.

## 4. Answering a chat that waits

A chat whose status is `blocked` is waiting on a choice on its screen: a permission prompt, or a question with numbered options (Claude Code's AskUserQuestion). `alma herdr send` can't reach it; answer the choice:

```bash
alma herdr answer --pane w2:p31 --option 1                     # pick option 1
alma herdr answer --pane w2:p31 --option 4 --text "Use SQLite"  # a "Type something" row, in your words
alma herdr answer --pane w2:p31 --submit                        # a multiple-choice question: after ticking the boxes
```

It refuses when nothing waits on the screen, and prints what still waits after it answered. A chat that ended its turn on a question in its reply (`done` or `idle`) is answered with `alma herdr send --pane <pane> "<answer>"`.

A new chat in a folder its agent hasn't opened before stops on a "Do you trust this folder?" screen, and `alma herdr new` says so with the `answer` command that picks Yes (the option number differs between agents: Claude Code lists "No, exit" first). Ask the user whether to trust that folder unless they already said to work there; then answer, and `send` the task.

## Closing a chat

```bash
alma herdr close --pane w2:p31
```

Closes the chat's tab. When `alma herdr new --new-workspace` opened the workspace itself and no other chat is left in it, the workspace closes too; a workspace the user already had stays open. Close only chats you opened for a task that is over, or that the user asked to close.

You don't need to close chats to free memory. A chat that sits idle goes to sleep: Alma quits its agent, the tab stays with its conversation, and the pane is left at a shell with an `[Alma] Asleep` line in it. That is sleep, not a crash. The next `send`, `run` or `keys` starts the agent again on the same session first, and `read` says when a pane is asleep. A chat `alma herdr new` opened with a task sleeps once nobody follows it (you never did, or you ran `alma herdr follow --pane <pane> --stop`); so when a followed task is over, stop following it, and don't leave a finished chat followed.

```bash
alma herdr sleep                  # the current times
alma herdr sleep 120              # chats sleep after 120 idle minutes (5–1440), task chats too
alma herdr sleep off              # never put chats to sleep
alma herdr sleep --pane w2:p31    # put this chat to sleep now
alma herdr wake --pane w2:p31     # start its agent again now
```

Change the times only when the user asks (for example, a chat waiting hours on a long script kept falling asleep); it is the same setting as General → Advanced on the desktop.

## A pane's terminal itself

`send` hands a task to an agent. To run a command in a pane's terminal instead — a shell with no agent in it (`alma herdr chats` lists it as `none`), a dev server, a test run — type into it directly:

```bash
alma herdr run --pane w2:p9 "pnpm test" --wait 20   # types it, presses Enter, prints the screen after 20s
alma herdr read --pane w2:p9 --lines 40             # its last 40 lines (history too); no --lines: its screen
alma herdr keys --pane w2:p9 ctrl+c                 # stop what runs there
```

To give a pane a file — on its own computer, with `--computer` too — put it in the pane's folder:

```bash
alma herdr put --pane w2:p9 ./slides.pdf              # lands in the pane's folder; prints the path
alma herdr put --pane w2:p9 ./a.png --to assets       # --to: a folder from the pane's, ~/..., or absolute
```

A name already there is kept: the file becomes `slides (1).pdf`.

Don't type into a chat whose agent is working or waiting on the user; use `send` and `answer` for chats.

## Grouping related coding chats

When multiple coding chats belong to one initiative (for instance a coordinator chat plus parallel sub-tasks across repos/worktrees), group them under a collapsible sidebar heading:

```bash
alma herdr group list [--json] [--computer <name>]
alma herdr group set "Editor Refactor" [--pane w2:p7]   # defaults to current herdr chat
alma herdr group ungroup [--pane w2:p7]
alma herdr group rename <group-id> "New Name"
alma herdr group dissolve <group-id>
alma herdr new --workspace alma --group "Editor Refactor" "Implement toolbar"
```

Chats opened with `alma herdr new` from inside a grouped herdr chat inherit the caller's group automatically (pass `--no-group` to opt out).

## When herdr isn't running

`alma herdr` starts Herdr Core on its own when it is installed but not running, so don't start it yourself. If `alma herdr` still says herdr is unavailable, there is no herdr to hand the work to: it isn't installed, or didn't start. Don't stop there and don't ask the user to install or open it. Do the coding work in this conversation yourself, and mention in a few words that herdr wasn't reachable. Only when the user said they want this task in herdr, tell them herdr isn't available and that the agents sidebar in Alma installs Herdr Core with one click, and wait for them.
