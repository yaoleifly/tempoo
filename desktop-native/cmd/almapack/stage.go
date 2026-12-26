package main

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/nupdate"
)

// The packages the server bundle loads at runtime, as
// scripts/build-server-package.ts lists them (RUNTIME_PACKAGES), which is
// read when present so the two stay one list.
var defaultRuntimePackages = []string{
	"better-sqlite3", "node-pty", "@napi-rs/canvas", "jieba-wasm", "font-list",
	"ws", "turndown", "turndown-plugin-gfm", "discord.js", "sqlite-vec",
	"bufferutil", "utf-8-validate", "@huggingface/transformers",
	"@mozilla/readability",
}

// transformersCheck loads @huggingface/transformers and the natives it
// brings (onnxruntime-node, sharp), which local memory embeddings import.
const transformersCheck = "require('onnxruntime-node').listSupportedBackends();require('sharp');import('@huggingface/transformers').then(m=>{if(typeof m.pipeline!=='function')throw new Error('no pipeline export');console.log('transformers ok')}).catch(e=>{console.error(e);process.exit(1)})"

// What proves the natives load under the bundled Node, as the server
// package script checks.
// ptyCheck opens a real pty: requiring node-pty succeeds even when its
// spawn-helper cannot run, and every terminal then fails with
// "posix_spawnp failed".
const ptyCheck = "const p=require('node-pty').spawn('/bin/sh',['-c','exit 7'],{});p.onExit(e=>{if(e.exitCode!==7){console.error('pty exit',e);process.exit(1)}console.log('pty ok')})"

const loadCheck = "const D=require('better-sqlite3');new D(':memory:').prepare('select 1').get();require('node-pty');require('@napi-rs/canvas');require('sqlite-vec').getLoadablePath();console.log('natives ok: node '+process.version+', abi '+process.versions.modules)"

const whisperPkg = "@fugood/whisper.node"

// whisperCheck loads whisper.node's default binding the way the speech helper's
// initWhisper does.
const whisperCheck = "require('@fugood/whisper.node').loadWhisperModule().then(()=>console.log('whisper.node ok'),e=>{console.error(e);process.exit(1)})"

// whisperVulkanCheck exercises whisper.node's Vulkan variant on Windows: loads
// -vulkan when vulkan-1.dll is present, and proves automatic fallback to the
// default CPU package on headless runners without a Vulkan runtime.
const whisperVulkanCheck = "require('@fugood/whisper.node').loadWhisperModule('vulkan').then(()=>console.log('whisper.node vulkan/fallback ok'),e=>{console.error(e);process.exit(1)})"

// whisperPlatformPkg is whisper.node's default build for the target.
func (p *packer) whisperPlatformPkg() string {
	platform := map[string]string{"darwin": "darwin", "windows": "win32", "linux": "linux"}[p.goos]
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[p.goarch]
	return "@fugood/node-whisper-" + platform + "-" + arch
}

// whisperVulkanPkg is whisper.node's Vulkan GPU build when the target ships
// one. Windows ships -vulkan alongside the default CPU build for GPU
// acceleration across Intel Arc/Xe, AMD, and NVIDIA GPUs (with automatic CPU
// fallback when Vulkan is absent or fails to initialize). macOS already ships
// Metal in its default build, and Linux x64 ships the AVX2 CPU build.
func (p *packer) whisperVulkanPkg() string {
	if p.goos != "windows" {
		return ""
	}
	return p.whisperPlatformPkg() + "-vulkan"
}

// pruneWhisperVariants drops unused whisper.node builds that npm installs as
// optional dependencies: CUDA (110-165 MB) and browser WASM (9 MB) everywhere,
// and Vulkan (50 MB) on non-Windows targets. Windows keeps its -vulkan build.
func pruneWhisperVariants(nm, goos string) {
	os.RemoveAll(filepath.Join(nm, "@fugood", "node-whisper-wasm"))
	sufs := []string{"-cuda"}
	if goos != "windows" {
		sufs = append(sufs, "-vulkan")
	}
	for _, suf := range sufs {
		matches, _ := filepath.Glob(filepath.Join(nm, "@fugood", "node-whisper-*"+suf))
		for _, m := range matches {
			os.RemoveAll(m)
		}
	}
}

