//go:build !(linux || windows || darwin || freebsd || netbsd || openbsd || dragonfly)

package cli

func flushInput(uintptr) error { return nil }
