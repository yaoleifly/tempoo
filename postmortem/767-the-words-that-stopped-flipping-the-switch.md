# 767: The words that stopped flipping the switch

2026-12-28 · found by our own end-to-end test on a Mac · Settings, desktop · in 0.4.3173, fixed in the next version

## What happened

On the personal agent's page, a bot's page and the project list a click on a row's words flipped its switch, as a label's does. After the settings pages were redrawn in one style, only the switch itself did.

## Cause

Those rows had their own drawing (`d6SwitchRow`), in which the text was a button too. The redraw put every switch row into one shared row, which had never had that, and the old one was deleted with its behaviour unnoticed.

Three tests did notice: they clicked the words and nothing flipped. Each was changed to click the switch instead, as if the redraw had only moved things. A fourth test, which runs on a Mac only, was not changed and failed after the release was already on its way.

## Fix

- A click on a settings row's text flips the first switch at its end (`sTakeRowPress`, `settings_kit.go`), on every page. A row without a switch stays plain text, a switch that can't be used now stays as it is, and a link inside the text keeps its own click.
- The three tests click the words again.
- `TestSettingsRowTextFlipsItsSwitch`: the title, the description, the switch, two switches in a row, a switch held back, a row with a button, the row after.

## Lesson

After a redraw, a test whose click no longer does anything is a report about the app until shown otherwise. New words or a new place are reasons to change where a test clicks. "The same click on the same words does nothing now" is not.

Before a drawing function is deleted, read what it answers to, not only what it draws.
