//go:build windows

package turns

// Native Bash on win32, as Node's child_process (libuv) and shellManager.ts
// run it there: the Git Bash or PowerShell Node resolves (getShellInfo; a bare
// powershell.exe found as libuv's search_path finds it), the command line libuv builds
// (quote_cmd_arg), the environment as libuv hands it to CreateProcess (keys
// deduplicated case-insensitively keeping the first in sorted order, the
// block sorted case-insensitively), a hidden window with no console, the
// child in a kill-on-close job, and every kill — timeout, stall, abort,
// KillShell, both passes — as `taskkill /pid N /T /F`, which ends the tree
// (child.kill would end only the shell). The CLI directory goes onto $PATH
// in its MSYS spelling (runningCli.ts toMsysPath).
//
// What Go cannot reproduce exactly goes to Node (bashWinCertain): a shell
// path that is not drive-absolute (libuv searches for it its own way), an
// environment lacking a variable libuv would copy in from Node's own, a
// non-ASCII variable name, a NUL in what would be the command line, a
// workspace that is not a drive path, and a write target the approval
// analysis would resolve against another drive's current directory.
//
// Pinned by native_bash_windows_test.go against native_bash_windows.json,
// which Node records on Windows (electron/tools/nativeBashWindows.go.test.ts).

import (
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"golang.org/x/sys/windows"

	"github.com/yetone/alma/server-go/internal/nodebridge"
)

const bashNativeSupported = true

// bashSysProcAttr: libuv's CreateProcess — its command line, SW_HIDE and
// CREATE_NO_WINDOW (windowsHide with every stdio a pipe), not detached.
func bashSysProcAttr(sp bashSpawn) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CmdLine:       libuvCmdLine(append([]string{sp.file}, sp.args...)),
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
}

// libuvCmdLine is libuv's make_program_args: each argument quote_cmd_arg'd,
// joined by spaces.
func libuvCmdLine(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = libuvQuoteArg(a)
	}
	return strings.Join(q, " ")
}

// libuvQuoteArg is quote_cmd_arg (on UTF-16 in libuv; the characters it looks
// at are ASCII, so bytes do).
func libuvQuoteArg(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\"") {
		return s
	}
	if !strings.ContainsAny(s, "\"\\") {
		return `"` + s + `"`
	}
	// Backwards: a backslash run is doubled when a quote (or the closing
	// quote) follows it; every quote is escaped.
	r := []rune(s)
	out := make([]rune, 0, 2*len(r)+2)
	quoteHit := true
	for i := len(r) - 1; i >= 0; i-- {
		c := r[i]
		out = append(out, c)
		switch {
		case quoteHit && c == '\\':
			out = append(out, '\\')
		case c == '"':
			quoteHit = true
			out = append(out, '\\')
		default:
			quoteHit = false
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return `"` + string(out) + `"`
}

// libuv's global job: the child dies with the server, its children may break
// away (JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK).
var bashJob = sync.OnceValue(func() windows.Handle {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_DIE_ON_UNHANDLED_EXCEPTION | windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK |
		windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK | windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(h)
		return 0
	}
	return h
})

func bashAfterStart(p *os.Process) {
	job := bashJob()
	if job == 0 || p == nil {
		return
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(p.Pid))
	if err != nil {
		return
	}
	_ = windows.AssignProcessToJobObject(job, h)
	windows.CloseHandle(h)
}

// bashKillTree is killTree's win32 branch for both passes: taskkill /T /F,
// not waited for; the process alone when taskkill cannot start.
func bashKillTree(p *os.Process, _ syscall.Signal) {
	cmd := exec.Command("taskkill", "/pid", strconv.Itoa(p.Pid), "/T", "/F")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if err := cmd.Start(); err != nil {
		_ = p.Kill()
		return
	}
	go func() { _ = cmd.Wait() }()
}

// bashSignalName: a Windows process ends with a code (1 after taskkill /F),
// never a signal.
func bashSignalName(*os.ProcessState) string { return "" }

