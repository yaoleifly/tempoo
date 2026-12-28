# Boards — herdr chats scheduled from a kanban board

A board is a list of coding tasks (cards) in four fixed columns. Each card
that is started runs in its own herdr chat (`alma herdr new`), and the board
follows that chat: the card moves by itself as the chat works and stops. The
person writes cards, drags them, reviews and accepts; Alma opens the chats
and keeps the board current. The personal agent drives the same boards
through `alma board` (skill `board`).

## Columns

| id | en | zh | means |
| --- | --- | --- | --- |
| `todo` | To do | 待办 | not started |
| `doing` | In progress | 进行中 | its herdr chat is working, or waits on the user (`needsYou`) |
| `review` | Review | 待验收 | its chat stopped: the person checks the result |
| `done` | Done | 完成 | accepted |

Rules the server applies (clients never do these themselves):

- A card moved into `doing` that has no live chat is **started**: a new herdr
  chat is opened in the card's (else the board's) workspace/folder with the
  card's title and body as the task. If that fails the card goes back to
  `todo` with `error` set.
- **The chat knows its board.** Under the task, after
  `\n\n---\n[Board context]` (`BOARD_CONTEXT_MARKER`), the first message
  says which card and board it is (ids and names), its column, the board's
  other open cards (To do / In progress / Review, ids and titles), where it
  runs, and the `alma board` commands it may use (`card`, `show`,
  `move <card> review`, `add` for sub-tasks). A `send` to the live chat gets
  one line of the same context under the marker. Clients show the text before
  the marker as the message and fold the rest away.
