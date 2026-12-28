# 681: "off" was never said, and nothing told the assistant to stop

2026-12-27 · X: @wonderfulvvorld · server (Go + Node), prompts, skills

## What happened

A fresh install talked to DeepSeek through an OpenAI-type gateway, with thinking
set to off. The model went on thinking at every step. The user asked where the
tokens of a small question had gone: that took 70 steps and 5 min 45 s. The next
message, "please do it", took 151 steps and 14 min. The setting it was asked to
change was in place after 57 of them; the other 94 went into reading how Alma's
server works.

## Cause

Two separate things.

1. For most providers "off" meant "send no reasoning option". That is right for
   a model that thinks only when asked. DeepSeek, GLM, Doubao Seed and Qwen think
   unless they are told not to, so silence meant "on". Only the DeepSeek provider
   type sent the switch; the OpenAI type, custom providers and plugin providers
   did not. A model the catalogue didn't mark as reasoning was worse: its "off"
   was dropped before any of this was looked at.
2. The system prompt had rules for starting work, for checking it, and for asking
   less. It had none for ending. The skills that answer questions about Alma
   didn't name `alma usage`, so the assistant worked the figures out from files.

## Fix

- `thinkingoff.go` / `thinking-off.ts`: one table of which model families need an
  explicit switch and which field carries it: `thinking: {type: "disabled"}` for
  DeepSeek, Doubao Seed and GLM 4.5 to 5.2, `enable_thinking: false` for Qwen, and
  `reasoning.effort: "none"` on the Responses API. Models that can't stop thinking
  get nothing.
- It goes out for the OpenAI type, custom providers (chat and Responses) and
  OpenAI-compatible plugins, and for the small side calls (titles, summaries).
- A model that isn't marked as reasoning gets it only when somebody picked "off"
  for the chat, the message or the project.
- A gateway that refuses the field gets the same request again without it, and
  isn't sent it any more (the list from PM-569).
- The judgment part of the system prompt now says to size the work to the request
  and to stop once the change is made and checked; anything else goes in the reply
  as a suggestion.
- The guide and self-management skills name `alma usage` and say to stop once the
  question is answered.

## Checks

- 82 new golden cases shared by Go and Node, and a table of 31 model names.
- `TestCtThinkingOff` reads the request that reaches a mock gateway, in both server
  modes: four provider shapes, a gateway that refuses, two unmarked models.

## Lesson

"Off" is a value, not the absence of one. When a setting has an off position, test
what reaches the wire in that position too, against a server whose default is on.

## Not covered

- No real DeepSeek, GLM, Doubao or Qwen account was used; the fields come from the
  vendors' documentation.
- OpenAI's own GPT models with "off" still get no field.
- The stop rule is a rule in a prompt. Its text is tested; how many steps a given
  model saves with it was not measured.
