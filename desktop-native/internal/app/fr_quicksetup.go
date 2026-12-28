package app

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The home screen with no provider: instead of a hint and a button into
// Settings > Providers (where a new user still had to pick a provider,
// paste a key, fetch models and switch some on — about half of new
// installs never sent a message), the card connects a model in one step.
// It offers what this computer already has (Claude Code, Codex, Magpie,
// Ollama) and takes a pasted API key, guessing its provider from the key.
// Either way the provider is created, its models fetched, a few good ones
// switched on and the first made the default, so the composer above works
// at once.

// frQsMaxModels is how many fetched models are switched on.
const frQsMaxModels = 6

// frQsKeyProviders are the providers a pasted key can be for, as chips.
var frQsKeyProviders = []string{"monk", "openai", "anthropic", "gemini", "deepseek", "openrouter"}

type frQsState struct {
	probed bool
	found  []string // predefined provider ids found on this computer

	key  string
	show bool   // the key unmasked (ux23_reveal.go)
	pick string // the chip chosen for the key; "" follows the guess

	busy string // the provider id being connected
	err  string
}

// frQuickSetup is the card, in place of Main.tsx's hasNoProviders hint.
func (a *App) frQuickSetup(c *ui.Context, p *theme.Palette) {
	st := &a.cv.qs
	if !st.probed && a.client != nil {
		st.probed = true
		a.frQsLook()
	}
	ui.Column(c).WidthPercent(100).MaxWidth(494).MinWidth(0).Margin(26, 0, 0, 0).Gap(9.75).Children(func() {
		ui.Text(c, tempooQuickSetupTitle()).
			FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).AlignSelf(ui.Center)
		for _, id := range st.found {
			a.frQsFoundRow(c, p, st, id)
		}
		a.monkQuickSetupConnectRow(c, p, st)
		a.frQsKeyRow(c, p, st)
		ui.Row(c.Key("qs-footer")).AlignSelf(ui.Center).AlignItems(ui.Center).Wrap().Gap(8).Children(func() {
			a.monkQuickSetupLinks(c, p)
			ui.Text(c, "·").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			more := ui.ButtonBase(c.Key("qs-more")).Padding(2, 4).Radius(6).Label(i18n.T("main.quickSetup.moreProviders", "More providers"))
			fg := p.MutedForeground
			if more.Hovered() {
				fg = p.Foreground
			}
			if more.Clicked() {
				a.showSettings("providers", "")
			}
			more.Children(func() {
				ui.Text(c, i18n.T("main.quickSetup.moreProviders", "More providers")).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
			})
		})
		if st.err != "" {
			ui.Text(c, st.err).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive)
		}
	})
}

// frQuickSetupEnable is the card when providers exist but no model is
// enabled: the same guidance, pointing at Settings → Providers.
func (a *App) frQuickSetupEnable(c *ui.Context, p *theme.Palette) {
	ui.Column(c).WidthPercent(100).MaxWidth(494).MinWidth(0).Margin(26, 0, 0, 0).Gap(9.75).Children(func() {
		ui.Text(c, i18n.T("main.quickSetup.noEnabledTitle", "No models are enabled")).
			FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).AlignSelf(ui.Center)
		ui.Text(c, i18n.T("main.quickSetup.noEnabledBody", "Enable at least one model in Settings to start chatting.")).
			FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).AlignSelf(ui.Center).TextAlign(ui.Center)
		if sButton(c.Key("qs-enable"), p, btnPrimary, i18n.T("main.quickSetup.enableModels", "Enable models in Settings"), false).AlignSelf(ui.Center).Clicked() {
			a.showSettings("providers", "")
		}
	})
}

// frQsFoundRow is one provider found on this computer: logo, name, Use.
func (a *App) frQsFoundRow(c *ui.Context, p *theme.Palette, st *frQsState, id string) {
	d := provPredefByID(id)
	if d == nil {
		return
	}
	ui.Row(c.Key("qs-found-"+id)).Height(44).Padding(0, 6.5, 0, 13).Gap(9.75).AlignItems(ui.Center).
		Radius(swCardRadius).Border(1, p.Border).Children(func() {
		frQsLogo(c, p, d, 16)
		ui.Text(c, d.name).Grow(1).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
		if st.busy == id {
			ui.Spinner(c).FontSize(textSm).TextColor(p.MutedForeground).Margin(0, 9.75)
			return
		}
		if sButton(c.Key("qs-use-"+id), p, btnOutlineSm, i18n.T("main.quickSetup.use", "Use"), st.busy != "").Clicked() && st.busy == "" {
			a.frQsConnect(d, "")
		}
	})
}

