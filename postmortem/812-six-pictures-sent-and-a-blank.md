# 812: Six pictures sent, and a blank where they should be

2026-12-31 · found from a screenshot · herdr chat, desktop

## What happened

An agent sent six pictures with `alma send file` and said so. The chat showed
none of them. Between the step row and the reply there was only a gap, about
60 pt taller than any other.

## Cause

The pictures were in a folder under the home folder that is a link to an
external drive.

- The desktop asked for a sent picture at `/api/herdr/file`, the route for any
  picture a chat names. That route follows links and serves only what is under
  the home folder or a temporary one, so it answered 403, "not a place agents
  keep images".
- `/api/herdr/sent` serves exactly the files a pane's transcript says were
  sent, wherever they are. The phones use it for pictures, and the desktop
  for widgets, videos and files on other computers. The desktop's pictures did
  not.
- A picture that could not be read drew nothing, but its row stayed: six empty
  rows with their gaps and caption margins are 62 pt.

Nothing said a picture had failed, so it looked like a spacing fault.

## Fix

- A sent picture the first route refuses is asked for at `/api/herdr/sent`
  (`hdcSentImage`). The server's rule is unchanged.
- A picture neither route can give (deleted since) is a file card with its name
  and caption.
- The column of a reply's file cards is not made when every file in it already
  shows with the call that sent it.

## Checks

- `TestE2EHdcSentPicturesOnADrive`: the first route refuses, two pictures show
  and a deleted one is a card, with the usual gap before the reply. It fails on
  the code from before.

## Lessons

- What an agent sent has one route. A new place that shows sent files uses
  `hdcSentURL`, or falls back to it.
- A row that can turn out empty decides so before it is laid out, or draws what
  went wrong. An empty child still takes its gaps.
- Test pictures live in a temporary folder, which every route serves. A test
  about a file's place needs the server's refusal in it.
