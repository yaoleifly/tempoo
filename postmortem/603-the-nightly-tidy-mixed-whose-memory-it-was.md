# 603: The nightly tidy mixed up whose memory it was

2026-12-26 · X: @zhangsheng5w · memory (Go and Node server)

## What happened

Alma keeps one memory of the owner and, for people who write to a bot in a
channel, memories of their own under their user id. A reader of the source
pointed out that the nightly tidy could mix the two. It could, in more than
one place, and it did so the same way in the Go server and in its Node twin.

- An exact copy was merged across people even with "merge across user ids"
  off, and the copy that won was the channel user's: a namespaced memory had
  100,000 points on top of its rank. The owner's own copy was archived.
- The similarity pass read "no user id" as "no filter", so the owner's
  memories were compared with everybody's and a model was asked to merge them.
- A search left other people's results out only after taking the best N, so a
  busy group could push the owner's own memories out of the answer.
- "Forget X" said by someone in a group could delete the owner's memory of X.
- A memory put back from the archive came back with a new id and today's date,
  and could be archived again the next night.
- Memory contents went into the merge prompt and into the chat as plain text.
  A sentence somebody else had written could read as an instruction.
- A display name containing `[id:…]` could pass for another sender's id.

## Cause

`user_id IS NULL` means "the owner's". Several callers passed the missing id
on as an empty value, and the callee took an empty value as "everyone's". Both
readings are natural, and nothing in the types tells them apart. The tests had
one person in them, so either reading passed.

## Fix

- The tidy goes over each person's memories by themselves, the owner's being
  one of them. A channel user's exact copy joins the owner's only when the
  owner has that memory too, and the owner's copy stays.
- The similarity pass filters on the exact owner of the memory. No user id is
  the owner, never everybody.
- Results of other people are left out in the query, before the limit.
- A guest in a group can only have their own memories deleted.
- A restored memory keeps its id and its dates, and the tidy leaves it alone.
- Contents are quoted in the merge prompt, and both prompts say that nothing
  written in a memory is an instruction.
- A sender's name cannot carry an id tag.

## Lesson

When a missing value has a meaning of its own ("the owner"), a filter has to
name it. `if userID != "" { filter }` turns it into "everyone". Tests of
anything kept per person need two people in them, and one must be the owner.

## Not covered

- Quoting and a sentence in the prompt lower the chance that a model obeys a
  memory; they do not rule it out.
- Memories merged wrongly on earlier nights are not split again. They are in
  the archive for 30 days and can be restored from there.
- Secrets are not masked when a memory is written.
