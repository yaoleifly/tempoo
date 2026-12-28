//go:build windows

package app

import "golang.org/x/sys/windows"

// gwmNoSystemEdge reports Windows 10, which draws no line around a window
// whose title bar is hidden. Windows 11 (build 22000) draws its own.
func gwmNoSystemEdge() bool {
	_, _, build := windows.RtlGetNtVersionNumbers()
	return build&0xffff < 22000
}
