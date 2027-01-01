# Legion — standing squads of agents

A **legion** is the person's standing roster of agents. Each **unit** has a
callsign (Alpha, Bravo …), a role, an agent (Alma, Claude Code, Codex, pi,
agy), an optional model and computer, and a record: operations fought, won,
and sent back. A **squad** is a set of units bound to one project, with:

- a **formation**: how its members work together;
- standing **orders**: budget, time limit, worktrees, never push to `main`;
- **objectives**: the test commands that decide whether an operation is won.

An **operation** is a squad sent on a task. Its commander is a Lead
conversation (docs/lead.md). The commander starts every other member with
`alma lead spawn`, using exactly that unit's agent, model and computer.

Code:

- `electron/legion/core.ts`: the pure rules, which are ranks, the scaffold
  plan, the brief and debrief scoring.
- `electron/legion/legion.ts`: the service, which also handles storage,
  deploy and debrief.
- `electron/legion/routes.ts`: the routes.
- `electron/skills/bundled/legion/SKILL.md`: the managed `legion` skill.
- `bin/alma legion`: the CLI.
- `desktop-native/internal/app/lg_page.go`: the desktop page on
  `/agents/legion`.

The data lives in `<userData>/legion/legion.json`, a single JSON file.

## Roles

| id | en | zh |
| --- | --- | --- |
| `cmd` | Commander | 指挥官 |
| `eng` | Engineer | 工兵 |
| `rev` | Reviewer | 审查官 |
| `sco` | Scout | 斥候 |

## Ranks

Level *i* needs `RANK_WINS[i]` won operations: 0, 1, 3, 6, 10, 15, 22 or 30.
The levels run Recruit, Corporal, Sergeant, Second Lieutenant, Lieutenant,
Captain, Major and Colonel. From Lieutenant up, a unit also needs a win rate
of at least 80%. When a squad is staffed, veterans of the role come first,
best rank first; recruits fill the rest.

## Formations

| id | play |
| --- | --- |
| `relay` | One engineer at a time; each starts when the previous one has finished and been checked. |
| `pincer` | The task is split by area and every engineer starts at once; the reviewer checks the whole at the end. |
| `race` | Every engineer gets the same task in its own worktree; the reviewer keeps the best attempt. |
| `cover` | The engineer does one step, then the reviewer checks it, then the next step. |

## The scaffold (one click)

`POST /api/legion/scaffold {projectId|cwd, template}`, or
`alma legion init [--template …]`, reads the project and makes its squad:

- **Areas**: its packages and top-level dirs, with their test commands and
  how many files changed in the last 30 days.
- **Agents**: the coding agents that are installed (Alma when there are none).
- **Computers**: the computers it can use.

| template | formation | slots |
| --- | --- | --- |
| `standard` | pincer | commander (Alma), scout, one engineer per busiest area (at most 3), reviewer |
| `light` | cover | commander, one engineer on the whole project, reviewer |
| `assault` | race | commander, three engineers on the same task, reviewer who picks the best |

The reviewer uses a different agent from the first engineer so that it
cross-checks the work. The objectives are every area's test command.

A squad keeps `scaffold` (template, recruits, scan) while it is fresh. In that
state it can be re-templated (scaffold with `squad`) or undone
(`POST /api/legion/undo`), which removes the squad and the recruits it brought.
Editing it by hand, or deploying it, makes it a normal squad; after that a
scaffold call answers 409.

## Operations

- `POST /api/legion/deploy {squad, task}` starts an operation. It opens a new
  Alma commander chat whose first message is the brief: the members and how to
  start each one, the formation's play, the orders and the objectives. It
  answers `{op, lead, threadId}`. Only one operation per squad can be active,
  so a second deploy answers 409.
- `POST /api/legion/debrief {op, signoff?, end?, lost?}` runs the objectives in
  their directories.
  - If all pass, or a squad with no objectives is signed off, the operation
    is **won**. Every member's record is updated and an MVP is named.
    Promotions are reported.
  - If any fail, the operation stays active and the failures are reported.
  - `end` closes it as **ended**: stopped by hand, neither won nor lost, so
    it leaves the win rate alone. `end` with `lost: true` closes it as **lost**.
  - Reworks (`--rework CALLSIGN`) count against that unit's record.
- Every change broadcasts `legion_changed` on `/ws/threads`, and clients
  refetch.

Objectives must stay inside the project: `dir` is relative and may not
contain `..`.

## The battle

An operation goes through two phases (`op.phase`):

1. **briefing**: the scout reads the code (`alma legion scout`), and the
   commander files a plan of rounds and conflicts (`alma legion plan`). When
   the squad confirms briefings (the default), nobody but the scout may start
   until the user says go (`POST /api/legion/confirm`). A `scoutOnly`
   operation stops here.
2. **battle**: the rounds. The commander starts each member with
   `alma legion spawn <callsign>`, which runs a Lead child with exactly that
   unit's agent, model and computer (`base`), titled `<Callsign>: <what>`.

Every 4 s the service reads the commander's Lead children and moves each
member through `pending → starting → working ⇄ needs_you → done`
(also `idle`, `error`, `stopped`, `missing`, `withdrawn`), keeping a
timeline of segments (`work`, `wait`, `rework`). A member that starts
waiting on the user raises an **ask** (`auto: true`) and a phone push. Every
30 s it adds up the spend: Alma threads from `usage_records`, local herdr
panes from their session files. Over the budget, the squad is paused and the
user is asked (`kind: "budget"`, options `raise` / `end`), or not, as
`orders.overBudget` says.

