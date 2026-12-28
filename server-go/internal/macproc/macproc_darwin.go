// Package macproc reads macOS's processes from the kernel, for what the
// server asked ps and pgrep every few seconds. Each of those was a fork of
// the server and 40 to 70 ms of CPU on a Mac with 1,400 processes, nearly
// all of it reading command lines no one had changed.
package macproc

import (
	"bytes"
	"encoding/binary"
	"hash/maphash"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

const (
	// kernProc and kernProcAll are KERN_PROC and KERN_PROC_ALL, and
	// kernProcArgs KERN_PROCARGS2 (<sys/sysctl.h>).
	kernProc     = 14
	kernProcAll  = 0
	kernProcArgs = 49
	// flagSystem is P_SYSTEM: the kernel's own. zombie is SZOMB: over, and
	// not yet waited for.
	flagSystem = 0x200
	zombie     = 5
)

var (
	load             sync.Once
	sysctlFn, pathFn uintptr
)

func loaded() bool {
	load.Do(func() {
		find := func(name string) uintptr {
			p, err := purego.Dlsym(purego.RTLD_DEFAULT, name)
			if err != nil {
				return 0
			}
			return p
		}
		if s, p := find("sysctl"), find("proc_pidpath"); s != 0 && p != 0 {
			sysctlFn, pathFn = s, p
		}
	})
	return sysctlFn != 0
}

// room is what the kernel answers into.
type room struct {
	mib    [4]int32
	length uintptr
	buf    []byte
}

// listRoom is the one the list of processes is read into: some 650 bytes a
// process, 1 MB on a busy Mac. A pool kept one for every core
// (postmortem/546), so there is one, held for the read alone: what a look
// needs of a process is a tenth of that, and is taken out of it.
var listRoom struct {
	sync.Mutex
	room
}

// proc is what is needed of a process.
type proc struct {
	start     unix.Timeval
	pid, ppid int32
	flag      int32
	stat      int8
	comm      [17]byte
}

// lists are the processes of looks a few seconds apart; they go when the
// looks stop.
var lists = sync.Pool{New: func() any { return new([]proc) }}

// processes fills l with every process; false when they can't be read.
func processes(l *[]proc) bool {
	listRoom.Lock()
	defer listRoom.Unlock()
	all := listRoom.processes()
	if all == nil {
		return false
	}
	*l = (*l)[:0]
	if cap(*l) < len(all) {
		*l = make([]proc, 0, len(all)+64)
	}
	for i := range all {
		k := &all[i]
		*l = append(*l, proc{k.Proc.P_starttime, k.Proc.P_pid, k.Eproc.Ppid, k.Proc.P_flag, k.Proc.P_stat, k.Proc.P_comm})
	}
	return true
}

func (r *room) sysctl(words int, buf []byte) bool {
	var at unsafe.Pointer
	if len(buf) > 0 {
		at = unsafe.Pointer(&buf[0])
	}
	r.length = uintptr(len(buf))
	ret, _, _ := purego.SyscallN(sysctlFn, uintptr(unsafe.Pointer(&r.mib[0])), uintptr(words), uintptr(at), uintptr(unsafe.Pointer(&r.length)), 0, 0)
	runtime.KeepAlive(buf)
	runtime.KeepAlive(r)
	return int32(ret) == 0
}

// processes is sysctl kern.proc.all; nil when it can't be read. Good until
// the room is used again.
func (r *room) processes() []unix.KinfoProc {
	const size = int(unsafe.Sizeof(unix.KinfoProc{}))
	for range 4 {
		r.mib = [4]int32{unix.CTL_KERN, kernProc, kernProcAll, 0}
		if len(r.buf) == 0 {
			if !r.sysctl(3, nil) || r.length == 0 {
				return nil
			}
			r.buf = make([]byte, (int(r.length)/size+64)*size)
		}
		if !r.sysctl(3, r.buf) {
			r.buf = nil // more processes than room: ask the size again
			continue
		}
		n := int(r.length) / size
		if n == 0 {
			return nil
		}
		return unsafe.Slice((*unix.KinfoProc)(unsafe.Pointer(&r.buf[0])), n)
	}
	return nil
}

// args is sysctl kern.procargs2 of pid; nil when it can't be read (gone,
// or another user's). Good until the room is used again.
func (r *room) args(pid int32) []byte {
	const first = 16 << 10
	if len(r.buf) < first {
		r.buf = make([]byte, first)
	}
	for {
		r.mib = [4]int32{unix.CTL_KERN, kernProcArgs, pid, 0}
		if !r.sysctl(3, r.buf) {
			return nil
		}
		// A buffer too small is filled with what goes in it, and no error.
		if int(r.length) < len(r.buf) || len(r.buf) >= 4<<20 {
			return r.buf[:r.length]
		}
		r.buf = make([]byte, 4*len(r.buf))
	}
}

// Proc is one process.
type Proc struct {
	PID, PPID int
	// Start is when it started, in ms.
	Start  float64
	Zombie bool
}

// Each calls f for every process but the kernel, in no order. false when
// they can't be read.
func Each(f func(Proc)) bool {
	if !loaded() {
		return false
	}
	list := lists.Get().(*[]proc)
	defer lists.Put(list)
	if !processes(list) {
		return false
	}
	for i := range *list {
		if k := &(*list)[i]; k.pid > 0 {
			f(Proc{int(k.pid), int(k.ppid), startOf(k), k.stat == zombie})
		}
	}
	return true
}

func startOf(k *proc) float64 {
	return float64(k.start.Sec)*1000 + float64(k.start.Usec/1000)
}

// Command is process pid's command line as ps prints it: its words with a
// space between. One whose words can't be read (another user's, where ps
// may) answers its program's path; one that is gone, "".
func Command(pid int) string {
	if !loaded() {
		return ""
	}
	text, _ := within(longest, func() string {
		r := argRooms.Get().(*room)
		defer argRooms.Put(r)
		if words := words(r.args(int32(pid))); words != nil {
			return asPs(words)
		}
		return string(pathOf(r, int32(pid)))
	})
	return text
}

// longest is how long one answer may take. The kernel reads a command line
// from the process's own memory: one that has to come back from the disk,
// or a process held in the middle of its start, keeps the reader waiting
// (seen once, 10 s on a Mac at a load of 120). ps and pgrep waited as well,
// but could be left behind.
const longest = 2 * time.Second

// within is f's answer, or false when it isn't there in time; f then ends
// on its own.
func within[T any](most time.Duration, f func() T) (answer T, ok bool) {
	done := make(chan T, 1)
	go func() { done <- f() }()
	late := time.NewTimer(most)
	defer late.Stop()
	select {
	case answer = <-done:
		return answer, true
	case <-late.C:
		return answer, false
	}
}

// argRooms are the rooms command lines are read into, which need a
// fraction of a list's.
var argRooms = sync.Pool{New: func() any { return new(room) }}

func pathOf(r *room, pid int32) []byte {
	const most = 4 * 1024 // PROC_PIDPATHINFO_MAXSIZE
	if len(r.buf) < most {
		r.buf = make([]byte, most)
	}
	ret, _, _ := purego.SyscallN(pathFn, uintptr(pid), uintptr(unsafe.Pointer(&r.buf[0])), most)
	runtime.KeepAlive(r)
	if n := int(int32(ret)); n > 0 && n <= most {
		return r.buf[:n]
	}
	return nil
}

// words finds the command line in KERN_PROCARGS2's answer: how many words,
// the program's path, NULs up to the first word, then the words and the
// environment, each ended by a NUL. The words come back with the NULs
// between them; nil when there are none.
func words(raw []byte) []byte {
	if len(raw) < 4 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(raw))
	raw = raw[4:]
	i := bytes.IndexByte(raw, 0)
	if i < 0 {
		return nil
	}
	for i < len(raw) && raw[i] == 0 {
		i++
	}
	raw = raw[i:]
	end := 0
	for ; n > 0; n-- {
		j := bytes.IndexByte(raw[end:], 0)
		if j < 0 {
			end = len(raw) + 1 // the last word, cut short
			break
		}
		end += j + 1
	}
	if end <= 1 {
		return nil
	}
	return raw[:end-1]
}

