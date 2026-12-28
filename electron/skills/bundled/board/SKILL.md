---
name: board
description: The user's boards — coding tasks on a kanban (To do, In progress, Review, Done), each card run in its own herdr chat that the board follows, through `alma board`. Use when the user asks to put tasks on a board, plan or split a project into cards, start, check, move, accept or send back cards, see what is in progress / waiting on them / ready to review, or run several coding tasks at once ("do these five things", "two at a time").
allowed-tools:
  - Bash
description-zh: "看板：把编程任务放成卡片（待办、进行中、审阅、完成），每张卡片在自己的 herdr 会话里运行"
description-ja: "ボード：コーディングタスクをカード（未着手・進行中・レビュー・完了）で管理し、各カードを専用の herdr チャットで実行"
---

# Boards: coding tasks the user can see at a glance

A **board** holds coding tasks as **cards** in four columns:

| column | means |
| --- | --- |
| `todo` (To do) | not started |
| `doing` (In progress) | its herdr chat is working, or waits on the user |
| `review` (Review) | its chat stopped: someone checks the result |
| `done` (Done) | accepted |

Each started card runs in its **own herdr chat** (see the `herdr` skill), opened in the board's workspace or folder with the card's title and body as the task. Alma moves the cards by itself: a card whose chat works is In progress; when the chat stops it goes to Review with the chat's last words; a chat waiting on a prompt shows "waits on the user". A board runs its To-do cards by itself (auto-run, on for a new board): it keeps up to 5 in progress, starting the next To-do card whenever one stops. In the apps auto-run is one switch, with no number. The user sees the boards in Alma on the Mac and on the phone, and moves cards there too.

```bash
alma board                                   # every board: counts per column, where it runs
alma board show "<board>"                    # its cards by column, with each chat's pane, status and last reply
alma board card <card>                       # one card in full: board, column, chat, history (no id inside a card's chat: that card)
```

### Inside a card's chat

If you are the chat a card started, your first message ends in a `[Board context]` block: your card and board ids, your column, the board's other open cards and these commands. `alma board card` (no id) shows your card again. When your work is done, `alma board move <your card> review` (Alma also moves it when you stop); split off a sub-task with `alma board add <board> "<title>" --body "…"`; leave Done to the user.

## Making a board and its cards

```bash
alma board new "Alma 0.5" --workspace alma                    # or --cwd ~/code/app for a folder with no herdr workspace
alma board add "Alma 0.5" "Fix login timeout" --body "The login form times out after 5s on slow networks. Make it 30s and add a test. Done = tests pass and it is committed."
alma board add "Alma 0.5" "RSS feed" --body "…" --run          # --run starts it now, even with auto-run off
alma board add "Alma 0.5" "Match the mock" --body "…" --attach ~/Desktop/mock.png --attach spec.pdf   # files its chat gets by absolute path
```

- One card = one task a coding agent can finish on its own. Split a big ask into cards that don't step on each other (different files or features); keep dependent steps in one card, or add the later card after the earlier one is done.
- Write the body so it stands alone: the agent in that chat does not see this conversation. Say what to change, the constraints, and what done means.
- A card added to a board with auto-run on starts at once (top of To do first), so order the cards before adding them, and add a dependent card only after the one it needs is done. To lay out cards without starting them, `alma board set "<board>" --parallel 0` first (auto-run off), then turn it back on with `--parallel 5`.
- `--parallel N` caps how many run at once (default 5). Lower it only when the user asks, or when the cards would edit the same files in one checkout. Leave `--agent` out unless the user asked for one, and `--model` too: add `--model <name>` (on `board new`/`set` for every card, on `board add`/`edit` for one) only when the user named a model; a card's own `--agent` other than the board's drops the board's model. A chat that is already open keeps its model.

## Moving cards

```bash
alma board run <card>                 # start it now (same as moving it into doing)
alma board move <card> doing|review|done|todo
alma board send <card> "<more work>"  # a Review card isn't right yet: its chat gets the note, the card goes back to In progress
alma board edit <card> --title "…" --body "…"
alma board edit <card> --attach shot.png --detach <file id>   # file ids: alma board card <card>
alma board rm <card>
alma board set "<board>" --parallel 3 --follow on
```

`--project` (on `board new`, or `board set … --project on|off`) keeps the board in its project's `.alma/boards.json` too, so the team shares it through git; only when the user asks for that.

## The agents already running

When the user wants the board to show what every coding agent is doing ("put all my agents on the board", "整理到看板"):

```bash
alma board gather "<board>"     # each agent chat of the board's project no card holds becomes a card (In progress / Review by its state); a chat then writes each card's title and body
```

Run it again any time: chats already on a card are not added twice. Don't make those cards by hand with `alma board add`.

## GitHub and Gitea issues

When the user wants a repo's issues on a board ("work through our issues", "sync issues"):

```bash
alma board set "<board>" --issues on [--issue-label alma]   # its folder's repo; open issues come in as To do cards every 3 minutes
alma board sync "<board>"                                   # sync now
alma board issue <card>                                     # open an issue from a card, and link the two
alma board set "<board>" --close-issues off                 # Done no longer comments on and closes the issue
```

It works through the user's own `gh` (GitHub) or `gt` / `tea` (Gitea) login; Alma keeps no token. A card from an issue shows `#123`; moving it to Done comments a summary on the issue and closes it. If `alma board` shows `issues: …` (not installed, not logged in), tell the user the command it names; don't try to log in for them. Auto-run starts imported cards too, so suggest a label on a busy repo.

## GitHub Projects and Gitea project boards

When the user wants a board to follow a GitHub Project or a Gitea project board ("sync with our roadmap project"):

```bash
alma board projects "<board>" [--owner acme]               # the projects of the board's repo owner (or another owner)
alma board set "<board>" --sync-project acme/5              # a number, owner/number, owner/repo/number or the project's URL; off unlinks
alma board set "<board>" --project-map todo=Backlog,done=Shipped   # only when the option names differ from Todo / In Progress / Done
alma board item <card>                                      # put a card in the project (its issue, or a draft; Gitea takes issues only)
```

Items come in as cards in the column their Status stands for; moving a card sets its item's Status, and a Status changed on GitHub moves the card. When both moved since the last sync, the later move wins. GitHub needs `gh`'s `project` scope: if `alma board` shows `project: … gh auth refresh -s project`, tell the user that command; never run it for them. Gitea needs Gitea 28 or newer and `gt` (or `tea`) logged in.

Only move a card to `done` when it is done the way the user counts it (for code they ship: merged and released, not a branch or an open PR), or when the user accepted it. When you are unsure, leave it in Review for the user.

## Following a board

`--follow on` (or `alma board new … --follow`) hands every chat the board starts to the personal agent: each time one stops you are told what it said, as with `alma herdr new` from the main conversation. Answer it when you can, `alma board send` it its next step, move the card to `done` when it is really finished, and ask the user only what only they can decide. Cards you start yourself from the main conversation (`alma board run`, `add --run`, `move … doing`) are followed the same way.

## Telling the user

After changing a board, say in one short line what is where ("3 cards on Alma 0.5, 2 started"). Don't poll a board in a loop; `alma board show` when the user asks, or when you are told a chat stopped.
