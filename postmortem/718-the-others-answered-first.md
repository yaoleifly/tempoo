# 718: The others answered first

2026-12-28 · X: @starballl, #701 · Bots, rooms

## What happened

In a room of five Bots, some on online models and some on local ones, the owner wrote "@4 …". Bots 3 and 5 answered first. One of them posted "(no output)" followed by a paragraph on why it would stay quiet. Bot 4, on a slow local model, was still thinking when the owner's next message came, began again, and again with the one after that, and never answered.

## Cause

Three separate things, each of which looked reasonable on its own.

1. **A name was a question for a model.** `routeRoomMessage` found the "@4" itself, then asked the tool model whether the message was really aimed at Bot 4 or at the room, with 8 seconds to answer. Unsure meant everyone, and so did a timeout, no tool model, or an answer it could not read. With a local tool model the timeout was the usual case, so a name woke the whole room, and the fast Bots were first.
2. **The owner's word stopped everybody.** `OnUserMessage` cancelled every Bot at work before it knew whom the message was for, then woke only those it was for. "@a …" followed by "@b …" lost a's answer: a was stopped and nothing woke it again. A Bot that was woken began from nothing, so one that needs two minutes never answered an owner who writes once a minute.
3. **Silence had to be the whole reply.** The check for "(no output)" wanted nothing else in it. Small models like to explain.

## Fix

- A message that opens with a name is for whom it names. No model is asked. Words that may mean the rest too ("@4 what does everyone think", "@4 你们看下") still go to the router, and so does a name further in.
- With no verdict from the router the named Bots are woken, not everyone, unless the words are for the room.
- The owner's message is routed first, and then each Bot is settled by itself (`ownerSpokeLocked`):
  - one that still owes the owner an answer, and is not meant this time, goes on. Its draft is not HELD against what the owner put to others;
  - one that is meant and has just begun (15 seconds) begins again and reads both messages;
  - one that is meant and has been at work for longer finishes. Its draft is HELD once against the new message, so that it reads it. After that its answer goes out even if the owner has written again, and it reads the rest in its next turn;
  - "stop" and its like, said to a Bot, stops it at once however long it has worked. The Stop button and pausing the room work as before.
- In a room a reply that opens with the bracketed sentinel is silence, whatever follows it.

## Checks

- `room_routing_test.go`: 17 messages against a router that says "each", says nonsense, and says nothing; stop words in five languages and sentences that only look like them; the two-message cases above, with turns that last until the test lets them go. On the old code the routing table, both lost answers, the stop word and the explained silence all fail.
- The whole `bots` package, its room tests again with the race detector, and the server's room and Bot tests.
- Not run: a room with real local models.

## Lesson

A fallback is chosen for the case where it is rare. "When unsure, wake everyone" is harmless with a fast router and was the normal path with a slow one. When the text already says who is meant, the fallback is what the text says.

Cancelling work is only safe for whoever is also asked to start again. Here one list was stopped and another, shorter one was woken.

## Not covered

A Bot that owes an answer is still HELD when a teammate posts first, and gives up after the usual number of tries. Whether a message further in the text is aimed at the named Bot is still the router's guess when there is one.
