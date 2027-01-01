package autopilot

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// LLMAskFn calls Alma's configured LLM for structured verification design.
type LLMAskFn func(ctx context.Context, systemPrompt, userPrompt string) (string, error)

// RepoSignals summarizes real build, test, and CI metadata discovered in a repo.
type RepoSignals struct {
	RootEntries    []string          `json:"rootEntries,omitempty"`
	SubModules     []string          `json:"subModules,omitempty"`
	PackageManager string            `json:"packageManager,omitempty"`
	PackageScripts map[string]string `json:"packageScripts,omitempty"`
	MakeTargets    []string          `json:"makeTargets,omitempty"`
	CICommands     []string          `json:"ciCommands,omitempty"`
	HasProgramMD   bool              `json:"hasProgramMd,omitempty"`
	ProgramSnippet string            `json:"programSnippet,omitempty"`
}

// ResolveVerifyInput configures LLM-driven automatic verification selection.
type ResolveVerifyInput struct {
	Dir       string
	Goal      string // optional user natural-language acceptance criteria
	CardTitle string
	CardBody  string
	Ask       LLMAskFn
	DryRun    bool
}

// ResolveVerifyResult describes the locked verification spec and how it was chosen.
type ResolveVerifyResult struct {
	Verify           VerifySpec     `json:"verify"`
	Presets          []VerifyPreset `json:"presets"`
	Source           string         `json:"source"` // "llm" | "llm-repaired" | "preset" | "review-fallback"
	DryRunRan        bool           `json:"dryRunRan"`
	DryRunExit       int            `json:"dryRunExit"`
	DryRunDurationMs int64          `json:"dryRunDurationMs"`
	DryRunTail       string         `json:"dryRunTail,omitempty"`
	Repaired         bool           `json:"repaired,omitempty"`
}

var skipScanDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "target": true,
	"dist": true, "build": true, ".next": true, ".venv": true, "venv": true,
	"__pycache__": true, ".idea": true, ".vscode": true, ".gradle": true,
}

var makeTargetRe = regexp.MustCompile(`^([A-Za-z0-9_.-]+)\s*:`)

