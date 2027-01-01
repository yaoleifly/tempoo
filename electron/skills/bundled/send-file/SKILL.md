---
name: send-file
description: "Send files, photos, audio, or videos to the current conversation (channel chat or GUI thread). MUST use whenever you need to deliver any file to the user. Covers: sending images, selfies, generated art, documents, music, videos, voice messages, screenshots, or ANY file the user asks to see. Triggers: 'send it to me', 'send it over', 'let me see', 'send me', 'show me', 'send photo', 'send file', sharing any file path. NEVER paste raw file paths in text — ALWAYS use this skill to send files. This is also the ZERO-CONTEXT-COST way to show the user an image: sending displays it in the thread WITHOUT the image entering your context, unlike Read (which costs ~1-2k tokens per image, every turn, forever). Only Read an image when you yourself need to see its content."
allowed-tools:
  - Bash
description-zh: "把文件、照片、音频、视频发到当前对话"
description-ja: "ファイル、写真、音声、動画を今の会話に送る"
---

# Send File Skill

Send files directly to the current conversation. For channel chats, `ALMA_CHAT_ID` is auto-injected; for GUI threads, `ALMA_THREAD_ID` is auto-injected.

## Commands

```bash
# Send a photo/image
alma send photo /path/to/image.jpg "The new home screen, dark mode"

# Force target chat explicitly
alma send photo --chat 12345 /path/to/image.jpg "optional caption"

# Force target GUI thread explicitly
alma send photo --thread <threadId> /path/to/image.jpg "optional caption"

# Send a document/file
alma send file /path/to/document.pdf "Q3 sales by region, with the two outliers explained"

# Send audio/music
alma send audio /path/to/song.mp3 "optional caption"

# Send a video
alma send video /path/to/video.mp4 "optional caption"

# Send a voice message (ogg format)
alma send voice /path/to/voice.ogg

# GUI thread: say something in the user's own Alma voice (a voice capsule)
alma send voice --text "Morning! Your 9:30 moved to 10."

# GUI / Bot thread: send a shareable HTML card (with optional local image assets!)
alma send widget /path/to/card.html "Scene 1 · Sugar Frost" --asset /path/to/screenshot.png --desc "New cookie road texture"
# Update an existing card in place (preserves its share link):
alma send widget /path/to/card-v2.html "Scene 1 · Sugar Frost" --id card_xxxx
```

## Type Aliases

- `photo` / `image` → sends as photo (compressed, inline preview)
- `file` / `document` / `doc` → sends as document (original quality, download)
- `audio` / `music` → sends as audio (with player UI)
- `video` → sends as video (inline player)
- `voice` → sends as voice message
- `widget` → sends an interactive, shareable HTML card inline (GUI / Bot / Herdr threads; supports local images via relative `<img src="./shot.png">` or `--asset` at zero image-context cost)

## Target Resolution

- Preferred explicit flags: `--chat <chatId>` or `--thread <threadId>`
- A chat of a plugin's channel (QQ, …) is one address, `plugin:…/…`, given as `--chat` without `--platform`; `alma send chats` lists the ones the user allowed. Send to one of them only when the user asked for it or the message came from there.
- If no explicit target is provided:
  - use `ALMA_CHAT_ID` when present
  - otherwise use `ALMA_THREAD_ID`

## GUI Thread Delivery

- GUI threads support `photo`/`image` for inline images and `file`/`document`/`doc` for downloadable original files, including spreadsheets and unsupported preview formats.
- `alma send file` creates a file card on the current assistant turn without loading file bytes into the model context. In project handoff windows, the card downloads from the original host to the current computer.
- `voice` works in GUI threads too: it shows as a voice capsule (play button, waveform, duration) on the current reply, or as a message of its own outside a turn. Pass an audio file, or `--text "…"` to have it read out with the user's on-device voice (the words are shown with it).
- `video` works in GUI threads too (.mp4, .m4v, .mov, .webm): the clip plays inline in the reply. Other video formats: convert to .mp4 first, or send the original with `alma send file`.
- `audio` player delivery is only supported for channel chat targets; in a GUI thread use `voice` or `alma send file`.
- A stale/finished turn may return an error; never claim delivery succeeded without the CLI's positive receipt or retry into an unrelated thread.

## Tips

- **Photos** are compressed by Telegram. If quality matters, send as `file` instead.
- **Caption**: say what the file is in one short sentence, in the user's language (what is in it, or what changed since the last one). It shows with the file in the chat. Give one to every document, and to a picture or clip that doesn't speak for itself; don't just repeat the file's name. `--caption "…"` works too.
- `ALMA_CHAT_ID` / `ALMA_THREAD_ID` are set automatically in normal tool execution.
- If you want to send to another destination, pass `--chat` or `--thread` explicitly.
- Always verify the file exists before sending.

## ⚠️ IMPORTANT

When you generate an image, create a file, or produce any output the user should receive as a file:
1. Generate/create the file
2. Use `alma send` to deliver it
3. Mention what you sent in your text reply (but do NOT include the raw file path)

Do NOT just paste file paths in your reply and expect them to be auto-sent. YOU must explicitly send files.
