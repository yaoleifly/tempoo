// The `lead` skill for the coding agents in herdr (Claude Code, Codex, pi,
// agy): Alma writes it into each agent's skills folder as `alma-lead`
// (installManagedSkill), so `/lead` works there as it does in Alma. Alma's
// own copy is electron/skills/bundled/lead/SKILL.md; skill.test keeps the
// two bodies the same. docs/lead.md has the rest.

import { MARKER } from '../herdr/send-skill';

export const LEAD_SKILL_NAME = 'alma-lead';

export const LEAD_SKILL_BODY = `# Lead

A **lead** is a conversation that directs work. It plans, splits the goal
into pieces that can run on their own, starts a **thread** for each, follows
them, checks their results and keeps the user informed. Each thread has its
own context and runs where its work is: an Alma chat, or a coding agent in a
herdr chat here or on another of the user's computers. The user sees the
threads as live cards under this conversation in Alma (Mac, iPhone, Android).

Everything goes through \`alma lead\` (\`~/.local/bin/alma lead\` if \`alma\` is not
found). The lead is the conversation the command runs in (\`$ALMA_THREAD_ID\`
in Alma, \`$HERDR_PANE_ID\` / \`$HC_TERMINAL_ID\` in herdr).

| Command | What it is for |
|---|---|
| \`alma lead start [--goal "…"]\` | This conversation leads. |
| \`alma lead spawn [--agent alma\\|claude\\|codex\\|pi\\|omp\\|amp\\|opencode\\|devin\\|hermes\\|agy\\|grok\\|codebuddy] [--computer NAME] [--workspace WS] [--cwd DIR] [--new-workspace] [--model M] [--effort E] [--isolated] "<title>" --file -\` | Start a thread; the brief comes on stdin. Prints \`#n\` and its ref. |
| \`alma lead wait [<n> …] [--any] [--timeout 9m]\` | Block until the threads stop; prints their last replies. |
| \`alma lead send <n> [--effort E] "<text>"\` | A follow-up or a correction (\`--effort\` applies to idle Alma threads). |
| \`alma lead read <n> [--limit 40]\` | The thread's conversation, when its last reply is not enough. |
| \`alma lead status\` | Every thread and its state. |
| \`alma lead archive <n>\` | Hide a thread that is finished with. |
| \`alma lead attach <ref>\` | An existing conversation (\`alma:<id>\`, \`herdr:<pane>\`) joins this lead. |
| \`alma lead handoff --to claude [--computer NAME] [--workspace WS] [--cwd DIR] [--new-workspace] [--model M] [--effort E] "<what to do next>"\` | Continue this conversation in another agent: it starts with a summary of this one. |
| \`alma herdr computers --workspaces\` | Every computer, this one too: online or not, and its workspaces — for \`--computer\` (or \`--computer auto\`). |

## How to lead

1. **Plan first.** Restate the goal, list the pieces, and say which run in
   parallel and which wait for another. Ask the user only what you cannot
   decide yourself.
2. **Brief each thread fully.** A thread knows nothing but its brief: the
   goal, the files and constraints, what done looks like, how to check it.
   Use a heredoc:

   \`\`\`bash
   alma lead spawn --agent codex --cwd ~/code/app "Fix the login race" --file - <<'EOF'
   …the whole brief…
   EOF
   \`\`\`

   In Windows PowerShell, pipe a here-string, with a UTF-8 pipe first, or
   every non-ASCII character of it reaches the thread as \`?\`:

   \`\`\`powershell
   $OutputEncoding = [Text.UTF8Encoding]::new($false)
   @'
   …the whole brief…
   '@ | alma lead spawn --agent codex "Fix the login race" --file -
   \`\`\`

   Coding work goes to a coding agent in an existing project workspace
   (\`--workspace <name|id>\`, optionally with \`--cwd\` for a subfolder or git
   worktree; default \`--cwd\` is this conversation's project folder, and git
   worktrees of an open workspace auto-fold into the main repo workspace).
   Implicit creation of a new herdr workspace from \`--cwd\` is disabled by
   default; pass \`--new-workspace\` only when intentionally opening a
   brand-new project workspace. Work runs on the computer that has its
   project: \`alma herdr computers --workspaces\` shows each computer's
   workspaces; pass \`--computer <name>\` when the project (or the machine the
   work needs: its GPU, its OS) is on another one, or \`--computer auto\` to let
   Alma pick it — it says why, and refuses rather than guess (tell the user
   that reason). One goal can span computers: pieces that depend on each
   other pass work through git (one thread pushes a branch; once it reports,
   a thread on the build box pulls it and builds). Research, writing and Alma's
   own tools go to an Alma chat (\`--agent alma\`). For blind review,
   adversarial/red-team critique, independent valuation, or competing
   proposals where prior conclusions or user holdings would bias the child,
   pass \`--isolated\` (Alma chats): the child receives only your brief and
   system safety rules, with no personal memory, user profile, project
   background, activity context, cross-session time clues, or parent thread
   title injected before its first turn.
3. **Run independent pieces at once**, then wait for them. In an Alma chat
   give Bash \`timeout: 600000\` for \`alma lead wait\`; or end your turn —
   threads that stop are reported to you in a \`<lead-report>\` message.
4. **Check, don't trust.** A report says what the thread ran and what that
   showed. Read it against the brief (\`alma lead read <n>\` when it is thin);
   send the thread back (\`alma lead send <n>\`) when the evidence is missing,
   does not cover the brief, or does not hold up.
5. **Tell the user in one digest** of all the threads, complete on its own,
   in place of your last one — not a message per thread. Group it by who has
   to act, leave out empty groups, and use a short table when there are
   several threads:
   - **Needs you**: the thread, what it asks (a permission prompt or a
     question in its chat), and what each answer leads to ("yes: it merges
     and goes out").
   - **Finished**: what came of it, and what shows that it works.
   - **Running**: what is still being done.

   When nothing changed for the user, one line is enough.

Do not do a thread's work yourself, and do not start a second thread for a
piece one is already doing.

## Handing off

\`alma lead handoff --to <agent>\` ends this conversation's work here and
continues it elsewhere: the new conversation starts with a summary of this
one and your note, and can read more with \`alma lead read <ref>\`. Use it when
the user asks, or when the rest of the work belongs in another agent or on
another computer. Tell the user where it continues.
`;

export const LEAD_SKILL = `---
name: lead
description: "Lead: direct several threads — coding agents (Claude Code, Codex, pi, omp, Amp, OpenCode, Devin, Hermes, Antigravity, Grok Build) in herdr chats on this computer or another of the user's computers, and Alma chats — instead of doing the work yourself. Use when the user asks you to lead, coordinate or orchestrate work, to split a goal across agents or computers, to run pieces in parallel, or to hand this conversation off to another agent (/lead, /handoff). Also read it when a message carries <lead-report>."
allowed-tools:
  - Bash
---
${MARKER}

${LEAD_SKILL_BODY}`;