// CollectRepoSignals inspects dir (fast, bounded, depth <= 1) to gather real scripts,
// monorepo modules, Makefile targets, and CI commands.
func CollectRepoSignals(dir string) RepoSignals {
	var sig RepoSignals
	if strings.TrimSpace(dir) == "" {
		return sig
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return sig
	}
	has := func(rel string) bool {
		_, e := os.Stat(filepath.Join(dir, rel))
		return e == nil
	}

	var subDirs []string
	for _, e := range entries {
		name := e.Name()
		if len(sig.RootEntries) < 40 {
			if e.IsDir() {
				sig.RootEntries = append(sig.RootEntries, name+"/")
			} else {
				sig.RootEntries = append(sig.RootEntries, name)
			}
		}
		if e.IsDir() && !skipScanDirs[name] && !strings.HasPrefix(name, ".") {
			subDirs = append(subDirs, name)
		}
	}

	// Package manager + real package.json scripts.
	if has("package.json") {
		switch {
		case has("pnpm-lock.yaml"):
			sig.PackageManager = "pnpm"
		case has("bun.lock") || has("bun.lockb"):
			sig.PackageManager = "bun"
		case has("yarn.lock"):
			sig.PackageManager = "yarn"
		default:
			sig.PackageManager = "npm"
		}
		if raw, rerr := os.ReadFile(filepath.Join(dir, "package.json")); rerr == nil {
			var pkg struct {
				Scripts map[string]string `json:"scripts"`
			}
			if json.Unmarshal(raw, &pkg) == nil && len(pkg.Scripts) > 0 {
				sig.PackageScripts = pkg.Scripts
			}
		}
	}

	// Makefile / justfile targets.
	for _, mf := range []string{"Makefile", "makefile", "justfile", "Justfile"} {
		if raw, rerr := os.ReadFile(filepath.Join(dir, mf)); rerr == nil {
			seen := map[string]bool{}
			for _, line := range strings.Split(string(raw), "\n") {
				m := makeTargetRe.FindStringSubmatch(line)
				if len(m) == 2 && !strings.HasPrefix(m[1], ".") && !seen[m[1]] {
					seen[m[1]] = true
					sig.MakeTargets = append(sig.MakeTargets, m[1])
					if len(sig.MakeTargets) >= 24 {
						break
					}
				}
			}
			break
		}
	}

	// Monorepo depth-1 module discovery (go.mod, Cargo.toml, pyproject.toml, package.json, gradlew, Package.swift).
	markers := []string{"go.mod", "Cargo.toml", "pyproject.toml", "package.json", "gradlew", "Package.swift"}
	for _, sd := range subDirs {
		for _, mk := range markers {
			if has(filepath.Join(sd, mk)) {
				sig.SubModules = append(sig.SubModules, sd+"/"+mk)
			}
		}
		if len(sig.SubModules) >= 16 {
			break
		}
	}

	// CI workflow run lines (first 3 workflow files).
	wfDir := filepath.Join(dir, ".github", "workflows")
	if wfs, werr := os.ReadDir(wfDir); werr == nil {
		count := 0
		for _, wf := range wfs {
			if wf.IsDir() || (!strings.HasSuffix(wf.Name(), ".yml") && !strings.HasSuffix(wf.Name(), ".yaml")) {
				continue
			}
			raw, rerr := os.ReadFile(filepath.Join(wfDir, wf.Name()))
			if rerr != nil {
				continue
			}
			for _, line := range strings.Split(string(raw), "\n") {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "- ") {
					trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
				}
				if !strings.HasPrefix(trimmed, "run:") {
					continue
				}
				cmd := strings.TrimSpace(strings.TrimPrefix(trimmed, "run:"))
				cmd = strings.Trim(cmd, `"'`)
				if cmd == "" || cmd == "|" || cmd == ">" || len(cmd) > 120 {
					continue
				}
				low := strings.ToLower(cmd)
				if strings.Contains(low, "test") || strings.Contains(low, "check") || strings.Contains(low, "build") || strings.Contains(low, "lint") || strings.Contains(low, "bench") || strings.Contains(low, "pytest") {
					sig.CICommands = append(sig.CICommands, cmd)
					if len(sig.CICommands) >= 12 {
						break
					}
				}
			}
			count++
			if count >= 3 || len(sig.CICommands) >= 12 {
				break
			}
		}
	}

	if has("program.md") {
		if raw, rerr := os.ReadFile(filepath.Join(dir, "program.md")); rerr == nil {
			sig.HasProgramMD = true
			s := string(raw)
			if len(s) > 1200 {
				s = s[:1200]
			}
			sig.ProgramSnippet = s
		}
	}

	return sig
}

