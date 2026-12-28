# 604: One video in a chat stopped every tool

2026-12-26 · X: @MindfulReturn, GitHub issue 298 · turns (Go and Node server)

## What happened

An agent sent a 46 MB video in its answer. From then on every tool call in
that chat failed with 413, `echo` included, on every retry. A new chat worked.

## Cause

Two things that were harmless apart:

- A file in an assistant message was put into the conversation as base64,
  whatever its type. A user's video had long been replaced by a note with its
  path. The assistant branch had only pictures in mind.
- A tool that still runs in Node was sent the whole conversation with each
  call. Node reads one thing of it: how many results earlier web searches had,
  so that citations keep counting.

So the video, 62 MB as base64, went along with each call, and Node takes 50 MB
at most. The video stayed in the history, so the chat never got better.

## Fix

- A tool call sends only the earlier web searches, each result as `{}`. Its
  size no longer depends on the conversation.
- A file the assistant sent that is not a picture is told to the model as a
  line with its name, size and path, in Go and in Node.

The limit stays at 50 MB. Raising it would have moved the failure to a longer
video and kept sending it with every call.

## Lesson

Send the callee what it reads, not what is at hand. A request that carries the
whole history grows until something refuses it, and then everything that uses
that route fails at once.

## Not covered

- A large picture in an assistant message still goes to the model as a picture.