// whisperSelectJS is node-whisper-linux-x64's entry when almapack adds the
// AVX2 build: that one on CPUs that have AVX2, FMA and F16C, the prebuilt one
// (generic x86-64) elsewhere. ALMA_WHISPER_GENERIC=1 forces the prebuilt.
const whisperSelectJS = `// Added by almapack (cmd/almapack/stage.go, whisperAddFast).
let fast = false;
try {
	const info = require('fs').readFileSync('/proc/cpuinfo', 'utf8');
	fast = ['avx2', 'fma', 'f16c'].every(f => new RegExp('\\b' + f + '\\b').test(info));
} catch {}
if (process.env.ALMA_WHISPER_GENERIC === '1') fast = false;
module.exports = require(fast ? './index-avx2.node' : './index-generic.node');
`

// whisperAddFast puts a faster whisper.node build next to the prebuilt
// linux/x64 one: ALMA_WHISPER_BINARY, from
// scripts/build-whisper-node-linux.sh. The prebuilt runs whisper.cpp on one
// thread, so a short dictation took half a minute and a long one minutes
// (Discord: tangcuyu); the AVX2 build with ggml's thread pool is 5-7x
// faster. The package's main becomes whisperSelectJS.
func (p *packer) whisperAddFast(nm string) error {
	bin := os.Getenv("ALMA_WHISPER_BINARY")
	if bin == "" {
		return nil
	}
	if p.goos != "linux" || p.goarch != "amd64" {
		logf("ALMA_WHISPER_BINARY ignored: it is for linux/amd64, not %s/%s", p.goos, p.goarch)
		return nil
	}
	dir := filepath.Join(nm, filepath.FromSlash(p.whisperPlatformPkg()))
	pjPath := filepath.Join(dir, "package.json")
	b, err := os.ReadFile(pjPath)
	if err != nil {
		return fmt.Errorf("whisper AVX2 build: %w", err)
	}
	var pj map[string]any
	if err := json.Unmarshal(b, &pj); err != nil {
		return fmt.Errorf("whisper AVX2 build: %s: %w", pjPath, err)
	}
	if pj["main"] != "index.node" {
		return fmt.Errorf("whisper AVX2 build: %s's main is %v, not index.node", pjPath, pj["main"])
	}
	if err := os.Rename(filepath.Join(dir, "index.node"), filepath.Join(dir, "index-generic.node")); err != nil {
		return err
	}
	if err := copyFile(bin, filepath.Join(dir, "index-avx2.node"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "select.js"), []byte(whisperSelectJS), 0o644); err != nil {
		return err
	}
	pj["main"] = "select.js"
	out, _ := json.MarshalIndent(pj, "", "  ")
	logf("whisper.node: added the AVX2 build %s", bin)
	return os.WriteFile(pjPath, append(out, '\n'), 0o644)
}

// ensureServer makes sure the repo has its headless server bundle.
func (p *packer) ensureServer() error {
	if patched, err := p.x4PatchedServer(); patched || err != nil { // x4_serverpatch.go
		return err
	}
	mjs := filepath.Join(p.repo, "bin", "server.mjs")
	if p.serverBuilt(mjs) && !p.rebuildServer {
		return nil
	}
	if !exists(filepath.Join(p.repo, "scripts", "build-server.ts")) {
		return fmt.Errorf("%s is not the Alma repo (no scripts/build-server.ts); pass -repo", p.repo)
	}
	logf("pnpm build:server in %s", p.repo)
	return command(p.repo, nil, "pnpm", "build:server")
}

func (p *packer) runtimePackages() []string {
	b, err := os.ReadFile(filepath.Join(p.repo, "scripts", "build-server-package.ts"))
	if err != nil {
		return defaultRuntimePackages
	}
	s := string(b)
	i := strings.Index(s, "const RUNTIME_PACKAGES = [")
	if i < 0 {
		return defaultRuntimePackages
	}
	s = s[i:]
	if j := strings.Index(s, "];"); j >= 0 {
		s = s[:j]
	}
	var pkgs []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "//") {
			continue
		}
		for _, m := range regexp.MustCompile(`'([^']+)'`).FindAllStringSubmatch(line, -1) {
			pkgs = append(pkgs, m[1])
		}
	}
	if len(pkgs) == 0 {
		return defaultRuntimePackages
	}
	return pkgs
}

