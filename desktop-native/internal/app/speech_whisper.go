package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// Transcription. Electron runs Whisper in its main process
// (whisper-service.ts + workers/whisper.worker.ts, through IPC, not
// through the server), with @fugood/whisper.node. The native app has no
// Node of its own, so it runs the same module in a small Node helper: one
// long-lived process that keeps the model loaded between recordings, as
// the worker does. Requests and answers are JSON lines; answers carry a
// marker, since whisper.cpp may write to stdout as well.

// spTranscriber loads a model and transcribes a 16 kHz mono WAV. Tests
// replace spNewTranscriber.
type spTranscriber interface {
	// Init loads the model at path, unless it is already the one loaded.
	Init(path string) error
	// Transcribe returns the text in wav, trimmed; language is a code or
	// "auto".
	Transcribe(wav []byte, language string) (string, error)
	Close()
}

var spNewTranscriber = func(ctx context.Context) spTranscriber { return &spNodeWhisper{ctx: ctx} }

// spErrUnavailable is SpeechInputAction's message when there is no
// window.whisper.
var spErrUnavailable = errors.New("Whisper not available")

const spMarker = "@@alma-whisper "

// spHelperJS is the helper: whisper.worker.ts's init/transcribe/release
// over stdin and stdout. On Windows it prefers the Vulkan GPU addon
// (@fugood/node-whisper-win32-<arch>-vulkan) and falls back cleanly to the
// CPU addon if Vulkan is unavailable or fails to initialize.
const spHelperJS = `
const readline = require('readline');
const Module = require('module');
const out = o => process.stdout.write('@@alma-whisper ' + JSON.stringify(o) + '\n');
const logErr = msg => process.stderr.write(msg + '\n');
let mod = null, modReq = null, ctx = null, loaded = '', onGpu = false;
function platformPkg(variant) {
	const platform = process.env.ALMA_WHISPER_PLATFORM || process.platform;
	const arch = process.env.ALMA_WHISPER_ARCH || process.arch;
	const suf = variant && variant !== 'default' ? '-' + variant : '';
	return '@fugood/node-whisper-' + platform + '-' + arch + suf;
}
function resolveBinding(pkgName) {
	if (!modReq) return null;
	let resolved;
	try { resolved = modReq.resolve(pkgName); } catch { return null; }
	const loadedMod = modReq(resolved);
	return loadedMod && loadedMod.WhisperContext ? loadedMod : (loadedMod && loadedMod.default ? loadedMod.default : null);
}
async function initContext(filePath) {
	const modPath = process.env.ALMA_WHISPER_MODULE;
	if (!mod) mod = require(modPath);
	if (!modReq) {
		try { modReq = Module.createRequire(require.resolve(modPath)); } catch { modReq = null; }
	}
	const platform = process.env.ALMA_WHISPER_PLATFORM || process.platform;
	const cpuForced = process.env.ALMA_WHISPER_CPU === '1' || process.env.ALMA_WHISPER_NO_GPU === '1';
	const wantGpu = !cpuForced;
	onGpu = false;
	const override = (process.env.ALMA_WHISPER_VARIANT || '').trim().toLowerCase();
	const tryVulkan = wantGpu && (override === 'vulkan' || (!override && platform === 'win32'));
	let triedVulkan = false;
	if (tryVulkan) {
		triedVulkan = true;
		const vkPkg = platformPkg('vulkan');
		try {
			const vk = resolveBinding(vkPkg);
			if (vk && vk.WhisperContext) {
				const c = await new vk.WhisperContext({ filePath, useGpu: true, useFlashAttn: true });
				onGpu = true;
				logErr('initialized with variant=vulkan useGpu=true');
				return c;
			}
			logErr(vkPkg + ' not installed, falling back to CPU');
		} catch (err) {
			logErr(vkPkg + ' failed (' + ((err && err.message) || err) + '), falling back to CPU');
			// On the card Alma chose: the Go side starts another helper with
			// the engine's own choice (spNodeWhisper.stepDown).
			if (process.env.ALMA_WHISPER_PICKED === '1') process.exit(3);
		}
	}
	const defaultUseGpu = wantGpu && !(platform === 'win32' && triedVulkan);
	let directErr = null;
	try {
		const def = resolveBinding(platformPkg('default'));
		if (def && def.WhisperContext) {
			try {
				// Flash attention: the same text in 15-30% less time on a card.
				const useFlashAttn = defaultUseGpu && platform === 'darwin' && (process.env.ALMA_WHISPER_ARCH || process.arch) === 'arm64';
				const c = await new def.WhisperContext({ filePath, useGpu: defaultUseGpu, useFlashAttn });
				logErr('initialized with variant=default useGpu=' + defaultUseGpu);
				return c;
			} catch (err) {
				if (!defaultUseGpu) throw err;
				logErr('GPU init failed (' + ((err && err.message) || err) + '), retrying with CPU');
				const c = await new def.WhisperContext({ filePath, useGpu: false });
				logErr('initialized with variant=default useGpu=false');
				return c;
			}
		}
	} catch (err) {
		directErr = err;
	}
	const initWhisper = mod.initWhisper || (mod.default && mod.default.initWhisper);
	if (!initWhisper) {
		if (directErr) throw directErr;
		throw new Error('initWhisper function not found in whisper module');
	}
	if (directErr) throw directErr;
	try {
		return await initWhisper({ filePath, useGpu: wantGpu }, tryVulkan ? 'vulkan' : undefined);
	} catch (err) {
		if (!wantGpu) throw err;
		logErr('initWhisper GPU failed (' + ((err && err.message) || err) + '), retrying with CPU');
		return await initWhisper({ filePath, useGpu: false }, 'default');
	}
}
// The first run on a card compiles its shaders, which takes longer than
// the transcription itself (seconds the first time ever): a second of
// silence does that while the user is still speaking.
async function warm() {
	if (!ctx || !onGpu) return;
	try { await ctx.transcribeData(new ArrayBuffer(2 * 16000 * 1.1), { maxThreads: 1, language: 'en' }).promise; } catch {}
}
async function handle(r) {
	if (r.type === 'init') {
		if (ctx && loaded === r.filePath) return null;
		if (ctx) await ctx.release().catch(() => {});
		ctx = null; loaded = '';
		ctx = await initContext(r.filePath);
		loaded = r.filePath;
		cold = true;
		return null;
	}
	if (r.type === 'transcribe') {
		if (!ctx) throw new Error('Whisper not initialized. Call initialize() first.');
		const wav = Buffer.from(r.wav, 'base64');
		const pcm = wav.subarray(44);
		const ab = pcm.buffer.slice(pcm.byteOffset, pcm.byteOffset + pcm.byteLength);
		// language goes last: whisper.node 1.0.x hands whisper.cpp a
		// pointer into a temporary copy of it, which the next option read
		// overwrites; 1.1.3+ fixes the C++ lifetime, and passing 'auto'
		// explicitly on multilingual models triggers auto-detection instead
		// of whisper.cpp's default "en".
		const opts = { maxThreads: r.threads || 4 };
		if (/\.en\.bin$/i.test(loaded)) {
			opts.language = 'en';
		} else if (r.language) {
			opts.language = r.language;
		} else {
			opts.language = 'auto';
		}
		const { promise } = ctx.transcribeData(ab, opts);
		const res = await promise;
		return res.isAborted ? '' : ((res.result || '').trim());
	}
	return null;
}
let chain = Promise.resolve(), cold = false;
readline.createInterface({ input: process.stdin }).on('line', line => {
	let r;
	try { r = JSON.parse(line); } catch { return; }
	chain = chain.then(() => handle(r)).then(
		value => out({ id: r.id, ok: true, value }),
		err => out({ id: r.id, ok: false, error: String((err && err.message) || err) }))
		.then(() => { if (cold) { cold = false; return warm(); } });
}).on('close', () => {
	chain.then(async () => { if (ctx) await ctx.release().catch(() => {}); process.exit(0); });
});
`