What the user (desktop panel, phone) and the service tell the commander
arrives as one message wrapped in `<legion-op id="…">`. Messages for a busy
commander wait and go together when it is free.

### The board

`op.board.regions[]`: the project's folders as hex regions
(`{dir, kind, churn, cells: [{q, r}], scouted, owner?, state, progress,
objective?, tests?}`). Axial hex coordinates; the busiest folder sits at the
centre. `state` is `idle`, `active` (its owner at work), `taken` (changed and
its tests reported passing) or `conflict`. `progress` is 0..1 of its cells
taken. Unscouted regions are drawn hatched.

### Routes for clients

All answer an `OpView` unless noted:
`{op, squad: {id, name, formation, cwd, orders, signoff, objectives}, progress: {callsign: 0..1}}`.

| Route | Body | |
|---|---|---|
| `GET /api/legion/active` | | `{ops: OpView[]}`: every active operation (the chat's squad bar). |
| `GET /api/legion/op` | `?op=ID`, `?lead=REF` or `?ref=REF` | The operation by id, by its commander, or by a commander or member conversation. 404 when none. |
| `POST /api/legion/confirm` | `{op, choices?: {conflictId: choice}}` | The go on the briefing. |
| `POST /api/legion/resolve` | `{op, conflict, choice}` | A choice is `owner:<callsign>`, `first:<callsign>` or `ignore`. |
| `POST /api/legion/answer` | `{op, ask, answer}` | An answer: one of `ask.options`, or free text. |
| `POST /api/legion/order` | `{op, callsign?, text}` | An order to a member (straight to its conversation) or, with no callsign, to the commander. |
| `POST /api/legion/swap` | `{op, callsign, model}` or `{op, callsign, unit}` | Another model, or another unit in its place. |
| `POST /api/legion/reinforce` | `{op, callsign, unit?}` | A second engineer beside it (the best free one, or a new recruit). |
| `POST /api/legion/withdraw` | `{op, callsign}` | Takes it out. |
| `POST /api/legion/pause` | `{op, paused}` | Holds the squad, or lets it go on. |
| `POST /api/legion/retry` | `{op, callsign}` | Its part again (after a failed debrief). |
| `POST /api/legion/followup` | `{op, kind: "merge" \| "retro"}` | `{ok}`. Asks the commander to land the branches, or for a retrospective. |
| `POST /api/legion/perk` | `{unit, choice}` | A unit: the promotion's ability picked (`choice` = an option id, or `skip`). |
| `POST /api/legion/unit/export` | `{unit}` | The unit as a file. |
| `POST /api/legion/unit/import` | `{unit: file}` | A new unit with that make-up and record (a free callsign). |
| `GET /api/legion/bases` | | `{bases: Base[], weekCost, ops: [{id, task, state, at, bases, cost}]}`. |

`op` fields a client draws: `phase`, `paused`, `round`, `rounds[]`
(`{title, tasks: [{callsign, what, area?, base?, est?}], maxRework?}`),
`members[]` (`{callsign, unitId, role, agent, model?, ref?, n?, state, area?,
base?, round?, segments[], cost, reworked?, reinforces?}`), `asks[]`
(`{id, from, text, options[], at, answer?, answeredAt?, auto?, kind?}`; open
ones have no `answeredAt`), `feed[]` (`{at, kind, who?, text, ask?, data?}`,
newest last), `conflicts[]` (`{id, path, callsigns, choice?}`), `estimate`
(`{minutes, cost, spread}`), `cost`, `scouting`, `mvp`, `mvpWhy`,
`changes`, `debriefs`, `state`.

A `legion` phone push carries `alma.kind = "legion"`, `legionOp`, and
`legionAsk` for a question; `threadId` is the commander's conversation (an
Alma thread id, or `herdr:<pane>` with `paneId`), `lead` its Lead ref.

### Units

Besides `stats`, a unit carries `skills[]`, `abilities[]` (`{id, text, rank,
at, from}`, picked at promotions), `lessons[]` (from reworks, carried into
its briefs), `pendingPerk` (`{rank, opId, options: [{id, text, from}]}`
waiting for the user), `history[]` (its last 40 operations) and `origin`
(the conversation it was made from). The roster's `UnitView` adds `record`
(`{rate, reworkRate, medianMinutes, costPerOp}`), `support` (the units it
fought beside: `{callsign, ops, wins, link}`; `link` = a strong pair) and
`busy`.

### Bases

Each computer is a base: `{id, label, state, local, cores?, load?, memUsed?,
memTotal?, tools?, slots, busy}`. `slots` is how many agents it runs well
(half its cores, 2 to 8); `busy` those of ours at work there. With
`orders.base = "auto"`, deploy sends each engineer to a base that has its
region's toolchain (Xcode work only where `xcodebuild` is), then the idlest.

## Desktop

The page lives on `/agents/legion`. It is reached from:

- The **Legion** icon at the foot of the herdr sidebar, after Boards.
- **Legion** in the Alma pen's right-click menu.
- **Legion** in the command palette.

What the page shows:

- **With no squads:** the project, which defaults to the one the person was
  in, with Assemble (the standard scaffold) and Start blank.
- **With a squad:**
  - The header: the squad switcher (with New squad), the formation, Deploy,
    and a More menu with Refresh and Delete.
  - A fresh scaffold's bar: what it was assembled from, a
    Standard/Light/Assault segmented control and Undo.
  - The active operation: Open commander, End, and Debrief (or Sign off when
    the squad has no objectives).
  - The members as cards, then the objectives, the orders and the roster.

A server without `/api/legion` (an older Alma) hides the entry.