- The card's chat starts working → the card moves to `doing` (from `review`).
- The chat stops (a finished turn, held 4 s) → the card moves to `review`,
  with `lastReply` (the chat's final words, clipped).
- The chat waits on a prompt (`blocked`) → stays in `doing`, `needsYou: true`.
- The chat is closed → `chat.status` is `gone`; the card stays where it is.
- `done` and `todo` are only ever set by a person (or the personal agent).
- **Auto-run**: a board with `parallel` > 0 keeps that many cards in `doing`:
  whenever fewer are there, the top `todo` card is started. A new board has
  `parallel` 5 (auto-run on); 0 means cards start only when moved (or run) by
  hand. Clients show auto-run as a switch and, while it is on, a stepper for
  how many run at once (1–20): off sends `parallel: 0`, on sends the count
  (the board's earlier non-zero value, else 5, until it is changed).

## REST (server on :23001, also through the relay)

All bodies are JSON. Errors: `{ "error": { "code", "message" } }` (HTTP 400/404,
502 when herdr is down).

```
GET    /api/boards                      → { boards: Board[] }          (each with counts)
POST   /api/boards                      { name, workspace?, workspaceFolder?, cwd?, agent?, parallel?, follow?, project?, issues?, projectSync? } → { board }
GET    /api/boards/:boardId             → { board: Board, cards: Card[] }   (cards in column, then order; :boardId = id or name)
GET    /api/boards/cards/:cardId        → { card, board }               (card with its history)
GET    /api/boards/by-pane/:paneId      → { card, board }               (the card herdr pane :paneId works on; both null when none)
PATCH  /api/boards/:boardId             { name?, workspace?, workspaceFolder?, cwd?, agent?, parallel?, follow?, project?, issues?, projectSync? } → { board }
DELETE /api/boards/:boardId             → { ok: true }                 (its cards too; chats are left alone)

POST   /api/boards/:boardId/cards       { title, body?, column?, workspace?, workspaceFolder?, cwd?, agent?, attach?: [id] } → { card, error? }
PATCH  /api/boards/cards/:cardId        { title?, body?, column?, index?, workspace?, workspaceFolder?, cwd?, agent?, attach?: [id], detach?: [id] } → { card, error? }
DELETE /api/boards/cards/:cardId        → { ok: true }
POST   /api/boards/cards/:cardId/run    { pane? } → { card, error? }   start now (a new chat, or continue free chat `pane`)
POST   /api/boards/cards/:cardId/send   { text } → { card, error? }    send its chat a follow-up ("not yet: …"); card → doing
POST   /api/boards/cards/:cardId/issue  → { card }                     open an issue from the card and link them (see Issues)
POST   /api/boards/:boardId/gather    → { board, added, cards: [id], paneId?, error? }   its project's agent chats on the board, filled in by a chat (see From the agents)
POST   /api/boards/:boardId/issues/sync → { board }                    sync the board's issues now
GET    /api/boards/:boardId/projects[?owner=O] → { projects }          the owner's projects (see Projects)
POST   /api/boards/:boardId/project/sync → { board }                   sync the board with its project now
POST   /api/boards/cards/:cardId/item   → { card }                     add the card to the board's project

POST   /api/boards/attachments?name=<file name>   raw bytes (any Content-Type, ≤ 50 MB) → { attachment }   (staged, see Attachments)
GET    /api/boards/cards/:cardId/attachments/:attachmentId[?thumb=256|512|1024]   the file (thumb: a JPEG of an image, long side ≤ that)
```

Bodies that start work may carry `thread_id` (the CLI sends `ALMA_THREAD_ID`):
that conversation follows the chats they start. `error` beside a `card` means
the card could not be started and is back in `todo`.

`index` is the position in the target column (0 = top); omitted = bottom when
the column changes, unchanged otherwise. A PATCH that moves a card into
`doing` may come back with `error` (it could not be started) and the card in
`todo`.

### Board

```json
{
  "id": "b_k3x9q2", "name": "Alma 0.5",
  "workspace": "alma", "workspaceFolder": "/Users/me/code/alma", "cwd": null, "agent": "claude",
  "parallel": 2, "follow": false,
  "createdAt": "2026-11-24T10:00:00.000Z", "updatedAt": "…",
  "counts": { "todo": 3, "doing": 2, "review": 1, "done": 7, "needsYou": 1 }
}
```

- `workspace` / `cwd`: where its cards' chats open (a herdr workspace id,
  label or folder / a folder). Either may be absent; a card may override, and
  then with its own place whole: never its workspace with the board's folder.
- `workspaceFolder`: the folder that workspace has. Two workspaces can share a
  name, and a closed one's id goes to the next, so this is what says which is
  meant. Left out of a request, Alma fills it in from the one open workspace
  of that name. When the workspace is closed, its chats open a new one in this
  folder; they never go to another workspace that only has its name. With two
  open ones of the name and no folder known, the card's `error` says to pick.
- `agent`: `claude` | `codex` | `pi`, absent = the user's coding agent setting.
- `follow`: the personal agent follows every chat the board starts (it is told
  each time one stops, answers it or moves the card on).
- `projectDir`: the project folder whose `.alma/boards.json` keeps the board
  too (below); absent = only Alma's own file. Requests set it with
  `project: true` (into the project of the board's place) or `false` (out).
- `issueRemote`: `{ provider: "github"|"gitea", host, repo }`, the repo of
  the board's folder when its git remote is on GitHub or Gitea (absent
  otherwise): the apps show the "Sync issues" switch only then.
- `issues`: present while the board syncs that repo's issues (see Issues),
  `{ provider, host, repo, label?, close?: false, skip?: [n] }`;
  `issuesError`: why the last sync failed, with the command that fixes it.
- `projectSync`: present while the board syncs with a project (see Projects),
  `{ provider, host, owner, number, repo?, title?, field?, map?, skip? }`;
  `projectSyncError`: why the last project sync failed.

### Card

```json
{
  "id": "c_7hd2ma", "boardId": "b_k3x9q2",
  "title": "Fix login timeout", "body": "The login form …",
  "column": "doing", "order": 0,
  "workspace": null, "cwd": null, "agent": null,
  "chat": { "paneId": "w2:p31", "workspaceId": "w2", "workspace": "alma", "agent": "claude",
            "status": "working", "title": "Raising the timeout to 30s" },
  "needsYou": false,
  "lastReply": null, "error": null,
  "createdAt": "…", "updatedAt": "…", "startedAt": "…", "finishedAt": null
}
```

- `chat` is absent until the card is started. `chat.status` is herdr's live
  status of that pane: `working` | `blocked` | `done` | `idle` | `unknown`, or
  `gone` when the pane no longer exists. `chat.title` is the pane's current
  turn title when known.
- Opening the card's chat = opening herdr pane `chat.paneId` the way the app
  already opens a herdr chat. From a herdr chat back to its card's board:
  `GET /api/boards/by-pane/:paneId`.
- `history` (only from `GET /api/boards/cards/:cardId` and `by-pane`, never in
  a board's card list): up to 40 events, oldest first,
  `{ at, event: created|moved|started|sent|attached|detached|error, from?, to?, paneId?, note? }`.
- `attachments`: always a list (empty for a card without files), oldest first,
  `{ id: "a_…", name, path, kind: "image"|"file", bytes, mime?, addedAt }`.
- `issue`: the GitHub or Gitea issue the card stands for,
  `{ provider, host, repo, number, url, sig, closed? }` (absent = none).
- `item`: the card's item in the board's project,
  `{ id, status?, movedAt?, sig? }`: `status` is the option both sides last
  agreed on, `movedAt` when the card last moved here.
- `tracked: true`: the card came from an agent chat that was already running
  (From the agents); its chat is never archived by `archiveDone`.

### Attachments

A card holds up to 30 files (images, PDFs, anything), each ≤ 50 MB. They live on
the computer the server runs on, in `<userData>/boards/<boardId>/attachments/<cardId>/<name>`
(`path` is that absolute path; a second file of the same name gets `name-2.ext`).

- **Upload first, then claim.** A client sends the bytes to
  `POST /api/boards/attachments?name=…` and gets `{ attachment: { id, name, kind, bytes, mime? } }`,
  waiting in `<userData>/boards/.staging/` (dropped after a day unclaimed). The card's
  POST or PATCH names it in `attach: [id]`, which moves it into the card's folder. So a
  new card arrives with its files: auto-run can never start it before they are there.
  A bad or already-claimed id fails the whole request (400) and changes nothing.
- `detach: [id]` on a PATCH removes files (and deletes them from disk). Deleting a card or
  board deletes its folder.
- A pasted image comes without a name: the server names it from its bytes
  (`image.png`, `image.jpg`, …) and gives a name with no image extension one.
- **The chat gets them by path.** `taskText(card)` — the task a card's chat is sent,
  and the text above the board context — ends with
  `Attached files (N) — open each by its absolute path; look at the images:` and one
  `` - `<path>` (image|file, <size>) `` line per file. A board's herdr is always the herdr
  of the computer the server runs on (`boardHerdrHost`), and files always travel as bytes
  (the CLI and the apps upload them; nothing sends a client's own path), so those paths are
  on the agent's own computer, also when the CLI or the desktop talks to another computer's
  Alma (the tunnel's `/api/alma-remote/…` prefix carries the upload unchanged). Files added
  after a chat started are not sent to it by themselves: `alma board send` (or a new start) does.
- Clients show `?thumb=` for an image on the card (the server falls back to the file itself
  when it can't draw one, e.g. HEIC) and open the file for a full view.

## Boards in a project

A board can be kept in its project, to share it through git: `project: true`
(the "Store in project" switch in a board's settings, `alma board new …
--project`, `alma board set … --project on`) writes it to
`<project>/.alma/boards.json` as well as to Alma's own `boards.json`.

- **The project** is the board's folder (`cwd`), else the folder of its herdr
  workspace (the workspace's repo, else the folder most of its panes are in).
  It must be a folder on this computer and not the home folder or `/`; else
  the request is a 400. A board with neither has no switch.
- **The file holds what a team shares**: per board `id`, `name`, `agent`,
  `model`, `pause`, `archiveDone`, `createdAt`, `updatedAt` and `cards`; per
  card `id`, `title`, `body`, `column`, `order`, `agent`, `model`,
  `createdAt`, `updatedAt`, `startedAt`, `finishedAt`. Keys are sorted,
  boards and cards are sorted by id (byte order), indents are two spaces and
  it ends in a newline, so the same board is the same bytes on every computer
  and a change is a small diff:

  ```json
  {
    "boards": [
      {
        "cards": [
          { "body": "…", "column": "todo", "createdAt": "…", "id": "c_4m2k8p", "order": 0, "title": "Port the API", "updatedAt": "…" }
        ],
        "createdAt": "…",
        "id": "b_k3x9q2",
        "name": "Alma 0.5",
        "updatedAt": "…"
      }
    ],
    "version": 1
  }
  ```

  (cards are written one key per line; shortened here.)
- **What only this computer knows stays in Alma's own file**, keyed by the same
  ids, and never goes in the project: the board's `workspace`,
  `workspaceFolder`, `cwd`, `parallel` (auto-run: a pull never starts chats on a teammate's computer),
  `follow` and `projectDir`; a card's chat, `lastReply`, `error`, `history`,
  attachments (paths on this disk), `workspace`, `workspaceFolder` and `cwd`.
  Alma's own file
  still has every board and card in full, so an older Alma reads it as before.
- **Changes are picked up**: the file is read again when its modified time or
  size changes, at the next request and on the board's tick (a few seconds),
  so a `git pull`, a branch switch or a hand edit shows up. The file wins for
  what it shares. A board or card that is no longer in it is hidden, not
  deleted: its chat, history and files stay, and it is back when the file has
  it again (switching back to the branch). A file that is not JSON (a merge
  conflict) is left alone, neither read nor written, until it is fixed. A
  project folder that is not there (a drive not mounted) leaves its boards as
  they were.
- **Writes** go to the file only when what it would say changes (no churn
  from reading), through a temporary file and a rename. The last board taken
  out removes the file, and `.alma` when nothing else is in it.
- **Finding boards**: Alma looks for `.alma/boards.json` in the projects of the
  boards it keeps there, in the folder of every herdr workspace, and in every
  board's `cwd`. A board there it does not know yet shows up, kept in that
  project, with its folder as `cwd`, auto-run off (`parallel` 0) and not
  followed. Turn auto-run on per computer.
- **Several checkouts of one repo** (worktrees) each have their own file. A
  board is kept in the first one Alma saw it in; the same board in another
  checkout's file is written back there as it is.
- **Moving in and out keeps every card**: into a project writes the board and
  its cards there (the boards already in the file stay); out of it
  (`project: false`) removes it from the file and keeps it, cards, chats and
  history, in Alma's own file. Changing the place of a board kept in a project
  moves it to the new place's project. Deleting the board removes it from the
  file.

## Issues

A board can follow its repo's GitHub or Gitea issues: `issues: true` (or
`{ label, close }`) on a board, the "Sync issues" switch under Advanced in a
board's settings, `alma board new … --issues [--issue-label L]` or
`alma board set … --issues on|off [--issue-label L|off] [--close-issues on|off]`.

- **No token in Alma.** Everything goes through the user's own logged-in CLI:
  `gh` for GitHub (github.com, and Enterprise hosts `gh` is logged in to);
  for Gitea, `gt` — [Gitea's official CLI](https://gitea.com/gitea/cli),
  for Gitea 28 and newer, which replaces `tea`
  ([migrating from tea](https://gitea.com/gitea/cli/src/branch/main/docs/migrating-from-tea.md))
  — and else [`tea`](https://gitea.com/gitea/tea). A `gt` that is not Gitea's
  (Graphite's has the same name) is passed over for `tea`.
- **The repo** is the git remote (`upstream`, else `origin`, else the first)
  of the board's project folder, else its folder or its workspace's.
  github.com, a host in `gh`'s `hosts.yml`, a host `gt`/`tea` is logged in to,
  and hosts named for GitHub, Gitea, Forgejo or Codeberg are recognised.
  A board's `issueRemote` says which; turning issues on without one is a 400
  (`no_remote`).
- **Issues → cards.** Every 3 minutes (on the board's tick) and on
  `POST /api/boards/:boardId/issues/sync` (`alma board sync`, a client's
  refresh), the open issues (with the label, when one is set; at most 100)
  come in as To do cards, oldest first. An issue makes one card on every
  computer (its id comes from the board and the issue), and two cards linked to
  the same issue are made one. A new title or body comes in unless the card was
  edited here since it last took them. An issue closed moves its card to Done;
  one reopened moves it back to To do. A card deleted keeps its issue from
  coming back (`skip`).
- **Cards → issues.** A card reaching Done gets its issue a comment
  (`Done in Alma (board "…")`, the chat's last reply, a pull request it links)
  and closes it, unless the board says `close: false`. A close that fails says
  why on the card and is tried again at the next sync.
  `POST /api/boards/cards/:cardId/issue` (`alma board issue`, "Create issue"
  on a card) opens an issue from a card's title and body and links them.
- **Errors** (CLI missing, not logged in, a rate limit) go in the board's
  `issuesError` with the command that fixes it (`gh auth login --hostname …`,
  `gt auth login --host …`, `tea login add --url …`), never break the tick, and
  clear at the next good sync.
- **Shared through the project.** In a project file the board's `issues` and
  each card's `issue` are shared, so a teammate's Alma syncs the same issues
  into the same cards; `issuesError` is this computer's.
- Auto-run starts cards that came from issues like any other: give a busy repo
  a label (`--issue-label alma`) or turn auto-run off.

## Projects

A board can follow one GitHub Project (v2) or one Gitea project board:
`projectSync` on a board (a number, `owner/number`, `owner/repo/number`, a
project URL, or `{ owner, number, repo?, field?, map? }`; `false` unlinks),
"Sync with Project" under Advanced in a board's settings,
`alma board new|set … --sync-project <ref|off> [--project-field F]
[--project-map todo=X,doing=Y,review=Z,done=W|off]`.

- **No token in Alma**, as with issues. GitHub goes through
  `gh api graphql` and needs the `project` scope, which `gh auth login` does
  not grant: `gh auth refresh -s project` (`--hostname H` for Enterprise)
  ([gh project](https://cli.github.com/manual/gh_project)). Gitea goes through
  `gt api` (else `tea api`, tea 0.12+) against the REST project endpoints
  that came with **Gitea 28.0** (go-gitea/gitea#38691; 1.27 and older have
  none): `/repos/{owner}/{repo}/projects`, `/orgs/{org}/projects`, their
  `columns`, `columns/{id}/issues` and `issues/{id}/move`. `gt project` lists
  them too; `tea` has no project commands. Forgejo has the API only on its
  main branch so far (forgejo#14723, #15145), not in a release.
- **The project** belongs to the board's repo owner unless an owner is given
  (`alma board projects <board> [--owner O]` lists them). The host and CLI are
  the board's `issueRemote`; linking without one is a 400 (`no_remote`).
- **Columns ↔ Status.** GitHub: the options of the single-select field
  `Status` (or `field`). Gitea: the project's columns. Names match with case,
  spaces, dashes and underscores aside: To do ↔ Todo / To do; In progress ↔
  In Progress / Doing; Review ↔ In Review / Review, else In progress's
  option; Done ↔ Done. `map` names the option a column stands
  for when the project's differ; a name the project lacks is a
  `projectSyncError` naming `alma board set … --project-map`.
- **Items → cards.** On the board's tick (every 3 minutes) and on
  `POST /api/boards/:boardId/project/sync` (`alma board sync`), the project's
  items (at most 500, archived ones left out) come in as cards in their
  status's column (To do when the status stands for no column). An issue or
  pull request item gets the card id issue sync gives that issue, so a board
  syncing both keeps one card; a draft gets a card id of its own. Titles and
  bodies come in unless the card was edited here. A card deleted keeps its
  item from coming back (`skip`); an item gone from the project leaves its
  card, unlinked.
- **Moves both ways.** A card moved here sets its item's Status at once; an
  item whose Status changed there moves its card at the next sync. **Conflict
  rule — last writer wins:** if only one side moved since the status both
  last agreed on, that side wins; if both did, the later move wins (GitHub's
  field `updatedAt` against the card's `movedAt`). Gitea keeps no time for a
  column change, so there the card's move wins. A status no column stands for
  leaves the card where it is; a column no option stands for sends nothing.
- **Cards → items.** `POST /api/boards/cards/:cardId/item` (`alma board item`,
  "Add to Project" on a card) adds a card with an issue as that issue, and
  any other as a draft (GitHub) at its column's status. Gitea projects hold
  issues only: open the card's issue first.
- **Errors** (no `project` scope, not logged in, no such project, Gitea
  older than 28) go in `projectSyncError` with the command that fixes it,
  never break the tick, and clear at the next good sync.
- **Shared through the project file:** the board's `projectSync` and each
  card's `item`; `projectSyncError` is this computer's.

## From the agents

`POST /api/boards/:boardId/gather` (`alma board gather`, the apps' "Sync from
agents") fills a board in from the coding-agent chats of its project on this computer:

1. **Deterministic, by Alma:** each herdr pane with an agent that no card (on
   any board) holds and that is no board's gather chat becomes a card here
   when it is in the board's place: its workspace, one whose folder is that
   folder or inside it (or holds it), or a worktree of its repository. A
   board without a place takes them all. They come
   in pane-id order: `doing` when it works or waits on the user, else
   `review`; titled by the pane's turn title (else terminal title, else
   "<agent> in <workspace>"), `chat` set to that pane, `tracked: true`. From
   then on the board follows it like any card's chat. A chat already on a
   card is never added again, so running it again adds no duplicates.
2. **Worded by an agent:** when the board has tracked cards whose chats are
   open, a chat is sent (`gatherPrompt`) to read each one
   (`alma herdr read --pane P`) and `alma board edit` its card's title and
   body. It opens in the board's workspace or folder with its agent and model;
   later runs send the same chat again, or leave it alone while it works.
   With nowhere to run (no workspace or folder) the cards still come and
   `error` says so. `added` counts new cards, `cards` the ones handed to the
   chat, `paneId` that chat.

`gather: { paneId, at }` on the board (this computer's only) is the chat sent
last; `tracked` is this computer's too. Neither goes in the project file.

## Live updates

`/ws/threads` broadcasts `{ "type": "board_changed", "data": { "boardId": "b_…" } }`
(`boardId` absent = the board list changed). Clients refetch what they show.

## Boards on another computer

A board lives on the computer whose herdr runs its chats. When the desktop's
herdr sidebar shows a remembered computer, Boards there are that computer's
own (its Alma's `/api/boards`, through the tunnel's whole-API prefix
`/api/alma-remote/<token>/<host>`), kept apart from this computer's; a card's
chat opens on that computer. Its `board_changed` goes to its own
`/ws/threads`, so the desktop refetches the board shown every 4 s instead.
Phones already talk to one computer at a time: they show that computer's.

## CLI (`alma board`)

```
alma board                                   boards, with counts
alma board new "<name>" [--workspace W | --cwd DIR] [--agent A] [--parallel N (default 5)] [--follow] [--project] [--issues] [--issue-label L]
alma board show <board>                      its cards by column (board = id or name)
alma board card [<card>]                     one card in full: board, column, chat, history, other open cards
                                             (no id, inside a herdr chat: the card that chat works on)
alma board add <board> "<title>" [--body "…"] [--attach FILE]… [--run]   (--attach uploads the file to the card)
alma board move <card> <todo|doing|review|done> [--index N]
alma board run <card> [--pane P]             start it now
alma board send <card> "<follow-up>"         send its chat more work; back to doing
alma board edit <card> [--title T] [--body B] [--workspace W] [--cwd DIR] [--agent A] [--attach FILE]… [--detach ID]…
alma board rm <card>
alma board delete <board>
alma board set <board> [--parallel N] [--follow on|off] [--project on|off] [--workspace W] [--cwd DIR] [--agent A] [--name N]
                         [--issues on|off] [--issue-label L|off] [--close-issues on|off]
                         [--sync-project <ref>|off] [--project-field F|off] [--project-map todo=X,…|off]
alma board sync <board>                      sync its issues and project now
alma board gather <board>                    each agent chat of its project (no place: of any) no card holds becomes a card; a chat fills them in
alma board issue <card>                      open an issue from a card and link them
alma board projects <board> [--owner O]      the GitHub / Gitea projects it can sync with
alma board item <card>                       add a card to the board's project
```
