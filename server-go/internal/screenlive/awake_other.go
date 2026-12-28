//go:build !darwin && !windows

package screenlive

// KeepDisplayOn does nothing here: each Linux desktop has its own way.
func KeepDisplayOn() (release func()) { return func() {} }
