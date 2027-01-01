# UPSTREAM_TOUCHPOINTS

Tempoo is a thin MIT-licensed fork of [`yetone/alma`](https://github.com/yetone/alma) (macOS desktop focus).
To keep weekly upstream syncs small and predictable, every **modified upstream file** must be listed here.

## Modified upstream files (84 total)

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
| `desktop-native/internal/app/chatview_onboarding.go` | Brand title/subtitle (`Tempoo`), launch key (`tempoo.hasLaunchedBefore`), skip `assets.alma.now` intro media, short-circuit first-launch cinematic & `Space×7` replay |
| `desktop-native/internal/app/c3_onboarding.go` | Skip blocking first-launch macOS Permissions screen (macOS requests JIT; `Settings → Permissions` stays available) |
| `desktop-native/internal/app/chatview_title.go` | Home title bar displays `Tempoo` |
| `desktop-native/internal/app/mainpane.go` | Home hero icon (`tempooHeroIcon`), Monk Universe title/subtitle, server startup label, and focused single-card activation when no provider is configured |
| `desktop-native/internal/app/settings_about.go` | Tempoo MIT-fork About copy, Tempoo issue tracker URL, Monk Universe card, omit official Alma mobile app promo, Discord & Official Support rows |
| `desktop-native/internal/theme/assets.go` | Default `AlmaIcon()` returns embedded `tempoo-icon.png` across sidebar, dialogs, notifications, and hero |
| `desktop-native/internal/i18n/i18n.go` | Apply whole-word `rebrandAlma` in `T()` so localized UI strings display `Tempoo` without editing `shared/locales/*.json` |
| `desktop-native/main.go` | Main window title `Tempoo` |
| `desktop-native/internal/app/nw_window.go` | Secondary window title `Tempoo` |
| `desktop-native/internal/app/ux22_title.go` | Dynamic window title suffix `Tempoo` |
| `desktop-native/internal/app/menus_tray.go` | Tray ID `tempoo` and tooltip `Tempoo` |
| `desktop-native/internal/app/hds_assets/alma-icon.png` | Tempoo Temple Eave T icon for sidebar `Tempoo \| Herdr` toggle & chat rows |
| `desktop-native/internal/app/menus_assets/alma.png` | Tempoo Temple Eave T default dark icon in Settings → General → App Icon |
| `desktop-native/internal/app/menus_assets/alma-alt1.png` | Tempoo Temple Eave T light porcelain icon in Settings → General → App Icon |
| `desktop-native/internal/theme/assets/appicon-default.png` | Tempoo Temple Eave T default dark preview in Settings → General → App Icon |
| `desktop-native/internal/theme/assets/appicon-alt1.png` | Tempoo Temple Eave T light porcelain preview in Settings → General → App Icon |
| `desktop-native/internal/theme/assets/alma-icon.png` | Fallback Tempoo Temple Eave T avatar icon |
| `desktop-native/internal/app/menus_assets/almaTray@2x.png` | Tempoo Temple Eave T tray icon (40×40) |
| `desktop-native/internal/app/menus_assets/almaTrayTemplate@2x.png` | Tempoo Temple Eave T monochrome macOS menu bar template icon (32×32) |
| `desktop-native/internal/app/hds_toggle.go` | Sidebar Tempoo/Herdr segment label `Tempoo` |
| `desktop-native/internal/app/messages_pending.go` | Approval/question prompt speaker label `Tempoo` |
| `desktop-native/internal/app/gwmine_permission.go` | Permission panel title & app tile label `Tempoo` |
| `desktop-native/internal/app/browser_guide.go` | Browser guide overlay title & badge `Tempoo` |
| `desktop-native/internal/app/w3_retro.go` | Retro title band `Tempoo` |
| `desktop-native/internal/app/ux31_approval_notify.go` | Fallback notification title `Tempoo` |
| `desktop-native/internal/app/chatview_christmas.go` | Disable `assets.alma.now` remote Christmas music fetch |

### Monk deep fusion, theme, model picker, status pill & UX subtraction

| File | Why |
| --- | --- |
| `desktop-native/internal/theme/theme.go` | Signature Monk warm neutral default palettes (`#FAF8F4` paper / `#141519` obsidian) with Monk orange (`#EA580C`/`#F97316`) accent |
| `desktop-native/internal/app/gd1_launch_theme.go` | Match initial window launch background hex colors (`#faf8f4`, `#141519`, `#1c1d22`) to Monk palettes |
| `desktop-native/internal/app/settings_providers.go` | Prepend `monk` to `provPredefined`, default active tab to enabled/`monk`, fold inactive non-Monk built-ins under collapsible drawer, add `monk` API key link & icon |
| `desktop-native/internal/app/settings_providers_detail.go` | Description fallback, `openai-chat` + `monk` icon on create, base URL placeholder, live `monkStatusBox` |
| `desktop-native/internal/app/prov_magpie_icon.go` | Return `provMonkIconID` in `provIconFor` for `monk` or `*.monk.party` |
| `desktop-native/internal/app/composer.go` | Render `provMonkIconID` in model chip (Monk orange tint + `Pro` micro-pill on active Monk Pro models) |
| `desktop-native/internal/app/composer_model.go` | Canonical Monk combo ordering, Monthly/Pro billing tier dividers, concise role hints, tier badges, anomaly-only health dot |
| `desktop-native/internal/app/sidebar.go` | Mount compact Monk status/wallet pill (`monkFooterPill`) in shared `sbFooterPad` |
| `desktop-native/internal/app/a1_main.go` | Render inline Monk 401/402/429/503 recovery hints and 1-click actions inside `a1GenErrorBanner` |
| `desktop-native/internal/app/fr_quicksetup.go` | Prepend `monk` chip, mount one-click `monkQuickSetupConnectRow`, detect `sk-monk-` prefix, quiet empty footer row, hide chip wall until non-Monk key input |
| `desktop-native/internal/app/menus_global.go` | Accept `tempoo://` scheme in `menusDeliverLink` and route `tempoo://auth` & `tempoo://skill/install` |
| `desktop-native/internal/app/menus_sys.go` | Accept `tempoo://` scheme in `menusDeepLink` |
| `desktop-native/internal/app/session_link.go` | Accept `tempoo://thread/...` in `sessionLinkParse` alongside `alma://` |
| `desktop-native/internal/app/sidebar_personal.go` | Default `sidebarAlmaCardOn` to `false` when unset (hide Alma mascot orb; opt-in via Settings → Chat) |
| `desktop-native/internal/app/settings.go` | Use `tempooDefaultHiddenFeaturesAny()` as default for `general.hiddenFeatures` |
| `desktop-native/internal/app/features_shown.go` | Fall back to `tempooDefaultHiddenFeatures` when `general.hiddenFeatures` is unset |
| `desktop-native/internal/app/settings_search.go` | Fold `channels`, `mobileRelay`, `whisper` under `More`; lift `providers` under `general`; omit removed About Mobile app search entry |
| `desktop-native/internal/app/settings_skills.go` | Add top `Installed \| Monk Skill Market` segmented tab entry routing to `monk_skills_market.go` |
| `desktop-native/internal/app/sb_foot_computer.go` | Hide single-Mac footer computer switcher until a remote computer is configured or active |
| `desktop-native/internal/app/rc_hostbar_first_test.go` | Verify single-Mac sidebar hides host bar by default |
| `desktop-native/internal/app/settings_general.go` | Fold low-frequency Herdr/tray/analytics switches into Advanced and point help link to `monk.party/help/` |
| `desktop-native/internal/app/palette.go` | Default `chat.showNewChatSuggestions` to `false` for calm home empty state |
| `desktop-native/internal/app/settings_chat.go` | Default `chat.showNewChatSuggestions` to `false` in Settings → Chat defaults |
| `electron/ai-model.ts` | Default `X-Monk-Web-Search: off` and `X-Monk-Agent: tempoo` for `monk.party` custom providers (user headers win) |
| `server-go/internal/turns/rawcustom.go` | Apply `withMonkDefaultHeaders` for `monk.party` custom providers in Go raw-custom turns |
| `server-go/internal/turns/runner.go` | Apply `withMonkDefaultHeaders` for `monk.party` custom providers in Go chat turns |
| `.github/workflows/release.yml` | Replace upstream `yetone/alma-releases` trigger with Tempoo macOS arm64 build & GitHub Release workflow |
| `.github/workflows/deploy-website.yml` | Removed (upstream Alma website deploy workflow unused in Tempoo fork) |
| `.github/workflows/postmortem-check.yml` | Removed (upstream Alma internal postmortem workflow unused in Tempoo fork) |
| `.github/workflows/postmortem-generate.yml` | Removed (upstream Alma internal postmortem workflow unused in Tempoo fork) |

### Phase 1 performance optimizations (first-principles quick wins)

| File | Why |
| --- | --- |
| `server-go/internal/sqlitevec/cosine_fused.go` | Hoist slice bounds check before arm64 cosine inner loop |
| `server-go/internal/memories/sleep.go` | Route `findSimilarPairs` (N ≥ 128) through Apple Accelerate `CosinePairsAbove` + bit-exact `cosineSimilarity` verification |
| `server-go/internal/schema/tables.go` | Add partial covering index `idx_activity_ocr_frames_embedding_created` on `(created_at DESC) WHERE embedding IS NOT NULL` |
| `server-go/internal/schema/testdata/schema.golden` | Update schema golden with `idx_activity_ocr_frames_embedding_created` |
| `server-go/internal/schema/testdata/schema-old.golden` | Update legacy schema golden with `idx_activity_ocr_frames_embedding_created` |
| `server-go/internal/threadshttp/search.go` | Zero-alloc `parseStrictISOMilli` timestamp parser and batched `workspaces` name lookup in `SearchThreads` |
| `server-go/internal/perfbaseline/baseline_bench_test.go` | Add `BenchmarkBaseline_G5b_MemorySleepCosine_2000x384_Accelerate` comparison benchmark |
| `desktop-native/internal/api/delta.go` | Fast path single-delta `Accumulator.Apply` without slice copy/sort |
| `desktop-native/internal/app/events.go` | O(1) tail-element check in `writeLive` before scanning `base.Messages`, and `monkApplyNewChatMonthlyGuard` in `newChat` |
| `desktop-native/internal/app/messages_row.go` | Add zero-escape `msgMetaString` and zero-alloc ISO-8601 fast path in `msgSentAt` |
| `desktop-native/internal/app/recovery_chip.go` | Use `msgMetaString` in `recoveryInjected` to eliminate per-frame heap escapes |
| `desktop-native/internal/app/sidebar_state.go` | Store Stage-A project grouping cache fields (`projBase*`, `projGroupItems`, `projGroupOfThread`) |
| `desktop-native/internal/app/sidebar_project.go` | Incremental `sbProjBuild` reuse across active chat switches (`a.current` changes) |
| `desktop-native/internal/sidecar/fa6_path.go` | Cache login shell `PATH` in `shell-path-cache.json` invalidated by shell binary & rc/profile `(size, mtime)` stamps |

### Phase 2 engine optimizations (Raw JSON passthrough, SQLite pool tuning, zero-closure Markdown, gateway prewarm)

| File | Why |
| --- | --- |
| `server-go/internal/threadshttp/b22.go` | Use `messagesTable.AllRaw` for HTTP `GET /api/threads/:id`, zero-alloc `isStrictISO`, single-pass `lightRows` slot ordering, and fast raw checks for `userParticipation`/`imageLike` |
| `server-go/internal/threadshttp/threadshttp.go` | Support `jsonx.Raw` (and `{}` fast path) in `spreadBase` |
| `server-go/internal/jsonx/jsonx.go` | Pre-size `bytes.Buffer` via `estimateJSONSize` in `jsonx.Marshal` to eliminate repeated buffer doublings on large thread responses |
| `server-go/internal/store/store.go` | Raise idle connection retention (`15s → 2m`) and page cache (`2MB → 8MB`) to avoid cold WASM reconnect spikes and FTS5 page thrashing |
| `server-go/internal/server/ready.go` | Trigger non-blocking `prewarmMonkGateway` after Go early-ready startup |
| `desktop-native/third_party/mygo/ui/markdown/view.go` | Extract `buildBlockOne`/`placeBlockOne` to eliminate 2–3 per-block heap-escaping closures every frame in `blockRange` |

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
- `desktop-native/internal/app/monk_auth.go`
- `desktop-native/internal/app/monk_auth_test.go`
- `desktop-native/internal/app/monk_universe.go`
- `desktop-native/internal/app/monk_universe_test.go`
- `desktop-native/internal/app/monk_theme.go`
- `desktop-native/internal/app/monk_theme_test.go`
- `desktop-native/internal/app/monk_models.go`
- `desktop-native/internal/app/monk_models_test.go`
- `desktop-native/internal/app/monk_status_pill.go`
- `desktop-native/internal/app/monk_status_pill_test.go`
- `desktop-native/internal/app/monk_errors.go`
- `desktop-native/internal/app/monk_errors_test.go`
- `desktop-native/internal/app/monk_skills_market.go`
- `desktop-native/internal/app/monk_skills_market_test.go`
- `desktop-native/internal/app/tempoo_defaults.go`
- `desktop-native/internal/app/tempoo_defaults_test.go`
- `desktop-native/internal/i18n/rebrand.go`
- `desktop-native/internal/i18n/rebrand_test.go`
- `desktop-native/internal/theme/assets/tempoo-icon.png`
- `desktop-native/internal/sidecar/tempoo_isolation_test.go`
- `server-go/internal/turns/monk_headers.go`
- `server-go/internal/turns/monk_headers_test.go`
- `server-go/internal/sqlitevec/accelerate_darwin.go`
- `server-go/internal/sqlitevec/accelerate_other.go`
- `server-go/internal/sqlitevec/batch.go`
- `server-go/internal/sqlitevec/batch_test.go`
- `desktop-native/internal/sidecar/fa6_path_cache_test.go`
- `desktop-native/internal/app/sidebar_project_cache_test.go`
- `server-go/internal/server/monk_prewarm.go`