// frQsKeyRow is the API key field, Connect, and the provider chips under
// it (the guessed one selected).
func (a *App) frQsKeyRow(c *ui.Context, p *theme.Palette, st *frQsState) {
	target := st.pick
	if target == "" {
		target = frQsGuess(st.key)
	}
	key := strings.TrimSpace(st.key)
	ready := key != "" && target != "" && st.busy == ""
	connect := func() {
		if d := provPredefByID(target); ready && d != nil {
			a.frQsConnect(d, key)
		}
	}
	ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
		in := ux23Mask(provInput(c.Key("qs-key"), p, &st.key, tempooQuickSetupPlaceholder()), st.show).Grow(1).MinWidth(0)
		if in.Changed() {
			st.err = ""
		}
		if in.Submitted() {
			connect()
		}
		if st.key != "" {
			ux23Reveal(c, p, &st.show, swControlH)
		}
		if st.busy != "" && st.busy == target && key != "" {
			ui.Spinner(c).FontSize(textSm).TextColor(p.MutedForeground).Margin(0, 9.75)
			return
		}
		if sButton(c.Key("qs-connect"), p, btnPrimary, i18n.T("main.quickSetup.connect", "Connect"), !ready).Clicked() {
			connect()
		}
	})
	// Tempoo: keep the empty home quick-setup quiet — only reveal provider
	// disambiguation chips when the user types a non-Monk API key.
	if key == "" || (st.pick == "" && target == "monk") {
		return
	}
	ui.Row(c).Gap(4.875).Wrap().Children(func() {
		for _, id := range frQsKeyProviders {
			d := provPredefByID(id)
			if d == nil {
				continue
			}
			on := id == target
			b := ui.ButtonBase(c.Key("qs-chip-"+id)).Height(24).Padding(0, 8.125).Gap(4.875).Radius(999).AlignItems(ui.Center).Label(d.name)
			fg := p.MutedForeground
			switch {
			case on:
				b.Background(p.Muted).Border(1, p.Foreground.Alpha(0.25))
				fg = p.Foreground
			case b.Hovered():
				b.Background(rowHover(p)).Border(1, ui.Transparent)
				fg = p.Foreground
			default:
				b.Border(1, ui.Transparent)
			}
			b.Transition(colorFade(hoverDuration))
			if b.Clicked() {
				st.pick = id
				st.err = ""
			}
			b.Children(func() {
				frQsLogo(c, p, d, 12)
				ui.Text(c, d.name).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
			})
		}
	})
}

// frQsLogo is a provider's logo for the card: Claude Code and Codex by
// their makers' marks rather than ACP's terminal.
func frQsLogo(c *ui.Context, p *theme.Palette, d *provDef, size float32) {
	color := p.Foreground.Alpha(0.6)
	switch d.id {
	case "claude-code-acp":
		if s := provBrand("Claude"); s != nil {
			ui.Icon(c, s).Size(size, size).Shrink(0).TextColor(color)
			return
		}
	case "codex-acp":
		if s := provBrand("OpenAI"); s != nil {
			ui.Icon(c, s).Size(size, size).Shrink(0).TextColor(color)
			return
		}
	}
	icon := ""
	switch d.id {
	case "monk":
		icon = provMonkIconID
	case "magpie":
		icon = provMagpieIconID
	}
	provLogo(c, p, d.typ, icon, size, color)
}

// frQsConnect creates the provider, fetches its models, switches the
// best few on and makes the first the default. A provider whose models
// can't be fetched (a wrong key, an agent that won't start) is removed
// again, so a failed try leaves nothing half set up.
func (a *App) frQsConnect(d *provDef, apiKey string) { a.frQsConnectThen(d, apiKey, nil) }