// DetectVerifyPresets inspects a project directory using real scripts, monorepo sub-modules,
// Makefiles, and program.md to suggest accurate, ready-to-use verification commands.
func DetectVerifyPresets(dir string) []VerifyPreset {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	has := func(rel string) bool {
		_, err := os.Stat(filepath.Join(dir, rel))
		return err == nil
	}
	sig := CollectRepoSignals(dir)
	var out []VerifyPreset
	seenCmd := map[string]bool{}
	add := func(pr VerifyPreset) {
		key := pr.Verify.Cwd + "|" + pr.Verify.Command
		if pr.Verify.Command == "" || seenCmd[key] {
			return
		}
		seenCmd[key] = true
		out = append(out, pr)
	}

	if sig.HasProgramMD {
		if v, _, title := ParseProgramMD(sig.ProgramSnippet); v != nil {
			add(VerifyPreset{
				ID:          "program-md",
				Label:       "program.md (" + title + ")",
				Description: v.Command,
				Verify:      *v,
			})
		}
	}

	if has("go.mod") {
		add(VerifyPreset{
			ID:          "go-test",
			Label:       "Go tests",
			Description: "go test ./...",
			Verify:      VerifySpec{Command: "go test ./...", TimeoutSec: DefaultVerifyTimeoutSec},
		})
		add(VerifyPreset{
			ID:          "go-bench",
			Label:       "Go benchmark (ns/op)",
			Description: "Optimize benchmark latency",
			Verify: VerifySpec{
				Command:        "go test -run=^$ -bench=. ./...",
				TimeoutSec:     DefaultVerifyTimeoutSec,
				SimplicityBias: true,
				FrozenPaths:    []string{"*_test.go", "**/*_test.go"},
				Metric:         &MetricSpec{Name: "ns/op", Unit: "ns", Parser: "go-bench", Direction: "lower"},
			},
		})
	}

	if len(sig.PackageScripts) > 0 {
		pm := sig.PackageManager
		if pm == "" {
			pm = "npm"
		}
		runScript := func(script string) string {
			if pm == "npm" && script != "test" {
				return "npm run " + script
			}
			if pm == "bun" && script == "test" {
				return "bun run test"
			}
			return pm + " " + script
		}
		// Only emit scripts that actually exist in package.json (avoid broken `npm test` defaults).
		priorities := []struct {
			script string
			id     string
			label  string
		}{
			{"test", "js-test", "JS / TS tests"},
			{"test:unit", "js-test-unit", "Unit tests"},
			{"check", "js-check", "Project check"},
			{"typecheck", "js-typecheck", "Typecheck"},
			{"build", "js-build", "Build"},
		}
		for _, p := range priorities {
			if body, ok := sig.PackageScripts[p.script]; ok && !strings.Contains(body, "no test specified") {
				cmd := runScript(p.script)
				add(VerifyPreset{
					ID:          p.id,
					Label:       p.label,
					Description: cmd,
					Verify:      VerifySpec{Command: cmd, TimeoutSec: DefaultVerifyTimeoutSec},
				})
			}
		}
	} else if has("package.json") {
		pm := sig.PackageManager
		if pm == "" {
			pm = "npm"
		}
		cmd := pm + " test"
		if pm == "bun" {
			cmd = "bun test"
		}
		add(VerifyPreset{
			ID:          "js-test",
			Label:       "JS / TS tests",
			Description: cmd,
			Verify:      VerifySpec{Command: cmd, TimeoutSec: DefaultVerifyTimeoutSec},
		})
	}

	if has("Cargo.toml") {
		add(VerifyPreset{
			ID:          "cargo-test",
			Label:       "Cargo tests",
			Description: "cargo test",
			Verify:      VerifySpec{Command: "cargo test", TimeoutSec: DefaultVerifyTimeoutSec},
		})
	}

	if has("pyproject.toml") || has("pytest.ini") {
		cmd := "pytest"
		if has("uv.lock") {
			cmd = "uv run pytest"
		}
		add(VerifyPreset{
			ID:          "pytest",
			Label:       "Pytest",
			Description: cmd,
			Verify:      VerifySpec{Command: cmd, TimeoutSec: DefaultVerifyTimeoutSec},
		})
	}

	if has("Package.swift") {
		add(VerifyPreset{
			ID:          "swift-test",
			Label:       "Swift tests",
			Description: "swift test",
			Verify:      VerifySpec{Command: "swift test", TimeoutSec: DefaultVerifyTimeoutSec},
		})
	}

	if has("gradlew") {
		add(VerifyPreset{
			ID:          "gradle-test",
			Label:       "Gradle tests",
			Description: "./gradlew test",
			Verify:      VerifySpec{Command: "./gradlew test", TimeoutSec: DefaultVerifyTimeoutSec},
		})
	}

	// Makefile test/check targets when no primary test runner matched yet.
	for _, tgt := range sig.MakeTargets {
		if tgt == "test" || tgt == "check" {
			add(VerifyPreset{
				ID:          "make-" + tgt,
				Label:       "make " + tgt,
				Description: "make " + tgt,
				Verify:      VerifySpec{Command: "make " + tgt, TimeoutSec: DefaultVerifyTimeoutSec},
			})
		}
	}

	// Monorepo sub-modules (e.g. server-go/go.mod, android-native/gradlew) if root had no direct test runner.
	for _, sm := range sig.SubModules {
		parts := strings.SplitN(sm, "/", 2)
		if len(parts) != 2 {
			continue
		}
		sub, mk := parts[0], parts[1]
		switch mk {
		case "go.mod":
			add(VerifyPreset{
				ID:          "sub-go-" + sub,
				Label:       sub + " · go test",
				Description: "go test ./... (in " + sub + ")",
				Verify:      VerifySpec{Command: "go test ./...", Cwd: sub, TimeoutSec: DefaultVerifyTimeoutSec},
			})
		case "Cargo.toml":
			add(VerifyPreset{
				ID:          "sub-cargo-" + sub,
				Label:       sub + " · cargo test",
				Description: "cargo test (in " + sub + ")",
				Verify:      VerifySpec{Command: "cargo test", Cwd: sub, TimeoutSec: DefaultVerifyTimeoutSec},
			})
		case "pyproject.toml":
			add(VerifyPreset{
				ID:          "sub-py-" + sub,
				Label:       sub + " · pytest",
				Description: "pytest (in " + sub + ")",
				Verify:      VerifySpec{Command: "pytest", Cwd: sub, TimeoutSec: DefaultVerifyTimeoutSec},
			})
		}
		if len(out) >= 8 {
			break
		}
	}

	return out
}

