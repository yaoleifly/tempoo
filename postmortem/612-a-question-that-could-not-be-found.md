# 612: A question that could not be found

2026-12-26 · X: @GoodMan_Lee · Legion (desktop, iOS, Android, server)

## What happened

A Legion squad said that one thing waited for the user's confirmation. Clicking it led from the bar to the battle, to a member's chat, back to the bar, and nowhere was there anything to confirm.

## Cause

Several faults led into the same loop:

1. **A question that was over still counted on desktop.** When a member's agent stops waiting by itself, the server closes the question with a time and no answer. The phones ask "has it a time?", the desktop app asked "has it an answer?", so "1 asking" stayed for good, with a card that could only open a chat in which nothing waited.
2. **The briefing did not draw questions** the bar counted.
3. **A question without ready answers could not be answered where it stood.** The card's only button opened the chat, and the chat showed nothing to confirm, since the question lives in the operation. On iOS the commander's own question had no button at all.
4. **An answer given in the chat did not close the question.** The commander had its answer and carried on; the question stayed.
5. **Questions stood below the map and the members**, outside what is visible. The bar opened the battle at its top.
6. A plan waiting for **Go** was shown as a muted "Briefing", like a state that needs nothing.

## Fix

- One rule on every client: a question is open while it has no `answeredAt`.
- Questions come first, above the map, in the briefing too, with the name of who asks. Any question the commander put in words can be answered there in words, with or without ready answers, and closed when it was answered elsewhere.
- Only a question the agent itself waits with (an approval, for example) opens the chat, because it can only be answered there. With one of those, the bar's button says who asks and opens that chat directly.
- The commander closes its question when the user answers it in the chat (`alma legion answered <id> "…"`); its open questions are in its context at every turn.
- A plan that waits for the user says "To confirm" in the bar and on the phones.

## Lesson

- "Something waits for you" is a promise: every state that counts must lead, in one click, to a place where it can be ended. Test the way from the number to the end, not the number and the card on their own.
- When a record can end in more than one way, there must be one function that says whether it is open. Three clients had two rules.
- If the same question can be answered in two places, both must close it.

## Not covered

- An operation led by Codex, Claude Code or another agent in the agents list closes a question answered in its chat only when that agent runs the command. Until then the user closes it.
- Questions the server itself asks (budget, a stalled squad) are in English in every language, as before.
