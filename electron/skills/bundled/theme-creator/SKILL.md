---
name: theme-creator
description: Guide users step-by-step to design, create, live-apply, and refine custom Alma color themes (UI base30 colors, syntax and terminal base16 colors, optional inline code colors and desktop styles) from natural language. Use when the user wants to create, customize, adjust, or switch a custom Alma theme.
allowed-tools:
  - Bash
  - Read
description-zh: "用自然语言一步步引导设计、创建、实时应用与微调自定义 Alma 配色主题（界面 base30、语法与终端 base16 及桌面外观风格）"
description-ja: "自然言語からカスタム Alma カラーテーマ（UI の base30・シンタックス/端末の base16・デスクトップスタイル）を対話的に設計・作成・即時適用・微調整する"
---

# Alma Theme Creator

Guide the user from a natural-language mood, palette, or reference theme to a polished, readable custom Alma color theme that is saved, applied live without restarting Alma, and easy to iterate on.

## 1. Guided Discovery (Keep It Short)

If the user's request is still open-ended, ask **2–4 concise questions** (skip anything they already answered):
1. **Mode:** Dark theme, Light theme, or a matching Dark + Light pair?
2. **Vibe / inspiration:** Aesthetic, mood, or reference palette (e.g., warm paper, midnight ocean, matcha forest, monochrome minimalist, or a twist on an existing theme like `tokyonight`, `nord`, `catppuccin`, `rosepine-dawn`, `paper`)?
3. **Accent & contrast:** High-contrast crisp or soft/muted, and any favorite accent color (blue, sage, amber, rose, neutral)?
4. **Optional desktop style:** Standard rounded UI (default), square corners, custom UI font, or retro window chrome (`win98`, `winxp`, `longhorn`, `longhorn-dark`, `qq2006`)?

If the user already gave a clear direction, skip unnecessary back-and-forth: summarize your short palette plan (display name, mode, 4–5 key hex colors), create and apply it live, then offer targeted follow-up tweaks.

## 2. Inspect Existing Themes & Active Settings First

Always inspect the running Alma server before creating a theme so you avoid duplicate `name` slugs, know the user's active appearance mode, and can reference existing themes:

```bash
BASE="http://127.0.0.1:${ALMA_PORT:-23001}"

# 1. Existing custom themes (JSON array; `name` must be unique)
curl -fsS "$BASE/api/custom-themes"

# 2. Built-in base46 theme catalog ({"themes": [{"id","name","type"}, ...]})
curl -fsS "$BASE/api/themes"

# 3. Current appearance mode (general.theme) and active color scheme (themeConfig)
curl -fsS "$BASE/api/settings" | python3 -c '
import json, sys
s = json.load(sys.stdin)
print(json.dumps({
    "general.theme": (s.get("general") or {}).get("theme"),
    "themeConfig": s.get("themeConfig"),
}, indent=2))
'
```

- `general.theme` is `"light" | "soft-dark" | "dark" | "system"`.
- If the user asks to match or remix a plugin theme, you can also inspect `GET "$BASE/api/plugin-themes"`.

## 3. Authoritative Alma Custom Theme Schema

Alma custom themes use the **NvChad Base46** structure (`base30` for UI surfaces/accents + `base16` for code syntax highlighting and terminal ANSI colors) stored via `/api/custom-themes`.

### Record Fields (`POST /api/custom-themes` & `PUT /api/custom-themes/:id`)
- `name` (**required**, unique string): lowercase kebab-case internal slug (`^[a-z0-9-]+$`, e.g. `"kyoto-matcha-dark"`). Selection in settings references `"custom:<name>"` (NOT `id` or `displayName`).
- `displayName` (**required**, string): human-readable name shown in `Settings → Color scheme` (e.g. `"Kyoto Matcha Dark"`).
- `type` (**required**, `"dark"` | `"light"`): controls how Alma maps `base30` tokens to UI surfaces and which mode grid displays the theme.
- `base30` (**required**, object): all 30 standard UI color tokens (+ 4 optional tokens: chat bubble and inline code).
- `base16` (**required**, object): all 16 syntax & terminal tokens (`base00`–`base0F`).
- `basedOn` (optional, string): built-in theme ID this theme was inspired by or cloned from (e.g. `"everforest"`, `"paper"`).