var spErrWorkerExited = errors.New("whisper worker exited")

// spNodeWhisper is the helper process, started on the first Init and
// killed with the app's context.
type spNodeWhisper struct {
	ctx context.Context

	mu         sync.Mutex
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	stdout     *bufio.Reader
	nextID     int
	disableGPU bool
	lastModel  string
	// The card the helper is held to (speech_whisper_card.go), "" for the
	// engine's own choice.
	card      string
	cardAsked bool
}

// stepDown answers a helper that died on the graphics card: first the card
// Alma chose gives way to the engine's own choice, then the GPU to the
// processor. It is false when neither is left.
func (w *spNodeWhisper) stepDown(during string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case w.disableGPU || os.Getenv("ALMA_WHISPER_CPU") == "1" || os.Getenv("ALMA_WHISPER_NO_GPU") == "1":
		return false
	case w.card != "":
		log.Printf("whisper: helper exited during GPU %s on card %s; retrying with the engine's choice", during, w.card)
		w.card = ""
	default:
		log.Printf("whisper: helper exited during GPU %s; retrying with CPU", during)
		w.disableGPU = true
	}
	return true
}

// spThreads is whisper's thread count: whisper.cpp's encoder scales with
// cores (a 7 s clip on base: 8.7 s at 4 threads, 3.8 s at 16 on Linux),
// and a few are left for the app.
func spThreads() int {
	return max(1, min(runtime.NumCPU()-2, 8))
}

