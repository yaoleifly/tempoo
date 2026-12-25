# UPSTREAM_TOUCHPOINTS

Tempoo is a thin MIT-licensed fork of [`yetone/alma`](https://github.com/yetone/alma) (macOS desktop focus).
To keep weekly upstream syncs small and predictable, every **modified upstream file** must be listed here.

## Modified upstream files (20 total)

### Coexistence isolation (Tempoo vs official Alma)

| File | Why |
| --- | --- |
| `desktop-native/cmd/almapack/stage.go` | Default app name (`Tempoo`), slug (`tempoo`), bundle id (`party.monk.tempoo`), URL scheme (`tempoo`), custom `monk/icon.png` |
| `desktop-native/cmd/almapack/main.go` | Default update feed URL points to Tempoo releases instead of `updates.alma.now`, and macOS bundle/executable paths follow `TEMPOO_APP_NAME` |
| `desktop-native/cmd/almapack/dmg.go` | Use `TEMPOO_APP_NAME` (default `Tempoo`) for DMG volume name |
| `desktop-native/mygo.json` | Dev metadata: `name`, `identifier`, macOS usage descriptions (microphone, calendars, local network) |
| `desktop-native/internal/sidecar/sidecar.go` | Default port `23101` and macOS default `DataDir()` (`~/Library/Application Support/Tempoo`) |
| `desktop-native/internal/sidecar/fa6_cli.go` | Write `~/.local/bin/tempoo` instead of overwriting `~/.local/bin/alma` |
| `desktop-native/internal/sidecar/fa6_cli_test.go` | Match POSIX wrapper basename `tempoo` |
| `desktop-native/internal/app/z1_electron_migrate.go` | Skip importing official Electron Alma state unless `TEMPOO_ALLOW_ELECTRON_IMPORT=1` |
| `desktop-native/internal/app/chatview_onboarding.go` | Brand title/subtitle (`Tempoo`), launch key (`tempoo.hasLaunchedBefore`), skip `assets.alma.now` intro media |
| `desktop-native/internal/app/chatview_title.go` | Home title bar displays `Tempoo` |
| `desktop-native/internal/app/mainpane.go` | Home hero icon (`tempooHeroIcon`), Monk Universe title/subtitle, and server startup label |
| `desktop-native/internal/app/settings_about.go` | Tempoo MIT-fork About copy, Tempoo issue tracker URL, and Monk Universe ecosystem card |

### Monk default preset & `sk-monk-*` quick setup

| File | Why |
| --- | --- |
| `desktop-native/internal/app/settings_providers.go` | Prepend `monk` to `provPredefined`, add `monk` to `provAPIKeyLinks`, render `provMonkIcon` |
| `desktop-native/internal/app/settings_providers_detail.go` | Description fallback, `openai-chat` + `monk` icon on create, base URL placeholder |
| `desktop-native/internal/app/prov_magpie_icon.go` | Return `provMonkIconID` in `provIconFor` for `monk` or `*.monk.party` |
| `desktop-native/internal/app/composer.go` | Render `provMonkIconID` at full foreground in model chip |
| `desktop-native/internal/app/fr_quicksetup.go` | Prepend `monk` chip, detect `sk-monk-` prefix, exact-match rank `monk` first |
| `electron/ai-model.ts` | Default `X-Monk-Web-Search: off` and `X-Monk-Agent: tempoo` for `monk.party` custom providers (user headers win) |
| `server-go/internal/turns/rawcustom.go` | Apply `withMonkDefaultHeaders` for `monk.party` custom providers in Go raw-custom turns |
| `server-go/internal/turns/runner.go` | Apply `withMonkDefaultHeaders` for `monk.party` custom providers in Go chat turns |

## Tempoo-only files (zero upstream conflict surface)

- `.upstream-ref`
- `UPSTREAM_TOUCHPOINTS.md`
- `MONK_NOTICE.md`
- `monk/brand.json`
- `monk/icon.svg`
- `monk/icon.png`
- `monk/scripts/verify-touchpoints.sh`
- `monk/scripts/build-macos.sh`
- `.github/workflows/sync-upstream.yml`
- `desktop-native/internal/app/prov_monk_icon.go`
- `desktop-native/internal/app/prov_monk_icon_test.go`
- `desktop-native/internal/app/monk_universe.go`
- `desktop-native/internal/app/monk_universe_test.go`
- `desktop-native/internal/app/tempoo_icon.png`
- `desktop-native/internal/sidecar/tempoo_isolation_test.go`
- `server-go/internal/turns/monk_headers.go`
- `server-go/internal/turns/monk_headers_test.go`