### Strict Color Format Rule
- **ALWAYS use 6-digit `#rrggbb` hex strings** (e.g. `"#1e222a"`) for every standard `base30` and `base16` key.
- **NEVER** use `hsl(...)`, `rgb(...)`, `oklch(...)`, CSS color names, 3-digit `#rgb`, or 8-digit `#rrggbbaa` for standard keys. Alma's native renderer derives translucent variants by appending alpha hex directly (`white + "99"`, `white + "20"`, `blue + "40"`) and parses `base16` strictly as hex.
- Only exception: the two optional inline code keys (`inline_code_bg`, `inline_code_fg`) also accept `"transparent"` / `"none"` or `#rrggbbaa`.

### Exact `base30` → UI Surface Mapping

Pay close attention to Base46's naming — in **light** themes, `black` is the light canvas and `white` is the dark foreground text!

#### Dark Mode (`type: "dark"`)
| `base30` key | Where Alma uses it |
| --- | --- |
| `one_bg` | **Main app canvas background**, sidebar active/hover fill, preview swatch #1 |
| `white` | **Primary text** everywhere (canvas, cards, sidebar, user chat bubble), preview swatch #6; muted text is automatically `white` at 60% alpha (`white + "99"`) |
| `darker_black` | **Sidebar background** |
| `black2` | **Cards, popovers, and code block background** |
| `one_bg2` | **Secondary surface, text inputs, and user chat bubble background** |
| `one_bg3` | **Muted surface** (and composer fill at 40% alpha) |
| `grey` | **Borders and sidebar border** (code block border at 60% alpha) |
| `blue` | **Primary accent** (primary buttons, selected rings), focus ring (`blue + "40"`), preview swatch #2 |
| `black` | **Text on top of `blue` (primary) and `green` (accent)** buttons/badges, plus Simple-mode base background |
| `green` | **Accent fill**, preview swatch #3 |
| `red` | **Destructive / error color**, preview swatch #4 |
| `purple` | Preview swatch #5 and accent harmony |

#### Light Mode (`type: "light"`)
| `base30` key | Where Alma uses it |
| --- | --- |
| `black` | **Main app canvas, cards, popovers, sidebar background**, AND **text on top of `blue` primary buttons**, preview swatch #1 |
| `white` | **Primary text** everywhere, preview swatch #6; borders and sidebar borders are automatically `white` at ~12.5% alpha (`white + "20"`) |
| `darker_black` | **Secondary surface, muted surface, text inputs, and user chat bubble background** |
| `black2` | **Accent and sidebar active/hover background** |
| `grey_fg2` | **Muted / secondary text** (must keep clear contrast against both `black` and `darker_black`) |
| `blue` | **Primary accent**, focus ring (`blue + "40"`), preview swatch #2 |
| `red` | **Destructive / error color**, preview swatch #4 |
| `green`, `purple` | Preview swatches #3 and #5 and accent harmony |

#### All 30 Standard `base30` Keys (Populate All 30)
- **Surfaces & text:** `white`, `darker_black`, `black`, `black2`, `one_bg`, `one_bg2`, `one_bg3`, `statusline_bg`, `lightbg`
- **Grays & hairlines:** `grey`, `grey_fg`, `grey_fg2`, `light_grey`, `line`
- **Accents:** `red`, `baby_pink`, `pink`, `green`, `vibrant_green`, `blue`, `nord_blue`, `cyan`, `teal`, `yellow`, `sun`, `orange`, `purple`, `dark_purple`
- **UI elements:** `pmenu_bg`, `folder_bg` (typically match `blue`)
- **Optional chat bubble keys (omit unless customized):** `chat_bubble_bg`, `chat_bubble_fg` — the user's own messages only; unset, the bubble shares its color with inputs and small labels (`one_bg2` in dark, `darker_black` in light), so set these to change the bubble alone
- **Optional inline code keys (omit unless customized):** `inline_code_bg`, `inline_code_fg`

### Exact `base16` → Code Syntax & Terminal Mapping (Populate All 16)
Alma drives Markdown code blocks, Files preview, git diffs, artifacts code viewer, and the integrated terminal ANSI palette from `base16`:
- `base00`: code/editor base background (`black2` or `black` tone in dark; `black` in light)
- `base01`: elevated code surface
- `base02`: terminal and editor selection highlight
- `base03`: code comments & terminal bright black (ANSI 8; Alma auto-boosts contrast to >= 3.5:1 against `base00`, still keep balanced)
- `base04`: subtle foreground
- `base05`: default code foreground, operators, punctuation
- `base06`, `base07`: brighter foreground shades
- `base08`: variables, properties, tags, deleted diff, ANSI red
- `base09`: numbers, constants, attributes
- `base0A`: types, classes, ANSI yellow
- `base0B`: strings, inserted diff, ANSI green
- `base0C`: escapes, regex, links, ANSI cyan
- `base0D`: functions, headings, meta, ANSI blue
- `base0E`: keywords, ANSI magenta
- `base0F`: deprecated / special delimiters

