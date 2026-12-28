# 700: Grok Build moved its chats, and Alma kept reading the old folder

2026-12-27 · X: @CyBrainSpark, issue #64 · herdr, Grok Build

## What happened

With a newer Grok Build in an agent chat, the chat panel stayed empty: no
messages, no history. The terminal of the same agent showed the conversation.
`GET /api/herdr/chat` answered `no_agent_session`.

## Cause

Alma reads a Grok chat from the records Grok keeps on disk, in
`~/.grok/sessions/<folder>/<session id>/chat_history.jsonl`. From 1.0.97 Grok
can run a session in its agent host instead. Such a session leaves nothing in
that folder. Its chat is one file somewhere else:

```
~/.grok/agent-host/projects/<folder>/agent-transcripts/<session id>/<session id>.jsonl
```

It is another format too: a line per message, its content in blocks as Claude
Code has them, other tool names (`Shell`, `StrReplace`), no times, no title, no
folder. A call may have no id, and its result may never be written.

xAI switches this on for some people first. The same Grok version still writes
the old folder on other computers, so it looked fine here.

## Fix

- Both places are read. A session is looked for in the old one and in the new
  one; one that is in both is read where it was written last.
- The folder's name is matched by the rule the new place uses: every run of
  other signs is one "-", a long name is cut and ends in a hash.
- The new records become the same lines the chat already reads
  (`groktranscripts.go`, `grok-history.ts`), with the new tool names drawn as
  the tools they are.
- A call without a result counts as over once Grok goes on. If its result is
  written later, it still takes its place.
- The records of Grok's helpers (`subagents/`) are not taken for the chat.
- Grok on another computer over SSH is looked for in both places as well.

## Checks

- Golden cases run in Go and in Node: tools, lines, finding a session, copies.
- A chat that is followed while it grows, in Go and in Node.
- A session on another computer: found and copied.

## Lesson

A program's own files are not an API. When a chat can't be found, "no session"
hides the reason. The version that breaks may be one that still works here,
because the change is switched on per person.

## Not covered

- Not tried with a Grok whose sessions its agent host runs: it isn't switched
  on for the account here. The format comes from the issue's samples and from
  the CLI that writes the same records.
- Two folders whose names differ only in signs (`/a-b` and `/a/b`) share one
  folder there, and can't be told apart.
- The new records have no times, so none are shown.