// defaultServerWorkers are the worker bundles scripts/build-server.ts
// writes into bin/ beside server.mjs; serverWorkers reads their list,
// scripts/server-workers.ts, when present so the two stay one list.
var defaultServerWorkers = []string{
	"messageScan.worker.js",
	"embedding.worker.js",
	"whisper.worker.js",
	"jpegEncoder.worker.js",
	"presentationCompiler.worker.js",
	"presentationRenderer.worker.js",
	"presentationMaterialExtractor.worker.js",
}

var serverWorkerOutfile = regexp.MustCompile(`'bin/([A-Za-z0-9_.-]+\.worker\.js)'`)

func (p *packer) serverWorkers() []string {
	b, err := os.ReadFile(filepath.Join(p.repo, "scripts", "server-workers.ts"))
	if err != nil {
		return defaultServerWorkers
	}
	var names []string
	for _, m := range serverWorkerOutfile.FindAllStringSubmatch(string(b), -1) {
		if !slices.Contains(names, m[1]) {
			names = append(names, m[1])
		}
	}
	if len(names) == 0 {
		return defaultServerWorkers
	}
	return names
}

// serverBuilt reports whether mjs and the worker bundles beside it are
// there: a bin/ from before build-server.ts wrote a worker is built again.
func (p *packer) serverBuilt(mjs string) bool {
	if !exists(mjs) {
		return false
	}
	for _, name := range p.serverWorkers() {
		if !exists(filepath.Join(filepath.Dir(mjs), name)) {
			return false
		}
	}
	return true
}