// spaced is the words as pgrep matches them: a space between, and none for
// an empty one. In place.
func spaced(words []byte) []byte {
	out := words[:0]
	for w := range bytes.SplitSeq(words, []byte{0}) {
		if len(w) == 0 {
			continue
		}
		if len(out) > 0 {
			out = append(out, ' ')
		}
		out = append(out, w...)
	}
	return out
}

// asPs is the words as ps writes them: a space between, a line break \012,
// a tab \011, and any other control character ^X.
func asPs(words []byte) string {
	var b strings.Builder
	b.Grow(len(words))
	for _, c := range words {
		switch {
		case c == 0:
			b.WriteByte(' ')
		case c == '\n':
			b.WriteString(`\012`)
		case c == '\t':
			b.WriteString(`\011`)
		case c < ' ' || c == 0x7f:
			b.WriteByte('^')
			b.WriteByte(c ^ 0x40)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// Grep stands in for `pgrep <pattern>` and `pgrep -f <pattern>`: the pids,
// one a line from the lowest, of the processes whose name or, with -f,
// command line the extended regular expression matches, leaving out the
// kernel's, and this process and its ancestors as pgrep leaves out its own.
//
// ok is false for any other arguments, or when the processes can't be read;
// the caller then runs pgrep. What pgrep is let read of other users'
// processes, a program isn't: with -f those go by their program's path.
func Grep(args []string) (pids string, ok bool) {
	full := len(args) == 2 && args[0] == "-f"
	if full {
		args = args[1:]
	}
	if len(args) != 1 || args[0] == "" || args[0][0] == '-' || !loaded() {
		return "", false
	}
	g := grepOf(args[0], full)
	if g == nil {
		return "", false
	}
	if since := g.since.Load(); since != 0 && time.Now().UnixMilli()-since > longest.Milliseconds() {
		return "", false // a look is still waiting for a process
	}
	type answer struct {
		pids string
		ok   bool
	}
	a, _ := within(longest, func() answer {
		g.mu.Lock()
		defer g.mu.Unlock()
		now := time.Now()
		g.since.Store(now.UnixMilli())
		defer g.since.Store(0)
		pids, ok := g.look(now)
		return answer{pids, ok}
	})
	return a.pids, a.ok
}

// A command line is read again once it is this old, spread over half as
// long again (an exec that kept the name, a title a program gave itself),
// and at every look while its process is newer than settled.
const (
	readAgain = time.Minute
	settled   = 10 * time.Second
)

// grep is one pattern and what it knows of the processes seen.
type grep struct {
	// since is when the look going on began, in ms; 0 between looks.
	since atomic.Int64
	mu    sync.Mutex
	re    *regexp.Regexp
	full  bool
	seen  map[int32]seen
	// turn counts the looks: a process the last one didn't have is gone.
	turn uint32
	// reads counts the names and command lines read, for tests.
	reads int
}

// seen is a process a look went by: one of these for every process and
// pattern, so what tells it from another is kept as a number.
type seen struct {
	id    uint64
	until int64 // unix ms
	turn  uint32
	match bool
}

var idSeed = maphash.MakeSeed()

// id tells a process from the next one of its pid, and from itself after an
// exec: when it started, and the kernel's name for it.
func (k *proc) id() uint64 {
	type both struct {
		start unix.Timeval
		comm  [17]byte
	}
	return maphash.Comparable(idSeed, both{k.start, k.comm})
}

var greps struct {
	sync.Mutex
	by map[grepKey]*grep
}

type grepKey struct {
	pattern string
	full    bool
}

func grepOf(pattern string, full bool) *grep {
	greps.Lock()
	defer greps.Unlock()
	key := grepKey{pattern, full}
	if g, ok := greps.by[key]; ok {
		return g
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil
	}
	if greps.by == nil {
		greps.by = map[grepKey]*grep{}
	}
	g := &grep{re: re, full: full, seen: map[int32]seen{}}
	greps.by[key] = g
	return g
}

func (g *grep) look(now time.Time) (string, bool) {
	kept := lists.Get().(*[]proc)
	defer lists.Put(kept)
	if !processes(kept) {
		return "", false
	}
	list := *kept
	mine := ancestry(list)
	a := argRooms.Get().(*room)
	defer argRooms.Put(a)
	g.turn++
	nowMS := now.UnixMilli()
	pids := make([]int32, 0, 8)
	for i := range list {
		k := &list[i]
		pid := k.pid
		if k.flag&flagSystem != 0 || slices.Contains(mine, pid) {
			continue
		}
		s, ok := g.seen[pid]
		if id := k.id(); !ok || s.id != id || nowMS >= s.until {
			s = seen{id: id, match: g.matches(a, k)}
			if nowMS-int64(startOf(k)) >= settled.Milliseconds() {
				s.until = nowMS + readAgain.Milliseconds() + int64(pid)*7919%(readAgain.Milliseconds()/2)
			}
		}
		s.turn = g.turn
		g.seen[pid] = s
		if s.match {
			pids = append(pids, pid)
		}
	}
	for pid, s := range g.seen {
		if s.turn != g.turn {
			delete(g.seen, pid)
		}
	}
	slices.Sort(pids)
	var b []byte
	for _, pid := range pids {
		b = append(strconv.AppendInt(b, int64(pid), 10), '\n')
	}
	return string(b), true
}

func (g *grep) matches(r *room, k *proc) bool {
	g.reads++
	pid := k.pid
	w := words(r.args(pid))
	if g.full {
		if w != nil {
			return g.re.Match(spaced(w))
		}
		if p := pathOf(r, pid); p != nil && g.re.Match(p) {
			return true
		}
	}
	return g.re.Match(nameOf(w, k))
}

// nameOf is the name pgrep goes by: the last part of the first word, which
// a program may have been given or have given itself, or the kernel's 16
// bytes of the program's file name when there is none.
func nameOf(words []byte, k *proc) []byte {
	name, _, _ := bytes.Cut(words, []byte{0})
	if name = name[bytes.LastIndexByte(name, '/')+1:]; len(name) > 0 {
		return name
	}
	name, _, _ = bytes.Cut(k.comm[:], []byte{0})
	return name
}

// ancestry is this process and those it came from.
func ancestry(list []proc) []int32 {
	mine := make([]int32, 0, 8)
	for pid := int32(os.Getpid()); pid != 0 && !slices.Contains(mine, pid); {
		i := indexOf(list, pid)
		if i < 0 || list[i].flag&flagSystem != 0 {
			break
		}
		mine = append(mine, pid)
		pid = list[i].ppid
	}
	return mine
}

func indexOf(list []proc, pid int32) int {
	for i := range list {
		if list[i].pid == pid {
			return i
		}
	}
	return -1
}