// frQsConnectThen is frQsConnect that then calls done, on the UI thread,
// with why it failed ("" when it didn't).
func (a *App) frQsConnectThen(d *provDef, apiKey string, done func(failed string)) {
	cl := a.client
	if cl == nil {
		return
	}
	st := &a.cv.qs
	st.busy, st.err = d.id, ""
	body := provPredefBody(d, apiKey)
	go func() {
		fail := func(msg string) {
			a.update(func() {
				st.busy = ""
				why := i18n.T("main.quickSetup.failed", "Couldn't connect: {{error}}", "error", msg)
				if done != nil {
					done(why)
					return
				}
				st.err = why
			})
		}
		pr, err := cl.ProvCreate(a.ctx, body)
		if err != nil {
			fail(err.Error())
			return
		}
		r, err := cl.ProvFetchModels(a.ctx, pr.ID)
		var ids []string
		var avail []map[string]any
		if err == nil {
			if r.Models != nil {
				for _, m := range r.Models {
					// One that embeds is for memory; a chat can't use it.
					if caps, _ := m["capabilities"].(map[string]any); !provBool(caps["embedding"]) {
						ids = append(ids, provMID(m))
					}
					avail = append(avail, map[string]any{"id": provMID(m), "name": provMName(m), "isManual": false})
				}
			} else {
				for _, item := range r.Data {
					id, name := a2ModelIDName(item)
					ids = append(ids, id)
					avail = append(avail, map[string]any{"id": id, "name": name, "isManual": false})
				}
			}
		}
		chosen := frQsPickModels(d.id, ids)
		if err == nil && len(chosen) == 0 {
			err = errNoModels
		}
		// A pasted key is tried for real: the server answers a refused
		// key's model fetch with its built-in list (Anthropic's fallback),
		// so a list alone does not prove the key works.
		if err == nil && apiKey != "" {
			var tr *api.ProvTestResult
			if tr, err = cl.ProvTest(a.ctx, pr.ID, chosen[0]); err == nil && !tr.Success {
				err = frQsErr(tr.Error)
				if tr.Error == "" {
					err = frQsErr("the key was refused")
				}
			}
		}
		if err == nil {
			_, err = cl.ProvUpdateModels(a.ctx, pr.ID, chosen, avail)
		}
		if err != nil {
			_ = cl.ProvDelete(context.WithoutCancel(a.ctx), pr.ID)
			msg := err.Error()
			if err == errNoModels {
				msg = i18n.T("main.quickSetup.noModels", "No models were found for this provider.")
			}
			fail(msg)
			return
		}
		model := pr.ID + ":" + chosen[0]
		a.update(func() {
			st.busy, st.key, st.pick = "", "", ""
			if a.defaultModel == "" {
				a.defaultModel = model
				chat := map[string]any{}
				if cur, ok := a.settingsTree["chat"].(map[string]any); ok {
					for k, v := range cur {
						chat[k] = v
					}
				}
				chat["defaultModel"] = model
				if a.settingsTree != nil {
					a.settingsTree["chat"] = chat
				}
				go func() { _ = cl.UpdateSettings(a.ctx, map[string]any{"chat": chat}) }()
			}
			a.provModelsChanged()
			if done != nil {
				done("")
			}
		})
	}()
}

type frQsErr string

func (e frQsErr) Error() string { return string(e) }

const errNoModels = frQsErr("no models")

// frQsGuess is the provider an API key looks like it is for, or "".
func frQsGuess(key string) string {
	k := strings.TrimSpace(key)
	switch {
	case strings.HasPrefix(k, "sk-monk-"):
		return "monk"
	case strings.HasPrefix(k, "sk-ant-"):
		return "anthropic"
	case strings.HasPrefix(k, "sk-or-"):
		return "openrouter"
	case strings.HasPrefix(k, "AIza"):
		return "gemini"
	case strings.HasPrefix(k, "sk-proj-"), strings.HasPrefix(k, "sk-svcacct-"), strings.HasPrefix(k, "sk-admin-"):
		return "openai"
	case strings.HasPrefix(k, "sk-"):
		// DeepSeek's keys are sk- and 32 hex digits; OpenAI's legacy keys
		// are longer and mixed-case.
		if rest := k[3:]; len(rest) == 32 && strings.Trim(strings.ToLower(rest), "0123456789abcdef") == "" {
			return "deepseek"
		}
		return "openai"
	}
	return ""
}

// frQsPrefer ranks a provider's model ids: the first pattern a model id
// contains is its rank, and within a rank the later version (the
// larger id) comes first.
var frQsPrefer = map[string][]string{
	"monk":            {"monk", "monk-coding", "monk-fast", "monk-opus", "monk-astra", "monk-free"},
	"anthropic":       {"sonnet", "opus", "haiku"},
	"claude-code-acp": {"sonnet", "opus", "haiku", "default"},
	"openai":          {"gpt-5", "gpt-4.1", "gpt-4o", "o4", "o3"},
	"codex-acp":       {"gpt-5", "codex"},
	"gemini":          {"gemini-3", "gemini-2.5-pro", "gemini-2.5-flash", "gemini-2"},
	"openrouter":      {"anthropic/claude-sonnet", "openai/gpt-5", "google/gemini-2.5-pro", "deepseek/"},
}

