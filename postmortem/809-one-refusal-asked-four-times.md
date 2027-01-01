# 809: One refusal asked four times

2026-12-31 · found while adding CodeBuddy as a provider · ACP chats, Go server

## What happened

In a chat with an ACP agent, refusing a command brought the same card back,
up to four times in all. Each time the agent asked for the very command that
had just been refused.

## Cause

An agent often ends its turn without a word when a tool is refused. Alma then
sends it "continue" so it can answer, at most three times a turn.

A session that is already running keeps its own history, so it is sent only
the user messages at the end of the list. That used to be the last one. Since
`db5036e8a4` it is every user message after the agent's last answer, because
several messages sent while the agent works belong together.

The continuation put "continue" right after the request, with nothing of the
agent's between them. So the agent was sent the request again, with
"continue" behind it, and did what it was asked: it asked for the command.

The test for the continuation looked at the last user message, which was
"continue" both before and after that change.

The refused step also ended as "No result was recorded for this tool call".
The refusal was written into the stored reply, but the running turn saves its
own copy over it and never heard of the refusal.

## Fix

- `acpAfterDenial` puts what the agent said in the bubble that ended, and that
  the user refused, between the request and "continue". A running session is
  sent "continue" alone; one that has to start over gets the whole story.
- A refusal is recorded like a tool's result, on the Go and the Node side, so
  the step reads "Permission denied (…)".

## Checks

- The continuation tests turn the prompt into what a running session is sent
  and compare that with "continue", for each of the three continuations.
- The real CodeBuddy CLI against a stand-in model: a refused command shows one
  card, the file is not made, and the agent finishes with an answer. Before
  the fix the same run showed four cards.

## Lesson

A test of a prompt should look at what leaves for the agent, not at the list
it is made from: the step in between is where the request came back.
