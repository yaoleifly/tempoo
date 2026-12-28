package app

import (
	"bytes"
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// Which graphics card Whisper runs on (X: @ClanceyPang). whisper.node always
// takes the first card the Vulkan engine lists and has no option for
// another, and on a computer with two the first is often the processor's own
// graphics: a big card stood idle while the text took its time. The engine
// does read GGML_VK_VISIBLE_DEVICES, so when the first card shares the
// computer's memory and another has its own, the helper starts with only
// that one in sight.

const spCardEnv = "GGML_VK_VISIBLE_DEVICES"

// spMostCards bounds how many numbers spPickCard tries.
const spMostCards = 8

// spCardsJS makes the engine print its table of cards: it does so before it
// reads the model, so any file that is no model will do.
const spCardsJS = `
const Module = require('module');
const mod = require.resolve(process.env.ALMA_WHISPER_MODULE);
const platform = process.env.ALMA_WHISPER_PLATFORM || process.platform;
const arch = process.env.ALMA_WHISPER_ARCH || process.arch;
(async () => {
	try {
		const vk = Module.createRequire(mod)('@fugood/node-whisper-' + platform + '-' + arch + '-vulkan');
		const C = vk.WhisperContext || vk.default.WhisperContext;
		await new C({ filePath: process.env.ALMA_WHISPER_NO_MODEL, useGpu: true });
	} catch {}
	process.exitCode = 0;
})();
`

// spCard is a card as the engine names it; integrated: it shares the
// computer's memory ("uma").
type spCard struct {
	name       string
	integrated bool
}

var spCardLine = lazyre.New(`^ggml_vulkan: \d+ = (.+?) \| uma: (\d)`)

// spCardsIn are the cards in the engine's output, in its order.
func spCardsIn(out string) []spCard {
	var cards []spCard
	for line := range strings.Lines(out) {
		if m := spCardLine.FindStringSubmatch(line); m != nil {
			cards = append(cards, spCard{name: m[1], integrated: m[2] != "0"})
		}
	}
	return cards
}

// spOnVulkan says whether the helper tries the Vulkan engine (spHelperJS's
// tryVulkan).
func spOnVulkan() bool {
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("ALMA_WHISPER_VARIANT"))); v != "" {
		return v == "vulkan"
	}
	if p := os.Getenv("ALMA_WHISPER_PLATFORM"); p != "" {
		return p == "win32"
	}
	return runtime.GOOS == "windows"
}

// spAskCards runs the engine once in a process of its own (a driver that
// crashes takes only that down) and returns the cards it sees; only names
// the one card it may look at, "" for all.
var spAskCards = func(ctx context.Context, node, module, only string) []spCard {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "-e", spCardsJS)
	cmd.Env = append(os.Environ(), "ALMA_WHISPER_MODULE="+module, "ALMA_WHISPER_NO_MODEL="+filepath.Join(module, "package.json"))
	if only != "" {
		cmd.Env = append(cmd.Env, spCardEnv+"="+only)
	}
	gd1HideConsole(cmd)
	var out bytes.Buffer
	cmd.Stderr = &out
	cmd.WaitDelay = time.Second
	_ = cmd.Run()
	return spCardsIn(out.String())
}

// spPickCard returns the GGML_VK_VISIBLE_DEVICES the helper starts with, or
// "" to leave the choice to the engine: one card, a first card that already
// has its own memory, or a choice the user made themselves.
func spPickCard(ctx context.Context, node, module string) string {
	if !spOnVulkan() || strings.TrimSpace(os.Getenv(spCardEnv)) != "" {
		return ""
	}
	cards := spAskCards(ctx, node, module, "")
	if len(cards) < 2 || !cards[0].integrated {
		return ""
	}
	at := slices.IndexFunc(cards, func(c spCard) bool { return !c.integrated })
	if at < 0 {
		return ""
	}
	// The table numbers the cards the engine kept, the variable those the
	// system reports (a software renderer or a second driver for the same
	// card is in there too): try numbers until the card shows up alone.
	for n := range spMostCards {
		i := strconv.Itoa((at + n) % spMostCards)
		if one := spAskCards(ctx, node, module, i); len(one) == 1 && one[0] == cards[at] {
			log.Printf("whisper: using %s (card %s) instead of %s", cards[at].name, i, cards[0].name)
			return i
		}
		if ctx.Err() != nil {
			break
		}
	}
	log.Printf("whisper: could not single out %s; staying with %s", cards[at].name, cards[0].name)
	return ""
}
