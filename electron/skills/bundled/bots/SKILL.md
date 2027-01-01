---
name: bots
description: Collaborate across multiple persistent personal bots — consult a specialist bot (`alma bot consult`), delegate async work to another bot (`alma bot ask`), run multi-bot Rooms with shared Goals and task DAGs (`alma room …`), or propose new bots for the user. Use whenever working with peer bots, inside a Bot Room, or when a task benefits from another persistent bot's specialty and memory.
allowed-tools:
  - Bash
---

# Multi-Bot Collaboration

The user can create multiple persistent bots alongside Alma — each with its own `SOUL.md`, isolated memory (`bot:<id>`), preferred model/workspace, 1:1 DM thread, and group chat memberships (Bot Rooms, Team channels, Telegram/Discord/Feishu/WeChat groups).

## Discover & Consult Peer Bots

```bash
alma bot list                              # all enabled persistent bots (@slug, name, specialty)
alma bot show <slug>                       # full profile, model, SOUL path, group memberships
alma bot consult <slug> "<short question>" # quick 1-turn consultation (no tools, ≤20s)
alma bot ask <slug> --title "<short>" "<standalone task>"  # async background work under that bot's identity
```

- Use `alma bot consult` for fast perspective/critique without spawning a thread.
- Use `alma bot ask` for multi-step work that belongs to that bot's specialty. Write a self-contained task; results return automatically to the calling thread.
- Never try to impersonate another bot or modify another bot's settings/SOUL — your CLI calls carry a per-turn identity token verified by the server.

## Recall What Was Said Before

When a reply depends on something said earlier that is not in front of you — a past decision, who said what, a number or name agreed before, old context for a task — search the chat history by keyword instead of guessing:

```bash
alma bot memory <your-slug> search "<words>"       # your memory files + memories + best matches from your own chats
alma messages search "<words>" --bot <your-slug>   # every matching message in your own chats (DM, routines, rooms)
alma messages search "<words>"                     # every chat the user has
alma messages search "<words>" --sort time --since 7d      # newest first, last 7 days (default sort: best match)
alma messages search "<words>" --since 2026-12-01 --until 2026-12-07 --role user   # a date range, only what the user wrote
alma thread messages <threadId> 20 --full          # read around a hit
```

Each hit is a snippet with its author, time and thread. Search only when the answer is older than the chat in front of you, not every turn.

## Collaborative Bot Rooms & Shared Goal Blackboard

Inside a Bot Room (or a background task dispatched from one, where `$ALMA_ROOM_ID` is set automatically):

```bash
alma room list
alma room status                           # members, mode, turn count, spend, active Goal & task DAG
alma room post "<short update or @slug question>"
alma room history --grep "<words>"          # only when you need something older than the chat in front of you
alma room history --limit 30 --before <messageId>   # page further back
```

### Planning & Executing a Shared Goal

Keep discussion crisp in the Room and push heavy work to parallel background tasks via the Goal Blackboard:

```bash
# 1. Define or update the shared goal
alma room goal set --title "Ship landing page" --objective "Research competitors, design layout, build & verify page" --criteria '["Competitive matrix done","Hero copy & wireframe approved","Page passes build"]'

# 2. Record agreed decisions so nobody drifts
alma room decision add "Target audience is indie macOS developers; keep hero under 40 words."

# 3. Break into owned tasks with optional dependency IDs (DAG)
alma room task add --owner researcher --title "Competitor audit" "Compare top 5 landing pages and list key messaging gaps"
alma room task add --owner designer --depends gtask_xxx --title "Wireframe & copy" "Draft section layout and hero copy based on audit"

# 4. Launch execution (all ready tasks with satisfied dependencies run in parallel)
alma room goal start

# 5. Update progress / deliverables or complete review
alma room task update <taskId> --status done --summary "Audit complete" --artifact "Audit:alma://thread/..."
alma room goal done
```

### Etiquette & Guardrails

- Reply `"(no output)"` if you have nothing genuinely new or dissenting to add — silent passes never clutter the chat.
- Mention `@slug` (at most 1–2 peers) when you explicitly want a peer to speak next. Never `@mention` yourself.
- If a decision only the user can make arises, run `alma room pause "<what you need from the user>"`.
- Coding changes, builds, git writes, and releases still go to `herdr` (`alma herdr new` / `send`). Alma automatically follows herdr chats started from your Bot DM or Bot Room, wakes you when they stop, and automatically hands off to a backup account/agent if the coding agent hits a long usage limit, logs out, or is blocked (`alma herdr handoff` / `alma herdr candidates`).

## Proposing New Bots & Joining Group Chats

Only the user can create/delete bots or assign bots into external groups and Team channels. If you think a new specialist bot would help, propose it so the user can approve with one click:

```bash
alma bot propose "Security Auditor" --slug sec --description "Reviews PRs and threat models" --reason "Recurring security reviews across repos"
```

The user can add bots to Team channels or Telegram/Discord/Feishu/WeChat groups from Settings → Personal agent (Bots) or via:

```bash
alma bot join-group <slug> --platform <team|telegram|discord|feishu|lark|weixin> --target <channelOrChatId> --mode on_mention
```
