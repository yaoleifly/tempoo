# 569: a gateway refused every message over a field Alma had added

2026-12-26 · X: @rawfruitsugar · chat, providers · Alma Server and desktop

## What happened

With LiteLLM as the provider, the first message of every chat failed at once
with HTTP 400:

    litellm.UnsupportedParamsError: anthropic does not support parameters:
    ['prompt_cache_key'], for model=claude-sonnet-5-6.

The user had typed nothing wrong and could switch nothing off: they had never
set such a field.

## Cause

Alma adds optional fields to a request: `prompt_cache_key` so that a
conversation keeps its cache, `tool_choice: "auto"` with tools, and others.
OpenAI knows them all, and most compatible hosts ignore what they don't know.
LiteLLM, as it comes, looks each field up for the model behind it and refuses
the whole request over one it can't pass on.

Which field depends on the model and on the type of the provider in Alma:

| Provider in Alma | Refused | For |
| --- | --- | --- |
| OpenAI, or Custom with Responses | `prompt_cache_key` | Claude, Gemini, Ollama |
| Custom with Chat Completions | `tool_choice` | OpenAI models LiteLLM doesn't know yet |

So no list of "hosts that take this field" could have been right: the same
host takes it for one model and not for the next.

## Fix

- An optional field that a host names as unsupported is left out and the
  request is sent again. This is remembered per address and model until Alma
  restarts, so only the first message pays for the extra round
  (`server-go/internal/turns/refusedparams.go`, in Node
  `electron/refusedParamsFallback.ts`).
- Only fields that Alma adds by itself, and that a chat works without, are ever
  dropped. A refused *value* ("temperature must be 1") and a field set by hand
  under Extra Body still reach the user as an error.
- The log says so: `[RefusedParams] host does not take prompt_cache_key for …`.

Checked against a real LiteLLM 1.115: four ways to set it up in Alma, with
three models each. Five or more of them failed before, all twelve answer now.

## Lesson

- An optional field is a guess about the other side. A guess that is refused
  is taken back, not shown to the user as their error.
- "OpenAI compatible" hosts differ in what they do with a field they don't
  know: ignore it, pass it on, or refuse. Try at least one that refuses.
- A new OpenAI-style request has to go through the same wrapper.

## Not covered

- A host that answers 200 and puts the refusal in the stream's first event.
- Hosts of a fixed vendor (DeepSeek, AIHubMix, OpenCode Go) don't have the
  wrapper: their fields are known.
- Not run on Windows.
