# Alma native desktop — feature parity checklist

This is the acceptance list for the mygo rewrite: the native app ships in place
of Electron only when every box is checked. Source of truth for behaviour is the
Electron app (file references point at it). `bd` is not installed in this repo,
so progress is tracked here.

Legend: `[x]` done and verified on mac1 · `[~]` partial · `[ ]` not started.

## 0. Foundation
- [x] Go module, mygo v0.7.4, Go 1.27.3 toolchain (builds on mac1)
- [x] Backend sidecar: attach to a healthy server on ALMA_PORT/23001+, else spawn `alma-server` (sidecar/)
- [x] Alma design tokens light/dark → mygo theme (theme/)
- [x] Thread state ledger, full port of shared/lib/threadStateLedger.ts + its test table (ledger/)
- [x] REST + /ws/threads client, delta accumulator with seq rules (api/, tests)
- [x] Live thread state: WS events → ledger (markLiveWrite / tombstones / reconcileSnapshot with pre-fetch requestedAt / vanish guard / reset-gated turn end) (app/events.go, tests)
- [x] E2E harness: headless alma-server + fake streaming LLM + headless UI (scripts/e2e.sh, 70+ isolated tests)
- [x] Settings socket /ws/settings (settings_updated, labels_updated, plugin_updates_available, plugin_settings_updated reload; theme_preview is in-process natively), providers socket /ws/providers → models + providers list (app/sync_ws.go, TestE2ESync)
- [x] Text wraps at Unicode line breaks as Chrome does (incl. after a word-initial hyphen), patched into mygo's Core Text engine
- [x] i18n EN/ZH/ZH-TW/JA/RU/KO/VI/TR from shared/locales/*.json (i18n/, language switch live from Settings → General)
- [x] Packaging: `cmd/almapack` + `scripts/package.sh` — .app/.zip (mac), zip (win), deb/tar.gz/zip (linux) with bundled alma-server + node + native modules + whisper.node; codesign/notarize hooks (env-driven); native updater `internal/nupdate` on a separate `native-*.yml` channel; `--self-test` passes on all three OSes (see PACKAGING.md) — real Developer ID signing untested

## Server patches (on main since 57fd8091, 2026-11-08)
`server-patches/*.patch` add the server side the native app needs where Electron used main-process IPC. All eleven are in origin/main's `electron/` now (almapack skips each as "already in the repo"); the files stay for building from an older tree. The native side still capability-checks and falls back on a server without them.
- `iab-native-host.patch` — `alma iab` CLI → native web views host bridge
- `plugins-channel.patch` — plugin UI requests / execute-command channel
- `tool-cookies.patch` — tool cookie jar sync + export/import/clear
- `oauth-signin.patch` — MCP remote OAuth, Copilot accounts, Claude subscription tokens
- `notify-events.patch` — generation_completed notificationOverview/channelMapped, inbox_mail_batch per ingest batch
- `c3-will-quit.patch` — POST /api/hooks/app-will-quit runs the `app.willQuit` plugin hooks (3s bound) before the native app quits

## 1. Windows and chrome
- [x] Main window: hidden title bar, traffic lights, state restore
- [x] Windows/Linux custom window controls (+ Win98/XP/Longhorn variants; hidden under tiling WMs) — eye-checked
- [x] Settings window: nav, search filter, tab#anchor deep links, dirty tracking + Save/Cancel, Cmd+, — pixel-diffed vs Electron (≈1.7%, AA only); unsaved-close confirm done (native message box)
- [x] Quick Chat floating window (hide-on-blur, click-through, expand to main) — 1.5–3.3%
- [x] Share Conversation window (pick messages, header/timestamp, PNG save/copy) — eye-checked
- [x] Prompt Apps manager/editor/history + runner windows (per-app size)
- [x] Gallery window; Lightbox window (zoom, arrows, copy/save, annotate → chat) — eye-checked
- [x] Live Coding window (native editor; Strudel engine+visualizer in a loopback web view) — eye-checked
- [x] Notifications panel (stacked toasts, actions, chime, TTS) — fed from generation_completed / inbox_item_new
- [x] Project handoff: handoff_*.go remembers the host; its chat opens natively in the main window (rc_open.go), client-only included
- [x] Permission overlay (drag icon into System Settings; macOS only as in Electron)
- [x] More-menu popover (0.6–1.1% light/dark incl. in/out frames)
- [x] Minesweeper (game, help, scores, record) for Win98 theme — chord is double-click
- [~] Web fetch / web search debug windows (Open Browser → gwOpenWebFetchBrowser); sign-in windows; cookie sync on close + Export/Import/Clear done natively (br_cookies.go) — needs server-patches/tool-cookies.patch
- [~] Plugin input box / quick pick / confirm / status bar / execute command wired via plugin channel (br_pl.go) — needs server-patches/plugins-channel.patch
- [x] Win98 drag trail (gwmine_trail.go; overlay z-order gap in ALIGNMENT-BACKLOG); appshot fly-to-composer overlay (played by the Appshots capture, as_service.go)
- [x] PiP stack (browser, computer use) — written, untested headless
- [x] Routes: home, chat, date/:rangeId (threads, indexing, records, reminders, runs, calendar), back/forward history with tooltips (Cmd+[ / ], mouse 3/4); team page (chatview_team.go)
- [~] Home page: hero, configure-provider CTA done; home agent browsers via IAB host bridge (br_iab.go) — needs server-patches/iab-native-host.patch
- [x] Updater dialog (1.2–2.04%), layout reset, Christmas effects (stocking ≈5%), Space×7 onboarding replay (0–1.04%), toasts; analytics: no PostHog in native (intentional)
- [x] Tray menu (show, Quick Chat, activity recorder submenu, settings, quit) / login item / hide Dock / custom app icon; close to tray + start minimized are no-ops in Electron too
- [x] Single instance (link hand-off), suspend/resume, window tiling + move to display (Electron's arithmetic)

## 2. Sidebar
- [x] Simple mode chronological list (day groups, search filter, generating spinner, unread dot, favorite star) (0.2–1.9% light/dark incl. hover/armed/rename/select/menu)
- [x] Mode switcher (Simple / Project / GTD) in the More menu
- [x] Toggle (Cmd/Ctrl+B) with collapse/expand motion (frames 0.1–0.7%), resize 200–500, persisted width
- [x] New Chat; a sidebar thread row (Sidebar/GTD/Project/pinned), a message's reference chip or a project's "+" dragged onto a chat's edge → split pane (w8_dnd.go); a row or chip dropped on the composer or the new-chat page → @ mention; project headers reorder by drag (ui.projectSidebarOrder); a folder dropped on the project list adds a project; split-pair line + ungroup
- [x] Context menu: rename, copy ID, favorite, delete, share with team, pin, select mode, GTD status/labels, have Alma read it (1.3–1.9%)
- [x] Inline rename (double-click / F2), two-step delete + confirm, selection mode batch delete
- [x] Pinned section (sidebar pin slots 1–3); collapse state per session (Electron: localStorage)
- [x] Unread dot, generating spinner, merged-PR indicator, split-pair line + ungroup, thread_focus reveal done, waiting badge (msg_hooks_wire sbWaitingCounts)
- [x] Pin/project count badges, update badge, snow accumulation done, compact plugin badge, conversation-time hover info
- [x] Show/hide external chats; Ctrl+Tab / Ctrl+Shift+Tab
- [x] Project mode: grouping, uncategorized, recent/all reveal, header + row menus, indicators (1.2–1.8%); project card dialog (pj_projectcard.go)
- [x] GTD mode: favorites/status/labels, label CRUD, batch actions, show more, sticky headers, label highlight ring (0.1–1.9%)
- [x] Row enter/exit + batch-delete motion, list bottom fade, sticky project header, compact plugin badge, date-fns-exact localized relative times (sidebar_sbmo.go, TestE2ESbMotion*)

## 3. Chat view
- [x] Virtualized message list, follow-bottom, scroll-to-bottom
- [x] Split panes (left/right/bottom, nested, ungroup, migration of old split keys; chat area ≤1.33%, dark nested 2.7% from sidebar rows)
- [x] Title bar: title strip, scroll shadow, back/forward, collapsed layout + motion, meta (incognito, count, workspace), Outputs & Sources popover (src_resources.go) (0.9–1.8%)
- [x] Context gauge (usage, compact now, threshold); popover raster delta in backlog
- [x] Conversation timeline markers (0.5%); turn multi-select → snippet/bundle (pol_timeline.go)
- [x] Compaction divider (≈2.3%); debug panel (toggle 0.07–0.31%, panel 3.6–8.8% behind translucency); day dividers, error boundary
- [x] Todo / plan-weave / goal-loop indicators (0.7–1.95%); focus activity card (bp_focus.go)
- [x] Agent crew panel, harness timeline (≤1.43% within ±1px; motion frames 7–13% from list behind)
- [x] Project suggestion banner (+ dialog), recipe ready banner, follow-up suggestions
- [x] Edit user message and resend (from the real composer)
- [x] Selection reference toolbar (mention, reference, translate, quick actions); create snippet / bundle dialogs
- [x] Tool model reminder (overlays.go toolModelReminder)
- Message actions:
  - [x] Copy, regenerate, version prev/next, delete plain copy, read aloud, branch done
  - [x] Usage popover (tokens, cache, TTFT, TPS, cost, end reason), memory indicators
  - [x] Rollback, view trace, inline translate; artifact indicator opens the artifact panel (ap_panel.go)
- Rendering:
  - [x] Markdown in Electron prose styling (headings, inline code, tables + copy/CSV toolbar) (1.0–1.2%); word fade (unshot) + KaTeX-font math done
  - [x] Code blocks with copy + highlighting (mainpane.go codeBlock)
  - [x] Reasoning + activity rail (collapse/expand motion, row hover, grouped timeline, avatars, phases) (1.1–1.2%)
    - [x] Mermaid (flowchart, sequence, state, class, ER, xychart + Expand/Annotate → artifact panel; drawn at the app's 16px→13 DIP scale like everything else), infographic, Strudel (inline play/stop + highlights)
  - [x] Images (context menu, Lightbox window, save, annotate), image edit card, picked elements card
    - [x] Favicons + short link labels; [n] citation chips + popovers; "Used N sources" (replies + WebSearch tool); ReferenceChip/AlmaLink + hover card; reference open scrolls/opens files (src_*.go, TestE2ESrc)
    - [x] Attempt-completion, skill extraction card, system reminder; twemoji (bundled jdecked 17.0.3, message text included, credited in THIRD_PARTY_NOTICES.md)
    - [x] Token usage display: nothing in Electron reads chat.showTokenUsage; streaming sound effects (pol_synth.go, cached WAVs)

## 4. Composer
- [x] Prompt input: auto-resize, Enter sends (configurable), Shift+Enter newline (0.4–1.5%)
- [x] Atomic skill/reference token chips (tk_chips.go, mygo TextBoxes)
- [x] Model menu (favorites, by provider, search)
- [x] Capabilities (tools / skills), MCP selector, reasoning effort + Fast, image aspect, incognito
- [x] Workspace selector (projects, directory, temp, worktree, artifacts, remote folder picker — tk_remote.go)
- [x] Goal loop action
- [x] Speech input (Whisper): mygo audio capture (AudioQueue/WASAPI/Pulse+ALSA), level wave, transcribe via Node helper running @fugood/whisper.node (TestE2ESpeech*) — real mic + real whisper not yet run end-to-end
- [x] Attachments: button, drag-drop, paste (compressed images)
- [~] Slash picker, @ reference picker (≈2.3–2.5% dark); ACP slash commands (tk_slash.go); plugin commands run via /api/plugins/execute-command (needs server-patches/plugins-channel.patch); workspace file picker N/A (unused in Electron)
- [x] Queue while generating: steer, send now, reorder, edit, remove (≈2.4%)
- [x] Stop generation
- [x] Scratch references tray; file quote popup + composer quote card + submit format (tk_quote.go); sent quotes render as UserMessageQuote in the bubble (msg_quote.go)

## 5. Tools and approvals
- [x] Tool rows (bash, edit, read, MCP) with expanded detail (1.1–1.6%; bash/read list offset in backlog)
- [x] Task/subagent block, live PTC, tool images (rail only), TaskOutput merge, resume as new run, task-status polling (tk_task.go, TestE2ETkTask)
- [x] Pending approval cards, approval modal, ask-user-question card (ask states >2% from 1-DIP composer offset)
- [-] Tool runs panel — removed 2026-11-30: it repeated the chat's own tool rows as raw JSON cards

## 6. Settings tabs
- [x] General (all 11 cards, tool/vision model picker with search, keyboard and test; ≈1.7% diff vs Electron). Stubs: tray visibility, login item, app icon (mygo has no API yet; applied on launch)
- [x] Providers (all provider types and per-type flows; 1.1–2.0% at rest + dialogs). Copilot device flow + Claude Subscription PKCE sign-in done natively (br_oa_providers.go, TestE2EBrOa*) — needs server-patches/oauth-signin.patch; account avatars use an icon
- [x] Agents (crew overview, roster, detail editor, model/effort pickers) · Channels (Telegram, Discord, Feishu, WeChat, Email, bindings) (0.7–2.6% full-window; popovers ≤1.9%). Stubs: textarea resize grips, favourite star in agent model popover
- [x] Image generation · RTK savings · Prompts · Memory (+ sleep) · Activity Recorder (0.7–1.8% at rest; dialogs ≤2%). Stubs: sleep time is a text field (no native time input); memory AlertDialogs unverified (sandbox cannot create memories)
- [x] Projects (workspaces, rename, remote SSH, pins) · Chat (1.0–2.1% at rest). Stubs: backdrop-blur on workspace popovers (3.2–3.6%)
- [x] Computer Use · Appshots · MCP (marketplace, add, install, edit, OAuth, resources) · Skills · Plugins · Hooks (1.2–2.4% at rest; MCP dialogs 0.7–2.5%). MCP remote OAuth native (br_oa_mcp.go, needs server-patches/oauth-signin.patch). Appshots page wired to the daemon (as_settings.go: prewarm spinner, optimistic hotkey, AX error + System Settings link, Capture now). Stubs: skills delete, appshots select dialogs not pixel-checked
- [x] Whisper · TTS · People · Web search · Chrome relay · Remote Access · Team (2.1–3.0% full-window, content ≤1.8%). Stubs: remote handoff (Electron IPC only); team member-mode layout unverified (needs a second host)
- [x] UI · Themes (custom theme editor, NvChad import, JSON export) · Network · Keybindings · Secrets (1.4–1.8%). base46 themes recolor chat code blocks (w2_mdtheme.go)
- [x] Data (backup, sync, export/import, Rearview/Crystal/Thread Brief cards) · Permissions · Usage · About (1.1–2.2% with the reference's seeded message; ref4 s-30 is an Electron error page). Stubs: permissions drag overlay; data errors use native message boxes. Settings-window toasts show in Settings (n4_swtoast.go)

## 7. Projects
- [x] Project card dialog + consult pane, identity pickers, suggestion dialog, worktrees, remote SSH, pins — eye-checked

## 8. Artifacts panel
- [x] Tabs: Files, Changes, Commit, Terminal, Browser, Tools, Mentions; dock pin/rail; focus mode (bp_focus.go); legacy panel width from the artifact panel (artPanelW → apPanelW). Diffs + rail backdrop blur in backlog
- [x] File explorer + preview/edit (code, images, markdown, diffs, xlsx, zip, pptx, PDF, docx, video, audio), live file watch, Add as reference (ap_preview*.go, TestE2EApFiles)
- [x] Artifact panel: code/svg/mermaid/html/react/script renderers, tabs, slide-in, resizable width, fullscreen, copy/download; chat mermaid Expand opens it (ap_panel.go, TestE2EApPanel)
- [x] Git (branches, stage, diff, AI commit, history, PRs) — e2e green
- [x] Terminals over /ws/terminal/:id (VT emulator, input, resize, shell picker); terminal counts as a text target so modifier-less keybindings (Enter) reach the pty

## 9. Browser panel
- [~] Tabs, address bar, nav, dev server, inspect element, focus mode, cookie import (macOS), environments, PiP, fix with AI done; `alma iab` drives native web views via host bridge (br_iab.go, TestE2EBrIabHost) — needs server-patches/iab-native-host.patch
- [ ] Still missing (a3 audit, see ALIGNMENT-BACKLOG.md "Feature parity a3"): relaunch tab restore, phone tab mirror, in-page (pushState/#hash) navigation events, downloads, background tabs from Cmd/Ctrl-click popups; PiP follows the window/workspace label/expand-to-thread. Done in a3: middle-click close, "+" in the default environment, New environment from a tab's menu moves that tab, agent tab reveals the Browser.

## 10. Generative UI
- [x] Widget renderer (sandboxed web view), pie/bar charts — diffed; widget page unverified headless

## 11. Window capture
- [x] Capture, styling, redaction, pan/zoom/undo/redo, copy/save/reveal — eye-checked

## 12. Command palette and shortcuts
- [x] Palette: quick actions, toggles, settings deep links, thread search, recent queries, project files (0.2–1.3% light/dark incl. zoom-in frames)
- [x] Configurable keybindings (modifier-less bindings skipped in text inputs)
- [x] Global: Quick Chat + prompt-app shortcuts and windows, tiling done; Appshots: double tap via the AlmaComputerUse daemon's CGEventTap (internal/asdaemon), shutter, capture, fly, badged chip, hidden <appshot> context at submit (as_*.go; e2e_as_test.go); macOS only, Windows/Linux report unsupported
- [x] App menu (matches electron/main.ts), text context menu with Open/Copy Link (mygo LinkMenu), tray menu, more menu, alma:// deep links

## 13. Onboarding, i18n, misc
- [x] Cinematic onboarding, permissions screen (darwin) — eye-checked
- [x] References dialogs, scratch, time clues, snippets/bundles, project card + consult — eye-checked; reference open scrolls to the message (pjOpenReference → srcJumpTo) and opens files in the dock (srcOpenFile)
- [x] Team page (0.35–1.54%); Crystal dock/dialog, Prompt Apps, remote handoff (handoff_*.go)
- [x] Support dialog (in Settings → About)
- [x] PostHog analytics (gb1_posthog.go, gb1_analytics.go; TestGb1*, TestE2EGb1PostHog/OptOut): origin's events ($pageview, $opt_in, thread_created, message_sent, generation_completed, quick_chat_opened, memory_*, provider_builtin_activated/custom_added, prompt_app_*, vanish guard, loading watchdog) to {host}/batch/; key/host via almapack ldflags from VITE_PUBLIC_POSTHOG_*; no key → no client; Electron's distinct_id/session carried over from its localStorage. Not 1:1: generation_completed is counted once (origin: once per open renderer window); mount events lost to origin's init race are sent; `$lib`=alma-native, no `$browser`/`$os_version`; `$current_url` is the route (origin: file:// URL off pageviews; settings events use /settings); `$opt_in` once per launch (origin: per window); quick chat's thread_created has_model=true; no pageviews for the more-menu/permission-overlay windows; the loading watchdog's refetch runs without a key too.
