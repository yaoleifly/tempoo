//go:build !windows

package terminal

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// ptyKind: the PTY passes on what the program writes, as it is.
const ptyKind = ""

var drain = exitDrain{after: 200}

type unixProc struct {
	master *os.File
	cmd    *exec.Cmd
	file   string // the spawned file (node-pty's _file)
}

// startProc spawns spec under a new PTY of cols x rows, as node-pty's
// pty.fork does: a new session with the PTY as its controlling terminal,
// node-pty's termios, argv[0] = file, execvp with the spec's PATH.
//
// node-pty's fork only fails for fork itself; a cwd that cannot be
// entered or a file that cannot be executed is a child that exits 1
// (with perror's line on Linux, silently on macOS's spawn-helper). A
// failed start here is the same: a session that prints that and exits 1.
func startProc(spec Spec, cols, rows int32) (proc, error) {
	file := spec.File
	if file == "" {
		file = "sh"
	}
	// The child chdirs before it execs (node-pty's pty.cc).
	if err := chdirErr(spec.Cwd); err != nil {
		return failedProc("chdir(2) failed.", err), nil
	}
	path, lookErr := lookPathEnv(file, spec.Env)
	if lookErr != nil {
		return failedProc("execvp(3) failed.", lookErr), nil
	}
	master, tty, err := pty.Open()
	if err != nil {
		return nil, errors.New("forkpty(3) failed.")
	}
	setTermios(int(tty.Fd()))
	_ = pty.Setsize(tty, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	cmd := &exec.Cmd{
		Path:   path,
		Args:   append([]string{file}, spec.Args...),
		Env:    spec.Env,
		Dir:    spec.Cwd,
		Stdin:  tty,
		Stdout: tty,
		Stderr: tty,
		SysProcAttr: &syscall.SysProcAttr{
			Setsid:  true,
			Setctty: true,
		},
	}
	if err := cmd.Start(); err != nil {
		tty.Close()
		master.Close()
		var pe *fs.PathError
		if errors.As(err, &pe) && pe.Op == "chdir" {
			return failedProc("chdir(2) failed.", pe.Err), nil
		}
		if errors.As(err, &pe) {
			return failedProc("execvp(3) failed.", pe.Err), nil
		}
		return failedProc("execvp(3) failed.", err), nil
	}
	tty.Close()
	return &unixProc{master: master, cmd: cmd, file: file}, nil
}

// chdirErr is what chdir(2) to dir would fail with (nil if it would not).
func chdirErr(dir string) error {
	if dir == "" {
		return nil
	}
	var st unix.Stat_t
	if err := unix.Stat(dir, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return unix.ENOTDIR
	}
	return unix.Access(dir, unix.X_OK)
}

// lookPathEnv is execvp's search: a file with a slash is used as is,
// anything else is looked up in env's PATH (glibc's default when unset).
func lookPathEnv(file string, env []string) (string, error) {
	if strings.Contains(file, "/") {
		return file, nil
	}
	pathVar, found := "", false
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			pathVar, found = v, true
		}
	}
	if !found {
		pathVar = "/bin:/usr/bin"
	}
	sawAccess := false
	for _, dir := range strings.Split(pathVar, ":") {
		if dir == "" {
			dir = "."
		}
		p := dir + "/" + file
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			continue
		}
		if st.Mode()&0o111 == 0 {
			sawAccess = true
			continue
		}
		return p, nil
	}
	if sawAccess {
		return "", syscall.EACCES
	}
	return "", syscall.ENOENT
}

func (p *unixProc) Read(b []byte) (int, error) { return p.master.Read(b) }

func (p *unixProc) Write(b []byte) error {
	_, err := p.master.Write(b)
	return err
}

func (p *unixProc) Resize(cols, rows int32) error {
	return pty.Setsize(p.master, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}

func (p *unixProc) Kill() error {
	if err := syscall.Kill(p.cmd.Process.Pid, syscall.SIGHUP); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return errors.New("kill ESRCH") // process.kill's message
		}
		return err
	}
	return nil
}

func (p *unixProc) Wait() int {
	_ = p.cmd.Wait()
	if ws, ok := p.cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Exited() {
		return ws.ExitStatus()
	}
	return 0 // killed by a signal: node-pty reports exitCode 0
}

func (p *unixProc) Close() { p.master.Close() }

// failedProc is a child that could not start: what node-pty's child
// prints before _exit(1) (Linux only; macOS's spawn-helper prints
// nothing), then exit code 1.
func failedProc(what string, err error) proc {
	out := ""
	if runtime.GOOS == "linux" {
		out = what + ": " + strerror(err) + "\r\n"
	}
	return &deadProc{out: []byte(out)}
}

// strerror is glibc's text for the errors a spawn meets.
func strerror(err error) string {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return err.Error()
	}
	switch errno {
	case unix.ENOENT:
		return "No such file or directory"
	case unix.EACCES:
		return "Permission denied"
	case unix.ENOTDIR:
		return "Not a directory"
	case unix.ENOEXEC:
		return "Exec format error"
	case unix.ELOOP:
		return "Too many levels of symbolic links"
	case unix.ENAMETOOLONG:
		return "File name too long"
	case unix.E2BIG:
		return "Argument list too long"
	case unix.ENOMEM:
		return "Cannot allocate memory"
	case unix.ETXTBSY:
		return "Text file busy"
	}
	s := errno.Error()
	if s != "" {
		s = strings.ToUpper(s[:1]) + s[1:]
	}
	return s
}