const autoVerifySystemPrompt = `You design a fast, safe, deterministic host verification command for an automated coding task.
Given a repository's real build/test signals and a specific task card, pick the single best shell command that the host can run directly to verify changes for this task.

Rules:
1. Prefer real scripts/commands that actually exist in the repository (package.json scripts, Go/Rust/Python test commands, Makefile targets, CI commands, or targeted sub-module tests matching the task).
2. If the task is about performance/latency/size/benchmarking, include a metric spec (parser: "go-bench" | "regex" | "json", direction: "lower" | "higher") and freeze test files (e.g. ["*_test.go"]).
3. If the repository has no tests (or the task is pure UI/docs/new feature with no existing test), pick a real build/typecheck command (e.g. "go build ./...", "pnpm typecheck", "cargo check") and set "reviewGate": true. If there is not even a build command, set "command": "true" and "reviewGate": true.
4. Keep the command fast and non-interactive (no watch mode, no dev servers, no destructive git/rm commands).
5. Output ONLY a single JSON object (no markdown fences, no commentary) matching:
{
  "command": "shell command",
  "cwd": "optional relative subdirectory or empty string",
  "metric": null or {"name": "short_name", "unit": "ms|ns|%|", "parser": "go-bench|regex|json", "pattern": "optional regex with 1 capture group", "direction": "lower|higher", "target": null or number},
  "frozenPaths": ["optional glob patterns"],
  "simplicityBias": false,
  "reviewGate": false,
  "summary": "short 1-line explanation in the same language as the task title"
}`

type llmVerifyResp struct {
	Command        string      `json:"command"`
	Cwd            string      `json:"cwd"`
	Metric         *MetricSpec `json:"metric"`
	FrozenPaths    []string    `json:"frozenPaths"`
	SimplicityBias bool        `json:"simplicityBias"`
	ReviewGate     bool        `json:"reviewGate"`
	Summary        string      `json:"summary"`
}

func parseLLMVerifyJSON(raw string) (*VerifySpec, error) {
	s := strings.TrimSpace(raw)
	if idx := strings.Index(s, "{"); idx >= 0 {
		s = s[idx:]
	}
	if idx := strings.LastIndex(s, "}"); idx >= 0 {
		s = s[:idx+1]
	}
	var r llmVerifyResp
	if err := json.Unmarshal([]byte(s), &r); err != nil {
		return nil, err
	}
	cmd := strings.TrimSpace(r.Command)
	if cmd == "" {
		return nil, fmt.Errorf("empty command from LLM")
	}
	// Reject clearly destructive shell commands.
	low := strings.ToLower(cmd)
	for _, bad := range []string{"rm -rf /", "sudo ", "git push", "git reset --hard", "mkfs", "dd if="} {
		if strings.Contains(low, bad) {
			return nil, fmt.Errorf("rejected unsafe verify command")
		}
	}
	cwd := strings.TrimSpace(r.Cwd)
	if cwd != "" {
		clean := filepath.Clean(cwd)
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			cwd = ""
		} else if clean == "." {
			cwd = ""
		} else {
			cwd = clean
		}
	}
	spec := &VerifySpec{
		Command:        cmd,
		Cwd:            cwd,
		TimeoutSec:     DefaultVerifyTimeoutSec,
		FrozenPaths:    r.FrozenPaths,
		SimplicityBias: r.SimplicityBias,
		AutoGenerated:  true,
		AutoSummary:    strings.TrimSpace(r.Summary),
	}
	if r.ReviewGate {
		spec.ReviewGate = &ReviewSpec{Enabled: true}
	}
	if r.Metric != nil && strings.TrimSpace(r.Metric.Name) != "" {
		m := *r.Metric
		m.Name = strings.TrimSpace(m.Name)
		m.Direction = strings.ToLower(strings.TrimSpace(m.Direction))
		if m.Direction != "higher" {
			m.Direction = "lower"
		}
		if m.Parser == "" {
			m.Parser = "regex"
		}
		if m.Parser == "regex" && m.Pattern != "" {
			if _, err := regexp.Compile(m.Pattern); err != nil {
				m.Pattern = ""
			}
		}
		if m.Parser != "regex" || m.Pattern != "" {
			spec.Metric = &m
		}
	}
	return spec, nil
}

