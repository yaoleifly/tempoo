# 728: With every tool off, a chat still carried ten tools and a 44,000-character prompt

2026-12-28 · X: @SatoshiSilk · desktop + server, chat turns

## What happened

Somebody tried a quantized local model in Alma. With Alma's tools it answered badly, so they switched every tool off, and it still answered badly. The same model asked in the browser, or in an agent's session, was fine.

The settings call this choice a plain chat ("纯对话模式"), and the composer says no tools are on.

## Cause

Switching everything off only emptied the user's own selection. The turn then added what it always adds:

- ten tools: Bash and its two helpers, Skill, the widget and chart tools, AskUserQuestion, run_script (14,623 characters of schemas);
- the whole system prompt, 43,972 characters: how to use the shell, the `alma` commands, notifications, deep links, moods, tasks, the crew.

A large model reads past that. A small one tries to follow it: it writes tool calls nobody asked for, or talks about the instructions. On the reporter's kind of machine it also costs the time to read all of it before the first word.

`noTools`, the switch the API has, was no better: it dropped the tools and kept the whole prompt, which speaks of tools the model did not have.

## Fix

One rule says when a turn is a plain chat (`turnprep.PlainChat`, `electron/plainChat.ts`): the user's own send, no tool, no MCP server, no skill they picked, no Artifacts. Then:

- no tools are sent;
- the system prompt is short: where the model runs, that it has no tools, the date, the user's security rules, their SOUL.md and USER.md, the channel's own prompt, a Bot's name;
- what is remembered still comes along, without the part that tells the model to write memory files.

These keep what they had: agents behind ACP, `alma run`, cron and lead threads, isolated threads, and turns somebody else started (they inherit the chat's last selection, which is not a choice made for them). So does a Claude model whose history holds tool calls: that request needs its tools list.

## Checks

- One "say hello" request to a mock model, everything off: 1,526 bytes, no tools, a system prompt of 810 characters. Tools on Auto is unchanged (16 tools, 44,367 characters).
- `TestCtPlainChat`, with the Go server and with Node: off, on again, and off after a tool ran in the same chat.
- The rule's 20 cases are one file, read by the Go test and the Node test; the prompt's golden cases are shared too.
- Not run: a real quantized model. What the request holds is checked, not how much better the answers get.

## Lesson

A setting that says "off" has to be checked in the request that leaves, not in the selection it empties. Here every layer did what its name said, and the sum was still ten tools.

## Not covered

- "Auto" sends a small local model the same tools and prompt as a large one.
- An API caller's `noTools` still gets the whole prompt.
