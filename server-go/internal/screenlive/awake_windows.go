package screenlive

import (
	"runtime"
	"sync"

	"golang.org/x/sys/windows"
)

var setThreadExecutionState = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState")

const (
	esSystemRequired  = 0x00000001
	esDisplayRequired = 0x00000002
	esContinuous      = 0x80000000
)

// KeepDisplayOn keeps this computer's display on until release. The state
// belongs to the thread that set it, so one thread waits with it.
func KeepDisplayOn() (release func()) {
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		_, _, _ = setThreadExecutionState.Call(esContinuous | esSystemRequired | esDisplayRequired)
		<-done
		_, _, _ = setThreadExecutionState.Call(esContinuous)
	}()
	var once sync.Once
	return func() { once.Do(func() { close(done) }) }
}