// isBrokenVerifyCommand distinguishes a broken/nonexistent command from a valid test suite
// that legitimately fails on an existing bug.
func isBrokenVerifyCommand(out VerifyOutput, spec VerifySpec) (bool, string) {
	if out.ExitCode == 0 {
		return false, ""
	}
	if out.TimedOut {
		return true, "dry-run timed out"
	}
	if out.ExitCode == 127 {
		return true, "command not found (exit 127)"
	}
	if out.ExitCode == 126 {
		return true, "command not executable (exit 126)"
	}
	low := strings.ToLower(out.FullOutput)
	brokenMarkers := []string{
		"command not found",
		"not recognized as an internal or external command",
		"missing script:",
		"err_pnpm_no_script",
		"script not found",
		"flag provided but not defined",
		"unknown flag:",
		"unrecognized arguments:",
		"no rule to make target",
		"no go files in",
		"go.mod file not found",
		"could not find `cargo.toml`",
		"no tests ran",
		"error: no such option",
		"syntax error near unexpected token",
	}
	for _, mk := range brokenMarkers {
		if strings.Contains(low, mk) {
			return true, mk
		}
	}
	// Very fast failure (<1.5s) with "no such file or directory" usually means wrong path/tool.
	if out.DurationMs < 1500 && strings.Contains(low, "no such file or directory") {
		return true, "missing path or binary"
	}
	_ = spec
	return false, ""
}

func buildAutoVerifyUserPrompt(sig RepoSignals, presets []VerifyPreset, goal, cardTitle, cardBody string) string {
	var b strings.Builder
	b.WriteString("Repository signals:\n")
	if len(sig.RootEntries) > 0 {
		b.WriteString("- Root entries: " + strings.Join(sig.RootEntries, ", ") + "\n")
	}
	if len(sig.SubModules) > 0 {
		b.WriteString("- Sub-modules: " + strings.Join(sig.SubModules, ", ") + "\n")
	}
	if sig.PackageManager != "" {
		b.WriteString("- Package manager: " + sig.PackageManager + "\n")
	}
	if len(sig.PackageScripts) > 0 {
		keys := make([]string, 0, len(sig.PackageScripts))
		for k := range sig.PackageScripts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString("- package.json scripts:\n")
		for _, k := range keys {
			if len(keys) > 25 && !strings.Contains(k, "test") && !strings.Contains(k, "check") && !strings.Contains(k, "build") && !strings.Contains(k, "lint") && !strings.Contains(k, "type") {
				continue
			}
			b.WriteString(fmt.Sprintf("  - %s: %s\n", k, sig.PackageScripts[k]))
		}
	}
	if len(sig.MakeTargets) > 0 {
		b.WriteString("- Makefile targets: " + strings.Join(sig.MakeTargets, ", ") + "\n")
	}
	if len(sig.CICommands) > 0 {
		b.WriteString("- CI commands: " + strings.Join(sig.CICommands, " | ") + "\n")
	}
	if len(presets) > 0 {
		b.WriteString("- Detected presets:\n")
		for _, pr := range presets {
			loc := ""
			if pr.Verify.Cwd != "" {
				loc = " (cwd=" + pr.Verify.Cwd + ")"
			}
			b.WriteString(fmt.Sprintf("  - %s: %s%s\n", pr.Label, pr.Verify.Command, loc))
		}
	}
	if sig.ProgramSnippet != "" {
		b.WriteString("\nprogram.md excerpt:\n" + sig.ProgramSnippet + "\n")
	}
	if g := strings.TrimSpace(goal); g != "" {
		b.WriteString("\nUser acceptance goal (natural language):\n" + g + "\n")
	}
	if strings.TrimSpace(cardTitle) != "" || strings.TrimSpace(cardBody) != "" {
		b.WriteString("\nTask card:\n")
		if strings.TrimSpace(cardTitle) != "" {
			b.WriteString("Title: " + strings.TrimSpace(cardTitle) + "\n")
		}
		if body := strings.TrimSpace(cardBody); body != "" {
			if len(body) > 1200 {
				body = body[:1200]
			}
			b.WriteString("Description:\n" + body + "\n")
		}
	} else if strings.TrimSpace(goal) == "" {
		b.WriteString("\nTask card: General board-level default verification for this repository.\n")
	}
	return b.String()
}