// stageServerWorkers copies the worker bundles the server starts from
// beside server.mjs. One left out sends its work to the server's main
// thread, as every native build from 0.4.956 to 0.4.1190 did with local
// embeddings ("[LocalEmbedding] Worker unavailable (Cannot find module
// …/lib/embedding.worker.js)") and the message scans, or fails the feature
// outright, as the presentation tools and local Whisper did.
func (p *packer) stageServerWorkers(lib string) error {
	for _, name := range p.serverWorkers() {
		src := filepath.Join(filepath.Dir(p.x4ServerMJS()), name)
		if !exists(src) {
			return fmt.Errorf("%s is missing: pnpm build:server writes it beside server.mjs (pass -rebuild-server)", src)
		}
		if err := copyFile(src, filepath.Join(lib, name), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// pkgVersion is the version of pkg the repo has installed, else the range
// its package.json asks for.
func (p *packer) pkgVersion(pkg string, manifest map[string]string) (string, error) {
	if b, err := os.ReadFile(filepath.Join(p.repo, "node_modules", pkg, "package.json")); err == nil {
		var m struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(b, &m) == nil && m.Version != "" {
			return m.Version, nil
		}
	}
	if v := manifest[pkg]; v != "" {
		return v, nil
	}
	return "", fmt.Errorf("%s is neither installed in %s nor in its package.json", pkg, p.repo)
}

func (p *packer) repoDependencies() map[string]string {
	deps := map[string]string{}
	b, err := os.ReadFile(filepath.Join(p.repo, "package.json"))
	if err != nil {
		return deps
	}
	var m struct {
		Dependencies         map[string]string `json:"dependencies"`
		DevDependencies      map[string]string `json:"devDependencies"`
		OptionalDependencies map[string]string `json:"optionalDependencies"`
	}
	json.Unmarshal(b, &m)
	for _, d := range []map[string]string{m.DevDependencies, m.OptionalDependencies, m.Dependencies} {
		for k, v := range d {
			deps[k] = v
		}
	}
	return deps
}

func (p *packer) native() bool { return p.goos == runtime.GOOS && p.goarch == runtime.GOARCH }

// nodeBinary is the Node runtime to bundle.
func (p *packer) nodeBinary() (string, error) {
	n := p.node
	if n == "" {
		if !p.native() {
			return "", fmt.Errorf("packaging %s/%s on %s/%s needs -node: a Node binary for the target", p.goos, p.goarch, runtime.GOOS, runtime.GOARCH)
		}
		var err error
		if n, err = exec.LookPath("node"); err != nil {
			return "", fmt.Errorf("no node on PATH; pass -node")
		}
	}
	n = expandHome(n)
	if real, err := filepath.EvalSymlinks(n); err == nil {
		n = real
	}
	return filepath.Abs(n)
}

// npmFor is how to run the npm that ships with node.
func npmFor(node string) []string {
	dir := filepath.Dir(node)
	for _, cli := range []string{
		filepath.Join(dir, "..", "lib", "node_modules", "npm", "bin", "npm-cli.js"),
		filepath.Join(dir, "node_modules", "npm", "bin", "npm-cli.js"),
	} {
		if exists(cli) {
			return []string{node, cli}
		}
	}
	return []string{"npm"}
}

// stage writes the mygo project of this build: mygo.json, and the
// resources of the target with the backend in them.
func (p *packer) stage() error {
	target := p.goos + "-" + p.goarch
	p.proj = filepath.Join(p.wt, "build", ".pack", target)
	if err := os.RemoveAll(p.proj); err != nil {
		return err
	}
	res := filepath.Join(p.proj, "resources", target)
	srv := filepath.Join(res, "alma-server")
	if err := os.MkdirAll(srv, 0o755); err != nil {
		return err
	}

	// Runtime.
	node, err := p.nodeBinary()
	if err != nil {
		return err
	}
	nodeName := "node"
	if p.goos == "windows" {
		nodeName = "node.exe"
	}
	if err := copyFile(node, filepath.Join(srv, "runtime", nodeName), 0o755); err != nil {
		return err
	}
	if err := p.z1Runtime(filepath.Join(srv, "runtime"), nodeName); err != nil { // z1_electron.go: alma-server
		return err
	}
	if err := p.fa6SignServer(filepath.Join(res, filepath.FromSlash(z1RuntimeRel(p.goos)))); err != nil { // fa6_win.go
		return err
	}
	if err := p.gs1Stage(res); err != nil { // gs1_goserver.go: the Go server in front of Node
		return err
	}
	if err := p.ws1Stage(res); err != nil { // ws1_almascreen.go: the Alma Screen service (Windows)
		return err
	}
	nodeVersion, abi := "", ""
	if p.native() {
		if nodeVersion, err = output("", node, "-p", "process.version"); err != nil {
			return err
		}
		abi, _ = output("", node, "-p", "process.versions.modules")
	} else if v := p.m12.nodeVersion; v != "" { // m12_macos12.go: fetched for the target
		nodeVersion, abi = "v"+v, m12NodeABI[m12Major(v)]
	}
	logf("Bundling Node %s (ABI %s) from %s", nodeVersion, abi, node)

	// Server bundle and its runtime packages.
	lib := filepath.Join(srv, "lib")
	if err := copyFile(p.x4ServerMJS(), filepath.Join(lib, "server.mjs"), 0o644); err != nil {
		return err
	}
	if tui := filepath.Join(p.repo, "bin", "tui.mjs"); exists(tui) {
		copyFile(tui, filepath.Join(lib, "tui.mjs"), 0o644)
	}
	if err := p.stageServerWorkers(lib); err != nil {
		return err
	}
	manifest := p.repoDependencies()
	deps := map[string]string{}
	for _, pkg := range p.runtimePackages() {
		v, err := p.pkgVersion(pkg, manifest)
		if err != nil {
			return err
		}
		deps[pkg] = v
	}
	// Speech input (internal/app/speech_whisper.go) runs
	// @fugood/whisper.node under this Node from lib/node_modules: the
	// binding, its default build for the target, and (on Windows) its Vulkan
	// GPU build with safe runtime fallback to the CPU build. whisper.node
	// pins its platform packages to its own version.
	wv, err := p.pkgVersion(whisperPkg, manifest)
	if err != nil {
		return fmt.Errorf("speech input: %w", err)
	}
	deps[whisperPkg], deps[p.whisperPlatformPkg()] = wv, wv
	if vk := p.whisperVulkanPkg(); vk != "" {
		deps[vk] = wv
	}
	pj, _ := json.MarshalIndent(map[string]any{"name": "alma-server-runtime", "version": p.version, "private": true, "dependencies": deps}, "", "  ")
	if err := os.WriteFile(filepath.Join(lib, "package.json"), append(pj, '\n'), 0o644); err != nil {
		return err
	}
	installArgs := []string{"install", "--omit=dev", "--no-audit", "--no-fund", "--no-package-lock", "--loglevel=error"}
	// onnxruntime-node's postinstall otherwise downloads its CUDA provider
	// on linux/x64.
	env := []string{"ONNXRUNTIME_NODE_INSTALL_CUDA=skip"}
	npm := npmFor(node)
	if p.native() {
		// npm runs install scripts with `node` from PATH: the bundled one.
		env = append(env, "PATH="+filepath.Dir(node)+string(os.PathListSeparator)+os.Getenv("PATH"))
	} else {
		// The target's node does not run here: the host's npm installs the
		// target's prebuilt binaries (prebuild-install and node-gyp-build
		// read these). A module that must compile cannot be cross built,
		// and the load check below cannot run.
		host, err := exec.LookPath("node")
		if err != nil {
			return fmt.Errorf("cross packaging needs node on PATH to run npm")
		}
		npm = npmFor(host)
		platform := map[string]string{"darwin": "darwin", "windows": "win32", "linux": "linux"}[p.goos]
		arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[p.goarch]
		installArgs = append(installArgs, "--os="+platform, "--cpu="+arch)
		installArgs = append(installArgs, "--force") // k2: npm refuses a named dependency of another cpu (whisper's platform package) without it
		env = append(env, "npm_config_platform="+platform, "npm_config_arch="+arch)
		if nodeVersion != "" {
			// m12: prebuild-install picks the ABI of the Node that runs it
			// (the host's) unless told the target's; better-sqlite3 would
			// then load nowhere when the two differ.
			env = append(env, "npm_config_target="+strings.TrimPrefix(nodeVersion, "v"), "npm_config_runtime=node")
		}
	}
	npmBin, npmArgs := npm[0], append(npm[1:len(npm):len(npm)], installArgs...)
	logf("npm install %s", strings.Join(sortedPairs(deps), " "))
	if err := command(lib, env, npmBin, npmArgs...); err != nil {
		return err
	}
	// The install manifest goes; what stays tells Node the worker bundles
	// are ESM, as in the server package (scripts/build-server-package.ts).
	if err := os.WriteFile(filepath.Join(lib, "package.json"), []byte("{ \"type\": \"module\" }\n"), 0o644); err != nil {
		return err
	}
	pruneWhisperVariants(filepath.Join(lib, "node_modules"), p.goos)
	if vk := p.whisperVulkanPkg(); vk != "" {
		vkAddon := filepath.Join(lib, "node_modules", filepath.FromSlash(vk), "index.node")
		if !exists(vkAddon) {
			return fmt.Errorf("%s is missing after npm install (%s)", vk, vkAddon)
		}
	}
	if err := p.whisperAddFast(filepath.Join(lib, "node_modules")); err != nil {
		return err
	}
	if err := ptyHelpersExecutable(filepath.Join(lib, "node_modules")); err != nil {
		return err
	}
	if p.native() {
		if err := command(lib, nil, node, "-e", loadCheck); err != nil {
			return fmt.Errorf("native modules do not load under the bundled Node: %w", err)
		}
		if p.goos != "windows" {
			if err := command(lib, nil, node, "-e", ptyCheck); err != nil {
				return fmt.Errorf("node-pty cannot start a terminal: %w", err)
			}
		}
		if err := command(lib, nil, node, "-e", whisperCheck); err != nil {
			return fmt.Errorf("%s does not load under the bundled Node: %w", whisperPkg, err)
		}
		if p.whisperVulkanPkg() != "" {
			if err := command(lib, nil, node, "-e", whisperVulkanCheck); err != nil {
				return fmt.Errorf("%s vulkan/fallback check failed under the bundled Node: %w", whisperPkg, err)
			}
		}
		if os.Getenv("ALMA_WHISPER_BINARY") != "" && p.goos == "linux" && p.goarch == "amd64" {
			// whisperAddFast: the prebuilt build stays the one CPUs without AVX2 load.
			if err := command(lib, []string{"ALMA_WHISPER_GENERIC=1"}, node, "-e", whisperCheck); err != nil {
				return fmt.Errorf("%s's prebuilt build does not load: %w", whisperPkg, err)
			}
		}
	} else {
		logf("Not checking the natives load: %s/%s does not run here", p.goos, p.goarch)
	}
	pruneNodeModules(filepath.Join(lib, "node_modules"), p.goos, p.goarch)
	if p.native() {
		// After pruning: the binaries left are the ones the app loads.
		if err := command(lib, nil, node, "-e", loadCheck); err != nil {
			return fmt.Errorf("native modules do not load after pruning: %w", err)
		}
		if err := command(lib, nil, node, "-e", transformersCheck); err != nil {
			return fmt.Errorf("@huggingface/transformers does not load under the bundled Node: %w", err)
		}
	}

	// Resources the server reads, laid out like Electron's Resources dir
	// (ALMA_RESOURCES_PATH points here).
	rs := filepath.Join(srv, "resources")
	optional := func(from, to string) {
		if src := filepath.Join(p.repo, from); exists(src) {
			if err := copyTree(src, filepath.Join(rs, to)); err != nil {
				logf("warning: %s: %v", from, err)
			}
		} else {
			logf("Not bundling %s: not in the repo", from)
		}
	}
	optional("electron/skills/bundled", "bundled-skills")
	optional("bin/alma", "cli/alma")
	optional("bin/tui.mjs", "cli/tui.mjs")
	optional("bin/alma-computer-use-mcp.mjs", "cli/alma-computer-use-mcp.mjs")
	optional("electron/tts", "tts")
	optional("electron/chrome-extension", "chrome-extension")
	optional("public/AppIcons", "AppIcons")
	if err := buildWeb(p.wt, filepath.Join(rs, "web"), p.version); err != nil { // web.go: the Web UI alma-server serves
		return err
	}
	if p.goos == "darwin" {
		// The AlmaComputerUse helper (pnpm build:computer-use): Computer Use
		// and Appshots (internal/asdaemon) find it here.
		optional("computer-use/Alma Computer Use.app", "Alma Computer Use.app")
		if err := p.x4StageMacHelpers(srv); err != nil { // x4_machelpers.go: CalTool, SimTool, HapticTool
			return err
		}
		p.ah1StageActivityHelpers(srv) // ah1_activityhelpers.go: OCR without swiftc
	}
	vendorOS := map[string]string{"darwin": "darwin", "windows": "win32", "linux": "linux"}[p.goos]
	vendorArch := map[string]string{"amd64": "x64", "arm64": "arm64"}[p.goarch]
	for _, tool := range []string{"bun", "uv", "rtk", "lark-cli"} {
		if ok, err := p.k2StageVendor(tool, filepath.Join(rs, tool)); err != nil {
			return err
		} else if ok {
			continue
		}
		optional(filepath.Join("vendor", tool, vendorOS+"-"+vendorArch), tool)
	}
	if err := os.WriteFile(filepath.Join(srv, "VERSION"), []byte(fmt.Sprintf("alma-server %s\nnode %s\nabi %s\nplatform %s/%s\n", p.version, nodeVersion, abi, p.goos, p.goarch)), 0o644); err != nil {
		return err
	}

	// Third-party notices (twemoji's CC-BY attribution and the bundled JS).
	if b, err := os.ReadFile(filepath.Join(p.wt, "THIRD_PARTY_NOTICES.md")); err == nil {
		if err := os.WriteFile(filepath.Join(res, "THIRD_PARTY_NOTICES.md"), b, 0o644); err != nil {
			return err
		}
	} else {
		logf("warning: THIRD_PARTY_NOTICES.md: %v", err)
	}

	// Update feed of the native app.
	if err := os.WriteFile(filepath.Join(res, nupdate.ConfigFile), []byte(nupdate.ConfigText(p.feedURL, p.channel)), 0o644); err != nil {
		return err
	}

	// mygo.json: desktop-native's, with what packaging adds.
	ent := filepath.Join(p.wt, "packaging", "entitlements.mac.plist")
	iconPath := envOr("TEMPOO_APP_ICON", filepath.Join(p.repo, "monk", "icon.png"))
	if !exists(iconPath) {
		iconPath = filepath.Join(p.wt, "resources", "icon.png")
	}
	cfg := map[string]any{
		"name":       envOr("TEMPOO_APP_NAME", "Tempoo"),
		"slug":       envOr("TEMPOO_APP_SLUG", "tempoo"),
		"identifier": envOr("ALMA_NATIVE_IDENTIFIER", "party.monk.tempoo"),
		"version":    p.version,
		"main":       "github.com/yetone/alma/desktop-native",
		"icon":       iconPath,
		"out":        filepath.Join(p.out, "app"),
		"urlSchemes": []string{"tempoo"},
		"macos": map[string]any{
			"minimumSystemVersion": macMinimumSystemVersion, // m12_macos12.go
			"entitlements":         ent,
			// The bundled Node runs JavaScript under the hardened runtime:
			// it needs Electron's JIT and library-validation exemptions.
			"helperEntitlements": map[string]string{z1RuntimeRel("darwin"): ent},
			"infoPlist":          macInfoPlist(),
		},
	}
	// Info.plist keys desktop-native's own mygo.json sets (speech input's
	// NSMicrophoneUsageDescription, ...) win over the defaults above.
	if b, err := os.ReadFile(filepath.Join(p.wt, "mygo.json")); err == nil {
		var own struct {
			MacOS struct {
				InfoPlist map[string]any `json:"infoPlist"`
			} `json:"macos"`
		}
		if json.Unmarshal(b, &own) == nil {
			plist := cfg["macos"].(map[string]any)["infoPlist"].(map[string]any)
			for k, v := range own.MacOS.InfoPlist {
				plist[k] = v
			}
		}
	}
	if p.goos == "windows" {
		icon, err := w11TightIcon(cfg["icon"].(string), p.proj) // w11_icon.go
		if err != nil {
			return err
		}
		cfg["icon"] = icon
	}
	if sc := os.Getenv("ALMA_WIN_SIGN_COMMAND"); sc != "" {
		cfg["windows"] = map[string]any{"signCommand": sc}
	}
	p.k2Config(cfg)
	if err := p.x4Config(cfg); err != nil {
		return err
	}
	if err := p.z1Config(cfg); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return os.WriteFile(filepath.Join(p.proj, "mygo.json"), append(b, '\n'), 0o644)
}

func sortedPairs(m map[string]string) []string {
	var out []string
	for k, v := range m {
		out = append(out, k+"@"+v)
	}
	sort.Strings(out)
	return out
}

// pruneNodeModules drops what the app never loads: native builds of other
// platforms and architectures (each a Mach-O, PE or ELF file to sign or
// ship for nothing), their debug symbols and sources of native modules.
func pruneNodeModules(dir, goos, goarch string) {
	other := map[string][]string{
		"darwin":  {"win32", "linux"},
		"windows": {"darwin", "linux"},
		"linux":   {"darwin", "win32"},
	}[goos]
	// onnxruntime-node carries every target's binaries in
	// bin/napi-v3/<platform>/<arch> (~200 MB) and loads its own by path.
	platform := map[string]string{"darwin": "darwin", "windows": "win32", "linux": "linux"}[goos]
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[goarch]
	ortBin := filepath.Join(dir, "onnxruntime-node", "bin", "napi-v3")
	platforms, _ := os.ReadDir(ortBin)
	for _, pl := range platforms {
		archs, _ := os.ReadDir(filepath.Join(ortBin, pl.Name()))
		for _, a := range archs {
			if pl.Name() != platform || a.Name() != arch {
				os.RemoveAll(filepath.Join(ortBin, pl.Name(), a.Name()))
			}
		}
	}
	// transformers' Node build never loads onnxruntime-web, its browser
	// backend (~90 MB of wasm), nor its own browser builds, wasm (21 MB)
	// and source maps.
	os.RemoveAll(filepath.Join(dir, "onnxruntime-web"))
	tfDist := filepath.Join(dir, "@huggingface", "transformers", "dist")
	files, _ := os.ReadDir(tfDist)
	for _, f := range files {
		if n := f.Name(); !strings.HasPrefix(n, "transformers.node.") || strings.HasSuffix(n, ".map") {
			os.RemoveAll(filepath.Join(tfDist, n))
		}
	}
	// better-sqlite3 loads build/Release/better_sqlite3.node only; its
	// SQLite amalgamation (deps/sqlite3/sqlite3.c, 9 MB), C++ sources and,
	// when it was compiled here, the build's objects are not needed.
	bs := filepath.Join(dir, "better-sqlite3")
	os.RemoveAll(filepath.Join(bs, "deps"))
	os.RemoveAll(filepath.Join(bs, "src"))
	addon := filepath.Join(bs, "build", "Release", "better_sqlite3.node")
	if exists(addon) {
		filepath.WalkDir(filepath.Join(bs, "build"), func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && p != addon {
				os.Remove(p)
			}
			return nil
		})
	}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if !d.IsDir() {
			// Debug symbols (.pdb), source maps (.map), TypeScript declarations,
			// and package docs are never loaded by the Node runtime.
			low := strings.ToLower(name)
			if strings.HasSuffix(low, ".pdb") ||
				strings.HasSuffix(low, ".map") ||
				strings.HasSuffix(low, ".d.ts") ||
				strings.HasSuffix(low, ".d.mts") ||
				strings.HasSuffix(low, ".d.cts") ||
				strings.HasSuffix(low, ".md") ||
				strings.HasSuffix(low, ".markdown") {
				os.Remove(p)
			}
			return nil
		}
		if filepath.Dir(p) == dir && name == "@types" {
			os.RemoveAll(p)
			return filepath.SkipDir
		}
		switch name {
		case "test", "tests", "__tests__", "example", "examples":
			os.RemoveAll(p)
			return filepath.SkipDir
		}
		if filepath.Base(filepath.Dir(p)) == "prebuilds" && prebuildIsOther(name, platform, arch, other) {
			os.RemoveAll(p)
			return filepath.SkipDir
		}
		return nil
	})
}

