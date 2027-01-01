# 782: A Bot asked something and the phone showed nothing

- **Reported**: 2026-12-29, by e-mail: on the phone, the questions a Bot asks can't be seen. The same
  gap for ACP agents was already on file (GitHub #1146, related #686)
- **Affected**: Android up to 11.19 and iOS 1.69 up to its 2026-12-29 builds
- **Severity**: high: the Bot waits up to 10 minutes for an answer that can't be given from the phone

## What happened

A Bot calls its ask-the-user tool, the computer lists the question and pushes it to the phone, and the
chat list marks the chat as waiting. Opened, the chat shows the sentence before the question and
"is thinking" or "Working". No question, no choices, nothing to send.

Reproduced on an iPhone simulator (iOS 27.2) with the unchanged app and on an Android emulator with the
published 11.19, against a computer of its own with a stand-in model that asks on demand.

## Cause

The card with the choices was drawn inside the message, on the tool step that asked. So it needed that
step to be drawn, and to be known by name:

- a Bot's own chat and a Bot room draw no tool steps at all. That is the report;
- an ACP agent's question comes under the agent's own tool name, or with no step (#1146);
- a subagent's step is on the subagent's page, not in the chat that waits.

The "waiting" marks are read from another list, `app.pendingQuestions`, which had the question all
along. This is 540 again: approvals were moved over the composer then, questions stayed on the step.

A second cause, on Android only: the list was fetched once after connecting. When that one request
failed, or a question was raised while it was on its way, the question was gone until the next connect.

## Fix

- iOS and Android: one card over the composer, in every chat, drawn from `app.pendingQuestions`
  (`Chat/ComposerQuestions.swift`, `chat/ComposerQuestions.kt`). Which chat a request belongs to is one
  rule, shared with approvals (`AsksInChat`).
- The step in the message only says "Waiting…", so an ordinary chat doesn't show two cards.
- What was picked and written is kept by request, so leaving the chat loses nothing.
- A long question scrolls inside the card, short of the header; Skip and Submit stay in reach, with the
  keyboard up too, and in a Bot room, where the least room is left.
- Android: the fetch tries again (0, 500, 1500 ms), and what comes over the socket meanwhile is applied
  on top of its answer (`PendingRefresh`), for questions and approvals.

## Checks

- On both, by hand: one choice, several choices, own words, two questions at once, Skip, answered on the
  other phone, a draft after leaving and coming back, a Bot room with two Bots asking, the personal
  chat, an ordinary chat, and a question raised while the phone was offline. The answers were read in
  what the model received.
- Tests: `ComposerQuestionsTests` (iOS), `QuestionOverComposerTest`, `ComposerApprovalsTest`,
  `PendingRefreshTest` (Android).

## Not covered

- No real iPhone or Android phone: none could be used for it that day. Simulator and emulator only.
- With the keyboard up in a Bot room, the "@" list still pushes the iOS page up. It did before too.

## Lesson

- What asks the person must be drawn from the list of what is waiting, never from the step that asked.
  A chat that leaves something out of the drawing would leave the question out with it.
- When a fix moves one kind of request (540), look for its siblings the same day.