### Optional Native Desktop Style (`themeConfig.styles["custom:<name>"]`)
Only add this when the user asks for style changes beyond colors:
- `chrome`: `""` (Modern, default) | `"win98"` | `"winxp"` | `"longhorn"` | `"longhorn-dark"` | `"qq2006"`
- `square`: `true` | `false` (square corners instead of rounded)
- `font`: `""` (System default) or an installed font family name (e.g. `"IBM Plex Sans"`, `"Georgia"`)
- `background`: `""` or local image path (JPEG/PNG/WebP <= 16 MB; rendered behind chat under a 75% opacity veil of the theme background)

## 4. Contrast & Readability Guardrails

Verify these contrast ratios before saving (WCAG relative luminance):
- **Primary text (`white`) vs main surfaces** (`one_bg`, `black2`, `darker_black`, `one_bg2` in dark; `black`, `darker_black`, `black2` in light): target **>= 7:1** (minimum **4.5:1**).
- **Muted text (`grey_fg2` on `black` and `darker_black` in light; `white` at 60% alpha in dark):** minimum **4.5:1**.
- **Primary button (`black` text on `blue` fill):** minimum **4.5:1**!
  - In **dark mode**, `black` is very dark, so `blue` must be light/luminous enough (L ~ 58–75%) for dark text to stay sharp on it.
  - In **light mode**, `black` is very light, so `blue` must be deep enough (L ~ 30–48%) for light text to stay sharp on it.
- **Accent fill in dark mode (`black` text on `green`):** minimum **4.5:1**.
- **Surface depth steps:** keep subtle 2–6% lightness steps between adjacent surfaces:
  - Dark: `darker_black` (sidebar, darkest) < `black` < `black2` (cards/code) < `one_bg` (main canvas) < `one_bg2` (inputs/user bubble) < `one_bg3` (muted) < `grey` (borders, gentle not glaring).
  - Light: `black` (canvas/sidebar/cards, lightest) > `darker_black` (inputs/user bubble/muted) > `black2` (hover/accent).
- **Syntax legibility:** keep `base08`–`base0E` distinct and >= 4.5:1 against `base00` (and `black2` in dark mode).

## 5. Create, Apply Live, Verify & Refine

### Step A: Create the Custom Theme (`POST /api/custom-themes`)
```bash
BASE="http://127.0.0.1:${ALMA_PORT:-23001}"

curl -fsS -X POST "$BASE/api/custom-themes" \
  -H 'Content-Type: application/json' \
  -d '{
    "name": "kyoto-matcha-dark",
    "displayName": "Kyoto Matcha Dark",
    "type": "dark",
    "basedOn": "everforest",
    "base30": {
      "white": "#d8dfd0",
      "darker_black": "#171c19",
      "black": "#1b211d",
      "black2": "#212824",
      "one_bg": "#252d28",
      "one_bg2": "#2f3933",
      "one_bg3": "#36423b",
      "grey": "#445249",
      "grey_fg": "#5b6b60",
      "grey_fg2": "#748579",
      "light_grey": "#85968a",
      "red": "#e27878",
      "baby_pink": "#e89898",
      "pink": "#d98ca8",
      "line": "#323d36",
      "green": "#9ec488",
      "vibrant_green": "#a8d490",
      "nord_blue": "#85b5a8",
      "blue": "#8ec07c",
      "yellow": "#dfc07a",
      "sun": "#ebd090",
      "purple": "#c2a2cf",
      "dark_purple": "#a888b5",
      "teal": "#7ab8a4",
      "orange": "#df9e6e",
      "cyan": "#82c0b2",
      "statusline_bg": "#1e2420",
      "lightbg": "#2c352f",
      "pmenu_bg": "#8ec07c",
      "folder_bg": "#8ec07c"
    },
    "base16": {
      "base00": "#212824",
      "base01": "#29322d",
      "base02": "#36443c",
      "base03": "#6c7d71",
      "base04": "#88998d",
      "base05": "#d8dfd0",
      "base06": "#e4eadc",
      "base07": "#f0f4eb",
      "base08": "#e27878",
      "base09": "#df9e6e",
      "base0A": "#dfc07a",
      "base0B": "#9ec488",
      "base0C": "#82c0b2",
      "base0D": "#83b8c8",
      "base0E": "#c2a2cf",
      "base0F": "#c87878"
    }
  }'
```
Save the returned `id` — you'll use it for readback verification and follow-up refinements.

