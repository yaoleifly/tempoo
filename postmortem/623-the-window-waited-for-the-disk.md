# 623: the window waited for the disk

2026-12-26 · X: @Ecc1esia_ · desktop

## What happened

"Alma keeps freezing, whenever herdr and Alma work at the same time." The
report named neither a system nor a version. Earlier freezes of that kind
(PM-434, PM-592) were already fixed, so we looked for what could still hold
the window while agents write.

## Cause

A reply names files. To draw such a name as a link, Alma asked the disk
whether the file is there, and it did so on the UI thread, while drawing. A
path that named nothing was asked about again every five seconds.

On a quick disk that is nothing: 30 paths took 0.05 ms. Some places are not
quick:

- `/home/…` on a Mac. macOS mounts home folders there on demand, and each
  question takes about 14 ms, found or not. An agent that works on a Linux
  server, or in a container, writes such paths all the time. A reply with 30
  of them held the window for 0.5–0.6 s, every five seconds.
- A network drive that is asleep or gone. One question there can take
  seconds.

Several chats at work means several such replies on the screen. We measured
the wait, but have no log from the reporter, so we cannot say that it is all
they saw.

## Fix

- `slow_paths.go` answers for the disk. A question goes to another thread, and
  the window waits 4 ms for it at most. A place that took longer is
  remembered as slow, and its paths are then asked about one at a time in the
  background.
- When a file is found late, the links are worked out again and drawn, in one
  go for everything found within 100 ms. Texts that keep their links
  (`hdcReplyLinkedIn`, the file cards, the outputs panel, Markdown paragraphs
  through the new `CodeLinkRev`) compare a counter for that.
- A click waits up to 0.8 s in all, so that a slow disk does not turn into
  "not found".
- A path on another computer (`\\server\share`) is asked about by drawing only
  when one of the chat's own folders is there too.

## Checks

- With a stand-in for the disk: 40 paths at 14 ms each no longer hold a draw,
  and the one file that exists becomes a link afterwards; a drive that never
  answers holds up neither the window nor other drives, and at most two
  threads wait for it.
- With the race detector: the tests of links, file cards and outputs.
- The whole desktop suite, against the tests known to fail on main.
- On Windows: the new tests, those of links, and the server's of pictures.

## Lesson

"Is this file there?" looks free, and is on the disk of the person who wrote
the code. In code that draws, a question to the disk needs the same care as
one to the network: ask elsewhere, go on, draw again.

## Not covered

- The outputs panel still reads the date of a picture or text it shows while
  drawing. Those files were found before, so only a drive that goes away in
  the meantime matters.
- On Linux it was only built, and no real network drive was tried anywhere.