// prebuildIsOther tells a prebuilds/<platform>-<arch> directory (prebuildify's
// layout, which node-pty loads as prebuilds/process.platform-process.arch)
// of another platform, or of the target's platform for other architectures
// only ("darwin-x64+arm64" serves both). Names it cannot read are kept.
func prebuildIsOther(name, platform, arch string, other []string) bool {
	for _, o := range other {
		if strings.HasPrefix(name, o+"-") {
			return true
		}
	}
	archs, ok := strings.CutPrefix(name, platform+"-")
	if !ok || arch == "" {
		return false
	}
	known := map[string]bool{"x64": true, "arm64": true, "ia32": true, "arm": true}
	for _, a := range strings.Split(archs, "+") {
		if a == arch || !known[a] {
			return false
		}
	}
	return true
}

func copyFile(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// copyTree copies a file or a directory, following symlinks (as the server
// package script does).
func copyTree(src, dst string) error {
	st, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return copyFile(src, dst, st.Mode().Perm())
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, rel)
		info, err := os.Stat(p)
		if err != nil {
			return nil // a dangling link
		}
		if info.IsDir() {
			if d.Type()&fs.ModeSymlink != 0 {
				return copyTree(p, to)
			}
			return os.MkdirAll(to, 0o755)
		}
		if d.Name() == ".DS_Store" {
			return nil
		}
		return copyFile(p, to, info.Mode().Perm())
	})
}

