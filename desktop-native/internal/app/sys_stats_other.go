//go:build !darwin && !linux

package app

func sysStatsSupported() bool { return false }

func readLocalSysStats() sysStatsSample { return sysStatsSample{} }
