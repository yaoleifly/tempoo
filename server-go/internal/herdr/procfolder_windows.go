//go:build windows

package herdr

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// processFolder is the folder process pid works in, read from its own memory
// (Windows has no call that says it); "" when it can't be read: another
// user's process, or a 32-bit one.
func processFolder(pid int) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	var wow64 bool
	if err := windows.IsWow64Process(h, &wow64); err != nil || wow64 {
		return ""
	}
	var basic windows.PROCESS_BASIC_INFORMATION
	if err := windows.NtQueryInformationProcess(h, windows.ProcessBasicInformation, unsafe.Pointer(&basic), uint32(unsafe.Sizeof(basic)), nil); err != nil || basic.PebBaseAddress == nil {
		return ""
	}
	read := func(at uintptr, into unsafe.Pointer, size uintptr) bool {
		var n uintptr
		return at != 0 && windows.ReadProcessMemory(h, at, (*byte)(into), size, &n) == nil && n == size
	}
	var params uintptr
	peb := uintptr(unsafe.Pointer(basic.PebBaseAddress))
	if !read(peb+unsafe.Offsetof(windows.PEB{}.ProcessParameters), unsafe.Pointer(&params), unsafe.Sizeof(params)) || params == 0 {
		return ""
	}
	var dir windows.NTUnicodeString
	if !read(params+unsafe.Offsetof(windows.RTL_USER_PROCESS_PARAMETERS{}.CurrentDirectory), unsafe.Pointer(&dir), unsafe.Sizeof(dir)) || dir.Length < 2 || dir.Buffer == nil {
		return ""
	}
	raw := make([]byte, dir.Length)
	if !read(uintptr(unsafe.Pointer(dir.Buffer)), unsafe.Pointer(&raw[0]), uintptr(len(raw))) {
		return ""
	}
	return trimWindowsFolder(decodeUTF16LE(raw))
}
