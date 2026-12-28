//go:build windows

package fswatch

import (
	"errors"
	"io"
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

func isPlatformUnsupportedWatchErr(err error) bool {
	return errors.Is(err, windows.ERROR_INVALID_FUNCTION) || errors.Is(err, windows.ERROR_NOT_SUPPORTED)
}

// Node's fs.watch on Windows: ReadDirectoryChangesW over the subtree with
// this filter; ADDED, REMOVED and both RENAMED halves are a rename,
// MODIFIED a change. A buffer overflow (no entries) reports no name, which
// Node's watchTree drops.
//
// FILE_NOTIFY_CHANGE_LAST_ACCESS is left out: NTFS stamps the access time on
// every read, so a reader that goes over a whole tree (a snapshot scan, an
// indexer, an antivirus) became a change event for every file it read.
const winFilter = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME |
	windows.FILE_NOTIFY_CHANGE_ATTRIBUTES | windows.FILE_NOTIFY_CHANGE_SIZE |
	windows.FILE_NOTIFY_CHANGE_LAST_WRITE |
	windows.FILE_NOTIFY_CHANGE_CREATION | windows.FILE_NOTIFY_CHANGE_SECURITY

type winTree struct {
	h         windows.Handle
	ioEvent   windows.Handle
	stopEvent windows.Handle
	l         Listener
	onErr     func(error)
	done      chan struct{}
	closeOnce sync.Once
}

// WatchTree watches root's subtree.
func WatchTree(root string, l Listener, onErr func(error)) (io.Closer, error) {
	st, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, &os.PathError{Op: "watch", Path: root, Err: windows.ERROR_DIRECTORY}
	}
	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return nil, &os.PathError{Op: "watch", Path: root, Err: err}
	}
	ioEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	stopEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(ioEv)
		windows.CloseHandle(h)
		return nil, err
	}
	t := &winTree{h: h, ioEvent: ioEv, stopEvent: stopEv, l: l, onErr: onErr, done: make(chan struct{})}
	go t.run()
	return t, nil
}

func (t *winTree) run() {
	defer close(t.done)
	buf := make([]byte, 64*1024) // libuv's buffer
	// The buffer must be DWORD-aligned; a []byte from make is.
	for {
		var ov windows.Overlapped
		ov.HEvent = t.ioEvent
		_ = windows.ResetEvent(t.ioEvent)
		err := windows.ReadDirectoryChanges(t.h, &buf[0], uint32(len(buf)), true, winFilter, nil, &ov, 0)
		if err != nil {
			t.onErr(&os.SyscallError{Syscall: "ReadDirectoryChangesW", Err: err})
			return
		}
		w, err := windows.WaitForMultipleObjects([]windows.Handle{t.ioEvent, t.stopEvent}, false, windows.INFINITE)
		if err != nil || w != windows.WAIT_OBJECT_0 {
			_ = windows.CancelIoEx(t.h, &ov)
			var n uint32
			_ = windows.GetOverlappedResult(t.h, &ov, &n, true)
			return
		}
		var n uint32
		if err := windows.GetOverlappedResult(t.h, &ov, &n, false); err != nil {
			if err == windows.ERROR_OPERATION_ABORTED {
				return
			}
			t.onErr(&os.SyscallError{Syscall: "ReadDirectoryChangesW", Err: err})
			return
		}
		if n == 0 {
			continue // overflow: libuv reports a change without a name
		}
		for off := uint32(0); ; {
			info := (*windows.FileNotifyInformation)(unsafe.Pointer(&buf[off]))
			name := windows.UTF16ToString(unsafe.Slice(&info.FileName, info.FileNameLength/2))
			eventType := EventRename
			if info.Action == windows.FILE_ACTION_MODIFIED {
				eventType = EventChange
			}
			if name != "" {
				t.l(eventType, name)
			}
			if info.NextEntryOffset == 0 {
				break
			}
			off += info.NextEntryOffset
		}
	}
}

func (t *winTree) Close() error {
	t.closeOnce.Do(func() {
		_ = windows.SetEvent(t.stopEvent)
		<-t.done
		windows.CloseHandle(t.h)
		windows.CloseHandle(t.ioEvent)
		windows.CloseHandle(t.stopEvent)
	})
	return nil
}
