//go:build windows

package terminal

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"github.com/yetone/alma/server-go/internal/winpath"
	"golang.org/x/sys/windows"
)

// ptyKind names the pseudoterminal to clients: ConPTY draws a screen of its
// own and addresses its rows by number, so a client must keep its rows in
// step with that screen when the size changes.
const ptyKind = "conpty"

// ConPTY reports the exit once output has been quiet for a second
// (node-pty's conpty agent flushes the same way).
var drain = exitDrain{quiet: true, after: 1000}

type conPTY struct {
	hpc     windows.Handle
	in, out *os.File
	process windows.Handle
	job     windows.Handle

	mu     sync.Mutex
	exited bool
	code   int // the exit code, once exited
	closed bool
}

// startProc is node-pty's ConPTY spawn: the file must exist (directly or
// on the parent's Path, get_shell_path's rules), the command line is
// argsToCommandLine(file, args), and CreateProcessW gets the pseudoconsole,
// spec's env block and cwd. A Job Object holds the process tree, so kill
// takes every console process as node-pty's does.
func startProc(spec Spec, cols, rows int32) (proc, error) {
	shellPath := spec.File
	if pathIsRelative(spec.File) {
		shellPath = getShellPath(spec.File)
	}
	if shellPath == "" || !fileExists(shellPath) {
		// node-pty looks for the bare name in each Path entry, so "ssh"
		// (a remote workspace's terminal) is never found as ssh.exe, nor
		// in the last entry: a new remote terminal failed with a 500 "File
		// not found: " on Windows (Discord: Ray). Path with PATHEXT finds it.
		if lp, err := exec.LookPath(spec.File); err == nil && filepath.IsAbs(lp) {
			shellPath = lp
		} else {
			return nil, errors.New("File not found: " + shellPath)
		}
	}

	var ptyIn, inW, outR, ptyOut windows.Handle
	if err := windows.CreatePipe(&ptyIn, &inW, nil, 0); err != nil {
		return nil, fmt.Errorf("CreatePipe: %w", err)
	}
	if err := windows.CreatePipe(&outR, &ptyOut, nil, 0); err != nil {
		windows.CloseHandle(ptyIn)
		windows.CloseHandle(inW)
		return nil, fmt.Errorf("CreatePipe: %w", err)
	}
	var hpc windows.Handle
	if err := windows.CreatePseudoConsole(coord(cols, rows), ptyIn, ptyOut, 0, &hpc); err != nil {
		for _, h := range []windows.Handle{ptyIn, inW, outR, ptyOut} {
			windows.CloseHandle(h)
		}
		return nil, fmt.Errorf("CreatePseudoConsole: %w", err)
	}
	// The pseudoconsole holds its own duplicates.
	windows.CloseHandle(ptyIn)
	windows.CloseHandle(ptyOut)
	p := &conPTY{hpc: hpc, in: os.NewFile(uintptr(inW), "conpty-in"), out: os.NewFile(uintptr(outR), "conpty-out")}

	fail := func(err error) (proc, error) {
		windows.ClosePseudoConsole(hpc)
		p.in.Close()
		p.out.Close()
		return nil, err
	}
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return fail(err)
	}
	defer attrs.Delete()
	// The attribute's value is the HPCON itself, not a pointer to it.
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&hpc)), unsafe.Sizeof(hpc)); err != nil {
		return fail(err)
	}
	si := &windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(*si))
	// No inherited standard handles: the child's are the pseudoconsole's
	// (node-pty sets the same flag), not this process's redirected ones.
	si.Flags |= windows.STARTF_USESTDHANDLES

	cmdLine, err := windows.UTF16PtrFromString(argsToCommandLine(spec.File, spec.Args))
	if err != nil {
		return fail(err)
	}
	var cwd *uint16
	if spec.Cwd != "" {
		if cwd, err = windows.UTF16PtrFromString(spec.Cwd); err != nil {
			return fail(err)
		}
	}
	env := envBlock(winpath.WidenEnv(spec.Env, winpath.Now()))
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return fail(err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, _ = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))

	var pi windows.ProcessInformation
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_SUSPENDED)
	if err := windows.CreateProcess(nil, cmdLine, nil, nil, false, flags, &env[0], cwd, &si.StartupInfo, &pi); err != nil {
		windows.CloseHandle(job)
		code := uint32(0)
		var errno windows.Errno
		if errors.As(err, &errno) {
			code = uint32(errno)
		}
		return fail(fmt.Errorf("Cannot create process, error code: %d", code))
	}
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		// Without the job, kill reaches the shell alone.
		windows.CloseHandle(job)
		job = 0
	}
	windows.ResumeThread(pi.Thread)
	windows.CloseHandle(pi.Thread)
	p.process, p.job = pi.Process, job
	return p, nil
}

