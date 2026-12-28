# 526: Magpie was never asked what it embeds with

2026-12-25 · X: @OoopsHh · providers, memory

## What happened

With Alma connected to Magpie, memory could not use the OpenAI and Gemini
embedding models Magpie serves. The same models answered when Magpie's API was
called directly.

## Cause

Magpie's `GET /v1/models` lists the models that chat. The ones that embed come
only when a client asks for `?kind=embedding`. Alma never asked, so:

- Fetch models found none, and removed the ones Magpie itself had written into
  Alma's provider.
- Settings → Memory, seeing a provider without embedding models, offered
  OpenAI's own names instead. `text-embedding-3-small` is
  `openai/text-embedding-3-small` at Magpie: every call answered 404, model not
  found.
- The ten-minute refresh drops the models a Magpie stopped listing. It judged
  by the chat list, so an embedding model could go with them.

## Fix

- Fetch and the refresh ask a Magpie for `?kind=embedding` too, on Alma's own
  card, on an OpenAI provider at its address, and on another computer's Magpie.
  Only rows of `kind: "embedding"` count: an older Magpie ignores the question
  and answers with its chat models.
- A model that embeds is stored as such, without tool calls, and leaves only
  when an embedding list came back without it.
- A list read before this gets them from the refresh, once. When any stored
  model already says whether it embeds, the list is Magpie's or the user's and
  stays as it is.
- The memory picker offers no OpenAI names for a Magpie.
- A bare name saved earlier runs as the listed `vendor/name` model.

Both servers do this: `server-go/internal/providers/embedders.go` and
`electron/magpie-embedders.ts`.

## Lesson

A fallback list of well-known names is a guess about one vendor. Behind a
gateway it turns "I don't know" into a choice that fails later and elsewhere.
When a list is used to delete, check it covers everything it may delete.

## Not covered

Tried against a stand-in that answers as Magpie does, not against the
reporter's own setup. Other gateways are not asked for embedding models apart.
