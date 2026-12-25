# Tempoo Notice

**Tempoo** is an MIT-licensed fork and macOS distribution based on [`yetone/alma`](https://github.com/yetone/alma) (Copyright © 2025–2026 yetone).

- Upstream license: see [`LICENSE`](LICENSE)
- Third-party notices: see [`desktop-native/THIRD_PARTY_NOTICES.md`](desktop-native/THIRD_PARTY_NOTICES.md)

## What differs from upstream Alma

1. **Side-by-side macOS coexistence**: separate app name (`Tempoo`), Bundle ID (`party.monk.tempoo`), URL scheme (`tempoo://`), local server port (`23101`), macOS data directory (`~/Library/Application Support/Tempoo`), CLI wrapper (`~/.local/bin/tempoo`), and disabled automatic import from official Electron Alma state.
2. **Monk preset & quick setup**: all upstream providers and `herdr` remain intact; Monk (`https://monk.party/v1`) is added as a built-in preset, `sk-monk-*` keys are auto-detected on the home quick-setup screen, and requests to `monk.party` default to `X-Monk-Web-Search: off` and `X-Monk-Agent: tempoo` (overridable via custom headers).
3. **Separate update feed & onboarding**: does not pull official Alma auto-updates (`updates.alma.now`) or remote onboarding media (`assets.alma.now`).
4. **Weekly upstream sync**: tracks published stable release tags from `yetone/alma-releases` and merges matching tags from `yetone/alma` via `.github/workflows/sync-upstream.yml`.

Exact upstream file touchpoints are tracked in [`UPSTREAM_TOUCHPOINTS.md`](UPSTREAM_TOUCHPOINTS.md).