// ResolveVerify automatically determines and (when DryRun is true) host-validates
// the best verification command for a repository + optional task card using the LLM,
// with automatic dry-run repair and deterministic preset / review-gate fallbacks.
func ResolveVerify(ctx context.Context, in ResolveVerifyInput) ResolveVerifyResult {
	sig := CollectRepoSignals(in.Dir)
	presets := DetectVerifyPresets(in.Dir)
	if presets == nil {
		presets = []VerifyPreset{}
	}

	probe := func(spec VerifySpec) (VerifyOutput, bool, string) {
		if !in.DryRun || strings.TrimSpace(in.Dir) == "" || strings.TrimSpace(spec.Command) == "" || spec.Command == "true" {
			return VerifyOutput{}, false, ""
		}
		probeSpec := spec
		if probeSpec.TimeoutSec <= 0 || probeSpec.TimeoutSec > 45 {
			probeSpec.TimeoutSec = 45
		}
		out, err := RunVerify(ctx, in.Dir, probeSpec, nil, "")
		if err != nil {
			return out, true, err.Error()
		}
		broken, reason := isBrokenVerifyCommand(out, probeSpec)
		return out, broken, reason
	}

	// 1. Primary path: LLM intelligent selection + host dry-run self-check + 1 auto-repair pass.
	if in.Ask != nil && strings.TrimSpace(in.Dir) != "" {
		userPrompt := buildAutoVerifyUserPrompt(sig, presets, in.Goal, in.CardTitle, in.CardBody)
		if raw, err := in.Ask(ctx, autoVerifySystemPrompt, userPrompt); err == nil {
			if spec, perr := parseLLMVerifyJSON(raw); perr == nil {
				spec.Goal = strings.TrimSpace(in.Goal)
				out, broken, reason := probe(*spec)
				if !broken {
					return ResolveVerifyResult{
						Verify:           *spec,
						Presets:          presets,
						Source:           "llm",
						DryRunRan:        in.DryRun && spec.Command != "true",
						DryRunExit:       out.ExitCode,
						DryRunDurationMs: out.DurationMs,
						DryRunTail:       out.LogTail,
					}
				}
				// Auto-repair once using the exact host dry-run error.
				repairPrompt := userPrompt + fmt.Sprintf(
					"\nPrevious proposal failed host dry-run:\nCommand: %s (cwd=%q)\nError: %s\nOutput tail:\n%s\n\nFix the command (or fall back to a working build/check command or command=\"true\" with reviewGate=true). Output ONLY valid JSON.",
					spec.Command, spec.Cwd, reason, out.LogTail,
				)
				if raw2, err2 := in.Ask(ctx, autoVerifySystemPrompt, repairPrompt); err2 == nil {
					if spec2, perr2 := parseLLMVerifyJSON(raw2); perr2 == nil {
						spec2.Goal = strings.TrimSpace(in.Goal)
						out2, broken2, _ := probe(*spec2)
						if !broken2 {
							return ResolveVerifyResult{
								Verify:           *spec2,
								Presets:          presets,
								Source:           "llm-repaired",
								DryRunRan:        in.DryRun && spec2.Command != "true",
								DryRunExit:       out2.ExitCode,
								DryRunDurationMs: out2.DurationMs,
								DryRunTail:       out2.LogTail,
								Repaired:         true,
							}
						}
					}
				}
			}
		}
	}

	// 2. Fallback: walk statically detected presets and pick the first one that passes dry-run.
	for _, pr := range presets {
		spec := pr.Verify
		spec.Goal = strings.TrimSpace(in.Goal)
		spec.AutoGenerated = true
		if spec.AutoSummary == "" {
			spec.AutoSummary = pr.Label
		}
		out, broken, _ := probe(spec)
		if !broken {
			return ResolveVerifyResult{
				Verify:           spec,
				Presets:          presets,
				Source:           "preset",
				DryRunRan:        in.DryRun,
				DryRunExit:       out.ExitCode,
				DryRunDurationMs: out.DurationMs,
				DryRunTail:       out.LogTail,
			}
		}
	}

	// 3. Zero-friction final fallback: independent review gate (never hard-block the user).
	return ResolveVerifyResult{
		Verify: VerifySpec{
			Goal:          strings.TrimSpace(in.Goal),
			Command:       "true",
			TimeoutSec:    DefaultVerifyTimeoutSec,
			ReviewGate:    &ReviewSpec{Enabled: true, Criteria: strings.TrimSpace(in.Goal)},
			AutoGenerated: true,
			AutoSummary:   "Independent code review (no test runner detected)",
		},
		Presets: presets,
		Source:  "review-fallback",
	}
}