// bashPathEntry is toMsysPath: C:\a\b → /c/a/b, \\srv\x → //srv/x.
func bashPathEntry(dir string) string {
	fwd := strings.ReplaceAll(dir, `\`, "/")
	if len(fwd) >= 3 && isASCIILetter(fwd[0]) && fwd[1] == ':' && fwd[2] == '/' && !strings.ContainsAny(fwd[3:], "\n\r\u2028\u2029") {
		return "/" + strings.ToLower(fwd[:1]) + "/" + fwd[3:]
	}
	return fwd
}

// bashEnvList is the environment Node's spawn gives CreateProcess: keys
// sorted (JS sort) and deduplicated by toUpperCase keeping the first
// (child_process.js), then the block sorted by uppercased entry (libuv).
func bashEnvList(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return jsLess(keys[i], keys[j]) })
	seen := map[string]bool{}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		u := strings.ToUpper(k)
		if seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, k+"="+env[k])
	}
	sort.SliceStable(out, func(i, j int) bool { return envUpperName(out[i]) < envUpperName(out[j]) })
	return out
}

// jsLess is the default Array#sort order (UTF-16 code units); the keys it
// sees are ASCII (bashWinCertain), where that is byte order.
func jsLess(a, b string) bool { return a < b }

func envUpperName(entry string) string {
	k, _, _ := strings.Cut(entry, "=")
	return strings.ToUpper(k)
}

// libuv's required_vars: copied into the block from Node's own environment
// when the env given lacks them.
var libuvRequiredVars = []string{"HOMEDRIVE", "HOMEPATH", "LOGONSERVER", "PATH", "SYSTEMDRIVE", "SYSTEMROOT", "TEMP", "USERDOMAIN", "USERNAME",
	"USERPROFILE", "WINDIR"}

// bashWinCertain: Go spawns and gates this command exactly as Node would.
func bashWinCertain(cfg *nodebridge.TurnNativeBash, root, command string) bool {
	return bashWinWhy(cfg, root, command, nil) == ""
}

// bashWinWhy is why Go leaves the command to Node ("" when it does not), a
// fixed phrase for the wake reason (G436).
func bashWinWhy(cfg *nodebridge.TurnNativeBash, root, command string, extra []string) string {
	// libuv looks the file up its own way unless it is a whole .exe path;
	// Go follows that search only for PowerShell's bare powershell.exe.
	if strings.ContainsRune(cfg.Shell, 0) {
		return "shell nul"
	}
	if !winDriveAbs(cfg.Shell) || !strings.HasSuffix(strings.ToLower(cfg.Shell), ".exe") {
		if cfg.ShellType != "powershell" {
			return "shell not an exe path"
		}
		if strings.ContainsAny(cfg.Shell, `/\:`) {
			return "powershell relative path"
		}
		if getFoldMap(cfg.Env, "NoDefaultCurrentDirectoryInExePath") {
			return "no cwd exe search"
		}
		if _, err := os.Stat(root); err != nil {
			return "no workspace dir"
		}
		if libuvSearchPath(cfg.Shell, root, libuvEnvPath(bashEnvList(cfg.Env))) == "" {
			return "powershell not on path"
		}
	}
	have := map[string]bool{}
	for k, v := range cfg.Env {
		if k == "" || strings.ContainsAny(k, "=\x00") || strings.ContainsRune(v, 0) {
			return "env entry"
		}
		for i := 0; i < len(k); i++ {
			if k[i] >= 0x80 {
				return "env name not ascii"
			}
		}
		have[strings.ToUpper(k)] = true
	}
	for _, k := range libuvRequiredVars {
		if !have[k] {
			return "env lacks a required var"
		}
	}
	for _, a := range cfg.ShellArgs {
		if strings.ContainsRune(a, 0) {
			return "shell arg nul"
		}
	}
	if strings.ContainsRune(command, 0) || strings.ContainsRune(cfg.CliDir, 0) || (cfg.Rtk != nil && strings.ContainsRune(cfg.Rtk.Prefix, 0)) {
		return "command nul"
	}
	if !winBashRoot(root) {
		return "workspace root"
	}
	for _, t := range bashWriteTargets(jsTrim(command)) {
		in, why := win32InWorkspaceWhy(t, root)
		if why != "" {
			return "write target " + why
		}
		if in || !bashPathIsAbs(t) {
			continue
		}
		// A project's additional folder (G449).
		for _, r := range extra {
			if in, why := win32InWorkspaceWhy(t, r); why != "" {
				return "write target extra folder " + why
			} else if in {
				break
			}
		}
	}
	return ""
}

// bashPathIsAbs is path.win32.isAbsolute.
func bashPathIsAbs(p string) bool {
	return p != "" && (isWinSep(p[0]) || len(p) > 2 && isASCIILetter(p[0]) && p[1] == ':' && isWinSep(p[2]))
}

// winBashRoot: a drive-absolute workspace with nothing path.win32 treats
// specially (a colon past the drive, a device name).
func winBashRoot(root string) bool {
	return winDriveAbs(root) && win32Ordinary(root[3:])
}

var win32DeviceRe = lazyre.New(`(?i)^(CON|PRN|AUX|NUL|COM[0-9¹²³]|LPT[0-9¹²³]|CONIN\$|CONOUT\$)$`)

// win32Ordinary: no colon and no device-name segment, where Node versions'
// path.win32.normalize differ.
func win32Ordinary(rest string) bool {
	if strings.ContainsRune(rest, ':') {
		return false
	}
	for _, seg := range strings.FieldsFunc(rest, func(r rune) bool { return r == '\\' || r == '/' }) {
		stem, _, _ := strings.Cut(seg, ".")
		if win32DeviceRe.MatchString(strings.TrimRight(stem, " ")) {
			return false
		}
	}
	return true
}

// bashPathInWorkspace is bash-analyzer.ts isPathInWorkspace with path.win32.
func bashPathInWorkspace(target, root string) bool {
	in, _ := win32InWorkspace(target, root)
	return in
}

// win32InWorkspace: ok false when Node's answer rests on state Go does not
// have (another drive's current directory) or on rules Node versions vary in.
func win32InWorkspace(target, root string) (in, ok bool) {
	in, why := win32InWorkspaceWhy(target, root)
	return in, why == ""
}

// win32TargetWhy is why Go cannot place a write target's rest: a colon past the drive
// is a plain character in every segment of the absolute path isPathInWorkspace
// builds (path.win32.resolve and normalize keep it as it is; only a relative
// normalize result is prefixed, G457), so only a device-name segment,
// before a dot or a colon, stays Node's.
func win32TargetWhy(rest string) string {
	for _, seg := range strings.FieldsFunc(rest, func(r rune) bool { return r == '\\' || r == '/' }) {
		stem := seg
		if i := strings.IndexAny(stem, ".:"); i >= 0 {
			stem = stem[:i]
		}
		if win32DeviceRe.MatchString(strings.TrimRight(stem, " ")) {
			return "device name"
		}
	}
	return ""
}

// win32InWorkspaceWhy is win32InWorkspace with why Go cannot be sure, a
// fixed phrase ("" when it is; G449).
func win32InWorkspaceWhy(target, root string) (in bool, why string) {
	if strings.ContainsAny(target, "$~") {
		return false, ""
	}
	if !winBashRoot(root) {
		return false, "root"
	}
	var abs string
	switch {
	case target != "" && isWinSep(target[0]):
		// Rooted (or UNC): its normal form starts with a separator, never
		// with the workspace's drive.
		return false, ""
	case winDriveAbs(target):
		if why := win32TargetWhy(target[3:]); why != "" {
			return false, why
		}
		abs = target
	case len(target) >= 2 && isASCIILetter(target[0]) && target[1] == ':':
		// C:x — resolve() takes the root when it is on that drive; another
		// drive's is that drive's current directory.
		if !strings.EqualFold(target[:1], root[:1]) {
			return false, "other drive"
		}
		if why := win32TargetWhy(target[2:]); why != "" {
			return false, why
		}
		abs = target[:2] + `\` + root[3:] + `\` + target[2:]
		abs = win32NormalizeAbs(abs, false)
	default:
		if why := win32TargetWhy(target); why != "" {
			return false, why
		}
		// path.resolve(root, target): the root's device, no trailing separator.
		abs = win32NormalizeAbs(root[:2]+`\`+root[3:]+`\`+target, false)
	}
	nt := win32NormalizeAbs(abs, true)
	nw := win32NormalizeAbs(root, true)
	return strings.HasPrefix(nt, nw+`\`) || nt == nw, ""
}

// win32NormalizeAbs is path.win32.normalize of a drive-absolute path (keep
// false: resolve()'s normalizeString, which drops a trailing separator).
func win32NormalizeAbs(p string, keepTrailing bool) string {
	var stack []string
	for _, seg := range strings.FieldsFunc(p[3:], func(r rune) bool { return r == '\\' || r == '/' }) {
		switch seg {
		case ".":
		case "..":
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		default:
			stack = append(stack, seg)
		}
	}
	tail := strings.Join(stack, `\`)
	if keepTrailing && tail != "" && isWinSep(p[len(p)-1]) {
		tail += `\`
	}
	return p[:2] + `\` + tail
}

// rtkHideWindow is spawnSync's windowsHide for `rtk rewrite`.
func rtkHideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

// getFoldMap: whether env names k in any case.
func getFoldMap(env map[string]string, k string) bool {
	for n := range env {
		if strings.EqualFold(n, k) {
			return true
		}
	}
	return false
}

// bashAppPath is the file libuv hands CreateProcess (G300): a whole path
// as given (exec.Command keeps it), a bare name as search_path finds it in
// the cwd and then the child's PATH.
func bashAppPath(sp bashSpawn) string {
	if strings.ContainsAny(sp.file, `/\:`) {
		return ""
	}
	return libuvSearchPath(sp.file, sp.cwd, libuvEnvPath(sp.env))
}

// libuvEnvPath is find_path: the first PATH= of the block, any case.
func libuvEnvPath(env []string) string {
	for _, kv := range env {
		if len(kv) >= 5 && strings.EqualFold(kv[:5], "PATH=") {
			return kv[5:]
		}
	}
	return ""
}

// libuvSearchPath is search_path for a name with no directory part
// (NeedCurrentDirectoryForExePathW true: the cwd first), then each PATH
// slice: quoted slices unquoted, empty ones skipped.
func libuvSearchPath(file, cwd, path string) string {
	if file == "" || file == "." {
		return ""
	}
	dot := strings.IndexByte(file, '.')
	hasExt := dot >= 0 && dot < len(file)-1
	if r := libuvWalkExt("", file, cwd, hasExt); r != "" {
		return r
	}
	end := 0
	for end < len(path) {
		if end != 0 || path[0] == ';' {
			end++
		}
		start := end
		if start < len(path) && (path[start] == '"' || path[start] == '\'') {
			if q := strings.IndexByte(path[start+1:], path[start]); q >= 0 {
				end = start + 1 + q
			} else {
				end = len(path)
			}
		}
		if s := strings.IndexByte(path[end:], ';'); s >= 0 {
			end += s
		} else {
			end = len(path)
		}
		if end == start {
			continue
		}
		dir := path[start:end]
		if dir[0] == '"' || dir[0] == '\'' {
			dir = dir[1:]
		}
		if dir != "" && (dir[len(dir)-1] == '"' || dir[len(dir)-1] == '\'') {
			dir = dir[:len(dir)-1]
		}
		if r := libuvWalkExt(dir, file, cwd, hasExt); r != "" {
			return r
		}
	}
	return ""
}

// libuvWalkExt is path_search_walk_ext: the name as it is when it has an
// extension, then .com, then .exe.
func libuvWalkExt(dir, name, cwd string, hasExt bool) string {
	if hasExt {
		if r := libuvJoinTest(dir, name, "", cwd); r != "" {
			return r
		}
	}
	if r := libuvJoinTest(dir, name, "com", cwd); r != "" {
		return r
	}
	return libuvJoinTest(dir, name, "exe", cwd)
}

func libuvSep(c byte) bool { return c == '\\' || c == '/' }

// libuvJoinTest is search_path_join_test: cwd, dir and name joined as libuv
// joins them, kept when it names something that is not a directory.
func libuvJoinTest(dir, name, ext, cwd string) string {
	switch {
	case len(dir) > 2 && libuvSep(dir[0]) && libuvSep(dir[1]):
		cwd = ""
	case len(dir) >= 1 && libuvSep(dir[0]):
		if len(cwd) > 2 {
			cwd = cwd[:2]
		}
	case len(dir) >= 2 && dir[1] == ':' && (len(dir) < 3 || !libuvSep(dir[2])):
		if len(cwd) < 2 || !strings.EqualFold(cwd[:2], dir[:2]) {
			cwd = ""
		} else {
			dir = dir[2:]
		}
	case len(dir) > 2 && dir[1] == ':':
		cwd = ""
	}
	var b strings.Builder
	b.WriteString(cwd)
	if cwd != "" && !libuvSep(cwd[len(cwd)-1]) && cwd[len(cwd)-1] != ':' {
		b.WriteByte('\\')
	}
	b.WriteString(dir)
	if dir != "" && !libuvSep(dir[len(dir)-1]) && dir[len(dir)-1] != ':' {
		b.WriteByte('\\')
	}
	b.WriteString(name)
	if ext != "" {
		if name[len(name)-1] != '.' {
			b.WriteByte('.')
		}
		b.WriteString(ext)
	}
	p, err := windows.UTF16PtrFromString(b.String())
	if err != nil {
		return ""
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return ""
	}
	return b.String()
}
