package app

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

// Origin keeps a main-process crash log (main.ts logMainGuard:
// userData/main-crash.log, 5 MB, one rotation) and electron-log files. The
// native app started from Finder, the Start menu or a .desktop file has no
// terminal, so its log and the server's output went nowhere and a fatal
// error left no trace. Fa6Logs gives both a file in userData/logs and the
// runtime's fatal errors userData/main-crash.log.

// fa6LogMax is the size a log is rotated at, and fa6LogKeep how many
// rotated files (path.1, the newest, to path.N) stay beside it: at most
// 10 MB × 10 = 100 MB. One rotated 5 MB file held a few hours of
// native.log with the server's output in it, so a morning's problem was
// gone by the evening (Discord: pseudoyu).
var (
	fa6LogMax  int64 = 10 << 20
	fa6LogKeep       = 9
)

// fa6UserData is Electron's userData, which the server's data shares.
func fa6UserData() string {
	if d := os.Getenv("ALMA_DATA_DIR"); d != "" {
		return d
	}
	return x3ElectronUserData()
}

// fa6Rotate rotates path when it is larger than fa6LogMax; a smaller one is
// appended to, so a start (an update relaunches several times a day) never
// pushes history out.
func fa6Rotate(path string) {
	if st, err := os.Stat(path); err == nil && st.Size() > fa6LogMax {
		fa6Shift(path)
	}
}

// fa6Shift moves path.1 … path.N-1 one up (path.N goes), copies path to
// path.1 and empties path. Copy and truncate, not rename: the server writes
// to path by its own O_APPEND descriptor (Fa6LogOutput), which a rename
// would carry off into path.1, and it may outlive this app (Attach); after
// the truncate its next line lands at the new end of path.
func fa6Shift(path string) {
	_ = os.Remove(path + "." + strconv.Itoa(fa6LogKeep))
	for i := fa6LogKeep - 1; i >= 1; i-- {
		_ = os.Rename(path+"."+strconv.Itoa(i), path+"."+strconv.Itoa(i+1))
	}
	if src, err := os.Open(path); err == nil {
		if dst, err := os.OpenFile(path+".1", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
			_, _ = io.Copy(dst, src)
			_ = dst.Close()
		}
		_ = src.Close()
	}
	// Emptied even when the copy failed (a full disk): a bounded log is
	// worth more than the lines.
	_ = os.Truncate(path, 0)
}

// fa6LogFile is an append-only file rotated at fa6LogMax, written to by the
// log package and, by its own descriptor, the server's output; console is
// written too, and its errors (no console) are ignored.
type fa6LogFile struct {
	mu      sync.Mutex
	path    string
	f       *os.File
	console io.Writer
}

func (w *fa6LogFile) Write(p []byte) (int, error) {
	if w.console != nil {
		_, _ = w.console.Write(p)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return len(p), nil
	}
	// The file's own size, not a count of this writer's bytes: the server's
	// output goes into the same file.
	if st, err := w.f.Stat(); err == nil && st.Size()+int64(len(p)) > fa6LogMax {
		fa6Shift(w.path)
	}
	_, _ = w.f.Write(p)
	return len(p), nil
}

var fa6Log io.Writer = os.Stderr

// fa6LogDir is userData/logs, where native.log and the server's output go.
func fa6LogDir() string {
	if d := fa6UserData(); d != "" {
		return filepath.Join(d, "logs")
	}
	return ""
}

// fa6OpenPath opens a folder in Finder / Explorer / the file manager.
var fa6OpenPath = func(p string) error { return mygo.Shell.OpenPath(p) }

// fa6OpenLogs is Settings → General → Advanced "Open log folder": the logs
// folder (made first, so it opens before anything was logged).
func fa6OpenLogs() {
	if d := fa6LogDir(); d != "" && os.MkdirAll(d, 0o700) == nil {
		_ = fa6OpenPath(d)
	}
}

// Fa6Logs sends the log to userData/logs/native.log and the console, and
// fatal runtime errors to userData/main-crash.log; main calls it once, in
// the instance that holds the lock. ALMA_FA6_NO_LOGFILE=1 keeps the console
// only.
func Fa6Logs() {
	dir := fa6UserData()
	if dir == "" || os.Getenv("ALMA_FA6_NO_LOGFILE") == "1" {
		mygo.SetNativeLog(fa6NativeLog(""))
		return
	}
	crash := filepath.Join(dir, "main-crash.log")
	mygo.SetNativeLog(fa6NativeLog(crash))
	if os.MkdirAll(dir, 0o700) == nil {
		fa6Rotate(crash)
		if f, err := os.OpenFile(crash, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			// A fatal signal (a SIGTRAP inside AppKit or WebKit) ends in
			// abort, not exit(2): macOS then writes an .ips report with the
			// native frames and the library's crash message, which Go's own
			// trace has none of.
			if runtime.GOOS == "darwin" {
				debug.SetTraceback("crash")
			}
			if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
				log.Printf("crash log: %v", err)
			}
			f.Close() // SetCrashOutput keeps its own descriptor
		}
	}
	logs := filepath.Join(dir, "logs")
	if os.MkdirAll(logs, 0o700) != nil {
		return
	}
	if native, err := mygo.App.Path(mygo.PathUserData); err == nil {
		fa6MoveStrayHerdrFiles(native, dir)
	}
	path := filepath.Join(logs, "native.log")
	fa6Rotate(path)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	w := &fa6LogFile{path: path, f: f, console: os.Stderr}
	fa6Log = w
	log.SetOutput(w)
}

// fa6NativeLog takes what GLib and WebKit log (mygo.SetNativeLog) to the
// log, and a fatal message to crash as well: GLib aborts right after it,
// and Go's SIGABRT trace that follows says only where, not why — a failed
// WebKit spawn's errno (alma-releases#548). The line carries the time,
// pid and version, which the trace has not.
func fa6NativeLog(crash string) func(fatal bool, msg string) {
	version := gb1AppVersion() // now: the call may come with the main thread stuck in a native call
	return func(fatal bool, msg string) {
		log.Printf("[native] %s", msg)
		if !fatal || crash == "" {
			return
		}
		line := time.Now().UTC().Format("2006-01-02T15:04:05.000Z") + " pid=" + strconv.Itoa(os.Getpid()) +
			" v=" + version + " native fatal: " + msg + "\n"
		if f, err := os.OpenFile(crash, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			_, _ = f.WriteString(line)
			_ = f.Close()
		}
	}
}

// Fa6LogOutput is where the server's stdout and stderr go: the console of a
// run from a terminal, else the log file. It is an *os.File, which the
// server inherits: with a pipe, cmd.Wait would wait for every process the
// server starts that keeps it open (agents, terminals).
func Fa6LogOutput() io.Writer {
	w, ok := fa6Log.(*fa6LogFile)
	if !ok {
		return os.Stderr
	}
	if fa6IsConsole(os.Stderr) {
		return os.Stderr
	}
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return os.Stderr
	}
	return f // the server's for the app's life
}

// fa6IsConsole reports whether f is a terminal. launchd (Finder, open, the
// updater's relaunch) gives the app /dev/null, which is a character device
// too: taken for a console, it sent the server's output nowhere.
func fa6IsConsole(f *os.File) bool {
	st, err := f.Stat()
	if err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	if null, err := os.Stat(os.DevNull); err == nil && os.SameFile(st, null) {
		return false
	}
	return true
}
