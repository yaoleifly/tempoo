# 624: the big card stood idle

2026-12-26 · X: @ClanceyPang · desktop, voice input on Windows

## What happened

On a Windows computer with a graphics card and graphics in the processor,
local Whisper ran on the latter. The reporter found the way out themselves: an
environment variable, `GGML_VK_VISIBLE_DEVICES`, that hides the wrong one.

## Cause

`whisper.node` 1.1.3 always asks its engine for device 0
(`cparams.gpu_device = 0`) and has no option for another. The Vulkan engine
numbers the cards as the system reports them, and on many computers with two
the processor's own comes first. Alma took what it was given and only logged
`useGpu=true`, which was true of either.

## Fix

- `speech_whisper_card.go`: before the helper starts for the first time, the
  engine is asked for its table of cards. Each line says whether the card
  shares the computer's memory. When the first one does and another has its
  own, the helper starts with only that one in sight.
- The table's numbers are not the variable's: the engine leaves out software
  renderers and doubled drivers, and the variable counts them. So Alma tries a
  number and looks at which card it gets.
- A choice the user made with the variable stands.
- If the model doesn't load on the chosen card, or the helper dies there, the
  engine's own choice is next, and then the processor.

Two things we saw while measuring:

- The first run on a card prepares its programs: 2.2 s for the large model
  where the next one took 0.9 s, and 6 s the very first time. A second of
  silence now does that while the user is speaking.
- Flash attention gives the same text in less time: 0.49 s instead of 0.68 s
  with the large model on Windows, 1.36 s instead of 1.65 s on a Mac.

## Checks

- On Windows with the real engine and two models, before and after.
- With a stand-in for the engine: the second card, a renderer the table leaves
  out, a first card that is right already, two cards without their own memory,
  the user's own choice, and a chosen card that can't load the model.

## Lesson

"On the GPU" is not an answer when there are two. A log line that names the
device would have shown this on the first look.

## Not covered

- We have no computer with two cards. That the engine gives the right one when
  asked is tested with the stand-in only.
- Linux uses the engine without Vulkan, as before.