### Step B: Apply Live (`PUT /api/settings`)
`PUT /api/settings` deep-merges nested objects (so updating `darkTheme` keeps `lightTheme` and other settings intact). Clear legacy `pluginThemeId: null` so it never masks the new custom theme.

- **Dark theme:**
  ```bash
  curl -fsS -X PUT "$BASE/api/settings" \
    -H 'Content-Type: application/json' \
    -d '{"themeConfig":{"darkTheme":"custom:<name>","pluginThemeId":null}}'
  ```
- **Light theme:**
  ```bash
  curl -fsS -X PUT "$BASE/api/settings" \
    -H 'Content-Type: application/json' \
    -d '{"themeConfig":{"lightTheme":"custom:<name>","pluginThemeId":null}}'
  ```
- **With optional desktop style override:**
  ```bash
  curl -fsS -X PUT "$BASE/api/settings" \
    -H 'Content-Type: application/json' \
    -d '{"themeConfig":{"darkTheme":"custom:<name>","pluginThemeId":null,"styles":{"custom:<name>":{"chrome":"","square":true,"font":""}}}}'
  ```
- **Mode mismatch check:** Look at `general.theme` from Step 2.
  - If the user created a `light` theme while `general.theme` is `"dark"` or `"soft-dark"` (or created a `dark` theme while `general.theme` is `"light"`), also switch `general.theme` (`"light"` or `"dark"`) in the same `PUT /api/settings` call so it takes effect visibly right away, and tell the user you switched modes.
  - If `general.theme` is `"system"`, keep it on `"system"` unless they ask to switch, and note which mode slot (Dark or Light) now uses the theme.

Both `/api/custom-themes` and `/api/settings` broadcast live over `/ws/settings`, so the desktop app repaints immediately without restarting Alma.

### Step C: Verify via API Readback
Always confirm the saved record and active settings before replying:
```bash
curl -fsS "$BASE/api/custom-themes/<id>"
curl -fsS "$BASE/api/settings" | python3 -c '
import json, sys
s = json.load(sys.stdin)
print(json.dumps({"theme": (s.get("general") or {}).get("theme"), "themeConfig": s.get("themeConfig")}, indent=2))
'
```
Check that:
- `GET /api/custom-themes/<id>` returns `200` with all 30 `base30` keys and 16 `base16` keys as valid `#rrggbb` hex values.
- `themeConfig.darkTheme` (or `lightTheme`) is `"custom:<name>"` and `pluginThemeId` is `null`.

### Step D: Iterative Refinement (`PUT /api/custom-themes/<id>`)
**Important:** `PUT /api/custom-themes/<id>` **replaces** the entire `base30` / `base16` object when included — it does **not** partial-merge individual keys. Always fetch the current theme first (or keep the full object), update the requested tokens, and send the complete `base30` and `base16` maps:
```bash
curl -fsS -X PUT "$BASE/api/custom-themes/<id>" \
  -H 'Content-Type: application/json' \
  -d '{"base30": { ...complete 30 keys... }, "base16": { ...complete 16 keys... }}'
```
Because `PUT /api/custom-themes/:id` broadcasts `custom_themes_updated`, Alma repaints the active theme live immediately!

To remove an unwanted draft (`DELETE /api/custom-themes/<id>`), first reset `themeConfig.darkTheme` / `lightTheme` to `null` if that theme is active.

## 6. Handoff to the User

Once verified, give a concise summary:
- Theme **display name**, internal name (`custom:<name>`), ID, and mode (`dark` / `light`)
- Key swatches used (canvas, sidebar/card, primary text, primary accent, secondary accent)
- Confirmation that it is applied live now (and that they can inspect, fine-tune, export, or switch anytime in `Settings → Color scheme`)
- 2–4 quick follow-up ideas (e.g., higher contrast, warmer/cooler background, softer/bolder accent, custom inline code colors, square corners or retro chrome, or creating a matching Light/Dark companion theme)