const goalJudgeSystemPrompt = `You evaluate whether the current repository changes satisfy a user's natural-language acceptance goal.
Output ONLY a JSON object: {"pass": true/false, "reason": "concise 1-line explanation in the same language as the goal"}.`

// JudgeGoalWithLLM evaluates a qualitative natural-language goal against the repository's recent diff.
func JudgeGoalWithLLM(ctx context.Context, dir, goal string, ask LLMAskFn) (bool, string) {
	if ask == nil || strings.TrimSpace(goal) == "" {
		return true, "No automated test command needed; ready for review sign-off."
	}
	diffText := ""
	if strings.TrimSpace(dir) != "" {
		if out, err := RunVerify(ctx, dir, VerifySpec{Command: "git status --short && git diff HEAD --stat && git diff HEAD | head -c 12000", TimeoutSec: 15}, nil, ""); err == nil {
			diffText = out.FullOutput
		}
	}
	if strings.TrimSpace(diffText) == "" {
		diffText = "(no uncommitted diff; check recent commit)"
		if strings.TrimSpace(dir) != "" {
			if out, err := RunVerify(ctx, dir, VerifySpec{Command: "git show --stat -n 1 && git show -n 1 | head -c 12000", TimeoutSec: 15}, nil, ""); err == nil && strings.TrimSpace(out.FullOutput) != "" {
				diffText = out.FullOutput
			}
		}
	}
	prompt := fmt.Sprintf("Acceptance goal:\n%s\n\nRepository changes:\n%s\n", strings.TrimSpace(goal), diffText)
	raw, err := ask(ctx, goalJudgeSystemPrompt, prompt)
	if err != nil {
		return true, "LLM evaluation unavailable; deferring to reviewer sign-off."
	}
	s := strings.TrimSpace(raw)
	if idx := strings.Index(s, "{"); idx >= 0 {
		s = s[idx:]
	}
	if idx := strings.LastIndex(s, "}"); idx >= 0 {
		s = s[:idx+1]
	}
	var verdict struct {
		Pass   bool   `json:"pass"`
		Reason string `json:"reason"`
	}
	if json.Unmarshal([]byte(s), &verdict) != nil {
		return true, strings.TrimSpace(raw)
	}
	return verdict.Pass, strings.TrimSpace(verdict.Reason)
}
