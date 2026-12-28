# AGENTS.md

Read `CLAUDE.md`: it is the rulebook for every agent in this repository,
not only Claude Code. The rule agents break most:

## Every UI is MyGo (`desktop-native/`); the React/Electron UI is gone

- The Alma desktop app users run (0.4.491 and later) is the native app in
  `desktop-native/` (Go + MyGo). Every desktop UI change goes there.
- The browser Web UI of `alma-server` is the same native app built for
  browsers (`desktop-native/main_js.go`, GOOS=js GOARCH=wasm): `pnpm
  build:web` builds it into `desktop-native/build/web`, and every package
  stages it as `resources/web` (`cmd/almapack/web.go`).
- The React renderer (`src/`, `web/`, `connected.html`) is removed. Don't
  add a web/React UI back: a new UI surface is MyGo. Contracts the backend
  and the clients share live in `shared/`.
- `electron/` is the backend (`alma-server`). Its Electron shell
  (`main.ts`, `preload.ts`, windows, IPC) is retired: don't fix or extend it.

## Translations

Before you add or change a string the user sees, read
[docs/translating.md](docs/translating.md): where the strings of each app
live, what checks them, and the Korean glossary.

## Credit who reported it

A fix or feature that came from someone's report names them, so the
contributors wall (alma.now/docs/contributors) credits them on the next
regeneration (`node scripts/contributors/cli.mjs`):

- Put `(Discord: name)`, `(X: @handle)` or `(GitHub: alma-releases#N)` at the
  end of the subject, or a body line `Reported by <name> on <platform>.`
  Several reporters: `(Discord: Kano, tangcuyu)`.
- A patch someone sent: `Co-authored-by: Name <their public GitHub noreply address>`.
- Names only, as they appear publicly. Never an email of a reporter.
- A credit left out of an old commit goes in
  `scripts/contributors/contributors-credits.txt` as `<sha> <name> on <platform>`.
