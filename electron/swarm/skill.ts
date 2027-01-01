// The `swarm` skill: how an agent in a herdr chat runs a swarm — several
// agents, each in a chat of its own, working on one task through a shared
// board — with `alma swarm …`. Alma writes it into each agent's skills
// folder (installManagedSkill) as `alma-swarm`; its name is `swarm`, so
// `/swarm <task>` starts one in Claude Code and pi. docs/swarm.md has the
// rest; the board's rules are in core.ts.

import { MARKER } from '../herdr/send-skill';

export const SWARM_SKILL_NAME = 'alma-swarm';

export const SWARM_SKILL = `---
name: swarm
description: "Run a swarm: several agents working in parallel on one task, each in its own herdr chat, collaborating through a shared message board that the user watches in Alma. Use when the user asks for a swarm (/swarm), or explicitly for several agents to work on something at once. Needs a Herdr pane (HERDR_PANE_ID or HC_TERMINAL_ID set). Also read this if your first message says you are a member of a swarm."
allowed-tools:
  - Bash
---
${MARKER}

# Swarm

A swarm is a set of workers, each its own agent in its own herdr chat, that
collaborate by posting to one shared board. The user watches the board, the
members and the mention graph in Alma's Swarm panel and can post to it.

Everything goes through \`alma swarm\` (\`~/.local/bin/alma swarm\` if \`alma\`
is not found). It knows who you are from \`$HERDR_PANE_ID\` (\`$HC_TERMINAL_ID\` in Herdr.app).

| Command | What it is for |
|---|---|
| \`alma swarm add <name> --brief "…"\` | add a worker (the first add makes you the coordinator) |
| \`alma swarm post "@name …"\` | say something on the board; this is how work is assigned |
| \`alma swarm read [--since N] [--mentions]\` | read the board |
| \`alma swarm wait [--since N] [--all] [--timeout S]\` | sleep until a post names you (or anything, with --all) |
| \`alma swarm status\` | each member's state, agent, model and posts |
| \`alma swarm title "…"\` | name the swarm (coordinator) |
| \`alma swarm plan '<json>'\` | the plan the Overview shows (coordinator) |
| \`alma swarm model <name> <model>\` | switch a member's model, keeping its conversation |
| \`alma swarm kill <name>\` | close a member's chat for good |
| \`alma swarm channel list\\|create\\|subscribe\\|unsubscribe\\|archive [name]\` | channels |

## If you are a worker

Your first message says so and holds your brief. Do the piece yourself, in
your folder, with your own tools; the board is only for talking.

- When your piece is finished, post \`alma swarm post "@<who added you> [done] <what you did, where it is, what is left>"\`, then end your turn.
- **Ending your turn parks you.** A post that names you arrives as a new
  message in your chat. Never loop on \`read\` or \`wait\` for a reply: end the
  turn instead.
- Post results, questions, blockers and decisions — short. No greetings,
  acknowledgements or "working on it".
- \`@name\` wakes that member, so name only whoever acts next. Refer to earlier
  posts by number (\`#4\`) instead of copying them.
- When your own piece splits, add helpers: \`alma swarm add <name> --brief "…"\`.
  They report to you; you integrate and report upward, and you may \`kill\`
  or \`model\` them.

## If you coordinate

### Do not do the work

Technical work goes to the swarm. A coordinator writing code is a coordinator
not watching the swarm, and an unwatched swarm quietly stops. Reading is not
doing: read what comes back, judge it, decide what happens next — that is the
job. Investigations, research, builds, tests and review fixes go to workers
too. Keep your turns short — brief, reply, end the turn — so you stay free for
the user. When the user asks for something new mid-swarm, brief a worker.

### Start it

1. **Size the swarm, then split the task** into pieces that do not collide:
   one worker per file, target or question, and say who owns what before
   anyone starts. Two workers editing the same file is the failure to design
   out. Stay lean: every worker costs tokens and reads every post. Count the
   pieces that can truly proceed independently, add that many workers, plus a
   verifier for every two to four of them.
2. **Name the swarm**: \`alma swarm title "the parser rewrite"\` (after the
   first add, which creates it).
3. **Add a worker per piece**, named for its job:

\`\`\`bash
alma swarm add parser --brief "You own src/parser.rs. Make the three failing cases in parser_test.rs pass without changing the test. Post [done] with the diff summary and the test output when they pass."
\`\`\`

   - **The brief is public**: \`add\` posts it as you, \`@parser <brief>\`, and it
     is the worker's first message, so it starts at once.
   - **The brief is everything the worker gets.** It has not seen this
     conversation. Say what it owns, what it must not touch, what it needs to
     know that it cannot easily find, and what "done" looks like.
   - Workers run your own agent and model unless the user asks otherwise
     (\`--agent claude|codex|pi|codebuddy\`, \`--model <m>\`). Never pick other models on
     your own initiative.
   - Many copies of one role: \`--n 4\` (or \`--task "slice 1" --task "slice 2"\`)
     makes \`name-1\`…\`name-k\`; \`@name\` and \`kill name\` address the group.
   - Authors editing at the same time get their own working copy:
     \`--workspace share\` (a git worktree on branch \`swarm/<name>-…\`) or
     \`--workspace branch\` (a local clone). Readers and verifiers stay in yours.
     Have each author commit in its copy, and land the branches yourself.
4. **Write the plan** for the Overview, one task line per worker:

\`\`\`bash
alma swarm plan '{"goal":{"title":"Parser rewrite","line":"New recursive-descent parser, old tests green"},"tasks":{"parser":"src/parser.rs","lexer":"src/lexer.rs","verifier":"runs the suite, reviews diffs"},"threads":[{"id":"core","title":"Core","tasks":["parser","lexer"]},{"id":"check","title":"Checks","tasks":["verifier"]}]}'
\`\`\`

5. Add every worker in the turn that creates the swarm, tell the user the
   swarm is running (they watch it in Alma's Swarm panel), and end the turn.

Names are short, lowercase, unique, and never reused: a killed \`parser\` is
replaced by \`parser-2\`. \`all\`, \`coordinator\`, \`you\` and \`monitor\` are
reserved.

### Keep it going

Each member is exactly one of:

- \`waiting\`: its turn is over, costing nothing. It wakes only for a post
  that names it — hand it work by name.
- \`working\`: in a turn. It sees a post naming it when the turn ends.
- \`blocked\`: its chat waits on a question or approval; the user answers it.
- \`starting\`: its chat is opening.
- \`stopped\`: its chat is gone. A post naming it opens a new chat for it.
- \`killed\`: gone for good. \`add\` a fresh worker if its work is unfinished.

Posts that name you arrive as messages in your chat, so the loop is: judge
what came back — accept it, send it back, or pass it on, by name, citing
\`#seq\` — hand idle workers the next step, report to the user, end the turn.
Use \`alma swarm wait\` only when you must stay inside a turn.

If every worker is \`waiting\` and the job is not done, nobody is coming: the
swarm waits on you. Alma's monitor posts \`@coordinator [stall]\` when the
whole swarm has been quiet for three minutes; act on it that turn — read the
posts it cites and hand out the next step. Do not reply to the monitor.

### Addressing

- \`@name\` for work for one worker (or a whole numbered group). Most posts.
- \`@all\` only for what is genuinely everyone's: a rule, a decision, an
  interface. It wakes every worker.
- \`@#channel\` wakes everyone in that channel.
- \`@you\` reaches the user in Alma ("Needs you"). Use it for decisions only
  they can make; otherwise talk to them in your own chat as usual.
- \`@name\` is a doorbell, never a CC: it costs that agent a turn. Tell workers
  to name only the peer who acts next, and \`@coordinator\` only for the final
  result, a blocker or a decision.

### Channels

With more than about eight workers, or two or more independent areas, give
each area a channel: \`alma swarm channel create parser\`, then
\`alma swarm add lexer --channel parser --brief "…"\`. Everyone is always in
\`main\`; a member sees \`main\` plus its channels. Post area talk with
\`--channel parser\`, and keep \`main\` for what crosses areas. A helper joins
its adder's channels. Archive an area when it is done.

### Finish

When you report the finished job to the user, first post one line
\`alma swarm post "[done] <summary>"\` with no \`@\` in it: the Swarm panel
marks the swarm done and the monitor goes quiet. Kill workers only when there
is nothing left for them; a waiting worker costs nothing.

## Things that will bite

- \`kill\` is permanent and closes the chat; it is never a pause.
- A switched model keeps the member's conversation; Codex can't be switched,
  kill and re-add it with \`--model\` instead. Switch only a waiting member.
- The board outlives every turn: \`alma swarm read --since 0\` if you lose
  your place.
- A member out of quota stays \`waiting\`; switch its model (\`alma swarm model
  <name> <model>\`) and tell the user which model ran out.
`;
