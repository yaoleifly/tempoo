# 575: a squad's names had one alphabet, and its reports read like code

2026-12-26 · X: @KoKoQwQ46 · Legion on desktop, iOS and Android, lead reports

## What happened

- A Legion member could not have a Chinese name: the server refused it. The
  desktop page had no field to rename one at all.
- Making a second squad was only possible from the menu behind the first
  squad's name, and was hard to find.
- In the commander's chat, each report from a member and each message from
  the battle panel showed as a block of raw tags, session ids and commands.
- There was no page that said what Legion and the boards are.

## Cause

- The callsign rule was `^[a-z][a-z0-9-]{0,23}$`. It was written for a command
  line argument and became the rule for a person's own words.
- Reports are written for the commander, a model. They go into the chat as a
  user message, and every client drew them as something the user had typed.
- The agent-facing docs (`docs/legion.md`) were taken for the user's docs.

## Fix

- A callsign starts with a letter of any script, followed by letters, marks,
  digits or hyphens, 24 characters at most, in both servers. The barracks has
  a name field.
- A **+** beside the squad's name opens the page for a new one.
- A report is a small pill, "Bolt: the export button · Done", and opens to
  the report as Markdown. The raw text is unchanged for the model, and copy,
  search, the turn rail and rewind use the short form. Desktop
  `relay_note.go`, iOS `RelayNote.swift`, Android `RelayNote.kt`.
- In the battle panel, a member still waiting for its round has a card as
  tall as the others.
- A docs page with pictures, in English and Chinese.

## Lesson

- A name is the user's text. Check it for what would break something (length,
  spaces, control characters), not for the alphabet.
- A message written for a model needs its own look before it goes into a chat
  that people read.
- Copy a fixture from the code that writes the text. The first parser here was
  tested with a sentence made up for the test, and would have missed the
  server's real pull request line.

## Not covered

- The **+** is on desktop only: squads are built there.
- Not run on native Windows or Linux.
