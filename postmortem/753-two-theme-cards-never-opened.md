# 753: The Inline Code card in the theme editor never opened

2026-12-28 · found while adding a chat bubble color (X: @zyh6036) · desktop, Settings → Color Scheme

## What happened

The theme editor has an "Inline Code" card, folded at first because few people need it. Clicking it did nothing. It had been that way since the card was added on 2026-12-09. Those two colors could only be set by importing a theme or asking Alma to write one.

## Cause

`collapsed[title]` means "folded" for the usual cards and "open" for optional ones, which start folded. The click wrote `collapsed[title] = expanded`. For a usual card that flips the value. For an optional one, `expanded` is the value itself, so the click wrote back what was already there.

The tests called the editor's functions and never clicked the card.

## Fix

The click flips the stored value, whatever it means: `collapsed[title] = !collapsed[title]`.

## Checks

`TestTcEditorBubble` clicks the Chat Bubble card open, folded and open again, resets a color from it, and opens the Inline Code card. It failed before the fix.

## Lesson

- A new thing that starts closed needs a test that opens it the way a person does.
- One flag with two meanings is safe to flip, not to compute from what it means.