func coord(cols, rows int32) windows.Coord {
	return windows.Coord{X: int16(cols), Y: int16(rows)}
}

func (p *conPTY) Read(b []byte) (int, error) { return p.out.Read(b) }

func (p *conPTY) Write(b []byte) error {
	_, err := p.in.Write(b)
	return err
}

func (p *conPTY) Resize(cols, rows int32) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.exited || p.closed {
		return errors.New("Cannot resize a pty that has already exited")
	}
	return windows.ResizePseudoConsole(p.hpc, coord(cols, rows))
}

func (p *conPTY) Kill() error {
	if p.job != 0 {
		_ = windows.TerminateJobObject(p.job, 1)
	} else {
		_ = windows.TerminateProcess(p.process, 1)
	}
	return nil
}

// Wait blocks until the shell exits and returns its exit code. The code
// is kept: after Close the process handle is gone (and its value may name
// another object), so a later Wait answers from the first one.
func (p *conPTY) Wait() int {
	p.mu.Lock()
	if p.exited || p.closed {
		code := p.code
		p.mu.Unlock()
		return code
	}
	p.mu.Unlock()
	_, _ = windows.WaitForSingleObject(p.process, windows.INFINITE)
	var code uint32
	_ = windows.GetExitCodeProcess(p.process, &code)
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.exited {
		p.exited, p.code = true, int(code)
	}
	return p.code
}

func (p *conPTY) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	p.mu.Unlock()
	// ClosePseudoConsole may wait for its output to be read: the reader
	// goroutine keeps draining it until the pipe breaks.
	windows.ClosePseudoConsole(p.hpc)
	p.in.Close()
	p.out.Close()
	if p.job != 0 {
		windows.CloseHandle(p.job)
	}
	windows.CloseHandle(p.process)
}

// envBlock is the CREATE_UNICODE_ENVIRONMENT block of "k=v" entries, in
// the order given (node-pty does not sort it).
func envBlock(env []string) []uint16 {
	var b []uint16
	for _, kv := range env {
		u, err := windows.UTF16FromString(strings.ReplaceAll(kv, "\x00", ""))
		if err != nil {
			continue
		}
		b = append(b, u...) // u ends in its NUL
	}
	if len(b) == 0 {
		b = append(b, 0)
	}
	return append(b, 0)
}

// pathIsRelative is PathIsRelativeW: absolute is a leading backslash or a
// drive letter and colon.
func pathIsRelative(p string) bool {
	if strings.HasPrefix(p, `\`) {
		return false
	}
	if len(p) >= 2 && p[1] == ':' {
		return false
	}
	return true
}

func fileExists(p string) bool {
	u, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return false
	}
	_, err = windows.GetFileAttributes(u)
	return err == nil
}

// getShellPath is node-pty's path_util::get_shell_path: "" when the file
// exists as given (relative to the current directory — the caller then
// reports "File not found: "), else the first Path entry holding it. The
// entry after the last ';' is never searched.
func getShellPath(file string) string {
	if fileExists(file) {
		return ""
	}
	buf := os.Getenv("Path")
	for {
		i := strings.Index(buf, ";")
		if i < 0 {
			break
		}
		dir := buf[:i]
		buf = buf[i+1:]
		cand := filepath.Join(dir, file)
		if fileExists(cand) {
			return cand
		}
	}
	return ""
}

// argsToCommandLine is node-pty's (windowsPtyAgent.ts).
func argsToCommandLine(file string, args []string) string {
	argv := append([]string{file}, args...)
	var b strings.Builder
	for i, arg := range argv {
		if i > 0 {
			b.WriteByte(' ')
		}
		first, last := byte(0), byte(0)
		if arg != "" {
			first, last = arg[0], arg[len(arg)-1]
		}
		lopsided := (first != '"') != (last != '"')
		noQuotes := first != '"' && last != '"'
		quote := arg == "" || (strings.ContainsAny(arg, " \t") && len([]rune(arg)) > 1 && (lopsided || noQuotes))
		if quote {
			b.WriteByte('"')
		}
		bs := 0
		for _, r := range arg {
			switch r {
			case '\\':
				bs++
			case '"':
				b.WriteString(strings.Repeat(`\`, bs*2+1))
				b.WriteByte('"')
				bs = 0
			default:
				b.WriteString(strings.Repeat(`\`, bs))
				bs = 0
				b.WriteRune(r)
			}
		}
		if quote {
			b.WriteString(strings.Repeat(`\`, bs*2))
			b.WriteByte('"')
		} else {
			b.WriteString(strings.Repeat(`\`, bs))
		}
	}
	return b.String()
}