// spTranscribeTimeout bounds one transcription by the audio's length, so a
// helper that is stuck or far too slow (Discord: tangcuyu, a Linux build
// taking minutes) ends in an error instead of a spinner that never stops.
func spTranscribeTimeout(wav []byte) time.Duration {
	secs := time.Duration(max(0, len(wav)-44)/(spWhisperRate*2)) * time.Second
	return 2*time.Minute + 6*secs
}

// spErrTimeout is the message when a transcription ran past its deadline.
func spErrTimeout() error {
	return errors.New(i18n.T("speech.transcribeTimeout", "Transcription took too long and was stopped"))
}

// spLogWriter sends the helper's stderr (whisper.cpp's and Node's own
// messages) to native.log, a line at a time.
type spLogWriter struct {
	buf []byte
	out func(string) // tests; log.Printf otherwise
}

func (l *spLogWriter) emit(s string) {
	if l.out != nil {
		l.out(s)
		return
	}
	log.Printf("whisper: %s", s)
}

func (l *spLogWriter) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			break
		}
		if line := strings.TrimRight(string(l.buf[:i]), "\r"); line != "" {
			l.emit(line)
		}
		l.buf = l.buf[i+1:]
	}
	if len(l.buf) > 4096 {
		l.emit(string(l.buf))
		l.buf = l.buf[:0]
	}
	return len(p), nil
}

func (w *spNodeWhisper) start() error {
	if w.cmd != nil {
		return nil
	}
	node, module := spFindWhisper()
	if node == "" || module == "" {
		return spErrUnavailable
	}
	cmd := exec.CommandContext(w.ctx, node, "-e", spHelperJS)
	cmd.Env = append(os.Environ(), "ALMA_WHISPER_MODULE="+module)
	if w.disableGPU {
		cmd.Env = append(cmd.Env, "ALMA_WHISPER_CPU=1")
	} else if os.Getenv("ALMA_WHISPER_CPU") != "1" && os.Getenv("ALMA_WHISPER_NO_GPU") != "1" {
		if !w.cardAsked {
			w.cardAsked = true
			w.card = spPickCard(w.ctx, node, module)
		}
		if w.card != "" {
			cmd.Env = append(cmd.Env, spCardEnv+"="+w.card, "ALMA_WHISPER_PICKED=1")
		}
	}
	gd1HideConsole(cmd) // the bundled Node is a console program: no window for it
	cmd.Stderr = &spLogWriter{}
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("Whisper not available: %w", err)
	}
	w.cmd, w.stdin, w.stdout = cmd, in, bufio.NewReaderSize(out, 64<<10)
	return nil
}

// stop kills the helper; the next request starts another.
func (w *spNodeWhisper) stop() {
	if w.cmd == nil {
		return
	}
	w.stdin.Close()
	if w.cmd.Process != nil {
		_ = w.cmd.Process.Kill()
	}
	_ = w.cmd.Wait()
	w.cmd, w.stdin, w.stdout = nil, nil, nil
}

