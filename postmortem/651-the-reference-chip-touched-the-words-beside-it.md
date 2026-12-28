# 651: the reference chip touched the words beside it

2026-12-27 · desktop app

## What happened

In a sent message, a reference chip ("Magpie" in its box) stood right against
the next word, with no room between the box and the letters. In the composer
the same text had a space there. A line break typed beside a chip was lost
too, so a chip on its own line joined the lines around it.

## Cause

`mzUserSource` trimmed every piece of text between two chips, copied from the
retired React renderer, where each piece was a span of its own. The space the
composer puts after a picked reference went with it, and so did line breaks.

A second case had no space to lose: Chinese and Japanese are written without
one, in messages and in replies. The chip is an inline object laid out at
exactly its own width, so its border met the letters there as well.

## Fix

- The text around a chip stays as it was typed.
- A side of a chip that touches text gets a gap of 3.25 px, about a space
  (`src_chipgap.go`). It holds for chips in messages, in replies and in the
  thinking text, and for skill badges. A chip at a line's start or end gets
  none there, so it lines up with the text above and below; next to a
  full-width mark such as "，", which is blank on that side, it gets none
  either.

iOS and Android were not affected: a mention there is bold text with the
typed spaces kept.

## Lessons

- Text the user typed is shown as typed. Trim a copy to test whether it is
  blank, not the text that is drawn.
- Something with a border inside a line needs room of its own. Look at it in
  Chinese, where no space comes to help.
