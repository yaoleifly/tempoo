package app

import (
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// What the engine prints, from a real run on Windows, with a second card.
const spCardTable = `whisper_init_with_params_no_state: gpu_device = 0
ggml_vulkan: Found 2 Vulkan devices:
ggml_vulkan: 0 = Intel(R) UHD Graphics 770 (Intel Corporation) | uma: 1 | fp16: 1 | bf16: 0 | fp4: 0 | warp size: 32 | shared memory: 32768 | int dot: 1 | matrix cores: none` + "\r\n" + `ggml_vulkan: 1 = AMD Radeon RX 7800 XT (AMD proprietary driver) | uma: 0 | fp16: 1 | bf16: 1 | fp4: 0 | warp size: 64 | shared memory: 32768 | int dot: 1 | matrix cores: KHR_coopmat
whisper_model_load: invalid model data (bad magic)
`

func TestWhisperCardTable(t *testing.T) {
	want := []spCard{
		{"Intel(R) UHD Graphics 770 (Intel Corporation)", true},
		{"AMD Radeon RX 7800 XT (AMD proprietary driver)", false},
	}
	if got := spCardsIn(spCardTable); !slices.Equal(got, want) {
		t.Fatalf("cards %+v", got)
	}
	if got := spCardsIn("ggml_vulkan: Invalid device index 1 in GGML_VK_VISIBLE_DEVICES.\n"); got != nil {
		t.Fatalf("cards %+v from an error", got)
	}
}

// spFakeCards is a stand-in engine over the cards JSON lists as [name, uma]
// in the system's order. As the real one does, it leaves software renderers
// (uma "cpu") out unless GGML_VK_VISIBLE_DEVICES names them, refuses a
// number that isn't there, and runs on the first card it is left with.
func spFakeCards(cards, dies string) string {
	return `
const all = ` + cards + `, dies = '` + dies + `';
let runs = 0;
class WhisperContext {
	constructor(opts) {
		const only = process.env.GGML_VK_VISIBLE_DEVICES;
		let seen = all.filter(c => c[1] !== 'cpu');
		if (only) {
			if (!all[only]) { process.stderr.write('ggml_vulkan: Invalid device index ' + only + ' in GGML_VK_VISIBLE_DEVICES.\n'); seen = []; }
			else seen = [all[only]];
		}
		seen.forEach((c, i) => process.stderr.write('ggml_vulkan: ' + i + ' = ' + c[0] + ' (driver) | uma: ' + c[1] + ' | fp16: 1\n'));
		if (opts.filePath.endsWith('package.json')) throw new Error('Failed to initialize whisper context');
		this.card = seen.length ? seen[0][0] : 'none';
		if (this.card === dies) throw new Error('out of device memory');
	}
	transcribeData() { runs++; return { promise: Promise.resolve({ isAborted: false, result: this.card + ' run ' + runs }) }; }
	async release() {}
}
module.exports = { WhisperContext };
`
}

// A computer with two cards transcribes on the one with its own memory, not
// on the processor's graphics that happen to come first (X: @ClanceyPang).
func TestWhisperPicksTheCardWithItsOwnMemory(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node")
	}
	wav := spWAV(make([]float32, spWhisperRate/10), spWhisperRate)
	for _, c := range []struct{ name, cards, dies, user, want string }{
		{"the second card", `[['Intel', 1], ['Radeon', 0]]`, "", "", "Radeon run 2"},
		{"a renderer the table leaves out", `[['llvmpipe', 'cpu'], ['Intel', 1], ['Radeon', 0]]`, "", "", "Radeon run 2"},
		{"the first card is right already", `[['Radeon', 0], ['Intel', 1]]`, "", "", "Radeon run 2"},
		{"only the processor's graphics", `[['Intel', 1]]`, "", "", "Intel run 2"},
		{"the user's own choice", `[['Intel', 1], ['Radeon', 0], ['Arc', 0]]`, "", "2", "Arc run 2"},
		{"the chosen card can't load the model", `[['Intel', 1], ['Radeon', 0]]`, "Radeon", "", "Intel run 2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("ALMA_WHISPER_NODE", node)
			t.Setenv("ALMA_WHISPER_MODULE", writeFakeWhisperPackages(t, spFakeCards(c.cards, c.dies), `throw new Error('no CPU here');`))
			t.Setenv("ALMA_WHISPER_PLATFORM", "win32")
			t.Setenv("ALMA_WHISPER_ARCH", "x64")
			t.Setenv("ALMA_WHISPER_CPU", "")
			t.Setenv(spCardEnv, c.user)
			w := &spNodeWhisper{ctx: context.Background()}
			defer w.Close()
			if err := w.Init(filepath.Join("models", "ggml-small.bin")); err != nil {
				t.Fatal(err)
			}
			// Run 2: the warm-up after loading the model was the first.
			got, err := w.Transcribe(wav, "zh")
			if err != nil || got != c.want {
				t.Fatalf("got %q, %v; want %q", got, err, c.want)
			}
			if w.disableGPU {
				t.Fatal("fell back to the processor")
			}
		})
	}
}

// The processor isn't kept busy with a warm-up: it has nothing to compile.
func TestWhisperWarmsOnlyACard(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node")
	}
	t.Setenv("ALMA_WHISPER_NODE", node)
	t.Setenv("ALMA_WHISPER_MODULE", writeFakeWhisperPackages(t, `throw new Error('no vulkan');`, spFakeCards(`[['Processor', 1]]`, "")))
	t.Setenv("ALMA_WHISPER_PLATFORM", "win32")
	t.Setenv("ALMA_WHISPER_ARCH", "x64")
	t.Setenv("ALMA_WHISPER_CPU", "")
	w := &spNodeWhisper{ctx: context.Background()}
	defer w.Close()
	if err := w.Init("ggml-small.bin"); err != nil {
		t.Fatal(err)
	}
	if got, err := w.Transcribe(spWAV(make([]float32, 160), spWhisperRate), "zh"); err != nil || got != "Processor run 1" {
		t.Fatalf("got %q, %v", got, err)
	}
}