func (w *spNodeWhisper) call(req map[string]any, timeout time.Duration) (json.RawMessage, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.start(); err != nil {
		return nil, err
	}
	var timedOut atomic.Bool
	if timeout > 0 {
		// Killing the helper ends the read below; the next request starts
		// another.
		proc, kind := w.cmd.Process, req["type"]
		t := time.AfterFunc(timeout, func() {
			log.Printf("whisper: %v request ran past %v; stopping the helper", kind, timeout)
			timedOut.Store(true)
			_ = proc.Kill()
		})
		defer t.Stop()
	}
	w.nextID++
	req["id"] = w.nextID
	b, _ := json.Marshal(req)
	if _, err := w.stdin.Write(append(b, '\n')); err != nil {
		w.stop()
		return nil, spErrWorkerExited
	}
	for {
		line, err := w.stdout.ReadString('\n')
		if err != nil {
			w.stop()
			if timedOut.Load() {
				return nil, spErrTimeout()
			}
			return nil, spErrWorkerExited
		}
		s, ok := strings.CutPrefix(line, spMarker)
		if !ok {
			continue // whisper.cpp's own output
		}
		var r struct {
			ID    int             `json:"id"`
			OK    bool            `json:"ok"`
			Value json.RawMessage `json:"value"`
			Error string          `json:"error"`
		}
		if json.Unmarshal([]byte(s), &r) != nil || r.ID != w.nextID {
			continue
		}
		if !r.OK {
			if r.Error == "" {
				r.Error = "whisper worker request failed"
			}
			return nil, errors.New(r.Error)
		}
		return r.Value, nil
	}
}

func (w *spNodeWhisper) Init(path string) error {
	w.mu.Lock()
	w.lastModel = path
	w.mu.Unlock()
	for {
		_, err := w.call(map[string]any{"type": "init", "filePath": path}, 0)
		if !errors.Is(err, spErrWorkerExited) || !w.stepDown("init") {
			return err
		}
	}
}

func (w *spNodeWhisper) Transcribe(wav []byte, language string) (string, error) {
	language = strings.TrimSpace(language)
	encoded := base64.StdEncoding.EncodeToString(wav)
	threads := spThreads()
	timeout := spTranscribeTimeout(wav)
	w.mu.Lock()
	model := w.lastModel
	w.mu.Unlock()
	for {
		v, err := w.call(map[string]any{"type": "transcribe", "wav": encoded, "language": language, "threads": threads}, timeout)
		if errors.Is(err, spErrWorkerExited) && model != "" && w.stepDown("transcription") {
			if err := w.Init(model); err != nil {
				return "", err
			}
			continue
		}
		if err != nil {
			return "", err
		}
		var s string
		_ = json.Unmarshal(v, &s)
		return s, nil
	}
}

func (w *spNodeWhisper) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stop()
}

// spFindWhisper finds Node and @fugood/whisper.node:
//   - ALMA_WHISPER_NODE and ALMA_WHISPER_MODULE;
//   - the bundled alma-server's runtime/node and lib/node_modules, next to
//     the executable (Contents/Resources/alma-server on macOS);
//   - node on PATH, with node_modules found walking up from the working
//     directory or the executable (a development checkout).
func spFindWhisper() (node, module string) {
	node, module = os.Getenv("ALMA_WHISPER_NODE"), os.Getenv("ALMA_WHISPER_MODULE")
	exe, _ := os.Executable()
	dir := filepath.Dir(exe)
	pkg := filepath.Join("@fugood", "whisper.node")
	nodeName := "node"
	if runtime.GOOS == "windows" {
		nodeName = "node.exe"
	}
	for _, root := range []string{
		filepath.Join(dir, "..", "Resources", "alma-server"),
		filepath.Join(dir, "alma-server"),
	} {
		m := filepath.Join(root, "lib", "node_modules", pkg)
		if _, err := os.Stat(filepath.Join(m, "package.json")); err != nil {
			continue
		}
		if module == "" {
			module = m
		}
		if n := filepath.Join(root, "runtime", nodeName); node == "" && spIsFile(n) {
			node = n
		}
	}
	if module == "" {
		wd, _ := os.Getwd()
		for _, start := range []string{wd, dir} {
			for d := start; d != "" && module == ""; d = filepath.Dir(d) {
				m := filepath.Join(d, "node_modules", pkg)
				if spIsFile(filepath.Join(m, "package.json")) {
					module = m
				}
				if filepath.Dir(d) == d {
					break
				}
			}
		}
	}
	if node == "" {
		node, _ = exec.LookPath("node")
	}
	return node, module
}

func spIsFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// spModelPath is getModelPath: <modelsDir>/ggml-<id>.bin.
func spModelPath(dir, id string) string { return filepath.Join(dir, "ggml-"+id+".bin") }