// ptyHelpersExecutable gives node-pty's spawn-helper its exec bit. The
// npm tarball (1.1.0-beta43) carries prebuilds/darwin-*/spawn-helper as
// 0644, and node-pty exec()s it for every terminal.
func ptyHelpersExecutable(nodeModules string) error {
	matches, _ := filepath.Glob(filepath.Join(nodeModules, "node-pty", "prebuilds", "*", "spawn-helper"))
	if m, _ := filepath.Glob(filepath.Join(nodeModules, "node-pty", "build", "Release", "spawn-helper")); len(m) > 0 {
		matches = append(matches, m...)
	}
	for _, f := range matches {
		if err := os.Chmod(f, 0o755); err != nil {
			return fmt.Errorf("node-pty spawn-helper: %w", err)
		}
	}
	return nil
}

// macDocumentTypes declares Finder "Open With -> Alma" and Dock-drop support
// for folders and files. LSHandlerRank MUST remain "Alternate" so Alma never
// takes over default file associations.
func macDocumentTypes() []any {
	return []any{
		map[string]any{
			"CFBundleTypeName":   "Folder",
			"CFBundleTypeRole":   "Viewer",
			"LSHandlerRank":      "Alternate",
			"LSItemContentTypes": []any{"public.folder"},
		},
		map[string]any{
			"CFBundleTypeName":   "File",
			"CFBundleTypeRole":   "Viewer",
			"LSHandlerRank":      "Alternate",
			"LSItemContentTypes": []any{"public.data"},
		},
	}
}

func macInfoPlist() map[string]any {
	appName := envOr("TEMPOO_APP_NAME", "Tempoo")
	return map[string]any{
		"NSMicrophoneUsageDescription":          appName + " needs access to the microphone for speech-to-text transcription using Whisper.",
		"NSCalendarsUsageDescription":           appName + " needs access to your calendars to query and manage events.",
		"NSCalendarsFullAccessUsageDescription": appName + " needs full access to your calendars to query and manage events.",
		"LSApplicationCategoryType":             "public.app-category.productivity",
		// The built-in browser opens what the user types, plain http
		// included: App Transport Security let WKWebView reach http
		// on private LAN addresses only, and refused a Tailscale
		// 100.x one with -1022 (Discord: soulz). Web content only;
		// the app's own connections keep ATS.
		"NSAppTransportSecurity": map[string]any{
			"NSAllowsArbitraryLoadsInWebContent": true,
			"NSAllowsLocalNetworking":            true,
		},
		"CFBundleDocumentTypes": macDocumentTypes(),
	}
}