// frQsSkip are model kinds a chat never uses.
var frQsSkip = []string{"embed", "tts", "whisper", "dall-e", "image", "audio", "moderation", "realtime", "transcribe", "search", "rerank", "vision-preview"}

// frQsPickModels is the models to switch on: those matching the
// provider's preferences first, then the rest in the provider's order,
// at most frQsMaxModels.
func frQsPickModels(provider string, ids []string) []string {
	prefer := frQsPrefer[provider]
	type ranked struct {
		id   string
		rank int
		pos  int
	}
	var rs []ranked
	seen := map[string]bool{}
	for i, id := range ids {
		low := strings.ToLower(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		skip := false
		for _, s := range frQsSkip {
			if strings.Contains(low, s) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		rank := len(prefer)
		for j, pat := range prefer {
			if provider == "monk" {
				if low == pat {
					rank = j
					break
				}
				continue
			}
			if strings.Contains(low, pat) {
				rank = j
				break
			}
		}
		rs = append(rs, ranked{id, rank, i})
	}
	sort.SliceStable(rs, func(i, j int) bool {
		if rs[i].rank != rs[j].rank {
			return rs[i].rank < rs[j].rank
		}
		if rs[i].rank < len(prefer) {
			return rs[i].id > rs[j].id
		}
		return rs[i].pos < rs[j].pos
	})
	var out []string
	for _, r := range rs {
		if len(out) == frQsMaxModels {
			break
		}
		out = append(out, r.id)
	}
	return out
}

// frQsProbe finds what this computer can already talk to, in the order
// the card shows it. A variable for the tests: what the test host has
// installed is not theirs to show.
var frQsProbe = frQsProbeHere

// frQsLook asks for it, off the UI thread. A server on another computer
// can't start this one's agents.
func (a *App) frQsLook() {
	if a.client == nil || a.client.Remote {
		return
	}
	probe := frQsProbe
	go func() {
		found := probe()
		a.update(func() { a.cv.qs.found = found })
	}()
}

func frQsProbeHere() []string {
	var out []string
	home, _ := os.UserHomeDir()
	if frQsHasBin("claude", home, ".local/bin/claude", ".claude/local/claude") {
		out = append(out, "claude-code-acp")
	}
	if fi, err := os.Stat(filepath.Join(home, ".codex", "auth.json")); err == nil && !fi.IsDir() {
		out = append(out, "codex-acp")
	}
	if frQsGet(magpieGatewayBaseURL+"/models", nil) {
		out = append(out, "magpie")
	}
	if frQsGet("http://127.0.0.1:11434/api/tags", func(b []byte) bool {
		var r struct {
			Models []json.RawMessage `json:"models"`
		}
		return json.Unmarshal(b, &r) == nil && len(r.Models) > 0
	}) {
		out = append(out, "ollama")
	}
	return out
}

// frQsHasBin is whether a command is on PATH or at one of the places its
// installer puts it (a Finder-launched app has a short PATH).
func frQsHasBin(name, home string, homeRel ...string) bool {
	if _, err := exec.LookPath(name); err == nil {
		return true
	}
	var paths []string
	for _, r := range homeRel {
		paths = append(paths, filepath.Join(home, r))
	}
	if runtime.GOOS != "windows" {
		paths = append(paths, "/opt/homebrew/bin/"+name, "/usr/local/bin/"+name)
	} else {
		paths = append(paths, filepath.Join(home, "AppData", "Roaming", "npm", name+".cmd"))
	}
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return true
		}
	}
	return false
}

// frQsGet is whether a quick GET answers 200 (and ok accepts the body).
func frQsGet(url string, ok func([]byte) bool) bool {
	cl := &http.Client{Timeout: 800 * time.Millisecond}
	resp, err := cl.Get(url)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	if ok == nil {
		return true
	}
	var b []byte
	buf := make([]byte, 32<<10)
	for len(b) < 1<<20 {
		n, err := resp.Body.Read(buf)
		b = append(b, buf[:n]...)
		if err != nil {
			break
		}
	}
	return ok(b)
}
