# 584: a model picked by hand had no visible way back

2026-12-26 · X: @0x0000001b · Desktop settings: tool, skill, memory and live translation models

## What happened

Someone set the Tool Model and the Skill Model by hand, then wanted Alma's own
choice again and found no way to get it. Every other setting shows a small ↺
beside its title once it differs from the default. These rows showed nothing.

There was a way: the first line of the model list, "× Use Default Tool Model".
With an × in front it read as "remove", and on the Tool Model's own row its
words made no sense: that row *is* the default tool model.

## Cause

- `settingDefault(path)` knows the defaults that are written in a table. A
  model's default is "nothing set", so the rows had no entry there, and a row
  without an entry gets no ↺. Nothing failed; the button was only absent.
- One list serves four rows. Its first line was worded for the rows that fall
  back to the tool model and reused for the tool model itself.

## Fix

- `modelReset(path)` gives the ↺ to the Tool Model, Skill Model, Memory Tool
  Model and Live translation model rows while something is set there. It clears
  the setting, exactly as the list's first line does (`clearModel`).
- Clearing the Tool Model also forgets the server's last answer when it named
  the cleared model. Before, the row could show it on as "(Auto)" until the
  settings came back.
- The list's first line carries the ↺ glyph, and on the Tool Model's own list
  it says "Pick automatically".
- The Vision Model keeps its switch, which is already its way back.

## Lesson

A default that is "nothing" is still a default. When a row can be changed, look
at how a person undoes it, and don't take the missing button for a missing
default.

## Not covered

The phones already offer this in their own model pages and are unchanged.
